package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSovereignPDHGPrimalDualFlagship(t *testing.T) {
	rep, err := BuildPDHGStudioReport()
	if err != nil {
		t.Fatalf("BuildPDHGStudioReport: %v", err)
	}
	if rep.FlagshipNumber != 156 || rep.PrimitivesCount != 8 ||
		!rep.ROFTV2DSaddle.StepSizeStabilityVerified ||
		!rep.ROFTV2DSaddle.PrimalDualGapVerified ||
		!rep.ROFTV2DSaddle.ErgodicMonotoneSublinearVerified ||
		!rep.ROFTV2DSaddle.KKTSaddlePointVerified ||
		!rep.L1TVOutlierSaddle.KKTSaddlePointVerified ||
		!rep.OptCompanionParity ||
		!rep.FISTACorrelatedLasso.SubdifferentialKKTVerified ||
		!rep.ADMMConsensusTV.SubdifferentialKKTVerified ||
		!rep.SDPGoemansWilliamson.GWBoundVerified {
		t.Fatalf("unexpected flagship #156 report: %+v", rep)
	}
	if rep.A11yAudit.Score != 100 || !rep.A11yAudit.Passed || len(rep.A11yAudit.Violations) != 0 {
		t.Fatalf("expected 100/100 WCAG 2.2 AA audit with 0 violations, got %+v", rep.A11yAudit)
	}

	srv := httptest.NewServer(NewServer())
	defer srv.Close()

	for _, path := range []string{"/healthz", "/api/pdhg/audit", "/"} {
		res, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		if res.StatusCode != http.StatusOK {
			res.Body.Close()
			t.Fatalf("GET %s returned status %d", path, res.StatusCode)
		}
		if path == "/api/pdhg/audit" {
			var decoded PDHGStudioReport
			if err := json.NewDecoder(res.Body).Decode(&decoded); err != nil || decoded.FlagshipNumber != 156 {
				res.Body.Close()
				t.Fatalf("decode audit failed: %v", err)
			}
		}
		res.Body.Close()
	}
	if !strings.Contains(rep.SankeySVG, `data-live-chart="sankey-flow"`) {
		t.Fatalf("missing Heliosphere v1.2 sankey-flow attribute")
	}
}
