package pdf

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	pdfeng "github.com/seiortech/mtools-plugin-pdf/internal/pdf"
	"github.com/seiortech/mtools-sdk/pluginapi"
)

func TestLiveUIRailCollapseWithHistoryOpenNoDuplicateIDs(t *testing.T) {
	u := NewLiveUI()
	defer func() { _ = u.Close(t.Context()) }()

	u.mu.Lock()
	u.historyOpen = true
	u.viewportW = 1180
	tree := u.buildTreeLocked()
	u.mu.Unlock()
	if err := tree.Validate(); err != nil {
		t.Fatalf("initial tree validate: %v", err)
	}

	// Simulate collapsing the rail while history was open.
	if err := u.Event(t.Context(), pluginapi.UIEvent{Rev: 1, Node: "pdf.rail_toggle", Kind: pluginapi.UIEventClick}, nil); err != nil {
		t.Fatalf("rail_toggle event: %v", err)
	}
	u.mu.Lock()
	tree = u.buildTreeLocked()
	u.mu.Unlock()
	if err := tree.Validate(); err != nil {
		t.Fatalf("collapsed + history tree validate failed: %v", err)
	}
}

func TestLiveUIStudioDrawCanvasOrderEraserAndShortcuts(t *testing.T) {
	u := NewLiveUI()
	defer func() { _ = u.Close(t.Context()) }()

	u.mu.Lock()
	u.viewportW = 1180
	u.openStudioLocked(studioModeDraw, nil)
	u.studio.drawPreviewRef = "asset:draw_test.png"
	u.studio.eraser = true
	tree := u.buildTreeLocked()
	u.mu.Unlock()

	if err := tree.Validate(); err != nil {
		t.Fatalf("studio tree validate: %v", err)
	}

	contentNode := findNodeByID(tree.Root, "pdf.studio.content")
	if contentNode == nil {
		t.Fatal("expected pdf.studio.content inside pdf.studio.dlg")
	}
	cProps, err := pluginapi.DecodeProps[pluginapi.UIContainerProps](*contentNode)
	if err != nil {
		t.Fatalf("unmarshal content props: %v", err)
	}
	if len(cProps.Shortcuts) == 0 {
		t.Fatal("expected shortcuts attached to pdf.studio.content inside blocking dialog")
	}

	canvasNode := findNodeByID(tree.Root, "pdf.studio.draw_canvas")
	if canvasNode == nil {
		t.Fatal("expected pdf.studio.draw_canvas")
	}
	cv, err := pluginapi.DecodeProps[pluginapi.UICanvasProps](*canvasNode)
	if err != nil {
		t.Fatalf("unmarshal canvas props: %v", err)
	}
	if cv.Src != "" {
		t.Fatalf("expected draw_canvas Src to be empty (image must be in Ops after rect), got %q", cv.Src)
	}
	if cv.BrushColor != "" || cv.BrushWidth != 14 {
		t.Fatalf("expected eraser BrushColor='' and BrushWidth=14, got color=%q width=%v", cv.BrushColor, cv.BrushWidth)
	}
	rectIdx, imgIdx := -1, -1
	for i, op := range cv.Ops {
		if op.Kind == "rect" && rectIdx == -1 {
			rectIdx = i
		}
		if op.Kind == "image" && op.Src == "asset:draw_test.png" {
			imgIdx = i
		}
	}
	if rectIdx < 0 || imgIdx <= rectIdx {
		t.Fatalf("expected image op after rect op, got rectIdx=%d imgIdx=%d", rectIdx, imgIdx)
	}
}

func TestLiveUIViewportScrollDoesNotCorruptViewportW(t *testing.T) {
	u := NewLiveUI()
	defer func() { _ = u.Close(t.Context()) }()

	u.mu.Lock()
	u.viewportW = 960
	u.handleViewportScrollLocked("0,120,620,700", nil)
	if u.viewportW != 960 {
		u.mu.Unlock()
		t.Fatalf("viewportW corrupted by scroll: got %v, want 960", u.viewportW)
	}
	if u.previewPaneW != 620 {
		u.mu.Unlock()
		t.Fatalf("previewPaneW = %v, want 620", u.previewPaneW)
	}
	u.mu.Unlock()
}

func TestLiveUIClearBumpsStageGenAndCloseSafePhotoDebounce(t *testing.T) {
	u := NewLiveUI()
	u.mu.Lock()
	before := u.stageGen
	u.mu.Unlock()

	_ = u.Event(t.Context(), pluginapi.UIEvent{Rev: 1, Node: "pdf.merge.clear", Kind: pluginapi.UIEventClick}, nil)
	u.mu.Lock()
	after := u.stageGen
	u.mu.Unlock()
	if after <= before {
		t.Fatalf("expected merge.clear to bump stageGen (%d -> %d)", before, after)
	}

	_ = u.Close(t.Context())
	u.mu.Lock()
	u.schedulePhotoPreviewLocked(nil)
	u.mu.Unlock()
}

func TestLiveUIAllCodeLocaleKeysExistInENAndID(t *testing.T) {
	enRaw, err := os.ReadFile(filepath.Join("locales", "en.json"))
	if err != nil {
		t.Fatalf("read en.json: %v", err)
	}
	idRaw, err := os.ReadFile(filepath.Join("locales", "id.json"))
	if err != nil {
		t.Fatalf("read id.json: %v", err)
	}
	var enDoc, idDoc struct {
		Strings map[string]string `json:"strings"`
	}
	if err := json.Unmarshal(enRaw, &enDoc); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(idRaw, &idDoc); err != nil {
		t.Fatal(err)
	}

	re := regexp.MustCompile(`u\.t\("([^"]+)"`)
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range re.FindAllStringSubmatch(string(raw), -1) {
			key := m[1]
			if _, ok := enDoc.Strings[key]; !ok {
				t.Errorf("%s references key %q missing in locales/en.json", f, key)
			}
			if _, ok := idDoc.Strings[key]; !ok {
				t.Errorf("%s references key %q missing in locales/id.json", f, key)
			}
		}
	}
	_ = pdfeng.ErrVaultFull
}
