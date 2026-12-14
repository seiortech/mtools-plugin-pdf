package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/seiortech/mtools-plugin-pdf/internal/pdf"
	pdfui "github.com/seiortech/mtools-plugin-pdf/pdf"
	"github.com/seiortech/mtools-sdk/pluginapi"
)

const (
	maxRPCSignPlacements     = 100
	maxRPCSignPNGBase64Bytes = 22 << 20 // ~16 MiB decoded
	maxRPCSignPixels         = 16_000_000
)

type pdfServer struct{}

func resolveSofficePath(settings map[string]string) (string, error) {
	path := pdf.ExpandHome(settings["soffice_path"])
	if path == "" {
		path = pdf.ExpandHome(settings["helper_soffice"])
	}
	return pdf.FindSofficePath(path)
}

func expandHomeSlice(paths []string) []string {
	out := make([]string, len(paths))
	for i, p := range paths {
		out[i] = pdf.ExpandHome(p)
	}
	return out
}

func (s *pdfServer) Inspect(ctx context.Context, p pluginapi.InspectParams) (pluginapi.InspectResult, error) {
	log := pluginapi.LoggerFromContext(ctx).With("component", "runner")
	res := pluginapi.InspectResult{
		Fields:       make(map[string]pluginapi.InspectFieldUpdate),
		Metadata:     make(map[string]string),
		HelperStatus: make(map[string]pluginapi.HelperStatus),
	}

	// Inspect page counts for files
	for _, fieldID := range []string{"split_file", "extract_file", "sign_file"} {
		if files, ok := p.Inputs[fieldID]; ok && len(files) > 0 && strings.TrimSpace(files[0]) != "" {
			if count, err := pdf.GetPageCount(ctx, pdf.ExpandHome(files[0])); err == nil {
				res.Fields[fieldID] = pluginapi.InspectFieldUpdate{
					Info: fmt.Sprintf("%d pages", count),
				}
			} else {
				log.Debug("inspect page count failed", "field", fieldID, "err", pluginapi.RedactString(err.Error()))
			}
		}
	}

	// Helper status for Office conversion engines
	customSoffice := pdf.ExpandHome(p.Settings["soffice_path"])
	if customSoffice == "" {
		customSoffice = pdf.ExpandHome(p.Settings["helper_soffice"])
	}
	officeStatus := pdf.DetectOfficeEngines(customSoffice)
	msg := "Install LibreOffice (or Microsoft Office on Windows / Apple Pages, Numbers, Keynote on macOS) for office document conversion"
	if officeStatus.HasAny() {
		msg = "Detected: " + officeStatus.Summary()
	}
	res.HelperStatus["soffice"] = pluginapi.HelperStatus{
		Found:   officeStatus.HasAny(),
		Path:    officeStatus.LibreOfficePath,
		Message: msg,
	}

	return res, nil
}

func (s *pdfServer) Run(ctx context.Context, p pluginapi.RunParams, emit func(pluginapi.Progress) error) (res pluginapi.RunResult, err error) {
	if p.Tool != "pdf" {
		return pluginapi.RunResult{}, pdf.ErrUnsupportedTool
	}

	log := pluginapi.LoggerFromContext(ctx).With("component", "runner", "action", p.Action, "job_id", p.JobID)
	start := time.Now()
	log.Info("action started")
	defer func() {
		dur := time.Since(start).Milliseconds()
		if err != nil {
			log.Error("action failed", "duration_ms", dur, "err", pluginapi.RedactString(err.Error()))
			return
		}
		log.Info("action completed", "outputs", len(res.Outputs), "duration_ms", dur)
		if p.Action != "fetch_pdfium" && len(res.Outputs) > 0 {
			if dd := strings.TrimSpace(p.Settings[pluginapi.SettingPluginDataDir]); dd != "" {
				outFile := res.Outputs[0]
				title := filepath.Base(outFile)
				if title == "" || title == "." {
					title = p.Action
				}
				store := pdf.NewHistoryStore(filepath.Clean(dd))
				if hErr := store.Add(pdf.HistoryItem{
					ID:          fmt.Sprintf("pdf-rpc-%d", time.Now().UnixNano()),
					Operation:   p.Action,
					Title:       title,
					Summary:     pluginapi.RedactString(res.Summary),
					OutputFile:  outFile,
					OutputDir:   filepath.Dir(outFile),
					Outputs:     append([]string(nil), res.Outputs...),
					FileCount:   len(res.Outputs),
					Status:      "done",
					CompletedAt: time.Now().UTC(),
				}); hErr != nil {
					log.Warn("failed to record rpc history", "err", pluginapi.RedactString(hErr.Error()))
				}
			}
		}
	}()

	switch p.Action {
	case "merge":
		inFiles := expandHomeSlice(p.Inputs["files"])
		if len(inFiles) == 0 {
			return pluginapi.RunResult{}, pdf.ErrEmptyInput
		}
		outFiles := p.Inputs["output_file"]
		if len(outFiles) == 0 || strings.TrimSpace(outFiles[0]) == "" {
			return pluginapi.RunResult{}, pdf.ErrMissingOutput
		}
		outFile := pdf.ExpandHome(outFiles[0])
		_ = emit(pluginapi.Progress{
			JobID:   p.JobID,
			Done:    10,
			Total:   100,
			Unit:    "%",
			Message: "Merging PDF files...",
			LogLine: fmt.Sprintf("Merging %d files into %s", len(inFiles), filepath.Base(outFile)),
		})
		if err := pdf.MergePDFs(ctx, inFiles, outFile); err != nil {
			return pluginapi.RunResult{}, err
		}
		_ = emit(pluginapi.Progress{
			JobID:   p.JobID,
			Done:    100,
			Total:   100,
			Unit:    "%",
			Message: "Merge complete",
			LogLine: "Successfully wrote merged PDF",
		})
		return pluginapi.RunResult{
			JobID:   p.JobID,
			Outputs: []string{outFile},
			Summary: fmt.Sprintf("Merged %d PDF files successfully.", len(inFiles)),
		}, nil

	case "split":
		inFiles := p.Inputs["split_file"]
		if len(inFiles) == 0 || strings.TrimSpace(inFiles[0]) == "" {
			return pluginapi.RunResult{}, pdf.ErrEmptyInput
		}
		inFile := pdf.ExpandHome(inFiles[0])
		outDir := pdf.ExpandHome(p.Settings["output_dir"])
		if len(p.Inputs["output_dir"]) > 0 && strings.TrimSpace(p.Inputs["output_dir"][0]) != "" {
			outDir = pdf.ExpandHome(p.Inputs["output_dir"][0])
		}
		if outDir == "" {
			return pluginapi.RunResult{}, pdf.ErrMissingOutput
		}
		span := 1
		if spans, ok := p.Inputs["split_span"]; ok && len(spans) > 0 && strings.TrimSpace(spans[0]) != "" {
			n, err := strconv.Atoi(strings.TrimSpace(spans[0]))
			if err != nil || n <= 0 {
				return pluginapi.RunResult{}, fmt.Errorf("%w: split_span must be a positive integer", pdf.ErrInvalidRange)
			}
			span = n
		}
		_ = emit(pluginapi.Progress{
			JobID:   p.JobID,
			Done:    20,
			Total:   100,
			Unit:    "%",
			Message: "Splitting PDF...",
			LogLine: fmt.Sprintf("Splitting %s (span=%d)", filepath.Base(inFile), span),
		})
		outputs, err := pdf.SplitPDF(ctx, inFile, outDir, span)
		if err != nil {
			return pluginapi.RunResult{}, err
		}
		_ = emit(pluginapi.Progress{
			JobID:   p.JobID,
			Done:    100,
			Total:   100,
			Unit:    "%",
			Message: "Split complete",
			LogLine: fmt.Sprintf("Generated %d files", len(outputs)),
		})
		return pluginapi.RunResult{
			JobID:   p.JobID,
			Outputs: outputs,
			Summary: fmt.Sprintf("Split into %d files.", len(outputs)),
		}, nil

	case "extract":
		inFiles := p.Inputs["extract_file"]
		if len(inFiles) == 0 || strings.TrimSpace(inFiles[0]) == "" {
			return pluginapi.RunResult{}, pdf.ErrEmptyInput
		}
		inFile := pdf.ExpandHome(inFiles[0])
		outFiles := p.Inputs["output_file"]
		if len(outFiles) == 0 || strings.TrimSpace(outFiles[0]) == "" {
			return pluginapi.RunResult{}, pdf.ErrMissingOutput
		}
		outFile := pdf.ExpandHome(outFiles[0])
		pagesRaw := p.Inputs["pages"]
		if len(pagesRaw) == 0 || strings.TrimSpace(pagesRaw[0]) == "" {
			return pluginapi.RunResult{}, pdf.ErrInvalidRange
		}
		rawTokens := strings.Split(pagesRaw[0], ",")
		pages := make([]string, 0, len(rawTokens))
		for _, tok := range rawTokens {
			if trimmed := strings.TrimSpace(tok); trimmed != "" {
				pages = append(pages, trimmed)
			}
		}
		if len(pages) == 0 {
			return pluginapi.RunResult{}, pdf.ErrInvalidRange
		}
		_ = emit(pluginapi.Progress{
			JobID:   p.JobID,
			Done:    20,
			Total:   100,
			Unit:    "%",
			Message: "Extracting pages...",
			LogLine: fmt.Sprintf("Extracting pages %v from %s", pages, filepath.Base(inFile)),
		})
		if err := pdf.ExtractPages(ctx, inFile, outFile, pages); err != nil {
			return pluginapi.RunResult{}, err
		}
		_ = emit(pluginapi.Progress{
			JobID:   p.JobID,
			Done:    100,
			Total:   100,
			Unit:    "%",
			Message: "Extract complete",
			LogLine: "Successfully extracted pages",
		})
		return pluginapi.RunResult{
			JobID:   p.JobID,
			Outputs: []string{outFile},
			Summary: fmt.Sprintf("Extracted pages to %s.", filepath.Base(outFile)),
		}, nil

	case "images":
		imgFiles := expandHomeSlice(p.Inputs["image_files"])
		if len(imgFiles) == 0 {
			return pluginapi.RunResult{}, pdf.ErrEmptyInput
		}
		outFiles := p.Inputs["output_file"]
		if len(outFiles) == 0 || strings.TrimSpace(outFiles[0]) == "" {
			return pluginapi.RunResult{}, pdf.ErrMissingOutput
		}
		outFile := pdf.ExpandHome(outFiles[0])
		_ = emit(pluginapi.Progress{
			JobID:   p.JobID,
			Done:    20,
			Total:   100,
			Unit:    "%",
			Message: "Converting images to PDF...",
			LogLine: fmt.Sprintf("Converting %d images to %s", len(imgFiles), filepath.Base(outFile)),
		})
		if err := pdf.ImagesToPDF(ctx, imgFiles, outFile); err != nil {
			return pluginapi.RunResult{}, err
		}
		_ = emit(pluginapi.Progress{
			JobID:   p.JobID,
			Done:    100,
			Total:   100,
			Unit:    "%",
			Message: "Conversion complete",
			LogLine: "Successfully converted images to PDF",
		})
		return pluginapi.RunResult{
			JobID:   p.JobID,
			Outputs: []string{outFile},
			Summary: fmt.Sprintf("Converted %d images to PDF.", len(imgFiles)),
		}, nil

	case "office":
		rawOffice := p.Inputs["office_file"]
		officeFiles := make([]string, 0, len(rawOffice))
		for _, f := range rawOffice {
			if t := pdf.ExpandHome(f); t != "" {
				officeFiles = append(officeFiles, t)
			}
		}
		if len(officeFiles) == 0 {
			return pluginapi.RunResult{}, pdf.ErrEmptyInput
		}
		outDir := pdf.ExpandHome(p.Settings["output_dir"])
		if len(p.Inputs["output_dir"]) > 0 && strings.TrimSpace(p.Inputs["output_dir"][0]) != "" {
			outDir = pdf.ExpandHome(p.Inputs["output_dir"][0])
		}
		if outDir == "" {
			return pluginapi.RunResult{}, pdf.ErrMissingOutput
		}
		sofficePath, _ := resolveSofficePath(p.Settings)
		officeEngine, err := pdf.ParseOfficeEngine(p.Settings["office_engine"])
		if err != nil {
			return pluginapi.RunResult{}, err
		}
		var outputs []string
		stems := pdf.DisambiguateOfficeStems(officeFiles)
		total := len(officeFiles)
		for i, officeFile := range officeFiles {
			pct := 20.0 + (float64(i)/float64(total))*70.0
			_ = emit(pluginapi.Progress{
				JobID:   p.JobID,
				Done:    pct,
				Total:   100,
				Unit:    "%",
				Message: fmt.Sprintf("Converting [%d/%d] %s...", i+1, total, filepath.Base(officeFile)),
				LogLine: fmt.Sprintf("Converting %s (engine=%s)", filepath.Base(officeFile), officeEngine),
			})
			outPDF, err := pdf.ConvertOfficeToPDFWithSpec(ctx, pdf.OfficeConvertSpec{
				Engine:      officeEngine,
				SofficePath: sofficePath,
				InputFile:   officeFile,
				OutputDir:   outDir,
				OutputName:  stems[i],
			})
			if err != nil {
				return pluginapi.RunResult{JobID: p.JobID, Outputs: outputs}, err
			}
			outputs = append(outputs, outPDF)
		}
		_ = emit(pluginapi.Progress{
			JobID:   p.JobID,
			Done:    100,
			Total:   100,
			Unit:    "%",
			Message: "Office conversion complete",
			LogLine: fmt.Sprintf("Converted %d document(s) to PDF", len(outputs)),
		})
		return pluginapi.RunResult{
			JobID:   p.JobID,
			Outputs: outputs,
			Summary: fmt.Sprintf("Converted %d document(s) to PDF", len(outputs)),
		}, nil

	case "sign":
		inFiles := p.Inputs["sign_file"]
		if len(inFiles) == 0 || strings.TrimSpace(inFiles[0]) == "" {
			return pluginapi.RunResult{}, pdf.ErrEmptyInput
		}
		inFile := pdf.ExpandHome(inFiles[0])
		outFiles := p.Inputs["output_file"]
		if len(outFiles) == 0 || strings.TrimSpace(outFiles[0]) == "" {
			return pluginapi.RunResult{}, pdf.ErrMissingOutput
		}
		outFile := pdf.ExpandHome(outFiles[0])
		type rawSignPlacement struct {
			ID        string  `json:"id"`
			Page      int     `json:"page"`
			X         float64 `json:"x"`
			Y         float64 `json:"y"`
			Width     float64 `json:"width"`
			Height    float64 `json:"height"`
			Rotation  float64 `json:"rotation"`
			Opacity   float64 `json:"opacity"`
			Base64PNG string  `json:"base64_png"`
		}
		var placements []pdf.PlacedSignature
		if rawJSON, ok := p.Inputs["placements"]; ok && len(rawJSON) > 0 && strings.TrimSpace(rawJSON[0]) != "" {
			var rawList []rawSignPlacement
			if err := json.Unmarshal([]byte(rawJSON[0]), &rawList); err != nil {
				return pluginapi.RunResult{}, fmt.Errorf("invalid placements JSON: %w", err)
			}
			if len(rawList) > maxRPCSignPlacements {
				return pluginapi.RunResult{}, fmt.Errorf("too many placements (%d > %d)", len(rawList), maxRPCSignPlacements)
			}
			decodedCache := make(map[[32]byte]image.Image, len(rawList))
			for i, r := range rawList {
				var img image.Image
				if r.Base64PNG != "" {
					if len(r.Base64PNG) > maxRPCSignPNGBase64Bytes {
						return pluginapi.RunResult{}, fmt.Errorf("placement %d PNG payload too large", i)
					}
					key := sha256.Sum256([]byte(r.Base64PNG))
					if cached, ok := decodedCache[key]; ok {
						img = cached
					} else {
						data, err := base64.StdEncoding.DecodeString(r.Base64PNG)
						if err != nil {
							return pluginapi.RunResult{}, fmt.Errorf("placement %d invalid base64 PNG: %w", i, err)
						}
						cfg, err := png.DecodeConfig(bytes.NewReader(data))
						if err != nil || cfg.Width <= 0 || cfg.Height <= 0 || int64(cfg.Width)*int64(cfg.Height) > maxRPCSignPixels {
							return pluginapi.RunResult{}, fmt.Errorf("placement %d invalid or oversized PNG", i)
						}
						img, err = png.Decode(bytes.NewReader(data))
						if err != nil {
							return pluginapi.RunResult{}, fmt.Errorf("placement %d decode PNG: %w", i, err)
						}
						decodedCache[key] = img
					}
				}
				placements = append(placements, pdf.PlacedSignature{
					ID:       r.ID,
					Page:     r.Page,
					X:        r.X,
					Y:        r.Y,
					Width:    r.Width,
					Height:   r.Height,
					Rotation: r.Rotation,
					Opacity:  r.Opacity,
					Crop:     pdf.DefaultNormalizedRect(),
					InkMode:  pdf.InkOriginal,
					Image:    img,
				})
			}
		}
		_ = emit(pluginapi.Progress{
			JobID:   p.JobID,
			Done:    10,
			Total:   100,
			Unit:    "%",
			Message: "Signing PDF document...",
			LogLine: fmt.Sprintf("Signing %s with %d placement(s)", filepath.Base(inFile), len(placements)),
		})
		if err := pdf.SignPDF(ctx, pdf.SignRequest{
			InFile:     inFile,
			OutFile:    outFile,
			Signatures: placements,
		}, func(done float64, msg string) {
			_ = emit(pluginapi.Progress{
				JobID:   p.JobID,
				Done:    done * 100,
				Total:   100,
				Unit:    "%",
				Message: msg,
				LogLine: msg,
			})
		}); err != nil {
			return pluginapi.RunResult{}, err
		}
		return pluginapi.RunResult{
			JobID:   p.JobID,
			Outputs: []string{outFile},
			Summary: fmt.Sprintf("Signed PDF saved to %s", filepath.Base(outFile)),
		}, nil

	case "fetch_pdfium":
		targetDir := ""
		if dirs := p.Inputs["output_dir"]; len(dirs) > 0 && strings.TrimSpace(dirs[0]) != "" {
			targetDir = pdf.ExpandHome(dirs[0])
		}
		if targetDir == "" {
			targetDir = pdf.ExpandHome(p.SharedToolsDir())
		}
		if targetDir == "" {
			targetDir = pdf.ExpandHome(p.Settings[pluginapi.SettingPluginDataDir])
		}
		if targetDir == "" {
			return pluginapi.RunResult{}, errors.New("shared tools directory is unavailable")
		}
		targetPath := filepath.Join(targetDir, "pdfium.wasm")
		_ = emit(pluginapi.Progress{
			JobID:   p.JobID,
			Done:    5,
			Total:   100,
			Unit:    "%",
			Message: "Downloading pdfium.wasm...",
		})
		if err := pdf.DownloadPDFiumWASM(ctx, targetPath, func(done float64, msg string) {
			_ = emit(pluginapi.Progress{
				JobID:   p.JobID,
				Done:    done * 100,
				Total:   100,
				Unit:    "%",
				Message: msg,
			})
		}); err != nil {
			return pluginapi.RunResult{}, err
		}
		return pluginapi.RunResult{
			JobID:   p.JobID,
			Outputs: []string{targetPath},
			Summary: "Installed pdfium.wasm successfully.",
		}, nil

	case "optimize", "protect", "unlock", "watermark", "bates", "flatten":
		inFiles := p.Inputs["file"]
		if len(inFiles) == 0 || strings.TrimSpace(inFiles[0]) == "" {
			return pluginapi.RunResult{}, pdf.ErrEmptyInput
		}
		inFile := pdf.ExpandHome(inFiles[0])
		outFiles := p.Inputs["output_file"]
		if len(outFiles) == 0 || strings.TrimSpace(outFiles[0]) == "" {
			return pluginapi.RunResult{}, pdf.ErrMissingOutput
		}
		outFile := pdf.ExpandHome(outFiles[0])

		firstInput := func(k string) string {
			if vs := p.Inputs[k]; len(vs) > 0 {
				return strings.TrimSpace(vs[0])
			}
			return ""
		}
		boolInput := func(k string, def bool) bool {
			v := strings.ToLower(firstInput(k))
			if v == "" {
				return def
			}
			return v == "true" || v == "1" || v == "yes"
		}

		switch p.Action {
		case "optimize":
			rep, err := pdf.OptimizeAndScrub(ctx, inFile, outFile, pdf.OptimizeOptions{
				ScrubMetadata:    boolInput("scrub_metadata", true),
				ScrubAnnotations: boolInput("scrub_annotations", false),
				ScrubAttachments: boolInput("scrub_attachments", false),
				ScrubBookmarks:   boolInput("scrub_bookmarks", false),
			})
			if err != nil {
				return pluginapi.RunResult{}, err
			}
			return pluginapi.RunResult{
				JobID:   p.JobID,
				Outputs: []string{outFile},
				Summary: fmt.Sprintf("Optimized %s (%d -> %d bytes, %.1f%% saved).", filepath.Base(outFile), rep.BeforeBytes, rep.AfterBytes, rep.SavedPercent),
			}, nil

		case "protect":
			if err := pdf.ProtectPDF(ctx, inFile, outFile, pdf.ProtectOptions{
				UserPassword:  firstInput("user_password"),
				OwnerPassword: firstInput("owner_password"),
				AllowPrint:    boolInput("allow_print", true),
				AllowModify:   boolInput("allow_modify", false),
				AllowExtract:  boolInput("allow_extract", false),
			}); err != nil {
				return pluginapi.RunResult{}, err
			}
			return pluginapi.RunResult{
				JobID:   p.JobID,
				Outputs: []string{outFile},
				Summary: fmt.Sprintf("Protected %s with AES-256 encryption.", filepath.Base(outFile)),
			}, nil

		case "unlock":
			if err := pdf.UnlockPDF(ctx, inFile, outFile, firstInput("password")); err != nil {
				return pluginapi.RunResult{}, err
			}
			return pluginapi.RunResult{
				JobID:   p.JobID,
				Outputs: []string{outFile},
				Summary: fmt.Sprintf("Unlocked %s.", filepath.Base(outFile)),
			}, nil

		case "watermark":
			op, _ := strconv.ParseFloat(firstInput("opacity"), 64)
			rot, _ := strconv.ParseFloat(firstInput("rotation"), 64)
			sc, _ := strconv.ParseFloat(firstInput("scale"), 64)
			pts, _ := strconv.Atoi(firstInput("font_size"))
			if err := pdf.ApplyWatermark(ctx, inFile, outFile, pdf.WatermarkOptions{
				Text:      firstInput("text"),
				ImagePath: pdf.ExpandHome(firstInput("image_path")),
				Position:  firstInput("position"),
				ColorHex:  firstInput("color"),
				Opacity:   op,
				Rotation:  rot,
				Scale:     sc,
				FontSize:  pts,
				OnTop:     boolInput("on_top", true),
			}); err != nil {
				return pluginapi.RunResult{}, err
			}
			return pluginapi.RunResult{
				JobID:   p.JobID,
				Outputs: []string{outFile},
				Summary: fmt.Sprintf("Applied watermark to %s.", filepath.Base(outFile)),
			}, nil

		case "bates":
			startNum, _ := strconv.Atoi(firstInput("start_num"))
			digits, _ := strconv.Atoi(firstInput("digits"))
			pts, _ := strconv.Atoi(firstInput("font_size"))
			if err := pdf.ApplyBatesNumbering(ctx, inFile, outFile, pdf.BatesOptions{
				Prefix:   firstInput("prefix"),
				Suffix:   firstInput("suffix"),
				Position: firstInput("position"),
				ColorHex: firstInput("color"),
				StartNum: startNum,
				Digits:   digits,
				FontSize: pts,
			}); err != nil {
				return pluginapi.RunResult{}, err
			}
			return pluginapi.RunResult{
				JobID:   p.JobID,
				Outputs: []string{outFile},
				Summary: fmt.Sprintf("Applied Bates numbering to %s.", filepath.Base(outFile)),
			}, nil

		case "flatten":
			if err := pdf.FlattenPDF(ctx, inFile, outFile, nil, 0); err != nil {
				return pluginapi.RunResult{}, err
			}
			return pluginapi.RunResult{
				JobID:   p.JobID,
				Outputs: []string{outFile},
				Summary: fmt.Sprintf("Flattened %s.", filepath.Base(outFile)),
			}, nil
		}
		return pluginapi.RunResult{}, pdf.ErrUnknownAction

	case "verify_signatures":
		inFiles := p.Inputs["file"]
		if len(inFiles) == 0 || strings.TrimSpace(inFiles[0]) == "" {
			return pluginapi.RunResult{}, pdf.ErrEmptyInput
		}
		resList, err := pdf.VerifyPDFSignatures(ctx, pdf.ExpandHome(inFiles[0]))
		if err != nil {
			return pluginapi.RunResult{}, err
		}
		summary := "No embedded digital signatures found."
		if len(resList) > 0 {
			validCount := 0
			for _, item := range resList {
				if item.Valid {
					validCount++
				}
			}
			summary = fmt.Sprintf("Verified %d signature(s): %d valid.", len(resList), validCount)
		}
		return pluginapi.RunResult{
			JobID:   p.JobID,
			Summary: summary,
		}, nil

	default:
		return pluginapi.RunResult{}, pdf.ErrUnknownAction
	}
}

func runMain() int {
	if len(os.Args) >= 2 && os.Args[1] == "--internal-msoffice-convert" {
		return pdf.RunMSOfficeHelper(os.Args[2:])
	}
	identity := pluginapi.InitializeResult{
		Protocol: pluginapi.Protocol,
		PluginID: "com.mtools.pdf",
		Version:  pluginVersion,
	}
	server := &pdfServer{}
	live := pdfui.NewLiveUI()
	defer func() { _ = live.Close(context.Background()) }()
	if err := pluginapi.ServeLive(context.Background(), os.Stdin, os.Stdout, identity, server, live); err != nil {
		return 1
	}
	return 0
}

// pluginVersion is the plugin version matching manifest.json; release builds
// may inject it via -ldflags "-X main.pluginVersion=<X.Y.Z>".
var pluginVersion = "0.3.0"

func main() {
	os.Exit(runMain())
}
