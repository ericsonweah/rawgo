package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestV030TriggersViewsAndRaiseSemantics(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "triggers_v030.sqlite")

	eng, err := OpenEngine(dbPath)
	if err != nil {
		t.Fatalf("OpenEngine: %v", err)
	}
	defer func() {
		if eng != nil {
			_ = eng.Close()
		}
	}()

	mustExec := func(q string, args ...any) ExecResult {
		t.Helper()
		res, err := eng.Exec(ctx, q, args...)
		if err != nil {
			t.Fatalf("Exec(%q) failed: %v", q, err)
		}
		return res
	}

	mustExec(`
		CREATE TABLE products (
			id INTEGER PRIMARY KEY,
			sku TEXT NOT NULL UNIQUE,
			name TEXT NOT NULL,
			price_cents INTEGER NOT NULL DEFAULT 100,
			stock INTEGER NOT NULL DEFAULT 0
		);
		CREATE TABLE audit_log (
			id INTEGER PRIMARY KEY,
			event TEXT NOT NULL,
			ref_id INTEGER,
			detail TEXT
		);
	`)

	// BEFORE INSERT: skip rows with sku = 'SKIP' via RAISE(IGNORE), reject negative price via RAISE(ABORT),
	// and record resolved default values from NEW.price_cents.
	mustExec(`
		CREATE TRIGGER trg_products_bi
		BEFORE INSERT ON products
		FOR EACH ROW
		BEGIN
			SELECT CASE
				WHEN NEW.sku = 'SKIP' THEN RAISE(IGNORE)
				WHEN NEW.price_cents < 0 THEN RAISE(ABORT, 'negative product price disallowed')
			END;
			INSERT INTO audit_log(event, ref_id, detail) VALUES ('BI', NEW.id, NEW.sku || ':' || CAST(NEW.price_cents AS TEXT));
		END;
	`)

	// AFTER INSERT: verify NEW.id and NEW.rowid hold the newly auto-assigned INTEGER PRIMARY KEY.
	mustExec(`
		CREATE TRIGGER trg_products_ai
		AFTER INSERT ON products
		BEGIN
			INSERT INTO audit_log(event, ref_id, detail) VALUES ('AI', NEW.id, 'rowid=' || CAST(NEW.rowid AS TEXT) || ':' || NEW.sku);
		END;
	`)

	// UPDATE OF price_cents: fire ONLY when price_cents is in the SET list, not when name/stock alone changes.
	mustExec(`
		CREATE TRIGGER trg_products_au_price
		AFTER UPDATE OF price_cents ON products
		WHEN OLD.price_cents != NEW.price_cents
		BEGIN
			INSERT INTO audit_log(event, ref_id, detail)
			VALUES ('PRICE_CHG', NEW.id, CAST(OLD.price_cents AS TEXT) || '->' || CAST(NEW.price_cents AS TEXT));
		END;
	`)

	// BEFORE DELETE: protect 'CORE-1' with RAISE(ROLLBACK, ...), skip 'PINNED-1' with RAISE(IGNORE), log AFTER DELETE.
	mustExec(`
		CREATE TRIGGER trg_products_bd
		BEFORE DELETE ON products
		BEGIN
			SELECT CASE
				WHEN OLD.sku = 'CORE-1' THEN RAISE(ROLLBACK, 'cannot delete core SKU')
				WHEN OLD.sku = 'PINNED-1' THEN RAISE(IGNORE)
			END;
		END;
	`)
	mustExec(`
		CREATE TRIGGER trg_products_ad
		AFTER DELETE ON products
		BEGIN
			INSERT INTO audit_log(event, ref_id, detail) VALUES ('AD', OLD.id, OLD.sku);
		END;
	`)

	// Insert multi-row batch containing a RAISE(IGNORE) row and default price_cents resolution.
	insRes := mustExec(`
		INSERT INTO products(sku, name) VALUES
			('CORE-1', 'Core Engine'),
			('SKIP', 'Ignored Item'),
			('PINNED-1', 'Pinned Widget');
	`)
	if insRes.RowsAffected != 2 {
		t.Fatalf("RowsAffected = %d, want 2 (SKIP row ignored by BEFORE INSERT)", insRes.RowsAffected)
	}
	if insRes.LastInsertID != 2 {
		t.Fatalf("LastInsertID = %d, want 2 (preserved across trigger audit inserts)", insRes.LastInsertID)
	}

	// Verify AFTER INSERT captured real auto-assigned NEW.id (1 and 2) and default price_cents (100).
	qr, err := eng.Query(ctx, `SELECT event, ref_id, detail FROM audit_log ORDER BY id`)
	if err != nil {
		t.Fatalf("Query audit_log: %v", err)
	}
	if len(qr.Rows) != 4 {
		t.Fatalf("audit_log rows = %d, want 4; rows=%v", len(qr.Rows), qr.Rows)
	}
	if qr.Rows[1][0].AsString() != "AI" || qr.Rows[1][1].Int64() != 1 || qr.Rows[1][2].AsString() != "rowid=1:CORE-1" {
		t.Fatalf("unexpected AI row 1: %v", qr.Rows[1])
	}
	if qr.Rows[3][0].AsString() != "AI" || qr.Rows[3][1].Int64() != 2 || qr.Rows[3][2].AsString() != "rowid=2:PINNED-1" {
		t.Fatalf("unexpected AI row 2: %v", qr.Rows[3])
	}

	// Updating stock/name alone must NOT fire UPDATE OF price_cents trigger.
	mustExec(`UPDATE products SET stock = 25, name = 'Core Engine v3' WHERE sku = 'CORE-1'`)
	qr, _ = eng.Query(ctx, `SELECT COUNT(*) FROM audit_log WHERE event = 'PRICE_CHG'`)
	if qr.Rows[0][0].Int64() != 0 {
		t.Fatalf("UPDATE OF price_cents fired on non-price update!")
	}

	// Updating price_cents MUST fire UPDATE OF price_cents trigger.
	mustExec(`UPDATE products SET price_cents = 250 WHERE sku = 'CORE-1'`)
	qr, _ = eng.Query(ctx, `SELECT ref_id, detail FROM audit_log WHERE event = 'PRICE_CHG'`)
	if len(qr.Rows) != 1 || qr.Rows[0][0].Int64() != 1 || qr.Rows[0][1].AsString() != "100->250" {
		t.Fatalf("unexpected PRICE_CHG audit row: %v", qr.Rows)
	}

	// Test RAISE(ABORT) inside explicit transaction: aborts statement, keeps outer transaction open!
	mustExec(`BEGIN`)
	mustExec(`INSERT INTO products(sku, name, price_cents) VALUES ('TEMP-OK', 'Valid In Tx', 500)`)
	if _, err := eng.Exec(ctx, `INSERT INTO products(sku, name, price_cents) VALUES ('BAD-NEG', 'Negative', -10)`); err == nil || !strings.Contains(err.Error(), "negative product price disallowed") {
		t.Fatalf("expected RAISE(ABORT) error, got: %v", err)
	}
	// Outer transaction is still active; commit TEMP-OK!
	mustExec(`COMMIT`)

	qr, _ = eng.Query(ctx, `SELECT sku FROM products ORDER BY id`)
	if len(qr.Rows) != 3 || qr.Rows[2][0].AsString() != "TEMP-OK" {
		t.Fatalf("expected TEMP-OK committed after RAISE(ABORT) statement rollback, got %v", qr.Rows)
	}

	// Test RAISE(IGNORE) on DELETE: 'PINNED-1' is skipped, 'TEMP-OK' is deleted!
	delRes := mustExec(`DELETE FROM products WHERE sku IN ('PINNED-1', 'TEMP-OK')`)
	if delRes.RowsAffected != 1 {
		t.Fatalf("DELETE RowsAffected = %d, want 1 (PINNED-1 skipped via RAISE(IGNORE))", delRes.RowsAffected)
	}

	// Test RAISE(ROLLBACK) inside explicit transaction: aborts statement AND rolls back active transaction!
	mustExec(`BEGIN`)
	mustExec(`INSERT INTO products(sku, name, price_cents) VALUES ('VANISH-1', 'Should Rollback', 999)`)
	if _, err := eng.Exec(ctx, `DELETE FROM products WHERE sku = 'CORE-1'`); err == nil || !strings.Contains(err.Error(), "cannot delete core SKU") {
		t.Fatalf("expected RAISE(ROLLBACK) error, got: %v", err)
	}
	// Verify transaction was rolled back automatically (COMMIT now fails with no active tx, and VANISH-1 is gone).
	if _, err := eng.Exec(ctx, `COMMIT`); err == nil {
		t.Fatalf("expected no active transaction after RAISE(ROLLBACK)")
	}
	qr, _ = eng.Query(ctx, `SELECT COUNT(*) FROM products WHERE sku = 'VANISH-1'`)
	if qr.Rows[0][0].Int64() != 0 {
		t.Fatalf("VANISH-1 survived RAISE(ROLLBACK)")
	}

	// Views + INSTEAD OF INSERT / UPDATE / DELETE triggers.
	mustExec(`
		CREATE VIEW v_inventory(code, label, dollars) AS
			SELECT sku, name, price_cents / 100 FROM products;

		CREATE TRIGGER trg_v_inv_ins
		INSTEAD OF INSERT ON v_inventory
		BEGIN
			INSERT INTO products(sku, name, price_cents)
			VALUES (NEW.code, NEW.label, NEW.dollars * 100);
		END;

		CREATE TRIGGER trg_v_inv_upd
		INSTEAD OF UPDATE ON v_inventory
		BEGIN
			UPDATE products SET name = NEW.label, price_cents = NEW.dollars * 100
			WHERE sku = OLD.code;
		END;

		CREATE TRIGGER trg_v_inv_del
		INSTEAD OF DELETE ON v_inventory
		BEGIN
			DELETE FROM products WHERE sku = OLD.code;
		END;
	`)

	mustExec(`INSERT INTO v_inventory(code, label, dollars) VALUES ('VIEW-1', 'Via View', 19)`)
	mustExec(`UPDATE v_inventory SET label = 'Via View Updated', dollars = 29 WHERE code = 'VIEW-1'`)
	qr, err = eng.Query(ctx, `SELECT code, label, dollars FROM v_inventory WHERE code = 'VIEW-1'`)
	if err != nil || len(qr.Rows) != 1 || qr.Rows[0][1].AsString() != "Via View Updated" || qr.Rows[0][2].Int64() != 29 {
		t.Fatalf("view query after INSTEAD OF DML failed: err=%v rows=%v", err, qr.Rows)
	}
	mustExec(`DELETE FROM v_inventory WHERE code = 'VIEW-1'`)
	qr, _ = eng.Query(ctx, `SELECT COUNT(*) FROM v_inventory WHERE code = 'VIEW-1'`)
	if qr.Rows[0][0].Int64() != 0 {
		t.Fatalf("INSTEAD OF DELETE did not delete underlying product")
	}

	// PRAGMA recursive_triggers = OFF (default) vs ON + depth safety limit.
	qr, _ = eng.Query(ctx, `PRAGMA recursive_triggers`)
	if qr.Rows[0][0].Int64() != 0 {
		t.Fatalf("default recursive_triggers = %d, want 0", qr.Rows[0][0].Int64())
	}

	mustExec(`
		CREATE TABLE tree_hops (n INTEGER);
		CREATE TRIGGER trg_hop AFTER INSERT ON tree_hops
		WHEN NEW.n < 5
		BEGIN
			INSERT INTO tree_hops(n) VALUES (NEW.n + 1);
		END;
	`)
	// With recursive_triggers = OFF, inserting 1 fires trg_hop once (inserts 2), which does NOT re-fire trg_hop.
	mustExec(`INSERT INTO tree_hops(n) VALUES (1)`)
	qr, _ = eng.Query(ctx, `SELECT COUNT(*) FROM tree_hops`)
	if qr.Rows[0][0].Int64() != 2 {
		t.Fatalf("with recursive_triggers=OFF got %d rows, want 2", qr.Rows[0][0].Int64())
	}

	mustExec(`DELETE FROM tree_hops`)
	mustExec(`PRAGMA recursive_triggers = ON`)
	qr, _ = eng.Query(ctx, `PRAGMA recursive_triggers`)
	if qr.Rows[0][0].Int64() != 1 {
		t.Fatalf("recursive_triggers = %d, want 1", qr.Rows[0][0].Int64())
	}
	mustExec(`INSERT INTO tree_hops(n) VALUES (1)`)
	qr, _ = eng.Query(ctx, `SELECT COUNT(*) FROM tree_hops`)
	if qr.Rows[0][0].Int64() != 5 {
		t.Fatalf("with recursive_triggers=ON got %d rows, want 5", qr.Rows[0][0].Int64())
	}

	// Runaway recursive trigger must hit maxTriggerDepth = 32 cleanly without stack overflow.
	mustExec(`
		CREATE TABLE inf_loop (x INTEGER);
		CREATE TRIGGER trg_inf AFTER INSERT ON inf_loop BEGIN INSERT INTO inf_loop VALUES (NEW.x + 1); END;
	`)
	if _, err := eng.Exec(ctx, `INSERT INTO inf_loop VALUES (1)`); err == nil || !strings.Contains(err.Error(), "too many levels of trigger recursion") {
		t.Fatalf("expected trigger recursion limit error, got: %v", err)
	}
	mustExec(`DROP TABLE inf_loop`)
	// Verify DROP TABLE automatically dropped trg_inf from sqlite_schema.
	qr, _ = eng.Query(ctx, `SELECT COUNT(*) FROM sqlite_schema WHERE type = 'trigger' AND name = 'trg_inf'`)
	if qr.Rows[0][0].Int64() != 0 {
		t.Fatalf("expected DROP TABLE to remove attached trigger trg_inf")
	}

	// Close & reopen to verify full sqlite_schema persistence of triggers and views.
	if err := eng.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	eng, err = OpenEngine(dbPath)
	if err != nil {
		t.Fatalf("Reopen: %v", err)
	}
	mustExec(`INSERT INTO v_inventory(code, label, dollars) VALUES ('REOPEN-1', 'Persisted View Trigger', 42)`)
	qr, err = eng.Query(ctx, `SELECT label, dollars FROM v_inventory WHERE code = 'REOPEN-1'`)
	if err != nil || len(qr.Rows) != 1 || qr.Rows[0][1].Int64() != 42 {
		t.Fatalf("reopened view/trigger failed: err=%v rows=%v", err, qr.Rows)
	}
}

func TestV030FTS5TokenizersBooleanPhrasesBM25AndTriggerSync(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "fts_v030.sqlite")

	eng, err := OpenEngine(dbPath)
	if err != nil {
		t.Fatalf("OpenEngine: %v", err)
	}
	defer func() {
		if eng != nil {
			_ = eng.Close()
		}
	}()

	mustExec := func(q string, args ...any) {
		t.Helper()
		if _, err := eng.Exec(ctx, q, args...); err != nil {
			t.Fatalf("Exec(%q) failed: %v", q, err)
		}
	}

	mustExec(`PRAGMA journal_mode = WAL`)
	mustExec(`
		CREATE TABLE products (
			id INTEGER PRIMARY KEY,
			sku TEXT NOT NULL UNIQUE,
			title TEXT NOT NULL,
			body TEXT NOT NULL,
			internal_code TEXT NOT NULL
		);

		CREATE VIRTUAL TABLE catalog_fts USING fts5(
			sku,
			title,
			body,
			internal_code UNINDEXED,
			tokenize = 'porter',
			prefix = '2 3'
		);

		CREATE TRIGGER trg_fts_ins AFTER INSERT ON products BEGIN
			INSERT INTO catalog_fts(rowid, sku, title, body, internal_code)
			VALUES (NEW.id, NEW.sku, NEW.title, NEW.body, NEW.internal_code);
		END;

		CREATE TRIGGER trg_fts_upd AFTER UPDATE ON products BEGIN
			UPDATE catalog_fts
			SET sku = NEW.sku, title = NEW.title, body = NEW.body, internal_code = NEW.internal_code
			WHERE rowid = OLD.id;
		END;

		CREATE TRIGGER trg_fts_del AFTER DELETE ON products BEGIN
			DELETE FROM catalog_fts WHERE rowid = OLD.id;
		END;
	`)

	docs := [][4]string{
		{"SKU-ZT-01", "Zero Trust Quantum Gateway", "Supports blue green rollout deployments across edge clusters with SQLite WAL durability and zero downtime.", "SECRET-ALPHA"},
		{"SKU-ROLL-02", "Canary Rollback Controller", "Automated rolling deployment pipelines that ran health checks and trigger instant rollbacks when latency spikes.", "SECRET-BETA"},
		{"SKU-LEGACY-03", "Legacy MySQL Connector", "Connects monolithic servers to external MySQL instances without blue or green automation.", "SECRET-GAMMA"},
		{"SKU-OBS-04", "SQLite Trigger Telemetry", "Zero overhead event streaming where SQLite triggers ran continuous deployments for distributed edge nodes.", "SECRET-DELTA"},
	}
	for _, d := range docs {
		mustExec(`INSERT INTO products(sku, title, body, internal_code) VALUES (?, ?, ?, ?)`, d[0], d[1], d[2], d[3])
	}

	// 1. Porter stemming: 'deploy' matches 'deployments' and 'deployment'; 'running' matches 'ran'!
	qr, err := eng.Query(ctx, `SELECT sku FROM catalog_fts WHERE catalog_fts MATCH 'deploy' ORDER BY rowid`)
	if err != nil {
		t.Fatalf("MATCH 'deploy': %v", err)
	}
	if len(qr.Rows) != 3 {
		t.Fatalf("Porter stem 'deploy' matched %d docs, want 3: %v", len(qr.Rows), qr.Rows)
	}

	qr, err = eng.Query(ctx, `SELECT sku FROM catalog_fts WHERE catalog_fts MATCH 'running' ORDER BY rowid`)
	if err != nil || len(qr.Rows) != 2 {
		t.Fatalf("Porter stem 'running' -> 'ran' match failed: err=%v rows=%v", err, qr.Rows)
	}

	// 2. Exact phrase: '"blue green rollout"' matches ONLY SKU-ZT-01 (consecutive positions), NOT SKU-LEGACY-03.
	qr, err = eng.Query(ctx, `SELECT sku FROM catalog_fts WHERE catalog_fts MATCH '"blue green rollout"'`)
	if err != nil || len(qr.Rows) != 1 || qr.Rows[0][0].AsString() != "SKU-ZT-01" {
		t.Fatalf("exact phrase match failed: err=%v rows=%v", err, qr.Rows)
	}

	// 3. Prefix wildcard: 'roll*' matches SKU-ZT-01 (rollout) and SKU-ROLL-02 (rollback, rolling, rollbacks).
	qr, err = eng.Query(ctx, `SELECT sku, bm25(catalog_fts) FROM catalog_fts WHERE catalog_fts MATCH 'roll*' ORDER BY bm25(catalog_fts)`)
	if err != nil || len(qr.Rows) != 2 {
		t.Fatalf("prefix match 'roll*' failed: err=%v rows=%v", err, qr.Rows)
	}
	// SKU-ROLL-02 has 4 occurrences of roll* across title & body vs 1 in SKU-ZT-01 -> more negative BM25!
	if qr.Rows[0][0].AsString() != "SKU-ROLL-02" || qr.Rows[0][1].Float64() >= qr.Rows[1][1].Float64() || qr.Rows[0][1].Float64() >= 0 {
		t.Fatalf("BM25 ranking unexpected: row0=%v row1=%v", qr.Rows[0], qr.Rows[1])
	}

	// 4. Boolean AND / OR / NOT: 'sqlite AND (wal OR trigger) NOT mysql'
	qr, err = eng.Query(ctx, `SELECT sku FROM catalog_fts WHERE catalog_fts MATCH 'sqlite AND (wal OR trigger) NOT mysql' ORDER BY rowid`)
	if err != nil || len(qr.Rows) != 2 || qr.Rows[0][0].AsString() != "SKU-ZT-01" || qr.Rows[1][0].AsString() != "SKU-OBS-04" {
		t.Fatalf("boolean AND/OR/NOT match failed: err=%v rows=%v", err, qr.Rows)
	}

	// 5. Column-scoped filter (title:zero vs body:zero) and UNINDEXED column check.
	qr, err = eng.Query(ctx, `SELECT sku FROM catalog_fts WHERE catalog_fts MATCH 'title:"zero trust"'`)
	if err != nil || len(qr.Rows) != 1 || qr.Rows[0][0].AsString() != "SKU-ZT-01" {
		t.Fatalf("column phrase title:\"zero trust\" failed: err=%v rows=%v", err, qr.Rows)
	}
	qr, err = eng.Query(ctx, `SELECT sku FROM catalog_fts WHERE title MATCH 'quantum'`)
	if err != nil || len(qr.Rows) != 1 || qr.Rows[0][0].AsString() != "SKU-ZT-01" {
		t.Fatalf("WHERE title MATCH 'quantum' failed: err=%v rows=%v", err, qr.Rows)
	}
	qr, err = eng.Query(ctx, `SELECT sku FROM catalog_fts WHERE catalog_fts MATCH 'SECRET*'`)
	if err != nil || len(qr.Rows) != 0 {
		t.Fatalf("expected UNINDEXED column internal_code not to be indexed, got rows=%v", qr.Rows)
	}

	// 6. JOIN with products + bm25(catalog_fts, weights...), highlight(), and snippet().
	qr, err = eng.Query(ctx, `
		SELECT
			p.sku,
			bm25(catalog_fts, 1.0, 10.0, 1.0) AS score,
			highlight(catalog_fts, 1, '<b>', '</b>') AS hl_title,
			snippet(catalog_fts, 2, '<mark>', '</mark>', '...', 6) AS snip
		FROM catalog_fts
		JOIN products p ON p.id = catalog_fts.rowid
		WHERE catalog_fts MATCH ?
		ORDER BY score
	`, "zero sqlite")
	if err != nil || len(qr.Rows) != 2 {
		t.Fatalf("JOIN + auxiliary FTS functions failed: err=%v rows=%v", err, qr.Rows)
	}
	if qr.Rows[0][0].AsString() != "SKU-OBS-04" || !strings.Contains(qr.Rows[0][2].AsString(), "<b>SQLite</b>") {
		t.Fatalf("row 0 highlight() unexpected: %v", qr.Rows[0])
	}
	if qr.Rows[1][0].AsString() != "SKU-ZT-01" || !strings.Contains(qr.Rows[1][2].AsString(), "<b>Zero</b>") {
		t.Fatalf("row 1 highlight() unexpected: %v", qr.Rows[1])
	}
	for i, row := range qr.Rows {
		snip := row[3].AsString()
		if !strings.Contains(snip, "<mark>") || !strings.Contains(snip, "...") {
			t.Fatalf("row %d snippet() output missing <mark> or ellipsis: %q", i, snip)
		}
	}

	// 7. Trigger-synced UPDATE, DELETE, and transaction ROLLBACK durability on B-Tree shadow tables.
	mustExec(`BEGIN`)
	mustExec(`DELETE FROM products WHERE sku = 'SKU-ZT-01'`)
	qr, _ = eng.Query(ctx, `SELECT COUNT(*) FROM catalog_fts WHERE catalog_fts MATCH 'quantum'`)
	if qr.Rows[0][0].Int64() != 0 {
		t.Fatalf("expected trigger-deleted FTS row invisible inside tx")
	}
	mustExec(`ROLLBACK`)
	qr, _ = eng.Query(ctx, `SELECT sku FROM catalog_fts WHERE catalog_fts MATCH 'quantum'`)
	if len(qr.Rows) != 1 || qr.Rows[0][0].AsString() != "SKU-ZT-01" {
		t.Fatalf("expected ROLLBACK to restore FTS inverted index postings, got %v", qr.Rows)
	}

	// Update product title via trigger sync and verify new term is searchable and old term is removed.
	mustExec(`UPDATE products SET title = ' Post-Quantum Mesh Router ' WHERE sku = 'SKU-ZT-01'`)
	qr, _ = eng.Query(ctx, `SELECT sku FROM catalog_fts WHERE title MATCH 'router'`)
	if len(qr.Rows) != 1 || qr.Rows[0][0].AsString() != "SKU-ZT-01" {
		t.Fatalf("expected updated FTS term 'router' to match, got %v", qr.Rows)
	}
	qr, _ = eng.Query(ctx, `SELECT sku FROM catalog_fts WHERE title MATCH 'gateway'`)
	if len(qr.Rows) != 0 {
		t.Fatalf("expected old FTS term 'gateway' to be removed on UPDATE, got %v", qr.Rows)
	}

	// 8. Test unicode61 diacritic normalization and ascii tokenizer + DROP TABLE cleanup.
	mustExec(`
		CREATE VIRTUAL TABLE cafe_fts USING fts5(note, tokenize = 'unicode61');
		INSERT INTO cafe_fts(note) VALUES ('Café naïve façade résumé');
	`)
	qr, err = eng.Query(ctx, `SELECT highlight(cafe_fts, 0, '[', ']') FROM cafe_fts WHERE cafe_fts MATCH 'cafe facade'`)
	if err != nil || len(qr.Rows) != 1 || !strings.Contains(qr.Rows[0][0].AsString(), "[Café]") {
		t.Fatalf("unicode61 diacritic match/highlight failed: err=%v rows=%v", err, qr.Rows)
	}

	mustExec(`
		CREATE VIRTUAL TABLE ascii_fts USING fts(code, tokenize = 'ascii');
		INSERT INTO ascii_fts(code) VALUES ('NODE_42_READY');
		INSERT INTO ascii_fts(code) VALUES ('Café');
	`)
	qr, err = eng.Query(ctx, `SELECT code FROM ascii_fts WHERE ascii_fts MATCH 'node AND 42 AND ready'`)
	if err != nil || len(qr.Rows) != 1 || qr.Rows[0][0].AsString() != "NODE_42_READY" {
		t.Fatalf("ascii tokenizer alphanumeric match failed: err=%v rows=%v", err, qr.Rows)
	}
	qr, err = eng.Query(ctx, `SELECT code FROM ascii_fts WHERE ascii_fts MATCH 'cafe'`)
	if err != nil || len(qr.Rows) != 0 {
		t.Fatalf("ascii tokenizer should not fold Unicode diacritics ('Café' -> 'cafe'): err=%v rows=%v", err, qr.Rows)
	}

	// Drop cafe_fts and verify shadow tables and indexes are completely purged and integrity_check == ok.
	mustExec(`DROP TABLE cafe_fts`)
	qr, _ = eng.Query(ctx, `SELECT COUNT(*) FROM sqlite_schema WHERE name LIKE 'cafe_fts%' OR tbl_name LIKE 'cafe_fts%'`)
	if qr.Rows[0][0].Int64() != 0 {
		t.Fatalf("DROP TABLE on virtual table left %d orphan schema entries", qr.Rows[0][0].Int64())
	}

	// Close & reopen WAL database and verify FTS5 survives WAL recovery!
	if err := eng.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	eng, err = OpenEngine(dbPath)
	if err != nil {
		t.Fatalf("Reopen WAL FTS DB: %v", err)
	}
	qr, err = eng.Query(ctx, `SELECT sku FROM catalog_fts WHERE catalog_fts MATCH 'router'`)
	if err != nil || len(qr.Rows) != 1 || qr.Rows[0][0].AsString() != "SKU-ZT-01" {
		t.Fatalf("reopened WAL FTS query failed: err=%v rows=%v", err, qr.Rows)
	}
	msgs, err := eng.IntegrityCheck()
	if err != nil || len(msgs) != 1 || msgs[0] != "ok" {
		t.Fatalf("IntegrityCheck after WAL FTS reopen: err=%v msgs=%v", err, msgs)
	}
}

func TestV030SQLite3BinaryInteropWithWALTriggersViewsAndFTS5(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "interop_v030.sqlite")

	eng, err := OpenEngine(dbPath)
	if err != nil {
		t.Fatalf("OpenEngine: %v", err)
	}

	setupSQL := `
		PRAGMA journal_mode = WAL;
		CREATE TABLE articles (
			id INTEGER PRIMARY KEY,
			slug TEXT NOT NULL UNIQUE,
			title TEXT NOT NULL,
			body TEXT NOT NULL
		);
		CREATE VIEW v_article_titles AS SELECT id, slug, title FROM articles;
		CREATE VIRTUAL TABLE articles_fts USING fts5(title, body, tokenize = 'porter');
		CREATE TRIGGER trg_articles_ai AFTER INSERT ON articles BEGIN
			INSERT INTO articles_fts(rowid, title, body) VALUES (NEW.id, NEW.title, NEW.body);
		END;
	`
	if _, err := eng.Exec(ctx, setupSQL); err != nil {
		t.Fatalf("setupSQL: %v", err)
	}
	for i := 1; i <= 25; i++ {
		if _, err := eng.Exec(
			ctx,
			`INSERT INTO articles(slug, title, body) VALUES (?, ?, ?)`,
			fmt.Sprintf("post-%02d", i),
			fmt.Sprintf("Architecture Guide %d", i),
			fmt.Sprintf("Pure Go B-Tree storage, Write-Ahead Logging, and full-text indexing chapter %d.", i),
		); err != nil {
			t.Fatalf("insert %d: %v", i, err)
		}
	}
	if _, err := eng.Exec(ctx, `PRAGMA wal_checkpoint(TRUNCATE); PRAGMA journal_mode = DELETE;`); err != nil {
		t.Fatalf("checkpoint: %v", err)
	}
	if err := eng.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// 1. InspectFile verification (Version, Triggers, Views, VirtualTables, Page accounting, IntegrityOK).
	rep, err := InspectFile(dbPath)
	if err != nil {
		t.Fatalf("InspectFile: %v", err)
	}
	if Version != "v0.14.0" {
		t.Fatalf("Version = %q, want v0.14.0", Version)
	}
	if !rep.IntegrityOK {
		t.Fatalf("InspectFile IntegrityOK = false: %v", rep.IntegrityMessages)
	}
	if len(rep.Tables) != 1 || rep.Tables[0].Name != "articles" || rep.Tables[0].RowCount != 25 {
		t.Fatalf("InspectFile Tables = %+v, want [articles(25)]", rep.Tables)
	}
	if len(rep.Views) != 1 || rep.Views[0].Name != "v_article_titles" {
		t.Fatalf("InspectFile Views = %+v", rep.Views)
	}
	if len(rep.Triggers) != 1 || rep.Triggers[0].Name != "trg_articles_ai" || rep.Triggers[0].Table != "articles" {
		t.Fatalf("InspectFile Triggers = %+v", rep.Triggers)
	}
	if len(rep.VirtualTables) != 1 || rep.VirtualTables[0].Name != "articles_fts" || rep.VirtualTables[0].Module != "fts5" || rep.VirtualTables[0].RowCount != 25 {
		t.Fatalf("InspectFile VirtualTables = %+v", rep.VirtualTables)
	}
	accountedPages := rep.Pages.TableLeafPages + rep.Pages.TableInteriorPages +
		rep.Pages.IndexLeafPages + rep.Pages.IndexInteriorPages +
		rep.Pages.OverflowPages + rep.Pages.FreelistPages
	if accountedPages != rep.PageCount {
		t.Fatalf("InspectFile accountedPages = %d, want PageCount = %d (%+v)", accountedPages, rep.PageCount, rep.Pages)
	}

	// 2. macOS /usr/bin/sqlite3 binary verification!
	sqliteBin, lookErr := exec.LookPath("sqlite3")
	if lookErr == nil {
		out, err := exec.Command(sqliteBin, dbPath, "PRAGMA integrity_check;").CombinedOutput()
		if err != nil || strings.TrimSpace(string(out)) != "ok" {
			t.Fatalf("/usr/bin/sqlite3 PRAGMA integrity_check failed: err=%v out=%q", err, string(out))
		}
		outCnt, err := exec.Command(sqliteBin, dbPath, "SELECT COUNT(*) FROM articles_fts_content; SELECT COUNT(*) FROM v_article_titles;").CombinedOutput()
		if err != nil || strings.TrimSpace(string(outCnt)) != "25\n25" {
			t.Fatalf("/usr/bin/sqlite3 query on shadow content & view failed: err=%v out=%q", err, string(outCnt))
		}
	}
}

func TestV030AttachDetachCrossDatabaseSQLAndMultiDBTransactions(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	mainPath := filepath.Join(dir, "main_ops.sqlite")
	archPath := filepath.Join(dir, "archive_ops.sqlite")

	db, err := sql.Open(DriverName, mainPath)
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	defer db.Close()

	if _, err := db.ExecContext(ctx, `
		CREATE TABLE customers (id INTEGER PRIMARY KEY, name TEXT NOT NULL, tier TEXT NOT NULL);
		CREATE TABLE orders (id INTEGER PRIMARY KEY, customer_id INTEGER NOT NULL, total_cents INTEGER NOT NULL, status TEXT NOT NULL);
		INSERT INTO customers(id, name, tier) VALUES (1, 'Ada Lovelace', 'enterprise'), (2, 'Alan Turing', 'growth');
		INSERT INTO orders(id, customer_id, total_cents, status) VALUES
			(101, 1, 15000, 'settled'),
			(102, 1, 4500, 'open'),
			(103, 2, 8900, 'settled');
	`); err != nil {
		t.Fatalf("seed main: %v", err)
	}

	// ATTACH on-disk archive database via bound parameter ? and an in-memory scratch database, plus TEMP table.
	if _, err := db.ExecContext(ctx, `ATTACH DATABASE ? AS archive`, archPath); err != nil {
		t.Fatalf("ATTACH archive: %v", err)
	}
	if _, err := db.ExecContext(ctx, `ATTACH ':memory:' AS scratch`); err != nil {
		t.Fatalf("ATTACH scratch: %v", err)
	}
	if _, err := db.ExecContext(ctx, `CREATE TEMP TABLE staging_ids (order_id INTEGER PRIMARY KEY)`); err != nil {
		t.Fatalf("CREATE TEMP TABLE: %v", err)
	}

	// Verify duplicate alias and reserved alias rejections.
	if _, err := db.ExecContext(ctx, `ATTACH ':memory:' AS archive`); err == nil {
		t.Fatalf("expected duplicate ATTACH alias 'archive' to fail")
	}
	if _, err := db.ExecContext(ctx, `ATTACH ':memory:' AS main`); err == nil {
		t.Fatalf("expected ATTACH alias 'main' to fail")
	}
	if _, err := db.ExecContext(ctx, `DETACH DATABASE main`); err == nil {
		t.Fatalf("expected DETACH main to fail")
	}
	if _, err := db.ExecContext(ctx, `DETACH DATABASE temp`); err == nil {
		t.Fatalf("expected DETACH temp to fail")
	}

	// Verify PRAGMA database_list returns main(0), temp(1), archive(2), scratch(3).
	rows, err := db.QueryContext(ctx, `PRAGMA database_list`)
	if err != nil {
		t.Fatalf("PRAGMA database_list: %v", err)
	}
	var dbNames []string
	for rows.Next() {
		var seq int
		var name, file string
		if err := rows.Scan(&seq, &name, &file); err != nil {
			t.Fatalf("Scan database_list: %v", err)
		}
		dbNames = append(dbNames, fmt.Sprintf("%d:%s", seq, name))
	}
	rows.Close()
	wantList := "0:main,1:temp,2:archive,3:scratch"
	if strings.Join(dbNames, ",") != wantList {
		t.Fatalf("database_list = %q, want %q", strings.Join(dbNames, ","), wantList)
	}

	// Schema-qualified DDL + ALTER TABLE + INDEX + Cross-DB INSERT ... SELECT archival.
	if _, err := db.ExecContext(ctx, `
		CREATE TABLE archive.orders_cold (
			id INTEGER PRIMARY KEY,
			customer_id INTEGER NOT NULL,
			total_cents INTEGER NOT NULL
		);
		CREATE INDEX archive.idx_cold_cust ON orders_cold(customer_id);
		ALTER TABLE archive.orders_cold ADD COLUMN batch_tag TEXT DEFAULT '2026-Q4';
		INSERT INTO archive.orders_cold(id, customer_id, total_cents)
			SELECT id, customer_id, total_cents FROM main.orders WHERE status = 'settled';
	`); err != nil {
		t.Fatalf("cross-DB archival DDL/DML failed: %v", err)
	}

	// Cross-database JOIN with 3-part schema.table.column references!
	var topName, topTag string
	var topTotal int64
	err = db.QueryRowContext(ctx, `
		SELECT main.customers.name, archive.orders_cold.total_cents, archive.orders_cold.batch_tag
		FROM archive.orders_cold
		JOIN main.customers ON main.customers.id = archive.orders_cold.customer_id
		ORDER BY archive.orders_cold.total_cents DESC
		LIMIT 1
	`).Scan(&topName, &topTotal, &topTag)
	if err != nil || topName != "Ada Lovelace" || topTotal != 15000 || topTag != "2026-Q4" {
		t.Fatalf("cross-DB JOIN failed: err=%v name=%q total=%d tag=%q", err, topName, topTotal, topTag)
	}

	// Multi-DB transaction coordination:
	// 1) BEGIN -> mutate main AND archive, verify DETACH inside tx fails, then ROLLBACK both!
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("BeginTx: %v", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM main.orders WHERE status = 'settled'`); err != nil {
		t.Fatalf("tx delete main: %v", err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO archive.orders_cold(id, customer_id, total_cents, batch_tag) VALUES (999, 2, 1111, 'tx-abort')`); err != nil {
		t.Fatalf("tx insert archive: %v", err)
	}
	if _, err := tx.ExecContext(ctx, `DETACH DATABASE scratch`); err == nil {
		t.Fatalf("expected DETACH inside active transaction to fail")
	}
	if err := tx.Rollback(); err != nil {
		t.Fatalf("tx.Rollback: %v", err)
	}

	var mainCnt, archCnt int
	_ = db.QueryRowContext(ctx, `SELECT COUNT(*) FROM main.orders`).Scan(&mainCnt)
	_ = db.QueryRowContext(ctx, `SELECT COUNT(*) FROM archive.orders_cold`).Scan(&archCnt)
	if mainCnt != 3 || archCnt != 2 {
		t.Fatalf("after multi-DB Rollback got main=%d (want 3), archive=%d (want 2)", mainCnt, archCnt)
	}

	// 2) BEGIN -> move settled orders atomically across main and archive -> COMMIT!
	tx2, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("BeginTx 2: %v", err)
	}
	if _, err := tx2.ExecContext(ctx, `UPDATE main.orders SET status = 'archived' WHERE status = 'settled'`); err != nil {
		t.Fatalf("tx2 update main: %v", err)
	}
	if _, err := tx2.ExecContext(ctx, `INSERT INTO archive.orders_cold(id, customer_id, total_cents, batch_tag) VALUES (104, 1, 3200, 'tx-commit')`); err != nil {
		t.Fatalf("tx2 insert archive: %v", err)
	}
	if err := tx2.Commit(); err != nil {
		t.Fatalf("tx2.Commit: %v", err)
	}

	// Schema-qualified PRAGMA integrity_check & table_info on archive, then DETACH!
	var archIntegrity string
	if err := db.QueryRowContext(ctx, `PRAGMA archive.integrity_check`).Scan(&archIntegrity); err != nil || archIntegrity != "ok" {
		t.Fatalf("PRAGMA archive.integrity_check = %q, err=%v", archIntegrity, err)
	}
	if _, err := db.ExecContext(ctx, `DETACH DATABASE archive`); err != nil {
		t.Fatalf("DETACH archive: %v", err)
	}
	if _, err := db.QueryContext(ctx, `SELECT * FROM archive.orders_cold`); err == nil {
		t.Fatalf("expected query against detached archive schema to fail")
	}

	// Open archive_ops.sqlite standalone to verify durable multi-DB commit & /usr/bin/sqlite3 compatibility!
	archRep, err := InspectFile(archPath)
	if err != nil || !archRep.IntegrityOK || len(archRep.Tables) != 1 || archRep.Tables[0].RowCount != 3 {
		t.Fatalf("standalone InspectFile(archPath) failed: err=%v rep=%+v", err, archRep)
	}
	if sqliteBin, err := exec.LookPath("sqlite3"); err == nil {
		out, err := exec.Command(sqliteBin, archPath, "PRAGMA integrity_check; SELECT COUNT(*) FROM orders_cold;").CombinedOutput()
		if err != nil || strings.TrimSpace(string(out)) != "ok\n3" {
			t.Fatalf("sqlite3 check on detached archive DB failed: err=%v out=%q", err, string(out))
		}
	}
}
