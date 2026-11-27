package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSMCBayesOptReport(t *testing.T) {
	rep, err := BuildSMCBayesOptReport()
	if err != nil {
		t.Fatalf("BuildSMCBayesOptReport failed: %v", err)
	}
	if rep.PrimitivesCount != 7 {
		t.Fatalf("expected 7 primitives, got %d", rep.PrimitivesCount)
	}
	// Verify SMC particle filter reduces RMSE compared to raw observations and tracks N_eff
	if rep.SMCParticleFilter.PosteriorRMSE >= rep.SMCParticleFilter.ObservationRMSE {
		t.Fatalf("expected SMC posterior RMSE (%f) < observation RMSE (%f)",
			rep.SMCParticleFilter.PosteriorRMSE, rep.SMCParticleFilter.ObservationRMSE)
	}
	if rep.SMCParticleFilter.MeanEffectiveN <= 100 || len(rep.SMCParticleFilter.Estimates) != 24 {
		t.Fatalf("unexpected SMC particle filter summary: %+v", rep.SMCParticleFilter)
	}
	// Verify Anomaly SMC regime jump detection flags t=14
	foundJump := false
	for _, idx := range rep.RegimeAnomalyReport.AnomalyIndices {
		if idx == 14 {
			foundJump = true
			break
		}
	}
	if !foundJump {
		t.Fatalf("expected regime jump at t=14 to be flagged in %v", rep.RegimeAnomalyReport.AnomalyIndices)
	}
	// Verify Matern-5/2 GP Bayesian Optimization and 1D opt bridge
	if rep.GPBayesOpt.BestEIScore <= 0 || len(rep.GPBayesOpt.BestEIPoint) != 2 {
		t.Fatalf("expected positive GP Expected Improvement, got %+v", rep.GPBayesOpt)
	}
	if rep.HyperparamStep.ExpectedImp <= 0 {
		t.Fatalf("expected positive 1D BayesOpt EI, got %+v", rep.HyperparamStep)
	}
	// Verify Horizon v0.6 Signed Download Registry, Zenith v0.4 A11y & Apex v0.5 Wizard
	if rep.SignedDownloadFile != "smc-posterior-trajectory.csv" || rep.SignedDownloadBytes <= 0 {
		t.Fatalf("unexpected signed download result: file=%s bytes=%d", rep.SignedDownloadFile, rep.SignedDownloadBytes)
	}
	if !rep.A11yAudit.Passed || !rep.WizardCompleted {
		t.Fatalf("expected passed A11y audit and completed wizard")
	}
}

func TestSMCBayesOptHTTPServer(t *testing.T) {
	srv := NewServer()

	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	w := httptest.NewRecorder()
	srv.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 on /healthz, got %d", w.Code)
	}

	req = httptest.NewRequest(http.MethodGet, "/api/v1/smc-bayesopt/report", nil)
	w = httptest.NewRecorder()
	srv.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 on /api/v1/smc-bayesopt/report, got %d", w.Code)
	}
	var rep SMCBayesOptReport
	if err := json.Unmarshal(w.Body.Bytes(), &rep); err != nil {
		t.Fatalf("unmarshal report failed: %v", err)
	}
	if rep.Status != "VERIFIED_SMC_PARTICLE_FILTER_AND_GP_BAYESOPT_OK" {
		t.Fatalf("unexpected status: %s", rep.Status)
	}

	req = httptest.NewRequest(http.MethodGet, "/", nil)
	w = httptest.NewRecorder()
	srv.ServeHTTP(w, req)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Sovereign Sequential Monte Carlo") {
		t.Fatalf("expected HTML dashboard on /, got code=%d", w.Code)
	}
}
