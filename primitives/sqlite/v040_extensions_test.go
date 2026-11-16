package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
)

func assertSQLite3IntegrityOK(t *testing.T, dbPath string) {
	t.Helper()
	if msgs, err := runEngineIntegrityCheckPath(dbPath); err != nil || len(msgs) != 1 || msgs[0] != "ok" {
		t.Fatalf("Engine IntegrityCheck(%s) = %v, err=%v", dbPath, msgs, err)
	}
	sqliteBin, err := exec.LookPath("sqlite3")
	if err != nil {
		return
	}
	out, err := exec.Command(sqliteBin, dbPath, "PRAGMA integrity_check;").CombinedOutput()
	if err != nil || strings.TrimSpace(string(out)) != "ok" {
		t.Fatalf("/usr/bin/sqlite3 PRAGMA integrity_check failed on %s: err=%v, out=%q", dbPath, err, string(out))
	}
}

func runEngineIntegrityCheckPath(dbPath string) ([]string, error) {
	eng, err := OpenEngine(dbPath)
	if err != nil {
		return nil, err
	}
	defer eng.Close()
	return eng.IntegrityCheck()
}

// ============================================================================
// Pillar 1 Tests: WITHOUT ROWID Clustered Index B-Tree Tables
// ============================================================================

func TestV040WithoutRowIDClusteredTablesAndSQLite3Interop(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "v040_without_rowid.db")

	db, err := sql.Open(DriverName, dbPath+"?_journal_mode=WAL&_foreign_keys=on")
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	defer db.Close()

	// 1. Validate WITHOUT ROWID DDL & pseudo-column error enforcement.
	if _, err := db.ExecContext(ctx, `CREATE TABLE bad_no_pk (a TEXT, b INT) WITHOUT ROWID`); err == nil {
		t.Fatalf("expected error for WITHOUT ROWID table missing PRIMARY KEY")
	}
	if _, err := db.ExecContext(ctx, `CREATE TABLE bad_autoinc (id INTEGER PRIMARY KEY AUTOINCREMENT, v TEXT) WITHOUT ROWID`); err == nil {
		t.Fatalf("expected error for AUTOINCREMENT on WITHOUT ROWID table")
	}

	// Allow real user column named "rowid" on WITHOUT ROWID, while rejecting hidden pseudo-column on normal WITHOUT ROWID tables.
	if _, err := db.ExecContext(ctx, `CREATE TABLE explicit_rowid_col (rowid TEXT PRIMARY KEY, val INT) WITHOUT ROWID`); err != nil {
		t.Fatalf("explicit rowid column on WITHOUT ROWID failed: %v", err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO explicit_rowid_col VALUES ('rk-1', 99)`); err != nil {
		t.Fatalf("insert explicit_rowid_col: %v", err)
	}
	var rk string
	if err := db.QueryRowContext(ctx, `SELECT rowid FROM explicit_rowid_col WHERE val = 99`).Scan(&rk); err != nil || rk != "rk-1" {
		t.Fatalf("select explicit rowid col = %q, err=%v", rk, err)
	}
	if _, err := db.ExecContext(ctx, `DROP TABLE explicit_rowid_col`); err != nil {
		t.Fatalf("drop explicit_rowid_col: %v", err)
	}

	// 2. Create parent WITHOUT ROWID table + composite PK (tenant_id, event_id DESC) WITHOUT ROWID table + secondary indexes + trigger.
	stmts := []string{
		`CREATE TABLE tenants (
			tenant_id TEXT PRIMARY KEY,
			plan TEXT NOT NULL
		) WITHOUT ROWID`,
		`CREATE TABLE tenant_events (
			tenant_id TEXT,
			event_id INTEGER,
			trace_id TEXT UNIQUE,
			kind TEXT NOT NULL,
			weight INTEGER NOT NULL DEFAULT 1,
			payload TEXT,
			PRIMARY KEY (tenant_id, event_id DESC),
			FOREIGN KEY (tenant_id) REFERENCES tenants(tenant_id) ON UPDATE CASCADE ON DELETE CASCADE
		) WITHOUT ROWID`,
		`CREATE INDEX idx_events_kind_weight ON tenant_events(kind, weight DESC)`,
		`CREATE TABLE audit_log (id INTEGER PRIMARY KEY, msg TEXT)`,
		`CREATE TRIGGER trg_events_au AFTER UPDATE ON tenant_events BEGIN
			INSERT INTO audit_log(msg) VALUES (OLD.tenant_id || ':' || CAST(OLD.event_id AS TEXT) || '->' || NEW.kind);
		END`,
		`CREATE VIEW v_heavy_events AS SELECT tenant_id, event_id, kind, weight FROM tenant_events WHERE weight >= 50`,
	}
	for _, s := range stmts {
		if _, err := db.ExecContext(ctx, s); err != nil {
			t.Fatalf("DDL failed (%s): %v", s, err)
		}
	}

	// Pseudo-column rowid/_rowid_/oid must be rejected on tenant_events.
	for _, pseudo := range []string{"rowid", "_rowid_", "oid"} {
		if _, err := db.QueryContext(ctx, fmt.Sprintf("SELECT %s FROM tenant_events", pseudo)); err == nil {
			t.Fatalf("expected error selecting pseudo-column %s from WITHOUT ROWID table", pseudo)
		}
	}
	// Implicit NOT NULL on all WITHOUT ROWID PK columns.
	if _, err := db.ExecContext(ctx, `INSERT INTO tenants VALUES (NULL, 'pro')`); err == nil {
		t.Fatalf("expected NOT NULL error inserting NULL PK into WITHOUT ROWID table")
	}

	for _, ten := range []string{"acme", "globex", "initech"} {
		if _, err := db.ExecContext(ctx, `INSERT INTO tenants VALUES (?, 'enterprise')`, ten); err != nil {
			t.Fatalf("insert tenant %s: %v", ten, err)
		}
	}

	// Foreign key violation check against WITHOUT ROWID parent table.
	if _, err := db.ExecContext(ctx, `INSERT INTO tenant_events VALUES ('unknown_co', 1, 'tr-bad', 'click', 1, 'x')`); !errors.Is(err, ErrConstraint) {
		t.Fatalf("expected FK ErrConstraint on WITHOUT ROWID parent, got %v", err)
	}

	// 3. Bulk insert 360 rows across 3 tenants to force multi-level clustered & secondary Index B-Tree splits.
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("BeginTx: %v", err)
	}
	tenants := []string{"acme", "globex", "initech"}
	kinds := []string{"auth", "billing", "compute", "storage"}
	for i := 1; i <= 360; i++ {
		ten := tenants[(i-1)%len(tenants)]
		evID := int64((i-1)/len(tenants) + 1) // 1..120 per tenant
		trace := fmt.Sprintf("tr-%s-%04d", ten, evID)
		kind := kinds[i%len(kinds)]
		weight := (i * 7) % 100
		payload := strings.Repeat("p", 40+(i%30))
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO tenant_events(tenant_id, event_id, trace_id, kind, weight, payload) VALUES (?, ?, ?, ?, ?, ?)`,
			ten, evID, trace, kind, weight, payload,
		); err != nil {
			t.Fatalf("insert row %d: %v", i, err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("Commit: %v", err)
	}

	// 4. Test INSERT OR IGNORE, INSERT OR REPLACE, and ON CONFLICT (tenant_id, event_id) DO UPDATE.
	if _, err := db.ExecContext(ctx,
		`INSERT OR IGNORE INTO tenant_events VALUES ('acme', 10, 'tr-dup', 'ignored', 999, 'ignored')`,
	); err != nil {
		t.Fatalf("INSERT OR IGNORE: %v", err)
	}
	if _, err := db.ExecContext(ctx,
		`INSERT INTO tenant_events(tenant_id, event_id, trace_id, kind, weight, payload)
		 VALUES ('acme', 10, 'tr-acme-0010', 'upserted', 25, 'new-payload')
		 ON CONFLICT (tenant_id, event_id) DO UPDATE SET
		   kind = excluded.kind,
		   weight = tenant_events.weight + excluded.weight,
		   payload = excluded.payload`,
	); err != nil {
		t.Fatalf("ON CONFLICT DO UPDATE: %v", err)
	}
	if _, err := db.ExecContext(ctx,
		`INSERT OR REPLACE INTO tenant_events(tenant_id, event_id, trace_id, kind, weight, payload)
		 VALUES ('globex', 5, 'tr-globex-0005-replaced', 'replaced', 88, 'rep-payload')`,
	); err != nil {
		t.Fatalf("INSERT OR REPLACE: %v", err)
	}

	// 5. Verify exact composite PK lookup, DESC range scan, and secondary index seeks.
	var gotKind, gotPayload string
	var gotWeight int64
	if err := db.QueryRowContext(ctx,
		`SELECT kind, weight, payload FROM tenant_events WHERE tenant_id = 'acme' AND event_id = 10`,
	).Scan(&gotKind, &gotWeight, &gotPayload); err != nil {
		t.Fatalf("PK point lookup: %v", err)
	}
	if gotKind != "upserted" || gotPayload != "new-payload" {
		t.Fatalf("unexpected upserted row: kind=%q weight=%d payload=%q", gotKind, gotWeight, gotPayload)
	}

	// Secondary UNIQUE index seek on trace_id (extracts composite PK from secondary index -> clustered lookup).
	var seekTenant string
	var seekEvent int64
	if err := db.QueryRowContext(ctx,
		`SELECT tenant_id, event_id FROM tenant_events WHERE trace_id = 'tr-globex-0005-replaced'`,
	).Scan(&seekTenant, &seekEvent); err != nil || seekTenant != "globex" || seekEvent != 5 {
		t.Fatalf("secondary unique seek = (%q, %d), err=%v", seekTenant, seekEvent, err)
	}

	// Composite PK range scan: event_id is clustered DESC within each tenant_id!
	rows, err := db.QueryContext(ctx,
		`SELECT event_id FROM tenant_events WHERE tenant_id = 'acme' AND event_id >= 115 AND event_id <= 120`,
	)
	if err != nil {
		t.Fatalf("PK range scan: %v", err)
	}
	var rangeIDs []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			t.Fatalf("scan range id: %v", err)
		}
		rangeIDs = append(rangeIDs, id)
	}
	rows.Close()
	// Because PK is (tenant_id ASC, event_id DESC), natural clustered scan order for 'acme' is 120, 119, 118, 117, 116, 115!
	wantDesc := []int64{120, 119, 118, 117, 116, 115}
	if !reflect.DeepEqual(rangeIDs, wantDesc) {
		t.Fatalf("clustered DESC range scan order = %v, want %v", rangeIDs, wantDesc)
	}

	// 6. Test UPDATE of non-PK & PK columns + ON UPDATE CASCADE from parent WITHOUT ROWID + DELETE.
	if _, err := db.ExecContext(ctx,
		`UPDATE tenant_events SET kind = 'promoted', event_id = 500 WHERE tenant_id = 'acme' AND event_id = 120`,
	); err != nil {
		t.Fatalf("UPDATE PK column on WITHOUT ROWID: %v", err)
	}
	var auditCount int64
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM audit_log WHERE msg = 'acme:120->promoted'`).Scan(&auditCount); err != nil || auditCount != 1 {
		t.Fatalf("trigger audit count = %d, err=%v", auditCount, err)
	}

	// Cascade tenant rename from 'initech' -> 'initech_v2' across WITHOUT ROWID parent & child!
	if _, err := db.ExecContext(ctx, `UPDATE tenants SET tenant_id = 'initech_v2' WHERE tenant_id = 'initech'`); err != nil {
		t.Fatalf("FK ON UPDATE CASCADE across WITHOUT ROWID: %v", err)
	}
	var cascaded int64
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM tenant_events WHERE tenant_id = 'initech_v2'`).Scan(&cascaded); err != nil || cascaded != 120 {
		t.Fatalf("cascaded WITHOUT ROWID count = %d (want 120), err=%v", cascaded, err)
	}

	if _, err := db.ExecContext(ctx, `DELETE FROM tenant_events WHERE tenant_id = 'globex' AND event_id <= 20`); err != nil {
		t.Fatalf("DELETE on WITHOUT ROWID: %v", err)
	}

	// ALTER TABLE ADD COLUMN / DROP COLUMN on WITHOUT ROWID table.
	if _, err := db.ExecContext(ctx, `ALTER TABLE tenant_events ADD COLUMN region TEXT DEFAULT 'us-east'`); err != nil {
		t.Fatalf("ALTER TABLE ADD COLUMN on WITHOUT ROWID: %v", err)
	}
	var reg string
	if err := db.QueryRowContext(ctx, `SELECT region FROM tenant_events WHERE tenant_id = 'acme' AND event_id = 500`).Scan(&reg); err != nil || reg != "us-east" {
		t.Fatalf("SELECT added column on WITHOUT ROWID = %q, err=%v", reg, err)
	}
	if _, err := db.ExecContext(ctx, `ALTER TABLE tenant_events DROP COLUMN region`); err != nil {
		t.Fatalf("ALTER TABLE DROP COLUMN on WITHOUT ROWID: %v", err)
	}

	// View + CTE over WITHOUT ROWID table.
	var heavyCnt int64
	if err := db.QueryRowContext(ctx,
		`WITH top_heavy AS (SELECT * FROM v_heavy_events WHERE tenant_id = 'acme') SELECT COUNT(*) FROM top_heavy`,
	).Scan(&heavyCnt); err != nil || heavyCnt == 0 {
		t.Fatalf("view+CTE over WITHOUT ROWID failed: cnt=%d err=%v", heavyCnt, err)
	}

	// 7. Checkpoint WAL, close DB, inspect file, and verify /usr/bin/sqlite3 bidirectional compatibility!
	if _, err := db.ExecContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
		t.Fatalf("wal_checkpoint: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("db.Close: %v", err)
	}

	assertSQLite3IntegrityOK(t, dbPath)

	rep, err := InspectFile(dbPath)
	if err != nil {
		t.Fatalf("InspectFile: %v", err)
	}
	if Version != "v0.15.0" {
		t.Fatalf("Version = %q, want v0.15.0", Version)
	}
	if !rep.IntegrityOK {
		t.Fatalf("InspectFile IntegrityOK = false: %v", rep.IntegrityMessages)
	}
	foundEvents := false
	for _, tr := range rep.Tables {
		if tr.Name == "tenant_events" {
			foundEvents = true
			if !tr.WithoutRowID {
				t.Fatalf("TableReport(tenant_events).WithoutRowID = false, want true")
			}
			// 120 (acme) + 100 (globex after deleting 20) + 120 (initech_v2) = 340
			if tr.RowCount != 340 {
				t.Fatalf("TableReport(tenant_events).RowCount = %d, want 340", tr.RowCount)
			}
		}
	}
	if !foundEvents {
		t.Fatalf("tenant_events missing from InspectFile report")
	}

	// Bidirectional /usr/bin/sqlite3 verification: read our WITHOUT ROWID table AND mutate it from sqlite3 CLI!
	if sqliteBin, lookErr := exec.LookPath("sqlite3"); lookErr == nil {
		out, cErr := exec.Command(sqliteBin, dbPath,
			"SELECT tenant_id || ':' || event_id || ':' || kind FROM tenant_events WHERE tenant_id = 'acme' ORDER BY event_id DESC LIMIT 3;",
		).CombinedOutput()
		if cErr != nil {
			t.Fatalf("sqlite3 SELECT on WITHOUT ROWID failed: err=%v out=%q", cErr, string(out))
		}
		gotLines := strings.Split(strings.TrimSpace(string(out)), "\n")
		wantLines := []string{"acme:500:promoted", "acme:119:storage", "acme:118:auth"}
		if !reflect.DeepEqual(gotLines, wantLines) {
			t.Fatalf("sqlite3 CLI read = %v, want %v", gotLines, wantLines)
		}

		// Mutate WITHOUT ROWID table via external /usr/bin/sqlite3 and read back in RawGo!
		mutOut, mErr := exec.Command(sqliteBin, dbPath,
			"INSERT INTO tenant_events(tenant_id, event_id, trace_id, kind, weight, payload) VALUES ('acme', 999, 'tr-cli-999', 'from_cli', 77, 'cli_body'); PRAGMA integrity_check;",
		).CombinedOutput()
		if mErr != nil || strings.TrimSpace(string(mutOut)) != "ok" {
			t.Fatalf("sqlite3 CLI INSERT into WITHOUT ROWID failed: err=%v out=%q", mErr, string(mutOut))
		}

		db2, err := sql.Open(DriverName, dbPath)
		if err != nil {
			t.Fatalf("reopen after sqlite3 CLI write: %v", err)
		}
		defer db2.Close()
		var cliKind string
		var cliWeight int64
		if err := db2.QueryRowContext(ctx,
			`SELECT kind, weight FROM tenant_events WHERE trace_id = 'tr-cli-999'`,
		).Scan(&cliKind, &cliWeight); err != nil || cliKind != "from_cli" || cliWeight != 77 {
			t.Fatalf("RawGo read of sqlite3-inserted WITHOUT ROWID row = (%q, %d), err=%v", cliKind, cliWeight, err)
		}
	}
}

// ============================================================================
// Pillar 2 Tests: SQLite JSON Functions, -> / ->> Operators, json_each & json_tree
// ============================================================================

func TestV040JSONFunctionsOperatorsAndTableValuedFunctions(t *testing.T) {
	ctx := context.Background()
	eng, err := OpenEngine(":memory:")
	if err != nil {
		t.Fatalf("OpenEngine: %v", err)
	}
	defer eng.Close()

	// 1. Scalar JSON functions & validation.
	if _, err := eng.Query(ctx, `SELECT json('{bad json')`); err == nil {
		t.Fatalf("expected error from json() on malformed JSON")
	}

	scalarChecks := []struct {
		sql  string
		want any
	}{
		{`SELECT json(' { "b" : [ 1, 2, 3 ] , "a" : "x<y>&z" } ')`, `{"b":[1,2,3],"a":"x<y>&z"}`},
		{`SELECT json_valid('{"ok":true}')`, int64(1)},
		{`SELECT json_valid('{broken')`, int64(0)},
		{`SELECT json_type('{"a":1,"b":2.5,"c":true,"d":false,"e":null,"f":"hi","g":[1],"h":{}}', '$.b')`, "real"},
		{`SELECT json_type('{"c":true}', '$.c')`, "true"},
		{`SELECT json_type('{"d":false}', '$.d')`, "false"},
		{`SELECT json_type('{"e":null}', '$.e')`, "null"},
		{`SELECT json_type('{"g":[1,2]}', '$.g')`, "array"},
		{`SELECT json_type('{"g":[1,2]}', '$.missing')`, nil},
		{`SELECT json_extract('{"a":{"b":[10,20,30]}}', '$.a.b[#-1]')`, int64(30)},
		{`SELECT json_extract('{"a":"hello","n":42}', '$.a', '$.n', '$.missing')`, `["hello",42,null]`},
		{`SELECT '{"user":{"name":"Ada","tags":["go","sql"]}}' -> '$.user.tags'`, `["go","sql"]`},
		{`SELECT '{"user":{"name":"Ada"}}' -> 'user' ->> 'name'`, "Ada"},
		{`SELECT '["zero","one","two"]' ->> 1`, "one"},
		{`SELECT '["zero","one","two"]' ->> -1`, "two"},
		{`SELECT '{"n":15}' ->> '$.n' + 5`, int64(20)},
		{`SELECT '{"s":"raw"}' ->> '$.s' || 'go'`, "rawgo"},
		{`SELECT json_array(1, 'two', null, json('{"nested":true}'))`, `[1,"two",null,{"nested":true}]`},
		{`SELECT json_object('k1', 10, 'k2', json_array('a', 'b'))`, `{"k1":10,"k2":["a","b"]}`},
		{`SELECT json_array_length('[10,20,30,40]')`, int64(4)},
		{`SELECT json_array_length('{"items":[1,2,3]}', '$.items')`, int64(3)},
		{`SELECT json_quote('a<b>&"c"')`, `"a<b>&\"c\""`},
		{`SELECT json_quote(1.0)`, `1.0`},
		{`SELECT json_set('{"a":1,"arr":[10,20]}', '$.a', 99, '$.b.c', 'new', '$.arr[#]', 30)`, `{"a":99,"arr":[10,20,30],"b":{"c":"new"}}`},
		{`SELECT json_insert('{"a":1}', '$.a', 99, '$.b', 2)`, `{"a":1,"b":2}`},
		{`SELECT json_replace('{"a":1}', '$.a', 99, '$.b', 2)`, `{"a":99}`},
		{`SELECT json_remove('{"a":1,"b":[10,20,30],"c":3}', '$.b[#-2]', '$.c')`, `{"a":1,"b":[10,30]}`},
	}

	for _, tc := range scalarChecks {
		qr, err := eng.Query(ctx, tc.sql)
		if err != nil {
			t.Fatalf("SQL %s failed: %v", tc.sql, err)
		}
		if len(qr.Rows) != 1 || len(qr.Rows[0]) != 1 {
			t.Fatalf("SQL %s returned %d rows", tc.sql, len(qr.Rows))
		}
		got := qr.Rows[0][0].Any()
		if !reflect.DeepEqual(got, tc.want) {
			t.Fatalf("SQL %s = %#v (%T), want %#v (%T)", tc.sql, got, got, tc.want, tc.want)
		}
	}

	// 2. JSON Aggregates (json_group_array & json_group_object) + Correlated json_each & json_tree!
	setup := []string{
		`CREATE TABLE users (
			id INTEGER PRIMARY KEY,
			name TEXT NOT NULL,
			roles TEXT,
			profile TEXT
		) WITHOUT ROWID`,
		`INSERT INTO users VALUES
			(1, 'Ada',   '["admin","architect"]', '{"config":{"port":8080,"tls":true,"hosts":["h1","h2"]}}'),
			(2, 'Grace', '["compiler","admin"]',  '{"config":{"port":9090,"tls":false,"hosts":["h3"]}}'),
			(3, 'Ken',   '[]',                    '{"config":{"port":7070,"tls":null,"hosts":[]}}')`,
	}
	for _, s := range setup {
		if _, err := eng.Query(ctx, s); err != nil {
			t.Fatalf("setup (%s): %v", s, err)
		}
	}

	// Lateral correlated comma-join: FROM users u, json_each(u.roles) AS j
	qr, err := eng.Query(ctx, `
		SELECT u.name, j.key, j.value, j.type, j.fullkey, j.path
		FROM users u, json_each(u.roles) AS j
		ORDER BY u.id, j.key
	`)
	if err != nil {
		t.Fatalf("correlated json_each query failed: %v", err)
	}
	if len(qr.Rows) != 4 {
		t.Fatalf("correlated json_each row count = %d, want 4", len(qr.Rows))
	}
	if qr.Rows[0][0].Text() != "Ada" || qr.Rows[0][1].Int64() != 0 || qr.Rows[0][2].Text() != "admin" || qr.Rows[0][4].Text() != "$[0]" || qr.Rows[0][5].Text() != "$" {
		t.Fatalf("unexpected first json_each row: %+v", qr.Rows[0])
	}

	// LEFT JOIN json_each(u.roles): Ken ('[]') must still appear with NULL j.value!
	qrLeft, err := eng.Query(ctx, `
		SELECT u.name, COALESCE(j.value, '<none>')
		FROM users u
		LEFT JOIN json_each(u.roles) AS j ON 1 = 1
		WHERE u.name = 'Ken'
	`)
	if err != nil || len(qrLeft.Rows) != 1 || qrLeft.Rows[0][1].Text() != "<none>" {
		t.Fatalf("LEFT JOIN json_each for empty array failed: rows=%+v err=%v", qrLeft, err)
	}

	// Aggregate json_group_array & json_group_object over correlated json_each!
	qrAgg, err := eng.Query(ctx, `
		SELECT
			json_group_array(DISTINCT j.value),
			(SELECT json_group_object(name, profile -> '$.config.port') FROM users)
		FROM users u, json_each(u.roles) AS j
	`)
	if err != nil {
		t.Fatalf("json_group_array/object failed: %v", err)
	}
	if got := qrAgg.Rows[0][0].Text(); got != `["admin","architect","compiler"]` {
		t.Fatalf("json_group_array(DISTINCT) = %s", got)
	}
	if got := qrAgg.Rows[0][1].Text(); got != `{"Ada":8080,"Grace":9090,"Ken":7070}` {
		t.Fatalf("json_group_object = %s", got)
	}

	// Recursive json_tree(doc, '$.config') verifying all 8 columns & parent-child hierarchy!
	qrTree, err := eng.Query(ctx, `
		SELECT jt.key, jt.value, jt.type, jt.atom, jt.id, jt.parent, jt.fullkey, jt.path
		FROM users u, json_tree(u.profile, '$.config') AS jt
		WHERE u.id = 1
	`)
	if err != nil {
		t.Fatalf("json_tree failed: %v", err)
	}
	// Expected nodes under $.config for Ada:
	// 0: $.config (object, parent=NULL, path=$)
	// 1: $.config.port (integer 8080, parent=id[0])
	// 2: $.config.tls (true 1, parent=id[0])
	// 3: $.config.hosts (array, atom=NULL, parent=id[0])
	// 4: $.config.hosts[0] ("h1", parent=id[3])
	// 5: $.config.hosts[1] ("h2", parent=id[3])
	if len(qrTree.Rows) != 6 {
		t.Fatalf("json_tree row count = %d, want 6", len(qrTree.Rows))
	}
	rootID := qrTree.Rows[0][4].Int64()
	hostsID := qrTree.Rows[3][4].Int64()
	if !qrTree.Rows[0][5].IsNull() || qrTree.Rows[0][6].Text() != "$.config" || qrTree.Rows[0][7].Text() != "$" || !qrTree.Rows[0][3].IsNull() {
		t.Fatalf("unexpected json_tree root row: %+v", qrTree.Rows[0])
	}
	if qrTree.Rows[1][0].Text() != "port" || qrTree.Rows[1][1].Int64() != 8080 || qrTree.Rows[1][2].Text() != "integer" || qrTree.Rows[1][5].Int64() != rootID {
		t.Fatalf("unexpected json_tree port row: %+v", qrTree.Rows[1])
	}
	if qrTree.Rows[4][0].Int64() != 0 || qrTree.Rows[4][1].Text() != "h1" || qrTree.Rows[4][5].Int64() != hostsID || qrTree.Rows[4][6].Text() != "$.config.hosts[0]" || qrTree.Rows[4][7].Text() != "$.config.hosts" {
		t.Fatalf("unexpected json_tree hosts[0] row: %+v", qrTree.Rows[4])
	}
}

// ============================================================================
// Pillar 3 Tests: Pure-Go Multi-D R-Tree Spatial Virtual Tables
// ============================================================================

func TestV040RTreeSpatialIndexGuttmanSplitsAndPersistence(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "v040_rtree_spatial.db")

	db, err := sql.Open(DriverName, dbPath+"?_journal_mode=WAL")
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	defer db.Close()

	// 1. Validate R-Tree column counts (1 + 2*D, 1 <= D <= 5) and min <= max constraint.
	if _, err := db.ExecContext(ctx, `CREATE VIRTUAL TABLE bad_rt2 USING rtree(id, x)`); err == nil {
		t.Fatalf("expected error for 2-column rtree")
	}
	if _, err := db.ExecContext(ctx, `CREATE VIRTUAL TABLE bad_rt4 USING rtree(id, minX, maxX, minY)`); err == nil {
		t.Fatalf("expected error for 4-column rtree")
	}

	// Create 2D R-Tree + 3D R-Tree + WITHOUT ROWID metadata table.
	initSQL := []string{
		`CREATE VIRTUAL TABLE geo_boxes USING rtree(id, min_lat, max_lat, min_lon, max_lon)`,
		`CREATE VIRTUAL TABLE voxels_3d USING rtree(id, x0, x1, y0, y1, z0, z1)`,
		`CREATE TABLE geo_places (
			id INTEGER PRIMARY KEY,
			category TEXT NOT NULL,
			tags TEXT NOT NULL
		) WITHOUT ROWID`,
	}
	for _, s := range initSQL {
		if _, err := db.ExecContext(ctx, s); err != nil {
			t.Fatalf("init SQL (%s): %v", s, err)
		}
	}

	// minCoord > maxCoord must fail with ErrConstraint!
	if _, err := db.ExecContext(ctx, `INSERT INTO geo_boxes VALUES (1, 40.0, 35.0, -120.0, -119.0)`); !errors.Is(err, ErrConstraint) {
		t.Fatalf("expected ErrConstraint when min_lat > max_lat, got %v", err)
	}

	// 3D R-Tree smoke check + rtree_area / rtree_intersects scalar functions!
	if _, err := db.ExecContext(ctx, `INSERT INTO voxels_3d VALUES (1, 0, 2, 0, 3, 0, 4), (2, 10, 12, 10, 12, 10, 12)`); err != nil {
		t.Fatalf("3D rtree insert: %v", err)
	}
	var vol3D float64
	var hit3D int64
	if err := db.QueryRowContext(ctx,
		`SELECT rtree_area(x0, x1, y0, y1, z0, z1), rtree_intersects(x0, x1, y0, y1, z0, z1, 1, 5, 1, 5, 1, 5) FROM voxels_3d WHERE id = 1`,
	).Scan(&vol3D, &hit3D); err != nil || vol3D != 24.0 || hit3D != 1 {
		t.Fatalf("3D rtree scalar funcs = (%v, %d), err=%v", vol3D, hit3D, err)
	}

	// 2. Insert 1,200 2D spatial bounding boxes across a 40x30 spatial grid (0..400 x 0..300)
	// and mirror ground truth in Go to verify 100% exact spatial query results + multi-level Guttman splits!
	type boxGT struct {
		id                             int64
		minLat, maxLat, minLon, maxLon float64
		category                       string
	}
	groundTruth := make(map[int64]boxGT, 1200)
	cats := []string{"park", "station", "hospital", "museum"}

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("BeginTx: %v", err)
	}
	for i := 0; i < 1200; i++ {
		id := int64(i + 1)
		gx := float64(i % 40)
		gy := float64(i / 40) // 0..29
		minLat := gx*10.0 + float64(i%3)*0.5
		maxLat := minLat + 3.5 + float64(i%5)*0.5
		minLon := gy*10.0 + float64(i%4)*0.25
		maxLon := minLon + 4.0 + float64(i%3)*0.75
		cat := cats[i%len(cats)]
		tags := fmt.Sprintf(`["%s","tier_%d"]`, cat, i%3)

		if _, err := tx.ExecContext(ctx,
			`INSERT INTO geo_boxes VALUES (?, ?, ?, ?, ?)`,
			id, minLat, maxLat, minLon, maxLon,
		); err != nil {
			t.Fatalf("insert geo_box %d: %v", id, err)
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO geo_places VALUES (?, ?, ?)`,
			id, cat, tags,
		); err != nil {
			t.Fatalf("insert geo_place %d: %v", id, err)
		}
		groundTruth[id] = boxGT{
			id: id, minLat: minLat, maxLat: maxLat, minLon: minLon, maxLon: maxLon, category: cat,
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("Commit 1200 boxes: %v", err)
	}

	// 3. Verify overlap query accuracy AND multi-level Guttman R-Tree subtree pruning!
	qMinLat, qMaxLat := 122.0, 158.0
	qMinLon, qMaxLon := 82.0, 116.0

	var wantOverlap []int64
	for _, b := range groundTruth {
		if b.maxLat >= qMinLat && b.minLat <= qMaxLat && b.maxLon >= qMinLon && b.minLon <= qMaxLon {
			wantOverlap = append(wantOverlap, b.id)
		}
	}
	sort.Slice(wantOverlap, func(i, j int) bool { return wantOverlap[i] < wantOverlap[j] })

	rows, err := db.QueryContext(ctx, `
		SELECT id FROM geo_boxes
		WHERE max_lat >= ? AND min_lat <= ? AND max_lon >= ? AND min_lon <= ?
		ORDER BY id
	`, qMinLat, qMaxLat, qMinLon, qMaxLon)
	if err != nil {
		t.Fatalf("overlap query failed: %v", err)
	}
	var gotOverlap []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			t.Fatalf("scan overlap id: %v", err)
		}
		gotOverlap = append(gotOverlap, id)
	}
	rows.Close()

	if len(wantOverlap) == 0 || !reflect.DeepEqual(gotOverlap, wantOverlap) {
		t.Fatalf("R-Tree overlap IDs mismatch: got %v (len %d), want %v (len %d)", gotOverlap, len(gotOverlap), wantOverlap, len(wantOverlap))
	}

	stats := LastRTreeScanStats()
	if stats.TreeHeight < 2 || stats.TotalNodes < 50 {
		t.Fatalf("expected multi-level Guttman R-Tree (height >= 2, nodes >= 50), got %+v", stats)
	}
	if stats.NodesVisited >= stats.TotalNodes/3 {
		t.Fatalf("expected spatial R-Tree subtree pruning (NodesVisited << TotalNodes), got %+v", stats)
	}

	// 4. Verify containment query (min_lat >= ? AND max_lat <= ? AND min_lon >= ? AND max_lon <= ?).
	cMinLat, cMaxLat := 50.0, 96.0
	cMinLon, cMaxLon := 20.0, 68.0
	var wantContain []int64
	for _, b := range groundTruth {
		if b.minLat >= cMinLat && b.maxLat <= cMaxLat && b.minLon >= cMinLon && b.maxLon <= cMaxLon {
			wantContain = append(wantContain, b.id)
		}
	}
	sort.Slice(wantContain, func(i, j int) bool { return wantContain[i] < wantContain[j] })

	cRows, err := db.QueryContext(ctx, `
		SELECT id FROM geo_boxes
		WHERE min_lat >= ? AND max_lat <= ? AND min_lon >= ? AND max_lon <= ?
		ORDER BY id
	`, cMinLat, cMaxLat, cMinLon, cMaxLon)
	if err != nil {
		t.Fatalf("containment query failed: %v", err)
	}
	var gotContain []int64
	for cRows.Next() {
		var id int64
		if err := cRows.Scan(&id); err != nil {
			t.Fatalf("scan contain id: %v", err)
		}
		gotContain = append(gotContain, id)
	}
	cRows.Close()
	if len(wantContain) == 0 || !reflect.DeepEqual(gotContain, wantContain) {
		t.Fatalf("R-Tree containment IDs mismatch: got %v, want %v", gotContain, wantContain)
	}

	// 5. Test UPDATE, INSERT OR REPLACE, and DELETE (exercising Guttman CondenseTree reinsertion!).
	if _, err := db.ExecContext(ctx,
		`UPDATE geo_boxes SET min_lat = 390.0, max_lat = 395.0, min_lon = 290.0, max_lon = 295.0 WHERE id = 1`,
	); err != nil {
		t.Fatalf("UPDATE R-Tree box: %v", err)
	}
	b1 := groundTruth[1]
	b1.minLat, b1.maxLat, b1.minLon, b1.maxLon = 390.0, 395.0, 290.0, 295.0
	groundTruth[1] = b1

	if _, err := db.ExecContext(ctx,
		`INSERT OR REPLACE INTO geo_boxes VALUES (2, 391.0, 396.0, 291.0, 296.0)`,
	); err != nil {
		t.Fatalf("INSERT OR REPLACE R-Tree box: %v", err)
	}
	b2 := groundTruth[2]
	b2.minLat, b2.maxLat, b2.minLon, b2.maxLon = 391.0, 396.0, 291.0, 296.0
	groundTruth[2] = b2

	// Delete 300 boxes to trigger leaf underflows and Guttman CondenseTree reinsertions.
	if _, err := db.ExecContext(ctx, `DELETE FROM geo_boxes WHERE id BETWEEN 501 AND 800`); err != nil {
		t.Fatalf("DELETE 300 R-Tree boxes: %v", err)
	}
	if _, err := db.ExecContext(ctx, `DELETE FROM geo_places WHERE id BETWEEN 501 AND 800`); err != nil {
		t.Fatalf("DELETE 300 geo_places: %v", err)
	}
	for id := int64(501); id <= 800; id++ {
		delete(groundTruth, id)
	}

	// Cross-pillar query combining R-Tree + WITHOUT ROWID JOIN + JSON lateral json_each + json_group_array!
	var joinedJSON string
	if err := db.QueryRowContext(ctx, `
		SELECT json_group_array(DISTINCT j.value)
		FROM geo_boxes g
		JOIN geo_places p ON p.id = g.id
		JOIN json_each(p.tags) AS j
		WHERE g.max_lat >= 390.0 AND g.min_lat <= 396.0 AND g.max_lon >= 290.0 AND g.min_lon <= 296.0
	`).Scan(&joinedJSON); err != nil {
		t.Fatalf("3-pillar combined query failed: %v", err)
	}
	if !strings.Contains(joinedJSON, `"park"`) || !strings.Contains(joinedJSON, `"station"`) {
		t.Fatalf("unexpected 3-pillar JSON result: %s", joinedJSON)
	}

	// 6. Close without truncating WAL, reopen, verify WAL recovery + InspectFile + /usr/bin/sqlite3 integrity_check!
	if err := db.Close(); err != nil {
		t.Fatalf("db.Close: %v", err)
	}

	assertSQLite3IntegrityOK(t, dbPath)

	rep, err := InspectFile(dbPath)
	if err != nil {
		t.Fatalf("InspectFile: %v", err)
	}
	if !rep.IntegrityOK {
		t.Fatalf("InspectFile IntegrityOK = false: %v", rep.IntegrityMessages)
	}
	// Shadow tables (*_rowid, *_nodes, *_meta) MUST be hidden from rep.Tables!
	for _, tr := range rep.Tables {
		if strings.HasPrefix(tr.Name, "geo_boxes_") || strings.HasPrefix(tr.Name, "voxels_3d_") {
			t.Fatalf("R-Tree shadow table %q leaked into FileReport.Tables", tr.Name)
		}
	}
	foundGeoVTab := false
	for _, vt := range rep.VirtualTables {
		if vt.Name == "geo_boxes" {
			foundGeoVTab = true
			if vt.Module != "rtree" || vt.RowCount != 900 {
				t.Fatalf("VirtualTableReport(geo_boxes) = %+v, want Module=rtree RowCount=900", vt)
			}
		}
	}
	if !foundGeoVTab {
		t.Fatalf("geo_boxes missing from FileReport.VirtualTables: %+v", rep.VirtualTables)
	}

	// Reopen after WAL restart, re-verify spatial query against groundTruth, then DROP TABLE and verify zero leaked pages!
	db2, err := sql.Open(DriverName, dbPath)
	if err != nil {
		t.Fatalf("reopen db2: %v", err)
	}
	defer db2.Close()

	var wantCorner []int64
	for _, b := range groundTruth {
		if b.maxLat >= 388.0 && b.minLat <= 400.0 && b.maxLon >= 288.0 && b.minLon <= 300.0 {
			wantCorner = append(wantCorner, b.id)
		}
	}
	sort.Slice(wantCorner, func(i, j int) bool { return wantCorner[i] < wantCorner[j] })

	r2, err := db2.QueryContext(ctx, `
		SELECT id FROM geo_boxes
		WHERE max_lat >= 388.0 AND min_lat <= 400.0 AND max_lon >= 288.0 AND min_lon <= 300.0
		ORDER BY id
	`)
	if err != nil {
		t.Fatalf("post-restart spatial query: %v", err)
	}
	var gotCorner []int64
	for r2.Next() {
		var id int64
		if err := r2.Scan(&id); err != nil {
			t.Fatalf("scan corner id: %v", err)
		}
		gotCorner = append(gotCorner, id)
	}
	r2.Close()
	if !reflect.DeepEqual(gotCorner, wantCorner) {
		t.Fatalf("post-restart corner IDs = %v, want %v", gotCorner, wantCorner)
	}

	if _, err := db2.ExecContext(ctx, `DROP TABLE voxels_3d`); err != nil {
		t.Fatalf("DROP TABLE voxels_3d: %v", err)
	}
	if _, err := db2.ExecContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
		t.Fatalf("checkpoint db2: %v", err)
	}
	if err := db2.Close(); err != nil {
		t.Fatalf("close db2: %v", err)
	}

	assertSQLite3IntegrityOK(t, dbPath)
}
