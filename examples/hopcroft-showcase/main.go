package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/hopcroft"
)

func runShowcase() (hopcroft.MinimizeResult, error) {
	return hopcroft.MinimizeDFA(hopcroft.MinimizeRequest{
		NumStates:       6,
		StartState:      0,
		AcceptingStates: []int{3, 4},
		Alphabet:        []string{"0", "1"},
		Transitions: []hopcroft.Transition{
			{From: 0, Symbol: "0", To: 1},
			{From: 0, Symbol: "1", To: 2},
			{From: 1, Symbol: "0", To: 1},
			{From: 1, Symbol: "1", To: 3},
			{From: 2, Symbol: "0", To: 1},
			{From: 2, Symbol: "1", To: 4},
			{From: 3, Symbol: "0", To: 3},
			{From: 3, Symbol: "1", To: 3},
			{From: 4, Symbol: "0", To: 4},
			{From: 4, Symbol: "1", To: 4},
			{From: 5, Symbol: "0", To: 5},
			{From: 5, Symbol: "1", To: 3},
		},
	})
}

func main() {
	res, err := runShowcase()
	if err != nil {
		fmt.Fprintf(os.Stderr, "hopcroft showcase failed: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(res)
}
