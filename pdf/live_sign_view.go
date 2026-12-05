package pdf

import (
	"fmt"
	"math"
	"os"
	"path/filepath"

	pdfeng "github.com/seiortech/mtools-plugin-pdf/internal/pdf"
	"github.com/seiortech/mtools-sdk/pluginapi"
)

func (u *LiveUI) buildSignTopBarActionsLocked() []pluginapi.UINode {
	addVariant := "secondary"
	if u.vault != nil && u.vault.Count() == 0 {
		addVariant = "primary"
	}
	out := []pluginapi.UINode{
		liveNode("pdf.sign.add_sig_top", pluginapi.UINodeButton, pluginapi.UIButtonProps{
			Label:    u.t("pdfsign.btn_add_signature", "+ Signature"),
			Variant:  addVariant,
			Icon:     "signature",
			Disabled: u.signExporting,
		}),
	}
	if u.signExporting {
		out = append(out, liveNode("pdf.sign.cancel_export", pluginapi.UINodeButton, pluginapi.UIButtonProps{
			Label:   u.t("pdf.btn_cancel", "Cancel"),
			Variant: "danger",
			Icon:    "close",
		}))
	} else {
		defaultOut := u.defaultSignedOutputPathLocked()
		out = append(out, liveNode("pdf.sign.finish_sign", pluginapi.UINodeButton, pluginapi.UIButtonProps{
			Label:    u.t("pdfsign.btn_finish_export", "Finish & Sign"),
			Variant:  "primary",
			Disabled: u.signFile == nil || len(u.placements) == 0,
			PickFile: &pluginapi.UIFilePickerProps{
				Label:      u.t("pdfsign.btn_finish_export", "Finish & Sign"),
				Mode:       "save",
				Value:      defaultOut,
				Extensions: []string{"pdf"},
			},
		}))
	}
	return out
}

func (u *LiveUI) buildSignEmptyLocked() pluginapi.UINode {
	children := []pluginapi.UINode{
		liveNode("pdf.sign.empty_open_pdf", pluginapi.UINodeEmpty, pluginapi.UIEmptyProps{
			Title:       u.t("pdfsign.empty_title", "No PDF Document Loaded"),
			Subtitle:    u.t("pdfsign.empty_desc", "Select a PDF document to preview pages and place your handwritten or photo signature."),
			ActionLabel: u.t("pdfsign.btn_select_file", "Choose PDF Document..."),
			Icon:        "file-text",
			IconSize:    36,
			Width:       440,
			BorderWidth: 3,
			Shadow:      [2]int{5, 5},
			PickFile: &pluginapi.UIFilePickerProps{
				Label:      u.t("pdfsign.btn_select_file", "Choose PDF Document..."),
				Mode:       "open",
				Extensions: []string{"pdf"},
			},
		}),
	}
	if u.lastGeneratedPDF != "" {
		if _, err := os.Stat(u.lastGeneratedPDF); err == nil {
			children = append(children, liveNode("pdf.sign.use_last_pdf", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:   u.t("pdf.sign.use_last_pdf", "Use Last Generated PDF") + ": " + filepath.Base(u.lastGeneratedPDF),
				Variant: "secondary",
				Icon:    "signature",
			}))
		}
	}
	if u.signErrMsg != "" {
		children = append(children, liveNode("pdf.sign.empty_err", pluginapi.UINodeText, pluginapi.UITextProps{
			Text:    u.signErrMsg,
			Variant: "danger",
		}))
	}
	return liveNode("pdf.sign.empty_root", pluginapi.UINodeColumn, pluginapi.UIContainerProps{
		Fill:    true,
		Grow:    true,
		Surface: "ground",
		Justify: "center",
		Align:   "center",
		Gap:     12,
	}, children...)
}

func (u *LiveUI) buildSignPageOverlaysLocked(pg previewPage, z float64, pw, ph int) []pluginapi.UINode {
	var children []pluginapi.UINode
	var activePlaced *pdfeng.PlacedSignature

	for i := range u.placements {
		pl := u.placements[i]
		if pl.Page != pg.GlobalPage {
			continue
		}
		px := min(max(pl.X*z, -8192), 8192)
		py := min(max(pl.Y*z, -8192), 8192)
		w := min(max(int(math.Round(pl.Width*z)), 24), 8192)
		h := min(max(int(math.Round(pl.Height*z)), 16), 8192)
		aspect := pl.Width / max(pl.Height, 1)
		imgRef := u.placedAssets[pl.ID]

		var dragChildren []pluginapi.UINode
		if imgRef != "" {
			dragChildren = []pluginapi.UINode{
				liveNode("pdf.sign.placed_img_"+pl.ID, pluginapi.UINodeImage, pluginapi.UIImageProps{
					Src:    imgRef,
					Fit:    "contain",
					Width:  w,
					Height: h,
				}),
			}
		}

		children = append(children, liveNode("pdf.sign.placed_"+pl.ID, pluginapi.UINodeDraggable, pluginapi.UIDraggableProps{
			X:             px,
			Y:             py,
			Width:         w,
			Height:        h,
			BoundW:        pw,
			BoundH:        ph,
			Selected:      pl.ID == u.activeSignID,
			Resizable:     pl.ID == u.activeSignID && !pl.Locked,
			Handles:       "all",
			KeepAspect:    u.lockAspect,
			AspectRatio:   aspect,
			ShowLockBadge: pl.Locked || (pl.ID == u.activeSignID && u.lockAspect),
			Disabled:      pl.Locked,
		}, dragChildren...))

		if pl.ID == u.activeSignID {
			copyPl := pl
			activePlaced = &copyPl
		}
	}

	if activePlaced != nil {
		children = append(children, u.buildCanvasPlacementBarLocked(*activePlaced, z, pw, ph))
	}
	return children
}

func (u *LiveUI) buildCanvasPlacementBarLocked(pl pdfeng.PlacedSignature, z float64, pw, ph int) pluginapi.UINode {
	px := pl.X * z
	py := pl.Y * z
	h := float64(max(int(math.Round(pl.Height*z)), 16))
	const barW = 224.0
	const barH = 34.0
	barTop := py - barH - 4
	if barTop < 4 {
		barTop = py + h + 6
	}
	if barTop+barH > float64(ph)-4 {
		barTop = max(4.0, float64(ph)-barH-4)
	}
	maxLeft := max(4.0, float64(pw)-barW-4)
	barLeft := min(max(px, 4.0), maxLeft)

	lockIcon := "unlock"
	lockTip := u.t("pdfsign.lock_placement", "Lock")
	if pl.Locked {
		lockIcon = "lock"
		lockTip = u.t("pdfsign.unlock_placement", "Unlock")
	}

	return liveNode("pdf.sign.sel_bar_"+pl.ID, pluginapi.UINodeRow, pluginapi.UIContainerProps{
		Absolute:    true,
		Left:        &barLeft,
		Top:         &barTop,
		PaddingH:    4,
		PaddingV:    3,
		Gap:         3,
		Align:       "center",
		Surface:     "paper",
		BorderSize:  1,
		BorderToken: "ink",
		NoFillWidth: true,
	},
		liveNode("pdf.sign.sel_lock", pluginapi.UINodeButton, pluginapi.UIButtonProps{
			Icon:     lockIcon,
			IconOnly: true,
			Selected: pl.Locked,
			Variant:  "secondary",
			Width:    26,
			Height:   26,
			PaddingX: 4,
			PaddingY: 4,
			Tooltip:  lockTip,
		}),
		liveNode("pdf.sign.sel_rot_left", pluginapi.UINodeButton, pluginapi.UIButtonProps{
			Label:    u.t("pdfsign.rotate_left", "-90°"),
			Disabled: pl.Locked,
			Variant:  "secondary",
			Height:   26,
			PaddingX: 6,
			PaddingY: 4,
		}),
		liveNode("pdf.sign.sel_rot_right", pluginapi.UINodeButton, pluginapi.UIButtonProps{
			Label:    u.t("pdfsign.rotate_right", "+90°"),
			Disabled: pl.Locked,
			Variant:  "secondary",
			Height:   26,
			PaddingX: 6,
			PaddingY: 4,
		}),
		liveNode("pdf.sign.sel_dup", pluginapi.UINodeButton, pluginapi.UIButtonProps{
			Icon:     "copy",
			IconOnly: true,
			Variant:  "secondary",
			Width:    26,
			Height:   26,
			PaddingX: 4,
			PaddingY: 4,
			Tooltip:  u.t("pdfsign.btn_duplicate", "Duplicate") + " (Ctrl+D)",
		}),
		liveNode("pdf.sign.sel_del", pluginapi.UINodeButton, pluginapi.UIButtonProps{
			Icon:     "trash",
			IconOnly: true,
			Disabled: pl.Locked,
			Variant:  "danger",
			Width:    26,
			Height:   26,
			PaddingX: 4,
			PaddingY: 4,
			Tooltip:  u.t("pdfsign.delete", "Delete") + " (Del)",
		}),
	)
}

func (u *LiveUI) buildSignRightPanelLocked() pluginapi.UINode {
	var sections []pluginapi.UINode

	// Document header
	docName := u.t("pdfsign.empty_pdf_title", "No PDF opened")
	docTip := ""
	if u.signFile != nil {
		docName = u.signFile.Name
		docTip = u.signFile.Path
	}
	sections = append(sections, liveNode("pdf.sign.doc_hdr", pluginapi.UINodeRow, pluginapi.UIContainerProps{
		Gap:   8,
		Align: "center",
	},
		liveNode("pdf.sign.open_pdf", pluginapi.UINodeButton, pluginapi.UIButtonProps{
			Label:    u.t("pdfsign.btn_open_pdf", "Open PDF..."),
			Variant:  "secondary",
			Icon:     "file-text",
			Disabled: u.signExporting,
			PickFile: &pluginapi.UIFilePickerProps{
				Label:      u.t("pdfsign.btn_open_pdf", "Open PDF..."),
				Mode:       "open",
				Extensions: []string{"pdf"},
			},
		}),
		liveNode("pdf.sign.doc_name", pluginapi.UINodeText, pluginapi.UITextProps{
			Text:       docName,
			FontSize:   12,
			FontWeight: 600,
			SingleLine: true,
			Grow:       true,
			Tooltip:    docTip,
		}),
	))

	if banner := u.buildSignExportBannerLocked(); banner != nil {
		sections = append(sections, *banner)
	}
	sections = append(sections, u.buildVaultSectionLocked())
	if insp := u.buildActiveInspectorLocked(); insp != nil {
		sections = append(sections, *insp)
	} else if len(u.previewPages) > 1 {
		sections = append(sections, u.buildPageJumpLocked())
	}

	return liveNode("pdf.right_panel", pluginapi.UINodeScroll, pluginapi.UIContainerProps{
		FillHeight:  true,
		Padding:     14,
		Gap:         14,
		Surface:     "paper",
		BorderSides: [4]int{0, 0, 0, 2},
	}, sections...)
}

func (u *LiveUI) buildSignExportBannerLocked() *pluginapi.UINode {
	if u.signExporting {
		label := u.signExportProgressMsg
		if label == "" {
			label = "Signing PDF..."
		}
		done := min(max(u.signExportProgress, 0), 100)
		node := liveNode("pdf.sign.export_banner_busy", pluginapi.UINodeColumn, pluginapi.UIContainerProps{
			Padding:    12,
			Gap:        8,
			Surface:    "ground",
			BorderSize: 2,
		},
			liveNode("pdf.sign.export_prog", pluginapi.UINodeProgress, pluginapi.UIProgressProps{
				Done:  done,
				Total: 100,
				Label: label,
			}),
			liveNode("pdf.sign.cancel_export", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:   u.t("pdf.btn_cancel", "Cancel"),
				Variant: "danger",
				Height:  28,
			}),
		)
		return &node
	}
	if u.signExportErr != "" {
		node := liveNode("pdf.sign.export_banner_err", pluginapi.UINodeColumn, pluginapi.UIContainerProps{
			Padding:     12,
			Gap:         8,
			Surface:     "paper",
			BorderSize:  2,
			BorderToken: "danger",
		},
			liveNode("pdf.sign.export_err_txt", pluginapi.UINodeText, pluginapi.UITextProps{
				Text:    u.signExportErr,
				Variant: "danger",
			}),
			liveNode("pdf.sign.dismiss_export", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:   u.t("pdf.btn_dismiss", "Dismiss"),
				Variant: "secondary",
				Height:  28,
			}),
		)
		return &node
	}
	if u.signExportDone && u.signExportPath != "" {
		node := liveNode("pdf.sign.export_banner_ok", pluginapi.UINodeColumn, pluginapi.UIContainerProps{
			Padding:     12,
			Gap:         8,
			Surface:     "field_support",
			BorderSize:  2,
			BorderToken: "accent",
		},
			liveNode("pdf.sign.export_ok_hdr", pluginapi.UINodeRow, pluginapi.UIContainerProps{
				Justify: "between",
				Align:   "center",
			},
				liveNode("pdf.sign.export_ok_title", pluginapi.UINodeText, pluginapi.UITextProps{
					Text:       u.t("pdfsign.sign_complete", "Signed PDF created successfully."),
					Variant:    "on_field",
					FontSize:   12,
					FontWeight: 700,
					Grow:       true,
				}),
				liveNode("pdf.sign.dismiss_export", pluginapi.UINodeButton, pluginapi.UIButtonProps{
					Icon:     "close",
					IconOnly: true,
					Variant:  "ghost",
					Width:    24,
					Height:   24,
					Tooltip:  u.t("pdf.btn_dismiss", "Dismiss"),
				}),
			),
			liveNode("pdf.sign.export_file_lbl", pluginapi.UINodeText, pluginapi.UITextProps{
				Text:       filepath.Base(u.signExportPath),
				Variant:    "on_field",
				FontSize:   11,
				SingleLine: true,
			}),
			liveNode("pdf.sign.export_actions", pluginapi.UINodeRow, pluginapi.UIContainerProps{
				Gap:  6,
				Wrap: true,
			},
				liveNode("pdf.sign.reveal_pdf_btn", pluginapi.UINodeButton, pluginapi.UIButtonProps{
					Label:       u.t("pdfsign.reveal_in_folder", "Reveal in Folder"),
					Variant:     "secondary",
					ShellAction: "reveal",
					ShellPath:   u.signExportPath,
					Height:      28,
				}),
				liveNode("pdf.sign.open_signed_pdf_btn", pluginapi.UINodeButton, pluginapi.UIButtonProps{
					Label:       u.t("pdfsign.open_signed_pdf", "Open Signed PDF"),
					Variant:     "primary",
					ShellAction: "open",
					ShellPath:   u.signExportPath,
					Height:      28,
				}),
			),
		)
		return &node
	}
	return nil
}

func (u *LiveUI) buildVaultSectionLocked() pluginapi.UINode {
	var items []pdfeng.SignatureItem
	if u.vault != nil {
		items = u.vault.List()
	}

	sectionChildren := []pluginapi.UINode{
		liveNode("pdf.sign.vault_hdr", pluginapi.UINodeRow, pluginapi.UIContainerProps{
			Justify: "between",
			Align:   "center",
		},
			liveNode("pdf.sign.vault_title", pluginapi.UINodeText, pluginapi.UITextProps{
				Text:       u.t("pdfsign.vault_header", "Saved Signatures"),
				FontSize:   14,
				FontWeight: 700,
			}),
			liveNode("pdf.sign.vault_cnt", pluginapi.UINodeText, pluginapi.UITextProps{
				Text:        fmt.Sprintf("%d / %d", len(items), pdfeng.MaxSavedSignatures),
				Variant:     "muted",
				TabularNums: true,
			}),
		),
		liveNode("pdf.sign.vault_add_row", pluginapi.UINodeRow, pluginapi.UIContainerProps{
			Gap: 8,
		},
			liveNode("pdf.sign.vault_draw_btn", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:   u.t("pdfsign.draw_sig", "+ Draw Signature"),
				Variant: "secondary",
				Grow:    true,
			}),
			liveNode("pdf.sign.vault_photo_btn", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:   u.t("pdfsign.photo_sig", "+ Photo Signature"),
				Variant: "secondary",
				Grow:    true,
			}),
		),
	}

	if len(items) == 0 {
		sectionChildren = append(sectionChildren, liveNode("pdf.sign.vault_empty_box", pluginapi.UINodeColumn, pluginapi.UIContainerProps{
			Padding:    14,
			Surface:    "ground",
			BorderSize: 1,
			Align:      "center",
		},
			liveNode("pdf.sign.vault_empty_txt", pluginapi.UINodeText, pluginapi.UITextProps{
				Text:    u.t("pdfsign.vault_empty", "No saved signatures yet."),
				Variant: "muted",
				Align:   "center",
			}),
		))
	} else {
		for _, it := range items {
			ref := u.vaultAssets[it.ID]
			var cardChildren []pluginapi.UINode
			if ref != "" {
				cardChildren = append(cardChildren, liveNode("pdf.sign.vault_img_"+it.ID, pluginapi.UINodeImage, pluginapi.UIImageProps{
					Src:    ref,
					Fit:    "contain",
					Width:  150,
					Height: 42,
				}))
			}
			cardChildren = append(cardChildren, liveNode("pdf.sign.vault_row_"+it.ID, pluginapi.UINodeRow, pluginapi.UIContainerProps{
				Gap:   6,
				Align: "center",
			},
				liveNode("pdf.sign.vault_use_"+it.ID, pluginapi.UINodeButton, pluginapi.UIButtonProps{
					Label:       it.Name,
					Variant:     "secondary",
					Grow:        true,
					Height:      30,
					Tooltip:     "Click to place or drag onto page",
					DragPayload: "vault:" + it.ID,
					DragImage:   ref,
					DragW:       130,
					DragH:       52,
				}),
				liveNode("pdf.sign.vault_del_"+it.ID, pluginapi.UINodeButton, pluginapi.UIButtonProps{
					Icon:     "trash",
					IconOnly: true,
					Variant:  "ghost",
					Width:    30,
					Height:   30,
					Tooltip:  u.t("pdfsign.delete", "Delete"),
				}),
			))

			sectionChildren = append(sectionChildren, liveNode("pdf.sign.vault_card_"+it.ID, pluginapi.UINodeColumn, pluginapi.UIContainerProps{
				Padding:    8,
				Gap:        6,
				Surface:    "ground",
				BorderSize: 1,
			}, cardChildren...))
		}
	}

	return liveNode("pdf.sign.vault_section", pluginapi.UINodeColumn, pluginapi.UIContainerProps{
		Gap: 8,
	}, sectionChildren...)
}

func (u *LiveUI) buildActiveInspectorLocked() *pluginapi.UINode {
	var active *pdfeng.PlacedSignature
	for i := range u.placements {
		if u.placements[i].ID == u.activeSignID {
			active = &u.placements[i]
			break
		}
	}
	if active == nil {
		return nil
	}

	lockLabel := "Unlocked (Free)"
	if u.lockAspect {
		lockLabel = "Locked Aspect"
	}
	node := liveNode("pdf.sign.active_inspector", pluginapi.UINodeColumn, pluginapi.UIContainerProps{
		Padding:     12,
		Gap:         10,
		Surface:     "ground",
		BorderSize:  2,
		BorderToken: "accent",
	},
		liveNode("pdf.sign.insp_hdr", pluginapi.UINodeText, pluginapi.UITextProps{
			Text:       fmt.Sprintf("Selected Signature (Page %d)", active.Page),
			FontSize:   13,
			FontWeight: 700,
		}),
		liveNode("pdf.sign.insp_coords", pluginapi.UINodeText, pluginapi.UITextProps{
			Text:        fmt.Sprintf("%.0fx%.0f pt · %.0f°", active.Width, active.Height, active.Rotation),
			Variant:     "muted",
			TabularNums: true,
		}),
		liveNode("pdf.sign.insp_ink_row", pluginapi.UINodeRow, pluginapi.UIContainerProps{
			Gap:  6,
			Wrap: true,
		},
			liveNode("pdf.sign.insp_ink_orig", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:    u.t("pdfsign.ink_original", "Original"),
				Variant:  "secondary",
				Selected: active.InkMode == pdfeng.InkOriginal,
				Disabled: active.Locked,
				Height:   28,
			}),
			liveNode("pdf.sign.insp_ink_black", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:    u.t("pdfsign.ink_black", "Black Ink"),
				Variant:  "secondary",
				Selected: active.InkMode == pdfeng.InkBlack,
				Disabled: active.Locked,
				Height:   28,
			}),
			liveNode("pdf.sign.insp_ink_blue", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:    u.t("pdfsign.ink_blue", "Blue Pen"),
				Variant:  "secondary",
				Selected: active.InkMode == pdfeng.InkBlue,
				Disabled: active.Locked,
				Height:   28,
			}),
		),
		liveNode("pdf.sign.insp_act_row", pluginapi.UINodeRow, pluginapi.UIContainerProps{
			Gap:  6,
			Wrap: true,
		},
			liveNode("pdf.sign.insp_lock", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:    lockLabel,
				Variant:  "secondary",
				Selected: u.lockAspect,
				Height:   28,
			}),
			liveNode("pdf.sign.insp_crisp", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:    u.t("pdfsign.crisp_ink", "Crisp Ink"),
				Variant:  "secondary",
				Selected: active.Crisp,
				Disabled: active.Locked,
				Height:   28,
			}),
			liveNode("pdf.sign.insp_rot_right", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:    u.t("pdfsign.rotate_right", "+90°"),
				Variant:  "secondary",
				Disabled: active.Locked,
				Height:   28,
			}),
			liveNode("pdf.sign.insp_all_pages", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:   u.t("pdfsign.btn_all_pages", "All Pages"),
				Variant: "secondary",
				Height:  28,
			}),
			liveNode("pdf.sign.insp_dup", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:   u.t("pdfsign.btn_duplicate", "Duplicate"),
				Variant: "secondary",
				Height:  28,
			}),
			liveNode("pdf.sign.insp_del", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:    u.t("pdfsign.delete", "Delete"),
				Variant:  "danger",
				Disabled: active.Locked,
				Height:   28,
			}),
		),
	)
	return &node
}
