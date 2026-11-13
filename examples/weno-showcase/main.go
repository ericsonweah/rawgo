package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/weno"
)

func runSummary() (map[string]any, error) {
	rep, err := weno.RunWENO5ConvergenceAndShockBenchmark("weno5_z")
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"primitive":                           "github.com/ericsonweah/rawgo/primitives/weno",
		"scheme":                              rep.Scheme,
		"observed_order_l1":                   rep.ObservedOrderL1,
		"observed_order_linf":                 rep.ObservedOrderLInf,
		"shock_mass_defect":                   rep.ShockMassDefect,
		"shock_max_overshoot":                 rep.ShockMaxOvershoot,
		"fifth_order_accuracy_verified":       rep.FifthOrderAccuracyVerified,
		"discrete_mass_conservation_verified": rep.DiscreteMassConservationVerified,
		"non_oscillatory_shock_verified":      rep.NonOscillatoryShockVerified,
	}, nil
}

func main() {
	summary, err := runSummary()
	if err != nil {
		fmt.Fprintf(os.Stderr, "weno-showcase failed: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(summary)
}
