package pdf

import (
	pdfeng "github.com/seiortech/mtools-plugin-pdf/internal/pdf"
	"github.com/seiortech/mtools-sdk/pluginapi"
)

const maxUndoSnapshots = 50

type undoSnapshot struct {
	tab            string
	placements     []pdfeng.PlacedSignature
	activeSignID   string
	mergeFiles     []liveFileItem
	imageFiles     []liveFileItem
	splitPageRange string
	organizeOps    []pdfeng.PageOrganizeOp
	redactBoxes    []pdfeng.RedactionBox
}

func (u *LiveUI) captureUndoSnapshotLocked() undoSnapshot {
	snap := undoSnapshot{
		tab:            u.activeTab,
		activeSignID:   u.activeSignID,
		splitPageRange: u.splitPageRange,
	}
	if len(u.placements) > 0 {
		snap.placements = make([]pdfeng.PlacedSignature, len(u.placements))
		copy(snap.placements, u.placements)
	}
	if len(u.mergeFiles) > 0 {
		snap.mergeFiles = make([]liveFileItem, len(u.mergeFiles))
		copy(snap.mergeFiles, u.mergeFiles)
	}
	if len(u.imageFiles) > 0 {
		snap.imageFiles = make([]liveFileItem, len(u.imageFiles))
		copy(snap.imageFiles, u.imageFiles)
	}
	if len(u.organizeOps) > 0 {
		snap.organizeOps = make([]pdfeng.PageOrganizeOp, len(u.organizeOps))
		copy(snap.organizeOps, u.organizeOps)
	}
	if len(u.redactBoxes) > 0 {
		snap.redactBoxes = make([]pdfeng.RedactionBox, len(u.redactBoxes))
		copy(snap.redactBoxes, u.redactBoxes)
	}
	return snap
}

func (u *LiveUI) pushUndoLocked() {
	snap := u.captureUndoSnapshotLocked()
	u.undoStack = append(u.undoStack, snap)
	if len(u.undoStack) > maxUndoSnapshots {
		u.undoStack = u.undoStack[len(u.undoStack)-maxUndoSnapshots:]
	}
	filtered := u.redoStack[:0]
	for _, s := range u.redoStack {
		if s.tab != u.activeTab {
			filtered = append(filtered, s)
		}
	}
	u.redoStack = filtered
}

func (u *LiveUI) applyUndoSnapshotLocked(snap undoSnapshot, session *pluginapi.UISession) {
	switch snap.tab {
	case "sign":
		u.placements = make([]pdfeng.PlacedSignature, len(snap.placements))
		copy(u.placements, snap.placements)
		u.activeSignID = snap.activeSignID
		u.clearPlacementAssetsLocked(session)
		for _, pl := range u.placements {
			u.refreshPlacementAssetLocked(pl, session)
		}
	case "merge":
		u.mergeFiles = make([]liveFileItem, len(snap.mergeFiles))
		copy(u.mergeFiles, snap.mergeFiles)
		u.rebuildPreviewLocked(session, false)
	case "images":
		u.imageFiles = make([]liveFileItem, len(snap.imageFiles))
		copy(u.imageFiles, snap.imageFiles)
		u.rebuildPreviewLocked(session, false)
	case "split":
		u.splitPageRange = snap.splitPageRange
		u.validateSplitInputsLocked()
	case "organize":
		u.organizeOps = make([]pdfeng.PageOrganizeOp, len(snap.organizeOps))
		copy(u.organizeOps, snap.organizeOps)
		u.rebuildPreviewLocked(session, false)
	case "protect":
		u.redactBoxes = make([]pdfeng.RedactionBox, len(snap.redactBoxes))
		copy(u.redactBoxes, snap.redactBoxes)
	}
}

func (u *LiveUI) undoLocked(session *pluginapi.UISession) bool {
	idx := -1
	for i := len(u.undoStack) - 1; i >= 0; i-- {
		if u.undoStack[i].tab == u.activeTab {
			idx = i
			break
		}
	}
	if idx < 0 {
		return false
	}
	cur := u.captureUndoSnapshotLocked()
	prev := u.undoStack[idx]
	u.undoStack = append(u.undoStack[:idx], u.undoStack[idx+1:]...)
	u.redoStack = append(u.redoStack, cur)
	if len(u.redoStack) > maxUndoSnapshots {
		u.redoStack = u.redoStack[len(u.redoStack)-maxUndoSnapshots:]
	}
	u.applyUndoSnapshotLocked(prev, session)
	return true
}

func (u *LiveUI) redoLocked(session *pluginapi.UISession) bool {
	idx := -1
	for i := len(u.redoStack) - 1; i >= 0; i-- {
		if u.redoStack[i].tab == u.activeTab {
			idx = i
			break
		}
	}
	if idx < 0 {
		return false
	}
	cur := u.captureUndoSnapshotLocked()
	next := u.redoStack[idx]
	u.redoStack = append(u.redoStack[:idx], u.redoStack[idx+1:]...)
	u.undoStack = append(u.undoStack, cur)
	if len(u.undoStack) > maxUndoSnapshots {
		u.undoStack = u.undoStack[len(u.undoStack)-maxUndoSnapshots:]
	}
	u.applyUndoSnapshotLocked(next, session)
	return true
}
