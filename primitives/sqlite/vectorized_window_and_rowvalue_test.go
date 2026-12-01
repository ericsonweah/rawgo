package sqlite

import (
	"context"
	"fmt"
	"math"
	"path/filepath"
	"strings"
	"testing"
)

func formatQueryRowsPipe(res *QueryResult) string {
	if res == nil || len(res.Rows) == 0 {
		return ""
	}
	var lines []string
	for _, row := range res.Rows {
		cells := make([]string, len(row))
		for i, v := range row {
			if v.IsNull() {
				cells[i] = "NULL"
			} else if v.Kind() == KindFloat64 {
				cells[i] = fmt.Sprintf("%.6f", v.Float64())
			} else {
				cells[i] = v.AsString()
			}
		}
		lines = append(lines, strings.Join(cells, "|"))
	}
	return strings.Join(lines, "\n")
}

// ============================================================================
// 1. Vectorized Columnar Batch Scan, Aggregation & Hash-Join (v0.13.0)
// ============================================================================

func TestV0130VectorizedBatchAPI_GroupByHashJoinAndZeroBoxing(t *testing.T) {
	if Version != "v0.17.0" {
		t.Fatalf("Version = %q, want %q", Version, "v0.17.0")
	}

	// 1. Validate VectorizedBatch & VectorColumn validity bitmaps across multiple 64-bit words.
	b := NewVectorizedBatch(150, []string{"id", "region", "amount"}, []VectorColumnKind{
		VectorColInt64,
		VectorColString,
		VectorColFloat64,
	})
	if b.ColumnIndex("REGION") != 1 || b.ColumnIndex("missing") != -1 {
		t.Fatalf("unexpected ColumnIndex resolution on VectorizedBatch")
	}
	validExpected := 0
	for r := 0; r < 130; r++ {
		b.Columns[0].Int64s[r] = int64(r + 1)
		b.Columns[0].SetValid(r)
		if r%7 == 0 {
			b.Columns[1].SetNull(r)
		} else {
			b.Columns[1].Strings[r] = fmt.Sprintf("reg-%d", r%5)
			b.Columns[1].SetValid(r)
			validExpected++
		}
		if r%11 == 0 {
			b.Columns[2].SetNull(r)
		} else {
			b.Columns[2].Float64s[r] = float64(r) * 1.5
			b.Columns[2].SetValid(r)
		}
	}
	b.RowCount = 130
	if got := b.Columns[1].ValidCount(b.RowCount); got != validExpected {
		t.Fatalf("ValidCount(130) = %d, want %d", got, validExpected)
	}
	mat := b.ToValues()
	if len(mat) != 130 || !mat[0][1].IsNull() || mat[1][1].Text() != "reg-1" {
		t.Fatalf("unexpected ToValues materialization: len=%d row0=%v row1=%v", len(mat), mat[0], mat[1])
	}

	// 2. Ungrouped ExecuteVectorizedAggregate including an all-NULL batch column.
	nullBatch := NewVectorizedBatch(8, []string{"k", "empty_col"}, []VectorColumnKind{VectorColInt64, VectorColInt64})
	for r := 0; r < 5; r++ {
		nullBatch.Columns[0].Int64s[r] = int64(r + 10)
		nullBatch.Columns[0].SetValid(r)
		nullBatch.Columns[1].SetNull(r)
	}
	nullBatch.RowCount = 5
	aggVals, err := ExecuteVectorizedAggregate([]*VectorizedBatch{nullBatch}, []VectorAggSpec{
		{Op: VectorAggCountStar},
		{Op: VectorAggCount, ColIdx: 1},
		{Op: VectorAggSum, ColIdx: 1},
		{Op: VectorAggTotal, ColIdx: 1},
		{Op: VectorAggAvg, ColIdx: 1},
		{Op: VectorAggMin, ColIdx: 1},
		{Op: VectorAggMax, ColIdx: 1},
		{Op: VectorAggSum, ColIdx: 0},
	})
	if err != nil {
		t.Fatalf("ExecuteVectorizedAggregate: %v", err)
	}
	if aggVals[0].Int64() != 5 ||
		aggVals[1].Int64() != 0 ||
		!aggVals[2].IsNull() ||
		aggVals[3].Float64() != 0.0 ||
		!aggVals[4].IsNull() ||
		!aggVals[5].IsNull() ||
		!aggVals[6].IsNull() ||
		aggVals[7].Int64() != (10+11+12+13+14) {
		t.Fatalf("unexpected ungrouped aggregate values: %v", aggVals)
	}

	// 3. Zero per-row boxing proof in VectorGroupByAggregator inner loop + hash table growth (> 600 distinct keys).
	largeBatch := NewVectorizedBatch(1024, []string{"grp", "val", "score"}, []VectorColumnKind{
		VectorColInt64,
		VectorColInt64,
		VectorColFloat64,
	})
	for r := 0; r < 1024; r++ {
		if r == 0 {
			largeBatch.Columns[0].SetNull(r)
		} else {
			largeBatch.Columns[0].Int64s[r] = int64(r % 640) // forces growHashTable past initial 256-slot table
			largeBatch.Columns[0].SetValid(r)
		}
		largeBatch.Columns[1].Int64s[r] = int64(r * 3)
		largeBatch.Columns[1].SetValid(r)
		largeBatch.Columns[2].Float64s[r] = float64(r) * 0.25
		largeBatch.Columns[2].SetValid(r)
	}
	largeBatch.RowCount = 1024

	grpAgg, err := newVectorGroupByAggregator(largeBatch, []int{0}, []VectorAggSpec{
		{Op: VectorAggCountStar, Alias: "cnt"},
		{Op: VectorAggSum, ColIdx: 1, Alias: "sum_v"},
		{Op: VectorAggMin, ColIdx: 1, Alias: "min_v"},
		{Op: VectorAggMax, ColIdx: 1, Alias: "max_v"},
		{Op: VectorAggAvg, ColIdx: 2, Alias: "avg_s"},
	}, 128)
	if err != nil {
		t.Fatalf("newVectorGroupByAggregator: %v", err)
	}
	if err := grpAgg.AddBatch(largeBatch); err != nil {
		t.Fatalf("warmup AddBatch: %v", err)
	}
	// Once group slots are warm, feeding full 1,024-row batches performs ZERO heap allocations!
	allocs := testing.AllocsPerRun(20, func() {
		if err := grpAgg.AddBatch(largeBatch); err != nil {
			t.Fatal(err)
		}
	})
	if allocs != 0 {
		t.Fatalf("expected 0 heap allocations per warm 1024-row vectorized batch (zero boxing), got %.2f", allocs)
	}

	// 4. Multi-key ExecuteVectorizedGroupBy (string + float64 with -0.0/+0.0 canonicalization + NULLs).
	multiB := NewVectorizedBatch(8, []string{"tenant", "rate", "qty"}, []VectorColumnKind{
		VectorColString,
		VectorColFloat64,
		VectorColInt64,
	})
	rowsMulti := []struct {
		tNull bool
		t     string
		r     float64
		q     int64
	}{
		{false, "acme", 0.0, 10},
		{false, "acme", math.Copysign(0.0, -1.0), 15}, // -0.0 must group with +0.0!
		{true, "", 1.5, 7},
		{true, "", 1.5, 8},
		{false, "globex", 2.5, 42},
	}
	for i, rm := range rowsMulti {
		if !rm.tNull {
			multiB.Columns[0].Strings[i] = rm.t
			multiB.Columns[0].SetValid(i)
		}
		multiB.Columns[1].Float64s[i] = rm.r
		multiB.Columns[1].SetValid(i)
		multiB.Columns[2].Int64s[i] = rm.q
		multiB.Columns[2].SetValid(i)
	}
	multiB.RowCount = len(rowsMulti)
	gbRes, err := ExecuteVectorizedGroupBy([]*VectorizedBatch{multiB}, []int{0, 1}, []VectorAggSpec{
		{Op: VectorAggCountStar, Alias: "c"},
		{Op: VectorAggSum, ColIdx: 2, Alias: "s"},
	})
	if err != nil {
		t.Fatalf("ExecuteVectorizedGroupBy multi-key: %v", err)
	}
	if gbRes.RowCount != 3 {
		t.Fatalf("multi-key group count = %d, want 3 (-0.0/+0.0 & NULL grouping)", gbRes.RowCount)
	}

	// 5. ExecuteVectorizedHashJoin M:N duplicate keys + NULL key exclusion.
	buildB := NewVectorizedBatch(6, []string{"k", "label"}, []VectorColumnKind{VectorColString, VectorColString})
	buildData := []struct {
		valid bool
		k, v  string
	}{
		{true, "A", "alpha-1"},
		{true, "A", "alpha-2"},
		{true, "B", "beta-1"},
		{false, "", "null-build"},
	}
	for i, d := range buildData {
		if d.valid {
			buildB.Columns[0].Strings[i] = d.k
			buildB.Columns[0].SetValid(i)
		}
		buildB.Columns[1].Strings[i] = d.v
		buildB.Columns[1].SetValid(i)
	}
	buildB.RowCount = len(buildData)

	probeB := NewVectorizedBatch(6, []string{"pk", "weight"}, []VectorColumnKind{VectorColString, VectorColInt64})
	probeData := []struct {
		valid bool
		k     string
		w     int64
	}{
		{true, "A", 10},
		{true, "A", 20},
		{true, "B", 30},
		{true, "C", 40},
		{false, "", 99},
	}
	for i, d := range probeData {
		if d.valid {
			probeB.Columns[0].Strings[i] = d.k
			probeB.Columns[0].SetValid(i)
		}
		probeB.Columns[1].Int64s[i] = d.w
		probeB.Columns[1].SetValid(i)
	}
	probeB.RowCount = len(probeData)

	joinedBatches, err := ExecuteVectorizedHashJoin([]*VectorizedBatch{buildB}, 0, []*VectorizedBatch{probeB}, 0, []int{0, 1}, []int{1}, 2)
	if err != nil {
		t.Fatalf("ExecuteVectorizedHashJoin M:N: %v", err)
	}
	totalJoined := 0
	var weightSum int64
	for _, jb := range joinedBatches {
		totalJoined += jb.RowCount
		for r := 0; r < jb.RowCount; r++ {
			weightSum += jb.Columns[2].Int64s[r]
		}
	}
	// Key "A": 2 build x 2 probe = 4 rows (weights: 10+10+20+20 = 60); Key "B": 1 x 1 = 1 row (weight: 30); NULL & "C": 0 rows.
	if totalJoined != 5 || weightSum != 90 {
		t.Fatalf("M:N hash join totalJoined=%d weightSum=%d, want 5 and 90", totalJoined, weightSum)
	}
}

func TestV0130VectorizedPlannerAcceleration_10000RowsEquivalenceAndFallback(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "v0130_vec_sql.db")
	eng, err := OpenEngine(dbPath)
	if err != nil {
		t.Fatalf("OpenEngine: %v", err)
	}
	defer eng.Close()

	mustExecSQL(t, eng, `
		CREATE TABLE dims (
			dim_id INTEGER,
			tier   TEXT NOT NULL,
			factor REAL NOT NULL
		);
		CREATE TABLE events (
			id     INTEGER PRIMARY KEY,
			dim_id INTEGER,
			region TEXT,
			cents  INTEGER,
			score  REAL
		);
	`)

	// Populate 1,000 dimension rows and 10,500 event rows inside one transaction.
	mustExecSQL(t, eng, `BEGIN`)
	tiers := []string{"free", "starter", "pro", "enterprise"}
	for d := 1; d <= 1000; d++ {
		tier := tiers[d%len(tiers)]
		if _, err := eng.Exec(ctx, `INSERT INTO dims (dim_id, tier, factor) VALUES (?, ?, ?)`, d, tier, float64(d%7)*0.5+1.0); err != nil {
			t.Fatalf("insert dim %d: %v", d, err)
		}
	}
	regions := []string{"us-east", "us-west", "eu-central", "ap-south", "sa-east"}
	for i := 1; i <= 10500; i++ {
		var dimVal any = (i % 1000) + 1
		if i%97 == 0 {
			dimVal = nil
		}
		var regVal any = regions[i%len(regions)]
		if i%113 == 0 {
			regVal = nil
		}
		var centsVal any = int64((i*17)%5000 - 250)
		if i%89 == 0 {
			centsVal = nil
		}
		var scoreVal any = float64(i%200) * 0.75
		if i%131 == 0 {
			scoreVal = nil
		}
		if _, err := eng.Exec(ctx, `INSERT INTO events (id, dim_id, region, cents, score) VALUES (?, ?, ?, ?, ?)`,
			i, dimVal, regVal, centsVal, scoreVal); err != nil {
			t.Fatalf("insert event %d: %v", i, err)
		}
	}
	mustExecSQL(t, eng, `COMMIT`)

	// Exercise ALTER TABLE ADD COLUMN ... DEFAULT ... to verify decodeRecordIntoVectorRow fills missing trailing slots!
	mustExecSQL(t, eng, `ALTER TABLE events ADD COLUMN bonus INTEGER DEFAULT 5`)

	// 1. Direct ScanTableVectorized API verification on 10,500 rows (11 batches at DefaultVectorBatchSize = 1024).
	batches, err := eng.ScanTableVectorized(ctx, "events", []string{"id", "region", "cents", "score", "bonus"}, DefaultVectorBatchSize)
	if err != nil {
		t.Fatalf("ScanTableVectorized: %v", err)
	}
	if len(batches) != 11 {
		t.Fatalf("len(batches) = %d, want 11 for 10,500 rows at batchSize=1024", len(batches))
	}
	if got := eng.VectorizedBatchesLastQuery(); got != 11 {
		t.Fatalf("VectorizedBatchesLastQuery() after ScanTableVectorized = %d, want 11", got)
	}

	// 2. EXPLAIN QUERY PLAN + Vectorized SQL GROUP BY vs Row-at-a-Time equivalence.
	groupSQL := `
		SELECT region, COUNT(*), COUNT(cents), SUM(cents), MIN(cents), MAX(cents), AVG(score), SUM(bonus)
		FROM events
		GROUP BY region
		ORDER BY region
	`
	eqpGroup := queryEQPDetails(t, eng, groupSQL)
	joinedEQPGroup := strings.Join(eqpGroup, " | ")
	if !strings.Contains(joinedEQPGroup, "USE VECTORIZED COLUMNAR HASH AGGREGATE FOR GROUP BY") {
		t.Fatalf("EQP group = %v, want USE VECTORIZED COLUMNAR HASH AGGREGATE FOR GROUP BY", eqpGroup)
	}

	vecGroupRes, err := eng.Query(ctx, groupSQL)
	if err != nil {
		t.Fatalf("vectorized group query: %v", err)
	}
	if got := eng.VectorizedBatchesLastQuery(); got != 11 {
		t.Fatalf("VectorizedBatchesLastQuery() on 10,500-row GROUP BY = %d, want 11", got)
	}

	mustExecSQL(t, eng, `PRAGMA vectorized_execution = OFF`)
	pRes, err := eng.Query(ctx, `PRAGMA vectorized_execution`)
	if err != nil || len(pRes.Rows) != 1 || pRes.Rows[0][0].Int64() != 0 {
		t.Fatalf("PRAGMA vectorized_execution = %v, want 0", pRes)
	}
	rowGroupRes, err := eng.Query(ctx, groupSQL)
	if err != nil {
		t.Fatalf("row-at-a-time group query: %v", err)
	}
	if got := eng.VectorizedBatchesLastQuery(); got != 0 {
		t.Fatalf("VectorizedBatchesLastQuery() with vectorized_execution=OFF = %d, want 0", got)
	}
	if formatQueryRowsPipe(vecGroupRes) != formatQueryRowsPipe(rowGroupRes) {
		t.Fatalf("vectorized GROUP BY mismatch vs row-at-a-time:\nvec:\n%s\nrow:\n%s",
			formatQueryRowsPipe(vecGroupRes), formatQueryRowsPipe(rowGroupRes))
	}

	// 3. EXPLAIN QUERY PLAN + Vectorized Hash-Join + GroupBy vs Row-at-a-Time equivalence.
	mustExecSQL(t, eng, `PRAGMA vectorized_execution = ON`)
	joinAggSQL := `
		SELECT d.tier, COUNT(*) AS n, SUM(e.cents) AS total_cents, MIN(e.cents) AS min_c, MAX(e.cents) AS max_c, AVG(e.score) AS avg_s
		FROM events e
		JOIN dims d ON e.dim_id = d.dim_id
		GROUP BY d.tier
		ORDER BY d.tier
	`
	eqpJoin := queryEQPDetails(t, eng, joinAggSQL)
	joinedEQPJoin := strings.Join(eqpJoin, " | ")
	if !strings.Contains(joinedEQPJoin, "USING VECTORIZED HASH JOIN") ||
		!strings.Contains(joinedEQPJoin, "USE VECTORIZED COLUMNAR HASH AGGREGATE FOR GROUP BY") {
		t.Fatalf("EQP join+group = %v, want USING VECTORIZED HASH JOIN and USE VECTORIZED COLUMNAR HASH AGGREGATE FOR GROUP BY", eqpJoin)
	}

	vecJoinRes, err := eng.Query(ctx, joinAggSQL)
	if err != nil {
		t.Fatalf("vectorized join+agg query: %v", err)
	}
	if got := eng.VectorizedBatchesLastQuery(); got < 12 {
		t.Fatalf("VectorizedBatchesLastQuery() on 10,500x1,000 join = %d, want >= 12", got)
	}

	// Also verify unaggregated Vectorized Hash-Join with ORDER BY + LIMIT.
	joinRawSQL := `
		SELECT e.id, d.tier, e.cents
		FROM events e
		JOIN dims d ON e.dim_id = d.dim_id
		ORDER BY id ASC
		LIMIT 25
	`
	vecJoinRaw, err := eng.Query(ctx, joinRawSQL)
	if err != nil {
		t.Fatalf("vectorized raw join query: %v", err)
	}
	if eng.VectorizedBatchesLastQuery() < 12 {
		t.Fatalf("expected vectorized batches >= 12 on raw hash join, got %d", eng.VectorizedBatchesLastQuery())
	}

	eng.SetVectorizedExecutionEnabled(false)
	rowJoinRes, err := eng.Query(ctx, joinAggSQL)
	if err != nil {
		t.Fatalf("row-at-a-time join+agg query: %v", err)
	}
	rowJoinRaw, err := eng.Query(ctx, joinRawSQL)
	if err != nil {
		t.Fatalf("row-at-a-time raw join query: %v", err)
	}
	eng.SetVectorizedExecutionEnabled(true)

	if formatQueryRowsPipe(vecJoinRes) != formatQueryRowsPipe(rowJoinRes) {
		t.Fatalf("vectorized Hash-Join+GroupBy mismatch vs row-at-a-time:\nvec:\n%s\nrow:\n%s",
			formatQueryRowsPipe(vecJoinRes), formatQueryRowsPipe(rowJoinRes))
	}
	if formatQueryRowsPipe(vecJoinRaw) != formatQueryRowsPipe(rowJoinRaw) {
		t.Fatalf("vectorized raw Hash-Join mismatch vs row-at-a-time:\nvec:\n%s\nrow:\n%s",
			formatQueryRowsPipe(vecJoinRaw), formatQueryRowsPipe(rowJoinRaw))
	}

	// 4. Lossless dynamic-type safety fallback on non-STRICT table storing heterogeneous text in INTEGER column.
	mustExecSQL(t, eng, `
		CREATE TABLE hetero_nums (grp TEXT, val INTEGER);
		INSERT INTO hetero_nums VALUES ('A', 10), ('A', 'not-an-int'), ('B', 25);
	`)
	hetRes, err := eng.Query(ctx, `SELECT grp, COUNT(*), SUM(val) FROM hetero_nums GROUP BY grp ORDER BY grp`)
	if err != nil {
		t.Fatalf("hetero_nums fallback query: %v", err)
	}
	if eng.VectorizedBatchesLastQuery() != 0 {
		t.Fatalf("expected non-lossless heterogeneous row to fall back cleanly (0 vectorized batches), got %d", eng.VectorizedBatchesLastQuery())
	}
	if len(hetRes.Rows) != 2 || hetRes.Rows[0][2].Int64() != 10 || hetRes.Rows[1][2].Int64() != 25 {
		t.Fatalf("unexpected hetero_nums result: %v", hetRes.Rows)
	}

	eng.Close()
	verifyExternalSQLite3Integrity(t, dbPath)
}

// ============================================================================
// 2. SQL:2011 Window Frame EXCLUDE Clauses + /usr/bin/sqlite3 Cross-Check
// ============================================================================

func TestV0130WindowFrameExcludeClauses_SQL2011AndSQLite3Interop(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "v0130_win_exclude.db")
	eng, err := OpenEngine(dbPath)
	if err != nil {
		t.Fatalf("OpenEngine: %v", err)
	}
	defer eng.Close()

	mustExecSQL(t, eng, `
		CREATE TABLE win_scores (
			id   INTEGER PRIMARY KEY,
			dept TEXT NOT NULL,
			ord  INTEGER,
			val  INTEGER NOT NULL,
			tag  TEXT NOT NULL
		);
		INSERT INTO win_scores (id, dept, ord, val, tag) VALUES
			(1, 'eng', NULL, 5,  'n1'),
			(2, 'eng', NULL, 7,  'n2'),
			(3, 'eng', 10,   10, 'a'),
			(4, 'eng', 10,   20, 'b'),
			(5, 'eng', 10,   30, 'c'),
			(6, 'eng', 20,   40, 'd'),
			(7, 'eng', 30,   50, 'e'),
			(8, 'eng', 30,   60, 'f'),
			(9, 'ops', 5,    100, 'x'),
			(10,'ops', 5,    200, 'y');
	`)

	// Verify RawGo Window extensions: ARRAY_AGG, STRING_AGG, FIRST_VALUE, LAST_VALUE, NTH_VALUE with EXCLUDE.
	extRes, err := eng.Query(ctx, `
		SELECT
			id,
			SUM(val) OVER (
				PARTITION BY dept
				ORDER BY ord ASC
				GROUPS BETWEEN 1 PRECEDING AND 1 FOLLOWING EXCLUDE CURRENT ROW
			) AS sum_ex_cur,
			SUM(val) OVER (
				PARTITION BY dept
				ORDER BY ord ASC
				GROUPS BETWEEN 1 PRECEDING AND 1 FOLLOWING EXCLUDE GROUP
			) AS sum_ex_grp,
			SUM(val) OVER (
				PARTITION BY dept
				ORDER BY ord ASC
				GROUPS BETWEEN 1 PRECEDING AND 1 FOLLOWING EXCLUDE TIES
			) AS sum_ex_ties,
			ARRAY_AGG(tag) OVER (
				PARTITION BY dept
				ORDER BY ord ASC, id ASC
				ROWS BETWEEN 1 PRECEDING AND 1 FOLLOWING EXCLUDE CURRENT ROW
			) AS arr_ex_cur,
			STRING_AGG(tag, '+') OVER (
				PARTITION BY dept
				ORDER BY ord ASC
				RANGE BETWEEN UNBOUNDED PRECEDING AND CURRENT ROW EXCLUDE TIES
			) AS str_ex_ties,
			FIRST_VALUE(tag) OVER (
				PARTITION BY dept
				ORDER BY ord ASC
				GROUPS BETWEEN CURRENT ROW AND CURRENT ROW EXCLUDE GROUP
			) AS fv_empty,
			NTH_VALUE(tag, 2) OVER (
				PARTITION BY dept
				ORDER BY ord ASC
				GROUPS BETWEEN UNBOUNDED PRECEDING AND UNBOUNDED FOLLOWING EXCLUDE GROUP
			) AS nth2_ex_grp
		FROM win_scores
		WHERE dept = 'ops'
		ORDER BY id
	`)
	if err != nil {
		t.Fatalf("extended window EXCLUDE query: %v", err)
	}
	if len(extRes.Rows) != 2 {
		t.Fatalf("len(extRes.Rows) = %d, want 2", len(extRes.Rows))
	}
	// In 'ops', both rows (id=9 val=100 tag='x', id=10 val=200 tag='y') share peer group ord=5:
	// - EXCLUDE CURRENT ROW on row 9 leaves row 10 (sum=200, arr=["y"])
	// - EXCLUDE GROUP on row 9 removes entire group -> empty frame (sum=NULL, fv_empty=NULL, nth2=NULL)
	// - EXCLUDE TIES on row 9 keeps current row 9 only (sum=100, str='x'); on row 10 keeps row 10 (sum=200, str='y')
	r0 := extRes.Rows[0]
	if r0[1].Int64() != 200 || !r0[2].IsNull() || r0[3].Int64() != 100 ||
		r0[4].Text() != `["y"]` || r0[5].Text() != "x" || !r0[6].IsNull() || !r0[7].IsNull() {
		t.Fatalf("unexpected ops row 9 window EXCLUDE values: %v", r0)
	}
	r1 := extRes.Rows[1]
	if r1[1].Int64() != 100 || !r1[2].IsNull() || r1[3].Int64() != 200 ||
		r1[4].Text() != `["x"]` || r1[5].Text() != "y" || !r1[6].IsNull() || !r1[7].IsNull() {
		t.Fatalf("unexpected ops row 10 window EXCLUDE values: %v", r1)
	}

	// Flush WAL cleanly and run differential cross-checks against /usr/bin/sqlite3 across ROWS, RANGE, and GROUPS!
	if err := eng.Close(); err != nil {
		t.Fatalf("Close before sqlite3 cross-check: %v", err)
	}
	verifyExternalSQLite3Integrity(t, dbPath)

	eng2, err := OpenEngine(dbPath)
	if err != nil {
		t.Fatalf("re-open engine: %v", err)
	}
	defer eng2.Close()

	crossCheckQueries := []string{
		// 1. ROWS frame with all 4 EXCLUDE modes across SUM, COUNT, AVG, GROUP_CONCAT
		`SELECT id,
		        COALESCE(CAST(SUM(val) OVER (PARTITION BY dept ORDER BY ord, id ROWS BETWEEN 2 PRECEDING AND 2 FOLLOWING EXCLUDE NO OTHERS) AS TEXT), 'NULL'),
		        COALESCE(CAST(SUM(val) OVER (PARTITION BY dept ORDER BY ord, id ROWS BETWEEN 2 PRECEDING AND 2 FOLLOWING EXCLUDE CURRENT ROW) AS TEXT), 'NULL'),
		        COALESCE(CAST(SUM(val) OVER (PARTITION BY dept ORDER BY ord, id ROWS BETWEEN 2 PRECEDING AND 2 FOLLOWING EXCLUDE GROUP) AS TEXT), 'NULL'),
		        COALESCE(CAST(SUM(val) OVER (PARTITION BY dept ORDER BY ord, id ROWS BETWEEN 2 PRECEDING AND 2 FOLLOWING EXCLUDE TIES) AS TEXT), 'NULL'),
		        COUNT(val) OVER (PARTITION BY dept ORDER BY ord, id ROWS BETWEEN 1 PRECEDING AND 1 FOLLOWING EXCLUDE GROUP),
		        COALESCE(GROUP_CONCAT(tag, ',') OVER (PARTITION BY dept ORDER BY ord, id ROWS BETWEEN 2 PRECEDING AND 2 FOLLOWING EXCLUDE CURRENT ROW), 'NULL')
		   FROM win_scores
		  ORDER BY id;`,

		// 2. RANGE frame (including NULL peer group!) with EXCLUDE CURRENT ROW, EXCLUDE GROUP, EXCLUDE TIES, EXCLUDE NO OTHERS
		`SELECT id,
		        COALESCE(CAST(SUM(val) OVER (PARTITION BY dept ORDER BY ord ASC RANGE BETWEEN 10 PRECEDING AND 10 FOLLOWING EXCLUDE NO OTHERS) AS TEXT), 'NULL'),
		        COALESCE(CAST(SUM(val) OVER (PARTITION BY dept ORDER BY ord ASC RANGE BETWEEN 10 PRECEDING AND 10 FOLLOWING EXCLUDE CURRENT ROW) AS TEXT), 'NULL'),
		        COALESCE(CAST(SUM(val) OVER (PARTITION BY dept ORDER BY ord ASC RANGE BETWEEN 10 PRECEDING AND 10 FOLLOWING EXCLUDE GROUP) AS TEXT), 'NULL'),
		        COALESCE(CAST(SUM(val) OVER (PARTITION BY dept ORDER BY ord ASC RANGE BETWEEN 10 PRECEDING AND 10 FOLLOWING EXCLUDE TIES) AS TEXT), 'NULL'),
		        COALESCE( printf('%.2f', AVG(val) OVER (PARTITION BY dept ORDER BY ord ASC RANGE BETWEEN 10 PRECEDING AND 10 FOLLOWING EXCLUDE TIES)), 'NULL')
		   FROM win_scores
		  ORDER BY id;`,

		// 3. GROUPS frame + named WINDOW + FIRST_VALUE / LAST_VALUE / NTH_VALUE / json_group_array with EXCLUDE
		`SELECT id,
		        COALESCE(CAST(SUM(val) OVER w_grp AS TEXT), 'NULL'),
		        COUNT(*) OVER w_grp,
		        COALESCE(FIRST_VALUE(tag) OVER w_ties, 'NULL'),
		        COALESCE(LAST_VALUE(tag) OVER w_ties, 'NULL'),
		        COALESCE(NTH_VALUE(tag, 2) OVER w_cur, 'NULL'),
		        json_group_array(tag) OVER w_cur
		   FROM win_scores
		 WINDOW w_grp  AS (PARTITION BY dept ORDER BY ord ASC GROUPS BETWEEN 1 PRECEDING AND 1 FOLLOWING EXCLUDE GROUP),
		        w_ties AS (PARTITION BY dept ORDER BY ord ASC GROUPS BETWEEN 1 PRECEDING AND 1 FOLLOWING EXCLUDE TIES),
		        w_cur  AS (PARTITION BY dept ORDER BY ord ASC GROUPS BETWEEN 1 PRECEDING AND 1 FOLLOWING EXCLUDE CURRENT ROW)
		  ORDER BY id;`,
	}

	for qIdx, q := range crossCheckQueries {
		rawGoRes, err := eng2.Query(ctx, q)
		if err != nil {
			t.Fatalf("query #%d RawGo error: %v", qIdx+1, err)
		}
		gotRawGo := formatQueryRowsPipe(rawGoRes)
		wantSQLite3 := runExternalSQLite3Query(t, dbPath, q)
		if gotRawGo != wantSQLite3 {
			t.Fatalf("query #%d mismatch vs /usr/bin/sqlite3:\n--- RawGo ---\n%s\n--- sqlite3 ---\n%s",
				qIdx+1, gotRawGo, wantSQLite3)
		}
	}
}

// ============================================================================
// 3. Multi-Column Row-Value Comparisons & B-Tree Composite Range Seeks
// ============================================================================

func TestV0130RowValueComparisons_CompositeBTreeKeysetPaginationAndSQLite3Interop(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "v0130_rowvalue.db")
	eng, err := OpenEngine(dbPath)
	if err != nil {
		t.Fatalf("OpenEngine: %v", err)
	}
	defer eng.Close()

	// 1. Tricky SQL 3-valued NULL semantics & nested row-values & arity mismatch check.
	if _, err := eng.Query(ctx, `SELECT (1, 2) = (1, 2, 3)`); err == nil || !strings.Contains(err.Error(), "row value misused") {
		t.Fatalf("expected row value misused error on mismatched arity, got %v", err)
	}

	nullCases := []struct {
		expr     string
		wantNull bool
		wantInt  int64
	}{
		{`(1, NULL) < (2, 0)`, false, 1},       // slot 0 decides 1 < 2 -> TRUE despite NULL in slot 1!
		{`(1, NULL) < (1, 2)`, true, 0},        // slot 0 ties, slot 1 NULL -> UNKNOWN (NULL)
		{`(1, NULL) = (2, NULL)`, false, 0},    // slot 0 decides 1 != 2 -> FALSE!
		{`(1, NULL) = (1, NULL)`, true, 0},     // slot 0 ties, slot 1 NULL -> UNKNOWN (NULL)
		{`(1, NULL) != (2, NULL)`, false, 1},   // slot 0 decides 1 != 2 -> TRUE!
		{`(1, NULL) != (1, NULL)`, true, 0},    // slot 0 ties, slot 1 NULL -> UNKNOWN (NULL)
		{`(1, NULL) IS (1, NULL)`, false, 1},   // IS treats NULL == NULL -> TRUE!
		{`(1, NULL) IS NOT (1, 2)`, false, 1},  // IS NOT treats NULL != 2 -> TRUE!
		{`((1, 2), 3) < ((1, 2), 4)`, false, 1},
		{`(1, 2) IN ((1, NULL), (1, 2))`, false, 1},
		{`(1, 2) IN ((1, NULL), (2, 2))`, true, 0},
		{`(1, 2) NOT IN ((1, NULL), (2, 2))`, true, 0},
		{`(1, 2) NOT IN ((2, NULL), (3, 4))`, false, 1},
		{`(2, 5) BETWEEN (2, 1) AND (2, 9)`, false, 1},
		{`(2, 0) BETWEEN (2, 1) AND (2, 9)`, false, 0},
	}
	for _, tc := range nullCases {
		res, err := eng.Query(ctx, "SELECT "+tc.expr)
		if err != nil {
			t.Fatalf("eval %s: %v", tc.expr, err)
		}
		v := res.Rows[0][0]
		if tc.wantNull {
			if !v.IsNull() {
				t.Fatalf("%s = %v, want NULL", tc.expr, v)
			}
		} else {
			if v.IsNull() || v.Int64() != tc.wantInt {
				t.Fatalf("%s = %v, want %d", tc.expr, v, tc.wantInt)
			}
		}
	}

	// 2. Seed 5,000 rows in a rowid table + composite indexes (covering & non-covering & DESC) + WITHOUT ROWID table.
	mustExecSQL(t, eng, `
		CREATE TABLE feed_items (
			id         INTEGER PRIMARY KEY,
			tenant_id  INTEGER NOT NULL,
			created_at INTEGER NOT NULL,
			seq        INTEGER NOT NULL,
			title      TEXT NOT NULL,
			payload    TEXT NOT NULL
		);
		CREATE INDEX idx_feed_created_seq ON feed_items(created_at, seq);
		CREATE INDEX idx_feed_tenant_cov  ON feed_items(tenant_id, created_at, id, title);
		CREATE INDEX idx_feed_desc        ON feed_items(created_at DESC, id DESC);

		CREATE TABLE clustered_events (
			tenant_id INTEGER NOT NULL,
			ts        INTEGER NOT NULL,
			event_id  INTEGER NOT NULL,
			kind      TEXT NOT NULL,
			PRIMARY KEY (tenant_id, ts, event_id)
		) WITHOUT ROWID;
	`)

	mustExecSQL(t, eng, `BEGIN`)
	expectedTenant1 := 0
	for i := 1; i <= 5000; i++ {
		tenant := (i % 4) + 1
		if tenant == 1 {
			expectedTenant1++
		}
		// Multiple items share each created_at timestamp so composite tie-breaking `(created_at, id)` is essential!
		createdAt := int64(1700000000 + (i / 7))
		seq := int64(i % 13)
		title := fmt.Sprintf("item-%04d", i)
		payload := fmt.Sprintf("body-%04d", i)
		if _, err := eng.Exec(ctx, `INSERT INTO feed_items (id, tenant_id, created_at, seq, title, payload) VALUES (?, ?, ?, ?, ?, ?)`,
			i, tenant, createdAt, seq, title, payload); err != nil {
			t.Fatalf("insert feed_item %d: %v", i, err)
		}
		if i <= 1000 {
			if _, err := eng.Exec(ctx, `INSERT INTO clustered_events (tenant_id, ts, event_id, kind) VALUES (?, ?, ?, ?)`,
				tenant, createdAt, i, fmt.Sprintf("ev-%d", i%5)); err != nil {
				t.Fatalf("insert clustered_event %d: %v", i, err)
			}
		}
	}
	mustExecSQL(t, eng, `COMMIT`)

	// 3. Verify Covering Composite B-Tree Keyset Cursor Pagination:
	//    `WHERE tenant_id = ? AND (created_at, id) > (?, ?) ORDER BY created_at ASC, id ASC LIMIT 50`
	keysetCovSQL := `
		SELECT tenant_id, created_at, id, title
		FROM feed_items
		WHERE tenant_id = ? AND (created_at, id) > (?, ?)
		ORDER BY created_at ASC, id ASC
		LIMIT 50
	`
	eqpKeyset := queryEQPDetails(t, eng, keysetCovSQL, 1, 0, 0)
	joinedEQPKeyset := strings.Join(eqpKeyset, " | ")
	if !strings.Contains(joinedEQPKeyset, "SEARCH feed_items USING COVERING INDEX idx_feed_tenant_cov") {
		t.Fatalf("EQP covering keyset = %v, want SEARCH feed_items USING COVERING INDEX idx_feed_tenant_cov", eqpKeyset)
	}
	if strings.Contains(joinedEQPKeyset, "USE TEMP B-TREE FOR ORDER BY") {
		t.Fatalf("EQP covering keyset unexpectedly sorted with temp B-Tree: %v", eqpKeyset)
	}

	// Walk all 1,250 rows of tenant_id = 1 page-by-page (25 pages of 50 rows) with TableLookupsLastQuery() == 0!
	curTS := int64(0)
	curID := int64(0)
	seenIDs := make(map[int64]bool, expectedTenant1)
	totalPaged := 0
	for {
		page, err := eng.Query(ctx, keysetCovSQL, 1, curTS, curID)
		if err != nil {
			t.Fatalf("keyset page query at (%d,%d): %v", curTS, curID, err)
		}
		if gotLookups := eng.TableLookupsLastQuery(); gotLookups != 0 {
			t.Fatalf("TableLookupsLastQuery() on covering composite keyset page = %d, want 0", gotLookups)
		}
		if len(page.Rows) == 0 {
			break
		}
		for _, r := range page.Rows {
			ts := r[1].Int64()
			id := r[2].Int64()
			if ts < curTS || (ts == curTS && id <= curID) {
				t.Fatalf("keyset order violation: got (%d, %d) after (%d, %d)", ts, id, curTS, curID)
			}
			if seenIDs[id] {
				t.Fatalf("duplicate id %d in keyset pagination", id)
			}
			seenIDs[id] = true
			curTS = ts
			curID = id
			totalPaged++
		}
	}
	if totalPaged != expectedTenant1 {
		t.Fatalf("keyset pagination visited %d rows, want exact %d tenant_id=1 rows", totalPaged, expectedTenant1)
	}

	// 4. Non-covering Composite Range Seek + early stopLimit proof (TableLookupsLastQuery() << 5000!).
	nonCovSQL := `
		SELECT id, created_at, seq, payload
		FROM feed_items
		WHERE (created_at, seq) >= (?, ?)
		ORDER BY created_at ASC, seq ASC
		LIMIT 15
	`
	eqpNonCov := queryEQPDetails(t, eng, nonCovSQL, 1700000500, 6)
	if len(eqpNonCov) != 1 || !strings.Contains(eqpNonCov[0], "SEARCH feed_items USING INDEX idx_feed_created_seq") {
		t.Fatalf("EQP non-covering composite range = %v, want single SEARCH USING INDEX (no temp sort)", eqpNonCov)
	}
	resSeek, err := eng.Query(ctx, nonCovSQL, 1700000500, 6)
	if err != nil {
		t.Fatalf("non-covering composite seek: %v", err)
	}
	seekLookups := eng.TableLookupsLastQuery()
	if len(resSeek.Rows) != 15 || seekLookups > 25 {
		t.Fatalf("expected 15 rows with <= 25 table lookups (early LIMIT stop), got %d rows and %d lookups", len(resSeek.Rows), seekLookups)
	}
	resFullScan, err := eng.Query(ctx, `
		SELECT id, created_at, seq, payload
		FROM feed_items NOT INDEXED
		WHERE (created_at, seq) >= (?, ?)
		ORDER BY created_at ASC, seq ASC, id ASC
		LIMIT 15
	`, 1700000500, 6)
	if err != nil {
		t.Fatalf("NOT INDEXED full scan comparison: %v", err)
	}
	if formatQueryRowsPipe(resSeek) != formatQueryRowsPipe(resFullScan) {
		t.Fatalf("composite index seek mismatch vs NOT INDEXED full scan:\nseek:\n%s\nscan:\n%s",
			formatQueryRowsPipe(resSeek), formatQueryRowsPipe(resFullScan))
	}

	// 5. DESC Composite Index Seek (`idx_feed_desc`) & `(a, b) IN ((...), (...))` Multi-Point B-Tree Seek.
	descSQL := `
		SELECT id, created_at, payload
		FROM feed_items INDEXED BY idx_feed_desc
		WHERE (created_at, id) < (?, ?)
		ORDER BY created_at DESC, id DESC
		LIMIT 12
	`
	resDescSeek, err := eng.Query(ctx, descSQL, 1700000300, 2102)
	if err != nil {
		t.Fatalf("DESC composite seek: %v", err)
	}
	if eng.TableLookupsLastQuery() > 20 {
		t.Fatalf("DESC composite seek lookups = %d, want <= 20", eng.TableLookupsLastQuery())
	}
	resDescScan, err := eng.Query(ctx, `
		SELECT id, created_at, payload
		FROM feed_items NOT INDEXED
		WHERE (created_at, id) < (?, ?)
		ORDER BY created_at DESC, id DESC
		LIMIT 12
	`, 1700000300, 2102)
	if err != nil {
		t.Fatalf("DESC full scan: %v", err)
	}
	if formatQueryRowsPipe(resDescSeek) != formatQueryRowsPipe(resDescScan) {
		t.Fatalf("DESC composite seek mismatch vs full scan:\nseek:\n%s\nscan:\n%s",
			formatQueryRowsPipe(resDescSeek), formatQueryRowsPipe(resDescScan))
	}

	inMultiSQL := `
		SELECT id, created_at, seq, title
		FROM feed_items
		WHERE (created_at, seq) IN ((1700000010, 5), (1700000100, 9), (1700000010, 5), (1700000250, 3))
		ORDER BY id
	`
	eqpInMulti := queryEQPDetails(t, eng, inMultiSQL)
	if !strings.Contains(strings.Join(eqpInMulti, " | "), "SEARCH feed_items USING INDEX idx_feed_created_seq") {
		t.Fatalf("EQP composite IN = %v, want SEARCH feed_items USING INDEX idx_feed_created_seq", eqpInMulti)
	}
	resInSeek, err := eng.Query(ctx, inMultiSQL)
	if err != nil {
		t.Fatalf("composite IN seek: %v", err)
	}
	if len(resInSeek.Rows) == 0 || eng.TableLookupsLastQuery() > 15 {
		t.Fatalf("composite IN seek rows=%d lookups=%d, want >0 rows and <=15 lookups", len(resInSeek.Rows), eng.TableLookupsLastQuery())
	}

	// Subquery row-value IN & scalar subquery row-value equality.
	subInRes, err := eng.Query(ctx, `
		SELECT COUNT(*) FROM feed_items
		WHERE (created_at, id) IN (SELECT ts, event_id FROM clustered_events WHERE tenant_id = 2 AND event_id <= 50)
	`)
	if err != nil || subInRes.Rows[0][0].Int64() != 13 {
		t.Fatalf("subquery row-value IN = (%v, %v), want count=13", subInRes, err)
	}
	subEqRes, err := eng.Query(ctx, `
		SELECT id FROM feed_items
		WHERE (created_at, id) = (SELECT ts, event_id FROM clustered_events WHERE event_id = 42)
	`)
	if err != nil || len(subEqRes.Rows) != 1 || subEqRes.Rows[0][0].Int64() != 42 {
		t.Fatalf("scalar subquery row-value = (%v, %v), want [42]", subEqRes, err)
	}

	// 6. WITHOUT ROWID Clustered PRIMARY KEY Composite Tuple Seek (`SEARCH clustered_events USING PRIMARY KEY`).
	woSQL := `
		SELECT tenant_id, ts, event_id, kind
		FROM clustered_events
		WHERE tenant_id = 3 AND (ts, event_id) > (1700000050, 355)
		ORDER BY ts ASC, event_id ASC
		LIMIT 10
	`
	eqpWO := queryEQPDetails(t, eng, woSQL)
	if len(eqpWO) != 1 || !strings.Contains(eqpWO[0], "SEARCH clustered_events USING PRIMARY KEY") {
		t.Fatalf("EQP WITHOUT ROWID composite seek = %v, want single SEARCH USING PRIMARY KEY", eqpWO)
	}
	resWO, err := eng.Query(ctx, woSQL)
	if err != nil || len(resWO.Rows) != 10 {
		t.Fatalf("WITHOUT ROWID composite seek = (%v, %v), want 10 rows", resWO, err)
	}

	// 7. Close & verify 100% on-disk interoperability and differential row-value query results against /usr/bin/sqlite3!
	if err := eng.Close(); err != nil {
		t.Fatalf("Close before sqlite3 interop: %v", err)
	}
	verifyExternalSQLite3Integrity(t, dbPath)

	eng2, err := OpenEngine(dbPath)
	if err != nil {
		t.Fatalf("re-open engine: %v", err)
	}
	defer eng2.Close()

	interopRowValueQueries := []string{
		`SELECT id, created_at, seq, title FROM feed_items WHERE (created_at, id) = (1700000100, 701);`,
		`SELECT COUNT(*) FROM feed_items WHERE (created_at, seq) != (1700000100, 12);`,
		`SELECT id, created_at FROM feed_items WHERE tenant_id = 1 AND (created_at, id) > (1700000700, 4901) ORDER BY created_at ASC, id ASC LIMIT 15;`,
		`SELECT id, created_at FROM feed_items WHERE tenant_id = 2 AND (created_at, id) >= (1700000200, 1402) AND (created_at, id) <= (1700000205, 1438) ORDER BY created_at ASC, id ASC;`,
		`SELECT id, created_at FROM feed_items WHERE (created_at, id) < (1700000002, 16) ORDER BY created_at DESC, id DESC;`,
		`SELECT id, created_at, seq FROM feed_items WHERE (created_at, seq) IN ((1700000010, 5), (1700000100, 9), (1700000250, 3)) ORDER BY id;`,
		`SELECT tenant_id, ts, event_id, kind FROM clustered_events WHERE tenant_id = 3 AND (ts, event_id) > (1700000050, 355) ORDER BY ts ASC, event_id ASC LIMIT 10;`,
	}

	for i, q := range interopRowValueQueries {
		rRes, err := eng2.Query(ctx, q)
		if err != nil {
			t.Fatalf("interop row-value query #%d RawGo error: %v", i+1, err)
		}
		got := formatQueryRowsPipe(rRes)
		want := runExternalSQLite3Query(t, dbPath, q)
		if got != want {
			t.Fatalf("interop row-value query #%d mismatch vs /usr/bin/sqlite3:\n--- RawGo ---\n%s\n--- sqlite3 ---\n%s",
				i+1, got, want)
		}
	}
}
