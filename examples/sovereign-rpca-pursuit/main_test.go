package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBuildRPCAPursuitReport(t *testing.T) {
	rep, err := BuildRPCAPursuitReport()
	if err != nil {
		t.Fatalf("BuildRPCAPursuitReport failed: %v", err)
	}
	if rep.Platform != "sovereign-rpca-pursuit" || rep.FlagshipNumber != 92 || rep.PrimitivesCount != 7 {
		t.Fatalf("unexpected flagship metadata: %+v", rep)
	}
	if rep.PrincipalCompPursuit.RecoveredRank != 1 || rep.PrincipalCompPursuit.SparseSupportSize != 4 {
		t.Fatalf("expected rank-1 L and 4-outlier S recovery, got rank=%d support=%d",
			rep.PrincipalCompPursuit.RecoveredRank, rep.PrincipalCompPursuit.SparseSupportSize)
	}
	if !rep.PrincipalCompPursuit.PrimalFeasibilityVerified || !rep.PrincipalCompPursuit.SVTProximalOptimalityVerified || !rep.PrincipalCompPursuit.KKTSubdifferentialVerified || !rep.PrincipalCompPursuit.StrongDualityCertificateVerified {
		t.Fatalf("expected RPCA PCP primal/SVT/KKT/strong-duality certificates: %+v", rep.PrincipalCompPursuit)
	}
	if rep.TensorRPCABridge.RecoveredRank != 1 || !rep.TensorRPCABridge.StrongDualityCertificateVerified {
		t.Fatalf("tensor RPCA bridge failed: %+v", rep.TensorRPCABridge)
	}
	if !rep.ForegroundTVDenoising.SubdifferentialKKTVerified || !rep.BackgroundKoopmanDMD.SpectralInvariantsValid {
		t.Fatalf("expected ADMM TV KKT stationarity and Koopman DMD spectral invariants")
	}
	if !strings.Contains(rep.HeatmapSVG, `role="img"`) || !strings.Contains(rep.SplitPaneHTML, `role="separator"`) || !strings.Contains(rep.ShortcutAttr, `aria-keyshortcuts="Alt+R"`) {
		t.Fatalf("expected Thermosphere v0.9 heatmap, split pane, and shortcut attributes")
	}
	if rep.HistoryActiveSplitting != "IALM_JACOBI_SVT_1_SQRTN" || !rep.HistoryCanUndo || !rep.HistoryCanRedo {
		t.Fatalf("unexpected LiveHistory state: %s", rep.HistoryActiveSplitting)
	}
	if rep.DataGridView.TotalAll != 4 || !strings.Contains(rep.SparklineSVG, "<svg") || !rep.A11yAudit.Passed || !strings.Contains(rep.CSPImportMapHash, "sha256-") {
		t.Fatalf("expected Exosphere/Stratosphere UI & A11y checks to pass")
	}
}

func TestRPCAPursuitHTTPServer(t *testing.T) {
	srv := NewServer()

	reqHealth := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	recHealth := httptest.NewRecorder()
	srv.ServeHTTP(recHealth, reqHealth)
	if recHealth.Code != http.StatusOK || !strings.Contains(recHealth.Body.String(), "sovereign-rpca-pursuit") {
		t.Fatalf("healthz failed: code=%d body=%s", recHealth.Code, recHealth.Body.String())
	}

	reqDash := httptest.NewRequest(http.MethodGet, "/", nil)
	recDash := httptest.NewRecorder()
	srv.ServeHTTP(recDash, reqDash)
	if recDash.Code != http.StatusOK || !strings.Contains(recDash.Body.String(), "<svg") {
		t.Fatalf("unexpected dashboard response (%d): %s", recDash.Code, recDash.Body.String())
	}

	reqAPI := httptest.NewRequest(http.MethodGet, "/api/rpca/audit", nil)
	recAPI := httptest.NewRecorder()
	srv.ServeHTTP(recAPI, reqAPI)
	if recAPI.Code != http.StatusOK {
		t.Fatalf("expected 200 from /api/rpca/audit, got %d", recAPI.Code)
	}
	var payload RPCAPursuitReport
	if err := json.Unmarshal(recAPI.Body.Bytes(), &payload); err != nil {
		t.Fatalf("failed to decode JSON audit payload: %v", err)
	}
	if payload.Status != "RPCA_PCP_IALM_SVT_TENSOR_ADMM_DMD_EXOSPHERE_VERIFIED" {
		t.Fatalf("unexpected JSON audit status: %s", payload.Status)
	}
}
