package brezinshanks_test

import (
	"math"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/brezinshanks"
)

func TestBrezinShanksLogarithmicAndAlternatingAcceleration(t *testing.T) {
	// Verify Brezinski theta-algorithm crushes logarithmic Basel zeta(2) = pi^2/6 in 19 terms!
	sums := make([]float64, 19)
	acc := 0.0
	for k := 1; k <= 19; k++ {
		fk := float64(k)
		acc += 1.0 / (fk * fk)
		sums[k-1] = acc
	}
	exact := math.Pi * math.Pi / 6.0
	est, col, err := brezinshanks.AccelerateTheta(sums)
	if err != nil {
		t.Fatalf("AccelerateTheta(Basel): %v", err)
	}
	thetaErr := math.Abs(est - exact)
	rawErr := math.Abs(sums[len(sums)-1] - exact)
	if col < 4 || thetaErr > 1e-7 || rawErr/thetaErr < 1e5 {
		t.Fatalf("expected >1e5x error reduction on logarithmic Basel zeta(2): col=%d thetaErr=%e rawErr=%e", col, thetaErr, rawErr)
	}
}

func TestBrezinShanksPresets(t *testing.T) {
	opt, err := brezinshanks.SolveBrezinShanks(brezinshanks.PresetBrezinShanksSpec("theta_lozenge_equilibrium", "opt-552"))
	if err != nil || !opt.GateBrezinShanksSafe || opt.Verdict != "PASS" || opt.PrimitiveOrdinal != 552 || !opt.ThetaOutperformsShanksOK {
		t.Fatalf("optimal preset failed: %+v err=%v", opt, err)
	}
	warn, err := brezinshanks.SolveBrezinShanks(brezinshanks.PresetBrezinShanksSpec("warn_theta_cap_margin", "warn-552"))
	if err != nil || warn.GateBrezinShanksSafe || warn.Verdict != "WARN_BREZINSHANKS_BUDGET_MARGIN" {
		t.Fatalf("warn preset failed: %+v err=%v", warn, err)
	}
	over, err := brezinshanks.SolveBrezinShanks(brezinshanks.PresetBrezinShanksSpec("overcap_theta_breach", "over-552"))
	if err != nil || over.GateBrezinShanksSafe || over.Verdict != "BLOCK_BREZINSHANKS_CAP_BREACH" {
		t.Fatalf("overcap preset failed: %+v err=%v", over, err)
	}
}
