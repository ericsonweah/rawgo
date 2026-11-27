package main

import (
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSovereignSpaceDSNSymplecticFountainNetCalcDSPPQCAndBFT(t *testing.T) {
	handler, summary, err := NewSpaceDSNServer()
	if err != nil {
		t.Fatalf("NewSpaceDSNServer failed: %v", err)
	}

	if summary.SymplecticSteps != 628 || summary.SymplecticEnergyDrift > 1e-4 {
		t.Fatalf("unexpected symplectic orbit result: %+v", summary)
	}
	if summary.RK45StepsAccepted < 10 || math.Abs(summary.RK45FinalOrbitRadiusAU-1.0) > 1e-4 {
		t.Fatalf("unexpected RK45 orbit radius: %+v", summary)
	}
	if !summary.FountainVerified || summary.FountainSourceBlocks != 11 {
		t.Fatalf("expected rateless LT fountain recovery of 11 blocks, got %+v", summary)
	}
	if summary.HammingSyndromePos != 5 || summary.HammingRecoveredNibble != 0x0B {
		t.Fatalf("expected Hamming(7,4) syndrome=5 and nibble=0x0B, got %+v", summary)
	}
	if summary.DSNRelayHops != 3 || summary.PBOODelaySavingPct <= 50.0 {
		t.Fatalf("expected >50%% PBOO delay saving across 3 DSN hops, got %+v", summary)
	}
	if summary.WFQFirstPacketID != "pkt-cmd-01" {
		t.Fatalf("expected high-weight telecommand packet first, got %q", summary.WFQFirstPacketID)
	}
	if math.Abs(summary.KaBandDominantFreqHz-128.0) > 1e-6 {
		t.Fatalf("expected Ka-band Doppler peak at 128 Hz, got %.4f", summary.KaBandDominantFreqHz)
	}
	if summary.LQRDAREResidual > 1e-10 || math.Abs(summary.KalmanVelocityEstimate-3.75) > 0.15 {
		t.Fatalf("unexpected LQR/Kalman guidance estimate: %+v", summary)
	}
	if !summary.PQCSessionEstablished || !summary.PQCSignatureVerified || summary.BFTGroundQuorumSize != 3 {
		t.Fatalf("unexpected PQC/BFT telemetry: %+v", summary)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/space-dsn/summary", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/space-dsn/summary status = %d", rec.Code)
	}
	var apiSummary SpaceDSNSummary
	if err := json.Unmarshal(rec.Body.Bytes(), &apiSummary); err != nil {
		t.Fatalf("unmarshal summary: %v", err)
	}
	if apiSummary.MissionID != "DEEP-SPACE-EUROPA-CLIPPER-DSN-01" {
		t.Fatalf("unexpected mission ID: %q", apiSummary.MissionID)
	}

	htmlReq := httptest.NewRequest(http.MethodGet, "/spacecraft/europa-clipper/telemetry", nil)
	htmlRec := httptest.NewRecorder()
	handler.ServeHTTP(htmlRec, htmlReq)
	if htmlRec.Code != http.StatusOK || !strings.Contains(htmlRec.Body.String(), "importmap") {
		t.Fatalf("unexpected HTML console response: status=%d", htmlRec.Code)
	}
}
