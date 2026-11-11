package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBuildRosenbrockStiffReport(t *testing.T) {
	rep, err := BuildRosenbrockStiffReport()
	if err != nil {
		t.Fatalf("BuildRosenbrockStiffReport failed: %v", err)
	}
	if rep.FlagshipNumber != 134 || rep.PrimitivesCount != 7 {
		t.Fatalf("expected flagship 134 with 7 primitives, got #%d (%d)", rep.FlagshipNumber, rep.PrimitivesCount)
	}
	if !rep.RobertsonIndex1RODAS4.TableauOrderVerified ||
		!rep.RobertsonIndex1RODAS4.StabilityVerified ||
		!rep.RobertsonIndex1RODAS4.SingleLUPerStepVerified ||
		!rep.RobertsonIndex1RODAS4.DAEOrAnalyticalTargetVerified ||
		rep.RobertsonIndex1RODAS4.NonlinearNewtonIterations != 0 {
		t.Fatalf("expected RODAS4 1-LU/step zero-Newton Robertson Index-1 DAE verifiers true")
	}
	if !rep.StiffVanDerPolRODAS4.SingleLUPerStepVerified || !rep.ProtheroRobinsonROS3P.DAEOrAnalyticalTargetVerified {
		t.Fatalf("expected stiff Van der Pol RODAS4 and Prothero-Robinson ROS3P verifiers true")
	}
	if !rep.ODECompanionMatch {
		t.Fatalf("expected ode.IntegrateRosenbrockRODAS4 companion parity")
	}
	if !rep.A11yAudit.Passed || !strings.Contains(rep.ImportMapCSPHash, "sha256-") ||
		!strings.Contains(rep.SplitPaneHTML, `role="separator"`) || !strings.Contains(rep.VectorFieldSVG, "<svg") {
		t.Fatalf("expected Exobase v1.0 & Thermosphere v0.9 A11y/CSP/SVG verification")
	}
}

func TestRosenbrockStiffHTTPServer(t *testing.T) {
	h, err := NewRosenbrockStiffRouter()
	if err != nil {
		t.Fatalf("NewRosenbrockStiffRouter failed: %v", err)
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

	apiResp, err := http.Get(srv.URL + "/api/rosenbrock-stiff")
	if err != nil {
		t.Fatalf("GET /api/rosenbrock-stiff failed: %v", err)
	}
	defer apiResp.Body.Close()
	var decoded RosenbrockStiffReport
	if err := json.NewDecoder(apiResp.Body).Decode(&decoded); err != nil {
		t.Fatalf("decode JSON failed: %v", err)
	}
	if decoded.FlagshipNumber != 134 || !decoded.ODECompanionMatch {
		t.Fatalf("unexpected decoded payload: #%d match=%v", decoded.FlagshipNumber, decoded.ODECompanionMatch)
	}
}
