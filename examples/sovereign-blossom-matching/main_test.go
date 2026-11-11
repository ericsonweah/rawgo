package main

import (
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBuildBlossomMatchingReport(t *testing.T) {
	rep, err := BuildBlossomMatchingReport()
	if err != nil {
		t.Fatalf("BuildBlossomMatchingReport failed: %v", err)
	}
	if rep.Platform != "sovereign-blossom-matching" || rep.FlagshipNumber != 95 || rep.PrimitivesCount != 7 {
		t.Fatalf("unexpected flagship metadata: %+v", rep)
	}
	if !rep.EdmondsWeightedMatching.ValidMatchingVerified || !rep.EdmondsWeightedMatching.TutteBergeVerified || !rep.EdmondsWeightedMatching.DualFeasibilityVerified || !rep.EdmondsWeightedMatching.StrongDualityVerified {
		t.Fatalf("expected Edmonds Blossom Tutte-Berge & LP strong-duality certificates: %+v", rep.EdmondsWeightedMatching)
	}
	if math.Abs(rep.EdmondsWeightedMatching.DualityGap) > 1e-8 || !rep.BridgeStrongDualityOK {
		t.Fatalf("expected zero Edmonds LP duality gap and companion parity: %+v", rep)
	}
	if !rep.OrganCourierMinCostFlow.ComplementarySlacknessVerified || !rep.NetworkCutKargerStein.StoerWagnerMatchVerified {
		t.Fatalf("MinCostFlow / Karger-Stein verification failed")
	}
	if !strings.Contains(rep.HeatmapSVG, `role="img"`) || !strings.Contains(rep.SplitPaneHTML, `role="separator"`) || !strings.Contains(rep.ShortcutAttr, `aria-keyshortcuts="Alt+B"`) {
		t.Fatalf("expected Thermosphere v0.9 heatmap, split pane, and shortcut attributes")
	}
	if !rep.A11yAudit.Passed || !strings.Contains(rep.CSPImportMapHash, "sha256-") {
		t.Fatalf("expected passed A11y audit and sha256 CSP hash")
	}
}

func TestBlossomMatchingHTTPServer(t *testing.T) {
	srv := NewServer()

	reqHealth := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	recHealth := httptest.NewRecorder()
	srv.ServeHTTP(recHealth, reqHealth)
	if recHealth.Code != http.StatusOK || !strings.Contains(recHealth.Body.String(), "sovereign-blossom-matching") {
		t.Fatalf("healthz failed: code=%d body=%s", recHealth.Code, recHealth.Body.String())
	}

	reqDash := httptest.NewRequest(http.MethodGet, "/", nil)
	recDash := httptest.NewRecorder()
	srv.ServeHTTP(recDash, reqDash)
	if recDash.Code != http.StatusOK || !strings.Contains(recDash.Body.String(), "<svg") {
		t.Fatalf("unexpected dashboard response (%d): %s", recDash.Code, recDash.Body.String())
	}

	reqAPI := httptest.NewRequest(http.MethodGet, "/api/blossom/audit", nil)
	recAPI := httptest.NewRecorder()
	srv.ServeHTTP(recAPI, reqAPI)
	if recAPI.Code != http.StatusOK {
		t.Fatalf("expected 200 from /api/blossom/audit, got %d", recAPI.Code)
	}
	var payload BlossomMatchingReport
	if err := json.Unmarshal(recAPI.Body.Bytes(), &payload); err != nil {
		t.Fatalf("failed to decode JSON audit payload: %v", err)
	}
	if payload.Status != "BLOSSOM_EDMONDS_GALLAI_MINCOSTFLOW_KARGER_THERMOSPHERE_VERIFIED" {
		t.Fatalf("unexpected JSON audit status: %s", payload.Status)
	}
}
