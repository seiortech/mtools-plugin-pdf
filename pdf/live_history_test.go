package pdf

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	pdfeng "github.com/seiortech/mtools-plugin-pdf/internal/pdf"
	"github.com/seiortech/mtools-sdk/pluginapi"
)

func TestLiveHistoryToggleDeleteClearAndCrossProcessSync(t *testing.T) {
	dataDir := t.TempDir()
	outDir := t.TempDir()
	out1 := filepath.Join(outDir, "split_1.pdf")
	out2 := filepath.Join(outDir, "split_2.pdf")

	u := NewLiveUI()
	defer func() { _ = u.Close(context.Background()) }()

	if _, err := u.Open(context.Background(), pluginapi.UIOpenParams{
		Settings: map[string]string{pluginapi.SettingPluginDataDir: dataDir},
	}, nil); err != nil {
		t.Fatalf("Open: %v", err)
	}

	u.mu.Lock()
	if err := u.history.Add(pdfeng.HistoryItem{
		ID:          "pdf-legacy/1",
		Operation:   "split",
		Title:       "split_1.pdf",
		Summary:     "Split into 2 PDFs",
		OutputFile:  out1,
		OutputDir:   outDir,
		Outputs:     []string{out1, out2},
		FileCount:   2,
		Status:      "done",
		CompletedAt: time.Now().UTC(),
	}); err != nil {
		u.mu.Unlock()
		t.Fatalf("history.Add: %v", err)
	}
	u.mu.Unlock()

	// Toggle History panel open -> reloads from disk, expands rail, validates tree.
	if err := u.Event(context.Background(), pluginapi.UIEvent{Node: "pdf.history_toggle", Kind: pluginapi.UIEventClick}, nil); err != nil {
		t.Fatalf("history toggle: %v", err)
	}
	u.mu.Lock()
	if !u.historyOpen || len(u.historyItems) != 1 || len(u.historyItems[0].Outputs) != 2 {
		u.mu.Unlock()
		t.Fatalf("unexpected history state: open=%v items=%+v", u.historyOpen, u.historyItems)
	}
	tree := u.buildTreeLocked()
	u.mu.Unlock()
	if err := tree.Validate(); err != nil {
		t.Fatalf("history panel tree invalid: %v", err)
	}
	if findNodeByID(tree.Root, "pdf.hist_reveal_pdf-legacy_1") == nil {
		t.Fatalf("expected sanitized reveal button pdf.hist_reveal_pdf-legacy_1")
	}

	// Delete item via sanitized button ID.
	if err := u.Event(context.Background(), pluginapi.UIEvent{Node: "pdf.hist_del_pdf-legacy_1", Kind: pluginapi.UIEventClick}, nil); err != nil {
		t.Fatalf("history delete: %v", err)
	}
	u.mu.Lock()
	if len(u.historyItems) != 0 {
		u.mu.Unlock()
		t.Fatalf("expected 0 items after delete, got %d", len(u.historyItems))
	}
	u.mu.Unlock()

	// External write -> toggle close/open picks it up (cross-process sync).
	hp := filepath.Join(dataDir, "history.json")
	raw, _ := json.Marshal([]pdfeng.HistoryItem{{
		ID:          "ext-1",
		Operation:   "merge",
		Title:       "merged.pdf",
		OutputFile:  out1,
		Outputs:     []string{out1},
		CompletedAt: time.Now().UTC(),
	}})
	if err := os.WriteFile(hp, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(2 * time.Second)
	_ = os.Chtimes(hp, future, future)

	_ = u.Event(context.Background(), pluginapi.UIEvent{Node: "pdf.history_toggle", Kind: pluginapi.UIEventClick}, nil) // close
	_ = u.Event(context.Background(), pluginapi.UIEvent{Node: "pdf.history_toggle", Kind: pluginapi.UIEventClick}, nil) // reopen
	u.mu.Lock()
	if len(u.historyItems) != 1 || u.historyItems[0].ID != "ext-1" {
		u.mu.Unlock()
		t.Fatalf("expected external history entry synced, got %+v", u.historyItems)
	}
	u.mu.Unlock()

	// Clear All.
	if err := u.Event(context.Background(), pluginapi.UIEvent{Node: "pdf.hist_clear", Kind: pluginapi.UIEventClick}, nil); err != nil {
		t.Fatalf("hist_clear: %v", err)
	}
	u.mu.Lock()
	if len(u.historyItems) != 0 {
		u.mu.Unlock()
		t.Fatalf("expected 0 items after clear, got %d", len(u.historyItems))
	}
	u.mu.Unlock()
}

func TestLiveMultiOutputOpenFolderButton(t *testing.T) {
	u := NewLiveUI()
	defer func() { _ = u.Close(context.Background()) }()

	outDir := t.TempDir()
	u.mu.Lock()
	u.activeTab = "split"
	u.resultMsg = "Split into 2 files"
	u.resultOutputs = []string{
		filepath.Join(outDir, "part1.pdf"),
		filepath.Join(outDir, "part2.pdf"),
	}
	u.resultAuthorized = true
	tree := u.buildTreeLocked()
	u.mu.Unlock()

	if err := tree.Validate(); err != nil {
		t.Fatalf("tree invalid: %v", err)
	}
	openBtn := findNodeByID(tree.Root, "pdf.open_folder_btn")
	if openBtn == nil {
		t.Fatalf("expected pdf.open_folder_btn for multi-output result")
	}
	bp, err := pluginapi.DecodeProps[pluginapi.UIButtonProps](*openBtn)
	if err != nil || bp.ShellAction != pluginapi.ShellActionOpenFolder || bp.ShellPath != outDir {
		t.Fatalf("unexpected open_folder_btn props: %+v err=%v", bp, err)
	}
}

func findNodeByID(n pluginapi.UINode, id string) *pluginapi.UINode {
	if n.ID == id {
		return &n
	}
	for _, ch := range n.Children {
		if found := findNodeByID(ch, id); found != nil {
			return found
		}
	}
	return nil
}
