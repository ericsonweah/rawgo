package data

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/primitives/aho"
	"github.com/ericsonweah/rawgo/primitives/arithcode"
	"github.com/ericsonweah/rawgo/primitives/bitap"
	"github.com/ericsonweah/rawgo/primitives/eventsource"
	"github.com/ericsonweah/rawgo/primitives/repair"
	"github.com/ericsonweah/rawgo/primitives/schemareg"
	"github.com/ericsonweah/rawgo/primitives/sqlite"
	"github.com/ericsonweah/rawgo/primitives/ukkonen"
)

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
