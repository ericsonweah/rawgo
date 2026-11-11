package main

import "testing"

func TestTrustRegionShowcase(t *testing.T) {
	out, err := runShowcase()
	if err != nil {
		t.Fatalf("runShowcase failed: %v", err)
	}
	if out.SaddleQuartic.NegativeCurvatureEscapes < 1 || !out.SaddleQuartic.SecondOrderCurvatureVerified {
		t.Fatalf("SaddleQuartic failed: %+v", out.SaddleQuartic)
	}
	if !out.ChainedRosenbrock.FirstOrderStationaryVerified || !out.ChainedRosenbrock.SecondOrderCurvatureVerified {
		t.Fatalf("ChainedRosenbrock failed: %+v", out.ChainedRosenbrock)
	}
}
