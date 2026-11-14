package evt

import (
	"math"
	"testing"
)

func TestMeanExcessDiagnosticParetoLinearity(t *testing.T) {
	// Generate deterministic stratified sample of size 500 from shifted Generalized Pareto
	// with true xi = 0.25, sigma = 1.5 above u0 = 2.0 (and uniform body below 2.0).
	const n = 500
	samples := make([]float64, n)
	xiTrue := 0.25
	sigmaTrue := 1.5
	for i := 0; i < n; i++ {
		q := (float64(i) + 0.5) / float64(n)
		if q < 0.70 {
			samples[i] = (q / 0.70) * 2.0
		} else {
			// Survival quantile inside tail: pTail in (0, 1)
			pTail := (q - 0.70) / 0.30
			y := (sigmaTrue / xiTrue) * (math.Pow(1.0-pTail, -xiTrue) - 1.0)
			samples[i] = 2.0 + y
		}
	}

	diag, err := ComputeMeanExcessDiagnostic(samples, nil)
	if err != nil {
		t.Fatalf("ComputeMeanExcessDiagnostic failed: %v", err)
	}
	if len(diag.Points) < 5 {
		t.Fatalf("expected at least 5 MEF points, got %d", len(diag.Points))
	}
	// Theoretical slope above u=2.0 is xi / (1 - xi) = 0.25 / 0.75 = 1/3 -> implied xi = 0.25.
	if math.Abs(diag.RecommendedImpliedXi-xiTrue) > 0.06 {
		t.Fatalf("expected recommended implied xi near %.2f, got %.4f", xiTrue, diag.RecommendedImpliedXi)
	}
	if diag.RecommendedThreshold < 1.9 {
		t.Fatalf("expected recommended threshold >= 1.9, got %.4f", diag.RecommendedThreshold)
	}
}

func TestKupiecChristoffersenAndBaselTrafficLight(t *testing.T) {
	// 250 trading days at 99% VaR (nominal 2.5 breaches):
	// Case A: 3 unclustered breaches (days 30, 110, 200) -> Green zone, passes UC, Ind, CC!
	losses := make([]float64, 250)
	for i := range losses {
		losses[i] = 0.5
	}
	losses[30] = 2.5
	losses[110] = 2.7
	losses[200] = 2.4

	repGood, err := BacktestVaRExceedances(losses, []float64{2.0}, 0.99, 0.05)
	if err != nil {
		t.Fatalf("BacktestVaRExceedances failed: %v", err)
	}
	if repGood.Exceedances != 3 || repGood.BaselTrafficLightZone != "green" {
		t.Fatalf("expected 3 exceedances in green zone, got %d (%s)", repGood.Exceedances, repGood.BaselTrafficLightZone)
	}
	if !repGood.UnconditionalCoveragePass || !repGood.IndependencePass || !repGood.ConditionalCoveragePass {
		t.Fatalf("expected unclustered 3/250 breaches to pass UC/Ind/CC: %+v", repGood)
	}

	// Case B: 4 consecutive clustered breaches (days 80, 81, 82, 83) -> passes Unconditional Coverage (4 vs 2.5),
	// Green zone by count, MUST FAIL Christoffersen Markov Independence & Conditional Coverage!
	lossesClustered := make([]float64, 250)
	for i := range lossesClustered {
		lossesClustered[i] = 0.5
	}
	for d := 80; d <= 83; d++ {
		lossesClustered[d] = 3.0
	}
	repCluster, err := BacktestVaRExceedances(lossesClustered, []float64{2.0}, 0.99, 0.05)
	if err != nil {
		t.Fatalf("BacktestVaRExceedances clustered failed: %v", err)
	}
	if !repCluster.UnconditionalCoveragePass {
		t.Fatalf("expected 4/250 breaches to pass Kupiec UC (p=%.4f)", repCluster.KupiecPValue)
	}
	if repCluster.IndependencePass || repCluster.ConditionalCoveragePass {
		t.Fatalf("expected 4 consecutive breaches to fail Christoffersen Independence/CC: %+v", repCluster)
	}

	// Case C: Basel 250-day 99% VaR exact boundary verification (4=green, 5=yellow, 9=yellow, 10=red)
	checkZone := func(breaches int, want string) {
		series := make([]float64, 250)
		for i := 0; i < breaches; i++ {
			series[i*15] = 3.0
		}
		rep, err := BacktestVaRExceedances(series, []float64{2.0}, 0.99, 0.05)
		if err != nil {
			t.Fatalf("breaches=%d err: %v", breaches, err)
		}
		if rep.BaselTrafficLightZone != want {
			t.Fatalf("Basel 250-day 99%% VaR with %d breaches: got zone %q, want %q (cumProb=%.6f)",
				breaches, rep.BaselTrafficLightZone, want, rep.CumulativeBinomialProb)
		}
	}
	checkZone(4, "green")
	checkZone(5, "yellow")
	checkZone(9, "yellow")
	checkZone(10, "red")
}
