package main

import (
	"encoding/json"
	"fmt"

	"rawgo.local/primitives/pade"
)

func BuildSummary() (pade.ComputeResult, error) {
	return pade.Compute(pade.BuildStiffDampedOscillatorAndLogPadeBenchmark())
}

func main() {
	res, err := BuildSummary()
	if err != nil {
		panic(err)
	}
	raw, _ := json.MarshalIndent(res, "", "  ")
	fmt.Println(string(raw))
}
