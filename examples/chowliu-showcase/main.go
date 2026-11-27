package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/chowliu"
)

func runSummary() (map[string]any, error) {
	res, err := chowliu.Learn(chowliu.BuildClinicalDiagnosticTreeBenchmark())
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"primitive":                             "github.com/ericsonweah/rawgo/primitives/chowliu",
		"num_variables":                         res.NumVariables,
		"total_tree_mutual_info_nats":           res.TotalTreeMutualInfoNats,
		"direct_kl_divergence_nats":             res.DirectKLDivergenceNats,
		"cayley_trees_evaluated":                res.CayleyTreesEvaluated,
		"chow_liu_kl_decomposition_verified":    res.ChowLiuKLDecompositionVerified,
		"global_min_kl_cayley_tree_verified":    res.GlobalMinKLCayleyTreeVerified,
		"exact_pearl_belief_propagation_verified": res.ExactPearlBeliefPropagationVerified,
	}, nil
}

func main() {
	summary, err := runSummary()
	if err != nil {
		fmt.Fprintf(os.Stderr, "chowliu-showcase failed: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(summary)
}
