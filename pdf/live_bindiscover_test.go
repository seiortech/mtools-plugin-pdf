package pdf

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	pdfeng "github.com/seiortech/mtools-plugin-pdf/internal/pdf"
	"github.com/seiortech/mtools-sdk/bindiscover"
	"github.com/seiortech/mtools-sdk/pluginapi"
)

type stubPDFDiscoverer struct {
	cands []bindiscover.Candidate
	delay time.Duration
}

func (s *stubPDFDiscoverer) Discover(ctx context.Context, _ bindiscover.Spec) []bindiscover.Candidate {
	if s.delay > 0 {
		select {
		case <-time.After(s.delay):
		case <-ctx.Done():
			return nil
		}
	}
	return s.cands
}

func waitPDFDetectIdle(t *testing.T, u *LiveUI) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		u.mu.Lock()
		busy := u.detectingOffice
		u.mu.Unlock()
		if !busy {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for soffice detect")
}

func TestLiveOfficeAutoDetectZeroOneAndMultipleCandidates(t *testing.T) {
	dataDir := t.TempDir()
	settingsFile := filepath.Join(dataDir, "settings.json")
	if err := os.WriteFile(settingsFile, []byte(`{"office_engine":"auto"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	u := NewLiveUI()
	defer func() { _ = u.Close(context.Background()) }()
	if _, err := u.Open(context.Background(), pluginapi.UIOpenParams{
		Settings: map[string]string{pluginapi.SettingPluginDataDir: dataDir},
	}, nil); err != nil {
		t.Fatalf("Open: %v", err)
	}

	// 0 candidates -> inline error
	sd := &stubPDFDiscoverer{}
	u.SetDiscoverer(sd)
	if err := u.Event(context.Background(), pluginapi.UIEvent{Node: "pdf.office.detect_btn", Kind: pluginapi.UIEventClick}, nil); err != nil {
		t.Fatal(err)
	}
	waitPDFDetectIdle(t, u)
	u.mu.Lock()
	if u.detectModalOpen || !strings.Contains(u.inlineError, "No LibreOffice") {
		u.mu.Unlock()
		t.Fatalf("expected zero-match error, got modal=%v err=%q", u.detectModalOpen, u.inlineError)
	}
	u.mu.Unlock()

	// 1 candidate -> auto-applied & persisted without clobbering office_engine
	so1 := filepath.Join(t.TempDir(), "soffice")
	_ = os.WriteFile(so1, []byte("bin"), 0o755)
	sd.cands = []bindiscover.Candidate{{Path: so1, Source: bindiscover.SourceSystem, Version: "24.8"}}
	if err := u.Event(context.Background(), pluginapi.UIEvent{Node: "pdf.office.detect_btn", Kind: pluginapi.UIEventClick}, nil); err != nil {
		t.Fatal(err)
	}
	waitPDFDetectIdle(t, u)
	u.mu.Lock()
	if u.sofficePath != filepath.Clean(so1) {
		u.mu.Unlock()
		t.Fatalf("expected sofficePath=%q, got %q", so1, u.sofficePath)
	}
	u.mu.Unlock()

	raw, err := os.ReadFile(settingsFile)
	if err != nil {
		t.Fatal(err)
	}
	var parsed map[string]any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatal(err)
	}
	if parsed["office_engine"] != "auto" || parsed["soffice_path"] != filepath.Clean(so1) {
		t.Fatalf("unexpected settings.json: %v", parsed)
	}

	// >1 candidates -> modal opens, select & apply
	so2 := filepath.Join(t.TempDir(), "soffice2")
	_ = os.WriteFile(so2, []byte("bin2"), 0o755)
	sd.cands = []bindiscover.Candidate{
		{Path: so1, Source: bindiscover.SourceSystem, Version: "24.8"},
		{Path: so2, Source: bindiscover.SourceHomebrew, Version: "24.8"},
	}
	if err := u.Event(context.Background(), pluginapi.UIEvent{Node: "pdf.office.detect_btn", Kind: pluginapi.UIEventClick}, nil); err != nil {
		t.Fatal(err)
	}
	waitPDFDetectIdle(t, u)
	u.mu.Lock()
	if !u.detectModalOpen {
		u.mu.Unlock()
		t.Fatalf("expected detect modal open")
	}
	tree := u.buildTreeLocked()
	u.mu.Unlock()
	if err := tree.Validate(); err != nil {
		t.Fatalf("detect modal tree invalid: %v", err)
	}

	if err := u.Event(context.Background(), pluginapi.UIEvent{Node: "pdf.detect_select", Kind: pluginapi.UIEventSelect, Value: "1"}, nil); err != nil {
		t.Fatal(err)
	}
	if err := u.Event(context.Background(), pluginapi.UIEvent{Node: "pdf.detect_apply", Kind: pluginapi.UIEventClick}, nil); err != nil {
		t.Fatal(err)
	}
	u.mu.Lock()
	if u.detectModalOpen || u.sofficePath != filepath.Clean(so2) {
		u.mu.Unlock()
		t.Fatalf("expected sofficePath=%q, got %q", so2, u.sofficePath)
	}
	u.mu.Unlock()
}

func TestImagesTabOmitsPDFiumBanner(t *testing.T) {
	u := NewLiveUI()
	defer func() { _ = u.Close(context.Background()) }()
	u.mu.Lock()
	u.activeTab = "images"
	u.previewEngineErr = pdfeng.ErrPDFiumMissing
	u.previewPages = []previewPage{{}}
	tree := u.buildTreeLocked()
	u.mu.Unlock()

	if findNodeByID(tree.Root, "pdfium_engine_banner") != nil {
		t.Fatalf("expected pdfium_engine_banner omitted on images tab")
	}
}
