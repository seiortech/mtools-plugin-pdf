package pdf

import (
	"context"
	"testing"

	"github.com/seiortech/mtools-sdk/bindiscover"
)

type fakePDFDiscoverer struct {
	gotSpec bindiscover.Spec
	cands   []bindiscover.Candidate
}

func (f *fakePDFDiscoverer) Discover(_ context.Context, spec bindiscover.Spec) []bindiscover.Candidate {
	f.gotSpec = spec
	return f.cands
}

func TestDiscoverSofficeAndPdftoppmWith(t *testing.T) {
	fd := &fakePDFDiscoverer{
		cands: []bindiscover.Candidate{
			{Path: "/Applications/LibreOffice.app/Contents/MacOS/soffice", Source: bindiscover.SourceSystem, Version: "24.8.1"},
		},
	}
	cands := DiscoverSofficeWith(context.Background(), fd, "~/bin/soffice", "/shared", "/data", true)
	if len(cands) != 1 || cands[0].Version != "24.8.1" {
		t.Fatalf("unexpected soffice candidates: %+v", cands)
	}
	if len(fd.gotSpec.Names) != 2 || fd.gotSpec.Names[0] != "soffice" || fd.gotSpec.Names[1] != "libreoffice" {
		t.Fatalf("expected Names=[soffice libreoffice], got %v", fd.gotSpec.Names)
	}

	fd2 := &fakePDFDiscoverer{
		cands: []bindiscover.Candidate{
			{Path: "/opt/homebrew/bin/pdftoppm", Source: bindiscover.SourceHomebrew, Version: "24.08"},
		},
	}
	ppm := DiscoverPdftoppmWith(context.Background(), fd2, "/shared", "/data", true)
	if len(ppm) != 1 || ppm[0].Version != "24.08" {
		t.Fatalf("unexpected pdftoppm candidates: %+v", ppm)
	}
	if len(fd2.gotSpec.Names) != 1 || fd2.gotSpec.Names[0] != "pdftoppm" {
		t.Fatalf("expected Names=[pdftoppm], got %v", fd2.gotSpec.Names)
	}
}
