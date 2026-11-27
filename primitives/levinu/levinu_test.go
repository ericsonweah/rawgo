package levinu

import (
	"math"
	"testing"
)

func TestLevinUBaselZeta2AperyZeta3AndAlternatingLn2(t *testing.T) {
	// 1. Basel logarithmic series sum_{k=1}^10 1/k^2 -> pi^2/6 (where Shanks/Aitken stagnates!)
	basel, exactBasel := buildZetaSpendSeries(0.0, 1.0, 2.0, 10)
	estBasel, ordK, aitkenBasel, unityOK, err := ExtrapolateLevinU(basel, 1.0)
	if err != nil || !unityOK {
		t.Fatalf("Basel ExtrapolateLevinU failed: err=%v unity=%v", err, unityOK)
	}
	levErr := math.Abs(estBasel - exactBasel)
	aitErr := math.Abs(aitkenBasel - exactBasel)
	if levErr > 1e-6 || levErr*1000 >= aitErr || ordK < 4 {
		t.Fatalf("expected Levin-u (<1e-6) to beat Aitken by >1000x on Basel pi^2/6: levinErr=%.2e aitkenErr=%.2e ordK=%d",
			levErr, aitErr, ordK)
	}

	// 2. Apery's constant zeta(3) = sum_{k=1}^10 1/k^3
	apery, exactApery := buildZetaSpendSeries(0.0, 1.0, 3.0, 10)
	estApery, _, _, _, err := ExtrapolateLevinU(apery, 1.0)
	if err != nil || math.Abs(estApery-exactApery) > 1e-7 {
		t.Fatalf("expected <1e-7 error on 10-term Apery zeta(3), got est=%.10f exact=%.10f err=%v", estApery, exactApery, err)
	}

	// 3. Alternating harmonic series sum_{k=1}^10 (-1)^{k-1}/k -> ln(2)
	ln2Seq, exactLn2 := buildAlternatingLog2Series(0.0, 1.0, 10)
	estLn2, _, _, _, err := ExtrapolateLevinU(ln2Seq, 1.0)
	if err != nil || math.Abs(estLn2-exactLn2) > 1e-8 {
		t.Fatalf("expected <1e-8 error on 10-term alternating ln(2), got est=%.10f exact=%.10f err=%v", estLn2, exactLn2, err)
	}
}

func TestLevinUPresetsAndLogarithmicOvercapDetection(t *testing.T) {
	passSpec := PresetLevinUSpec("convergent_logarithmic_sla_tail", "levin-pass")
	passRep, err := SolveLevinU(passSpec)
	if err != nil {
		t.Fatalf("SolveLevinU(pass): %v", err)
	}
	if passRep.PrimitiveOrdinal != 528 || passRep.Verdict != "PASS" || !passRep.GateLevinUSafe || !passRep.LevinOutperformsAitkenOK {
		t.Fatalf("unexpected pass report: %+v", passRep)
	}
	passRep2, _ := SolveLevinU(passSpec)
	if passRep.ProofDigestSHA256 != passRep2.ProofDigestSHA256 {
		t.Fatalf("non-deterministic digest: %s vs %s", passRep.ProofDigestSHA256, passRep2.ProofDigestSHA256)
	}

	warnRep, err := SolveLevinU(PresetLevinUSpec("warn_harmonic_amortization_margin", "levin-warn"))
	if err != nil || warnRep.Verdict != "WARN_LEVINU_BUDGET_MARGIN" || !warnRep.GateLevinUSafe {
		t.Fatalf("unexpected warn report: %+v err=%v", warnRep, err)
	}

	overRep, err := SolveLevinU(PresetLevinUSpec("overcap_logarithmic_tail_breach", "levin-overcap"))
	if err != nil {
		t.Fatalf("SolveLevinU(overcap): %v", err)
	}
	// Raw partial sum (< $960) looks safe while Levin-u exposes ~$983.73 > $960.00!
	if overRep.TotalRawLastPartialUSD >= overRep.WindowBudgetCapUSD {
		t.Fatalf("expected raw partial ($%.2f) < cap ($%.2f)", overRep.TotalRawLastPartialUSD, overRep.WindowBudgetCapUSD)
	}
	if overRep.Verdict != "BLOCK_LEVINU_CAP_BREACH" || overRep.GateLevinUSafe || overRep.TotalLevinUExtrapolatedUSD <= overRep.WindowBudgetCapUSD {
		t.Fatalf("unexpected overcap report: %+v", overRep)
	}
}
