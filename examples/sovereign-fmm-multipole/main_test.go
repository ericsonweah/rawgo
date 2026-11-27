package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSovereignFMMMultipoleFlagship(t *testing.T) {
	rep, err := BuildFMMStudioReport()
	if err != nil {
		t.Fatalf("BuildFMMStudioReport: %v", err)
	}
	if rep.FlagshipNumber != 158 || rep.PrimitivesCount != 8 ||
		!rep.ClusteredPlumeFMM.WellSeparatedCriterionVerified ||
		!rep.ClusteredPlumeFMM.SpectralExponentialTruncationDecayVerified ||
		!rep.ClusteredPlumeFMM.DirectNBodyRelativeErrorVerified ||
		!rep.ClusteredPlumeFMM.ZeroNetForceNewtonThirdLawVerified ||
		!rep.OrderPConvergenceFMM.SpectralExponentialTruncationDecayVerified ||
		!rep.SpatialCompanionParity ||
		!rep.LaplaceBEM2D.GaussFluxConserved ||
		!rep.CentroidalVoronoi.PartitionAreaConservationVerified ||
		!rep.BiotSavartVortices.HamiltonianEnergyConserved {
		t.Fatalf("unexpected flagship #158 report: %+v", rep)
	}
	if rep.A11yAudit.Score != 100 || !rep.A11yAudit.Passed || len(rep.A11yAudit.Violations) != 0 {
		t.Fatalf("expected 100/100 WCAG 2.2 AA audit with 0 violations, got %+v", rep.A11yAudit)
	}

	srv := httptest.NewServer(NewServer())
	defer srv.Close()

	for _, path := range []string{"/healthz", "/api/fmm/audit", "/"} {
		res, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		if res.StatusCode != http.StatusOK {
			res.Body.Close()
			t.Fatalf("GET %s returned status %d", path, res.StatusCode)
		}
		if path == "/api/fmm/audit" {
			var decoded FMMStudioReport
			if err := json.NewDecoder(res.Body).Decode(&decoded); err != nil || decoded.FlagshipNumber != 158 {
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
