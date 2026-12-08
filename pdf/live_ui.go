package pdf

import (
	"container/list"
	"context"
	"embed"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	pdfeng "github.com/seiortech/mtools-plugin-pdf/internal/pdf"
	"github.com/seiortech/mtools-sdk/i18n"
	"github.com/seiortech/mtools-sdk/pluginapi"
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
