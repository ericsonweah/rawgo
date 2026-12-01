package sqlite

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

func setupV080SkewBenchEngine(b *testing.B, keepStat4 bool) *Engine {
	b.Helper()
	ctx := context.Background()
	dbPath := filepath.Join(b.TempDir(), "v080_skew_bench.db")
	eng, err := OpenEngine(dbPath)
	if err != nil {
		b.Fatalf("OpenEngine: %v", err)
	}
	b.Cleanup(func() { _ = eng.Close() })

	// 10,000 rows:
	//   - status has 60 distinct values: 9,941 rows 'ARCHIVED' + 59 single-row rare statuses ('RARE_01'..'RARE_59').
	//     In sqlite_stat1 alone, avgEq(idx_status) = ceil(10000/60) = 167!
	//   - region has 40 uniform buckets ('R00'..'R39') of 250 rows each: avgEq(idx_region) = 250!
	// Therefore, on `WHERE status = 'ARCHIVED' AND region = 'R07'`:
	//   - sqlite_stat1-only blindly picks idx_status (avgEq 167 < 250) and scans 9,941 table rows!
	//   - sqlite_stat4 sees neq('ARCHIVED') = 9,941 vs ~250 for 'R07', switching to idx_region (250 table lookups)!
	if _, err := eng.Exec(ctx, `
		PRAGMA journal_mode = WAL;
		CREATE TABLE skew_orders (
			id      INTEGER PRIMARY KEY,
			status  TEXT NOT NULL,
			region  TEXT NOT NULL,
			amount  INTEGER NOT NULL,
			payload TEXT NOT NULL
		);
		BEGIN;
	`); err != nil {
		b.Fatalf("DDL: %v", err)
	}

	pad := strings.Repeat("P", 96)
	for batchStart := 1; batchStart <= 10000; batchStart += 250 {
		var sb strings.Builder
		sb.WriteString("INSERT INTO skew_orders VALUES ")
		batchEnd := batchStart + 249
		if batchEnd > 10000 {
			batchEnd = 10000
		}
		for i := batchStart; i <= batchEnd; i++ {
			if i > batchStart {
				sb.WriteByte(',')
			}
			status := "ARCHIVED"
			if i <= 59 {
				status = fmt.Sprintf("RARE_%02d", i)
			}
			region := fmt.Sprintf("R%02d", (i-1)%40)
			fmt.Fprintf(&sb, "(%d,'%s','%s',%d,'%s')", i, status, region, i*10, pad)
		}
		if _, err := eng.Exec(ctx, sb.String()); err != nil {
			b.Fatalf("seed batch %d: %v", batchStart, err)
		}
	}

	if _, err := eng.Exec(ctx, `
		CREATE INDEX idx_skew_status ON skew_orders(status);
		CREATE INDEX idx_skew_region ON skew_orders(region);
		COMMIT;
		ANALYZE;
	`); err != nil {
		b.Fatalf("COMMIT/ANALYZE: %v", err)
	}
	if !keepStat4 {
		if _, err := eng.Exec(ctx, `DELETE FROM sqlite_stat4;`); err != nil {
			b.Fatalf("DELETE FROM sqlite_stat4: %v", err)
		}
	}
	return eng
}

// BenchmarkV080Stat1BlindSkewBaseline measures `WHERE status = ? AND region = ?` ('ARCHIVED', 'R07')
// when only average-cardinality `sqlite_stat1` statistics exist (avgEq(status)=167 < avgEq(region)=250),
// causing the planner to scan all 9,941 'ARCHIVED' rows via idx_skew_status.
func BenchmarkV080Stat1BlindSkewBaseline(b *testing.B) {
	ctx := context.Background()
	eng := setupV080SkewBenchEngine(b, false)
	const q = `SELECT id, amount FROM skew_orders WHERE status = ? AND region = ?`

	qr, err := eng.Query(ctx, q, "ARCHIVED", "R07")
	if err != nil || len(qr.Rows) == 0 {
		b.Fatalf("warmup failed: rows=%d err=%v", len(qr.Rows), err)
	}
	if lookups := eng.TableLookupsLastQuery(); lookups < 9000 {
		b.Fatalf("expected >= 9000 table lookups in stat1-blind baseline, got %d", lookups)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, err := eng.Query(ctx, q, "ARCHIVED", "R07")
		if err != nil || len(res.Rows) == 0 {
			b.Fatalf("Query failed: %v", err)
		}
	}
}

// BenchmarkV080Stat4SkewAwareSelectivity measures the identical query when `sqlite_stat4` histogram
// samples are active: the planner observes neq('ARCHIVED') = 9,941 >> ~250 ('R07') and switches to
// idx_skew_region (~250 B-Tree table lookups instead of 9,941).
func BenchmarkV080Stat4SkewAwareSelectivity(b *testing.B) {
	ctx := context.Background()
	eng := setupV080SkewBenchEngine(b, true)
	const q = `SELECT id, amount FROM skew_orders WHERE status = ? AND region = ?`

	qr, err := eng.Query(ctx, q, "ARCHIVED", "R07")
	if err != nil || len(qr.Rows) == 0 {
		b.Fatalf("warmup failed: rows=%d err=%v", len(qr.Rows), err)
	}
	if lookups := eng.TableLookupsLastQuery(); lookups == 0 || lookups > 260 {
		b.Fatalf("expected <= 260 table lookups with sqlite_stat4 skew selectivity, got %d", lookups)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, err := eng.Query(ctx, q, "ARCHIVED", "R07")
		if err != nil || len(res.Rows) == 0 {
			b.Fatalf("Query failed: %v", err)
		}
	}
}

func setupV080AutoJoinBenchEngine(b *testing.B) *Engine {
	b.Helper()
	ctx := context.Background()
	dbPath := filepath.Join(b.TempDir(), "v080_autojoin_bench.db")
	eng, err := OpenEngine(dbPath)
	if err != nil {
		b.Fatalf("OpenEngine: %v", err)
	}
	b.Cleanup(func() { _ = eng.Close() })

	if _, err := eng.Exec(ctx, `
		PRAGMA journal_mode = WAL;
		CREATE TABLE batch_items (
			id       INTEGER PRIMARY KEY,
			acct_key TEXT NOT NULL,
			qty      INTEGER NOT NULL
		);
		CREATE TABLE unindexed_catalog (
			cat_id   INTEGER PRIMARY KEY,
			acct_key TEXT NOT NULL,
			unit_cts INTEGER NOT NULL,
			descr    TEXT NOT NULL
		);
		BEGIN;
	`); err != nil {
		b.Fatalf("DDL: %v", err)
	}

	for i := 1; i <= 400; i++ {
		if _, err := eng.Exec(ctx, `INSERT INTO batch_items VALUES (?, ?, ?)`,
			i, fmt.Sprintf("K-%04d", ((i-1)%800)+1), (i%5)+1); err != nil {
			b.Fatalf("seed batch_items: %v", err)
		}
	}
	for i := 1; i <= 800; i++ {
		if _, err := eng.Exec(ctx, `INSERT INTO unindexed_catalog VALUES (?, ?, ?, ?)`,
			i, fmt.Sprintf("K-%04d", i), i*25, fmt.Sprintf("catalog-item-%04d", i)); err != nil {
			b.Fatalf("seed unindexed_catalog: %v", err)
		}
	}
	if _, err := eng.Exec(ctx, `COMMIT; ANALYZE;`); err != nil {
		b.Fatalf("COMMIT/ANALYZE: %v", err)
	}
	eng.SetVectorizedExecutionEnabled(false)
	return eng
}

// BenchmarkV080UnindexedNestedLoopBaseline measures joining 400 outer rows against an 800-row
// unindexed table with `NOT INDEXED` suppressing automatic index creation on both sides
// (320,000 nested-loop predicate evaluations per query).
func BenchmarkV080UnindexedNestedLoopBaseline(b *testing.B) {
	ctx := context.Background()
	eng := setupV080AutoJoinBenchEngine(b)
	const q = `
		SELECT bi.id, uc.unit_cts
		FROM batch_items AS bi NOT INDEXED
		INNER JOIN unindexed_catalog AS uc NOT INDEXED ON uc.acct_key = bi.acct_key
	`
	eqp, err := eng.Query(ctx, "EXPLAIN QUERY PLAN "+q)
	if err != nil {
		b.Fatalf("EQP failed: %v", err)
	}
	for _, r := range eqp.Rows {
		if strings.Contains(r[3].AsString(), "AUTOMATIC COVERING INDEX") {
			b.Fatalf("expected NOT INDEXED baseline to suppress AUTOMATIC COVERING INDEX, got %s", r[3].AsString())
		}
	}
	qr, err := eng.Query(ctx, q)
	if err != nil || len(qr.Rows) != 400 {
		b.Fatalf("warmup rows=%d err=%v, want 400", len(qr.Rows), err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, err := eng.Query(ctx, q)
		if err != nil || len(res.Rows) != 400 {
			b.Fatalf("Query failed: %v", err)
		}
	}
}

// BenchmarkV080AutomaticCoveringIndexJoin measures the identical 400 x 800 unindexed equi-join
// using the transient O(1) AUTOMATIC COVERING INDEX hash lookup engine.
func BenchmarkV080AutomaticCoveringIndexJoin(b *testing.B) {
	ctx := context.Background()
	eng := setupV080AutoJoinBenchEngine(b)
	const q = `
		SELECT bi.id, uc.unit_cts
		FROM batch_items AS bi
		INNER JOIN unindexed_catalog AS uc ON uc.acct_key = bi.acct_key
	`
	eqp, err := eng.Query(ctx, "EXPLAIN QUERY PLAN "+q)
	if err != nil {
		b.Fatalf("EQP failed: %v", err)
	}
	foundAuto := false
	for _, r := range eqp.Rows {
		if strings.Contains(r[3].AsString(), "AUTOMATIC COVERING INDEX") {
			foundAuto = true
		}
	}
	if !foundAuto {
		b.Fatalf("expected AUTOMATIC COVERING INDEX in EQP, got %+v", eqp.Rows)
	}
	qr, err := eng.Query(ctx, q)
	if err != nil || len(qr.Rows) != 400 {
		b.Fatalf("warmup rows=%d err=%v, want 400", len(qr.Rows), err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, err := eng.Query(ctx, q)
		if err != nil || len(res.Rows) != 400 {
			b.Fatalf("Query failed: %v", err)
		}
	}
}

// BenchmarkV080FTS5NearProximitySearch measures FTS5 B-Tree postings proximity evaluation (`NEAR(...)`
// + Okapi `bm25()` ranking + `UNINDEXED` payload projection) across 600 indexed documents.
func BenchmarkV080FTS5NearProximitySearch(b *testing.B) {
	ctx := context.Background()
	dbPath := filepath.Join(b.TempDir(), "v080_fts5_near.db")
	eng, err := OpenEngine(dbPath)
	if err != nil {
		b.Fatalf("OpenEngine: %v", err)
	}
	b.Cleanup(func() { _ = eng.Close() })

	if _, err := eng.Exec(ctx, `
		PRAGMA journal_mode = WAL;
		CREATE VIRTUAL TABLE bench_docs USING fts5(title, body, raw_json UNINDEXED, tokenize = 'porter');
		BEGIN;
	`); err != nil {
		b.Fatalf("DDL: %v", err)
	}

	rawJSON := `{"unindexed_blob":"` + strings.Repeat("Z", 128) + `"}`
	for i := 1; i <= 600; i++ {
		title := fmt.Sprintf("System Architecture Note %d", i)
		body := "modular go primitives execute concurrent workloads over isolated btree pages reliably"
		if i%25 == 0 {
			body = "distributed raft leader coordinates consensus state across pure go storage nodes"
		} else if i%10 == 0 {
			// Contains both 'distributed' and 'consensus', but > 10 tokens apart!
			body = "distributed services process telemetry metrics alpha beta gamma delta epsilon zeta eta theta iota kappa lambda mu consensus"
		}
		if _, err := eng.Exec(ctx, `INSERT INTO bench_docs(rowid, title, body, raw_json) VALUES (?, ?, ?, ?)`,
			i, title, body, rawJSON); err != nil {
			b.Fatalf("seed doc %d: %v", i, err)
		}
	}
	if _, err := eng.Exec(ctx, `COMMIT;`); err != nil {
		b.Fatalf("COMMIT: %v", err)
	}

	const q = `
		SELECT rowid, bm25(bench_docs), raw_json
		FROM bench_docs
		WHERE bench_docs MATCH 'NEAR(distributed consensus, 3)'
		ORDER BY bm25(bench_docs) ASC
		LIMIT 10
	`
	qr, err := eng.Query(ctx, q)
	if err != nil || len(qr.Rows) != 10 {
		b.Fatalf("warmup rows=%d err=%v, want 10", len(qr.Rows), err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, err := eng.Query(ctx, q)
		if err != nil || len(res.Rows) != 10 {
			b.Fatalf("Query failed: %v", err)
		}
	}
}
