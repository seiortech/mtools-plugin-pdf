package pdf_test

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/seiortech/mtools-plugin-pdf/internal/pdf"
)

func createDummyPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{R: 31, G: 40, B: 34, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestSignatureVaultMax10AndPersistence(t *testing.T) {
	tmpDir := t.TempDir()
	v := pdf.NewSignatureVault(tmpDir)

	if cnt := v.Count(); cnt != 0 {
		t.Fatalf("expected 0 items, got %d", cnt)
	}

	dummy := createDummyPNG(t, 100, 50)

	// Save 10 signatures
	var savedIDs []string
	for i := 1; i <= 10; i++ {
		it, err := v.Save("Sig", "drawn", 100, 50, dummy)
		if err != nil {
			t.Fatalf("failed to save signature %d: %v", i, err)
		}
		savedIDs = append(savedIDs, it.ID)
	}

	if cnt := v.Count(); cnt != 10 {
		t.Fatalf("expected 10 items, got %d", cnt)
	}

	// 11th save must fail with ErrVaultFull
	_, err := v.Save("Sig 11", "drawn", 100, 50, dummy)
	if err != pdf.ErrVaultFull {
		t.Fatalf("expected ErrVaultFull on 11th save, got: %v", err)
	}

	// Retrieve one
	it, data, err := v.Get(savedIDs[0])
	if err != nil {
		t.Fatalf("failed to get signature: %v", err)
	}
	if it.ID != savedIDs[0] || len(data) == 0 {
		t.Fatalf("unexpected signature item data: %+v", it)
	}

	// Delete one
	if err := v.Delete(savedIDs[0]); err != nil {
		t.Fatalf("failed to delete signature: %v", err)
	}
	if cnt := v.Count(); cnt != 9 {
		t.Fatalf("expected 9 items after delete, got %d", cnt)
	}

	// Now can save again
	newIt, err := v.Save("New Slot", "photo", 120, 60, dummy)
	if err != nil {
		t.Fatalf("expected successful save in freed slot, got: %v", err)
	}
	if v.Count() != 10 {
		t.Fatalf("expected 10 items after save, got %d", v.Count())
	}

	// Test persistence across instances
	v2 := pdf.NewSignatureVault(tmpDir)
	if v2.Count() != 10 {
		t.Fatalf("expected reloaded vault to have 10 items, got %d", v2.Count())
	}
	_, data2, err := v2.Get(newIt.ID)
	if err != nil || len(data2) == 0 {
		t.Fatalf("failed to get signature from reloaded vault: %v", err)
	}
}

func TestSignatureVaultLegacyMigration(t *testing.T) {
	root := t.TempDir()
	legacyRoot := filepath.Join(root, "com.mtools.pdfsign")
	legacyVault := pdf.NewSignatureVault(legacyRoot)
	dummy := createDummyPNG(t, 80, 40)

	it1, err := legacyVault.Save("Legacy 1", "drawn", 80, 40, dummy)
	if err != nil {
		t.Fatal(err)
	}
	it2, err := legacyVault.Save("Legacy 2", "photo", 80, 40, dummy)
	if err != nil {
		t.Fatal(err)
	}

	legacySigDir := filepath.Join(legacyRoot, "signatures")

	// 1. Migrate into empty target vault.
	targetRoot := filepath.Join(root, "com.mtools.pdf")
	v := pdf.NewSignatureVault(targetRoot)
	n, err := v.MigrateLegacyVaultIfEmpty(legacySigDir)
	if err != nil {
		t.Fatalf("MigrateLegacyVaultIfEmpty failed: %v", err)
	}
	if n != 2 || v.Count() != 2 {
		t.Fatalf("expected 2 migrated signatures, got n=%d count=%d", n, v.Count())
	}
	if _, b, err := v.Get(it1.ID); err != nil || len(b) == 0 {
		t.Fatalf("expected migrated signature %s, err=%v", it1.ID, err)
	}
	if _, b, err := v.Get(it2.ID); err != nil || len(b) == 0 {
		t.Fatalf("expected migrated signature %s, err=%v", it2.ID, err)
	}

	// 2. Subsequent migration call is a no-op when target vault already has items.
	n2, err := v.MigrateLegacyVaultIfEmpty(legacySigDir)
	if err != nil || n2 != 0 {
		t.Fatalf("expected no-op on non-empty vault, got n=%d err=%v", n2, err)
	}

	// 3. Rejects traversal IDs in legacy index.json while keeping valid ones.
	badRoot := filepath.Join(root, "bad-legacy", "signatures")
	if err := os.MkdirAll(badRoot, 0700); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(badRoot, "good_1.png"), dummy, 0600)
	badItems := []pdf.SignatureItem{
		{ID: "../escape", Name: "Bad", SourceKind: "drawn", Width: 10, Height: 10, CreatedAt: time.Now()},
		{ID: "good_1", Name: "Good", SourceKind: "drawn", Width: 80, Height: 40, CreatedAt: time.Now()},
	}
	rawIdx, _ := json.Marshal(badItems)
	_ = os.WriteFile(filepath.Join(badRoot, "index.json"), rawIdx, 0600)

	v3 := pdf.NewSignatureVault(filepath.Join(root, "com.mtools.pdf.3"))
	n3, err := v3.MigrateLegacyVaultIfEmpty(badRoot)
	if err != nil || n3 != 1 {
		t.Fatalf("expected only 1 valid migrated item, got n=%d err=%v", n3, err)
	}
	if _, _, err := v3.Get("../escape"); err == nil {
		t.Fatal("expected traversal ID to be rejected")
	}

	// 4. Missing legacy dir is a silent no-op.
	v4 := pdf.NewSignatureVault(filepath.Join(root, "com.mtools.pdf.4"))
	if n4, err := v4.MigrateLegacyVaultIfEmpty(filepath.Join(root, "does-not-exist", "signatures")); err != nil || n4 != 0 {
		t.Fatalf("expected missing legacy dir to return 0, nil; got n=%d err=%v", n4, err)
	}
}
