package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/angluin"
)

func runShowcase() (angluin.LearnResult, error) {
	return angluin.LearnDFA(angluin.LearnRequest{
		NumStates:       4,
		StartState:      0,
		AcceptingStates: []int{0},
		Alphabet:        []string{"0", "1"},
		Transitions: []angluin.DFATransition{
			{From: 0, Symbol: "0", To: 1},
			{From: 0, Symbol: "1", To: 2},
			{From: 1, Symbol: "0", To: 0},
			{From: 1, Symbol: "1", To: 3},
			{From: 2, Symbol: "0", To: 3},
			{From: 2, Symbol: "1", To: 0},
			{From: 3, Symbol: "0", To: 2},
			{From: 3, Symbol: "1", To: 1},
		},
	})
}

func main() {
	res, err := runShowcase()
	if err != nil {
		fmt.Fprintf(os.Stderr, "angluin showcase failed: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(res)
}
