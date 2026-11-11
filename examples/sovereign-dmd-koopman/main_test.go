package main

import (
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBuildDMDKoopmanReport(t *testing.T) {
	rep, err := BuildDMDKoopmanReport()
	if err != nil {
		t.Fatalf("BuildDMDKoopmanReport failed: %v", err)
	}
	if rep.PrimitivesCount != 7 {
		t.Fatalf("expected 7 primitives, got %d", rep.PrimitivesCount)
	}
	if !rep.ExactKoopmanDMD.SpectralInvariantsValid || rep.ExactKoopmanDMD.RelativeReconstructionL2 > 1e-6 {
		t.Fatalf("unexpected Exact DMD result: %+v", rep.ExactKoopmanDMD)
	}
	if !rep.DSPKoopmanBridge.SpectralInvariantsValid || math.Abs(rep.DSPKoopmanBridge.DominantFrequencyHz-1.5) > 0.05 {
		t.Fatalf("unexpected DSP Koopman bridge result: %+v", rep.DSPKoopmanBridge)
	}
	if !rep.ReducedKoopmanLyapunov.PositiveDefinite || !rep.ReducedKoopmanLyapunov.AsymptoticallyStable || !rep.ReducedKoopmanLyapunov.H2DualGramianIdentityValid {
		t.Fatalf("expected reduced Koopman operator to be Schur-stable with valid H2 Gramians: %+v", rep.ReducedKoopmanLyapunov)
	}
	if rep.LatticeBoltzmannChannel.MeanUx <= 0 || math.Abs(rep.LatticeBoltzmannChannel.MassDrift) > 1e-9 {
		t.Fatalf("unexpected LBM channel result: %+v", rep.LatticeBoltzmannChannel)
	}
	if !strings.Contains(rep.HeatmapSVG, `role="img"`) || !strings.Contains(rep.SplitPaneHTML, `role="separator"`) || !strings.Contains(rep.ShortcutAttr, `aria-keyshortcuts="Alt+K"`) {
		t.Fatalf("expected Thermosphere v0.9 heatmap, split pane, and shortcut attributes")
	}
	if !rep.A11yAudit.Passed {
		t.Fatalf("expected WCAG AA audit pass, got violations: %+v", rep.A11yAudit.Violations)
	}
}

func TestDMDKoopmanHTTPServer(t *testing.T) {
	srv := NewServer()

	req := httptest.NewRequest(http.MethodGet, "/api/dmd-koopman/audit", nil)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d: %s", rec.Code, rec.Body.String())
	}
	var decoded DMDKoopmanReport
	if err := json.Unmarshal(rec.Body.Bytes(), &decoded); err != nil {
		t.Fatalf("failed to decode JSON: %v", err)
	}
	if decoded.Status != "DMD_KOOPMAN_DSP_LYAPUNOV_LBM_THERMOSPHERE_V9_VERIFIED" {
		t.Fatalf("unexpected status: %s", decoded.Status)
	}

	reqRoot := httptest.NewRequest(http.MethodGet, "/", nil)
	recRoot := httptest.NewRecorder()
	srv.ServeHTTP(recRoot, reqRoot)
	if recRoot.Code != http.StatusOK || !strings.Contains(recRoot.Body.String(), "Koopman") {
		t.Fatalf("unexpected root HTML response: %d", recRoot.Code)
	}
}
