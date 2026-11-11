package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBuildChristofidesRoutingReport(t *testing.T) {
	rep, err := BuildChristofidesRoutingReport()
	if err != nil {
		t.Fatalf("BuildChristofidesRoutingReport error: %v", err)
	}
	if rep.Platform != "sovereign-christofides-routing" {
		t.Fatalf("unexpected platform: %s", rep.Platform)
	}
	if rep.PrimitivesCount != 7 {
		t.Fatalf("expected 7 primitives, got %d", rep.PrimitivesCount)
	}

	// 1. Christofides 3/2-Approximation Metric TSP & Held-Karp 1-Tree Bound
	if !rep.DroneCorridorTSP.MetricTriangleInequality || !rep.DroneCorridorTSP.ThreeHalvesBoundVerified || !rep.DroneCorridorTSP.ValidHamiltonianPermutation {
		t.Fatalf("expected valid metric TSP and 3/2 bound, got %+v", rep.DroneCorridorTSP)
	}
	if rep.DroneCorridorTSP.TwoOptCost > rep.DroneCorridorTSP.ChristofidesCost+1e-9 || rep.DroneCorridorTSP.UpperToLowerBoundRatio > 1.5 {
		t.Fatalf("expected 2-Opt cost <= Christofides cost and ratio <= 1.5, got %+v", rep.DroneCorridorTSP)
	}

	// 2. Geo Waypoint Tour Bridge
	if !rep.GeoWaypointTour.ThreeHalvesBoundVerified || len(rep.GeoWaypointTour.OrderedWaypointIDs) != 6 {
		t.Fatalf("expected verified 6-waypoint geo tour, got %+v", rep.GeoWaypointTour)
	}

	// 3. Delaunay & Min-Cost Max-Flow
	if !rep.DepotDelaunayMesh.EmptyCircleVerified || rep.CargoFleetMinCostFlow.MaxFlow != 40 || !rep.CargoFleetMinCostFlow.ComplementarySlacknessVerified {
		t.Fatalf("expected verified Delaunay mesh and 40-unit min-cost flow")
	}

	// 4. Exosphere v0.8 & Stratosphere v0.7
	if rep.HistoryActiveRoutePolicy != "CHRISTOFIDES_2OPT" || !rep.HistoryCanUndo || !rep.HistoryCanRedo {
		t.Fatalf("unexpected LiveHistory state: policy=%s undo=%v redo=%v", rep.HistoryActiveRoutePolicy, rep.HistoryCanUndo, rep.HistoryCanRedo)
	}
	if !strings.Contains(rep.ViewTransitionAttr, "christofides-tsp-corridor-canvas") {
		t.Fatalf("missing view transition attr: %s", rep.ViewTransitionAttr)
	}
	if !strings.Contains(rep.IntersectAttr, "optimize_next_fleet_sector") {
		t.Fatalf("missing intersect attr: %s", rep.IntersectAttr)
	}
	if rep.DataGridView.TotalAll != 4 || !strings.Contains(rep.SparklineSVG, "<svg") {
		t.Fatalf("expected 4 datagrid rows and valid SVG sparkline")
	}
	if !rep.A11yAudit.Passed || !strings.Contains(rep.CSPImportMapHash, "sha256-") {
		t.Fatalf("expected passed A11y audit and sha256 CSP hash")
	}
}

func TestChristofidesRoutingHTTPServer(t *testing.T) {
	srv := NewServer()

	reqHealth := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	recHealth := httptest.NewRecorder()
	srv.ServeHTTP(recHealth, reqHealth)
	if recHealth.Code != http.StatusOK || !strings.Contains(recHealth.Body.String(), "sovereign-christofides-routing") {
		t.Fatalf("healthz failed: code=%d body=%s", recHealth.Code, recHealth.Body.String())
	}

	reqAudit := httptest.NewRequest(http.MethodGet, "/api/christofides-routing/audit", nil)
	recAudit := httptest.NewRecorder()
	srv.ServeHTTP(recAudit, reqAudit)
	if recAudit.Code != http.StatusOK {
		t.Fatalf("audit endpoint failed: code=%d", recAudit.Code)
	}
	var rep ChristofidesRoutingReport
	if err := json.Unmarshal(recAudit.Body.Bytes(), &rep); err != nil {
		t.Fatalf("failed to decode JSON audit report: %v", err)
	}
	if rep.Status != "CHRISTOFIDES_3_2_HELDKARP_GEO_DELAUNAY_MINCOSTFLOW_EXOSPHERE_VERIFIED" {
		t.Fatalf("unexpected status: %s", rep.Status)
	}

	reqIndex := httptest.NewRequest(http.MethodGet, "/", nil)
	recIndex := httptest.NewRecorder()
	srv.ServeHTTP(recIndex, reqIndex)
	if recIndex.Code != http.StatusOK || !strings.Contains(recIndex.Body.String(), "<svg") {
		t.Fatalf("index HTML failed: code=%d", recIndex.Code)
	}
}
