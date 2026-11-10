package chordal

import "testing"

func TestLexBFSChordalRecognitionMaximalCliqueTreeAndExactColoring(t *testing.T) {
	// 1. Chordal graph: 4-clique {0,1,2,3} glued along triangle {1,2,3} to {1,2,3,4}
	chordalEdges := []Edge{
		{U: 0, V: 1}, {U: 0, V: 2}, {U: 0, V: 3},
		{U: 1, V: 2}, {U: 1, V: 3}, {U: 2, V: 3},
		{U: 4, V: 1}, {U: 4, V: 2}, {U: 4, V: 3},
	}
	rep, err := AnalyzeChordalGraph(5, chordalEdges)
	if err != nil {
		t.Fatalf("AnalyzeChordalGraph failed: %v", err)
	}
	if !rep.IsChordal || rep.CliqueNumberOmega != 4 || rep.ChromaticNumberChi != 4 {
		t.Fatalf("expected chordal graph with omega=4, chi=4, got %+v", rep)
	}
	if len(rep.MaximalCliques) != 2 || len(rep.CliqueTreeEdges) != 1 || len(rep.CliqueTreeEdges[0].Separator) != 3 {
		t.Fatalf("expected 2 maximal 4-cliques joined by size-3 separator, got %+v", rep)
	}

	// 2. Non-chordal graph: chordless 4-cycle C_4 (0-1-2-3-0)
	c4Edges := []Edge{
		{U: 0, V: 1}, {U: 1, V: 2}, {U: 2, V: 3}, {U: 3, V: 0},
	}
	repC4, err := AnalyzeChordalGraph(4, c4Edges)
	if err != nil {
		t.Fatalf("AnalyzeChordalGraph on C4 failed: %v", err)
	}
	if repC4.IsChordal || len(repC4.WitnessNonClique) == 0 {
		t.Fatalf("expected C4 to be rejected as non-chordal with witness, got %+v", repC4)
	}
}
