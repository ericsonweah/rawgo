package levinutransform_test

import (
	"math"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/levinutransform"
)

func TestLevinUTransformTwoComponentAnnihilationAndAperyZeta3(t *testing.T) {
	if levinutransform.PrimitiveOrdinal != 548 {
		t.Fatalf("expected ordinal 548, got %d", levinutransform.PrimitiveOrdinal)
	}

	// 1. Exact 2-eigenvalue geometric remainder A_n = 128.5 + 9*(-0.7)^n + 4*(0.5)^n:
	// Satisfies homogeneous constant-coefficient 2nd-order difference equation, so d^(2) with k=1 annihilates to <1e-12!
	twoMode := make([]float64, 10)
	for n := 0; n < len(twoMode); n++ {
		twoMode[n] = 128.5 + 9.0*math.Pow(-0.7, float64(n)) + 4.0*math.Pow(0.5, float64(n))
	}
	est2, _, unityOK, err := levinutransform.AccelerateLevinDm(twoMode, 2, "alternating", 1.0)
	if err != nil || !unityOK {
		t.Fatalf("AccelerateLevinDm(twoMode): unity=%v err=%v", unityOK, err)
	}
	if math.Abs(est2-128.5) > 1e-11 {
		t.Fatalf("expected <1e-11 error on 2-eigenvalue sequence, got %.15f (err=%.3e)", est2, math.Abs(est2-128.5))
	}

	// 2. Monotone Apery zeta(3) in 16 terms:
	const zeta3 = 1.2020569031595942854
	apery := make([]float64, 16)
	acc := 0.0
	for k := 1; k <= 16; k++ {
		fk := float64(k)
		acc += 1.0 / (fk * fk * fk)
		apery[k-1] = acc
	}
	estZ3, _, unityZ3, err := levinutransform.AccelerateLevinDm(apery, 1, "monotone", 1.0)
	if err != nil || !unityZ3 {
		t.Fatalf("AccelerateLevinDm(apery): unity=%v err=%v", unityZ3, err)
	}
	if math.Abs(estZ3-zeta3) > 1e-8 {
		t.Fatalf("expected <1e-8 error on 16-term Apery zeta(3), got %.15f (err=%.3e)", estZ3, math.Abs(estZ3-zeta3))
	}
}

func TestLevinUTransformPresets(t *testing.T) {
	for _, tc := range []struct {
		preset  string
		verdict string
		safe    bool
	}{
		{"levin_dm_horizon_equilibrium", "PASS", true},
		{"warn_levin_dm_cap_margin", "WARN_LEVINUTRANSFORM_BUDGET_MARGIN", false},
		{"overcap_levin_dm_breach", "BLOCK_LEVINUTRANSFORM_CAP_BREACH", false},
	} {
		rep, err := levinutransform.SolveLevinUTransform(levinutransform.PresetLevinUTransformSpec(tc.preset, "lvu-"+tc.preset))
		if err != nil || rep.Verdict != tc.verdict || rep.GateLevinUTransformSafe != tc.safe || !rep.PartitionOfUnityProvenOK || !rep.LevinDmOutperformsAitkenOK {
			t.Fatalf("unexpected report for %s: %+v err=%v", tc.preset, rep, err)
		}
	}
}
