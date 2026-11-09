package search

import (
	"context"
	"testing"
)

func TestRoaringFacetAccelerator(t *testing.T) {
	eng := NewMemory(Options{})
	ctx := context.Background()

	docs := []Document{
		{
			ID:     "doc-1",
			Fields: map[string]string{"title": "distributed roaring bitmap analytics", "body": "simd bitset container engine"},
			Facets: map[string][]string{"region": {"us-east"}, "tier": {"enterprise"}},
		},
		{
			ID:     "doc-2",
			Fields: map[string]string{"title": "distributed roaring search index", "body": "inverted index compression"},
			Facets: map[string][]string{"region": {"eu-west"}, "tier": {"enterprise"}},
		},
		{
			ID:     "doc-3",
			Fields: map[string]string{"title": "distributed roaring log store", "body": "legacy timeout error"},
			Facets: map[string][]string{"region": {"us-east"}, "tier": {"free"}},
		},
	}
	for _, d := range docs {
		if err := eng.Index(ctx, d); err != nil {
			t.Fatalf("Index(%s) failed: %v", d.ID, err)
		}
	}

	acc := eng.BuildRoaringFacetAccelerator()
	matched, facets := acc.FilterDocs(
		[]string{"distribut", "roar"},
		[]TermFilter{{Field: "region", Values: []string{"us-east", "eu-west"}}},
		[]string{"legaci"},
	)
	if len(matched) != 2 || matched[0] != "doc-1" || matched[1] != "doc-2" {
		t.Fatalf("unexpected matched docs: %v", matched)
	}
	if len(facets["tier"]) == 0 || facets["tier"][0].Value != "enterprise" || facets["tier"][0].Count != 2 {
		t.Fatalf("unexpected enterprise tier facet count: %+v", facets["tier"])
	}
}
