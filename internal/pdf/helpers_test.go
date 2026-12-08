package pdf

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"os"
	"testing"
)

func createSolidTestImage(w, h int, c color.Color) image.Image {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, c)
		}
	}
	return img
}

func createTestPNG(t *testing.T, path string, c color.Color) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, createSolidTestImage(100, 100, c)); err != nil {
		t.Fatal(err)
	}
}

func createDummyPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, createSolidTestImage(w, h, color.RGBA{R: 31, G: 40, B: 34, A: 255})); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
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
