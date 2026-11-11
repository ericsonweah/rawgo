package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBuildLanczosKrylovReport(t *testing.T) {
	rep, err := BuildLanczosKrylovReport()
	if err != nil {
		t.Fatalf("BuildLanczosKrylovReport failed: %v", err)
	}
	if rep.Platform != "sovereign-lanczos-krylov" || rep.FlagshipNumber != 104 || rep.PrimitivesCount != 7 {
		t.Fatalf("unexpected flagship metadata: %+v", rep)
	}
	if !rep.SymmetricLanczosRitz.KrylovOrthonormalityVerified || !rep.SymmetricLanczosRitz.ThreeTermRelationVerified || !rep.SymmetricLanczosRitz.RitzResidualIdentityVerified || !rep.SymmetricLanczosRitz.SturmCountConsistencyVerified {
		t.Fatalf("Symmetric Lanczos certificates failed: %+v", rep.SymmetricLanczosRitz)
	}
	if !rep.GolubKahanBidiagonalSVD.KrylovOrthonormalityVerified || len(rep.GolubKahanBidiagonalSVD.SingularTriplets) != 3 {
		t.Fatalf("Golub-Kahan-Lanczos SVD failed: %+v", rep.GolubKahanBidiagonalSVD)
	}
	if !rep.SpectralBridgeExactMatch {
		t.Fatalf("expected spectral.ComputeLanczosExtremalRitzPairs bridge exact match")
	}
	if !rep.KoopmanDMDModes.SpectralInvariantsValid || !rep.RPCALowRankUnmixing.PrimalFeasibilityVerified || !rep.RPCALowRankUnmixing.StrongDualityCertificateVerified {
		t.Fatalf("Koopman DMD or RPCA unmixing failed")
	}
	if !strings.Contains(rep.HeatmapSVG, `role="img"`) || !strings.Contains(rep.SplitPaneHTML, `role="separator"`) || !strings.Contains(rep.ShortcutAttr, `aria-keyshortcuts="Alt+K"`) {
		t.Fatalf("expected Thermosphere v0.9 heatmap, split pane, and Alt+K shortcut attributes")
	}
	if !rep.A11yAudit.Passed || !strings.Contains(rep.CSPImportMapHash, "sha256-") {
		t.Fatalf("expected passed A11y audit and sha256 CSP hash")
	}
}

func TestLanczosKrylovHTTPServer(t *testing.T) {
	srv := NewServer()

	reqHealth := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	recHealth := httptest.NewRecorder()
	srv.ServeHTTP(recHealth, reqHealth)
	if recHealth.Code != http.StatusOK || !strings.Contains(recHealth.Body.String(), "sovereign-lanczos-krylov") {
		t.Fatalf("healthz failed: code=%d body=%s", recHealth.Code, recHealth.Body.String())
	}

	reqDash := httptest.NewRequest(http.MethodGet, "/", nil)
	recDash := httptest.NewRecorder()
	srv.ServeHTTP(recDash, reqDash)
	if recDash.Code != http.StatusOK || !strings.Contains(recDash.Body.String(), "<svg") {
		t.Fatalf("unexpected dashboard response (%d): %s", recDash.Code, recDash.Body.String())
	}

	reqAPI := httptest.NewRequest(http.MethodGet, "/api/lanczos/audit", nil)
	recAPI := httptest.NewRecorder()
	srv.ServeHTTP(recAPI, reqAPI)
	if recAPI.Code != http.StatusOK {
		t.Fatalf("expected 200 from /api/lanczos/audit, got %d", recAPI.Code)
	}
	var payload LanczosKrylovReport
	if err := json.Unmarshal(recAPI.Body.Bytes(), &payload); err != nil {
		t.Fatalf("failed to decode JSON audit payload: %v", err)
	}
	if payload.Status != "LANCZOS_GKL_SPECTRAL_DMD_RPCA_THERMOSPHERE_VERIFIED" {
		t.Fatalf("unexpected JSON audit status: %s", payload.Status)
	}
}
