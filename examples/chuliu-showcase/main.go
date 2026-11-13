package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/chuliu"
)

func buildSummary() (map[string]any, error) {
	res, err := chuliu.Solve(chuliu.BuildNestedCycleArborescenceBenchmark())
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"primitive":                 "github.com/ericsonweah/rawgo/primitives/chuliu",
		"total_weight":              res.TotalWeight,
		"fulkerson_dual_objective":  res.FulkersonDualObjective,
		"contraction_levels":        res.ContractionLevels,
		"cycles_contracted":         res.CyclesContracted,
		"arborescence_verified":     res.SpanningArborescenceVerified,
		"fulkerson_duality_ok":      res.FulkersonStrongDualityVerified,
		"brute_force_global_min_ok": res.BruteForceGlobalOptimumVerified,
	}, nil
}

func main() {
	out, err := buildSummary()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(out)
}
