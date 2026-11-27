package rk45

import (
	"math"
	"testing"
)

func TestDOPRI5HarmonicQuarticExactnessAndKepler(t *testing.T) {
	// 1. Undamped harmonic oscillator with exact closed-form comparison + dense output
	res, err := Integrate(IntegrateRequest{
		System:           "harmonic",
		T0:               0.0,
		TEnd:             2.0 * math.Pi,
		Y0:               []float64{1.0, 0.0},
		Params:           []float64{2.0, 0.0},
		AbsTol:           1e-11,
		RelTol:           1e-10,
		DenseSampleCount: 25,
	})
	if err != nil {
		t.Fatalf("Integrate(harmonic) failed: %v", err)
	}
	if !res.ButcherTableauOrder5Verified || !res.FSALPropertyVerified || !res.LocalTruncationBoundVerified || !res.DenseHermiteC1ContinuityVerified || !res.AnalyticalOrInvariantVerified {
		t.Fatalf("verification certificates failed: %+v", res)
	}
	if res.AnalyticalReferenceError > 1e-9 {
		t.Fatalf("expected global analytical error <= 1e-9, got %.3e", res.AnalyticalReferenceError)
	}
	if len(res.DensePoints) != 25 {
		t.Fatalf("expected 25 dense sample points, got %d", len(res.DensePoints))
	}

	// Verify mid-interval dense output accuracy at tau = pi/3 (cos(2*pi/3) = -0.5, -2*sin(2*pi/3) = -sqrt(3))
	midY, err := res.EvaluateAt(math.Pi / 3.0)
	if err != nil {
		t.Fatalf("EvaluateAt failed: %v", err)
	}
	if math.Abs(midY[0]-(-0.5)) > 1e-7 || math.Abs(midY[1]-(-math.Sqrt(3.0))) > 1e-7 {
		t.Fatalf("dense output at pi/3 inaccurate: got %v", midY)
	}

	// 2. Quartic polynomial reproduction test: dy/dt = 4*t^3, y(0) = 0 => y(t) = t^4
	// DOPRI5(4) 5th-order step AND 4th-order quartic dense output must reproduce t^4 to machine precision!
	qRes, err := IntegrateFunc(func(t float64, _ []float64) []float64 {
		return []float64{4.0 * t * t * t}
	}, IntegrateRequest{
		T0:          0.0,
		TEnd:        2.0,
		Y0:          []float64{0.0},
		InitialStep: 1.0,
		MaxStep:     1.0,
		AbsTol:      1e-12,
		RelTol:      1e-12,
	})
	if err != nil {
		t.Fatalf("quartic ODE failed: %v", err)
	}
	for _, tau := range []float64{0.25, 0.5, 0.75, 1.37, 1.85, 2.0} {
		yv, err := qRes.EvaluateAt(tau)
		if err != nil {
			t.Fatalf("EvaluateAt(%v) failed: %v", tau, err)
		}
		want := tau * tau * tau * tau
		if math.Abs(yv[0]-want) > 1e-13 {
			t.Fatalf("expected machine-exact quartic dense output at tau=%v: got %.16f, want %.16f", tau, yv[0], want)
		}
	}

	// 3. Eccentric Kepler 2-body orbit (e = 0.6) exercising adaptive PI step control & orbital invariants
	ecc := 0.6
	kep, err := Integrate(IntegrateRequest{
		System: "kepler",
		T0:     0.0,
		TEnd:   2.0 * math.Pi,
		Y0:     []float64{1.0 - ecc, 0.0, 0.0, math.Sqrt((1.0 + ecc) / (1.0 - ecc))},
		Params: []float64{1.0},
		AbsTol: 1e-10,
		RelTol: 1e-9,
	})
	if err != nil {
		t.Fatalf("Integrate(kepler) failed: %v", err)
	}
	if !kep.AnalyticalOrInvariantVerified || !kep.FSALPropertyVerified || kep.MaxAcceptedStep <= kep.MinAcceptedStep {
		t.Fatalf("expected adaptive Kepler integration with conserved invariants, got %+v", kep)
	}
}

func TestDOPRI5VanDerPolRejectionsAndValidationErrors(t *testing.T) {
	// Start with an intentionally oversized initial step on nonlinear Van der Pol (mu=5) to exercise step rejections + PI recovery
	vdp, err := Integrate(IntegrateRequest{
		System:      "vanderpol",
		T0:          0.0,
		TEnd:        10.0,
		Y0:          []float64{2.0, 0.0},
		Params:      []float64{5.0},
		InitialStep: 1.5,
		AbsTol:      1e-8,
		RelTol:      1e-7,
	})
	if err != nil {
		t.Fatalf("vanderpol failed: %v", err)
	}
	if vdp.StepsRejected == 0 || !vdp.FSALPropertyVerified || !vdp.DenseHermiteC1ContinuityVerified {
		t.Fatalf("expected step rejections + verified FSAL & C1 continuity on Van der Pol, got %+v", vdp)
	}

	if _, err := Integrate(IntegrateRequest{System: "harmonic", T0: 1.0, TEnd: 0.5, Y0: []float64{1, 0}}); err == nil {
		t.Fatal("expected error when t_end <= t0")
	}
	if _, err := Integrate(IntegrateRequest{System: "unknown", T0: 0, TEnd: 1, Y0: []float64{1}}); err == nil {
		t.Fatal("expected error for unknown system")
	}
	if _, err := IntegrateFunc(nil, IntegrateRequest{T0: 0, TEnd: 1, Y0: []float64{1}}); err == nil {
		t.Fatal("expected error for nil VectorField")
	}
}
