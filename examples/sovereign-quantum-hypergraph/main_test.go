package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestQuantumHypergraphReport(t *testing.T) {
	rep, err := BuildQuantumHypergraphReport()
	if err != nil {
		t.Fatalf("BuildQuantumHypergraphReport failed: %v", err)
	}
	if rep.PrimitivesCount != 8 {
		t.Fatalf("expected 8 primitives, got %d", rep.PrimitivesCount)
	}
	// Verify Berge minimal syndrome hitting sets (7 minimal transversals: 3 opposite-pair weight-2 errors + 4 weight-3 lines) and Property B 2-colorability
	if len(rep.QLDPCSyndromeHypergraph.MinimalTransversals) != 7 || rep.QLDPCSyndromeHypergraph.MinHittingSetSize != 2 || !rep.QLDPCSyndromeHypergraph.HasPropertyB2Color {
		t.Fatalf("unexpected qLDPC hypergraph analysis: %+v", rep.QLDPCSyndromeHypergraph)
	}
	if rep.StabilizerFaultDiagnosis.MinDiagnosisSize != 2 {
		t.Fatalf("expected Datalog diagnosis min size 2, got %+v", rep.StabilizerFaultDiagnosis)
	}
	// Verify Edmonds Blossom perfect anyon pairing and Rose-Tarjan-Lueker chordal duality chi(G)=omega(G)=3
	if !rep.AnyonBlossomPairing.IsPerfect || rep.AnyonBlossomPairing.Cardinality != 3 {
		t.Fatalf("expected perfect Blossom anyon pairing of cardinality 3, got %+v", rep.AnyonBlossomPairing)
	}
	if !rep.CrosstalkChordalTree.IsChordal || rep.CrosstalkChordalTree.ChromaticNumberChi != 3 || rep.CrosstalkChordalTree.CliqueNumberOmega != 3 {
		t.Fatalf("expected chordal crosstalk graph with chi=omega=3, got %+v", rep.CrosstalkChordalTree)
	}
	// Verify Tropical ground-state cycle weight and phase-transition bend roots [1, 2, 3]
	if rep.SpinGlassTropical.MinMeanCycleWeight <= 0 || len(rep.PhaseTransitionRoots) != 3 {
		t.Fatalf("unexpected tropical metrics: %+v roots=%v", rep.SpinGlassTropical, rep.PhaseTransitionRoots)
	}
	if !strings.Contains(rep.SignedSyndromeDownload, "/_live/download") || !rep.A11yAudit.Passed {
		t.Fatalf("expected signed syndrome download URL and passed A11y audit")
	}
}

func TestQuantumHypergraphHTTPServer(t *testing.T) {
	srv := NewServer()

	req := httptest.NewRequest(http.MethodGet, "/api/quantum-hypergraph/audit", nil)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK on /api/quantum-hypergraph/audit, got %d: %s", rec.Code, rec.Body.String())
	}
	var rep QuantumHypergraphReport
	if err := json.Unmarshal(rec.Body.Bytes(), &rep); err != nil {
		t.Fatalf("failed to decode JSON: %v", err)
	}
	if rep.Status != "QUANTUM_HYPERGRAPH_BLOSSOM_CHORDAL_TROPICAL_VERIFIED" {
		t.Fatalf("unexpected status: %s", rep.Status)
	}

	reqHTML := httptest.NewRequest(http.MethodGet, "/", nil)
	recHTML := httptest.NewRecorder()
	srv.ServeHTTP(recHTML, reqHTML)
	if recHTML.Code != http.StatusOK || !strings.Contains(recHTML.Body.String(), "<svg") {
		t.Fatalf("expected HTML dashboard with SVG sparkline, got code=%d", recHTML.Code)
	}
}
