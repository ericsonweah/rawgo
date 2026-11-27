package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBuildRK45AstrodynamicsReport(t *testing.T) {
	rep, err := BuildRK45AstrodynamicsReport()
	if err != nil {
		t.Fatalf("BuildRK45AstrodynamicsReport failed: %v", err)
	}
	if rep.Platform != "sovereign-rk45-astrodynamics" || rep.FlagshipNumber != 94 || rep.PrimitivesCount != 7 {
		t.Fatalf("unexpected flagship metadata: %+v", rep)
	}
	if !rep.DormandPrinceOrbit.ButcherTableauOrder5Verified || !rep.DormandPrinceOrbit.FSALPropertyVerified || !rep.DormandPrinceOrbit.LocalTruncationBoundVerified || !rep.DormandPrinceOrbit.DenseHermiteC1ContinuityVerified || !rep.DormandPrinceOrbit.AnalyticalOrInvariantVerified {
		t.Fatalf("expected DOPRI5(4) Butcher/FSAL/LTE/Dense-C1/Analytical certificates: %+v", rep.DormandPrinceOrbit)
	}
	if rep.DormandPrinceOrbit.AnalyticalReferenceError > 1e-9 || rep.DormandPrinceOrbit.FSALSavingsCount <= 0 {
		t.Fatalf("expected tight DOPRI5 accuracy <= 1e-9 and positive FSAL savings, got err=%e fsal=%d",
			rep.DormandPrinceOrbit.AnalyticalReferenceError, rep.DormandPrinceOrbit.FSALSavingsCount)
	}
	if !rep.ODEDOPRI5Bridge.FSALPropertyVerified || !rep.ODEDOPRI5Bridge.DenseHermiteC1ContinuityVerified {
		t.Fatalf("ODE DOPRI5 companion bridge failed: %+v", rep.ODEDOPRI5Bridge)
	}
	if rep.RangeTelemetryRTSSmooth.VarianceReductionPc <= 0 || !rep.PlasmaLinkEikonalFMM.CausalityMonotonicityVerified || !rep.PlasmaLinkEikonalFMM.GeodesicMonotoneDescentVerified {
		t.Fatalf("RTS smoother / Eikonal FMM verification failed")
	}
	if rep.HistoryActiveController != "DOPRI54_FSAL_PI_QUARTIC" || !rep.HistoryCanUndo || !rep.HistoryCanRedo {
		t.Fatalf("unexpected LiveHistory state: %s", rep.HistoryActiveController)
	}
	if rep.DataGridView.TotalAll != 4 || !strings.Contains(rep.SparklineSVG, "<svg") || !rep.A11yAudit.Passed || !strings.Contains(rep.CSPImportMapHash, "sha256-") {
		t.Fatalf("expected Exosphere/Stratosphere UI & A11y checks to pass")
	}
	if !strings.Contains(rep.HeatmapSVG, `role="img"`) || !strings.Contains(rep.SplitPaneHTML, `role="separator"`) || !strings.Contains(rep.ShortcutAttr, `aria-keyshortcuts="Alt+O"`) {
		t.Fatalf("expected Thermosphere v0.9 heatmap, split pane, and shortcut attributes")
	}
}

func TestRK45AstrodynamicsHTTPServer(t *testing.T) {
	srv := NewServer()

	reqHealth := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	recHealth := httptest.NewRecorder()
	srv.ServeHTTP(recHealth, reqHealth)
	if recHealth.Code != http.StatusOK || !strings.Contains(recHealth.Body.String(), "sovereign-rk45-astrodynamics") {
		t.Fatalf("healthz failed: code=%d body=%s", recHealth.Code, recHealth.Body.String())
	}

	reqDash := httptest.NewRequest(http.MethodGet, "/", nil)
	recDash := httptest.NewRecorder()
	srv.ServeHTTP(recDash, reqDash)
	if recDash.Code != http.StatusOK || !strings.Contains(recDash.Body.String(), "<svg") {
		t.Fatalf("unexpected dashboard response (%d): %s", recDash.Code, recDash.Body.String())
	}

	reqAPI := httptest.NewRequest(http.MethodGet, "/api/rk45/audit", nil)
	recAPI := httptest.NewRecorder()
	srv.ServeHTTP(recAPI, reqAPI)
	if recAPI.Code != http.StatusOK {
		t.Fatalf("expected 200 from /api/rk45/audit, got %d", recAPI.Code)
	}
	var payload RK45AstrodynamicsReport
	if err := json.Unmarshal(recAPI.Body.Bytes(), &payload); err != nil {
		t.Fatalf("failed to decode JSON audit payload: %v", err)
	}
	if payload.Status != "RK45_DOPRI5_FSAL_DENSE_KALMANSMOOTH_EIKONAL_EXOSPHERE_VERIFIED" {
		t.Fatalf("unexpected JSON audit status: %s", payload.Status)
	}
}
