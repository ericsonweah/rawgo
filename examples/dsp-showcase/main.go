package main

import (
	"fmt"
	"math"

	"github.com/ericsonweah/rawgo/primitives/dsp"
)

func runShowcase() (float64, float64, error) {
	const n = 128
	const fs = 128.0
	sig := make([]float64, n)
	for i := 0; i < n; i++ {
		t := float64(i) / fs
		sig[i] = 2.5*math.Sin(2.0*math.Pi*12.0*t) + 0.8*math.Cos(2.0*math.Pi*40.0*t)
	}
	psd, err := dsp.ComputePeriodogram(sig, fs, false, 2)
	if err != nil {
		return 0, 0, err
	}
	kf := dsp.NewKalmanFilter(0, 1.5, 0.01, 0.25)
	var last dsp.KalmanEstimate
	for k := 0; k < 30; k++ {
		last = kf.Step(1.5*float64(k), 1.0)
	}
	return psd.DominantPeaks[0].FrequencyHz, last.Velocity, nil
}

func main() {
	domFreq, vel, err := runShowcase()
	if err != nil {
		panic(err)
	}
	fmt.Printf("DSP DominantFreq=%.1fHz KalmanVelocity=%.2f\n", domFreq, vel)
}
