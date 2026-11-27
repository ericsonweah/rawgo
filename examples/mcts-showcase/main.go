package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/mcts"
)

func runSummary() (map[string]any, error) {
	res, err := mcts.Search(mcts.BuildTacticalForkMCTSBenchmark())
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"primitive":                     "github.com/ericsonweah/rawgo/primitives/mcts",
		"policy":                        res.Policy,
		"best_action":                   res.BestAction,
		"exact_minimax_value":           res.ExactMinimaxValuePlusOne,
		"visit_conservation_verified":   res.VisitConservationVerified,
		"value_bounds_verified":         res.ValueBoundsVerified,
		"minimax_optimal_move_verified": res.MinimaxOptimalMoveVerified,
	}, nil
}

func main() {
	summary, err := runSummary()
	if err != nil {
		fmt.Fprintf(os.Stderr, "mcts-showcase failed: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(summary)
}
