package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/sim"
)

func runDemo() (map[string]any, error) {
	mmc, err := sim.SolveMMc(12.0, 5.0, 3)
	if err != nil {
		return nil, err
	}
	usl := sim.EvaluateUSL(16, 500.0, 0.04, 0.0005)
	simRes, err := sim.SimulateMMcQueue(sim.SimulationConfig{
		ArrivalRate:  12.0,
		ServiceRate:  5.0,
		Servers:      3,
		MaxCustomers: 2000,
		Seed:         99,
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"erlang_c":   mmc,
		"usl":        usl,
		"simulation": simRes,
	}, nil
}

func main() {
	res, err := runDemo()
	if err != nil {
		fmt.Fprintf(os.Stderr, "sim-showcase error: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(res)
}
