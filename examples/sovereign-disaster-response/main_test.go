package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDisasterResponsePipeline(t *testing.T) {
	rep, err := RunDisasterResponsePipeline()
	if err != nil {
		t.Fatalf("RunDisasterResponsePipeline failed: %v", err)
	}
	if !rep.EmptyCircleVerified {
		t.Fatalf("expected Delaunay empty circumcircle invariant to hold")
	}
	if rep.DelaunayTriangleCount <= 0 || rep.VoronoiEdgeCount <= 0 {
		t.Fatalf("expected positive Delaunay triangles (%d) and Voronoi edges (%d)", rep.DelaunayTriangleCount, rep.VoronoiEdgeCount)
	}
	if rep.NearestVoronoiShelter != "SHELTER-BRAVO-CENTRAL" {
		t.Fatalf("expected nearest Voronoi shelter SHELTER-BRAVO-CENTRAL, got %s", rep.NearestVoronoiShelter)
	}
	if !rep.FloodZoneRayCastContained {
		t.Fatalf("expected incident epicenter to be inside flood polygon via Jordan ray-casting")
	}
	if rep.ExpectedTriageWaitMinutes <= 0 || rep.ErlangCWaitProb <= 0 {
		t.Fatalf("expected positive Erlang-C triage metrics, got C=%f Wq=%f", rep.ErlangCWaitProb, rep.ExpectedTriageWaitMinutes)
	}
	if !strings.Contains(rep.EvacClearanceHowPoly, "+") {
		t.Fatalf("expected multi-witness How-polynomial for evacuation clearance, got %q", rep.EvacClearanceHowPoly)
	}
	if !rep.SatComRecoveredExact {
		t.Fatalf("expected exact Luby Transform fountain code recovery over lossy SatCom link")
	}
	if rep.HammingCorrectedSyndrome != 4 {
		t.Fatalf("expected Hamming(7,4) syndrome=4, got %d", rep.HammingCorrectedSyndrome)
	}
}

func TestDisasterResponseHTTP(t *testing.T) {
	r := NewDisasterResponseRouter()

	req := httptest.NewRequest(http.MethodGet, "/api/v1/disaster/status", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d: %s", rec.Code, rec.Body.String())
	}
	var rep DisasterResponseReport
	if err := json.Unmarshal(rec.Body.Bytes(), &rep); err != nil {
		t.Fatalf("failed to decode JSON: %v", err)
	}
	if !rep.EmptyCircleVerified || !rep.SatComRecoveredExact {
		t.Fatalf("unexpected status payload: %+v", rep)
	}

	reqDash := httptest.NewRequest(http.MethodGet, "/dashboard", nil)
	recDash := httptest.NewRecorder()
	r.ServeHTTP(recDash, reqDash)
	if recDash.Code != http.StatusOK {
		t.Fatalf("expected 200 OK for /dashboard, got %d", recDash.Code)
	}
	if !strings.Contains(recDash.Body.String(), "SHELTER-BRAVO-CENTRAL") {
		t.Fatalf("expected nearest Voronoi shelter in dashboard HTML")
	}
}
