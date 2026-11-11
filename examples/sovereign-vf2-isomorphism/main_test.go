package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBuildVF2IsomorphismReport(t *testing.T) {
	rep, err := BuildVF2IsomorphismReport()
	if err != nil {
		t.Fatalf("BuildVF2IsomorphismReport failed: %v", err)
	}
	if rep.FlagshipNumber != 128 || rep.PrimitivesCount != 7 {
		t.Fatalf("expected flagship 128 with 7 primitives, got #%d (%d)", rep.FlagshipNumber, rep.PrimitivesCount)
	}
	if !rep.PetersenIsomorphism.Matched || rep.PetersenIsomorphism.PatternAutomorphismCount != 120 ||
		!rep.PetersenIsomorphism.BijectionAndAdjacencyVerified || !rep.PetersenIsomorphism.AutomorphismGroupVerified {
		t.Fatalf("expected Petersen GP(5,2) isomorphism with |Aut|=120, got matched=%v aut=%d",
			rep.PetersenIsomorphism.Matched, rep.PetersenIsomorphism.PatternAutomorphismCount)
	}
	if !rep.RegularWLTrapSeparated.WLHistogramCompatible || rep.RegularWLTrapSeparated.Matched {
		t.Fatalf("expected 1-WL compatible 3-regular Prism vs K_{3,3} to be separated as non-isomorphic")
	}
	if !rep.GraphCompanionMatch {
		t.Fatalf("expected graph.MatchGraphIsomorphismVF2 companion parity")
	}
	if !rep.A11yAudit.Passed || !strings.Contains(rep.ImportMapCSPHash, "sha256-") ||
		!strings.Contains(rep.SplitPaneHTML, `role="separator"`) || !strings.Contains(rep.VectorFieldSVG, "<svg") {
		t.Fatalf("expected Exobase v1.0 & Thermosphere v0.9 A11y/CSP/SVG verification")
	}
}

func TestVF2IsomorphismHTTPServer(t *testing.T) {
	h, err := NewVF2IsomorphismRouter()
	if err != nil {
		t.Fatalf("NewVF2IsomorphismRouter failed: %v", err)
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

	apiResp, err := http.Get(srv.URL + "/api/vf2-isomorphism")
	if err != nil {
		t.Fatalf("GET /api/vf2-isomorphism failed: %v", err)
	}
	defer apiResp.Body.Close()
	var decoded VF2IsomorphismReport
	if err := json.NewDecoder(apiResp.Body).Decode(&decoded); err != nil {
		t.Fatalf("decode JSON failed: %v", err)
	}
	if decoded.FlagshipNumber != 128 || decoded.PetersenIsomorphism.PatternAutomorphismCount != 120 {
		t.Fatalf("unexpected decoded payload: #%d aut=%d", decoded.FlagshipNumber, decoded.PetersenIsomorphism.PatternAutomorphismCount)
	}
}
