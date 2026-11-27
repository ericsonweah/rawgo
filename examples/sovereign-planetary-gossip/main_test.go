package main

import (
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPlanetaryGossipPipeline(t *testing.T) {
	rep, err := RunPlanetaryGossipAudit()
	if err != nil {
		t.Fatalf("RunPlanetaryGossipAudit failed: %v", err)
	}
	// Doubly stochastic 4-state chain has uniform stationary distribution [0.25, 0.25, 0.25, 0.25]
	for i, p := range rep.ErgodicAnalysis.StationaryDistribution {
		if math.Abs(p-0.25) > 1e-4 {
			t.Fatalf("expected uniform stationary prob 0.25 at state %d, got %.6f", i, p)
		}
	}
	if !rep.ErgodicAnalysis.IsReversible || rep.ErgodicAnalysis.KemenyConstant <= 1.0 {
		t.Fatalf("expected reversible chain with Kemeny constant > 1, got rev=%v kemeny=%.4f",
			rep.ErgodicAnalysis.IsReversible, rep.ErgodicAnalysis.KemenyConstant)
	}
	if rep.CFTPBeaconSample.TotalVariationErr > 0.08 {
		t.Fatalf("expected CFTP empirical TV error <= 0.08, got %.4f", rep.CFTPBeaconSample.TotalVariationErr)
	}
	if math.Abs(rep.GossipBridgeReport.KemenyConstant-rep.ErgodicAnalysis.KemenyConstant) > 1e-4 {
		t.Fatalf("expected gossip bridge Kemeny constant to match ergodic analysis")
	}
	if !rep.WAFAnomalyVerdict.IsAnomalous || rep.ExploitNCD.NCD < 0.70 {
		t.Fatalf("expected polymorphic exploit flagged anomalous by Kolmogorov NCD, got ncd=%.4f verdict=%+v",
			rep.ExploitNCD.NCD, rep.WAFAnomalyVerdict)
	}
	if !rep.RelayBlossomPairing.IsPerfect || rep.RelayBlossomPairing.Cardinality != 3 {
		t.Fatalf("expected perfect Blossom relay pairing of 3 pairs, got %+v", rep.RelayBlossomPairing)
	}
}

func TestPlanetaryGossipHTTP(t *testing.T) {
	r := BuildRouter()

	req := httptest.NewRequest(http.MethodGet, "/api/v1/planetary-gossip/audit", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 OK from JSON endpoint, got %d", w.Code)
	}
	var rep PlanetaryGossipAuditReport
	if err := json.Unmarshal(w.Body.Bytes(), &rep); err != nil {
		t.Fatalf("failed to decode JSON: %v", err)
	}
	if rep.Status != "ERGODIC_KEMENY_MIXING_AND_NCD_WAF_VERIFIED" {
		t.Fatalf("unexpected status: %s", rep.Status)
	}

	reqHTML := httptest.NewRequest(http.MethodGet, "/", nil)
	wHTML := httptest.NewRecorder()
	r.ServeHTTP(wHTML, reqHTML)
	if wHTML.Code != http.StatusOK {
		t.Fatalf("expected 200 OK from HTML dashboard, got %d", wHTML.Code)
	}
	body := wHTML.Body.String()
	if !strings.Contains(body, "Sovereign Planetary Gossip Mesh") || !strings.Contains(body, "SOVEREIGN-PLANETARY-GOSSIP-MESH-2026") {
		t.Fatalf("HTML dashboard missing expected content")
	}
}
