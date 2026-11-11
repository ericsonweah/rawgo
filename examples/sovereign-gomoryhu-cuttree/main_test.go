package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBuildGomoryHuCutTreeReport(t *testing.T) {
	rep, err := BuildGomoryHuCutTreeReport()
	if err != nil {
		t.Fatalf("BuildGomoryHuCutTreeReport error: %v", err)
	}
	if rep.Platform != "sovereign-gomoryhu-cuttree" {
		t.Fatalf("unexpected platform: %s", rep.Platform)
	}
	if rep.PrimitivesCount != 7 {
		t.Fatalf("expected 7 primitives, got %d", rep.PrimitivesCount)
	}

	// 1. Gusfield Gomory-Hu Tree Invariants (N=8 => 7 Max-Flow calls for 28 pairs)
	if rep.BackboneGomoryHuTree.MaxFlowCallsUsed != 7 || rep.BackboneGomoryHuTree.BruteForcePairsCount != 28 {
		t.Fatalf("expected 7 max-flow calls and 28 pairs, got %+v", rep.BackboneGomoryHuTree)
	}
	if !rep.BackboneGomoryHuTree.TreeEdgeCutEqualityVerified || !rep.BackboneGomoryHuTree.AllPairsCutExactMatchVerified || !rep.BackboneGomoryHuTree.UltrametricInequalityVerified {
		t.Fatalf("expected all Gomory-Hu tree certificates verified, got %+v", rep.BackboneGomoryHuTree)
	}

	// 2. Mesh Bridge, Push-Relabel Cross-Check & Tutte Reliability
	if !rep.RegionalMeshGomoryHuBridge.AllPairsCutExactMatchVerified || !rep.RegionalMeshGomoryHuBridge.UltrametricInequalityVerified {
		t.Fatalf("expected mesh Gomory-Hu bridge verified, got %+v", rep.RegionalMeshGomoryHuBridge)
	}
	if rep.GlobalPairPushRelabelVerify.MaxFlow != rep.BackboneGomoryHuTree.GlobalMinCut || rep.GlobalPairPushRelabelVerify.MinCutCapacity != rep.BackboneGomoryHuTree.GlobalMinCut {
		t.Fatalf("expected Push-Relabel s-t max-flow (%d) to equal Gomory-Hu global min-cut (%d)", rep.GlobalPairPushRelabelVerify.MaxFlow, rep.BackboneGomoryHuTree.GlobalMinCut)
	}
	if rep.CoreRingTutteReliability.SpanningTrees != 8 || rep.CoreRingTutteReliability.AllTerminalReliability < 0.99 {
		t.Fatalf("expected 8 spanning trees and high reliability, got %+v", rep.CoreRingTutteReliability)
	}

	// 3. Exosphere v0.8 & Stratosphere v0.7
	if rep.HistoryActiveCutPolicy != "GOMORY_HU_ULTRAMETRIC" || !rep.HistoryCanUndo || !rep.HistoryCanRedo {
		t.Fatalf("unexpected LiveHistory state: policy=%s undo=%v redo=%v", rep.HistoryActiveCutPolicy, rep.HistoryCanUndo, rep.HistoryCanRedo)
	}
	if !strings.Contains(rep.ViewTransitionAttr, "gomoryhu-ultrametric-cuttree-canvas") {
		t.Fatalf("missing view transition attr: %s", rep.ViewTransitionAttr)
	}
	if !strings.Contains(rep.IntersectAttr, "inspect_next_tree_edge_bipartition") {
		t.Fatalf("missing intersect attr: %s", rep.IntersectAttr)
	}
	if rep.DataGridView.TotalAll != 4 || !strings.Contains(rep.SparklineSVG, "<svg") {
		t.Fatalf("expected 4 datagrid rows and valid SVG sparkline")
	}
	if !rep.A11yAudit.Passed || !strings.Contains(rep.CSPImportMapHash, "sha256-") {
		t.Fatalf("expected passed A11y audit and sha256 CSP hash")
	}
}

func TestGomoryHuCutTreeHTTPServer(t *testing.T) {
	srv := NewServer()

	reqHealth := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	recHealth := httptest.NewRecorder()
	srv.ServeHTTP(recHealth, reqHealth)
	if recHealth.Code != http.StatusOK || !strings.Contains(recHealth.Body.String(), "sovereign-gomoryhu-cuttree") {
		t.Fatalf("healthz failed: code=%d body=%s", recHealth.Code, recHealth.Body.String())
	}

	reqAudit := httptest.NewRequest(http.MethodGet, "/api/gomoryhu-cuttree/audit", nil)
	recAudit := httptest.NewRecorder()
	srv.ServeHTTP(recAudit, reqAudit)
	if recAudit.Code != http.StatusOK {
		t.Fatalf("audit endpoint failed: code=%d", recAudit.Code)
	}
	var rep GomoryHuCutTreeReport
	if err := json.Unmarshal(recAudit.Body.Bytes(), &rep); err != nil {
		t.Fatalf("failed to decode JSON audit report: %v", err)
	}
	if rep.Status != "GOMORY_HU_ALL_PAIRS_ULTRAMETRIC_PUSHRELABEL_TUTTE_EXOSPHERE_VERIFIED" {
		t.Fatalf("unexpected status: %s", rep.Status)
	}

	reqIndex := httptest.NewRequest(http.MethodGet, "/", nil)
	recIndex := httptest.NewRecorder()
	srv.ServeHTTP(recIndex, reqIndex)
	if recIndex.Code != http.StatusOK || !strings.Contains(recIndex.Body.String(), "<svg") {
		t.Fatalf("index HTML failed: code=%d", recIndex.Code)
	}
}
