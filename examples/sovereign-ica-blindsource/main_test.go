package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBuildICABlindSourceReport(t *testing.T) {
	rep, err := BuildICABlindSourceReport()
	if err != nil {
		t.Fatalf("BuildICABlindSourceReport failed: %v", err)
	}
	if rep.PrimitivesCount != 7 {
		t.Fatalf("expected 7 composed primitives, got %d", rep.PrimitivesCount)
	}
	if !rep.BiomedicalFastICA.Converged {
		t.Fatalf("expected FastICA to converge")
	}
	if rep.BiomedicalFastICA.AmariPerformanceIndex > 0.25 {
		t.Fatalf("expected low Amari separation error (< 0.25), got %.4f", rep.BiomedicalFastICA.AmariPerformanceIndex)
	}
	if !rep.DSPDualChannelBridge.UncorrelatedComponents || !rep.DSPDualChannelBridge.WhitenedCovarianceIdentity {
		t.Fatalf("expected uncorrelated components and identity whitened covariance in DSP bridge, got %+v", rep.DSPDualChannelBridge)
	}
	if len(rep.SeizurePELTChangepoints.Changepoints) != 2 {
		t.Fatalf("expected 2 PELT changepoints on 3-regime EEG envelope, got %v", rep.SeizurePELTChangepoints.Changepoints)
	}
	if rep.CardiacRTSSmoother.VarianceReductionPc <= 0 {
		t.Fatalf("expected positive RTS variance reduction percentage, got %.2f", rep.CardiacRTSSmoother.VarianceReductionPc)
	}
	if rep.HistoryActivePreset != "GAUSS_ROBUST_CONTRAST" || !rep.HistoryCanUndo || !rep.HistoryCanRedo {
		t.Fatalf("unexpected Exosphere v0.8 LiveHistory state: %q undo=%v redo=%v", rep.HistoryActivePreset, rep.HistoryCanUndo, rep.HistoryCanRedo)
	}
	if !strings.Contains(rep.ViewTransitionAttr, `data-live-vt="ica-separation-stage"`) {
		t.Fatalf("expected ViewTransitionAttrs in report, got %q", rep.ViewTransitionAttr)
	}
	if !strings.Contains(rep.IntersectAttr, `data-live-intersect="load_more_eeg_epochs"`) {
		t.Fatalf("expected IntersectAttrs in report, got %q", rep.IntersectAttr)
	}
	if !strings.Contains(rep.SparklineSVG, "<svg") {
		t.Fatalf("expected Stratosphere v0.7 Sparkline SVG")
	}
	if !rep.A11yAudit.Passed {
		t.Fatalf("expected WCAG AA audit to pass, violations: %+v", rep.A11yAudit.Violations)
	}
}

func TestICABlindSourceHTTP(t *testing.T) {
	mux := NewMux()

	req := httptest.NewRequest(http.MethodGet, "/api/ica-blindsource", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/ica-blindsource, got %d: %s", rec.Code, rec.Body.String())
	}
	var payload ICABlindSourceReport
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("failed to decode JSON response: %v", err)
	}
	if payload.Status != "BLIND_SOURCE_SEPARATION_CONVERGED" {
		t.Fatalf("unexpected status: %s", payload.Status)
	}

	reqHTML := httptest.NewRequest(http.MethodGet, "/", nil)
	recHTML := httptest.NewRecorder()
	mux.ServeHTTP(recHTML, reqHTML)
	if recHTML.Code != http.StatusOK {
		t.Fatalf("expected 200 OK from /, got %d", recHTML.Code)
	}
	if !strings.Contains(recHTML.Body.String(), "Sovereign Biomedical EEG/ECG") {
		t.Fatalf("expected dashboard HTML heading")
	}
}
