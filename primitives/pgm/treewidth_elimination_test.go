package pgm

import "testing"

func TestOptimizeMoralGraphEliminationOrderInPGM(t *testing.T) {
	vars := []string{"Cloudy", "Sprinkler", "Rain", "WetGrass"}
	scopes := [][]string{
		{"Cloudy", "Sprinkler"},
		{"Cloudy", "Rain"},
		{"Sprinkler", "Rain", "WetGrass"},
	}
	sched, err := OptimizeMoralGraphEliminationOrder(vars, scopes)
	if err != nil {
		t.Fatalf("OptimizeMoralGraphEliminationOrder failed: %v", err)
	}
	if sched.InducedTreewidth != 2 || sched.FillEdgesAdded != 0 {
		t.Fatalf("expected induced treewidth 2 with 0 fill edges, got %+v", sched)
	}
}
