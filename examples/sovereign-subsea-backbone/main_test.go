package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSubseaBackbonePipeline(t *testing.T) {
	rep, err := RunSubseaBackbonePipeline()
	if err != nil {
		t.Fatalf("RunSubseaBackbonePipeline failed: %v", err)
	}
	if rep.MatroidIntersectionRank != 5 || !rep.MatroidIntersectionIsForest {
		t.Fatalf("expected spanning tree of rank 5 for 6 landing hubs, got rank=%d isForest=%v",
			rep.MatroidIntersectionRank, rep.MatroidIntersectionIsForest)
	}
	for color, cnt := range rep.ConsortiumColorUsage {
		if cnt > 2 {
			t.Fatalf("consortium color %d exceeded partition matroid quota 2: got %d", color, cnt)
		}
	}
	if rep.GraphBackboneSpanningRank != 5 {
		t.Fatalf("expected graph bridge spanning rank 5, got %d", rep.GraphBackboneSpanningRank)
	}
	if rep.SubmodularCoveredPopulationM <= 300.0 {
		t.Fatalf("expected submodular coverage > 300M, got %f", rep.SubmodularCoveredPopulationM)
	}
	if !rep.OpticalHandoverTargetReachable || len(rep.OpticalHandoverWitnessActions) != 2 {
		t.Fatalf("expected reachable optical handover with 2 witness actions, got %+v", rep)
	}
}

func TestSubseaBackboneHTTP(t *testing.T) {
	r := NewSubseaBackboneRouter()

	req := httptest.NewRequest(http.MethodGet, "/api/v1/backbone/plan", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d: %s", rec.Code, rec.Body.String())
	}
	var rep SubseaBackboneReport
	if err := json.Unmarshal(rec.Body.Bytes(), &rep); err != nil {
		t.Fatalf("failed to decode JSON: %v", err)
	}
	if rep.TopologyID != "GLOBAL-SUBSEA-LEO-MESH-2026" {
		t.Fatalf("unexpected topology ID: %s", rep.TopologyID)
	}

	reqDash := httptest.NewRequest(http.MethodGet, "/dashboard", nil)
	recDash := httptest.NewRecorder()
	r.ServeHTTP(recDash, reqDash)
	if recDash.Code != http.StatusOK {
		t.Fatalf("expected 200 OK for /dashboard, got %d", recDash.Code)
	}
	if !strings.Contains(recDash.Body.String(), "GLOBAL-SUBSEA-LEO-MESH-2026") {
		t.Fatalf("expected topology ID in dashboard HTML")
	}
}
