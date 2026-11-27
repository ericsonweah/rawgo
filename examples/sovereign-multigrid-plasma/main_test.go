package main

import (
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBuildMultigridPlasmaReport(t *testing.T) {
	rep, err := BuildMultigridPlasmaReport()
	if err != nil {
		t.Fatalf("BuildMultigridPlasmaReport error: %v", err)
	}
	if rep.Platform != "sovereign-multigrid-plasma" {
		t.Fatalf("unexpected platform: %s", rep.Platform)
	}
	if rep.PrimitivesCount != 7 {
		t.Fatalf("expected 7 primitives, got %d", rep.PrimitivesCount)
	}

	// 1. V-Cycle 5-Level Poisson Multigrid
	if rep.PoissonVCycleMG.FinestGridSize != 33 || rep.PoissonVCycleMG.ResidualReductionRatio > 1e-7 {
		t.Fatalf("expected 33x33 finest grid and < 1e-7 residual reduction ratio, got %+v", rep.PoissonVCycleMG)
	}
	if rep.PoissonVCycleMG.ManufacturedL2Error > 0.002 || math.Abs(rep.PoissonVCycleMG.CenterValue-1.0) > 0.003 {
		t.Fatalf("expected manufactured L2 error < 0.002 and center value ~1.0, got %+v", rep.PoissonVCycleMG)
	}

	// 2. W-Cycle Debye-Screened Helmholtz Multigrid
	if rep.DebyeScreenedWCycleMG.CycleType != "W" || rep.DebyeScreenedWCycleMG.ResidualReductionRatio > 1e-7 {
		t.Fatalf("expected W-Cycle with < 1e-7 residual reduction ratio, got %+v", rep.DebyeScreenedWCycleMG)
	}
	if rep.DebyeScreenedWCycleMG.ManufacturedL2Error > 0.005 {
		t.Fatalf("expected W-Cycle manufactured L2 error < 0.005, got %.6f", rep.DebyeScreenedWCycleMG.ManufacturedL2Error)
	}

	// 3. Tensor Poisson V-Cycle Bridge
	if rep.TensorPoissonBridgeMG.FinestGridSize != 33 || rep.TensorPoissonBridgeMG.ManufacturedL2Error > 0.002 {
		t.Fatalf("expected Tensor V-Cycle 33x33 with L2 error < 0.002, got %+v", rep.TensorPoissonBridgeMG)
	}

	// 4. P1 Galerkin FEM & Alfvén FDTD Wave
	if rep.GalerkinCrossCheckFEM.L2Error > 0.015 || !rep.AlfvenWavePulseFDTD.CFLStable {
		t.Fatalf("expected FEM L2 error < 0.015 and CFL-stable Alfvén FDTD")
	}

	// 5. Exosphere v0.8 & Stratosphere v0.7
	if rep.HistoryActiveCycleScheme != "WCYCLE_4LVL_DEBYE" || !rep.HistoryCanUndo || !rep.HistoryCanRedo {
		t.Fatalf("unexpected LiveHistory state: cycle=%s undo=%v redo=%v", rep.HistoryActiveCycleScheme, rep.HistoryCanUndo, rep.HistoryCanRedo)
	}
	if !strings.Contains(rep.ViewTransitionAttr, "multigrid-potential-field-canvas") {
		t.Fatalf("missing view transition attr: %s", rep.ViewTransitionAttr)
	}
	if !strings.Contains(rep.IntersectAttr, "refine_dyadic_coarse_grid_level") {
		t.Fatalf("missing intersect attr: %s", rep.IntersectAttr)
	}
	if rep.DataGridView.TotalAll != 4 || !strings.Contains(rep.SparklineSVG, "<svg") {
		t.Fatalf("expected 4 datagrid rows and valid SVG sparkline")
	}
	if !rep.A11yAudit.Passed || !strings.Contains(rep.CSPImportMapHash, "sha256-") {
		t.Fatalf("expected passed A11y audit and sha256 CSP hash")
	}
}

func TestMultigridPlasmaHTTPServer(t *testing.T) {
	srv := NewServer()

	reqHealth := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	recHealth := httptest.NewRecorder()
	srv.ServeHTTP(recHealth, reqHealth)
	if recHealth.Code != http.StatusOK || !strings.Contains(recHealth.Body.String(), "sovereign-multigrid-plasma") {
		t.Fatalf("healthz failed: code=%d body=%s", recHealth.Code, recHealth.Body.String())
	}

	reqAudit := httptest.NewRequest(http.MethodGet, "/api/multigrid-plasma/audit", nil)
	recAudit := httptest.NewRecorder()
	srv.ServeHTTP(recAudit, reqAudit)
	if recAudit.Code != http.StatusOK {
		t.Fatalf("audit endpoint failed: code=%d", recAudit.Code)
	}
	var rep MultigridPlasmaReport
	if err := json.Unmarshal(recAudit.Body.Bytes(), &rep); err != nil {
		t.Fatalf("failed to decode JSON audit report: %v", err)
	}
	if rep.Status != "MULTIGRID_VCYCLE_WCYCLE_TENSOR_FEM_WAVEEQ_EXOSPHERE_VERIFIED" {
		t.Fatalf("unexpected status: %s", rep.Status)
	}

	reqIndex := httptest.NewRequest(http.MethodGet, "/", nil)
	recIndex := httptest.NewRecorder()
	srv.ServeHTTP(recIndex, reqIndex)
	if recIndex.Code != http.StatusOK || !strings.Contains(recIndex.Body.String(), "<svg") {
		t.Fatalf("index HTML failed: code=%d", recIndex.Code)
	}
}
