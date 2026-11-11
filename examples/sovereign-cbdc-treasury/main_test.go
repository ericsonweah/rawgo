package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCBDCTreasuryWorkflowAndEndpoints(t *testing.T) {
	rep, err := RunCBDCTreasuryWorkflow()
	if err != nil {
		t.Fatalf("RunCBDCTreasuryWorkflow failed: %v", err)
	}

	if rep.RTGSBlockHeight != 1 || len(rep.RTGSStateRootHex) != 64 {
		t.Fatalf("unexpected RTGS block height/state root: height=%d root=%s", rep.RTGSBlockHeight, rep.RTGSStateRootHex)
	}
	if !rep.MerkleInclusionVerified {
		t.Fatalf("expected Merkle inclusion proof to verify")
	}
	if rep.FedReserveBalanceCents != 31_500_000_00 || rep.ECBClearingBalanceCents != 42_000_000_00 || rep.CommercialTier1BalanceCents != 6_500_000_00 {
		t.Fatalf("unexpected RTGS balances: fed=%d ecb=%d jpm=%d",
			rep.FedReserveBalanceCents, rep.ECBClearingBalanceCents, rep.CommercialTier1BalanceCents)
	}
	if !rep.BulletproofRangeVerified || rep.BulletproofRounds != 3 || rep.BulletproofCommittedValue != 185 {
		t.Fatalf("unexpected Bulletproof range proof metrics: verified=%v rounds=%d val=%d",
			rep.BulletproofRangeVerified, rep.BulletproofRounds, rep.BulletproofCommittedValue)
	}
	if rep.FXMidPricePips <= 10840 || rep.FXMidPricePips >= 10846 {
		t.Fatalf("expected FX midprice strictly between best bid (10840) and best ask (10846), got %.1f", rep.FXMidPricePips)
	}
	if rep.AlmgrenChrissFirstSlice <= 20000.0 {
		t.Fatalf("expected risk-averse Almgren-Chriss trajectory to front-load > 20000 lots on slice 0, got %.2f", rep.AlmgrenChrissFirstSlice)
	}
	if rep.ReedSolomonSymbolsCorrected != 4 || !strings.HasPrefix(rep.ReedSolomonRecoveredPayload, "RTGS-STATE-ROOT:") {
		t.Fatalf("unexpected Reed-Solomon recovery: corrected=%d payload=%q",
			rep.ReedSolomonSymbolsCorrected, rep.ReedSolomonRecoveredPayload)
	}
	if rep.MBridgeBFTCommittedHeight != 1 || rep.MBridgeBFTCommitQCHash == "" {
		t.Fatalf("expected mBridge BFT height 1 commitment, got height=%d qc=%q",
			rep.MBridgeBFTCommittedHeight, rep.MBridgeBFTCommitQCHash)
	}
	if len(rep.SeigniorageSplitsFormatted) != 3 || rep.SeigniorageSplitsFormatted[0] != "5000.02 USD" {
		t.Fatalf("unexpected seigniorage splits: %v", rep.SeigniorageSplitsFormatted)
	}

	srv, err := NewCBDCTreasuryServer()
	if err != nil {
		t.Fatalf("NewCBDCTreasuryServer failed: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/v1/cbdc/report", nil)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK on /api/v1/cbdc/report, got %d", rec.Code)
	}
	var apiRep CBDCTreasuryReport
	if err := json.Unmarshal(rec.Body.Bytes(), &apiRep); err != nil {
		t.Fatalf("failed to decode JSON report: %v", err)
	}
	if !apiRep.BulletproofRangeVerified || !apiRep.MerkleInclusionVerified {
		t.Fatalf("decoded report missing verification flags")
	}

	reqHTML := httptest.NewRequest(http.MethodGet, "/", nil)
	recHTML := httptest.NewRecorder()
	srv.ServeHTTP(recHTML, reqHTML)
	if recHTML.Code != http.StatusOK || !strings.Contains(recHTML.Body.String(), "Sovereign Central Bank Digital Currency") {
		t.Fatalf("unexpected HTML response: code=%d", recHTML.Code)
	}
}
