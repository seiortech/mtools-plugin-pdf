package pdf

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	pdfeng "github.com/seiortech/mtools-plugin-pdf/internal/pdf"
	"github.com/seiortech/mtools-sdk/pluginapi"
)

func (u *LiveUI) initOrganizeOpsLocked(pageCount int) {
	u.organizeOps = make([]pdfeng.PageOrganizeOp, 0, pageCount)
	for p := 1; p <= pageCount; p++ {
		u.organizeOps = append(u.organizeOps, pdfeng.PageOrganizeOp{SourcePage: p})
	}
	u.organizeListPage = 0
}

func (u *LiveUI) buildOrganizeSidebarLocked() []pluginapi.UINode {
	var nodes []pluginapi.UINode
	nodes = append(nodes, liveNode("pdf.organize.pick", pluginapi.UINodeButton, pluginapi.UIButtonProps{
		Label:    u.t("pdf.organize_choose", "Choose PDF to Organize..."),
		Icon:     "file-text",
		Variant:  "secondary",
		Height:   40,
		Disabled: u.running,
		PickFile: &pluginapi.UIFilePickerProps{
			Label:      u.t("pdf.organize_choose", "Choose PDF to Organize..."),
			Mode:       "open",
			Extensions: []string{"pdf"},
		},
	}))

	if u.organizeFile == nil {
		nodes = append(nodes, liveNode("pdf.organize.hint", pluginapi.UINodeText, pluginapi.UITextProps{
			Text:     u.t("pdf.organize_hint", "Load a PDF to reorder, rotate, duplicate, delete, or insert blank pages."),
			Variant:  "muted",
			FontSize: 12,
		}))
		return nodes
	}

	nodes = append(nodes, liveNode("pdf.organize.file_row", pluginapi.UINodeRow, pluginapi.UIContainerProps{
		Gap:   6,
		Align: "center",
	},
		liveNode("pdf.organize.file_lbl", pluginapi.UINodeText, pluginapi.UITextProps{
			Text:        fmt.Sprintf("%s (%d -> %d)", safeUIText(u.organizeFile.Name, 40), u.organizeFile.PageCount, len(u.organizeOps)),
			FontSize:    12,
			FontWeight:  600,
			TabularNums: true,
			Grow:        true,
		}),
		liveNode("pdf.organize.reset", pluginapi.UINodeButton, pluginapi.UIButtonProps{
			Label:    u.t("pdf.organize_reset", "Reset"),
			Variant:  "secondary",
			Height:   36,
			Disabled: u.running,
		}),
		liveNode("pdf.organize.clear", pluginapi.UINodeButton, pluginapi.UIButtonProps{
			Label:    u.t("pdf.btn_clear", "Clear"),
			Variant:  "ghost",
			Height:   36,
			Disabled: u.running,
		}),
	))

	total := len(u.organizeOps)
	start := u.organizeListPage * fileListPageSize
	if start >= total && total > 0 {
		u.organizeListPage = (total - 1) / fileListPageSize
		start = u.organizeListPage * fileListPageSize
	}
	end := min(total, start+fileListPageSize)
	for i := start; i < end; i++ {
		op := u.organizeOps[i]
		prefix := fmt.Sprintf("pdf.organize.item.%d", i)
		title := fmt.Sprintf(u.t("pdf.organize_page_fmt", "Page %d"), op.SourcePage)
		if op.Blank {
			title = u.t("pdf.organize_blank_page", "Blank Page")
		}
		if op.RotateDeg != 0 {
			title += fmt.Sprintf(" (%d°)", op.RotateDeg)
		}
		nodes = append(nodes, liveNode(prefix, pluginapi.UINodeRow, pluginapi.UIContainerProps{
			Gap:         4,
			Align:       "center",
			Padding:     6,
			Surface:     "paper",
			BorderSides: [4]int{0, 0, 1, 0},
			BorderToken: "quiet",
			DropTarget:  !u.running,
			DropEdge:    !u.running,
		},
			liveNode(prefix+".grip", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:       u.t("pdf.drag_reorder", "Drag to reorder"),
				Icon:        "grip",
				IconOnly:    true,
				Variant:     "ghost",
				Width:       36,
				Height:      36,
				Disabled:    u.running,
				DragPayload: fmt.Sprintf("org:%d", i),
			}),
			liveNode(prefix+".lbl", pluginapi.UINodeText, pluginapi.UITextProps{
				Text:        fmt.Sprintf("%d. %s", i+1, title),
				FontSize:    12,
				TabularNums: true,
				Grow:        true,
			}),
			liveNode(prefix+".rotl", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:    "-90°",
				Variant:  "ghost",
				Height:   36,
				Disabled: u.running || op.Blank,
			}),
			liveNode(prefix+".rotr", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:    "+90°",
				Variant:  "ghost",
				Height:   36,
				Disabled: u.running || op.Blank,
			}),
			liveNode(prefix+".dup", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:    u.t("pdf.organize_dup", "Dup"),
				Variant:  "ghost",
				Height:   36,
				Disabled: u.running,
			}),
			liveNode(prefix+".blank", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:    u.t("pdf.organize_blank_btn", "+Blank"),
				Variant:  "ghost",
				Height:   36,
				Disabled: u.running,
			}),
			liveNode(prefix+".rm", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:    u.t("pdfsign.delete", "Delete"),
				Icon:     "close",
				IconOnly: true,
				Variant:  "ghost",
				Width:    36,
				Height:   36,
				Disabled: u.running || len(u.organizeOps) <= 1,
			}),
		))
	}

	if total > fileListPageSize {
		nodes = append(nodes, liveNode("pdf.organize.pager", pluginapi.UINodeRow, pluginapi.UIContainerProps{
			Gap:     6,
			Justify: "between",
			Align:   "center",
		},
			liveNode("pdf.organize.prev_page", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:    u.t("pdfsign.prev_page", "Prev Page"),
				Variant:  "secondary",
				Height:   36,
				Disabled: u.organizeListPage <= 0,
			}),
			liveNode("pdf.organize.next_page", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:    u.t("pdfsign.next_page", "Next Page"),
				Variant:  "secondary",
				Height:   36,
				Disabled: end >= total,
			}),
		))
	}

	nodes = append(nodes, liveNode("pdf.organize.outname", pluginapi.UINodeTextInput, pluginapi.UITextInputProps{
		Placeholder: "organized.pdf",
		Value:       u.organizeOutputName,
	}))
	return nodes
}

func (u *LiveUI) handleOrganizeEventLocked(ctx context.Context, ev pluginapi.UIEvent, session *pluginapi.UISession) bool {
	if (ev.Node == "pdf.organize.pick" || ev.Node == "pdf.organize.pick_top" || ev.Node == "pdf.organize.empty_pick") && ev.Kind == pluginapi.UIEventChange && ev.Value != "" && !u.running {
		paths := splitPickedPaths(ev.Value)
		if len(paths) > 0 {
			u.inlineError = ""
			u.clearResultLocked()
			u.stageFilesLocked(ctx, "organize", paths[:1], false, session)
		}
		return true
	}
	if ev.Node == "pdf.organize.outname" && ev.Kind == pluginapi.UIEventChange && !u.running {
		u.organizeOutputName = ev.Value
		return false
	}
	if ev.Node == "pdf.organize.prev_page" && ev.Kind == pluginapi.UIEventClick && u.organizeListPage > 0 {
		u.organizeListPage--
		return true
	}
	if ev.Node == "pdf.organize.next_page" && ev.Kind == pluginapi.UIEventClick && (u.organizeListPage+1)*fileListPageSize < len(u.organizeOps) {
		u.organizeListPage++
		return true
	}
	if ev.Node == "pdf.organize.reset" && ev.Kind == pluginapi.UIEventClick && !u.running && u.organizeFile != nil {
		u.pushUndoLocked()
		u.initOrganizeOpsLocked(u.organizeFile.PageCount)
		return true
	}
	if ev.Node == "pdf.organize.clear" && ev.Kind == pluginapi.UIEventClick && !u.running {
		u.pushUndoLocked()
		u.organizeFile = nil
		u.organizeOps = nil
		u.organizeListPage = 0
		u.rebuildPreviewLocked(session, true)
		return true
	}
	if ev.Kind == pluginapi.UIEventDrop && strings.HasPrefix(ev.Node, "pdf.organize.item.") && !u.running {
		dstIdx, err := strconv.Atoi(strings.TrimPrefix(ev.Node, "pdf.organize.item."))
		if err != nil || dstIdx < 0 || dstIdx >= len(u.organizeOps) {
			return false
		}
		payload := strings.SplitN(ev.Value, "|", 2)[0]
		if !strings.HasPrefix(payload, "org:") {
			return false
		}
		srcIdx, err := strconv.Atoi(strings.TrimPrefix(payload, "org:"))
		if err != nil || srcIdx < 0 || srcIdx >= len(u.organizeOps) || srcIdx == dstIdx {
			return false
		}
		u.pushUndoLocked()
		it := u.organizeOps[srcIdx]
		if srcIdx < dstIdx {
			copy(u.organizeOps[srcIdx:dstIdx], u.organizeOps[srcIdx+1:dstIdx+1])
		} else {
			copy(u.organizeOps[dstIdx+1:srcIdx+1], u.organizeOps[dstIdx:srcIdx])
		}
		u.organizeOps[dstIdx] = it
		return true
	}
	if ev.Kind == pluginapi.UIEventClick && strings.HasPrefix(ev.Node, "pdf.organize.item.") && !u.running {
		rest := strings.TrimPrefix(ev.Node, "pdf.organize.item.")
		parts := strings.SplitN(rest, ".", 2)
		if len(parts) != 2 {
			return false
		}
		idx, err := strconv.Atoi(parts[0])
		if err != nil || idx < 0 || idx >= len(u.organizeOps) {
			return false
		}
		u.pushUndoLocked()
		switch parts[1] {
		case "rotl":
			u.organizeOps[idx].RotateDeg = (u.organizeOps[idx].RotateDeg + 270) % 360
			return true
		case "rotr":
			u.organizeOps[idx].RotateDeg = (u.organizeOps[idx].RotateDeg + 90) % 360
			return true
		case "dup":
			clone := u.organizeOps[idx]
			u.organizeOps = append(u.organizeOps[:idx+1], append([]pdfeng.PageOrganizeOp{clone}, u.organizeOps[idx+1:]...)...)
			return true
		case "blank":
			u.organizeOps = append(u.organizeOps[:idx+1], append([]pdfeng.PageOrganizeOp{{Blank: true}}, u.organizeOps[idx+1:]...)...)
			return true
		case "rm":
			if len(u.organizeOps) > 1 {
				u.organizeOps = append(u.organizeOps[:idx], u.organizeOps[idx+1:]...)
				return true
			}
		}
	}
	return false
}
