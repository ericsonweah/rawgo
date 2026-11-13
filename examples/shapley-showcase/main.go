package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/shapley"
)

func runReport() (map[string]any, error) {
	players := []string{"channel-search", "channel-social", "channel-email"}
	v := []float64{0, 10, 20, 40, 30, 50, 60, 100}

	shapRes, err := shapley.ComputeShapleyValues(players, v)
	if err != nil {
		return nil, err
	}
	vpRes, err := shapley.ComputeWeightedVotingPower([]string{"v0", "v1", "v2"}, []float64{3, 2, 1}, 4)
	if err != nil {
		return nil, err
	}

	return map[string]any{
		"subsystem":    "shapley",
		"attribution":  shapRes,
		"voting_power": vpRes,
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
