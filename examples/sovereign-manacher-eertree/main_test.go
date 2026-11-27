package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBuildManacherEertreeStudioReport(t *testing.T) {
	rep, err := BuildManacherEertreeStudioReport()
	if err != nil {
		t.Fatalf("BuildManacherEertreeStudioReport failed: %v", err)
	}
	if rep.FlagshipNumber != 137 || rep.PrimitivesCount != 7 {
		t.Fatalf("expected flagship 137 with 7 primitives, got #%d (%d)", rep.FlagshipNumber, rep.PrimitivesCount)
	}
	if !rep.CRISPRInvertedRepeat.CenterRadiiExactVerified ||
		!rep.CRISPRInvertedRepeat.EertreeMultiplicitySumVerified ||
		!rep.CRISPRInvertedRepeat.RichnessBoundVerified ||
		!rep.CRISPRInvertedRepeat.MinPartitionExactVerified {
		t.Fatalf("expected Manacher + Eertree + MinPartition verifiers true")
	}
	if !rep.RichEpisturmianWord.IsRichWord {
		t.Fatalf("expected Episturmian word to saturate Droubay-Justin-Pirillo richness bound")
	}
	if !rep.AutomataCompanionMatch {
		t.Fatalf("expected automata.BuildPalindromicEertreeAndManacher companion parity")
	}
	if !rep.A11yAudit.Passed || !strings.Contains(rep.ImportMapCSPHash, "sha256-") ||
		!strings.Contains(rep.SplitPaneHTML, `role="separator"`) || !strings.Contains(rep.VectorFieldSVG, "<svg") {
		t.Fatalf("expected Exobase v1.0 & Thermosphere v0.9 A11y/CSP/SVG verification")
	}
}

func TestManacherEertreeHTTPServer(t *testing.T) {
	h, err := NewManacherEertreeRouter()
	if err != nil {
		t.Fatalf("NewManacherEertreeRouter failed: %v", err)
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

	apiResp, err := http.Get(srv.URL + "/api/manacher-eertree")
	if err != nil {
		t.Fatalf("GET /api/manacher-eertree failed: %v", err)
	}
	defer apiResp.Body.Close()
	var decoded ManacherEertreeStudioReport
	if err := json.NewDecoder(apiResp.Body).Decode(&decoded); err != nil {
		t.Fatalf("decode JSON failed: %v", err)
	}
	if decoded.FlagshipNumber != 137 || !decoded.AutomataCompanionMatch {
		t.Fatalf("unexpected decoded payload: #%d match=%v", decoded.FlagshipNumber, decoded.AutomataCompanionMatch)
	}
}
