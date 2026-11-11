package main

import "testing"

func TestCMAESShowcase(t *testing.T) {
	out, err := runShowcase()
	if err != nil {
		t.Fatalf("runShowcase failed: %v", err)
	}
	if out.RotatedRosenbrock.BestFitness > 1e-8 || !out.RotatedRosenbrock.CovarianceSPDVerified {
		t.Fatalf("RotatedRosenbrock failed: %+v", out.RotatedRosenbrock)
	}
	if !out.RotatedEllipsoid.InverseMetricAdaptedVerified {
		t.Fatalf("RotatedEllipsoid metric adaptation failed: %+v", out.RotatedEllipsoid)
	}
	if out.RastriginIPOP.BestFitness > 1e-6 || !out.RastriginIPOP.BoxFeasibleVerified {
		t.Fatalf("RastriginIPOP failed: %+v", out.RastriginIPOP)
	}
}
