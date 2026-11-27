package levinutrans_test

import (
	"math"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/levinutrans"
)

func TestBaselZeta2AndAlternatingLn2Acceleration(t *testing.T) {
	// 1. Monotone logarithmic Basel zeta(2) = pi^2 / 6
	partials := make([]float64, 14)
	sum := 0.0
	for k := 1; k <= len(partials); k++ {
		sum += 1.0 / float64(k*k)
		partials[k-1] = sum
	}
	exactZeta2 := math.Pi * math.Pi / 6.0
	resU, err := levinutrans.Accelerate(partials)
	if err != nil {
		t.Fatalf("Accelerate(zeta2): %v", err)
	}
	if !resU.PartitionOfUnityValid {
		t.Fatalf("partition of unity failed on zeta(2)")
	}
	errLevin := math.Abs(resU.BestEstimate - exactZeta2)
	errAitken := math.Abs(resU.AitkenEstimate - exactZeta2)
	if errLevin > 1e-8 || errAitken/errLevin < 1e4 {
		t.Fatalf("expected >10^4x gain over Aitken on zeta(2), got errLevin=%e errAitken=%e", errLevin, errAitken)
	}

	// 2. Alternating Mercator ln(2) = sum (-1)^{k-1}/k
	alt := make([]float64, 14)
	sAlt := 0.0
	sign := 1.0
	for k := 1; k <= len(alt); k++ {
		sAlt += sign / float64(k)
		alt[k-1] = sAlt
		sign = -sign
	}
	resT, err := levinutrans.Accelerate(alt)
	if err != nil {
		t.Fatalf("Accelerate(ln2): %v", err)
	}
	if math.Abs(resT.BestEstimate-math.Ln2) > 1e-10 {
		t.Fatalf("expected <1e-10 error on ln(2), got %e", math.Abs(resT.BestEstimate-math.Ln2))
	}
}

func TestPresetsAndVerdicts(t *testing.T) {
	opt, err := levinutrans.SolveLevinUTrans(levinutrans.PresetLevinUTransSpec("levin_tuv_horizon_equilibrium", "opt-564"))
	if err != nil || opt.Verdict != "PASS" || !opt.GateLevinUTransSafe || opt.PrimitiveOrdinal != 564 || !opt.LevinOutperformsAitkenOK {
		t.Fatalf("unexpected opt report: %+v err=%v", opt, err)
	}
	warn, err := levinutrans.SolveLevinUTrans(levinutrans.PresetLevinUTransSpec("warn_levin_tuv_cap_margin", "warn-564"))
	if err != nil || warn.Verdict != "WARN_LEVINUTRANS_BUDGET_MARGIN" || !warn.GateLevinUTransSafe {
		t.Fatalf("unexpected warn report: %+v err=%v", warn, err)
	}
	over, err := levinutrans.SolveLevinUTrans(levinutrans.PresetLevinUTransSpec("overcap_levin_tuv_breach", "over-564"))
	if err != nil || over.Verdict != "BLOCK_LEVINUTRANS_CAP_BREACH" || over.GateLevinUTransSafe {
		t.Fatalf("unexpected overcap report: %+v err=%v", over, err)
	}
}
