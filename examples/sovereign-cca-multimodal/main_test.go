package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBuildCCAMultimodalReport(t *testing.T) {
	rep, err := BuildCCAMultimodalReport()
	if err != nil {
		t.Fatalf("BuildCCAMultimodalReport error: %v", err)
	}
	if rep.Platform != "sovereign-cca-multimodal" {
		t.Fatalf("unexpected platform: %s", rep.Platform)
	}
	if rep.PrimitivesCount != 7 {
		t.Fatalf("expected 7 primitives, got %d", rep.PrimitivesCount)
	}

	// 1. Hotelling CCA Invariants
	if !rep.NeuroImagingCCA.WithinViewOrthogonalVerified || !rep.NeuroImagingCCA.CrossViewCorrelationVerified {
		t.Fatalf("expected canonical variate bi-orthogonality verified, got %+v", rep.NeuroImagingCCA)
	}
	if len(rep.NeuroImagingCCA.CanonicalCorrelations) != 3 || rep.NeuroImagingCCA.CanonicalCorrelations[0] < 0.90 {
		t.Fatalf("expected strong leading canonical correlation >= 0.90, got %v", rep.NeuroImagingCCA.CanonicalCorrelations)
	}

	// 2. Analytics Multi-View CCA Bridge, FastICA & RTS Smoother
	if !rep.AnalyticsMultiViewBridge.WithinViewOrthogonalVerified || !rep.AnalyticsMultiViewBridge.CrossViewCorrelationVerified {
		t.Fatalf("expected analytics CCA bridge verified, got %+v", rep.AnalyticsMultiViewBridge)
	}
	if rep.ArtifactFastICA.AmariPerformanceIndex > 0.25 {
		t.Fatalf("expected low FastICA Amari error index, got %.4f", rep.ArtifactFastICA.AmariPerformanceIndex)
	}
	if rep.VariateRTSSmoother.VarianceReductionPc <= 0 {
		t.Fatalf("expected RTS smoother posterior variance reduction, got %+v", rep.VariateRTSSmoother)
	}

	// 3. Exosphere v0.8 & Stratosphere v0.7
	if rep.HistoryActiveAlignment != "RIDGE_CCA_1E6" || !rep.HistoryCanUndo || !rep.HistoryCanRedo {
		t.Fatalf("unexpected LiveHistory state: align=%s undo=%v redo=%v", rep.HistoryActiveAlignment, rep.HistoryCanUndo, rep.HistoryCanRedo)
	}
	if !strings.Contains(rep.ViewTransitionAttr, "cca-canonical-variates-canvas") {
		t.Fatalf("missing view transition attr: %s", rep.ViewTransitionAttr)
	}
	if !strings.Contains(rep.IntersectAttr, "project_next_multimodal_epoch") {
		t.Fatalf("missing intersect attr: %s", rep.IntersectAttr)
	}
	if rep.DataGridView.TotalAll != 4 || !strings.Contains(rep.SparklineSVG, "<svg") {
		t.Fatalf("expected 4 datagrid rows and valid SVG sparkline")
	}
	if !rep.A11yAudit.Passed || !strings.Contains(rep.CSPImportMapHash, "sha256-") {
		t.Fatalf("expected passed A11y audit and sha256 CSP hash")
	}
}

func TestCCAMultimodalHTTPServer(t *testing.T) {
	srv := NewServer()

	reqHealth := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	recHealth := httptest.NewRecorder()
	srv.ServeHTTP(recHealth, reqHealth)
	if recHealth.Code != http.StatusOK || !strings.Contains(recHealth.Body.String(), "sovereign-cca-multimodal") {
		t.Fatalf("healthz failed: code=%d body=%s", recHealth.Code, recHealth.Body.String())
	}

	reqAudit := httptest.NewRequest(http.MethodGet, "/api/cca-multimodal/audit", nil)
	recAudit := httptest.NewRecorder()
	srv.ServeHTTP(recAudit, reqAudit)
	if recAudit.Code != http.StatusOK {
		t.Fatalf("audit endpoint failed: code=%d", recAudit.Code)
	}
	var rep CCAMultimodalReport
	if err := json.Unmarshal(recAudit.Body.Bytes(), &rep); err != nil {
		t.Fatalf("failed to decode JSON audit report: %v", err)
	}
	if rep.Status != "HOTELLING_CCA_WILKS_PILLAI_FASTICA_RTS_EXOSPHERE_VERIFIED" {
		t.Fatalf("unexpected status: %s", rep.Status)
	}

	reqIndex := httptest.NewRequest(http.MethodGet, "/", nil)
	recIndex := httptest.NewRecorder()
	srv.ServeHTTP(recIndex, reqIndex)
	if recIndex.Code != http.StatusOK || !strings.Contains(recIndex.Body.String(), "<svg") {
		t.Fatalf("index HTML failed: code=%d", recIndex.Code)
	}
}
