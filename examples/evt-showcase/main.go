package main

import (
	"encoding/json"
	"fmt"
	"math"
	"os"

	"github.com/ericsonweah/rawgo/primitives/evt"
)

func runReport() (map[string]any, error) {
	samples := make([]float64, 200)
	for i := 0; i < 160; i++ {
		samples[i] = float64(i) * 0.5
	}
	u := 80.0
	for i := 0; i < 40; i++ {
		p := (float64(i) + 0.5) / 40.0
		samples[160+i] = u + (10.0/0.25)*(math.Pow(1.0-p, -0.25)-1.0)
	}

	gpd, err := evt.FitPeaksOverThresholdGPD(samples, u, 0.99)
	if err != nil {
		return nil, err
	}
	hill, err := evt.EstimateHillTailIndex(samples, 25)
	if err != nil {
		return nil, err
	}
	gev, err := evt.FitGEVBlockMaxima([]float64{102.4, 115.8, 98.1, 134.2, 121.0, 148.5, 110.3, 129.7, 162.1, 118.9, 139.4, 155.0}, 50.0)
	if err != nil {
		return nil, err
	}

	return map[string]any{
		"subsystem": "evt",
		"gpd":       gpd,
		"hill":      hill,
		"gev":       gev,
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
