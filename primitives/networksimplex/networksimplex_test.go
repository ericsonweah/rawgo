package networksimplex

import (
	"errors"
	"math/rand"
	"testing"
)

func TestGlobalSupplyChainAndNegativeCycleBenchmarks(t *testing.T) {
	res1, err := Solve(BuildGlobalSupplyChainCirculationBenchmark())
	if err != nil {
		t.Fatalf("Solve supply chain failed: %v", err)
	}
	if !res1.Feasible || !res1.FlowConservationVerified || !res1.SpanningTreeBasisVerified ||
		!res1.ComplementarySlacknessVerified || !res1.StrongDualityZeroGapVerified {
		t.Fatalf("supply chain certificates failed: %+v", res1)
	}
	if res1.PrimalMinCost != res1.DualMaxObjective {
		t.Fatalf("expected zero LP duality gap, primal=%d dual=%d", res1.PrimalMinCost, res1.DualMaxObjective)
	}

	res2, err := Solve(BuildNegativeCycleArbitrageCirculationBenchmark())
	if err != nil {
		t.Fatalf("Solve negative cycle circulation failed: %v", err)
	}
	if !res2.Feasible || res2.PrimalMinCost >= 0 || !res2.FlowConservationVerified ||
		!res2.SpanningTreeBasisVerified || !res2.ComplementarySlacknessVerified || !res2.StrongDualityZeroGapVerified {
		t.Fatalf("negative cycle circulation certificates failed: %+v", res2)
	}
}

func TestRandomizedDegenerateCirculationsStrongDuality(t *testing.T) {
	rng := rand.New(rand.NewSource(20261110))
	for trial := 0; trial < 45; trial++ {
		n := 6 + rng.Intn(6)
		// Construct a guaranteed-feasible random flow first, then perturb arcs and capacities!
		var arcs []Arc
		supplies := make([]int64, n)
		id := 1
		for u := 0; u < n; u++ {
			for v := 0; v < n; v++ {
				if u == v || rng.Float64() > 0.42 {
					continue
				}
				lo := int64(rng.Intn(3))
				fTrue := lo + int64(rng.Intn(8))
				up := fTrue + int64(rng.Intn(6))
				cost := int64(rng.Intn(25) - 10) // includes negative costs!
				arcs = append(arcs, Arc{
					ID:    id,
					From:  u,
					To:    v,
					Lower: lo,
					Upper: up,
					Cost:  cost,
				})
				supplies[u] += fTrue
				supplies[v] -= fTrue
				id++
			}
		}
		if len(arcs) == 0 {
			continue
		}
		res, err := Solve(CirculationRequest{
			NumVertices: n,
			Supplies:    supplies,
			Arcs:        arcs,
			BlockSize:   5,
		})
		if err != nil {
			t.Fatalf("trial %d failed unexpectedly: %v", trial, err)
		}
		if !res.Feasible || !res.FlowConservationVerified || !res.SpanningTreeBasisVerified ||
			!res.ComplementarySlacknessVerified || !res.StrongDualityZeroGapVerified {
			t.Fatalf("trial %d certificate failure: %+v", trial, res)
		}
	}
}

func TestInfeasibleCutDetection(t *testing.T) {
	_, err := Solve(CirculationRequest{
		NumVertices: 3,
		Supplies:    []int64{20, 0, -20},
		Arcs: []Arc{
			{ID: 1, From: 0, To: 1, Lower: 0, Upper: 10, Cost: 2},
			{ID: 2, From: 1, To: 2, Lower: 0, Upper: 10, Cost: 3},
		},
	})
	if !errors.Is(err, ErrInfeasibleNetwork) {
		t.Fatalf("expected ErrInfeasibleNetwork, got %v", err)
	}
}
