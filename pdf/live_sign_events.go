package pdf

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	pdfeng "github.com/seiortech/mtools-plugin-pdf/internal/pdf"
	"github.com/seiortech/mtools-sdk/pluginapi"
)

func (u *LiveUI) handleSignShortcutLocked(spec string, session *pluginapi.UISession) bool {
	if u.studio.open {
		switch strings.ToLower(strings.TrimSpace(spec)) {
		case "escape":
			u.closeStudioLocked(session)
			return true
		case "mod+z", "cmd+z", "ctrl+z":
			return u.handleStudioClickLocked("pdf.studio.undo", session)
		case "mod+shift+z", "cmd+shift+z", "ctrl+shift+z", "ctrl+y", "cmd+y":
			return u.handleStudioClickLocked("pdf.studio.redo", session)
		}
		return false
	}
	switch strings.ToLower(strings.TrimSpace(spec)) {
	case "escape":
		if u.activeSignID != "" {
			u.activeSignID = ""
			return true
		}
	case "l", "mod+l", "cmd+l", "ctrl+l":
		if !u.signExporting && u.signFile != nil {
			u.lockAspect = !u.lockAspect
			return true
		}
	case "delete", "backspace":
		if !u.signExporting && u.activeSignID != "" {
			return u.deleteActivePlacementLocked(session)
		}
	case "mod+d", "ctrl+d", "cmd+d":
		if !u.signExporting && u.activeSignID != "" {
			return u.duplicateActivePlacementLocked(session)
		}
	case "[":
		if !u.signExporting && u.activeSignID != "" {
			return u.rotateActivePlacementLocked(-15, session)
		}
	case "]":
		if !u.signExporting && u.activeSignID != "" {
			return u.rotateActivePlacementLocked(15, session)
		}
	case "arrowleft":
		if !u.signExporting && u.activeSignID != "" {
			return u.nudgeActivePlacementLocked(-1, 0)
		}
	case "arrowright":
		if !u.signExporting && u.activeSignID != "" {
			return u.nudgeActivePlacementLocked(1, 0)
		}
	case "arrowup":
		if !u.signExporting && u.activeSignID != "" {
			return u.nudgeActivePlacementLocked(0, -1)
		}
	case "arrowdown":
		if !u.signExporting && u.activeSignID != "" {
			return u.nudgeActivePlacementLocked(0, 1)
		}
	case "shift+arrowleft":
		if !u.signExporting && u.activeSignID != "" {
			return u.nudgeActivePlacementLocked(-10, 0)
		}
	case "shift+arrowright":
		if !u.signExporting && u.activeSignID != "" {
			return u.nudgeActivePlacementLocked(10, 0)
		}
	case "shift+arrowup":
		if !u.signExporting && u.activeSignID != "" {
			return u.nudgeActivePlacementLocked(0, -10)
		}
	case "shift+arrowdown":
		if !u.signExporting && u.activeSignID != "" {
			return u.nudgeActivePlacementLocked(0, 10)
		}
	}
	return false
}

func (u *LiveUI) handleSignOrStudioEventLocked(ctx context.Context, ev pluginapi.UIEvent, session *pluginapi.UISession) bool {
	switch ev.Kind {
	case pluginapi.UIEventResize:
		if u.signExporting {
			return false
		}
		if strings.HasPrefix(ev.Node, "pdf.sign.placed_") {
			sigID := strings.TrimPrefix(ev.Node, "pdf.sign.placed_")
			x, y, w, h, ok := parseResizeRect(ev.Value)
			if !ok {
				return false
			}
			return u.resizePlacementLocked(sigID, x, y, w, h)
		}

	case pluginapi.UIEventDragEnd:
		if u.signExporting {
			return false
		}
		if strings.HasPrefix(ev.Node, "pdf.sign.placed_") {
			sigID := strings.TrimPrefix(ev.Node, "pdf.sign.placed_")
			x, y, ok := parseDragCoords(ev.Value)
			if !ok {
				return false
			}
			return u.movePlacementLocked(sigID, x, y)
		}

	case pluginapi.UIEventDrop:
		if u.signExporting {
			return false
		}
		if strings.HasPrefix(ev.Node, "page_") {
			pageNum, err := strconv.Atoi(strings.TrimPrefix(ev.Node, "page_"))
			if err != nil {
				return false
			}
			return u.handleVaultDropLocked(pageNum, ev.Value, session)
		}

	case pluginapi.UIEventStroke:
		if ev.Node == "pdf.studio.draw_canvas" {
			pts := parseStrokePoints(ev.Value)
			if len(pts) > 0 {
				if u.studio.canvasW > 0 && u.studio.canvasW != studioCanvasW {
					sx := float64(studioCanvasW) / float64(u.studio.canvasW)
					sy := sx
					if u.studio.canvasH > 0 {
						sy = float64(studioCanvasH) / float64(u.studio.canvasH)
					}
					for i := range pts {
						pts[i].X *= sx
						pts[i].Y *= sy
					}
				}
				col := studioInkRGBA(u.studio.inkIdx)
				w := u.studio.penWidth
				if u.studio.eraser {
					w = 14.0
				}
				stroke := pdfeng.Stroke{
					Points: pts,
					Width:  w,
					Color:  col,
					Eraser: u.studio.eraser,
				}
				u.studio.strokes = append(u.studio.strokes, stroke)
				u.studio.redoStrokes = nil
				u.appendDrawStrokePreviewLocked(stroke, session)
				return true
			}
		}

	case pluginapi.UIEventFileDrop:
		if ev.Node == "pdf.sign.empty_open_pdf" {
			return u.handleFileDropLocked(ctx, ev.Value, session)
		}
		if ev.Node == "pdf.studio.photo_body" && u.studio.open {
			paths := splitPickedPaths(ev.Value)
			for _, p := range paths {
				ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(p), "."))
				if ext == "png" || ext == "jpg" || ext == "jpeg" || ext == "webp" {
					u.loadStudioPhotoAsyncLocked(p, session)
					return true
				}
			}
			return false
		}

	case pluginapi.UIEventChange:
		switch ev.Node {
		case "pdf.sign.open_pdf", "pdf.sign.empty_open_pdf":
			if ev.Value != "" && !u.signExporting {
				u.loadSignPDFAsyncLocked(ctx, ev.Value, session)
				return true
			}
		case "pdf.sign.finish_sign", "pdf.sign.finish_sign_top":
			if ev.Value != "" && !u.signExporting {
				u.startSignExportLocked(ev.Value, session)
				return true
			}
		case "pdf.studio.choose_photo":
			if ev.Value != "" {
				u.loadStudioPhotoAsyncLocked(ev.Value, session)
				return true
			}
		case "pdf.studio.threshold":
			if v, err := strconv.ParseFloat(strings.TrimSpace(ev.Value), 64); err == nil {
				if v < 0.2 {
					v = 0.2
				} else if v > 0.98 {
					v = 0.98
				}
				u.studio.threshold = v
				u.schedulePhotoPreviewLocked(session)
				return true
			}
		case "pdf.studio.contrast":
			if v, err := strconv.ParseFloat(strings.TrimSpace(ev.Value), 64); err == nil {
				if v < 1.0 {
					v = 1.0
				} else if v > 4.0 {
					v = 4.0
				}
				u.studio.contrast = v
				u.schedulePhotoPreviewLocked(session)
				return true
			}
		case "pdf.studio.pen_width":
			if v, err := strconv.ParseFloat(strings.TrimSpace(ev.Value), 64); err == nil {
				if v < 1.0 {
					v = 1.0
				} else if v > 10.0 {
					v = 10.0
				}
				u.studio.penWidth = v
				return true
			}
		case "pdf.studio.sig_name":
			u.studio.sigName = ev.Value
			return false
		case "pdf.sign.insp_opacity":
			if v, err := strconv.ParseFloat(strings.TrimSpace(ev.Value), 64); err == nil {
				return u.setActivePlacementOpacityLocked(v)
			}
		case "pdf.sign.vault_rename_input":
			u.vaultRenameInput = ev.Value
			return false
		}

	case pluginapi.UIEventSubmit:
		if ev.Node == "pdf.sign.vault_rename_input" && u.vaultRenameID != "" && u.vault != nil {
			if err := u.vault.Rename(u.vaultRenameID, u.vaultRenameInput); err != nil {
				u.signErrMsg = u.mapPDFErrorLocked(err)
			} else {
				u.syncVaultAssetsLocked(session)
			}
			u.vaultRenameID = ""
			u.vaultRenameInput = ""
			return true
		}

	case pluginapi.UIEventSelect:
		if ev.Node == "pdf.studio.tabs" {
			if ev.Value == "photo" {
				u.studio.mode = studioModePhoto
			} else {
				u.studio.mode = studioModeDraw
			}
			return true
		}

	case pluginapi.UIEventClose:
		if ev.Node == "pdf.studio.dlg" {
			u.closeStudioLocked(session)
			return true
		}

	case pluginapi.UIEventClick:
		if u.handleStudioClickLocked(ev.Node, session) {
			return true
		}
		switch ev.Node {
		case "pdf.sign.cancel_export", "pdf.sign.cancel_export_top":
			if u.signExporting && u.signExportCancel != nil {
				u.signExportCancel()
				u.signExportProgressMsg = u.t("pdf.canceling", "Canceling...")
				return true
			}
			return false
		case "pdf.sign.dismiss_err":
			u.signErrMsg = ""
			return true
		case "pdf.sign.dismiss_export":
			u.signExportDone = false
			u.signExportErr = ""
			u.signErrMsg = ""
			return true
		}
		if u.signExporting {
			return false
		}
		switch ev.Node {
		case "pdf.sign.use_last_pdf":
			if u.lastGeneratedPDF != "" {
				if _, err := os.Stat(u.lastGeneratedPDF); err != nil {
					u.lastGeneratedPDFExists = false
					u.signErrMsg = u.t("pdf.sign_open_failed", "Failed to open PDF or PDF has no pages.")
					return true
				}
				u.loadSignPDFAsyncLocked(ctx, u.lastGeneratedPDF, session)
				return true
			}
			return false
		case "pdf.viewport":
			if u.activeTab == "sign" && u.activeSignID != "" {
				u.activeSignID = ""
				return true
			}
			return false
		case "pdf.sign.add_sig_top", "pdf.sign.vault_draw_btn":
			u.openStudioLocked(studioModeDraw, session)
			return true
		case "pdf.sign.vault_photo_btn":
			u.openStudioLocked(studioModePhoto, session)
			return true
		case "pdf.sign.sel_lock", "pdf.sign.insp_pos_lock":
			return u.toggleActivePlacementLockLocked()
		case "pdf.sign.insp_lock":
			u.lockAspect = !u.lockAspect
			return true
		case "pdf.sign.sel_rot_left", "pdf.sign.insp_rot_left":
			return u.rotateActivePlacementLocked(-90, session)
		case "pdf.sign.sel_rot_right", "pdf.sign.insp_rot_right":
			return u.rotateActivePlacementLocked(90, session)
		case "pdf.sign.sel_dup", "pdf.sign.insp_dup":
			return u.duplicateActivePlacementLocked(session)
		case "pdf.sign.insp_all_pages":
			return u.applyActivePlacementToAllPagesLocked(session)
		case "pdf.sign.sel_del", "pdf.sign.insp_del":
			return u.deleteActivePlacementLocked(session)
		case "pdf.sign.insp_ink_orig":
			return u.recolorActivePlacementLocked(pdfeng.InkOriginal, session)
		case "pdf.sign.insp_ink_black":
			return u.recolorActivePlacementLocked(pdfeng.InkBlack, session)
		case "pdf.sign.insp_ink_blue":
			return u.recolorActivePlacementLocked(pdfeng.InkBlue, session)
		case "pdf.sign.insp_ink_red":
			return u.recolorActivePlacementLocked(pdfeng.InkRed, session)
		case "pdf.sign.insp_crisp":
			return u.toggleActivePlacementCrispLocked(session)
		case "pdf.sign.insp_page_prev":
			return u.moveActivePlacementPageLocked(-1)
		case "pdf.sign.insp_page_next":
			return u.moveActivePlacementPageLocked(1)
		case "pdf.sign.vault_rename_save":
			if u.vaultRenameID != "" && u.vault != nil {
				if err := u.vault.Rename(u.vaultRenameID, u.vaultRenameInput); err != nil {
					u.signErrMsg = u.mapPDFErrorLocked(err)
				} else {
					u.syncVaultAssetsLocked(session)
				}
				u.vaultRenameID = ""
				u.vaultRenameInput = ""
				return true
			}
		case "pdf.sign.vault_rename_cancel":
			u.vaultRenameID = ""
			u.vaultRenameInput = ""
			return true
		}

		if strings.HasPrefix(ev.Node, "pdf.sign.placed_") {
			id := strings.TrimPrefix(ev.Node, "pdf.sign.placed_")
			u.activeSignID = id
			for _, pl := range u.placements {
				if pl.ID == id {
					u.currentPage = pl.Page
					break
				}
			}
			return true
		}
		if strings.HasPrefix(ev.Node, "pdf.sign.vault_use_") {
			tok := strings.TrimPrefix(ev.Node, "pdf.sign.vault_use_")
			id := u.resolveVaultTokenLocked(tok)
			return u.placeVaultItemCenteredLocked(id, u.currentPage, session)
		}
		if strings.HasPrefix(ev.Node, "pdf.sign.vault_rename_") {
			tok := strings.TrimPrefix(ev.Node, "pdf.sign.vault_rename_")
			id := u.resolveVaultTokenLocked(tok)
			if id != "" && u.vault != nil {
				u.vaultRenameID = id
				u.vaultRenameInput = ""
				for _, it := range u.vault.List() {
					if it.ID == id {
						u.vaultRenameInput = it.Name
						break
					}
				}
				return true
			}
		}
		if strings.HasPrefix(ev.Node, "pdf.sign.vault_del_") {
			tok := strings.TrimPrefix(ev.Node, "pdf.sign.vault_del_")
			id := u.resolveVaultTokenLocked(tok)
			if id != "" {
				u.vaultDeleteConfirmID = id
				return true
			}
		}
	}
	return false
}
