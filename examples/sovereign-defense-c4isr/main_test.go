package main

import (
	"bytes"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDefenseC4ISRAuditAndHTTP(t *testing.T) {
	eng := NewDefenseC4ISREngine()
	rep, err := eng.RunAudit()
	if err != nil {
		t.Fatalf("RunAudit: %v", err)
	}
	if rep.RadarExploitability > 0.05 || rep.BimatrixNashEquilibria != 3 {
		t.Fatalf("unexpected game-theory EW metrics: %+v", rep)
	}
	if !rep.SessionChoreographyDual || !rep.StrongBisimulationProven || !rep.CSPFailuresRefined {
		t.Fatalf("expected session duality, strong bisimulation, and CSP refinement: %+v", rep)
	}
	if rep.DKGQualifiedCommandNodes != 4 || rep.DKGDisqualifiedByzantine != 4 || !rep.ThresholdSchnorrVerified {
		t.Fatalf("unexpected DKG / Threshold Schnorr metrics: %+v", rep)
	}
	if !rep.AllenTimelineConsistent || math.Abs(rep.MTLEngagementRobustness-6.5) > 1e-6 {
		t.Fatalf("unexpected Allen or MTL robustness metrics: %+v", rep)
	}
	if rep.KalmanTrackedVelocity < 2.8 || !rep.SatcomFountainRecovered || rep.Hamming74CorrectedNibble != 13 {
		t.Fatalf("unexpected Kalman, Luby Fountain, or Hamming(7,4) metrics: %+v", rep)
	}

	h := eng.NewHTTPHandler()

	reqDash := httptest.NewRequest(http.MethodGet, "/", nil)
	recDash := httptest.NewRecorder()
	h.ServeHTTP(recDash, reqDash)
	if recDash.Code != http.StatusOK || !strings.Contains(recDash.Body.String(), "Multi-Domain C4ISR") {
		t.Fatalf("unexpected dashboard response: %d", recDash.Code)
	}

	reqAudit := httptest.NewRequest(http.MethodGet, "/api/c4isr/audit", nil)
	recAudit := httptest.NewRecorder()
	h.ServeHTTP(recAudit, reqAudit)
	if recAudit.Code != http.StatusOK {
		t.Fatalf("audit status: %d", recAudit.Code)
	}
	var decoded DefenseC4ISRAuditReport
	if err := json.Unmarshal(recAudit.Body.Bytes(), &decoded); err != nil {
		t.Fatalf("decode audit: %v", err)
	}
	if decoded.CommandMeshID != eng.CommandMeshID {
		t.Fatalf("command mesh id mismatch: %s", decoded.CommandMeshID)
	}

	reqAuth := httptest.NewRequest(http.MethodPost, "/api/c4isr/authorize", bytes.NewBufferString(`{"directive":"INTERCEPT-SECTOR-7"}`))
	recAuth := httptest.NewRecorder()
	h.ServeHTTP(recAuth, reqAuth)
	if recAuth.Code != http.StatusOK || !strings.Contains(recAuth.Body.String(), `"threshold_verified":true`) {
		t.Fatalf("unexpected authorize response: %d %s", recAuth.Code, recAuth.Body.String())
	}
}
