package bronkerbosch

import (
	"math"
	"testing"
)

func TestMoonMoserExtremalMaximalCliques(t *testing.T) {
	// K_{3,3,3}: n=9 -> 3^(9/3) = 27 maximal cliques, omega=3, degeneracy=6, chi=3
	res9, err := Solve(BuildMoonMoser3n3Benchmark())
	if err != nil {
		t.Fatalf("Moon-Moser K_{3,3,3} Solve failed: %v", err)
	}
	if res9.MaximalCliqueCount != 27 || res9.CliqueNumberOmega != 3 || res9.Degeneracy != 6 || res9.DSATURChromaticBound != 3 {
		t.Fatalf("unexpected K_{3,3,3} metrics: count=%d omega=%d deg=%d chi=%d",
			res9.MaximalCliqueCount, res9.CliqueNumberOmega, res9.Degeneracy, res9.DSATURChromaticBound)
	}
	if !res9.AllCliquesCompleteVerified || !res9.AllCliquesMaximalVerified ||
		!res9.DegeneracyBoundVerified || !res9.MaxWeightGlobalOptimumVerified || !res9.ChromaticUpperBoundVerified {
		t.Fatalf("K_{3,3,3} certificate failure: %+v", res9)
	}

	// K_{3,3,3,3}: n=12 -> 3^(12/3) = 81 maximal cliques, omega=4, degeneracy=9, chi=4
	res12, err := Solve(BuildMoonMoserGraph(4))
	if err != nil {
		t.Fatalf("Moon-Moser K_{3,3,3,3} Solve failed: %v", err)
	}
	if res12.MaximalCliqueCount != 81 || res12.CliqueNumberOmega != 4 || res12.Degeneracy != 9 {
		t.Fatalf("unexpected K_{3,3,3,3} metrics: count=%d omega=%d deg=%d",
			res12.MaximalCliqueCount, res12.CliqueNumberOmega, res12.Degeneracy)
	}
	if !res12.AllCliquesCompleteVerified || !res12.AllCliquesMaximalVerified || !res12.MaxWeightGlobalOptimumVerified {
		t.Fatalf("K_{3,3,3,3} certificate failure: %+v", res12)
	}
}

func TestWeightedComplementIndependentSetBenchmark(t *testing.T) {
	res, err := Solve(BuildWeightedComplementIndependentSetBenchmark())
	if err != nil {
		t.Fatalf("Weighted MWIS complement Solve failed: %v", err)
	}
	// Maximum-cardinality clique has size 5 (weight 21.0), whereas maximum-weight clique {1,4,8,12} has size 4 and weight 29.5!
	if res.CliqueNumberOmega != 5 {
		t.Fatalf("expected omega=5, got %d (%v)", res.CliqueNumberOmega, res.MaximumCardinalityClique)
	}
	if res.MaxWeightClique.Size != 4 || math.Abs(res.MaxWeightClique.Weight-29.5) > 1e-9 {
		t.Fatalf("expected max-weight clique size=4 weight=29.5, got %+v", res.MaxWeightClique)
	}
	if res.ColorBoundPrunes == 0 {
		t.Fatalf("expected weighted coloring upper bound to prune search branches")
	}
	if !res.AllCliquesCompleteVerified || !res.AllCliquesMaximalVerified ||
		!res.DegeneracyBoundVerified || !res.MaxWeightGlobalOptimumVerified || !res.ChromaticUpperBoundVerified {
		t.Fatalf("certificate failure on weighted MWIS benchmark: %+v", res)
	}
}

func TestMultiWordGraphAbove64Vertices(t *testing.T) {
	// 70-vertex graph (> 64 bits -> exercises multi-word uint64 bitsets!) with embedded K_6 clique {10,20,30,40,50,65}
	const n = 70
	cliqueNodes := []int{10, 20, 30, 40, 50, 65}
	var edges []Edge
	for i := 0; i < n-1; i++ {
		edges = append(edges, Edge{U: i, V: i + 1})
	}
	for a := 0; a < len(cliqueNodes); a++ {
		for b := a + 1; b < len(cliqueNodes); b++ {
			edges = append(edges, Edge{U: cliqueNodes[a], V: cliqueNodes[b]})
		}
	}
	res, err := Solve(SolveRequest{NumVertices: n, Edges: edges})
	if err != nil {
		t.Fatalf("70-vertex Solve failed: %v", err)
	}
	if res.CliqueNumberOmega != 6 || !res.AllCliquesCompleteVerified || !res.AllCliquesMaximalVerified || !res.MaxWeightGlobalOptimumVerified {
		t.Fatalf("unexpected 70-vertex result: omega=%d %+v", res.CliqueNumberOmega, res)
	}
}
