package pdf

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/png"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"

	"github.com/pdfcpu/pdfcpu/pkg/api"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/model"
	"github.com/seiortech/mtools-sdk/pluginapi"
)

const maxFallbackRenderBytes = 32 << 20 // 32 MiB stdout cap for pdftoppm

type limitedBuffer struct {
	buf      bytes.Buffer
	limit    int
	exceeded bool
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	if l.buf.Len()+len(p) > l.limit {
		l.exceeded = true
		return 0, errors.New("render output exceeded limit")
	}
	return l.buf.Write(p)
}

// FallbackRenderer provides PDF dimension parsing and image rendering on non-macOS or headless platforms.
type FallbackRenderer struct{}

func (r *FallbackRenderer) PageCount(ctx context.Context, pdfPath string) (int, error) {
	f, err := os.Open(pdfPath)
	if err != nil {
		return 0, fmt.Errorf("open pdf %s: %w", filepath.Base(pdfPath), err)
	}
	defer f.Close()
	n, err := api.PageCount(ctx, f, model.NewStatelessConfiguration())
	if err != nil && isPDFPasswordErr(err) {
		return 0, fmt.Errorf("%w (%w)", ErrPasswordRequired, err)
	}
	return n, err
}

// AllPageDimensions reads every page's visual CropBox (fallback MediaBox) dimensions in points in a single pdfcpu pass.
func (r *FallbackRenderer) AllPageDimensions(ctx context.Context, pdfPath string) ([]PageDim, error) {
	f, err := os.Open(pdfPath)
	if err != nil {
		return nil, fmt.Errorf("open pdf %s: %w", filepath.Base(pdfPath), err)
	}
	defer f.Close()
	boxes, err := api.Boxes(ctx, f, nil, model.NewStatelessConfiguration())
	if err != nil {
		if isPDFPasswordErr(err) {
			return nil, fmt.Errorf("%w (%w)", ErrPasswordRequired, err)
		}
		return nil, fmt.Errorf("read pdf dimensions %s: %w", filepath.Base(pdfPath), err)
	}
	out := make([]PageDim, len(boxes))
	for i, pb := range boxes {
		rect := pb.CropBox()
		if rect == nil {
			rect = pb.MediaBox()
		}
		if rect == nil {
			continue
		}
		w, h := rect.Width(), rect.Height()
		rot := ((pb.Rot % 360) + 360) % 360
		if rot == 90 || rot == 270 {
			w, h = h, w
		}
		out[i] = PageDim{Width: w, Height: h}
	}
	return out, nil
}

func (r *FallbackRenderer) PageDimensions(ctx context.Context, pdfPath string, pageNum int) (float64, float64, error) {
	if pageNum < 1 {
		return 0, 0, ErrPageOutOfRange
	}
	dims, err := r.AllPageDimensions(ctx, pdfPath)
	if err != nil {
		return 0, 0, err
	}
	if pageNum > len(dims) {
		return 0, 0, ErrPageOutOfRange
	}
	d := dims[pageNum-1]
	return d.Width, d.Height, nil
}

func (r *FallbackRenderer) RenderPage(ctx context.Context, pdfPath string, pageNum int, scale float64) (image.Image, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if pageNum < 1 {
		return nil, ErrPageOutOfRange
	}
	if math.IsNaN(scale) || math.IsInf(scale, 0) || scale <= 0 {
		scale = 1.0
	}

	dimChecked := false
	var dimErrCached error
	if pdftoppmPath, err := FindPdftoppmPath(); err == nil {
		var wPt, hPt float64
		w, h, dimErr := r.PageDimensions(ctx, pdfPath, pageNum)
		dimChecked = true
		dimErrCached = dimErr
		if dimErr == nil {
			wPt, hPt = w, h
		}
		effScale := computeAdaptiveRenderScale(scale, wPt, hPt, defaultRenderMaxDimPx, defaultRenderMaxPixels)
		dpi := int(math.Round(72.0 * effScale))
		if dpi < 36 {
			dpi = 36
		}
		if dpi > 300 {
			dpi = 300
		}
		inArg := pdfPath
		if abs, absErr := filepath.Abs(pdfPath); absErr == nil {
			inArg = abs
		}
		cmd := exec.CommandContext(ctx, pdftoppmPath,
			"-png",
			"-f", strconv.Itoa(pageNum),
			"-l", strconv.Itoa(pageNum),
			"-r", strconv.Itoa(dpi),
			"--",
			inArg,
			"-",
		)
		prepareCommand(cmd)
		setCmdHideWindow(cmd)
		cmd.Env = restrictedSubprocessEnv()
		out := &limitedBuffer{limit: maxFallbackRenderBytes}
		cmd.Stdout = out
		if err := cmd.Run(); err == nil && !out.exceeded {
			raw := out.buf.Bytes()
			if cfg, cfgErr := png.DecodeConfig(bytes.NewReader(raw)); cfgErr == nil && cfg.Width > 0 && cfg.Height > 0 && int64(cfg.Width)*int64(cfg.Height) <= defaultRenderMaxPixels {
				if img, decErr := png.Decode(bytes.NewReader(raw)); decErr == nil {
					return img, nil
				}
			}
		} else if ctx.Err() != nil {
			return nil, ctx.Err()
		} else if err != nil {
			pluginapi.LoggerFromContext(ctx).With("component", "renderer").Debug("pdftoppm fallback failed", "page", pageNum, "err", pluginapi.RedactString(err.Error()))
		}
	}

	if dimChecked {
		if dimErrCached != nil {
			return nil, dimErrCached
		}
		return nil, ErrNoPreviewEngine
	}
	if _, _, err := r.PageDimensions(ctx, pdfPath, pageNum); err != nil {
		return nil, err
	}
	return nil, ErrNoPreviewEngine
}

var (
	_ PageRenderer           = (*FallbackRenderer)(nil)
	_ BatchDimensionRenderer = (*FallbackRenderer)(nil)
)
