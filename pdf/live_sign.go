package pdf

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	pdfeng "github.com/seiortech/mtools-plugin-pdf/internal/pdf"
	"github.com/seiortech/mtools-sdk/pluginapi"
)

type placedVisualKey struct {
	imgPtr  uintptr
	unique  string
	inkMode pdfeng.InkColorMode
	crisp   bool
	crop    pdfeng.NormalizedRect
	rot10   int
	op1000  int
}

type sharedPlacedAsset struct {
	ref      string
	fileName string
	refs     int
}

func (u *LiveUI) initSignVaultLocked(session *pluginapi.UISession) {
	if u.vault == nil && u.dataDir != "" {
		u.vault = pdfeng.NewSignatureVault(u.dataDir)
	}
	if u.vault != nil && u.pluginsDataRoot != "" {
		legacyDir := filepath.Join(u.pluginsDataRoot, "com.mtools.pdfsign", "signatures")
		if n, err := u.vault.MigrateLegacyVaultIfEmpty(legacyDir); err != nil {
			u.loggerLocked(session).Warn("legacy signature vault migration failed", "err", pluginapi.RedactString(err.Error()))
		} else if n > 0 {
			u.loggerLocked(session).Info("migrated signatures from legacy pdfsign vault", "count", n)
		}
	}
	u.syncVaultAssetsLocked(session)
}

func (u *LiveUI) syncVaultAssetsLocked(session *pluginapi.UISession) {
	if u.vault == nil {
		return
	}
	items := u.vault.List()
	clear(u.vaultNodeTokens)
	usedTokens := make(map[string]int, len(items))
	for _, it := range items {
		baseTok := safeNodeIDToken(it.ID)
		tok := baseTok
		usedTokens[baseTok]++
		if usedTokens[baseTok] > 1 {
			tok = fmt.Sprintf("%s_%d", baseTok, usedTokens[baseTok])
		}
		u.vaultNodeTokens[it.ID] = tok
		u.vaultNodeTokens["tok:"+tok] = it.ID
	}

	if session == nil || session.AssetsDir() == "" {
		return
	}
	dir := session.AssetsDir()
	keep := make(map[string]bool, len(items))
	for _, it := range items {
		keep[it.ID] = true
	}
	for oldID, oldFn := range u.vaultFiles {
		if !keep[oldID] {
			_ = os.Remove(filepath.Join(dir, oldFn))
			delete(u.vaultFiles, oldID)
			delete(u.vaultAssets, oldID)
		}
	}
	for _, it := range items {
		if _, exists := u.vaultAssets[it.ID]; exists {
			continue
		}
		_, pngBytes, err := u.vault.Get(it.ID)
		if err != nil || len(pngBytes) == 0 {
			continue
		}
		tok := u.vaultNodeTokens[it.ID]
		if tok == "" {
			tok = safeNodeIDToken(it.ID)
		}
		name := "vault-" + tok + ".png"
		if writeAssetBytes(dir, name, pngBytes) == nil {
			u.vaultAssets[it.ID] = "asset:" + name
			u.vaultFiles[it.ID] = name
		}
	}
}

func (u *LiveUI) vaultTokenLocked(id string) string {
	if tok, ok := u.vaultNodeTokens[id]; ok && tok != "" {
		return tok
	}
	return safeNodeIDToken(id)
}

func (u *LiveUI) resolveVaultTokenLocked(tokOrID string) string {
	if id, ok := u.vaultNodeTokens["tok:"+tokOrID]; ok && id != "" {
		return id
	}
	return tokOrID
}

func (u *LiveUI) clearVaultAssetsLocked(session *pluginapi.UISession) {
	if session != nil && session.AssetsDir() != "" {
		dir := session.AssetsDir()
		for _, fn := range u.vaultFiles {
			_ = os.Remove(filepath.Join(dir, fn))
		}
	}
	clear(u.vaultFiles)
	clear(u.vaultAssets)
	clear(u.vaultNodeTokens)
}

func (u *LiveUI) clearPlacementAssetsLocked(session *pluginapi.UISession) {
	if session != nil && session.AssetsDir() != "" {
		dir := session.AssetsDir()
		for _, shared := range u.visualAssets {
			if shared != nil && shared.fileName != "" {
				_ = os.Remove(filepath.Join(dir, shared.fileName))
			}
		}
	}
	u.placedAssets = make(map[string]string)
	u.placedVisKey = make(map[string]placedVisualKey)
	u.visualAssets = make(map[placedVisualKey]*sharedPlacedAsset)
}

func (u *LiveUI) applyLoadedSignPDFLocked(item liveFileItem, session *pluginapi.UISession) {
	if item.PageCount <= 0 {
		u.signErrMsg = u.t("pdf.sign_open_failed", "Failed to open PDF or PDF has no pages.")
		u.loggerLocked(session).Warn("sign pdf open failed", "component", "sign", "pages", item.PageCount)
		return
	}
	u.signFile = &item
	u.placements = nil
	u.activeSignID = ""
	u.signExportDone = false
	u.signExportErr = ""
	u.signExportPath = ""
	u.scrollSmooth = false
	u.clearPlacementAssetsLocked(session)
	u.rebuildPreviewLocked(session, true)
}

func (u *LiveUI) loadSignPDFLocked(ctx context.Context, pdfPath string, session *pluginapi.UISession) {
	u.signErrMsg = ""
	u.signStatusMsg = ""
	u.inlineError = ""
	item := u.makeItemLocked(ctx, pdfPath, session, false)
	u.applyLoadedSignPDFLocked(item, session)
}

func (u *LiveUI) loadSignPDFAsyncLocked(ctx context.Context, pdfPath string, session *pluginapi.UISession) {
	if session == nil {
		u.loadSignPDFLocked(ctx, pdfPath, nil)
		return
	}
	u.signErrMsg = ""
	u.signStatusMsg = ""
	u.inlineError = ""
	u.stageGen++
	gen := u.stageGen
	u.probing = true
	u.probingTab = "sign"
	renderer := u.renderer
	baseCtx := u.sessionCtx
	if baseCtx == nil {
		baseCtx = ctx
	}
	probeCtx := pluginapi.WithLogger(baseCtx, u.loggerLocked(session))
	u.workerWG.Add(1)
	go func() {
		defer u.workerWG.Done()
		item := probeFileItem(probeCtx, renderer, pdfPath, "", false, nil)
		u.mu.Lock()
		if u.stageGen != gen || (u.sessionCtx != nil && u.sessionCtx.Err() != nil) {
			u.mu.Unlock()
			return
		}
		u.probing = false
		u.probingTab = ""
		u.applyLoadedSignPDFLocked(item, session)
		u.mu.Unlock()
		_ = u.renderAndSend(session)
	}()
}

func (u *LiveUI) defaultSignedOutputPathLocked() string {
	if u.signFile == nil || u.signFile.Path == "" {
		return "signed.pdf"
	}
	base := strings.TrimSuffix(filepath.Base(u.signFile.Path), filepath.Ext(u.signFile.Path)) + "-signed.pdf"
	if !u.signUseSourceDir && u.outputDir != "" {
		return filepath.Join(u.outputDir, base)
	}
	return filepath.Join(filepath.Dir(u.signFile.Path), base)
}

func (u *LiveUI) signPageDimsAtLocked(pageNum int) pageSize {
	if u.signFile != nil && pageNum >= 1 && pageNum <= len(u.signFile.PageSizes) {
		return u.signFile.PageSizes[pageNum-1]
	}
	return pageSize{W: defaultPageW, H: defaultPageH}
}
