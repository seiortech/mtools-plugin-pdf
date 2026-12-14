package pdf

import (
	"testing"

	pdfeng "github.com/seiortech/mtools-plugin-pdf/internal/pdf"
	"github.com/seiortech/mtools-sdk/pluginapi"
)

func TestWave4AllSevenTabsAndSubModesValidate(t *testing.T) {
	u := makeWave3LiveUIWithPDF(t, 3)
	u.presets = pdfeng.NewPresetStore(t.TempDir())
	defer func() { _ = u.Close(t.Context()) }()

	u.mu.Lock()
	u.organizeFile = &liveFileItem{Path: "org.pdf", Name: "org.pdf", PageCount: 3}
	u.initOrganizeOpsLocked(3)
	u.protectFile = &liveFileItem{Path: "prot.pdf", Name: "prot.pdf", PageCount: 3}
	u.textFile = &liveFileItem{Path: "txt.pdf", Name: "txt.pdf", PageCount: 3}
	u.compareFileA = &liveFileItem{Path: "a.pdf", Name: "a.pdf", PageCount: 3}
	u.compareFileB = &liveFileItem{Path: "b.pdf", Name: "b.pdf", PageCount: 3}
	u.mu.Unlock()

	tabs := []string{"merge", "split", "organize", "convert", "protect", "compare", "sign"}
	for _, tab := range tabs {
		if err := u.Event(t.Context(), pluginapi.UIEvent{Rev: 1, Node: "pdf.tabs", Kind: pluginapi.UIEventSelect, Value: tab}, nil); err != nil {
			t.Fatalf("switch to %s: %v", tab, err)
		}
		u.mu.Lock()
		tree := u.buildTreeLocked()
		u.mu.Unlock()
		if err := tree.Validate(); err != nil {
			t.Fatalf("tab %s tree.Validate: %v", tab, err)
		}
	}

	// Sub-modes in Convert & Protect
	for _, sub := range []string{"images", "office", "text_ocr"} {
		_ = u.Event(t.Context(), pluginapi.UIEvent{Rev: 1, Node: "pdf.tabs", Kind: pluginapi.UIEventSelect, Value: "convert"}, nil)
		_ = u.Event(t.Context(), pluginapi.UIEvent{Rev: 1, Node: "pdf.convert.subtabs", Kind: pluginapi.UIEventSelect, Value: sub}, nil)
		u.mu.Lock()
		tree := u.buildTreeLocked()
		u.mu.Unlock()
		if err := tree.Validate(); err != nil {
			t.Fatalf("convert/%s tree.Validate: %v", sub, err)
		}
	}

	for _, sub := range []string{"optimize", "password", "watermark", "redact", "forms"} {
		_ = u.Event(t.Context(), pluginapi.UIEvent{Rev: 1, Node: "pdf.tabs", Kind: pluginapi.UIEventSelect, Value: "protect"}, nil)
		_ = u.Event(t.Context(), pluginapi.UIEvent{Rev: 1, Node: "pdf.protect.subtabs", Kind: pluginapi.UIEventSelect, Value: sub}, nil)
		u.mu.Lock()
		tree := u.buildTreeLocked()
		u.mu.Unlock()
		if err := tree.Validate(); err != nil {
			t.Fatalf("protect/%s tree.Validate: %v", sub, err)
		}
	}

	// Batch Queue rail view validates
	_ = u.Event(t.Context(), pluginapi.UIEvent{Rev: 1, Node: "pdf.queue_toggle", Kind: pluginapi.UIEventClick}, nil)
	u.mu.Lock()
	qTree := u.buildTreeLocked()
	u.mu.Unlock()
	if err := qTree.Validate(); err != nil {
		t.Fatalf("queue rail tree.Validate: %v", err)
	}
}

func TestWave4LegacyTabAliasesAndOrganizeUndo(t *testing.T) {
	u := NewLiveUI()
	defer func() { _ = u.Close(t.Context()) }()

	// Legacy "images" and "office" tab selection routes to "convert" sub-modes
	_ = u.Event(t.Context(), pluginapi.UIEvent{Rev: 1, Node: "pdf.tabs", Kind: pluginapi.UIEventSelect, Value: "images"}, nil)
	u.mu.Lock()
	if u.activeTab != "convert" || u.convertSubMode != "images" {
		u.mu.Unlock()
		t.Fatalf("expected convert/images, got %s/%s", u.activeTab, u.convertSubMode)
	}
	u.mu.Unlock()

	_ = u.Event(t.Context(), pluginapi.UIEvent{Rev: 1, Node: "pdf.tabs", Kind: pluginapi.UIEventSelect, Value: "office"}, nil)
	u.mu.Lock()
	if u.activeTab != "convert" || u.convertSubMode != "office" {
		u.mu.Unlock()
		t.Fatalf("expected convert/office, got %s/%s", u.activeTab, u.convertSubMode)
	}

	// Organize operations + drag-reorder + undo
	u.activeTab = "organize"
	u.organizeFile = &liveFileItem{Path: "org.pdf", Name: "org.pdf", PageCount: 3}
	u.initOrganizeOpsLocked(3)
	u.mu.Unlock()

	_ = u.Event(t.Context(), pluginapi.UIEvent{Rev: 1, Node: "pdf.organize.item.0.rotr", Kind: pluginapi.UIEventClick}, nil)
	_ = u.Event(t.Context(), pluginapi.UIEvent{Rev: 1, Node: "pdf.organize.item.1.blank", Kind: pluginapi.UIEventClick}, nil)
	_ = u.Event(t.Context(), pluginapi.UIEvent{Rev: 1, Node: "pdf.organize.item.2", Kind: pluginapi.UIEventDrop, Value: "org:0|5,5"}, nil)

	u.mu.Lock()
	if len(u.organizeOps) != 4 || u.organizeOps[2].RotateDeg != 90 {
		u.mu.Unlock()
		t.Fatalf("unexpected organizeOps: %+v", u.organizeOps)
	}
	u.mu.Unlock()

	// Undo drag-reorder
	_ = u.Event(t.Context(), pluginapi.UIEvent{Rev: 1, Node: "pdf.root", Kind: pluginapi.UIEventShortcut, Value: "Mod+Z"}, nil)
	u.mu.Lock()
	if u.organizeOps[0].RotateDeg != 90 {
		u.mu.Unlock()
		t.Fatalf("expected undo to restore rotated page 0, got %+v", u.organizeOps)
	}
	u.mu.Unlock()
}

func TestWave4ProtectPresetsRedactSignProAndBatchQueue(t *testing.T) {
	u := makeWave3LiveUIWithPDF(t, 2)
	u.presets = pdfeng.NewPresetStore(t.TempDir())
	defer func() { _ = u.Close(t.Context()) }()

	u.mu.Lock()
	u.outputDir = t.TempDir()
	u.protectFile = &liveFileItem{Path: "prot.pdf", Name: "prot.pdf", PageCount: 2}
	u.activeTab = "protect"
	u.protectSubMode = "redact"
	u.mu.Unlock()

	// Redact add/delete + undo
	_ = u.Event(t.Context(), pluginapi.UIEvent{Rev: 1, Node: "pdf.redact.add_box", Kind: pluginapi.UIEventClick}, nil)
	u.mu.Lock()
	if len(u.redactBoxes) != 1 {
		u.mu.Unlock()
		t.Fatalf("expected 1 redact box, got %d", len(u.redactBoxes))
	}
	u.mu.Unlock()
	_ = u.Event(t.Context(), pluginapi.UIEvent{Rev: 1, Node: "pdf.root", Kind: pluginapi.UIEventShortcut, Value: "Mod+Z"}, nil)
	u.mu.Lock()
	if len(u.redactBoxes) != 0 {
		u.mu.Unlock()
		t.Fatalf("expected undo to remove redact box, got %d", len(u.redactBoxes))
	}

	// Watermark preset save & apply
	u.protectSubMode = "watermark"
	u.wmText = "DRAFT COPY"
	u.mu.Unlock()
	_ = u.Event(t.Context(), pluginapi.UIEvent{Rev: 1, Node: "pdf.preset.name", Kind: pluginapi.UIEventChange, Value: "Draft"}, nil)
	_ = u.Event(t.Context(), pluginapi.UIEvent{Rev: 1, Node: "pdf.preset.save", Kind: pluginapi.UIEventClick}, nil)
	if len(u.presets.List("watermark")) != 1 {
		t.Fatalf("expected 1 saved preset")
	}

	// Batch Queue add & clear
	_ = u.Event(t.Context(), pluginapi.UIEvent{Rev: 1, Node: "pdf.queue.add_current", Kind: pluginapi.UIEventClick}, nil)
	u.mu.Lock()
	if len(u.batchQueue) != 1 {
		u.mu.Unlock()
		t.Fatalf("expected 1 queued job, got %d", len(u.batchQueue))
	}
	u.mu.Unlock()
	_ = u.Event(t.Context(), pluginapi.UIEvent{Rev: 1, Node: "pdf.queue.clear", Kind: pluginapi.UIEventClick}, nil)
	u.mu.Lock()
	if len(u.batchQueue) != 0 {
		u.mu.Unlock()
		t.Fatalf("expected 0 queued jobs after clear, got %d", len(u.batchQueue))
	}

	// Sign Pro Quick Stamp + Audit Trail toggle
	u.activeTab = "sign"
	u.mu.Unlock()
	_ = u.Event(t.Context(), pluginapi.UIEvent{Rev: 1, Node: "pdf.sign.stamp_approved", Kind: pluginapi.UIEventClick}, nil)
	_ = u.Event(t.Context(), pluginapi.UIEvent{Rev: 1, Node: "pdf.sign.audit_trail_toggle", Kind: pluginapi.UIEventChange, Value: "true"}, nil)
	u.mu.Lock()
	if len(u.placements) != 1 || !u.signAuditTrail {
		u.mu.Unlock()
		t.Fatalf("expected 1 stamp placement & audit trail enabled, got placements=%d audit=%v", len(u.placements), u.signAuditTrail)
	}
	u.mu.Unlock()
}
