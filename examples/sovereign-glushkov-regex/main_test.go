package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBuildGlushkovRegexReport(t *testing.T) {
	rep, err := BuildGlushkovRegexReport()
	if err != nil {
		t.Fatalf("BuildGlushkovRegexReport failed: %v", err)
	}
	if rep.Platform != "sovereign-glushkov-regex" || rep.FlagshipNumber != 93 || rep.PrimitivesCount != 7 {
		t.Fatalf("unexpected flagship metadata: %+v", rep)
	}
	if rep.GlushkovPositionNFA.NumPositions != 5 || rep.GlushkovPositionNFA.NumNFAStates != 6 {
		t.Fatalf("expected 5 Glushkov positions and 6 NFA states, got %+v", rep.GlushkovPositionNFA)
	}
	if !rep.GlushkovPositionNFA.EpsilonFreeVerified || !rep.GlushkovPositionNFA.HomogeneousIncomingVerified || !rep.GlushkovPositionNFA.SubsetDeterminizationEquivalenceVerified {
		t.Fatalf("expected Glushkov epsilon-free, homogeneous, and subset equivalence certificates: %+v", rep.GlushkovPositionNFA)
	}
	if rep.AutomataGlushkovBridge.NumNFAStates != 6 || !rep.AutomataGlushkovBridge.EpsilonFreeVerified || !rep.AutomataGlushkovBridge.SubsetDeterminizationEquivalenceVerified {
		t.Fatalf("automata Glushkov bridge failed: %+v", rep.AutomataGlushkovBridge)
	}
	if rep.HopcroftCanonicalDFA.MinimizedNumStates != 4 || !rep.HopcroftCanonicalDFA.LanguageEquivalenceVerified {
		t.Fatalf("expected 4-state minimal quotient DFA for (a|b)*abb, got %+v", rep.HopcroftCanonicalDFA)
	}
	if rep.AngluinActiveRelearn.LearnedNumStates != 4 || !rep.AngluinActiveRelearn.TargetEquivalenceVerified {
		t.Fatalf("expected Angluin L* to actively recover isomorphic 4-state minimal DFA: %+v", rep.AngluinActiveRelearn)
	}
	if rep.HistoryActivePipeline != "GLUSHKOV_EPSILON_FREE_O_R2" || !rep.HistoryCanUndo || !rep.HistoryCanRedo {
		t.Fatalf("unexpected LiveHistory state: %s", rep.HistoryActivePipeline)
	}
	if rep.DataGridView.TotalAll != 4 || !strings.Contains(rep.SparklineSVG, "<svg") || !rep.A11yAudit.Passed || !strings.Contains(rep.CSPImportMapHash, "sha256-") {
		t.Fatalf("expected Exosphere/Stratosphere UI & A11y checks to pass")
	}
	if !strings.Contains(rep.HeatmapSVG, `role="img"`) || !strings.Contains(rep.SplitPaneHTML, `role="separator"`) || !strings.Contains(rep.ShortcutAttr, `aria-keyshortcuts="Alt+G"`) {
		t.Fatalf("expected Thermosphere v0.9 heatmap, split pane, and shortcut attributes")
	}
}

func TestGlushkovRegexHTTPServer(t *testing.T) {
	srv := NewServer()

	reqHealth := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	recHealth := httptest.NewRecorder()
	srv.ServeHTTP(recHealth, reqHealth)
	if recHealth.Code != http.StatusOK || !strings.Contains(recHealth.Body.String(), "sovereign-glushkov-regex") {
		t.Fatalf("healthz failed: code=%d body=%s", recHealth.Code, recHealth.Body.String())
	}

	reqDash := httptest.NewRequest(http.MethodGet, "/", nil)
	recDash := httptest.NewRecorder()
	srv.ServeHTTP(recDash, reqDash)
	if recDash.Code != http.StatusOK || !strings.Contains(recDash.Body.String(), "<svg") {
		t.Fatalf("unexpected dashboard response (%d): %s", recDash.Code, recDash.Body.String())
	}

	reqAPI := httptest.NewRequest(http.MethodGet, "/api/glushkov/audit", nil)
	recAPI := httptest.NewRecorder()
	srv.ServeHTTP(recAPI, reqAPI)
	if recAPI.Code != http.StatusOK {
		t.Fatalf("expected 200 from /api/glushkov/audit, got %d", recAPI.Code)
	}
	var payload GlushkovRegexReport
	if err := json.Unmarshal(recAPI.Body.Bytes(), &payload); err != nil {
		t.Fatalf("failed to decode JSON audit payload: %v", err)
	}
	if payload.Status != "GLUSHKOV_EPSILON_FREE_HOPCROFT_ANGLUIN_EXOSPHERE_VERIFIED" {
		t.Fatalf("unexpected JSON audit status: %s", payload.Status)
	}
}
