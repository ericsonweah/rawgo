package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBuildNystromKernelReport(t *testing.T) {
	rep, err := BuildNystromKernelReport()
	if err != nil {
		t.Fatalf("BuildNystromKernelReport error: %v", err)
	}
	if rep.Platform != "sovereign-nystrom-kernel" {
		t.Fatalf("unexpected platform: %s", rep.Platform)
	}
	if rep.PrimitivesCount != 6 {
		t.Fatalf("expected 6 primitives, got %d", rep.PrimitivesCount)
	}

	// 1. Nyström RBF KRR, Leverage Scores & Exact Hat-Matrix LOOCV Shortcut
	if !rep.RBFNystromKRR.LeverageSumMatchesEffDim || !rep.RBFNystromKRR.LOOCVShortcutIdentityVerified {
		t.Fatalf("expected verified leverage sum and LOOCV shortcut identity, got %+v", rep.RBFNystromKRR)
	}
	if rep.RBFNystromKRR.RelativeFrobeniusError > 0.05 || rep.RBFNystromKRR.TrainRMSE > 0.05 {
		t.Fatalf("expected low Frobenius error and train RMSE, got frob=%f rmse=%f", rep.RBFNystromKRR.RelativeFrobeniusError, rep.RBFNystromKRR.TrainRMSE)
	}

	// 2. Nyström Matérn-3/2 KRR
	if !rep.Matern32NystromKRR.LeverageSumMatchesEffDim || !rep.Matern32NystromKRR.LOOCVShortcutIdentityVerified {
		t.Fatalf("expected verified Matern32 leverage sum and LOOCV identity, got %+v", rep.Matern32NystromKRR)
	}

	// 3. Search Document Reranker Bridge & GP BayesOpt
	if !rep.SearchDocumentReranker.LeverageSumMatchesEffDim || rep.SearchDocumentReranker.TopDocumentIndex != 5 {
		t.Fatalf("expected top document index 5 and leverage sum identity, got %+v", rep.SearchDocumentReranker)
	}
	if len(rep.HyperparamBayesOptGP.BestEIPoint) != 2 {
		t.Fatalf("expected 2D GP BayesOpt recommendation, got %+v", rep.HyperparamBayesOptGP)
	}

	// 4. Exosphere v0.8 & Stratosphere v0.7
	if rep.HistoryActiveKernel != "MATERN32_9LANDMARKS" || !rep.HistoryCanUndo || !rep.HistoryCanRedo {
		t.Fatalf("unexpected LiveHistory state: kernel=%s undo=%v redo=%v", rep.HistoryActiveKernel, rep.HistoryCanUndo, rep.HistoryCanRedo)
	}
	if !strings.Contains(rep.ViewTransitionAttr, "nystrom-leverage-spectrum-canvas") {
		t.Fatalf("missing view transition attr: %s", rep.ViewTransitionAttr)
	}
	if !strings.Contains(rep.IntersectAttr, "sample_next_ridge_leverage_landmarks") {
		t.Fatalf("missing intersect attr: %s", rep.IntersectAttr)
	}
	if rep.DataGridView.TotalAll != 4 || !strings.Contains(rep.SparklineSVG, "<svg") {
		t.Fatalf("expected 4 datagrid rows and valid SVG sparkline")
	}
	if !rep.A11yAudit.Passed || !strings.Contains(rep.CSPImportMapHash, "sha256-") {
		t.Fatalf("expected passed A11y audit and sha256 CSP hash")
	}
}

func TestNystromKernelHTTPServer(t *testing.T) {
	srv := NewServer()

	reqHealth := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	recHealth := httptest.NewRecorder()
	srv.ServeHTTP(recHealth, reqHealth)
	if recHealth.Code != http.StatusOK || !strings.Contains(recHealth.Body.String(), "sovereign-nystrom-kernel") {
		t.Fatalf("healthz failed: code=%d body=%s", recHealth.Code, recHealth.Body.String())
	}

	reqAudit := httptest.NewRequest(http.MethodGet, "/api/nystrom-kernel/audit", nil)
	recAudit := httptest.NewRecorder()
	srv.ServeHTTP(recAudit, reqAudit)
	if recAudit.Code != http.StatusOK {
		t.Fatalf("audit endpoint failed: code=%d", recAudit.Code)
	}
	var rep NystromKernelReport
	if err := json.Unmarshal(recAudit.Body.Bytes(), &rep); err != nil {
		t.Fatalf("failed to decode JSON audit report: %v", err)
	}
	if rep.Status != "NYSTROM_LEVERAGE_LOOCV_SEARCH_GP_EXOSPHERE_VERIFIED" {
		t.Fatalf("unexpected status: %s", rep.Status)
	}

	reqIndex := httptest.NewRequest(http.MethodGet, "/", nil)
	recIndex := httptest.NewRecorder()
	srv.ServeHTTP(recIndex, reqIndex)
	if recIndex.Code != http.StatusOK || !strings.Contains(recIndex.Body.String(), "<svg") {
		t.Fatalf("index HTML failed: code=%d", recIndex.Code)
	}
}
