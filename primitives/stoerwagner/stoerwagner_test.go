package stoerwagner

import "testing"

func TestComputeStoerWagnerMinCutClassic8VertexGraph(t *testing.T) {
	// Classic Stoer & Wagner (1997) 8-vertex benchmark graph with two tightly connected 4-cliques
	// bridged by edges (1,4) of weight 2 and (2,6) of weight 2 -> exact global min cut = 4.
	res, err := ComputeStoerWagnerMinCut(GlobalMinCutRequest{
		NumVertices: 8,
		Edges: []Edge{
			{U: 0, V: 1, Capacity: 2},
			{U: 0, V: 2, Capacity: 3},
			{U: 0, V: 3, Capacity: 3},
			{U: 1, V: 2, Capacity: 3},
			{U: 2, V: 3, Capacity: 2},
			{U: 1, V: 4, Capacity: 2}, // bridge 1
			{U: 2, V: 6, Capacity: 2}, // bridge 2
			{U: 4, V: 5, Capacity: 3},
			{U: 4, V: 6, Capacity: 2},
			{U: 4, V: 7, Capacity: 2},
			{U: 5, V: 6, Capacity: 1},
			{U: 5, V: 7, Capacity: 3},
			{U: 6, V: 7, Capacity: 3},
		},
	})
	if err != nil {
		t.Fatalf("ComputeStoerWagnerMinCut failed: %v", err)
	}
	if res.GlobalMinCutWeight != 4 {
		t.Fatalf("expected global min cut weight = 4, got %d", res.GlobalMinCutWeight)
	}
	if !res.PhaseCountVerified || !res.CutPartitionEqualityVerified || !res.DegreeUpperBoundVerified || !res.BruteForceCutMatchVerified {
		t.Fatalf("expected Stoer-Wagner invariants verified, got %+v", res)
	}
}
