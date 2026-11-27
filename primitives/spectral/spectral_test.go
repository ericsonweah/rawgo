package spectral

import (
	"reflect"
	"testing"
)

func TestSpectralFiedlerVectorAlgebraicConnectivityAndCheegerInequality(t *testing.T) {
	// Construct a 6-node barbell graph: two triangles {0,1,2} and {3,4,5} joined by a weak bridge (2,3) of weight 0.2
	g, err := NewWeightedGraph(6)
	if err != nil {
		t.Fatalf("NewWeightedGraph failed: %v", err)
	}
	// Triangle A: {0, 1, 2} with weight 2.0
	_ = g.AddUndirectedEdge(0, 1, 2.0)
	_ = g.AddUndirectedEdge(1, 2, 2.0)
	_ = g.AddUndirectedEdge(0, 2, 2.0)
	// Triangle B: {3, 4, 5} with weight 2.0
	_ = g.AddUndirectedEdge(3, 4, 2.0)
	_ = g.AddUndirectedEdge(4, 5, 2.0)
	_ = g.AddUndirectedEdge(3, 5, 2.0)
	// Weak bottleneck bridge (2, 3) with weight 0.2
	_ = g.AddUndirectedEdge(2, 3, 0.2)

	res, err := ComputeFiedlerBisection(g)
	if err != nil {
		t.Fatalf("ComputeFiedlerBisection failed: %v", err)
	}

	if res.AlgebraicConnectivity <= 0 {
		t.Fatalf("expected positive algebraic connectivity lambda_2 for connected graph, got %f", res.AlgebraicConnectivity)
	}
	if !res.CheegerSatisfied {
		t.Fatalf("expected Cheeger's inequality [%.4f <= %.4f <= %.4f] to hold",
			res.CheegerLowerBound, res.Conductance, res.CheegerUpperBound)
	}

	expectedA := []int{0, 1, 2}
	expectedB := []int{3, 4, 5}
	matchDirect := reflect.DeepEqual(res.PartitionA, expectedA) && reflect.DeepEqual(res.PartitionB, expectedB)
	matchFlipped := reflect.DeepEqual(res.PartitionA, expectedB) && reflect.DeepEqual(res.PartitionB, expectedA)
	if !matchDirect && !matchFlipped {
		t.Fatalf("expected spectral bisection to recover barbell clusters {0,1,2} and {3,4,5}, got A=%v B=%v",
			res.PartitionA, res.PartitionB)
	}
}
