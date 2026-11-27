package weniger

import (
	"math"
	"testing"
)

func TestWenigerDeltaResumsDivergentEulerFactorialAndAcceleratesEta2AndLn2(t *testing.T) {
	// 1. Factorially divergent Euler series sum_{m=0}^{12} (-1)^m m! (0.2)^{m+1}
	// Terms shrink until m=4..5 and then diverge factorially (at m=12, |a_12| ~ 0.392 > Borel sum!),
	// yet Weniger's Pochhammer delta-transform resums exact e^5 * E_1(5) = 0.1704221763 to < 1e-5!
	eulerSeq, exactBorel := buildEulerDivergentSeries(0.0, 1.0, 13)
	rawErr := math.Abs(eulerSeq[len(eulerSeq)-1] - exactBorel)
	if rawErr < 0.20 {
		t.Fatalf("expected raw 13-term Euler partial sum to diverge (>0.20 error), got %.4f", rawErr)
	}
	estEuler, ordK, aitkenEuler, unityOK, err := ExtrapolateWenigerDelta(eulerSeq, 1.0)
	if err != nil || !unityOK {
		t.Fatalf("ExtrapolateWenigerDelta(Euler) failed: err=%v unity=%v", err, unityOK)
	}
	wenErr := math.Abs(estEuler - exactBorel)
	aitErr := math.Abs(aitkenEuler - exactBorel)
	if wenErr > 1e-5 || wenErr*1e6 >= aitErr || ordK < 6 {
		t.Fatalf("expected Weniger-delta (<1e-5) to crush Aitken on divergent Euler series: wenErr=%.2e aitErr=%.2e ordK=%d",
			wenErr, aitErr, ordK)
	}

	// 2. Dirichlet eta(2) = pi^2/12
	etaSeq, exactEta2 := buildAlternatingEta2Series(0.0, 1.0, 10)
	estEta, _, _, _, err := ExtrapolateWenigerDelta(etaSeq, 1.0)
	if err != nil || math.Abs(estEta-exactEta2) > 1e-9 {
		t.Fatalf("expected <1e-9 error on 10-term Dirichlet eta(2), got est=%.12f exact=%.12f err=%v", estEta, exactEta2, err)
	}

	// 3. Alternating Mercator ln(2)
	ln2Seq, exactLn2 := buildMercatorLogSeries(0.0, 1.0, 1.0, 10)
	estLn2, _, _, _, err := ExtrapolateWenigerDelta(ln2Seq, 1.0)
	if err != nil || math.Abs(estLn2-exactLn2) > 1e-8 {
		t.Fatalf("expected <1e-8 error on 10-term Mercator ln(2), got est=%.12f exact=%.12f err=%v", estLn2, exactLn2, err)
	}
}

func TestWenigerPresetsAndDivergentOvercapDetection(t *testing.T) {
	passSpec := PresetWenigerSpec("resummed_euler_burst_sla", "wen-pass")
	passRep, err := SolveWeniger(passSpec)
	if err != nil {
		t.Fatalf("SolveWeniger(pass): %v", err)
	}
	if passRep.PrimitiveOrdinal != 532 || passRep.Verdict != "PASS" || !passRep.GateWenigerSafe || !passRep.WenigerOutperformsAitkenOK {
		t.Fatalf("unexpected pass report: %+v", passRep)
	}
	passRep2, _ := SolveWeniger(passSpec)
	if passRep.ProofDigestSHA256 != passRep2.ProofDigestSHA256 {
		t.Fatalf("non-deterministic digest: %s vs %s", passRep.ProofDigestSHA256, passRep2.ProofDigestSHA256)
	}

	warnRep, err := SolveWeniger(PresetWenigerSpec("warn_pochhammer_burst_margin", "wen-warn"))
	if err != nil || warnRep.Verdict != "WARN_WENIGER_BUDGET_MARGIN" || !warnRep.GateWenigerSafe {
		t.Fatalf("unexpected warn report: %+v err=%v", warnRep, err)
	}

	overRep, err := SolveWeniger(PresetWenigerSpec("overcap_divergent_burst_breach", "wen-overcap"))
	if err != nil {
		t.Fatalf("SolveWeniger(overcap): %v", err)
	}
	if overRep.TotalRawLastPartialUSD >= overRep.WindowBudgetCapUSD {
		t.Fatalf("expected raw partial ($%.2f) < cap ($%.2f)", overRep.TotalRawLastPartialUSD, overRep.WindowBudgetCapUSD)
	}
	if overRep.Verdict != "BLOCK_WENIGER_CAP_BREACH" || overRep.GateWenigerSafe || overRep.TotalWenigerResummedUSD <= overRep.WindowBudgetCapUSD {
		t.Fatalf("unexpected overcap report: %+v", overRep)
	}
}
