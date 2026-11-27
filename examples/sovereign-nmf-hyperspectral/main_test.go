package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBuildNMFHyperspectralReport(t *testing.T) {
	rep, err := BuildNMFHyperspectralReport()
	if err != nil {
		t.Fatalf("BuildNMFHyperspectralReport error: %v", err)
	}
	if rep.Platform != "sovereign-nmf-hyperspectral" {
		t.Fatalf("unexpected platform: %s", rep.Platform)
	}
	if rep.Milestone != "80_SOVEREIGN_FLAGSHIP_APPLICATIONS_MILESTONE" {
		t.Fatalf("unexpected milestone: %s", rep.Milestone)
	}
	if rep.PrimitivesCount != 7 {
		t.Fatalf("expected 7 primitives, got %d", rep.PrimitivesCount)
	}

	// 1. Lee-Seung Frobenius & KL NMF Certificates
	if !rep.FrobeniusEndmemberNMF.NonNegativityVerified || !rep.FrobeniusEndmemberNMF.MonotonicDescentVerified || !rep.FrobeniusEndmemberNMF.KKTComplementarySlacknessVerified {
		t.Fatalf("expected Frobenius NMF cone invariants verified, got %+v", rep.FrobeniusEndmemberNMF)
	}
	if !rep.KLDivergenceEndmemberNMF.NonNegativityVerified || !rep.KLDivergenceEndmemberNMF.MonotonicDescentVerified || !rep.KLDivergenceEndmemberNMF.KKTComplementarySlacknessVerified {
		t.Fatalf("expected KL NMF cone invariants verified, got %+v", rep.KLDivergenceEndmemberNMF)
	}

	// 2. Tensor NMF Bridge, Nyström KRR & GP BayesOpt
	if !rep.TensorSliceNMFBridge.NonNegativityVerified || !rep.TensorSliceNMFBridge.MonotonicDescentVerified || !rep.TensorSliceNMFBridge.KKTComplementarySlacknessVerified {
		t.Fatalf("expected Tensor NMF bridge invariants verified, got %+v", rep.TensorSliceNMFBridge)
	}
	if !rep.AbundanceNystromKRR.LOOCVShortcutIdentityVerified || !rep.AbundanceNystromKRR.LeverageSumMatchesEffDim {
		t.Fatalf("expected Nyström LOOCV shortcut & leverage sum verified, got %+v", rep.AbundanceNystromKRR)
	}
	if len(rep.RankHyperparamBayesOptGP.BestEIPoint) != 2 {
		t.Fatalf("expected 2D GP BayesOpt candidate, got %v", rep.RankHyperparamBayesOptGP.BestEIPoint)
	}

	// 3. Exosphere v0.8 & Stratosphere v0.7
	if rep.HistoryActiveDivergence != "KL_POISSON_IDIVERGENCE" || !rep.HistoryCanUndo || !rep.HistoryCanRedo {
		t.Fatalf("unexpected LiveHistory state: div=%s undo=%v redo=%v", rep.HistoryActiveDivergence, rep.HistoryCanUndo, rep.HistoryCanRedo)
	}
	if !strings.Contains(rep.ViewTransitionAttr, "nmf-hyperspectral-endmember-canvas") {
		t.Fatalf("missing view transition attr: %s", rep.ViewTransitionAttr)
	}
	if !strings.Contains(rep.IntersectAttr, "unmix_next_orbital_swath_tile") {
		t.Fatalf("missing intersect attr: %s", rep.IntersectAttr)
	}
	if rep.DataGridView.TotalAll != 4 || !strings.Contains(rep.SparklineSVG, "<svg") {
		t.Fatalf("expected 4 datagrid rows and valid SVG sparkline")
	}
	if !rep.A11yAudit.Passed || !strings.Contains(rep.CSPImportMapHash, "sha256-") {
		t.Fatalf("expected passed A11y audit and sha256 CSP hash")
	}
}

func TestNMFHyperspectralHTTPServer(t *testing.T) {
	srv := NewServer()

	reqHealth := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	recHealth := httptest.NewRecorder()
	srv.ServeHTTP(recHealth, reqHealth)
	if recHealth.Code != http.StatusOK || !strings.Contains(recHealth.Body.String(), "80-sovereign-flagships") {
		t.Fatalf("healthz failed: code=%d body=%s", recHealth.Code, recHealth.Body.String())
	}

	reqAudit := httptest.NewRequest(http.MethodGet, "/api/nmf-hyperspectral/audit", nil)
	recAudit := httptest.NewRecorder()
	srv.ServeHTTP(recAudit, reqAudit)
	if recAudit.Code != http.StatusOK {
		t.Fatalf("audit endpoint failed: code=%d", recAudit.Code)
	}
	var rep NMFHyperspectralReport
	if err := json.Unmarshal(recAudit.Body.Bytes(), &rep); err != nil {
		t.Fatalf("failed to decode JSON audit report: %v", err)
	}
	if rep.Status != "80TH_FLAGSHIP_NMF_FROBENIUS_KL_TENSOR_NYSTROM_GP_EXOSPHERE_VERIFIED" {
		t.Fatalf("unexpected status: %s", rep.Status)
	}

	reqIndex := httptest.NewRequest(http.MethodGet, "/", nil)
	recIndex := httptest.NewRecorder()
	srv.ServeHTTP(recIndex, reqIndex)
	if recIndex.Code != http.StatusOK || !strings.Contains(recIndex.Body.String(), "<svg") {
		t.Fatalf("index HTML failed: code=%d", recIndex.Code)
	}
}
