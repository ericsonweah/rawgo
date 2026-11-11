package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBuildSMTStudioReportAndHTTPServer(t *testing.T) {
	rep, err := BuildSMTStudioReport()
	if err != nil {
		t.Fatalf("BuildSMTStudioReport: %v", err)
	}
	if rep.NelsonOppenEUFUnsat.Satisfiable || !rep.NelsonOppenEUFUnsat.CertificateVerified ||
		!rep.JobShopIDLSat.Satisfiable || !rep.JobShopIDLSat.CertificateVerified ||
		rep.CDCLCompanionResult.Satisfiable || !rep.CDCLCompanionResult.CertificateVerified ||
		!rep.PDRArbiterProof.Safe || !rep.BDDDeMorganVerified {
		t.Fatalf("unexpected SMT flagship report: %+v", rep)
	}
	if !rep.A11yAudit.Passed || rep.A11yAudit.Score != 100 {
		t.Fatalf("expected 100/100 WCAG 2.2 AA score, got %+v", rep.A11yAudit)
	}

	srv := httptest.NewServer(NewServer())
	defer srv.Close()

	res, err := http.Get(srv.URL + "/")
	if err != nil || res.StatusCode != http.StatusOK {
		t.Fatalf("GET /: err=%v status=%v", err, res)
	}
	raw, _ := io.ReadAll(res.Body)
	res.Body.Close()
	html := string(raw)
	for _, want := range []string{`data-live-chart="contour-isoline"`, `role="treegrid"`, `closedby="any"`} {
		if !strings.Contains(html, want) {
			t.Fatalf("expected HTML to contain %q", want)
		}
	}
}
