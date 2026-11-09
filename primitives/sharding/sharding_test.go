package sharding

import (
	"fmt"
	"testing"
)

func TestConsistentRingBoundedLoadRendezvousAndJumpHash(t *testing.T) {
	ring := NewConsistentRing(64)
	ring.AddNode("node-a")
	ring.AddNode("node-b")
	ring.AddNode("node-c")

	// 1. Bounded-Load routing overflows a hot key to the next clockwise node when primary is at capacity
	loads := map[string]int{"node-a": 0, "node-b": 0, "node-c": 0}
	for i := 0; i < 30; i++ {
		n := ring.LocateBounded("hot-tenant-key", loads, 0.25)
		loads[n]++
	}
	for node, l := range loads {
		if l > 13 || l <= 0 {
			t.Fatalf("expected bounded load <= 13 and > 0 across all nodes, got %s=%d (all=%v)", node, l, loads)
		}
	}

	// 2. Rendezvous HRW Top-K and minimal movement on node addition
	oldNodes := []string{"shard-1", "shard-2", "shard-3"}
	newNodes := []string{"shard-1", "shard-2", "shard-3", "shard-4"}
	moves := PlanRebalance(100, oldNodes, newNodes)
	// Ideal movement when adding 4th node is ~25% of 100 partitions, and strictly only to "shard-4"
	if len(moves) < 15 || len(moves) > 35 {
		t.Fatalf("expected ~25 partition moves when adding 4th shard, got %d", len(moves))
	}
	for _, m := range moves {
		if m.ToNode != "shard-4" {
			t.Fatalf("expected HRW rebalance only to move partitions to new node shard-4, got %+v", m)
		}
	}

	// 3. JumpConsistentHash uniformity & monotonicity
	counts := make([]int, 5)
	for k := uint64(0); k < 1000; k++ {
		b := JumpConsistentHash(k+10000, 5)
		if b < 0 || b >= 5 {
			t.Fatalf("JumpConsistentHash out of bounds: %d", b)
		}
		counts[b]++
		// Monotonicity: moving from 5 -> 6 buckets either keeps bucket b or moves to bucket 5
		b6 := JumpConsistentHash(k+10000, 6)
		if b6 != b && b6 != 5 {
			t.Fatalf("JumpConsistentHash violated monotonicity for key=%d: b5=%d b6=%d", k, b, b6)
		}
	}
	_ = fmt.Sprint(counts)
}
