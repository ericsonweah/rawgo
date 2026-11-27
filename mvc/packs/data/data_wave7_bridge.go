package data

import (
	"bytes"
	"context"
	"fmt"
	"math"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/erasure"
	"github.com/ericsonweah/rawgo/primitives/parquet"
	"github.com/ericsonweah/rawgo/primitives/roaring"
	"github.com/ericsonweah/rawgo/primitives/sqlite"
)

// SQLiteV014ParquetRoaringLRCReport summarizes end-to-end verification of Data Pack Wave 7:
//   - sqlite v0.14.0 (DPccp Connected-Subgraph Join Optimizer, Vectorized Bloom-Filtered Hash Join,
//     and SQL ASOF JOIN + Vectorized ASOF Merge Join)
//   - parquet v0.2.0 (ColumnarTableWriter/Scanner with Split-Block Bloom Filter pruning & column projection)
//   - roaring v0.2.0 (64-bit Roaring64Bitmap, zero-alloc AndCardinality/JaccardIndex, deterministic binary codec)
//   - erasure v0.2.0 (Cauchy Reed-Solomon + Azure LRC local repair + blind GF(2^8) syndrome corruption scrub)
type SQLiteV014ParquetRoaringLRCReport struct {
	SQLiteVersion                 string   `json:"sqlite_version"`
	ParquetVersion                string   `json:"parquet_version"`
	RoaringVersion                string   `json:"roaring_version"`
	ErasureVersion                string   `json:"erasure_version"`
	DPccpRelations                int     `json:"dpccp_relations"`
	DPccpConnectedSubgraphs       int     `json:"dpccp_connected_subgraphs"`
	DPccpLeafOrder                []int   `json:"dpccp_leaf_order"`
	BloomHashJoinMatchedRows      int      `json:"bloom_hash_join_matched_rows"`
	BloomHashJoinFilteredRows     int      `json:"bloom_hash_join_filtered_rows"`
	SQLAsofJoinRows               int      `json:"sql_asof_join_rows"`
	VectorizedAsofJoinRows        int      `json:"vectorized_asof_join_rows"`
	ParquetTotalRowGroups         int      `json:"parquet_total_row_groups"`
	ParquetZoneMapPruned          int      `json:"parquet_zonemap_pruned"`
	ParquetBloomPruned            int      `json:"parquet_bloom_pruned"`
	ParquetBytesSkipped           int64    `json:"parquet_bytes_skipped"`
	ParquetProjectedRows          int      `json:"parquet_projected_rows"`
	Roaring64CardinalityA         uint64   `json:"roaring64_cardinality_a"`
	Roaring64AndCardinality       uint64   `json:"roaring64_and_cardinality"`
	Roaring64Jaccard              float64  `json:"roaring64_jaccard"`
	Roaring64RoundTripVerified    bool     `json:"roaring64_round_trip_verified"`
	CauchyRSBlindSyndromeRepaired bool     `json:"cauchy_rs_blind_syndrome_repaired"`
	LRCLocalRepairShardsRead      int      `json:"lrc_local_repair_shards_read"`
	LRCBlindSyndromeRepaired      bool     `json:"lrc_blind_syndrome_repaired"`
	AllCertified                  bool     `json:"all_certified"`
}

// ProbeSQLiteV014ParquetRoaringAndLRC executes the Data Pack Wave 7 lakehouse verification suite.
func ProbeSQLiteV014ParquetRoaringAndLRC(ctx context.Context, eng *sqlite.Engine) (*SQLiteV014ParquetRoaringLRCReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	if eng == nil {
		tmpEng, err := sqlite.OpenEngine(":memory:")
		if err != nil {
			return nil, fmt.Errorf("data/wave7: open in-memory sqlite: %w", err)
		}
		defer func() { _ = tmpEng.Close() }()
		eng = tmpEng
	}
	eng.SetVectorizedExecutionEnabled(true)

	// -------------------------------------------------------------------------
	// 1. SQLite v0.14.0: DPccp Join Optimizer + Bloom Hash Join + ASOF JOIN
	// -------------------------------------------------------------------------
	relations := []sqlite.JoinRelationStats{
		{Name: "fills", RowCount: 250000, HasPrimaryKey: true},
		{Name: "orders", RowCount: 120000, FilterSelectivity: 0.08, HasPrimaryKey: true},
		{Name: "accounts", RowCount: 4000, FilterSelectivity: 0.02, HasPrimaryKey: true},
		{Name: "DESKS", RowCount: 40, HasPrimaryKey: true},
		{Name: "instruments", RowCount: 1500, HasPrimaryKey: true},
		{Name: "venues", RowCount: 18, HasPrimaryKey: true},
	}
	edges := []sqlite.JoinEdgeSpec{
		{LeftRel: 0, RightRel: 1, LeftIndexed: true, RightIndexed: true},
		{LeftRel: 1, RightRel: 2, LeftIndexed: true, RightIndexed: true},
		{LeftRel: 2, RightRel: 3, LeftIndexed: true, RightIndexed: true},
		{LeftRel: 0, RightRel: 4, LeftIndexed: true, RightIndexed: true},
		{LeftRel: 0, RightRel: 5, LeftIndexed: true, RightIndexed: true},
	}
	dpPlan, err := sqlite.PlanJoinOrderDP(relations, edges)
	if err != nil {
		return nil, fmt.Errorf("data/wave7: PlanJoinOrderDP: %w", err)
	}
	if dpPlan == nil || len(dpPlan.LeafOrder) != len(relations) || dpPlan.ConnectedSubgraphsEvaluated < len(relations) {
		return nil, fmt.Errorf("data/wave7: unexpected DPccp plan: %+v", dpPlan)
	}

	ddl := `
		DROP TABLE IF EXISTS _w7_dim_inst;
		DROP TABLE IF EXISTS _w7_fact_fill;
		DROP TABLE IF EXISTS _w7_quotes;
		DROP TABLE IF EXISTS _w7_prints;
		CREATE TABLE _w7_dim_inst (inst_id INTEGER PRIMARY KEY, sym TEXT NOT NULL) STRICT;
		CREATE TABLE _w7_fact_fill (fill_id INTEGER PRIMARY KEY, inst_id INTEGER NOT NULL, qty INTEGER NOT NULL) STRICT;
		CREATE TABLE _w7_quotes (sym TEXT NOT NULL, ts INTEGER NOT NULL, mid REAL NOT NULL) STRICT;
		CREATE TABLE _w7_prints (sym TEXT NOT NULL, ts INTEGER NOT NULL, qty INTEGER NOT NULL) STRICT;
		INSERT INTO _w7_dim_inst VALUES (1, 'BTC'), (2, 'ETH'), (3, 'SOL');
		INSERT INTO _w7_quotes VALUES
			('BTC', 100, 65000.0), ('BTC', 200, 65125.0),
			('ETH', 120, 3410.0),  ('ETH', 240, 3425.5);
		INSERT INTO _w7_prints VALUES
			('BTC', 150, 5), ('BTC', 250, 8),
			('ETH', 100, 12), ('ETH', 260, 20);
	`
	if _, err := eng.Exec(ctx, ddl); err != nil {
		return nil, fmt.Errorf("data/wave7: sqlite DDL/seed: %w", err)
	}

	var fillVals strings.Builder
	wantMatched := 0
	for i := 1; i <= 120; i++ {
		if i > 1 {
			fillVals.WriteByte(',')
		}
		instID := 50 + i // non-matching probe keys filtered by split-block Bloom filter
		if i%10 == 0 {
			instID = ((i / 10) % 3) + 1
			wantMatched++
		}
		fmt.Fprintf(&fillVals, "(%d, %d, %d)", i, instID, (i%7)+1)
	}
	if _, err := eng.Exec(ctx, "INSERT INTO _w7_fact_fill VALUES "+fillVals.String()); err != nil {
		return nil, fmt.Errorf("data/wave7: seed _w7_fact_fill: %w", err)
	}

	buildBatches, err := eng.ScanTableVectorized(ctx, "_w7_dim_inst", []string{"inst_id", "sym"}, 64)
	if err != nil {
		return nil, fmt.Errorf("data/wave7: ScanTableVectorized(_w7_dim_inst): %w", err)
	}
	probeBatches, err := eng.ScanTableVectorized(ctx, "_w7_fact_fill", []string{"fill_id", "inst_id", "qty"}, 64)
	if err != nil {
		return nil, fmt.Errorf("data/wave7: ScanTableVectorized(_w7_fact_fill): %w", err)
	}
	_, bloomStats, err := sqlite.ExecuteVectorizedBloomHashJoin(
		buildBatches, 0, probeBatches, 1, []int{1}, []int{2}, 64,
	)
	if err != nil {
		return nil, fmt.Errorf("data/wave7: ExecuteVectorizedBloomHashJoin: %w", err)
	}
	if bloomStats.MatchedRows != wantMatched || bloomStats.BloomFilteredRows == 0 {
		return nil, fmt.Errorf("data/wave7: unexpected BloomHashJoinStats: %+v (wantMatched=%d)", bloomStats, wantMatched)
	}

	asofSQLRes, err := eng.Query(ctx, `
		SELECT p.sym, p.ts, q.mid
		FROM _w7_prints p
		LEFT ASOF JOIN _w7_quotes q ON p.sym = q.sym AND p.ts >= q.ts
		ORDER BY p.sym ASC, p.ts ASC
	`)
	if err != nil {
		return nil, fmt.Errorf("data/wave7: SQL LEFT ASOF JOIN: %w", err)
	}
	if len(asofSQLRes.Rows) != 4 ||
		asofSQLRes.Rows[0][2].Float64() != 65000.0 ||
		asofSQLRes.Rows[1][2].Float64() != 65125.0 ||
		!asofSQLRes.Rows[2][2].IsNull() ||
		asofSQLRes.Rows[3][2].Float64() != 3425.5 {
		return nil, fmt.Errorf("data/wave7: unexpected SQL LEFT ASOF JOIN rows: %+v", asofSQLRes.Rows)
	}

	printBatches, err := eng.ScanTableVectorized(ctx, "_w7_prints", []string{"sym", "ts", "qty"}, 64)
	if err != nil {
		return nil, fmt.Errorf("data/wave7: ScanTableVectorized(_w7_prints): %w", err)
	}
	quoteBatches, err := eng.ScanTableVectorized(ctx, "_w7_quotes", []string{"sym", "ts", "mid"}, 64)
	if err != nil {
		return nil, fmt.Errorf("data/wave7: ScanTableVectorized(_w7_quotes): %w", err)
	}
	asofVecBatch, err := sqlite.ExecuteVectorizedAsofJoin(printBatches, quoteBatches, 0, 1, 0, 1, true)
	if err != nil || asofVecBatch.RowCount != 4 {
		return nil, fmt.Errorf("data/wave7: ExecuteVectorizedAsofJoin failed: batch=%+v err=%v", asofVecBatch, err)
	}

	// -------------------------------------------------------------------------
	// 2. Parquet v0.2.0: Split-Block Bloom Filter Pruning + Column Projection
	// -------------------------------------------------------------------------
	pqSchema := []parquet.ColumnSchema{
		{Name: "acct_id", Type: parquet.ColInt64},
		{Name: "symbol", Type: parquet.ColString},
		{Name: "notional", Type: parquet.ColFloat64},
		{Name: "audit_blob", Type: parquet.ColString},
	}
	pqWriter := parquet.NewColumnarTableWriter(pqSchema)
	pqWriter.SetBloomFPP(0.001)
	heavyBlob := strings.Repeat("RAWGO_LAKEHOUSE_UNPROJECTED_COLUMN_", 200)

	// RowGroup 1: ZoneMap [100, 1000] overlaps 500, but SplitBlockBloomFilter prunes 500!
	if err := pqWriter.WriteRowGroup(parquet.ColumnarRowGroupBatch{
		NumRows:     4,
		Int64Cols:   map[string][]int64{"acct_id": {100, 200, 300, 1000}},
		StringCols:  map[string][]string{"symbol": {"BTC", "ETH", "SOL", "ADA"}, "audit_blob": {heavyBlob, heavyBlob, heavyBlob, heavyBlob}},
		Float64Cols: map[string][]float64{"notional": {1000.5, 2000.25, 3000.75, 4000.0}},
	}); err != nil {
		return nil, fmt.Errorf("data/wave7: parquet WriteRowGroup 1: %w", err)
	}
	// RowGroup 2: contains acct_id = 500 -> scanned!
	if err := pqWriter.WriteRowGroup(parquet.ColumnarRowGroupBatch{
		NumRows:     4,
		Int64Cols:   map[string][]int64{"acct_id": {100, 500, 500, 900}},
		StringCols:  map[string][]string{"symbol": {"BTC", "NVDA", "TSLA", "ETH"}, "audit_blob": {heavyBlob, heavyBlob, heavyBlob, heavyBlob}},
		Float64Cols: map[string][]float64{"notional": {950.0, 12500.5, 8750.25, 1100.0}},
	}); err != nil {
		return nil, fmt.Errorf("data/wave7: parquet WriteRowGroup 2: %w", err)
	}
	// RowGroup 3: ZoneMap [5000, 8000] pruned by ZoneMap!
	if err := pqWriter.WriteRowGroup(parquet.ColumnarRowGroupBatch{
		NumRows:     4,
		Int64Cols:   map[string][]int64{"acct_id": {5000, 6000, 7000, 8000}},
		StringCols:  map[string][]string{"symbol": {"NVDA", "NVDA", "NVDA", "NVDA"}, "audit_blob": {heavyBlob, heavyBlob, heavyBlob, heavyBlob}},
		Float64Cols: map[string][]float64{"notional": {100.0, 200.0, 300.0, 400.0}},
	}); err != nil {
		return nil, fmt.Errorf("data/wave7: parquet WriteRowGroup 3: %w", err)
	}

	pqRaw, err := pqWriter.Bytes()
	if err != nil {
		return nil, fmt.Errorf("data/wave7: parquet Bytes: %w", err)
	}
	pqScanner, err := parquet.NewColumnarTableScanner(pqRaw)
	if err != nil {
		return nil, fmt.Errorf("data/wave7: NewColumnarTableScanner: %w", err)
	}
	pqScanRes, err := pqScanner.Scan(parquet.ColumnarScanOptions{
		ProjectedColumns: []string{"acct_id", "symbol", "notional"},
		Predicates: []parquet.ColumnPredicate{
			parquet.EqInt64("acct_id", 500),
			parquet.InString("symbol", "NVDA", "TSLA"),
		},
	})
	if err != nil {
		return nil, fmt.Errorf("data/wave7: parquet Scan: %w", err)
	}
	if pqScanRes.Stats.BloomPruned != 1 || pqScanRes.Stats.ZoneMapPruned != 1 ||
		pqScanRes.Stats.BytesSkipped <= pqScanRes.Stats.BytesRead || len(pqScanRes.Rows) != 2 {
		return nil, fmt.Errorf("data/wave7: unexpected parquet scan result: stats=%+v rows=%d", pqScanRes.Stats, len(pqScanRes.Rows))
	}
	if _, leaked := pqScanRes.Rows[0]["audit_blob"]; leaked {
		return nil, fmt.Errorf("data/wave7: unprojected column audit_blob leaked into output")
	}

	// -------------------------------------------------------------------------
	// 3. Roaring v0.2.0: 64-Bit Roaring64Bitmap, Zero-Alloc Estimators & Binary Codec
	// -------------------------------------------------------------------------
	bmA := roaring.Of64(1, 2, 3, (uint64(7)<<32)|42, (uint64(9)<<32)|99)
	bmA.AddRange((uint64(3)<<32)|1000, (uint64(3)<<32)|5000)
	bmB := roaring.Of64(2, 3, 8, (uint64(7)<<32)|42, (uint64(11)<<32)|77)
	bmB.AddRange((uint64(3)<<32)|3000, (uint64(3)<<32)|6000)

	andCard := bmA.AndCardinality(bmB)
	orCard := bmA.OrCardinality(bmB)
	jaccard := bmA.JaccardIndex(bmB)
	wantJaccard := float64(andCard) / float64(orCard)
	if andCard != bmA.And(bmB).Cardinality() || math.Abs(jaccard-wantJaccard) > 1e-12 {
		return nil, fmt.Errorf("data/wave7: Roaring64 cardinality/jaccard mismatch: and=%d jaccard=%v", andCard, jaccard)
	}
	bmBytes, err := bmA.MarshalBinary()
	if err != nil {
		return nil, fmt.Errorf("data/wave7: Roaring64 MarshalBinary: %w", err)
	}
	bmDecoded := roaring.NewRoaring64Bitmap()
	if err := bmDecoded.UnmarshalBinary(bmBytes); err != nil {
		return nil, fmt.Errorf("data/wave7: Roaring64 UnmarshalBinary: %w", err)
	}
	roaringRT := bmDecoded.Cardinality() == bmA.Cardinality() && bmDecoded.AndCardinality(bmA) == bmA.Cardinality()
	if !roaringRT {
		return nil, fmt.Errorf("data/wave7: Roaring64 binary round-trip mismatch")
	}

	// -------------------------------------------------------------------------
	// 4. Erasure v0.2.0: Cauchy RS + Azure LRC Local Repair + Blind Syndrome Scrub
	// -------------------------------------------------------------------------
	crs, err := erasure.NewCauchyRSCodec(6, 3)
	if err != nil {
		return nil, fmt.Errorf("data/wave7: NewCauchyRSCodec: %w", err)
	}
	rsOrig := make([][]byte, 9)
	rsWork := make([][]byte, 9)
	for i := 0; i < 9; i++ {
		rsOrig[i] = make([]byte, 512)
		if i < 6 {
			for b := 0; b < 512; b++ {
				rsOrig[i][b] = byte((i*41 + b*17 + 11) & 0xFF)
			}
		}
	}
	if err := crs.EncodeShards(rsOrig); err != nil {
		return nil, fmt.Errorf("data/wave7: CauchyRS EncodeShards: %w", err)
	}
	for i := 0; i < 9; i++ {
		rsWork[i] = append([]byte(nil), rsOrig[i]...)
	}
	// Inject unannounced silent bit-rot into shard 4 (no seal hints: seals == nil!)
	rsWork[4][19] ^= 0x5A
	rsWork[4][255] ^= 0xC3
	rsAudit, err := erasure.ScrubAndLocateCorruptedShard(crs, rsWork, nil)
	if err != nil || !rsAudit.SilentCorruptionFound || !rsAudit.LocatedViaSyndrome || !rsAudit.Repaired ||
		!rsAudit.PostRepairVerified || !bytes.Equal(rsWork[4], rsOrig[4]) {
		return nil, fmt.Errorf("data/wave7: CauchyRS blind syndrome scrub failed: audit=%+v err=%v", rsAudit, err)
	}

	lrc, err := erasure.NewLRCCodec(6, 2, 2)
	if err != nil {
		return nil, fmt.Errorf("data/wave7: NewLRCCodec: %w", err)
	}
	lrcOrig := make([][]byte, lrc.TotalShards())
	for i := 0; i < lrc.TotalShards(); i++ {
		lrcOrig[i] = make([]byte, 512)
		if i < 6 {
			for b := 0; b < 512; b++ {
				lrcOrig[i][b] = byte((i*29 + b*23 + 3) & 0xFF)
			}
		}
	}
	if err := lrc.EncodeShards(lrcOrig); err != nil {
		return nil, fmt.Errorf("data/wave7: LRC EncodeShards: %w", err)
	}
	lrcLocal := make([][]byte, len(lrcOrig))
	for i := range lrcOrig {
		lrcLocal[i] = append([]byte(nil), lrcOrig[i]...)
	}
	clear(lrcLocal[2])
	localReads, err := lrc.RepairSingleShardLocal(lrcLocal, 2)
	if err != nil || len(localReads) != 3 || !bytes.Equal(lrcLocal[2], lrcOrig[2]) {
		return nil, fmt.Errorf("data/wave7: LRC RepairSingleShardLocal failed: reads=%v err=%v", localReads, err)
	}

	lrcRotted := make([][]byte, len(lrcOrig))
	for i := range lrcOrig {
		lrcRotted[i] = append([]byte(nil), lrcOrig[i]...)
	}
	lrcRotted[5][77] ^= 0xA5
	lrcAudit, err := lrc.ScrubAndLocateCorruptedShard(lrcRotted, nil)
	if err != nil || !lrcAudit.Repaired || !lrcAudit.PostRepairVerified || !bytes.Equal(lrcRotted[5], lrcOrig[5]) {
		return nil, fmt.Errorf("data/wave7: LRC blind syndrome scrub failed: audit=%+v err=%v", lrcAudit, err)
	}

	return &SQLiteV014ParquetRoaringLRCReport{
		SQLiteVersion:                 sqlite.Version,
		ParquetVersion:                parquet.Version,
		RoaringVersion:                roaring.Version,
		ErasureVersion:                erasure.Version,
		DPccpRelations:                len(relations),
		DPccpConnectedSubgraphs:       dpPlan.ConnectedSubgraphsEvaluated,
		DPccpLeafOrder:                dpPlan.LeafOrder,
		BloomHashJoinMatchedRows:      bloomStats.MatchedRows,
		BloomHashJoinFilteredRows:     bloomStats.BloomFilteredRows,
		SQLAsofJoinRows:               len(asofSQLRes.Rows),
		VectorizedAsofJoinRows:        asofVecBatch.RowCount,
		ParquetTotalRowGroups:         pqScanRes.Stats.TotalRowGroups,
		ParquetZoneMapPruned:          pqScanRes.Stats.ZoneMapPruned,
		ParquetBloomPruned:            pqScanRes.Stats.BloomPruned,
		ParquetBytesSkipped:           int64(pqScanRes.Stats.BytesSkipped),
		ParquetProjectedRows:          len(pqScanRes.Rows),
		Roaring64CardinalityA:         bmA.Cardinality(),
		Roaring64AndCardinality:       andCard,
		Roaring64Jaccard:              jaccard,
		Roaring64RoundTripVerified:    roaringRT,
		CauchyRSBlindSyndromeRepaired: rsAudit.Repaired && rsAudit.PostRepairVerified,
		LRCLocalRepairShardsRead:      len(localReads),
		LRCBlindSyndromeRepaired:      lrcAudit.Repaired && lrcAudit.PostRepairVerified,
		AllCertified:                  true,
	}, nil
}
