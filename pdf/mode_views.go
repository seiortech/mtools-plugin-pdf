package pdf

import (
	"fmt"

	pdfeng "github.com/seiortech/mtools-plugin-pdf/internal/pdf"
	"github.com/seiortech/mtools-sdk/pluginapi"
)

func (u *LiveUI) buildModeControlsLocked() []pluginapi.UINode {
	switch u.activeTab {
	case "merge":
		nodes := []pluginapi.UINode{
			u.buildSectionHeaderLocked("pdf.merge.hdr", u.t("pdf.staged_files", "Staged Files"), len(u.mergeFiles), "pdf.merge.clear"),
		}
		nodes = append(nodes, u.buildFileListLocked("pdf.merge.item", u.mergeFiles, true, u.mergeListPage, "pdf.merge")...)
		if len(u.mergeFiles) == 2 {
			nodes = append(nodes,
				liveNode("pdf.merge.interleave", pluginapi.UINodeToggle, pluginapi.UIToggleProps{
					Label:    u.t("pdf.merge_interleave", "Interleave pages (duplex front/back)"),
					Checked:  u.mergeInterleave,
					Disabled: u.running,
				}),
			)
			if u.mergeInterleave {
				nodes = append(nodes, liveNode("pdf.merge.reverse_back", pluginapi.UINodeToggle, pluginapi.UIToggleProps{
					Label:    u.t("pdf.merge_reverse_back", "Reverse back pages before interleaving"),
					Checked:  u.mergeReverseBack,
					Disabled: u.running,
				}))
			}
		}
		return nodes

	case "split":
		var nodes []pluginapi.UINode
		if u.splitFile != nil {
			meta := u.splitFile.SizeStr
			if u.splitFile.PageCount > 0 {
				if meta != "" {
					meta = fmt.Sprintf("%s · %d pp", meta, u.splitFile.PageCount)
				} else {
					meta = fmt.Sprintf("%d pp", u.splitFile.PageCount)
				}
			}
			nodes = append(nodes,
				u.buildSectionHeaderLocked("pdf.split.hdr", u.t("pdf.selected_document", "Document"), 1, "pdf.split.clear"),
				liveNode("pdf.split.file_row", pluginapi.UINodeRow, pluginapi.UIContainerProps{
					PaddingV:    8,
					PaddingH:    10,
					Gap:         8,
					Align:       "center",
					Surface:     "field_support",
					BorderSides: [4]int{0, 0, 1, 4},
					BorderToken: "accent",
				},
					liveNode("pdf.split.file_ic", pluginapi.UINodeIcon, pluginapi.UIIconProps{
						Name: "file-text",
						Size: 16,
						Tone: "accent",
					}),
					liveNode("pdf.split.info", pluginapi.UINodeColumn, pluginapi.UIContainerProps{
						Gap:  2,
						Grow: true,
					},
						liveNode("pdf.split.info_name", pluginapi.UINodeText, pluginapi.UITextProps{
							Text:       safeUIText(u.splitFile.Name, 120),
							FontSize:   13,
							FontWeight: 600,
							SingleLine: true,
						}),
						liveNode("pdf.split.info_meta", pluginapi.UINodeText, pluginapi.UITextProps{
							Text:        meta,
							FontSize:    11,
							TabularNums: true,
						}),
					),
				),
				dividerNode("pdf.split.div"),
			)
		}
		nodes = append(nodes, liveNode("pdf.split.mode", pluginapi.UINodeSelect, pluginapi.UISelectProps{
			Label:    u.t("pdf.split_method", "Split Method"),
			Value:    u.splitMode,
			Disabled: u.running,
			Options: []pluginapi.SurfaceOption{
				{Value: "all", Label: u.t("pdf.split_all", "Split by Page Span")},
				{Value: "range", Label: u.t("pdf.split_range", "Extract Page Range")},
				{Value: "bookmarks", Label: u.t("pdf.split_bookmarks", "Split by Bookmarks")},
				{Value: "maxsize", Label: u.t("pdf.split_maxsize", "Split by Max Size (MB)")},
			},
		}))
		if u.splitMode == "range" {
			nodes = append(nodes,
				liveNode("pdf.split.rangelbl", pluginapi.UINodeText, pluginapi.UITextProps{
					Text:       u.t("pdf.page_range", "Page Selection"),
					FontSize:   12,
					FontWeight: 700,
				}),
				liveNode("pdf.split.range", pluginapi.UINodeTextInput, pluginapi.UITextInputProps{
					Value:       u.splitPageRange,
					Placeholder: u.t("pdf.page_range_placeholder", "e.g. 1-3, 5, 8-10"),
					Disabled:    u.running,
				}),
			)
			if u.splitRangeErr != "" {
				nodes = append(nodes, statusBox("pdf.split.range_err", "danger", u.t("pdf.status_error", "ERROR"), safeUIText(u.splitRangeErr, 512)))
			}
		} else if u.splitMode == "maxsize" {
			nodes = append(nodes,
				liveNode("pdf.split.maxmblbl", pluginapi.UINodeText, pluginapi.UITextProps{
					Text:       u.t("pdf.split_max_mb_lbl", "Max File Size (MB)"),
					FontSize:   12,
					FontWeight: 700,
				}),
				liveNode("pdf.split.max_mb", pluginapi.UINodeTextInput, pluginapi.UITextInputProps{
					Value:       u.splitMaxMB,
					Placeholder: "5",
					Disabled:    u.running,
				}),
			)
		} else if u.splitMode == "bookmarks" {
			nodes = append(nodes, liveNode("pdf.split.bm_hint", pluginapi.UINodeText, pluginapi.UITextProps{
				Text:     u.t("pdf.split_bm_hint", "Splits at each top-level bookmark chapter."),
				Variant:  "muted",
				FontSize: 12,
			}))
		} else {
			nodes = append(nodes,
				liveNode("pdf.split.spanlbl", pluginapi.UINodeText, pluginapi.UITextProps{
					Text:       u.t("pdf.split_span", "Pages per File"),
					FontSize:   12,
					FontWeight: 700,
				}),
				liveNode("pdf.split.span", pluginapi.UINodeTextInput, pluginapi.UITextInputProps{
					Value:       u.splitSpan,
					Placeholder: "1",
					Disabled:    u.running,
				}),
			)
			if u.splitSpanErr != "" {
				nodes = append(nodes, statusBox("pdf.split.span_err", "danger", u.t("pdf.status_error", "ERROR"), safeUIText(u.splitSpanErr, 512)))
			}
		}
		return nodes

	case "organize":
		return u.buildOrganizeSidebarLocked()

	case "convert":
		nodes := []pluginapi.UINode{u.buildConvertSubTabsLocked()}
		switch u.convertSubMode {
		case "office":
			return append(nodes, u.buildOfficeModeControlsLocked()...)
		case "text_ocr":
			return append(nodes, u.buildTextOCRSidebarLocked()...)
		default:
			nodes = append(nodes, u.buildSectionHeaderLocked("pdf.images.hdr", u.t("pdf.staged_files", "Staged Files"), len(u.imageFiles), "pdf.images.clear"))
			return append(nodes, u.buildFileListLocked("pdf.images.item", u.imageFiles, true, u.imageListPage, "pdf.images")...)
		}

	case "protect":
		return u.buildProtectSidebarLocked()

	case "compare":
		return u.buildCompareSidebarLocked()

	case "images":
		nodes := []pluginapi.UINode{
			u.buildSectionHeaderLocked("pdf.images.hdr", u.t("pdf.staged_files", "Staged Files"), len(u.imageFiles), "pdf.images.clear"),
		}
		nodes = append(nodes, u.buildFileListLocked("pdf.images.item", u.imageFiles, true, u.imageListPage, "pdf.images")...)
		return nodes

	case "office":
		return u.buildOfficeModeControlsLocked()
	}
	return nil
}

func (u *LiveUI) buildOfficeModeControlsLocked() []pluginapi.UINode {
		officeStatus := u.officeStatus
		engineReady := officeStatus.HasAny()
		switch u.officeEngine {
		case pdfeng.OfficeEngineLibreOffice:
			engineReady = officeStatus.LibreOfficePath != ""
		case pdfeng.OfficeEngineMSOffice:
			engineReady = len(officeStatus.MSOfficeApps) > 0
		case pdfeng.OfficeEngineAppleIWork:
			engineReady = len(officeStatus.IWorkApps) > 0
		}
		detectLabel := u.t("pdf.office_detect_btn", "Auto-Detect LibreOffice")
		if u.detectingOffice {
			detectLabel = u.t("pdf.office_detecting", "Scanning...")
		}
		officeActions := []pluginapi.UINode{
			liveNode("pdf.office.detect_btn", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:    detectLabel,
				Variant:  "secondary",
				Height:   36,
				Disabled: u.detectingOffice,
			}),
			liveNode("pdf.office.settings_btn", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:      u.t("pdf.btn_open_settings", "Open Settings"),
				Variant:    "secondary",
				HostAction: "open_app_settings",
				Height:     36,
			}),
		}
		statusBoxNode := statusBox("pdf.office.status", "danger", u.t("pdf.status_missing", "MISSING"),
			u.t("pdf.office_engine_missing", "No Office conversion engine found. Install LibreOffice, Microsoft Office (Windows), or Apple Pages/Numbers/Keynote (macOS)."),
			officeActions...)
		if engineReady {
			statusBoxNode = statusBox("pdf.office.status", "success", u.t("pdf.status_ready", "READY"),
				fmt.Sprintf(u.t("pdf.office_engine_detected", "Detected: %s"), officeStatus.Summary()),
				officeActions...)
		}
		nodes := []pluginapi.UINode{
			statusBoxNode,
			u.buildSectionHeaderLocked("pdf.office.hdr", u.t("pdf.staged_files", "Staged Files"), len(u.officeFiles), "pdf.office.clear"),
		}
		nodes = append(nodes, u.buildFileListLocked("pdf.office.item", u.officeFiles, false, u.officeListPage, "pdf.office")...)
		return nodes
}

func (u *LiveUI) buildSectionHeaderLocked(id, title string, count int, clearID string) pluginapi.UINode {
	children := []pluginapi.UINode{
		liveNode(id+".title", pluginapi.UINodeText, pluginapi.UITextProps{
			Text:        fmt.Sprintf("%s (%d)", title, count),
			FontSize:    14,
			FontWeight:  700,
			TabularNums: true,
			Grow:        true,
		}),
	}
	if count > 0 {
		children = append(children, liveNode(clearID, pluginapi.UINodeButton, pluginapi.UIButtonProps{
			Label:    u.t("pdf.btn_clear", "Clear"),
			Variant:  "ghost",
			Height:   36,
			Disabled: u.running,
		}))
	}
	return liveNode(id, pluginapi.UINodeRow, pluginapi.UIContainerProps{
		Justify: "between",
		Align:   "center",
	}, children...)
}

func (u *LiveUI) activeSourceIdxLocked() int {
	if u.currentPage >= 1 && u.currentPage <= len(u.previewPages) {
		return u.previewPages[u.currentPage-1].SourceIdx
	}
	return -1
}

func (u *LiveUI) buildFileListLocked(prefix string, items []liveFileItem, reorderable bool, page int, pagePrefix string) []pluginapi.UINode {
	if len(items) == 0 {
		return []pluginapi.UINode{
			liveNode(prefix+".empty", pluginapi.UINodeText, pluginapi.UITextProps{
				Text:     u.t("pdf.queue_empty", "No files staged yet."),
				Variant:  "muted",
				FontSize: 12,
			}),
		}
	}
	start := max(page*fileListPageSize, 0)
	if start >= len(items) {
		start = 0
	}
	end := min(start+fileListPageSize, len(items))
	showThumbs := len(items) <= 12
	activeSrc := u.activeSourceIdxLocked()

	out := make([]pluginapi.UINode, 0, (end-start)+1)
	for i := start; i < end; i++ {
		it := items[i]
		id := fmt.Sprintf("%s.%d", prefix, i)
		meta := it.SizeStr
		if it.PageCount > 0 {
			if meta != "" {
				meta = fmt.Sprintf("%s · %d pp", meta, it.PageCount)
			} else {
				meta = fmt.Sprintf("%d pp", it.PageCount)
			}
		}

		isActive := i == activeSrc && u.activeTab != "office"
		rowSurface := "paper"
		borderToken := "quiet"
		borderSides := [4]int{0, 0, 1, 0}
		if isActive {
			rowSurface = "field_support"
			borderToken = "accent"
			borderSides = [4]int{0, 0, 1, 4}
		}

		var rowChildren []pluginapi.UINode
		if showThumbs && it.AssetRef != "" {
			rowChildren = append(rowChildren, liveNode(id+".thumb", pluginapi.UINodeImage, pluginapi.UIImageProps{
				Src: it.AssetRef, Fit: "contain", Width: 32, Height: 32,
			}))
		} else {
			iconName := "file-text"
			if it.AssetRef != "" || it.ImgW > 0 {
				iconName = "image"
			}
			rowChildren = append(rowChildren, liveNode(id+".ic", pluginapi.UINodeIcon, pluginapi.UIIconProps{
				Name: iconName, Size: 16, Tone: "muted",
			}))
		}

		metaVariant := "muted"
		if isActive {
			metaVariant = ""
		}
		infoCol := liveNode(id+".info", pluginapi.UINodeColumn, pluginapi.UIContainerProps{
			Gap:  2,
			Grow: true,
		},
			liveNode(id+".jump", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:   safeUIText(it.Name, 120),
				Variant: "ghost",
				Height:  36,
				Tooltip: safeUIText(meta, 256),
			}),
			liveNode(id+".meta", pluginapi.UINodeText, pluginapi.UITextProps{
				Text:        safeUIText(meta, 120),
				Variant:     metaVariant,
				FontSize:    11,
				TabularNums: true,
				SingleLine:  true,
			}),
		)
		rowChildren = append(rowChildren, infoCol)

		if reorderable {
			gripTip := u.t("pdf.drag_reorder", "Drag to reorder")
			upTip := u.t("pdf.move_up", "Move Up")
			downTip := u.t("pdf.move_down", "Move Down")
			rowChildren = append(rowChildren,
				liveNode(id+".grip", pluginapi.UINodeButton, pluginapi.UIButtonProps{
					Label:       gripTip,
					Icon:        "grip",
					IconOnly:    true,
					Variant:     "ghost",
					Width:       36,
					Height:      36,
					Disabled:    u.running,
					Tooltip:     gripTip,
					DragPayload: fmt.Sprintf("queue:%s:%d", u.activeTab, i),
				}),
				liveNode(id+".up", pluginapi.UINodeButton, pluginapi.UIButtonProps{
					Label:    upTip,
					Icon:     "chevron-up",
					IconOnly: true,
					Variant:  "secondary",
					Width:    36,
					Height:   36,
					Disabled: u.running || i == 0,
					Tooltip:  upTip,
				}),
				liveNode(id+".down", pluginapi.UINodeButton, pluginapi.UIButtonProps{
					Label:    downTip,
					Icon:     "chevron-down",
					IconOnly: true,
					Variant:  "secondary",
					Width:    36,
					Height:   36,
					Disabled: u.running || i == len(items)-1,
					Tooltip:  downTip,
				}),
			)
		}
		rmTip := u.t("pdf.remove_file", "Remove")
		rowChildren = append(rowChildren,
			liveNode(id+".rm", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:    rmTip,
				Icon:     "close",
				IconOnly: true,
				Variant:  "ghost",
				Width:    36,
				Height:   36,
				Disabled: u.running,
				Tooltip:  rmTip,
			}),
		)
		out = append(out, liveNode(id, pluginapi.UINodeRow, pluginapi.UIContainerProps{
			PaddingV:    6,
			PaddingH:    6,
			Gap:         6,
			Align:       "center",
			Surface:     rowSurface,
			BorderSides: borderSides,
			BorderToken: borderToken,
			DropTarget:  reorderable,
			DropEdge:    reorderable,
		}, rowChildren...))
	}

	if len(items) > fileListPageSize {
		totalPages := (len(items) + fileListPageSize - 1) / fileListPageSize
		curPage := start/fileListPageSize + 1
		out = append(out, liveNode(pagePrefix+".pager", pluginapi.UINodeRow, pluginapi.UIContainerProps{
			Justify: "between",
			Align:   "center",
			Gap:     6,
		},
			liveNode(pagePrefix+".prev_page", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:    u.t("pdf.page_prev", "Previous Page"),
				Icon:     "chevron-left",
				IconOnly: true,
				Variant:  "secondary",
				Width:    36,
				Height:   36,
				Disabled: curPage <= 1,
				Tooltip:  u.t("pdf.page_prev", "Previous Page"),
			}),
			liveNode(pagePrefix+".page_lbl", pluginapi.UINodeText, pluginapi.UITextProps{
				Text:        fmt.Sprintf(u.t("pdf.queue_page", "Page %d / %d"), curPage, totalPages),
				FontSize:    11,
				Variant:     "muted",
				TabularNums: true,
			}),
			liveNode(pagePrefix+".next_page", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:    u.t("pdf.page_next", "Next Page"),
				Icon:     "chevron-right",
				IconOnly: true,
				Variant:  "secondary",
				Width:    36,
				Height:   36,
				Disabled: curPage >= totalPages,
				Tooltip:  u.t("pdf.page_next", "Next Page"),
			}),
		))
	}
	return out
}

func quickJumpPageNumbers(current, total, maxChips int) []int {
	if total <= 0 || maxChips <= 0 {
		return nil
	}
	if total <= maxChips {
		pages := make([]int, total)
		for i := range pages {
			pages[i] = i + 1
		}
		return pages
	}
	if current < 1 {
		current = 1
	} else if current > total {
		current = total
	}
	midSlots := maxChips - 2
	start := current - midSlots/2
	if start < 2 {
		start = 2
	}
	end := start + midSlots - 1
	if end >= total {
		end = total - 1
		start = max(2, end-midSlots+1)
	}
	out := make([]int, 0, maxChips)
	out = append(out, 1)
	for p := start; p <= end; p++ {
		out = append(out, p)
	}
	out = append(out, total)
	return out
}

func (u *LiveUI) buildPageJumpLocked() pluginapi.UINode {
	total := len(u.previewPages)
	toggleIcon := "chevron-down"
	if u.pageJumpExpanded {
		toggleIcon = "chevron-up"
	}
	children := []pluginapi.UINode{
		liveNode("pdf.page_jump_toggle", pluginapi.UINodeButton, pluginapi.UIButtonProps{
			Label:    fmt.Sprintf("%s (%d)", u.t("pdf.pages_quick_jump", "Pages"), total),
			Icon:     toggleIcon,
			Variant:  "ghost",
			Height:   36,
			Selected: u.pageJumpExpanded,
		}),
	}
	if u.pageJumpExpanded {
		pages := quickJumpPageNumbers(u.currentPage, total, 24)
		chips := make([]pluginapi.UINode, 0, len(pages))
		for _, p := range pages {
			chips = append(chips, liveNode(fmt.Sprintf("rail_page_%d", p), pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:    fmt.Sprintf("%d", p),
				Variant:  "secondary",
				Selected: p == u.currentPage,
				Height:   36,
			}))
		}
		children = append(children, liveNode("pdf.page_jump_grid", pluginapi.UINodeRow, pluginapi.UIContainerProps{
			Gap:  6,
			Wrap: true,
		}, chips...))
	}
	return liveNode("pdf.page_jump_sec", pluginapi.UINodeColumn, pluginapi.UIContainerProps{
		Gap: 8,
	}, children...)
}
