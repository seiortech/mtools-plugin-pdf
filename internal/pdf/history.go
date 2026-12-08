package pdf

import (
	"path/filepath"

	"github.com/seiortech/mtools-sdk/job"
)

// HistoryItem aliases the canonical SDK job.HistoryEntry schema.
type HistoryItem = job.HistoryEntry

// HistoryRepository abstracts history persistence for tests and LiveUI.
type HistoryRepository = job.HistoryRepository[job.HistoryEntry]

// HistoryStore persists job history to JSON.
type HistoryStore = job.HistoryStore[job.HistoryEntry]

// NewHistoryStore initializes history store from plugin data directory.
func NewHistoryStore(dataDir string) *HistoryStore {
	return job.NewHistoryStore[job.HistoryEntry](filepath.Join(dataDir, "history.json"))
}
