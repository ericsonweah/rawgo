package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBuildNTTStudioReportAndHTTPServer(t *testing.T) {
	rep, err := BuildNTTStudioReport()
	if err != nil {
		t.Fatalf("BuildNTTStudioReport: %v", err)
	}
	if !rep.GarnerCRTConvolution.CertificateVerified || !rep.DilithiumTwistedNTT.CertificateVerified ||
		rep.DilithiumTwistedNTT.Mode != "twisted-ntt" || !rep.PQCCompanionMatch ||
		!rep.Polar5GCASCL.CASCLDecodedOK || !rep.GallagerLDPC.ConvergedZeroSyndrome {
		t.Fatalf("unexpected NTT flagship report: %+v", rep)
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
