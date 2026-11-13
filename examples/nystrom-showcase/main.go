package main

import (
	"encoding/json"
	"fmt"
	"math"
	"os"

	"github.com/ericsonweah/rawgo/primitives/nystrom"
)

func runDemo() (nystrom.KernelResult, error) {
	n := 12
	X := make([][]float64, n)
	Y := make([]float64, n)
	for i := 0; i < n; i++ {
		x := float64(i) / float64(n-1)
		X[i] = []float64{x}
		Y[i] = math.Sin(2.0 * math.Pi * x)
	}
	return nystrom.FitNystromKRR(nystrom.KernelRequest{
		X:            X,
		Y:            Y,
		TestX:        [][]float64{{0.25}, {0.75}},
		Kernel:       "rbf",
		LengthScale:  0.25,
		Lambda:       1e-3,
		NumLandmarks: 8,
	})
}

func main() {
	res, err := runDemo()
	if err != nil {
		fmt.Fprintf(os.Stderr, "nystrom-showcase failed: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(res)
}
