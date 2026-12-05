package pdf

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	pdfeng "github.com/seiortech/mtools-plugin-pdf/internal/pdf"
	"github.com/seiortech/mtools-sdk/pluginapi"
	"golang.org/x/image/vp8"
)

func createSignTestPNGBytes(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: 31, G: 40, B: 34, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestLiveUISignTabOpenAndLegacyVaultMigration(t *testing.T) {
	root := t.TempDir()
	legacyDir := filepath.Join(root, "com.mtools.pdfsign")
	legacyVault := pdfeng.NewSignatureVault(legacyDir)
	saved, err := legacyVault.Save("Legacy Sig", "drawn", 80, 40, createSignTestPNGBytes(t, 80, 40))
	if err != nil {
		t.Fatal(err)
	}

	pdfDataDir := filepath.Join(root, "com.mtools.pdf")
	assetsDir := filepath.Join(root, "assets")
	_ = os.MkdirAll(assetsDir, 0755)
	t.Setenv("MTOOLS_PLUGIN_DATA", pdfDataDir)

	u := NewLiveUI()
	defer func() { _ = u.Close(context.Background()) }()

	tree, err := u.Open(context.Background(), pluginapi.UIOpenParams{
		Tool:     "pdf",
		Viewport: pluginapi.UIViewport{Width: 1180, Height: 760},
		Lang:     "en",
		Settings: map[string]string{
			"plugin_data_dir":   pdfDataDir,
			"plugins_data_root": root,
			"output_dir":        t.TempDir(),
		},
	}, nil)
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	if err := tree.Validate(); err != nil {
		t.Fatalf("initial tree invalid: %v", err)
	}
	if u.vault == nil || u.vault.Count() != 1 {
		t.Fatalf("expected 1 migrated signature in vault, got %v", u.vault)
	}
	items := u.vault.List()
	if len(items) != 1 || items[0].ID != saved.ID {
		t.Fatalf("expected migrated signature %s, got %+v", saved.ID, items)
	}

	if err := u.Event(context.Background(), pluginapi.UIEvent{
		Rev: 1, Node: "pdf.tabs", Kind: pluginapi.UIEventSelect, Value: "sign",
	}, nil); err != nil {
		t.Fatalf("switch to sign tab failed: %v", err)
	}
	u.mu.Lock()
	signTree := u.buildTreeLocked()
	u.mu.Unlock()
	if err := signTree.Validate(); err != nil {
		t.Fatalf("sign tree invalid: %v", err)
	}
}

func TestLiveUISignStudioDrawAndMemoryRelease(t *testing.T) {
	// Ensure vp8 package is linked for WebP decoding in live_studio.go.
	_ = vp8.NewDecoder()

	dataDir := t.TempDir()
	assetsDir := t.TempDir()
	t.Setenv("MTOOLS_PLUGIN_DATA", dataDir)

	u := NewLiveUI()
	defer func() { _ = u.Close(context.Background()) }()
	h := startPDFHarness(t, assetsDir, u)
	defer h.close()

	h.sendEvent(pluginapi.UIEvent{Rev: 1, Node: "pdf.tabs", Kind: pluginapi.UIEventSelect, Value: "sign"})
	h.sendEvent(pluginapi.UIEvent{Rev: 2, Node: "pdf.sign.add_sig_top", Kind: pluginapi.UIEventClick})

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		u.mu.Lock()
		isOpen := u.studio.open
		u.mu.Unlock()
		if isOpen {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	u.mu.Lock()
	if !u.studio.open {
		u.mu.Unlock()
		t.Fatal("expected studio dialog open")
	}
	studioTree := u.buildTreeLocked()
	u.mu.Unlock()
	if err := studioTree.Validate(); err != nil {
		t.Fatalf("studio tree invalid: %v", err)
	}

	// Draw a stroke and save to vault.
	h.sendEvent(pluginapi.UIEvent{
		Rev: 3, Node: "pdf.studio.draw_canvas", Kind: pluginapi.UIEventStroke, Value: "20,40;120,80;200,60",
	})
	h.sendEvent(pluginapi.UIEvent{
		Rev: 4, Node: "pdf.studio.save_vault", Kind: pluginapi.UIEventClick,
	})

	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		u.mu.Lock()
		isOpen := u.studio.open
		vCount := 0
		if u.vault != nil {
			vCount = u.vault.Count()
		}
		u.mu.Unlock()
		if !isOpen && vCount == 1 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	u.mu.Lock()
	openAfterSave := u.studio.open
	rawNil := u.studio.rawPhoto == nil && u.studio.drawCanvas == nil
	vaultCount := u.vault.Count()
	u.mu.Unlock()
	if openAfterSave {
		t.Fatal("expected studio closed after save")
	}
	if !rawNil {
		t.Fatal("expected studio buffers released after close")
	}
	if vaultCount != 1 {
		t.Fatalf("expected 1 saved signature in vault, got %d", vaultCount)
	}
}

func TestLiveUISignPhotoDebounceAndRenderSend(t *testing.T) {
	dataDir := t.TempDir()
	assetsDir := t.TempDir()
	imgDir := t.TempDir()
	t.Setenv("MTOOLS_PLUGIN_DATA", dataDir)

	photoPath := filepath.Join(imgDir, "sig_photo.png")
	if err := os.WriteFile(photoPath, createSignTestPNGBytes(t, 240, 100), 0600); err != nil {
		t.Fatal(err)
	}

	u := NewLiveUI()
	defer func() { _ = u.Close(context.Background()) }()
	h := startPDFHarness(t, assetsDir, u)
	defer h.close()

	h.sendEvent(pluginapi.UIEvent{Rev: 1, Node: "pdf.tabs", Kind: pluginapi.UIEventSelect, Value: "sign"})
	h.sendEvent(pluginapi.UIEvent{Rev: 2, Node: "pdf.sign.vault_photo_btn", Kind: pluginapi.UIEventClick})
	h.sendEvent(pluginapi.UIEvent{Rev: 3, Node: "pdf.studio.choose_photo", Kind: pluginapi.UIEventChange, Value: photoPath})
	h.sendEvent(pluginapi.UIEvent{Rev: 4, Node: "pdf.studio.threshold", Kind: pluginapi.UIEventChange, Value: "0.75"})
	h.sendEvent(pluginapi.UIEvent{Rev: 5, Node: "pdf.studio.threshold", Kind: pluginapi.UIEventChange, Value: "0.65"})

	deadline := time.Now().Add(3 * time.Second)
	var previewRef string
	for time.Now().Before(deadline) {
		u.mu.Lock()
		previewRef = u.studio.photoPreviewRef
		u.mu.Unlock()
		if previewRef != "" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if previewRef == "" {
		t.Fatal("expected photo preview ref after debounced background removal")
	}
}

func TestLiveUISignAllPagesDedupAndLockGuard(t *testing.T) {
	dir := t.TempDir()
	pdfPath := createSamplePDF(t, dir, "multi", 3)
	assetsDir := t.TempDir()
	dataDir := t.TempDir()
	t.Setenv("MTOOLS_PLUGIN_DATA", dataDir)

	u := NewLiveUI()
	defer func() { _ = u.Close(context.Background()) }()
	h := startPDFHarness(t, assetsDir, u)
	defer h.close()

	h.sendEvent(pluginapi.UIEvent{Rev: 1, Node: "pdf.tabs", Kind: pluginapi.UIEventSelect, Value: "sign"})
	h.sendEvent(pluginapi.UIEvent{Rev: 2, Node: "pdf.sign.empty_open_pdf", Kind: pluginapi.UIEventChange, Value: pdfPath})

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		u.mu.Lock()
		loaded := u.signFile != nil && u.lastSession != nil
		u.mu.Unlock()
		if loaded {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	u.mu.Lock()
	sigImg := image.NewNRGBA(image.Rect(0, 0, 120, 48))
	for y := 0; y < 48; y++ {
		for x := 0; x < 120; x++ {
			sigImg.SetNRGBA(x, y, color.NRGBA{R: 31, G: 40, B: 34, A: 255})
		}
	}
	u.placeSignatureAtLocked(sigImg, "", 1, 50, 50, u.lastSession)
	activeID := u.activeSignID
	u.mu.Unlock()

	if activeID == "" {
		t.Fatal("expected activeSignID after placement")
	}

	// Apply to all pages -> 3 placements sharing 1 visual asset.
	h.sendEvent(pluginapi.UIEvent{Rev: 3, Node: "pdf.sign.insp_all_pages", Kind: pluginapi.UIEventClick})

	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		u.mu.Lock()
		cnt := len(u.placements)
		u.mu.Unlock()
		if cnt == 3 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	u.mu.Lock()
	if len(u.placements) != 3 {
		u.mu.Unlock()
		t.Fatalf("expected 3 placements across all pages, got %d", len(u.placements))
	}
	if len(u.visualAssets) != 1 {
		u.mu.Unlock()
		t.Fatalf("expected 1 deduplicated visual asset, got %d", len(u.visualAssets))
	}
	u.mu.Unlock()

	// Lock active placement and verify move/rotate/delete are blocked.
	h.sendEvent(pluginapi.UIEvent{Rev: 4, Node: "pdf.sign.sel_lock", Kind: pluginapi.UIEventClick})
	h.sendEvent(pluginapi.UIEvent{Rev: 5, Node: "pdf.sign.placed_" + activeID, Kind: pluginapi.UIEventDragEnd, Value: "200,200"})
	h.sendEvent(pluginapi.UIEvent{Rev: 6, Node: "pdf.sign.sel_rot_right", Kind: pluginapi.UIEventClick})
	h.sendEvent(pluginapi.UIEvent{Rev: 7, Node: "pdf.sign.sel_del", Kind: pluginapi.UIEventClick})

	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		u.mu.Lock()
		locked := len(u.placements) > 0 && u.placements[0].Locked
		u.mu.Unlock()
		if locked {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	u.mu.Lock()
	if len(u.placements) != 3 {
		u.mu.Unlock()
		t.Fatalf("expected locked placement not to be deleted, got %d", len(u.placements))
	}
	if u.placements[0].Rotation != 0 {
		u.mu.Unlock()
		t.Fatalf("expected locked placement not to rotate, got %v", u.placements[0].Rotation)
	}
	u.mu.Unlock()
}

func TestLiveUISignCrossTabHandoffAndExport(t *testing.T) {
	dir := t.TempDir()
	pdfPath := createSamplePDF(t, dir, "handoff", 1)
	outPDF := filepath.Join(dir, "handoff-signed.pdf")
	dataDir := t.TempDir()
	t.Setenv("MTOOLS_PLUGIN_DATA", dataDir)

	u := NewLiveUI()
	defer func() { _ = u.Close(context.Background()) }()

	if _, err := u.Open(context.Background(), pluginapi.UIOpenParams{
		Tool:     "pdf",
		Viewport: pluginapi.UIViewport{Width: 1180, Height: 760},
		Lang:     "en",
		Settings: map[string]string{"plugin_data_dir": dataDir},
	}, nil); err != nil {
		t.Fatal(err)
	}

	u.mu.Lock()
	u.resultOutputs = []string{pdfPath}
	u.lastGeneratedPDF = pdfPath
	u.mu.Unlock()

	if err := u.Event(context.Background(), pluginapi.UIEvent{
		Rev: 1, Node: "pdf.handoff_sign", Kind: pluginapi.UIEventClick,
	}, nil); err != nil {
		t.Fatalf("handoff event failed: %v", err)
	}

	u.mu.Lock()
	if u.activeTab != "sign" || u.signFile == nil || u.signFile.Path != pdfPath {
		u.mu.Unlock()
		t.Fatalf("expected sign tab loaded with %s, got tab=%s file=%v", pdfPath, u.activeTab, u.signFile)
	}
	sigImg := image.NewNRGBA(image.Rect(0, 0, 100, 40))
	for y := 0; y < 40; y++ {
		for x := 0; x < 100; x++ {
			sigImg.SetNRGBA(x, y, color.NRGBA{R: 31, G: 40, B: 34, A: 255})
		}
	}
	u.placeSignatureAtLocked(sigImg, "", 1, 40, 40, nil)
	u.mu.Unlock()

	if err := u.Event(context.Background(), pluginapi.UIEvent{
		Rev: 2, Node: "pdf.sign.finish_sign", Kind: pluginapi.UIEventChange, Value: outPDF,
	}, nil); err != nil {
		t.Fatalf("finish_sign failed: %v", err)
	}

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		u.mu.Lock()
		done := u.signExportDone
		expErr := u.signExportErr
		u.mu.Unlock()
		if expErr != "" {
			t.Fatalf("sign export failed: %s", expErr)
		}
		if done {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	if fi, err := os.Stat(outPDF); err != nil || fi.Size() == 0 {
		t.Fatalf("expected signed PDF at %s, err=%v", outPDF, err)
	}
}
