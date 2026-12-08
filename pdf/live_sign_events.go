package pdf

import (
	"context"
	"os"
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
		case "cmd+z", "ctrl+z":
			return u.handleStudioClickLocked("pdf.studio.undo", session)
		}
		return false
	}
	switch strings.ToLower(strings.TrimSpace(spec)) {
	case "escape":
		if u.activeSignID != "" {
			u.activeSignID = ""
			return true
		}
	case "l", "cmd+l", "ctrl+l":
		if !u.signExporting && u.signFile != nil {
			u.lockAspect = !u.lockAspect
			return true
		}
	case "delete", "backspace":
		if !u.signExporting && u.activeSignID != "" {
			return u.deleteActivePlacementLocked(session)
		}
	case "ctrl+d", "cmd+d":
		if !u.signExporting && u.activeSignID != "" {
			return u.duplicateActivePlacementLocked(session)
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
				u.appendDrawStrokePreviewLocked(stroke, session)
				return true
			}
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
		if strings.HasPrefix(ev.Node, "pdf.sign.vault_del_") {
			tok := strings.TrimPrefix(ev.Node, "pdf.sign.vault_del_")
			id := u.resolveVaultTokenLocked(tok)
			if u.vault != nil {
				if err := u.vault.Delete(id); err != nil {
					u.loggerLocked(session).Warn("failed to delete signature from vault", "err", pluginapi.RedactString(err.Error()))
				}
				u.syncVaultAssetsLocked(session)
				return true
			}
		}
	}
	return false
}
