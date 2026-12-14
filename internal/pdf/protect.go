package pdf

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/pdfcpu/pdfcpu/pkg/api"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/model"
)

// OptimizeOptions controls PDF compression and metadata scrubbing.
type OptimizeOptions struct {
	ScrubMetadata    bool
	ScrubAnnotations bool
	ScrubAttachments bool
	ScrubBookmarks   bool
}

// OptimizeReport summarizes size changes from OptimizeAndScrub.
type OptimizeReport struct {
	BeforeBytes  int64
	AfterBytes   int64
	SavedBytes   int64
	SavedPercent float64
}

// OptimizeAndScrub compresses streams/objects and optionally strips metadata, annotations, attachments, and bookmarks.
func OptimizeAndScrub(ctx context.Context, inFile, outFile string, opts OptimizeOptions) (OptimizeReport, error) {
	if strings.TrimSpace(inFile) == "" {
		return OptimizeReport{}, ErrEmptyInput
	}
	if strings.TrimSpace(outFile) == "" {
		return OptimizeReport{}, ErrMissingOutput
	}
	if err := ctx.Err(); err != nil {
		return OptimizeReport{}, err
	}

	fi, err := os.Stat(inFile)
	if err != nil {
		return OptimizeReport{}, err
	}
	before := fi.Size()

	outDir := filepath.Dir(outFile)
	if err := os.MkdirAll(outDir, 0755); err != nil {
		return OptimizeReport{}, fmt.Errorf("create destination directory: %w", err)
	}
	staging, err := os.MkdirTemp(outDir, ".mtools-opt-*")
	if err != nil {
		return OptimizeReport{}, fmt.Errorf("create staging directory: %w", err)
	}
	defer os.RemoveAll(staging)

	conf := model.NewStatelessConfiguration()
	cur := filepath.Join(staging, "step_0.pdf")
	if err := api.OptimizeFile(ctx, inFile, cur, conf, nil); err != nil {
		if isPDFPasswordErr(err) {
			return OptimizeReport{}, fmt.Errorf("%w (%w)", ErrPasswordRequired, err)
		}
		return OptimizeReport{}, err
	}

	step := 0
	runStep := func(fn func(in, out string) error) {
		if err := ctx.Err(); err != nil {
			return
		}
		step++
		next := filepath.Join(staging, fmt.Sprintf("step_%d.pdf", step))
		if stepErr := fn(cur, next); stepErr == nil {
			if _, statErr := os.Stat(next); statErr == nil {
				cur = next
			}
		}
	}

	if opts.ScrubMetadata {
		runStep(func(in, out string) error { return api.RemovePropertiesFile(ctx, in, out, nil, conf) })
		runStep(func(in, out string) error { return api.RemoveKeywordsFile(ctx, in, out, nil, conf) })
	}
	if opts.ScrubAnnotations {
		runStep(func(in, out string) error { return api.RemoveAnnotationsFile(ctx, in, out, nil, nil, nil, conf, false) })
	}
	if opts.ScrubAttachments {
		runStep(func(in, out string) error { return api.RemoveAttachmentsFile(ctx, in, out, nil, conf) })
	}
	if opts.ScrubBookmarks {
		runStep(func(in, out string) error { return api.RemoveBookmarksFile(ctx, in, out, conf) })
	}

	if err := ctx.Err(); err != nil {
		return OptimizeReport{}, err
	}
	finalStage := filepath.Join(staging, "final.pdf")
	if err := api.OptimizeFile(ctx, cur, finalStage, conf, nil); err != nil {
		return OptimizeReport{}, err
	}
	if err := replaceFileAtomic(finalStage, outFile); err != nil {
		return OptimizeReport{}, err
	}

	afterFi, err := os.Stat(outFile)
	if err != nil {
		return OptimizeReport{}, err
	}
	after := afterFi.Size()
	saved := before - after
	pct := 0.0
	if before > 0 {
		pct = (float64(saved) / float64(before)) * 100.0
	}
	return OptimizeReport{
		BeforeBytes:  before,
		AfterBytes:   after,
		SavedBytes:   saved,
		SavedPercent: pct,
	}, nil
}

// ProtectOptions configures AES-256 PDF encryption and user permissions.
type ProtectOptions struct {
	UserPassword  string
	OwnerPassword string
	AllowPrint    bool
	AllowModify   bool
	AllowExtract  bool
}

// ProtectPDF encrypts a PDF with AES-256 and sets permission flags.
func ProtectPDF(ctx context.Context, inFile, outFile string, opts ProtectOptions) error {
	if strings.TrimSpace(inFile) == "" {
		return ErrEmptyInput
	}
	if strings.TrimSpace(outFile) == "" {
		return ErrMissingOutput
	}
	if opts.UserPassword == "" && opts.OwnerPassword == "" {
		return ErrInvalidPassword
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	ownerPW := opts.OwnerPassword
	if ownerPW == "" {
		ownerPW = opts.UserPassword
	}

	outDir := filepath.Dir(outFile)
	if err := os.MkdirAll(outDir, 0755); err != nil {
		return fmt.Errorf("create destination directory: %w", err)
	}
	staging, err := os.MkdirTemp(outDir, ".mtools-enc-*")
	if err != nil {
		return fmt.Errorf("create staging directory: %w", err)
	}
	defer os.RemoveAll(staging)

	conf := model.NewAESConfiguration(opts.UserPassword, ownerPW, 256)
	perms := model.PermissionsNone
	if opts.AllowPrint {
		perms |= model.PermissionPrintRev2 | model.PermissionPrintRev3
	}
	if opts.AllowModify {
		perms |= model.PermissionModify | model.PermissionModAnnFillForm | model.PermissionFillRev3 | model.PermissionAssembleRev3
	}
	if opts.AllowExtract {
		perms |= model.PermissionExtract | model.PermissionExtractRev3
	}
	conf.Permissions = perms

	stagedOut := filepath.Join(staging, "encrypted.pdf")
	if err := api.EncryptFile(ctx, inFile, stagedOut, conf); err != nil {
		if isPDFPasswordErr(err) {
			return fmt.Errorf("%w (%w)", ErrPasswordRequired, err)
		}
		return err
	}
	return replaceFileAtomic(stagedOut, outFile)
}

// UnlockPDF removes password encryption from a PDF using the supplied password.
func UnlockPDF(ctx context.Context, inFile, outFile, password string) error {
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
	staging, err := os.MkdirTemp(outDir, ".mtools-dec-*")
	if err != nil {
		return fmt.Errorf("create staging directory: %w", err)
	}
	defer os.RemoveAll(staging)

	conf := model.NewStatelessConfiguration()
	conf.UserPW = password
	conf.OwnerPW = password

	stagedOut := filepath.Join(staging, "decrypted.pdf")
	if err := api.DecryptFile(ctx, inFile, stagedOut, conf); err != nil {
		if isPDFPasswordErr(err) {
			return fmt.Errorf("%w (%w)", ErrPasswordRequired, err)
		}
		return err
	}
	return replaceFileAtomic(stagedOut, outFile)
}
