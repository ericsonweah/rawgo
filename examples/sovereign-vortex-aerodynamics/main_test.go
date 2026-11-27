package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBuildVortexAerodynamicsReport(t *testing.T) {
	rep, err := BuildVortexAerodynamicsReport()
	if err != nil {
		t.Fatalf("BuildVortexAerodynamicsReport error: %v", err)
	}
	if rep.Platform != "sovereign-vortex-aerodynamics" {
		t.Fatalf("unexpected platform: %s", rep.Platform)
	}
	if rep.PrimitivesCount != 7 {
		t.Fatalf("expected 7 primitives, got %d", rep.PrimitivesCount)
	}

	// 1. Biot-Savart Kelvin Circulation, Linear/Angular Impulse & Kirchhoff-Routh Hamiltonian Conservation
	if !rep.WingtipWakeBiotSavart.KelvinCirculationVerified || !rep.WingtipWakeBiotSavart.LinearImpulseConserved || !rep.WingtipWakeBiotSavart.AngularImpulseConserved || !rep.WingtipWakeBiotSavart.HamiltonianEnergyConserved {
		t.Fatalf("expected all 4 Biot-Savart Noether/fluid conservation laws verified, got %+v", rep.WingtipWakeBiotSavart)
	}

	// 2. Sim Biot-Savart Bridge, Monaghan SPH & D2Q9 LBM
	if !rep.SimPointVortexBridge.KelvinCirculationVerified || !rep.SimPointVortexBridge.HamiltonianEnergyConserved {
		t.Fatalf("expected Sim point-vortex bridge verified, got %+v", rep.SimPointVortexBridge)
	}
	if !rep.SplashdownBoundarySPH.TotalMassConserved || !rep.SplashdownBoundarySPH.PairwiseForceAntisymmetryVerified {
		t.Fatalf("expected SPH mass conservation and force antisymmetry, got %+v", rep.SplashdownBoundarySPH)
	}

	// 3. Exosphere v0.8 & Stratosphere v0.7
	if rep.HistoryActiveCoreModel != "KIRCHHOFF_ROUTH_SYMPLECTIC" || !rep.HistoryCanUndo || !rep.HistoryCanRedo {
		t.Fatalf("unexpected LiveHistory state: core=%s undo=%v redo=%v", rep.HistoryActiveCoreModel, rep.HistoryCanUndo, rep.HistoryCanRedo)
	}
	if !strings.Contains(rep.ViewTransitionAttr, "vortex-biot-savart-wake-canvas") {
		t.Fatalf("missing view transition attr: %s", rep.ViewTransitionAttr)
	}
	if !strings.Contains(rep.IntersectAttr, "advect_next_wake_vortex_filament_turn") {
		t.Fatalf("missing intersect attr: %s", rep.IntersectAttr)
	}
	if rep.DataGridView.TotalAll != 4 || !strings.Contains(rep.SparklineSVG, "<svg") {
		t.Fatalf("expected 4 datagrid rows and valid SVG sparkline")
	}
	if !rep.A11yAudit.Passed || !strings.Contains(rep.CSPImportMapHash, "sha256-") {
		t.Fatalf("expected passed A11y audit and sha256 CSP hash")
	}
}

func TestVortexAerodynamicsHTTPServer(t *testing.T) {
	srv := NewServer()

	reqHealth := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	recHealth := httptest.NewRecorder()
	srv.ServeHTTP(recHealth, reqHealth)
	if recHealth.Code != http.StatusOK || !strings.Contains(recHealth.Body.String(), "sovereign-vortex-aerodynamics") {
		t.Fatalf("healthz failed: code=%d body=%s", recHealth.Code, recHealth.Body.String())
	}

	reqAudit := httptest.NewRequest(http.MethodGet, "/api/vortex-aerodynamics/audit", nil)
	recAudit := httptest.NewRecorder()
	srv.ServeHTTP(recAudit, reqAudit)
	if recAudit.Code != http.StatusOK {
		t.Fatalf("audit endpoint failed: code=%d", recAudit.Code)
	}
	var rep VortexAerodynamicsReport
	if err := json.Unmarshal(recAudit.Body.Bytes(), &rep); err != nil {
		t.Fatalf("failed to decode JSON audit report: %v", err)
	}
	if rep.Status != "BIOT_SAVART_KELVIN_KIRCHHOFF_ROUTH_SIM_SPH_LBM_EXOSPHERE_VERIFIED" {
		t.Fatalf("unexpected status: %s", rep.Status)
	}

	reqIndex := httptest.NewRequest(http.MethodGet, "/", nil)
	recIndex := httptest.NewRecorder()
	srv.ServeHTTP(recIndex, reqIndex)
	if recIndex.Code != http.StatusOK || !strings.Contains(recIndex.Body.String(), "<svg") {
		t.Fatalf("index HTML failed: code=%d", recIndex.Code)
	}
}
