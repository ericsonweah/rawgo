package lyapunov

import "testing"

func TestSolveLyapunovContinuousDiscreteAndH2Gramians(t *testing.T) {
	// 1. Continuous-time Hurwitz stable damped oscillator A = [[0, 1], [-2, -3]]
	contRes, err := SolveLyapunovAndGramians(LyapunovRequest{
		Mode: "continuous",
		A: [][]float64{
			{0, 1},
			{-2, -3},
		},
		B: [][]float64{
			{0},
			{1},
		},
		C: [][]float64{
			{1, 0},
		},
	})
	if err != nil {
		t.Fatalf("continuous Lyapunov solve failed: %v", err)
	}
	if !contRes.AsymptoticallyStable || !contRes.PositiveDefinite || contRes.ResidualFrobeniusNorm > 1e-11 {
		t.Fatalf("expected Hurwitz stable positive-definite P, got %+v", contRes)
	}
	if !contRes.H2DualGramianIdentityValid || contRes.H2NormFromControllability <= 0 {
		t.Fatalf("expected valid H2 dual Gramian identity Tr(C Wc C^T) == Tr(B^T Wo B), got %+v", contRes)
	}

	// 2. Discrete-time Schur stable system A = [[0.5, 0.2], [-0.1, 0.4]]
	discRes, err := SolveLyapunovAndGramians(LyapunovRequest{
		Mode: "discrete",
		A: [][]float64{
			{0.5, 0.2},
			{-0.1, 0.4},
		},
		B: [][]float64{
			{1},
			{0},
		},
		C: [][]float64{
			{1, 1},
		},
	})
	if err != nil {
		t.Fatalf("discrete Stein/Lyapunov solve failed: %v", err)
	}
	if !discRes.AsymptoticallyStable || !discRes.PositiveDefinite || !discRes.H2DualGramianIdentityValid {
		t.Fatalf("expected Schur stable discrete Lyapunov solution, got %+v", discRes)
	}
}
