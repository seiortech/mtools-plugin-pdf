package pdf

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/pdfcpu/pdfcpu/pkg/api"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/model"
	"github.com/seiortech/mtools-sdk/bindiscover"
	"github.com/seiortech/mtools-sdk/pluginapi"
)

var (
	ErrEmptyInput       = errors.New("no input files provided")
	ErrMissingOutput    = errors.New("missing output path")
	ErrInvalidRange     = errors.New("invalid page selection range")
	ErrMissingSoffice   = errors.New("libreoffice (soffice) executable not found")
	ErrConversionFailed = errors.New("office conversion failed")
	ErrUnknownAction    = errors.New("unknown action")
	ErrUnsupportedTool  = errors.New("unsupported tool")
	ErrNoBookmarks      = errors.New("pdf has no bookmarks")
	ErrMissingTesseract = errors.New("tesseract ocr engine not found")
	ErrInvalidPassword  = errors.New("invalid password configuration")
	ErrNoFormFields     = errors.New("pdf has no form fields")
)

// For test overriding
var (
	lookPath        = exec.LookPath
	statSoffice     = os.Stat
	discoverSoffice = DiscoverSoffice
)

// ExpandHome expands a leading ~, ~/ or ~\ to the user's home directory.
func ExpandHome(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	if p == "~" {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			return home
		}
		return p
	}
	if strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			return filepath.Join(home, p[2:])
		}
	}
	return p
}

func filterNonEmptyPaths(paths []string) []string {
	out := make([]string, 0, len(paths))
	for _, p := range paths {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func isPDFPasswordErr(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, pdfcpu.ErrWrongPassword) {
		return true
	}
	var pe *os.PathError
	if errors.As(err, &pe) || errors.Is(err, os.ErrNotExist) || errors.Is(err, os.ErrPermission) {
		return false
	}
	lower := strings.ToLower(err.Error())
	return strings.Contains(lower, "encrypted") || strings.Contains(lower, "password")
}

// MergePDFs merges input PDFs. pdfcpu stages the output before replacing it.
func MergePDFs(ctx context.Context, inFiles []string, outFile string) error {
	cleanIn := filterNonEmptyPaths(inFiles)
	if len(cleanIn) == 0 {
		return ErrEmptyInput
	}
	if strings.TrimSpace(outFile) == "" {
		return ErrMissingOutput
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	log := pluginapi.LoggerFromContext(ctx).With("component", "engine", "op", "merge")
	start := time.Now()
	if err := os.MkdirAll(filepath.Dir(outFile), 0755); err != nil {
		return fmt.Errorf("create destination directory: %w", err)
	}
	err := api.MergeCreateFile(ctx, cleanIn, outFile, false, model.NewStatelessConfiguration())
	if err != nil {
		if isPDFPasswordErr(err) {
			return fmt.Errorf("%w (%w)", ErrPasswordRequired, err)
		}
		log.Error("merge failed", "files", len(cleanIn), "err", pluginapi.RedactString(err.Error()))
		return err
	}
	log.Debug("merge completed", "files", len(cleanIn), "out", filepath.Base(outFile), "duration_ms", time.Since(start).Milliseconds())
	return nil
}

// naturalLess compares strings so embedded numbers sort numerically (e.g. doc_2.pdf < doc_10.pdf).
func naturalLess(a, b string) bool {
	i, j := 0, 0
	for i < len(a) && j < len(b) {
		ca, cb := a[i], b[j]
		da, db := unicode.IsDigit(rune(ca)), unicode.IsDigit(rune(cb))
		if da && db {
			ea := i
			for ea < len(a) && unicode.IsDigit(rune(a[ea])) {
				ea++
			}
			eb := j
			for eb < len(b) && unicode.IsDigit(rune(b[eb])) {
				eb++
			}
			na, errA := strconv.Atoi(a[i:ea])
			nb, errB := strconv.Atoi(b[j:eb])
			if errA == nil && errB == nil && na != nb {
				return na < nb
			}
			if a[i:ea] != b[j:eb] {
				return a[i:ea] < b[j:eb]
			}
			i, j = ea, eb
			continue
		}
		if ca != cb {
			return ca < cb
		}
		i++
		j++
	}
	return len(a) < len(b)
}

// SplitPDF splits a PDF into chunks of span pages (one page when span <= 0).
// Outputs are staged into a temporary directory on the destination filesystem
// so failures/cancellations cannot pollute outDir and pre-existing files are
// never reported as outputs of this operation.
func SplitPDF(ctx context.Context, inFile string, outDir string, span int) ([]string, error) {
	if strings.TrimSpace(inFile) == "" {
		return nil, ErrEmptyInput
	}
	if strings.TrimSpace(outDir) == "" {
		return nil, ErrMissingOutput
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	log := pluginapi.LoggerFromContext(ctx).With("component", "engine", "op", "split")
	start := time.Now()
	if err := os.MkdirAll(outDir, 0755); err != nil {
		return nil, fmt.Errorf("create destination directory: %w", err)
	}
	if span <= 0 {
		span = 1
	}
	staging, err := os.MkdirTemp(outDir, ".mtools-split-*")
	if err != nil {
		return nil, fmt.Errorf("create staging directory: %w", err)
	}
	defer os.RemoveAll(staging)

	if err := api.SplitFile(ctx, inFile, staging, span, model.NewStatelessConfiguration()); err != nil {
		if isPDFPasswordErr(err) {
			return nil, fmt.Errorf("%w (%w)", ErrPasswordRequired, err)
		}
		log.Error("split failed", "file", filepath.Base(inFile), "err", pluginapi.RedactString(err.Error()))
		return nil, err
	}
	outputs, err := publishStagingPDFs(ctx, staging, outDir)
	if err != nil {
		return nil, err
	}
	log.Debug("split completed", "file", filepath.Base(inFile), "chunks", len(outputs), "duration_ms", time.Since(start).Milliseconds())
	return outputs, nil
}

func publishStagingPDFs(ctx context.Context, staging, outDir string) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(staging)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, entry := range entries {
		if !entry.IsDir() && strings.HasSuffix(strings.ToLower(entry.Name()), ".pdf") {
			names = append(names, entry.Name())
		}
	}
	sort.Slice(names, func(i, j int) bool {
		return naturalLess(names[i], names[j])
	})

	outputs := make([]string, 0, len(names))
	createdOutputs := make([]string, 0, len(names))
	cleanupPublished := func() {
		for _, p := range createdOutputs {
			_ = os.Remove(p)
		}
	}
	for _, name := range names {
		if err := ctx.Err(); err != nil {
			cleanupPublished()
			return nil, err
		}
		src := filepath.Join(staging, name)
		dst := filepath.Join(outDir, name)
		_, statErr := os.Stat(dst)
		existed := statErr == nil
		if err := replaceFileAtomic(src, dst); err != nil {
			cleanupPublished()
			return nil, fmt.Errorf("publish split output %s: %w", name, err)
		}
		outputs = append(outputs, dst)
		if !existed {
			createdOutputs = append(createdOutputs, dst)
		}
	}
	return outputs, nil
}

// SplitPDFByBookmarks splits a PDF at each top-level bookmark start page (> 1).
func SplitPDFByBookmarks(ctx context.Context, inFile, outDir string) ([]string, error) {
	if strings.TrimSpace(inFile) == "" {
		return nil, ErrEmptyInput
	}
	if strings.TrimSpace(outDir) == "" {
		return nil, ErrMissingOutput
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f, err := os.Open(inFile)
	if err != nil {
		return nil, err
	}
	conf := model.NewStatelessConfiguration()
	bms, err := api.Bookmarks(ctx, f, conf)
	_ = f.Close()
	if err != nil {
		if isPDFPasswordErr(err) {
			return nil, fmt.Errorf("%w (%w)", ErrPasswordRequired, err)
		}
		return nil, err
	}
	seen := make(map[int]bool)
	var pageNrs []int
	for _, bm := range bms {
		if bm.PageFrom > 1 && !seen[bm.PageFrom] {
			seen[bm.PageFrom] = true
			pageNrs = append(pageNrs, bm.PageFrom)
		}
	}
	sort.Ints(pageNrs)
	if len(pageNrs) == 0 {
		return nil, ErrNoBookmarks
	}
	if err := os.MkdirAll(outDir, 0755); err != nil {
		return nil, fmt.Errorf("create destination directory: %w", err)
	}
	staging, err := os.MkdirTemp(outDir, ".mtools-splitbm-*")
	if err != nil {
		return nil, fmt.Errorf("create staging directory: %w", err)
	}
	defer os.RemoveAll(staging)

	if err := api.SplitByPageNrFile(ctx, inFile, staging, pageNrs, conf); err != nil {
		if isPDFPasswordErr(err) {
			return nil, fmt.Errorf("%w (%w)", ErrPasswordRequired, err)
		}
		return nil, err
	}
	return publishStagingPDFs(ctx, staging, outDir)
}

// SplitPDFByMaxSizeMB splits a PDF into sequential chunks not exceeding maxMB (at least 1 page per chunk).
func SplitPDFByMaxSizeMB(ctx context.Context, inFile, outDir string, maxMB float64) ([]string, error) {
	if strings.TrimSpace(inFile) == "" {
		return nil, ErrEmptyInput
	}
	if strings.TrimSpace(outDir) == "" {
		return nil, ErrMissingOutput
	}
	if maxMB <= 0 {
		return nil, fmt.Errorf("%w: maxMB must be > 0", ErrInvalidRange)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	totalPages, err := GetPageCount(ctx, inFile)
	if err != nil {
		return nil, err
	}
	if totalPages <= 0 {
		return nil, ErrEmptyInput
	}
	if err := os.MkdirAll(outDir, 0755); err != nil {
		return nil, fmt.Errorf("create destination directory: %w", err)
	}
	staging, err := os.MkdirTemp(outDir, ".mtools-splitsz-*")
	if err != nil {
		return nil, fmt.Errorf("create staging directory: %w", err)
	}
	defer os.RemoveAll(staging)

	pagesDir := filepath.Join(staging, "pages")
	if err := os.MkdirAll(pagesDir, 0755); err != nil {
		return nil, err
	}
	conf := model.NewStatelessConfiguration()
	if err := api.SplitFile(ctx, inFile, pagesDir, 1, conf); err != nil {
		if isPDFPasswordErr(err) {
			return nil, fmt.Errorf("%w (%w)", ErrPasswordRequired, err)
		}
		return nil, err
	}
	entries, err := os.ReadDir(pagesDir)
	if err != nil {
		return nil, err
	}
	var singleNames []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(strings.ToLower(e.Name()), ".pdf") {
			singleNames = append(singleNames, e.Name())
		}
	}
	sort.Slice(singleNames, func(i, j int) bool {
		return naturalLess(singleNames[i], singleNames[j])
	})

	maxBytes := int64(maxMB * 1024 * 1024)
	if maxBytes < 1024 {
		maxBytes = 1024
	}
	baseStem := strings.TrimSuffix(filepath.Base(inFile), filepath.Ext(inFile))
	if baseStem == "" {
		baseStem = "document"
	}

	var curGroup []string
	var curSize int64
	chunkIdx := 0
	flushGroup := func() error {
		if len(curGroup) == 0 {
			return nil
		}
		chunkIdx++
		chunkOut := filepath.Join(staging, fmt.Sprintf("%s_part_%03d.pdf", baseStem, chunkIdx))
		if len(curGroup) == 1 {
			if err := replaceFileAtomic(curGroup[0], chunkOut); err != nil {
				return err
			}
		} else {
			if err := MergePDFs(ctx, curGroup, chunkOut); err != nil {
				return err
			}
		}
		curGroup = nil
		curSize = 0
		return nil
	}

	for _, name := range singleNames {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		p := filepath.Join(pagesDir, name)
		fi, statErr := os.Stat(p)
		if statErr != nil {
			return nil, statErr
		}
		sz := fi.Size()
		if len(curGroup) > 0 && curSize+sz > maxBytes {
			if err := flushGroup(); err != nil {
				return nil, err
			}
		}
		curGroup = append(curGroup, p)
		curSize += sz
	}
	if err := flushGroup(); err != nil {
		return nil, err
	}
	_ = os.RemoveAll(pagesDir)
	return publishStagingPDFs(ctx, staging, outDir)
}

// MergePDFsInterleaved alternates pages from frontFile and backFile (optionally reversing backFile first).
func MergePDFsInterleaved(ctx context.Context, frontFile, backFile, outFile string, reverseBack bool) error {
	if strings.TrimSpace(frontFile) == "" || strings.TrimSpace(backFile) == "" {
		return ErrEmptyInput
	}
	if strings.TrimSpace(outFile) == "" {
		return ErrMissingOutput
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	outDir := filepath.Dir(outFile)
	if err := os.MkdirAll(outDir, 0755); err != nil {
		return fmt.Errorf("create destination directory: %w", err)
	}
	staging, err := os.MkdirTemp(outDir, ".mtools-interleave-*")
	if err != nil {
		return fmt.Errorf("create staging directory: %w", err)
	}
	defer os.RemoveAll(staging)

	conf := model.NewStatelessConfiguration()
	preparedBack := backFile
	if reverseBack {
		n, err := GetPageCount(ctx, backFile)
		if err != nil {
			return err
		}
		if n > 1 {
			revPages := make([]string, 0, n)
			for p := n; p >= 1; p-- {
				revPages = append(revPages, strconv.Itoa(p))
			}
			revPath := filepath.Join(staging, "back_reversed.pdf")
			if err := api.CollectFile(ctx, backFile, revPath, revPages, conf); err != nil {
				if isPDFPasswordErr(err) {
					return fmt.Errorf("%w (%w)", ErrPasswordRequired, err)
				}
				return err
			}
			preparedBack = revPath
		}
	}

	stagedOut := filepath.Join(staging, "interleaved.pdf")
	if err := api.MergeCreateZipFile(ctx, frontFile, preparedBack, stagedOut, conf); err != nil {
		if isPDFPasswordErr(err) {
			return fmt.Errorf("%w (%w)", ErrPasswordRequired, err)
		}
		return err
	}
	return replaceFileAtomic(stagedOut, outFile)
}

// ExtractPages collects a page selection into a PDF, preserving the old output on failure.
func ExtractPages(ctx context.Context, inFile string, outFile string, selectedPages []string) error {
	if strings.TrimSpace(inFile) == "" {
		return ErrEmptyInput
	}
	cleanPages := make([]string, 0, len(selectedPages))
	for _, p := range selectedPages {
		if t := strings.TrimSpace(p); t != "" {
			cleanPages = append(cleanPages, t)
		}
	}
	if len(cleanPages) == 0 {
		return ErrInvalidRange
	}
	if strings.TrimSpace(outFile) == "" {
		return ErrMissingOutput
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	log := pluginapi.LoggerFromContext(ctx).With("component", "engine", "op", "extract")
	start := time.Now()
	if err := os.MkdirAll(filepath.Dir(outFile), 0755); err != nil {
		return fmt.Errorf("create destination directory: %w", err)
	}
	err := api.CollectFile(ctx, inFile, outFile, cleanPages, model.NewStatelessConfiguration())
	if err != nil {
		if isPDFPasswordErr(err) {
			return fmt.Errorf("%w (%w)", ErrPasswordRequired, err)
		}
		log.Error("extract failed", "file", filepath.Base(inFile), "err", pluginapi.RedactString(err.Error()))
		return err
	}
	log.Debug("extract completed", "file", filepath.Base(inFile), "out", filepath.Base(outFile), "duration_ms", time.Since(start).Milliseconds())
	return nil
}

// ImagesToPDF replaces rather than appends to an existing output. Stage in the
// destination filesystem so errors/cancellation cannot destroy the previous PDF.
func ImagesToPDF(ctx context.Context, imgFiles []string, outFile string) error {
	cleanImgs := filterNonEmptyPaths(imgFiles)
	if len(cleanImgs) == 0 {
		return ErrEmptyInput
	}
	if strings.TrimSpace(outFile) == "" {
		return ErrMissingOutput
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	log := pluginapi.LoggerFromContext(ctx).With("component", "engine", "op", "images")
	start := time.Now()
	dir := filepath.Dir(outFile)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return fmt.Errorf("create destination directory: %w", err)
	}
	staging, err := os.MkdirTemp(dir, ".mtools-pdf-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(staging)
	tempFile := filepath.Join(staging, "output.pdf")
	if err := api.ImportImagesFile(ctx, cleanImgs, tempFile, nil, model.NewStatelessConfiguration()); err != nil {
		log.Error("images to pdf failed", "images", len(cleanImgs), "err", pluginapi.RedactString(err.Error()))
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := replaceFileAtomic(tempFile, outFile); err != nil {
		return err
	}
	log.Debug("images to pdf completed", "images", len(cleanImgs), "out", filepath.Base(outFile), "duration_ms", time.Since(start).Milliseconds())
	return nil
}

// GetPageCount uses stateless configuration instead of pdfcpu's user config directory.
func GetPageCount(ctx context.Context, inFile string) (int, error) {
	if strings.TrimSpace(inFile) == "" {
		return 0, ErrEmptyInput
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	f, err := os.Open(inFile)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	n, err := api.PageCount(ctx, f, model.NewStatelessConfiguration())
	if err != nil {
		if isPDFPasswordErr(err) {
			return 0, fmt.Errorf("%w (%w)", ErrPasswordRequired, err)
		}
		return 0, err
	}
	return n, nil
}

// FindSofficePath attempts to locate the LibreOffice soffice binary.
func FindSofficePath(customPath string) (string, error) {
	customPath = ExpandHome(customPath)
	if customPath != "" {
		info, err := statSoffice(customPath)
		if err == nil && !info.IsDir() {
			return customPath, nil
		}
	}

	// Known OS locations
	switch runtime.GOOS {
	case "darwin":
		candidates := []string{
			"/Applications/LibreOffice.app/Contents/MacOS/soffice",
		}
		if home := strings.TrimSpace(os.Getenv("HOME")); home != "" {
			candidates = append(candidates, filepath.Join(home, "Applications/LibreOffice.app/Contents/MacOS/soffice"))
		}
		for _, c := range candidates {
			if info, err := statSoffice(c); err == nil && !info.IsDir() {
				return c, nil
			}
		}
	case "windows":
		candidates := []string{
			`C:\Program Files\LibreOffice\program\soffice.exe`,
			`C:\Program Files (x86)\LibreOffice\program\soffice.exe`,
		}
		for _, c := range candidates {
			if info, err := statSoffice(c); err == nil && !info.IsDir() {
				return c, nil
			}
		}
	}

	// Search PATH
	if p, err := lookPath("soffice"); err == nil {
		return p, nil
	}
	if p, err := lookPath("libreoffice"); err == nil {
		return p, nil
	}

	// Fallback to bindiscover to bypass restricted sidecar PATH/HOME.
	if cands := discoverSoffice(context.Background(), customPath, "", "", false); len(cands) > 0 {
		return cands[0].Path, nil
	}

	return "", ErrMissingSoffice
}

// DiscoverSoffice discovers LibreOffice (soffice/libreoffice) installations across package managers and OS locations.
func DiscoverSoffice(ctx context.Context, customPath, sharedToolsDir, dataDir string, probeVersion bool) []bindiscover.Candidate {
	return DiscoverSofficeWith(ctx, nil, customPath, sharedToolsDir, dataDir, probeVersion)
}

// DiscoverSofficeWith runs LibreOffice discovery using the supplied Discoverer.
func DiscoverSofficeWith(ctx context.Context, d bindiscover.Discoverer, customPath, sharedToolsDir, dataDir string, probeVersion bool) []bindiscover.Candidate {
	if d == nil {
		d = bindiscover.Default()
	}
	var extraDirs []string
	switch runtime.GOOS {
	case "darwin":
		extraDirs = append(extraDirs, "/Applications/LibreOffice.app/Contents/MacOS")
		if home := strings.TrimSpace(os.Getenv("HOME")); home != "" {
			extraDirs = append(extraDirs, filepath.Join(home, "Applications/LibreOffice.app/Contents/MacOS"))
		}
	case "windows":
		for _, env := range []string{"PROGRAMFILES", "PROGRAMFILES(X86)"} {
			if base := strings.TrimSpace(os.Getenv(env)); base != "" {
				extraDirs = append(extraDirs, filepath.Join(base, "LibreOffice", "program"))
			}
		}
		if local := strings.TrimSpace(os.Getenv("LOCALAPPDATA")); local != "" {
			extraDirs = append(extraDirs, filepath.Join(local, "Programs", "LibreOffice", "program"))
		}
		extraDirs = append(extraDirs, `C:\Program Files\LibreOffice\program`, `C:\Program Files (x86)\LibreOffice\program`)
	}
	return d.Discover(ctx, bindiscover.Spec{
		Names:          []string{"soffice", "libreoffice"},
		ConfiguredPath: ExpandHome(strings.TrimSpace(customPath)),
		SharedToolsDir: strings.TrimSpace(sharedToolsDir),
		PluginDataDir:  strings.TrimSpace(dataDir),
		ExtraDirs:      extraDirs,
		VersionArgs:    []string{"--version"},
		ProbeVersion:   probeVersion,
	})
}

// DiscoverPdftoppm discovers pdftoppm installations across PATH and package managers.
func DiscoverPdftoppm(ctx context.Context, sharedToolsDir, dataDir string, probeVersion bool) []bindiscover.Candidate {
	return DiscoverPdftoppmWith(ctx, nil, sharedToolsDir, dataDir, probeVersion)
}

// DiscoverPdftoppmWith runs pdftoppm discovery using the supplied Discoverer.
func DiscoverPdftoppmWith(ctx context.Context, d bindiscover.Discoverer, sharedToolsDir, dataDir string, probeVersion bool) []bindiscover.Candidate {
	if d == nil {
		d = bindiscover.Default()
	}
	return d.Discover(ctx, bindiscover.Spec{
		Names:          []string{"pdftoppm"},
		SharedToolsDir: strings.TrimSpace(sharedToolsDir),
		PluginDataDir:  strings.TrimSpace(dataDir),
		VersionArgs:    []string{"-v"},
		ProbeVersion:   probeVersion,
	})
}

// FindPdftoppmPath locates pdftoppm via lookPath or bindiscover fallback.
func FindPdftoppmPath() (string, error) {
	if p, err := lookPath("pdftoppm"); err == nil {
		return p, nil
	}
	if cands := DiscoverPdftoppm(context.Background(), "", "", false); len(cands) > 0 {
		return cands[0].Path, nil
	}
	return "", errors.New("pdftoppm executable not found")
}

// ConvertOfficeToPDF converts a document (.docx, .xlsx, .pptx, etc.) to PDF
// using the default (auto-detected) local Office engine.
func ConvertOfficeToPDF(ctx context.Context, sofficePath string, inFile string, outDir string) (string, error) {
	return ConvertOfficeToPDFWithSpec(ctx, OfficeConvertSpec{
		Engine:      OfficeEngineAuto,
		SofficePath: sofficePath,
		InputFile:   inFile,
		OutputDir:   outDir,
	})
}
