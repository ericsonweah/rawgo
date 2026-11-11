package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBuildLyndonNecklaceStudioReport(t *testing.T) {
	rep, err := BuildLyndonNecklaceStudioReport()
	if err != nil {
		t.Fatalf("BuildLyndonNecklaceStudioReport failed: %v", err)
	}
	if rep.FlagshipNumber != 141 || rep.PrimitivesCount != 7 {
		t.Fatalf("expected flagship 141 with 7 primitives, got #%d (%d)", rep.FlagshipNumber, rep.PrimitivesCount)
	}
	if !rep.PlasmidDeBruijnAnalysis.ChenFoxLyndonUniqueVerified ||
		!rep.PlasmidDeBruijnAnalysis.BoothDuvalRotationVerified ||
		!rep.PlasmidDeBruijnAnalysis.ZArrayExactLCPVerified ||
		!rep.PlasmidDeBruijnAnalysis.PatternMatchesExactVerified {
		t.Fatalf("expected Lyndon CFL, Booth/Duval rotation, and Z-array verifiers true")
	}
	if !rep.AutomataCompanionMatch {
		t.Fatalf("expected automata.FactorizeLyndonAndNecklace companion parity")
	}
	if !rep.A11yAudit.Passed || !strings.Contains(rep.ImportMapCSPHash, "sha256-") ||
		!strings.Contains(rep.SplitPaneHTML, `role="separator"`) || !strings.Contains(rep.VectorFieldSVG, "<svg") {
		t.Fatalf("expected Exobase v1.0 & Thermosphere v0.9 A11y/CSP/SVG verification")
	}
}

func TestLyndonNecklaceHTTPServer(t *testing.T) {
	h, err := NewLyndonNecklaceRouter()
	if err != nil {
		t.Fatalf("NewLyndonNecklaceRouter failed: %v", err)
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

	apiResp, err := http.Get(srv.URL + "/api/lyndon-necklace")
	if err != nil {
		t.Fatalf("GET /api/lyndon-necklace failed: %v", err)
	}
	defer apiResp.Body.Close()
	var decoded LyndonNecklaceStudioReport
	if err := json.NewDecoder(apiResp.Body).Decode(&decoded); err != nil {
		t.Fatalf("decode JSON failed: %v", err)
	}
	if decoded.FlagshipNumber != 141 || !decoded.AutomataCompanionMatch {
		t.Fatalf("unexpected decoded payload: #%d match=%v", decoded.FlagshipNumber, decoded.AutomataCompanionMatch)
	}
}
