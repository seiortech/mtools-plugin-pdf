package pdf

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const maxSavedPresets = 50

var ErrPresetNotFound = errors.New("preset not found")

// PresetItem stores a reusable PDF tool preset.
type PresetItem struct {
	ID        string            `json:"id"`
	Name      string            `json:"name"`
	Category  string            `json:"category"`
	Params    map[string]string `json:"params"`
	CreatedAt time.Time         `json:"created_at"`
}

// PresetStore persists presets under <dataDir>/presets.json atomically.
type PresetStore struct {
	mu      sync.Mutex
	dataDir string
	loaded  bool
	items   []PresetItem
	seq     int64
}

// NewPresetStore creates a PresetStore rooted at dataDir.
func NewPresetStore(dataDir string) *PresetStore {
	return &PresetStore{dataDir: strings.TrimSpace(dataDir)}
}

func (s *PresetStore) indexPath() string {
	return filepath.Join(s.dataDir, "presets.json")
}

func (s *PresetStore) loadLocked() {
	if s.loaded || s.dataDir == "" {
		s.loaded = true
		return
	}
	s.loaded = true
	data, err := os.ReadFile(s.indexPath())
	if err != nil {
		return
	}
	var items []PresetItem
	if err := json.Unmarshal(data, &items); err != nil {
		backup := fmt.Sprintf("%s.corrupt.%d", s.indexPath(), time.Now().Unix())
		_ = os.Rename(s.indexPath(), backup)
		s.items = nil
		return
	}
	s.items = items
}

func (s *PresetStore) saveLocked() error {
	if s.dataDir == "" {
		return nil
	}
	if err := os.MkdirAll(s.dataDir, 0700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(s.items, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(s.dataDir, ".presets-*.json")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return replaceFileAtomic(tmpPath, s.indexPath())
}

// List returns saved presets, optionally filtered by category (case-insensitive).
func (s *PresetStore) List(category string) []PresetItem {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.loadLocked()
	cat := strings.ToLower(strings.TrimSpace(category))
	out := make([]PresetItem, 0, len(s.items))
	for _, it := range s.items {
		if cat != "" && strings.ToLower(it.Category) != cat {
			continue
		}
		clone := it
		if it.Params != nil {
			clone.Params = make(map[string]string, len(it.Params))
			for k, v := range it.Params {
				clone.Params[k] = v
			}
		}
		out = append(out, clone)
	}
	return out
}

// Save stores a new preset (capped at maxSavedPresets).
func (s *PresetStore) Save(name, category string, params map[string]string) (PresetItem, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.loadLocked()
	cleanName := strings.TrimSpace(name)
	if cleanName == "" {
		cleanName = fmt.Sprintf("Preset %d", len(s.items)+1)
	}
	cleanCat := strings.TrimSpace(category)
	if cleanCat == "" {
		cleanCat = "general"
	}
	s.seq++
	copied := make(map[string]string, len(params))
	for k, v := range params {
		copied[k] = v
	}
	item := PresetItem{
		ID:        fmt.Sprintf("preset_%d_%d", time.Now().UnixNano(), s.seq),
		Name:      cleanName,
		Category:  cleanCat,
		Params:    copied,
		CreatedAt: time.Now().UTC(),
	}
	s.items = append([]PresetItem{item}, s.items...)
	if len(s.items) > maxSavedPresets {
		s.items = s.items[:maxSavedPresets]
	}
	if err := s.saveLocked(); err != nil {
		return PresetItem{}, err
	}
	return item, nil
}

// Delete removes a preset by ID.
func (s *PresetStore) Delete(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.loadLocked()
	for i, it := range s.items {
		if it.ID == id {
			s.items = append(s.items[:i], s.items[i+1:]...)
			return s.saveLocked()
		}
	}
	return ErrPresetNotFound
}
