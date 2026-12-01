package sqlite

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

func setupV090SemiJoinBenchEngine(b *testing.B, enableBloom bool) *Engine {
	b.Helper()
	ctx := context.Background()
	dbPath := filepath.Join(b.TempDir(), "v090_semi_bench.db")
	eng, err := OpenEngine(dbPath)
	if err != nil {
		b.Fatalf("OpenEngine: %v", err)
	}
	b.Cleanup(func() { _ = eng.Close() })

	if _, err := eng.Exec(ctx, `
		PRAGMA journal_mode = WAL;
		CREATE TABLE events_outer (
			id      INTEGER PRIMARY KEY,
			acct_id TEXT NOT NULL,
			amount  INTEGER NOT NULL
		);
		CREATE TABLE flagged_accts (
			id      INTEGER PRIMARY KEY,
			acct_id TEXT NOT NULL,
			tier    TEXT NOT NULL
		);
		BEGIN;
	`); err != nil {
		b.Fatalf("DDL: %v", err)
	}

	for i := 1; i <= 800; i++ {
		acct := fmt.Sprintf("ACCT_%05d", i)
		if _, err := eng.Exec(ctx, `INSERT INTO events_outer VALUES (?, ?, ?)`, i, acct, i*10); err != nil {
			b.Fatalf("seed outer: %v", err)
		}
	}
	for j := 1; j <= 500; j++ {
		// Match every 8th outer row (100 matches) + 400 non-matching accounts so Bloom filter rejects 87.5% up front!
		acct := fmt.Sprintf("OTHER_%05d", j)
		if j <= 100 {
			acct = fmt.Sprintf("ACCT_%05d", j*8)
		}
		if _, err := eng.Exec(ctx, `INSERT INTO flagged_accts VALUES (?, ?, 'HIGH')`, j, acct); err != nil {
			b.Fatalf("seed inner: %v", err)
		}
	}
	if _, err := eng.Exec(ctx, `COMMIT;`); err != nil {
		b.Fatalf("COMMIT: %v", err)
	}

	eng.setBloomJoinEnabled(enableBloom)
	return eng
}

// BenchmarkV090CorrelatedSubqueryBaseline measures `WHERE EXISTS (SELECT 1 FROM flagged_accts f WHERE f.acct_id = o.acct_id AND f.tier = 'HIGH')`
// with Bloom semi-join decorrelation disabled (`PRAGMA bloom_join = OFF`), evaluating the correlated subquery per outer row.
func BenchmarkV090CorrelatedSubqueryBaseline(b *testing.B) {
	ctx := context.Background()
	eng := setupV090SemiJoinBenchEngine(b, false)
	const q = `
		SELECT o.id, o.amount
		FROM events_outer o
		WHERE EXISTS (
			SELECT 1 FROM flagged_accts f
			WHERE f.acct_id = o.acct_id AND f.tier = 'HIGH'
		)
	`

	qr, err := eng.Query(ctx, q)
	if err != nil || len(qr.Rows) != 100 {
		b.Fatalf("warmup failed: rows=%d want=100 err=%v", len(qr.Rows), err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, err := eng.Query(ctx, q)
		if err != nil || len(res.Rows) != 100 {
			b.Fatalf("Query failed: rows=%d err=%v", len(res.Rows), err)
		}
	}
}

// BenchmarkV090BloomHashSemiJoin measures the identical correlated `EXISTS` query when decorrelated
// into a single-pass 64-bit split-block Bloom-filter + hash semi-join (`USING BLOOM HASH SEMI JOIN`).
func BenchmarkV090BloomHashSemiJoin(b *testing.B) {
	ctx := context.Background()
	eng := setupV090SemiJoinBenchEngine(b, true)
	const q = `
		SELECT o.id, o.amount
		FROM events_outer o
		WHERE EXISTS (
			SELECT 1 FROM flagged_accts f
			WHERE f.acct_id = o.acct_id AND f.tier = 'HIGH'
		)
	`

	qr, err := eng.Query(ctx, q)
	if err != nil || len(qr.Rows) != 100 {
		b.Fatalf("warmup failed: rows=%d want=100 err=%v", len(qr.Rows), err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, err := eng.Query(ctx, q)
		if err != nil || len(res.Rows) != 100 {
			b.Fatalf("Query failed: rows=%d err=%v", len(res.Rows), err)
		}
	}
}

func setupV090JSONBenchEngine(b *testing.B, asJSONB bool) *Engine {
	b.Helper()
	ctx := context.Background()
	dbPath := filepath.Join(b.TempDir(), "v090_json_bench.db")
	eng, err := OpenEngine(dbPath)
	if err != nil {
		b.Fatalf("OpenEngine: %v", err)
	}
	b.Cleanup(func() { _ = eng.Close() })

	if _, err := eng.Exec(ctx, `
		PRAGMA journal_mode = WAL;
		CREATE TABLE telemetry_docs (
			id  INTEGER PRIMARY KEY,
			doc BLOB NOT NULL
		);
		BEGIN;
	`); err != nil {
		b.Fatalf("DDL: %v", err)
	}

	// Build a ~3.5 KB document per row where bulky sibling arrays/objects precede the target `$.target.metrics.tail_p99` path:
	// text JSON must tokenize/parse all preceding sibling subtrees, whereas JSONB jumps straight across sibling byte lengths!
	var histItems []string
	for k := 0; k < 40; k++ {
		histItems = append(histItems, fmt.Sprintf(`{"slot":%d,"tag":"bucket_histogram_entry_%02d","samples":[10,20,30,40,50]}`, k, k))
	}
	histJSON := "[" + strings.Join(histItems, ",") + "]"

	for i := 1; i <= 250; i++ {
		rawJSON := fmt.Sprintf(
			`{"header":{"env":"prod","host":"node-%03d"},"heavy_history":%s,"target":{"service":"sqlite","metrics":{"p50":1.2,"p95":4.8,"tail_p99":%d}}}`,
			i, histJSON, 100+i,
		)
		if asJSONB {
			if _, err := eng.Exec(ctx, `INSERT INTO telemetry_docs VALUES (?, jsonb(?))`, i, rawJSON); err != nil {
				b.Fatalf("insert jsonb: %v", err)
			}
		} else {
			if _, err := eng.Exec(ctx, `INSERT INTO telemetry_docs VALUES (?, ?)`, i, rawJSON); err != nil {
				b.Fatalf("insert json text: %v", err)
			}
		}
	}
	if _, err := eng.Exec(ctx, `COMMIT;`); err != nil {
		b.Fatalf("COMMIT: %v", err)
	}
	return eng
}

// BenchmarkV090JSONTextExtractDeep measures `json_extract(doc, '$.target.metrics.tail_p99')` across 250 ~3.5 KB
// RFC-8259 text JSON documents containing large preceding sibling subtrees.
func BenchmarkV090JSONTextExtractDeep(b *testing.B) {
	ctx := context.Background()
	eng := setupV090JSONBenchEngine(b, false)
	const q = `SELECT sum(json_extract(doc, '$.target.metrics.tail_p99')) FROM telemetry_docs`

	qr, err := eng.Query(ctx, q)
	if err != nil || qr.Rows[0][0].Int64() != 56375 {
		b.Fatalf("warmup sum=%+v err=%v, want 56375", qr, err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, err := eng.Query(ctx, q)
		if err != nil || res.Rows[0][0].Int64() != 56375 {
			b.Fatalf("Query failed: %v", err)
		}
	}
}

// BenchmarkV090JSONBBinaryExtractDeep measures `jsonb_extract(doc, '$.target.metrics.tail_p99')` across the
// identical 250 documents stored in SQLite 3.45+ binary JSONB format using O(depth) header-skipping traversal.
func BenchmarkV090JSONBBinaryExtractDeep(b *testing.B) {
	ctx := context.Background()
	eng := setupV090JSONBenchEngine(b, true)
	const q = `SELECT sum(jsonb_extract(doc, '$.target.metrics.tail_p99')) FROM telemetry_docs`

	qr, err := eng.Query(ctx, q)
	if err != nil || qr.Rows[0][0].Int64() != 56375 {
		b.Fatalf("warmup sum=%+v err=%v, want 56375", qr, err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, err := eng.Query(ctx, q)
		if err != nil || res.Rows[0][0].Int64() != 56375 {
			b.Fatalf("Query failed: %v", err)
		}
	}
}

// BenchmarkV090SortMergeJoin measures a streaming two-pointer sort-merge equi-join (`MERGE JOIN`)
// across two 1,000-row covering-indexed tables with M:N duplicate peer groups (5,000 output rows).
func BenchmarkV090SortMergeJoin(b *testing.B) {
	ctx := context.Background()
	dbPath := filepath.Join(b.TempDir(), "v090_merge_bench.db")
	eng, err := OpenEngine(dbPath)
	if err != nil {
		b.Fatalf("OpenEngine: %v", err)
	}
	b.Cleanup(func() { _ = eng.Close() })

	if _, err := eng.Exec(ctx, `
		PRAGMA journal_mode = WAL;
		CREATE TABLE stream_left (id INTEGER PRIMARY KEY, bucket INTEGER NOT NULL, val INTEGER NOT NULL);
		CREATE TABLE stream_right (id INTEGER PRIMARY KEY, bucket INTEGER NOT NULL, weight INTEGER NOT NULL);
		BEGIN;
	`); err != nil {
		b.Fatalf("DDL: %v", err)
	}

	// 1,000 rows each across 200 buckets (5 rows per bucket on each side -> 200 * 25 = 5,000 joined rows).
	for i := 1; i <= 1000; i++ {
		bucket := (i - 1) % 200
		if _, err := eng.Exec(ctx, `INSERT INTO stream_left VALUES (?, ?, ?)`, i, bucket, i*2); err != nil {
			b.Fatalf("seed left: %v", err)
		}
		if _, err := eng.Exec(ctx, `INSERT INTO stream_right VALUES (?, ?, ?)`, i, bucket, i*3); err != nil {
			b.Fatalf("seed right: %v", err)
		}
	}
	if _, err := eng.Exec(ctx, `
		CREATE INDEX idx_sl_bucket_val ON stream_left(bucket, val);
		CREATE INDEX idx_sr_bucket_weight ON stream_right(bucket, weight);
		COMMIT;
		ANALYZE;
	`); err != nil {
		b.Fatalf("INDEX/ANALYZE: %v", err)
	}

	const q = `
		SELECT sum(l.val + r.weight)
		FROM stream_left l
		JOIN stream_right r ON l.bucket = r.bucket
	`
	qr, err := eng.Query(ctx, q)
	if err != nil || len(qr.Rows) != 1 || qr.Rows[0][0].Int64() == 0 {
		b.Fatalf("warmup failed: %+v err=%v", qr, err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, err := eng.Query(ctx, q)
		if err != nil || len(res.Rows) != 1 {
			b.Fatalf("Query failed: %v", err)
		}
	}
}
