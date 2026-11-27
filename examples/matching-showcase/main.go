package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/matching"
)

func main() {
	edges := []matching.Edge{
		{U: 0, V: 1}, {U: 1, V: 2}, {U: 2, V: 3},
		{U: 3, V: 4}, {U: 4, V: 0}, {U: 4, V: 5},
	}
	res, err := matching.SolveEdmondsBlossomMatching(6, edges)
	if err != nil {
		fmt.Fprintf(os.Stderr, "matching error: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(res)
}
