package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBuildCDCLVerifierReport(t *testing.T) {
	rep, err := BuildCDCLVerifierReport()
	if err != nil {
		t.Fatalf("BuildCDCLVerifierReport error: %v", err)
	}
	if rep.Platform != "sovereign-cdcl-verifier" {
		t.Fatalf("unexpected platform: %s", rep.Platform)
	}
	if rep.PrimitivesCount != 7 {
		t.Fatalf("expected 7 primitives, got %d", rep.PrimitivesCount)
	}

	// 1. CDCL SAT Bus Arbiter verification
	if !rep.BusArbiterSAT.Satisfiable || !rep.BusArbiterSAT.CertificateVerified {
		t.Fatalf("expected satisfiable & verified bus arbiter CNF, got %+v", rep.BusArbiterSAT)
	}
	if rep.BusArbiterSAT.Conflicts < 1 || rep.BusArbiterSAT.LearnedClausesCount < 1 {
		t.Fatalf("expected 1-UIP conflict learning on bus arbiter CNF, got %+v", rep.BusArbiterSAT)
	}
	if !rep.BusArbiterSAT.Assignment[2] || !rep.BusArbiterSAT.Assignment[3] {
		t.Fatalf("expected satisfying assignment x2=true, x3=true, got %v", rep.BusArbiterSAT.Assignment)
	}

	// 2. CDCL UNSAT Safety Mutex (Pigeonhole PHP_3^2)
	if rep.SafetyMutexUNSAT.Satisfiable {
		t.Fatalf("expected UNSAT for PHP_3^2 safety mutex collision, got SAT")
	}
	if rep.SafetyMutexUNSAT.Conflicts < 1 || rep.SafetyMutexUNSAT.LearnedClausesCount < 1 {
		t.Fatalf("expected conflict-driven clause learning before UNSAT derivation, got %+v", rep.SafetyMutexUNSAT)
	}

	// 3. Policy CDCL Guard Consistency Bridge
	if !rep.ZeroTrustPolicySAT.Consistent || !rep.ZeroTrustPolicySAT.CertificateVerified {
		t.Fatalf("expected consistent and verified zero-trust policy guard model, got %+v", rep.ZeroTrustPolicySAT)
	}
	if !rep.ZeroTrustPolicySAT.WitnessAssignment[5] {
		t.Fatalf("expected Sovereign_Clearance (var 5) true in policy witness, got %v", rep.ZeroTrustPolicySAT.WitnessAssignment)
	}

	// 4. Berge Minimal Hitting-Set Diagnosis Core
	if rep.DiagnosisHittingCore.MinHittingSetSize != 2 || len(rep.DiagnosisHittingCore.MinimalTransversals) != 7 {
		t.Fatalf("expected min hitting set size 2 and 7 minimal hitting sets, got %+v", rep.DiagnosisHittingCore)
	}

	// 5. Buchberger Reduced Gröbner Basis Datapath Check
	if !rep.DatapathGrobnerBasis.InIdeal || len(rep.DatapathGrobnerBasis.ReducedBasis) != 2 {
		t.Fatalf("expected datapath boolean idempotence ideal membership and reduced basis of size 2, got %+v", rep.DatapathGrobnerBasis)
	}

	// 6. Exosphere v0.8 & Stratosphere v0.7
	if rep.HistoryActiveProofMode != "BERKMIN_1UIP" || !rep.HistoryCanUndo || !rep.HistoryCanRedo {
		t.Fatalf("unexpected LiveHistory state: mode=%s undo=%v redo=%v", rep.HistoryActiveProofMode, rep.HistoryCanUndo, rep.HistoryCanRedo)
	}
	if !strings.Contains(rep.ViewTransitionAttr, "cdcl-implication-graph-canvas") {
		t.Fatalf("missing view transition attr: %s", rep.ViewTransitionAttr)
	}
	if !strings.Contains(rep.IntersectAttr, "load_learned_conflict_clauses") {
		t.Fatalf("missing intersect attr: %s", rep.IntersectAttr)
	}
	if rep.DataGridView.TotalAll != 4 || !strings.Contains(rep.SparklineSVG, "<svg") {
		t.Fatalf("expected 4 datagrid rows and valid SVG sparkline")
	}
	if !rep.A11yAudit.Passed || !strings.Contains(rep.CSPImportMapHash, "sha256-") {
		t.Fatalf("expected passed A11y audit and sha256 CSP hash")
	}
}

func TestCDCLVerifierHTTPServer(t *testing.T) {
	srv := NewServer()

	reqHealth := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	recHealth := httptest.NewRecorder()
	srv.ServeHTTP(recHealth, reqHealth)
	if recHealth.Code != http.StatusOK || !strings.Contains(recHealth.Body.String(), "sovereign-cdcl-verifier") {
		t.Fatalf("healthz failed: code=%d body=%s", recHealth.Code, recHealth.Body.String())
	}

	reqAudit := httptest.NewRequest(http.MethodGet, "/api/cdcl-verifier/audit", nil)
	recAudit := httptest.NewRecorder()
	srv.ServeHTTP(recAudit, reqAudit)
	if recAudit.Code != http.StatusOK {
		t.Fatalf("audit endpoint failed: code=%d", recAudit.Code)
	}
	var rep CDCLVerifierReport
	if err := json.Unmarshal(recAudit.Body.Bytes(), &rep); err != nil {
		t.Fatalf("failed to decode JSON audit report: %v", err)
	}
	if rep.Status != "CDCL_1UIP_POLICY_HYPERGRAPH_GROBNER_EXOSPHERE_VERIFIED" {
		t.Fatalf("unexpected status: %s", rep.Status)
	}

	reqIndex := httptest.NewRequest(http.MethodGet, "/", nil)
	recIndex := httptest.NewRecorder()
	srv.ServeHTTP(recIndex, reqIndex)
	if recIndex.Code != http.StatusOK || !strings.Contains(recIndex.Body.String(), "<svg") {
		t.Fatalf("index HTML failed: code=%d", recIndex.Code)
	}
}
