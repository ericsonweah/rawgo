package data

import (
	"bytes"
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/csa"
	"github.com/ericsonweah/rawgo/primitives/fst"
	"github.com/ericsonweah/rawgo/primitives/sais"
	"github.com/ericsonweah/rawgo/primitives/sharding"
	"github.com/ericsonweah/rawgo/primitives/sqlite"
)

// SQLiteV016FSTSAISCSAShardingReport summarizes end-to-end verification of Data Pack Wave 9:
//   - sqlite v0.16.0 (Adaptive Query Execution Broadcast & Skew-Split Joins, Algebraic Z-Bag
//     Incremental Materialized Views with extremum retraction, and SQL PIVOT / UNPIVOT)
//   - fst v0.2.0 (Mihov-Maurel MinimalFSTBuilder, 0-alloc flat CompiledFST Get/CommonPrefixSearch/RangeIter,
//     and Schulz-Mihov Levenshtein Automaton Damerau fuzzy intersection)
//   - sais v0.2.0 (O(n) SA-IS, Kärkkäinen-Manzini-Puglisi Phi-LCP, EnhancedSuffixArray O(1) LCE,
//     supermaximal repeats, and exact distinct substring counting)
//   - csa v0.2.0 (Grossi-Vitter-Sadakane Elias-Fano Psi Self-Index Count, Locate, and original-text-free Extract)
//   - sharding v0.2.0 (JumpConsistentHashBuckets, Google Maglev M=65537 lookup/disruption, and 4-phase
//     online ShardSplitOrchestrator READ_OLD -> BACKFILL_SHADOW -> DUAL_WRITE_CATCHUP -> ATOMIC_CUTOVER)
type SQLiteV016FSTSAISCSAShardingReport struct {
	SQLiteVersion                 string  `json:"sqlite_version"`
	FSTVersion                    string  `json:"fst_version"`
	SAISVersion                   string  `json:"sais_version"`
	CSAVersion                    string  `json:"csa_version"`
	ShardingVersion               string  `json:"sharding_version"`
	AQEBroadcastConverted         bool    `json:"aqe_broadcast_converted"`
	AQESkewDetected               bool    `json:"aqe_skew_detected"`
	AQESkewMaxPartitionUnmit      int64   `json:"aqe_skew_max_partition_unmitigated"`
	AQESkewMaxPartitionActual     int64   `json:"aqe_skew_max_partition_actual"`
	IVMExtremumFallbacks          int64   `json:"ivm_extremum_fallbacks"`
	IVMParityVerified             bool    `json:"ivm_parity_verified"`
	PivotRowsReturned             int     `json:"pivot_rows_returned"`
	UnpivotRoundTripRows          int     `json:"unpivot_roundtrip_rows"`
	FSTCompiledBytes              int     `json:"fst_compiled_bytes"`
	FSTRegistryHits               int     `json:"fst_registry_hits"`
	FSTCommonPrefixes             int     `json:"fst_common_prefixes"`
	FSTRangeCount                 int     `json:"fst_range_count"`
	FSTFuzzyDamerauHits           int     `json:"fst_fuzzy_damerau_hits"`
	SAISDistinctSubstrings        int64   `json:"sais_distinct_substrings"`
	SAISSupermaximalRepeats       int     `json:"sais_supermaximal_repeats"`
	SAISLCEVerified               bool    `json:"sais_lce_verified"`
	CSACountHits                  int     `json:"csa_count_hits"`
	CSASpaceBytes                 int     `json:"csa_space_bytes"`
	CSARawSABytes                 int     `json:"csa_raw_sa_bytes"`
	CSAExtractExactOK             bool    `json:"csa_extract_exact_ok"`
	JumpConsistentMonotoneRatio   float64 `json:"jump_consistent_monotone_ratio"`
	MaglevTableSize               int     `json:"maglev_table_size"`
	MaglevDisruptionRatio         float64 `json:"maglev_disruption_ratio"`
	ShardSplitBackfilledKeys      int     `json:"shard_split_backfilled_keys"`
	ShardSplitCDCReplayed         int     `json:"shard_split_cdc_replayed"`
	ShardSplitParityVerified      bool    `json:"shard_split_parity_verified"`
	ShardSplitCounterExact        int64   `json:"shard_split_counter_exact"`
	AllCertified                  bool    `json:"all_certified"`
}

// ProbeSQLiteV016FSTSAISCSAAndSharding executes the Data Pack Wave 9 query engine, succinct stringology, and sharding suite.
func ProbeSQLiteV016FSTSAISCSAAndSharding(ctx context.Context, eng *sqlite.Engine) (*SQLiteV016FSTSAISCSAShardingReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	if eng == nil {
		tmpEng, err := sqlite.OpenEngine(":memory:")
		if err != nil {
			return nil, fmt.Errorf("data/wave9: open in-memory sqlite: %w", err)
		}
		defer func() { _ = tmpEng.Close() }()
		eng = tmpEng
	}
	eng.SetVectorizedExecutionEnabled(true)
	eng.SetAdaptiveExecutionEnabled(true)

	// -------------------------------------------------------------------------
	// 1. SQLite v0.16.0: AQE (Broadcast + Skew-Split), Z-Bag IVM, PIVOT/UNPIVOT
	// -------------------------------------------------------------------------
	var ddl strings.Builder
	ddl.WriteString(`
		CREATE TABLE w9_dim_desks (desk_id TEXT PRIMARY KEY, region TEXT NOT NULL, active INTEGER NOT NULL) STRICT;
		INSERT INTO w9_dim_desks VALUES
			('FX_HOT', 'NYC', 1),
			('RATES_A', 'LDN', 1),
			('RATES_B', 'SGP', 1),
			('LEGACY', 'ZUR', 0);

		CREATE TABLE w9_fact_trades (trade_id INTEGER PRIMARY KEY, desk_id TEXT NOT NULL, notional INTEGER NOT NULL, quarter TEXT NOT NULL) STRICT;
		INSERT INTO w9_fact_trades VALUES `)
	for i := 1; i <= 180; i++ {
		if i > 1 {
			ddl.WriteByte(',')
		}
		desk := "FX_HOT"
		qtr := "Q1"
		if i > 150 {
			if i%2 == 0 {
				desk = "RATES_A"
				qtr = "Q2"
			} else {
				desk = "RATES_B"
			}
		} else if i%3 == 0 {
			qtr = "Q2"
		}
		fmt.Fprintf(&ddl, "(%d, '%s', %d, '%s')", i, desk, int64(i)*100, qtr)
	}
	ddl.WriteByte(';')
	if _, err := eng.Exec(ctx, ddl.String()); err != nil {
		return nil, fmt.Errorf("data/wave9: sqlite bootstrap failed: %w", err)
	}

	// 1a. AQE runtime switch from planned SortMergeJoin -> BroadcastHashJoin when filtered build < threshold
	_, bcastStats, err := sqlite.ExecuteAdaptiveJoinPlan(ctx, eng, sqlite.AdaptiveJoinConfig{
		PlannedStrategy:       sqlite.AdaptiveStrategySortMerge,
		BroadcastRowThreshold: 16,
		BuildTable:            "w9_dim_desks",
		BuildWhere:            "active = 1",
		BuildKeyColumn:        "desk_id",
		BuildProjectColumns:   []string{"desk_id", "region"},
		ProbeTable:            "w9_fact_trades",
		ProbeKeyColumn:        "desk_id",
		ProbeProjectColumns:   []string{"trade_id", "desk_id", "notional"},
	})
	if err != nil || !bcastStats.ConvertedToBroadcast || bcastStats.OutputRows != 180 {
		return nil, fmt.Errorf("data/wave9: AQE broadcast switch failed: stats=%+v err=%v", bcastStats, err)
	}

	// 1b. AQE heavy-hitter Zipf skew detection & SkewSplitPartitionedHashJoin (BroadcastRowThreshold=1 < 3 build rows)
	_, skewStats, err := sqlite.ExecuteAdaptiveJoinPlan(ctx, eng, sqlite.AdaptiveJoinConfig{
		PlannedStrategy:        sqlite.AdaptiveStrategyPartitionedHash,
		BroadcastRowThreshold:  1,
		SkewSplitFactor:        4,
		SkewRatioThreshold:     2.0,
		SkewMinHeavyHitterRows: 50,
		NumPartitions:          8,
		Workers:                4,
		BuildTable:             "w9_dim_desks",
		BuildWhere:             "active = 1",
		BuildKeyColumn:         "desk_id",
		BuildProjectColumns:    []string{"desk_id", "region"},
		ProbeTable:             "w9_fact_trades",
		ProbeKeyColumn:         "desk_id",
		ProbeProjectColumns:    []string{"trade_id", "desk_id", "notional"},
	})
	if err != nil || !skewStats.SkewDetected || skewStats.MaxPartitionProbeRowsActual >= skewStats.MaxPartitionProbeRowsUnmitigated || skewStats.OutputRows != 180 {
		return nil, fmt.Errorf("data/wave9: AQE skew-split join failed: stats=%+v err=%v", skewStats, err)
	}

	// 1c. Algebraic Z-Bag Incremental Materialized View (SQL CREATE INCREMENTAL VIEW + ApplyIVMDelta with MAX retraction)
	if _, err := eng.Exec(ctx, `
		CREATE TABLE w9_ivm_orders (id INTEGER PRIMARY KEY, acct TEXT NOT NULL, amount INTEGER NOT NULL) STRICT;
		INSERT INTO w9_ivm_orders VALUES (1, 'A1', 200), (2, 'A1', 900), (3, 'A2', 450);
		CREATE INCREMENTAL VIEW w9_ivm_acct_summary AS
			SELECT acct, COUNT(*) AS cnt, SUM(amount) AS total_amt, MAX(amount) AS max_amt
			FROM w9_ivm_orders
			GROUP BY acct;
	`); err != nil {
		return nil, fmt.Errorf("data/wave9: CREATE INCREMENTAL VIEW failed: %w", err)
	}
	// Programmatic CreateIncrementalView + ApplyIVMDelta retracting the current MAX(amount)=900 row!
	mv, err := sqlite.CreateIncrementalView(ctx, eng, "w9_ivm_prog",
		`SELECT acct, COUNT(*) AS cnt, SUM(amount) AS total_amt, MAX(amount) AS max_amt FROM w9_ivm_orders GROUP BY acct`)
	if err != nil || mv == nil {
		return nil, fmt.Errorf("data/wave9: CreateIncrementalView failed: %w", err)
	}
	// Delete row (2, 'A1', 900) and insert (4, 'A1', 350) both in base table (triggering SQL IVM) and on w9_ivm_prog via ApplyIVMDelta:
	ivmStats, err := sqlite.ApplyIVMDelta(ctx, eng, "w9_ivm_prog", []sqlite.IVMDeltaRow{
		{Table: "w9_ivm_orders", Values: []sqlite.Value{sqlite.IntValue(2), sqlite.TextValue("A1"), sqlite.IntValue(900)}, Weight: -1},
		{Table: "w9_ivm_orders", Values: []sqlite.Value{sqlite.IntValue(4), sqlite.TextValue("A1"), sqlite.IntValue(350)}, Weight: +1},
	})
	if err != nil {
		return nil, fmt.Errorf("data/wave9: ApplyIVMDelta failed: %w", err)
	}
	ivmQR, err := eng.Query(ctx, `SELECT cnt, total_amt, max_amt FROM w9_ivm_prog WHERE acct = 'A1'`)
	if err != nil || len(ivmQR.Rows) != 1 {
		return nil, fmt.Errorf("data/wave9: query w9_ivm_prog failed: res=%+v err=%v", ivmQR, err)
	}
	ivmParityOK := ivmQR.Rows[0][0].Int64() == 2 && ivmQR.Rows[0][1].Int64() == 550 && ivmQR.Rows[0][2].Int64() == 350
	if !ivmParityOK || ivmStats.ExtremumFallbacks < 1 {
		return nil, fmt.Errorf("data/wave9: IVM extremum retraction mismatch: row=%v stats=%+v", ivmQR.Rows[0], ivmStats)
	}

	// 1d. Native SQL PIVOT & UNPIVOT relational operators
	if _, err := eng.Exec(ctx, `
		CREATE TABLE w9_quarterly_rev (desk TEXT NOT NULL, quarter TEXT NOT NULL, rev INTEGER NOT NULL) STRICT;
		INSERT INTO w9_quarterly_rev VALUES
			('FX', 'Q1', 1200), ('FX', 'Q2', 1500),
			('RATES', 'Q1', 800), ('RATES', 'Q2', 950);
	`); err != nil {
		return nil, fmt.Errorf("data/wave9: seed w9_quarterly_rev: %w", err)
	}
	pivotQR, err := eng.Query(ctx, `
		SELECT desk, q1_rev, q2_rev
		FROM w9_quarterly_rev
		PIVOT (SUM(rev) FOR quarter IN ('Q1' AS q1_rev, 'Q2' AS q2_rev)) AS p
		ORDER BY desk ASC
	`)
	if err != nil || len(pivotQR.Rows) != 2 || pivotQR.Rows[0][1].Int64() != 1200 || pivotQR.Rows[0][2].Int64() != 1500 {
		return nil, fmt.Errorf("data/wave9: SQL PIVOT failed: res=%+v err=%v", pivotQR, err)
	}
	unpivotQR, err := eng.Query(ctx, `
		SELECT desk, quarter, rev
		FROM (
			SELECT desk, q1_rev, q2_rev
			FROM w9_quarterly_rev
			PIVOT (SUM(rev) FOR quarter IN ('Q1' AS q1_rev, 'Q2' AS q2_rev)) AS p
		) AS wide
		UNPIVOT (rev FOR quarter IN (q1_rev AS 'Q1', q2_rev AS 'Q2')) AS u
		ORDER BY desk ASC, quarter ASC
	`)
	if err != nil || len(unpivotQR.Rows) != 4 || unpivotQR.Rows[3][2].Int64() != 950 {
		return nil, fmt.Errorf("data/wave9: SQL UNPIVOT round-trip failed: res=%+v err=%v", unpivotQR, err)
	}

	// -------------------------------------------------------------------------
	// 2. fst v0.2.0: MinimalFSTBuilder, Flat CompiledFST & Levenshtein Automaton
	// -------------------------------------------------------------------------
	fstBuilder := fst.NewMinimalFSTBuilder()
	sortedEntries := []fst.LexiconEntry{
		{Key: "fx", Value: 10},
		{Key: "fx/eurusd", Value: 101},
		{Key: "fx/eurusd/spot", Value: 1010},
		{Key: "fx/gbpusd", Value: 102},
		{Key: "fx/usdjpy", Value: 103},
		{Key: "rates/sofr", Value: 201},
		{Key: "rates/sonia", Value: 202},
		{Key: "treasury", Value: 300},
	}
	for _, e := range sortedEntries {
		if err := fstBuilder.InsertString(e.Key, e.Value); err != nil {
			return nil, fmt.Errorf("data/wave9: MinimalFSTBuilder.InsertString: %w", err)
		}
	}
	compiledFromBuilder, err := fstBuilder.Finish()
	if err != nil {
		return nil, fmt.Errorf("data/wave9: MinimalFSTBuilder.Finish: %w", err)
	}
	compiledFST, err := fst.BuildCompiledFST(sortedEntries)
	if err != nil {
		return nil, fmt.Errorf("data/wave9: BuildCompiledFST: %w", err)
	}
	reloadedFST, err := fst.LoadCompiledFST(compiledFromBuilder.Bytes())
	if err != nil {
		return nil, fmt.Errorf("data/wave9: LoadCompiledFST: %w", err)
	}
	spotVal, spotOK := reloadedFST.Get([]byte("fx/eurusd/spot"))
	if !spotOK || spotVal != 1010 || compiledFST.Len() != len(sortedEntries) {
		return nil, fmt.Errorf("data/wave9: CompiledFST.Get mismatch: ok=%v val=%d", spotOK, spotVal)
	}
	prefixes := reloadedFST.CommonPrefixSearch([]byte("fx/eurusd/spot/T+2"))
	if len(prefixes) != 3 {
		return nil, fmt.Errorf("data/wave9: expected 3 common prefixes, got %d", len(prefixes))
	}
	rangeCount := 0
	it := reloadedFST.RangeIter([]byte("fx/a"), []byte("fx/z"))
	for it.Next() {
		rangeCount++
	}
	if rangeCount != 4 {
		return nil, fmt.Errorf("data/wave9: expected 4 keys in range [fx/a, fx/z], got %d", rangeCount)
	}
	levAuto, err := fst.NewLevenshteinAutomaton([]byte("trasury"), 1, true)
	if err != nil || levAuto == nil {
		return nil, fmt.Errorf("data/wave9: NewLevenshteinAutomaton: %w", err)
	}
	// Damerau transposition "treasruy" -> "treasury" in 1 edit
	fuzzyHits, err := fst.SearchFuzzyFST(reloadedFST, []byte("treasruy"), 1, true)
	if err != nil || len(fuzzyHits) == 0 {
		return nil, fmt.Errorf("data/wave9: SearchFuzzyFST Damerau failed: hits=%+v err=%v", fuzzyHits, err)
	}

	// -------------------------------------------------------------------------
	// 3. sais v0.2.0: BuildSAIS, BuildLCPPhi & EnhancedSuffixArray
	// -------------------------------------------------------------------------
	corpus := []byte("BANANA$BANDANA$BANANA#CABANA$")
	sa := sais.BuildSAIS(corpus)
	lcpPhi := sais.BuildLCPPhi(corpus, sa)
	esa := sais.BuildEnhancedSuffixArray(corpus)
	if len(sa) != len(corpus) || !slices.Equal(lcpPhi, esa.LCP) {
		return nil, fmt.Errorf("data/wave9: SA-IS / Phi-LCP mismatch")
	}
	// "BANANA$" starts at index 0 and index 15 (6 shared chars "BANANA")
	lceVal := esa.LCE(0, 15)
	lceVerified := lceVal == 6
	superRepeats := esa.FindSupermaximalRepeats(3)
	distinctSubs := esa.CountDistinctSubstrings()
	if !lceVerified || len(superRepeats) == 0 || distinctSubs <= 0 {
		return nil, fmt.Errorf("data/wave9: ESA verification failed: lce=%d repeats=%d distinct=%d", lceVal, len(superRepeats), distinctSubs)
	}

	// -------------------------------------------------------------------------
	// 4. csa v0.2.0: Elias-Fano Psi Self-Index Count, Locate & Text-Free Extract
	// -------------------------------------------------------------------------
	longCorpus := bytes.Repeat([]byte("RAWGO-SQLITE-AQE-IVM-PIVOT-CSA-INDEX|"), 24)
	selfCSA := csa.BuildSelfIndexCSA(longCorpus, 8)
	pat := []byte("AQE-IVM-PIVOT")
	csaCnt := selfCSA.Count(pat)
	csaLocs := selfCSA.Locate(pat)
	extracted := selfCSA.Extract(csaLocs[0], len(pat))
	csaExtractOK := csaCnt == 24 && len(csaLocs) == 24 && bytes.Equal(extracted, pat) && selfCSA.SpaceBytes() < selfCSA.RawSABytes()
	if !csaExtractOK {
		return nil, fmt.Errorf("data/wave9: CSA self-index check failed: cnt=%d space=%d raw=%d",
			csaCnt, selfCSA.SpaceBytes(), selfCSA.RawSABytes())
	}

	// -------------------------------------------------------------------------
	// 5. sharding v0.2.0: JumpConsistentHash, Maglev M=65537 & Live Shard Split
	// -------------------------------------------------------------------------
	movedOnAdd := 0
	const sampleKeys = 2000
	for k := uint64(0); k < sampleKeys; k++ {
		b8 := sharding.JumpConsistentHashBuckets(k*0x9e3779b97f4a7c15, 8)
		b9 := sharding.JumpConsistentHashBuckets(k*0x9e3779b97f4a7c15, 9)
		if b8 != b9 {
			if b9 != 8 {
				return nil, fmt.Errorf("data/wave9: JumpConsistentHash violated monotonicity: %d -> %d", b8, b9)
			}
			movedOnAdd++
		}
	}
	jumpMoveRatio := float64(movedOnAdd) / float64(sampleKeys)

	maglev4, err := sharding.NewMaglevTable([]string{"shard-0", "shard-1", "shard-2", "shard-3"})
	if err != nil {
		return nil, fmt.Errorf("data/wave9: NewMaglevTable(4): %w", err)
	}
	maglev5, err := sharding.NewMaglevTable([]string{"shard-0", "shard-1", "shard-2", "shard-3", "shard-4"})
	if err != nil {
		return nil, fmt.Errorf("data/wave9: NewMaglevTable(5): %w", err)
	}
	disruption, err := maglev4.DisruptionRatio(maglev5)
	if err != nil || maglev4.Lookup("acct:sovereign-01") == "" || disruption > 0.30 {
		return nil, fmt.Errorf("data/wave9: Maglev disruption check failed: ratio=%.4f err=%v", disruption, err)
	}

	parentShard := sharding.NewRangeShard("shard-p0", "acct:0000", "acct:9999")
	splitter, err := sharding.NewShardSplitOrchestrator(parentShard, "acct:5000", "shard-left", "shard-right", 16)
	if err != nil {
		return nil, fmt.Errorf("data/wave9: NewShardSplitOrchestrator: %w", err)
	}
	for i := 0; i < 40; i++ {
		k := fmt.Sprintf("acct:%04d", i*200+100)
		if _, err := splitter.Put(k, []byte("v1")); err != nil {
			return nil, fmt.Errorf("data/wave9: splitter initial Put: %w", err)
		}
	}
	backfilled, err := splitter.RunBackfillShadow()
	if err != nil {
		return nil, fmt.Errorf("data/wave9: RunBackfillShadow: %w", err)
	}
	// Concurrent live mutations during BACKFILL_SHADOW + idempotent counter increment replay
	if _, err := splitter.Put("acct:2500", []byte("live-shadow"), "mut-shadow-1"); err != nil {
		return nil, err
	}
	if _, _, err := splitter.IncrementCounter("acct:7500", 100, "mut-inc-1"); err != nil {
		return nil, err
	}
	// Duplicate mutation ID must be deduplicated with zero double-application
	if _, _, err := splitter.IncrementCounter("acct:7500", 100, "mut-inc-1"); err != nil {
		return nil, err
	}
	replayed, err := splitter.RunDualWriteCatchup()
	if err != nil {
		return nil, fmt.Errorf("data/wave9: RunDualWriteCatchup: %w", err)
	}
	if _, _, err := splitter.IncrementCounter("acct:7500", 50, "mut-inc-2"); err != nil {
		return nil, err
	}
	cutoverRep, err := splitter.AtomicCutover()
	if err != nil || !cutoverRep.ParityVerified {
		return nil, fmt.Errorf("data/wave9: AtomicCutover failed: rep=%+v err=%v", cutoverRep, err)
	}
	finalCnt, cntOK, err := splitter.GetCounter("acct:7500")
	if err != nil || !cntOK || finalCnt != 150 {
		return nil, fmt.Errorf("data/wave9: post-cutover counter = %d (ok=%v err=%v), want 150", finalCnt, cntOK, err)
	}

	return &SQLiteV016FSTSAISCSAShardingReport{
		SQLiteVersion:                 sqlite.Version,
		FSTVersion:                    fst.Version,
		SAISVersion:                   sais.Version,
		CSAVersion:                    csa.Version,
		ShardingVersion:               "v" + sharding.Version,
		AQEBroadcastConverted:         bcastStats.ConvertedToBroadcast,
		AQESkewDetected:               skewStats.SkewDetected,
		AQESkewMaxPartitionUnmit:      skewStats.MaxPartitionProbeRowsUnmitigated,
		AQESkewMaxPartitionActual:     skewStats.MaxPartitionProbeRowsActual,
		IVMExtremumFallbacks:          ivmStats.ExtremumFallbacks,
		IVMParityVerified:             ivmParityOK,
		PivotRowsReturned:             len(pivotQR.Rows),
		UnpivotRoundTripRows:          len(unpivotQR.Rows),
		FSTCompiledBytes:              reloadedFST.SizeBytes(),
		FSTRegistryHits:               fstBuilder.RegistryHits(),
		FSTCommonPrefixes:             len(prefixes),
		FSTRangeCount:                 rangeCount,
		FSTFuzzyDamerauHits:           len(fuzzyHits),
		SAISDistinctSubstrings:        distinctSubs,
		SAISSupermaximalRepeats:       len(superRepeats),
		SAISLCEVerified:               lceVerified,
		CSACountHits:                  csaCnt,
		CSASpaceBytes:                 selfCSA.SpaceBytes(),
		CSARawSABytes:                 selfCSA.RawSABytes(),
		CSAExtractExactOK:             csaExtractOK,
		JumpConsistentMonotoneRatio:   jumpMoveRatio,
		MaglevTableSize:               maglev4.TableSize(),
		MaglevDisruptionRatio:         disruption,
		ShardSplitBackfilledKeys:      backfilled,
		ShardSplitCDCReplayed:         replayed,
		ShardSplitParityVerified:      cutoverRep.ParityVerified,
		ShardSplitCounterExact:        finalCnt,
		AllCertified:                  true,
	}, nil
}
