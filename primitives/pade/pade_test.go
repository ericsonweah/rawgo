package pade

import (
	"math"
	"testing"
)

func TestHigham13MatrixExponentialAndAnalyticContinuation(t *testing.T) {
	req := BuildStiffDampedOscillatorAndLogPadeBenchmark()
	res, err := Compute(req)
	if err != nil {
		t.Fatalf("Compute failed: %v", err)
	}
	if res.ScalingSquarings < 1 {
		t.Fatalf("expected scaling-and-squaring halvings s >= 1 on ||tA||_1 > theta_13, got s=%d (norm=%g)", res.ScalingSquarings, res.MatrixOneNorm)
	}
	if !res.InverseIdentityVerified || !res.LiouvilleJacobiVerified || !res.SemigroupIdentityVerified || !res.Phi1LinearODESolvedVerified {
		t.Fatalf("expected all 4 matrix exponential & phi_1 formal certificates, got %+v", res)
	}
	if res.Rational == nil || !res.Rational.OrderAccuracyVerified || !res.Rational.BeatsTaylorVerified {
		t.Fatalf("expected [4/4] Pade rational approximant to verify order accuracy and beat divergent Taylor at z=2, got %+v", res.Rational)
	}
	// At z=2.0 (outside ln(1+z) Taylor radius R=1), [4/4] Pade approximates ln(3) within < 2e-4 while degree-8 Taylor diverges > 5.0!
	if res.Rational.PadeAbsError > 2e-4 || res.Rational.TaylorAbsError < 4.0 {
		t.Fatalf("unexpected Pade vs Taylor analytic continuation errors: pade=%g taylor=%g", res.Rational.PadeAbsError, res.Rational.TaylorAbsError)
	}
	if math.Abs(res.Rational.WynnAcceleratedLimit-math.Log(3.0)) > 2e-4 {
		t.Fatalf("expected Wynn epsilon table to match diagonal Pade limit ln(3), got %g", res.Rational.WynnAcceleratedLimit)
	}
}

func TestPhi1SingularNilpotentMatrixAndRotationSO3(t *testing.T) {
	// Singular nilpotent Jordan block N = [[0, 2, 0], [0, 0, 3], [0, 0, 0]]:
	// exp(N) = [[1, 2, 3], [0, 1, 3], [0, 0, 1]], phi_1(N) = I + N/2 + N^2/6 = [[1, 1, 1], [0, 1, 1.5], [0, 0, 1]].
	nMat := [][]float64{
		{0, 2, 0},
		{0, 0, 3},
		{0, 0, 0},
	}
	v := []float64{1, 1, 1}
	w, err := Phi1Action(nMat, v)
	if err != nil {
		t.Fatalf("Phi1Action on singular Jordan matrix failed: %v", err)
	}
	want := []float64{3.0, 2.5, 1.0}
	for i := range want {
		if math.Abs(w[i]-want[i]) > 1e-13 {
			t.Fatalf("singular Phi1Action[%d] = %.15f, want %.15f", i, w[i], want[i])
		}
	}

	// Skew-symmetric so(3) generator K -> exp(K) in SO(3) (orthogonal R^T R = I, det = +1).
	kMat := [][]float64{
		{0, -1.2, 0.5},
		{1.2, 0, -0.8},
		{-0.5, 0.8, 0},
	}
	res, err := Compute(ComputeRequest{Matrix: kMat, TimeScale: 1.0})
	if err != nil {
		t.Fatalf("SO(3) Compute failed: %v", err)
	}
	if math.Abs(res.DetExpMatrix-1.0) > 1e-13 || !res.InverseIdentityVerified || !res.LiouvilleJacobiVerified {
		t.Fatalf("expected Lie algebra so(3) -> SO(3) det=1, got det=%g res=%+v", res.DetExpMatrix, res)
	}
}
