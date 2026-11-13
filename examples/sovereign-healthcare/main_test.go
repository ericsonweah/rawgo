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

func TestSovereignHealthcareGenomicsAndFederatedClinicalAIEndToEnd(t *testing.T) {
	hp, err := NewSovereignHealthcarePlatform()
	if err != nil {
		t.Fatalf("NewSovereignHealthcarePlatform: %v", err)
	}

	// 1. Out-of-Order Streaming Suspense on /trials/onc-204/cohorts:
	// Verify B2 (Roaring Cohort Facets, 2ms) flushes before B1 (Paillier 512-bit FHE Multi-Hospital Tally, 25ms)
	cohortsReq := httptest.NewRequest(http.MethodGet, "/trials/onc-204/cohorts", nil)
	cohortsRec := httptest.NewRecorder()
	hp.ServeHTTP(cohortsRec, cohortsReq)
	if cohortsRec.Code != http.StatusOK {
		t.Fatalf("GET /trials/onc-204/cohorts status=%d body=%s", cohortsRec.Code, cohortsRec.Body.String())
	}
	html := cohortsRec.Body.String()
	idxB2 := strings.Index(html, `<template data-nexos-boundary="B2-roaring-cohort-facets">`)
	idxB1 := strings.Index(html, `<template data-nexos-boundary="B1-paillier-fhe-biomarker">`)
	if idxB2 < 0 || idxB1 < 0 || !(idxB2 < idxB1) {
		t.Fatalf("expected fast B2 Roaring Cohort Facets (%d) to flush out-of-order BEFORE slow B1 Paillier FHE Tally (%d):\n%s", idxB2, idxB1, html)
	}
	if !strings.Contains(html, "Paillier FHE Encrypted Biomarker Sum: 1350") {
		t.Fatalf("expected B1 to contain Paillier FHE Encrypted Biomarker Sum: 1350, got:\n%s", html)
	}

	// 2. Partial Nested Layout Diff Navigation (/trials/onc-204/cohorts -> /trials/onc-204/genomics)
	gen := hp.Nexos.Recovery().Current()
	navReq := httptest.NewRequest(http.MethodGet, "/trials/onc-204/genomics", nil)
	navReq.Header.Set("Accept", "application/vnd.nexos.page+json")
	navReq.Header.Set(nexosjs.HeaderNexosFromPath, "/trials/onc-204/cohorts")
	navReq.Header.Set(nexosjs.HeaderNexosBuild, gen.BuildID)
	navReq.Header.Set(nexosjs.HeaderNexosRuntime, gen.RuntimeID)
	navReq.Header.Set(nexosjs.HeaderNexosEpoch, gen.Epoch)
	navRec := httptest.NewRecorder()
	hp.ServeHTTP(navRec, navReq)
	if navRec.Code != http.StatusOK {
		t.Fatalf("partial navigation to /trials/onc-204/genomics failed: status=%d body=%s", navRec.Code, navRec.Body.String())
	}
	var navPayload map[string]any
	if err := json.Unmarshal(navRec.Body.Bytes(), &navPayload); err != nil {
		t.Fatalf("decode navPayload: %v", err)
	}
	layoutDiff, _ := navPayload["layoutDiff"].(map[string]any)
	if layoutDiff["pivotLayoutId"] != "trial-shell" {
		t.Fatalf("expected pivotLayoutId=trial-shell, got %+v", layoutDiff)
	}

	// 3. RSC-Style Flight Wire Stream (`Accept: application/vnd.nexos.flight+x-ndjson`)
	flightReq := httptest.NewRequest(http.MethodGet, "/trials/onc-204/cohorts", nil)
	flightReq.Header.Set("Accept", nexosjs.MimeNexosFlight)
	flightReq.Header.Set(nexosjs.HeaderNexosFromPath, "/trials/onc-204/genomics")
	flightReq.Header.Set(nexosjs.HeaderNexosBuild, gen.BuildID)
	flightReq.Header.Set(nexosjs.HeaderNexosRuntime, gen.RuntimeID)
	flightReq.Header.Set(nexosjs.HeaderNexosEpoch, gen.Epoch)
	flightRec := httptest.NewRecorder()
	hp.ServeHTTP(flightRec, flightReq)
	if flightRec.Code != http.StatusOK {
		t.Fatalf("Flight stream failed: status=%d body=%s", flightRec.Code, flightRec.Body.String())
	}
	rows, err := nexosjs.ParseFlightStream(flightRec.Body.String())
	if err != nil || len(rows) < 5 {
		t.Fatalf("ParseFlightStream failed (rows=%d, err=%v):\n%s", len(rows), err, flightRec.Body.String())
	}

	// 4. Full Sovereign Healthcare, Genomics & Federated Clinical AI Audit (`GET /api/healthcare/audit`)
	auditReq := httptest.NewRequest(http.MethodGet, "/api/healthcare/audit", nil)
	auditRec := httptest.NewRecorder()
	hp.ServeHTTP(auditRec, auditReq)
	if auditRec.Code != http.StatusOK {
		t.Fatalf("GET /api/healthcare/audit status=%d body=%s", auditRec.Code, auditRec.Body.String())
	}
	var audit map[string]any
	if err := json.Unmarshal(auditRec.Body.Bytes(), &audit); err != nil {
		t.Fatalf("decode audit: %v", err)
	}
	if audit["ok"] != true {
		t.Fatalf("expected audit ok=true, got %+v", audit)
	}
	fheMap, _ := audit["paillierFHE"].(map[string]any)
	if fheMap["exactMatch"] != true || fheMap["decryptedTotal"] != float64(1350) {
		t.Fatalf("expected Paillier FHE decryptedTotal=1350 (420+510+390+30), got %+v", fheMap)
	}
	tensorMap, _ := audit["tensorAutogradInt8"].(map[string]any)
	if tensorMap["lossConverged"] != true {
		t.Fatalf("expected Tensor Autograd AdamW loss to converge, got %+v", tensorMap)
	}
	genomicMap, _ := audit["genomicsFMIndex"].(map[string]any)
	if genomicMap["bwtReversible"] != true || genomicMap["exactMotifCount"] != float64(3) || genomicMap["myersFuzzyHits"] == float64(0) {
		t.Fatalf("expected BWT reversible, 3 exact CRISPR motifs, and Myers fuzzy matches, got %+v", genomicMap)
	}
	hipaaMap, _ := audit["hipaaCompliance"].(map[string]any)
	if hipaaMap["unrecoverable"] != true || hipaaMap["evidenceVerified"] != true {
		t.Fatalf("expected HIPAA/GDPR crypto-shredding unrecoverable=true & evidenceVerified=true, got %+v", hipaaMap)
	}

	// 5. R1.49 Clinical Protocol-Amendment Epoch Advance & Stale Terminal Fence (`409 Conflict`)
	amendBody, _ := json.Marshal(map[string]string{
		"epoch":  "r1-49-protocol-amendment-v2",
		"reason": "clinical-trial-protocol-amendment",
	})
	amendReq := httptest.NewRequest(http.MethodPost, "/api/healthcare/amend-protocol-epoch", bytes.NewReader(amendBody))
	amendReq.Header.Set("Content-Type", "application/json")
	amendRec := httptest.NewRecorder()
	hp.ServeHTTP(amendRec, amendReq)
	if amendRec.Code != http.StatusOK {
		t.Fatalf("POST /api/healthcare/amend-protocol-epoch status=%d body=%s", amendRec.Code, amendRec.Body.String())
	}

	staleReq := httptest.NewRequest(http.MethodGet, "/trials/onc-204/federated-ai", nil)
	staleReq.Header.Set("Accept", "application/vnd.nexos.page+json")
	staleReq.Header.Set(nexosjs.HeaderNexosBuild, gen.BuildID)
	staleReq.Header.Set(nexosjs.HeaderNexosRuntime, gen.RuntimeID)
	staleReq.Header.Set(nexosjs.HeaderNexosEpoch, gen.Epoch)
	staleRec := httptest.NewRecorder()
	hp.ServeHTTP(staleRec, staleReq)
	if staleRec.Code != http.StatusConflict || !strings.Contains(staleRec.Body.String(), "NEXOS_RECOVERY_EPOCH_MISMATCH") {
		t.Fatalf("expected 409 Conflict NEXOS_RECOVERY_EPOCH_MISMATCH after protocol amendment, got status=%d body=%s", staleRec.Code, staleRec.Body.String())
	}
}
