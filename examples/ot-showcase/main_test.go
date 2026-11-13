package main

import (
	"math"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/ot"
)

func TestOTShowcase(t *testing.T) {
	cost := ot.CostMatrix1D(4, 4, 1.0)
	res, err := ot.SinkhornOptimalTransport(
		[]float64{0.5, 0.5, 0, 0},
		[]float64{0, 0, 0.5, 0.5},
		cost,
		0.01, 2000, 1e-10,
	)
	if err != nil {
		t.Fatalf("SinkhornOptimalTransport failed: %v", err)
	}
	if math.Abs(res.TransportCost-2.0) > 1e-3 {
		t.Fatalf("expected W_1 ~ 2.0, got %.6f", res.TransportCost)
	}
}
