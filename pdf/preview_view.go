package pdf

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"

	pdfeng "github.com/seiortech/mtools-plugin-pdf/internal/pdf"
	"github.com/seiortech/mtools-sdk/pluginapi"
)

func (u *LiveUI) responsiveEmptyWidthLocked() int {
	w := 440
	if u.viewportW > 0 {
		stageW := int(u.viewportW)
		if stageW >= 720 {
			railW := int(u.railWidth)
			if u.railCollapsed {
				railW = 48
			}
			stageW -= railW
		}
		avail := stageW - 48
		if avail < w {
			w = max(avail, 220)
		}
	}
	return w
}

// appendChunkedSpacers collapses a contiguous vertical run of off-window pages into
// <=8000px spacer chunks so very large PDFs stay far below MaxUINodes (2048) and
// preserve exact scroll geometry with the scroll column's pageGap.
func appendChunkedSpacers(out []pluginapi.UINode, prefix string, totalH, width, pageGap int) []pluginapi.UINode {
	if totalH <= 0 {
		return out
	}
	const maxChunkH = 8000
	if width < 100 {
		width = 100
	}
	if width > 8192 {
		width = 8192
	}
	rem := totalH
	idx := 0
	for rem > 0 {
		var chunkH int
		if rem <= maxChunkH {
			chunkH = rem
			rem = 0
		} else {
			chunkH = min(maxChunkH, rem-pageGap-1)
			if chunkH < 1 {
				chunkH = 1
			}
			rem -= chunkH + pageGap
		}
		out = append(out, liveNode(fmt.Sprintf("%s_%d", prefix, idx), pluginapi.UINodeColumn, pluginapi.UIContainerProps{
			Width:       width,
			Height:      chunkH,
			NoFillWidth: true,
		}))
		idx++
	}
	return out
}

func (u *LiveUI) buildPreviewPaneLocked() pluginapi.UINode {
	if u.activeTab == "compare" {
		return u.buildComparePreviewLocked()
	}
	if len(u.previewPages) == 0 {
		if u.activeTab == "sign" {
			return u.buildSignEmptyLocked()
		}
		if (u.activeTab == "office" || (u.activeTab == "convert" && u.convertSubMode == "office")) && len(u.officeFiles) > 0 {
			return u.buildOfficePreviewLedgerLocked()
		}
		return u.buildEmptyPreviewLocked()
	}

	const pageGap = 24
	z := u.effectiveZoomLocked()
	includedMap := map[int]bool{}
	if u.activeTab == "split" && u.splitMode == "range" {
		includedMap = parseIncludedPages(u.splitPageRange, len(u.previewPages))
	}
	splitSpan := 1
	if u.activeTab == "split" && u.splitMode == "all" {
		if n, err := strconv.Atoi(strings.TrimSpace(u.splitSpan)); err == nil && n > 0 {
			splitSpan = n
		}
	}

	total := len(u.previewPages)
	winStart := max(u.currentPage-4, 1)
	winEnd := min(u.currentPage+4, total)

	aboveH, aboveW := 0, 0
	for p := 1; p < winStart; p++ {
		pg := u.previewPages[p-1]
		pw := min(max(int(math.Round(pg.W*z)), 100), 8192)
		ph := min(max(int(math.Round(pg.H*z)), 100), 8192)
		if pw > aboveW {
			aboveW = pw
		}
		if aboveH > 0 {
			aboveH += pageGap
		}
		aboveH += ph
	}

	belowH, belowW := 0, 0
	for p := winEnd + 1; p <= total; p++ {
		pg := u.previewPages[p-1]
		pw := min(max(int(math.Round(pg.W*z)), 100), 8192)
		ph := min(max(int(math.Round(pg.H*z)), 100), 8192)
		if pw > belowW {
			belowW = pw
		}
		if belowH > 0 {
			belowH += pageGap
		}
		belowH += ph
	}

	pageNodes := make([]pluginapi.UINode, 0, (winEnd-winStart+1)+16)
	pageNodes = appendChunkedSpacers(pageNodes, "page_spacer_above", aboveH, aboveW, pageGap)

	for p := winStart; p <= winEnd; p++ {
		pg := u.previewPages[p-1]
		pw := min(max(int(math.Round(pg.W*z)), 100), 8192)
		ph := min(max(int(math.Round(pg.H*z)), 100), 8192)

		assetRef := u.pageAssetRefLocked(pg)
		var canvasChildren []pluginapi.UINode
		if assetRef == "" {
			loadingText := u.t("pdf.rendering_page", "Rendering page...")
			isFailed := pg.Kind == "image"
			errDetail := ""
			if !isFailed {
				for ek, emsg := range u.previewRenderErr {
					if ek.docGen == u.docGen && ek.sourcePath == pg.SourcePath && ek.pageNum == pg.PDFPage && emsg != "" {
						isFailed = true
						errDetail = emsg
						break
					}
				}
			}
			if isFailed {
				loadingText = u.t("pdf.preview_render_failed", "Page preview failed to render")
				if errDetail != "" {
					loadingText = safeUIText(loadingText+": "+errDetail, 256)
				}
			}
			if isFailed {
				var errActions []pluginapi.UINode
				if pg.Kind == "pdf" {
					errActions = append(errActions, liveNode(fmt.Sprintf("pdf.retry_page_%d", pg.GlobalPage), pluginapi.UINodeButton, pluginapi.UIButtonProps{
						Label:   u.t("pdf.btn_retry", "Retry"),
						Variant: "secondary",
						Icon:    "refresh-cw",
						Height:  36,
					}))
				}
				canvasChildren = append(canvasChildren, liveNode(fmt.Sprintf("page_loading_%d", pg.GlobalPage), pluginapi.UINodeColumn, pluginapi.UIContainerProps{
					Width:       pw,
					Height:      ph,
					Justify:     "center",
					Align:       "center",
					NoFillWidth: true,
				},
					statusBox(fmt.Sprintf("page_err_%d", pg.GlobalPage), "danger", u.t("pdf.status_error", "ERROR"), loadingText, errActions...),
				))
			} else {
				canvasChildren = append(canvasChildren, liveNode(fmt.Sprintf("page_loading_%d", pg.GlobalPage), pluginapi.UINodeColumn, pluginapi.UIContainerProps{
					Width:       pw,
					Height:      ph,
					Justify:     "center",
					Align:       "center",
					NoFillWidth: true,
				},
					liveNode(fmt.Sprintf("page_loading_txt_%d", pg.GlobalPage), pluginapi.UINodeText, pluginapi.UITextProps{
						Text:    loadingText,
						Variant: "muted",
					}),
				))
			}
		}

		borderW := 1
		borderToken := "ink"
		if u.activeTab == "split" && u.splitMode == "range" && includedMap[pg.GlobalPage] {
			borderW = 3
			borderToken = "accent"
			leftVal := 8.0
			topVal := 8.0
			canvasChildren = append(canvasChildren, liveNode(fmt.Sprintf("page_sel_%d", pg.GlobalPage), pluginapi.UINodeRow, pluginapi.UIContainerProps{
				Absolute:    true,
				Left:        &leftVal,
				Top:         &topVal,
				PaddingH:    6,
				PaddingV:    2,
				Surface:     "accent",
				NoFillWidth: true,
			},
				liveNode(fmt.Sprintf("page_sel_txt_%d", pg.GlobalPage), pluginapi.UINodeText, pluginapi.UITextProps{
					Text:       u.t("pdf.extract_badge", "EXTRACT"),
					Variant:    "on_field",
					FontSize:   10,
					FontWeight: 700,
				}),
			))
		} else if u.activeTab == "split" && u.splitMode == "all" {
			chunkIdx := ((pg.GlobalPage - 1) / splitSpan) + 1
			leftVal := 8.0
			topVal := 8.0
			canvasChildren = append(canvasChildren, liveNode(fmt.Sprintf("page_chunk_%d", pg.GlobalPage), pluginapi.UINodeRow, pluginapi.UIContainerProps{
				Absolute:    true,
				Left:        &leftVal,
				Top:         &topVal,
				PaddingH:    6,
				PaddingV:    2,
				Surface:     "field_support",
				BorderSize:  1,
				NoFillWidth: true,
			},
				liveNode(fmt.Sprintf("page_chunk_txt_%d", pg.GlobalPage), pluginapi.UINodeText, pluginapi.UITextProps{
					Text:       fmt.Sprintf(u.t("pdf.split_chunk", "Part %d"), chunkIdx),
					FontSize:   10,
					FontWeight: 700,
				}),
			))
		}

		badgeText := fmt.Sprintf("%d", pg.GlobalPage)
		if u.activeTab == "merge" && len(u.mergeFiles) > 1 {
			badgeText = safeUIText(fmt.Sprintf("%s · %d", pg.SourceName, pg.PDFPage), 64)
		}
		rightVal := 8.0
		bottomVal := 8.0
		canvasChildren = append(canvasChildren, liveNode(fmt.Sprintf("page_badge_%d", pg.GlobalPage), pluginapi.UINodeRow, pluginapi.UIContainerProps{
			Absolute:    true,
			Right:       &rightVal,
			Bottom:      &bottomVal,
			PaddingH:    6,
			PaddingV:    2,
			Surface:     "paper",
			BorderSize:  1,
			NoFillWidth: true,
		},
			liveNode(fmt.Sprintf("page_badge_txt_%d", pg.GlobalPage), pluginapi.UINodeText, pluginapi.UITextProps{
				Text:        badgeText,
				FontSize:    10,
				Variant:     "muted",
				TabularNums: true,
			}),
		))

		if u.activeTab == "sign" {
			canvasChildren = append(canvasChildren, u.buildSignPageOverlaysLocked(pg, z, pw, ph)...)
		}

		pageNodes = append(pageNodes, liveNode(fmt.Sprintf("page_%d", pg.GlobalPage), pluginapi.UINodeCanvas, pluginapi.UICanvasProps{
			Width:         pw,
			Height:        ph,
			Src:           assetRef,
			Surface:       "paper",
			BorderWidth:   borderW,
			BorderToken:   borderToken,
			Shadow:        [2]int{6, 6},
			DropTarget:    u.activeTab == "sign",
			DropHighlight: u.activeTab == "sign",
			Clickable:     true,
		}, canvasChildren...))
	}

	pageNodes = appendChunkedSpacers(pageNodes, "page_spacer_below", belowH, belowW, pageGap)

	scrollY := min(max(u.targetScrollY, 0), maxScrollTargetY)
	scrollX := min(max(u.targetScrollX, 0), maxScrollTargetY)
	viewportNode := liveNode("pdf.viewport", pluginapi.UINodeScroll, pluginapi.UIContainerProps{
		Fill:           true,
		Grow:           true,
		Padding:        24,
		Gap:            pageGap,
		Align:          "center",
		Justify:        "center",
		Surface:        "ground",
		ScrollBoth:     true,
		TrackScroll:    true,
		PanOnDrag:      true,
		ZoomWithCursor: true,
		Clickable:      u.activeTab == "sign",
		ScrollTarget: &pluginapi.UIScrollTarget{
			X:      scrollX,
			HasX:   u.scrollHasX,
			Y:      scrollY,
			Seq:    u.scrollSeq,
			Smooth: u.scrollSmooth && u.scrollSeq > 1,
		},
	}, pageNodes...)

	stageChildren := make([]pluginapi.UINode, 0, 4)
	if u.previewEngineErr != nil && u.activeTab != "images" {
		stageChildren = append(stageChildren, u.buildPDFiumBannerLocked())
	}
	stageChildren = append(stageChildren, viewportNode)
	if u.railCollapsed || u.historyOpen {
		if strip := u.buildCollapsedStatusStripLocked(); strip != nil {
			stageChildren = append(stageChildren, *strip)
		}
	}
	stageChildren = append(stageChildren, u.buildStageFooterBarLocked(includedMap))

	return liveNode("pdf.stage_col", pluginapi.UINodeColumn, pluginapi.UIContainerProps{
		Fill:    true,
		Grow:    true,
		Surface: "ground",
	}, stageChildren...)
}

func (u *LiveUI) buildStageFooterBarLocked(includedMap map[int]bool) pluginapi.UINode {
	totalPages := len(u.previewPages)
	stepper := liveNode("pdf.page_stepper", pluginapi.UINodeRow, pluginapi.UIContainerProps{
		Surface:     "ground",
		BorderSize:  1,
		PaddingH:    4,
		PaddingV:    2,
		Gap:         4,
		Align:       "center",
		NoFillWidth: true,
	},
		liveNode("pdf.page_prev", pluginapi.UINodeButton, pluginapi.UIButtonProps{
			Label:    u.t("pdf.page_prev", "Previous Page"),
			Icon:     "chevron-left",
			IconOnly: true,
			Variant:  "ghost",
			Height:   36,
			Width:    36,
			Disabled: u.currentPage <= 1,
			Tooltip:  u.t("pdf.page_prev", "Previous Page") + " (←)",
		}),
		liveNode("pdf.page_jump_input", pluginapi.UINodeTextInput, pluginapi.UITextInputProps{
			Value:       u.pageJumpInput,
			Placeholder: fmt.Sprintf("%d", u.currentPage),
			Width:       52,
		}),
		liveNode("pdf.page_readout", pluginapi.UINodeText, pluginapi.UITextProps{
			Text:        fmt.Sprintf("/ %d", totalPages),
			FontSize:    12,
			FontWeight:  600,
			SingleLine:  true,
			TabularNums: true,
			PaddingH:    4,
		}),
		liveNode("pdf.page_next", pluginapi.UINodeButton, pluginapi.UIButtonProps{
			Label:    u.t("pdf.page_next", "Next Page"),
			Icon:     "chevron-right",
			IconOnly: true,
			Variant:  "ghost",
			Height:   36,
			Width:    36,
			Disabled: u.currentPage >= totalPages,
			Tooltip:  u.t("pdf.page_next", "Next Page") + " (→)",
		}),
	)

	zoomLabel := fmt.Sprintf("%.0f%%", u.effectiveZoomLocked()*100)
	zoomBox := liveNode("pdf.zoom_box", pluginapi.UINodeRow, pluginapi.UIContainerProps{
		Surface:     "ground",
		BorderSize:  1,
		PaddingH:    4,
		PaddingV:    2,
		Gap:         4,
		Align:       "center",
		NoFillWidth: true,
	},
		liveNode("pdf.zoom_out", pluginapi.UINodeButton, pluginapi.UIButtonProps{
			Label:    u.t("pdf.zoom_out", "Zoom Out"),
			Icon:     "zoom-out",
			IconOnly: true,
			Variant:  "ghost",
			Height:   36,
			Width:    36,
			Disabled: u.zoom <= minZoomFactor+0.01,
			Tooltip:  u.t("pdf.zoom_out", "Zoom Out") + " (-)",
		}),
		liveNode("pdf.zoom_fit", pluginapi.UINodeButton, pluginapi.UIButtonProps{
			Label:   u.t("pdf.zoom_fit", "Fit") + " · " + zoomLabel,
			Variant: "ghost",
			Height:  36,
			Tooltip: u.t("pdf.zoom_fit", "Fit") + " (0)",
		}),
		liveNode("pdf.zoom_100", pluginapi.UINodeButton, pluginapi.UIButtonProps{
			Label:   "100%",
			Variant: "ghost",
			Height:  36,
		}),
		liveNode("pdf.zoom_150", pluginapi.UINodeButton, pluginapi.UIButtonProps{
			Label:   "150%",
			Variant: "ghost",
			Height:  36,
		}),
		liveNode("pdf.zoom_200", pluginapi.UINodeButton, pluginapi.UIButtonProps{
			Label:   "200%",
			Variant: "ghost",
			Height:  36,
		}),
		liveNode("pdf.zoom_in", pluginapi.UINodeButton, pluginapi.UIButtonProps{
			Label:    u.t("pdf.zoom_in", "Zoom In"),
			Icon:     "zoom-in",
			IconOnly: true,
			Variant:  "ghost",
			Height:   36,
			Width:    36,
			Disabled: u.zoom >= maxZoomFactor-0.01,
			Tooltip:  u.t("pdf.zoom_in", "Zoom In") + " (=)",
		}),
	)

	barChildren := []pluginapi.UINode{stepper}
	if u.activeTab == "split" && u.splitMode == "range" {
		barChildren = append(barChildren, liveNode("pdf.stage.ctx_info", pluginapi.UINodeText, pluginapi.UITextProps{
			Text:        fmt.Sprintf(u.t("pdf.pages_selected", "%d selected"), len(includedMap)),
			FontSize:    12,
			Variant:     "muted",
			TabularNums: true,
			SingleLine:  true,
		}))
	} else if u.activeTab == "sign" {
		barChildren = append(barChildren, liveNode("pdf.stage.ctx_info", pluginapi.UINodeText, pluginapi.UITextProps{
			Text:        fmt.Sprintf(u.t("pdf.sigs_placed", "%d signatures"), len(u.placements)),
			FontSize:    12,
			Variant:     "muted",
			TabularNums: true,
			SingleLine:  true,
		}))
	}
	barChildren = append(barChildren, zoomBox)

	return liveNode("pdf.stage.footer", pluginapi.UINodeRow, pluginapi.UIContainerProps{
		Surface:     "paper",
		BorderSides: [4]int{2, 0, 0, 0},
		PaddingH:    12,
		PaddingV:    6,
		Gap:         12,
		Justify:     "center",
		Align:       "center",
		Wrap:        true,
	}, barChildren...)
}

func (u *LiveUI) buildPDFiumBannerLocked() pluginapi.UINode {
	title := u.t("pdf.pdfium_missing_title", "PDFium preview engine not configured")
	if errors.Is(u.previewEngineErr, pdfeng.ErrPDFiumInvalid) {
		title = u.t("pdf.pdfium_invalid_title", "PDFium preview engine failed to load")
	}
	dlLabel := u.t("pdf.btn_download_pdfium", "Download pdfium.wasm")
	if u.pdfiumDownloading && u.pdfiumDownloadMsg != "" {
		dlLabel = safeUIText(u.pdfiumDownloadMsg, 120)
	} else if u.pdfiumDownloadErr != "" {
		dlLabel = u.t("pdf.retry_download", "Retry Download")
	}
	return liveNode("pdfium_engine_banner", pluginapi.UINodeColumn, pluginapi.UIContainerProps{
		Surface:     "paper",
		BorderSides: [4]int{0, 0, 2, 4},
		BorderToken: "danger",
		Padding:     12,
		Gap:         8,
	},
		liveNode("pdfium_engine_title", pluginapi.UINodeText, pluginapi.UITextProps{
			Text:       title,
			FontWeight: 700,
			FontSize:   13,
		}),
		liveNode("pdfium_engine_desc", pluginapi.UINodeText, pluginapi.UITextProps{
			Text:     u.t("pdf.pdfium_missing_desc", "Download pdfium.wasm into your Shared Tools folder for local page previews, or choose a folder in App Settings."),
			Variant:  "muted",
			FontSize: 12,
		}),
		liveNode("pdfium_engine_actions", pluginapi.UINodeRow, pluginapi.UIContainerProps{
			Gap:   8,
			Align: "center",
			Wrap:  true,
		},
			liveNode("download_pdfium", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:    dlLabel,
				Variant:  "primary",
				Icon:     "download",
				Height:   36,
				Disabled: u.pdfiumDownloading,
				Tooltip:  safeUIText(u.pdfiumDownloadErr, 256),
			}),
			liveNode("download_pdfium_cancel", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:    u.t("pdf.btn_cancel", "Cancel"),
				Variant:  "danger",
				Icon:     "close",
				Height:   36,
				Disabled: !u.pdfiumDownloading,
			}),
			liveNode("open_settings", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:      u.t("pdf.btn_open_settings", "Open App Settings"),
				Variant:    "secondary",
				Icon:       "settings",
				Height:     36,
				HostAction: "open_app_settings",
			}),
			liveNode("retry_pdfium", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:   u.t("pdf.btn_reload_preview", "Reload Preview"),
				Variant: "secondary",
				Icon:    "refresh-cw",
				Height:  36,
			}),
		),
	)
}

func (u *LiveUI) buildCollapsedStatusStripLocked() *pluginapi.UINode {
	if u.probing {
		n := liveNode("pdf.stage.probing", pluginapi.UINodeProgress, pluginapi.UIProgressProps{
			Done:  0,
			Total: 0,
			Label: u.t("pdf.loading_files", "Inspecting files..."),
		})
		return &n
	}
	if u.activeTab == "sign" {
		if sb := u.buildSignExportBannerLocked(); sb != nil {
			return sb
		}
	}
	return u.buildStatusBannerLocked()
}

func (u *LiveUI) buildEmptyPreviewLocked() pluginapi.UINode {
	var title, desc, btnLabel, icon, pickID string
	var exts []string
	var multi bool

	switch u.activeTab {
	case "merge":
		title = u.t("pdf.empty_merge_title", "Merge PDF Documents")
		desc = u.t("pdf.empty_merge_desc", "Add two or more PDFs to preview pages in order and combine them into one file.")
		btnLabel = u.t("pdf.btn_add_pdfs", "Add PDFs...")
		icon = "file-text"
		pickID = "pdf.merge.empty_pick"
		exts = []string{"pdf"}
		multi = true
	case "split":
		title = u.t("pdf.empty_split_title", "Split or Extract PDF Pages")
		desc = u.t("pdf.empty_split_desc", "Select a PDF document to preview pages, split into chunks, or click pages to extract.")
		btnLabel = u.t("pdf.btn_select_pdf", "Choose PDF...")
		icon = "scissors"
		pickID = "pdf.split.empty_pick"
		exts = []string{"pdf"}
	case "organize":
		title = u.t("pdf.organize_choose", "Choose PDF to Organize...")
		desc = u.t("pdf.organize_hint", "Load a PDF to reorder, rotate, duplicate, delete, or insert blank pages.")
		btnLabel = u.t("pdf.btn_select_pdf", "Choose PDF...")
		icon = "file-text"
		pickID = "pdf.organize.empty_pick"
		exts = []string{"pdf"}
	case "protect":
		title = u.t("pdf.protect_choose_pdf", "Choose Target PDF...")
		desc = u.t("pdf.protect_empty_desc", "Optimize, encrypt, watermark, redact, or flatten PDF documents.")
		btnLabel = u.t("pdf.btn_select_pdf", "Choose PDF...")
		icon = "file-text"
		pickID = "pdf.protect.empty_pick"
		exts = []string{"pdf"}
	case "convert":
		switch u.convertSubMode {
		case "office":
			title = u.t("pdf.empty_office_title", "Convert Office Documents")
			desc = u.t("pdf.empty_office_desc", "Add Word, Excel, PowerPoint, iWork, or OpenDocument files to convert locally to PDF.")
			btnLabel = u.t("pdf.btn_add_office", "Add Documents...")
			icon = "office"
			pickID = "pdf.office.empty_pick"
			exts = []string{"doc", "docx", "xls", "xlsx", "ppt", "pptx", "odt", "ods", "odp", "rtf", "pages", "numbers", "key"}
			multi = true
		case "text_ocr":
			title = u.t("pdf.text_choose_pdf", "Choose PDF for Text / OCR...")
			desc = u.t("pdf.text_empty_desc", "Search embedded text, extract pages to .txt, or run offline Tesseract OCR.")
			btnLabel = u.t("pdf.btn_select_pdf", "Choose PDF...")
			icon = "file-text"
			pickID = "pdf.text.empty_pick"
			exts = []string{"pdf"}
		default:
			title = u.t("pdf.empty_images_title", "Convert Images to PDF")
			desc = u.t("pdf.empty_images_desc", "Add PNG, JPEG, WebP, or BMP images to preview and arrange them into a PDF.")
			btnLabel = u.t("pdf.btn_add_images", "Add Images...")
			icon = "image"
			pickID = "pdf.images.empty_pick"
			exts = []string{"png", "jpg", "jpeg", "webp", "bmp"}
			multi = true
		}
	case "images":
		title = u.t("pdf.empty_images_title", "Convert Images to PDF")
		desc = u.t("pdf.empty_images_desc", "Add PNG, JPEG, WebP, or BMP images to preview and arrange them into a PDF.")
		btnLabel = u.t("pdf.btn_add_images", "Add Images...")
		icon = "image"
		pickID = "pdf.images.empty_pick"
		exts = []string{"png", "jpg", "jpeg", "webp", "bmp"}
		multi = true
	case "office":
		title = u.t("pdf.empty_office_title", "Convert Office Documents")
		desc = u.t("pdf.empty_office_desc", "Add Word, Excel, PowerPoint, iWork, or OpenDocument files to convert locally to PDF.")
		btnLabel = u.t("pdf.btn_add_office", "Add Documents...")
		icon = "office"
		pickID = "pdf.office.empty_pick"
		exts = []string{"doc", "docx", "xls", "xlsx", "ppt", "pptx", "odt", "ods", "odp", "rtf", "pages", "numbers", "key"}
		multi = true
	}

	return liveNode("pdf.empty_wrap", pluginapi.UINodeColumn, pluginapi.UIContainerProps{
		Fill:    true,
		Surface: "ground",
		Justify: "center",
		Align:   "center",
		Padding: 24,
	},
		liveNode(pickID, pluginapi.UINodeEmpty, pluginapi.UIEmptyProps{
			Title:       title,
			Subtitle:    desc,
			ActionLabel: btnLabel,
			Icon:        icon,
			IconSize:    36,
			Width:       u.responsiveEmptyWidthLocked(),
			BorderWidth: 3,
			Shadow:      [2]int{5, 5},
			FileDrop:    u.tabFileDropPropsLocked(),
			PickFile: &pluginapi.UIFilePickerProps{
				Label:      btnLabel,
				Mode:       "open",
				Extensions: exts,
				Multiple:   multi,
			},
		}),
	)
}

func (u *LiveUI) buildOfficePreviewLedgerLocked() pluginapi.UINode {
	rows := []pluginapi.UINode{
		liveNode("pdf.office.preview_hint", pluginapi.UINodeText, pluginapi.UITextProps{
			Text:     u.t("pdf.office_preview_hint", "Ready to convert locally. Output PDFs will appear here once conversion finishes."),
			Variant:  "muted",
			FontSize: 12,
		}),
	}
	start := u.officeListPage * fileListPageSize
	if start >= len(u.officeFiles) {
		start = 0
	}
	end := min(start+fileListPageSize, len(u.officeFiles))
	for i := start; i < end; i++ {
		it := u.officeFiles[i]
		rows = append(rows, liveNode(fmt.Sprintf("pdf.office.card.%d", i), pluginapi.UINodeRow, pluginapi.UIContainerProps{
			PaddingV:    10,
			PaddingH:    12,
			Gap:         12,
			Align:       "center",
			Surface:     "paper",
			BorderSides: [4]int{0, 0, 1, 0},
			BorderToken: "quiet",
		},
			liveNode(fmt.Sprintf("pdf.office.card.%d.ic", i), pluginapi.UINodeIcon, pluginapi.UIIconProps{
				Name: "office",
				Size: 20,
				Tone: "accent",
			}),
			liveNode(fmt.Sprintf("pdf.office.card.%d.info", i), pluginapi.UINodeColumn, pluginapi.UIContainerProps{
				Gap:  2,
				Grow: true,
			},
				liveNode(fmt.Sprintf("pdf.office.card.%d.name", i), pluginapi.UINodeText, pluginapi.UITextProps{
					Text:       safeUIText(it.Name, 160),
					FontWeight: 600,
					SingleLine: true,
				}),
				liveNode(fmt.Sprintf("pdf.office.card.%d.meta", i), pluginapi.UINodeText, pluginapi.UITextProps{
					Text:        it.SizeStr,
					Variant:     "muted",
					FontSize:    11,
					TabularNums: true,
				}),
			),
		))
	}
	return liveNode("pdf.office.preview_scroll", pluginapi.UINodeScroll, pluginapi.UIContainerProps{
		Fill:    true,
		Padding: 24,
		Gap:     0,
		Surface: "ground",
	}, rows...)
}
