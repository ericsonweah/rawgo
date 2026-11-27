package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSeismicWaveReport(t *testing.T) {
	rep, err := BuildSeismicWaveReport()
	if err != nil {
		t.Fatalf("BuildSeismicWaveReport failed: %v", err)
	}
	if rep.PrimitivesCount != 7 {
		t.Fatalf("expected 7 primitives, got %d", rep.PrimitivesCount)
	}
	// Verify 2D Leapfrog FDTD CFL stability, exact standing-wave L2 accuracy, and discrete energy conservation
	if !rep.StandingEigenmodeFDTD.CFLStable || rep.StandingEigenmodeFDTD.StandingWaveL2Err > 0.02 || rep.StandingEigenmodeFDTD.RelativeEnergyDrift > 0.02 {
		t.Fatalf("unexpected standing eigenmode FDTD metrics: %+v", rep.StandingEigenmodeFDTD)
	}
	// Verify Mur absorbing boundary radiates wave energy outward (FinalEnergy < InitialEnergy)
	if !rep.MurAbsorbingPulseFDTD.CFLStable || rep.MurAbsorbingPulseFDTD.FinalEnergy >= rep.MurAbsorbingPulseFDTD.InitialEnergy {
		t.Fatalf("expected Mur absorbing boundary to dissipate outgoing wave energy, got %+v", rep.MurAbsorbingPulseFDTD)
	}
	// Verify 1D DSP waveguide bridge energy conservation (< 1e-10 drift)
	if !rep.AcousticWaveguideDSP.CFLStable || rep.AcousticWaveguideDSP.RelativeEnergyDrift > 1e-10 {
		t.Fatalf("unexpected DSP waveguide metrics: %+v", rep.AcousticWaveguideDSP)
	}
	// Verify PELT P-wave (t=8) and S-wave (t=16) arrival picks
	if len(rep.PWaveArrivalPELT.Changepoints) != 2 || rep.PWaveArrivalPELT.Changepoints[0] != 8 || rep.PWaveArrivalPELT.Changepoints[1] != 16 {
		t.Fatalf("expected P-wave and S-wave arrivals at [8, 16], got %v", rep.PWaveArrivalPELT.Changepoints)
	}
	if rep.HistoryActiveBoundary != "mur" || !rep.HistoryCanUndo || !rep.HistoryCanRedo || !rep.A11yAudit.Passed {
		t.Fatalf("expected Exosphere v0.8 active boundary 'mur' and passed A11y audit")
	}
}

func TestSeismicWaveHTTPServer(t *testing.T) {
	srv := NewServer()

	req := httptest.NewRequest(http.MethodGet, "/api/seismic-waveeq/audit", nil)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK on /api/seismic-waveeq/audit, got %d: %s", rec.Code, rec.Body.String())
	}
	var rep SeismicWaveReport
	if err := json.Unmarshal(rec.Body.Bytes(), &rep); err != nil {
		t.Fatalf("failed to decode JSON: %v", err)
	}
	if rep.Status != "WAVEEQ_FDTD_DSP_FEM_PELT_EXOSPHERE_VERIFIED" {
		t.Fatalf("unexpected status: %s", rep.Status)
	}

	reqHTML := httptest.NewRequest(http.MethodGet, "/", nil)
	recHTML := httptest.NewRecorder()
	srv.ServeHTTP(recHTML, reqHTML)
	if recHTML.Code != http.StatusOK || !strings.Contains(recHTML.Body.String(), "<svg") {
		t.Fatalf("expected HTML dashboard with SVG sparkline, got code=%d", recHTML.Code)
	}
}
