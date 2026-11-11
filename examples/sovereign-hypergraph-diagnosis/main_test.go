package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHypergraphDiagnosisReport(t *testing.T) {
	rep, err := BuildHypergraphDiagnosisReport()
	if err != nil {
		t.Fatalf("BuildHypergraphDiagnosisReport failed: %v", err)
	}
	if rep.PrimitivesCount != 7 {
		t.Fatalf("expected 7 primitives, got %d", rep.PrimitivesCount)
	}
	// Verify Berge minimal transversals, minimum hitting set size 2, and Lovasz Property B 2-colorability
	if rep.HypergraphAnalysis.MinHittingSetSize != 2 || !rep.HypergraphAnalysis.HasPropertyB2Color {
		t.Fatalf("expected min hitting set size 2 and Property B 2-colorable, got %+v", rep.HypergraphAnalysis)
	}
	if len(rep.HypergraphAnalysis.MinimalTransversals) != len(rep.DatalogDiagnosis.MinimalDiagnoses) {
		t.Fatalf("expected standalone hypergraph and datalog diagnosis transversal counts to match")
	}
	// Verify counterfactual hitting-set repair eliminates cascading_fault(sla_breach,outage)
	if _, before := rep.ProvenanceEval.Facts["cascading_fault(sla_breach,outage)"]; !before {
		t.Fatalf("expected cascading_fault(sla_breach,outage) before repair")
	}
	if _, after := rep.PostRepairCounterfact.SurvivingFacts["cascading_fault(sla_breach,outage)"]; after {
		t.Fatalf("expected cascading_fault(sla_breach,outage) to be eliminated by hitting-set repair")
	}
	// Verify repaired Tutte network reliability and Stratosphere v0.7 UI
	if rep.RepairedTutte.AllTerminalReliability < 0.99 || !rep.A11yAudit.Passed {
		t.Fatalf("expected repaired R_G(0.95) >= 0.99 and passed A11y audit")
	}
}

func TestHypergraphDiagnosisHTTPServer(t *testing.T) {
	srv := NewServer()

	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	w := httptest.NewRecorder()
	srv.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 on /healthz, got %d", w.Code)
	}

	req = httptest.NewRequest(http.MethodGet, "/api/v1/hypergraph-diagnosis/report", nil)
	w = httptest.NewRecorder()
	srv.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 on /api/v1/hypergraph-diagnosis/report, got %d", w.Code)
	}
	var rep HypergraphDiagnosisReport
	if err := json.Unmarshal(w.Body.Bytes(), &rep); err != nil {
		t.Fatalf("unmarshal report failed: %v", err)
	}
	if rep.Status != "VERIFIED_BERGE_TRANSVERSAL_AND_REITER_DIAGNOSIS_OK" {
		t.Fatalf("unexpected status: %s", rep.Status)
	}

	req = httptest.NewRequest(http.MethodGet, "/", nil)
	w = httptest.NewRecorder()
	srv.ServeHTTP(w, req)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Sovereign Berge Hypergraph") {
		t.Fatalf("expected HTML dashboard on /, got code=%d", w.Code)
	}
}
