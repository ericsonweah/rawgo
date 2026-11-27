package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBuildRKCChebyshevMilestoneReport(t *testing.T) {
	rep, err := BuildRKCChebyshevMilestoneReport()
	if err != nil {
		t.Fatalf("BuildRKCChebyshevMilestoneReport failed: %v", err)
	}
	if rep.FlagshipNumber != 150 || rep.PrimitivesCount != 7 {
		t.Fatalf("expected flagship 150 with 7 primitives, got #%d (%d)", rep.FlagshipNumber, rep.PrimitivesCount)
	}
	if !rep.ChebyshevPoly24.SecondOrderConsistencyVerif ||
		!rep.ChebyshevPoly24.RealAxisDampedStableVerif ||
		!rep.ChebyshevPoly24.QuadraticStabilityScaleVerf {
		t.Fatalf("expected RKC2(24) Chebyshev polynomial order & damping verifiers true")
	}
	if !rep.Heat2DAnisotropic256.ZeroMatrixFactorizationsVerified ||
		!rep.Heat2DAnisotropic256.ChebyshevOrderAndDampingVerified ||
		!rep.Heat2DAnisotropic256.SuperEulerStepAmplificationVerified ||
		!rep.Heat2DAnisotropic256.TargetAccuracyVerified ||
		!rep.FisherKPPReactionWave.TargetAccuracyVerified ||
		!rep.ODECompanionMatch {
		t.Fatalf("expected 2D Heat, Fisher-KPP, and ode.IntegrateRKC2 companion verifiers true")
	}
	if !rep.A11yAudit.Passed || !strings.Contains(rep.ImportMapCSPHash, "sha256-") ||
		!strings.Contains(rep.SplitPaneHTML, `role="separator"`) ||
		!strings.Contains(rep.ContourSVG, `data-live-chart="contour-isoline"`) ||
		!strings.Contains(rep.TreeGridHTML, `role="treegrid"`) ||
		!strings.Contains(rep.CommandDialogHTML, `command="show-modal"`) {
		t.Fatalf("expected Magnetosphere v1.1 + Exobase v1.0 + Thermosphere v0.9 A11y/CSP/Contour/TreeGrid/Dialog verification")
	}
}

func TestRKCChebyshevHTTPServer(t *testing.T) {
	h, err := NewRKCChebyshevRouter()
	if err != nil {
		t.Fatalf("NewRKCChebyshevRouter failed: %v", err)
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

	apiResp, err := http.Get(srv.URL + "/api/rkc-chebyshev")
	if err != nil {
		t.Fatalf("GET /api/rkc-chebyshev failed: %v", err)
	}
	defer apiResp.Body.Close()
	var decoded RKCChebyshevMilestoneReport
	if err := json.NewDecoder(apiResp.Body).Decode(&decoded); err != nil {
		t.Fatalf("decode JSON failed: %v", err)
	}
	if decoded.FlagshipNumber != 150 || !decoded.ODECompanionMatch {
		t.Fatalf("unexpected decoded payload: #%d match=%v", decoded.FlagshipNumber, decoded.ODECompanionMatch)
	}
}
