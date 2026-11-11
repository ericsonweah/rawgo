package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBuildRadauDAEReport(t *testing.T) {
	rep, err := BuildRadauDAEReport()
	if err != nil {
		t.Fatalf("BuildRadauDAEReport failed: %v", err)
	}
	if rep.FlagshipNumber != 122 || rep.PrimitivesCount != 7 {
		t.Fatalf("expected FlagshipNumber=122 and PrimitivesCount=7, got %d / %d", rep.FlagshipNumber, rep.PrimitivesCount)
	}
	if !rep.RobertsonIndex1DAE.MassMatrixSingular ||
		!rep.RobertsonIndex1DAE.TableauOrder5Verified ||
		!rep.RobertsonIndex1DAE.LStabilityAndSplitVerified ||
		!rep.RobertsonIndex1DAE.StageNewtonConvergedVerified ||
		!rep.RobertsonIndex1DAE.DAEOrAnalyticalTargetVerified {
		t.Fatalf("expected all Robertson Index-1 DAE Radau IIA certificates true: %+v", rep.RobertsonIndex1DAE)
	}
	if !rep.ProtheroRobinsonStiff.DAEOrAnalyticalTargetVerified {
		t.Fatalf("expected stiff Prothero-Robinson Radau IIA accuracy verified: %+v", rep.ProtheroRobinsonStiff)
	}
	if !rep.ODECompanionMatch {
		t.Fatalf("expected ODE Radau IIA companion parity match")
	}
	if !rep.HistoryCanUndo || !rep.HistoryCanRedo || rep.HistoryActiveIndex == "" {
		t.Fatalf("expected Exosphere undo/redo active index non-empty, got idx=%q undo=%v redo=%v", rep.HistoryActiveIndex, rep.HistoryCanUndo, rep.HistoryCanRedo)
	}
	if !strings.Contains(rep.ShortcutAttr, "Alt+I") || !strings.Contains(rep.HeatmapSVG, "<svg") || !strings.Contains(rep.SplitPaneHTML, "ResizeRadauSplit") {
		t.Fatalf("expected Thermosphere v0.9 ShortcutAttr, HeatmapSVG, and SplitPaneHTML")
	}
	if !rep.A11yAudit.Passed || !strings.Contains(rep.ImportMapCSPHash, "sha256-") {
		t.Fatalf("expected WCAG AA a11y pass and sha256 CSP hash, got a11y=%+v hash=%q", rep.A11yAudit, rep.ImportMapCSPHash)
	}
}

func TestRadauDAEHTTPServer(t *testing.T) {
	h, err := NewRadauDAERouter()
	if err != nil {
		t.Fatalf("NewRadauDAERouter failed: %v", err)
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

	apiRes, err := http.Get(srv.URL + "/api/radau-dae")
	if err != nil {
		t.Fatalf("GET /api/radau-dae failed: %v", err)
	}
	defer apiRes.Body.Close()
	if apiRes.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK on /api/radau-dae, got %d", apiRes.StatusCode)
	}
	var decoded RadauDAEReport
	if err := json.NewDecoder(apiRes.Body).Decode(&decoded); err != nil {
		t.Fatalf("json decode failed: %v", err)
	}
	if !decoded.RobertsonIndex1DAE.MassMatrixSingular || !decoded.ODECompanionMatch {
		t.Fatalf("unexpected decoded report: %+v", decoded)
	}
}
