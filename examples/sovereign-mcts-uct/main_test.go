package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBuildMCTSUCTReport(t *testing.T) {
	rep, err := BuildMCTSUCTReport()
	if err != nil {
		t.Fatalf("BuildMCTSUCTReport failed: %v", err)
	}
	if rep.FlagshipNumber != 114 || rep.PrimitivesCount != 7 {
		t.Fatalf("expected FlagshipNumber=114 and PrimitivesCount=7, got %d / %d", rep.FlagshipNumber, rep.PrimitivesCount)
	}
	if !rep.TacticalForkUCT.VisitConservationVerified ||
		!rep.TacticalForkUCT.ValueBoundsVerified ||
		!rep.TacticalForkUCT.MinimaxOptimalMoveVerified {
		t.Fatalf("expected all TacticalFork UCT certificates true: %+v", rep.TacticalForkUCT)
	}
	if !rep.NimSpragueGrundyRAVE.VisitConservationVerified ||
		!rep.NimSpragueGrundyRAVE.MinimaxOptimalMoveVerified ||
		rep.NimSpragueGrundyRAVE.BestAction != 201 {
		t.Fatalf("expected Nim MC-RAVE optimal Grundy move 201: %+v", rep.NimSpragueGrundyRAVE)
	}
	if !rep.GameTheoryMatch {
		t.Fatalf("expected GameTheory Sprague-Grundy Nim companion match")
	}
	if !rep.StrategyKripkeCTL.AllPropertiesHold {
		t.Fatalf("expected Kripke CTL strategy properties to hold: %+v", rep.StrategyKripkeCTL)
	}
	if !rep.LegalityGuardCDCL.Satisfiable {
		t.Fatalf("expected CDCL move legality guard SAT: %+v", rep.LegalityGuardCDCL)
	}
	if !rep.HistoryCanUndo || !rep.HistoryCanRedo || rep.HistoryActiveIndex == "" {
		t.Fatalf("expected Exosphere undo/redo active index 1, got idx=%q undo=%v redo=%v", rep.HistoryActiveIndex, rep.HistoryCanUndo, rep.HistoryCanRedo)
	}
	if !strings.Contains(rep.ShortcutAttr, "Alt+M") || !strings.Contains(rep.HeatmapSVG, "<svg") || !strings.Contains(rep.SplitPaneHTML, `role="separator"`) {
		t.Fatalf("expected Thermosphere v0.9 ShortcutAttr, HeatmapSVG, and SplitPaneHTML")
	}
	if !rep.A11yAudit.Passed || !strings.Contains(rep.ImportMapCSPHash, "sha256-") {
		t.Fatalf("expected WCAG AA a11y pass and sha256 CSP hash, got a11y=%+v hash=%q", rep.A11yAudit, rep.ImportMapCSPHash)
	}
}

func TestMCTSUCTHTTPServer(t *testing.T) {
	h, err := NewMCTSUCTRouter()
	if err != nil {
		t.Fatalf("NewMCTSUCTRouter failed: %v", err)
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

	apiRes, err := http.Get(srv.URL + "/api/mcts-uct")
	if err != nil {
		t.Fatalf("GET /api/mcts-uct failed: %v", err)
	}
	defer apiRes.Body.Close()
	if apiRes.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK on /api/mcts-uct, got %d", apiRes.StatusCode)
	}
	var decoded MCTSUCTReport
	if err := json.NewDecoder(apiRes.Body).Decode(&decoded); err != nil {
		t.Fatalf("json decode failed: %v", err)
	}
	if !decoded.TacticalForkUCT.MinimaxOptimalMoveVerified || !decoded.GameTheoryMatch {
		t.Fatalf("unexpected decoded report: %+v", decoded)
	}
}
