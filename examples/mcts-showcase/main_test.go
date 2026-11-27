package main

import "testing"

func TestMCTSShowcase(t *testing.T) {
	summary, err := runSummary()
	if err != nil {
		t.Fatalf("runSummary failed: %v", err)
	}
	if summary["visit_conservation_verified"] != true ||
		summary["value_bounds_verified"] != true ||
		summary["minimax_optimal_move_verified"] != true {
		t.Fatalf("expected all MCTS showcase certificates verified, got %+v", summary)
	}
}
