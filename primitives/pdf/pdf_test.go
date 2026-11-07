package pdf

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"strings"
	"testing"
)

func TestPDFDocumentRenderAndInspect(t *testing.T) {
	doc := NewDocument(Options{
		Title:           "RawGo Executive Report",
		Author:          "RawGo Engine",
		Subject:         "Q4 Performance & Compliance",
		HeaderText:      "CONFIDENTIAL — RAWGO INTERNAL",
		FooterText:      "RawGo Financial Systems",
		PageSize:        PageA4,
		Margin:          48,
		CompressStreams: true,
	})

	doc.AddHeading("1. Executive Overview", 1)
	doc.AddParagraph("RawGo generates standard-compliant ISO 32000-1 PDF 1.7 documents with zero external dependencies, deterministic SHA-256 trailers, and FlateDecode stream compression.")
	doc.AddHorizontalRule()
	doc.AddHeading("2. Quarterly Metrics", 2)
	doc.AddTable(
		[]string{"Metric", "Q3", "Q4", "Delta"},
		[][]string{
			{"Throughput (req/s)", "48,200", "64,900", "+34.6%"},
			{"P99 Latency (ms)", "4.2", "2.8", "-33.3%"},
			{"Zero-Dep Primitives", "63", "68", "+5"},
		},
	)

	// Generate an in-memory PNG image and embed it
	img := image.NewRGBA(image.Rect(0, 0, 32, 16))
	for y := 0; y < 16; y++ {
		for x := 0; x < 32; x++ {
			img.Set(x, y, color.RGBA{R: 30, G: 110, B: 220, A: 255})
		}
	}
	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, img); err != nil {
		t.Fatalf("png encode failed: %v", err)
	}
	if err := doc.AddImageBytes(pngBuf.Bytes(), 96, 48); err != nil {
		t.Fatalf("AddImageBytes failed: %v", err)
	}

	res, err := doc.Render()
	if err != nil {
		t.Fatalf("Render failed: %v", err)
	}
	if res.PageCount != 1 {
		t.Fatalf("expected 1 page, got %d", res.PageCount)
	}
	if len(res.SHA256) != 64 {
		t.Fatalf("expected 64-char SHA256, got %q", res.SHA256)
	}

	insp, err := InspectPDF(res.Bytes)
	if err != nil {
		t.Fatalf("InspectPDF failed: %v", err)
	}
	if insp.Version != "1.7" || !insp.HasXref || !insp.HasEOF || insp.PageCount != 1 {
		t.Fatalf("unexpected inspection result: %+v", insp)
	}

	joined := strings.Join(insp.TextSnippets, " | ")
	for _, want := range []string{"RawGo Executive Report", "1. Executive Overview", "Throughput", "Page 1 of 1"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("expected snippet %q in extracted PDF text %q", want, joined)
		}
	}
}

func TestPDFMultiPageOverflowAndEscaping(t *testing.T) {
	doc := NewDocument(Options{
		Title:           "Multi-Page Report (2026)",
		PageSize:        PageLetter,
		CompressStreams: false,
	})
	for i := 0; i < 45; i++ {
		doc.AddHeading("Section (Alpha) \\ Beta", 3)
		doc.AddParagraph("Line with special parens (hello) and backslash \\ and non-ASCII café.")
	}
	res, err := doc.Render()
	if err != nil {
		t.Fatalf("Render failed: %v", err)
	}
	if res.PageCount < 2 {
		t.Fatalf("expected multi-page document (>=2 pages), got %d", res.PageCount)
	}
	insp, err := InspectPDF(res.Bytes)
	if err != nil {
		t.Fatalf("InspectPDF failed: %v", err)
	}
	if insp.PageCount != res.PageCount {
		t.Fatalf("mismatch page count: %d vs %d", insp.PageCount, res.PageCount)
	}
}

func TestPDFRejectsInvalidInputs(t *testing.T) {
	doc := NewDocument(Options{})
	if err := doc.AddImageBytes([]byte("not-an-image"), 100, 100); err != ErrInvalidImage {
		t.Fatalf("expected ErrInvalidImage, got %v", err)
	}
	if _, err := InspectPDF([]byte("NOT A PDF")); err != ErrInvalidPDF {
		t.Fatalf("expected ErrInvalidPDF, got %v", err)
	}
}
