package pdf

import (
	"context"
	"fmt"
	"strings"

	"github.com/seiortech/mtools-sdk/pluginapi"
)

func (u *LiveUI) buildBatchQueuePanelLocked() []pluginapi.UINode {
	var nodes []pluginapi.UINode
	nodes = append(nodes,
		liveNode("pdf.queue.hdr_row", pluginapi.UINodeRow, pluginapi.UIContainerProps{
			Justify: "between",
			Align:   "center",
			Gap:     6,
		},
			liveNode("pdf.queue.hdr", pluginapi.UINodeText, pluginapi.UITextProps{
				Text:       fmt.Sprintf("%s (%d)", u.t("pdf.queue_title", "Batch Queue"), len(u.batchQueue)),
				FontSize:   13,
				FontWeight: 700,
				Grow:       true,
			}),
			liveNode("pdf.queue.clear", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:    u.t("pdf.btn_clear", "Clear"),
				Variant:  "ghost",
				Height:   36,
				Disabled: u.running || len(u.batchQueue) == 0,
			}),
		),
		liveNode("pdf.queue.actions_row", pluginapi.UINodeRow, pluginapi.UIContainerProps{
			Gap:   6,
			Align: "center",
		},
			liveNode("pdf.queue.add_current", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:    u.t("pdf.queue_add_current", "Queue Current"),
				Variant:  "secondary",
				Height:   36,
				Grow:     true,
				Disabled: u.running || !u.canRunLocked(),
			}),
			liveNode("pdf.queue.run_all", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:    u.t("pdf.queue_run_all", "Run Queue"),
				Variant:  "primary",
				Height:   36,
				Grow:     true,
				Disabled: u.running || len(u.batchQueue) == 0,
			}),
		),
	)

	if len(u.batchQueue) == 0 {
		nodes = append(nodes, liveNode("pdf.queue.empty", pluginapi.UINodeText, pluginapi.UITextProps{
			Text:     u.t("pdf.queue_empty", "No queued jobs yet. Configure any tool tab and click Queue Current."),
			Variant:  "muted",
			FontSize: 12,
		}))
		return nodes
	}

	for i, item := range u.batchQueue {
		id := fmt.Sprintf("pdf.queue.item.%d", i)
		nodes = append(nodes, liveNode(id, pluginapi.UINodeRow, pluginapi.UIContainerProps{
			Gap:         6,
			Align:       "center",
			Padding:     6,
			Surface:     "paper",
			BorderSides: [4]int{0, 0, 1, 0},
			BorderToken: "quiet",
		},
			liveNode(id+".lbl", pluginapi.UINodeText, pluginapi.UITextProps{
				Text:     safeUIText(fmt.Sprintf("[%s] %s", strings.ToUpper(item.Status), item.Label), 64),
				FontSize: 12,
				Grow:     true,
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
	return nodes
}

func (u *LiveUI) handleQueueEventLocked(_ context.Context, ev pluginapi.UIEvent, session *pluginapi.UISession) bool {
	if ev.Node == "pdf.queue_toggle" && ev.Kind == pluginapi.UIEventClick {
		u.queueOpen = !u.queueOpen
		if u.queueOpen {
			u.historyOpen = false
			u.railCollapsed = false
		}
		return true
	}
	if ev.Node == "pdf.queue.add_current" && ev.Kind == pluginapi.UIEventClick && !u.running {
		spec, label, ok := u.buildActiveJobSpecLocked()
		if !ok {
			return false
		}
		u.batchSeq++
		u.batchQueue = append(u.batchQueue, batchQueueItem{
			ID:     fmt.Sprintf("q_%d", u.batchSeq),
			Label:  label,
			Job:    spec,
			Status: "pending",
		})
		return true
	}
	if ev.Node == "pdf.queue.clear" && ev.Kind == pluginapi.UIEventClick && !u.running {
		u.batchQueue = nil
		return true
	}
	if ev.Node == "pdf.queue.run_all" && ev.Kind == pluginapi.UIEventClick && !u.running && len(u.batchQueue) > 0 {
		u.runBatchQueueLocked(session)
		return true
	}
	if ev.Kind == pluginapi.UIEventClick && strings.HasPrefix(ev.Node, "pdf.queue.item.") && !u.running {
		rest := strings.TrimPrefix(ev.Node, "pdf.queue.item.")
		parts := strings.SplitN(rest, ".", 2)
		if len(parts) == 2 && parts[1] == "rm" {
			var idx int
			if _, err := fmt.Sscanf(parts[0], "%d", &idx); err == nil && idx >= 0 && idx < len(u.batchQueue) {
				u.batchQueue = append(u.batchQueue[:idx], u.batchQueue[idx+1:]...)
				return true
			}
		}
	}
	return false
}

func (u *LiveUI) runBatchQueueLocked(session *pluginapi.UISession) {
	if u.running || len(u.batchQueue) == 0 {
		return
	}
	baseCtx := u.sessionCtx
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	jobCtx, cancel := context.WithCancel(baseCtx)
	u.jobGen++
	gen := u.jobGen
	u.running = true
	u.jobTab = "queue"
	u.progress = 0
	u.progressMsg = u.t("pdf.queue_running", "Running batch queue...")
	u.jobCancel = cancel
	u.inlineError = ""
	u.clearResultLocked()

	snapshot := make([]batchQueueItem, len(u.batchQueue))
	copy(snapshot, u.batchQueue)

	u.workerWG.Add(1)
	go func() {
		defer u.workerWG.Done()
		defer cancel()
		var allOutputs []string
		doneCount := 0
		for i := range snapshot {
			if jobCtx.Err() != nil {
				break
			}
			u.mu.Lock()
			if u.jobGen == gen && i < len(u.batchQueue) {
				u.batchQueue[i].Status = "running"
				u.progress = float64(i) / float64(len(snapshot)) * 100.0
				u.progressMsg = fmt.Sprintf("[%d/%d] %s", i+1, len(snapshot), snapshot[i].Label)
			}
			u.mu.Unlock()
			_ = u.renderAndSend(session)

			res, err := snapshot[i].Job.Run(jobCtx, nil)
			u.mu.Lock()
			if u.jobGen == gen && i < len(u.batchQueue) {
				if err != nil {
					u.batchQueue[i].Status = "error"
					u.batchQueue[i].Err = u.mapPDFErrorLocked(err)
				} else {
					u.batchQueue[i].Status = "done"
					doneCount++
					allOutputs = append(allOutputs, res.Outputs...)
				}
			}
			u.mu.Unlock()
		}

		u.mu.Lock()
		if u.jobGen == gen {
			u.running = false
			u.jobCancel = nil
			u.progress = 100
			u.progressMsg = ""
			u.resultOutputs = allOutputs
			u.resultMsg = fmt.Sprintf(u.t("pdf.queue_done_fmt", "Completed %d/%d queued job(s)."), doneCount, len(snapshot))
		}
		u.mu.Unlock()
		_ = u.renderAndSend(session)
	}()
}
