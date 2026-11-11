package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBuildSymplecticHamiltonianReport(t *testing.T) {
	rep, err := BuildSymplecticHamiltonianReport()
	if err != nil {
		t.Fatalf("BuildSymplecticHamiltonianReport failed: %v", err)
	}
	if rep.Platform != "sovereign-symplectic-hamiltonian" || rep.FlagshipNumber != 98 || rep.PrimitivesCount != 7 {
		t.Fatalf("unexpected flagship metadata: %+v", rep)
	}
	if !rep.Yoshida6Kepler.OrderConditionsVerified || !rep.Yoshida6Kepler.SymplecticityVerified || !rep.Yoshida6Kepler.LiouvilleVolumeVerified || !rep.Yoshida6Kepler.TimeReversibilityVerified || !rep.Yoshida6Kepler.ShadowEnergyVerified {
		t.Fatalf("expected Yoshida6 BCH/Poincare/Liouville/Reversibility/Shadow-Energy certificates: %+v", rep.Yoshida6Kepler)
	}
	if !rep.BridgeLiouvilleVerified || !rep.DOPRI5ReferenceCheck.AnalyticalOrInvariantVerified || rep.AstrometricRTSSmooth.VarianceReductionPc <= 0 {
		t.Fatalf("companion ODE / DOPRI5 / RTS verification failed")
	}
	if !strings.Contains(rep.HeatmapSVG, `role="img"`) || !strings.Contains(rep.SplitPaneHTML, `role="separator"`) || !strings.Contains(rep.ShortcutAttr, `aria-keyshortcuts="Alt+Y"`) {
		t.Fatalf("expected Thermosphere v0.9 heatmap, split pane, and shortcut attributes")
	}
	if !rep.A11yAudit.Passed || !strings.Contains(rep.CSPImportMapHash, "sha256-") {
		t.Fatalf("expected passed A11y audit and sha256 CSP hash")
	}
}

func TestSymplecticHamiltonianHTTPServer(t *testing.T) {
	srv := NewServer()

	reqHealth := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	recHealth := httptest.NewRecorder()
	srv.ServeHTTP(recHealth, reqHealth)
	if recHealth.Code != http.StatusOK || !strings.Contains(recHealth.Body.String(), "sovereign-symplectic-hamiltonian") {
		t.Fatalf("healthz failed: code=%d body=%s", recHealth.Code, recHealth.Body.String())
	}

	reqDash := httptest.NewRequest(http.MethodGet, "/", nil)
	recDash := httptest.NewRecorder()
	srv.ServeHTTP(recDash, reqDash)
	if recDash.Code != http.StatusOK || !strings.Contains(recDash.Body.String(), "<svg") {
		t.Fatalf("unexpected dashboard response (%d): %s", recDash.Code, recDash.Body.String())
	}

	reqAPI := httptest.NewRequest(http.MethodGet, "/api/symplectic/audit", nil)
	recAPI := httptest.NewRecorder()
	srv.ServeHTTP(recAPI, reqAPI)
	if recAPI.Code != http.StatusOK {
		t.Fatalf("expected 200 from /api/symplectic/audit, got %d", recAPI.Code)
	}
	var payload SymplecticHamiltonianReport
	if err := json.Unmarshal(recAPI.Body.Bytes(), &payload); err != nil {
		t.Fatalf("failed to decode JSON audit payload: %v", err)
	}
	if payload.Status != "SYMPLECTIC_YOSHIDA6_POINCARE_LIOUVILLE_RK45_THERMOSPHERE_VERIFIED" {
		t.Fatalf("unexpected JSON audit status: %s", payload.Status)
	}
}
