package pdf

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	pdfeng "github.com/seiortech/mtools-plugin-pdf/internal/pdf"
	"github.com/seiortech/mtools-sdk/pluginapi"
)

func makeWave3TestPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: 15, G: 20, B: 25, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}
	return buf.Bytes()
}

func makeWave3LiveUIWithPDF(t *testing.T, pages int) *LiveUI {
	t.Helper()
	u := NewLiveUI()
	u.mu.Lock()
	u.viewportW = 1200
	u.signFile = &liveFileItem{
		Path:      filepath.Join(t.TempDir(), "contract.pdf"),
		Name:      "contract.pdf",
		PageCount: pages,
	}
	u.previewPages = make([]previewPage, 0, pages)
	for i := 1; i <= pages; i++ {
		u.previewPages = append(u.previewPages, previewPage{
			GlobalPage: i,
			PDFPage:    i,
			Kind:       "pdf",
			W:          595,
			H:          842,
		})
	}
	u.currentPage = 1
	u.mu.Unlock()
	return u
}

func TestWave3FileDropFilteringAndStudioDrop(t *testing.T) {
	u := NewLiveUI()
	defer func() { _ = u.Close(t.Context()) }()

	dir := t.TempDir()
	pdf1 := filepath.Join(dir, "a.pdf")
	txt1 := filepath.Join(dir, "notes.txt")
	if err := os.WriteFile(pdf1, []byte("%PDF-1.4\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(txt1, []byte("ignore"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := u.Event(t.Context(), pluginapi.UIEvent{
		Rev:   1,
		Node:  "pdf.root",
		Kind:  pluginapi.UIEventFileDrop,
		Value: txt1,
	}, nil); err != nil {
		t.Fatalf("file drop event: %v", err)
	}

	u.mu.Lock()
	if !strings.Contains(u.inlineError, "notes.txt") {
		u.mu.Unlock()
		t.Fatalf("expected skipped file notice in inlineError, got %q", u.inlineError)
	}
	u.mu.Unlock()

	if err := u.Event(t.Context(), pluginapi.UIEvent{
		Rev:   2,
		Node:  "pdf.root",
		Kind:  pluginapi.UIEventFileDrop,
		Value: pdf1 + "\n" + txt1,
	}, nil); err != nil {
		t.Fatalf("mixed file drop event: %v", err)
	}

	u.mu.Lock()
	defer u.mu.Unlock()
	tree := u.buildTreeLocked()
	if err := tree.Validate(); err != nil {
		t.Fatalf("tree.Validate: %v", err)
	}
}

func TestWave3ShortcutsDialogAndNavigation(t *testing.T) {
	u := makeWave3LiveUIWithPDF(t, 4)
	defer func() { _ = u.Close(t.Context()) }()

	// Switch tabs 1..7
	for _, tc := range []struct {
		key string
		tab string
	}{
		{"2", "split"},
		{"3", "organize"},
		{"4", "convert"},
		{"5", "protect"},
		{"6", "compare"},
		{"7", "sign"},
		{"1", "merge"},
	} {
		if err := u.Event(t.Context(), pluginapi.UIEvent{Rev: 1, Node: "pdf.root", Kind: pluginapi.UIEventShortcut, Value: tc.key}, nil); err != nil {
			t.Fatalf("shortcut %q: %v", tc.key, err)
		}
		u.mu.Lock()
		got := u.activeTab
		u.mu.Unlock()
		if got != tc.tab {
			t.Fatalf("shortcut %q: got tab %q, want %q", tc.key, got, tc.tab)
		}
	}

	// Restore previewPages after tab-switch test so page navigation has 4 pages.
	u.mu.Lock()
	for i := 1; i <= 4; i++ {
		u.previewPages = append(u.previewPages, previewPage{
			GlobalPage: i,
			PDFPage:    i,
			Kind:       "pdf",
			W:          595,
			H:          842,
		})
	}
	u.currentPage = 1
	u.mu.Unlock()

	// Page navigation shortcuts
	for _, tc := range []struct {
		key  string
		want int
	}{
		{"End", 4},
		{"PageUp", 3},
		{"Home", 1},
		{"PageDown", 2},
	} {
		if err := u.Event(t.Context(), pluginapi.UIEvent{Rev: 1, Node: "pdf.root", Kind: pluginapi.UIEventShortcut, Value: tc.key}, nil); err != nil {
			t.Fatalf("shortcut %q: %v", tc.key, err)
		}
		u.mu.Lock()
		got := u.currentPage
		u.mu.Unlock()
		if got != tc.want {
			t.Fatalf("shortcut %q: currentPage=%d, want %d", tc.key, got, tc.want)
		}
	}

	// Zoom shortcuts
	if err := u.Event(t.Context(), pluginapi.UIEvent{Rev: 1, Node: "pdf.root", Kind: pluginapi.UIEventShortcut, Value: "Mod+="}, nil); err != nil {
		t.Fatal(err)
	}
	u.mu.Lock()
	zIn := u.zoom
	u.mu.Unlock()
	if zIn <= 1.0 {
		t.Fatalf("expected Mod+= to zoom in, got %.3f", zIn)
	}
	if err := u.Event(t.Context(), pluginapi.UIEvent{Rev: 1, Node: "pdf.root", Kind: pluginapi.UIEventShortcut, Value: "Mod+0"}, nil); err != nil {
		t.Fatal(err)
	}
	if err := u.Event(t.Context(), pluginapi.UIEvent{Rev: 1, Node: "pdf.root", Kind: pluginapi.UIEventShortcut, Value: "H"}, nil); err != nil {
		t.Fatal(err)
	}
	u.mu.Lock()
	histOpen := u.historyOpen
	u.mu.Unlock()
	if !histOpen {
		t.Fatal("expected H shortcut to open history")
	}

	// Open shortcuts modal via '?' / 'Shift+/', validate tree, then Escape closes.
	if err := u.Event(t.Context(), pluginapi.UIEvent{Rev: 1, Node: "pdf.root", Kind: pluginapi.UIEventShortcut, Value: "Shift+/"}, nil); err != nil {
		t.Fatal(err)
	}
	u.mu.Lock()
	if !u.shortcutsModalOpen {
		u.mu.Unlock()
		t.Fatal("expected shortcutsModalOpen = true")
	}
	tree := u.buildTreeLocked()
	u.mu.Unlock()
	if err := tree.Validate(); err != nil {
		t.Fatalf("shortcuts dialog tree.Validate: %v", err)
	}
	if findNodeByID(tree.Root, "pdf.shortcuts_dlg") == nil {
		t.Fatal("expected pdf.shortcuts_dlg in tree")
	}
	if err := u.Event(t.Context(), pluginapi.UIEvent{Rev: 1, Node: "pdf.shortcuts_dlg", Kind: pluginapi.UIEventClose}, nil); err != nil {
		t.Fatal(err)
	}
	u.mu.Lock()
	if u.shortcutsModalOpen {
		u.mu.Unlock()
		t.Fatal("expected shortcutsModalOpen = false after close")
	}
	u.mu.Unlock()
}

func TestWave3QueueDragReorderAndTabScopedUndoRedo(t *testing.T) {
	u := NewLiveUI()
	defer func() { _ = u.Close(t.Context()) }()

	u.mu.Lock()
	u.activeTab = "merge"
	u.mergeFiles = []liveFileItem{
		{Path: "a.pdf", Name: "a.pdf", PageCount: 1},
		{Path: "b.pdf", Name: "b.pdf", PageCount: 1},
		{Path: "c.pdf", Name: "c.pdf", PageCount: 1},
	}
	u.mu.Unlock()

	// Drag index 0 onto index 2
	if err := u.Event(t.Context(), pluginapi.UIEvent{
		Rev:   1,
		Node:  "pdf.merge.item.2",
		Kind:  pluginapi.UIEventDrop,
		Value: "queue:merge:0|10,12",
	}, nil); err != nil {
		t.Fatalf("drop reorder: %v", err)
	}
	u.mu.Lock()
	if u.mergeFiles[0].Name != "b.pdf" || u.mergeFiles[2].Name != "a.pdf" {
		u.mu.Unlock()
		t.Fatalf("unexpected order after drop: %+v", u.mergeFiles)
	}
	// Switch to split tab and press Mod+Z: must NOT undo merge's snapshot!
	u.activeTab = "split"
	u.splitMode = "range"
	u.mu.Unlock()

	if err := u.Event(t.Context(), pluginapi.UIEvent{Rev: 1, Node: "pdf.root", Kind: pluginapi.UIEventShortcut, Value: "Mod+Z"}, nil); err != nil {
		t.Fatal(err)
	}
	u.mu.Lock()
	if u.mergeFiles[0].Name != "b.pdf" {
		u.mu.Unlock()
		t.Fatal("tab-scoped undo must not revert another tab's state")
	}
	// Switch back to merge and undo + redo
	u.activeTab = "merge"
	u.mu.Unlock()

	if err := u.Event(t.Context(), pluginapi.UIEvent{Rev: 1, Node: "pdf.root", Kind: pluginapi.UIEventShortcut, Value: "Mod+Z"}, nil); err != nil {
		t.Fatal(err)
	}
	u.mu.Lock()
	if u.mergeFiles[0].Name != "a.pdf" {
		u.mu.Unlock()
		t.Fatalf("expected undo to restore a.pdf first, got %+v", u.mergeFiles)
	}
	u.mu.Unlock()

	if err := u.Event(t.Context(), pluginapi.UIEvent{Rev: 1, Node: "pdf.root", Kind: pluginapi.UIEventShortcut, Value: "Mod+Shift+Z"}, nil); err != nil {
		t.Fatal(err)
	}
	u.mu.Lock()
	if u.mergeFiles[2].Name != "a.pdf" {
		u.mu.Unlock()
		t.Fatalf("expected redo to restore a.pdf last, got %+v", u.mergeFiles)
	}
	u.mu.Unlock()
}

func TestWave3PageJumpZoomPresetsAndCursorZoom(t *testing.T) {
	u := makeWave3LiveUIWithPDF(t, 5)
	defer func() { _ = u.Close(t.Context()) }()

	// Jump to page 4 via input change + submit
	if err := u.Event(t.Context(), pluginapi.UIEvent{Rev: 1, Node: "pdf.page_jump_input", Kind: pluginapi.UIEventChange, Value: "4"}, nil); err != nil {
		t.Fatal(err)
	}
	if err := u.Event(t.Context(), pluginapi.UIEvent{Rev: 1, Node: "pdf.page_jump_input", Kind: pluginapi.UIEventSubmit, Value: "4"}, nil); err != nil {
		t.Fatal(err)
	}
	u.mu.Lock()
	if u.currentPage != 4 {
		u.mu.Unlock()
		t.Fatalf("expected currentPage=4 after jump submit, got %d", u.currentPage)
	}
	u.mu.Unlock()

	// Zoom presets
	for _, tc := range []struct {
		node string
		want float64
	}{
		{"pdf.zoom_150", 1.5},
		{"pdf.zoom_200", 2.0},
		{"pdf.zoom_100", 1.0},
	} {
		if err := u.Event(t.Context(), pluginapi.UIEvent{Rev: 1, Node: tc.node, Kind: pluginapi.UIEventClick}, nil); err != nil {
			t.Fatal(err)
		}
		u.mu.Lock()
		got := u.zoom
		u.mu.Unlock()
		if math.Abs(got-tc.want) > 0.001 {
			t.Fatalf("%s: got zoom %.3f, want %.3f", tc.node, got, tc.want)
		}
	}

	// Cursor-anchored zoom
	if err := u.Event(t.Context(), pluginapi.UIEvent{
		Rev:   1,
		Node:  "pdf.viewport",
		Kind:  pluginapi.UIEventZoom,
		Value: "1.5,200,100",
	}, nil); err != nil {
		t.Fatal(err)
	}
	u.mu.Lock()
	if math.Abs(u.zoom-1.5) > 0.001 || !u.scrollHasX || u.targetScrollX <= 0 {
		u.mu.Unlock()
		t.Fatalf("expected cursor-anchored zoom to set scrollHasX & targetScrollX>0, got zoom=%.2f hasX=%v x=%.2f", u.zoom, u.scrollHasX, u.targetScrollX)
	}
	u.mu.Unlock()
}

func TestWave3StudioRedoPenWidthContrastSaveAndPlace(t *testing.T) {
	u := makeWave3LiveUIWithPDF(t, 2)
	u.vault = pdfeng.NewSignatureVault(t.TempDir())
	defer func() { _ = u.Close(t.Context()) }()

	u.mu.Lock()
	u.activeTab = "sign"
	u.openStudioLocked(studioModeDraw, nil)
	u.mu.Unlock()

	if err := u.Event(t.Context(), pluginapi.UIEvent{Rev: 1, Node: "pdf.studio.pen_width", Kind: pluginapi.UIEventChange, Value: "6.5"}, nil); err != nil {
		t.Fatal(err)
	}
	if err := u.Event(t.Context(), pluginapi.UIEvent{Rev: 1, Node: "pdf.studio.sig_name", Kind: pluginapi.UIEventChange, Value: "My Sig"}, nil); err != nil {
		t.Fatal(err)
	}
	if err := u.Event(t.Context(), pluginapi.UIEvent{Rev: 1, Node: "pdf.studio.draw_canvas", Kind: pluginapi.UIEventStroke, Value: "10,10;100,40"}, nil); err != nil {
		t.Fatal(err)
	}
	if err := u.Event(t.Context(), pluginapi.UIEvent{Rev: 1, Node: "pdf.studio.undo", Kind: pluginapi.UIEventClick}, nil); err != nil {
		t.Fatal(err)
	}
	u.mu.Lock()
	if len(u.studio.strokes) != 0 || len(u.studio.redoStrokes) != 1 {
		u.mu.Unlock()
		t.Fatalf("expected undo to move stroke to redoStrokes")
	}
	u.mu.Unlock()

	if err := u.Event(t.Context(), pluginapi.UIEvent{Rev: 1, Node: "pdf.studio.redo", Kind: pluginapi.UIEventClick}, nil); err != nil {
		t.Fatal(err)
	}
	if err := u.Event(t.Context(), pluginapi.UIEvent{Rev: 1, Node: "pdf.studio.save_and_place", Kind: pluginapi.UIEventClick}, nil); err != nil {
		t.Fatal(err)
	}

	u.mu.Lock()
	if u.studio.open {
		u.mu.Unlock()
		t.Fatal("expected studio to close after save_and_place")
	}
	if u.vault.Count() != 1 || u.vault.List()[0].Name != "My Sig" {
		u.mu.Unlock()
		t.Fatalf("expected 1 vault item named 'My Sig', got %+v", u.vault.List())
	}
	if len(u.placements) != 1 {
		u.mu.Unlock()
		t.Fatalf("expected 1 placement on PDF, got %d", len(u.placements))
	}
	u.mu.Unlock()
}

func TestWave3SignInspectorVaultRenameDeleteConfirmAndSourceDir(t *testing.T) {
	u := makeWave3LiveUIWithPDF(t, 3)
	u.vault = pdfeng.NewSignatureVault(t.TempDir())
	defer func() { _ = u.Close(t.Context()) }()

	item, err := u.vault.Save("Initial", "drawn", 80, 30, makeWave3TestPNG(t, 80, 30))
	if err != nil {
		t.Fatal(err)
	}

	u.mu.Lock()
	u.activeTab = "sign"
	u.syncVaultAssetsLocked(nil)
	u.placeVaultItemCenteredLocked(item.ID, 1, nil)
	tok := u.vaultTokenLocked(item.ID)
	u.mu.Unlock()

	// Opacity + Move page + Rotate/Nudge shortcuts
	if err := u.Event(t.Context(), pluginapi.UIEvent{Rev: 1, Node: "pdf.sign.insp_opacity", Kind: pluginapi.UIEventChange, Value: "0.55"}, nil); err != nil {
		t.Fatal(err)
	}
	if err := u.Event(t.Context(), pluginapi.UIEvent{Rev: 1, Node: "pdf.sign.insp_page_next", Kind: pluginapi.UIEventClick}, nil); err != nil {
		t.Fatal(err)
	}
	if err := u.Event(t.Context(), pluginapi.UIEvent{Rev: 1, Node: "pdf.root", Kind: pluginapi.UIEventShortcut, Value: "]"}, nil); err != nil {
		t.Fatal(err)
	}
	if err := u.Event(t.Context(), pluginapi.UIEvent{Rev: 1, Node: "pdf.root", Kind: pluginapi.UIEventShortcut, Value: "Shift+ArrowRight"}, nil); err != nil {
		t.Fatal(err)
	}

	u.mu.Lock()
	pl := u.placements[0]
	if math.Abs(pl.Opacity-0.55) > 0.001 || pl.Page != 2 || math.Abs(pl.Rotation-15) > 0.001 {
		u.mu.Unlock()
		t.Fatalf("unexpected placement state: opacity=%.2f page=%d rot=%.1f", pl.Opacity, pl.Page, pl.Rotation)
	}
	u.mu.Unlock()

	// Vault inline rename
	if err := u.Event(t.Context(), pluginapi.UIEvent{Rev: 1, Node: "pdf.sign.vault_rename_" + tok, Kind: pluginapi.UIEventClick}, nil); err != nil {
		t.Fatal(err)
	}
	if err := u.Event(t.Context(), pluginapi.UIEvent{Rev: 1, Node: "pdf.sign.vault_rename_input", Kind: pluginapi.UIEventChange, Value: "Formal"}, nil); err != nil {
		t.Fatal(err)
	}
	if err := u.Event(t.Context(), pluginapi.UIEvent{Rev: 1, Node: "pdf.sign.vault_rename_save", Kind: pluginapi.UIEventClick}, nil); err != nil {
		t.Fatal(err)
	}
	if got := u.vault.List()[0].Name; got != "Formal" {
		t.Fatalf("expected renamed vault item 'Formal', got %q", got)
	}

	// Vault delete confirm modal: cancel preserves, confirm deletes
	if err := u.Event(t.Context(), pluginapi.UIEvent{Rev: 1, Node: "pdf.sign.vault_del_" + tok, Kind: pluginapi.UIEventClick}, nil); err != nil {
		t.Fatal(err)
	}
	u.mu.Lock()
	tree := u.buildTreeLocked()
	u.mu.Unlock()
	if err := tree.Validate(); err != nil {
		t.Fatalf("vault delete dialog tree.Validate: %v", err)
	}
	if err := u.Event(t.Context(), pluginapi.UIEvent{Rev: 1, Node: "pdf.sign.vault_del_cancel", Kind: pluginapi.UIEventClick}, nil); err != nil {
		t.Fatal(err)
	}
	if u.vault.Count() != 1 {
		t.Fatalf("expected cancel to keep vault item, count=%d", u.vault.Count())
	}
	if err := u.Event(t.Context(), pluginapi.UIEvent{Rev: 1, Node: "pdf.sign.vault_del_" + tok, Kind: pluginapi.UIEventClick}, nil); err != nil {
		t.Fatal(err)
	}
	if err := u.Event(t.Context(), pluginapi.UIEvent{Rev: 1, Node: "pdf.sign.vault_del_confirm", Kind: pluginapi.UIEventClick}, nil); err != nil {
		t.Fatal(err)
	}
	if u.vault.Count() != 0 {
		t.Fatalf("expected confirm to delete vault item, count=%d", u.vault.Count())
	}

	// sign_use_source_dir setting
	u.mu.Lock()
	u.outputDir = filepath.Join(t.TempDir(), "custom_out")
	u.signUseSourceDir = false
	outDefault := u.defaultSignedOutputPathLocked()
	u.signUseSourceDir = true
	outSource := u.defaultSignedOutputPathLocked()
	u.mu.Unlock()
	if filepath.Dir(outDefault) != u.outputDir {
		t.Fatalf("expected default output dir %q, got %q", u.outputDir, filepath.Dir(outDefault))
	}
	if filepath.Dir(outSource) != filepath.Dir(u.signFile.Path) {
		t.Fatalf("expected source output dir %q, got %q", filepath.Dir(u.signFile.Path), filepath.Dir(outSource))
	}
}
