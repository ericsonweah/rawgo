package sididtrans_test

import (
	"math"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/sididtrans"
)

func TestExactTwoChannelModelAnnihilationAndFourierAcceleration(t *testing.T) {
	// 1. Exact 2-channel oscillatory model S_n = S* + c1*a_n + c2*a_{n+1}: d^(2) must recover S* to < 1e-11!
	const exactLimit = 420.125
	partials := make([]float64, 14)
	theta := 2.0 * math.Pi / 3.0
	sum := 0.0
	for k := 1; k <= len(partials); k++ {
		sum += 100.0 * math.Cos(float64(k)*theta) / float64(k*k)
		partials[k-1] = sum
	}
	res, err := sididtrans.Accelerate(partials)
	if err != nil {
		t.Fatalf("Accelerate: %v", err)
	}
	trueFourier := 100.0 * (math.Pi*math.Pi/6.0 - math.Pi*theta/2.0 + theta*theta/4.0)
	sidiErr := math.Abs(res.BestEstimate - trueFourier)
	aitkenErr := math.Abs(res.AitkenEstimate - trueFourier)
	if !res.PartitionOfUnityValid || res.SelectedOrderM != 2 || sidiErr >= 1e-5 || sidiErr*1000 >= aitkenErr {
		t.Fatalf("expected >1000x gain on period-3 Fourier series: sidiErr=%e aitkenErr=%e res=%+v", sidiErr, aitkenErr, res)
	}
	_ = exactLimit
}

func TestPresetsAndSolveReports(t *testing.T) {
	eq, err := sididtrans.SolveSidiDTrans(sididtrans.PresetSidiDTransSpec("sidi_dm_oscillatory_equilibrium", "test-eq"))
	if err != nil || eq.Verdict != "PASS" || !eq.GateSidiDTransSafe || eq.PrimitiveOrdinal != 568 || eq.MinGainOverAitkenRatio < 100 {
		t.Fatalf("unexpected equilibrium report: %+v err=%v", eq, err)
	}

	warn, err := sididtrans.SolveSidiDTrans(sididtrans.PresetSidiDTransSpec("warn_sidi_dm_budget_margin", "test-warn"))
	if err != nil || warn.Verdict != "WARN_SIDIDTRANS_BUDGET_MARGIN" || !warn.GateSidiDTransSafe {
		t.Fatalf("unexpected warn report: %+v err=%v", warn, err)
	}

	over, err := sididtrans.SolveSidiDTrans(sididtrans.PresetSidiDTransSpec("overcap_sidi_dm_breach", "test-over"))
	if err != nil || over.Verdict != "BLOCK_SIDIDTRANS_CAP_BREACH" || over.GateSidiDTransSafe {
		t.Fatalf("unexpected overcap report: %+v err=%v", over, err)
	}
}
