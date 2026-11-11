package spectral

import (
	"math"
	"testing"
)

func TestSolveGeneralizedLOBPCGNormalizedGraphSpectrum(t *testing.T) {
	// Generalized graph Laplacian pencil L x = lambda D x (equivalent to normalized Laplacian spectrum!)
	g, err := NewWeightedGraph(18)
	if err != nil {
		t.Fatalf("NewWeightedGraph failed: %v", err)
	}
	for i := 0; i < 18; i++ {
		_ = g.AddUndirectedEdge(i, (i+1)%18, 1.0+0.3*float64(i%3))
		_ = g.AddUndirectedEdge(i, (i+4)%18, 0.4)
	}
	L := g.CombinatorialLaplacian()
	D := make([][]float64, 18)
	for i := 0; i < 18; i++ {
		D[i] = make([]float64, 18)
		D[i][i] = g.Degrees[i]
	}

	rep, err := SolveGeneralizedLOBPCG(L, D, 4, 1e-10, 120)
	if err != nil {
		t.Fatalf("SolveGeneralizedLOBPCG failed: %v", err)
	}
	if !rep.MonotoneRitzTraceVerified || !rep.BOrthogonalityVerified || !rep.ResidualConvergenceVerified {
		t.Fatalf("unexpected spectral LOBPCG report: %+v", rep)
	}

	normVals, _ := JacobiSymmetricEigen(g.NormalizedLaplacian(), 80, 1e-14)
	for j := 0; j < 4; j++ {
		if math.Abs(rep.Eigenvalues[j]-normVals[j]) > 1e-8 {
			t.Fatalf("eigenvalue[%d] mismatch: LOBPCG=%.9f vs NormalizedLaplacian=%.9f", j, rep.Eigenvalues[j], normVals[j])
		}
	}
}
