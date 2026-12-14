package pdf

import (
	"context"
	"image"
	"image/color"
	"image/draw"
	"strings"
)

// CompareResult holds pixel-level visual comparison metrics and the diff image for a single page.
type CompareResult struct {
	Page        int
	PagesA      int
	PagesB      int
	Width       int
	Height      int
	DiffPixels  int
	TotalPixels int
	DiffPercent float64
	DiffImage   *image.NRGBA
}

// ComparePDFPage renders page (1-based) of fileA and fileB and produces a dimmed base + red/blue diff overlay.
func ComparePDFPage(ctx context.Context, fileA, fileB string, renderer PageRenderer, page int, dpi float64) (CompareResult, error) {
	if strings.TrimSpace(fileA) == "" || strings.TrimSpace(fileB) == "" {
		return CompareResult{}, ErrEmptyInput
	}
	if renderer == nil {
		return CompareResult{}, ErrNoPreviewEngine
	}
	if err := ctx.Err(); err != nil {
		return CompareResult{}, err
	}
	if page < 1 {
		page = 1
	}
	if dpi <= 0 {
		dpi = 144
	} else if dpi < 72 {
		dpi = 72
	} else if dpi > 240 {
		dpi = 240
	}

	pagesA, err := GetPageCount(ctx, fileA)
	if err != nil {
		return CompareResult{}, err
	}
	pagesB, err := GetPageCount(ctx, fileB)
	if err != nil {
		return CompareResult{}, err
	}

	scale := dpi / 72.0
	var imgA, imgB image.Image
	if page <= pagesA {
		imgA, err = renderer.RenderPage(ctx, fileA, page, scale)
		if err != nil {
			return CompareResult{}, err
		}
	}
	if page <= pagesB {
		imgB, err = renderer.RenderPage(ctx, fileB, page, scale)
		if err != nil {
			return CompareResult{}, err
		}
	}

	w, h := 1, 1
	if imgA != nil {
		w = max(w, imgA.Bounds().Dx())
		h = max(h, imgA.Bounds().Dy())
	}
	if imgB != nil {
		w = max(w, imgB.Bounds().Dx())
		h = max(h, imgB.Bounds().Dy())
	}

	bufA := image.NewNRGBA(image.Rect(0, 0, w, h))
	draw.Draw(bufA, bufA.Bounds(), image.NewUniform(color.NRGBA{255, 255, 255, 255}), image.Point{}, draw.Src)
	if imgA != nil {
		draw.Draw(bufA, imgA.Bounds().Sub(imgA.Bounds().Min), imgA, imgA.Bounds().Min, draw.Over)
	}

	bufB := image.NewNRGBA(image.Rect(0, 0, w, h))
	draw.Draw(bufB, bufB.Bounds(), image.NewUniform(color.NRGBA{255, 255, 255, 255}), image.Point{}, draw.Src)
	if imgB != nil {
		draw.Draw(bufB, imgB.Bounds().Sub(imgB.Bounds().Min), imgB, imgB.Bounds().Min, draw.Over)
	}

	diff := image.NewNRGBA(image.Rect(0, 0, w, h))
	diffPixels := 0
	const tol = 12

	for y := 0; y < h; y++ {
		off := y * bufA.Stride
		for x := 0; x < w; x++ {
			i := off + x*4
			ar, ag, ab := int(bufA.Pix[i]), int(bufA.Pix[i+1]), int(bufA.Pix[i+2])
			br, bg, bb := int(bufB.Pix[i]), int(bufB.Pix[i+1]), int(bufB.Pix[i+2])
			dr := ar - br
			if dr < 0 {
				dr = -dr
			}
			dg := ag - bg
			if dg < 0 {
				dg = -dg
			}
			db := ab - bb
			if db < 0 {
				db = -db
			}

			if dr <= tol && dg <= tol && db <= tol {
				// Dimmed toward white (65%)
				diff.Pix[i] = uint8((ar*35 + 255*65) / 100)
				diff.Pix[i+1] = uint8((ag*35 + 255*65) / 100)
				diff.Pix[i+2] = uint8((ab*35 + 255*65) / 100)
				diff.Pix[i+3] = 255
				continue
			}

			diffPixels++
			lumA := ar + ag + ab
			lumB := br + bg + bb
			if lumB < lumA {
				// Added / darker in B -> Red #B91C1C
				diff.Pix[i] = 0xB9
				diff.Pix[i+1] = 0x1C
				diff.Pix[i+2] = 0x1C
			} else {
				// Removed / darker in A -> Blue #1D4ED8
				diff.Pix[i] = 0x1D
				diff.Pix[i+1] = 0x4E
				diff.Pix[i+2] = 0xD8
			}
			diff.Pix[i+3] = 255
		}
	}

	total := w * h
	pct := 0.0
	if total > 0 {
		pct = (float64(diffPixels) / float64(total)) * 100.0
	}
	return CompareResult{
		Page:        page,
		PagesA:      pagesA,
		PagesB:      pagesB,
		Width:       w,
		Height:      h,
		DiffPixels:  diffPixels,
		TotalPixels: total,
		DiffPercent: pct,
		DiffImage:   diff,
	}, nil
}
