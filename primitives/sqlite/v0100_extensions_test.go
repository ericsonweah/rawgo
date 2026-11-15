package sqlite

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func runExternalSQLite3Integrity(t *testing.T, dbPath string) {
	t.Helper()
	sqliteBin, err := exec.LookPath("sqlite3")
	if err != nil {
		if _, stErr := os.Stat("/usr/bin/sqlite3"); stErr == nil {
			sqliteBin = "/usr/bin/sqlite3"
		} else {
			t.Skip("sqlite3 CLI not found on host")
		}
	}
	cmd := exec.Command(sqliteBin, dbPath, "PRAGMA integrity_check;")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("sqlite3 PRAGMA integrity_check failed (%v): %s", err, string(out))
	}
	got := strings.TrimSpace(string(out))
	if got != "ok" {
		t.Fatalf("sqlite3 PRAGMA integrity_check = %q, want %q", got, "ok")
	}
}

// ============================================================================
// 1. Binary Session Changeset & Patchset Replication Tests
// ============================================================================

func TestV0100SessionChangesetAndPatchset_RoundtripCompactnessAndPKLayouts(t *testing.T) {
	if Version != "v0.12.0" {
		t.Fatalf("Version = %q, want %q", Version, "v0.12.0")
	}

	ctx := context.Background()
	dir := t.TempDir()
	primaryPath := filepath.Join(dir, "primary.db")
	repCSPath := filepath.Join(dir, "replica_changeset.db")
	repPSPath := filepath.Join(dir, "replica_patchset.db")

	ddl := `
		CREATE TABLE accounts (
			id INTEGER PRIMARY KEY,
			owner TEXT NOT NULL,
			balance INTEGER NOT NULL,
			notes TEXT
		);
		CREATE TABLE tenant_kv (
			tenant_id INT NOT NULL,
			k TEXT NOT NULL,
			v TEXT NOT NULL,
			PRIMARY KEY (tenant_id, k)
		) WITHOUT ROWID;
		CREATE TABLE sku_stock (
			sku TEXT PRIMARY KEY,
			qty INTEGER NOT NULL,
			warehouse TEXT NOT NULL
		);
	`
	seed := `
		INSERT INTO accounts VALUES
			(1, 'Ada', 1000, 'initial-notes-for-ada-with-long-payload-to-verify-patchset-compactness'),
			(2, 'Grace', 2500, 'initial-notes-for-grace-with-long-payload-to-verify-patchset-compactness'),
			(3, 'Linus', 500, 'to-be-deleted-long-notes-payload-for-compact-patchset-delete-verification');
		INSERT INTO tenant_kv VALUES
			(10, 'theme', 'light'),
			(10, 'region', 'us-west'),
			(20, 'plan', 'pro');
		INSERT INTO sku_stock VALUES
			('SKU-100', 50, 'WH-A'),
			('SKU-200', 15, 'WH-B');
	`

	openSeeded := func(path string) *Engine {
		eng, err := OpenEngine(path)
		if err != nil {
			t.Fatalf("OpenEngine(%s): %v", path, err)
		}
		if _, err := eng.Exec(ctx, ddl); err != nil {
			t.Fatalf("DDL: %v", err)
		}
		if _, err := eng.Exec(ctx, seed); err != nil {
			t.Fatalf("seed: %v", err)
		}
		return eng
	}

	primary := openSeeded(primaryPath)
	defer primary.Close()
	repCS := openSeeded(repCSPath)
	defer repCS.Close()
	repPS := openSeeded(repPSPath)
	defer repPS.Close()

	// Verify explicit PRIMARY KEY requirement on StartSession.
	noPK, err := OpenEngine(":memory:")
	if err != nil {
		t.Fatalf("OpenEngine(:memory:): %v", err)
	}
	defer noPK.Close()
	if _, err := noPK.Exec(ctx, `CREATE TABLE loose_logs (msg TEXT);`); err != nil {
		t.Fatalf("create loose_logs: %v", err)
	}
	if _, err := noPK.StartSession(); err == nil {
		t.Fatalf("expected StartSession() to reject table without explicit PRIMARY KEY")
	}

	// Start session tracking all user tables (sqlite_* automatically excluded).
	sess, err := primary.StartSession()
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	defer sess.Close()

	if !sess.IsEmpty() {
		t.Fatalf("newly started session should be empty")
	}

	// Mutate across INTEGER PRIMARY KEY, WITHOUT ROWID composite PK, and TEXT PRIMARY KEY,
	// including INSERT ... ON CONFLICT DO UPDATE and multi-row statements.
	if _, err := primary.Exec(ctx, `
		UPDATE accounts SET balance = balance + 350 WHERE id = 1;
		DELETE FROM accounts WHERE id = 3;
		INSERT INTO accounts VALUES (4, 'Margaret', 4200, 'apollo-flight-software');
		INSERT INTO accounts(id, owner, balance, notes)
			VALUES (2, 'Grace', 9999, 'updated-via-upsert')
			ON CONFLICT(id) DO UPDATE SET balance = excluded.balance;

		UPDATE tenant_kv SET v = 'dark' WHERE tenant_id = 10 AND k = 'theme';
		DELETE FROM tenant_kv WHERE tenant_id = 10 AND k = 'region';
		INSERT INTO tenant_kv VALUES (20, 'seats', '25');

		UPDATE sku_stock SET qty = 80 WHERE sku = 'SKU-100';
		DELETE FROM sku_stock WHERE sku = 'SKU-200';
		INSERT INTO sku_stock VALUES ('SKU-300', 120, 'WH-C');
	`); err != nil {
		t.Fatalf("primary DML: %v", err)
	}

	if sess.IsEmpty() {
		t.Fatalf("session should not be empty after DML")
	}

	csBytes, err := sess.Changeset()
	if err != nil {
		t.Fatalf("Changeset(): %v", err)
	}
	psBytes, err := sess.Patchset()
	if err != nil {
		t.Fatalf("Patchset(): %v", err)
	}

	if !bytes.HasPrefix(csBytes, []byte("RGC1")) {
		t.Fatalf("changeset missing RGC1 magic")
	}
	if !bytes.HasPrefix(psBytes, []byte("RGP1")) {
		t.Fatalf("patchset missing RGP1 magic")
	}
	if len(psBytes) >= len(csBytes) {
		t.Fatalf("expected compact patchset smaller than changeset: len(patchset)=%d >= len(changeset)=%d", len(psBytes), len(csBytes))
	}

	csEntries, err := InspectChangeset(csBytes)
	if err != nil {
		t.Fatalf("InspectChangeset(cs): %v", err)
	}
	psEntries, err := InspectChangeset(psBytes)
	if err != nil {
		t.Fatalf("InspectChangeset(ps): %v", err)
	}
	if len(csEntries) != 10 || len(psEntries) != 10 {
		t.Fatalf("entry count mismatch: cs=%d ps=%d, want 10", len(csEntries), len(psEntries))
	}
	if csEntries[0].IsPatchset || !psEntries[0].IsPatchset {
		t.Fatalf("IsPatchset flag mismatch on inspected entries")
	}

	// Apply changeset to replica 1 and patchset to replica 2.
	csStats, err := repCS.ApplyChangeset(ctx, csBytes, nil)
	if err != nil {
		t.Fatalf("repCS.ApplyChangeset: %v", err)
	}
	if csStats.IsPatchset || csStats.Applied != 10 || csStats.Conflicts != 0 {
		t.Fatalf("unexpected csStats: %+v", csStats)
	}

	psStats, err := repPS.ApplyChangeset(ctx, psBytes, nil)
	if err != nil {
		t.Fatalf("repPS.ApplyChangeset: %v", err)
	}
	if !psStats.IsPatchset || psStats.Applied != 10 || psStats.Conflicts != 0 {
		t.Fatalf("unexpected psStats: %+v", psStats)
	}

	for _, q := range []string{
		`SELECT id, owner, balance, notes FROM accounts ORDER BY id`,
		`SELECT tenant_id, k, v FROM tenant_kv ORDER BY tenant_id, k`,
		`SELECT sku, qty, warehouse FROM sku_stock ORDER BY sku`,
	} {
		wantQR, err := primary.Query(ctx, q)
		if err != nil {
			t.Fatalf("primary query %q: %v", q, err)
		}
		gotCS, err := repCS.Query(ctx, q)
		if err != nil {
			t.Fatalf("repCS query %q: %v", q, err)
		}
		gotPS, err := repPS.Query(ctx, q)
		if err != nil {
			t.Fatalf("repPS query %q: %v", q, err)
		}
		if fmt.Sprint(gotCS.Rows) != fmt.Sprint(wantQR.Rows) {
			t.Fatalf("changeset replica mismatch for %q:\ngot:  %v\nwant: %v", q, gotCS.Rows, wantQR.Rows)
		}
		if fmt.Sprint(gotPS.Rows) != fmt.Sprint(wantQR.Rows) {
			t.Fatalf("patchset replica mismatch for %q:\ngot:  %v\nwant: %v", q, gotPS.Rows, wantQR.Rows)
		}
	}

	runExternalSQLite3Integrity(t, primaryPath)
	runExternalSQLite3Integrity(t, repCSPath)
	runExternalSQLite3Integrity(t, repPSPath)
}

func TestV0100SessionInvertConcatAndSavepointRollbackExactness(t *testing.T) {
	ctx := context.Background()
	eng, err := OpenEngine(":memory:")
	if err != nil {
		t.Fatalf("OpenEngine: %v", err)
	}
	defer eng.Close()

	if _, err := eng.Exec(ctx, `
		CREATE TABLE items (
			id INTEGER PRIMARY KEY,
			name TEXT NOT NULL,
			price INTEGER NOT NULL
		);
		INSERT INTO items VALUES (1, 'Keyboard', 100), (2, 'Mouse', 50), (3, 'Monitor', 300);
	`); err != nil {
		t.Fatalf("setup: %v", err)
	}

	// 1. Verify SAVEPOINT & ROLLBACK exclusion.
	sess1, err := eng.StartSession("ITEMS") // case-insensitive table filter
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}

	if _, err := eng.Exec(ctx, `
		BEGIN;
		UPDATE items SET price = 120 WHERE id = 1;
		SAVEPOINT sp_aborted;
		INSERT INTO items VALUES (99, 'Phantom', 999);
		DELETE FROM items WHERE id = 2;
		UPDATE items SET price = 777 WHERE id = 3;
		ROLLBACK TO sp_aborted;
		RELEASE sp_aborted;
		COMMIT;

		BEGIN;
		DELETE FROM items WHERE id = 3;
		INSERT INTO items VALUES (88, 'RolledBackTxn', 888);
		ROLLBACK;
	`); err != nil {
		t.Fatalf("txns with savepoint/rollback: %v", err)
	}

	cs1, err := sess1.Changeset()
	if err != nil {
		t.Fatalf("sess1.Changeset: %v", err)
	}
	ps1, err := sess1.Patchset()
	if err != nil {
		t.Fatalf("sess1.Patchset: %v", err)
	}
	_ = sess1.Close()

	entries1, err := InspectChangeset(cs1)
	if err != nil {
		t.Fatalf("InspectChangeset(cs1): %v", err)
	}
	if len(entries1) != 1 || entries1[0].Op != OpUpdate || entries1[0].OldValues[0].Int64() != 1 || entries1[0].NewValues[2].Int64() != 120 {
		t.Fatalf("expected ONLY committed id=1 price=120 update after savepoint & txn rollbacks, got %+v", entries1)
	}

	// Verify InvertChangeset rejects patchsets with a descriptive error.
	if _, err := InvertChangeset(ps1); !errors.Is(err, ErrChangesetFormat) {
		t.Fatalf("InvertChangeset(patchset) error = %v, want ErrChangesetFormat", err)
	}

	// 2. Record a second changeset cs2 exercising all ConcatChangesets coalescing paths:
	// - id=1: UPDATE(100->120) + UPDATE(120->135) => UPDATE(100->135)
	// - id=2: DELETE(in csA) + INSERT(in csB) => UPDATE
	// - id=3: UPDATE(in csA) + DELETE(in csB) => DELETE(original 300)
	// - id=4: INSERT(in csA) + UPDATE(in csB) => INSERT(updated)
	// - id=5: INSERT(in csA) + DELETE(in csB) => no-op!
	baseClone, err := OpenEngine(":memory:")
	if err != nil {
		t.Fatalf("OpenEngine clone: %v", err)
	}
	defer baseClone.Close()
	if _, err := baseClone.Exec(ctx, `
		CREATE TABLE items (id INTEGER PRIMARY KEY, name TEXT NOT NULL, price INTEGER NOT NULL);
		INSERT INTO items VALUES (1, 'Keyboard', 100), (2, 'Mouse', 50), (3, 'Monitor', 300);
	`); err != nil {
		t.Fatalf("clone setup: %v", err)
	}

	// Reset eng to exact base state using InvertChangeset(cs1)!
	inv1, err := InvertChangeset(cs1)
	if err != nil {
		t.Fatalf("InvertChangeset(cs1): %v", err)
	}
	if _, err := eng.ApplyChangeset(ctx, inv1, nil); err != nil {
		t.Fatalf("ApplyChangeset(inv1): %v", err)
	}

	sessA, err := eng.StartSession("items")
	if err != nil {
		t.Fatalf("StartSession A: %v", err)
	}
	if _, err := eng.Exec(ctx, `
		UPDATE items SET price = 120 WHERE id = 1;
		DELETE FROM items WHERE id = 2;
		UPDATE items SET price = 350 WHERE id = 3;
		INSERT INTO items VALUES (4, 'Stand', 40);
		INSERT INTO items VALUES (5, 'TempCable', 10);
	`); err != nil {
		t.Fatalf("exec A: %v", err)
	}
	csA, err := sessA.Changeset()
	if err != nil {
		t.Fatalf("sessA.Changeset: %v", err)
	}
	_ = sessA.Close()

	sessB, err := eng.StartSession("items")
	if err != nil {
		t.Fatalf("StartSession B: %v", err)
	}
	if _, err := eng.Exec(ctx, `
		UPDATE items SET price = 135 WHERE id = 1;
		INSERT INTO items VALUES (2, 'MousePro', 65);
		DELETE FROM items WHERE id = 3;
		UPDATE items SET price = 45 WHERE id = 4;
		DELETE FROM items WHERE id = 5;
	`); err != nil {
		t.Fatalf("exec B: %v", err)
	}
	csB, err := sessB.Changeset()
	if err != nil {
		t.Fatalf("sessB.Changeset: %v", err)
	}
	_ = sessB.Close()

	concatCS, err := ConcatChangesets(csA, csB)
	if err != nil {
		t.Fatalf("ConcatChangesets: %v", err)
	}
	concatEntries, err := InspectChangeset(concatCS)
	if err != nil {
		t.Fatalf("InspectChangeset(concatCS): %v", err)
	}
	// id=5 must be eliminated (INSERT + DELETE -> no-op), leaving ids 1, 2, 3, 4!
	if len(concatEntries) != 4 {
		t.Fatalf("expected 4 coalesced entries (id=5 eliminated), got %d: %+v", len(concatEntries), concatEntries)
	}

	// Apply concatCS to baseClone and verify exact match with eng, then invert concatCS and verify base restoration!
	if _, err := baseClone.ApplyChangeset(ctx, concatCS, nil); err != nil {
		t.Fatalf("baseClone.ApplyChangeset(concatCS): %v", err)
	}
	q := `SELECT id, name, price FROM items ORDER BY id`
	gotClone, _ := baseClone.Query(ctx, q)
	wantEng, _ := eng.Query(ctx, q)
	if fmt.Sprint(gotClone.Rows) != fmt.Sprint(wantEng.Rows) {
		t.Fatalf("concat apply mismatch:\ngot:  %v\nwant: %v", gotClone.Rows, wantEng.Rows)
	}

	invConcat, err := InvertChangeset(concatCS)
	if err != nil {
		t.Fatalf("InvertChangeset(concatCS): %v", err)
	}
	if _, err := baseClone.ApplyChangeset(ctx, invConcat, nil); err != nil {
		t.Fatalf("baseClone.ApplyChangeset(invConcat): %v", err)
	}
	restored, _ := baseClone.Query(ctx, q)
	if len(restored.Rows) != 3 || restored.Rows[0][2].Int64() != 100 || restored.Rows[1][1].Text() != "Mouse" || restored.Rows[2][2].Int64() != 300 {
		t.Fatalf("unexpected restored state after InvertChangeset: %v", restored.Rows)
	}
}

func TestV0100SessionApplyChangeset_ConflictOmitReplaceAbortAndForeignKeys(t *testing.T) {
	ctx := context.Background()

	buildSourceChangeset := func() []byte {
		src, err := OpenEngine(":memory:")
		if err != nil {
			t.Fatalf("OpenEngine src: %v", err)
		}
		defer src.Close()
		_, err = src.Exec(ctx, `
			CREATE TABLE users (
				id INTEGER PRIMARY KEY,
				email TEXT NOT NULL UNIQUE,
				score INTEGER NOT NULL CHECK (score >= 0)
			);
			INSERT INTO users VALUES (1, 'a@rawgo.dev', 10), (2, 'b@rawgo.dev', 20), (3, 'c@rawgo.dev', 30);
		`)
		if err != nil {
			t.Fatalf("src setup: %v", err)
		}
		sess, err := src.StartSession("users")
		if err != nil {
			t.Fatalf("StartSession: %v", err)
		}
		_, err = src.Exec(ctx, `
			UPDATE users SET score = 15 WHERE id = 1;
			UPDATE users SET score = 25 WHERE id = 2;
			DELETE FROM users WHERE id = 3;
			INSERT INTO users VALUES (4, 'd@rawgo.dev', 40);
		`)
		if err != nil {
			t.Fatalf("src mutations: %v", err)
		}
		cs, err := sess.Changeset()
		if err != nil {
			t.Fatalf("Changeset: %v", err)
		}
		_ = sess.Close()
		return cs
	}

	cs := buildSourceChangeset()

	newDivergedReplica := func() *Engine {
		rep, err := OpenEngine(":memory:")
		if err != nil {
			t.Fatalf("OpenEngine rep: %v", err)
		}
		// Diverge replica:
		// - id=1 is untouched (score=10) -> applies cleanly FIRST!
		// - id=2 has score=999 instead of 20 -> ConflictData!
		// - id=3 was already deleted -> ConflictNotFound!
		// - id=4 already exists -> ConflictConflict!
		_, err = rep.Exec(ctx, `
			CREATE TABLE users (
				id INTEGER PRIMARY KEY,
				email TEXT NOT NULL UNIQUE,
				score INTEGER NOT NULL CHECK (score >= 0)
			);
			INSERT INTO users VALUES (1, 'a@rawgo.dev', 10), (2, 'b@rawgo.dev', 999), (4, 'existing4@rawgo.dev', 400);
		`)
		if err != nil {
			t.Fatalf("rep setup: %v", err)
		}
		return rep
	}

	// 1. ConflictAbort MUST roll back id=1 (which applied before id=2's conflict) atomically!
	repAbort := newDivergedReplica()
	defer repAbort.Close()
	_, err := repAbort.ApplyChangeset(ctx, cs, func(ci ConflictInfo) ConflictAction {
		return ConflictAbort
	})
	if !errors.Is(err, ErrChangesetAborted) {
		t.Fatalf("expected ErrChangesetAborted, got %v", err)
	}
	qrAbort, _ := repAbort.Query(ctx, `SELECT id, score FROM users ORDER BY id`)
	if qrAbort.Rows[0][1].Int64() != 10 {
		t.Fatalf("ConflictAbort failed to atomically roll back earlier row id=1: got score %d, want 10", qrAbort.Rows[0][1].Int64())
	}

	// 2. ConflictOmit skips conflicting rows while keeping clean id=1 update.
	repOmit := newDivergedReplica()
	defer repOmit.Close()
	var seenTypes []ConflictType
	omitStats, err := repOmit.ApplyChangeset(ctx, cs, func(ci ConflictInfo) ConflictAction {
		seenTypes = append(seenTypes, ci.Type)
		return ConflictOmit
	})
	if err != nil {
		t.Fatalf("ConflictOmit ApplyChangeset: %v", err)
	}
	if omitStats.Applied != 1 || omitStats.Omitted != 3 || omitStats.Conflicts != 3 {
		t.Fatalf("unexpected omitStats: %+v (seen=%v)", omitStats, seenTypes)
	}
	qrOmit, _ := repOmit.Query(ctx, `SELECT id, score FROM users ORDER BY id`)
	if qrOmit.Rows[0][1].Int64() != 15 || qrOmit.Rows[1][1].Int64() != 999 || qrOmit.Rows[2][1].Int64() != 400 {
		t.Fatalf("unexpected state after ConflictOmit: %v", qrOmit.Rows)
	}

	// 3. ConflictReplace overwrites ConflictData (id=2 -> 25) and ConflictConflict (id=4 -> d@rawgo.dev, 40),
	// and omits ConflictNotFound on DELETE (id=3).
	repReplace := newDivergedReplica()
	defer repReplace.Close()
	repStats, err := repReplace.ApplyChangeset(ctx, cs, func(ci ConflictInfo) ConflictAction {
		if ci.Type == ConflictNotFound {
			return ConflictOmit
		}
		return ConflictReplace
	})
	if err != nil {
		t.Fatalf("ConflictReplace ApplyChangeset: %v", err)
	}
	if repStats.Replaced != 2 || repStats.Applied != 3 {
		t.Fatalf("unexpected repStats: %+v", repStats)
	}
	qrRep, _ := repReplace.Query(ctx, `SELECT id, email, score FROM users ORDER BY id`)
	if qrRep.Rows[0][2].Int64() != 15 || qrRep.Rows[1][2].Int64() != 25 || qrRep.Rows[2][1].Text() != "d@rawgo.dev" {
		t.Fatalf("unexpected state after ConflictReplace: %v", qrRep.Rows)
	}

	// 4. Secondary UNIQUE ConflictConstraint + Foreign Key ConflictForeignKey.
	fkSrc, _ := OpenEngine(":memory:")
	defer fkSrc.Close()
	_, _ = fkSrc.Exec(ctx, `
		CREATE TABLE parents (id INTEGER PRIMARY KEY, label TEXT);
		CREATE TABLE child_items (id INTEGER PRIMARY KEY, parent_id INTEGER REFERENCES parents(id));
		INSERT INTO parents VALUES (10, 'P10');
	`)
	fkSess, _ := fkSrc.StartSession()
	_, _ = fkSrc.Exec(ctx, `INSERT INTO child_items VALUES (1, 10);`)
	fkCS, _ := fkSess.Changeset()
	_ = fkSess.Close()

	fkRep, _ := OpenEngine(":memory:")
	defer fkRep.Close()
	_, _ = fkRep.Exec(ctx, `
		PRAGMA foreign_keys = ON;
		CREATE TABLE parents (id INTEGER PRIMARY KEY, label TEXT);
		CREATE TABLE child_items (id INTEGER PRIMARY KEY, parent_id INTEGER REFERENCES parents(id));
	`) // Note: parent id=10 missing in fkRep!

	var gotFKConflict bool
	_, err = fkRep.ApplyChangeset(ctx, fkCS, func(ci ConflictInfo) ConflictAction {
		if ci.Type == ConflictForeignKey && ci.ForeignKeyViolations == 1 {
			gotFKConflict = true
		}
		return ConflictAbort
	})
	if !gotFKConflict || !errors.Is(err, ErrChangesetAborted) {
		t.Fatalf("expected ConflictForeignKey abort, gotFKConflict=%v err=%v", gotFKConflict, err)
	}
	remRows, _ := fkRep.Query(ctx, `SELECT COUNT(*) FROM child_items`)
	if remRows.Rows[0][0].Int64() != 0 {
		t.Fatalf("expected orphan child row rolled back on ConflictForeignKey abort")
	}
}

// ============================================================================
// 2. Authenticated At-Rest Page Encryption (AES-256-GCM + HKDF-SHA-256) Tests
// ============================================================================

func TestV0100AtRestEncryption_AES256GCM_PersistenceWALCleartextScanAndTamperSwapDefense(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()

	key1 := make([]byte, CipherKeySize)
	wrongKey := make([]byte, CipherKeySize)
	for i := range key1 {
		key1[i] = byte(0x11 + i*3)
		wrongKey[i] = byte(0xA5 ^ i)
	}

	const dbSecret = "TOP_SECRET_ALPHA_CLEARTEXT_SENTINEL_99481"
	const walSecret = "TOP_SECRET_WAL_CLEARTEXT_SENTINEL_77231"

	// Part A: Encrypted multi-page database in DELETE mode + page-swap & bit-tamper attacks.
	encPath := filepath.Join(dir, "vault_delete.db")
	eng, err := OpenEncrypted(encPath, key1)
	if err != nil {
		t.Fatalf("OpenEncrypted: %v", err)
	}

	stQR, err := eng.Query(ctx, `PRAGMA cipher_status;`)
	if err != nil {
		t.Fatalf("PRAGMA cipher_status: %v", err)
	}
	if len(stQR.Rows) != 1 ||
		stQR.Rows[0][0].Int64() != 1 ||
		stQR.Rows[0][1].Text() != CipherName ||
		len(stQR.Rows[0][2].Text()) != 32 ||
		stQR.Rows[0][3].Int64() != 4096 {
		t.Fatalf("unexpected PRAGMA cipher_status row: %v", stQR.Rows)
	}

	if _, err := eng.Exec(ctx, `CREATE TABLE vault (id INTEGER PRIMARY KEY, secret TEXT NOT NULL, pad TEXT NOT NULL);`); err != nil {
		t.Fatalf("create vault: %v", err)
	}
	for i := 1; i <= 40; i++ {
		payload := fmt.Sprintf("%s-row-%03d-%s", dbSecret, i, strings.Repeat("X", 300))
		if _, err := eng.Exec(ctx, `INSERT INTO vault VALUES (?, ?, ?)`, i, dbSecret, payload); err != nil {
			t.Fatalf("insert row %d: %v", i, err)
		}
	}
	if eng.PageCount() < 4 {
		t.Fatalf("expected at least 4 database pages for page-swap test, got %d", eng.PageCount())
	}
	if err := eng.Close(); err != nil {
		t.Fatalf("Close vault_delete: %v", err)
	}

	rawDBBytes, err := os.ReadFile(encPath)
	if err != nil {
		t.Fatalf("ReadFile(encPath): %v", err)
	}
	if bytes.Contains(rawDBBytes, []byte(dbSecret)) || bytes.Contains(rawDBBytes, []byte("SQLite format 3")) {
		t.Fatalf("SECURITY FAILURE: cleartext secret or plaintext SQLite header leaked in encrypted .db file!")
	}

	// Reopen with correct key via OpenEncrypted and verify persistence.
	reopenOK, err := OpenEncrypted(encPath, key1)
	if err != nil {
		t.Fatalf("reopen OpenEncrypted: %v", err)
	}
	cntQR, err := reopenOK.Query(ctx, `SELECT COUNT(*), MIN(secret) FROM vault`)
	if err != nil || cntQR.Rows[0][0].Int64() != 40 || cntQR.Rows[0][1].Text() != dbSecret {
		t.Fatalf("unexpected decrypted rows on reopen: err=%v rows=%v", err, cntQR.Rows)
	}
	_ = reopenOK.Close()

	// Opening without key MUST fail closed with ErrInvalidCipherKey.
	if _, err := OpenEngine(encPath); !errors.Is(err, ErrInvalidCipherKey) {
		t.Fatalf("OpenEngine without key error = %v, want ErrInvalidCipherKey", err)
	}

	// Opening with wrong key MUST fail closed with ErrInvalidCipherKey.
	if _, err := OpenEncrypted(encPath, wrongKey); !errors.Is(err, ErrInvalidCipherKey) {
		t.Fatalf("OpenEncrypted wrongKey error = %v, want ErrInvalidCipherKey", err)
	}

	// Single-bit tamper on encrypted Page 2 MUST fail closed with ErrEncryptedPageTampered.
	tamperPath := filepath.Join(dir, "vault_tampered.db")
	tamperedBytes := append([]byte(nil), rawDBBytes...)
	p2Off := EncryptedPageOffset(2, DefaultPageSize)
	tamperedBytes[p2Off+25] ^= 0x01
	if err := os.WriteFile(tamperPath, tamperedBytes, 0o644); err != nil {
		t.Fatalf("WriteFile tamperPath: %v", err)
	}
	tamperEng, err := OpenEncrypted(tamperPath, key1)
	if err == nil {
		_, err = tamperEng.Query(ctx, `SELECT COUNT(*) FROM vault`)
		_ = tamperEng.Close()
	}
	if !errors.Is(err, ErrEncryptedPageTampered) {
		t.Fatalf("single-bit tamper error = %v, want ErrEncryptedPageTampered", err)
	}

	// PAGE-SWAP ATTACK: swap valid encrypted Page 2 and Page 3 slots on disk!
	// Both slots were genuinely encrypted under key1, so only binding pageNo into AES-256-GCM AAD catches this!
	swapPath := filepath.Join(dir, "vault_swapped.db")
	swappedBytes := append([]byte(nil), rawDBBytes...)
	slotLen := int64(DefaultPageSize + CipherPageOverhead)
	p3Off := EncryptedPageOffset(3, DefaultPageSize)
	page2Slot := append([]byte(nil), swappedBytes[p2Off:p2Off+slotLen]...)
	copy(swappedBytes[p2Off:p2Off+slotLen], swappedBytes[p3Off:p3Off+slotLen])
	copy(swappedBytes[p3Off:p3Off+slotLen], page2Slot)
	if err := os.WriteFile(swapPath, swappedBytes, 0o644); err != nil {
		t.Fatalf("WriteFile swapPath: %v", err)
	}
	swapEng, err := OpenEncrypted(swapPath, key1)
	if err == nil {
		_, err = swapEng.Query(ctx, `SELECT id, secret FROM vault ORDER BY id`)
		_ = swapEng.Close()
	}
	if !errors.Is(err, ErrEncryptedPageTampered) {
		t.Fatalf("page-swap attack (page 2 <-> page 3) error = %v, want ErrEncryptedPageTampered", err)
	}

	// Part B: Encrypted WAL mode — verify zero cleartext in BOTH .db and -wal + WAL tamper detection!
	walDBPath := filepath.Join(dir, "vault_wal.db")
	walEng, err := OpenEncrypted(walDBPath, key1)
	if err != nil {
		t.Fatalf("OpenEncrypted walDB: %v", err)
	}
	if _, err := walEng.Exec(ctx, `
		PRAGMA journal_mode = WAL;
		CREATE TABLE wal_secrets (id INTEGER PRIMARY KEY, token TEXT NOT NULL);
		INSERT INTO wal_secrets VALUES (1, '`+walSecret+`'), (2, '`+dbSecret+`');
	`); err != nil {
		t.Fatalf("walDB writes: %v", err)
	}

	rawWALBytes, err := os.ReadFile(walDBPath + "-wal")
	if err != nil || len(rawWALBytes) == 0 {
		t.Fatalf("expected non-empty encrypted -wal file: err=%v len=%d", err, len(rawWALBytes))
	}
	if bytes.Contains(rawWALBytes, []byte(walSecret)) || bytes.Contains(rawWALBytes, []byte(dbSecret)) {
		t.Fatalf("SECURITY FAILURE: cleartext secret leaked inside -wal file!")
	}
	rawMainDuringWAL, _ := os.ReadFile(walDBPath)
	if bytes.Contains(rawMainDuringWAL, []byte(walSecret)) || bytes.Contains(rawMainDuringWAL, []byte(dbSecret)) {
		t.Fatalf("SECURITY FAILURE: cleartext secret leaked inside main .db file in WAL mode!")
	}

	// Close without checkpointing (or reopen from WAL) and verify WAL frame decryption on reopen.
	if err := walEng.Close(); err != nil {
		t.Fatalf("walEng.Close: %v", err)
	}
	walReopen, err := OpenEncrypted(walDBPath, key1)
	if err != nil {
		t.Fatalf("walReopen: %v", err)
	}
	wQR, err := walReopen.Query(ctx, `SELECT token FROM wal_secrets ORDER BY id`)
	if err != nil || len(wQR.Rows) != 2 || wQR.Rows[0][0].Text() != walSecret {
		t.Fatalf("unexpected WAL reopen query result: err=%v rows=%v", err, wQR.Rows)
	}
	_ = walReopen.Close()

	// Bit-flip a committed frame inside <db>-wal and verify reopen fails closed with ErrEncryptedPageTampered!
	corruptWALBytes, err := os.ReadFile(walDBPath + "-wal")
	if err != nil {
		t.Fatalf("ReadFile wal: %v", err)
	}
	if len(corruptWALBytes) > WALHeaderSize+WALFrameHeaderSize+32 {
		corruptWALBytes[WALHeaderSize+WALFrameHeaderSize+20] ^= 0x80
		if err := os.WriteFile(walDBPath+"-wal", corruptWALBytes, 0o644); err != nil {
			t.Fatalf("WriteFile corrupt wal: %v", err)
		}
		if badWALEng, err := OpenEncrypted(walDBPath, key1); !errors.Is(err, ErrEncryptedPageTampered) {
			if badWALEng != nil {
				_ = badWALEng.Close()
			}
			t.Fatalf("tampered WAL reopen error = %v, want ErrEncryptedPageTampered", err)
		}
	}
}

func TestV0100AtRestEncryption_PragmaHexkeyRekeyRotationAndSQLite3Integrity(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()

	k1Hex := "000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f"
	k2Hex := "f0e1d2c3b4a5968778695a4b3c2d1e0f0f1e2d3c4b5a69788796a5b4c3d2e1f0"
	k1Raw, _ := hex.DecodeString(k1Hex)
	k2Raw, _ := hex.DecodeString(k2Hex)

	// 1. Verify standard unencrypted DB remains 100% byte-for-byte SQLite3 format.
	plainPath := filepath.Join(dir, "standard_plain.db")
	plainEng, err := OpenEngine(plainPath)
	if err != nil {
		t.Fatalf("OpenEngine(plainPath): %v", err)
	}
	if _, err := plainEng.Exec(ctx, `
		PRAGMA journal_mode = WAL;
		CREATE TABLE docs (id INTEGER PRIMARY KEY, title TEXT NOT NULL);
		INSERT INTO docs VALUES (1, 'Standard SQLite Format'), (2, 'Zero Overhead Default');
		PRAGMA wal_checkpoint(TRUNCATE);
	`); err != nil {
		t.Fatalf("plainEng exec: %v", err)
	}
	stPlain, _ := plainEng.Query(ctx, `PRAGMA cipher_status;`)
	if stPlain.Rows[0][0].Int64() != 0 || stPlain.Rows[0][1].Text() != "plaintext" {
		t.Fatalf("expected plaintext cipher_status, got %v", stPlain.Rows)
	}
	_ = plainEng.Close()
	runExternalSQLite3Integrity(t, plainPath)

	// 2. Test full live rotation: plaintext -> K1 -> K2 -> plaintext ('') in WAL mode!
	rotPath := filepath.Join(dir, "rotate.db")
	rotEng, err := OpenEngine(rotPath)
	if err != nil {
		t.Fatalf("OpenEngine(rotPath): %v", err)
	}
	const rotSecret = "ROTATION_SECRET_PAYLOAD_55129"
	if _, err := rotEng.Exec(ctx, `
		PRAGMA journal_mode = WAL;
		CREATE TABLE ledger (id INTEGER PRIMARY KEY, memo TEXT NOT NULL, amount INTEGER NOT NULL);
		INSERT INTO ledger VALUES (1, '`+rotSecret+`', 5000), (2, 'invoice-2', 7500);
	`); err != nil {
		t.Fatalf("seed rotate.db: %v", err)
	}

	// Rotate plaintext -> K1
	if _, err := rotEng.Exec(ctx, fmt.Sprintf(`PRAGMA rekey = '%s';`, k1Hex)); err != nil {
		t.Fatalf("PRAGMA rekey -> K1: %v", err)
	}
	stK1, _ := rotEng.Query(ctx, `PRAGMA cipher_status;`)
	salt1 := stK1.Rows[0][2].Text()
	if stK1.Rows[0][0].Int64() != 1 || len(salt1) != 32 {
		t.Fatalf("expected encrypted cipher_status after K1 rekey, got %v", stK1.Rows)
	}
	_ = rotEng.Close()

	rawK1, _ := os.ReadFile(rotPath)
	if bytes.Contains(rawK1, []byte(rotSecret)) {
		t.Fatalf("cleartext leaked on disk after PRAGMA rekey -> K1")
	}

	// Reopen with K1 and rotate K1 -> K2
	rotEngK1, err := OpenEncrypted(rotPath, k1Raw)
	if err != nil {
		t.Fatalf("OpenEncrypted(K1): %v", err)
	}
	if _, err := rotEngK1.Exec(ctx, `INSERT INTO ledger VALUES (3, 'added-under-k1', 900);`); err != nil {
		t.Fatalf("insert under K1: %v", err)
	}
	if _, err := rotEngK1.Exec(ctx, fmt.Sprintf(`PRAGMA rekey = '%s';`, k2Hex)); err != nil {
		t.Fatalf("PRAGMA rekey K1 -> K2: %v", err)
	}
	stK2, _ := rotEngK1.Query(ctx, `PRAGMA cipher_status;`)
	salt2 := stK2.Rows[0][2].Text()
	if salt2 == "" || salt2 == salt1 {
		t.Fatalf("expected fresh KDF salt on K1 -> K2 rotation: salt1=%q salt2=%q", salt1, salt2)
	}
	_ = rotEngK1.Close()

	// Old key K1 must now be rejected!
	if _, err := OpenEncrypted(rotPath, k1Raw); !errors.Is(err, ErrInvalidCipherKey) {
		t.Fatalf("expected old key K1 to fail with ErrInvalidCipherKey after rekey to K2, got %v", err)
	}

	// Reopen with K2, verify all 3 rows, then rotate K2 -> plaintext ('')!
	rotEngK2, err := OpenEncrypted(rotPath, k2Raw)
	if err != nil {
		t.Fatalf("OpenEncrypted(K2): %v", err)
	}
	if _, err := rotEngK2.Exec(ctx, `PRAGMA rekey = '';`); err != nil {
		t.Fatalf("PRAGMA rekey K2 -> plaintext: %v", err)
	}
	stDec, _ := rotEngK2.Query(ctx, `PRAGMA cipher_status;`)
	if stDec.Rows[0][0].Int64() != 0 || stDec.Rows[0][1].Text() != "plaintext" {
		t.Fatalf("expected plaintext cipher_status after rekey='', got %v", stDec.Rows)
	}
	// Switch back to DELETE or checkpoint WAL so sqlite3 validates full main DB image cleanly.
	if _, err := rotEngK2.Exec(ctx, `PRAGMA wal_checkpoint(TRUNCATE);`); err != nil {
		t.Fatalf("wal_checkpoint: %v", err)
	}
	_ = rotEngK2.Close()

	// Reopen as standard unencrypted DB AND validate with /usr/bin/sqlite3 PRAGMA integrity_check!
	finalPlain, err := OpenEngine(rotPath)
	if err != nil {
		t.Fatalf("OpenEngine after decrypt rekey: %v", err)
	}
	rowsQR, err := finalPlain.Query(ctx, `SELECT id, memo, amount FROM ledger ORDER BY id`)
	if err != nil || len(rowsQR.Rows) != 3 || rowsQR.Rows[0][1].Text() != rotSecret || rowsQR.Rows[2][2].Int64() != 900 {
		t.Fatalf("unexpected rows after full rotation cycle: err=%v rows=%v", err, rowsQR.Rows)
	}
	_ = finalPlain.Close()
	runExternalSQLite3Integrity(t, rotPath)

	// 3. Also test fresh DB initialization via SQL PRAGMA hexkey = '...' + DSN ?_hexkey=...
	hexPath := filepath.Join(dir, "hexkey_init.db")
	hexEng, err := OpenEngine(hexPath)
	if err != nil {
		t.Fatalf("OpenEngine(hexPath): %v", err)
	}
	if _, err := hexEng.Exec(ctx, fmt.Sprintf(`PRAGMA hexkey = '%s';`, k1Hex)); err != nil {
		t.Fatalf("PRAGMA hexkey init: %v", err)
	}
	if _, err := hexEng.Exec(ctx, `CREATE TABLE kv (k TEXT PRIMARY KEY, v TEXT); INSERT INTO kv VALUES ('auth', 'ok');`); err != nil {
		t.Fatalf("hexEng create/insert: %v", err)
	}
	_ = hexEng.Close()

	sqlDB, err := Open(hexPath + "?_hexkey=" + k1Hex)
	if err != nil {
		t.Fatalf("Open DSN _hexkey: %v", err)
	}
	defer sqlDB.Close()
	var gotVal string
	if err := sqlDB.QueryRowContext(ctx, `SELECT v FROM kv WHERE k = 'auth'`).Scan(&gotVal); err != nil || gotVal != "ok" {
		t.Fatalf("DSN _hexkey query failed: got=%q err=%v", gotVal, err)
	}
}

// ============================================================================
// 3. PostgreSQL / SQLite 3.33+ UPDATE ... FROM Joins & RETURNING Tests
// ============================================================================

func TestV0100UpdateFrom_SingleMultiJoinLeftJoinAliasesReturningSavepointAndSessionCapture(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "update_from.db")

	eng, err := OpenEngine(dbPath)
	if err != nil {
		t.Fatalf("OpenEngine: %v", err)
	}
	defer eng.Close()

	if _, err := eng.Exec(ctx, `
		CREATE TABLE accounts (
			id INTEGER PRIMARY KEY,
			tier TEXT NOT NULL,
			balance INTEGER NOT NULL CHECK (balance >= 0),
			updated_by TEXT NOT NULL DEFAULT 'init'
		);
		CREATE TABLE deltas (
			acct_id INTEGER PRIMARY KEY,
			delta INTEGER NOT NULL,
			source_tag TEXT NOT NULL
		);
		CREATE TABLE tier_bonuses (
			tier TEXT PRIMARY KEY,
			bonus INTEGER NOT NULL
		);
		CREATE TABLE audit_log (
			seq INTEGER PRIMARY KEY,
			acct_id INTEGER NOT NULL,
			old_bal INTEGER NOT NULL,
			new_bal INTEGER NOT NULL
		);
		CREATE TRIGGER trg_accounts_after_upd
		AFTER UPDATE ON accounts
		BEGIN
			INSERT INTO audit_log(acct_id, old_bal, new_bal) VALUES (OLD.id, OLD.balance, NEW.balance);
		END;

		CREATE TABLE cluster_prices (
			region TEXT NOT NULL,
			sku TEXT NOT NULL,
			cents INTEGER NOT NULL,
			PRIMARY KEY (region, sku)
		) WITHOUT ROWID;

		INSERT INTO accounts VALUES
			(1, 'gold', 1000, 'seed'),
			(2, 'silver', 500, 'seed'),
			(3, 'bronze', 200, 'seed'),
			(4, 'gold', 800, 'seed');
		INSERT INTO deltas VALUES
			(1, 250, 'batch-1'),
			(2, -100, 'batch-1'),
			(3, 50, 'batch-1');
		INSERT INTO tier_bonuses VALUES
			('gold', 100),
			('silver', 25);
		INSERT INTO cluster_prices VALUES
			('us', 'A1', 1000),
			('eu', 'A1', 1200),
			('us', 'B2', 500);
	`); err != nil {
		t.Fatalf("setup schema: %v", err)
	}

	// Start Session to capture UPDATE ... FROM mutations (and verify rolled-back SAVEPOINT exclusion!).
	sess, err := eng.StartSession("accounts", "cluster_prices")
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	defer sess.Close()

	// 1. Verify EXPLAIN QUERY PLAN on UPDATE ... FROM join chain.
	eqp, err := eng.Query(ctx, `
		EXPLAIN QUERY PLAN
		UPDATE accounts AS a
		SET balance = a.balance + d.delta + COALESCE(tb.bonus, 0),
		    updated_by = d.source_tag
		FROM deltas AS d
		LEFT JOIN tier_bonuses AS tb ON tb.tier = a.tier
		WHERE a.id = d.acct_id;
	`)
	if err != nil || len(eqp.Rows) < 2 {
		t.Fatalf("EXPLAIN QUERY PLAN UPDATE ... FROM failed: err=%v rows=%v", err, eqp)
	}
	foundUpdatePlan := false
	for _, r := range eqp.Rows {
		if strings.Contains(r[3].Text(), "UPDATE accounts AS a") {
			foundUpdatePlan = true
		}
	}
	if !foundUpdatePlan {
		t.Fatalf("expected UPDATE plan node in EXPLAIN QUERY PLAN, got %v", eqp.Rows)
	}

	// 2. Execute multi-table UPDATE ... FROM (INNER + LEFT JOIN) with RETURNING referencing both target and source aliases!
	retQR, err := eng.Query(ctx, `
		UPDATE accounts AS a
		SET balance = a.balance + d.delta + COALESCE(tb.bonus, 0),
		    updated_by = d.source_tag
		FROM deltas AS d
		LEFT JOIN tier_bonuses AS tb ON tb.tier = a.tier
		WHERE a.id = d.acct_id
		RETURNING a.id, a.balance, d.delta, COALESCE(tb.bonus, 0) AS applied_bonus;
	`)
	if err != nil {
		t.Fatalf("UPDATE ... FROM ... RETURNING: %v", err)
	}
	if retQR.Affected != 3 || len(retQR.Rows) != 3 {
		t.Fatalf("expected 3 updated/returned rows, affected=%d rows=%v", retQR.Affected, retQR.Rows)
	}
	// Expected balances:
	// id=1 (gold):   1000 + 250 + 100 = 1350
	// id=2 (silver): 500  - 100 + 25  = 425
	// id=3 (bronze, LEFT JOIN unmatched -> COALESCE 0): 200 + 50 + 0 = 250
	// id=4 (unmatched in deltas): untouched at 800
	wantBalances := []int64{1350, 425, 250}
	for i, wantB := range wantBalances {
		if retQR.Rows[i][1].Int64() != wantB {
			t.Fatalf("row %d RETURNING balance = %d, want %d (full row: %v)", i, retQR.Rows[i][1].Int64(), wantB, retQR.Rows[i])
		}
	}

	// Verify AFTER UPDATE trigger fired for each updated target row.
	trigQR, _ := eng.Query(ctx, `SELECT acct_id, old_bal, new_bal FROM audit_log ORDER BY seq`)
	if len(trigQR.Rows) != 3 || trigQR.Rows[0][2].Int64() != 1350 || trigQR.Rows[2][2].Int64() != 250 {
		t.Fatalf("unexpected trigger audit_log rows: %v", trigQR.Rows)
	}

	// 3. Test WITH CTE + subquery source on WITHOUT ROWID table!
	wRet, err := eng.Query(ctx, `
		WITH fx(region, mult_pct) AS (
			VALUES ('us', 110), ('eu', 125)
		)
		UPDATE cluster_prices AS cp
		SET cents = (cp.cents * fx.mult_pct) / 100
		FROM fx
		WHERE cp.region = fx.region AND cp.sku = 'A1'
		RETURNING cp.region, cp.sku, cp.cents;
	`)
	if err != nil {
		t.Fatalf("WITH ... UPDATE ... FROM on WITHOUT ROWID: %v", err)
	}
	if len(wRet.Rows) != 2 || wRet.Rows[0][2].Int64() != 1500 || wRet.Rows[1][2].Int64() != 1100 {
		t.Fatalf("unexpected WITHOUT ROWID UPDATE ... FROM RETURNING rows: %v", wRet.Rows)
	}

	// 4. Test SAVEPOINT rollback + CHECK constraint atomic rollback on UPDATE ... FROM.
	if _, err := eng.Exec(ctx, `
		SAVEPOINT sp_upd_from;
		UPDATE accounts SET balance = 99999 FROM (SELECT 4 AS target_id) s WHERE accounts.id = s.target_id;
		ROLLBACK TO sp_upd_from;
		RELEASE sp_upd_from;
	`); err != nil {
		t.Fatalf("SAVEPOINT around UPDATE ... FROM: %v", err)
	}
	// Attempt CHECK violation (balance < 0) in UPDATE ... FROM -> must fail and leave balances intact!
	if _, err := eng.Exec(ctx, `
		UPDATE accounts SET balance = balance - 10000 FROM deltas d WHERE accounts.id = d.acct_id;
	`); !errors.Is(err, ErrConstraint) {
		t.Fatalf("expected ErrConstraint on negative balance UPDATE ... FROM, got %v", err)
	}

	// 5. Verify Session captured ONLY the committed UPDATE ... FROM mutations (5 rows total: 3 in accounts + 2 in cluster_prices),
	// and replicate them via Patchset to an independent replica!
	ps, err := sess.Patchset()
	if err != nil {
		t.Fatalf("sess.Patchset: %v", err)
	}
	entries, err := InspectChangeset(ps)
	if err != nil {
		t.Fatalf("InspectChangeset: %v", err)
	}
	if len(entries) != 5 {
		t.Fatalf("expected 5 net UPDATE ... FROM entries in session (id=4 savepoint rolled back), got %d: %+v", len(entries), entries)
	}

	replica, err := OpenEngine(":memory:")
	if err != nil {
		t.Fatalf("OpenEngine replica: %v", err)
	}
	defer replica.Close()
	if _, err := replica.Exec(ctx, `
		CREATE TABLE accounts (
			id INTEGER PRIMARY KEY,
			tier TEXT NOT NULL,
			balance INTEGER NOT NULL CHECK (balance >= 0),
			updated_by TEXT NOT NULL DEFAULT 'init'
		);
		CREATE TABLE cluster_prices (
			region TEXT NOT NULL,
			sku TEXT NOT NULL,
			cents INTEGER NOT NULL,
			PRIMARY KEY (region, sku)
		) WITHOUT ROWID;
		INSERT INTO accounts VALUES
			(1, 'gold', 1000, 'seed'),
			(2, 'silver', 500, 'seed'),
			(3, 'bronze', 200, 'seed'),
			(4, 'gold', 800, 'seed');
		INSERT INTO cluster_prices VALUES
			('us', 'A1', 1000),
			('eu', 'A1', 1200),
			('us', 'B2', 500);
	`); err != nil {
		t.Fatalf("replica setup: %v", err)
	}
	if _, err := replica.ApplyChangeset(ctx, ps, nil); err != nil {
		t.Fatalf("replica.ApplyChangeset: %v", err)
	}

	origAcct, _ := eng.Query(ctx, `SELECT id, tier, balance, updated_by FROM accounts ORDER BY id`)
	repAcct, _ := replica.Query(ctx, `SELECT id, tier, balance, updated_by FROM accounts ORDER BY id`)
	if fmt.Sprint(origAcct.Rows) != fmt.Sprint(repAcct.Rows) {
		t.Fatalf("UPDATE ... FROM session replication mismatch:\ngot:  %v\nwant: %v", repAcct.Rows, origAcct.Rows)
	}

	runExternalSQLite3Integrity(t, dbPath)
}
