package main

import (
	"encoding/json"
	"fmt"
	"math"
	"os"

	"github.com/ericsonweah/rawgo/primitives/gp"
)

func runReport() (map[string]any, error) {
	spec := gp.KernelSpec{
		Type:           "matern52",
		LengthScale:    0.5,
		SignalVariance: 1.0,
		NoiseVariance:  1e-6,
	}
	trainX := [][]float64{{0.0}, {1.0}, {2.0}, {3.0}}
	trainY := []float64{math.Sin(0.0), math.Sin(1.0), math.Sin(2.0), math.Sin(3.0)}
	cands := [][]float64{{0.2}, {0.8}, {1.57}, {2.5}}

	rec, err := gp.RecommendNextPointBayesOpt(spec, trainX, trainY, cands, 0.01, 1.96)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"subsystem":      "gp",
		"recommendation": rec,
	}, nil
}

func main() {
	rep, err := runReport()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(rep)
}
