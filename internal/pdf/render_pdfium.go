//go:build !darwin || pdfium

package pdf

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/klippa-app/go-pdfium"
	pdfium_errors "github.com/klippa-app/go-pdfium/errors"
	"github.com/klippa-app/go-pdfium/requests"
	"github.com/klippa-app/go-pdfium/responses"
	"github.com/klippa-app/go-pdfium/webassembly"
	"github.com/seiortech/mtools-sdk/pluginapi"
	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
	"github.com/tetratelabs/wazero/experimental"
)

const pdfiumMaxDimPx = defaultRenderMaxDimPx

var wasmMagic = []byte{0x00, 'a', 's', 'm'}

// PDFiumRenderer renders PDF pages on non-macOS platforms using an external pdfium.wasm module
// loaded into go-pdfium's wazero WebAssembly runtime. Documents are streamed via FileReader
// (FPDF_LoadCustomDocument) so large PDFs are never copied into Go heap or WASM linear memory.
type PDFiumRenderer struct {
	mu        sync.Mutex
	initMu    sync.Mutex
	cfg       RendererConfig
	pool      pdfium.Pool
	poolPath  string
	poolErr   error
	compCache wazero.CompilationCache
	fallback  *FallbackRenderer
}

// NewPDFiumRenderer creates a new PDFiumRenderer.
func NewPDFiumRenderer() *PDFiumRenderer {
	return &PDFiumRenderer{
		fallback: &FallbackRenderer{},
	}
}

// Configure updates the external pdfium.wasm path and compilation cache directory.
// Changing the WASM path resets any existing pool so the next render reloads it.
func (r *PDFiumRenderer) Configure(cfg RendererConfig) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.poolErr = nil
	if cfg == r.cfg {
		return
	}
	r.cfg = cfg
	if r.pool != nil && cfg.WASMPath != r.poolPath {
		_ = r.pool.Close()
		r.pool = nil
		r.poolPath = ""
	}
	if r.compCache != nil && cfg.CacheDir != "" {
		_ = r.compCache.Close(context.Background())
		r.compCache = nil
	}
}

// Close releases the underlying PDFium pool and compilation cache resources.
func (r *PDFiumRenderer) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	var err error
	if r.pool != nil {
		err = r.pool.Close()
		r.pool = nil
		r.poolPath = ""
	}
	if r.compCache != nil {
		if cErr := r.compCache.Close(context.Background()); err == nil && cErr != nil {
			err = cErr
		}
		r.compCache = nil
	}
	r.poolErr = nil
	return err
}

func openPDFiumStream(instance pdfium.Pdfium, pdfPath string) (*os.File, *responses.OpenDocument, error) {
	f, err := os.Open(pdfPath)
	if err != nil {
		return nil, nil, fmt.Errorf("open pdf %s: %w", pdfPath, err)
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, nil, fmt.Errorf("stat pdf %s: %w", pdfPath, err)
	}
	if info.IsDir() || info.Size() <= 0 {
		_ = f.Close()
		return nil, nil, fmt.Errorf("empty or invalid pdf %s", pdfPath)
	}

	doc, err := instance.OpenDocument(&requests.OpenDocument{
		FileReader:     f,
		FileReaderSize: info.Size(),
	})
	if err != nil {
		_ = f.Close()
		return nil, nil, wrapOpenDocErr(pdfPath, err)
	}
	return f, doc, nil
}

// CheckEngine verifies that a preview engine (pdfium.wasm or pdftoppm) is configured
// without initializing the WebAssembly runtime.
func (r *PDFiumRenderer) CheckEngine() error {
	r.mu.Lock()
	wasmPath := r.cfg.WASMPath
	r.mu.Unlock()

	if wasmPath == "" {
		if _, err := FindPdftoppmPath(); err == nil {
			return nil
		}
		return ErrPDFiumMissing
	}
	info, err := os.Stat(wasmPath)
	if err != nil {
		if _, lookErr := FindPdftoppmPath(); lookErr == nil {
			return nil
		}
		if os.IsNotExist(err) {
			return ErrPDFiumMissing
		}
		return fmt.Errorf("%w: %v", ErrPDFiumInvalid, err)
	}
	if info.IsDir() || info.Size() < 8 {
		if _, lookErr := FindPdftoppmPath(); lookErr == nil {
			return nil
		}
		return ErrPDFiumInvalid
	}
	return nil
}

func wrapOpenDocErr(pdfPath string, err error) error {
	if errors.Is(err, pdfium_errors.ErrPassword) || strings.Contains(strings.ToLower(err.Error()), "password") {
		return fmt.Errorf("open pdf %s: %w: %v", filepath.Base(pdfPath), ErrPasswordRequired, err)
	}
	return fmt.Errorf("open pdf %s: %w", filepath.Base(pdfPath), err)
}

func (r *PDFiumRenderer) getInstance(ctx context.Context, pool pdfium.Pool) (pdfium.Pdfium, error) {
	getCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	return pool.GetInstanceWithContext(getCtx)
}

func (r *PDFiumRenderer) PageCount(ctx context.Context, pdfPath string) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	pool, poolErr := r.ensurePool(ctx)
	if poolErr != nil {
		return r.fallback.PageCount(ctx, pdfPath)
	}
	instance, err := r.getInstance(ctx, pool)
	if err != nil {
		return 0, fmt.Errorf("acquire pdfium instance: %w", err)
	}
	defer instance.Close()

	f, doc, err := openPDFiumStream(instance, pdfPath)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	defer func() {
		_, _ = instance.FPDF_CloseDocument(&requests.FPDF_CloseDocument{Document: doc.Document})
	}()

	resp, err := instance.FPDF_GetPageCount(&requests.FPDF_GetPageCount{Document: doc.Document})
	if err != nil {
		return 0, fmt.Errorf("get page count %s: %w", pdfPath, err)
	}
	return resp.PageCount, nil
}

// AllPageDimensions reads every page's visual dimensions in points in a single document open.
func (r *PDFiumRenderer) AllPageDimensions(ctx context.Context, pdfPath string) ([]PageDim, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	pool, poolErr := r.ensurePool(ctx)
	if poolErr != nil {
		return r.fallback.AllPageDimensions(ctx, pdfPath)
	}
	instance, err := r.getInstance(ctx, pool)
	if err != nil {
		return nil, fmt.Errorf("acquire pdfium instance: %w", err)
	}
	defer instance.Close()

	f, doc, err := openPDFiumStream(instance, pdfPath)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	defer func() {
		_, _ = instance.FPDF_CloseDocument(&requests.FPDF_CloseDocument{Document: doc.Document})
	}()

	countResp, err := instance.FPDF_GetPageCount(&requests.FPDF_GetPageCount{Document: doc.Document})
	if err != nil {
		return nil, fmt.Errorf("get page count %s: %w", pdfPath, err)
	}
	if countResp.PageCount <= 0 {
		return nil, nil
	}
	out := make([]PageDim, countResp.PageCount)
	for i := 0; i < countResp.PageCount; i++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		sizeResp, err := instance.FPDF_GetPageSizeByIndexF(&requests.FPDF_GetPageSizeByIndexF{
			Document: doc.Document,
			Index:    i,
		})
		if err != nil {
			return nil, fmt.Errorf("get page %d dimensions: %w", i+1, err)
		}
		out[i] = PageDim{
			Width:  float64(sizeResp.Size.Width),
			Height: float64(sizeResp.Size.Height),
		}
	}
	return out, nil
}

func (r *PDFiumRenderer) PageDimensions(ctx context.Context, pdfPath string, pageNum int) (float64, float64, error) {
	if err := ctx.Err(); err != nil {
		return 0, 0, err
	}
	if pageNum < 1 {
		return 0, 0, ErrPageOutOfRange
	}
	pool, poolErr := r.ensurePool(ctx)
	if poolErr != nil {
		return r.fallback.PageDimensions(ctx, pdfPath, pageNum)
	}
	instance, err := r.getInstance(ctx, pool)
	if err != nil {
		return 0, 0, fmt.Errorf("acquire pdfium instance: %w", err)
	}
	defer instance.Close()

	f, doc, err := openPDFiumStream(instance, pdfPath)
	if err != nil {
		return 0, 0, err
	}
	defer f.Close()
	defer func() {
		_, _ = instance.FPDF_CloseDocument(&requests.FPDF_CloseDocument{Document: doc.Document})
	}()

	countResp, err := instance.FPDF_GetPageCount(&requests.FPDF_GetPageCount{Document: doc.Document})
	if err != nil {
		return 0, 0, fmt.Errorf("get page count %s: %w", pdfPath, err)
	}
	if pageNum > countResp.PageCount {
		return 0, 0, ErrPageOutOfRange
	}

	sizeResp, err := instance.FPDF_GetPageSizeByIndexF(&requests.FPDF_GetPageSizeByIndexF{
		Document: doc.Document,
		Index:    pageNum - 1,
	})
	if err != nil {
		return 0, 0, fmt.Errorf("get page %d dimensions: %w", pageNum, err)
	}
	return float64(sizeResp.Size.Width), float64(sizeResp.Size.Height), nil
}

func buildPDFiumWebAssemblyConfig(wasmBytes []byte, cache wazero.CompilationCache) webassembly.Config {
	cfg := webassembly.Config{
		MinIdle:      0,
		MaxIdle:      1,
		MaxTotal:     2,
		ReuseWorkers: true,
		FSConfig:     wazero.NewFSConfig(), // Empty WASI FS: zero host filesystem access
		WASM:         wasmBytes,
		Stdout:       io.Discard,
		Stderr:       io.Discard,
	}
	if cache != nil {
		cfg.RuntimeConfig = wazero.NewRuntimeConfig().
			WithCoreFeatures(api.CoreFeaturesV2 | experimental.CoreFeaturesExceptionHandling).
			WithCompilationCache(cache)
	}
	return cfg
}

func (r *PDFiumRenderer) ensurePool(ctx context.Context) (pdfium.Pool, error) {
	r.mu.Lock()
	if r.pool != nil {
		p := r.pool
		r.mu.Unlock()
		return p, nil
	}
	if r.poolErr != nil && !errors.Is(r.poolErr, ErrPDFiumMissing) {
		err := r.poolErr
		r.mu.Unlock()
		return nil, err
	}
	cfgSnapshot := r.cfg
	r.mu.Unlock()

	r.initMu.Lock()
	defer r.initMu.Unlock()

	r.mu.Lock()
	if r.pool != nil {
		p := r.pool
		r.mu.Unlock()
		return p, nil
	}
	cfgSnapshot = r.cfg
	r.mu.Unlock()

	wasmPath := cfgSnapshot.WASMPath
	if wasmPath == "" {
		return nil, ErrPDFiumMissing
	}

	fi, statErr := os.Stat(wasmPath)
	if statErr != nil {
		if os.IsNotExist(statErr) {
			return nil, fmt.Errorf("%w: %s", ErrPDFiumMissing, filepath.Base(wasmPath))
		}
		err := fmt.Errorf("%w: stat %s: %v", ErrPDFiumInvalid, filepath.Base(wasmPath), statErr)
		r.mu.Lock()
		r.poolErr = err
		r.mu.Unlock()
		return nil, err
	}
	if !fi.Mode().IsRegular() || fi.Size() < 8 || fi.Size() > maxPDFiumWASMBytes {
		err := fmt.Errorf("%w: invalid file size or type", ErrPDFiumInvalid)
		r.mu.Lock()
		r.poolErr = err
		r.mu.Unlock()
		return nil, err
	}

	log := pluginapi.LoggerFromContext(ctx).With("component", "pdfium")
	start := time.Now()
	wasmBytes, err := os.ReadFile(wasmPath)
	if err != nil {
		err = fmt.Errorf("%w: read %s: %v", ErrPDFiumInvalid, filepath.Base(wasmPath), err)
		r.mu.Lock()
		r.poolErr = err
		r.mu.Unlock()
		return nil, err
	}
	if len(wasmBytes) < len(wasmMagic) || !bytes.Equal(wasmBytes[:len(wasmMagic)], wasmMagic) {
		err = fmt.Errorf("%w: %s is not a valid WebAssembly module", ErrPDFiumInvalid, filepath.Base(wasmPath))
		r.mu.Lock()
		r.poolErr = err
		r.mu.Unlock()
		return nil, err
	}

	var cache wazero.CompilationCache
	if cfgSnapshot.CacheDir != "" {
		if mkErr := os.MkdirAll(cfgSnapshot.CacheDir, 0o755); mkErr == nil {
			if c, cacheErr := wazero.NewCompilationCacheWithDir(cfgSnapshot.CacheDir); cacheErr == nil {
				cache = c
			}
		}
	}

	cfg := buildPDFiumWebAssemblyConfig(wasmBytes, cache)
	pool, err := webassembly.InitWithWASM(cfg)
	if err != nil {
		if cache != nil {
			_ = cache.Close(context.Background())
		}
		wrapped := fmt.Errorf("%w: %v", ErrPDFiumInvalid, err)
		r.mu.Lock()
		r.poolErr = wrapped
		r.mu.Unlock()
		log.Error("pdfium wasm init failed", "err", pluginapi.RedactString(err.Error()))
		return nil, wrapped
	}

	r.mu.Lock()
	if r.pool != nil {
		// Another caller or Configure race initialized first.
		_ = pool.Close()
		if cache != nil {
			_ = cache.Close(context.Background())
		}
		p := r.pool
		r.mu.Unlock()
		return p, nil
	}
	r.pool = pool
	r.poolPath = wasmPath
	r.poolErr = nil
	r.compCache = cache
	r.mu.Unlock()

	log.Info("pdfium wasm pool initialized", "cached", cache != nil, "duration_ms", time.Since(start).Milliseconds())
	return pool, nil
}

func (r *PDFiumRenderer) RenderPage(ctx context.Context, pdfPath string, pageNum int, scale float64) (image.Image, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if pageNum < 1 {
		return nil, ErrPageOutOfRange
	}
	if math.IsNaN(scale) || math.IsInf(scale, 0) || scale <= 0 {
		scale = 1.0
	}

	pool, poolErr := r.ensurePool(ctx)
	if poolErr != nil {
		if _, lookErr := FindPdftoppmPath(); lookErr == nil {
			return r.fallback.RenderPage(ctx, pdfPath, pageNum, scale)
		}
		pluginapi.LoggerFromContext(ctx).With("component", "renderer").Warn("pdfium pool unavailable", "file", filepath.Base(pdfPath), "err", pluginapi.RedactString(poolErr.Error()))
		return nil, poolErr
	}

	instance, err := r.getInstance(ctx, pool)
	if err != nil {
		pluginapi.LoggerFromContext(ctx).With("component", "renderer").Warn("pdfium acquire instance failed", "err", pluginapi.RedactString(err.Error()))
		return nil, fmt.Errorf("acquire pdfium instance: %w", err)
	}
	defer instance.Close()

	if err := ctx.Err(); err != nil {
		return nil, err
	}

	f, doc, err := openPDFiumStream(instance, pdfPath)
	if err != nil {
		pluginapi.LoggerFromContext(ctx).With("component", "renderer").Warn("pdfium open document failed", "file", filepath.Base(pdfPath), "err", pluginapi.RedactString(err.Error()))
		return nil, err
	}
	defer f.Close()
	defer func() {
		_, _ = instance.FPDF_CloseDocument(&requests.FPDF_CloseDocument{Document: doc.Document})
	}()

	countResp, err := instance.FPDF_GetPageCount(&requests.FPDF_GetPageCount{Document: doc.Document})
	if err != nil {
		return nil, fmt.Errorf("get page count %s: %w", filepath.Base(pdfPath), err)
	}
	if pageNum > countResp.PageCount {
		return nil, ErrPageOutOfRange
	}

	var wPt, hPt float64
	if sizeResp, dimErr := instance.FPDF_GetPageSizeByIndexF(&requests.FPDF_GetPageSizeByIndexF{
		Document: doc.Document,
		Index:    pageNum - 1,
	}); dimErr == nil {
		wPt = float64(sizeResp.Size.Width)
		hPt = float64(sizeResp.Size.Height)
	}
	effectiveScale := computeAdaptiveRenderScale(scale, wPt, hPt, pdfiumMaxDimPx, defaultRenderMaxPixels)
	dpi := int(math.Round(72.0 * effectiveScale))
	if dpi < 36 {
		dpi = 36
	}

	log := pluginapi.LoggerFromContext(ctx).With("component", "pdfium")
	start := time.Now()
	resp, err := instance.RenderPageInDPI(&requests.RenderPageInDPI{
		Page: requests.Page{
			ByIndex: &requests.PageByIndex{
				Document: doc.Document,
				Index:    pageNum - 1,
			},
		},
		DPI:        dpi,
		RenderForm: true,
		Document:   &doc.Document,
	})
	if err != nil {
		return nil, fmt.Errorf("render page %d: %w", pageNum, err)
	}
	defer resp.Cleanup()

	if resp.Result.RenderedImage == nil {
		return nil, fmt.Errorf("render page %d: empty image", pageNum)
	}
	log.Debug("rendered page", "file", filepath.Base(pdfPath), "page", pageNum, "dpi", dpi, "duration_ms", time.Since(start).Milliseconds())

	return cloneToRGBA(resp.Result.RenderedImage), nil
}

func cloneToRGBA(src image.Image) *image.RGBA {
	if rgba, ok := src.(*image.RGBA); ok {
		bounds := rgba.Bounds()
		dst := image.NewRGBA(image.Rect(0, 0, bounds.Dx(), bounds.Dy()))
		if rgba.Stride == dst.Stride {
			copy(dst.Pix, rgba.Pix)
			return dst
		}
		draw.Draw(dst, dst.Bounds(), rgba, bounds.Min, draw.Src)
		return dst
	}
	bounds := src.Bounds()
	dst := image.NewRGBA(image.Rect(0, 0, bounds.Dx(), bounds.Dy()))
	draw.Draw(dst, dst.Bounds(), src, bounds.Min, draw.Src)
	return dst
}

var (
	_ PageRenderer           = (*PDFiumRenderer)(nil)
	_ BatchDimensionRenderer = (*PDFiumRenderer)(nil)
)
