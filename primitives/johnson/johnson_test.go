package johnson

import (
	"math"
	"testing"
)

func TestJohnsonAPSPAndKarpMinMeanCycle(t *testing.T) {
	req := BuildJohnsonSparseNegativeBenchmark()
	res, err := SolveAPSP(req)
	if err != nil {
		t.Fatalf("SolveAPSP failed: %v", err)
	}
	if res.HasNegativeCycle {
		t.Fatalf("expected no negative cycle on benchmark")
	}
	if !res.ReducedCostsNonNegativeVerified || !res.BellmanOptimalityVerified || !res.KarpSignConsistencyVerified || !res.FloydWarshallMatchVerified {
		t.Fatalf("expected all Johnson APSP certificates verified, got %+v", res)
	}
	// Path 0 -> 4 (-4) -> 5 (-2) -> 2 (+3) -> 1 (+4) -> 3 (+1) gives d(0,2) = -3, d(0,1) = 1, d(0,3) = 2
	if math.Abs(res.Distances[0][2]-(-3.0)) > 1e-11 {
		t.Fatalf("expected d(0,2) = -3, got %g", res.Distances[0][2])
	}
	path := ReconstructShortestPath(res, 0, 2)
	if len(path) != 4 || path[0] != 0 || path[1] != 4 || path[2] != 5 || path[3] != 2 {
		t.Fatalf("expected shortest path [0 4 5 2], got %v", path)
	}
	// Cycle 1 -> 3 (1) -> 2 (-5) -> 1 (4) has weight 0 and length 3 => mu*(G) = 0.0!
	if math.Abs(res.KarpMinMeanCycleWeight-0.0) > 1e-11 {
		t.Fatalf("expected zero-weight cycle 1->3->2->1 to give Karp mu* = 0, got %g", res.KarpMinMeanCycleWeight)
	}
}

func TestJohnsonNegativeCycleWitnessAndKarpNegativeMean(t *testing.T) {
	req := APSPRequest{
		NumVertices: 4,
		Edges: []DirectedEdge{
			{From: 0, To: 1, Weight: 2},
			{From: 1, To: 2, Weight: -6},
			{From: 2, To: 3, Weight: 2},
			{From: 3, To: 1, Weight: 1}, // cycle 1 -> 2 -> 3 -> 1 has weight -3, mean -1.0
		},
	}
	res, err := SolveAPSP(req)
	if err != nil {
		t.Fatalf("SolveAPSP failed: %v", err)
	}
	if !res.HasNegativeCycle || !res.NegativeCycleWitnessVerified || !res.KarpSignConsistencyVerified {
		t.Fatalf("expected verified negative cycle witness and Karp negative mean, got %+v", res)
	}
	if math.Abs(res.KarpMinMeanCycleWeight-(-1.0)) > 1e-11 {
		t.Fatalf("expected Karp mu* = -1.0, got %g", res.KarpMinMeanCycleWeight)
	}
}
