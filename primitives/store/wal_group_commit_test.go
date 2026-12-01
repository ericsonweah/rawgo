package store

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestBinaryWALFormatMixedLegacyAndTruncatedTailRecovery(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	ctx := context.Background()

	if err := db.WithTx(ctx, func(tx *Tx) error {
		if err := tx.CreateTable(TableSchema{
			Name: "accounts",
			Columns: []ColumnDef{
				{Name: "code", Required: true, Unique: true},
				{Name: "balance", Index: true},
			},
		}); err != nil {
			return err
		}
		_, err := tx.Insert("accounts", Record{
			"id":      "acc-1",
			"code":    "A1",
			"balance": int64(1000),
		})
		return err
	}); err != nil {
		t.Fatalf("tx1: %v", err)
	}

	// Verify WAL uses the compact "RGSW" binary framing before compaction.
	walBytes, err := os.ReadFile(filepath.Join(dir, "store.wal"))
	if err != nil {
		t.Fatalf("read store.wal: %v", err)
	}
	if !bytes.HasPrefix(walBytes, binaryWALMagic[:]) {
		t.Fatalf("expected binary WAL prefix %q, got %x", binaryWALMagic, walBytes[:min(8, len(walBytes))])
	}

	if err := db.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// Append a valid legacy JSON WAL frame followed by a truncated binary WAL tail.
	legacyTbl := &tableData{
		Schema: TableSchema{
			Name: "accounts",
			Columns: []ColumnDef{
				{Name: "code", Required: true, Unique: true},
				{Name: "balance", Index: true},
			},
		},
		Records: map[string]Record{
			"acc-1": {"id": "acc-1", "code": "A1", "balance": int64(1000)},
			"acc-2": {"id": "acc-2", "code": "A2", "balance": int64(2500)},
		},
	}
	changed := map[string]*tableData{"accounts": legacyTbl}
	sum, err := computeFrameChecksum(2, changed)
	if err != nil {
		t.Fatalf("computeFrameChecksum: %v", err)
	}
	legacyJSON, err := json.Marshal(walFrame{
		TxID:        2,
		CommittedAt: time.Now().UTC(),
		Tables:      changed,
		Checksum:    sum,
	})
	if err != nil {
		t.Fatalf("marshal legacy: %v", err)
	}
	wf, err := os.OpenFile(filepath.Join(dir, "store.wal"), os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatalf("open wal append: %v", err)
	}
	_, _ = wf.Write(append(legacyJSON, '\n'))
	// Append partial/corrupt binary "RGSW" frame simulating power loss mid-write.
	_, _ = wf.Write([]byte{'R', 'G', 'S', 'W', 1, 0, 50, 0, 0, 0, 0xde, 0xad, 0xbe, 0xef, 1, 2, 3})
	_ = wf.Close()

	db2, err := Open(dir)
	if err != nil {
		t.Fatalf("reopen mixed WAL: %v", err)
	}
	defer db2.Close()

	if err := db2.WithReadTx(ctx, func(tx *Tx) error {
		r1, err := tx.Get("accounts", "acc-1")
		if err != nil {
			return fmt.Errorf("get acc-1: %w", err)
		}
		r2, err := tx.Get("accounts", "acc-2")
		if err != nil {
			return fmt.Errorf("get acc-2: %w", err)
		}
		if r1.String("code") != "A1" || r2.String("code") != "A2" {
			return fmt.Errorf("unexpected records: %+v %+v", r1, r2)
		}
		return nil
	}); err != nil {
		t.Fatalf("verify recovered records: %v", err)
	}
}

func TestStoreConcurrentGroupCommitDurabilityAndBatching(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	ctx := context.Background()

	if err := db.WithTx(ctx, func(tx *Tx) error {
		return tx.CreateTable(TableSchema{
			Name: "ledger",
			Columns: []ColumnDef{
				{Name: "worker", Required: true, Index: true},
				{Name: "seq", Required: true},
			},
		})
	}); err != nil {
		t.Fatalf("create table: %v", err)
	}

	const (
		numWorkers    = 32
		txsPerWorker  = 20
		totalExpected = numWorkers * txsPerWorker
	)

	var wg sync.WaitGroup
	var errCount atomic.Int64
	startGate := make(chan struct{})
	for w := 0; w < numWorkers; w++ {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()
			<-startGate
			for s := 0; s < txsPerWorker; s++ {
				id := fmt.Sprintf("w%02d-s%03d", workerID, s)
				if err := db.WithTx(ctx, func(tx *Tx) error {
					_, err := tx.Insert("ledger", Record{
						"id":     id,
						"worker": fmt.Sprintf("w-%02d", workerID),
						"seq":    int64(s),
					})
					return err
				}); err != nil {
					errCount.Add(1)
				}
			}
		}(w)
	}
	close(startGate)
	wg.Wait()

	if errCount.Load() != 0 {
		t.Fatalf("expected 0 commit errors, got %d", errCount.Load())
	}

	stats := db.GroupCommitStats()
	if stats.TotalCommits < totalExpected {
		t.Fatalf("expected >= %d commits, got %+v", totalExpected, stats)
	}
	if stats.TotalSyncBatches >= stats.TotalCommits {
		t.Fatalf("expected group commit batching (TotalSyncBatches < TotalCommits), got %+v", stats)
	}
	if stats.MaxBatchSize < 2 {
		t.Fatalf("expected MaxBatchSize >= 2 under 32-worker contention, got %+v", stats)
	}
	t.Logf("store group commit stats: commits=%d batches=%d maxBatch=%d avgBatch=%.2f walBytes=%d",
		stats.TotalCommits, stats.TotalSyncBatches, stats.MaxBatchSize,
		float64(stats.TotalCommits)/float64(stats.TotalSyncBatches), stats.TotalWALBytes)

	if err := db.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// Reopen and verify every single committed record survived disk recovery.
	reopened, err := Open(dir)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer reopened.Close()

	if err := reopened.WithReadTx(ctx, func(tx *Tx) error {
		cnt, err := tx.Count("ledger", nil)
		if err != nil {
			return err
		}
		if cnt != totalExpected {
			return fmt.Errorf("expected %d rows after recovery, got %d", totalExpected, cnt)
		}
		return nil
	}); err != nil {
		t.Fatalf("post-recovery verification: %v", err)
	}
}

func BenchmarkStoreSequentialDurableTx(b *testing.B) {
	ctx := context.Background()
	db, err := Open(b.TempDir())
	if err != nil {
		b.Fatalf("Open: %v", err)
	}
	defer db.Close()
	if err := db.WithTx(ctx, func(tx *Tx) error {
		return tx.CreateTable(TableSchema{Name: "events"})
	}); err != nil {
		b.Fatalf("CreateTable: %v", err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		id := fmt.Sprintf("ev-%d", i)
		if err := db.WithTx(ctx, func(tx *Tx) error {
			_, err := tx.Insert("events", Record{"id": id, "v": int64(i)})
			return err
		}); err != nil {
			b.Fatal(err)
		}
	}
	b.StopTimer()
}

func BenchmarkStoreConcurrentGroupCommitTx(b *testing.B) {
	ctx := context.Background()
	db, err := Open(b.TempDir())
	if err != nil {
		b.Fatalf("Open: %v", err)
	}
	defer db.Close()
	if err := db.WithTx(ctx, func(tx *Tx) error {
		return tx.CreateTable(TableSchema{Name: "events"})
	}); err != nil {
		b.Fatalf("CreateTable: %v", err)
	}

	var seq atomic.Int64
	b.SetParallelism(8)
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			n := seq.Add(1)
			id := fmt.Sprintf("ev-%d", n)
			if err := db.WithTx(ctx, func(tx *Tx) error {
				_, err := tx.Insert("events", Record{"id": id, "v": n})
				return err
			}); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.StopTimer()
	st := db.GroupCommitStats()
	if st.TotalSyncBatches > 0 {
		b.ReportMetric(float64(st.TotalCommits)/float64(st.TotalSyncBatches), "tx/sync")
	}
}

func TestConcurrentSQLReadAfterWALRecoveryDeterministicPaginationAnd64BitIDs(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()

	db, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	const baseSnowflake int64 = (1 << 54) + 100
	if err := db.WithTx(ctx, func(tx *Tx) error {
		if err := tx.CreateTable(TableSchema{
			Name: "orders",
			Columns: []ColumnDef{
				{Name: "status", Index: true},
				{Name: "seq", Required: true},
			},
		}); err != nil {
			return err
		}
		for i := 0; i < 40; i++ {
			id := fmt.Sprintf("ord-%03d", i)
			if _, err := tx.Insert("orders", Record{
				"id":     id,
				"status": "paid",
				"seq":    baseSnowflake + int64(i),
			}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatalf("seed orders: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	reopened, err := Open(dir)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer reopened.Close()

	sqlDB := reopened.OpenSQL()
	defer sqlDB.Close()

	// 1. Concurrent indexed SQL reads + WithReadTx FindByIndex immediately after WAL recovery must never race.
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for iter := 0; iter < 15; iter++ {
				rows, qErr := sqlDB.QueryContext(ctx, `SELECT id, seq AS order_seq FROM orders WHERE status = $1 ORDER BY order_seq DESC LIMIT 5`, "paid")
				if qErr != nil {
					t.Errorf("QueryContext: %v", qErr)
					return
				}
				var prev int64 = baseSnowflake + 1000
				count := 0
				for rows.Next() {
					var id string
					var seq int64
					if sErr := rows.Scan(&id, &seq); sErr != nil {
						t.Errorf("Scan: %v", sErr)
						break
					}
					if seq >= prev {
						t.Errorf("expected strictly descending 64-bit seq (>2^53), got %d after %d", seq, prev)
					}
					prev = seq
					count++
				}
				_ = rows.Close()
				if count != 5 {
					t.Errorf("expected 5 rows, got %d", count)
				}
				_ = reopened.WithReadTx(ctx, func(tx *Tx) error {
					recs, fErr := tx.FindByIndex("orders", "status", "paid")
					if fErr != nil || len(recs) != 40 {
						t.Errorf("FindByIndex: len=%d err=%v", len(recs), fErr)
					}
					return nil
				})
			}
		}()
	}
	wg.Wait()

	// 2. Deterministic pagination across pages both without ORDER BY and with tied ORDER BY column values.
	for _, query := range []string{
		`SELECT id FROM orders WHERE status = $1 LIMIT 10 OFFSET $2`,
		`SELECT id FROM orders WHERE status = $1 ORDER BY status ASC LIMIT 10 OFFSET $2`,
	} {
		seen := make(map[string]bool, 40)
		var allIDs []string
		for page := 0; page < 4; page++ {
			rows, qErr := sqlDB.QueryContext(ctx, query, "paid", page*10)
			if qErr != nil {
				t.Fatalf("pagination query %q page %d: %v", query, page, qErr)
			}
			for rows.Next() {
				var id string
				if err := rows.Scan(&id); err != nil {
					t.Fatalf("Scan: %v", err)
				}
				if seen[id] {
					t.Fatalf("duplicate row %q across pages for %q", id, query)
				}
				seen[id] = true
				allIDs = append(allIDs, id)
			}
			_ = rows.Close()
		}
		if len(allIDs) != 40 {
			t.Fatalf("expected 40 distinct paginated rows for %q, got %d", query, len(allIDs))
		}
		for i := 1; i < len(allIDs); i++ {
			if allIDs[i-1] >= allIDs[i] {
				t.Fatalf("expected deterministic id ASC order across pages, got %q before %q", allIDs[i-1], allIDs[i])
			}
		}
	}
}
