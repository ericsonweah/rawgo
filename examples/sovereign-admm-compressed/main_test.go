package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBuildADMMCompressedReport(t *testing.T) {
	rep, err := BuildADMMCompressedReport()
	if err != nil {
		t.Fatalf("BuildADMMCompressedReport error: %v", err)
	}
	if rep.Platform != "sovereign-admm-compressed" {
		t.Fatalf("unexpected platform: %s", rep.Platform)
	}
	if rep.PrimitivesCount != 7 {
		t.Fatalf("expected 7 primitives, got %d", rep.PrimitivesCount)
	}

	// 1. Boyd ADMM Sparse Lasso & 1D Total-Variation Certificates
	if !rep.CompressedSensingLasso.PrimalDualResidualConverged || !rep.CompressedSensingLasso.SubdifferentialKKTVerified || rep.CompressedSensingLasso.NonZeroSupportCount != 2 {
		t.Fatalf("expected converged ADMM Lasso with 2 non-zero support and verified KKT, got %+v", rep.CompressedSensingLasso)
	}
	if !rep.TotalVariationDenoising.PrimalDualResidualConverged || !rep.TotalVariationDenoising.SubdifferentialKKTVerified || !rep.TotalVariationDenoising.SparsityOrTVRegularizationVerified {
		t.Fatalf("expected converged ADMM 1D TV denoising with verified subdifferential KKT, got %+v", rep.TotalVariationDenoising)
	}

	// 2. Opt Bridge, PELT Changepoints & RTS Smoother
	if !rep.OptLassoADMMBridge.SubdifferentialKKTVerified || rep.OptLassoADMMBridge.NonZeroSupportCount != 2 {
		t.Fatalf("expected Opt ADMM Lasso bridge verified, got %+v", rep.OptLassoADMMBridge)
	}
	if len(rep.TVDenoisedPELTRegimes.Changepoints) != 2 || rep.SmoothBaselineRTSSolve.VarianceReductionPc <= 0 {
		t.Fatalf("expected 2 PELT step changepoints and positive RTS variance reduction")
	}

	// 3. Exosphere v0.8 & Stratosphere v0.7
	if rep.HistoryActiveSplitting != "ROF_TV_EDGE_PRESERVING" || !rep.HistoryCanUndo || !rep.HistoryCanRedo {
		t.Fatalf("unexpected LiveHistory state: split=%s undo=%v redo=%v", rep.HistoryActiveSplitting, rep.HistoryCanUndo, rep.HistoryCanRedo)
	}
	if !strings.Contains(rep.ViewTransitionAttr, "admm-tv-reconstruction-canvas") {
		t.Fatalf("missing view transition attr: %s", rep.ViewTransitionAttr)
	}
	if !strings.Contains(rep.IntersectAttr, "reconstruct_next_kspace_radial_spoke") {
		t.Fatalf("missing intersect attr: %s", rep.IntersectAttr)
	}
	if rep.DataGridView.TotalAll != 4 || !strings.Contains(rep.SparklineSVG, "<svg") {
		t.Fatalf("expected 4 datagrid rows and valid SVG sparkline")
	}
	if !rep.A11yAudit.Passed || !strings.Contains(rep.CSPImportMapHash, "sha256-") {
		t.Fatalf("expected passed A11y audit and sha256 CSP hash")
	}
}

func TestADMMCompressedHTTPServer(t *testing.T) {
	srv := NewServer()

	reqHealth := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	recHealth := httptest.NewRecorder()
	srv.ServeHTTP(recHealth, reqHealth)
	if recHealth.Code != http.StatusOK || !strings.Contains(recHealth.Body.String(), "sovereign-admm-compressed") {
		t.Fatalf("healthz failed: code=%d body=%s", recHealth.Code, recHealth.Body.String())
	}

	reqAudit := httptest.NewRequest(http.MethodGet, "/api/admm-compressed/audit", nil)
	recAudit := httptest.NewRecorder()
	srv.ServeHTTP(recAudit, reqAudit)
	if recAudit.Code != http.StatusOK {
		t.Fatalf("audit endpoint failed: code=%d", recAudit.Code)
	}
	var rep ADMMCompressedReport
	if err := json.Unmarshal(recAudit.Body.Bytes(), &rep); err != nil {
		t.Fatalf("failed to decode JSON audit report: %v", err)
	}
	if rep.Status != "BOYD_ADMM_LASSO_TV_SUBDIFF_KKT_OPT_PELT_RTS_EXOSPHERE_VERIFIED" {
		t.Fatalf("unexpected status: %s", rep.Status)
	}

	reqIndex := httptest.NewRequest(http.MethodGet, "/", nil)
	recIndex := httptest.NewRecorder()
	srv.ServeHTTP(recIndex, reqIndex)
	if recIndex.Code != http.StatusOK || !strings.Contains(recIndex.Body.String(), "<svg") {
		t.Fatalf("index HTML failed: code=%d", recIndex.Code)
	}
}
