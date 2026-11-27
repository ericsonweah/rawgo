package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/search"
)

func TestStandaloneSearchShowcase_EndToEnd(t *testing.T) {
	h, eng, err := NewShowcaseHandler(t.TempDir())
	if err != nil {
		t.Fatalf("NewShowcaseHandler: %v", err)
	}
	defer eng.Close()

	// 1. Server-rendered HTML search with `<mark>` highlighting
	htmlRec := httptest.NewRecorder()
	h.ServeHTTP(htmlRec, httptest.NewRequest(http.MethodGet, "/?q=passkeys", nil))
	if htmlRec.Code != http.StatusOK || !strings.Contains(htmlRec.Body.String(), "<mark>Passkeys</mark>") {
		t.Fatalf("GET /?q=passkeys status=%d body=%s", htmlRec.Code, htmlRec.Body.String())
	}

	// 2. Index custom document with embedded XSS tag and verify safe JSON API search
	postRec := httptest.NewRecorder()
	h.ServeHTTP(postRec, httptest.NewRequest(http.MethodPost, "/api/documents", bytes.NewBufferString(`{
		"id": "doc-custom",
		"fields": {"title": "Custom Runbook", "body": "Mitigate <img src=x onerror=alert(1)> latency spikes."},
		"facets": {"domain": ["sre"]}
	}`)))
	if postRec.Code != http.StatusCreated {
		t.Fatalf("POST /api/documents status=%d body=%s", postRec.Code, postRec.Body.String())
	}

	apiRec := httptest.NewRecorder()
	h.ServeHTTP(apiRec, httptest.NewRequest(http.MethodGet, "/api/search?q=latency", nil))
	if apiRec.Code != http.StatusOK {
		t.Fatalf("GET /api/search status=%d", apiRec.Code)
	}
	var res search.SearchResult
	if err := json.Unmarshal(apiRec.Body.Bytes(), &res); err != nil {
		t.Fatalf("decode JSON: %v", err)
	}
	if res.Total != 1 || res.Hits[0].ID != "doc-custom" {
		t.Fatalf("unexpected search result: %+v", res)
	}
	if strings.Contains(res.Hits[0].Highlights["body"], "<img") {
		t.Fatalf("unescaped <img in highlight: %s", res.Hits[0].Highlights["body"])
	}
}
