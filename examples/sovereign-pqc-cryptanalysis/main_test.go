package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPQCCryptanalysisWorkflowAndEndpoints(t *testing.T) {
	rep, err := RunPQCCryptanalysisWorkflow()
	if err != nil {
		t.Fatalf("RunPQCCryptanalysisWorkflow failed: %v", err)
	}

	if !rep.LLLLovaszSatisfied || rep.LLLReducedDefect >= rep.LLLInitialDefect {
		t.Fatalf("expected LLL reduction to improve orthogonality defect: initial=%.4f reduced=%.4f lovasz=%v",
			rep.LLLInitialDefect, rep.LLLReducedDefect, rep.LLLLovaszSatisfied)
	}
	if !rep.BabaiCVPApproximationOK || rep.BabaiCVPDistance <= 0 {
		t.Fatalf("expected Babai Nearest-Plane CVP approximation bound to hold: ok=%v dist=%.4f",
			rep.BabaiCVPApproximationOK, rep.BabaiCVPDistance)
	}
	if !rep.SISSyndromeZeroModQ || rep.SISEuclideanNorm <= 0 {
		t.Fatalf("expected valid non-zero SIS kernel vector mod 17: ok=%v norm=%.4f",
			rep.SISSyndromeZeroModQ, rep.SISEuclideanNorm)
	}
	if !rep.MLKEMSessionEstablished || !rep.MLKEMSignatureVerified || !rep.DKGSchnorrQuorumVerified || !rep.ZKPCircuitVerified || !rep.VaultAuditChainVerified {
		t.Fatalf("expected all cryptographic verifications to pass: kem=%v sig=%v dkg=%v zkp=%v vault=%v",
			rep.MLKEMSessionEstablished, rep.MLKEMSignatureVerified, rep.DKGSchnorrQuorumVerified, rep.ZKPCircuitVerified, rep.VaultAuditChainVerified)
	}

	srv, err := NewPQCCryptanalysisServer()
	if err != nil {
		t.Fatalf("NewPQCCryptanalysisServer failed: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/v1/pqc-lab/report", nil)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK on /api/v1/pqc-lab/report, got %d", rec.Code)
	}
	var decoded PQCCryptanalysisReport
	if err := json.Unmarshal(rec.Body.Bytes(), &decoded); err != nil {
		t.Fatalf("failed to decode JSON report: %v", err)
	}
	if !decoded.LLLLovaszSatisfied || !decoded.SISSyndromeZeroModQ {
		t.Fatalf("unexpected decoded report flags")
	}

	reqHTML := httptest.NewRequest(http.MethodGet, "/", nil)
	recHTML := httptest.NewRecorder()
	srv.ServeHTTP(recHTML, reqHTML)
	if recHTML.Code != http.StatusOK || !strings.Contains(recHTML.Body.String(), "Post-Quantum Cryptanalysis") {
		t.Fatalf("unexpected HTML response: code=%d", recHTML.Code)
	}
}
