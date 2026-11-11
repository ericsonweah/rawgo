package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBuildCMAESEvolutionStudioReport(t *testing.T) {
	rep, err := BuildCMAESEvolutionStudioReport()
	if err != nil {
		t.Fatalf("BuildCMAESEvolutionStudioReport failed: %v", err)
	}
	if rep.FlagshipNumber != 136 || rep.PrimitivesCount != 7 {
		t.Fatalf("expected flagship 136 with 7 primitives, got #%d (%d)", rep.FlagshipNumber, rep.PrimitivesCount)
	}
	if !rep.RotatedRosenbrockCMAES.CovarianceSPDVerified ||
		!rep.RotatedRosenbrockCMAES.MonotoneBestFitnessVerified ||
		!rep.RotatedEllipsoidMetric.InverseMetricAdaptedVerified ||
		rep.MultimodalRastriginIPOP.BestFitness > 1e-6 {
		t.Fatalf("expected CMA-ES SPD, inverse-metric adaptation, and Rastrigin IPOP convergence")
	}
	if !rep.OptCompanionMatch {
		t.Fatalf("expected opt.MinimizeCMAES companion parity")
	}
	if !rep.A11yAudit.Passed || !strings.Contains(rep.ImportMapCSPHash, "sha256-") ||
		!strings.Contains(rep.SplitPaneHTML, `role="separator"`) || !strings.Contains(rep.VectorFieldSVG, "<svg") {
		t.Fatalf("expected Exobase v1.0 & Thermosphere v0.9 A11y/CSP/SVG verification")
	}
}

func TestCMAESEvolutionHTTPServer(t *testing.T) {
	h, err := NewCMAESEvolutionRouter()
	if err != nil {
		t.Fatalf("NewCMAESEvolutionRouter failed: %v", err)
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

	apiResp, err := http.Get(srv.URL + "/api/cmaes-evolution")
	if err != nil {
		t.Fatalf("GET /api/cmaes-evolution failed: %v", err)
	}
	defer apiResp.Body.Close()
	var decoded CMAESEvolutionStudioReport
	if err := json.NewDecoder(apiResp.Body).Decode(&decoded); err != nil {
		t.Fatalf("decode JSON failed: %v", err)
	}
	if decoded.FlagshipNumber != 136 || !decoded.OptCompanionMatch {
		t.Fatalf("unexpected decoded payload: #%d match=%v", decoded.FlagshipNumber, decoded.OptCompanionMatch)
	}
}
