package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBuildStoerWagnerMinCutReport(t *testing.T) {
	rep, err := BuildStoerWagnerMinCutReport()
	if err != nil {
		t.Fatalf("BuildStoerWagnerMinCutReport error: %v", err)
	}
	if rep.Platform != "sovereign-stoerwagner-mincut" {
		t.Fatalf("unexpected platform: %s", rep.Platform)
	}
	if rep.PrimitivesCount != 7 {
		t.Fatalf("expected 7 primitives, got %d", rep.PrimitivesCount)
	}

	// 1. Stoer-Wagner O(V^3) Global Min-Cut Invariants
	if rep.TransmissionStoerWagner.GlobalMinCutWeight != 4 || rep.TransmissionStoerWagner.PhasesExecuted != 7 {
		t.Fatalf("expected global min-cut 4 in 7 phases, got %+v", rep.TransmissionStoerWagner)
	}
	if !rep.TransmissionStoerWagner.PhaseCountVerified || !rep.TransmissionStoerWagner.CutPartitionEqualityVerified || !rep.TransmissionStoerWagner.DegreeUpperBoundVerified || !rep.TransmissionStoerWagner.BruteForceCutMatchVerified {
		t.Fatalf("expected all Stoer-Wagner certificates verified, got %+v", rep.TransmissionStoerWagner)
	}

	// 2. Graph Bridge, Gomory-Hu Cross-Check & HVDC Min-Cost Max-Flow
	if rep.GraphAdmittanceCutBridge.GlobalMinCutWeight != 4 || !rep.GraphAdmittanceCutBridge.BruteForceCutMatchVerified {
		t.Fatalf("expected graph bridge global min-cut 4, got %+v", rep.GraphAdmittanceCutBridge)
	}
	if rep.GomoryHuTreeCrossVerify.GlobalMinCut != rep.TransmissionStoerWagner.GlobalMinCutWeight {
		t.Fatalf("expected Gomory-Hu global min-cut (%d) to match Stoer-Wagner (%d)", rep.GomoryHuTreeCrossVerify.GlobalMinCut, rep.TransmissionStoerWagner.GlobalMinCutWeight)
	}
	if rep.HVDCIntertieMinCostReroute.MaxFlow != 30 {
		t.Fatalf("expected HVDC target flow 30 dispatched, got %d", rep.HVDCIntertieMinCostReroute.MaxFlow)
	}

	// 3. Exosphere v0.8 & Stratosphere v0.7
	if rep.HistoryActiveIslandingMode != "NAGAMOCHI_DEGREE_BOUND" || !rep.HistoryCanUndo || !rep.HistoryCanRedo {
		t.Fatalf("unexpected LiveHistory state: mode=%s undo=%v redo=%v", rep.HistoryActiveIslandingMode, rep.HistoryCanUndo, rep.HistoryCanRedo)
	}
	if !strings.Contains(rep.ViewTransitionAttr, "stoerwagner-islanding-bipartition-canvas") {
		t.Fatalf("missing view transition attr: %s", rep.ViewTransitionAttr)
	}
	if !strings.Contains(rep.IntersectAttr, "inspect_next_mas_contraction_phase") {
		t.Fatalf("missing intersect attr: %s", rep.IntersectAttr)
	}
	if rep.DataGridView.TotalAll != 4 || !strings.Contains(rep.SparklineSVG, "<svg") {
		t.Fatalf("expected 4 datagrid rows and valid SVG sparkline")
	}
	if !rep.A11yAudit.Passed || !strings.Contains(rep.CSPImportMapHash, "sha256-") {
		t.Fatalf("expected passed A11y audit and sha256 CSP hash")
	}
}

func TestStoerWagnerMinCutHTTPServer(t *testing.T) {
	srv := NewServer()

	reqHealth := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	recHealth := httptest.NewRecorder()
	srv.ServeHTTP(recHealth, reqHealth)
	if recHealth.Code != http.StatusOK || !strings.Contains(recHealth.Body.String(), "sovereign-stoerwagner-mincut") {
		t.Fatalf("healthz failed: code=%d body=%s", recHealth.Code, recHealth.Body.String())
	}

	reqAudit := httptest.NewRequest(http.MethodGet, "/api/stoerwagner-mincut/audit", nil)
	recAudit := httptest.NewRecorder()
	srv.ServeHTTP(recAudit, reqAudit)
	if recAudit.Code != http.StatusOK {
		t.Fatalf("audit endpoint failed: code=%d", recAudit.Code)
	}
	var rep StoerWagnerMinCutReport
	if err := json.Unmarshal(recAudit.Body.Bytes(), &rep); err != nil {
		t.Fatalf("failed to decode JSON audit report: %v", err)
	}
	if rep.Status != "STOER_WAGNER_MAS_GRAPH_GOMORYHU_MINCOSTFLOW_EXOSPHERE_VERIFIED" {
		t.Fatalf("unexpected status: %s", rep.Status)
	}

	reqIndex := httptest.NewRequest(http.MethodGet, "/", nil)
	recIndex := httptest.NewRecorder()
	srv.ServeHTTP(recIndex, reqIndex)
	if recIndex.Code != http.StatusOK || !strings.Contains(recIndex.Body.String(), "<svg") {
		t.Fatalf("index HTML failed: code=%d", recIndex.Code)
	}
}
