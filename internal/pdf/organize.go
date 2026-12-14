package pdf

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/pdfcpu/pdfcpu/pkg/api"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/model"
)

// PageOrganizeOp describes a single output page in OrganizePages.
type PageOrganizeOp struct {
	SourcePage int
	RotateDeg  int
	Blank      bool
}

// OrganizePages reorders, deletes, duplicates, rotates individual pages, or inserts blank pages.
func OrganizePages(ctx context.Context, inFile, outFile string, ops []PageOrganizeOp) error {
	if strings.TrimSpace(inFile) == "" {
		return ErrEmptyInput
	}
	if strings.TrimSpace(outFile) == "" {
		return ErrMissingOutput
	}
	if len(ops) == 0 {
		return ErrInvalidRange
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

	// Default blank page dimensions match page 1 (or A4 fallback).
	blankW, blankH := 595.28, 841.89
	if dims, err := api.PageDimsFile(ctx, inFile); err == nil && len(dims) > 0 && dims[0].Width > 0 && dims[0].Height > 0 {
		blankW, blankH = dims[0].Width, dims[0].Height
	}

	for _, op := range ops {
		if !op.Blank && (op.SourcePage < 1 || op.SourcePage > pageCount) {
			return fmt.Errorf("%w: page %d out of range [1,%d]", ErrInvalidRange, op.SourcePage, pageCount)
		}
	}

	outDir := filepath.Dir(outFile)
	if err := os.MkdirAll(outDir, 0755); err != nil {
		return fmt.Errorf("create destination directory: %w", err)
	}
	staging, err := os.MkdirTemp(outDir, ".mtools-org-*")
	if err != nil {
		return fmt.Errorf("create staging directory: %w", err)
	}
	defer os.RemoveAll(staging)

	conf := model.NewStatelessConfiguration()
	stepFiles := make([]string, 0, len(ops))
	for i, op := range ops {
		if err := ctx.Err(); err != nil {
			return err
		}
		stepPath := filepath.Join(staging, fmt.Sprintf("step_%04d.pdf", i+1))
		if op.Blank {
			if err := writeBlankPDFPage(stepPath, blankW, blankH); err != nil {
				return err
			}
			stepFiles = append(stepFiles, stepPath)
			continue
		}
		if err := api.CollectFile(ctx, inFile, stepPath, []string{strconv.Itoa(op.SourcePage)}, conf); err != nil {
			if isPDFPasswordErr(err) {
				return fmt.Errorf("%w (%w)", ErrPasswordRequired, err)
			}
			return err
		}
		rot := ((op.RotateDeg % 360) + 360) % 360
		if rot != 0 {
			rotPath := filepath.Join(staging, fmt.Sprintf("rot_%04d.pdf", i+1))
			if err := api.RotateFile(ctx, stepPath, rotPath, rot, nil, conf); err != nil {
				return err
			}
			stepPath = rotPath
		}
		stepFiles = append(stepFiles, stepPath)
	}

	stagedOut := filepath.Join(staging, "organized.pdf")
	if len(stepFiles) == 1 {
		if err := replaceFileAtomic(stepFiles[0], outFile); err != nil {
			return err
		}
		return nil
	}
	if err := MergePDFs(ctx, stepFiles, stagedOut); err != nil {
		return err
	}
	return replaceFileAtomic(stagedOut, outFile)
}

func writeBlankPDFPage(path string, wPt, hPt float64) error {
	if wPt <= 0 {
		wPt = 595.28
	}
	if hPt <= 0 {
		hPt = 841.89
	}
	var buf bytes.Buffer
	buf.WriteString("%PDF-1.4\n")
	objs := []string{
		"1 0 obj\n<< /Type /Catalog /Pages 2 0 R >>\nendobj\n",
		"2 0 obj\n<< /Type /Pages /Kids [3 0 R] /Count 1 >>\nendobj\n",
		fmt.Sprintf("3 0 obj\n<< /Type /Page /Parent 2 0 R /MediaBox [0 0 %.2f %.2f] /Contents 4 0 R /Resources << >> >>\nendobj\n", wPt, hPt),
		"4 0 obj\n<< /Length 0 >>\nstream\n\nendstream\nendobj\n",
	}
	offsets := make([]int, len(objs))
	for i, obj := range objs {
		offsets[i] = buf.Len()
		buf.WriteString(obj)
	}
	xrefOffset := buf.Len()
	buf.WriteString(fmt.Sprintf("xref\n0 %d\n0000000000 65535 f \n", len(objs)+1))
	for _, off := range offsets {
		buf.WriteString(fmt.Sprintf("%010d 00000 n \n", off))
	}
	buf.WriteString(fmt.Sprintf("trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, xrefOffset))
	return os.WriteFile(path, buf.Bytes(), 0600)
}
