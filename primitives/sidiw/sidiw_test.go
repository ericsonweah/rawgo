package sidiw_test

import (
	"math"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/sidiw"
)

func TestSidiWExactPanelAnnihilationAndBaselZeta2(t *testing.T) {
	if sidiw.PrimitiveOrdinal != 544 {
		t.Fatalf("expected ordinal 544, got %d", sidiw.PrimitiveOrdinal)
	}

	// 1. Exact 1-panel asymptotic remainder A_n = 75.25 + 12 / (n + 1):
	// With monotone_integral omega_n = (n+1)*(A_{n+1}-A_n), A_n = S + omega_n * (-(n+2)/12 * ...).
	// Even cleaner: alternating geometric-modulated Poincare expansion A_n = 75.25 + (-1)^n / (n + 1):
	alt := make([]float64, 14)
	for n := 0; n < len(alt); n++ {
		sign := 1.0
		if n%2 == 1 {
			sign = -1.0
		}
		alt[n] = 75.25 + sign/float64(n+1)
	}
	estAlt, _, unityOK, err := sidiw.AccelerateSidiW(alt, "alternating_delta", 1.0)
	if err != nil || !unityOK {
		t.Fatalf("AccelerateSidiW(alt): unity=%v err=%v", unityOK, err)
	}
	if math.Abs(estAlt-75.25) > 1e-11 {
		t.Fatalf("expected <1e-11 error on alternating Poincare tail, got est=%.15f err=%.3e", estAlt, math.Abs(estAlt-75.25))
	}

	// 2. Monotone Basel zeta(2) = pi^2 / 6 in 15 partial sums:
	basel := make([]float64, 15)
	acc := 0.0
	for k := 1; k <= 15; k++ {
		acc += 1.0 / float64(k*k)
		basel[k-1] = acc
	}
	estBasel, _, unityBasel, err := sidiw.AccelerateSidiW(basel, "monotone_integral", 1.0)
	if err != nil || !unityBasel {
		t.Fatalf("AccelerateSidiW(basel): unity=%v err=%v", unityBasel, err)
	}
	exactZeta2 := math.Pi * math.Pi / 6.0
	if math.Abs(estBasel-exactZeta2) > 5e-8 {
		t.Fatalf("expected <5e-8 error on 15-term Basel zeta(2), got %.15f (err=%.3e)", estBasel, math.Abs(estBasel-exactZeta2))
	}
}

func TestSidiWPresets(t *testing.T) {
	for _, tc := range []struct {
		preset  string
		verdict string
		safe    bool
	}{
		{"sidi_w_asymptotic_equilibrium", "PASS", true},
		{"warn_sidi_w_cap_margin", "WARN_SIDIW_BUDGET_MARGIN", false},
		{"overcap_sidi_w_breach", "BLOCK_SIDIW_CAP_BREACH", false},
	} {
		rep, err := sidiw.SolveSidiW(sidiw.PresetSidiWSpec(tc.preset, "sdw-"+tc.preset))
		if err != nil {
			t.Fatalf("SolveSidiW(%s): %v", tc.preset, err)
		}
		if rep.Verdict != tc.verdict || rep.GateSidiWSafe != tc.safe || !rep.PartitionOfUnityProvenOK || !rep.SidiWOutperformsAitkenOK {
			t.Fatalf("unexpected report for %s: %+v", tc.preset, rep)
		}
	}
}
