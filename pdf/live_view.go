package pdf

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	pdfeng "github.com/seiortech/mtools-plugin-pdf/internal/pdf"
	"github.com/seiortech/mtools-sdk/job"
	"github.com/seiortech/mtools-sdk/pluginapi"
)

func (u *LiveUI) buildTreeLocked() pluginapi.UITree {
	u.rev++
	stacked := u.viewportW > 0 && u.viewportW < 720
	collapsed := u.railCollapsed && !stacked
	splitW := u.railWidth
	if collapsed {
		splitW = 48
	}
	if splitW < minRailWidth && !collapsed {
		splitW = defaultRailWidth
	}
	if splitW > maxRailWidth {
		splitW = maxRailWidth
	}

	var shortcuts []string
	if !u.studio.open && !u.shortcutsModalOpen && u.vaultDeleteConfirmID == "" {
		shortcuts = []string{
			"Escape",
			"1", "2", "3", "4", "5", "6", "7",
			"Home", "End", "PageUp", "PageDown", "ArrowLeft", "ArrowRight",
			"=", "-", "0", "Mod+=", "Mod+-", "Mod+0", "Shift+=",
			"Mod+Z", "Mod+Shift+Z", "Ctrl+Y",
			"Mod+Enter", "H", "Shift+/",
		}
		if u.activeTab == "split" && u.splitMode == "range" {
			shortcuts = append(shortcuts, "Space")
		}
		if u.activeTab == "sign" && !u.signExporting {
			shortcuts = append(shortcuts,
				"Delete", "Backspace", "L", "Mod+L", "Mod+D",
				"[", "]",
				"ArrowUp", "ArrowDown",
				"Shift+ArrowLeft", "Shift+ArrowRight", "Shift+ArrowUp", "Shift+ArrowDown",
			)
		}
	}

	rootChildren := []pluginapi.UINode{
		u.buildTopBarLocked(collapsed, stacked),
		liveNode("pdf.main_split", pluginapi.UINodeSplit, pluginapi.UISplitProps{
			Axis:               "h",
			Size:               splitW,
			Min:                minRailWidth,
			Max:                maxRailWidth,
			DefaultSize:        defaultRailWidth,
			Collapsible:        !stacked,
			Collapsed:          collapsed,
			ResetOnDoubleClick: true,
		},
			u.buildPreviewPaneLocked(),
			u.buildRightPanelLocked(collapsed),
		),
	}
	if u.studio.open {
		rootChildren = append(rootChildren, u.buildStudioDialogLocked())
	} else if u.vaultDeleteConfirmID != "" {
		rootChildren = append(rootChildren, u.buildVaultDeleteDialogLocked())
	} else if u.shortcutsModalOpen {
		rootChildren = append(rootChildren, u.buildShortcutsDialogLocked())
	} else if u.detectModalOpen && len(u.detectCandidates) > 0 {
		rootChildren = append(rootChildren, u.buildDetectBinaryDialogLocked())
	}

	root := liveNode("pdf.root", pluginapi.UINodeColumn, pluginapi.UIContainerProps{
		Fill:      true,
		Surface:   "ground",
		Shortcuts: shortcuts,
		FileDrop:  u.tabFileDropPropsLocked(),
	}, rootChildren...)
	return pluginapi.UITree{Rev: max(u.rev, 1), Root: root}
}

func (u *LiveUI) tabFileDropPropsLocked() *pluginapi.UIFileDropProps {
	if u.running || u.signExporting || u.studio.open {
		return nil
	}
	switch u.activeTab {
	case "merge":
		return &pluginapi.UIFileDropProps{
			Extensions: []string{"pdf"},
			Multiple:   true,
			Hint:       u.t("pdf.drop_pdfs", "Drop PDFs to merge"),
		}
	case "split":
		return &pluginapi.UIFileDropProps{
			Extensions: []string{"pdf"},
			Multiple:   false,
			Hint:       u.t("pdf.drop_pdf", "Drop a PDF to split"),
		}
	case "organize":
		return &pluginapi.UIFileDropProps{
			Extensions: []string{"pdf"},
			Multiple:   false,
			Hint:       u.t("pdf.drop_pdf_organize", "Drop a PDF to organize"),
		}
	case "convert":
		if u.convertSubMode == "office" {
			return &pluginapi.UIFileDropProps{
				Extensions: []string{"doc", "docx", "xls", "xlsx", "ppt", "pptx", "odt", "ods", "odp", "rtf", "pages", "numbers", "key", "csv"},
				Multiple:   true,
				Hint:       u.t("pdf.drop_office", "Drop Office documents"),
			}
		}
		if u.convertSubMode == "text_ocr" {
			return &pluginapi.UIFileDropProps{
				Extensions: []string{"pdf"},
				Multiple:   false,
				Hint:       u.t("pdf.drop_pdf_text", "Drop a PDF for text / OCR"),
			}
		}
		return &pluginapi.UIFileDropProps{
			Extensions: []string{"png", "jpg", "jpeg", "webp", "bmp"},
			Multiple:   true,
			Hint:       u.t("pdf.drop_images", "Drop images to convert"),
		}
	case "protect":
		return &pluginapi.UIFileDropProps{
			Extensions: []string{"pdf"},
			Multiple:   false,
			Hint:       u.t("pdf.drop_pdf_protect", "Drop a PDF to protect or clean"),
		}
	case "compare":
		return &pluginapi.UIFileDropProps{
			Extensions: []string{"pdf"},
			Multiple:   true,
			Hint:       u.t("pdf.drop_pdf_compare", "Drop PDFs to compare"),
		}
	case "images":
		return &pluginapi.UIFileDropProps{
			Extensions: []string{"png", "jpg", "jpeg", "webp", "bmp"},
			Multiple:   true,
			Hint:       u.t("pdf.drop_images", "Drop images to convert"),
		}
	case "office":
		return &pluginapi.UIFileDropProps{
			Extensions: []string{"doc", "docx", "xls", "xlsx", "ppt", "pptx", "odt", "ods", "odp", "rtf", "pages", "numbers", "key", "csv"},
			Multiple:   true,
			Hint:       u.t("pdf.drop_office", "Drop Office documents"),
		}
	case "sign":
		return &pluginapi.UIFileDropProps{
			Extensions: []string{"pdf"},
			Multiple:   false,
			Hint:       u.t("pdf.drop_pdf_sign", "Drop a PDF to sign"),
		}
	}
	return nil
}

func (u *LiveUI) buildTopBarLocked(collapsed, stacked bool) pluginapi.UINode {
	leftGroup := liveNode("pdf.topbar.left", pluginapi.UINodeRow, pluginapi.UIContainerProps{
		Gap:   10,
		Align: "center",
		Grow:  true,
	},
		liveNode("pdf.tabs", pluginapi.UINodeTabs, pluginapi.UITabsProps{
			Active:  u.activeTab,
			Compact: true,
			Tabs: []pluginapi.SurfaceOption{
				{Value: "merge", Label: u.t("pdf.tab_merge", "Merge")},
				{Value: "split", Label: u.t("pdf.tab_split", "Split")},
				{Value: "organize", Label: u.t("pdf.tab_organize", "Organize")},
				{Value: "convert", Label: u.t("pdf.tab_convert", "Convert")},
				{Value: "protect", Label: u.t("pdf.tab_protect", "Protect")},
				{Value: "compare", Label: u.t("pdf.tab_compare", "Compare")},
				{Value: "sign", Label: u.t("pdf.tab_sign", "Sign")},
			},
		}),
	)

	var rightControls []pluginapi.UINode
	rightControls = append(rightControls, u.buildTopBarAddButtonLocked())

	if collapsed {
		if u.activeTab == "sign" {
			if u.signExporting {
				rightControls = append(rightControls, liveNode("pdf.sign.cancel_export_top", pluginapi.UINodeButton, pluginapi.UIButtonProps{
					Label:   u.t("pdf.btn_cancel", "Cancel"),
					Variant: "danger",
					Icon:    "close",
					Height:  36,
				}))
			} else {
				defaultOut := u.defaultSignedOutputPathLocked()
				rightControls = append(rightControls, liveNode("pdf.sign.finish_sign_top", pluginapi.UINodeButton, pluginapi.UIButtonProps{
					Label:    u.t("pdfsign.btn_finish_export", "Finish & Sign"),
					Variant:  "primary",
					Icon:     "signature",
					Height:   36,
					Shortcut: "Mod+S",
					Disabled: u.signFile == nil || len(u.placements) == 0,
					PickFile: &pluginapi.UIFilePickerProps{
						Label:      u.t("pdfsign.btn_finish_export", "Finish & Sign"),
						Mode:       "save",
						Value:      defaultOut,
						Extensions: []string{"pdf"},
					},
				}))
			}
		} else {
			if u.running {
				rightControls = append(rightControls, liveNode("pdf.cancel_top", pluginapi.UINodeButton, pluginapi.UIButtonProps{
					Label:   u.t("pdf.btn_cancel", "Cancel"),
					Variant: "danger",
					Icon:    "close",
					Height:  36,
				}))
			} else {
				label, icon := u.runActionMetaLocked()
				rightControls = append(rightControls, liveNode("pdf.run_top", pluginapi.UINodeButton, pluginapi.UIButtonProps{
					Label:    safeUIText(label, 120),
					Variant:  "primary",
					Icon:     icon,
					Height:   36,
					Disabled: !u.canRunLocked(),
				}))
			}
		}
	}

	histVariant := "secondary"
	if u.historyOpen {
		histVariant = "primary"
	}
	queueVariant := "secondary"
	if u.queueOpen {
		queueVariant = "primary"
	}
	rightControls = append(rightControls,
		liveNode("pdf.shortcuts_btn", pluginapi.UINodeButton, pluginapi.UIButtonProps{
			Label:   "?",
			Variant: "secondary",
			Width:   36,
			Height:  36,
			Tooltip: u.t("pdf.shortcuts_title", "Keyboard Shortcuts") + " (?)",
		}),
		liveNode("pdf.queue_toggle", pluginapi.UINodeButton, pluginapi.UIButtonProps{
			Label:   fmt.Sprintf("%s (%d)", u.t("pdf.queue_tab", "Queue"), len(u.batchQueue)),
			Variant: queueVariant,
			Height:  36,
		}),
		liveNode("pdf.history_toggle", pluginapi.UINodeButton, pluginapi.UIButtonProps{
			Label:   fmt.Sprintf("%s (%d)", u.t("pdf.history_tab", "History"), len(u.historyItems)),
			Variant: histVariant,
			Height:  36,
		}),
	)

	if !stacked {
		toggleIcon := "collapse-right"
		toggleTip := u.t("pdf.panel_collapse", "Collapse Panel")
		if collapsed {
			toggleIcon = "collapse-left"
			toggleTip = u.t("pdf.panel_expand", "Expand Panel")
		}
		rightControls = append(rightControls, liveNode("pdf.rail_toggle", pluginapi.UINodeButton, pluginapi.UIButtonProps{
			Label:    toggleTip,
			Icon:     toggleIcon,
			IconOnly: true,
			Variant:  "secondary",
			Width:    36,
			Height:   36,
			Tooltip:  toggleTip,
		}))
	}

	rightGroup := liveNode("pdf.topbar.right", pluginapi.UINodeRow, pluginapi.UIContainerProps{
		Gap:         8,
		Align:       "center",
		NoFillWidth: true,
		Wrap:        true,
	}, rightControls...)

	return liveNode("pdf.topbar", pluginapi.UINodeRow, pluginapi.UIContainerProps{
		PaddingH:    16,
		PaddingV:    8,
		Gap:         8,
		Wrap:        true,
		Justify:     "between",
		Align:       "center",
		Surface:     "paper",
		BorderSides: [4]int{0, 0, 2, 0},
	}, leftGroup, rightGroup)
}

func (u *LiveUI) buildTopBarAddButtonLocked() pluginapi.UINode {
	switch u.activeTab {
	case "merge":
		return liveNode("pdf.merge.pick", pluginapi.UINodeButton, pluginapi.UIButtonProps{
			Label:    u.t("pdf.btn_add_pdfs", "Add PDFs..."),
			Variant:  "secondary",
			Icon:     "plus",
			Height:   36,
			Shortcut: "Mod+O",
			Disabled: u.running,
			PickFile: &pluginapi.UIFilePickerProps{
				Label:      u.t("pdf.btn_add_pdfs", "Add PDFs..."),
				Mode:       "open",
				Extensions: []string{"pdf"},
				Multiple:   true,
			},
		})
	case "split":
		return liveNode("pdf.split.pick", pluginapi.UINodeButton, pluginapi.UIButtonProps{
			Label:    u.t("pdf.btn_select_pdf", "Choose PDF..."),
			Variant:  "secondary",
			Icon:     "file-text",
			Height:   36,
			Shortcut: "Mod+O",
			Disabled: u.running,
			PickFile: &pluginapi.UIFilePickerProps{
				Label:      u.t("pdf.btn_select_pdf", "Choose PDF..."),
				Mode:       "open",
				Extensions: []string{"pdf"},
			},
		})
	case "organize":
		return liveNode("pdf.organize.pick_top", pluginapi.UINodeButton, pluginapi.UIButtonProps{
			Label:    u.t("pdf.btn_select_pdf", "Choose PDF..."),
			Variant:  "secondary",
			Icon:     "file-text",
			Height:   36,
			Shortcut: "Mod+O",
			Disabled: u.running,
			PickFile: &pluginapi.UIFilePickerProps{
				Label:      u.t("pdf.btn_select_pdf", "Choose PDF..."),
				Mode:       "open",
				Extensions: []string{"pdf"},
			},
		})
	case "convert":
		if u.convertSubMode == "office" {
			return liveNode("pdf.office.pick", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:    u.t("pdf.btn_add_office", "Add Documents..."),
				Variant:  "secondary",
				Icon:     "office",
				Height:   36,
				Shortcut: "Mod+O",
				Disabled: u.running,
				PickFile: &pluginapi.UIFilePickerProps{
					Label:      u.t("pdf.btn_add_office", "Add Documents..."),
					Mode:       "open",
					Extensions: []string{"doc", "docx", "xls", "xlsx", "ppt", "pptx", "odt", "ods", "odp", "rtf", "pages", "numbers", "key"},
					Multiple:   true,
				},
			})
		}
		if u.convertSubMode == "text_ocr" {
			return liveNode("pdf.text.pick_top", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:    u.t("pdf.btn_select_pdf", "Choose PDF..."),
				Variant:  "secondary",
				Icon:     "file-text",
				Height:   36,
				Shortcut: "Mod+O",
				Disabled: u.ocrRunning,
				PickFile: &pluginapi.UIFilePickerProps{
					Label:      u.t("pdf.btn_select_pdf", "Choose PDF..."),
					Mode:       "open",
					Extensions: []string{"pdf"},
				},
			})
		}
		return liveNode("pdf.images.pick", pluginapi.UINodeButton, pluginapi.UIButtonProps{
			Label:    u.t("pdf.btn_add_images", "Add Images..."),
			Variant:  "secondary",
			Icon:     "image",
			Height:   36,
			Shortcut: "Mod+O",
			Disabled: u.running,
			PickFile: &pluginapi.UIFilePickerProps{
				Label:      u.t("pdf.btn_add_images", "Add Images..."),
				Mode:       "open",
				Extensions: []string{"png", "jpg", "jpeg", "webp", "bmp"},
				Multiple:   true,
			},
		})
	case "protect":
		return liveNode("pdf.protect.pick_top", pluginapi.UINodeButton, pluginapi.UIButtonProps{
			Label:    u.t("pdf.btn_select_pdf", "Choose PDF..."),
			Variant:  "secondary",
			Icon:     "file-text",
			Height:   36,
			Shortcut: "Mod+O",
			Disabled: u.running,
			PickFile: &pluginapi.UIFilePickerProps{
				Label:      u.t("pdf.btn_select_pdf", "Choose PDF..."),
				Mode:       "open",
				Extensions: []string{"pdf"},
			},
		})
	case "compare":
		return liveNode("pdf.compare.pick_a_top", pluginapi.UINodeButton, pluginapi.UIButtonProps{
			Label:    u.t("pdf.compare_pick_a", "Choose Baseline PDF (A)..."),
			Variant:  "secondary",
			Icon:     "file-text",
			Height:   36,
			Shortcut: "Mod+O",
			Disabled: u.compareBusy,
			PickFile: &pluginapi.UIFilePickerProps{
				Label:      u.t("pdf.compare_pick_a", "Choose Baseline PDF (A)..."),
				Mode:       "open",
				Extensions: []string{"pdf"},
			},
		})
	case "images":
		return liveNode("pdf.images.pick", pluginapi.UINodeButton, pluginapi.UIButtonProps{
			Label:    u.t("pdf.btn_add_images", "Add Images..."),
			Variant:  "secondary",
			Icon:     "image",
			Height:   36,
			Shortcut: "Mod+O",
			Disabled: u.running,
			PickFile: &pluginapi.UIFilePickerProps{
				Label:      u.t("pdf.btn_add_images", "Add Images..."),
				Mode:       "open",
				Extensions: []string{"png", "jpg", "jpeg", "webp", "bmp"},
				Multiple:   true,
			},
		})
	case "office":
		return liveNode("pdf.office.pick", pluginapi.UINodeButton, pluginapi.UIButtonProps{
			Label:    u.t("pdf.btn_add_office", "Add Documents..."),
			Variant:  "secondary",
			Icon:     "office",
			Height:   36,
			Shortcut: "Mod+O",
			Disabled: u.running,
			PickFile: &pluginapi.UIFilePickerProps{
				Label:      u.t("pdf.btn_add_office", "Add Documents..."),
				Mode:       "open",
				Extensions: []string{"doc", "docx", "xls", "xlsx", "ppt", "pptx", "odt", "ods", "odp", "rtf", "pages", "numbers", "key"},
				Multiple:   true,
			},
		})
	default: // "sign"
		return liveNode("pdf.sign.open_pdf", pluginapi.UINodeButton, pluginapi.UIButtonProps{
			Label:    u.t("pdfsign.btn_open_pdf", "Open PDF..."),
			Variant:  "secondary",
			Icon:     "file-text",
			Height:   36,
			Shortcut: "Mod+O",
			Disabled: u.signExporting,
			PickFile: &pluginapi.UIFilePickerProps{
				Label:      u.t("pdfsign.btn_open_pdf", "Open PDF..."),
				Mode:       "open",
				Extensions: []string{"pdf"},
			},
		})
	}
}

func (u *LiveUI) buildPrimaryRunButtonLocked() pluginapi.UINode {
	label, icon := u.runActionMetaLocked()
	return liveNode("pdf.run", pluginapi.UINodeButton, pluginapi.UIButtonProps{
		Label:    safeUIText(label, 120),
		Variant:  "primary",
		Icon:     icon,
		Height:   44,
		Grow:     true,
		Shortcut: "Mod+Enter",
		Disabled: !u.canRunLocked(),
	})
}

func (u *LiveUI) runActionMetaLocked() (label, icon string) {
	switch u.activeTab {
	case "merge":
		return u.t("pdf.btn_merge", "Merge PDFs"), "file-text"
	case "split":
		if u.splitMode == "range" {
			return u.t("pdf.btn_extract", "Extract Pages"), "scissors"
		}
		return u.t("pdf.btn_split", "Split PDF"), "scissors"
	case "organize":
		return u.t("pdf.btn_organize", "Save Organized PDF"), "file-text"
	case "convert":
		if u.convertSubMode == "office" {
			return u.t("pdf.btn_office", "Convert Documents"), "office"
		}
		return u.t("pdf.btn_images", "Convert to PDF"), "image"
	case "protect":
		switch u.protectSubMode {
		case "optimize":
			return u.t("pdf.btn_optimize", "Optimize & Scrub"), "file-text"
		case "password":
			if u.encMode == "unlock" {
				return u.t("pdf.btn_unlock", "Unlock PDF"), "file-text"
			}
			return u.t("pdf.btn_protect", "Encrypt PDF"), "file-text"
		case "watermark":
			if u.wmMode == "bates" {
				return u.t("pdf.btn_bates", "Apply Bates"), "file-text"
			}
			return u.t("pdf.btn_watermark", "Apply Watermark"), "file-text"
		case "redact":
			return u.t("pdf.btn_redact", "Apply Redaction"), "file-text"
		case "forms":
			return u.t("pdf.btn_flatten", "Save / Flatten PDF"), "file-text"
		}
		return u.t("pdf.btn_run", "Run"), "file-text"
	case "images":
		return u.t("pdf.btn_images", "Convert to PDF"), "image"
	case "office":
		return u.t("pdf.btn_office", "Convert Documents"), "office"
	default:
		return u.t("pdf.btn_run", "Run"), "file-text"
	}
}

func (u *LiveUI) buildRightPanelLocked(collapsed bool) pluginapi.UINode {
	if collapsed {
		ic := "file-text"
		if u.activeTab == "sign" {
			ic = "signature"
		}
		return liveNode("pdf.rail_collapsed", pluginapi.UINodeColumn, pluginapi.UIContainerProps{
			Width:       48,
			FillHeight:  true,
			PaddingV:    12,
			Gap:         12,
			Align:       "center",
			Surface:     "paper",
			BorderSides: [4]int{0, 0, 0, 2},
		},
			liveNode("pdf.rail_expand", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:    u.t("pdf.panel_expand", "Expand Panel"),
				Icon:     "collapse-left",
				IconOnly: true,
				Variant:  "ghost",
				Width:    36,
				Height:   36,
				Tooltip:  u.t("pdf.panel_expand", "Expand Panel"),
			}),
			liveNode("pdf.rail_ic", pluginapi.UINodeIcon, pluginapi.UIIconProps{
				Name: ic,
				Size: 18,
				Tone: "accent",
			}),
			liveNode("pdf.rail_pg_badge", pluginapi.UINodeText, pluginapi.UITextProps{
				Text:        fmt.Sprintf("%d/%d", u.currentPage, max(len(u.previewPages), 1)),
				FontSize:    11,
				FontWeight:  700,
				TabularNums: true,
			}),
		)
	}

	var sections []pluginapi.UINode

	if u.probing {
		sections = append(sections, liveNode("pdf.probing", pluginapi.UINodeProgress, pluginapi.UIProgressProps{
			Done:  0,
			Total: 0,
			Label: u.t("pdf.loading_files", "Inspecting files..."),
		}))
	}

	// Active background job progress is visible across all tabs (including Sign).
	if banner := u.buildStatusBannerLocked(); banner != nil {
		sections = append(sections, *banner)
	}

	if u.queueOpen {
		qSections := u.buildBatchQueuePanelLocked()
		return liveNode("pdf.right_panel", pluginapi.UINodeColumn, pluginapi.UIContainerProps{
			FillHeight:  true,
			Gap:         0,
			Surface:     "paper",
			BorderSides: [4]int{0, 0, 0, 2},
		},
			liveNode("pdf.rail.scroll", pluginapi.UINodeScroll, pluginapi.UIContainerProps{
				Surface: "paper",
				Padding: 14,
				Gap:     12,
				Grow:    true,
			}, qSections...),
		)
	}

	if u.historyOpen {
		histSections := []pluginapi.UINode{u.buildHistoryPanelLocked()}
		return liveNode("pdf.right_panel", pluginapi.UINodeColumn, pluginapi.UIContainerProps{
			FillHeight:  true,
			Gap:         0,
			Surface:     "paper",
			BorderSides: [4]int{0, 0, 0, 2},
		},
			liveNode("pdf.rail.scroll", pluginapi.UINodeScroll, pluginapi.UIContainerProps{
				Surface: "paper",
				Padding: 14,
				Gap:     12,
				Grow:    true,
			}, histSections...),
		)
	}

	if u.activeTab == "sign" {
		if sb := u.buildSignExportBannerLocked(); sb != nil {
			sections = append(sections, *sb)
		}
		sections = append(sections, u.buildSignInspectorSectionsLocked()...)
	} else {
		sections = append(sections, u.buildModeControlsLocked()...)
	}

	if len(u.previewPages) > 1 {
		sections = append(sections, dividerNode("pdf.div.jump"))
		sections = append(sections, u.buildPageJumpLocked())
	}

	return liveNode("pdf.right_panel", pluginapi.UINodeColumn, pluginapi.UIContainerProps{
		FillHeight:  true,
		Gap:         0,
		Surface:     "paper",
		BorderSides: [4]int{0, 0, 0, 2},
	},
		liveNode("pdf.rail.scroll", pluginapi.UINodeScroll, pluginapi.UIContainerProps{
			Surface: "paper",
			Padding: 14,
			Gap:     12,
			Grow:    true,
		}, sections...),
		u.buildRailFooterLocked(),
	)
}

func (u *LiveUI) buildRailFooterLocked() pluginapi.UINode {
	if u.activeTab == "sign" {
		return u.buildSignFooterLocked()
	}

	var children []pluginapi.UINode
	switch u.activeTab {
	case "merge":
		children = append(children,
			liveNode("pdf.merge.outlbl", pluginapi.UINodeText, pluginapi.UITextProps{
				Text:       u.t("pdf.output_name", "Output Filename"),
				FontSize:   12,
				FontWeight: 700,
			}),
			liveNode("pdf.merge.outname", pluginapi.UINodeTextInput, pluginapi.UITextInputProps{
				Value:       u.mergeOutputName,
				Placeholder: "merged.pdf",
				Disabled:    u.running,
			}),
		)
	case "split":
		if u.splitMode == "range" {
			children = append(children,
				liveNode("pdf.split.outlbl", pluginapi.UINodeText, pluginapi.UITextProps{
					Text:       u.t("pdf.output_name", "Output Filename"),
					FontSize:   12,
					FontWeight: 700,
				}),
				liveNode("pdf.split.outname", pluginapi.UINodeTextInput, pluginapi.UITextInputProps{
					Value:       u.splitOutputName,
					Placeholder: "extracted.pdf",
					Disabled:    u.running,
				}),
			)
		}
	case "images":
		children = append(children,
			liveNode("pdf.images.outlbl", pluginapi.UINodeText, pluginapi.UITextProps{
				Text:       u.t("pdf.output_name", "Output Filename"),
				FontSize:   12,
				FontWeight: 700,
			}),
			liveNode("pdf.images.outname", pluginapi.UINodeTextInput, pluginapi.UITextInputProps{
				Value:       u.imageOutputName,
				Placeholder: "images.pdf",
				Disabled:    u.running,
			}),
		)
	}

	children = append(children,
		liveNode("pdf.outdir.lbl", pluginapi.UINodeText, pluginapi.UITextProps{
			Text:       u.t("pdf.save_dest", "Save Destination"),
			FontSize:   12,
			FontWeight: 700,
		}),
		liveNode("pdf.outdir", pluginapi.UINodeDirPicker, pluginapi.UIDirPickerProps{
			Label:    u.t("pdf.save_dest", "Save Destination"),
			Value:    safeUIText(u.outputDir, 1024),
			Disabled: u.running,
		}),
	)

	var actions []pluginapi.UINode
	if u.running {
		actions = append(actions, liveNode("pdf.cancel", pluginapi.UINodeButton, pluginapi.UIButtonProps{
			Label:   u.t("pdf.btn_cancel", "Cancel"),
			Variant: "danger",
			Icon:    "close",
			Height:  44,
			Grow:    true,
		}))
	} else {
		actions = append(actions, u.buildPrimaryRunButtonLocked())
	}
	children = append(children, liveNode("pdf.rail.footer_actions", pluginapi.UINodeRow, pluginapi.UIContainerProps{
		Gap:   8,
		Align: "center",
		Wrap:  true,
	}, actions...))

	return liveNode("pdf.rail.footer", pluginapi.UINodeColumn, pluginapi.UIContainerProps{
		Surface:     "ground",
		Padding:     12,
		Gap:         8,
		BorderSides: [4]int{2, 0, 0, 0},
		BorderToken: "ink",
	}, children...)
}

func (u *LiveUI) buildStatusBannerLocked() *pluginapi.UINode {
	if u.running {
		n := liveNode("pdf.banner.running", pluginapi.UINodeColumn, pluginapi.UIContainerProps{
			Padding:     10,
			Gap:         8,
			Surface:     "paper",
			BorderSides: [4]int{0, 0, 2, 4},
			BorderToken: "accent",
		},
			liveNode("pdf.progress", pluginapi.UINodeProgress, pluginapi.UIProgressProps{
				Done:  min(max(u.progress, 0), 100),
				Total: 100,
				Label: safeUIText(u.progressMsg, 256),
			}),
		)
		return &n
	}
	if u.inlineError != "" && u.activeTab != "sign" {
		dismiss := liveNode("pdf.dismiss_banner", pluginapi.UINodeButton, pluginapi.UIButtonProps{
			Label:   u.t("pdf.btn_dismiss", "Dismiss"),
			Variant: "secondary",
			Height:  36,
		})
		n := statusBox("pdf.err", "danger", u.t("pdf.status_error", "ERROR"), safeUIText(u.inlineError, 4096), dismiss)
		return &n
	}
	if u.resultMsg != "" && u.activeTab != "sign" {
		var actButtons []pluginapi.UINode
		if len(u.resultOutputs) > 0 && (u.resultAuthorized || u.outputDir != "") {
			if outPath, ok := pluginapi.SafeShellPath(u.resultOutputs[0]); ok {
				actButtons = append(actButtons, liveNode("pdf.reveal_btn", pluginapi.UINodeButton, pluginapi.UIButtonProps{
					Label:       u.t("pdf.btn_reveal", "Reveal in Folder"),
					Variant:     "secondary",
					ShellAction: pluginapi.ShellActionReveal,
					ShellPath:   outPath,
					Height:      36,
				}))
				if len(u.resultOutputs) > 1 {
					if safeDir, ok := pluginapi.SafeShellPath(filepath.Dir(outPath)); ok {
						actButtons = append(actButtons, liveNode("pdf.open_folder_btn", pluginapi.UINodeButton, pluginapi.UIButtonProps{
							Label:       u.t("pdf.btn_open_folder", "Open Folder"),
							Variant:     "secondary",
							ShellAction: pluginapi.ShellActionOpenFolder,
							ShellPath:   safeDir,
							Height:      36,
						}))
					}
				} else if len(u.resultOutputs) == 1 {
					actButtons = append(actButtons, liveNode("pdf.open_btn", pluginapi.UINodeButton, pluginapi.UIButtonProps{
						Label:       u.t("pdf.btn_open", "Open PDF"),
						Variant:     "primary",
						ShellAction: pluginapi.ShellActionOpen,
						ShellPath:   outPath,
						Height:      36,
					}))
					if strings.EqualFold(filepath.Ext(outPath), ".pdf") {
						actButtons = append(actButtons, liveNode("pdf.handoff_sign", pluginapi.UINodeButton, pluginapi.UIButtonProps{
							Label:   u.t("pdf.btn_sign_handoff", "Sign PDF"),
							Variant: "secondary",
							Icon:    "signature",
							Height:  36,
						}))
					}
				}
			}
		}
		actButtons = append(actButtons, liveNode("pdf.dismiss_banner", pluginapi.UINodeButton, pluginapi.UIButtonProps{
			Label:   u.t("pdf.btn_dismiss", "Dismiss"),
			Variant: "ghost",
			Height:  36,
		}))
		n := statusBox("pdf.result", "success", u.t("pdf.status_done", "DONE"), safeUIText(u.resultMsg, 4096), actButtons...)
		return &n
	}
	return nil
}

func (u *LiveUI) buildHistoryPanelLocked() pluginapi.UINode {
	items := make([]pluginapi.UIHistoryItem, 0, len(u.historyItems))
	for _, e := range u.historyItems {
		revealPath := e.OutputFile
		if revealPath == "" && len(e.Outputs) > 0 {
			revealPath = e.Outputs[0]
		}
		if revealPath == "" {
			revealPath = e.OutputDir
		}
		title := e.Title
		if title == "" {
			title = filepath.Base(revealPath)
		}
		if title == "" || title == "." {
			title = e.Operation
		}
		items = append(items, pluginapi.UIHistoryItem{
			ID:         e.ID,
			Title:      title,
			Subtitle:   e.Summary,
			Timestamp:  e.CompletedAt.Local().Format("2006-01-02 15:04"),
			RevealPath: revealPath,
			CanDelete:  true,
		})
	}
	return pluginapi.BuildHistorySection(pluginapi.UIHistorySectionProps{
		IDPrefix:    "pdf.hist",
		Title:       u.t("pdf.history_title", "Job History"),
		EmptyTitle:  u.t("pdf.history_empty_title", "No history yet"),
		EmptyBody:   u.t("pdf.history_empty_body", "Completed PDF jobs and signatures will appear here."),
		ShowLabel:   u.t("pdf.history_show", "Show"),
		ClearLabel:  u.t("pdf.history_clear", "Clear All"),
		DeleteLabel: "×",
		Items:       items,
	})
}

func (u *LiveUI) buildDetectBinaryDialogLocked() pluginapi.UINode {
	opts := make([]pluginapi.BinaryPickerOption, 0, len(u.detectCandidates))
	for _, c := range u.detectCandidates {
		src := c.Source.Label()
		lbl := "LibreOffice — " + src
		if c.Version != "" {
			lbl = fmt.Sprintf("LibreOffice %s — %s", c.Version, src)
		}
		opts = append(opts, pluginapi.BinaryPickerOption{
			Label:   lbl,
			Path:    c.Path,
			Source:  src,
			Version: c.Version,
		})
	}
	return pluginapi.BuildBinaryPickerDialog(pluginapi.BinaryPickerDialogProps{
		DialogID:    "pdf.detect_dialog",
		SelectID:    "pdf.detect_select",
		CancelID:    "pdf.detect_cancel",
		ApplyID:     "pdf.detect_apply",
		Title:       u.t("pdf.detect_modal_title", "Select LibreOffice Binary"),
		Subtitle:    u.t("pdf.detect_modal_subtitle", "Found multiple installations. Choose which binary to use."),
		SelectLabel: u.t("pdf.detect_select_label", "Detected Installations"),
		PathLabel:   u.t("pdf.detect_path_label", "Full Path"),
		CancelLabel: u.t("pdf.detect_cancel", "Cancel"),
		ApplyLabel:  u.t("pdf.detect_apply", "Use Selected"),
		Open:        u.detectModalOpen,
		SelectedIdx: u.detectSelectedIdx,
		Options:     opts,
	})
}

// statusBox builds a WCAG-safe Sage Garden status banner (Paper surface, default Ink text,
// semantic left+bottom accent rule, and explicit uppercase prefix).
func statusBox(id, tone, prefix, msg string, actions ...pluginapi.UINode) pluginapi.UINode {
	children := []pluginapi.UINode{
		liveNode(id+".hdr", pluginapi.UINodeRow, pluginapi.UIContainerProps{
			Gap:   8,
			Align: "center",
		},
			liveNode(id+".prefix", pluginapi.UINodeText, pluginapi.UITextProps{
				Text:       prefix,
				FontSize:   11,
				FontWeight: 700,
				SingleLine: true,
			}),
		),
		liveNode(id+".txt", pluginapi.UINodeText, pluginapi.UITextProps{
			Text: msg,
		}),
	}
	if len(actions) > 0 {
		children = append(children, liveNode(id+".actions", pluginapi.UINodeRow, pluginapi.UIContainerProps{
			Gap:  6,
			Wrap: true,
		}, actions...))
	}
	return liveNode(id, pluginapi.UINodeColumn, pluginapi.UIContainerProps{
		Surface:     "paper",
		Padding:     10,
		Gap:         6,
		BorderSides: [4]int{0, 0, 2, 4},
		BorderToken: tone,
	}, children...)
}

func dividerNode(id string) pluginapi.UINode {
	return liveNode(id, pluginapi.UINodeRow, pluginapi.UIContainerProps{
		Height:  2,
		Surface: "ground",
	})
}

func (u *LiveUI) mapPDFErrorLocked(err error) string {
	if err == nil {
		return ""
	}
	switch {
	case errors.Is(err, context.Canceled), errors.Is(err, job.ErrCanceled):
		return u.t("pdf.canceled", "Operation canceled.")
	case errors.Is(err, pdfeng.ErrPasswordRequired):
		return u.t("pdf.err_password", "This PDF is password-protected and cannot be opened.")
	case errors.Is(err, os.ErrPermission):
		return u.t("pdf.err_permission", "Permission denied accessing the file or output folder. Check folder permissions and try again.")
	case errors.Is(err, pdfeng.ErrMissingOfficeEngine), errors.Is(err, pdfeng.ErrMissingSoffice):
		return u.t("pdf.office_engine_missing", "No Office conversion engine found. Install LibreOffice, Microsoft Office (Windows), or Apple Pages/Numbers/Keynote (macOS).")
	case errors.Is(err, pdfeng.ErrAutomationDenied):
		return u.t("pdf.err_automation_denied", "macOS Automation permission denied. Allow mtools in System Settings -> Privacy & Security -> Automation.")
	case errors.Is(err, pdfeng.ErrUnsupportedFormat):
		return u.t("pdf.err_unsupported_format", "This document format is not supported by the selected conversion engine.")
	case errors.Is(err, pdfeng.ErrEmptyInput):
		return u.t("pdf.err_empty_input", "Select at least one valid input file.")
	case errors.Is(err, pdfeng.ErrMissingOutput):
		return u.t("pdf.err_output_dir", "Choose a valid output folder first.")
	case errors.Is(err, pdfeng.ErrNoBookmarks):
		return u.t("pdf.err_no_bookmarks", "This PDF has no top-level bookmarks to split on.")
	case errors.Is(err, pdfeng.ErrMissingTesseract):
		return u.t("pdf.err_missing_tesseract", "Tesseract OCR not found. Install tesseract or set its path in Tool Settings.")
	case errors.Is(err, pdfeng.ErrInvalidPassword):
		return u.t("pdf.err_invalid_password", "Enter a non-empty password.")
	case errors.Is(err, pdfeng.ErrNoFormFields):
		return u.t("pdf.err_no_form_fields", "This PDF has no interactive form fields.")
	default:
		return safeUIText(pluginapi.RedactString(err.Error()), 512)
	}
}

func (u *LiveUI) buildShortcutsDialogLocked() pluginapi.UINode {
	shortcutRow := func(id, keys, desc string) pluginapi.UINode {
		return liveNode(id, pluginapi.UINodeRow, pluginapi.UIContainerProps{
			Gap:     10,
			Align:   "center",
			Padding: 4,
		},
			liveNode(id+".keycap", pluginapi.UINodeRow, pluginapi.UIContainerProps{
				Surface:     "ground",
				Padding:     4,
				BorderSides: [4]int{1, 1, 1, 1},
				BorderToken: "quiet",
			},
				liveNode(id+".key", pluginapi.UINodeText, pluginapi.UITextProps{
					Text:        keys,
					FontSize:    12,
					FontWeight:  700,
					TabularNums: true,
				}),
			),
			liveNode(id+".desc", pluginapi.UINodeText, pluginapi.UITextProps{
				Text:     desc,
				FontSize: 13,
				Grow:     true,
			}),
		)
	}

	leftCol := liveNode("pdf.shortcuts_col_left", pluginapi.UINodeColumn, pluginapi.UIContainerProps{
		Gap:  6,
		Grow: true,
	},
		liveNode("pdf.shortcuts_nav_hdr", pluginapi.UINodeText, pluginapi.UITextProps{
			Text:       u.t("pdf.shortcuts_nav_hdr", "Navigation & Tabs"),
			FontSize:   13,
			FontWeight: 700,
		}),
		shortcutRow("pdf.sc_tabs", "1 - 7", "Switch between Merge, Split, Organize, Convert, Protect, Compare, Sign"),
		shortcutRow("pdf.sc_open", "Mod+O", "Add files or open PDF"),
		shortcutRow("pdf.sc_run", "Mod+Enter", "Run active action"),
		shortcutRow("pdf.sc_pages", "Home / End / PgUp / PgDn", "Jump to first, last, previous, or next page"),
		shortcutRow("pdf.sc_hist", "H", "Toggle History / Queue rail"),
		shortcutRow("pdf.sc_help", "?", "Show or hide this shortcuts dialog"),
	)

	rightCol := liveNode("pdf.shortcuts_col_right", pluginapi.UINodeColumn, pluginapi.UIContainerProps{
		Gap:  6,
		Grow: true,
	},
		liveNode("pdf.shortcuts_edit_hdr", pluginapi.UINodeText, pluginapi.UITextProps{
			Text:       u.t("pdf.shortcuts_edit_hdr", "Editing & Preview"),
			FontSize:   13,
			FontWeight: 700,
		}),
		shortcutRow("pdf.sc_undo", "Mod+Z / Mod+Shift+Z", "Undo or redo last change"),
		shortcutRow("pdf.sc_zoom", "Mod+= / Mod+- / Mod+0", "Zoom in, zoom out, or Fit to width"),
		shortcutRow("pdf.sc_space", "Space", "Add current page range in Split mode"),
		liveNode("pdf.shortcuts_sign_hdr", pluginapi.UINodeText, pluginapi.UITextProps{
			Text:       u.t("pdf.shortcuts_sign_hdr", "Signature Canvas"),
			FontSize:   13,
			FontWeight: 700,
		}),
		shortcutRow("pdf.sc_nudge", "Arrows / Shift+Arrows", "Nudge signature 1pt or 10pt"),
		shortcutRow("pdf.sc_rot", "[ / ]", "Rotate selected signature -15 / +15 deg"),
		shortcutRow("pdf.sc_lock", "L", "Toggle aspect ratio lock"),
		shortcutRow("pdf.sc_dup", "Mod+D / Del", "Duplicate or delete selected signature"),
		shortcutRow("pdf.sc_save", "Mod+S", "Sign and save PDF"),
	)

	body := liveNode("pdf.shortcuts_body", pluginapi.UINodeColumn, pluginapi.UIContainerProps{
		Gap: 14,
	},
		liveNode("pdf.shortcuts_desc", pluginapi.UINodeText, pluginapi.UITextProps{
			Text:     u.t("pdf.shortcuts_desc", "Quick keys for navigation, queue editing, preview zoom, and signature placement."),
			Variant:  "muted",
			FontSize: 13,
		}),
		liveNode("pdf.shortcuts_cols", pluginapi.UINodeRow, pluginapi.UIContainerProps{
			Gap:   16,
			Align: "start",
			Wrap:  true,
		}, leftCol, rightCol),
		liveNode("pdf.shortcuts_footer", pluginapi.UINodeRow, pluginapi.UIContainerProps{
			Justify: "end",
		},
			liveNode("pdf.shortcuts_close", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:   u.t("pdf.shortcuts_close", "Close"),
				Variant: "primary",
				Height:  38,
			}),
		),
	)

	return liveNode("pdf.shortcuts_dlg", pluginapi.UINodeDialog, pluginapi.UIDialogProps{
		Title:         u.t("pdf.shortcuts_title", "Keyboard Shortcuts"),
		Open:          true,
		Blocking:      true,
		CloseOnEscape: true,
		Width:         640,
		MaxWidth:      700,
		BorderWidth:   4,
		Shadow:        [2]int{8, 8},
		Padding:       20,
		Shortcuts:     []string{"Escape"},
	}, body)
}

func (u *LiveUI) buildVaultDeleteDialogLocked() pluginapi.UINode {
	body := liveNode("pdf.sign.vault_del_body", pluginapi.UINodeColumn, pluginapi.UIContainerProps{
		Gap: 14,
	},
		liveNode("pdf.sign.vault_del_desc", pluginapi.UINodeText, pluginapi.UITextProps{
			Text:     u.t("pdf.vault_del_desc", "This removes the signature from your local vault. Placed signatures on the current PDF are kept."),
			FontSize: 13,
		}),
		liveNode("pdf.sign.vault_del_actions", pluginapi.UINodeRow, pluginapi.UIContainerProps{
			Gap:     8,
			Justify: "end",
		},
			liveNode("pdf.sign.vault_del_cancel", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:   u.t("pdf.vault_del_cancel", "Cancel"),
				Variant: "secondary",
				Height:  38,
			}),
			liveNode("pdf.sign.vault_del_confirm", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:   u.t("pdf.vault_del_confirm", "Delete Signature"),
				Variant: "danger",
				Height:  38,
			}),
		),
	)
	return liveNode("pdf.sign.vault_del_dlg", pluginapi.UINodeDialog, pluginapi.UIDialogProps{
		Title:         u.t("pdf.vault_del_title", "Delete Saved Signature?"),
		Open:          true,
		Blocking:      true,
		CloseOnEscape: true,
		Width:         420,
		MaxWidth:      480,
		BorderWidth:   4,
		Shadow:        [2]int{8, 8},
		Padding:       20,
		Shortcuts:     []string{"Escape"},
	}, body)
}
