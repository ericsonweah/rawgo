package reconcile_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/reconcile"
)

func FuzzKeyParserAndOperationID(f *testing.F) {
	f.Add("prod/database/orders-primary", "inc-1", "rev-1", "create")
	f.Add("database/orders", "inc-2", "rev-9", "update")
	f.Add("simple-key", "", "", "")
	f.Add("invalid/too/many/parts", "x", "y", "z")
	f.Add("bad\x00key", "inc", "rev", "step!=#")

	f.Fuzz(func(t *testing.T, rawKey, inc, rev, step string) {
		k, err := reconcile.ParseKey(rawKey)
		if err == nil {
			if vErr := k.Valid(); vErr != nil {
				t.Fatalf("ParseKey succeeded for %q but Valid() failed: %v", rawKey, vErr)
			}
			roundTrip, rtErr := reconcile.ParseKey(k.String())
			if rtErr != nil || roundTrip != k {
				t.Fatalf("round-trip ParseKey(%q) = %+v (%v), want %+v", k.String(), roundTrip, rtErr, k)
			}
			id1 := reconcile.DeriveOperationID(k, inc, rev, step)
			id2 := reconcile.DeriveOperationID(k, inc, rev, step)
			if id1 != id2 || len(id1) < 16 {
				t.Fatalf("non-deterministic or invalid OperationID: %q vs %q", id1, id2)
			}
		}
	})
}

func FuzzFileEffectLedgerRecovery(f *testing.F) {
	f.Add([]byte(`{"v":1,"seq":1,"op":"record","crc":0}` + "\n"))
	f.Add([]byte(`{"v":1,"seq":1,"op":"partial`))
	f.Add([]byte("\n\n"))

	f.Fuzz(func(t *testing.T, raw []byte) {
		dir := t.TempDir()
		p := filepath.Join(dir, "fuzz.wal")
		if err := os.WriteFile(p, raw, 0o600); err != nil {
			t.Fatal(err)
		}
		ledger, err := reconcile.OpenFileEffectLedger(reconcile.FileEffectLedgerOptions{
			Path: p,
		})
		if err == nil {
			_, _ = ledger.Recover(context.Background())
			_ = ledger.Close()
		}
	})
}

func BenchmarkTriggerIngestionHotKeyCoalescing(b *testing.B) {
	ctx := context.Background()
	blockCh := make(chan struct{})
	startedCh := make(chan struct{})
	key := reconcile.NewKey("prod", "service", "hot-api")

	eng, err := reconcile.NewEngine(reconcile.Config{
		Name:       "bench-hot-key",
		MaxWorkers: 1,
		Handler: func(_ context.Context, _ *reconcile.Attempt) (reconcile.Result, error) {
			select {
			case <-startedCh:
			default:
				close(startedCh)
			}
			<-blockCh
			return reconcile.Converged("v1"), nil
		},
	})
	if err != nil {
		b.Fatal(err)
	}
	if err := eng.Start(ctx); err != nil {
		b.Fatal(err)
	}
	_, _ = eng.Trigger(ctx, key)
	<-startedCh

	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			_, _ = eng.Trigger(ctx, key, reconcile.WithReason("hot_trigger"), reconcile.WithTriggerDesiredRevision("rev-1"))
		}
	})
	b.StopTimer()
	close(blockCh)
	_, _ = eng.Shutdown(ctx)
}

func BenchmarkTriggerIngestionDistinctKeys(b *testing.B) {
	ctx := context.Background()
	const keyCount = 4096
	keys := make([]reconcile.Key, keyCount)
	for i := 0; i < keyCount; i++ {
		keys[i] = reconcile.NewKey("prod", "node", fmt.Sprintf("node-%04d", i))
	}

	eng, err := reconcile.NewEngine(reconcile.Config{
		Name:            "bench-distinct-ingestion",
		MaxWorkers:      1,
		MaxTrackedKeys:  keyCount,
		MaxPendingQueue: keyCount,
		Handler: func(_ context.Context, _ *reconcile.Attempt) (reconcile.Result, error) {
			return reconcile.Converged("v1"), nil
		},
	})
	if err != nil {
		b.Fatal(err)
	}
	// Do not start workers so we measure pure coordinator admission + coalescing across 4096 keys
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = eng.Trigger(ctx, keys[i&(keyCount-1)], reconcile.WithTriggerDesiredRevision("rev-1"))
	}
	b.StopTimer()
	_, _ = eng.Shutdown(ctx)
}

func BenchmarkReconcileConvergenceSingleKey(b *testing.B) {
	ctx := context.Background()
	key := reconcile.NewKey("prod", "cache", "redis-main")

	eng, err := reconcile.NewEngine(reconcile.Config{
		Name:               "bench-single-key",
		MaxWorkers:         1,
		MinAttemptInterval: 0,
		Handler: func(_ context.Context, a *reconcile.Attempt) (reconcile.Result, error) {
			return reconcile.Converged(a.KnownDesiredRevision), nil
		},
	})
	if err != nil {
		b.Fatal(err)
	}
	if err := eng.Start(ctx); err != nil {
		b.Fatal(err)
	}
	defer eng.Shutdown(ctx)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := eng.ReconcileSync(ctx, key, reconcile.WithTriggerDesiredRevision("rev-1")); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkReconcileConvergenceMultiWorker1000Keys(b *testing.B) {
	ctx := context.Background()
	const keyCount = 1024
	keys := make([]reconcile.Key, keyCount)
	for i := 0; i < keyCount; i++ {
		keys[i] = reconcile.NewKey("prod", "tenant", fmt.Sprintf("tenant-%04d", i))
	}

	eng, err := reconcile.NewEngine(reconcile.Config{
		Name:               "bench-multi-worker",
		MaxWorkers:         8,
		MaxTrackedKeys:     keyCount * 2,
		MaxPendingQueue:    keyCount * 2,
		MinAttemptInterval: 0,
		Handler: func(_ context.Context, _ *reconcile.Attempt) (reconcile.Result, error) {
			return reconcile.Converged("v1"), nil
		},
	})
	if err != nil {
		b.Fatal(err)
	}
	if err := eng.Start(ctx); err != nil {
		b.Fatal(err)
	}
	defer eng.Shutdown(ctx)

	var idx atomic.Uint64
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			k := keys[idx.Add(1)&(keyCount-1)]
			if _, err := eng.ReconcileSync(ctx, k); err != nil {
				b.Fatal(err)
			}
		}
	})
}

func BenchmarkReconcileHighCardinalityChurnWithEviction(b *testing.B) {
	ctx := context.Background()
	eng, err := reconcile.NewEngine(reconcile.Config{
		Name:               "bench-churn-eviction",
		MaxWorkers:         4,
		MaxTrackedKeys:     256,
		MaxIdleKeys:        128,
		MaxPendingQueue:    512,
		MinAttemptInterval: 0,
		OverloadPolicy:     reconcile.OverloadEvictIdle,
		Handler: func(_ context.Context, _ *reconcile.Attempt) (reconcile.Result, error) {
			return reconcile.Converged("v1"), nil
		},
	})
	if err != nil {
		b.Fatal(err)
	}
	if err := eng.Start(ctx); err != nil {
		b.Fatal(err)
	}
	defer eng.Shutdown(ctx)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		k := reconcile.SimpleKey(fmt.Sprintf("churn-%d", i))
		if _, err := eng.ReconcileSync(ctx, k); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkReconcileWithDurableFileEffectLedger(b *testing.B) {
	ctx := context.Background()
	dir := b.TempDir()
	ledger, err := reconcile.OpenFileEffectLedger(reconcile.FileEffectLedgerOptions{
		Path:                filepath.Join(dir, "bench.wal"),
		CompactionThreshold: 512,
	})
	if err != nil {
		b.Fatal(err)
	}
	key := reconcile.NewKey("prod", "payment-route", "primary")

	eng, err := reconcile.NewEngine(reconcile.Config{
		Name:               "bench-durable-ledger",
		MaxWorkers:         1,
		MinAttemptInterval: 0,
		EffectLedger:       ledger,
		Handler: func(_ context.Context, attempt *reconcile.Attempt) (reconcile.Result, error) {
			guard, err := attempt.BeginEffect(reconcile.EffectIntent{
				OperationID: fmt.Sprintf("op-%d", attempt.AttemptID),
				Step:        "sync-route",
			})
			if err != nil {
				return reconcile.Result{}, err
			}
			if err := guard.Commit("route-ok", nil); err != nil {
				return reconcile.Result{}, err
			}
			return reconcile.Converged("v1"), nil
		},
	})
	if err != nil {
		b.Fatal(err)
	}
	if err := eng.Start(ctx); err != nil {
		b.Fatal(err)
	}
	defer eng.Shutdown(ctx)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := eng.ReconcileSync(ctx, key); err != nil {
			b.Fatal(err)
		}
	}
}
