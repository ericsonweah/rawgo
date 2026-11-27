package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSemiconductorFabWorkflowAndEndpoints(t *testing.T) {
	rep, err := RunSemiconductorFabWorkflow()
	if err != nil {
		t.Fatalf("RunSemiconductorFabWorkflow failed: %v", err)
	}

	if rep.EUVScannerErlangCWaitProb <= 0 || rep.JacksonFabMeanCycleTimeHr <= 0 || rep.ClosedMVAFOUPThroughput <= 0 {
		t.Fatalf("unexpected queueing metrics: erlangC=%.4f cycle=%.4f mva=%.4f",
			rep.EUVScannerErlangCWaitProb, rep.JacksonFabMeanCycleTimeHr, rep.ClosedMVAFOUPThroughput)
	}
	if !strings.Contains(rep.ProvenanceCleanLotPolynomial, "t_cal_euv01") || rep.CounterfactualRevokedLots < 2 {
		t.Fatalf("unexpected provenance polynomial or counterfactual revocation: poly=%q revoked=%d",
			rep.ProvenanceCleanLotPolynomial, rep.CounterfactualRevokedLots)
	}
	if !rep.DelaunayEmptyCircleVerified || rep.DelaunayDieTriangles < 6 || rep.VoronoiThermalRidges < 6 {
		t.Fatalf("unexpected Delaunay/Voronoi die thermal mesh: emptyOK=%v tris=%d voronoi=%d",
			rep.DelaunayEmptyCircleVerified, rep.DelaunayDieTriangles, rep.VoronoiThermalRidges)
	}
	if rep.EUVStageFinalTrackingErrorNm >= 0.05 {
		t.Fatalf("expected PID reticle stage error < 0.05 nm, got %.6f nm", rep.EUVStageFinalTrackingErrorNm)
	}

	srv, err := NewSemiconductorFabServer()
	if err != nil {
		t.Fatalf("NewSemiconductorFabServer failed: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/v1/fab/report", nil)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK on /api/v1/fab/report, got %d", rec.Code)
	}
	var decoded SemiconductorFabReport
	if err := json.Unmarshal(rec.Body.Bytes(), &decoded); err != nil {
		t.Fatalf("failed to decode JSON report: %v", err)
	}
	if !decoded.DelaunayEmptyCircleVerified {
		t.Fatalf("expected EmptyCircleVerified=true")
	}

	reqHTML := httptest.NewRequest(http.MethodGet, "/", nil)
	recHTML := httptest.NewRecorder()
	srv.ServeHTTP(recHTML, reqHTML)
	if recHTML.Code != http.StatusOK || !strings.Contains(recHTML.Body.String(), "Semiconductor Fab") {
		t.Fatalf("unexpected HTML response: code=%d", recHTML.Code)
	}
}
