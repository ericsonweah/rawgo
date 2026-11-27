package main

import (
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBuildWENOHyperbolicReport(t *testing.T) {
	rep, err := BuildWENOHyperbolicReport()
	if err != nil {
		t.Fatalf("BuildWENOHyperbolicReport failed: %v", err)
	}
	if rep.Platform != "sovereign-weno-hyperbolic" || rep.FlagshipNumber != 106 || rep.PrimitivesCount != 7 {
		t.Fatalf("unexpected flagship metadata: %+v", rep)
	}
	if !rep.BurgersWENO5ZSimulation.PartitionOfUnityVerified || !rep.BurgersWENO5ZSimulation.DiscreteMassConservationVerified || !rep.BurgersWENO5ZSimulation.NonOscillatoryShockVerified {
		t.Fatalf("WENO5-Z Burgers simulation failed: %+v", rep.BurgersWENO5ZSimulation)
	}
	if !rep.FifthOrderConvergence.FifthOrderAccuracyVerified || !rep.FifthOrderConvergence.DiscreteMassConservationVerified || !rep.FifthOrderConvergence.NonOscillatoryShockVerified {
		t.Fatalf("WENO5-Z 5th-order convergence benchmark failed: %+v", rep.FifthOrderConvergence)
	}
	if !rep.FVMBridgeExactMatch {
		t.Fatalf("expected fvm.SimulateHyperbolicWENO5SSPRK3 bridge exact match")
	}
	if !rep.ChebyshevBoundaryLayer.SpectralExponentialDecayVerified || math.Abs(rep.LatticeBoltzmannChannel.MassDrift) > 1e-9 {
		t.Fatalf("Chebyshev or D2Q9 LBM check failed")
	}
	if !strings.Contains(rep.HeatmapSVG, `role="img"`) || !strings.Contains(rep.SplitPaneHTML, `role="separator"`) || !strings.Contains(rep.ShortcutAttr, `aria-keyshortcuts="Alt+W"`) {
		t.Fatalf("expected Thermosphere v0.9 heatmap, split pane, and Alt+W shortcut attributes")
	}
	if !rep.A11yAudit.Passed || !strings.Contains(rep.CSPImportMapHash, "sha256-") {
		t.Fatalf("expected passed A11y audit and sha256 CSP hash")
	}
}

func TestWENOHyperbolicHTTPServer(t *testing.T) {
	srv := NewServer()

	reqHealth := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	recHealth := httptest.NewRecorder()
	srv.ServeHTTP(recHealth, reqHealth)
	if recHealth.Code != http.StatusOK || !strings.Contains(recHealth.Body.String(), "sovereign-weno-hyperbolic") {
		t.Fatalf("healthz failed: code=%d body=%s", recHealth.Code, recHealth.Body.String())
	}

	reqDash := httptest.NewRequest(http.MethodGet, "/", nil)
	recDash := httptest.NewRecorder()
	srv.ServeHTTP(recDash, reqDash)
	if recDash.Code != http.StatusOK || !strings.Contains(recDash.Body.String(), "<svg") {
		t.Fatalf("unexpected dashboard response (%d): %s", recDash.Code, recDash.Body.String())
	}

	reqAPI := httptest.NewRequest(http.MethodGet, "/api/weno/audit", nil)
	recAPI := httptest.NewRecorder()
	srv.ServeHTTP(recAPI, reqAPI)
	if recAPI.Code != http.StatusOK {
		t.Fatalf("expected 200 from /api/weno/audit, got %d", recAPI.Code)
	}
	var payload WENOHyperbolicReport
	if err := json.Unmarshal(recAPI.Body.Bytes(), &payload); err != nil {
		t.Fatalf("failed to decode JSON audit payload: %v", err)
	}
	if payload.Status != "WENO5Z_SSPRK3_FVM_CHEBYSHEV_LBM_THERMOSPHERE_VERIFIED" {
		t.Fatalf("unexpected JSON audit status: %s", payload.Status)
	}
}
