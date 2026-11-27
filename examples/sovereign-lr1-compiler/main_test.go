package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBuildLR1CompilerReport(t *testing.T) {
	rep, err := BuildLR1CompilerReport()
	if err != nil {
		t.Fatalf("BuildLR1CompilerReport error: %v", err)
	}
	if rep.Platform != "sovereign-lr1-compiler" {
		t.Fatalf("unexpected platform: %s", rep.Platform)
	}
	if rep.PrimitivesCount != 7 {
		t.Fatalf("expected 7 primitives, got %d", rep.PrimitivesCount)
	}

	// 1. Knuth Canonical LR(1) vs. DeRemer LALR(1) Core Compression (10 states -> 7 states, identical tree)
	if !rep.CanonicalLR1Parse.Accepted || !rep.CanonicalLR1Parse.IsDeterministic || !rep.CanonicalLR1Parse.LALRCompressionVerified || !rep.CanonicalLR1Parse.TreeFrontierMatchesInputVerified {
		t.Fatalf("expected deterministic Canonical LR(1) parse, got %+v", rep.CanonicalLR1Parse)
	}
	if !rep.CompressedLALR1Parse.Accepted || rep.CompressedLALR1Parse.LALR1StateCount >= rep.CanonicalLR1Parse.LR1StateCount {
		t.Fatalf("expected strict LALR(1) state compression (%d < %d)", rep.CompressedLALR1Parse.LALR1StateCount, rep.CanonicalLR1Parse.LR1StateCount)
	}
	if rep.CanonicalLR1Parse.BracketedParseTree != rep.CompressedLALR1Parse.BracketedParseTree {
		t.Fatalf("expected identical parse trees between LR(1) and LALR(1)")
	}

	// 2. Non-SLR(1) Pointer Dereference Assignment Grammar, Ukkonen & CDCL SAT
	if !rep.PointerGrammarLR1Bridge.Accepted || !rep.PointerGrammarLR1Bridge.IsDeterministic || !rep.PointerGrammarLR1Bridge.TreeFrontierMatchesInputVerified {
		t.Fatalf("expected non-SLR(1) C pointer grammar to be deterministic LR(1), got %+v", rep.PointerGrammarLR1Bridge)
	}
	if rep.DistinctCSTSubstrings < 15 || !rep.RegisterInterferenceSAT.Satisfiable || !rep.RegisterInterferenceSAT.CertificateVerified {
		t.Fatalf("expected Ukkonen CST index and verified CDCL SAT model")
	}

	// 3. Exosphere v0.8 & Stratosphere v0.7
	if rep.HistoryActiveAutomaton != "DEREMER_COMPRESSED_LALR1" || !rep.HistoryCanUndo || !rep.HistoryCanRedo {
		t.Fatalf("unexpected LiveHistory state: auto=%s undo=%v redo=%v", rep.HistoryActiveAutomaton, rep.HistoryCanUndo, rep.HistoryCanRedo)
	}
	if !strings.Contains(rep.ViewTransitionAttr, "lr1-action-goto-table-canvas") {
		t.Fatalf("missing view transition attr: %s", rep.ViewTransitionAttr)
	}
	if !strings.Contains(rep.IntersectAttr, "expand_lr1_lookahead_item_closure") {
		t.Fatalf("missing intersect attr: %s", rep.IntersectAttr)
	}
	if rep.DataGridView.TotalAll != 4 || !strings.Contains(rep.SparklineSVG, "<svg") {
		t.Fatalf("expected 4 datagrid rows and valid SVG sparkline")
	}
	if !rep.A11yAudit.Passed || !strings.Contains(rep.CSPImportMapHash, "sha256-") {
		t.Fatalf("expected passed A11y audit and sha256 CSP hash")
	}
}

func TestLR1CompilerHTTPServer(t *testing.T) {
	srv := NewServer()

	reqHealth := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	recHealth := httptest.NewRecorder()
	srv.ServeHTTP(recHealth, reqHealth)
	if recHealth.Code != http.StatusOK || !strings.Contains(recHealth.Body.String(), "sovereign-lr1-compiler") {
		t.Fatalf("healthz failed: code=%d body=%s", recHealth.Code, recHealth.Body.String())
	}

	reqAudit := httptest.NewRequest(http.MethodGet, "/api/lr1-compiler/audit", nil)
	recAudit := httptest.NewRecorder()
	srv.ServeHTTP(recAudit, reqAudit)
	if recAudit.Code != http.StatusOK {
		t.Fatalf("audit endpoint failed: code=%d", recAudit.Code)
	}
	var rep LR1CompilerReport
	if err := json.Unmarshal(recAudit.Body.Bytes(), &rep); err != nil {
		t.Fatalf("failed to decode JSON audit report: %v", err)
	}
	if rep.Status != "KNUTH_LR1_DEREMER_LALR1_ANALYZER_UKKONEN_CDCL_EXOSPHERE_VERIFIED" {
		t.Fatalf("unexpected status: %s", rep.Status)
	}

	reqIndex := httptest.NewRequest(http.MethodGet, "/", nil)
	recIndex := httptest.NewRecorder()
	srv.ServeHTTP(recIndex, reqIndex)
	if recIndex.Code != http.StatusOK || !strings.Contains(recIndex.Body.String(), "<svg") {
		t.Fatalf("index HTML failed: code=%d", recIndex.Code)
	}
}
