package remez

import (
	"math"
	"testing"
)

func TestRemezExactMonomialNextDegreeChebyshevTheorem(t *testing.T) {
	// Classic Chebyshev Minimax Theorem (1854):
	// On [-1, 1], the best uniform degree-n polynomial approximation to x^{n+1}
	// is x^{n+1} - 2^{-n} T_{n+1}(x), with EXACT minimax error E* = 2^{-n}!
	for _, n := range []int{2, 3, 4, 5, 6} {
		fn := func(x float64) float64 {
			return math.Pow(x, float64(n+1))
		}
		fit, err := FitMinimaxPolynomial(fn, -1.0, 1.0, n)
		if err != nil {
			t.Fatalf("FitMinimaxPolynomial(x^%d, deg=%d): %v", n+1, n, err)
		}
		wantErr := math.Pow(2.0, -float64(n))
		if math.Abs(fit.MinimaxUpperLInfErr-wantErr) > 1e-9 {
			t.Fatalf("n=%d: got E*=%0.12f, want exact 2^-%d = %0.12f", n, fit.MinimaxUpperLInfErr, n, wantErr)
		}
		if !fit.AlternatingSignsOK || fit.RelativeBracketGap > 1e-10 {
			t.Fatalf("n=%d: equioscillation or VP bracket failed: %+v", n, fit)
		}
	}
}

func TestSolveRemezPresetsAndStrictChebyshevImprovement(t *testing.T) {
	// Asymmetric exp(2x) on [0, 2]: Remez minimax strictly beats degree-n Chebyshev interpolant!
	fitExp, err := FitMinimaxPolynomial(func(x float64) float64 { return math.Exp(2.0 * x) }, 0.0, 2.0, 4)
	if err != nil {
		t.Fatalf("FitMinimaxPolynomial(exp(2x)): %v", err)
	}
	if !(fitExp.MinimaxUpperLInfErr < fitExp.ChebyshevInterpLInfErr*0.90) {
		t.Fatalf("expected Remez minimax to strictly beat Chebyshev interpolant on exp(2x): minimax=%.6e vs cheb=%.6e",
			fitExp.MinimaxUpperLInfErr, fitExp.ChebyshevInterpLInfErr)
	}
	if !fitExp.AlternatingSignsOK || fitExp.RelativeBracketGap > 1e-8 {
		t.Fatalf("unexpected exp(2x) fit diagnostics: %+v", fitExp)
	}

	optRep, err := SolveRemez(PresetRemezSpec("certified_remez_minimax_optimal", "finops-remez-01"))
	if err != nil || optRep.Verdict != "CERTIFIED_REMEZ_MINIMAX_OPTIMAL" || !optRep.GateRemezSafe || optRep.PrimitiveOrdinal != 504 {
		t.Fatalf("unexpected optimal Remez report: %+v err=%v", optRep, err)
	}
	if !optRep.EquioscillationAlternatingOK || !optRep.DeLaValleePoussinBracketOK || !optRep.BeatsChebyshevInterpolantOK || optRep.MeanMinimaxGainOverChebPct <= 0 {
		t.Fatalf("expected strict minimax gain & certificates: %+v", optRep)
	}

	warnRep, err := SolveRemez(PresetRemezSpec("elevated_remez_tariff_warn", "finops-remez-warn"))
	if err != nil || warnRep.Verdict != "WARN_REMEZ_BUDGET_MARGIN" || !warnRep.GateRemezSafe {
		t.Fatalf("unexpected warn Remez report: %+v err=%v", warnRep, err)
	}

	critRep, err := SolveRemez(PresetRemezSpec("critical_remez_overcap", "finops-remez-crit"))
	if err != nil || critRep.Verdict != "CRITICAL_REMEZ_BUDGET_EXCEEDED" || critRep.GateRemezSafe {
		t.Fatalf("unexpected critical Remez report: %+v err=%v", critRep, err)
	}
}
