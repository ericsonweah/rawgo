package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestStructuralReliabilityReport(t *testing.T) {
	rep, err := BuildStructuralReliabilityReport()
	if err != nil {
		t.Fatalf("BuildStructuralReliabilityReport failed: %v", err)
	}
	if rep.PrimitivesCount != 7 {
		t.Fatalf("expected 7 primitives, got %d", rep.PrimitivesCount)
	}
	// Verify 2D P1 Galerkin FEM manufactured eigenmode convergence
	if rep.WingPlateFEM.L2Error <= 0 || rep.WingPlateFEM.L2Error > 0.005 || rep.WingPlateFEM.EnergyNorm < 2.2 {
		t.Fatalf("unexpected wing plate FEM metrics: %+v", rep.WingPlateFEM)
	}
	// Verify Bowyer-Watson Delaunay empty-circumcircle invariant
	if !rep.TrussDelaunayMesh.EmptyCircleVerified || len(rep.TrussDelaunayMesh.Triangles) < 6 {
		t.Fatalf("expected verified Delaunay truss triangulation, got %+v", rep.TrussDelaunayMesh)
	}
	// Verify Tutte spanning trees (21 for 3-triangle fan truss) and high all-terminal reliability
	if rep.TrussTutteReliability.SpanningTrees != 21 || rep.TrussTutteReliability.AllTerminalReliability < 0.99 {
		t.Fatalf("expected 21 spanning trees and R_G(0.96) > 0.99, got %+v", rep.TrussTutteReliability)
	}
	// Verify PELT exact changepoints at [8, 16] and CUSUM alarms
	if len(rep.AcousticEmissionPELT.Changepoints) != 2 || rep.AcousticEmissionPELT.Changepoints[0] != 8 || rep.AcousticEmissionPELT.Changepoints[1] != 16 {
		t.Fatalf("expected PELT changepoints [8, 16], got %v", rep.AcousticEmissionPELT.Changepoints)
	}
	if len(rep.AcousticEmissionPELT.CUSUMAlarmIndices) == 0 {
		t.Fatalf("expected CUSUM alarms during 68 dB micro-crack burst")
	}
	// Verify Stratosphere v0.7 Kanban movement & Zenith v0.4 A11y audit
	if len(rep.KanbanLanes[1].Items) != 1 || !rep.A11yAudit.Passed {
		t.Fatalf("expected 1 stabilized Kanban item and passed A11y audit")
	}
}

func TestStructuralReliabilityHTTPServer(t *testing.T) {
	srv := NewServer()

	req := httptest.NewRequest(http.MethodGet, "/api/structural/audit", nil)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK on /api/structural/audit, got %d: %s", rec.Code, rec.Body.String())
	}
	var rep StructuralReliabilityReport
	if err := json.Unmarshal(rec.Body.Bytes(), &rep); err != nil {
		t.Fatalf("failed to decode JSON: %v", err)
	}
	if rep.Status != "STRUCTURAL_FEM_TUTTE_PELT_VERIFIED" {
		t.Fatalf("unexpected status: %s", rep.Status)
	}

	reqHTML := httptest.NewRequest(http.MethodGet, "/", nil)
	recHTML := httptest.NewRecorder()
	srv.ServeHTTP(recHTML, reqHTML)
	if recHTML.Code != http.StatusOK || !strings.Contains(recHTML.Body.String(), "<svg") {
		t.Fatalf("expected HTML dashboard with SVG sparkline, got code=%d", recHTML.Code)
	}
}
