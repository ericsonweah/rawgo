package main

import (
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSovereignEDASiliconBDDEGraphAbsInterpPetriSpectralOptAndSpatial(t *testing.T) {
	handler, summary, err := NewEDASiliconServer()
	if err != nil {
		t.Fatalf("NewEDASiliconServer failed: %v", err)
	}

	if !summary.ALUSpecEquivalentToGateNetlist || summary.CarryOutSatCount != 4 {
		t.Fatalf("expected ROBDD LEC equivalence and CarryOut #SAT=4, got %+v", summary)
	}
	if summary.RTLOptimizedExpr != "regA" || summary.RTLOptimalLatency != 1.0 {
		t.Fatalf("expected E-Graph RTL reduction to \"regA\" (cost 1.0), got %q (cost %.1f)",
			summary.RTLOptimizedExpr, summary.RTLOptimalLatency)
	}
	if !summary.HLSSRAMBoundsSafe || !summary.DBMClockSkewConsistent || summary.DBMMaxStageSkewPs != 75 {
		t.Fatalf("unexpected HLS/DBM static timing analysis: %+v", summary)
	}
	if !summary.NoCDeadlockFree || !summary.NoCInvariantsHold || summary.NoCKBound != 2 {
		t.Fatalf("unexpected Petri-Net NoC verification: %+v", summary)
	}
	if !summary.CheegerInequalityHolds || summary.FiedlerLambda2 <= 0 {
		t.Fatalf("unexpected spectral VLSI partitioning: %+v", summary)
	}
	if math.Abs(summary.HungarianRoutingCostUm-59.0) > 1e-6 {
		t.Fatalf("expected Hungarian minimum wirelength 59.0 um, got %.2f", summary.HungarianRoutingCostUm)
	}
	if summary.DRCIntersectingMacros != 3 || math.Abs(summary.ReticleClippedAreaUm2-5000.0) > 1e-6 {
		t.Fatalf("unexpected R-Tree DRC or reticle polygon area: %+v", summary)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/eda-silicon/summary", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/eda-silicon/summary status = %d", rec.Code)
	}
	var apiSummary EDASiliconSummary
	if err := json.Unmarshal(rec.Body.Bytes(), &apiSummary); err != nil {
		t.Fatalf("unmarshal summary: %v", err)
	}
	if apiSummary.TapeoutID != "SOVEREIGN-RISCV-AI-TENSOR-CORE-2NM" {
		t.Fatalf("unexpected tapeout ID: %q", apiSummary.TapeoutID)
	}

	htmlReq := httptest.NewRequest(http.MethodGet, "/foundry/riscv-tensor-2nm/signoff", nil)
	htmlRec := httptest.NewRecorder()
	handler.ServeHTTP(htmlRec, htmlReq)
	if htmlRec.Code != http.StatusOK || !strings.Contains(htmlRec.Body.String(), "importmap") {
		t.Fatalf("unexpected HTML signoff response: status=%d", htmlRec.Code)
	}
}
