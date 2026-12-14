package pdf

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/seiortech/mtools-sdk/job"
	"github.com/seiortech/mtools-sdk/pluginapi"
)

// OpType represents the PDF processing mode.
type OpType string

const (
	OpMerge           OpType = "merge"
	OpMergeInterleave OpType = "merge_interleave"
	OpSplit           OpType = "split"
	OpSplitBookmarks  OpType = "split_bookmarks"
	OpSplitMaxSize    OpType = "split_maxsize"
	OpExtract         OpType = "extract"
	OpOrganize        OpType = "organize"
	OpOptimize        OpType = "optimize"
	OpProtect         OpType = "protect"
	OpUnlock          OpType = "unlock"
	OpWatermark       OpType = "watermark"
	OpBates           OpType = "bates"
	OpFlatten         OpType = "flatten"
	OpImages          OpType = "images"
	OpOffice          OpType = "office"
)

// PDFJob configures and executes a PDF processing operation.
type PDFJob struct {
	Op              OpType
	InputFiles      []string
	OutputFile      string
	OutputDir       string
	PageSpan        int
	SplitMaxMB      float64
	PageRanges      []string
	ReverseBack     bool
	OrganizeOps     []PageOrganizeOp
	OptimizeOpts    OptimizeOptions
	ProtectOpts     ProtectOptions
	UnlockPassword  string
	WatermarkOpts   WatermarkOptions
	BatesOpts       BatesOptions
	FlattenRenderer PageRenderer
	FlattenDPI      float64
	SofficePath     string
	OfficeEngine    OfficeEngine
}

// Run executes the PDF operation as a background job.
func (j PDFJob) Run(ctx context.Context, progress func(job.Progress)) (res job.Result, err error) {
	if progress == nil {
		progress = func(job.Progress) {}
	}

	log := pluginapi.LoggerFromContext(ctx).With("component", "job", "op", string(j.Op))
	start := time.Now()
	log.Info("pdf job started", "files", len(j.InputFiles))
	defer func() {
		if errors.Is(err, context.Canceled) {
			err = job.ErrCanceled
		}
		dur := time.Since(start).Milliseconds()
		if err != nil {
			if errors.Is(err, job.ErrCanceled) {
				log.Warn("pdf job canceled", "duration_ms", dur)
			} else {
				log.Error("pdf job failed", "duration_ms", dur, "err", pluginapi.RedactString(err.Error()))
			}
			return
		}
		log.Info("pdf job completed", "outputs", len(res.Outputs), "duration_ms", dur)
	}()

	progress(job.Progress{Done: 10, Total: 100, Unit: "%", Message: "Starting " + string(j.Op) + "..."})

	select {
	case <-ctx.Done():
		return job.Result{}, ctx.Err()
	default:
	}

	switch j.Op {
	case OpMerge:
		if len(j.InputFiles) == 0 {
			return job.Result{}, ErrEmptyInput
		}
		progress(job.Progress{Done: 30, Total: 100, Unit: "%", Message: fmt.Sprintf("Merging %d files...", len(j.InputFiles))})
		if err := MergePDFs(ctx, j.InputFiles, j.OutputFile); err != nil {
			return job.Result{}, err
		}
		progress(job.Progress{Done: 100, Total: 100, Unit: "%", Message: "Merge completed"})
		return job.Result{
			Outputs: []string{j.OutputFile},
			Summary: fmt.Sprintf("Successfully merged %d files into %s", len(j.InputFiles), filepath.Base(j.OutputFile)),
		}, nil

	case OpSplit:
		if len(j.InputFiles) == 0 || j.InputFiles[0] == "" {
			return job.Result{}, ErrEmptyInput
		}
		progress(job.Progress{Done: 30, Total: 100, Unit: "%", Message: "Splitting PDF into pages..."})
		outFiles, err := SplitPDF(ctx, j.InputFiles[0], j.OutputDir, j.PageSpan)
		if err != nil {
			return job.Result{}, err
		}
		progress(job.Progress{Done: 100, Total: 100, Unit: "%", Message: "Split completed"})
		return job.Result{
			Outputs: outFiles,
			Summary: fmt.Sprintf("Split %s into %d files", filepath.Base(j.InputFiles[0]), len(outFiles)),
		}, nil

	case OpExtract:
		if len(j.InputFiles) == 0 || j.InputFiles[0] == "" {
			return job.Result{}, ErrEmptyInput
		}
		progress(job.Progress{Done: 30, Total: 100, Unit: "%", Message: "Extracting pages..."})
		if err := ExtractPages(ctx, j.InputFiles[0], j.OutputFile, j.PageRanges); err != nil {
			return job.Result{}, err
		}
		progress(job.Progress{Done: 100, Total: 100, Unit: "%", Message: "Extract completed"})
		return job.Result{
			Outputs: []string{j.OutputFile},
			Summary: fmt.Sprintf("Extracted pages (%s) from %s", strings.Join(j.PageRanges, ", "), filepath.Base(j.InputFiles[0])),
		}, nil

	case OpImages:
		if len(j.InputFiles) == 0 {
			return job.Result{}, ErrEmptyInput
		}
		progress(job.Progress{Done: 30, Total: 100, Unit: "%", Message: fmt.Sprintf("Converting %d images to PDF...", len(j.InputFiles))})
		if err := ImagesToPDF(ctx, j.InputFiles, j.OutputFile); err != nil {
			return job.Result{}, err
		}
		progress(job.Progress{Done: 100, Total: 100, Unit: "%", Message: "Conversion completed"})
		return job.Result{
			Outputs: []string{j.OutputFile},
			Summary: fmt.Sprintf("Converted %d images to %s", len(j.InputFiles), filepath.Base(j.OutputFile)),
		}, nil

	case OpOffice:
		cleanFiles := filterNonEmptyPaths(j.InputFiles)
		if len(cleanFiles) == 0 {
			return job.Result{}, ErrEmptyInput
		}
		if strings.TrimSpace(j.OutputDir) == "" {
			return job.Result{}, ErrMissingOutput
		}
		var outputs []string
		stems := DisambiguateOfficeStems(cleanFiles)
		total := len(cleanFiles)
		for i, f := range cleanFiles {
			select {
			case <-ctx.Done():
				return job.Result{}, ctx.Err()
			default:
			}

			pct := 20.0 + (float64(i)/float64(total))*70.0
			progress(job.Progress{
				Done:    pct,
				Total:   100,
				Unit:    "%",
				Message: fmt.Sprintf("Converting [%d/%d] %s...", i+1, total, filepath.Base(f)),
			})

			outPDF, err := ConvertOfficeToPDFWithSpec(ctx, OfficeConvertSpec{
				Engine:      j.OfficeEngine,
				SofficePath: j.SofficePath,
				InputFile:   f,
				OutputDir:   j.OutputDir,
				OutputName:  stems[i],
			})
			if err != nil {
				return job.Result{Outputs: outputs}, err
			}
			outputs = append(outputs, outPDF)
		}

		progress(job.Progress{Done: 100, Total: 100, Unit: "%", Message: "Office conversion completed"})
		return job.Result{
			Outputs: outputs,
			Summary: fmt.Sprintf("Converted %d document(s) to PDF", len(outputs)),
		}, nil

	case OpMergeInterleave:
		if len(j.InputFiles) < 2 {
			return job.Result{}, ErrEmptyInput
		}
		progress(job.Progress{Done: 35, Total: 100, Unit: "%", Message: "Interleaving PDF pages..."})
		if err := MergePDFsInterleaved(ctx, j.InputFiles[0], j.InputFiles[1], j.OutputFile, j.ReverseBack); err != nil {
			return job.Result{}, err
		}
		progress(job.Progress{Done: 100, Total: 100, Unit: "%", Message: "Interleaved merge completed"})
		return job.Result{
			Outputs: []string{j.OutputFile},
			Summary: fmt.Sprintf("Interleaved %s + %s into %s", filepath.Base(j.InputFiles[0]), filepath.Base(j.InputFiles[1]), filepath.Base(j.OutputFile)),
		}, nil

	case OpSplitBookmarks:
		if len(j.InputFiles) == 0 || j.InputFiles[0] == "" {
			return job.Result{}, ErrEmptyInput
		}
		progress(job.Progress{Done: 35, Total: 100, Unit: "%", Message: "Splitting by bookmarks..."})
		outFiles, err := SplitPDFByBookmarks(ctx, j.InputFiles[0], j.OutputDir)
		if err != nil {
			return job.Result{}, err
		}
		progress(job.Progress{Done: 100, Total: 100, Unit: "%", Message: "Bookmark split completed"})
		return job.Result{
			Outputs: outFiles,
			Summary: fmt.Sprintf("Split %s by bookmarks into %d files", filepath.Base(j.InputFiles[0]), len(outFiles)),
		}, nil

	case OpSplitMaxSize:
		if len(j.InputFiles) == 0 || j.InputFiles[0] == "" {
			return job.Result{}, ErrEmptyInput
		}
		progress(job.Progress{Done: 35, Total: 100, Unit: "%", Message: "Splitting by max file size..."})
		outFiles, err := SplitPDFByMaxSizeMB(ctx, j.InputFiles[0], j.OutputDir, j.SplitMaxMB)
		if err != nil {
			return job.Result{}, err
		}
		progress(job.Progress{Done: 100, Total: 100, Unit: "%", Message: "Size split completed"})
		return job.Result{
			Outputs: outFiles,
			Summary: fmt.Sprintf("Split %s into %d files (<= %.1f MB)", filepath.Base(j.InputFiles[0]), len(outFiles), j.SplitMaxMB),
		}, nil

	case OpOrganize:
		if len(j.InputFiles) == 0 || j.InputFiles[0] == "" {
			return job.Result{}, ErrEmptyInput
		}
		progress(job.Progress{Done: 35, Total: 100, Unit: "%", Message: "Organizing pages..."})
		if err := OrganizePages(ctx, j.InputFiles[0], j.OutputFile, j.OrganizeOps); err != nil {
			return job.Result{}, err
		}
		progress(job.Progress{Done: 100, Total: 100, Unit: "%", Message: "Organize completed"})
		return job.Result{
			Outputs: []string{j.OutputFile},
			Summary: fmt.Sprintf("Organized %d pages into %s", len(j.OrganizeOps), filepath.Base(j.OutputFile)),
		}, nil

	case OpOptimize:
		if len(j.InputFiles) == 0 || j.InputFiles[0] == "" {
			return job.Result{}, ErrEmptyInput
		}
		progress(job.Progress{Done: 35, Total: 100, Unit: "%", Message: "Optimizing and scrubbing PDF..."})
		rep, err := OptimizeAndScrub(ctx, j.InputFiles[0], j.OutputFile, j.OptimizeOpts)
		if err != nil {
			return job.Result{}, err
		}
		progress(job.Progress{Done: 100, Total: 100, Unit: "%", Message: "Optimization completed"})
		return job.Result{
			Outputs: []string{j.OutputFile},
			Summary: fmt.Sprintf("Optimized %s (%d -> %d bytes, %.1f%% saved)", filepath.Base(j.OutputFile), rep.BeforeBytes, rep.AfterBytes, rep.SavedPercent),
		}, nil

	case OpProtect:
		if len(j.InputFiles) == 0 || j.InputFiles[0] == "" {
			return job.Result{}, ErrEmptyInput
		}
		progress(job.Progress{Done: 35, Total: 100, Unit: "%", Message: "Encrypting PDF (AES-256)..."})
		if err := ProtectPDF(ctx, j.InputFiles[0], j.OutputFile, j.ProtectOpts); err != nil {
			return job.Result{}, err
		}
		progress(job.Progress{Done: 100, Total: 100, Unit: "%", Message: "Protection applied"})
		return job.Result{
			Outputs: []string{j.OutputFile},
			Summary: fmt.Sprintf("Protected %s with AES-256 encryption", filepath.Base(j.OutputFile)),
		}, nil

	case OpUnlock:
		if len(j.InputFiles) == 0 || j.InputFiles[0] == "" {
			return job.Result{}, ErrEmptyInput
		}
		progress(job.Progress{Done: 35, Total: 100, Unit: "%", Message: "Unlocking PDF..."})
		if err := UnlockPDF(ctx, j.InputFiles[0], j.OutputFile, j.UnlockPassword); err != nil {
			return job.Result{}, err
		}
		progress(job.Progress{Done: 100, Total: 100, Unit: "%", Message: "PDF unlocked"})
		return job.Result{
			Outputs: []string{j.OutputFile},
			Summary: fmt.Sprintf("Unlocked %s", filepath.Base(j.OutputFile)),
		}, nil

	case OpWatermark:
		if len(j.InputFiles) == 0 || j.InputFiles[0] == "" {
			return job.Result{}, ErrEmptyInput
		}
		progress(job.Progress{Done: 35, Total: 100, Unit: "%", Message: "Applying watermark..."})
		if err := ApplyWatermark(ctx, j.InputFiles[0], j.OutputFile, j.WatermarkOpts); err != nil {
			return job.Result{}, err
		}
		progress(job.Progress{Done: 100, Total: 100, Unit: "%", Message: "Watermark applied"})
		return job.Result{
			Outputs: []string{j.OutputFile},
			Summary: fmt.Sprintf("Watermarked %s", filepath.Base(j.OutputFile)),
		}, nil

	case OpBates:
		if len(j.InputFiles) == 0 || j.InputFiles[0] == "" {
			return job.Result{}, ErrEmptyInput
		}
		progress(job.Progress{Done: 35, Total: 100, Unit: "%", Message: "Applying Bates numbering..."})
		if err := ApplyBatesNumbering(ctx, j.InputFiles[0], j.OutputFile, j.BatesOpts); err != nil {
			return job.Result{}, err
		}
		progress(job.Progress{Done: 100, Total: 100, Unit: "%", Message: "Bates numbering applied"})
		return job.Result{
			Outputs: []string{j.OutputFile},
			Summary: fmt.Sprintf("Applied Bates numbering to %s", filepath.Base(j.OutputFile)),
		}, nil

	case OpFlatten:
		if len(j.InputFiles) == 0 || j.InputFiles[0] == "" {
			return job.Result{}, ErrEmptyInput
		}
		progress(job.Progress{Done: 35, Total: 100, Unit: "%", Message: "Flattening PDF..."})
		if err := FlattenPDF(ctx, j.InputFiles[0], j.OutputFile, j.FlattenRenderer, j.FlattenDPI); err != nil {
			return job.Result{}, err
		}
		progress(job.Progress{Done: 100, Total: 100, Unit: "%", Message: "Flatten completed"})
		return job.Result{
			Outputs: []string{j.OutputFile},
			Summary: fmt.Sprintf("Flattened %s", filepath.Base(j.OutputFile)),
		}, nil

	default:
		return job.Result{}, fmt.Errorf("%w: %s", ErrUnknownAction, j.Op)
	}
}
