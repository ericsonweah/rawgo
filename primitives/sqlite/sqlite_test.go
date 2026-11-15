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

func TestWALBinaryFormatChecksumsAndJournalModeTransitions(t *testing.T) {
	if Version != "v0.12.0" {
		t.Fatalf("Version = %q, want %q", Version, "v0.12.0")
	}

	// 1. Test both little-endian (0x377f0682) and big-endian (0x377f0683) WAL header & chained frame checksums.
	for _, magic := range []uint32{WALMagicLE, WALMagicBE} {
		wh := WALHeader{
			Magic:         magic,
			FormatVersion: WALFormatVersion,
			PageSize:      DefaultPageSize,
			CheckpointSeq: 7,
			Salt1:         0x12345678,
			Salt2:         0x9abcdef0,
		}
		rawHdr, err := wh.MarshalBinary()
		if err != nil {
			t.Fatalf("MarshalBinary(0x%x): %v", magic, err)
		}
		parsedHdr, err := ParseWALHeader(rawHdr[:])
		if err != nil {
			t.Fatalf("ParseWALHeader(0x%x): %v", magic, err)
		}
		if parsedHdr != wh {
			t.Fatalf("header mismatch: got %+v, want %+v", parsedHdr, wh)
		}

		page1 := bytes.Repeat([]byte{0x41}, DefaultPageSize)
		page2 := bytes.Repeat([]byte{0x7a}, DefaultPageSize)

		frame1, s0, s1, err := EncodeWALFrame(parsedHdr, parsedHdr.Checksum0, parsedHdr.Checksum1, 1, 0, page1)
		if err != nil {
			t.Fatalf("EncodeWALFrame 1: %v", err)
		}
		frame2, _, _, err := EncodeWALFrame(parsedHdr, s0, s1, 2, 2, page2)
		if err != nil {
			t.Fatalf("EncodeWALFrame 2: %v", err)
		}

		fh1, decPg1, err := DecodeWALFrame(parsedHdr, parsedHdr.Checksum0, parsedHdr.Checksum1, frame1)
		if err != nil || fh1.PageNumber != 1 || fh1.DBSizeAfterCommit != 0 || !bytes.Equal(decPg1, page1) {
			t.Fatalf("DecodeWALFrame 1 failed: fh=%+v err=%v", fh1, err)
		}
		fh2, decPg2, err := DecodeWALFrame(parsedHdr, fh1.Checksum0, fh1.Checksum1, frame2)
		if err != nil || fh2.PageNumber != 2 || fh2.DBSizeAfterCommit != 2 || !bytes.Equal(decPg2, page2) {
			t.Fatalf("DecodeWALFrame 2 failed: fh=%+v err=%v", fh2, err)
		}

		// Corrupting payload byte or salt must fail with ErrCorruptWAL.
		corrupt := append([]byte(nil), frame2...)
		corrupt[WALFrameHeaderSize+100] ^= 0xff
		if _, _, err := DecodeWALFrame(parsedHdr, fh1.Checksum0, fh1.Checksum1, corrupt); !errors.Is(err, ErrCorruptWAL) {
			t.Fatalf("expected ErrCorruptWAL on payload flip, got %v", err)
		}
		badSalt := append([]byte(nil), frame2...)
		binary.BigEndian.PutUint32(badSalt[8:12], 0xdeadbeef)
		if _, _, err := DecodeWALFrame(parsedHdr, fh1.Checksum0, fh1.Checksum1, badSalt); !errors.Is(err, ErrCorruptWAL) {
			t.Fatalf("expected ErrCorruptWAL on salt mismatch, got %v", err)
		}
	}

	// 2. Test PRAGMA journal_mode transitions (DELETE -> WAL -> checkpoints -> DELETE) & InspectFile WAL reporting.
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "wal_modes.sqlite")
	walPath := dbPath + "-wal"

	eng, err := OpenEngine(dbPath)
	if err != nil {
		t.Fatalf("OpenEngine: %v", err)
	}
	defer eng.Close()
	ctx := context.Background()

	qr, err := eng.Query(ctx, `PRAGMA journal_mode`)
	if err != nil || qr.Rows[0][0].Text() != "delete" {
		t.Fatalf("initial journal_mode = %+v, err=%v", qr, err)
	}

	qr, err = eng.Query(ctx, `PRAGMA journal_mode = WAL`)
	if err != nil || qr.Rows[0][0].Text() != "wal" {
		t.Fatalf("switch to WAL failed: %+v, err=%v", qr, err)
	}
	hdr := eng.Header()
	if hdr.WriteVersion != 2 || hdr.ReadVersion != 2 {
		t.Fatalf("expected header WriteVersion=2 ReadVersion=2 in WAL mode, got %d/%d", hdr.WriteVersion, hdr.ReadVersion)
	}

	if _, err := eng.Exec(ctx, `
		CREATE TABLE sensor_readings (id INTEGER PRIMARY KEY AUTOINCREMENT, device TEXT NOT NULL, val REAL NOT NULL);
		INSERT INTO sensor_readings (device, val) VALUES ('dev-a', 12.5), ('dev-b', 19.75), ('dev-c', 42.0);
	`); err != nil {
		t.Fatalf("WAL writes: %v", err)
	}

	// InspectFile while frames live in <db>-wal prior to checkpoint.
	summary, err := InspectFile(dbPath)
	if err != nil {
		t.Fatalf("InspectFile on active WAL: %v", err)
	}
	if !summary.IntegrityOK || !summary.WALEnabled || summary.JournalMode != "wal" || summary.WALFrameCount == 0 {
		t.Fatalf("unexpected WAL summary: IntegrityOK=%v WALEnabled=%v Mode=%q Frames=%d",
			summary.IntegrityOK, summary.WALEnabled, summary.JournalMode, summary.WALFrameCount)
	}

	// PRAGMA wal_checkpoint(RESTART) flushes frames and increments CheckpointSeq.
	ckptQR, err := eng.Query(ctx, `PRAGMA wal_checkpoint(RESTART)`)
	if err != nil || len(ckptQR.Rows) != 1 {
		t.Fatalf("PRAGMA wal_checkpoint(RESTART): %v", err)
	}
	if ckptQR.Rows[0][0].Int64() != 0 || ckptQR.Rows[0][1].Int64() == 0 || ckptQR.Rows[0][1].Int64() != ckptQR.Rows[0][2].Int64() {
		t.Fatalf("unexpected RESTART checkpoint tuple: %+v", ckptQR.Rows[0])
	}

	// Insert another row and run PRAGMA wal_checkpoint(TRUNCATE) -> <db>-wal becomes 0 bytes.
	if _, err := eng.Exec(ctx, `INSERT INTO sensor_readings (device, val) VALUES ('dev-d', 88.25)`); err != nil {
		t.Fatalf("post-restart insert: %v", err)
	}
	truncQR, err := eng.Query(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`)
	if err != nil || truncQR.Rows[0][0].Int64() != 0 {
		t.Fatalf("PRAGMA wal_checkpoint(TRUNCATE): %+v, err=%v", truncQR, err)
	}
	if st, err := os.Stat(walPath); err != nil || st.Size() != 0 {
		t.Fatalf("expected 0-byte -wal after TRUNCATE checkpoint, stat=%v err=%v", st, err)
	}

	// Switch back to DELETE mode: checkpoints any remaining frames, removes <db>-wal, and restores versions 1/1.
	if _, err := eng.Exec(ctx, `INSERT INTO sensor_readings (device, val) VALUES ('dev-e', 100.0)`); err != nil {
		t.Fatalf("insert before DELETE switch: %v", err)
	}
	qr, err = eng.Query(ctx, `PRAGMA journal_mode = DELETE`)
	if err != nil || qr.Rows[0][0].Text() != "delete" {
		t.Fatalf("switch back to DELETE failed: %+v, err=%v", qr, err)
	}
	if _, statErr := os.Stat(walPath); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("expected <db>-wal to be removed on switch to DELETE, statErr=%v", statErr)
	}
	hdrAfter := eng.Header()
	if hdrAfter.WriteVersion != 1 || hdrAfter.ReadVersion != 1 {
		t.Fatalf("expected WriteVersion=1 ReadVersion=1 after DELETE switch, got %d/%d", hdrAfter.WriteVersion, hdrAfter.ReadVersion)
	}
	cntQR, err := eng.Query(ctx, `SELECT COUNT(*) FROM sensor_readings`)
	if err != nil || cntQR.Rows[0][0].Int64() != 5 {
		t.Fatalf("expected all 5 rows preserved after WAL->DELETE switch, got %+v (err=%v)", cntQR, err)
	}
}

func TestWALCrashRecoveryAndSystemSQLite3Interop(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "wal_crash.sqlite")
	ctx := context.Background()

	eng, err := OpenEngine(dbPath)
	if err != nil {
		t.Fatalf("OpenEngine: %v", err)
	}
	if _, err := eng.Exec(ctx, `
		PRAGMA journal_mode = WAL;
		CREATE TABLE kv (id INTEGER PRIMARY KEY, k TEXT NOT NULL UNIQUE, v TEXT NOT NULL);
	`); err != nil {
		t.Fatalf("setup WAL kv: %v", err)
	}

	// Commit 300 rows across multiple B-Tree pages in WAL mode (leaving frames uncheckpointed in <db>-wal).
	if _, err := eng.Exec(ctx, `BEGIN IMMEDIATE`); err != nil {
		t.Fatalf("BEGIN: %v", err)
	}
	pad := strings.Repeat("committed-wal-value-", 4)
	for i := 1; i <= 300; i++ {
		if _, err := eng.Exec(ctx, `INSERT INTO kv (id, k, v) VALUES (?, ?, ?)`, i, fmt.Sprintf("key-%04d", i), pad); err != nil {
			t.Fatalf("insert %d: %v", i, err)
		}
	}
	if _, err := eng.Exec(ctx, `COMMIT`); err != nil {
		t.Fatalf("COMMIT: %v", err)
	}

	// Simulate mid-commit crash AFTER writing intermediate uncommitted frames (DBSizeAfterCommit == 0)
	// AND appending torn/corrupted bytes to the tail of <db>-wal!
	eng.pager.crashAfterWALUncommittedWrite = func(walFile *os.File) error {
		st, err := walFile.Stat()
		if err != nil {
			return err
		}
		tornTail := bytes.Repeat([]byte{0xfe, 0xed, 0xfa, 0xce}, 137)
		if _, err := walFile.WriteAt(tornTail, st.Size()); err != nil {
			return err
		}
		_ = walFile.Sync()
		return errors.New("simulated crash before final WAL commit frame")
	}

	_, err = eng.Exec(ctx, `UPDATE kv SET v = 'CORRUPTED-UNCOMMITTED' WHERE id <= 200`)
	if err == nil {
		t.Fatalf("expected simulated WAL crash error")
	}
	eng.pager.crashAfterWALUncommittedWrite = nil
	_ = eng.Close()

	// Reopen with RawGo: must replay committed frames 1..N, ignore uncommitted frames & torn tail!
	recovered, err := OpenEngine(dbPath)
	if err != nil {
		t.Fatalf("OpenEngine after WAL crash: %v", err)
	}
	msgs, err := recovered.IntegrityCheck()
	if err != nil || len(msgs) != 1 || msgs[0] != "ok" {
		t.Fatalf("post-WAL-recovery IntegrityCheck: %v (err=%v)", msgs, err)
	}
	qr, err := recovered.Query(ctx, `SELECT COUNT(*), SUM(CASE WHEN v = 'CORRUPTED-UNCOMMITTED' THEN 1 ELSE 0 END) FROM kv`)
	if err != nil || qr.Rows[0][0].Int64() != 300 || qr.Rows[0][1].Int64() != 0 {
		t.Fatalf("unexpected rows after WAL crash recovery: %+v (err=%v)", qr, err)
	}
	_ = recovered.Close()

	// Bidirectional WAL interoperability with /usr/bin/sqlite3 when installed.
	if sqliteBin, lookErr := exec.LookPath("sqlite3"); lookErr == nil {
		// 1. /usr/bin/sqlite3 reads RawGo's uncheckpointed <db>-wal (including ignoring uncommitted tail),
		// verifies PRAGMA integrity_check == "ok", and mutates the WAL database!
		out, err := exec.Command(sqliteBin, dbPath,
			"PRAGMA integrity_check; SELECT COUNT(*) FROM kv; INSERT INTO kv (id, k, v) VALUES (301, 'from-cli-wal', 'ok');",
		).CombinedOutput()
		if err != nil {
			t.Fatalf("sqlite3 reading RawGo WAL failed: %v\noutput: %s", err, string(out))
		}
		if got := strings.TrimSpace(string(out)); got != "ok\n300" {
			t.Fatalf("sqlite3 WAL check = %q, want %q", got, "ok\n300")
		}

		// 2. Reopen in RawGo after /usr/bin/sqlite3 WAL mutation and verify row 301 & IntegrityCheck.
		reopened, err := OpenEngine(dbPath)
		if err != nil {
			t.Fatalf("reopen after sqlite3 WAL write: %v", err)
		}
		defer reopened.Close()
		qr2, err := reopened.Query(ctx, `SELECT k, v FROM kv WHERE id = 301`)
		if err != nil || len(qr2.Rows) != 1 || qr2.Rows[0][0].Text() != "from-cli-wal" {
			t.Fatalf("expected row 301 from sqlite3 WAL write, got %+v (err=%v)", qr2, err)
		}
		if _, err := reopened.Query(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
			t.Fatalf("wal_checkpoint(TRUNCATE): %v", err)
		}
		outPostCkpt, err := exec.Command(sqliteBin, dbPath, "PRAGMA integrity_check; SELECT COUNT(*) FROM kv;").CombinedOutput()
		if err != nil || strings.TrimSpace(string(outPostCkpt)) != "ok\n301" {
			t.Fatalf("post-checkpoint sqlite3 check failed: err=%v out=%q", err, string(outPostCkpt))
		}
	}
}

func TestWALConcurrentSnapshotReadersDuringMultiPageWrites(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "wal_concurrent_snapshots.sqlite")
	ctx := context.Background()

	db, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer db.Close()
	db.SetMaxOpenConns(16)

	if _, err := db.ExecContext(ctx, `
		PRAGMA journal_mode = WAL;
		CREATE TABLE accounts (id INTEGER PRIMARY KEY, balance INTEGER NOT NULL, pad TEXT NOT NULL);
		CREATE TABLE transfers (id INTEGER PRIMARY KEY AUTOINCREMENT, from_id INT, to_id INT, amount INT, note TEXT);
	`); err != nil {
		t.Fatalf("setup schema: %v", err)
	}

	const numAccounts = 160
	const initBalance = 1000
	const wantTotal = numAccounts * initBalance

	seedTx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("BeginTx seed: %v", err)
	}
	acctPad := strings.Repeat("acct-page-filler-", 10)
	for i := 1; i <= numAccounts; i++ {
		if _, err := seedTx.ExecContext(ctx, `INSERT INTO accounts VALUES (?, ?, ?)`, i, initBalance, acctPad); err != nil {
			t.Fatalf("seed account %d: %v", i, err)
		}
	}
	if err := seedTx.Commit(); err != nil {
		t.Fatalf("Commit seed: %v", err)
	}

	// Deterministic non-blocking proof: start an active write tx that debits account 1 (-250) and spills
	// uncommitted WAL frames, then require a concurrent reader + ReadOnly Tx to complete BEFORE the writer credits account 160 (+250)!
	wtx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("BeginTx writer barrier: %v", err)
	}
	if _, err := wtx.ExecContext(ctx, `UPDATE accounts SET balance = balance - 250 WHERE id = 1`); err != nil {
		t.Fatalf("debit account 1: %v", err)
	}
	if _, err := wtx.ExecContext(ctx, `INSERT INTO transfers (from_id, to_id, amount, note) VALUES (1, 160, 250, ?)`, strings.Repeat("uncommitted-", 80)); err != nil {
		t.Fatalf("insert uncommitted transfer: %v", err)
	}

	// Reader MUST NOT block on wtx AND MUST observe committed invariant wantTotal (not wantTotal - 250)!
	rtx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatalf("BeginTx ReadOnly while writer active: %v", err)
	}
	var snapSum int64
	if err := rtx.QueryRowContext(ctx, `SELECT SUM(balance) FROM accounts`).Scan(&snapSum); err != nil || snapSum != wantTotal {
		t.Fatalf("pinned ReadOnly tx saw sum=%d (want %d), err=%v", snapSum, wantTotal, err)
	}

	// Complete and commit writer transaction while rtx STILL pins the older snapshot!
	if _, err := wtx.ExecContext(ctx, `UPDATE accounts SET balance = balance + 250 WHERE id = 160`); err != nil {
		t.Fatalf("credit account 160: %v", err)
	}
	if err := wtx.Commit(); err != nil {
		t.Fatalf("commit writer tx: %v", err)
	}

	// Pinned rtx must still see account 1 at 1000 (snapshot repeatability after writer commit!), whereas a fresh query sees 750!
	var pinnedAcct1, freshAcct1 int64
	if err := rtx.QueryRowContext(ctx, `SELECT balance FROM accounts WHERE id = 1`).Scan(&pinnedAcct1); err != nil || pinnedAcct1 != 1000 {
		t.Fatalf("pinned ReadOnly snapshot lost isolation: acct1=%d (want 1000), err=%v", pinnedAcct1, err)
	}
	if err := rtx.Commit(); err != nil {
		t.Fatalf("rtx.Commit: %v", err)
	}
	if err := db.QueryRowContext(ctx, `SELECT balance FROM accounts WHERE id = 1`).Scan(&freshAcct1); err != nil || freshAcct1 != 750 {
		t.Fatalf("fresh query after commit: acct1=%d (want 750), err=%v", freshAcct1, err)
	}

	// Now stress-test under -race: 1 multi-page writer + 8 concurrent snapshot readers!
	stopReaders := make(chan struct{})
	var readerWG sync.WaitGroup
	for r := 0; r < 8; r++ {
		readerWG.Add(1)
		go func(readerID int) {
			defer readerWG.Done()
			for {
				select {
				case <-stopReaders:
					return
				default:
				}
				if readerID%2 == 0 {
					var total, cnt int64
					if err := db.QueryRowContext(ctx, `SELECT SUM(balance), COUNT(*) FROM accounts`).Scan(&total, &cnt); err != nil {
						t.Errorf("reader %d QueryRow: %v", readerID, err)
						return
					}
					if total != wantTotal || cnt != numAccounts {
						t.Errorf("reader %d observed torn state: sum=%d count=%d", readerID, total, cnt)
						return
					}
				} else {
					roTx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
					if err != nil {
						t.Errorf("reader %d BeginTx(ReadOnly): %v", readerID, err)
						return
					}
					var s1, s2 int64
					err1 := roTx.QueryRowContext(ctx, `SELECT SUM(balance) FROM accounts`).Scan(&s1)
					err2 := roTx.QueryRowContext(ctx, `SELECT COUNT(*) FROM transfers`).Scan(&s2)
					var s1Repeat int64
					err3 := roTx.QueryRowContext(ctx, `SELECT COUNT(*) FROM transfers`).Scan(&s1Repeat)
					_ = roTx.Commit()
					if err1 != nil || err2 != nil || err3 != nil {
						t.Errorf("reader %d roTx err: %v / %v / %v", readerID, err1, err2, err3)
						return
					}
					if s1 != wantTotal || s2 != s1Repeat {
						t.Errorf("reader %d snapshot inconsistency: sum=%d transfers=%d->%d", readerID, s1, s2, s1Repeat)
						return
					}
				}
			}
		}(r)
	}

	noteFill := strings.Repeat("multi-page-wal-tx-", 12)
	for step := 1; step <= 25; step++ {
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			close(stopReaders)
			readerWG.Wait()
			t.Fatalf("writer step %d BeginTx: %v", step, err)
		}
		fromID := (step % (numAccounts / 2)) + 1
		toID := numAccounts - fromID + 1
		if _, err := tx.ExecContext(ctx, `UPDATE accounts SET balance = balance - 10 WHERE id = ?`, fromID); err != nil {
			_ = tx.Rollback()
			close(stopReaders)
			readerWG.Wait()
			t.Fatalf("writer debit %d: %v", step, err)
		}
		for j := 0; j < 4; j++ {
			if _, err := tx.ExecContext(ctx, `INSERT INTO transfers (from_id, to_id, amount, note) VALUES (?, ?, 10, ?)`, fromID, toID, noteFill); err != nil {
				_ = tx.Rollback()
				close(stopReaders)
				readerWG.Wait()
				t.Fatalf("writer transfer log %d: %v", step, err)
			}
		}
		if _, err := tx.ExecContext(ctx, `UPDATE accounts SET balance = balance + 10 WHERE id = ?`, toID); err != nil {
			_ = tx.Rollback()
			close(stopReaders)
			readerWG.Wait()
			t.Fatalf("writer credit %d: %v", step, err)
		}
		if err := tx.Commit(); err != nil {
			close(stopReaders)
			readerWG.Wait()
			t.Fatalf("writer commit %d: %v", step, err)
		}
	}

	close(stopReaders)
	readerWG.Wait()
}

func TestCTEsRecursiveAndWindowFunctions(t *testing.T) {
	db, err := Open(":memory:")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer db.Close()
	ctx := context.Background()

	_, err = db.ExecContext(ctx, `
		CREATE TABLE employees (
			id INTEGER PRIMARY KEY,
			name TEXT NOT NULL,
			manager_id INTEGER,
			dept TEXT NOT NULL,
			salary INTEGER NOT NULL
		);
		INSERT INTO employees VALUES
			(1, 'CEO', NULL, 'Exec', 300),
			(2, 'VP_Eng', 1, 'Eng', 240),
			(3, 'VP_Sales', 1, 'Sales', 220),
			(4, 'Staff_A', 2, 'Eng', 200),
			(5, 'Staff_B', 2, 'Eng', 200),
			(6, 'Senior_C', 4, 'Eng', 160),
			(7, 'AE_1', 3, 'Sales', 150),
			(8, 'AE_2', 3, 'Sales', 120);

		CREATE TABLE dept_Rollup (dept TEXT PRIMARY KEY, total_comp INTEGER NOT NULL);
	`)
	if err != nil {
		t.Fatalf("seed org: %v", err)
	}

	// 1. Multi-CTE WITH + INSERT INTO ... WITH ... SELECT ... + CTE subquery
	if _, err := db.ExecContext(ctx, `
		INSERT INTO dept_Rollup (dept, total_comp)
		WITH
			active_emps AS (SELECT dept, salary FROM employees WHERE salary >= 120),
			agg(d, s) AS (SELECT dept, SUM(salary) FROM active_emps GROUP BY dept)
		SELECT d, s FROM agg ORDER BY d;
	`); err != nil {
		t.Fatalf("INSERT WITH multi-CTE: %v", err)
	}
	var engTotal int64
	err = db.QueryRowContext(ctx, `
		SELECT (WITH top_dept AS (SELECT total_comp FROM dept_Rollup WHERE dept = 'Eng') SELECT total_comp FROM top_dept)
	`).Scan(&engTotal)
	if err != nil || engTotal != 800 {
		t.Fatalf("CTE scalar subquery got %d, want 800 (err=%v)", engTotal, err)
	}

	// 2. WITH RECURSIVE hierarchy traversal (UNION ALL)
	rows, err := db.QueryContext(ctx, `
		WITH RECURSIVE org_tree(id, name, lvl, path) AS (
			SELECT id, name, 0, name FROM employees WHERE manager_id IS NULL
			UNION ALL
			SELECT e.id, e.name, o.lvl + 1, o.path || '->' || e.name
			FROM employees AS e
			JOIN org_tree AS o ON e.manager_id = o.id
		)
		SELECT name, lvl, path FROM org_tree ORDER BY lvl DESC, name ASC LIMIT 1;
	`)
	if err != nil {
		t.Fatalf("WITH RECURSIVE org_tree: %v", err)
	}
	var deepestName, deepestPath string
	var deepestLvl int
	if !rows.Next() {
		t.Fatalf("expected row from org_tree")
	}
	if err := rows.Scan(&deepestName, &deepestLvl, &deepestPath); err != nil {
		t.Fatalf("scan org_tree: %v", err)
	}
	rows.Close()
	if deepestName != "Senior_C" || deepestLvl != 3 || deepestPath != "CEO->VP_Eng->Staff_A->Senior_C" {
		t.Fatalf("unexpected deepest node: name=%q lvl=%d path=%q", deepestName, deepestLvl, deepestPath)
	}

	// 3. WITH RECURSIVE cyclic graph: UNION deduplicates and terminates cleanly; UNION ALL hits deterministic recursion cap!
	if _, err := db.ExecContext(ctx, `
		CREATE TABLE edges (src INT, dst INT);
		INSERT INTO edges VALUES (1, 2), (2, 3), (3, 1);
	`); err != nil {
		t.Fatalf("seed cyclic edges: %v", err)
	}
	var reachCount int
	err = db.QueryRowContext(ctx, `
		WITH RECURSIVE reach(n) AS (
			SELECT 1
			UNION
			SELECT e.dst FROM edges e JOIN reach r ON e.src = r.n
		)
		SELECT COUNT(*) FROM reach;
	`).Scan(&reachCount)
	if err != nil || reachCount != 3 {
		t.Fatalf("cyclic UNION reachCount=%d (want 3), err=%v", reachCount, err)
	}

	var dummy int
	err = db.QueryRowContext(ctx, `
		WITH RECURSIVE inf(n) AS (
			SELECT 1
			UNION ALL
			SELECT n + 1 FROM inf
		)
		SELECT COUNT(*) FROM inf;
	`).Scan(&dummy)
	if err == nil || !strings.Contains(err.Error(), "exceeded maximum recursion depth") {
		t.Fatalf("expected deterministic recursion cap error on unbounded cycle, got %v", err)
	}

	// 4. Window Functions: ROW_NUMBER, RANK, DENSE_RANK, NTILE, LAG, LEAD, FIRST_VALUE, LAST_VALUE,
	// and windowed SUM/COUNT/AVG/MIN/MAX with PARTITION BY, ORDER BY, and ROWS/RANGE frame bounds!
	wRows, err := db.QueryContext(ctx, `
		SELECT
			name,
			salary,
			ROW_NUMBER() OVER (PARTITION BY dept ORDER BY salary DESC, name ASC) AS rn,
			RANK() OVER (PARTITION BY dept ORDER BY salary DESC) AS rnk,
			DENSE_RANK() OVER (PARTITION BY dept ORDER BY salary DESC) AS drnk,
			NTILE(2) OVER (PARTITION BY dept ORDER BY salary DESC, name ASC) AS bucket,
			LAG(salary, 1, -1) OVER (PARTITION BY dept ORDER BY salary DESC, name ASC) AS prev_sal,
			LEAD(salary, 1, -1) OVER (PARTITION BY dept ORDER BY salary DESC, name ASC) AS next_sal,
			FIRST_VALUE(name) OVER (PARTITION BY dept ORDER BY salary DESC, name ASC) AS top_earner,
			LAST_VALUE(name) OVER (PARTITION BY dept ORDER BY salary DESC, name ASC ROWS BETWEEN UNBOUNDED PRECEDING AND UNBOUNDED FOLLOWING) AS lowest_earner,
			SUM(salary) OVER (PARTITION BY dept ORDER BY salary DESC, name ASC ROWS BETWEEN UNBOUNDED PRECEDING AND CURRENT ROW) AS running_sum,
			COUNT(*) OVER (PARTITION BY dept ORDER BY salary DESC, name ASC ROWS BETWEEN 1 PRECEDING AND 1 FOLLOWING) AS sliding_cnt,
			AVG(salary) OVER (PARTITION BY dept) AS dept_avg,
			MIN(salary) OVER (PARTITION BY dept) AS dept_min,
			MAX(salary) OVER (PARTITION BY dept) AS dept_max
		FROM employees
		WHERE dept = 'Eng'
		ORDER BY rn ASC;
	`)
	if err != nil {
		t.Fatalf("window query failed: %v", err)
	}
	defer wRows.Close()

	type winResult struct {
		name         string
		salary       int64
		rn           int64
		rnk          int64
		drnk         int64
		bucket       int64
		prevSal      int64
		nextSal      int64
		topEarner    string
		lowestEarner string
		runningSum   int64
		slidingCnt   int64
		deptAvg      float64
		deptMin      int64
		deptMax      int64
	}
	var got []winResult
	for wRows.Next() {
		var r winResult
		if err := wRows.Scan(
			&r.name, &r.salary, &r.rn, &r.rnk, &r.drnk, &r.bucket,
			&r.prevSal, &r.nextSal, &r.topEarner, &r.lowestEarner,
			&r.runningSum, &r.slidingCnt, &r.deptAvg, &r.deptMin, &r.deptMax,
		); err != nil {
			t.Fatalf("scan window row: %v", err)
		}
		got = append(got, r)
	}
	if len(got) != 4 {
		t.Fatalf("expected 4 Eng window rows, got %d", len(got))
	}
	// Row 0: VP_Eng (240), Row 1: Staff_A (200, tie), Row 2: Staff_B (200, tie), Row 3: Senior_C (160, RANK=4, DENSE_RANK=3)
	if got[0].name != "VP_Eng" || got[0].rn != 1 || got[0].rnk != 1 || got[0].drnk != 1 || got[0].prevSal != -1 || got[0].nextSal != 200 || got[0].runningSum != 240 || got[0].slidingCnt != 2 {
		t.Fatalf("unexpected window row 0: %+v", got[0])
	}
	if got[1].name != "Staff_A" || got[1].rn != 2 || got[1].rnk != 2 || got[1].drnk != 2 || got[1].bucket != 1 || got[1].runningSum != 440 || got[1].slidingCnt != 3 {
		t.Fatalf("unexpected window row 1: %+v", got[1])
	}
	if got[2].name != "Staff_B" || got[2].rn != 3 || got[2].rnk != 2 || got[2].drnk != 2 || got[2].bucket != 2 || got[2].runningSum != 640 || got[2].slidingCnt != 3 {
		t.Fatalf("unexpected window row 2: %+v", got[2])
	}
	if got[3].name != "Senior_C" || got[3].rn != 4 || got[3].rnk != 4 || got[3].drnk != 3 || got[3].nextSal != -1 ||
		got[3].topEarner != "VP_Eng" || got[3].lowestEarner != "Senior_C" || got[3].runningSum != 800 || got[3].slidingCnt != 2 ||
		got[3].deptAvg != 200.0 || got[3].deptMin != 160 || got[3].deptMax != 240 {
		t.Fatalf("unexpected window row 3: %+v", got[3])
	}
}

func TestAlterTableOperationsAndSystemSQLite3Integrity(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "alter_table.sqlite")
	ctx := context.Background()

	db, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	_, err = db.ExecContext(ctx, `
		PRAGMA foreign_keys = ON;
		CREATE TABLE teams (id INTEGER PRIMARY KEY AUTOINCREMENT, code TEXT NOT NULL UNIQUE);
		CREATE TABLE members (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			team_id INTEGER NOT NULL REFERENCES teams(id) ON DELETE CASCADE,
			handle TEXT NOT NULL,
			legacy_note TEXT DEFAULT 'old'
		);
		CREATE INDEX idx_members_handle ON members(handle);
		INSERT INTO teams (code) VALUES ('core'), ('infra');
		INSERT INTO members (team_id, handle, legacy_note) VALUES (1, 'alice', 'n1'), (2, 'bob', 'n2');
	`)
	if err != nil {
		t.Fatalf("seed alter schema: %v", err)
	}

	// 1. ADD COLUMN: populate defaults on existing rows; reject PRIMARY KEY, UNIQUE, and NOT NULL without default.
	if _, err := db.ExecContext(ctx, `ALTER TABLE members ADD COLUMN role TEXT NOT NULL DEFAULT 'engineer'`); err != nil {
		t.Fatalf("ADD COLUMN role: %v", err)
	}
	if _, err := db.ExecContext(ctx, `ALTER TABLE members ADD extra_pk INT PRIMARY KEY`); err == nil {
		t.Fatalf("expected error on ADD COLUMN ... PRIMARY KEY")
	}
	if _, err := db.ExecContext(ctx, `ALTER TABLE members ADD extra_uniq TEXT UNIQUE`); err == nil {
		t.Fatalf("expected error on ADD COLUMN ... UNIQUE")
	}
	if _, err := db.ExecContext(ctx, `ALTER TABLE members ADD bad_nn TEXT NOT NULL`); err == nil {
		t.Fatalf("expected error on ADD COLUMN NOT NULL without default")
	}

	var aliceRole string
	if err := db.QueryRowContext(ctx, `SELECT role FROM members WHERE handle = 'alice'`).Scan(&aliceRole); err != nil || aliceRole != "engineer" {
		t.Fatalf("expected default 'engineer' on existing row, got %q (err=%v)", aliceRole, err)
	}

	// 2. RENAME COLUMN: updates table schema, index refs, and FK refs.
	if _, err := db.ExecContext(ctx, `ALTER TABLE members RENAME COLUMN handle TO username`); err != nil {
		t.Fatalf("RENAME COLUMN handle -> username: %v", err)
	}
	if _, err := db.ExecContext(ctx, `ALTER TABLE teams RENAME COLUMN id TO team_pk`); err != nil {
		t.Fatalf("RENAME parent PK id -> team_pk: %v", err)
	}

	// 3. DROP COLUMN: rejects dropping PK, indexed column, or FK column; succeeds on legacy_note and rewrites rows!
	if _, err := db.ExecContext(ctx, `ALTER TABLE members DROP COLUMN id`); err == nil {
		t.Fatalf("expected error dropping PRIMARY KEY column")
	}
	if _, err := db.ExecContext(ctx, `ALTER TABLE members DROP COLUMN username`); err == nil {
		t.Fatalf("expected error dropping indexed column")
	}
	if _, err := db.ExecContext(ctx, `ALTER TABLE members DROP COLUMN team_id`); err == nil {
		t.Fatalf("expected error dropping FK column")
	}
	if _, err := db.ExecContext(ctx, `ALTER TABLE members DROP COLUMN legacy_note`); err != nil {
		t.Fatalf("DROP COLUMN legacy_note: %v", err)
	}

	// 4. RENAME TO: renames table, updates index tbl_name & SQL, sqlite_sequence, and child FK table refs!
	if _, err := db.ExecContext(ctx, `ALTER TABLE teams RENAME TO squads`); err != nil {
		t.Fatalf("RENAME teams -> squads: %v", err)
	}
	if _, err := db.ExecContext(ctx, `ALTER TABLE members RENAME TO squad_members`); err != nil {
		t.Fatalf("RENAME members -> squad_members: %v", err)
	}

	// Verify FK ON DELETE CASCADE still works after RENAME TABLE + RENAME COLUMN + DROP COLUMN!
	if _, err := db.ExecContext(ctx, `DELETE FROM squads WHERE code = 'infra'`); err != nil {
		t.Fatalf("DELETE squad infra: %v", err)
	}
	var remaining int
	var uname, urole string
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM squad_members`).Scan(&remaining); err != nil || remaining != 1 {
		t.Fatalf("expected 1 remaining squad_member after cascade, got %d (err=%v)", remaining, err)
	}
	if err := db.QueryRowContext(ctx, `SELECT username, role FROM squad_members WHERE username = 'alice'`).Scan(&uname, &urole); err != nil || uname != "alice" || urole != "engineer" {
		t.Fatalf("post-alter indexed lookup failed: uname=%q role=%q err=%v", uname, urole, err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	rep, err := InspectFile(dbPath)
	if err != nil || !rep.IntegrityOK {
		t.Fatalf("InspectFile after ALTER TABLE failed: rep=%+v err=%v", rep, err)
	}

	if sqliteBin, err := exec.LookPath("sqlite3"); err == nil {
		out, err := exec.Command(sqliteBin, dbPath, "PRAGMA integrity_check; SELECT username, role FROM squad_members;").CombinedOutput()
		if err != nil {
			t.Fatalf("sqlite3 CLI integrity_check after ALTER TABLE failed: %v (%s)", err, string(out))
		}
		if got := strings.TrimSpace(string(out)); got != "ok\nalice|engineer" {
			t.Fatalf("sqlite3 post-ALTER output = %q, want %q", got, "ok\nalice|engineer")
		}
	}
}

func TestEnforcedForeignKeysAndForeignKeyCheck(t *testing.T) {
	db, err := Open(":memory:")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer db.Close()
	ctx := context.Background()

	// 1. Default PRAGMA foreign_keys MUST be 0 (OFF) per SQLite standard.
	var fkDefault int
	if err := db.QueryRowContext(ctx, `PRAGMA foreign_keys`).Scan(&fkDefault); err != nil || fkDefault != 0 {
		t.Fatalf("default PRAGMA foreign_keys = %d (want 0), err=%v", fkDefault, err)
	}

	_, err = db.ExecContext(ctx, `
		CREATE TABLE parents (
			id INTEGER PRIMARY KEY,
			code TEXT NOT NULL UNIQUE
		);
		CREATE TABLE comp_parents (
			region TEXT NOT NULL,
			tier INT NOT NULL,
			PRIMARY KEY (region, tier)
		);
		CREATE TABLE children (
			id INTEGER PRIMARY KEY,
			p_restrict INT REFERENCES parents ON DELETE RESTRICT ON UPDATE RESTRICT,
			p_cascade INT REFERENCES parents(id) ON DELETE CASCADE ON UPDATE CASCADE DEFERRABLE INITIALLY DEFERRED,
			p_setnull INT REFERENCES parents(id) ON DELETE SET NULL ON UPDATE SET NULL,
			p_setdef INT DEFAULT 1 REFERENCES parents(id) ON DELETE SET DEFAULT ON UPDATE SET DEFAULT,
			c_region TEXT,
			c_tier INT,
			FOREIGN KEY (c_region, c_tier) REFERENCES comp_parents(region, tier) ON DELETE NO ACTION
		);
		INSERT INTO parents VALUES (1, 'P1'), (2, 'P2'), (3, 'P3'), (4, 'P4');
		INSERT INTO comp_parents VALUES ('us', 1), ('eu', 2);
	`)
	if err != nil {
		t.Fatalf("DDL foreign key schema: %v", err)
	}

	// While foreign_keys = OFF, insert an orphan row and verify PRAGMA foreign_key_check catches it!
	if _, err := db.ExecContext(ctx, `INSERT INTO children (id, p_restrict) VALUES (99, 999)`); err != nil {
		t.Fatalf("insert orphan while FK=OFF: %v", err)
	}
	fkRows, err := db.QueryContext(ctx, `PRAGMA foreign_key_check(children)`)
	if err != nil {
		t.Fatalf("PRAGMA foreign_key_check: %v", err)
	}
	var violTable, violParent string
	var violRowID, violFKID int64
	if !fkRows.Next() {
		t.Fatalf("expected violation row from PRAGMA foreign_key_check")
	}
	if err := fkRows.Scan(&violTable, &violRowID, &violParent, &violFKID); err != nil {
		t.Fatalf("scan foreign_key_check: %v", err)
	}
	fkRows.Close()
	if violTable != "children" || violRowID != 99 || violParent != "parents" || violFKID != 0 {
		t.Fatalf("unexpected foreign_key_check row: table=%q rowid=%d parent=%q fkid=%d", violTable, violRowID, violParent, violFKID)
	}
	if _, err := db.ExecContext(ctx, `DELETE FROM children WHERE id = 99`); err != nil {
		t.Fatalf("cleanup orphan: %v", err)
	}

	// 2. Enable PRAGMA foreign_keys = ON.
	if _, err := db.ExecContext(ctx, `PRAGMA foreign_keys = ON`); err != nil {
		t.Fatalf("PRAGMA foreign_keys = ON: %v", err)
	}

	// Valid child row (including NULLs on optional FK columns) succeeds; invalid parent fails and rolls back statement!
	if _, err := db.ExecContext(ctx, `
		INSERT INTO children (id, p_restrict, p_cascade, p_setnull, p_setdef, c_region, c_tier)
		VALUES (10, 2, 3, 4, 4, 'us', 1)
	`); err != nil {
		t.Fatalf("valid child insert: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
		INSERT INTO children (id, p_restrict) VALUES (11, 2), (12, 888)
	`); !errors.Is(err, ErrConstraint) {
		t.Fatalf("expected FOREIGN KEY constraint error on multi-row child insert, got %v", err)
	}
	// Row 11 must have been rolled back atomically when row 12 failed!
	var cntAfterFail int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM children WHERE id = 11`).Scan(&cntAfterFail); err != nil || cntAfterFail != 0 {
		t.Fatalf("expected statement rollback of row 11, count=%d err=%v", cntAfterFail, err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO children (id, c_region, c_tier) VALUES (13, 'us', 99)`); !errors.Is(err, ErrConstraint) {
		t.Fatalf("expected composite FK constraint error, got %v", err)
	}

	// 3. Parent RESTRICT & NO ACTION block DELETE/UPDATE when referenced.
	if _, err := db.ExecContext(ctx, `DELETE FROM parents WHERE id = 2`); !errors.Is(err, ErrConstraint) {
		t.Fatalf("expected RESTRICT error deleting parent 2, got %v", err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE parents SET id = 20 WHERE id = 2`); !errors.Is(err, ErrConstraint) {
		t.Fatalf("expected RESTRICT error updating parent 2, got %v", err)
	}
	if _, err := db.ExecContext(ctx, `DELETE FROM comp_parents WHERE region = 'us' AND tier = 1`); !errors.Is(err, ErrConstraint) {
		t.Fatalf("expected NO ACTION error deleting comp_parent, got %v", err)
	}

	// 4. Parent ON UPDATE CASCADE updates child p_cascade (3 -> 30).
	if _, err := db.ExecContext(ctx, `UPDATE parents SET id = 30 WHERE id = 3`); err != nil {
		t.Fatalf("ON UPDATE CASCADE parent 3->30: %v", err)
	}
	var cascadedParent int
	if err := db.QueryRowContext(ctx, `SELECT p_cascade FROM children WHERE id = 10`).Scan(&cascadedParent); err != nil || cascadedParent != 30 {
		t.Fatalf("expected p_cascade=30 after ON UPDATE CASCADE, got %d (err=%v)", cascadedParent, err)
	}

	// 5. Parent ON DELETE SET NULL + ON DELETE SET DEFAULT when deleting parent 4:
	// child 10's p_setnull becomes NULL and p_setdef becomes DEFAULT 1 (which exists in parents!).
	if _, err := db.ExecContext(ctx, `DELETE FROM parents WHERE id = 4`); err != nil {
		t.Fatalf("DELETE parent 4 (SET NULL + SET DEFAULT): %v", err)
	}
	var pSetNull sql.NullInt64
	var pSetDef int64
	if err := db.QueryRowContext(ctx, `SELECT p_setnull, p_setdef FROM children WHERE id = 10`).Scan(&pSetNull, &pSetDef); err != nil {
		t.Fatalf("scan after SET NULL / SET DEFAULT: %v", err)
	}
	if pSetNull.Valid || pSetDef != 1 {
		t.Fatalf("expected p_setnull=NULL and p_setdef=1, got %+v and %d", pSetNull, pSetDef)
	}

	// 6. Parent ON DELETE CASCADE deletes child 10 when deleting parent 30!
	if _, err := db.ExecContext(ctx, `DELETE FROM parents WHERE id = 30`); err != nil {
		t.Fatalf("DELETE parent 30 (ON DELETE CASCADE): %v", err)
	}
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM children`).Scan(&cntAfterFail); err != nil || cntAfterFail != 0 {
		t.Fatalf("expected 0 children after ON DELETE CASCADE, got %d (err=%v)", cntAfterFail, err)
	}
}
