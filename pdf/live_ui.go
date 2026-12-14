package pdf

import (
	"container/list"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	pdfeng "github.com/seiortech/mtools-plugin-pdf/internal/pdf"
	"github.com/seiortech/mtools-sdk/bindiscover"
	"github.com/seiortech/mtools-sdk/i18n"
	"github.com/seiortech/mtools-sdk/job"
	"github.com/seiortech/mtools-sdk/pluginapi"
	"github.com/seiortech/mtools-sdk/settings"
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
	sourcePath      string
	docGen          uint64
	pageNum         int
	scale1000       int
	modTimeUnixNano int64
	fileSize        int64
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
	history           pdfeng.HistoryRepository
	historyOpen       bool
	historyItems      []job.HistoryEntry
	renderer          pdfeng.PageRenderer
	previewEngineErr  error
	pdfiumDownloading bool
	pdfiumDownloadMsg string
	pdfiumDownloadErr string

	detectingOffice   bool
	detectModalOpen   bool
	detectCandidates  []bindiscover.Candidate
	detectSelectedIdx int
	discoverer        bindiscover.Discoverer
	detectTimeout     time.Duration
	detectCancel      context.CancelFunc

	sessionCtx    context.Context
	sessionCancel context.CancelFunc
	renderCtx     context.Context
	renderCancel  context.CancelFunc

	activeTab       string // "merge", "split", "organize", "convert", "protect", "compare", "sign"
	convertSubMode  string // "images", "office", "text_ocr"
	protectSubMode  string // "optimize", "password", "watermark", "redact", "forms"
	pluginsDataRoot string
	tesseractPath   string
	presets         *pdfeng.PresetStore

	// Merge
	mergeFiles       []liveFileItem
	mergeOutputName  string
	mergeListPage    int
	mergeInterleave  bool
	mergeReverseBack bool

	// Split / Extract
	splitFile       *liveFileItem
	splitMode       string // "all", "range", "bookmarks", "maxsize"
	splitSpan       string
	splitSpanErr    string
	splitMaxMB      string
	splitPageRange  string
	splitRangeErr   string
	splitOutputName string

	// Organize
	organizeFile       *liveFileItem
	organizeOps        []pdfeng.PageOrganizeOp
	organizeOutputName string
	organizeListPage   int

	// Text & OCR (Convert sub-mode)
	textFile      *liveFileItem
	textQuery     string
	textMatches   []pdfeng.TextMatch
	extractedText string
	ocrLang       string
	ocrRunning    bool
	ocrMsg        string
	ocrErr        string

	// Protect & Clean
	protectFile       *liveFileItem
	protectOutputName string
	optScrubMeta      bool
	optScrubAnnots    bool
	optScrubAttach    bool
	optScrubBookmarks bool
	encMode           string // "lock", "unlock"
	encUserPW         string
	encOwnerPW        string
	encAllowPrint     bool
	encAllowModify    bool
	encAllowExtract   bool
	wmMode            string // "watermark", "bates"
	wmText            string
	wmPos             string
	wmOpacity         float64
	wmRotation        float64
	wmOnTop           bool
	batesPrefix       string
	batesStart        string
	batesDigits       string
	redactBoxes       []pdfeng.RedactionBox
	redactLabel       string
	formFields        []pdfeng.FormFieldInfo
	formValues        map[string]string
	flattenRaster     bool
	presetNameInput   string

	// Visual Compare
	compareFileA     *liveFileItem
	compareFileB     *liveFileItem
	comparePage      int
	compareResult    *pdfeng.CompareResult
	compareAssetRef  string
	compareAssetFile string
	compareBusy      bool
	compareErr       string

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
	closed             bool
	docGen             uint64
	stageGen           uint64
	probing            bool
	probingTab         string
	previewPages       []previewPage
	currentPage        int
	zoom               float64
	fitZoom            float64
	viewportW          float64
	viewportH          float64
	previewPaneW       float64
	viewportFromScroll bool
	scrollY              float64
	targetScrollX        float64
	scrollHasX           bool
	targetScrollY        float64
	scrollSeq            uint64
	scrollSmooth         bool
	railWidth            float32
	railCollapsed        bool
	pageJumpExpanded     bool
	pageJumpInput        string
	shortcutsModalOpen   bool
	undoStack            []undoSnapshot
	redoStack            []undoSnapshot
	workerWG             sync.WaitGroup

	// Page PNG & on-disk asset cache (bounded LRU)
	pagePNGCache         *pdfeng.PageBytesCache
	pageAssets           map[pageAssetKey]string
	pageAssetFiles       map[string]string
	pageAssetLRU         *list.List
	pageAssetElems       map[pageAssetKey]*list.Element
	renderSem            chan struct{}
	inFlightRenders      map[pageAssetKey]bool
	previewRenderErr     map[pageAssetKey]string
	zoomDebounce         *time.Timer
	splitDebounce        *time.Timer
	pdfiumDownloadCancel context.CancelFunc
	pdfiumDownloadDone   float64
	assetSeq             int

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
	signUseSourceDir      bool
	vaultDeleteConfirmID  string
	vaultRenameID         string
	vaultRenameInput      string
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
	signStampText         string
	signStampDate         bool
	signAuditTrail        bool
	signVerifyResults     []pdfeng.SignatureVerification
	signVerifyRan         bool
	signVerifyErr         string
	queueOpen             bool
	batchQueue            []batchQueueItem
	batchSeq              int
	studio                studioState
}

type batchQueueItem struct {
	ID     string
	Label  string
	Job    pdfeng.PDFJob
	Status string // "pending", "running", "done", "error"
	Err    string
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
		activeTab:          "merge",
		convertSubMode:     "images",
		protectSubMode:     "optimize",
		mergeOutputName:    "merged.pdf",
		splitMode:          "all",
		splitSpan:          "1",
		splitMaxMB:         "5",
		splitOutputName:    "extracted.pdf",
		organizeOutputName: "organized.pdf",
		imageOutputName:    "images.pdf",
		ocrLang:            "eng",
		protectOutputName:  "protected.pdf",
		optScrubMeta:       true,
		encMode:            "lock",
		encAllowPrint:      true,
		wmMode:             "watermark",
		wmText:             "CONFIDENTIAL",
		wmPos:              "c",
		wmOpacity:          0.30,
		wmRotation:         45,
		wmOnTop:            true,
		batesPrefix:        "DOC-",
		batesStart:         "1",
		batesDigits:        "6",
		redactLabel:        "REDACTED",
		formValues:         make(map[string]string),
		comparePage:        1,
		signStampDate:      true,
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
		if u.vault != nil {
			u.vault.SetLogger(session.Logger())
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
		if dd := strings.TrimSpace(params.Settings[pluginapi.SettingPluginDataDir]); dd != "" {
			u.dataDir = filepath.Clean(dd)
			if u.history == nil {
				u.history = pdfeng.NewHistoryStore(u.dataDir)
			}
		} else if dd := strings.TrimSpace(os.Getenv("MTOOLS_PLUGIN_DATA")); dd != "" {
			u.dataDir = filepath.Clean(dd)
			if u.history == nil {
				u.history = pdfeng.NewHistoryStore(u.dataDir)
			}
		}
	}
	if u.history != nil {
		u.historyItems = u.history.All()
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
	if v, ok := settings["tesseract_path"]; ok {
		u.tesseractPath = pdfeng.ExpandHome(strings.TrimSpace(v))
	}
	if u.presets == nil && u.dataDir != "" {
		u.presets = pdfeng.NewPresetStore(u.dataDir)
	}
	u.signUseSourceDir = strings.EqualFold(strings.TrimSpace(settings["sign_use_source_dir"]), "true")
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
		settingsPath := filepath.Join(u.dataDir, "settings.json")
		if raw, err := os.ReadFile(settingsPath); err != nil {
			if !os.IsNotExist(err) {
				u.loggerLocked(session).Debug("failed to read settings.json", "err", pluginapi.RedactString(err.Error()))
			}
		} else {
			var parsed map[string]any
			if uerr := json.Unmarshal(raw, &parsed); uerr != nil {
				u.loggerLocked(session).Warn("failed to parse settings.json", "err", pluginapi.RedactString(uerr.Error()))
			} else {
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
	if u.appSettingsFile != "" {
		if raw, err := os.ReadFile(u.appSettingsFile); err != nil {
			if !os.IsNotExist(err) {
				u.loggerLocked(session).Debug("failed to read app_settings_file", "err", pluginapi.RedactString(err.Error()))
			}
		} else {
			var appParsed map[string]any
			if uerr := json.Unmarshal(raw, &appParsed); uerr != nil {
				u.loggerLocked(session).Warn("failed to parse app_settings_file", "err", pluginapi.RedactString(uerr.Error()))
			} else if lvl, ok := appParsed[pluginapi.SettingLogLevel].(string); ok && strings.TrimSpace(lvl) != "" {
				merged[pluginapi.SettingLogLevel] = strings.TrimSpace(lvl)
			}
		}
	}
	if lvl := strings.TrimSpace(merged[pluginapi.SettingLogLevel]); lvl != "" && session != nil {
		session.SetLogLevel(lvl)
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
		"log_level", merged[pluginapi.SettingLogLevel],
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
	explicit := pdfeng.ExpandHome(u.pdfiumCustomPath)
	if settings != nil && strings.TrimSpace(settings["pdfium_wasm_path"]) != "" {
		explicit = pdfeng.ExpandHome(strings.TrimSpace(settings["pdfium_wasm_path"]))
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
	u.closed = true
	u.docGen++
	u.stageGen++
	u.officeDetectGen++
	if u.zoomDebounce != nil {
		u.zoomDebounce.Stop()
		u.zoomDebounce = nil
	}
	if u.splitDebounce != nil {
		u.splitDebounce.Stop()
		u.splitDebounce = nil
	}
	if u.pdfiumDownloadCancel != nil {
		u.pdfiumDownloadCancel()
		u.pdfiumDownloadCancel = nil
	}
	if u.jobCancel != nil {
		u.jobCancel()
		u.jobCancel = nil
	}
	if u.signExportCancel != nil {
		u.signExportCancel()
		u.signExportCancel = nil
	}
	if u.detectCancel != nil {
		u.detectCancel()
		u.detectCancel = nil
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
	if session != nil && session.AssetsDir() != "" && u.compareAssetFile != "" {
		_ = os.Remove(filepath.Join(session.AssetsDir(), u.compareAssetFile))
		u.compareAssetFile = ""
		u.compareAssetRef = ""
	}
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

// SetHistoryRepository overrides the history repository (intended for tests).
func (u *LiveUI) SetHistoryRepository(repo pdfeng.HistoryRepository) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.history = repo
	if repo != nil {
		u.historyItems = repo.All()
	} else {
		u.historyItems = nil
	}
}

// SetDiscoverer overrides LibreOffice binary discovery (intended for tests).
func (u *LiveUI) SetDiscoverer(d bindiscover.Discoverer) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.discoverer = d
}

// SetDetectTimeout overrides the LibreOffice detection timeout (intended for tests).
func (u *LiveUI) SetDetectTimeout(d time.Duration) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.detectTimeout = d
}

func (u *LiveUI) startSofficeDetectLocked(session *pluginapi.UISession) {
	if u.detectingOffice {
		return
	}
	if u.detectCancel != nil {
		u.detectCancel()
	}
	timeout := u.detectTimeout
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	baseCtx := u.sessionCtx
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	dctx, cancel := context.WithTimeout(baseCtx, timeout)
	u.detectCancel = cancel
	u.detectingOffice = true
	u.inlineError = ""

	customPath := u.sofficePath
	sharedDir := ""
	if u.lastSettings != nil {
		sharedDir = u.lastSettings[pluginapi.SettingSharedToolsDir]
	}
	if session != nil && session.SharedToolsDir() != "" {
		sharedDir = session.SharedToolsDir()
	}
	dataDir := u.dataDir
	disc := u.discoverer
	log := u.loggerLocked(session)

	u.workerWG.Add(1)
	go func() {
		defer u.workerWG.Done()
		defer cancel()

		cands := pdfeng.DiscoverSofficeWith(dctx, disc, customPath, sharedDir, dataDir, true)

		u.mu.Lock()
		if u.sessionCtx != nil && u.sessionCtx.Err() != nil {
			u.mu.Unlock()
			return
		}
		u.detectingOffice = false
		switch len(cands) {
		case 0:
			if errors.Is(dctx.Err(), context.DeadlineExceeded) {
				u.inlineError = u.t("pdf.detect_timed_out", "LibreOffice auto-detect timed out. Set a custom path in Tool Settings.")
			} else {
				u.inlineError = u.t("pdf.detect_none_found", "No LibreOffice installation found. Install LibreOffice or set a custom path in Tool Settings.")
			}
			u.detectModalOpen = false
			u.detectCandidates = nil
			u.detectSelectedIdx = 0
		case 1:
			u.applyDetectedSofficeLocked(session, cands[0])
		default:
			u.detectCandidates = cands
			u.detectSelectedIdx = 0
			u.detectModalOpen = true
		}
		u.mu.Unlock()
		log.Info("soffice auto-detect complete", "candidates", len(cands))
		_ = u.renderAndSend(session)
	}()
}

func (u *LiveUI) applyDetectedSofficeLocked(session *pluginapi.UISession, cand bindiscover.Candidate) {
	chosen := filepath.Clean(strings.TrimSpace(cand.Path))
	if chosen == "" {
		return
	}
	u.sofficePath = chosen
	if u.lastSettings == nil {
		u.lastSettings = make(map[string]string)
	}
	u.lastSettings["soffice_path"] = chosen

	if u.dataDir != "" {
		settingsPath := filepath.Join(u.dataDir, "settings.json")
		if err := os.MkdirAll(u.dataDir, 0o700); err == nil {
			if store, err := settings.NewJSONSettingsStore(settingsPath, nil); err == nil {
				store.Set("soffice_path", chosen)
				if sErr := store.Save(); sErr != nil {
					u.loggerLocked(session).Warn("failed to save soffice_path to settings.json", "err", pluginapi.RedactString(sErr.Error()))
					u.inlineError = u.t("pdf.detect_save_warning", "Applied for this session, but saving settings.json failed.")
				}
			}
		}
	}
	u.scheduleOfficeDetectLocked(session)
}

func resolveHistoryEntryID(entries []job.HistoryEntry, targetSafeID string) string {
	rawIDs := make([]string, len(entries))
	for i, e := range entries {
		rawIDs[i] = e.ID
	}
	return pluginapi.ResolveHistoryItemID(rawIDs, targetSafeID)
}
