package sqlite

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

func setupV050AnalyzeBenchEngine(b *testing.B, runAnalyze bool) (*Engine, func()) {
	b.Helper()
	ctx := context.Background()
	dir := b.TempDir()
	dbPath := filepath.Join(dir, "bench_v050.db")

	eng, err := OpenEngine(dbPath)
	if err != nil {
		b.Fatalf("OpenEngine: %v", err)
	}

	if _, err := eng.Exec(ctx, `
		PRAGMA journal_mode = WAL;
		CREATE TABLE orders (
			id INTEGER PRIMARY KEY,
			status TEXT NOT NULL,
			customer_id TEXT NOT NULL,
			payload TEXT NOT NULL,
			amount INTEGER NOT NULL
		);
		-- Low-selectivity index declared FIRST (500 rows per value)
		CREATE INDEX idx_status_low ON orders(status);
		-- High-selectivity index declared SECOND (1 row per value)
		CREATE INDEX idx_customer_high ON orders(customer_id);
		BEGIN;
	`); err != nil {
		b.Fatalf("setup schema: %v", err)
	}

	padding := strings.Repeat("x", 96)
	for i := 1; i <= 1000; i++ {
		status := "closed"
		if i <= 500 {
			status = "open"
		}
		if _, err := eng.Exec(ctx, `INSERT INTO orders VALUES (?, ?, ?, ?, ?)`,
			i, status, fmt.Sprintf("cust_%d", i), padding, i*10); err != nil {
			b.Fatalf("insert %d: %v", i, err)
		}
	}
	if _, err := eng.Exec(ctx, `COMMIT;`); err != nil {
		b.Fatalf("commit: %v", err)
	}

	if runAnalyze {
		if _, err := eng.Exec(ctx, `ANALYZE;`); err != nil {
			b.Fatalf("ANALYZE: %v", err)
		}
	}

	return eng, func() { _ = eng.Close() }
}

func BenchmarkV050QueryBeforeAnalyze(b *testing.B) {
	eng, cleanup := setupV050AnalyzeBenchEngine(b, false)
	defer cleanup()
	ctx := context.Background()

	const q = `SELECT id, amount FROM orders WHERE status = 'open' AND customer_id = 'cust_42'`
	eqp, err := eng.Query(ctx, "EXPLAIN QUERY PLAN "+q)
	if err != nil || len(eqp.Rows) != 1 || !strings.Contains(eqp.Rows[0][3].Text(), "idx_status_low") {
		b.Fatalf("expected idx_status_low before ANALYZE, got: %+v (%v)", eqp, err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, err := eng.Query(ctx, q)
		if err != nil || len(res.Rows) != 1 || res.Rows[0][0].Int64() != 42 {
			b.Fatalf("Query failed: %+v (%v)", res, err)
		}
	}
}

func BenchmarkV050QueryAfterAnalyze(b *testing.B) {
	eng, cleanup := setupV050AnalyzeBenchEngine(b, true)
	defer cleanup()
	ctx := context.Background()

	const q = `SELECT id, amount FROM orders WHERE status = 'open' AND customer_id = 'cust_42'`
	eqp, err := eng.Query(ctx, "EXPLAIN QUERY PLAN "+q)
	if err != nil || len(eqp.Rows) != 1 || !strings.Contains(eqp.Rows[0][3].Text(), "idx_customer_high") {
		b.Fatalf("expected idx_customer_high after ANALYZE, got: %+v (%v)", eqp, err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, err := eng.Query(ctx, q)
		if err != nil || len(res.Rows) != 1 || res.Rows[0][0].Int64() != 42 {
			b.Fatalf("Query failed: %+v (%v)", res, err)
		}
	}
}
