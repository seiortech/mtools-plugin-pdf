package pdf

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/seiortech/mtools-sdk/pluginapi"
)

func TestLiveUILargeDocChunkedSpacersAndZoomOut(t *testing.T) {
	dir := t.TempDir()
	fakePDF := filepath.Join(dir, "huge.pdf")
	if err := os.WriteFile(fakePDF, []byte("%PDF-1.4"), 0600); err != nil {
		t.Fatal(err)
	}

	ui := NewLiveUI()
	defer func() { _ = ui.Close(context.Background()) }()
	fr := &fakeLargePDFRenderer{pages: 1200, posterPage: 600}
	ui.renderer = fr

	if _, err := ui.Open(context.Background(), pluginapi.UIOpenParams{
		Tool:     "pdf",
		Viewport: pluginapi.UIViewport{Width: 1200, Height: 800},
		Settings: map[string]string{"output_dir": dir},
	}, nil); err != nil {
		t.Fatal(err)
	}

	_ = ui.Event(context.Background(), pluginapi.UIEvent{Rev: 1, Node: "pdf.tabs", Kind: pluginapi.UIEventSelect, Value: "split"}, nil)
	_ = ui.Event(context.Background(), pluginapi.UIEvent{Rev: 2, Node: "pdf.split.pick", Kind: pluginapi.UIEventChange, Value: fakePDF}, nil)

	if fr.allCalls.Load() != 1 || fr.dimCalls.Load() != 0 {
		t.Fatalf("expected single AllPageDimensions call, got all=%d dim=%d", fr.allCalls.Load(), fr.dimCalls.Load())
	}

	// Jump deep into 1200-page doc (poster page at 600) and zoom to 3.0x.
	ui.mu.Lock()
	ui.zoom = 3.0
	ui.jumpToPageLocked(600, nil)
	tree := ui.buildTreeLocked()
	ui.mu.Unlock()

	if err := tree.Validate(); err != nil {
		t.Fatalf("1200-page tree failed Validate() (MaxUINodes/8192/1e6): %v", err)
	}
	if n := countNodes(tree.Root); n > 600 {
		t.Fatalf("expected chunked spacers to keep node count well below MaxUINodes (2048), got %d nodes", n)
	}

	// Regression test: pinch/wheel zoom OUT (factor < 1) must reduce zoom, and factor > 1 must increase zoom.
	ui.mu.Lock()
	ui.zoom = 1.5
	ui.mu.Unlock()
	_ = ui.Event(context.Background(), pluginapi.UIEvent{Rev: 3, Node: "pdf.viewport", Kind: pluginapi.UIEventZoom, Value: "0.8"}, nil)
	ui.mu.Lock()
	afterOut := ui.zoom
	ui.mu.Unlock()
	if afterOut >= 1.5 {
		t.Fatalf("expected zoom out (0.8) to decrease zoom below 1.5, got %v", afterOut)
	}

	_ = ui.Event(context.Background(), pluginapi.UIEvent{Rev: 4, Node: "pdf.viewport", Kind: pluginapi.UIEventZoom, Value: "1.25"}, nil)
	ui.mu.Lock()
	afterIn := ui.zoom
	ui.mu.Unlock()
	if afterIn <= afterOut {
		t.Fatalf("expected zoom in (1.25) to increase zoom above %v, got %v", afterOut, afterIn)
	}
}

func TestLiveUISettingsReloadAndViewport(t *testing.T) {
	dataDir := t.TempDir()
	outDir1 := filepath.Join(dataDir, "out1")
	outDir2 := filepath.Join(dataDir, "out2")

	ui := NewLiveUI()
	defer func() { _ = ui.Close(context.Background()) }()
	if _, err := ui.Open(context.Background(), pluginapi.UIOpenParams{
		Tool:     "pdf",
		Viewport: pluginapi.UIViewport{Width: 1000, Height: 700},
		Settings: map[string]string{
			"plugin_data_dir": dataDir,
			"output_dir":      outDir1,
		},
	}, nil); err != nil {
		t.Fatal(err)
	}

	raw, _ := json.Marshal(map[string]string{"output_dir": outDir2})
	if err := os.WriteFile(filepath.Join(dataDir, "settings.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	if err := ui.Event(context.Background(), pluginapi.UIEvent{Rev: 1, Node: "settings", Kind: pluginapi.UIEventChange}, nil); err != nil {
		t.Fatal(err)
	}
	if err := ui.Event(context.Background(), pluginapi.UIEvent{Rev: 2, Node: "root", Kind: pluginapi.UIEventView, Value: "1440x920"}, nil); err != nil {
		t.Fatal(err)
	}

	ui.mu.Lock()
	gotOut := ui.outputDir
	gotW, gotH := ui.viewportW, ui.viewportH
	ui.mu.Unlock()
	if gotOut != outDir2 {
		t.Fatalf("expected reloaded outputDir=%q, got %q", outDir2, gotOut)
	}
	if gotW != 1440 || gotH != 920 {
		t.Fatalf("expected viewport 1440x920, got %.0fx%.0f", gotW, gotH)
	}
}
func TestLiveUIAssetLRUEvictionAndClose(t *testing.T) {
	assetsDir := t.TempDir()
	fakePDF := filepath.Join(t.TempDir(), "many.pdf")
	if err := os.WriteFile(fakePDF, []byte("%PDF-1.4"), 0600); err != nil {
		t.Fatal(err)
	}

	ui := NewLiveUI()
	ui.renderer = &fakeLargePDFRenderer{pages: 60}
	h := startPDFHarness(t, assetsDir, ui)

	h.sendEvent(pluginapi.UIEvent{Rev: 1, Node: "pdf.tabs", Kind: pluginapi.UIEventSelect, Value: "split"})
	h.sendEvent(pluginapi.UIEvent{Rev: 2, Node: "pdf.split.pick", Kind: pluginapi.UIEventChange, Value: fakePDF})

	// Step through 37 pages in increments of 3 so >25 distinct pages are rendered to assetsDir.
	for p := 1; p <= 37; p += 3 {
		h.sendEvent(pluginapi.UIEvent{Rev: 3, Node: "rail_page_" + strconv.Itoa(p), Kind: pluginapi.UIEventClick})
		time.Sleep(25 * time.Millisecond)
	}

	// Wait for in-flight renders to settle.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		ui.mu.Lock()
		inflight := len(ui.inFlightRenders)
		ui.mu.Unlock()
		if inflight == 0 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	entries, err := os.ReadDir(assetsDir)
	if err != nil {
		t.Fatal(err)
	}
	pageFiles := 0
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "page-") && strings.HasSuffix(e.Name(), ".png") {
			pageFiles++
		}
	}
	if pageFiles == 0 || pageFiles > maxOnDiskPageAssets {
		t.Fatalf("expected 1..%d on-disk page assets after LRU eviction, got %d", maxOnDiskPageAssets, pageFiles)
	}

	h.close()
	if err := ui.Close(context.Background()); err != nil {
		t.Fatalf("Close: %v", err)
	}
	entriesAfter, err := os.ReadDir(assetsDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entriesAfter {
		if strings.HasPrefix(e.Name(), "page-") {
			t.Fatalf("page asset leaked after Close: %s", e.Name())
		}
	}
}
func TestLiveUIShellActionSafePathGuardsAndSettings(t *testing.T) {
	dir := t.TempDir()
	uncleanPDF := filepath.Join(dir, "sub") + string(filepath.Separator) + ".." + string(filepath.Separator) + "out.pdf"
	cleanPDF := filepath.Clean(uncleanPDF)
	tooLongPDF := filepath.Join(dir, strings.Repeat("p", 1100)+".pdf")
	ctrlPDF := filepath.Join(dir, "bad\x00out.pdf")

	u := NewLiveUI()
	defer func() { _ = u.Close(context.Background()) }()

	// Verify host-expanded output_dir and Windows ~\ expansion.
	hostOut := filepath.Join(dir, "HostUser", "Downloads")
	u.mu.Lock()
	u.dataDir = dir
	u.lastSettings = map[string]string{"output_dir": hostOut}
	u.applySettingsLocked(u.lastSettings, nil)
	gotOut := u.outputDir
	u.mu.Unlock()
	if gotOut != hostOut {
		t.Fatalf("outputDir = %q, want %q", gotOut, hostOut)
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		u.mu.Lock()
		u.applySettingsLocked(map[string]string{"output_dir": `~\Downloads`}, nil)
		gotTilde := u.outputDir
		u.mu.Unlock()
		if gotTilde != filepath.Join(home, "Downloads") {
			t.Fatalf("outputDir(~\\Downloads) = %q, want %q", gotTilde, filepath.Join(home, "Downloads"))
		}
	}

	// Standard result banner: invalid paths omit reveal/open and tree stays valid.
	for _, bad := range []string{"relative/out.pdf", tooLongPDF, ctrlPDF} {
		u.mu.Lock()
		u.activeTab = "merge"
		u.outputDir = dir
		u.resultMsg = "Done"
		u.resultOutputs = []string{bad}
		u.resultAuthorized = true
		tr := u.buildTreeLocked()
		u.mu.Unlock()
		if err := tr.Validate(); err != nil {
			t.Fatalf("Validate failed for bad result output %q: %v", bad, err)
		}
		if _, ok := findUINodeByID(tr.Root, "pdf.reveal_btn"); ok {
			t.Fatalf("pdf.reveal_btn should not render for invalid path %q", bad)
		}
		if _, ok := findUINodeByID(tr.Root, "pdf.open_btn"); ok {
			t.Fatalf("pdf.open_btn should not render for invalid path %q", bad)
		}
	}

	// Standard result banner: unclean absolute path is cleaned and validated.
	u.mu.Lock()
	u.activeTab = "merge"
	u.outputDir = dir
	u.resultMsg = "Done"
	u.resultOutputs = []string{uncleanPDF}
	u.resultAuthorized = true
	tr := u.buildTreeLocked()
	u.mu.Unlock()
	if err := tr.Validate(); err != nil {
		t.Fatalf("Validate failed for unclean abs result output: %v", err)
	}
	for id, wantAction := range map[string]string{
		"pdf.reveal_btn": pluginapi.ShellActionReveal,
		"pdf.open_btn":   pluginapi.ShellActionOpen,
	} {
		n, ok := findUINodeByID(tr.Root, id)
		if !ok {
			t.Fatalf("expected %s node", id)
		}
		props, err := pluginapi.DecodeProps[pluginapi.UIButtonProps](n)
		if err != nil {
			t.Fatalf("DecodeProps(%s): %v", id, err)
		}
		if props.ShellAction != wantAction || props.ShellPath != cleanPDF {
			t.Fatalf("%s got ShellAction=%q ShellPath=%q, want %q %q", id, props.ShellAction, props.ShellPath, wantAction, cleanPDF)
		}
	}

	// Sign export banner: invalid paths omit reveal/open; unclean abs path is cleaned.
	for _, bad := range []string{"relative/signed.pdf", tooLongPDF, ctrlPDF} {
		u.mu.Lock()
		u.activeTab = "sign"
		u.signExportDone = true
		u.signExportPath = bad
		tr = u.buildTreeLocked()
		u.mu.Unlock()
		if err := tr.Validate(); err != nil {
			t.Fatalf("Validate failed for bad sign export path %q: %v", bad, err)
		}
		if _, ok := findUINodeByID(tr.Root, "pdf.sign.reveal_pdf_btn"); ok {
			t.Fatalf("pdf.sign.reveal_pdf_btn should not render for invalid path %q", bad)
		}
		if _, ok := findUINodeByID(tr.Root, "pdf.sign.open_signed_pdf_btn"); ok {
			t.Fatalf("pdf.sign.open_signed_pdf_btn should not render for invalid path %q", bad)
		}
	}

	u.mu.Lock()
	u.activeTab = "sign"
	u.signExportDone = true
	u.signExportPath = uncleanPDF
	tr = u.buildTreeLocked()
	u.mu.Unlock()
	if err := tr.Validate(); err != nil {
		t.Fatalf("Validate failed for unclean abs sign export path: %v", err)
	}
	for id, wantAction := range map[string]string{
		"pdf.sign.reveal_pdf_btn":      pluginapi.ShellActionReveal,
		"pdf.sign.open_signed_pdf_btn": pluginapi.ShellActionOpen,
	} {
		n, ok := findUINodeByID(tr.Root, id)
		if !ok {
			t.Fatalf("expected %s node", id)
		}
		props, err := pluginapi.DecodeProps[pluginapi.UIButtonProps](n)
		if err != nil {
			t.Fatalf("DecodeProps(%s): %v", id, err)
		}
		if props.ShellAction != wantAction || props.ShellPath != cleanPDF {
			t.Fatalf("%s got ShellAction=%q ShellPath=%q, want %q %q", id, props.ShellAction, props.ShellPath, wantAction, cleanPDF)
		}
	}
}
