package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/sinkhorn"
)

func runShowcase() (sinkhorn.TransportResult, error) {
	n := 5
	cost := make([][]float64, n)
	for i := 0; i < n; i++ {
		cost[i] = make([]float64, n)
		for j := 0; j < n; j++ {
			d := float64(i-j) / float64(n-1)
			cost[i][j] = d * d
		}
	}
	r := []float64{0.55, 0.30, 0.10, 0.03, 0.02}
	c := []float64{0.02, 0.03, 0.10, 0.30, 0.55}
	return sinkhorn.ComputeSinkhornTransport(sinkhorn.TransportRequest{
		SourceMarginal:       r,
		TargetMarginal:       c,
		CostMatrix:           cost,
		Epsilon:              0.04,
		MaxIterations:        500,
		Tolerance:            1e-10,
		BarycenterHistograms: [][]float64{r, c},
		BarycenterWeights:    []float64{0.5, 0.5},
	})
}

func main() {
	res, err := runShowcase()
	if err != nil {
		fmt.Fprintf(os.Stderr, "sinkhorn showcase failed: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(res)
}
