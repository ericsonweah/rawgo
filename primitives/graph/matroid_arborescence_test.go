package graph

import "testing"

func TestComputeDiversifiedSpanningBackboneInGraph(t *testing.T) {
	links := []ProviderLink{
		{ID: 1, U: 0, V: 1, Provider: 100},
		{ID: 2, U: 1, V: 2, Provider: 100},
		{ID: 3, U: 0, V: 1, Provider: 200},
		{ID: 4, U: 2, V: 3, Provider: 300},
	}
	rep := ComputeDiversifiedSpanningBackbone(4, links, map[int]int{100: 1, 200: 1, 300: 1})
	if rep.SpanningRank != 3 || rep.ProviderUsage[100] != 1 || rep.ProviderUsage[200] != 1 || rep.ProviderUsage[300] != 1 {
		t.Fatalf("expected rainbow spanning tree across 3 providers, got %+v", rep)
	}
}
