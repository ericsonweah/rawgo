package borwein

import (
	"math"
	"testing"
)

func TestLeibnizPiLn2AndDirichletEtaAchieveHyperExponentialPrecision(t *testing.T) {
	const n = 18
	leibniz := make([]float64, n)
	ln2 := make([]float64, n)
	aperyEta3 := make([]float64, n) // sum (-1)^k / (k+1)^3 = (3/4)*zeta(3)
	for k := 0; k < n; k++ {
		kf := float64(k)
		leibniz[k] = 1.0 / (2.0*kf + 1.0)
		ln2[k] = 1.0 / (kf + 1.0)
		c := kf + 1.0
		aperyEta3[k] = 1.0 / (c * c * c)
	}

	bPi, ePi, rPi, convexOK, err := AccelerateAlternating(leibniz)
	if err != nil || !convexOK {
		t.Fatalf("AccelerateAlternating(leibniz): err=%v convexOK=%v", err, convexOK)
	}
	wantPi4 := math.Pi / 4.0
	if math.Abs(bPi-wantPi4) > 1e-13 {
		t.Fatalf("expected < 1e-13 error on 18-term Leibniz pi/4, got %.3e (euler=%.3e raw=%.3e)",
			math.Abs(bPi-wantPi4), math.Abs(ePi-wantPi4), math.Abs(rPi-wantPi4))
	}

	bLn2, eLn2, rLn2, convexLn2, err := AccelerateAlternating(ln2)
	if err != nil || !convexLn2 || math.Abs(bLn2-math.Ln2) > 1e-13 || math.Abs(bLn2-math.Ln2) >= math.Abs(eLn2-math.Ln2) || math.Abs(eLn2-math.Ln2) >= math.Abs(rLn2-math.Ln2) {
		t.Fatalf("unexpected ln(2) result: b=%.16f e=%.16f r=%.16f", bLn2, eLn2, rLn2)
	}

	const zeta3 = 1.2020569031595942
	wantEta3 := 0.75 * zeta3
	bEta3, _, _, convexEta3, err := AccelerateAlternating(aperyEta3)
	if err != nil || !convexEta3 || math.Abs(bEta3-wantEta3) > 1e-13 {
		t.Fatalf("unexpected Dirichlet eta(3) error: %.3e", math.Abs(bEta3-wantEta3))
	}
}

func TestPresetsPassWarnAndOvercap(t *testing.T) {
	pass, err := SolveBorwein(PresetBorweinSpec("chebyshev_rebate_equilibrium", "pass-536"))
	if err != nil || pass.Verdict != "PASS" || !pass.GateBorweinSafe || pass.PrimitiveOrdinal != 536 || !pass.ConvexBarycentricProvenOK || !pass.BorweinOutperformsEulerOK {
		t.Fatalf("unexpected pass report: %+v err=%v", pass, err)
	}

	warn, err := SolveBorwein(PresetBorweinSpec("warn_chebyshev_cap_margin", "warn-536"))
	if err != nil || warn.Verdict != "WARN_BORWEIN_BUDGET_MARGIN" || !warn.GateBorweinSafe {
		t.Fatalf("unexpected warn report: %+v err=%v", warn, err)
	}

	over, err := SolveBorwein(PresetBorweinSpec("overcap_chebyshev_burn_breach", "over-536"))
	if err != nil || over.Verdict != "BLOCK_BORWEIN_CAP_BREACH" || over.GateBorweinSafe {
		t.Fatalf("unexpected overcap report: %+v err=%v", over, err)
	}
}
