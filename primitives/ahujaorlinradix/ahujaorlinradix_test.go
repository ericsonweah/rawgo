package ahujaorlinradix_test

import (
	"math/rand"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/ahujaorlinradix"
)

func Test250RandomNetworksMatchEdmondsKarpAndStrongDuality(t *testing.T) {
	rng := rand.New(rand.NewSource(91_586_2026))
	for trial := 0; trial < 250; trial++ {
		n := 5 + rng.Intn(14)
		s := 0
		sink := n - 1
		edgeCount := n + rng.Intn(3*n)
		arcs := make([]ahujaorlinradix.DirectedArc, 0, edgeCount)
		for e := 0; e < edgeCount; e++ {
			u := rng.Intn(n)
			v := rng.Intn(n)
			if u == v {
				continue
			}
			capVal := int64(1 + rng.Intn(250))
			arcs = append(arcs, ahujaorlinradix.DirectedArc{From: u, To: v, Capacity: capVal})
		}
		flow, cutCap, _, _, invOK, err := ahujaorlinradix.SolveExcessScalingRadix(n, s, sink, arcs)
		if err != nil {
			t.Fatalf("trial %d SolveExcessScalingRadix error: %v", trial, err)
		}
		ek := ahujaorlinradix.EdmondsKarpMaxFlow(n, s, sink, arcs)
		if !invOK || flow != cutCap || flow != ek {
			t.Fatalf("trial %d mismatch: invOK=%v flow=%d cutCap=%d ek=%d", trial, invOK, flow, cutCap, ek)
		}
	}
}

func TestPresetsAndOrdinal586(t *testing.T) {
	if ahujaorlinradix.PrimitiveOrdinal != 586 {
		t.Fatalf("expected ordinal 586, got %d", ahujaorlinradix.PrimitiveOrdinal)
	}
	cases := []struct {
		preset   string
		verdict  string
		gateSafe bool
	}{
		{"ahuja_orlin_radix_excess_optimal", "OPTIMAL", true},
		{"ahuja_orlin_radix_marginal_headroom", "MARGINAL_CUT_HEADROOM", true},
		{"ahuja_orlin_radix_choke_breach", "CUT_SATURATED_BREACH", false},
	}
	for _, tc := range cases {
		rep, err := ahujaorlinradix.CertifyAhujaOrlinRadix(
			ahujaorlinradix.PresetAhujaOrlinRadixSpec(tc.preset, "test-"+tc.preset),
		)
		if err != nil {
			t.Fatalf("CertifyAhujaOrlinRadix(%s): %v", tc.preset, err)
		}
		if rep.Verdict != tc.verdict || rep.GateAhujaOrlinRadixSafe != tc.gateSafe {
			t.Fatalf("preset %s: got %s/%v, want %s/%v",
				tc.preset, rep.Verdict, rep.GateAhujaOrlinRadixSafe, tc.verdict, tc.gateSafe)
		}
		if !rep.ExcessInvariantAllPhasesOK || !rep.StrongCutDualityOK || !rep.EdmondsKarpExactMatchOK {
			t.Fatalf("preset %s failed invariants: %+v", tc.preset, rep)
		}
	}
}
