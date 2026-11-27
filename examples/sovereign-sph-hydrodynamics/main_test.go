package main

import (
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBuildSPHHydrodynamicsReport(t *testing.T) {
	rep, err := BuildSPHHydrodynamicsReport()
	if err != nil {
		t.Fatalf("BuildSPHHydrodynamicsReport error: %v", err)
	}
	if rep.Platform != "sovereign-sph-hydrodynamics" {
		t.Fatalf("unexpected platform: %s", rep.Platform)
	}
	if rep.PrimitivesCount != 7 {
		t.Fatalf("expected 7 primitives, got %d", rep.PrimitivesCount)
	}

	// 1. 2D Meshfree SPH Conservation, Kernel Normalization & Newton's 3rd Law
	if !rep.LagrangianFreeSurfSPH.TotalMassConserved || !rep.LagrangianFreeSurfSPH.KernelNormalizedVerified || !rep.LagrangianFreeSurfSPH.PairwiseForceAntisymmetryVerified || !rep.LagrangianFreeSurfSPH.ParticlesWithinDomainVerified {
		t.Fatalf("expected all SPH physical conservation and kernel invariants verified, got %+v", rep.LagrangianFreeSurfSPH)
	}
	if math.Abs(rep.LagrangianFreeSurfSPH.KernelPolarIntegral-1.0) > 1e-3 || rep.LagrangianFreeSurfSPH.MaxNetPairwiseForceResidual > 1e-10 {
		t.Fatalf("expected unit polar kernel integral and near-zero net pairwise force residual, got %+v", rep.LagrangianFreeSurfSPH)
	}

	// 2. Sim SPH Dam-Break Bridge, Godunov FVM & D2Q9 LBM
	if !rep.SimDamBreakSPHBridge.TotalMassConserved || !rep.SimDamBreakSPHBridge.PairwiseForceAntisymmetryVerified {
		t.Fatalf("expected Sim SPH dam-break bridge verified, got %+v", rep.SimDamBreakSPHBridge)
	}
	if math.Abs(rep.ShallowBoreGodunovFVM.MassDefect) > 1e-10 || math.Abs(rep.ChannelLatticeBoltzmann.MassDrift) > 1e-9 {
		t.Fatalf("expected FVM and LBM cross-solvers to conserve mass, got fvm=%e lbm=%e", rep.ShallowBoreGodunovFVM.MassDefect, rep.ChannelLatticeBoltzmann.MassDrift)
	}

	// 3. Exosphere v0.8 & Stratosphere v0.7
	if rep.HistoryActiveKernel != "WENDLAND_C2_ARTIFICIAL_VISC" || !rep.HistoryCanUndo || !rep.HistoryCanRedo {
		t.Fatalf("unexpected LiveHistory state: kernel=%s undo=%v redo=%v", rep.HistoryActiveKernel, rep.HistoryCanUndo, rep.HistoryCanRedo)
	}
	if !strings.Contains(rep.ViewTransitionAttr, "sph-dambreak-particle-canvas") {
		t.Fatalf("missing view transition attr: %s", rep.ViewTransitionAttr)
	}
	if !strings.Contains(rep.IntersectAttr, "advance_next_lagrangian_substeps") {
		t.Fatalf("missing intersect attr: %s", rep.IntersectAttr)
	}
	if rep.DataGridView.TotalAll != 4 || !strings.Contains(rep.SparklineSVG, "<svg") {
		t.Fatalf("expected 4 datagrid rows and valid SVG sparkline")
	}
	if !rep.A11yAudit.Passed || !strings.Contains(rep.CSPImportMapHash, "sha256-") {
		t.Fatalf("expected passed A11y audit and sha256 CSP hash")
	}
}

func TestSPHHydrodynamicsHTTPServer(t *testing.T) {
	srv := NewServer()

	reqHealth := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	recHealth := httptest.NewRecorder()
	srv.ServeHTTP(recHealth, reqHealth)
	if recHealth.Code != http.StatusOK || !strings.Contains(recHealth.Body.String(), "sovereign-sph-hydrodynamics") {
		t.Fatalf("healthz failed: code=%d body=%s", recHealth.Code, recHealth.Body.String())
	}

	reqAudit := httptest.NewRequest(http.MethodGet, "/api/sph-hydrodynamics/audit", nil)
	recAudit := httptest.NewRecorder()
	srv.ServeHTTP(recAudit, reqAudit)
	if recAudit.Code != http.StatusOK {
		t.Fatalf("audit endpoint failed: code=%d", recAudit.Code)
	}
	var rep SPHHydrodynamicsReport
	if err := json.Unmarshal(recAudit.Body.Bytes(), &rep); err != nil {
		t.Fatalf("failed to decode JSON audit report: %v", err)
	}
	if rep.Status != "SPH_CUBIC_KERNEL_TAIT_ANTISYMMETRY_FVM_LBM_EXOSPHERE_VERIFIED" {
		t.Fatalf("unexpected status: %s", rep.Status)
	}

	reqIndex := httptest.NewRequest(http.MethodGet, "/", nil)
	recIndex := httptest.NewRecorder()
	srv.ServeHTTP(recIndex, reqIndex)
	if recIndex.Code != http.StatusOK || !strings.Contains(recIndex.Body.String(), "<svg") {
		t.Fatalf("index HTML failed: code=%d", recIndex.Code)
	}
}
