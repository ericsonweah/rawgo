package main

import (
	"encoding/json"
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/cdcl"
)

func runShowcase() (cdcl.SATResult, error) {
	return cdcl.SolveCNF(cdcl.SATRequest{
		NumVars: 4,
		Clauses: [][]int{
			{1, 2},
			{-1, 3},
			{-1, -3, 4},
			{-2, 3},
			{-3, -4},
			{2, 4},
		},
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
