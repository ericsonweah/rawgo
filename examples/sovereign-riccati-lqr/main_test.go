package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBuildRiccatiLQRReport(t *testing.T) {
	rep, err := BuildRiccatiLQRReport()
	if err != nil {
		t.Fatalf("BuildRiccatiLQRReport failed: %v", err)
	}
	if rep.FlagshipNumber != 112 || rep.PrimitivesCount != 7 {
		t.Fatalf("expected FlagshipNumber=112 and PrimitivesCount=7, got %d / %d", rep.FlagshipNumber, rep.PrimitivesCount)
	}
	if !rep.InvertedPendulumCARE.SymmetricPSDVerified ||
		!rep.InvertedPendulumCARE.RiccatiResidualVerified ||
		!rep.InvertedPendulumCARE.ClosedLoopStabilityVerified ||
		!rep.InvertedPendulumCARE.BellmanCostIdentityVerified {
		t.Fatalf("expected all Inverted Pendulum CARE certificates true: %+v", rep.InvertedPendulumCARE)
	}
	if !rep.UnstableAircraftDARE.SymmetricPSDVerified ||
		!rep.UnstableAircraftDARE.RiccatiResidualVerified ||
		!rep.UnstableAircraftDARE.ClosedLoopStabilityVerified ||
		!rep.UnstableAircraftDARE.BellmanCostIdentityVerified {
		t.Fatalf("expected all Unstable Aircraft DARE certificates true: %+v", rep.UnstableAircraftDARE)
	}
	if !rep.ControlCompanionMatch {
		t.Fatalf("expected Control CARE companion parity match")
	}
	if rep.ClosedLoopRK45.StepsAccepted <= 0 || rep.StateEstimateRTS.VarianceReductionPc <= 0 {
		t.Fatalf("expected DOPRI5 accepted steps and positive RTS variance reduction")
	}
	if !rep.HistoryCanUndo || !rep.HistoryCanRedo || rep.HistoryActiveIndex == "" {
		t.Fatalf("expected Exosphere undo/redo active index 1, got idx=%q undo=%v redo=%v", rep.HistoryActiveIndex, rep.HistoryCanUndo, rep.HistoryCanRedo)
	}
	if !strings.Contains(rep.ShortcutAttr, "Alt+R") || !strings.Contains(rep.HeatmapSVG, "<svg") || !strings.Contains(rep.SplitPaneHTML, `role="separator"`) {
		t.Fatalf("expected Thermosphere v0.9 ShortcutAttr, HeatmapSVG, and SplitPaneHTML")
	}
	if !rep.A11yAudit.Passed || !strings.Contains(rep.ImportMapCSPHash, "sha256-") {
		t.Fatalf("expected WCAG AA a11y pass and sha256 CSP hash, got a11y=%+v hash=%q", rep.A11yAudit, rep.ImportMapCSPHash)
	}
}

func TestRiccatiLQRHTTPServer(t *testing.T) {
	h, err := NewRiccatiLQRRouter()
	if err != nil {
		t.Fatalf("NewRiccatiLQRRouter failed: %v", err)
	}
	srv := httptest.NewServer(h)
	defer srv.Close()

	res, err := http.Get(srv.URL + "/")
	if err != nil {
		t.Fatalf("GET / failed: %v", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK on /, got %d", res.StatusCode)
	}

	apiRes, err := http.Get(srv.URL + "/api/riccati-lqr")
	if err != nil {
		t.Fatalf("GET /api/riccati-lqr failed: %v", err)
	}
	defer apiRes.Body.Close()
	if apiRes.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK on /api/riccati-lqr, got %d", apiRes.StatusCode)
	}
	var decoded RiccatiLQRReport
	if err := json.NewDecoder(apiRes.Body).Decode(&decoded); err != nil {
		t.Fatalf("json decode failed: %v", err)
	}
	if !decoded.InvertedPendulumCARE.ClosedLoopStabilityVerified || !decoded.UnstableAircraftDARE.ClosedLoopStabilityVerified {
		t.Fatalf("unexpected decoded report: %+v", decoded)
	}
}
