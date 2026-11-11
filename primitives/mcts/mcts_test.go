package mcts

import "testing"

func TestMCTSUCTPUCTAndRAVEMinimaxConvergence(t *testing.T) {
	for _, pol := range []string{"uct", "puct", "rave"} {
		req := BuildTacticalForkMCTSBenchmark()
		req.Policy = pol
		res, err := Search(req)
		if err != nil {
			t.Fatalf("Search(%s) failed: %v", pol, err)
		}
		if !res.VisitConservationVerified || !res.ValueBoundsVerified || !res.MinimaxOptimalMoveVerified {
			t.Fatalf("expected MCTS (%s) conservation & minimax-optimality certificates: %+v", pol, res)
		}
		if res.ExactMinimaxValuePlusOne != 1.0 {
			t.Fatalf("expected forced win (+1.0) in tactical fork benchmark, got %g", res.ExactMinimaxValuePlusOne)
		}
	}

	// Sprague-Grundy Nim [1, 2, 4]: XOR sum = 1^2^4 = 7 != 0 => unique winning move takes 1 from heap 2 (4 -> 3, leaving 1^2^3 = 0)!
	nimRes, err := Search(SearchRequest{
		Game:              "nim",
		Policy:            "uct",
		NimHeaps:          []int{1, 2, 4},
		PlayerToMove:      1,
		Iterations:        2500,
		Seed:              42,
		VerifyWithMinimax: true,
	})
	if err != nil {
		t.Fatalf("Nim Search failed: %v", err)
	}
	if !nimRes.VisitConservationVerified || !nimRes.MinimaxOptimalMoveVerified || nimRes.BestAction != 201 {
		t.Fatalf("expected unique Sprague-Grundy Nim winning action 201 (heap 2 remove 1), got %+v", nimRes)
	}
}

func TestMCTSValidationErrors(t *testing.T) {
	if _, err := Search(SearchRequest{Game: "tictactoe", Board: []int{1, 1, 1, 0, 0, 0, 0, 0, 0}}); err == nil {
		t.Fatalf("expected error on already-terminal root board")
	}
	if _, err := Search(SearchRequest{Policy: "unknown"}); err == nil {
		t.Fatalf("expected error on unknown policy")
	}
}
