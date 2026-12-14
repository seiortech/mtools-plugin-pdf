package pdf

import (
	"context"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	pdfeng "github.com/seiortech/mtools-plugin-pdf/internal/pdf"
	"github.com/seiortech/mtools-sdk/pluginapi"
	_ "golang.org/x/image/bmp"
	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

func downscaleImageToMaxDim(src image.Image, maxDim int) image.Image {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 || (w <= maxDim && h <= maxDim) {
		return src
	}
	scale := float64(maxDim) / float64(max(w, h))
	nw := max(int(math.Round(float64(w)*scale)), 1)
	nh := max(int(math.Round(float64(h)*scale)), 1)
	dst := image.NewRGBA(image.Rect(0, 0, nw, nh))
	draw.BiLinear.Scale(dst, dst.Bounds(), src, b, draw.Src, nil)
	return dst
}

func probeFileItem(ctx context.Context, renderer pdfeng.PageRenderer, path string, assetsDir string, copyImageAsset bool, nextSeq func() int) liveFileItem {
	info, err := os.Stat(path)
	sizeStr := ""
	var fileSize int64
	if err == nil {
		fileSize = info.Size()
		sizeStr = formatLiveFileSize(fileSize)
	}
	item := liveFileItem{
		Path:      path,
		Name:      filepath.Base(path),
		SizeStr:   sizeStr,
		PageCount: -1,
	}
	if strings.EqualFold(filepath.Ext(path), ".pdf") && renderer != nil {
		if dims, dimErr := pdfeng.AllPageDimensions(ctx, renderer, path); dimErr == nil && len(dims) > 0 {
			item.PageCount = len(dims)
			item.PageSizes = make([]pageSize, len(dims))
			for i, d := range dims {
				w, h := d.Width, d.Height
				if w <= 0 || h <= 0 {
					w, h = defaultPageW, defaultPageH
				}
				item.PageSizes[i] = pageSize{W: w, H: h}
			}
		} else if cnt, cntErr := renderer.PageCount(ctx, path); cntErr == nil && cnt > 0 {
			item.PageCount = cnt
			item.PageSizes = make([]pageSize, cnt)
			for i := range item.PageSizes {
				item.PageSizes[i] = pageSize{W: defaultPageW, H: defaultPageH}
			}
		} else if cntErr != nil {
			pluginapi.LoggerFromContext(ctx).Debug("pdf page probe failed", "component", "preview", "error", pluginapi.RedactString(cntErr.Error()))
		}
	}
	if copyImageAsset {
		var cfgW, cfgH int
		if f, openErr := os.Open(path); openErr == nil {
			if cfg, _, decErr := image.DecodeConfig(f); decErr == nil && cfg.Width > 0 && cfg.Height > 0 {
				cfgW, cfgH = cfg.Width, cfg.Height
				item.ImgW = float64(cfg.Width)
				item.ImgH = float64(cfg.Height)
			}
			_ = f.Close()
		}
		ext := strings.ToLower(filepath.Ext(path))
		directSafeExt := ext == ".png" || ext == ".jpg" || ext == ".jpeg"
		if assetsDir != "" && cfgW > 0 && cfgH > 0 {
			if directSafeExt && fileSize > 0 && fileSize <= maxImageDirectCopy && cfgW <= maxImagePreviewDim && cfgH <= maxImagePreviewDim {
				if data, readErr := os.ReadFile(path); readErr == nil && len(data) > 0 {
					name := fmt.Sprintf("img_%d%s", nextSeq(), ext)
					if writeAssetPNGBytes(assetsDir, name, data) == nil {
						item.AssetRef = "asset:" + name
						item.AssetFile = name
					}
				}
			} else if int64(cfgW)*int64(cfgH) <= maxImageDecodePixels {
				if f, openErr := os.Open(path); openErr == nil {
					img, _, decErr := image.Decode(f)
					_ = f.Close()
					if decErr == nil && img != nil {
						scaled := downscaleImageToMaxDim(img, maxImagePreviewDim)
						if pngBytes, encErr := encodeAssetPNG(scaled); encErr == nil {
							name := fmt.Sprintf("img_%d.png", nextSeq())
							if writeAssetPNGBytes(assetsDir, name, pngBytes) == nil {
								item.AssetRef = "asset:" + name
								item.AssetFile = name
							}
						}
					}
				}
			}
		}
	}
	return item
}

func (u *LiveUI) makeItemLocked(ctx context.Context, path string, session *pluginapi.UISession, copyImageAsset bool) liveFileItem {
	assetsDir := ""
	if session != nil {
		assetsDir = session.AssetsDir()
	}
	return probeFileItem(ctx, u.renderer, path, assetsDir, copyImageAsset, func() int {
		u.assetSeq++
		return u.assetSeq
	})
}

func (u *LiveUI) stageFilesLocked(ctx context.Context, tab string, paths []string, copyImageAsset bool, session *pluginapi.UISession) {
	if len(paths) == 0 {
		return
	}
	u.stageGen++
	gen := u.stageGen
	assetsDir := ""
	if session != nil {
		assetsDir = session.AssetsDir()
	}
	renderer := u.renderer

	applyItems := func(items []liveFileItem, skippedInvalid int) {
		switch tab {
		case "merge":
			var valid []liveFileItem
			for _, it := range items {
				if it.PageCount <= 0 {
					skippedInvalid++
					continue
				}
				valid = append(valid, it)
			}
			u.mergeFiles = append(u.mergeFiles, valid...)
			if skippedInvalid > 0 {
				u.inlineError = u.t("pdf.err_invalid_pdf_skipped", "Some PDF files could not be opened or have no pages.")
			}
			u.scrollSmooth = false
			u.rebuildPreviewLocked(session, false)
		case "split":
			if len(items) > 0 {
				if items[0].PageCount <= 0 {
					u.inlineError = u.t("pdf.sign_open_failed", "Failed to open PDF or PDF has no pages.")
					return
				}
				u.splitFile = &items[0]
				u.scrollSmooth = false
				u.rebuildPreviewLocked(session, true)
				u.validateSplitInputsLocked()
			}
		case "images":
			var valid []liveFileItem
			for _, it := range items {
				if it.ImgW <= 0 || it.ImgH <= 0 {
					skippedInvalid++
					continue
				}
				valid = append(valid, it)
			}
			u.imageFiles = append(u.imageFiles, valid...)
			if skippedInvalid > 0 {
				u.inlineError = u.t("pdf.err_invalid_image_skipped", "Some image files could not be decoded.")
			}
			u.scrollSmooth = false
			u.rebuildPreviewLocked(session, false)
		case "office":
			u.officeFiles = append(u.officeFiles, items...)
			u.officePreviewFiles = nil
			u.scrollSmooth = false
			u.rebuildPreviewLocked(session, true)
		case "organize":
			if len(items) > 0 {
				if items[0].PageCount <= 0 {
					u.inlineError = u.t("pdf.sign_open_failed", "Failed to open PDF or PDF has no pages.")
					return
				}
				u.organizeFile = &items[0]
				u.initOrganizeOpsLocked(items[0].PageCount)
				u.scrollSmooth = false
				u.rebuildPreviewLocked(session, true)
			}
		case "protect":
			if len(items) > 0 {
				if items[0].PageCount <= 0 {
					u.inlineError = u.t("pdf.sign_open_failed", "Failed to open PDF or PDF has no pages.")
					return
				}
				u.protectFile = &items[0]
				u.scrollSmooth = false
				u.rebuildPreviewLocked(session, true)
			}
		case "text_ocr":
			if len(items) > 0 {
				if items[0].PageCount <= 0 {
					u.inlineError = u.t("pdf.sign_open_failed", "Failed to open PDF or PDF has no pages.")
					return
				}
				u.textFile = &items[0]
				u.scrollSmooth = false
				u.rebuildPreviewLocked(session, true)
			}
		case "compare_a":
			if len(items) > 0 && items[0].PageCount > 0 {
				u.compareFileA = &items[0]
				u.comparePage = 1
			}
		case "compare_b":
			if len(items) > 0 && items[0].PageCount > 0 {
				u.compareFileB = &items[0]
				u.comparePage = 1
			}
		}
	}

	// Unit tests without a session run inline for deterministic assertions.
	if session == nil {
		items := make([]liveFileItem, 0, len(paths))
		for _, p := range paths {
			items = append(items, u.makeItemLocked(ctx, p, nil, copyImageAsset))
		}
		applyItems(items, 0)
		return
	}

	u.probing = true
	u.probingTab = tab
	baseCtx := u.sessionCtx
	if baseCtx == nil {
		baseCtx = ctx
	}
	log := u.loggerLocked(session)
	probeCtx := pluginapi.WithLogger(baseCtx, log)
	u.workerWG.Add(1)
	go func() {
		defer u.workerWG.Done()
		items := make([]liveFileItem, 0, len(paths))
		for _, p := range paths {
			if probeCtx.Err() != nil {
				break
			}
			it := probeFileItem(probeCtx, renderer, p, assetsDir, copyImageAsset, func() int {
				u.mu.Lock()
				u.assetSeq++
				seq := u.assetSeq
				u.mu.Unlock()
				return seq
			})
			items = append(items, it)
		}
		u.mu.Lock()
		if u.stageGen != gen || (u.sessionCtx != nil && u.sessionCtx.Err() != nil) {
			for _, it := range items {
				if it.AssetFile != "" && assetsDir != "" {
					_ = os.Remove(filepath.Join(assetsDir, it.AssetFile))
				}
			}
			u.mu.Unlock()
			return
		}
		u.probing = false
		u.probingTab = ""
		applyItems(items, 0)
		u.mu.Unlock()
		_ = u.renderAndSend(session)
	}()
}

func (u *LiveUI) rebuildPreviewLocked(session *pluginapi.UISession, resetScroll bool) {
	u.docGen++
	u.resetRenderCtxLocked()
	u.inFlightRenders = make(map[pageAssetKey]bool)
	u.clearPageAssetsLocked(session)
	u.previewPages = nil

	var pages []previewPage
	addPDFFiles := func(items []liveFileItem) {
		for sIdx, it := range items {
			if it.PageCount <= 0 {
				continue
			}
			for p := 1; p <= it.PageCount; p++ {
				dim := pageSize{W: defaultPageW, H: defaultPageH}
				if p-1 < len(it.PageSizes) {
					dim = it.PageSizes[p-1]
				}
				pages = append(pages, previewPage{
					Kind:       "pdf",
					SourcePath: it.Path,
					SourceName: it.Name,
					SourceIdx:  sIdx,
					PDFPage:    p,
					GlobalPage: len(pages) + 1,
					W:          dim.W,
					H:          dim.H,
				})
			}
		}
	}

	switch u.activeTab {
	case "merge":
		addPDFFiles(u.mergeFiles)
	case "split":
		if u.splitFile != nil {
			addPDFFiles([]liveFileItem{*u.splitFile})
		}
	case "images":
		for idx, it := range u.imageFiles {
			w, h := defaultPageW, defaultPageH
			if it.ImgW > 0 && it.ImgH > 0 {
				w = defaultPageW
				h = defaultPageW * (it.ImgH / it.ImgW)
				if h < 180 {
					h = 180
				}
				if h > 1100 {
					h = 1100
				}
			}
			pages = append(pages, previewPage{
				Kind:       "image",
				SourcePath: it.Path,
				SourceName: it.Name,
				SourceIdx:  idx,
				PDFPage:    1,
				GlobalPage: len(pages) + 1,
				W:          w,
				H:          h,
				ImageAsset: it.AssetRef,
			})
		}
	case "office":
		if len(u.officePreviewFiles) > 0 {
			addPDFFiles(u.officePreviewFiles)
		}
	case "organize":
		if u.organizeFile != nil {
			addPDFFiles([]liveFileItem{*u.organizeFile})
		}
	case "protect":
		if u.protectFile != nil {
			addPDFFiles([]liveFileItem{*u.protectFile})
		}
	case "convert":
		switch u.convertSubMode {
		case "office":
			if len(u.officePreviewFiles) > 0 {
				addPDFFiles(u.officePreviewFiles)
			}
		case "text_ocr":
			if u.textFile != nil {
				addPDFFiles([]liveFileItem{*u.textFile})
			}
		default:
			for idx, it := range u.imageFiles {
				w, h := defaultPageW, defaultPageH
				if it.ImgW > 0 && it.ImgH > 0 {
					w = defaultPageW
					h = defaultPageW * (it.ImgH / it.ImgW)
					if h < 180 {
						h = 180
					}
					if h > 1100 {
						h = 1100
					}
				}
				pages = append(pages, previewPage{
					Kind:       "image",
					SourcePath: it.Path,
					SourceName: it.Name,
					SourceIdx:  idx,
					PDFPage:    1,
					GlobalPage: len(pages) + 1,
					W:          w,
					H:          h,
					ImageAsset: it.AssetRef,
				})
			}
		}
	case "sign":
		if u.signFile != nil {
			addPDFFiles([]liveFileItem{*u.signFile})
		}
	}

	u.previewPages = pages
	if len(pages) == 0 {
		u.currentPage = 1
		u.scrollY = 0
		u.targetScrollY = 0
		return
	}
	if resetScroll || u.currentPage < 1 || u.currentPage > len(pages) {
		u.currentPage = 1
		u.scrollY = 0
		u.targetScrollY = 0
		u.scrollSeq++
	}
	if resetScroll {
		u.computeFitZoomLocked()
		u.zoom = u.fitZoom
	}
	u.triggerVisiblePageRendersLocked(session)
}

func (u *LiveUI) computeFitZoomLocked() {
	if len(u.previewPages) == 0 {
		u.fitZoom = 1.0
		return
	}
	idx := min(max(u.currentPage-1, 0), len(u.previewPages)-1)
	refPage := u.previewPages[idx]
	if refPage.W <= 0 {
		refPage = u.previewPages[0]
	}
	railW := float64(u.railWidth)
	if u.railCollapsed {
		railW = 48
	}
	vpW := u.viewportW
	if vpW <= 0 {
		vpW = 900
	}
	availW := vpW - 64
	if !u.viewportFromScroll && vpW >= 720 {
		availW -= railW
	}
	if availW < 200 {
		availW = 200
	}
	z := availW / max(refPage.W, 1)
	if z < 0.45 {
		z = 0.45
	} else if z > 1.6 {
		z = 1.6
	}
	u.fitZoom = z
}

func (u *LiveUI) fitZoomLocked(session *pluginapi.UISession) bool {
	u.computeFitZoomLocked()
	return u.setZoomLocked(u.fitZoom, session)
}

func (u *LiveUI) setZoomLocked(z float64, session *pluginapi.UISession) bool {
	if math.IsNaN(z) || math.IsInf(z, 0) || z <= 0 {
		return false
	}
	if z < minZoomFactor {
		z = minZoomFactor
	} else if z > maxZoomFactor {
		z = maxZoomFactor
	}
	if math.Abs(z-u.zoom) < 0.002 {
		return false
	}
	u.zoom = z
	if len(u.previewPages) == 0 {
		return true
	}
	targetY := u.pageTopYLocked(u.currentPage) - 24
	if targetY < 0 {
		targetY = 0
	}
	if targetY > maxScrollTargetY {
		targetY = maxScrollTargetY
	}
	u.targetScrollX = 0
	u.scrollHasX = false
	u.targetScrollY = targetY
	u.scrollSmooth = false
	u.scrollSeq++

	if u.zoomDebounce != nil {
		u.zoomDebounce.Stop()
	}
	docGen := u.docGen
	sCtx := u.sessionCtx
	u.zoomDebounce = time.AfterFunc(100*time.Millisecond, func() {
		u.mu.Lock()
		if u.docGen != docGen || len(u.previewPages) == 0 || (sCtx != nil && sCtx.Err() != nil) {
			u.mu.Unlock()
			return
		}
		u.triggerVisiblePageRendersLocked(session)
		u.mu.Unlock()
	})
	return true
}

func (u *LiveUI) effectiveZoomLocked() float64 {
	if u.zoom <= 0 {
		return 1.0
	}
	return u.zoom
}

func (u *LiveUI) pageTopYLocked(globalPage int) float64 {
	const pageGap = 24.0
	const topPad = 24.0
	y := topPad
	z := u.effectiveZoomLocked()
	for i := 1; i < globalPage && i <= len(u.previewPages); i++ {
		ph := float64(min(max(int(math.Round(u.previewPages[i-1].H*z)), 100), 8192))
		y += ph + pageGap
	}
	return y
}

func (u *LiveUI) jumpToPageLocked(globalPage int, session *pluginapi.UISession) bool {
	if len(u.previewPages) == 0 {
		return false
	}
	if globalPage < 1 {
		globalPage = 1
	} else if globalPage > len(u.previewPages) {
		globalPage = len(u.previewPages)
	}
	targetY := u.pageTopYLocked(globalPage) - 24
	if targetY < 0 {
		targetY = 0
	}
	if targetY > maxScrollTargetY {
		targetY = maxScrollTargetY
	}
	if u.currentPage == globalPage && math.Abs(u.targetScrollY-targetY) < 1.0 {
		return false
	}
	u.currentPage = globalPage
	u.scrollSeq++
	u.scrollSmooth = true
	u.scrollHasX = false
	u.targetScrollY = targetY
	u.triggerVisiblePageRendersLocked(session)
	return true
}

func (u *LiveUI) jumpToSourceIndexLocked(sourceIdx int, session *pluginapi.UISession) {
	for _, pg := range u.previewPages {
		if pg.SourceIdx == sourceIdx {
			u.jumpToPageLocked(pg.GlobalPage, session)
			return
		}
	}
}

func (u *LiveUI) handleViewportScrollLocked(val string, session *pluginapi.UISession) bool {
	parts := strings.Split(val, ",")
	if len(parts) < 4 {
		return false
	}
	sy, e2 := strconv.ParseFloat(strings.TrimSpace(parts[1]), 64)
	cw, e3 := strconv.ParseFloat(strings.TrimSpace(parts[2]), 64)
	ch, e4 := strconv.ParseFloat(strings.TrimSpace(parts[3]), 64)
	if e2 != nil {
		return false
	}
	if e3 == nil && cw > 0 {
		u.previewPaneW = cw
	}
	if e4 == nil && ch > 0 {
		u.viewportH = ch
	}
	u.scrollY = sy

	if len(u.previewPages) <= 1 {
		return false
	}
	const pageGap = 24.0
	const topPad = 24.0
	z := u.effectiveZoomLocked()
	firstPageH := float64(min(max(int(math.Round(u.previewPages[0].H*z)), 100), 8192))
	vpH := u.viewportH
	if vpH <= 0 {
		vpH = 600
	}
	focusOffset := min(200.0, min(max(vpH*0.25, 24.0), firstPageH*0.5))
	focusY := sy + focusOffset
	if focusY < 0 {
		focusY = 0
	}
	currY := topPad
	found := 1
	for i := 1; i <= len(u.previewPages); i++ {
		ph := float64(min(max(int(math.Round(u.previewPages[i-1].H*z)), 100), 8192))
		if focusY >= currY && focusY <= currY+ph+pageGap {
			found = i
			break
		}
		if focusY > currY+ph {
			found = i
		}
		currY += ph + pageGap
	}
	if found != u.currentPage {
		u.currentPage = found
		u.triggerVisiblePageRendersLocked(session)
		return true
	}
	return false
}

func (u *LiveUI) handleViewportZoomLocked(val string, session *pluginapi.UISession) bool {
	parts := strings.Split(strings.TrimSpace(val), ",")
	factor, err := strconv.ParseFloat(strings.TrimSpace(parts[0]), 64)
	if err != nil || factor <= 0 || math.IsNaN(factor) || math.IsInf(factor, 0) {
		return false
	}
	oldZoom := u.effectiveZoomLocked()
	nextZoom := oldZoom * factor
	if len(parts) < 3 {
		return u.setZoomLocked(nextZoom, session)
	}
	cx, e1 := strconv.ParseFloat(strings.TrimSpace(parts[1]), 64)
	cy, e2 := strconv.ParseFloat(strings.TrimSpace(parts[2]), 64)
	if e1 != nil || e2 != nil || math.IsNaN(cx) || math.IsInf(cx, 0) || math.IsNaN(cy) || math.IsInf(cy, 0) || cx < 0 || cy < 0 {
		return u.setZoomLocked(nextZoom, session)
	}
	if nextZoom < minZoomFactor {
		nextZoom = minZoomFactor
	} else if nextZoom > maxZoomFactor {
		nextZoom = maxZoomFactor
	}
	if math.Abs(nextZoom-oldZoom) < 0.002 {
		return false
	}
	ratio := nextZoom / oldZoom
	u.zoom = nextZoom
	if len(u.previewPages) == 0 {
		return true
	}
	newX := (u.targetScrollX+cx)*ratio - cx
	if newX < 0 {
		newX = 0
	} else if newX > maxScrollTargetY {
		newX = maxScrollTargetY
	}
	newY := (u.scrollY+cy)*ratio - cy
	if newY < 0 {
		newY = 0
	} else if newY > maxScrollTargetY {
		newY = maxScrollTargetY
	}
	u.targetScrollX = newX
	u.scrollHasX = true
	u.targetScrollY = newY
	u.scrollSmooth = false
	u.scrollSeq++

	if u.zoomDebounce != nil {
		u.zoomDebounce.Stop()
	}
	docGen := u.docGen
	sCtx := u.sessionCtx
	u.zoomDebounce = time.AfterFunc(100*time.Millisecond, func() {
		u.mu.Lock()
		if u.docGen != docGen || len(u.previewPages) == 0 || (sCtx != nil && sCtx.Err() != nil) {
			u.mu.Unlock()
			return
		}
		u.triggerVisiblePageRendersLocked(session)
		u.mu.Unlock()
	})
	return true
}
