package main

import (
	"encoding/json"
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/pdr"
)

// ShowcaseSummary pairs a proven non-1-inductive hardware invariant with a multi-cycle hazard trace.
type ShowcaseSummary struct {
	SafeArbiter  pdr.ProveResult `json:"safe_arbiter"`
	BuggyArbiter pdr.ProveResult `json:"buggy_arbiter"`
}

func BuildSummary() (ShowcaseSummary, error) {
	safeRes, err := pdr.Prove(pdr.BuildPipelinedArbiterSafeBenchmark())
	if err != nil {
		return ShowcaseSummary{}, err
	}
	bugRes, err := pdr.Prove(pdr.BuildBuggyPipelinedArbiterUnsafeBenchmark())
	if err != nil {
		return ShowcaseSummary{}, err
	}
	return ShowcaseSummary{
		SafeArbiter:  safeRes,
		BuggyArbiter: bugRes,
	}, nil
}

func main() {
	s, err := BuildSummary()
	if err != nil {
		panic(err)
	}
	raw, _ := json.MarshalIndent(s, "", "  ")
	fmt.Println(string(raw))
}
