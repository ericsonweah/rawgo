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

func TestSovereignAerospaceSpatialRadarAndPostQuantumCommandMeshEndToEnd(t *testing.T) {
	ap, err := NewSovereignAerospacePlatform()
	if err != nil {
		t.Fatalf("NewSovereignAerospacePlatform: %v", err)
	}

	// 1. Out-of-Order Streaming Suspense on /sectors/leo-polar/radar:
	// Verify B2 (Hilbert R-Tree k-NN & Sutherland-Hodgman Clipping, 2ms) flushes before B1 (Cooley-Tukey FFT & Kalman, 25ms)
	radarReq := httptest.NewRequest(http.MethodGet, "/sectors/leo-polar/radar", nil)
	radarRec := httptest.NewRecorder()
	ap.ServeHTTP(radarRec, radarReq)
	if radarRec.Code != http.StatusOK {
		t.Fatalf("GET /sectors/leo-polar/radar status=%d body=%s", radarRec.Code, radarRec.Body.String())
	}
	html := radarRec.Body.String()
	idxB2 := strings.Index(html, `<template data-nexos-boundary="B2-hilbert-rtree-knn">`)
	idxB1 := strings.Index(html, `<template data-nexos-boundary="B1-fft-kalman-petri">`)
	if idxB2 < 0 || idxB1 < 0 || !(idxB2 < idxB1) {
		t.Fatalf("expected fast B2 Hilbert R-Tree (%d) to flush out-of-order BEFORE slow B1 FFT/Kalman (%d):\n%s", idxB2, idxB1, html)
	}
	if !strings.Contains(html, "Dominant Doppler Peak: 16.0 Hz") {
		t.Fatalf("expected B1 to contain Dominant Doppler Peak: 16.0 Hz, got:\n%s", html)
	}

	// 2. Partial Nested Layout Diff Navigation (/sectors/leo-polar/radar -> /sectors/leo-polar/trajectories)
	gen := ap.Nexos.Recovery().Current()
	navReq := httptest.NewRequest(http.MethodGet, "/sectors/leo-polar/trajectories", nil)
	navReq.Header.Set("Accept", "application/vnd.nexos.page+json")
	navReq.Header.Set(nexosjs.HeaderNexosFromPath, "/sectors/leo-polar/radar")
	navReq.Header.Set(nexosjs.HeaderNexosBuild, gen.BuildID)
	navReq.Header.Set(nexosjs.HeaderNexosRuntime, gen.RuntimeID)
	navReq.Header.Set(nexosjs.HeaderNexosEpoch, gen.Epoch)
	navRec := httptest.NewRecorder()
	ap.ServeHTTP(navRec, navReq)
	if navRec.Code != http.StatusOK {
		t.Fatalf("partial navigation to /sectors/leo-polar/trajectories failed: status=%d body=%s", navRec.Code, navRec.Body.String())
	}
	var navPayload map[string]any
	if err := json.Unmarshal(navRec.Body.Bytes(), &navPayload); err != nil {
		t.Fatalf("decode navPayload: %v", err)
	}
	layoutDiff, _ := navPayload["layoutDiff"].(map[string]any)
	if layoutDiff["pivotLayoutId"] != "sector-shell" {
		t.Fatalf("expected pivotLayoutId=sector-shell, got %+v", layoutDiff)
	}

	// 3. RSC-Style Flight Wire Stream (`Accept: application/vnd.nexos.flight+x-ndjson`)
	flightReq := httptest.NewRequest(http.MethodGet, "/sectors/leo-polar/radar", nil)
	flightReq.Header.Set("Accept", nexosjs.MimeNexosFlight)
	flightReq.Header.Set(nexosjs.HeaderNexosFromPath, "/sectors/leo-polar/trajectories")
	flightReq.Header.Set(nexosjs.HeaderNexosBuild, gen.BuildID)
	flightReq.Header.Set(nexosjs.HeaderNexosRuntime, gen.RuntimeID)
	flightReq.Header.Set(nexosjs.HeaderNexosEpoch, gen.Epoch)
	flightRec := httptest.NewRecorder()
	ap.ServeHTTP(flightRec, flightReq)
	if flightRec.Code != http.StatusOK {
		t.Fatalf("Flight stream failed: status=%d body=%s", flightRec.Code, flightRec.Body.String())
	}
	rows, err := nexosjs.ParseFlightStream(flightRec.Body.String())
	if err != nil || len(rows) < 5 {
		t.Fatalf("ParseFlightStream failed (rows=%d, err=%v):\n%s", len(rows), err, flightRec.Body.String())
	}

	// 4. Full Aerospace Audit (`GET /api/aerospace/audit`)
	auditReq := httptest.NewRequest(http.MethodGet, "/api/aerospace/audit", nil)
	auditRec := httptest.NewRecorder()
	ap.ServeHTTP(auditRec, auditReq)
	if auditRec.Code != http.StatusOK {
		t.Fatalf("GET /api/aerospace/audit status=%d body=%s", auditRec.Code, auditRec.Body.String())
	}
	var audit map[string]any
	if err := json.Unmarshal(auditRec.Body.Bytes(), &audit); err != nil {
		t.Fatalf("decode audit: %v", err)
	}
	if audit["ok"] != true {
		t.Fatalf("expected audit ok=true, got %+v", audit)
	}
	pqcMap, _ := audit["postQuantumQUIC"].(map[string]any)
	if pqcMap["kemSharedSecretMatch"] != true || pqcMap["latticeSigVerified"] != true {
		t.Fatalf("expected Post-Quantum ML-KEM + Lattice signature verification to pass, got %+v", pqcMap)
	}
	missionMap, _ := audit["missionOptimization"].(map[string]any)
	if missionMap["petriDeadlockFree"] != true || missionMap["petriInvariantsProved"] != true {
		t.Fatalf("expected Petri-Net formal flight-control verification to pass, got %+v", missionMap)
	}

	// 5. R1.49 Solar-Storm Safe-Mode Epoch Advance & Stale Console Fence (`409 Conflict`)
	rotBody, _ := json.Marshal(map[string]string{
		"epoch":  "r1-49-solar-storm-safe-mode-e2",
		"reason": "solar-flare-safe-mode-handover",
	})
	rotReq := httptest.NewRequest(http.MethodPost, "/api/aerospace/rotate-mission-epoch", bytes.NewReader(rotBody))
	rotReq.Header.Set("Content-Type", "application/json")
	rotRec := httptest.NewRecorder()
	ap.ServeHTTP(rotRec, rotReq)
	if rotRec.Code != http.StatusOK {
		t.Fatalf("POST /api/aerospace/rotate-mission-epoch status=%d body=%s", rotRec.Code, rotRec.Body.String())
	}

	staleReq := httptest.NewRequest(http.MethodGet, "/sectors/leo-polar/tasking", nil)
	staleReq.Header.Set("Accept", "application/vnd.nexos.page+json")
	staleReq.Header.Set(nexosjs.HeaderNexosBuild, gen.BuildID)
	staleReq.Header.Set(nexosjs.HeaderNexosRuntime, gen.RuntimeID)
	staleReq.Header.Set(nexosjs.HeaderNexosEpoch, gen.Epoch)
	staleRec := httptest.NewRecorder()
	ap.ServeHTTP(staleRec, staleReq)
	if staleRec.Code != http.StatusConflict || !strings.Contains(staleRec.Body.String(), "NEXOS_RECOVERY_EPOCH_MISMATCH") {
		t.Fatalf("expected 409 Conflict NEXOS_RECOVERY_EPOCH_MISMATCH after safe-mode epoch rotation, got status=%d body=%s", staleRec.Code, staleRec.Body.String())
	}
}
