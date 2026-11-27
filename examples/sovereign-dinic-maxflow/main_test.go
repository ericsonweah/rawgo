package main

import (
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBuildDinicMaxFlowReport(t *testing.T) {
	rep, err := BuildDinicMaxFlowReport()
	if err != nil {
		t.Fatalf("BuildDinicMaxFlowReport failed: %v", err)
	}
	if rep.Platform != "sovereign-dinic-maxflow" || rep.FlagshipNumber != 103 || rep.PrimitivesCount != 7 {
		t.Fatalf("unexpected flagship metadata: %+v", rep)
	}
	if !rep.DinicBlockingMaxFlow.FlowConservationVerified || !rep.DinicBlockingMaxFlow.CapacityBoundsVerified || !rep.DinicBlockingMaxFlow.MaxFlowMinCutStrongDualityVerified || math.Abs(rep.DinicBlockingMaxFlow.MaxFlowValue-23.0) > 1e-9 {
		t.Fatalf("Dinic blocking-flow certificates failed: %+v", rep.DinicBlockingMaxFlow)
	}
	if rep.DinicBlockingMaxFlow.KonigBipartite == nil || !rep.DinicBlockingMaxFlow.KonigBipartite.KonigDualityVerified || !rep.DinicBlockingMaxFlow.KonigBipartite.AllEdgesCoveredVerified {
		t.Fatalf("König bipartite duality failed: %+v", rep.DinicBlockingMaxFlow.KonigBipartite)
	}
	if !rep.GraphBridgeExactMatch {
		t.Fatalf("expected graph.ComputeGraphMaxFlowDinic companion bridge exact parity")
	}
	if !rep.PushRelabelCrossVerifier.MaxFlowMinCutDualityValid || float64(rep.PushRelabelCrossVerifier.MinCutCapacity) != rep.DinicBlockingMaxFlow.MaxFlowValue {
		t.Fatalf("Push-Relabel cross-verifier mismatch: %+v", rep.PushRelabelCrossVerifier)
	}
	if !rep.StoerWagnerUndirectedCut.PhaseCountVerified || rep.StoerWagnerUndirectedCut.GlobalMinCutWeight <= 0 {
		t.Fatalf("Stoer-Wagner undirected cut failed: %+v", rep.StoerWagnerUndirectedCut)
	}
	if !strings.Contains(rep.HeatmapSVG, `role="img"`) || !strings.Contains(rep.SplitPaneHTML, `role="separator"`) || !strings.Contains(rep.ShortcutAttr, `aria-keyshortcuts="Alt+D"`) {
		t.Fatalf("expected Thermosphere v0.9 heatmap, split pane, and Alt+D shortcut attributes")
	}
	if !rep.A11yAudit.Passed || !strings.Contains(rep.CSPImportMapHash, "sha256-") {
		t.Fatalf("expected passed A11y audit and sha256 CSP hash")
	}
}

func TestDinicMaxFlowHTTPServer(t *testing.T) {
	srv := NewServer()

	reqHealth := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	recHealth := httptest.NewRecorder()
	srv.ServeHTTP(recHealth, reqHealth)
	if recHealth.Code != http.StatusOK || !strings.Contains(recHealth.Body.String(), "sovereign-dinic-maxflow") {
		t.Fatalf("healthz failed: code=%d body=%s", recHealth.Code, recHealth.Body.String())
	}

	reqDash := httptest.NewRequest(http.MethodGet, "/", nil)
	recDash := httptest.NewRecorder()
	srv.ServeHTTP(recDash, reqDash)
	if recDash.Code != http.StatusOK || !strings.Contains(recDash.Body.String(), "<svg") {
		t.Fatalf("unexpected dashboard response (%d): %s", recDash.Code, recDash.Body.String())
	}

	reqAPI := httptest.NewRequest(http.MethodGet, "/api/dinic/audit", nil)
	recAPI := httptest.NewRecorder()
	srv.ServeHTTP(recAPI, reqAPI)
	if recAPI.Code != http.StatusOK {
		t.Fatalf("expected 200 from /api/dinic/audit, got %d", recAPI.Code)
	}
	var payload DinicMaxFlowReport
	if err := json.Unmarshal(recAPI.Body.Bytes(), &payload); err != nil {
		t.Fatalf("failed to decode JSON audit payload: %v", err)
	}
	if payload.Status != "DINIC_BLOCKING_FLOW_KONIG_GRAPH_PUSHRELABEL_STOERWAGNER_THERMOSPHERE_VERIFIED" {
		t.Fatalf("unexpected JSON audit status: %s", payload.Status)
	}
}
