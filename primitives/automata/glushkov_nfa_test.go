package automata

import (
	"reflect"
	"testing"
)

func TestCompileRegexGlushkovNFA(t *testing.T) {
	rep, err := CompileRegexGlushkovNFA("(a|b)*abb", []string{"abb", "babb", "ab", ""})
	if err != nil {
		t.Fatalf("CompileRegexGlushkovNFA failed: %v", err)
	}
	if rep.NumPositions != 5 || rep.NumNFAStates != 6 || !rep.EpsilonFreeVerified || !rep.HomogeneousIncomingVerified || !rep.SubsetDeterminizationEquivalenceVerified {
		t.Fatalf("unexpected AutomataGlushkovReport: %+v", rep)
	}
	if !reflect.DeepEqual(rep.AcceptedInputs, []bool{true, true, false, false}) {
		t.Fatalf("unexpected AcceptedInputs: %v", rep.AcceptedInputs)
	}
}
