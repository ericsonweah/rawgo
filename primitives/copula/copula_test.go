package copula

import (
	"math"
	"testing"
)

func TestArchimedeanAndGaussianCopulasTailDependenceAndSklarSurvival(t *testing.T) {
	// Strongly positively correlated latency & CPU saturation series with upper-tail co-spikes
	x := []float64{10, 12, 14, 15, 18, 21, 24, 28, 35, 42, 85, 140}
	y := []float64{20, 22, 25, 24, 29, 33, 38, 41, 50, 58, 92, 165}

	report, err := FitArchimedeanAndGaussianCopulas(x, y, 0.90)
	if err != nil {
		t.Fatalf("FitArchimedeanAndGaussianCopulas failed: %v", err)
	}
	if report.Summary.KendallsTau < 0.85 || report.Summary.SpearmansRho < 0.90 {
		t.Fatalf("expected strong positive Kendall tau and Spearman rho, got tau=%.4f rho=%.4f",
			report.Summary.KendallsTau, report.Summary.SpearmansRho)
	}
	if report.Clayton.LowerTailDependence <= 0.5 || report.Gumbel.UpperTailDependence <= 0.5 {
		t.Fatalf("expected non-zero Clayton lower tail (%.4f) and Gumbel upper tail (%.4f) dependence",
			report.Clayton.LowerTailDependence, report.Gumbel.UpperTailDependence)
	}
	// Joint exceedance at q=0.90 under Gumbel must exceed independent (1-0.90)^2 = 0.01
	if report.Gumbel.JointExceedanceProb <= report.Gumbel.IndependentExceedPr || report.Gumbel.TailRiskAmplifier <= 2.0 {
		t.Fatalf("expected Gumbel joint exceedance > independent, got %+v", report.Gumbel)
	}

	// Verify Fréchet-Hoeffding bounds max(0, u+v-1) <= C(u,v) <= min(u,v)
	for _, fam := range []string{"gaussian", "clayton", "gumbel", "frank"} {
		c := EvalCopulaCDF(fam, 2.0, 0.7, 0.8)
		low := math.Max(0, 0.7+0.8-1.0)
		high := math.Min(0.7, 0.8)
		if c < low-1e-6 || c > high+1e-6 {
			t.Fatalf("copula %s violated Frechet-Hoeffding bounds [%.4f, %.4f]: got %.4f", fam, low, high, c)
		}
	}
}
