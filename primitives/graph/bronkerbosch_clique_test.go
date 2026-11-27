package graph

import (
	"math"
	"testing"
)

func TestEnumerateCliquesBronKerboschMoonMoser(t *testing.T) {
	// K_{3,3,3} Moon-Moser 9-vertex tripartite graph: 27 maximal cliques, omega=3, degeneracy=6
	var edges [][2]int
	for p1 := 0; p1 < 3; p1++ {
		for p2 := p1 + 1; p2 < 3; p2++ {
			for a := 0; a < 3; a++ {
				for b := 0; b < 3; b++ {
					edges = append(edges, [2]int{3*p1 + a, 3*p2 + b})
				}
			}
		}
	}
	weights := []float64{1, 5, 2, 1, 6, 3, 2, 7, 1}
	rep, err := EnumerateCliquesBronKerbosch(9, edges, weights)
	if err != nil {
		t.Fatalf("EnumerateCliquesBronKerbosch failed: %v", err)
	}
	if rep.MaximalCliqueCount != 27 || rep.CliqueNumberOmega != 3 || rep.Degeneracy != 6 || math.Abs(rep.MaxCliqueWeight-18.0) > 1e-9 {
		t.Fatalf("unexpected Moon-Moser report: %+v", rep)
	}
	if !rep.AllCliquesCompleteVerified || !rep.AllCliquesMaximalVerified ||
		!rep.DegeneracyBoundVerified || !rep.MaxWeightGlobalOptimumVerified {
		t.Fatalf("certificate failure: %+v", rep)
	}
}
