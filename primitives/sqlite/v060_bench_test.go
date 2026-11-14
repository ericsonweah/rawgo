package sqlite

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

func setupV060CoveringBenchEngine(b *testing.B, withCoveringCols bool) *Engine {
	b.Helper()
	ctx := context.Background()
	dbPath := filepath.Join(b.TempDir(), "v060_cov_bench.db")
	eng, err := OpenEngine(dbPath)
	if err != nil {
		b.Fatalf("OpenEngine: %v", err)
	}
	b.Cleanup(func() { _ = eng.Close() })

	idxSQL := `CREATE INDEX idx_events_tenant_ts ON bench_events(tenant_id, created_at);`
	if withCoveringCols {
		idxSQL = `CREATE INDEX idx_events_tenant_ts_cov ON bench_events(tenant_id, created_at, latency_ms);`
	}

	if _, err := eng.Exec(ctx, `
		PRAGMA journal_mode = WAL;
		CREATE TABLE bench_events (
			id INTEGER PRIMARY KEY,
			tenant_id INTEGER NOT NULL,
			created_at INTEGER NOT NULL,
			latency_ms INTEGER NOT NULL,
			payload_1kb TEXT NOT NULL
		);
	`+idxSQL); err != nil {
		b.Fatalf("DDL failed: %v", err)
	}

	blob1KB := strings.Repeat("P", 1024)
	if _, err := eng.Exec(ctx, `BEGIN;`); err != nil {
		b.Fatalf("BEGIN: %v", err)
	}
	for i := 1; i <= 1000; i++ {
		tenant := (i % 5) + 1
		if _, err := eng.Exec(ctx,
			`INSERT INTO bench_events VALUES (?, ?, ?, ?, ?)`,
			i, tenant, i*10, (i%50)+5, blob1KB,
		); err != nil {
			b.Fatalf("seed %d: %v", i, err)
		}
	}
	if _, err := eng.Exec(ctx, `COMMIT;`); err != nil {
		b.Fatalf("COMMIT: %v", err)
	}
	return eng
}

// BenchmarkV060NonCoveringIndexScan measures a range scan over 200 matching rows where
// latency_ms is NOT in the secondary index, requiring 200 Table B-Tree lookups across 1 KB rows.
func BenchmarkV060NonCoveringIndexScan(b *testing.B) {
	ctx := context.Background()
	eng := setupV060CoveringBenchEngine(b, false)
	const q = `SELECT id, created_at, latency_ms FROM bench_events WHERE tenant_id = 3 AND created_at >= 0`

	qr, err := eng.Query(ctx, q)
	if err != nil || len(qr.Rows) != 200 {
		b.Fatalf("warmup rows=%d err=%v, want 200", len(qr.Rows), err)
	}
	if eng.TableLookupsLastQuery() == 0 {
		b.Fatalf("expected non-covering index scan to perform Table B-Tree lookups")
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, err := eng.Query(ctx, q)
		if err != nil || len(res.Rows) != 200 {
			b.Fatalf("Query failed: %v", err)
		}
	}
}

// BenchmarkV060CoveringIndexOnlyScan measures the identical 200-row query when covered by
// idx_events_tenant_ts_cov (USING COVERING INDEX), performing 0 Table B-Tree lookups.
func BenchmarkV060CoveringIndexOnlyScan(b *testing.B) {
	ctx := context.Background()
	eng := setupV060CoveringBenchEngine(b, true)
	const q = `SELECT id, created_at, latency_ms FROM bench_events WHERE tenant_id = 3 AND created_at >= 0`

	qr, err := eng.Query(ctx, q)
	if err != nil || len(qr.Rows) != 200 {
		b.Fatalf("warmup rows=%d err=%v, want 200", len(qr.Rows), err)
	}
	if got := eng.TableLookupsLastQuery(); got != 0 {
		b.Fatalf("expected 0 Table B-Tree lookups for covering scan, got %d", got)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, err := eng.Query(ctx, q)
		if err != nil || len(res.Rows) != 200 {
			b.Fatalf("Query failed: %v", err)
		}
	}
}

func runV060BatchIndexInsertBench(b *testing.B, partial bool) {
	b.Helper()
	ctx := context.Background()
	eng, err := OpenEngine(":memory:")
	if err != nil {
		b.Fatalf("OpenEngine: %v", err)
	}
	b.Cleanup(func() { _ = eng.Close() })

	idxDDL := `
		CREATE INDEX idx_tx_status_code ON tx_log(status, ref_code);
		CREATE INDEX idx_tx_amount ON tx_log(amount_cents);
	`
	if partial {
		idxDDL = `
			CREATE INDEX idx_tx_status_code ON tx_log(status, ref_code) WHERE status = 'flagged';
			CREATE INDEX idx_tx_amount ON tx_log(amount_cents) WHERE status = 'flagged';
		`
	}
	if _, err := eng.Exec(ctx, `
		CREATE TABLE tx_log (
			id INTEGER PRIMARY KEY,
			status TEXT NOT NULL,
			ref_code TEXT NOT NULL,
			amount_cents INTEGER NOT NULL
		);
	`+idxDDL); err != nil {
		b.Fatalf("DDL failed: %v", err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for iter := 0; iter < b.N; iter++ {
		if _, err := eng.Exec(ctx, `BEGIN;`); err != nil {
			b.Fatalf("BEGIN: %v", err)
		}
		base := iter * 200
		for j := 1; j <= 200; j++ {
			status := "normal"
			if j%20 == 0 {
				// Exactly 5% of inserted rows match WHERE status = 'flagged'.
				status = "flagged"
			}
			if _, err := eng.Exec(ctx,
				`INSERT INTO tx_log VALUES (?, ?, 'REF-BENCH-CODE', ?)`,
				base+j, status, j*100,
			); err != nil {
				b.Fatalf("INSERT: %v", err)
			}
		}
		if _, err := eng.Exec(ctx, `ROLLBACK;`); err != nil {
			b.Fatalf("ROLLBACK: %v", err)
		}
	}
}

// BenchmarkV060FullIndexInsert measures 200-row batch inserts maintaining 2 full secondary indexes.
func BenchmarkV060FullIndexInsert(b *testing.B) {
	runV060BatchIndexInsertBench(b, false)
}

// BenchmarkV060PartialIndexSparseInsert measures the identical 200-row batch inserts when both
// secondary indexes are partial (`WHERE status = 'flagged'`, matched by 5% of rows).
func BenchmarkV060PartialIndexSparseInsert(b *testing.B) {
	runV060BatchIndexInsertBench(b, true)
}
