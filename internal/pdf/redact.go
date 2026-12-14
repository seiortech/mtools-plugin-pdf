package pdf

import (
	"context"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/pdfcpu/pdfcpu/pkg/api"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/model"
)

// RedactionBox defines an irreversible opaque redaction rectangle on a 1-based page (PDF points from top-left).
type RedactionBox struct {
	Page  int
	X     float64
	Y     float64
	W     float64
	H     float64
	Label string
}

// RedactPDF permanently removes underlying content on redacted pages by rasterizing affected pages
// with solid opaque black boxes, while keeping unredacted pages as crisp vector pages.
func RedactPDF(ctx context.Context, inFile, outFile string, renderer PageRenderer, boxes []RedactionBox, dpi float64) error {
	if strings.TrimSpace(inFile) == "" {
		return ErrEmptyInput
	}
	if strings.TrimSpace(outFile) == "" {
		return ErrMissingOutput
	}
	if renderer == nil {
		return ErrNoPreviewEngine
	}
	if len(boxes) == 0 {
		return ErrInvalidRange
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if dpi <= 0 {
		dpi = 200
	} else if dpi < 100 {
		dpi = 100
	} else if dpi > 300 {
		dpi = 300
	}

	pageCount, err := GetPageCount(ctx, inFile)
	if err != nil {
		return err
	}
	if pageCount <= 0 {
		return ErrEmptyInput
	}

	byPage := make(map[int][]RedactionBox)
	for _, b := range boxes {
		if b.Page < 1 || b.Page > pageCount {
			return fmt.Errorf("%w: redaction page %d out of range [1,%d]", ErrInvalidRange, b.Page, pageCount)
		}
		if math.IsNaN(b.X) || math.IsInf(b.X, 0) || math.IsNaN(b.Y) || math.IsInf(b.Y, 0) ||
			math.IsNaN(b.W) || math.IsInf(b.W, 0) || math.IsNaN(b.H) || math.IsInf(b.H, 0) ||
			b.W <= 0 || b.H <= 0 {
			return fmt.Errorf("%w: invalid redaction box dimensions", ErrInvalidRange)
		}
		byPage[b.Page] = append(byPage[b.Page], b)
	}

	outDir := filepath.Dir(outFile)
	if err := os.MkdirAll(outDir, 0755); err != nil {
		return fmt.Errorf("create destination directory: %w", err)
	}
	staging, err := os.MkdirTemp(outDir, ".mtools-redact-*")
	if err != nil {
		return fmt.Errorf("create staging directory: %w", err)
	}
	defer os.RemoveAll(staging)

	conf := model.NewStatelessConfiguration()
	scale := dpi / 72.0
	stepFiles := make([]string, 0, pageCount)

	for p := 1; p <= pageCount; p++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		stepPDF := filepath.Join(staging, fmt.Sprintf("page_%04d.pdf", p))
		pageBoxes := byPage[p]
		if len(pageBoxes) == 0 {
			if err := api.CollectFile(ctx, inFile, stepPDF, []string{strconv.Itoa(p)}, conf); err != nil {
				if isPDFPasswordErr(err) {
					return fmt.Errorf("%w (%w)", ErrPasswordRequired, err)
				}
				return err
			}
			stepFiles = append(stepFiles, stepPDF)
			continue
		}

		pw, ph, err := renderer.PageDimensions(ctx, inFile, p)
		if err != nil || pw <= 0 || ph <= 0 {
			pw, ph = 595.28, 841.89
		}
		img, err := renderer.RenderPage(ctx, inFile, p, scale)
		if err != nil {
			return err
		}
		bounds := img.Bounds()
		rgba := image.NewNRGBA(image.Rect(0, 0, bounds.Dx(), bounds.Dy()))
		draw.Draw(rgba, rgba.Bounds(), img, bounds.Min, draw.Src)

		sx := float64(bounds.Dx()) / pw
		sy := float64(bounds.Dy()) / ph
		for _, box := range pageBoxes {
			x0 := max(0, int(math.Floor(box.X*sx)))
			y0 := max(0, int(math.Floor(box.Y*sy)))
			x1 := min(bounds.Dx(), int(math.Ceil((box.X+box.W)*sx)))
			y1 := min(bounds.Dy(), int(math.Ceil((box.Y+box.H)*sy)))
			if x1 <= x0 || y1 <= y0 {
				continue
			}
			rect := image.Rect(x0, y0, x1, y1)
			draw.Draw(rgba, rect, image.NewUniform(color.NRGBA{0, 0, 0, 255}), image.Point{}, draw.Src)
			if lbl := strings.TrimSpace(box.Label); lbl != "" && (x1-x0) >= 24 && (y1-y0) >= 14 {
				drawBitmapTextCentered(rgba, rect, lbl, color.NRGBA{255, 255, 255, 255}, 1)
			}
		}

		pngPath := filepath.Join(staging, fmt.Sprintf("page_%04d.png", p))
		f, err := os.Create(pngPath)
		if err != nil {
			return err
		}
		encErr := png.Encode(f, rgba)
		closeErr := f.Close()
		if encErr != nil {
			return encErr
		}
		if closeErr != nil {
			return closeErr
		}
		if err := ImagesToPDF(ctx, []string{pngPath}, stepPDF); err != nil {
			return err
		}
		stepFiles = append(stepFiles, stepPDF)
	}

	if len(stepFiles) == 1 {
		return replaceFileAtomic(stepFiles[0], outFile)
	}
	stagedOut := filepath.Join(staging, "redacted.pdf")
	if err := MergePDFs(ctx, stepFiles, stagedOut); err != nil {
		return err
	}
	return replaceFileAtomic(stagedOut, outFile)
}
