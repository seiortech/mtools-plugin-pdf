package pdf

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	pdfeng "github.com/seiortech/mtools-plugin-pdf/internal/pdf"
	"github.com/seiortech/mtools-sdk/job"
	"github.com/seiortech/mtools-sdk/pluginapi"
)

func (u *LiveUI) canRunLocked() bool {
	if u.running || (u.probing && u.probingTab == u.activeTab) {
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
		if u.splitMode == "maxsize" {
			v, err := strconv.ParseFloat(strings.TrimSpace(u.splitMaxMB), 64)
			return err == nil && v > 0
		}
		if u.splitMode == "bookmarks" {
			return true
		}
		_, errMsg := u.validateSplitSpan(u.splitSpan)
		return errMsg == ""
	case "organize":
		return u.organizeFile != nil && len(u.organizeOps) > 0
	case "convert":
		if u.convertSubMode == "office" {
			return len(u.officeFiles) >= 1
		}
		if u.convertSubMode == "text_ocr" {
			return false
		}
		return len(u.imageFiles) >= 1
	case "protect":
		if u.protectFile == nil || u.protectFile.Path == "" {
			return false
		}
		if u.protectSubMode == "password" {
			return strings.TrimSpace(u.encUserPW) != "" || strings.TrimSpace(u.encOwnerPW) != ""
		}
		if u.protectSubMode == "watermark" && u.wmMode != "bates" {
			return strings.TrimSpace(u.wmText) != ""
		}
		return true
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
			if start > end {
				return nil, fmt.Sprintf(u.t("pdf.err_range_order", "Invalid page range %q. Start page cannot exceed end page."), part)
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
		if u.mergeInterleave && len(u.mergeFiles) == 2 {
			pdfJob = pdfeng.PDFJob{
				Op:          pdfeng.OpMergeInterleave,
				InputFiles:  inFiles,
				OutputFile:  outFile,
				ReverseBack: u.mergeReverseBack,
			}
		} else {
			pdfJob = pdfeng.PDFJob{
				Op:         pdfeng.OpMerge,
				InputFiles: inFiles,
				OutputFile: outFile,
			}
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
		} else if u.splitMode == "bookmarks" {
			pdfJob = pdfeng.PDFJob{
				Op:         pdfeng.OpSplitBookmarks,
				InputFiles: []string{u.splitFile.Path},
				OutputDir:  u.outputDir,
			}
		} else if u.splitMode == "maxsize" {
			mb, err := strconv.ParseFloat(strings.TrimSpace(u.splitMaxMB), 64)
			if err != nil || mb <= 0 {
				u.inlineError = u.t("pdf.err_split_span", "Pages per file must be a whole number >= 1.")
				return
			}
			pdfJob = pdfeng.PDFJob{
				Op:         pdfeng.OpSplitMaxSize,
				InputFiles: []string{u.splitFile.Path},
				OutputDir:  u.outputDir,
				SplitMaxMB: mb,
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
	case "organize":
		if u.organizeFile == nil || len(u.organizeOps) == 0 {
			u.inlineError = u.t("pdf.err_select_pdf", "Select a PDF file first.")
			return
		}
		outFile := explicitOutFile
		if outFile == "" {
			outFile = filepath.Join(u.outputDir, normalizePDFName(u.organizeOutputName, "organized.pdf"))
		}
		opsCopy := make([]pdfeng.PageOrganizeOp, len(u.organizeOps))
		copy(opsCopy, u.organizeOps)
		pdfJob = pdfeng.PDFJob{
			Op:          pdfeng.OpOrganize,
			InputFiles:  []string{u.organizeFile.Path},
			OutputFile:  outFile,
			OrganizeOps: opsCopy,
		}
	case "convert":
		if u.convertSubMode == "office" {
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
		} else if u.convertSubMode == "images" {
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
		} else {
			return
		}
	case "protect":
		if u.protectFile == nil || u.protectFile.Path == "" {
			u.inlineError = u.t("pdf.err_select_pdf", "Select a PDF file first.")
			return
		}
		outFile := explicitOutFile
		if outFile == "" {
			outFile = filepath.Join(u.outputDir, normalizePDFName(u.protectOutputName, "protected.pdf"))
		}
		switch u.protectSubMode {
		case "optimize":
			pdfJob = pdfeng.PDFJob{
				Op:         pdfeng.OpOptimize,
				InputFiles: []string{u.protectFile.Path},
				OutputFile: outFile,
				OptimizeOpts: pdfeng.OptimizeOptions{
					ScrubMetadata:    u.optScrubMeta,
					ScrubAnnotations: u.optScrubAnnots,
					ScrubAttachments: u.optScrubAttach,
					ScrubBookmarks:   u.optScrubBookmarks,
				},
			}
		case "password":
			if u.encMode == "unlock" {
				pdfJob = pdfeng.PDFJob{
					Op:             pdfeng.OpUnlock,
					InputFiles:     []string{u.protectFile.Path},
					OutputFile:     outFile,
					UnlockPassword: u.encUserPW,
				}
			} else {
				pdfJob = pdfeng.PDFJob{
					Op:         pdfeng.OpProtect,
					InputFiles: []string{u.protectFile.Path},
					OutputFile: outFile,
					ProtectOpts: pdfeng.ProtectOptions{
						UserPassword:  u.encUserPW,
						OwnerPassword: u.encOwnerPW,
						AllowPrint:    u.encAllowPrint,
						AllowModify:   u.encAllowModify,
						AllowExtract:  u.encAllowExtract,
					},
				}
			}
		case "watermark":
			if u.wmMode == "bates" {
				startNum, _ := strconv.Atoi(strings.TrimSpace(u.batesStart))
				digits, _ := strconv.Atoi(strings.TrimSpace(u.batesDigits))
				pdfJob = pdfeng.PDFJob{
					Op:         pdfeng.OpBates,
					InputFiles: []string{u.protectFile.Path},
					OutputFile: outFile,
					BatesOpts: pdfeng.BatesOptions{
						Prefix:   u.batesPrefix,
						StartNum: startNum,
						Digits:   digits,
					},
				}
			} else {
				pdfJob = pdfeng.PDFJob{
					Op:         pdfeng.OpWatermark,
					InputFiles: []string{u.protectFile.Path},
					OutputFile: outFile,
					WatermarkOpts: pdfeng.WatermarkOptions{
						Text:     u.wmText,
						Position: u.wmPos,
						Opacity:  u.wmOpacity,
						Rotation: u.wmRotation,
						OnTop:    u.wmOnTop,
					},
				}
			}
		case "redact":
			if len(u.redactBoxes) == 0 {
				u.inlineError = u.t("pdf.err_redact_empty", "Add at least one redaction box first.")
				return
			}
			boxes := make([]pdfeng.RedactionBox, len(u.redactBoxes))
			copy(boxes, u.redactBoxes)
			u.runRedactJobLocked(ctx, session, u.protectFile.Path, outFile, boxes)
			return
		case "forms":
			if len(u.formValues) > 0 {
				vals := make(map[string]string, len(u.formValues))
				for k, v := range u.formValues {
					vals[k] = v
				}
				u.runFillFormsJobLocked(ctx, session, u.protectFile.Path, outFile, vals, true)
				return
			}
			dpi := 0.0
			if u.flattenRaster {
				dpi = 150
			}
			pdfJob = pdfeng.PDFJob{
				Op:              pdfeng.OpFlatten,
				InputFiles:      []string{u.protectFile.Path},
				OutputFile:      outFile,
				FlattenRenderer: u.renderer,
				FlattenDPI:      dpi,
			}
		default:
			return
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
				outFile := res.Outputs[0]
				title := filepath.Base(outFile)
				if title == "" || title == "." {
					title = string(pdfJob.Op)
				}
				if hErr := u.history.Add(pdfeng.HistoryItem{
					ID:          fmt.Sprintf("pdf-%d", time.Now().UnixNano()),
					Operation:   string(pdfJob.Op),
					Title:       title,
					Summary:     pluginapi.RedactString(u.resultMsg),
					OutputFile:  outFile,
					OutputDir:   filepath.Dir(outFile),
					Outputs:     append([]string(nil), res.Outputs...),
					FileCount:   len(res.Outputs),
					Status:      "done",
					CompletedAt: time.Now().UTC(),
				}); hErr != nil {
					log.Warn("failed to record live job history", "err", pluginapi.RedactString(hErr.Error()))
				} else {
					u.historyItems = u.history.All()
				}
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

func (u *LiveUI) runRedactJobLocked(ctx context.Context, session *pluginapi.UISession, inPath, outFile string, boxes []pdfeng.RedactionBox) {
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
	u.jobTab = "protect"
	u.inlineError = ""
	u.clearResultLocked()
	u.progress = 20
	u.progressMsg = u.t("pdf.redact_running", "Applying permanent redactions...")
	ren := u.renderer

	u.workerWG.Add(1)
	go func() {
		defer u.workerWG.Done()
		defer cancel()
		err := pdfeng.RedactPDF(jobCtx, inPath, outFile, ren, boxes, 200)
		u.mu.Lock()
		if u.jobGen == curGen {
			u.running = false
			u.jobCancel = nil
			u.progress = 100
			u.progressMsg = ""
			if err != nil {
				u.inlineError = u.mapPDFErrorLocked(err)
			} else {
				u.resultOutputs = []string{outFile}
				u.resultMsg = fmt.Sprintf(u.t("pdf.redact_done_fmt", "Redacted %d region(s) into %s"), len(boxes), filepath.Base(outFile))
				u.lastGeneratedPDF = outFile
				u.lastGeneratedPDFExists = true
			}
		}
		u.mu.Unlock()
		_ = u.renderAndSend(session)
	}()
}

func (u *LiveUI) runFillFormsJobLocked(ctx context.Context, session *pluginapi.UISession, inPath, outFile string, values map[string]string, lockAfter bool) {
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
	u.jobTab = "protect"
	u.inlineError = ""
	u.clearResultLocked()
	u.progress = 20
	u.progressMsg = u.t("pdf.forms_running", "Filling and locking form fields...")

	u.workerWG.Add(1)
	go func() {
		defer u.workerWG.Done()
		defer cancel()
		err := pdfeng.FillFormFields(jobCtx, inPath, outFile, values, lockAfter)
		u.mu.Lock()
		if u.jobGen == curGen {
			u.running = false
			u.jobCancel = nil
			u.progress = 100
			u.progressMsg = ""
			if err != nil {
				u.inlineError = u.mapPDFErrorLocked(err)
			} else {
				u.resultOutputs = []string{outFile}
				u.resultMsg = fmt.Sprintf(u.t("pdf.forms_done_fmt", "Saved form PDF to %s"), filepath.Base(outFile))
				u.lastGeneratedPDF = outFile
				u.lastGeneratedPDFExists = true
			}
		}
		u.mu.Unlock()
		_ = u.renderAndSend(session)
	}()
}

func (u *LiveUI) buildActiveJobSpecLocked() (pdfeng.PDFJob, string, bool) {
	if !u.canRunLocked() {
		return pdfeng.PDFJob{}, "", false
	}
	switch u.activeTab {
	case "merge":
		inFiles := make([]string, len(u.mergeFiles))
		for i, f := range u.mergeFiles {
			inFiles[i] = f.Path
		}
		outFile := filepath.Join(u.outputDir, normalizePDFName(u.mergeOutputName, "merged.pdf"))
		op := pdfeng.OpMerge
		if u.mergeInterleave && len(inFiles) == 2 {
			op = pdfeng.OpMergeInterleave
		}
		return pdfeng.PDFJob{Op: op, InputFiles: inFiles, OutputFile: outFile, ReverseBack: u.mergeReverseBack}, filepath.Base(outFile), true
	case "organize":
		outFile := filepath.Join(u.outputDir, normalizePDFName(u.organizeOutputName, "organized.pdf"))
		opsCopy := make([]pdfeng.PageOrganizeOp, len(u.organizeOps))
		copy(opsCopy, u.organizeOps)
		return pdfeng.PDFJob{Op: pdfeng.OpOrganize, InputFiles: []string{u.organizeFile.Path}, OutputFile: outFile, OrganizeOps: opsCopy}, filepath.Base(outFile), true
	case "protect":
		outFile := filepath.Join(u.outputDir, normalizePDFName(u.protectOutputName, "protected.pdf"))
		switch u.protectSubMode {
		case "optimize":
			return pdfeng.PDFJob{Op: pdfeng.OpOptimize, InputFiles: []string{u.protectFile.Path}, OutputFile: outFile, OptimizeOpts: pdfeng.OptimizeOptions{ScrubMetadata: u.optScrubMeta, ScrubAnnotations: u.optScrubAnnots, ScrubAttachments: u.optScrubAttach, ScrubBookmarks: u.optScrubBookmarks}}, "Optimize: " + filepath.Base(outFile), true
		case "password":
			if u.encMode == "unlock" {
				return pdfeng.PDFJob{Op: pdfeng.OpUnlock, InputFiles: []string{u.protectFile.Path}, OutputFile: outFile, UnlockPassword: u.encUserPW}, "Unlock: " + filepath.Base(outFile), true
			}
			return pdfeng.PDFJob{Op: pdfeng.OpProtect, InputFiles: []string{u.protectFile.Path}, OutputFile: outFile, ProtectOpts: pdfeng.ProtectOptions{UserPassword: u.encUserPW, OwnerPassword: u.encOwnerPW, AllowPrint: u.encAllowPrint, AllowModify: u.encAllowModify, AllowExtract: u.encAllowExtract}}, "Protect: " + filepath.Base(outFile), true
		case "watermark":
			if u.wmMode == "bates" {
				startNum, _ := strconv.Atoi(strings.TrimSpace(u.batesStart))
				digits, _ := strconv.Atoi(strings.TrimSpace(u.batesDigits))
				return pdfeng.PDFJob{Op: pdfeng.OpBates, InputFiles: []string{u.protectFile.Path}, OutputFile: outFile, BatesOpts: pdfeng.BatesOptions{Prefix: u.batesPrefix, StartNum: startNum, Digits: digits}}, "Bates: " + filepath.Base(outFile), true
			}
			return pdfeng.PDFJob{Op: pdfeng.OpWatermark, InputFiles: []string{u.protectFile.Path}, OutputFile: outFile, WatermarkOpts: pdfeng.WatermarkOptions{Text: u.wmText, Position: u.wmPos, Opacity: u.wmOpacity, Rotation: u.wmRotation, OnTop: u.wmOnTop}}, "Watermark: " + filepath.Base(outFile), true
		}
	}
	return pdfeng.PDFJob{}, "", false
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
