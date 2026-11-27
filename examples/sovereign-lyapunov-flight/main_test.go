package main

import (
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBuildLyapunovFlightReport(t *testing.T) {
	rep, err := BuildLyapunovFlightReport()
	if err != nil {
		t.Fatalf("BuildLyapunovFlightReport error: %v", err)
	}
	if rep.Platform != "sovereign-lyapunov-flight" {
		t.Fatalf("unexpected platform: %s", rep.Platform)
	}
	if rep.PrimitivesCount != 7 {
		t.Fatalf("expected 7 primitives, got %d", rep.PrimitivesCount)
	}

	// 1. Continuous-Time Lyapunov Equation & H2 Dual Gramian Identity
	if !rep.HypersonicContinuousLyap.AsymptoticallyStable || !rep.HypersonicContinuousLyap.PositiveDefinite {
		t.Fatalf("expected Hurwitz asymptotically stable and SPD P, got %+v", rep.HypersonicContinuousLyap)
	}
	if rep.HypersonicContinuousLyap.ResidualFrobeniusNorm > 1e-11 {
		t.Fatalf("expected Frobenius residual < 1e-11, got %e", rep.HypersonicContinuousLyap.ResidualFrobeniusNorm)
	}
	if !rep.HypersonicContinuousLyap.H2DualGramianIdentityValid ||
		math.Abs(rep.HypersonicContinuousLyap.H2NormFromControllability-rep.HypersonicContinuousLyap.H2NormFromObservability) > 1e-10 {
		t.Fatalf("expected exact H2 dual Gramian identity, got Wc=%f Wo=%f",
			rep.HypersonicContinuousLyap.H2NormFromControllability, rep.HypersonicContinuousLyap.H2NormFromObservability)
	}

	// 2. Discrete-Time Stein/Lyapunov Equation
	if !rep.SpacecraftDiscreteStein.AsymptoticallyStable || !rep.SpacecraftDiscreteStein.H2DualGramianIdentityValid {
		t.Fatalf("expected Schur asymptotically stable discrete system and valid H2 duality, got %+v", rep.SpacecraftDiscreteStein)
	}

	// 3. Control-Plane Lyapunov Bridge
	if !rep.ControlHurwitzCert.HurwitzStable || !rep.ControlHurwitzCert.PositiveDefinite {
		t.Fatalf("expected control certificate HurwitzStable and PositiveDefinite, got %+v", rep.ControlHurwitzCert)
	}

	// 4. RTS Smoother & RCS Thruster Min-Cost Max-Flow
	if rep.FlightTrajectoryRTS.VarianceReductionPc <= 15.0 {
		t.Fatalf("expected RTS smoother variance reduction > 15%%, got %.2f%%", rep.FlightTrajectoryRTS.VarianceReductionPc)
	}
	if rep.RCSThrusterAllocation.MaxFlow != 25 || !rep.RCSThrusterAllocation.FlowConservationVerified {
		t.Fatalf("expected 25 units of RCS propellant flow and conservation, got %+v", rep.RCSThrusterAllocation)
	}

	// 5. Exosphere v0.8 & Stratosphere v0.7
	if rep.HistoryActiveFlightMode != "H2_GRAMIAN_BALANCED" || !rep.HistoryCanUndo || !rep.HistoryCanRedo {
		t.Fatalf("unexpected LiveHistory state: mode=%s undo=%v redo=%v", rep.HistoryActiveFlightMode, rep.HistoryCanUndo, rep.HistoryCanRedo)
	}
	if !strings.Contains(rep.ViewTransitionAttr, "lyapunov-phase-portrait-canvas") {
		t.Fatalf("missing view transition attr: %s", rep.ViewTransitionAttr)
	}
	if !strings.Contains(rep.IntersectAttr, "certify_next_mach_envelope_point") {
		t.Fatalf("missing intersect attr: %s", rep.IntersectAttr)
	}
	if rep.DataGridView.TotalAll != 4 || !strings.Contains(rep.SparklineSVG, "<svg") {
		t.Fatalf("expected 4 datagrid rows and valid SVG sparkline")
	}
	if !rep.A11yAudit.Passed || !strings.Contains(rep.CSPImportMapHash, "sha256-") {
		t.Fatalf("expected passed A11y audit and sha256 CSP hash")
	}
}

func TestLyapunovFlightHTTPServer(t *testing.T) {
	srv := NewServer()

	reqHealth := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	recHealth := httptest.NewRecorder()
	srv.ServeHTTP(recHealth, reqHealth)
	if recHealth.Code != http.StatusOK || !strings.Contains(recHealth.Body.String(), "sovereign-lyapunov-flight") {
		t.Fatalf("healthz failed: code=%d body=%s", recHealth.Code, recHealth.Body.String())
	}

	reqAudit := httptest.NewRequest(http.MethodGet, "/api/lyapunov-flight/audit", nil)
	recAudit := httptest.NewRecorder()
	srv.ServeHTTP(recAudit, reqAudit)
	if recAudit.Code != http.StatusOK {
		t.Fatalf("audit endpoint failed: code=%d", recAudit.Code)
	}
	var rep LyapunovFlightReport
	if err := json.Unmarshal(recAudit.Body.Bytes(), &rep); err != nil {
		t.Fatalf("failed to decode JSON audit report: %v", err)
	}
	if rep.Status != "LYAPUNOV_STEIN_GRAMIAN_H2_CONTROL_RTS_EXOSPHERE_VERIFIED" {
		t.Fatalf("unexpected status: %s", rep.Status)
	}

	reqIndex := httptest.NewRequest(http.MethodGet, "/", nil)
	recIndex := httptest.NewRecorder()
	srv.ServeHTTP(recIndex, reqIndex)
	if recIndex.Code != http.StatusOK || !strings.Contains(recIndex.Body.String(), "<svg") {
		t.Fatalf("index HTML failed: code=%d", recIndex.Code)
	}
}
