package pdf

import (
	"context"
	"errors"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"
)

type wave4StubRenderer struct {
	pages map[int]color.NRGBA
	w, h  float64
}

func (r *wave4StubRenderer) PageCount(_ context.Context, pdfPath string) (int, error) {
	return GetPageCount(context.Background(), pdfPath)
}

func (r *wave4StubRenderer) PageDimensions(_ context.Context, _ string, _ int) (float64, float64, error) {
	if r.w > 0 && r.h > 0 {
		return r.w, r.h, nil
	}
	return 200, 200, nil
}

func (r *wave4StubRenderer) RenderPage(_ context.Context, _ string, pageNum int, scale float64) (image.Image, error) {
	pw := int(max(1, r.w*scale))
	ph := int(max(1, r.h*scale))
	if r.w <= 0 || r.h <= 0 {
		pw = int(max(1, 200*scale))
		ph = int(max(1, 200*scale))
	}
	c := color.NRGBA{255, 255, 255, 255}
	if col, ok := r.pages[pageNum]; ok {
		c = col
	}
	img := image.NewNRGBA(image.Rect(0, 0, pw, ph))
	for y := 0; y < ph; y++ {
		for x := 0; x < pw; x++ {
			img.SetNRGBA(x, y, c)
		}
	}
	return img, nil
}

func makeWave4SamplePDF(t *testing.T, dir, name string, pages int) string {
	t.Helper()
	var imgFiles []string
	for i := 0; i < pages; i++ {
		img := image.NewNRGBA(image.Rect(0, 0, 120, 160))
		col := color.NRGBA{R: uint8(240 - i*30), G: 240, B: 240, A: 255}
		for y := 0; y < 160; y++ {
			for x := 0; x < 120; x++ {
				img.SetNRGBA(x, y, col)
			}
		}
		p := filepath.Join(dir, name+string(rune('a'+i))+".png")
		f, err := os.Create(p)
		if err != nil {
			t.Fatal(err)
		}
		if err := png.Encode(f, img); err != nil {
			_ = f.Close()
			t.Fatal(err)
		}
		_ = f.Close()
		imgFiles = append(imgFiles, p)
	}
	out := filepath.Join(dir, name+".pdf")
	if err := ImagesToPDF(context.Background(), imgFiles, out); err != nil {
		t.Fatalf("ImagesToPDF: %v", err)
	}
	return out
}

func TestWave4OrganizePagesReorderRotateBlank(t *testing.T) {
	dir := t.TempDir()
	inPDF := makeWave4SamplePDF(t, dir, "src", 2)
	outPDF := filepath.Join(dir, "organized.pdf")

	ops := []PageOrganizeOp{
		{SourcePage: 2, RotateDeg: 90},
		{Blank: true},
		{SourcePage: 1, RotateDeg: 0},
		{SourcePage: 1, RotateDeg: 180},
	}
	if err := OrganizePages(context.Background(), inPDF, outPDF, ops); err != nil {
		t.Fatalf("OrganizePages: %v", err)
	}
	got, err := GetPageCount(context.Background(), outPDF)
	if err != nil {
		t.Fatal(err)
	}
	if got != 4 {
		t.Fatalf("expected 4 pages, got %d", got)
	}
}

func TestWave4EnhancedSplitAndInterleavedMerge(t *testing.T) {
	dir := t.TempDir()
	inPDF := makeWave4SamplePDF(t, dir, "multi", 3)

	// No bookmarks -> ErrNoBookmarks
	_, err := SplitPDFByBookmarks(context.Background(), inPDF, filepath.Join(dir, "bm_out"))
	if !errors.Is(err, ErrNoBookmarks) {
		t.Fatalf("expected ErrNoBookmarks, got %v", err)
	}

	// Split by max size (very small limit -> 1 page per chunk)
	chunks, err := SplitPDFByMaxSizeMB(context.Background(), inPDF, filepath.Join(dir, "sz_out"), 0.001)
	if err != nil {
		t.Fatalf("SplitPDFByMaxSizeMB: %v", err)
	}
	if len(chunks) != 3 {
		t.Fatalf("expected 3 chunks, got %d", len(chunks))
	}

	// Interleaved merge with reverseBack
	front := makeWave4SamplePDF(t, dir, "front", 2)
	back := makeWave4SamplePDF(t, dir, "back", 2)
	interOut := filepath.Join(dir, "interleaved.pdf")
	if err := MergePDFsInterleaved(context.Background(), front, back, interOut, true); err != nil {
		t.Fatalf("MergePDFsInterleaved: %v", err)
	}
	got, err := GetPageCount(context.Background(), interOut)
	if err != nil || got != 4 {
		t.Fatalf("expected 4 interleaved pages, got %d (err=%v)", got, err)
	}
}

func TestWave4OptimizeProtectAndUnlock(t *testing.T) {
	dir := t.TempDir()
	inPDF := makeWave4SamplePDF(t, dir, "plain", 2)
	optPDF := filepath.Join(dir, "opt.pdf")

	rep, err := OptimizeAndScrub(context.Background(), inPDF, optPDF, OptimizeOptions{
		ScrubMetadata:    true,
		ScrubAnnotations: true,
		ScrubAttachments: true,
		ScrubBookmarks:   true,
	})
	if err != nil {
		t.Fatalf("OptimizeAndScrub: %v", err)
	}
	if rep.BeforeBytes <= 0 || rep.AfterBytes <= 0 {
		t.Fatalf("unexpected OptimizeReport: %+v", rep)
	}

	encPDF := filepath.Join(dir, "enc.pdf")
	if err := ProtectPDF(context.Background(), optPDF, encPDF, ProtectOptions{
		UserPassword:  "secret123",
		OwnerPassword: "owner456",
		AllowPrint:    true,
	}); err != nil {
		t.Fatalf("ProtectPDF: %v", err)
	}

	// Wrong password -> ErrPasswordRequired
	badOut := filepath.Join(dir, "bad_dec.pdf")
	if err := UnlockPDF(context.Background(), encPDF, badOut, "wrongpw"); !errors.Is(err, ErrPasswordRequired) {
		t.Fatalf("expected ErrPasswordRequired for wrong password, got %v", err)
	}

	// Right password -> succeeds
	decPDF := filepath.Join(dir, "dec.pdf")
	if err := UnlockPDF(context.Background(), encPDF, decPDF, "secret123"); err != nil {
		t.Fatalf("UnlockPDF: %v", err)
	}
	got, err := GetPageCount(context.Background(), decPDF)
	if err != nil || got != 2 {
		t.Fatalf("expected 2 unlocked pages, got %d (err=%v)", got, err)
	}
}

func TestWave4WatermarkAndBatesNumbering(t *testing.T) {
	dir := t.TempDir()
	inPDF := makeWave4SamplePDF(t, dir, "wm_src", 2)

	wmOut := filepath.Join(dir, "wm.pdf")
	if err := ApplyWatermark(context.Background(), inPDF, wmOut, WatermarkOptions{
		Text:     "CONFIDENTIAL",
		Opacity:  0.35,
		Rotation: 45,
		OnTop:    true,
	}); err != nil {
		t.Fatalf("ApplyWatermark: %v", err)
	}
	if n, err := GetPageCount(context.Background(), wmOut); err != nil || n != 2 {
		t.Fatalf("expected 2 watermarked pages, got %d (err=%v)", n, err)
	}

	batesOut := filepath.Join(dir, "bates.pdf")
	if err := ApplyBatesNumbering(context.Background(), wmOut, batesOut, BatesOptions{
		Prefix:   "CASE-",
		StartNum: 100,
		Digits:   5,
	}); err != nil {
		t.Fatalf("ApplyBatesNumbering: %v", err)
	}
	if n, err := GetPageCount(context.Background(), batesOut); err != nil || n != 2 {
		t.Fatalf("expected 2 Bates pages, got %d (err=%v)", n, err)
	}
}

func TestWave4RedactAndFlatten(t *testing.T) {
	dir := t.TempDir()
	inPDF := makeWave4SamplePDF(t, dir, "red_src", 2)
	stub := &wave4StubRenderer{
		w: 200,
		h: 200,
		pages: map[int]color.NRGBA{
			1: {255, 255, 255, 255},
			2: {255, 255, 255, 255},
		},
	}

	redOut := filepath.Join(dir, "redacted.pdf")
	if err := RedactPDF(context.Background(), inPDF, redOut, stub, []RedactionBox{
		{Page: 1, X: 20, Y: 20, W: 80, H: 40, Label: "REDACTED"},
	}, 144); err != nil {
		t.Fatalf("RedactPDF: %v", err)
	}
	if n, err := GetPageCount(context.Background(), redOut); err != nil || n != 2 {
		t.Fatalf("expected 2 redacted pages, got %d (err=%v)", n, err)
	}

	// Flatten lock-mode and raster-mode
	flatLock := filepath.Join(dir, "flat_lock.pdf")
	if err := FlattenPDF(context.Background(), inPDF, flatLock, nil, 0); err != nil {
		t.Fatalf("FlattenPDF lock-mode: %v", err)
	}
	flatRaster := filepath.Join(dir, "flat_raster.pdf")
	if err := FlattenPDF(context.Background(), inPDF, flatRaster, stub, 144); err != nil {
		t.Fatalf("FlattenPDF raster-mode: %v", err)
	}
	if n, err := GetPageCount(context.Background(), flatRaster); err != nil || n != 2 {
		t.Fatalf("expected 2 raster-flattened pages, got %d (err=%v)", n, err)
	}

	fields, err := ListFormFields(context.Background(), inPDF)
	if err != nil {
		t.Fatalf("ListFormFields: %v", err)
	}
	if len(fields) != 0 {
		t.Fatalf("expected 0 form fields on sample PDF, got %d", len(fields))
	}
}

func TestWave4CompareVerifyStampsAuditPresetsOCR(t *testing.T) {
	dir := t.TempDir()
	pdfA := makeWave4SamplePDF(t, dir, "cmp_a", 1)
	pdfB := makeWave4SamplePDF(t, dir, "cmp_b", 1)

	sameStub := &wave4StubRenderer{w: 100, h: 100, pages: map[int]color.NRGBA{1: {240, 240, 240, 255}}}
	sameRes, err := ComparePDFPage(context.Background(), pdfA, pdfA, sameStub, 1, 72)
	if err != nil {
		t.Fatalf("ComparePDFPage same: %v", err)
	}
	if sameRes.DiffPercent != 0 || sameRes.DiffImage == nil {
		t.Fatalf("expected 0%% diff for identical render, got %.2f%%", sameRes.DiffPercent)
	}

	// Differing page via alternating renderer
	diffRes, err := ComparePDFPage(context.Background(), pdfA, pdfB, &wave4DiffRenderer{}, 1, 72)
	if err != nil {
		t.Fatalf("ComparePDFPage diff: %v", err)
	}
	if diffRes.DiffPixels == 0 || diffRes.DiffPercent <= 0 {
		t.Fatalf("expected DiffPixels > 0, got %+v", diffRes)
	}

	// VerifyPDFSignatures on unsigned PDF -> empty slice, no error
	verifs, err := VerifyPDFSignatures(context.Background(), pdfA)
	if err != nil {
		t.Fatalf("VerifyPDFSignatures: %v", err)
	}
	if len(verifs) != 0 {
		t.Fatalf("expected 0 signatures, got %d", len(verifs))
	}

	// BuildStampImage
	stamp := BuildStampImage(StampApproved, "", true, time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC), color.RGBA{0xB9, 0x1C, 0x1C, 255})
	if stamp.Bounds().Dx() != 420 || stamp.Bounds().Dy() != 140 {
		t.Fatalf("unexpected stamp bounds: %v", stamp.Bounds())
	}

	// AppendSigningAuditTrail adds 1 page
	auditOut := filepath.Join(dir, "with_audit.pdf")
	if err := AppendSigningAuditTrail(context.Background(), pdfA, auditOut, AuditTrailRecord{
		DocumentName:   "contract.pdf",
		SignerLabel:    "Jane Doe",
		PlacementCount: 2,
		SignedPages:    []int{1},
	}); err != nil {
		t.Fatalf("AppendSigningAuditTrail: %v", err)
	}
	if n, err := GetPageCount(context.Background(), auditOut); err != nil || n != 2 {
		t.Fatalf("expected 2 pages after audit trail, got %d (err=%v)", n, err)
	}

	// PresetStore persistence + corrupt recovery
	pDir := filepath.Join(dir, "presets")
	ps := NewPresetStore(pDir)
	it, err := ps.Save("Legal Redact", "watermark", map[string]string{"text": "CONFIDENTIAL"})
	if err != nil {
		t.Fatalf("PresetStore.Save: %v", err)
	}
	ps2 := NewPresetStore(pDir)
	list := ps2.List("watermark")
	if len(list) != 1 || list[0].Name != "Legal Redact" {
		t.Fatalf("expected reloaded preset, got %+v", list)
	}
	if err := ps2.Delete(it.ID); err != nil {
		t.Fatalf("PresetStore.Delete: %v", err)
	}
	if len(ps2.List("")) != 0 {
		t.Fatal("expected empty presets after delete")
	}

	// RunOfflineOCR with non-existent tesseract path -> ErrMissingTesseract
	_, ocrErr := RunOfflineOCR(context.Background(), pdfA, sameStub, "eng", filepath.Join(dir, "no-such-tesseract"), nil)
	if !errors.Is(ocrErr, ErrMissingTesseract) {
		t.Fatalf("expected ErrMissingTesseract, got %v", ocrErr)
	}
}

type wave4DiffRenderer struct {
	calls int
}

func (r *wave4DiffRenderer) PageCount(_ context.Context, pdfPath string) (int, error) {
	return GetPageCount(context.Background(), pdfPath)
}

func (r *wave4DiffRenderer) PageDimensions(_ context.Context, _ string, _ int) (float64, float64, error) {
	return 60, 60, nil
}

func (r *wave4DiffRenderer) RenderPage(_ context.Context, _ string, _ int, _ float64) (image.Image, error) {
	r.calls++
	img := image.NewNRGBA(image.Rect(0, 0, 60, 60))
	c := color.NRGBA{255, 255, 255, 255}
	if r.calls%2 == 0 {
		c = color.NRGBA{20, 20, 20, 255}
	}
	for y := 0; y < 60; y++ {
		for x := 0; x < 60; x++ {
			img.SetNRGBA(x, y, c)
		}
	}
	return img, nil
}
