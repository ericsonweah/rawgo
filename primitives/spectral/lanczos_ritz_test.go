package spectral

import (
	"math"
	"testing"
)

func TestComputeLanczosExtremalRitzPairsVsJacobi(t *testing.T) {
	g, err := NewWeightedGraph(8)
	if err != nil {
		t.Fatalf("NewWeightedGraph failed: %v", err)
	}
	for i := 0; i < 8; i++ {
		_ = g.AddUndirectedEdge(i, (i+1)%8, 1.0)
	}
	lap := g.CombinatorialLaplacian()
	fullVals, _ := JacobiSymmetricEigen(lap, 120, 1e-14)

	rep, err := ComputeLanczosExtremalRitzPairs(lap, 8, 0.5, 3.5)
	if err != nil {
		t.Fatalf("ComputeLanczosExtremalRitzPairs failed: %v", err)
	}
	if !rep.KrylovOrthonormalityVerified || !rep.RitzResidualIdentityVerified || !rep.SturmCountConsistencyVerified {
		t.Fatalf("unexpected Lanczos Ritz report: %+v", rep)
	}
	if math.Abs(rep.LargestRitzValue-fullVals[len(fullVals)-1]) > 1e-11 {
		t.Fatalf("expected largest Ritz %.12f, got %.12f", fullVals[len(fullVals)-1], rep.LargestRitzValue)
	}
}
