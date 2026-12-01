package vector

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"hash/crc32"
	"os"
	"path/filepath"
	"testing"
)

func TestSQ8ZeroAllocDistanceEquivalence(t *testing.T) {
	query := DeterministicTextEmbedding("distributed linearizable consensus wal", 128)
	doc := DeterministicTextEmbedding("raft log group commit wal durability", 128)
	sq := QuantizeSQ8(doc)
	deq := sq.Dequantize()

	for _, m := range []Metric{MetricCosine, MetricDotProduct, MetricEuclideanL2} {
		got := ComputeSimilaritySQ8(m, query, &sq)
		want := ComputeSimilarity(m, query, deq)
		if got != want {
			t.Fatalf("metric %s mismatch: got %v want %v", m, got, want)
		}
	}

	allocs := testing.AllocsPerRun(100, func() {
		_ = ComputeSimilaritySQ8(MetricCosine, query, &sq)
		_ = ComputeSimilaritySQ8(MetricDotProduct, query, &sq)
		_ = ComputeSimilaritySQ8(MetricEuclideanL2, query, &sq)
	})
	if allocs != 0 {
		t.Fatalf("expected 0 allocs/op in ComputeSimilaritySQ8, got %v", allocs)
	}
}

func TestBinaryWALUpsertBatchLegacyCompatibilityAndCLI(t *testing.T) {
	dir := t.TempDir()
	walPath := filepath.Join(dir, "vectors.wal")

	// Seed a legacy JSON WAL frame first to verify mixed legacy-JSON + binary WAL replay!
	legacyRec := Record{
		ID:       "legacy-json-doc",
		Vector:   []float32{1, 0, 0, 0},
		Metadata: map[string]string{"era": "json"},
	}
	legacyBytes, err := json.Marshal(walEntry{Op: "upsert", ID: legacyRec.ID, Record: &legacyRec})
	if err != nil {
		t.Fatalf("marshal legacy entry: %v", err)
	}
	frame := make([]byte, 8+len(legacyBytes))
	binary.BigEndian.PutUint32(frame[:4], uint32(len(legacyBytes)))
	binary.BigEndian.PutUint32(frame[4:8], crc32.ChecksumIEEE(legacyBytes))
	copy(frame[8:], legacyBytes)
	if err := os.WriteFile(walPath, frame, 0o644); err != nil {
		t.Fatalf("write legacy WAL: %v", err)
	}

	idx, err := Open(dir, Options{Dimension: 4, Metric: MetricCosine, QuantizeSQ8: true})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	batch := []Record{
		{ID: "bin-1", Vector: []float32{0, 1, 0, 0}, Metadata: map[string]string{"era": "bin"}},
		{ID: "bin-2", Vector: []float32{0, 0, 1, 0}, Metadata: map[string]string{"era": "bin"}},
		{ID: "bin-3", Vector: []float32{0, 0, 0, 1}, Metadata: map[string]string{"era": "bin"}},
	}
	if err := idx.UpsertBatch(batch); err != nil {
		t.Fatalf("UpsertBatch: %v", err)
	}
	if err := idx.Delete("bin-2"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if err := idx.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// Append torn trailing bytes to verify crash-safe tail truncation on binary WAL!
	f, err := os.OpenFile(walPath, os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		t.Fatalf("open WAL for torn tail: %v", err)
	}
	_, _ = f.Write([]byte{0x00, 0x00, 0x00, 0x20, 0xde, 0xad})
	_ = f.Close()

	reopened, err := Open(dir, Options{Dimension: 4, Metric: MetricCosine, QuantizeSQ8: true})
	if err != nil {
		t.Fatalf("Reopen after torn tail: %v", err)
	}
	defer reopened.Close()

	if stats := reopened.Stats(); stats.Count != 3 {
		t.Fatalf("expected 3 live records (legacy-json-doc + bin-1 + bin-3), got %d", stats.Count)
	}
	if _, ok := reopened.Get("bin-2"); ok {
		t.Fatalf("expected deleted bin-2 to remain absent after binary WAL replay")
	}

	var stdout, stderr bytes.Buffer
	if code := RunCLI(context.Background(), []string{"self-test", "--json"}, &stdout, &stderr); code != 0 {
		t.Fatalf("vector RunCLI self-test failed code=%d stderr=%s", code, stderr.String())
	}
	if !bytes.Contains(stdout.Bytes(), []byte(`"status": "ok"`)) {
		t.Fatalf("unexpected CLI output: %s", stdout.String())
	}
}

func FuzzDecodeBinaryWALPayload(f *testing.F) {
	var buf bytes.Buffer
	rec := Record{ID: "doc-1", Vector: []float32{0.25, -0.5, 0.75, 1.0}, Metadata: map[string]string{"k": "v"}}
	_ = appendFramedWALEntry(&buf, walEntry{Op: "upsert", ID: rec.ID, Record: &rec})
	if buf.Len() > 8 {
		f.Add(bytes.Clone(buf.Bytes()[8:]))
	}
	buf.Reset()
	_ = appendFramedWALEntry(&buf, walEntry{Op: "delete", ID: "doc-1"})
	if buf.Len() > 8 {
		f.Add(bytes.Clone(buf.Bytes()[8:]))
	}

	f.Fuzz(func(t *testing.T, raw []byte) {
		entry, err := decodeBinaryWALPayload(raw)
		if err != nil {
			return
		}
		if entry.Op != "upsert" && entry.Op != "delete" {
			t.Fatalf("unexpected decoded op %q", entry.Op)
		}
	})
}

func BenchmarkSQ8DistanceKernel128D(b *testing.B) {
	q := DeterministicTextEmbedding("query vector benchmark", 128)
	sq := QuantizeSQ8(DeterministicTextEmbedding("document vector benchmark", 128))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = ComputeSimilaritySQ8(MetricCosine, q, &sq)
	}
}

func BenchmarkHNSWQuantizedSQ8Search1000(b *testing.B) {
	idx := NewMemory(Options{
		Dimension:   128,
		Metric:      MetricCosine,
		QuantizeSQ8: true,
	})
	recs := make([]Record, 1000)
	for i := range recs {
		recs[i] = Record{
			ID:     fmt.Sprintf("doc-%04d", i),
			Vector: DeterministicTextEmbedding(fmt.Sprintf("cluster-%d shard-%d document", i%25, i), 128),
		}
	}
	if err := idx.UpsertBatch(recs); err != nil {
		b.Fatal(err)
	}
	query := recs[42].Vector
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := idx.Search(SearchRequest{Vector: query, TopK: 10}); err != nil {
			b.Fatal(err)
		}
	}
}
