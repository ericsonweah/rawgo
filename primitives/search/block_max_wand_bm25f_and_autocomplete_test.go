package search

import (
	"fmt"
	"math"
	"strings"
	"testing"
)

func buildSyntheticSearchCorpus(n int) []Document {
	vocab := []string{
		"distributed", "consensus", "raft", "paxos", "quorum", "wal", "merkle",
		"sqlite", "btree", "columnar", "vectorized", "hashjoin", "bloom", "parquet",
		"treasury", "ledger", "iso20022", "basel", "margin", "netting", "collateral",
		"kubernetes", "ingress", "maglev", "envoy", "circuit", "bulkhead", "hedging",
	}
	docs := make([]Document, n)
	for i := 0; i < n; i++ {
		var words []string
		// Common background terms + Zipf-like selective spikes
		words = append(words, vocab[i%len(vocab)], vocab[(i*7+3)%len(vocab)], vocab[(i*13+5)%len(vocab)])
		if i%17 == 0 {
			words = append(words, "raft", "quorum", "wal")
		}
		if i%97 == 0 {
			words = append(words, "raft", "raft", "merkle", "consensus")
		}
		if i == n/2 {
			words = append(words, "raft", "quorum", "merkle", "consensus", "wal")
		}
		docs[i] = Document{
			ID: fmt.Sprintf("doc-%05d", i),
			Fields: map[string]string{
				"title": vocab[i%len(vocab)],
				"body":  strings.Join(words, " "),
			},
		}
	}
	return docs
}

func TestBlockMaxWANDExactTopKParityBM25FAndFuzzyAutocomplete(t *testing.T) {
	corpus := buildSyntheticSearchCorpus(4000)
	bmw := BuildBlockMaxWANDIndex(corpus, 1.2, 0.75)

	queries := []string{
		"raft quorum merkle",
		"distributed consensus wal",
		"sqlite columnar parquet bloom",
		"maglev envoy hedging bulkhead",
	}
	for _, q := range queries {
		got, stats := bmw.SearchTopK(q, 10)
		want := bmw.SearchExhaustiveBM25(q, 10)
		if len(got) != len(want) {
			t.Fatalf("query %q: len(got)=%d != len(want)=%d", q, len(got), len(want))
		}
		for i := range want {
			if got[i].ID != want[i].ID || math.Abs(got[i].Score-want[i].Score) > 1e-9 {
				t.Fatalf("query %q rank %d mismatch: got=%+v want=%+v", q, i, got[i], want[i])
			}
		}
		if stats.PostingsEvaluated >= stats.TotalPostings {
			t.Fatalf("expected Block-Max WAND to prune postings on %q: stats=%+v", q, stats)
		}
	}

	// BM25F: title match on doc-title should outrank repetitive body-only spam!
	bm25fDocs := []Document{
		{
			ID: "body-spam",
			Fields: map[string]string{
				"title": "general release notes",
				"body":  "maglev maglev maglev maglev load balancer notes and commentary across many paragraphs",
			},
		},
		{
			ID: "title-authority",
			Fields: map[string]string{
				"title": "maglev consistent hashing",
				"body":  "fast lookup table",
			},
		},
	}
	ranked := SearchBM25F(bm25fDocs, "maglev", DefaultBM25FConfig(), 2)
	if len(ranked) != 2 || ranked[0].ID != "title-authority" {
		t.Fatalf("BM25F expected title-authority #1, got %+v", ranked)
	}

	// AutocompleteSuggester: O(|prefix|) exact prefix + Damerau–Levenshtein<=1 transposition
	sug := NewAutocompleteSuggester(8)
	sug.Upsert("kubernetes", 100)
	sug.Upsert("kustomize", 60)
	sug.Upsert("kafka", 85)

	pref := sug.SuggestPrefix("ku", 5)
	if len(pref) != 2 || pref[0].Term != "kubernetes" || pref[1].Term != "kustomize" {
		t.Fatalf("SuggestPrefix(ku): %+v", pref)
	}
	// Transposed "kubernetse" -> finds "kubernetes" at EditDistance 1!
	fuzzy := sug.SuggestFuzzy("kubernetse", 3)
	if len(fuzzy) == 0 || fuzzy[0].Term != "kubernetes" || fuzzy[0].EditDistance != 1 {
		t.Fatalf("SuggestFuzzy(kubernetse): %+v", fuzzy)
	}
}

func BenchmarkBlockMaxWANDTop10_8000Docs(b *testing.B) {
	corpus := buildSyntheticSearchCorpus(8000)
	bmw := BuildBlockMaxWANDIndex(corpus, 1.2, 0.75)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = bmw.SearchTopK("distributed consensus raft wal merkle", 10)
	}
}

func BenchmarkExhaustiveBM25Top10_8000Docs(b *testing.B) {
	corpus := buildSyntheticSearchCorpus(8000)
	bmw := BuildBlockMaxWANDIndex(corpus, 1.2, 0.75)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = bmw.SearchExhaustiveBM25("distributed consensus raft wal merkle", 10)
	}
}

func BenchmarkAutocompleteSuggestPrefix(b *testing.B) {
	sug := NewAutocompleteSuggester(10)
	for i := 0; i < 1000; i++ {
		sug.Upsert(fmt.Sprintf("service-endpoint-%04d", i), float64(i+1))
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = sug.SuggestPrefix("service-end", 5)
	}
}
