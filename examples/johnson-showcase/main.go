package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/johnson"
)

func runSummary() (map[string]any, error) {
	res, err := johnson.SolveAPSP(johnson.BuildJohnsonSparseNegativeBenchmark())
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"primitive":                           "github.com/ericsonweah/rawgo/primitives/johnson",
		"num_vertices":                        res.NumVertices,
		"dist_0_to_2":                         res.Distances[0][2],
		"shortest_path_0_to_2":                johnson.ReconstructShortestPath(res, 0, 2),
		"karp_min_mean_cycle_weight":          res.KarpMinMeanCycleWeight,
		"reduced_costs_non_negative_verified": res.ReducedCostsNonNegativeVerified,
		"bellman_optimality_verified":         res.BellmanOptimalityVerified,
		"floyd_warshall_match_verified":       res.FloydWarshallMatchVerified,
	}, nil
}

func main() {
	summary, err := runSummary()
	if err != nil {
		fmt.Fprintf(os.Stderr, "johnson-showcase failed: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(summary)
}
