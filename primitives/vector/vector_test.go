package vector

import (
	"context"
	"errors"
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

func TestVectorShardReplicaDeltaSnapshotSyncAndScatterGatherMerge(t *testing.T) {
	ctx := context.Background()

	nodeA := NewMemory(Options{Dimension: 4, Metric: MetricCosine})
	nodeA.SetNodeID("node-a")
	nodeA.SetShardConfig(ShardConfig{TotalShards: 2, OwnedShards: []int{0}, ReplicaAll: false})
	defer nodeA.Close()

	nodeB := NewMemory(Options{Dimension: 4, Metric: MetricCosine})
	nodeB.SetNodeID("node-b")
	nodeB.SetShardConfig(ShardConfig{TotalShards: 2, OwnedShards: []int{1}, ReplicaAll: false})
	defer nodeB.Close()

	nodeReplica := NewMemory(Options{Dimension: 4, Metric: MetricCosine})
	nodeReplica.SetNodeID("node-replica")
	nodeReplica.SetShardConfig(ShardConfig{TotalShards: 2, ReplicaAll: true})
	defer nodeReplica.Close()

	unsubA := nodeA.Replication().Subscribe(func(dCtx context.Context, d VectorReplicationDelta) {
		if d.Replicated {
			return
		}
		_, _ = nodeB.ApplyDelta(dCtx, d)
		_, _ = nodeReplica.ApplyDelta(dCtx, d)
	})
	defer unsubA()

	unsubB := nodeB.Replication().Subscribe(func(dCtx context.Context, d VectorReplicationDelta) {
		if d.Replicated {
			return
		}
		_, _ = nodeA.ApplyDelta(dCtx, d)
		_, _ = nodeReplica.ApplyDelta(dCtx, d)
	})
	defer unsubB()

	for i := 1; i <= 10; i++ {
		id := fmt.Sprintf("vec-%d", i)
		shard := ShardForID(id, 2)
		angle := float64(i) * 0.2
		rec := Record{
			ID: id,
			Vector: NormalizeL2([]float32{
				float32(math.Cos(angle)),
				float32(math.Sin(angle)),
				float32(math.Cos(angle * 0.5)),
				float32(math.Sin(angle * 0.5)),
			}),
			Metadata: map[string]string{
				"shard": fmt.Sprintf("s%d", shard),
				"title": fmt.Sprintf("Vector Doc %d", i),
			},
		}
		if shard == 0 {
			if err := nodeA.Upsert(rec); err != nil {
				t.Fatalf("nodeA.Upsert(%s): %v", id, err)
			}
		} else {
			if err := nodeB.Upsert(rec); err != nil {
				t.Fatalf("nodeB.Upsert(%s): %v", id, err)
			}
		}
	}

	if nodeA.Stats().Count+nodeB.Stats().Count != 10 {
		t.Fatalf("expected 10 vectors across nodeA (%d) + nodeB (%d)", nodeA.Stats().Count, nodeB.Stats().Count)
	}
	if nodeReplica.Stats().Count != 10 {
		t.Fatalf("expected nodeReplica to converge to 10 vectors, got %d", nodeReplica.Stats().Count)
	}

	// Delete vec-1 on its owning shard and verify causal tombstone propagation
	if ShardForID("vec-1", 2) == 0 {
		_ = nodeA.Delete("vec-1")
	} else {
		_ = nodeB.Delete("vec-1")
	}
	if nodeReplica.Stats().Count != 9 {
		t.Fatalf("expected 9 vectors on nodeReplica after delete delta, got %d", nodeReplica.Stats().Count)
	}

	// Verify tamper rejection
	tampered := VectorReplicationDelta{
		OriginNodeID: "node-a",
		Seq:          999,
		Op:           "upsert",
		ID:           "bad",
		Checksum:     "0000",
	}
	if _, err := nodeReplica.ApplyDelta(ctx, tampered); !errors.Is(err, ErrReplicationChecksumMismatch) {
		t.Fatalf("expected ErrReplicationChecksumMismatch on tampered delta, got %v", err)
	}

	// Verify scatter-gather HNSW merge across disjoint shard nodes (nodeA + nodeB)
	qVec := NormalizeL2([]float32{
		float32(math.Cos(0.4)),
		float32(math.Sin(0.4)),
		float32(math.Cos(0.2)),
		float32(math.Sin(0.2)),
	})
	hitsA, err := nodeA.Search(SearchRequest{Vector: qVec, TopK: 5})
	if err != nil {
		t.Fatalf("nodeA.Search: %v", err)
	}
	hitsB, err := nodeB.Search(SearchRequest{Vector: qVec, TopK: 5})
	if err != nil {
		t.Fatalf("nodeB.Search: %v", err)
	}
	merged := MergeVectorHits([][]Hit{hitsA, hitsB}, 5)
	if len(merged) == 0 || merged[0].ID != "vec-2" {
		t.Fatalf("expected top scatter-gather merged hit vec-2, got %+v", merged)
	}

	// Verify late-joining node catches up via ExportSnapshot + MergeSnapshot
	lateNode := NewMemory(Options{Dimension: 4, Metric: MetricCosine})
	lateNode.SetNodeID("node-late")
	defer lateNode.Close()

	snapA, err := nodeA.ExportSnapshot()
	if err != nil {
		t.Fatalf("nodeA.ExportSnapshot: %v", err)
	}
	snapB, err := nodeB.ExportSnapshot()
	if err != nil {
		t.Fatalf("nodeB.ExportSnapshot: %v", err)
	}
	if _, err := lateNode.MergeSnapshot(ctx, snapA); err != nil {
		t.Fatalf("lateNode.MergeSnapshot(snapA): %v", err)
	}
	if _, err := lateNode.MergeSnapshot(ctx, snapB); err != nil {
		t.Fatalf("lateNode.MergeSnapshot(snapB): %v", err)
	}
	if lateNode.Stats().Count != 9 {
		t.Fatalf("expected lateNode to converge to 9 vectors after snapshot merge, got %d", lateNode.Stats().Count)
	}
}

func TestVectorDeterministicTextEmbeddingHNSWGraphInspectAndHybridFusion(t *testing.T) {
	ctx := context.Background()
	idx := NewMemory(Options{Dimension: 64, Metric: MetricCosine, M: 8, EfConstruction: 32, EfSearch: 16})
	defer idx.Close()

	corpus := []struct {
		id   string
		text string
	}{
		{"doc-raft", "Distributed Raft consensus leader election log replication and ReadIndex lease reads"},
		{"doc-hnsw", "Hierarchical Navigable Small World HNSW approximate nearest neighbor vector search and RRF"},
		{"doc-otlp", "OpenTelemetry OTLP binary protobuf traces metrics logs continuous CPU heap profiler"},
	}
	for _, item := range corpus {
		if err := idx.UpsertText(ctx, item.id, item.text, map[string]string{"id": item.id}); err != nil {
			t.Fatalf("UpsertText(%s): %v", item.id, err)
		}
	}

	diag := idx.InspectGraph()
	if diag.NodeCount != 3 || diag.EntryNodeID == "" {
		t.Fatalf("unexpected HNSWGraphDiagnostic: %+v", diag)
	}

	hits, err := idx.SearchText(ctx, "HNSW nearest neighbor vector search", 3, nil)
	if err != nil || len(hits) == 0 || hits[0].ID != "doc-hnsw" {
		t.Fatalf("expected doc-hnsw as top semantic vector hit, got %+v (err=%v)", hits, err)
	}

	fused := HybridFuseHits(60, []string{"doc-hnsw", "doc-raft"}, hits)
	if len(fused) == 0 || fused[0].ID != "doc-hnsw" {
		t.Fatalf("expected doc-hnsw as top RRF fused hit, got %+v", fused)
	}
}

