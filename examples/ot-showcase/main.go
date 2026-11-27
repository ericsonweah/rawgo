package main

import (
	"fmt"
	"math"
	"os"

	"github.com/ericsonweah/rawgo/primitives/ot"
)

func main() {
	cost := ot.CostMatrix1D(4, 4, 1.0)
	res, err := ot.SinkhornOptimalTransport(
		[]float64{0.5, 0.5, 0.0, 0.0},
		[]float64{0.0, 0.0, 0.5, 0.5},
		cost,
		0.01, 2000, 1e-10,
	)
	if err != nil {
		fmt.Fprintf(os.Stderr, "ot error: %v\n", err)
		os.Exit(1)
	}
	fr, err := ot.FisherRaoGeodesicDistance([]float64{1, 0}, []float64{0, 1})
	if err != nil {
		fmt.Fprintf(os.Stderr, "fr error: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("Sinkhorn W_1: %.4f (iters=%d, err=%e), Fisher-Rao: %.4f (pi=%.4f)\n",
		res.TransportCost, res.Iterations, res.MarginalError, fr, math.Pi)
}
