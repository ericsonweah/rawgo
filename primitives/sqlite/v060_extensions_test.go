package sqlite

import (
	"context"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"strings"
	"testing"
)

func queryEQPDetails(t *testing.T, eng *Engine, sqlText string, args ...any) []string {
	t.Helper()
	qr, err := eng.Query(context.Background(), "EXPLAIN QUERY PLAN "+sqlText, args...)
	if err != nil {
		t.Fatalf("EXPLAIN QUERY PLAN %s failed: %v", sqlText, err)
	}
	out := make([]string, len(qr.Rows))
	for i, r := range qr.Rows {
		out[i] = r[3].AsString()
	}
	return out
}

func formatEngineRowsPipe(qr *QueryResult) string {
	lines := make([]string, len(qr.Rows))
	for i, r := range qr.Rows {
		cols := make([]string, len(r))
		for j, v := range r {
			if v.IsNull() {
				cols[j] = ""
			} else if v.Kind() == KindFloat64 {
				// Match SQLite CLI formatting for clean decimal floats.
				f := v.Float64()
				if f == math.Trunc(f) {
					cols[j] = fmt.Sprintf("%.1f", f)
				} else {
					cols[j] = fmt.Sprintf("%g", f)
				}
			} else {
				cols[j] = v.AsString()
			}
		}
		lines[i] = strings.Join(cols, "|")
	}
	return strings.Join(lines, "\n")
}

// ============================================================================
// 1. Partial Indexes (UNIQUE & Non-Unique, DML Transitions, Implication Rules)
// ============================================================================

func TestV060PartialIndexes_UniqueDMLImplicationAndSQLite3Parity(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "v060_partial.db")

	eng, err := OpenEngine(dbPath)
	if err != nil {
		t.Fatalf("OpenEngine: %v", err)
	}
	defer eng.Close()

	if Version != "v0.16.0" {
		t.Fatalf("Version = %q, want v0.16.0", Version)
	}

	mustExecSQL(t, eng, `
		PRAGMA journal_mode = WAL;

		CREATE TABLE subscriptions (
			id INTEGER PRIMARY KEY,
			tenant_id INTEGER NOT NULL,
			email TEXT,
			status TEXT NOT NULL,
			deleted_at INTEGER,
			amount INTEGER NOT NULL,
			notes TEXT
		);

		-- Partial UNIQUE index on active rows
		CREATE UNIQUE INDEX idx_sub_active_email
			ON subscriptions(email)
			WHERE status = 'active';

		-- Partial UNIQUE index on non-deleted rows (IS NULL)
		CREATE UNIQUE INDEX idx_sub_live_tenant_email
			ON subscriptions(tenant_id, email)
			WHERE deleted_at IS NULL;

		-- Partial non-unique index on non-null emails (IS NOT NULL subsumption target)
		CREATE INDEX idx_sub_nonnull_email
			ON subscriptions(email)
			WHERE email IS NOT NULL;

		-- Partial non-unique index on high-value subscriptions (numeric inequality subsumption target)
		CREATE INDEX idx_sub_high_amount
			ON subscriptions(amount)
			WHERE amount > 1000;

		-- WITHOUT ROWID table with partial UNIQUE index
		CREATE TABLE wr_leases (
			ns TEXT NOT NULL,
			lease_id TEXT NOT NULL,
			holder TEXT NOT NULL,
			state TEXT NOT NULL,
			PRIMARY KEY (ns, lease_id)
		) WITHOUT ROWID;

		CREATE UNIQUE INDEX idx_wr_active_holder
			ON wr_leases(ns, holder)
			WHERE state = 'held';
	`)

	// 1. Duplicate inactive/deleted rows MUST succeed, while duplicate active/live rows fail with ErrConstraint!
	mustExecSQL(t, eng, `
		INSERT INTO subscriptions VALUES (1, 10, 'alice@rawgo.dev', 'inactive', 1700000100, 500,  'old-1');
		INSERT INTO subscriptions VALUES (2, 10, 'alice@rawgo.dev', 'inactive', 1700000200, 600,  'old-2');
		INSERT INTO subscriptions VALUES (3, 10, 'alice@rawgo.dev', 'active',   NULL,       2500, 'current');
		INSERT INTO subscriptions VALUES (4, 10, NULL,              'active',   NULL,       3200, 'anon-enterprise');
		INSERT INTO subscriptions VALUES (5, 20, 'bob@rawgo.dev',   'pending',  NULL,       800,  'trial');
	`)

	// Duplicate active email must fail idx_sub_active_email!
	if _, err := eng.Exec(ctx,
		`INSERT INTO subscriptions VALUES (6, 99, 'alice@rawgo.dev', 'active', 1700000300, 100, 'dup-active')`,
	); !errors.Is(err, ErrConstraint) {
		t.Fatalf("expected ErrConstraint on duplicate active email, got %v", err)
	}

	// Duplicate live (deleted_at IS NULL) (tenant_id, email) even when status != 'active' must fail idx_sub_live_tenant_email!
	if _, err := eng.Exec(ctx,
		`INSERT INTO subscriptions VALUES (6, 20, 'bob@rawgo.dev', 'paused', NULL, 100, 'dup-live')`,
	); !errors.Is(err, ErrConstraint) {
		t.Fatalf("expected ErrConstraint on duplicate deleted_at IS NULL row, got %v", err)
	}

	// DML UPDATE transitions into & out of partial predicates:
	// Transitioning inactive row 2 -> status = 'active' must fail while row 3 is active!
	if _, err := eng.Exec(ctx, `UPDATE subscriptions SET status = 'active' WHERE id = 2`); !errors.Is(err, ErrConstraint) {
		t.Fatalf("expected ErrConstraint updating inactive duplicate into active predicate, got %v", err)
	}

	// Transitioning row 3 OUT of active & live predicates frees 'alice@rawgo.dev' so row 2 can become active & live!
	mustExecSQL(t, eng, `
		UPDATE subscriptions SET status = 'archived', deleted_at = 1700000999 WHERE id = 3;
		UPDATE subscriptions SET status = 'active', deleted_at = NULL, amount = 4100 WHERE id = 2;
	`)

	// UPSERT targeting partial unique index:
	// Without matching WHERE clause on ON CONFLICT(email), SQLite rejects the UPSERT target!
	if _, err := eng.Exec(ctx, `
		INSERT INTO subscriptions(id, tenant_id, email, status, deleted_at, amount, notes)
		VALUES (10, 30, 'alice@rawgo.dev', 'active', 1700000500, 900, 'upsert-no-where')
		ON CONFLICT(email) DO UPDATE SET notes = 'bad'
	`); !errors.Is(err, ErrSyntax) {
		t.Fatalf("expected ErrSyntax when ON CONFLICT(email) omits partial index WHERE predicate, got %v", err)
	}

	// With matching WHERE status = 'active', UPSERT conflicts on row 2 and updates it cleanly!
	mustExecSQL(t, eng, `
		INSERT INTO subscriptions(id, tenant_id, email, status, deleted_at, amount, notes)
		VALUES (10, 30, 'alice@rawgo.dev', 'active', 1700000500, 999, 'upserted-active')
		ON CONFLICT(email) WHERE status = 'active'
		DO UPDATE SET amount = excluded.amount + subscriptions.amount, notes = excluded.notes;
	`)

	// Deleting active row 2 removes its partial index keys cleanly so a fresh active row can take 'alice@rawgo.dev'.
	mustExecSQL(t, eng, `
		DELETE FROM subscriptions WHERE id = 2;
		INSERT INTO subscriptions VALUES (11, 10, 'alice@rawgo.dev', 'active', NULL, 5099, 'reborn-active');
	`)

	// WITHOUT ROWID partial UNIQUE enforcement & transitions:
	mustExecSQL(t, eng, `
		INSERT INTO wr_leases VALUES ('prod', 'L1', 'worker-a', 'released');
		INSERT INTO wr_leases VALUES ('prod', 'L2', 'worker-a', 'released');
		INSERT INTO wr_leases VALUES ('prod', 'L3', 'worker-a', 'held');
	`)
	if _, err := eng.Exec(ctx, `INSERT INTO wr_leases VALUES ('prod', 'L4', 'worker-a', 'held')`); !errors.Is(err, ErrConstraint) {
		t.Fatalf("expected ErrConstraint on WITHOUT ROWID partial unique index, got %v", err)
	}
	mustExecSQL(t, eng, `
		UPDATE wr_leases SET state = 'released' WHERE ns = 'prod' AND lease_id = 'L3';
		UPDATE wr_leases SET state = 'held' WHERE ns = 'prod' AND lease_id = 'L2';
	`)

	// 2. Optimizer Partial Predicate Implication Rules:
	// (a) Exact match & conjunction inclusion -> uses idx_sub_active_email
	planActive := queryEQPDetails(t, eng, `SELECT id, notes FROM subscriptions WHERE email = 'alice@rawgo.dev' AND status = 'active'`)
	if len(planActive) != 1 || !strings.Contains(planActive[0], "idx_sub_active_email") {
		t.Fatalf("expected idx_sub_active_email when query implies status='active', got %v", planActive)
	}

	// Query NOT implying status='active' (e.g. status='inactive' or parameterized status=?) MUST NOT use idx_sub_active_email!
	planInactive := queryEQPDetails(t, eng, `SELECT id, notes FROM subscriptions WHERE email = 'alice@rawgo.dev' AND status = 'inactive'`)
	if len(planInactive) != 1 || strings.Contains(planInactive[0], "idx_sub_active_email") {
		t.Fatalf("must NOT use idx_sub_active_email for status='inactive', got %v", planInactive)
	}
	// Notice `email = 'alice@rawgo.dev'` DOES imply `email IS NOT NULL`, so idx_sub_nonnull_email IS valid here!
	if !strings.Contains(planInactive[0], "idx_sub_nonnull_email") {
		t.Fatalf("expected IS NOT NULL subsumption to pick idx_sub_nonnull_email, got %v", planInactive)
	}
	resInactive, err := eng.Query(ctx, `SELECT id FROM subscriptions WHERE email = 'alice@rawgo.dev' AND status = 'inactive' ORDER BY id`)
	if err != nil || len(resInactive.Rows) != 1 || resInactive.Rows[0][0].Int64() != 1 {
		t.Fatalf("inactive query got %+v err=%v, want [(1)]", resInactive, err)
	}

	// (b) IS NOT NULL subsumption: =, >, IN (non-nulls) imply `email IS NOT NULL`; IS NULL does NOT!
	planRangeNonNull := queryEQPDetails(t, eng, `SELECT id, notes FROM subscriptions WHERE email > 'a'`)
	if len(planRangeNonNull) != 1 || !strings.Contains(planRangeNonNull[0], "idx_sub_nonnull_email") {
		t.Fatalf("expected email > 'a' to imply email IS NOT NULL and use idx_sub_nonnull_email, got %v", planRangeNonNull)
	}
	planIsNull := queryEQPDetails(t, eng, `SELECT id, notes FROM subscriptions WHERE email IS NULL`)
	if len(planIsNull) != 1 || strings.Contains(planIsNull[0], "idx_sub_") {
		t.Fatalf("email IS NULL must fall back to SCAN subscriptions, got %v", planIsNull)
	}
	resNull, err := eng.Query(ctx, `SELECT id FROM subscriptions WHERE email IS NULL`)
	if err != nil || len(resNull.Rows) != 1 || resNull.Rows[0][0].Int64() != 4 {
		t.Fatalf("email IS NULL query got %+v err=%v, want [(4)]", resNull, err)
	}

	// (c) Numeric inequality subsumption (`amount > 1000`):
	// `amount > 2000`, `amount >= 1001`, `amount = 5099` all imply `amount > 1000`!
	for _, impliedSQL := range []string{
		`SELECT id, notes FROM subscriptions WHERE amount > 2000`,
		`SELECT id, notes FROM subscriptions WHERE amount >= 1001`,
		`SELECT id, notes FROM subscriptions WHERE amount = 5099`,
	} {
		pl := queryEQPDetails(t, eng, impliedSQL)
		if len(pl) != 1 || !strings.Contains(pl[0], "idx_sub_high_amount") {
			t.Fatalf("expected %q to imply amount > 1000 and use idx_sub_high_amount, got %v", impliedSQL, pl)
		}
	}
	// `amount > 500`, `amount >= 1000` (boundary 1000 does NOT satisfy > 1000!), and `amount > ?` MUST NOT use idx_sub_high_amount!
	for _, notImpliedSQL := range []string{
		`SELECT id, notes FROM subscriptions WHERE amount > 500`,
		`SELECT id, notes FROM subscriptions WHERE amount >= 1000`,
		`SELECT id, notes FROM subscriptions WHERE amount > ?`,
	} {
		var args []any
		if strings.Contains(notImpliedSQL, "?") {
			args = []any{5000}
		}
		pl := queryEQPDetails(t, eng, notImpliedSQL, args...)
		if len(pl) != 1 || strings.Contains(pl[0], "idx_sub_high_amount") {
			t.Fatalf("expected %q NOT to use idx_sub_high_amount, got %v", notImpliedSQL, pl)
		}
	}
	// Verify full-range query (`amount > 500`) returns ALL matching rows including 600 and 800!
	resGt500, err := eng.Query(ctx, `SELECT id, amount FROM subscriptions WHERE amount > 500 ORDER BY id`)
	if err != nil || len(resGt500.Rows) != 4 {
		t.Fatalf("WHERE amount > 500 returned %+v err=%v, want 4 rows (ids 3,4,5,11)", resGt500, err)
	}

	// 3. ANALYZE + BackupTo / VACUUM INTO + InspectFile + /usr/bin/sqlite3 PRAGMA integrity_check!
	mustExecSQL(t, eng, `ANALYZE;`)
	snapPath := filepath.Join(dir, "v060_partial_vacuum.db")
	mustExecSQL(t, eng, `VACUUM INTO ?`, snapPath)

	msgs, err := eng.IntegrityCheck()
	if err != nil || len(msgs) != 1 || msgs[0] != "ok" {
		t.Fatalf("IntegrityCheck = %v, %v", msgs, err)
	}
	if err := eng.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	for _, checkPath := range []string{dbPath, snapPath} {
		rep, err := InspectFile(checkPath)
		if err != nil {
			t.Fatalf("InspectFile(%s): %v", checkPath, err)
		}
		if !rep.IntegrityOK {
			t.Fatalf("InspectFile(%s) IntegrityOK=false: %v", checkPath, rep.IntegrityMessages)
		}
		partialFound := map[string]string{}
		for _, ir := range rep.Indexes {
			if ir.Partial {
				partialFound[ir.Name] = ir.WhereSQL
			}
		}
		if partialFound["idx_sub_active_email"] != "status = 'active'" {
			t.Fatalf("InspectFile partial index WhereSQL = %v", partialFound)
		}
		if partialFound["idx_sub_high_amount"] != "amount > 1000" {
			t.Fatalf("InspectFile partial index WhereSQL = %v", partialFound)
		}

		if icOut, ran := runSQLite3CLI(t, checkPath, "PRAGMA integrity_check;"); ran {
			if icOut != "ok" {
				t.Fatalf("/usr/bin/sqlite3 PRAGMA integrity_check on %s = %q, want ok", checkPath, icOut)
			}
			cliRows, _ := runSQLite3CLI(t, checkPath,
				"SELECT id, email, status, amount FROM subscriptions WHERE status = 'active' ORDER BY id;")
			wantRows := "4||active|3200\n11|alice@rawgo.dev|active|5099"
			if strings.ReplaceAll(cliRows, "\r\n", "\n") != wantRows {
				t.Fatalf("sqlite3 CLI active rows = %q, want %q", cliRows, wantRows)
			}
		}
	}
}

// ============================================================================
// 2. Expression Indexes & Validation Rules
// ============================================================================

func TestV060ExpressionIndexes_ValidationAlterAndSQLite3Parity(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "v060_expr_idx.db")

	eng, err := OpenEngine(dbPath)
	if err != nil {
		t.Fatalf("OpenEngine: %v", err)
	}
	defer eng.Close()

	mustExecSQL(t, eng, `
		CREATE TABLE accounts (
			id INTEGER PRIMARY KEY,
			email TEXT NOT NULL,
			unit_price INTEGER NOT NULL,
			qty INTEGER NOT NULL,
			meta TEXT NOT NULL,
			active INTEGER NOT NULL DEFAULT 1
		);
		CREATE TABLE other_tbl (x INTEGER);
	`)

	// 1. Reject invalid index expressions & invalid partial index WHERE predicates!
	invalidIndexDDLs := []string{
		`CREATE INDEX bad_param_col ON accounts(LOWER(email) || ?);`,
		`CREATE INDEX bad_param_where ON accounts(email) WHERE active = ?;`,
		`CREATE INDEX bad_subq_col ON accounts((SELECT 1));`,
		`CREATE INDEX bad_subq_in ON accounts(email) WHERE id IN (SELECT x FROM other_tbl);`,
		`CREATE INDEX bad_agg_col ON accounts(SUM(unit_price));`,
		`CREATE INDEX bad_agg_where ON accounts(email) WHERE COUNT(*) > 0;`,
		`CREATE INDEX bad_win_col ON accounts((ROW_NUMBER() OVER ()));`,
		`CREATE INDEX bad_nondet ON accounts(RANDOM());`,
		`CREATE INDEX bad_other_tbl ON accounts(email) WHERE other_tbl.x = 1;`,
		`CREATE INDEX bad_dot_expr ON accounts(LOWER(accounts.email));`,
	}
	for _, badDDL := range invalidIndexDDLs {
		if _, err := eng.Exec(ctx, badDDL); err == nil {
			t.Fatalf("expected validation error for invalid index DDL %q, got nil", badDDL)
		}
	}

	// 2. Create case-insensitive UNIQUE expression index, arithmetic expression index, and JSON partial expression index!
	mustExecSQL(t, eng, `
		CREATE UNIQUE INDEX idx_email_ci ON accounts(LOWER(email));
		CREATE INDEX idx_line_total ON accounts((unit_price * qty));
		CREATE INDEX idx_active_tier ON accounts(json_extract(meta, '$.tier')) WHERE active = 1;

		INSERT INTO accounts VALUES
			(1, 'Alice@Example.com', 250, 4,  '{"tier":"gold"}',   1),
			(2, 'Bob@Example.com',   100, 3,  '{"tier":"silver"}', 1),
			(3, 'Carol@Example.com', 900, 10, '{"tier":"gold"}',   0);
	`)

	// Case-insensitive duplicate email MUST fail with ErrConstraint!
	if _, err := eng.Exec(ctx,
		`INSERT INTO accounts VALUES (4, 'alice@example.com', 50, 1, '{"tier":"free"}', 1)`,
	); !errors.Is(err, ErrConstraint) {
		t.Fatalf("expected ErrConstraint on case-insensitive expression UNIQUE index, got %v", err)
	}

	// Verify optimizer selects idx_email_ci, idx_line_total, and idx_active_tier!
	eqpEmail := queryEQPDetails(t, eng, `SELECT id, email FROM accounts WHERE LOWER(email) = 'alice@example.com'`)
	if len(eqpEmail) != 1 || eqpEmail[0] != "SEARCH accounts USING INDEX idx_email_ci (<expr>=?)" {
		t.Fatalf("expected SEARCH accounts USING INDEX idx_email_ci (<expr>=?), got %v", eqpEmail)
	}
	resEmail, err := eng.Query(ctx, `SELECT id, email FROM accounts WHERE LOWER(email) = ?`, "alice@example.com")
	if err != nil || len(resEmail.Rows) != 1 || resEmail.Rows[0][0].Int64() != 1 {
		t.Fatalf("LOWER(email) lookup failed: %+v err=%v", resEmail, err)
	}

	eqpArith := queryEQPDetails(t, eng, `SELECT id FROM accounts WHERE unit_price * qty >= 1000 ORDER BY unit_price * qty ASC`)
	if len(eqpArith) != 1 || eqpArith[0] != "SEARCH accounts USING INDEX idx_line_total (<expr>>=?)" {
		t.Fatalf("expected arithmetic expression index range search with covered order, got %v", eqpArith)
	}
	resArith, err := eng.Query(ctx, `SELECT id FROM accounts WHERE unit_price * qty >= 1000 ORDER BY unit_price * qty ASC`)
	if err != nil || len(resArith.Rows) != 2 || resArith.Rows[0][0].Int64() != 1 || resArith.Rows[1][0].Int64() != 3 {
		t.Fatalf("arithmetic expression range query got %+v err=%v, want [1, 3]", resArith, err)
	}

	eqpJSON := queryEQPDetails(t, eng, `SELECT id FROM accounts WHERE json_extract(meta, '$.tier') = 'gold' AND active = 1`)
	if len(eqpJSON) != 1 || eqpJSON[0] != "SEARCH accounts USING INDEX idx_active_tier (<expr>=?)" {
		t.Fatalf("expected combined JSON expression + partial index search, got %v", eqpJSON)
	}
	resJSON, err := eng.Query(ctx, `SELECT id FROM accounts WHERE json_extract(meta, '$.tier') = 'gold' AND active = 1`)
	if err != nil || len(resJSON.Rows) != 1 || resJSON.Rows[0][0].Int64() != 1 {
		t.Fatalf("combined JSON expression + partial index query got %+v err=%v, want [1]", resJSON, err)
	}

	// 3. ALTER TABLE interactions with expression & partial indexes:
	// Dropping a column referenced in an index expression or partial WHERE must be rejected!
	if _, err := eng.Exec(ctx, `ALTER TABLE accounts DROP COLUMN qty`); err == nil {
		t.Fatalf("expected error dropping column referenced in expression index")
	}
	if _, err := eng.Exec(ctx, `ALTER TABLE accounts DROP COLUMN active`); err == nil {
		t.Fatalf("expected error dropping column referenced in partial index WHERE")
	}
	// Renaming a column rewrites index expressions cleanly!
	mustExecSQL(t, eng, `ALTER TABLE accounts RENAME COLUMN qty TO quantity;`)
	eqpRenamed := queryEQPDetails(t, eng, `SELECT id FROM accounts WHERE unit_price * quantity = 300`)
	if len(eqpRenamed) != 1 || !strings.Contains(eqpRenamed[0], "idx_line_total") {
		t.Fatalf("expected renamed expression index match on unit_price * quantity, got %v", eqpRenamed)
	}

	msgs, err := eng.IntegrityCheck()
	if err != nil || len(msgs) != 1 || msgs[0] != "ok" {
		t.Fatalf("IntegrityCheck = %v, %v", msgs, err)
	}
	if err := eng.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	if icOut, ran := runSQLite3CLI(t, dbPath, "PRAGMA integrity_check;"); ran && icOut != "ok" {
		t.Fatalf("/usr/bin/sqlite3 PRAGMA integrity_check = %q, want ok", icOut)
	}
}

// ============================================================================
// 3. Covering Index-Only Scans (Zero Table B-Tree Lookups Proof)
// ============================================================================

func TestV060CoveringIndexOnlyScans_ZeroTableLookupsProof(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "v060_covering.db")

	eng, err := OpenEngine(dbPath)
	if err != nil {
		t.Fatalf("OpenEngine: %v", err)
	}
	defer eng.Close()

	mustExecSQL(t, eng, `
		CREATE TABLE ledger (
			id INTEGER PRIMARY KEY,
			tenant_id INTEGER NOT NULL,
			status TEXT NOT NULL,
			cents INTEGER NOT NULL,
			dollars_virt REAL GENERATED ALWAYS AS (cents / 100.0) VIRTUAL,
			wide_blob TEXT NOT NULL
		);
		CREATE INDEX idx_ledger_cov ON ledger(tenant_id, status, cents);
	`)

	widePayload := strings.Repeat("X", 1024)
	mustExecSQL(t, eng, `BEGIN;`)
	for i := 1; i <= 120; i++ {
		tenant := (i % 3) + 1
		status := "settled"
		if i%4 == 0 {
			status = "open"
		}
		if _, err := eng.Exec(ctx, `INSERT INTO ledger VALUES (?, ?, ?, ?, ?)`,
			i, tenant, status, i*100, widePayload); err != nil {
			t.Fatalf("seed ledger %d: %v", i, err)
		}
	}
	mustExecSQL(t, eng, `COMMIT;`)

	// 1. SEARCH ... USING COVERING INDEX (point prefix + range, projecting id + status + cents + VIRTUAL column!)
	eqpSearch := queryEQPDetails(t, eng,
		`SELECT id, status, cents, dollars_virt FROM ledger WHERE tenant_id = 2 AND status = 'open' AND cents >= 1000 ORDER BY cents ASC`)
	wantSearch := "SEARCH ledger USING COVERING INDEX idx_ledger_cov (tenant_id=? AND status=? AND cents>=?)"
	if len(eqpSearch) != 1 || eqpSearch[0] != wantSearch {
		t.Fatalf("EQP covering search = %v, want [%s]", eqpSearch, wantSearch)
	}

	resSearch, err := eng.Query(ctx,
		`SELECT id, status, cents, dollars_virt FROM ledger WHERE tenant_id = 2 AND status = 'open' AND cents >= 1000 ORDER BY cents ASC`)
	if err != nil {
		t.Fatalf("covering SEARCH query failed: %v", err)
	}
	if lookups := eng.TableLookupsLastQuery(); lookups != 0 {
		t.Fatalf("covering SEARCH performed %d Table B-Tree lookups, want 0!", lookups)
	}
	if len(resSearch.Rows) == 0 || resSearch.Rows[0][0].Int64() != 16 || resSearch.Rows[0][2].Int64() != 1600 || resSearch.Rows[0][3].Float64() != 16.0 {
		t.Fatalf("unexpected covering SEARCH rows: %+v", resSearch.Rows)
	}

	// 2. Full SCAN ... USING COVERING INDEX (COUNT(*) and GROUP BY status without indexable leading tenant_id!)
	eqpCount := queryEQPDetails(t, eng, `SELECT COUNT(*) FROM ledger`)
	if len(eqpCount) != 1 || eqpCount[0] != "SCAN ledger USING COVERING INDEX idx_ledger_cov" {
		t.Fatalf("EQP COUNT(*) = %v, want [SCAN ledger USING COVERING INDEX idx_ledger_cov]", eqpCount)
	}
	resCount, err := eng.Query(ctx, `SELECT COUNT(*) FROM ledger`)
	if err != nil || resCount.Rows[0][0].Int64() != 120 {
		t.Fatalf("COUNT(*) = %+v err=%v, want 120", resCount, err)
	}
	if lookups := eng.TableLookupsLastQuery(); lookups != 0 {
		t.Fatalf("COUNT(*) covering SCAN performed %d Table B-Tree lookups, want 0!", lookups)
	}

	eqpGroup := queryEQPDetails(t, eng, `SELECT status, COUNT(*), SUM(cents) FROM ledger GROUP BY status ORDER BY status`)
	if len(eqpGroup) < 1 || eqpGroup[0] != "SCAN ledger USING COVERING INDEX idx_ledger_cov" {
		t.Fatalf("EQP GROUP BY = %v, want leading SCAN ledger USING COVERING INDEX idx_ledger_cov", eqpGroup)
	}
	resGroup, err := eng.Query(ctx, `SELECT status, COUNT(*), SUM(cents) FROM ledger GROUP BY status ORDER BY status`)
	if err != nil || len(resGroup.Rows) != 2 || resGroup.Rows[0][0].Text() != "open" || resGroup.Rows[0][1].Int64() != 30 {
		t.Fatalf("GROUP BY covering SCAN got %+v err=%v", resGroup, err)
	}
	if lookups := eng.TableLookupsLastQuery(); lookups != 0 {
		t.Fatalf("GROUP BY covering SCAN performed %d Table B-Tree lookups, want 0!", lookups)
	}

	// 3. Contrast proof: selecting unindexed wide_blob MUST perform Table B-Tree lookups (> 0) and emit USING INDEX!
	eqpNonCov := queryEQPDetails(t, eng, `SELECT id, wide_blob FROM ledger WHERE tenant_id = 2 AND status = 'open'`)
	if len(eqpNonCov) != 1 || eqpNonCov[0] != "SEARCH ledger USING INDEX idx_ledger_cov (tenant_id=? AND status=?)" {
		t.Fatalf("EQP non-covering search = %v", eqpNonCov)
	}
	resNonCov, err := eng.Query(ctx, `SELECT id, wide_blob FROM ledger WHERE tenant_id = 2 AND status = 'open'`)
	if err != nil || len(resNonCov.Rows) != 10 {
		t.Fatalf("non-covering query rows=%d err=%v, want 10", len(resNonCov.Rows), err)
	}
	if lookups := eng.TableLookupsLastQuery(); lookups != 10 {
		t.Fatalf("non-covering SEARCH TableLookupsLastQuery = %d, want 10", lookups)
	}

	if err := eng.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if icOut, ran := runSQLite3CLI(t, dbPath, "PRAGMA integrity_check;"); ran && icOut != "ok" {
		t.Fatalf("/usr/bin/sqlite3 PRAGMA integrity_check = %q, want ok", icOut)
	}
}

// ============================================================================
// 4. Window Analytic Functions (PERCENT_RANK, CUME_DIST), EXCLUDE & Chaining
// ============================================================================

func TestV060WindowPercentRankCumeDistExcludeAndNamedWindowChainingParity(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "v060_windows.db")

	eng, err := OpenEngine(dbPath)
	if err != nil {
		t.Fatalf("OpenEngine: %v", err)
	}
	defer eng.Close()

	mustExecSQL(t, eng, `
		CREATE TABLE scores (
			id INTEGER PRIMARY KEY,
			dept TEXT NOT NULL,
			emp TEXT NOT NULL,
			pts INTEGER NOT NULL
		);
		INSERT INTO scores VALUES
			(1, 'eng',  'ada',   10),
			(2, 'eng',  'bob',   20),
			(3, 'eng',  'carol', 20),
			(4, 'eng',  'dave',  30),
			(5, 'eng',  'erin',  40),
			(6, 'solo', 'zoe',   99);
	`)

	// Reject invalid window chaining rules matching SQLite semantics.
	for _, badWinSQL := range []string{
		`SELECT SUM(pts) OVER (missing_w) FROM scores`,
		`SELECT SUM(pts) OVER (w1) FROM scores WINDOW w1 AS (w2), w2 AS (w1)`,
		`SELECT SUM(pts) OVER (w1 PARTITION BY dept) FROM scores WINDOW w1 AS (ORDER BY pts)`,
		`SELECT SUM(pts) OVER (w1 ORDER BY id) FROM scores WINDOW w1 AS (PARTITION BY dept ORDER BY pts)`,
		`SELECT SUM(pts) OVER (w1 ROWS UNBOUNDED PRECEDING) FROM scores WINDOW w1 AS (ORDER BY pts ROWS CURRENT ROW)`,
	} {
		if _, err := eng.Query(ctx, badWinSQL); err == nil {
			t.Fatalf("expected error for invalid window chaining query %q", badWinSQL)
		}
	}

	// Ensure WAL is checkpointed or closed cleanly before /usr/bin/sqlite3 CLI parity reads,
	// OR run both Engine and CLI against the flushed database!
	parityQueries := []struct {
		name string
		sql  string
	}{
		{
			name: "percent_rank_and_cume_dist_with_ties_and_singleton_partition",
			sql: `
				SELECT
					id,
					dept,
					pts,
					ROUND(PERCENT_RANK() OVER w_ord, 6),
					ROUND(CUME_DIST() OVER w_ord, 6)
				FROM scores
				WINDOW
					w_part AS (PARTITION BY dept),
					w_ord  AS (w_part ORDER BY pts ASC)
				ORDER BY id;
			`,
		},
		{
			name: "exclude_clauses_across_aggregates_and_navigation",
			sql: `
				SELECT
					id,
					pts,
					SUM(pts) OVER (w_ord RANGE BETWEEN UNBOUNDED PRECEDING AND CURRENT ROW EXCLUDE NO OTHERS),
					COALESCE(SUM(pts) OVER (w_ord RANGE BETWEEN UNBOUNDED PRECEDING AND CURRENT ROW EXCLUDE CURRENT ROW), -1),
					COALESCE(SUM(pts) OVER (w_ord RANGE BETWEEN UNBOUNDED PRECEDING AND CURRENT ROW EXCLUDE GROUP), -1),
					SUM(pts) OVER (w_ord RANGE BETWEEN UNBOUNDED PRECEDING AND CURRENT ROW EXCLUDE TIES),
					COUNT(*) OVER (w_ord ROWS BETWEEN 1 PRECEDING AND 1 FOLLOWING EXCLUDE CURRENT ROW),
					ROUND(TOTAL(pts) OVER (w_ord RANGE BETWEEN 10 PRECEDING AND 10 FOLLOWING EXCLUDE GROUP), 1),
					ROUND(COALESCE(AVG(pts) OVER (w_ord RANGE BETWEEN CURRENT ROW AND CURRENT ROW EXCLUDE TIES), -1), 2),
					COALESCE(MIN(emp) OVER (w_ord RANGE BETWEEN 10 PRECEDING AND 10 FOLLOWING EXCLUDE GROUP), 'NONE'),
					COALESCE(MAX(emp) OVER (w_ord RANGE BETWEEN 10 PRECEDING AND 10 FOLLOWING EXCLUDE CURRENT ROW), 'NONE'),
					COALESCE(GROUP_CONCAT(emp, ',') OVER (ORDER BY id ROWS BETWEEN 1 PRECEDING AND 1 FOLLOWING EXCLUDE CURRENT ROW), 'NONE'),
					COALESCE(FIRST_VALUE(emp) OVER (ORDER BY pts ASC, id ASC ROWS BETWEEN CURRENT ROW AND 2 FOLLOWING EXCLUDE CURRENT ROW), 'NONE'),
					COALESCE(LAST_VALUE(emp) OVER (ORDER BY pts ASC, id ASC ROWS BETWEEN 1 PRECEDING AND CURRENT ROW EXCLUDE CURRENT ROW), 'NONE'),
					COALESCE(NTH_VALUE(emp, 2) OVER (ORDER BY pts ASC, id ASC ROWS BETWEEN 1 PRECEDING AND 2 FOLLOWING EXCLUDE CURRENT ROW), 'NONE'),
					JSON_GROUP_ARRAY(emp) OVER (ORDER BY id ROWS BETWEEN 1 PRECEDING AND 1 FOLLOWING EXCLUDE CURRENT ROW),
					JSON_GROUP_OBJECT(emp, pts) OVER (ORDER BY id ROWS BETWEEN 1 PRECEDING AND 1 FOLLOWING EXCLUDE CURRENT ROW)
				FROM scores
				WHERE dept = 'eng'
				WINDOW w_ord AS (ORDER BY pts ASC)
				ORDER BY id;
			`,
		},
	}

	gotOutputs := make([]string, len(parityQueries))
	for i, pq := range parityQueries {
		qr, err := eng.Query(ctx, pq.sql)
		if err != nil {
			t.Fatalf("query %s failed: %v", pq.name, err)
		}
		gotOutputs[i] = formatEngineRowsPipe(qr)
	}

	// Spot-check key analytic values even if /usr/bin/sqlite3 is absent on PATH:
	// Row 6 ('solo', n=1): PERCENT_RANK = 0.0, CUME_DIST = 1.0
	if !strings.HasSuffix(gotOutputs[0], "6|solo|99|0.0|1.0") {
		t.Fatalf("unexpected singleton partition PERCENT_RANK/CUME_DIST output:\n%s", gotOutputs[0])
	}

	msgs, err := eng.IntegrityCheck()
	if err != nil || len(msgs) != 1 || msgs[0] != "ok" {
		t.Fatalf("IntegrityCheck = %v, %v", msgs, err)
	}
	if err := eng.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	if icOut, ran := runSQLite3CLI(t, dbPath, "PRAGMA integrity_check;"); ran {
		if icOut != "ok" {
			t.Fatalf("/usr/bin/sqlite3 PRAGMA integrity_check = %q, want ok", icOut)
		}
		for i, pq := range parityQueries {
			cliOut, _ := runSQLite3CLI(t, dbPath, pq.sql)
			cliNorm := strings.ReplaceAll(strings.TrimSpace(cliOut), "\r\n", "\n")
			if gotOutputs[i] != cliNorm {
				t.Fatalf("bit-exact parity mismatch against /usr/bin/sqlite3 on %s:\n--- RawGo Engine ---\n%s\n--- /usr/bin/sqlite3 ---\n%s",
					pq.name, gotOutputs[i], cliNorm)
			}
		}
	}
}
