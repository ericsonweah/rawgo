package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/infogeo"
)

func runShowcase() error {
	p0 := infogeo.GaussianManifoldPoint{Mu: 0.0, Sigma: 1.0}
	p1 := infogeo.GaussianManifoldPoint{Mu: 3.0, Sigma: 2.0}
	dFR, err := infogeo.FisherRaoDistanceGaussian(p0, p1)
	if err != nil {
		return err
	}
	p := []float64{0.7, 0.2, 0.1}
	q := []float64{0.1, 0.3, 0.6}
	mid, err := infogeo.GeodesicInterpolateSimplex(p, q, 0.5)
	if err != nil {
		return err
	}
	dAlpha, err := infogeo.AlphaDivergence(p, q, 0.5)
	if err != nil {
		return err
	}
	fmt.Printf("InfoGeo gaussianFR=%.4f alphaDiv=%.4f midpoint=%v\n", dFR, dAlpha, mid)
	return nil
}

func main() {
	if err := runShowcase(); err != nil {
		panic(err)
	}
}
