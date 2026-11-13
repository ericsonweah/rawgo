package main

import (
	"encoding/json"
	"fmt"
	"math"
	"os"

	"github.com/ericsonweah/rawgo/primitives/cca"
)

func runDemo() (cca.CCAResult, error) {
	n := 60
	X := make([][]float64, n)
	Y := make([][]float64, n)
	for i := 0; i < n; i++ {
		tm := float64(i) / float64(n)
		z1 := math.Sin(2.0 * math.Pi * 3.0 * tm)
		z2 := math.Cos(2.0 * math.Pi * 7.0 * tm)
		n1 := 0.15 * math.Sin(2.0*math.Pi*13.0*tm)
		n2 := 0.45 * math.Cos(2.0*math.Pi*17.0*tm)
		X[i] = []float64{1.2*z1 + 0.3*z2, -0.4*z1 + 1.1*z2}
		Y[i] = []float64{0.9*z1 - 0.2*z2 + n1, 0.5*z1 + 0.8*z2 + n2}
	}
	return cca.ComputeCCA(cca.CCARequest{X: X, Y: Y})
}

func main() {
	res, err := runDemo()
	if err != nil {
		fmt.Fprintf(os.Stderr, "cca-showcase failed: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(res)
}
