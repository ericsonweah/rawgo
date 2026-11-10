package glushkov

import "testing"

func TestGlushkovPositionAutomatonAndDeterminization(t *testing.T) {
	// Classic Berry-Sethi / Dragon Book benchmark: (a|b)*abb (5 symbol positions -> 6-state epsilon-free NFA, 4-state DFA)
	res, err := BuildPositionAutomaton(CompileRequest{
		Pattern: "(a|b)*abb",
		TestInputs: []string{
			"abb",
			"aabb",
			"babb",
			"ababb",
			"",
			"ab",
			"abba",
			"bbb",
		},
	})
	if err != nil {
		t.Fatalf("BuildPositionAutomaton failed: %v", err)
	}
	if res.NumPositions != 5 || res.NumNFAStates != 6 || res.Nullable {
		t.Fatalf("expected 5 positions and 6 NFA states (non-nullable), got %+v", res)
	}
	if !res.EpsilonFreeVerified || !res.StandardInitialZeroInDegreeVerified || !res.HomogeneousIncomingVerified || !res.QuadraticTransitionBoundVerified || !res.SubsetDeterminizationEquivalenceVerified {
		t.Fatalf("formal Glushkov verification flags failed: %+v", res)
	}
	wantAccept := []bool{true, true, true, true, false, false, false, false}
	for i, want := range wantAccept {
		ev := res.Evaluations[i]
		if ev.AcceptedNFA != want || ev.AcceptedDFA != want || ev.AcceptedBrzozowski != want {
			t.Fatalf("input %q evaluation mismatch: got %+v, want %v", ev.Input, ev, want)
		}
	}
}

func TestGlushkovCharacterClassesQuantifiersAndSyntaxErrors(t *testing.T) {
	// Nullable expression with +, ?, character classes, and escapes
	res, err := BuildPositionAutomaton(CompileRequest{
		Pattern:    "([a-c]+\\.)?([0-1]*)",
		TestInputs: []string{"", "010", "ab.10", "c.", "d.1", ".1"},
	})
	if err != nil {
		t.Fatalf("complex regex failed: %v", err)
	}
	if !res.Nullable || !res.EpsilonFreeVerified || !res.HomogeneousIncomingVerified || !res.SubsetDeterminizationEquivalenceVerified {
		t.Fatalf("unexpected complex regex Glushkov result: %+v", res)
	}
	want := []bool{true, true, true, true, false, false}
	for i, w := range want {
		if res.Evaluations[i].AcceptedNFA != w || res.Evaluations[i].AcceptedDFA != w {
			t.Fatalf("input %q mismatch: %+v, want %v", res.Evaluations[i].Input, res.Evaluations[i], w)
		}
	}

	for _, bad := range []string{"(ab", "ab)", "*a", "a|+", "[z-a]", "[]", "abc\\"} {
		if _, err := BuildPositionAutomaton(CompileRequest{Pattern: bad}); err == nil {
			t.Fatalf("expected syntax error for invalid regex %q", bad)
		}
	}
}
