package sqlite

import (
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// ============================================================================
// 1. Multi-Column Histogram & Skew Selectivity (sqlite_stat4)
// ============================================================================

func TestV080Stat4SkewSelectivity_RangeInterpolationPersistenceDDLAndSQLite3Integrity(t *testing.T) {
	if Version != "v0.17.0" {
		t.Fatalf("Version = %q, want v0.17.0", Version)
	}

	ctx := context.Background()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "v080_stat4.db")

	eng, err := OpenEngine(dbPath)
	if err != nil {
		t.Fatalf("OpenEngine: %v", err)
	}
	defer eng.Close()

	// Empty-database ANALYZE must remain a clean no-op without creating empty stat tables prematurely.
	mustExecSQL(t, eng, `ANALYZE;`)
	if eng.catalog.tables["sqlite_stat4"] != nil {
		t.Fatalf("expected sqlite_stat4 not to be created on empty database")
	}

	// Create a heavily skewed rowid table (10,000 rows):
	//   - status: 9,998 rows 'ARCHIVED', 2 rows 'DISPUTED'
	//   - region: 50 uniform buckets 'R00'..'R49' (200 rows each; > 24 samples so non-sample interpolation is exercised!)
	//   - score:  9,990 rows in [1..100], 10 outlier rows in [9001..9010] (for range interpolation!)
	// Plus a WITHOUT ROWID composite-key skewed table and a small 40-row join partner table.
	mustExecSQL(t, eng, `
		PRAGMA journal_mode = WAL;

		CREATE TABLE invoices (
			id      INTEGER PRIMARY KEY,
			status  TEXT NOT NULL,
			region  TEXT NOT NULL,
			score   INTEGER NOT NULL,
			payload TEXT NOT NULL
		);

		CREATE TABLE wr_tickets (
			tenant TEXT NOT NULL,
			seq    INTEGER NOT NULL,
			state  TEXT NOT NULL,
			bucket TEXT NOT NULL,
			note   TEXT NOT NULL,
			PRIMARY KEY (tenant, seq)
		) WITHOUT ROWID;

		CREATE TABLE region_targets (
			id     INTEGER PRIMARY KEY,
			region TEXT NOT NULL,
			quota  INTEGER NOT NULL
		);
	`)

	mustExecSQL(t, eng, `BEGIN;`)
	for batchStart := 1; batchStart <= 10000; batchStart += 250 {
		var sb strings.Builder
		sb.WriteString("INSERT INTO invoices VALUES ")
		batchEnd := batchStart + 249
		if batchEnd > 10000 {
			batchEnd = 10000
		}
		for i := batchStart; i <= batchEnd; i++ {
			if i > batchStart {
				sb.WriteByte(',')
			}
			status := "ARCHIVED"
			if i == 17 || i == 8421 {
				status = "DISPUTED"
			}
			region := fmt.Sprintf("R%02d", (i-1)%50)
			score := ((i - 1) % 100) + 1
			if i > 9990 {
				score = 9000 + (i - 9990)
			}
			fmt.Fprintf(&sb, "(%d,'%s','%s',%d,'inv-%05d')", i, status, region, score, i)
		}
		mustExecSQL(t, eng, sb.String())
	}

	for batchStart := 1; batchStart <= 600; batchStart += 200 {
		var sb strings.Builder
		sb.WriteString("INSERT INTO wr_tickets VALUES ")
		batchEnd := batchStart + 199
		for i := batchStart; i <= batchEnd; i++ {
			if i > batchStart {
				sb.WriteByte(',')
			}
			tenant := "t_main"
			if i <= 3 {
				tenant = "t_rare"
			}
			state := "CLOSED"
			if i == 2 || i == 500 {
				state = "ESCALATED"
			}
			bucket := fmt.Sprintf("B%02d", (i-1)%20) // 30 rows per bucket
			fmt.Fprintf(&sb, "('%s',%d,'%s','%s','wr-%03d')", tenant, i, state, bucket, i)
		}
		mustExecSQL(t, eng, sb.String())
	}

	for r := 0; r < 40; r++ {
		mustExecSQL(t, eng, `INSERT INTO region_targets VALUES (?, ?, ?)`,
			r+1, fmt.Sprintf("R%02d", r), (r+1)*10)
	}
	mustExecSQL(t, eng, `
		CREATE INDEX idx_invoices_status ON invoices(status);
		CREATE INDEX idx_invoices_region ON invoices(region);
		CREATE INDEX idx_invoices_score  ON invoices(score);
		CREATE INDEX idx_wr_state        ON wr_tickets(state);
		CREATE INDEX idx_wr_bucket       ON wr_tickets(bucket);
		CREATE INDEX idx_wr_tenant_state ON wr_tickets(tenant, state);
		CREATE INDEX idx_targets_region  ON region_targets(region);
		COMMIT;
	`)

	// Run ANALYZE to populate both sqlite_stat1 and sqlite_stat4.
	mustExecSQL(t, eng, `ANALYZE;`)

	stat4Rows, err := eng.Query(ctx, `SELECT tbl, idx, neq, nlt, ndlt, length(sample) FROM sqlite_stat4`)
	if err != nil {
		t.Fatalf("SELECT sqlite_stat4: %v", err)
	}
	if len(stat4Rows.Rows) == 0 {
		t.Fatalf("expected non-empty sqlite_stat4 after ANALYZE")
	}
	perIdxCount := make(map[string]int)
	for _, r := range stat4Rows.Rows {
		key := r[0].AsString() + "." + r[1].AsString()
		perIdxCount[key]++
		if r[5].Int64() <= 0 {
			t.Fatalf("expected positive encoded sample BLOB length for %s, got %d", key, r[5].Int64())
		}
	}
	for idxKey, cnt := range perIdxCount {
		if cnt > 24 {
			t.Fatalf("expected <= 24 sqlite_stat4 samples for %s, got %d", idxKey, cnt)
		}
	}

	// A. Skew-aware equality index selection on rowid table (both SQL literals AND bound `?` parameters!):
	// 1) Rare value 'DISPUTED' (neq = 2) vs region 'R16' (~200 rows): MUST pick idx_invoices_status with <= 4 table lookups!
	eqpRareLit := queryEQPDetails(t, eng, `SELECT id, payload FROM invoices WHERE status = 'DISPUTED' AND region = 'R16'`)
	if len(eqpRareLit) != 1 || eqpRareLit[0] != "SEARCH invoices USING INDEX idx_invoices_status (status=?)" {
		t.Fatalf("expected rare literal status='DISPUTED' to pick idx_invoices_status, got %v", eqpRareLit)
	}
	qrRareParam, err := eng.Query(ctx, `SELECT id FROM invoices WHERE status = ? AND region = ?`, "DISPUTED", "R16")
	if err != nil || len(qrRareParam.Rows) != 1 || qrRareParam.Rows[0][0].Int64() != 17 {
		t.Fatalf("DISPUTED param query got %+v, err=%v", qrRareParam, err)
	}
	if lookups := eng.TableLookupsLastQuery(); lookups == 0 || lookups > 4 {
		t.Fatalf("expected <= 4 table lookups for rare DISPUTED status, got %d", lookups)
	}
	eqpRareParam := queryEQPDetails(t, eng, `SELECT id, payload FROM invoices WHERE status = ? AND region = ?`, "DISPUTED", "R16")
	if len(eqpRareParam) != 1 || eqpRareParam[0] != "SEARCH invoices USING INDEX idx_invoices_status (status=?)" {
		t.Fatalf("expected rare bound-param status=? ('DISPUTED') to pick idx_invoices_status, got %v", eqpRareParam)
	}

	// 2) Heavy-hitter value 'ARCHIVED' (neq = 9,998) on idx_invoices_status vs idx_invoices_region (~200 rows):
	// Also verify multi-column composite prefix skew on idx_wr_tenant_state(tenant, state) before dropping it!
	eqpCompRare := queryEQPDetails(t, eng, `SELECT note FROM wr_tickets WHERE tenant = ? AND state = ? AND bucket = ?`, "t_main", "ESCALATED", "B19")
	if len(eqpCompRare) != 1 || !strings.Contains(eqpCompRare[0], "idx_wr_tenant_state") {
		t.Fatalf("expected composite (tenant='t_main', state='ESCALATED') (~1 row) to pick idx_wr_tenant_state, got %v", eqpCompRare)
	}
	eqpCompHeavy := queryEQPDetails(t, eng, `SELECT note FROM wr_tickets WHERE tenant = ? AND state = ? AND bucket = ?`, "t_main", "CLOSED", "B19")
	if len(eqpCompHeavy) != 1 || eqpCompHeavy[0] != "SEARCH wr_tickets USING INDEX idx_wr_bucket (bucket=?)" {
		t.Fatalf("expected composite (tenant='t_main', state='CLOSED') (~596 rows) to switch to idx_wr_bucket (~30 rows), got %v", eqpCompHeavy)
	}
	mustExecSQL(t, eng, `DROP INDEX idx_wr_tenant_state;`)
	droppedCheck, err := eng.Query(ctx, `SELECT COUNT(*) FROM sqlite_stat4 WHERE idx = 'idx_wr_tenant_state'`)
	if err != nil || droppedCheck.Rows[0][0].Int64() != 0 {
		t.Fatalf("expected DROP INDEX to purge sqlite_stat4 entries, got %+v err=%v", droppedCheck, err)
	}

	// Test multiple region values (including non-sampled regions interpolated between adjacent sqlite_stat4 samples!).
	for _, reg := range []string{"R00", "R07", "R16", "R23", "R41"} {
		eqpHeavyLit := queryEQPDetails(t, eng, fmt.Sprintf(`SELECT id, payload FROM invoices WHERE status = 'ARCHIVED' AND region = '%s'`, reg))
		wantRegionDetail := "SEARCH invoices USING INDEX idx_invoices_region (region=?)"
		if len(eqpHeavyLit) != 1 || eqpHeavyLit[0] != wantRegionDetail {
			t.Fatalf("region %s: expected heavy-hitter status='ARCHIVED' to switch to %q, got %v", reg, wantRegionDetail, eqpHeavyLit)
		}

		eqpHeavyParam := queryEQPDetails(t, eng, `SELECT id, payload FROM invoices WHERE status = ? AND region = ?`, "ARCHIVED", reg)
		if len(eqpHeavyParam) != 1 || eqpHeavyParam[0] != wantRegionDetail {
			t.Fatalf("region %s (bound param): expected %q, got %v", reg, wantRegionDetail, eqpHeavyParam)
		}

		qrHeavy, err := eng.Query(ctx, `SELECT id, payload FROM invoices WHERE status = ? AND region = ?`, "ARCHIVED", reg)
		if err != nil || (len(qrHeavy.Rows) != 199 && len(qrHeavy.Rows) != 200) {
			t.Fatalf("ARCHIVED query for %s got %d rows, err=%v", reg, len(qrHeavy.Rows), err)
		}
		if lookups := eng.TableLookupsLastQuery(); lookups > 205 {
			t.Fatalf("expected ~200 table lookups via idx_invoices_region (not 9,998!), got %d", lookups)
		}
	}

	// Re-verify 'DISPUTED' with single-column indexes ONLY: switches right back to idx_invoices_status!
	eqpRareSingle := queryEQPDetails(t, eng, `SELECT id, payload FROM invoices WHERE status = ? AND region = ?`, "DISPUTED", "R16")
	if len(eqpRareSingle) != 1 || eqpRareSingle[0] != "SEARCH invoices USING INDEX idx_invoices_status (status=?)" {
		t.Fatalf("expected 'DISPUTED' to pick idx_invoices_status, got %v", eqpRareSingle)
	}

	// B. Skew-aware RANGE interpolation (>, >=, <, <=, BETWEEN) on idx_invoices_score vs idx_invoices_region:
	// 1) High outlier range (score BETWEEN 9001 AND 9010 -> ~10 rows < 200 rows in region 'R05'): picks idx_invoices_score!
	eqpOutlierRange := queryEQPDetails(t, eng, `SELECT id, payload FROM invoices WHERE score BETWEEN ? AND ? AND region = ?`, 9001, 9010, "R05")
	if len(eqpOutlierRange) != 1 || eqpOutlierRange[0] != "SEARCH invoices USING INDEX idx_invoices_score (score>=? AND score<=?)" {
		t.Fatalf("expected narrow high-outlier range to pick idx_invoices_score, got %v", eqpOutlierRange)
	}
	qrOutlier, err := eng.Query(ctx, `SELECT id, payload FROM invoices WHERE score >= ? AND region = ?`, 9001, "R45")
	if err != nil {
		t.Fatalf("outlier range query failed: %v", err)
	}
	if lookups := eng.TableLookupsLastQuery(); lookups > 15 {
		t.Fatalf("expected <= 15 table lookups for 10-row outlier score range, got %d (rows=%d)", lookups, len(qrOutlier.Rows))
	}

	// 2) Dense bulk range (score BETWEEN 1 AND 100 -> ~9,990 rows >> 200 rows in region 'R05'): switches to idx_invoices_region!
	eqpBulkRange := queryEQPDetails(t, eng, `SELECT id, payload FROM invoices WHERE score BETWEEN ? AND ? AND region = ?`, 1, 100, "R05")
	if len(eqpBulkRange) != 1 || eqpBulkRange[0] != "SEARCH invoices USING INDEX idx_invoices_region (region=?)" {
		t.Fatalf("expected dense 9,990-row score range to switch to idx_invoices_region, got %v", eqpBulkRange)
	}

	// C. WITHOUT ROWID skew selectivity (clustered PK prefix vs secondary indexes):
	eqpWREscalated := queryEQPDetails(t, eng, `SELECT note FROM wr_tickets WHERE state = ? AND bucket = ?`, "ESCALATED", "B01")
	if len(eqpWREscalated) != 1 || eqpWREscalated[0] != "SEARCH wr_tickets USING INDEX idx_wr_state (state=?)" {
		t.Fatalf("expected WITHOUT ROWID rare state='ESCALATED' to pick idx_wr_state, got %v", eqpWREscalated)
	}
	eqpWRClosed := queryEQPDetails(t, eng, `SELECT note FROM wr_tickets WHERE state = ? AND bucket = ?`, "CLOSED", "B01")
	if len(eqpWRClosed) != 1 || eqpWRClosed[0] != "SEARCH wr_tickets USING INDEX idx_wr_bucket (bucket=?)" {
		t.Fatalf("expected WITHOUT ROWID heavy state='CLOSED' to switch to idx_wr_bucket, got %v", eqpWRClosed)
	}
	eqpWRRareTenant := queryEQPDetails(t, eng, `SELECT note FROM wr_tickets WHERE tenant = ? AND bucket = ?`, "t_rare", "B00")
	if len(eqpWRRareTenant) != 1 || eqpWRRareTenant[0] != "SEARCH wr_tickets USING PRIMARY KEY (tenant=?)" {
		t.Fatalf("expected WITHOUT ROWID rare PK prefix tenant='t_rare' (3 rows) to pick PRIMARY KEY, got %v", eqpWRRareTenant)
	}
	eqpWRMainTenant := queryEQPDetails(t, eng, `SELECT note FROM wr_tickets WHERE tenant = ? AND bucket = ?`, "t_main", "B00")
	if len(eqpWRMainTenant) != 1 || eqpWRMainTenant[0] != "SEARCH wr_tickets USING INDEX idx_wr_bucket (bucket=?)" {
		t.Fatalf("expected WITHOUT ROWID heavy PK prefix tenant='t_main' (597 rows) to switch to idx_wr_bucket (30 rows), got %v", eqpWRMainTenant)
	}

	// D. Multi-table JOIN reordering driven by sqlite_stat4 skew:
	// Joining invoices (10,000 rows) with region_targets (40 rows):
	//   - status = 'DISPUTED' (~2 rows): invoices goes FIRST!
	//   - status = 'ARCHIVED' (9,998 rows): region_targets (40 rows) goes FIRST!
	eqpJoinRare := queryEQPDetails(t, eng, `
		SELECT i.id, t.quota
		FROM region_targets t
		INNER JOIN invoices i ON i.region = t.region
		WHERE i.status = ?
	`, "DISPUTED")
	if len(eqpJoinRare) != 2 || !strings.Contains(eqpJoinRare[0], "invoices") {
		t.Fatalf("expected join on status='DISPUTED' (~2 rows) to drive from invoices first, got %v", eqpJoinRare)
	}
	eqpJoinHeavy := queryEQPDetails(t, eng, `
		SELECT i.id, t.quota
		FROM invoices i
		INNER JOIN region_targets t ON t.region = i.region
		WHERE i.status = ?
	`, "ARCHIVED")
	if len(eqpJoinHeavy) != 2 || !strings.Contains(eqpJoinHeavy[0], "region_targets") {
		t.Fatalf("expected join on status='ARCHIVED' (9,998 rows) to drive from 40-row region_targets first, got %v", eqpJoinHeavy)
	}

	// E. Targeted ANALYZE <index>, ALTER TABLE RENAME TO, BackupTo, VACUUM INTO, Reopen & InspectFile:
	mustExecSQL(t, eng, `CREATE INDEX idx_wr_tenant_state ON wr_tickets(tenant, state);`)
	mustExecSQL(t, eng, `ANALYZE idx_wr_tenant_state;`)
	idxStat4Check, err := eng.Query(ctx, `SELECT COUNT(*) FROM sqlite_stat4 WHERE idx = 'idx_wr_tenant_state'`)
	if err != nil || idxStat4Check.Rows[0][0].Int64() == 0 {
		t.Fatalf("expected ANALYZE <index> to populate sqlite_stat4 for idx_wr_tenant_state, got %+v err=%v", idxStat4Check, err)
	}

	mustExecSQL(t, eng, `ALTER TABLE wr_tickets RENAME TO wr_tickets_v2;`)
	renCheck, err := eng.Query(ctx, `SELECT COUNT(*) FROM sqlite_stat4 WHERE tbl = 'wr_tickets_v2'`)
	if err != nil || renCheck.Rows[0][0].Int64() == 0 {
		t.Fatalf("expected ALTER TABLE RENAME TO to rename tbl in sqlite_stat4, got %+v err=%v", renCheck, err)
	}
	eqpRenamed := queryEQPDetails(t, eng, `SELECT note FROM wr_tickets_v2 WHERE state = ? AND bucket = ?`, "CLOSED", "B02")
	if len(eqpRenamed) != 1 || eqpRenamed[0] != "SEARCH wr_tickets_v2 USING INDEX idx_wr_bucket (bucket=?)" {
		t.Fatalf("expected renamed table to retain sqlite_stat4 skew selectivity, got %v", eqpRenamed)
	}

	backupPath := filepath.Join(dir, "v080_stat4_backup.db")
	if err := eng.BackupTo(ctx, backupPath); err != nil {
		t.Fatalf("BackupTo: %v", err)
	}
	vacuumPath := filepath.Join(dir, "v080_stat4_vacuum.db")
	mustExecSQL(t, eng, `VACUUM INTO ?`, vacuumPath)

	if err := eng.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// InspectFile verification on main DB, BackupTo snapshot, and VACUUM INTO snapshot:
	for _, checkPath := range []string{dbPath, backupPath, vacuumPath} {
		rep, err := InspectFile(checkPath)
		if err != nil {
			t.Fatalf("InspectFile(%s): %v", checkPath, err)
		}
		if !rep.IntegrityOK {
			t.Fatalf("InspectFile(%s) IntegrityOK=false: %v", checkPath, rep.IntegrityMessages)
		}
		if len(rep.Stat4Entries) == 0 {
			t.Fatalf("InspectFile(%s) expected non-empty FileReport.Stat4Entries", checkPath)
		}
		foundInvTable := false
		for _, tr := range rep.Tables {
			if tr.Name == "invoices" {
				foundInvTable = true
				if len(tr.Stat4Entries) == 0 {
					t.Fatalf("InspectFile(%s) expected non-empty TableReport.Stat4Entries on invoices", checkPath)
				}
				for _, s4 := range tr.Stat4Entries {
					if len(s4.NEq) == 0 || len(s4.NLt) != len(s4.NEq) || len(s4.NDLt) != len(s4.NEq) || len(s4.SampleValues) == 0 {
						t.Fatalf("malformed Stat4Entry on %s: %+v", checkPath, s4)
					}
				}
			}
		}
		if !foundInvTable {
			t.Fatalf("invoices table missing from InspectFile(%s)", checkPath)
		}

		if _, err := exec.LookPath("sqlite3"); err == nil {
			icOut, ran := runSQLite3CLI(t, checkPath, "PRAGMA integrity_check;")
			if !ran || icOut != "ok" {
				t.Fatalf("/usr/bin/sqlite3 PRAGMA integrity_check on %s = %q, want ok", checkPath, icOut)
			}
		}
	}

	// Reopen backup snapshot and prove sqlite_stat4 skew selectivity works immediately on OpenEngine reload,
	// and DROP TABLE purges sqlite_stat4 entries cleanly!
	reEng, err := OpenEngine(backupPath)
	if err != nil {
		t.Fatalf("reopen backup: %v", err)
	}
	defer reEng.Close()

	eqpReopenHeavy := queryEQPDetails(t, reEng, `SELECT id, payload FROM invoices WHERE status = ? AND region = ?`, "ARCHIVED", "R11")
	if len(eqpReopenHeavy) != 1 || eqpReopenHeavy[0] != "SEARCH invoices USING INDEX idx_invoices_region (region=?)" {
		t.Fatalf("expected reopened backup DB to preserve sqlite_stat4 skew selectivity, got %v", eqpReopenHeavy)
	}
	mustExecSQL(t, reEng, `DROP TABLE wr_tickets_v2;`)
	dropTblStat4, err := reEng.Query(ctx, `SELECT COUNT(*) FROM sqlite_stat4 WHERE tbl = 'wr_tickets_v2'`)
	if err != nil || dropTblStat4.Rows[0][0].Int64() != 0 {
		t.Fatalf("expected DROP TABLE to purge sqlite_stat4 rows, got %+v err=%v", dropTblStat4, err)
	}
}

// ============================================================================
// 2. Automatic Transient Join Lookup Indexes (AUTOMATIC COVERING INDEX)
// ============================================================================

func TestV080AutomaticCoveringIndex_InnerCommaLeftNotIndexedAndSQLite3Parity(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "v080_autoindex.db")

	eng, err := OpenEngine(dbPath)
	if err != nil {
		t.Fatalf("OpenEngine: %v", err)
	}
	defer eng.Close()

	mustExecSQL(t, eng, `
		CREATE TABLE probe_reqs (
			req_id   INTEGER PRIMARY KEY,
			acct_key TEXT,
			sub_key  INTEGER,
			tag      TEXT NOT NULL
		);

		-- Unindexed rowid table >= 64 rows (120 rows, with NULLs and duplicate keys)
		CREATE TABLE unidx_ledger (
			entry_id INTEGER PRIMARY KEY,
			acct_key TEXT,
			sub_key  INTEGER,
			active   INTEGER NOT NULL,
			amount   INTEGER NOT NULL
		);

		-- Unindexed WITHOUT ROWID table >= 64 rows (100 rows, join on non-PK columns so clustered PK cannot seek)
		CREATE TABLE wr_unidx_profiles (
			profile_uuid TEXT NOT NULL,
			seq_no       INTEGER NOT NULL,
			acct_key     TEXT,
			tier_label   TEXT NOT NULL,
			PRIMARY KEY (profile_uuid, seq_no)
		) WITHOUT ROWID;

		-- Small unindexed table < 64 rows (20 rows: must NOT materialize automatic index)
		CREATE TABLE tiny_lookup (
			tiny_id  INTEGER PRIMARY KEY,
			acct_key TEXT,
			label    TEXT NOT NULL
		);

		-- Persistently indexed table >= 64 rows (must prefer persistent index over automatic index)
		CREATE TABLE indexed_accounts (
			id       INTEGER PRIMARY KEY,
			acct_key TEXT,
			owner    TEXT NOT NULL
		);
		CREATE INDEX idx_accounts_key ON indexed_accounts(acct_key);
	`)

	mustExecSQL(t, eng, `BEGIN;`)
	// 30 outer probe requests: includes NULL keys, unmatched keys, duplicate keys, and multi-column keys.
	for i := 1; i <= 30; i++ {
		var acct any = fmt.Sprintf("ACCT-%03d", (i%25)+1)
		var sub any = (i % 3) + 1
		if i%7 == 0 {
			acct = nil // NULL outer key: must NEVER match NULL inner key!
		} else if i == 29 {
			acct = "ACCT-MISSING-999"
		}
		mustExecSQL(t, eng, `INSERT INTO probe_reqs VALUES (?, ?, ?, ?)`, i, acct, sub, fmt.Sprintf("req-%02d", i))
	}

	// 120 unindexed ledger rows (with duplicate keys and NULL keys)
	for i := 1; i <= 120; i++ {
		var acct any = fmt.Sprintf("ACCT-%03d", (i%40)+1)
		var sub any = (i % 3) + 1
		if i%11 == 0 {
			acct = nil
		}
		active := i % 2
		mustExecSQL(t, eng, `INSERT INTO unidx_ledger VALUES (?, ?, ?, ?, ?)`, i, acct, sub, active, i*100)
	}

	// 100 WITHOUT ROWID unindexed profile rows
	for i := 1; i <= 100; i++ {
		var acct any = fmt.Sprintf("ACCT-%03d", (i%35)+1)
		if i%13 == 0 {
			acct = nil
		}
		mustExecSQL(t, eng, `INSERT INTO wr_unidx_profiles VALUES (?, ?, ?, ?)`,
			fmt.Sprintf("prof-%03d", i), i%5, acct, fmt.Sprintf("tier-%d", i%4))
	}

	// 20 tiny lookup rows (< 64 threshold)
	for i := 1; i <= 20; i++ {
		mustExecSQL(t, eng, `INSERT INTO tiny_lookup VALUES (?, ?, ?)`, i, fmt.Sprintf("ACCT-%03d", i), fmt.Sprintf("tiny-%d", i))
	}

	// 80 persistently indexed rows
	for i := 1; i <= 80; i++ {
		mustExecSQL(t, eng, `INSERT INTO indexed_accounts VALUES (?, ?, ?)`, i, fmt.Sprintf("ACCT-%03d", i), fmt.Sprintf("owner-%d", i))
	}
	mustExecSQL(t, eng, `COMMIT; ANALYZE;`)

	// 1. Verify EXPLAIN QUERY PLAN details match C-SQLite's exact AUTOMATIC COVERING INDEX format:
	eqpInner1 := queryEQPDetails(t, eng, `
		SELECT r.req_id, u.entry_id, u.amount
		FROM probe_reqs r
		INNER JOIN unidx_ledger u ON u.acct_key = r.acct_key
	`)
	wantInner1 := []string{
		"SCAN probe_reqs AS r",
		"SEARCH unidx_ledger AS u USING AUTOMATIC COVERING INDEX (acct_key=?)",
	}
	if !reflect.DeepEqual(eqpInner1, wantInner1) {
		t.Fatalf("EQP single-col INNER JOIN = %v, want %v", eqpInner1, wantInner1)
	}

	eqpComma2 := queryEQPDetails(t, eng, `
		SELECT r.req_id, u.entry_id
		FROM probe_reqs r, unidx_ledger u
		WHERE u.acct_key = r.acct_key AND u.sub_key = r.sub_key
	`)
	wantComma2 := []string{
		"SCAN probe_reqs AS r",
		"SEARCH unidx_ledger AS u USING AUTOMATIC COVERING INDEX (acct_key=? AND sub_key=?)",
	}
	if !reflect.DeepEqual(eqpComma2, wantComma2) {
		t.Fatalf("EQP multi-col comma JOIN = %v, want %v", eqpComma2, wantComma2)
	}

	eqpLeft := queryEQPDetails(t, eng, `
		SELECT r.req_id, u.amount
		FROM probe_reqs r
		LEFT JOIN unidx_ledger u ON u.acct_key = r.acct_key AND u.active = 1
	`)
	wantLeft := []string{
		"SCAN probe_reqs AS r",
		"SEARCH unidx_ledger AS u USING AUTOMATIC COVERING INDEX (acct_key=?)",
	}
	if !reflect.DeepEqual(eqpLeft, wantLeft) {
		t.Fatalf("EQP LEFT JOIN = %v, want %v", eqpLeft, wantLeft)
	}

	eqpWRLeft := queryEQPDetails(t, eng, `
		SELECT r.req_id, w.tier_label
		FROM probe_reqs r
		LEFT JOIN wr_unidx_profiles w ON w.acct_key = r.acct_key
	`)
	wantWRLeft := []string{
		"SCAN probe_reqs AS r",
		"SEARCH wr_unidx_profiles AS w USING AUTOMATIC COVERING INDEX (acct_key=?)",
	}
	if !reflect.DeepEqual(eqpWRLeft, wantWRLeft) {
		t.Fatalf("EQP WITHOUT ROWID LEFT JOIN = %v, want %v", eqpWRLeft, wantWRLeft)
	}

	// 2. Verify suppression rules: NOT INDEXED, < 64 rows, and persistent index present:
	eqpNotIndexed := queryEQPDetails(t, eng, `
		SELECT r.req_id, u.entry_id
		FROM probe_reqs r
		INNER JOIN unidx_ledger AS u NOT INDEXED ON u.acct_key = r.acct_key
	`)
	if len(eqpNotIndexed) != 2 || eqpNotIndexed[1] != "SCAN unidx_ledger AS u" {
		t.Fatalf("expected NOT INDEXED to suppress AUTOMATIC COVERING INDEX, got %v", eqpNotIndexed)
	}

	eqpTiny := queryEQPDetails(t, eng, `
		SELECT r.req_id, t.label
		FROM probe_reqs r
		LEFT JOIN tiny_lookup t ON t.acct_key = r.acct_key
	`)
	if len(eqpTiny) != 2 || eqpTiny[1] != "SCAN tiny_lookup AS t" {
		t.Fatalf("expected <64 row table to skip AUTOMATIC COVERING INDEX, got %v", eqpTiny)
	}

	eqpPersist := queryEQPDetails(t, eng, `
		SELECT r.req_id, a.owner
		FROM probe_reqs r
		INNER JOIN indexed_accounts a ON a.acct_key = r.acct_key
	`)
	if len(eqpPersist) != 2 || eqpPersist[1] != "SEARCH indexed_accounts AS a USING INDEX idx_accounts_key (acct_key=?)" {
		t.Fatalf("expected persistent index to take precedence over AUTOMATIC COVERING INDEX, got %v", eqpPersist)
	}

	// 3. Differential result parity across NULLs, duplicates, multi-col keys, SELECT * projection order,
	//    WITHOUT ROWID, LEFT JOIN NULL-extension, and NOT INDEXED equivalence!
	parityQueries := []struct {
		name string
		sql  string
	}{
		{
			name: "inner_join_single_key_with_nulls_and_duplicates",
			sql: `
				SELECT r.req_id, r.acct_key, u.entry_id, u.amount
				FROM probe_reqs r
				INNER JOIN unidx_ledger u ON u.acct_key = r.acct_key
				ORDER BY r.req_id, u.entry_id;
			`,
		},
		{
			name: "comma_join_multi_column_keys_and_select_star_projection_order",
			sql: `
				SELECT *
				FROM unidx_ledger u, probe_reqs r
				WHERE u.acct_key = r.acct_key AND u.sub_key = r.sub_key
				ORDER BY u.entry_id, r.req_id;
			`,
		},
		{
			name: "not_indexed_matches_automatic_covering_index",
			sql: `
				SELECT r.req_id, u.entry_id, u.amount
				FROM probe_reqs r
				INNER JOIN unidx_ledger AS u NOT INDEXED ON u.acct_key = r.acct_key AND u.sub_key = r.sub_key
				ORDER BY r.req_id, u.entry_id;
			`,
		},
		{
			name: "left_join_null_extension_and_on_filter",
			sql: `
				SELECT r.req_id, COALESCE(r.acct_key, '<NULL>'), COALESCE(u.entry_id, -1), COALESCE(u.amount, -1)
				FROM probe_reqs r
				LEFT JOIN unidx_ledger u ON u.acct_key = r.acct_key AND u.active = 1
				ORDER BY r.req_id, COALESCE(u.entry_id, -1);
			`,
		},
		{
			name: "without_rowid_automatic_covering_index_left_and_inner_three_way",
			sql: `
				SELECT r.req_id, u.entry_id, COALESCE(w.profile_uuid, 'NONE'), COALESCE(w.tier_label, 'NONE')
				FROM probe_reqs r
				INNER JOIN unidx_ledger u ON u.acct_key = r.acct_key AND u.sub_key = r.sub_key
				LEFT JOIN wr_unidx_profiles w ON w.acct_key = r.acct_key AND w.seq_no = r.sub_key
				ORDER BY r.req_id, u.entry_id, COALESCE(w.profile_uuid, 'NONE');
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

	// Prove AUTOMATIC COVERING INDEX and NOT INDEXED produce byte-identical multi-column join results even without sqlite3 CLI.
	qrAutoCheck, err := eng.Query(ctx, `
		SELECT r.req_id, u.entry_id, u.amount
		FROM probe_reqs r
		INNER JOIN unidx_ledger u ON u.acct_key = r.acct_key AND u.sub_key = r.sub_key
		ORDER BY r.req_id, u.entry_id;
	`)
	if err != nil {
		t.Fatalf("autoCheck query failed: %v", err)
	}
	if formatEngineRowsPipe(qrAutoCheck) != gotOutputs[2] {
		t.Fatalf("AUTOMATIC COVERING INDEX output != NOT INDEXED output:\nauto:\n%s\nnot_indexed:\n%s",
			formatEngineRowsPipe(qrAutoCheck), gotOutputs[2])
	}

	if err := eng.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	if _, err := exec.LookPath("sqlite3"); err == nil {
		icOut, ran := runSQLite3CLI(t, dbPath, "PRAGMA integrity_check;")
		if !ran || icOut != "ok" {
			t.Fatalf("/usr/bin/sqlite3 PRAGMA integrity_check = %q, want ok", icOut)
		}
		for i, pq := range parityQueries {
			cliOut, _ := runSQLite3CLI(t, dbPath, pq.sql)
			cliNorm := strings.ReplaceAll(strings.TrimSpace(cliOut), "\r\n", "\n")
			if gotOutputs[i] != cliNorm {
				t.Fatalf("differential parity mismatch vs /usr/bin/sqlite3 on %s:\n--- RawGo ---\n%s\n--- sqlite3 ---\n%s",
					pq.name, gotOutputs[i], cliNorm)
			}
		}
	}
}

// ============================================================================
// 3. Advanced FTS5 (UNINDEXED, NEAR(...), ^ Anchor & Maintenance Commands)
// ============================================================================

func TestV080FTS5Advanced_UnindexedNearCaretAndControlCommands(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "v080_fts5.db")

	eng, err := OpenEngine(dbPath)
	if err != nil {
		t.Fatalf("OpenEngine: %v", err)
	}
	defer eng.Close()

	mustExecSQL(t, eng, `
		CREATE VIRTUAL TABLE articles USING fts5(title, body, raw_payload UNINDEXED, tokenize = 'porter');
	`)

	docs := []struct {
		id      int
		title   string
		body    string
		payload string
	}{
		{
			id:      1,
			title:   "Pure Go SQLite Engine Guide",
			body:    "zero dependency storage engine running write ahead log snapshots fast",
			payload: `{"secret":"vaultkey_omega_99","pure":"go"}`,
		},
		{
			id:      2,
			title:   "Guide to Pure Go Compilers",
			body:    "engineers build reliable systems and after many intervening words one two three four five six seven eight nine ten eleven storage appears",
			payload: `{"secret":"vaultkey_omega_99","tag":"compiler"}`,
		},
		{
			id:      3,
			title:   "Distributed Consensus Notes",
			body:    "snapshots from write ahead logs coordinate pure go replicas cleanly",
			payload: `{"secret":"vaultkey_delta_42"}`,
		},
		{
			id:      4,
			title:   "Pure Go Networking Primitives",
			body:    "storage layer coordinates engine queries with zero external dependencies",
			payload: `{"secret":"vaultkey_alpha_01"}`,
		},
	}

	for _, d := range docs {
		mustExecSQL(t, eng, `INSERT INTO articles(rowid, title, body, raw_payload) VALUES (?, ?, ?, ?)`,
			d.id, d.title, d.body, d.payload)
	}

	// A. UNINDEXED column semantics:
	// 1) SELECT returns stored raw_payload verbatim.
	qrPayload, err := eng.Query(ctx, `SELECT rowid, title, raw_payload FROM articles WHERE rowid = 1`)
	if err != nil || len(qrPayload.Rows) != 1 || qrPayload.Rows[0][2].AsString() != docs[0].payload {
		t.Fatalf("SELECT raw_payload got %+v err=%v, want %q", qrPayload, err, docs[0].payload)
	}
	// 2) Unscoped MATCH and column-scoped raw_payload:term return 0 matches cleanly.
	for _, q := range []string{`vaultkey_omega_99`, `raw_payload:vaultkey_omega_99`, `raw_payload:pure`} {
		qrZero, err := eng.Query(ctx, `SELECT rowid FROM articles WHERE articles MATCH ?`, q)
		if err != nil || len(qrZero.Rows) != 0 {
			t.Fatalf("expected 0 matches on UNINDEXED query %q, got %+v err=%v", q, qrZero, err)
		}
	}
	// 3) Shadow <vtab>_doclen stores 0 for the unindexed column (c2).
	qrDoclen, err := eng.Query(ctx, `SELECT col_lens FROM articles_doclen WHERE id = 1`)
	if err != nil || len(qrDoclen.Rows) != 1 || !strings.HasSuffix(qrDoclen.Rows[0][0].AsString(), ",0") {
		t.Fatalf("expected unindexed column length 0 in articles_doclen, got %+v err=%v", qrDoclen, err)
	}

	// B. NEAR(...) proximity operator (order-independent, custom & default N=10, multi-term, phrase, column-scoped, in-memory):
	queryIDs := func(matchExpr string) []int64 {
		t.Helper()
		qr, err := eng.Query(ctx, `SELECT rowid FROM articles WHERE articles MATCH ? ORDER BY rowid`, matchExpr)
		if err != nil {
			t.Fatalf("MATCH %q failed: %v", matchExpr, err)
		}
		ids := make([]int64, len(qr.Rows))
		for i, r := range qr.Rows {
			ids[i] = r[0].Int64()
		}
		return ids
	}

	// In doc 1: "storage"(pos 2) and "engine"(pos 3) -> 0 intervening; in doc 4: "storage"(pos 0), "layer"(1), "coordinates"(2), "engine"(3) -> 2 intervening;
	// in doc 2: "engineers"->"engine"(pos 0) ... >12 tokens ... "storage" -> >10 intervening!
	if got := queryIDs(`NEAR(storage engine, 0)`); !reflect.DeepEqual(got, []int64{1}) {
		t.Fatalf("NEAR(storage engine, 0) = %v, want [1]", got)
	}
	// Order-independent: NEAR(engine storage, 2) matches both doc 1 (dist 0) and doc 4 (dist 2)!
	if got := queryIDs(`NEAR(engine storage, 2)`); !reflect.DeepEqual(got, []int64{1, 4}) {
		t.Fatalf("NEAR(engine storage, 2) = %v, want [1 4]", got)
	}
	// Default N = 10: still excludes doc 2 (>10 intervening tokens) while matching docs 1 and 4!
	if got := queryIDs(`NEAR(engine storage)`); !reflect.DeepEqual(got, []int64{1, 4}) {
		t.Fatalf("NEAR(engine storage) default N=10 = %v, want [1 4]", got)
	}
	// Explicit large N = 20 includes doc 2!
	if got := queryIDs(`NEAR(engine storage, 20)`); !reflect.DeepEqual(got, []int64{1, 2, 4}) {
		t.Fatalf("NEAR(engine storage, 20) = %v, want [1 2 4]", got)
	}
	// Phrase + term inside NEAR(...) (order-independent: doc 1 has "write ahead" [5..6] .. "snapshots" [8] -> dist 1;
	// doc 3 has "snapshots" [0] .. "write ahead" [2..3] -> dist 1!):
	if got := queryIDs(`NEAR("write ahead" snapshots, 1)`); !reflect.DeepEqual(got, []int64{1, 3}) {
		t.Fatalf(`NEAR("write ahead" snapshots, 1) = %v, want [1 3]`, got)
	}
	if got := queryIDs(`NEAR("write ahead" snapshots, 0)`); len(got) != 0 {
		t.Fatalf(`NEAR("write ahead" snapshots, 0) = %v, want []`, got)
	}
	// 3-term NEAR clump:
	if got := queryIDs(`body:NEAR(zero storage engine, 2)`); !reflect.DeepEqual(got, []int64{1}) {
		t.Fatalf(`body:NEAR(zero storage engine, 2) = %v, want [1]`, got)
	}
	// BM25, highlight(), and snippet() with NEAR(...):
	qrHilite, err := eng.Query(ctx, `
		SELECT rowid, bm25(articles), highlight(articles, 1, '[', ']'), snippet(articles, 1, '<', '>', '...', 6)
		FROM articles
		WHERE articles MATCH 'NEAR(storage engine, 2)'
		ORDER BY bm25(articles) ASC, rowid ASC
	`)
	if err != nil || len(qrHilite.Rows) != 2 {
		t.Fatalf("NEAR bm25/highlight/snippet failed: %+v err=%v", qrHilite, err)
	}
	if qrHilite.Rows[0][1].Float64() >= 0 {
		t.Fatalf("expected negative Okapi BM25 score for NEAR match, got %v", qrHilite.Rows[0][1].Float64())
	}
	if !strings.Contains(qrHilite.Rows[0][2].AsString(), "[storage]") || !strings.Contains(qrHilite.Rows[0][2].AsString(), "[engine]") {
		t.Fatalf("expected highlight() to wrap NEAR clump spans, got %q", qrHilite.Rows[0][2].AsString())
	}
	if !strings.Contains(qrHilite.Rows[0][3].AsString(), "<storage>") {
		t.Fatalf("expected snippet() to wrap NEAR clump spans, got %q", qrHilite.Rows[0][3].AsString())
	}

	// C. '^' initial-token anchor (^term, ^prefix*, ^"phrase words", col:^term, plus in-memory evaluation):
	// Docs 1 and 4 start title with "Pure Go ...", while Doc 2 has "Pure Go" at pos 2 ("Guide to Pure Go Compilers"),
	// and Doc 3 has "pure go" inside body at pos 6!
	if got := queryIDs(`^pure`); !reflect.DeepEqual(got, []int64{1, 4}) {
		t.Fatalf("^pure = %v, want [1 4]", got)
	}
	if got := queryIDs(`^"pure go"`); !reflect.DeepEqual(got, []int64{1, 4}) {
		t.Fatalf(`^"pure go" = %v, want [1 4]`, got)
	}
	if got := queryIDs(`^distribut*`); !reflect.DeepEqual(got, []int64{3}) {
		t.Fatalf(`^distribut* = %v, want [3]`, got)
	}
	if got := queryIDs(`body:^snapshot*`); !reflect.DeepEqual(got, []int64{3}) {
		t.Fatalf(`body:^snapshot* = %v, want [3]`, got)
	}
	if got := queryIDs(`title:^snapshot*`); len(got) != 0 {
		t.Fatalf(`title:^snapshot* = %v, want []`, got)
	}
	// Invalid '^ title : pure' must return syntax error (matching C-SQLite).
	if _, err := eng.Query(ctx, `SELECT rowid FROM articles WHERE articles MATCH '^ title : pure'`); err == nil {
		t.Fatalf("expected syntax error for '^ title : pure'")
	}
	// Exercise in-memory FTS evaluation path (non-pushdown OR expression in WHERE):
	qrInMem, err := eng.Query(ctx, `
		SELECT rowid FROM articles
		WHERE (rowid = 999) OR (articles MATCH 'NEAR(engine storage, 2) AND ^"pure go"')
		ORDER BY rowid
	`)
	if err != nil || len(qrInMem.Rows) != 2 || qrInMem.Rows[0][0].Int64() != 1 || qrInMem.Rows[1][0].Int64() != 4 {
		t.Fatalf("in-memory FTS NEAR + ^ evaluation got %+v err=%v, want [1, 4]", qrInMem, err)
	}

	// Differential FTS5 query parity against /usr/bin/sqlite3 in-memory native fts5!
	if sqliteBin, err := exec.LookPath("sqlite3"); err == nil {
		var cliScript strings.Builder
		cliScript.WriteString("CREATE VIRTUAL TABLE articles USING fts5(title, body, raw_payload UNINDEXED, tokenize = 'porter');\n")
		for _, d := range docs {
			fmt.Fprintf(&cliScript, "INSERT INTO articles(rowid, title, body, raw_payload) VALUES (%d, '%s', '%s', '%s');\n",
				d.id,
				strings.ReplaceAll(d.title, "'", "''"),
				strings.ReplaceAll(d.body, "'", "''"),
				strings.ReplaceAll(d.payload, "'", "''"),
			)
		}
		probeCmd := exec.Command(sqliteBin, "-batch", "-noheader", "-list", ":memory:")
		probeCmd.Stdin = strings.NewReader(cliScript.String() + "SELECT count(*) FROM articles;\n")
		if probeOut, probeErr := probeCmd.CombinedOutput(); probeErr == nil && strings.TrimSpace(string(probeOut)) == "4" {
			ftsDiffQueries := []string{
				`vaultkey_omega_99`,
				`raw_payload:vaultkey_omega_99`,
				`NEAR(storage engine, 0)`,
				`NEAR(engine storage, 2)`,
				`NEAR(engine storage)`,
				`NEAR("write ahead" snapshots, 1)`,
				`^pure`,
				`^"pure go"`,
				`body:^snapshot*`,
			}
			for _, fq := range ftsDiffQueries {
				qScript := cliScript.String() + fmt.Sprintf("SELECT rowid FROM articles WHERE articles MATCH '%s' ORDER BY rowid;\n", strings.ReplaceAll(fq, "'", "''"))
				cmd := exec.Command(sqliteBin, "-batch", "-noheader", "-list", ":memory:")
				cmd.Stdin = strings.NewReader(qScript)
				outBytes, err := cmd.CombinedOutput()
				if err != nil {
					t.Fatalf("sqlite3 :memory: fts5 query %q failed: %v (%s)", fq, err, string(outBytes))
				}
				qrGot, err := eng.Query(ctx, `SELECT rowid FROM articles WHERE articles MATCH ? ORDER BY rowid`, fq)
				if err != nil {
					t.Fatalf("RawGo fts5 query %q failed: %v", fq, err)
				}
				gotPipe := formatEngineRowsPipe(qrGot)
				wantPipe := strings.ReplaceAll(strings.TrimSpace(string(outBytes)), "\r\n", "\n")
				if gotPipe != wantPipe {
					t.Fatalf("FTS5 differential mismatch on %q: got %q, sqlite3 %q", fq, gotPipe, wantPipe)
				}
			}
		}
	}

	// D. FTS5 special maintenance commands: 'integrity-check', 'optimize', Corruption Detection & 'rebuild' Healing!
	mustExecSQL(t, eng, `INSERT INTO articles(articles) VALUES ('integrity-check')`)
	mustExecSQL(t, eng, `INSERT INTO articles(articles) VALUES ('optimize')`)
	mustExecSQL(t, eng, `INSERT INTO articles(articles) VALUES ('integrity-check')`)

	// Unknown command must fail cleanly.
	if _, err := eng.Exec(ctx, `INSERT INTO articles(articles) VALUES ('not-a-valid-command')`); err == nil {
		t.Fatalf("expected error on unknown FTS5 control command")
	}

	// Corrupt a shadow posting row directly and prove 'integrity-check' catches it!
	mustExecSQL(t, eng, `UPDATE articles_postings SET term = 'corrupted_bogus_token' WHERE id = 1`)
	if _, err := eng.Exec(ctx, `INSERT INTO articles(articles) VALUES ('integrity-check')`); err == nil {
		t.Fatalf("expected FTS5 'integrity-check' to detect corrupted shadow posting row!")
	}

	// Heal via 'rebuild' and prove 'integrity-check' passes AND UNINDEXED + NEAR + ^ remain 100% intact!
	mustExecSQL(t, eng, `INSERT INTO articles(articles) VALUES ('rebuild')`)
	mustExecSQL(t, eng, `INSERT INTO articles(articles) VALUES ('integrity-check')`)

	if got := queryIDs(`vaultkey_omega_99`); len(got) != 0 {
		t.Fatalf("expected UNINDEXED column to stay unindexed after 'rebuild', got %v", got)
	}
	if got := queryIDs(`NEAR(engine storage, 2)`); !reflect.DeepEqual(got, []int64{1, 4}) {
		t.Fatalf("expected NEAR query to match [1 4] after 'rebuild', got %v", got)
	}

	if err := eng.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// Verify InspectFile reports UnindexedColumns and passes integrity checks, and OpenEngine reopen preserves UNINDEXED!
	rep, err := InspectFile(dbPath)
	if err != nil || !rep.IntegrityOK {
		t.Fatalf("InspectFile(%s) failed: %+v err=%v", dbPath, rep, err)
	}
	if len(rep.VirtualTables) != 1 || !reflect.DeepEqual(rep.VirtualTables[0].UnindexedColumns, []string{"raw_payload"}) {
		t.Fatalf("InspectFile VirtualTables = %+v, want UnindexedColumns=[raw_payload]", rep.VirtualTables)
	}

	reEng, err := OpenEngine(dbPath)
	if err != nil {
		t.Fatalf("reopen FTS5 DB: %v", err)
	}
	defer reEng.Close()

	mustExecSQL(t, reEng, `INSERT INTO articles(rowid, title, body, raw_payload) VALUES (5, 'Pure Go Storage', 'write ahead engine', 'vaultkey_omega_99')`)
	mustExecSQL(t, reEng, `INSERT INTO articles(articles) VALUES ('rebuild')`)
	mustExecSQL(t, reEng, `INSERT INTO articles(articles) VALUES ('integrity-check')`)

	qrReopenZero, err := reEng.Query(ctx, `SELECT rowid FROM articles WHERE articles MATCH 'vaultkey_omega_99'`)
	if err != nil || len(qrReopenZero.Rows) != 0 {
		t.Fatalf("expected 0 matches on UNINDEXED token after reopen + rebuild, got %+v err=%v", qrReopenZero, err)
	}
	qrReopenMatch, err := reEng.Query(ctx, `SELECT rowid, raw_payload FROM articles WHERE articles MATCH '^"pure go" AND NEAR(write engine, 2)' ORDER BY rowid`)
	if err != nil || len(qrReopenMatch.Rows) != 2 || qrReopenMatch.Rows[1][0].Int64() != 5 || qrReopenMatch.Rows[1][1].AsString() != "vaultkey_omega_99" {
		t.Fatalf("reopen combined ^ + NEAR + UNINDEXED projection got %+v err=%v", qrReopenMatch, err)
	}
	if err := reEng.Close(); err != nil {
		t.Fatalf("reEng.Close: %v", err)
	}

	if _, err := exec.LookPath("sqlite3"); err == nil {
		icOut, ran := runSQLite3CLI(t, dbPath, "PRAGMA integrity_check;")
		if !ran || icOut != "ok" {
			t.Fatalf("/usr/bin/sqlite3 PRAGMA integrity_check = %q, want ok", icOut)
		}
	}
}

// ============================================================================
// 4. Multi-Level Nested SAVEPOINT -> DDL + ANALYZE (sqlite_stat4) + FTS5 ->
//    ROLLBACK TO -> RELEASE WAL Durability & Catalog Consistency
// ============================================================================

func TestV080WALSavepointDurability_Stat4AnalyzeDDLAndFTS5(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "v080_wal_savepoints.db")

	eng, err := OpenEngine(dbPath)
	if err != nil {
		t.Fatalf("OpenEngine: %v", err)
	}
	defer eng.Close()

	mustExecSQL(t, eng, `PRAGMA journal_mode = WAL;`)

	// Outer savepoint: create skewed table, FTS5 table with UNINDEXED column, insert rows, and ANALYZE (creating sqlite_stat4).
	mustExecSQL(t, eng, `SAVEPOINT sp_outer;`)
	mustExecSQL(t, eng, `
		CREATE TABLE jobs (
			id       INTEGER PRIMARY KEY,
			state    TEXT NOT NULL,
			shard    TEXT NOT NULL,
			attempts INTEGER NOT NULL
		);
		CREATE INDEX idx_jobs_state ON jobs(state);
		CREATE INDEX idx_jobs_shard ON jobs(shard);

		CREATE VIRTUAL TABLE job_logs USING fts5(summary, details, trace_blob UNINDEXED, tokenize = 'unicode61');
	`)

	for i := 1; i <= 500; i++ {
		state := "DONE"
		if i == 7 || i == 333 {
			state = "DEADLETTER"
		}
		shard := fmt.Sprintf("S%02d", (i-1)%25) // 20 rows per shard
		mustExecSQL(t, eng, `INSERT INTO jobs VALUES (?, ?, ?, ?)`, i, state, shard, i%5)
	}
	mustExecSQL(t, eng, `INSERT INTO job_logs(rowid, summary, details, trace_blob) VALUES
		(1, 'Worker Boot Sequence', 'raft consensus leader elected cleanly', 'secret_trace_token_abc'),
		(2, 'Snapshot Compaction', 'leader wrote wal checkpoint consensus frame', 'secret_trace_token_abc')
	`)
	mustExecSQL(t, eng, `ANALYZE;`)

	// Verify stat4 works inside active outer savepoint before nested rollback!
	eqpPre := queryEQPDetails(t, eng, `SELECT id, attempts FROM jobs WHERE state = ? AND shard = ?`, "DONE", "S03")
	if len(eqpPre) != 1 || eqpPre[0] != "SEARCH jobs USING INDEX idx_jobs_shard (shard=?)" {
		t.Fatalf("expected skew-aware shard index inside sp_outer, got %v", eqpPre)
	}

	// Nested savepoint sp_mid: perform destructive DDL, extra FTS inserts, and re-ANALYZE, then ROLLBACK TO sp_mid!
	mustExecSQL(t, eng, `SAVEPOINT sp_mid;`)
	mustExecSQL(t, eng, `DROP INDEX idx_jobs_shard;`)
	mustExecSQL(t, eng, `ALTER TABLE jobs RENAME TO jobs_temp_renamed;`)
	mustExecSQL(t, eng, `INSERT INTO job_logs(rowid, summary, details, trace_blob) VALUES (99, 'Worker Panic', 'aborted consensus', 'secret_trace_token_abc')`)
	mustExecSQL(t, eng, `ANALYZE;`)

	// Deeper nested savepoint sp_deep inside sp_mid:
	mustExecSQL(t, eng, `SAVEPOINT sp_deep;`)
	mustExecSQL(t, eng, `DROP TABLE jobs_temp_renamed;`)
	mustExecSQL(t, eng, `ROLLBACK TO sp_deep;`)
	mustExecSQL(t, eng, `ROLLBACK TO sp_mid;`)
	mustExecSQL(t, eng, `RELEASE sp_mid;`)

	// After ROLLBACK TO sp_mid, jobs, idx_jobs_shard, sqlite_stat4, and job_logs (2 rows) must all be intact!
	eqpPostRollback := queryEQPDetails(t, eng, `SELECT id, attempts FROM jobs WHERE state = ? AND shard = ?`, "DONE", "S03")
	if len(eqpPostRollback) != 1 || eqpPostRollback[0] != "SEARCH jobs USING INDEX idx_jobs_shard (shard=?)" {
		t.Fatalf("expected catalog & sqlite_stat4 restored after ROLLBACK TO sp_mid, got %v", eqpPostRollback)
	}
	eqpRarePost := queryEQPDetails(t, eng, `SELECT id, attempts FROM jobs WHERE state = ? AND shard = ?`, "DEADLETTER", "S06")
	if len(eqpRarePost) != 1 || eqpRarePost[0] != "SEARCH jobs USING INDEX idx_jobs_state (state=?)" {
		t.Fatalf("expected rare DEADLETTER to use idx_jobs_state after ROLLBACK TO sp_mid, got %v", eqpRarePost)
	}

	// Run FTS5 maintenance inside another nested savepoint and release everything to WAL!
	mustExecSQL(t, eng, `SAVEPOINT sp_fts_maint;`)
	mustExecSQL(t, eng, `INSERT INTO job_logs(job_logs) VALUES ('optimize')`)
	mustExecSQL(t, eng, `INSERT INTO job_logs(job_logs) VALUES ('integrity-check')`)
	mustExecSQL(t, eng, `RELEASE sp_fts_maint;`)
	mustExecSQL(t, eng, `RELEASE sp_outer;`)

	// Close without truncating WAL so reopen exercises full WAL recovery + sqlite_stat4 & FTS5 meta reload!
	if err := eng.Close(); err != nil {
		t.Fatalf("Close WAL engine: %v", err)
	}

	reEng, err := OpenEngine(dbPath)
	if err != nil {
		t.Fatalf("reopen WAL DB: %v", err)
	}
	defer reEng.Close()

	eqpAfterWAL := queryEQPDetails(t, reEng, `SELECT id, attempts FROM jobs WHERE state = ? AND shard = ?`, "DONE", "S04")
	if len(eqpAfterWAL) != 1 || eqpAfterWAL[0] != "SEARCH jobs USING INDEX idx_jobs_shard (shard=?)" {
		t.Fatalf("expected WAL reopen to preserve sqlite_stat4 skew selectivity, got %v", eqpAfterWAL)
	}

	qrLogs, err := reEng.Query(ctx, `SELECT rowid, trace_blob FROM job_logs WHERE job_logs MATCH '^worker AND NEAR(consensus leader, 1)'`)
	if err != nil || len(qrLogs.Rows) != 1 || qrLogs.Rows[0][0].Int64() != 1 || qrLogs.Rows[0][1].AsString() != "secret_trace_token_abc" {
		t.Fatalf("WAL reopen FTS5 query got %+v err=%v", qrLogs, err)
	}
	qrUnidx, err := reEng.Query(ctx, `SELECT rowid FROM job_logs WHERE job_logs MATCH 'secret_trace_token_abc'`)
	if err != nil || len(qrUnidx.Rows) != 0 {
		t.Fatalf("expected UNINDEXED token to return 0 rows after WAL reopen, got %+v err=%v", qrUnidx, err)
	}
	mustExecSQL(t, reEng, `INSERT INTO job_logs(job_logs) VALUES ('integrity-check')`)

	if msgs, err := reEng.IntegrityCheck(); err != nil || len(msgs) != 1 || msgs[0] != "ok" {
		t.Fatalf("reEng.IntegrityCheck = %v, %v", msgs, err)
	}
	if err := reEng.Close(); err != nil {
		t.Fatalf("reEng.Close: %v", err)
	}

	rep, err := InspectFile(dbPath)
	if err != nil || !rep.IntegrityOK || len(rep.Stat4Entries) == 0 {
		t.Fatalf("InspectFile WAL DB: IntegrityOK=%v Stat4=%d err=%v", rep != nil && rep.IntegrityOK, len(rep.Stat4Entries), err)
	}

	if _, err := exec.LookPath("sqlite3"); err == nil {
		icOut, ran := runSQLite3CLI(t, dbPath, "PRAGMA integrity_check;")
		if !ran || icOut != "ok" {
			t.Fatalf("/usr/bin/sqlite3 PRAGMA integrity_check on WAL DB = %q, want ok", icOut)
		}
	}
}
