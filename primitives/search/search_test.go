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

	"github.com/ericsonweah/rawgo/primitives/search"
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

func TestSearchShardReplicaDeltaSnapshotSyncAndScatterGatherMerge(t *testing.T) {
	ctx := context.Background()

	// Create 2 shard engines (Shard 0 on node-a, Shard 1 on node-b) and 1 full replica engine (node-replica)
	nodeA := search.NewMemory(search.Options{})
	nodeA.SetNodeID("node-a")
	nodeA.SetShardConfig(search.ShardConfig{TotalShards: 2, OwnedShards: []int{0}, ReplicaAll: false})
	defer nodeA.Close()

	nodeB := search.NewMemory(search.Options{})
	nodeB.SetNodeID("node-b")
	nodeB.SetShardConfig(search.ShardConfig{TotalShards: 2, OwnedShards: []int{1}, ReplicaAll: false})
	defer nodeB.Close()

	nodeReplica := search.NewMemory(search.Options{})
	nodeReplica.SetNodeID("node-replica")
	nodeReplica.SetShardConfig(search.ShardConfig{TotalShards: 2, ReplicaAll: true})
	defer nodeReplica.Close()

	// Subscribe nodeA -> nodeB & nodeReplica via real-time delta stream
	unsubA := nodeA.Replication().Subscribe(func(dCtx context.Context, d search.SearchReplicationDelta) {
		if d.Replicated {
			return
		}
		_, _ = nodeB.ApplyDelta(dCtx, d)
		_, _ = nodeReplica.ApplyDelta(dCtx, d)
	})
	defer unsubA()

	unsubB := nodeB.Replication().Subscribe(func(dCtx context.Context, d search.SearchReplicationDelta) {
		if d.Replicated {
			return
		}
		_, _ = nodeA.ApplyDelta(dCtx, d)
		_, _ = nodeReplica.ApplyDelta(dCtx, d)
	})
	defer unsubB()

	// Index 8 documents across shards
	for i := 1; i <= 8; i++ {
		id := fmt.Sprintf("doc-%d", i)
		shard := search.ShardForID(id, 2)
		doc := search.Document{
			ID: id,
			Fields: map[string]string{
				"title": fmt.Sprintf("Distributed Search Shard Guide %d", i),
				"body":  fmt.Sprintf("BM25F scatter gather federation across shard %d item %d", shard, i),
			},
			Facets: map[string][]string{
				"shard": {fmt.Sprintf("s%d", shard)},
			},
		}
		if shard == 0 {
			if err := nodeA.Index(ctx, doc); err != nil {
				t.Fatalf("nodeA.Index(%s): %v", id, err)
			}
		} else {
			if err := nodeB.Index(ctx, doc); err != nil {
				t.Fatalf("nodeB.Index(%s): %v", id, err)
			}
		}
	}

	// Verify shard isolation on nodeA and nodeB, and full convergence on nodeReplica
	if nodeA.Stats().Documents+nodeB.Stats().Documents != 8 {
		t.Fatalf("expected total 8 documents partitioned across nodeA (%d) + nodeB (%d)", nodeA.Stats().Documents, nodeB.Stats().Documents)
	}
	if nodeReplica.Stats().Documents != 8 {
		t.Fatalf("expected nodeReplica to converge to all 8 documents, got %d", nodeReplica.Stats().Documents)
	}

	// Delete doc-1 on its owning shard and verify causal tombstone propagation to nodeReplica
	if search.ShardForID("doc-1", 2) == 0 {
		_ = nodeA.Delete(ctx, "doc-1")
	} else {
		_ = nodeB.Delete(ctx, "doc-1")
	}
	if nodeReplica.Stats().Documents != 7 {
		t.Fatalf("expected 7 docs on nodeReplica after delete delta, got %d", nodeReplica.Stats().Documents)
	}

	// Verify tamper rejection on corrupted delta checksum
	tampered := search.SearchReplicationDelta{
		OriginNodeID: "node-a",
		Seq:          999,
		Op:           "upsert",
		ID:           "tampered",
		Checksum:     "deadbeef",
	}
	if _, err := nodeReplica.ApplyDelta(ctx, tampered); !errors.Is(err, search.ErrReplicationChecksumMismatch) {
		t.Fatalf("expected ErrReplicationChecksumMismatch on tampered delta, got %v", err)
	}

	// Verify scatter-gather query merge across disjoint shard nodes (nodeA + nodeB) matches full replica
	qReq := search.SearchRequest{
		Query:           "distributed scatter gather",
		Limit:           10,
		Facets:          []search.FacetRequest{{Field: "shard"}},
		HighlightFields: []string{"title"},
	}
	resA, err := nodeA.Search(ctx, qReq)
	if err != nil {
		t.Fatalf("nodeA.Search: %v", err)
	}
	resB, err := nodeB.Search(ctx, qReq)
	if err != nil {
		t.Fatalf("nodeB.Search: %v", err)
	}
	merged := search.MergeSearchResults([]*search.SearchResult{resA, resB}, 0, 10, qReq.Facets)
	if merged.Total != 7 || len(merged.Hits) != 7 {
		t.Fatalf("expected scatter-gather merged Total=7, got %d", merged.Total)
	}

	// Verify late-joining node catches up via ExportSnapshot + MergeSnapshot
	lateNode := search.NewMemory(search.Options{})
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
	if lateNode.Stats().Documents != 7 {
		t.Fatalf("expected lateNode to converge to 7 docs after snapshot merge, got %d", lateNode.Stats().Documents)
	}
}

func TestSearchPositionalPhraseSlopBM25FFieldScoresAndReciprocalRankFusion(t *testing.T) {
	ctx := context.Background()
	eng := search.NewMemory(search.Options{})
	defer eng.Close()

	docs := []search.Document{
		{
			ID: "doc-raft",
			Fields: map[string]string{
				"title":   "Distributed Raft Consensus Engine",
				"summary": "Leader election and log replication with ReadIndex lease reads",
				"body":    "Raft elects a single leader per term and replicates log entries across a majority quorum.",
			},
		},
		{
			ID: "doc-hnsw",
			Fields: map[string]string{
				"title":   "Hierarchical Navigable Small World Vector Index",
				"summary": "Approximate nearest neighbor search and Reciprocal Rank Fusion",
				"body":    "Hybrid search fuses BM25F lexical rankings with HNSW vector similarity.",
			},
		},
	}
	if err := eng.BatchIndex(ctx, docs); err != nil {
		t.Fatalf("BatchIndex: %v", err)
	}

	// 1. Exact phrase vs slop proximity matching
	phraseHits, err := eng.SearchPhraseWithSlop(ctx, search.PhraseQueryRequest{
		Phrase: "Distributed Consensus Engine",
		Slop:   1, // "Raft" sits between "Distributed" and "Consensus"
	})
	if err != nil || len(phraseHits) != 1 || phraseHits[0].ID != "doc-raft" {
		t.Fatalf("expected doc-raft on Slop=1 proximity phrase query, got %+v (err=%v)", phraseHits, err)
	}
	if phraseHits[0].FieldScores["title"] <= 0 {
		t.Fatalf("expected positive title BM25F score, got %+v", phraseHits[0].FieldScores)
	}

	// 2. Hybrid Search with RRF fusion
	hybridRes, err := eng.SearchHybrid(ctx, search.HybridSearchRequest{
		Query: "raft consensus quorum",
		VectorHits: []search.VectorCandidate{
			{ID: "doc-raft", Score: 0.94},
			{ID: "doc-hnsw", Score: 0.42},
		},
		RRFK:            60,
		HighlightFields: []string{"title", "body"},
	})
	if err != nil {
		t.Fatalf("SearchHybrid: %v", err)
	}
	if len(hybridRes.Hits) < 2 || hybridRes.Hits[0].ID != "doc-raft" {
		t.Fatalf("expected doc-raft as #1 RRF hit, got %+v", hybridRes.Hits)
	}
	if hybridRes.Hits[0].LexicalRank != 1 || hybridRes.Hits[0].VectorRank != 1 || hybridRes.Hits[0].RRFScore <= 0 {
		t.Fatalf("unexpected RRF ranks/score on top hit: %+v", hybridRes.Hits[0])
	}
}

