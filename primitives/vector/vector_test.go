package vector

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"testing"
)

func TestHNSWSearch_SQ8Quantization_Filter_AndDurableWAL(t *testing.T) {
	dir := t.TempDir()
	idx, err := Open(dir, Options{
		Dimension:      4,
		Metric:         MetricCosine,
		M:              8,
		EfConstruction: 32,
		EfSearch:       16,
		QuantizeSQ8:    true,
	})
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}

	// Insert 120 synthetic vectors so HNSW multi-layer traversal is exercised
	for i := 0; i < 120; i++ {
		angle := float64(i) * 0.05
		vec := NormalizeL2([]float32{
			float32(math.Cos(angle)),
			float32(math.Sin(angle)),
			float32(math.Cos(angle * 0.5)),
			float32(math.Sin(angle * 0.5)),
		})
		topic := "infra"
		if i%2 == 0 {
			topic = "security"
		}
		if err := idx.Upsert(Record{
			ID:       fmt.Sprintf("doc-%03d", i),
			Vector:   vec,
			Metadata: map[string]string{"topic": topic},
		}); err != nil {
			t.Fatalf("Upsert %d failed: %v", i, err)
		}
	}

	// Query near doc-010 (angle = 0.5)
	target := NormalizeL2([]float32{
		float32(math.Cos(0.5)),
		float32(math.Sin(0.5)),
		float32(math.Cos(0.25)),
		float32(math.Sin(0.25)),
	})
	hits, err := idx.Search(SearchRequest{Vector: target, TopK: 5})
	if err != nil || len(hits) == 0 {
		t.Fatalf("HNSW Search failed: hits=%v err=%v", hits, err)
	}
	if hits[0].ID != "doc-010" {
		t.Fatalf("expected top HNSW hit doc-010, got %+v", hits[0])
	}

	// Filtered search for topic="infra" (odd indices only)
	filtered, err := idx.Search(SearchRequest{
		Vector: target,
		TopK:   3,
		Filter: map[string]string{"topic": "infra"},
	})
	if err != nil || len(filtered) != 3 {
		t.Fatalf("filtered Search failed: %v err=%v", filtered, err)
	}
	for _, h := range filtered {
		if h.Metadata["topic"] != "infra" {
			t.Fatalf("expected topic=infra, got %+v", h)
		}
	}

	if err := idx.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}

	// Append torn tail to vectors.wal and verify recovery
	walPath := filepath.Join(dir, "vectors.wal")
	f, err := os.OpenFile(walPath, os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		t.Fatalf("open wal failed: %v", err)
	}
	_, _ = f.Write([]byte{0x00, 0x00, 0x01, 0x00, 0xaa})
	_ = f.Close()

	idx2, err := Open(dir, Options{Dimension: 4, Metric: MetricCosine, QuantizeSQ8: true})
	if err != nil {
		t.Fatalf("reopen after torn tail failed: %v", err)
	}
	defer idx2.Close()

	if idx2.Stats().Count != 120 {
		t.Fatalf("expected 120 records after WAL recovery, got %d", idx2.Stats().Count)
	}
	if err := idx2.Compact(); err != nil {
		t.Fatalf("Compact failed: %v", err)
	}
}
