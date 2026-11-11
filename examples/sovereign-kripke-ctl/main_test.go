package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBuildKripkeCTLReport(t *testing.T) {
	rep, err := BuildKripkeCTLReport()
	if err != nil {
		t.Fatalf("BuildKripkeCTLReport error: %v", err)
	}
	if rep.Platform != "sovereign-kripke-ctl" {
		t.Fatalf("unexpected platform: %s", rep.Platform)
	}
	if rep.PrimitivesCount != 6 {
		t.Fatalf("expected 6 primitives, got %d", rep.PrimitivesCount)
	}

	// 1. Kripke CTL Model Checker + Emerson-Lei Fairness + De Morgan Dualities
	if !rep.AvionicsProtocolCTL.AllPropertiesHold || !rep.AvionicsProtocolCTL.AllDualitiesVerified || !rep.AvionicsProtocolCTL.TotalTransitionRelation {
		t.Fatalf("expected all CTL properties, De Morgan dualities, and total transition relation to hold, got %+v", rep.AvionicsProtocolCTL)
	}
	if len(rep.AvionicsProtocolCTL.FairStates) != 5 {
		t.Fatalf("expected all 5 states on fair cycles, got %v", rep.AvionicsProtocolCTL.FairStates)
	}

	// 2. Workflow Kripke CTL Bridge & CDCL Guard SAT
	if !rep.WorkflowSafetyLiveness.SafetyAGNotHazardAndCommit || !rep.WorkflowSafetyLiveness.LivenessAGPendingImpliesAFDone || !rep.WorkflowSafetyLiveness.DeMorganDualitiesVerified {
		t.Fatalf("expected workflow CTL safety, liveness, and dualities to hold, got %+v", rep.WorkflowSafetyLiveness)
	}
	if !rep.TransitionGuardCDCL.Satisfiable || !rep.TransitionGuardCDCL.CertificateVerified {
		t.Fatalf("expected CDCL transition guard satisfiable and verified")
	}

	// 3. Exosphere v0.8 & Stratosphere v0.7
	if rep.HistoryActiveFormulaSet != "CTL_EMERSON_LEI_FAIR" || !rep.HistoryCanUndo || !rep.HistoryCanRedo {
		t.Fatalf("unexpected LiveHistory state: formula=%s undo=%v redo=%v", rep.HistoryActiveFormulaSet, rep.HistoryCanUndo, rep.HistoryCanRedo)
	}
	if !strings.Contains(rep.ViewTransitionAttr, "kripke-state-graph-canvas") {
		t.Fatalf("missing view transition attr: %s", rep.ViewTransitionAttr)
	}
	if !strings.Contains(rep.IntersectAttr, "expand_next_kripke_scc_component") {
		t.Fatalf("missing intersect attr: %s", rep.IntersectAttr)
	}
	if rep.DataGridView.TotalAll != 4 || !strings.Contains(rep.SparklineSVG, "<svg") {
		t.Fatalf("expected 4 datagrid rows and valid SVG sparkline")
	}
	if !rep.A11yAudit.Passed || !strings.Contains(rep.CSPImportMapHash, "sha256-") {
		t.Fatalf("expected passed A11y audit and sha256 CSP hash")
	}
}

func TestKripkeCTLHTTPServer(t *testing.T) {
	srv := NewServer()

	reqHealth := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	recHealth := httptest.NewRecorder()
	srv.ServeHTTP(recHealth, reqHealth)
	if recHealth.Code != http.StatusOK || !strings.Contains(recHealth.Body.String(), "sovereign-kripke-ctl") {
		t.Fatalf("healthz failed: code=%d body=%s", recHealth.Code, recHealth.Body.String())
	}

	reqAudit := httptest.NewRequest(http.MethodGet, "/api/kripke-ctl/audit", nil)
	recAudit := httptest.NewRecorder()
	srv.ServeHTTP(recAudit, reqAudit)
	if recAudit.Code != http.StatusOK {
		t.Fatalf("audit endpoint failed: code=%d", recAudit.Code)
	}
	var rep KripkeCTLReport
	if err := json.Unmarshal(recAudit.Body.Bytes(), &rep); err != nil {
		t.Fatalf("failed to decode JSON audit report: %v", err)
	}
	if rep.Status != "KRIPKE_CTL_FAIRNESS_WORKFLOW_CDCL_EXOSPHERE_VERIFIED" {
		t.Fatalf("unexpected status: %s", rep.Status)
	}

	reqIndex := httptest.NewRequest(http.MethodGet, "/", nil)
	recIndex := httptest.NewRecorder()
	srv.ServeHTTP(recIndex, reqIndex)
	if recIndex.Code != http.StatusOK || !strings.Contains(recIndex.Body.String(), "<svg") {
		t.Fatalf("index HTML failed: code=%d", recIndex.Code)
	}
}
