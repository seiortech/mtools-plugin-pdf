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
	poolRW    sync.RWMutex
	closed    bool
	cfgGen    uint64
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
// Changing the WASM path or cache directory resets any existing pool so the next render reloads it.
func (r *PDFiumRenderer) Configure(cfg RendererConfig) {
	r.initMu.Lock()
	defer r.initMu.Unlock()

	r.mu.Lock()
	r.poolErr = nil
	if cfg == r.cfg {
		r.mu.Unlock()
		return
	}
	oldCfg := r.cfg
	r.cfgGen++
	r.cfg = cfg

	var poolToClose pdfium.Pool
	var cacheToClose wazero.CompilationCache
	if r.pool != nil && (cfg.WASMPath != r.poolPath || cfg.CacheDir != oldCfg.CacheDir) {
		poolToClose = r.pool
		r.pool = nil
		r.poolPath = ""
		if r.compCache != nil {
			cacheToClose = r.compCache
			r.compCache = nil
		}
	} else if r.compCache != nil && cfg.CacheDir != oldCfg.CacheDir {
		cacheToClose = r.compCache
		r.compCache = nil
	}
	r.mu.Unlock()

	if poolToClose != nil || cacheToClose != nil {
		r.poolRW.Lock()
		defer r.poolRW.Unlock()
		if poolToClose != nil {
			_ = poolToClose.Close()
		}
		if cacheToClose != nil {
			_ = cacheToClose.Close(context.Background())
		}
	}
}

// Close releases the underlying PDFium pool and compilation cache resources.
func (r *PDFiumRenderer) Close() error {
	r.initMu.Lock()
	defer r.initMu.Unlock()

	r.mu.Lock()
	r.closed = true
	r.cfgGen++
	poolToClose := r.pool
	cacheToClose := r.compCache
	r.pool = nil
	r.poolPath = ""
	r.compCache = nil
	r.poolErr = nil
	r.mu.Unlock()

	r.poolRW.Lock()
	defer r.poolRW.Unlock()

	var err error
	if poolToClose != nil {
		err = poolToClose.Close()
	}
	if cacheToClose != nil {
		if cErr := cacheToClose.Close(context.Background()); err == nil && cErr != nil {
			err = cErr
		}
	}
	return err
}

func openPDFiumStream(instance pdfium.Pdfium, pdfPath string) (*os.File, *responses.OpenDocument, error) {
	base := filepath.Base(pdfPath)
	f, err := os.Open(pdfPath)
	if err != nil {
		return nil, nil, fmt.Errorf("open pdf %s: %w", base, err)
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, nil, fmt.Errorf("stat pdf %s: %w", base, err)
	}
	if info.IsDir() || info.Size() <= 0 {
		_ = f.Close()
		return nil, nil, fmt.Errorf("empty or invalid pdf %s", base)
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
	var pe *os.PathError
	if errors.Is(err, pdfium_errors.ErrPassword) || (!errors.As(err, &pe) && strings.Contains(strings.ToLower(err.Error()), "password")) {
		return fmt.Errorf("open pdf %s: %w (%w)", filepath.Base(pdfPath), ErrPasswordRequired, err)
	}
	return fmt.Errorf("open pdf %s: %w", filepath.Base(pdfPath), err)
}

func (r *PDFiumRenderer) getInstance(ctx context.Context, pool pdfium.Pool) (pdfium.Pdfium, error) {
	getCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	return pool.GetInstanceWithContext(getCtx)
}

func (r *PDFiumRenderer) withPoolInstance(ctx context.Context, fn func(pdfium.Pdfium) error) (bool, error) {
	pool, poolErr := r.ensurePool(ctx)
	if poolErr != nil {
		return false, poolErr
	}
	r.poolRW.RLock()
	defer r.poolRW.RUnlock()

	r.mu.Lock()
	if r.closed || r.pool == nil || r.pool != pool {
		closed := r.closed
		r.mu.Unlock()
		if closed {
			return false, ErrNoPreviewEngine
		}
		return false, ErrPDFiumMissing
	}
	r.mu.Unlock()

	instance, err := r.getInstance(ctx, pool)
	if err != nil {
		return true, fmt.Errorf("acquire pdfium instance: %w", err)
	}
	defer instance.Close()
	return true, fn(instance)
}

func (r *PDFiumRenderer) PageCount(ctx context.Context, pdfPath string) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	var count int
	poolOK, err := r.withPoolInstance(ctx, func(instance pdfium.Pdfium) error {
		f, doc, openErr := openPDFiumStream(instance, pdfPath)
		if openErr != nil {
			return openErr
		}
		defer f.Close()
		defer func() {
			_, _ = instance.FPDF_CloseDocument(&requests.FPDF_CloseDocument{Document: doc.Document})
		}()

		resp, countErr := instance.FPDF_GetPageCount(&requests.FPDF_GetPageCount{Document: doc.Document})
		if countErr != nil {
			return fmt.Errorf("get page count %s: %w", filepath.Base(pdfPath), countErr)
		}
		count = resp.PageCount
		return nil
	})
	if !poolOK {
		return r.fallback.PageCount(ctx, pdfPath)
	}
	if err != nil {
		return 0, err
	}
	return count, nil
}

// AllPageDimensions reads every page's visual dimensions in points in a single document open.
func (r *PDFiumRenderer) AllPageDimensions(ctx context.Context, pdfPath string) ([]PageDim, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var out []PageDim
	poolOK, err := r.withPoolInstance(ctx, func(instance pdfium.Pdfium) error {
		f, doc, openErr := openPDFiumStream(instance, pdfPath)
		if openErr != nil {
			return openErr
		}
		defer f.Close()
		defer func() {
			_, _ = instance.FPDF_CloseDocument(&requests.FPDF_CloseDocument{Document: doc.Document})
		}()

		countResp, countErr := instance.FPDF_GetPageCount(&requests.FPDF_GetPageCount{Document: doc.Document})
		if countErr != nil {
			return fmt.Errorf("get page count %s: %w", filepath.Base(pdfPath), countErr)
		}
		if countResp.PageCount <= 0 {
			return nil
		}
		dims := make([]PageDim, countResp.PageCount)
		for i := 0; i < countResp.PageCount; i++ {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return ctxErr
			}
			sizeResp, dimErr := instance.FPDF_GetPageSizeByIndexF(&requests.FPDF_GetPageSizeByIndexF{
				Document: doc.Document,
				Index:    i,
			})
			if dimErr != nil {
				return fmt.Errorf("get page %d dimensions: %w", i+1, dimErr)
			}
			dims[i] = PageDim{
				Width:  float64(sizeResp.Size.Width),
				Height: float64(sizeResp.Size.Height),
			}
		}
		out = dims
		return nil
	})
	if !poolOK {
		return r.fallback.AllPageDimensions(ctx, pdfPath)
	}
	if err != nil {
		return nil, err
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
	var w, h float64
	poolOK, err := r.withPoolInstance(ctx, func(instance pdfium.Pdfium) error {
		f, doc, openErr := openPDFiumStream(instance, pdfPath)
		if openErr != nil {
			return openErr
		}
		defer f.Close()
		defer func() {
			_, _ = instance.FPDF_CloseDocument(&requests.FPDF_CloseDocument{Document: doc.Document})
		}()

		countResp, countErr := instance.FPDF_GetPageCount(&requests.FPDF_GetPageCount{Document: doc.Document})
		if countErr != nil {
			return fmt.Errorf("get page count %s: %w", filepath.Base(pdfPath), countErr)
		}
		if pageNum > countResp.PageCount {
			return ErrPageOutOfRange
		}

		sizeResp, dimErr := instance.FPDF_GetPageSizeByIndexF(&requests.FPDF_GetPageSizeByIndexF{
			Document: doc.Document,
			Index:    pageNum - 1,
		})
		if dimErr != nil {
			return fmt.Errorf("get page %d dimensions: %w", pageNum, dimErr)
		}
		w = float64(sizeResp.Size.Width)
		h = float64(sizeResp.Size.Height)
		return nil
	})
	if !poolOK {
		return r.fallback.PageDimensions(ctx, pdfPath, pageNum)
	}
	if err != nil {
		return 0, 0, err
	}
	return w, h, nil
}

func buildPDFiumWebAssemblyConfig(wasmBytes []byte, cache wazero.CompilationCache) webassembly.Config {
	cfg := webassembly.Config{
		MinIdle:      0,
		MaxIdle:      2,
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
	if r.closed {
		r.mu.Unlock()
		return nil, ErrNoPreviewEngine
	}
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
	r.mu.Unlock()

	r.initMu.Lock()
	defer r.initMu.Unlock()

	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return nil, ErrNoPreviewEngine
	}
	if r.pool != nil {
		p := r.pool
		r.mu.Unlock()
		return p, nil
	}
	cfgSnapshot := r.cfg
	startGen := r.cfgGen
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
	if r.closed || r.cfgGen != startGen {
		r.mu.Unlock()
		_ = pool.Close()
		if cache != nil {
			_ = cache.Close(context.Background())
		}
		return nil, ErrNoPreviewEngine
	}
	if r.pool != nil {
		// Another caller initialized first.
		p := r.pool
		r.mu.Unlock()
		_ = pool.Close()
		if cache != nil {
			_ = cache.Close(context.Background())
		}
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

	var rendered image.Image
	poolOK, err := r.withPoolInstance(ctx, func(instance pdfium.Pdfium) error {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}

		f, doc, openErr := openPDFiumStream(instance, pdfPath)
		if openErr != nil {
			pluginapi.LoggerFromContext(ctx).With("component", "renderer").Warn("pdfium open document failed", "file", filepath.Base(pdfPath), "err", pluginapi.RedactString(openErr.Error()))
			return openErr
		}
		defer f.Close()
		defer func() {
			_, _ = instance.FPDF_CloseDocument(&requests.FPDF_CloseDocument{Document: doc.Document})
		}()

		countResp, countErr := instance.FPDF_GetPageCount(&requests.FPDF_GetPageCount{Document: doc.Document})
		if countErr != nil {
			return fmt.Errorf("get page count %s: %w", filepath.Base(pdfPath), countErr)
		}
		if pageNum > countResp.PageCount {
			return ErrPageOutOfRange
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
		resp, renderErr := instance.RenderPageInDPI(&requests.RenderPageInDPI{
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
		if renderErr != nil {
			return fmt.Errorf("render page %d: %w", pageNum, renderErr)
		}
		defer resp.Cleanup()

		if resp.Result.RenderedImage == nil {
			return fmt.Errorf("render page %d: empty image", pageNum)
		}
		log.Debug("rendered page", "file", filepath.Base(pdfPath), "page", pageNum, "dpi", dpi, "duration_ms", time.Since(start).Milliseconds())
		rendered = cloneToRGBA(resp.Result.RenderedImage)
		return nil
	})
	if !poolOK {
		if _, lookErr := FindPdftoppmPath(); lookErr == nil {
			return r.fallback.RenderPage(ctx, pdfPath, pageNum, scale)
		}
		pluginapi.LoggerFromContext(ctx).With("component", "renderer").Warn("pdfium pool unavailable", "file", filepath.Base(pdfPath), "err", pluginapi.RedactString(err.Error()))
		return nil, err
	}
	if err != nil {
		return nil, err
	}
	return rendered, nil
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

// ExtractPageText extracts embedded Unicode text from a 1-based PDF page via PDFium.
func (r *PDFiumRenderer) ExtractPageText(ctx context.Context, pdfPath string, pageNum int) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if pageNum < 1 {
		return "", ErrPageOutOfRange
	}
	var out string
	poolOK, err := r.withPoolInstance(ctx, func(instance pdfium.Pdfium) error {
		f, doc, openErr := openPDFiumStream(instance, pdfPath)
		if openErr != nil {
			return openErr
		}
		defer f.Close()
		defer func() {
			_, _ = instance.FPDF_CloseDocument(&requests.FPDF_CloseDocument{Document: doc.Document})
		}()

		countResp, countErr := instance.FPDF_GetPageCount(&requests.FPDF_GetPageCount{Document: doc.Document})
		if countErr != nil {
			return countErr
		}
		if pageNum > countResp.PageCount {
			return ErrPageOutOfRange
		}

		pageResp, pageErr := instance.FPDF_LoadPage(&requests.FPDF_LoadPage{
			Document: doc.Document,
			Index:    pageNum - 1,
		})
		if pageErr != nil {
			return pageErr
		}
		defer func() {
			_, _ = instance.FPDF_ClosePage(&requests.FPDF_ClosePage{Page: pageResp.Page})
		}()

		tpResp, tpErr := instance.FPDFText_LoadPage(&requests.FPDFText_LoadPage{
			Page: requests.Page{ByReference: &pageResp.Page},
		})
		if tpErr != nil {
			return tpErr
		}
		defer func() {
			_, _ = instance.FPDFText_ClosePage(&requests.FPDFText_ClosePage{TextPage: tpResp.TextPage})
		}()

		charsResp, charsErr := instance.FPDFText_CountChars(&requests.FPDFText_CountChars{TextPage: tpResp.TextPage})
		if charsErr != nil {
			return charsErr
		}
		if charsResp.Count <= 0 {
			out = ""
			return nil
		}
		txtResp, txtErr := instance.FPDFText_GetText(&requests.FPDFText_GetText{
			TextPage:   tpResp.TextPage,
			StartIndex: 0,
			Count:      charsResp.Count,
		})
		if txtErr != nil {
			return txtErr
		}
		out = txtResp.Text
		return nil
	})
	if !poolOK {
		return "", ErrPDFiumMissing
	}
	return out, err
}

// SearchPageText finds bounding boxes (top-left PDF points) for query matches on a 1-based page.
func (r *PDFiumRenderer) SearchPageText(ctx context.Context, pdfPath string, pageNum int, query string) ([]TextBox, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if pageNum < 1 {
		return nil, ErrPageOutOfRange
	}
	if strings.TrimSpace(query) == "" {
		return nil, nil
	}
	var boxes []TextBox
	poolOK, err := r.withPoolInstance(ctx, func(instance pdfium.Pdfium) error {
		f, doc, openErr := openPDFiumStream(instance, pdfPath)
		if openErr != nil {
			return openErr
		}
		defer f.Close()
		defer func() {
			_, _ = instance.FPDF_CloseDocument(&requests.FPDF_CloseDocument{Document: doc.Document})
		}()

		countResp, countErr := instance.FPDF_GetPageCount(&requests.FPDF_GetPageCount{Document: doc.Document})
		if countErr != nil {
			return countErr
		}
		if pageNum > countResp.PageCount {
			return ErrPageOutOfRange
		}

		sizeResp, dimErr := instance.FPDF_GetPageSizeByIndexF(&requests.FPDF_GetPageSizeByIndexF{
			Document: doc.Document,
			Index:    pageNum - 1,
		})
		if dimErr != nil {
			return dimErr
		}
		pageH := float64(sizeResp.Size.Height)

		pageResp, pageErr := instance.FPDF_LoadPage(&requests.FPDF_LoadPage{
			Document: doc.Document,
			Index:    pageNum - 1,
		})
		if pageErr != nil {
			return pageErr
		}
		defer func() {
			_, _ = instance.FPDF_ClosePage(&requests.FPDF_ClosePage{Page: pageResp.Page})
		}()

		tpResp, tpErr := instance.FPDFText_LoadPage(&requests.FPDFText_LoadPage{
			Page: requests.Page{ByReference: &pageResp.Page},
		})
		if tpErr != nil {
			return tpErr
		}
		defer func() {
			_, _ = instance.FPDFText_ClosePage(&requests.FPDFText_ClosePage{TextPage: tpResp.TextPage})
		}()

		findResp, findErr := instance.FPDFText_FindStart(&requests.FPDFText_FindStart{
			TextPage:   tpResp.TextPage,
			Find:       query,
			StartIndex: 0,
		})
		if findErr != nil {
			return findErr
		}
		defer func() {
			_, _ = instance.FPDFText_FindClose(&requests.FPDFText_FindClose{Search: findResp.Search})
		}()

		for {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return ctxErr
			}
			nextResp, nextErr := instance.FPDFText_FindNext(&requests.FPDFText_FindNext{Search: findResp.Search})
			if nextErr != nil {
				return nextErr
			}
			if !nextResp.GotMatch {
				break
			}
			idxResp, idxErr := instance.FPDFText_GetSchResultIndex(&requests.FPDFText_GetSchResultIndex{Search: findResp.Search})
			if idxErr != nil {
				return idxErr
			}
			cntResp, cntErr := instance.FPDFText_GetSchCount(&requests.FPDFText_GetSchCount{Search: findResp.Search})
			if cntErr != nil {
				return cntErr
			}
			rectCntResp, rectCntErr := instance.FPDFText_CountRects(&requests.FPDFText_CountRects{
				TextPage:   tpResp.TextPage,
				StartIndex: idxResp.Index,
				Count:      cntResp.Count,
			})
			if rectCntErr != nil {
				return rectCntErr
			}
			for i := 0; i < rectCntResp.Count; i++ {
				rectResp, rectErr := instance.FPDFText_GetRect(&requests.FPDFText_GetRect{
					TextPage: tpResp.TextPage,
					Index:    i,
				})
				if rectErr != nil {
					return rectErr
				}
				boxes = append(boxes, TextBox{
					X: rectResp.Left,
					Y: pageH - rectResp.Top,
					W: rectResp.Right - rectResp.Left,
					H: rectResp.Top - rectResp.Bottom,
				})
			}
		}
		return nil
	})
	if !poolOK {
		return nil, ErrPDFiumMissing
	}
	return boxes, err
}

var (
	_ PageRenderer           = (*PDFiumRenderer)(nil)
	_ BatchDimensionRenderer = (*PDFiumRenderer)(nil)
	_ TextExtractor          = (*PDFiumRenderer)(nil)
)
