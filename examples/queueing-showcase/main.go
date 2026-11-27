package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/queueing"
)

func runReport() (map[string]any, error) {
	mmc, err := queueing.EvaluateMMcQueue(6.0, 3.0, 3)
	if err != nil {
		return nil, err
	}

	nodes := []queueing.JacksonNodeSpec{
		{Name: "api-gateway", ExternalArr: 10.0, ServiceRate: 25.0, Servers: 1},
		{Name: "db-shard", ExternalArr: 0.0, ServiceRate: 15.0, Servers: 1},
	}
	routing := [][]float64{
		{0.0, 0.5},
		{0.2, 0.0},
	}
	jackson, err := queueing.SolveOpenJacksonNetwork(nodes, routing)
	if err != nil {
		return nil, err
	}

	mva, err := queueing.SolveClosedMVA([]float64{0.4, 0.25, 0.15}, 8, 0.0)
	if err != nil {
		return nil, err
	}

	return map[string]any{
		"subsystem": "queueing",
		"mmc":       mmc,
		"jackson":   jackson,
		"mva":       mva,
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
