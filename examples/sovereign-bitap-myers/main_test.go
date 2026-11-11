package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBuildBitapMyersStudioReport(t *testing.T) {
	rep, err := BuildBitapMyersStudioReport()
	if err != nil {
		t.Fatalf("BuildBitapMyersStudioReport failed: %v", err)
	}
	if rep.FlagshipNumber != 149 || rep.PrimitivesCount != 7 {
		t.Fatalf("expected flagship 149 with 7 primitives, got #%d (%d)", rep.FlagshipNumber, rep.PrimitivesCount)
	}
	if !rep.CRISPROffTargetScan.BitapMatchesMyersVerified ||
		!rep.CRISPROffTargetScan.WagnerFischerExactVerified ||
		!rep.CRISPROffTargetScan.OptimalAlignmentReconstructedVerified ||
		!rep.NanoporeMultiWordScan.BitapMatchesMyersVerified ||
		rep.NanoporeMultiWordScan.WordBlocks64 != 2 {
		t.Fatalf("expected CRISPR & 84-bp 2-word Nanopore Bitap/Myers/WF verifiers true")
	}
	if !rep.AutomataCompanionMatch {
		t.Fatalf("expected automata.SearchApproximateBitapAndMyers companion parity")
	}
	if !rep.A11yAudit.Passed || !strings.Contains(rep.ImportMapCSPHash, "sha256-") ||
		!strings.Contains(rep.SplitPaneHTML, `role="separator"`) ||
		!strings.Contains(rep.ContourSVG, `data-live-chart="contour-isoline"`) ||
		!strings.Contains(rep.TreeGridHTML, `role="treegrid"`) ||
		!strings.Contains(rep.CommandDialogHTML, `command="show-modal"`) {
		t.Fatalf("expected Magnetosphere v1.1 + Exobase v1.0 + Thermosphere v0.9 A11y/CSP/Contour/TreeGrid/Dialog verification")
	}
}

func TestBitapMyersHTTPServer(t *testing.T) {
	h, err := NewBitapMyersRouter()
	if err != nil {
		t.Fatalf("NewBitapMyersRouter failed: %v", err)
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

	apiResp, err := http.Get(srv.URL + "/api/bitap-myers")
	if err != nil {
		t.Fatalf("GET /api/bitap-myers failed: %v", err)
	}
	defer apiResp.Body.Close()
	var decoded BitapMyersStudioReport
	if err := json.NewDecoder(apiResp.Body).Decode(&decoded); err != nil {
		t.Fatalf("decode JSON failed: %v", err)
	}
	if decoded.FlagshipNumber != 149 || !decoded.AutomataCompanionMatch {
		t.Fatalf("unexpected decoded payload: #%d match=%v", decoded.FlagshipNumber, decoded.AutomataCompanionMatch)
	}
}
