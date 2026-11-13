package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/buchi"
)

func buildSummary() (map[string]any, error) {
	res, err := buchi.Check(buchi.BuildPetersonMutualExclusionBenchmark())
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"primitive":                     "github.com/ericsonweah/rawgo/primitives/buchi",
		"num_model_states":              res.NumModelStates,
		"specs_evaluated":               len(res.Results),
		"all_specs_hold":                res.AllSpecsHold,
		"all_counterexamples_verified":  res.AllCounterexamplesLassoChecked,
		"first_spec_nba_states":         res.Results[0].Automaton.NBAStates,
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
