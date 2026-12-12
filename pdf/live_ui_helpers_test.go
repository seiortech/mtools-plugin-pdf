package pdf

import (
	"bufio"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"

	pdfeng "github.com/seiortech/mtools-plugin-pdf/internal/pdf"
	"github.com/seiortech/mtools-sdk/pluginapi"
)

func createSamplePNG(t *testing.T, path string, col color.RGBA) {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 80, 100))
	for y := 0; y < 100; y++ {
		for x := 0; x < 80; x++ {
			img.Set(x, y, col)
		}
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		t.Fatal(err)
	}
}

func createSamplePDF(t *testing.T, dir, name string, pages int) string {
	t.Helper()
	var imgs []string
	for i := 0; i < pages; i++ {
		p := filepath.Join(dir, name+"_"+string(rune('a'+i))+".png")
		createSamplePNG(t, p, color.RGBA{R: 74, G: 93, B: 69, A: 255})
		imgs = append(imgs, p)
	}
	out := filepath.Join(dir, name+".pdf")
	if err := pdfeng.ImagesToPDF(context.Background(), imgs, out); err != nil {
		t.Fatalf("ImagesToPDF %s: %v", name, err)
	}
	return out
}
func findUINodeByID(node pluginapi.UINode, id string) (pluginapi.UINode, bool) {
	if node.ID == id {
		return node, true
	}
	for _, ch := range node.Children {
		if found, ok := findUINodeByID(ch, id); ok {
			return found, true
		}
	}
	return pluginapi.UINode{}, false
}
func countNodes(n pluginapi.UINode) int {
	total := 1
	for _, ch := range n.Children {
		total += countNodes(ch)
	}
	return total
}

type fakeLargePDFRenderer struct {
	pages       int
	posterPage  int
	allCalls    atomic.Int32
	dimCalls    atomic.Int32
	renderCalls atomic.Int32
}

func (f *fakeLargePDFRenderer) PageCount(context.Context, string) (int, error) {
	return f.pages, nil
}

func (f *fakeLargePDFRenderer) PageDimensions(context.Context, string, int) (float64, float64, error) {
	f.dimCalls.Add(1)
	return 595, 842, nil
}

func (f *fakeLargePDFRenderer) AllPageDimensions(context.Context, string) ([]pdfeng.PageDim, error) {
	f.allCalls.Add(1)
	out := make([]pdfeng.PageDim, f.pages)
	for i := range out {
		if i+1 == f.posterPage {
			out[i] = pdfeng.PageDim{Width: 3000, Height: 4000}
		} else {
			out[i] = pdfeng.PageDim{Width: 595, Height: 842}
		}
	}
	return out, nil
}

func (f *fakeLargePDFRenderer) RenderPage(_ context.Context, _ string, pageNum int, _ float64) (image.Image, error) {
	f.renderCalls.Add(1)
	img := image.NewRGBA(image.Rect(0, 0, 40, 60))
	c := color.RGBA{R: uint8(pageNum % 255), G: 100, B: 80, A: 255}
	for y := 0; y < 60; y++ {
		for x := 0; x < 40; x++ {
			img.SetRGBA(x, y, c)
		}
	}
	return img, nil
}

type liveHarness struct {
	t         *testing.T
	inWrite   *io.PipeWriter
	done      chan error
	mu        sync.Mutex
	trees     []pluginapi.UITree
	closed    bool
	drainDone chan struct{}
}

func startPDFHarness(t *testing.T, assetsDir string, live *LiveUI) *liveHarness {
	t.Helper()
	t.Setenv("MTOOLS_UI_ASSETS", assetsDir)
	inRead, inWrite := io.Pipe()
	outRead, outWrite := io.Pipe()
	id := pluginapi.InitializeResult{Protocol: pluginapi.Protocol, PluginID: "com.mtools.pdf", Version: "0.2.2"}

	done := make(chan error, 1)
	go func() {
		done <- pluginapi.ServeLive(context.Background(), inRead, outWrite, id, nil, live)
		_ = outWrite.Close()
	}()

	h := &liveHarness{
		t:         t,
		inWrite:   inWrite,
		done:      done,
		drainDone: make(chan struct{}),
	}

	send := func(m pluginapi.Message) {
		t.Helper()
		if err := pluginapi.WriteMessage(inWrite, m); err != nil {
			t.Fatalf("WriteMessage: %v", err)
		}
	}
	reader := bufio.NewReader(outRead)
	recv := func() pluginapi.Message {
		t.Helper()
		m, err := pluginapi.ReadMessage(reader)
		if err != nil {
			t.Fatalf("ReadMessage: %v", err)
		}
		return m
	}

	initRaw, _ := json.Marshal(id)
	send(pluginapi.Message{JSONRPC: "2.0", ID: 1, Method: pluginapi.MethodInitialize, Params: initRaw})
	if r := recv(); r.Error != nil {
		t.Fatalf("init error: %+v", r.Error)
	}
	openRaw, _ := json.Marshal(pluginapi.UIOpenParams{
		Tool:     "pdf",
		Viewport: pluginapi.UIViewport{Width: 1200, Height: 800},
		Settings: map[string]string{"output_dir": t.TempDir()},
	})
	send(pluginapi.Message{JSONRPC: "2.0", ID: 2, Method: pluginapi.MethodUIOpen, Params: openRaw})
	r2 := recv()
	if r2.Error != nil {
		t.Fatalf("open error: %+v", r2.Error)
	}
	tr, err := pluginapi.DecodeTree(r2.Result)
	if err != nil {
		t.Fatalf("DecodeTree: %v", err)
	}
	h.trees = append(h.trees, tr)

	go func() {
		defer close(h.drainDone)
		for {
			m, err := pluginapi.ReadMessage(reader)
			if err != nil {
				return
			}
			if m.Method == pluginapi.MethodUITree {
				if tr, err := pluginapi.DecodeTree(m.Params); err == nil {
					h.mu.Lock()
					h.trees = append(h.trees, tr)
					h.mu.Unlock()
				}
			}
		}
	}()
	return h
}

func (h *liveHarness) sendEvent(ev pluginapi.UIEvent) {
	h.t.Helper()
	raw, _ := json.Marshal(ev)
	if err := pluginapi.WriteMessage(h.inWrite, pluginapi.Message{
		JSONRPC: "2.0", Method: pluginapi.MethodUIEvent, Params: raw,
	}); err != nil {
		h.t.Fatalf("sendEvent: %v", err)
	}
}

func (h *liveHarness) close() {
	if h.closed {
		return
	}
	h.closed = true
	raw, _ := json.Marshal(pluginapi.UICloseParams{Tool: "pdf"})
	_ = pluginapi.WriteMessage(h.inWrite, pluginapi.Message{
		JSONRPC: "2.0", Method: pluginapi.MethodUIClose, Params: raw,
	})
	_ = h.inWrite.Close()
	if err := <-h.done; err != nil {
		h.t.Fatalf("ServeLive exit error: %v", err)
	}
	<-h.drainDone
}
