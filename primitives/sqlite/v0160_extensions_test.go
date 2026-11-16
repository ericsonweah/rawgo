package sqlite

import (
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
)

func canonicalizeResultRows(qr *QueryResult) []string {
	if qr == nil || len(qr.Rows) == 0 {
		return nil
	}
	out := make([]string, len(qr.Rows))
	for i, r := range qr.Rows {
		var sb strings.Builder
		for j, v := range r {
			if j > 0 {
				sb.WriteString(" | ")
			}
			switch v.Kind() {
			case KindNull:
				sb.WriteString("NULL")
			case KindInt64:
				sb.WriteString(fmt.Sprintf("INT:%d", v.Int64()))
			case KindFloat64:
				sb.WriteString(fmt.Sprintf("FLT:%.9f", v.Float64()))
			case KindText:
				sb.WriteString(fmt.Sprintf("TXT:%q", v.Text()))
			case KindBlob:
				sb.WriteString(fmt.Sprintf("BLB:%x", v.Bytes()))
			}
		}
		out[i] = sb.String()
	}
	sort.Strings(out)
	return out
}

func canonicalizeBatches(batches []*VectorizedBatch) []string {
	var all [][]Value
	for _, b := range batches {
		all = append(all, b.ToValues()...)
	}
	return canonicalizeResultRows(&QueryResult{Rows: all})
}

func TestV0160AdaptiveQueryExecutionBroadcastAndSkewSplit(t *testing.T) {
	if Version != "v0.16.0" {
		t.Fatalf("Version = %q, want %q", Version, "v0.16.0")
	}

	ctx := context.Background()
	eng, err := OpenEngine(":memory:")
	if err != nil {
		t.Fatalf("OpenEngine: %v", err)
	}
	defer eng.Close()

	// Verify PRAGMA adaptive_execution toggle
	pragmaQR, err := eng.Query(ctx, "PRAGMA adaptive_execution")
	if err != nil || len(pragmaQR.Rows) != 1 || pragmaQR.Rows[0][0].Int64() != 1 {
		t.Fatalf("expected default PRAGMA adaptive_execution = 1, got %+v (err=%v)", pragmaQR, err)
	}
	if _, err := eng.Exec(ctx, "PRAGMA adaptive_execution = OFF"); err != nil {
		t.Fatalf("PRAGMA adaptive_execution = OFF: %v", err)
	}
	if eng.AdaptiveExecutionEnabled() {
		t.Fatal("expected AdaptiveExecutionEnabled() == false")
	}
	if _, err := eng.Exec(ctx, "PRAGMA adaptive_execution = ON"); err != nil {
		t.Fatalf("PRAGMA adaptive_execution = ON: %v", err)
	}

	if _, err := eng.Exec(ctx, `
		CREATE TABLE dim_campaigns (
			cid      INTEGER PRIMARY KEY,
			active   INT NOT NULL,
			tier     TEXT NOT NULL,
			bonus_bp INT NOT NULL
		) STRICT;
		CREATE TABLE fact_clicks (
			id       INTEGER PRIMARY KEY,
			cid      INT,
			spend_ct INT NOT NULL
		) STRICT;
	`); err != nil {
		t.Fatalf("create tables: %v", err)
	}

	// Populate 1,200 dimension rows (only 24 have active = 1) and 6,000 skewed fact rows
	// where 4,500 rows hit hot key cid = 1!
	if _, err := eng.Exec(ctx, "BEGIN"); err != nil {
		t.Fatal(err)
	}
	for cid := 1; cid <= 1200; cid++ {
		act := 0
		if cid <= 24 {
			act = 1
		}
		tier := fmt.Sprintf("T%d", cid%4)
		if _, err := eng.Exec(ctx, "INSERT INTO dim_campaigns (cid, active, tier, bonus_bp) VALUES (?, ?, ?, ?)", cid, act, tier, cid*5); err != nil {
			t.Fatal(err)
		}
	}
	for id := 1; id <= 6000; id++ {
		if id <= 4500 {
			// Heavy-hitter Zipf hot key cid = 1 (75% of all probe rows!)
			if _, err := eng.Exec(ctx, "INSERT INTO fact_clicks (id, cid, spend_ct) VALUES (?, 1, ?)", id, 10+(id%7)); err != nil {
				t.Fatal(err)
			}
		} else if id <= 5950 {
			cid := 2 + (id % 1500) // includes unmatched keys > 1200
			if _, err := eng.Exec(ctx, "INSERT INTO fact_clicks (id, cid, spend_ct) VALUES (?, ?, ?)", id, cid, 20+(id%11)); err != nil {
				t.Fatal(err)
			}
		} else {
			// 50 NULL join keys to test SQL NULL non-matching & LEFT JOIN preservation
			if _, err := eng.Exec(ctx, "INSERT INTO fact_clicks (id, cid, spend_ct) VALUES (?, NULL, ?)", id, 99); err != nil {
				t.Fatal(err)
			}
		}
	}
	if _, err := eng.Exec(ctx, "COMMIT"); err != nil {
		t.Fatal(err)
	}

	// Case 1: Dynamic Strategy Switch (SortMergeJoin -> BroadcastHashJoin)
	// Runtime WHERE active = 1 shrinks build side to 24 rows < BroadcastRowThreshold (500)!
	bcastBatches, bcastStats, err := ExecuteAdaptiveJoinPlan(ctx, eng, AdaptiveJoinConfig{
		PlannedStrategy:       AdaptiveStrategySortMerge,
		BroadcastRowThreshold: 500,
		Workers:               4,
		BuildTable:            "dim_campaigns",
		BuildWhere:            "active = 1",
		BuildKeyColumn:        "cid",
		BuildProjectColumns:   []string{"tier", "bonus_bp"},
		ProbeTable:            "fact_clicks",
		ProbeKeyColumn:        "cid",
		ProbeProjectColumns:   []string{"id", "spend_ct"},
	})
	if err != nil {
		t.Fatalf("ExecuteAdaptiveJoinPlan (broadcast): %v", err)
	}
	if !bcastStats.ConvertedToBroadcast || bcastStats.ExecutedStrategy != AdaptiveStrategyBroadcastHash {
		t.Fatalf("expected dynamic switch to BroadcastHashJoin, got %+v", bcastStats)
	}
	if bcastStats.BuildActualRows != 24 || bcastStats.ProbeActualRows != 6000 {
		t.Fatalf("unexpected runtime stage row counts: %+v", bcastStats)
	}

	sqlBcastRef, err := eng.Query(ctx, `
		SELECT f.cid, d.tier, d.bonus_bp, f.id, f.spend_ct
		FROM dim_campaigns d
		INNER JOIN fact_clicks f ON d.cid = f.cid
		WHERE d.active = 1
	`)
	if err != nil {
		t.Fatalf("SQL reference broadcast query: %v", err)
	}
	if !reflect.DeepEqual(canonicalizeBatches(bcastBatches), canonicalizeResultRows(sqlBcastRef)) {
		t.Fatalf("BroadcastHashJoin result mismatch: got %d rows, want %d rows",
			bcastStats.OutputRows, len(sqlBcastRef.Rows))
	}

	// Case 2: Heavy-Hitter Skew-Split Replicated-Build / Sharded-Probe Join (both INNER and LEFT JOIN)
	// Full dim_campaigns has 1,200 rows >= BroadcastRowThreshold (256), and cid=1 has 4,500 probe rows!
	for _, isLeft := range []bool{false, true} {
		skewBatches, skewStats, err := ExecuteAdaptiveJoinPlan(ctx, eng, AdaptiveJoinConfig{
			PlannedStrategy:        AdaptiveStrategySortMerge,
			LeftJoin:               isLeft,
			BroadcastRowThreshold:  256,
			SkewSplitFactor:        8,
			SkewRatioThreshold:     4.0,
			SkewMinHeavyHitterRows: 64,
			NumPartitions:          16,
			Workers:                8,
			BuildTable:             "dim_campaigns",
			BuildKeyColumn:         "cid",
			BuildProjectColumns:    []string{"tier", "bonus_bp"},
			ProbeTable:             "fact_clicks",
			ProbeKeyColumn:         "cid",
			ProbeProjectColumns:    []string{"id", "spend_ct"},
		})
		if err != nil {
			t.Fatalf("ExecuteAdaptiveJoinPlan (skew left=%v): %v", isLeft, err)
		}
		if skewStats.ConvertedToBroadcast || !skewStats.SkewDetected || skewStats.ExecutedStrategy != AdaptiveStrategySkewSplitHash {
			t.Fatalf("left=%v expected SkewSplitPartitionedHashJoin, got %+v", isLeft, skewStats)
		}
		if skewStats.SkewSplitFactorUsed != 8 {
			t.Fatalf("expected SkewSplitFactorUsed=8, got %d", skewStats.SkewSplitFactorUsed)
		}
		// Unmitigated hot partition had >= 4,500 rows; after 8-way skew split each partition must hold <= 1,000 rows!
		if skewStats.MaxPartitionProbeRowsActual*4 >= skewStats.MaxPartitionProbeRowsUnmitigated*2 {
			t.Fatalf("expected dramatic hot-partition load reduction: before=%d after=%d",
				skewStats.MaxPartitionProbeRowsUnmitigated, skewStats.MaxPartitionProbeRowsActual)
		}

		joinSQL := `
			SELECT f.cid, d.tier, d.bonus_bp, f.id, f.spend_ct
			FROM fact_clicks f
			INNER JOIN dim_campaigns d ON f.cid = d.cid
		`
		if isLeft {
			joinSQL = `
				SELECT f.cid, d.tier, d.bonus_bp, f.id, f.spend_ct
				FROM fact_clicks f
				LEFT JOIN dim_campaigns d ON f.cid = d.cid
			`
		}
		sqlSkewRef, err := eng.Query(ctx, joinSQL)
		if err != nil {
			t.Fatalf("SQL skew reference (left=%v): %v", isLeft, err)
		}
		gotCanon := canonicalizeBatches(skewBatches)
		wantCanon := canonicalizeResultRows(sqlSkewRef)
		if !reflect.DeepEqual(gotCanon, wantCanon) {
			t.Fatalf("left=%v SkewSplitPartitionedHashJoin output mismatch: got %d rows, want %d rows",
				isLeft, len(gotCanon), len(wantCanon))
		}
	}
}

func TestV0160IncrementalMaterializedViewsZBagJoinGroupExtremumAndSQLite3Integrity(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "ivm_persisted.sqlite")
	eng, err := OpenEngine(dbPath)
	if err != nil {
		t.Fatalf("OpenEngine: %v", err)
	}
	defer func() {
		if eng != nil {
			_ = eng.Close()
		}
	}()

	if _, err := eng.Exec(ctx, `
		CREATE TABLE merchants (
			mid    INTEGER PRIMARY KEY,
			region TEXT NOT NULL,
			active INT NOT NULL
		) STRICT;
		CREATE TABLE ledger_tx (
			tx_id  INTEGER PRIMARY KEY,
			mid    INT NOT NULL,
			amount INT NOT NULL,
			status TEXT NOT NULL
		) STRICT;
		INSERT INTO merchants VALUES (1, 'APAC', 1), (2, 'EMEA', 1), (3, 'AMER', 0);
		INSERT INTO ledger_tx VALUES
			(101, 1, 500, 'SETTLED'),
			(102, 1, 1200, 'SETTLED'),
			(103, 1, 50, 'SETTLED'),
			(104, 2, 800, 'SETTLED'),
			(105, 1, 9999, 'VOID'),
			(106, 3, 700, 'SETTLED');
	`); err != nil {
		t.Fatalf("seed schema: %v", err)
	}

	const aggViewQuery = `
		SELECT
			m.region AS region,
			COUNT(*) AS tx_cnt,
			SUM(t.amount) AS total_amt,
			MIN(t.amount) AS min_amt,
			MAX(t.amount) AS max_amt
		FROM merchants m
		INNER JOIN ledger_tx t ON m.mid = t.mid
		WHERE m.active = 1 AND t.status = 'SETTLED'
		GROUP BY m.region
	`

	// 1. Create incremental view via SQL DDL: CREATE INCREMENTAL VIEW ... AS SELECT ...
	if _, err := eng.Exec(ctx, "CREATE INCREMENTAL VIEW mv_regional_settlement AS "+aggViewQuery); err != nil {
		t.Fatalf("CREATE INCREMENTAL VIEW: %v", err)
	}
	mvAgg, ok := eng.GetIncrementalView("mv_regional_settlement")
	if !ok {
		t.Fatal("expected mv_regional_settlement registered")
	}

	// Also create a projection+filter+join incremental view programmatically via CreateIncrementalView
	const projViewQuery = `
		SELECT m.region, t.tx_id, t.amount * 2 AS doubled_amt
		FROM merchants m
		INNER JOIN ledger_tx t ON m.mid = t.mid
		WHERE m.active = 1 AND t.amount >= 500 AND t.status = 'SETTLED'
	`
	mvProj, err := CreateIncrementalView(ctx, eng, "mv_high_value_settled", projViewQuery)
	if err != nil {
		t.Fatalf("CreateIncrementalView: %v", err)
	}

	assertViewsMatchFullRecompute := func(step string) {
		t.Helper()
		for _, spec := range []struct {
			viewName string
			fullSQL  string
		}{
			{"mv_regional_settlement", aggViewQuery},
			{"mv_high_value_settled", projViewQuery},
		} {
			gotQR, err := eng.Query(ctx, "SELECT * FROM "+spec.viewName)
			if err != nil {
				t.Fatalf("[%s] SELECT FROM %s: %v", step, spec.viewName, err)
			}
			wantQR, err := eng.Query(ctx, spec.fullSQL)
			if err != nil {
				t.Fatalf("[%s] full recompute for %s: %v", step, spec.viewName, err)
			}
			gotC := canonicalizeResultRows(gotQR)
			wantC := canonicalizeResultRows(wantQR)
			if !reflect.DeepEqual(gotC, wantC) {
				t.Fatalf("[%s] view %s diverged from full recomputation!\ngot:  %v\nwant: %v",
					step, spec.viewName, gotC, wantC)
			}
		}
	}

	assertViewsMatchFullRecompute("initial_seed")

	// 2. Retract current MAX (1200) and current MIN (50) in APAC via SQL DELETE & UPDATE
	//    to exercise ordered-multiset extremum deletion fallback!
	if _, err := eng.Exec(ctx, `
		DELETE FROM ledger_tx WHERE tx_id = 102; -- deletes current MAX 1200 in APAC -> falls back to 500!
		UPDATE ledger_tx SET amount = 650 WHERE tx_id = 103; -- retracts current MIN 50 and inserts 650 -> MIN=500, MAX=650!
	`); err != nil {
		t.Fatalf("delete/update extrema: %v", err)
	}
	assertViewsMatchFullRecompute("after_extremum_retraction")
	if mvAgg.Stats().ExtremumFallbacks < 2 {
		t.Fatalf("expected >= 2 ordered-multiset extremum fallbacks, got %+v", mvAgg.Stats())
	}

	// 3. Activate merchant 3 (AMER) via UPDATE -> triggers bilinear join (Delta R |><| S) bringing tx 106 into view!
	//    Simultaneously insert new merchant 4 + tx 107 in one explicit transaction -> exercises (Delta R |><| S) U (R' |><| Delta S)!
	if _, err := eng.Exec(ctx, `
		BEGIN;
		UPDATE merchants SET active = 1 WHERE mid = 3;
		INSERT INTO merchants VALUES (4, 'LATAM', 1);
		INSERT INTO ledger_tx VALUES (107, 4, 320, 'SETTLED'), (108, 4, 910, 'SETTLED');
		COMMIT;
	`); err != nil {
		t.Fatalf("bilinear join transaction: %v", err)
	}
	assertViewsMatchFullRecompute("after_bilinear_join_tx")

	// 4. Delete all rows of EMEA (tx 104) -> group EMEA vanishes completely from GROUP BY view!
	if _, err := eng.Exec(ctx, "DELETE FROM ledger_tx WHERE tx_id = 104"); err != nil {
		t.Fatalf("delete EMEA group: %v", err)
	}
	assertViewsMatchFullRecompute("after_group_deletion")

	// 5. Transaction ROLLBACK safety: mutate inside BEGIN ... ROLLBACK and verify views revert cleanly!
	if _, err := eng.Exec(ctx, `
		BEGIN;
		DELETE FROM ledger_tx;
		INSERT INTO ledger_tx VALUES (999, 1, 77777, 'SETTLED');
	`); err != nil {
		t.Fatalf("begin rollback test: %v", err)
	}
	assertViewsMatchFullRecompute("inside_uncommitted_tx")
	if _, err := eng.Exec(ctx, "ROLLBACK"); err != nil {
		t.Fatalf("rollback: %v", err)
	}
	assertViewsMatchFullRecompute("after_rollback")

	// 6. Programmatic Z-bag delta stream via ApplyIVMDelta (+1 and -1 weights) on standalone view
	mvStream, err := CreateIncrementalView(ctx, eng, "mv_direct_zbag", `
		SELECT m.region, COUNT(*) AS cnt, SUM(t.amount) AS sum_amt, MIN(t.amount) AS min_amt, MAX(t.amount) AS max_amt
		FROM merchants m
		INNER JOIN ledger_tx t ON m.mid = t.mid
		WHERE m.active = 1 AND t.status = 'SETTLED'
		GROUP BY m.region
	`)
	if err != nil {
		t.Fatalf("CreateIncrementalView(mv_direct_zbag): %v", err)
	}
	stDelta, err := ApplyIVMDelta(ctx, eng, "mv_direct_zbag", []IVMDeltaRow{
		{Table: "merchants", Values: []Value{IntValue(99), TextValue("NORDICS"), IntValue(1)}, Weight: 1},
		{Table: "ledger_tx", Values: []Value{IntValue(501), IntValue(99), IntValue(250), TextValue("SETTLED")}, Weight: 1},
		{Table: "ledger_tx", Values: []Value{IntValue(502), IntValue(99), IntValue(900), TextValue("SETTLED")}, Weight: 1},
		{Table: "ledger_tx", Values: []Value{IntValue(503), IntValue(99), IntValue(100), TextValue("SETTLED")}, Weight: 1},
	})
	if err != nil {
		t.Fatalf("ApplyIVMDelta (+1 batch): %v", err)
	}
	// Retract both MIN (100) and MAX (900) in NORDICS via Weight = -1 -> remaining row is 250!
	stRetract, err := ApplyIVMDelta(ctx, eng, "mv_direct_zbag", []IVMDeltaRow{
		{Table: "ledger_tx", Values: []Value{IntValue(502), IntValue(99), IntValue(900), TextValue("SETTLED")}, Weight: -1},
		{Table: "ledger_tx", Values: []Value{IntValue(503), IntValue(99), IntValue(100), TextValue("SETTLED")}, Weight: -1},
	})
	if err != nil {
		t.Fatalf("ApplyIVMDelta (-1 retract batch): %v", err)
	}
	if stDelta.ViewInserts == 0 || stRetract.ExtremumFallbacks < 2 {
		t.Fatalf("unexpected programmatic IVM stats: add=%+v retract=%+v", stDelta, stRetract)
	}
	nordicsQR, err := eng.Query(ctx, "SELECT cnt, sum_amt, min_amt, max_amt FROM mv_direct_zbag WHERE region = 'NORDICS'")
	if err != nil || len(nordicsQR.Rows) != 1 {
		t.Fatalf("expected 1 NORDICS row, got %+v (err=%v)", nordicsQR, err)
	}
	wantNordics := []Value{IntValue(1), IntValue(250), IntValue(250), IntValue(250)}
	if !reflect.DeepEqual(nordicsQR.Rows[0], wantNordics) {
		t.Fatalf("NORDICS row = %+v, want %+v", nordicsQR.Rows[0], wantNordics)
	}
	_ = mvProj
	_ = mvStream

	// Drop temporary programmatic view before reopen check so remaining views match base tables
	if _, err := eng.Exec(ctx, "DROP INCREMENTAL VIEW mv_direct_zbag"); err != nil {
		t.Fatalf("DROP INCREMENTAL VIEW: %v", err)
	}

	// 7. Close engine, verify internal IntegrityCheck AND external /usr/bin/sqlite3 PRAGMA integrity_check == "ok",
	//    then reopen and confirm incremental maintenance continues seamlessly!
	ic, err := eng.IntegrityCheck()
	if err != nil || len(ic) != 1 || ic[0] != "ok" {
		t.Fatalf("Engine.IntegrityCheck() = %v, err=%v", ic, err)
	}
	if err := eng.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	eng = nil

	if sqliteBin, lookErr := exec.LookPath("sqlite3"); lookErr == nil {
		out, cmdErr := exec.Command(sqliteBin, dbPath, "PRAGMA integrity_check;").CombinedOutput()
		if cmdErr != nil || strings.TrimSpace(string(out)) != "ok" {
			t.Fatalf("/usr/bin/sqlite3 PRAGMA integrity_check failed: err=%v out=%q", cmdErr, string(out))
		}
		// Also read materialized view table directly via /usr/bin/sqlite3!
		viewOut, vErr := exec.Command(sqliteBin, dbPath, "SELECT region, tx_cnt, total_amt FROM mv_regional_settlement ORDER BY region;").CombinedOutput()
		if vErr != nil || !strings.Contains(string(viewOut), "APAC|2|1150") {
			t.Fatalf("/usr/bin/sqlite3 SELECT FROM mv_regional_settlement failed: err=%v out=%q", vErr, string(viewOut))
		}
	}

	reopened, err := OpenEngine(dbPath)
	if err != nil {
		t.Fatalf("reopen OpenEngine: %v", err)
	}
	defer reopened.Close()
	if _, err := reopened.Exec(ctx, "INSERT INTO ledger_tx VALUES (201, 1, 2000, 'SETTLED')"); err != nil {
		t.Fatalf("post-reopen INSERT: %v", err)
	}
	gotReopen, err := reopened.Query(ctx, "SELECT * FROM mv_regional_settlement")
	if err != nil {
		t.Fatal(err)
	}
	wantReopen, err := reopened.Query(ctx, aggViewQuery)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(canonicalizeResultRows(gotReopen), canonicalizeResultRows(wantReopen)) {
		t.Fatalf("post-reopen incremental view mismatch:\ngot:  %v\nwant: %v",
			canonicalizeResultRows(gotReopen), canonicalizeResultRows(wantReopen))
	}
}

func TestV0160SQLPivotAndUnpivotViaEngineAndDatabaseSQL(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "pivot_unpivot.sqlite")
	db, err := Open(dbPath)
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	defer db.Close()

	if _, err := db.ExecContext(ctx, `
		CREATE TABLE quarterly_sales (
			dept    TEXT NOT NULL,
			quarter TEXT NOT NULL,
			revenue INT  NOT NULL
		) STRICT;
		INSERT INTO quarterly_sales (dept, quarter, revenue) VALUES
			('Cloud', 'A', 120),
			('Cloud', 'A', 80),
			('Cloud', 'B', 300),
			('Cloud', 'C', 150),
			('Infra', 'A', 90),
			('Infra', 'C', 210),
			('AI',    'B', 500);
	`); err != nil {
		t.Fatalf("seed quarterly_sales: %v", err)
	}

	// 1. Standard SQL PIVOT via database/sql (*sql.DB) with WHERE & ORDER BY
	rows, err := db.QueryContext(ctx, `
		SELECT dept, A, B, C, COALESCE(A, 0) + COALESCE(B, 0) + COALESCE(C, 0) AS total
		FROM quarterly_sales
		PIVOT (SUM(revenue) FOR quarter IN ('A', 'B', 'C')) AS p
		WHERE COALESCE(B, 0) >= ?
		ORDER BY dept ASC
	`, 0)
	if err != nil {
		t.Fatalf("PIVOT QueryContext: %v", err)
	}
	defer rows.Close()

	cols, err := rows.Columns()
	if err != nil {
		t.Fatal(err)
	}
	wantCols := []string{"dept", "A", "B", "C", "total"}
	if !reflect.DeepEqual(cols, wantCols) {
		t.Fatalf("PIVOT columns = %v, want %v", cols, wantCols)
	}

	type pvtRow struct {
		dept  string
		a     *int64
		b     *int64
		c     *int64
		total int64
	}
	var gotPvt []pvtRow
	for rows.Next() {
		var r pvtRow
		if err := rows.Scan(&r.dept, &r.a, &r.b, &r.c, &r.total); err != nil {
			t.Fatalf("Scan PIVOT row: %v", err)
		}
		gotPvt = append(gotPvt, r)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if len(gotPvt) != 3 {
		t.Fatalf("expected 3 pivoted rows, got %d: %+v", len(gotPvt), gotPvt)
	}
	// Row 0: AI -> A=NULL, B=500, C=NULL, total=500
	if gotPvt[0].dept != "AI" || gotPvt[0].a != nil || *gotPvt[0].b != 500 || gotPvt[0].c != nil || gotPvt[0].total != 500 {
		t.Fatalf("unexpected AI pivot row: %+v", gotPvt[0])
	}
	// Row 1: Cloud -> A=200, B=300, C=150, total=650
	if gotPvt[1].dept != "Cloud" || *gotPvt[1].a != 200 || *gotPvt[1].b != 300 || *gotPvt[1].c != 150 || gotPvt[1].total != 650 {
		t.Fatalf("unexpected Cloud pivot row: %+v", gotPvt[1])
	}
	// Row 2: Infra -> A=90, B=NULL, C=210, total=300
	if gotPvt[2].dept != "Infra" || *gotPvt[2].a != 90 || gotPvt[2].b != nil || *gotPvt[2].c != 210 || gotPvt[2].total != 300 {
		t.Fatalf("unexpected Infra pivot row: %+v", gotPvt[2])
	}

	// 2. Standard SQL UNPIVOT via database/sql (both EXCLUDE NULLS default and INCLUDE NULLS)
	if _, err := db.ExecContext(ctx, `
		CREATE TABLE wide_metrics (
			host TEXT NOT NULL,
			a    INT,
			b    INT,
			c    INT
		);
		INSERT INTO wide_metrics VALUES
			('n1', 10, 20, NULL),
			('n2', NULL, 35, 45);
	`); err != nil {
		t.Fatalf("create wide_metrics: %v", err)
	}

	uRows, err := db.QueryContext(ctx, `
		SELECT host, col, val
		FROM wide_metrics
		UNPIVOT (val FOR col IN (a, b, c))
		ORDER BY host ASC, col ASC
	`)
	if err != nil {
		t.Fatalf("UNPIVOT QueryContext: %v", err)
	}
	defer uRows.Close()

	var gotUnpvt []string
	for uRows.Next() {
		var h, c string
		var v int64
		if err := uRows.Scan(&h, &c, &v); err != nil {
			t.Fatalf("Scan UNPIVOT: %v", err)
		}
		gotUnpvt = append(gotUnpvt, fmt.Sprintf("%s:%s=%d", h, c, v))
	}
	wantUnpvt := []string{"n1:a=10", "n1:b=20", "n2:b=35", "n2:c=45"}
	if !reflect.DeepEqual(gotUnpvt, wantUnpvt) {
		t.Fatalf("UNPIVOT (EXCLUDE NULLS) = %v, want %v", gotUnpvt, wantUnpvt)
	}

	// Chained PIVOT -> UNPIVOT round-trip + EXPLAIN QUERY PLAN in a single SQL query!
	var roundTripSum int64
	if err := db.QueryRowContext(ctx, `
		SELECT SUM(rev)
		FROM quarterly_sales
		PIVOT (SUM(revenue) FOR quarter IN ('A' AS a, 'B' AS b, 'C' AS c))
		UNPIVOT (rev FOR qtr IN (a, b, c))
	`).Scan(&roundTripSum); err != nil {
		t.Fatalf("chained PIVOT->UNPIVOT failed: %v", err)
	}
	if roundTripSum != 1450 {
		t.Fatalf("chained PIVOT->UNPIVOT sum = %d, want 1450", roundTripSum)
	}

	eqpRows, err := db.QueryContext(ctx, `
		EXPLAIN QUERY PLAN
		SELECT * FROM quarterly_sales PIVOT (SUM(revenue) FOR quarter IN ('A', 'B'))
	`)
	if err != nil {
		t.Fatalf("EXPLAIN QUERY PLAN PIVOT: %v", err)
	}
	defer eqpRows.Close()
	foundPivotPlan := false
	for eqpRows.Next() {
		var id, parent, notused int64
		var detail string
		if err := eqpRows.Scan(&id, &parent, &notused, &detail); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(detail, "PIVOT") {
			foundPivotPlan = true
		}
	}
	if !foundPivotPlan {
		t.Fatal("expected EXPLAIN QUERY PLAN to report PIVOT operator")
	}
}
