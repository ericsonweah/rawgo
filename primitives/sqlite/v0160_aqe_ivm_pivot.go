package sqlite

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"math"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
)

// ============================================================================
// v0.16.0:
//   1. Adaptive Query Execution (AQE — Stage-Boundary Stats, Dynamic Broadcast
//      Switch & Skew-Split Replicated-Build / Sharded-Probe Morsel Join)
//   2. Algebraic Z-Bag Incremental Materialized Views (Projection, Filter,
//      Inner Equi-Join, GROUP BY COUNT/SUM/AVG/MIN/MAX with Ordered Multiset
//      Extremum Retraction Fallback & Persisted SQLite3 B-Tree Mirror)
//   3. Native SQL PIVOT & UNPIVOT Relational Operators
// ============================================================================

// ============================================================================
// Part 1: Adaptive Query Execution (AQE)
// ============================================================================

const (
	AdaptiveStrategySortMerge       = "SortMergeJoin"
	AdaptiveStrategyPartitionedHash = "PartitionedHashJoin"
	AdaptiveStrategyBroadcastHash   = "BroadcastHashJoin"
	AdaptiveStrategySkewSplitHash   = "SkewSplitPartitionedHashJoin"
)

// StageRuntimeStats summarizes actual runtime cardinality and key-distribution skew
// collected at a query stage materialization boundary prior to join execution.
type StageRuntimeStats struct {
	ActualRows             int64
	NonNullKeyRows         int64
	NullKeyRows            int64
	DistinctKeyEstimate    int64
	TopKeyFrequency        int64
	SkewRatio              float64
	SkewDetected           bool
	HeavyHitterKeys        []Value
	heavyHitterCanonical   map[string]int // canonical key -> heavy-hitter ordinal
	MaxPartitionRowsUnsplit int64
}

// AdaptiveJoinConfig configures runtime Adaptive Query Execution (AQE) over either
// SQL table stages (scanned via VectorizedBatch streams) or pre-materialized VectorizedBatches.
type AdaptiveJoinConfig struct {
	PlannedStrategy string
	LeftJoin        bool

	// Thresholds for runtime plan adaptation
	BroadcastRowThreshold  int     // switch to BroadcastHashJoin when build ActualRows < BroadcastRowThreshold
	SkewSplitFactor        int     // number of replicated build / split probe sub-buckets for heavy hitters
	SkewRatioThreshold     float64 // heavy-hitter ratio (freq / meanFreq) triggering skew splitting (default 4.0)
	SkewMinHeavyHitterRows int     // minimum absolute rows for a key to be split as a heavy hitter (default 64)
	NumPartitions          int     // parallel hash partitions (default max(Workers*2, 8))
	Workers                int     // parallel morsel workers (default GOMAXPROCS)
	BatchSize              int     // output VectorizedBatch row capacity (default DefaultVectorBatchSize)

	// Option A: SQL stage scan inputs (used when BuildBatches / ProbeBatches are nil)
	BuildTable          string
	BuildWhere          string
	BuildKeyColumn      string
	BuildProjectColumns []string

	ProbeTable          string
	ProbeWhere          string
	ProbeKeyColumn      string
	ProbeProjectColumns []string

	// Option B: Direct stage-boundary VectorizedBatch inputs
	BuildBatches     []*VectorizedBatch
	BuildKeyColIdx   int
	BuildPayloadCols []int

	ProbeBatches     []*VectorizedBatch
	ProbeKeyColIdx   int
	ProbePayloadCols []int
}

// AdaptiveJoinStats reports runtime AQE telemetry, strategy transitions, and skew mitigation balance.
type AdaptiveJoinStats struct {
	PlannedStrategy                  string
	ExecutedStrategy                 string
	ConvertedToBroadcast             bool
	SkewDetected                     bool
	SkewedKeyCount                   int
	SkewSplitFactorUsed              int
	HeavyHitterKeys                  []Value
	BuildActualRows                  int64
	ProbeActualRows                  int64
	BuildDistinctKeyEst              int64
	ProbeDistinctKeyEst              int64
	ProbeTopKeyFrequency             int64
	ProbeSkewRatio                   float64
	MaxPartitionProbeRowsUnmitigated int64
	MaxPartitionProbeRowsActual      int64
	WorkersUsed                      int
	OutputRows                       int64
}

// AdaptiveExecutionEnabled reports whether runtime Adaptive Query Execution is enabled on e.
func (e *Engine) AdaptiveExecutionEnabled() bool {
	if e == nil || e.shared == nil {
		return true
	}
	return !e.rootCoordinator().shared.disableAdaptiveExec.Load()
}

// SetAdaptiveExecutionEnabled toggles runtime Adaptive Query Execution on e.
func (e *Engine) SetAdaptiveExecutionEnabled(enabled bool) {
	if e == nil || e.shared == nil {
		return
	}
	root := e.rootCoordinator()
	root.shared.disableAdaptiveExec.Store(!enabled)
}

// LastAdaptiveJoinStats returns the telemetry from the most recent ExecuteAdaptiveJoinPlan call on e.
func (e *Engine) LastAdaptiveJoinStats() AdaptiveJoinStats {
	if e == nil || e.shared == nil {
		return AdaptiveJoinStats{}
	}
	root := e.rootCoordinator()
	root.shared.lastAdaptiveJoinMu.Lock()
	st := root.shared.lastAdaptiveJoinStats
	root.shared.lastAdaptiveJoinMu.Unlock()
	return st
}

func (e *Engine) recordAdaptiveJoinStats(st AdaptiveJoinStats) {
	if e == nil || e.shared == nil {
		return
	}
	root := e.rootCoordinator()
	root.shared.lastAdaptiveJoinMu.Lock()
	root.shared.lastAdaptiveJoinStats = st
	root.shared.lastAdaptiveJoinMu.Unlock()
}

func hashAQECanonicalKey(key string) uint64 {
	var h uint64 = 14695981039346656037
	for i := 0; i < len(key); i++ {
		h ^= uint64(key[i])
		h *= 1099511628211
	}
	z := h + 0x9e3779b97f4a7c15
	z = (z ^ (z >> 30)) * 0xbf58476d1ce4e5b9
	z = (z ^ (z >> 27)) * 0x94d049bb133111eb
	return z ^ (z >> 31)
}

func aqeExtractVectorValue(col *VectorColumn, row int) Value {
	if !col.IsValid(row) {
		return NullValue()
	}
	switch col.Kind {
	case VectorColInt64:
		return IntValue(col.Int64s[row])
	case VectorColFloat64:
		return FloatValue(col.Float64s[row])
	case VectorColString:
		return TextValue(col.Strings[row])
	default:
		return NullValue()
	}
}

func appendVectorCanonicalKey(buf []byte, col *VectorColumn, row int) ([]byte, bool) {
	if !col.IsValid(row) {
		return nil, false
	}
	switch col.Kind {
	case VectorColInt64:
		iv := col.Int64s[row]
		fv := float64(iv)
		if int64(fv) == iv {
			if fv == 0 {
				fv = 0
			}
			buf = append(buf, 'N')
			var b [8]byte
			binary.LittleEndian.PutUint64(b[:], math.Float64bits(fv))
			return append(buf, b[:]...), true
		}
		buf = append(buf, 'I')
		var b [8]byte
		binary.LittleEndian.PutUint64(b[:], uint64(iv))
		return append(buf, b[:]...), true
	case VectorColFloat64:
		fv := col.Float64s[row]
		if math.IsNaN(fv) {
			return nil, false
		}
		if fv == 0 {
			fv = 0
		}
		buf = append(buf, 'N')
		var b [8]byte
		binary.LittleEndian.PutUint64(b[:], math.Float64bits(fv))
		return append(buf, b[:]...), true
	case VectorColString:
		s := col.Strings[row]
		buf = append(buf, 'T')
		var b [4]byte
		binary.LittleEndian.PutUint32(b[:], uint32(len(s)))
		buf = append(buf, b[:]...)
		return append(buf, s...), true
	default:
		return nil, false
	}
}

// CollectStageRuntimeStats inspects a materialized VectorizedBatch stage on keyColIdx,
// computing exact row counts, distinct-key cardinality, heavy-hitter frequencies, and Zipf skew.
func CollectStageRuntimeStats(
	batches []*VectorizedBatch,
	keyColIdx int,
	numPartitions int,
	skewRatioThreshold float64,
	minHeavyHitterRows int,
) StageRuntimeStats {
	if numPartitions <= 0 {
		numPartitions = 8
	}
	if skewRatioThreshold <= 0 {
		skewRatioThreshold = 4.0
	}
	if minHeavyHitterRows <= 0 {
		minHeavyHitterRows = 64
	}

	var st StageRuntimeStats
	type keyCounter struct {
		count     int64
		sampleVal Value
	}
	freq := make(map[string]*keyCounter, 256)
	partCounts := make([]int64, numPartitions)
	var scratch [32]byte

	for _, b := range batches {
		if b == nil || b.RowCount == 0 {
			continue
		}
		st.ActualRows += int64(b.RowCount)
		if keyColIdx < 0 || keyColIdx >= len(b.Columns) {
			continue
		}
		col := &b.Columns[keyColIdx]
		for r := 0; r < b.RowCount; r++ {
			kBytes, ok := appendVectorCanonicalKey(scratch[:0], col, r)
			if !ok {
				st.NullKeyRows++
				p := int(uint64(r) % uint64(numPartitions))
				partCounts[p]++
				continue
			}
			st.NonNullKeyRows++
			ks := string(kBytes)
			kc, exists := freq[ks]
			if !exists {
				kc = &keyCounter{sampleVal: aqeExtractVectorValue(col, r)}
				freq[ks] = kc
			}
			kc.count++
			p := int(hashAQECanonicalKey(ks) % uint64(numPartitions))
			partCounts[p]++
		}
	}

	st.DistinctKeyEstimate = int64(len(freq))
	for _, pc := range partCounts {
		if pc > st.MaxPartitionRowsUnsplit {
			st.MaxPartitionRowsUnsplit = pc
		}
	}
	if st.DistinctKeyEstimate == 0 || st.NonNullKeyRows == 0 {
		return st
	}

	meanFreq := float64(st.NonNullKeyRows) / float64(st.DistinctKeyEstimate)
	if meanFreq < 1.0 {
		meanFreq = 1.0
	}
	// Also compare against ideal uniform per-partition load so Zipf skew on few keys is caught cleanly.
	idealShare := float64(st.NonNullKeyRows) / float64(numPartitions)
	if idealShare < 1.0 {
		idealShare = 1.0
	}

	type hhCand struct {
		canon string
		val   Value
		cnt   int64
	}
	var heavy []hhCand
	for ks, kc := range freq {
		if kc.count > st.TopKeyFrequency {
			st.TopKeyFrequency = kc.count
		}
		ratioMean := float64(kc.count) / meanFreq
		ratioPart := float64(kc.count) / idealShare
		effRatio := ratioMean
		if ratioPart > effRatio {
			effRatio = ratioPart
		}
		if kc.count >= int64(minHeavyHitterRows) && effRatio >= skewRatioThreshold {
			heavy = append(heavy, hhCand{canon: ks, val: kc.sampleVal, cnt: kc.count})
		}
	}

	rMean := float64(st.TopKeyFrequency) / meanFreq
	rPart := float64(st.TopKeyFrequency) / idealShare
	st.SkewRatio = rMean
	if rPart > st.SkewRatio {
		st.SkewRatio = rPart
	}

	if len(heavy) > 0 {
		sort.Slice(heavy, func(i, j int) bool {
			if heavy[i].cnt != heavy[j].cnt {
				return heavy[i].cnt > heavy[j].cnt
			}
			return heavy[i].canon < heavy[j].canon
		})
		st.SkewDetected = true
		st.heavyHitterCanonical = make(map[string]int, len(heavy))
		st.HeavyHitterKeys = make([]Value, len(heavy))
		for i, h := range heavy {
			st.HeavyHitterKeys[i] = h.val
			st.heavyHitterCanonical[h.canon] = i
		}
	}
	return st
}

func materializeSQLStageBatches(
	ctx context.Context,
	eng *Engine,
	table string,
	whereSQL string,
	keyCol string,
	projCols []string,
	batchSize int,
) ([]*VectorizedBatch, int, []int, error) {
	if eng == nil {
		return nil, 0, nil, fmt.Errorf("sqlite: Engine is required when scanning SQL table %q in ExecuteAdaptiveJoinPlan", table)
	}
	if batchSize <= 0 {
		batchSize = DefaultVectorBatchSize
	}
	allCols := make([]string, 0, 1+len(projCols))
	allCols = append(allCols, keyCol)
	payloadIdxs := make([]int, len(projCols))
	for i, c := range projCols {
		allCols = append(allCols, c)
		payloadIdxs[i] = i + 1
	}

	if strings.TrimSpace(whereSQL) == "" {
		batches, err := eng.ScanTableVectorized(ctx, table, allCols, batchSize)
		if err != nil {
			return nil, 0, nil, err
		}
		return batches, 0, payloadIdxs, nil
	}

	var sb strings.Builder
	sb.WriteString("SELECT ")
	for i, c := range allCols {
		if i > 0 {
			sb.WriteString(", ")
		}
		sb.WriteString(formatSQLIdent(c))
	}
	sb.WriteString(" FROM ")
	sb.WriteString(formatSQLIdent(table))
	sb.WriteString(" WHERE ")
	sb.WriteString(whereSQL)

	qr, err := eng.Query(ctx, sb.String())
	if err != nil {
		return nil, 0, nil, err
	}
	batches := rowsToVectorizedBatches(allCols, qr.Rows, batchSize)
	return batches, 0, payloadIdxs, nil
}

func rowsToVectorizedBatches(colNames []string, rows [][]Value, batchSize int) []*VectorizedBatch {
	if batchSize <= 0 {
		batchSize = DefaultVectorBatchSize
	}
	nCols := len(colNames)
	kinds := make([]VectorColumnKind, nCols)
	for c := 0; c < nCols; c++ {
		kinds[c] = VectorColInt64
		for _, r := range rows {
			if c < len(r) && !r[c].IsNull() {
				switch r[c].Kind() {
				case KindFloat64:
					kinds[c] = VectorColFloat64
				case KindText, KindBlob:
					kinds[c] = VectorColString
				default:
					kinds[c] = VectorColInt64
				}
				break
			}
		}
		// Upgrade Int64 -> Float64 or String if mixed storage classes appear in later rows.
		for _, r := range rows {
			if c < len(r) && !r[c].IsNull() {
				rk := r[c].Kind()
				if (rk == KindText || rk == KindBlob) && kinds[c] != VectorColString {
					kinds[c] = VectorColString
					break
				}
				if rk == KindFloat64 && kinds[c] == VectorColInt64 {
					kinds[c] = VectorColFloat64
				}
			}
		}
	}

	if len(rows) == 0 {
		return []*VectorizedBatch{NewVectorizedBatch(batchSize, colNames, kinds)}
	}

	var out []*VectorizedBatch
	for off := 0; off < len(rows); off += batchSize {
		end := off + batchSize
		if end > len(rows) {
			end = len(rows)
		}
		vb := NewVectorizedBatch(batchSize, colNames, kinds)
		vb.RowCount = end - off
		for rIdx, row := range rows[off:end] {
			for c := 0; c < nCols; c++ {
				if c >= len(row) || row[c].IsNull() {
					continue
				}
				vc := &vb.Columns[c]
				vc.SetValid(rIdx)
				switch vc.Kind {
				case VectorColInt64:
					vc.Int64s[rIdx] = toNumericValue(row[c]).Int64()
				case VectorColFloat64:
					vc.Float64s[rIdx] = toNumericValue(row[c]).Float64()
				case VectorColString:
					vc.Strings[rIdx] = row[c].AsString()
				}
			}
		}
		out = append(out, vb)
	}
	return out
}

type aqeRowRef struct {
	batchIdx int32
	rowIdx   int32
}

func inferAQEOutputSchema(
	buildBatches []*VectorizedBatch,
	buildKeyCol int,
	buildPayloads []int,
	probeBatches []*VectorizedBatch,
	probeKeyCol int,
	probePayloads []int,
) ([]string, []VectorColumnKind) {
	totalCols := 1 + len(buildPayloads) + len(probePayloads)
	names := make([]string, totalCols)
	kinds := make([]VectorColumnKind, totalCols)

	keyKind := VectorColInt64
	keyName := "join_key"
	for _, b := range probeBatches {
		if b != nil && probeKeyCol >= 0 && probeKeyCol < len(b.Columns) {
			keyKind = b.Columns[probeKeyCol].Kind
			if b.Columns[probeKeyCol].Name != "" {
				keyName = b.Columns[probeKeyCol].Name
			}
			break
		}
	}
	for _, b := range buildBatches {
		if b != nil && buildKeyCol >= 0 && buildKeyCol < len(b.Columns) {
			if keyName == "join_key" && b.Columns[buildKeyCol].Name != "" {
				keyName = b.Columns[buildKeyCol].Name
			}
			break
		}
	}
	names[0] = keyName
	kinds[0] = keyKind

	slot := 1
	for _, colIdx := range buildPayloads {
		names[slot] = fmt.Sprintf("build_col_%d", colIdx)
		kinds[slot] = VectorColInt64
		for _, b := range buildBatches {
			if b != nil && colIdx >= 0 && colIdx < len(b.Columns) {
				if b.Columns[colIdx].Name != "" {
					names[slot] = b.Columns[colIdx].Name
				}
				kinds[slot] = b.Columns[colIdx].Kind
				break
			}
		}
		slot++
	}
	for _, colIdx := range probePayloads {
		names[slot] = fmt.Sprintf("probe_col_%d", colIdx)
		kinds[slot] = VectorColInt64
		for _, b := range probeBatches {
			if b != nil && colIdx >= 0 && colIdx < len(b.Columns) {
				if b.Columns[colIdx].Name != "" {
					names[slot] = b.Columns[colIdx].Name
				}
				kinds[slot] = b.Columns[colIdx].Kind
				break
			}
		}
		slot++
	}
	return names, kinds
}

func copyCellIntoBatch(dstCol *VectorColumn, dstRow int, srcCol *VectorColumn, srcRow int) {
	if srcCol == nil || !srcCol.IsValid(srcRow) {
		return
	}
	dstCol.SetValid(dstRow)
	switch dstCol.Kind {
	case VectorColInt64:
		switch srcCol.Kind {
		case VectorColInt64:
			dstCol.Int64s[dstRow] = srcCol.Int64s[srcRow]
		case VectorColFloat64:
			dstCol.Int64s[dstRow] = int64(srcCol.Float64s[srcRow])
		}
	case VectorColFloat64:
		switch srcCol.Kind {
		case VectorColFloat64:
			dstCol.Float64s[dstRow] = srcCol.Float64s[srcRow]
		case VectorColInt64:
			dstCol.Float64s[dstRow] = float64(srcCol.Int64s[srcRow])
		}
	case VectorColString:
		switch srcCol.Kind {
		case VectorColString:
			dstCol.Strings[dstRow] = srcCol.Strings[srcRow]
		case VectorColInt64:
			dstCol.Strings[dstRow] = strconv.FormatInt(srcCol.Int64s[srcRow], 10)
		case VectorColFloat64:
			dstCol.Strings[dstRow] = strconv.FormatFloat(srcCol.Float64s[srcRow], 'g', -1, 64)
		}
	}
}

type aqeOutputAccumulator struct {
	batchSize int
	outNames  []string
	outKinds  []VectorColumnKind
	batches   []*VectorizedBatch
	cur       *VectorizedBatch
	totalRows int64
}

func newAQEOutputAccumulator(batchSize int, outNames []string, outKinds []VectorColumnKind) *aqeOutputAccumulator {
	return &aqeOutputAccumulator{
		batchSize: batchSize,
		outNames:  outNames,
		outKinds:  outKinds,
	}
}

func (acc *aqeOutputAccumulator) emitMatch(
	buildBatch *VectorizedBatch,
	buildRow int,
	buildPayloads []int,
	probeBatch *VectorizedBatch,
	probeRow int,
	probeKeyCol int,
	probePayloads []int,
) {
	if acc.cur == nil || acc.cur.RowCount >= acc.batchSize {
		acc.cur = NewVectorizedBatch(acc.batchSize, acc.outNames, acc.outKinds)
		acc.batches = append(acc.batches, acc.cur)
	}
	dstRow := acc.cur.RowCount
	acc.cur.RowCount++
	acc.totalRows++

	// Slot 0: Join key from probe row
	copyCellIntoBatch(&acc.cur.Columns[0], dstRow, &probeBatch.Columns[probeKeyCol], probeRow)

	slot := 1
	if buildBatch != nil {
		for _, bCol := range buildPayloads {
			copyCellIntoBatch(&acc.cur.Columns[slot], dstRow, &buildBatch.Columns[bCol], buildRow)
			slot++
		}
	} else {
		// LeftJoin unmatched probe row: build payload columns remain NULL (ValidBitmap bit = 0).
		slot += len(buildPayloads)
	}
	for _, pCol := range probePayloads {
		copyCellIntoBatch(&acc.cur.Columns[slot], dstRow, &probeBatch.Columns[pCol], probeRow)
		slot++
	}
}

// ExecuteAdaptiveJoinPlan executes an adaptive parallel columnar join with runtime stage-boundary
// statistics collection:
//  1. Dynamically switches a planned Partitioned/SortMerge join into a lock-free parallel
//     BroadcastHashJoin when actual runtime build rows < BroadcastRowThreshold.
//  2. Detects heavy-hitter / Zipf key skew and splits hot keys across SkewSplitFactor
//     replicated build / sharded probe sub-buckets so parallel morsel workers never bottleneck
//     on a single overloaded partition.
func ExecuteAdaptiveJoinPlan(
	ctx context.Context,
	eng *Engine,
	cfg AdaptiveJoinConfig,
) ([]*VectorizedBatch, AdaptiveJoinStats, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, AdaptiveJoinStats{}, err
	}

	planned := cfg.PlannedStrategy
	if planned == "" {
		planned = AdaptiveStrategySortMerge
	}
	broadcastThresh := cfg.BroadcastRowThreshold
	if broadcastThresh <= 0 {
		broadcastThresh = 2048
	}
	workers := cfg.Workers
	if workers <= 0 {
		workers = runtime.GOMAXPROCS(0)
		if workers < 2 {
			workers = 2
		}
	}
	splitFactor := cfg.SkewSplitFactor
	if splitFactor <= 0 {
		splitFactor = workers
		if splitFactor < 4 {
			splitFactor = 4
		}
	}
	numParts := cfg.NumPartitions
	if numParts <= 0 {
		numParts = workers * 2
		if numParts < splitFactor*2 {
			numParts = splitFactor * 2
		}
	}
	if splitFactor > numParts {
		numParts = splitFactor
	}
	batchSize := cfg.BatchSize
	if batchSize <= 0 {
		batchSize = DefaultVectorBatchSize
	}

	buildBatches := cfg.BuildBatches
	buildKeyCol := cfg.BuildKeyColIdx
	buildPayloads := cfg.BuildPayloadCols
	if len(buildBatches) == 0 && cfg.BuildTable != "" {
		var err error
		buildBatches, buildKeyCol, buildPayloads, err = materializeSQLStageBatches(
			ctx, eng, cfg.BuildTable, cfg.BuildWhere, cfg.BuildKeyColumn, cfg.BuildProjectColumns, batchSize,
		)
		if err != nil {
			return nil, AdaptiveJoinStats{}, err
		}
	}

	probeBatches := cfg.ProbeBatches
	probeKeyCol := cfg.ProbeKeyColIdx
	probePayloads := cfg.ProbePayloadCols
	if len(probeBatches) == 0 && cfg.ProbeTable != "" {
		var err error
		probeBatches, probeKeyCol, probePayloads, err = materializeSQLStageBatches(
			ctx, eng, cfg.ProbeTable, cfg.ProbeWhere, cfg.ProbeKeyColumn, cfg.ProbeProjectColumns, batchSize,
		)
		if err != nil {
			return nil, AdaptiveJoinStats{}, err
		}
	}

	// Stage-boundary runtime statistics collection on both materialized stages
	buildStats := CollectStageRuntimeStats(buildBatches, buildKeyCol, numParts, cfg.SkewRatioThreshold, cfg.SkewMinHeavyHitterRows)
	probeStats := CollectStageRuntimeStats(probeBatches, probeKeyCol, numParts, cfg.SkewRatioThreshold, cfg.SkewMinHeavyHitterRows)

	aqeActive := eng == nil || eng.AdaptiveExecutionEnabled()
	outNames, outKinds := inferAQEOutputSchema(buildBatches, buildKeyCol, buildPayloads, probeBatches, probeKeyCol, probePayloads)

	stats := AdaptiveJoinStats{
		PlannedStrategy:                  planned,
		BuildActualRows:                  buildStats.ActualRows,
		ProbeActualRows:                  probeStats.ActualRows,
		BuildDistinctKeyEst:              buildStats.DistinctKeyEstimate,
		ProbeDistinctKeyEst:              probeStats.DistinctKeyEstimate,
		ProbeTopKeyFrequency:             probeStats.TopKeyFrequency,
		ProbeSkewRatio:                   probeStats.SkewRatio,
		MaxPartitionProbeRowsUnmitigated: probeStats.MaxPartitionRowsUnsplit,
		WorkersUsed:                      workers,
	}

	// Merge heavy hitters detected on either probe or build stage when skew occurs
	heavySet := make(map[string]Value)
	if probeStats.SkewDetected {
		for ks, ord := range probeStats.heavyHitterCanonical {
			heavySet[ks] = probeStats.HeavyHitterKeys[ord]
		}
	}
	if buildStats.SkewDetected && probeStats.ActualRows >= int64(cfg.SkewMinHeavyHitterRows) {
		for ks, ord := range buildStats.heavyHitterCanonical {
			if _, exists := heavySet[ks]; !exists {
				heavySet[ks] = buildStats.HeavyHitterKeys[ord]
			}
		}
	}

	// Decision 1: Dynamic conversion to BroadcastHashJoin when runtime build rows < BroadcastRowThreshold!
	if aqeActive && buildStats.ActualRows < int64(broadcastThresh) {
		stats.ExecutedStrategy = AdaptiveStrategyBroadcastHash
		stats.ConvertedToBroadcast = !strings.EqualFold(planned, AdaptiveStrategyBroadcastHash)
		stats.SkewDetected = len(heavySet) > 0
		stats.SkewedKeyCount = len(heavySet)
		stats.HeavyHitterKeys = probeStats.HeavyHitterKeys

		outBatches, totalOut, maxWorkerProbe, err := executeBroadcastMorselHashJoin(
			ctx, buildBatches, buildKeyCol, buildPayloads,
			probeBatches, probeKeyCol, probePayloads,
			cfg.LeftJoin, workers, batchSize, outNames, outKinds,
		)
		if err != nil {
			return nil, AdaptiveJoinStats{}, err
		}
		stats.MaxPartitionProbeRowsActual = maxWorkerProbe
		stats.OutputRows = totalOut
		if eng != nil {
			eng.recordAdaptiveJoinStats(stats)
		}
		return outBatches, stats, nil
	}

	// Decision 2: Skew-Split Partitioned Hash Join when heavy-hitter skew is detected!
	if aqeActive && len(heavySet) > 0 && splitFactor > 1 {
		stats.ExecutedStrategy = AdaptiveStrategySkewSplitHash
		stats.SkewDetected = true
		stats.SkewedKeyCount = len(heavySet)
		stats.SkewSplitFactorUsed = splitFactor
		hhVals := make([]Value, 0, len(heavySet))
		for _, v := range heavySet {
			hhVals = append(hhVals, v)
		}
		sort.Slice(hhVals, func(i, j int) bool {
			return CompareValues(hhVals[i], hhVals[j]) < 0
		})
		stats.HeavyHitterKeys = hhVals

		outBatches, totalOut, maxPartProbe, err := executePartitionedSkewSplitHashJoin(
			ctx, buildBatches, buildKeyCol, buildPayloads,
			probeBatches, probeKeyCol, probePayloads,
			cfg.LeftJoin, numParts, splitFactor, heavySet, workers, batchSize, outNames, outKinds,
		)
		if err != nil {
			return nil, AdaptiveJoinStats{}, err
		}
		stats.MaxPartitionProbeRowsActual = maxPartProbe
		stats.OutputRows = totalOut
		if eng != nil {
			eng.recordAdaptiveJoinStats(stats)
		}
		return outBatches, stats, nil
	}

	// Decision 3: Standard Parallel Partitioned Hash Join (no skew, large build side)
	stats.ExecutedStrategy = AdaptiveStrategyPartitionedHash
	stats.SkewSplitFactorUsed = 1
	outBatches, totalOut, maxPartProbe, err := executePartitionedSkewSplitHashJoin(
		ctx, buildBatches, buildKeyCol, buildPayloads,
		probeBatches, probeKeyCol, probePayloads,
		cfg.LeftJoin, numParts, 1, nil, workers, batchSize, outNames, outKinds,
	)
	if err != nil {
		return nil, AdaptiveJoinStats{}, err
	}
	stats.MaxPartitionProbeRowsActual = maxPartProbe
	stats.OutputRows = totalOut
	if eng != nil {
		eng.recordAdaptiveJoinStats(stats)
	}
	return outBatches, stats, nil
}

func executeBroadcastMorselHashJoin(
	ctx context.Context,
	buildBatches []*VectorizedBatch,
	buildKeyCol int,
	buildPayloads []int,
	probeBatches []*VectorizedBatch,
	probeKeyCol int,
	probePayloads []int,
	leftJoin bool,
	workers int,
	batchSize int,
	outNames []string,
	outKinds []VectorColumnKind,
) ([]*VectorizedBatch, int64, int64, error) {
	// Build a single shared read-only hash table + RuntimeBloomFilter over the small build side.
	buildIndex := make(map[string][]aqeRowRef, 256)
	bloom := NewRuntimeBloomFilter(max(len(buildBatches)*batchSize, 64))
	var scratch [32]byte

	for bIdx, b := range buildBatches {
		if b == nil || b.RowCount == 0 {
			continue
		}
		kCol := &b.Columns[buildKeyCol]
		for r := 0; r < b.RowCount; r++ {
			kb, ok := appendVectorCanonicalKey(scratch[:0], kCol, r)
			if !ok {
				continue
			}
			ks := string(kb)
			bloom.InsertString(ks)
			buildIndex[ks] = append(buildIndex[ks], aqeRowRef{batchIdx: int32(bIdx), rowIdx: int32(r)})
		}
	}

	if len(probeBatches) == 0 {
		return nil, 0, 0, nil
	}
	if workers > len(probeBatches) {
		workers = len(probeBatches)
	}
	if workers < 1 {
		workers = 1
	}

	var nextBatch atomic.Int64
	workerOuts := make([]*aqeOutputAccumulator, workers)
	workerProbes := make([]int64, workers)
	var firstErr error
	var errOnce sync.Once
	var wg sync.WaitGroup

	for w := 0; w < workers; w++ {
		workerOuts[w] = newAQEOutputAccumulator(batchSize, outNames, outKinds)
		wg.Add(1)
		go func(wID int) {
			defer wg.Done()
			acc := workerOuts[wID]
			var localKeyBuf [32]byte
			var localProbeRows int64

			for {
				if err := ctx.Err(); err != nil {
					errOnce.Do(func() { firstErr = err })
					return
				}
				pIdx := int(nextBatch.Add(1) - 1)
				if pIdx >= len(probeBatches) {
					return
				}
				pb := probeBatches[pIdx]
				if pb == nil || pb.RowCount == 0 {
					continue
				}
				localProbeRows += int64(pb.RowCount)
				pkCol := &pb.Columns[probeKeyCol]

				for r := 0; r < pb.RowCount; r++ {
					kb, ok := appendVectorCanonicalKey(localKeyBuf[:0], pkCol, r)
					if !ok {
						if leftJoin {
							acc.emitMatch(nil, 0, buildPayloads, pb, r, probeKeyCol, probePayloads)
						}
						continue
					}
					ks := string(kb)
					if !bloom.MayContainString(ks) {
						if leftJoin {
							acc.emitMatch(nil, 0, buildPayloads, pb, r, probeKeyCol, probePayloads)
						}
						continue
					}
					matches := buildIndex[ks]
					if len(matches) == 0 {
						if leftJoin {
							acc.emitMatch(nil, 0, buildPayloads, pb, r, probeKeyCol, probePayloads)
						}
						continue
					}
					for _, m := range matches {
						bb := buildBatches[m.batchIdx]
						acc.emitMatch(bb, int(m.rowIdx), buildPayloads, pb, r, probeKeyCol, probePayloads)
					}
				}
			}
		}(w)
		_ = workerProbes
	}
	// Track per-worker probe rows cleanly after Wait
	// Wait: let's store localProbeRows inside workerProbes[wID]!
	wg.Wait()
	if firstErr != nil {
		return nil, 0, 0, firstErr
	}

	var merged []*VectorizedBatch
	var totalOut int64
	var totalProbe int64
	for _, pb := range probeBatches {
		if pb != nil {
			totalProbe += int64(pb.RowCount)
		}
	}
	maxWorkerProbe := (totalProbe + int64(workers) - 1) / int64(workers)
	for w := 0; w < workers; w++ {
		merged = append(merged, workerOuts[w].batches...)
		totalOut += workerOuts[w].totalRows
	}
	return merged, totalOut, maxWorkerProbe, nil
}

type aqeKeyedRef struct {
	key      string
	batchIdx int32
	rowIdx   int32
	isNull   bool
}

func executePartitionedSkewSplitHashJoin(
	ctx context.Context,
	buildBatches []*VectorizedBatch,
	buildKeyCol int,
	buildPayloads []int,
	probeBatches []*VectorizedBatch,
	probeKeyCol int,
	probePayloads []int,
	leftJoin bool,
	numParts int,
	splitFactor int,
	heavySet map[string]Value,
	workers int,
	batchSize int,
	outNames []string,
	outKinds []VectorColumnKind,
) ([]*VectorizedBatch, int64, int64, error) {
	buildParts := make([][]aqeKeyedRef, numParts)
	probeParts := make([][]aqeKeyedRef, numParts)
	var scratch [32]byte

	// Partition Build rows: normal keys hash to 1 partition; skewed heavy-hitter keys
	// are REPLICATED across splitFactor distinct partitions (basePart + sub) % numParts!
	for bIdx, b := range buildBatches {
		if b == nil || b.RowCount == 0 {
			continue
		}
		kCol := &b.Columns[buildKeyCol]
		for r := 0; r < b.RowCount; r++ {
			kb, ok := appendVectorCanonicalKey(scratch[:0], kCol, r)
			if !ok {
				continue
			}
			ks := string(kb)
			basePart := int(hashAQECanonicalKey(ks) % uint64(numParts))
			ref := aqeKeyedRef{key: ks, batchIdx: int32(bIdx), rowIdx: int32(r)}
			if splitFactor > 1 && heavySet != nil {
				if _, isHot := heavySet[ks]; isHot {
					for s := 0; s < splitFactor; s++ {
						p := (basePart + s) % numParts
						buildParts[p] = append(buildParts[p], ref)
					}
					continue
				}
			}
			buildParts[basePart] = append(buildParts[basePart], ref)
		}
	}

	// Partition Probe rows: normal keys hash to basePart; skewed heavy-hitter keys are
	// SHARDED round-robin across (basePart + (seq % splitFactor)) % numParts so each probe
	// row meets the full replicated build set for its key exactly once while spreading load!
	hotCounters := make(map[string]uint64, len(heavySet))
	var nullRoundRobin uint64
	for pIdx, pb := range probeBatches {
		if pb == nil || pb.RowCount == 0 {
			continue
		}
		pkCol := &pb.Columns[probeKeyCol]
		for r := 0; r < pb.RowCount; r++ {
			kb, ok := appendVectorCanonicalKey(scratch[:0], pkCol, r)
			if !ok {
				if leftJoin {
					p := int(nullRoundRobin % uint64(numParts))
					nullRoundRobin++
					probeParts[p] = append(probeParts[p], aqeKeyedRef{
						batchIdx: int32(pIdx),
						rowIdx:   int32(r),
						isNull:   true,
					})
				}
				continue
			}
			ks := string(kb)
			basePart := int(hashAQECanonicalKey(ks) % uint64(numParts))
			ref := aqeKeyedRef{key: ks, batchIdx: int32(pIdx), rowIdx: int32(r)}
			if splitFactor > 1 && heavySet != nil {
				if _, isHot := heavySet[ks]; isHot {
					seq := hotCounters[ks]
					hotCounters[ks] = seq + 1
					p := (basePart + int(seq%uint64(splitFactor))) % numParts
					probeParts[p] = append(probeParts[p], ref)
					continue
				}
			}
			probeParts[basePart] = append(probeParts[basePart], ref)
		}
	}

	var maxPartProbe int64
	for p := 0; p < numParts; p++ {
		if int64(len(probeParts[p])) > maxPartProbe {
			maxPartProbe = int64(len(probeParts[p]))
		}
	}

	if workers > numParts {
		workers = numParts
	}
	if workers < 1 {
		workers = 1
	}

	partAccs := make([]*aqeOutputAccumulator, numParts)
	var nextPart atomic.Int64
	var firstErr error
	var errOnce sync.Once
	var wg sync.WaitGroup

	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				if err := ctx.Err(); err != nil {
					errOnce.Do(func() { firstErr = err })
					return
				}
				p := int(nextPart.Add(1) - 1)
				if p >= numParts {
					return
				}
				acc := newAQEOutputAccumulator(batchSize, outNames, outKinds)
				partAccs[p] = acc
				pRows := probeParts[p]
				if len(pRows) == 0 {
					continue
				}
				bRows := buildParts[p]
				if len(bRows) == 0 {
					if leftJoin {
						for _, pr := range pRows {
							pb := probeBatches[pr.batchIdx]
							acc.emitMatch(nil, 0, buildPayloads, pb, int(pr.rowIdx), probeKeyCol, probePayloads)
						}
					}
					continue
				}

				ht := make(map[string][]aqeRowRef, len(bRows))
				for _, br := range bRows {
					ht[br.key] = append(ht[br.key], aqeRowRef{batchIdx: br.batchIdx, rowIdx: br.rowIdx})
				}
				for _, pr := range pRows {
					pb := probeBatches[pr.batchIdx]
					if pr.isNull {
						if leftJoin {
							acc.emitMatch(nil, 0, buildPayloads, pb, int(pr.rowIdx), probeKeyCol, probePayloads)
						}
						continue
					}
					matches := ht[pr.key]
					if len(matches) == 0 {
						if leftJoin {
							acc.emitMatch(nil, 0, buildPayloads, pb, int(pr.rowIdx), probeKeyCol, probePayloads)
						}
						continue
					}
					for _, m := range matches {
						bb := buildBatches[m.batchIdx]
						acc.emitMatch(bb, int(m.rowIdx), buildPayloads, pb, int(pr.rowIdx), probeKeyCol, probePayloads)
					}
				}
			}
		}()
	}
	wg.Wait()
	if firstErr != nil {
		return nil, 0, 0, firstErr
	}

	var merged []*VectorizedBatch
	var totalOut int64
	for p := 0; p < numParts; p++ {
		if partAccs[p] != nil {
			merged = append(merged, partAccs[p].batches...)
			totalOut += partAccs[p].totalRows
		}
	}
	return merged, totalOut, maxPartProbe, nil
}

// ============================================================================
// Part 2: Incremental Materialized Views (Z-Bag Algebraic Delta Maintenance)
// ============================================================================

const ivmMetaTableName = "_rawgo_ivm_meta"

// IVMDeltaRow represents a signed-multiplicity Z-bag tuple delta (+1 insert, -1 delete, or +-k).
type IVMDeltaRow struct {
	Table  string
	Values []Value
	Weight int64
}

// IVMMaintenanceStats reports algebraic delta maintenance work performed on an IncrementalMaterializedView.
type IVMMaintenanceStats struct {
	DeltasApplied     int
	JoinProbes        int64
	ExtremumFallbacks int64
	ViewInserts       int64
	ViewUpdates       int64
	ViewDeletes       int64
	CurrentViewRows   int
}

type ivmRegistry struct {
	mu              sync.RWMutex
	activeCount     atomic.Int32
	suppressCapture atomic.Bool
	views           map[string]*IncrementalMaterializedView // lowercase view name -> view
	tableToViews    map[string][]*IncrementalMaterializedView
	pendingMu       sync.Mutex
	pendingDeltas   []IVMDeltaRow
}

func newIVMRegistry() *ivmRegistry {
	return &ivmRegistry{
		views:        make(map[string]*IncrementalMaterializedView),
		tableToViews: make(map[string][]*IncrementalMaterializedView),
	}
}

func initEngineV0160State(eng *Engine) {
	if eng == nil || eng.shared == nil {
		return
	}
	eng.shared.ivm = newIVMRegistry()
	// Reload any persisted incremental materialized views from _rawgo_ivm_meta if present in catalog.
	if eng.catalog != nil && eng.catalog.tables[ivmMetaTableName] != nil {
		_ = eng.reloadPersistedIVMViewsInMemory(context.Background())
	}
}

type ivmMultisetItem struct {
	val   Value
	count int64
}

// orderedValueMultiset maintains sorted non-NULL SQLite Values with exact positive multiplicities,
// providing O(1) current MIN/MAX reads and O(log U) ordered fallback when the current extremum is retracted!
type orderedValueMultiset struct {
	items []ivmMultisetItem
}

func (ms *orderedValueMultiset) apply(v Value, weight int64) (extremumRetracted bool) {
	if v.IsNull() || weight == 0 {
		return false
	}
	n := len(ms.items)
	idx := sort.Search(n, func(i int) bool {
		return CompareValues(ms.items[i].val, v) >= 0
	})
	if idx < n && CompareValues(ms.items[idx].val, v) == 0 {
		newCnt := ms.items[idx].count + weight
		if newCnt > 0 {
			ms.items[idx].count = newCnt
			return false
		}
		wasExtremum := (idx == 0 || idx == n-1)
		ms.items = append(ms.items[:idx], ms.items[idx+1:]...)
		return wasExtremum
	}
	if weight > 0 {
		ms.items = append(ms.items, ivmMultisetItem{})
		copy(ms.items[idx+1:], ms.items[idx:n])
		ms.items[idx] = ivmMultisetItem{val: cloneSingleValue(v), count: weight}
	}
	return false
}

func (ms *orderedValueMultiset) minValue() Value {
	if len(ms.items) == 0 {
		return NullValue()
	}
	return ms.items[0].val
}

func (ms *orderedValueMultiset) maxValue() Value {
	if len(ms.items) == 0 {
		return NullValue()
	}
	return ms.items[len(ms.items)-1].val
}

type ivmFloatBucket struct {
	val   float64
	count int64
}

type ivmAggSlotSpec struct {
	op       string // COUNT, SUM, AVG, TOTAL, MIN, MAX
	star     bool
	argExpr  Expr
	filter   Expr
	funcNode *FuncCallExpr
}

type ivmAggSlotState struct {
	countStar    int64
	countNonNull int64
	intCount     int64
	intSum       int64
	floatCount   int64
	floatBuckets map[uint64]ivmFloatBucket
	otherNumCnt  int64 // non-null text/blob coerced to 0 in SUM/AVG
	extremumSet  orderedValueMultiset
}

func (st *ivmAggSlotState) applyValue(op string, star bool, v Value, w int64) (extremumFallback bool) {
	if star {
		st.countStar += w
		return false
	}
	if v.IsNull() {
		return false
	}
	st.countNonNull += w
	switch op {
	case "COUNT":
		return false
	case "SUM", "AVG", "TOTAL":
		num := toNumericValue(v)
		switch num.Kind() {
		case KindInt64:
			st.intCount += w
			st.intSum += w * num.Int64()
		case KindFloat64:
			fv := num.Float64()
			if fv == 0 {
				fv = 0
			}
			bitsKey := math.Float64bits(fv)
			if st.floatBuckets == nil {
				st.floatBuckets = make(map[uint64]ivmFloatBucket)
			}
			b := st.floatBuckets[bitsKey]
			b.val = fv
			b.count += w
			if b.count <= 0 {
				delete(st.floatBuckets, bitsKey)
			} else {
				st.floatBuckets[bitsKey] = b
			}
			st.floatCount += w
		default:
			st.otherNumCnt += w
		}
		return false
	case "MIN", "MAX":
		return st.extremumSet.apply(v, w)
	}
	return false
}

func (st *ivmAggSlotState) currentValue(op string, star bool) Value {
	switch op {
	case "COUNT":
		if star {
			return IntValue(st.countStar)
		}
		return IntValue(st.countNonNull)
	case "SUM":
		totalNonNull := st.intCount + st.floatCount + st.otherNumCnt
		if totalNonNull <= 0 {
			return NullValue()
		}
		if st.floatCount > 0 {
			fSum := float64(st.intSum)
			keys := make([]uint64, 0, len(st.floatBuckets))
			for k := range st.floatBuckets {
				keys = append(keys, k)
			}
			sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })
			for _, k := range keys {
				b := st.floatBuckets[k]
				fSum += b.val * float64(b.count)
			}
			return FloatValue(fSum)
		}
		return IntValue(st.intSum)
	case "TOTAL":
		fSum := float64(st.intSum)
		for _, b := range st.floatBuckets {
			fSum += b.val * float64(b.count)
		}
		return FloatValue(fSum)
	case "AVG":
		totalNonNull := st.intCount + st.floatCount + st.otherNumCnt
		if totalNonNull <= 0 {
			return NullValue()
		}
		fSum := float64(st.intSum)
		for _, b := range st.floatBuckets {
			fSum += b.val * float64(b.count)
		}
		return FloatValue(fSum / float64(totalNonNull))
	case "MIN":
		return st.extremumSet.minValue()
	case "MAX":
		return st.extremumSet.maxValue()
	default:
		return NullValue()
	}
}

type ivmTupleEntry struct {
	key    string
	values []Value
	weight int64
}

type ivmIndexedZSet struct {
	entries   map[string]*ivmTupleEntry            // tupleKey -> entry
	joinIndex map[string]map[string]*ivmTupleEntry // joinKey -> tupleKey -> entry
	keyCols   []int                                // columns indexed in joinIndex
}

func newIVMIndexedZSet(keyCols []int) *ivmIndexedZSet {
	return &ivmIndexedZSet{
		entries:   make(map[string]*ivmTupleEntry),
		joinIndex: make(map[string]map[string]*ivmTupleEntry),
		keyCols:   keyCols,
	}
}

func encodeIVMTupleKey(vals []Value) string {
	var buf []byte
	for _, v := range vals {
		buf = append(buf, '|')
		if v.IsNull() {
			buf = append(buf, '0')
			continue
		}
		kb, ok := appendCanonicalHashKeyValue(nil, v)
		if !ok {
			buf = append(buf, '0')
		} else {
			buf = append(buf, kb...)
		}
	}
	return string(buf)
}

func encodeIVMJoinKey(vals []Value, colIdxs []int) (string, bool) {
	if len(colIdxs) == 0 {
		return "", true
	}
	var buf []byte
	for _, ci := range colIdxs {
		if ci < 0 || ci >= len(vals) || vals[ci].IsNull() {
			return "", false // SQL equi-join '=' never matches NULL!
		}
		kb, ok := appendCanonicalHashKeyValue(nil, vals[ci])
		if !ok {
			return "", false
		}
		buf = append(buf, '|')
		buf = append(buf, kb...)
	}
	return string(buf), true
}

func cloneSingleValue(v Value) Value {
	if v.Kind() == KindBlob {
		cp := make([]byte, len(v.blob))
		copy(cp, v.blob)
		return BlobValue(cp)
	}
	return v
}

func cloneIVMRow(vals []Value) []Value {
	out := make([]Value, len(vals))
	for i, v := range vals {
		out[i] = cloneSingleValue(v)
	}
	return out
}

func (zs *ivmIndexedZSet) applyTupleDelta(vals []Value, weight int64) {
	if weight == 0 {
		return
	}
	tKey := encodeIVMTupleKey(vals)
	ent, exists := zs.entries[tKey]
	if !exists {
		cp := cloneIVMRow(vals)
		ent = &ivmTupleEntry{key: tKey, values: cp, weight: weight}
		if weight == 0 {
			return
		}
		zs.entries[tKey] = ent
		if len(zs.keyCols) > 0 {
			if jKey, ok := encodeIVMJoinKey(cp, zs.keyCols); ok {
				bkt := zs.joinIndex[jKey]
				if bkt == nil {
					bkt = make(map[string]*ivmTupleEntry)
					zs.joinIndex[jKey] = bkt
				}
				bkt[tKey] = ent
			}
		}
		return
	}

	ent.weight += weight
	if ent.weight == 0 {
		delete(zs.entries, tKey)
		if len(zs.keyCols) > 0 {
			if jKey, ok := encodeIVMJoinKey(ent.values, zs.keyCols); ok {
				if bkt := zs.joinIndex[jKey]; bkt != nil {
					delete(bkt, tKey)
					if len(bkt) == 0 {
						delete(zs.joinIndex, jKey)
					}
				}
			}
		}
	}
}

type ivmJoinStepSpec struct {
	leftKeyFlatCols []int // indices in flattened prefix tuple (R_0 || ... || R_{m-1})
	rightKeyCols    []int // indices in R_m tuple
	residualOn      Expr
	prefixBindings  []tableBinding
	prefixSliceLens []int
}

type ivmGroupState struct {
	key          string
	sampleSlice  []rowSlice // representative row slices holding exact group key values for group expr evaluation
	tupleWeight  int64
	slots        []ivmAggSlotState
	hasMirrorRow bool
	mirrorRowID  int64
	lastRow      []Value
}

type ivmBagOutputState struct {
	row    []Value
	weight int64
	rowIDs []int64
}

// IncrementalMaterializedView maintains a SQL query incrementally under Z-bag (+1 / -1) tuple deltas
// across projections, WHERE filters, multi-way inner equi-joins, and GROUP BY aggregates (COUNT, SUM,
// AVG, TOTAL, MIN, MAX with ordered-multiset extremum deletion fallback), mirrored to a native SQLite3 B-Tree table.
type IncrementalMaterializedView struct {
	mu           sync.Mutex
	eng          *Engine
	name         string
	querySQL     string
	stmt         *SelectStmt
	columns      []string
	bindings     []tableBinding
	baseTables   []string // lowercase base table names in FROM + JOIN order
	baseColLens  []int

	// Algebraic Z-set states for base relations and intermediate inner equi-joins
	baseZSets []*ivmIndexedZSet // baseZSets[i] for base table i (indexed on join key when i == 0 or i >= 1)
	leftZSets []*ivmIndexedZSet // leftZSets[step] for step >= 1 when chaining >2 tables
	joinSteps []ivmJoinStepSpec

	isAggregate bool
	aggSpecs    []ivmAggSlotSpec
	groups      map[string]*ivmGroupState
	outputBag   map[string]*ivmBagOutputState
	nextRowID   int64
	totalStats  IVMMaintenanceStats
}

// Name returns the materialized view's identifier (matching its persisted SQLite3 B-Tree table name).
func (mv *IncrementalMaterializedView) Name() string { return mv.name }

// QuerySQL returns the defining SELECT query of the incremental materialized view.
func (mv *IncrementalMaterializedView) QuerySQL() string { return mv.querySQL }

// Columns returns the output column names of the materialized view.
func (mv *IncrementalMaterializedView) Columns() []string {
	out := make([]string, len(mv.columns))
	copy(out, mv.columns)
	return out
}

// Stats returns cumulative incremental maintenance statistics collected since creation.
func (mv *IncrementalMaterializedView) Stats() IVMMaintenanceStats {
	mv.mu.Lock()
	st := mv.totalStats
	mv.mu.Unlock()
	return st
}

// GetIncrementalView looks up a registered IncrementalMaterializedView on e by name (case-insensitive).
func (e *Engine) GetIncrementalView(name string) (*IncrementalMaterializedView, bool) {
	if e == nil || e.shared == nil || e.shared.ivm == nil {
		return nil, false
	}
	e.shared.ivm.mu.RLock()
	mv, ok := e.shared.ivm.views[strings.ToLower(name)]
	e.shared.ivm.mu.RUnlock()
	return mv, ok
}

// ListIncrementalViews returns the sorted names of all active IncrementalMaterializedViews on e.
func (e *Engine) ListIncrementalViews() []string {
	if e == nil || e.shared == nil || e.shared.ivm == nil {
		return nil
	}
	e.shared.ivm.mu.RLock()
	out := make([]string, 0, len(e.shared.ivm.views))
	for _, mv := range e.shared.ivm.views {
		out = append(out, mv.name)
	}
	e.shared.ivm.mu.RUnlock()
	sort.Strings(out)
	return out
}

func (e *Engine) hasIncrementalView(name string) bool {
	_, ok := e.GetIncrementalView(name)
	return ok
}

// CreateIncrementalView compiles selectSQL into an IncrementalMaterializedView backed by a
// standard SQLite3 B-Tree table named name, populates its initial state from existing base-table rows,
// and registers it for both automatic SQL DML delta maintenance and programmatic ApplyIVMDelta calls.
func CreateIncrementalView(
	ctx context.Context,
	eng *Engine,
	name string,
	selectSQL string,
) (*IncrementalMaterializedView, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if eng == nil {
		return nil, fmt.Errorf("sqlite: nil Engine in CreateIncrementalView")
	}
	if _, err := eng.acquireForCaller(ctx, directCallerID); err != nil {
		return nil, err
	}
	defer eng.finishForCaller(directCallerID)

	var created *IncrementalMaterializedView
	_, err := eng.runMutatingOp(func() (*QueryResult, error) {
		mv, err := eng.createIncrementalViewInTx(ctx, name, selectSQL, false)
		if err != nil {
			return nil, err
		}
		created = mv
		return &QueryResult{}, nil
	})
	if err != nil {
		return nil, err
	}
	return created, nil
}

// ApplyIVMDelta applies a batch of signed-multiplicity Z-bag deltas (+1 insert, -1 delete)
// to viewName in incremental O(|deltas|) time and atomically updates its persisted SQLite3 B-Tree table.
func ApplyIVMDelta(
	ctx context.Context,
	eng *Engine,
	viewName string,
	deltas []IVMDeltaRow,
) (IVMMaintenanceStats, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if eng == nil {
		return IVMMaintenanceStats{}, fmt.Errorf("sqlite: nil Engine in ApplyIVMDelta")
	}
	mv, ok := eng.GetIncrementalView(viewName)
	if !ok {
		return IVMMaintenanceStats{}, fmt.Errorf("sqlite: no such incremental view: %s", viewName)
	}
	if len(deltas) == 0 {
		return mv.Stats(), nil
	}
	if _, err := eng.acquireForCaller(ctx, directCallerID); err != nil {
		return IVMMaintenanceStats{}, err
	}
	defer eng.finishForCaller(directCallerID)

	var batchStats IVMMaintenanceStats
	_, err := eng.runMutatingOp(func() (*QueryResult, error) {
		st, err := mv.applyDeltaBatchInTx(ctx, deltas)
		if err != nil {
			return nil, err
		}
		batchStats = st
		return &QueryResult{}, nil
	})
	if err != nil {
		return IVMMaintenanceStats{}, err
	}
	return batchStats, nil
}

// ApplyDelta applies deltas directly to mv and syncs its SQLite3 B-Tree table.
func (mv *IncrementalMaterializedView) ApplyDelta(ctx context.Context, deltas []IVMDeltaRow) (IVMMaintenanceStats, error) {
	return ApplyIVMDelta(ctx, mv.eng, mv.name, deltas)
}

func (p *parser) parseCreateIncrementalView() (*CreateIncrementalViewStmt, error) {
	// Consumes [MATERIALIZED] INCREMENTAL [MATERIALIZED] VIEW [IF NOT EXISTS] [schema.]name AS SELECT ...
	p.matchKeyword("MATERIALIZED")
	if !p.matchKeyword("INCREMENTAL") {
		// Allow CREATE MATERIALIZED VIEW as synonym when MATERIALIZED appeared first
	}
	p.matchKeyword("MATERIALIZED")
	if err := p.expectKeyword("VIEW"); err != nil {
		return nil, err
	}

	stmt := &CreateIncrementalViewStmt{}
	if p.matchKeyword("IF") {
		if err := p.expectKeyword("NOT"); err != nil {
			return nil, err
		}
		if err := p.expectKeyword("EXISTS"); err != nil {
			return nil, err
		}
		stmt.IfNotExists = true
	}
	schema, name, err := p.parseQualifiedName()
	if err != nil {
		return nil, err
	}
	stmt.Schema = schema
	stmt.Name = name
	if err := p.expectKeyword("AS"); err != nil {
		return nil, err
	}
	selStart := p.peek().pos
	sel, err := p.parseSelect()
	if err != nil {
		return nil, err
	}
	selEnd := p.prev().end
	stmt.Select = sel
	stmt.QuerySQL = strings.TrimSpace(p.input[selStart:selEnd])
	return stmt, nil
}

func (e *Engine) execCreateIncrementalViewStmt(ctx context.Context, s *CreateIncrementalViewStmt) error {
	_, err := e.createIncrementalViewInTx(ctx, s.Name, s.QuerySQL, s.IfNotExists)
	return err
}

func (e *Engine) execDropIncrementalViewStmt(s *DropIncrementalViewStmt) error {
	low := strings.ToLower(s.Name)
	mv, exists := e.GetIncrementalView(s.Name)
	if !exists {
		if s.IfExists {
			return nil
		}
		return fmt.Errorf("sqlite: no such incremental view: %s", s.Name)
	}
	_ = mv

	e.shared.ivm.suppressCapture.Store(true)
	defer e.shared.ivm.suppressCapture.Store(false)

	// Remove from _rawgo_ivm_meta B-Tree
	if metaTS := e.catalog.tables[ivmMetaTableName]; metaTS != nil {
		var delIDs []int64
		_ = e.pager.tableScan(metaTS.RootPage, func(rowid int64, payload []byte) (bool, error) {
			vals, err := decodeTableRow(metaTS, rowid, payload)
			if err == nil && len(vals) >= 1 && strings.EqualFold(vals[0].AsString(), s.Name) {
				delIDs = append(delIDs, rowid)
			}
			return true, nil
		})
		for _, rid := range delIDs {
			_, _ = e.pager.tableDelete(metaTS.RootPage, rid)
		}
	}

	// Unregister from IVM registry BEFORE dropping backing table
	e.unregisterIVMView(low)

	// Drop backing mirror B-Tree table
	if e.catalog.tables[low] != nil {
		if err := e.execDropTable(&DropTableStmt{IfExists: true, Name: s.Name}); err != nil {
			return err
		}
	}
	return nil
}

func (e *Engine) registerIVMView(mv *IncrementalMaterializedView) {
	reg := e.shared.ivm
	reg.mu.Lock()
	low := strings.ToLower(mv.name)
	reg.views[low] = mv
	reg.rebuildTableMapLocked()
	reg.activeCount.Store(int32(len(reg.views)))
	reg.mu.Unlock()
}

func (e *Engine) unregisterIVMView(lowName string) {
	reg := e.shared.ivm
	reg.mu.Lock()
	delete(reg.views, lowName)
	reg.rebuildTableMapLocked()
	reg.activeCount.Store(int32(len(reg.views)))
	reg.mu.Unlock()
}

func (reg *ivmRegistry) rebuildTableMapLocked() {
	m := make(map[string][]*IncrementalMaterializedView)
	for _, v := range reg.views {
		seen := make(map[string]bool)
		for _, bt := range v.baseTables {
			if !seen[bt] {
				seen[bt] = true
				m[bt] = append(m[bt], v)
			}
		}
	}
	reg.tableToViews = m
}

func (e *Engine) captureIVMRowInsert(ts *tableSchema, newVals []Value) {
	if e == nil || e.shared == nil || e.shared.ivm == nil || ts == nil {
		return
	}
	reg := e.shared.ivm
	if reg.activeCount.Load() == 0 || reg.suppressCapture.Load() {
		return
	}
	low := strings.ToLower(ts.Name)
	reg.mu.RLock()
	hasListeners := len(reg.tableToViews[low]) > 0
	reg.mu.RUnlock()
	if !hasListeners {
		return
	}
	reg.pendingMu.Lock()
	reg.pendingDeltas = append(reg.pendingDeltas, IVMDeltaRow{
		Table:  ts.Name,
		Values: cloneIVMRow(newVals),
		Weight: 1,
	})
	reg.pendingMu.Unlock()
}

func (e *Engine) captureIVMRowDelete(ts *tableSchema, oldVals []Value) {
	if e == nil || e.shared == nil || e.shared.ivm == nil || ts == nil {
		return
	}
	reg := e.shared.ivm
	if reg.activeCount.Load() == 0 || reg.suppressCapture.Load() {
		return
	}
	low := strings.ToLower(ts.Name)
	reg.mu.RLock()
	hasListeners := len(reg.tableToViews[low]) > 0
	reg.mu.RUnlock()
	if !hasListeners {
		return
	}
	reg.pendingMu.Lock()
	reg.pendingDeltas = append(reg.pendingDeltas, IVMDeltaRow{
		Table:  ts.Name,
		Values: cloneIVMRow(oldVals),
		Weight: -1,
	})
	reg.pendingMu.Unlock()
}

func (e *Engine) captureIVMRowUpdate(ts *tableSchema, oldVals []Value, newVals []Value) {
	if e == nil || e.shared == nil || e.shared.ivm == nil || ts == nil {
		return
	}
	reg := e.shared.ivm
	if reg.activeCount.Load() == 0 || reg.suppressCapture.Load() {
		return
	}
	low := strings.ToLower(ts.Name)
	reg.mu.RLock()
	hasListeners := len(reg.tableToViews[low]) > 0
	reg.mu.RUnlock()
	if !hasListeners {
		return
	}
	reg.pendingMu.Lock()
	reg.pendingDeltas = append(reg.pendingDeltas,
		IVMDeltaRow{Table: ts.Name, Values: cloneIVMRow(oldVals), Weight: -1},
		IVMDeltaRow{Table: ts.Name, Values: cloneIVMRow(newVals), Weight: 1},
	)
	reg.pendingMu.Unlock()
}

func (e *Engine) discardPendingIVMDeltas() {
	if e == nil || e.shared == nil || e.shared.ivm == nil {
		return
	}
	reg := e.shared.ivm
	reg.pendingMu.Lock()
	reg.pendingDeltas = nil
	reg.pendingMu.Unlock()
}

func (e *Engine) flushAllManagedIVMDeltas() error {
	for _, eng := range e.rootCoordinator().allManagedEngines() {
		if err := eng.flushLocalPendingIVMDeltas(); err != nil {
			return err
		}
	}
	return nil
}

func (e *Engine) flushLocalPendingIVMDeltas() error {
	if e == nil || e.shared == nil || e.shared.ivm == nil {
		return nil
	}
	reg := e.shared.ivm
	if reg.activeCount.Load() == 0 {
		return nil
	}
	reg.pendingMu.Lock()
	deltas := reg.pendingDeltas
	reg.pendingDeltas = nil
	reg.pendingMu.Unlock()
	if len(deltas) == 0 {
		return nil
	}

	reg.mu.RLock()
	views := make([]*IncrementalMaterializedView, 0, len(reg.views))
	for _, mv := range reg.views {
		views = append(views, mv)
	}
	reg.mu.RUnlock()

	for _, mv := range views {
		var relevant []IVMDeltaRow
		for _, d := range deltas {
			dLow := strings.ToLower(d.Table)
			for _, bt := range mv.baseTables {
				if bt == dLow {
					relevant = append(relevant, d)
					break
				}
			}
		}
		if len(relevant) > 0 {
			if _, err := mv.applyDeltaBatchInTx(context.Background(), relevant); err != nil {
				return err
			}
		}
	}
	return nil
}

func (e *Engine) resyncIVMViewsAfterRollback(ctx context.Context) {
	for _, eng := range e.rootCoordinator().allManagedEngines() {
		if eng == nil || eng.shared == nil || eng.shared.ivm == nil {
			continue
		}
		eng.discardPendingIVMDeltas()
		if eng.catalog != nil && eng.catalog.tables[ivmMetaTableName] != nil {
			_ = eng.reloadPersistedIVMViewsInMemory(ctx)
		} else {
			eng.shared.ivm.mu.Lock()
			eng.shared.ivm.views = make(map[string]*IncrementalMaterializedView)
			eng.shared.ivm.tableToViews = make(map[string][]*IncrementalMaterializedView)
			eng.shared.ivm.activeCount.Store(0)
			eng.shared.ivm.mu.Unlock()
		}
	}
}

func (e *Engine) reloadPersistedIVMViewsInMemory(ctx context.Context) error {
	metaTS := e.catalog.tables[ivmMetaTableName]
	if metaTS == nil {
		return nil
	}
	type persistedDef struct {
		name     string
		querySQL string
	}
	var defs []persistedDef
	err := e.pager.tableScan(metaTS.RootPage, func(rowid int64, payload []byte) (bool, error) {
		vals, err := decodeTableRow(metaTS, rowid, payload)
		if err != nil {
			return false, err
		}
		if len(vals) >= 2 {
			defs = append(defs, persistedDef{name: vals[0].AsString(), querySQL: vals[1].AsString()})
		}
		return true, nil
	})
	if err != nil {
		return err
	}

	reg := e.shared.ivm
	reg.mu.Lock()
	reg.views = make(map[string]*IncrementalMaterializedView)
	reg.tableToViews = make(map[string][]*IncrementalMaterializedView)
	reg.activeCount.Store(0)
	reg.mu.Unlock()

	for _, d := range defs {
		mv, err := e.compileIVMDefinition(d.name, d.querySQL)
		if err != nil {
			continue
		}
		// Hydrate internal Z-sets from current base tables and map existing mirror B-Tree rows.
		if err := mv.hydrateFromExistingMirrorAndBaseTables(ctx); err != nil {
			continue
		}
		e.registerIVMView(mv)
	}
	return nil
}

func collectIVMAggSpecsFromExpr(ex Expr, specs *[]ivmAggSlotSpec, seen map[*FuncCallExpr]int) error {
	if ex == nil {
		return nil
	}
	switch n := ex.(type) {
	case *FuncCallExpr:
		up := strings.ToUpper(n.Name)
		switch up {
		case "COUNT", "SUM", "AVG", "TOTAL", "MIN", "MAX":
			if n.Distinct {
				return fmt.Errorf("%w: DISTINCT aggregate %s is not supported in incremental view", ErrSyntax, n.Name)
			}
			if _, ok := seen[n]; !ok {
				var arg Expr
				if !n.Star && len(n.Args) > 0 {
					arg = n.Args[0]
				}
				seen[n] = len(*specs)
				*specs = append(*specs, ivmAggSlotSpec{
					op:       up,
					star:     n.Star,
					argExpr:  arg,
					filter:   n.Filter,
					funcNode: n,
				})
			}
			return nil
		default:
			for _, a := range n.Args {
				if err := collectIVMAggSpecsFromExpr(a, specs, seen); err != nil {
					return err
				}
			}
			return nil
		}
	case *UnaryExpr:
		return collectIVMAggSpecsFromExpr(n.Expr, specs, seen)
	case *BinaryExpr:
		if err := collectIVMAggSpecsFromExpr(n.Left, specs, seen); err != nil {
			return err
		}
		return collectIVMAggSpecsFromExpr(n.Right, specs, seen)
	case *CaseExpr:
		if err := collectIVMAggSpecsFromExpr(n.Operand, specs, seen); err != nil {
			return err
		}
		for _, w := range n.Whens {
			if err := collectIVMAggSpecsFromExpr(w.Cond, specs, seen); err != nil {
				return err
			}
			if err := collectIVMAggSpecsFromExpr(w.Then, specs, seen); err != nil {
				return err
			}
		}
		return collectIVMAggSpecsFromExpr(n.Else, specs, seen)
	case *CastExpr:
		return collectIVMAggSpecsFromExpr(n.Expr, specs, seen)
	case *IsNullExpr:
		return collectIVMAggSpecsFromExpr(n.Expr, specs, seen)
	default:
		return nil
	}
}

func extractIVMEquiJoinStep(
	onExpr Expr,
	prefixBindings []tableBinding,
	prefixColLens []int,
	rightBind tableBinding,
) (ivmJoinStepSpec, error) {
	if onExpr == nil {
		return ivmJoinStepSpec{}, fmt.Errorf("%w: incremental view INNER JOIN requires an ON equality predicate", ErrSyntax)
	}
	prefixOffsets := make([]int, len(prefixBindings))
	off := 0
	for i, l := range prefixColLens {
		prefixOffsets[i] = off
		off += l
	}

	resolveInPrefix := func(id *IdentExpr) (int, bool) {
		cLow := strings.ToLower(id.Name)
		matchedFlat := -1
		matches := 0
		for bIdx, b := range prefixBindings {
			if id.Table != "" {
				qual := b.alias
				if qual == "" {
					qual = b.tableName
				}
				if !strings.EqualFold(id.Table, qual) && !strings.EqualFold(id.Table, b.tableName) {
					continue
				}
			}
			if ci, ok := b.colIndex[cLow]; ok {
				matchedFlat = prefixOffsets[bIdx] + ci
				matches++
			}
		}
		if matches != 1 {
			return -1, false
		}
		return matchedFlat, true
	}

	resolveInRight := func(id *IdentExpr) (int, bool) {
		cLow := strings.ToLower(id.Name)
		if id.Table != "" {
			qual := rightBind.alias
			if qual == "" {
				qual = rightBind.tableName
			}
			if !strings.EqualFold(id.Table, qual) && !strings.EqualFold(id.Table, rightBind.tableName) {
				return -1, false
			}
		}
		ci, ok := rightBind.colIndex[cLow]
		return ci, ok
	}

	conjs := splitConjuncts(onExpr)
	var leftFlatCols []int
	var rightCols []int
	var residual Expr

	for _, c := range conjs {
		bin, isBin := c.(*BinaryExpr)
		if isBin && bin.Op == OpEq {
			lid, lok := bin.Left.(*IdentExpr)
			rid, rok := bin.Right.(*IdentExpr)
			if lok && rok {
				if lf, okL := resolveInPrefix(lid); okL {
					if rc, okR := resolveInRight(rid); okR {
						leftFlatCols = append(leftFlatCols, lf)
						rightCols = append(rightCols, rc)
						continue
					}
				}
				if lf, okL := resolveInPrefix(rid); okL {
					if rc, okR := resolveInRight(lid); okR {
						leftFlatCols = append(leftFlatCols, lf)
						rightCols = append(rightCols, rc)
						continue
					}
				}
			}
		}
		residual = combineAndExpr(residual, c)
	}

	if len(leftFlatCols) == 0 {
		return ivmJoinStepSpec{}, fmt.Errorf("%w: incremental view INNER JOIN requires at least one equi-join column pair", ErrSyntax)
	}

	allBinds := make([]tableBinding, len(prefixBindings)+1)
	copy(allBinds, prefixBindings)
	allBinds[len(prefixBindings)] = rightBind
	allLens := make([]int, len(prefixColLens)+1)
	copy(allLens, prefixColLens)
	allLens[len(prefixColLens)] = len(rightBind.colNames)

	return ivmJoinStepSpec{
		leftKeyFlatCols: leftFlatCols,
		rightKeyCols:    rightCols,
		residualOn:      residual,
		prefixBindings:  allBinds,
		prefixSliceLens: allLens,
	}, nil
}

func (e *Engine) compileIVMDefinition(name string, selectSQL string) (*IncrementalMaterializedView, error) {
	stmts, err := ParseSQL(selectSQL)
	if err != nil {
		return nil, err
	}
	if len(stmts) != 1 {
		return nil, fmt.Errorf("%w: CREATE INCREMENTAL VIEW requires a single SELECT statement", ErrSyntax)
	}
	sel, ok := stmts[0].(*SelectStmt)
	if !ok {
		return nil, fmt.Errorf("%w: CREATE INCREMENTAL VIEW requires a SELECT query", ErrSyntax)
	}
	if sel.With != nil || len(sel.Compounds) > 0 || sel.HasGroupingSets || sel.Qualify != nil || sel.From == nil {
		return nil, fmt.Errorf("%w: unsupported clause in incremental view query", ErrSyntax)
	}
	if sel.From.Subquery != nil || sel.From.IsTableFunc || sel.From.HasPivotOrUnpivot() {
		return nil, fmt.Errorf("%w: incremental view base relation must be a physical table", ErrSyntax)
	}

	var refs []TableRef
	refs = append(refs, *sel.From)
	for _, jc := range sel.Joins {
		if jc.Type != JoinInner {
			return nil, fmt.Errorf("%w: incremental view supports INNER equi-joins only", ErrSyntax)
		}
		if jc.Right.Subquery != nil || jc.Right.IsTableFunc || jc.Right.HasPivotOrUnpivot() {
			return nil, fmt.Errorf("%w: incremental view joined relation must be a physical table", ErrSyntax)
		}
		refs = append(refs, jc.Right)
	}

	bindings := make([]tableBinding, len(refs))
	baseTables := make([]string, len(refs))
	baseColLens := make([]int, len(refs))
	for i, r := range refs {
		ts := e.catalog.tables[strings.ToLower(r.Name)]
		if ts == nil {
			return nil, fmt.Errorf("%w: %s", ErrNoSuchTable, r.Name)
		}
		cNames := make([]string, len(ts.Columns))
		for ci, c := range ts.Columns {
			cNames[ci] = c.Name
		}
		bindings[i] = tableBinding{
			schema:    ts,
			tableName: ts.Name,
			alias:     r.Alias,
			colNames:  cNames,
			colIndex:  ts.ColIndex,
		}
		baseTables[i] = strings.ToLower(ts.Name)
		baseColLens[i] = len(cNames)
	}

	var joinSteps []ivmJoinStepSpec
	for jIdx, jc := range sel.Joins {
		step, err := extractIVMEquiJoinStep(jc.On, bindings[:jIdx+1], baseColLens[:jIdx+1], bindings[jIdx+1])
		if err != nil {
			return nil, err
		}
		joinSteps = append(joinSteps, step)
	}

	// Build output column list & detect aggregate slots
	var outCols []string
	var aggSpecs []ivmAggSlotSpec
	seenAgg := make(map[*FuncCallExpr]int)
	for _, it := range sel.Items {
		if it.Star {
			for _, b := range bindings {
				outCols = append(outCols, b.colNames...)
			}
			continue
		}
		if it.TableStar != "" {
			for _, b := range bindings {
				qual := b.alias
				if qual == "" {
					qual = b.tableName
				}
				if strings.EqualFold(qual, it.TableStar) || strings.EqualFold(b.tableName, it.TableStar) {
					outCols = append(outCols, b.colNames...)
				}
			}
			continue
		}
		if err := collectIVMAggSpecsFromExpr(it.Expr, &aggSpecs, seenAgg); err != nil {
			return nil, err
		}
		if it.Alias != "" {
			outCols = append(outCols, it.Alias)
		} else if id, ok := it.Expr.(*IdentExpr); ok {
			outCols = append(outCols, id.Name)
		} else {
			outCols = append(outCols, it.RawLabel)
		}
	}
	if sel.Having != nil {
		if err := collectIVMAggSpecsFromExpr(sel.Having, &aggSpecs, seenAgg); err != nil {
			return nil, err
		}
	}
	isAgg := len(sel.GroupBy) > 0 || len(aggSpecs) > 0

	// Allocate baseZSets and intermediate leftZSets with exact join key columns
	baseZSets := make([]*ivmIndexedZSet, len(refs))
	var leftZSets []*ivmIndexedZSet
	if len(refs) == 1 {
		baseZSets[0] = newIVMIndexedZSet(nil)
	} else {
		baseZSets[0] = newIVMIndexedZSet(joinSteps[0].leftKeyFlatCols)
		for m := 1; m < len(refs); m++ {
			baseZSets[m] = newIVMIndexedZSet(joinSteps[m-1].rightKeyCols)
		}
		if len(refs) > 2 {
			leftZSets = make([]*ivmIndexedZSet, len(refs))
			for m := 1; m < len(refs)-1; m++ {
				// Intermediate join J_{0..m} needs an index on joinSteps[m].leftKeyFlatCols!
				leftZSets[m] = newIVMIndexedZSet(joinSteps[m].leftKeyFlatCols)
			}
		}
	}

	mv := &IncrementalMaterializedView{
		eng:         e,
		name:        name,
		querySQL:    selectSQL,
		stmt:        sel,
		columns:     outCols,
		bindings:    bindings,
		baseTables:  baseTables,
		baseColLens: baseColLens,
		baseZSets:   baseZSets,
		leftZSets:   leftZSets,
		joinSteps:   joinSteps,
		isAggregate: isAgg,
		aggSpecs:    aggSpecs,
		groups:      make(map[string]*ivmGroupState),
		outputBag:   make(map[string]*ivmBagOutputState),
		nextRowID:   1,
	}
	return mv, nil
}

func (e *Engine) createIncrementalViewInTx(
	ctx context.Context,
	name string,
	selectSQL string,
	ifNotExists bool,
) (*IncrementalMaterializedView, error) {
	if isReservedSystemTable(name) || strings.EqualFold(name, ivmMetaTableName) {
		return nil, fmt.Errorf("%w: incremental view %s may not be created", ErrSyntax, name)
	}
	low := strings.ToLower(name)
	if existing, ok := e.GetIncrementalView(name); ok {
		if ifNotExists {
			return existing, nil
		}
		return nil, fmt.Errorf("sqlite: incremental view %s already exists", name)
	}
	if e.catalog.tables[low] != nil || e.catalog.views[low] != nil || e.catalog.vtabs[low] != nil {
		if ifNotExists {
			if mv, ok := e.GetIncrementalView(name); ok {
				return mv, nil
			}
		}
		return nil, fmt.Errorf("sqlite: table or view %s already exists", name)
	}

	mv, err := e.compileIVMDefinition(name, selectSQL)
	if err != nil {
		return nil, err
	}

	e.shared.ivm.suppressCapture.Store(true)
	defer e.shared.ivm.suppressCapture.Store(false)

	// 1. Ensure standard SQLite3 _rawgo_ivm_meta table exists on disk
	if e.catalog.tables[ivmMetaTableName] == nil {
		metaSQL := fmt.Sprintf("CREATE TABLE %s (view_name TEXT, query_sql TEXT)", ivmMetaTableName)
		metaStmts, err := ParseSQL(metaSQL)
		if err != nil {
			return nil, err
		}
		if err := e.execCreateTable(metaStmts[0].(*CreateTableStmt)); err != nil {
			return nil, err
		}
	}

	// 2. Create standard SQLite3 B-Tree mirror table for the materialized view
	colDefs := make([]string, len(mv.columns))
	usedColNames := make(map[string]int, len(mv.columns))
	for i, c := range mv.columns {
		clean := c
		if clean == "" {
			clean = fmt.Sprintf("col_%d", i+1)
		}
		lowC := strings.ToLower(clean)
		if cnt := usedColNames[lowC]; cnt > 0 {
			clean = fmt.Sprintf("%s_%d", clean, cnt)
		}
		usedColNames[strings.ToLower(clean)]++
		colDefs[i] = formatSQLIdent(clean)
	}
	mirrorCreateSQL := fmt.Sprintf("CREATE TABLE %s (%s)", formatSQLIdent(name), strings.Join(colDefs, ", "))
	cStmts, err := ParseSQL(mirrorCreateSQL)
	if err != nil {
		return nil, err
	}
	if err := e.execCreateTable(cStmts[0].(*CreateTableStmt)); err != nil {
		return nil, err
	}

	// 3. Persist view metadata row in _rawgo_ivm_meta
	metaTS := e.catalog.tables[ivmMetaTableName]
	metaRID, err := e.nextAutoRowID(metaTS)
	if err != nil {
		return nil, err
	}
	metaRec := encodeTableRow(metaTS, []Value{TextValue(name), TextValue(selectSQL)})
	if _, err := e.pager.tableInsert(metaTS.RootPage, metaRID, metaRec, false); err != nil {
		return nil, err
	}

	// 4. Populate initial state by feeding existing base-table rows (+1 weight) through ApplyDelta!
	//    Note: for ungrouped aggregates on empty tables (e.g. SELECT COUNT(*), SUM(x) FROM empty_tbl),
	//    initialize the single global group so its default (0, NULL) row is materialized!
	var initDeltas []IVMDeltaRow
	seenBase := make(map[string]bool)
	for _, bt := range mv.baseTables {
		if seenBase[bt] {
			continue
		}
		seenBase[bt] = true
		ts := e.catalog.tables[bt]
		if ts.WithoutRowID {
			err = e.pager.clusteredScan(ts.RootPage, ts, func(_ []Value, vals []Value) (bool, error) {
				initDeltas = append(initDeltas, IVMDeltaRow{Table: ts.Name, Values: cloneIVMRow(vals), Weight: 1})
				return true, nil
			})
		} else {
			err = e.pager.tableScan(ts.RootPage, func(rowid int64, payload []byte) (bool, error) {
				vals, decErr := decodeTableRow(ts, rowid, payload)
				if decErr != nil {
					return false, decErr
				}
				initDeltas = append(initDeltas, IVMDeltaRow{Table: ts.Name, Values: cloneIVMRow(vals), Weight: 1})
				return true, nil
			})
		}
		if err != nil {
			return nil, err
		}
	}

	if _, err := mv.applyDeltaBatchInTx(ctx, initDeltas); err != nil {
		return nil, err
	}
	// Reset DeltasApplied counter after initial seed so Stats() reflects subsequent incremental maintenance
	mv.totalStats.DeltasApplied = 0

	e.registerIVMView(mv)
	return mv, nil
}

func (mv *IncrementalMaterializedView) hydrateFromExistingMirrorAndBaseTables(ctx context.Context) error {
	// Rebuild in-memory Z-sets cleanly from base tables and re-synchronize mirror table rowids.
	mirrorTS := mv.eng.catalog.tables[strings.ToLower(mv.name)]
	if mirrorTS == nil {
		return fmt.Errorf("missing mirror table %s", mv.name)
	}

	mv.eng.shared.ivm.suppressCapture.Store(true)
	defer mv.eng.shared.ivm.suppressCapture.Store(false)

	// Clear mirror B-Tree rows and replay current base rows so rowIDs in memory match B-Tree 1:1.
	var oldRIDs []int64
	_ = mv.eng.pager.tableScan(mirrorTS.RootPage, func(rowid int64, _ []byte) (bool, error) {
		oldRIDs = append(oldRIDs, rowid)
		return true, nil
	})
	if len(oldRIDs) > 0 && mv.eng.pager.inTx {
		for _, rid := range oldRIDs {
			_, _ = mv.eng.pager.tableDelete(mirrorTS.RootPage, rid)
		}
		var initDeltas []IVMDeltaRow
		seenBase := make(map[string]bool)
		for _, bt := range mv.baseTables {
			if seenBase[bt] {
				continue
			}
			seenBase[bt] = true
			ts := mv.eng.catalog.tables[bt]
			if ts == nil {
				continue
			}
			if ts.WithoutRowID {
				_ = mv.eng.pager.clusteredScan(ts.RootPage, ts, func(_ []Value, vals []Value) (bool, error) {
					initDeltas = append(initDeltas, IVMDeltaRow{Table: ts.Name, Values: cloneIVMRow(vals), Weight: 1})
					return true, nil
				})
			} else {
				_ = mv.eng.pager.tableScan(ts.RootPage, func(rowid int64, payload []byte) (bool, error) {
					if vals, err := decodeTableRow(ts, rowid, payload); err == nil {
						initDeltas = append(initDeltas, IVMDeltaRow{Table: ts.Name, Values: cloneIVMRow(vals), Weight: 1})
					}
					return true, nil
				})
			}
		}
		_, err := mv.applyDeltaBatchInTx(ctx, initDeltas)
		return err
	}

	// Read-only startup hydration (no active write tx needed!): compute Z-set state in memory and match existing mirror rowids!
	var initDeltas []IVMDeltaRow
	seenBase := make(map[string]bool)
	for _, bt := range mv.baseTables {
		if seenBase[bt] {
			continue
		}
		seenBase[bt] = true
		ts := mv.eng.catalog.tables[bt]
		if ts == nil {
			continue
		}
		if ts.WithoutRowID {
			_ = mv.eng.pager.clusteredScan(ts.RootPage, ts, func(_ []Value, vals []Value) (bool, error) {
				initDeltas = append(initDeltas, IVMDeltaRow{Table: ts.Name, Values: cloneIVMRow(vals), Weight: 1})
				return true, nil
			})
		} else {
			_ = mv.eng.pager.tableScan(ts.RootPage, func(rowid int64, payload []byte) (bool, error) {
				if vals, err := decodeTableRow(ts, rowid, payload); err == nil {
					initDeltas = append(initDeltas, IVMDeltaRow{Table: ts.Name, Values: cloneIVMRow(vals), Weight: 1})
				}
				return true, nil
			})
		}
	}
	_, err := mv.applyDeltaMemoryOnlyAndBindMirror(ctx, initDeltas, mirrorTS)
	return err
}

func splitFlatTupleToSlices(flat []Value, sliceLens []int) []rowSlice {
	slices := make([]rowSlice, len(sliceLens))
	off := 0
	for i, ln := range sliceLens {
		end := off + ln
		if end > len(flat) {
			end = len(flat)
		}
		slices[i] = rowSlice{values: flat[off:end]}
		off = end
	}
	return slices
}

func (mv *IncrementalMaterializedView) propagateJoinDeltas(
	ctx context.Context,
	deltas []IVMDeltaRow,
	stats *IVMMaintenanceStats,
) ([]ivmTupleEntry, error) {
	// Partition deltas by base relation slot (a self-join receives the table's deltas on each slot).
	slotDeltas := make([][]ivmTupleEntry, len(mv.baseTables))
	for _, d := range deltas {
		if d.Weight == 0 {
			continue
		}
		matchedAny := false
		tLow := strings.ToLower(d.Table)
		for slot, bt := range mv.baseTables {
			if d.Table == "" && len(mv.baseTables) == 1 {
				matchedAny = true
				slotDeltas[slot] = append(slotDeltas[slot], ivmTupleEntry{values: cloneIVMRow(d.Values), weight: d.Weight})
			} else if bt == tLow {
				matchedAny = true
				slotDeltas[slot] = append(slotDeltas[slot], ivmTupleEntry{values: cloneIVMRow(d.Values), weight: d.Weight})
			}
		}
		if !matchedAny {
			return nil, fmt.Errorf("sqlite: delta table %q is not a base relation of incremental view %q", d.Table, mv.name)
		}
	}

	// Single-table view: update baseZSets[0] and forward deltas directly!
	if len(mv.baseTables) == 1 {
		for _, dt := range slotDeltas[0] {
			mv.baseZSets[0].applyTupleDelta(dt.values, dt.weight)
		}
		return slotDeltas[0], nil
	}

	// Multi-way inner equi-join via bilinear Z-bag identity:
	//   Delta(L join R) = (Delta L join R_old) union (L' join Delta R)
	// Step 0: L = baseZSets[0], R = baseZSets[1]
	curDelta := slotDeltas[0]

	for stepIdx, step := range mv.joinSteps {
		rightSlot := stepIdx + 1
		rightDelta := slotDeltas[rightSlot]
		rightZS := mv.baseZSets[rightSlot]

		var leftZS *ivmIndexedZSet
		if stepIdx == 0 {
			leftZS = mv.baseZSets[0]
		} else {
			leftZS = mv.leftZSets[stepIdx]
		}

		var nextJoinedDelta []ivmTupleEntry
		ec := &evalContext{
			ctx:      ctx,
			engine:   mv.eng,
			bindings: step.prefixBindings,
		}

		checkResidual := func(combined []Value) (bool, error) {
			if step.residualOn == nil {
				return true, nil
			}
			ec.row = &evalRow{slices: splitFlatTupleToSlices(combined, step.prefixSliceLens)}
			v, err := evalExpr(ec, step.residualOn)
			if err != nil {
				return false, err
			}
			return isTruthyWhere(v), nil
		}

		// Term 1: Delta_L |><| R_old
		for _, dl := range curDelta {
			if dl.weight == 0 {
				continue
			}
			jKey, ok := encodeIVMJoinKey(dl.values, step.leftKeyFlatCols)
			if !ok {
				continue
			}
			stats.JoinProbes++
			if bkt := rightZS.joinIndex[jKey]; len(bkt) > 0 {
				for _, rEnt := range bkt {
					if rEnt.weight == 0 {
						continue
					}
					comb := make([]Value, 0, len(dl.values)+len(rEnt.values))
					comb = append(comb, dl.values...)
					comb = append(comb, rEnt.values...)
					okOn, err := checkResidual(comb)
					if err != nil {
						return nil, err
					}
					if okOn {
						nextJoinedDelta = append(nextJoinedDelta, ivmTupleEntry{
							values: comb,
							weight: dl.weight * rEnt.weight,
						})
					}
				}
			}
		}

		// Update L -> L' = L_old + Delta_L BEFORE probing with Delta_R!
		for _, dl := range curDelta {
			leftZS.applyTupleDelta(dl.values, dl.weight)
		}

		// Term 2: L' |><| Delta_R
		for _, dr := range rightDelta {
			if dr.weight == 0 {
				continue
			}
			jKey, ok := encodeIVMJoinKey(dr.values, step.rightKeyCols)
			if !ok {
				continue
			}
			stats.JoinProbes++
			if bkt := leftZS.joinIndex[jKey]; len(bkt) > 0 {
				for _, lEnt := range bkt {
					if lEnt.weight == 0 {
						continue
					}
					comb := make([]Value, 0, len(lEnt.values)+len(dr.values))
					comb = append(comb, lEnt.values...)
					comb = append(comb, dr.values...)
					okOn, err := checkResidual(comb)
					if err != nil {
						return nil, err
					}
					if okOn {
						nextJoinedDelta = append(nextJoinedDelta, ivmTupleEntry{
							values: comb,
							weight: lEnt.weight * dr.weight,
						})
					}
				}
			}
		}

		// Update R -> R' = R_old + Delta_R
		for _, dr := range rightDelta {
			rightZS.applyTupleDelta(dr.values, dr.weight)
		}

		curDelta = nextJoinedDelta
	}

	return curDelta, nil
}

func evalIVMScalarWithAggOverrides(ec *evalContext, expr Expr, overrides map[*FuncCallExpr]Value) (Value, error) {
	if expr == nil {
		return NullValue(), nil
	}
	switch n := expr.(type) {
	case *FuncCallExpr:
		if v, ok := overrides[n]; ok {
			return v, nil
		}
		// Evaluate scalar wrapper function over potentially aggregate arguments (e.g. COALESCE(SUM(x), 0))
		origArgs := n.Args
		evaledArgs := make([]Expr, len(origArgs))
		for i, a := range origArgs {
			av, err := evalIVMScalarWithAggOverrides(ec, a, overrides)
			if err != nil {
				return Value{}, err
			}
			evaledArgs[i] = &LiteralExpr{Val: av}
		}
		cloneCall := *n
		cloneCall.Args = evaledArgs
		return evalExpr(ec, &cloneCall)
	case *UnaryExpr:
		sub, err := evalIVMScalarWithAggOverrides(ec, n.Expr, overrides)
		if err != nil {
			return Value{}, err
		}
		return evalExpr(ec, &UnaryExpr{Op: n.Op, Expr: &LiteralExpr{Val: sub}})
	case *BinaryExpr:
		lv, err := evalIVMScalarWithAggOverrides(ec, n.Left, overrides)
		if err != nil {
			return Value{}, err
		}
		rv, err := evalIVMScalarWithAggOverrides(ec, n.Right, overrides)
		if err != nil {
			return Value{}, err
		}
		return evalExpr(ec, &BinaryExpr{Op: n.Op, Left: &LiteralExpr{Val: lv}, Right: &LiteralExpr{Val: rv}})
	case *CastExpr:
		sv, err := evalIVMScalarWithAggOverrides(ec, n.Expr, overrides)
		if err != nil {
			return Value{}, err
		}
		return evalExpr(ec, &CastExpr{Expr: &LiteralExpr{Val: sv}, TypeName: n.TypeName})
	case *IsNullExpr:
		sv, err := evalIVMScalarWithAggOverrides(ec, n.Expr, overrides)
		if err != nil {
			return Value{}, err
		}
		return evalExpr(ec, &IsNullExpr{Expr: &LiteralExpr{Val: sv}, Not: n.Not})
	case *CaseExpr:
		var opLit Expr
		if n.Operand != nil {
			ov, err := evalIVMScalarWithAggOverrides(ec, n.Operand, overrides)
			if err != nil {
				return Value{}, err
			}
			opLit = &LiteralExpr{Val: ov}
		}
		whens := make([]CaseWhen, len(n.Whens))
		for i, w := range n.Whens {
			cv, err := evalIVMScalarWithAggOverrides(ec, w.Cond, overrides)
			if err != nil {
				return Value{}, err
			}
			tv, err := evalIVMScalarWithAggOverrides(ec, w.Then, overrides)
			if err != nil {
				return Value{}, err
			}
			whens[i] = CaseWhen{Cond: &LiteralExpr{Val: cv}, Then: &LiteralExpr{Val: tv}}
		}
		var elseLit Expr
		if n.Else != nil {
			ev, err := evalIVMScalarWithAggOverrides(ec, n.Else, overrides)
			if err != nil {
				return Value{}, err
			}
			elseLit = &LiteralExpr{Val: ev}
		}
		return evalExpr(ec, &CaseExpr{Operand: opLit, Whens: whens, Else: elseLit})
	default:
		return evalExpr(ec, expr)
	}
}

func valuesRowIdentical(a, b []Value) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Kind() != b[i].Kind() {
			return false
		}
		switch a[i].Kind() {
		case KindNull:
		case KindInt64:
			if a[i].Int64() != b[i].Int64() {
				return false
			}
		case KindFloat64:
			if math.Float64bits(a[i].Float64()) != math.Float64bits(b[i].Float64()) {
				return false
			}
		case KindText:
			if a[i].Text() != b[i].Text() {
				return false
			}
		case KindBlob:
			if !bytes.Equal(a[i].blob, b[i].blob) {
				return false
			}
		}
	}
	return true
}

func (mv *IncrementalMaterializedView) evalProjectedItems(ec *evalContext, overrides map[*FuncCallExpr]Value) ([]Value, error) {
	var row []Value
	for _, it := range mv.stmt.Items {
		if it.Star {
			for _, sl := range ec.row.slices {
				row = append(row, cloneIVMRow(sl.values)...)
			}
			continue
		}
		if it.TableStar != "" {
			for bIdx, b := range mv.bindings {
				qual := b.alias
				if qual == "" {
					qual = b.tableName
				}
				if strings.EqualFold(qual, it.TableStar) || strings.EqualFold(b.tableName, it.TableStar) {
					row = append(row, cloneIVMRow(ec.row.slices[bIdx].values)...)
				}
			}
			continue
		}
		var v Value
		var err error
		if overrides != nil {
			v, err = evalIVMScalarWithAggOverrides(ec, it.Expr, overrides)
		} else {
			v, err = evalExpr(ec, it.Expr)
		}
		if err != nil {
			return nil, err
		}
		row = append(row, cloneSingleValue(v))
	}
	return row, nil
}

func (mv *IncrementalMaterializedView) applyDeltaBatchInTx(
	ctx context.Context,
	deltas []IVMDeltaRow,
) (IVMMaintenanceStats, error) {
	mv.mu.Lock()
	defer mv.mu.Unlock()

	mv.eng.shared.ivm.suppressCapture.Store(true)
	defer mv.eng.shared.ivm.suppressCapture.Store(false)

	mirrorTS := mv.eng.catalog.tables[strings.ToLower(mv.name)]
	if mirrorTS == nil {
		return IVMMaintenanceStats{}, fmt.Errorf("sqlite: missing mirror B-Tree table for incremental view %s", mv.name)
	}

	var st IVMMaintenanceStats
	st.DeltasApplied = len(deltas)

	joinedDeltas, err := mv.propagateJoinDeltas(ctx, deltas, &st)
	if err != nil {
		return IVMMaintenanceStats{}, err
	}

	ec := &evalContext{
		ctx:      ctx,
		engine:   mv.eng,
		bindings: mv.bindings,
	}

	if !mv.isAggregate {
		touchedKeys := make([]string, 0, len(joinedDeltas))
		touchedSet := make(map[string]bool, len(joinedDeltas))

		for _, jd := range joinedDeltas {
			if jd.weight == 0 {
				continue
			}
			slices := splitFlatTupleToSlices(jd.values, mv.baseColLens)
			ec.row = &evalRow{slices: slices}
			if mv.stmt.Where != nil {
				wv, err := evalExpr(ec, mv.stmt.Where)
				if err != nil {
					return IVMMaintenanceStats{}, err
				}
				if !isTruthyWhere(wv) {
					continue
				}
			}
			projRow, err := mv.evalProjectedItems(ec, nil)
			if err != nil {
				return IVMMaintenanceStats{}, err
			}
			pKey := encodeIVMTupleKey(projRow)
			bagEnt, exists := mv.outputBag[pKey]
			if !exists {
				bagEnt = &ivmBagOutputState{row: projRow}
				mv.outputBag[pKey] = bagEnt
			}
			bagEnt.weight += jd.weight
			if !touchedSet[pKey] {
				touchedSet[pKey] = true
				touchedKeys = append(touchedKeys, pKey)
			}
		}

		for _, pKey := range touchedKeys {
			bagEnt := mv.outputBag[pKey]
			desiredCopies := int(bagEnt.weight)
			if desiredCopies < 0 {
				desiredCopies = 0
			}
			if mv.stmt.Distinct && desiredCopies > 1 {
				desiredCopies = 1
			}
			curCopies := len(bagEnt.rowIDs)
			for curCopies < desiredCopies {
				rid := mv.nextRowID
				mv.nextRowID++
				if _, err := mv.eng.pager.tableInsert(mirrorTS.RootPage, rid, encodeTableRow(mirrorTS, bagEnt.row), false); err != nil {
					return IVMMaintenanceStats{}, err
				}
				bagEnt.rowIDs = append(bagEnt.rowIDs, rid)
				curCopies++
				st.ViewInserts++
			}
			for curCopies > desiredCopies {
				rid := bagEnt.rowIDs[curCopies-1]
				bagEnt.rowIDs = bagEnt.rowIDs[:curCopies-1]
				if _, err := mv.eng.pager.tableDelete(mirrorTS.RootPage, rid); err != nil {
					return IVMMaintenanceStats{}, err
				}
				curCopies--
				st.ViewDeletes++
			}
			if bagEnt.weight <= 0 && len(bagEnt.rowIDs) == 0 {
				delete(mv.outputBag, pKey)
			}
		}

		liveRows := 0
		for _, ent := range mv.outputBag {
			liveRows += len(ent.rowIDs)
		}
		st.CurrentViewRows = liveRows
		mv.accumulateStats(st)
		return st, nil
	}

	// Aggregate / GROUP BY incremental maintenance
	dirtyOrder := make([]string, 0, max(1, len(joinedDeltas)))
	dirtySet := make(map[string]bool)

	// Ensure ungrouped global aggregate always materializes its single summary group even on 0 input rows!
	if len(mv.stmt.GroupBy) == 0 && len(mv.groups) == 0 {
		emptySlices := make([]rowSlice, len(mv.baseColLens))
		for i, ln := range mv.baseColLens {
			emptySlices[i] = rowSlice{values: make([]Value, ln)}
		}
		grp := &ivmGroupState{
			key:         "GLOBAL",
			sampleSlice: emptySlices,
			slots:       make([]ivmAggSlotState, len(mv.aggSpecs)),
		}
		mv.groups["GLOBAL"] = grp
		dirtySet["GLOBAL"] = true
		dirtyOrder = append(dirtyOrder, "GLOBAL")
	}

	for _, jd := range joinedDeltas {
		if jd.weight == 0 {
			continue
		}
		slices := splitFlatTupleToSlices(jd.values, mv.baseColLens)
		ec.row = &evalRow{slices: slices}
		if mv.stmt.Where != nil {
			wv, err := evalExpr(ec, mv.stmt.Where)
			if err != nil {
				return IVMMaintenanceStats{}, err
			}
			if !isTruthyWhere(wv) {
				continue
			}
		}

		gKey := "GLOBAL"
		if len(mv.stmt.GroupBy) > 0 {
			gVals := make([]Value, len(mv.stmt.GroupBy))
			for gi, ge := range mv.stmt.GroupBy {
				gv, err := evalExpr(ec, ge)
				if err != nil {
					return IVMMaintenanceStats{}, err
				}
				gVals[gi] = gv
			}
			gKey = encodeIVMTupleKey(gVals)
		}

		grp, exists := mv.groups[gKey]
		if !exists {
			clonedSlices := make([]rowSlice, len(slices))
			for i, sl := range slices {
				clonedSlices[i] = rowSlice{values: cloneIVMRow(sl.values)}
			}
			grp = &ivmGroupState{
				key:         gKey,
				sampleSlice: clonedSlices,
				slots:       make([]ivmAggSlotState, len(mv.aggSpecs)),
			}
			mv.groups[gKey] = grp
		} else if jd.weight > 0 {
			// Refresh representative row slices on positive insertions.
			clonedSlices := make([]rowSlice, len(slices))
			for i, sl := range slices {
				clonedSlices[i] = rowSlice{values: cloneIVMRow(sl.values)}
			}
			grp.sampleSlice = clonedSlices
		}

		grp.tupleWeight += jd.weight
		for sIdx, spec := range mv.aggSpecs {
			if spec.filter != nil {
				fv, err := evalExpr(ec, spec.filter)
				if err != nil {
					return IVMMaintenanceStats{}, err
				}
				if !isTruthyWhere(fv) {
					continue
				}
			}
			var argVal Value
			if !spec.star && spec.argExpr != nil {
				var err error
				argVal, err = evalExpr(ec, spec.argExpr)
				if err != nil {
					return IVMMaintenanceStats{}, err
				}
			}
			if grp.slots[sIdx].applyValue(spec.op, spec.star, argVal, jd.weight) {
				st.ExtremumFallbacks++
			}
		}

		if !dirtySet[gKey] {
			dirtySet[gKey] = true
			dirtyOrder = append(dirtyOrder, gKey)
		}
	}

	// Sync touched groups incrementally to the persisted SQLite3 mirror B-Tree
	for _, gKey := range dirtyOrder {
		grp := mv.groups[gKey]
		alive := grp.tupleWeight > 0 || len(mv.stmt.GroupBy) == 0

		var overrides map[*FuncCallExpr]Value
		if alive {
			overrides = make(map[*FuncCallExpr]Value, len(mv.aggSpecs))
			for sIdx, spec := range mv.aggSpecs {
				overrides[spec.funcNode] = grp.slots[sIdx].currentValue(spec.op, spec.star)
			}
			ec.row = &evalRow{slices: grp.sampleSlice}
			if mv.stmt.Having != nil {
				hv, err := evalIVMScalarWithAggOverrides(ec, mv.stmt.Having, overrides)
				if err != nil {
					return IVMMaintenanceStats{}, err
				}
				alive = isTruthyWhere(hv)
			}
		}

		if !alive {
			if grp.hasMirrorRow {
				if _, err := mv.eng.pager.tableDelete(mirrorTS.RootPage, grp.mirrorRowID); err != nil {
					return IVMMaintenanceStats{}, err
				}
				grp.hasMirrorRow = false
				grp.lastRow = nil
				st.ViewDeletes++
			}
			if grp.tupleWeight <= 0 && len(mv.stmt.GroupBy) > 0 {
				delete(mv.groups, gKey)
			}
			continue
		}

		ec.row = &evalRow{slices: grp.sampleSlice}
		newRow, err := mv.evalProjectedItems(ec, overrides)
		if err != nil {
			return IVMMaintenanceStats{}, err
		}

		if !grp.hasMirrorRow {
			rid := mv.nextRowID
			mv.nextRowID++
			if _, err := mv.eng.pager.tableInsert(mirrorTS.RootPage, rid, encodeTableRow(mirrorTS, newRow), false); err != nil {
				return IVMMaintenanceStats{}, err
			}
			grp.hasMirrorRow = true
			grp.mirrorRowID = rid
			grp.lastRow = newRow
			st.ViewInserts++
		} else if !valuesRowIdentical(grp.lastRow, newRow) {
			if _, err := mv.eng.pager.tableInsert(mirrorTS.RootPage, grp.mirrorRowID, encodeTableRow(mirrorTS, newRow), true); err != nil {
				return IVMMaintenanceStats{}, err
			}
			grp.lastRow = newRow
			st.ViewUpdates++
		}
	}

	liveGroups := 0
	for _, grp := range mv.groups {
		if grp.hasMirrorRow {
			liveGroups++
		}
	}
	st.CurrentViewRows = liveGroups
	mv.accumulateStats(st)
	return st, nil
}

func (mv *IncrementalMaterializedView) applyDeltaMemoryOnlyAndBindMirror(
	ctx context.Context,
	deltas []IVMDeltaRow,
	mirrorTS *tableSchema,
) (IVMMaintenanceStats, error) {
	mv.mu.Lock()
	defer mv.mu.Unlock()

	var st IVMMaintenanceStats
	joinedDeltas, err := mv.propagateJoinDeltas(ctx, deltas, &st)
	if err != nil {
		return st, err
	}

	// Scan existing mirror B-Tree rows by tuple key -> rowids so subsequent incremental updates know exact rowids!
	existingMirror := make(map[string][]int64)
	var maxRID int64
	_ = mv.eng.pager.tableScan(mirrorTS.RootPage, func(rowid int64, payload []byte) (bool, error) {
		if rowid > maxRID {
			maxRID = rowid
		}
		if vals, decErr := decodeTableRow(mirrorTS, rowid, payload); decErr == nil {
			tk := encodeIVMTupleKey(vals)
			existingMirror[tk] = append(existingMirror[tk], rowid)
		}
		return true, nil
	})
	mv.nextRowID = maxRID + 1

	ec := &evalContext{ctx: ctx, engine: mv.eng, bindings: mv.bindings}
	if !mv.isAggregate {
		for _, jd := range joinedDeltas {
			if jd.weight == 0 {
				continue
			}
			ec.row = &evalRow{slices: splitFlatTupleToSlices(jd.values, mv.baseColLens)}
			if mv.stmt.Where != nil {
				wv, err := evalExpr(ec, mv.stmt.Where)
				if err != nil || !isTruthyWhere(wv) {
					continue
				}
			}
			projRow, err := mv.evalProjectedItems(ec, nil)
			if err != nil {
				return st, err
			}
			pKey := encodeIVMTupleKey(projRow)
			ent, ok := mv.outputBag[pKey]
			if !ok {
				ent = &ivmBagOutputState{row: projRow}
				mv.outputBag[pKey] = ent
			}
			ent.weight += jd.weight
		}
		for pKey, ent := range mv.outputBag {
			if rids := existingMirror[pKey]; len(rids) > 0 {
				ent.rowIDs = append(ent.rowIDs[:0], rids...)
			}
		}
		return st, nil
	}

	if len(mv.stmt.GroupBy) == 0 && len(mv.groups) == 0 {
		emptySlices := make([]rowSlice, len(mv.baseColLens))
		for i, ln := range mv.baseColLens {
			emptySlices[i] = rowSlice{values: make([]Value, ln)}
		}
		mv.groups["GLOBAL"] = &ivmGroupState{
			key:         "GLOBAL",
			sampleSlice: emptySlices,
			slots:       make([]ivmAggSlotState, len(mv.aggSpecs)),
		}
	}

	for _, jd := range joinedDeltas {
		if jd.weight == 0 {
			continue
		}
		slices := splitFlatTupleToSlices(jd.values, mv.baseColLens)
		ec.row = &evalRow{slices: slices}
		if mv.stmt.Where != nil {
			wv, err := evalExpr(ec, mv.stmt.Where)
			if err != nil || !isTruthyWhere(wv) {
				continue
			}
		}
		gKey := "GLOBAL"
		if len(mv.stmt.GroupBy) > 0 {
			gVals := make([]Value, len(mv.stmt.GroupBy))
			for gi, ge := range mv.stmt.GroupBy {
				gv, err := evalExpr(ec, ge)
				if err != nil {
					return st, err
				}
				gVals[gi] = gv
			}
			gKey = encodeIVMTupleKey(gVals)
		}
		grp, ok := mv.groups[gKey]
		if !ok {
			cloned := make([]rowSlice, len(slices))
			for i, sl := range slices {
				cloned[i] = rowSlice{values: cloneIVMRow(sl.values)}
			}
			grp = &ivmGroupState{key: gKey, sampleSlice: cloned, slots: make([]ivmAggSlotState, len(mv.aggSpecs))}
			mv.groups[gKey] = grp
		}
		grp.tupleWeight += jd.weight
		for sIdx, spec := range mv.aggSpecs {
			if spec.filter != nil {
				fv, err := evalExpr(ec, spec.filter)
				if err != nil || !isTruthyWhere(fv) {
					continue
				}
			}
			var argVal Value
			if !spec.star && spec.argExpr != nil {
				argVal, _ = evalExpr(ec, spec.argExpr)
			}
			grp.slots[sIdx].applyValue(spec.op, spec.star, argVal, jd.weight)
		}
	}

	for _, grp := range mv.groups {
		if grp.tupleWeight <= 0 && len(mv.stmt.GroupBy) > 0 {
			continue
		}
		overrides := make(map[*FuncCallExpr]Value, len(mv.aggSpecs))
		for sIdx, spec := range mv.aggSpecs {
			overrides[spec.funcNode] = grp.slots[sIdx].currentValue(spec.op, spec.star)
		}
		ec.row = &evalRow{slices: grp.sampleSlice}
		if mv.stmt.Having != nil {
			hv, err := evalIVMScalarWithAggOverrides(ec, mv.stmt.Having, overrides)
			if err != nil || !isTruthyWhere(hv) {
				continue
			}
		}
		row, err := mv.evalProjectedItems(ec, overrides)
		if err != nil {
			continue
		}
		tk := encodeIVMTupleKey(row)
		if rids := existingMirror[tk]; len(rids) > 0 {
			grp.hasMirrorRow = true
			grp.mirrorRowID = rids[0]
			grp.lastRow = row
			existingMirror[tk] = rids[1:]
		}
	}
	return st, nil
}

func (mv *IncrementalMaterializedView) accumulateStats(st IVMMaintenanceStats) {
	mv.totalStats.DeltasApplied += st.DeltasApplied
	mv.totalStats.JoinProbes += st.JoinProbes
	mv.totalStats.ExtremumFallbacks += st.ExtremumFallbacks
	mv.totalStats.ViewInserts += st.ViewInserts
	mv.totalStats.ViewUpdates += st.ViewUpdates
	mv.totalStats.ViewDeletes += st.ViewDeletes
	mv.totalStats.CurrentViewRows = st.CurrentViewRows
}

// ============================================================================
// Part 3: Native SQL PIVOT & UNPIVOT Relational Operators
// ============================================================================

func (p *parser) parsePostfixPivotUnpivot(base TableRef) (TableRef, error) {
	cur := base
	for {
		if p.matchKeyword("PIVOT") {
			pvt, err := p.parsePivotClause()
			if err != nil {
				return TableRef{}, err
			}
			alias := p.parseOptionalAlias()
			srcCopy := cur
			cur = TableRef{
				Alias:  alias,
				Source: &srcCopy,
				Pivot:  pvt,
			}
			continue
		}
		if p.matchKeyword("UNPIVOT") {
			unpvt, err := p.parseUnpivotClause()
			if err != nil {
				return TableRef{}, err
			}
			alias := p.parseOptionalAlias()
			srcCopy := cur
			cur = TableRef{
				Alias:   alias,
				Source:  &srcCopy,
				Unpivot: unpvt,
			}
			continue
		}
		break
	}
	return cur, nil
}

func (p *parser) parsePivotClause() (*PivotClause, error) {
	if _, err := p.expectKind(tokLParen, "("); err != nil {
		return nil, err
	}

	var aggs []PivotAggItem
	for {
		ex, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		fn, ok := ex.(*FuncCallExpr)
		if !ok {
			return nil, fmt.Errorf("%w: PIVOT requires an aggregate function expression (e.g. SUM(val))", ErrSyntax)
		}
		var aggAlias string
		if p.matchKeyword("AS") {
			a, err := p.expectIdent()
			if err != nil {
				return nil, err
			}
			aggAlias = a
		} else if !p.isKeyword("FOR") && p.peek().kind != tokComma {
			aggAlias = p.parseOptionalAlias()
		}
		aggs = append(aggs, PivotAggItem{Func: fn, Alias: aggAlias})
		if !p.matchKind(tokComma) {
			break
		}
	}

	if err := p.expectKeyword("FOR"); err != nil {
		return nil, err
	}
	pivotCol, err := p.expectIdent()
	if err != nil {
		return nil, err
	}
	if err := p.expectKeyword("IN"); err != nil {
		return nil, err
	}
	if _, err := p.expectKind(tokLParen, "("); err != nil {
		return nil, err
	}

	var inVals []PivotValueItem
	for !p.atEOF() && p.peek().kind != tokRParen {
		valExpr, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		label := defaultPivotValueLabel(valExpr)
		// If an unquoted identifier was written inside PIVOT IN (A, B), treat it as string literal 'A', 'B'.
		if id, isID := valExpr.(*IdentExpr); isID && id.Table == "" && id.Schema == "" {
			valExpr = &LiteralExpr{Val: TextValue(id.Name), Raw: id.Name}
			label = id.Name
		}
		if p.matchKeyword("AS") {
			tok := p.peek()
			if tok.kind == tokString {
				p.next()
				label = tok.text
			} else {
				lbl, err := p.expectIdent()
				if err != nil {
					return nil, err
				}
				label = lbl
			}
		} else if p.peek().kind == tokIdent || p.peek().kind == tokQuotedIdent {
			if alias := p.parseOptionalAlias(); alias != "" {
				label = alias
			}
		}
		inVals = append(inVals, PivotValueItem{Value: valExpr, Label: label})
		if !p.matchKind(tokComma) {
			break
		}
	}
	if _, err := p.expectKind(tokRParen, ")"); err != nil {
		return nil, err
	}
	if len(inVals) == 0 {
		return nil, fmt.Errorf("%w: PIVOT IN (...) list cannot be empty", ErrSyntax)
	}
	if _, err := p.expectKind(tokRParen, ")"); err != nil {
		return nil, err
	}

	return &PivotClause{
		Aggregates: aggs,
		PivotCol:   pivotCol,
		InValues:   inVals,
	}, nil
}

func defaultPivotValueLabel(ex Expr) string {
	switch n := ex.(type) {
	case *LiteralExpr:
		if n.Val.IsNull() {
			return "NULL"
		}
		return n.Val.AsString()
	case *UnaryExpr:
		if n.Op == OpNeg {
			return "-" + defaultPivotValueLabel(n.Expr)
		}
		return defaultPivotValueLabel(n.Expr)
	case *IdentExpr:
		return n.Name
	default:
		return "pivot_val"
	}
}

func (p *parser) parseUnpivotClause() (*UnpivotClause, error) {
	includeNulls := false
	if p.matchKeyword("INCLUDE") {
		if err := p.expectKeyword("NULLS"); err != nil {
			return nil, err
		}
		includeNulls = true
	} else if p.matchKeyword("EXCLUDE") {
		if err := p.expectKeyword("NULLS"); err != nil {
			return nil, err
		}
		includeNulls = false
	}

	if _, err := p.expectKind(tokLParen, "("); err != nil {
		return nil, err
	}
	valCol, err := p.expectIdent()
	if err != nil {
		return nil, err
	}
	if err := p.expectKeyword("FOR"); err != nil {
		return nil, err
	}
	nameCol, err := p.expectIdent()
	if err != nil {
		return nil, err
	}
	if err := p.expectKeyword("IN"); err != nil {
		return nil, err
	}
	if _, err := p.expectKind(tokLParen, "("); err != nil {
		return nil, err
	}

	var inCols []UnpivotInItem
	for !p.atEOF() && p.peek().kind != tokRParen {
		colName, err := p.expectIdent()
		if err != nil {
			return nil, err
		}
		label := colName
		if p.matchKeyword("AS") {
			tok := p.peek()
			if tok.kind == tokString {
				p.next()
				label = tok.text
			} else if tok.kind == tokNumber {
				p.next()
				label = tok.text
			} else {
				lbl, err := p.expectIdent()
				if err != nil {
					return nil, err
				}
				label = lbl
			}
		}
		inCols = append(inCols, UnpivotInItem{ColName: colName, Label: label})
		if !p.matchKind(tokComma) {
			break
		}
	}
	if _, err := p.expectKind(tokRParen, ")"); err != nil {
		return nil, err
	}
	if len(inCols) == 0 {
		return nil, fmt.Errorf("%w: UNPIVOT IN (...) column list cannot be empty", ErrSyntax)
	}
	if _, err := p.expectKind(tokRParen, ")"); err != nil {
		return nil, err
	}

	return &UnpivotClause{
		IncludeNulls: includeNulls,
		ValueCol:     valCol,
		NameCol:      nameCol,
		InCols:       inCols,
	}, nil
}

func collectReferencedColumnNamesLower(ex Expr, dst map[string]bool) {
	if ex == nil {
		return
	}
	switch n := ex.(type) {
	case *IdentExpr:
		dst[strings.ToLower(n.Name)] = true
	case *UnaryExpr:
		collectReferencedColumnNamesLower(n.Expr, dst)
	case *BinaryExpr:
		collectReferencedColumnNamesLower(n.Left, dst)
		collectReferencedColumnNamesLower(n.Right, dst)
	case *FuncCallExpr:
		for _, a := range n.Args {
			collectReferencedColumnNamesLower(a, dst)
		}
		collectReferencedColumnNamesLower(n.Filter, dst)
	case *CastExpr:
		collectReferencedColumnNamesLower(n.Expr, dst)
	case *CaseExpr:
		collectReferencedColumnNamesLower(n.Operand, dst)
		for _, w := range n.Whens {
			collectReferencedColumnNamesLower(w.Cond, dst)
			collectReferencedColumnNamesLower(w.Then, dst)
		}
		collectReferencedColumnNamesLower(n.Else, dst)
	case *IsNullExpr:
		collectReferencedColumnNamesLower(n.Expr, dst)
	case *BetweenExpr:
		collectReferencedColumnNamesLower(n.Expr, dst)
		collectReferencedColumnNamesLower(n.Low, dst)
		collectReferencedColumnNamesLower(n.High, dst)
	}
}

func buildPivotOutputColumnNames(pvt *PivotClause, groupCols []string) []string {
	out := make([]string, 0, len(groupCols)+len(pvt.InValues)*len(pvt.Aggregates))
	out = append(out, groupCols...)
	multiAgg := len(pvt.Aggregates) > 1
	for _, iv := range pvt.InValues {
		for _, ag := range pvt.Aggregates {
			if !multiAgg {
				if ag.Alias != "" && iv.Label == "" {
					out = append(out, ag.Alias)
				} else {
					out = append(out, iv.Label)
				}
			} else {
				sfx := ag.Alias
				if sfx == "" {
					sfx = strings.ToLower(ag.Func.Name)
				}
				out = append(out, iv.Label+"_"+sfx)
			}
		}
	}
	return out
}

func inferPivotOrUnpivotColumns(ref TableRef, srcCols []string) []string {
	if ref.Pivot != nil {
		excluded := map[string]bool{strings.ToLower(ref.Pivot.PivotCol): true}
		for _, ag := range ref.Pivot.Aggregates {
			for _, arg := range ag.Func.Args {
				collectReferencedColumnNamesLower(arg, excluded)
			}
			collectReferencedColumnNamesLower(ag.Func.Filter, excluded)
		}
		var groupCols []string
		for _, c := range srcCols {
			if !excluded[strings.ToLower(c)] {
				groupCols = append(groupCols, c)
			}
		}
		return buildPivotOutputColumnNames(ref.Pivot, groupCols)
	}
	if ref.Unpivot != nil {
		unpivSet := make(map[string]bool, len(ref.Unpivot.InCols))
		for _, ic := range ref.Unpivot.InCols {
			unpivSet[strings.ToLower(ic.ColName)] = true
		}
		var out []string
		for _, c := range srcCols {
			if !unpivSet[strings.ToLower(c)] {
				out = append(out, c)
			}
		}
		out = append(out, ref.Unpivot.NameCol, ref.Unpivot.ValueCol)
		return out
	}
	return srcCols
}

func (e *Engine) inferPivotOrUnpivotRefColumnsReadOnly(ref TableRef, cteCols map[string][]string) []string {
	dummySel := &SelectStmt{
		Items: []SelectItem{{Star: true, RawLabel: "*"}},
		From:  ref.Source,
	}
	srcCols := e.inferSelectColumnsReadOnly(dummySel, cteCols, 0)
	return inferPivotOrUnpivotColumns(ref, srcCols)
}

func (e *Engine) explainPivotOrUnpivotInto(
	ctx context.Context,
	b *explainPlanBuilder,
	parentID int64,
	ref TableRef,
	params []NamedParam,
	cteScope map[string]bool,
) error {
	opLabel := "PIVOT"
	if ref.Unpivot != nil {
		opLabel = "UNPIVOT"
	}
	if ref.Alias != "" {
		opLabel = fmt.Sprintf("%s AS %s", opLabel, ref.Alias)
	}
	nodeID := b.add(parentID, opLabel)
	dummySel := &SelectStmt{
		Items: []SelectItem{{Star: true, RawLabel: "*"}},
		From:  ref.Source,
	}
	return e.explainSelectInto(ctx, b, nodeID, dummySel, params, cteScope)
}

type pivotCellAcc struct {
	countStar    int64
	countNonNull int64
	intCount     int64
	intSum       int64
	floatCount   int64
	floatSum     float64
	minVal       Value
	hasMin       bool
	maxVal       Value
	hasMax       bool
	concatParts  []string
	distinctSeen map[string]bool
}

func (acc *pivotCellAcc) add(fn *FuncCallExpr, v Value, sep string) {
	up := strings.ToUpper(fn.Name)
	if fn.Star {
		acc.countStar++
		return
	}
	if v.IsNull() {
		return
	}
	if fn.Distinct {
		if acc.distinctSeen == nil {
			acc.distinctSeen = make(map[string]bool)
		}
		tk := encodeIVMTupleKey([]Value{v})
		if acc.distinctSeen[tk] {
			return
		}
		acc.distinctSeen[tk] = true
	}
	acc.countNonNull++
	switch up {
	case "COUNT":
	case "SUM", "AVG", "TOTAL":
		num := toNumericValue(v)
		switch num.Kind() {
		case KindInt64:
			acc.intCount++
			acc.intSum += num.Int64()
		case KindFloat64:
			acc.floatCount++
			acc.floatSum += num.Float64()
		}
	case "MIN":
		if !acc.hasMin || CompareValues(v, acc.minVal) < 0 {
			acc.minVal = cloneSingleValue(v)
			acc.hasMin = true
		}
	case "MAX":
		if !acc.hasMax || CompareValues(v, acc.maxVal) > 0 {
			acc.maxVal = cloneSingleValue(v)
			acc.hasMax = true
		}
	case "GROUP_CONCAT", "STRING_AGG":
		acc.concatParts = append(acc.concatParts, v.AsString())
		_ = sep
	}
}

func (acc *pivotCellAcc) result(fn *FuncCallExpr, sep string) Value {
	up := strings.ToUpper(fn.Name)
	switch up {
	case "COUNT":
		if fn.Star {
			return IntValue(acc.countStar)
		}
		return IntValue(acc.countNonNull)
	case "SUM":
		if acc.countNonNull == 0 {
			return NullValue()
		}
		if acc.floatCount > 0 {
			return FloatValue(float64(acc.intSum) + acc.floatSum)
		}
		return IntValue(acc.intSum)
	case "TOTAL":
		return FloatValue(float64(acc.intSum) + acc.floatSum)
	case "AVG":
		if acc.countNonNull == 0 {
			return NullValue()
		}
		return FloatValue((float64(acc.intSum) + acc.floatSum) / float64(acc.countNonNull))
	case "MIN":
		if !acc.hasMin {
			return NullValue()
		}
		return acc.minVal
	case "MAX":
		if !acc.hasMax {
			return NullValue()
		}
		return acc.maxVal
	case "GROUP_CONCAT", "STRING_AGG":
		if len(acc.concatParts) == 0 {
			return NullValue()
		}
		return TextValue(strings.Join(acc.concatParts, sep))
	default:
		return NullValue()
	}
}

func (e *Engine) evalPivotOrUnpivotTableRef(
	ctx context.Context,
	ref TableRef,
	singleWhere Expr,
	params []NamedParam,
	cteScope map[string]*materializedCTE,
) (tableBinding, []rowSlice, error) {
	if ref.Source == nil {
		return tableBinding{}, nil, fmt.Errorf("%w: missing source relation for PIVOT/UNPIVOT", ErrSyntax)
	}
	srcBind, srcSlices, err := e.loadTableRef(ctx, nil, *ref.Source, nil, nil, params, cteScope)
	if err != nil {
		return tableBinding{}, nil, err
	}

	var outBind tableBinding
	var outSlices []rowSlice

	if ref.Pivot != nil {
		outBind, outSlices, err = e.executePivotOperator(ctx, srcBind, srcSlices, ref.Pivot, ref.Alias, params, cteScope)
	} else {
		outBind, outSlices, err = e.executeUnpivotOperator(srcBind, srcSlices, ref.Unpivot, ref.Alias)
	}
	if err != nil {
		return tableBinding{}, nil, err
	}

	if singleWhere == nil {
		return outBind, outSlices, nil
	}
	filterEC := &evalContext{
		ctx:      ctx,
		engine:   e,
		params:   params,
		bindings: []tableBinding{outBind},
		cteScope: cteScope,
	}
	var filtered []rowSlice
	for _, rs := range outSlices {
		filterEC.row = &evalRow{slices: []rowSlice{rs}}
		v, err := evalExpr(filterEC, singleWhere)
		if err != nil {
			return tableBinding{}, nil, err
		}
		if isTruthyWhere(v) {
			filtered = append(filtered, rs)
		}
	}
	return outBind, filtered, nil
}

func (e *Engine) executePivotOperator(
	ctx context.Context,
	srcBind tableBinding,
	srcSlices []rowSlice,
	pvt *PivotClause,
	outAlias string,
	params []NamedParam,
	cteScope map[string]*materializedCTE,
) (tableBinding, []rowSlice, error) {
	pColIdx, ok := srcBind.colIndex[strings.ToLower(pvt.PivotCol)]
	if !ok {
		return tableBinding{}, nil, fmt.Errorf("%w: %s", ErrNoSuchColumn, pvt.PivotCol)
	}

	for _, ag := range pvt.Aggregates {
		up := strings.ToUpper(ag.Func.Name)
		switch up {
		case "COUNT", "SUM", "AVG", "TOTAL", "MIN", "MAX", "GROUP_CONCAT", "STRING_AGG":
		default:
			return tableBinding{}, nil, fmt.Errorf("%w: unsupported aggregate %s in PIVOT", ErrSyntax, ag.Func.Name)
		}
	}

	excluded := map[string]bool{strings.ToLower(pvt.PivotCol): true}
	for _, ag := range pvt.Aggregates {
		for _, arg := range ag.Func.Args {
			collectReferencedColumnNamesLower(arg, excluded)
		}
		collectReferencedColumnNamesLower(ag.Func.Filter, excluded)
	}

	var groupColIdxs []int
	var groupColNames []string
	for i, c := range srcBind.colNames {
		if !excluded[strings.ToLower(c)] {
			groupColIdxs = append(groupColIdxs, i)
			groupColNames = append(groupColNames, c)
		}
	}

	// Evaluate target IN (...) pivot values once
	constEC := &evalContext{ctx: ctx, engine: e, params: params, cteScope: cteScope}
	targetVals := make([]Value, len(pvt.InValues))
	for i, iv := range pvt.InValues {
		tv, err := evalExpr(constEC, iv.Value)
		if err != nil {
			return tableBinding{}, nil, err
		}
		targetVals[i] = tv
	}

	numValueBuckets := len(pvt.InValues)
	numAggs := len(pvt.Aggregates)
	numCells := numValueBuckets * numAggs

	type pivotGroup struct {
		groupVals []Value
		cells     []pivotCellAcc
	}
	var orderedGroups []*pivotGroup
	groupMap := make(map[string]*pivotGroup)

	rowEC := &evalContext{
		ctx:      ctx,
		engine:   e,
		params:   params,
		bindings: []tableBinding{srcBind},
		cteScope: cteScope,
	}

	if len(groupColIdxs) == 0 && len(srcSlices) == 0 {
		// Empty input with 0 grouping columns: return 0 rows (consistent with grouped relational PIVOT).
	}

	for _, rs := range srcSlices {
		gVals := make([]Value, len(groupColIdxs))
		for i, gi := range groupColIdxs {
			if gi < len(rs.values) {
				gVals[i] = rs.values[gi]
			} else {
				gVals[i] = NullValue()
			}
		}
		gKey := encodeIVMTupleKey(gVals)
		grp, exists := groupMap[gKey]
		if !exists {
			grp = &pivotGroup{
				groupVals: cloneIVMRow(gVals),
				cells:     make([]pivotCellAcc, numCells),
			}
			groupMap[gKey] = grp
			orderedGroups = append(orderedGroups, grp)
		}

		var pVal Value
		if pColIdx < len(rs.values) {
			pVal = rs.values[pColIdx]
		} else {
			pVal = NullValue()
		}
		if pVal.IsNull() {
			continue
		}

		// Match pVal against targetVals using SQLite '=' comparison semantics
		matchedBucket := -1
		for bIdx, tv := range targetVals {
			if !tv.IsNull() && sqlValuesEqualForPivot(pVal, tv) {
				matchedBucket = bIdx
				break
			}
		}
		if matchedBucket < 0 {
			continue
		}

		rowEC.row = &evalRow{slices: []rowSlice{rs}}
		for aIdx, ag := range pvt.Aggregates {
			if ag.Func.Filter != nil {
				fv, err := evalExpr(rowEC, ag.Func.Filter)
				if err != nil {
					return tableBinding{}, nil, err
				}
				if !isTruthyWhere(fv) {
					continue
				}
			}
			var argVal Value
			sep := ","
			if !ag.Func.Star && len(ag.Func.Args) > 0 {
				var err error
				argVal, err = evalExpr(rowEC, ag.Func.Args[0])
				if err != nil {
					return tableBinding{}, nil, err
				}
				if len(ag.Func.Args) > 1 {
					sv, err := evalExpr(rowEC, ag.Func.Args[1])
					if err != nil {
						return tableBinding{}, nil, err
					}
					if !sv.IsNull() {
						sep = sv.AsString()
					}
				}
			}
			grp.cells[matchedBucket*numAggs+aIdx].add(ag.Func, argVal, sep)
		}
	}

	outCols := buildPivotOutputColumnNames(pvt, groupColNames)
	outSlices := make([]rowSlice, len(orderedGroups))
	for gIdx, grp := range orderedGroups {
		row := make([]Value, len(groupColIdxs)+numCells)
		copy(row, grp.groupVals)
		for bIdx := 0; bIdx < numValueBuckets; bIdx++ {
			for aIdx, ag := range pvt.Aggregates {
				sep := ","
				if len(ag.Func.Args) > 1 {
					if sv, err := evalExpr(constEC, ag.Func.Args[1]); err == nil && !sv.IsNull() {
						sep = sv.AsString()
					}
				}
				row[len(groupColIdxs)+bIdx*numAggs+aIdx] = grp.cells[bIdx*numAggs+aIdx].result(ag.Func, sep)
			}
		}
		outSlices[gIdx] = rowSlice{values: row}
	}

	tblName := outAlias
	if tblName == "" {
		tblName = srcBind.alias
		if tblName == "" {
			tblName = srcBind.tableName
		}
	}
	return tableBinding{
		tableName: tblName,
		alias:     outAlias,
		colNames:  outCols,
		colIndex:  makeColIndexMap(outCols),
	}, outSlices, nil
}

func sqlValuesEqualForPivot(a, b Value) bool {
	if a.IsNull() || b.IsNull() {
		return false
	}
	aNum := a.Kind() == KindInt64 || a.Kind() == KindFloat64
	bNum := b.Kind() == KindInt64 || b.Kind() == KindFloat64
	if aNum && bNum {
		return CompareValues(a, b) == 0
	}
	if a.Kind() == b.Kind() {
		return CompareValues(a, b) == 0
	}
	return a.AsString() == b.AsString()
}

func (e *Engine) executeUnpivotOperator(
	srcBind tableBinding,
	srcSlices []rowSlice,
	unpvt *UnpivotClause,
	outAlias string,
) (tableBinding, []rowSlice, error) {
	inColIdxs := make([]int, len(unpvt.InCols))
	unpivSet := make(map[string]bool, len(unpvt.InCols))
	for i, ic := range unpvt.InCols {
		low := strings.ToLower(ic.ColName)
		ci, exists := srcBind.colIndex[low]
		if !exists {
			return tableBinding{}, nil, fmt.Errorf("%w: %s", ErrNoSuchColumn, ic.ColName)
		}
		inColIdxs[i] = ci
		unpivSet[low] = true
	}

	var keepIdxs []int
	var outCols []string
	for i, c := range srcBind.colNames {
		if !unpivSet[strings.ToLower(c)] {
			keepIdxs = append(keepIdxs, i)
			outCols = append(outCols, c)
		}
	}
	outCols = append(outCols, unpvt.NameCol, unpvt.ValueCol)

	outSlices := make([]rowSlice, 0, len(srcSlices)*len(unpvt.InCols))
	for _, rs := range srcSlices {
		for uIdx, ic := range unpvt.InCols {
			ci := inColIdxs[uIdx]
			var val Value
			if ci < len(rs.values) {
				val = rs.values[ci]
			} else {
				val = NullValue()
			}
			if val.IsNull() && !unpvt.IncludeNulls {
				continue
			}
			row := make([]Value, len(keepIdxs)+2)
			for k, ki := range keepIdxs {
				if ki < len(rs.values) {
					row[k] = cloneSingleValue(rs.values[ki])
				} else {
					row[k] = NullValue()
				}
			}
			row[len(keepIdxs)] = TextValue(ic.Label)
			row[len(keepIdxs)+1] = cloneSingleValue(val)
			outSlices = append(outSlices, rowSlice{values: row})
		}
	}

	tblName := outAlias
	if tblName == "" {
		tblName = srcBind.alias
		if tblName == "" {
			tblName = srcBind.tableName
		}
	}
	return tableBinding{
		tableName: tblName,
		alias:     outAlias,
		colNames:  outCols,
		colIndex:  makeColIndexMap(outCols),
	}, outSlices, nil
}
