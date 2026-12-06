package pdf

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pdfcpu/pdfcpu/pkg/api"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/model"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/types"
)

func TestSplitPDFNaturalSort(t *testing.T) {
	names := []string{"doc_10.pdf", "doc_2.pdf", "doc_1.pdf", "doc_20.pdf", "doc_3.pdf"}
	// Sort using naturalLess directly and verify numeric order
	for i := 0; i < len(names); i++ {
		for j := i + 1; j < len(names); j++ {
			if naturalLess(names[j], names[i]) {
				names[i], names[j] = names[j], names[i]
			}
		}
	}
	want := []string{"doc_1.pdf", "doc_2.pdf", "doc_3.pdf", "doc_10.pdf", "doc_20.pdf"}
	for i := range want {
		if names[i] != want[i] {
			t.Fatalf("natural sort[%d] = %q, want %q (all=%v)", i, names[i], want[i], names)
		}
	}
}

func TestReplaceFileAtomicPreservesDstOnFailure(t *testing.T) {
	dir := t.TempDir()
	dst := filepath.Join(dir, "existing.pdf")
	if err := os.WriteFile(dst, []byte("precious-content"), 0o644); err != nil {
		t.Fatal(err)
	}
	missingSrc := filepath.Join(dir, "does-not-exist.tmp")
	if err := replaceFileAtomic(missingSrc, dst); err == nil {
		t.Fatal("expected replaceFileAtomic to fail when src is missing")
	}
	got, err := os.ReadFile(dst)
	if err != nil {
		t.Fatalf("existing dst was lost on failed replace: %v", err)
	}
	if string(got) != "precious-content" {
		t.Fatalf("dst content corrupted: %q", string(got))
	}
}

func TestOfficeStemDisambiguationAndIWorkBundle(t *testing.T) {
	stems := DisambiguateOfficeStems([]string{
		"/a/Report.docx",
		"/b/report.xlsx",
		"/c/Notes.pptx",
		"/d/Report.odt",
	})
	want := []string{"Report", "report_2", "Notes", "Report_3"}
	for i := range want {
		if stems[i] != want[i] {
			t.Fatalf("stem[%d] = %q, want %q", i, stems[i], want[i])
		}
	}

	// Verify darwin iWork bundle directory is allowed by ConvertOfficeToPDFWithSpec
	origGOOS := officeGOOS
	origDetect := detectOfficeEnginesFn
	origIWork := convertWithAppleIWorkFn
	defer func() {
		officeGOOS = origGOOS
		detectOfficeEnginesFn = origDetect
		convertWithAppleIWorkFn = origIWork
	}()

	officeGOOS = func() string { return "darwin" }
	detectOfficeEnginesFn = func(string) OfficeEngineStatus {
		return OfficeEngineStatus{IWorkApps: []string{"Pages"}}
	}
	var gotIn string
	convertWithAppleIWorkFn = func(_ context.Context, inAbs, outPDF string) error {
		gotIn = inAbs
		return os.WriteFile(outPDF, []byte("%PDF-1.4\n"), 0o644)
	}

	dir := t.TempDir()
	bundleDir := filepath.Join(dir, "sample.pages")
	if err := os.MkdirAll(bundleDir, 0o755); err != nil {
		t.Fatal(err)
	}
	outDir := filepath.Join(dir, "out")
	outPDF, err := ConvertOfficeToPDFWithSpec(context.Background(), OfficeConvertSpec{
		Engine:    OfficeEngineAppleIWork,
		InputFile: bundleDir,
		OutputDir: outDir,
	})
	if err != nil {
		t.Fatalf("iWork bundle conversion failed: %v", err)
	}
	if filepath.Base(gotIn) != "sample.pages" || filepath.Base(outPDF) != "sample.pdf" {
		t.Fatalf("unexpected paths: in=%q out=%q", gotIn, outPDF)
	}
}

func createMinimalTestPDF(t *testing.T, path string) {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, 120, 160))
	for y := 0; y < 160; y++ {
		for x := 0; x < 120; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: 255, G: 255, B: 255, A: 255})
		}
	}
	imgPath := filepath.Join(t.TempDir(), "page.png")
	f, err := os.Create(imgPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(f, img); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	_ = f.Close()
	if err := ImagesToPDF(context.Background(), []string{imgPath}, path); err != nil {
		t.Fatalf("ImagesToPDF: %v", err)
	}
}

func createSignatureNRGBA(c color.NRGBA) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, 40, 20))
	for y := 5; y < 15; y++ {
		for x := 5; x < 35; x++ {
			img.SetNRGBA(x, y, c)
		}
	}
	return img
}

func TestSignPDFResignAndInPlaceOverwriteAndRejectsNaN(t *testing.T) {
	dir := t.TempDir()
	pdfPath := filepath.Join(dir, "doc.pdf")
	createMinimalTestPDF(t, pdfPath)

	sig1 := createSignatureNRGBA(color.NRGBA{R: 20, G: 20, B: 20, A: 255})
	sig2 := createSignatureNRGBA(color.NRGBA{R: 20, G: 50, B: 180, A: 255})

	// Reject NaN placement
	err := SignPDF(context.Background(), SignRequest{
		InFile:  pdfPath,
		OutFile: pdfPath,
		Signatures: []PlacedSignature{{
			ID: "nan", Page: 1, X: math.NaN(), Y: 10, Width: 50, Height: 25, Opacity: 1, Image: sig1,
		}},
	}, nil)
	if !errors.Is(err, ErrInvalidPlacement) {
		t.Fatalf("expected ErrInvalidPlacement for NaN, got %v", err)
	}

	// First sign in-place (tests Windows file-handle close before replaceFileAtomic)
	if err := SignPDF(context.Background(), SignRequest{
		InFile:  pdfPath,
		OutFile: pdfPath,
		Signatures: []PlacedSignature{{
			ID: "s1", Page: 1, X: 10, Y: 10, Width: 40, Height: 20, Opacity: 1, Image: sig1,
		}},
	}, nil); err != nil {
		t.Fatalf("first in-place SignPDF failed: %v", err)
	}

	// Second sign in-place with a different signature: must NOT overwrite MToolsSig1
	if err := SignPDF(context.Background(), SignRequest{
		InFile:  pdfPath,
		OutFile: pdfPath,
		Signatures: []PlacedSignature{{
			ID: "s2", Page: 1, X: 60, Y: 60, Width: 40, Height: 20, Opacity: 1, Image: sig2,
		}},
	}, nil); err != nil {
		t.Fatalf("second in-place SignPDF failed: %v", err)
	}

	// Inspect XObjects on page 1: must have at least 2 distinct MToolsSig* entries (plus base image)
	f, err := os.Open(pdfPath)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	ctxPDF, err := api.ReadAndValidate(context.Background(), f, model.NewStatelessConfiguration())
	if err != nil {
		t.Fatalf("ReadAndValidate re-signed PDF: %v", err)
	}
	_, _, attrs, err := ctxPDF.PageDict(context.Background(), 1, false)
	if err != nil || attrs == nil || attrs.Resources == nil {
		t.Fatalf("PageDict: %v", err)
	}
	xobjObj, found := attrs.Resources.Find("XObject")
	if !found {
		t.Fatal("missing XObject dict")
	}
	xobjDict, err := ctxPDF.DereferenceDict(xobjObj)
	if err != nil {
		t.Fatal(err)
	}
	sigKeys := 0
	for k := range xobjDict {
		if strings.HasPrefix(k, "MToolsSig") {
			sigKeys++
		}
	}
	if sigKeys < 2 {
		t.Fatalf("expected >= 2 distinct MToolsSig XObjects after re-sign, got %d (%v)", sigKeys, xobjDict)
	}
}

func TestSignPDFInheritedRotateAndNonZeroCropBox(t *testing.T) {
	dir := t.TempDir()
	inPath := filepath.Join(dir, "rot_crop.pdf")
	createMinimalTestPDF(t, inPath)

	// Set non-zero CropBox LL and /Rotate 90
	f, err := os.Open(inPath)
	if err != nil {
		t.Fatal(err)
	}
	pdfCtx, err := api.ReadAndValidate(context.Background(), f, model.NewStatelessConfiguration())
	_ = f.Close()
	if err != nil {
		t.Fatal(err)
	}
	d, _, _, err := pdfCtx.PageDict(context.Background(), 1, false)
	if err != nil {
		t.Fatal(err)
	}
	crop := types.NewRectangle(20, 30, 120, 160)
	d.Update("CropBox", crop.Array())
	d.Update("Rotate", types.Integer(90))
	if err := api.WriteContextFile(context.Background(), pdfCtx, inPath); err != nil {
		t.Fatal(err)
	}

	outPath := filepath.Join(dir, "rot_crop_signed.pdf")
	sig := createSignatureNRGBA(color.NRGBA{R: 10, G: 10, B: 10, A: 255})
	if err := SignPDF(context.Background(), SignRequest{
		InFile:  inPath,
		OutFile: outPath,
		Signatures: []PlacedSignature{{
			ID: "r1", Page: 1, X: 10, Y: 10, Width: 30, Height: 15, Opacity: 1, Image: sig,
		}},
	}, nil); err != nil {
		t.Fatalf("SignPDF on rotated non-zero CropBox failed: %v", err)
	}

	outF, err := os.Open(outPath)
	if err != nil {
		t.Fatal(err)
	}
	defer outF.Close()
	outCtx, err := api.ReadAndValidate(context.Background(), outF, model.NewStatelessConfiguration())
	if err != nil {
		t.Fatalf("ReadAndValidate output: %v", err)
	}
	outD, _, outAttrs, err := outCtx.PageDict(context.Background(), 1, false)
	if err != nil {
		t.Fatal(err)
	}
	if outAttrs.Rotate != 0 {
		t.Fatalf("expected Rotate=0 after normalization, got %d", outAttrs.Rotate)
	}
	if _, hasRot := outD.Find("Rotate"); !hasRot {
		t.Fatal("expected explicit Rotate=0 entry on page dict to override inherited Rotate")
	}
}

func TestRemoveBackgroundNegativeCropAndDrawThickLineClip(t *testing.T) {
	src := image.NewNRGBA(image.Rect(0, 0, 20, 20))
	src.SetNRGBA(10, 10, color.NRGBA{R: 0, G: 0, B: 0, A: 100})

	res := RemoveBackground(src, PhotoProcessOptions{
		Threshold: 0.8,
		Contrast:  1.5,
		Crop:      NormalizedRect{X: -0.5, Y: -0.5, W: 0.5, H: 0.5},
	})
	if res == nil || res.Bounds().Dx() <= 0 {
		t.Fatal("expected valid image from RemoveBackground with negative crop")
	}

	// Source alpha modulation: semi-transparent black pixel must not become 255 opaque
	resFull := RemoveBackground(src, PhotoProcessOptions{
		Threshold: 0.8,
		Contrast:  1.5,
		Crop:      DefaultNormalizedRect(),
	})
	if gotA := resFull.NRGBAAt(10, 10).A; gotA > 110 {
		t.Fatalf("expected modulated alpha <= 110, got %d", gotA)
	}

	// Extreme coordinates must clip cleanly and return fast
	canvas := image.NewNRGBA(image.Rect(0, 0, 100, 100))
	drawThickLine(canvas, -1e9, -1e9, 1e9, 1e9, 3, color.RGBA{R: 0, G: 0, B: 0, A: 255}, false)
	drawThickLine(canvas, math.NaN(), 0, 10, 10, 3, color.RGBA{R: 0, G: 0, B: 0, A: 255}, false)
}

func TestVaultSecurityAndDeleteGuards(t *testing.T) {
	dir := t.TempDir()
	v := NewSignatureVault(dir)

	// Invalid PNG bytes rejected
	if _, err := v.Save("bad", "drawn", 10, 10, []byte("not-a-png")); !errors.Is(err, ErrInvalidVaultPNG) {
		t.Fatalf("expected ErrInvalidVaultPNG, got %v", err)
	}

	// Valid PNG
	var buf bytes.Buffer
	_ = png.Encode(&buf, createSignatureNRGBA(color.NRGBA{R: 0, G: 0, B: 0, A: 255}))
	item, err := v.Save("sig1", "drawn", 40, 20, buf.Bytes())
	if err != nil {
		t.Fatalf("Save valid PNG failed: %v", err)
	}
	if err := v.Delete(item.ID); err != nil {
		t.Fatalf("Delete failed: %v", err)
	}
	if v.Count() != 0 {
		t.Fatalf("expected count 0 after Delete, got %d", v.Count())
	}
}

func TestPDFiumConfigAndPoolRecoveryAndCacheKey(t *testing.T) {
	cfg := buildPDFiumWebAssemblyConfig([]byte{0x00, 'a', 's', 'm'}, nil)
	if !cfg.ReuseWorkers {
		t.Fatal("expected ReuseWorkers=true")
	}
	if cfg.FSConfig == nil {
		t.Fatal("expected non-nil empty FSConfig")
	}

	r := NewPDFiumRenderer()
	r.poolErr = errors.New("stale error")
	r.Configure(RendererConfig{WASMPath: ""})
	if r.poolErr != nil {
		t.Fatal("expected Configure to clear poolErr even when cfg matches")
	}

	// PageCacheKey invalidates when file changes
	p := filepath.Join(t.TempDir(), "a.pdf")
	_ = os.WriteFile(p, []byte("v1"), 0o644)
	k1 := MakePageCacheKey(p, 1, 1.0)
	time.Sleep(15 * time.Millisecond)
	_ = os.WriteFile(p, []byte("version-two-longer"), 0o644)
	k2 := MakePageCacheKey(p, 1, 1.0)
	if k1 == k2 {
		t.Fatalf("expected PageCacheKey to change after file overwrite: %+v vs %+v", k1, k2)
	}
}
