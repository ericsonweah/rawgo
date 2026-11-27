package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBuildBWTGenomicsReport(t *testing.T) {
	rep, err := BuildBWTGenomicsReport()
	if err != nil {
		t.Fatalf("BuildBWTGenomicsReport failed: %v", err)
	}
	if rep.Platform != "sovereign-bwt-genomics" || rep.FlagshipNumber != 97 || rep.PrimitivesCount != 7 {
		t.Fatalf("unexpected flagship metadata: %+v", rep)
	}
	if !rep.SAISBurrowsWheeler.SAISOrderVerified || !rep.SAISBurrowsWheeler.LFBijectionVerified || !rep.SAISBurrowsWheeler.ExactLosslessInversionVerified || rep.SAISBurrowsWheeler.CompressionRatio >= 0.55 {
		t.Fatalf("unexpected SA-IS BWT certificates: %+v", rep.SAISBurrowsWheeler)
	}
	if !rep.BridgeLosslessOK || rep.SuffixDistinctMotifs <= 0 || rep.PalindromicHairpin.LongestPalindrome != "GAATTCCTTAAG" {
		t.Fatalf("FM-Index / Ukkonen EcoRI restriction palindrome checks failed: %+v", rep.PalindromicHairpin)
	}
	if !rep.CodonMotifGlushkovNFA.EpsilonFreeVerified || !rep.CodonMotifGlushkovNFA.SubsetDeterminizationEquivalenceVerified {
		t.Fatalf("Glushkov ORF codon automaton failed: %+v", rep.CodonMotifGlushkovNFA)
	}
	if !strings.Contains(rep.HeatmapSVG, `role="img"`) || !strings.Contains(rep.SplitPaneHTML, `role="separator"`) || !strings.Contains(rep.ShortcutAttr, `aria-keyshortcuts="Alt+G"`) {
		t.Fatalf("expected Thermosphere v0.9 heatmap, split pane, and shortcut attributes")
	}
	if !rep.A11yAudit.Passed || !strings.Contains(rep.CSPImportMapHash, "sha256-") {
		t.Fatalf("expected passed A11y audit and sha256 CSP hash")
	}
}

func TestBWTGenomicsHTTPServer(t *testing.T) {
	srv := NewServer()

	reqHealth := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	recHealth := httptest.NewRecorder()
	srv.ServeHTTP(recHealth, reqHealth)
	if recHealth.Code != http.StatusOK || !strings.Contains(recHealth.Body.String(), "sovereign-bwt-genomics") {
		t.Fatalf("healthz failed: code=%d body=%s", recHealth.Code, recHealth.Body.String())
	}

	reqDash := httptest.NewRequest(http.MethodGet, "/", nil)
	recDash := httptest.NewRecorder()
	srv.ServeHTTP(recDash, reqDash)
	if recDash.Code != http.StatusOK || !strings.Contains(recDash.Body.String(), "<svg") {
		t.Fatalf("unexpected dashboard response (%d): %s", recDash.Code, recDash.Body.String())
	}

	reqAPI := httptest.NewRequest(http.MethodGet, "/api/bwt/audit", nil)
	recAPI := httptest.NewRecorder()
	srv.ServeHTTP(recAPI, reqAPI)
	if recAPI.Code != http.StatusOK {
		t.Fatalf("expected 200 from /api/bwt/audit, got %d", recAPI.Code)
	}
	var payload BWTGenomicsReport
	if err := json.Unmarshal(recAPI.Body.Bytes(), &payload); err != nil {
		t.Fatalf("failed to decode JSON audit payload: %v", err)
	}
	if payload.Status != "BWT_SAIS_FMINDEX_UKKONEN_GLUSHKOV_THERMOSPHERE_VERIFIED" {
		t.Fatalf("unexpected JSON audit status: %s", payload.Status)
	}
}
