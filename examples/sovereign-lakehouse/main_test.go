package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/nexosjs"
)

func TestSovereignLakehouseDigitalTwinAndSupplyChainEndToEnd(t *testing.T) {
	lp, err := NewSovereignLakehousePlatform()
	if err != nil {
		t.Fatalf("NewSovereignLakehousePlatform: %v", err)
	}

	// 1. Out-of-Order Streaming Suspense on /facilities/fab-dresden-01/telemetry:
	// Verify B2 (Gorilla TSDB PromQL + Seasonal-ESD Anomaly, 2ms) flushes before B1 (Parquet/OLAP + Reed-Solomon Heal, 25ms)
	telReq := httptest.NewRequest(http.MethodGet, "/facilities/fab-dresden-01/telemetry", nil)
	telRec := httptest.NewRecorder()
	lp.ServeHTTP(telRec, telReq)
	if telRec.Code != http.StatusOK {
		t.Fatalf("GET /facilities/fab-dresden-01/telemetry status=%d body=%s", telRec.Code, telRec.Body.String())
	}
	html := telRec.Body.String()
	idxB2 := strings.Index(html, `<template data-nexos-boundary="B2-gorilla-tsdb-anomaly">`)
	idxB1 := strings.Index(html, `<template data-nexos-boundary="B1-parquet-olap-erasure">`)
	if idxB2 < 0 || idxB1 < 0 || !(idxB2 < idxB1) {
		t.Fatalf("expected fast B2 Gorilla TSDB (%d) to flush out-of-order BEFORE slow B1 Parquet/OLAP/Erasure (%d):\n%s", idxB2, idxB1, html)
	}
	if !strings.Contains(html, "RS(4,2) Bitrot Healed: true") {
		t.Fatalf("expected B1 to contain RS(4,2) Bitrot Healed: true, got:\n%s", html)
	}

	// 2. Partial Nested Layout Diff Navigation (/facilities/fab-dresden-01/telemetry -> /facilities/fab-dresden-01/lakehouse)
	gen := lp.Nexos.Recovery().Current()
	navReq := httptest.NewRequest(http.MethodGet, "/facilities/fab-dresden-01/lakehouse", nil)
	navReq.Header.Set("Accept", "application/vnd.nexos.page+json")
	navReq.Header.Set(nexosjs.HeaderNexosFromPath, "/facilities/fab-dresden-01/telemetry")
	navReq.Header.Set(nexosjs.HeaderNexosBuild, gen.BuildID)
	navReq.Header.Set(nexosjs.HeaderNexosRuntime, gen.RuntimeID)
	navReq.Header.Set(nexosjs.HeaderNexosEpoch, gen.Epoch)
	navRec := httptest.NewRecorder()
	lp.ServeHTTP(navRec, navReq)
	if navRec.Code != http.StatusOK {
		t.Fatalf("partial navigation to /facilities/fab-dresden-01/lakehouse failed: status=%d body=%s", navRec.Code, navRec.Body.String())
	}
	var navPayload map[string]any
	if err := json.Unmarshal(navRec.Body.Bytes(), &navPayload); err != nil {
		t.Fatalf("decode navPayload: %v", err)
	}
	layoutDiff, _ := navPayload["layoutDiff"].(map[string]any)
	if layoutDiff["pivotLayoutId"] != "facility-shell" {
		t.Fatalf("expected pivotLayoutId=facility-shell, got %+v", layoutDiff)
	}

	// 3. RSC-Style Flight Wire Stream (`Accept: application/vnd.nexos.flight+x-ndjson`)
	flightReq := httptest.NewRequest(http.MethodGet, "/facilities/fab-dresden-01/telemetry", nil)
	flightReq.Header.Set("Accept", nexosjs.MimeNexosFlight)
	flightReq.Header.Set(nexosjs.HeaderNexosFromPath, "/facilities/fab-dresden-01/lakehouse")
	flightReq.Header.Set(nexosjs.HeaderNexosBuild, gen.BuildID)
	flightReq.Header.Set(nexosjs.HeaderNexosRuntime, gen.RuntimeID)
	flightReq.Header.Set(nexosjs.HeaderNexosEpoch, gen.Epoch)
	flightRec := httptest.NewRecorder()
	lp.ServeHTTP(flightRec, flightReq)
	if flightRec.Code != http.StatusOK {
		t.Fatalf("Flight stream failed: status=%d body=%s", flightRec.Code, flightRec.Body.String())
	}
	rows, err := nexosjs.ParseFlightStream(flightRec.Body.String())
	if err != nil || len(rows) < 5 {
		t.Fatalf("ParseFlightStream failed (rows=%d, err=%v):\n%s", len(rows), err, flightRec.Body.String())
	}

	// 4. Full Lakehouse, Digital Twin & Supply-Chain Audit (`GET /api/lakehouse/audit`)
	auditReq := httptest.NewRequest(http.MethodGet, "/api/lakehouse/audit", nil)
	auditRec := httptest.NewRecorder()
	lp.ServeHTTP(auditRec, auditReq)
	if auditRec.Code != http.StatusOK {
		t.Fatalf("GET /api/lakehouse/audit status=%d body=%s", auditRec.Code, auditRec.Body.String())
	}
	var audit map[string]any
	if err := json.Unmarshal(auditRec.Body.Bytes(), &audit); err != nil {
		t.Fatalf("decode audit: %v", err)
	}
	if audit["ok"] != true {
		t.Fatalf("expected audit ok=true, got %+v", audit)
	}
	lakeMap, _ := audit["columnarLakehouse"].(map[string]any)
	if lakeMap["erasureBitrotHealed"] != true || lakeMap["parquetPrunedRowGroups"] != float64(1) {
		t.Fatalf("expected Reed-Solomon bitrot self-heal and Parquet Zone-Map pruning, got %+v", lakeMap)
	}
	scMap, _ := audit["supplyChainAndSim"].(map[string]any)
	if scMap["resilientSupplierCount"] != float64(3) || scMap["twoPCState"] != "COMMITTED" {
		t.Fatalf("expected 3 resilient Datalog suppliers and COMMITTED 2PC state, got %+v", scMap)
	}

	// 5. R1.49 Lakehouse Compaction Epoch Advance & Stale Console Fence (`409 Conflict`)
	advBody, _ := json.Marshal(map[string]string{
		"epoch":  "r1-49-lakehouse-compaction-e2",
		"reason": "parquet-compaction-epoch-cutover",
	})
	advReq := httptest.NewRequest(http.MethodPost, "/api/lakehouse/advance-schema-epoch", bytes.NewReader(advBody))
	advReq.Header.Set("Content-Type", "application/json")
	advRec := httptest.NewRecorder()
	lp.ServeHTTP(advRec, advReq)
	if advRec.Code != http.StatusOK {
		t.Fatalf("POST /api/lakehouse/advance-schema-epoch status=%d body=%s", advRec.Code, advRec.Body.String())
	}

	staleReq := httptest.NewRequest(http.MethodGet, "/facilities/fab-dresden-01/supply-chain", nil)
	staleReq.Header.Set("Accept", "application/vnd.nexos.page+json")
	staleReq.Header.Set(nexosjs.HeaderNexosBuild, gen.BuildID)
	staleReq.Header.Set(nexosjs.HeaderNexosRuntime, gen.RuntimeID)
	staleReq.Header.Set(nexosjs.HeaderNexosEpoch, gen.Epoch)
	staleRec := httptest.NewRecorder()
	lp.ServeHTTP(staleRec, staleReq)
	if staleRec.Code != http.StatusConflict || !strings.Contains(staleRec.Body.String(), "NEXOS_RECOVERY_EPOCH_MISMATCH") {
		t.Fatalf("expected 409 Conflict NEXOS_RECOVERY_EPOCH_MISMATCH after compaction epoch cutover, got status=%d body=%s", staleRec.Code, staleRec.Body.String())
	}
}
