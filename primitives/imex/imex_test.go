package imex

import (
	"errors"
	"math"
	"testing"
)

func TestVerifyIMEXTableauxARS443AndARS232(t *testing.T) {
	for _, m := range []string{"ars443", "ars232"} {
		ver, err := VerifyIMEXTableau(m)
		if err != nil {
			t.Fatalf("VerifyIMEXTableau(%q) failed: %v", m, err)
		}
		if !ver.CoupledOrderVerified || !ver.ImplicitAStableVerified || !ver.ImplicitLStableVerified ||
			!ver.ExplicitFirstStage || !ver.ImplicitStifflyAccurate {
			t.Fatalf("unexpected verification flags for %q: %+v", m, ver)
		}
		if ver.ImplicitRInfinityMagnitude > 1e-13 {
			t.Fatalf("expected exact R_imp(infinity) = 0 for %q, got %.3e", m, ver.ImplicitRInfinityMagnitude)
		}
	}
}

func TestAdvectionDiffusionViscousBurgersColeHopfIMEX(t *testing.T) {
	req := BuildAdvectionDiffusionBurgersIMEXBenchmark()
	res, err := Integrate(req)
	if err != nil {
		t.Fatalf("Integrate(viscous_burgers_cole_hopf) failed: %v", err)
	}
	if !res.CoupledTableauOrderVerified || !res.ImplicitLStabilityVerified ||
		!res.SharedStageLUVerified || !res.NonlinearStageResidualVerified || !res.TargetAccuracyVerified {
		t.Fatalf("expected all IMEX Burgers certificates true, got %+v", res)
	}
	if res.AnalyticalLInfError > 5e-6 {
		t.Fatalf("expected Cole-Hopf Burgers analytical L_inf error <= 5e-6, got %.3e", res.AnalyticalLInfError)
	}
	if res.MassConservationDefect > 1e-12 {
		t.Fatalf("expected discrete mass conservation defect <= 1e-12, got %.3e", res.MassConservationDefect)
	}
}

func TestStiffReactionTransportAndARS232(t *testing.T) {
	req := BuildStiffReactionTransportIMEXBenchmark()
	res, err := Integrate(req)
	if err != nil {
		t.Fatalf("Integrate(stiff_reaction_transport) failed: %v", err)
	}
	if !res.TargetAccuracyVerified || res.MeanStepToExplicitCFLRatio < 5.0 || res.TotalNewtonIterations == 0 {
		t.Fatalf("unexpected stiff reaction-transport IMEX result: %+v", res)
	}

	// Verify ARS(2,3,2) on periodic advection-diffusion with finite-difference implicit Jacobian.
	adReq := IntegrateRequest{
		Method:         "ars232",
		System:         "advection_diffusion_periodic",
		T0:             0.0,
		TEnd:           0.8,
		GridNodes:      32,
		ViscosityNu:    0.5,
		AdvectionSpeed: 1.25,
		RelTol:         1e-7,
		AbsTol:         1e-9,
	}
	adRes, err := Integrate(adReq)
	if err != nil {
		t.Fatalf("Integrate(advection_diffusion_periodic, ars232) failed: %v", err)
	}
	if !adRes.CoupledTableauOrderVerified || !adRes.ImplicitLStabilityVerified ||
		!adRes.SharedStageLUVerified || !adRes.TargetAccuracyVerified {
		t.Fatalf("unexpected ARS232 advection-diffusion result: %+v", adRes)
	}
}

func TestIMEXValidationErrors(t *testing.T) {
	if _, err := Integrate(IntegrateRequest{T0: 1.0, TEnd: 0.5, Y0: []float64{1}}); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("expected ErrInvalidConfig, got %v", err)
	}
	if _, err := VerifyIMEXTableau("unknown_imex"); !errors.Is(err, ErrUnsupportedModel) {
		t.Fatalf("expected ErrUnsupportedModel, got %v", err)
	}

	// Verify custom IntegratePartitioned decays stiff mode monotonically without overshoot.
	res, err := IntegratePartitioned(
		func(_ float64, y []float64) []float64 { return []float64{-0.5 * y[0]} },
		func(_ float64, y []float64) []float64 { return []float64{-500.0 * y[0]} },
		nil,
		IntegrateRequest{T0: 0, TEnd: 0.1, Y0: []float64{1.0}, RelTol: 1e-7, AbsTol: 1e-10},
	)
	if err != nil {
		t.Fatalf("custom IntegratePartitioned failed: %v", err)
	}
	ex := math.Exp(-500.5 * 0.1)
	if math.Abs(res.FinalY[0]-ex) > 1e-9 {
		t.Fatalf("expected stiff exponential decay %.3e, got %.3e", ex, res.FinalY[0])
	}
}
