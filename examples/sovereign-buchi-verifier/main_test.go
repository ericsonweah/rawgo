package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBuildBuchiVerifierReport(t *testing.T) {
	rep, err := BuildBuchiVerifierReport()
	if err != nil {
		t.Fatalf("BuildBuchiVerifierReport failed: %v", err)
	}
	if rep.Platform != "sovereign-buchi-verifier" || rep.FlagshipNumber != 125 || rep.PrimitivesCount != 7 {
		t.Fatalf("unexpected flagship metadata: %+v", rep)
	}
	if !rep.PetersonBuchiCheck.AllSpecsHold || !rep.PetersonBuchiCheck.AllCounterexamplesLassoChecked {
		t.Fatalf("Peterson Büchi LTL check failed: %+v", rep.PetersonBuchiCheck)
	}
	if !rep.KripkeLTLCompanionMatch {
		t.Fatalf("expected kripke.CheckLTLBuchiModel companion match")
	}
	if !rep.MCTSAdversarialSearch.MinimaxOptimalMoveVerified || !rep.MCTSAdversarialSearch.VisitConservationVerified {
		t.Fatalf("MCTS search failed: %+v", rep.MCTSAdversarialSearch)
	}
	if !rep.ChowLiuFaultTree.GlobalMinKLCayleyTreeVerified || !rep.ChowLiuFaultTree.ExactPearlBeliefPropagationVerified {
		t.Fatalf("Chow-Liu tree failed: %+v", rep.ChowLiuFaultTree)
	}
	if !strings.Contains(rep.VectorFieldSVG, `data-live-chart="vector-field"`) || !strings.Contains(rep.TreeInspectorHTML, `role="tree"`) {
		t.Fatalf("expected Exobase v1.0 vector field and tree inspector")
	}
	if !rep.A11yAudit.Passed || rep.A11yAudit.Score != 100 {
		t.Fatalf("expected 100/100 WCAG 2.2 AA audit, got %+v", rep.A11yAudit)
	}
}

func TestBuchiVerifierHTTPServer(t *testing.T) {
	srv := NewServer()

	recH := httptest.NewRecorder()
	srv.ServeHTTP(recH, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if recH.Code != http.StatusOK || !strings.Contains(recH.Body.String(), `"flagship":125`) {
		t.Fatalf("healthz failed: %d %s", recH.Code, recH.Body.String())
	}

	recD := httptest.NewRecorder()
	srv.ServeHTTP(recD, httptest.NewRequest(http.MethodGet, "/", nil))
	if recD.Code != http.StatusOK || !strings.Contains(recD.Body.String(), `<!DOCTYPE html>`) {
		t.Fatalf("dashboard failed: %d", recD.Code)
	}

	recA := httptest.NewRecorder()
	srv.ServeHTTP(recA, httptest.NewRequest(http.MethodGet, "/api/buchi/audit", nil))
	if recA.Code != http.StatusOK {
		t.Fatalf("audit failed: %d", recA.Code)
	}
	var payload BuchiVerifierReport
	if err := json.Unmarshal(recA.Body.Bytes(), &payload); err != nil {
		t.Fatalf("json unmarshal: %v", err)
	}
	if payload.Status != "BUCHI_KRIPKE_MCTS_CHOWLIU_EXOBASE_V10_VERIFIED" {
		t.Fatalf("unexpected status: %s", payload.Status)
	}
}
