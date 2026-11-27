package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBuildYenKShortestStudioReport(t *testing.T) {
	rep, err := BuildYenKShortestStudioReport()
	if err != nil {
		t.Fatalf("BuildYenKShortestStudioReport failed: %v", err)
	}
	if rep.FlagshipNumber != 135 || rep.PrimitivesCount != 7 {
		t.Fatalf("expected flagship 135 with 7 primitives, got #%d (%d)", rep.FlagshipNumber, rep.PrimitivesCount)
	}
	if !rep.OpticalMeshKShortest.LoopFreeSimpleVerified ||
		!rep.OpticalMeshKShortest.MonotoneCostVerified ||
		!rep.OpticalMeshKShortest.SidetrackTelescopingVerified ||
		!rep.OpticalMeshKShortest.ExhaustiveOracleVerified ||
		rep.OpticalMeshKShortest.WalkStrictlyBeatsSimpleAt <= 0 {
		t.Fatalf("expected Yen simple + Eppstein walk structural & oracle verifiers true: %+v", rep.OpticalMeshKShortest)
	}
	if !rep.GraphCompanionMatch {
		t.Fatalf("expected graph.ComputeYenKShortestSimplePaths companion parity")
	}
	if !rep.A11yAudit.Passed || !strings.Contains(rep.ImportMapCSPHash, "sha256-") ||
		!strings.Contains(rep.SplitPaneHTML, `role="separator"`) || !strings.Contains(rep.VectorFieldSVG, "<svg") {
		t.Fatalf("expected Exobase v1.0 & Thermosphere v0.9 A11y/CSP/SVG verification")
	}
}

func TestYenKShortestHTTPServer(t *testing.T) {
	h, err := NewYenKShortestRouter()
	if err != nil {
		t.Fatalf("NewYenKShortestRouter failed: %v", err)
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

	apiResp, err := http.Get(srv.URL + "/api/yen-kshortest")
	if err != nil {
		t.Fatalf("GET /api/yen-kshortest failed: %v", err)
	}
	defer apiResp.Body.Close()
	var decoded YenKShortestStudioReport
	if err := json.NewDecoder(apiResp.Body).Decode(&decoded); err != nil {
		t.Fatalf("decode JSON failed: %v", err)
	}
	if decoded.FlagshipNumber != 135 || !decoded.GraphCompanionMatch {
		t.Fatalf("unexpected decoded payload: #%d match=%v", decoded.FlagshipNumber, decoded.GraphCompanionMatch)
	}
}
