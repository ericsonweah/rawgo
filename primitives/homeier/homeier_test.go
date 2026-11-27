package homeier

import (
	"math"
	"testing"
)

func TestExactInversePochhammerAnnihilationAndBaselZeta2Acceleration(t *testing.T) {
	// 1A. Pure 1-term power-law tail s_n = 42.5 + 7.0/(1+n): exact machine-precision annihilation in 1 step!
	const wantLimit = 42.5
	pure := make([]float64, 6)
	for n := 0; n < len(pure); n++ {
		pure[n] = wantLimit + 7.0/(1.0+float64(n))
	}
	pEst, _, pRaw, _, pUnity, err := AccelerateHomeierJ(pure, 1.0, "u")
	if err != nil || !pUnity || math.Abs(pEst-wantLimit) > 1e-13 || math.Abs(pRaw-wantLimit) < 1.0 {
		t.Fatalf("expected machine-precision annihilation on 1/(1+n), got est=%.16f raw=%.6f unity=%v err=%v", pEst, pRaw, pUnity, err)
	}

	// 1B. Multi-term inverse-Pochhammer sequence s_n = 42.5 + 7/(1+n) - 3.5/((1+n)(2+n))
	synth := make([]float64, 15)
	for n := 0; n < len(synth); n++ {
		nf := float64(n)
		synth[n] = wantLimit + 7.0/(1.0+nf) - 3.5/((1.0+nf)*(2.0+nf))
	}
	est, _, raw, _, unityOK, err := AccelerateHomeierJ(synth, 1.0, "u")
	if err != nil || !unityOK {
		t.Fatalf("AccelerateHomeierJ(synth): err=%v unityOK=%v", err, unityOK)
	}
	if math.Abs(est-wantLimit) > 1e-6 || math.Abs(raw-wantLimit) < 0.4 {
		t.Fatalf("expected < 1e-6 error (>10^6x gain) on multi-term inverse-Pochhammer sequence, got est=%.15f raw=%.6f", est, raw)
	}

	// 2. Basel zeta(2) = pi^2 / 6 from 15 monotone partial sums (where Aitken Delta^2 fails to accelerate!)
	basel := make([]float64, 15)
	acc := 0.0
	for k := 1; k <= len(basel); k++ {
		kf := float64(k)
		acc += 1.0 / (kf * kf)
		basel[k-1] = acc
	}
	bEst, aEst, rEst, _, bUnity, err := AccelerateHomeierJ(basel, 1.0, "u")
	if err != nil || !bUnity {
		t.Fatalf("AccelerateHomeierJ(basel): err=%v unity=%v", err, bUnity)
	}
	wantBasel := math.Pi * math.Pi / 6.0
	if math.Abs(bEst-wantBasel) > 5e-8 || math.Abs(bEst-wantBasel)*100000 > math.Abs(aEst-wantBasel) || math.Abs(bEst-wantBasel) >= math.Abs(rEst-wantBasel) {
		t.Fatalf("expected >=100000x gain over Aitken on Basel zeta(2), got homeierErr=%.3e aitkenErr=%.3e rawErr=%.3e",
			math.Abs(bEst-wantBasel), math.Abs(aEst-wantBasel), math.Abs(rEst-wantBasel))
	}
}

func TestPresets540thMilestonePassWarnAndOvercap(t *testing.T) {
	pass, err := SolveHomeier(PresetHomeierSpec("homeier_j_horizon_equilibrium", "pass-540"))
	if err != nil || pass.Verdict != "PASS" || !pass.GateHomeierSafe || pass.PrimitiveOrdinal != 540 || !pass.HomeierOutperformsAitkenOK {
		t.Fatalf("unexpected 540th pass report: %+v err=%v", pass, err)
	}
	warn, err := SolveHomeier(PresetHomeierSpec("warn_homeier_j_cap_margin", "warn-540"))
	if err != nil || warn.Verdict != "WARN_HOMEIER_BUDGET_MARGIN" || !warn.GateHomeierSafe {
		t.Fatalf("unexpected 540th warn report: %+v err=%v", warn, err)
	}
	over, err := SolveHomeier(PresetHomeierSpec("overcap_homeier_j_breach", "over-540"))
	if err != nil || over.Verdict != "BLOCK_HOMEIER_CAP_BREACH" || over.GateHomeierSafe {
		t.Fatalf("unexpected 540th overcap report: %+v err=%v", over, err)
	}
}
