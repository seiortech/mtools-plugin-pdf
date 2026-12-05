package pdf

import (
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	"os"
	"path/filepath"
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
	drawCanvas      *image.NRGBA
	drawSeq         int
	drawPreviewRef  string
	drawPreviewFile string

	photoPath        string
	rawPhoto         image.Image
	photoThumb       image.Image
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
	if u.studio.drawPreviewRef == "" {
		u.refreshDrawPreviewLocked(session)
	}
}

func (u *LiveUI) closeStudioLocked(session *pluginapi.UISession) {
	u.studio.open = false
	if u.studio.photoDebounce != nil {
		u.studio.photoDebounce.Stop()
		u.studio.photoDebounce = nil
	}
	u.studio.photoGen++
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
			u.studio.strokes = u.studio.strokes[:len(u.studio.strokes)-1]
			u.studio.drawCanvas = nil
			u.refreshDrawPreviewLocked(session)
			return true
		}
		return false
	case "pdf.studio.clear":
		if len(u.studio.strokes) > 0 {
			u.studio.strokes = nil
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
	case "pdf.studio.photo_crisp":
		u.studio.photoCrisp = !u.studio.photoCrisp
		u.recomputePhotoPreviewLocked(session)
		return true
	case "pdf.studio.save_vault":
		return u.commitStudioLocked(true, false, session)
	case "pdf.studio.place_sig":
		return u.commitStudioLocked(false, true, session)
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

func (u *LiveUI) loadStudioPhotoLocked(photoPath string, session *pluginapi.UISession) {
	u.signErrMsg = ""
	cfgFile, err := os.Open(photoPath)
	if err != nil {
		u.signErrMsg = fmt.Sprintf("Failed to open image: %v", err)
		return
	}
	cfg, _, cfgErr := image.DecodeConfig(cfgFile)
	_ = cfgFile.Close()
	if cfgErr != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		u.signErrMsg = fmt.Sprintf("Unsupported image file: %v", cfgErr)
		return
	}
	if int64(cfg.Width)*int64(cfg.Height) > maxStudioDecodePixels {
		u.signErrMsg = "Image is too large (exceeds 64 megapixels)."
		return
	}

	f, err := os.Open(photoPath)
	if err != nil {
		u.signErrMsg = fmt.Sprintf("Failed to open image: %v", err)
		return
	}
	defer f.Close()
	img, _, err := image.Decode(f)
	if err != nil {
		u.signErrMsg = fmt.Sprintf("Unsupported image file: %v", err)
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
	gen := u.studio.photoGen
	u.studio.photoDebounce = time.AfterFunc(40*time.Millisecond, func() {
		u.mu.Lock()
		if u.studio.photoGen != gen || !u.studio.open || u.studio.rawPhoto == nil {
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
		if u.studio.photoGen != gen || !u.studio.open || u.studio.rawPhoto == nil {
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
	})
}

func (u *LiveUI) recomputePhotoPreviewLocked(session *pluginapi.UISession) {
	if u.studio.rawPhoto == nil {
		return
	}
	u.studio.photoGen++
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
	if session == nil || session.AssetsDir() == "" {
		return
	}
	u.studio.photoSeq++
	fileName := fmt.Sprintf("studio-photo-%d.png", u.studio.photoSeq)
	if writeAssetPNG(session.AssetsDir(), fileName, res) != nil {
		return
	}
	if u.studio.photoPreviewFile != "" {
		_ = os.Remove(filepath.Join(session.AssetsDir(), u.studio.photoPreviewFile))
	}
	u.studio.photoPreviewFile = fileName
	u.studio.photoPreviewRef = "asset:" + fileName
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
	img, kind := u.buildFinalStudioImageLocked()
	if img == nil {
		return false
	}

	var sourceID string
	if saveToVault && u.vault != nil {
		pngBytes, err := pdfeng.EncodePNGToBytes(img)
		if err != nil {
			u.signErrMsg = fmt.Sprintf("Failed to encode signature: %v", err)
			return true
		}
		b := img.Bounds()
		item, err := u.vault.Save("", kind, b.Dx(), b.Dy(), pngBytes)
		if err != nil {
			u.signErrMsg = u.t("pdfsign.vault_limit_reached", "Vault limit reached (max 10 signatures).")
			return true
		}
		sourceID = item.ID
		u.syncVaultAssetsLocked(session)
	}

	if placeOnPage && u.signFile != nil {
		dims := u.signPageDimsAtLocked(u.currentPage)
		sigW, sigH := defaultPlacementSize(img)
		x := (dims.W - sigW) / 2
		y := dims.H*0.55 - sigH/2
		u.placeSignatureAtLocked(img, sourceID, u.currentPage, x, y, session)
	}

	u.studio.strokes = nil
	u.closeStudioLocked(session)
	return true
}

func (u *LiveUI) buildStudioDialogLocked() pluginapi.UINode {
	activeTab := "draw"
	if u.studio.mode == studioModePhoto {
		activeTab = "photo"
	}
	hasResult := u.studioHasResultLocked()
	vaultFull := u.vault != nil && u.vault.Count() >= pdfeng.MaxSavedSignatures

	var modeBody pluginapi.UINode
	if u.studio.mode == studioModePhoto {
		modeBody = u.buildStudioPhotoBodyLocked()
	} else {
		modeBody = u.buildStudioDrawBodyLocked()
	}

	return liveNode("pdf.studio.dlg", pluginapi.UINodeDialog, pluginapi.UIDialogProps{
		Title:       u.t("pdfsign.studio_title", "Signature Studio"),
		Subtitle:    u.t("pdfsign.studio_subtitle", "Draw your signature or upload a photo with automatic background removal"),
		Open:        true,
		Width:       640,
		MaxWidth:    680,
		BorderWidth: 3,
		Shadow:      [2]int{6, 6},
		Padding:     20,
	},
		liveNode("pdf.studio.tabs", pluginapi.UINodeTabs, pluginapi.UITabsProps{
			Active: activeTab,
			Tabs: []pluginapi.SurfaceOption{
				{Value: "draw", Label: u.t("pdfsign.tab_draw", "Draw Signature")},
				{Value: "photo", Label: u.t("pdfsign.tab_photo", "Photo Signature")},
			},
		}),
		modeBody,
		liveNode("pdf.studio.footer", pluginapi.UINodeRow, pluginapi.UIContainerProps{
			Justify: "between",
			Align:   "center",
		},
			liveNode("pdf.studio.cancel", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:   u.t("pdf.btn_cancel", "Cancel"),
				Variant: "secondary",
			}),
			liveNode("pdf.studio.footer_right", pluginapi.UINodeRow, pluginapi.UIContainerProps{
				Gap:         8,
				Align:       "center",
				NoFillWidth: true,
			},
				liveNode("pdf.studio.save_vault", pluginapi.UINodeButton, pluginapi.UIButtonProps{
					Label:    u.t("pdfsign.btn_save_vault", "Save to Vault"),
					Variant:  "secondary",
					Disabled: !hasResult || vaultFull,
				}),
				liveNode("pdf.studio.place_sig", pluginapi.UINodeButton, pluginapi.UIButtonProps{
					Label:    u.t("pdfsign.btn_place", "Place Signature"),
					Variant:  "primary",
					Disabled: !hasResult,
				}),
			),
		),
	)
}

func (u *LiveUI) buildStudioDrawBodyLocked() pluginapi.UINode {
	hasStrokes := len(u.studio.strokes) > 0
	return liveNode("pdf.studio.draw_body", pluginapi.UINodeColumn, pluginapi.UIContainerProps{
		Gap: 10,
	},
		liveNode("pdf.studio.draw_tools", pluginapi.UINodeRow, pluginapi.UIContainerProps{
			Justify: "between",
			Align:   "center",
		},
			liveNode("pdf.studio.draw_swatches", pluginapi.UINodeRow, pluginapi.UIContainerProps{
				Gap:         8,
				Align:       "center",
				NoFillWidth: true,
			},
				liveNode("pdf.studio.swatch_black", pluginapi.UINodeButton, pluginapi.UIButtonProps{
					Variant:     "swatch",
					SwatchToken: "ink",
					Width:       24,
					Height:      24,
					Selected:    !u.studio.eraser && u.studio.inkIdx == 0,
					BorderSize:  2,
					Tooltip:     u.t("pdfsign.ink_black", "Black Ink"),
				}),
				liveNode("pdf.studio.swatch_blue", pluginapi.UINodeButton, pluginapi.UIButtonProps{
					Variant:     "swatch",
					SwatchToken: "blue_ink",
					Width:       24,
					Height:      24,
					Selected:    !u.studio.eraser && u.studio.inkIdx == 1,
					BorderSize:  2,
					Tooltip:     u.t("pdfsign.ink_blue", "Blue Pen"),
				}),
				liveNode("pdf.studio.swatch_red", pluginapi.UINodeButton, pluginapi.UIButtonProps{
					Variant:     "swatch",
					SwatchToken: "danger",
					Width:       24,
					Height:      24,
					Selected:    !u.studio.eraser && u.studio.inkIdx == 2,
					BorderSize:  2,
					Tooltip:     u.t("pdfsign.ink_red", "Red Pen"),
				}),
				liveNode("pdf.studio.eraser", pluginapi.UINodeButton, pluginapi.UIButtonProps{
					Label:    u.t("pdfsign.tool_eraser", "Eraser"),
					Icon:     "eraser",
					Variant:  "secondary",
					Selected: u.studio.eraser,
					Height:   28,
				}),
			),
			liveNode("pdf.studio.draw_acts", pluginapi.UINodeRow, pluginapi.UIContainerProps{
				Gap:         6,
				Align:       "center",
				NoFillWidth: true,
			},
				liveNode("pdf.studio.undo", pluginapi.UINodeButton, pluginapi.UIButtonProps{
					Label:    u.t("pdfsign.tool_undo", "Undo"),
					Variant:  "secondary",
					Disabled: !hasStrokes,
					Height:   28,
				}),
				liveNode("pdf.studio.clear", pluginapi.UINodeButton, pluginapi.UIButtonProps{
					Label:    u.t("pdfsign.tool_clear", "Clear"),
					Variant:  "secondary",
					Disabled: !hasStrokes,
					Height:   28,
				}),
			),
		),
		liveNode("pdf.studio.draw_canvas", pluginapi.UINodeCanvas, pluginapi.UICanvasProps{
			Width:       studioCanvasW,
			Height:      studioCanvasH,
			Src:         u.studio.drawPreviewRef,
			Surface:     "paper",
			BorderWidth: 2,
			Interactive: true,
			BrushToken:  studioInkToken(u.studio.inkIdx),
			BrushWidth:  u.studio.penWidth,
			Eraser:      u.studio.eraser,
			Ops: []pluginapi.UICanvasOp{
				{
					Kind:  "line",
					Token: "muted",
					X:     32,
					Y:     185,
					W:     studioCanvasW - 64,
					Width: 1,
				},
			},
		}),
	)
}

func (u *LiveUI) buildStudioPhotoBodyLocked() pluginapi.UINode {
	var previewChild pluginapi.UINode
	if u.studio.photoPreviewRef != "" {
		previewChild = liveNode("pdf.studio.photo_img", pluginapi.UINodeImage, pluginapi.UIImageProps{
			Src:       u.studio.photoPreviewRef,
			Fit:       "contain",
			Width:     studioCanvasW - 24,
			Height:    studioCanvasH - 24,
			MaxWidth:  studioCanvasW - 24,
			MaxHeight: studioCanvasH - 24,
		})
	} else {
		previewChild = liveNode("pdf.studio.photo_empty", pluginapi.UINodeText, pluginapi.UITextProps{
			Text:    u.t("pdfsign.no_photo_loaded", "No photo loaded yet"),
			Variant: "muted",
			Align:   "center",
		})
	}

	return liveNode("pdf.studio.photo_body", pluginapi.UINodeColumn, pluginapi.UIContainerProps{
		Gap: 10,
	},
		liveNode("pdf.studio.photo_controls_1", pluginapi.UINodeRow, pluginapi.UIContainerProps{
			Justify: "between",
			Align:   "center",
			Gap:     12,
		},
			liveNode("pdf.studio.choose_photo", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:   u.t("pdfsign.btn_choose_image", "Choose Image..."),
				Variant: "secondary",
				Icon:    "image",
				PickFile: &pluginapi.UIFilePickerProps{
					Label:      u.t("pdfsign.btn_choose_image", "Choose Image..."),
					Mode:       "open",
					Extensions: []string{"png", "jpg", "jpeg", "webp"},
				},
			}),
			liveNode("pdf.studio.threshold", pluginapi.UINodeSlider, pluginapi.UISliderProps{
				Label:       u.t("pdfsign.bg_threshold", "Background Removal Threshold"),
				Min:         0.20,
				Max:         0.98,
				Step:        0.02,
				Value:       u.studio.threshold,
				Width:       280,
				ValueScale:  100,
				ValueSuffix: "%",
				Disabled:    u.studio.rawPhoto == nil,
			}),
		),
		liveNode("pdf.studio.photo_controls_2", pluginapi.UINodeRow, pluginapi.UIContainerProps{
			Gap:   8,
			Align: "center",
		},
			liveNode("pdf.studio.ink_lbl", pluginapi.UINodeText, pluginapi.UITextProps{
				Text:     u.t("pdfsign.ink_mode", "Ink Recolor:"),
				FontSize: 12,
				Variant:  "muted",
			}),
			liveNode("pdf.studio.photo_ink_orig", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:    u.t("pdfsign.ink_orig", "Original"),
				Variant:  "secondary",
				Selected: u.studio.photoInk == pdfeng.InkOriginal,
				Disabled: u.studio.rawPhoto == nil,
				Height:   28,
			}),
			liveNode("pdf.studio.photo_ink_black", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:    u.t("pdfsign.ink_black", "Black Ink"),
				Variant:  "secondary",
				Selected: u.studio.photoInk == pdfeng.InkBlack,
				Disabled: u.studio.rawPhoto == nil,
				Height:   28,
			}),
			liveNode("pdf.studio.photo_ink_blue", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:    u.t("pdfsign.ink_blue", "Blue Pen"),
				Variant:  "secondary",
				Selected: u.studio.photoInk == pdfeng.InkBlue,
				Disabled: u.studio.rawPhoto == nil,
				Height:   28,
			}),
			liveNode("pdf.studio.photo_crisp", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:    u.t("pdfsign.crisp_ink", "Crisp Ink"),
				Variant:  "secondary",
				Selected: u.studio.photoCrisp,
				Disabled: u.studio.rawPhoto == nil,
				Height:   28,
			}),
		),
		liveNode("pdf.studio.photo_preview_box", pluginapi.UINodeColumn, pluginapi.UIContainerProps{
			Width:      studioCanvasW,
			Height:     studioCanvasH,
			Surface:    "paper",
			BorderSize: 2,
			Justify:    "center",
			Align:      "center",
		}, previewChild),
	)
}
