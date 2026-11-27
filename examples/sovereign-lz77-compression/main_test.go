package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBuildLZ77CompressionReport(t *testing.T) {
	rep, err := BuildLZ77CompressionReport()
	if err != nil {
		t.Fatalf("BuildLZ77CompressionReport failed: %v", err)
	}
	if rep.Platform != "sovereign-lz77-compression" || rep.FlagshipNumber != 101 || rep.PrimitivesCount != 7 {
		t.Fatalf("unexpected flagship metadata: %+v", rep)
	}
	if !rep.OptimalLZSSAndLZW.WindowBoundsVerified || !rep.OptimalLZSSAndLZW.OptimalBeatsGreedyVerified ||
		!rep.OptimalLZSSAndLZW.LZSSLosslessVerified || !rep.OptimalLZSSAndLZW.LZWLosslessVerified ||
		rep.OptimalLZSSAndLZW.LZSSCompressionRatio >= 0.45 || rep.OptimalLZSSAndLZW.OverlappingMatchCount < 1 {
		t.Fatalf("expected DP bit-optimal LZSS & LZW lossless certificates: %+v", rep.OptimalLZSSAndLZW)
	}
	if !rep.BridgeParityVerified || !rep.SAISBWTBlockTransform.ExactLosslessInversionVerified || rep.DistinctSubstringsCount <= 0 {
		t.Fatalf("companion Entropy / BWT / Ukkonen verification failed")
	}
	if !strings.Contains(rep.HeatmapSVG, `role="img"`) || !strings.Contains(rep.SplitPaneHTML, `role="separator"`) || !strings.Contains(rep.ShortcutAttr, `aria-keyshortcuts="Alt+Z"`) {
		t.Fatalf("expected Thermosphere v0.9 heatmap, split pane, and shortcut attributes")
	}
	if !rep.A11yAudit.Passed || !strings.Contains(rep.CSPImportMapHash, "sha256-") {
		t.Fatalf("expected passed A11y audit and sha256 CSP hash")
	}
}

func TestLZ77CompressionHTTPServer(t *testing.T) {
	srv := NewServer()

	reqHealth := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	recHealth := httptest.NewRecorder()
	srv.ServeHTTP(recHealth, reqHealth)
	if recHealth.Code != http.StatusOK || !strings.Contains(recHealth.Body.String(), "sovereign-lz77-compression") {
		t.Fatalf("healthz failed: code=%d body=%s", recHealth.Code, recHealth.Body.String())
	}

	reqDash := httptest.NewRequest(http.MethodGet, "/", nil)
	recDash := httptest.NewRecorder()
	srv.ServeHTTP(recDash, reqDash)
	if recDash.Code != http.StatusOK || !strings.Contains(recDash.Body.String(), "<svg") {
		t.Fatalf("unexpected dashboard response (%d): %s", recDash.Code, recDash.Body.String())
	}

	reqAPI := httptest.NewRequest(http.MethodGet, "/api/lz77/audit", nil)
	recAPI := httptest.NewRecorder()
	srv.ServeHTTP(recAPI, reqAPI)
	if recAPI.Code != http.StatusOK {
		t.Fatalf("expected 200 from /api/lz77/audit, got %d", recAPI.Code)
	}
	var payload LZ77CompressionReport
	if err := json.Unmarshal(recAPI.Body.Bytes(), &payload); err != nil {
		t.Fatalf("failed to decode JSON audit payload: %v", err)
	}
	if payload.Status != "LZ77_OPTIMAL_LZSS_LZW_ENTROPY_BWT_UKKONEN_THERMOSPHERE_VERIFIED" {
		t.Fatalf("unexpected JSON audit status: %s", payload.Status)
	}
}
