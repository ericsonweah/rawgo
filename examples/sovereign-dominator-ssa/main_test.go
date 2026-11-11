package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBuildDominatorSSAReport(t *testing.T) {
	rep, err := BuildDominatorSSAReport()
	if err != nil {
		t.Fatalf("BuildDominatorSSAReport error: %v", err)
	}
	if rep.Platform != "sovereign-dominator-ssa" {
		t.Fatalf("unexpected platform: %s", rep.Platform)
	}
	if rep.PrimitivesCount != 7 {
		t.Fatalf("expected 7 primitives, got %d", rep.PrimitivesCount)
	}

	// 1. Lengauer-Tarjan Dominator Tree + Cytron Minimal SSA Phi Placement
	if !rep.LoopDiamondDominatorSSA.DominatorTreeCrossVerified || !rep.LoopDiamondDominatorSSA.StrictDominancePathVerified || !rep.LoopDiamondDominatorSSA.SSAPhiPlacementMinimalVerified {
		t.Fatalf("expected all Lengauer-Tarjan and Cytron SSA invariants verified, got %+v", rep.LoopDiamondDominatorSSA)
	}
	if len(rep.LoopDiamondDominatorSSA.NaturalBackEdges) != 1 || rep.LoopDiamondDominatorSSA.ImmediateDominators[5] != 2 {
		t.Fatalf("expected 1 natural back-edge (6->1) and idom(5)=2, got %+v", rep.LoopDiamondDominatorSSA)
	}

	// 2. Analyzer CFG/SSA Bridge, LALR(1) Parser & CDCL Register Coloring
	if !rep.AnalyzerCFGSSABridge.DominatorTreeCrossVerified || !rep.AnalyzerCFGSSABridge.SSAPhiPlacementMinimalVerified {
		t.Fatalf("expected Analyzer SSA bridge verified, got %+v", rep.AnalyzerCFGSSABridge)
	}
	if !rep.FrontendStatementLALR1.Accepted || !rep.LivenessInterferenceCDCL.Satisfiable || !rep.LivenessInterferenceCDCL.CertificateVerified {
		t.Fatalf("expected LALR(1) parse acceptance and verified CDCL register interference SAT")
	}

	// 3. Exosphere v0.8 & Stratosphere v0.7
	if rep.HistoryActiveIRPass != "CYTRON_MINIMAL_SSA_PHI" || !rep.HistoryCanUndo || !rep.HistoryCanRedo {
		t.Fatalf("unexpected LiveHistory state: pass=%s undo=%v redo=%v", rep.HistoryActiveIRPass, rep.HistoryCanUndo, rep.HistoryCanRedo)
	}
	if !strings.Contains(rep.ViewTransitionAttr, "dominator-ssa-cfg-canvas") {
		t.Fatalf("missing view transition attr: %s", rep.ViewTransitionAttr)
	}
	if !strings.Contains(rep.IntersectAttr, "inspect_dominance_frontier_phi_join") {
		t.Fatalf("missing intersect attr: %s", rep.IntersectAttr)
	}
	if rep.DataGridView.TotalAll != 4 || !strings.Contains(rep.SparklineSVG, "<svg") {
		t.Fatalf("expected 4 datagrid rows and valid SVG sparkline")
	}
	if !rep.A11yAudit.Passed || !strings.Contains(rep.CSPImportMapHash, "sha256-") {
		t.Fatalf("expected passed A11y audit and sha256 CSP hash")
	}
}

func TestDominatorSSAHTTPServer(t *testing.T) {
	srv := NewServer()

	reqHealth := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	recHealth := httptest.NewRecorder()
	srv.ServeHTTP(recHealth, reqHealth)
	if recHealth.Code != http.StatusOK || !strings.Contains(recHealth.Body.String(), "sovereign-dominator-ssa") {
		t.Fatalf("healthz failed: code=%d body=%s", recHealth.Code, recHealth.Body.String())
	}

	reqAudit := httptest.NewRequest(http.MethodGet, "/api/dominator-ssa/audit", nil)
	recAudit := httptest.NewRecorder()
	srv.ServeHTTP(recAudit, reqAudit)
	if recAudit.Code != http.StatusOK {
		t.Fatalf("audit endpoint failed: code=%d", recAudit.Code)
	}
	var rep DominatorSSAReport
	if err := json.Unmarshal(recAudit.Body.Bytes(), &rep); err != nil {
		t.Fatalf("failed to decode JSON audit report: %v", err)
	}
	if rep.Status != "LENGAUER_TARJAN_CYTRON_SSA_PHI_ANALYZER_LALR1_CDCL_EXOSPHERE_VERIFIED" {
		t.Fatalf("unexpected status: %s", rep.Status)
	}

	reqIndex := httptest.NewRequest(http.MethodGet, "/", nil)
	recIndex := httptest.NewRecorder()
	srv.ServeHTTP(recIndex, reqIndex)
	if recIndex.Code != http.StatusOK || !strings.Contains(recIndex.Body.String(), "<svg") {
		t.Fatalf("index HTML failed: code=%d", recIndex.Code)
	}
}
