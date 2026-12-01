package sqlite

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func runSQLite3CLI(t *testing.T, dbPath string, sqlCmd string) (string, bool) {
	t.Helper()
	bin, err := exec.LookPath("sqlite3")
	if err != nil {
		return "", false
	}
	out, err := exec.Command(bin, dbPath, sqlCmd).CombinedOutput()
	if err != nil {
		t.Fatalf("sqlite3 CLI failed (%s): %v\noutput: %s", sqlCmd, err, string(out))
	}
	return strings.TrimSpace(string(out)), true
}

func mustExecSQL(t *testing.T, eng *Engine, sqlText string, args ...any) {
	t.Helper()
	if _, err := eng.Exec(context.Background(), sqlText, args...); err != nil {
		t.Fatalf("Exec(%s) failed: %v", sqlText, err)
	}
}

func TestV050AnalyzeCostBasedIndexSelectionAndPersistence(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "v050_analyze.db")

	eng, err := OpenEngine(dbPath)
	if err != nil {
		t.Fatalf("OpenEngine: %v", err)
	}
	defer eng.Close()

	if Version != "v0.17.0" {
		t.Fatalf("Version = %q, want v0.17.0", Version)
	}

	// Empty schema ANALYZE should succeed without creating sqlite_stat1 prematurely.
	if _, err := eng.Exec(ctx, `ANALYZE;`); err != nil {
		t.Fatalf("ANALYZE on empty schema: %v", err)
	}
	if eng.catalog.tables["sqlite_stat1"] != nil {
		t.Fatalf("expected sqlite_stat1 not to exist after ANALYZE on empty schema")
	}

	mustExecSQL(t, eng, `
		PRAGMA journal_mode = WAL;
		CREATE TABLE orders (
			id INTEGER PRIMARY KEY,
			status TEXT NOT NULL,
			region TEXT NOT NULL,
			customer_id TEXT NOT NULL,
			amount INTEGER NOT NULL
		);
		-- Low-selectivity index created FIRST (500 rows per value)
		CREATE INDEX idx_low_card ON orders(status);
		-- Medium-selectivity composite index created SECOND (250 rows for region, 1 row for region+customer_id)
		CREATE INDEX idx_region_cust ON orders(region, customer_id);
		-- High-selectivity index created THIRD (1 row per value)
		CREATE INDEX idx_high_card ON orders(customer_id);

		CREATE TABLE wr_events (
			tenant TEXT NOT NULL,
			seq INTEGER NOT NULL,
			trace_id TEXT NOT NULL,
			payload TEXT NOT NULL,
			PRIMARY KEY (tenant, seq)
		) WITHOUT ROWID;
		CREATE INDEX idx_wr_trace ON wr_events(trace_id);

		CREATE TABLE unindexed_notes (
			id INTEGER PRIMARY KEY,
			body TEXT
		);
		INSERT INTO unindexed_notes VALUES (1, 'n1'), (2, 'n2'), (3, 'n3');
	`)

	regions := []string{"us-east", "us-west", "eu-west", "ap-south"}
	mustExecSQL(t, eng, `BEGIN;`)
	for i := 1; i <= 1000; i++ {
		status := "closed"
		if i <= 500 {
			status = "open"
		}
		reg := regions[(i-1)%len(regions)]
		cust := fmt.Sprintf("cust_%d", i)
		if _, err := eng.Exec(ctx, `INSERT INTO orders VALUES (?, ?, ?, ?, ?)`, i, status, reg, cust, i*10); err != nil {
			t.Fatalf("insert order %d: %v", i, err)
		}
	}
	for i := 1; i <= 400; i++ {
		tenant := "t_alpha"
		if i > 200 {
			tenant = "t_beta"
		}
		trace := fmt.Sprintf("trace_%d", i)
		if _, err := eng.Exec(ctx, `INSERT INTO wr_events VALUES (?, ?, ?, ?)`, tenant, i, trace, "ok"); err != nil {
			t.Fatalf("insert wr_event %d: %v", i, err)
		}
	}
	mustExecSQL(t, eng, `COMMIT;`)

	// 1. Before ANALYZE: heuristic planner picks first-declared matching equality index (idx_low_card)
	// and clustered PRIMARY KEY prefix on WITHOUT ROWID.
	eqpBefore, err := eng.Query(ctx, `EXPLAIN QUERY PLAN SELECT id, amount FROM orders WHERE status = 'open' AND customer_id = 'cust_42'`)
	if err != nil {
		t.Fatalf("EQP before ANALYZE: %v", err)
	}
	if len(eqpBefore.Rows) != 1 || !strings.Contains(eqpBefore.Rows[0][3].Text(), "USING INDEX idx_low_card (status=?)") {
		t.Fatalf("EQP before ANALYZE = %+v, want SEARCH orders USING INDEX idx_low_card (status=?)", eqpBefore.Rows)
	}

	wrBefore, err := eng.Query(ctx, `EXPLAIN QUERY PLAN SELECT payload FROM wr_events WHERE tenant = 't_alpha' AND trace_id = 'trace_17'`)
	if err != nil {
		t.Fatalf("WITHOUT ROWID EQP before ANALYZE: %v", err)
	}
	if len(wrBefore.Rows) != 1 || !strings.Contains(wrBefore.Rows[0][3].Text(), "USING PRIMARY KEY (tenant=?)") {
		t.Fatalf("WITHOUT ROWID EQP before ANALYZE = %+v, want USING PRIMARY KEY (tenant=?)", wrBefore.Rows)
	}

	// 2. Run ANALYZE and verify exact sqlite_stat1 contents.
	mustExecSQL(t, eng, `ANALYZE;`)

	statRes, err := eng.Query(ctx, `SELECT tbl, COALESCE(idx, '<NULL>'), stat FROM sqlite_stat1 ORDER BY tbl, COALESCE(idx, '')`)
	if err != nil {
		t.Fatalf("SELECT sqlite_stat1: %v", err)
	}
	gotStats := make(map[string]string)
	for _, r := range statRes.Rows {
		gotStats[r[0].Text()+"/"+r[1].Text()] = r[2].Text()
	}
	wantStats := map[string]string{
		"orders/idx_high_card":   "1000 1",
		"orders/idx_low_card":    "1000 500",
		"orders/idx_region_cust": "1000 250 1",
		"unindexed_notes/<NULL>": "3",
		"wr_events/idx_wr_trace": "400 1",
		"wr_events/wr_events":    "400 200 1",
	}
	for k, want := range wantStats {
		if gotStats[k] != want {
			t.Fatalf("sqlite_stat1[%s] = %q, want %q (all: %v)", k, gotStats[k], want, gotStats)
		}
	}

	// 3. After ANALYZE: cost-based planner flips to idx_high_card (1 row vs 500 rows) and idx_wr_trace (1 row vs 200 rows).
	eqpAfter, err := eng.Query(ctx, `EXPLAIN QUERY PLAN SELECT id, amount FROM orders WHERE status = 'open' AND customer_id = 'cust_42'`)
	if err != nil {
		t.Fatalf("EQP after ANALYZE: %v", err)
	}
	if len(eqpAfter.Rows) != 1 || !strings.Contains(eqpAfter.Rows[0][3].Text(), "USING INDEX idx_high_card (customer_id=?)") {
		t.Fatalf("EQP after ANALYZE = %+v, want SEARCH orders USING INDEX idx_high_card (customer_id=?)", eqpAfter.Rows)
	}

	qRes, err := eng.Query(ctx, `SELECT id, amount FROM orders WHERE status = 'open' AND customer_id = ?`, "cust_42")
	if err != nil {
		t.Fatalf("SELECT after ANALYZE: %v", err)
	}
	if len(qRes.Rows) != 1 || qRes.Rows[0][0].Int64() != 42 || qRes.Rows[0][1].Int64() != 420 {
		t.Fatalf("SELECT rows = %+v, want [(42, 420)]", qRes.Rows)
	}

	wrAfter, err := eng.Query(ctx, `EXPLAIN QUERY PLAN SELECT payload FROM wr_events WHERE tenant = 't_alpha' AND trace_id = 'trace_17'`)
	if err != nil {
		t.Fatalf("WITHOUT ROWID EQP after ANALYZE: %v", err)
	}
	if len(wrAfter.Rows) != 1 || !strings.Contains(wrAfter.Rows[0][3].Text(), "USING INDEX idx_wr_trace (trace_id=?)") {
		t.Fatalf("WITHOUT ROWID EQP after ANALYZE = %+v, want USING INDEX idx_wr_trace (trace_id=?)", wrAfter.Rows)
	}

	wrQ, err := eng.Query(ctx, `SELECT payload FROM wr_events WHERE tenant = 't_alpha' AND trace_id = 'trace_17'`)
	if err != nil {
		t.Fatalf("WITHOUT ROWID SELECT after ANALYZE: %v", err)
	}
	if len(wrQ.Rows) != 1 || wrQ.Rows[0][0].Text() != "ok" {
		t.Fatalf("WITHOUT ROWID SELECT rows = %+v, want [('ok')]", wrQ.Rows)
	}

	// Targeted ANALYZE <table_or_index> & DROP INDEX cleanup.
	mustExecSQL(t, eng, `DROP INDEX idx_region_cust;`)
	mustExecSQL(t, eng, `ANALYZE idx_high_card;`)

	// 4. Close and reopen: sqlite_stat1 MUST load automatically on OpenEngine and keep high-selectivity plans!
	if err := eng.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	eng2, err := OpenEngine(dbPath)
	if err != nil {
		t.Fatalf("Re-open OpenEngine: %v", err)
	}
	defer eng2.Close()

	eqpReload, err := eng2.Query(ctx, `EXPLAIN QUERY PLAN SELECT id, amount FROM orders WHERE status = 'open' AND customer_id = 'cust_42'`)
	if err != nil {
		t.Fatalf("EQP after reload: %v", err)
	}
	if len(eqpReload.Rows) != 1 || !strings.Contains(eqpReload.Rows[0][3].Text(), "USING INDEX idx_high_card (customer_id=?)") {
		t.Fatalf("EQP after reload = %+v, want SEARCH orders USING INDEX idx_high_card (customer_id=?)", eqpReload.Rows)
	}

	msgs, err := eng2.IntegrityCheck()
	if err != nil || len(msgs) != 1 || msgs[0] != "ok" {
		t.Fatalf("IntegrityCheck = %v, %v", msgs, err)
	}
	if err := eng2.Close(); err != nil {
		t.Fatalf("Close eng2: %v", err)
	}

	rep, err := InspectFile(dbPath)
	if err != nil {
		t.Fatalf("InspectFile: %v", err)
	}
	if !rep.IntegrityOK || len(rep.Stat1Entries) != 5 {
		t.Fatalf("InspectFile IntegrityOK=%v Stat1Entries=%+v (want 5)", rep.IntegrityOK, rep.Stat1Entries)
	}
	foundOrdersReport := false
	for _, tr := range rep.Tables {
		if tr.Name == "orders" {
			foundOrdersReport = true
			if len(tr.Stat1Entries) != 2 {
				t.Fatalf("TableReport(orders).Stat1Entries = %+v, want 2 entries", tr.Stat1Entries)
			}
		}
	}
	if !foundOrdersReport {
		t.Fatalf("orders table missing from InspectFile report")
	}

	if out, ran := runSQLite3CLI(t, dbPath, "PRAGMA integrity_check;"); ran && out != "ok" {
		t.Fatalf("/usr/bin/sqlite3 PRAGMA integrity_check = %q, want ok", out)
	}
}

func TestV050GeneratedColumnsStoredVirtualIndexesAndSQLite3Parity(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "v050_generated.db")

	eng, err := OpenEngine(dbPath)
	if err != nil {
		t.Fatalf("OpenEngine: %v", err)
	}
	defer eng.Close()

	// Verify schema-level validation errors on invalid generated column declarations.
	for _, badSQL := range []string{
		`CREATE TABLE bad_loop (a INT, g1 INT AS (g2 + 1), g2 INT AS (g1 + 1));`,
		`CREATE TABLE bad_self (a INT, g INT GENERATED ALWAYS AS (g * 2) STORED);`,
		`CREATE TABLE bad_pk (a INT, g INT GENERATED ALWAYS AS (a * 2) STORED PRIMARY KEY);`,
		`CREATE TABLE bad_pk2 (a INT, g INT AS (a * 2), PRIMARY KEY (a, g));`,
		`CREATE TABLE bad_dflt (a INT, g INT DEFAULT 5 GENERATED ALWAYS AS (a * 2) VIRTUAL);`,
	} {
		if _, err := eng.Exec(ctx, badSQL); err == nil {
			t.Fatalf("expected error for invalid generated DDL: %s", badSQL)
		}
	}

	// Create both a rowid table and a WITHOUT ROWID table containing BOTH VIRTUAL and STORED columns
	// (including a VIRTUAL column interleaved BEFORE later physical columns to prove SQLite3 on-disk
	// record format omits VIRTUAL slots and stores STORED slots!).
	mustExecSQL(t, eng, `
		CREATE TABLE products (
			id INTEGER PRIMARY KEY,
			brand TEXT NOT NULL,
			slug_virt TEXT GENERATED ALWAYS AS (lower(brand) || '-' || lower(sku)) VIRTUAL,
			sku TEXT NOT NULL,
			unit_cents INTEGER NOT NULL,
			qty INTEGER NOT NULL DEFAULT 2,
			subtotal_stored INTEGER GENERATED ALWAYS AS (unit_cents * qty) STORED NOT NULL CHECK (subtotal_stored >= 0),
			badge_default_virt TEXT AS (upper(sku) || ':' || CAST(subtotal_stored AS TEXT))
		);
		CREATE UNIQUE INDEX idx_products_slug_virt ON products(slug_virt);
		CREATE INDEX idx_products_subtotal_stored ON products(subtotal_stored);

		CREATE TABLE kv_metrics (
			ns TEXT NOT NULL,
			metric TEXT NOT NULL,
			val INTEGER NOT NULL,
			val_triple_virt INTEGER AS (val * 3) VIRTUAL,
			val_plus_stored INTEGER GENERATED ALWAYS AS (val + 100) STORED,
			tag TEXT NOT NULL,
			PRIMARY KEY (ns, metric)
		) WITHOUT ROWID;
		CREATE INDEX idx_kv_virt ON kv_metrics(val_triple_virt);
		CREATE INDEX idx_kv_stor ON kv_metrics(val_plus_stored);
	`)

	// Implicit INSERT expects ONLY the 5 non-generated columns on products and 4 non-generated columns on kv_metrics.
	mustExecSQL(t, eng, `
		INSERT INTO products VALUES (1, 'RawGo', 'ENG-01', 1500, 3);
		INSERT INTO products(id, brand, sku, unit_cents) VALUES (2, 'Acme', 'BOLT-9', 450);
		INSERT INTO kv_metrics VALUES ('core', 'ops', 25, 'live');
		INSERT INTO kv_metrics VALUES ('core', 'lat', 7, 'p99');
	`)

	// Direct writes to VIRTUAL or STORED generated columns MUST be rejected.
	for _, writeErrSQL := range []struct {
		sql     string
		wantSub string
	}{
		{`INSERT INTO products(id, brand, sku, unit_cents, qty, slug_virt) VALUES (3, 'X', 'Y', 10, 1, 'x-y')`, "cannot INSERT into generated column"},
		{`INSERT INTO products(id, brand, sku, unit_cents, qty, subtotal_stored) VALUES (3, 'X', 'Y', 10, 1, 10)`, "cannot INSERT into generated column"},
		{`UPDATE products SET slug_virt = 'override' WHERE id = 1`, "cannot UPDATE generated column"},
		{`UPDATE products SET subtotal_stored = 999 WHERE id = 9999`, "cannot UPDATE generated column"},
		{`INSERT INTO kv_metrics(ns, metric, val, tag, val_triple_virt) VALUES ('a', 'b', 1, 't', 3)`, "cannot INSERT into generated column"},
		{`UPDATE kv_metrics SET val_plus_stored = 10 WHERE ns = 'missing'`, "cannot UPDATE generated column"},
	} {
		_, err := eng.Exec(ctx, writeErrSQL.sql)
		if err == nil || !strings.Contains(err.Error(), writeErrSQL.wantSub) {
			t.Fatalf("SQL %q error = %v, want substring %q", writeErrSQL.sql, err, writeErrSQL.wantSub)
		}
	}

	// UNIQUE index on VIRTUAL column and CHECK constraint on STORED column must be enforced!
	if _, err := eng.Exec(ctx, `INSERT INTO products VALUES (3, 'rawgo', 'eng-01', 100, 1)`); !errors.Is(err, ErrConstraint) {
		t.Fatalf("expected UNIQUE constraint error on VIRTUAL column index, got: %v", err)
	}
	if _, err := eng.Exec(ctx, `INSERT INTO products VALUES (3, 'RawGo', 'NEG-01', -100, 2)`); !errors.Is(err, ErrConstraint) {
		t.Fatalf("expected CHECK constraint error on STORED column, got: %v", err)
	}

	// UPDATE base columns -> recomputes STORED & VIRTUAL columns and maintains secondary indexes cleanly.
	mustExecSQL(t, eng, `
		UPDATE products SET brand = 'Apex', qty = 10 WHERE id = 1;
		UPDATE kv_metrics SET val = 40 WHERE ns = 'core' AND metric = 'ops';
	`)

	// Verify index seeks on VIRTUAL and STORED columns via EXPLAIN QUERY PLAN and SELECT.
	eqpVirt, err := eng.Query(ctx, `EXPLAIN QUERY PLAN SELECT id, badge_default_virt FROM products WHERE slug_virt = 'apex-eng-01'`)
	if err != nil {
		t.Fatalf("EQP virtual index: %v", err)
	}
	if len(eqpVirt.Rows) != 1 || !strings.Contains(eqpVirt.Rows[0][3].Text(), "idx_products_slug_virt") {
		t.Fatalf("EQP virtual index = %+v, want idx_products_slug_virt", eqpVirt.Rows)
	}

	selVirt, err := eng.Query(ctx, `SELECT id, subtotal_stored, badge_default_virt FROM products WHERE slug_virt = 'apex-eng-01'`)
	if err != nil {
		t.Fatalf("SELECT by virtual index: %v", err)
	}
	if len(selVirt.Rows) != 1 || selVirt.Rows[0][0].Int64() != 1 || selVirt.Rows[0][1].Int64() != 15000 || selVirt.Rows[0][2].Text() != "ENG-01:15000" {
		t.Fatalf("SELECT by virtual index got %+v", selVirt.Rows)
	}

	selKV, err := eng.Query(ctx, `SELECT ns, metric, val, val_triple_virt, val_plus_stored, tag FROM kv_metrics WHERE val_triple_virt = 120`)
	if err != nil {
		t.Fatalf("SELECT kv_metrics by virtual index: %v", err)
	}
	if len(selKV.Rows) != 1 || selKV.Rows[0][1].Text() != "ops" || selKV.Rows[0][4].Int64() != 140 || selKV.Rows[0][5].Text() != "live" {
		t.Fatalf("SELECT kv_metrics got %+v", selKV.Rows)
	}

	// Verify PRAGMA table_info (omits generated) vs PRAGMA table_xinfo (hidden=0, 2, 3).
	tiRes, err := eng.Query(ctx, `PRAGMA table_info(products)`)
	if err != nil || len(tiRes.Rows) != 5 {
		t.Fatalf("PRAGMA table_info(products) rows=%d err=%v, want 5 non-generated columns", len(tiRes.Rows), err)
	}
	txiRes, err := eng.Query(ctx, `PRAGMA table_xinfo(products)`)
	if err != nil || len(txiRes.Rows) != 8 {
		t.Fatalf("PRAGMA table_xinfo(products) rows=%d err=%v, want 8 total columns", len(txiRes.Rows), err)
	}
	if txiRes.Rows[2][6].Int64() != 2 || txiRes.Rows[6][6].Int64() != 3 || txiRes.Rows[7][6].Int64() != 2 {
		t.Fatalf("PRAGMA table_xinfo hidden flags = [%d, %d, %d], want [2, 3, 2]",
			txiRes.Rows[2][6].Int64(), txiRes.Rows[6][6].Int64(), txiRes.Rows[7][6].Int64())
	}

	msgs, err := eng.IntegrityCheck()
	if err != nil || len(msgs) != 1 || msgs[0] != "ok" {
		t.Fatalf("eng.IntegrityCheck() = %v, %v", msgs, err)
	}
	if err := eng.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// InspectFile generated column metadata check.
	rep, err := InspectFile(dbPath)
	if err != nil {
		t.Fatalf("InspectFile: %v", err)
	}
	if !rep.IntegrityOK {
		t.Fatalf("InspectFile IntegrityOK = false: %v", rep.IntegrityMessages)
	}
	foundProducts := false
	for _, tr := range rep.Tables {
		if tr.Name == "products" {
			foundProducts = true
			if len(tr.GeneratedColumns) != 3 {
				t.Fatalf("products GeneratedColumns = %+v, want 3", tr.GeneratedColumns)
			}
			if tr.GeneratedColumns[0].Stored || !tr.GeneratedColumns[1].Stored || tr.GeneratedColumns[2].Stored {
				t.Fatalf("products GeneratedColumns Stored flags = %+v, want [false, true, false]", tr.GeneratedColumns)
			}
		}
	}
	if !foundProducts {
		t.Fatalf("products table missing in InspectFile")
	}

	// Bidirectional /usr/bin/sqlite3 binary format & SELECT parity proof!
	if icOut, ran := runSQLite3CLI(t, dbPath, "PRAGMA integrity_check;"); ran {
		if icOut != "ok" {
			t.Fatalf("/usr/bin/sqlite3 PRAGMA integrity_check = %q, want ok", icOut)
		}
		prodOut, _ := runSQLite3CLI(t, dbPath,
			"SELECT id, brand, slug_virt, sku, unit_cents, qty, subtotal_stored, badge_default_virt FROM products ORDER BY id;")
		wantProdOut := "1|Apex|apex-eng-01|ENG-01|1500|10|15000|ENG-01:15000\n2|Acme|acme-bolt-9|BOLT-9|450|2|900|BOLT-9:900"
		if strings.ReplaceAll(prodOut, "\r\n", "\n") != wantProdOut {
			t.Fatalf("/usr/bin/sqlite3 SELECT products =\n%s\nwant:\n%s", prodOut, wantProdOut)
		}

		kvOut, _ := runSQLite3CLI(t, dbPath,
			"SELECT ns, metric, val, val_triple_virt, val_plus_stored, tag FROM kv_metrics ORDER BY ns, metric;")
		wantKVOut := "core|lat|7|21|107|p99\ncore|ops|40|120|140|live"
		if strings.ReplaceAll(kvOut, "\r\n", "\n") != wantKVOut {
			t.Fatalf("/usr/bin/sqlite3 SELECT kv_metrics =\n%s\nwant:\n%s", kvOut, wantKVOut)
		}

		// Now insert rows FROM /usr/bin/sqlite3 and verify RawGo decodes and integrity-checks them cleanly!
		runSQLite3CLI(t, dbPath, `
			INSERT INTO products VALUES (3, 'Zen', 'Z-99', 800, 5);
			INSERT INTO kv_metrics VALUES ('edge', 'rps', 12, 'cdn');
		`)

		reEng, err := OpenEngine(dbPath)
		if err != nil {
			t.Fatalf("Reopen after sqlite3 insert: %v", err)
		}
		defer reEng.Close()

		msgs2, err := reEng.IntegrityCheck()
		if err != nil || len(msgs2) != 1 || msgs2[0] != "ok" {
			t.Fatalf("RawGo IntegrityCheck after sqlite3 write = %v, %v", msgs2, err)
		}
		r3, err := reEng.Query(ctx, `SELECT slug_virt, subtotal_stored, badge_default_virt FROM products WHERE slug_virt = 'zen-z-99'`)
		if err != nil || len(r3.Rows) != 1 || r3.Rows[0][1].Int64() != 4000 || r3.Rows[0][2].Text() != "Z-99:4000" {
			t.Fatalf("RawGo read of sqlite3-written generated row = %+v, err=%v", r3, err)
		}
	}
}

func TestV050OnlineHotSnapshotBackupToAndVacuumInto(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	srcPath := filepath.Join(dir, "live_wal.db")
	backupAPIPath := filepath.Join(dir, "hot_backup_api.db")
	backupVacuumPath := filepath.Join(dir, "hot_backup_vacuum.db")

	eng, err := OpenEngine(srcPath)
	if err != nil {
		t.Fatalf("OpenEngine: %v", err)
	}
	defer eng.Close()

	mustExecSQL(t, eng, `
		PRAGMA journal_mode = WAL;
		PRAGMA user_version = 505;

		CREATE TABLE ledger (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			category TEXT NOT NULL,
			code TEXT NOT NULL,
			cents INTEGER NOT NULL,
			tax_stored INTEGER GENERATED ALWAYS AS ((cents * 8) / 100) STORED,
			label_virt TEXT AS (category || ':' || code) VIRTUAL
		);
		CREATE INDEX idx_ledger_cat ON ledger(category);
		CREATE UNIQUE INDEX idx_ledger_label ON ledger(label_virt);

		CREATE TABLE audit_log (
			entry_id INTEGER PRIMARY KEY,
			note TEXT NOT NULL
		);

		CREATE TRIGGER trg_ledger_audit AFTER INSERT ON ledger
		BEGIN
			INSERT INTO audit_log(note) VALUES ('added:' || NEW.label_virt);
		END;

		CREATE VIEW v_ledger_totals AS
			SELECT category, COUNT(*) AS cnt, SUM(cents + tax_stored) AS gross_cents
			FROM ledger
			GROUP BY category;

		CREATE TABLE wr_configs (
			env TEXT NOT NULL,
			k TEXT NOT NULL,
			v TEXT NOT NULL,
			upper_v TEXT AS (upper(v)) VIRTUAL,
			PRIMARY KEY (env, k)
		) WITHOUT ROWID;
		CREATE INDEX idx_wr_configs_uv ON wr_configs(upper_v);

		CREATE VIRTUAL TABLE docs_fts USING fts5(title, body);
		CREATE VIRTUAL TABLE geo_boxes USING rtree(id, minX, maxX, minY, maxY);
	`)

	mustExecSQL(t, eng, `BEGIN;`)
	for i := 1; i <= 160; i++ {
		cat := "standard"
		if i%4 == 0 {
			cat = "priority"
		}
		if _, err := eng.Exec(ctx, `INSERT INTO ledger(category, code, cents) VALUES (?, ?, ?)`,
			cat, fmt.Sprintf("C-%04d", i), i*100); err != nil {
			t.Fatalf("insert ledger %d: %v", i, err)
		}
	}
	// Delete half the rows so source B-Trees & pages have churn / freelist / uncheckpointed WAL frames!
	mustExecSQL(t, eng, `
		DELETE FROM ledger WHERE id <= 80;
		INSERT INTO wr_configs VALUES ('prod', 'region', 'us-east-1'), ('staging', 'region', 'eu-west-1');
		INSERT INTO docs_fts(rowid, title, body) VALUES (1, 'Hot Backup', 'Consistent online snapshot without blocking readers'), (2, 'Analyzer', 'Cost based index selection with sqlite_stat1');
		INSERT INTO geo_boxes VALUES (10, 0.0, 10.0, 0.0, 10.0), (20, 5.0, 15.0, 5.0, 15.0);
		COMMIT;
		ANALYZE;
	`)

	// Verify safety guards: empty path, :memory:, active open DB path, cancelled context, and VACUUM inside tx.
	if err := eng.BackupTo(ctx, ""); err == nil {
		t.Fatalf("expected error for empty BackupTo path")
	}
	if err := eng.BackupTo(ctx, ":memory:"); err == nil {
		t.Fatalf("expected error for :memory: BackupTo path")
	}
	if err := eng.BackupTo(ctx, srcPath); err == nil {
		t.Fatalf("expected error when attempting to overwrite active open DB path")
	}
	if err := eng.BackupTo(ctx, srcPath+"-wal"); err == nil {
		t.Fatalf("expected error when attempting to overwrite active WAL path")
	}

	cancelCtx, cancel := context.WithCancel(ctx)
	cancel()
	cancelledDst := filepath.Join(dir, "cancelled.db")
	if err := eng.BackupTo(cancelCtx, cancelledDst); !errors.Is(err, context.Canceled) {
		t.Fatalf("BackupTo with cancelled ctx = %v, want context.Canceled", err)
	}
	if _, statErr := os.Stat(cancelledDst + ".tmp"); !os.IsNotExist(statErr) {
		t.Fatalf("expected no .tmp file left behind after cancelled BackupTo")
	}

	mustExecSQL(t, eng, `BEGIN;`)
	if _, err := eng.Exec(ctx, `VACUUM INTO ?`, backupVacuumPath); !errors.Is(err, ErrTransactionState) {
		t.Fatalf("expected ErrTransactionState for VACUUM INTO inside explicit tx, got: %v", err)
	}
	mustExecSQL(t, eng, `ROLLBACK;`)

	// Run concurrent WAL readers alongside eng.BackupTo(ctx, backupAPIPath) to prove online non-blocking snapshot!
	var wg sync.WaitGroup
	errCh := make(chan error, 5)
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for iter := 0; iter < 15; iter++ {
				qr, qerr := eng.Query(ctx, `SELECT COUNT(*) FROM ledger WHERE label_virt = 'priority:C-0100'`)
				if qerr != nil {
					errCh <- qerr
					return
				}
				if len(qr.Rows) != 1 || qr.Rows[0][0].Int64() != 1 {
					errCh <- fmt.Errorf("unexpected concurrent query result: %+v", qr.Rows)
					return
				}
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		if berr := eng.BackupTo(ctx, backupAPIPath); berr != nil {
			errCh <- berr
		}
	}()
	wg.Wait()
	close(errCh)
	for gerr := range errCh {
		t.Fatalf("concurrent BackupTo / reader error: %v", gerr)
	}

	// Also execute SQL `VACUUM INTO ?` with bound parameter.
	if _, err := eng.Exec(ctx, `VACUUM INTO ?`, backupVacuumPath); err != nil {
		t.Fatalf("VACUUM INTO ?: %v", err)
	}

	// Verify BOTH snapshots via InspectFile, /usr/bin/sqlite3 PRAGMA integrity_check, and reopened queries!
	for _, snapPath := range []string{backupAPIPath, backupVacuumPath} {
		if _, walErr := os.Stat(snapPath + "-wal"); !os.IsNotExist(walErr) {
			t.Fatalf("snapshot %s should be single-file without -wal sidecar", snapPath)
		}
		rep, err := InspectFile(snapPath)
		if err != nil {
			t.Fatalf("InspectFile(%s): %v", snapPath, err)
		}
		if !rep.IntegrityOK {
			t.Fatalf("snapshot %s IntegrityOK=false: %v", snapPath, rep.IntegrityMessages)
		}
		if rep.Pages.FreelistPages != 0 || rep.Header.TotalFreelistPages != 0 {
			t.Fatalf("snapshot %s freelist pages = %d/%d, want 0", snapPath, rep.Pages.FreelistPages, rep.Header.TotalFreelistPages)
		}
		if rep.JournalMode != "delete" || rep.WALEnabled {
			t.Fatalf("snapshot %s journalMode=%q wal=%v, want single-file delete mode", snapPath, rep.JournalMode, rep.WALEnabled)
		}
		if rep.Header.UserVersion != 505 {
			t.Fatalf("snapshot %s user_version = %d, want 505", snapPath, rep.Header.UserVersion)
		}
		if len(rep.Views) != 1 || len(rep.Triggers) != 1 || len(rep.VirtualTables) != 2 || len(rep.Stat1Entries) == 0 {
			t.Fatalf("snapshot %s missing catalog objects: views=%d triggers=%d vtabs=%d stat1=%d",
				snapPath, len(rep.Views), len(rep.Triggers), len(rep.VirtualTables), len(rep.Stat1Entries))
		}

		if out, ran := runSQLite3CLI(t, snapPath, "PRAGMA integrity_check;"); ran && out != "ok" {
			t.Fatalf("/usr/bin/sqlite3 PRAGMA integrity_check on %s = %q, want ok", snapPath, out)
		}

		snapEng, err := OpenEngine(snapPath)
		if err != nil {
			t.Fatalf("OpenEngine(%s): %v", snapPath, err)
		}

		// Verify view, generated columns, WITHOUT ROWID, FTS5, R-Tree, triggers, sqlite_sequence, and sqlite_stat1!
		vRes, err := snapEng.Query(ctx, `SELECT category, cnt FROM v_ledger_totals ORDER BY category`)
		if err != nil || len(vRes.Rows) != 2 || vRes.Rows[0][1].Int64() != 20 || vRes.Rows[1][1].Int64() != 60 {
			t.Fatalf("snapshot view query = %+v, err=%v", vRes, err)
		}

		ftsRes, err := snapEng.Query(ctx, `SELECT title FROM docs_fts WHERE docs_fts MATCH 'snapshot'`)
		if err != nil || len(ftsRes.Rows) != 1 || ftsRes.Rows[0][0].Text() != "Hot Backup" {
			t.Fatalf("snapshot FTS query = %+v, err=%v", ftsRes, err)
		}

		rtRes, err := snapEng.Query(ctx, `SELECT id FROM geo_boxes WHERE minX <= 6.0 AND maxX >= 6.0 ORDER BY id`)
		if err != nil || len(rtRes.Rows) != 2 {
			t.Fatalf("snapshot R-Tree query = %+v, err=%v", rtRes, err)
		}

		wrRes, err := snapEng.Query(ctx, `SELECT env, v FROM wr_configs WHERE upper_v = 'US-EAST-1'`)
		if err != nil || len(wrRes.Rows) != 1 || wrRes.Rows[0][0].Text() != "prod" {
			t.Fatalf("snapshot WITHOUT ROWID virtual-index query = %+v, err=%v", wrRes, err)
		}

		eqpSnap, err := snapEng.Query(ctx, `EXPLAIN QUERY PLAN SELECT id, tax_stored FROM ledger WHERE category = 'standard' AND label_virt = 'standard:C-0101'`)
		if err != nil || len(eqpSnap.Rows) != 1 || !strings.Contains(eqpSnap.Rows[0][3].Text(), "idx_ledger_label") {
			t.Fatalf("snapshot cost-based EQP = %+v, err=%v (want idx_ledger_label)", eqpSnap, err)
		}

		// Insert a new ledger row in the snapshot to prove sqlite_sequence AUTOINCREMENT & trigger survived!
		insRes, err := snapEng.Exec(ctx, `INSERT INTO ledger(category, code, cents) VALUES ('priority', 'C-9999', 500)`)
		if err != nil || insRes.LastInsertID != 161 {
			t.Fatalf("snapshot AUTOINCREMENT insert id = %d, err=%v (want 161)", insRes.LastInsertID, err)
		}
		trigCheck, err := snapEng.Query(ctx, `SELECT COUNT(*) FROM audit_log WHERE note = 'added:priority:C-9999'`)
		if err != nil || trigCheck.Rows[0][0].Int64() != 1 {
			t.Fatalf("snapshot trigger check = %+v, err=%v", trigCheck, err)
		}

		if err := snapEng.Close(); err != nil {
			t.Fatalf("snapEng.Close: %v", err)
		}
	}
}
