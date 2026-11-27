package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBuildDIRKSDIRKStudioReport(t *testing.T) {
	rep, err := BuildDIRKSDIRKStudioReport()
	if err != nil {
		t.Fatalf("BuildDIRKSDIRKStudioReport failed: %v", err)
	}
	if rep.FlagshipNumber != 138 || rep.PrimitivesCount != 7 {
		t.Fatalf("expected flagship 138 with 7 primitives, got #%d (%d)", rep.FlagshipNumber, rep.PrimitivesCount)
	}
	if !rep.RobertsonIndex1SDIRK4.TableauOrderVerified ||
		!rep.RobertsonIndex1SDIRK4.LStabilityVerified ||
		!rep.RobertsonIndex1SDIRK4.SharedStageLUVerified ||
		!rep.RobertsonIndex1SDIRK4.NonlinearStageResidualVerified ||
		!rep.RobertsonIndex1SDIRK4.TargetAccuracyVerified {
		t.Fatalf("expected SDIRK4 shared-stage-LU Robertson Index-1 DAE verifiers true")
	}
	if !rep.ProtheroRobinsonESDIRK32.TargetAccuracyVerified || rep.ProtheroRobinsonESDIRK32.Tableau.StageOrder < 2 {
		t.Fatalf("expected ESDIRK32 Stage-Order-2 Prothero-Robinson verifiers true")
	}
	if !rep.ODECompanionMatch {
		t.Fatalf("expected ode.IntegrateSDIRK4 companion parity")
	}
	if !rep.A11yAudit.Passed || !strings.Contains(rep.ImportMapCSPHash, "sha256-") ||
		!strings.Contains(rep.SplitPaneHTML, `role="separator"`) || !strings.Contains(rep.VectorFieldSVG, "<svg") {
		t.Fatalf("expected Exobase v1.0 & Thermosphere v0.9 A11y/CSP/SVG verification")
	}
}

func TestDIRKSDIRKHTTPServer(t *testing.T) {
	h, err := NewDIRKSDIRKRouter()
	if err != nil {
		t.Fatalf("NewDIRKSDIRKRouter failed: %v", err)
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

	apiResp, err := http.Get(srv.URL + "/api/dirk-sdirk")
	if err != nil {
		t.Fatalf("GET /api/dirk-sdirk failed: %v", err)
	}
	defer apiResp.Body.Close()
	var decoded DIRKSDIRKStudioReport
	if err := json.NewDecoder(apiResp.Body).Decode(&decoded); err != nil {
		t.Fatalf("decode JSON failed: %v", err)
	}
	if decoded.FlagshipNumber != 138 || !decoded.ODECompanionMatch {
		t.Fatalf("unexpected decoded payload: #%d match=%v", decoded.FlagshipNumber, decoded.ODECompanionMatch)
	}
}
