package pdf

import (
	"context"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	"os"
	"path/filepath"
	"strings"
	"time"

	pdfeng "github.com/seiortech/mtools-plugin-pdf/internal/pdf"
	"github.com/seiortech/mtools-sdk/pluginapi"
	_ "golang.org/x/image/webp"
)

const (
	studioCanvasW         = 560
	studioCanvasH         = 240
	studioModeDraw        = 0
	studioModePhoto       = 1
	maxStudioDecodePixels = 64_000_000
	maxStudioRawPhotoDim  = 2048
)

type studioState struct {
	open            bool
	mode            int // 0=Draw, 1=Photo
	inkIdx          int // 0=Black, 1=Blue, 2=Red
	eraser          bool
	penWidth        float64
	strokes         []pdfeng.Stroke
	redoStrokes     []pdfeng.Stroke
	sigName         string
	drawCanvas      *image.NRGBA
	drawSeq         int
	drawPreviewRef  string
	drawPreviewFile string
	canvasW         int
	canvasH         int

	photoPath        string
	rawPhoto         image.Image
	photoThumb       image.Image
	photoLoading     bool
	threshold        float64
	contrast         float64
	photoInk         pdfeng.InkColorMode
	photoCrisp       bool
	photoResult      *image.NRGBA
	photoSeq         int
	photoPreviewRef  string
	photoPreviewFile string
	photoDebounce    *time.Timer
	photoGen         uint64
}

func (u *LiveUI) openStudioLocked(mode int, session *pluginapi.UISession) {
	u.studio.open = true
	u.studio.mode = mode
	u.signErrMsg = ""
	if u.studio.drawPreviewRef == "" {
		u.refreshDrawPreviewLocked(session)
	}
	u.loggerLocked(session).Debug("signature studio opened", "mode", mode)
}

func (u *LiveUI) closeStudioLocked(session *pluginapi.UISession) {
	u.studio.open = false
	u.signErrMsg = ""
	if u.studio.photoDebounce != nil {
		u.studio.photoDebounce.Stop()
		u.studio.photoDebounce = nil
	}
	u.studio.photoGen++
	u.studio.strokes = nil
	u.studio.redoStrokes = nil
	u.studio.sigName = ""
	u.studio.rawPhoto = nil
	u.studio.photoThumb = nil
	u.studio.photoResult = nil
	u.studio.photoPath = ""
	u.studio.drawCanvas = nil
	if session != nil && session.AssetsDir() != "" {
		if u.studio.photoPreviewFile != "" {
			_ = os.Remove(filepath.Join(session.AssetsDir(), u.studio.photoPreviewFile))
		}
		if u.studio.drawPreviewFile != "" {
			_ = os.Remove(filepath.Join(session.AssetsDir(), u.studio.drawPreviewFile))
		}
	}
	u.studio.photoPreviewFile = ""
	u.studio.photoPreviewRef = ""
	u.studio.drawPreviewFile = ""
	u.studio.drawPreviewRef = ""
}

func (u *LiveUI) handleStudioClickLocked(nodeID string, session *pluginapi.UISession) bool {
	if !u.studio.open {
		return false
	}
	switch nodeID {
	case "pdf.studio.cancel":
		u.closeStudioLocked(session)
		return true
	case "pdf.studio.swatch_black":
		u.studio.inkIdx = 0
		u.studio.eraser = false
		return true
	case "pdf.studio.swatch_blue":
		u.studio.inkIdx = 1
		u.studio.eraser = false
		return true
	case "pdf.studio.swatch_red":
		u.studio.inkIdx = 2
		u.studio.eraser = false
		return true
	case "pdf.studio.eraser":
		u.studio.eraser = !u.studio.eraser
		return true
	case "pdf.studio.undo":
		if len(u.studio.strokes) > 0 {
			last := u.studio.strokes[len(u.studio.strokes)-1]
			u.studio.strokes = u.studio.strokes[:len(u.studio.strokes)-1]
			u.studio.redoStrokes = append(u.studio.redoStrokes, last)
			u.studio.drawCanvas = nil
			u.refreshDrawPreviewLocked(session)
			return true
		}
		return false
	case "pdf.studio.redo":
		if len(u.studio.redoStrokes) > 0 {
			last := u.studio.redoStrokes[len(u.studio.redoStrokes)-1]
			u.studio.redoStrokes = u.studio.redoStrokes[:len(u.studio.redoStrokes)-1]
			u.studio.strokes = append(u.studio.strokes, last)
			u.studio.drawCanvas = nil
			u.refreshDrawPreviewLocked(session)
			return true
		}
		return false
	case "pdf.studio.clear":
		if len(u.studio.strokes) > 0 || len(u.studio.redoStrokes) > 0 {
			u.studio.strokes = nil
			u.studio.redoStrokes = nil
			u.studio.drawCanvas = nil
			u.refreshDrawPreviewLocked(session)
			return true
		}
		return false
	case "pdf.studio.photo_ink_orig":
		u.studio.photoInk = pdfeng.InkOriginal
		u.recomputePhotoPreviewLocked(session)
		return true
	case "pdf.studio.photo_ink_black":
		u.studio.photoInk = pdfeng.InkBlack
		u.recomputePhotoPreviewLocked(session)
		return true
	case "pdf.studio.photo_ink_blue":
		u.studio.photoInk = pdfeng.InkBlue
		u.recomputePhotoPreviewLocked(session)
		return true
	case "pdf.studio.photo_ink_red":
		u.studio.photoInk = pdfeng.InkRed
		u.recomputePhotoPreviewLocked(session)
		return true
	case "pdf.studio.photo_crisp":
		u.studio.photoCrisp = !u.studio.photoCrisp
		u.recomputePhotoPreviewLocked(session)
		return true
	case "pdf.studio.save_vault":
		return u.commitStudioLocked(true, false, session)
	case "pdf.studio.place_sig":
		return u.commitStudioLocked(false, true, session)
	case "pdf.studio.save_and_place":
		return u.commitStudioLocked(true, true, session)
	}
	return false
}

func (u *LiveUI) appendDrawStrokePreviewLocked(stroke pdfeng.Stroke, session *pluginapi.UISession) {
	if u.studio.drawCanvas == nil {
		u.studio.drawCanvas = pdfeng.RenderStrokesToImage(studioCanvasW, studioCanvasH, u.studio.strokes)
	} else {
		pdfeng.RenderStrokeOnto(u.studio.drawCanvas, stroke)
	}
	u.publishDrawCanvasLocked(session)
}

func (u *LiveUI) refreshDrawPreviewLocked(session *pluginapi.UISession) {
	u.studio.drawCanvas = pdfeng.RenderStrokesToImage(studioCanvasW, studioCanvasH, u.studio.strokes)
	u.publishDrawCanvasLocked(session)
}

func (u *LiveUI) publishDrawCanvasLocked(session *pluginapi.UISession) {
	if session == nil || session.AssetsDir() == "" || u.studio.drawCanvas == nil {
		return
	}
	u.studio.drawSeq++
	fileName := fmt.Sprintf("studio-draw-%d.png", u.studio.drawSeq)
	if writeAssetPNG(session.AssetsDir(), fileName, u.studio.drawCanvas) != nil {
		return
	}
	if u.studio.drawPreviewFile != "" {
		_ = os.Remove(filepath.Join(session.AssetsDir(), u.studio.drawPreviewFile))
	}
	u.studio.drawPreviewFile = fileName
	u.studio.drawPreviewRef = "asset:" + fileName
}

func (u *LiveUI) loadStudioPhotoAsyncLocked(photoPath string, session *pluginapi.UISession) {
	if session == nil {
		u.loadStudioPhotoLocked(photoPath, nil)
		return
	}
	u.signErrMsg = ""
	if u.studio.photoDebounce != nil {
		u.studio.photoDebounce.Stop()
		u.studio.photoDebounce = nil
	}
	u.studio.photoGen++
	u.studio.photoLoading = true
	gen := u.studio.photoGen
	sCtx := u.sessionCtx
	log := u.loggerLocked(session).With("component", "studio")
	u.workerWG.Add(1)
	go func() {
		defer u.workerWG.Done()
		cfgFile, err := os.Open(photoPath)
		if err != nil {
			u.mu.Lock()
			u.studio.photoLoading = false
			u.loggerLocked(session).Warn("studio photo open failed", "file", filepath.Base(photoPath), "err", pluginapi.RedactString(err.Error()))
			if u.studio.photoGen == gen && (sCtx == nil || sCtx.Err() == nil) {
				u.signErrMsg = u.t("pdfsign.err_open_image", "Could not open the selected image file.")
			}
			u.mu.Unlock()
			_ = u.renderAndSend(session)
			return
		}
		cfg, _, cfgErr := image.DecodeConfig(cfgFile)
		_ = cfgFile.Close()
		if cfgErr != nil || cfg.Width <= 0 || cfg.Height <= 0 {
			u.mu.Lock()
			u.studio.photoLoading = false
			u.loggerLocked(session).Warn("studio photo decode config failed", "file", filepath.Base(photoPath))
			if u.studio.photoGen == gen && (sCtx == nil || sCtx.Err() == nil) {
				u.signErrMsg = u.t("pdfsign.err_unsupported_image", "Unsupported or corrupted image file.")
			}
			u.mu.Unlock()
			_ = u.renderAndSend(session)
			return
		}
		if int64(cfg.Width)*int64(cfg.Height) > maxStudioDecodePixels {
			u.mu.Lock()
			u.studio.photoLoading = false
			u.loggerLocked(session).Warn("studio photo exceeds max pixels", "file", filepath.Base(photoPath))
			if u.studio.photoGen == gen && (sCtx == nil || sCtx.Err() == nil) {
				u.signErrMsg = u.t("pdfsign.err_image_too_large", "Image is too large (exceeds 64 megapixels).")
			}
			u.mu.Unlock()
			_ = u.renderAndSend(session)
			return
		}
		f, err := os.Open(photoPath)
		if err != nil {
			u.mu.Lock()
			u.studio.photoLoading = false
			if u.studio.photoGen == gen && (sCtx == nil || sCtx.Err() == nil) {
				u.signErrMsg = u.t("pdfsign.err_open_image", "Could not open the selected image file.")
			}
			u.mu.Unlock()
			_ = u.renderAndSend(session)
			return
		}
		img, _, decErr := image.Decode(f)
		_ = f.Close()
		if decErr != nil || img == nil {
			u.mu.Lock()
			u.studio.photoLoading = false
			u.loggerLocked(session).Warn("studio photo decode failed", "file", filepath.Base(photoPath))
			if u.studio.photoGen == gen && (sCtx == nil || sCtx.Err() == nil) {
				u.signErrMsg = u.t("pdfsign.err_unsupported_image", "Unsupported or corrupted image file.")
			}
			u.mu.Unlock()
			_ = u.renderAndSend(session)
			return
		}

		bounded := pdfeng.DownscaleToMaxDim(img, maxStudioRawPhotoDim)
		thumb := pdfeng.DownscaleToMaxDim(bounded, 1024)

		u.mu.Lock()
		u.studio.photoLoading = false
		if u.studio.photoGen != gen || !u.studio.open || (sCtx != nil && sCtx.Err() != nil) {
			u.mu.Unlock()
			return
		}
		u.studio.photoPath = photoPath
		u.studio.rawPhoto = bounded
		u.studio.photoThumb = thumb
		u.studio.mode = studioModePhoto
		log.Debug("loaded studio photo", "file", filepath.Base(photoPath), "w", cfg.Width, "h", cfg.Height)
		u.recomputePhotoPreviewLocked(session)
		u.mu.Unlock()
		_ = u.renderAndSend(session)
	}()
}

func (u *LiveUI) loadStudioPhotoLocked(photoPath string, session *pluginapi.UISession) {
	u.signErrMsg = ""
	cfgFile, err := os.Open(photoPath)
	if err != nil {
		u.signErrMsg = u.t("pdfsign.err_open_image", "Could not open the selected image file.")
		return
	}
	cfg, _, cfgErr := image.DecodeConfig(cfgFile)
	_ = cfgFile.Close()
	if cfgErr != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		u.signErrMsg = u.t("pdfsign.err_unsupported_image", "Unsupported or corrupted image file.")
		return
	}
	if int64(cfg.Width)*int64(cfg.Height) > maxStudioDecodePixels {
		u.signErrMsg = u.t("pdfsign.err_image_too_large", "Image is too large (exceeds 64 megapixels).")
		return
	}

	f, err := os.Open(photoPath)
	if err != nil {
		u.signErrMsg = u.t("pdfsign.err_open_image", "Could not open the selected image file.")
		return
	}
	defer f.Close()
	img, _, err := image.Decode(f)
	if err != nil {
		u.signErrMsg = u.t("pdfsign.err_unsupported_image", "Unsupported or corrupted image file.")
		return
	}
	bounded := pdfeng.DownscaleToMaxDim(img, maxStudioRawPhotoDim)
	u.studio.photoPath = photoPath
	u.studio.rawPhoto = bounded
	u.studio.photoThumb = pdfeng.DownscaleToMaxDim(bounded, 1024)
	u.studio.mode = studioModePhoto
	u.recomputePhotoPreviewLocked(session)
}

func (u *LiveUI) schedulePhotoPreviewLocked(session *pluginapi.UISession) {
	if u.studio.rawPhoto == nil {
		return
	}
	if u.studio.photoDebounce != nil {
		u.studio.photoDebounce.Stop()
	}
	u.studio.photoGen++
	u.studio.photoLoading = true
	gen := u.studio.photoGen
	sCtx := u.sessionCtx
	u.studio.photoDebounce = time.AfterFunc(40*time.Millisecond, func() {
		u.mu.Lock()
		if u.closed || (u.sessionCtx != nil && u.sessionCtx.Err() != nil) {
			u.mu.Unlock()
			return
		}
		u.workerWG.Add(1)
		u.mu.Unlock()
		defer u.workerWG.Done()
		u.runPhotoPreviewWorker(gen, sCtx, session)
	})
}

func (u *LiveUI) runPhotoPreviewWorker(gen uint64, sCtx context.Context, session *pluginapi.UISession) {
	u.mu.Lock()
	if u.studio.photoGen != gen || !u.studio.open || u.studio.rawPhoto == nil || (sCtx != nil && sCtx.Err() != nil) {
		u.mu.Unlock()
		return
	}
	src := u.studio.photoThumb
	if src == nil {
		src = u.studio.rawPhoto
	}
	opts := pdfeng.PhotoProcessOptions{
		Threshold:  u.studio.threshold,
		Contrast:   u.studio.contrast,
		InkMode:    u.studio.photoInk,
		Crop:       pdfeng.DefaultNormalizedRect(),
		EnhanceInk: u.studio.photoCrisp,
	}
	assetsDir := ""
	if session != nil {
		assetsDir = session.AssetsDir()
	}
	u.studio.photoSeq++
	fileName := fmt.Sprintf("studio-photo-%d.png", u.studio.photoSeq)
	u.mu.Unlock()

	res := pdfeng.AutoTrimAlphaBounds(pdfeng.RemoveBackground(src, opts), 8)
	var wroteFile bool
	if assetsDir != "" {
		if writeAssetPNG(assetsDir, fileName, res) == nil {
			wroteFile = true
		}
	}

	u.mu.Lock()
	if u.studio.photoGen != gen || !u.studio.open || u.studio.rawPhoto == nil || (sCtx != nil && sCtx.Err() != nil) {
		u.mu.Unlock()
		if wroteFile && assetsDir != "" {
			_ = os.Remove(filepath.Join(assetsDir, fileName))
		}
		return
	}
	u.studio.photoResult = res
	if wroteFile {
		if u.studio.photoPreviewFile != "" && assetsDir != "" {
			_ = os.Remove(filepath.Join(assetsDir, u.studio.photoPreviewFile))
		}
		u.studio.photoPreviewFile = fileName
		u.studio.photoPreviewRef = "asset:" + fileName
	}
	u.mu.Unlock()

	_ = u.renderAndSend(session)
}

func (u *LiveUI) recomputePhotoPreviewLocked(session *pluginapi.UISession) {
	if u.studio.rawPhoto == nil {
		return
	}
	if u.studio.photoDebounce != nil {
		u.studio.photoDebounce.Stop()
		u.studio.photoDebounce = nil
	}
	u.studio.photoGen++
	if session != nil {
		gen := u.studio.photoGen
		sCtx := u.sessionCtx
		u.workerWG.Add(1)
		go func() {
			defer u.workerWG.Done()
			u.runPhotoPreviewWorker(gen, sCtx, session)
		}()
		return
	}
	src := u.studio.photoThumb
	if src == nil {
		src = u.studio.rawPhoto
	}
	opts := pdfeng.PhotoProcessOptions{
		Threshold:  u.studio.threshold,
		Contrast:   u.studio.contrast,
		InkMode:    u.studio.photoInk,
		Crop:       pdfeng.DefaultNormalizedRect(),
		EnhanceInk: u.studio.photoCrisp,
	}
	res := pdfeng.AutoTrimAlphaBounds(pdfeng.RemoveBackground(src, opts), 8)
	u.studio.photoResult = res
}

func (u *LiveUI) studioHasResultLocked() bool {
	if u.studio.mode == studioModePhoto {
		return u.studio.rawPhoto != nil
	}
	return len(u.studio.strokes) > 0
}

func (u *LiveUI) buildFinalStudioImageLocked() (*image.NRGBA, string) {
	if u.studio.mode == studioModePhoto {
		if u.studio.rawPhoto == nil {
			return nil, ""
		}
		opts := pdfeng.PhotoProcessOptions{
			Threshold:  u.studio.threshold,
			Contrast:   u.studio.contrast,
			InkMode:    u.studio.photoInk,
			Crop:       pdfeng.DefaultNormalizedRect(),
			EnhanceInk: u.studio.photoCrisp,
		}
		return pdfeng.AutoTrimAlphaBounds(pdfeng.RemoveBackground(u.studio.rawPhoto, opts), 8), "photo"
	}
	if len(u.studio.strokes) == 0 {
		return nil, ""
	}
	raw := u.studio.drawCanvas
	if raw == nil {
		raw = pdfeng.RenderStrokesToImage(studioCanvasW, studioCanvasH, u.studio.strokes)
	}
	return pdfeng.AutoTrimAlphaBounds(raw, 8), "drawn"
}

func (u *LiveUI) commitStudioLocked(saveToVault, placeOnPage bool, session *pluginapi.UISession) bool {
	if placeOnPage && !saveToVault && u.signFile == nil {
		u.signErrMsg = u.t("pdfsign.err_no_pdf_open", "Open a PDF document first to place a signature, or save to Vault.")
		return true
	}
	img, kind := u.buildFinalStudioImageLocked()
	if img == nil {
		return false
	}

	var sourceID string
	if saveToVault && u.vault != nil {
		pngBytes, err := pdfeng.EncodePNGToBytes(img)
		if err != nil {
			u.signErrMsg = u.t("pdfsign.err_encode_sig", "Failed to encode signature image.")
			return true
		}
		b := img.Bounds()
		item, err := u.vault.Save(strings.TrimSpace(u.studio.sigName), kind, b.Dx(), b.Dy(), pngBytes)
		if err != nil {
			if errors.Is(err, pdfeng.ErrVaultFull) {
				u.signErrMsg = u.t("pdfsign.vault_limit_reached", "Vault limit reached (max 10 signatures).")
			} else {
				u.signErrMsg = fmt.Sprintf(u.t("pdfsign.vault_save_failed", "Failed to save signature: %s"), pluginapi.RedactString(err.Error()))
			}
			return true
		}
		sourceID = item.ID
		u.syncVaultAssetsLocked(session)
		u.loggerLocked(session).With("component", "studio").Info("signature saved to vault", "kind", kind)
	}

	if placeOnPage && u.signFile != nil {
		dims := u.signPageDimsAtLocked(u.currentPage)
		sigW, sigH := defaultPlacementSize(img)
		x := (dims.W - sigW) / 2
		y := dims.H*0.55 - sigH/2
		u.placeSignatureAtLocked(img, sourceID, u.currentPage, x, y, session)
	}

	u.closeStudioLocked(session)
	return true
}
