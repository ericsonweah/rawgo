package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestFusionReactorWorkflowAndEndpoints(t *testing.T) {
	rep, err := RunFusionReactorWorkflow()
	if err != nil {
		t.Fatalf("RunFusionReactorWorkflow failed: %v", err)
	}

	if rep.RK45AcceptedSteps < 5 || rep.PeakPlasmaTempKeV <= 15.0 {
		t.Fatalf("expected burning plasma temp > 15 keV, got steps=%d peak=%.4f", rep.RK45AcceptedSteps, rep.PeakPlasmaTempKeV)
	}
	if rep.KalmanVerticalDispErrorM >= 0.020 {
		t.Fatalf("expected LQR + Kalman vertical stabilization error < 20 mm, got %.6f m", rep.KalmanVerticalDispErrorM)
	}
	if rep.DominantMirnovFrequencyHz != 128.0 || rep.DominantMirnovSpectralPower <= 0 {
		t.Fatalf("expected dominant Mirnov tearing mode at 128.0 Hz, got freq=%.2f power=%.4f",
			rep.DominantMirnovFrequencyHz, rep.DominantMirnovSpectralPower)
	}
	if rep.TDAMagneticIslandMaxH1 <= 1.0 || rep.TDABetti1LoopCount != 1 {
		t.Fatalf("expected persistent H_1 magnetic flux loop (Betti_1=1), got maxH1=%.4f betti1=%d",
			rep.TDAMagneticIslandMaxH1, rep.TDABetti1LoopCount)
	}
	if rep.MTLLawsonRobustnessRho <= 0 {
		t.Fatalf("expected positive MTL Lawson ignition robustness rho, got %.4f", rep.MTLLawsonRobustnessRho)
	}
	if !rep.PetriNetQuenchMutualExclusion || rep.PetriNetCoverabilityNodes < 3 {
		t.Fatalf("expected Karp-Miller Petri-net quench mutual exclusion to hold, got safe=%v nodes=%d",
			rep.PetriNetQuenchMutualExclusion, rep.PetriNetCoverabilityNodes)
	}

	srv, err := NewFusionReactorServer()
	if err != nil {
		t.Fatalf("NewFusionReactorServer failed: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/v1/fusion/report", nil)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK on /api/v1/fusion/report, got %d", rec.Code)
	}
	var decoded FusionReactorReport
	if err := json.Unmarshal(rec.Body.Bytes(), &decoded); err != nil {
		t.Fatalf("failed to decode JSON report: %v", err)
	}
	if !decoded.PetriNetQuenchMutualExclusion {
		t.Fatalf("expected decoded report quench mutual exclusion to be true")
	}

	reqHTML := httptest.NewRequest(http.MethodGet, "/", nil)
	recHTML := httptest.NewRecorder()
	srv.ServeHTTP(recHTML, reqHTML)
	if recHTML.Code != http.StatusOK || !strings.Contains(recHTML.Body.String(), "Nuclear Fusion Tokamak") {
		t.Fatalf("unexpected HTML response: code=%d", recHTML.Code)
	}
}
