package main

import (
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestTutteBackboneReport(t *testing.T) {
	rep, err := BuildTutteBackboneReport()
	if err != nil {
		t.Fatalf("BuildTutteBackboneReport failed: %v", err)
	}
	if rep.PrimitivesCount != 7 {
		t.Fatalf("expected 7 primitives, got %d", rep.PrimitivesCount)
	}
	// K4 has 16 spanning trees; attaching apex vertex 4 via 2 edges (to vertices 2 and 3)
	// gives 2*16 + 8 = 40 spanning trees!
	if rep.CoreTutteAnalysis.SpanningTrees != 40 {
		t.Fatalf("expected 40 spanning trees T(1,1), got %d", rep.CoreTutteAnalysis.SpanningTrees)
	}
	// K4 has 4*3*2*1 = 24 proper 4-colorings; apex vertex 4 adjacent to 2 vertices of K4 has (4-2)=2 choices -> 48
	if rep.CoreTutteAnalysis.ChromaticColoringsK != 48 {
		t.Fatalf("expected P_G(4)=48 proper 4-colorings, got %d", rep.CoreTutteAnalysis.ChromaticColoringsK)
	}
	if rep.CoreTutteAnalysis.AllTerminalReliability < 0.98 || rep.CoreTutteAnalysis.AllTerminalReliability >= 1.0 {
		t.Fatalf("expected high all-terminal reliability in (0.98, 1.0), got %f", rep.CoreTutteAnalysis.AllTerminalReliability)
	}
	// Verify mesh bridge matches standalone tutte
	if rep.MeshReliability.SpanningTrees != rep.CoreTutteAnalysis.SpanningTrees ||
		math.Abs(rep.MeshReliability.AllTerminalReliability-rep.CoreTutteAnalysis.AllTerminalReliability) > 1e-9 {
		t.Fatalf("mesh Tutte bridge mismatch: %+v vs %+v", rep.MeshReliability, rep.CoreTutteAnalysis)
	}
	// Verify Edmonds-Lawler matroid intersection builds a full spanning tree of rank 4 (5 vertices - 1)
	if rep.MatroidIntersection.Rank != 4 || !rep.MatroidIntersection.IsForest {
		t.Fatalf("expected rank-4 provider-constrained spanning tree, got %+v", rep.MatroidIntersection)
	}
	if rep.DiversifiedBackbone.SpanningRank != 4 {
		t.Fatalf("expected graph diversified backbone rank 4, got %+v", rep.DiversifiedBackbone)
	}
	// Verify Horizon v0.6 Virtualized Viewport and Command Palette
	if rep.VirtualViewportSlice.TotalRows != 100000 || len(rep.VirtualViewportSlice.Items) != 12 {
		t.Fatalf("expected 100k virtualized rows with 12 slice items (8 visible + 2*2 overscan), got %+v", rep.VirtualViewportSlice)
	}
	if rep.PaletteMatchedCmds != 1 || !rep.A11yAudit.Passed {
		t.Fatalf("expected 1 matched command and passed A11y audit, got cmds=%d a11y=%+v", rep.PaletteMatchedCmds, rep.A11yAudit)
	}
}

func TestTutteBackboneHTTPServer(t *testing.T) {
	srv := NewServer()

	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	w := httptest.NewRecorder()
	srv.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 on /healthz, got %d", w.Code)
	}

	req = httptest.NewRequest(http.MethodGet, "/api/v1/tutte-reliability/report", nil)
	w = httptest.NewRecorder()
	srv.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 on /api/v1/tutte-reliability/report, got %d", w.Code)
	}
	var rep TutteBackboneReport
	if err := json.Unmarshal(w.Body.Bytes(), &rep); err != nil {
		t.Fatalf("unmarshal report failed: %v", err)
	}
	if rep.Status != "VERIFIED_TUTTE_RELIABILITY_AND_MATROID_BACKBONE_OK" {
		t.Fatalf("unexpected status: %s", rep.Status)
	}

	req = httptest.NewRequest(http.MethodGet, "/", nil)
	w = httptest.NewRecorder()
	srv.ServeHTTP(w, req)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Sovereign Tutte Polynomial") {
		t.Fatalf("expected HTML dashboard on /, got code=%d", w.Code)
	}
}
