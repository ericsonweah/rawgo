package sqlite

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

// ============================================================================
// 1. Cost-Based DPccp Multi-Join Optimizer (k in [2, 10]) Tests (v0.14.0)
// ============================================================================

func TestV0140DPccpMultiJoinOptimizer_APIAndSQLReorderingUpTo10Tables(t *testing.T) {
	if Version != "v0.17.0" {
		t.Fatalf("Version = %q, want %q", Version, "v0.17.0")
	}

	// 1A. Validate PlanJoinOrderDP / OptimizeJoinOrderDP bounds and error cases.
	if _, err := PlanJoinOrderDP(nil, nil); err == nil {
		t.Fatalf("expected error on 0 relations")
	}
	eleven := make([]JoinRelationStats, 11)
	if _, err := OptimizeJoinOrderDP(eleven, nil); err == nil {
		t.Fatalf("expected error on 11 relations (> MaxDPJoinRelations=%d)", MaxDPJoinRelations)
	}
	if _, err := PlanJoinOrderDP([]JoinRelationStats{{Name: "a", RowCount: 10}, {Name: "b", RowCount: 20}}, []JoinEdgeSpec{{LeftRel: 0, RightRel: 5}}); err == nil {
		t.Fatalf("expected error on out-of-range join edge")
	}

	// 1B. 10-relation chain (0 - 1 - 2 - ... - 9) where relation 9 (last!) is a tiny selective dimension.
	// On a 10-vertex chain, DPccp evaluates exactly 10*11/2 = 55 connected subgraphs instead of 2^10-1 = 1023!
	chainRels := make([]JoinRelationStats, 10)
	var chainEdges []JoinEdgeSpec
	for i := 0; i < 10; i++ {
		rc := int64(50000 - i*3000)
		sel := 1.0
		if i == 9 {
			rc = 200
			sel = 0.01 // 2 effective VIP rows at the tail of the chain!
		}
		chainRels[i] = JoinRelationStats{
			Name:              fmt.Sprintf("tbl_%d", i),
			RowCount:          rc,
			FilterSelectivity: sel,
			HasPrimaryKey:     true,
		}
		if i > 0 {
			chainEdges = append(chainEdges, JoinEdgeSpec{
				LeftRel:        i - 1,
				RightRel:       i,
				LeftIndexed:    true,
				RightIndexed:   true,
				LeftAvgEqRows:  1.2,
				RightAvgEqRows: 1.0,
			})
		}
	}

	plan10, err := OptimizeJoinOrderDP(chainRels, chainEdges)
	if err != nil {
		t.Fatalf("OptimizeJoinOrderDP(10 relations): %v", err)
	}
	if len(plan10.LeafOrder) != 10 {
		t.Fatalf("len(LeafOrder) = %d, want 10", len(plan10.LeafOrder))
	}
	if plan10.LeafOrder[0] != 9 {
		t.Fatalf("expected selective tail dimension rel 9 first in LeafOrder, got %v", plan10.LeafOrder)
	}
	if plan10.ConnectedSubgraphsEvaluated != 55 {
		t.Fatalf("DPccp ConnectedSubgraphsEvaluated on 10-chain = %d, want exact 55 (vs 1023 naive subsets)", plan10.ConnectedSubgraphsEvaluated)
	}

	// Verify star schema (fact_sales at index 0 with 1,000,000 rows, 4 dimensions, dim_promo at index 4 with 3 rows).
	starRels := []JoinRelationStats{
		{Name: "fact_sales", Alias: "f", RowCount: 1_000_000},
		{Name: "dim_store", Alias: "s", RowCount: 5_000, HasPrimaryKey: true},
		{Name: "dim_product", Alias: "p", RowCount: 50_000, HasPrimaryKey: true},
		{Name: "dim_customer", Alias: "c", RowCount: 200_000, HasPrimaryKey: true},
		{Name: "dim_promo", Alias: "pr", RowCount: 500, FilterSelectivity: 0.006, HasPrimaryKey: true}, // ~3 rows
	}
	starEdges := []JoinEdgeSpec{
		{LeftRel: 0, RightRel: 1, LeftIndexed: true, RightIndexed: true, LeftAvgEqRows: 200, RightAvgEqRows: 1},
		{LeftRel: 0, RightRel: 2, LeftIndexed: true, RightIndexed: true, LeftAvgEqRows: 20, RightAvgEqRows: 1},
		{LeftRel: 0, RightRel: 3, LeftIndexed: true, RightIndexed: true, LeftAvgEqRows: 5, RightAvgEqRows: 1},
		{LeftRel: 0, RightRel: 4, LeftIndexed: true, RightIndexed: true, LeftAvgEqRows: 2000, RightAvgEqRows: 1},
	}
	starPlan, err := PlanJoinOrderDP(starRels, starEdges)
	if err != nil {
		t.Fatalf("PlanJoinOrderDP(star): %v", err)
	}
	if starPlan.LeafOrder[0] != 4 {
		t.Fatalf("expected selective dim_promo (idx 4) first in star join plan, got LeafOrder=%v", starPlan.LeafOrder)
	}

	// 1C. End-to-End SQL 9-way Inner JOIN (k = 9, exercising exact bitmask DP > 8) where the tiny
	// selective dimension table `d_vip` appears LAST in SQL text, plus JOIN ORDER FIXED / CROSS JOIN overrides!
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "v0140_dpccp_joins.db")
	eng, err := OpenEngine(dbPath)
	if err != nil {
		t.Fatalf("OpenEngine: %v", err)
	}
	defer eng.Close()

	mustExecSQL(t, eng, `
		CREATE TABLE j1 (id INTEGER PRIMARY KEY, j2_id INTEGER NOT NULL, payload TEXT);
		CREATE TABLE j2 (id INTEGER PRIMARY KEY, j3_id INTEGER NOT NULL);
		CREATE TABLE j3 (id INTEGER PRIMARY KEY, j4_id INTEGER NOT NULL);
		CREATE TABLE j4 (id INTEGER PRIMARY KEY, j5_id INTEGER NOT NULL);
		CREATE TABLE j5 (id INTEGER PRIMARY KEY, j6_id INTEGER NOT NULL);
		CREATE TABLE j6 (id INTEGER PRIMARY KEY, j7_id INTEGER NOT NULL);
		CREATE TABLE j7 (id INTEGER PRIMARY KEY, j8_id INTEGER NOT NULL);
		CREATE TABLE j8 (id INTEGER PRIMARY KEY, vip_id INTEGER NOT NULL);
		CREATE TABLE d_vip (id INTEGER PRIMARY KEY, code TEXT NOT NULL);

		CREATE INDEX idx_j1_j2 ON j1(j2_id);
		CREATE INDEX idx_j2_j3 ON j2(j3_id);
		CREATE INDEX idx_j3_j4 ON j3(j4_id);
		CREATE INDEX idx_j4_j5 ON j4(j5_id);
		CREATE INDEX idx_j5_j6 ON j5(j6_id);
		CREATE INDEX idx_j6_j7 ON j6(j7_id);
		CREATE INDEX idx_j7_j8 ON j7(j8_id);
		CREATE INDEX idx_j8_vip ON j8(vip_id);
		CREATE INDEX idx_dvip_code ON d_vip(code);
	`)

	mustExecSQL(t, eng, `BEGIN`)
	for v := 1; v <= 5; v++ {
		code := fmt.Sprintf("TIER_%d", v)
		if v == 3 {
			code = "ULTRA_VIP"
		}
		if _, err := eng.Exec(ctx, `INSERT INTO d_vip (id, code) VALUES (?, ?)`, v, code); err != nil {
			t.Fatalf("insert d_vip: %v", err)
		}
	}
	for i := 1; i <= 400; i++ {
		vipID := (i % 5) + 1
		if _, err := eng.Exec(ctx, `INSERT INTO j8 (id, vip_id) VALUES (?, ?)`, i, vipID); err != nil {
			t.Fatalf("insert j8: %v", err)
		}
		if _, err := eng.Exec(ctx, `INSERT INTO j7 (id, j8_id) VALUES (?, ?)`, i, i); err != nil {
			t.Fatalf("insert j7: %v", err)
		}
		if _, err := eng.Exec(ctx, `INSERT INTO j6 (id, j7_id) VALUES (?, ?)`, i, i); err != nil {
			t.Fatalf("insert j6: %v", err)
		}
		if _, err := eng.Exec(ctx, `INSERT INTO j5 (id, j6_id) VALUES (?, ?)`, i, i); err != nil {
			t.Fatalf("insert j5: %v", err)
		}
		if _, err := eng.Exec(ctx, `INSERT INTO j4 (id, j5_id) VALUES (?, ?)`, i, i); err != nil {
			t.Fatalf("insert j4: %v", err)
		}
		if _, err := eng.Exec(ctx, `INSERT INTO j3 (id, j4_id) VALUES (?, ?)`, i, i); err != nil {
			t.Fatalf("insert j3: %v", err)
		}
		if _, err := eng.Exec(ctx, `INSERT INTO j2 (id, j3_id) VALUES (?, ?)`, i, i); err != nil {
			t.Fatalf("insert j2: %v", err)
		}
		if _, err := eng.Exec(ctx, `INSERT INTO j1 (id, j2_id, payload) VALUES (?, ?, ?)`, i, i, fmt.Sprintf("p-%d", i)); err != nil {
			t.Fatalf("insert j1: %v", err)
		}
	}
	mustExecSQL(t, eng, `COMMIT`)
	mustExecSQL(t, eng, `ANALYZE`)

	nineJoinSQL := `
		SELECT j1.id, j1.payload, v.code
		FROM j1
		JOIN j2 ON j1.j2_id = j2.id
		JOIN j3 ON j2.j3_id = j3.id
		JOIN j4 ON j3.j4_id = j4.id
		JOIN j5 ON j4.j5_id = j5.id
		JOIN j6 ON j5.j6_id = j6.id
		JOIN j7 ON j6.j7_id = j7.id
		JOIN j8 ON j7.j8_id = j8.id
		JOIN d_vip v ON j8.vip_id = v.id
		WHERE v.code = 'ULTRA_VIP'
		ORDER BY j1.id ASC
	`

	eqpOpt := queryEQPDetails(t, eng, nineJoinSQL)
	if len(eqpOpt) < 9 {
		t.Fatalf("expected >= 9 EQP steps on 9-way join, got %v", eqpOpt)
	}
	// Optimizer MUST start from d_vip (which appeared 9th in SQL text!) using idx_dvip_code!
	if !strings.Contains(eqpOpt[0], "d_vip AS v") {
		t.Fatalf("expected DP optimizer to drive 9-way join from selective d_vip first, got EQP=%v", eqpOpt)
	}

	optRes, err := eng.Query(ctx, nineJoinSQL)
	if err != nil {
		t.Fatalf("9-way DP join query: %v", err)
	}
	if len(optRes.Rows) != 80 {
		t.Fatalf("9-way join row count = %d, want 80", len(optRes.Rows))
	}

	// Verify SQL comment hint /*+ JOIN ORDER FIXED */ pins lexical order (j1 scanned first!).
	hintedSQL := strings.Replace(nineJoinSQL, "SELECT j1.id", "SELECT /*+ JOIN ORDER FIXED */ j1.id", 1)
	eqpFixedComment := queryEQPDetails(t, eng, hintedSQL)
	if !strings.Contains(eqpFixedComment[0], "SCAN j1") {
		t.Fatalf("expected /*+ JOIN ORDER FIXED */ to pin lexical SCAN j1 first, got EQP=%v", eqpFixedComment)
	}
	fixedRes, err := eng.Query(ctx, hintedSQL)
	if err != nil {
		t.Fatalf("hinted JOIN ORDER FIXED query: %v", err)
	}
	if formatQueryRowsPipe(optRes) != formatQueryRowsPipe(fixedRes) {
		t.Fatalf("DP join result differs from lexical JOIN ORDER FIXED result")
	}

	// Verify explicit keyword syntax `SELECT JOIN ORDER FIXED ...` and `PRAGMA join_order_fixed = ON`.
	kwSQL := strings.Replace(nineJoinSQL, "SELECT j1.id", "SELECT JOIN ORDER FIXED j1.id", 1)
	eqpFixedKW := queryEQPDetails(t, eng, kwSQL)
	if !strings.Contains(eqpFixedKW[0], "SCAN j1") {
		t.Fatalf("expected SELECT JOIN ORDER FIXED to pin SCAN j1 first, got EQP=%v", eqpFixedKW)
	}

	mustExecSQL(t, eng, `PRAGMA join_order_fixed = ON`)
	eqpPragmaFixed := queryEQPDetails(t, eng, nineJoinSQL)
	if !strings.Contains(eqpPragmaFixed[0], "SCAN j1") {
		t.Fatalf("expected PRAGMA join_order_fixed=ON to pin SCAN j1 first, got EQP=%v", eqpPragmaFixed)
	}
	mustExecSQL(t, eng, `PRAGMA join_order_fixed = OFF`)

	eng.Close()
	verifyExternalSQLite3Integrity(t, dbPath)
}

// ============================================================================
// 2. Split-Block RuntimeBloomFilter & ExecuteVectorizedBloomHashJoin (v0.14.0)
// ============================================================================

func TestV0140RuntimeBloomFilterAndVectorizedBloomHashJoin(t *testing.T) {
	// 2A. Unit test Split-Block RuntimeBloomFilter (int64 + string + FPR estimate).
	const nItems = 4096
	bf := NewRuntimeBloomFilter(nItems * 2)
	if got := bf.FalsePositiveRateEstimate(); got != 0.0 {
		t.Fatalf("empty FalsePositiveRateEstimate() = %f, want 0", got)
	}
	for i := 0; i < nItems; i++ {
		bf.InsertInt64(int64(i * 17))
		bf.InsertString(fmt.Sprintf("sym-%06d", i))
	}
	// Zero false negatives allowed!
	for i := 0; i < nItems; i++ {
		if !bf.MayContainInt64(int64(i * 17)) {
			t.Fatalf("false negative on int64 key %d", i*17)
		}
		if !bf.MayContainString(fmt.Sprintf("sym-%06d", i)) {
			t.Fatalf("false negative on string key sym-%06d", i)
		}
	}

	falsePos := 0
	const trials = 50000
	for i := 1; i <= trials; i++ {
		if bf.MayContainInt64(int64(i*17 + 3)) {
			falsePos++
		}
	}
	empiricalFPR := float64(falsePos) / float64(trials)
	estFPR := bf.FalsePositiveRateEstimate()
	if empiricalFPR > 0.01 || estFPR <= 0 || estFPR > 0.01 {
		t.Fatalf("unexpected Split-Block Bloom FPR: empirical=%.6f estimated=%.6f", empiricalFPR, estFPR)
	}

	// 2B. ExecuteVectorizedBloomHashJoin on selective build (128 keys, with duplicates + NULL)
	// vs 20,000 probe rows across 20 batches where only ~2% match.
	buildB := NewVectorizedBatch(140, []string{"cust_id", "tier"}, []VectorColumnKind{VectorColInt64, VectorColString})
	tiers := []string{"GOLD", "PLATINUM", "DIAMOND"}
	bRow := 0
	for k := 1; k <= 120; k++ {
		buildB.Columns[0].Int64s[bRow] = int64(k * 100) // keys 100, 200, ..., 12000
		buildB.Columns[0].SetValid(bRow)
		buildB.Columns[1].Strings[bRow] = tiers[k%len(tiers)]
		buildB.Columns[1].SetValid(bRow)
		bRow++
		// Duplicate build key on multiples of 30 to exercise M:N collision chains!
		if k%30 == 0 {
			buildB.Columns[0].Int64s[bRow] = int64(k * 100)
			buildB.Columns[0].SetValid(bRow)
			buildB.Columns[1].Strings[bRow] = "BONUS_TIER"
			buildB.Columns[1].SetValid(bRow)
			bRow++
		}
	}
	// Include a NULL build key (must never match).
	buildB.Columns[0].SetNull(bRow)
	buildB.Columns[1].Strings[bRow] = "NULL_BUILD"
	buildB.Columns[1].SetValid(bRow)
	bRow++
	buildB.RowCount = bRow

	var probeBatches []*VectorizedBatch
	for pBatchIdx := 0; pBatchIdx < 20; pBatchIdx++ {
		pb := NewVectorizedBatch(1000, []string{"order_cust_id", "amount"}, []VectorColumnKind{VectorColInt64, VectorColInt64})
		for r := 0; r < 1000; r++ {
			globalIdx := pBatchIdx*1000 + r
			if globalIdx%500 == 0 {
				pb.Columns[0].SetNull(r) // 40 NULL probe keys across 20,000 rows
			} else if globalIdx%50 == 0 {
				// Matching key in {100, 200, ..., 12000}
				k := ((globalIdx / 50) % 120) + 1
				pb.Columns[0].Int64s[r] = int64(k * 100)
				pb.Columns[0].SetValid(r)
			} else {
				// Non-matching key (odd number, disjoint from multiples of 100)
				pb.Columns[0].Int64s[r] = int64(globalIdx*2 + 1_000_001)
				pb.Columns[0].SetValid(r)
			}
			pb.Columns[1].Int64s[r] = int64(r + 10)
			pb.Columns[1].SetValid(r)
		}
		pb.RowCount = 1000
		probeBatches = append(probeBatches, pb)
	}

	bloomOut, stats, err := ExecuteVectorizedBloomHashJoin(
		[]*VectorizedBatch{buildB}, 0,
		probeBatches, 0,
		[]int{0, 1}, []int{1},
		512,
	)
	if err != nil {
		t.Fatalf("ExecuteVectorizedBloomHashJoin: %v", err)
	}
	refOut, err := ExecuteVectorizedHashJoin(
		[]*VectorizedBatch{buildB}, 0,
		probeBatches, 0,
		[]int{0, 1}, []int{1},
		512,
	)
	if err != nil {
		t.Fatalf("ExecuteVectorizedHashJoin ref: %v", err)
	}

	var bloomSum, refSum int64
	bloomRows, refRows := 0, 0
	for _, b := range bloomOut {
		bloomRows += b.RowCount
		for r := 0; r < b.RowCount; r++ {
			bloomSum += b.Columns[2].Int64s[r]
		}
	}
	for _, b := range refOut {
		refRows += b.RowCount
		for r := 0; r < b.RowCount; r++ {
			refSum += b.Columns[2].Int64s[r]
		}
	}
	if bloomRows != refRows || bloomSum != refSum || stats.MatchedRows != bloomRows {
		t.Fatalf("BloomHashJoin parity mismatch: bloomRows=%d refRows=%d matchedStat=%d bloomSum=%d refSum=%d",
			bloomRows, refRows, stats.MatchedRows, bloomSum, refSum)
	}
	if stats.ProbeInputRows != 20000 {
		t.Fatalf("ProbeInputRows = %d, want 20000", stats.ProbeInputRows)
	}
	// Out of 20,000 probe rows: 40 NULL, 360 matching, 19,600 non-matching -> > 19,300 filtered before hash probe!
	if stats.BloomFilteredRows < 19300 || stats.HashProbesExecuted > 660 {
		t.Fatalf("expected RuntimeBloomFilter to prune >98%% of non-matching probes, got stats=%+v", stats)
	}

	// 2C. Verify SQL planner Bloom Hash-Join integration + /usr/bin/sqlite3 integrity check.
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "v0140_bloom_sql.db")
	eng, err := OpenEngine(dbPath)
	if err != nil {
		t.Fatalf("OpenEngine: %v", err)
	}
	defer eng.Close()

	mustExecSQL(t, eng, `
		CREATE TABLE vip_accounts (acct_id INTEGER, segment TEXT NOT NULL);
		CREATE TABLE ledger_postings (id INTEGER PRIMARY KEY, acct_id INTEGER NOT NULL, cents INTEGER NOT NULL);
	`)
	mustExecSQL(t, eng, `BEGIN`)
	for a := 1; a <= 64; a++ {
		if _, err := eng.Exec(ctx, `INSERT INTO vip_accounts VALUES (?, ?)`, a*100, fmt.Sprintf("SEG_%d", a%4)); err != nil {
			t.Fatalf("insert vip: %v", err)
		}
	}
	for i := 1; i <= 4000; i++ {
		acct := i*2 + 1 // mostly non-matching odd IDs
		if i%40 == 0 {
			acct = ((i / 40) % 64 + 1) * 100
		}
		if _, err := eng.Exec(ctx, `INSERT INTO ledger_postings VALUES (?, ?, ?)`, i, acct, i*10); err != nil {
			t.Fatalf("insert posting: %v", err)
		}
	}
	mustExecSQL(t, eng, `COMMIT`)

	q := `SELECT v.segment, COUNT(*), SUM(p.cents) FROM ledger_postings p JOIN vip_accounts v ON p.acct_id = v.acct_id GROUP BY v.segment ORDER BY v.segment`
	eqp := strings.Join(queryEQPDetails(t, eng, q), " | ")
	if !strings.Contains(eqp, "USING VECTORIZED HASH JOIN") || !strings.Contains(eqp, "BLOOM FILTER") {
		t.Fatalf("expected EQP to surface VECTORIZED HASH JOIN with BLOOM FILTER, got %q", eqp)
	}
	resBloom, err := eng.Query(ctx, q)
	if err != nil {
		t.Fatalf("SQL bloom hash join: %v", err)
	}
	lastSt := eng.LastBloomJoinStats()
	if lastSt.ProbeInputRows != 4000 || lastSt.BloomFilteredRows < 3800 || lastSt.MatchedRows != 100 {
		t.Fatalf("unexpected Engine.LastBloomJoinStats() = %+v", lastSt)
	}

	mustExecSQL(t, eng, `PRAGMA bloom_join = OFF`)
	resNoBloom, err := eng.Query(ctx, q)
	if err != nil {
		t.Fatalf("SQL no-bloom hash join: %v", err)
	}
	if formatQueryRowsPipe(resBloom) != formatQueryRowsPipe(resNoBloom) {
		t.Fatalf("SQL bloom vs no-bloom mismatch:\n%s\nvs\n%s", formatQueryRowsPipe(resBloom), formatQueryRowsPipe(resNoBloom))
	}

	eng.Close()
	verifyExternalSQLite3Integrity(t, dbPath)
}

// ============================================================================
// 3. SQL ASOF JOIN / LEFT ASOF JOIN & ExecuteVectorizedAsofJoin (v0.14.0)
// ============================================================================

func TestV0140AsofJoin_SQLAllOperatorsLeftAsofExplainAndVectorizedAPI(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "v0140_asof_ticks.db")
	eng, err := OpenEngine(dbPath)
	if err != nil {
		t.Fatalf("OpenEngine: %v", err)
	}
	defer eng.Close()

	mustExecSQL(t, eng, `
		CREATE TABLE quotes (
			id     INTEGER PRIMARY KEY,
			symbol TEXT,
			ts     INTEGER,
			bid    REAL NOT NULL,
			ask    REAL NOT NULL,
			venue  TEXT NOT NULL
		);
		CREATE TABLE trades (
			trade_id INTEGER PRIMARY KEY,
			symbol   TEXT,
			ts       INTEGER,
			qty      INTEGER NOT NULL,
			price    REAL NOT NULL
		);

		INSERT INTO quotes (id, symbol, ts, bid, ask, venue) VALUES
			(1, 'AAPL', 1000, 189.90, 190.00, 'XNAS'),
			(2, 'AAPL', 1005, 190.10, 190.20, 'XNAS'),
			(3, 'AAPL', 1005, 190.15, 190.25, 'ARCX'), -- same ts=1005, later row wins on >= / >
			(4, 'AAPL', 1010, 190.40, 190.50, 'XNAS'),
			(5, 'MSFT', 1002, 419.80, 420.00, 'XNAS'),
			(6, 'MSFT', 1008, 420.50, 420.70, 'XNAS'),
			(7, 'AAPL', NULL, 999.99, 999.99, 'DARK'), -- NULL ts must never match
			(8, NULL,   1001, 888.88, 888.88, 'DARK'); -- NULL key must never match

		INSERT INTO trades (trade_id, symbol, ts, qty, price) VALUES
			(1, 'AAPL', 995,  100, 189.85), -- before first AAPL quote (1000): unmatched in ASOF, NULL in LEFT ASOF
			(2, 'AAPL', 1000, 200, 189.95), -- exact timestamp 1000 -> quote #1 (189.90) on >=, unmatched on >
			(3, 'AAPL', 1005, 150, 190.20), -- exact timestamp 1005 -> quote #3 (190.15) on >=, quote #1 (189.90) on >
			(4, 'AAPL', 1007, 300, 190.30), -- between 1005 and 1010 -> quote #3 (190.15), ZERO future lookahead to 1010!
			(5, 'AAPL', 1015, 400, 190.55), -- after 1010 -> quote #4 (190.40)
			(6, 'MSFT', 1005, 50,  419.95), -- between 1002 and 1008 -> quote #5 (419.80)
			(7, 'NVDA', 1006, 75,  880.00), -- symbol absent from quotes
			(8, 'AAPL', NULL, 25,  190.00); -- NULL trade timestamp
	`)

	// 3A. Verify EXPLAIN QUERY PLAN for ASOF JOIN and LEFT ASOF JOIN.
	asofGteSQL := `
		SELECT t.trade_id, t.symbol, t.ts, q.id AS qid, q.bid
		FROM trades t
		ASOF JOIN quotes q ON t.symbol = q.symbol AND t.ts >= q.ts
		ORDER BY t.trade_id
	`
	eqpAsof := strings.Join(queryEQPDetails(t, eng, asofGteSQL), " | ")
	if !strings.Contains(eqpAsof, "SEARCH quotes AS q USING ASOF JOIN (symbol=? AND ts<=?)") {
		t.Fatalf("unexpected EQP for ASOF JOIN: %q", eqpAsof)
	}

	leftAsofSQL := `
		SELECT t.trade_id, t.symbol, t.ts, q.id AS qid, q.bid
		FROM trades t
		LEFT ASOF JOIN quotes q ON t.symbol = q.symbol AND t.ts >= q.ts
		ORDER BY t.trade_id
	`
	eqpLeftAsof := strings.Join(queryEQPDetails(t, eng, leftAsofSQL), " | ")
	if !strings.Contains(eqpLeftAsof, "SEARCH quotes AS q USING LEFT ASOF JOIN (symbol=? AND ts<=?)") {
		t.Fatalf("unexpected EQP for LEFT ASOF JOIN: %q", eqpLeftAsof)
	}

	// 3B. Verify ASOF JOIN (>=) results — zero future lookahead!
	resGte, err := eng.Query(ctx, asofGteSQL)
	if err != nil {
		t.Fatalf("ASOF JOIN (>=): %v", err)
	}
	wantGte := strings.Join([]string{
		"2|AAPL|1000|1|189.900000",
		"3|AAPL|1005|3|190.150000",
		"4|AAPL|1007|3|190.150000",
		"5|AAPL|1015|4|190.400000",
		"6|MSFT|1005|5|419.800000",
	}, "\n")
	if got := formatQueryRowsPipe(resGte); got != wantGte {
		t.Fatalf("ASOF JOIN (>=) mismatch:\ngot:\n%s\nwant:\n%s", got, wantGte)
	}

	// Reversed operand order `ON q.symbol = t.symbol AND q.ts <= t.ts` (and unaliased `FROM trades ASOF JOIN quotes`)!
	revRes, err := eng.Query(ctx, `
		SELECT trades.trade_id, trades.symbol, trades.ts, quotes.id, quotes.bid
		FROM trades
		ASOF JOIN quotes ON quotes.symbol = trades.symbol AND quotes.ts <= trades.ts
		ORDER BY trades.trade_id
	`)
	if err != nil {
		t.Fatalf("reversed operand ASOF JOIN: %v", err)
	}
	if got := formatQueryRowsPipe(revRes); got != wantGte {
		t.Fatalf("reversed operand ASOF JOIN mismatch:\ngot:\n%s\nwant:\n%s", got, wantGte)
	}

	// 3C. Verify LEFT ASOF JOIN (>=) preserves all 8 trades with NULLs for unmatched rows.
	resLeftGte, err := eng.Query(ctx, leftAsofSQL)
	if err != nil {
		t.Fatalf("LEFT ASOF JOIN (>=): %v", err)
	}
	wantLeftGte := strings.Join([]string{
		"1|AAPL|995|NULL|NULL",
		"2|AAPL|1000|1|189.900000",
		"3|AAPL|1005|3|190.150000",
		"4|AAPL|1007|3|190.150000",
		"5|AAPL|1015|4|190.400000",
		"6|MSFT|1005|5|419.800000",
		"7|NVDA|1006|NULL|NULL",
		"8|AAPL|NULL|NULL|NULL",
	}, "\n")
	if got := formatQueryRowsPipe(resLeftGte); got != wantLeftGte {
		t.Fatalf("LEFT ASOF JOIN (>=) mismatch:\ngot:\n%s\nwant:\n%s", got, wantLeftGte)
	}

	// 3D. Strict backward `>` (`t.ts > q.ts`), forward `<=` (`t.ts <= q.ts`), and strict forward `<` (`t.ts < q.ts`).
	resGt, err := eng.Query(ctx, `
		SELECT t.trade_id, q.id, q.bid
		FROM trades t
		ASOF JOIN quotes q ON t.symbol = q.symbol AND t.ts > q.ts
		ORDER BY t.trade_id
	`)
	if err != nil {
		t.Fatalf("ASOF JOIN (>): %v", err)
	}
	// trade 2 (ts=1000) has no quote < 1000; trade 3 (ts=1005) matches quote #1 (ts=1000); trade 4 (ts=1007) matches quote #3 (ts=1005).
	wantGt := "3|1|189.900000\n4|3|190.150000\n5|4|190.400000\n6|5|419.800000"
	if got := formatQueryRowsPipe(resGt); got != wantGt {
		t.Fatalf("ASOF JOIN (>) mismatch:\ngot:\n%s\nwant:\n%s", got, wantGt)
	}

	resLte, err := eng.Query(ctx, `
		SELECT t.trade_id, q.id, q.ask
		FROM trades t
		ASOF JOIN quotes q ON t.symbol = q.symbol AND t.ts <= q.ts
		ORDER BY t.trade_id
	`)
	if err != nil {
		t.Fatalf("ASOF JOIN (<=): %v", err)
	}
	// Forward horizon (t.ts <= q.ts): trade 1 (995)->#1(1000), trade 2 (1000)->#1(1000), trade 3 (1005)->#2(first at 1005!), trade 4 (1007)->#4(1010), trade 5 (1015)->unmatched, trade 6 (MSFT 1005)->#6(1008).
	wantLte := "1|1|190.000000\n2|1|190.000000\n3|2|190.200000\n4|4|190.500000\n6|6|420.700000"
	if got := formatQueryRowsPipe(resLte); got != wantLte {
		t.Fatalf("ASOF JOIN (<=) mismatch:\ngot:\n%s\nwant:\n%s", got, wantLte)
	}

	resLt, err := eng.Query(ctx, `
		SELECT t.trade_id, q.id, q.ask
		FROM trades t
		ASOF JOIN quotes q ON t.symbol = q.symbol AND t.ts < q.ts
		ORDER BY t.trade_id
	`)
	if err != nil {
		t.Fatalf("ASOF JOIN (<): %v", err)
	}
	// Strict forward (t.ts < q.ts): trade 1 (995)->#1(1000), trade 2 (1000)->#2(1005), trade 3 (1005)->#4(1010), trade 4 (1007)->#4(1010), trade 6 (MSFT 1005)->#6(1008).
	wantLt := "1|1|190.000000\n2|2|190.200000\n3|4|190.500000\n4|4|190.500000\n6|6|420.700000"
	if got := formatQueryRowsPipe(resLt); got != wantLt {
		t.Fatalf("ASOF JOIN (<) mismatch:\ngot:\n%s\nwant:\n%s", got, wantLt)
	}

	// 3E. Programmatic ExecuteVectorizedAsofJoin parity on scanned batches (both inner and leftJoin=true).
	leftBatches, err := eng.ScanTableVectorized(ctx, "trades", []string{"trade_id", "symbol", "ts"}, 3)
	if err != nil {
		t.Fatalf("ScanTableVectorized(trades): %v", err)
	}
	rightBatches, err := eng.ScanTableVectorized(ctx, "quotes", []string{"id", "symbol", "ts", "bid"}, 3)
	if err != nil {
		t.Fatalf("ScanTableVectorized(quotes): %v", err)
	}

	vecInner, err := ExecuteVectorizedAsofJoin(leftBatches, rightBatches, 1, 2, 1, 2, false)
	if err != nil {
		t.Fatalf("ExecuteVectorizedAsofJoin(inner): %v", err)
	}
	// Project columns [trade_id(0), symbol(1), ts(2), q.id(3), q.bid(6)] to compare directly with SQL resGte!
	projBatch := func(b *VectorizedBatch) string {
		vals := b.ToValues()
		var lines []string
		for _, r := range vals {
			pick := []Value{r[0], r[1], r[2], r[3], r[6]}
			cells := make([]string, len(pick))
			for i, v := range pick {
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
	if got := projBatch(vecInner); got != wantGte {
		t.Fatalf("ExecuteVectorizedAsofJoin(inner) mismatch:\ngot:\n%s\nwant:\n%s", got, wantGte)
	}

	vecLeft, err := ExecuteVectorizedAsofJoin(leftBatches, rightBatches, 1, 2, 1, 2, true)
	if err != nil {
		t.Fatalf("ExecuteVectorizedAsofJoin(left): %v", err)
	}
	if got := projBatch(vecLeft); got != wantLeftGte {
		t.Fatalf("ExecuteVectorizedAsofJoin(left) mismatch:\ngot:\n%s\nwant:\n%s", got, wantLeftGte)
	}

	eng.Close()
	verifyExternalSQLite3Integrity(t, dbPath)
}
