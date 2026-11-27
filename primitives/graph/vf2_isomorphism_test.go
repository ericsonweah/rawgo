package graph

import "testing"

func TestMatchGraphIsomorphismVF2PetersenVsPrism(t *testing.T) {
	petersen := []VF2Edge{
		{0, 1, ""}, {1, 2, ""}, {2, 3, ""}, {3, 4, ""}, {4, 0, ""},
		{0, 5, ""}, {1, 6, ""}, {2, 7, ""}, {3, 8, ""}, {4, 9, ""},
		{5, 7, ""}, {7, 9, ""}, {9, 6, ""}, {6, 8, ""}, {8, 5, ""},
	}
	perm := []int{7, 2, 9, 4, 5, 0, 8, 3, 6, 1}
	scrambled := make([]VF2Edge, len(petersen))
	for i, e := range petersen {
		scrambled[i] = VF2Edge{From: perm[e.From], To: perm[e.To]}
	}
	prism := []VF2Edge{
		{0, 1, ""}, {1, 2, ""}, {2, 3, ""}, {3, 4, ""}, {4, 0, ""},
		{0, 5, ""}, {1, 6, ""}, {2, 7, ""}, {3, 8, ""}, {4, 9, ""},
		{5, 6, ""}, {6, 7, ""}, {7, 8, ""}, {8, 9, ""}, {9, 5, ""},
	}

	repIso, err := MatchGraphIsomorphismVF2(10, petersen, 10, scrambled, false, "isomorphism")
	if err != nil {
		t.Fatalf("MatchGraphIsomorphismVF2 failed: %v", err)
	}
	if !repIso.Matched || !repIso.BijectionAndAdjacencyVerified {
		t.Fatalf("expected scrambled Petersen isomorphism, got %+v", repIso)
	}

	repTrap, err := MatchGraphIsomorphismVF2(10, petersen, 10, prism, false, "isomorphism")
	if err != nil {
		t.Fatalf("MatchGraphIsomorphismVF2 prism failed: %v", err)
	}
	if !repTrap.WLHistogramCompatible || repTrap.Matched {
		t.Fatalf("expected 1-WL compatible yet non-isomorphic Petersen vs Prism, got %+v", repTrap)
	}
}
