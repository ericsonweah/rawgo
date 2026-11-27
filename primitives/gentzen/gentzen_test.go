package gentzen

import "testing"

func TestCutEliminationHauptsatzAndSubformulaProperty(t *testing.T) {
	rep, err := BuildCutEliminationHauptsatzBenchmark()
	if err != nil {
		t.Fatalf("BuildCutEliminationHauptsatzBenchmark failed: %v", err)
	}
	if !rep.ProofTreeValidVerified || !rep.CutFreeHauptsatzVerified ||
		!rep.SubformulaPropertyVerified || !rep.TruthTableSemanticSoundnessVerified {
		t.Fatalf("expected all Hauptsatz certificates verified, got %+v", rep)
	}
	if rep.InitialCutCount != 2 || rep.InitialSubformulaPropertyHolds || rep.CutFreeCutCount != 0 {
		t.Fatalf("unexpected cut counts or subformula flags: initCuts=%d initSubf=%v finalCuts=%d",
			rep.InitialCutCount, rep.InitialSubformulaPropertyHolds, rep.CutFreeCutCount)
	}
}

func TestPeirceClassicalLKVsIntuitionisticLJKripkeSeparation(t *testing.T) {
	rep, err := BuildPeirceClassicalVsIntuitionisticBenchmark()
	if err != nil {
		t.Fatalf("BuildPeirceClassicalVsIntuitionisticBenchmark failed: %v", err)
	}
	if !rep.LKProvable || rep.LJProvable || !rep.ProofTreeValidVerified ||
		!rep.CutFreeHauptsatzVerified || !rep.SubformulaPropertyVerified ||
		!rep.KripkeCountermodelVerified || !rep.TruthTableSemanticSoundnessVerified {
		t.Fatalf("unexpected Peirce LK/LJ separation report: %+v", rep)
	}

	// Glivenko's double-negated Excluded Middle ~~(P | ~P) MUST be provable in Intuitionistic LJ,
	// whereas bare Excluded Middle (P | ~P) MUST be refuted in LJ with a verified Kripke countermodel!
	P := Atom("P")
	lem := Or(P, Not(P))
	ljLEM, err := ProveSequent(Sequent{Succedent: []Formula{lem}}, CalculusLJ)
	if err != nil || ljLEM.Provable || !ljLEM.TruthTableSemanticSoundnessVerified {
		t.Fatalf("expected (P | ~P) unprovable in LJ with Kripke countermodel, got %+v err=%v", ljLEM, err)
	}
	dnLEM := Not(Not(lem))
	ljDNLEM, err := ProveSequent(Sequent{Succedent: []Formula{dnLEM}}, CalculusLJ)
	if err != nil || !ljDNLEM.Provable || !ljDNLEM.ProofTreeValidVerified || !ljDNLEM.SubformulaPropertyVerified {
		t.Fatalf("expected ~~(P | ~P) provable in LJ, got %+v err=%v", ljDNLEM, err)
	}
}

func TestMaeharaCraigInterpolationSynthesis(t *testing.T) {
	rep, err := BuildMaeharaCraigInterpolationBenchmark()
	if err != nil {
		t.Fatalf("BuildMaeharaCraigInterpolationBenchmark failed: %v", err)
	}
	if !rep.LeftEntailsInterpolantVerified || !rep.InterpolantEntailsRightVerified ||
		!rep.ProofTreeValidVerified || !rep.CutFreeHauptsatzVerified ||
		!rep.SubformulaPropertyVerified || !rep.CraigInterpolantVocabularyVerified ||
		!rep.TruthTableSemanticSoundnessVerified {
		t.Fatalf("expected all Craig interpolation certificates verified, got %+v", rep)
	}
}
