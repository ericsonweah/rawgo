package kripke

import (
	"errors"
	"testing"
)

func TestArtemovJustificationLogicLPGettierAndOmniscienceSuite(t *testing.T) {
	rep, err := VerifyGettierAndOmniscienceSuite()
	if err != nil {
		t.Fatalf("VerifyGettierAndOmniscienceSuite failed: %v", err)
	}
	if !rep.AllChecksPassed {
		t.Fatalf("expected all v0.3.0 Justification Logic LP checks to pass, got %+v", rep)
	}
	if rep.SynthesizedChainPolynomial != "(c5 * (c4 * (c3 * (c2 * (c1 * x)))))" {
		t.Fatalf("unexpected synthesized Modus Ponens chain polynomial: %q", rep.SynthesizedChainPolynomial)
	}
	if rep.SynthesizedChainDepth != 5 || rep.SynthesizedChainComplexity != 11 {
		t.Fatalf("unexpected chain depth/complexity: depth=%d complexity=%d", rep.SynthesizedChainDepth, rep.SynthesizedChainComplexity)
	}
	if !rep.GettierStoppedClockLocalJTBHolds || !rep.GettierStoppedClockFactiveKnowsFails || !rep.CalibratedNTPCertificateSucceeds {
		t.Fatalf("unexpected Gettier stopped-clock results: %+v", rep)
	}
	if !rep.InternalizationLemmaVerified || !rep.ModalRealizationPrinciplesVerified {
		t.Fatalf("expected Internalization Lemma & S4->LP realizations verified, got %+v", rep)
	}
}

func TestProofTermAlgebraMonotonicityCheckAndFailClosedLP(t *testing.T) {
	// 1. Verify ProofTerm String, Depth, Complexity, PSum (+), and PCheck (!)
	x := PVar("x")
	y := PVar("y")
	c := PConst("c_ax")
	poly := PCheck(PSum(PApp(c, x), y))
	if poly.String() != "!((c_ax * x) + y)" {
		t.Fatalf("unexpected ProofTerm.String(): %q", poly.String())
	}
	if poly.Depth() != 3 || poly.Complexity() != 6 {
		t.Fatalf("unexpected ProofTerm metrics: depth=%d complexity=%d", poly.Depth(), poly.Complexity())
	}

	// 2. Verify R-monotonicity violation detection when w0 -> w1 drops evidence without AutoPropagateMonotone
	p := LPAtom("p")
	q := LPAtom("q")
	nonMonoModel := FittingModel{
		Worlds: []State{
			{ID: "w0", Initial: true, Labels: []string{"p", "q"}},
			{ID: "w1", Initial: false, Labels: []string{"p", "q"}},
		},
		Relations: []Transition{
			{From: "w0", To: "w1"},
		},
		AutoCloseS4:           true,
		AutoPropagateMonotone: false,
		Evidence: []WorldEvidenceEntry{
			{World: "w0", Term: x, Formula: p}, // missing at w1!
			{World: "*", Term: y, Formula: q},
		},
		Properties: []NamedLPProperty{
			{Name: "sum_justifies_q", Formula: LPJustified(PSum(x, y), q)},
			{Name: "iff_and_or_top_bot_sanity", Formula: LPIff(LPAnd(LPTop(), LPOr(p, LPBot())), p)},
		},
	}
	res, err := CheckJustificationLP(nonMonoModel)
	if err != nil {
		t.Fatalf("CheckJustificationLP failed: %v", err)
	}
	if !res.S4FrameVerified || !res.AllPropertiesHold {
		t.Fatalf("expected S4 frame and properties to hold, got %+v", res)
	}
	if res.EvidenceMonotonicityVerified || len(res.MonotonicityViolations) == 0 {
		t.Fatalf("expected R-monotonicity violation to be detected when w0->w1 drops E(w0,x), got %+v", res)
	}

	// 3. Verify VerifyLPInternalizationLemma on canonical modal principles & fail-closed rejection on contingent formulas
	appPrinciple := LPImplies(
		LPJustified(x, LPImplies(p, q)),
		LPImplies(LPJustified(y, p), LPJustified(PApp(x, y), q)),
	)
	internApp, err := VerifyLPInternalizationLemma(appPrinciple, nil)
	if err != nil || !internApp.FittingSoundnessOK {
		t.Fatalf("VerifyLPInternalizationLemma on Application axiom failed: err=%v res=%+v", err, internApp)
	}

	// Contingent / invalid formula (x : p) -> (x : q) MUST fail closed with ErrLPUnprovable!
	invalidFormula := LPImplies(LPJustified(x, p), LPJustified(x, q))
	if _, err := VerifyLPInternalizationLemma(invalidFormula, nil); !errors.Is(err, ErrLPUnprovable) {
		t.Fatalf("expected ErrLPUnprovable on invalid LP formula, got %v", err)
	}
}

func BenchmarkJustificationLogicLPAndGettier(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		rep, err := VerifyGettierAndOmniscienceSuite()
		if err != nil || !rep.AllChecksPassed {
			b.Fatalf("justification logic LP benchmark failed: err=%v rep=%+v", err, rep)
		}
	}
}
