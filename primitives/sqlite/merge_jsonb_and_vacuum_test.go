package sqlite

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// ============================================================================
// 1. Sort-Merge Equi-Join (MERGE JOIN) & Cost/PRAGMA Selection
// ============================================================================

func TestV090SortMergeJoin_PeerRunsNullKeysCoveringWithoutRowIDAndCostSelection(t *testing.T) {
	if Version != "v0.17.0" {
		t.Fatalf("Version = %q, want v0.17.0", Version)
	}

	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "v090_merge_join.db")
	eng, err := OpenEngine(dbPath)
	if err != nil {
		t.Fatalf("OpenEngine: %v", err)
	}
	defer eng.Close()

	// Verify default PRAGMA prefer_merge_join = 0
	qrPragma, err := eng.Query(ctx, `PRAGMA prefer_merge_join;`)
	if err != nil || len(qrPragma.Rows) != 1 || qrPragma.Rows[0][0].Int64() != 0 {
		t.Fatalf("expected default PRAGMA prefer_merge_join = 0, got %+v err=%v", qrPragma, err)
	}

	// Build tables exercising:
	//   - 1:1, 1:N, and M:N duplicate peer key groups
	//   - NULL join keys on both sides (must NEVER match NULL = NULL)
	//   - INTEGER PRIMARY KEY, secondary index, covering index, and WITHOUT ROWID clustered PK
	mustExecSQL(t, eng, `
		CREATE TABLE left_items (
			id   INTEGER PRIMARY KEY,
			k    INTEGER,
			tag  TEXT NOT NULL
		);
		CREATE INDEX idx_left_k ON left_items(k);
		CREATE INDEX idx_left_cov ON left_items(k, tag);

		CREATE TABLE right_items (
			id   INTEGER PRIMARY KEY,
			k    INTEGER,
			val  TEXT NOT NULL
		);
		CREATE INDEX idx_right_k ON right_items(k);
		CREATE INDEX idx_right_cov ON right_items(k, val);

		CREATE TABLE wr_left (
			k    TEXT NOT NULL,
			seq  INTEGER NOT NULL,
			note TEXT NOT NULL,
			PRIMARY KEY (k, seq)
		) WITHOUT ROWID;

		CREATE TABLE wr_right (
			k      TEXT NOT NULL,
			seq    INTEGER NOT NULL,
			weight INTEGER NOT NULL,
			PRIMARY KEY (k, seq)
		) WITHOUT ROWID;

		CREATE TABLE bonus_tiers (
			tag    TEXT PRIMARY KEY,
			factor INTEGER NOT NULL
		) WITHOUT ROWID;
	`)

	// Populate left_items:
	//   k=NULL (2 rows), k=1 (1 row: 1:1), k=2 (1 row: 1:N with 3 right rows),
	//   k=3 (3 rows: M:N with 4 right rows -> 12 pairs), k=4 (unmatched left key), k=6 (2 rows: M:1)
	mustExecSQL(t, eng, `
		INSERT INTO left_items VALUES
			(1, NULL, 'L_null_1'),
			(2, NULL, 'L_null_2'),
			(3, 1,    'tier_a'),
			(4, 2,    'tier_b'),
			(5, 3,    'tier_a'),
			(6, 3,    'tier_b'),
			(7, 3,    'tier_c'),
			(8, 4,    'tier_a'),
			(9, 6,    'tier_b'),
			(10, 6,   'tier_c');

		INSERT INTO right_items VALUES
			(1, NULL, 'R_null_1'),
			(2, NULL, 'R_null_2'),
			(3, 1,    'R1_only'),
			(4, 2,    'R2_a'),
			(5, 2,    'R2_b'),
			(6, 2,    'R2_c'),
			(7, 3,    'R3_1'),
			(8, 3,    'R3_2'),
			(9, 3,    'R3_3'),
			(10, 3,   'R3_4'),
			(11, 5,   'R5_unmatched'),
			(12, 6,   'R6_single');

		INSERT INTO bonus_tiers VALUES
			('tier_a', 10),
			('tier_b', 20),
			('tier_c', 30);

		INSERT INTO wr_left VALUES
			('alpha', 1, 'la1'),
			('alpha', 2, 'la2'),
			('beta',  1, 'lb1'),
			('delta', 1, 'ld1');

		INSERT INTO wr_right VALUES
			('alpha', 10, 100),
			('alpha', 20, 200),
			('alpha', 30, 300),
			('gamma', 10, 999),
			('delta', 10, 400);
	`)

	const mnQuery = `
		SELECT l.k, l.tag, r.val
		FROM left_items l
		JOIN right_items r ON l.k = r.k
		ORDER BY l.k, l.id, r.id
	`

	// Baseline with prefer_merge_join = OFF
	qrBaseline, err := eng.Query(ctx, mnQuery)
	if err != nil {
		t.Fatalf("baseline join query: %v", err)
	}
	// Expected matches:
	//   k=1: 1*1 = 1
	//   k=2: 1*3 = 3
	//   k=3: 3*4 = 12
	//   k=6: 2*1 = 2
	//   NULLs: 0!
	// Total = 18 rows.
	if len(qrBaseline.Rows) != 18 {
		t.Fatalf("expected 18 joined rows (NULLs excluded, M:N expanded), got %d", len(qrBaseline.Rows))
	}

	// Enable PRAGMA prefer_merge_join = ON and verify MERGE JOIN plan, zero table lookups on covering index, and identical rows!
	mustExecSQL(t, eng, `PRAGMA prefer_merge_join = ON;`)
	qrCheckOn, err := eng.Query(ctx, `PRAGMA prefer_merge_join;`)
	if err != nil || len(qrCheckOn.Rows) != 1 || qrCheckOn.Rows[0][0].Int64() != 1 {
		t.Fatalf("expected PRAGMA prefer_merge_join = 1, got %+v err=%v", qrCheckOn, err)
	}

	eqpCovMerge := queryEQPDetails(t, eng, `SELECT l.k, l.tag, r.val FROM left_items l JOIN right_items r ON l.k = r.k`)
	if len(eqpCovMerge) != 2 ||
		!strings.Contains(eqpCovMerge[0], "COVERING INDEX idx_left_cov (MERGE JOIN)") ||
		!strings.Contains(eqpCovMerge[1], "COVERING INDEX idx_right_cov") ||
		!strings.Contains(eqpCovMerge[1], "(MERGE JOIN)") {
		t.Fatalf("expected covering MERGE JOIN explain plan, got %v", eqpCovMerge)
	}

	qrCovMerge, err := eng.Query(ctx, `SELECT l.k, l.tag, r.val FROM left_items l JOIN right_items r ON l.k = r.k`)
	if err != nil || len(qrCovMerge.Rows) != 18 {
		t.Fatalf("covering merge join rows=%d err=%v", len(qrCovMerge.Rows), err)
	}
	if lookups := eng.TableLookupsLastQuery(); lookups != 0 {
		t.Fatalf("expected 0 table lookups on covering MERGE JOIN, got %d", lookups)
	}

	qrMergeOrdered, err := eng.Query(ctx, mnQuery)
	if err != nil {
		t.Fatalf("merge join ordered query: %v", err)
	}
	if !reflect.DeepEqual(rowsToStrings(qrBaseline), rowsToStrings(qrMergeOrdered)) {
		t.Fatalf("merge join result mismatch:\ngot:  %v\nwant: %v", rowsToStrings(qrMergeOrdered), rowsToStrings(qrBaseline))
	}

	// Verify INTEGER PRIMARY KEY 1:1 sort-merge join
	eqpPK := queryEQPDetails(t, eng, `SELECT l.id, l.tag, r.val FROM left_items l JOIN right_items r ON l.id = r.id`)
	if len(eqpPK) != 2 ||
		!strings.Contains(eqpPK[0], "USING INTEGER PRIMARY KEY (MERGE JOIN)") ||
		!strings.Contains(eqpPK[1], "USING INTEGER PRIMARY KEY (rowid=?) (MERGE JOIN)") {
		t.Fatalf("expected INTEGER PRIMARY KEY MERGE JOIN plan, got %v", eqpPK)
	}
	qrPK, err := eng.Query(ctx, `SELECT count(*) FROM left_items l JOIN right_items r ON l.id = r.id`)
	if err != nil || qrPK.Rows[0][0].Int64() != 10 {
		t.Fatalf("expected 10 PK-matched rows, got %+v err=%v", qrPK, err)
	}

	// Verify WITHOUT ROWID clustered PRIMARY KEY M:N sort-merge join
	eqpWR := queryEQPDetails(t, eng, `SELECT a.k, a.note, b.weight FROM wr_left a JOIN wr_right b ON a.k = b.k`)
	if len(eqpWR) != 2 ||
		!strings.Contains(eqpWR[0], "USING PRIMARY KEY (MERGE JOIN)") ||
		!strings.Contains(eqpWR[1], "USING PRIMARY KEY (k=?) (MERGE JOIN)") {
		t.Fatalf("expected WITHOUT ROWID MERGE JOIN plan, got %v", eqpWR)
	}
	qrWR, err := eng.Query(ctx, `SELECT a.k, count(*), sum(b.weight) FROM wr_left a JOIN wr_right b ON a.k = b.k GROUP BY a.k ORDER BY a.k`)
	if err != nil {
		t.Fatalf("WITHOUT ROWID merge join: %v", err)
	}
	// 'alpha': 2 left * 3 right = 6 rows, sum(weight) = 2*(100+200+300) = 1200; 'delta': 1*1 = 1 row, 400
	wantWR := [][]string{{"alpha", "6", "1200"}, {"delta", "1", "400"}}
	if gotWR := rowsToStrings(qrWR); !reflect.DeepEqual(gotWR, wantWR) {
		t.Fatalf("WITHOUT ROWID merge join got %v, want %v", gotWR, wantWR)
	}

	// Verify 3-way join: leading pair uses MERGE JOIN, 3rd table probes via PRIMARY KEY!
	eqp3Way := queryEQPDetails(t, eng, `
		SELECT l.k, r.val, b.factor
		FROM left_items l
		JOIN right_items r ON l.k = r.k
		JOIN bonus_tiers b ON b.tag = l.tag
	`)
	hasMergeStep := false
	for _, d := range eqp3Way {
		if strings.Contains(d, "(MERGE JOIN)") {
			hasMergeStep = true
		}
	}
	if !hasMergeStep || len(eqp3Way) != 3 {
		t.Fatalf("expected 3-step plan with MERGE JOIN, got %v", eqp3Way)
	}

	// Turn prefer_merge_join back OFF and verify automatic cost-based MERGE JOIN selection
	// on two >= 256-row non-unique indexed tables after ANALYZE!
	mustExecSQL(t, eng, `PRAGMA prefer_merge_join = OFF;`)
	mustExecSQL(t, eng, `
		CREATE TABLE big_events_a (id INTEGER PRIMARY KEY, bucket INTEGER, v INTEGER);
		CREATE TABLE big_events_b (id INTEGER PRIMARY KEY, bucket INTEGER, w INTEGER);
		BEGIN;
	`)
	for i := 1; i <= 320; i++ {
		mustExecSQL(t, eng, `INSERT INTO big_events_a VALUES (?, ?, ?)`, i, i%40, i*2)
		mustExecSQL(t, eng, `INSERT INTO big_events_b VALUES (?, ?, ?)`, i, i%40, i*3)
	}
	mustExecSQL(t, eng, `
		CREATE INDEX idx_big_a_bucket ON big_events_a(bucket);
		CREATE INDEX idx_big_b_bucket ON big_events_b(bucket);
		COMMIT;
		ANALYZE;
	`)

	eqpAutoCost := queryEQPDetails(t, eng, `
		SELECT a.bucket, a.v, b.w
		FROM big_events_a a
		JOIN big_events_b b ON a.bucket = b.bucket
	`)
	if len(eqpAutoCost) != 2 || !strings.Contains(eqpAutoCost[0], "(MERGE JOIN)") || !strings.Contains(eqpAutoCost[1], "(MERGE JOIN)") {
		t.Fatalf("expected automatic cost-selected MERGE JOIN on 320x320 M:N non-unique indexed join, got %v", eqpAutoCost)
	}
	qrAutoCost, err := eng.Query(ctx, `SELECT count(*) FROM big_events_a a JOIN big_events_b b ON a.bucket = b.bucket`)
	// 40 buckets * (8 rows * 8 rows) = 2560 rows
	if err != nil || qrAutoCost.Rows[0][0].Int64() != 2560 {
		t.Fatalf("expected 2560 rows from 320x320 M:N merge join, got %+v err=%v", qrAutoCost, err)
	}

	if _, err := exec.LookPath("sqlite3"); err == nil {
		if err := eng.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}
		if ic, ran := runSQLite3CLI(t, dbPath, "PRAGMA integrity_check;"); !ran || ic != "ok" {
			t.Fatalf("/usr/bin/sqlite3 integrity_check = %q, want ok", ic)
		}
	}
}

// ============================================================================
// 2. 64-bit Split-Block Bloom-Filter + Hash Semi-Join & Null-Aware Anti-Join
// ============================================================================

func TestV090BloomHashSemiAndNullAwareAntiJoin_ThreeValuedLogicAndDecorrelation(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "v090_bloom_semi_anti.db")
	eng, err := OpenEngine(dbPath)
	if err != nil {
		t.Fatalf("OpenEngine: %v", err)
	}
	defer eng.Close()

	mustExecSQL(t, eng, `
		CREATE TABLE outer_probe (
			id     INTEGER PRIMARY KEY,
			k      INTEGER,
			tenant TEXT,
			label  TEXT NOT NULL
		);
		CREATE TABLE sub_empty (y INTEGER);
		CREATE TABLE sub_clean (y INTEGER, tenant TEXT, active INTEGER);
		CREATE TABLE sub_with_null (y INTEGER, active INTEGER);
	`)

	mustExecSQL(t, eng, `
		INSERT INTO outer_probe VALUES
			(1, 10,   'acme', 'row_10'),
			(2, 20,   'acme', 'row_20'),
			(3, 30,   'beta', 'row_30'),
			(4, NULL, 'acme', 'row_null'),
			(5, 20,   'beta', 'row_20_beta');

		INSERT INTO sub_clean VALUES
			(20, 'acme', 1),
			(20, 'acme', 1),
			(99, 'acme', 1),
			(10, 'acme', 0);

		INSERT INTO sub_with_null VALUES
			(20,   1),
			(NULL, 1),
			(10,   0);
	`)

	// 1. Verify EXPLAIN QUERY PLAN surfaces USING BLOOM HASH SEMI JOIN & USING BLOOM HASH ANTI JOIN
	eqpSemiIn := queryEQPDetails(t, eng, `SELECT id FROM outer_probe WHERE k IN (SELECT y FROM sub_clean WHERE active = 1)`)
	if !containsSubstring(eqpSemiIn, "USING BLOOM HASH SEMI JOIN") {
		t.Fatalf("expected USING BLOOM HASH SEMI JOIN for IN subquery, got %v", eqpSemiIn)
	}
	eqpSemiExists := queryEQPDetails(t, eng, `
		SELECT o.id FROM outer_probe o
		WHERE EXISTS (SELECT 1 FROM sub_clean s WHERE s.y = o.k AND s.tenant = o.tenant AND s.active = 1)
	`)
	if !containsSubstring(eqpSemiExists, "USING BLOOM HASH SEMI JOIN") {
		t.Fatalf("expected USING BLOOM HASH SEMI JOIN for correlated multi-key EXISTS, got %v", eqpSemiExists)
	}
	eqpAntiNotIn := queryEQPDetails(t, eng, `SELECT id FROM outer_probe WHERE k NOT IN (SELECT y FROM sub_clean WHERE active = 1)`)
	if !containsSubstring(eqpAntiNotIn, "USING BLOOM HASH ANTI JOIN") {
		t.Fatalf("expected USING BLOOM HASH ANTI JOIN for NOT IN, got %v", eqpAntiNotIn)
	}
	eqpAntiNotExists := queryEQPDetails(t, eng, `
		SELECT o.id FROM outer_probe o
		WHERE NOT EXISTS (SELECT 1 FROM sub_with_null s WHERE s.y = o.k AND s.active = 1)
	`)
	if !containsSubstring(eqpAntiNotExists, "USING BLOOM HASH ANTI JOIN") {
		t.Fatalf("expected USING BLOOM HASH ANTI JOIN for NOT EXISTS, got %v", eqpAntiNotExists)
	}

	// 2. Verify exact SQL Three-Valued Logic (3VL) across ALL edge cases AND parity with bloom_join = OFF!
	cases := []struct {
		name string
		sql  string
		want []string
	}{
		{
			name: "IN_non_empty_dedupes_subquery_and_skips_null",
			sql:  `SELECT id FROM outer_probe WHERE k IN (SELECT y FROM sub_clean WHERE active = 1) ORDER BY id`,
			want: []string{"2", "5"},
		},
		{
			name: "IN_with_null_in_sub_still_matches_non_null",
			sql:  `SELECT id FROM outer_probe WHERE k IN (SELECT y FROM sub_with_null WHERE active = 1) ORDER BY id`,
			want: []string{"2", "5"},
		},
		{
			name: "IN_empty_subquery_returns_empty",
			sql:  `SELECT id FROM outer_probe WHERE k IN (SELECT y FROM sub_empty) ORDER BY id`,
			want: []string{},
		},
		{
			name: "EXISTS_multi_key_correlated_dedupes_and_skips_null",
			sql: `SELECT o.id FROM outer_probe o
			      WHERE EXISTS (SELECT 1 FROM sub_clean s WHERE s.y = o.k AND s.tenant = o.tenant AND s.active = 1)
			      ORDER BY o.id`,
			want: []string{"2"},
		},
		{
			// CRITICAL RULE 1: `x NOT IN (empty)` is TRUE for ALL outer rows, INCLUDING `x IS NULL` (id=4)!
			name: "NOT_IN_empty_subquery_returns_all_rows_including_outer_NULL",
			sql:  `SELECT id FROM outer_probe WHERE k NOT IN (SELECT y FROM sub_empty) ORDER BY id`,
			want: []string{"1", "2", "3", "4", "5"},
		},
		{
			// CRITICAL RULE 2: `x NOT IN (non-empty without NULLs)`: outer `k IS NULL` (id=4) -> UNKNOWN -> filtered out!
			name: "NOT_IN_clean_subquery_filters_out_outer_NULL",
			sql:  `SELECT id FROM outer_probe WHERE k NOT IN (SELECT y FROM sub_clean WHERE active = 1) ORDER BY id`,
			want: []string{"1", "3"},
		},
		{
			// CRITICAL RULE 3: `x NOT IN (sub containing ANY NULL)`: NEVER returns TRUE -> 0 rows!
			name: "NOT_IN_subquery_containing_NULL_returns_zero_rows",
			sql:  `SELECT id FROM outer_probe WHERE k NOT IN (SELECT y FROM sub_with_null WHERE active = 1) ORDER BY id`,
			want: []string{},
		},
		{
			// CRITICAL RULE 4: `NOT EXISTS (sub.y = outer.k)` when outer.k IS NULL (id=4) AND sub contains NULL:
			// `sub.y = outer.k` is UNKNOWN -> 0 subquery rows match -> NOT EXISTS is TRUE for id=1, 3, AND 4!
			name: "NOT_EXISTS_with_outer_NULL_and_sub_NULL_returns_TRUE",
			sql: `SELECT o.id FROM outer_probe o
			      WHERE NOT EXISTS (SELECT 1 FROM sub_with_null s WHERE s.y = o.k AND s.active = 1)
			      ORDER BY o.id`,
			want: []string{"1", "3", "4"},
		},
		{
			name: "NOT_EXISTS_multi_key_correlated",
			sql: `SELECT o.id FROM outer_probe o
			      WHERE NOT EXISTS (SELECT 1 FROM sub_clean s WHERE s.y = o.k AND s.tenant = o.tenant AND s.active = 1)
			      ORDER BY o.id`,
			want: []string{"1", "3", "4", "5"},
		},
	}

	for _, tc := range cases {
		mustExecSQL(t, eng, `PRAGMA bloom_join = ON;`)
		qrBloom, err := eng.Query(ctx, tc.sql)
		if err != nil {
			t.Fatalf("%s (bloom ON): %v", tc.name, err)
		}
		gotBloom := firstColStrings(qrBloom)
		if !reflect.DeepEqual(gotBloom, tc.want) {
			t.Fatalf("%s (bloom ON): got %v, want %v", tc.name, gotBloom, tc.want)
		}

		// Verify 100% parity against uncorrelated/correlated baseline with PRAGMA bloom_join = OFF
		mustExecSQL(t, eng, `PRAGMA bloom_join = OFF;`)
		qrBase, err := eng.Query(ctx, tc.sql)
		if err != nil {
			t.Fatalf("%s (bloom OFF): %v", tc.name, err)
		}
		gotBase := firstColStrings(qrBase)
		if !reflect.DeepEqual(gotBase, tc.want) {
			t.Fatalf("%s (bloom OFF): got %v, want %v", tc.name, gotBase, tc.want)
		}
	}
	mustExecSQL(t, eng, `PRAGMA bloom_join = ON;`)

	// Also verify large-scale Bloom filter accuracy (1,500 outer rows x 600 inner keys, zero false-negative/positive leakage)
	mustExecSQL(t, eng, `
		CREATE TABLE large_outer (id INTEGER PRIMARY KEY, code TEXT);
		CREATE TABLE large_inner (code TEXT);
		BEGIN;
	`)
	for i := 1; i <= 1500; i++ {
		if i%50 == 0 {
			mustExecSQL(t, eng, `INSERT INTO large_outer VALUES (?, NULL)`, i)
		} else {
			mustExecSQL(t, eng, `INSERT INTO large_outer VALUES (?, ?)`, i, fmt.Sprintf("CODE_%04d", i))
		}
	}
	for i := 3; i <= 1500; i += 3 {
		if i%50 != 0 {
			mustExecSQL(t, eng, `INSERT INTO large_inner VALUES (?)`, fmt.Sprintf("CODE_%04d", i))
		}
	}
	mustExecSQL(t, eng, `COMMIT;`)

	qrLargeSemi, err := eng.Query(ctx, `SELECT count(*) FROM large_outer o WHERE EXISTS (SELECT 1 FROM large_inner i WHERE i.code = o.code)`)
	if err != nil || qrLargeSemi.Rows[0][0].Int64() != 490 {
		t.Fatalf("large bloom semi-join count = %+v err=%v, want 490", qrLargeSemi, err)
	}

	// Verify exact SQL parity against /usr/bin/sqlite3 on the same database!
	if _, err := exec.LookPath("sqlite3"); err == nil {
		if err := eng.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}
		outNotInNull, ran := runSQLite3CLI(t, dbPath, `SELECT count(*) FROM outer_probe WHERE k NOT IN (SELECT y FROM sub_with_null WHERE active = 1);`)
		if !ran || outNotInNull != "0" {
			t.Fatalf("/usr/bin/sqlite3 NOT IN with NULL = %q, want 0", outNotInNull)
		}
		outNotExistsNull, _ := runSQLite3CLI(t, dbPath, `SELECT group_concat(id, ',') FROM (SELECT o.id FROM outer_probe o WHERE NOT EXISTS (SELECT 1 FROM sub_with_null s WHERE s.y = o.k AND s.active = 1) ORDER BY o.id);`)
		if outNotExistsNull != "1,3,4" {
			t.Fatalf("/usr/bin/sqlite3 NOT EXISTS with NULL = %q, want 1,3,4", outNotExistsNull)
		}
		if ic, _ := runSQLite3CLI(t, dbPath, `PRAGMA integrity_check;`); ic != "ok" {
			t.Fatalf("/usr/bin/sqlite3 integrity_check = %q, want ok", ic)
		}
	}
}

// ============================================================================
// 3. Incremental Auto-Vacuum, Pointer-Map, sqlite_dbpage & Page Checksums
// ============================================================================

func TestV090IncrementalAutoVacuum_DbPageChecksumsAndSQLite3Integrity(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "v090_inc_vacuum.db")

	eng, err := OpenEngine(dbPath)
	if err != nil {
		t.Fatalf("OpenEngine: %v", err)
	}
	defer eng.Close()

	// Default auto_vacuum = 0 (NONE)
	qrAV0, err := eng.Query(ctx, `PRAGMA auto_vacuum;`)
	if err != nil || qrAV0.Rows[0][0].Int64() != 0 {
		t.Fatalf("expected initial PRAGMA auto_vacuum = 0, got %+v err=%v", qrAV0, err)
	}

	// Configure PRAGMA auto_vacuum = INCREMENTAL (2)
	mustExecSQL(t, eng, `PRAGMA auto_vacuum = INCREMENTAL;`)
	qrAV2, err := eng.Query(ctx, `PRAGMA auto_vacuum;`)
	if err != nil || qrAV2.Rows[0][0].Int64() != 2 {
		t.Fatalf("expected PRAGMA auto_vacuum = 2, got %+v err=%v", qrAV2, err)
	}

	// Create multiple tables + secondary indexes + WITHOUT ROWID table so root prefix (pages 3..LargestRootPage),
	// interior/leaf B-Tree pages, overflow chains (>4KB blobs), and MULTIPLE pointer-map groups (>820 pages) are exercised!
	mustExecSQL(t, eng, `
		CREATE TABLE ephemeral_stage (
			id   INTEGER PRIMARY KEY,
			body TEXT NOT NULL
		);
		CREATE TABLE archive_blobs (
			id      INTEGER PRIMARY KEY,
			bucket  TEXT NOT NULL,
			seq     INTEGER NOT NULL,
			payload TEXT NOT NULL
		);
		CREATE INDEX idx_archive_bucket_seq ON archive_blobs(bucket, seq);
		CREATE TABLE wr_kv (
			k TEXT PRIMARY KEY,
			v TEXT NOT NULL
		) WITHOUT ROWID;
	`)

	// Insert 600 multi-KB rows (~5.2 KB every 5th row to exercise multi-page overflow chain relocation,
	// ~2.8 KB on remaining rows -> >900 pages total, spanning ptrmap page 2 AND ptrmap page 822!).
	padRegular := strings.Repeat("A", 2800)
	padOverflow := strings.Repeat("Z", 5400)

	mustExecSQL(t, eng, `BEGIN;`)
	for i := 1; i <= 150; i++ {
		mustExecSQL(t, eng, `INSERT INTO ephemeral_stage VALUES (?, ?)`, i, padRegular)
	}
	for i := 1; i <= 600; i++ {
		pay := padRegular
		if i%5 == 0 {
			pay = fmt.Sprintf("KEEP-%04d-%s", i, padOverflow)
		} else {
			pay = fmt.Sprintf("DROP-%04d-%s", i, padRegular)
		}
		mustExecSQL(t, eng, `INSERT INTO archive_blobs VALUES (?, ?, ?, ?)`, i, fmt.Sprintf("B%02d", i%12), i, pay)
	}
	for i := 1; i <= 80; i++ {
		mustExecSQL(t, eng, `INSERT INTO wr_kv VALUES (?, ?)`, fmt.Sprintf("key_%03d", i), fmt.Sprintf("val_%03d_%s", i, strings.Repeat("W", 200)))
	}
	mustExecSQL(t, eng, `COMMIT;`)

	peakStat, err := os.Stat(dbPath)
	if err != nil {
		t.Fatalf("Stat peak DB: %v", err)
	}
	peakBytes := peakStat.Size()
	if peakBytes < 830*4096 {
		t.Fatalf("expected > 830 pages (%d bytes) to span multiple ptrmap groups, got %d bytes", 830*4096, peakBytes)
	}

	// Verify /usr/bin/sqlite3 PRAGMA integrity_check == "ok" and auto_vacuum == 2 at peak size!
	hasSQLite3 := false
	if _, err := exec.LookPath("sqlite3"); err == nil {
		hasSQLite3 = true
		if ic, ran := runSQLite3CLI(t, dbPath, "PRAGMA integrity_check;"); !ran || ic != "ok" {
			t.Fatalf("peak /usr/bin/sqlite3 integrity_check = %q, want ok", ic)
		}
		if avOut, _ := runSQLite3CLI(t, dbPath, "PRAGMA auto_vacuum;"); avOut != "2" {
			t.Fatalf("/usr/bin/sqlite3 PRAGMA auto_vacuum = %q, want 2", avOut)
		}
	}

	// Delete 80% of archive_blobs (480 of 600 rows) AND drop ephemeral_stage (testing dense root-page prefix compaction!).
	mustExecSQL(t, eng, `DELETE FROM archive_blobs WHERE id % 5 != 0;`)
	mustExecSQL(t, eng, `DROP TABLE ephemeral_stage;`)

	qrFreeBefore, err := eng.Query(ctx, `PRAGMA freelist_count;`)
	if err != nil {
		t.Fatalf("PRAGMA freelist_count: %v", err)
	}
	freeBefore := qrFreeBefore.Rows[0][0].Int64()
	if freeBefore < 400 {
		t.Fatalf("expected >= 400 freelist pages before incremental_vacuum, got %d", freeBefore)
	}

	// Because mode is INCREMENTAL (not FULL), file size must not have shrunk yet before incremental_vacuum!
	preVacStat, err := os.Stat(dbPath)
	if err != nil || preVacStat.Size() != peakBytes {
		t.Fatalf("expected INCREMENTAL mode to defer file shrinkage until incremental_vacuum: got %d, want %d", preVacStat.Size(), peakBytes)
	}
	if hasSQLite3 {
		if ic, _ := runSQLite3CLI(t, dbPath, "PRAGMA integrity_check;"); ic != "ok" {
			t.Fatalf("post-delete /usr/bin/sqlite3 integrity_check = %q, want ok", ic)
		}
	}

	// Step 1: Run bounded `PRAGMA incremental_vacuum(20)` — must reclaim 20 free pages and shrink on-disk file!
	mustExecSQL(t, eng, `PRAGMA incremental_vacuum(20);`)

	qrFreeMid, err := eng.Query(ctx, `PRAGMA freelist_count;`)
	if err != nil {
		t.Fatalf("mid PRAGMA freelist_count: %v", err)
	}
	freeMid := qrFreeMid.Rows[0][0].Int64()
	if freeMid != freeBefore-20 {
		t.Fatalf("expected freelist_count = %d after incremental_vacuum(20), got %d", freeBefore-20, freeMid)
	}
	midStat, err := os.Stat(dbPath)
	if err != nil || midStat.Size() >= peakBytes {
		t.Fatalf("expected file size to shrink after incremental_vacuum(20): mid=%d peak=%d", midStat.Size(), peakBytes)
	}
	if hasSQLite3 {
		if ic, _ := runSQLite3CLI(t, dbPath, "PRAGMA integrity_check;"); ic != "ok" {
			t.Fatalf("after incremental_vacuum(20) /usr/bin/sqlite3 integrity_check = %q, want ok", ic)
		}
	}

	// Step 2: Run unbounded `PRAGMA incremental_vacuum;` — must reclaim ALL remaining free pages!
	mustExecSQL(t, eng, `PRAGMA incremental_vacuum;`)

	qrFreeAfter, err := eng.Query(ctx, `PRAGMA freelist_count;`)
	if err != nil || qrFreeAfter.Rows[0][0].Int64() != 0 {
		t.Fatalf("expected freelist_count = 0 after full incremental_vacuum, got %+v err=%v", qrFreeAfter, err)
	}
	finalStat, err := os.Stat(dbPath)
	if err != nil {
		t.Fatalf("Stat final DB: %v", err)
	}
	if finalStat.Size() >= peakBytes/2 {
		t.Fatalf("expected >50%% file byte shrinkage after reclaiming >400 pages: final=%d peak=%d", finalStat.Size(), peakBytes)
	}

	// Verify all 120 surviving multi-KB overflow rows, secondary index seeks, and WITHOUT ROWID rows are 100% preserved!
	qrKeepCount, err := eng.Query(ctx, `SELECT count(*), min(id), max(id) FROM archive_blobs`)
	if err != nil || qrKeepCount.Rows[0][0].Int64() != 120 || qrKeepCount.Rows[0][1].Int64() != 5 || qrKeepCount.Rows[0][2].Int64() != 600 {
		t.Fatalf("surviving archive_blobs mismatch: %+v err=%v", qrKeepCount, err)
	}
	qrIdxProbe, err := eng.Query(ctx, `SELECT id, length(payload) FROM archive_blobs INDEXED BY idx_archive_bucket_seq WHERE bucket = 'B05' AND seq = 65`)
	if err != nil || len(qrIdxProbe.Rows) != 1 || qrIdxProbe.Rows[0][0].Int64() != 65 || qrIdxProbe.Rows[0][1].Int64() != int64(len(padOverflow)+10) {
		t.Fatalf("secondary index + overflow payload verification failed: %+v err=%v", qrIdxProbe, err)
	}
	qrWRCount, err := eng.Query(ctx, `SELECT count(*) FROM wr_kv`)
	if err != nil || qrWRCount.Rows[0][0].Int64() != 80 {
		t.Fatalf("surviving wr_kv count mismatch: %+v err=%v", qrWRCount, err)
	}

	// Verify sqlite_dbpage virtual/system table (point seek, EXPLAIN QUERY PLAN, full scan, and join with sqlite_schema)
	eqpDbPage := queryEQPDetails(t, eng, `SELECT pgno, data FROM sqlite_dbpage WHERE pgno = 1`)
	if len(eqpDbPage) != 1 || eqpDbPage[0] != "SEARCH sqlite_dbpage USING INTEGER PRIMARY KEY (pgno=?)" {
		t.Fatalf("unexpected sqlite_dbpage EQP: %v", eqpDbPage)
	}
	qrPage1, err := eng.Query(ctx, `SELECT pgno, length(data), data FROM sqlite_dbpage WHERE pgno = ?`, 1)
	if err != nil || len(qrPage1.Rows) != 1 || qrPage1.Rows[0][0].Int64() != 1 || qrPage1.Rows[0][1].Int64() != 4096 {
		t.Fatalf("sqlite_dbpage pgno=1 failed: %+v err=%v", qrPage1, err)
	}
	p1Bytes := qrPage1.Rows[0][2].Bytes()
	if string(p1Bytes[:16]) != "SQLite format 3\x00" {
		t.Fatalf("sqlite_dbpage page 1 magic = %q", string(p1Bytes[:16]))
	}

	qrSchemaPages, err := eng.Query(ctx, `
		SELECT s.name, d.pgno, length(d.data)
		FROM sqlite_schema s
		JOIN sqlite_dbpage d ON d.pgno = s.rootpage
		WHERE s.rootpage > 0
		ORDER BY d.pgno
	`)
	if err != nil || len(qrSchemaPages.Rows) != 3 {
		t.Fatalf("JOIN sqlite_schema + sqlite_dbpage expected 3 rooted objects, got %+v err=%v", qrSchemaPages, err)
	}
	if _, err := eng.Exec(ctx, `DELETE FROM sqlite_dbpage WHERE pgno = 1`); err == nil {
		t.Fatalf("expected DELETE FROM sqlite_dbpage to be rejected as read-only")
	}

	// Verify Engine.VerifyPageChecksums(ctx): deterministic Merkle root, CRC32C, roles, and tamper detection!
	chk1, err := eng.VerifyPageChecksums(ctx)
	if err != nil {
		t.Fatalf("VerifyPageChecksums: %v", err)
	}
	chk2, err := eng.VerifyPageChecksums(ctx)
	if err != nil {
		t.Fatalf("VerifyPageChecksums repeat: %v", err)
	}
	if !chk1.IntegrityOK || chk1.AutoVacuumMode != "incremental" || chk1.FreelistPageCount != 0 || chk1.PtrmapPageCount == 0 {
		t.Fatalf("unexpected checksum report: %+v", chk1)
	}
	if chk1.MerkleRootSHA256 == "" || chk1.MerkleRootSHA256 != chk2.MerkleRootSHA256 || chk1.LivePagesCRC32C != chk2.LivePagesCRC32C {
		t.Fatalf("checksum report not deterministic: %+v vs %+v", chk1, chk2)
	}
	if int64(chk1.PageCount)*4096 != finalStat.Size() {
		t.Fatalf("PageCount*4096 (%d) != on-disk byte size (%d)", int64(chk1.PageCount)*4096, finalStat.Size())
	}

	if err := eng.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// InspectFile verification
	fRep, err := InspectFile(dbPath)
	if err != nil {
		t.Fatalf("InspectFile: %v", err)
	}
	if !fRep.IntegrityOK || fRep.AutoVacuumMode != "incremental" || fRep.FreelistCount != 0 || fRep.Pages.PointerMapPages == 0 {
		t.Fatalf("InspectFile mismatch: AutoVacuum=%q Freelist=%d Ptrmap=%d Integrity=%v",
			fRep.AutoVacuumMode, fRep.FreelistCount, fRep.Pages.PointerMapPages, fRep.IntegrityOK)
	}

	if hasSQLite3 {
		if ic, _ := runSQLite3CLI(t, dbPath, "PRAGMA integrity_check;"); ic != "ok" {
			t.Fatalf("final /usr/bin/sqlite3 integrity_check = %q, want ok", ic)
		}
	}

	// Verify tamper detection on a copy of the database file!
	tamperedPath := filepath.Join(dir, "tampered.db")
	rawDB, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	// Corrupt B-Tree pageType byte at start of page 3 (a root B-Tree page)
	rawDB[2*4096] ^= 0xFF
	if err := os.WriteFile(tamperedPath, rawDB, 0o644); err != nil {
		t.Fatalf("WriteFile tampered: %v", err)
	}
	tampEng, err := OpenEngine(tamperedPath)
	if err == nil {
		tampChk, cerr := tampEng.VerifyPageChecksums(ctx)
		_ = tampEng.Close()
		if cerr == nil && tampChk.MerkleRootSHA256 == chk1.MerkleRootSHA256 {
			t.Fatalf("expected MerkleRootSHA256 to change on page byte tamper")
		}
		if cerr == nil && tampChk.IntegrityOK {
			t.Fatalf("expected IntegrityOK == false on corrupted root B-Tree page")
		}
	}

	// Also verify PRAGMA auto_vacuum = FULL automatic shrinkage on DELETE commit!
	fullPath := filepath.Join(dir, "v090_full_autovacuum.db")
	fullEng, err := OpenEngine(fullPath)
	if err != nil {
		t.Fatalf("OpenEngine full: %v", err)
	}
	defer fullEng.Close()
	mustExecSQL(t, fullEng, `
		PRAGMA auto_vacuum = FULL;
		CREATE TABLE full_items (id INTEGER PRIMARY KEY, body TEXT);
		BEGIN;
	`)
	for i := 1; i <= 120; i++ {
		mustExecSQL(t, fullEng, `INSERT INTO full_items VALUES (?, ?)`, i, padRegular)
	}
	mustExecSQL(t, fullEng, `COMMIT;`)
	fullPeak, _ := os.Stat(fullPath)
	mustExecSQL(t, fullEng, `DELETE FROM full_items WHERE id > 10;`)
	fullAfter, _ := os.Stat(fullPath)
	if fullAfter.Size() >= fullPeak.Size()/2 {
		t.Fatalf("expected PRAGMA auto_vacuum = FULL to auto-shrink file on commit: before=%d after=%d", fullPeak.Size(), fullAfter.Size())
	}
	if err := fullEng.Close(); err != nil {
		t.Fatalf("fullEng.Close: %v", err)
	}
	if hasSQLite3 {
		if ic, _ := runSQLite3CLI(t, fullPath, "PRAGMA integrity_check;"); ic != "ok" {
			t.Fatalf("FULL auto_vacuum /usr/bin/sqlite3 integrity_check = %q, want ok", ic)
		}
	}
}

// ============================================================================
// 4. SQLite 3.45+ Binary JSONB Format & Bidirectional /usr/bin/sqlite3 Interop
// ============================================================================

func TestV090JSONBBinaryFormat_BidirectionalSQLite3InteropAndFunctions(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()

	// 1. Unit-test EncodeJSONB / DecodeJSONB across all header payload size classes:
	//    0..11 inline, 12 (1-byte <=255), 13 (2-byte <=65535), 14 (4-byte >65535)!
	largeStr70K := strings.Repeat("x", 70000)
	medStr300 := strings.Repeat("m", 300)
	roundTripDocs := []string{
		`null`,
		`true`,
		`false`,
		`0`,
		`-9223372036854775808`,
		`3.141592653589793`,
		`"hello\n\"world\"\u00e9"`,
		`{"a":[1,true,"hi",null,false,-42,2.5,{"nested":"ok"}]}`,
		fmt.Sprintf(`{"med":%q,"large":%q}`, medStr300, largeStr70K),
	}
	for _, src := range roundTripDocs {
		blob, err := EncodeJSONB([]byte(src))
		if err != nil {
			t.Fatalf("EncodeJSONB(%d bytes) failed: %v", len(src), err)
		}
		dec, err := DecodeJSONB(blob)
		if err != nil {
			t.Fatalf("DecodeJSONB failed: %v", err)
		}
		reBlob, err := EncodeJSONB([]byte(dec))
		if err != nil || !bytes.Equal(blob, reBlob) {
			t.Fatalf("idempotent JSONB re-encode mismatch for len=%d err=%v", len(src), err)
		}
	}
	if _, err := EncodeJSONB([]byte(`{"broken": [1, 2`)); err == nil {
		t.Fatalf("expected EncodeJSONB to reject truncated JSON")
	}
	if _, err := DecodeJSONB([]byte{0x0c, 0xff}); err == nil {
		t.Fatalf("expected DecodeJSONB to reject truncated JSONB blob")
	}

	// 2. Direction A: Write JSONB in RawGo SQLite -> Verify with `/usr/bin/sqlite3` v3.51+!
	rawgoToCPath := filepath.Join(dir, "rawgo_to_sqlite3_jsonb.db")
	engA, err := OpenEngine(rawgoToCPath)
	if err != nil {
		t.Fatalf("OpenEngine A: %v", err)
	}
	defer engA.Close()

	mustExecSQL(t, engA, `
		CREATE TABLE t (
			id  INTEGER PRIMARY KEY,
			col BLOB NOT NULL
		);
		INSERT INTO t VALUES (1, jsonb('{"a":[1,true,"hi"]}'));
		INSERT INTO t VALUES (2, jsonb_set(
			jsonb_object('user', 'ada', 'scores', jsonb_array(10, 20, 30), 'esc', 'line1' || char(10) || 'line2'),
			'$.scores[#]', 40,
			'$.active', json('true')
		));
		INSERT INTO t VALUES (3, jsonb_patch(
			jsonb('{"keep":1,"drop_me":99,"nested":{"x":1,"y":2}}'),
			jsonb('{"drop_me":null,"nested":{"y":20,"z":30}}')
		));
	`)

	// Verify RawGo SQLite's own functions on t before closing:
	qrSelf, err := engA.Query(ctx, `
		SELECT
			typeof(col),
			json(col),
			jsonb_extract(col, '$.a[2]'),
			typeof(jsonb_extract(col, '$.a')),
			json(jsonb_extract(col, '$.a')),
			col -> '$.a',
			col ->> '$.a[1]',
			json_valid(col),
			json_valid(col, 4),
			json_valid(col, 8)
		FROM t WHERE id = 1
	`)
	if err != nil || len(qrSelf.Rows) != 1 {
		t.Fatalf("RawGo JSONB self-query failed: %+v err=%v", qrSelf, err)
	}
	gotSelf := rowsToStrings(qrSelf)[0]
	wantSelf := []string{
		"blob",
		`{"a":[1,true,"hi"]}`,
		"hi",
		"blob",
		`[1,true,"hi"]`,
		`[1,true,"hi"]`,
		"1",
		"0", // 1-arg json_valid defaults to RFC-8259 text only (flags=1), returning 0 on BLOB!
		"1", // flags=4 -> JSONB valid!
		"1", // flags=8 -> strict canonical JSONB valid!
	}
	if !reflect.DeepEqual(gotSelf, wantSelf) {
		t.Fatalf("RawGo JSONB semantics mismatch:\ngot:  %v\nwant: %v", gotSelf, wantSelf)
	}

	// Verify JSON5 flags (flags=2 and flags=6) + jsonb_insert / jsonb_replace / jsonb_remove / multi-path jsonb_extract
	qrFlagsAndMut, err := engA.Query(ctx, `
		SELECT
			json_valid('{unquoted: ''single'', list: [1, 2,], /* comment */ hex: 0x10}', 1),
			json_valid('{unquoted: ''single'', list: [1, 2,], /* comment */ hex: 0x10}', 2),
			json_valid(col, 5),
			json_valid(col, 6),
			json(jsonb_extract(col, '$.a[0]', '$.a[2]')),
			json(jsonb_remove(jsonb_replace(jsonb_insert(col, '$.b', 99), '$.a[0]', 77), '$.a[1]'))
		FROM t WHERE id = 1
	`)
	if err != nil {
		t.Fatalf("JSON5 & JSONB mutators query: %v", err)
	}
	wantFlagsMut := []string{"0", "1", "1", "1", `[1,"hi"]`, `{"a":[77,"hi"],"b":99}`}
	if got := rowsToStrings(qrFlagsAndMut)[0]; !reflect.DeepEqual(got, wantFlagsMut) {
		t.Fatalf("JSON5 / mutators got %v, want %v", got, wantFlagsMut)
	}

	// Verify json_type, json_array_length, json_each, and json_tree directly over binary JSONB BLOBs!
	qrTreeEach, err := engA.Query(ctx, `
		SELECT
			json_type(t.col, '$.scores'),
			json_array_length(t.col, '$.scores'),
			(SELECT sum(CAST(e.value AS INTEGER)) FROM json_each(t.col, '$.scores') e),
			(SELECT count(*) FROM json_tree(t.col))
		FROM t WHERE id = 2
	`)
	if err != nil {
		t.Fatalf("json_each/json_tree over JSONB failed: %v", err)
	}
	if got := rowsToStrings(qrTreeEach)[0]; !reflect.DeepEqual(got, []string{"array", "4", "100", "9"}) {
		t.Fatalf("json_each/json_tree over JSONB got %v, want [array 4 100 9]", got)
	}

	if err := engA.Close(); err != nil {
		t.Fatalf("engA.Close: %v", err)
	}

	if _, err := exec.LookPath("sqlite3"); err == nil {
		if ic, _ := runSQLite3CLI(t, rawgoToCPath, `PRAGMA integrity_check;`); ic != "ok" {
			t.Fatalf("/usr/bin/sqlite3 integrity_check = %q", ic)
		}
		if exec.Command("sqlite3", ":memory:", "SELECT json_valid('{}', 1);").Run() == nil {
			// Exact assertion requested in prompt (requires host SQLite >= 3.45.0 with JSONB & 2-arg json_valid):
			outRow1, ran := runSQLite3CLI(t, rawgoToCPath,
				`SELECT json(col), json_extract(col, '$.a[2]'), json_valid(col, 4) FROM t WHERE id = 1;`)
			if !ran || outRow1 != `{"a":[1,true,"hi"]}|hi|1` {
				t.Fatalf("/usr/bin/sqlite3 reading RawGo JSONB row 1 = %q, want %q", outRow1, `{"a":[1,true,"hi"]}|hi|1`)
			}
			outRow2, _ := runSQLite3CLI(t, rawgoToCPath,
				`SELECT json(col), json_valid(col, 4), json_valid(col, 8) FROM t WHERE id = 2;`)
			if outRow2 != `{"user":"ada","scores":[10,20,30,40],"esc":"line1\nline2","active":true}|1|1` {
				t.Fatalf("/usr/bin/sqlite3 reading RawGo JSONB row 2 = %q", outRow2)
			}
			outRow3, _ := runSQLite3CLI(t, rawgoToCPath,
				`SELECT json(col), json_valid(col, 4) FROM t WHERE id = 3;`)
			if outRow3 != `{"keep":1,"nested":{"x":1,"y":20,"z":30}}|1` {
				t.Fatalf("/usr/bin/sqlite3 reading RawGo JSONB row 3 = %q", outRow3)
			}

			// 3. Direction B: Create JSONB rows using `/usr/bin/sqlite3` -> Read & query in RawGo SQLite!
			cToRawgoPath := filepath.Join(dir, "sqlite3_to_rawgo_jsonb.db")
			_, ranCreate := runSQLite3CLI(t, cToRawgoPath, `
				CREATE TABLE c_docs (id INTEGER PRIMARY KEY, doc BLOB NOT NULL);
				INSERT INTO c_docs VALUES
					(1, jsonb('{"service":"ledger","ok":true,"latencies":[12.5, 19.25, 7],"meta":{"region":"us-west","retries":0}}')),
					(2, jsonb_object('escaped', 'quote:" slash:\ tab:' || char(9), 'neg', -9999999999, 'nil', null));
			`)
			if !ranCreate {
				t.Fatalf("failed to create c_docs with /usr/bin/sqlite3")
			}

			engB, err := OpenEngine(cToRawgoPath)
			if err != nil {
				t.Fatalf("OpenEngine B (from sqlite3 JSONB DB): %v", err)
			}
			defer engB.Close()

			qrFromC, err := engB.Query(ctx, `
				SELECT
					typeof(doc),
					json(doc),
					jsonb_extract(doc, '$.service'),
					doc ->> '$.latencies[#-1]',
					doc -> '$.meta',
					json_extract(doc, '$.meta.region'),
					json_valid(doc, 4),
					json_array_length(doc, '$.latencies')
				FROM c_docs WHERE id = 1
			`)
			if err != nil || len(qrFromC.Rows) != 1 {
				t.Fatalf("RawGo reading /usr/bin/sqlite3 JSONB failed: %+v err=%v", qrFromC, err)
			}
			wantFromC := []string{
				"blob",
				`{"service":"ledger","ok":true,"latencies":[12.5,19.25,7],"meta":{"region":"us-west","retries":0}}`,
				"ledger",
				"7",
				`{"region":"us-west","retries":0}`,
				"us-west",
				"1",
				"3",
		}
		if got := rowsToStrings(qrFromC)[0]; !reflect.DeepEqual(got, wantFromC) {
			t.Fatalf("RawGo reading /usr/bin/sqlite3 JSONB row 1:\ngot:  %v\nwant: %v", got, wantFromC)
		}

		qrFromC2, err := engB.Query(ctx, `
			SELECT doc ->> '$.neg', json_type(doc, '$.nil'), json_valid(doc, 4)
			FROM c_docs WHERE id = 2
		`)
		if err != nil {
			t.Fatalf("RawGo reading /usr/bin/sqlite3 JSONB row 2: %v", err)
		}
		if got := rowsToStrings(qrFromC2)[0]; !reflect.DeepEqual(got, []string{"-9999999999", "null", "1"}) {
			t.Fatalf("RawGo reading /usr/bin/sqlite3 JSONB row 2 got %v", got)
		}
		}
	}
}

func TestV090DatabaseSQLDriverAndConvertAutoVacuumOnPopulatedDB(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "v090_convert_and_sql.db")

	db, err := Open(dbPath)
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	defer db.Close()

	if _, err := db.ExecContext(ctx, `
		CREATE TABLE docs (id INTEGER PRIMARY KEY, k INTEGER, payload BLOB NOT NULL);
		CREATE INDEX idx_docs_k ON docs(k);
	`); err != nil {
		t.Fatalf("DDL: %v", err)
	}

	pad := strings.Repeat("D", 1800)
	for i := 1; i <= 80; i++ {
		raw := fmt.Sprintf(`{"idx":%d,"tag":"t-%02d","pad":%q}`, i, i%10, pad)
		if _, err := db.ExecContext(ctx, `INSERT INTO docs VALUES (?, ?, jsonb(?))`, i, i%10, raw); err != nil {
			t.Fatalf("insert %d: %v", i, err)
		}
	}

	// Convert populated NONE database -> INCREMENTAL auto-vacuum mode in-place!
	if _, err := db.ExecContext(ctx, `PRAGMA auto_vacuum = INCREMENTAL;`); err != nil {
		t.Fatalf("PRAGMA auto_vacuum = INCREMENTAL on populated DB: %v", err)
	}
	var avMode int
	if err := db.QueryRowContext(ctx, `PRAGMA auto_vacuum;`).Scan(&avMode); err != nil || avMode != 2 {
		t.Fatalf("expected auto_vacuum = 2, got %d err=%v", avMode, err)
	}

	// Delete 75% of rows and run PRAGMA incremental_vacuum via database/sql
	if _, err := db.ExecContext(ctx, `DELETE FROM docs WHERE id > 20;`); err != nil {
		t.Fatalf("DELETE: %v", err)
	}
	if _, err := db.ExecContext(ctx, `PRAGMA incremental_vacuum;`); err != nil {
		t.Fatalf("PRAGMA incremental_vacuum: %v", err)
	}

	var freeCnt int
	if err := db.QueryRowContext(ctx, `PRAGMA freelist_count;`).Scan(&freeCnt); err != nil || freeCnt != 0 {
		t.Fatalf("expected freelist_count = 0, got %d err=%v", freeCnt, err)
	}

	// Query JSONB + sqlite_dbpage via standard database/sql Scan
	var extractedTag string
	var validJSONB int
	if err := db.QueryRowContext(ctx, `
		SELECT jsonb_extract(payload, '$.tag'), json_valid(payload, 4)
		FROM docs WHERE id = 7
	`).Scan(&extractedTag, &validJSONB); err != nil {
		t.Fatalf("QueryRow JSONB: %v", err)
	}
	if extractedTag != "t-07" || validJSONB != 1 {
		t.Fatalf("got (%q, %d), want (t-07, 1)", extractedTag, validJSONB)
	}

	var p1Raw []byte
	if err := db.QueryRowContext(ctx, `SELECT data FROM sqlite_dbpage WHERE pgno = 1`).Scan(&p1Raw); err != nil || len(p1Raw) != 4096 {
		t.Fatalf("sqlite_dbpage via database/sql len=%d err=%v", len(p1Raw), err)
	}

	if err := db.Close(); err != nil {
		t.Fatalf("db.Close: %v", err)
	}

	if _, err := exec.LookPath("sqlite3"); err == nil {
		if ic, ran := runSQLite3CLI(t, dbPath, "PRAGMA integrity_check;"); !ran || ic != "ok" {
			t.Fatalf("/usr/bin/sqlite3 integrity_check after populated auto_vacuum conversion = %q, want ok", ic)
		}
	}
}

// ============================================================================
// Test Helpers
// ============================================================================

func rowsToStrings(qr *QueryResult) [][]string {
	out := make([][]string, len(qr.Rows))
	for i, r := range qr.Rows {
		row := make([]string, len(r))
		for j, v := range r {
			if v.IsNull() {
				row[j] = "NULL"
			} else {
				row[j] = v.AsString()
			}
		}
		out[i] = row
	}
	return out
}

func firstColStrings(qr *QueryResult) []string {
	out := make([]string, len(qr.Rows))
	for i, r := range qr.Rows {
		if r[0].IsNull() {
			out[i] = "NULL"
		} else {
			out[i] = r[0].AsString()
		}
	}
	return out
}

func containsSubstring(lines []string, needle string) bool {
	for _, l := range lines {
		if strings.Contains(l, needle) {
			return true
		}
	}
	return false
}
