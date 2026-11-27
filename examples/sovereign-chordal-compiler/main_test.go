package main

import (
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestChordalCompilerPipeline(t *testing.T) {
	rep, err := RunChordalCompilerAudit()
	if err != nil {
		t.Fatalf("RunChordalCompilerAudit failed: %v", err)
	}
	if !rep.SSAChordalAnalysis.IsChordal {
		t.Fatalf("expected SSA live-range interference graph to be chordal")
	}
	if rep.SSAChordalAnalysis.ChromaticNumberChi != 4 || rep.SSAChordalAnalysis.CliqueNumberOmega != 4 {
		t.Fatalf("expected exact chordal duality chi(G) == omega(G) == 4, got chi=%d omega=%d",
			rep.SSAChordalAnalysis.ChromaticNumberChi, rep.SSAChordalAnalysis.CliqueNumberOmega)
	}
	if len(rep.SSAChordalAnalysis.MaximalCliques) != 5 || len(rep.SSAChordalAnalysis.CliqueTreeEdges) != 4 {
		t.Fatalf("expected 5 maximal cliques and 4 clique-tree separator edges, got cliques=%d edges=%d",
			len(rep.SSAChordalAnalysis.MaximalCliques), len(rep.SSAChordalAnalysis.CliqueTreeEdges))
	}
	if !rep.SolverRegisterMap.IsChordal || rep.SolverRegisterMap.ChromaticNumberChi != 3 {
		t.Fatalf("expected solver register map chordal with chi=3, got %+v", rep.SolverRegisterMap)
	}
	if !rep.ScratchpadPinnedMWIS.IsIndependent || rep.ScratchpadPinnedMWIS.TotalWeight < 1300.0 {
		t.Fatalf("expected independent scratchpad tensors with bandwidth >= 1300 GB/s, got %.1f",
			rep.ScratchpadPinnedMWIS.TotalWeight)
	}
	// Cycle 0->1->2->3->0 in loopDepAdj has weight (2+1+2+2)/4 = 7/4 = 1.75
	if math.Abs(rep.ModuloInitiationCycle-1.75) > 1e-6 {
		t.Fatalf("expected modulo initiation cycle 1.75, got %.4f", rep.ModuloInitiationCycle)
	}
}

func TestChordalCompilerHTTP(t *testing.T) {
	r := BuildRouter()

	req := httptest.NewRequest(http.MethodGet, "/api/v1/chordal-compiler/audit", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 OK from JSON endpoint, got %d", w.Code)
	}
	var rep ChordalCompilerAuditReport
	if err := json.Unmarshal(w.Body.Bytes(), &rep); err != nil {
		t.Fatalf("failed to decode JSON: %v", err)
	}
	if rep.Status != "LEXBFS_PEO_CHORDAL_CLIQUE_TREE_VERIFIED" {
		t.Fatalf("unexpected status: %s", rep.Status)
	}

	reqHTML := httptest.NewRequest(http.MethodGet, "/", nil)
	wHTML := httptest.NewRecorder()
	r.ServeHTTP(wHTML, reqHTML)
	if wHTML.Code != http.StatusOK {
		t.Fatalf("expected 200 OK from HTML dashboard, got %d", wHTML.Code)
	}
	body := wHTML.Body.String()
	if !strings.Contains(body, "Sovereign Sparse Cholesky") || !strings.Contains(body, "SOVEREIGN-SSA-CHORDAL-VECTOR-2026") {
		t.Fatalf("HTML dashboard missing expected content")
	}
}
