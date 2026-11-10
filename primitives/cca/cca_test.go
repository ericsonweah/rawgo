package cca

import (
	"math"
	"testing"
)

func TestComputeCCALatentFactorsAndBiOrthogonality(t *testing.T) {
	// Generate two 2D views sharing two independent latent factors z1 (strong) and z2 (moderate)
	n := 60
	X := make([][]float64, n)
	Y := make([][]float64, n)
	for i := 0; i < n; i++ {
		tm := float64(i) / float64(n)
		z1 := math.Sin(2.0 * math.Pi * 3.0 * tm)
		z2 := math.Cos(2.0 * math.Pi * 7.0 * tm)
		n1 := 0.15 * math.Sin(2.0*math.Pi*13.0*tm)
		n2 := 0.45 * math.Cos(2.0*math.Pi*17.0*tm)
		X[i] = []float64{
			1.2*z1 + 0.3*z2,
			-0.4*z1 + 1.1*z2,
		}
		Y[i] = []float64{
			0.9*z1 - 0.2*z2 + n1,
			0.5*z1 + 0.8*z2 + n2,
		}
	}

	res, err := ComputeCCA(CCARequest{X: X, Y: Y})
	if err != nil {
		t.Fatalf("ComputeCCA failed: %v", err)
	}
	if !res.WithinViewOrthogonalVerified || !res.CrossViewCorrelationVerified {
		t.Fatalf("expected within-view and cross-view canonical variate bi-orthogonality, got %+v", res)
	}
	if res.CanonicalCorrelations[0] < 0.95 || res.WilksLambda <= 0 || res.WilksLambda >= 0.2 {
		t.Fatalf("expected leading canonical correlation > 0.95 and small Wilks' Lambda, got %+v", res)
	}
}
