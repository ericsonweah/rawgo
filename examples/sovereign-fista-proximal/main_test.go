package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBuildFISTAProximalReport(t *testing.T) {
	rep, err := BuildFISTAProximalReport()
	if err != nil {
		t.Fatalf("BuildFISTAProximalReport failed: %v", err)
	}
	if rep.FlagshipNumber != 130 || rep.PrimitivesCount != 7 || rep.Milestone != "130_SOVEREIGN_FLAGSHIP_APPLICATIONS_MILESTONE" {
		t.Fatalf("expected flagship 130 milestone with 7 primitives, got #%d (%d) %q",
			rep.FlagshipNumber, rep.PrimitivesCount, rep.Milestone)
	}
	if !rep.CorrelatedLassoFISTA.QuadraticMajorantVerified ||
		!rep.CorrelatedLassoFISTA.ProximalGradientMappingVerified ||
		!rep.CorrelatedLassoFISTA.SubdifferentialKKTVerified ||
		!rep.CorrelatedLassoFISTA.AccelerationOverISTAVerified {
		t.Fatalf("expected all FISTA Correlated Lasso KKT & ISTA-speedup verifiers true")
	}
	if !rep.GroupLassoL21FISTA.SubdifferentialKKTVerified || !rep.SimplexProximalFISTA.SubdifferentialKKTVerified {
		t.Fatalf("expected Group-Lasso L2,1 and Simplex proximal FISTA KKT verifiers true")
	}
	if !rep.OptCompanionMatch {
		t.Fatalf("expected opt.SolveCompositeFISTA companion parity")
	}
	if !rep.A11yAudit.Passed || !strings.Contains(rep.ImportMapCSPHash, "sha256-") ||
		!strings.Contains(rep.SplitPaneHTML, `role="separator"`) || !strings.Contains(rep.VectorFieldSVG, "<svg") {
		t.Fatalf("expected Exobase v1.0 & Thermosphere v0.9 A11y/CSP/SVG verification")
	}
}

func TestFISTAProximalHTTPServer(t *testing.T) {
	h, err := NewFISTAProximalRouter()
	if err != nil {
		t.Fatalf("NewFISTAProximalRouter failed: %v", err)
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

	apiResp, err := http.Get(srv.URL + "/api/fista-proximal")
	if err != nil {
		t.Fatalf("GET /api/fista-proximal failed: %v", err)
	}
	defer apiResp.Body.Close()
	var decoded FISTAProximalReport
	if err := json.NewDecoder(apiResp.Body).Decode(&decoded); err != nil {
		t.Fatalf("decode JSON failed: %v", err)
	}
	if decoded.FlagshipNumber != 130 || decoded.Milestone != "130_SOVEREIGN_FLAGSHIP_APPLICATIONS_MILESTONE" || !decoded.OptCompanionMatch {
		t.Fatalf("unexpected decoded payload: #%d milestone=%q match=%v", decoded.FlagshipNumber, decoded.Milestone, decoded.OptCompanionMatch)
	}
}
