package main

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/control"
)

func TestControlShowcase(t *testing.T) {
	a := [][]float64{{1, 0.1}, {0, 1}}
	b := [][]float64{{0.005}, {0.1}}
	q := [][]float64{{1, 0}, {0, 1}}
	r := [][]float64{{0.1}}
	res, err := control.SolveDiscreteLQR(a, b, q, r, 500, 1e-11)
	if err != nil || res.Residual > 1e-9 {
		t.Fatalf("SolveDiscreteLQR failed: err=%v residual=%e", err, res.Residual)
	}
}
