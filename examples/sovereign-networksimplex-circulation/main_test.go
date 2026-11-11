package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBuildNetworkSimplexStudioReport(t *testing.T) {
	rep, err := BuildNetworkSimplexStudioReport()
	if err != nil {
		t.Fatalf("BuildNetworkSimplexStudioReport failed: %v", err)
	}
	if rep.FlagshipNumber != 139 || rep.PrimitivesCount != 7 {
		t.Fatalf("expected flagship 139 with 7 primitives, got #%d (%d)", rep.FlagshipNumber, rep.PrimitivesCount)
	}
	if !rep.GlobalSupplyChainSimplex.FlowConservationVerified ||
		!rep.GlobalSupplyChainSimplex.SpanningTreeBasisVerified ||
		!rep.GlobalSupplyChainSimplex.ComplementarySlacknessVerified ||
		!rep.GlobalSupplyChainSimplex.StrongDualityZeroGapVerified {
		t.Fatalf("expected Global Supply Chain Network Simplex strong duality & basis verifiers true")
	}
	if rep.NegativeCycleArbitrage.PrimalMinCost >= 0 || !rep.NegativeCycleArbitrage.StrongDualityZeroGapVerified {
		t.Fatalf("expected negative-cycle arbitrage circulation strictly negative optimal cost")
	}
	if !rep.MinCostFlowCompanionMatch {
		t.Fatalf("expected mincostflow.SolveNetworkSimplexCirculation companion parity")
	}
	if !rep.A11yAudit.Passed || !strings.Contains(rep.ImportMapCSPHash, "sha256-") ||
		!strings.Contains(rep.SplitPaneHTML, `role="separator"`) || !strings.Contains(rep.VectorFieldSVG, "<svg") {
		t.Fatalf("expected Exobase v1.0 & Thermosphere v0.9 A11y/CSP/SVG verification")
	}
}

func TestNetworkSimplexHTTPServer(t *testing.T) {
	h, err := NewNetworkSimplexRouter()
	if err != nil {
		t.Fatalf("NewNetworkSimplexRouter failed: %v", err)
	}
	srv := httptest.NewServer(h)
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/")
	if err != nil {
		t.Fatalf("GET / failed: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET / status = %d", resp.StatusCode)
	}

	apiResp, err := http.Get(srv.URL + "/api/networksimplex-circulation")
	if err != nil {
		t.Fatalf("GET /api/networksimplex-circulation failed: %v", err)
	}
	defer apiResp.Body.Close()
	var decoded NetworkSimplexStudioReport
	if err := json.NewDecoder(apiResp.Body).Decode(&decoded); err != nil {
		t.Fatalf("decode JSON failed: %v", err)
	}
	if decoded.FlagshipNumber != 139 || !decoded.MinCostFlowCompanionMatch {
		t.Fatalf("unexpected decoded payload: #%d match=%v", decoded.FlagshipNumber, decoded.MinCostFlowCompanionMatch)
	}
}
