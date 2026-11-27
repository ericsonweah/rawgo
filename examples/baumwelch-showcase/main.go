package main

import (
	"encoding/json"
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/baumwelch"
)

func runShowcase() (baumwelch.HMMResult, error) {
	return baumwelch.TrainAndDecodeHMM(baumwelch.HMMRequest{
		NumStates:  2,
		NumSymbols: 2,
		Observations: []int{
			0, 0, 0, 0, 0, 1, 1, 1, 1, 1,
			0, 0, 0, 0, 0, 1, 1, 1, 1, 1,
		},
		MaxIterations: 35,
		Tolerance:     1e-6,
	})
}

func main() {
	res, err := runShowcase()
	if err != nil {
		panic(err)
	}
	b, _ := json.MarshalIndent(res, "", "  ")
	fmt.Println(string(b))
}
