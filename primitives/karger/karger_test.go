package karger

import (
	"math"
	"reflect"
	"testing"
)

func TestKargerSteinBarbellAndBasicContraction(t *testing.T) {
	n, edges := BuildBarbellBridgeBenchmark()

	res, err := ComputeGlobalMinCut(MinCutRequest{
		NumVertices: n,
		Edges:       edges,
		Algorithm:   "karger_stein",
		Seed:        42,
	})
	if err != nil {
		t.Fatalf("ComputeGlobalMinCut(karger_stein) failed: %v", err)
	}
	if math.Abs(res.MinCutWeight-3.0) > 1e-9 {
		t.Fatalf("expected global min-cut weight 3.0, got %.12f", res.MinCutWeight)
	}
	if !res.PartitionValidVerified || !res.CutCapacityExactVerified || !res.DegreeUpperBoundVerified || !res.StoerWagnerMatchVerified {
		t.Fatalf("verification certificates failed: %+v", res)
	}
	wantA := []int{0, 1, 2, 3, 4}
	wantB := []int{5, 6, 7, 8, 9}
	if !reflect.DeepEqual(res.SideA, wantA) || !reflect.DeepEqual(res.SideB, wantB) {
		t.Fatalf("unexpected cut partition: SideA=%v SideB=%v", res.SideA, res.SideB)
	}
	if res.RecursiveBranchesCount <= res.TrialsExecuted {
		t.Fatalf("expected Karger-Stein recursive branching for N=10, got branches=%d trials=%d", res.RecursiveBranchesCount, res.TrialsExecuted)
	}

	// Verify basic Karger contraction also recovers the exact global min-cut with high-probability amplification
	resBasic, err := ComputeGlobalMinCut(MinCutRequest{
		NumVertices: n,
		Edges:       edges,
		Algorithm:   "karger",
		Trials:      120,
		Seed:        99,
	})
	if err != nil {
		t.Fatalf("ComputeGlobalMinCut(karger) failed: %v", err)
	}
	if math.Abs(resBasic.MinCutWeight-3.0) > 1e-9 || !resBasic.StoerWagnerMatchVerified {
		t.Fatalf("basic Karger contraction failed to match 3.0: %+v", resBasic)
	}
}

func TestKargerDisconnectedAndValidationErrors(t *testing.T) {
	// Disconnected graph on 4 vertices ({0,1} and {2,3}) -> exact global min cut = 0
	disc, err := ComputeGlobalMinCut(MinCutRequest{
		NumVertices: 4,
		Edges: []WeightedEdge{
			{U: 0, V: 1, Weight: 5.0},
			{U: 2, V: 3, Weight: 7.0},
		},
	})
	if err != nil {
		t.Fatalf("disconnected graph failed: %v", err)
	}
	if disc.MinCutWeight != 0 || !disc.PartitionValidVerified || !disc.CutCapacityExactVerified || !disc.StoerWagnerMatchVerified {
		t.Fatalf("expected verified 0 min-cut on disconnected graph, got %+v", disc)
	}

	if _, err := ComputeGlobalMinCut(MinCutRequest{NumVertices: 1}); err == nil {
		t.Fatal("expected error for NumVertices < 2")
	}
	if _, err := ComputeGlobalMinCut(MinCutRequest{NumVertices: 3, Algorithm: "unknown"}); err == nil {
		t.Fatal("expected error for unsupported algorithm")
	}
	if _, err := ComputeGlobalMinCut(MinCutRequest{
		NumVertices: 3,
		Edges:       []WeightedEdge{{U: 0, V: 5, Weight: 1.0}},
	}); err == nil {
		t.Fatal("expected error for out-of-bounds edge")
	}
	if _, err := ComputeGlobalMinCut(MinCutRequest{
		NumVertices: 3,
		Edges:       []WeightedEdge{{U: 0, V: 1, Weight: -2.0}},
	}); err == nil {
		t.Fatal("expected error for negative edge weight")
	}
}
