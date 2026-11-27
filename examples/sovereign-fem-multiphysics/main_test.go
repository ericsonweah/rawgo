package main

import (
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestFEMMultiphysicsReport(t *testing.T) {
	rep, err := BuildFEMMultiphysicsReport()
	if err != nil {
		t.Fatalf("BuildFEMMultiphysicsReport failed: %v", err)
	}
	if rep.PrimitivesCount != 7 {
		t.Fatalf("expected 7 primitives, got %d", rep.PrimitivesCount)
	}
	// Verify 2D P1 Galerkin FEM manufactured eigenmode accuracy (u*(0.5,0.5) = 1.0, L2 error < 0.015)
	if rep.ManufacturedEigenFEM.L2Error > 0.015 || math.Abs(rep.ManufacturedEigenFEM.CenterValue-1.0) > 0.02 {
		t.Fatalf("expected accurate P1 Galerkin FEM eigenmode solution, got L2=%f center=%f",
			rep.ManufacturedEigenFEM.L2Error, rep.ManufacturedEigenFEM.CenterValue)
	}
	if rep.HelmholtzReactionFEM.EnergyNorm <= 0 || rep.SpatialThermalFEM.PeakValue <= 0 {
		t.Fatalf("expected positive Helmholtz and spatial thermal FEM norms")
	}
	// Verify coupled LBM cooling and Delaunay sensor mesh
	if math.Abs(rep.CoupledCoolingLBM.MassDrift) > 1e-6 || !rep.ProbeDelaunayMesh.EmptyCircleVerified {
		t.Fatalf("expected LBM mass conservation and Delaunay empty-circle verification")
	}
	// Verify Stratosphere v0.7 Sparkline SVG, LiveDataGrid & Zenith v0.4 A11y
	if !strings.Contains(rep.SparklineSVG, `data-live-chart="sparkline"`) || rep.DataGridView.TotalFiltered != 3 {
		t.Fatalf("expected Stratosphere v0.7 sparkline and 3 data grid rows")
	}
	if !rep.A11yAudit.Passed {
		t.Fatalf("expected passed A11y audit, got %+v", rep.A11yAudit)
	}
}

func TestFEMMultiphysicsHTTPServer(t *testing.T) {
	srv := NewServer()

	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	w := httptest.NewRecorder()
	srv.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 on /healthz, got %d", w.Code)
	}

	req = httptest.NewRequest(http.MethodGet, "/api/v1/fem-multiphysics/report", nil)
	w = httptest.NewRecorder()
	srv.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 on /api/v1/fem-multiphysics/report, got %d", w.Code)
	}
	var rep FEMMultiphysicsReport
	if err := json.Unmarshal(w.Body.Bytes(), &rep); err != nil {
		t.Fatalf("unmarshal report failed: %v", err)
	}
	if rep.Status != "VERIFIED_P1_GALERKIN_FEM_AND_LBM_MULTIPHYSICS_OK" {
		t.Fatalf("unexpected status: %s", rep.Status)
	}

	req = httptest.NewRequest(http.MethodGet, "/", nil)
	w = httptest.NewRecorder()
	srv.ServeHTTP(w, req)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Sovereign 2D P1 Galerkin") {
		t.Fatalf("expected HTML dashboard on /, got code=%d", w.Code)
	}
}
