package pdf

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"strings"

	"github.com/pdfcpu/pdfcpu/pkg/api"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/model"
)

// FormFieldInfo describes an AcroForm field in a PDF document.
type FormFieldInfo struct {
	ID     string
	Name   string
	Type   string
	Value  string
	Pages  []int
	Locked bool
}

// ListFormFields returns all AcroForm fields in inFile.
func ListFormFields(ctx context.Context, inFile string) ([]FormFieldInfo, error) {
	if strings.TrimSpace(inFile) == "" {
		return nil, ErrEmptyInput
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f, err := os.Open(inFile)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	conf := model.NewStatelessConfiguration()
	fields, err := api.FormFields(ctx, f, conf)
	if err != nil {
		if isPDFPasswordErr(err) {
			return nil, fmt.Errorf("%w (%w)", ErrPasswordRequired, err)
		}
		if strings.Contains(strings.ToLower(err.Error()), "no form available") {
			return nil, nil
		}
		return nil, err
	}
	out := make([]FormFieldInfo, 0, len(fields))
	for _, fld := range fields {
		out = append(out, FormFieldInfo{
			ID:     fld.ID,
			Name:   fld.Name,
			Type:   fmt.Sprintf("%v", fld.Typ),
			Value:  fld.V,
			Pages:  append([]int(nil), fld.Pages...),
			Locked: fld.Locked,
		})
	}
	return out, nil
}

// FillFormFields updates matching form field values (by ID or Name) and optionally locks all fields.
func FillFormFields(ctx context.Context, inFile, outFile string, values map[string]string, lockAfter bool) error {
	if strings.TrimSpace(inFile) == "" {
		return ErrEmptyInput
	}
	if strings.TrimSpace(outFile) == "" {
		return ErrMissingOutput
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	f, err := os.Open(inFile)
	if err != nil {
		return err
	}
	var jsonBuf bytes.Buffer
	conf := model.NewStatelessConfiguration()
	err = api.ExportFormJSON(ctx, f, &jsonBuf, filepath.Base(inFile), conf)
	_ = f.Close()
	if err != nil {
		if isPDFPasswordErr(err) {
			return fmt.Errorf("%w (%w)", ErrPasswordRequired, err)
		}
		return err
	}

	var doc map[string]any
	if err := json.Unmarshal(jsonBuf.Bytes(), &doc); err != nil {
		return fmt.Errorf("parse exported form json: %w", err)
	}
	formsSlice, _ := doc["forms"].([]any)
	if len(formsSlice) == 0 {
		return ErrNoFormFields
	}
	patchFieldSlice := func(items []any) {
		for _, raw := range items {
			m, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			id, _ := m["id"].(string)
			name, _ := m["name"].(string)
			if v, ok := values[id]; ok {
				m["value"] = v
			} else if v, ok := values[name]; ok {
				m["value"] = v
			}
		}
	}
	for _, rawForm := range formsSlice {
		fm, ok := rawForm.(map[string]any)
		if !ok {
			continue
		}
		for _, key := range []string{"textfield", "textarea", "checkbox", "radiobuttongroup", "combobox", "listbox", "datefield"} {
			if items, ok := fm[key].([]any); ok {
				patchFieldSlice(items)
			}
		}
	}
	updatedJSON, err := json.Marshal(doc)
	if err != nil {
		return err
	}

	outDir := filepath.Dir(outFile)
	if err := os.MkdirAll(outDir, 0755); err != nil {
		return fmt.Errorf("create destination directory: %w", err)
	}
	staging, err := os.MkdirTemp(outDir, ".mtools-form-*")
	if err != nil {
		return fmt.Errorf("create staging directory: %w", err)
	}
	defer os.RemoveAll(staging)

	inF, err := os.Open(inFile)
	if err != nil {
		return err
	}
	filledPath := filepath.Join(staging, "filled.pdf")
	outF, err := os.Create(filledPath)
	if err != nil {
		_ = inF.Close()
		return err
	}
	fillErr := api.FillForm(ctx, inF, bytes.NewReader(updatedJSON), outF, conf)
	_ = inF.Close()
	_ = outF.Close()
	if fillErr != nil {
		return fillErr
	}

	if lockAfter {
		lockedPath := filepath.Join(staging, "locked.pdf")
		if err := api.LockFormFieldsFile(ctx, filledPath, lockedPath, nil, conf); err != nil {
			return err
		}
		return replaceFileAtomic(lockedPath, outFile)
	}
	return replaceFileAtomic(filledPath, outFile)
}

// FlattenPDF locks form fields and strips annotations (or rasterizes all pages when dpi > 0 and renderer != nil).
func FlattenPDF(ctx context.Context, inFile, outFile string, renderer PageRenderer, dpi float64) error {
	if strings.TrimSpace(inFile) == "" {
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
	staging, err := os.MkdirTemp(outDir, ".mtools-flat-*")
	if err != nil {
		return fmt.Errorf("create staging directory: %w", err)
	}
	defer os.RemoveAll(staging)

	if dpi > 0 && renderer != nil {
		if dpi < 100 {
			dpi = 100
		} else if dpi > 300 {
			dpi = 300
		}
		pageCount, err := GetPageCount(ctx, inFile)
		if err != nil {
			return err
		}
		if pageCount <= 0 {
			return ErrEmptyInput
		}
		scale := dpi / 72.0
		pngs := make([]string, 0, pageCount)
		for p := 1; p <= pageCount; p++ {
			if err := ctx.Err(); err != nil {
				return err
			}
			img, err := renderer.RenderPage(ctx, inFile, p, scale)
			if err != nil {
				return err
			}
			pngPath := filepath.Join(staging, fmt.Sprintf("flat_%04d.png", p))
			f, err := os.Create(pngPath)
			if err != nil {
				return err
			}
			encErr := png.Encode(f, img)
			closeErr := f.Close()
			if encErr != nil {
				return encErr
			}
			if closeErr != nil {
				return closeErr
			}
			pngs = append(pngs, pngPath)
		}
		stagedOut := filepath.Join(staging, "flattened.pdf")
		if err := ImagesToPDF(ctx, pngs, stagedOut); err != nil {
			return err
		}
		return replaceFileAtomic(stagedOut, outFile)
	}

	conf := model.NewStatelessConfiguration()
	cur := filepath.Join(staging, "step_0.pdf")
	if err := api.OptimizeFile(ctx, inFile, cur, conf, nil); err != nil {
		if isPDFPasswordErr(err) {
			return fmt.Errorf("%w (%w)", ErrPasswordRequired, err)
		}
		return err
	}
	locked := filepath.Join(staging, "step_1.pdf")
	if err := api.LockFormFieldsFile(ctx, cur, locked, nil, conf); err == nil {
		cur = locked
	}
	noAnnots := filepath.Join(staging, "step_2.pdf")
	if err := api.RemoveAnnotationsFile(ctx, cur, noAnnots, nil, nil, nil, conf, false); err == nil {
		cur = noAnnots
	}
	return replaceFileAtomic(cur, outFile)
}
