package pdf

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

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
	if u.outputDir != "" {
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

func (u *LiveUI) handleSignShortcutLocked(spec string, session *pluginapi.UISession) bool {
	if u.studio.open {
		switch strings.ToLower(strings.TrimSpace(spec)) {
		case "escape":
			u.closeStudioLocked(session)
			return true
		case "cmd+z", "ctrl+z":
			return u.handleStudioClickLocked("pdf.studio.undo", session)
		}
		return false
	}
	switch strings.ToLower(strings.TrimSpace(spec)) {
	case "escape":
		if u.activeSignID != "" {
			u.activeSignID = ""
			return true
		}
	case "l", "cmd+l", "ctrl+l":
		if !u.signExporting && u.signFile != nil {
			u.lockAspect = !u.lockAspect
			return true
		}
	case "delete", "backspace":
		if !u.signExporting && u.activeSignID != "" {
			return u.deleteActivePlacementLocked(session)
		}
	case "ctrl+d", "cmd+d":
		if !u.signExporting && u.activeSignID != "" {
			return u.duplicateActivePlacementLocked(session)
		}
	}
	return false
}

func (u *LiveUI) handleSignOrStudioEventLocked(ctx context.Context, ev pluginapi.UIEvent, session *pluginapi.UISession) bool {
	switch ev.Kind {
	case pluginapi.UIEventResize:
		if u.signExporting {
			return false
		}
		if strings.HasPrefix(ev.Node, "pdf.sign.placed_") {
			sigID := strings.TrimPrefix(ev.Node, "pdf.sign.placed_")
			x, y, w, h, ok := parseResizeRect(ev.Value)
			if !ok {
				return false
			}
			return u.resizePlacementLocked(sigID, x, y, w, h)
		}

	case pluginapi.UIEventDragEnd:
		if u.signExporting {
			return false
		}
		if strings.HasPrefix(ev.Node, "pdf.sign.placed_") {
			sigID := strings.TrimPrefix(ev.Node, "pdf.sign.placed_")
			x, y, ok := parseDragCoords(ev.Value)
			if !ok {
				return false
			}
			return u.movePlacementLocked(sigID, x, y)
		}

	case pluginapi.UIEventDrop:
		if u.signExporting {
			return false
		}
		if strings.HasPrefix(ev.Node, "page_") {
			pageNum, err := strconv.Atoi(strings.TrimPrefix(ev.Node, "page_"))
			if err != nil {
				return false
			}
			return u.handleVaultDropLocked(pageNum, ev.Value, session)
		}

	case pluginapi.UIEventStroke:
		if ev.Node == "pdf.studio.draw_canvas" {
			pts := parseStrokePoints(ev.Value)
			if len(pts) > 0 {
				col := studioInkRGBA(u.studio.inkIdx)
				w := u.studio.penWidth
				if u.studio.eraser {
					w = 14.0
				}
				stroke := pdfeng.Stroke{
					Points: pts,
					Width:  w,
					Color:  col,
					Eraser: u.studio.eraser,
				}
				u.studio.strokes = append(u.studio.strokes, stroke)
				u.appendDrawStrokePreviewLocked(stroke, session)
				return true
			}
		}

	case pluginapi.UIEventChange:
		switch ev.Node {
		case "pdf.sign.open_pdf", "pdf.sign.empty_open_pdf":
			if ev.Value != "" && !u.signExporting {
				u.loadSignPDFAsyncLocked(ctx, ev.Value, session)
				return true
			}
		case "pdf.sign.finish_sign", "pdf.sign.finish_sign_top":
			if ev.Value != "" && !u.signExporting {
				u.startSignExportLocked(ev.Value, session)
				return true
			}
		case "pdf.studio.choose_photo":
			if ev.Value != "" {
				u.loadStudioPhotoAsyncLocked(ev.Value, session)
				return true
			}
		case "pdf.studio.threshold":
			if v, err := strconv.ParseFloat(strings.TrimSpace(ev.Value), 64); err == nil {
				if v < 0.2 {
					v = 0.2
				} else if v > 0.98 {
					v = 0.98
				}
				u.studio.threshold = v
				u.schedulePhotoPreviewLocked(session)
				return true
			}
		}

	case pluginapi.UIEventSelect:
		if ev.Node == "pdf.studio.tabs" {
			if ev.Value == "photo" {
				u.studio.mode = studioModePhoto
			} else {
				u.studio.mode = studioModeDraw
			}
			return true
		}

	case pluginapi.UIEventClose:
		if ev.Node == "pdf.studio.dlg" {
			u.closeStudioLocked(session)
			return true
		}

	case pluginapi.UIEventClick:
		if u.handleStudioClickLocked(ev.Node, session) {
			return true
		}
		switch ev.Node {
		case "pdf.sign.cancel_export", "pdf.sign.cancel_export_top":
			if u.signExporting && u.signExportCancel != nil {
				u.signExportCancel()
				u.signExportProgressMsg = u.t("pdf.canceling", "Canceling...")
				return true
			}
			return false
		case "pdf.sign.dismiss_err":
			u.signErrMsg = ""
			return true
		case "pdf.sign.dismiss_export":
			u.signExportDone = false
			u.signExportErr = ""
			u.signErrMsg = ""
			return true
		}
		if u.signExporting {
			return false
		}
		switch ev.Node {
		case "pdf.sign.use_last_pdf":
			if u.lastGeneratedPDF != "" {
				if _, err := os.Stat(u.lastGeneratedPDF); err != nil {
					u.lastGeneratedPDFExists = false
					u.signErrMsg = u.t("pdf.sign_open_failed", "Failed to open PDF or PDF has no pages.")
					return true
				}
				u.loadSignPDFAsyncLocked(ctx, u.lastGeneratedPDF, session)
				return true
			}
			return false
		case "pdf.viewport":
			if u.activeTab == "sign" && u.activeSignID != "" {
				u.activeSignID = ""
				return true
			}
			return false
		case "pdf.sign.add_sig_top", "pdf.sign.vault_draw_btn":
			u.openStudioLocked(studioModeDraw, session)
			return true
		case "pdf.sign.vault_photo_btn":
			u.openStudioLocked(studioModePhoto, session)
			return true
		case "pdf.sign.sel_lock", "pdf.sign.insp_pos_lock":
			return u.toggleActivePlacementLockLocked()
		case "pdf.sign.insp_lock":
			u.lockAspect = !u.lockAspect
			return true
		case "pdf.sign.sel_rot_left", "pdf.sign.insp_rot_left":
			return u.rotateActivePlacementLocked(-90, session)
		case "pdf.sign.sel_rot_right", "pdf.sign.insp_rot_right":
			return u.rotateActivePlacementLocked(90, session)
		case "pdf.sign.sel_dup", "pdf.sign.insp_dup":
			return u.duplicateActivePlacementLocked(session)
		case "pdf.sign.insp_all_pages":
			return u.applyActivePlacementToAllPagesLocked(session)
		case "pdf.sign.sel_del", "pdf.sign.insp_del":
			return u.deleteActivePlacementLocked(session)
		case "pdf.sign.insp_ink_orig":
			return u.recolorActivePlacementLocked(pdfeng.InkOriginal, session)
		case "pdf.sign.insp_ink_black":
			return u.recolorActivePlacementLocked(pdfeng.InkBlack, session)
		case "pdf.sign.insp_ink_blue":
			return u.recolorActivePlacementLocked(pdfeng.InkBlue, session)
		case "pdf.sign.insp_ink_red":
			return u.recolorActivePlacementLocked(pdfeng.InkRed, session)
		case "pdf.sign.insp_crisp":
			return u.toggleActivePlacementCrispLocked(session)
		}

		if strings.HasPrefix(ev.Node, "pdf.sign.placed_") {
			id := strings.TrimPrefix(ev.Node, "pdf.sign.placed_")
			u.activeSignID = id
			for _, pl := range u.placements {
				if pl.ID == id {
					u.currentPage = pl.Page
					break
				}
			}
			return true
		}
		if strings.HasPrefix(ev.Node, "pdf.sign.vault_use_") {
			tok := strings.TrimPrefix(ev.Node, "pdf.sign.vault_use_")
			id := u.resolveVaultTokenLocked(tok)
			return u.placeVaultItemCenteredLocked(id, u.currentPage, session)
		}
		if strings.HasPrefix(ev.Node, "pdf.sign.vault_del_") {
			tok := strings.TrimPrefix(ev.Node, "pdf.sign.vault_del_")
			id := u.resolveVaultTokenLocked(tok)
			if u.vault != nil {
				_ = u.vault.Delete(id)
				u.syncVaultAssetsLocked(session)
				return true
			}
		}
	}
	return false
}

func (u *LiveUI) placeSignatureAtLocked(img image.Image, sourceID string, page int, x, y float64, session *pluginapi.UISession) {
	if img == nil || u.signFile == nil || u.signFile.PageCount == 0 {
		return
	}
	if page < 1 {
		page = 1
	} else if page > u.signFile.PageCount {
		page = u.signFile.PageCount
	}
	dims := u.signPageDimsAtLocked(page)
	sigW, sigH := defaultPlacementSize(img)
	x = min(max(x, 0), max(dims.W-sigW, 0))
	y = min(max(y, 0), max(dims.H-sigH, 0))

	u.nextSigSeq++
	id := fmt.Sprintf("sig_%d", u.nextSigSeq)
	pl := pdfeng.PlacedSignature{
		ID:       id,
		SourceID: sourceID,
		Page:     page,
		X:        x,
		Y:        y,
		Width:    sigW,
		Height:   sigH,
		Opacity:  1.0,
		Crop:     pdfeng.DefaultNormalizedRect(),
		InkMode:  pdfeng.InkOriginal,
		Image:    img,
	}
	u.placements = append(u.placements, pl)
	u.activeSignID = id
	u.currentPage = page
	u.refreshPlacementAssetLocked(pl, session)
}

func (u *LiveUI) placeVaultItemCenteredLocked(vaultID string, page int, session *pluginapi.UISession) bool {
	if u.vault == nil || u.signFile == nil {
		return false
	}
	_, pngBytes, err := u.vault.Get(vaultID)
	if err != nil {
		return false
	}
	img, err := png.Decode(bytes.NewReader(pngBytes))
	if err != nil {
		return false
	}
	dims := u.signPageDimsAtLocked(page)
	sigW, sigH := defaultPlacementSize(img)
	x := (dims.W - sigW) / 2
	y := dims.H*0.55 - sigH/2
	u.placeSignatureAtLocked(img, vaultID, page, x, y, session)
	return true
}

func (u *LiveUI) handleVaultDropLocked(pageNum int, raw string, session *pluginapi.UISession) bool {
	parts := strings.SplitN(raw, "|", 2)
	if len(parts) != 2 {
		return false
	}
	payload := strings.TrimSpace(parts[0])
	if !strings.HasPrefix(payload, "vault:") {
		return false
	}
	vaultID := strings.TrimPrefix(payload, "vault:")
	cx, cy, ok := parseDragCoords(parts[1])
	if !ok || u.vault == nil {
		return false
	}
	_, pngBytes, err := u.vault.Get(vaultID)
	if err != nil {
		return false
	}
	img, err := png.Decode(bytes.NewReader(pngBytes))
	if err != nil {
		return false
	}
	z := u.effectiveZoomLocked()
	sigW, sigH := defaultPlacementSize(img)
	dropX := cx/z - sigW/2
	dropY := cy/z - sigH/2
	u.placeSignatureAtLocked(img, vaultID, pageNum, dropX, dropY, session)
	return true
}

func placementVisualKey(pl pdfeng.PlacedSignature) placedVisualKey {
	var ptr uintptr
	unique := ""
	if pl.Image != nil {
		v := reflect.ValueOf(pl.Image)
		if v.Kind() == reflect.Ptr && !v.IsNil() {
			ptr = v.Pointer()
		} else {
			unique = pl.ID
		}
	}
	op := pl.Opacity
	if op <= 0 || op > 1.0 {
		op = 1.0
	}
	crop := pl.Crop
	if crop.W <= 0 || crop.H <= 0 {
		crop = pdfeng.DefaultNormalizedRect()
	}
	return placedVisualKey{
		imgPtr:  ptr,
		unique:  unique,
		inkMode: pl.InkMode,
		crisp:   pl.Crisp,
		crop:    crop,
		rot10:   int(math.Round(pl.Rotation * 10)),
		op1000:  int(math.Round(op * 1000)),
	}
}

func (u *LiveUI) releasePlacementVisualLocked(placementID string, session *pluginapi.UISession) {
	oldKey, hasOld := u.placedVisKey[placementID]
	if !hasOld {
		delete(u.placedAssets, placementID)
		return
	}
	delete(u.placedVisKey, placementID)
	delete(u.placedAssets, placementID)
	if shared, ok := u.visualAssets[oldKey]; ok {
		shared.refs--
		if shared.refs <= 0 {
			if session != nil && session.AssetsDir() != "" && shared.fileName != "" {
				_ = os.Remove(filepath.Join(session.AssetsDir(), shared.fileName))
			}
			delete(u.visualAssets, oldKey)
		}
	}
}

func (u *LiveUI) refreshPlacementAssetLocked(pl pdfeng.PlacedSignature, session *pluginapi.UISession) {
	if session == nil || session.AssetsDir() == "" || pl.Image == nil {
		return
	}
	vKey := placementVisualKey(pl)
	if oldKey, had := u.placedVisKey[pl.ID]; had && oldKey == vKey {
		if shared, ok := u.visualAssets[vKey]; ok {
			u.placedAssets[pl.ID] = shared.ref
			return
		}
	}

	u.releasePlacementVisualLocked(pl.ID, session)

	if shared, ok := u.visualAssets[vKey]; ok {
		shared.refs++
		u.placedVisKey[pl.ID] = vKey
		u.placedAssets[pl.ID] = shared.ref
		return
	}

	processed := pl.Image
	if pl.InkMode != pdfeng.InkOriginal {
		processed = pdfeng.RecolorSignature(processed, pl.InkMode)
	}
	if pl.Crisp {
		processed = pdfeng.EnhanceSignatureInk(processed)
	}
	rendered := pdfeng.RenderPlacementImage(processed, pdfeng.PlacementRenderOptions{
		Crop:        pl.Crop,
		RotationDeg: pl.Rotation,
		Opacity:     pl.Opacity,
	})
	u.assetSeq++
	fileName := fmt.Sprintf("placed-v%d.png", u.assetSeq)
	if writeAssetPNG(session.AssetsDir(), fileName, rendered) != nil {
		return
	}
	ref := "asset:" + fileName
	u.visualAssets[vKey] = &sharedPlacedAsset{
		ref:      ref,
		fileName: fileName,
		refs:     1,
	}
	u.placedVisKey[pl.ID] = vKey
	u.placedAssets[pl.ID] = ref
}

func (u *LiveUI) movePlacementLocked(id string, canvasX, canvasY float64) bool {
	z := u.effectiveZoomLocked()
	px := canvasX / z
	py := canvasY / z
	for i := range u.placements {
		if u.placements[i].ID == id {
			if u.placements[i].Locked {
				return false
			}
			dims := u.signPageDimsAtLocked(u.placements[i].Page)
			u.placements[i].X = min(max(px, 0), max(dims.W-u.placements[i].Width, 0))
			u.placements[i].Y = min(max(py, 0), max(dims.H-u.placements[i].Height, 0))
			u.activeSignID = id
			return true
		}
	}
	return false
}

func (u *LiveUI) resizePlacementLocked(id string, canvasX, canvasY, canvasW, canvasH float64) bool {
	z := u.effectiveZoomLocked()
	px := canvasX / z
	py := canvasY / z
	pw := max(canvasW/z, 16)
	ph := max(canvasH/z, 10)
	for i := range u.placements {
		if u.placements[i].ID == id {
			if u.placements[i].Locked {
				return false
			}
			dims := u.signPageDimsAtLocked(u.placements[i].Page)
			u.placements[i].X = min(max(px, 0), max(dims.W-pw, 0))
			u.placements[i].Y = min(max(py, 0), max(dims.H-ph, 0))
			u.placements[i].Width = min(pw, dims.W)
			u.placements[i].Height = min(ph, dims.H)
			u.activeSignID = id
			return true
		}
	}
	return false
}

func (u *LiveUI) toggleActivePlacementCrispLocked(session *pluginapi.UISession) bool {
	for i := range u.placements {
		if u.placements[i].ID == u.activeSignID {
			if u.placements[i].Locked {
				return false
			}
			u.placements[i].Crisp = !u.placements[i].Crisp
			u.refreshPlacementAssetLocked(u.placements[i], session)
			return true
		}
	}
	return false
}

func (u *LiveUI) toggleActivePlacementLockLocked() bool {
	for i := range u.placements {
		if u.placements[i].ID == u.activeSignID {
			u.placements[i].Locked = !u.placements[i].Locked
			return true
		}
	}
	return false
}

func (u *LiveUI) rotateActivePlacementLocked(deltaDeg float64, session *pluginapi.UISession) bool {
	for i := range u.placements {
		if u.placements[i].ID == u.activeSignID {
			if u.placements[i].Locked {
				return false
			}
			u.placements[i].Rotation = math.Mod(u.placements[i].Rotation+deltaDeg+360, 360)
			if math.Abs(math.Mod(math.Abs(deltaDeg), 180)-90) < 1 {
				dims := u.signPageDimsAtLocked(u.placements[i].Page)
				cx := u.placements[i].X + u.placements[i].Width/2
				cy := u.placements[i].Y + u.placements[i].Height/2
				u.placements[i].Width, u.placements[i].Height = u.placements[i].Height, u.placements[i].Width
				u.placements[i].X = min(max(cx-u.placements[i].Width/2, 0), max(dims.W-u.placements[i].Width, 0))
				u.placements[i].Y = min(max(cy-u.placements[i].Height/2, 0), max(dims.H-u.placements[i].Height, 0))
			}
			u.refreshPlacementAssetLocked(u.placements[i], session)
			return true
		}
	}
	return false
}

func (u *LiveUI) recolorActivePlacementLocked(mode pdfeng.InkColorMode, session *pluginapi.UISession) bool {
	for i := range u.placements {
		if u.placements[i].ID == u.activeSignID {
			if u.placements[i].Locked {
				return false
			}
			u.placements[i].InkMode = mode
			u.refreshPlacementAssetLocked(u.placements[i], session)
			return true
		}
	}
	return false
}

func (u *LiveUI) duplicateActivePlacementLocked(session *pluginapi.UISession) bool {
	for _, pl := range u.placements {
		if pl.ID == u.activeSignID {
			dims := u.signPageDimsAtLocked(pl.Page)
			u.nextSigSeq++
			clone := pl
			clone.ID = fmt.Sprintf("sig_%d", u.nextSigSeq)
			clone.Locked = false
			clone.X = min(pl.X+16, max(dims.W-pl.Width, 0))
			clone.Y = min(pl.Y+16, max(dims.H-pl.Height, 0))
			u.placements = append(u.placements, clone)
			u.activeSignID = clone.ID
			u.refreshPlacementAssetLocked(clone, session)
			return true
		}
	}
	return false
}

func (u *LiveUI) applyActivePlacementToAllPagesLocked(session *pluginapi.UISession) bool {
	if u.signFile == nil {
		return false
	}
	var src *pdfeng.PlacedSignature
	for i := range u.placements {
		if u.placements[i].ID == u.activeSignID {
			copyPl := u.placements[i]
			src = &copyPl
			break
		}
	}
	if src == nil {
		return false
	}
	for p := 1; p <= u.signFile.PageCount; p++ {
		if p == src.Page {
			continue
		}
		dims := u.signPageDimsAtLocked(p)
		u.nextSigSeq++
		clone := *src
		clone.ID = fmt.Sprintf("sig_%d", u.nextSigSeq)
		clone.Page = p
		clone.Width = min(clone.Width, dims.W)
		clone.Height = min(clone.Height, dims.H)
		clone.X = min(max(clone.X, 0), max(dims.W-clone.Width, 0))
		clone.Y = min(max(clone.Y, 0), max(dims.H-clone.Height, 0))
		u.placements = append(u.placements, clone)
		u.refreshPlacementAssetLocked(clone, session)
	}
	return true
}

func (u *LiveUI) deleteActivePlacementLocked(session *pluginapi.UISession) bool {
	if u.activeSignID == "" {
		return false
	}
	idx := slices.IndexFunc(u.placements, func(pl pdfeng.PlacedSignature) bool {
		return pl.ID == u.activeSignID
	})
	if idx < 0 || u.placements[idx].Locked {
		return false
	}
	removed := u.placements[idx]
	u.placements = append(u.placements[:idx], u.placements[idx+1:]...)
	u.activeSignID = ""
	u.releasePlacementVisualLocked(removed.ID, session)
	return true
}

func (u *LiveUI) startSignExportLocked(outPath string, session *pluginapi.UISession) {
	if u.signFile == nil || u.signFile.Path == "" || len(u.placements) == 0 || u.signExporting {
		return
	}
	if u.signExportCancel != nil {
		u.signExportCancel()
	}
	baseCtx := u.sessionCtx
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	log := u.loggerLocked(session)
	ctx, cancel := context.WithCancel(pluginapi.WithLogger(baseCtx, log))
	u.signExportCancel = cancel
	u.signExportGen++
	gen := u.signExportGen
	u.signExporting = true
	u.signExportDone = false
	u.signExportErr = ""
	u.signExportPath = outPath
	u.signExportProgress = 5
	u.signExportProgressMsg = u.t("pdfsign.signing_progress", "Signing PDF...")

	inPath := u.signFile.Path
	placementsCopy := make([]pdfeng.PlacedSignature, len(u.placements))
	copy(placementsCopy, u.placements)
	start := time.Now()
	log.Info("sign export started", "file", filepath.Base(inPath), "placements", len(placementsCopy))

	u.workerWG.Add(1)
	go func() {
		defer u.workerWG.Done()
		defer cancel()
		lastEmit := time.Now()
		err := pdfeng.SignPDF(ctx, pdfeng.SignRequest{
			InFile:     inPath,
			OutFile:    outPath,
			Signatures: placementsCopy,
		}, func(done float64, msg string) {
			pct := min(max(done*100, 0), 100)
			now := time.Now()
			if now.Sub(lastEmit) < 100*time.Millisecond && pct < 95 {
				return
			}
			lastEmit = now
			u.mu.Lock()
			if u.signExportGen != gen {
				u.mu.Unlock()
				return
			}
			u.signExportProgress = pct
			if msg != "" {
				u.signExportProgressMsg = msg
			}
			u.mu.Unlock()
			_ = u.renderAndSend(session)
		})

		u.mu.Lock()
		if u.signExportGen != gen || (u.sessionCtx != nil && u.sessionCtx.Err() != nil) {
			u.mu.Unlock()
			return
		}
		u.signExporting = false
		u.signExportCancel = nil
		if err != nil {
			u.signExportErr = u.mapPDFErrorLocked(err)
			u.signExportProgress = 0
			u.signExportProgressMsg = ""
		} else {
			u.signExportProgress = 100
			u.signExportProgressMsg = ""
			u.signExportDone = true
			if u.history != nil {
				_ = u.history.Add(pdfeng.HistoryItem{
					ID:          fmt.Sprintf("sign_%d", time.Now().UnixNano()),
					Operation:   "sign",
					Summary:     fmt.Sprintf("Signed %s (%d signatures)", filepath.Base(outPath), len(placementsCopy)),
					OutputFile:  outPath,
					FileCount:   1,
					CompletedAt: time.Now(),
				})
			}
		}
		u.mu.Unlock()

		dur := time.Since(start).Milliseconds()
		if err != nil {
			if errors.Is(err, context.Canceled) {
				log.Warn("sign export canceled", "file", filepath.Base(inPath), "duration_ms", dur)
			} else {
				log.Error("sign export failed", "file", filepath.Base(inPath), "duration_ms", dur, "err", pluginapi.RedactString(err.Error()))
			}
		} else {
			log.Info("sign export completed", "file", filepath.Base(inPath), "output", filepath.Base(outPath), "duration_ms", dur)
		}

		_ = u.renderAndSend(session)
	}()
}

func defaultPlacementSize(img image.Image) (float64, float64) {
	b := img.Bounds()
	w, h := float64(b.Dx()), float64(b.Dy())
	if w <= 0 || h <= 0 {
		return 140, 60
	}
	targetW := 140.0
	scale := targetW / w
	targetH := h * scale
	if targetH > 90 {
		targetH = 90
		targetW = w * (targetH / h)
	}
	if targetW < 32 {
		targetW = 32
	}
	if targetH < 18 {
		targetH = 18
	}
	return targetW, targetH
}

func writeAssetBytes(dir, name string, data []byte) error {
	if dir == "" || len(data) == 0 {
		return nil
	}
	tmp, err := os.CreateTemp(dir, ".tmp-*.png")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	final := filepath.Join(dir, name)
	if err := os.Rename(tmpPath, final); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

func studioInkRGBA(idx int) color.RGBA {
	switch idx {
	case 1:
		return color.RGBA{R: 20, G: 50, B: 180, A: 255}
	case 2:
		return color.RGBA{R: 185, G: 28, B: 28, A: 255}
	default:
		return color.RGBA{R: 20, G: 20, B: 20, A: 255}
	}
}

func studioInkToken(idx int) string {
	switch idx {
	case 1:
		return "blue_ink"
	case 2:
		return "danger"
	default:
		return "ink"
	}
}

func parseStrokePoints(raw string) []pdfeng.Point {
	parts := strings.Split(raw, ";")
	pts := make([]pdfeng.Point, 0, len(parts))
	for _, part := range parts {
		xy := strings.SplitN(part, ",", 2)
		if len(xy) != 2 {
			continue
		}
		x, err1 := strconv.ParseFloat(strings.TrimSpace(xy[0]), 64)
		y, err2 := strconv.ParseFloat(strings.TrimSpace(xy[1]), 64)
		if err1 == nil && err2 == nil {
			pts = append(pts, pdfeng.Point{X: x, Y: y})
		}
	}
	return pts
}

func parseDragCoords(raw string) (float64, float64, bool) {
	xy := strings.SplitN(raw, ",", 2)
	if len(xy) != 2 {
		return 0, 0, false
	}
	x, err1 := strconv.ParseFloat(strings.TrimSpace(xy[0]), 64)
	y, err2 := strconv.ParseFloat(strings.TrimSpace(xy[1]), 64)
	if err1 != nil || err2 != nil {
		return 0, 0, false
	}
	return x, y, true
}

func parseResizeRect(raw string) (float64, float64, float64, float64, bool) {
	parts := strings.SplitN(raw, ",", 4)
	if len(parts) != 4 {
		return 0, 0, 0, 0, false
	}
	x, e1 := strconv.ParseFloat(strings.TrimSpace(parts[0]), 64)
	y, e2 := strconv.ParseFloat(strings.TrimSpace(parts[1]), 64)
	w, e3 := strconv.ParseFloat(strings.TrimSpace(parts[2]), 64)
	h, e4 := strconv.ParseFloat(strings.TrimSpace(parts[3]), 64)
	if e1 != nil || e2 != nil || e3 != nil || e4 != nil || w <= 0 || h <= 0 {
		return 0, 0, 0, 0, false
	}
	return x, y, w, h, true
}
