package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSovereignFSTTransducerFlagship(t *testing.T) {
	rep, err := BuildFSTStudioReport()
	if err != nil {
		t.Fatalf("BuildFSTStudioReport: %v", err)
	}
	if rep.FlagshipNumber != 153 || !rep.MinimalLexiconFST.MyhillNerodeMinimalVerified ||
		!rep.TropicalWFSTComposition.CompositionExactVerified || !rep.LogWFSTComposition.CompositionExactVerified ||
		!rep.AutomataCompanionParity || rep.BM25SearchHits == 0 || !rep.SAISSuffixIndex.StrictLexicographicAndLCPVerified {
		t.Fatalf("unexpected flagship #153 report: %+v", rep)
	}
	if rep.A11yAudit.Score != 100 || !rep.A11yAudit.Passed {
		t.Fatalf("expected 100/100 WCAG 2.2 AA audit, got %+v", rep.A11yAudit)
	}
	srv := httptest.NewServer(NewServer())
	defer srv.Close()
	res, err := http.Get(srv.URL + "/")
	if err != nil {
		t.Fatalf("GET /: %v", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK || !strings.Contains(rep.WorkbenchTabsHTML, `hidden="until-found"`) {
		t.Fatalf("unexpected HTTP or Heliosphere markup status=%d", res.StatusCode)
	}
}
