package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/seiortech/mtools-plugin-pdf/internal/pdf"
	"github.com/seiortech/mtools-sdk/pluginapi"
)

func TestPDFSurfacesValidation(t *testing.T) {
	sRaw, err := os.ReadFile("surfaces.json")
	if err != nil {
		t.Fatalf("read surfaces.json: %v", err)
	}
	m := pluginapi.Manifest{
		Schema:       1,
		ID:           "com.mtools.pdf",
		Name:         "PDF Utility",
		Version:      pluginVersion,
		Platform:     "darwin-arm64",
		Publisher:    pluginapi.Publisher{Name: "mtools Team", PublicKey: "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="},
		Capabilities: []pluginapi.Capability{pluginapi.Process, pluginapi.FilesRead, pluginapi.FilesWrite, pluginapi.UILive},
		Entry:        pluginapi.Entry{Kind: "sidecar", Path: "bin/tool", Protocol: pluginapi.Protocol},
		Tools:        []pluginapi.Tool{{ID: "pdf", Name: "PDF Utility", Description: "PDF tools", Category: "Document"}},
		Files:        map[string]pluginapi.FileInfo{"bin/tool": {SHA256: strings.Repeat("a", 64), Size: 10, Executable: true}},
	}
	if err := m.Validate(); err != nil {
		t.Fatalf("manifest validate: %v", err)
	}
	doc, err := pluginapi.DecodeSurfaces(sRaw, m)
	if err != nil {
		t.Fatalf("DecodeSurfaces: %v", err)
	}
	if len(doc.Tools) != 1 || len(doc.Tools[0].Modes) != 6 {
		t.Fatalf("expected 1 tool with 6 modes, got %+v", doc.Tools)
	}
	if doc.Tools[0].Live == nil || !doc.Tools[0].Live.FullBleed {
		t.Fatalf("expected full_bleed=true on pdf Live UI surface, got %+v", doc.Tools[0].Live)
	}
}

func TestVersionMatchesManifest(t *testing.T) {
	data, err := os.ReadFile("manifest.json")
	if err != nil {
		t.Fatalf("read manifest.json: %v", err)
	}
	var m pluginapi.Manifest
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("unmarshal manifest.json: %v", err)
	}
	if _, err := pluginapi.CompareVersions(m.Version, m.Version); err != nil {
		t.Fatalf("manifest version %q invalid: %v", m.Version, err)
	}
	if m.Version != pluginVersion {
		t.Fatalf("pluginVersion = %q, want manifest.json version %q", pluginVersion, m.Version)
	}
}

func TestPDFServerInspectAndRunImagesAndSign(t *testing.T) {
	dir := t.TempDir()
	imgPath := filepath.Join(dir, "sig.png")
	img := image.NewNRGBA(image.Rect(0, 0, 20, 10))
	for y := 0; y < 10; y++ {
		for x := 0; x < 20; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: 10, G: 20, B: 30, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(imgPath, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}

	srv := &pdfServer{}
	outPDF := filepath.Join(dir, "out.pdf")
	runRes, err := srv.Run(t.Context(), pluginapi.RunParams{
		Tool:   "pdf",
		Action: "images",
		JobID:  "job-img-1",
		Inputs: map[string][]string{
			"image_files": {imgPath},
			"output_file": {outPDF},
		},
	}, func(pluginapi.Progress) error { return nil })
	if err != nil {
		t.Fatalf("Run images failed: %v", err)
	}
	if len(runRes.Outputs) != 1 || runRes.Outputs[0] != outPDF {
		t.Fatalf("unexpected outputs: %+v", runRes.Outputs)
	}

	inspectRes, err := srv.Inspect(t.Context(), pluginapi.InspectParams{
		Tool:   "pdf",
		Inputs: map[string][]string{"sign_file": {outPDF}},
	})
	if err != nil {
		t.Fatalf("Inspect failed: %v", err)
	}
	if inspectRes.Fields["sign_file"].Info != "1 pages" {
		t.Fatalf("expected 1 pages, got %+v", inspectRes.Fields["sign_file"])
	}

	b64 := base64.StdEncoding.EncodeToString(buf.Bytes())
	placementsJSON := `[{"id":"s1","page":1,"x":10,"y":10,"width":40,"height":20,"base64_png":"` + b64 + `"},{"id":"s2","page":1,"x":60,"y":10,"width":40,"height":20,"base64_png":"` + b64 + `"}]`
	signedPDF := filepath.Join(dir, "signed.pdf")
	signRes, err := srv.Run(t.Context(), pluginapi.RunParams{
		Tool:   "pdf",
		Action: "sign",
		JobID:  "job-sign-1",
		Inputs: map[string][]string{
			"sign_file":   {outPDF},
			"output_file": {signedPDF},
			"placements":  {placementsJSON},
		},
	}, func(pluginapi.Progress) error { return nil })
	if err != nil {
		t.Fatalf("Run sign failed: %v", err)
	}
	if len(signRes.Outputs) != 1 || signRes.Outputs[0] != signedPDF {
		t.Fatalf("unexpected sign outputs: %+v", signRes.Outputs)
	}
	if _, err := pdf.GetPageCount(t.Context(), signedPDF); err != nil {
		t.Fatalf("signed PDF unreadable: %v", err)
	}
}
