package main

import (
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestInertialNavigationPipeline(t *testing.T) {
	rep, err := RunInertialNavigationAudit()
	if err != nil {
		t.Fatalf("RunInertialNavigationAudit failed: %v", err)
	}
	if rep.TrajectoryRTS2D.VarianceReductionPc <= 40.0 {
		t.Fatalf("expected RTS 2D variance reduction > 40%%, got %.2f%%", rep.TrajectoryRTS2D.VarianceReductionPc)
	}
	// Blackout epoch #7 should be smoothly interpolated near 7 * 7.58 = 53.0 km
	if math.Abs(rep.TrajectoryRTS2D.SmoothedPositions[7]-53.0) > 2.0 {
		t.Fatalf("expected RTS interpolated blackout epoch #7 near 53.0 km, got %.2f",
			rep.TrajectoryRTS2D.SmoothedPositions[7])
	}
	if rep.NonlinearUKFUpdate.PosteriorVar >= rep.NonlinearUKFUpdate.PriorVar {
		t.Fatalf("expected UKF posterior variance < prior variance, got %+v", rep.NonlinearUKFUpdate)
	}
	if rep.GyroBiasRTS1D.VarianceReductionPc <= 20.0 {
		t.Fatalf("expected TSDB 1D RTS variance reduction > 20%%, got %.2f%%", rep.GyroBiasRTS1D.VarianceReductionPc)
	}
	if rep.GravityMDLSelection.OptimalDegree != 2 {
		t.Fatalf("expected Rissanen MDL to select degree 2 for quadratic gravity profile, got %d",
			rep.GravityMDLSelection.OptimalDegree)
	}
	if rep.ScintillationMarkov.KemenyConstant <= 1.0 {
		t.Fatalf("expected positive Kemeny constant for scintillation chain, got %.4f",
			rep.ScintillationMarkov.KemenyConstant)
	}
}

func TestInertialNavigationHTTP(t *testing.T) {
	r := BuildRouter()

	req := httptest.NewRequest(http.MethodGet, "/api/v1/inertial-navigation/audit", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 OK from JSON endpoint, got %d", w.Code)
	}
	var rep InertialNavigationAuditReport
	if err := json.Unmarshal(w.Body.Bytes(), &rep); err != nil {
		t.Fatalf("failed to decode JSON: %v", err)
	}
	if rep.Status != "RTS_SMOOTHER_UKF_AND_MDL_TRAJECTORY_VERIFIED" {
		t.Fatalf("unexpected status: %s", rep.Status)
	}

	reqHTML := httptest.NewRequest(http.MethodGet, "/", nil)
	wHTML := httptest.NewRecorder()
	r.ServeHTTP(wHTML, reqHTML)
	if wHTML.Code != http.StatusOK {
		t.Fatalf("expected 200 OK from HTML dashboard, got %d", wHTML.Code)
	}
	body := wHTML.Body.String()
	if !strings.Contains(body, "Sovereign Inertial-Optical Navigation") || !strings.Contains(body, "SOVEREIGN-LEO-GRAVITY-INS-2026") {
		t.Fatalf("HTML dashboard missing expected content")
	}
}
