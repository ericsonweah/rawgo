package data

import (
	"bytes"
	"context"
	"fmt"
	"math"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/fmindex"
	"github.com/ericsonweah/rawgo/primitives/olap"
	"github.com/ericsonweah/rawgo/primitives/sqlite"
	"github.com/ericsonweah/rawgo/primitives/succinct"
)

// SQLiteV015OLAPFMIndexSuccinctReport summarizes end-to-end verification of Data Pack Wave 8:
//   - sqlite v0.15.0 (SQL:2016 MERGE INTO ... RETURNING, Morsel-Driven Parallel Scan & Hash-Aggregate,
//     and SQL/PGQ Bounded Graph-Path MATCH)
//   - olap v0.2.0 (Columnar Cuboid Lattice CUBE/ROLLUP/GROUPING SETS, Mergeable HLL++ & DDSketch,
//     and SelectionVector Late-Materialized Columnar Filtering)
//   - fmindex v0.2.0 (Wavelet-Tree FM-Index Count/Locate/Extract + Bidirectional FM-Index k-mismatch & MEMs)
//   - succinct v0.2.0 (Inventory-Accelerated O(1) CompactRankSelect, 2n-Bit Cartesian-Tree SuccinctRMQ,
//     and LOUDS Ordinal/Cardinal Tree Navigator with LCA)
type SQLiteV015OLAPFMIndexSuccinctReport struct {
	SQLiteVersion                    string  `json:"sqlite_version"`
	OLAPVersion                      string  `json:"olap_version"`
	FMIndexVersion                   string  `json:"fmindex_version"`
	SuccinctVersion                  string  `json:"succinct_version"`
	MergeReturningRows               int     `json:"merge_returning_rows"`
	MergeSurvivingPositions          int     `json:"merge_surviving_positions"`
	MorselRowsScanned                int64   `json:"morsel_rows_scanned"`
	MorselCount                      int     `json:"morsel_count"`
	MorselWorkersUsed                int     `json:"morsel_workers_used"`
	MorselParityVerified             bool    `json:"morsel_parity_verified"`
	PGQMatchedPaths                  int     `json:"pgq_matched_paths"`
	PGQCyclesPruned                  int     `json:"pgq_cycles_pruned"`
	PGQMinFeeBps                     int64   `json:"pgq_min_fee_bps"`
	PGQMaxBottleneckMinor            int64   `json:"pgq_max_bottleneck_minor"`
	CubeCuboidCount                  int     `json:"cube_cuboid_count"`
	CubeCellCount                    int     `json:"cube_cell_count"`
	CubeGrandTotalSum                float64 `json:"cube_grand_total_sum"`
	HLLDistinctEstimate              uint64  `json:"hll_distinct_estimate"`
	HLLRelativeError                 float64 `json:"hll_relative_error"`
	DDSketchP50                      float64 `json:"ddsketch_p50"`
	DDSketchP95                      float64 `json:"ddsketch_p95"`
	DDSketchP99                      float64 `json:"ddsketch_p99"`
	LateMatSelectedRows              int     `json:"late_mat_selected_rows"`
	LateMatPayloadCellsMaterialized  int     `json:"late_mat_payload_cells_materialized"`
	WaveletFMCount                   int     `json:"wavelet_fm_count"`
	WaveletFMLosslessExtractVerified bool    `json:"wavelet_fm_lossless_extract_verified"`
	BidiFMExtendVerified             bool    `json:"bidi_fm_extend_verified"`
	BidiFM1MismatchHits              int     `json:"bidi_fm_1mismatch_hits"`
	BidiFMMEMHits                    int     `json:"bidi_fm_mem_hits"`
	CompactRankSelectBijectionOK     bool    `json:"compact_rank_select_bijection_ok"`
	SuccinctRMQVerified              bool    `json:"succinct_rmq_verified"`
	LOUDSNodeCount                   int     `json:"louds_node_count"`
	LOUDSLCAVerified                 bool    `json:"louds_lca_verified"`
	AllCertified                     bool    `json:"all_certified"`
}

// ProbeSQLiteV015OLAPFMIndexAndSuccinct executes the Data Pack Wave 8 analytical, graph, and succinct index suite.
func ProbeSQLiteV015OLAPFMIndexAndSuccinct(ctx context.Context, eng *sqlite.Engine) (*SQLiteV015OLAPFMIndexSuccinctReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	if eng == nil {
		tmpEng, err := sqlite.OpenEngine(":memory:")
		if err != nil {
			return nil, fmt.Errorf("data/wave8: open in-memory sqlite: %w", err)
		}
		defer func() { _ = tmpEng.Close() }()
		eng = tmpEng
	}
	eng.SetVectorizedExecutionEnabled(true)

	// -------------------------------------------------------------------------
	// 1. SQLite v0.15.0: MERGE INTO ... RETURNING + Morsel Parallel Agg + PGQ
	// -------------------------------------------------------------------------
	ddl := `
		DROP TABLE IF EXISTS _w8_positions;
		DROP TABLE IF EXISTS _w8_delta_fills;
		DROP TABLE IF EXISTS _w8_morsel_trades;
		DROP TABLE IF EXISTS _w8_settlement_nodes;
		DROP TABLE IF EXISTS _w8_settlement_edges;

		CREATE TABLE _w8_positions (
			acct TEXT PRIMARY KEY,
			desk TEXT NOT NULL,
			qty INTEGER NOT NULL,
			notional_minor INTEGER NOT NULL
		) STRICT;

		CREATE TABLE _w8_delta_fills (
			acct TEXT NOT NULL,
			desk TEXT NOT NULL,
			delta INTEGER NOT NULL,
			notional_minor INTEGER NOT NULL
		) STRICT;

		INSERT INTO _w8_positions VALUES
			('ACCT-01', 'FX',    100, 1000000),
			('ACCT-02', 'RATES',  50,  500000),
			('ACCT-03', 'EQ',     80,  800000);

		INSERT INTO _w8_delta_fills VALUES
			('ACCT-01', 'FX',     40,  400000),
			('ACCT-02', 'RATES', -50, -500000),
			('ACCT-04', 'CMD',   120, 1200000);

		CREATE TABLE _w8_morsel_trades (
			id INTEGER PRIMARY KEY,
			region TEXT NOT NULL,
			desk TEXT NOT NULL,
			notional_minor INTEGER NOT NULL
		) STRICT;

		CREATE TABLE _w8_settlement_nodes (
			bank_id TEXT PRIMARY KEY,
			tier TEXT NOT NULL
		) STRICT;

		CREATE TABLE _w8_settlement_edges (
			edge_id INTEGER PRIMARY KEY,
			src_bank TEXT NOT NULL,
			dst_bank TEXT NOT NULL,
			cap_minor INTEGER NOT NULL,
			fee_bps INTEGER NOT NULL
		) STRICT;

		INSERT INTO _w8_settlement_nodes VALUES
			('NY-CLEARING', 'T1'),
			('LDN-HUB',     'T1'),
			('FRA-HUB',     'T1'),
			('SGP-SETTLE',  'T1');

		INSERT INTO _w8_settlement_edges VALUES
			(1, 'NY-CLEARING', 'LDN-HUB',     9000000, 2),
			(2, 'LDN-HUB',     'SGP-SETTLE',  7500000, 2),
			(3, 'NY-CLEARING', 'FRA-HUB',     5000000, 3),
			(4, 'FRA-HUB',     'SGP-SETTLE',  5000000, 4),
			(5, 'NY-CLEARING', 'SGP-SETTLE',  3000000, 9),
			(6, 'LDN-HUB',     'NY-CLEARING', 4000000, 1);
	`
	if _, err := eng.Exec(ctx, ddl); err != nil {
		return nil, fmt.Errorf("data/wave8: DDL/seed failed: %w", err)
	}

	mergeQR, err := eng.Query(ctx, `
		MERGE INTO _w8_positions p
		USING _w8_delta_fills d ON p.acct = d.acct
		WHEN MATCHED AND p.qty + d.delta = 0 THEN DELETE
		WHEN MATCHED THEN UPDATE SET qty = p.qty + d.delta, notional_minor = p.notional_minor + d.notional_minor
		WHEN NOT MATCHED THEN INSERT (acct, desk, qty, notional_minor) VALUES (d.acct, d.desk, d.delta, d.notional_minor)
		RETURNING p.acct, p.qty
	`)
	if err != nil {
		return nil, fmt.Errorf("data/wave8: MERGE INTO failed: %w", err)
	}
	if len(mergeQR.Rows) != 3 {
		return nil, fmt.Errorf("data/wave8: expected 3 MERGE RETURNING rows, got %d", len(mergeQR.Rows))
	}
	survivingQR, err := eng.Query(ctx, `SELECT acct, qty FROM _w8_positions ORDER BY acct ASC`)
	if err != nil || len(survivingQR.Rows) != 3 ||
		survivingQR.Rows[0][0].Text() != "ACCT-01" || survivingQR.Rows[0][1].Int64() != 140 ||
		survivingQR.Rows[1][0].Text() != "ACCT-03" || survivingQR.Rows[1][1].Int64() != 80 ||
		survivingQR.Rows[2][0].Text() != "ACCT-04" || survivingQR.Rows[2][1].Int64() != 120 {
		return nil, fmt.Errorf("data/wave8: unexpected surviving positions after MERGE: %+v err=%v", survivingQR, err)
	}

	regions := []string{"AMER", "EMEA", "APAC"}
	desks := []string{"FX", "RATES", "CREDIT", "EQ"}
	var seedTrades strings.Builder
	seedTrades.WriteString("INSERT INTO _w8_morsel_trades (id, region, desk, notional_minor) VALUES ")
	for i := 1; i <= 160; i++ {
		if i > 1 {
			seedTrades.WriteByte(',')
		}
		fmt.Fprintf(&seedTrades, "(%d, '%s', '%s', %d)", i, regions[i%len(regions)], desks[i%len(desks)], int64(i)*1250)
	}
	if _, err := eng.Exec(ctx, seedTrades.String()); err != nil {
		return nil, fmt.Errorf("data/wave8: seed _w8_morsel_trades: %w", err)
	}

	morselRes, err := sqlite.ExecuteMorselParallelScanAgg(
		ctx,
		eng,
		sqlite.MorselParallelConfig{
			Table:        "_w8_morsel_trades",
			GroupColumns: []string{"region", "desk"},
			MorselSize:   32,
			Workers:      4,
		},
		[]sqlite.MorselAggSpec{
			{Op: "COUNT", Column: "*", Alias: "cnt"},
			{Op: "SUM", Column: "notional_minor", Alias: "sum_notional"},
			{Op: "MAX", Column: "notional_minor", Alias: "max_notional"},
		},
	)
	if err != nil {
		return nil, fmt.Errorf("data/wave8: ExecuteMorselParallelScanAgg: %w", err)
	}
	if !morselRes.ParityVerified || morselRes.RowsScanned != 160 || morselRes.MorselCount < 5 {
		return nil, fmt.Errorf("data/wave8: unexpected MorselAggResult: %+v", morselRes)
	}
	morselBatches, err := eng.ScanTableVectorized(ctx, "_w8_morsel_trades", []string{"region", "desk", "notional_minor"}, 40)
	if err != nil {
		return nil, fmt.Errorf("data/wave8: ScanTableVectorized(_w8_morsel_trades): %w", err)
	}
	batchMorselRes, err := sqlite.ExecuteMorselParallelBatchesAgg(
		ctx,
		morselBatches,
		[]string{"region", "desk"},
		[]sqlite.MorselAggSpec{{Op: "SUM", Column: "notional_minor", Alias: "sum_notional"}},
		4,
	)
	if err != nil || batchMorselRes.GroupCount != morselRes.GroupCount {
		return nil, fmt.Errorf("data/wave8: ExecuteMorselParallelBatchesAgg mismatch: %+v err=%v", batchMorselRes, err)
	}

	pgqRep, err := sqlite.ExecuteGraphPathMatch(
		ctx,
		eng,
		sqlite.GraphEdgeSpec{
			VertexTable:    "_w8_settlement_nodes",
			VertexIDColumn: "bank_id",
			EdgeTable:      "_w8_settlement_edges",
			EdgeIDColumn:   "edge_id",
			SrcColumn:      "src_bank",
			DstColumn:      "dst_bank",
			AmountColumn:   "cap_minor",
			FeeBpsColumn:   "fee_bps",
		},
		sqlite.GraphPathQuery{
			SrcVertex:         "NY-CLEARING",
			DstVertex:         "SGP-SETTLE",
			MinHops:           1,
			MaxHops:           3,
			HasMaxTotalFeeBps: true,
			MaxTotalFeeBps:    12,
		},
	)
	if err != nil {
		return nil, fmt.Errorf("data/wave8: ExecuteGraphPathMatch: %w", err)
	}
	if len(pgqRep.Matches) != 3 || pgqRep.MinFeePath == nil || pgqRep.MinFeePath.TotalFeeBps != 4 ||
		pgqRep.MaxBottleneckPath == nil || pgqRep.MaxBottleneckPath.BottleneckCapacityMinor != 7500000 ||
		pgqRep.CyclesPruned < 1 {
		return nil, fmt.Errorf("data/wave8: unexpected GraphPathReport: %+v", pgqRep)
	}

	// -------------------------------------------------------------------------
	// 2. OLAP v0.2.0: DataCube (CUBE/ROLLUP/GROUPING SETS) + HLL++ & DDSketch + Late Materialization
	// -------------------------------------------------------------------------
	olapRows := make([]olap.Row, 0, 200)
	hllA := olap.NewHLLSketch(12)
	hllB := olap.NewHLLSketch(12)
	ddA := olap.NewDDSketch(0.01)
	ddB := olap.NewDDSketch(0.01)
	const exactDistinct = 1000
	for u := 0; u < exactDistinct; u++ {
		key := fmt.Sprintf("trader-%05d", u)
		if u%2 == 0 {
			hllA.AddString(key)
		} else {
			hllB.AddString(key)
		}
	}
	if err := hllA.Merge(hllB); err != nil {
		return nil, fmt.Errorf("data/wave8: HLLSketch.Merge: %w", err)
	}
	hllEst := hllA.Estimate()
	hllRelErr := math.Abs(float64(hllEst)-float64(exactDistinct)) / float64(exactDistinct)
	if hllRelErr > 0.05 {
		return nil, fmt.Errorf("data/wave8: HLL++ relative error %.4f > 5%% (est=%d want=%d)", hllRelErr, hllEst, exactDistinct)
	}

	tiers := []string{"PRIME", "INST"}
	wantTotalSum := 0.0
	for i := 1; i <= 200; i++ {
		notional := float64(i * 100)
		wantTotalSum += notional
		if i <= 100 {
			ddA.Add(notional)
		} else {
			ddB.Add(notional)
		}
		olapRows = append(olapRows, olap.Row{
			"id":       i,
			"acct":     fmt.Sprintf("ACC-%03d", i),
			"region":   regions[i%len(regions)],
			"desk":     desks[i%len(desks)],
			"tier":     tiers[i%len(tiers)],
			"notional": notional,
			"memo":     fmt.Sprintf("settlement-note-payload-%03d", i),
		})
	}
	if err := ddA.Merge(ddB); err != nil {
		return nil, fmt.Errorf("data/wave8: DDSketch.Merge: %w", err)
	}
	p50 := ddA.Quantile(0.50)
	p95 := ddA.Quantile(0.95)
	p99 := ddA.Quantile(0.99)
	if math.Abs(p50-10000.0)/10000.0 > 0.025 || math.Abs(p95-19000.0)/19000.0 > 0.025 || math.Abs(p99-19800.0)/19800.0 > 0.025 {
		return nil, fmt.Errorf("data/wave8: DDSketch quantiles out of relative accuracy bound: p50=%v p95=%v p99=%v", p50, p95, p99)
	}

	cubeRep, err := olap.BuildDataCube(olapRows, olap.DataCubeSpec{
		Dimensions:    []string{"region", "desk", "tier"},
		MeasureColumn: "notional",
		Mode:          olap.CubeFull,
	})
	if err != nil || cubeRep.CuboidCount != 8 || len(cubeRep.Cells) == 0 {
		return nil, fmt.Errorf("data/wave8: BuildDataCube(CUBE) failed: rep=%+v err=%v", cubeRep, err)
	}
	rollupRep, err := olap.BuildDataCube(olapRows, olap.DataCubeSpec{
		Dimensions:    []string{"region", "desk", "tier"},
		MeasureColumn: "notional",
		Mode:          olap.CubeRollup,
	})
	if err != nil || rollupRep.CuboidCount != 4 {
		return nil, fmt.Errorf("data/wave8: BuildDataCube(ROLLUP) failed: rep=%+v err=%v", rollupRep, err)
	}
	gsRep, err := olap.BuildDataCube(olapRows, olap.DataCubeSpec{
		Dimensions:    []string{"region", "desk"},
		MeasureColumn: "notional",
		Mode:          olap.CubeGroupingSets,
		GroupingSets:  [][]string{{"region"}, {"desk"}, {}},
	})
	if err != nil || gsRep.CuboidCount != 3 {
		return nil, fmt.Errorf("data/wave8: BuildDataCube(GROUPING_SETS) failed: rep=%+v err=%v", gsRep, err)
	}
	grandTotal := cubeRep.Cells[len(cubeRep.Cells)-1]
	if grandTotal.GroupingID != 7 || math.Abs(grandTotal.Sum-wantTotalSum) > 1e-6 {
		return nil, fmt.Errorf("data/wave8: unexpected CUBE grand total cell: %+v (want sum=%v)", grandTotal, wantTotalSum)
	}

	svCheck := olap.NewSelectionVector(200)
	if svCheck.Len() != 200 {
		return nil, fmt.Errorf("data/wave8: SelectionVector.Len = %d, want 200", svCheck.Len())
	}
	vb := olap.NewVectorBatch(olapRows)
	lateRes := olap.FilterVectorBatchLateMaterialized(
		vb,
		[]olap.Predicate{
			{Column: "desk", Op: "=", Value: "FX"},
			{Column: "notional", Op: ">=", Value: 15000.0},
		},
		[]string{"acct", "notional"},
	)
	if lateRes.SelectedRows == 0 || lateRes.SelectedRows >= 40 ||
		lateRes.PayloadCellsMaterialized != lateRes.SelectedRows*2 {
		return nil, fmt.Errorf("data/wave8: unexpected LateMaterializedScanResult: %+v", lateRes)
	}

	// -------------------------------------------------------------------------
	// 3. FMIndex v0.2.0: WaveletFMIndex + BidirectionalFMIndex
	// -------------------------------------------------------------------------
	corpus := []byte("ISO20022:CAMT053:BOOKED:USD:1250000|ISO20022:PACS009:COVE:USD:9800000|ISO20022:CAMT053:BOOKED:EUR:4400000")
	wfm := fmindex.BuildWaveletFMIndex(corpus, 8)
	pat := []byte("ISO20022:CAMT053:BOOKED:")
	fmCnt := wfm.Count(pat)
	fmLocs := wfm.Locate(pat)
	extracted := wfm.Extract(0, len(corpus))
	losslessOK := fmCnt == 2 && len(fmLocs) == 2 && bytes.Equal(extracted, corpus)
	if !losslessOK {
		return nil, fmt.Errorf("data/wave8: WaveletFMIndex mismatch: cnt=%d locs=%v", fmCnt, fmLocs)
	}

	bfm := fmindex.BuildBidirectionalFMIndex(corpus, 8)
	iv := bfm.FullInterval()
	iv, okR1 := bfm.ExtendRight(iv, 'P')
	iv, okR2 := bfm.ExtendRight(iv, 'A')
	iv, okR3 := bfm.ExtendRight(iv, 'C')
	iv, okR4 := bfm.ExtendRight(iv, 'S')
	iv, okL1 := bfm.ExtendLeft(iv, ':')
	bidiLocs := bfm.LocateInterval(iv)
	bidiExtendOK := okR1 && okR2 && okR3 && okR4 && okL1 && len(bidiLocs) == 1

	kHits := bfm.SearchKBoundedMismatches([]byte("PACS099:COVE"), 1)
	mems := bfm.FindMaximalExactMatches([]byte("XX_ISO20022:PACS009:COVE:USD_YY"), 10)
	if !bidiExtendOK || len(kHits) == 0 || len(mems) == 0 {
		return nil, fmt.Errorf("data/wave8: BidirectionalFMIndex failed: extend=%v khits=%d mems=%d", bidiExtendOK, len(kHits), len(mems))
	}

	// -------------------------------------------------------------------------
	// 4. Succinct v0.2.0: CompactRankSelect + SuccinctRMQ + LOUDSNavigator
	// -------------------------------------------------------------------------
	bitSlice := make([]bool, 2048)
	for i := range bitSlice {
		bitSlice[i] = (i%3 == 0) || (i%17 == 0)
	}
	crs := succinct.NewCompactRankSelect(bitSlice)
	bijectionOK := true
	for k := 0; k < crs.OnesCount(); k += 19 {
		pos := crs.Select1(k)
		if pos < 0 || !crs.Get(pos) || crs.Rank1(pos) != k {
			bijectionOK = false
			break
		}
	}
	for k := 0; k < crs.ZerosCount(); k += 23 {
		pos := crs.Select0(k)
		if pos < 0 || crs.Get(pos) || crs.Rank0(pos) != k {
			bijectionOK = false
			break
		}
	}
	if !bijectionOK {
		return nil, fmt.Errorf("data/wave8: CompactRankSelect Rank/Select bijection failed")
	}

	rmqVals := []int64{42, 19, 88, 7, 31, 5, 64, 12, 3, 99, 14, 8}
	srmq := succinct.BuildSuccinctRMQ(rmqVals)
	openRoot := 0
	closeRoot := srmq.FindClose(openRoot)
	rmqOK := srmq.RangeMinIndex(0, 4) == 3 &&
		srmq.RangeMinIndex(4, 7) == 5 &&
		srmq.RangeMinIndex(0, len(rmqVals)-1) == 8 &&
		closeRoot > openRoot &&
		srmq.FindOpen(closeRoot) == openRoot &&
		srmq.Excess(srmq.BitLen()-1) == 0 &&
		srmq.Enclose(1) == 0
	if !rmqOK {
		return nil, fmt.Errorf("data/wave8: SuccinctRMQ verification failed")
	}

	// BFS tree with 7 nodes:
	//       0
	//     /   \
	//    1     2
	//   / \     \
	//  3   4     5
	//           /
	//          6
	louds := succinct.BuildLOUDSNavigator([][]int{
		0: {1, 2},
		1: {3, 4},
		2: {5},
		3: nil,
		4: nil,
		5: {6},
		6: nil,
	})
	loudsOK := louds.NodeCount == 7 &&
		louds.FirstChild(0) == 1 &&
		louds.LastChild(0) == 2 &&
		louds.NextSibling(1) == 2 &&
		louds.Parent(4) == 1 &&
		louds.Degree(1) == 2 &&
		louds.SubtreeSize(0) == 7 &&
		louds.SubtreeSize(2) == 3 &&
		louds.LCA(3, 4) == 1 &&
		louds.LCA(3, 6) == 0
	if !loudsOK {
		return nil, fmt.Errorf("data/wave8: LOUDSNavigator verification failed")
	}

	return &SQLiteV015OLAPFMIndexSuccinctReport{
		SQLiteVersion:                    sqlite.Version,
		OLAPVersion:                      olap.Version,
		FMIndexVersion:                   fmindex.Version,
		SuccinctVersion:                  succinct.Version,
		MergeReturningRows:               len(mergeQR.Rows),
		MergeSurvivingPositions:          len(survivingQR.Rows),
		MorselRowsScanned:                morselRes.RowsScanned,
		MorselCount:                      morselRes.MorselCount,
		MorselWorkersUsed:                morselRes.WorkersUsed,
		MorselParityVerified:             morselRes.ParityVerified,
		PGQMatchedPaths:                  len(pgqRep.Matches),
		PGQCyclesPruned:                  pgqRep.CyclesPruned,
		PGQMinFeeBps:                     pgqRep.MinFeePath.TotalFeeBps,
		PGQMaxBottleneckMinor:            pgqRep.MaxBottleneckPath.BottleneckCapacityMinor,
		CubeCuboidCount:                  cubeRep.CuboidCount,
		CubeCellCount:                    len(cubeRep.Cells),
		CubeGrandTotalSum:                grandTotal.Sum,
		HLLDistinctEstimate:              hllEst,
		HLLRelativeError:                 hllRelErr,
		DDSketchP50:                      p50,
		DDSketchP95:                      p95,
		DDSketchP99:                      p99,
		LateMatSelectedRows:              lateRes.SelectedRows,
		LateMatPayloadCellsMaterialized:  lateRes.PayloadCellsMaterialized,
		WaveletFMCount:                   fmCnt,
		WaveletFMLosslessExtractVerified: losslessOK,
		BidiFMExtendVerified:             bidiExtendOK,
		BidiFM1MismatchHits:              len(kHits),
		BidiFMMEMHits:                    len(mems),
		CompactRankSelectBijectionOK:     bijectionOK,
		SuccinctRMQVerified:              rmqOK,
		LOUDSNodeCount:                   louds.NodeCount,
		LOUDSLCAVerified:                 loudsOK,
		AllCertified:                     true,
	}, nil
}
