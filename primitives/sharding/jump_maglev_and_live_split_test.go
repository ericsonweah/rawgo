package sharding

import (
	"bytes"
	"fmt"
	"math"
	"sync"
	"sync/atomic"
	"testing"
)

func TestJumpConsistentHashZeroAllocAndMaglevMinimalDisruption(t *testing.T) {
	// 1. Verify exact 0 allocs/op for JumpConsistentHashBuckets & JumpConsistentHashKey
	var sink int
	allocsInt := testing.AllocsPerRun(1000, func() {
		sink = JumpConsistentHashBuckets(0xdeadbeefcafebabe, 128)
	})
	allocsStr := testing.AllocsPerRun(1000, func() {
		sink += JumpConsistentHashKey("tenant:eu-central:994821", 128)
	})
	if allocsInt != 0 || allocsStr != 0 {
		t.Fatalf("expected 0 allocs/op for JumpConsistentHash, got int=%.1f str=%.1f (sink=%d)", allocsInt, allocsStr, sink)
	}

	// Verify agreement between int32 JumpConsistentHash and int JumpConsistentHashBuckets
	for k := uint64(1); k <= 5000; k++ {
		b32 := int(JumpConsistentHash(k*987654321, 37))
		bInt := JumpConsistentHashBuckets(k*987654321, 37)
		if b32 != bInt {
			t.Fatalf("mismatch at k=%d: int32=%d int=%d", k, b32, bInt)
		}
	}

	// 2. Google MaglevTable (M = 65537): O(1) 0-alloc lookup, order independence, and disruption < 1.1/N
	nodes9 := make([]string, 9)
	for i := 0; i < 9; i++ {
		nodes9[i] = fmt.Sprintf("backend-10.0.0.%d:8080", i+1)
	}
	nodes10 := append(append([]string(nil), nodes9...), "backend-10.0.0.10:8080")

	t9, err := NewMaglevTable(nodes9, DefaultMaglevTableSize)
	if err != nil {
		t.Fatalf("NewMaglevTable(9): %v", err)
	}
	t10, err := NewMaglevTable(nodes10, DefaultMaglevTableSize)
	if err != nil {
		t.Fatalf("NewMaglevTable(10): %v", err)
	}

	// Reverse input order must produce 0% disruption (100% deterministic table)
	reversed10 := make([]string, len(nodes10))
	for i := range nodes10 {
		reversed10[i] = nodes10[len(nodes10)-1-i]
	}
	t10Rev, err := NewMaglevTable(reversed10, DefaultMaglevTableSize)
	if err != nil {
		t.Fatalf("NewMaglevTable(reversed10): %v", err)
	}
	if revDisrupt, err := t10.DisruptionRatio(t10Rev); err != nil || revDisrupt != 0 {
		t.Fatalf("expected 0 disruption for permuted input order, got %v err=%v", revDisrupt, err)
	}

	var lookupSink string
	maglevAllocs := testing.AllocsPerRun(1000, func() {
		lookupSink = t10.Lookup("conn:192.0.2.44:51422->198.51.100.1:443")
	})
	if maglevAllocs != 0 || lookupSink == "" {
		t.Fatalf("expected 0 allocs/op on MaglevTable.Lookup, got %.1f", maglevAllocs)
	}

	// Uniform slot balance on unweighted N=10 across M=65537: each backend gets 6553 or 6554 slots!
	dist10 := t10.SlotDistribution()
	for _, n := range nodes10 {
		c := dist10[n]
		if c < 6553 || c > 6554 {
			t.Fatalf("expected exact slot balance [6553,6554] on M=65537 N=10, got %s=%d", n, c)
		}
	}

	// Disruption bound on node addition (9 -> 10, N=10): must be strictly < 1.1 / 10 = 0.110
	disruptAdd, err := t9.DisruptionRatio(t10)
	if err != nil {
		t.Fatalf("DisruptionRatio add: %v", err)
	}
	maxAllowed10 := 1.1 / 10.0
	if disruptAdd >= maxAllowed10 || disruptAdd < 0.95/10.0 {
		t.Fatalf("expected Maglev 9->10 disruption in [0.095, %.4f), got %.5f", maxAllowed10, disruptAdd)
	}

	// Disruption bound on dynamic RemoveNode (10 -> 9): must match t9 with disruption < 1.1 / 10
	t10Clone, _ := NewMaglevTable(nodes10, DefaultMaglevTableSize)
	if err := t10Clone.RemoveNode("backend-10.0.0.10:8080"); err != nil {
		t.Fatalf("RemoveNode: %v", err)
	}
	disruptRem, err := t10.DisruptionRatio(t10Clone)
	if err != nil || disruptRem >= maxAllowed10 {
		t.Fatalf("expected Maglev 10->9 disruption < %.4f, got %.5f err=%v", maxAllowed10, disruptRem, err)
	}

	// 3. Heterogeneous Backend Weights (1 : 3 : 6 => 10%, 30%, 60% of 65537 slots)
	wt, err := NewWeightedMaglevTable([]MaglevBackend{
		{ID: "small", Weight: 1},
		{ID: "medium", Weight: 3},
		{ID: "large", Weight: 6},
	}, DefaultMaglevTableSize)
	if err != nil {
		t.Fatalf("NewWeightedMaglevTable: %v", err)
	}
	wDist := wt.SlotDistribution()
	for id, wantFrac := range map[string]float64{"small": 0.10, "medium": 0.30, "large": 0.60} {
		gotFrac := float64(wDist[id]) / float64(DefaultMaglevTableSize)
		if math.Abs(gotFrac-wantFrac) > 0.001 {
			t.Fatalf("weighted Maglev slot share for %s: got %.5f, want %.5f (counts=%v)", id, gotFrac, wantFrac, wDist)
		}
	}
}

func TestShardSplitOrchestratorZeroLostOrDuplicateWritesUnderConcurrentLoad(t *testing.T) {
	parent := NewRangeShard("shard-0", "k0000", "k9999")

	// Seed 400 initial keys in READ_OLD before starting split (200 < k5000, 200 >= k5000)
	orch, err := NewShardSplitOrchestrator(parent, "k5000", "shard-0-left", "shard-0-right", 17)
	if err != nil {
		t.Fatalf("NewShardSplitOrchestrator: %v", err)
	}
	if orch.Phase() != SplitPhaseReadOld {
		t.Fatalf("expected initial phase READ_OLD, got %s", orch.Phase())
	}

	expectedValues := make(map[string][]byte)
	var expMu sync.Mutex

	for i := 0; i < 400; i++ {
		key := fmt.Sprintf("k%04d", i*20+10) // k0010 .. k7990
		val := []byte(fmt.Sprintf("seed-v-%d", i))
		if _, err := orch.Put(key, val); err != nil {
			t.Fatalf("seed Put(%s): %v", key, err)
		}
		expectedValues[key] = val
	}

	// Launch 12 concurrent mutation goroutines + 6 concurrent reader goroutines while driving:
	// READ_OLD -> BACKFILL_SHADOW -> DUAL_WRITE_CATCHUP -> ATOMIC_CUTOVER -> post-cutover writes!
	const numMutators = 12
	const opsPerMutator = 120
	var wg sync.WaitGroup
	var readErrors atomic.Int64

	// Hot counter keys spanning both left (< k5000) and right (>= k5000) child shards
	counterKeys := [...]string{"k1000", "k2500", "k4999", "k5000", "k7500", "k9000"}
	var expectedCounter [len(counterKeys)]atomic.Int64

	stopReaders := make(chan struct{})
	var readerWG sync.WaitGroup
	for r := 0; r < 6; r++ {
		readerWG.Add(1)
		go func(rID int) {
			defer readerWG.Done()
			step := 0
			for {
				select {
				case <-stopReaders:
					return
				default:
					ck := counterKeys[(rID+step)%len(counterKeys)]
					if _, _, err := orch.GetCounter(ck); err != nil {
						readErrors.Add(1)
					}
					rk := fmt.Sprintf("k%04d", ((rID*31+step)*20+10)%8000)
					if rk >= "k0000" && rk < "k9999" {
						if _, _, err := orch.Get(rk); err != nil {
							readErrors.Add(1)
						}
					}
					step++
				}
			}
		}(r)
	}

	startBarrier := make(chan struct{})
	for w := 0; w < numMutators; w++ {
		wg.Add(1)
		go func(wID int) {
			defer wg.Done()
			<-startBarrier
			for op := 0; op < opsPerMutator; op++ {
				// 1. Non-idempotent counter increment WITH deliberate duplicate retry of the same mutationID!
				cIdx := (wID + op) % len(counterKeys)
				ck := counterKeys[cIdx]
				mutID := fmt.Sprintf("inc-w%d-op%d", wID, op)
				if _, _, err := orch.IncrementCounter(ck, 3, mutID); err != nil {
					t.Errorf("IncrementCounter(%s): %v", ck, err)
					return
				}
				// Retry with identical mutID: must NOT double-increment!
				if _, _, err := orch.IncrementCounter(ck, 3, mutID); err != nil {
					t.Errorf("duplicate retry IncrementCounter(%s): %v", ck, err)
					return
				}
				expectedCounter[cIdx].Add(3)

				// 2. Disjoint per-worker key range mutations (Put + periodic Delete + re-Put) across both halves
				kNum := 100 + wID*600 + (op % 500) // spans k0100 .. k7800 across left & right shards
				kvKey := fmt.Sprintf("k%04d", kNum)
				if op%7 == 3 {
					delID := fmt.Sprintf("del-w%d-op%d", wID, op)
					if _, err := orch.Delete(kvKey, delID); err != nil {
						t.Errorf("Delete(%s): %v", kvKey, err)
						return
					}
					expMu.Lock()
					delete(expectedValues, kvKey)
					expMu.Unlock()
				} else {
					putID := fmt.Sprintf("put-w%d-op%d", wID, op)
					payload := []byte(fmt.Sprintf("val-w%d-op%d", wID, op))
					if _, err := orch.Put(kvKey, payload, putID); err != nil {
						t.Errorf("Put(%s): %v", kvKey, err)
						return
					}
					// Duplicate retry with same putID
					if _, err := orch.Put(kvKey, payload, putID); err != nil {
						t.Errorf("duplicate Put(%s): %v", kvKey, err)
						return
					}
					expMu.Lock()
					expectedValues[kvKey] = payload
					expMu.Unlock()
				}
			}
		}(w)
	}

	// Release concurrent mutators while orchestrator steps through all 4 online split phases!
	close(startBarrier)

	if _, err := orch.RunBackfillShadow(); err != nil {
		t.Fatalf("RunBackfillShadow: %v", err)
	}
	if orch.Phase() != SplitPhaseBackfillShadow {
		t.Fatalf("expected phase BACKFILL_SHADOW, got %s", orch.Phase())
	}

	if _, err := orch.RunDualWriteCatchup(); err != nil {
		t.Fatalf("RunDualWriteCatchup: %v", err)
	}
	if orch.Phase() != SplitPhaseDualWriteCatchup {
		t.Fatalf("expected phase DUAL_WRITE_CATCHUP, got %s", orch.Phase())
	}

	cutRep, err := orch.AtomicCutover()
	if err != nil {
		t.Fatalf("AtomicCutover: %v", err)
	}
	if !cutRep.ParityVerified || orch.Phase() != SplitPhaseAtomicCutover {
		t.Fatalf("expected ParityVerified & ATOMIC_CUTOVER, got %+v", cutRep)
	}

	wg.Wait()
	close(stopReaders)
	readerWG.Wait()

	if readErrors.Load() != 0 {
		t.Fatalf("expected 0 concurrent read errors during live split, got %d", readErrors.Load())
	}

	// Verify 100% counter exactness (proves ZERO lost increments and ZERO duplicate increments!)
	for i, ck := range counterKeys {
		got, ok, err := orch.GetCounter(ck)
		want := expectedCounter[i].Load()
		if err != nil || !ok || got != want {
			t.Fatalf("counter mismatch on %s: got=%d (ok=%v err=%v), want=%d", ck, got, ok, err, want)
		}
	}

	// Verify LeftShard and RightShard key range partitioning and 100% value parity with ground truth!
	leftShard, rightShard := orch.ChildShards()
	leftSnap := leftShard.LiveSnapshot()
	rightSnap := rightShard.LiveSnapshot()

	for k := range leftSnap {
		if k < "k0000" || k >= "k5000" {
			t.Fatalf("left shard contains out-of-range key %q", k)
		}
	}
	for k := range rightSnap {
		if k < "k5000" || k >= "k9999" {
			t.Fatalf("right shard contains out-of-range key %q", k)
		}
	}

	// Check every expected live key/value in ground truth
	for k, wantVal := range expectedValues {
		// Counter keys had Put/seed or IncrementCounter; check non-counter keys for exact byte payload
		isCounterKey := false
		for _, ck := range counterKeys {
			if k == ck {
				isCounterKey = true
				break
			}
		}
		if isCounterKey {
			continue
		}
		gotVal, ok, err := orch.Get(k)
		if err != nil || !ok || !bytes.Equal(gotVal, wantVal) {
			t.Fatalf("key %s mismatch after cutover: got=%q (ok=%v err=%v), want=%q", k, gotVal, ok, err, wantVal)
		}
	}

	// Verify post-cutover mutations do NOT touch frozen ParentShard
	parentBefore := parent.LiveSnapshot()
	if _, err := orch.Put("k1234", []byte("post-cutover-left")); err != nil {
		t.Fatalf("post-cutover Put: %v", err)
	}
	parentAfter := parent.LiveSnapshot()
	if bytes.Equal(parentAfter["k1234"].Value, []byte("post-cutover-left")) && !bytes.Equal(parentBefore["k1234"].Value, []byte("post-cutover-left")) {
		t.Fatalf("expected frozen parent shard not to receive writes after ATOMIC_CUTOVER")
	}
}

func BenchmarkJumpConsistentHashBuckets(b *testing.B) {
	b.ReportAllocs()
	var sink int
	for i := 0; i < b.N; i++ {
		sink = JumpConsistentHashBuckets(uint64(i)*0x9e3779b97f4a7c15, 256)
	}
	_ = sink
}

func BenchmarkMaglevLookup65537(b *testing.B) {
	nodes := []string{
		"node-01", "node-02", "node-03", "node-04", "node-05",
		"node-06", "node-07", "node-08", "node-09", "node-10",
	}
	tbl, err := NewMaglevTable(nodes, DefaultMaglevTableSize)
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	var sink string
	for i := 0; i < b.N; i++ {
		sink = tbl.LookupHash(uint64(i) * 0xbf58476d1ce4e5b9)
	}
	_ = sink
}

func BenchmarkShardSplitDualWritePut(b *testing.B) {
	parent := NewRangeShard("p0", "a", "z")
	orch, err := NewShardSplitOrchestrator(parent, "m", "p0-l", "p0-r", 64)
	if err != nil {
		b.Fatal(err)
	}
	_, _ = orch.RunBackfillShadow()
	_, _ = orch.RunDualWriteCatchup()
	val := []byte("payload-64-bytes-value")
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := orch.Put("k-bench", val); err != nil {
			b.Fatal(err)
		}
	}
}
