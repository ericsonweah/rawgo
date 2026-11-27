package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSovereignSylvesterGentzenFlagship159(t *testing.T) {
	rep, err := BuildSylvesterGentzenReport()
	if err != nil {
		t.Fatalf("BuildSylvesterGentzenReport: %v", err)
	}
	if rep.FlagshipNumber != 159 || rep.PrimitivesCount != 10 ||
		!rep.ContinuousSylvester.SylvesterResidualVerified ||
		!rep.DiscreteSylvester.SylvesterResidualVerified ||
		!rep.ControlCompanionParity ||
		!rep.LyapunovSylvesterSpecialCaseParity ||
		!rep.GentzenHauptsatz.CutFreeHauptsatzVerified ||
		!rep.GentzenHauptsatz.SubformulaPropertyVerified ||
		!rep.PeirceSeparation.KripkeCountermodelVerified ||
		!rep.CraigInterpolation.CraigInterpolantVocabularyVerified ||
		!rep.CDCLGentzenCompanionParity ||
		!rep.SMTEUFUnsat.CertificateVerified {
		t.Fatalf("unexpected flagship #159 report invariants: %+v", rep)
	}
	if rep.A11yAudit.Score != 100 || !rep.A11yAudit.Passed || len(rep.A11yAudit.Violations) != 0 {
		t.Fatalf("expected 100/100 WCAG 2.2 AA audit with 0 violations, got %+v", rep.A11yAudit)
	}

	srv := httptest.NewServer(NewServer())
	defer srv.Close()

	for _, path := range []string{"/healthz", "/api/sylvester-gentzen/audit", "/"} {
		res, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		if res.StatusCode != http.StatusOK {
			res.Body.Close()
			t.Fatalf("GET %s status=%d", path, res.StatusCode)
		}
		if path == "/api/sylvester-gentzen/audit" {
			var decoded SylvesterGentzenReport
			if err := json.NewDecoder(res.Body).Decode(&decoded); err != nil {
				res.Body.Close()
				t.Fatalf("decode audit JSON: %v", err)
			}
			if decoded.FlagshipNumber != 159 || decoded.A11yAudit.Score != 100 {
				res.Body.Close()
				t.Fatalf("unexpected decoded audit report: flagship=%d score=%d", decoded.FlagshipNumber, decoded.A11yAudit.Score)
			}
		}
		res.Body.Close()
	}

	if !strings.Contains(rep.SankeySVG, `data-live-chart="sankey-flow"`) {
		t.Fatalf("expected Heliosphere v1.2 sankey-flow markup")
	}
}
