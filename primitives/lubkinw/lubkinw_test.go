package lubkinw_test

import (
	"math"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/lubkinw"
)

func TestLubkinWLogarithmicAndAlternatingAcceleration(t *testing.T) {
	// Basel sum_{k=1}^19 1/k^2 -> pi^2/6
	sums := make([]float64, 19)
	acc := 0.0
	for k := 1; k <= 19; k++ {
		fk := float64(k)
		acc += 1.0 / (fk * fk)
		sums[k-1] = acc
	}
	est, order, err := lubkinw.AccelerateLubkinW(sums)
	if err != nil {
		t.Fatalf("AccelerateLubkinW: %v", err)
	}
	exact := math.Pi * math.Pi / 6.0
	rawErr := math.Abs(sums[len(sums)-1] - exact)
	if order < 2 || math.Abs(est-exact) > 5e-5 || rawErr/math.Abs(est-exact) < 1000 {
		t.Fatalf("expected >1000x Lubkin W convergence on zeta(2), got est=%.12f exact=%.12f err=%e order=%d", est, exact, math.Abs(est-exact), order)
	}

	// Alternating eta(2) = sum_{k=1}^19 (-1)^{k-1}/k^2 -> pi^2/12
	alt := make([]float64, 19)
	accAlt := 0.0
	sgn := 1.0
	for k := 1; k <= 19; k++ {
		fk := float64(k)
		accAlt += sgn / (fk * fk)
		alt[k-1] = accAlt
		sgn = -sgn
	}
	estAlt, _, err := lubkinw.AccelerateLubkinW(alt)
	if err != nil || math.Abs(estAlt-(math.Pi*math.Pi/12.0)) > 1e-9 {
		t.Fatalf("expected <1e-9 Lubkin W convergence on alternating eta(2), got est=%.12f err=%v", estAlt, err)
	}
}

func TestLubkinWPresets(t *testing.T) {
	opt, err := lubkinw.SolveLubkinW(lubkinw.PresetLubkinWSpec("lubkin_w_horizon_equilibrium", "test-opt"))
	if err != nil || !opt.GateLubkinWSafe || opt.Verdict != "PASS" || opt.PrimitiveOrdinal != 556 || opt.MinGainOverAitkenRatio < 100 {
		t.Fatalf("equilibrium preset failed: %+v err=%v", opt, err)
	}
	warn, err := lubkinw.SolveLubkinW(lubkinw.PresetLubkinWSpec("warn_lubkin_w_cap_margin", "test-warn"))
	if err != nil || warn.GateLubkinWSafe || warn.Verdict != "WARN_LUBKINW_BUDGET_MARGIN" {
		t.Fatalf("warn preset failed: %+v err=%v", warn, err)
	}
	over, err := lubkinw.SolveLubkinW(lubkinw.PresetLubkinWSpec("overcap_lubkin_w_breach", "test-over"))
	if err != nil || over.GateLubkinWSafe || over.Verdict != "BLOCK_LUBKINW_CAP_BREACH" {
		t.Fatalf("overcap preset failed: %+v err=%v", over, err)
	}
}
