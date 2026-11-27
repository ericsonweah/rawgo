package main

import "testing"

func TestChuLiuShowcase(t *testing.T) {
	s, err := buildSummary()
	if err != nil {
		t.Fatalf("buildSummary failed: %v", err)
	}
	if s["arborescence_verified"] != true || s["fulkerson_duality_ok"] != true || s["brute_force_global_min_ok"] != true {
		t.Fatalf("unexpected chuliu showcase summary: %+v", s)
	}
}
