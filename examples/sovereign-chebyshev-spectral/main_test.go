package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBuildChebyshevSpectralReport(t *testing.T) {
	rep, err := BuildChebyshevSpectralReport()
	if err != nil {
		t.Fatalf("BuildChebyshevSpectralReport failed: %v", err)
	}
	if rep.Platform != "sovereign-chebyshev-spectral" || rep.FlagshipNumber != 102 || rep.PrimitivesCount != 7 {
		t.Fatalf("unexpected flagship metadata: %+v", rep)
	}
	if !rep.Helmholtz1DSpectral.NullspaceZeroRowSumVerified || !rep.Helmholtz1DSpectral.QuadratureExactnessVerified ||
		!rep.Helmholtz1DSpectral.BarycentricConsistencyVerified || !rep.Helmholtz1DSpectral.SpectralExponentialDecayVerified ||
		rep.Helmholtz1DSpectral.FineDegreeErrorLInf > 1e-9 {
		t.Fatalf("expected 1D Chebyshev exponential convergence & quadrature exactness: %+v", rep.Helmholtz1DSpectral)
	}
	if !rep.SturmLiouvilleEigenmodes.SpectralExponentialDecayVerified || rep.SturmLiouvilleEigenmodes.FineDegreeErrorLInf > 1e-7 {
		t.Fatalf("expected Sturm-Liouville spectral eigenvalue accuracy: %+v", rep.SturmLiouvilleEigenmodes)
	}
	if !rep.BridgeSpectralOK || !rep.ModalHarmonicDOPRI5.ButcherTableauOrder5Verified || !rep.ModalHarmonicDOPRI5.FSALPropertyVerified || !rep.WKBWavefrontEikonal.CausalityMonotonicityVerified || !rep.WKBWavefrontEikonal.GeodesicMonotoneDescentVerified {
		t.Fatalf("companion FEM 2D / RK45 / Eikonal verification failed")
	}
	if !strings.Contains(rep.HeatmapSVG, `role="img"`) || !strings.Contains(rep.SplitPaneHTML, `role="separator"`) || !strings.Contains(rep.ShortcutAttr, `aria-keyshortcuts="Alt+C"`) {
		t.Fatalf("expected Thermosphere v0.9 heatmap, split pane, and shortcut attributes")
	}
	if !rep.A11yAudit.Passed || !strings.Contains(rep.CSPImportMapHash, "sha256-") {
		t.Fatalf("expected passed A11y audit and sha256 CSP hash")
	}
}

func TestChebyshevSpectralHTTPServer(t *testing.T) {
	srv := NewServer()

	reqHealth := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	recHealth := httptest.NewRecorder()
	srv.ServeHTTP(recHealth, reqHealth)
	if recHealth.Code != http.StatusOK || !strings.Contains(recHealth.Body.String(), "sovereign-chebyshev-spectral") {
		t.Fatalf("healthz failed: code=%d body=%s", recHealth.Code, recHealth.Body.String())
	}

	reqDash := httptest.NewRequest(http.MethodGet, "/", nil)
	recDash := httptest.NewRecorder()
	srv.ServeHTTP(recDash, reqDash)
	if recDash.Code != http.StatusOK || !strings.Contains(recDash.Body.String(), "<svg") {
		t.Fatalf("unexpected dashboard response (%d): %s", recDash.Code, recDash.Body.String())
	}

	reqAPI := httptest.NewRequest(http.MethodGet, "/api/chebyshev/audit", nil)
	recAPI := httptest.NewRecorder()
	srv.ServeHTTP(recAPI, reqAPI)
	if recAPI.Code != http.StatusOK {
		t.Fatalf("expected 200 from /api/chebyshev/audit, got %d", recAPI.Code)
	}
	var payload ChebyshevSpectralReport
	if err := json.Unmarshal(recAPI.Body.Bytes(), &payload); err != nil {
		t.Fatalf("failed to decode JSON audit payload: %v", err)
	}
	if payload.Status != "CHEBYSHEV_CGL_CLENSHAW_CURTIS_FEM2D_RK45_EIKONAL_THERMOSPHERE_VERIFIED" {
		t.Fatalf("unexpected JSON audit status: %s", payload.Status)
	}
}
