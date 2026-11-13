package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/earley"
)

func runDemo() (earley.ParseResult, error) {
	return earley.ParseCFG(earley.ParseRequest{
		StartSymbol: "E",
		Rules: []earley.Rule{
			{LHS: "E", RHS: []string{"E", "+", "E"}},
			{LHS: "E", RHS: []string{"E", "*", "E"}},
			{LHS: "E", RHS: []string{"a"}},
		},
		Tokens:   []string{"a", "+", "a", "*", "a"},
		MaxTrees: 16,
	})
}

func main() {
	res, err := runDemo()
	if err != nil {
		fmt.Fprintf(os.Stderr, "earley-showcase failed: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(res)
}
