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

func TestEnterpriseMultiTenantControlPlaneEndToEnd(t *testing.T) {
	cp, err := NewEnterpriseControlPlane()
	if err != nil {
		t.Fatalf("NewEnterpriseControlPlane failed: %v", err)
	}

	// 1. Verify out-of-order streaming SSR on /tenants/acme/overview (B2 consensus flushes before B1 hybrid RAG)
	overviewReq := httptest.NewRequest(http.MethodGet, "/tenants/acme/overview", nil)
	overviewRec := httptest.NewRecorder()
	cp.ServeHTTP(overviewRec, overviewReq)
	if overviewRec.Code != http.StatusOK {
		t.Fatalf("GET /tenants/acme/overview status=%d body=%s", overviewRec.Code, overviewRec.Body.String())
	}
	overviewBody := overviewRec.Body.String()
	idxB2 := strings.Index(overviewBody, `<template data-nexos-boundary="B2">`)
	idxB1 := strings.Index(overviewBody, `<template data-nexos-boundary="B1">`)
	if idxB2 < 0 || idxB1 < 0 || !(idxB2 < idxB1) {
		t.Fatalf("expected out-of-order suspense B2 (4ms PBFT quorum) before B1 (25ms Hybrid RAG): idxB2=%d idxB1=%d body=%s", idxB2, idxB1, overviewBody)
	}
	if !strings.Contains(overviewBody, "runbook-epoch-recovery") {
		t.Fatalf("expected Hybrid BM25+HNSW RAG boundary B1 to resolve runbook-epoch-recovery, got %s", overviewBody)
	}

	// 2. Verify Partial Nested Layout Diff when navigating /tenants/acme/overview -> /tenants/acme/governance
	// Should preserve ["root", "tenant-shell"] and "tenant-nav-island", swapping only leaf into [data-nexos-layout-outlet="tenant-shell"]
	gen := cp.Nexos.Recovery().Current()
	navReq := httptest.NewRequest(http.MethodGet, "/tenants/acme/governance", nil)
	navReq.Header.Set("Accept", "application/vnd.nexos.page+json")
	navReq.Header.Set(nexosjs.HeaderNexosFromPath, "/tenants/acme/overview")
	navReq.Header.Set(nexosjs.HeaderNexosBuild, gen.BuildID)
	navReq.Header.Set(nexosjs.HeaderNexosRuntime, gen.RuntimeID)
	navReq.Header.Set(nexosjs.HeaderNexosEpoch, gen.Epoch)
	navRec := httptest.NewRecorder()
	cp.ServeHTTP(navRec, navReq)
	if navRec.Code != http.StatusOK {
		t.Fatalf("partial navigation failed: status=%d body=%s", navRec.Code, navRec.Body.String())
	}
	var navPayload map[string]any
	if err := json.Unmarshal(navRec.Body.Bytes(), &navPayload); err != nil {
		t.Fatalf("unmarshal navPayload failed: %v", err)
	}
	layoutDiff, ok := navPayload["layoutDiff"].(map[string]any)
	if !ok || layoutDiff["pivotLayoutId"] != "tenant-shell" {
		t.Fatalf("expected layoutDiff with pivotLayoutId=tenant-shell, got %+v", navPayload["layoutDiff"])
	}

	// 3. Verify RSC-Style Flight Wire Stream (`application/vnd.nexos.flight+x-ndjson`)
	flightReq := httptest.NewRequest(http.MethodGet, "/tenants/acme/overview", nil)
	flightReq.Header.Set("Accept", nexosjs.MimeNexosFlight)
	flightReq.Header.Set(nexosjs.HeaderNexosFromPath, "/tenants/acme/governance")
	flightReq.Header.Set(nexosjs.HeaderNexosBuild, gen.BuildID)
	flightReq.Header.Set(nexosjs.HeaderNexosRuntime, gen.RuntimeID)
	flightReq.Header.Set(nexosjs.HeaderNexosEpoch, gen.Epoch)
	flightRec := httptest.NewRecorder()
	cp.ServeHTTP(flightRec, flightReq)
	if flightRec.Code != http.StatusOK {
		t.Fatalf("Flight stream failed: status=%d body=%s", flightRec.Code, flightRec.Body.String())
	}
	flightRows, err := nexosjs.ParseFlightStream(flightRec.Body.String())
	if err != nil || len(flightRows) < 5 {
		t.Fatalf("ParseFlightStream failed or insufficient rows: err=%v rows=%+v", err, flightRows)
	}

	// 4. Verify full 10-subsystem Control Plane Verification endpoint (`GET /api/cloud/summary`)
	sumReq := httptest.NewRequest(http.MethodGet, "/api/cloud/summary", nil)
	sumRec := httptest.NewRecorder()
	cp.ServeHTTP(sumRec, sumReq)
	if sumRec.Code != http.StatusOK {
		t.Fatalf("GET /api/cloud/summary failed: status=%d body=%s", sumRec.Code, sumRec.Body.String())
	}
	var summary map[string]any
	if err := json.Unmarshal(sumRec.Body.Bytes(), &summary); err != nil {
		t.Fatalf("unmarshal summary failed: %v", err)
	}
	if summary["ok"] != true {
		t.Fatalf("expected summary ok=true, got %+v", summary)
	}

	// 5. Verify Live Differential Flamegraph SVG (`GET /api/cloud/telemetry/flamegraph.svg`)
	svgReq := httptest.NewRequest(http.MethodGet, "/api/cloud/telemetry/flamegraph.svg", nil)
	svgRec := httptest.NewRecorder()
	cp.ServeHTTP(svgRec, svgReq)
	if svgRec.Code != http.StatusOK || !strings.Contains(svgRec.Body.String(), "<svg") {
		t.Fatalf("expected flamegraph SVG, got status=%d body=%s", svgRec.Code, svgRec.Body.String())
	}

	// 6. Verify R1.49 Operational Epoch Advance & Stale Generation 409 Conflict Fencing
	advBody, _ := json.Marshal(map[string]string{
		"epoch":  "r1-49-e2-restored",
		"reason": "cluster-snapshot-rollback",
	})
	advReq := httptest.NewRequest(http.MethodPost, "/api/cloud/recovery/advance-epoch", bytes.NewReader(advBody))
	advReq.Header.Set("Content-Type", "application/json")
	advRec := httptest.NewRecorder()
	cp.ServeHTTP(advRec, advReq)
	if advRec.Code != http.StatusOK {
		t.Fatalf("advance-epoch failed: status=%d body=%s", advRec.Code, advRec.Body.String())
	}

	// A client still carrying the old epoch (`gen.Epoch`) must now fail closed with 409 Conflict (NEXOS_RECOVERY_EPOCH_MISMATCH)
	staleReq := httptest.NewRequest(http.MethodGet, "/tenants/acme/trading", nil)
	staleReq.Header.Set("Accept", "application/vnd.nexos.page+json")
	staleReq.Header.Set(nexosjs.HeaderNexosBuild, gen.BuildID)
	staleReq.Header.Set(nexosjs.HeaderNexosRuntime, gen.RuntimeID)
	staleReq.Header.Set(nexosjs.HeaderNexosEpoch, gen.Epoch)
	staleRec := httptest.NewRecorder()
	cp.ServeHTTP(staleRec, staleReq)
	if staleRec.Code != http.StatusConflict || !strings.Contains(staleRec.Body.String(), "NEXOS_RECOVERY_EPOCH_MISMATCH") {
		t.Fatalf("expected 409 Conflict NEXOS_RECOVERY_EPOCH_MISMATCH for stale client epoch, got status=%d body=%s", staleRec.Code, staleRec.Body.String())
	}
}
