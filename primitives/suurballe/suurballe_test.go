package suurballe

import (
	"math"
	"testing"
)

func TestSuurballeProtectionTrapUncrossingAndOptimality(t *testing.T) {
	req := BuildSuurballeProtectionTrapBenchmark()
	res, err := SolveDisjointPair(req)
	if err != nil {
		t.Fatalf("SolveDisjointPair failed: %v", err)
	}
	if !res.FoundPair || res.MaxDisjointPaths != 2 {
		t.Fatalf("expected 2 vertex-disjoint paths, got %+v", res)
	}
	if math.Abs(res.TotalCost-10.0) > 1e-12 || math.Abs(res.GreedyDeletionTotalCost-21.0) > 1e-12 {
		t.Fatalf("expected Suurballe total cost 10 vs greedy trap cost 21, got suurballe=%g greedy=%g",
			res.TotalCost, res.GreedyDeletionTotalCost)
	}
	if res.SharedReversedArcsUncrossed != 1 {
		t.Fatalf("expected 1 reversed bridge arc uncrossed, got %d", res.SharedReversedArcsUncrossed)
	}
	if !res.ReducedCostsNonNegativeVerified || !res.DisjointnessVerified ||
		!res.PotentialTelescopingVerified || !res.BeatsOrMatchesGreedyVerified || !res.MengerOrOptimalityVerified {
		t.Fatalf("expected all Suurballe certificates verified, got %+v", res)
	}
}

func TestSuurballeEdgeVsVertexDisjointAndMengerSingleCut(t *testing.T) {
	// Bowtie pinch-point at vertex 2: 2 edge-disjoint paths exist, but only 1 internally vertex-disjoint path!
	edges := []DirectedArc{
		{From: 0, To: 1, Weight: 2},
		{From: 1, To: 2, Weight: 2},
		{From: 0, To: 2, Weight: 3},
		{From: 2, To: 3, Weight: 2},
		{From: 3, To: 4, Weight: 2},
		{From: 2, To: 4, Weight: 3},
	}
	edRes, err := SolveDisjointPair(DisjointPairRequest{
		NumVertices: 5, Source: 0, Sink: 4, Mode: "edge_disjoint", Edges: edges,
	})
	if err != nil || !edRes.FoundPair || math.Abs(edRes.TotalCost-14.0) > 1e-12 || !edRes.MengerOrOptimalityVerified {
		t.Fatalf("expected 2 edge-disjoint paths of cost 14, got err=%v res=%+v", err, edRes)
	}

	vdRes, err := SolveDisjointPair(DisjointPairRequest{
		NumVertices: 5, Source: 0, Sink: 4, Mode: "vertex_disjoint", Edges: edges,
	})
	if err != nil {
		t.Fatalf("vertex_disjoint SolveDisjointPair failed: %v", err)
	}
	if vdRes.FoundPair || vdRes.MaxDisjointPaths != 1 || vdRes.MengerCutCapacity != 1 || !vdRes.MengerOrOptimalityVerified {
		t.Fatalf("expected Menger vertex pinch-cut of capacity 1, got %+v", vdRes)
	}
}
