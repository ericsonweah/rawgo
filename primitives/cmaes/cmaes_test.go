package cmaes

import (
	"math"
	"testing"
)

func TestRotatedRosenbrockCMAESConvergence(t *testing.T) {
	res, err := Minimize(BuildRotatedRosenbrockCMAESBenchmark())
	if err != nil {
		t.Fatalf("Minimize rotated_rosenbrock failed: %v", err)
	}
	if res.BestFitness > 1e-8 {
		t.Fatalf("expected rotated Rosenbrock fitness <= 1e-8, got %e (gens=%d evals=%d)", res.BestFitness, res.Generations, res.FunctionEvaluations)
	}
	for i, xi := range res.BestX {
		if math.Abs(xi-1.0) > 1e-3 {
			t.Fatalf("expected BestX[%d] ~ 1.0, got %v", i, xi)
		}
	}
	if !res.WeightsNormalizedVerified || !res.CovarianceSPDVerified || !res.MonotoneBestFitnessVerified {
		t.Fatalf("certificates failed: %+v", res)
	}
}

func TestRotatedEllipsoidInverseHessianAdaptation(t *testing.T) {
	res, err := Minimize(BuildRotatedEllipsoidMetricBenchmark())
	if err != nil {
		t.Fatalf("Minimize rotated_ellipsoid failed: %v", err)
	}
	if res.BestFitness > 1e-9 {
		t.Fatalf("expected rotated ellipsoid fitness <= 1e-9, got %e", res.BestFitness)
	}
	if !res.InverseMetricAdaptedVerified {
		t.Fatalf("expected C to adapt to inverse Hessian metric; precondCond=%v covCond=%v", res.PreconditionedHessianCond, res.CovarianceConditionNumber)
	}
	if res.PreconditionedHessianCond <= 0 || res.PreconditionedHessianCond > 100.0 {
		t.Fatalf("expected preconditioned Hessian condition << 10000, got %v", res.PreconditionedHessianCond)
	}
}

func TestMultimodalRastriginIPOPAndBoxBounds(t *testing.T) {
	res, err := Minimize(BuildMultimodalRastriginIPOPBenchmark())
	if err != nil {
		t.Fatalf("Minimize rastrigin IPOP failed: %v", err)
	}
	if res.BestFitness > 1e-6 {
		t.Fatalf("expected IPOP-CMA-ES to locate global Rastrigin minimum <= 1e-6, got %e", res.BestFitness)
	}
	if !res.BoxFeasibleVerified || !res.CovarianceSPDVerified || !res.MonotoneBestFitnessVerified {
		t.Fatalf("certificates failed: %+v", res)
	}
}

func TestCustomNonSmoothL1PlusQuadraticFunc(t *testing.T) {
	// Minimize non-smooth objective f(x) = sum_i 0.25*|x_i - 2| + (x_i - 2)^2 with active box bound x_0 <= 1.5.
	res, err := MinimizeFunc(func(x []float64) float64 {
		var s float64
		for _, xi := range x {
			d := xi - 2.0
			s += 0.25*math.Abs(d) + d*d
		}
		return s
	}, MinimizeRequest{
		Dimension:        3,
		InitialMean:      []float64{0, 0, 0},
		InitialSigma:     0.7,
		PopulationLambda: 10,
		MaxGenerations:   350,
		LowerBounds:      []float64{-5, -5, -5},
		UpperBounds:      []float64{1.5, 5, 5},
		Seed:             99,
	})
	if err != nil {
		t.Fatalf("MinimizeFunc failed: %v", err)
	}
	if !res.BoxFeasibleVerified || math.Abs(res.BestX[0]-1.5) > 1e-3 || math.Abs(res.BestX[1]-2.0) > 1e-3 || math.Abs(res.BestX[2]-2.0) > 1e-3 {
		t.Fatalf("expected constrained optimum (1.5, 2.0, 2.0), got %v", res.BestX)
	}
}
