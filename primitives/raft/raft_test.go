package raft

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"
)

func TestRaftLeaderElectionLogReplicationSnapshotsReadIndexLeasesAndFencingLocks(t *testing.T) {
	ctx := context.Background()
	cluster := NewCluster([]string{"raft-1", "raft-2", "raft-3"}, Config{
		PreVote:          true,
		LeaseReadEnabled: true,
		LeaseDuration:    2 * time.Second,
	})

	// 1. Elect raft-1 as initial leader
	n1 := cluster.Nodes["raft-1"]
	if err := n1.Campaign(ctx); err != nil {
		t.Fatalf("raft-1 Campaign failed: %v", err)
	}
	st1 := n1.Status()
	if st1.Role != RoleLeader || st1.Term != 1 {
		t.Fatalf("expected raft-1 to be leader in term 1, got role=%s term=%d", st1.Role, st1.Term)
	}

	// 2. Propose KV writes and verify replication across all 3 nodes
	for i, k := range []string{"region", "tier", "status"} {
		val := []byte("val-" + k)
		res, err := n1.ProposeKV(ctx, k, val)
		if err != nil {
			t.Fatalf("ProposeKV(%s) #%d failed: %v", k, i, err)
		}
		if !res.Applied {
			t.Fatalf("expected Applied=true for %s", k)
		}
	}

	for _, id := range []string{"raft-1", "raft-2", "raft-3"} {
		got, ok := cluster.Nodes[id].DefaultStateMachine().GetKV("region")
		if !ok || !bytes.Equal(got, []byte("val-region")) {
			t.Fatalf("node %s missing replicated key 'region': got=%q ok=%v", id, string(got), ok)
		}
	}

	// 3. Linearizable ReadIndex & Leader Lease Read
	val, readIdx, ok, err := n1.LinearizableGet(ctx, "tier")
	if err != nil || !ok || string(val) != "val-tier" || readIdx == 0 {
		t.Fatalf("LinearizableGet failed: val=%q readIdx=%d ok=%v err=%v", string(val), readIdx, ok, err)
	}

	// Non-leader must reject direct Propose and LinearizableGet
	if _, _, _, err := cluster.Nodes["raft-2"].LinearizableGet(ctx, "tier"); !errors.Is(err, ErrNotLeader) {
		t.Fatalf("expected ErrNotLeader on follower LinearizableGet, got %v", err)
	}

	// 4. Distributed Lock with Monotonic Fencing Tokens
	lock1, err := n1.AcquireLock(ctx, "db:primary", "worker-a", 30*time.Second, map[string]string{"zone": "us-east"})
	if err != nil || lock1 == nil {
		t.Fatalf("AcquireLock worker-a failed: %v", err)
	}
	if lock1.FencingToken == 0 {
		t.Fatalf("expected positive FencingToken, got 0")
	}

	// Contending owner must fail with ErrLockHeld while lease is active
	if _, err := n1.AcquireLock(ctx, "db:primary", "worker-b", 30*time.Second, nil); !errors.Is(err, ErrLockHeld) {
		t.Fatalf("expected ErrLockHeld for worker-b, got %v", err)
	}

	// Release by worker-a and re-acquire by worker-b -> must issue strictly greater FencingToken
	if err := n1.ReleaseLock(ctx, "db:primary", "worker-a", lock1.FencingToken); err != nil {
		t.Fatalf("ReleaseLock worker-a failed: %v", err)
	}
	lock2, err := n1.AcquireLock(ctx, "db:primary", "worker-b", 30*time.Second, nil)
	if err != nil || lock2 == nil {
		t.Fatalf("AcquireLock worker-b after release failed: %v", err)
	}
	if lock2.FencingToken <= lock1.FencingToken {
		t.Fatalf("expected monotonic fencing token > %d, got %d", lock1.FencingToken, lock2.FencingToken)
	}
	// Stale fencing token validation must reject lock1.FencingToken
	if err := n1.DefaultStateMachine().ValidateFencingToken("db:primary", lock1.FencingToken); !errors.Is(err, ErrStaleFencingToken) {
		t.Fatalf("expected ErrStaleFencingToken for old token %d, got %v", lock1.FencingToken, err)
	}

	// 5. Isolate raft-3, write more entries on quorum {raft-1, raft-2}, compact snapshot on raft-1,
	// then heal raft-3 and verify InstallSnapshot brings raft-3 up to date!
	cluster.Transport.Isolate("raft-3")
	for _, k := range []string{"snap-k1", "snap-k2", "snap-k3", "snap-k4"} {
		if _, err := n1.ProposeKV(ctx, k, []byte("v-"+k)); err != nil {
			t.Fatalf("ProposeKV(%s) while raft-3 isolated failed: %v", k, err)
		}
	}
	snap, err := n1.TakeSnapshot(0)
	if err != nil {
		t.Fatalf("TakeSnapshot failed: %v", err)
	}
	if snap.Metadata.LastIncludedIndex == 0 {
		t.Fatalf("expected positive LastIncludedIndex in snapshot")
	}

	cluster.Transport.Reconnect("raft-3")
	if ok, err := n1.BroadcastAppendEntries(ctx); err != nil || !ok {
		t.Fatalf("BroadcastAppendEntries after reconnecting raft-3 failed: ok=%v err=%v", ok, err)
	}
	gotSnapK4, ok := cluster.Nodes["raft-3"].DefaultStateMachine().GetKV("snap-k4")
	if !ok || string(gotSnapK4) != "v-snap-k4" {
		t.Fatalf("expected raft-3 to catch up via InstallSnapshot with snap-k4, got=%q ok=%v", string(gotSnapK4), ok)
	}

	// 6. Partition leader raft-1 from {raft-2, raft-3}; elect raft-2 in term 2; heal and verify raft-1 steps down
	cluster.Transport.Isolate("raft-1")
	n2 := cluster.Nodes["raft-2"]
	if err := n2.Campaign(ctx); err != nil {
		t.Fatalf("raft-2 Campaign failed: %v", err)
	}
	if n2.Status().Role != RoleLeader || n2.Status().Term <= st1.Term {
		t.Fatalf("expected raft-2 to become leader in higher term, got %+v", n2.Status())
	}
	if _, err := n2.ProposeKV(ctx, "failover-key", []byte("from-raft-2")); err != nil {
		t.Fatalf("ProposeKV on new leader raft-2 failed: %v", err)
	}

	cluster.Transport.Reconnect("raft-1")
	_, _ = n2.BroadcastAppendEntries(ctx)
	if n1.Status().Role != RoleFollower || n1.Status().LeaderID != "raft-2" {
		t.Fatalf("expected old leader raft-1 to step down to follower of raft-2, got %+v", n1.Status())
	}
	if v, ok := n1.DefaultStateMachine().GetKV("failover-key"); !ok || string(v) != "from-raft-2" {
		t.Fatalf("expected raft-1 to replicate failover-key from raft-2, got %q", string(v))
	}
}
