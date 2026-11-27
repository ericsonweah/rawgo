package sqlite

import (
	"context"
	"fmt"
	"testing"
)

func seedExprBenchTable(b *testing.B, createIndex bool) *Engine {
	b.Helper()
	ctx := context.Background()
	eng, err := OpenEngine(":memory:")
	if err != nil {
		b.Fatalf("OpenEngine: %v", err)
	}
	if _, err := eng.Exec(ctx, `
		CREATE TABLE customers (
			id INTEGER PRIMARY KEY,
			email TEXT NOT NULL,
			tier_json TEXT NOT NULL,
			spend INT NOT NULL
		) STRICT;
		BEGIN;
	`); err != nil {
		b.Fatalf("DDL: %v", err)
	}
	for i := 1; i <= 5000; i++ {
		if _, err := eng.Exec(ctx,
			`INSERT INTO customers VALUES (?, ?, ?, ?)`,
			i,
			fmt.Sprintf("User.%05d@Corp-Domain.Example.COM", i),
			fmt.Sprintf(`{"tier":"t%d","region":"us-east"}`, i%10),
			i*15,
		); err != nil {
			b.Fatalf("seed %d: %v", i, err)
		}
	}
	if createIndex {
		if _, err := eng.Exec(ctx, `CREATE UNIQUE INDEX idx_customers_email_lower ON customers(LOWER(email));`); err != nil {
			b.Fatalf("CREATE INDEX: %v", err)
		}
	}
	if _, err := eng.Exec(ctx, `COMMIT;`); err != nil {
		b.Fatalf("COMMIT: %v", err)
	}
	return eng
}

// BenchmarkFullScanExprFilter_5000Rows measures BEFORE expression-index pushdown:
// evaluating WHERE LOWER(email) = ? across all 5,000 rows via a full table scan.
func BenchmarkFullScanExprFilter_5000Rows(b *testing.B) {
	ctx := context.Background()
	eng := seedExprBenchTable(b, false)
	defer eng.Close()

	target := "user.04242@corp-domain.example.com"
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, err := eng.Query(ctx, `SELECT id, LOWER(email) FROM customers WHERE LOWER(email) = ?`, target)
		if err != nil || len(res.Rows) != 1 || res.Rows[0][0].Int64() != 4242 {
			b.Fatalf("query failed: (%v, %v)", res, err)
		}
	}
}

// BenchmarkExpressionIndexSeek_5000Rows measures AFTER expression-index pushdown:
// O(log N) covering B-Tree seek on idx_customers_email_lower with 0 table lookups.
func BenchmarkExpressionIndexSeek_5000Rows(b *testing.B) {
	ctx := context.Background()
	eng := seedExprBenchTable(b, true)
	defer eng.Close()

	target := "user.04242@corp-domain.example.com"
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, err := eng.Query(ctx, `SELECT id, LOWER(email) FROM customers WHERE LOWER(email) = ?`, target)
		if err != nil || len(res.Rows) != 1 || res.Rows[0][0].Int64() != 4242 {
			b.Fatalf("query failed: (%v, %v)", res, err)
		}
	}
}

// BenchmarkStrictTableInsertAndPercentile measures STRICT table batch inserts
// followed by ordered-set PERCENTILE_CONT / PERCENTILE_DISC / MEDIAN aggregation.
func BenchmarkStrictTableInsertAndPercentile(b *testing.B) {
	ctx := context.Background()
	eng, err := OpenEngine(":memory:")
	if err != nil {
		b.Fatalf("OpenEngine: %v", err)
	}
	defer eng.Close()

	if _, err := eng.Exec(ctx, `
		CREATE TABLE telemetry (
			id INTEGER PRIMARY KEY,
			svc TEXT NOT NULL,
			latency_ms REAL NOT NULL,
			code INT NOT NULL,
			tag ANY
		) STRICT;
	`); err != nil {
		b.Fatalf("DDL: %v", err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := eng.Exec(ctx, `DELETE FROM telemetry; BEGIN;`); err != nil {
			b.Fatalf("reset: %v", err)
		}
		for r := 1; r <= 200; r++ {
			svc := "api"
			if r%2 == 0 {
				svc = "worker"
			}
			if _, err := eng.Exec(ctx, `INSERT INTO telemetry VALUES (?, ?, ?, ?, ?)`,
				r, svc, float64((r*37)%500)+0.5, 200, r); err != nil {
				b.Fatalf("insert %d: %v", r, err)
			}
		}
		if _, err := eng.Exec(ctx, `COMMIT;`); err != nil {
			b.Fatalf("commit: %v", err)
		}
		res, err := eng.Query(ctx, `
			SELECT
				svc,
				MEDIAN(latency_ms),
				PERCENTILE_CONT(0.95) WITHIN GROUP (ORDER BY latency_ms),
				PERCENTILE_DISC(0.99) WITHIN GROUP (ORDER BY latency_ms)
			FROM telemetry
			GROUP BY svc
			ORDER BY svc
		`)
		if err != nil || len(res.Rows) != 2 {
			b.Fatalf("percentile query: (%v, %v)", res, err)
		}
	}
}
