package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCyberChangepointReport(t *testing.T) {
	rep, err := BuildCyberChangepointReport()
	if err != nil {
		t.Fatalf("BuildCyberChangepointReport failed: %v", err)
	}
	if rep.PrimitivesCount != 8 {
		t.Fatalf("expected 8 primitives, got %d", rep.PrimitivesCount)
	}
	if rep.AhoCorasickDPI.TotalMatches != 4 || !rep.SecuritySignatureScan.Blocked {
		t.Fatalf("expected 4 Aho DPI matches and blocked security signature, got dpi=%+v sec=%+v", rep.AhoCorasickDPI, rep.SecuritySignatureScan)
	}
	if rep.MalwareFamilyNCD.NCD <= 0 || rep.MalwareFamilyNCD.NCD > 0.65 {
		t.Fatalf("expected low NCD (<0.65) for same-family polymorphic variants, got %f", rep.MalwareFamilyNCD.NCD)
	}
	if len(rep.ExfiltrationPELT.Changepoints) != 2 || rep.ExfiltrationPELT.Changepoints[0] != 8 || rep.ExfiltrationPELT.Changepoints[1] != 16 {
		t.Fatalf("expected PELT changepoints [8, 16], got %v", rep.ExfiltrationPELT.Changepoints)
	}
	if rep.KillChainHypergraph.MinHittingSetSize != 2 || !rep.KillChainHypergraph.HasPropertyB2Color {
		t.Fatalf("expected Berge min hitting set size 2 and Property B 2-colorability, got %+v", rep.KillChainHypergraph)
	}
	if rep.CommandPaletteMatches != 1 || !rep.A11yAudit.Passed {
		t.Fatalf("expected 1 Cmd+K palette hit and passed A11y audit")
	}
}

func TestCyberChangepointHTTPServer(t *testing.T) {
	srv := NewServer()

	req := httptest.NewRequest(http.MethodGet, "/api/cyber-changepoint/audit", nil)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK on /api/cyber-changepoint/audit, got %d: %s", rec.Code, rec.Body.String())
	}
	var rep CyberChangepointReport
	if err := json.Unmarshal(rec.Body.Bytes(), &rep); err != nil {
		t.Fatalf("failed to decode JSON: %v", err)
	}
	if rep.Status != "SOC_AHO_NCD_PELT_HYPERGRAPH_VERIFIED" {
		t.Fatalf("unexpected status: %s", rep.Status)
	}

	reqHTML := httptest.NewRequest(http.MethodGet, "/", nil)
	recHTML := httptest.NewRecorder()
	srv.ServeHTTP(recHTML, reqHTML)
	if recHTML.Code != http.StatusOK || !strings.Contains(recHTML.Body.String(), "<svg") {
		t.Fatalf("expected HTML dashboard with SVG sparkline, got code=%d", recHTML.Code)
	}
}
