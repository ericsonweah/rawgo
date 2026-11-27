package main

import (
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/control"
)

func main() {
	a := [][]float64{{1, 0.1}, {0, 1}}
	b := [][]float64{{0.005}, {0.1}}
	q := [][]float64{{1, 0}, {0, 1}}
	r := [][]float64{{0.1}}
	res, err := control.SolveDiscreteLQR(a, b, q, r, 500, 1e-11)
	if err != nil {
		fmt.Fprintf(os.Stderr, "lqr error: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("LQR DARE converged in %d iterations (residual=%e), Gain K=%v\n",
		res.Iterations, res.Residual, res.GainK)
}
