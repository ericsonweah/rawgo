package main

import "testing"

func TestBuildSummary(t *testing.T) {
	s, err := BuildSummary()
	if err != nil {
		t.Fatalf("BuildSummary failed: %v", err)
	}
	if !s.PetersenIso.Matched || s.PetersenIso.PatternAutomorphismCount != 120 || !s.PetersenIso.BijectionAndAdjacencyVerified {
		t.Fatalf("unexpected Petersen isomorphism summary: %+v", s.PetersenIso)
	}
	if !s.RegularWLTrap.WLHistogramCompatible || s.RegularWLTrap.Matched {
		t.Fatalf("expected 1-WL compatible yet VF2 non-isomorphic trap, got %+v", s.RegularWLTrap)
	}
}
