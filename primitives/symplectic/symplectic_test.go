package symplectic

import (
	"math"
	"testing"
)

func TestSymplecticYoshida4Yoshida6ImplicitMidpointAndOrderScaling(t *testing.T) {
	q0, p0 := BuildEccentricKeplerBenchmark()
	twoPi := 2.0 * math.Pi

	// 1. Verify empirical 2nd, 4th, and 6th order convergence on eccentric Kepler orbit!
	vCoarse, err := Integrate(IntegrateRequest{System: "kepler", Method: "stormer_verlet", Q0: q0, P0: p0, StepSize: twoPi / 400.0, Steps: 400})
	if err != nil {
		t.Fatalf("stormer_verlet failed: %v", err)
	}
	y4Coarse, err := Integrate(IntegrateRequest{System: "kepler", Method: "yoshida4", Q0: q0, P0: p0, StepSize: twoPi / 400.0, Steps: 400})
	if err != nil {
		t.Fatalf("yoshida4 coarse failed: %v", err)
	}
	y4Fine, err := Integrate(IntegrateRequest{System: "kepler", Method: "yoshida4", Q0: q0, P0: p0, StepSize: twoPi / 800.0, Steps: 800})
	if err != nil {
		t.Fatalf("yoshida4 fine failed: %v", err)
	}
	y6Coarse, err := Integrate(IntegrateRequest{System: "kepler", Method: "yoshida6", Q0: q0, P0: p0, StepSize: twoPi / 400.0, Steps: 400})
	if err != nil {
		t.Fatalf("yoshida6 coarse failed: %v", err)
	}
	y6Fine, err := Integrate(IntegrateRequest{System: "kepler", Method: "yoshida6", Q0: q0, P0: p0, StepSize: twoPi / 800.0, Steps: 800})
	if err != nil {
		t.Fatalf("yoshida6 fine failed: %v", err)
	}

	for _, r := range []IntegrateResult{vCoarse, y4Coarse, y4Fine, y6Coarse, y6Fine} {
		if !r.OrderConditionsVerified || !r.SymplecticityVerified || !r.LiouvilleVolumeVerified || !r.TimeReversibilityVerified || !r.ShadowEnergyVerified {
			t.Fatalf("expected all geometric symplectic certificates true for %s, got %+v", r.Method, r)
		}
		if r.AngularMomentumDrift > 1e-12 {
			t.Fatalf("expected exact angular momentum conservation on Kepler for %s, got %v", r.Method, r.AngularMomentumDrift)
		}
	}

	// Verify order hierarchy: MaxEnergyDrift(yoshida6) << MaxEnergyDrift(yoshida4) << MaxEnergyDrift(verlet)
	if !(y6Coarse.MaxEnergyDrift < y4Coarse.MaxEnergyDrift*0.02 && y4Coarse.MaxEnergyDrift < vCoarse.MaxEnergyDrift*0.02) {
		t.Fatalf("expected strict 6th < 4th < 2nd order energy error hierarchy: verlet=%e, y4=%e, y6=%e",
			vCoarse.MaxEnergyDrift, y4Coarse.MaxEnergyDrift, y6Coarse.MaxEnergyDrift)
	}
	// Halving h reduces Yoshida-4 shadow energy drift by ~2^4 = 16x and Yoshida-6 by ~2^6 = 64x!
	ratio4 := y4Coarse.MaxEnergyDrift / y4Fine.MaxEnergyDrift
	ratio6 := y6Coarse.MaxEnergyDrift / y6Fine.MaxEnergyDrift
	if ratio4 < 13.0 || ratio6 < 50.0 {
		t.Fatalf("expected O(h^4) ratio >= 13 (got %v) and O(h^6) ratio >= 50 (got %v)", ratio4, ratio6)
	}

	// 2. Non-separable coupled Kerr oscillator via Gauss-Legendre Implicit Midpoint
	kerrRes, err := Integrate(IntegrateRequest{
		System:   "coupled_kerr",
		Method:   "implicit_midpoint",
		Q0:       []float64{1.0, -0.4},
		P0:       []float64{0.3, 0.8},
		StepSize: 0.02,
		Steps:    200,
	})
	if err != nil {
		t.Fatalf("coupled_kerr implicit_midpoint failed: %v", err)
	}
	if !kerrRes.SymplecticityVerified || !kerrRes.LiouvilleVolumeVerified || !kerrRes.TimeReversibilityVerified || kerrRes.MaxEnergyDrift > 1e-11 {
		t.Fatalf("expected implicit_midpoint to conserve quadratic/radial Kerr invariants and symplecticity, got %+v", kerrRes)
	}

	// 3. Hénon-Heiles galactic chaos Hamiltonian
	hhRes, err := Integrate(IntegrateRequest{
		System:   "henon_heiles",
		Method:   "yoshida6",
		Q0:       []float64{0.1, -0.2},
		P0:       []float64{0.15, 0.1},
		StepSize: 0.05,
		Steps:    300,
	})
	if err != nil || !hhRes.SymplecticityVerified || !hhRes.LiouvilleVolumeVerified || !hhRes.ShadowEnergyVerified {
		t.Fatalf("henon_heiles yoshida6 failed: %+v, err=%v", hhRes, err)
	}

	// 4. Negative check: applying explicit separable Yoshida-4 to non-separable coupled_kerr must error cleanly
	if _, err := Integrate(IntegrateRequest{
		System:   "coupled_kerr",
		Method:   "yoshida4",
		Q0:       []float64{1.0},
		P0:       []float64{0.5},
		StepSize: 0.05,
		Steps:    10,
	}); err == nil {
		t.Fatalf("expected error when applying separable yoshida4 to non-separable Hamiltonian")
	}
}
