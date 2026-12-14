package pdf

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	pdfeng "github.com/seiortech/mtools-plugin-pdf/internal/pdf"
	"github.com/seiortech/mtools-sdk/pluginapi"
)

func (u *LiveUI) buildCompareSidebarLocked() []pluginapi.UINode {
	var nodes []pluginapi.UINode
	labelA := u.t("pdf.compare_pick_a", "Choose Baseline PDF (A)...")
	if u.compareFileA != nil {
		labelA = "A: " + safeUIText(u.compareFileA.Name, 36)
	}
	labelB := u.t("pdf.compare_pick_b", "Choose Revised PDF (B)...")
	if u.compareFileB != nil {
		labelB = "B: " + safeUIText(u.compareFileB.Name, 36)
	}
	nodes = append(nodes,
		liveNode("pdf.compare.pick_a", pluginapi.UINodeButton, pluginapi.UIButtonProps{
			Label:    labelA,
			Icon:     "file-text",
			Variant:  "secondary",
			Height:   40,
			Disabled: u.compareBusy,
			PickFile: &pluginapi.UIFilePickerProps{
				Label:      u.t("pdf.compare_pick_a", "Choose Baseline PDF (A)..."),
				Mode:       "open",
				Extensions: []string{"pdf"},
			},
		}),
		liveNode("pdf.compare.pick_b", pluginapi.UINodeButton, pluginapi.UIButtonProps{
			Label:    labelB,
			Icon:     "file-text",
			Variant:  "secondary",
			Height:   40,
			Disabled: u.compareBusy,
			PickFile: &pluginapi.UIFilePickerProps{
				Label:      u.t("pdf.compare_pick_b", "Choose Revised PDF (B)..."),
				Mode:       "open",
				Extensions: []string{"pdf"},
			},
		}),
		liveNode("pdf.compare.nav", pluginapi.UINodeRow, pluginapi.UIContainerProps{
			Gap:   6,
			Align: "center",
		},
			liveNode("pdf.compare.prev", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:    u.t("pdfsign.prev_page", "Prev Page"),
				Variant:  "secondary",
				Height:   36,
				Disabled: u.compareBusy || u.comparePage <= 1,
			}),
			liveNode("pdf.compare.page_lbl", pluginapi.UINodeText, pluginapi.UITextProps{
				Text:        fmt.Sprintf(u.t("pdfsign.page_num", "Page %d"), max(1, u.comparePage)),
				FontSize:    12,
				TabularNums: true,
				Grow:        true,
			}),
			liveNode("pdf.compare.next", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:    u.t("pdfsign.next_page", "Next Page"),
				Variant:  "secondary",
				Height:   36,
				Disabled: u.compareBusy || (u.compareFileA == nil && u.compareFileB == nil),
			}),
		),
		liveNode("pdf.compare.run", pluginapi.UINodeButton, pluginapi.UIButtonProps{
			Label:    u.t("pdf.compare_run", "Compare Page"),
			Variant:  "primary",
			Height:   44,
			Disabled: u.compareBusy || u.compareFileA == nil || u.compareFileB == nil,
		}),
	)

	if u.compareErr != "" {
		nodes = append(nodes, statusBox("pdf.compare.err", "danger", u.t("pdf.status_error", "ERROR"), safeUIText(u.compareErr, 400)))
	}
	if u.compareResult != nil {
		msg := fmt.Sprintf(u.t("pdf.compare_stats_fmt", "Changed: %.2f%% (%d px). Red = added, Blue = removed."), u.compareResult.DiffPercent, u.compareResult.DiffPixels)
		if u.compareResult.PagesA != u.compareResult.PagesB {
			msg += fmt.Sprintf(" (A: %d pages, B: %d pages)", u.compareResult.PagesA, u.compareResult.PagesB)
		}
		nodes = append(nodes, statusBox("pdf.compare.stats", "accent", u.t("pdf.compare_diff_hdr", "DIFF"), msg))
	}
	return nodes
}

func (u *LiveUI) buildComparePreviewLocked() pluginapi.UINode {
	if u.compareAssetRef == "" || u.compareResult == nil {
		return liveNode("pdf.compare.empty_preview", pluginapi.UINodeColumn, pluginapi.UIContainerProps{
			Fill:    true,
			Grow:    true,
			Surface: "ground",
			Justify: "center",
			Align:   "center",
			Padding: 24,
		},
			liveNode("pdf.compare.empty_card", pluginapi.UINodeEmpty, pluginapi.UIEmptyProps{
				Title:       u.t("pdf.compare_empty_title", "Visual PDF Compare"),
				Subtitle:    u.t("pdf.compare_empty_desc", "Select Baseline (A) and Revised (B) PDFs in the panel, then click Compare Page."),
				Icon:        "file-text",
				IconSize:    36,
				Width:       u.responsiveEmptyWidthLocked(),
				BorderWidth: 3,
				Shadow:      [2]int{5, 5},
			}),
		)
	}
	cw := max(300, u.compareResult.Width)
	ch := max(300, u.compareResult.Height)
	if cw > 900 {
		ch = ch * 900 / cw
		cw = 900
	}
	return liveNode("pdf.compare.viewport", pluginapi.UINodeScroll, pluginapi.UIContainerProps{
		Fill:    true,
		Grow:    true,
		Surface: "ground",
		Padding: 20,
		Align:   "center",
	},
		liveNode("pdf.compare.canvas", pluginapi.UINodeCanvas, pluginapi.UICanvasProps{
			Width:       cw,
			Height:      ch,
			Surface:     "paper",
			BorderWidth: 2,
			Ops: []pluginapi.UICanvasOp{
				{Kind: "rect", Color: "#FFFFFF", X: 0, Y: 0, W: float64(cw), H: float64(ch)},
				{Kind: "image", Src: u.compareAssetRef, X: 0, Y: 0, W: float64(cw), H: float64(ch), Fit: "contain"},
			},
		}),
	)
}

func (u *LiveUI) handleCompareEventLocked(ctx context.Context, ev pluginapi.UIEvent, session *pluginapi.UISession) bool {
	switch ev.Node {
	case "pdf.compare.pick_a", "pdf.compare.pick_a_top":
		if ev.Kind == pluginapi.UIEventChange && ev.Value != "" && !u.compareBusy {
			paths := splitPickedPaths(ev.Value)
			if len(paths) > 0 {
				u.stageFilesLocked(ctx, "compare_a", paths[:1], false, session)
			}
			return true
		}
	case "pdf.compare.pick_b":
		if ev.Kind == pluginapi.UIEventChange && ev.Value != "" && !u.compareBusy {
			paths := splitPickedPaths(ev.Value)
			if len(paths) > 0 {
				u.stageFilesLocked(ctx, "compare_b", paths[:1], false, session)
			}
			return true
		}
	case "pdf.compare.prev":
		if ev.Kind == pluginapi.UIEventClick && u.comparePage > 1 && !u.compareBusy {
			u.comparePage--
			if u.compareFileA != nil && u.compareFileB != nil {
				u.startCompareLocked(session)
			}
			return true
		}
	case "pdf.compare.next":
		if ev.Kind == pluginapi.UIEventClick && !u.compareBusy {
			maxP := 1
			if u.compareFileA != nil {
				maxP = max(maxP, u.compareFileA.PageCount)
			}
			if u.compareFileB != nil {
				maxP = max(maxP, u.compareFileB.PageCount)
			}
			if u.comparePage < maxP {
				u.comparePage++
				if u.compareFileA != nil && u.compareFileB != nil {
					u.startCompareLocked(session)
				}
				return true
			}
		}
	case "pdf.compare.run":
		if ev.Kind == pluginapi.UIEventClick && !u.compareBusy && u.compareFileA != nil && u.compareFileB != nil {
			u.startCompareLocked(session)
			return true
		}
	}
	return false
}

func (u *LiveUI) startCompareLocked(session *pluginapi.UISession) {
	if u.compareFileA == nil || u.compareFileB == nil {
		return
	}
	fileA := u.compareFileA.Path
	fileB := u.compareFileB.Path
	page := max(1, u.comparePage)
	ren := u.renderer
	u.compareBusy = true
	u.compareErr = ""
	sCtx := u.sessionCtx
	if sCtx == nil {
		sCtx = context.Background()
	}
	u.workerWG.Add(1)
	go func() {
		defer u.workerWG.Done()
		res, err := pdfeng.ComparePDFPage(sCtx, fileA, fileB, ren, page, 144)
		u.mu.Lock()
		u.compareBusy = false
		if err != nil {
			u.compareErr = u.mapPDFErrorLocked(err)
			u.mu.Unlock()
			_ = u.renderAndSend(session)
			return
		}
		u.compareResult = &res
		if session != nil && session.AssetsDir() != "" && res.DiffImage != nil {
			u.assetSeq++
			fname := fmt.Sprintf("compare-%d.png", u.assetSeq)
			if writeAssetPNG(session.AssetsDir(), fname, res.DiffImage) == nil {
				if u.compareAssetFile != "" {
					_ = os.Remove(filepath.Join(session.AssetsDir(), u.compareAssetFile))
				}
				u.compareAssetFile = fname
				u.compareAssetRef = "asset:" + fname
			}
		}
		u.mu.Unlock()
		_ = u.renderAndSend(session)
	}()
}
