package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBuildPadeExpmReport(t *testing.T) {
	rep, err := BuildPadeExpmReport()
	if err != nil {
		t.Fatalf("BuildPadeExpmReport failed: %v", err)
	}
	if rep.FlagshipNumber != 129 || rep.PrimitivesCount != 7 {
		t.Fatalf("expected flagship 129 with 7 primitives, got #%d (%d)", rep.FlagshipNumber, rep.PrimitivesCount)
	}
	if !rep.HighamMatrixExpmAndRat.InverseIdentityVerified ||
		!rep.HighamMatrixExpmAndRat.LiouvilleJacobiVerified ||
		!rep.HighamMatrixExpmAndRat.SemigroupIdentityVerified ||
		!rep.HighamMatrixExpmAndRat.Phi1LinearODESolvedVerified {
		t.Fatalf("expected all Higham [13/13] exp(tA) & phi_1 verifiers true")
	}
	if rep.HighamMatrixExpmAndRat.Rational == nil || !rep.HighamMatrixExpmAndRat.Rational.BeatsTaylorVerified {
		t.Fatalf("expected univariate [L/M] Pade rational approximant to beat Taylor truncation")
	}
	if !rep.ODECompanionMatch {
		t.Fatalf("expected ode.MatrixExponentialPade13 companion parity")
	}
	if !rep.A11yAudit.Passed || !strings.Contains(rep.ImportMapCSPHash, "sha256-") ||
		!strings.Contains(rep.SplitPaneHTML, `role="separator"`) || !strings.Contains(rep.VectorFieldSVG, "<svg") {
		t.Fatalf("expected Exobase v1.0 & Thermosphere v0.9 A11y/CSP/SVG verification")
	}
}

func TestPadeExpmHTTPServer(t *testing.T) {
	h, err := NewPadeExpmRouter()
	if err != nil {
		t.Fatalf("NewPadeExpmRouter failed: %v", err)
	}
	srv := httptest.NewServer(h)
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/")
	if err != nil {
		t.Fatalf("GET / failed: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET / status = %d", resp.StatusCode)
	}

	apiResp, err := http.Get(srv.URL + "/api/pade-expm")
	if err != nil {
		t.Fatalf("GET /api/pade-expm failed: %v", err)
	}
	defer apiResp.Body.Close()
	var decoded PadeExpmReport
	if err := json.NewDecoder(apiResp.Body).Decode(&decoded); err != nil {
		t.Fatalf("decode JSON failed: %v", err)
	}
	if decoded.FlagshipNumber != 129 || !decoded.ODECompanionMatch {
		t.Fatalf("unexpected decoded payload: #%d match=%v", decoded.FlagshipNumber, decoded.ODECompanionMatch)
	}
}
