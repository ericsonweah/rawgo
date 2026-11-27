package ode

import "testing"

func TestMatrixExponentialPade13AndExactLinearODE(t *testing.T) {
	a := [][]float64{
		{-12.0, 18.0, 2.5, -1.0},
		{-18.0, -12.0, 0.0, 3.0},
		{0.0, 0.0, -0.4, 6.0},
		{0.0, 0.0, -6.0, -0.4},
	}
	y0 := []float64{1.0, 0.0, 0.5, 0.0}
	src := []float64{1.0, 0.5, -0.25, 0.75}
	rep, err := MatrixExponentialPade13(a, 0.5, y0, src)
	if err != nil {
		t.Fatalf("MatrixExponentialPade13 failed: %v", err)
	}
	if rep.ScalingSquarings < 1 || !rep.InverseIdentityVerified || !rep.LiouvilleJacobiVerified || !rep.Phi1LinearODESolvedVerified || len(rep.PropagatedState) != 4 {
		t.Fatalf("unexpected PadeExpmReport: %+v", rep)
	}
}
