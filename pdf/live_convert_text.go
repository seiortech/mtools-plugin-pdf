package pdf

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	pdfeng "github.com/seiortech/mtools-plugin-pdf/internal/pdf"
	"github.com/seiortech/mtools-sdk/pluginapi"
)

func (u *LiveUI) buildConvertSubTabsLocked() pluginapi.UINode {
	return liveNode("pdf.convert.subtabs", pluginapi.UINodeTabs, pluginapi.UITabsProps{
		Active:  u.convertSubMode,
		Compact: true,
		Tabs: []pluginapi.SurfaceOption{
			{Value: "images", Label: u.t("pdf.tab_images", "Images")},
			{Value: "office", Label: u.t("pdf.tab_office", "Office")},
			{Value: "text_ocr", Label: u.t("pdf.tab_text_ocr", "Text & OCR")},
		},
	})
}

func (u *LiveUI) buildTextOCRSidebarLocked() []pluginapi.UINode {
	var nodes []pluginapi.UINode
	nodes = append(nodes, liveNode("pdf.text.pick", pluginapi.UINodeButton, pluginapi.UIButtonProps{
		Label:    u.t("pdf.text_choose_pdf", "Choose PDF for Text / OCR..."),
		Icon:     "file-text",
		Variant:  "secondary",
		Height:   40,
		Disabled: u.ocrRunning,
		PickFile: &pluginapi.UIFilePickerProps{
			Label:      u.t("pdf.text_choose_pdf", "Choose PDF for Text / OCR..."),
			Mode:       "open",
			Extensions: []string{"pdf"},
		},
	}))

	if u.textFile != nil {
		nodes = append(nodes, liveNode("pdf.text.file_lbl", pluginapi.UINodeText, pluginapi.UITextProps{
			Text:       fmt.Sprintf("%s (%d pages)", safeUIText(u.textFile.Name, 44), u.textFile.PageCount),
			FontSize:   12,
			FontWeight: 600,
		}))
	}

	nodes = append(nodes,
		liveNode("pdf.text.search_row", pluginapi.UINodeRow, pluginapi.UIContainerProps{
			Gap:   6,
			Align: "center",
		},
			liveNode("pdf.text.search_input", pluginapi.UINodeTextInput, pluginapi.UITextInputProps{
				Placeholder: u.t("pdf.text_search_ph", "Search text in PDF..."),
				Value:       u.textQuery,
				Grow:        true,
			}),
			liveNode("pdf.text.search_btn", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:    u.t("pdf.text_search_btn", "Search"),
				Variant:  "secondary",
				Height:   36,
				Disabled: u.textFile == nil || strings.TrimSpace(u.textQuery) == "" || u.ocrRunning,
			}),
		),
		liveNode("pdf.text.actions_row", pluginapi.UINodeRow, pluginapi.UIContainerProps{
			Gap:   6,
			Align: "center",
			Wrap:  true,
		},
			liveNode("pdf.text.extract_btn", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:    u.t("pdf.text_extract_btn", "Extract Text"),
				Variant:  "secondary",
				Height:   36,
				Disabled: u.textFile == nil || u.ocrRunning,
			}),
			liveNode("pdf.text.ocr_lang", pluginapi.UINodeTextInput, pluginapi.UITextInputProps{
				Placeholder: "eng",
				Value:       u.ocrLang,
				Width:       72,
			}),
			liveNode("pdf.text.ocr_btn", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:    u.t("pdf.text_ocr_btn", "Offline OCR"),
				Variant:  "primary",
				Height:   36,
				Disabled: u.textFile == nil || u.ocrRunning,
			}),
		),
	)

	if u.ocrMsg != "" {
		nodes = append(nodes, statusBox("pdf.text.status", "accent", u.t("pdf.status_ready", "STATUS"), safeUIText(u.ocrMsg, 240)))
	}
	if u.ocrErr != "" {
		nodes = append(nodes, statusBox("pdf.text.err", "danger", u.t("pdf.status_error", "ERROR"), safeUIText(u.ocrErr, 400)))
	}

	for i, m := range u.textMatches {
		if i >= 20 {
			break
		}
		nodes = append(nodes, liveNode(fmt.Sprintf("pdf.text.match.%d", i), pluginapi.UINodeButton, pluginapi.UIButtonProps{
			Label:   safeUIText(fmt.Sprintf("p.%d (%d): %s", m.Page, m.Count, m.Snippet), 96),
			Variant: "ghost",
			Height:  36,
		}))
	}

	if u.extractedText != "" {
		defaultTxt := "extracted.txt"
		if u.textFile != nil && u.outputDir != "" {
			stem := strings.TrimSuffix(u.textFile.Name, filepath.Ext(u.textFile.Name))
			defaultTxt = filepath.Join(u.outputDir, stem+".txt")
		}
		nodes = append(nodes,
			liveNode("pdf.text.save_txt", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:   u.t("pdf.text_save_txt", "Save Extracted Text (.txt)..."),
				Variant: "secondary",
				Height:  36,
				PickFile: &pluginapi.UIFilePickerProps{
					Label:      u.t("pdf.text_save_txt", "Save Extracted Text (.txt)..."),
					Mode:       "save",
					Value:      defaultTxt,
					Extensions: []string{"txt"},
				},
			}),
			liveNode("pdf.text.output_preview", pluginapi.UINodeText, pluginapi.UITextProps{
				Text:     safeUIText(u.extractedText, 4000),
				FontSize: 12,
			}),
		)
	}
	return nodes
}

func (u *LiveUI) handleTextOCREventLocked(ctx context.Context, ev pluginapi.UIEvent, session *pluginapi.UISession) bool {
	if ev.Node == "pdf.convert.subtabs" && ev.Kind == pluginapi.UIEventSelect && ev.Value != "" {
		u.convertSubMode = ev.Value
		u.inlineError = ""
		u.clearResultLocked()
		u.rebuildPreviewLocked(session, true)
		return true
	}
	if (ev.Node == "pdf.text.pick" || ev.Node == "pdf.text.pick_top" || ev.Node == "pdf.text.empty_pick") && ev.Kind == pluginapi.UIEventChange && ev.Value != "" && !u.ocrRunning {
		paths := splitPickedPaths(ev.Value)
		if len(paths) > 0 {
			u.ocrErr = ""
			u.ocrMsg = ""
			u.textMatches = nil
			u.extractedText = ""
			u.stageFilesLocked(ctx, "text_ocr", paths[:1], false, session)
		}
		return true
	}
	if ev.Node == "pdf.text.search_input" {
		if ev.Kind == pluginapi.UIEventChange {
			u.textQuery = ev.Value
			return false
		}
		if ev.Kind == pluginapi.UIEventSubmit && u.textFile != nil && !u.ocrRunning {
			u.startTextSearchLocked(session)
			return true
		}
	}
	if ev.Node == "pdf.text.ocr_lang" && ev.Kind == pluginapi.UIEventChange {
		u.ocrLang = ev.Value
		return false
	}
	if ev.Node == "pdf.text.search_btn" && ev.Kind == pluginapi.UIEventClick && u.textFile != nil && !u.ocrRunning {
		u.startTextSearchLocked(session)
		return true
	}
	if ev.Node == "pdf.text.extract_btn" && ev.Kind == pluginapi.UIEventClick && u.textFile != nil && !u.ocrRunning {
		u.startTextExtractLocked(session)
		return true
	}
	if ev.Node == "pdf.text.ocr_btn" && ev.Kind == pluginapi.UIEventClick && u.textFile != nil && !u.ocrRunning {
		u.startOfflineOCRLocked(session)
		return true
	}
	if ev.Node == "pdf.text.save_txt" && ev.Kind == pluginapi.UIEventChange && ev.Value != "" && u.extractedText != "" {
		if err := os.WriteFile(ev.Value, []byte(u.extractedText), 0600); err != nil {
			u.ocrErr = u.mapPDFErrorLocked(err)
		} else {
			u.ocrMsg = fmt.Sprintf(u.t("pdf.text_saved_fmt", "Saved text to %s"), filepath.Base(ev.Value))
		}
		return true
	}
	if ev.Kind == pluginapi.UIEventClick && strings.HasPrefix(ev.Node, "pdf.text.match.") {
		var idx int
		if _, err := fmt.Sscanf(strings.TrimPrefix(ev.Node, "pdf.text.match."), "%d", &idx); err == nil && idx >= 0 && idx < len(u.textMatches) {
			return u.jumpToPageLocked(u.textMatches[idx].Page, session)
		}
	}
	return false
}

func (u *LiveUI) startTextSearchLocked(session *pluginapi.UISession) {
	if u.textFile == nil || strings.TrimSpace(u.textQuery) == "" {
		return
	}
	path := u.textFile.Path
	query := u.textQuery
	ren := u.renderer
	u.ocrRunning = true
	u.ocrErr = ""
	u.ocrMsg = u.t("pdf.text_searching", "Searching PDF text...")
	sCtx := u.sessionCtx
	if sCtx == nil {
		sCtx = context.Background()
	}
	u.workerWG.Add(1)
	go func() {
		defer u.workerWG.Done()
		matches, err := pdfeng.SearchText(sCtx, path, ren, query)
		u.mu.Lock()
		u.ocrRunning = false
		if err != nil {
			u.ocrErr = u.mapPDFErrorLocked(err)
			u.ocrMsg = ""
		} else {
			u.textMatches = matches
			if len(matches) == 0 {
				u.ocrMsg = u.t("pdf.text_no_matches", "No matches found.")
			} else {
				u.ocrMsg = fmt.Sprintf(u.t("pdf.text_matches_fmt", "Found matches on %d page(s)."), len(matches))
			}
		}
		u.mu.Unlock()
		_ = u.renderAndSend(session)
	}()
}

func (u *LiveUI) startTextExtractLocked(session *pluginapi.UISession) {
	if u.textFile == nil {
		return
	}
	path := u.textFile.Path
	ren := u.renderer
	u.ocrRunning = true
	u.ocrErr = ""
	u.ocrMsg = u.t("pdf.text_extracting", "Extracting text...")
	sCtx := u.sessionCtx
	if sCtx == nil {
		sCtx = context.Background()
	}
	u.workerWG.Add(1)
	go func() {
		defer u.workerWG.Done()
		pages, err := pdfeng.ExtractText(sCtx, path, ren, nil)
		u.mu.Lock()
		u.ocrRunning = false
		if err != nil {
			u.ocrErr = u.mapPDFErrorLocked(err)
			u.ocrMsg = ""
		} else {
			var b strings.Builder
			for i, pt := range pages {
				if i > 0 {
					b.WriteString("\n\n")
				}
				b.WriteString(fmt.Sprintf("--- Page %d ---\n%s", pt.Page, strings.TrimSpace(pt.Text)))
			}
			u.extractedText = b.String()
			u.ocrMsg = fmt.Sprintf(u.t("pdf.text_extracted_fmt", "Extracted text from %d page(s)."), len(pages))
		}
		u.mu.Unlock()
		_ = u.renderAndSend(session)
	}()
}

func (u *LiveUI) startOfflineOCRLocked(session *pluginapi.UISession) {
	if u.textFile == nil {
		return
	}
	path := u.textFile.Path
	lang := strings.TrimSpace(u.ocrLang)
	tess := u.tesseractPath
	ren := u.renderer
	u.ocrRunning = true
	u.ocrErr = ""
	u.ocrMsg = u.t("pdf.text_ocr_running", "Running offline OCR...")
	sCtx := u.sessionCtx
	if sCtx == nil {
		sCtx = context.Background()
	}
	u.workerWG.Add(1)
	go func() {
		defer u.workerWG.Done()
		txt, err := pdfeng.RunOfflineOCR(sCtx, path, ren, lang, tess, nil)
		u.mu.Lock()
		u.ocrRunning = false
		if err != nil {
			if errors.Is(err, pdfeng.ErrMissingTesseract) {
				u.ocrErr = u.t("pdf.err_missing_tesseract", "Tesseract OCR not found. Install tesseract or set its path in Tool Settings.")
			} else {
				u.ocrErr = u.mapPDFErrorLocked(err)
			}
			u.ocrMsg = ""
		} else {
			u.extractedText = txt
			u.ocrMsg = u.t("pdf.text_ocr_done", "Offline OCR completed.")
		}
		u.mu.Unlock()
		_ = u.renderAndSend(session)
	}()
}
