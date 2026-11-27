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

func TestSovereignDevSecOpsFormalVerificationAndWASISandboxEndToEnd(t *testing.T) {
	df, err := NewSovereignDevSecOpsForge()
	if err != nil {
		t.Fatalf("NewSovereignDevSecOpsForge: %v", err)
	}

	// 1. Out-of-Order Streaming Suspense on /repos/kernel-core/commits:
	// Verify B2 (ROBDD Symbolic Equivalence & AST Taint, 2ms) flushes before B1 (FastCDC Delta Dedup & WASI Sandbox, 25ms)
	comReq := httptest.NewRequest(http.MethodGet, "/repos/kernel-core/commits", nil)
	comRec := httptest.NewRecorder()
	df.ServeHTTP(comRec, comReq)
	if comRec.Code != http.StatusOK {
		t.Fatalf("GET /repos/kernel-core/commits status=%d body=%s", comRec.Code, comRec.Body.String())
	}
	html := comRec.Body.String()
	idxB2 := strings.Index(html, `<template data-nexos-boundary="B2-robdd-ast-taint">`)
	idxB1 := strings.Index(html, `<template data-nexos-boundary="B1-fastcdc-wasi-sbom">`)
	if idxB2 < 0 || idxB1 < 0 || !(idxB2 < idxB1) {
		t.Fatalf("expected fast B2 ROBDD/AST (%d) to flush out-of-order BEFORE slow B1 FastCDC/WASI (%d):\n%s", idxB2, idxB1, html)
	}
	if !strings.Contains(html, "WASI Escape Blocked: true") {
		t.Fatalf("expected B1 to contain WASI Escape Blocked: true, got:\n%s", html)
	}

	// 2. Partial Nested Layout Diff Navigation (/repos/kernel-core/commits -> /repos/kernel-core/formal-verification)
	gen := df.Nexos.Recovery().Current()
	navReq := httptest.NewRequest(http.MethodGet, "/repos/kernel-core/formal-verification", nil)
	navReq.Header.Set("Accept", "application/vnd.nexos.page+json")
	navReq.Header.Set(nexosjs.HeaderNexosFromPath, "/repos/kernel-core/commits")
	navReq.Header.Set(nexosjs.HeaderNexosBuild, gen.BuildID)
	navReq.Header.Set(nexosjs.HeaderNexosRuntime, gen.RuntimeID)
	navReq.Header.Set(nexosjs.HeaderNexosEpoch, gen.Epoch)
	navRec := httptest.NewRecorder()
	df.ServeHTTP(navRec, navReq)
	if navRec.Code != http.StatusOK {
		t.Fatalf("partial navigation to /repos/kernel-core/formal-verification failed: status=%d body=%s", navRec.Code, navRec.Body.String())
	}
	var navPayload map[string]any
	if err := json.Unmarshal(navRec.Body.Bytes(), &navPayload); err != nil {
		t.Fatalf("decode navPayload: %v", err)
	}
	layoutDiff, _ := navPayload["layoutDiff"].(map[string]any)
	if layoutDiff["pivotLayoutId"] != "repo-shell" {
		t.Fatalf("expected pivotLayoutId=repo-shell, got %+v", layoutDiff)
	}

	// 3. RSC-Style Flight Wire Stream (`Accept: application/vnd.nexos.flight+x-ndjson`)
	flightReq := httptest.NewRequest(http.MethodGet, "/repos/kernel-core/commits", nil)
	flightReq.Header.Set("Accept", nexosjs.MimeNexosFlight)
	flightReq.Header.Set(nexosjs.HeaderNexosFromPath, "/repos/kernel-core/formal-verification")
	flightReq.Header.Set(nexosjs.HeaderNexosBuild, gen.BuildID)
	flightReq.Header.Set(nexosjs.HeaderNexosRuntime, gen.RuntimeID)
	flightReq.Header.Set(nexosjs.HeaderNexosEpoch, gen.Epoch)
	flightRec := httptest.NewRecorder()
	df.ServeHTTP(flightRec, flightReq)
	if flightRec.Code != http.StatusOK {
		t.Fatalf("Flight stream failed: status=%d body=%s", flightRec.Code, flightRec.Body.String())
	}
	rows, err := nexosjs.ParseFlightStream(flightRec.Body.String())
	if err != nil || len(rows) < 5 {
		t.Fatalf("ParseFlightStream failed (rows=%d, err=%v):\n%s", len(rows), err, flightRec.Body.String())
	}

	// 4. Full DevSecOps Audit (`GET /api/devsecops/audit`)
	auditReq := httptest.NewRequest(http.MethodGet, "/api/devsecops/audit", nil)
	auditRec := httptest.NewRecorder()
	df.ServeHTTP(auditRec, auditReq)
	if auditRec.Code != http.StatusOK {
		t.Fatalf("GET /api/devsecops/audit status=%d body=%s", auditRec.Code, auditRec.Body.String())
	}
	var audit map[string]any
	if err := json.Unmarshal(auditRec.Body.Bytes(), &audit); err != nil {
		t.Fatalf("decode audit: %v", err)
	}
	if audit["ok"] != true {
		t.Fatalf("expected audit ok=true, got %+v", audit)
	}
	verMap, _ := audit["formalVerification"].(map[string]any)
	if verMap["robddEquivalent"] != true || verMap["robddSatModels"] != float64(4) {
		t.Fatalf("expected ROBDD equivalence=true & #SAT=4, got %+v", verMap)
	}
	sbMap, _ := audit["sandboxAndSBOM"].(map[string]any)
	if sbMap["wasiEscapeBlocked"] != true || sbMap["deltaExactMatch"] != true {
		t.Fatalf("expected WASI escape blocked & FastCDC delta exact match, got %+v", sbMap)
	}

	// 5. R1.49 Quarantine Epoch Advance & Stale Console Fence (`409 Conflict`)
	qBody, _ := json.Marshal(map[string]string{
		"epoch":  "r1-49-cve-quarantine-e2",
		"reason": "supply-chain-key-rotation",
	})
	qReq := httptest.NewRequest(http.MethodPost, "/api/devsecops/quarantine-epoch", bytes.NewReader(qBody))
	qReq.Header.Set("Content-Type", "application/json")
	qRec := httptest.NewRecorder()
	df.ServeHTTP(qRec, qReq)
	if qRec.Code != http.StatusOK {
		t.Fatalf("POST /api/devsecops/quarantine-epoch status=%d body=%s", qRec.Code, qRec.Body.String())
	}

	staleReq := httptest.NewRequest(http.MethodGet, "/repos/kernel-core/supply-chain", nil)
	staleReq.Header.Set("Accept", "application/vnd.nexos.page+json")
	staleReq.Header.Set(nexosjs.HeaderNexosBuild, gen.BuildID)
	staleReq.Header.Set(nexosjs.HeaderNexosRuntime, gen.RuntimeID)
	staleReq.Header.Set(nexosjs.HeaderNexosEpoch, gen.Epoch)
	staleRec := httptest.NewRecorder()
	df.ServeHTTP(staleRec, staleReq)
	if staleRec.Code != http.StatusConflict || !strings.Contains(staleRec.Body.String(), "NEXOS_RECOVERY_EPOCH_MISMATCH") {
		t.Fatalf("expected 409 Conflict NEXOS_RECOVERY_EPOCH_MISMATCH after quarantine epoch rotation, got status=%d body=%s", staleRec.Code, staleRec.Body.String())
	}
}
