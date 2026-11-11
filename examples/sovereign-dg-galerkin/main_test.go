package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSovereignDGGalerkinFlagship(t *testing.T) {
	rep, err := BuildDGStudioReport()
	if err != nil {
		t.Fatalf("BuildDGStudioReport: %v", err)
	}
	if rep.FlagshipNumber != 154 || !rep.HighOrderAdvectionDG.HighOrderVerified ||
		!rep.BurgersShockTVBDG.ConservationVerified || !rep.FEMCompanionParity ||
		!rep.WENO5ZConvergence.FifthOrderAccuracyVerified || !rep.IMEXViscousBurgers.TargetAccuracyVerified {
		t.Fatalf("unexpected flagship #154 report: %+v", rep)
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
	if res.StatusCode != http.StatusOK || !strings.Contains(rep.SankeySVG, `data-live-chart="sankey-flow"`) {
		t.Fatalf("unexpected HTTP or Heliosphere markup status=%d", res.StatusCode)
	}
}
