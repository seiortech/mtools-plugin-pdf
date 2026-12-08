package pdf

import (
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	pdfeng "github.com/seiortech/mtools-plugin-pdf/internal/pdf"
	"github.com/seiortech/mtools-sdk/pluginapi"
)

func (u *LiveUI) Event(ctx context.Context, ev pluginapi.UIEvent, session *pluginapi.UISession) error {
	u.mu.Lock()
	if session != nil {
		u.lastSession = session
	}
	shouldRender := true
	switch ev.Node {
	case "settings":
		if ev.Kind == pluginapi.UIEventChange {
			u.reloadSettingsFromDiskLocked(session)
		} else {
			shouldRender = false
		}
	case "root", "pdf.root":
		switch ev.Kind {
		case pluginapi.UIEventView:
			var w, h int
			if _, err := fmt.Sscanf(strings.TrimSpace(ev.Value), "%dx%d", &w, &h); err == nil && w > 0 && h > 0 {
				oldBand := viewportBreakpointBand(u.viewportW)
				oldW := u.viewportW
				u.viewportW = float64(w)
				u.viewportH = float64(h)
				u.viewportFromScroll = false
				newBand := viewportBreakpointBand(u.viewportW)
				shouldRender = oldBand != newBand || (u.studio.open && math.Abs(oldW-u.viewportW) >= 16)
			} else {
				shouldRender = false
			}
		case pluginapi.UIEventShortcut:
			if u.activeTab == "sign" && u.handleSignShortcutLocked(ev.Value, session) {
				shouldRender = true
			} else {
				shouldRender = u.handleShortcutLocked(ev.Value, session)
			}
		default:
			shouldRender = false
		}
	case "retry_pdfium":
		if ev.Kind == pluginapi.UIEventClick {
			u.docGen++
			u.resetRenderCtxLocked()
			u.previewEngineErr = nil
			u.previewRenderErr = make(map[pageAssetKey]string)
			u.inFlightRenders = make(map[pageAssetKey]bool)
			u.configureRendererLocked(nil)
			if ec, ok := u.renderer.(interface{ CheckEngine() error }); ok {
				u.previewEngineErr = ec.CheckEngine()
			}
			u.pagePNGCache.Clear()
			u.clearPageAssetsLocked(session)
			u.triggerVisiblePageRendersLocked(session)
		} else {
			shouldRender = false
		}
	case "download_pdfium":
		if ev.Kind == pluginapi.UIEventClick && !u.pdfiumDownloading {
			targetPath := ""
			if u.sharedTools != nil {
				targetPath = u.sharedTools.SharedToolPath("pdfium.wasm", false)
			}
			if targetPath == "" && u.dataDir != "" {
				targetPath = filepath.Join(u.dataDir, "pdfium.wasm")
			}
			if targetPath == "" {
				targetPath = filepath.Join(os.TempDir(), "mtools-tools", "pdfium.wasm")
			}
			u.pdfiumDownloading = true
			u.pdfiumDownloadMsg = u.t("pdf.downloading_pdfium", "Downloading pdfium.wasm...")
			u.pdfiumDownloadErr = ""
			dlCtx := u.sessionCtx
			if dlCtx == nil {
				dlCtx = context.Background()
			}
			log := u.loggerLocked(session)
			dlCtx = pluginapi.WithLogger(dlCtx, log)
			u.workerWG.Add(1)
			go func(dest string) {
				defer u.workerWG.Done()
				lastEmit := time.Now()
				dlErr := pdfeng.DownloadPDFiumWASM(dlCtx, dest, func(_ float64, msg string) {
					now := time.Now()
					if now.Sub(lastEmit) < 100*time.Millisecond {
						return
					}
					lastEmit = now
					u.mu.Lock()
					u.pdfiumDownloadMsg = msg
					u.mu.Unlock()
					_ = u.renderAndSend(session)
				})
				u.mu.Lock()
				if u.sessionCtx != nil && u.sessionCtx.Err() != nil {
					u.pdfiumDownloading = false
					u.mu.Unlock()
					return
				}
				u.pdfiumDownloading = false
				if dlErr != nil {
					u.loggerLocked(session).Error("pdfium download failed", "err", pluginapi.RedactString(dlErr.Error()))
					u.pdfiumDownloadErr = pluginapi.RedactString(dlErr.Error())
					u.pdfiumDownloadMsg = ""
				} else {
					u.docGen++
					u.resetRenderCtxLocked()
					u.pdfiumDownloadErr = ""
					u.pdfiumDownloadMsg = ""
					u.previewEngineErr = nil
					u.previewRenderErr = make(map[pageAssetKey]string)
					u.inFlightRenders = make(map[pageAssetKey]bool)
					u.configureRendererLocked(nil)
					if ec, ok := u.renderer.(interface{ CheckEngine() error }); ok {
						u.previewEngineErr = ec.CheckEngine()
					}
					u.pagePNGCache.Clear()
					u.clearPageAssetsLocked(session)
					u.triggerVisiblePageRendersLocked(session)
				}
				u.mu.Unlock()
				_ = u.renderAndSend(session)
			}(targetPath)
		} else {
			shouldRender = false
		}
	case "pdf.tabs":
		if ev.Kind == pluginapi.UIEventSelect && ev.Value != "" && ev.Value != u.activeTab {
			if u.activeTab == "sign" {
				u.closeStudioLocked(session)
				u.activeSignID = ""
			}
			u.activeTab = ev.Value
			u.inlineError = ""
			u.clearResultLocked()
			u.scrollSmooth = false
			u.rebuildPreviewLocked(session, true)
			u.loggerLocked(session).Debug("tab switched", "tab", u.activeTab)
		} else {
			shouldRender = false
		}
	case "pdf.handoff_sign":
		if ev.Kind == pluginapi.UIEventClick && !u.signExporting {
			target := ""
			if len(u.resultOutputs) == 1 && strings.EqualFold(filepath.Ext(u.resultOutputs[0]), ".pdf") {
				target = u.resultOutputs[0]
			} else if u.lastGeneratedPDF != "" {
				target = u.lastGeneratedPDF
			}
			if target != "" {
				u.activeTab = "sign"
				u.inlineError = ""
				u.clearResultLocked()
				u.scrollSmooth = false
				u.loadSignPDFAsyncLocked(ctx, target, session)
			} else {
				shouldRender = false
			}
		} else {
			shouldRender = false
		}
	case "pdf.main_split":
		if ev.Kind == pluginapi.UIEventResize {
			if w, err := strconv.Atoi(strings.TrimSpace(ev.Value)); err == nil {
				if w < int(minRailWidth) {
					w = int(minRailWidth)
				} else if w > int(maxRailWidth) {
					w = int(maxRailWidth)
				}
				u.railWidth = float32(w)
			}
		}
		shouldRender = false
	case "pdf.rail_toggle", "pdf.rail_expand":
		if ev.Kind == pluginapi.UIEventClick {
			u.railCollapsed = !u.railCollapsed
		} else {
			shouldRender = false
		}
	case "pdf.viewport":
		switch ev.Kind {
		case pluginapi.UIEventScroll:
			shouldRender = u.handleViewportScrollLocked(ev.Value, session)
		case pluginapi.UIEventZoom:
			shouldRender = u.handleViewportZoomLocked(ev.Value, session)
		default:
			shouldRender = false
		}
	case "pdf.page_prev":
		if ev.Kind == pluginapi.UIEventClick {
			shouldRender = u.jumpToPageLocked(u.currentPage-1, session)
		} else {
			shouldRender = false
		}
	case "pdf.page_next":
		if ev.Kind == pluginapi.UIEventClick {
			shouldRender = u.jumpToPageLocked(u.currentPage+1, session)
		} else {
			shouldRender = false
		}
	case "pdf.page_jump_toggle":
		if ev.Kind == pluginapi.UIEventClick {
			u.pageJumpExpanded = !u.pageJumpExpanded
		} else {
			shouldRender = false
		}
	case "pdf.zoom_out":
		if ev.Kind == pluginapi.UIEventClick {
			shouldRender = u.setZoomLocked(u.effectiveZoomLocked()/1.2, session)
		} else {
			shouldRender = false
		}
	case "pdf.zoom_in":
		if ev.Kind == pluginapi.UIEventClick {
			shouldRender = u.setZoomLocked(u.effectiveZoomLocked()*1.2, session)
		} else {
			shouldRender = false
		}
	case "pdf.zoom_fit":
		if ev.Kind == pluginapi.UIEventClick {
			shouldRender = u.fitZoomLocked(session)
		} else {
			shouldRender = false
		}
	case "pdf.merge.pick", "pdf.merge.empty_pick":
		if ev.Kind == pluginapi.UIEventChange && ev.Value != "" && !u.running {
			u.inlineError = ""
			u.clearResultLocked()
			u.stageFilesLocked(ctx, "merge", splitPickedPaths(ev.Value), false, session)
		} else {
			shouldRender = false
		}
	case "pdf.merge.clear":
		if ev.Kind == pluginapi.UIEventClick && !u.running {
			u.mergeFiles = nil
			u.mergeListPage = 0
			u.inlineError = ""
			u.clearResultLocked()
			u.scrollSmooth = false
			u.rebuildPreviewLocked(session, true)
		} else {
			shouldRender = false
		}
	case "pdf.merge.outname":
		if ev.Kind == pluginapi.UIEventChange && !u.running {
			u.mergeOutputName = ev.Value
		}
		shouldRender = false
	case "pdf.merge.prev_page":
		if ev.Kind == pluginapi.UIEventClick && u.mergeListPage > 0 {
			u.mergeListPage--
		} else {
			shouldRender = false
		}
	case "pdf.merge.next_page":
		if ev.Kind == pluginapi.UIEventClick && (u.mergeListPage+1)*fileListPageSize < len(u.mergeFiles) {
			u.mergeListPage++
		} else {
			shouldRender = false
		}
	case "pdf.split.pick", "pdf.split.empty_pick":
		if ev.Kind == pluginapi.UIEventChange && ev.Value != "" && !u.running {
			u.inlineError = ""
			u.clearResultLocked()
			paths := splitPickedPaths(ev.Value)
			if len(paths) > 0 {
				u.stageFilesLocked(ctx, "split", paths[:1], false, session)
			}
		} else {
			shouldRender = false
		}
	case "pdf.split.clear":
		if ev.Kind == pluginapi.UIEventClick && !u.running {
			u.splitFile = nil
			u.splitPageRange = ""
			u.splitRangeErr = ""
			u.splitSpanErr = ""
			u.inlineError = ""
			u.clearResultLocked()
			u.scrollSmooth = false
			u.rebuildPreviewLocked(session, true)
		} else {
			shouldRender = false
		}
	case "pdf.split.mode":
		if ev.Kind == pluginapi.UIEventSelect && ev.Value != "" && !u.running {
			u.splitMode = ev.Value
			u.inlineError = ""
			u.validateSplitInputsLocked()
		} else {
			shouldRender = false
		}
	case "pdf.split.span":
		if ev.Kind == pluginapi.UIEventChange && !u.running {
			u.splitSpan = ev.Value
			u.validateSplitInputsLocked()
		} else {
			shouldRender = false
		}
	case "pdf.split.range":
		if ev.Kind == pluginapi.UIEventChange && !u.running {
			u.splitPageRange = ev.Value
			u.validateSplitInputsLocked()
		} else {
			shouldRender = false
		}
	case "pdf.split.outname":
		if ev.Kind == pluginapi.UIEventChange && !u.running {
			u.splitOutputName = ev.Value
		}
		shouldRender = false
	case "pdf.images.pick", "pdf.images.empty_pick":
		if ev.Kind == pluginapi.UIEventChange && ev.Value != "" && !u.running {
			u.inlineError = ""
			u.clearResultLocked()
			u.stageFilesLocked(ctx, "images", splitPickedPaths(ev.Value), true, session)
		} else {
			shouldRender = false
		}
	case "pdf.images.clear":
		if ev.Kind == pluginapi.UIEventClick && !u.running {
			u.clearImageAssetsLocked(session)
			u.imageFiles = nil
			u.imageListPage = 0
			u.inlineError = ""
			u.clearResultLocked()
			u.scrollSmooth = false
			u.rebuildPreviewLocked(session, true)
		} else {
			shouldRender = false
		}
	case "pdf.images.outname":
		if ev.Kind == pluginapi.UIEventChange && !u.running {
			u.imageOutputName = ev.Value
		}
		shouldRender = false
	case "pdf.images.prev_page":
		if ev.Kind == pluginapi.UIEventClick && u.imageListPage > 0 {
			u.imageListPage--
		} else {
			shouldRender = false
		}
	case "pdf.images.next_page":
		if ev.Kind == pluginapi.UIEventClick && (u.imageListPage+1)*fileListPageSize < len(u.imageFiles) {
			u.imageListPage++
		} else {
			shouldRender = false
		}
	case "pdf.office.pick", "pdf.office.empty_pick":
		if ev.Kind == pluginapi.UIEventChange && ev.Value != "" && !u.running {
			u.inlineError = ""
			u.clearResultLocked()
			u.stageFilesLocked(ctx, "office", splitPickedPaths(ev.Value), false, session)
		} else {
			shouldRender = false
		}
	case "pdf.office.clear":
		if ev.Kind == pluginapi.UIEventClick && !u.running {
			u.officeFiles = nil
			u.officePreviewFiles = nil
			u.officeListPage = 0
			u.inlineError = ""
			u.clearResultLocked()
			u.scrollSmooth = false
			u.rebuildPreviewLocked(session, true)
		} else {
			shouldRender = false
		}
	case "pdf.office.prev_page":
		if ev.Kind == pluginapi.UIEventClick && u.officeListPage > 0 {
			u.officeListPage--
		} else {
			shouldRender = false
		}
	case "pdf.office.next_page":
		if ev.Kind == pluginapi.UIEventClick && (u.officeListPage+1)*fileListPageSize < len(u.officeFiles) {
			u.officeListPage++
		} else {
			shouldRender = false
		}
	case "pdf.outdir":
		if ev.Kind == pluginapi.UIEventChange && strings.TrimSpace(ev.Value) != "" && !u.running {
			u.outputDir = filepath.Clean(pdfeng.ExpandHome(ev.Value))
		} else {
			shouldRender = false
		}
	case "pdf.run", "pdf.run_top":
		if !u.running && ev.Kind == pluginapi.UIEventClick {
			u.startJobLocked(ctx, session, "", false)
		} else {
			shouldRender = false
		}
	case "pdf.cancel", "pdf.cancel_top":
		if ev.Kind == pluginapi.UIEventClick && u.running && u.jobCancel != nil {
			u.jobCancel()
			u.progressMsg = u.t("pdf.canceling", "Canceling...")
		} else {
			shouldRender = false
		}
	case "pdf.dismiss_banner":
		if ev.Kind == pluginapi.UIEventClick {
			u.inlineError = ""
			u.clearResultLocked()
		} else {
			shouldRender = false
		}
	case "pdf.history_toggle":
		if ev.Kind == pluginapi.UIEventClick {
			u.historyOpen = !u.historyOpen
			if u.historyOpen {
				u.railCollapsed = false
				if u.history != nil {
					u.historyItems = u.history.All()
				}
			}
		} else {
			shouldRender = false
		}
	case "pdf.hist_clear":
		if ev.Kind == pluginapi.UIEventClick && u.history != nil {
			if err := u.history.ClearAll(); err != nil {
				u.loggerLocked(session).Warn("failed to clear history", "err", pluginapi.RedactString(err.Error()))
			}
			u.historyItems = u.history.All()
		} else {
			shouldRender = false
		}
	case "pdf.office.detect_btn":
		if ev.Kind == pluginapi.UIEventClick {
			u.startSofficeDetectLocked(session)
		} else {
			shouldRender = false
		}
	case "pdf.detect_select":
		if ev.Kind == pluginapi.UIEventSelect {
			if idx, err := strconv.Atoi(strings.TrimSpace(ev.Value)); err == nil && idx >= 0 && idx < len(u.detectCandidates) {
				u.detectSelectedIdx = idx
			}
		} else {
			shouldRender = false
		}
	case "pdf.detect_apply":
		if ev.Kind == pluginapi.UIEventClick && u.detectModalOpen && len(u.detectCandidates) > 0 {
			idx := u.detectSelectedIdx
			if idx < 0 || idx >= len(u.detectCandidates) {
				idx = 0
			}
			chosen := u.detectCandidates[idx]
			u.detectModalOpen = false
			u.detectCandidates = nil
			u.detectSelectedIdx = 0
			u.applyDetectedSofficeLocked(session, chosen)
		} else {
			shouldRender = false
		}
	case "pdf.detect_cancel", "pdf.detect_dialog":
		if ev.Node == "pdf.detect_cancel" || ev.Kind == pluginapi.UIEventClose {
			u.detectModalOpen = false
			u.detectCandidates = nil
			u.detectSelectedIdx = 0
		} else {
			shouldRender = false
		}
	default:
		if u.handleSignOrStudioEventLocked(ctx, ev, session) {
			shouldRender = true
		} else {
			shouldRender = u.handleDynamicEventLocked(ev, session)
		}
	}

	if !shouldRender {
		u.mu.Unlock()
		return nil
	}
	u.mu.Unlock()

	return u.renderAndSend(session)
}

func (u *LiveUI) renderAndSend(session *pluginapi.UISession) error {
	if session == nil {
		return nil
	}
	u.renderMu.Lock()
	defer u.renderMu.Unlock()

	u.mu.Lock()
	if u.sessionCtx != nil && u.sessionCtx.Err() != nil {
		u.mu.Unlock()
		return nil
	}
	tree := u.buildTreeLocked()
	u.mu.Unlock()

	if err := session.Render(tree); err != nil {
		u.loggerLocked(session).Error("live ui render failed", "rev", tree.Rev, "err", pluginapi.RedactString(err.Error()))
		return err
	}
	return nil
}

func (u *LiveUI) handleShortcutLocked(val string, session *pluginapi.UISession) bool {
	if strings.EqualFold(val, "Escape") && u.detectModalOpen {
		u.detectModalOpen = false
		u.detectCandidates = nil
		u.detectSelectedIdx = 0
		return true
	}
	if u.studio.open {
		if strings.EqualFold(val, "Escape") {
			u.closeStudioLocked(session)
			return true
		}
		if strings.EqualFold(val, "Cmd+Z") || strings.EqualFold(val, "Ctrl+Z") {
			return u.handleStudioClickLocked("pdf.studio.undo", session)
		}
		return false
	}
	switch val {
	case "ArrowLeft":
		return u.jumpToPageLocked(u.currentPage-1, session)
	case "ArrowRight":
		return u.jumpToPageLocked(u.currentPage+1, session)
	case "=":
		return u.setZoomLocked(u.effectiveZoomLocked()*1.2, session)
	case "-":
		return u.setZoomLocked(u.effectiveZoomLocked()/1.2, session)
	case "0":
		return u.fitZoomLocked(session)
	case "Escape":
		if u.inlineError != "" || u.resultMsg != "" {
			u.inlineError = ""
			u.clearResultLocked()
			return true
		}
	}
	return false
}

func (u *LiveUI) handleDynamicEventLocked(ev pluginapi.UIEvent, session *pluginapi.UISession) bool {
	if ev.Kind != pluginapi.UIEventClick {
		return false
	}
	if strings.HasPrefix(ev.Node, "pdf.hist_del_") {
		safeID := strings.TrimPrefix(ev.Node, "pdf.hist_del_")
		if u.history != nil {
			if entryID := resolveHistoryEntryID(u.historyItems, safeID); entryID != "" {
				if err := u.history.Delete(entryID); err != nil {
					u.loggerLocked(session).Warn("failed to delete history item", "err", pluginapi.RedactString(err.Error()))
				}
				u.historyItems = u.history.All()
				return true
			}
		}
		return false
	}
	if strings.HasPrefix(ev.Node, "rail_page_") {
		if p, err := strconv.Atoi(strings.TrimPrefix(ev.Node, "rail_page_")); err == nil {
			return u.jumpToPageLocked(p, session)
		}
		return false
	}
	if strings.HasPrefix(ev.Node, "page_") {
		if p, err := strconv.Atoi(strings.TrimPrefix(ev.Node, "page_")); err == nil && p >= 1 && p <= len(u.previewPages) {
			pageChanged := u.currentPage != p
			u.currentPage = p
			if pageChanged {
				u.triggerVisiblePageRendersLocked(session)
			}
			if u.activeTab == "split" && u.splitMode == "range" && len(u.previewPages) > 0 && !u.running {
				u.splitPageRange = togglePageInRange(u.splitPageRange, p, len(u.previewPages))
				u.validateSplitInputsLocked()
				return true
			} else if u.activeTab == "sign" {
				if u.activeSignID != "" {
					u.activeSignID = ""
					return true
				}
				return pageChanged
			}
			return pageChanged
		}
		return false
	}

	if u.running {
		return false
	}

	var list *[]liveFileItem
	var prefix string
	isImageList := false
	switch {
	case strings.HasPrefix(ev.Node, "pdf.merge.item."):
		list = &u.mergeFiles
		prefix = "pdf.merge.item."
	case strings.HasPrefix(ev.Node, "pdf.images.item."):
		list = &u.imageFiles
		prefix = "pdf.images.item."
		isImageList = true
	case strings.HasPrefix(ev.Node, "pdf.office.item."):
		list = &u.officeFiles
		prefix = "pdf.office.item."
	default:
		return false
	}

	rest := strings.TrimPrefix(ev.Node, prefix)
	parts := strings.SplitN(rest, ".", 2)
	if len(parts) != 2 {
		return false
	}
	idx, err := strconv.Atoi(parts[0])
	if err != nil || idx < 0 || idx >= len(*list) {
		return false
	}
	s := *list
	switch parts[1] {
	case "jump":
		u.jumpToSourceIndexLocked(idx, session)
		return true
	case "up":
		if idx > 0 {
			s[idx-1], s[idx] = s[idx], s[idx-1]
			u.rebuildPreviewLocked(session, false)
			return true
		}
	case "down":
		if idx+1 < len(s) {
			s[idx+1], s[idx] = s[idx], s[idx+1]
			u.rebuildPreviewLocked(session, false)
			return true
		}
	case "rm":
		if isImageList && session != nil && session.AssetsDir() != "" && s[idx].AssetFile != "" {
			_ = os.Remove(filepath.Join(session.AssetsDir(), s[idx].AssetFile))
		}
		*list = append(s[:idx], s[idx+1:]...)
		if u.activeTab == "merge" && u.mergeListPage*fileListPageSize >= len(*list) && u.mergeListPage > 0 {
			u.mergeListPage--
		} else if u.activeTab == "images" && u.imageListPage*fileListPageSize >= len(*list) && u.imageListPage > 0 {
			u.imageListPage--
		} else if u.activeTab == "office" {
			u.officePreviewFiles = nil
			if u.officeListPage*fileListPageSize >= len(*list) && u.officeListPage > 0 {
				u.officeListPage--
			}
		}
		u.scrollSmooth = false
		u.rebuildPreviewLocked(session, false)
		return true
	}
	return false
}
