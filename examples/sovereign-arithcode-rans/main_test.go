package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBuildArithCodeRANSReport(t *testing.T) {
	rep, err := BuildArithCodeRANSReport()
	if err != nil {
		t.Fatalf("BuildArithCodeRANSReport failed: %v", err)
	}
	if rep.Platform != "sovereign-arithcode-rans" || rep.FlagshipNumber != 109 || rep.PrimitivesCount != 7 {
		t.Fatalf("unexpected flagship metadata: %+v", rep)
	}
	if !rep.SubBitArithmeticAndRANS.FenwickPrefixInvariantVerified || !rep.SubBitArithmeticAndRANS.LosslessRoundtripVerified || !rep.SubBitArithmeticAndRANS.ShannonBoundVerified || !rep.SubBitArithmeticAndRANS.SubBitPerSymbolVerified {
		t.Fatalf("Arithmetic & rANS certificates failed: %+v", rep.SubBitArithmeticAndRANS)
	}
	if !rep.EntropyBridgeExactMatch {
		t.Fatalf("expected entropy.CompressArithmeticAndCompareEntropyCodecs companion bridge exact match")
	}
	if !rep.DPOptimalLZSSStage.LZSSLosslessVerified || !rep.SAISBWTContextStage.ExactLosslessInversionVerified {
		t.Fatalf("LZSS or SA-IS BWT stage failed")
	}
	if !strings.Contains(rep.HeatmapSVG, `role="img"`) || !strings.Contains(rep.SplitPaneHTML, `role="separator"`) || !strings.Contains(rep.ShortcutAttr, `aria-keyshortcuts="Alt+E"`) {
		t.Fatalf("expected Thermosphere v0.9 heatmap, split pane, and Alt+E shortcut attributes")
	}
	if !rep.A11yAudit.Passed || !strings.Contains(rep.CSPImportMapHash, "sha256-") {
		t.Fatalf("expected passed A11y audit and sha256 CSP hash")
	}
}

func TestArithCodeRANSHTTPServer(t *testing.T) {
	srv := NewServer()

	reqHealth := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	recHealth := httptest.NewRecorder()
	srv.ServeHTTP(recHealth, reqHealth)
	if recHealth.Code != http.StatusOK || !strings.Contains(recHealth.Body.String(), "sovereign-arithcode-rans") {
		t.Fatalf("healthz failed: code=%d body=%s", recHealth.Code, recHealth.Body.String())
	}

	reqDash := httptest.NewRequest(http.MethodGet, "/", nil)
	recDash := httptest.NewRecorder()
	srv.ServeHTTP(recDash, reqDash)
	if recDash.Code != http.StatusOK || !strings.Contains(recDash.Body.String(), "<svg") {
		t.Fatalf("unexpected dashboard response (%d): %s", recDash.Code, recDash.Body.String())
	}

	reqAPI := httptest.NewRequest(http.MethodGet, "/api/arithcode/audit", nil)
	recAPI := httptest.NewRecorder()
	srv.ServeHTTP(recAPI, reqAPI)
	if recAPI.Code != http.StatusOK {
		t.Fatalf("expected 200 from /api/arithcode/audit, got %d", recAPI.Code)
	}
	var payload ArithCodeRANSReport
	if err := json.Unmarshal(recAPI.Body.Bytes(), &payload); err != nil {
		t.Fatalf("failed to decode JSON audit payload: %v", err)
	}
	if payload.Status != "ARITHCODE_FENWICK_RANS_ENTROPY_LZ77_BWT_THERMOSPHERE_VERIFIED" {
		t.Fatalf("unexpected JSON audit status: %s", payload.Status)
	}
}
