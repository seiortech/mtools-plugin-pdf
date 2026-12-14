package pdf

import (
	pdfeng "github.com/seiortech/mtools-plugin-pdf/internal/pdf"
	"github.com/seiortech/mtools-sdk/pluginapi"
)

func studioBrushHex(inkIdx int) string {
	switch inkIdx {
	case 1:
		return "#1432B4"
	case 2:
		return "#B91C1C"
	default:
		return "#141414"
	}
}

func (u *LiveUI) studioDialogWidthLocked() int {
	w := 560
	if u.viewportW > 0 {
		avail := int(u.viewportW) - 48
		if avail < w {
			w = max(avail, 280)
		}
	}
	return w
}

func (u *LiveUI) buildStudioDialogLocked() pluginapi.UINode {
	activeTab := "draw"
	if u.studio.mode == studioModePhoto {
		activeTab = "photo"
	}
	hasResult := u.studioHasResultLocked()
	vaultFull := u.vault != nil && u.vault.Count() >= pdfeng.MaxSavedSignatures
	dlgW := u.studioDialogWidthLocked()
	canvasW := min(studioCanvasW, max(dlgW-48, 220))

	var modeBody pluginapi.UINode
	if u.studio.mode == studioModePhoto {
		modeBody = u.buildStudioPhotoBodyLocked(canvasW)
	} else {
		modeBody = u.buildStudioDrawBodyLocked(canvasW)
	}

	saveVariant := "secondary"
	placeVariant := "primary"
	if u.signFile == nil {
		saveVariant = "primary"
		placeVariant = "secondary"
	}

	children := []pluginapi.UINode{
		liveNode("pdf.studio.tabs", pluginapi.UINodeTabs, pluginapi.UITabsProps{
			Active:  activeTab,
			Compact: true,
			Tabs: []pluginapi.SurfaceOption{
				{Value: "draw", Label: u.t("pdfsign.tab_draw", "Draw Signature")},
				{Value: "photo", Label: u.t("pdfsign.tab_photo", "Photo Signature")},
			},
		}),
	}
	if u.signErrMsg != "" {
		children = append(children, statusBox("pdf.studio.err", "danger", u.t("pdf.status_error", "ERROR"), safeUIText(u.signErrMsg, 1024)))
	}
	children = append(children,
		modeBody,
		liveNode("pdf.studio.name_row", pluginapi.UINodeRow, pluginapi.UIContainerProps{
			Gap:   8,
			Align: "center",
		},
			liveNode("pdf.studio.sig_name_lbl", pluginapi.UINodeText, pluginapi.UITextProps{
				Text:       u.t("pdfsign.sig_name_label", "Signature Name (optional)"),
				FontSize:   12,
				FontWeight: 600,
			}),
			liveNode("pdf.studio.sig_name", pluginapi.UINodeTextInput, pluginapi.UITextInputProps{
				Placeholder: u.t("pdfsign.sig_name_ph", "e.g., Full Name, Initials"),
				Value:       u.studio.sigName,
				Grow:        true,
			}),
		),
		liveNode("pdf.studio.footer", pluginapi.UINodeRow, pluginapi.UIContainerProps{
			Justify: "between",
			Align:   "center",
			Wrap:    true,
			Gap:     8,
		},
			liveNode("pdf.studio.cancel", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:   u.t("pdf.btn_cancel", "Cancel"),
				Variant: "secondary",
				Height:  44,
			}),
			liveNode("pdf.studio.footer_right", pluginapi.UINodeRow, pluginapi.UIContainerProps{
				Gap:         8,
				Align:       "center",
				Wrap:        true,
				NoFillWidth: true,
			},
				liveNode("pdf.studio.save_vault", pluginapi.UINodeButton, pluginapi.UIButtonProps{
					Label:    u.t("pdfsign.btn_save_vault", "Save to Vault"),
					Variant:  saveVariant,
					Disabled: !hasResult || vaultFull,
					Height:   44,
				}),
				liveNode("pdf.studio.place_sig", pluginapi.UINodeButton, pluginapi.UIButtonProps{
					Label:    u.t("pdfsign.btn_place", "Place Signature"),
					Variant:  placeVariant,
					Disabled: !hasResult || u.signFile == nil,
					Height:   44,
				}),
				liveNode("pdf.studio.save_and_place", pluginapi.UINodeButton, pluginapi.UIButtonProps{
					Label:    u.t("pdfsign.btn_save_and_place", "Save & Place"),
					Variant:  "primary",
					Disabled: !hasResult || vaultFull || u.signFile == nil,
					Height:   44,
				}),
			),
		),
	)

	studioContent := liveNode("pdf.studio.content", pluginapi.UINodeColumn, pluginapi.UIContainerProps{
		Gap:       12,
		Shortcuts: []string{"Escape", "Mod+Z", "Mod+Shift+Z", "Ctrl+Y"},
	}, children...)

	return liveNode("pdf.studio.dlg", pluginapi.UINodeDialog, pluginapi.UIDialogProps{
		Title:         u.t("pdfsign.studio_title", "Signature Studio"),
		Open:          true,
		Blocking:      true,
		CloseOnEscape: true,
		Width:         dlgW,
		MaxWidth:    560,
		BorderWidth: 4,
		Shadow:      [2]int{8, 8},
		Padding:     20,
	}, studioContent)
}

func (u *LiveUI) buildStudioDrawBodyLocked(canvasW int) pluginapi.UINode {
	hasStrokes := len(u.studio.strokes) > 0
	canvasH := max((canvasW*studioCanvasH+studioCanvasW/2)/studioCanvasW, 100)
	u.studio.canvasW = canvasW
	u.studio.canvasH = canvasH

	brushColor := studioBrushHex(u.studio.inkIdx)
	brushWidth := u.studio.penWidth
	if u.studio.eraser {
		brushColor = ""
		brushWidth = 14.0
	}
	guideY := float64(canvasH) * (185.0 / float64(studioCanvasH))
	ops := []pluginapi.UICanvasOp{
		{
			Kind:  "rect",
			Color: "#F7F9F3",
			X:     0,
			Y:     0,
			W:     float64(canvasW),
			H:     float64(canvasH),
		},
		{
			Kind:  "line",
			Color: "#B5C7AE",
			X:     28,
			Y:     guideY,
			W:     float64(max(canvasW-56, 60)),
			Width: 1,
		},
	}
	if u.studio.drawPreviewRef != "" {
		ops = append(ops, pluginapi.UICanvasOp{
			Kind: "image",
			Src:  u.studio.drawPreviewRef,
			X:    0,
			Y:    0,
			W:    float64(canvasW),
			H:    float64(canvasH),
			Fit:  "contain",
		})
	}
	return liveNode("pdf.studio.draw_body", pluginapi.UINodeColumn, pluginapi.UIContainerProps{
		Gap: 10,
	},
		liveNode("pdf.studio.draw_tools", pluginapi.UINodeRow, pluginapi.UIContainerProps{
			Justify: "between",
			Align:   "center",
			Wrap:    true,
			Gap:     8,
		},
			liveNode("pdf.studio.draw_swatches", pluginapi.UINodeRow, pluginapi.UIContainerProps{
				Gap:         8,
				Align:       "center",
				NoFillWidth: true,
			},
				liveNode("pdf.studio.swatch_black", pluginapi.UINodeButton, pluginapi.UIButtonProps{
					Label:       u.t("pdfsign.ink_black", "Black Ink"),
					Variant:     "swatch",
					SwatchToken: "ink",
					Width:       36,
					Height:      36,
					Selected:    !u.studio.eraser && u.studio.inkIdx == 0,
					BorderSize:  2,
					Tooltip:     u.t("pdfsign.ink_black", "Black Ink"),
				}),
				liveNode("pdf.studio.swatch_blue", pluginapi.UINodeButton, pluginapi.UIButtonProps{
					Label:       u.t("pdfsign.ink_blue", "Blue Pen"),
					Variant:     "swatch",
					SwatchToken: "blue_ink",
					Width:       36,
					Height:      36,
					Selected:    !u.studio.eraser && u.studio.inkIdx == 1,
					BorderSize:  2,
					Tooltip:     u.t("pdfsign.ink_blue", "Blue Pen"),
				}),
				liveNode("pdf.studio.swatch_red", pluginapi.UINodeButton, pluginapi.UIButtonProps{
					Label:       u.t("pdfsign.ink_red", "Red Pen"),
					Variant:     "swatch",
					SwatchToken: "danger",
					Width:       36,
					Height:      36,
					Selected:    !u.studio.eraser && u.studio.inkIdx == 2,
					BorderSize:  2,
					Tooltip:     u.t("pdfsign.ink_red", "Red Pen"),
				}),
				liveNode("pdf.studio.eraser", pluginapi.UINodeButton, pluginapi.UIButtonProps{
					Label:    u.t("pdfsign.tool_eraser", "Eraser"),
					Icon:     "eraser",
					Variant:  "secondary",
					Selected: u.studio.eraser,
					Height:   36,
				}),
			),
			liveNode("pdf.studio.draw_acts", pluginapi.UINodeRow, pluginapi.UIContainerProps{
				Gap:         6,
				Align:       "center",
				NoFillWidth: true,
			},
				liveNode("pdf.studio.undo", pluginapi.UINodeButton, pluginapi.UIButtonProps{
					Label:    u.t("pdfsign.tool_undo", "Undo"),
					Icon:     "undo",
					Variant:  "secondary",
					Disabled: !hasStrokes,
					Height:   36,
					Tooltip:  u.t("pdfsign.tool_undo", "Undo") + " (Mod+Z)",
				}),
				liveNode("pdf.studio.redo", pluginapi.UINodeButton, pluginapi.UIButtonProps{
					Label:    u.t("pdfsign.tool_redo", "Redo"),
					Icon:     "redo",
					Variant:  "secondary",
					Disabled: len(u.studio.redoStrokes) == 0,
					Height:   36,
					Tooltip:  u.t("pdfsign.tool_redo", "Redo") + " (Mod+Shift+Z)",
				}),
				liveNode("pdf.studio.clear", pluginapi.UINodeButton, pluginapi.UIButtonProps{
					Label:    u.t("pdfsign.tool_clear", "Clear"),
					Variant:  "secondary",
					Disabled: !hasStrokes,
					Height:   36,
				}),
				liveNode("pdf.studio.pen_width", pluginapi.UINodeSlider, pluginapi.UISliderProps{
					Label:       u.t("pdfsign.pen_width", "Stroke"),
					Min:         1.0,
					Max:         10.0,
					Step:        0.5,
					Value:       u.studio.penWidth,
					Width:       120,
					ValueSuffix: "px",
				}),
			),
		),
		liveNode("pdf.studio.draw_canvas", pluginapi.UINodeCanvas, pluginapi.UICanvasProps{
			Width:       canvasW,
			Height:      canvasH,
			Surface:     "paper",
			BorderWidth: 2,
			Interactive: true,
			BrushColor:  brushColor,
			BrushWidth:  brushWidth,
			Eraser:      u.studio.eraser,
			Ops:         ops,
		}),
	)
}

func (u *LiveUI) buildStudioPhotoBodyLocked(canvasW int) pluginapi.UINode {
	sliderW := min(260, max(canvasW-160, 160))
	var previewNode pluginapi.UINode
	if u.studio.photoPreviewRef != "" {
		previewNode = liveNode("pdf.studio.photo_canvas", pluginapi.UINodeCanvas, pluginapi.UICanvasProps{
			Width:       canvasW,
			Height:      studioCanvasH,
			Surface:     "paper",
			BorderWidth: 2,
			Ops: []pluginapi.UICanvasOp{
				{
					Kind:  "rect",
					Color: "#F7F9F3",
					X:     0,
					Y:     0,
					W:     float64(canvasW),
					H:     float64(studioCanvasH),
				},
				{
					Kind: "image",
					Src:  u.studio.photoPreviewRef,
					X:    12,
					Y:    12,
					W:    float64(max(canvasW-24, 40)),
					H:    float64(studioCanvasH - 24),
					Fit:  "contain",
				},
			},
		})
	} else if u.studio.photoLoading {
		previewNode = liveNode("pdf.studio.photo_preview_box", pluginapi.UINodeColumn, pluginapi.UIContainerProps{
			Width:      canvasW,
			Height:     studioCanvasH,
			Surface:    "ground",
			BorderSize: 2,
			Justify:    "center",
			Align:      "center",
			Padding:    20,
		},
			liveNode("pdf.studio.photo_loading", pluginapi.UINodeProgress, pluginapi.UIProgressProps{
				Done:  0,
				Total: 0,
				Label: u.t("pdfsign.loading_photo", "Processing signature photo..."),
			}),
		)
	} else {
		previewNode = liveNode("pdf.studio.photo_preview_box", pluginapi.UINodeColumn, pluginapi.UIContainerProps{
			Width:      canvasW,
			Height:     studioCanvasH,
			Surface:    "ground",
			BorderSize: 2,
			Justify:    "center",
			Align:      "center",
		},
			liveNode("pdf.studio.photo_empty", pluginapi.UINodeText, pluginapi.UITextProps{
				Text:    u.t("pdfsign.no_photo_loaded", "No photo loaded yet"),
				Variant: "muted",
				Align:   "center",
			}),
		)
	}

	return liveNode("pdf.studio.photo_body", pluginapi.UINodeColumn, pluginapi.UIContainerProps{
		Gap: 10,
		FileDrop: &pluginapi.UIFileDropProps{
			Extensions: []string{"png", "jpg", "jpeg", "webp"},
		},
	},
		liveNode("pdf.studio.photo_controls_1", pluginapi.UINodeRow, pluginapi.UIContainerProps{
			Justify: "between",
			Align:   "center",
			Wrap:    true,
			Gap:     12,
		},
			liveNode("pdf.studio.choose_photo", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:   u.t("pdfsign.btn_choose_image", "Choose Image..."),
				Variant: "secondary",
				Icon:    "image",
				Height:  36,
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
				Width:       sliderW,
				ValueScale:  100,
				ValueSuffix: "%",
				Disabled:    u.studio.rawPhoto == nil,
			}),
			liveNode("pdf.studio.contrast", pluginapi.UINodeSlider, pluginapi.UISliderProps{
				Label:    u.t("pdfsign.contrast", "Contrast"),
				Min:      1.0,
				Max:      4.0,
				Step:     0.1,
				Value:    u.studio.contrast,
				Width:    sliderW,
				Disabled: u.studio.rawPhoto == nil,
			}),
		),
		liveNode("pdf.studio.photo_controls_2", pluginapi.UINodeRow, pluginapi.UIContainerProps{
			Gap:   8,
			Align: "center",
			Wrap:  true,
		},
			liveNode("pdf.studio.ink_lbl", pluginapi.UINodeText, pluginapi.UITextProps{
				Text:       u.t("pdfsign.ink_mode", "Ink Recolor"),
				FontSize:   12,
				FontWeight: 600,
			}),
			liveNode("pdf.studio.photo_ink_orig", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:    u.t("pdfsign.ink_orig", "Original"),
				Variant:  "secondary",
				Selected: u.studio.photoInk == pdfeng.InkOriginal,
				Disabled: u.studio.rawPhoto == nil,
				Height:   36,
			}),
			liveNode("pdf.studio.photo_ink_black", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:    u.t("pdfsign.ink_black", "Black Ink"),
				Variant:  "secondary",
				Selected: u.studio.photoInk == pdfeng.InkBlack,
				Disabled: u.studio.rawPhoto == nil,
				Height:   36,
			}),
			liveNode("pdf.studio.photo_ink_blue", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:    u.t("pdfsign.ink_blue", "Blue Pen"),
				Variant:  "secondary",
				Selected: u.studio.photoInk == pdfeng.InkBlue,
				Disabled: u.studio.rawPhoto == nil,
				Height:   36,
			}),
			liveNode("pdf.studio.photo_ink_red", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:    u.t("pdfsign.ink_red", "Red Pen"),
				Variant:  "secondary",
				Selected: u.studio.photoInk == pdfeng.InkRed,
				Disabled: u.studio.rawPhoto == nil,
				Height:   36,
			}),
			liveNode("pdf.studio.photo_crisp", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:    u.t("pdfsign.crisp_ink", "Crisp Ink"),
				Variant:  "secondary",
				Selected: u.studio.photoCrisp,
				Disabled: u.studio.rawPhoto == nil,
				Height:   36,
			}),
		),
		previewNode,
	)
}
