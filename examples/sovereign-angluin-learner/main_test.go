package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBuildAngluinLearnerReport(t *testing.T) {
	rep, err := BuildAngluinLearnerReport()
	if err != nil {
		t.Fatalf("BuildAngluinLearnerReport failed: %v", err)
	}
	if rep.Platform != "sovereign-angluin-learner" || rep.FlagshipNumber != 87 || rep.PrimitivesCount != 7 {
		t.Fatalf("unexpected flagship metadata: %+v", rep)
	}
	if rep.AngluinLStar.LearnedNumStates != 4 {
		t.Fatalf("expected 4 minimal learned DFA states, got %d", rep.AngluinLStar.LearnedNumStates)
	}
	if !rep.AngluinLStar.TableClosedVerified || !rep.AngluinLStar.TableConsistentVerified || !rep.AngluinLStar.DistinctStateRowsVerified || !rep.AngluinLStar.TargetEquivalenceVerified {
		t.Fatalf("expected closed, consistent, distinct-row, target-equivalent L* observation table: %+v", rep.AngluinLStar)
	}
	if rep.AngluinLStar.MembershipQueriesCount <= 0 || rep.AngluinLStar.EquivalenceQueriesCount <= 0 {
		t.Fatalf("expected positive MAT membership and equivalence query counts: %+v", rep.AngluinLStar)
	}
	if rep.AutomataBridge.LearnedNumStates != 4 || !rep.AutomataBridge.TableClosedVerified || !rep.AutomataBridge.TableConsistentVerified || !rep.AutomataBridge.TargetEquivalenceVerified {
		t.Fatalf("automata L* companion bridge verification failed: %+v", rep.AutomataBridge)
	}
	if rep.HopcroftCanonicity.MinimizedNumStates != 4 || !rep.HopcroftCanonicity.LanguageEquivalenceVerified {
		t.Fatalf("expected Hopcroft partition refinement to confirm 4-state Myhill-Nerode minimality: %+v", rep.HopcroftCanonicity)
	}
	if !rep.KripkeTemporalAudit.AllPropertiesHold || !rep.KripkeTemporalAudit.AllDualitiesVerified {
		t.Fatalf("expected Kripke CTL properties and dualities to hold on learned hypothesis DFA: %+v", rep.KripkeTemporalAudit)
	}
	if rep.HistoryActiveMode != "MAT_ORACLE_CONVERGED" || !rep.HistoryCanUndo || !rep.HistoryCanRedo {
		t.Fatalf("unexpected LiveHistory state: mode=%s undo=%v redo=%v", rep.HistoryActiveMode, rep.HistoryCanUndo, rep.HistoryCanRedo)
	}
	if rep.DataGridView.TotalAll != 4 || !strings.Contains(rep.SparklineSVG, "<svg") || !rep.A11yAudit.Passed || !strings.Contains(rep.CSPImportMapHash, "sha256-") {
		t.Fatalf("expected Exosphere/Stratosphere UI & A11y checks to pass")
	}
	if !strings.Contains(rep.HeatmapSVG, `role="img"`) || !strings.Contains(rep.SplitPaneHTML, `role="separator"`) || !strings.Contains(rep.ShortcutAttr, `aria-keyshortcuts="Alt+L"`) {
		t.Fatalf("expected Thermosphere v0.9 heatmap, split pane, and shortcut attributes")
	}
}

func TestAngluinLearnerHTTPServer(t *testing.T) {
	srv := NewServer()

	reqHealth := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	recHealth := httptest.NewRecorder()
	srv.ServeHTTP(recHealth, reqHealth)
	if recHealth.Code != http.StatusOK || !strings.Contains(recHealth.Body.String(), "sovereign-angluin-learner") {
		t.Fatalf("healthz failed: code=%d body=%s", recHealth.Code, recHealth.Body.String())
	}

	reqDash := httptest.NewRequest(http.MethodGet, "/", nil)
	recDash := httptest.NewRecorder()
	srv.ServeHTTP(recDash, reqDash)
	if recDash.Code != http.StatusOK || !strings.Contains(recDash.Body.String(), "<svg") {
		t.Fatalf("unexpected dashboard response (%d): %s", recDash.Code, recDash.Body.String())
	}

	reqAPI := httptest.NewRequest(http.MethodGet, "/api/angluin/audit", nil)
	recAPI := httptest.NewRecorder()
	srv.ServeHTTP(recAPI, reqAPI)
	if recAPI.Code != http.StatusOK {
		t.Fatalf("expected 200 from /api/angluin/audit, got %d", recAPI.Code)
	}
	var payload AngluinLearnerReport
	if err := json.Unmarshal(recAPI.Body.Bytes(), &payload); err != nil {
		t.Fatalf("failed to decode JSON audit payload: %v", err)
	}
	if payload.Status != "ANGLUIN_LSTAR_MAT_HOPCROFT_KRIPKE_EXOSPHERE_VERIFIED" {
		t.Fatalf("unexpected JSON audit status: %s", payload.Status)
	}
}
