package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestCSSShowcaseEndToEnd(t *testing.T) {
	mux, err := buildMux()
	if err != nil {
		t.Fatalf("buildMux failed: %v", err)
	}

	// 1. GET / renders dashboard with skip link, fingerprinted stylesheet, light/dark islands, and responsive table
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET / status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		`class="raw-skip-link"`,
		`name="text-scale" content="scale"`,
		`class="raw-card raw-theme-light"`,
		`class="raw-card raw-theme-dark"`,
		`class="raw-table-wrapper"`,
		`dir="rtl"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("GET / missing %q", want)
		}
	}

	// 2. POST /validate with invalid input renders server-side aria-invalid="true" and visible error message
	form := url.Values{"service_name": {"ab"}}
	postReq := httptest.NewRequest(http.MethodPost, "/validate", strings.NewReader(form.Encode()))
	postReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	postRec := httptest.NewRecorder()
	mux.ServeHTTP(postRec, postReq)
	if postRec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("POST /validate invalid status = %d, want 422", postRec.Code)
	}
	if !strings.Contains(postRec.Body.String(), `aria-invalid="true"`) || !strings.Contains(postRec.Body.String(), "Service name must be at least 3 characters.") {
		t.Fatalf("POST /validate did not render accessible error state:\n%s", postRec.Body.String())
	}

	// 3. GET /coexistence renders scoped coexistence page
	coReq := httptest.NewRequest(http.MethodGet, "/coexistence", nil)
	coRec := httptest.NewRecorder()
	mux.ServeHTTP(coRec, coReq)
	if coRec.Code != http.StatusOK || !strings.Contains(coRec.Body.String(), `data-raw-coexist="scoped"`) {
		t.Fatalf("GET /coexistence failed: status=%d", coRec.Code)
	}

	// 4. GET /assets/rawgo.css serves bundled stylesheet with brand override
	cssReq := httptest.NewRequest(http.MethodGet, "/assets/rawgo.css", nil)
	cssRec := httptest.NewRecorder()
	mux.ServeHTTP(cssRec, cssReq)
	if cssRec.Code != http.StatusOK || !strings.Contains(cssRec.Body.String(), `[data-brand="teal"]`) {
		t.Fatalf("GET /assets/rawgo.css missing brand theme override: status=%d", cssRec.Code)
	}

	// 5. GET /api/stats returns JSON stats and contrast audit count
	statsReq := httptest.NewRequest(http.MethodGet, "/api/stats", nil)
	statsRec := httptest.NewRecorder()
	mux.ServeHTTP(statsRec, statsReq)
	if statsRec.Code != http.StatusOK {
		t.Fatalf("GET /api/stats status = %d", statsRec.Code)
	}
	var payload map[string]any
	if err := json.Unmarshal(statsRec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("failed to decode /api/stats JSON: %v", err)
	}
	if payload["version"] != "v0.1.0" {
		t.Fatalf("unexpected version in /api/stats: %v", payload["version"])
	}
}
