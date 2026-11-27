package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBuildDLXStudioReportAndHTTPServer(t *testing.T) {
	rep, err := BuildDLXStudioReport()
	if err != nil {
		t.Fatalf("BuildDLXStudioReport: %v", err)
	}
	if !rep.KnuthExactCover.UniqueSolution || rep.NQueens8AlgorithmC.SolutionCount != 92 ||
		!rep.ShidokuExactCover.UniqueSolution || !rep.SolverCompanionMatch ||
		rep.VF2PetersenAut.PatternAutomorphismCount != 120 || !rep.HopcroftKarpDM.KonigStrongDualityVerified {
		t.Fatalf("unexpected DLX flagship report: %+v", rep)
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
