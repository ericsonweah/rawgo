package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBuildHopcroftDFAReport(t *testing.T) {
	rep, err := BuildHopcroftDFAReport()
	if err != nil {
		t.Fatalf("BuildHopcroftDFAReport error: %v", err)
	}
	if rep.Platform != "sovereign-hopcroft-dfa" {
		t.Fatalf("unexpected platform: %s", rep.Platform)
	}
	if rep.PrimitivesCount != 7 {
		t.Fatalf("expected 7 primitives, got %d", rep.PrimitivesCount)
	}

	// 1. Hopcroft Smaller-Half Partition Refinement (8 states -> 6 reachable -> 3 canonical quotient states)
	if rep.FirewallQuotientDFA.MinimizedNumStates != 3 || rep.FirewallQuotientDFA.UnreachableStatesRemoved != 2 {
		t.Fatalf("expected 3 minimal states and 2 unreachable pruned, got %+v", rep.FirewallQuotientDFA)
	}
	if !rep.FirewallQuotientDFA.PairwiseDistinguishableVerified || !rep.FirewallQuotientDFA.LanguageEquivalenceVerified {
		t.Fatalf("expected Myhill-Nerode distinguishability & language equivalence verified, got %+v", rep.FirewallQuotientDFA)
	}

	// 2. Automata Bridge, Kripke CTL & CDCL SAT
	if rep.AutomataHopcroftBridge.MinimizedNumStates != 3 || !rep.AutomataHopcroftBridge.LanguageEquivalenceVerified {
		t.Fatalf("expected Automata Hopcroft bridge 3 states, got %+v", rep.AutomataHopcroftBridge)
	}
	if !rep.QuotientSafetyKripkeCTL.AllPropertiesHold || !rep.RuleDisjointnessCDCL.Satisfiable {
		t.Fatalf("expected Kripke CTL properties on quotient DFA and CDCL SAT check to hold")
	}

	// 3. Exosphere v0.8 & Stratosphere v0.7
	if rep.HistoryActiveRefinement != "MYHILL_NERODE_CANONICAL" || !rep.HistoryCanUndo || !rep.HistoryCanRedo {
		t.Fatalf("unexpected LiveHistory state: ref=%s undo=%v redo=%v", rep.HistoryActiveRefinement, rep.HistoryCanUndo, rep.HistoryCanRedo)
	}
	if !strings.Contains(rep.ViewTransitionAttr, "hopcroft-quotient-dfa-canvas") {
		t.Fatalf("missing view transition attr: %s", rep.ViewTransitionAttr)
	}
	if !strings.Contains(rep.IntersectAttr, "inspect_myhill_nerode_witness_pair") {
		t.Fatalf("missing intersect attr: %s", rep.IntersectAttr)
	}
	if rep.DataGridView.TotalAll != 4 || !strings.Contains(rep.SparklineSVG, "<svg") {
		t.Fatalf("expected 4 datagrid rows and valid SVG sparkline")
	}
	if !rep.A11yAudit.Passed || !strings.Contains(rep.CSPImportMapHash, "sha256-") {
		t.Fatalf("expected passed A11y audit and sha256 CSP hash")
	}
}

func TestHopcroftDFAHTTPServer(t *testing.T) {
	srv := NewServer()

	reqHealth := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	recHealth := httptest.NewRecorder()
	srv.ServeHTTP(recHealth, reqHealth)
	if recHealth.Code != http.StatusOK || !strings.Contains(recHealth.Body.String(), "sovereign-hopcroft-dfa") {
		t.Fatalf("healthz failed: code=%d body=%s", recHealth.Code, recHealth.Body.String())
	}

	reqAudit := httptest.NewRequest(http.MethodGet, "/api/hopcroft-dfa/audit", nil)
	recAudit := httptest.NewRecorder()
	srv.ServeHTTP(recAudit, reqAudit)
	if recAudit.Code != http.StatusOK {
		t.Fatalf("audit endpoint failed: code=%d", recAudit.Code)
	}
	var rep HopcroftDFAReport
	if err := json.Unmarshal(recAudit.Body.Bytes(), &rep); err != nil {
		t.Fatalf("failed to decode JSON audit report: %v", err)
	}
	if rep.Status != "HOPCROFT_SMALLER_HALF_MYHILL_NERODE_KRIPKE_CDCL_EXOSPHERE_VERIFIED" {
		t.Fatalf("unexpected status: %s", rep.Status)
	}

	reqIndex := httptest.NewRequest(http.MethodGet, "/", nil)
	recIndex := httptest.NewRecorder()
	srv.ServeHTTP(recIndex, reqIndex)
	if recIndex.Code != http.StatusOK || !strings.Contains(recIndex.Body.String(), "<svg") {
		t.Fatalf("index HTML failed: code=%d", recIndex.Code)
	}
}
