package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBuildBaumWelchRegimeReport(t *testing.T) {
	rep, err := BuildBaumWelchRegimeReport()
	if err != nil {
		t.Fatalf("BuildBaumWelchRegimeReport error: %v", err)
	}
	if rep.Platform != "sovereign-baumwelch-regime" {
		t.Fatalf("unexpected platform: %s", rep.Platform)
	}
	if rep.PrimitivesCount != 7 {
		t.Fatalf("expected 7 primitives, got %d", rep.PrimitivesCount)
	}

	// 1. Baum-Welch Forward-Backward EM + Viterbi
	if !rep.MicrostructureHMM.MonotonicAscentVerified || !rep.MicrostructureHMM.StochasticMatricesVerified {
		t.Fatalf("expected monotonic EM ascent and row-stochastic matrices, got %+v", rep.MicrostructureHMM)
	}
	if rep.MicrostructureHMM.LogLikelihoodImprovement <= 0.5 {
		t.Fatalf("expected positive log-likelihood improvement, got %.4f", rep.MicrostructureHMM.LogLikelihoodImprovement)
	}
	if len(rep.MicrostructureHMM.ViterbiPath) != 40 || rep.MicrostructureHMM.ViterbiPath[0] == rep.MicrostructureHMM.ViterbiPath[15] {
		t.Fatalf("expected Viterbi path to separate Regime A (t=0) and Regime B (t=15), got %v", rep.MicrostructureHMM.ViterbiPath)
	}

	// 2. Telemetry Baum-Welch Bridge
	if !rep.TelemetryRegimeHMM.MonotonicAscentVerified || rep.TelemetryRegimeHMM.LogLikelihoodImprovement <= 0.5 {
		t.Fatalf("expected telemetry HMM monotonic ascent and LL gain, got %+v", rep.TelemetryRegimeHMM)
	}

	// 3. PELT/BOCPD Volatility Changepoints
	if len(rep.VolatilityChangepoint.Changepoints) != 2 || rep.VolatilityChangepoint.Changepoints[0] != 10 || rep.VolatilityChangepoint.Changepoints[1] != 20 {
		t.Fatalf("expected changepoints at [10, 20], got %v", rep.VolatilityChangepoint.Changepoints)
	}

	// 4. Dempster-Shafer Belief Fusion
	if rep.RegimeBeliefFusion.QueryIntervals[0].Belief < 0.80 || rep.RegimeBeliefFusion.MaxBetP < 0.85 {
		t.Fatalf("expected high fused belief in Liquidity_Stress, got %+v", rep.RegimeBeliefFusion.QueryIntervals[0])
	}

	// 5. Exosphere v0.8 & Stratosphere v0.7
	if rep.HistoryActiveRegime != "HMM_3STATE_MICROSTRUCTURE" || !rep.HistoryCanUndo || !rep.HistoryCanRedo {
		t.Fatalf("unexpected LiveHistory state: regime=%s undo=%v redo=%v", rep.HistoryActiveRegime, rep.HistoryCanUndo, rep.HistoryCanRedo)
	}
	if !strings.Contains(rep.ViewTransitionAttr, "baumwelch-trellis-canvas") {
		t.Fatalf("missing view transition attr: %s", rep.ViewTransitionAttr)
	}
	if !strings.Contains(rep.IntersectAttr, "decode_next_viterbi_epoch") {
		t.Fatalf("missing intersect attr: %s", rep.IntersectAttr)
	}
	if rep.DataGridView.TotalAll != 4 || !strings.Contains(rep.SparklineSVG, "<svg") {
		t.Fatalf("expected 4 datagrid rows and valid SVG sparkline")
	}
	if !rep.A11yAudit.Passed || !strings.Contains(rep.CSPImportMapHash, "sha256-") {
		t.Fatalf("expected passed A11y audit and sha256 CSP hash")
	}
}

func TestBaumWelchRegimeHTTPServer(t *testing.T) {
	srv := NewServer()

	reqHealth := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	recHealth := httptest.NewRecorder()
	srv.ServeHTTP(recHealth, reqHealth)
	if recHealth.Code != http.StatusOK || !strings.Contains(recHealth.Body.String(), "sovereign-baumwelch-regime") {
		t.Fatalf("healthz failed: code=%d body=%s", recHealth.Code, recHealth.Body.String())
	}

	reqAudit := httptest.NewRequest(http.MethodGet, "/api/baumwelch-regime/audit", nil)
	recAudit := httptest.NewRecorder()
	srv.ServeHTTP(recAudit, reqAudit)
	if recAudit.Code != http.StatusOK {
		t.Fatalf("audit endpoint failed: code=%d", recAudit.Code)
	}
	var rep BaumWelchRegimeReport
	if err := json.Unmarshal(recAudit.Body.Bytes(), &rep); err != nil {
		t.Fatalf("failed to decode JSON audit report: %v", err)
	}
	if rep.Status != "BAUMWELCH_VITERBI_TELEMETRY_PELT_BELIEF_EXOSPHERE_VERIFIED" {
		t.Fatalf("unexpected status: %s", rep.Status)
	}

	reqIndex := httptest.NewRequest(http.MethodGet, "/", nil)
	recIndex := httptest.NewRecorder()
	srv.ServeHTTP(recIndex, reqIndex)
	if recIndex.Code != http.StatusOK || !strings.Contains(recIndex.Body.String(), "<svg") {
		t.Fatalf("index HTML failed: code=%d", recIndex.Code)
	}
}
