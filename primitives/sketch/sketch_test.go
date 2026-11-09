package sketch

import (
	"fmt"
	"math"
	"testing"
)

func TestHyperLogLogCountMinCuckooFilterAndTDigest(t *testing.T) {
	// 1. HyperLogLog++ distinct cardinality estimation + Merge
	h1 := NewHyperLogLog(12)
	h2 := NewHyperLogLog(12)
	for i := 0; i < 5000; i++ {
		h1.Add(fmt.Sprintf("user-%d", i))
	}
	for i := 2500; i < 7500; i++ {
		h2.Add(fmt.Sprintf("user-%d", i))
	}
	if err := h1.Merge(h2); err != nil {
		t.Fatalf("HLL Merge failed: %v", err)
	}
	est := h1.Count()
	// Exact union is 7500; 12-bit HLL standard error is ~1.6%
	if est < 7100 || est > 7900 {
		t.Fatalf("expected HLL union cardinality near 7500, got %d", est)
	}

	// 2. Count-Min Sketch with Conservative Update
	cms := NewCountMinSketch(4, 512)
	cms.Add("hot-key", 150)
	cms.Add("cold-key", 3)
	if got := cms.Estimate("hot-key"); got != 150 {
		t.Fatalf("expected hot-key estimate 150, got %d", got)
	}
	if got := cms.Estimate("cold-key"); got < 3 || got > 5 {
		t.Fatalf("expected cold-key estimate 3, got %d", got)
	}

	// 3. Cuckoo Filter Insert, Lookup, and Delete
	cf := NewCuckooFilter(256)
	if !cf.Insert("session-token-99") || !cf.Lookup("session-token-99") {
		t.Fatalf("expected CuckooFilter Insert & Lookup to succeed")
	}
	if !cf.Delete("session-token-99") || cf.Lookup("session-token-99") {
		t.Fatalf("expected CuckooFilter Delete to remove token")
	}

	// 4. Streaming t-Digest Quantiles (P50, P95, P99)
	td := NewTDigest(100)
	for i := 1; i <= 1000; i++ {
		td.Add(float64(i), 1.0)
	}
	p50 := td.Quantile(0.50)
	p99 := td.Quantile(0.99)
	if math.Abs(p50-500.5) > 15 || math.Abs(p99-990.0) > 10 {
		t.Fatalf("unexpected t-Digest quantiles: p50=%f p99=%f", p50, p99)
	}
}
