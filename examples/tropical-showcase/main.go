package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/tropical"
)

func main() {
	minAdj := [][]float64{
		{tropical.PosInf, 4, tropical.PosInf},
		{2, tropical.PosInf, 5},
		{3, 3, tropical.PosInf},
	}
	maxAdj := [][]float64{
		{tropical.NegInf, 4, tropical.NegInf},
		{2, tropical.NegInf, 5},
		{3, 3, tropical.NegInf},
	}
	rep, err := tropical.AnalyzeTropicalSystem(minAdj, maxAdj)
	if err != nil {
		fmt.Fprintf(os.Stderr, "tropical error: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(rep)
}
