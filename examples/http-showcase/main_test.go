package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestShowcaseEndToEnd(t *testing.T) {
	if err := runShowcase(); err != nil {
		t.Fatalf("runShowcase failed: %v", err)
	}

	srv, err := BuildShowcaseServer()
	if err != nil {
		t.Fatalf("BuildShowcaseServer: %v", err)
	}

	// Test HTML rendering with safe escaping
	recHTML := httptest.NewRecorder()
	srv.ServeHTTP(recHTML, httptest.NewRequest(http.MethodGet, "/pages/welcome", nil))
	if recHTML.Code != http.StatusOK || !strings.Contains(recHTML.Body.String(), "&lt;script&gt;blocked&lt;/script&gt;") {
		t.Fatalf("unexpected HTML response: %d %q", recHTML.Code, recHTML.Body.String())
	}

	// Test native http.Handler interoperability via MountStrip
	recLegacy := httptest.NewRecorder()
	srv.ServeHTTP(recLegacy, httptest.NewRequest(http.MethodGet, "/legacy/status", nil))
	if recLegacy.Code != http.StatusOK || recLegacy.Body.String() != "legacy-stdlib-handler-ok" {
		t.Fatalf("unexpected legacy handler response: %d %q", recLegacy.Code, recLegacy.Body.String())
	}

	// Test download workflow
	recDL := httptest.NewRecorder()
	srv.ServeHTTP(recDL, httptest.NewRequest(http.MethodGet, "/files/download", nil))
	if recDL.Code != http.StatusOK || !strings.Contains(recDL.Header().Get("Content-Disposition"), "report-2026.txt") {
		t.Fatalf("unexpected download response: %d %+v", recDL.Code, recDL.Header())
	}

	// Test SSE workflow
	recSSE := httptest.NewRecorder()
	srv.ServeHTTP(recSSE, httptest.NewRequest(http.MethodGet, "/events/stream", nil))
	body, _ := io.ReadAll(recSSE.Body)
	if !strings.Contains(string(body), "event: notification") {
		t.Fatalf("unexpected SSE body: %q", string(body))
	}
}
