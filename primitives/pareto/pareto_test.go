package pareto

import (
	"math"
	"testing"
)

func TestNSGA2SchafferParetoFrontHypervolumeAndSimulatedAnnealing(t *testing.T) {
	// 1. Schaffer N.1 bi-objective benchmark:
	// f1(x) = x^2, f2(x) = (x - 2)^2 for x in [-2, 4].
	// Pareto-optimal frontier is x in [0, 2], where f1 in [0, 4], f2 in [0, 4].
	// Theoretical continuous hypervolume relative to ref=[4, 4] is:
	// integral_{0}^{2} (4 - x^2) * d/dx((x-2)^2) dx = 16 - 8/3 = 13.333...
	pop, err := OptimizeNSGA2(
		[]float64{-2.0},
		[]float64{4.0},
		40,
		35,
		42,
		func(x []float64) []float64 {
			v := x[0]
			return []float64{v * v, (v - 2.0) * (v - 2.0)}
		},
	)
	if err != nil {
		t.Fatalf("OptimizeNSGA2 failed: %v", err)
	}

	var rank0 []Candidate
	for _, c := range pop {
		if c.Rank == 0 {
			rank0 = append(rank0, c)
			// Every rank-0 solution should lie inside or very close to the Pareto set [0, 2]
			if c.Variables[0] < -0.1 || c.Variables[0] > 2.1 {
				t.Fatalf("expected rank-0 solution in [0, 2], got x=%.4f", c.Variables[0])
			}
		}
	}
	if len(rank0) < 10 {
		t.Fatalf("expected diverse rank-0 Pareto frontier, got %d solutions", len(rank0))
	}

	hv := Hypervolume2D(rank0, [2]float64{4.0, 4.0})
	if hv < 11.5 || hv > 13.4 {
		t.Fatalf("expected 2D hypervolume near theoretical 13.33, got %.4f", hv)
	}

	// 2. Simulated Annealing on 2D non-convex Rastrigin function (global minimum at (0,0) with E=0)
	saRes, err := OptimizeSimulatedAnnealing(
		[]float64{-3.5, -3.5},
		[]float64{2.5, 2.5},
		15.0,
		0.996,
		2000,
		99,
		func(x []float64) float64 {
			sum := 20.0
			for _, xi := range x {
				sum += xi*xi - 10.0*math.Cos(2.0*math.Pi*xi)
			}
			return sum
		},
	)
	if err != nil {
		t.Fatalf("OptimizeSimulatedAnnealing failed: %v", err)
	}
	if saRes.BestEnergy > 0.25 {
		t.Fatalf("expected Simulated Annealing to approach Rastrigin global minimum 0, got %.4f at %v", saRes.BestEnergy, saRes.BestVariables)
	}
}
