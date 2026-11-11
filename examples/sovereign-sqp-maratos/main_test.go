package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBuildSQPMaratosStudioReport(t *testing.T) {
	rep, err := BuildSQPMaratosStudioReport()
	if err != nil {
		t.Fatalf("BuildSQPMaratosStudioReport failed: %v", err)
	}
	if rep.FlagshipNumber != 148 || rep.PrimitivesCount != 7 {
		t.Fatalf("expected flagship 148 with 7 primitives, got #%d (%d)", rep.FlagshipNumber, rep.PrimitivesCount)
	}
	if !rep.HockSchittkowski71.HessianSPDVerified ||
		!rep.HockSchittkowski71.PrimalDualFeasibleVerified ||
		!rep.HockSchittkowski71.ComplementarySlacknessVerified ||
		!rep.HockSchittkowski71.KKTStationarityVerified ||
		!rep.HockSchittkowski71.LICQVerified {
		t.Fatalf("expected all 5 HS71 SQP KKT/LICQ/SPD certificates verified")
	}
	if !rep.CurvedManifoldRosenbrock.KKTStationarityVerified || !rep.OptCompanionMatch {
		t.Fatalf("expected Curved-Manifold Rosenbrock KKT and opt.MinimizeConstrainedSQP companion parity")
	}
	if !rep.A11yAudit.Passed || !strings.Contains(rep.ImportMapCSPHash, "sha256-") ||
		!strings.Contains(rep.SplitPaneHTML, `role="separator"`) ||
		!strings.Contains(rep.ContourSVG, `data-live-chart="contour-isoline"`) ||
		!strings.Contains(rep.TreeGridHTML, `role="treegrid"`) ||
		!strings.Contains(rep.CommandDialogHTML, `command="show-modal"`) {
		t.Fatalf("expected Magnetosphere v1.1 + Exobase v1.0 + Thermosphere v0.9 A11y/CSP/Contour/TreeGrid/Dialog verification")
	}
}

func TestSQPMaratosHTTPServer(t *testing.T) {
	h, err := NewSQPMaratosRouter()
	if err != nil {
		t.Fatalf("NewSQPMaratosRouter failed: %v", err)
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

	apiResp, err := http.Get(srv.URL + "/api/sqp-maratos")
	if err != nil {
		t.Fatalf("GET /api/sqp-maratos failed: %v", err)
	}
	defer apiResp.Body.Close()
	var decoded SQPMaratosStudioReport
	if err := json.NewDecoder(apiResp.Body).Decode(&decoded); err != nil {
		t.Fatalf("decode JSON failed: %v", err)
	}
	if decoded.FlagshipNumber != 148 || !decoded.OptCompanionMatch {
		t.Fatalf("unexpected decoded payload: #%d match=%v", decoded.FlagshipNumber, decoded.OptCompanionMatch)
	}
}
