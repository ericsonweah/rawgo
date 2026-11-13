package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/pdf"
)

func TestPDFShowcaseEndpoints(t *testing.T) {
	h := newHandler()

	req := httptest.NewRequest(http.MethodGet, "/invoice.pdf?id=INV-900&customer=GlobalCorp", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/pdf" {
		t.Fatalf("expected application/pdf, got %q", ct)
	}
	insp, err := pdf.InspectPDF(rec.Body.Bytes())
	if err != nil {
		t.Fatalf("InspectPDF failed: %v", err)
	}
	joined := strings.Join(insp.TextSnippets, " ")
	if !strings.Contains(joined, "INV-900") || !strings.Contains(joined, "GlobalCorp") {
		t.Fatalf("expected INV-900 and GlobalCorp in PDF text, got %q", joined)
	}

	req2 := httptest.NewRequest(http.MethodGet, "/inspect", nil)
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK || !strings.Contains(rec2.Body.String(), `"version":"1.7"`) {
		t.Fatalf("unexpected /inspect response: %d %s", rec2.Code, rec2.Body.String())
	}
}
