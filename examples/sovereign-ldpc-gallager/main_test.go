package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBuildLDPCGallagerReport(t *testing.T) {
	rep, err := BuildLDPCGallagerReport()
	if err != nil {
		t.Fatalf("BuildLDPCGallagerReport failed: %v", err)
	}
	if rep.FlagshipNumber != 118 || rep.PrimitivesCount != 7 {
		t.Fatalf("expected FlagshipNumber=118 and PrimitivesCount=7, got %d / %d", rep.FlagshipNumber, rep.PrimitivesCount)
	}
	if !rep.GallagerSumProductLDPC.Cycle4FreeVerified ||
		!rep.GallagerSumProductLDPC.GeneratorOrthogonalityVerified ||
		!rep.GallagerSumProductLDPC.ZeroSyndromeVerified ||
		!rep.GallagerSumProductLDPC.CodewordRecoveredVerified ||
		!rep.GallagerSumProductLDPC.MLCosetAgreementVerified {
		t.Fatalf("expected all Gallager Sum-Product LDPC certificates true: %+v", rep.GallagerSumProductLDPC)
	}
	if !rep.NormalizedMinSumLDPC.ZeroSyndromeVerified || !rep.NormalizedMinSumLDPC.CodewordRecoveredVerified {
		t.Fatalf("expected Normalized Min-Sum LDPC recovery: %+v", rep.NormalizedMinSumLDPC)
	}
	if !rep.FountainCompanionMatch {
		t.Fatalf("expected Fountain LDPC companion parity match")
	}
	if !rep.SourceArithRANS.LosslessRoundtripVerified || !rep.DictionaryLZ77.LZSSLosslessVerified {
		t.Fatalf("expected lossless ArithCode/rANS and LZ77 source stages")
	}
	if !rep.HistoryCanUndo || !rep.HistoryCanRedo || rep.HistoryActiveIndex == "" {
		t.Fatalf("expected Exosphere undo/redo active index non-empty, got idx=%q undo=%v redo=%v", rep.HistoryActiveIndex, rep.HistoryCanUndo, rep.HistoryCanRedo)
	}
	if !strings.Contains(rep.ShortcutAttr, "Alt+G") || !strings.Contains(rep.HeatmapSVG, "<svg") || !strings.Contains(rep.SplitPaneHTML, `role="separator"`) {
		t.Fatalf("expected Thermosphere v0.9 ShortcutAttr, HeatmapSVG, and SplitPaneHTML")
	}
	if !rep.A11yAudit.Passed || !strings.Contains(rep.ImportMapCSPHash, "sha256-") {
		t.Fatalf("expected WCAG AA a11y pass and sha256 CSP hash, got a11y=%+v hash=%q", rep.A11yAudit, rep.ImportMapCSPHash)
	}
}

func TestLDPCGallagerHTTPServer(t *testing.T) {
	h, err := NewLDPCGallagerRouter()
	if err != nil {
		t.Fatalf("NewLDPCGallagerRouter failed: %v", err)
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

	apiRes, err := http.Get(srv.URL + "/api/ldpc-gallager")
	if err != nil {
		t.Fatalf("GET /api/ldpc-gallager failed: %v", err)
	}
	defer apiRes.Body.Close()
	if apiRes.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK on /api/ldpc-gallager, got %d", apiRes.StatusCode)
	}
	var decoded LDPCGallagerReport
	if err := json.NewDecoder(apiRes.Body).Decode(&decoded); err != nil {
		t.Fatalf("json decode failed: %v", err)
	}
	if !decoded.GallagerSumProductLDPC.CodewordRecoveredVerified || !decoded.FountainCompanionMatch {
		t.Fatalf("unexpected decoded report: %+v", decoded)
	}
}
