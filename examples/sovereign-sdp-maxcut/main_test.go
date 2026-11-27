package main

import (
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSovereignSDPMaxCutFlagship(t *testing.T) {
	rep, err := BuildSDPStudioReport()
	if err != nil {
		t.Fatalf("BuildSDPStudioReport: %v", err)
	}
	if rep.FlagshipNumber != 152 || !rep.PentagonMaxCut.GWBoundVerified || !rep.PetersenMaxCut.GWBoundVerified ||
		math.Abs(rep.PentagonLovaszTheta.Theta-math.Sqrt(5.0)) > 1e-5 || !rep.OptCompanionParity ||
		!rep.MehrotraPortfolioQP.StrongDualityZeroGapVerified || !rep.GramSpectralLanczos.KrylovOrthonormalityVerified {
		t.Fatalf("unexpected flagship #152 report: %+v", rep)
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
	if res.StatusCode != http.StatusOK || !strings.Contains(rep.WorkbenchTabsHTML, `focusgroup="tablist nomemory"`) {
		t.Fatalf("unexpected HTTP or Heliosphere markup status=%d", res.StatusCode)
	}
}
