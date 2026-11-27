package bulirschstoer_test

import (
	"math"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/bulirschstoer"
)

func TestExactRationalPade22AndPoleDetection(t *testing.T) {
	// Degree (2, 2) rational function reproduced to machine precision from n = 5 support nodes!
	f := func(x float64) float64 {
		return (1.0 + 2.1*x + 0.75*x*x) / (1.0 + 0.9*x + 0.35*x*x)
	}
	xs := []float64{0.0, 0.25, 0.50, 0.75, 1.0}
	ys := make([]float64, len(xs))
	for i, x := range xs {
		ys[i] = f(x)
	}

	for s := 0; s <= 40; s++ {
		q := float64(s) / 40.0
		ev, err := bulirschstoer.EvalRational(xs, ys, q)
		if err != nil || ev.PoleDetected {
			t.Fatalf("EvalRational(%f) unexpected error/pole: %+v err=%v", q, ev, err)
		}
		if diff := math.Abs(ev.Value - f(q)); diff > 1e-13 {
			t.Fatalf("EvalRational(%f) = %.16f, want %.16f (diff=%e)", q, ev.Value, f(q), diff)
		}
	}

	// Genuine simple pole f(x) = 1 / (x - 0.5) sampled at {0.0, 0.25, 0.75} and queried at x = 0.5!
	poleRes, err := bulirschstoer.EvalRational([]float64{0.0, 0.25, 0.75}, []float64{-2.0, -4.0, 4.0}, 0.5)
	if err != nil || !poleRes.PoleDetected {
		t.Fatalf("expected PoleDetected at true pole x=0.5 of 1/(x-0.5), got %+v err=%v", poleRes, err)
	}
}

func TestPresetsAndNevilleOutperformance(t *testing.T) {
	opt, err := bulirschstoer.SolveBulirschStoer(bulirschstoer.PresetBulirschStoerSpec("certified_bulirsch_optimal", "opt-520"))
	if err != nil || !opt.GateBulirschStoerSafe || opt.Verdict != bulirschstoer.VerdictCertifiedBulirschOptimal || opt.PrimitiveOrdinal != 520 {
		t.Fatalf("unexpected optimal plan: %+v err=%v", opt, err)
	}
	if !opt.RationalOutperformsNeville || !opt.SupportInterpolationExactOK || !opt.DiagonalTableauPoleFreeOK {
		t.Fatalf("expected Bulirsch-Stoer to outperform Neville polynomial pole-free: %+v", opt)
	}

	warn, err := bulirschstoer.SolveBulirschStoer(bulirschstoer.PresetBulirschStoerSpec("elevated_bulirsch_margin_warn", "warn-520"))
	if err != nil || !warn.GateBulirschStoerSafe || warn.Verdict != bulirschstoer.VerdictWarnBulirschMargin {
		t.Fatalf("unexpected warn plan: %+v err=%v", warn, err)
	}

	overcap, err := bulirschstoer.SolveBulirschStoer(bulirschstoer.PresetBulirschStoerSpec("critical_bulirsch_overcap", "overcap-520"))
	if err != nil || overcap.GateBulirschStoerSafe || overcap.Verdict != bulirschstoer.VerdictCriticalBulirschOvercap {
		t.Fatalf("unexpected overcap plan: %+v err=%v", overcap, err)
	}
}
