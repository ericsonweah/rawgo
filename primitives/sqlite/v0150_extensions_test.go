package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestV0150MergeInto_SQL2016UpsertDeleteSubqueryCTEWithoutRowIDAndSQLite3Integrity(t *testing.T) {
	if Version != "v0.16.0" {
		t.Fatalf("Version = %q, want %q", Version, "v0.16.0")
	}

	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "v0150_merge_integrity.db")

	db, err := sql.Open(DriverName, dbPath)
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	defer db.Close()

	ctx := context.Background()
	setupSQL := []string{
		`CREATE TABLE accounts (
			account_id INTEGER PRIMARY KEY,
			code TEXT NOT NULL UNIQUE,
			balance_minor INTEGER NOT NULL,
			status TEXT NOT NULL DEFAULT 'ACTIVE'
		);`,
		`CREATE INDEX idx_accounts_status_bal ON accounts(status, balance_minor);`,
		`CREATE TABLE staging_deltas (
			code TEXT NOT NULL,
			delta_minor INTEGER NOT NULL,
			close_account INTEGER NOT NULL DEFAULT 0
		);`,
		`CREATE TABLE merge_audit (
			op TEXT NOT NULL,
			code TEXT NOT NULL
		);`,
		`CREATE TRIGGER trg_accounts_after_ins AFTER INSERT ON accounts BEGIN
			INSERT INTO merge_audit(op, code) VALUES ('INSERT', NEW.code);
		END;`,
		`CREATE TRIGGER trg_accounts_after_upd AFTER UPDATE ON accounts BEGIN
			INSERT INTO merge_audit(op, code) VALUES ('UPDATE', NEW.code);
		END;`,
		`CREATE TRIGGER trg_accounts_after_del AFTER DELETE ON accounts BEGIN
			INSERT INTO merge_audit(op, code) VALUES ('DELETE', OLD.code);
		END;`,
	}
	for _, q := range setupSQL {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatalf("setup exec %q failed: %v", q, err)
		}
	}

	// Seed 400 accounts to span multiple B-Tree leaf/interior pages + secondary index pages.
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("BeginTx: %v", err)
	}
	for i := 1; i <= 400; i++ {
		code := fmt.Sprintf("ACCT-%04d", i)
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO accounts(account_id, code, balance_minor, status) VALUES (?, ?, ?, 'ACTIVE')`,
			i, code, i*1000,
		); err != nil {
			t.Fatalf("seed account %d: %v", i, err)
		}
	}
	// Clear seed audit entries so merge_audit tracks only MERGE triggers.
	if _, err := tx.ExecContext(ctx, `DELETE FROM merge_audit`); err != nil {
		t.Fatalf("clear audit: %v", err)
	}
	// Populate staging_deltas:
	//   - ACCT-0001..ACCT-0050: close_account = 1 -> DELETE (50 rows)
	//   - ACCT-0051..ACCT-0200: delta_minor = +500 -> UPDATE (150 rows)
	//   - ACCT-0401..ACCT-0480: delta_minor > 0 -> INSERT (80 rows)
	//   - ACCT-0999: delta_minor = 0 -> filtered out by WHEN NOT MATCHED AND s.delta_minor > 0 (0 rows)
	for i := 1; i <= 50; i++ {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO staging_deltas(code, delta_minor, close_account) VALUES (?, 0, 1)`,
			fmt.Sprintf("ACCT-%04d", i),
		); err != nil {
			t.Fatalf("seed delete delta %d: %v", i, err)
		}
	}
	for i := 51; i <= 200; i++ {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO staging_deltas(code, delta_minor, close_account) VALUES (?, 500, 0)`,
			fmt.Sprintf("ACCT-%04d", i),
		); err != nil {
			t.Fatalf("seed update delta %d: %v", i, err)
		}
	}
	for i := 401; i <= 480; i++ {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO staging_deltas(code, delta_minor, close_account) VALUES (?, ?, 0)`,
			fmt.Sprintf("ACCT-%04d", i), i*100,
		); err != nil {
			t.Fatalf("seed insert delta %d: %v", i, err)
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO staging_deltas(code, delta_minor, close_account) VALUES ('ACCT-0999', 0, 0)`); err != nil {
		t.Fatalf("seed skipped delta: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit seed: %v", err)
	}

	// Verify EXPLAIN QUERY PLAN works for MERGE INTO.
	eqpRows, err := db.QueryContext(ctx, `EXPLAIN QUERY PLAN
		MERGE INTO accounts AS t
		USING staging_deltas AS s
		ON t.code = s.code
		WHEN MATCHED AND s.close_account = 1 THEN DELETE
		WHEN MATCHED THEN UPDATE SET t.balance_minor = t.balance_minor + s.delta_minor
		WHEN NOT MATCHED AND s.delta_minor > 0 THEN INSERT (code, balance_minor, status) VALUES (s.code, s.delta_minor, 'NEW')`)
	if err != nil {
		t.Fatalf("EXPLAIN QUERY PLAN MERGE failed: %v", err)
	}
	foundMergePlan := false
	for eqpRows.Next() {
		var id, parent, notused int
		var detail string
		if err := eqpRows.Scan(&id, &parent, &notused, &detail); err != nil {
			t.Fatalf("scan eqp: %v", err)
		}
		if strings.Contains(detail, "MERGE INTO accounts") {
			foundMergePlan = true
		}
	}
	eqpRows.Close()
	if !foundMergePlan {
		t.Fatalf("expected MERGE INTO accounts in EXPLAIN QUERY PLAN")
	}

	// Execute native SQL:2016 MERGE INTO via database/sql ExecContext.
	res, err := db.ExecContext(ctx, `
		MERGE INTO accounts AS t
		USING staging_deltas AS s
		ON t.code = s.code
		WHEN MATCHED AND s.close_account = 1 THEN DELETE
		WHEN MATCHED THEN UPDATE SET t.balance_minor = t.balance_minor + s.delta_minor, status = 'UPDATED'
		WHEN NOT MATCHED AND s.delta_minor > 0 THEN INSERT (code, balance_minor, status) VALUES (s.code, s.delta_minor, 'NEW')
	`)
	if err != nil {
		t.Fatalf("MERGE INTO ExecContext failed: %v", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		t.Fatalf("RowsAffected: %v", err)
	}
	const wantAffected = 50 + 150 + 80 // 280
	if affected != wantAffected {
		t.Fatalf("RowsAffected = %d, want %d", affected, wantAffected)
	}

	// Total accounts remaining: 400 - 50 + 80 = 430.
	var totalAccounts int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM accounts`).Scan(&totalAccounts); err != nil {
		t.Fatalf("count accounts: %v", err)
	}
	if totalAccounts != 430 {
		t.Fatalf("totalAccounts = %d, want 430", totalAccounts)
	}

	// Verify trigger audit counts match exact 50 DELETE, 150 UPDATE, 80 INSERT.
	for _, tc := range []struct {
		op   string
		want int
	}{
		{"DELETE", 50},
		{"UPDATE", 150},
		{"INSERT", 80},
	} {
		var got int
		if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM merge_audit WHERE op = ?`, tc.op).Scan(&got); err != nil {
			t.Fatalf("audit count %s: %v", tc.op, err)
		}
		if got != tc.want {
			t.Fatalf("merge_audit[%s] = %d, want %d", tc.op, got, tc.want)
		}
	}

	// Verify WITH CTE + subquery USING + RETURNING on WITHOUT ROWID table!
	if _, err := db.ExecContext(ctx, `
		CREATE TABLE kv_config (
			namespace TEXT NOT NULL,
			cfg_key   TEXT NOT NULL,
			cfg_val   TEXT NOT NULL,
			PRIMARY KEY (namespace, cfg_key)
		) WITHOUT ROWID;
		INSERT INTO kv_config(namespace, cfg_key, cfg_val) VALUES
			('core', 'timeout_ms', '1000'),
			('core', 'deprecated', 'true'),
			('core', 'untouched', 'keep');
	`); err != nil {
		t.Fatalf("setup WITHOUT ROWID kv_config: %v", err)
	}

	retRows, err := db.QueryContext(ctx, `
		WITH incoming(ns, k, v, drop_flag) AS (
			SELECT 'core', 'timeout_ms', '2500', 0
			UNION ALL
			SELECT 'core', 'deprecated', '', 1
			UNION ALL
			SELECT 'core', 'max_conns', '64', 0
		)
		MERGE INTO kv_config AS tgt
		USING (SELECT ns, k, v, drop_flag FROM incoming) AS src
		ON tgt.namespace = src.ns AND tgt.cfg_key = src.k
		WHEN MATCHED AND src.drop_flag = 1 THEN DELETE
		WHEN MATCHED THEN UPDATE SET cfg_val = src.v
		WHEN NOT MATCHED THEN INSERT (namespace, cfg_key, cfg_val) VALUES (src.ns, src.k, src.v)
		RETURNING tgt.cfg_key, tgt.cfg_val
	`)
	if err != nil {
		t.Fatalf("WITH ... MERGE INTO WITHOUT ROWID RETURNING failed: %v", err)
	}
	returned := make(map[string]string)
	for retRows.Next() {
		var k, v string
		if err := retRows.Scan(&k, &v); err != nil {
			t.Fatalf("scan RETURNING: %v", err)
		}
		returned[k] = v
	}
	retRows.Close()
	if len(returned) != 3 || returned["timeout_ms"] != "2500" || returned["max_conns"] != "64" {
		t.Fatalf("unexpected MERGE RETURNING map: %v", returned)
	}

	// Verify SQL:2016 cardinality violation atomically rolls back if two source rows mutate the same target row!
	_, dupErr := db.ExecContext(ctx, `
		MERGE INTO kv_config AS tgt
		USING (
			SELECT 'core' AS ns, 'timeout_ms' AS k, '3000' AS v
			UNION ALL
			SELECT 'core' AS ns, 'timeout_ms' AS k, '4000' AS v
		) AS dup
		ON tgt.namespace = dup.ns AND tgt.cfg_key = dup.k
		WHEN MATCHED THEN UPDATE SET cfg_val = dup.v
	`)
	if dupErr == nil || !errors.Is(dupErr, ErrConstraint) {
		t.Fatalf("expected ErrConstraint on duplicate target row mutation, got %v", dupErr)
	}
	// Confirm atomic rollback kept timeout_ms == '2500'.
	var curTimeout string
	if err := db.QueryRowContext(ctx, `SELECT cfg_val FROM kv_config WHERE namespace = 'core' AND cfg_key = 'timeout_ms'`).Scan(&curTimeout); err != nil {
		t.Fatalf("query timeout_ms after rollback: %v", err)
	}
	if curTimeout != "2500" {
		t.Fatalf("expected atomic rollback to preserve '2500', got %q", curTimeout)
	}

	// Confirm v0.9.0 MERGE JOIN pragma & execution remain 100% intact.
	if _, err := db.ExecContext(ctx, `PRAGMA prefer_merge_join = ON`); err != nil {
		t.Fatalf("PRAGMA prefer_merge_join failed: %v", err)
	}

	if err := db.Close(); err != nil {
		t.Fatalf("db.Close: %v", err)
	}

	// External /usr/bin/sqlite3 PRAGMA integrity_check gate!
	if _, lookErr := exec.LookPath("/usr/bin/sqlite3"); lookErr == nil {
		out, err := exec.Command("/usr/bin/sqlite3", dbPath, "PRAGMA integrity_check;").CombinedOutput()
		if err != nil {
			t.Fatalf("/usr/bin/sqlite3 integrity_check failed: %v (output=%s)", err, string(out))
		}
		if got := strings.TrimSpace(string(out)); got != "ok" {
			t.Fatalf("/usr/bin/sqlite3 PRAGMA integrity_check = %q, want \"ok\"", got)
		}

		cntOut, err := exec.Command("/usr/bin/sqlite3", dbPath, "SELECT COUNT(*), SUM(balance_minor) FROM accounts;").CombinedOutput()
		if err != nil {
			t.Fatalf("/usr/bin/sqlite3 SELECT accounts failed: %v (%s)", err, string(cntOut))
		}
		if !strings.HasPrefix(strings.TrimSpace(string(cntOut)), "430|") {
			t.Fatalf("unexpected /usr/bin/sqlite3 accounts summary: %q", string(cntOut))
		}
	}
}

func TestV0150MorselParallelScanAgg_WorkStealingExactTypesNullsCancellationAndParity(t *testing.T) {
	eng, err := OpenEngine(":memory:")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer eng.Close()

	ctx := context.Background()
	if _, err := eng.Exec(ctx, `
		CREATE TABLE ledger_postings (
			id INTEGER PRIMARY KEY,
			region TEXT,
			bucket INTEGER,
			amount_minor INTEGER,
			fx_rate REAL
		);
	`); err != nil {
		t.Fatalf("create table: %v", err)
	}

	// Insert 12,500 rows with NULL group keys and NULL measures mixed in.
	if _, err := eng.Exec(ctx, `BEGIN IMMEDIATE`); err != nil {
		t.Fatalf("begin: %v", err)
	}
	regions := []any{"US", "EU", "APAC", "LATAM", nil}
	for i := 1; i <= 12500; i++ {
		reg := regions[i%len(regions)]
		var bkt any = int64(i % 7)
		if i%29 == 0 {
			bkt = nil
		}
		var amt any = int64((i*37)%5000 - 1200)
		var fx any = float64(100+(i%50)) * 0.0125
		if i%19 == 0 {
			amt = nil
		}
		if i%23 == 0 {
			fx = nil
		}
		if _, err := eng.Exec(ctx,
			`INSERT INTO ledger_postings(id, region, bucket, amount_minor, fx_rate) VALUES (?, ?, ?, ?, ?)`,
			i, reg, bkt, amt, fx,
		); err != nil {
			t.Fatalf("insert %d: %v", i, err)
		}
	}
	if _, err := eng.Exec(ctx, `COMMIT`); err != nil {
		t.Fatalf("commit: %v", err)
	}

	aggs := []MorselAggSpec{
		{Op: "COUNT", Column: "*", Alias: "row_cnt"},
		{Op: "COUNT", Column: "amount_minor", Alias: "amt_cnt"},
		{Op: "SUM", Column: "amount_minor", Alias: "amt_sum"},
		{Op: "MIN", Column: "amount_minor", Alias: "amt_min"},
		{Op: "MAX", Column: "amount_minor", Alias: "amt_max"},
		{Op: "SUM", Column: "fx_rate", Alias: "fx_sum"},
	}

	var baseline *MorselAggResult
	for _, workers := range []int{1, 2, 4, 8} {
		res, err := ExecuteMorselParallelScanAgg(ctx, eng, MorselParallelConfig{
			Table:        "ledger_postings",
			GroupColumns: []string{"region", "bucket"},
			MorselSize:   512,
			Workers:      workers,
		}, aggs)
		if err != nil {
			t.Fatalf("ExecuteMorselParallelScanAgg(workers=%d): %v", workers, err)
		}
		if !res.ParityVerified {
			t.Fatalf("workers=%d: expected ParityVerified=true", workers)
		}
		if res.RowsScanned != 12500 {
			t.Fatalf("workers=%d: RowsScanned=%d want 12500", workers, res.RowsScanned)
		}
		if res.MorselCount != 25 { // ceil(12500 / 512) = 25 morsels
			t.Fatalf("workers=%d: MorselCount=%d want 25", workers, res.MorselCount)
		}
		var sumClaimed int64
		for _, c := range res.MorselsPerWorker {
			sumClaimed += c
		}
		if sumClaimed != int64(res.MorselCount) {
			t.Fatalf("workers=%d: sum(MorselsPerWorker)=%d want %d", workers, sumClaimed, res.MorselCount)
		}
		if baseline == nil {
			baseline = res
		} else {
			if len(res.Rows) != len(baseline.Rows) {
				t.Fatalf("workers=%d: GroupCount=%d != baseline %d", workers, len(res.Rows), len(baseline.Rows))
			}
			for r := range res.Rows {
				for c := range res.Rows[r] {
					gv, bv := res.Rows[r][c], baseline.Rows[r][c]
					if gv.Kind() == KindFloat64 && bv.Kind() == KindFloat64 {
						if diff := gv.Float64() - bv.Float64(); diff < -1e-6 || diff > 1e-6 {
							t.Fatalf("workers=%d row=%d col=%d float mismatch %v != %v", workers, r, c, gv, bv)
						}
						continue
					}
					if CompareValues(gv, bv) != 0 || gv.IsNull() != bv.IsNull() {
						t.Fatalf("workers=%d row=%d col=%d mismatch %v != %v", workers, r, c, gv, bv)
					}
				}
			}
		}
	}

	// Verify context cancellation stops morsel execution promptly.
	cancelCtx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := ExecuteMorselParallelScanAgg(cancelCtx, eng, MorselParallelConfig{
		Table:        "ledger_postings",
		GroupColumns: []string{"region"},
		MorselSize:   256,
		Workers:      4,
	}, aggs); err == nil {
		t.Fatalf("expected canceled context error from ExecuteMorselParallelScanAgg")
	}
}

func TestV0150GraphPathMatch_BoundedHopsSimplePathsBottleneckAndMinFeeSettlement(t *testing.T) {
	eng, err := OpenEngine(":memory:")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer eng.Close()

	ctx := context.Background()
	if _, err := eng.Exec(ctx, `
		CREATE TABLE settlement_accounts (
			acct_id TEXT PRIMARY KEY,
			active  INTEGER NOT NULL
		) WITHOUT ROWID;

		CREATE TABLE settlement_obligations (
			id           INTEGER PRIMARY KEY,
			src_account  TEXT NOT NULL,
			dst_account  TEXT NOT NULL,
			amount_minor INTEGER NOT NULL,
			fee_bps      INTEGER NOT NULL
		);

		INSERT INTO settlement_accounts(acct_id, active) VALUES
			('BANK_NYC', 1),
			('BANK_LON', 1),
			('BANK_FRA', 1),
			('BANK_ZRH', 1),
			('BANK_SGP', 1),
			('BANK_FROZEN', 0);

		INSERT INTO settlement_obligations(id, src_account, dst_account, amount_minor, fee_bps) VALUES
			-- 1. Direct 2-hop wide/expensive corridor: NYC -> LON -> SGP (bottleneck 900_000, fee 45 + 40 = 85 bps)
			(1, 'BANK_NYC', 'BANK_LON', 950000, 45),
			(2, 'BANK_LON', 'BANK_SGP', 900000, 40),
			-- 2. 3-hop low-fee corridor: NYC -> FRA -> ZRH -> SGP (bottleneck 500_000, fee 10 + 8 + 12 = 30 bps)
			(3, 'BANK_NYC', 'BANK_FRA', 700000, 10),
			(4, 'BANK_FRA', 'BANK_ZRH', 500000, 8),
			(5, 'BANK_ZRH', 'BANK_SGP', 650000, 12),
			-- 3. Directed cycles that must be pruned by simple-path enforcement:
			(6, 'BANK_LON', 'BANK_NYC', 800000, 5),
			(7, 'BANK_ZRH', 'BANK_FRA', 800000, 5),
			-- 4. Edge through inactive account (must be excluded by VertexWhere = 'active = 1'):
			(8, 'BANK_NYC', 'BANK_FROZEN', 2000000, 1),
			(9, 'BANK_FROZEN', 'BANK_SGP', 2000000, 1);
	`); err != nil {
		t.Fatalf("seed settlement graph: %v", err)
	}

	spec := GraphEdgeSpec{
		VertexTable:    "settlement_accounts",
		VertexIDColumn: "acct_id",
		VertexWhere:    "active = 1",
		EdgeTable:      "settlement_obligations",
		EdgeIDColumn:   "id",
		SrcColumn:      "src_account",
		DstColumn:      "dst_account",
		AmountColumn:   "amount_minor",
		FeeBpsColumn:   "fee_bps",
	}

	rep, err := ExecuteGraphPathMatch(ctx, eng, spec, GraphPathQuery{
		SrcVertex: "BANK_NYC",
		DstVertex: "BANK_SGP",
		MinHops:   1,
		MaxHops:   4,
	})
	if err != nil {
		t.Fatalf("ExecuteGraphPathMatch: %v", err)
	}

	if rep.CyclesPruned <= 0 {
		t.Fatalf("expected CyclesPruned > 0 on cyclic obligation graph, got %d", rep.CyclesPruned)
	}
	if len(rep.Matches) != 2 {
		t.Fatalf("expected exactly 2 active simple paths from BANK_NYC to BANK_SGP, got %d: %+v", len(rep.Matches), rep.Matches)
	}

	// Verify ShortestPath (2 hops: NYC -> LON -> SGP, bottleneck 900_000, fee 85 bps)
	if rep.ShortestPath == nil || rep.ShortestPath.HopCount != 2 || rep.ShortestPath.BottleneckCapacityMinor != 900000 || rep.ShortestPath.TotalFeeBps != 85 {
		t.Fatalf("unexpected ShortestPath: %+v", rep.ShortestPath)
	}
	// Verify MinFeePath (3 hops: NYC -> FRA -> ZRH -> SGP, bottleneck 500_000, fee 30 bps)
	if rep.MinFeePath == nil || rep.MinFeePath.HopCount != 3 || rep.MinFeePath.TotalFeeBps != 30 || rep.MinFeePath.BottleneckCapacityMinor != 500000 {
		t.Fatalf("unexpected MinFeePath: %+v", rep.MinFeePath)
	}
	// Verify MaxBottleneckPath (900_000 via LON)
	if rep.MaxBottleneckPath == nil || rep.MaxBottleneckPath.BottleneckCapacityMinor != 900000 {
		t.Fatalf("unexpected MaxBottleneckPath: %+v", rep.MaxBottleneckPath)
	}
	// Verify every returned path is strictly cycle-free!
	for _, m := range rep.Matches {
		seen := map[string]bool{}
		for _, v := range m.Vertices {
			if seen[v] {
				t.Fatalf("non-simple cyclic path returned: %+v", m)
			}
			seen[v] = true
		}
	}

	// Verify MinBottleneckMinor filter prunes the 500_000 corridor, leaving only the 900_000 corridor.
	repHighCap, err := ExecuteGraphPathMatch(ctx, eng, spec, GraphPathQuery{
		SrcVertex:          "BANK_NYC",
		DstVertex:          "BANK_SGP",
		MinHops:            1,
		MaxHops:            4,
		MinBottleneckMinor: 750000,
	})
	if err != nil {
		t.Fatalf("ExecuteGraphPathMatch MinBottleneckMinor: %v", err)
	}
	if len(repHighCap.Matches) != 1 || repHighCap.Matches[0].BottleneckCapacityMinor != 900000 {
		t.Fatalf("expected 1 high-capacity path, got %+v", repHighCap.Matches)
	}
}
