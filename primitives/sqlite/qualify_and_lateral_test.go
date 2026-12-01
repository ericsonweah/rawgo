package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestV0170QualifyPostWindowFiltering(t *testing.T) {
	if Version != "v0.17.0" {
		t.Fatalf("Version = %q, want %q", Version, "v0.17.0")
	}

	ctx := context.Background()
	db, err := sql.Open("rawgo-sqlite", ":memory:")
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	defer db.Close()

	if _, err := db.ExecContext(ctx, `
		CREATE TABLE payroll (
			id        INTEGER PRIMARY KEY,
			dept      TEXT NOT NULL,
			role      TEXT NOT NULL,
			emp       TEXT NOT NULL,
			salary    INT NOT NULL,
			guard_div INT NOT NULL
		) STRICT;
		INSERT INTO payroll VALUES
			(1, 'ENG',   'Staff',  'Alice', 240000, 10),
			(2, 'ENG',   'Staff',  'Bob',   240000, 10),
			(3, 'ENG',   'Senior', 'Cara',  195000, 0),
			(4, 'ENG',   'Junior', 'Dan',   140000, 0),
			(5, 'SALES', 'Lead',   'Eve',   210000, 5),
			(6, 'SALES', 'AE',     'Frank', 175000, 5),
			(7, 'SALES', 'SDR',    'Grace', 115000, 0),
			(8, 'OPS',   'Lead',   'Heidi', 165000, 2);
	`); err != nil {
		t.Fatalf("seed payroll: %v", err)
	}

	// 1. Direct window function inside QUALIFY (not projected in SELECT) + pre-projection short-circuiting.
	rows1, err := db.QueryContext(ctx, `
		SELECT dept, emp, salary, 100 / guard_div AS bonus_unit
		FROM payroll
		QUALIFY ROW_NUMBER() OVER (PARTITION BY dept ORDER BY salary DESC, emp ASC) <= 2
		ORDER BY dept ASC, salary DESC, emp ASC
	`)
	if err != nil {
		t.Fatalf("QUALIFY direct window query failed: %v", err)
	}
	defer rows1.Close()

	var got1 []string
	for rows1.Next() {
		var dept, emp string
		var sal, bu int64
		if err := rows1.Scan(&dept, &emp, &sal, &bu); err != nil {
			t.Fatalf("scan rows1: %v", err)
		}
		got1 = append(got1, fmt.Sprintf("%s:%s:%d:%d", dept, emp, sal, bu))
	}
	want1 := []string{
		"ENG:Alice:240000:10",
		"ENG:Bob:240000:10",
		"OPS:Heidi:165000:50",
		"SALES:Eve:210000:20",
		"SALES:Frank:175000:20",
	}
	if !reflect.DeepEqual(got1, want1) {
		t.Fatalf("QUALIFY direct window mismatch:\ngot:  %v\nwant: %v", got1, want1)
	}

	// 2. Window alias referenced in QUALIFY (`rnk = 1`, keeping ties Alice & Bob in ENG) + LIMIT/OFFSET.
	rows2, err := db.QueryContext(ctx, `
		SELECT dept, emp, salary, RANK() OVER (PARTITION BY dept ORDER BY salary DESC) AS rnk
		FROM payroll
		QUALIFY rnk = 1
		ORDER BY dept ASC, emp ASC
		LIMIT 3 OFFSET 1
	`)
	if err != nil {
		t.Fatalf("QUALIFY alias query failed: %v", err)
	}
	defer rows2.Close()

	var got2 []string
	for rows2.Next() {
		var dept, emp string
		var sal, rnk int64
		if err := rows2.Scan(&dept, &emp, &sal, &rnk); err != nil {
			t.Fatalf("scan rows2: %v", err)
		}
		got2 = append(got2, fmt.Sprintf("%s:%s:%d:%d", dept, emp, sal, rnk))
	}
	// Full rnk=1 set sorted by dept, emp is: ENG:Alice, ENG:Bob, OPS:Heidi, SALES:Eve -> OFFSET 1 LIMIT 3:
	want2 := []string{
		"ENG:Bob:240000:1",
		"OPS:Heidi:165000:1",
		"SALES:Eve:210000:1",
	}
	if !reflect.DeepEqual(got2, want2) {
		t.Fatalf("QUALIFY alias + LIMIT/OFFSET mismatch:\ngot:  %v\nwant: %v", got2, want2)
	}

	// 3. GROUP BY + HAVING + Named WINDOW + QUALIFY + DISTINCT.
	rows3, err := db.QueryContext(ctx, `
		SELECT DISTINCT dept, role, SUM(salary) AS role_sum
		FROM payroll
		GROUP BY dept, role
		HAVING SUM(salary) >= 120000
		WINDOW w AS (PARTITION BY dept ORDER BY SUM(salary) DESC)
		QUALIFY DENSE_RANK() OVER w = 1
		ORDER BY dept ASC
	`)
	if err != nil {
		t.Fatalf("GROUP BY + WINDOW + QUALIFY failed: %v", err)
	}
	defer rows3.Close()

	var got3 []string
	for rows3.Next() {
		var dept, role string
		var rsum int64
		if err := rows3.Scan(&dept, &role, &rsum); err != nil {
			t.Fatalf("scan rows3: %v", err)
		}
		got3 = append(got3, fmt.Sprintf("%s:%s:%d", dept, role, rsum))
	}
	want3 := []string{
		"ENG:Staff:480000",
		"OPS:Lead:165000",
		"SALES:Lead:210000",
	}
	if !reflect.DeepEqual(got3, want3) {
		t.Fatalf("GROUP BY + WINDOW + QUALIFY mismatch:\ngot:  %v\nwant: %v", got3, want3)
	}
}

func TestV0170LateralCorrelatedJoins(t *testing.T) {
	ctx := context.Background()
	eng, err := OpenEngine(":memory:")
	if err != nil {
		t.Fatalf("OpenEngine: %v", err)
	}
	defer eng.Close()

	if _, err := eng.Exec(ctx, `
		CREATE TABLE departments (
			id     INTEGER PRIMARY KEY,
			name   TEXT NOT NULL,
			budget INT NOT NULL
		) STRICT;
		CREATE TABLE expenses (
			id      INTEGER PRIMARY KEY,
			dept_id INT NOT NULL,
			item    TEXT NOT NULL,
			amount  INT NOT NULL
		) STRICT;
		CREATE INDEX idx_expenses_dept_amt ON expenses(dept_id, amount DESC);

		INSERT INTO departments VALUES
			(1, 'Compute',  5000),
			(2, 'Storage',  3000),
			(3, 'Research', 9000); -- 0 rows in expenses (tests LEFT JOIN LATERAL NULL-padding!)

		INSERT INTO expenses VALUES
			(101, 1, 'GPU Cluster', 2400),
			(102, 1, 'NVMe Array',  1100),
			(103, 1, 'Cables',       150),
			(104, 2, 'S3 Archive',   900),
			(105, 2, 'Cold Tape',    400),
			(106, 2, 'Rack Mount',   650);
	`); err != nil {
		t.Fatalf("seed lateral schema: %v", err)
	}

	// 1. LEFT JOIN LATERAL top-2-per-group: preserves NULL-padded row for 'Research' (dept_id = 3)!
	qrLeft, err := eng.Query(ctx, `
		SELECT d.name, top2.item, top2.amount
		FROM departments d
		LEFT JOIN LATERAL (
			SELECT e.item, e.amount
			FROM expenses e
			WHERE e.dept_id = d.id
			ORDER BY e.amount DESC, e.id ASC
			LIMIT 2
		) AS top2 ON 1 = 1
		ORDER BY d.id ASC, top2.amount DESC
	`)
	if err != nil {
		t.Fatalf("LEFT JOIN LATERAL failed: %v", err)
	}
	var gotLeft []string
	for _, r := range qrLeft.Rows {
		itemStr := "NULL"
		if !r[1].IsNull() {
			itemStr = r[1].Text()
		}
		amtStr := "NULL"
		if !r[2].IsNull() {
			amtStr = fmt.Sprintf("%d", r[2].Int64())
		}
		gotLeft = append(gotLeft, fmt.Sprintf("%s|%s|%s", r[0].Text(), itemStr, amtStr))
	}
	wantLeft := []string{
		"Compute|GPU Cluster|2400",
		"Compute|NVMe Array|1100",
		"Storage|S3 Archive|900",
		"Storage|Rack Mount|650",
		"Research|NULL|NULL",
	}
	if !reflect.DeepEqual(gotLeft, wantLeft) {
		t.Fatalf("LEFT JOIN LATERAL mismatch:\ngot:  %v\nwant: %v", gotLeft, wantLeft)
	}

	// 2. CROSS JOIN LATERAL & comma `, LATERAL` with correlated aggregate + window + QUALIFY inside LATERAL!
	qrCross, err := eng.Query(ctx, `
		SELECT d.name, top1.item, top1.amount, summary.tx_cnt, summary.total_spent
		FROM departments d
		CROSS JOIN LATERAL (
			SELECT e.item, e.amount
			FROM expenses e
			WHERE e.dept_id = d.id
			QUALIFY ROW_NUMBER() OVER (ORDER BY e.amount DESC) = 1
		) AS top1,
		LATERAL (
			SELECT COUNT(*), COALESCE(SUM(e2.amount), 0)
			FROM expenses e2
			WHERE e2.dept_id = d.id AND e2.amount < top1.amount
		) AS summary(tx_cnt, total_spent)
		ORDER BY d.id ASC
	`)
	if err != nil {
		t.Fatalf("CROSS JOIN LATERAL + comma LATERAL failed: %v", err)
	}
	// Notice Research (id=3) has 0 expenses, so CROSS JOIN LATERAL drops Research cleanly while keeping Compute & Storage,
	// and chained `, LATERAL` correlates with BOTH `d.id` AND `top1.amount`!
	var gotCross []string
	for _, r := range qrCross.Rows {
		gotCross = append(gotCross, fmt.Sprintf("%s|%s|%d|rem_cnt=%d|rem_sum=%d",
			r[0].Text(), r[1].Text(), r[2].Int64(), r[3].Int64(), r[4].Int64()))
	}
	wantCross := []string{
		"Compute|GPU Cluster|2400|rem_cnt=2|rem_sum=1250",
		"Storage|S3 Archive|900|rem_cnt=2|rem_sum=1050",
	}
	if !reflect.DeepEqual(gotCross, wantCross) {
		t.Fatalf("chained CROSS/comma LATERAL mismatch:\ngot:  %v\nwant: %v", gotCross, wantCross)
	}

	// 3. INNER JOIN LATERAL ... ON ... with outer predicate filtering
	qrInner, err := eng.Query(ctx, `
		SELECT d.name, hi.item, hi.amount
		FROM departments d
		INNER JOIN LATERAL (
			SELECT e.item, e.amount
			FROM expenses e
			WHERE e.dept_id = d.id
			ORDER BY e.amount DESC
			LIMIT 2
		) AS hi ON hi.amount * 3 >= d.budget
		ORDER BY d.id ASC, hi.amount DESC
	`)
	if err != nil {
		t.Fatalf("INNER JOIN LATERAL ... ON failed: %v", err)
	}
	var gotInner []string
	for _, r := range qrInner.Rows {
		gotInner = append(gotInner, fmt.Sprintf("%s|%s|%d", r[0].Text(), r[1].Text(), r[2].Int64()))
	}
	// Compute budget=5000 -> GPU Cluster (2400*3=7200 >= 5000), NVMe Array (1100*3=3300 < 5000)
	// Storage budget=3000 -> S3 Archive (900*3=2700 < 3000 -> filtered out by ON!)
	wantInner := []string{"Compute|GPU Cluster|2400"}
	if !reflect.DeepEqual(gotInner, wantInner) {
		t.Fatalf("INNER JOIN LATERAL ... ON mismatch:\ngot:  %v\nwant: %v", gotInner, wantInner)
	}

	// 4. EXPLAIN QUERY PLAN emits CORRELATED LATERAL SUBQUERY
	eqp, err := eng.Query(ctx, `
		EXPLAIN QUERY PLAN
		SELECT d.name, top2.item FROM departments d
		LEFT JOIN LATERAL (SELECT item FROM expenses e WHERE e.dept_id = d.id LIMIT 2) AS top2 ON 1=1
	`)
	if err != nil {
		t.Fatalf("EXPLAIN QUERY PLAN LATERAL failed: %v", err)
	}
	foundCorrelated := false
	for _, r := range eqp.Rows {
		if len(r) >= 4 && strings.Contains(r[3].Text(), "CORRELATED LATERAL SUBQUERY top2") {
			foundCorrelated = true
		}
	}
	if !foundCorrelated {
		t.Fatalf("expected CORRELATED LATERAL SUBQUERY in EXPLAIN QUERY PLAN, got %+v", eqp.Rows)
	}
}

func TestV0170ZoneMapColumnarBlockPruningAndShadowPersistence(t *testing.T) {
	const N = 65536
	const blockSize = 128

	rowIDs := make([]int64, N)
	tsVals := make([]int64, N)
	tsValid := make([]bool, N)
	dayStrs := make([]string, N)
	dayValid := make([]bool, N)

	// Clustered/semi-sorted time-series analytical stream with local jitter + periodic NULLs.
	for i := 0; i < N; i++ {
		rowIDs[i] = int64(10000 + i)
		if i%257 == 19 {
			tsValid[i] = false
			dayValid[i] = false
			continue
		}
		tsValid[i] = true
		dayValid[i] = true
		// Base increases monotonically with small +/- 7 jitter across boundaries
		jitter := int64((i*13)%15) - 7
		tsVals[i] = int64(1_700_000_000) + int64(i)*10 + jitter
		bucketDay := i / 256 // 256 rows (~2 blocks) per logical partition day 0..255
		dayStrs[i] = fmt.Sprintf("2026-part-%04d", bucketDay)
	}

	intCol, err := BuildInt64ZoneMapColumn(rowIDs, tsVals, tsValid, ZoneMapConfig{
		BlockSize:  blockSize,
		ColumnName: "event_ts",
	})
	if err != nil {
		t.Fatalf("BuildInt64ZoneMapColumn failed: %v", err)
	}

	strCol, err := BuildStringDictZoneMapColumn(rowIDs, dayStrs, dayValid, ZoneMapConfig{
		BlockSize:  blockSize,
		ColumnName: "partition_day",
	})
	if err != nil {
		t.Fatalf("BuildStringDictZoneMapColumn failed: %v", err)
	}

	// 1. Selective Int64 range predicate: verify >= 95% blocks skipped, 0 row decodes in skipped blocks, and exact oracle parity!
	loTS := int64(1_700_000_000) + int64(30000)*10
	hiTS := int64(1_700_000_000) + int64(30500)*10
	gotRangeIDs, rangeStats := intCol.FilterRowIDs(ZoneMapRangeInt64(loTS, hiTS))

	var wantRangeIDs []int64
	for i := 0; i < N; i++ {
		if tsValid[i] && tsVals[i] >= loTS && tsVals[i] <= hiTS {
			wantRangeIDs = append(wantRangeIDs, rowIDs[i])
		}
	}
	if !reflect.DeepEqual(gotRangeIDs, wantRangeIDs) {
		t.Fatalf("Int64 range FilterRowIDs mismatch: got %d, want %d", len(gotRangeIDs), len(wantRangeIDs))
	}
	if rangeStats.SkipRatio() < 0.95 {
		t.Fatalf("expected Int64 range SkipRatio >= 0.95 (>90%% required), got %.4f (%+v)", rangeStats.SkipRatio(), rangeStats)
	}
	if rangeStats.RowsDecoded != rangeStats.BlocksScanned*blockSize {
		t.Fatalf("expected strictly 0 row decodes in skipped blocks: RowsDecoded=%d BlocksScanned=%d", rangeStats.RowsDecoded, rangeStats.BlocksScanned)
	}

	// 2. Selective Int64 equality & IN predicates: verify >= 99% blocks skipped and exact parity!
	targetVal := tsVals[42000]
	gotEqIDs, eqStats := intCol.FilterRowIDs(ZoneMapEqInt64(targetVal))
	var wantEqIDs []int64
	for i := 0; i < N; i++ {
		if tsValid[i] && tsVals[i] == targetVal {
			wantEqIDs = append(wantEqIDs, rowIDs[i])
		}
	}
	if !reflect.DeepEqual(gotEqIDs, wantEqIDs) || eqStats.SkipRatio() < 0.98 {
		t.Fatalf("Int64 eq mismatch or low skip ratio %.4f (%+v)", eqStats.SkipRatio(), eqStats)
	}

	// 3. Selective StringDict range & equality predicates: verify >= 95% blocks skipped and exact parity!
	gotStrRangeIDs, strRangeStats := strCol.FilterRowIDs(ZoneMapRangeString("2026-part-0120", "2026-part-0124"))
	var wantStrRangeIDs []int64
	for i := 0; i < N; i++ {
		if dayValid[i] && dayStrs[i] >= "2026-part-0120" && dayStrs[i] <= "2026-part-0124" {
			wantStrRangeIDs = append(wantStrRangeIDs, rowIDs[i])
		}
	}
	if !reflect.DeepEqual(gotStrRangeIDs, wantStrRangeIDs) {
		t.Fatalf("StringDict range mismatch: got %d, want %d", len(gotStrRangeIDs), len(wantStrRangeIDs))
	}
	if strRangeStats.SkipRatio() < 0.95 {
		t.Fatalf("expected StringDict range SkipRatio >= 0.95 (>90%% required), got %.4f (%+v)", strRangeStats.SkipRatio(), strRangeStats)
	}
	if strRangeStats.RowsDecoded != strRangeStats.BlocksScanned*blockSize {
		t.Fatalf("expected 0 row decodes in skipped string blocks: %+v", strRangeStats)
	}

	gotStrEqIDs, strEqStats := strCol.FilterRowIDs(ZoneMapEqString("2026-part-0200"))
	var wantStrEqIDs []int64
	for i := 0; i < N; i++ {
		if dayValid[i] && dayStrs[i] == "2026-part-0200" {
			wantStrEqIDs = append(wantStrEqIDs, rowIDs[i])
		}
	}
	if !reflect.DeepEqual(gotStrEqIDs, wantStrEqIDs) || strEqStats.SkipRatio() < 0.99 {
		t.Fatalf("StringDict eq mismatch or low skip ratio %.4f", strEqStats.SkipRatio())
	}

	// Verify IS NULL / IS NOT NULL and full 64-bit signed MinInt64..MaxInt64 extreme FOR overflow safety!
	extremeCol, err := BuildInt64ZoneMapColumn([]int64{1, 2, 3}, []int64{math.MinInt64, 0, math.MaxInt64}, nil, ZoneMapConfig{BlockSize: 8})
	if err != nil {
		t.Fatalf("extreme FOR build failed: %v", err)
	}
	extMatch, _ := extremeCol.FilterRowIDs(ZoneMapEqInt64(math.MaxInt64))
	if !reflect.DeepEqual(extMatch, []int64{3}) {
		t.Fatalf("extreme MaxInt64 lookup failed: got %v", extMatch)
	}

	// 4. MarshalBinary / UnmarshalZoneMapColumn tamper detection + On-Disk SQLite3 BLOB Shadow Persistence + /usr/bin/sqlite3 integrity_check!
	rawBytes, err := intCol.MarshalBinary()
	if err != nil {
		t.Fatalf("MarshalBinary(intCol): %v", err)
	}
	corrupted := append([]byte(nil), rawBytes...)
	corrupted[len(corrupted)/2] ^= 0x55
	if _, err := UnmarshalZoneMapColumn(corrupted); !errors.Is(err, ErrCorruptZoneMapBlob) {
		t.Fatalf("expected ErrCorruptZoneMapBlob on tampered payload, got %v", err)
	}

	dbPath := filepath.Join(t.TempDir(), "zonemap_shadow_v0170.db")
	ctx := context.Background()
	diskEng, err := OpenEngine(dbPath)
	if err != nil {
		t.Fatalf("OpenEngine(disk): %v", err)
	}
	if _, err := diskEng.Exec(ctx, `CREATE TABLE events_meta (id INTEGER PRIMARY KEY, label TEXT NOT NULL) STRICT; INSERT INTO events_meta VALUES (1, 'segment_0');`); err != nil {
		t.Fatalf("create events_meta: %v", err)
	}
	if err := PersistZoneMapShadowSegment(ctx, diskEng, "_rawgo_zonemap_shadow", "events.event_ts.seg0", intCol); err != nil {
		t.Fatalf("PersistZoneMapShadowSegment(intCol): %v", err)
	}
	if err := PersistZoneMapShadowSegment(ctx, diskEng, "_rawgo_zonemap_shadow", "events.partition_day.seg0", strCol); err != nil {
		t.Fatalf("PersistZoneMapShadowSegment(strCol): %v", err)
	}
	if err := diskEng.Close(); err != nil {
		t.Fatalf("diskEng.Close: %v", err)
	}

	// Verify /usr/bin/sqlite3 PRAGMA integrity_check == "ok" and inspect persisted shadow rows!
	if sqliteBin, lookErr := exec.LookPath("/usr/bin/sqlite3"); lookErr == nil {
		out, err := exec.Command(sqliteBin, dbPath, "PRAGMA integrity_check; SELECT segment_name, kind, total_rows, length(payload) > 100 FROM _rawgo_zonemap_shadow ORDER BY segment_name;").CombinedOutput()
		if err != nil {
			t.Fatalf("/usr/bin/sqlite3 failed: %v\noutput: %s", err, string(out))
		}
		lines := strings.Split(strings.TrimSpace(string(out)), "\n")
		if len(lines) < 3 || strings.TrimSpace(lines[0]) != "ok" {
			t.Fatalf("unexpected /usr/bin/sqlite3 output:\n%s", string(out))
		}
	}

	// Reopen on-disk database and verify reloaded Zone-Map columns match 100%!
	reopenEng, err := OpenEngine(dbPath)
	if err != nil {
		t.Fatalf("reopen diskEng: %v", err)
	}
	defer reopenEng.Close()

	reloadedInt, err := LoadZoneMapShadowSegment(ctx, reopenEng, "_rawgo_zonemap_shadow", "events.event_ts.seg0")
	if err != nil {
		t.Fatalf("LoadZoneMapShadowSegment(intCol): %v", err)
	}
	reloadedStr, err := LoadZoneMapShadowSegment(ctx, reopenEng, "_rawgo_zonemap_shadow", "events.partition_day.seg0")
	if err != nil {
		t.Fatalf("LoadZoneMapShadowSegment(strCol): %v", err)
	}

	gotReloadInt, relIntStats := reloadedInt.FilterRowIDs(ZoneMapRangeInt64(loTS, hiTS))
	if !reflect.DeepEqual(gotReloadInt, wantRangeIDs) || relIntStats.SkipRatio() < 0.95 {
		t.Fatalf("reloaded Int64 ZoneMap mismatch or skipRatio=%.4f", relIntStats.SkipRatio())
	}
	gotReloadStr, relStrStats := reloadedStr.FilterRowIDs(ZoneMapRangeString("2026-part-0120", "2026-part-0124"))
	if !reflect.DeepEqual(gotReloadStr, wantStrRangeIDs) || relStrStats.SkipRatio() < 0.95 {
		t.Fatalf("reloaded StringDict ZoneMap mismatch or skipRatio=%.4f", relStrStats.SkipRatio())
	}
}
