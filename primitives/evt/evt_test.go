package evt

import (
	"math"
	"testing"
)

func TestPeaksOverThresholdGPDHillAndGEV(t *testing.T) {
	// Generate synthetic Pareto/GPD tail samples: x_i = u + sigma * ((1 - u_i)^(-xi) - 1) / xi
	samples := make([]float64, 200)
	for i := 0; i < 160; i++ {
		samples[i] = float64(i) * 0.5 // sub-threshold bulk [0, 79.5]
	}
	u := 80.0
	trueXi := 0.25
	trueSigma := 10.0
	for i := 0; i < 40; i++ {
		p := (float64(i) + 0.5) / 40.0
		y := (trueSigma / trueXi) * (math.Pow(1.0-p, -trueXi) - 1.0)
		samples[160+i] = u + y
	}

	gpd, err := FitPeaksOverThresholdGPD(samples, u, 0.99)
	if err != nil {
		t.Fatalf("FitPeaksOverThresholdGPD failed: %v", err)
	}
	if gpd.ExceedanceCount != 40 {
		t.Fatalf("expected 40 exceedances, got %d", gpd.ExceedanceCount)
	}
	if gpd.VaR <= u || gpd.ExpectedShortfall <= gpd.VaR {
		t.Fatalf("expected ES > VaR > threshold, got threshold=%.2f VaR=%.2f ES=%.2f", u, gpd.VaR, gpd.ExpectedShortfall)
	}

	hill, err := EstimateHillTailIndex(samples, 25)
	if err != nil {
		t.Fatalf("EstimateHillTailIndex failed: %v", err)
	}
	if hill.TailGamma <= 0 || hill.ParetoAlpha <= 0 {
		t.Fatalf("unexpected Hill tail index: %+v", hill)
	}

	blockMaxima := []float64{102.4, 115.8, 98.1, 134.2, 121.0, 148.5, 110.3, 129.7, 162.1, 118.9, 139.4, 155.0}
	gev, err := FitGEVBlockMaxima(blockMaxima, 50.0)
	if err != nil {
		t.Fatalf("FitGEVBlockMaxima failed: %v", err)
	}
	if gev.ScaleSigma <= 0 || gev.ReturnLevel <= gev.LocationMu {
		t.Fatalf("unexpected GEV fit: %+v", gev)
	}
}
