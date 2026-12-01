package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"
)

const (
	benchSQLiteIndexedQuery   = `SELECT id, tenant_id, code, amount_cents FROM bench_orders WHERE tenant_id = ? AND status = ? ORDER BY code ASC LIMIT 20`
	benchSQLiteUnindexedQuery = `SELECT id, unindexed_tenant, code, amount_cents FROM bench_orders WHERE unindexed_tenant = ? AND unindexed_status = ? ORDER BY code ASC LIMIT 20`
)

func setupUpgrade6SQLiteBenchDB(b *testing.B) *sql.DB {
	b.Helper()
	ctx := context.Background()
	db, err := Open(":memory:")
	if err != nil {
		b.Fatalf("Open(:memory:): %v", err)
	}
	b.Cleanup(func() { _ = db.Close() })

	ddls := []string{
		`CREATE TABLE bench_orders (
			id INTEGER PRIMARY KEY,
			tenant_id TEXT NOT NULL,
			unindexed_tenant TEXT NOT NULL,
			code TEXT NOT NULL,
			status TEXT NOT NULL,
			unindexed_status TEXT NOT NULL,
			amount_cents INTEGER NOT NULL,
			note TEXT NOT NULL
		)`,
		`CREATE UNIQUE INDEX idx_bench_orders_code ON bench_orders(code)`,
		`CREATE INDEX idx_bench_orders_tenant_status_code ON bench_orders(tenant_id, status, code)`,
	}
	for _, ddl := range ddls {
		if _, err := db.ExecContext(ctx, ddl); err != nil {
			b.Fatalf("DDL failed: %v", err)
		}
	}

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		b.Fatalf("BeginTx: %v", err)
	}
	insStmt, err := tx.PrepareContext(ctx, `INSERT INTO bench_orders(id, tenant_id, unindexed_tenant, code, status, unindexed_status, amount_cents, note) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		_ = tx.Rollback()
		b.Fatalf("Prepare INSERT: %v", err)
	}
	for i := 0; i < 500; i++ {
		id := int64(i + 1)
		tenant := fmt.Sprintf("tenant-%02d", i%10)
		code := fmt.Sprintf("ORD-%04d", i+1)
		status := "archived"
		if (i/10)%2 == 0 {
			status = "open"
		}
		amount := int64((i + 1) * 125)
		note := fmt.Sprintf("Order ledger entry #%04d", i+1)
		if _, err := insStmt.ExecContext(ctx, id, tenant, tenant, code, status, status, amount, note); err != nil {
			_ = insStmt.Close()
			_ = tx.Rollback()
			b.Fatalf("seed row %d: %v", i, err)
		}
	}
	_ = insStmt.Close()
	if err := tx.Commit(); err != nil {
		b.Fatalf("Commit seed: %v", err)
	}

	// Verify EXPLAIN QUERY PLAN guarantees SEARCH USING INDEX vs SCAN before timing.
	checkPlan := func(q string, wantSubstr string) {
		rows, err := db.QueryContext(ctx, "EXPLAIN QUERY PLAN "+q, "tenant-03", "open")
		if err != nil {
			b.Fatalf("EXPLAIN QUERY PLAN failed: %v", err)
		}
		defer rows.Close()
		var details []string
		for rows.Next() {
			var id, parent, notused int64
			var detail string
			if err := rows.Scan(&id, &parent, &notused, &detail); err != nil {
				b.Fatalf("scan EXPLAIN row: %v", err)
			}
			details = append(details, detail)
		}
		joined := strings.Join(details, " | ")
		if !strings.Contains(joined, wantSubstr) {
			b.Fatalf("plan %q did not contain %q", joined, wantSubstr)
		}
	}
	checkPlan(benchSQLiteIndexedQuery, "SEARCH bench_orders USING INDEX idx_bench_orders_tenant_status_code")
	checkPlan(benchSQLiteUnindexedQuery, "SCAN bench_orders")

	return db
}

// BenchmarkSQLiteIndexedSearchPage20 measures ad-hoc parameterized database/sql QueryContext +
// 20-row projection scan backed by composite B-tree index SEARCH on the 500-row dataset.
func BenchmarkSQLiteIndexedSearchPage20(b *testing.B) {
	ctx := context.Background()
	db := setupUpgrade6SQLiteBenchDB(b)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rows, err := db.QueryContext(ctx, benchSQLiteIndexedQuery, "tenant-03", "open")
		if err != nil {
			b.Fatal(err)
		}
		count := 0
		for rows.Next() {
			var id, amount int64
			var tenant, code string
			if err := rows.Scan(&id, &tenant, &code, &amount); err != nil {
				_ = rows.Close()
				b.Fatal(err)
			}
			count++
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			b.Fatal(err)
		}
		_ = rows.Close()
		if count != 20 {
			b.Fatalf("expected 20 projected rows, got %d", count)
		}
	}
}

// BenchmarkSQLitePreparedIndexedSearchPage20 measures prepared *sql.Stmt QueryContext +
// 20-row database/sql Scan backed by composite B-tree index SEARCH on the 500-row dataset.
func BenchmarkSQLitePreparedIndexedSearchPage20(b *testing.B) {
	ctx := context.Background()
	db := setupUpgrade6SQLiteBenchDB(b)
	stmt, err := db.PrepareContext(ctx, benchSQLiteIndexedQuery)
	if err != nil {
		b.Fatal(err)
	}
	defer stmt.Close()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rows, err := stmt.QueryContext(ctx, "tenant-03", "open")
		if err != nil {
			b.Fatal(err)
		}
		count := 0
		for rows.Next() {
			var id, amount int64
			var tenant, code string
			if err := rows.Scan(&id, &tenant, &code, &amount); err != nil {
				_ = rows.Close()
				b.Fatal(err)
			}
			count++
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			b.Fatal(err)
		}
		_ = rows.Close()
		if count != 20 {
			b.Fatalf("expected 20 projected rows, got %d", count)
		}
	}
}

// BenchmarkSQLiteUnindexedScanPage20 measures ad-hoc parameterized database/sql QueryContext +
// 20-row Scan executing a full table SCAN + sort over the identical 500-row dataset.
func BenchmarkSQLiteUnindexedScanPage20(b *testing.B) {
	ctx := context.Background()
	db := setupUpgrade6SQLiteBenchDB(b)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rows, err := db.QueryContext(ctx, benchSQLiteUnindexedQuery, "tenant-03", "open")
		if err != nil {
			b.Fatal(err)
		}
		count := 0
		for rows.Next() {
			var id, amount int64
			var tenant, code string
			if err := rows.Scan(&id, &tenant, &code, &amount); err != nil {
				_ = rows.Close()
				b.Fatal(err)
			}
			count++
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			b.Fatal(err)
		}
		_ = rows.Close()
		if count != 20 {
			b.Fatalf("expected 20 projected rows, got %d", count)
		}
	}
}

// BenchmarkSQLitePreparedUnindexedScanPage20 measures prepared *sql.Stmt QueryContext +
// 20-row Scan executing a full table SCAN + sort over the identical 500-row dataset.
func BenchmarkSQLitePreparedUnindexedScanPage20(b *testing.B) {
	ctx := context.Background()
	db := setupUpgrade6SQLiteBenchDB(b)
	stmt, err := db.PrepareContext(ctx, benchSQLiteUnindexedQuery)
	if err != nil {
		b.Fatal(err)
	}
	defer stmt.Close()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rows, err := stmt.QueryContext(ctx, "tenant-03", "open")
		if err != nil {
			b.Fatal(err)
		}
		count := 0
		for rows.Next() {
			var id, amount int64
			var tenant, code string
			if err := rows.Scan(&id, &tenant, &code, &amount); err != nil {
				_ = rows.Close()
				b.Fatal(err)
			}
			count++
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			b.Fatal(err)
		}
		_ = rows.Close()
		if count != 20 {
			b.Fatalf("expected 20 projected rows, got %d", count)
		}
	}
}

// BenchmarkSQLiteEngineDirectIndexedPage20 measures direct *Engine.Query execution without
// database/sql driver reflection/scanning overhead on the matched 500-row dataset.
func BenchmarkSQLiteEngineDirectIndexedPage20(b *testing.B) {
	ctx := context.Background()
	eng, err := OpenEngine(":memory:")
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = eng.Close() })

	if _, err := eng.Exec(ctx, `
		CREATE TABLE bench_orders (
			id INTEGER PRIMARY KEY,
			tenant_id TEXT NOT NULL,
			code TEXT NOT NULL,
			status TEXT NOT NULL,
			amount_cents INTEGER NOT NULL,
			note TEXT NOT NULL
		);
		CREATE UNIQUE INDEX idx_bench_orders_code ON bench_orders(code);
		CREATE INDEX idx_bench_orders_tenant_status_code ON bench_orders(tenant_id, status, code);
	`); err != nil {
		b.Fatal(err)
	}

	for i := 0; i < 500; i++ {
		tenant := fmt.Sprintf("tenant-%02d", i%10)
		code := fmt.Sprintf("ORD-%04d", i+1)
		status := "archived"
		if (i/10)%2 == 0 {
			status = "open"
		}
		if _, err := eng.Exec(ctx,
			`INSERT INTO bench_orders(id, tenant_id, code, status, amount_cents, note) VALUES (?, ?, ?, ?, ?, ?)`,
			int64(i+1), tenant, code, status, int64((i+1)*125), fmt.Sprintf("Order ledger entry #%04d", i+1),
		); err != nil {
			b.Fatal(err)
		}
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		qr, err := eng.Query(ctx, benchSQLiteIndexedQuery, "tenant-03", "open")
		if err != nil {
			b.Fatal(err)
		}
		if len(qr.Rows) != 20 {
			b.Fatalf("expected 20 rows, got %d", len(qr.Rows))
		}
	}
}
