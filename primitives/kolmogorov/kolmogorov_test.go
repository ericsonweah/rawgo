package kolmogorov

import (
	"bytes"
	"testing"
)

func TestLZ76ComplexityCilibrasiVitanyiNCDAndRissanenMDL(t *testing.T) {
	// 1. Periodic string has much lower LZ76 complexity than pseudo-random high-entropy string
	periodic := bytes.Repeat([]byte("ABAB"), 16)
	highEnt := []byte("Q9#mK2!xP7$vL4@zR8&wN1%tY5^bF3*hJ6(dG0)cM9_qW2+eR7-uI4=oP8[aS3]")

	lzPer, err := ComputeLZ76Complexity(periodic)
	if err != nil {
		t.Fatalf("ComputeLZ76Complexity failed: %v", err)
	}
	lzEnt, err := ComputeLZ76Complexity(highEnt)
	if err != nil {
		t.Fatalf("ComputeLZ76Complexity failed: %v", err)
	}
	if lzPer.NormalizedComplexity >= lzEnt.NormalizedComplexity {
		t.Fatalf("expected periodic LZ complexity (%.4f) < high-entropy (%.4f)",
			lzPer.NormalizedComplexity, lzEnt.NormalizedComplexity)
	}

	// 2. Cilibrasi-Vitányi NCD: similar SQL query strings have smaller NCD than unrelated binary payload
	sqlA := []byte("SELECT id, email, created_at FROM users WHERE tenant_id = 'acme' ORDER BY created_at DESC LIMIT 50;")
	sqlB := []byte("SELECT id, email, updated_at FROM users WHERE tenant_id = 'acme' ORDER BY updated_at DESC LIMIT 50;")
	ncdSim, err := ComputeNormalizedCompressionDistance(sqlA, sqlB)
	if err != nil {
		t.Fatalf("ComputeNormalizedCompressionDistance failed: %v", err)
	}
	ncdDiff, err := ComputeNormalizedCompressionDistance(sqlA, highEnt)
	if err != nil {
		t.Fatalf("ComputeNormalizedCompressionDistance failed: %v", err)
	}
	if ncdSim.NCD >= ncdDiff.NCD {
		t.Fatalf("expected NCD(sqlA, sqlB)=%.4f < NCD(sqlA, highEnt)=%.4f", ncdSim.NCD, ncdDiff.NCD)
	}

	// 3. Rissanen MDL: true quadratic y = 1 + 2x + 3x^2 over 12 points selects degree 2 over degrees 0,1,3,4
	var xs, ys []float64
	for i := 0; i < 12; i++ {
		x := float64(i) * 0.5
		y := 1.0 + 2.0*x + 3.0*x*x
		xs = append(xs, x)
		ys = append(ys, y)
	}
	mdl, err := SelectPolynomialOrderMDL(xs, ys, 4)
	if err != nil {
		t.Fatalf("SelectPolynomialOrderMDL failed: %v", err)
	}
	if mdl.OptimalDegree != 2 {
		t.Fatalf("expected Rissanen MDL to select degree 2, got %d (%+v)", mdl.OptimalDegree, mdl)
	}
}
