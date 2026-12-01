package scicomp_test

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ericsonweah/rawgo/mvc/core"
	"github.com/ericsonweah/rawgo/mvc/internal/requesttest"
	scicomppack "github.com/ericsonweah/rawgo/mvc/packs/scicomp"
	"github.com/ericsonweah/rawgo/primitives/config"
)

// --- Consolidated from scicomp_consolidated_bridge_test.go ---

func TestConsolidatedDomainPrimitivesBridge(t *testing.T) {
	p := scicomppack.New()
	rep, err := p.VerifyConsolidatedDomainPrimitives(context.Background())
	if err != nil {
		t.Fatalf("VerifyConsolidatedDomainPrimitives: %v", err)
	}
	if rep["all_certified"] != true {
		t.Fatalf("expected all_certified=true, got %+v", rep)
	}
}

// --- Consolidated from scicomp_wave10_bridge_test.go ---

func TestSciCompPackWave10ADMMSQPAndLBMEndToEnd(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()

	cfg := config.New()
	cfg.Set("APP_SECRET", "scicomp-wave10-pack-secret-0123456789")
	pack := scicomppack.New()
	if got := len(pack.Primitives()); got != 107 {
		t.Fatalf("len(scicomp.Primitives()) = %d, want 107", got)
	}

	app, err := core.New(core.Options{
		Config:     cfg,
		DataDir:    tmpDir,
		Extensions: []core.Extension{pack},
	})
	if err != nil {
		t.Fatalf("core.New: %v", err)
	}
	defer func() { _ = app.Shutdown(ctx) }()

	opRes, err := app.ExecuteOperation(ctx, "scicomp.wave10.admm_sqp_lbm", map[string]any{})
	if err != nil {
		t.Fatalf("ExecuteOperation(scicomp.wave10.admm_sqp_lbm): %v", err)
	}
	opRep, ok := opRes.(*scicomppack.ADMMSQPLBMReport)
	if !ok || !opRep.AllCertified {
		t.Fatalf("unexpected operation report: %#v", opRes)
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/scicomp/admm-sqp-lbm", nil)
	requesttest.AddCSRF(t, app.CSRF, req)
	app.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/scicomp/admm-sqp-lbm = %d: %s", rec.Code, rec.Body.String())
	}

	var rep scicomppack.ADMMSQPLBMReport
	if err := json.Unmarshal(rec.Body.Bytes(), &rep); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if !rep.AllCertified ||
		rep.ADMMVersion != "v0.2.0" ||
		rep.SQPVersion != "v0.2.0" ||
		rep.LBMVersion != "v0.2.0" ||
		!rep.ADMMLassoConverged ||
		!rep.ADMMLassoKKTVerified ||
		rep.ADMMAASpeedupRatio <= 1.8 ||
		!rep.ADMMWoodburyUsed ||
		!rep.SQPHS71KKTCertified ||
		math.Abs(rep.SQPHS71Objective-17.0140172892) >= 1e-6 ||
		!rep.SQPRosenbrockKKTCertified ||
		rep.SQPRosenbrockObjective >= 1e-12 ||
		!rep.LBMPoiseuilleParabolicOK ||
		rep.LBMPoiseuilleRelativeL2Error >= 1e-3 ||
		!rep.LBMCavityMassConserved ||
		rep.LBMCavityRelativeMassError >= 1e-12 {
		t.Fatalf("unexpected Wave 10 scicomp report: %+v", rep)
	}
}

// --- Consolidated from scicomp_wave6_bridge_test.go ---

func TestSciCompPackWave6NodalDGAndMGRITPipeline(t *testing.T) {
	cfg := config.New()
	cfg.Set("APP_SECRET", "scicomp-wave6-secret-key-0123456789")
	pack := scicomppack.New()
	if got := len(pack.Primitives()); got != 107 {
		t.Fatalf("len(pack.Primitives()) = %d, want 107", got)
	}

	app, err := core.New(core.Options{
		Config:     cfg,
		DataDir:    t.TempDir(),
		Extensions: []core.Extension{pack},
	})
	if err != nil {
		t.Fatalf("core.New: %v", err)
	}
	defer func() { _ = app.Shutdown(context.Background()) }()

	rec := httptest.NewRecorder()
	httpReq := httptest.NewRequest(http.MethodPost, "/api/scicomp/nodal-dg-mgrit", nil)
	requesttest.AddCSRF(t, app.CSRF, httpReq)
	app.Handler().ServeHTTP(rec, httpReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/scicomp/nodal-dg-mgrit = %d, body=%s", rec.Code, rec.Body.String())
	}

	var rep scicomppack.NodalDGMGRITPipelineReport
	if err := json.Unmarshal(rec.Body.Bytes(), &rep); err != nil {
		t.Fatalf("decode report: %v", err)
	}
	if !rep.AllVerified || !rep.SpectralConvergence.OrderVerified ||
		!rep.LiquidityShockWave.PositivityVerified || !rep.LiquidityShockWave.MassConservationVerified ||
		!rep.LiquidityShockWave.NonOscillatoryVerified || !rep.LiquidityShockWave.StokerAgreementVerified ||
		!rep.PinTContraction.FCFFewerIterationsThanParareal || !rep.PinTContraction.AllTrajectoriesMatchSerialFine {
		t.Fatalf("unexpected Nodal DG + MGRIT report: %+v", rep)
	}
}

// --- Consolidated from scicomp_wave7_bridge_test.go ---

func TestSciCompPackWave7FMM3DETDRK4AndTTALS(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()

	cfg := config.New()
	cfg.Set("APP_SECRET", "scicomp-wave7-pack-secret-0123456789")
	pack := scicomppack.New()
	if got := len(pack.Primitives()); got != 107 {
		t.Fatalf("len(scicomp.Primitives()) = %d, want 107", got)
	}

	app, err := core.New(core.Options{
		Config:     cfg,
		DataDir:    tmpDir,
		Extensions: []core.Extension{pack},
	})
	if err != nil {
		t.Fatalf("core.New: %v", err)
	}
	defer func() { _ = app.Shutdown(ctx) }()

	opRes, err := app.ExecuteOperation(ctx, "scicomp.wave7.fmm3d_etdrk4_tt_als", map[string]any{})
	if err != nil {
		t.Fatalf("ExecuteOperation(scicomp.wave7.fmm3d_etdrk4_tt_als): %v", err)
	}
	opRep, ok := opRes.(*scicomppack.FMM3DETDRK4TTALSReport)
	if !ok || !opRep.AllCertified {
		t.Fatalf("unexpected operation report: %#v", opRes)
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/scicomp/fmm3d-etdrk4-tt-als", nil)
	requesttest.AddCSRF(t, app.CSRF, req)
	app.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/scicomp/fmm3d-etdrk4-tt-als = %d: %s", rec.Code, rec.Body.String())
	}

	var rep scicomppack.FMM3DETDRK4TTALSReport
	if err := json.Unmarshal(rec.Body.Bytes(), &rep); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if !rep.AllCertified ||
		rep.FMMVersion != "v0.2.0" ||
		rep.ETDRK4Version != "v0.2.0" ||
		rep.TuckerVersion != "v0.2.0" ||
		rep.LaplacePotentialRelL2Error >= 1e-6 ||
		rep.YukawaPotentialRelL2Error >= 1e-6 ||
		!rep.MertonCrossValidated ||
		rep.TTGridPoints != 16777216 ||
		rep.TTCompressionRatio <= 500.0 ||
		rep.TTRelativeFrobeniusError >= 1e-8 {
		t.Fatalf("unexpected Wave 7 scicomp report: %+v", rep)
	}
}

// --- Consolidated from scicomp_wave8_bridge_test.go ---

func TestSciCompPackWave8AMGFMGAndWENOZEuler(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()

	cfg := config.New()
	cfg.Set("APP_SECRET", "scicomp-wave8-pack-secret-0123456789")
	pack := scicomppack.New()
	if got := len(pack.Primitives()); got != 107 {
		t.Fatalf("len(scicomp.Primitives()) = %d, want 107", got)
	}

	app, err := core.New(core.Options{
		Config:     cfg,
		DataDir:    tmpDir,
		Extensions: []core.Extension{pack},
	})
	if err != nil {
		t.Fatalf("core.New: %v", err)
	}
	defer func() { _ = app.Shutdown(ctx) }()

	opRes, err := app.ExecuteOperation(ctx, "scicomp.wave8.amg_fmg_wenoz_euler", map[string]any{})
	if err != nil {
		t.Fatalf("ExecuteOperation(scicomp.wave8.amg_fmg_wenoz_euler): %v", err)
	}
	opRep, ok := opRes.(*scicomppack.AMGFMGWENOZEulerReport)
	if !ok || !opRep.AllCertified {
		t.Fatalf("unexpected operation report: %#v", opRes)
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/scicomp/amg-fmg-wenoz-euler", nil)
	requesttest.AddCSRF(t, app.CSRF, req)
	app.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/scicomp/amg-fmg-wenoz-euler = %d: %s", rec.Code, rec.Body.String())
	}

	var rep scicomppack.AMGFMGWENOZEulerReport
	if err := json.Unmarshal(rec.Body.Bytes(), &rep); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if !rep.AllCertified ||
		rep.MultigridVersion != "v0.2.0" ||
		rep.WENOVersion != "v0.2.0" ||
		!rep.AMGCGConverged ||
		rep.AMGCGRelativeResidual >= 1e-10 ||
		rep.FMGFinestGridSize != 33 ||
		rep.FMGDiscretizationL2Error >= 1e-3 ||
		!rep.WENOZLinearInterfaceExact ||
		!rep.EulerPositivityPreserved ||
		rep.EulerMaxConservationDefect >= 1e-11 ||
		rep.EulerSodDensityL1Error >= 0.025 {
		t.Fatalf("unexpected Wave 8 scicomp report: %+v", rep)
	}
}

// --- Consolidated from scicomp_wave9_bridge_test.go ---

func TestSciCompPackWave9SDPPDHGAndFVM2D(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()

	cfg := config.New()
	cfg.Set("APP_SECRET", "scicomp-wave9-pack-secret-0123456789")
	pack := scicomppack.New()
	if got := len(pack.Primitives()); got != 107 {
		t.Fatalf("len(scicomp.Primitives()) = %d, want 107", got)
	}

	app, err := core.New(core.Options{
		Config:     cfg,
		DataDir:    tmpDir,
		Extensions: []core.Extension{pack},
	})
	if err != nil {
		t.Fatalf("core.New: %v", err)
	}
	defer func() { _ = app.Shutdown(ctx) }()

	opRes, err := app.ExecuteOperation(ctx, "scicomp.wave9.sdp_pdhg_fvm2d", map[string]any{})
	if err != nil {
		t.Fatalf("ExecuteOperation(scicomp.wave9.sdp_pdhg_fvm2d): %v", err)
	}
	opRep, ok := opRes.(*scicomppack.SDPPDHGFVM2DReport)
	if !ok || !opRep.AllCertified {
		t.Fatalf("unexpected operation report: %#v", opRes)
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/scicomp/sdp-pdhg-fvm2d", nil)
	requesttest.AddCSRF(t, app.CSRF, req)
	app.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/scicomp/sdp-pdhg-fvm2d = %d: %s", rec.Code, rec.Body.String())
	}

	var rep scicomppack.SDPPDHGFVM2DReport
	if err := json.Unmarshal(rec.Body.Bytes(), &rep); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if !rep.AllCertified ||
		rep.SDPVersion != "v0.2.0" ||
		rep.PDHGVersion != "v0.2.0" ||
		rep.FVMVersion != "v0.2.0" ||
		!rep.SDPKKTVerified ||
		!rep.CorrValidCorrelation ||
		!rep.SOSCertified ||
		!rep.PDHGLPConverged ||
		!rep.PDHGBoxQPConverged ||
		rep.PDHGTV2DPSNRGain <= 0 ||
		!rep.Euler2DPositivityVerified ||
		!rep.Euler2DConservationVerified ||
		!rep.SWE2DLakeAtRestCPropertyOK {
		t.Fatalf("unexpected Wave 9 scicomp report: %+v", rep)
	}
}
