package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestTelco5GAuditAndEndpoints(t *testing.T) {
	eng, err := NewTelcoCoreEngine()
	if err != nil {
		t.Fatalf("NewTelcoCoreEngine: %v", err)
	}

	rep, err := eng.RunAudit()
	if err != nil {
		t.Fatalf("RunAudit: %v", err)
	}
	if rep.E164NormalizedMSISDN != "+14155552671" {
		t.Fatalf("expected +14155552671, got %s", rep.E164NormalizedMSISDN)
	}
	if !rep.EmergencyDetected {
		t.Fatalf("expected emergency number 911 detection")
	}
	if !rep.OTPVerified || !rep.AttestationTokenValid {
		t.Fatalf("expected OTP and HMAC attestation verification")
	}
	if !rep.QUICVarIntRoundTrip || !rep.QUIC1RTTDecryptedMatch || rep.QUICRecoveredPacketNumber != 1024 {
		t.Fatalf("unexpected QUIC 1-RTT state: %+v", rep)
	}
	if rep.MeshSelectedUPFEndpoint == "" || rep.MeshSelectedUPFEndpoint == "upf-eu-frankfurt-degraded" {
		t.Fatalf("expected healthy UPF endpoint selection, got %q", rep.MeshSelectedUPFEndpoint)
	}
	if rep.MeshShadowMirroredCount != 1 {
		t.Fatalf("expected 1 shadow mirrored request, got %d", rep.MeshShadowMirroredCount)
	}
	if !rep.SliceQoS.URLLCServedFirst || rep.SliceQoS.DelayReductionPct <= 0 {
		t.Fatalf("expected URLLC WFQ priority and PBOO delay reduction: %+v", rep.SliceQoS)
	}
	if !rep.GossipMerkleConverged || rep.GossipRefutedIncarnation < 2 {
		t.Fatalf("expected Gossip Merkle anti-entropy convergence and SWIM incarnation refutation")
	}

	h := eng.NewHTTPHandler()

	// 1. Dashboard SSR
	reqDash := httptest.NewRequest(http.MethodGet, "/", nil)
	recDash := httptest.NewRecorder()
	h.ServeHTTP(recDash, reqDash)
	if recDash.Code != http.StatusOK || !strings.Contains(recDash.Body.String(), "Sovereign 5G/6G Core Network") {
		t.Fatalf("unexpected dashboard response: code=%d", recDash.Code)
	}

	// 2. JSON Audit API
	reqAudit := httptest.NewRequest(http.MethodGet, "/api/telco/audit", nil)
	recAudit := httptest.NewRecorder()
	h.ServeHTTP(recAudit, reqAudit)
	if recAudit.Code != http.StatusOK {
		t.Fatalf("audit status: %d", recAudit.Code)
	}
	var decoded TelcoAuditReport
	if err := json.Unmarshal(recAudit.Body.Bytes(), &decoded); err != nil {
		t.Fatalf("decode audit json: %v", err)
	}
	if decoded.CoreNetworkID != eng.CoreNetworkID {
		t.Fatalf("core network id mismatch: %s", decoded.CoreNetworkID)
	}

	// 3. E.164 Lookup API
	reqE164 := httptest.NewRequest(http.MethodGet, "/api/telco/e164/+447911123456?region=GB", nil)
	recE164 := httptest.NewRecorder()
	h.ServeHTTP(recE164, reqE164)
	if recE164.Code != http.StatusOK || !strings.Contains(recE164.Body.String(), "+447911123456") {
		t.Fatalf("unexpected e164 lookup response: code=%d body=%s", recE164.Code, recE164.Body.String())
	}
}
