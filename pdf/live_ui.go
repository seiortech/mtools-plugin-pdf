package pdf

import (
	"bytes"
	"container/list"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	"io"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	pdfeng "github.com/seiortech/mtools-plugin-pdf/internal/pdf"
	"github.com/seiortech/mtools-sdk/i18n"
	"github.com/seiortech/mtools-sdk/job"
	"github.com/seiortech/mtools-sdk/pluginapi"
	_ "golang.org/x/image/bmp"
	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

//go:embed locales/*.json
var localesFS embed.FS

const (
	defaultPageW         = 595.0
	defaultPageH         = 842.0
	minZoomFactor        = 0.25
	maxZoomFactor        = 3.0
	defaultRailWidth     = 340.0
	minRailWidth         = 280.0
	maxRailWidth         = 460.0
	fileListPageSize     = 40
	maxPagePNGCacheBytes = 32 << 20 // 32 MiB compressed PNG LRU in sidecar memory
	maxOnDiskPageAssets  = 20       // bounded active page PNGs in $MTOOLS_UI_ASSETS
	maxImageDirectCopy   = 2 << 20  // 2 MiB direct copy threshold for image previews
	maxImagePreviewDim   = 1400     // max preview dimension for staged images
	maxImageDecodePixels = 64_000_000
	maxScrollTargetY     = 1_000_000.0
)

type pageSize struct {
	W float64
	H float64
}

type pageAssetKey struct {
	sourcePath string
	docGen     uint64
	pageNum    int
	scale1000  int
}

type previewPage struct {
	Kind       string // "pdf" or "image"
	SourcePath string
	SourceName string
	SourceIdx  int
	PDFPage    int
	GlobalPage int
	W, H       float64
	ImageAsset string
}

type liveFileItem struct {
	Path      string
	Name      string
	SizeStr   string
	PageCount int
	PageSizes []pageSize
	AssetRef  string
	AssetFile string
	ImgW      float64
	ImgH      float64
}

// LiveUI implements pluginapi.LiveUI for PDF Utility as a full-bleed
// Sage Garden workbench with native PDF & image page previews.
type LiveUI struct {
	mu                sync.Mutex
	renderMu          sync.Mutex
	rev               uint64
	catalog           *i18n.Catalog
	lang              i18n.Lang
	dataDir           string
	appSettingsFile   string
	sharedPDFiumDir   string
	sharedTools       pluginapi.SharedToolsProvider
	lastSettings      map[string]string
	lastSession       *pluginapi.UISession
	pdfiumCustomPath  string
	history           *pdfeng.HistoryStore
	renderer          pdfeng.PageRenderer
	previewEngineErr  error
	pdfiumDownloading bool
	pdfiumDownloadMsg string
	pdfiumDownloadErr string

	sessionCtx    context.Context
	sessionCancel context.CancelFunc
	renderCtx     context.Context
	renderCancel  context.CancelFunc

	activeTab       string // "merge", "split", "images", "office", "sign"
	pluginsDataRoot string

	// Merge
	mergeFiles      []liveFileItem
	mergeOutputName string
	mergeListPage   int

	// Split / Extract
	splitFile       *liveFileItem
	splitMode       string // "all" or "range"
	splitSpan       string
	splitSpanErr    string
	splitPageRange  string
	splitRangeErr   string
	splitOutputName string

	// Images to PDF
	imageFiles      []liveFileItem
	imageOutputName string
	imageListPage   int

	// Office to PDF
	officeFiles        []liveFileItem
	officePreviewFiles []liveFileItem
	officeListPage     int
	sofficePath        string
	officeEngine       pdfeng.OfficeEngine
	officeStatus       pdfeng.OfficeEngineStatus
	officeDetectGen    uint64

	// Preview & viewport state
	docGen             uint64
	stageGen           uint64
	probing            bool
	previewPages       []previewPage
	currentPage        int
	zoom               float64
	fitZoom            float64
	viewportW          float64
	viewportH          float64
	viewportFromScroll bool
	scrollY            float64
	targetScrollY      float64
	scrollSeq          uint64
	scrollSmooth       bool
	railWidth          float32
	railCollapsed      bool
	pageJumpExpanded   bool
	workerWG           sync.WaitGroup

	// Page PNG & on-disk asset cache (bounded LRU)
	pagePNGCache     *pdfeng.PageBytesCache
	pageAssets       map[pageAssetKey]string
	pageAssetFiles   map[string]string
	pageAssetLRU     *list.List
	pageAssetElems   map[pageAssetKey]*list.Element
	renderSem        chan struct{}
	inFlightRenders  map[pageAssetKey]bool
	previewRenderErr map[pageAssetKey]string
	zoomDebounce     *time.Timer
	assetSeq         int

	// Output & job state
	outputDir              string
	inlineError            string
	running                bool
	jobTab                 string
	progress               float64
	progressMsg            string
	resultMsg              string
	resultOutputs          []string
	resultAuthorized       bool
	jobCancel              context.CancelFunc
	jobGen                 uint64
	lastGeneratedPDF       string
	lastGeneratedPDFExists bool

	// Sign & Signature Studio state
	signFile              *liveFileItem
	vault                 *pdfeng.SignatureVault
	vaultAssets           map[string]string
	vaultFiles            map[string]string
	vaultNodeTokens       map[string]string // sanitized node suffix -> actual vault item ID
	placements            []pdfeng.PlacedSignature
	placedAssets          map[string]string
	placedVisKey          map[string]placedVisualKey
	visualAssets          map[placedVisualKey]*sharedPlacedAsset
	activeSignID          string
	nextSigSeq            int
	lockAspect            bool
	signStatusMsg         string
	signErrMsg            string
	signExporting         bool
	signExportDone        bool
	signExportPath        string
	signExportErr         string
	signExportProgress    float64
	signExportProgressMsg string
	signExportCancel      context.CancelFunc
	signExportGen         uint64
	studio                studioState
}

// NewLiveUI creates a LiveUI instance for PDF Utility.
func NewLiveUI() *LiveUI {
	cat, _ := i18n.NewCatalogFromFS(localesFS, "locales")
	sessCtx, sessCancel := context.WithCancel(context.Background())
	renCtx, renCancel := context.WithCancel(sessCtx)
	return &LiveUI{
		catalog:          cat,
		lang:             i18n.LangEN,
		renderer:         pdfeng.DefaultRenderer(),
		sessionCtx:       sessCtx,
		sessionCancel:    sessCancel,
		renderCtx:        renCtx,
		renderCancel:     renCancel,
		activeTab:        "merge",
		mergeOutputName:  "merged.pdf",
		splitMode:        "all",
		splitSpan:        "1",
		splitOutputName:  "extracted.pdf",
		imageOutputName:  "images.pdf",
		currentPage:      1,
		zoom:             1.0,
		fitZoom:          1.0,
		railWidth:        defaultRailWidth,
		pagePNGCache:     pdfeng.NewPageBytesCache(maxPagePNGCacheBytes),
		pageAssets:       make(map[pageAssetKey]string),
		pageAssetFiles:   make(map[string]string),
		pageAssetLRU:     list.New(),
		pageAssetElems:   make(map[pageAssetKey]*list.Element),
		renderSem:        make(chan struct{}, 2),
		inFlightRenders:  make(map[pageAssetKey]bool),
		previewRenderErr: make(map[pageAssetKey]string),
		vaultAssets:      make(map[string]string),
		vaultFiles:       make(map[string]string),
		vaultNodeTokens:  make(map[string]string),
		placedAssets:     make(map[string]string),
		placedVisKey:     make(map[string]placedVisualKey),
		visualAssets:     make(map[placedVisualKey]*sharedPlacedAsset),
		lockAspect:       true,
		studio: studioState{
			penWidth:  3.0,
			threshold: 0.80,
			contrast:  1.5,
			photoInk:  pdfeng.InkBlack,
		},
	}
}

func (u *LiveUI) t(key, fallback string) string {
	if u.catalog == nil {
		return fallback
	}
	v := u.catalog.T(u.lang, key)
	if v == "" || v == key {
		return fallback
	}
	return v
}

func (u *LiveUI) tf(key string, args ...any) string {
	if u.catalog == nil {
		return fmt.Sprintf(key, args...)
	}
	return u.catalog.Tf(u.lang, key, args...)
}

func (u *LiveUI) resetRenderCtxLocked() {
	if u.renderCancel != nil {
		u.renderCancel()
	}
	base := u.sessionCtx
	if base == nil {
		base = context.Background()
	}
	u.renderCtx, u.renderCancel = context.WithCancel(base)
}

func (u *LiveUI) loggerLocked(session *pluginapi.UISession) *slog.Logger {
	if session != nil {
		return session.Logger().With("component", "liveui")
	}
	return pluginapi.DefaultLogger().With("component", "liveui")
}

func (u *LiveUI) Open(ctx context.Context, params pluginapi.UIOpenParams, session *pluginapi.UISession) (pluginapi.UITree, error) {
	u.mu.Lock()
	defer u.mu.Unlock()

	if session != nil {
		u.lastSession = session
		if u.sessionCtx != nil {
			u.sessionCtx = pluginapi.WithLogger(u.sessionCtx, session.Logger())
		}
	}
	if params.Lang != "" {
		u.lang = i18n.NormalizeLang(params.Lang)
	}
	if params.Viewport.Width > 0 {
		u.viewportW = float64(params.Viewport.Width)
	}
	if params.Viewport.Height > 0 {
		u.viewportH = float64(params.Viewport.Height)
	}
	if u.dataDir == "" {
		if dd := params.Settings["plugin_data_dir"]; dd != "" {
			u.dataDir = dd
			u.history = pdfeng.NewHistoryStore(dd)
		} else if dd := os.Getenv("MTOOLS_PLUGIN_DATA"); dd != "" {
			u.dataDir = dd
			u.history = pdfeng.NewHistoryStore(dd)
		}
	}
	u.appSettingsFile = params.Settings["app_settings_file"]
	u.sharedPDFiumDir = params.Settings["shared_pdfium_dir"]
	if pdr := strings.TrimSpace(params.Settings["plugins_data_root"]); pdr != "" {
		u.pluginsDataRoot = pdr
	} else if u.pluginsDataRoot == "" && u.dataDir != "" && filepath.Base(u.dataDir) == "com.mtools.pdf" {
		u.pluginsDataRoot = filepath.Dir(u.dataDir)
	}
	u.lastSettings = make(map[string]string, len(params.Settings))
	for k, v := range params.Settings {
		u.lastSettings[k] = v
	}
	u.applySettingsLocked(params.Settings, session)
	if session != nil {
		u.sharedTools = session.SharedTools()
	} else {
		u.sharedTools = params.SharedTools()
	}
	u.configureRendererLocked(params.Settings)
	if ec, ok := u.renderer.(interface{ CheckEngine() error }); ok {
		u.previewEngineErr = ec.CheckEngine()
	}
	u.initSignVaultLocked(session)
	u.loggerLocked(session).Info("pdf live session opened",
		"office_engine", string(u.officeEngine),
		"lang", string(u.lang),
	)

	return u.buildTreeLocked(), nil
}

func (u *LiveUI) applySettingsLocked(settings map[string]string, session *pluginapi.UISession) {
	if dir := strings.TrimSpace(settings["output_dir"]); dir != "" {
		u.outputDir = filepath.Clean(pdfeng.ExpandHome(dir))
	}
	if u.outputDir == "" {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			u.outputDir = filepath.Join(home, "Downloads")
		}
	}
	if sp := strings.TrimSpace(settings["soffice_path"]); sp != "" {
		u.sofficePath = pdfeng.ExpandHome(sp)
	} else if sp := strings.TrimSpace(settings["helper_soffice"]); sp != "" {
		u.sofficePath = pdfeng.ExpandHome(sp)
	} else if settings != nil {
		if _, explicit := settings["soffice_path"]; explicit {
			u.sofficePath = ""
		}
	}
	if eng, err := pdfeng.ParseOfficeEngine(settings["office_engine"]); err == nil {
		u.officeEngine = eng
	} else {
		u.officeEngine = pdfeng.OfficeEngineAuto
	}
	if v, ok := settings["pdfium_wasm_path"]; ok {
		u.pdfiumCustomPath = strings.TrimSpace(v)
	}
	u.scheduleOfficeDetectLocked(session)
}

func (u *LiveUI) scheduleOfficeDetectLocked(session *pluginapi.UISession) {
	u.officeDetectGen++
	gen := u.officeDetectGen
	sofficePath := u.sofficePath
	if session == nil {
		u.officeStatus = pdfeng.DetectOfficeEngines(sofficePath)
		return
	}
	sCtx := u.sessionCtx
	u.workerWG.Add(1)
	go func() {
		defer u.workerWG.Done()
		st := pdfeng.DetectOfficeEngines(sofficePath)
		u.mu.Lock()
		if u.officeDetectGen != gen || (sCtx != nil && sCtx.Err() != nil) {
			u.mu.Unlock()
			return
		}
		u.officeStatus = st
		activeOffice := u.activeTab == "office"
		u.mu.Unlock()
		if activeOffice {
			_ = u.renderAndSend(session)
		}
	}()
}

func (u *LiveUI) reloadSettingsFromDiskLocked(session *pluginapi.UISession) {
	merged := make(map[string]string, len(u.lastSettings)+4)
	for k, v := range u.lastSettings {
		merged[k] = v
	}
	if u.dataDir != "" {
		if raw, err := os.ReadFile(filepath.Join(u.dataDir, "settings.json")); err == nil {
			var parsed map[string]any
			if json.Unmarshal(raw, &parsed) == nil {
				for k, v := range parsed {
					if s, ok := v.(string); ok {
						if k == "output_dir" && shouldKeepExpandedDir(merged[k], s) {
							continue
						}
						merged[k] = s
					}
				}
			}
		}
	}
	u.lastSettings = merged
	u.applySettingsLocked(merged, session)
	u.configureRendererLocked(merged)
	if ec, ok := u.renderer.(interface{ CheckEngine() error }); ok {
		u.previewEngineErr = ec.CheckEngine()
	}
	if u.previewEngineErr == nil && len(u.previewPages) > 0 {
		u.triggerVisiblePageRendersLocked(session)
	}
	u.loggerLocked(session).Info("settings reloaded",
		"office_engine", string(u.officeEngine),
		"detected_office", u.officeStatus.Summary(),
	)
}

func (u *LiveUI) configureRendererLocked(settings map[string]string) {
	cr, ok := u.renderer.(pdfeng.ConfigurableRenderer)
	if !ok {
		return
	}
	effective := make(map[string]string, len(u.lastSettings)+len(settings)+1)
	for k, v := range u.lastSettings {
		effective[k] = v
	}
	for k, v := range settings {
		effective[k] = v
	}
	legacyAppWasm := ""
	if u.appSettingsFile != "" {
		if raw, err := os.ReadFile(u.appSettingsFile); err == nil {
			var parsed map[string]any
			if json.Unmarshal(raw, &parsed) == nil {
				if v, ok := parsed[pluginapi.SettingSharedToolsDir].(string); ok && strings.TrimSpace(v) != "" {
					effective[pluginapi.SettingSharedToolsDir] = strings.TrimSpace(v)
				}
				if v, ok := parsed["pdfium_wasm_path"].(string); ok && strings.TrimSpace(v) != "" {
					legacyAppWasm = strings.TrimSpace(v)
				}
			}
		}
	}
	st := pluginapi.NewSharedTools(effective)
	u.sharedTools = st

	spec := pluginapi.SharedToolSpec{
		FileName: "pdfium.wasm",
	}
	if u.sharedPDFiumDir != "" {
		spec.LegacyDirs = append(spec.LegacyDirs, u.sharedPDFiumDir)
	}
	if legacyAppWasm != "" {
		spec.LegacyPaths = append(spec.LegacyPaths, legacyAppWasm)
	}
	explicit := u.pdfiumCustomPath
	if settings != nil && strings.TrimSpace(settings["pdfium_wasm_path"]) != "" {
		explicit = strings.TrimSpace(settings["pdfium_wasm_path"])
	}
	wasmPath, _ := st.Resolve(explicit, spec)
	cacheDir := st.SharedCacheDir("pdfium", u.dataDir)
	cr.Configure(pdfeng.RendererConfig{
		WASMPath: wasmPath,
		CacheDir: cacheDir,
	})
}

func (u *LiveUI) Close(ctx context.Context) error {
	u.mu.Lock()
	session := u.lastSession
	u.loggerLocked(session).Info("pdf live session closing")
	u.docGen++
	u.stageGen++
	u.officeDetectGen++
	if u.zoomDebounce != nil {
		u.zoomDebounce.Stop()
		u.zoomDebounce = nil
	}
	if u.jobCancel != nil {
		u.jobCancel()
		u.jobCancel = nil
	}
	if u.signExportCancel != nil {
		u.signExportCancel()
		u.signExportCancel = nil
	}
	if u.renderCancel != nil {
		u.renderCancel()
		u.renderCancel = nil
	}
	if u.sessionCancel != nil {
		u.sessionCancel()
		u.sessionCancel = nil
	}
	u.closeStudioLocked(session)
	u.mu.Unlock()

	// Wait briefly outside u.mu for in-flight workers/renders before closing renderer & deleting assets.
	done := make(chan struct{})
	go func() {
		u.workerWG.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		u.loggerLocked(session).Warn("close timed out waiting for workers")
	}

	u.mu.Lock()
	defer u.mu.Unlock()
	u.clearPageAssetsLocked(session)
	u.clearImageAssetsLocked(session)
	u.clearPlacementAssetsLocked(session)
	u.clearVaultAssetsLocked(session)
	if u.pagePNGCache != nil {
		u.pagePNGCache.Clear()
	}
	if cl, ok := u.renderer.(io.Closer); ok {
		return cl.Close()
	}
	return nil
}

func (u *LiveUI) clearResultLocked() {
	u.resultMsg = ""
	u.resultOutputs = nil
	u.resultAuthorized = false
}

func viewportBreakpointBand(w float64) int {
	if w <= 0 {
		return 2
	}
	if w < 720 {
		return 0
	}
	if w < 1050 {
		return 1
	}
	return 2
}

func (u *LiveUI) Event(ctx context.Context, ev pluginapi.UIEvent, session *pluginapi.UISession) error {
	u.mu.Lock()
	if session != nil {
		u.lastSession = session
	}
	shouldRender := true
	switch ev.Node {
	case "settings":
		if ev.Kind == pluginapi.UIEventChange {
			u.reloadSettingsFromDiskLocked(session)
		} else {
			shouldRender = false
		}
	case "root", "pdf.root":
		switch ev.Kind {
		case pluginapi.UIEventView:
			var w, h int
			if _, err := fmt.Sscanf(strings.TrimSpace(ev.Value), "%dx%d", &w, &h); err == nil && w > 0 && h > 0 {
				oldBand := viewportBreakpointBand(u.viewportW)
				oldW := u.viewportW
				u.viewportW = float64(w)
				u.viewportH = float64(h)
				u.viewportFromScroll = false
				newBand := viewportBreakpointBand(u.viewportW)
				shouldRender = oldBand != newBand || (u.studio.open && math.Abs(oldW-u.viewportW) >= 16)
			} else {
				shouldRender = false
			}
		case pluginapi.UIEventShortcut:
			if u.activeTab == "sign" && u.handleSignShortcutLocked(ev.Value, session) {
				shouldRender = true
			} else {
				shouldRender = u.handleShortcutLocked(ev.Value, session)
			}
		default:
			shouldRender = false
		}
	case "retry_pdfium":
		if ev.Kind == pluginapi.UIEventClick {
			u.docGen++
			u.resetRenderCtxLocked()
			u.previewEngineErr = nil
			u.previewRenderErr = make(map[pageAssetKey]string)
			u.inFlightRenders = make(map[pageAssetKey]bool)
			u.configureRendererLocked(nil)
			if ec, ok := u.renderer.(interface{ CheckEngine() error }); ok {
				u.previewEngineErr = ec.CheckEngine()
			}
			u.pagePNGCache.Clear()
			u.clearPageAssetsLocked(session)
			u.triggerVisiblePageRendersLocked(session)
		} else {
			shouldRender = false
		}
	case "download_pdfium":
		if ev.Kind == pluginapi.UIEventClick && !u.pdfiumDownloading {
			targetPath := ""
			if u.sharedTools != nil {
				targetPath = u.sharedTools.SharedToolPath("pdfium.wasm", false)
			}
			if targetPath == "" && u.dataDir != "" {
				targetPath = filepath.Join(u.dataDir, "pdfium.wasm")
			}
			if targetPath == "" {
				targetPath = filepath.Join(os.TempDir(), "mtools-tools", "pdfium.wasm")
			}
			u.pdfiumDownloading = true
			u.pdfiumDownloadMsg = u.t("pdf.downloading_pdfium", "Downloading pdfium.wasm...")
			u.pdfiumDownloadErr = ""
			dlCtx := u.sessionCtx
			if dlCtx == nil {
				dlCtx = context.Background()
			}
			log := u.loggerLocked(session)
			dlCtx = pluginapi.WithLogger(dlCtx, log)
			u.workerWG.Add(1)
			go func(dest string) {
				defer u.workerWG.Done()
				lastEmit := time.Now()
				dlErr := pdfeng.DownloadPDFiumWASM(dlCtx, dest, func(_ float64, msg string) {
					now := time.Now()
					if now.Sub(lastEmit) < 100*time.Millisecond {
						return
					}
					lastEmit = now
					u.mu.Lock()
					u.pdfiumDownloadMsg = msg
					u.mu.Unlock()
					_ = u.renderAndSend(session)
				})
				u.mu.Lock()
				if u.sessionCtx != nil && u.sessionCtx.Err() != nil {
					u.pdfiumDownloading = false
					u.mu.Unlock()
					return
				}
				u.pdfiumDownloading = false
				if dlErr != nil {
					u.pdfiumDownloadErr = pluginapi.RedactString(dlErr.Error())
					u.pdfiumDownloadMsg = ""
				} else {
					u.docGen++
					u.resetRenderCtxLocked()
					u.pdfiumDownloadErr = ""
					u.pdfiumDownloadMsg = ""
					u.previewEngineErr = nil
					u.previewRenderErr = make(map[pageAssetKey]string)
					u.inFlightRenders = make(map[pageAssetKey]bool)
					u.configureRendererLocked(nil)
					if ec, ok := u.renderer.(interface{ CheckEngine() error }); ok {
						u.previewEngineErr = ec.CheckEngine()
					}
					u.pagePNGCache.Clear()
					u.clearPageAssetsLocked(session)
					u.triggerVisiblePageRendersLocked(session)
				}
				u.mu.Unlock()
				_ = u.renderAndSend(session)
			}(targetPath)
		} else {
			shouldRender = false
		}
	case "pdf.tabs":
		if ev.Kind == pluginapi.UIEventSelect && ev.Value != "" && ev.Value != u.activeTab {
			if u.activeTab == "sign" {
				u.closeStudioLocked(session)
				u.activeSignID = ""
			}
			u.activeTab = ev.Value
			u.inlineError = ""
			u.clearResultLocked()
			u.scrollSmooth = false
			u.rebuildPreviewLocked(session, true)
			u.loggerLocked(session).Debug("tab switched", "tab", u.activeTab)
		} else {
			shouldRender = false
		}
	case "pdf.handoff_sign":
		if ev.Kind == pluginapi.UIEventClick && !u.signExporting {
			target := ""
			if len(u.resultOutputs) == 1 && strings.EqualFold(filepath.Ext(u.resultOutputs[0]), ".pdf") {
				target = u.resultOutputs[0]
			} else if u.lastGeneratedPDF != "" {
				target = u.lastGeneratedPDF
			}
			if target != "" {
				u.activeTab = "sign"
				u.inlineError = ""
				u.clearResultLocked()
				u.scrollSmooth = false
				u.loadSignPDFAsyncLocked(ctx, target, session)
			} else {
				shouldRender = false
			}
		} else {
			shouldRender = false
		}
	case "pdf.main_split":
		if ev.Kind == pluginapi.UIEventResize {
			if w, err := strconv.Atoi(strings.TrimSpace(ev.Value)); err == nil {
				if w < int(minRailWidth) {
					w = int(minRailWidth)
				} else if w > int(maxRailWidth) {
					w = int(maxRailWidth)
				}
				u.railWidth = float32(w)
			}
		}
		shouldRender = false
	case "pdf.rail_toggle", "pdf.rail_expand":
		if ev.Kind == pluginapi.UIEventClick {
			u.railCollapsed = !u.railCollapsed
		} else {
			shouldRender = false
		}
	case "pdf.viewport":
		switch ev.Kind {
		case pluginapi.UIEventScroll:
			shouldRender = u.handleViewportScrollLocked(ev.Value, session)
		case pluginapi.UIEventZoom:
			shouldRender = u.handleViewportZoomLocked(ev.Value, session)
		default:
			shouldRender = false
		}
	case "pdf.page_prev":
		if ev.Kind == pluginapi.UIEventClick {
			shouldRender = u.jumpToPageLocked(u.currentPage-1, session)
		} else {
			shouldRender = false
		}
	case "pdf.page_next":
		if ev.Kind == pluginapi.UIEventClick {
			shouldRender = u.jumpToPageLocked(u.currentPage+1, session)
		} else {
			shouldRender = false
		}
	case "pdf.page_jump_toggle":
		if ev.Kind == pluginapi.UIEventClick {
			u.pageJumpExpanded = !u.pageJumpExpanded
		} else {
			shouldRender = false
		}
	case "pdf.zoom_out":
		if ev.Kind == pluginapi.UIEventClick {
			shouldRender = u.setZoomLocked(u.effectiveZoomLocked()/1.2, session)
		} else {
			shouldRender = false
		}
	case "pdf.zoom_in":
		if ev.Kind == pluginapi.UIEventClick {
			shouldRender = u.setZoomLocked(u.effectiveZoomLocked()*1.2, session)
		} else {
			shouldRender = false
		}
	case "pdf.zoom_fit":
		if ev.Kind == pluginapi.UIEventClick {
			shouldRender = u.fitZoomLocked(session)
		} else {
			shouldRender = false
		}
	case "pdf.merge.pick", "pdf.merge.empty_pick":
		if ev.Kind == pluginapi.UIEventChange && ev.Value != "" && !u.running {
			u.inlineError = ""
			u.clearResultLocked()
			u.stageFilesLocked(ctx, "merge", splitPickedPaths(ev.Value), false, session)
		} else {
			shouldRender = false
		}
	case "pdf.merge.clear":
		if ev.Kind == pluginapi.UIEventClick && !u.running {
			u.mergeFiles = nil
			u.mergeListPage = 0
			u.inlineError = ""
			u.clearResultLocked()
			u.scrollSmooth = false
			u.rebuildPreviewLocked(session, true)
		} else {
			shouldRender = false
		}
	case "pdf.merge.outname":
		if ev.Kind == pluginapi.UIEventChange && !u.running {
			u.mergeOutputName = ev.Value
		}
		shouldRender = false
	case "pdf.merge.prev_page":
		if ev.Kind == pluginapi.UIEventClick && u.mergeListPage > 0 {
			u.mergeListPage--
		} else {
			shouldRender = false
		}
	case "pdf.merge.next_page":
		if ev.Kind == pluginapi.UIEventClick && (u.mergeListPage+1)*fileListPageSize < len(u.mergeFiles) {
			u.mergeListPage++
		} else {
			shouldRender = false
		}
	case "pdf.split.pick", "pdf.split.empty_pick":
		if ev.Kind == pluginapi.UIEventChange && ev.Value != "" && !u.running {
			u.inlineError = ""
			u.clearResultLocked()
			paths := splitPickedPaths(ev.Value)
			if len(paths) > 0 {
				u.stageFilesLocked(ctx, "split", paths[:1], false, session)
			}
		} else {
			shouldRender = false
		}
	case "pdf.split.clear":
		if ev.Kind == pluginapi.UIEventClick && !u.running {
			u.splitFile = nil
			u.splitPageRange = ""
			u.splitRangeErr = ""
			u.splitSpanErr = ""
			u.inlineError = ""
			u.clearResultLocked()
			u.scrollSmooth = false
			u.rebuildPreviewLocked(session, true)
		} else {
			shouldRender = false
		}
	case "pdf.split.mode":
		if ev.Kind == pluginapi.UIEventSelect && ev.Value != "" && !u.running {
			u.splitMode = ev.Value
			u.inlineError = ""
			u.validateSplitInputsLocked()
		} else {
			shouldRender = false
		}
	case "pdf.split.span":
		if ev.Kind == pluginapi.UIEventChange && !u.running {
			u.splitSpan = ev.Value
			u.validateSplitInputsLocked()
		} else {
			shouldRender = false
		}
	case "pdf.split.range":
		if ev.Kind == pluginapi.UIEventChange && !u.running {
			u.splitPageRange = ev.Value
			u.validateSplitInputsLocked()
		} else {
			shouldRender = false
		}
	case "pdf.split.outname":
		if ev.Kind == pluginapi.UIEventChange && !u.running {
			u.splitOutputName = ev.Value
		}
		shouldRender = false
	case "pdf.images.pick", "pdf.images.empty_pick":
		if ev.Kind == pluginapi.UIEventChange && ev.Value != "" && !u.running {
			u.inlineError = ""
			u.clearResultLocked()
			u.stageFilesLocked(ctx, "images", splitPickedPaths(ev.Value), true, session)
		} else {
			shouldRender = false
		}
	case "pdf.images.clear":
		if ev.Kind == pluginapi.UIEventClick && !u.running {
			u.clearImageAssetsLocked(session)
			u.imageFiles = nil
			u.imageListPage = 0
			u.inlineError = ""
			u.clearResultLocked()
			u.scrollSmooth = false
			u.rebuildPreviewLocked(session, true)
		} else {
			shouldRender = false
		}
	case "pdf.images.outname":
		if ev.Kind == pluginapi.UIEventChange && !u.running {
			u.imageOutputName = ev.Value
		}
		shouldRender = false
	case "pdf.images.prev_page":
		if ev.Kind == pluginapi.UIEventClick && u.imageListPage > 0 {
			u.imageListPage--
		} else {
			shouldRender = false
		}
	case "pdf.images.next_page":
		if ev.Kind == pluginapi.UIEventClick && (u.imageListPage+1)*fileListPageSize < len(u.imageFiles) {
			u.imageListPage++
		} else {
			shouldRender = false
		}
	case "pdf.office.pick", "pdf.office.empty_pick":
		if ev.Kind == pluginapi.UIEventChange && ev.Value != "" && !u.running {
			u.inlineError = ""
			u.clearResultLocked()
			u.stageFilesLocked(ctx, "office", splitPickedPaths(ev.Value), false, session)
		} else {
			shouldRender = false
		}
	case "pdf.office.clear":
		if ev.Kind == pluginapi.UIEventClick && !u.running {
			u.officeFiles = nil
			u.officePreviewFiles = nil
			u.officeListPage = 0
			u.inlineError = ""
			u.clearResultLocked()
			u.scrollSmooth = false
			u.rebuildPreviewLocked(session, true)
		} else {
			shouldRender = false
		}
	case "pdf.office.prev_page":
		if ev.Kind == pluginapi.UIEventClick && u.officeListPage > 0 {
			u.officeListPage--
		} else {
			shouldRender = false
		}
	case "pdf.office.next_page":
		if ev.Kind == pluginapi.UIEventClick && (u.officeListPage+1)*fileListPageSize < len(u.officeFiles) {
			u.officeListPage++
		} else {
			shouldRender = false
		}
	case "pdf.outdir":
		if ev.Kind == pluginapi.UIEventChange && strings.TrimSpace(ev.Value) != "" && !u.running {
			u.outputDir = filepath.Clean(pdfeng.ExpandHome(ev.Value))
		} else {
			shouldRender = false
		}
	case "pdf.run", "pdf.run_top":
		if !u.running && ev.Kind == pluginapi.UIEventClick {
			u.startJobLocked(ctx, session, "", false)
		} else {
			shouldRender = false
		}
	case "pdf.cancel", "pdf.cancel_top":
		if ev.Kind == pluginapi.UIEventClick && u.running && u.jobCancel != nil {
			u.jobCancel()
			u.progressMsg = u.t("pdf.canceling", "Canceling...")
		} else {
			shouldRender = false
		}
	case "pdf.dismiss_banner":
		if ev.Kind == pluginapi.UIEventClick {
			u.inlineError = ""
			u.clearResultLocked()
		} else {
			shouldRender = false
		}
	default:
		if u.handleSignOrStudioEventLocked(ctx, ev, session) {
			shouldRender = true
		} else {
			shouldRender = u.handleDynamicEventLocked(ev, session)
		}
	}

	if !shouldRender {
		u.mu.Unlock()
		return nil
	}
	u.mu.Unlock()

	return u.renderAndSend(session)
}

func (u *LiveUI) renderAndSend(session *pluginapi.UISession) error {
	if session == nil {
		return nil
	}
	u.renderMu.Lock()
	defer u.renderMu.Unlock()

	u.mu.Lock()
	if u.sessionCtx != nil && u.sessionCtx.Err() != nil {
		u.mu.Unlock()
		return nil
	}
	tree := u.buildTreeLocked()
	u.mu.Unlock()

	if err := session.Render(tree); err != nil {
		u.loggerLocked(session).Error("live ui render failed", "rev", tree.Rev, "err", pluginapi.RedactString(err.Error()))
		return err
	}
	return nil
}

func (u *LiveUI) handleShortcutLocked(val string, session *pluginapi.UISession) bool {
	if u.studio.open {
		if strings.EqualFold(val, "Escape") {
			u.closeStudioLocked(session)
			return true
		}
		if strings.EqualFold(val, "Cmd+Z") || strings.EqualFold(val, "Ctrl+Z") {
			return u.handleStudioClickLocked("pdf.studio.undo", session)
		}
		return false
	}
	switch val {
	case "ArrowLeft":
		return u.jumpToPageLocked(u.currentPage-1, session)
	case "ArrowRight":
		return u.jumpToPageLocked(u.currentPage+1, session)
	case "=":
		return u.setZoomLocked(u.effectiveZoomLocked()*1.2, session)
	case "-":
		return u.setZoomLocked(u.effectiveZoomLocked()/1.2, session)
	case "0":
		return u.fitZoomLocked(session)
	case "Escape":
		if u.inlineError != "" || u.resultMsg != "" {
			u.inlineError = ""
			u.clearResultLocked()
			return true
		}
	}
	return false
}

func (u *LiveUI) handleDynamicEventLocked(ev pluginapi.UIEvent, session *pluginapi.UISession) bool {
	if ev.Kind != pluginapi.UIEventClick {
		return false
	}
	if strings.HasPrefix(ev.Node, "rail_page_") {
		if p, err := strconv.Atoi(strings.TrimPrefix(ev.Node, "rail_page_")); err == nil {
			return u.jumpToPageLocked(p, session)
		}
		return false
	}
	if strings.HasPrefix(ev.Node, "page_") {
		if p, err := strconv.Atoi(strings.TrimPrefix(ev.Node, "page_")); err == nil && p >= 1 && p <= len(u.previewPages) {
			pageChanged := u.currentPage != p
			u.currentPage = p
			if pageChanged {
				u.triggerVisiblePageRendersLocked(session)
			}
			if u.activeTab == "split" && u.splitMode == "range" && len(u.previewPages) > 0 && !u.running {
				u.splitPageRange = togglePageInRange(u.splitPageRange, p, len(u.previewPages))
				u.validateSplitInputsLocked()
				return true
			} else if u.activeTab == "sign" {
				if u.activeSignID != "" {
					u.activeSignID = ""
					return true
				}
				return pageChanged
			}
			return pageChanged
		}
		return false
	}

	if u.running {
		return false
	}

	var list *[]liveFileItem
	var prefix string
	isImageList := false
	switch {
	case strings.HasPrefix(ev.Node, "pdf.merge.item."):
		list = &u.mergeFiles
		prefix = "pdf.merge.item."
	case strings.HasPrefix(ev.Node, "pdf.images.item."):
		list = &u.imageFiles
		prefix = "pdf.images.item."
		isImageList = true
	case strings.HasPrefix(ev.Node, "pdf.office.item."):
		list = &u.officeFiles
		prefix = "pdf.office.item."
	default:
		return false
	}

	rest := strings.TrimPrefix(ev.Node, prefix)
	parts := strings.SplitN(rest, ".", 2)
	if len(parts) != 2 {
		return false
	}
	idx, err := strconv.Atoi(parts[0])
	if err != nil || idx < 0 || idx >= len(*list) {
		return false
	}
	s := *list
	switch parts[1] {
	case "jump":
		u.jumpToSourceIndexLocked(idx, session)
		return true
	case "up":
		if idx > 0 {
			s[idx-1], s[idx] = s[idx], s[idx-1]
			u.rebuildPreviewLocked(session, false)
			return true
		}
	case "down":
		if idx+1 < len(s) {
			s[idx+1], s[idx] = s[idx], s[idx+1]
			u.rebuildPreviewLocked(session, false)
			return true
		}
	case "rm":
		if isImageList && session != nil && session.AssetsDir() != "" && s[idx].AssetFile != "" {
			_ = os.Remove(filepath.Join(session.AssetsDir(), s[idx].AssetFile))
		}
		*list = append(s[:idx], s[idx+1:]...)
		if u.activeTab == "merge" && u.mergeListPage*fileListPageSize >= len(*list) && u.mergeListPage > 0 {
			u.mergeListPage--
		} else if u.activeTab == "images" && u.imageListPage*fileListPageSize >= len(*list) && u.imageListPage > 0 {
			u.imageListPage--
		} else if u.activeTab == "office" {
			u.officePreviewFiles = nil
			if u.officeListPage*fileListPageSize >= len(*list) && u.officeListPage > 0 {
				u.officeListPage--
			}
		}
		u.scrollSmooth = false
		u.rebuildPreviewLocked(session, false)
		return true
	}
	return false
}

func downscaleImageToMaxDim(src image.Image, maxDim int) image.Image {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 || (w <= maxDim && h <= maxDim) {
		return src
	}
	scale := float64(maxDim) / float64(max(w, h))
	nw := max(int(math.Round(float64(w)*scale)), 1)
	nh := max(int(math.Round(float64(h)*scale)), 1)
	dst := image.NewRGBA(image.Rect(0, 0, nw, nh))
	draw.BiLinear.Scale(dst, dst.Bounds(), src, b, draw.Src, nil)
	return dst
}

func probeFileItem(ctx context.Context, renderer pdfeng.PageRenderer, path string, assetsDir string, copyImageAsset bool, nextSeq func() int) liveFileItem {
	info, err := os.Stat(path)
	sizeStr := ""
	var fileSize int64
	if err == nil {
		fileSize = info.Size()
		sizeStr = formatLiveFileSize(fileSize)
	}
	item := liveFileItem{
		Path:      path,
		Name:      filepath.Base(path),
		SizeStr:   sizeStr,
		PageCount: -1,
	}
	if strings.EqualFold(filepath.Ext(path), ".pdf") && renderer != nil {
		if dims, dimErr := pdfeng.AllPageDimensions(ctx, renderer, path); dimErr == nil && len(dims) > 0 {
			item.PageCount = len(dims)
			item.PageSizes = make([]pageSize, len(dims))
			for i, d := range dims {
				w, h := d.Width, d.Height
				if w <= 0 || h <= 0 {
					w, h = defaultPageW, defaultPageH
				}
				item.PageSizes[i] = pageSize{W: w, H: h}
			}
		} else if cnt, cntErr := renderer.PageCount(ctx, path); cntErr == nil && cnt > 0 {
			item.PageCount = cnt
			item.PageSizes = make([]pageSize, cnt)
			for i := range item.PageSizes {
				item.PageSizes[i] = pageSize{W: defaultPageW, H: defaultPageH}
			}
		}
	}
	if copyImageAsset {
		var cfgW, cfgH int
		if f, openErr := os.Open(path); openErr == nil {
			if cfg, _, decErr := image.DecodeConfig(f); decErr == nil && cfg.Width > 0 && cfg.Height > 0 {
				cfgW, cfgH = cfg.Width, cfg.Height
				item.ImgW = float64(cfg.Width)
				item.ImgH = float64(cfg.Height)
			}
			_ = f.Close()
		}
		ext := strings.ToLower(filepath.Ext(path))
		directSafeExt := ext == ".png" || ext == ".jpg" || ext == ".jpeg"
		if assetsDir != "" && cfgW > 0 && cfgH > 0 {
			if directSafeExt && fileSize > 0 && fileSize <= maxImageDirectCopy && cfgW <= maxImagePreviewDim && cfgH <= maxImagePreviewDim {
				if data, readErr := os.ReadFile(path); readErr == nil && len(data) > 0 {
					name := fmt.Sprintf("img_%d%s", nextSeq(), ext)
					if writeAssetPNGBytes(assetsDir, name, data) == nil {
						item.AssetRef = "asset:" + name
						item.AssetFile = name
					}
				}
			} else if int64(cfgW)*int64(cfgH) <= maxImageDecodePixels {
				if f, openErr := os.Open(path); openErr == nil {
					img, _, decErr := image.Decode(f)
					_ = f.Close()
					if decErr == nil && img != nil {
						scaled := downscaleImageToMaxDim(img, maxImagePreviewDim)
						if pngBytes, encErr := encodeAssetPNG(scaled); encErr == nil {
							name := fmt.Sprintf("img_%d.png", nextSeq())
							if writeAssetPNGBytes(assetsDir, name, pngBytes) == nil {
								item.AssetRef = "asset:" + name
								item.AssetFile = name
							}
						}
					}
				}
			}
		}
	}
	return item
}

func (u *LiveUI) makeItemLocked(ctx context.Context, path string, session *pluginapi.UISession, copyImageAsset bool) liveFileItem {
	assetsDir := ""
	if session != nil {
		assetsDir = session.AssetsDir()
	}
	return probeFileItem(ctx, u.renderer, path, assetsDir, copyImageAsset, func() int {
		u.assetSeq++
		return u.assetSeq
	})
}

func (u *LiveUI) stageFilesLocked(ctx context.Context, tab string, paths []string, copyImageAsset bool, session *pluginapi.UISession) {
	if len(paths) == 0 {
		return
	}
	u.stageGen++
	gen := u.stageGen
	assetsDir := ""
	if session != nil {
		assetsDir = session.AssetsDir()
	}
	renderer := u.renderer

	applyItems := func(items []liveFileItem, skippedInvalid int) {
		switch tab {
		case "merge":
			var valid []liveFileItem
			for _, it := range items {
				if it.PageCount <= 0 {
					skippedInvalid++
					continue
				}
				valid = append(valid, it)
			}
			u.mergeFiles = append(u.mergeFiles, valid...)
			if skippedInvalid > 0 {
				u.inlineError = u.t("pdf.err_invalid_pdf_skipped", "Some PDF files could not be opened or have no pages.")
			}
			u.scrollSmooth = false
			u.rebuildPreviewLocked(session, false)
		case "split":
			if len(items) > 0 {
				if items[0].PageCount <= 0 {
					u.inlineError = u.t("pdf.sign_open_failed", "Failed to open PDF or PDF has no pages.")
					return
				}
				u.splitFile = &items[0]
				u.scrollSmooth = false
				u.rebuildPreviewLocked(session, true)
				u.validateSplitInputsLocked()
			}
		case "images":
			var valid []liveFileItem
			for _, it := range items {
				if it.ImgW <= 0 || it.ImgH <= 0 {
					skippedInvalid++
					continue
				}
				valid = append(valid, it)
			}
			u.imageFiles = append(u.imageFiles, valid...)
			if skippedInvalid > 0 {
				u.inlineError = u.t("pdf.err_invalid_image_skipped", "Some image files could not be decoded.")
			}
			u.scrollSmooth = false
			u.rebuildPreviewLocked(session, false)
		case "office":
			u.officeFiles = append(u.officeFiles, items...)
			u.officePreviewFiles = nil
			u.scrollSmooth = false
			u.rebuildPreviewLocked(session, true)
		}
	}

	// Unit tests without a session run inline for deterministic assertions.
	if session == nil {
		items := make([]liveFileItem, 0, len(paths))
		for _, p := range paths {
			items = append(items, u.makeItemLocked(ctx, p, nil, copyImageAsset))
		}
		applyItems(items, 0)
		return
	}

	u.probing = true
	baseCtx := u.sessionCtx
	if baseCtx == nil {
		baseCtx = ctx
	}
	log := u.loggerLocked(session)
	probeCtx := pluginapi.WithLogger(baseCtx, log)
	u.workerWG.Add(1)
	go func() {
		defer u.workerWG.Done()
		items := make([]liveFileItem, 0, len(paths))
		for _, p := range paths {
			if probeCtx.Err() != nil {
				break
			}
			it := probeFileItem(probeCtx, renderer, p, assetsDir, copyImageAsset, func() int {
				u.mu.Lock()
				u.assetSeq++
				seq := u.assetSeq
				u.mu.Unlock()
				return seq
			})
			items = append(items, it)
		}
		u.mu.Lock()
		if u.stageGen != gen || (u.sessionCtx != nil && u.sessionCtx.Err() != nil) {
			for _, it := range items {
				if it.AssetFile != "" && assetsDir != "" {
					_ = os.Remove(filepath.Join(assetsDir, it.AssetFile))
				}
			}
			u.mu.Unlock()
			return
		}
		u.probing = false
		applyItems(items, 0)
		u.mu.Unlock()
		_ = u.renderAndSend(session)
	}()
}

func (u *LiveUI) rebuildPreviewLocked(session *pluginapi.UISession, resetScroll bool) {
	u.docGen++
	u.resetRenderCtxLocked()
	u.inFlightRenders = make(map[pageAssetKey]bool)
	u.clearPageAssetsLocked(session)
	u.previewPages = nil

	var pages []previewPage
	addPDFFiles := func(items []liveFileItem) {
		for sIdx, it := range items {
			if it.PageCount <= 0 {
				continue
			}
			for p := 1; p <= it.PageCount; p++ {
				dim := pageSize{W: defaultPageW, H: defaultPageH}
				if p-1 < len(it.PageSizes) {
					dim = it.PageSizes[p-1]
				}
				pages = append(pages, previewPage{
					Kind:       "pdf",
					SourcePath: it.Path,
					SourceName: it.Name,
					SourceIdx:  sIdx,
					PDFPage:    p,
					GlobalPage: len(pages) + 1,
					W:          dim.W,
					H:          dim.H,
				})
			}
		}
	}

	switch u.activeTab {
	case "merge":
		addPDFFiles(u.mergeFiles)
	case "split":
		if u.splitFile != nil {
			addPDFFiles([]liveFileItem{*u.splitFile})
		}
	case "images":
		for idx, it := range u.imageFiles {
			w, h := defaultPageW, defaultPageH
			if it.ImgW > 0 && it.ImgH > 0 {
				w = defaultPageW
				h = defaultPageW * (it.ImgH / it.ImgW)
				if h < 180 {
					h = 180
				}
				if h > 1100 {
					h = 1100
				}
			}
			pages = append(pages, previewPage{
				Kind:       "image",
				SourcePath: it.Path,
				SourceName: it.Name,
				SourceIdx:  idx,
				PDFPage:    1,
				GlobalPage: len(pages) + 1,
				W:          w,
				H:          h,
				ImageAsset: it.AssetRef,
			})
		}
	case "office":
		if len(u.officePreviewFiles) > 0 {
			addPDFFiles(u.officePreviewFiles)
		}
	case "sign":
		if u.signFile != nil {
			addPDFFiles([]liveFileItem{*u.signFile})
		}
	}

	u.previewPages = pages
	if len(pages) == 0 {
		u.currentPage = 1
		u.scrollY = 0
		u.targetScrollY = 0
		return
	}
	if resetScroll || u.currentPage < 1 || u.currentPage > len(pages) {
		u.currentPage = 1
		u.scrollY = 0
		u.targetScrollY = 0
		u.scrollSeq++
	}
	if resetScroll {
		u.computeFitZoomLocked()
		u.zoom = u.fitZoom
	}
	u.triggerVisiblePageRendersLocked(session)
}

func (u *LiveUI) computeFitZoomLocked() {
	if len(u.previewPages) == 0 {
		u.fitZoom = 1.0
		return
	}
	idx := min(max(u.currentPage-1, 0), len(u.previewPages)-1)
	refPage := u.previewPages[idx]
	if refPage.W <= 0 {
		refPage = u.previewPages[0]
	}
	railW := float64(u.railWidth)
	if u.railCollapsed {
		railW = 48
	}
	vpW := u.viewportW
	if vpW <= 0 {
		vpW = 900
	}
	availW := vpW - 64
	if !u.viewportFromScroll && vpW >= 720 {
		availW -= railW
	}
	if availW < 200 {
		availW = 200
	}
	z := availW / max(refPage.W, 1)
	if z < 0.45 {
		z = 0.45
	} else if z > 1.6 {
		z = 1.6
	}
	u.fitZoom = z
}

func (u *LiveUI) fitZoomLocked(session *pluginapi.UISession) bool {
	u.computeFitZoomLocked()
	return u.setZoomLocked(u.fitZoom, session)
}

func (u *LiveUI) setZoomLocked(z float64, session *pluginapi.UISession) bool {
	if math.IsNaN(z) || math.IsInf(z, 0) || z <= 0 {
		return false
	}
	if z < minZoomFactor {
		z = minZoomFactor
	} else if z > maxZoomFactor {
		z = maxZoomFactor
	}
	if math.Abs(z-u.zoom) < 0.002 {
		return false
	}
	u.zoom = z
	if len(u.previewPages) == 0 {
		return true
	}
	targetY := u.pageTopYLocked(u.currentPage) - 24
	if targetY < 0 {
		targetY = 0
	}
	if targetY > maxScrollTargetY {
		targetY = maxScrollTargetY
	}
	u.targetScrollY = targetY
	u.scrollSmooth = false
	u.scrollSeq++

	if u.zoomDebounce != nil {
		u.zoomDebounce.Stop()
	}
	docGen := u.docGen
	sCtx := u.sessionCtx
	u.zoomDebounce = time.AfterFunc(100*time.Millisecond, func() {
		u.mu.Lock()
		if u.docGen != docGen || len(u.previewPages) == 0 || (sCtx != nil && sCtx.Err() != nil) {
			u.mu.Unlock()
			return
		}
		u.triggerVisiblePageRendersLocked(session)
		u.mu.Unlock()
	})
	return true
}

func (u *LiveUI) effectiveZoomLocked() float64 {
	if u.zoom <= 0 {
		return 1.0
	}
	return u.zoom
}

func (u *LiveUI) pageTopYLocked(globalPage int) float64 {
	const pageGap = 24.0
	const topPad = 24.0
	y := topPad
	z := u.effectiveZoomLocked()
	for i := 1; i < globalPage && i <= len(u.previewPages); i++ {
		ph := float64(min(max(int(math.Round(u.previewPages[i-1].H*z)), 100), 8192))
		y += ph + pageGap
	}
	return y
}

func (u *LiveUI) jumpToPageLocked(globalPage int, session *pluginapi.UISession) bool {
	if len(u.previewPages) == 0 {
		return false
	}
	if globalPage < 1 {
		globalPage = 1
	} else if globalPage > len(u.previewPages) {
		globalPage = len(u.previewPages)
	}
	targetY := u.pageTopYLocked(globalPage) - 24
	if targetY < 0 {
		targetY = 0
	}
	if targetY > maxScrollTargetY {
		targetY = maxScrollTargetY
	}
	if u.currentPage == globalPage && math.Abs(u.targetScrollY-targetY) < 1.0 {
		return false
	}
	u.currentPage = globalPage
	u.scrollSeq++
	u.scrollSmooth = true
	u.targetScrollY = targetY
	u.triggerVisiblePageRendersLocked(session)
	return true
}

func (u *LiveUI) jumpToSourceIndexLocked(sourceIdx int, session *pluginapi.UISession) {
	for _, pg := range u.previewPages {
		if pg.SourceIdx == sourceIdx {
			u.jumpToPageLocked(pg.GlobalPage, session)
			return
		}
	}
}

func (u *LiveUI) handleViewportScrollLocked(val string, session *pluginapi.UISession) bool {
	parts := strings.Split(val, ",")
	if len(parts) < 4 {
		return false
	}
	sy, e2 := strconv.ParseFloat(strings.TrimSpace(parts[1]), 64)
	cw, e3 := strconv.ParseFloat(strings.TrimSpace(parts[2]), 64)
	ch, e4 := strconv.ParseFloat(strings.TrimSpace(parts[3]), 64)
	if e2 != nil {
		return false
	}
	if e3 == nil && cw > 0 {
		u.viewportW = cw
		u.viewportFromScroll = true
	}
	if e4 == nil && ch > 0 {
		u.viewportH = ch
	}
	u.scrollY = sy

	if len(u.previewPages) <= 1 {
		return false
	}
	const pageGap = 24.0
	const topPad = 24.0
	z := u.effectiveZoomLocked()
	firstPageH := float64(min(max(int(math.Round(u.previewPages[0].H*z)), 100), 8192))
	vpH := u.viewportH
	if vpH <= 0 {
		vpH = 600
	}
	focusOffset := min(200.0, min(max(vpH*0.25, 24.0), firstPageH*0.5))
	focusY := sy + focusOffset
	if focusY < 0 {
		focusY = 0
	}
	currY := topPad
	found := 1
	for i := 1; i <= len(u.previewPages); i++ {
		ph := float64(min(max(int(math.Round(u.previewPages[i-1].H*z)), 100), 8192))
		if focusY >= currY && focusY <= currY+ph+pageGap {
			found = i
			break
		}
		if focusY > currY+ph {
			found = i
		}
		currY += ph + pageGap
	}
	if found != u.currentPage {
		u.currentPage = found
		u.triggerVisiblePageRendersLocked(session)
		return true
	}
	return false
}

func (u *LiveUI) handleViewportZoomLocked(val string, session *pluginapi.UISession) bool {
	factor, err := strconv.ParseFloat(strings.TrimSpace(val), 64)
	if err != nil || factor <= 0 || math.IsNaN(factor) || math.IsInf(factor, 0) {
		return false
	}
	nextZoom := u.effectiveZoomLocked() * factor
	return u.setZoomLocked(nextZoom, session)
}

func (u *LiveUI) isPageRenderWantedLocked(pdfPath string, pdfPage int, scale1000 int) bool {
	if len(u.previewPages) == 0 {
		return false
	}
	curScale1000 := int(math.Round(pdfeng.QuantizeRenderScale(u.effectiveZoomLocked()) * 1000))
	if scale1000 != curScale1000 {
		return false
	}
	start := max(u.currentPage-4, 1)
	end := min(u.currentPage+4, len(u.previewPages))
	for p := start; p <= end; p++ {
		pg := u.previewPages[p-1]
		if pg.Kind == "pdf" && pg.SourcePath == pdfPath && pg.PDFPage == pdfPage {
			return true
		}
	}
	return false
}

func (u *LiveUI) isAssetVisibleLocked(key pageAssetKey) bool {
	if key.docGen != u.docGen || len(u.previewPages) == 0 {
		return false
	}
	curScale1000 := int(math.Round(pdfeng.QuantizeRenderScale(u.effectiveZoomLocked()) * 1000))
	if key.scale1000 != curScale1000 {
		return false
	}
	start := max(u.currentPage-4, 1)
	end := min(u.currentPage+4, len(u.previewPages))
	for p := start; p <= end; p++ {
		pg := u.previewPages[p-1]
		if pg.Kind == "pdf" && pg.SourcePath == key.sourcePath && pg.PDFPage == key.pageNum {
			return true
		}
	}
	return false
}

func (u *LiveUI) triggerVisiblePageRendersLocked(session *pluginapi.UISession) {
	if len(u.previewPages) == 0 {
		return
	}
	scale := pdfeng.QuantizeRenderScale(u.effectiveZoomLocked())
	start := max(u.currentPage-2, 1)
	end := min(u.currentPage+2, len(u.previewPages))
	for p := start; p <= end; p++ {
		pg := u.previewPages[p-1]
		if pg.Kind == "pdf" {
			u.requestPageRenderLocked(pg.SourcePath, pg.PDFPage, scale, session)
		}
	}
}

func (u *LiveUI) requestPageRenderLocked(pdfPath string, pdfPage int, scale float64, session *pluginapi.UISession) {
	if u.renderer == nil || pdfPath == "" || pdfPage < 1 {
		return
	}
	scale1000 := int(math.Round(scale * 1000))
	key := pageAssetKey{
		sourcePath: pdfPath,
		docGen:     u.docGen,
		pageNum:    pdfPage,
		scale1000:  scale1000,
	}
	if _, ok := u.pageAssets[key]; ok {
		if elem, hasElem := u.pageAssetElems[key]; hasElem {
			u.pageAssetLRU.MoveToFront(elem)
		}
		return
	}
	if u.inFlightRenders[key] {
		return
	}
	if _, failed := u.previewRenderErr[key]; failed {
		return
	}

	assetsDir := ""
	if session != nil {
		assetsDir = session.AssetsDir()
	}

	if cachedPNG, ok := u.pagePNGCache.Get(pdfPath, pdfPage, scale); ok {
		if assetsDir == "" {
			return
		}
		u.inFlightRenders[key] = true
		u.assetSeq++
		fileName := fmt.Sprintf("page-%d-g%d-s%d-v%d.png", key.pageNum, key.docGen, key.scale1000, u.assetSeq)
		docGen := u.docGen
		sCtx := u.sessionCtx
		u.workerWG.Add(1)
		go func() {
			defer u.workerWG.Done()
			err := writeAssetPNGBytes(assetsDir, fileName, cachedPNG)
			u.mu.Lock()
			delete(u.inFlightRenders, key)
			if err != nil || u.docGen != docGen || (sCtx != nil && sCtx.Err() != nil) {
				if err == nil {
					_ = os.Remove(filepath.Join(assetsDir, fileName))
				}
				u.mu.Unlock()
				return
			}
			u.registerPageAssetLocked(key, fileName, session)
			u.mu.Unlock()
			_ = u.renderAndSend(session)
		}()
		return
	}

	u.inFlightRenders[key] = true
	docGen := u.docGen
	renderer := u.renderer
	sem := u.renderSem
	rCtx := u.renderCtx
	if rCtx == nil {
		rCtx = context.Background()
	}
	rCtx = pluginapi.WithLogger(rCtx, u.loggerLocked(session))
	sCtx := u.sessionCtx
	u.workerWG.Add(1)
	go func() {
		defer u.workerWG.Done()
		select {
		case sem <- struct{}{}:
		case <-rCtx.Done():
			u.mu.Lock()
			delete(u.inFlightRenders, key)
			u.mu.Unlock()
			return
		}
		defer func() { <-sem }()

		u.mu.Lock()
		stillWanted := u.docGen == docGen && u.isPageRenderWantedLocked(pdfPath, pdfPage, scale1000)
		if !stillWanted {
			delete(u.inFlightRenders, key)
			u.mu.Unlock()
			return
		}
		u.mu.Unlock()

		img, err := renderer.RenderPage(rCtx, pdfPath, pdfPage, scale)
		if err != nil {
			u.mu.Lock()
			delete(u.inFlightRenders, key)
			if u.docGen != docGen || errors.Is(err, context.Canceled) || (sCtx != nil && sCtx.Err() != nil) {
				u.mu.Unlock()
				return
			}
			if errors.Is(err, pdfeng.ErrPDFiumMissing) || errors.Is(err, pdfeng.ErrPDFiumInvalid) || errors.Is(err, pdfeng.ErrNoPreviewEngine) {
				u.previewEngineErr = err
			} else {
				u.previewRenderErr[key] = pluginapi.RedactString(err.Error())
			}
			u.mu.Unlock()
			_ = u.renderAndSend(session)
			return
		}
		if img == nil || rCtx.Err() != nil {
			u.mu.Lock()
			delete(u.inFlightRenders, key)
			u.mu.Unlock()
			return
		}

		pngBytes, encErr := encodeAssetPNG(img)
		if encErr != nil || len(pngBytes) == 0 || rCtx.Err() != nil {
			u.mu.Lock()
			delete(u.inFlightRenders, key)
			u.mu.Unlock()
			return
		}

		var fileName string
		if assetsDir != "" {
			u.mu.Lock()
			u.assetSeq++
			seq := u.assetSeq
			u.mu.Unlock()
			fileName = fmt.Sprintf("page-%d-g%d-s%d-v%d.png", key.pageNum, key.docGen, key.scale1000, seq)
			if err := writeAssetPNGBytes(assetsDir, fileName, pngBytes); err != nil {
				fileName = ""
			}
		}

		u.mu.Lock()
		delete(u.inFlightRenders, key)
		if u.docGen != docGen || (sCtx != nil && sCtx.Err() != nil) {
			if fileName != "" && assetsDir != "" {
				_ = os.Remove(filepath.Join(assetsDir, fileName))
			}
			u.mu.Unlock()
			return
		}
		u.previewEngineErr = nil
		delete(u.previewRenderErr, key)
		u.pagePNGCache.Put(pdfPath, pdfPage, scale, pngBytes)
		if fileName != "" {
			u.registerPageAssetLocked(key, fileName, session)
		}
		u.mu.Unlock()

		_ = u.renderAndSend(session)
	}()
}

func (u *LiveUI) registerPageAssetLocked(key pageAssetKey, fileName string, session *pluginapi.UISession) {
	ref := "asset:" + fileName
	if oldRef, exists := u.pageAssets[key]; exists {
		if oldFn, ok := u.pageAssetFiles[oldRef]; ok && oldFn != fileName && session != nil && session.AssetsDir() != "" {
			_ = os.Remove(filepath.Join(session.AssetsDir(), oldFn))
		}
		delete(u.pageAssetFiles, oldRef)
	}
	u.pageAssets[key] = ref
	u.pageAssetFiles[ref] = fileName
	if elem, ok := u.pageAssetElems[key]; ok {
		u.pageAssetLRU.MoveToFront(elem)
	} else {
		u.pageAssetElems[key] = u.pageAssetLRU.PushFront(key)
	}
	u.evictPageAssetsLocked(session)
}

func (u *LiveUI) evictPageAssetsLocked(session *pluginapi.UISession) {
	if u.pageAssetLRU.Len() <= maxOnDiskPageAssets {
		return
	}
	dir := ""
	if session != nil {
		dir = session.AssetsDir()
	}
	for elem := u.pageAssetLRU.Back(); elem != nil && u.pageAssetLRU.Len() > maxOnDiskPageAssets; {
		prev := elem.Prev()
		k := elem.Value.(pageAssetKey)
		if u.isAssetVisibleLocked(k) {
			elem = prev
			continue
		}
		u.pageAssetLRU.Remove(elem)
		delete(u.pageAssetElems, k)
		if ref, ok := u.pageAssets[k]; ok {
			if fn, hasFn := u.pageAssetFiles[ref]; hasFn && dir != "" {
				_ = os.Remove(filepath.Join(dir, fn))
			}
			delete(u.pageAssetFiles, ref)
			delete(u.pageAssets, k)
		}
		elem = prev
	}
}

func (u *LiveUI) pageAssetRefLocked(pg previewPage) string {
	if pg.Kind == "image" {
		return pg.ImageAsset
	}
	scale := pdfeng.QuantizeRenderScale(u.effectiveZoomLocked())
	exactKey := pageAssetKey{
		sourcePath: pg.SourcePath,
		docGen:     u.docGen,
		pageNum:    pg.PDFPage,
		scale1000:  int(math.Round(scale * 1000)),
	}
	if ref, ok := u.pageAssets[exactKey]; ok {
		return ref
	}
	bestDist := math.MaxFloat64
	bestRef := ""
	target := int(math.Round(scale * 1000))
	for k, ref := range u.pageAssets {
		if k.docGen != u.docGen || k.sourcePath != pg.SourcePath || k.pageNum != pg.PDFPage {
			continue
		}
		d := math.Abs(float64(k.scale1000 - target))
		if d < bestDist {
			bestDist = d
			bestRef = ref
		}
	}
	return bestRef
}

func (u *LiveUI) clearPageAssetsLocked(session *pluginapi.UISession) {
	if session != nil && session.AssetsDir() != "" {
		dir := session.AssetsDir()
		for _, fn := range u.pageAssetFiles {
			_ = os.Remove(filepath.Join(dir, fn))
		}
	}
	u.pageAssets = make(map[pageAssetKey]string)
	u.pageAssetFiles = make(map[string]string)
	if u.pageAssetLRU != nil {
		u.pageAssetLRU.Init()
	}
	u.pageAssetElems = make(map[pageAssetKey]*list.Element)
	u.previewRenderErr = make(map[pageAssetKey]string)
}

func (u *LiveUI) clearImageAssetsLocked(session *pluginapi.UISession) {
	if session != nil && session.AssetsDir() != "" {
		dir := session.AssetsDir()
		for _, it := range u.imageFiles {
			if it.AssetFile != "" {
				_ = os.Remove(filepath.Join(dir, it.AssetFile))
			}
		}
	}
}

func (u *LiveUI) defaultOutputPathLocked() string {
	switch u.activeTab {
	case "merge":
		return filepath.Join(u.outputDir, normalizePDFName(u.mergeOutputName, "merged.pdf"))
	case "split":
		return filepath.Join(u.outputDir, normalizePDFName(u.splitOutputName, "extracted.pdf"))
	case "images":
		return filepath.Join(u.outputDir, normalizePDFName(u.imageOutputName, "images.pdf"))
	default:
		return u.outputDir
	}
}

func (u *LiveUI) canRunLocked() bool {
	if u.running || u.probing {
		return false
	}
	if strings.TrimSpace(u.outputDir) == "" || !filepath.IsAbs(u.outputDir) {
		return false
	}
	switch u.activeTab {
	case "merge":
		return len(u.mergeFiles) >= 2
	case "split":
		if u.splitFile == nil || u.splitFile.Path == "" || u.splitFile.PageCount <= 0 {
			return false
		}
		if u.splitMode == "range" {
			maxPage := max(u.splitFile.PageCount, 0)
			ranges, errMsg := u.validatePageRange(u.splitPageRange, maxPage)
			return errMsg == "" && len(ranges) > 0
		}
		_, errMsg := u.validateSplitSpan(u.splitSpan)
		return errMsg == ""
	case "images":
		return len(u.imageFiles) >= 1
	case "office":
		return len(u.officeFiles) >= 1
	default:
		return false
	}
}

func (u *LiveUI) validateSplitInputsLocked() {
	u.splitRangeErr = ""
	u.splitSpanErr = ""
	maxPage := 0
	if u.splitFile != nil && u.splitFile.PageCount > 0 {
		maxPage = u.splitFile.PageCount
	}
	if u.splitMode == "range" {
		if strings.TrimSpace(u.splitPageRange) != "" {
			if _, errMsg := u.validatePageRange(u.splitPageRange, maxPage); errMsg != "" {
				u.splitRangeErr = errMsg
			}
		}
	} else {
		if _, errMsg := u.validateSplitSpan(u.splitSpan); errMsg != "" {
			u.splitSpanErr = errMsg
		}
	}
}

func (u *LiveUI) validateSplitSpan(raw string) (int, string) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 1, ""
	}
	n, err := strconv.Atoi(trimmed)
	if err != nil || n < 1 {
		return 0, u.t("pdf.err_split_span", "Pages per file must be a whole number >= 1.")
	}
	return n, ""
}

func (u *LiveUI) validatePageRange(raw string, maxPage int) ([]string, string) {
	parts := parsePageRanges(raw)
	if len(parts) == 0 {
		return nil, ""
	}
	for _, part := range parts {
		if strings.Contains(part, "-") {
			bounds := strings.Split(part, "-")
			if len(bounds) != 2 {
				return nil, fmt.Sprintf(u.t("pdf.err_range_syntax", "Invalid page range %q. Use e.g. 1-3, 5."), part)
			}
			sStr := strings.TrimSpace(bounds[0])
			eStr := strings.TrimSpace(bounds[1])
			start, e1 := strconv.Atoi(sStr)
			end, e2 := strconv.Atoi(eStr)
			if e1 != nil || e2 != nil || start < 1 || end < 1 {
				return nil, fmt.Sprintf(u.t("pdf.err_range_min", "Invalid page range %q. Page numbers must be >= 1."), part)
			}
			if maxPage > 0 && (start > maxPage || end > maxPage) {
				return nil, fmt.Sprintf(u.t("pdf.err_range_bounds", "Page range %q exceeds document length (%d pages)."), part, maxPage)
			}
			continue
		}
		p, err := strconv.Atoi(part)
		if err != nil || p < 1 {
			return nil, fmt.Sprintf(u.t("pdf.err_page_syntax", "Invalid page number %q. Use e.g. 1-3, 5."), part)
		}
		if maxPage > 0 && p > maxPage {
			return nil, fmt.Sprintf(u.t("pdf.err_page_bounds", "Page %d exceeds document length (%d pages)."), p, maxPage)
		}
	}
	return parts, ""
}

func (u *LiveUI) startJobLocked(ctx context.Context, session *pluginapi.UISession, explicitOutFile string, authorized bool) {
	if strings.TrimSpace(u.outputDir) == "" || !filepath.IsAbs(u.outputDir) {
		u.inlineError = u.t("pdf.err_output_dir", "Choose a valid output folder first.")
		return
	}
	var pdfJob pdfeng.PDFJob
	switch u.activeTab {
	case "merge":
		if len(u.mergeFiles) < 2 {
			u.inlineError = u.t("pdf.err_need_two_pdfs", "Select at least two PDF files to merge.")
			return
		}
		outFile := explicitOutFile
		if outFile == "" {
			outFile = filepath.Join(u.outputDir, normalizePDFName(u.mergeOutputName, "merged.pdf"))
		}
		inFiles := make([]string, len(u.mergeFiles))
		for i, f := range u.mergeFiles {
			inFiles[i] = f.Path
		}
		pdfJob = pdfeng.PDFJob{
			Op:         pdfeng.OpMerge,
			InputFiles: inFiles,
			OutputFile: outFile,
		}
	case "split":
		if u.splitFile == nil || u.splitFile.Path == "" {
			u.inlineError = u.t("pdf.err_select_pdf", "Select a PDF file first.")
			return
		}
		if u.splitMode == "range" {
			ranges, errMsg := u.validatePageRange(u.splitPageRange, max(u.splitFile.PageCount, 0))
			if errMsg != "" || len(ranges) == 0 {
				if errMsg == "" {
					errMsg = u.t("pdf.err_enter_range", "Enter a valid page selection (e.g. 1-3, 5).")
				}
				u.splitRangeErr = errMsg
				u.inlineError = errMsg
				return
			}
			outFile := explicitOutFile
			if outFile == "" {
				outFile = filepath.Join(u.outputDir, normalizePDFName(u.splitOutputName, "extracted.pdf"))
			}
			pdfJob = pdfeng.PDFJob{
				Op:         pdfeng.OpExtract,
				InputFiles: []string{u.splitFile.Path},
				OutputFile: outFile,
				PageRanges: ranges,
			}
		} else {
			span, errMsg := u.validateSplitSpan(u.splitSpan)
			if errMsg != "" {
				u.splitSpanErr = errMsg
				u.inlineError = errMsg
				return
			}
			pdfJob = pdfeng.PDFJob{
				Op:         pdfeng.OpSplit,
				InputFiles: []string{u.splitFile.Path},
				OutputDir:  u.outputDir,
				PageSpan:   span,
			}
		}
	case "images":
		if len(u.imageFiles) == 0 {
			u.inlineError = u.t("pdf.err_need_image", "Select at least one image.")
			return
		}
		outFile := explicitOutFile
		if outFile == "" {
			outFile = filepath.Join(u.outputDir, normalizePDFName(u.imageOutputName, "images.pdf"))
		}
		inFiles := make([]string, len(u.imageFiles))
		for i, f := range u.imageFiles {
			inFiles[i] = f.Path
		}
		pdfJob = pdfeng.PDFJob{
			Op:         pdfeng.OpImages,
			InputFiles: inFiles,
			OutputFile: outFile,
		}
	case "office":
		if len(u.officeFiles) == 0 {
			u.inlineError = u.t("pdf.err_need_office", "Select at least one Office document.")
			return
		}
		inFiles := make([]string, len(u.officeFiles))
		for i, f := range u.officeFiles {
			inFiles[i] = f.Path
		}
		pdfJob = pdfeng.PDFJob{
			Op:           pdfeng.OpOffice,
			InputFiles:   inFiles,
			OutputDir:    u.outputDir,
			SofficePath:  u.sofficePath,
			OfficeEngine: u.officeEngine,
		}
	default:
		return
	}

	baseCtx := ctx
	if u.sessionCtx != nil {
		baseCtx = u.sessionCtx
	}
	log := u.loggerLocked(session)
	jobCtx, cancel := context.WithCancel(pluginapi.WithLogger(baseCtx, log))
	u.jobGen++
	curGen := u.jobGen
	u.jobCancel = cancel
	u.running = true
	u.jobTab = u.activeTab
	u.inlineError = ""
	u.clearResultLocked()
	u.resultAuthorized = authorized
	u.progress = 5
	u.progressMsg = u.t("pdf.starting", "Starting...")

	renderer := u.renderer
	u.workerWG.Add(1)
	go func() {
		defer u.workerWG.Done()
		defer cancel()
		lastEmit := time.Now()
		res, err := pdfJob.Run(jobCtx, func(pr job.Progress) {
			now := time.Now()
			if now.Sub(lastEmit) < 100*time.Millisecond && pr.Done < 99 {
				return
			}
			lastEmit = now
			u.mu.Lock()
			if u.jobGen != curGen {
				u.mu.Unlock()
				return
			}
			u.progress = min(max(pr.Done, 0), 100)
			u.progressMsg = pr.Message
			u.mu.Unlock()
			_ = u.renderAndSend(session)
		})

		var converted []liveFileItem
		if err == nil && pdfJob.Op == pdfeng.OpOffice && len(res.Outputs) > 0 {
			for _, outPDF := range res.Outputs {
				converted = append(converted, probeFileItem(jobCtx, renderer, outPDF, "", false, nil))
			}
		}

		u.mu.Lock()
		if u.jobGen != curGen {
			u.mu.Unlock()
			return
		}
		u.running = false
		u.jobCancel = nil
		if err != nil {
			u.inlineError = u.mapPDFErrorLocked(err)
			u.progress = 0
			u.progressMsg = ""
		} else {
			u.progress = 100
			u.resultOutputs = res.Outputs
			if len(res.Outputs) == 1 && strings.EqualFold(filepath.Ext(res.Outputs[0]), ".pdf") {
				u.lastGeneratedPDF = res.Outputs[0]
				u.lastGeneratedPDFExists = true
			}
			u.resultMsg = res.Summary
			if u.resultMsg == "" {
				u.resultMsg = u.t("pdf.complete", "Completed")
			}
			if u.history != nil && len(res.Outputs) > 0 {
				_ = u.history.Add(pdfeng.HistoryItem{
					ID:          fmt.Sprintf("pdf-%d", time.Now().UnixNano()),
					Operation:   string(pdfJob.Op),
					Summary:     u.resultMsg,
					OutputFile:  res.Outputs[0],
					FileCount:   len(pdfJob.InputFiles),
					CompletedAt: time.Now(),
				})
			}
			if pdfJob.Op == pdfeng.OpOffice && len(converted) > 0 {
				u.officePreviewFiles = converted
				if u.activeTab == "office" {
					u.scrollSmooth = false
					u.rebuildPreviewLocked(session, true)
				}
			}
		}
		u.mu.Unlock()
		if err != nil {
			if errors.Is(err, context.Canceled) || errors.Is(err, job.ErrCanceled) {
				log.Warn("live job canceled", "op", string(pdfJob.Op))
			} else {
				log.Error("live job failed", "op", string(pdfJob.Op), "err", pluginapi.RedactString(err.Error()))
			}
		} else {
			log.Info("live job completed", "op", string(pdfJob.Op), "outputs", len(res.Outputs))
		}
		_ = u.renderAndSend(session)
	}()
}

func liveNode(id, kind string, props any, children ...pluginapi.UINode) pluginapi.UINode {
	var rawMap map[string]json.RawMessage
	if props != nil {
		if b, err := json.Marshal(props); err == nil {
			_ = json.Unmarshal(b, &rawMap)
		}
	}
	return pluginapi.UINode{
		ID:       id,
		Kind:     kind,
		Props:    rawMap,
		Children: children,
	}
}

func encodeAssetPNG(img image.Image) ([]byte, error) {
	if img == nil {
		return nil, fmt.Errorf("missing image")
	}
	var buf bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.BestSpeed}
	if err := enc.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func writeAssetPNGBytes(assetsDir, fileName string, data []byte) error {
	if assetsDir == "" || len(data) == 0 {
		return fmt.Errorf("missing assets dir")
	}
	dst := filepath.Join(assetsDir, fileName)
	tmp, err := os.CreateTemp(assetsDir, ".tmp-*.png")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, dst); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

func writeAssetPNG(assetsDir, fileName string, img image.Image) error {
	data, err := encodeAssetPNG(img)
	if err != nil {
		return err
	}
	return writeAssetPNGBytes(assetsDir, fileName, data)
}

func safeUIText(s string, maxBytes int) string {
	if maxBytes <= 0 || s == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(min(len(s), maxBytes))
	for _, r := range s {
		if r == '\r' || r == '\n' || r == '\t' {
			r = ' '
		} else if r < 0x20 || r == 0x7f || r == utf8.RuneError {
			continue
		}
		if b.Len()+utf8.RuneLen(r) > maxBytes {
			out := b.String()
			for len(out)+3 > maxBytes && len(out) > 0 {
				_, sz := utf8.DecodeLastRuneInString(out)
				out = out[:len(out)-sz]
			}
			return out + "..."
		}
		b.WriteRune(r)
	}
	return b.String()
}

func safeNodeIDToken(id string) string {
	var b strings.Builder
	b.Grow(min(len(id), 24))
	for i := 0; i < len(id) && b.Len() < 24; i++ {
		c := id[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_' || c == '-' {
			b.WriteByte(c)
		} else {
			b.WriteByte('_')
		}
	}
	if b.Len() == 0 {
		return "item"
	}
	return b.String()
}

func normalizePDFName(raw, fallback string) string {
	outName := strings.TrimSpace(raw)
	outName = strings.ReplaceAll(outName, `\`, "/")
	outName = filepath.Base(outName)
	outName = strings.TrimSpace(outName)
	if outName == "" || outName == "." || outName == ".." || strings.ContainsAny(outName, "/\\") {
		outName = fallback
	}
	if !strings.HasSuffix(strings.ToLower(outName), ".pdf") {
		outName += ".pdf"
	}
	return outName
}

func splitPickedPaths(raw string) []string {
	var out []string
	for _, line := range strings.Split(raw, "\n") {
		if t := strings.TrimSpace(line); t != "" {
			out = append(out, t)
		}
	}
	return out
}

func parsePageRanges(raw string) []string {
	var out []string
	for _, part := range strings.Split(raw, ",") {
		if t := strings.TrimSpace(part); t != "" {
			out = append(out, t)
		}
	}
	return out
}

func parseIncludedPages(raw string, maxPage int) map[int]bool {
	included := make(map[int]bool)
	if maxPage <= 0 {
		return included
	}
	for _, part := range parsePageRanges(raw) {
		if strings.Contains(part, "-") {
			bounds := strings.SplitN(part, "-", 2)
			start, e1 := strconv.Atoi(strings.TrimSpace(bounds[0]))
			end, e2 := strconv.Atoi(strings.TrimSpace(bounds[1]))
			if e1 == nil && e2 == nil {
				if start > end {
					start, end = end, start
				}
				for p := start; p <= end; p++ {
					if p >= 1 && p <= maxPage {
						included[p] = true
					}
				}
			}
			continue
		}
		if p, err := strconv.Atoi(part); err == nil && p >= 1 && p <= maxPage {
			included[p] = true
		}
	}
	return included
}

func togglePageInRange(raw string, page int, maxPage int) string {
	included := parseIncludedPages(raw, maxPage)
	if included[page] {
		delete(included, page)
	} else if page >= 1 && page <= maxPage {
		included[page] = true
	}
	if len(included) == 0 {
		return ""
	}
	pages := make([]int, 0, len(included))
	for p := range included {
		pages = append(pages, p)
	}
	sort.Ints(pages)

	var parts []string
	start, prev := pages[0], pages[0]
	for i := 1; i < len(pages); i++ {
		if pages[i] == prev+1 {
			prev = pages[i]
			continue
		}
		parts = append(parts, formatPageRun(start, prev))
		start, prev = pages[i], pages[i]
	}
	parts = append(parts, formatPageRun(start, prev))
	return strings.Join(parts, ", ")
}

func formatPageRun(start, end int) string {
	if start == end {
		return strconv.Itoa(start)
	}
	return fmt.Sprintf("%d-%d", start, end)
}

func expandHome(p string) string {
	return pdfeng.ExpandHome(p)
}

func isTildePath(p string) bool {
	p = strings.TrimSpace(p)
	return p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`)
}

// shouldKeepExpandedDir avoids clobbering a host-expanded absolute output_dir
// with an empty string or matching unexpanded tilde path read from disk.
func shouldKeepExpandedDir(existing, incoming string) bool {
	existing = strings.TrimSpace(existing)
	if existing == "" || !filepath.IsAbs(existing) {
		return false
	}
	incoming = strings.TrimSpace(incoming)
	if incoming == "" {
		return true
	}
	if !isTildePath(incoming) {
		return false
	}
	suffix := strings.TrimPrefix(filepath.ToSlash(incoming), "~")
	if suffix == "" || suffix == "/" {
		return true
	}
	return strings.HasSuffix(strings.ToLower(filepath.ToSlash(filepath.Clean(existing))), strings.ToLower(suffix))
}

func formatLiveFileSize(bytes int64) string {
	const unit = 1024
	if bytes < unit {
		return fmt.Sprintf("%d B", bytes)
	}
	div, exp := int64(unit), 0
	for n := bytes / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(bytes)/float64(div), "KMGTPE"[exp])
}
