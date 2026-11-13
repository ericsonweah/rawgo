package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/nexosjs"
	"github.com/ericsonweah/rawgo/primitives/schemareg"
)

func TestSovereignFinTechExchangeClearinghouseAndTreasuryEndToEnd(t *testing.T) {
	ex, err := NewSovereignExchangePlatform()
	if err != nil {
		t.Fatalf("NewSovereignExchangePlatform failed: %v", err)
	}

	// 1. Verify NexosJS v0.2.0 Out-of-Order Streaming Suspense on /desks/eu-prime/orderbook
	// B2 (3ms L2 OrderBook & VWAP) must flush before B1 (25ms ZKP R1CS/QAP Proof-of-Solvency)!
	obReq := httptest.NewRequest(http.MethodGet, "/desks/eu-prime/orderbook", nil)
	obRec := httptest.NewRecorder()
	ex.ServeHTTP(obRec, obReq)
	if obRec.Code != http.StatusOK {
		t.Fatalf("GET /desks/eu-prime/orderbook status=%d body=%s", obRec.Code, obRec.Body.String())
	}
	obBody := obRec.Body.String()
	idxB2 := strings.Index(obBody, `<template data-nexos-boundary="B2">`)
	idxB1 := strings.Index(obBody, `<template data-nexos-boundary="B1">`)
	if idxB2 < 0 || idxB1 < 0 || !(idxB2 < idxB1) {
		t.Fatalf("expected out-of-order suspense B2 (3ms L2 VWAP) before B1 (25ms ZKP Solvency): idxB2=%d idxB1=%d", idxB2, idxB1)
	}
	if !strings.Contains(obBody, "ZKP Solvency Proof Verified") {
		t.Fatalf("expected B1 to contain ZKP Solvency Proof Verified, got %s", obBody)
	}

	// 2. Verify Partial Nested Layout Diff when switching tabs (/desks/eu-prime/orderbook -> /desks/eu-prime/clearing)
	// Preserves ["root", "desk-shell"] and "ticker-tape-island", swapping only leaf into [data-nexos-layout-outlet="desk-shell"]
	gen := ex.Nexos.Recovery().Current()
	navReq := httptest.NewRequest(http.MethodGet, "/desks/eu-prime/clearing", nil)
	navReq.Header.Set("Accept", "application/vnd.nexos.page+json")
	navReq.Header.Set(nexosjs.HeaderNexosFromPath, "/desks/eu-prime/orderbook")
	navReq.Header.Set(nexosjs.HeaderNexosBuild, gen.BuildID)
	navReq.Header.Set(nexosjs.HeaderNexosRuntime, gen.RuntimeID)
	navReq.Header.Set(nexosjs.HeaderNexosEpoch, gen.Epoch)
	navRec := httptest.NewRecorder()
	ex.ServeHTTP(navRec, navReq)
	if navRec.Code != http.StatusOK {
		t.Fatalf("partial navigation to /desks/eu-prime/clearing failed: status=%d body=%s", navRec.Code, navRec.Body.String())
	}
	var navPayload map[string]any
	if err := json.Unmarshal(navRec.Body.Bytes(), &navPayload); err != nil {
		t.Fatalf("decode navPayload: %v", err)
	}
	layoutDiff, _ := navPayload["layoutDiff"].(map[string]any)
	if layoutDiff["pivotLayoutId"] != "desk-shell" {
		t.Fatalf("expected pivotLayoutId=desk-shell, got %+v", layoutDiff)
	}

	// 3. Verify RSC Flight Wire Stream (`application/vnd.nexos.flight+x-ndjson`) on /desks/eu-prime/orderbook
	flightReq := httptest.NewRequest(http.MethodGet, "/desks/eu-prime/orderbook", nil)
	flightReq.Header.Set("Accept", nexosjs.MimeNexosFlight)
	flightReq.Header.Set(nexosjs.HeaderNexosFromPath, "/desks/eu-prime/clearing")
	flightReq.Header.Set(nexosjs.HeaderNexosBuild, gen.BuildID)
	flightReq.Header.Set(nexosjs.HeaderNexosRuntime, gen.RuntimeID)
	flightReq.Header.Set(nexosjs.HeaderNexosEpoch, gen.Epoch)
	flightRec := httptest.NewRecorder()
	ex.ServeHTTP(flightRec, flightReq)
	if flightRec.Code != http.StatusOK {
		t.Fatalf("Flight stream failed: status=%d body=%s", flightRec.Code, flightRec.Body.String())
	}
	rows, err := nexosjs.ParseFlightStream(flightRec.Body.String())
	if err != nil || len(rows) < 5 {
		t.Fatalf("ParseFlightStream failed: err=%v rows=%+v", err, rows)
	}

	// 4. Verify Full Exchange Audit (`GET /api/exchange/audit`):
	//    - LMAX Disruptor LOB match + Double-Entry Ledger settlement + v1->v2 SchemaReg CDC upcasting
	//    - 3-Party Beaver-Triple MPC Dark-Pool Block Crossing
	//    - R1CS/QAP Zero-Knowledge Proof-of-Solvency
	//    - MiCA EU-ONLY GeoDB Sovereignty Routing + Causal Read-Your-Own-Writes
	//    - KYC AES-256-GCM Seal + GDPR Art. 17 Crypto-Shredding + Ed25519 Evidence Bundle
	//    - 3f+1 PBFT Clearing Finality Quorum Certificate
	auditReq := httptest.NewRequest(http.MethodGet, "/api/exchange/audit", nil)
	auditRec := httptest.NewRecorder()
	ex.ServeHTTP(auditRec, auditReq)
	if auditRec.Code != http.StatusOK {
		t.Fatalf("GET /api/exchange/audit status=%d body=%s", auditRec.Code, auditRec.Body.String())
	}
	var audit map[string]any
	if err := json.Unmarshal(auditRec.Body.Bytes(), &audit); err != nil {
		t.Fatalf("decode audit: %v", err)
	}
	if audit["ok"] != true {
		t.Fatalf("expected audit ok=true, got %+v", audit)
	}
	// Verify the mined CDC envelope was upcast to v2 with clearing_jurisdiction="MiCA-EU-ONLY"
	tradeMap, _ := audit["trade"].(map[string]any)
	cdcList, _ := tradeMap["cdcEnvelopes"].([]any)
	if len(cdcList) != 1 {
		t.Fatalf("expected 1 mined CDC settlement envelope, got %d", len(cdcList))
	}
	firstEnvBytes, _ := json.Marshal(cdcList[0])
	var envStruct schemareg.RoutedStreamEnvelope
	_ = json.Unmarshal(firstEnvBytes, &envStruct)
	_, decodedCDC, err := schemareg.DecodeWirePayload(envStruct.WireFrame)
	if err != nil || decodedCDC["clearing_jurisdiction"] != "MiCA-EU-ONLY" {
		t.Fatalf("expected upcast v2 CDC payload with clearing_jurisdiction=MiCA-EU-ONLY, got %+v (err=%v)", decodedCDC, err)
	}

	// 5. Verify R1.49 Market Circuit-Breaker Epoch Advance fences stale trading terminals with 409 Conflict
	haltBody, _ := json.Marshal(map[string]string{
		"epoch":  "r1-49-circuit-breaker-e2",
		"reason": "flash-crash-circuit-breaker",
	})
	haltReq := httptest.NewRequest(http.MethodPost, "/api/exchange/halt-and-rewind-epoch", bytes.NewReader(haltBody))
	haltReq.Header.Set("Content-Type", "application/json")
	haltRec := httptest.NewRecorder()
	ex.ServeHTTP(haltRec, haltReq)
	if haltRec.Code != http.StatusOK {
		t.Fatalf("POST /api/exchange/halt-and-rewind-epoch status=%d body=%s", haltRec.Code, haltRec.Body.String())
	}

	staleReq := httptest.NewRequest(http.MethodGet, "/desks/eu-prime/treasury", nil)
	staleReq.Header.Set("Accept", "application/vnd.nexos.page+json")
	staleReq.Header.Set(nexosjs.HeaderNexosBuild, gen.BuildID)
	staleReq.Header.Set(nexosjs.HeaderNexosRuntime, gen.RuntimeID)
	staleReq.Header.Set(nexosjs.HeaderNexosEpoch, gen.Epoch)
	staleRec := httptest.NewRecorder()
	ex.ServeHTTP(staleRec, staleReq)
	if staleRec.Code != http.StatusConflict || !strings.Contains(staleRec.Body.String(), "NEXOS_RECOVERY_EPOCH_MISMATCH") {
		t.Fatalf("expected 409 Conflict NEXOS_RECOVERY_EPOCH_MISMATCH after circuit-breaker epoch advance, got status=%d body=%s", staleRec.Code, staleRec.Body.String())
	}
}
