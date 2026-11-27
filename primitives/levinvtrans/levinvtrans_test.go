package levinvtrans

import (
	"math"
	"testing"
)

func TestLevinVPresetsBaselAndGeometricExactness(t *testing.T) {
	eq, err := SolveLevinV(PresetLevinVSpec("levin_v_equilibrium", "unit-eq"))
	if err != nil || !eq.GateLevinVSafe || !eq.GeometricKernelCertified || !eq.GeometricKernelExactOK || eq.Verdict != "LEVIN_V_EQUILIBRIUM" {
		t.Fatalf("unexpected equilibrium report: %+v err=%v", eq, err)
	}
	if eq.AbsoluteErrorUSD > 1e-9 || eq.PrecisionGainOverRaw < 1e8 {
		t.Fatalf("expected sub-nanodollar error and >1e8x gain over raw partial sum, got err=%e gain=%e", eq.AbsoluteErrorUSD, eq.PrecisionGainOverRaw)
	}

	// Monotone logarithmic Basel series: sum_{n=1}^N 1/n^2 -> pi^2 / 6 (where Aitken stalls!)
	baselExact := (math.Pi * math.Pi) / 6.0
	baselSums := make([]float64, 14)
	acc := 0.0
	for n := 1; n <= len(baselSums); n++ {
		acc += 1.0 / float64(n*n)
		baselSums[n-1] = acc
	}
	baselEst, _, _, err := AccelerateLevinV(baselSums, 1.0)
	if err != nil || math.Abs(baselEst-baselExact) > 1e-6 {
		t.Fatalf("expected Levin v-transformation <1e-6 error on monotone Basel series in 14 terms, got %.12f (err=%e, errVal=%v)",
			baselEst, math.Abs(baselEst-baselExact), err)
	}

	warn, err := SolveLevinV(PresetLevinVSpec("margin_levinv_drift_warn", "unit-warn"))
	if err != nil || warn.GateLevinVSafe || warn.Verdict != "LEVIN_V_DRIFT_WARN" {
		t.Fatalf("unexpected warn report: %+v err=%v", warn, err)
	}
	breach, err := SolveLevinV(PresetLevinVSpec("overcap_levinv_budget_breach", "unit-breach"))
	if err != nil || breach.GateLevinVSafe || breach.Verdict != "LEVIN_V_BUDGET_BREACH" {
		t.Fatalf("unexpected breach report: %+v err=%v", breach, err)
	}
}
