package pdf

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/pdfcpu/pdfcpu/pkg/api"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/model"
)

// SignatureVerification summarizes a single digital signature field verification result.
type SignatureVerification struct {
	FieldName   string
	Signer      string
	SigningTime string
	Status      string
	Reason      string
	Valid       bool
	Certified   bool
	Problems    []string
}

// VerifyPDFSignatures validates digital signatures embedded in inFile.
func VerifyPDFSignatures(ctx context.Context, inFile string) ([]SignatureVerification, error) {
	if strings.TrimSpace(inFile) == "" {
		return nil, ErrEmptyInput
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	conf := model.NewStatelessConfiguration()
	results, err := api.ValidateSignatures(ctx, inFile, true, conf)
	if err != nil {
		if isPDFPasswordErr(err) {
			return nil, fmt.Errorf("%w (%w)", ErrPasswordRequired, err)
		}
		if strings.Contains(strings.ToLower(err.Error()), "no signatures present") {
			return nil, nil
		}
		return nil, err
	}
	out := make([]SignatureVerification, 0, len(results))
	for _, r := range results {
		if r == nil {
			continue
		}
		valid := r.Status == model.SignatureStatusValid && len(r.Problems) == 0
		out = append(out, SignatureVerification{
			FieldName:   r.Details.FieldName,
			Signer:      r.Details.SignerName,
			SigningTime: r.SigningTime(),
			Status:      r.Status.String(),
			Reason:      r.Reason.String(),
			Valid:       valid,
			Certified:   r.Certified(),
			Problems:    append([]string(nil), r.Problems...),
		})
	}
	return out, nil
}

// StampKind selects a built-in business stamp preset.
type StampKind string

const (
	StampApproved     StampKind = "APPROVED"
	StampConfidential StampKind = "CONFIDENTIAL"
	StampDraft        StampKind = "DRAFT"
	StampPaid         StampKind = "PAID"
	StampReceived     StampKind = "RECEIVED"
	StampCustom       StampKind = "CUSTOM"
)

// BuildStampImage renders a crisp transparent double-bordered stamp PNG using the built-in 5x7 bitmap font.
func BuildStampImage(kind StampKind, customText string, includeDate bool, stampTime time.Time, ink color.RGBA) *image.NRGBA {
	title := strings.ToUpper(strings.TrimSpace(string(kind)))
	if kind == StampCustom || title == "" {
		title = strings.ToUpper(strings.TrimSpace(customText))
	}
	if title == "" {
		title = "APPROVED"
	}
	if len(title) > 22 {
		title = title[:22]
	}
	if ink.A == 0 {
		ink = color.RGBA{R: 0xB9, G: 0x1C, B: 0x1C, A: 255}
	}
	c := color.NRGBA{R: ink.R, G: ink.G, B: ink.B, A: 255}

	const w, h = 420, 140
	img := image.NewNRGBA(image.Rect(0, 0, w, h))

	drawRectOutline(img, image.Rect(4, 4, w-4, h-4), 4, c)
	drawRectOutline(img, image.Rect(12, 12, w-12, h-12), 2, c)

	if includeDate {
		if stampTime.IsZero() {
			stampTime = time.Now()
		}
		drawBitmapTextCentered(img, image.Rect(16, 22, w-16, 84), title, c, 3)
		dateLine := stampTime.Format("2006-01-02 15:04")
		drawBitmapTextCentered(img, image.Rect(16, 86, w-16, h-18), dateLine, c, 2)
	} else {
		drawBitmapTextCentered(img, image.Rect(16, 20, w-16, h-20), title, c, 3)
	}
	return img
}

// AuditTrailRecord describes a signing event appended as a final certificate page.
type AuditTrailRecord struct {
	DocumentName   string
	SignerLabel    string
	BeforeSHA256   string
	AfterSHA256    string
	SignedAt       time.Time
	PlacementCount int
	SignedPages    []int
}

// AppendSigningAuditTrail appends an A4 Signing Audit Certificate page to inFile and writes to outFile.
func AppendSigningAuditTrail(ctx context.Context, inFile, outFile string, rec AuditTrailRecord) error {
	if strings.TrimSpace(inFile) == "" {
		return ErrEmptyInput
	}
	if strings.TrimSpace(outFile) == "" {
		return ErrMissingOutput
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	if rec.BeforeSHA256 == "" {
		if h, err := fileSHA256Hex(inFile); err == nil {
			rec.BeforeSHA256 = h
		}
	}
	if rec.DocumentName == "" {
		rec.DocumentName = filepath.Base(inFile)
	}
	if rec.SignerLabel == "" {
		rec.SignerLabel = "Local Signature"
	}
	if rec.SignedAt.IsZero() {
		rec.SignedAt = time.Now().UTC()
	}

	const w, h = 1240, 1754
	cert := image.NewNRGBA(image.Rect(0, 0, w, h))
	draw.Draw(cert, cert.Bounds(), image.NewUniform(color.NRGBA{250, 249, 245, 255}), image.Point{}, draw.Src)

	ink := color.NRGBA{30, 34, 29, 255}
	accent := color.NRGBA{61, 90, 56, 255}
	muted := color.NRGBA{96, 102, 92, 255}

	drawRectOutline(cert, image.Rect(60, 60, w-60, h-60), 4, accent)
	drawBitmapText(cert, 100, 110, "SIGNING AUDIT CERTIFICATE", accent, 4)
	drawRectOutline(cert, image.Rect(100, 160, w-100, 164), 2, accent)

	y := 220
	writeLine := func(label, val string) {
		drawBitmapText(cert, 100, y, strings.ToUpper(label), muted, 2)
		y += 28
		drawBitmapText(cert, 100, y, strings.ToUpper(val), ink, 3)
		y += 64
	}

	writeLine("Document", rec.DocumentName)
	writeLine("Signer", rec.SignerLabel)
	writeLine("Signed At (UTC)", rec.SignedAt.UTC().Format(time.RFC3339))
	writeLine("Placements Applied", fmt.Sprintf("%d", rec.PlacementCount))
	if len(rec.SignedPages) > 0 {
		pagesStr := make([]string, len(rec.SignedPages))
		for i, p := range rec.SignedPages {
			pagesStr[i] = fmt.Sprintf("%d", p)
		}
		writeLine("Signed Pages", strings.Join(pagesStr, ", "))
	}
	if rec.BeforeSHA256 != "" {
		writeLine("Source SHA-256 (Prefix)", rec.BeforeSHA256[:min(32, len(rec.BeforeSHA256))])
	}
	if rec.AfterSHA256 != "" {
		writeLine("Signed SHA-256 (Prefix)", rec.AfterSHA256[:min(32, len(rec.AfterSHA256))])
	}

	outDir := filepath.Dir(outFile)
	if err := os.MkdirAll(outDir, 0755); err != nil {
		return fmt.Errorf("create destination directory: %w", err)
	}
	staging, err := os.MkdirTemp(outDir, ".mtools-audit-*")
	if err != nil {
		return fmt.Errorf("create staging directory: %w", err)
	}
	defer os.RemoveAll(staging)

	certPNG := filepath.Join(staging, "audit.png")
	f, err := os.Create(certPNG)
	if err != nil {
		return err
	}
	encErr := png.Encode(f, cert)
	closeErr := f.Close()
	if encErr != nil {
		return encErr
	}
	if closeErr != nil {
		return closeErr
	}
	certPDF := filepath.Join(staging, "audit.pdf")
	if err := ImagesToPDF(ctx, []string{certPNG}, certPDF); err != nil {
		return err
	}
	stagedOut := filepath.Join(staging, "with_audit.pdf")
	if err := MergePDFs(ctx, []string{inFile, certPDF}, stagedOut); err != nil {
		return err
	}
	return replaceFileAtomic(stagedOut, outFile)
}

func fileSHA256Hex(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func drawRectOutline(img *image.NRGBA, r image.Rectangle, thickness int, c color.NRGBA) {
	if thickness < 1 {
		thickness = 1
	}
	u := image.NewUniform(c)
	draw.Draw(img, image.Rect(r.Min.X, r.Min.Y, r.Max.X, r.Min.Y+thickness), u, image.Point{}, draw.Src)
	draw.Draw(img, image.Rect(r.Min.X, r.Max.Y-thickness, r.Max.X, r.Max.Y), u, image.Point{}, draw.Src)
	draw.Draw(img, image.Rect(r.Min.X, r.Min.Y, r.Min.X+thickness, r.Max.Y), u, image.Point{}, draw.Src)
	draw.Draw(img, image.Rect(r.Max.X-thickness, r.Min.Y, r.Max.X, r.Max.Y), u, image.Point{}, draw.Src)
}

func drawBitmapTextCentered(img *image.NRGBA, bounds image.Rectangle, text string, c color.NRGBA, scale int) {
	if scale < 1 {
		scale = 1
	}
	text = strings.ToUpper(text)
	charW := 6 * scale
	totalW := len(text)*charW - scale
	totalH := 7 * scale
	x := bounds.Min.X + max(0, (bounds.Dx()-totalW)/2)
	y := bounds.Min.Y + max(0, (bounds.Dy()-totalH)/2)
	drawBitmapText(img, x, y, text, c, scale)
}

func drawBitmapText(img *image.NRGBA, x, y int, text string, c color.NRGBA, scale int) {
	if scale < 1 {
		scale = 1
	}
	text = strings.ToUpper(text)
	cx := x
	for _, r := range text {
		glyph, ok := font5x7[r]
		if !ok {
			glyph = font5x7[' ']
		}
		for row := 0; row < 7; row++ {
			bits := glyph[row]
			for col := 0; col < 5; col++ {
				if (bits & (1 << uint(4-col))) != 0 {
					for dy := 0; dy < scale; dy++ {
						for dx := 0; dx < scale; dx++ {
							px := cx + col*scale + dx
							py := y + row*scale + dy
							if image.Pt(px, py).In(img.Bounds()) {
								img.SetNRGBA(px, py, c)
							}
						}
					}
				}
			}
		}
		cx += 6 * scale
	}
}

var font5x7 = map[rune][7]uint8{
	' ': {0, 0, 0, 0, 0, 0, 0},
	'-': {0, 0, 0, 0x1F, 0, 0, 0},
	'.': {0, 0, 0, 0, 0, 0x0C, 0x0C},
	':': {0, 0x0C, 0x0C, 0, 0x0C, 0x0C, 0},
	',': {0, 0, 0, 0, 0, 0x0C, 0x08},
	'(': {0x04, 0x08, 0x10, 0x10, 0x10, 0x08, 0x04},
	')': {0x08, 0x04, 0x02, 0x02, 0x02, 0x04, 0x08},
	'0': {0x0E, 0x11, 0x13, 0x15, 0x19, 0x11, 0x0E},
	'1': {0x04, 0x0C, 0x04, 0x04, 0x04, 0x04, 0x0E},
	'2': {0x0E, 0x11, 0x01, 0x06, 0x08, 0x10, 0x1F},
	'3': {0x1F, 0x02, 0x04, 0x06, 0x01, 0x11, 0x0E},
	'4': {0x02, 0x06, 0x0A, 0x12, 0x1F, 0x02, 0x02},
	'5': {0x1F, 0x10, 0x1E, 0x01, 0x01, 0x11, 0x0E},
	'6': {0x06, 0x08, 0x10, 0x1E, 0x11, 0x11, 0x0E},
	'7': {0x1F, 0x01, 0x02, 0x04, 0x08, 0x08, 0x08},
	'8': {0x0E, 0x11, 0x11, 0x0E, 0x11, 0x11, 0x0E},
	'9': {0x0E, 0x11, 0x11, 0x0F, 0x01, 0x02, 0x0C},
	'A': {0x0E, 0x11, 0x11, 0x1F, 0x11, 0x11, 0x11},
	'B': {0x1E, 0x11, 0x11, 0x1E, 0x11, 0x11, 0x1E},
	'C': {0x0E, 0x11, 0x10, 0x10, 0x10, 0x11, 0x0E},
	'D': {0x1E, 0x11, 0x11, 0x11, 0x11, 0x11, 0x1E},
	'E': {0x1F, 0x10, 0x10, 0x1E, 0x10, 0x10, 0x1F},
	'F': {0x1F, 0x10, 0x10, 0x1E, 0x10, 0x10, 0x10},
	'G': {0x0E, 0x11, 0x10, 0x17, 0x11, 0x11, 0x0F},
	'H': {0x11, 0x11, 0x11, 0x1F, 0x11, 0x11, 0x11},
	'I': {0x0E, 0x04, 0x04, 0x04, 0x04, 0x04, 0x0E},
	'J': {0x07, 0x02, 0x02, 0x02, 0x12, 0x12, 0x0C},
	'K': {0x11, 0x12, 0x14, 0x18, 0x14, 0x12, 0x11},
	'L': {0x10, 0x10, 0x10, 0x10, 0x10, 0x10, 0x1F},
	'M': {0x11, 0x1B, 0x15, 0x15, 0x11, 0x11, 0x11},
	'N': {0x11, 0x19, 0x15, 0x13, 0x11, 0x11, 0x11},
	'O': {0x0E, 0x11, 0x11, 0x11, 0x11, 0x11, 0x0E},
	'P': {0x1E, 0x11, 0x11, 0x1E, 0x10, 0x10, 0x10},
	'Q': {0x0E, 0x11, 0x11, 0x11, 0x15, 0x12, 0x0D},
	'R': {0x1E, 0x11, 0x11, 0x1E, 0x14, 0x12, 0x11},
	'S': {0x0F, 0x10, 0x10, 0x0E, 0x01, 0x01, 0x1E},
	'T': {0x1F, 0x04, 0x04, 0x04, 0x04, 0x04, 0x04},
	'U': {0x11, 0x11, 0x11, 0x11, 0x11, 0x11, 0x0E},
	'V': {0x11, 0x11, 0x11, 0x11, 0x11, 0x0A, 0x04},
	'W': {0x11, 0x11, 0x11, 0x15, 0x15, 0x1B, 0x11},
	'X': {0x11, 0x11, 0x0A, 0x04, 0x0A, 0x11, 0x11},
	'Y': {0x11, 0x11, 0x0A, 0x04, 0x04, 0x04, 0x04},
	'Z': {0x1F, 0x01, 0x02, 0x04, 0x08, 0x10, 0x1F},
}
