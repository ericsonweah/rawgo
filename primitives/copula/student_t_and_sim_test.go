package copula

import (
	"math"
	"testing"
)

func TestStudentTCDFQuantileRoundTripAndExactTailDependence(t *testing.T) {
	dfs := []float64{1.0, 2.0, 3.5, 5.0, 12.0, 40.0}
	probs := []float64{0.001, 0.01, 0.05, 0.25, 0.50, 0.75, 0.95, 0.99, 0.999}
	for _, df := range dfs {
		for _, p := range probs {
			q := StudentTQuantile(p, df)
			pBack := StudentTCDF(q, df)
			if math.Abs(pBack-p) > 1e-12 {
				t.Fatalf("df=%.1f p=%.4f: round-trip CDF(Quantile(p))=%.15f (diff=%.3e)", df, p, pBack, math.Abs(pBack-p))
			}
		}
	}

	// Demarta & McNeil (2005) benchmark:
	// Even at zero linear correlation rho = 0, Student-t(nu=4) has strictly positive tail dependence:
	// lambda = 2 * F_5(-sqrt(5)) = 2 * 0.0380035... = 0.076007...
	lamZero, err := EvalStudentTTailDependence(0.0, 4.0)
	if err != nil {
		t.Fatalf("EvalStudentTTailDependence failed: %v", err)
	}
	if lamZero < 0.075 || lamZero > 0.077 {
		t.Fatalf("expected lambda(rho=0, df=4) ~ 0.0760, got %.6f", lamZero)
	}

	// At rho = 0.7, nu = 4: lambda ~ 0.3910, and must decrease monotonically as nu increases toward Gaussian (nu -> inf).
	lam4, _ := EvalStudentTTailDependence(0.7, 4.0)
	lam10, _ := EvalStudentTTailDependence(0.7, 10.0)
	lam50, _ := EvalStudentTTailDependence(0.7, 50.0)
	if !(lam4 > lam10 && lam10 > lam50 && lam50 > 0) {
		t.Fatalf("expected monotone decreasing tail dependence with df: %.4f > %.4f > %.4f", lam4, lam10, lam50)
	}
}

func TestFitAndSimulateStudentTCopulaHeavyTails(t *testing.T) {
	// Simulate 600 bivariate Student-t(nu=3.0, rho=0.65) scenarios, then calibrate FitStudentTCopula
	// and verify it prefers heavy-tailed Student-t over Gaussian AIC and recovers rho & nu!
	sim, err := SimulateStudentTCopula(StudentTSimulationRequest{
		CorrelationMatrix: [][]float64{
			{1.0, 0.65},
			{0.65, 1.0},
		},
		DegreesOfFreedom: 3.0,
		NumScenarios:     600,
		TailThreshold:    0.95,
		Seed:             42,
	})
	if err != nil {
		t.Fatalf("SimulateStudentTCopula failed: %v", err)
	}
	if sim.AllAssetsLowerTailProb <= 0.0025*3.0 {
		t.Fatalf("expected joint crash prob >> independent 0.0025, got %.5f", sim.AllAssetsLowerTailProb)
	}

	x := make([]float64, sim.NumScenarios)
	y := make([]float64, sim.NumScenarios)
	for i, row := range sim.UniformScenarios {
		x[i] = row[0]
		y[i] = row[1]
	}

	fit, err := FitStudentTCopula(x, y)
	if err != nil {
		t.Fatalf("FitStudentTCopula failed: %v", err)
	}
	if !fit.PrefersHeavyTails {
		t.Fatalf("expected Student-t AIC (%.2f) < Gaussian AIC (%.2f) on nu=3 sample", fit.StudentTAIC, fit.GaussianAIC)
	}
	if math.Abs(fit.CorrelationRho-0.65) > 0.08 {
		t.Fatalf("expected calibrated rho near 0.65, got %.4f", fit.CorrelationRho)
	}
	if fit.DegreesOfFreedomNu > 7.5 {
		t.Fatalf("expected heavy-tail calibrated nu <= 7.5 for true nu=3, got %.3f", fit.DegreesOfFreedomNu)
	}
	if fit.SymmetricTailDepLambda < 0.20 {
		t.Fatalf("expected substantial symmetric tail dependence >= 0.20, got %.4f", fit.SymmetricTailDepLambda)
	}
}
