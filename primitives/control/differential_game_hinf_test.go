package control

import (
	"math"
	"testing"
)

func TestHInfinityDifferentialGameGARESaddleAndBisection(t *testing.T) {
	// Open-loop unstable 2-state plant (inverted-pendulum / flight pitch dynamics) with disturbance channel B2
	a := [][]float64{
		{0.0, 1.0},
		{1.5, -0.4},
	}
	b1 := [][]float64{
		{0.0},
		{1.0},
	}
	b2 := [][]float64{
		{0.3},
		{0.5},
	}
	q := [][]float64{
		{2.0, 0.0},
		{0.0, 1.0},
	}
	r := [][]float64{
		{1.0},
	}

	rep, err := SolveHInfinityGameARE(a, b1, b2, q, r, 2.0)
	if err != nil {
		t.Fatalf("SolveHInfinityGameARE(gamma=2.0) failed: %v", err)
	}
	if !rep.GAREResidualVerified || !rep.PositiveSemiDefiniteVerified || !rep.NominalHurwitzVerified || !rep.WorstCaseHurwitzVerified {
		t.Fatalf("expected verified GARE + PSD + Hurwitz certificates, got %+v", rep)
	}
	if !rep.SaddlePointInequalityVerified {
		t.Fatalf("expected RK4 minimax saddle inequality J(u*,w_sub)=%g < J*=%g (theo=%g) < J(u_sub,w*)=%g",
			rep.SuboptimalDisturbanceCost, rep.SaddleCostJStar, rep.TheoreticalSaddleValue, rep.SuboptimalControlCost)
	}
	if math.Abs(rep.SaddleCostJStar-rep.TheoreticalSaddleValue) > 1e-5 {
		t.Fatalf("expected RK4 saddle value %g to match x0^T X x0 = %g",
			rep.SaddleCostJStar, rep.TheoreticalSaddleValue)
	}

	// Below Bounded Real Lemma threshold (gamma = 0.25), disturbance authority overwhelms control
	if _, err := SolveHInfinityGameARE(a, b1, b2, q, r, 0.25); err != ErrInfeasibleHInfinityGamma {
		t.Fatalf("expected ErrInfeasibleHInfinityGamma at gamma=0.25, got %v", err)
	}

	// Synthesize minimal stabilizing attenuation threshold gamma* via Bounded Real Lemma bisection
	opt, err := SynthesizeOptimalHInfinityGamma(a, b1, b2, q, r, 0.1, 4.0, 32)
	if err != nil {
		t.Fatalf("SynthesizeOptimalHInfinityGamma failed: %v", err)
	}
	if !opt.BoundedRealThresholdVerified || !(opt.GammaStar > 0.4 && opt.GammaStar < 2.0) {
		t.Fatalf("unexpected gamma* synthesis report: %+v", opt)
	}
	if opt.BracketWidth > 1e-4 {
		t.Fatalf("expected tight gamma* bisection bracket, got width=%g", opt.BracketWidth)
	}
}

func BenchmarkHInfinityDifferentialGameGARE(b *testing.B) {
	a := [][]float64{
		{0.0, 1.0, 0.0},
		{0.0, -0.2, 1.0},
		{0.8, -1.1, -0.5},
	}
	b1 := [][]float64{
		{0.0},
		{0.5},
		{1.0},
	}
	b2 := [][]float64{
		{0.2},
		{0.3},
		{0.4},
	}
	q := [][]float64{
		{2.0, 0.0, 0.0},
		{0.0, 1.5, 0.0},
		{0.0, 0.0, 1.0},
	}
	r := [][]float64{{1.0}}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rep, err := SolveHInfinityGameARE(a, b1, b2, q, r, 2.5)
		if err != nil || !rep.SaddlePointInequalityVerified {
			b.Fatalf("unexpected error: %v", err)
		}
	}
}
