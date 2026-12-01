package sqlite

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

func setupV070JoinBenchEngine(b *testing.B) *Engine {
	b.Helper()
	ctx := context.Background()
	dbPath := filepath.Join(b.TempDir(), "v070_join_bench.db")
	eng, err := OpenEngine(dbPath)
	if err != nil {
		b.Fatalf("OpenEngine: %v", err)
	}
	b.Cleanup(func() { _ = eng.Close() })

	if _, err := eng.Exec(ctx, `
		PRAGMA journal_mode = WAL;

		CREATE TABLE customers (
			id INTEGER PRIMARY KEY,
			handle TEXT NOT NULL,
			tier TEXT NOT NULL
		);
		CREATE UNIQUE INDEX idx_customers_handle ON customers(handle);

		CREATE TABLE orders (
			id INTEGER PRIMARY KEY,
			customer_id INTEGER NOT NULL,
			total_cents INTEGER NOT NULL
		);
		CREATE INDEX idx_orders_customer ON orders(customer_id);

		CREATE TABLE events (
			id INTEGER PRIMARY KEY,
			order_id INTEGER NOT NULL,
			kind TEXT NOT NULL,
			payload TEXT NOT NULL
		);
		CREATE INDEX idx_events_order ON events(order_id);

		BEGIN;
	`); err != nil {
		b.Fatalf("DDL failed: %v", err)
	}

	payload := strings.Repeat("E", 128)
	for c := 1; c <= 250; c++ {
		tier := "standard"
		if c%25 == 0 {
			tier = "enterprise"
		}
		if _, err := eng.Exec(ctx,
			`INSERT INTO customers VALUES (?, ?, ?)`,
			c, fmt.Sprintf("acct_%03d", c), tier,
		); err != nil {
			b.Fatalf("seed customer %d: %v", c, err)
		}
	}
	for o := 1; o <= 500; o++ {
		custID := ((o - 1) / 2) + 1
		if _, err := eng.Exec(ctx,
			`INSERT INTO orders VALUES (?, ?, ?)`,
			o, custID, o*150,
		); err != nil {
			b.Fatalf("seed order %d: %v", o, err)
		}
	}
	for e := 1; e <= 2000; e++ {
		ordID := ((e - 1) / 4) + 1
		if _, err := eng.Exec(ctx,
			`INSERT INTO events VALUES (?, ?, ?, ?)`,
			e, ordID, fmt.Sprintf("evt_%d", e%4), payload,
		); err != nil {
			b.Fatalf("seed event %d: %v", e, err)
		}
	}

	if _, err := eng.Exec(ctx, `COMMIT; ANALYZE;`); err != nil {
		b.Fatalf("COMMIT/ANALYZE: %v", err)
	}
	return eng
}

// BenchmarkV070CostBasedJoinReordering measures a 3-table INNER JOIN written lexically from
// largest table (events: 2,000 rows) to smallest filtered table (customers: 1 matching row).
// Cost-based DP join reordering flips execution to [customers -> orders -> events] using indexed
// nested-loop probes (~10 B-Tree table lookups instead of ~6,000).
func BenchmarkV070CostBasedJoinReordering(b *testing.B) {
	ctx := context.Background()
	eng := setupV070JoinBenchEngine(b)
	const q = `
		SELECT e.id, e.kind, o.total_cents, c.tier
		FROM events e
		INNER JOIN orders o ON o.id = e.order_id
		INNER JOIN customers c ON c.id = o.customer_id
		WHERE c.handle = 'acct_042'
	`

	qr, err := eng.Query(ctx, q)
	if err != nil || len(qr.Rows) != 8 {
		b.Fatalf("warmup rows=%d err=%v, want 8", len(qr.Rows), err)
	}
	if lookups := eng.TableLookupsLastQuery(); lookups == 0 || lookups > 15 {
		b.Fatalf("expected <= 15 table lookups with cost-based join reordering, got %d", lookups)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, err := eng.Query(ctx, q)
		if err != nil || len(res.Rows) != 8 {
			b.Fatalf("Query failed: %v", err)
		}
	}
}

// BenchmarkV070PinnedCrossJoinBaseline measures the identical 3-table result set when explicit
// CROSS JOIN pins the naive lexical join order [events -> orders -> customers].
func BenchmarkV070PinnedCrossJoinBaseline(b *testing.B) {
	ctx := context.Background()
	eng := setupV070JoinBenchEngine(b)
	const q = `
		SELECT e.id, e.kind, o.total_cents, c.tier
		FROM events e
		CROSS JOIN orders o ON o.id = e.order_id
		CROSS JOIN customers c ON c.id = o.customer_id
		WHERE c.handle = 'acct_042'
	`

	qr, err := eng.Query(ctx, q)
	if err != nil || len(qr.Rows) != 8 {
		b.Fatalf("warmup rows=%d err=%v, want 8", len(qr.Rows), err)
	}
	if lookups := eng.TableLookupsLastQuery(); lookups < 4000 {
		b.Fatalf("expected >= 4000 table lookups on pinned lexical CROSS JOIN baseline, got %d", lookups)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, err := eng.Query(ctx, q)
		if err != nil || len(res.Rows) != 8 {
			b.Fatalf("Query failed: %v", err)
		}
	}
}

// BenchmarkV070GroupsWindowFrame measures SQL:2003 GROUPS BETWEEN 1 PRECEDING AND 1 FOLLOWING
// EXCLUDE TIES over 240 rows partitioned into 6 partitions x 8 peer groups x 5 duplicate-key peers.
func BenchmarkV070GroupsWindowFrame(b *testing.B) {
	ctx := context.Background()
	eng, err := OpenEngine(":memory:")
	if err != nil {
		b.Fatalf("OpenEngine: %v", err)
	}
	b.Cleanup(func() { _ = eng.Close() })

	if _, err := eng.Exec(ctx, `
		CREATE TABLE peer_metrics (
			id INTEGER PRIMARY KEY,
			part_key INTEGER NOT NULL,
			band INTEGER NOT NULL,
			val INTEGER NOT NULL
		);
		BEGIN;
	`); err != nil {
		b.Fatalf("DDL: %v", err)
	}

	id := 1
	for part := 1; part <= 6; part++ {
		for band := 1; band <= 8; band++ {
			for dup := 1; dup <= 5; dup++ {
				if _, err := eng.Exec(ctx,
					`INSERT INTO peer_metrics VALUES (?, ?, ?, ?)`,
					id, part, band*10, (band*100)+dup,
				); err != nil {
					b.Fatalf("seed %d: %v", id, err)
				}
				id++
			}
		}
	}
	if _, err := eng.Exec(ctx, `COMMIT;`); err != nil {
		b.Fatalf("COMMIT: %v", err)
	}

	const q = `
		SELECT id,
		       SUM(val) OVER (
		           PARTITION BY part_key
		           ORDER BY band ASC
		           GROUPS BETWEEN 1 PRECEDING AND 1 FOLLOWING EXCLUDE TIES
		       )
		FROM peer_metrics
	`

	qr, err := eng.Query(ctx, q)
	if err != nil || len(qr.Rows) != 240 {
		b.Fatalf("warmup rows=%d err=%v, want 240", len(qr.Rows), err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, err := eng.Query(ctx, q)
		if err != nil || len(res.Rows) != 240 {
			b.Fatalf("Query failed: %v", err)
		}
	}
}
