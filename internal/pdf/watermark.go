package pdf

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/pdfcpu/pdfcpu/pkg/api"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/model"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/types"
)

// WatermarkOptions configures a text or image watermark applied across PDF pages.
type WatermarkOptions struct {
	Text      string
	ImagePath string
	Position  string // c, tl, tc, tr, l, r, bl, bc, br
	ColorHex  string
	Opacity   float64
	Rotation  float64
	Scale     float64
	FontSize  int
	OnTop     bool
	Pages     []string
}

// ApplyWatermark stamps a text or image watermark onto selected pages (all pages when empty).
func ApplyWatermark(ctx context.Context, inFile, outFile string, opts WatermarkOptions) error {
	if strings.TrimSpace(inFile) == "" {
		return ErrEmptyInput
	}
	if strings.TrimSpace(outFile) == "" {
		return ErrMissingOutput
	}
	if strings.TrimSpace(opts.Text) == "" && strings.TrimSpace(opts.ImagePath) == "" {
		return ErrEmptyInput
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	pos := strings.TrimSpace(opts.Position)
	if pos == "" {
		pos = "c"
	}
	col := strings.TrimSpace(opts.ColorHex)
	if col == "" {
		col = "#4B5563"
	}
	op := opts.Opacity
	if op <= 0 {
		op = 0.25
	} else if op < 0.05 {
		op = 0.05
	} else if op > 1.0 {
		op = 1.0
	}
	sc := opts.Scale
	if sc <= 0 {
		sc = 0.8
	} else if sc < 0.1 {
		sc = 0.1
	} else if sc > 3.0 {
		sc = 3.0
	}
	pts := opts.FontSize
	if pts <= 0 {
		pts = 36
	}

	outDir := filepath.Dir(outFile)
	if err := os.MkdirAll(outDir, 0755); err != nil {
		return fmt.Errorf("create destination directory: %w", err)
	}
	staging, err := os.MkdirTemp(outDir, ".mtools-wm-*")
	if err != nil {
		return fmt.Errorf("create staging directory: %w", err)
	}
	defer os.RemoveAll(staging)

	conf := model.NewStatelessConfiguration()
	stagedOut := filepath.Join(staging, "watermarked.pdf")

	if strings.TrimSpace(opts.Text) != "" {
		desc := fmt.Sprintf("pos:%s, opacity:%.2f, rot:%.1f, scale:%.2f rel, points:%d, fillcolor:%s", pos, op, opts.Rotation, sc, pts, col)
		if err := api.AddTextWatermarksFile(ctx, inFile, stagedOut, opts.Pages, opts.OnTop, opts.Text, desc, conf); err != nil {
			if isPDFPasswordErr(err) {
				return fmt.Errorf("%w (%w)", ErrPasswordRequired, err)
			}
			return err
		}
	} else {
		desc := fmt.Sprintf("pos:%s, opacity:%.2f, rot:%.1f, scale:%.2f rel", pos, op, opts.Rotation, sc)
		if err := api.AddImageWatermarksFile(ctx, inFile, stagedOut, opts.Pages, opts.OnTop, opts.ImagePath, desc, conf); err != nil {
			if isPDFPasswordErr(err) {
				return fmt.Errorf("%w (%w)", ErrPasswordRequired, err)
			}
			return err
		}
	}
	return replaceFileAtomic(stagedOut, outFile)
}

// BatesOptions configures sequential Bates numbering stamps.
type BatesOptions struct {
	Prefix   string
	Suffix   string
	Position string
	ColorHex string
	StartNum int
	Digits   int
	FontSize int
}

// ApplyBatesNumbering stamps sequential Bates labels onto every page of inFile.
func ApplyBatesNumbering(ctx context.Context, inFile, outFile string, opts BatesOptions) error {
	if strings.TrimSpace(inFile) == "" {
		return ErrEmptyInput
	}
	if strings.TrimSpace(outFile) == "" {
		return ErrMissingOutput
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	pageCount, err := GetPageCount(ctx, inFile)
	if err != nil {
		return err
	}
	if pageCount <= 0 {
		return ErrEmptyInput
	}

	digits := opts.Digits
	if digits <= 0 {
		digits = 6
	}
	startNum := opts.StartNum
	if startNum < 0 {
		startNum = 1
	}
	pos := strings.TrimSpace(opts.Position)
	if pos == "" {
		pos = "br"
	}
	col := strings.TrimSpace(opts.ColorHex)
	if col == "" {
		col = "#1E221D"
	}
	pts := opts.FontSize
	if pts <= 0 {
		pts = 10
	}

	conf := model.NewStatelessConfiguration()
	desc := fmt.Sprintf("pos:%s, off:-18 14, opacity:0.90, rot:0, scale:1.0 abs, points:%d, fillcolor:%s", pos, pts, col)
	wmMap := make(map[int]*model.Watermark, pageCount)
	for p := 1; p <= pageCount; p++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		numStr := fmt.Sprintf("%0*d", digits, startNum+(p-1))
		label := opts.Prefix + numStr + opts.Suffix
		wm, err := api.TextWatermark(ctx, label, desc, true, false, types.POINTS, conf)
		if err != nil {
			return err
		}
		wmMap[p] = wm
	}

	outDir := filepath.Dir(outFile)
	if err := os.MkdirAll(outDir, 0755); err != nil {
		return fmt.Errorf("create destination directory: %w", err)
	}
	staging, err := os.MkdirTemp(outDir, ".mtools-bates-*")
	if err != nil {
		return fmt.Errorf("create staging directory: %w", err)
	}
	defer os.RemoveAll(staging)

	stagedOut := filepath.Join(staging, "bates.pdf")
	if err := api.AddWatermarksMapFile(ctx, inFile, stagedOut, wmMap, conf); err != nil {
		if isPDFPasswordErr(err) {
			return fmt.Errorf("%w (%w)", ErrPasswordRequired, err)
		}
		return err
	}
	return replaceFileAtomic(stagedOut, outFile)
}
