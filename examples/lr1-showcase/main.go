package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/lr1"
)

func runShowcase() (lr1.ParseResult, error) {
	return lr1.ParseLR1(lr1.ParseRequest{
		StartSymbol: "E",
		Productions: []lr1.Production{
			{LHS: "E", RHS: []string{"E", "+", "T"}},
			{LHS: "E", RHS: []string{"T"}},
			{LHS: "T", RHS: []string{"T", "*", "F"}},
			{LHS: "T", RHS: []string{"F"}},
			{LHS: "F", RHS: []string{"(", "E", ")"}},
			{LHS: "F", RHS: []string{"id"}},
		},
		Tokens: []string{"id", "+", "id", "*", "(", "id", "+", "id", ")"},
		Mode:   "lr1",
	})
}

func main() {
	res, err := runShowcase()
	if err != nil {
		fmt.Fprintf(os.Stderr, "lr1-showcase failed: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(res)
}
