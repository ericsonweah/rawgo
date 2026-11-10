package mesh

import (
	"math"
	"testing"
)

func TestEvaluateMeshAllTerminalTutteReliability(t *testing.T) {
	links := [][2]int{{0, 1}, {1, 2}, {2, 3}, {3, 0}}
	rep, err := EvaluateMeshAllTerminalTutteReliability(4, links, 0.8)
	if err != nil {
		t.Fatalf("EvaluateMeshAllTerminalTutteReliability failed: %v", err)
	}
	if rep.SpanningTrees != 4 || math.Abs(rep.AllTerminalReliability-0.8192) > 1e-9 {
		t.Fatalf("unexpected mesh Tutte report: %+v", rep)
	}
}
