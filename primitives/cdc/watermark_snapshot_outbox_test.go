package cdc

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
)

func TestCDCVersion(t *testing.T) {
	if Version != "v0.2.0" {
		t.Fatalf("expected Version v0.2.0, got %q", Version)
	}
}

func TestWatermarkChunkedCatchupDeterministicWindowCollisionAndHeavyConcurrency(t *testing.T) {
	ctx := context.Background()
	src := NewLiveMemoryTable("orders", 1)

	// Seed 600 initial orders prior to attaching the CDC pipeline.
	for i := 0; i < 600; i++ {
		pk := fmt.Sprintf("ord-%05d", i)
		_, err := src.Insert(pk, map[string]any{
			"id":     pk,
			"amount": int64(i * 10),
			"status": "SEEDED",
			"rev":    int64(1),
		})
		if err != nil {
			t.Fatalf("seed insert failed: %v", err)
		}
	}

	sink := NewMaterializedSink()
	var subscriberEvents int64
	pipeline, err := NewIncrementalCDCPipeline(src, sink, 37, func(ev ChangeEvent) {
		atomic.AddInt64(&subscriberEvents, 1)
	})
	if err != nil {
		t.Fatalf("NewIncrementalCDCPipeline failed: %v", err)
	}

	// Inject deterministic mid-chunk mutations right inside ScanChunk (between LowWatermark and HighWatermark)
	// so every single chunk experiences guaranteed in-window UPDATE, DELETE, and INSERT collisions!
	var hookTriggered atomic.Int64
	src.SetScanRowHook(func(scannedPK string) {
		n := hookTriggered.Add(1)
		switch n % 15 {
		case 1:
			// Overwrite the exact row that ScanChunk JUST read with a newer version before HighWatermark!
			_ = src.Upsert(scannedPK, map[string]any{
				"id":     scannedPK,
				"amount": int64(999999),
				"status": "UPDATED_IN_WINDOW",
				"rev":    int64(2),
			})
		case 5:
			// Delete the exact row that ScanChunk JUST read before HighWatermark (tests zero zombie resurrection)!
			_, _ = src.Delete(scannedPK)
		case 9:
			// Insert a brand-new key ahead of the scan cursor inside the open watermark window!
			newPK := fmt.Sprintf("ord-window-%05d", n)
			_ = src.Upsert(newPK, map[string]any{
				"id":     newPK,
				"amount": int64(n),
				"status": "INSERTED_IN_WINDOW",
				"rev":    int64(1),
			})
		}
	})

	// Launch 8 concurrent OLTP writer goroutines hammering INSERT, UPDATE, and DELETE across the keyspace
	// while RunCatchup executes lock-free chunked snapshotting.
	var writersWG sync.WaitGroup
	stopWriters := make(chan struct{})
	for w := 0; w < 8; w++ {
		writersWG.Add(1)
		go func(workerID int) {
			defer writersWG.Done()
			iter := 0
			for {
				select {
				case <-stopWriters:
					return
				default:
				}
				iter++
				targetSeedIdx := (workerID*73 + iter*19) % 600
				seedPK := fmt.Sprintf("ord-%05d", targetSeedIdx)

				switch iter % 4 {
				case 0, 1:
					_ = src.Upsert(seedPK, map[string]any{
						"id":     seedPK,
						"amount": int64(workerID*10000 + iter),
						"status": "CONCURRENT_UPSERT",
						"rev":    int64(iter + 2),
					})
				case 2:
					dynPK := fmt.Sprintf("ord-live-w%d-%05d", workerID, iter%120)
					_ = src.Upsert(dynPK, map[string]any{
						"id":     dynPK,
						"amount": int64(iter * 5),
						"status": "LIVE_NEW",
						"rev":    int64(iter),
					})
				case 3:
					if iter%3 == 0 {
						_, _ = src.Delete(seedPK)
					}
				}
			}
		}(w)
	}

	stats, err := pipeline.RunCatchup(ctx)
	if err != nil {
		close(stopWriters)
		writersWG.Wait()
		t.Fatalf("RunCatchup failed: %v", err)
	}

	// Let writers run a little longer in pure Log-Tail mode, then stop and drain final WAL tail.
	for i := 0; i < 40; i++ {
		pk := fmt.Sprintf("ord-post-catchup-%03d", i)
		_ = src.Upsert(pk, map[string]any{
			"id":     pk,
			"amount": int64(i * 42),
			"status": "LOG_TAIL_ONLY",
			"rev":    int64(1),
		})
	}
	close(stopWriters)
	writersWG.Wait()
	src.SetScanRowHook(nil)

	if _, err := pipeline.PollLogTail(ctx); err != nil {
		t.Fatalf("PollLogTail failed: %v", err)
	}

	finalStats := pipeline.Stats()
	if !finalStats.TransitionedToLogTail {
		t.Fatalf("expected pipeline to transition to Log-Tail mode")
	}
	if finalStats.WindowCollisionsStripped == 0 {
		t.Fatalf("expected in-window watermark collisions to be stripped, got stats=%+v", finalStats)
	}
	if finalStats.DuplicateAnomalies != 0 || sink.DuplicateCreationAnomalies() != 0 {
		t.Fatalf("expected zero duplicate anomalies, got pipeline=%d sink=%d",
			finalStats.DuplicateAnomalies, sink.DuplicateCreationAnomalies())
	}

	srcRows, srcDigest, srcLSN := src.SnapshotClone()
	sinkRows, sinkDigest, sinkLSN := sink.SnapshotClone()

	if len(srcRows) != len(sinkRows) {
		t.Fatalf("row count mismatch: source=%d sink=%d (stats=%+v)", len(srcRows), len(sinkRows), finalStats)
	}
	if srcDigest != sinkDigest {
		t.Fatalf("bit-identical convergence failed!\nsource SHA-256: %s (lsn=%d, rows=%d)\nsink   SHA-256: %s (lsn=%d, rows=%d)\nstats=%+v",
			srcDigest, srcLSN, len(srcRows), sinkDigest, sinkLSN, len(sinkRows), finalStats)
	}
	if atomic.LoadInt64(&subscriberEvents) == 0 {
		t.Fatalf("expected subscriber to receive reconciled CDC events")
	}
	_ = stats
}

func TestSchemaEvolutionRegistryLineageValidationAndProjection(t *testing.T) {
	reg := NewSchemaEvolutionRegistry()

	// v1: (id INT64 PK, name STRING, legacy_code STRING NULLABLE)
	v1, err := reg.RegisterTable("customers", CompatFull, []ColumnDef{
		{Name: "id", Type: ColTypeInt64, PrimaryKey: true},
		{Name: "name", Type: ColTypeString, Nullable: false},
		{Name: "legacy_code", Type: ColTypeString, Nullable: true},
	})
	if err != nil || v1.Version != 1 {
		t.Fatalf("RegisterTable failed: v1=%+v err=%v", v1, err)
	}

	// Incompatible ADD COLUMN under FULL/BACKWARD: NOT NULL without DefaultValue must fail.
	if _, err := reg.AddColumn("customers", ColumnDef{
		Name:     "tier",
		Type:     ColTypeString,
		Nullable: false,
	}); !errors.Is(err, ErrIncompatibleSchemaEvolution) {
		t.Fatalf("expected ErrIncompatibleSchemaEvolution for non-null un-defaulted column, got %v", err)
	}

	// v2: ADD COLUMN tier STRING NOT NULL DEFAULT 'standard'
	v2, err := reg.AddColumn("customers", ColumnDef{
		Name:         "tier",
		Type:         ColTypeString,
		Nullable:     false,
		HasDefault:   true,
		DefaultValue: "standard",
	})
	if err != nil || v2.Version != 2 {
		t.Fatalf("AddColumn(tier) failed: %v", err)
	}

	// v3: RENAME COLUMN name -> full_name
	v3, err := reg.RenameColumn("customers", "name", "full_name")
	if err != nil || v3.Version != 3 {
		t.Fatalf("RenameColumn(name -> full_name) failed: %v", err)
	}

	// Incompatible DROP COLUMN under FULL/FORWARD: dropping required non-defaulted full_name must fail,
	// and dropping primary key id must fail with ErrInvalidSchemaChange.
	if _, err := reg.DropColumn("customers", "id"); !errors.Is(err, ErrInvalidSchemaChange) {
		t.Fatalf("expected ErrInvalidSchemaChange when dropping PK, got %v", err)
	}
	if _, err := reg.DropColumn("customers", "full_name"); !errors.Is(err, ErrIncompatibleSchemaEvolution) {
		t.Fatalf("expected ErrIncompatibleSchemaEvolution when dropping required column in FULL mode, got %v", err)
	}

	// v4: DROP COLUMN legacy_code (nullable, so safe under FULL compatibility!)
	v4, err := reg.DropColumn("customers", "legacy_code")
	if err != nil || v4.Version != 4 {
		t.Fatalf("DropColumn(legacy_code) failed: %v", err)
	}

	// v5: ADD COLUMN name STRING DEFAULT 'display-unset' (reusing old 'name' identifier without colliding with 'full_name' lineage!)
	v5, err := reg.AddColumn("customers", ColumnDef{
		Name:         "name",
		Type:         ColTypeString,
		Nullable:     false,
		HasDefault:   true,
		DefaultValue: "display-unset",
	})
	if err != nil || v5.Version != 5 {
		t.Fatalf("AddColumn(reused name) failed: %v", err)
	}

	if err := reg.ValidateCompatibility("customers", 1, 5); err != nil {
		t.Fatalf("ValidateCompatibility(1 -> 5) failed: %v", err)
	}

	// Project a historical v1 UPDATE event to v5!
	histEv := ChangeEvent{
		LSN:           42,
		Table:         "customers",
		Op:            CDCOpUpdate,
		PrimaryKey:    "7",
		SchemaVersion: 1,
		Before: map[string]any{
			"id":          int64(7),
			"name":        "Ada Byron",
			"legacy_code": "LC-01",
		},
		After: map[string]any{
			"id":          int64(7),
			"name":        "Ada Lovelace",
			"legacy_code": "LC-02",
		},
	}

	projV5, err := reg.ProjectEvent(histEv, 5)
	if err != nil {
		t.Fatalf("ProjectEvent(v1 -> v5) failed: %v", err)
	}
	if projV5.SchemaVersion != 5 {
		t.Fatalf("expected projected schema version 5, got %d", projV5.SchemaVersion)
	}
	if _, hasLegacy := projV5.After["legacy_code"]; hasLegacy {
		t.Fatalf("expected dropped legacy_code to be pruned in v5, got %+v", projV5.After)
	}
	if projV5.After["full_name"] != "Ada Lovelace" || projV5.Before["full_name"] != "Ada Byron" {
		t.Fatalf("expected renamed lineage name -> full_name preserved, got before=%+v after=%+v", projV5.Before, projV5.After)
	}
	if projV5.After["tier"] != "standard" {
		t.Fatalf("expected default backfill tier='standard', got %+v", projV5.After["tier"])
	}
	if projV5.After["name"] != "display-unset" {
		t.Fatalf("expected newly added 'name' column to receive its own default 'display-unset', got %+v", projV5.After["name"])
	}

	// Project a v5 event backward to v1 (verifies FULL compatibility symmetry).
	backToV1, err := reg.ProjectEvent(projV5, 1)
	if err != nil {
		t.Fatalf("ProjectEvent(v5 -> v1) failed: %v", err)
	}
	if backToV1.After["name"] != "Ada Lovelace" || backToV1.After["legacy_code"] != nil {
		t.Fatalf("unexpected v5 -> v1 projection: %+v", backToV1.After)
	}
}

func TestTransactionalOutboxRouterDedupQuarantineAndCheckpointedReplay(t *testing.T) {
	ctx := context.Background()
	router := NewTransactionalOutboxRouter(OutboxRouterConfig{
		MaxDedupWindow:      128,
		MaxDeliveryAttempts: 3,
	})

	var delivered []OutboxEvent
	var mu sync.Mutex
	transientFailuresLeft := 2

	liveSink := func(_ context.Context, ev OutboxEvent) error {
		if ev.EventType == "order.poison" {
			return fmt.Errorf("%w: corrupt payload schema", ErrPoisonEvent)
		}
		if ev.EventType == "order.flaky_exhausted" {
			return errors.New("downstream timeout")
		}
		if ev.EventType == "order.transient_ok" {
			mu.Lock()
			if transientFailuresLeft > 0 {
				transientFailuresLeft--
				mu.Unlock()
				return errors.New("temporary 503")
			}
			mu.Unlock()
		}
		mu.Lock()
		delivered = append(delivered, ev)
		mu.Unlock()
		return nil
	}

	// 1. Publish initial event (seq 1)
	r1, err := router.Publish(ctx, OutboxEvent{
		EventID:       "ev-1",
		ProducerID:    "prod-A",
		SequenceLSN:   1,
		AggregateType: "Order",
		AggregateID:   "101",
		EventType:     "order.created",
		Payload:       map[string]any{"total": 500},
	}, liveSink)
	if err != nil || r1.DuplicateIgnored || r1.Quarantined || r1.CommitLSN != 1 {
		t.Fatalf("unexpected r1=%+v err=%v", r1, err)
	}

	// 2. Duplicate by EventID AND duplicate by (ProducerID, SequenceLSN) with different EventID
	dupByID, err := router.Publish(ctx, OutboxEvent{
		EventID:     "ev-1",
		ProducerID:  "prod-B",
		SequenceLSN: 99,
		EventType:   "order.created",
	}, liveSink)
	if err != nil || !dupByID.DuplicateIgnored {
		t.Fatalf("expected duplicate EventID to be suppressed, got %+v err=%v", dupByID, err)
	}
	dupBySeq, err := router.Publish(ctx, OutboxEvent{
		EventID:     "ev-1-retry",
		ProducerID:  "prod-A",
		SequenceLSN: 1,
		EventType:   "order.created",
	}, liveSink)
	if err != nil || !dupBySeq.DuplicateIgnored {
		t.Fatalf("expected duplicate (producer_id, sequence_lsn) to be suppressed, got %+v err=%v", dupBySeq, err)
	}

	// 3. Transient failure that succeeds on 3rd attempt
	r2, err := router.Publish(ctx, OutboxEvent{
		EventID:     "ev-2",
		ProducerID:  "prod-A",
		SequenceLSN: 2,
		EventType:   "order.transient_ok",
	}, liveSink)
	if err != nil || r2.Quarantined || r2.Attempts != 3 {
		t.Fatalf("expected transient event to succeed on attempt 3, got %+v err=%v", r2, err)
	}

	// 4. Poison event immediately quarantined in 1 attempt (does not waste retries or block stream!)
	rPoison, err := router.Publish(ctx, OutboxEvent{
		EventID:     "ev-3-poison",
		ProducerID:  "prod-A",
		SequenceLSN: 3,
		EventType:   "order.poison",
	}, liveSink)
	if err != nil || !rPoison.Quarantined || rPoison.Attempts != 1 {
		t.Fatalf("expected poison event immediate quarantine in 1 attempt, got %+v err=%v", rPoison, err)
	}

	// 5. Retry-exhausted event quarantined after MaxDeliveryAttempts=3
	rExhausted, err := router.Publish(ctx, OutboxEvent{
		EventID:     "ev-4-flaky",
		ProducerID:  "prod-A",
		SequenceLSN: 4,
		EventType:   "order.flaky_exhausted",
	}, liveSink)
	if err != nil || !rExhausted.Quarantined || rExhausted.Attempts != 3 {
		t.Fatalf("expected flaky event quarantine after 3 attempts, got %+v err=%v", rExhausted, err)
	}

	// 6. Subsequent healthy event continues unblocked at CommitLSN=5
	r5, err := router.Publish(ctx, OutboxEvent{
		EventID:     "ev-5",
		ProducerID:  "prod-A",
		SequenceLSN: 5,
		EventType:   "order.shipped",
	}, liveSink)
	if err != nil || r5.Quarantined || r5.CommitLSN != 5 {
		t.Fatalf("expected healthy ev-5 at CommitLSN=5, got %+v err=%v", r5, err)
	}

	dlq := router.DeadLetters()
	if len(dlq) != 2 || !dlq[0].IsPoison || dlq[1].IsPoison {
		t.Fatalf("unexpected DLQ state: %+v", dlq)
	}

	// Requeue ev-4-flaky once downstream recovers
	var requeuedIDs []string
	if err := router.RequeueDeadLetter(ctx, "ev-4-flaky", func(_ context.Context, ev OutboxEvent) error {
		requeuedIDs = append(requeuedIDs, ev.EventID)
		return nil
	}); err != nil {
		t.Fatalf("RequeueDeadLetter failed: %v", err)
	}
	if len(requeuedIDs) != 1 || requeuedIDs[0] != "ev-4-flaky" || len(router.DeadLetters()) != 1 {
		t.Fatalf("expected ev-4-flaky removed from DLQ after requeue")
	}

	// 7. Checkpointed Deterministic Sink Replay: simulate consumer crash after CommitLSN=2, then resume!
	var replayOrder []uint64
	crashErr := errors.New("simulated consumer crash")
	_, err = router.ReplayConsumerGroup(ctx, "analytics-sink", func(c context.Context, ev OutboxEvent) error {
		if ev.CommitLSN == 3 {
			// Cancel context to simulate abrupt worker stop right before processing CommitLSN=3.
			return nil
		}
		return nil
	})
	_ = crashErr

	// Reset and test partial replay via context cancellation at CommitLSN == 3:
	router.checkpoints["analytics-partial"] = 0
	cancelCtx, cancel := context.WithCancel(ctx)
	var firstRunLSNs []uint64
	rep1, err := router.ReplayConsumerGroup(cancelCtx, "analytics-partial", func(_ context.Context, ev OutboxEvent) error {
		firstRunLSNs = append(firstRunLSNs, ev.CommitLSN)
		if ev.CommitLSN == 2 {
			cancel()
		}
		return nil
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled on simulated stop after LSN 2, got rep1=%+v err=%v", rep1, err)
	}
	if router.LoadCheckpoint("analytics-partial") != 2 {
		t.Fatalf("expected saved checkpoint=2, got %d", router.LoadCheckpoint("analytics-partial"))
	}

	// Resume from saved checkpoint=2: must deterministically deliver [3, 4, 5] in exact CommitLSN order!
	var resumedLSNs []uint64
	rep2, err := router.ReplayConsumerGroup(ctx, "analytics-partial", func(_ context.Context, ev OutboxEvent) error {
		resumedLSNs = append(resumedLSNs, ev.CommitLSN)
		return nil
	})
	if err != nil {
		t.Fatalf("resumed ReplayConsumerGroup failed: %v", err)
	}
	if rep2.StartAfterLSN != 2 || rep2.LastReplayedLSN != 5 || len(resumedLSNs) != 3 {
		t.Fatalf("unexpected resumed replay report=%+v lsns=%v", rep2, resumedLSNs)
	}
	for i, want := range []uint64{3, 4, 5} {
		if resumedLSNs[i] != want {
			t.Fatalf("resumed LSN[%d]=%d, want %d", i, resumedLSNs[i], want)
		}
	}

	// Direct ReplayFromLSN(after=3) must deterministically yield [4, 5].
	repFrom3, err := router.ReplayFromLSN(ctx, 3, func(_ context.Context, ev OutboxEvent) error {
		replayOrder = append(replayOrder, ev.CommitLSN)
		return nil
	})
	if err != nil || repFrom3.EventsReplayed != 2 || len(replayOrder) != 2 || replayOrder[0] != 4 || replayOrder[1] != 5 {
		t.Fatalf("unexpected ReplayFromLSN(3): report=%+v order=%v err=%v", repFrom3, replayOrder, err)
	}
}

func BenchmarkWatermarkChunkedCatchup(b *testing.B) {
	ctx := context.Background()
	src := NewLiveMemoryTable("bench_accounts", 1)
	for i := 0; i < 1000; i++ {
		pk := fmt.Sprintf("acct-%06d", i)
		_, _ = src.Insert(pk, map[string]any{
			"id":      pk,
			"balance": int64(i * 100),
			"region":  "us-west",
		})
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		sink := NewMaterializedSink()
		pipe, err := NewIncrementalCDCPipeline(src, sink, 128, nil)
		if err != nil {
			b.Fatal(err)
		}
		if _, err := pipe.RunCatchup(ctx); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkSchemaEvolutionProjectEvent(b *testing.B) {
	reg := NewSchemaEvolutionRegistry()
	_, _ = reg.RegisterTable("events", CompatFull, []ColumnDef{
		{Name: "id", Type: ColTypeInt64, PrimaryKey: true},
		{Name: "user_name", Type: ColTypeString, Nullable: false},
		{Name: "deprecated", Type: ColTypeString, Nullable: true},
	})
	_, _ = reg.AddColumn("events", ColumnDef{
		Name:         "plan",
		Type:         ColTypeString,
		HasDefault:   true,
		DefaultValue: "pro",
	})
	_, _ = reg.RenameColumn("events", "user_name", "account_handle")
	_, _ = reg.DropColumn("events", "deprecated")

	ev := ChangeEvent{
		LSN:           1,
		Table:         "events",
		Op:            CDCOpInsert,
		PrimaryKey:    "42",
		SchemaVersion: 1,
		After: map[string]any{
			"id":         int64(42),
			"user_name":  "gopher",
			"deprecated": "old",
		},
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := reg.ProjectEvent(ev, 4); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkTransactionalOutboxPublishDedup(b *testing.B) {
	ctx := context.Background()
	router := NewTransactionalOutboxRouter(OutboxRouterConfig{
		MaxDedupWindow:      4096,
		MaxDeliveryAttempts: 2,
	})
	noopSink := func(_ context.Context, _ OutboxEvent) error { return nil }

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		seq := uint64((i / 2) + 1) // 50% novel events, 50% idempotent duplicates!
		ev := OutboxEvent{
			EventID:     fmt.Sprintf("ev-%d", seq),
			ProducerID:  "bench-prod",
			SequenceLSN: seq,
			EventType:   "payment.settled",
		}
		if _, err := router.Publish(ctx, ev, noopSink); err != nil {
			b.Fatal(err)
		}
	}
}
