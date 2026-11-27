package main

import (
	"fmt"
	"math"

	"github.com/ericsonweah/rawgo/primitives/wavelet"
)

func runShowcase() (float64, int, error) {
	sig := []float64{2, 4, 8, 10, 6, 4, 2, 2}
	d4, err := wavelet.DaubechiesD4DWT(sig)
	if err != nil {
		return 0, 0, err
	}
	rec, err := wavelet.DaubechiesD4IDWT(d4)
	if err != nil {
		return 0, 0, err
	}
	maxErr := 0.0
	for i := range sig {
		if d := math.Abs(rec[i] - sig[i]); d > maxErr {
			maxErr = d
		}
	}

	g1 := make([][]float64, 8)
	g2 := make([][]float64, 8)
	for r := 0; r < 8; r++ {
		g1[r] = make([]float64, 8)
		g2[r] = make([]float64, 8)
		for c := 0; c < 8; c++ {
			v := 100.0 + math.Sin(float64(r*r+c))*40.0 + math.Cos(float64(r+c*c))*30.0
			g1[r][c] = v
			g2[r][c] = v*1.02 + 2.0
		}
	}
	h1, _ := wavelet.ComputePerceptualHash64(g1)
	h2, _ := wavelet.ComputePerceptualHash64(g2)
	return maxErr, wavelet.PHashHammingDistance(h1, h2), nil
}

func main() {
	maxErr, dist, err := runShowcase()
	if err != nil {
		panic(err)
	}
	fmt.Printf("Wavelet D4MaxError=%.2e PHashHammingDist=%d\n", maxErr, dist)
}
