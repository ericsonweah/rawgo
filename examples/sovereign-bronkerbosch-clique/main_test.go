package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSovereignBronKerboschCliqueFlagship(t *testing.T) {
	rep, err := BuildBronKerboschStudioReport()
	if err != nil {
		t.Fatalf("BuildBronKerboschStudioReport: %v", err)
	}
	if rep.FlagshipNumber != 155 || rep.PrimitivesCount != 8 ||
		rep.MoonMoserExtremal.MaximalCliqueCount != 27 ||
		!rep.MoonMoserExtremal.AllCliquesCompleteVerified ||
		!rep.MoonMoserExtremal.AllCliquesMaximalVerified ||
		!rep.WeightedMWISComplement.MaxWeightGlobalOptimumVerified ||
		!rep.GraphCompanionParity ||
		rep.PlanarityObstruction.IsPlanar || !rep.PlanarityObstruction.KuratowskiCertificateVerified ||
		!rep.VF2PetersenSymmetry.Matched ||
		rep.DLXCliqueExactCover.SolutionCount != 36 || !rep.DLXCliqueExactCover.CertificateVerified {
		t.Fatalf("unexpected flagship #155 report: %+v", rep)
	}
	if rep.A11yAudit.Score != 100 || !rep.A11yAudit.Passed || len(rep.A11yAudit.Violations) != 0 {
		t.Fatalf("expected 100/100 WCAG 2.2 AA audit with 0 violations, got %+v", rep.A11yAudit)
	}

	srv := httptest.NewServer(NewServer())
	defer srv.Close()

	for _, path := range []string{"/healthz", "/api/bronkerbosch/audit", "/"} {
		res, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		if res.StatusCode != http.StatusOK {
			res.Body.Close()
			t.Fatalf("GET %s returned status %d", path, res.StatusCode)
		}
		if path == "/api/bronkerbosch/audit" {
			var decoded BronKerboschStudioReport
			if err := json.NewDecoder(res.Body).Decode(&decoded); err != nil || decoded.FlagshipNumber != 155 {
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
