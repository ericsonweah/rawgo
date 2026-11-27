package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/pomdp"
)

func runReport() (map[string]any, error) {
	spec := pomdp.PresetPOMDPSpec("", "standalone-showcase")
	report, err := pomdp.SolvePOMDPBeliefPlan(spec)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"primitive": "pomdp",
		"report":    report,
	}, nil
}

func main() {
	rep, err := runReport()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(rep)
}
