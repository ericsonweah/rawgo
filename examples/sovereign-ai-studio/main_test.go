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

func TestSovereignAIStudioCRDTFormulaAndWebRTCEndToEnd(t *testing.T) {
	st, err := NewSovereignAIStudio()
	if err != nil {
		t.Fatalf("NewSovereignAIStudio: %v", err)
	}

	// 1. Out-of-Order Streaming Suspense on /workspaces/design-q4/canvas:
	// Verify B2 (CRDT + Formula DAG + STUN/SDP, 2ms) flushes before B1 (PDF 1.7 + Hybrid RAG, 25ms)
	canReq := httptest.NewRequest(http.MethodGet, "/workspaces/design-q4/canvas", nil)
	canRec := httptest.NewRecorder()
	st.ServeHTTP(canRec, canReq)
	if canRec.Code != http.StatusOK {
		t.Fatalf("GET /workspaces/design-q4/canvas status=%d body=%s", canRec.Code, canRec.Body.String())
	}
	html := canRec.Body.String()
	idxB2 := strings.Index(html, `<template data-nexos-boundary="B2-crdt-formula-webrtc">`)
	idxB1 := strings.Index(html, `<template data-nexos-boundary="B1-pdf-hybrid-rag">`)
	if idxB2 < 0 || idxB1 < 0 || !(idxB2 < idxB1) {
		t.Fatalf("expected fast B2 CRDT/Formula (%d) to flush out-of-order BEFORE slow B1 PDF/RAG (%d):\n%s", idxB2, idxB1, html)
	}
	if !strings.Contains(html, "PDF 1.7 Pages: 1 (Valid: true)") {
		t.Fatalf("expected B1 to contain PDF 1.7 Pages: 1 (Valid: true), got:\n%s", html)
	}

	// 2. Partial Nested Layout Diff Navigation (/workspaces/design-q4/canvas -> /workspaces/design-q4/spreadsheet)
	gen := st.Nexos.Recovery().Current()
	navReq := httptest.NewRequest(http.MethodGet, "/workspaces/design-q4/spreadsheet", nil)
	navReq.Header.Set("Accept", "application/vnd.nexos.page+json")
	navReq.Header.Set(nexosjs.HeaderNexosFromPath, "/workspaces/design-q4/canvas")
	navReq.Header.Set(nexosjs.HeaderNexosBuild, gen.BuildID)
	navReq.Header.Set(nexosjs.HeaderNexosRuntime, gen.RuntimeID)
	navReq.Header.Set(nexosjs.HeaderNexosEpoch, gen.Epoch)
	navRec := httptest.NewRecorder()
	st.ServeHTTP(navRec, navReq)
	if navRec.Code != http.StatusOK {
		t.Fatalf("partial navigation to /workspaces/design-q4/spreadsheet failed: status=%d body=%s", navRec.Code, navRec.Body.String())
	}
	var navPayload map[string]any
	if err := json.Unmarshal(navRec.Body.Bytes(), &navPayload); err != nil {
		t.Fatalf("decode navPayload: %v", err)
	}
	layoutDiff, _ := navPayload["layoutDiff"].(map[string]any)
	if layoutDiff["pivotLayoutId"] != "workspace-shell" {
		t.Fatalf("expected pivotLayoutId=workspace-shell, got %+v", layoutDiff)
	}

	// 3. RSC-Style Flight Wire Stream (`Accept: application/vnd.nexos.flight+x-ndjson`)
	flightReq := httptest.NewRequest(http.MethodGet, "/workspaces/design-q4/canvas", nil)
	flightReq.Header.Set("Accept", nexosjs.MimeNexosFlight)
	flightReq.Header.Set(nexosjs.HeaderNexosFromPath, "/workspaces/design-q4/spreadsheet")
	flightReq.Header.Set(nexosjs.HeaderNexosBuild, gen.BuildID)
	flightReq.Header.Set(nexosjs.HeaderNexosRuntime, gen.RuntimeID)
	flightReq.Header.Set(nexosjs.HeaderNexosEpoch, gen.Epoch)
	flightRec := httptest.NewRecorder()
	st.ServeHTTP(flightRec, flightReq)
	if flightRec.Code != http.StatusOK {
		t.Fatalf("Flight stream failed: status=%d body=%s", flightRec.Code, flightRec.Body.String())
	}
	rows, err := nexosjs.ParseFlightStream(flightRec.Body.String())
	if err != nil || len(rows) < 5 {
		t.Fatalf("ParseFlightStream failed (rows=%d, err=%v):\n%s", len(rows), err, flightRec.Body.String())
	}

	// 4. Full Studio Audit (`GET /api/studio/audit`)
	auditReq := httptest.NewRequest(http.MethodGet, "/api/studio/audit", nil)
	auditRec := httptest.NewRecorder()
	st.ServeHTTP(auditRec, auditReq)
	if auditRec.Code != http.StatusOK {
		t.Fatalf("GET /api/studio/audit status=%d body=%s", auditRec.Code, auditRec.Body.String())
	}
	var audit map[string]any
	if err := json.Unmarshal(auditRec.Body.Bytes(), &audit); err != nil {
		t.Fatalf("decode audit: %v", err)
	}
	if audit["ok"] != true {
		t.Fatalf("expected audit ok=true, got %+v", audit)
	}
	crdtMap, _ := audit["crdtFormulaAndWebRTC"].(map[string]any)
	if crdtMap["crdtConverged"] != true || crdtMap["crdtText"] != "Sovereign AI Studio" {
		t.Fatalf("expected CRDT convergence, got %+v", crdtMap)
	}
	pdfMap, _ := audit["hybridRAGAndPDF17"].(map[string]any)
	if pdfMap["pdfValid"] != true || pdfMap["topDocID"] != "doc-crdt-rga" {
		t.Fatalf("expected valid PDF 1.7 & topDocID=doc-crdt-rga, got %+v", pdfMap)
	}

	// 5. R1.49 Snapshot-Restore Epoch Advance & Stale Client Fence (`409 Conflict`)
	restBody, _ := json.Marshal(map[string]string{
		"epoch":  "r1-49-crdt-snapshot-restore-e2",
		"reason": "workspace-crdt-checkpoint-restore",
	})
	restReq := httptest.NewRequest(http.MethodPost, "/api/studio/restore-snapshot-epoch", bytes.NewReader(restBody))
	restReq.Header.Set("Content-Type", "application/json")
	restRec := httptest.NewRecorder()
	st.ServeHTTP(restRec, restReq)
	if restRec.Code != http.StatusOK {
		t.Fatalf("POST /api/studio/restore-snapshot-epoch status=%d body=%s", restRec.Code, restRec.Body.String())
	}

	staleReq := httptest.NewRequest(http.MethodGet, "/workspaces/design-q4/studio-ai", nil)
	staleReq.Header.Set("Accept", "application/vnd.nexos.page+json")
	staleReq.Header.Set(nexosjs.HeaderNexosBuild, gen.BuildID)
	staleReq.Header.Set(nexosjs.HeaderNexosRuntime, gen.RuntimeID)
	staleReq.Header.Set(nexosjs.HeaderNexosEpoch, gen.Epoch)
	staleRec := httptest.NewRecorder()
	st.ServeHTTP(staleRec, staleReq)
	if staleRec.Code != http.StatusConflict || !strings.Contains(staleRec.Body.String(), "NEXOS_RECOVERY_EPOCH_MISMATCH") {
		t.Fatalf("expected 409 Conflict NEXOS_RECOVERY_EPOCH_MISMATCH after snapshot restore epoch advance, got status=%d body=%s", staleRec.Code, staleRec.Body.String())
	}
}
