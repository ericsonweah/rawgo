package data

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/primitives/aho"
	"github.com/ericsonweah/rawgo/primitives/arithcode"
	"github.com/ericsonweah/rawgo/primitives/bitap"
	"github.com/ericsonweah/rawgo/primitives/bplustree"
	"github.com/ericsonweah/rawgo/primitives/cdc"
	"github.com/ericsonweah/rawgo/primitives/crdt"
	"github.com/ericsonweah/rawgo/primitives/csa"
	"github.com/ericsonweah/rawgo/primitives/erasure"
	"github.com/ericsonweah/rawgo/primitives/eventsource"
	"github.com/ericsonweah/rawgo/primitives/fmindex"
	"github.com/ericsonweah/rawgo/primitives/fst"
	"github.com/ericsonweah/rawgo/primitives/kasai"
	"github.com/ericsonweah/rawgo/primitives/olap"
	"github.com/ericsonweah/rawgo/primitives/parquet"
	"github.com/ericsonweah/rawgo/primitives/repair"
	"github.com/ericsonweah/rawgo/primitives/roaring"
	"github.com/ericsonweah/rawgo/primitives/sais"
	"github.com/ericsonweah/rawgo/primitives/schemareg"
	"github.com/ericsonweah/rawgo/primitives/sharding"
	"github.com/ericsonweah/rawgo/primitives/sqlite"
	"github.com/ericsonweah/rawgo/primitives/succinct"
	"github.com/ericsonweah/rawgo/primitives/ukkonen"
)

// --- Consolidated from data_consolidated_bridge.go ---

// VerifyConsolidatedDomainPrimitives executes representative newly integrated standalone primitives for the data pack.
func (p *Pack) VerifyConsolidatedDomainPrimitives(ctx context.Context) (map[string]any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	spec1 := bplustree.PresetBPlusSpec("", "standalone-showcase")
	rep1, err := bplustree.ScanBPlusTree(spec1)
	if err != nil {
		return nil, err
	}
	spec2 := kasai.PresetKasaiSpec("", "standalone-showcase")
	rep2, err := kasai.ScanKasaiLCP(spec2)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"pack":          "data",
		"bplustree":     rep1,
		"kasai":         rep2,
		"all_certified": rep1 != nil && rep2 != nil,
	}, nil
}

// --- Consolidated from data_wave10_bridge.go ---

// SQLiteV017TextCompressionCQRSReport summarizes end-to-end verification of Data Pack Wave 10:
//   - sqlite v0.17.0 (SQL:2023 / Snowflake / DuckDB QUALIFY post-window filtering, SQL:1999
//     LEFT / CROSS / INNER JOIN LATERAL correlated subqueries, and CompressedZoneMapColumn
//     For-Delta + StringDict min/max/null block skipping + SQLite shadow BLOB persistence)
//   - ukkonen v0.2.0 (Streaming OnlineSuffixTree + GeneralizedSuffixTree k-doc LCS & MaximalRepeats)
//   - aho v0.2.0 (0-alloc CompiledDoubleArrayAC + LeftmostLongest + chunk-invariant StreamScanner)
//   - bitap v0.2.0 (Wu-Manber k-edit Levenshtein, Damerau transposition & Wildcard character-class Bitap)
//   - repair v0.2.0 (Larsson-Moffat Re-Pair BuildSLPIndex + O(h + L) ExtractSubstring without full decompression)
//   - arithcode v0.2.0 (4-way SIMD-style InterleavedRANSEncode/Decode <0.03 bits/sym gap + Order-1 Adaptive Coding)
//   - schemareg v0.2.0 (EvaluateCompatibility FULL_TRANSITIVE & BACKWARD_TRANSITIVE + bidirectional ProjectRecordBetweenVersions)
//   - eventsource v0.2.0 (SnapshotEventStore O(Delta) load + UpcasterChain v1->v2->v3 + ProjectionRunner exact-once deduplication)
type SQLiteV017TextCompressionCQRSReport struct {
	SQLiteVersion                    string  `json:"sqlite_version"`
	UkkonenVersion                   string  `json:"ukkonen_version"`
	AhoVersion                       string  `json:"aho_version"`
	BitapVersion                     string  `json:"bitap_version"`
	RePairVersion                    string  `json:"repair_version"`
	ArithCodeVersion                 string  `json:"arithcode_version"`
	SchemaRegVersion                 string  `json:"schemareg_version"`
	EventSourceVersion               string  `json:"eventsource_version"`
	QualifyFilteredRows              int     `json:"qualify_filtered_rows"`
	LateralLeftJoinRows              int     `json:"lateral_left_join_rows"`
	LateralNullPaddedPreserved       bool    `json:"lateral_null_padded_preserved"`
	ZoneMapInt64SkipRatio            float64 `json:"zonemap_int64_skip_ratio"`
	ZoneMapStringSkipRatio           float64 `json:"zonemap_string_skip_ratio"`
	ZoneMapShadowReloadVerified      bool    `json:"zonemap_shadow_reload_verified"`
	OnlineSuffixDistinctSubstrings   int64   `json:"online_suffix_distinct_substrings"`
	GeneralizedSuffixLCS             string  `json:"generalized_suffix_lcs"`
	GeneralizedMaximalRepeats        int     `json:"generalized_maximal_repeats"`
	AhoDoubleArrayStates             int     `json:"aho_double_array_states"`
	AhoMatchesFound                  int     `json:"aho_matches_found"`
	AhoStreamParityVerified          bool    `json:"aho_stream_parity_verified"`
	BitapDamerauTranspositionMatched bool    `json:"bitap_damerau_transposition_matched"`
	BitapWildcardMatches             int     `json:"bitap_wildcard_matches"`
	RePairSLPCompressionRatio        float64 `json:"repair_slp_compression_ratio"`
	RePairSLPSubstringExactOK        bool    `json:"repair_slp_substring_exact_ok"`
	InterleavedRANSShannonGapBits    float64 `json:"interleaved_rans_shannon_gap_bits"`
	Order1BeatsOrder0Verified        bool    `json:"order1_beats_order0_verified"`
	SchemaFullTransitiveCompatible   bool    `json:"schema_full_transitive_compatible"`
	SchemaTransitiveNarrowRejected   bool    `json:"schema_transitive_narrow_rejected"`
	SchemaLensRoundTripVerified      bool    `json:"schema_lens_roundtrip_verified"`
	SnapshotVersionUsed              int     `json:"snapshot_version_used"`
	SnapshotDeltaEventsReplayed      int     `json:"snapshot_delta_events_replayed"`
	UpcasterImmutableRawLogOK        bool    `json:"upcaster_immutable_raw_log_ok"`
	ProjectionExactOnceTotal         int     `json:"projection_exact_once_total"`
	AllCertified                     bool    `json:"all_certified"`
}

// ProbeSQLiteV017TextCompressionAndCQRSSuite runs the Data Pack Wave 10 analytical SQL, succinct text/compression, and CQRS suite.
func ProbeSQLiteV017TextCompressionAndCQRSSuite(ctx context.Context, eng *sqlite.Engine) (*SQLiteV017TextCompressionCQRSReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	if eng == nil {
		tmpEng, err := sqlite.OpenEngine(":memory:")
		if err != nil {
			return nil, fmt.Errorf("data/wave10: open in-memory sqlite: %w", err)
		}
		defer func() { _ = tmpEng.Close() }()
		eng = tmpEng
	}

	// -------------------------------------------------------------------------
	// 1. SQLite v0.17.0: QUALIFY, LEFT JOIN LATERAL, and CompressedZoneMapColumn
	// -------------------------------------------------------------------------
	if _, err := eng.Exec(ctx, `
		CREATE TABLE IF NOT EXISTS w10_desks (
			id     INTEGER PRIMARY KEY,
			name   TEXT NOT NULL,
			budget INT NOT NULL
		) STRICT;
		DELETE FROM w10_desks;
		CREATE TABLE IF NOT EXISTS w10_fills (
			id      INTEGER PRIMARY KEY,
			desk_id INT NOT NULL,
			symbol  TEXT NOT NULL,
			pnl     INT NOT NULL
		) STRICT;
		DELETE FROM w10_fills;

		INSERT INTO w10_desks VALUES
			(1, 'FX_G10', 5000),
			(2, 'RATES',  3000),
			(3, 'DORMANT', 1000);

		INSERT INTO w10_fills VALUES
			(101, 1, 'EURUSD', 2400),
			(102, 1, 'USDJPY', 1800),
			(103, 1, 'GBPUSD',  650),
			(104, 2, 'UST10Y', 1950),
			(105, 2, 'BUND10', 1100),
			(106, 2, 'GILT10',  420);
	`); err != nil {
		return nil, fmt.Errorf("data/wave10: sqlite bootstrap failed: %w", err)
	}

	qualifyQR, err := eng.Query(ctx, `
		SELECT desk_id, symbol, pnl
		FROM w10_fills
		QUALIFY ROW_NUMBER() OVER (PARTITION BY desk_id ORDER BY pnl DESC, id ASC) <= 2
		ORDER BY desk_id ASC, pnl DESC
	`)
	if err != nil || len(qualifyQR.Rows) != 4 || qualifyQR.Rows[0][1].Text() != "EURUSD" || qualifyQR.Rows[3][1].Text() != "BUND10" {
		return nil, fmt.Errorf("data/wave10: QUALIFY query failed: rows=%d err=%v", len(qualifyQR.Rows), err)
	}

	lateralQR, err := eng.Query(ctx, `
		SELECT d.name, top2.symbol, top2.pnl
		FROM w10_desks d
		LEFT JOIN LATERAL (
			SELECT f.symbol, f.pnl
			FROM w10_fills f
			WHERE f.desk_id = d.id
			ORDER BY f.pnl DESC, f.id ASC
			LIMIT 2
		) AS top2 ON 1 = 1
		ORDER BY d.id ASC, top2.pnl DESC
	`)
	if err != nil || len(lateralQR.Rows) != 5 {
		return nil, fmt.Errorf("data/wave10: LEFT JOIN LATERAL failed: rows=%d err=%v", len(lateralQR.Rows), err)
	}
	lateralNullOK := lateralQR.Rows[4][0].Text() == "DORMANT" && lateralQR.Rows[4][1].IsNull() && lateralQR.Rows[4][2].IsNull()
	if !lateralNullOK {
		return nil, fmt.Errorf("data/wave10: expected NULL-padded LEFT JOIN LATERAL row for DORMANT, got %+v", lateralQR.Rows[4])
	}

	const zmRows = 8192
	const zmBlockSize = 128
	rowIDs := make([]int64, zmRows)
	tsVals := make([]int64, zmRows)
	tsValid := make([]bool, zmRows)
	partDays := make([]string, zmRows)
	dayValid := make([]bool, zmRows)
	for i := 0; i < zmRows; i++ {
		rowIDs[i] = int64(1 + i)
		if i%251 == 17 {
			continue
		}
		tsValid[i] = true
		dayValid[i] = true
		tsVals[i] = int64(1_760_000_000) + int64(i)*10
		partDays[i] = fmt.Sprintf("2026-day-%03d", i/128)
	}
	intZM, err := sqlite.BuildInt64ZoneMapColumn(rowIDs, tsVals, tsValid, sqlite.ZoneMapConfig{
		BlockSize:  zmBlockSize,
		ColumnName: "event_ts",
	})
	if err != nil {
		return nil, fmt.Errorf("data/wave10: BuildInt64ZoneMapColumn: %w", err)
	}
	strZM, err := sqlite.BuildStringDictZoneMapColumn(rowIDs, partDays, dayValid, sqlite.ZoneMapConfig{
		BlockSize:  zmBlockSize,
		ColumnName: "part_day",
	})
	if err != nil {
		return nil, fmt.Errorf("data/wave10: BuildStringDictZoneMapColumn: %w", err)
	}
	loTS := int64(1_760_000_000) + 4000*10
	hiTS := int64(1_760_000_000) + 4200*10
	intHits, intStats := intZM.FilterRowIDs(sqlite.ZoneMapRangeInt64(loTS, hiTS))
	strHits, strStats := strZM.FilterRowIDs(sqlite.ZoneMapRangeString("2026-day-030", "2026-day-031"))
	if len(intHits) == 0 || intStats.SkipRatio() <= 0.90 || len(strHits) == 0 || strStats.SkipRatio() <= 0.90 {
		return nil, fmt.Errorf("data/wave10: ZoneMap block skip <= 90%%: intSkip=%.4f strSkip=%.4f", intStats.SkipRatio(), strStats.SkipRatio())
	}
	if err := sqlite.PersistZoneMapShadowSegment(ctx, eng, "_rawgo_w10_zonemap_shadow", "fills.event_ts.seg0", intZM); err != nil {
		return nil, fmt.Errorf("data/wave10: PersistZoneMapShadowSegment: %w", err)
	}
	reloadedZM, err := sqlite.LoadZoneMapShadowSegment(ctx, eng, "_rawgo_w10_zonemap_shadow", "fills.event_ts.seg0")
	if err != nil {
		return nil, fmt.Errorf("data/wave10: LoadZoneMapShadowSegment: %w", err)
	}
	reloadedHits, reloadedStats := reloadedZM.FilterRowIDs(sqlite.ZoneMapRangeInt64(loTS, hiTS))
	zmReloadOK := len(reloadedHits) == len(intHits) && reloadedStats.SkipRatio() > 0.90
	if !zmReloadOK {
		return nil, fmt.Errorf("data/wave10: ZoneMap reload mismatch: got %d want %d", len(reloadedHits), len(intHits))
	}

	// -------------------------------------------------------------------------
	// 2. Ukkonen v0.2.0: OnlineSuffixTree & GeneralizedSuffixTree
	// -------------------------------------------------------------------------
	ost := ukkonen.NewOnlineSuffixTree()
	ost.ExtendBytes([]byte("abacabadabacabaeabacabadabacaba"))
	ostDist := ost.DistinctSubstringCount()
	ostLRS := ost.LongestRepeatedSubstring()
	if ostDist <= 0 || string(ostLRS) != "abacabadabacaba" || ost.CountOccurrences([]byte("abacaba")) != 4 {
		return nil, fmt.Errorf("data/wave10: OnlineSuffixTree mismatch: dist=%d lrs=%q", ostDist, ostLRS)
	}

	gst, err := ukkonen.BuildGeneralizedSuffixTreeStrings([]string{
		"tx_iso20022_settlement_quorum_v1",
		"tx_iso20022_settlement_quorum_v2",
		"tx_iso20022_settlement_archive",
	})
	if err != nil {
		return nil, fmt.Errorf("data/wave10: BuildGeneralizedSuffixTreeStrings: %w", err)
	}
	lcsAll, lcsDocIDs := gst.LongestCommonSubstringK(3)
	maxRepeats := gst.MaximalRepeats(6)
	if string(lcsAll) != "tx_iso20022_settlement_" || len(lcsDocIDs) != 3 || len(maxRepeats) == 0 {
		return nil, fmt.Errorf("data/wave10: GeneralizedSuffixTree mismatch: lcs=%q docs=%v", lcsAll, lcsDocIDs)
	}

	// -------------------------------------------------------------------------
	// 3. Aho-Corasick v0.2.0: CompiledDoubleArrayAC & StreamScanner
	// -------------------------------------------------------------------------
	acDFA, err := aho.CompileDoubleArrayACStrings([]string{
		"SELECT", "QUALIFY", "LATERAL", "PIVOT", "UNPIVOT", "SELECT DISTINCT",
	})
	if err != nil {
		return nil, fmt.Errorf("data/wave10: CompileDoubleArrayACStrings: %w", err)
	}
	sqlCorpus := []byte("SELECT DISTINCT d.name FROM desks d LEFT JOIN LATERAL (SELECT 1 QUALIFY r=1) UNPIVOT (v FOR k IN (a))")
	acAll := acDFA.FindAll(sqlCorpus)
	acLongest := acDFA.FindLeftmostLongestNonOverlapping(sqlCorpus)
	scanner := aho.NewStreamScanner(acDFA)
	streamedCount, err := scanner.ScanReader(bytes.NewReader(sqlCorpus), func(_ aho.Match) bool {
		return true
	})
	if err != nil {
		return nil, fmt.Errorf("data/wave10: StreamScanner.ScanReader: %w", err)
	}
	ahoStreamOK := streamedCount == len(acAll) && len(acLongest) >= 4 && acLongest[0].Pattern == "SELECT DISTINCT"
	if !ahoStreamOK {
		return nil, fmt.Errorf("data/wave10: Aho DoubleArray/Stream mismatch: streamed=%d all=%d longest=%+v", streamedCount, len(acAll), acLongest)
	}

	// -------------------------------------------------------------------------
	// 4. Bitap v0.2.0: Wu-Manber Levenshtein, Damerau & Wildcard Bitap
	// -------------------------------------------------------------------------
	wmLev, err := bitap.CompileWuManberBitap("qualify", 1)
	if err != nil {
		return nil, fmt.Errorf("data/wave10: CompileWuManberBitap: %w", err)
	}
	wmDam, err := bitap.CompileDamerauBitap("qualify", 1)
	if err != nil {
		return nil, fmt.Errorf("data/wave10: CompileDamerauBitap: %w", err)
	}
	// "qaulify" has adjacent transposition 'u'<->'a': Levenshtein=2 (rejected at k=1), Damerau=1 (matched at k=1)!
	damerauOK := !wmLev.ContainsApprox("sql qaulify clause") && wmDam.ContainsApprox("sql qaulify clause")
	wmWild, err := bitap.CompileWildcardBitap("acct_[a-z][a-z]??_[0-9]", 1, true)
	if err != nil {
		return nil, fmt.Errorf("data/wave10: CompileWildcardBitap: %w", err)
	}
	wildHits := wmWild.FindAllApprox("audit ACCT_US99_4 and 1-edit acct_eu10_X")
	if !damerauOK || len(wildHits) < 2 {
		return nil, fmt.Errorf("data/wave10: WuManberBitap mismatch: damerau=%v wildHits=%d", damerauOK, len(wildHits))
	}

	// -------------------------------------------------------------------------
	// 5. Re-Pair v0.2.0: BuildSLPIndex & O(h + L) ExtractSubstring
	// -------------------------------------------------------------------------
	var logBuf strings.Builder
	for i := 0; i < 120; i++ {
		fmt.Fprintf(&logBuf, `{"seq":%03d,"svc":"cqrs-ledger","sql":"INSERT INTO postings(acct,ccy,minor) VALUES ('acct:cash','USD',50000);"}`+"\n", i%8)
	}
	rawLogs := []byte(logBuf.String())
	slpIdx, err := repair.BuildSLPIndex(rawLogs)
	if err != nil {
		return nil, fmt.Errorf("data/wave10: BuildSLPIndex: %w", err)
	}
	if err := slpIdx.VerifyDAG(); err != nil {
		return nil, fmt.Errorf("data/wave10: slpIdx.VerifyDAG: %w", err)
	}
	slpStats := slpIdx.CompressionStats()
	slpWire, err := slpIdx.MarshalBinary()
	if err != nil {
		return nil, fmt.Errorf("data/wave10: slpIdx.MarshalBinary: %w", err)
	}
	slpRestored, err := repair.UnmarshalSLPIndex(slpWire)
	if err != nil {
		return nil, fmt.Errorf("data/wave10: UnmarshalSLPIndex: %w", err)
	}
	sliceOff, sliceLen := 333, 96
	gotSlice, err := slpRestored.ExtractSubstring(sliceOff, sliceLen)
	slpSubOK := err == nil && bytes.Equal(gotSlice, rawLogs[sliceOff:sliceOff+sliceLen]) && slpStats.CompressionRatio > 5.0
	if !slpSubOK {
		return nil, fmt.Errorf("data/wave10: SLP random access failed: ratio=%.2f err=%v", slpStats.CompressionRatio, err)
	}

	// -------------------------------------------------------------------------
	// 6. ArithCode v0.2.0: 4-way Interleaved rANS & Adaptive Order-1 Coding
	// -------------------------------------------------------------------------
	skewed := make([]byte, 32768)
	for i := range skewed {
		r := (i*7919 + 31) % 2000
		if r >= 1975 {
			skewed[i] = byte(1 + (r % 3))
		}
	}
	h0 := arithcode.ComputeShannonEntropy(skewed)
	ransStream, err := arithcode.InterleavedRANSEncode(skewed, 14)
	if err != nil {
		return nil, fmt.Errorf("data/wave10: InterleavedRANSEncode: %w", err)
	}
	ransDecoded, err := arithcode.InterleavedRANSDecode(ransStream)
	if err != nil || !bytes.Equal(ransDecoded, skewed) {
		return nil, fmt.Errorf("data/wave10: InterleavedRANSDecode mismatch: err=%v", err)
	}
	shannonGap := float64(len(ransStream)*8)/float64(len(skewed)) - h0
	order0Bytes, err := arithcode.InterleavedRANSEncode(rawLogs, 12)
	if err != nil {
		return nil, fmt.Errorf("data/wave10: InterleavedRANSEncode(logs): %w", err)
	}
	order1Bytes := arithcode.EncodeAdaptiveOrder1(rawLogs)
	order1Dec, err := arithcode.DecodeAdaptiveOrder1(order1Bytes)
	order1OK := err == nil && bytes.Equal(order1Dec, rawLogs) && len(order1Bytes) < len(order0Bytes) && shannonGap < 0.03
	if !order1OK {
		return nil, fmt.Errorf("data/wave10: ArithCode Order-1/rANS check failed: gap=%.5f o1=%d o0=%d err=%v",
			shannonGap, len(order1Bytes), len(order0Bytes), err)
	}

	// -------------------------------------------------------------------------
	// 7. SchemaReg v0.2.0: FULL_TRANSITIVE Compatibility & Bidirectional Lens
	// -------------------------------------------------------------------------
	sV1 := schemareg.SchemaDef{
		Name:   "LedgerOrder",
		Format: schemareg.FormatAvro,
		Fields: []schemareg.FieldDef{
			{Name: "order_id", Tag: 1, Type: schemareg.TypeString, Required: true},
			{Name: "status", Tag: 2, Type: schemareg.TypeEnum, Required: true, EnumSymbols: []string{"NEW", "FILLED"}},
		},
	}
	sV2 := schemareg.SchemaDef{
		Name:   "LedgerOrder",
		Format: schemareg.FormatAvro,
		Fields: []schemareg.FieldDef{
			{Name: "order_id", Tag: 1, Type: schemareg.TypeString, Required: true},
			{Name: "status", Tag: 2, Type: schemareg.TypeEnum, Required: true, EnumSymbols: []string{"NEW", "FILLED"}},
			{Name: "desk", Tag: 3, Type: schemareg.TypeString, Required: true, HasDefault: true, DefaultValue: "CORE"},
		},
	}
	sV3Full := schemareg.SchemaDef{
		Name:   "LedgerOrder",
		Format: schemareg.FormatAvro,
		Fields: []schemareg.FieldDef{
			{Name: "order_id", Tag: 1, Type: schemareg.TypeString, Required: true},
			{Name: "status", Tag: 2, Type: schemareg.TypeEnum, Required: true, EnumSymbols: []string{"NEW", "FILLED"}},
			{Name: "desk", Tag: 3, Type: schemareg.TypeString, Required: true, HasDefault: true, DefaultValue: "CORE"},
			{Name: "region", Tag: 4, Type: schemareg.TypeString, Required: true, HasDefault: true, DefaultValue: "US"},
		},
	}
	fullCompatRep, err := schemareg.EvaluateCompatibility(schemareg.CompatFullTransitive, []schemareg.SchemaDef{sV1, sV2}, sV3Full)
	if err != nil || !fullCompatRep.Compatible {
		return nil, fmt.Errorf("data/wave10: EvaluateCompatibility(FULL_TRANSITIVE) failed: rep=%+v err=%v", fullCompatRep, err)
	}
	// Narrowing enum in history: v1 had {NEW, FILLED, CANCELLED}, v2 had {NEW, FILLED}, candidate v3 {NEW, FILLED} fails BACKWARD_TRANSITIVE against v1!
	sV1Wide := sV1
	sV1Wide.Fields = append([]schemareg.FieldDef(nil), sV1.Fields...)
	sV1Wide.Fields[1].EnumSymbols = []string{"NEW", "FILLED", "CANCELLED"}
	narrowRep, narrowErr := schemareg.EvaluateCompatibility(schemareg.CompatBackwardTransitive, []schemareg.SchemaDef{sV1Wide, sV2}, sV3Full)
	narrowRejected := errors.Is(narrowErr, schemareg.ErrIncompatibleSchema) && narrowRep != nil && !narrowRep.Compatible

	lensReg := schemareg.NewSchemaRegistry(schemareg.CompatNone)
	_, _ = lensReg.Register("orders", schemareg.SchemaDef{
		Name: "Order",
		Fields: []schemareg.FieldDef{
			{Name: "ord_id", Tag: 1, Type: schemareg.TypeString, Required: true},
			{Name: "cents", Tag: 2, Type: schemareg.TypeInt32, Required: true},
			{Name: "state", Tag: 3, Type: schemareg.TypeEnum, Required: true, EnumSymbols: []string{"NEW", "DONE"}},
		},
	})
	_, _ = lensReg.Register("orders", schemareg.SchemaDef{
		Name: "Order",
		Fields: []schemareg.FieldDef{
			{Name: "order_id", Tag: 1, Type: schemareg.TypeString, Required: true, Aliases: []string{"ord_id"}},
			{Name: "amount_minor", Tag: 2, Type: schemareg.TypeInt64, Required: true},
			{Name: "currency", Tag: 4, Type: schemareg.TypeString, Required: true, HasDefault: true, DefaultValue: "USD"},
			{Name: "state", Tag: 3, Type: schemareg.TypeEnum, Required: true, EnumSymbols: []string{"OPEN", "SETTLED"}},
		},
	})
	lensSpec := schemareg.SchemaLens{
		FromVersion: 1,
		ToVersion:   2,
		Rules: []schemareg.FieldLensRule{
			{Op: schemareg.LensRename, Field: "cents", TargetField: "amount_minor"},
			{Op: schemareg.LensDefault, Field: "currency", ForwardDefault: "USD"},
			{Op: schemareg.LensMapEnum, Field: "state", ForwardValueMap: map[string]string{"NEW": "OPEN", "DONE": "SETTLED"}},
		},
	}
	projV2, err := schemareg.ProjectRecordBetweenVersions(lensReg, "orders", 1, 2, map[string]any{
		"ord_id": "ord-901",
		"cents":  int32(45000),
		"state":  "DONE",
	}, lensSpec)
	if err != nil {
		return nil, fmt.Errorf("data/wave10: ProjectRecordBetweenVersions(1->2): %w", err)
	}
	projV1Back, err := schemareg.ProjectRecordBetweenVersions(lensReg, "orders", 2, 1, projV2, lensSpec)
	if err != nil {
		return nil, fmt.Errorf("data/wave10: ProjectRecordBetweenVersions(2->1): %w", err)
	}
	lensOK := projV2["order_id"] == "ord-901" && projV2["amount_minor"] == int64(45000) &&
		projV2["currency"] == "USD" && projV2["state"] == "SETTLED" &&
		projV1Back["ord_id"] == "ord-901" && projV1Back["cents"] == int32(45000) && projV1Back["state"] == "DONE"
	if !lensOK || !narrowRejected {
		return nil, fmt.Errorf("data/wave10: SchemaReg lens/compat failed: lensOK=%v narrowRejected=%v", lensOK, narrowRejected)
	}

	// -------------------------------------------------------------------------
	// 8. EventSource v0.2.0: SnapshotEventStore + UpcasterChain + ProjectionRunner
	// -------------------------------------------------------------------------
	up12 := eventsource.NewUpcasterChain()
	if err := up12.Register("WalletCredited", 1, 2, func(p map[string]any) (map[string]any, error) {
		p["delta_balance"] = p["cents"]
		delete(p, "cents")
		p["currency"] = "USD"
		return p, nil
	}); err != nil {
		return nil, err
	}
	up23 := eventsource.NewUpcasterChain()
	if err := up23.Register("WalletCredited", 2, 3, func(p map[string]any) (map[string]any, error) {
		p["rail"] = "FEDNOW"
		return p, nil
	}); err != nil {
		return nil, err
	}
	upChain, err := up12.Compose(up23)
	if err != nil {
		return nil, fmt.Errorf("data/wave10: UpcasterChain.Compose: %w", err)
	}

	evStore := eventsource.NewSnapshotEventStore(eventsource.SnapshotEventStoreConfig{
		SnapshotInterval: 5,
		Upcasters:        upChain,
	})
	baseTS := time.Date(2026, 11, 16, 12, 0, 0, 0, time.UTC)
	for i := 0; i < 12; i++ {
		if _, err := evStore.Append("wallet-w10", i, eventsource.DomainEvent{
			EventType:     "WalletCredited",
			SchemaVersion: 1,
			Payload:       map[string]any{"cents": 250.0},
			Timestamp:     baseTS.Add(time.Duration(i) * time.Minute),
		}); err != nil {
			return nil, fmt.Errorf("data/wave10: SnapshotEventStore.Append(%d): %w", i, err)
		}
	}
	snapAgg, err := evStore.LoadAggregateFromSnapshot("wallet-w10")
	if err != nil || snapAgg.SnapshotVersion != 10 || snapAgg.DeltaEventsReplayed != 2 || snapAgg.State["balance"] != 3000.0 {
		return nil, fmt.Errorf("data/wave10: LoadAggregateFromSnapshot mismatch: %+v err=%v", snapAgg, err)
	}
	rawLog, err := evStore.ReadRawStream("wallet-w10")
	if err != nil {
		return nil, err
	}
	_, rawMutated := rawLog[0].Payload["rail"]
	rawImmutableOK := rawLog[0].SchemaVersion == 1 && !rawMutated

	checkpoints := eventsource.NewMemoryCheckpointStore()
	projRunner := eventsource.NewProjectionRunner(evStore, checkpoints)
	projectedSum := 0
	if err := projRunner.Register("wallet_total_projection", func(_ context.Context, ev eventsource.DomainEvent) error {
		if v, ok := ev.Payload["delta_balance"].(float64); ok {
			projectedSum += int(v)
		}
		return nil
	}); err != nil {
		return nil, err
	}
	applied1, err := projRunner.CatchUp(ctx)
	if err != nil || applied1 != 12 {
		return nil, fmt.Errorf("data/wave10: ProjectionRunner.CatchUp failed: applied=%d err=%v", applied1, err)
	}
	globalBatch, _ := evStore.ReadGlobalFrom(0, 20)
	dupApplied, err := projRunner.ApplyBatch(ctx, "wallet_total_projection", globalBatch)
	if err != nil || dupApplied != 0 || projectedSum != 3000 {
		return nil, fmt.Errorf("data/wave10: ProjectionRunner exact-once check failed: dup=%d sum=%d err=%v", dupApplied, projectedSum, err)
	}

	allOK := len(qualifyQR.Rows) == 4 && lateralNullOK && zmReloadOK &&
		ahoStreamOK && damerauOK && slpSubOK && order1OK &&
		fullCompatRep.Compatible && narrowRejected && lensOK &&
		rawImmutableOK && projectedSum == 3000

	return &SQLiteV017TextCompressionCQRSReport{
		SQLiteVersion:                    sqlite.Version,
		UkkonenVersion:                   ukkonen.Version,
		AhoVersion:                       aho.Version,
		BitapVersion:                     bitap.Version,
		RePairVersion:                    repair.Version,
		ArithCodeVersion:                 arithcode.Version,
		SchemaRegVersion:                 "v0.2.0",
		EventSourceVersion:               "v0.2.0",
		QualifyFilteredRows:              len(qualifyQR.Rows),
		LateralLeftJoinRows:              len(lateralQR.Rows),
		LateralNullPaddedPreserved:       lateralNullOK,
		ZoneMapInt64SkipRatio:            intStats.SkipRatio(),
		ZoneMapStringSkipRatio:           strStats.SkipRatio(),
		ZoneMapShadowReloadVerified:      zmReloadOK,
		OnlineSuffixDistinctSubstrings:   ostDist,
		GeneralizedSuffixLCS:             string(lcsAll),
		GeneralizedMaximalRepeats:        len(maxRepeats),
		AhoDoubleArrayStates:             acDFA.NumStates(),
		AhoMatchesFound:                  len(acAll),
		AhoStreamParityVerified:          ahoStreamOK,
		BitapDamerauTranspositionMatched: damerauOK,
		BitapWildcardMatches:             len(wildHits),
		RePairSLPCompressionRatio:        slpStats.CompressionRatio,
		RePairSLPSubstringExactOK:        slpSubOK,
		InterleavedRANSShannonGapBits:    shannonGap,
		Order1BeatsOrder0Verified:        order1OK,
		SchemaFullTransitiveCompatible:   fullCompatRep.Compatible,
		SchemaTransitiveNarrowRejected:   narrowRejected,
		SchemaLensRoundTripVerified:      lensOK,
		SnapshotVersionUsed:              snapAgg.SnapshotVersion,
		SnapshotDeltaEventsReplayed:      snapAgg.DeltaEventsReplayed,
		UpcasterImmutableRawLogOK:        rawImmutableOK,
		ProjectionExactOnceTotal:         projectedSum,
		AllCertified:                     allOK,
	}, nil
}

// --- Consolidated from data_wave6_bridge.go ---

// SQLiteV013CDCAndPeritextReport summarizes end-to-end verification of SQLite v0.13.0
// (columnar vectorized group-by & hash-join, SQL:2011 window EXCLUDE, and composite row-value
// index seek), CDC v0.2.0 (DBLog watermark snapshot -> log-tail catch-up + TransactionalOutboxRouter),
// and CRDT v0.3.0 (Peritext rich-text inline spans + Kleppmann cycle-free MoveTree).
type SQLiteV013CDCAndPeritextReport struct {
	SQLiteVersion                 string `json:"sqlite_version"`
	CDCVersion                    string `json:"cdc_version"`
	CRDTVersion                   string `json:"crdt_version"`
	VectorizedGroupByBatches      int64  `json:"vectorized_group_by_batches"`
	VectorizedGroupByGroups       int    `json:"vectorized_group_by_groups"`
	VectorizedHashJoinMatchedRows int    `json:"vectorized_hash_join_matched_rows"`
	WindowExcludeVerified         bool   `json:"window_exclude_verified"`
	RowValueSeekPlan              string `json:"row_value_seek_plan"`
	RowValueSeekIndexed           bool   `json:"row_value_seek_indexed"`
	RowValueSeekRows              int    `json:"row_value_seek_rows"`
	CDCChunksScanned              int    `json:"cdc_chunks_scanned"`
	CDCWindowCollisionsStripped   int    `json:"cdc_window_collisions_stripped"`
	CDCTailEventsPolled           int    `json:"cdc_tail_events_polled"`
	CDCSinkDigestMatch            bool   `json:"cdc_sink_digest_match"`
	CDCDuplicateAnomalies         int    `json:"cdc_duplicate_anomalies"`
	OutboxDedupIgnored            bool   `json:"outbox_dedup_ignored"`
	OutboxDLQRequeued             bool   `json:"outbox_dlq_requeued"`
	PeritextConvergedText         string `json:"peritext_converged_text"`
	PeritextSpanCount             int    `json:"peritext_span_count"`
	PeritextConverged             bool   `json:"peritext_converged"`
	MoveTreeCycleRejected         int    `json:"move_tree_cycle_rejected"`
	MoveTreeCycleFreeConverged    bool   `json:"move_tree_cycle_free_converged"`
	AllVerified                   bool   `json:"all_verified"`
}

// ProbeSQLiteV013VectorizedCDCAndPeritext exercises SQLite v0.13.0 vectorized group-by & hash-join,
// SQL:2011 window EXCLUDE, composite row-value (a, b) > (x, y) index seek, CDC v0.2.0 watermark
// snapshot -> log-tail catch-up + TransactionalOutboxRouter, and CRDT v0.3.0 PeritextRichText + MoveTree.
// If eng is nil, an isolated in-memory sqlite.Engine is opened and closed automatically.
func ProbeSQLiteV013VectorizedCDCAndPeritext(ctx context.Context, eng *sqlite.Engine) (*SQLiteV013CDCAndPeritextReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	if eng == nil {
		tmpEng, err := sqlite.OpenEngine(":memory:")
		if err != nil {
			return nil, fmt.Errorf("data: open in-memory sqlite engine: %w", err)
		}
		defer func() { _ = tmpEng.Close() }()
		eng = tmpEng
	}
	eng.SetVectorizedExecutionEnabled(true)

	// -------------------------------------------------------------------------
	// 1. SQLite v0.13.0: Vectorized Group-By & Vectorized Hash-Join
	// -------------------------------------------------------------------------
	setupSQL := `
		DROP TABLE IF EXISTS _rawgo_v0130_fact;
		DROP TABLE IF EXISTS _rawgo_v0130_dim;
		CREATE TABLE _rawgo_v0130_dim (
			acct_id INTEGER PRIMARY KEY,
			tier TEXT NOT NULL
		) STRICT;
		CREATE TABLE _rawgo_v0130_fact (
			id INTEGER PRIMARY KEY,
			acct_id INTEGER NOT NULL,
			region TEXT NOT NULL,
			amount INTEGER NOT NULL
		) STRICT;
	`
	if _, err := eng.Exec(ctx, setupSQL); err != nil {
		return nil, fmt.Errorf("data: vectorized DDL failed: %w", err)
	}

	var dimValues strings.Builder
	tiers := []string{"institutional", "prime", "sovereign"}
	for i := 1; i <= 24; i++ {
		if i > 1 {
			dimValues.WriteString(",")
		}
		fmt.Fprintf(&dimValues, "(%d, '%s')", i, tiers[(i-1)%len(tiers)])
	}
	if _, err := eng.Exec(ctx, "INSERT INTO _rawgo_v0130_dim (acct_id, tier) VALUES "+dimValues.String()); err != nil {
		return nil, fmt.Errorf("data: seed dim failed: %w", err)
	}

	regions := []string{"amer", "apac", "emea", "latam"}
	var factValues strings.Builder
	expectedRegionSum := make(map[string]int64, len(regions))
	var expectedTotalJoinSum int64
	const totalFactRows = 600
	for i := 1; i <= totalFactRows; i++ {
		if i > 1 {
			factValues.WriteString(",")
		}
		acctID := ((i - 1) % 24) + 1
		reg := regions[(i-1)%len(regions)]
		amt := int64((i%17)+1) * 10
		expectedRegionSum[reg] += amt
		expectedTotalJoinSum += amt
		fmt.Fprintf(&factValues, "(%d, %d, '%s', %d)", i, acctID, reg, amt)
	}
	if _, err := eng.Exec(ctx, "INSERT INTO _rawgo_v0130_fact (id, acct_id, region, amount) VALUES "+factValues.String()); err != nil {
		return nil, fmt.Errorf("data: seed fact failed: %w", err)
	}

	sqlGrpRes, err := eng.Query(ctx, `
		SELECT region, COUNT(*), SUM(amount)
		FROM _rawgo_v0130_fact
		GROUP BY region
		ORDER BY region ASC
	`)
	if err != nil {
		return nil, fmt.Errorf("data: SQL vectorized GROUP BY failed: %w", err)
	}
	vecBatches := eng.VectorizedBatchesLastQuery()
	if vecBatches <= 0 {
		return nil, fmt.Errorf("data: expected VectorizedBatchesLastQuery > 0 for SQL GROUP BY, got %d", vecBatches)
	}
	if len(sqlGrpRes.Rows) != len(regions) {
		return nil, fmt.Errorf("data: expected %d grouped regions, got %d", len(regions), len(sqlGrpRes.Rows))
	}
	for _, r := range sqlGrpRes.Rows {
		reg := r[0].Text()
		if gotSum := r[2].Int64(); gotSum != expectedRegionSum[reg] {
			return nil, fmt.Errorf("data: SQL GROUP BY sum mismatch for %s: got %d, want %d", reg, gotSum, expectedRegionSum[reg])
		}
	}

	// Direct columnar ScanTableVectorized + ExecuteVectorizedGroupBy + ExecuteVectorizedHashJoin parity check.
	factBatches, err := eng.ScanTableVectorized(ctx, "_rawgo_v0130_fact", []string{"acct_id", "region", "amount"}, 256)
	if err != nil {
		return nil, fmt.Errorf("data: ScanTableVectorized fact failed: %w", err)
	}
	dimBatches, err := eng.ScanTableVectorized(ctx, "_rawgo_v0130_dim", []string{"acct_id", "tier"}, 256)
	if err != nil {
		return nil, fmt.Errorf("data: ScanTableVectorized dim failed: %w", err)
	}
	grpBatch, err := sqlite.ExecuteVectorizedGroupBy(
		factBatches,
		[]int{1}, // region
		[]sqlite.VectorAggSpec{
			{Op: sqlite.VectorAggCountStar, Alias: "cnt"},
			{Op: sqlite.VectorAggSum, ColIdx: 2, Alias: "sum_amt"},
		},
	)
	if err != nil {
		return nil, fmt.Errorf("data: ExecuteVectorizedGroupBy failed: %w", err)
	}
	if grpBatch.RowCount != len(regions) {
		return nil, fmt.Errorf("data: ExecuteVectorizedGroupBy RowCount=%d, want %d", grpBatch.RowCount, len(regions))
	}

	joinedBatches, err := sqlite.ExecuteVectorizedHashJoin(
		dimBatches,
		0, // dim.acct_id
		factBatches,
		0,        // fact.acct_id
		[]int{1}, // project dim.tier
		[]int{2}, // project fact.amount
		256,
	)
	if err != nil {
		return nil, fmt.Errorf("data: ExecuteVectorizedHashJoin failed: %w", err)
	}
	joinedRows := 0
	var joinedSum int64
	for _, jb := range joinedBatches {
		joinedRows += jb.RowCount
		for r := 0; r < jb.RowCount; r++ {
			joinedSum += jb.Columns[1].Int64s[r]
		}
	}
	if joinedRows != totalFactRows || joinedSum != expectedTotalJoinSum {
		return nil, fmt.Errorf("data: hash-join mismatch rows=%d/%d sum=%d/%d", joinedRows, totalFactRows, joinedSum, expectedTotalJoinSum)
	}

	// -------------------------------------------------------------------------
	// 2. SQLite v0.13.0: SQL:2011 Window EXCLUDE (CURRENT ROW, GROUP, TIES)
	// -------------------------------------------------------------------------
	winDDL := `
		DROP TABLE IF EXISTS _rawgo_v0130_win;
		CREATE TABLE _rawgo_v0130_win (
			id INTEGER PRIMARY KEY,
			grp INTEGER NOT NULL,
			v INTEGER NOT NULL
		) STRICT;
		INSERT INTO _rawgo_v0130_win (id, grp, v) VALUES
			(1, 10, 100),
			(2, 10, 200),
			(3, 20, 300),
			(4, 20, 400);
	`
	if _, err := eng.Exec(ctx, winDDL); err != nil {
		return nil, fmt.Errorf("data: window DDL failed: %w", err)
	}
	winRes, err := eng.Query(ctx, `
		SELECT
			id,
			COALESCE(SUM(v) OVER (ORDER BY id ROWS BETWEEN 1 PRECEDING AND 1 FOLLOWING EXCLUDE CURRENT ROW), 0),
			COALESCE(SUM(v) OVER (ORDER BY grp GROUPS BETWEEN 1 PRECEDING AND 1 FOLLOWING EXCLUDE GROUP), 0),
			COALESCE(SUM(v) OVER (ORDER BY grp RANGE BETWEEN CURRENT ROW AND CURRENT ROW EXCLUDE TIES), 0)
		FROM _rawgo_v0130_win
		ORDER BY id ASC
	`)
	if err != nil {
		return nil, fmt.Errorf("data: window EXCLUDE query failed: %w", err)
	}
	if len(winRes.Rows) != 4 {
		return nil, fmt.Errorf("data: expected 4 window rows, got %d", len(winRes.Rows))
	}
	// Row 0 (id=1, grp=10, v=100):
	// - ROWS 1 PRECEDING..1 FOLLOWING EXCLUDE CURRENT ROW => row 2 only => 200
	// - GROUPS 1 PRECEDING..1 FOLLOWING EXCLUDE GROUP => group 20 (300+400) => 700
	// - RANGE CURRENT ROW..CURRENT ROW EXCLUDE TIES => current row 100 only => 100
	r0 := winRes.Rows[0]
	winOK := r0[1].Int64() == 200 && r0[2].Int64() == 700 && r0[3].Int64() == 100
	if !winOK {
		return nil, fmt.Errorf("data: unexpected window EXCLUDE row[0]: %v", r0)
	}

	// -------------------------------------------------------------------------
	// 3. SQLite v0.13.0: Composite Row-Value (a, b) > (x, y) Index Seek
	// -------------------------------------------------------------------------
	rvDDL := `
		DROP TABLE IF EXISTS _rawgo_v0130_rv;
		CREATE TABLE _rawgo_v0130_rv (
			a INTEGER NOT NULL,
			b INTEGER NOT NULL,
			tag TEXT NOT NULL
		) STRICT;
		CREATE INDEX idx_rawgo_v0130_rv_ab ON _rawgo_v0130_rv(a, b);
		INSERT INTO _rawgo_v0130_rv (a, b, tag) VALUES
			(1, 10, 'r1'),
			(1, 30, 'r2'),
			(2, 10, 'r3'),
			(2, 20, 'r4'),
			(2, 30, 'r5'),
			(3,  5, 'r6');
	`
	if _, err := eng.Exec(ctx, rvDDL); err != nil {
		return nil, fmt.Errorf("data: row-value DDL failed: %w", err)
	}
	eqpRes, err := eng.Query(ctx, `EXPLAIN QUERY PLAN SELECT a, b FROM _rawgo_v0130_rv WHERE (a, b) > (2, 20) ORDER BY a, b`)
	if err != nil {
		return nil, fmt.Errorf("data: EXPLAIN QUERY PLAN row-value failed: %w", err)
	}
	var planBuilder strings.Builder
	for _, pr := range eqpRes.Rows {
		for _, c := range pr {
			if txt := c.Text(); txt != "" {
				if planBuilder.Len() > 0 {
					planBuilder.WriteString(" | ")
				}
				planBuilder.WriteString(txt)
			}
		}
	}
	planText := planBuilder.String()
	rvIndexed := strings.Contains(strings.ToUpper(planText), "SEARCH") && strings.Contains(planText, "idx_rawgo_v0130_rv_ab")
	if !rvIndexed {
		return nil, fmt.Errorf("data: expected composite index seek on idx_rawgo_v0130_rv_ab, got plan %q", planText)
	}

	rvRes, err := eng.Query(ctx, `SELECT a, b, tag FROM _rawgo_v0130_rv WHERE (a, b) > (2, 20) ORDER BY a, b`)
	if err != nil {
		return nil, fmt.Errorf("data: row-value query failed: %w", err)
	}
	if len(rvRes.Rows) != 2 ||
		rvRes.Rows[0][0].Int64() != 2 || rvRes.Rows[0][1].Int64() != 30 || rvRes.Rows[0][2].Text() != "r5" ||
		rvRes.Rows[1][0].Int64() != 3 || rvRes.Rows[1][1].Int64() != 5 || rvRes.Rows[1][2].Text() != "r6" {
		return nil, fmt.Errorf("data: unexpected row-value results: %v", rvRes.Rows)
	}

	// -------------------------------------------------------------------------
	// 4. CDC v0.2.0: Watermark Snapshot -> Log-Tail Catch-Up + Outbox Router
	// -------------------------------------------------------------------------
	liveTbl := cdc.NewLiveMemoryTable("orders", 1)
	for i := 1; i <= 4; i++ {
		pk := fmt.Sprintf("ord-%02d", i)
		if _, err := liveTbl.Insert(pk, map[string]any{"amount": int64(i * 100), "status": "open"}); err != nil {
			return nil, fmt.Errorf("data: cdc seed insert: %w", err)
		}
	}
	// Inject concurrent mutation inside active chunk scan (betweenLowAndHigh watermark window) to exercise DBLog window collision stripping!
	mutatedDuringChunk := false
	liveTbl.SetScanRowHook(func(pk string) {
		if pk == "ord-01" && !mutatedDuringChunk {
			mutatedDuringChunk = true
			liveTbl.Upsert("ord-02", map[string]any{"amount": int64(250), "status": "settled"})
			_, _ = liveTbl.Insert("ord-05", map[string]any{"amount": int64(500), "status": "open"})
		}
	})

	sink := cdc.NewMaterializedSink()
	cdcPipe, err := cdc.NewIncrementalCDCPipeline(liveTbl, sink, 2, nil)
	if err != nil {
		return nil, fmt.Errorf("data: NewIncrementalCDCPipeline: %w", err)
	}
	catchupStats, err := cdcPipe.RunCatchup(ctx)
	if err != nil {
		return nil, fmt.Errorf("data: RunCatchup: %w", err)
	}
	liveTbl.SetScanRowHook(nil)

	// Steady-state log-tail mutation after snapshot catch-up completes.
	if _, err := liveTbl.Insert("ord-06", map[string]any{"amount": int64(600), "status": "open"}); err != nil {
		return nil, fmt.Errorf("data: post-catchup insert: %w", err)
	}
	tailPolled, err := cdcPipe.PollLogTail(ctx)
	if err != nil {
		return nil, fmt.Errorf("data: PollLogTail: %w", err)
	}
	_, srcDigest, _ := liveTbl.SnapshotClone()
	_, sinkDigest, _ := sink.SnapshotClone()
	dupAnomalies := sink.DuplicateCreationAnomalies() + catchupStats.DuplicateAnomalies
	if srcDigest != sinkDigest || dupAnomalies != 0 || tailPolled < 1 {
		return nil, fmt.Errorf("data: CDC mismatch srcDigest=%s sinkDigest=%s dup=%d tailPolled=%d", srcDigest, sinkDigest, dupAnomalies, tailPolled)
	}

	outbox := cdc.NewTransactionalOutboxRouter(cdc.OutboxRouterConfig{
		MaxDedupWindow:      256,
		MaxDeliveryAttempts: 2,
	})
	delivered := 0
	pub1, err := outbox.Publish(ctx, cdc.OutboxEvent{
		EventID:       "evt-order-1",
		ProducerID:    "checkout-svc",
		SequenceLSN:   1,
		AggregateType: "order",
		AggregateID:   "ord-01",
		EventType:     "order.created",
		Payload:       map[string]any{"amount": int64(100)},
	}, func(_ context.Context, _ cdc.OutboxEvent) error {
		delivered++
		return nil
	})
	if err != nil || pub1.DuplicateIgnored || pub1.Quarantined || delivered != 1 {
		return nil, fmt.Errorf("data: outbox initial publish failed: res=%+v err=%v", pub1, err)
	}
	pubDup, err := outbox.Publish(ctx, cdc.OutboxEvent{
		EventID:     "evt-order-1",
		ProducerID:  "checkout-svc",
		SequenceLSN: 1,
	}, func(_ context.Context, _ cdc.OutboxEvent) error {
		delivered++
		return nil
	})
	if err != nil || !pubDup.DuplicateIgnored || delivered != 1 {
		return nil, fmt.Errorf("data: outbox duplicate was not ignored: res=%+v delivered=%d err=%v", pubDup, delivered, err)
	}
	pubDLQ, err := outbox.Publish(ctx, cdc.OutboxEvent{
		EventID:       "evt-order-transient",
		ProducerID:    "checkout-svc",
		SequenceLSN:   2,
		AggregateType: "order",
		AggregateID:   "ord-02",
		EventType:     "order.settled",
	}, func(_ context.Context, _ cdc.OutboxEvent) error {
		return errors.New("transient broker timeout")
	})
	if err != nil || !pubDLQ.Quarantined || len(outbox.DeadLetters()) != 1 {
		return nil, fmt.Errorf("data: expected DLQ quarantine after retry exhaustion, got res=%+v dlq=%d err=%v", pubDLQ, len(outbox.DeadLetters()), err)
	}
	requeued := false
	if err := outbox.RequeueDeadLetter(ctx, "evt-order-transient", func(_ context.Context, _ cdc.OutboxEvent) error {
		requeued = true
		return nil
	}); err != nil || !requeued || len(outbox.DeadLetters()) != 0 {
		return nil, fmt.Errorf("data: RequeueDeadLetter failed: err=%v requeued=%v dlq=%d", err, requeued, len(outbox.DeadLetters()))
	}

	// -------------------------------------------------------------------------
	// 5. CRDT v0.3.0: PeritextRichText + Kleppmann Cycle-Free MoveTree
	// -------------------------------------------------------------------------
	docA := crdt.NewPeritextRichText("editor-a")
	docB := crdt.NewPeritextRichText("editor-b")
	if _, err := docA.InsertText(0, "Hello World"); err != nil {
		return nil, fmt.Errorf("data: Peritext InsertText base: %w", err)
	}
	if err := docB.Merge(docA); err != nil {
		return nil, fmt.Errorf("data: Peritext initial sync: %w", err)
	}
	// Concurrent inline mark + concurrent insertion on divergent replicas.
	if _, err := docA.AddMark(0, 5, crdt.MarkBold, nil, crdt.MarkExpandOptions{ExpandAfter: true}); err != nil {
		return nil, fmt.Errorf("data: Peritext AddMark bold: %w", err)
	}
	if _, err := docB.InsertText(6, "RawGo "); err != nil {
		return nil, fmt.Errorf("data: Peritext InsertText concurrent: %w", err)
	}
	if _, err := docB.AddMark(6, 11, crdt.MarkItalic, nil, crdt.MarkExpandOptions{}); err != nil {
		return nil, fmt.Errorf("data: Peritext AddMark italic: %w", err)
	}
	if err := docA.Merge(docB); err != nil {
		return nil, fmt.Errorf("data: Peritext merge B->A: %w", err)
	}
	if err := docB.Merge(docA); err != nil {
		return nil, fmt.Errorf("data: Peritext merge A->B: %w", err)
	}
	spansA := docA.FormattedSpans()
	spansB := docB.FormattedSpans()
	peritextOK := docA.PlainText() == "Hello RawGo World" &&
		docB.PlainText() == docA.PlainText() &&
		len(spansA) == len(spansB) && len(spansA) >= 3
	if !peritextOK {
		return nil, fmt.Errorf("data: Peritext failed to converge: textA=%q textB=%q spansA=%+v spansB=%+v", docA.PlainText(), docB.PlainText(), spansA, spansB)
	}

	treeA := crdt.NewMoveTree("tree-a")
	treeB := crdt.NewMoveTree("tree-b")
	if _, err := treeA.MoveNode("folder-alpha", crdt.TreeRootID, map[string]string{"name": "Alpha"}); err != nil {
		return nil, fmt.Errorf("data: MoveTree init alpha: %w", err)
	}
	if _, err := treeA.MoveNode("folder-beta", crdt.TreeRootID, map[string]string{"name": "Beta"}); err != nil {
		return nil, fmt.Errorf("data: MoveTree init beta: %w", err)
	}
	treeB.Merge(treeA)

	// Concurrent cycle-forming moves: A moves alpha under beta while B moves beta under alpha!
	if _, err := treeA.MoveNode("folder-alpha", "folder-beta", nil); err != nil {
		return nil, fmt.Errorf("data: MoveTree concurrent A: %w", err)
	}
	if _, err := treeB.MoveNode("folder-beta", "folder-alpha", nil); err != nil {
		return nil, fmt.Errorf("data: MoveTree concurrent B: %w", err)
	}
	treeA.Merge(treeB)
	treeB.Merge(treeA)

	if err := treeA.CheckInvariants(); err != nil {
		return nil, fmt.Errorf("data: MoveTree A invariant violation: %w", err)
	}
	if err := treeB.CheckInvariants(); err != nil {
		return nil, fmt.Errorf("data: MoveTree B invariant violation: %w", err)
	}
	subA := treeA.Subtree(crdt.TreeRootID)
	subB := treeB.Subtree(crdt.TreeRootID)
	statsA := treeA.Stats()
	treeConverged := len(subA) == len(subB) && statsA.RejectedCycleOps >= 1
	for i := range subA {
		if i >= len(subB) || subA[i].ID != subB[i].ID || subA[i].ParentID != subB[i].ParentID {
			treeConverged = false
			break
		}
	}
	if !treeConverged {
		return nil, fmt.Errorf("data: MoveTree failed cycle-free convergence: subA=%+v subB=%+v statsA=%+v", subA, subB, statsA)
	}

	return &SQLiteV013CDCAndPeritextReport{
		SQLiteVersion:                 sqlite.Version,
		CDCVersion:                    cdc.Version,
		CRDTVersion:                   "v" + strings.TrimPrefix(crdt.Version, "v"),
		VectorizedGroupByBatches:      vecBatches,
		VectorizedGroupByGroups:       grpBatch.RowCount,
		VectorizedHashJoinMatchedRows: joinedRows,
		WindowExcludeVerified:         winOK,
		RowValueSeekPlan:              planText,
		RowValueSeekIndexed:           rvIndexed,
		RowValueSeekRows:              len(rvRes.Rows),
		CDCChunksScanned:              catchupStats.ChunksScanned,
		CDCWindowCollisionsStripped:   catchupStats.WindowCollisionsStripped,
		CDCTailEventsPolled:           tailPolled,
		CDCSinkDigestMatch:            srcDigest == sinkDigest,
		CDCDuplicateAnomalies:         dupAnomalies,
		OutboxDedupIgnored:            pubDup.DuplicateIgnored,
		OutboxDLQRequeued:             requeued,
		PeritextConvergedText:         docA.PlainText(),
		PeritextSpanCount:             len(spansA),
		PeritextConverged:             peritextOK,
		MoveTreeCycleRejected:         statsA.RejectedCycleOps,
		MoveTreeCycleFreeConverged:    treeConverged,
		AllVerified:                   true,
	}, nil
}

// --- Consolidated from data_wave7_bridge.go ---

// SQLiteV014ParquetRoaringLRCReport summarizes end-to-end verification of Data Pack Wave 7:
//   - sqlite v0.14.0 (DPccp Connected-Subgraph Join Optimizer, Vectorized Bloom-Filtered Hash Join,
//     and SQL ASOF JOIN + Vectorized ASOF Merge Join)
//   - parquet v0.2.0 (ColumnarTableWriter/Scanner with Split-Block Bloom Filter pruning & column projection)
//   - roaring v0.2.0 (64-bit Roaring64Bitmap, zero-alloc AndCardinality/JaccardIndex, deterministic binary codec)
//   - erasure v0.2.0 (Cauchy Reed-Solomon + Azure LRC local repair + blind GF(2^8) syndrome corruption scrub)
type SQLiteV014ParquetRoaringLRCReport struct {
	SQLiteVersion                 string  `json:"sqlite_version"`
	ParquetVersion                string  `json:"parquet_version"`
	RoaringVersion                string  `json:"roaring_version"`
	ErasureVersion                string  `json:"erasure_version"`
	DPccpRelations                int     `json:"dpccp_relations"`
	DPccpConnectedSubgraphs       int     `json:"dpccp_connected_subgraphs"`
	DPccpLeafOrder                []int   `json:"dpccp_leaf_order"`
	BloomHashJoinMatchedRows      int     `json:"bloom_hash_join_matched_rows"`
	BloomHashJoinFilteredRows     int     `json:"bloom_hash_join_filtered_rows"`
	SQLAsofJoinRows               int     `json:"sql_asof_join_rows"`
	VectorizedAsofJoinRows        int     `json:"vectorized_asof_join_rows"`
	ParquetTotalRowGroups         int     `json:"parquet_total_row_groups"`
	ParquetZoneMapPruned          int     `json:"parquet_zonemap_pruned"`
	ParquetBloomPruned            int     `json:"parquet_bloom_pruned"`
	ParquetBytesSkipped           int64   `json:"parquet_bytes_skipped"`
	ParquetProjectedRows          int     `json:"parquet_projected_rows"`
	Roaring64CardinalityA         uint64  `json:"roaring64_cardinality_a"`
	Roaring64AndCardinality       uint64  `json:"roaring64_and_cardinality"`
	Roaring64Jaccard              float64 `json:"roaring64_jaccard"`
	Roaring64RoundTripVerified    bool    `json:"roaring64_round_trip_verified"`
	CauchyRSBlindSyndromeRepaired bool    `json:"cauchy_rs_blind_syndrome_repaired"`
	LRCLocalRepairShardsRead      int     `json:"lrc_local_repair_shards_read"`
	LRCBlindSyndromeRepaired      bool    `json:"lrc_blind_syndrome_repaired"`
	AllCertified                  bool    `json:"all_certified"`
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

// --- Consolidated from data_wave8_bridge.go ---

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

// --- Consolidated from data_wave9_bridge.go ---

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
	SQLiteVersion               string  `json:"sqlite_version"`
	FSTVersion                  string  `json:"fst_version"`
	SAISVersion                 string  `json:"sais_version"`
	CSAVersion                  string  `json:"csa_version"`
	ShardingVersion             string  `json:"sharding_version"`
	AQEBroadcastConverted       bool    `json:"aqe_broadcast_converted"`
	AQESkewDetected             bool    `json:"aqe_skew_detected"`
	AQESkewMaxPartitionUnmit    int64   `json:"aqe_skew_max_partition_unmitigated"`
	AQESkewMaxPartitionActual   int64   `json:"aqe_skew_max_partition_actual"`
	IVMExtremumFallbacks        int64   `json:"ivm_extremum_fallbacks"`
	IVMParityVerified           bool    `json:"ivm_parity_verified"`
	PivotRowsReturned           int     `json:"pivot_rows_returned"`
	UnpivotRoundTripRows        int     `json:"unpivot_roundtrip_rows"`
	FSTCompiledBytes            int     `json:"fst_compiled_bytes"`
	FSTRegistryHits             int     `json:"fst_registry_hits"`
	FSTCommonPrefixes           int     `json:"fst_common_prefixes"`
	FSTRangeCount               int     `json:"fst_range_count"`
	FSTFuzzyDamerauHits         int     `json:"fst_fuzzy_damerau_hits"`
	SAISDistinctSubstrings      int64   `json:"sais_distinct_substrings"`
	SAISSupermaximalRepeats     int     `json:"sais_supermaximal_repeats"`
	SAISLCEVerified             bool    `json:"sais_lce_verified"`
	CSACountHits                int     `json:"csa_count_hits"`
	CSASpaceBytes               int     `json:"csa_space_bytes"`
	CSARawSABytes               int     `json:"csa_raw_sa_bytes"`
	CSAExtractExactOK           bool    `json:"csa_extract_exact_ok"`
	JumpConsistentMonotoneRatio float64 `json:"jump_consistent_monotone_ratio"`
	MaglevTableSize             int     `json:"maglev_table_size"`
	MaglevDisruptionRatio       float64 `json:"maglev_disruption_ratio"`
	ShardSplitBackfilledKeys    int     `json:"shard_split_backfilled_keys"`
	ShardSplitCDCReplayed       int     `json:"shard_split_cdc_replayed"`
	ShardSplitParityVerified    bool    `json:"shard_split_parity_verified"`
	ShardSplitCounterExact      int64   `json:"shard_split_counter_exact"`
	AllCertified                bool    `json:"all_certified"`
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
		SQLiteVersion:               sqlite.Version,
		FSTVersion:                  fst.Version,
		SAISVersion:                 sais.Version,
		CSAVersion:                  csa.Version,
		ShardingVersion:             "v" + sharding.Version,
		AQEBroadcastConverted:       bcastStats.ConvertedToBroadcast,
		AQESkewDetected:             skewStats.SkewDetected,
		AQESkewMaxPartitionUnmit:    skewStats.MaxPartitionProbeRowsUnmitigated,
		AQESkewMaxPartitionActual:   skewStats.MaxPartitionProbeRowsActual,
		IVMExtremumFallbacks:        ivmStats.ExtremumFallbacks,
		IVMParityVerified:           ivmParityOK,
		PivotRowsReturned:           len(pivotQR.Rows),
		UnpivotRoundTripRows:        len(unpivotQR.Rows),
		FSTCompiledBytes:            reloadedFST.SizeBytes(),
		FSTRegistryHits:             fstBuilder.RegistryHits(),
		FSTCommonPrefixes:           len(prefixes),
		FSTRangeCount:               rangeCount,
		FSTFuzzyDamerauHits:         len(fuzzyHits),
		SAISDistinctSubstrings:      distinctSubs,
		SAISSupermaximalRepeats:     len(superRepeats),
		SAISLCEVerified:             lceVerified,
		CSACountHits:                csaCnt,
		CSASpaceBytes:               selfCSA.SpaceBytes(),
		CSARawSABytes:               selfCSA.RawSABytes(),
		CSAExtractExactOK:           csaExtractOK,
		JumpConsistentMonotoneRatio: jumpMoveRatio,
		MaglevTableSize:             maglev4.TableSize(),
		MaglevDisruptionRatio:       disruption,
		ShardSplitBackfilledKeys:    backfilled,
		ShardSplitCDCReplayed:       replayed,
		ShardSplitParityVerified:    cutoverRep.ParityVerified,
		ShardSplitCounterExact:      finalCnt,
		AllCertified:                true,
	}, nil
}
