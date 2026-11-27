package chuliu

import (
	"errors"
	"math"
	"testing"
)

func TestNestedCycleChuLiuEdmondsAndFulkersonStrongDuality(t *testing.T) {
	req := BuildNestedCycleArborescenceBenchmark()
	res, err := Solve(req)
	if err != nil {
		t.Fatalf("Solve failed: %v", err)
	}
	if !res.SpanningArborescenceVerified {
		t.Fatalf("expected valid rooted spanning arborescence: %+v", res)
	}
	if res.CyclesContracted < 2 || res.ContractionLevels < 3 {
		t.Fatalf("expected nested multi-level cycle contractions, got levels=%d cycles=%d", res.ContractionLevels, res.CyclesContracted)
	}
	if !res.FulkersonDualFeasibilityVerified || !res.FulkersonStrongDualityVerified {
		t.Fatalf("expected Fulkerson dual feasibility & strong duality: gap=%e maxViol=%e", res.DualityGapAbs, res.MaxDualConstraintViolation)
	}
	if !res.BruteForceGlobalOptimumVerified || res.BruteForceArborescencesChecked == 0 {
		t.Fatalf("expected brute-force global optimum agreement: checked=%d min=%v got=%v", res.BruteForceArborescencesChecked, res.BruteForceMinWeight, res.TotalWeight)
	}
	// Optimal arborescence: 0->1 (10), 1->2 (2), 2->3 (3), 3->4 (4), 4->5 (2) => 21
	if math.Abs(res.TotalWeight-21.0) > 1e-12 {
		t.Fatalf("expected optimal arborescence weight 21.0, got %.12f", res.TotalWeight)
	}
}

func TestNegativeArcWeightsAndRandomizedBruteForceOracle(t *testing.T) {
	// Chu-Liu / Edmonds handles arbitrary negative arc weights natively!
	var state uint64 = 0x517cc1b727220a95
	nextRand := func() float64 {
		state ^= state << 13
		state ^= state >> 7
		state ^= state << 17
		return float64(int64(state%2000)-800) / 10.0 // weights in [-80.0, +119.9]
	}

	for trial := 0; trial < 12; trial++ {
		n := 5
		root := trial % n
		var arcs []Arc
		id := 1
		for u := 0; u < n; u++ {
			for v := 0; v < n; v++ {
				if u == v {
					continue
				}
				if (int(state)+u*7+v*13)%3 != 0 || u == root {
					arcs = append(arcs, Arc{ID: id, From: u, To: v, Weight: nextRand()})
					id++
				}
			}
		}
		res, err := Solve(SolveRequest{
			NumVertices:        n,
			Root:               root,
			Arcs:               arcs,
			VerifyByBruteForce: true,
		})
		if err != nil {
			t.Fatalf("trial %d failed: %v", trial, err)
		}
		if !res.SpanningArborescenceVerified || !res.FulkersonStrongDualityVerified || !res.BruteForceGlobalOptimumVerified {
			t.Fatalf("trial %d invariant failure: %+v", trial, res)
		}
	}
}

func TestUnreachableAndInvalidInputs(t *testing.T) {
	_, err := Solve(SolveRequest{
		NumVertices: 4,
		Root:        0,
		Arcs: []Arc{
			{From: 0, To: 1, Weight: 3},
			{From: 2, To: 3, Weight: 2},
		},
	})
	if !errors.Is(err, ErrUnreachableVertices) {
		t.Fatalf("expected ErrUnreachableVertices, got %v", err)
	}

	if _, err := Solve(SolveRequest{NumVertices: 0, Root: 0}); !errors.Is(err, ErrInvalidGraph) {
		t.Fatalf("expected ErrInvalidGraph, got %v", err)
	}
}
