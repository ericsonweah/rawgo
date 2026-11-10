package tutte

import (
	"math"
	"testing"
)

func TestAnalyzeTutteK4AndC4(t *testing.T) {
	// Complete graph K_4 has 4^(4-2) = 16 spanning trees, 4! = 24 acyclic orientations,
	// and P_{K_4}(4) = 4*3*2*1 = 24 proper 4-colorings.
	k4Edges := []Edge{
		{0, 1}, {0, 2}, {0, 3},
		{1, 2}, {1, 3}, {2, 3},
	}
	resK4, err := AnalyzeTutte(Config{
		NumVertices:     4,
		Edges:           k4Edges,
		EdgeReliability: 0.9,
		ColorCountK:     4,
	})
	if err != nil {
		t.Fatalf("AnalyzeTutte K4 failed: %v", err)
	}
	if resK4.SpanningTrees != 16 {
		t.Fatalf("expected 16 spanning trees for K4, got %d", resK4.SpanningTrees)
	}
	if resK4.AcyclicOrientations != 24 {
		t.Fatalf("expected 24 acyclic orientations for K4, got %d", resK4.AcyclicOrientations)
	}
	if resK4.ChromaticColoringsK != 24 {
		t.Fatalf("expected 24 proper 4-colorings for K4, got %d", resK4.ChromaticColoringsK)
	}

	// Cycle C_4 with edge operational probability p = 0.8:
	// R_{C_4}(p) = p^4 + 4 p^3 (1-p) = 0.4096 + 4*0.512*0.2 = 0.8192
	c4Edges := []Edge{{0, 1}, {1, 2}, {2, 3}, {3, 0}}
	resC4, err := AnalyzeTutte(Config{
		NumVertices:     4,
		Edges:           c4Edges,
		EdgeReliability: 0.8,
		ColorCountK:     3,
	})
	if err != nil {
		t.Fatalf("AnalyzeTutte C4 failed: %v", err)
	}
	if resC4.SpanningTrees != 4 {
		t.Fatalf("expected 4 spanning trees for C4, got %d", resC4.SpanningTrees)
	}
	if math.Abs(resC4.AllTerminalReliability-0.8192) > 1e-9 {
		t.Fatalf("expected R_{C4}(0.8) = 0.8192, got %.8f", resC4.AllTerminalReliability)
	}
}
