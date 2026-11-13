package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/knuthbendix"
)

func runSummary() (map[string]any, error) {
	res, err := knuthbendix.Complete(knuthbendix.BuildGroupTheoryCompletionBenchmark())
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"primitive":                        "github.com/ericsonweah/rawgo/primitives/knuthbendix",
		"ordering":                         res.Ordering,
		"completed_rule_count":             res.CompletedRuleCount,
		"critical_pairs_generated":         res.CriticalPairsGenerated,
		"termination_ordering_verified":    res.TerminationOrderingVerified,
		"local_confluence_newman_verified": res.LocalConfluenceNewmanVerified,
		"interreduced_canonical_verified":  res.InterreducedCanonicalVerified,
		"word_queries_verified":            res.WordQueriesVerified,
	}, nil
}

func main() {
	summary, err := runSummary()
	if err != nil {
		fmt.Fprintf(os.Stderr, "knuthbendix-showcase failed: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(summary)
}
