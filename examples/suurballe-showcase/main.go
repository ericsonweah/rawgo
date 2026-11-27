package main

import (
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/suurballe"
)

func runSummary() (suurballe.DisjointPairResult, error) {
	return suurballe.SolveDisjointPair(suurballe.BuildSuurballeProtectionTrapBenchmark())
}

func main() {
	res, err := runSummary()
	if err != nil {
		fmt.Fprintf(os.Stderr, "suurballe-showcase failed: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("Suurballe 1+1 Protection Showcase — P1=%v (%.1f), P2=%v (%.1f), Total=%.1f vs Greedy=%.1f, Uncrossed=%d\n",
		res.PrimaryPath.Vertices, res.PrimaryPath.Cost, res.BackupPath.Vertices, res.BackupPath.Cost,
		res.TotalCost, res.GreedyDeletionTotalCost, res.SharedReversedArcsUncrossed)
}
