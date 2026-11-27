package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBuildBuchiLTLReport(t *testing.T) {
	rep, err := BuildBuchiLTLReport()
	if err != nil {
		t.Fatalf("BuildBuchiLTLReport failed: %v", err)
	}
	if rep.FlagshipNumber != 117 || rep.PrimitivesCount != 7 {
		t.Fatalf("expected FlagshipNumber=117 and PrimitivesCount=7, got %d / %d", rep.FlagshipNumber, rep.PrimitivesCount)
	}
	if !rep.PetersonMutexLTL.AllSpecsHold || !rep.PetersonMutexLTL.AllCounterexamplesLassoChecked {
		t.Fatalf("expected all Peterson LTL specs to hold: %+v", rep.PetersonMutexLTL)
	}
	if rep.UnfairLassoCounterex.AllSpecsHold || !rep.UnfairLassoCounterex.AllCounterexamplesLassoChecked || len(rep.UnfairLassoCounterex.Results[0].CounterexampleCycle) == 0 {
		t.Fatalf("expected unfair starvation model to produce verified omega-lasso counterexample: %+v", rep.UnfairLassoCounterex)
	}
	if !rep.KripkeCompanionMatch {
		t.Fatalf("expected Kripke LTL-Buchi companion parity match")
	}
	if rep.MutexInvariantCDCL.Satisfiable {
		t.Fatalf("expected CDCL mutual-exclusion violation formula to be UNSAT")
	}
	if !rep.HistoryCanUndo || !rep.HistoryCanRedo || rep.HistoryActiveIndex == "" {
		t.Fatalf("expected Exosphere undo/redo active index 1, got idx=%q undo=%v redo=%v", rep.HistoryActiveIndex, rep.HistoryCanUndo, rep.HistoryCanRedo)
	}
	if !strings.Contains(rep.ShortcutAttr, "Alt+B") || !strings.Contains(rep.HeatmapSVG, "<svg") || !strings.Contains(rep.SplitPaneHTML, `role="separator"`) {
		t.Fatalf("expected Thermosphere v0.9 ShortcutAttr, HeatmapSVG, and SplitPaneHTML")
	}
	if !rep.A11yAudit.Passed || !strings.Contains(rep.ImportMapCSPHash, "sha256-") {
		t.Fatalf("expected WCAG AA a11y pass and sha256 CSP hash, got a11y=%+v hash=%q", rep.A11yAudit, rep.ImportMapCSPHash)
	}
}

func TestBuchiLTLHTTPServer(t *testing.T) {
	h, err := NewBuchiLTLRouter()
	if err != nil {
		t.Fatalf("NewBuchiLTLRouter failed: %v", err)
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

	apiRes, err := http.Get(srv.URL + "/api/buchi-ltl")
	if err != nil {
		t.Fatalf("GET /api/buchi-ltl failed: %v", err)
	}
	defer apiRes.Body.Close()
	if apiRes.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK on /api/buchi-ltl, got %d", apiRes.StatusCode)
	}
	var decoded BuchiLTLReport
	if err := json.NewDecoder(apiRes.Body).Decode(&decoded); err != nil {
		t.Fatalf("json decode failed: %v", err)
	}
	if !decoded.PetersonMutexLTL.AllSpecsHold || !decoded.KripkeCompanionMatch {
		t.Fatalf("unexpected decoded report: %+v", decoded)
	}
}
