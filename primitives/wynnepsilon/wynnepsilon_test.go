package wynnepsilon

import (
	"math"
	"testing"
)

func TestWynnEpsilonLeibnizLog2DivergentBorelAndExactShanksTheorem(t *testing.T) {
	// 1. Slowly converging Leibniz series for pi/4: S_n = sum_{k=0}^n (-1)^k / (2k+1)
	// Raw S_10 has error ~ 0.0227; Wynn eps_10^{(0)} achieves ~ 1e-8!
	leibniz := make([]float64, 11)
	sum := 0.0
	for n := 0; n < 11; n++ {
		if n%2 == 0 {
			sum += 1.0 / float64(2*n+1)
		} else {
			sum -= 1.0 / float64(2*n+1)
		}
		leibniz[n] = sum
	}
	estPi4, evenCol, _, _, _, lozOK, aitOK, err := ExtrapolateSeries(leibniz)
	if err != nil || !lozOK || !aitOK {
		t.Fatalf("Leibniz ExtrapolateSeries failed: err=%v loz=%v ait=%v", err, lozOK, aitOK)
	}
	if math.Abs(estPi4-math.Pi/4) > 1e-7 || evenCol < 8 {
		t.Fatalf("expected <1e-7 error on 11-term Leibniz pi/4, got %.10f (exact=%.10f, col=%d)", estPi4, math.Pi/4, evenCol)
	}

	// 2. Divergent alternating geometric series S_n = sum_{k=0}^n (-1.25)^k -> analytic continuation 1 / (1 + 1.25) = 4/9!
	divGeom := make([]float64, 7)
	dsum := 0.0
	for n := 0; n < 7; n++ {
		dsum += math.Pow(-1.25, float64(n))
		divGeom[n] = dsum
	}
	estAntiLimit, _, _, _, _, lozOK2, aitOK2, err := ExtrapolateSeries(divGeom)
	if err != nil || !lozOK2 || !aitOK2 {
		t.Fatalf("Divergent geometric ExtrapolateSeries failed: err=%v loz=%v ait=%v", err, lozOK2, aitOK2)
	}
	if math.Abs(estAntiLimit-(4.0/9.0)) > 1e-12 {
		t.Fatalf("expected exact Shanks/Pade anti-limit 4/9 on divergent geometric series, got %.15f", estAntiLimit)
	}

	// 3. Stagnation guard safety: exact 1-exponential sum padded to 9 terms (triggers 0/0 guard without NaN/Inf!)
	exact1Exp := buildMultiExpSeries(500.0, []float64{-120.0}, []float64{0.75}, 9)
	estStag, _, _, _, guarded, lozOK3, aitOK3, err := ExtrapolateSeries(exact1Exp)
	if err != nil || !lozOK3 || !aitOK3 || guarded == 0 || math.Abs(estStag-500.0) > 1e-10 {
		t.Fatalf("expected exact 500.0 with near-zero guard triggered cleanly, got est=%.12f guarded=%d err=%v", estStag, guarded, err)
	}
}

func TestWynnEpsilonPresetsAndHiddenOvercapDetection(t *testing.T) {
	passSpec := PresetWynnEpsilonSpec("convergent_sla_tail_forecast", "finops-wynn-01")
	passRep, err := SolveWynnEpsilon(passSpec)
	if err != nil {
		t.Fatalf("SolveWynnEpsilon(pass): %v", err)
	}
	if passRep.PrimitiveOrdinal != 524 || passRep.Verdict != "PASS" || !passRep.GateWynnEpsilonSafe {
		t.Fatalf("unexpected pass report: %+v", passRep)
	}
	if math.Abs(passRep.TotalWynnExtrapolatedUSD-642.50) > 0.01 || passRep.MaxWynnAbsErr > 1e-8 {
		t.Fatalf("expected exact $642.50 forecast, got %+v", passRep)
	}
	passRep2, _ := SolveWynnEpsilon(passSpec)
	if passRep.ProofDigestSHA256 != passRep2.ProofDigestSHA256 {
		t.Fatalf("non-deterministic digest: %s vs %s", passRep.ProofDigestSHA256, passRep2.ProofDigestSHA256)
	}

	warnRep, err := SolveWynnEpsilon(PresetWynnEpsilonSpec("warn_slow_logarithmic_margin", "finops-wynn-warn"))
	if err != nil {
		t.Fatalf("SolveWynnEpsilon(warn): %v", err)
	}
	if warnRep.Verdict != "WARN_WYNNEPSILON_BUDGET_MARGIN" || !warnRep.GateWynnEpsilonSafe {
		t.Fatalf("unexpected warn report: %+v", warnRep)
	}

	overRep, err := SolveWynnEpsilon(PresetWynnEpsilonSpec("overcap_asymptotic_surge", "finops-wynn-overcap"))
	if err != nil {
		t.Fatalf("SolveWynnEpsilon(overcap): %v", err)
	}
	// Crucial FinOps property: raw partial sum looks safe (< $950), while Wynn exposes true $1,140 > $950 breach!
	if overRep.TotalRawLastPartialUSD >= overRep.WindowBudgetCapUSD {
		t.Fatalf("expected raw partial sum ($%.2f) below cap ($%.2f) to prove hidden tail detection",
			overRep.TotalRawLastPartialUSD, overRep.WindowBudgetCapUSD)
	}
	if overRep.Verdict != "BLOCK_WYNNEPSILON_CAP_BREACH" || overRep.GateWynnEpsilonSafe || math.Abs(overRep.TotalWynnExtrapolatedUSD-1140.0) > 0.01 {
		t.Fatalf("unexpected overcap report: %+v", overRep)
	}
}
