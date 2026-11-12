package sqlite

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestHeaderExactBinaryLayout(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "header_check.sqlite")

	eng, err := OpenEngine(dbPath)
	if err != nil {
		t.Fatalf("OpenEngine: %v", err)
	}
	ctx := context.Background()
	if _, err := eng.Exec(ctx, `PRAGMA user_version = 42`); err != nil {
		t.Fatalf("PRAGMA user_version: %v", err)
	}
	if _, err := eng.Exec(ctx, `CREATE TABLE t (id INTEGER PRIMARY KEY, name TEXT)`); err != nil {
		t.Fatalf("CREATE TABLE: %v", err)
	}
	if err := eng.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	raw, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if len(raw) != 2*DefaultPageSize {
		t.Fatalf("expected 2 pages (8192 bytes), got %d", len(raw))
	}

	// Verify exact byte offsets of the 100-byte SQLite3 database header on Page 1.
	if got := string(raw[0:16]); got != "SQLite format 3\x00" {
		t.Fatalf("magic mismatch: %q", got)
	}
	if ps := binary.BigEndian.Uint16(raw[16:18]); ps != 4096 {
		t.Fatalf("page size = %d, want 4096", ps)
	}
	if raw[18] != 1 || raw[19] != 1 {
		t.Fatalf("write/read version = %d/%d, want 1/1", raw[18], raw[19])
	}
	if raw[20] != 0 {
		t.Fatalf("reserved bytes = %d, want 0", raw[20])
	}
	if raw[21] != 64 || raw[22] != 32 || raw[23] != 32 {
		t.Fatalf("payload fractions = %d/%d/%d, want 64/32/32", raw[21], raw[22], raw[23])
	}
	changeCounter := binary.BigEndian.Uint32(raw[24:28])
	if changeCounter == 0 {
		t.Fatalf("expected non-zero file change counter")
	}
	if dbPages := binary.BigEndian.Uint32(raw[28:32]); dbPages != 2 {
		t.Fatalf("header page count = %d, want 2", dbPages)
	}
	if cookie := binary.BigEndian.Uint32(raw[40:44]); cookie < 1 {
		t.Fatalf("schema cookie = %d, want >= 1", cookie)
	}
	if fmtNum := binary.BigEndian.Uint32(raw[44:48]); fmtNum != 4 {
		t.Fatalf("schema format = %d, want 4", fmtNum)
	}
	if enc := binary.BigEndian.Uint32(raw[56:60]); enc != 1 {
		t.Fatalf("text encoding = %d, want 1 (UTF-8)", enc)
	}
	if uv := binary.BigEndian.Uint32(raw[60:64]); uv != 42 {
		t.Fatalf("user_version = %d, want 42", uv)
	}
	for i := 72; i < 92; i++ {
		if raw[i] != 0 {
			t.Fatalf("reserved expansion byte %d = 0x%02x, want 0", i, raw[i])
		}
	}
	if validFor := binary.BigEndian.Uint32(raw[92:96]); validFor != changeCounter {
		t.Fatalf("version-valid-for = %d, want %d", validFor, changeCounter)
	}
	if ver := binary.BigEndian.Uint32(raw[96:100]); ver != 3043002 {
		t.Fatalf("sqlite version = %d, want 3043002", ver)
	}
}

func TestVarintBoundaries(t *testing.T) {
	cases := []struct {
		val     uint64
		wantLen int
	}{
		{0, 1},
		{1, 1},
		{0x7f, 1},
		{0x80, 2},
		{0x3fff, 2},
		{0x4000, 3},
		{0x1fffff, 3},
		{0x200000, 4},
		{0x0fffffff, 4},
		{0x10000000, 5},
		{0x07ffffffff, 5},
		{0x0800000000, 6},
		{0x03ffffffffff, 6},
		{0x040000000000, 7},
		{0x01ffffffffffff, 7},
		{0x02000000000000, 8},
		{0x00ffffffffffffff, 8},
		{0x0100000000000000, 9},
		{uint64(math.MaxInt64), 9},
		{math.MaxUint64, 9},
		{uint64(^uint64(0)), 9}, // -1 as int64
	}

	var buf [9]byte
	for _, tc := range cases {
		n := PutVarint(buf[:], tc.val)
		if n != tc.wantLen {
			t.Fatalf("PutVarint(0x%x): len=%d, want %d", tc.val, n, tc.wantLen)
		}
		got, m := GetVarint(buf[:n])
		if m != n || got != tc.val {
			t.Fatalf("GetVarint(0x%x): got (0x%x, %d), want (0x%x, %d)", tc.val, got, m, tc.val, n)
		}
		// Truncated slice must return (0, 0)
		if _, mTrunc := GetVarint(buf[:n-1]); mTrunc != 0 {
			t.Fatalf("expected truncated varint to return 0 bytes read, got %d", mTrunc)
		}
	}
}

func TestSerialRecordAllTypes(t *testing.T) {
	inputs := []Value{
		NullValue(),                         // serial type 0
		IntValue(0),                         // serial type 8
		IntValue(1),                         // serial type 9
		IntValue(-1),                        // serial type 1 (int8)
		IntValue(127),                       // serial type 1 (int8)
		IntValue(-32000),                    // serial type 2 (int16)
		IntValue(500000),                    // serial type 3 (int24)
		IntValue(-500000),                   // serial type 3 (int24 negative)
		IntValue(1_000_000_000),             // serial type 4 (int32)
		IntValue(10_000_000_000_000),        // serial type 5 (int48)
		IntValue(-10_000_000_000_000),       // serial type 5 (int48 negative)
		IntValue(math.MaxInt64),             // serial type 6 (int64)
		IntValue(math.MinInt64),             // serial type 6 (int64 min)
		FloatValue(3.141592653589793),       // serial type 7 (float64)
		TextValue(""),                       // serial type 13
		TextValue("RawGo SQLite3 UTF-8 🚀"),  // serial type 13 + 2*N
		BlobValue([]byte{}),                 // serial type 12
		BlobValue([]byte{0x00, 0xff, 0x42}), // serial type 18
	}

	wantSerialTypes := []uint64{0, 8, 9, 1, 1, 2, 3, 3, 4, 5, 5, 6, 6, 7, 13}
	for i, wantST := range wantSerialTypes {
		if got := SerialTypeOf(inputs[i]); got != wantST {
			t.Fatalf("index %d (%v): SerialTypeOf = %d, want %d", i, inputs[i].Any(), got, wantST)
		}
	}

	enc := EncodeRecord(inputs)
	dec, err := DecodeRecord(enc)
	if err != nil {
		t.Fatalf("DecodeRecord: %v", err)
	}
	if len(dec) != len(inputs) {
		t.Fatalf("decoded %d values, want %d", len(dec), len(inputs))
	}
	for i := range inputs {
		if dec[i].Kind() != inputs[i].Kind() || CompareValues(dec[i], inputs[i]) != 0 {
			t.Fatalf("col %d mismatch: got %#v, want %#v", i, dec[i], inputs[i])
		}
	}
}

func TestMultiPageBTreeSplitOverflowAndFreelist(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "multipage.sqlite")

	eng, err := OpenEngine(dbPath)
	if err != nil {
		t.Fatalf("OpenEngine: %v", err)
	}
	defer eng.Close()
	ctx := context.Background()

	_, err = eng.Exec(ctx, `
		CREATE TABLE events (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			code TEXT NOT NULL UNIQUE,
			category TEXT NOT NULL,
			payload TEXT NOT NULL,
			amount REAL DEFAULT 0.0
		);
		CREATE INDEX idx_events_category ON events(category);
	`)
	if err != nil {
		t.Fatalf("schema setup: %v", err)
	}

	// Insert 1,250 rows inside a transaction to force multi-level Table Interior (0x05)
	// + Table Leaf (0x0d) and Index Interior (0x02) + Index Leaf (0x0a) splits.
	if _, err := eng.Exec(ctx, "BEGIN IMMEDIATE"); err != nil {
		t.Fatalf("BEGIN: %v", err)
	}
	padding := strings.Repeat("payload-segment-", 8) // 128 bytes
	for i := 1; i <= 1250; i++ {
		code := fmt.Sprintf("EVT-%05d", i)
		cat := fmt.Sprintf("cat-%02d", i%12)
		body := fmt.Sprintf("%s#%d", padding, i)
		if i == 500 {
			// 10 KB payload to exercise multi-page overflow chain!
			body = strings.Repeat("LARGE-OVERFLOW-", 700)
		}
		if _, err := eng.Exec(ctx,
			`INSERT INTO events (code, category, payload, amount) VALUES (?, ?, ?, ?)`,
			code, cat, body, float64(i)*1.5,
		); err != nil {
			t.Fatalf("insert %d: %v", i, err)
		}
	}
	if _, err := eng.Exec(ctx, "COMMIT"); err != nil {
		t.Fatalf("COMMIT: %v", err)
	}

	msgs, err := eng.IntegrityCheck()
	if err != nil || len(msgs) != 1 || msgs[0] != "ok" {
		t.Fatalf("IntegrityCheck after 1250 inserts: %v (err=%v)", msgs, err)
	}

	// Also exercise 3-way leaf split by inserting ~2800-byte rows with explicit middle rowids.
	if _, err := eng.Exec(ctx, `CREATE TABLE big_middle (id INTEGER PRIMARY KEY, body TEXT)`); err != nil {
		t.Fatalf("CREATE big_middle: %v", err)
	}
	s2750 := strings.Repeat("A", 2750)
	s1250 := strings.Repeat("B", 1250)
	s2800 := strings.Repeat("C", 2800)
	if _, err := eng.Exec(ctx, `INSERT INTO big_middle VALUES (10, ?), (30, ?)`, s2750, s1250); err != nil {
		t.Fatalf("seed big_middle: %v", err)
	}
	if _, err := eng.Exec(ctx, `INSERT INTO big_middle VALUES (20, ?)`, s2800); err != nil {
		t.Fatalf("middle split big_middle: %v", err)
	}

	// Delete 800 rows from events (exercising interior index divider hits & leaf collapse) and drop big_middle.
	res, err := eng.Exec(ctx, `DELETE FROM events WHERE id <= 800`)
	if err != nil {
		t.Fatalf("DELETE: %v", err)
	}
	if res.RowsAffected != 800 {
		t.Fatalf("deleted %d rows, want 800", res.RowsAffected)
	}
	if _, err := eng.Exec(ctx, `DROP TABLE big_middle`); err != nil {
		t.Fatalf("DROP TABLE: %v", err)
	}

	// Verify AUTOINCREMENT never reuses deleted max IDs and remaining 450 rows + overflow row 500? (500 was deleted, insert a new overflow row!)
	bigBlob := bytes.Repeat([]byte{0xde, 0xad, 0xbe, 0xef}, 2500) // 10KB blob
	insRes, err := eng.Exec(ctx, `INSERT INTO events (code, category, payload, amount) VALUES ('EVT-NEW', 'cat-99', ?, 99.5)`, string(bigBlob))
	if err != nil {
		t.Fatalf("post-delete insert: %v", err)
	}
	if insRes.LastInsertID != 1251 {
		t.Fatalf("AUTOINCREMENT LastInsertID = %d, want 1251", insRes.LastInsertID)
	}

	if err := eng.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	report, err := InspectFile(dbPath)
	if err != nil {
		t.Fatalf("InspectFile: %v", err)
	}
	if !report.IntegrityOK {
		t.Fatalf("InspectFile IntegrityOK=false: %v", report.IntegrityMessages)
	}
	if report.Pages.TableInteriorPages == 0 || report.Pages.TableLeafPages < 2 {
		t.Fatalf("expected multi-page table B-Tree with interior pages, got %+v", report.Pages)
	}
	if report.Pages.OverflowPages == 0 {
		t.Fatalf("expected overflow pages > 0, got %+v", report.Pages)
	}
}

func TestCrashSafeRollbackJournalRecovery(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "crash_test.sqlite")

	eng, err := OpenEngine(dbPath)
	if err != nil {
		t.Fatalf("OpenEngine: %v", err)
	}
	ctx := context.Background()

	_, err = eng.Exec(ctx, `
		CREATE TABLE accounts (id INTEGER PRIMARY KEY, owner TEXT NOT NULL, balance INTEGER NOT NULL);
		INSERT INTO accounts VALUES (1, 'Alice', 1000), (2, 'Bob', 500);
	`)
	if err != nil {
		t.Fatalf("seed accounts: %v", err)
	}

	// Inject a simulated crash during the next commit AFTER <file>-journal is synced
	// and AFTER partially corrupting/overwriting Page 1 & Page 2 on disk!
	eng.pager.crashAfterJournalSync = func(dbFile *os.File) error {
		corruptPage := bytes.Repeat([]byte{0xaa}, DefaultPageSize)
		if _, werr := dbFile.WriteAt(corruptPage, DefaultPageSize); werr != nil {
			return werr
		}
		// Extend file with an uncommitted garbage page 3 as if mid-split crash occurred.
		if _, werr := dbFile.WriteAt(corruptPage, 2*DefaultPageSize); werr != nil {
			return werr
		}
		_ = dbFile.Sync()
		return errors.New("simulated power loss mid-commit")
	}

	_, err = eng.Exec(ctx, `UPDATE accounts SET balance = 0 WHERE id = 1`)
	if err == nil {
		t.Fatalf("expected simulated crash error")
	}
	_ = eng.pager.close()

	// Confirm hot journal exists on disk before reopen.
	jPath := dbPath + "-journal"
	if _, statErr := os.Stat(jPath); statErr != nil {
		t.Fatalf("expected hot journal %s to exist after crash: %v", jPath, statErr)
	}

	// Reopen database: must automatically replay rollback journal, truncate file, and delete journal!
	recovered, err := OpenEngine(dbPath)
	if err != nil {
		t.Fatalf("OpenEngine recovery: %v", err)
	}
	defer recovered.Close()

	if _, statErr := os.Stat(jPath); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("expected journal to be removed after recovery, statErr=%v", statErr)
	}

	msgs, err := recovered.IntegrityCheck()
	if err != nil || len(msgs) != 1 || msgs[0] != "ok" {
		t.Fatalf("post-recovery IntegrityCheck failed: %v (%v)", msgs, err)
	}

	qr, err := recovered.Query(ctx, `SELECT owner, balance FROM accounts ORDER BY id ASC`)
	if err != nil {
		t.Fatalf("query recovered accounts: %v", err)
	}
	if len(qr.Rows) != 2 || qr.Rows[0][0].Text() != "Alice" || qr.Rows[0][1].Int64() != 1000 || qr.Rows[1][1].Int64() != 500 {
		t.Fatalf("unexpected recovered rows: %+v", qr.Rows)
	}
}

func TestSQLQueriesUpsertsJoinsAggregatesSavepointsAndPragmas(t *testing.T) {
	db, err := Open(":memory:")
	if err != nil {
		t.Fatalf("Open(:memory:): %v", err)
	}
	defer db.Close()
	ctx := context.Background()

	// Enable foreign keys pragma
	if _, err := db.ExecContext(ctx, `PRAGMA foreign_keys = ON`); err != nil {
		t.Fatalf("PRAGMA foreign_keys: %v", err)
	}
	var fkEnabled int
	if err := db.QueryRowContext(ctx, `PRAGMA foreign_keys`).Scan(&fkEnabled); err != nil || fkEnabled != 1 {
		t.Fatalf("PRAGMA foreign_keys = %d, err=%v", fkEnabled, err)
	}

	_, err = db.ExecContext(ctx, `
		CREATE TABLE departments (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			slug TEXT NOT NULL UNIQUE,
			title TEXT NOT NULL
		);
		CREATE TABLE employees (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			dept_id INTEGER REFERENCES departments(id) ON DELETE CASCADE,
			email TEXT NOT NULL UNIQUE,
			name TEXT NOT NULL,
			salary INTEGER NOT NULL DEFAULT 50000,
			bonus REAL,
			active BOOLEAN NOT NULL DEFAULT TRUE
		);
		CREATE INDEX idx_emp_dept ON employees(dept_id);
	`)
	if err != nil {
		t.Fatalf("DDL: %v", err)
	}

	// Verify PRAGMA table_info
	tRows, err := db.QueryContext(ctx, `PRAGMA table_info(employees)`)
	if err != nil {
		t.Fatalf("PRAGMA table_info: %v", err)
	}
	colCount := 0
	for tRows.Next() {
		var cid, notnull, pk int
		var name, ctype string
		var dflt sql.NullString
		if err := tRows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			t.Fatalf("scan table_info: %v", err)
		}
		colCount++
	}
	tRows.Close()
	if colCount != 7 {
		t.Fatalf("table_info returned %d cols, want 7", colCount)
	}

	// Insert with $1..$N placeholders & RETURNING
	var engDeptID int64
	err = db.QueryRowContext(ctx,
		`INSERT INTO departments (slug, title) VALUES ($1, $2) RETURNING id`,
		"eng", "Engineering",
	).Scan(&engDeptID)
	if err != nil || engDeptID != 1 {
		t.Fatalf("INSERT RETURNING dept 1: id=%d, err=%v", engDeptID, err)
	}
	_, err = db.ExecContext(ctx,
		`INSERT INTO departments (slug, title) VALUES ('sales', 'Sales'), ('legal', 'Legal')`,
	)
	if err != nil {
		t.Fatalf("seed depts: %v", err)
	}

	// Multi-row insert + ON CONFLICT DO NOTHING + ON CONFLICT DO UPDATE + RETURNING
	_, err = db.ExecContext(ctx, `
		INSERT INTO employees (dept_id, email, name, salary, bonus) VALUES
			(1, 'ada@rawgo.dev', 'Ada Lovelace', 180000, 25000.5),
			(1, 'grace@rawgo.dev', 'Grace Hopper', 175000, NULL),
			(2, 'alan@rawgo.dev', 'Alan Turing', 160000, 15000.0),
			(2, 'barbara@rawgo.dev', 'Barbara Liskov', 165000, 20000.0)
	`)
	if err != nil {
		t.Fatalf("seed employees: %v", err)
	}

	// Upsert DO NOTHING
	res, err := db.ExecContext(ctx,
		`INSERT INTO employees (dept_id, email, name, salary) VALUES (1, 'ada@rawgo.dev', 'Duplicate', 1) ON CONFLICT (email) DO NOTHING`,
	)
	if err != nil {
		t.Fatalf("ON CONFLICT DO NOTHING: %v", err)
	}
	if aff, _ := res.RowsAffected(); aff != 0 {
		t.Fatalf("DO NOTHING RowsAffected = %d, want 0", aff)
	}

	// Upsert DO UPDATE SET with excluded.salary + RETURNING
	var updatedSalary int64
	err = db.QueryRowContext(ctx, `
		INSERT INTO employees (dept_id, email, name, salary)
		VALUES (1, 'ada@rawgo.dev', 'Ada Lovelace', 195000)
		ON CONFLICT (email) DO UPDATE SET salary = excluded.salary
		RETURNING salary
	`).Scan(&updatedSalary)
	if err != nil || updatedSalary != 195000 {
		t.Fatalf("ON CONFLICT DO UPDATE salary=%d, err=%v", updatedSalary, err)
	}

	// LEFT JOIN + COALESCE + GROUP BY + HAVING + ORDER BY + aggregates
	rows, err := db.QueryContext(ctx, `
		SELECT
			UPPER(d.slug) AS dept_code,
			COUNT(e.id) AS headcount,
			COALESCE(SUM(e.salary), 0) AS total_payroll,
			COALESCE(AVG(e.salary), 0) AS avg_salary,
			MIN(e.name) AS first_emp,
			MAX(e.salary) AS top_salary
		FROM departments AS d
		LEFT JOIN employees AS e ON e.dept_id = d.id
		GROUP BY d.id, d.slug
		HAVING COUNT(e.id) >= 0
		ORDER BY total_payroll DESC, dept_code ASC
	`)
	if err != nil {
		t.Fatalf("LEFT JOIN aggregate query: %v", err)
	}
	defer rows.Close()

	type deptSummary struct {
		code      string
		headcount int64
		payroll   int64
		avg       float64
		firstEmp  sql.NullString
		topSalary sql.NullInt64
	}
	var summaries []deptSummary
	for rows.Next() {
		var s deptSummary
		if err := rows.Scan(&s.code, &s.headcount, &s.payroll, &s.avg, &s.firstEmp, &s.topSalary); err != nil {
			t.Fatalf("scan summary: %v", err)
		}
		summaries = append(summaries, s)
	}
	if len(summaries) != 3 {
		t.Fatalf("expected 3 department rows (including Legal with 0 employees), got %d", len(summaries))
	}
	if summaries[0].code != "ENG" || summaries[0].headcount != 2 || summaries[0].payroll != 370000 {
		t.Fatalf("unexpected ENG summary: %+v", summaries[0])
	}
	if summaries[2].code != "LEGAL" || summaries[2].headcount != 0 || summaries[2].payroll != 0 || summaries[2].firstEmp.Valid {
		t.Fatalf("unexpected LEGAL left-join summary: %+v", summaries[2])
	}

	// Expressions: LIKE, IN, BETWEEN, IS NULL, IS NOT NULL, ||, LENGTH, LOWER
	var matchedName string
	err = db.QueryRowContext(ctx, `
		SELECT LOWER(name) || ':' || LENGTH(name)
		FROM employees
		WHERE bonus IS NULL
		  AND salary BETWEEN 170000 AND 180000
		  AND email LIKE '%@RAWGO.DEV'
		  AND dept_id IN (1, 3)
	`).Scan(&matchedName)
	if err != nil || matchedName != "grace hopper:12" {
		t.Fatalf("expression filter got %q, err=%v", matchedName, err)
	}

	// Transactions + Nested Savepoints (SAVEPOINT, ROLLBACK TO, RELEASE) via sql.Tx
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("BeginTx: %v", err)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE employees SET salary = salary + 5000 WHERE dept_id = 1`); err != nil {
		t.Fatalf("tx update: %v", err)
	}
	if _, err := tx.ExecContext(ctx, `SAVEPOINT sp_bonus`); err != nil {
		t.Fatalf("SAVEPOINT: %v", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM departments WHERE slug = 'sales'`); err != nil {
		t.Fatalf("cascade delete inside savepoint: %v", err)
	}
	// Verify cascade removed sales employees inside savepoint
	var midCount int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM employees`).Scan(&midCount); err != nil || midCount != 2 {
		t.Fatalf("expected 2 employees after cascade delete in savepoint, got %d (err=%v)", midCount, err)
	}
	// Roll back to sp_bonus — Sales department AND cascaded employees must be restored!
	if _, err := tx.ExecContext(ctx, `ROLLBACK TO sp_bonus`); err != nil {
		t.Fatalf("ROLLBACK TO sp_bonus: %v", err)
	}
	if _, err := tx.ExecContext(ctx, `RELEASE sp_bonus`); err != nil {
		t.Fatalf("RELEASE sp_bonus: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("Commit: %v", err)
	}

	var finalCount int
	var adaSalary int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM employees`).Scan(&finalCount); err != nil || finalCount != 4 {
		t.Fatalf("expected all 4 employees restored after ROLLBACK TO savepoint, got %d (err=%v)", finalCount, err)
	}
	if err := db.QueryRowContext(ctx, `SELECT salary FROM employees WHERE email = 'ada@rawgo.dev'`).Scan(&adaSalary); err != nil || adaSalary != 200000 {
		t.Fatalf("expected Ada salary 200000 after commit, got %d (err=%v)", adaSalary, err)
	}
}

func TestConcurrencyAndContextCancellation(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "concurrent.sqlite")

	db, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer db.Close()
	ctx := context.Background()

	if _, err := db.ExecContext(ctx, `CREATE TABLE counters (id INTEGER PRIMARY KEY, hits INTEGER NOT NULL)`); err != nil {
		t.Fatalf("CREATE TABLE: %v", err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO counters VALUES (1, 0)`); err != nil {
		t.Fatalf("seed: %v", err)
	}

	// Concurrent writers + readers under -race
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 15; i++ {
				tx, err := db.BeginTx(ctx, nil)
				if err != nil {
					t.Errorf("BeginTx: %v", err)
					return
				}
				if _, err := tx.ExecContext(ctx, `UPDATE counters SET hits = hits + 1 WHERE id = 1`); err != nil {
					_ = tx.Rollback()
					t.Errorf("UPDATE: %v", err)
					return
				}
				if err := tx.Commit(); err != nil {
					t.Errorf("Commit: %v", err)
					return
				}
			}
		}()
	}
	wg.Wait()

	var totalHits int
	if err := db.QueryRowContext(ctx, `SELECT hits FROM counters WHERE id = 1`).Scan(&totalHits); err != nil || totalHits != 120 {
		t.Fatalf("concurrent hits = %d, want 120 (err=%v)", totalHits, err)
	}

	// Cancelled context must fail promptly with context.Canceled
	cancelCtx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := db.QueryContext(cancelCtx, `SELECT * FROM counters`); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
}

func TestLiveSystemSQLite3BidirectionalInterop(t *testing.T) {
	sqliteBin, err := exec.LookPath("sqlite3")
	if err != nil {
		t.Skip("skipping live binary interop test: /usr/bin/sqlite3 not in PATH")
	}

	dir := t.TempDir()
	ctx := context.Background()

	// =========================================================================
	// Part 1: RawGo primitives/sqlite writes multi-page DB -> /usr/bin/sqlite3
	// verifies PRAGMA integrity_check == "ok", reads, and mutates it!
	// =========================================================================
	rawgoFile := filepath.Join(dir, "rawgo_created.sqlite")
	eng, err := OpenEngine(rawgoFile)
	if err != nil {
		t.Fatalf("OpenEngine: %v", err)
	}

	_, err = eng.Exec(ctx, `
		PRAGMA user_version = 314;
		CREATE TABLE products (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			sku TEXT NOT NULL UNIQUE,
			name TEXT NOT NULL,
			price REAL NOT NULL,
			blob_sig BLOB
		);
		CREATE INDEX idx_products_name ON products(name);
	`)
	if err != nil {
		t.Fatalf("setup schema: %v", err)
	}

	if _, err := eng.Exec(ctx, "BEGIN IMMEDIATE"); err != nil {
		t.Fatalf("BEGIN: %v", err)
	}
	for i := 1; i <= 1100; i++ {
		sku := fmt.Sprintf("SKU-%05d", i)
		name := fmt.Sprintf("Product-%04d-%s", i, strings.Repeat("x", 48))
		sig := []byte{byte(i), byte(i >> 8), 0xca, 0xfe}
		if _, err := eng.Exec(ctx,
			`INSERT INTO products (sku, name, price, blob_sig) VALUES (?, ?, ?, ?)`,
			sku, name, float64(i)*2.25, sig,
		); err != nil {
			t.Fatalf("insert %d: %v", i, err)
		}
	}
	if _, err := eng.Exec(ctx, `DELETE FROM products WHERE id BETWEEN 201 AND 300`); err != nil {
		t.Fatalf("DELETE range: %v", err)
	}
	if _, err := eng.Exec(ctx, "COMMIT"); err != nil {
		t.Fatalf("COMMIT: %v", err)
	}
	if err := eng.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// Run /usr/bin/sqlite3 PRAGMA integrity_check + queries + mutations!
	outBytes, err := exec.Command(sqliteBin, rawgoFile,
		"PRAGMA integrity_check; PRAGMA user_version; SELECT COUNT(*), MIN(id), MAX(id) FROM products;",
	).CombinedOutput()
	if err != nil {
		t.Fatalf("sqlite3 CLI failed: %v\noutput: %s", err, string(outBytes))
	}
	lines := strings.Split(strings.TrimSpace(string(outBytes)), "\n")
	if len(lines) != 3 || lines[0] != "ok" || lines[1] != "314" || lines[2] != "1000|1|1100" {
		t.Fatalf("unexpected sqlite3 verification output: %q", string(outBytes))
	}

	// Mutate that same file using /usr/bin/sqlite3 CLI
	outMut, err := exec.Command(sqliteBin, rawgoFile, `
		INSERT INTO products (sku, name, price, blob_sig) VALUES ('SKU-CLI-1', 'AddedBySQLiteCLI', 999.75, X'01020304');
		UPDATE products SET price = 10.5 WHERE sku = 'SKU-00001';
		PRAGMA integrity_check;
	`).CombinedOutput()
	if err != nil || strings.TrimSpace(string(outMut)) != "ok" {
		t.Fatalf("sqlite3 CLI mutation failed: err=%v, out=%q", err, string(outMut))
	}

	// Reopen with RawGo primitives/sqlite, verify CLI changes, mutate again, and re-verify with /usr/bin/sqlite3!
	eng2, err := OpenEngine(rawgoFile)
	if err != nil {
		t.Fatalf("reopen with RawGo: %v", err)
	}
	qr, err := eng2.Query(ctx, `SELECT id, name, price, HEX(blob_sig) FROM products WHERE sku = 'SKU-CLI-1'`)
	if err != nil || len(qr.Rows) != 1 {
		t.Fatalf("query SKU-CLI-1 from RawGo: rows=%v, err=%v", qr, err)
	}
	if qr.Rows[0][0].Int64() != 1101 || qr.Rows[0][1].Text() != "AddedBySQLiteCLI" || qr.Rows[0][2].Float64() != 999.75 || qr.Rows[0][3].Text() != "01020304" {
		t.Fatalf("unexpected SKU-CLI-1 row: %+v", qr.Rows[0])
	}
	if _, err := eng2.Exec(ctx, `INSERT INTO products (sku, name, price) VALUES ('SKU-RAWGO-2', 'RoundTripOK', 42.0)`); err != nil {
		t.Fatalf("round-trip insert: %v", err)
	}
	if err := eng2.Close(); err != nil {
		t.Fatalf("Close eng2: %v", err)
	}

	outFinal, err := exec.Command(sqliteBin, rawgoFile, "PRAGMA integrity_check; SELECT COUNT(*) FROM products;").CombinedOutput()
	if err != nil || strings.TrimSpace(string(outFinal)) != "ok\n1002" {
		t.Fatalf("final sqlite3 CLI check failed: err=%v, out=%q", err, string(outFinal))
	}

	// =========================================================================
	// Part 2: /usr/bin/sqlite3 creates a fresh multi-page DB from scratch ->
	// RawGo primitives/sqlite reads, inspects, mutates, and preserves integrity!
	// =========================================================================
	cliFile := filepath.Join(dir, "cli_created.sqlite")
	var cliScript strings.Builder
	cliScript.WriteString("CREATE TABLE logs (id INTEGER PRIMARY KEY AUTOINCREMENT, tag TEXT UNIQUE, msg TEXT, level INT);\n")
	cliScript.WriteString("CREATE INDEX idx_logs_level ON logs(level);\n")
	cliScript.WriteString("BEGIN;\n")
	for i := 1; i <= 600; i++ {
		fmt.Fprintf(&cliScript, "INSERT INTO logs (tag, msg, level) VALUES ('T-%04d', 'entry-%s-%d', %d);\n",
			i, strings.Repeat("z", 50), i, i%5)
	}
	cliScript.WriteString("COMMIT;\n")

	cmd := exec.Command(sqliteBin, cliFile)
	cmd.Stdin = strings.NewReader(cliScript.String())
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("sqlite3 create DB failed: %v (%s)", err, string(out))
	}

	rep, err := InspectFile(cliFile)
	if err != nil {
		t.Fatalf("InspectFile on CLI DB: %v", err)
	}
	if !rep.IntegrityOK {
		t.Fatalf("InspectFile on CLI DB failed integrity: %v", rep.IntegrityMessages)
	}

	db, err := Open(cliFile)
	if err != nil {
		t.Fatalf("Open CLI DB: %v", err)
	}
	var lvlCount int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM logs WHERE level = 3`).Scan(&lvlCount); err != nil || lvlCount != 120 {
		t.Fatalf("query CLI DB via index: count=%d, err=%v", lvlCount, err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO logs (tag, msg, level) VALUES ('T-RAWGO', 'from-rawgo', 3)`); err != nil {
		t.Fatalf("insert into CLI DB: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close CLI DB: %v", err)
	}

	outCLI, err := exec.Command(sqliteBin, cliFile, "PRAGMA integrity_check; SELECT COUNT(*) FROM logs WHERE level = 3;").CombinedOutput()
	if err != nil || strings.TrimSpace(string(outCLI)) != "ok\n121" {
		t.Fatalf("post-RawGo mutation on CLI DB failed sqlite3 check: err=%v, out=%q", err, string(outCLI))
	}
}
