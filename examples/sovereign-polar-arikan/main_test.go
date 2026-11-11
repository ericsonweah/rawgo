package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBuildPolarArikanReport(t *testing.T) {
	rep, err := BuildPolarArikanReport()
	if err != nil {
		t.Fatalf("BuildPolarArikanReport failed: %v", err)
	}
	if rep.FlagshipNumber != 132 || rep.PrimitivesCount != 7 {
		t.Fatalf("expected flagship 132 with 7 primitives, got #%d (%d)", rep.FlagshipNumber, rep.PrimitivesCount)
	}
	if !rep.Polar5GControlCASCL.CASCLDecodedOK ||
		!rep.Polar5GControlCASCL.PolarizationConservationVerified ||
		!rep.Polar5GControlCASCL.GeneratorInvolutionVerified ||
		!rep.Polar5GControlCASCL.PathMetricExactLikelihoodVerified ||
		!rep.Polar5GControlCASCL.MatchesMaximumLikelihoodVerified {
		t.Fatalf("expected all Arikan Polar & Tal-Vardy CA-SCL verifiers true")
	}
	if !rep.ErasureCompanionMatch {
		t.Fatalf("expected erasure.DecodePolarSuccessiveCancellationList companion parity")
	}
	if !rep.A11yAudit.Passed || !strings.Contains(rep.ImportMapCSPHash, "sha256-") ||
		!strings.Contains(rep.SplitPaneHTML, `role="separator"`) || !strings.Contains(rep.VectorFieldSVG, "<svg") {
		t.Fatalf("expected Exobase v1.0 & Thermosphere v0.9 A11y/CSP/SVG verification")
	}
}

func TestPolarArikanHTTPServer(t *testing.T) {
	h, err := NewPolarArikanRouter()
	if err != nil {
		t.Fatalf("NewPolarArikanRouter failed: %v", err)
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

	apiResp, err := http.Get(srv.URL + "/api/polar-arikan")
	if err != nil {
		t.Fatalf("GET /api/polar-arikan failed: %v", err)
	}
	defer apiResp.Body.Close()
	var decoded PolarArikanReport
	if err := json.NewDecoder(apiResp.Body).Decode(&decoded); err != nil {
		t.Fatalf("decode JSON failed: %v", err)
	}
	if decoded.FlagshipNumber != 132 || !decoded.ErasureCompanionMatch {
		t.Fatalf("unexpected decoded payload: #%d match=%v", decoded.FlagshipNumber, decoded.ErasureCompanionMatch)
	}
}
