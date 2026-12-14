package pdf

import (
	"container/list"
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"

	pdfeng "github.com/seiortech/mtools-plugin-pdf/internal/pdf"
	"github.com/seiortech/mtools-sdk/pluginapi"
)

func (u *LiveUI) isPageRenderWantedLocked(pdfPath string, pdfPage int, scale1000 int) bool {
	if len(u.previewPages) == 0 {
		return false
	}
	curScale1000 := int(math.Round(pdfeng.QuantizeRenderScale(u.effectiveZoomLocked()) * 1000))
	if scale1000 != curScale1000 {
		return false
	}
	start := max(u.currentPage-4, 1)
	end := min(u.currentPage+4, len(u.previewPages))
	for p := start; p <= end; p++ {
		pg := u.previewPages[p-1]
		if pg.Kind == "pdf" && pg.SourcePath == pdfPath && pg.PDFPage == pdfPage {
			return true
		}
	}
	return false
}

func (u *LiveUI) isAssetVisibleLocked(key pageAssetKey) bool {
	if key.docGen != u.docGen || len(u.previewPages) == 0 {
		return false
	}
	curScale1000 := int(math.Round(pdfeng.QuantizeRenderScale(u.effectiveZoomLocked()) * 1000))
	if key.scale1000 != curScale1000 {
		return false
	}
	start := max(u.currentPage-4, 1)
	end := min(u.currentPage+4, len(u.previewPages))
	for p := start; p <= end; p++ {
		pg := u.previewPages[p-1]
		if pg.Kind == "pdf" && pg.SourcePath == key.sourcePath && pg.PDFPage == key.pageNum {
			return true
		}
	}
	return false
}

func fileStatFingerprint(pdfPath string) (int64, int64) {
	if pdfPath == "" {
		return 0, 0
	}
	if fi, err := os.Stat(pdfPath); err == nil && !fi.IsDir() {
		return fi.ModTime().UnixNano(), fi.Size()
	}
	return 0, 0
}

func (u *LiveUI) triggerVisiblePageRendersLocked(session *pluginapi.UISession) {
	if len(u.previewPages) == 0 {
		return
	}
	scale := pdfeng.QuantizeRenderScale(u.effectiveZoomLocked())
	total := len(u.previewPages)
	offsets := []int{0, -1, 1, -2, 2, -3, 3, -4, 4}
	for _, off := range offsets {
		p := u.currentPage + off
		if p < 1 || p > total {
			continue
		}
		pg := u.previewPages[p-1]
		if pg.Kind == "pdf" {
			u.requestPageRenderLocked(pg.SourcePath, pg.PDFPage, scale, session)
		}
	}
}

func (u *LiveUI) requestPageRenderLocked(pdfPath string, pdfPage int, scale float64, session *pluginapi.UISession) {
	if u.renderer == nil || pdfPath == "" || pdfPage < 1 {
		return
	}
	scale1000 := int(math.Round(scale * 1000))
	mtime, fsize := fileStatFingerprint(pdfPath)
	key := pageAssetKey{
		sourcePath:      pdfPath,
		docGen:          u.docGen,
		pageNum:         pdfPage,
		scale1000:       scale1000,
		modTimeUnixNano: mtime,
		fileSize:        fsize,
	}
	if _, ok := u.pageAssets[key]; ok {
		if elem, hasElem := u.pageAssetElems[key]; hasElem {
			u.pageAssetLRU.MoveToFront(elem)
		}
		return
	}
	if u.inFlightRenders[key] {
		return
	}
	if _, failed := u.previewRenderErr[key]; failed {
		return
	}

	assetsDir := ""
	if session != nil {
		assetsDir = session.AssetsDir()
	}

	if cachedPNG, ok := u.pagePNGCache.Get(pdfPath, pdfPage, scale); ok {
		if assetsDir == "" {
			return
		}
		u.inFlightRenders[key] = true
		u.assetSeq++
		fileName := fmt.Sprintf("page-%d-g%d-s%d-v%d.png", key.pageNum, key.docGen, key.scale1000, u.assetSeq)
		docGen := u.docGen
		sCtx := u.sessionCtx
		u.workerWG.Add(1)
		go func() {
			defer u.workerWG.Done()
			err := writeAssetPNGBytes(assetsDir, fileName, cachedPNG)
			u.mu.Lock()
			delete(u.inFlightRenders, key)
			if err != nil || u.docGen != docGen || (sCtx != nil && sCtx.Err() != nil) {
				if err == nil {
					_ = os.Remove(filepath.Join(assetsDir, fileName))
				}
				u.mu.Unlock()
				return
			}
			u.registerPageAssetLocked(key, fileName, session)
			u.mu.Unlock()
			_ = u.renderAndSend(session)
		}()
		return
	}

	u.inFlightRenders[key] = true
	docGen := u.docGen
	renderer := u.renderer
	sem := u.renderSem
	rCtx := u.renderCtx
	if rCtx == nil {
		rCtx = context.Background()
	}
	rCtx = pluginapi.WithLogger(rCtx, u.loggerLocked(session))
	sCtx := u.sessionCtx
	u.workerWG.Add(1)
	go func() {
		defer u.workerWG.Done()
		select {
		case sem <- struct{}{}:
		case <-rCtx.Done():
			u.mu.Lock()
			delete(u.inFlightRenders, key)
			u.mu.Unlock()
			return
		}
		defer func() { <-sem }()

		u.mu.Lock()
		stillWanted := u.docGen == docGen && u.isPageRenderWantedLocked(pdfPath, pdfPage, scale1000)
		if !stillWanted {
			delete(u.inFlightRenders, key)
			u.mu.Unlock()
			return
		}
		u.mu.Unlock()

		img, err := renderer.RenderPage(rCtx, pdfPath, pdfPage, scale)
		if err != nil {
			u.mu.Lock()
			delete(u.inFlightRenders, key)
			if u.docGen != docGen || errors.Is(err, context.Canceled) || (sCtx != nil && sCtx.Err() != nil) {
				u.mu.Unlock()
				return
			}
			if errors.Is(err, pdfeng.ErrPDFiumMissing) || errors.Is(err, pdfeng.ErrPDFiumInvalid) || errors.Is(err, pdfeng.ErrNoPreviewEngine) {
				u.previewEngineErr = err
			} else {
				u.previewRenderErr[key] = pluginapi.RedactString(err.Error())
			}
			u.loggerLocked(session).Warn("page render failed", "page", pdfPage, "err", pluginapi.RedactString(err.Error()))
			u.mu.Unlock()
			_ = u.renderAndSend(session)
			return
		}
		if img == nil || rCtx.Err() != nil {
			u.mu.Lock()
			delete(u.inFlightRenders, key)
			u.mu.Unlock()
			return
		}

		pngBytes, encErr := encodeAssetPNG(img)
		if encErr != nil || len(pngBytes) == 0 || rCtx.Err() != nil {
			u.mu.Lock()
			delete(u.inFlightRenders, key)
			u.mu.Unlock()
			return
		}

		var fileName string
		if assetsDir != "" {
			u.mu.Lock()
			u.assetSeq++
			seq := u.assetSeq
			u.mu.Unlock()
			fileName = fmt.Sprintf("page-%d-g%d-s%d-v%d.png", key.pageNum, key.docGen, key.scale1000, seq)
			if err := writeAssetPNGBytes(assetsDir, fileName, pngBytes); err != nil {
				fileName = ""
			}
		}

		u.mu.Lock()
		delete(u.inFlightRenders, key)
		if u.docGen != docGen || (sCtx != nil && sCtx.Err() != nil) {
			if fileName != "" && assetsDir != "" {
				_ = os.Remove(filepath.Join(assetsDir, fileName))
			}
			u.mu.Unlock()
			return
		}
		u.previewEngineErr = nil
		delete(u.previewRenderErr, key)
		u.pagePNGCache.Put(pdfPath, pdfPage, scale, pngBytes)
		if fileName != "" {
			u.registerPageAssetLocked(key, fileName, session)
		}
		u.mu.Unlock()

		_ = u.renderAndSend(session)
	}()
}

func (u *LiveUI) registerPageAssetLocked(key pageAssetKey, fileName string, session *pluginapi.UISession) {
	ref := "asset:" + fileName
	if oldRef, exists := u.pageAssets[key]; exists {
		if oldFn, ok := u.pageAssetFiles[oldRef]; ok && oldFn != fileName && session != nil && session.AssetsDir() != "" {
			_ = os.Remove(filepath.Join(session.AssetsDir(), oldFn))
		}
		delete(u.pageAssetFiles, oldRef)
	}
	u.pageAssets[key] = ref
	u.pageAssetFiles[ref] = fileName
	if elem, ok := u.pageAssetElems[key]; ok {
		u.pageAssetLRU.MoveToFront(elem)
	} else {
		u.pageAssetElems[key] = u.pageAssetLRU.PushFront(key)
	}
	u.evictPageAssetsLocked(session)
}

func (u *LiveUI) evictPageAssetsLocked(session *pluginapi.UISession) {
	if u.pageAssetLRU.Len() <= maxOnDiskPageAssets {
		return
	}
	dir := ""
	if session != nil {
		dir = session.AssetsDir()
	}
	for elem := u.pageAssetLRU.Back(); elem != nil && u.pageAssetLRU.Len() > maxOnDiskPageAssets; {
		prev := elem.Prev()
		k := elem.Value.(pageAssetKey)
		if u.isAssetVisibleLocked(k) {
			elem = prev
			continue
		}
		u.pageAssetLRU.Remove(elem)
		delete(u.pageAssetElems, k)
		if ref, ok := u.pageAssets[k]; ok {
			if fn, hasFn := u.pageAssetFiles[ref]; hasFn && dir != "" {
				_ = os.Remove(filepath.Join(dir, fn))
			}
			delete(u.pageAssetFiles, ref)
			delete(u.pageAssets, k)
		}
		elem = prev
	}
}

func (u *LiveUI) pageAssetRefLocked(pg previewPage) string {
	if pg.Kind == "image" {
		return pg.ImageAsset
	}
	scale := pdfeng.QuantizeRenderScale(u.effectiveZoomLocked())
	mtime, fsize := fileStatFingerprint(pg.SourcePath)
	exactKey := pageAssetKey{
		sourcePath:      pg.SourcePath,
		docGen:          u.docGen,
		pageNum:         pg.PDFPage,
		scale1000:       int(math.Round(scale * 1000)),
		modTimeUnixNano: mtime,
		fileSize:        fsize,
	}
	if ref, ok := u.pageAssets[exactKey]; ok {
		return ref
	}
	bestDist := math.MaxFloat64
	bestRef := ""
	target := int(math.Round(scale * 1000))
	for k, ref := range u.pageAssets {
		if k.docGen != u.docGen || k.sourcePath != pg.SourcePath || k.pageNum != pg.PDFPage ||
			k.modTimeUnixNano != mtime || k.fileSize != fsize {
			continue
		}
		d := math.Abs(float64(k.scale1000 - target))
		if d < bestDist {
			bestDist = d
			bestRef = ref
		}
	}
	return bestRef
}

func (u *LiveUI) clearPageAssetsLocked(session *pluginapi.UISession) {
	if session != nil && session.AssetsDir() != "" {
		dir := session.AssetsDir()
		for _, fn := range u.pageAssetFiles {
			_ = os.Remove(filepath.Join(dir, fn))
		}
	}
	u.pageAssets = make(map[pageAssetKey]string)
	u.pageAssetFiles = make(map[string]string)
	if u.pageAssetLRU != nil {
		u.pageAssetLRU.Init()
	}
	u.pageAssetElems = make(map[pageAssetKey]*list.Element)
	u.previewRenderErr = make(map[pageAssetKey]string)
}

func (u *LiveUI) clearImageAssetsLocked(session *pluginapi.UISession) {
	if session != nil && session.AssetsDir() != "" {
		dir := session.AssetsDir()
		for _, it := range u.imageFiles {
			if it.AssetFile != "" {
				_ = os.Remove(filepath.Join(dir, it.AssetFile))
			}
		}
	}
}
