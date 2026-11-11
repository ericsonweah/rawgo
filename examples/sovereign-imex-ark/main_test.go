package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBuildIMEXARKStudioReport(t *testing.T) {
	rep, err := BuildIMEXARKStudioReport()
	if err != nil {
		t.Fatalf("BuildIMEXARKStudioReport failed: %v", err)
	}
	if rep.FlagshipNumber != 142 || rep.PrimitivesCount != 7 {
		t.Fatalf("expected flagship 142 with 7 primitives, got #%d (%d)", rep.FlagshipNumber, rep.PrimitivesCount)
	}
	if !rep.ColeHopfBurgersARS443.CoupledTableauOrderVerified ||
		!rep.ColeHopfBurgersARS443.ImplicitLStabilityVerified ||
		!rep.ColeHopfBurgersARS443.SharedStageLUVerified ||
		!rep.ColeHopfBurgersARS443.TargetAccuracyVerified {
		t.Fatalf("expected ARS(4,4,3) Cole-Hopf Burgers IMEX verifiers true")
	}
	if !rep.StiffReactionTransport.TargetAccuracyVerified || rep.StiffReactionTransport.MeanStepToExplicitCFLRatio < 5.0 {
		t.Fatalf("expected stiff reaction-transport IMEX CFL speedup >= 5x")
	}
	if !rep.AdvectionDiffusionARS232.TargetAccuracyVerified || !rep.ODECompanionMatch {
		t.Fatalf("expected ARS(2,3,2) and ode.IntegrateIMEXARS443 companion parity")
	}
	if !rep.A11yAudit.Passed || !strings.Contains(rep.ImportMapCSPHash, "sha256-") ||
		!strings.Contains(rep.SplitPaneHTML, `role="separator"`) ||
		!strings.Contains(rep.ContourSVG, `data-live-chart="contour-isoline"`) ||
		!strings.Contains(rep.TreeGridHTML, `role="treegrid"`) ||
		!strings.Contains(rep.CommandDialogHTML, `command="show-modal"`) {
		t.Fatalf("expected Magnetosphere v1.1 + Exobase v1.0 + Thermosphere v0.9 A11y/CSP/Contour/TreeGrid/Dialog verification")
	}
}

func TestIMEXARKHTTPServer(t *testing.T) {
	h, err := NewIMEXARKRouter()
	if err != nil {
		t.Fatalf("NewIMEXARKRouter failed: %v", err)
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

	apiResp, err := http.Get(srv.URL + "/api/imex-ark")
	if err != nil {
		t.Fatalf("GET /api/imex-ark failed: %v", err)
	}
	defer apiResp.Body.Close()
	var decoded IMEXARKStudioReport
	if err := json.NewDecoder(apiResp.Body).Decode(&decoded); err != nil {
		t.Fatalf("decode JSON failed: %v", err)
	}
	if decoded.FlagshipNumber != 142 || !decoded.ODECompanionMatch {
		t.Fatalf("unexpected decoded payload: #%d match=%v", decoded.FlagshipNumber, decoded.ODECompanionMatch)
	}
}
