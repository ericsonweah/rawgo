package vector

import (
	"context"
	"fmt"
	"hash/fnv"
	"math"
	"strings"
	"testing"
	"unicode"
)

func referenceFNVTextEmbedding(text string, dim int) []float32 {
	if dim <= 0 {
		dim = 64
	}
	vec := make([]float32, dim)
	var tokens []string
	var cur strings.Builder
	stem := func(tok string) string {
		if len(tok) <= 3 {
			return tok
		}
		for _, suf := range []string{"ing", "ers", "ies", "ed", "es", "er", "ly", "s"} {
			if strings.HasSuffix(tok, suf) && len(tok)-len(suf) >= 3 {
				if suf == "ies" {
					return tok[:len(tok)-3] + "y"
				}
				return tok[:len(tok)-len(suf)]
			}
		}
		return tok
	}
	for _, r := range strings.ToLower(text) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			cur.WriteRune(r)
		} else if cur.Len() > 0 {
			tok := stem(cur.String())
			if len(tok) >= 2 {
				tokens = append(tokens, tok)
			}
			cur.Reset()
		}
	}
	if cur.Len() > 0 {
		tok := stem(cur.String())
		if len(tok) >= 2 {
			tokens = append(tokens, tok)
		}
	}
	if len(tokens) == 0 {
		return vec
	}
	addFeature := func(feat string, weight float32) {
		h := fnv.New64a()
		_, _ = h.Write([]byte(feat))
		sum := h.Sum64()
		idx := int(sum % uint64(dim))
		sign := float32(1.0)
		if (sum>>32)&1 == 1 {
			sign = -1.0
		}
		vec[idx] += sign * weight
	}
	for i, tok := range tokens {
		addFeature("tok:"+tok, 2.0)
		if i+1 < len(tokens) {
			addFeature("bi:"+tok+"_"+tokens[i+1], 2.5)
		}
		for j := 0; j+3 <= len(tok); j++ {
			addFeature("tri:"+tok[j:j+3], 0.75)
		}
	}
	var norm float64
	for _, v := range vec {
		norm += float64(v) * float64(v)
	}
	if norm > 0 {
		inv := float32(1.0 / math.Sqrt(norm))
		for i := range vec {
			vec[i] *= inv
		}
	}
	return vec
}

func TestZeroAllocDeterministicEmbeddingParityAndHybridSearch(t *testing.T) {
	samples := []string{
		"",
		"a",
		"Distributed Raft quorum consensus with binary WAL group commits and torn-tail CRC32 recovery!",
		"Retries, hedging, bulkheads, adaptive throttling, and tail-sampled OpenTelemetry spans",
		"Unicode cafés, naïve façade, ERR_QUIC_9941_HANDSHAKE_TIMEOUT!",
	}
	for _, dim := range []int{32, 64, 128, 384} {
		buf := make([]float32, dim)
		for _, sample := range samples {
			want := referenceFNVTextEmbedding(sample, dim)
			got := DeterministicTextEmbeddingInto(buf, sample)
			if len(got) != len(want) {
				t.Fatalf("dim=%d len=%d want=%d", dim, len(got), len(want))
			}
			for i := range want {
				if math.Float32bits(got[i]) != math.Float32bits(want[i]) {
					t.Fatalf("bit mismatch dim=%d idx=%d sample=%q: got=%v want=%v", dim, i, sample, got[i], want[i])
				}
			}
		}
	}

	// Verify 0 heap allocations on DeterministicTextEmbeddingInto for typical query/passage text.
	dst := make([]float32, 128)
	query := "distributed raft linearizable quorum lease fencing and binary wal group commit"
	allocs := testing.AllocsPerRun(100, func() {
		_ = DeterministicTextEmbeddingInto(dst, query)
	})
	if allocs != 0 {
		t.Fatalf("expected 0 allocs/op for DeterministicTextEmbeddingInto, got %.2f", allocs)
	}

	// Verify native single-call HybridSearch (BM25 + HNSW RRF), metadata tenant isolation, and Delete sync.
	ctx := context.Background()
	idx := NewMemory(Options{Dimension: 64, Metric: MetricCosine, M: 16, EfConstruction: 64, EfSearch: 32})
	docs := []struct {
		id     string
		tenant string
		text   string
	}{
		{"doc-raft", "acme", "Linearizable Raft consensus cluster with leader leases and binary WAL group commit"},
		{"doc-quic", "acme", "QUIC packet pacing error code ERR_QUIC_9941 during 0-RTT handshake migration"},
		{"doc-other-tenant", "globex", "ERR_QUIC_9941 confidential Globex incident postmortem"},
		{"doc-css", "acme", "OKLCH design tokens, @layer cascade isolation, and WCAG contrast verification"},
	}
	for _, d := range docs {
		if err := idx.UpsertText(ctx, d.id, d.text, map[string]string{"tenant": d.tenant}); err != nil {
			t.Fatalf("UpsertText(%s): %v", d.id, err)
		}
	}

	// Tenant filter isolates acme from globex even on identical rare error code ERR_QUIC_9941.
	hits, err := idx.HybridSearch(ctx, HybridSearchRequest{
		Query:  "ERR_QUIC_9941 handshake",
		TopK:   3,
		Filter: map[string]string{"tenant": "acme"},
	})
	if err != nil {
		t.Fatalf("HybridSearch failed: %v", err)
	}
	if len(hits) == 0 || hits[0].ID != "doc-quic" {
		t.Fatalf("expected doc-quic ranked #1 for ERR_QUIC_9941, got %+v", hits)
	}
	for _, h := range hits {
		if h.Metadata["tenant"] != "acme" {
			t.Fatalf("tenant leak in HybridSearch: %+v", h)
		}
	}

	// Deleting doc-quic removes it from both HNSW and BM25 lexical postings!
	if err := idx.Delete("doc-quic"); err != nil {
		t.Fatalf("Delete(doc-quic): %v", err)
	}
	lexAfter := idx.LexicalSearchBM25("ERR_QUIC_9941", 5, map[string]string{"tenant": "acme"})
	if len(lexAfter) != 0 {
		t.Fatalf("expected deleted doc-quic removed from BM25 postings, got %+v", lexAfter)
	}
}

func BenchmarkDeterministicTextEmbeddingInto(b *testing.B) {
	dst := make([]float32, 128)
	text := "Concurrent deadline-budgeted tool execution with capability-scoped MCP servers and hybrid BM25 HNSW retrieval"
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = DeterministicTextEmbeddingInto(dst, text)
	}
}

func BenchmarkHybridSearchBM25AndHNSW(b *testing.B) {
	ctx := context.Background()
	idx := NewMemory(Options{Dimension: 64, Metric: MetricCosine, M: 16, EfConstruction: 64, EfSearch: 32})
	for i := 0; i < 250; i++ {
		_ = idx.UpsertText(ctx, fmt.Sprintf("doc-%03d", i),
			fmt.Sprintf("Service module %d handles HTTP routing, Raft WAL durability, MCP capability tokens, and SSE fanout", i),
			map[string]string{"env": "prod"},
		)
	}
	req := HybridSearchRequest{
		Query: "Raft WAL durability and MCP capability tokens",
		TopK:  10,
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		hits, err := idx.HybridSearch(ctx, req)
		if err != nil || len(hits) == 0 {
			b.Fatalf("HybridSearch failed: err=%v len=%d", err, len(hits))
		}
	}
}
