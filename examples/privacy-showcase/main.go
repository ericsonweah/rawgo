package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/privacy"
)

func runDemo() (int, int, float64, error) {
	acc := privacy.NewBudgetAccountant(3.0, 1e-4, 99)
	rep := privacy.AnonymizeDataset([]map[string]any{
		{"ssn": "900-00-0001", "zip": "94110", "age": 24, "condition": "healthy"},
		{"ssn": "900-00-0002", "zip": "94112", "age": 28, "condition": "flu"},
		{"ssn": "900-00-0003", "zip": "94115", "age": 22, "condition": "asthma"},
	}, privacy.AnonymizeConfig{
		DirectIdentifiers: []string{"ssn"},
		PrefixMaskFields:  map[string]int{"zip": 3},
		NumericBuckets:    map[string]int{"age": 10},
		QuasiIdentifiers:  []string{"zip", "age"},
		SensitiveField:    "condition",
		K:                 3,
		L:                 2,
	})

	fed := privacy.NewFedAvgCoordinator(4.0, acc)
	res, err := fed.AggregateRound([]privacy.ClientUpdate{
		{ClientID: "c1", NumSamples: 100, Weights: []float64{0.8, 1.2}},
		{ClientID: "c2", NumSamples: 100, Weights: []float64{1.0, 1.4}},
	}, 1.0, 1e-5)
	if err != nil {
		return 0, 0, 0, err
	}
	return rep.RecordsOut, res.Participants, res.RemainingEpsilon, nil
}

func main() {
	out, parts, remEps, err := runDemo()
	if err != nil {
		panic(err)
	}
	fmt.Printf("privacy-showcase records=%d participants=%d rem_eps=%.2f\n", out, parts, remEps)
}
