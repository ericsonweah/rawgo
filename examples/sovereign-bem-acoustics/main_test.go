package main

import (
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBuildBEMAcousticsReport(t *testing.T) {
	rep, err := BuildBEMAcousticsReport()
	if err != nil {
		t.Fatalf("BuildBEMAcousticsReport error: %v", err)
	}
	if rep.Platform != "sovereign-bem-acoustics" {
		t.Fatalf("unexpected platform: %s", rep.Platform)
	}
	if rep.PrimitivesCount != 7 {
		t.Fatalf("expected 7 primitives, got %d", rep.PrimitivesCount)
	}

	// 1. 48-Panel 2D Laplace BEM Green's Function Integral Equation
	if !rep.HarmonicCircleBEM.GaussFluxConserved || math.Abs(rep.HarmonicCircleBEM.NetBoundaryFlux) > 1e-2 {
		t.Fatalf("expected Gauss boundary flux conservation, got %+v", rep.HarmonicCircleBEM)
	}
	if rep.HarmonicCircleBEM.InteriorL2Error > 0.01 || rep.HarmonicCircleBEM.RowSumDoubleLayerMaxErr > 1e-14 {
		t.Fatalf("expected BEM interior L2 error < 0.01 and exact rigid-body row-sum identity, got %+v", rep.HarmonicCircleBEM)
	}

	// 2. Spatial BEM Bridge, Multigrid V-Cycle & P1 Galerkin FEM
	if !rep.SpatialLaplaceBEM.GaussFluxConserved || rep.SpatialLaplaceBEM.InteriorL2Error > 0.01 {
		t.Fatalf("expected spatial BEM Gauss flux conservation and L2 error < 0.01, got %+v", rep.SpatialLaplaceBEM)
	}
	if rep.InteriorMultigridVCycle.ManufacturedL2Error > 0.002 || rep.InteriorGalerkinFEM.L2Error > 0.005 {
		t.Fatalf("expected Multigrid and FEM cross-solvers to converge accurately")
	}

	// 3. Exosphere v0.8 & Stratosphere v0.7
	if rep.HistoryActiveQuadrature != "RIGID_BODY_ROWSUM" || !rep.HistoryCanUndo || !rep.HistoryCanRedo {
		t.Fatalf("unexpected LiveHistory state: quad=%s undo=%v redo=%v", rep.HistoryActiveQuadrature, rep.HistoryCanUndo, rep.HistoryCanRedo)
	}
	if !strings.Contains(rep.ViewTransitionAttr, "bem-greens-function-contour-canvas") {
		t.Fatalf("missing view transition attr: %s", rep.ViewTransitionAttr)
	}
	if !strings.Contains(rep.IntersectAttr, "evaluate_sommerfeld_far_field_pattern") {
		t.Fatalf("missing intersect attr: %s", rep.IntersectAttr)
	}
	if rep.DataGridView.TotalAll != 4 || !strings.Contains(rep.SparklineSVG, "<svg") {
		t.Fatalf("expected 4 datagrid rows and valid SVG sparkline")
	}
	if !rep.A11yAudit.Passed || !strings.Contains(rep.CSPImportMapHash, "sha256-") {
		t.Fatalf("expected passed A11y audit and sha256 CSP hash")
	}
}

func TestBEMAcousticsHTTPServer(t *testing.T) {
	srv := NewServer()

	reqHealth := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	recHealth := httptest.NewRecorder()
	srv.ServeHTTP(recHealth, reqHealth)
	if recHealth.Code != http.StatusOK || !strings.Contains(recHealth.Body.String(), "sovereign-bem-acoustics") {
		t.Fatalf("healthz failed: code=%d body=%s", recHealth.Code, recHealth.Body.String())
	}

	reqAudit := httptest.NewRequest(http.MethodGet, "/api/bem-acoustics/audit", nil)
	recAudit := httptest.NewRecorder()
	srv.ServeHTTP(recAudit, reqAudit)
	if recAudit.Code != http.StatusOK {
		t.Fatalf("audit endpoint failed: code=%d", recAudit.Code)
	}
	var rep BEMAcousticsReport
	if err := json.Unmarshal(recAudit.Body.Bytes(), &rep); err != nil {
		t.Fatalf("failed to decode JSON audit report: %v", err)
	}
	if rep.Status != "BEM_GREENS_FUNCTION_GAUSS_FLUX_SPATIAL_MULTIGRID_FEM_EXOSPHERE_VERIFIED" {
		t.Fatalf("unexpected status: %s", rep.Status)
	}

	reqIndex := httptest.NewRequest(http.MethodGet, "/", nil)
	recIndex := httptest.NewRecorder()
	srv.ServeHTTP(recIndex, reqIndex)
	if recIndex.Code != http.StatusOK || !strings.Contains(recIndex.Body.String(), "<svg") {
		t.Fatalf("index HTML failed: code=%d", recIndex.Code)
	}
}
