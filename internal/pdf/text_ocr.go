package pdf

import (
	"context"
	"fmt"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// TextBox represents a normalized top-left bounding box in PDF points (72 DPI).
type TextBox struct {
	X float64
	Y float64
	W float64
	H float64
}

// PageText holds extracted text for a single 1-based PDF page.
type PageText struct {
	Page int
	Text string
}

// TextMatch represents a search hit on a single 1-based PDF page.
type TextMatch struct {
	Page    int
	Snippet string
	Count   int
	Boxes   []TextBox
}

// TextExtractor is an optional capability implemented by PDFiumRenderer.
type TextExtractor interface {
	ExtractPageText(ctx context.Context, path string, page int) (string, error)
	SearchPageText(ctx context.Context, path string, page int, query string) ([]TextBox, error)
}

// ExtractText extracts embedded Unicode text from selected pages (all pages when empty).
func ExtractText(ctx context.Context, inFile string, renderer PageRenderer, pages []int) ([]PageText, error) {
	if strings.TrimSpace(inFile) == "" {
		return nil, ErrEmptyInput
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	te, ok := renderer.(TextExtractor)
	if !ok || renderer == nil {
		return nil, ErrPDFiumMissing
	}
	total, err := GetPageCount(ctx, inFile)
	if err != nil {
		return nil, err
	}
	if len(pages) == 0 {
		pages = make([]int, total)
		for i := 0; i < total; i++ {
			pages[i] = i + 1
		}
	}
	out := make([]PageText, 0, len(pages))
	for _, p := range pages {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if p < 1 || p > total {
			continue
		}
		txt, err := te.ExtractPageText(ctx, inFile, p)
		if err != nil {
			return nil, err
		}
		out = append(out, PageText{Page: p, Text: txt})
	}
	return out, nil
}

// SearchText searches all pages for query and returns per-page match counts, snippets, and boxes.
func SearchText(ctx context.Context, inFile string, renderer PageRenderer, query string) ([]TextMatch, error) {
	if strings.TrimSpace(inFile) == "" {
		return nil, ErrEmptyInput
	}
	q := strings.TrimSpace(query)
	if q == "" {
		return nil, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	te, ok := renderer.(TextExtractor)
	if !ok || renderer == nil {
		return nil, ErrPDFiumMissing
	}
	total, err := GetPageCount(ctx, inFile)
	if err != nil {
		return nil, err
	}
	var matches []TextMatch
	lowerQ := strings.ToLower(q)
	for p := 1; p <= total; p++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		boxes, err := te.SearchPageText(ctx, inFile, p, q)
		if err != nil {
			return nil, err
		}
		if len(boxes) == 0 {
			continue
		}
		snippet := ""
		if txt, err := te.ExtractPageText(ctx, inFile, p); err == nil {
			idx := strings.Index(strings.ToLower(txt), lowerQ)
			if idx >= 0 {
				start := max(0, idx-32)
				end := min(len(txt), idx+len(q)+48)
				snippet = strings.TrimSpace(strings.ReplaceAll(txt[start:end], "\n", " "))
			}
		}
		matches = append(matches, TextMatch{
			Page:    p,
			Snippet: snippet,
			Count:   len(boxes),
			Boxes:   boxes,
		})
	}
	return matches, nil
}

// FindTesseractPath locates the local tesseract CLI binary.
func FindTesseractPath(custom string) (string, error) {
	c := ExpandHome(strings.TrimSpace(custom))
	if c != "" {
		if info, err := os.Stat(c); err == nil && !info.IsDir() {
			return c, nil
		}
		return "", ErrMissingTesseract
	}
	if p, err := lookPath("tesseract"); err == nil {
		return p, nil
	}
	return "", ErrMissingTesseract
}

// RunOfflineOCR renders each page to a temp PNG and runs the local tesseract CLI with restricted env.
func RunOfflineOCR(ctx context.Context, inFile string, renderer PageRenderer, lang, tesseractPath string, progress func(done, total int)) (string, error) {
	if strings.TrimSpace(inFile) == "" {
		return "", ErrEmptyInput
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	bin, err := FindTesseractPath(tesseractPath)
	if err != nil {
		return "", err
	}
	if renderer == nil {
		return "", ErrNoPreviewEngine
	}
	total, err := GetPageCount(ctx, inFile)
	if err != nil {
		return "", err
	}
	if total <= 0 {
		return "", ErrEmptyInput
	}
	lang = strings.TrimSpace(lang)
	if lang == "" {
		lang = "eng"
	}

	tmpDir, err := os.MkdirTemp("", "mtools-ocr-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmpDir)

	var b strings.Builder
	const scale = 200.0 / 72.0
	for p := 1; p <= total; p++ {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		img, err := renderer.RenderPage(ctx, inFile, p, scale)
		if err != nil {
			return "", err
		}
		pngPath := filepath.Join(tmpDir, fmt.Sprintf("page_%04d.png", p))
		f, err := os.Create(pngPath)
		if err != nil {
			return "", err
		}
		encErr := png.Encode(f, img)
		closeErr := f.Close()
		if encErr != nil {
			return "", encErr
		}
		if closeErr != nil {
			return "", closeErr
		}

		cmd := exec.CommandContext(ctx, bin, pngPath, "stdout", "-l", lang)
		cmd.Env = restrictedSubprocessEnv()
		setCmdHideWindow(cmd)
		out, err := cmd.Output()
		if err != nil {
			return "", fmt.Errorf("tesseract page %d: %w", p, err)
		}
		if p > 1 {
			b.WriteString("\n\n")
		}
		b.WriteString(fmt.Sprintf("--- Page %d ---\n", p))
		b.WriteString(strings.TrimSpace(string(out)))
		if progress != nil {
			progress(p, total)
		}
	}
	return b.String(), nil
}
