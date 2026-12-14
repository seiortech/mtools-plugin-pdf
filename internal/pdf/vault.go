package pdf

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/seiortech/mtools-sdk/pluginapi"
)

const MaxSavedSignatures = 10

const (
	maxLegacyIndexBytes = 1 << 20    // 1 MiB
	maxLegacyPNGBytes   = 16 << 20   // 16 MiB
	maxVaultImagePixels = 16_000_000 // 16 MP cap on decoded PNG
)

var (
	ErrVaultFull         = errors.New("maximum of 10 saved signatures reached")
	ErrSignatureNotFound = errors.New("signature not found")
	ErrEmptySignature    = errors.New("empty signature image data")
	ErrInvalidVaultPNG   = errors.New("invalid or oversized signature PNG data")
)

var pngMagicHeader = []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a}

// SignatureItem represents metadata for one saved signature in the local vault.
type SignatureItem struct {
	ID         string    `json:"id"`
	Name       string    `json:"name"`
	SourceKind string    `json:"source_kind"` // "drawn" or "photo"
	Width      int       `json:"width"`
	Height     int       `json:"height"`
	CreatedAt  time.Time `json:"created_at"`
}

// SignatureVault manages persistent local storage of up to 10 signatures.
type SignatureVault struct {
	mu      sync.RWMutex
	dir     string
	items   []SignatureItem
	fileMap map[string]string // id -> png path
	nextSeq uint64
	logger  *slog.Logger
}

// SetLogger overrides the vault logger (so dynamic session log levels apply).
func (v *SignatureVault) SetLogger(l *slog.Logger) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.logger = l
}

func (v *SignatureVault) log() *slog.Logger {
	if v.logger != nil {
		return v.logger.With("component", "vault")
	}
	return pluginapi.DefaultLogger().With("component", "vault")
}

func NewSignatureVault(dataDir string) *SignatureVault {
	sigDir := filepath.Join(dataDir, "signatures")
	_ = os.MkdirAll(sigDir, 0700)
	v := &SignatureVault{
		dir:     sigDir,
		fileMap: make(map[string]string),
	}
	if err := v.loadIndex(); err != nil {
		v.log().Warn("failed to load signature vault index", "err", pluginapi.RedactString(err.Error()))
	}
	return v
}

func validateVaultPNGBytes(data []byte) error {
	if len(data) == 0 {
		return ErrEmptySignature
	}
	if len(data) > maxLegacyPNGBytes || len(data) < len(pngMagicHeader) || !bytes.Equal(data[:len(pngMagicHeader)], pngMagicHeader) {
		return ErrInvalidVaultPNG
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		return ErrInvalidVaultPNG
	}
	if int64(cfg.Width)*int64(cfg.Height) > maxVaultImagePixels {
		return ErrInvalidVaultPNG
	}
	return nil
}

func readRegularFileBounded(path string, maxBytes int64) ([]byte, error) {
	fi, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if fi.Mode()&os.ModeSymlink != 0 || !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("refusing non-regular file")
	}
	if fi.Size() > maxBytes {
		return nil, fmt.Errorf("file exceeds %d byte limit", maxBytes)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("file exceeds %d byte limit", maxBytes)
	}
	return data, nil
}

func (v *SignatureVault) indexPath() string {
	return filepath.Join(v.dir, "index.json")
}

func (v *SignatureVault) signaturePath(id string) string {
	return filepath.Join(v.dir, id+".png")
}

func isValidSignatureID(id string) bool {
	if id == "" || len(id) > 128 {
		return false
	}
	if strings.Contains(id, "..") || strings.ContainsAny(id, `/\`) {
		return false
	}
	if filepath.Base(id) != id {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		isLower := c >= 'a' && c <= 'z'
		isUpper := c >= 'A' && c <= 'Z'
		isDigit := c >= '0' && c <= '9'
		if !isLower && !isUpper && !isDigit && c != '_' && c != '-' {
			return false
		}
	}
	return true
}

func (v *SignatureVault) loadIndex() error {
	v.mu.Lock()
	defer v.mu.Unlock()

	data, err := readRegularFileBounded(v.indexPath(), maxLegacyIndexBytes)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			v.items = []SignatureItem{}
			return nil
		}
		return err
	}

	var items []SignatureItem
	if err := json.Unmarshal(data, &items); err != nil {
		_ = replaceFileAtomic(v.indexPath(), v.indexPath()+".corrupt")
		return err
	}

	seen := make(map[string]bool, len(items))
	valid := make([]SignatureItem, 0, min(len(items), MaxSavedSignatures))
	v.fileMap = make(map[string]string)
	for _, it := range items {
		if len(valid) >= MaxSavedSignatures {
			break
		}
		if !isValidSignatureID(it.ID) || seen[it.ID] {
			continue
		}
		seen[it.ID] = true
		p := v.signaturePath(it.ID)
		if fi, err := os.Lstat(p); err == nil && fi.Mode()&os.ModeSymlink == 0 && fi.Mode().IsRegular() && fi.Size() > 0 && fi.Size() <= maxLegacyPNGBytes {
			valid = append(valid, it)
			v.fileMap[it.ID] = p
		}
	}
	v.items = valid
	return nil
}

func (v *SignatureVault) saveIndexLocked() error {
	data, err := json.MarshalIndent(v.items, "", "  ")
	if err != nil {
		return err
	}
	tmpFile, err := os.CreateTemp(v.dir, "index-*.tmp.json")
	if err != nil {
		return err
	}
	tmpPath := tmpFile.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmpFile.Write(data); err != nil {
		_ = tmpFile.Close()
		return err
	}
	if err := tmpFile.Sync(); err != nil {
		_ = tmpFile.Close()
		return err
	}
	if err := tmpFile.Close(); err != nil {
		return err
	}
	if err := replaceFileAtomic(tmpPath, v.indexPath()); err != nil {
		return err
	}
	cleanup = false
	return nil
}

// MigrateLegacyVaultIfEmpty performs a one-time best-effort copy of saved signatures
// from a sibling legacy com.mtools.pdfsign/signatures directory when this vault is empty.
// The legacy directory is never modified or deleted.
func (v *SignatureVault) MigrateLegacyVaultIfEmpty(legacySignaturesDir string) (int, error) {
	if strings.TrimSpace(legacySignaturesDir) == "" {
		return 0, nil
	}

	v.mu.Lock()
	defer v.mu.Unlock()

	if len(v.items) > 0 {
		return 0, nil
	}
	if _, err := os.Lstat(v.indexPath()); err == nil {
		return 0, nil
	}
	absLeg, errLeg := filepath.Abs(legacySignaturesDir)
	absCur, errCur := filepath.Abs(v.dir)
	if errLeg == nil && errCur == nil && strings.EqualFold(filepath.Clean(absLeg), filepath.Clean(absCur)) {
		return 0, nil
	}
	if fi1, err1 := os.Stat(legacySignaturesDir); err1 == nil {
		if fi2, err2 := os.Stat(v.dir); err2 == nil && os.SameFile(fi1, fi2) {
			return 0, nil
		}
	}

	legacyIndex := filepath.Join(legacySignaturesDir, "index.json")
	data, err := readRegularFileBounded(legacyIndex, maxLegacyIndexBytes)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return 0, nil
		}
		return 0, err
	}

	var items []SignatureItem
	if err := json.Unmarshal(data, &items); err != nil {
		return 0, err
	}
	if len(items) == 0 {
		return 0, nil
	}

	seen := make(map[string]bool, len(items))
	migrated := make([]SignatureItem, 0, min(len(items), MaxSavedSignatures))
	for _, it := range items {
		if len(migrated) >= MaxSavedSignatures {
			break
		}
		if !isValidSignatureID(it.ID) || seen[it.ID] {
			continue
		}
		seen[it.ID] = true

		srcPNG := filepath.Join(legacySignaturesDir, it.ID+".png")
		pngBytes, err := readRegularFileBounded(srcPNG, maxLegacyPNGBytes)
		if err != nil || validateVaultPNGBytes(pngBytes) != nil {
			continue
		}

		tmpFile, err := os.CreateTemp(v.dir, ".tmp_mig_*.png")
		if err != nil {
			continue
		}
		tmpPNG := tmpFile.Name()
		_, wErr := tmpFile.Write(pngBytes)
		sErr := tmpFile.Sync()
		cErr := tmpFile.Close()
		if wErr != nil || sErr != nil || cErr != nil {
			_ = os.Remove(tmpPNG)
			continue
		}
		dstPNG := v.signaturePath(it.ID)
		if err := replaceFileAtomic(tmpPNG, dstPNG); err != nil {
			_ = os.Remove(tmpPNG)
			continue
		}

		migrated = append(migrated, it)
		v.fileMap[it.ID] = dstPNG
	}

	if len(migrated) == 0 {
		return 0, nil
	}

	v.items = migrated
	if err := v.saveIndexLocked(); err != nil {
		for _, it := range migrated {
			_ = os.Remove(v.fileMap[it.ID])
			delete(v.fileMap, it.ID)
		}
		v.items = []SignatureItem{}
		return 0, err
	}
	return len(migrated), nil
}

// List returns a snapshot of all saved signatures, newest first.
func (v *SignatureVault) List() []SignatureItem {
	v.mu.RLock()
	defer v.mu.RUnlock()
	res := make([]SignatureItem, len(v.items))
	copy(res, v.items)
	return res
}

// Count returns the current number of saved signatures.
func (v *SignatureVault) Count() int {
	v.mu.RLock()
	defer v.mu.RUnlock()
	return len(v.items)
}

// Get returns the PNG bytes and metadata for a specific signature ID.
func (v *SignatureVault) Get(id string) (SignatureItem, []byte, error) {
	v.mu.RLock()
	defer v.mu.RUnlock()

	for _, it := range v.items {
		if it.ID == id {
			p, ok := v.fileMap[id]
			if !ok {
				p = v.signaturePath(id)
			}
			data, err := readRegularFileBounded(p, maxLegacyPNGBytes)
			if err != nil {
				return SignatureItem{}, nil, err
			}
			if err := validateVaultPNGBytes(data); err != nil {
				return SignatureItem{}, nil, err
			}
			return it, data, nil
		}
	}
	return SignatureItem{}, nil, ErrSignatureNotFound
}

// Save stores a new PNG signature into the vault. Enforces the max 10 limit.
func (v *SignatureVault) Save(name string, sourceKind string, width, height int, pngBytes []byte) (SignatureItem, error) {
	if err := validateVaultPNGBytes(pngBytes); err != nil {
		return SignatureItem{}, err
	}

	v.mu.Lock()
	defer v.mu.Unlock()

	if len(v.items) >= MaxSavedSignatures {
		return SignatureItem{}, ErrVaultFull
	}

	v.nextSeq++
	id := fmt.Sprintf("sig_%d_%d", time.Now().UnixNano(), v.nextSeq)
	if name == "" {
		name = fmt.Sprintf("Signature %d", len(v.items)+1)
	}
	if sourceKind == "" {
		sourceKind = "drawn"
	}

	item := SignatureItem{
		ID:         id,
		Name:       name,
		SourceKind: sourceKind,
		Width:      width,
		Height:     height,
		CreatedAt:  time.Now(),
	}

	tmpFile, err := os.CreateTemp(v.dir, ".tmp_sig_*.png")
	if err != nil {
		return SignatureItem{}, err
	}
	tmpPNG := tmpFile.Name()
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = os.Remove(tmpPNG)
		}
	}()
	if _, err := tmpFile.Write(pngBytes); err != nil {
		_ = tmpFile.Close()
		return SignatureItem{}, err
	}
	if err := tmpFile.Sync(); err != nil {
		_ = tmpFile.Close()
		return SignatureItem{}, err
	}
	if err := tmpFile.Close(); err != nil {
		return SignatureItem{}, err
	}

	finalPNG := v.signaturePath(id)
	if err := replaceFileAtomic(tmpPNG, finalPNG); err != nil {
		return SignatureItem{}, err
	}
	cleanupTmp = false

	// Insert newest first
	v.items = append([]SignatureItem{item}, v.items...)
	v.fileMap[id] = finalPNG

	if err := v.saveIndexLocked(); err != nil {
		_ = os.Remove(finalPNG)
		v.items = v.items[1:]
		delete(v.fileMap, id)
		return SignatureItem{}, err
	}

	return item, nil
}

// SaveImage encodes and saves an image.Image into the vault.
func (v *SignatureVault) SaveImage(name string, sourceKind string, img image.Image) (SignatureItem, error) {
	if img == nil {
		return SignatureItem{}, ErrEmptySignature
	}
	data, err := EncodePNGToBytes(img)
	if err != nil {
		return SignatureItem{}, err
	}
	bounds := img.Bounds()
	return v.Save(name, sourceKind, bounds.Dx(), bounds.Dy(), data)
}

// LoadImage loads and decodes the image.Image for a given signature ID.
func (v *SignatureVault) LoadImage(id string) (image.Image, error) {
	_, data, err := v.Get(id)
	if err != nil {
		return nil, err
	}
	return png.Decode(bytes.NewReader(data))
}

// Rename updates the display name of a saved signature in the vault.
func (v *SignatureVault) Rename(id, name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return fmt.Errorf("signature name cannot be empty")
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	for i := range v.items {
		if v.items[i].ID == id {
			prev := v.items[i].Name
			v.items[i].Name = name
			if err := v.saveIndexLocked(); err != nil {
				v.items[i].Name = prev
				return err
			}
			return nil
		}
	}
	return ErrSignatureNotFound
}

// Delete removes a signature by ID from the vault.
func (v *SignatureVault) Delete(id string) error {
	v.mu.Lock()
	defer v.mu.Unlock()

	idx := -1
	for i, it := range v.items {
		if it.ID == id {
			idx = i
			break
		}
	}
	if idx == -1 {
		return ErrSignatureNotFound
	}

	removedItem := v.items[idx]
	prevItems := make([]SignatureItem, len(v.items))
	copy(prevItems, v.items)
	pngPath, hadPath := v.fileMap[id]
	if pngPath == "" {
		pngPath = v.signaturePath(id)
	}

	v.items = append(v.items[:idx], v.items[idx+1:]...)
	delete(v.fileMap, id)

	if err := v.saveIndexLocked(); err != nil {
		v.items = prevItems
		if hadPath {
			v.fileMap[id] = pngPath
		} else {
			v.fileMap[id] = v.signaturePath(removedItem.ID)
		}
		return err
	}

	_ = os.Remove(pngPath)
	return nil
}
