package sqlite

import (
	"context"
	"errors"
	"math"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func verifyExternalSQLite3Integrity(t *testing.T, dbPath string) {
	t.Helper()
	bin, err := exec.LookPath("/usr/bin/sqlite3")
	if err != nil {
		bin, err = exec.LookPath("sqlite3")
		if err != nil {
			t.Skip("sqlite3 binary not available on PATH")
		}
	}
	out, err := exec.Command(bin, dbPath, "PRAGMA integrity_check;").CombinedOutput()
	if err != nil {
		t.Fatalf("%s PRAGMA integrity_check failed: %v\noutput: %s", bin, err, string(out))
	}
	got := strings.TrimSpace(string(out))
	if got != "ok" {
		t.Fatalf("%s PRAGMA integrity_check = %q, want \"ok\"", bin, got)
	}
}

func runExternalSQLite3Query(t *testing.T, dbPath string, sqlQuery string) string {
	t.Helper()
	bin, err := exec.LookPath("/usr/bin/sqlite3")
	if err != nil {
		bin, err = exec.LookPath("sqlite3")
		if err != nil {
			t.Skip("sqlite3 binary not available on PATH")
		}
	}
	out, err := exec.Command(bin, dbPath, sqlQuery).CombinedOutput()
	if err != nil {
		t.Fatalf("%s query %q failed: %v\noutput: %s", bin, sqlQuery, err, string(out))
	}
	return strings.TrimSpace(string(out))
}

// ============================================================================
// 1. True Expression Indexes + Optimizer Pushdown + Covering + SQLite3 Interop
// ============================================================================

func TestV0120ExpressionIndexes_DMLUniqueOptimizerPushdownCoveringAndSQLite3Interop(t *testing.T) {
	if Version != "v0.16.0" {
		t.Fatalf("Version = %q, want %q", Version, "v0.16.0")
	}

	ctx := context.Background()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "v0120_expr_idx.db")

	eng, err := OpenEngine(dbPath)
	if err != nil {
		t.Fatalf("OpenEngine: %v", err)
	}
	defer eng.Close()

	mustExecSQL(t, eng, `
		CREATE TABLE users (
			id INTEGER PRIMARY KEY,
			email TEXT NOT NULL,
			doc TEXT NOT NULL,
			region TEXT,
			active INTEGER NOT NULL DEFAULT 1
		);
		CREATE UNIQUE INDEX idx_users_email_lower ON users(LOWER(email));
		CREATE INDEX idx_users_tier_active ON users((doc ->> '$.tier')) WHERE active = 1;
		CREATE INDEX idx_users_json_score ON users(json_extract(doc, '$.score'));
		CREATE INDEX idx_users_region_coalesce ON users(COALESCE(region, 'GLOBAL'));

		CREATE TABLE orders (
			id INTEGER PRIMARY KEY,
			user_id INTEGER NOT NULL,
			price INTEGER NOT NULL,
			qty INTEGER NOT NULL
		);
		CREATE INDEX idx_orders_line_total ON orders((price * qty));
	`)

	// Verify sqlite_schema stores SQLite3-valid DDL (parenthesized binary/operator expressions).
	schRes, err := eng.Query(ctx, `SELECT name, sql FROM sqlite_schema WHERE type = 'index' ORDER BY name`)
	if err != nil {
		t.Fatalf("query sqlite_schema: %v", err)
	}
	sqlByName := make(map[string]string, len(schRes.Rows))
	for _, r := range schRes.Rows {
		sqlByName[r[0].Text()] = r[1].Text()
	}
	if !strings.Contains(sqlByName["idx_orders_line_total"], "((price * qty))") {
		t.Fatalf("idx_orders_line_total SQL = %q, want parenthesized ((price * qty))", sqlByName["idx_orders_line_total"])
	}
	if !strings.Contains(sqlByName["idx_users_tier_active"], "((doc ->> '$.tier'))") {
		t.Fatalf("idx_users_tier_active SQL = %q, want parenthesized ((doc ->> '$.tier'))", sqlByName["idx_users_tier_active"])
	}

	// Seed users & orders.
	mustExecSQL(t, eng, `
		INSERT INTO users (id, email, doc, region, active) VALUES
			(1, 'Alice@Example.COM', '{"tier":"enterprise","score":95}', 'US', 1),
			(2, 'Bob@Example.COM',   '{"tier":"pro","score":80}',        NULL, 1),
			(3, 'Carol@Example.COM', '{"tier":"enterprise","score":99}', 'EU', 0),
			(4, 'Dave@Example.COM',  '{"tier":"starter","score":60}',    NULL, 1),
			(5, 'Eve@Example.COM',   '{"tier":"enterprise","score":88}', 'APAC', 1);
	`)

	// UNIQUE expression constraint enforcement (case-insensitive collision on LOWER(email)).
	if _, err := eng.Exec(ctx, `
		INSERT INTO users (id, email, doc, region, active)
		VALUES (6, 'alice@example.com', '{"tier":"free","score":10}', 'US', 1)
	`); !errors.Is(err, ErrConstraint) {
		t.Fatalf("expected ErrConstraint on duplicate LOWER(email), got %v", err)
	}

	// UPSERT targeting expression index ON CONFLICT(LOWER(email)) DO UPDATE.
	mustExecSQL(t, eng, `
		INSERT INTO users (id, email, doc, region, active)
		VALUES (99, 'ALICE@example.com', '{"tier":"vip","score":100}', 'US-WEST', 1)
		ON CONFLICT (LOWER(email)) DO UPDATE SET
			doc = excluded.doc,
			region = excluded.region;
	`)

	// Equality pushdown + Covering Expression Index lookup (TableLookupsLastQuery == 0!).
	eqpCov := queryEQPDetails(t, eng, `SELECT id, LOWER(email) FROM users WHERE LOWER(email) = ?`, "alice@example.com")
	if len(eqpCov) != 1 || !strings.Contains(eqpCov[0], "SEARCH users USING INDEX idx_users_email_lower") {
		t.Fatalf("EQP covering expr = %v, want SEARCH users USING INDEX idx_users_email_lower", eqpCov)
	}
	covRes, err := eng.Query(ctx, `SELECT id, LOWER(email) FROM users WHERE LOWER(email) = ?`, "alice@example.com")
	if err != nil {
		t.Fatalf("covering expr query: %v", err)
	}
	if len(covRes.Rows) != 1 || covRes.Rows[0][0].Int64() != 1 || covRes.Rows[0][1].Text() != "alice@example.com" {
		t.Fatalf("covering expr rows = %v, want [(1, alice@example.com)]", covRes.Rows)
	}
	if got := eng.TableLookupsLastQuery(); got != 0 {
		t.Fatalf("TableLookupsLastQuery() on covering expression index = %d, want 0", got)
	}

	// Non-covering lookup verifies UPSERT updated doc & region properly.
	u1, err := eng.Query(ctx, `SELECT region, doc ->> '$.tier', json_extract(doc, '$.score') FROM users WHERE LOWER(email) = 'alice@example.com'`)
	if err != nil || len(u1.Rows) != 1 || u1.Rows[0][0].Text() != "US-WEST" || u1.Rows[0][1].Text() != "vip" || u1.Rows[0][2].Int64() != 100 {
		t.Fatalf("post-upsert user 1 = (%v, %v)", u1, err)
	}

	// IN (...) multi-seek pushdown on expression index + covering verification.
	eqpIn := queryEQPDetails(t, eng, `SELECT id, LOWER(email) FROM users WHERE LOWER(email) IN (?, ?) ORDER BY id`, "bob@example.com", "eve@example.com")
	if len(eqpIn) == 0 || !strings.Contains(eqpIn[0], "SEARCH users USING INDEX idx_users_email_lower") {
		t.Fatalf("EQP IN(...) = %v, want SEARCH users USING INDEX idx_users_email_lower", eqpIn)
	}
	inRes, err := eng.Query(ctx, `SELECT id, LOWER(email) FROM users WHERE LOWER(email) IN (?, ?)`, "eve@example.com", "bob@example.com")
	if err != nil {
		t.Fatalf("IN(...) expr query: %v", err)
	}
	if got := eng.TableLookupsLastQuery(); got != 0 {
		t.Fatalf("TableLookupsLastQuery() on covering IN(...) = %d, want 0", got)
	}
	if len(inRes.Rows) != 2 || inRes.Rows[0][0].Int64() != 2 || inRes.Rows[1][0].Int64() != 5 {
		t.Fatalf("IN(...) expr rows = %v, want ids [2, 5]", inRes.Rows)
	}

	// Partial expression index pushdown (`WHERE active = 1 AND (doc ->> '$.tier') = 'enterprise'`).
	eqpPart := queryEQPDetails(t, eng, `SELECT id FROM users WHERE active = 1 AND (doc ->> '$.tier') = 'enterprise'`)
	if len(eqpPart) != 1 || !strings.Contains(eqpPart[0], "idx_users_tier_active") {
		t.Fatalf("EQP partial expr = %v, want idx_users_tier_active", eqpPart)
	}
	partRes, err := eng.Query(ctx, `SELECT id FROM users WHERE active = 1 AND (doc ->> '$.tier') = 'enterprise'`)
	if err != nil || len(partRes.Rows) != 1 || partRes.Rows[0][0].Int64() != 5 {
		t.Fatalf("partial expr rows = (%v, %v), want [5] (Carol id=3 has active=0)", partRes, err)
	}
	// Without active = 1 predicate, partial index MUST NOT be chosen (must return both Carol=3 and Eve=5).
	allEnt, err := eng.Query(ctx, `SELECT id FROM users WHERE (doc ->> '$.tier') = 'enterprise' ORDER BY id`)
	if err != nil || len(allEnt.Rows) != 2 || allEnt.Rows[0][0].Int64() != 3 || allEnt.Rows[1][0].Int64() != 5 {
		t.Fatalf("non-partial query rows = (%v, %v), want [3, 5]", allEnt, err)
	}

	// COALESCE(region, 'GLOBAL') expression index lookup.
	eqpCoal := queryEQPDetails(t, eng, `SELECT id, COALESCE(region, 'GLOBAL') FROM users WHERE COALESCE(region, 'GLOBAL') = 'GLOBAL'`)
	if len(eqpCoal) != 1 || !strings.Contains(eqpCoal[0], "USING INDEX idx_users_region_coalesce") {
		t.Fatalf("EQP coalesce = %v, want USING INDEX idx_users_region_coalesce", eqpCoal)
	}
	coalRes, err := eng.Query(ctx, `SELECT id, COALESCE(region, 'GLOBAL') FROM users WHERE COALESCE(region, 'GLOBAL') = 'GLOBAL' ORDER BY id`)
	if err != nil || len(coalRes.Rows) != 2 || coalRes.Rows[0][0].Int64() != 2 || coalRes.Rows[1][0].Int64() != 4 {
		t.Fatalf("coalesce rows = (%v, %v), want [2, 4]", coalRes, err)
	}

	// Seed orders & test range (<, <=, >, >=, BETWEEN), ORDER BY <expr>, UPDATE, UPDATE ... FROM, DELETE, DROP INDEX.
	mustExecSQL(t, eng, `
		INSERT INTO orders (id, user_id, price, qty) VALUES
			(10, 1, 50,  4),   -- 200
			(11, 2, 120, 5),   -- 600
			(12, 4, 250, 4),   -- 1000
			(13, 5, 300, 6),   -- 1800
			(14, 1, 75,  2);   -- 150
	`)

	// BETWEEN & range pushdown with 0 table lookups when projecting (id, price * qty).
	eqpBet := queryEQPDetails(t, eng, `SELECT id, price * qty FROM orders WHERE price * qty BETWEEN 200 AND 1200`)
	if len(eqpBet) != 1 || !strings.Contains(eqpBet[0], "SEARCH orders USING INDEX idx_orders_line_total") {
		t.Fatalf("EQP BETWEEN expr = %v, want SEARCH orders USING INDEX idx_orders_line_total", eqpBet)
	}
	betRes, err := eng.Query(ctx, `SELECT id, price * qty FROM orders WHERE price * qty BETWEEN 200 AND 1200`)
	if err != nil {
		t.Fatalf("BETWEEN expr: %v", err)
	}
	if got := eng.TableLookupsLastQuery(); got != 0 {
		t.Fatalf("TableLookupsLastQuery() on BETWEEN covering expr = %d, want 0", got)
	}
	if len(betRes.Rows) != 3 || betRes.Rows[0][0].Int64() != 10 || betRes.Rows[1][0].Int64() != 11 || betRes.Rows[2][0].Int64() != 12 {
		t.Fatalf("BETWEEN rows = %v, want [10, 11, 12]", betRes.Rows)
	}

	// ORDER BY <expr> DESC LIMIT 2 pushdown (SCAN orders USING INDEX, no temp B-Tree, 0 table lookups!).
	eqpOrd := queryEQPDetails(t, eng, `SELECT id, price * qty FROM orders ORDER BY price * qty DESC LIMIT 2`)
	for _, d := range eqpOrd {
		if strings.Contains(d, "TEMP B-TREE") {
			t.Fatalf("unexpected TEMP B-TREE in ORDER BY <expr> EQP: %v", eqpOrd)
		}
	}
	if len(eqpOrd) != 1 || !strings.Contains(eqpOrd[0], "SCAN orders USING INDEX idx_orders_line_total") {
		t.Fatalf("EQP ORDER BY <expr> = %v, want SCAN orders USING INDEX idx_orders_line_total", eqpOrd)
	}
	ordRes, err := eng.Query(ctx, `SELECT id, price * qty FROM orders ORDER BY price * qty DESC LIMIT 2`)
	if err != nil {
		t.Fatalf("ORDER BY <expr> DESC LIMIT 2: %v", err)
	}
	if got := eng.TableLookupsLastQuery(); got != 0 {
		t.Fatalf("TableLookupsLastQuery() on ORDER BY <expr> covering scan = %d, want 0", got)
	}
	if len(ordRes.Rows) != 2 || ordRes.Rows[0][0].Int64() != 13 || ordRes.Rows[0][1].Int64() != 1800 ||
		ordRes.Rows[1][0].Int64() != 12 || ordRes.Rows[1][1].Int64() != 1000 {
		t.Fatalf("ORDER BY <expr> DESC rows = %v, want [(13,1800),(12,1000)]", ordRes.Rows)
	}

	// UPDATE ... FROM maintaining expression index entries cleanly!
	mustExecSQL(t, eng, `
		CREATE TABLE adjustments (order_id INTEGER PRIMARY KEY, mult INTEGER NOT NULL);
		INSERT INTO adjustments VALUES (14, 20);
		UPDATE orders
		SET qty = orders.qty * adjustments.mult
		FROM adjustments
		WHERE orders.id = adjustments.order_id;
	`)
	// Order 14 had price=75, qty=2 -> now qty=40, price*qty=3000!
	topAfterUpd, err := eng.Query(ctx, `SELECT id, price * qty FROM orders WHERE price * qty > 2000`)
	if err != nil || len(topAfterUpd.Rows) != 1 || topAfterUpd.Rows[0][0].Int64() != 14 || topAfterUpd.Rows[0][1].Int64() != 3000 {
		t.Fatalf("post-UPDATE...FROM expr seek = (%v, %v), want [(14, 3000)]", topAfterUpd, err)
	}

	// DELETE & DROP INDEX maintenance.
	mustExecSQL(t, eng, `DELETE FROM orders WHERE id = 11`)
	delChk, err := eng.Query(ctx, `SELECT id FROM orders WHERE price * qty = 600`)
	if err != nil || len(delChk.Rows) != 0 {
		t.Fatalf("post-DELETE expr seek = (%v, %v), want empty", delChk, err)
	}

	mustExecSQL(t, eng, `
		CREATE INDEX idx_orders_temp_drop ON orders((price + qty));
		DROP INDEX idx_orders_temp_drop;
	`)
	if msgs, err := eng.IntegrityCheck(); err != nil || len(msgs) != 1 || msgs[0] != "ok" {
		t.Fatalf("Engine.IntegrityCheck before close: (%v, %v)", msgs, err)
	}
	if err := eng.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// Verify /usr/bin/sqlite3 PRAGMA integrity_check == "ok" and expression index interop!
	verifyExternalSQLite3Integrity(t, dbPath)
	extOut := runExternalSQLite3Query(t, dbPath, `SELECT id, price * qty FROM orders WHERE price * qty >= 1000 ORDER BY price * qty DESC;`)
	if extOut != "14|3000\n13|1800\n12|1000" {
		t.Fatalf("external sqlite3 expression index query = %q, want \"14|3000\\n13|1800\\n12|1000\"", extOut)
	}

	// Reopen in RawGo and re-verify expression index seek after reloadCatalog.
	eng2, err := OpenEngine(dbPath)
	if err != nil {
		t.Fatalf("reopen OpenEngine: %v", err)
	}
	defer eng2.Close()
	reRes, err := eng2.Query(ctx, `SELECT id, LOWER(email) FROM users WHERE LOWER(email) = 'alice@example.com'`)
	if err != nil || len(reRes.Rows) != 1 || reRes.Rows[0][0].Int64() != 1 {
		t.Fatalf("reopened covering expr seek = (%v, %v)", reRes, err)
	}
	if got := eng2.TableLookupsLastQuery(); got != 0 {
		t.Fatalf("reopened TableLookupsLastQuery() = %d, want 0", got)
	}
}

// ============================================================================
// 2. SQLite 3.37+ STRICT Tables & WITHOUT ROWID, STRICT + SQLite3 Interop
// ============================================================================

func TestV0120StrictTables_DDLRuntimeCoercionsWithoutRowIDAlterAndSQLite3Interop(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "v0120_strict_and_expr.db")

	eng, err := OpenEngine(dbPath)
	if err != nil {
		t.Fatalf("OpenEngine: %v", err)
	}
	defer eng.Close()

	// 1. Reject invalid / missing column datatypes in STRICT DDL.
	badDDLs := []string{
		`CREATE TABLE bad1 (id INTEGER PRIMARY KEY, x) STRICT`,
		`CREATE TABLE bad2 (id INTEGER PRIMARY KEY, name VARCHAR(32)) STRICT`,
		`CREATE TABLE bad3 (id INTEGER PRIMARY KEY, price NUMERIC) STRICT`,
		`CREATE TABLE bad4 (id INTEGER PRIMARY KEY, flag BOOLEAN) WITHOUT ROWID, STRICT`,
		`CREATE TABLE bad5 (id INTEGER PRIMARY KEY, score FLOAT) STRICT, WITHOUT ROWID`,
	}
	for _, ddl := range badDDLs {
		if _, err := eng.Exec(ctx, ddl); !errors.Is(err, ErrSyntax) {
			t.Fatalf("DDL %q expected ErrSyntax, got %v", ddl, err)
		}
	}

	// 2. Create STRICT rowid and WITHOUT ROWID, STRICT tables (both option orders) + Expression Indexes.
	mustExecSQL(t, eng, `
		CREATE TABLE ledger (
			id INTEGER PRIMARY KEY,
			acct TEXT NOT NULL,
			cents INT NOT NULL,
			rate REAL NOT NULL,
			raw_sig BLOB,
			meta ANY
		) STRICT;
		CREATE UNIQUE INDEX idx_ledger_acct_lower ON ledger(LOWER(acct));
		CREATE INDEX idx_ledger_notional ON ledger((cents * rate));

		CREATE TABLE kv_strict_a (
			k TEXT PRIMARY KEY,
			n INT NOT NULL,
			payload ANY
		) WITHOUT ROWID, STRICT;
		CREATE INDEX idx_kv_a_upper ON kv_strict_a(UPPER(k));

		CREATE TABLE kv_strict_b (
			tenant INT,
			k TEXT,
			score REAL NOT NULL,
			raw BLOB NOT NULL,
			PRIMARY KEY (tenant, k)
		) STRICT, WITHOUT ROWID;
	`)

	// 3. Valid lossless coercions & ANY exact storage-class preservation.
	mustExecSQL(t, eng, `
		INSERT INTO ledger (id, acct, cents, rate, raw_sig, meta) VALUES
			(1, 'Acct-Alpha', 1000,   1,       X'CAFE', 'str-42'),
			(2, 'Acct-Beta',  2500.0, '1.25',  NULL,    42),
			(3, 999,          '500',  2.5,     X'BEEF', 3.14159),
			(4, 'Acct-Delta', 800,    0.5,     X'00',   X'0102');
	`)
	// Verify coercions & ANY preservation:
	// Row 1: rate=1 -> 1.0 (real), meta='str-42' -> text
	// Row 2: cents=2500.0 -> 2500 (integer), rate='1.25' -> 1.25 (real), meta=42 -> integer
	// Row 3: acct=999 -> '999' (text), cents='500' -> 500 (integer), meta=3.14159 -> real
	// Row 4: meta=X'0102' -> blob
	typeRes, err := eng.Query(ctx, `
		SELECT id, typeof(acct), typeof(cents), typeof(rate), typeof(raw_sig), typeof(meta), acct
		FROM ledger ORDER BY id
	`)
	if err != nil {
		t.Fatalf("query typeof ledger: %v", err)
	}
	wantMetaTypes := []string{"text", "integer", "real", "blob"}
	for i, r := range typeRes.Rows {
		if r[1].Text() != "text" || r[2].Text() != "integer" || r[3].Text() != "real" {
			t.Fatalf("row %d unexpected column types: %v", i+1, r)
		}
		if r[5].Text() != wantMetaTypes[i] {
			t.Fatalf("row %d ANY column typeof = %q, want %q", i+1, r[5].Text(), wantMetaTypes[i])
		}
	}
	if typeRes.Rows[2][6].Text() != "999" {
		t.Fatalf("row 3 acct = %q, want \"999\"", typeRes.Rows[2][6].Text())
	}

	// Verify ANY column preserves numeric-looking string '0042' as TEXT (no NUMERIC coercion!).
	mustExecSQL(t, eng, `INSERT INTO kv_strict_a VALUES ('k1', 10, '0042'), ('k2', 20, 42)`)
	anyRes, err := eng.Query(ctx, `SELECT k, typeof(payload), payload FROM kv_strict_a ORDER BY k`)
	if err != nil || len(anyRes.Rows) != 2 ||
		anyRes.Rows[0][1].Text() != "text" || anyRes.Rows[0][2].Text() != "0042" ||
		anyRes.Rows[1][1].Text() != "integer" || anyRes.Rows[1][2].Int64() != 42 {
		t.Fatalf("WITHOUT ROWID STRICT ANY preservation failed: (%v, %v)", anyRes, err)
	}

	// 4. Reject invalid types on INSERT, INSERT OR IGNORE, UPSERT, and UPDATE with ErrConstraint!
	badDMLs := []struct {
		desc string
		sql  string
	}{
		{"non-numeric TEXT into INT", `INSERT INTO ledger VALUES (10, 'x', 'not-an-int', 1.0, NULL, NULL)`},
		{"fractional REAL into INT", `INSERT INTO ledger VALUES (10, 'x', 3.14, 1.0, NULL, NULL)`},
		{"fractional TEXT into INT", `INSERT INTO ledger VALUES (10, 'x', '3.14', 1.0, NULL, NULL)`},
		{"non-numeric TEXT into REAL", `INSERT INTO ledger VALUES (10, 'x', 10, 'nan-text', NULL, NULL)`},
		{"BLOB into TEXT", `INSERT INTO ledger VALUES (10, X'4142', 10, 1.0, NULL, NULL)`},
		{"BLOB into INT", `INSERT INTO ledger VALUES (10, 'x', X'01', 1.0, NULL, NULL)`},
		{"BLOB into REAL", `INSERT INTO ledger VALUES (10, 'x', 10, X'01', NULL, NULL)`},
		{"TEXT into BLOB", `INSERT INTO ledger VALUES (10, 'x', 10, 1.0, 'not-a-blob', NULL)`},
		{"INT into BLOB", `INSERT INTO ledger VALUES (10, 'x', 10, 1.0, 12345, NULL)`},
		{"REAL into BLOB", `INSERT INTO ledger VALUES (10, 'x', 10, 1.0, 1.5, NULL)`},
		{"fractional REAL into INTEGER PK", `INSERT INTO ledger VALUES (3.5, 'x', 10, 1.0, NULL, NULL)`},
		{"INSERT OR IGNORE still aborts on STRICT datatype mismatch", `INSERT OR IGNORE INTO ledger VALUES (11, 'x', 'bad', 1.0, NULL, NULL)`},
		{"UPDATE fractional REAL into INT", `UPDATE ledger SET cents = 9.75 WHERE id = 1`},
		{"UPDATE BLOB into TEXT", `UPDATE ledger SET acct = X'DEAD' WHERE id = 1`},
		{"WITHOUT ROWID STRICT non-numeric TEXT into INT", `INSERT INTO kv_strict_a VALUES ('k3', 'oops', NULL)`},
		{"WITHOUT ROWID STRICT TEXT into BLOB", `INSERT INTO kv_strict_b VALUES (1, 'a', 1.0, 'not-blob')`},
		{"WITHOUT ROWID STRICT UPDATE mismatch", `UPDATE kv_strict_a SET n = 2.5 WHERE k = 'k1'`},
	}
	for _, tc := range badDMLs {
		if _, err := eng.Exec(ctx, tc.sql); !errors.Is(err, ErrConstraint) {
			t.Fatalf("%s (%s): expected ErrConstraint, got %v", tc.desc, tc.sql, err)
		}
	}

	// Valid INSERT into kv_strict_b.
	mustExecSQL(t, eng, `INSERT INTO kv_strict_b VALUES (1, 'alpha', 99, X'AABBCC')`)

	// 5. ALTER TABLE ... ADD COLUMN on STRICT table rejects bad type and preserves STRICT!
	if _, err := eng.Exec(ctx, `ALTER TABLE ledger ADD COLUMN bad_col VARCHAR(10)`); !errors.Is(err, ErrSyntax) {
		t.Fatalf("ALTER TABLE ADD COLUMN VARCHAR on STRICT expected ErrSyntax, got %v", err)
	}
	mustExecSQL(t, eng, `ALTER TABLE ledger ADD COLUMN tag TEXT DEFAULT 'std'`)
	if _, err := eng.Exec(ctx, `UPDATE ledger SET tag = X'FF' WHERE id = 1`); !errors.Is(err, ErrConstraint) {
		t.Fatalf("expected ErrConstraint updating newly added STRICT TEXT column with BLOB, got %v", err)
	}

	if msgs, err := eng.IntegrityCheck(); err != nil || len(msgs) != 1 || msgs[0] != "ok" {
		t.Fatalf("Engine.IntegrityCheck: (%v, %v)", msgs, err)
	}
	if err := eng.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// 6. Verify /usr/bin/sqlite3 PRAGMA integrity_check == "ok" on DB with BOTH STRICT tables & Expression Indexes!
	verifyExternalSQLite3Integrity(t, dbPath)
	extStrict := runExternalSQLite3Query(t, dbPath, `SELECT id, typeof(meta) FROM ledger WHERE LOWER(acct) = 'acct-alpha';`)
	if extStrict != "1|text" {
		t.Fatalf("external sqlite3 STRICT + Expression Index query = %q, want \"1|text\"", extStrict)
	}

	// 7. Reopen in RawGo and confirm STRICT enforcement persists after reloadCatalog!
	eng2, err := OpenEngine(dbPath)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer eng2.Close()
	if _, err := eng2.Exec(ctx, `INSERT INTO ledger VALUES (50, 'z', 'bad_int', 1.0, NULL, NULL, 'std')`); !errors.Is(err, ErrConstraint) {
		t.Fatalf("reopened STRICT table failed to reject bad_int: %v", err)
	}
}

// ============================================================================
// 3. Ordered-Set & Statistical Quantile Aggregates
//    (PERCENTILE_CONT, PERCENTILE_DISC, MEDIAN, MODE)
// ============================================================================

func TestV0120OrderedSetAndQuantileAggregates_ContDiscMedianModeFilterAndGroupingSets(t *testing.T) {
	ctx := context.Background()
	eng, err := OpenEngine(":memory:")
	if err != nil {
		t.Fatalf("OpenEngine: %v", err)
	}
	defer eng.Close()

	mustExecSQL(t, eng, `
		CREATE TABLE latencies (
			id INTEGER PRIMARY KEY,
			service TEXT NOT NULL,
			region TEXT NOT NULL,
			ms REAL,
			status TEXT
		) STRICT;

		INSERT INTO latencies VALUES
			(1,  'auth', 'us', 10.0, 'ok'),
			(2,  'auth', 'us', 20.0, 'ok'),
			(3,  'auth', 'us', 30.0, 'ok'),
			(4,  'auth', 'us', 40.0, 'err'),
			(5,  'auth', 'us', NULL, 'ok'),
			(6,  'auth', 'eu', 15.0, 'ok'),
			(7,  'auth', 'eu', 15.0, 'ok'),
			(8,  'auth', 'eu', 45.0, 'ok'),
			(9,  'pay',  'us', 100.0,'ok'),
			(10, 'pay',  'us', 200.0,'err'),
			(11, 'pay',  'eu', 50.0, 'err');
	`)

	// 1. Whole-table ordered-set quantiles on auth/us [10, 20, 30, 40] (NULL ignored!):
	//    p=0.0  -> cont=10.0, disc=10.0
	//    p=0.25 -> pos=0.75 -> cont=17.5, disc=10.0
	//    p=0.50 -> pos=1.50 -> cont=25.0, disc=20.0, median=25.0
	//    p=0.75 -> pos=2.25 -> cont=32.5, disc=30.0
	//    p=1.0  -> cont=40.0, disc=40.0
	//    DESC p=0.25 on [40, 30, 20, 10] -> pos=0.75 -> cont=32.5, disc=40.0
	q1, err := eng.Query(ctx, `
		SELECT
			PERCENTILE_CONT(0.0)  WITHIN GROUP (ORDER BY ms),
			PERCENTILE_CONT(0.25) WITHIN GROUP (ORDER BY ms ASC),
			PERCENTILE_CONT(0.5)  WITHIN GROUP (ORDER BY ms),
			PERCENTILE_CONT(0.75) WITHIN GROUP (ORDER BY ms),
			PERCENTILE_CONT(1.0)  WITHIN GROUP (ORDER BY ms),
			PERCENTILE_CONT(0.25) WITHIN GROUP (ORDER BY ms DESC),
			PERCENTILE_DISC(0.25) WITHIN GROUP (ORDER BY ms ASC),
			PERCENTILE_DISC(0.5)  WITHIN GROUP (ORDER BY ms ASC),
			PERCENTILE_DISC(0.25) WITHIN GROUP (ORDER BY ms DESC),
			MEDIAN(ms),
			PERCENTILE_CONT(ms, 0.5),
			PERCENTILE_CONT(ms, 0.5) FILTER (WHERE status = 'ok')
		FROM latencies
		WHERE service = 'auth' AND region = 'us'
	`)
	if err != nil {
		t.Fatalf("ordered-set quantiles query: %v", err)
	}
	r := q1.Rows[0]
	wantFloats := []float64{10.0, 17.5, 25.0, 32.5, 40.0, 32.5, 10.0, 20.0, 40.0, 25.0, 25.0, 20.0}
	for i, wf := range wantFloats {
		if math.Abs(r[i].Float64()-wf) > 1e-9 {
			t.Fatalf("col %d = %v, want %v (full row: %v)", i, r[i], wf, r)
		}
	}

	// 2. MODE() WITHIN GROUP (ORDER BY ...) & PERCENTILE_DISC on TEXT & numeric columns across GROUP BY!
	qMode, err := eng.Query(ctx, `
		SELECT
			service,
			MODE() WITHIN GROUP (ORDER BY status ASC) AS top_status,
			MODE() WITHIN GROUP (ORDER BY ms DESC) AS mode_ms,
			PERCENTILE_DISC(0.5) WITHIN GROUP (ORDER BY status ASC) AS med_status,
			MEDIAN(ms) AS med_ms
		FROM latencies
		GROUP BY service
		ORDER BY service ASC
	`)
	if err != nil {
		t.Fatalf("GROUP BY MODE/MEDIAN: %v", err)
	}
	// auth: statuses = 6*'ok', 1*'err' -> top_status='ok'; ms=[10,15,15,20,30,40,45] -> mode_ms=15.0, med_ms=20.0
	// pay:  statuses = 2*'err', 1*'ok' -> top_status='err'; ms=[50,100,200] -> med_ms=100.0
	if len(qMode.Rows) != 2 ||
		qMode.Rows[0][0].Text() != "auth" || qMode.Rows[0][1].Text() != "ok" || qMode.Rows[0][2].Float64() != 15.0 || qMode.Rows[0][4].Float64() != 20.0 ||
		qMode.Rows[1][0].Text() != "pay" || qMode.Rows[1][1].Text() != "err" || qMode.Rows[1][4].Float64() != 100.0 {
		t.Fatalf("GROUP BY MODE/MEDIAN rows = %v", qMode.Rows)
	}

	// 3. Integration with v0.11.0 GROUPING SETS / ROLLUP / CUBE!
	qCube, err := eng.Query(ctx, `
		SELECT
			service,
			region,
			GROUPING(service, region) AS gmask,
			MEDIAN(ms) AS med,
			PERCENTILE_CONT(0.5) WITHIN GROUP (ORDER BY ms) AS p50,
			MODE() WITHIN GROUP (ORDER BY status) AS mode_st
		FROM latencies
		GROUP BY ROLLUP(service, region)
		ORDER BY gmask ASC, service ASC, region ASC
	`)
	if err != nil {
		t.Fatalf("ROLLUP with MEDIAN/PERCENTILE_CONT/MODE: %v", err)
	}
	// Expect 4 detail groups (auth/eu, auth/us, pay/eu, pay/us), 2 service subtotals (auth, pay), 1 grand total = 7 rows!
	if len(qCube.Rows) != 7 {
		t.Fatalf("ROLLUP row count = %d, want 7: %v", len(qCube.Rows), qCube.Rows)
	}
	grand := qCube.Rows[6]
	// Grand total across all 10 non-null ms values [10, 15, 15, 20, 30, 40, 45, 50, 100, 200]:
	// middle two are index 4 (30) and index 5 (40) -> 35.0!
	if grand[2].Int64() != 3 || math.Abs(grand[3].Float64()-35.0) > 1e-9 || math.Abs(grand[4].Float64()-35.0) > 1e-9 || grand[5].Text() != "ok" {
		t.Fatalf("ROLLUP grand total quantile mismatch: %v", grand)
	}

	// 4. Empty / all-NULL inputs return NULL cleanly; out-of-range p in (<0 or >1) returns ErrConstraint!
	emptyQ, err := eng.Query(ctx, `
		SELECT
			PERCENTILE_CONT(0.5) WITHIN GROUP (ORDER BY ms),
			PERCENTILE_DISC(0.5) WITHIN GROUP (ORDER BY ms),
			MEDIAN(ms),
			MODE() WITHIN GROUP (ORDER BY ms)
		FROM latencies WHERE id = -999
	`)
	if err != nil {
		t.Fatalf("empty quantile query: %v", err)
	}
	for i := 0; i < 4; i++ {
		if !emptyQ.Rows[0][i].IsNull() {
			t.Fatalf("expected NULL on empty set col %d, got %v", i, emptyQ.Rows[0][i])
		}
	}

	for _, badP := range []string{
		`SELECT PERCENTILE_CONT(-0.01) WITHIN GROUP (ORDER BY ms) FROM latencies`,
		`SELECT PERCENTILE_CONT(1.01) WITHIN GROUP (ORDER BY ms) FROM latencies`,
		`SELECT PERCENTILE_DISC(1.5) WITHIN GROUP (ORDER BY ms) FROM latencies`,
		`SELECT PERCENTILE_CONT(ms, -0.5) FROM latencies`,
	} {
		if _, err := eng.Query(ctx, badP); !errors.Is(err, ErrConstraint) {
			t.Fatalf("query %q expected ErrConstraint for out-of-range percentile, got %v", badP, err)
		}
	}
}
