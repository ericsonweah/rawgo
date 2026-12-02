package search

import (
	"bytes"
	"context"
	"fmt"
	"testing"
)

func TestBoundedLevenshteinZeroAllocAndUnicodeParity(t *testing.T) {
	if got := BoundedLevenshtein("passkeys", "paskeys", 2); got != 1 {
		t.Fatalf("expected distance 1, got %d", got)
	}
	if got := BoundedLevenshtein("café", "cafe", 2); got != 1 {
		t.Fatalf("expected unicode distance 1, got %d", got)
	}
	if got := BoundedLevenshtein("distributed", "xyz", 2); got != 3 {
		t.Fatalf("expected early exit maxDist+1 (3), got %d", got)
	}

	allocsASCII := testing.AllocsPerRun(200, func() {
		_ = BoundedLevenshtein("authentication", "authentcation", 2)
	})
	if allocsASCII != 0 {
		t.Fatalf("expected 0 allocs for ASCII BoundedLevenshtein, got %v", allocsASCII)
	}

	allocsUTF8 := testing.AllocsPerRun(200, func() {
		_ = BoundedLevenshtein("résumé", "resumé", 2)
	})
	if allocsUTF8 != 0 {
		t.Fatalf("expected 0 allocs for <=64 rune UTF-8 BoundedLevenshtein, got %v", allocsUTF8)
	}
}

func TestRoaringPostingBitmapAndCardinalityZeroAlloc(t *testing.T) {
	a := &RoaringPostingBitmap{}
	b := &RoaringPostingBitmap{}
	for i := uint32(0); i < 500; i += 2 {
		a.Add(i)
	}
	for i := uint32(0); i < 500; i += 3 {
		b.Add(i)
	}
	a.Add(70000)
	b.Add(70000)

	want := uint64(a.And(b).Cardinality())
	got := a.AndCardinality(b)
	if got != want {
		t.Fatalf("AndCardinality = %d, want %d", got, want)
	}

	allocs := testing.AllocsPerRun(200, func() {
		_ = a.AndCardinality(b)
	})
	if allocs != 0 {
		t.Fatalf("expected 0 allocs for RoaringPostingBitmap.AndCardinality, got %v", allocs)
	}
}

func TestRarestFirstOccurMustAndShortCircuit(t *testing.T) {
	ctx := context.Background()
	eng := NewEngine()
	defer eng.Close()

	var docs []Document
	for i := 0; i < 200; i++ {
		body := "commonubiquitous sharedtoken"
		if i == 77 {
			body += " ultrarareneedle"
		}
		docs = append(docs, Document{
			ID:     fmt.Sprintf("d-%03d", i),
			Fields: map[string]string{"body": body},
			Facets: map[string][]string{"bucket": {"b1"}},
		})
	}
	if err := eng.BatchIndex(ctx, docs); err != nil {
		t.Fatalf("BatchIndex: %v", err)
	}

	// Common term listed BEFORE rare term: rarest-first must still return exact match & score!
	r1, err := eng.Search(ctx, SearchRequest{Query: "+commonubiquitous +ultrarareneedle"})
	if err != nil || r1.Total != 1 || r1.Hits[0].ID != "d-077" {
		t.Fatalf("unexpected rarest-first result: %+v (err=%v)", r1, err)
	}
	r2, err := eng.Search(ctx, SearchRequest{Query: "+ultrarareneedle +commonubiquitous"})
	if err != nil || r2.Total != 1 || r1.Hits[0].Score != r2.Hits[0].Score {
		t.Fatalf("score mismatch across clause order: %+v vs %+v", r1, r2)
	}

	// Zero-frequency OccurMust short-circuit with requested facets
	rEmpty, err := eng.Search(ctx, SearchRequest{
		Query:  "+commonubiquitous +neverindexedterm",
		Facets: []FacetRequest{{Field: "bucket"}},
	})
	if err != nil || rEmpty.Total != 0 || len(rEmpty.Hits) != 0 || len(rEmpty.Facets["bucket"]) != 0 {
		t.Fatalf("unexpected 0-df short-circuit result: %+v (err=%v)", rEmpty, err)
	}
}

func TestSearchCLISelfTestJSON(t *testing.T) {
	var out, errBuf bytes.Buffer
	code := RunCLI(context.Background(), []string{"self-test", "--json"}, &out, &errBuf)
	if code != 0 {
		t.Fatalf("expected exit 0, got %d (stderr=%s, stdout=%s)", code, errBuf.String(), out.String())
	}
	if !bytes.Contains(out.Bytes(), []byte(`"ok":true`)) {
		t.Fatalf("expected ok:true in JSON output, got %s", out.String())
	}
}
