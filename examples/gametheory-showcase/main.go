package main

import (
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/gametheory"
)

func main() {
	rps := [][]float64{
		{0, -1, 1},
		{1, 0, -1},
		{-1, 1, 0},
	}
	eq, err := gametheory.SolveZeroSumRegretMatching(rps, 5000)
	if err != nil {
		fmt.Fprintf(os.Stderr, "gametheory error: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("RPS Regret-Matching Nash: row=%v exploitability=%.5f\n", eq.RowStrategy, eq.Exploitability)
}
