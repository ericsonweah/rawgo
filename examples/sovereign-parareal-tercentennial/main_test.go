package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSovereignPararealTercentennialFlagship160(t *testing.T) {
	rep, err := BuildPararealTercentennialReport()
	if err != nil {
		t.Fatalf("BuildPararealTercentennialReport: %v", err)
	}
	if rep.FlagshipNumber != 160 || rep.TercentennialPrimitivesMilestone != 300 || rep.PrimitivesCount != 10 ||
		!rep.ViscousHeatParareal.SuperlinearDefectContractionVerified ||
		!rep.ViscousHeatParareal.ExactFiniteStepTerminationAtKeqPVerified ||
		!rep.StuartLandauParareal.ExactFiniteStepTerminationAtKeqPVerified ||
		!rep.ODEPararealCompanionParity ||
		!rep.GolubWelschFamilies.ExactPolynomialDegree2NMinus1Verified ||
		!rep.GaussKronrodAdaptive.KronrodAdaptiveToleranceVerified ||
		!rep.FEMGaussKronrodCompanionParity ||
		!rep.ETDRK4Biharmonic.FourthOrderConvergenceVerified ||
		!rep.DGSmoothAdvection.HighOrderVerified ||
		!rep.ChebyshevHelmholtz.SpectralExponentialDecayVerified {
		t.Fatalf("unexpected flagship #160 report invariants: %+v", rep)
	}
	if rep.A11yAudit.Score != 100 || !rep.A11yAudit.Passed || len(rep.A11yAudit.Violations) != 0 {
		t.Fatalf("expected 100/100 WCAG 2.2 AA audit with 0 violations, got %+v", rep.A11yAudit)
	}

	srv := httptest.NewServer(NewServer())
	defer srv.Close()

	for _, path := range []string{"/healthz", "/api/parareal/audit", "/"} {
		res, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		if res.StatusCode != http.StatusOK {
			res.Body.Close()
			t.Fatalf("GET %s status=%d", path, res.StatusCode)
		}
		if path == "/api/parareal/audit" {
			var decoded PararealTercentennialReport
			if err := json.NewDecoder(res.Body).Decode(&decoded); err != nil {
				res.Body.Close()
				t.Fatalf("decode audit JSON: %v", err)
			}
			if decoded.FlagshipNumber != 160 || decoded.TercentennialPrimitivesMilestone != 300 || decoded.A11yAudit.Score != 100 {
				res.Body.Close()
				t.Fatalf("unexpected decoded audit report: flagship=%d milestone=%d score=%d",
					decoded.FlagshipNumber, decoded.TercentennialPrimitivesMilestone, decoded.A11yAudit.Score)
			}
		}
		res.Body.Close()
	}

	if !strings.Contains(rep.SankeySVG, `data-live-chart="sankey-flow"`) {
		t.Fatalf("expected Heliosphere v1.2 sankey-flow markup")
	}
}
