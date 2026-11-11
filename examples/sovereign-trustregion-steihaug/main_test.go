package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBuildTrustRegionMilestoneReport(t *testing.T) {
	rep, err := BuildTrustRegionMilestoneReport()
	if err != nil {
		t.Fatalf("BuildTrustRegionMilestoneReport failed: %v", err)
	}
	if rep.FlagshipNumber != 140 || rep.PrimitivesCount != 7 || rep.Milestone != "140_SOVEREIGN_FLAGSHIP_APPLICATIONS_MILESTONE" {
		t.Fatalf("expected 140-Flagship Milestone with 7 primitives, got #%d (%d) %q", rep.FlagshipNumber, rep.PrimitivesCount, rep.Milestone)
	}
	if rep.SaddleQuarticEscape.NegativeCurvatureEscapes < 1 ||
		!rep.SaddleQuarticEscape.TrustRegionBoundVerified ||
		!rep.SaddleQuarticEscape.FirstOrderStationaryVerified ||
		!rep.SaddleQuarticEscape.SecondOrderCurvatureVerified {
		t.Fatalf("expected Steihaug-Toint strict-saddle escape and second-order curvature verifiers true")
	}
	if !rep.ChainedRosenbrockTRNCG.FirstOrderStationaryVerified || !rep.HimmelblauPowellDogleg.SecondOrderCurvatureVerified {
		t.Fatalf("expected Hessian-free Rosenbrock and Powell Dogleg Himmelblau convergence")
	}
	if !rep.OptCompanionMatch {
		t.Fatalf("expected opt.MinimizeSteihaugTrustRegion companion parity")
	}
	if !rep.A11yAudit.Passed || !strings.Contains(rep.ImportMapCSPHash, "sha256-") ||
		!strings.Contains(rep.SplitPaneHTML, `role="separator"`) || !strings.Contains(rep.VectorFieldSVG, "<svg") {
		t.Fatalf("expected Exobase v1.0 & Thermosphere v0.9 A11y/CSP/SVG verification")
	}
}

func TestTrustRegionMilestoneHTTPServer(t *testing.T) {
	h, err := NewTrustRegionMilestoneRouter()
	if err != nil {
		t.Fatalf("NewTrustRegionMilestoneRouter failed: %v", err)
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

	apiResp, err := http.Get(srv.URL + "/api/trustregion-steihaug")
	if err != nil {
		t.Fatalf("GET /api/trustregion-steihaug failed: %v", err)
	}
	defer apiResp.Body.Close()
	var decoded TrustRegionMilestoneReport
	if err := json.NewDecoder(apiResp.Body).Decode(&decoded); err != nil {
		t.Fatalf("decode JSON failed: %v", err)
	}
	if decoded.FlagshipNumber != 140 || !decoded.OptCompanionMatch {
		t.Fatalf("unexpected decoded payload: #%d match=%v", decoded.FlagshipNumber, decoded.OptCompanionMatch)
	}
}
