package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBuildMyersDiffPatchReport(t *testing.T) {
	rep, err := BuildMyersDiffPatchReport()
	if err != nil {
		t.Fatalf("BuildMyersDiffPatchReport failed: %v", err)
	}
	if rep.FlagshipNumber != 121 || rep.PrimitivesCount != 7 {
		t.Fatalf("expected FlagshipNumber=121 and PrimitivesCount=7, got %d / %d", rep.FlagshipNumber, rep.PrimitivesCount)
	}
	if !rep.LinearSpaceMyersSES.SESIdentity2LPlusDEqualsNMVerified ||
		!rep.LinearSpaceMyersSES.MinimalEditDistanceVerified ||
		!rep.LinearSpaceMyersSES.LosslessBidirectionalPatchVerified ||
		!rep.LinearSpaceMyersSES.UnifiedDiffRoundtripVerified {
		t.Fatalf("expected all Myers Linear-Space SES certificates true: %+v", rep.LinearSpaceMyersSES)
	}
	if !rep.PatienceAnchorDiff.SESIdentity2LPlusDEqualsNMVerified || !rep.PatienceAnchorDiff.UnifiedDiffRoundtripVerified || rep.PatienceAnchorDiff.PatienceAnchorsUsed < 1 {
		t.Fatalf("expected Patience anchor diff verified: %+v", rep.PatienceAnchorDiff)
	}
	if !rep.VCSCompanionMatch {
		t.Fatalf("expected VCS Myers diff & patch companion parity match")
	}
	if !rep.UnifiedPatchLZ77.LZSSLosslessVerified || !rep.UnifiedPatchBWT.ExactLosslessInversionVerified {
		t.Fatalf("expected lossless LZ77 and SA-IS BWT packfile roundtrips")
	}
	if !rep.HistoryCanUndo || !rep.HistoryCanRedo || rep.HistoryActiveIndex == "" {
		t.Fatalf("expected Exosphere undo/redo active index non-empty, got idx=%q undo=%v redo=%v", rep.HistoryActiveIndex, rep.HistoryCanUndo, rep.HistoryCanRedo)
	}
	if !strings.Contains(rep.ShortcutAttr, "Alt+D") || !strings.Contains(rep.HeatmapSVG, "<svg") || !strings.Contains(rep.SplitPaneHTML, "ResizeMyersDiffSplit") {
		t.Fatalf("expected Thermosphere v0.9 ShortcutAttr, HeatmapSVG, and SplitPaneHTML")
	}
	if !rep.A11yAudit.Passed || !strings.Contains(rep.ImportMapCSPHash, "sha256-") {
		t.Fatalf("expected WCAG AA a11y pass and sha256 CSP hash, got a11y=%+v hash=%q", rep.A11yAudit, rep.ImportMapCSPHash)
	}
}

func TestMyersDiffPatchHTTPServer(t *testing.T) {
	h, err := NewMyersDiffPatchRouter()
	if err != nil {
		t.Fatalf("NewMyersDiffPatchRouter failed: %v", err)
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

	apiRes, err := http.Get(srv.URL + "/api/myersdiff-patch")
	if err != nil {
		t.Fatalf("GET /api/myersdiff-patch failed: %v", err)
	}
	defer apiRes.Body.Close()
	if apiRes.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK on /api/myersdiff-patch, got %d", apiRes.StatusCode)
	}
	var decoded MyersDiffPatchReport
	if err := json.NewDecoder(apiRes.Body).Decode(&decoded); err != nil {
		t.Fatalf("json decode failed: %v", err)
	}
	if !decoded.LinearSpaceMyersSES.UnifiedDiffRoundtripVerified || !decoded.VCSCompanionMatch {
		t.Fatalf("unexpected decoded report: %+v", decoded)
	}
}
