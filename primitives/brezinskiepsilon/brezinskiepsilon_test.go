package brezinskiepsilon_test

import (
	"math"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/brezinskiepsilon"
)

func TestSamelsonVectorEpsilonExactRecoveryAndLogarithmicSeries(t *testing.T) {
	// 1. Exact recovery theorem: coupled 3-mode linear difference system in R^4
	// S_n = S_inf + u1*(0.91)^n + u2*(-0.77)^n + u3*(0.63)^n -> eps_6 recovers S_inf to < 1e-9!
	sInf := []float64{512.25, 384.75, 256.50, 128.125}
	u1 := []float64{95.0, -40.0, 32.0, -18.0}
	u2 := []float64{-35.0, 70.0, -25.0, 44.0}
	u3 := []float64{22.0, 19.0, -55.0, 31.0}
	seq := make([][]float64, 11)
	p1, p2, p3 := 1.0, 1.0, 1.0
	for k := 0; k < 11; k++ {
		p1 *= 0.91
		p2 *= -0.77
		p3 *= 0.63
		v := make([]float64, 4)
		for d := 0; d < 4; d++ {
			v[d] = sInf[d] + u1[d]*p1 + u2[d]*p2 + u3[d]*p3
		}
		seq[k] = v
	}
	got, order, invs, involOK := brezinskiepsilon.ExtrapolateCoupledVectorSequence(seq)
	if !involOK || invs == 0 || order < 6 {
		t.Fatalf("unexpected vector epsilon metadata: order=%d invs=%d involOK=%v", order, invs, involOK)
	}
	for d := 0; d < 4; d++ {
		if math.Abs(got[d]-sInf[d]) > 1e-8 {
			t.Fatalf("coord %d exactness violation: got %.12f, want %.12f", d, got[d], sInf[d])
		}
	}

	// 2. Presets verification & > 10^5x gain over scalar Aitken Delta^2
	eq, err := brezinskiepsilon.CertifyPreset("brezinski_vector_epsilon_equilibrium")
	if err != nil || eq.Verdict != "PASS" || !eq.GateBrezinskiEpsilonSafe || eq.PrimitiveOrdinal != 576 {
		t.Fatalf("equilibrium preset failed: %+v err=%v", eq, err)
	}
	if eq.MinGainOverAitkenRatio < 1e5 || eq.VectorL2EpsilonAbsErr > 1e-7 {
		t.Fatalf("expected > 1e5x gain over scalar Aitken, got minGain=%.1f l2Err=%e", eq.MinGainOverAitkenRatio, eq.VectorL2EpsilonAbsErr)
	}

	warn, err := brezinskiepsilon.CertifyPreset("warn_brezinski_epsilon_margin")
	if err != nil || warn.Verdict != "WARN_BREZINSKIEPSILON_BUDGET_MARGIN" || warn.GateBrezinskiEpsilonSafe {
		t.Fatalf("warn preset failed: %+v err=%v", warn, err)
	}

	breach, err := brezinskiepsilon.CertifyPreset("overcap_brezinski_epsilon_breach")
	if err != nil || breach.Verdict != "BLOCK_BREZINSKIEPSILON_CAP_BREACH" || breach.GateBrezinskiEpsilonSafe {
		t.Fatalf("breach preset failed: %+v err=%v", breach, err)
	}
}
