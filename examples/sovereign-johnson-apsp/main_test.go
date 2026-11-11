package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBuildJohnsonAPSPReport(t *testing.T) {
	rep, err := BuildJohnsonAPSPReport()
	if err != nil {
		t.Fatalf("BuildJohnsonAPSPReport failed: %v", err)
	}
	if rep.Platform != "sovereign-johnson-apsp" || rep.FlagshipNumber != 107 || rep.PrimitivesCount != 7 {
		t.Fatalf("unexpected flagship metadata: %+v", rep)
	}
	if rep.SparseNegativeAPSP.HasNegativeCycle || !rep.SparseNegativeAPSP.ReducedCostsNonNegativeVerified || !rep.SparseNegativeAPSP.BellmanOptimalityVerified || !rep.SparseNegativeAPSP.FloydWarshallMatchVerified || !rep.SparseNegativeAPSP.KarpSignConsistencyVerified {
		t.Fatalf("Johnson APSP certificates failed: %+v", rep.SparseNegativeAPSP)
	}
	if !rep.ArbitrageCycleAudit.HasNegativeCycle || !rep.ArbitrageCycleAudit.NegativeCycleWitnessVerified || rep.ArbitrageCycleAudit.NegativeCycleWeight >= 0 {
		t.Fatalf("FX arbitrage negative-cycle witness failed: %+v", rep.ArbitrageCycleAudit)
	}
	if !rep.GraphBridgeExactMatch {
		t.Fatalf("expected graph.ComputeJohnsonAPSP bridge exact match")
	}
	if !rep.TarjanSCCCondensation.GabowSCCEquivalenceVerified || !rep.DinicSettlementFlow.MaxFlowMinCutStrongDualityVerified {
		t.Fatalf("Tarjan SCC or Dinic settlement failed")
	}
	if !strings.Contains(rep.HeatmapSVG, `role="img"`) || !strings.Contains(rep.SplitPaneHTML, `role="separator"`) || !strings.Contains(rep.ShortcutAttr, `aria-keyshortcuts="Alt+J"`) {
		t.Fatalf("expected Thermosphere v0.9 heatmap, split pane, and Alt+J shortcut attributes")
	}
	if !rep.A11yAudit.Passed || !strings.Contains(rep.CSPImportMapHash, "sha256-") {
		t.Fatalf("expected passed A11y audit and sha256 CSP hash")
	}
}

func TestJohnsonAPSPHTTPServer(t *testing.T) {
	srv := NewServer()

	reqHealth := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	recHealth := httptest.NewRecorder()
	srv.ServeHTTP(recHealth, reqHealth)
	if recHealth.Code != http.StatusOK || !strings.Contains(recHealth.Body.String(), "sovereign-johnson-apsp") {
		t.Fatalf("healthz failed: code=%d body=%s", recHealth.Code, recHealth.Body.String())
	}

	reqDash := httptest.NewRequest(http.MethodGet, "/", nil)
	recDash := httptest.NewRecorder()
	srv.ServeHTTP(recDash, reqDash)
	if recDash.Code != http.StatusOK || !strings.Contains(recDash.Body.String(), "<svg") {
		t.Fatalf("unexpected dashboard response (%d): %s", recDash.Code, recDash.Body.String())
	}

	reqAPI := httptest.NewRequest(http.MethodGet, "/api/johnson/audit", nil)
	recAPI := httptest.NewRecorder()
	srv.ServeHTTP(recAPI, reqAPI)
	if recAPI.Code != http.StatusOK {
		t.Fatalf("expected 200 from /api/johnson/audit, got %d", recAPI.Code)
	}
	var payload JohnsonAPSPReport
	if err := json.Unmarshal(recAPI.Body.Bytes(), &payload); err != nil {
		t.Fatalf("failed to decode JSON audit payload: %v", err)
	}
	if payload.Status != "JOHNSON_APSP_KARP_MEAN_CYCLE_GRAPH_TARJAN_DINIC_THERMOSPHERE_VERIFIED" {
		t.Fatalf("unexpected JSON audit status: %s", payload.Status)
	}
}
