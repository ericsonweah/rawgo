package vf2

import "testing"

func TestPetersenIsomorphismAndAutomorphisms120(t *testing.T) {
	req := BuildPetersenIsomorphismBenchmark()
	res, err := Match(req)
	if err != nil {
		t.Fatalf("Match failed: %v", err)
	}
	if !res.Matched || len(res.Mapping) != 10 {
		t.Fatalf("expected Petersen isomorphism match, got %+v", res)
	}
	if res.PatternAutomorphismCount != 120 {
		t.Fatalf("expected |Aut(Petersen)| = 120 (= |S_5|), got %d", res.PatternAutomorphismCount)
	}
	if len(res.PatternOrbitSizes) != 1 || res.PatternOrbitSizes[0] != 10 {
		t.Fatalf("expected vertex-transitive Petersen single orbit of size 10, got %v", res.PatternOrbitSizes)
	}
	if !res.BijectionAndAdjacencyVerified || !res.WLPartitionConsistentVerified || !res.AutomorphismGroupVerified {
		t.Fatalf("expected all VF2 formal certificates to hold, got %+v", res)
	}
}

func TestWLIndistinguishableRegularGraphsSeparatedByVF2(t *testing.T) {
	req := BuildRegularWLTrapNonIsomorphicBenchmark()
	res, err := Match(req)
	if err != nil {
		t.Fatalf("Match failed: %v", err)
	}
	// Both graphs are 10-vertex 3-regular, so 1-WL produces a single color class of size 10 on both!
	if res.PatternWL.NumColorClasses != 1 || res.TargetWL.NumColorClasses != 1 || !res.WLHistogramCompatible {
		t.Fatalf("expected 1-WL indistinguishability on 3-regular pair, got pat=%d tgt=%d compat=%v",
			res.PatternWL.NumColorClasses, res.TargetWL.NumColorClasses, res.WLHistogramCompatible)
	}
	// Exact VF2 separates them (girth 5 vs girth 4)!
	if res.Matched {
		t.Fatalf("expected Petersen vs Pentagonal Prism to be non-isomorphic, got mapping %v", res.Mapping)
	}
}

func TestInducedSubgraphVsMonomorphismAndLabeledDirected(t *testing.T) {
	// Target is K_4 minus one diagonal (0-1, 1-2, 2-3, 3-0, 0-2): contains induced C_3 (0-1-2),
	// contains non-induced C_4 (0-1-2-3-0 has chord 0-2), and does NOT contain induced C_4!
	c4 := GraphSpec{
		Name:        "Cycle-C4",
		NumVertices: 4,
		Directed:    false,
		Edges:       []Edge{{From: 0, To: 1}, {From: 1, To: 2}, {From: 2, To: 3}, {From: 3, To: 0}},
	}
	diamond := GraphSpec{
		Name:        "Diamond-K4-minus-e",
		NumVertices: 4,
		Directed:    false,
		Edges: []Edge{
			{From: 0, To: 1}, {From: 1, To: 2}, {From: 2, To: 3}, {From: 3, To: 0},
			{From: 0, To: 2},
		},
	}

	indRes, err := Match(MatchRequest{Pattern: c4, Target: diamond, Mode: "induced_subgraph"})
	if err != nil {
		t.Fatalf("induced_subgraph failed: %v", err)
	}
	if indRes.Matched {
		t.Fatalf("diamond has chord 0-2 so induced C4 should NOT match, got %v", indRes.Mapping)
	}

	monoRes, err := Match(MatchRequest{Pattern: c4, Target: diamond, Mode: "monomorphism", MaxMappings: 16})
	if err != nil {
		t.Fatalf("monomorphism failed: %v", err)
	}
	if !monoRes.Matched || monoRes.MappingsFound != 8 || !monoRes.BijectionAndAdjacencyVerified {
		t.Fatalf("expected 8 C4 monomorphisms in diamond, got matched=%v count=%d", monoRes.Matched, monoRes.MappingsFound)
	}

	// Labeled directed motif test (chemical/IR motif).
	patDir := GraphSpec{
		NumVertices:  3,
		Directed:     true,
		VertexLabels: []string{"LOAD", "ALU", "STORE"},
		Edges: []Edge{
			{From: 0, To: 1, Label: "reg"},
			{From: 1, To: 2, Label: "mem"},
		},
	}
	tgtDir := GraphSpec{
		NumVertices:  5,
		Directed:     true,
		VertexLabels: []string{"CONST", "LOAD", "ALU", "BRANCH", "STORE"},
		Edges: []Edge{
			{From: 0, To: 2, Label: "imm"},
			{From: 1, To: 2, Label: "reg"},
			{From: 2, To: 3, Label: "cond"},
			{From: 2, To: 4, Label: "mem"},
		},
	}
	dirRes, err := Match(MatchRequest{Pattern: patDir, Target: tgtDir, Mode: "induced_subgraph"})
	if err != nil {
		t.Fatalf("directed induced_subgraph failed: %v", err)
	}
	if !dirRes.Matched || dirRes.Mapping[0] != 1 || dirRes.Mapping[1] != 2 || dirRes.Mapping[2] != 4 || !dirRes.BijectionAndAdjacencyVerified {
		t.Fatalf("unexpected directed motif mapping: %+v", dirRes)
	}
}
