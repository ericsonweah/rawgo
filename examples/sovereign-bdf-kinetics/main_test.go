package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBuildBDFKineticsReport(t *testing.T) {
	rep, err := BuildBDFKineticsReport()
	if err != nil {
		t.Fatalf("BuildBDFKineticsReport failed: %v", err)
	}
	if rep.Platform != "sovereign-bdf-kinetics" || rep.FlagshipNumber != 110 || rep.PrimitivesCount != 7 {
		t.Fatalf("unexpected flagship metadata: %+v", rep)
	}
	if rep.Milestone != "110_SOVEREIGN_FLAGSHIP_APPLICATIONS_MILESTONE" {
		t.Fatalf("unexpected milestone tag: %s", rep.Milestone)
	}
	if !rep.RobertsonStiffBDF.GearOrderConditionsVerified || !rep.RobertsonStiffBDF.DahlquistWedgeVerified || !rep.RobertsonStiffBDF.NonlinearNewtonConvergedVerified || !rep.RobertsonStiffBDF.MassOrAnalyticalInvariantVerified || rep.RobertsonStiffBDF.StepDynamicRange < 1e5 {
		t.Fatalf("Gear BDF stiff kinetics certificates failed: %+v", rep.RobertsonStiffBDF)
	}
	if !rep.ODEBridgeMassConservedOK {
		t.Fatalf("expected ode.IntegrateGearBDF companion bridge mass conservation to pass")
	}
	if !rep.NonStiffHarmonicDOPRI5.FSALPropertyVerified || !rep.Yoshida6HamiltonianOrbit.SymplecticityVerified {
		t.Fatalf("DOPRI5(4) or Yoshida-6 cross-check failed")
	}
	if !strings.Contains(rep.HeatmapSVG, `role="img"`) || !strings.Contains(rep.SplitPaneHTML, `role="separator"`) || !strings.Contains(rep.ShortcutAttr, `aria-keyshortcuts="Alt+F"`) {
		t.Fatalf("expected Thermosphere v0.9 heatmap, split pane, and Alt+F shortcut attributes")
	}
	if !rep.A11yAudit.Passed || !strings.Contains(rep.CSPImportMapHash, "sha256-") {
		t.Fatalf("expected passed A11y audit and sha256 CSP hash")
	}
}

func TestBDFKineticsHTTPServer(t *testing.T) {
	srv := NewServer()

	reqHealth := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	recHealth := httptest.NewRecorder()
	srv.ServeHTTP(recHealth, reqHealth)
	if recHealth.Code != http.StatusOK || !strings.Contains(recHealth.Body.String(), "110_SOVEREIGN_FLAGSHIP_APPLICATIONS_MILESTONE") {
		t.Fatalf("healthz failed: code=%d body=%s", recHealth.Code, recHealth.Body.String())
	}

	reqDash := httptest.NewRequest(http.MethodGet, "/", nil)
	recDash := httptest.NewRecorder()
	srv.ServeHTTP(recDash, reqDash)
	if recDash.Code != http.StatusOK || !strings.Contains(recDash.Body.String(), "<svg") {
		t.Fatalf("unexpected dashboard response (%d): %s", recDash.Code, recDash.Body.String())
	}

	reqAPI := httptest.NewRequest(http.MethodGet, "/api/bdf/audit", nil)
	recAPI := httptest.NewRecorder()
	srv.ServeHTTP(recAPI, reqAPI)
	if recAPI.Code != http.StatusOK {
		t.Fatalf("expected 200 from /api/bdf/audit, got %d", recAPI.Code)
	}
	var payload BDFKineticsReport
	if err := json.Unmarshal(recAPI.Body.Bytes(), &payload); err != nil {
		t.Fatalf("failed to decode JSON audit payload: %v", err)
	}
	if payload.Status != "MILESTONE_110_GEAR_BDF_DAHLQUIST_ODE_RK45_SYMPLECTIC_THERMOSPHERE_VERIFIED" {
		t.Fatalf("unexpected JSON audit status: %s", payload.Status)
	}
}
