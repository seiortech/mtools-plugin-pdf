package pdf

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	pdfeng "github.com/seiortech/mtools-plugin-pdf/internal/pdf"
	"github.com/seiortech/mtools-sdk/pluginapi"
)

func (u *LiveUI) buildProtectSidebarLocked() []pluginapi.UINode {
	var nodes []pluginapi.UINode

	nodes = append(nodes,
		liveNode("pdf.protect.subtabs", pluginapi.UINodeTabs, pluginapi.UITabsProps{
			Active:  u.protectSubMode,
			Compact: true,
			Tabs: []pluginapi.SurfaceOption{
				{Value: "optimize", Label: u.t("pdf.protect_tab_opt", "Optimize")},
				{Value: "password", Label: u.t("pdf.protect_tab_pw", "Password")},
				{Value: "watermark", Label: u.t("pdf.protect_tab_wm", "Stamp")},
				{Value: "redact", Label: u.t("pdf.protect_tab_redact", "Redact")},
				{Value: "forms", Label: u.t("pdf.protect_tab_forms", "Forms")},
			},
		}),
		liveNode("pdf.protect.pick", pluginapi.UINodeButton, pluginapi.UIButtonProps{
			Label:    u.t("pdf.protect_choose_pdf", "Choose Target PDF..."),
			Icon:     "file-text",
			Variant:  "secondary",
			Height:   40,
			Disabled: u.running,
			PickFile: &pluginapi.UIFilePickerProps{
				Label:      u.t("pdf.protect_choose_pdf", "Choose Target PDF..."),
				Mode:       "open",
				Extensions: []string{"pdf"},
			},
		}),
	)

	if u.protectFile != nil {
		nodes = append(nodes, liveNode("pdf.protect.file_lbl", pluginapi.UINodeText, pluginapi.UITextProps{
			Text:        fmt.Sprintf("%s (%d pages)", safeUIText(u.protectFile.Name, 44), u.protectFile.PageCount),
			FontSize:    12,
			FontWeight:  600,
			TabularNums: true,
		}))
	}

	switch u.protectSubMode {
	case "optimize":
		nodes = append(nodes,
			liveNode("pdf.opt.scrub_meta", pluginapi.UINodeToggle, pluginapi.UIToggleProps{
				Label:    u.t("pdf.opt_scrub_meta", "Scrub document metadata & keywords"),
				Checked:  u.optScrubMeta,
				Disabled: u.running,
			}),
			liveNode("pdf.opt.scrub_annots", pluginapi.UINodeToggle, pluginapi.UIToggleProps{
				Label:    u.t("pdf.opt_scrub_annots", "Remove annotations & comments"),
				Checked:  u.optScrubAnnots,
				Disabled: u.running,
			}),
			liveNode("pdf.opt.scrub_attach", pluginapi.UINodeToggle, pluginapi.UIToggleProps{
				Label:    u.t("pdf.opt_scrub_attach", "Strip embedded file attachments"),
				Checked:  u.optScrubAttach,
				Disabled: u.running,
			}),
			liveNode("pdf.opt.scrub_bookmarks", pluginapi.UINodeToggle, pluginapi.UIToggleProps{
				Label:    u.t("pdf.opt_scrub_bookmarks", "Remove bookmarks outline"),
				Checked:  u.optScrubBookmarks,
				Disabled: u.running,
			}),
		)

	case "password":
		nodes = append(nodes,
			liveNode("pdf.pw.mode", pluginapi.UINodeTabs, pluginapi.UITabsProps{
				Active:  u.encMode,
				Compact: true,
				Tabs: []pluginapi.SurfaceOption{
					{Value: "lock", Label: u.t("pdf.pw_lock_mode", "Encrypt (AES-256)")},
					{Value: "unlock", Label: u.t("pdf.pw_unlock_mode", "Unlock / Decrypt")},
				},
			}),
			liveNode("pdf.pw.user", pluginapi.UINodeTextInput, pluginapi.UITextInputProps{
				Placeholder: u.t("pdf.pw_user_ph", "Open / User password"),
				Value:       u.encUserPW,
				Password:    true,
			}),
		)
		if u.encMode != "unlock" {
			nodes = append(nodes,
				liveNode("pdf.pw.owner", pluginapi.UINodeTextInput, pluginapi.UITextInputProps{
					Placeholder: u.t("pdf.pw_owner_ph", "Owner password (optional)"),
					Value:       u.encOwnerPW,
					Password:    true,
				}),
				liveNode("pdf.pw.allow_print", pluginapi.UINodeToggle, pluginapi.UIToggleProps{
					Label:    u.t("pdf.pw_allow_print", "Allow printing"),
					Checked:  u.encAllowPrint,
					Disabled: u.running,
				}),
				liveNode("pdf.pw.allow_modify", pluginapi.UINodeToggle, pluginapi.UIToggleProps{
					Label:    u.t("pdf.pw_allow_modify", "Allow editing"),
					Checked:  u.encAllowModify,
					Disabled: u.running,
				}),
				liveNode("pdf.pw.allow_extract", pluginapi.UINodeToggle, pluginapi.UIToggleProps{
					Label:    u.t("pdf.pw_allow_extract", "Allow copy & text extraction"),
					Checked:  u.encAllowExtract,
					Disabled: u.running,
				}),
			)
		}

	case "watermark":
		nodes = append(nodes, liveNode("pdf.wm.mode", pluginapi.UINodeTabs, pluginapi.UITabsProps{
			Active:  u.wmMode,
			Compact: true,
			Tabs: []pluginapi.SurfaceOption{
				{Value: "watermark", Label: u.t("pdf.wm_mode_text", "Watermark")},
				{Value: "bates", Label: u.t("pdf.wm_mode_bates", "Bates Numbering")},
			},
		}))
		if u.wmMode == "bates" {
			nodes = append(nodes,
				liveNode("pdf.bates.prefix", pluginapi.UINodeTextInput, pluginapi.UITextInputProps{
					Placeholder: u.t("pdf.bates_prefix_ph", "Prefix (e.g., DOC-)"),
					Value:       u.batesPrefix,
				}),
				liveNode("pdf.bates.row", pluginapi.UINodeRow, pluginapi.UIContainerProps{
					Gap: 6,
				},
					liveNode("pdf.bates.start", pluginapi.UINodeTextInput, pluginapi.UITextInputProps{
						Placeholder: "1",
						Value:       u.batesStart,
						Grow:        true,
					}),
					liveNode("pdf.bates.digits", pluginapi.UINodeTextInput, pluginapi.UITextInputProps{
						Placeholder: "6",
						Value:       u.batesDigits,
						Grow:        true,
					}),
				),
			)
		} else {
			nodes = append(nodes,
				liveNode("pdf.wm.text", pluginapi.UINodeTextInput, pluginapi.UITextInputProps{
					Placeholder: u.t("pdf.wm_text_ph", "Watermark text (e.g., CONFIDENTIAL)"),
					Value:       u.wmText,
				}),
				liveNode("pdf.wm.opacity", pluginapi.UINodeSlider, pluginapi.UISliderProps{
					Label:       u.t("pdfsign.opacity", "Opacity"),
					Min:         0.10,
					Max:         1.00,
					Step:        0.05,
					Value:       u.wmOpacity,
					ValueScale:  100,
					ValueSuffix: "%",
				}),
				liveNode("pdf.wm.rotation", pluginapi.UINodeSlider, pluginapi.UISliderProps{
					Label:       u.t("pdf.wm_rotation", "Rotation"),
					Min:         -90,
					Max:         90,
					Step:        15,
					Value:       u.wmRotation,
					ValueSuffix: "°",
				}),
				liveNode("pdf.wm.ontop", pluginapi.UINodeToggle, pluginapi.UIToggleProps{
					Label:    u.t("pdf.wm_ontop", "Stamp on top of page content"),
					Checked:  u.wmOnTop,
					Disabled: u.running,
				}),
			)
		}

	case "redact":
		nodes = append(nodes,
			statusBox("pdf.redact.warn", "danger", u.t("pdf.redact_warn_hdr", "PERMANENT"), u.t("pdf.redact_warn_desc", "Affected pages are irreversibly rasterized with solid black boxes. Unredacted pages remain vector.")),
			liveNode("pdf.redact.label", pluginapi.UINodeTextInput, pluginapi.UITextInputProps{
				Placeholder: u.t("pdf.redact_label_ph", "Optional label (e.g., REDACTED)"),
				Value:       u.redactLabel,
			}),
			liveNode("pdf.redact.row", pluginapi.UINodeRow, pluginapi.UIContainerProps{
				Gap:   6,
				Align: "center",
			},
				liveNode("pdf.redact.add_box", pluginapi.UINodeButton, pluginapi.UIButtonProps{
					Label:    u.t("pdf.redact_add_box", "Add Box (Current Page)"),
					Variant:  "secondary",
					Height:   36,
					Grow:     true,
					Disabled: u.running || u.protectFile == nil,
				}),
				liveNode("pdf.redact.clear_boxes", pluginapi.UINodeButton, pluginapi.UIButtonProps{
					Label:    u.t("pdf.btn_clear", "Clear"),
					Variant:  "ghost",
					Height:   36,
					Disabled: u.running || len(u.redactBoxes) == 0,
				}),
			),
		)
		for i, b := range u.redactBoxes {
			id := fmt.Sprintf("pdf.redact.box.%d", i)
			nodes = append(nodes, liveNode(id, pluginapi.UINodeRow, pluginapi.UIContainerProps{
				Gap:         6,
				Align:       "center",
				Padding:     4,
				Surface:     "paper",
				BorderSides: [4]int{0, 0, 1, 0},
				BorderToken: "quiet",
			},
				liveNode(id+".lbl", pluginapi.UINodeText, pluginapi.UITextProps{
					Text:        fmt.Sprintf("p.%d · %.0fx%.0f pt (%s)", b.Page, b.W, b.H, safeUIText(b.Label, 16)),
					FontSize:    12,
					TabularNums: true,
					Grow:        true,
				}),
				liveNode(id+".rm", pluginapi.UINodeButton, pluginapi.UIButtonProps{
					Label:    u.t("pdfsign.delete", "Delete"),
					Icon:     "close",
					IconOnly: true,
					Variant:  "ghost",
					Width:    36,
					Height:   36,
					Disabled: u.running,
				}),
			))
		}

	case "forms":
		nodes = append(nodes,
			liveNode("pdf.forms.inspect", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:    u.t("pdf.forms_inspect", "Inspect Form Fields"),
				Variant:  "secondary",
				Height:   36,
				Disabled: u.running || u.protectFile == nil,
			}),
			liveNode("pdf.forms.raster", pluginapi.UINodeToggle, pluginapi.UIToggleProps{
				Label:    u.t("pdf.forms_raster", "Raster flatten all pages (150 DPI)"),
				Checked:  u.flattenRaster,
				Disabled: u.running,
			}),
		)
		for i, fld := range u.formFields {
			if i >= 20 {
				break
			}
			key := fld.ID
			if key == "" {
				key = fld.Name
			}
			val := u.formValues[key]
			if val == "" {
				val = fld.Value
			}
			nodes = append(nodes, liveNode(fmt.Sprintf("pdf.forms.field.%d", i), pluginapi.UINodeTextInput, pluginapi.UITextInputProps{
				Placeholder: safeUIText(fld.Name+" ("+fld.Type+")", 48),
				Value:       val,
				Disabled:    fld.Locked || u.running,
			}))
		}
	}

	nodes = append(nodes,
		liveNode("pdf.protect.outname", pluginapi.UINodeTextInput, pluginapi.UITextInputProps{
			Placeholder: "protected.pdf",
			Value:       u.protectOutputName,
		}),
		liveNode("pdf.preset.hdr", pluginapi.UINodeText, pluginapi.UITextProps{
			Text:       u.t("pdf.presets_hdr", "Saved Presets"),
			FontSize:   12,
			FontWeight: 700,
		}),
		liveNode("pdf.preset.save_row", pluginapi.UINodeRow, pluginapi.UIContainerProps{
			Gap:   6,
			Align: "center",
		},
			liveNode("pdf.preset.name", pluginapi.UINodeTextInput, pluginapi.UITextInputProps{
				Placeholder: u.t("pdf.preset_name_ph", "Preset name..."),
				Value:       u.presetNameInput,
				Grow:        true,
			}),
			liveNode("pdf.preset.save", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:    u.t("pdfsign.btn_save_rename", "Save"),
				Variant:  "secondary",
				Height:   36,
				Disabled: u.running || u.presets == nil,
			}),
		),
	)
	if u.presets != nil {
		for _, p := range u.presets.List(u.protectSubMode) {
			pid := safeNodeSuffix(p.ID)
			nodes = append(nodes, liveNode("pdf.preset.row."+pid, pluginapi.UINodeRow, pluginapi.UIContainerProps{
				Gap:   4,
				Align: "center",
			},
				liveNode("pdf.preset.use."+pid, pluginapi.UINodeButton, pluginapi.UIButtonProps{
					Label:   safeUIText(p.Name, 36),
					Variant: "secondary",
					Height:  36,
					Grow:    true,
				}),
				liveNode("pdf.preset.del."+pid, pluginapi.UINodeButton, pluginapi.UIButtonProps{
					Label:    u.t("pdfsign.delete", "Delete"),
					Icon:     "close",
					IconOnly: true,
					Variant:  "ghost",
					Width:    36,
					Height:   36,
				}),
			))
		}
	}
	return nodes
}

func safeNodeSuffix(s string) string {
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	if b.Len() == 0 {
		return "item"
	}
	return b.String()
}

func (u *LiveUI) handleProtectEventLocked(ctx context.Context, ev pluginapi.UIEvent, session *pluginapi.UISession) bool {
	if ev.Node == "pdf.protect.subtabs" && ev.Kind == pluginapi.UIEventSelect && ev.Value != "" {
		u.protectSubMode = ev.Value
		u.inlineError = ""
		u.clearResultLocked()
		return true
	}
	if (ev.Node == "pdf.protect.pick" || ev.Node == "pdf.protect.pick_top" || ev.Node == "pdf.protect.empty_pick") && ev.Kind == pluginapi.UIEventChange && ev.Value != "" && !u.running {
		paths := splitPickedPaths(ev.Value)
		if len(paths) > 0 {
			u.inlineError = ""
			u.clearResultLocked()
			u.formFields = nil
			u.formValues = make(map[string]string)
			u.redactBoxes = nil
			u.stageFilesLocked(ctx, "protect", paths[:1], false, session)
		}
		return true
	}
	if ev.Node == "pdf.protect.outname" && ev.Kind == pluginapi.UIEventChange {
		u.protectOutputName = ev.Value
		return false
	}

	switch ev.Node {
	case "pdf.opt.scrub_meta":
		if ev.Kind == pluginapi.UIEventChange {
			u.optScrubMeta = strings.EqualFold(strings.TrimSpace(ev.Value), "true")
			return true
		}
	case "pdf.opt.scrub_annots":
		if ev.Kind == pluginapi.UIEventChange {
			u.optScrubAnnots = strings.EqualFold(strings.TrimSpace(ev.Value), "true")
			return true
		}
	case "pdf.opt.scrub_attach":
		if ev.Kind == pluginapi.UIEventChange {
			u.optScrubAttach = strings.EqualFold(strings.TrimSpace(ev.Value), "true")
			return true
		}
	case "pdf.opt.scrub_bookmarks":
		if ev.Kind == pluginapi.UIEventChange {
			u.optScrubBookmarks = strings.EqualFold(strings.TrimSpace(ev.Value), "true")
			return true
		}
	case "pdf.pw.mode":
		if ev.Kind == pluginapi.UIEventSelect && ev.Value != "" {
			u.encMode = ev.Value
			return true
		}
	case "pdf.pw.user":
		if ev.Kind == pluginapi.UIEventChange {
			u.encUserPW = ev.Value
			return false
		}
	case "pdf.pw.owner":
		if ev.Kind == pluginapi.UIEventChange {
			u.encOwnerPW = ev.Value
			return false
		}
	case "pdf.pw.allow_print":
		if ev.Kind == pluginapi.UIEventChange {
			u.encAllowPrint = strings.EqualFold(strings.TrimSpace(ev.Value), "true")
			return true
		}
	case "pdf.pw.allow_modify":
		if ev.Kind == pluginapi.UIEventChange {
			u.encAllowModify = strings.EqualFold(strings.TrimSpace(ev.Value), "true")
			return true
		}
	case "pdf.pw.allow_extract":
		if ev.Kind == pluginapi.UIEventChange {
			u.encAllowExtract = strings.EqualFold(strings.TrimSpace(ev.Value), "true")
			return true
		}
	case "pdf.wm.mode":
		if ev.Kind == pluginapi.UIEventSelect && ev.Value != "" {
			u.wmMode = ev.Value
			return true
		}
	case "pdf.wm.text":
		if ev.Kind == pluginapi.UIEventChange {
			u.wmText = ev.Value
			return false
		}
	case "pdf.wm.opacity":
		if ev.Kind == pluginapi.UIEventChange {
			if v, err := strconv.ParseFloat(strings.TrimSpace(ev.Value), 64); err == nil {
				u.wmOpacity = v
			}
			return true
		}
	case "pdf.wm.rotation":
		if ev.Kind == pluginapi.UIEventChange {
			if v, err := strconv.ParseFloat(strings.TrimSpace(ev.Value), 64); err == nil {
				u.wmRotation = v
			}
			return true
		}
	case "pdf.wm.ontop":
		if ev.Kind == pluginapi.UIEventChange {
			u.wmOnTop = strings.EqualFold(strings.TrimSpace(ev.Value), "true")
			return true
		}
	case "pdf.bates.prefix":
		if ev.Kind == pluginapi.UIEventChange {
			u.batesPrefix = ev.Value
			return false
		}
	case "pdf.bates.start":
		if ev.Kind == pluginapi.UIEventChange {
			u.batesStart = ev.Value
			return false
		}
	case "pdf.bates.digits":
		if ev.Kind == pluginapi.UIEventChange {
			u.batesDigits = ev.Value
			return false
		}
	case "pdf.redact.label":
		if ev.Kind == pluginapi.UIEventChange {
			u.redactLabel = ev.Value
			return false
		}
	case "pdf.redact.add_box":
		if ev.Kind == pluginapi.UIEventClick && u.protectFile != nil && !u.running {
			u.pushUndoLocked()
			pg := max(1, u.currentPage)
			offset := float64(len(u.redactBoxes)%5) * 24
			u.redactBoxes = append(u.redactBoxes, pdfeng.RedactionBox{
				Page:  pg,
				X:     72,
				Y:     120 + offset,
				W:     240,
				H:     32,
				Label: u.redactLabel,
			})
			return true
		}
	case "pdf.redact.clear_boxes":
		if ev.Kind == pluginapi.UIEventClick && len(u.redactBoxes) > 0 && !u.running {
			u.pushUndoLocked()
			u.redactBoxes = nil
			return true
		}
	case "pdf.forms.raster":
		if ev.Kind == pluginapi.UIEventChange {
			u.flattenRaster = strings.EqualFold(strings.TrimSpace(ev.Value), "true")
			return true
		}
	case "pdf.forms.inspect":
		if ev.Kind == pluginapi.UIEventClick && u.protectFile != nil && !u.running {
			fields, err := pdfeng.ListFormFields(ctx, u.protectFile.Path)
			if err != nil {
				u.inlineError = u.mapPDFErrorLocked(err)
			} else {
				u.formFields = fields
				u.inlineError = ""
				if len(fields) == 0 {
					u.resultMsg = u.t("pdf.forms_none", "No interactive AcroForm fields found; Flatten is still available.")
				}
			}
			return true
		}
	case "pdf.preset.name":
		if ev.Kind == pluginapi.UIEventChange {
			u.presetNameInput = ev.Value
			return false
		}
	case "pdf.preset.save":
		if ev.Kind == pluginapi.UIEventClick && u.presets != nil {
			params := u.captureProtectPresetParamsLocked()
			if _, err := u.presets.Save(u.presetNameInput, u.protectSubMode, params); err != nil {
				u.inlineError = u.mapPDFErrorLocked(err)
			} else {
				u.presetNameInput = ""
			}
			return true
		}
	}

	if ev.Kind == pluginapi.UIEventClick && strings.HasPrefix(ev.Node, "pdf.redact.box.") && !u.running {
		rest := strings.TrimPrefix(ev.Node, "pdf.redact.box.")
		parts := strings.SplitN(rest, ".", 2)
		if len(parts) == 2 && parts[1] == "rm" {
			if idx, err := strconv.Atoi(parts[0]); err == nil && idx >= 0 && idx < len(u.redactBoxes) {
				u.pushUndoLocked()
				u.redactBoxes = append(u.redactBoxes[:idx], u.redactBoxes[idx+1:]...)
				return true
			}
		}
	}
	if ev.Kind == pluginapi.UIEventChange && strings.HasPrefix(ev.Node, "pdf.forms.field.") {
		if idx, err := strconv.Atoi(strings.TrimPrefix(ev.Node, "pdf.forms.field.")); err == nil && idx >= 0 && idx < len(u.formFields) {
			key := u.formFields[idx].ID
			if key == "" {
				key = u.formFields[idx].Name
			}
			if u.formValues == nil {
				u.formValues = make(map[string]string)
			}
			u.formValues[key] = ev.Value
			return false
		}
	}
	if ev.Kind == pluginapi.UIEventClick && u.presets != nil {
		if strings.HasPrefix(ev.Node, "pdf.preset.use.") {
			tok := strings.TrimPrefix(ev.Node, "pdf.preset.use.")
			for _, p := range u.presets.List(u.protectSubMode) {
				if safeNodeSuffix(p.ID) == tok {
					u.applyProtectPresetParamsLocked(p.Params)
					return true
				}
			}
		} else if strings.HasPrefix(ev.Node, "pdf.preset.del.") {
			tok := strings.TrimPrefix(ev.Node, "pdf.preset.del.")
			for _, p := range u.presets.List(u.protectSubMode) {
				if safeNodeSuffix(p.ID) == tok {
					_ = u.presets.Delete(p.ID)
					return true
				}
			}
		}
	}
	return false
}

func (u *LiveUI) captureProtectPresetParamsLocked() map[string]string {
	switch u.protectSubMode {
	case "optimize":
		return map[string]string{
			"meta":      strconv.FormatBool(u.optScrubMeta),
			"annots":    strconv.FormatBool(u.optScrubAnnots),
			"attach":    strconv.FormatBool(u.optScrubAttach),
			"bookmarks": strconv.FormatBool(u.optScrubBookmarks),
		}
	case "watermark":
		return map[string]string{
			"mode":     u.wmMode,
			"text":     u.wmText,
			"opacity":  fmt.Sprintf("%.2f", u.wmOpacity),
			"rotation": fmt.Sprintf("%.1f", u.wmRotation),
			"ontop":    strconv.FormatBool(u.wmOnTop),
			"prefix":   u.batesPrefix,
			"start":    u.batesStart,
			"digits":   u.batesDigits,
		}
	default:
		return map[string]string{"out": u.protectOutputName}
	}
}

func (u *LiveUI) applyProtectPresetParamsLocked(params map[string]string) {
	if params == nil {
		return
	}
	switch u.protectSubMode {
	case "optimize":
		u.optScrubMeta = params["meta"] == "true"
		u.optScrubAnnots = params["annots"] == "true"
		u.optScrubAttach = params["attach"] == "true"
		u.optScrubBookmarks = params["bookmarks"] == "true"
	case "watermark":
		if m := params["mode"]; m != "" {
			u.wmMode = m
		}
		if t, ok := params["text"]; ok {
			u.wmText = t
		}
		if v, err := strconv.ParseFloat(params["opacity"], 64); err == nil {
			u.wmOpacity = v
		}
		if v, err := strconv.ParseFloat(params["rotation"], 64); err == nil {
			u.wmRotation = v
		}
		if v, ok := params["ontop"]; ok {
			u.wmOnTop = v == "true"
		}
		if v, ok := params["prefix"]; ok {
			u.batesPrefix = v
		}
		if v, ok := params["start"]; ok {
			u.batesStart = v
		}
		if v, ok := params["digits"]; ok {
			u.batesDigits = v
		}
	}
}
