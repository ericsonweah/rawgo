package main

import (
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestTropicalTimetablePipeline(t *testing.T) {
	rep, err := RunTropicalTimetableAudit()
	if err != nil {
		t.Fatalf("RunTropicalTimetableAudit failed: %v", err)
	}
	// Cycle 0->1->2->3->0 in minPlusAdj has weight (14+12+10+16)/4 = 52/4 = 13.0
	if math.Abs(rep.TropicalSystem.MinMeanCycleWeight-13.0) > 1e-6 {
		t.Fatalf("expected Karp min mean cycle 13.0, got %.4f", rep.TropicalSystem.MinMeanCycleWeight)
	}
	// Cycle 0->1->2->0 in maxPlusAdj has weight 18+15+27 = 60 / 3 = 20.0
	if math.Abs(rep.TropicalSystem.MaxMeanCycleWeight-20.0) > 1e-6 {
		t.Fatalf("expected Karp max mean cycle 20.0, got %.4f", rep.TropicalSystem.MaxMeanCycleWeight)
	}
	if len(rep.PolynomialBendRoots) != 3 {
		t.Fatalf("expected 3 tropical polynomial bend roots [1, 3, 5], got %v", rep.PolynomialBendRoots)
	}
	if math.Abs(rep.TurnaroundWorkflow.CriticalCyclePeriodMs-200.0) > 1e-6 || math.Abs(rep.TurnaroundWorkflow.SteadyStateHz-5.0) > 1e-6 {
		t.Fatalf("expected workflow critical period 200ms (5.0 Hz), got %+v", rep.TurnaroundWorkflow)
	}
	if !rep.ETCSInterlocking.TargetReachable || len(rep.ETCSInterlocking.WitnessActions) != 2 {
		t.Fatalf("expected ETCS interlocking TaktDispatched reachable in 2 steps, got %+v", rep.ETCSInterlocking)
	}
	if !rep.RollingStockBlossom.IsPerfect || rep.RollingStockBlossom.Cardinality != 3 {
		t.Fatalf("expected perfect matching of 3 trainset pairs, got %+v", rep.RollingStockBlossom)
	}
}

func TestTropicalTimetableHTTP(t *testing.T) {
	r := BuildRouter()

	req := httptest.NewRequest(http.MethodGet, "/api/v1/tropical-timetable/audit", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 OK from JSON endpoint, got %d", w.Code)
	}
	var rep TropicalTimetableReport
	if err := json.Unmarshal(w.Body.Bytes(), &rep); err != nil {
		t.Fatalf("failed to decode JSON: %v", err)
	}
	if rep.Status != "TROPICAL_EIGENVALUE_AND_ETCS_TAKT_VERIFIED" {
		t.Fatalf("unexpected status: %s", rep.Status)
	}

	reqHTML := httptest.NewRequest(http.MethodGet, "/", nil)
	wHTML := httptest.NewRecorder()
	r.ServeHTTP(wHTML, reqHTML)
	if wHTML.Code != http.StatusOK {
		t.Fatalf("expected 200 OK from HTML dashboard, got %d", wHTML.Code)
	}
	body := wHTML.Body.String()
	if !strings.Contains(body, "Sovereign Tropical Semiring") || !strings.Contains(body, "SHINKANSEN-TAKT-TOKAIDO-2026") {
		t.Fatalf("HTML dashboard missing expected content")
	}
}
