package brezinskilevin

import (
	"math"
	"testing"
)

func TestExactKernelAnnihilationProperty(t *testing.T) {
	// Brezinski (1980) Property 1: If S_n = S* + sum_{j=1}^K c_j g_j(n) exactly,
	// then E_K^(0) recovers S* to machine precision!
	const exactLimit = 742.61803398875
	coeffs := []float64{45.2, -19.75, 8.125, -3.4, 1.65}
	orderK := len(coeffs)
	nTerms := orderK + 1

	seq := make([]float64, nTerms)
	aux := make([][]float64, orderK)
	for j := 0; j < orderK; j++ {
		aux[j] = make([]float64, nTerms)
	}
	for n := 0; n < nTerms; n++ {
		x := float64(n + 2)
		aux[0][n] = 1.0 / x
		aux[1][n] = math.Log(x) / (x * x)
		aux[2][n] = math.Pow(-1.0, float64(n)) / math.Sqrt(x)
		aux[3][n] = 1.0 / (x*x + 3.0)
		aux[4][n] = math.Cos(float64(n)*0.7) / (x * x * x)

		val := exactLimit
		for j := 0; j < orderK; j++ {
			val += coeffs[j] * aux[j][n]
		}
		seq[n] = val
	}

	estK, _, _, err := BrezinskiEAlgorithm(seq, aux, orderK)
	if err != nil {
		t.Fatalf("BrezinskiEAlgorithm: %v", err)
	}
	if diff := math.Abs(estK - exactLimit); diff > 1e-10 {
		t.Fatalf("expected exact kernel annihilation of S*=%.12f, got %.12f (diff=%e)", exactLimit, estK, diff)
	}

	oracle, err := SolveBorderedLinearOracle(seq, aux, orderK)
	if err != nil || math.Abs(estK-oracle) > 1e-10 {
		t.Fatalf("bordered oracle mismatch: estK=%.12f oracle=%.12f err=%v", estK, oracle, err)
	}
}

func TestPresetsPrecisionGainAndOrdinal592(t *testing.T) {
	if PrimitiveOrdinal != 592 {
		t.Fatalf("expected PrimitiveOrdinal=592, got %d", PrimitiveOrdinal)
	}
	eq, err := SolveBrezinskiLevin(PresetBrezinskiLevinSpec("brezinski_e_algorithm_equilibrium", "test-592"))
	if err != nil {
		t.Fatalf("SolveBrezinskiLevin equilibrium: %v", err)
	}
	if !eq.GateBrezinskiLevinSafe || eq.Verdict != "BREZINSKI_E_EQUILIBRIUM" {
		t.Fatalf("unexpected equilibrium report: %+v", eq)
	}
	if eq.MaxBrezinskiAbsErr > 1e-9 || eq.MinGainOverPartialSumRatio < 1e7 {
		t.Fatalf("expected <1e-9 error and >1e7x gain, got maxErr=%e minGain=%e", eq.MaxBrezinskiAbsErr, eq.MinGainOverPartialSumRatio)
	}

	warnRep, err := SolveBrezinskiLevin(PresetBrezinskiLevinSpec("brezinski_e_algorithm_drift_warn", "test-592"))
	if err != nil || warnRep.GateBrezinskiLevinSafe || warnRep.Verdict != "BREZINSKI_E_DRIFT_WARN" {
		t.Fatalf("unexpected warn report: %+v err=%v", warnRep, err)
	}

	breach, err := SolveBrezinskiLevin(PresetBrezinskiLevinSpec("brezinski_e_algorithm_budget_breach", "test-592"))
	if err != nil || breach.GateBrezinskiLevinSafe || breach.Verdict != "BREZINSKI_E_BUDGET_BREACH" {
		t.Fatalf("unexpected breach report: %+v err=%v", breach, err)
	}
}
