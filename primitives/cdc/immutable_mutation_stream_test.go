package cdc

import (
	"testing"
	"time"
)

func TestImmutableMutationStreamCheckpointAndPointInTimeReplay(t *testing.T) {
	stream := NewImmutableMutationStream()
	subCh, unsub := stream.Subscribe(8)
	defer unsub()

	t0 := time.Now().UTC()
	e1 := stream.AppendMutation("org_1", "release", "rel_v1", CDCOpInsert, "alice@fpl.test", map[string]any{"version": "v1", "healthy": true}, t0)
	e2 := stream.AppendMutation("org_1", "release", "rel_v2", CDCOpInsert, "alice@fpl.test", map[string]any{"version": "v2", "healthy": true}, t0.Add(time.Second))
	_ = stream.AppendMutation("org_1", "release", "rel_v1", CDCOpDelete, "bob@fpl.test", nil, t0.Add(2*time.Second))

	if got := <-subCh; got.Seq != e1.Seq {
		t.Fatalf("expected live fan-out seq %d, got %d", e1.Seq, got.Seq)
	}

	ok, count := stream.VerifyIntegrity()
	if !ok || count != 3 {
		t.Fatalf("expected verified hash chain of 3 events, got ok=%v count=%d", ok, count)
	}

	cp := stream.AdvanceCheckpoint("org_1", "warehouse-sink", e1.Seq)
	if cp.LagEvents != 2 {
		t.Fatalf("expected 2 lag events after acking seq 1, got %+v", cp)
	}

	// Point-in-time replay at seq 2 (before rel_v1 was deleted at seq 3) MUST have 2 active releases!
	repAt2 := stream.ReplayStateAt("org_1", "release", e2.Seq, nil)
	if repAt2.ActiveEntityCount != 2 || !repAt2.ChainVerified {
		t.Fatalf("expected 2 active entities at seq 2, got %+v", repAt2)
	}

	// Replay at head (seq 3) MUST reflect deletion of rel_v1 -> 1 active release!
	repHead := stream.ReplayStateAt("org_1", "release", 0, nil)
	if repHead.ActiveEntityCount != 1 {
		t.Fatalf("expected 1 active entity at head seq 3, got %+v", repHead)
	}
}
