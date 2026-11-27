package eventsource

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
)

func TestSnapshotEventStoreCASDeltaReplayTemporalAndUpcasterImmutability(t *testing.T) {
	// 1. Build composable multi-hop UpcasterChain: v1 -> v2 -> v3
	chainV1ToV2 := NewUpcasterChain()
	if err := chainV1ToV2.Register("WalletDeposited", 1, 2, func(p map[string]any) (map[string]any, error) {
		// v1 had {"cents": 1000} -> v2 renames to {"delta_balance": 1000, "currency": "USD"}
		p["delta_balance"] = p["cents"]
		delete(p, "cents")
		p["currency"] = "USD"
		return p, nil
	}); err != nil {
		t.Fatalf("Register v1->v2 failed: %v", err)
	}

	chainV2ToV3 := NewUpcasterChain()
	if err := chainV2ToV3.Register("WalletDeposited", 2, 3, func(p map[string]any) (map[string]any, error) {
		// v2 -> v3 adds {"settlement_tier": "INSTANT"}
		p["settlement_tier"] = "INSTANT"
		return p, nil
	}); err != nil {
		t.Fatalf("Register v2->v3 failed: %v", err)
	}

	upcasters, err := chainV1ToV2.Compose(chainV2ToV3)
	if err != nil {
		t.Fatalf("Compose failed: %v", err)
	}

	// 2. Configure SnapshotEventStore with automatic SnapshotInterval = 10
	store := NewSnapshotEventStore(SnapshotEventStoreConfig{
		SnapshotInterval: 10,
		Upcasters:        upcasters,
	})

	t0 := time.Date(2026, 11, 16, 12, 0, 0, 0, time.UTC)

	// Append 23 historical & modern events with strict CAS optimistic concurrency
	for i := 0; i < 23; i++ {
		schemaVer := 1
		payload := map[string]any{"cents": 100.0}
		if i >= 15 {
			schemaVer = 3
			payload = map[string]any{"delta_balance": 100.0, "currency": "USD", "settlement_tier": "INSTANT"}
		}
		_, err := store.Append("wallet-77", i, DomainEvent{
			EventType:     "WalletDeposited",
			SchemaVersion: schemaVer,
			Payload:       payload,
			Timestamp:     t0.Add(time.Duration(i) * time.Minute),
		})
		if err != nil {
			t.Fatalf("Append at expectedVersion=%d failed: %v", i, err)
		}
	}

	// Stale expectedVersion MUST fail with ErrConcurrencyConflict!
	if _, err := store.Append("wallet-77", 20, DomainEvent{
		EventType: "WalletDeposited", SchemaVersion: 3, Payload: map[string]any{"delta_balance": 50.0},
	}); !errors.Is(err, ErrConcurrencyConflict) {
		t.Fatalf("expected ErrConcurrencyConflict on stale expectedVersion=20 (current=23), got %v", err)
	}

	// 3. Verify O(Delta) LoadAggregateFromSnapshot vs full O(N) ReplayAggregateFromGenesis!
	fromSnap, err := store.LoadAggregateFromSnapshot("wallet-77")
	if err != nil {
		t.Fatalf("LoadAggregateFromSnapshot failed: %v", err)
	}
	if fromSnap.SnapshotVersion != 20 || fromSnap.DeltaEventsReplayed != 3 || fromSnap.Version != 23 {
		t.Fatalf("expected SnapshotVersion=20 and DeltaEventsReplayed=3, got %+v", fromSnap)
	}

	fromGenesis, err := store.ReplayAggregateFromGenesis("wallet-77")
	if err != nil {
		t.Fatalf("ReplayAggregateFromGenesis failed: %v", err)
	}
	if fromGenesis.SnapshotVersion != 0 || fromGenesis.DeltaEventsReplayed != 23 {
		t.Fatalf("expected full 23-event genesis replay, got %+v", fromGenesis)
	}
	if fmt.Sprintf("%v", fromSnap.State) != fmt.Sprintf("%v", fromGenesis.State) {
		t.Fatalf("snapshot load state diverged from genesis replay:\nsnap=%+v\ngenesis=%+v", fromSnap.State, fromGenesis.State)
	}
	if fromSnap.State["balance"] != 2300.0 || fromSnap.State["settlement_tier"] != "INSTANT" {
		t.Fatalf("unexpected aggregate balance/tier: %+v", fromSnap.State)
	}

	// 4. Point-in-Time Temporal Replay (by Version and by Timestamp)
	atV12, err := store.ReplayAggregateAtVersion("wallet-77", 12)
	if err != nil {
		t.Fatalf("ReplayAggregateAtVersion(12) failed: %v", err)
	}
	if atV12.SnapshotVersion != 10 || atV12.DeltaEventsReplayed != 2 || atV12.State["balance"] != 1200.0 {
		t.Fatalf("unexpected ReplayAggregateAtVersion(12): %+v", atV12)
	}

	// Timestamp at t0 + 4m30s includes events 0..4 (versions 1..5 -> balance 500.0)
	atTime, err := store.ReplayAggregateAtTimestamp("wallet-77", t0.Add(4*time.Minute+30*time.Second))
	if err != nil {
		t.Fatalf("ReplayAggregateAtTimestamp failed: %v", err)
	}
	if atTime.Version != 5 || atTime.State["balance"] != 500.0 {
		t.Fatalf("expected Version=5 balance=500.0 at t0+4m30s, got %+v", atTime)
	}

	// 5. Verify immutable append-only log: ReadRawStream still holds unmutated v1 {"cents": 100} while ReadStream returns v3!
	rawEvents, err := store.ReadRawStream("wallet-77")
	if err != nil {
		t.Fatalf("ReadRawStream failed: %v", err)
	}
	if rawEvents[0].SchemaVersion != 1 || rawEvents[0].Payload["cents"] != 100.0 {
		t.Fatalf("append-only log was mutated! got raw[0]=%+v", rawEvents[0])
	}
	if _, leaked := rawEvents[0].Payload["settlement_tier"]; leaked {
		t.Fatalf("upcasted field leaked into raw stored event: %+v", rawEvents[0])
	}

	upcastedEvents, err := store.ReadStream("wallet-77")
	if err != nil {
		t.Fatalf("ReadStream failed: %v", err)
	}
	if upcastedEvents[0].SchemaVersion != 3 || upcastedEvents[0].Payload["delta_balance"] != 100.0 || upcastedEvents[0].Payload["settlement_tier"] != "INSTANT" {
		t.Fatalf("expected ReadStream event[0] upgraded to v3, got %+v", upcastedEvents[0])
	}
}

func TestProjectionRunnerExactOnceCrashRecoveryAndTailingSubscription(t *testing.T) {
	store := NewSnapshotEventStore(SnapshotEventStoreConfig{})
	durableCheckpoints := NewMemoryCheckpointStore()

	for i := 0; i < 5; i++ {
		_, err := store.Append("order-stream", i, DomainEvent{
			EventType: "ItemAdded",
			Payload:   map[string]any{"qty": 2},
		})
		if err != nil {
			t.Fatalf("Append failed: %v", err)
		}
	}

	// Read-model state protected by mutex for tailing test.
	var rmMu sync.Mutex
	totalQty := 0
	appliedSeqs := make([]int64, 0, 10)

	// 1. Simulate a mid-batch crash on GlobalSeq == 3 during initial ProjectionRunner #1!
	crashOnceOnSeq3 := true
	runner1 := NewProjectionRunner(store, durableCheckpoints)
	_ = runner1.Register("inventory_read_model", func(_ context.Context, ev DomainEvent) error {
		if ev.GlobalSeq == 3 && crashOnceOnSeq3 {
			crashOnceOnSeq3 = false
			return errors.New("simulated process crash before GlobalSeq=3 commit")
		}
		rmMu.Lock()
		if q, ok := ev.Payload["qty"].(int); ok {
			totalQty += q
		}
		appliedSeqs = append(appliedSeqs, ev.GlobalSeq)
		rmMu.Unlock()
		return nil
	})

	appliedBeforeCrash, err := runner1.CatchUp(context.Background())
	if err == nil || appliedBeforeCrash != 2 {
		t.Fatalf("expected crash on GlobalSeq=3 after applying 2 events, got applied=%d err=%v", appliedBeforeCrash, err)
	}
	if runner1.Checkpoint("inventory_read_model") != 2 {
		t.Fatalf("expected checkpoint=2 before crash, got %d", runner1.Checkpoint("inventory_read_model"))
	}

	// 2. Spin up restarted ProjectionRunner #2 sharing durableCheckpoints, AND also test duplicate ApplyBatch redelivery!
	runner2 := NewProjectionRunner(store, durableCheckpoints)
	notifyTailCh := make(chan int64, 16)
	_ = runner2.Register("inventory_read_model", func(_ context.Context, ev DomainEvent) error {
		rmMu.Lock()
		if q, ok := ev.Payload["qty"].(int); ok {
			totalQty += q
		}
		appliedSeqs = append(appliedSeqs, ev.GlobalSeq)
		rmMu.Unlock()
		select {
		case notifyTailCh <- ev.GlobalSeq:
		default:
		}
		return nil
	}, func() {
		rmMu.Lock()
		totalQty = 0
		appliedSeqs = nil
		rmMu.Unlock()
	})

	// Replay overlapping batch [GlobalSeq 1..5] via ApplyBatch + CatchUp: GlobalSeq 1 & 2 MUST be deduplicated!
	allFive, _ := store.ReadGlobalFrom(0, 10)
	newlyApplied, err := runner2.ApplyBatch(context.Background(), "inventory_read_model", allFive)
	if err != nil || newlyApplied != 3 {
		t.Fatalf("expected exactly 3 remaining events (3,4,5) applied after crash recovery, got %d (err=%v)", newlyApplied, err)
	}
	// Re-running CatchUp and ApplyBatch again must apply 0 duplicate events!
	dupN, err := runner2.ApplyBatch(context.Background(), "inventory_read_model", allFive)
	if err != nil || dupN != 0 {
		t.Fatalf("expected 0 duplicate events on replay, got %d (err=%v)", dupN, err)
	}

	rmMu.Lock()
	if totalQty != 10 || len(appliedSeqs) != 5 {
		t.Fatalf("exact-once violation: expected totalQty=10 across 5 unique events, got qty=%d seqs=%v", totalQty, appliedSeqs)
	}
	rmMu.Unlock()

	// Drain notifyTailCh from catch-up before starting live tailing test.
	for len(notifyTailCh) > 0 {
		<-notifyTailCh
	}

	// 3. Test event-driven live tailing subscription (RunTailing).
	tailCtx, cancelTail := context.WithCancel(context.Background())
	tailDone := make(chan error, 1)
	go func() {
		tailDone <- runner2.RunTailing(tailCtx)
	}()

	// Append GlobalSeq 6 & 7 while tailing is active.
	_, err = store.Append("order-stream", 5,
		DomainEvent{EventType: "ItemAdded", Payload: map[string]any{"qty": 3}},
		DomainEvent{EventType: "ItemAdded", Payload: map[string]any{"qty": 4}},
	)
	if err != nil {
		t.Fatalf("live Append failed: %v", err)
	}

	for wantSeq := int64(6); wantSeq <= 7; wantSeq++ {
		select {
		case gotSeq := <-notifyTailCh:
			if gotSeq != wantSeq {
				t.Fatalf("tailing received seq %d, want %d", gotSeq, wantSeq)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for live tailed GlobalSeq %d", wantSeq)
		}
	}

	cancelTail()
	if err := <-tailDone; !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled on clean tailing shutdown, got %v", err)
	}

	rmMu.Lock()
	defer rmMu.Unlock()
	if totalQty != 17 || runner2.Checkpoint("inventory_read_model") != 7 {
		t.Fatalf("expected final totalQty=17 and checkpoint=7, got qty=%d cp=%d", totalQty, runner2.Checkpoint("inventory_read_model"))
	}
}

func BenchmarkSnapshotEventStoreAndCQRS(b *testing.B) {
	up := NewUpcasterChain()
	_ = up.RegisterFunc("AccountCredited", 1, 2, func(p map[string]any) map[string]any {
		p["delta_balance"] = p["amt"]
		delete(p, "amt")
		return p
	})
	store := NewSnapshotEventStore(SnapshotEventStoreConfig{
		SnapshotInterval: 100,
		Upcasters:        up,
	})
	for i := 0; i < 505; i++ {
		_, _ = store.Append("bench-acct", i, DomainEvent{
			EventType:     "AccountCredited",
			SchemaVersion: 1,
			Payload:       map[string]any{"amt": 10.0},
		})
	}

	b.Run("LoadAggregateFromSnapshot_5DeltaOf505", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if _, err := store.LoadAggregateFromSnapshot("bench-acct"); err != nil {
				b.Fatal(err)
			}
		}
	})

	b.Run("ReplayAggregateFromGenesis_Full505", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if _, err := store.ReplayAggregateFromGenesis("bench-acct"); err != nil {
				b.Fatal(err)
			}
		}
	})
}
