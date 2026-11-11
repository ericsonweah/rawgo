package main

import (
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPorousCFDReport(t *testing.T) {
	rep, err := BuildPorousCFDReport()
	if err != nil {
		t.Fatalf("BuildPorousCFDReport failed: %v", err)
	}
	if rep.PrimitivesCount != 7 {
		t.Fatalf("expected 7 primitives, got %d", rep.PrimitivesCount)
	}
	// Verify D2Q9 LBM mass conservation, positive streamwise velocity, vorticity, and Darcy permeability
	if math.Abs(rep.PorousChannelLBM.MassDrift) > 1e-6 {
		t.Fatalf("expected D2Q9 mass conservation drift <= 1e-6, got %e", rep.PorousChannelLBM.MassDrift)
	}
	if rep.PorousChannelLBM.MeanUx <= 0 || rep.PorousChannelLBM.DarcyPermeability <= 0 {
		t.Fatalf("expected positive streamwise velocity and Darcy permeability, got ux=%f K=%f",
			rep.PorousChannelLBM.MeanUx, rep.PorousChannelLBM.DarcyPermeability)
	}
	if rep.PorousChannelLBM.MaxAbsVorticity <= 0 {
		t.Fatalf("expected positive obstacle wake vorticity, got %f", rep.PorousChannelLBM.MaxAbsVorticity)
	}
	// Verify Datacenter Airflow LBM bridge
	if rep.DatacenterAirflow.MeanAirflowUx <= 0 || rep.DatacenterAirflow.MaxWakeVorticity <= 0 {
		t.Fatalf("expected positive datacenter airflow and wake vorticity, got %+v", rep.DatacenterAirflow)
	}
	// Verify Bowyer-Watson Delaunay empty-circumcircle invariant and Voronoi dual diagram
	if !rep.SensorMeshDelaunay.EmptyCircleVerified || len(rep.SensorMeshDelaunay.Triangles) < 5 {
		t.Fatalf("expected verified Delaunay empty-circle mesh, got %+v", rep.SensorMeshDelaunay)
	}
	if len(rep.SensorMeshDelaunay.VoronoiEdges) == 0 || !rep.HullContainsProbe {
		t.Fatalf("expected Voronoi dual edges and interior probe inside convex hull")
	}
	// Verify Geo Delaunay-Voronoi bridge
	if !rep.GeoVoronoiMesh.EmptyCircleVerified || rep.GeoVoronoiMesh.NearestSiteID != "aisle-sensor-B1" {
		t.Fatalf("expected nearest Voronoi cell aisle-sensor-B1, got %+v", rep.GeoVoronoiMesh)
	}
	// Verify Zenith v0.4 & Apex v0.5
	if !rep.A11yAudit.Passed || !rep.WizardCompleted || rep.ActiveCollaborators != 1 {
		t.Fatalf("expected passed A11y audit and completed wizard, got a11y=%+v completed=%v",
			rep.A11yAudit, rep.WizardCompleted)
	}
}

func TestPorousCFDHTTPServer(t *testing.T) {
	srv := NewServer()

	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	w := httptest.NewRecorder()
	srv.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 on /healthz, got %d", w.Code)
	}

	req = httptest.NewRequest(http.MethodGet, "/api/v1/porous-cfd/report", nil)
	w = httptest.NewRecorder()
	srv.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 on /api/v1/porous-cfd/report, got %d", w.Code)
	}
	var rep PorousCFDReport
	if err := json.Unmarshal(w.Body.Bytes(), &rep); err != nil {
		t.Fatalf("unmarshal report failed: %v", err)
	}
	if rep.Status != "VERIFIED_D2Q9_NAVIER_STOKES_AND_DELAUNAY_VORONOI_OK" {
		t.Fatalf("unexpected status: %s", rep.Status)
	}

	req = httptest.NewRequest(http.MethodGet, "/", nil)
	w = httptest.NewRecorder()
	srv.ServeHTTP(w, req)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Sovereign Porous Media CFD") {
		t.Fatalf("expected HTML dashboard on /, got code=%d", w.Code)
	}
}
