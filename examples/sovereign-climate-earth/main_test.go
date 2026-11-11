package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestClimateEarthAuditAndHTTP(t *testing.T) {
	eng := NewClimateObservatoryEngine()
	rep, err := eng.RunAudit()
	if err != nil {
		t.Fatalf("RunAudit: %v", err)
	}
	if rep.LorenzRK45Steps <= 0 || rep.GravityWaveEnergyDrift > 1e-4 {
		t.Fatalf("unexpected ODE metrics: %+v", rep)
	}
	if rep.OUMeanAnomalyDegC <= 0 || rep.OUVarianceDegC2 <= 0 {
		t.Fatalf("unexpected Ornstein-Uhlenbeck SDE metrics: %+v", rep)
	}
	if rep.BuoyRadiusHits != 2 || len(rep.CycloneGeofenceTransitions) != 2 {
		t.Fatalf("expected 2 buoy radius hits and 2 geofence transitions (enter+exit), got %+v", rep)
	}
	if rep.TDAVortexMaxH1Lifetime <= 0.5 || len(rep.TDABettiNumbers) < 2 || rep.TDABettiNumbers[1] != 1 {
		t.Fatalf("expected persistent H1 cyclonic loop (Betti_1 == 1), got %+v", rep)
	}
	if rep.WaveletReconstructionMaxErr > 1e-9 || rep.TSDBSensorRatePerSec != 24.0 {
		t.Fatalf("unexpected wavelet or TSDB metrics: %+v", rep)
	}

	h := eng.NewHTTPHandler()

	reqDash := httptest.NewRequest(http.MethodGet, "/", nil)
	recDash := httptest.NewRecorder()
	h.ServeHTTP(recDash, reqDash)
	if recDash.Code != http.StatusOK || !strings.Contains(recDash.Body.String(), "Planetary Climate") {
		t.Fatalf("unexpected dashboard response: %d", recDash.Code)
	}

	reqAudit := httptest.NewRequest(http.MethodGet, "/api/climate/audit", nil)
	recAudit := httptest.NewRecorder()
	h.ServeHTTP(recAudit, reqAudit)
	if recAudit.Code != http.StatusOK {
		t.Fatalf("audit status: %d", recAudit.Code)
	}
	var decoded ClimateEarthAuditReport
	if err := json.Unmarshal(recAudit.Body.Bytes(), &decoded); err != nil {
		t.Fatalf("decode audit: %v", err)
	}
	if decoded.ObservatoryID != eng.ObservatoryID {
		t.Fatalf("observatory id mismatch: %s", decoded.ObservatoryID)
	}
}
