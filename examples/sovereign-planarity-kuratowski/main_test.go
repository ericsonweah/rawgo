package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSovereignPlanarityKuratowskiFlagship(t *testing.T) {
	rep, err := BuildPlanarityStudioReport()
	if err != nil {
		t.Fatalf("BuildPlanarityStudioReport: %v", err)
	}
	if rep.FlagshipNumber != 151 || !rep.IcosahedronEmbedding.EulerFormulaVerified ||
		!rep.PetersenKuratowskiK33.KuratowskiCertificateVerified || !rep.SubdividedK5Witness.KuratowskiCertificateVerified ||
		!rep.GraphCompanionParity || rep.K4TutteAnalysis.SpanningTrees != 16 || !rep.PetersenVF2Isomorphism.Matched {
		t.Fatalf("unexpected flagship #151 report: %+v", rep)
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
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status=%d", res.StatusCode)
	}
	var audit PlanarityStudioReport
	resAPI, err := http.Get(srv.URL + "/api/planarity/audit")
	if err != nil {
		t.Fatalf("GET /api/planarity/audit: %v", err)
	}
	defer resAPI.Body.Close()
	if err := json.NewDecoder(resAPI.Body).Decode(&audit); err != nil {
		t.Fatalf("decode audit: %v", err)
	}
	if !strings.Contains(audit.WorkbenchTabsHTML, `focusgroup="tablist nomemory"`) ||
		!strings.Contains(audit.InspectorPopoverHTML, `popover="auto"`) ||
		!strings.Contains(audit.SankeySVG, `data-live-chart="sankey-flow"`) {
		t.Fatalf("missing Heliosphere v1.2 markup in flagship #151")
	}
}
