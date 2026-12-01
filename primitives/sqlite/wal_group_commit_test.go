package sqlite

import (
	"context"
	"fmt"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
)

func TestSQLiteWALGroupCommitConcurrentDurabilityAndIntegrity(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "group_commit.db")
	ctx := context.Background()

	eng, err := OpenEngine(dbPath)
	if err != nil {
		t.Fatalf("OpenEngine: %v", err)
	}
	if _, err := eng.Exec(ctx, "PRAGMA journal_mode=WAL"); err != nil {
		t.Fatalf("PRAGMA journal_mode=WAL: %v", err)
	}
	if _, err := eng.Exec(ctx, "CREATE TABLE items (id INTEGER PRIMARY KEY, worker INTEGER, val TEXT)"); err != nil {
		t.Fatalf("CREATE TABLE: %v", err)
	}

	const (
		numWorkers   = 32
		txsPerWorker = 15
		totalRows    = numWorkers * txsPerWorker
	)

	var wg sync.WaitGroup
	var errCount atomic.Int64
	startGate := make(chan struct{})
	for w := 0; w < numWorkers; w++ {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()
			<-startGate
			for i := 0; i < txsPerWorker; i++ {
				id := workerID*1000 + i + 1
				if _, err := eng.Exec(ctx, "INSERT INTO items (id, worker, val) VALUES (?, ?, ?)",
					id, workerID, fmt.Sprintf("w%d-%d", workerID, i)); err != nil {
					errCount.Add(1)
				}
			}
		}(w)
	}
	close(startGate)
	wg.Wait()

	if errCount.Load() != 0 {
		t.Fatalf("expected 0 concurrent WAL commit errors, got %d", errCount.Load())
	}

	stats := eng.WALGroupCommitStats()
	if stats.TotalCommits < totalRows {
		t.Fatalf("expected >= %d WAL commits, got %+v", totalRows, stats)
	}
	if stats.TotalSyncBatches >= stats.TotalCommits {
		t.Fatalf("expected SQLite WAL group-sync batching (TotalSyncBatches < TotalCommits), got %+v", stats)
	}
	if stats.MaxBatchSize < 2 {
		t.Fatalf("expected MaxBatchSize >= 2 under 32-worker WAL contention, got %+v", stats)
	}
	t.Logf("sqlite WAL group commit stats: commits=%d syncBatches=%d maxBatch=%d avgBatch=%.2f",
		stats.TotalCommits, stats.TotalSyncBatches, stats.MaxBatchSize,
		float64(stats.TotalCommits)/float64(stats.TotalSyncBatches))

	chk, err := eng.IntegrityCheck()
	if err != nil || len(chk) != 1 || chk[0] != "ok" {
		t.Fatalf("IntegrityCheck failed: %v (err=%v)", chk, err)
	}
	if err := eng.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// Reopen and verify every single committed row survived WAL replay.
	reopened, err := OpenEngine(dbPath)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer reopened.Close()

	qr, err := reopened.Query(ctx, "SELECT COUNT(*) FROM items")
	if err != nil {
		t.Fatalf("count query: %v", err)
	}
	gotCount := qr.Rows[0][0].Int64()
	if gotCount != totalRows {
		t.Fatalf("expected %d rows after WAL recovery, got %d", totalRows, gotCount)
	}
	chk2, err := reopened.IntegrityCheck()
	if err != nil || len(chk2) != 1 || chk2[0] != "ok" {
		t.Fatalf("reopened IntegrityCheck failed: %v (err=%v)", chk2, err)
	}
}

func BenchmarkSQLiteWALSequentialCommits(b *testing.B) {
	ctx := context.Background()
	dbPath := filepath.Join(b.TempDir(), "seq_wal.db")
	eng, err := OpenEngine(dbPath)
	if err != nil {
		b.Fatalf("OpenEngine: %v", err)
	}
	defer eng.Close()
	if _, err := eng.Exec(ctx, "PRAGMA journal_mode=WAL"); err != nil {
		b.Fatalf("WAL: %v", err)
	}
	if _, err := eng.Exec(ctx, "CREATE TABLE bench_tx (id INTEGER PRIMARY KEY, v INTEGER)"); err != nil {
		b.Fatalf("CREATE TABLE: %v", err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := eng.Exec(ctx, "INSERT INTO bench_tx (id, v) VALUES (?, ?)", i+1, i); err != nil {
			b.Fatal(err)
		}
	}
	b.StopTimer()
}

func BenchmarkSQLiteWALConcurrentGroupCommits(b *testing.B) {
	ctx := context.Background()
	dbPath := filepath.Join(b.TempDir(), "conc_wal.db")
	eng, err := OpenEngine(dbPath)
	if err != nil {
		b.Fatalf("OpenEngine: %v", err)
	}
	defer eng.Close()
	if _, err := eng.Exec(ctx, "PRAGMA journal_mode=WAL"); err != nil {
		b.Fatalf("WAL: %v", err)
	}
	if _, err := eng.Exec(ctx, "CREATE TABLE bench_tx (id INTEGER PRIMARY KEY, v INTEGER)"); err != nil {
		b.Fatalf("CREATE TABLE: %v", err)
	}

	var seq atomic.Int64
	b.SetParallelism(8)
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			n := seq.Add(1)
			if _, err := eng.Exec(ctx, "INSERT INTO bench_tx (id, v) VALUES (?, ?)", n, n); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.StopTimer()
	st := eng.WALGroupCommitStats()
	if st.TotalSyncBatches > 0 {
		b.ReportMetric(float64(st.TotalCommits)/float64(st.TotalSyncBatches), "tx/sync")
	}
}
