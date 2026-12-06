package pdf

import (
	"context"
	"encoding/json"
	"image"
	"image/color"
	"os"
	"path/filepath"
	"strings"
	"testing"

	pdfeng "github.com/seiortech/mtools-plugin-pdf/internal/pdf"
	"github.com/seiortech/mtools-sdk/pluginapi"
)

func walkUINodes(n pluginapi.UINode, fn func(pluginapi.UINode)) {
	fn(n)
	for _, ch := range n.Children {
		walkUINodes(ch, fn)
	}
}

func assertTreeAuditInvariants(t *testing.T, tree pluginapi.UITree, label string) {
	t.Helper()
	if err := tree.Validate(); err != nil {
		t.Fatalf("[%s] UITree.Validate failed: %v", label, err)
	}

	var check func(n pluginapi.UINode, parentSurface string)
	check = func(n pluginapi.UINode, parentSurface string) {
		curSurface := parentSurface
		switch n.Kind {
		case pluginapi.UINodeColumn, pluginapi.UINodeRow, pluginapi.UINodeScroll, pluginapi.UINodeStack:
			var cp pluginapi.UIContainerProps
			if b, err := json.Marshal(n.Props); err == nil {
				_ = json.Unmarshal(b, &cp)
				if cp.Surface != "" {
					curSurface = cp.Surface
				}
			}
		case pluginapi.UINodeText:
			var tp pluginapi.UITextProps
			if b, err := json.Marshal(n.Props); err == nil {
				_ = json.Unmarshal(b, &tp)
				if curSurface == "field_support" && tp.Variant == "on_field" {
					t.Errorf("[%s] WCAG contrast violation on %s: on_field text inside field_support", label, n.ID)
				}
				if (curSurface == "paper" || curSurface == "ground") && (tp.Variant == "danger" || tp.Variant == "success") {
					t.Errorf("[%s] WCAG dark-mode contrast violation on %s: %s text inside %s", label, n.ID, tp.Variant, curSurface)
				}
			}
		case pluginapi.UINodeButton:
			var bp pluginapi.UIButtonProps
			if b, err := json.Marshal(n.Props); err == nil {
				_ = json.Unmarshal(b, &bp)
				if bp.IconOnly {
					if strings.TrimSpace(bp.Label) == "" {
						t.Errorf("[%s] IconOnly button %s missing accessible Label", label, n.ID)
					}
					if bp.Width < 32 || bp.Height < 32 {
						t.Errorf("[%s] IconOnly button %s hit target %dx%d < 32 DIP", label, n.ID, bp.Width, bp.Height)
					}
				}
			}
		}
		for _, ch := range n.Children {
			check(ch, curSurface)
		}
	}
	check(tree.Root, "ground")
}

func TestLiveUISignExportNoDuplicateNodeID(t *testing.T) {
	u := NewLiveUI()
	defer func() { _ = u.Close(context.Background()) }()

	u.mu.Lock()
	u.activeTab = "sign"
	u.signExporting = true
	u.signExportProgress = 42
	u.signExportProgressMsg = "Signing PDF..."
	u.signFile = &liveFileItem{Path: "/tmp/a.pdf", Name: "a.pdf", PageCount: 1, PageSizes: []pageSize{{W: 595, H: 842}}}
	u.rebuildPreviewLocked(nil, true)

	// Expanded right panel
	u.railCollapsed = false
	treeExpanded := u.buildTreeLocked()
	u.mu.Unlock()
	assertTreeAuditInvariants(t, treeExpanded, "sign_export_expanded")

	// Collapsed right panel
	u.mu.Lock()
	u.railCollapsed = true
	treeCollapsed := u.buildTreeLocked()
	u.mu.Unlock()
	assertTreeAuditInvariants(t, treeCollapsed, "sign_export_collapsed")
}

func TestLiveUINoUnsafeContrastAndAccessibleIcons(t *testing.T) {
	u := NewLiveUI()
	defer func() { _ = u.Close(context.Background()) }()

	u.mu.Lock()
	u.outputDir = t.TempDir()
	u.previewEngineErr = pdfeng.ErrPDFiumMissing
	u.inlineError = "Sample error message"
	u.resultMsg = "Sample success message"
	u.resultOutputs = []string{filepath.Join(u.outputDir, "out.pdf")}
	u.splitMode = "range"
	u.splitRangeErr = "Invalid range"
	u.splitSpanErr = "Invalid span"
	u.signErrMsg = "Sample sign error"
	u.signExportDone = true
	u.signExportPath = filepath.Join(u.outputDir, "signed.pdf")
	u.signFile = &liveFileItem{Path: filepath.Join(u.outputDir, "doc.pdf"), Name: "doc.pdf", PageCount: 2, PageSizes: []pageSize{{W: 595, H: 842}, {W: 595, H: 842}}}
	u.placements = []pdfeng.PlacedSignature{{
		ID: "sig1", Page: 1, X: 20, Y: 20, Width: 100, Height: 40, Opacity: 1,
		Image: image.NewNRGBA(image.Rect(0, 0, 20, 10)),
	}}
	u.activeSignID = "sig1"

	for _, tab := range []string{"merge", "split", "images", "office", "sign"} {
		u.activeTab = tab
		u.rebuildPreviewLocked(nil, true)
		tree := u.buildTreeLocked()
		u.mu.Unlock()
		assertTreeAuditInvariants(t, tree, "tab_"+tab)
		u.mu.Lock()
	}

	// Studio Draw & Photo modes
	u.activeTab = "sign"
	u.studio.open = true
	u.studio.mode = studioModeDraw
	drawTree := u.buildTreeLocked()
	u.mu.Unlock()
	assertTreeAuditInvariants(t, drawTree, "studio_draw")

	u.mu.Lock()
	u.studio.mode = studioModePhoto
	u.studio.photoPreviewRef = "asset:studio-photo-1.png"
	photoTree := u.buildTreeLocked()
	u.mu.Unlock()
	assertTreeAuditInvariants(t, photoTree, "studio_photo")
}

func TestLiveUIResponsiveBreakpoints(t *testing.T) {
	u := NewLiveUI()
	defer func() { _ = u.Close(context.Background()) }()

	for _, size := range []struct {
		w, h       int
		expectHide bool
	}{
		{1600, 900, false},
		{1180, 760, false},
		{900, 700, false},
		{700, 520, true},
	} {
		u.mu.Lock()
		u.viewportW = float64(size.w)
		u.viewportH = float64(size.h)
		tree := u.buildTreeLocked()
		u.mu.Unlock()
		assertTreeAuditInvariants(t, tree, "vp")

		hasToggle := false
		walkUINodes(tree.Root, func(n pluginapi.UINode) {
			if n.ID == "pdf.rail_toggle" {
				hasToggle = true
			}
		})
		if size.expectHide && hasToggle {
			t.Errorf("expected pdf.rail_toggle hidden at width %d", size.w)
		}
		if !size.expectHide && !hasToggle {
			t.Errorf("expected pdf.rail_toggle visible at width %d", size.w)
		}
	}
}

func TestLiveUIPropTruncationTraversalAndPagination(t *testing.T) {
	if got := normalizePDFName("../../evil/path/secret.pdf", "merged.pdf"); got != "secret.pdf" {
		t.Fatalf("normalizePDFName traversal failed: got %q", got)
	}
	if got := normalizePDFName("..", "merged.pdf"); got != "merged.pdf" {
		t.Fatalf("normalizePDFName dotdot failed: got %q", got)
	}

	u := NewLiveUI()
	defer func() { _ = u.Close(context.Background()) }()
	longName := strings.Repeat("a", 500) + ".pdf"
	u.mu.Lock()
	u.activeTab = "merge"
	for i := 0; i < 65; i++ {
		u.mergeFiles = append(u.mergeFiles, liveFileItem{
			Path:      filepath.Join(t.TempDir(), longName),
			Name:      longName,
			SizeStr:   "1.0 MB",
			PageCount: 1,
			PageSizes: []pageSize{{W: 595, H: 842}},
		})
	}
	tree := u.buildTreeLocked()
	u.mu.Unlock()
	assertTreeAuditInvariants(t, tree, "paginated_long_names")

	rowCount := 0
	hasPager := false
	walkUINodes(tree.Root, func(n pluginapi.UINode) {
		if strings.HasPrefix(n.ID, "pdf.merge.item.") && strings.HasSuffix(n.ID, ".rm") {
			rowCount++
		}
		if n.ID == "pdf.merge.pager" {
			hasPager = true
		}
	})
	if rowCount != fileListPageSize || !hasPager {
		t.Fatalf("expected %d paginated rows + pager, got rows=%d pager=%v", fileListPageSize, rowCount, hasPager)
	}
}

func TestLiveUII18nParityAndNoMissingKeys(t *testing.T) {
	type localeFile struct {
		Strings map[string]string `json:"strings"`
	}
	enRaw, err := os.ReadFile(filepath.Join("locales", "en.json"))
	if err != nil {
		t.Fatalf("read en.json: %v", err)
	}
	idRaw, err := os.ReadFile(filepath.Join("locales", "id.json"))
	if err != nil {
		t.Fatalf("read id.json: %v", err)
	}
	var enLoc, idLoc localeFile
	if err := json.Unmarshal(enRaw, &enLoc); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(idRaw, &idLoc); err != nil {
		t.Fatal(err)
	}
	for k, v := range enLoc.Strings {
		if strings.TrimSpace(v) == "" {
			t.Errorf("en.json key %q is empty", k)
		}
		if _, ok := idLoc.Strings[k]; !ok {
			t.Errorf("id.json missing key %q", k)
		}
	}
	for k, v := range idLoc.Strings {
		if strings.TrimSpace(v) == "" {
			t.Errorf("id.json key %q is empty", k)
		}
		if _, ok := enLoc.Strings[k]; !ok {
			t.Errorf("en.json missing key %q", k)
		}
	}
	if idLoc.Strings["pdfsign.tool_undo"] == idLoc.Strings["pdf.btn_cancel"] {
		t.Fatalf("Indonesian undo (%q) collides with cancel (%q)", idLoc.Strings["pdfsign.tool_undo"], idLoc.Strings["pdf.btn_cancel"])
	}
	_ = color.NRGBA{}
}
