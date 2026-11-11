package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBuildArnoldiGMRESReport(t *testing.T) {
	rep, err := BuildArnoldiGMRESReport()
	if err != nil {
		t.Fatalf("BuildArnoldiGMRESReport failed: %v", err)
	}
	if rep.Platform != "sovereign-arnoldi-gmres" || rep.FlagshipNumber != 108 || rep.PrimitivesCount != 7 {
		t.Fatalf("unexpected flagship metadata: %+v", rep)
	}
	if !rep.ConvectionDiffusionGMRES.KrylovOrthonormalityVerified || !rep.ConvectionDiffusionGMRES.ArnoldiRelationVerified || !rep.ConvectionDiffusionGMRES.MonotonicResidualVerified || !rep.ConvectionDiffusionGMRES.GivensResidualIdentityVerified || !rep.ConvectionDiffusionGMRES.RitzTraceInvariantVerified || !rep.ConvectionDiffusionGMRES.LinearSystemConvergedVerified {
		t.Fatalf("Arnoldi GMRES certificates failed: %+v", rep.ConvectionDiffusionGMRES)
	}
	if !rep.SolverBridgeConvergedOK {
		t.Fatalf("expected solver.SolveNonSymmetricGMRES companion bridge check to pass")
	}
	if !rep.SymmetricLanczosPoisson.KrylovOrthonormalityVerified || !rep.ChebyshevSpectralBVP.SpectralExponentialDecayVerified {
		t.Fatalf("Lanczos or Chebyshev cross-check failed")
	}
	if !strings.Contains(rep.HeatmapSVG, `role="img"`) || !strings.Contains(rep.SplitPaneHTML, `role="separator"`) || !strings.Contains(rep.ShortcutAttr, `aria-keyshortcuts="Alt+A"`) {
		t.Fatalf("expected Thermosphere v0.9 heatmap, split pane, and Alt+A shortcut attributes")
	}
	if !rep.A11yAudit.Passed || !strings.Contains(rep.CSPImportMapHash, "sha256-") {
		t.Fatalf("expected passed A11y audit and sha256 CSP hash")
	}
}

func TestArnoldiGMRESHTTPServer(t *testing.T) {
	srv := NewServer()

	reqHealth := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	recHealth := httptest.NewRecorder()
	srv.ServeHTTP(recHealth, reqHealth)
	if recHealth.Code != http.StatusOK || !strings.Contains(recHealth.Body.String(), "sovereign-arnoldi-gmres") {
		t.Fatalf("healthz failed: code=%d body=%s", recHealth.Code, recHealth.Body.String())
	}

	reqDash := httptest.NewRequest(http.MethodGet, "/", nil)
	recDash := httptest.NewRecorder()
	srv.ServeHTTP(recDash, reqDash)
	if recDash.Code != http.StatusOK || !strings.Contains(recDash.Body.String(), "<svg") {
		t.Fatalf("unexpected dashboard response (%d): %s", recDash.Code, recDash.Body.String())
	}

	reqAPI := httptest.NewRequest(http.MethodGet, "/api/arnoldi/audit", nil)
	recAPI := httptest.NewRecorder()
	srv.ServeHTTP(recAPI, reqAPI)
	if recAPI.Code != http.StatusOK {
		t.Fatalf("expected 200 from /api/arnoldi/audit, got %d", recAPI.Code)
	}
	var payload ArnoldiGMRESReport
	if err := json.Unmarshal(recAPI.Body.Bytes(), &payload); err != nil {
		t.Fatalf("failed to decode JSON audit payload: %v", err)
	}
	if payload.Status != "ARNOLDI_GMRES_GIVENS_SOLVER_LANCZOS_CHEBYSHEV_THERMOSPHERE_VERIFIED" {
		t.Fatalf("unexpected JSON audit status: %s", payload.Status)
	}
}
