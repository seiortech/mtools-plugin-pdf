package pdf

import (
	"fmt"
	"math"
	"path/filepath"

	pdfeng "github.com/seiortech/mtools-plugin-pdf/internal/pdf"
	"github.com/seiortech/mtools-sdk/pluginapi"
)

func (u *LiveUI) buildSignEmptyLocked() pluginapi.UINode {
	children := []pluginapi.UINode{
		liveNode("pdf.sign.empty_open_pdf", pluginapi.UINodeEmpty, pluginapi.UIEmptyProps{
			Title:       u.t("pdfsign.empty_title", "No PDF Document Loaded"),
			Subtitle:    u.t("pdfsign.empty_desc", "Select a PDF document to preview pages and place your handwritten or photo signature."),
			ActionLabel: u.t("pdfsign.btn_select_file", "Choose PDF Document..."),
			Icon:        "file-text",
			IconSize:    36,
			Width:       u.responsiveEmptyWidthLocked(),
			BorderWidth: 3,
			Shadow:      [2]int{5, 5},
			PickFile: &pluginapi.UIFilePickerProps{
				Label:      u.t("pdfsign.btn_select_file", "Choose PDF Document..."),
				Mode:       "open",
				Extensions: []string{"pdf"},
			},
		}),
	}
	if u.lastGeneratedPDF != "" && u.lastGeneratedPDFExists {
		lbl := safeUIText(u.t("pdf.sign.use_last_pdf", "Use Last Generated PDF")+": "+filepath.Base(u.lastGeneratedPDF), 120)
		children = append(children, liveNode("pdf.sign.use_last_pdf", pluginapi.UINodeButton, pluginapi.UIButtonProps{
			Label:   lbl,
			Variant: "secondary",
			Icon:    "signature",
			Height:  44,
		}))
	}
	if u.signErrMsg != "" {
		children = append(children, statusBox("pdf.sign.empty_err", "danger", u.t("pdf.status_error", "ERROR"), safeUIText(u.signErrMsg, 1024)))
	}
	return liveNode("pdf.sign.empty_root", pluginapi.UINodeColumn, pluginapi.UIContainerProps{
		Fill:    true,
		Grow:    true,
		Surface: "ground",
		Justify: "center",
		Align:   "center",
		Gap:     12,
		Padding: 24,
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
		aspect := min(max(pl.Width/max(pl.Height, 1), 0.01), 100.0)
		if pl.Image != nil {
			if b := pl.Image.Bounds(); b.Dx() > 0 && b.Dy() > 0 {
				nat := float64(b.Dx()) / float64(b.Dy())
				rot := math.Mod(math.Abs(pl.Rotation), 180)
				if math.Abs(rot-90) < 1 && nat > 0 {
					nat = 1.0 / nat
				}
				aspect = min(max(nat, 0.01), 100.0)
			}
		}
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
			Resizable:     pl.ID == u.activeSignID && !pl.Locked && !u.signExporting,
			Handles:       "all",
			KeepAspect:    u.lockAspect,
			AspectRatio:   aspect,
			ShowLockBadge: pl.Locked,
			Disabled:      pl.Locked || u.signExporting,
		}, dragChildren...))

		if pl.ID == u.activeSignID {
			copyPl := pl
			activePlaced = &copyPl
		}
	}

	if activePlaced != nil && !u.signExporting {
		children = append(children, u.buildCanvasPlacementBarLocked(*activePlaced, z, pw, ph))
	}
	return children
}

func (u *LiveUI) buildCanvasPlacementBarLocked(pl pdfeng.PlacedSignature, z float64, pw, ph int) pluginapi.UINode {
	px := pl.X * z
	py := pl.Y * z
	h := float64(max(int(math.Round(pl.Height*z)), 16))
	const barW = 264.0
	const barH = 44.0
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
		PaddingV:    4,
		Gap:         4,
		Align:       "center",
		Surface:     "paper",
		BorderSize:  1,
		BorderToken: "ink",
		NoFillWidth: true,
	},
		liveNode("pdf.sign.sel_lock", pluginapi.UINodeButton, pluginapi.UIButtonProps{
			Label:    lockTip,
			Icon:     lockIcon,
			IconOnly: true,
			Selected: pl.Locked,
			Variant:  "secondary",
			Width:    36,
			Height:   36,
			Tooltip:  lockTip,
		}),
		liveNode("pdf.sign.sel_rot_left", pluginapi.UINodeButton, pluginapi.UIButtonProps{
			Label:    u.t("pdfsign.rotate_left", "-90°"),
			Disabled: pl.Locked,
			Variant:  "secondary",
			Height:   36,
			Tooltip:  u.t("pdfsign.rotate_left", "-90°"),
		}),
		liveNode("pdf.sign.sel_rot_right", pluginapi.UINodeButton, pluginapi.UIButtonProps{
			Label:    u.t("pdfsign.rotate_right", "+90°"),
			Disabled: pl.Locked,
			Variant:  "secondary",
			Height:   36,
			Tooltip:  u.t("pdfsign.rotate_right", "+90°"),
		}),
		liveNode("pdf.sign.sel_dup", pluginapi.UINodeButton, pluginapi.UIButtonProps{
			Label:    u.t("pdfsign.btn_duplicate", "Duplicate"),
			Icon:     "copy",
			IconOnly: true,
			Variant:  "secondary",
			Width:    36,
			Height:   36,
			Tooltip:  u.t("pdfsign.btn_duplicate", "Duplicate") + " (Ctrl+D)",
		}),
		liveNode("pdf.sign.sel_del", pluginapi.UINodeButton, pluginapi.UIButtonProps{
			Label:    u.t("pdfsign.delete", "Delete"),
			Icon:     "trash",
			IconOnly: true,
			Disabled: pl.Locked,
			Variant:  "danger",
			Width:    36,
			Height:   36,
			Tooltip:  u.t("pdfsign.delete", "Delete") + " (Del)",
		}),
	)
}

func (u *LiveUI) buildSignInspectorSectionsLocked() []pluginapi.UINode {
	var sections []pluginapi.UINode

	docName := u.t("pdfsign.empty_pdf_title", "No PDF opened")
	docTip := ""
	if u.signFile != nil {
		docName = safeUIText(u.signFile.Name, 120)
		docTip = safeUIText(u.signFile.Path, 256)
	}
	sections = append(sections, liveNode("pdf.sign.doc_hdr", pluginapi.UINodeRow, pluginapi.UIContainerProps{
		Gap:         8,
		Align:       "center",
		PaddingV:    6,
		BorderSides: [4]int{0, 0, 1, 0},
		BorderToken: "quiet",
	},
		liveNode("pdf.sign.doc_ic", pluginapi.UINodeIcon, pluginapi.UIIconProps{
			Name: "file-text",
			Size: 16,
			Tone: "accent",
		}),
		liveNode("pdf.sign.doc_name", pluginapi.UINodeText, pluginapi.UITextProps{
			Text:       docName,
			FontSize:   13,
			FontWeight: 600,
			SingleLine: true,
			Grow:       true,
			Tooltip:    docTip,
		}),
	))

	if u.signErrMsg != "" && !u.studio.open {
		dismiss := liveNode("pdf.sign.dismiss_err", pluginapi.UINodeButton, pluginapi.UIButtonProps{
			Label:   u.t("pdf.btn_dismiss", "Dismiss"),
			Variant: "secondary",
			Height:  36,
		})
		sections = append(sections, statusBox("pdf.sign.err", "danger", u.t("pdf.status_error", "ERROR"), safeUIText(u.signErrMsg, 1024), dismiss))
	}

	sections = append(sections, u.buildVaultSectionLocked())
	sections = append(sections, dividerNode("pdf.sign.div_pro"))
	sections = append(sections, u.buildSignProSectionLocked()...)
	if insp := u.buildActiveInspectorLocked(); insp != nil {
		sections = append(sections, dividerNode("pdf.sign.div_insp"), *insp)
	}
	return sections
}

func (u *LiveUI) buildSignFooterLocked() pluginapi.UINode {
	var actions []pluginapi.UINode
	if u.signExporting {
		actions = append(actions, liveNode("pdf.sign.cancel_export", pluginapi.UINodeButton, pluginapi.UIButtonProps{
			Label:   u.t("pdf.btn_cancel", "Cancel"),
			Variant: "danger",
			Icon:    "close",
			Height:  44,
			Grow:    true,
		}))
	} else {
		defaultOut := u.defaultSignedOutputPathLocked()
		actions = append(actions, liveNode("pdf.sign.finish_sign", pluginapi.UINodeButton, pluginapi.UIButtonProps{
			Label:    u.t("pdfsign.btn_finish_export", "Finish & Sign"),
			Variant:  "primary",
			Icon:     "signature",
			Height:   44,
			Grow:     true,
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
	return liveNode("pdf.rail.footer", pluginapi.UINodeColumn, pluginapi.UIContainerProps{
		Surface:     "ground",
		Padding:     12,
		Gap:         8,
		BorderSides: [4]int{2, 0, 0, 0},
		BorderToken: "ink",
	},
		liveNode("pdf.sign.footer_actions", pluginapi.UINodeRow, pluginapi.UIContainerProps{
			Gap:   8,
			Align: "center",
		}, actions...),
	)
}

func (u *LiveUI) buildSignExportBannerLocked() *pluginapi.UINode {
	if u.signExporting {
		label := safeUIText(u.signExportProgressMsg, 256)
		if label == "" {
			label = u.t("pdfsign.signing_progress", "Signing PDF...")
		}
		done := min(max(u.signExportProgress, 0), 100)
		node := liveNode("pdf.sign.export_banner_busy", pluginapi.UINodeColumn, pluginapi.UIContainerProps{
			Padding:     10,
			Gap:         8,
			Surface:     "paper",
			BorderSides: [4]int{0, 0, 2, 4},
			BorderToken: "accent",
		},
			liveNode("pdf.sign.export_prog", pluginapi.UINodeProgress, pluginapi.UIProgressProps{
				Done:  done,
				Total: 100,
				Label: label,
			}),
		)
		return &node
	}
	if u.signExportErr != "" {
		dismiss := liveNode("pdf.sign.dismiss_export", pluginapi.UINodeButton, pluginapi.UIButtonProps{
			Label:   u.t("pdf.btn_dismiss", "Dismiss"),
			Variant: "secondary",
			Height:  36,
		})
		node := statusBox("pdf.sign.export_banner_err", "danger", u.t("pdf.status_error", "ERROR"), safeUIText(u.signExportErr, 4096), dismiss)
		return &node
	}
	if u.signExportDone && u.signExportPath != "" {
		var actButtons []pluginapi.UINode
		if safeOut, ok := pluginapi.SafeShellPath(u.signExportPath); ok {
			actButtons = append(actButtons,
				liveNode("pdf.sign.reveal_pdf_btn", pluginapi.UINodeButton, pluginapi.UIButtonProps{
					Label:       u.t("pdfsign.reveal_in_folder", "Reveal in Folder"),
					Variant:     "secondary",
					ShellAction: pluginapi.ShellActionReveal,
					ShellPath:   safeOut,
					Height:      36,
				}),
				liveNode("pdf.sign.open_signed_pdf_btn", pluginapi.UINodeButton, pluginapi.UIButtonProps{
					Label:       u.t("pdfsign.open_signed_pdf", "Open Signed PDF"),
					Variant:     "primary",
					ShellAction: pluginapi.ShellActionOpen,
					ShellPath:   safeOut,
					Height:      36,
				}),
			)
		}
		actButtons = append(actButtons, liveNode("pdf.sign.dismiss_export", pluginapi.UINodeButton, pluginapi.UIButtonProps{
			Label:   u.t("pdf.btn_dismiss", "Dismiss"),
			Variant: "ghost",
			Height:  36,
		}))
		msg := fmt.Sprintf("%s (%s)", u.t("pdfsign.sign_complete", "Signed PDF created."), safeUIText(filepath.Base(u.signExportPath), 120))
		node := statusBox("pdf.sign.export_banner_ok", "success", u.t("pdf.status_done", "DONE"), msg, actButtons...)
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
				Label:    u.t("pdfsign.draw_sig", "Draw"),
				Icon:     "pen",
				Variant:  "secondary",
				Height:   36,
				Grow:     true,
				Disabled: u.signExporting,
			}),
			liveNode("pdf.sign.vault_photo_btn", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:    u.t("pdfsign.photo_sig", "Photo"),
				Icon:     "image",
				Variant:  "secondary",
				Height:   36,
				Grow:     true,
				Disabled: u.signExporting,
			}),
		),
	}

	if len(items) == 0 {
		sectionChildren = append(sectionChildren, liveNode("pdf.sign.vault_empty_txt", pluginapi.UINodeText, pluginapi.UITextProps{
			Text:     u.t("pdfsign.vault_empty", "No saved signatures yet."),
			Variant:  "muted",
			FontSize: 12,
		}))
	} else {
		for _, it := range items {
			tok := u.vaultTokenLocked(it.ID)
			ref := u.vaultAssets[it.ID]
			var cardChildren []pluginapi.UINode
			if ref != "" {
				cardChildren = append(cardChildren, liveNode("pdf.sign.vault_img_"+tok, pluginapi.UINodeCanvas, pluginapi.UICanvasProps{
					Width:       180,
					Height:      44,
					Surface:     "paper",
					BorderWidth: 1,
					BorderToken: "quiet",
					Ops: []pluginapi.UICanvasOp{
						{Kind: "rect", Color: "#F7F9F3", X: 0, Y: 0, W: 180, H: 44},
						{Kind: "image", Src: ref, X: 4, Y: 4, W: 172, H: 36, Fit: "contain"},
					},
				}))
			}
			cardChildren = append(cardChildren, liveNode("pdf.sign.vault_row_"+tok, pluginapi.UINodeRow, pluginapi.UIContainerProps{
				Gap:   6,
				Align: "center",
			},
				liveNode("pdf.sign.vault_use_"+tok, pluginapi.UINodeButton, pluginapi.UIButtonProps{
					Label:       safeUIText(it.Name, 120),
					Variant:     "secondary",
					Grow:        true,
					Height:      36,
					Disabled:    u.signFile == nil || u.signExporting,
					Tooltip:     u.t("pdfsign.place_or_drag_tip", "Click to place or drag onto page"),
					DragPayload: "vault:" + it.ID,
					DragImage:   ref,
					DragW:       130,
					DragH:       52,
				}),
				liveNode("pdf.sign.vault_rename_"+tok, pluginapi.UINodeButton, pluginapi.UIButtonProps{
					Label:    u.t("pdfsign.rename", "Rename"),
					Icon:     "edit",
					IconOnly: true,
					Variant:  "ghost",
					Width:    36,
					Height:   36,
					Disabled: u.signExporting,
					Tooltip:  u.t("pdfsign.rename", "Rename"),
				}),
				liveNode("pdf.sign.vault_del_"+tok, pluginapi.UINodeButton, pluginapi.UIButtonProps{
					Label:    u.t("pdfsign.delete", "Delete"),
					Icon:     "close",
					IconOnly: true,
					Variant:  "ghost",
					Width:    36,
					Height:   36,
					Disabled: u.signExporting,
					Tooltip:  u.t("pdfsign.delete", "Delete"),
				}),
			))
			if u.vaultRenameID == it.ID {
				cardChildren = append(cardChildren, liveNode("pdf.sign.vault_rename_row_"+tok, pluginapi.UINodeRow, pluginapi.UIContainerProps{
					Gap:   6,
					Align: "center",
				},
					liveNode("pdf.sign.vault_rename_input", pluginapi.UINodeTextInput, pluginapi.UITextInputProps{
						Placeholder: u.t("pdfsign.sig_name_ph", "e.g., Full Name, Initials"),
						Value:       u.vaultRenameInput,
						Grow:        true,
					}),
					liveNode("pdf.sign.vault_rename_save", pluginapi.UINodeButton, pluginapi.UIButtonProps{
						Label:    u.t("pdfsign.btn_save_rename", "Save"),
						Variant:  "primary",
						Height:   36,
						Disabled: u.signExporting,
					}),
					liveNode("pdf.sign.vault_rename_cancel", pluginapi.UINodeButton, pluginapi.UIButtonProps{
						Label:   u.t("pdf.vault_del_cancel", "Cancel"),
						Variant: "secondary",
						Height:  36,
					}),
				))
			}

			sectionChildren = append(sectionChildren, liveNode("pdf.sign.vault_card_"+tok, pluginapi.UINodeColumn, pluginapi.UIContainerProps{
				Padding:     8,
				Gap:         6,
				Surface:     "paper",
				BorderSides: [4]int{0, 0, 1, 0},
				BorderToken: "quiet",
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

	aspectLabel := u.t("pdfsign.aspect_free", "Free Aspect")
	if u.lockAspect {
		aspectLabel = u.t("pdfsign.aspect_locked", "Lock Aspect")
	}
	posLockLabel := u.t("pdfsign.lock_placement", "Lock")
	if active.Locked {
		posLockLabel = u.t("pdfsign.unlock_placement", "Unlock")
	}

	node := liveNode("pdf.sign.active_inspector", pluginapi.UINodeColumn, pluginapi.UIContainerProps{
		Padding:     10,
		Gap:         10,
		Surface:     "paper",
		BorderSides: [4]int{0, 0, 2, 4},
		BorderToken: "accent",
	},
		liveNode("pdf.sign.insp_hdr", pluginapi.UINodeText, pluginapi.UITextProps{
			Text:       fmt.Sprintf(u.t("pdfsign.selected_sig", "Selected Signature (Page %d)"), active.Page),
			FontSize:   13,
			FontWeight: 700,
		}),
		liveNode("pdf.sign.insp_coords", pluginapi.UINodeText, pluginapi.UITextProps{
			Text:        fmt.Sprintf("%.0fx%.0f pt · %.0f°", active.Width, active.Height, active.Rotation),
			Variant:     "muted",
			FontSize:    12,
			TabularNums: true,
		}),
		liveNode("pdf.sign.insp_opacity", pluginapi.UINodeSlider, pluginapi.UISliderProps{
			Label:       u.t("pdfsign.opacity", "Opacity"),
			Min:         0.10,
			Max:         1.00,
			Step:        0.05,
			Value:       active.Opacity,
			ValueScale:  100,
			ValueSuffix: "%",
			Disabled:    active.Locked || u.signExporting,
		}),
		liveNode("pdf.sign.insp_page_row", pluginapi.UINodeRow, pluginapi.UIContainerProps{
			Gap:   6,
			Align: "center",
		},
			liveNode("pdf.sign.insp_page_prev", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:    u.t("pdfsign.prev_page", "Prev Page"),
				Icon:     "chevron-left",
				Variant:  "secondary",
				Height:   36,
				Disabled: active.Locked || u.signExporting || active.Page <= 1,
			}),
			liveNode("pdf.sign.insp_page_lbl", pluginapi.UINodeText, pluginapi.UITextProps{
				Text:        fmt.Sprintf(u.t("pdfsign.page_num", "Page %d"), active.Page),
				FontSize:    12,
				Variant:     "muted",
				TabularNums: true,
				Grow:        true,
			}),
			liveNode("pdf.sign.insp_page_next", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:    u.t("pdfsign.next_page", "Next Page"),
				Icon:     "chevron-right",
				Variant:  "secondary",
				Height:   36,
				Disabled: active.Locked || u.signExporting || u.signFile == nil || active.Page >= u.signFile.PageCount,
			}),
		),
		liveNode("pdf.sign.insp_ink_row", pluginapi.UINodeRow, pluginapi.UIContainerProps{
			Gap:  6,
			Wrap: true,
		},
			liveNode("pdf.sign.insp_ink_orig", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:    u.t("pdfsign.ink_original", "Original"),
				Variant:  "secondary",
				Selected: active.InkMode == pdfeng.InkOriginal,
				Disabled: active.Locked || u.signExporting,
				Height:   36,
			}),
			liveNode("pdf.sign.insp_ink_black", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:    u.t("pdfsign.ink_black", "Black Ink"),
				Variant:  "secondary",
				Selected: active.InkMode == pdfeng.InkBlack,
				Disabled: active.Locked || u.signExporting,
				Height:   36,
			}),
			liveNode("pdf.sign.insp_ink_blue", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:    u.t("pdfsign.ink_blue", "Blue Pen"),
				Variant:  "secondary",
				Selected: active.InkMode == pdfeng.InkBlue,
				Disabled: active.Locked || u.signExporting,
				Height:   36,
			}),
			liveNode("pdf.sign.insp_ink_red", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:    u.t("pdfsign.ink_red", "Red Pen"),
				Variant:  "secondary",
				Selected: active.InkMode == pdfeng.InkRed,
				Disabled: active.Locked || u.signExporting,
				Height:   36,
			}),
		),
		liveNode("pdf.sign.insp_act_row", pluginapi.UINodeRow, pluginapi.UIContainerProps{
			Gap:  6,
			Wrap: true,
		},
			liveNode("pdf.sign.insp_pos_lock", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:    posLockLabel,
				Variant:  "secondary",
				Selected: active.Locked,
				Disabled: u.signExporting,
				Height:   36,
			}),
			liveNode("pdf.sign.insp_lock", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:    aspectLabel,
				Variant:  "secondary",
				Selected: u.lockAspect,
				Disabled: u.signExporting,
				Height:   36,
				Tooltip:  aspectLabel + " (L)",
			}),
			liveNode("pdf.sign.insp_crisp", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:    u.t("pdfsign.crisp_ink", "Crisp Ink"),
				Variant:  "secondary",
				Selected: active.Crisp,
				Disabled: active.Locked || u.signExporting,
				Height:   36,
			}),
			liveNode("pdf.sign.insp_rot_left", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:    u.t("pdfsign.rotate_left", "-90°"),
				Variant:  "secondary",
				Disabled: active.Locked || u.signExporting,
				Height:   36,
			}),
			liveNode("pdf.sign.insp_rot_right", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:    u.t("pdfsign.rotate_right", "+90°"),
				Variant:  "secondary",
				Disabled: active.Locked || u.signExporting,
				Height:   36,
			}),
			liveNode("pdf.sign.insp_all_pages", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:    u.t("pdfsign.btn_all_pages", "All Pages"),
				Variant:  "secondary",
				Disabled: u.signExporting,
				Height:   36,
			}),
			liveNode("pdf.sign.insp_dup", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:    u.t("pdfsign.btn_duplicate", "Duplicate"),
				Variant:  "secondary",
				Disabled: u.signExporting,
				Height:   36,
				Tooltip:  u.t("pdfsign.btn_duplicate", "Duplicate") + " (Ctrl+D)",
			}),
			liveNode("pdf.sign.insp_del", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:    u.t("pdfsign.delete", "Delete"),
				Variant:  "danger",
				Disabled: active.Locked || u.signExporting,
				Height:   36,
				Tooltip:  u.t("pdfsign.delete", "Delete") + " (Del)",
			}),
		),
	)
	return &node
}
