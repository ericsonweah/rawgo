package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBuildFVMShockTubeReport(t *testing.T) {
	rep, err := BuildFVMShockTubeReport()
	if err != nil {
		t.Fatalf("BuildFVMShockTubeReport failed: %v", err)
	}
	if rep.PrimitivesCount != 7 {
		t.Fatalf("expected 7 composed primitives, got %d", rep.PrimitivesCount)
	}
	if !rep.BurgersShockTubeFVM.MassConserved || rep.BurgersShockTubeFVM.MassDefect > 1e-11 {
		t.Fatalf("expected conservation of integral mass (< 1e-11), got %e", rep.BurgersShockTubeFVM.MassDefect)
	}
	if !rep.BurgersShockTubeFVM.TVDVerified {
		t.Fatalf("expected MUSCL-TVD property TV(u^n) <= TV(u^0) to hold")
	}
	if !rep.SimTrafficShockBridge.MassConserved || !rep.SimTrafficShockBridge.TVDVerified {
		t.Fatalf("expected Sim FVM traffic bridge to conserve mass and satisfy TVD: %+v", rep.SimTrafficShockBridge)
	}
	if rep.ArterialLatticeBoltzmann.MaxSpeed <= 0 {
		t.Fatalf("expected positive D2Q9 Lattice Boltzmann flow speed, got %f", rep.ArterialLatticeBoltzmann.MaxSpeed)
	}
	if !rep.AcousticWaveFDTD.CFLStable {
		t.Fatalf("expected 2D FDTD acoustic wave simulation to be CFL-stable")
	}
	if rep.HistoryActiveLimiter != "RUSANOV_MUSCL_SUPERBEE" || !rep.HistoryCanUndo || !rep.HistoryCanRedo {
		t.Fatalf("unexpected Exosphere v0.8 LiveHistory state: %q undo=%v redo=%v", rep.HistoryActiveLimiter, rep.HistoryCanUndo, rep.HistoryCanRedo)
	}
	if !strings.Contains(rep.ViewTransitionAttr, `data-live-vt="fvm-shocktube-canvas"`) {
		t.Fatalf("expected ViewTransitionAttrs in report, got %q", rep.ViewTransitionAttr)
	}
	if !strings.Contains(rep.IntersectAttr, `data-live-intersect="stream_next_riemann_timesteps"`) {
		t.Fatalf("expected IntersectAttrs in report, got %q", rep.IntersectAttr)
	}
	if !strings.Contains(rep.SparklineSVG, "<svg") {
		t.Fatalf("expected Stratosphere v0.7 Sparkline SVG")
	}
	if !rep.A11yAudit.Passed {
		t.Fatalf("expected WCAG AA audit to pass, violations: %+v", rep.A11yAudit.Violations)
	}
}

func TestFVMShockTubeHTTP(t *testing.T) {
	mux := NewMux()

	req := httptest.NewRequest(http.MethodGet, "/api/fvm-shocktube", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/fvm-shocktube, got %d: %s", rec.Code, rec.Body.String())
	}
	var payload FVMShockTubeReport
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("failed to decode JSON response: %v", err)
	}
	if payload.Status != "HYPERBOLIC_CONSERVATION_TVD_VERIFIED" {
		t.Fatalf("unexpected status: %s", payload.Status)
	}

	reqHTML := httptest.NewRequest(http.MethodGet, "/", nil)
	recHTML := httptest.NewRecorder()
	mux.ServeHTTP(recHTML, reqHTML)
	if recHTML.Code != http.StatusOK {
		t.Fatalf("expected 200 OK from /, got %d", recHTML.Code)
	}
	if !strings.Contains(recHTML.Body.String(), "Sovereign Compressible Gas-Dynamics") {
		t.Fatalf("expected dashboard HTML heading")
	}
}
