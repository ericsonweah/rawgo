package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/riccati"
)

func runSummary() (map[string]any, error) {
	care, err := riccati.Solve(riccati.BuildInvertedPendulumCAREBenchmark())
	if err != nil {
		return nil, err
	}
	dare, err := riccati.Solve(riccati.BuildUnstableAircraftDAREBenchmark())
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"primitive":                 "github.com/ericsonweah/rawgo/primitives/riccati",
		"care_residual_frobenius":   care.RiccatiResidualFrobenius,
		"care_hurwitz_verified":     care.ClosedLoopStabilityVerified,
		"care_bellman_verified":     care.BellmanCostIdentityVerified,
		"dare_residual_frobenius":   dare.RiccatiResidualFrobenius,
		"dare_schur_radius":         dare.StabilityMargin,
		"dare_schur_verified":       dare.ClosedLoopStabilityVerified,
		"dare_bellman_verified":     dare.BellmanCostIdentityVerified,
	}, nil
}

func main() {
	summary, err := runSummary()
	if err != nil {
		fmt.Fprintf(os.Stderr, "riccati-showcase failed: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(summary)
}
