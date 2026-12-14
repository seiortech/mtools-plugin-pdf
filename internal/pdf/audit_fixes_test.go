package pdf

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"image"
	"image/color"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestDisambiguateOfficeStemsAvoidsCollision(t *testing.T) {
	got := DisambiguateOfficeStems([]string{
		"a/Report.docx",
		"b/Report.xlsx",
		"c/Report_2.docx",
	})
	want := []string{"Report", "Report_2", "Report_2_2"}
	if len(got) != len(want) {
		t.Fatalf("len=%d, want %d: %v", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got[%d]=%q, want %q (all=%v)", i, got[i], want[i], got)
		}
	}
}

func TestIsPDFPasswordErrIgnoresPathWords(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "passwords", "encrypted.pdf")
	_, err := GetPageCount(t.Context(), missing)
	if err == nil {
		t.Fatal("expected error for missing file")
	}
	if errors.Is(err, ErrPasswordRequired) {
		t.Fatalf("missing file with 'passwords/encrypted' in path misclassified as ErrPasswordRequired: %v", err)
	}
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected os.ErrNotExist, got %v", err)
	}
}

func TestPageBitmapCacheGetNearestChecksFileModTime(t *testing.T) {
	dir := t.TempDir()
	pdfPath := filepath.Join(dir, "sample.pdf")
	if err := os.WriteFile(pdfPath, []byte("v1"), 0o644); err != nil {
		t.Fatal(err)
	}
	cache := NewPageBitmapCache(10 << 20)
	img := image.NewRGBA(image.Rect(0, 0, 10, 10))
	cache.Put(pdfPath, 1, 1.5, img)

	if _, ok := cache.GetNearest(pdfPath, 1); !ok {
		t.Fatal("expected GetNearest hit before file modification")
	}

	// Modify file size and mtime
	if err := os.WriteFile(pdfPath, []byte("v2-longer"), 0o644); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(2 * time.Second)
	_ = os.Chtimes(pdfPath, future, future)

	if _, ok := cache.GetNearest(pdfPath, 1); ok {
		t.Fatal("expected GetNearest miss after file modification")
	}
}

func TestPDFiumDownloadPreservesContextCanceled(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(100 * time.Millisecond)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	sum := sha256.Sum256([]byte("unused"))
	err := DownloadPDFiumWASMWithClient(
		ctx,
		srv.Client(),
		srv.URL,
		hex.EncodeToString(sum[:]),
		filepath.Join(t.TempDir(), "pdfium.wasm"),
		nil,
	)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
}

func TestVaultCorruptIndexBackedUp(t *testing.T) {
	dir := t.TempDir()
	sigDir := filepath.Join(dir, "signatures")
	if err := os.MkdirAll(sigDir, 0o700); err != nil {
		t.Fatal(err)
	}
	idxPath := filepath.Join(sigDir, "index.json")
	if err := os.WriteFile(idxPath, []byte("{corrupt json"), 0o600); err != nil {
		t.Fatal(err)
	}

	_ = NewSignatureVault(dir)
	if _, err := os.Stat(idxPath + ".corrupt"); err != nil {
		t.Fatalf("expected index.json.corrupt backup, got err: %v", err)
	}
}

func TestPDFiumRendererConcurrentConfigureClose(t *testing.T) {
	r := NewPDFiumRenderer()
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			r.Configure(RendererConfig{WASMPath: filepath.Join(t.TempDir(), "missing.wasm")})
			_, _ = r.PageCount(t.Context(), filepath.Join(t.TempDir(), "missing.pdf"))
		}(i)
	}
	wg.Wait()
	if err := r.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}
}

func TestPDFJobRunImagesAndCancel(t *testing.T) {
	dir := t.TempDir()
	img := filepath.Join(dir, "a.png")
	createTestPNG(t, img, color.RGBA{R: 10, G: 20, B: 30, A: 255})
	out := filepath.Join(dir, "out.pdf")

	j := PDFJob{
		Op:         OpImages,
		InputFiles: []string{img},
		OutputFile: out,
	}
	res, err := j.Run(t.Context(), nil)
	if err != nil {
		t.Fatalf("PDFJob OpImages failed: %v", err)
	}
	if len(res.Outputs) != 1 || res.Outputs[0] != out {
		t.Fatalf("unexpected outputs: %+v", res.Outputs)
	}

	canceledCtx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = j.Run(canceledCtx, nil)
	if !errors.Is(err, context.Canceled) && err == nil {
		t.Fatal("expected cancellation error")
	}
}
