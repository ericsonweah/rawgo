package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBuildEarleyGrammarReport(t *testing.T) {
	rep, err := BuildEarleyGrammarReport()
	if err != nil {
		t.Fatalf("BuildEarleyGrammarReport failed: %v", err)
	}
	if rep.PrimitivesCount != 7 {
		t.Fatalf("expected 7 composed primitives, got %d", rep.PrimitivesCount)
	}
	if !rep.ProtocolEarleyParse.Recognized || !rep.ProtocolEarleyParse.Ambiguous || rep.ProtocolEarleyParse.ParseTreeCount != 2 {
		t.Fatalf("expected recognized ambiguous Earley parse with 2 derivation trees, got %+v", rep.ProtocolEarleyParse)
	}
	if !rep.AnalyzerAmbiguityBridge.Recognized || !rep.AnalyzerAmbiguityBridge.Ambiguous || rep.AnalyzerAmbiguityBridge.ParseTreeCount != 2 {
		t.Fatalf("expected analyzer Earley bridge to find 2 PP-attachment parse trees, got %+v", rep.AnalyzerAmbiguityBridge)
	}
	if rep.DistinctSubstrings <= 0 {
		t.Fatalf("expected positive distinct substrings from Ukkonen suffix tree")
	}
	if rep.TokenPalindromeEertree == nil || rep.TokenPalindromeEertree.DistinctPalindromes <= 0 {
		t.Fatalf("expected positive distinct palindromes from Eertree")
	}
	if !rep.GrammarDisambiguationSAT.Satisfiable {
		t.Fatalf("expected CDCL SAT disambiguation constraint system to be satisfiable")
	}
	if rep.HistoryActiveGrammar != "NLP_PP_ATTACHMENT_2_TREES" || !rep.HistoryCanUndo || !rep.HistoryCanRedo {
		t.Fatalf("unexpected Exosphere v0.8 LiveHistory state: %q undo=%v redo=%v", rep.HistoryActiveGrammar, rep.HistoryCanUndo, rep.HistoryCanRedo)
	}
	if !strings.Contains(rep.ViewTransitionAttr, `data-live-vt="earley-parse-forest"`) {
		t.Fatalf("expected ViewTransitionAttrs in report, got %q", rep.ViewTransitionAttr)
	}
	if !strings.Contains(rep.IntersectAttr, `data-live-intersect="expand_sppf_derivation_trees"`) {
		t.Fatalf("expected IntersectAttrs in report, got %q", rep.IntersectAttr)
	}
	if !strings.Contains(rep.SparklineSVG, "<svg") {
		t.Fatalf("expected Stratosphere v0.7 Sparkline SVG")
	}
	if !rep.A11yAudit.Passed {
		t.Fatalf("expected WCAG AA audit to pass, violations: %+v", rep.A11yAudit.Violations)
	}
}

func TestEarleyGrammarHTTP(t *testing.T) {
	mux := NewMux()

	req := httptest.NewRequest(http.MethodGet, "/api/earley-grammar", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/earley-grammar, got %d: %s", rec.Code, rec.Body.String())
	}
	var payload EarleyGrammarReport
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("failed to decode JSON response: %v", err)
	}
	if payload.Status != "GRAMMAR_AMBIGUITY_AND_SPPF_VERIFIED" {
		t.Fatalf("unexpected status: %s", payload.Status)
	}

	reqHTML := httptest.NewRequest(http.MethodGet, "/", nil)
	recHTML := httptest.NewRecorder()
	mux.ServeHTTP(recHTML, reqHTML)
	if recHTML.Code != http.StatusOK {
		t.Fatalf("expected 200 OK from /, got %d", recHTML.Code)
	}
	if !strings.Contains(recHTML.Body.String(), "Sovereign Protocol &amp; Natural-Language Ambiguity Verifier") {
		t.Fatalf("expected dashboard HTML heading")
	}
}
