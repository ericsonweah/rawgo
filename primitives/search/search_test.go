package search_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"rawgo.local/primitives/search"
)

func TestBM25FRanking_PhrasePrefixFuzzy_Facets_AndXSSHighlighting(t *testing.T) {
	ctx := context.Background()
	eng := search.NewMemory(search.Options{
		DefaultHighlightFields: []string{"title", "body"},
	})
	defer eng.Close()

	docs := []search.Document{
		{
			ID: "doc-title-hit",
			Fields: map[string]string{
				"title": "Passkeys Authentication Guide",
				"body":  "Modern passwordless login flow for web applications.",
			},
			Facets:  map[string][]string{"category": {"security"}, "tier": {"ga"}},
			Numbers: map[string]float64{"priority": 1, "year": 2026},
		},
		{
			ID: "doc-body-hit",
			Fields: map[string]string{
				"title": "General Operations Manual",
				"body":  "Operators may configure passkey credentials during onboarding and audit.",
			},
			Facets:  map[string][]string{"category": {"operations"}, "tier": {"ga"}},
			Numbers: map[string]float64{"priority": 2, "year": 2026},
		},
		{
			ID: "doc-diacritic-xss",
			Fields: map[string]string{
				"title": "Café Résumé Search Engine",
				"body":  ` XSS probe <script>alert("pwn")</script> inside exact phrase "distributed inverted index" for fast lookup.`,
			},
			Facets:  map[string][]string{"category": {"search"}, "tier": {"beta"}},
			Numbers: map[string]float64{"priority": 3, "year": 2025},
		},
	}
	if err := eng.BatchIndex(ctx, docs); err != nil {
		t.Fatalf("BatchIndex: %v", err)
	}

	// 1. BM25F title boost: "passkey" (stem of Passkeys & passkey) must rank doc-title-hit above doc-body-hit!
	res, err := eng.Search(ctx, search.SearchRequest{
		Query:  "passkey",
		Facets: []search.FacetRequest{{Field: "category"}, {Field: "tier"}},
	})
	if err != nil {
		t.Fatalf("Search(passkey): %v", err)
	}
	if res.Total != 2 || res.Hits[0].ID != "doc-title-hit" || res.Hits[1].ID != "doc-body-hit" {
		t.Fatalf("expected BM25F title hit first, got total=%d hits=%+v", res.Total, res.Hits)
	}
	if res.Hits[0].Score <= res.Hits[1].Score {
		t.Fatalf("expected title hit score (%f) > body hit score (%f)", res.Hits[0].Score, res.Hits[1].Score)
	}
	if len(res.Facets["category"]) != 2 || res.Facets["tier"][0].Count != 2 {
		t.Fatalf("unexpected facet buckets: %+v", res.Facets)
	}

	// 2. Exact phrase + diacritic folding + XSS-safe highlighting
	phraseRes, err := eng.Search(ctx, search.SearchRequest{
		Query: `+cafe +"distributed inverted index"`,
	})
	if err != nil {
		t.Fatalf("Search(phrase): %v", err)
	}
	if phraseRes.Total != 1 || phraseRes.Hits[0].ID != "doc-diacritic-xss" {
		t.Fatalf("expected doc-diacritic-xss on diacritic+phrase query, got %+v", phraseRes)
	}
	bodyHL := phraseRes.Hits[0].Highlights["body"]
	if strings.Contains(bodyHL, "<script>") {
		t.Fatalf("XSS vulnerability: unescaped <script> in highlight snippet: %s", bodyHL)
	}
	if !strings.Contains(bodyHL, "&lt;script&gt;") || !strings.Contains(bodyHL, "<mark>inverted</mark>") {
		t.Fatalf("expected escaped script and <mark>inverted</mark>, got: %s", bodyHL)
	}

	// 3. Prefix, Fuzzy (d<=2), MustNot (-), Field-scoped, and Numeric Range filters
	fuzzyRes, err := eng.Search(ctx, search.SearchRequest{
		Query: "title:paskey~1 -operations",
	})
	if err != nil || fuzzyRes.Total != 1 || fuzzyRes.Hits[0].ID != "doc-title-hit" {
		t.Fatalf("fuzzy field search got (%+v, %v)", fuzzyRes, err)
	}

	pfxRes, err := eng.Search(ctx, search.SearchRequest{
		Query: "onboard*",
	})
	if err != nil || pfxRes.Total != 1 || pfxRes.Hits[0].ID != "doc-body-hit" {
		t.Fatalf("prefix search got (%+v, %v)", pfxRes, err)
	}

	maxPrio := 2.0
	numRes, err := eng.Search(ctx, search.SearchRequest{
		NumericFilters: []search.NumericRangeFilter{{Field: "priority", Max: &maxPrio}},
		TermFilters:    []search.TermFilter{{Field: "category", Values: []string{"operations"}}},
	})
	if err != nil || numRes.Total != 1 || numRes.Hits[0].ID != "doc-body-hit" {
		t.Fatalf("numeric+term filter search got (%+v, %v)", numRes, err)
	}

	// Reject unbounded fuzzy distance > 2
	if _, err := search.ParseQuery("passkey~5"); !errors.Is(err, search.ErrInvalidQuery) {
		t.Fatalf("expected ErrInvalidQuery for ~5, got %v", err)
	}
}

func TestDurableSearchEngine_Lock_Compaction_TornTailRecovery_AndInteriorCorruption(t *testing.T) {
	ctx := context.Background()
	dir := filepath.Join(t.TempDir(), "idx")

	eng, err := search.Open(dir, search.Options{AutoCompactWALThreshold: 100})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	// Single-writer lock must reject second concurrent Open on the same directory
	if _, err := search.Open(dir, search.Options{}); !errors.Is(err, search.ErrIndexLocked) {
		t.Fatalf("expected ErrIndexLocked on second Open, got %v", err)
	}

	for i := range 5 {
		if err := eng.Index(ctx, search.Document{
			ID:     fmt.Sprintf("doc-%d", i),
			Fields: map[string]string{"title": fmt.Sprintf("Durable Document %d", i), "body": "wal recovery verification"},
		}); err != nil {
			t.Fatalf("Index(%d): %v", i, err)
		}
	}
	if err := eng.Compact(); err != nil {
		t.Fatalf("Compact: %v", err)
	}
	// Append 2 post-snapshot WAL operations (1 upsert + 1 delete)
	_ = eng.Index(ctx, search.Document{
		ID:     "doc-post-snap",
		Fields: map[string]string{"title": "Post Snapshot Entry", "body": "survives torn tail"},
	})
	_ = eng.Delete(ctx, "doc-0")
	if err := eng.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// Simulate power-loss torn tail write at the end of index.wal!
	walPath := filepath.Join(dir, "index.wal")
	wf, err := os.OpenFile(walPath, os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatalf("open wal for torn-tail simulation: %v", err)
	}
	// Write valid RWAL magic + length=200 + dummy CRC, but only 5 bytes of payload!
	_, _ = wf.Write([]byte{'R', 'W', 'A', 'L', 0, 0, 0, 200, 1, 2, 3, 4, '{', '"', 'o', 'p', '"'})
	_ = wf.Close()

	// Re-open: must repair torn tail and recover all 5 committed documents (docs 1..4 + doc-post-snap)!
	eng2, err := search.Open(dir, search.Options{})
	if err != nil {
		t.Fatalf("Open after torn tail failed: %v", err)
	}
	st := eng2.Stats()
	if st.Documents != 5 || st.TornTailRepaired != 1 {
		t.Fatalf("expected 5 recovered docs and TornTailRepaired=1, got %+v", st)
	}
	if _, exists := eng2.Get("doc-0"); exists {
		t.Fatalf("deleted doc-0 must remain deleted after replay")
	}
	if _, exists := eng2.Get("doc-post-snap"); !exists {
		t.Fatalf("doc-post-snap must survive torn-tail recovery")
	}
	_ = eng2.Close()

	// Simulate interior checksum corruption inside snapshot.json -> must fail closed with ErrCorruptIndex!
	snapPath := filepath.Join(dir, "snapshot.json")
	rawSnap, err := os.ReadFile(snapPath)
	if err != nil {
		t.Fatalf("ReadFile(snapshot.json): %v", err)
	}
	corrupted := strings.Replace(string(rawSnap), `"crc32":`, `"crc32":99999999, "orig_crc":`, 1)
	_ = os.WriteFile(snapPath, []byte(corrupted), 0o600)

	if _, err := search.Open(dir, search.Options{}); !errors.Is(err, search.ErrCorruptIndex) {
		t.Fatalf("expected ErrCorruptIndex on corrupted snapshot CRC, got %v", err)
	}
}

func TestConcurrentReadWriteRaceSafety(t *testing.T) {
	ctx := context.Background()
	eng := search.NewMemory(search.Options{})
	defer eng.Close()

	var wg sync.WaitGroup
	for w := range 16 {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := range 25 {
				id := fmt.Sprintf("w%d-%d", worker, i)
				_ = eng.Index(ctx, search.Document{
					ID:     id,
					Fields: map[string]string{"title": "Concurrent Search Index", "body": fmt.Sprintf("worker %d item %d", worker, i)},
					Facets: map[string][]string{"worker": {fmt.Sprintf("w%d", worker)}},
				})
				if i%5 == 0 {
					_ = eng.Delete(ctx, id)
				}
			}
		}(w)
	}
	for r := range 16 {
		wg.Add(1)
		go func(reader int) {
			defer wg.Done()
			for range 25 {
				_, err := eng.Search(ctx, search.SearchRequest{
					Query:  fmt.Sprintf("concurrent worker w%d*", reader%4),
					Facets: []search.FacetRequest{{Field: "worker"}},
				})
				if err != nil {
					t.Errorf("concurrent Search failed: %v", err)
				}
			}
		}(r)
	}
	wg.Wait()
}
