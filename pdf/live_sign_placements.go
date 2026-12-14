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

	u.pushUndoLocked()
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
			u.pushUndoLocked()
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
			u.pushUndoLocked()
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
			u.pushUndoLocked()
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
			u.pushUndoLocked()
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
			u.pushUndoLocked()
			u.placements[i].Rotation = math.Mod(u.placements[i].Rotation+deltaDeg+360, 360)
			if math.Abs(math.Mod(math.Abs(deltaDeg), 180)-90) < 1 {
				dims := u.signPageDimsAtLocked(u.placements[i].Page)
				cx := u.placements[i].X + u.placements[i].Width/2
				cy := u.placements[i].Y + u.placements[i].Height/2
				u.placements[i].Width, u.placements[i].Height = u.placements[i].Height, u.placements[i].Width
				if dims.W > 0 && u.placements[i].Width > dims.W {
					u.placements[i].Width = dims.W
				}
				if dims.H > 0 && u.placements[i].Height > dims.H {
					u.placements[i].Height = dims.H
				}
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
			u.pushUndoLocked()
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
			u.pushUndoLocked()
			dims := u.signPageDimsAtLocked(pl.Page)
			u.pushUndoLocked()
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
	u.pushUndoLocked()
	for p := 1; p <= u.signFile.PageCount; p++ {
		if p == src.Page {
			continue
		}
		dims := u.signPageDimsAtLocked(p)
		u.pushUndoLocked()
	u.nextSigSeq++
		clone := *src
		clone.ID = fmt.Sprintf("sig_%d", u.nextSigSeq)
		clone.Page = p
		clone.Locked = false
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
	u.pushUndoLocked()
	removed := u.placements[idx]
	u.placements = append(u.placements[:idx], u.placements[idx+1:]...)
	u.activeSignID = ""
	u.releasePlacementVisualLocked(removed.ID, session)
	return true
}

func (u *LiveUI) setActivePlacementOpacityLocked(opacity float64) bool {
	if math.IsNaN(opacity) || math.IsInf(opacity, 0) {
		return false
	}
	if opacity < 0.10 {
		opacity = 0.10
	} else if opacity > 1.00 {
		opacity = 1.00
	}
	for i := range u.placements {
		if u.placements[i].ID == u.activeSignID {
			if u.placements[i].Locked {
				return false
			}
			u.pushUndoLocked()
			u.placements[i].Opacity = opacity
			return true
		}
	}
	return false
}

func (u *LiveUI) moveActivePlacementPageLocked(delta int) bool {
	if u.signFile == nil || u.signFile.PageCount == 0 {
		return false
	}
	for i := range u.placements {
		if u.placements[i].ID == u.activeSignID {
			if u.placements[i].Locked {
				return false
			}
			target := u.placements[i].Page + delta
			if target < 1 || target > u.signFile.PageCount {
				return false
			}
			u.pushUndoLocked()
			dims := u.signPageDimsAtLocked(target)
			u.placements[i].Page = target
			u.placements[i].X = min(max(u.placements[i].X, 0), max(dims.W-u.placements[i].Width, 0))
			u.placements[i].Y = min(max(u.placements[i].Y, 0), max(dims.H-u.placements[i].Height, 0))
			u.currentPage = target
			return true
		}
	}
	return false
}

func (u *LiveUI) nudgeActivePlacementLocked(dx, dy float64) bool {
	for i := range u.placements {
		if u.placements[i].ID == u.activeSignID {
			if u.placements[i].Locked {
				return false
			}
			u.pushUndoLocked()
			dims := u.signPageDimsAtLocked(u.placements[i].Page)
			u.placements[i].X = min(max(u.placements[i].X+dx, 0), max(dims.W-u.placements[i].Width, 0))
			u.placements[i].Y = min(max(u.placements[i].Y+dy, 0), max(dims.H-u.placements[i].Height, 0))
			return true
		}
	}
	return false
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
	appendAudit := u.signAuditTrail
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
		if err == nil && appendAudit {
			pagesSet := make(map[int]bool)
			var pages []int
			for _, pl := range placementsCopy {
				if !pagesSet[pl.Page] {
					pagesSet[pl.Page] = true
					pages = append(pages, pl.Page)
				}
			}
			err = pdfeng.AppendSigningAuditTrail(ctx, outPath, outPath, pdfeng.AuditTrailRecord{
				DocumentName:   filepath.Base(inPath),
				PlacementCount: len(placementsCopy),
				SignedPages:    pages,
				SignedAt:       time.Now().UTC(),
			})
		}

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
				if hErr := u.history.Add(pdfeng.HistoryItem{
					ID:          fmt.Sprintf("sign_%d", time.Now().UnixNano()),
					Operation:   "sign",
					Title:       filepath.Base(outPath),
					Summary:     fmt.Sprintf("Signed %s (%d signatures)", filepath.Base(outPath), len(placementsCopy)),
					OutputFile:  outPath,
					OutputDir:   filepath.Dir(outPath),
					Outputs:     []string{outPath},
					FileCount:   1,
					Status:      "done",
					CompletedAt: time.Now().UTC(),
				}); hErr != nil {
					log.Warn("failed to record sign history", "err", pluginapi.RedactString(hErr.Error()))
				} else {
					u.historyItems = u.history.All()
				}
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
		if err1 == nil && err2 == nil && !math.IsNaN(x) && !math.IsInf(x, 0) && !math.IsNaN(y) && !math.IsInf(y, 0) {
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
	if err1 != nil || err2 != nil || math.IsNaN(x) || math.IsInf(x, 0) || math.IsNaN(y) || math.IsInf(y, 0) {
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
	if e1 != nil || e2 != nil || e3 != nil || e4 != nil || w <= 0 || h <= 0 ||
		math.IsNaN(x) || math.IsInf(x, 0) || math.IsNaN(y) || math.IsInf(y, 0) ||
		math.IsNaN(w) || math.IsInf(w, 0) || math.IsNaN(h) || math.IsInf(h, 0) {
		return 0, 0, 0, 0, false
	}
	return x, y, w, h, true
}
