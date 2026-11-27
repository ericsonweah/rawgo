package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBuildSAISSuffixReport(t *testing.T) {
	rep, err := BuildSAISSuffixReport()
	if err != nil {
		t.Fatalf("BuildSAISSuffixReport failed: %v", err)
	}
	if rep.FlagshipNumber != 133 || rep.PrimitivesCount != 7 {
		t.Fatalf("expected flagship 133 with 7 primitives, got #%d (%d)", rep.FlagshipNumber, rep.PrimitivesCount)
	}
	if !rep.GenomicSAISIndex.PermutationAndSentinelVerified ||
		!rep.GenomicSAISIndex.StrictLexicographicAndLCPVerified ||
		!rep.GenomicSAISIndex.RMQLongestCommonExtensionVerified ||
		!rep.GenomicSAISIndex.PatternSearchExactMatchVerified ||
		rep.GenomicSAISIndex.RecursionDepth < 1 {
		t.Fatalf("expected recursive O(N) SA-IS index with all verifiers true, depth=%d", rep.GenomicSAISIndex.RecursionDepth)
	}
	if !rep.CSACompanionMatch || !rep.GenomicSentinelBWT.ExactLosslessInversionVerified || !rep.GenomicOptimalLZSS.LZSSLosslessVerified {
		t.Fatalf("expected CSA SA-IS parity, lossless BWT, and lossless LZSS")
	}
	if !rep.A11yAudit.Passed || !strings.Contains(rep.ImportMapCSPHash, "sha256-") ||
		!strings.Contains(rep.SplitPaneHTML, `role="separator"`) || !strings.Contains(rep.VectorFieldSVG, "<svg") {
		t.Fatalf("expected Exobase v1.0 & Thermosphere v0.9 A11y/CSP/SVG verification")
	}
}

func TestSAISSuffixHTTPServer(t *testing.T) {
	h, err := NewSAISSuffixRouter()
	if err != nil {
		t.Fatalf("NewSAISSuffixRouter failed: %v", err)
	}
	srv := httptest.NewServer(h)
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/")
	if err != nil {
		t.Fatalf("GET / failed: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET / status = %d", resp.StatusCode)
	}

	apiResp, err := http.Get(srv.URL + "/api/sais-suffix")
	if err != nil {
		t.Fatalf("GET /api/sais-suffix failed: %v", err)
	}
	defer apiResp.Body.Close()
	var decoded SAISSuffixReport
	if err := json.NewDecoder(apiResp.Body).Decode(&decoded); err != nil {
		t.Fatalf("decode JSON failed: %v", err)
	}
	if decoded.FlagshipNumber != 133 || !decoded.CSACompanionMatch {
		t.Fatalf("unexpected decoded payload: #%d match=%v", decoded.FlagshipNumber, decoded.CSACompanionMatch)
	}
}
