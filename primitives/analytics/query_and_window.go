package analytics

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// AggFunc identifies a vectorized aggregation function.
type AggFunc string

const (
	AggCount         AggFunc = "count"
	AggCountDistinct AggFunc = "count_distinct"
	AggSum           AggFunc = "sum"
	AggAvg           AggFunc = "avg"
	AggMin           AggFunc = "min"
	AggMax           AggFunc = "max"
	AggVariance      AggFunc = "variance"
	AggStdDev        AggFunc = "stddev"
	AggMedian        AggFunc = "median"
	AggP50           AggFunc = "p50"
	AggP90           AggFunc = "p90"
	AggP95           AggFunc = "p95"
	AggP99           AggFunc = "p99"
	AggFirst         AggFunc = "first"
	AggLast          AggFunc = "last"
)

// WindowFunc identifies an analytical window function (`OVER (PARTITION BY ... ORDER BY ...)`).
type WindowFunc string

const (
	WinRowNumber      WindowFunc = "row_number"
	WinRank           WindowFunc = "rank"
	WinDenseRank      WindowFunc = "dense_rank"
	WinLag            WindowFunc = "lag"
	WinLead           WindowFunc = "lead"
	WinRunningSum     WindowFunc = "running_sum"
	WinCumulativeSum  WindowFunc = "cumulative_sum"
	WinRunningAvg     WindowFunc = "running_avg"
	WinMovingAvg      WindowFunc = "moving_avg"
	WinDelta          WindowFunc = "delta"
	WinPctChange      WindowFunc = "pct_change"
	WinPercentOfTotal WindowFunc = "pct_of_total"
)

// Filter specifies a column predicate (`Where` or post-aggregation `Having`).
type Filter struct {
	Column   string `json:"column"`
	Operator string `json:"operator,omitempty"` // "=", "!=", ">", ">=", "<", "<=", "in", "not_in", "between", "contains", "prefix", "is_null", "is_not_null"
	Value    any    `json:"value,omitempty"`
	Upper    any    `json:"upper,omitempty"` // Optional upper bound for "between"
}

// TimeBucketSpec configures time-series truncation and optional empty-bucket gap filling.
type TimeBucketSpec struct {
	Column           string `json:"column"`
	Interval         string `json:"interval"` // "second", "minute", "5m", "15m", "hour", "day", "week", "month", "quarter", "year"
	Alias            string `json:"alias,omitempty"`
	FillEmptyBuckets bool   `json:"fill_empty_buckets,omitempty"`
	StartTime        string `json:"start_time,omitempty"`
	EndTime          string `json:"end_time,omitempty"`
	FillValue        float64 `json:"fill_value,omitempty"`
}

func (tb TimeBucketSpec) resolvedAlias() string {
	if clean := strings.TrimSpace(tb.Alias); clean != "" {
		return clean
	}
	return "time_bucket"
}

// AggSpec specifies one aggregation column and function.
type AggSpec struct {
	Function AggFunc `json:"function"`
	Column   string  `json:"column,omitempty"`
	Alias    string  `json:"alias,omitempty"`
}

func (a AggSpec) resolvedAlias() string {
	if clean := strings.TrimSpace(a.Alias); clean != "" {
		return clean
	}
	fn := strings.ToLower(strings.TrimSpace(string(a.Function)))
	col := strings.TrimSpace(a.Column)
	if col == "" || col == "*" {
		return fn
	}
	return fn + "_" + col
}

// OrderSpec specifies a sort column and direction.
type OrderSpec struct {
	Column string `json:"column"`
	Desc   bool   `json:"desc,omitempty"`
}

// WindowSpec specifies an analytical window computation (`OVER (PARTITION BY ... ORDER BY ...)`).
type WindowSpec struct {
	Function    WindowFunc  `json:"function"`
	Column      string      `json:"column,omitempty"`
	Alias       string      `json:"alias"`
	PartitionBy []string    `json:"partition_by,omitempty"`
	OrderBy     []OrderSpec `json:"order_by,omitempty"`
	Offset      int         `json:"offset,omitempty"`     // For lag/lead (default 1)
	Default     any         `json:"default,omitempty"`    // Default value when lag/lead is out of bounds
	FrameSize   int         `json:"frame_size,omitempty"` // Sliding window size for moving_avg (default 3)
}

func (w WindowSpec) resolvedAlias() string {
	if clean := strings.TrimSpace(w.Alias); clean != "" {
		return clean
	}
	if strings.TrimSpace(w.Column) != "" {
		return string(w.Function) + "_" + strings.TrimSpace(w.Column)
	}
	return string(w.Function)
}

// QueryRequest defines a vectorized columnar analytics query or OLAP rollup request.
type QueryRequest struct {
	Table           string          `json:"table"`
	RollupName      string          `json:"rollup_name,omitempty"`
	TenantID        string          `json:"tenant_id,omitempty"`
	Select          []string        `json:"select,omitempty"`
	Where           []Filter        `json:"where,omitempty"`
	GroupBy         []string        `json:"group_by,omitempty"`
	Rollup          bool            `json:"rollup,omitempty"` // Compute hierarchical GROUP BY ROLLUP subtotals + grand total
	TimeBucket      *TimeBucketSpec `json:"time_bucket,omitempty"`
	Aggregates      []AggSpec       `json:"aggregates,omitempty"`
	Having          []Filter        `json:"having,omitempty"`
	Windows         []WindowSpec    `json:"windows,omitempty"`
	OrderBy         []OrderSpec     `json:"order_by,omitempty"`
	Limit           int             `json:"limit,omitempty"`
	Offset          int             `json:"offset,omitempty"`
	IncludePartials bool            `json:"include_partials,omitempty"`
}

// PartialMetricState carries mergeable per-metric accumulator state for distributed scatter-gather queries.
type PartialMetricState struct {
	Count     int64              `json:"count"`
	Sum       float64            `json:"sum"`
	SumSq     float64            `json:"sum_sq"`
	Min       float64            `json:"min"`
	Max       float64            `json:"max"`
	HasMinMax bool               `json:"has_min_max"`
	First     any                `json:"first,omitempty"`
	Last      any                `json:"last,omitempty"`
	HasFirst  bool               `json:"has_first,omitempty"`
	Distinct  map[string]int64   `json:"distinct,omitempty"`
	Samples   []float64          `json:"samples,omitempty"`
}

// PartialGroupState carries mergeable group dimensions and metric states across cluster shards.
type PartialGroupState struct {
	Key        string                        `json:"key"`
	Dimensions map[string]any                `json:"dimensions"`
	RollupLevel int                          `json:"rollup_level,omitempty"`
	RowCount   int64                         `json:"row_count"`
	Metrics    map[string]PartialMetricState `json:"metrics"`
}

// QueryResult is the output of a vectorized columnar query or materialized rollup lookup.
type QueryResult struct {
	Table              string              `json:"table"`
	RollupName         string              `json:"rollup_name,omitempty"`
	TenantID           string              `json:"tenant_id,omitempty"`
	Rows               []map[string]any    `json:"rows"`
	TotalGroups        int                 `json:"total_groups"`
	ScannedRows        int                 `json:"scanned_rows"`
	MatchedRows        int                 `json:"matched_rows"`
	PrunedSegments     int                 `json:"pruned_segments"`
	ElapsedMicros      int64               `json:"elapsed_micros"`
	FromRollup         bool                `json:"from_rollup,omitempty"`
	Federated          bool                `json:"federated,omitempty"`
	ParticipatingNodes []string            `json:"participating_nodes,omitempty"`
	PartialGroups      []PartialGroupState `json:"partial_groups,omitempty"`
}

// TruncateTimeBucket truncates unixNano (UTC) to the start of the requested interval bucket.
func TruncateTimeBucket(unixNano int64, interval string) (string, int64) {
	t := time.Unix(0, unixNano).UTC()
	norm := strings.ToLower(strings.TrimSpace(interval))
	var bt time.Time
	switch norm {
	case "second", "1s", "sec", "s":
		bt = t.Truncate(time.Second)
	case "minute", "1m", "min", "m":
		bt = t.Truncate(time.Minute)
	case "5m", "5min":
		bt = t.Truncate(5 * time.Minute)
	case "15m", "15min":
		bt = t.Truncate(15 * time.Minute)
	case "30m", "30min":
		bt = t.Truncate(30 * time.Minute)
	case "hour", "1h", "hr", "h":
		bt = t.Truncate(time.Hour)
	case "day", "1d", "d":
		bt = time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
	case "week", "1w", "w":
		weekday := int(t.Weekday())
		if weekday == 0 {
			weekday = 7
		}
		monday := t.AddDate(0, 0, -(weekday - 1))
		bt = time.Date(monday.Year(), monday.Month(), monday.Day(), 0, 0, 0, 0, time.UTC)
	case "month", "1mo", "mo":
		bt = time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, time.UTC)
	case "quarter", "1q", "q":
		qMonth := ((int(t.Month())-1)/3)*3 + 1
		bt = time.Date(t.Year(), time.Month(qMonth), 1, 0, 0, 0, 0, time.UTC)
	case "year", "1y", "yr", "y":
		bt = time.Date(t.Year(), 1, 1, 0, 0, 0, 0, time.UTC)
	default:
		if dur, err := time.ParseDuration(norm); err == nil && dur > 0 {
			bt = t.Truncate(dur)
		} else {
			bt = t.Truncate(time.Hour)
		}
	}
	return bt.Format(time.RFC3339), bt.UnixNano()
}

func stepTimeBucket(t time.Time, interval string) time.Time {
	norm := strings.ToLower(strings.TrimSpace(interval))
	switch norm {
	case "second", "1s", "sec", "s":
		return t.Add(time.Second)
	case "minute", "1m", "min", "m":
		return t.Add(time.Minute)
	case "5m", "5min":
		return t.Add(5 * time.Minute)
	case "15m", "15min":
		return t.Add(15 * time.Minute)
	case "30m", "30min":
		return t.Add(30 * time.Minute)
	case "hour", "1h", "hr", "h":
		return t.Add(time.Hour)
	case "day", "1d", "d":
		return t.AddDate(0, 0, 1)
	case "week", "1w", "w":
		return t.AddDate(0, 0, 7)
	case "month", "1mo", "mo":
		return t.AddDate(0, 1, 0)
	case "quarter", "1q", "q":
		return t.AddDate(0, 3, 0)
	case "year", "1y", "yr", "y":
		return t.AddDate(1, 0, 0)
	default:
		if dur, err := time.ParseDuration(norm); err == nil && dur > 0 {
			return t.Add(dur)
		}
		return t.Add(time.Hour)
	}
}

func normalizeOp(op string) string {
	clean := strings.ToLower(strings.TrimSpace(op))
	if clean == "" || clean == "eq" || clean == "==" {
		return "="
	}
	switch clean {
	case "neq", "<>":
		return "!="
	case "gt":
		return ">"
	case "gte":
		return ">="
	case "lt":
		return "<"
	case "lte":
		return "<="
	default:
		return clean
	}
}

func canPruneSegment(col *Column, segIdx int, f Filter) bool {
	if col == nil || segIdx >= len(col.Zones) {
		return false
	}
	zm := col.Zones[segIdx]
	op := normalizeOp(f.Operator)
	if op == "is_null" {
		return !zm.HasNulls
	}
	if !zm.HasValues {
		return op != "is_null" && op != "!="
	}
	switch col.Type {
	case TypeInt64, TypeTimestamp:
		var target int64
		var ok bool
		if col.Type == TypeTimestamp {
			target, ok = coerceToTimestampNano(f.Value)
		} else {
			target, ok = coerceToInt64(f.Value)
		}
		if !ok {
			return false
		}
		switch op {
		case "=":
			return target < zm.MinInt || target > zm.MaxInt
		case ">":
			return zm.MaxInt <= target
		case ">=":
			return zm.MaxInt < target
		case "<":
			return zm.MinInt >= target
		case "<=":
			return zm.MinInt > target
		case "between":
			var upper int64
			var uok bool
			if col.Type == TypeTimestamp {
				upper, uok = coerceToTimestampNano(f.Upper)
			} else {
				upper, uok = coerceToInt64(f.Upper)
			}
			if !uok {
				if slice, isSlice := f.Value.([]any); isSlice && len(slice) == 2 {
					if col.Type == TypeTimestamp {
						target, ok = coerceToTimestampNano(slice[0])
						upper, uok = coerceToTimestampNano(slice[1])
					} else {
						target, ok = coerceToInt64(slice[0])
						upper, uok = coerceToInt64(slice[1])
					}
				}
			}
			if ok && uok {
				return zm.MaxInt < target || zm.MinInt > upper
			}
		}
	case TypeFloat64:
		target, ok := coerceToFloat64(f.Value)
		if !ok {
			return false
		}
		switch op {
		case "=":
			return target < zm.MinFloat || target > zm.MaxFloat
		case ">":
			return zm.MaxFloat <= target
		case ">=":
			return zm.MaxFloat < target
		case "<":
			return zm.MinFloat >= target
		case "<=":
			return zm.MinFloat > target
		case "between":
			upper, uok := coerceToFloat64(f.Upper)
			if !uok {
				if slice, isSlice := f.Value.([]any); isSlice && len(slice) == 2 {
					target, ok = coerceToFloat64(slice[0])
					upper, uok = coerceToFloat64(slice[1])
				}
			}
			if ok && uok {
				return zm.MaxFloat < target || zm.MinFloat > upper
			}
		}
	}
	return false
}

func evalFilterOnColumnRow(col *Column, rowIdx int, f Filter) bool {
	op := normalizeOp(f.Operator)
	if col == nil {
		return op == "is_null" || op == "!="
	}
	isNull := col.IsNull(rowIdx)
	if op == "is_null" {
		return isNull
	}
	if op == "is_not_null" {
		return !isNull
	}
	if isNull {
		return false
	}

	switch col.Type {
	case TypeString:
		s := col.stringAt(rowIdx)
		switch op {
		case "=":
			if col.dictIndex != nil {
				wantCode, exists := col.dictIndex[coerceToString(f.Value)]
				if !exists {
					return false
				}
				return col.Codes[rowIdx] == wantCode
			}
			return s == coerceToString(f.Value)
		case "!=":
			return s != coerceToString(f.Value)
		case ">":
			return s > coerceToString(f.Value)
		case ">=":
			return s >= coerceToString(f.Value)
		case "<":
			return s < coerceToString(f.Value)
		case "<=":
			return s <= coerceToString(f.Value)
		case "contains":
			return strings.Contains(strings.ToLower(s), strings.ToLower(coerceToString(f.Value)))
		case "prefix":
			return strings.HasPrefix(strings.ToLower(s), strings.ToLower(coerceToString(f.Value)))
		case "in":
			return valueInSet(s, f.Value)
		case "not_in":
			return !valueInSet(s, f.Value)
		}
	case TypeInt64, TypeTimestamp:
		v := col.IntVals[rowIdx]
		var want int64
		var ok bool
		if col.Type == TypeTimestamp {
			want, ok = coerceToTimestampNano(f.Value)
		} else {
			want, ok = coerceToInt64(f.Value)
		}
		switch op {
		case "=":
			return ok && v == want
		case "!=":
			return !ok || v != want
		case ">":
			return ok && v > want
		case ">=":
			return ok && v >= want
		case "<":
			return ok && v < want
		case "<=":
			return ok && v <= want
		case "between":
			var upper int64
			var uok bool
			if col.Type == TypeTimestamp {
				upper, uok = coerceToTimestampNano(f.Upper)
			} else {
				upper, uok = coerceToInt64(f.Upper)
			}
			if !uok {
				if slice, isSlice := f.Value.([]any); isSlice && len(slice) == 2 {
					if col.Type == TypeTimestamp {
						want, ok = coerceToTimestampNano(slice[0])
						upper, uok = coerceToTimestampNano(slice[1])
					} else {
						want, ok = coerceToInt64(slice[0])
						upper, uok = coerceToInt64(slice[1])
					}
				}
			}
			return ok && uok && v >= want && v <= upper
		case "in":
			return valueInSet(strconv.FormatInt(v, 10), f.Value)
		case "not_in":
			return !valueInSet(strconv.FormatInt(v, 10), f.Value)
		}
	case TypeFloat64:
		v := col.FloatVals[rowIdx]
		want, ok := coerceToFloat64(f.Value)
		switch op {
		case "=":
			return ok && v == want
		case "!=":
			return !ok || v != want
		case ">":
			return ok && v > want
		case ">=":
			return ok && v >= want
		case "<":
			return ok && v < want
		case "<=":
			return ok && v <= want
		case "between":
			upper, uok := coerceToFloat64(f.Upper)
			if !uok {
				if slice, isSlice := f.Value.([]any); isSlice && len(slice) == 2 {
					want, ok = coerceToFloat64(slice[0])
					upper, uok = coerceToFloat64(slice[1])
				}
			}
			return ok && uok && v >= want && v <= upper
		}
	case TypeBool:
		v := col.BoolVals[rowIdx] != 0
		want, ok := coerceToBool(f.Value)
		if !ok {
			return false
		}
		if op == "=" {
			return v == want
		}
		if op == "!=" {
			return v != want
		}
	}
	return false
}

func evalFilterOnMapRow(row map[string]any, f Filter) bool {
	raw, exists := row[f.Column]
	op := normalizeOp(f.Operator)
	if op == "is_null" {
		return !exists || raw == nil
	}
	if op == "is_not_null" {
		return exists && raw != nil
	}
	if !exists || raw == nil {
		return false
	}
	fv, fOk := coerceToFloat64(raw)
	wv, wOk := coerceToFloat64(f.Value)
	if fOk && wOk {
		switch op {
		case "=":
			return fv == wv
		case "!=":
			return fv != wv
		case ">":
			return fv > wv
		case ">=":
			return fv >= wv
		case "<":
			return fv < wv
		case "<=":
			return fv <= wv
		case "between":
			uv, uOk := coerceToFloat64(f.Upper)
			return uOk && fv >= wv && fv <= uv
		}
	}
	sv := coerceToString(raw)
	sw := coerceToString(f.Value)
	switch op {
	case "=":
		return sv == sw
	case "!=":
		return sv != sw
	case ">":
		return sv > sw
	case ">=":
		return sv >= sw
	case "<":
		return sv < sw
	case "<=":
		return sv <= sw
	case "contains":
		return strings.Contains(strings.ToLower(sv), strings.ToLower(sw))
	case "prefix":
		return strings.HasPrefix(strings.ToLower(sv), strings.ToLower(sw))
	case "in":
		return valueInSet(sv, f.Value)
	case "not_in":
		return !valueInSet(sv, f.Value)
	}
	return false
}

func valueInSet(candidate string, setVal any) bool {
	switch tv := setVal.(type) {
	case []string:
		for _, item := range tv {
			if candidate == item {
				return true
			}
		}
	case []any:
		for _, item := range tv {
			if candidate == coerceToString(item) {
				return true
			}
		}
	case string:
		for _, part := range strings.Split(tv, ",") {
			if candidate == strings.TrimSpace(part) {
				return true
			}
		}
	}
	return false
}

// Query executes a vectorized analytical query (or materialized rollup lookup) against Engine e.
func (e *Engine) Query(req QueryRequest) (QueryResult, error) {
	start := time.Now()
	e.mu.RLock()
	if e.closed {
		e.mu.RUnlock()
		return QueryResult{}, ErrClosed
	}

	// Build effective WHERE filters including TenantID if specified.
	filters := make([]Filter, 0, len(req.Where)+1)
	if cleanTenant := strings.TrimSpace(req.TenantID); cleanTenant != "" {
		filters = append(filters, Filter{
			Column:   "tenant_id",
			Operator: "=",
			Value:    cleanTenant,
		})
	}
	filters = append(filters, req.Where...)

	// 1. Check if a MaterializedRollup was explicitly requested or matches the query shape.
	if strings.TrimSpace(req.RollupName) != "" {
		ru, ok := e.rollups[strings.TrimSpace(req.RollupName)]
		e.mu.RUnlock()
		if !ok {
			return QueryResult{}, ErrRollupNotFound
		}
		res, err := ru.QueryRollup(req, filters, start)
		if err == nil {
			e.queryCount.Add(1)
		}
		return res, err
	}

	tblName := strings.TrimSpace(req.Table)
	tbl, ok := e.tables[tblName]
	var candidateRollup *MaterializedRollup
	if !req.Rollup && !req.IncludePartials {
		for _, ru := range e.rollups {
			if ru.canSatisfyQuery(req, filters) {
				candidateRollup = ru
				break
			}
		}
	}
	e.mu.RUnlock()

	if candidateRollup != nil {
		res, err := candidateRollup.QueryRollup(req, filters, start)
		if err == nil {
			e.queryCount.Add(1)
			return res, nil
		}
	}

	if !ok || tbl == nil {
		return QueryResult{}, fmt.Errorf("%w: %s", ErrTableNotFound, tblName)
	}

	res, err := tbl.executeVectorizedQuery(req, filters, start)
	if err == nil {
		e.queryCount.Add(1)
	}
	return res, err
}

func (t *Table) executeVectorizedQuery(req QueryRequest, filters []Filter, start time.Time) (QueryResult, error) {
	t.mu.RLock()
	defer t.mu.RUnlock()

	totalSegments := (t.TotalCount + SegmentSize - 1) / SegmentSize
	prunedSegments := 0
	var matchedRows []int

	// 1. Vectorized segment zone-map pruning + row predicate evaluation
	for segIdx := 0; segIdx < totalSegments; segIdx++ {
		segPruned := false
		for _, f := range filters {
			if col := t.Columns[f.Column]; col != nil && canPruneSegment(col, segIdx, f) {
				segPruned = true
				break
			}
		}
		if segPruned {
			prunedSegments++
			continue
		}
		rowStart := segIdx * SegmentSize
		rowEnd := rowStart + SegmentSize
		if rowEnd > t.TotalCount {
			rowEnd = t.TotalCount
		}
		for r := rowStart; r < rowEnd; r++ {
			if t.isDeletedLocked(r) {
				continue
			}
			passed := true
			for _, f := range filters {
				if !evalFilterOnColumnRow(t.Columns[f.Column], r, f) {
					passed = false
					break
				}
			}
			if passed {
				matchedRows = append(matchedRows, r)
			}
		}
	}

	isGrouped := len(req.GroupBy) > 0 || req.TimeBucket != nil || len(req.Aggregates) > 0 || req.Rollup
	if !isGrouped {
		// Projection query (no GroupBy/Aggregates) + optional Window functions + OrderBy + Limit/Offset
		rows := make([]map[string]any, 0, len(matchedRows))
		projCols := req.Select
		if len(projCols) == 0 {
			projCols = t.ColumnOrder
		}
		for _, rIdx := range matchedRows {
			m := make(map[string]any, len(projCols))
			for _, cName := range projCols {
				if col := t.Columns[cName]; col != nil && !col.IsNull(rIdx) {
					m[cName] = col.valueAt(rIdx)
				}
			}
			rows = append(rows, m)
		}
		if len(req.Windows) > 0 {
			applyWindowFunctions(rows, req.Windows)
		}
		if len(req.OrderBy) > 0 {
			sortResultRows(rows, req.OrderBy)
		}
		total := len(rows)
		rows = paginateResultRows(rows, req.Offset, req.Limit)
		return QueryResult{
			Table:          t.Name,
			TenantID:       req.TenantID,
			Rows:           rows,
			TotalGroups:    total,
			ScannedRows:    t.ActiveCount,
			MatchedRows:    len(matchedRows),
			PrunedSegments: prunedSegments,
			ElapsedMicros:  time.Since(start).Microseconds(),
		}, nil
	}

	// 2. Vectorized Group-By / Time-Series Bucketing / Hierarchical ROLLUP
	aggs := req.Aggregates
	if len(aggs) == 0 {
		aggs = []AggSpec{{Function: AggCount, Alias: "count"}}
	}

	dimCols := make([]string, 0, len(req.GroupBy)+1)
	var tbAlias string
	var tbCol *Column
	if req.TimeBucket != nil && strings.TrimSpace(req.TimeBucket.Column) != "" {
		tbAlias = req.TimeBucket.resolvedAlias()
		tbCol = t.Columns[strings.TrimSpace(req.TimeBucket.Column)]
		dimCols = append(dimCols, tbAlias)
	}
	for _, g := range req.GroupBy {
		clean := strings.TrimSpace(g)
		if clean != "" {
			dimCols = append(dimCols, clean)
		}
	}

	groups := make(map[string]*PartialGroupState)
	var groupOrder []string

	accumulateIntoGroup := func(gKey string, dims map[string]any, rollupLevel int, rIdx int) {
		grp, exists := groups[gKey]
		if !exists {
			grp = &PartialGroupState{
				Key:         gKey,
				Dimensions:  dims,
				RollupLevel: rollupLevel,
				Metrics:     make(map[string]PartialMetricState, len(aggs)),
			}
			groups[gKey] = grp
			groupOrder = append(groupOrder, gKey)
		}
		grp.RowCount++
		for _, agg := range aggs {
			alias := agg.resolvedAlias()
			ms := grp.Metrics[alias]
			fn := AggFunc(strings.ToLower(strings.TrimSpace(string(agg.Function))))
			cName := strings.TrimSpace(agg.Column)
			if fn == AggCount && (cName == "" || cName == "*") {
				ms.Count++
				grp.Metrics[alias] = ms
				continue
			}
			col := t.Columns[cName]
			if col == nil || col.IsNull(rIdx) {
				grp.Metrics[alias] = ms
				continue
			}
			ms.Count++
			switch fn {
			case AggCountDistinct:
				if ms.Distinct == nil {
					ms.Distinct = make(map[string]int64)
				}
				ms.Distinct[col.stringAt(rIdx)]++
			case AggFirst, AggLast:
				v := col.valueAt(rIdx)
				if !ms.HasFirst {
					ms.First = v
					ms.HasFirst = true
				}
				ms.Last = v
			default:
				if fv, ok := col.floatAt(rIdx); ok {
					ms.Sum += fv
					ms.SumSq += fv * fv
					if !ms.HasMinMax {
						ms.Min = fv
						ms.Max = fv
						ms.HasMinMax = true
					} else {
						if fv < ms.Min {
							ms.Min = fv
						}
						if fv > ms.Max {
							ms.Max = fv
						}
					}
					if fn == AggMedian || fn == AggP50 || fn == AggP90 || fn == AggP95 || fn == AggP99 || req.IncludePartials {
						ms.Samples = append(ms.Samples, fv)
					}
				}
			}
			grp.Metrics[alias] = ms
		}
	}

	for _, rIdx := range matchedRows {
		baseDims := make(map[string]any, len(dimCols))
		var keyParts []string
		if tbAlias != "" {
			if tbCol == nil {
				continue
			}
			ns, ok := tbCol.timestampNanoAt(rIdx)
			if !ok {
				continue
			}
			bStr, _ := TruncateTimeBucket(ns, req.TimeBucket.Interval)
			baseDims[tbAlias] = bStr
			keyParts = append(keyParts, tbAlias+"="+bStr)
		}
		for _, gCol := range req.GroupBy {
			clean := strings.TrimSpace(gCol)
			if clean == "" {
				continue
			}
			var val any = ""
			if col := t.Columns[clean]; col != nil && !col.IsNull(rIdx) {
				val = col.valueAt(rIdx)
			}
			baseDims[clean] = val
			keyParts = append(keyParts, clean+"="+coerceToString(val))
		}
		baseKey := strings.Join(keyParts, "|")
		accumulateIntoGroup(baseKey, baseDims, 0, rIdx)

		// Hierarchical OLAP GROUP BY ROLLUP subtotals + grand total
		if req.Rollup && len(dimCols) > 0 {
			for prefixLen := len(dimCols) - 1; prefixLen >= 0; prefixLen-- {
				rDims := make(map[string]any, len(dimCols)+1)
				var rParts []string
				for i := 0; i < len(dimCols); i++ {
					dName := dimCols[i]
					if i < prefixLen {
						rDims[dName] = baseDims[dName]
						rParts = append(rParts, dName+"="+coerceToString(baseDims[dName]))
					} else {
						rDims[dName] = "ALL"
						rParts = append(rParts, dName+"=*")
					}
				}
				level := len(dimCols) - prefixLen
				rDims["_rollup_level"] = level
				accumulateIntoGroup("rollup:"+ strconv.Itoa(level)+"|"+strings.Join(rParts, "|"), rDims, level, rIdx)
			}
		}
	}

	// Optional gap-filling for TimeBucket across all observed GroupBy combinations
	if req.TimeBucket != nil && req.TimeBucket.FillEmptyBuckets && tbAlias != "" {
		fillMissingTimeBuckets(req, aggs, tbAlias, groups, &groupOrder)
	}

	if req.Rollup {
		sort.SliceStable(groupOrder, func(i, j int) bool {
			gi := groups[groupOrder[i]]
			gj := groups[groupOrder[j]]
			if gi.RollupLevel != gj.RollupLevel {
				return gi.RollupLevel < gj.RollupLevel
			}
			return gi.Key < gj.Key
		})
	}

	partials := make([]PartialGroupState, 0, len(groupOrder))
	for _, gk := range groupOrder {
		partials = append(partials, *groups[gk])
	}

	rows, totalGroups := finalizeGroupedRows(req, aggs, partials)
	out := QueryResult{
		Table:          t.Name,
		TenantID:       req.TenantID,
		Rows:           rows,
		TotalGroups:    totalGroups,
		ScannedRows:    t.ActiveCount,
		MatchedRows:    len(matchedRows),
		PrunedSegments: prunedSegments,
		ElapsedMicros:  time.Since(start).Microseconds(),
	}
	if req.IncludePartials {
		out.PartialGroups = partials
	}
	return out, nil
}

func fillMissingTimeBuckets(
	req QueryRequest,
	aggs []AggSpec,
	tbAlias string,
	groups map[string]*PartialGroupState,
	groupOrder *[]string,
) {
	var minNano, maxNano int64
	hasBounds := false
	if strings.TrimSpace(req.TimeBucket.StartTime) != "" {
		if ns, ok := coerceToTimestampNano(req.TimeBucket.StartTime); ok {
			_, minNano = TruncateTimeBucket(ns, req.TimeBucket.Interval)
			hasBounds = true
		}
	}
	if strings.TrimSpace(req.TimeBucket.EndTime) != "" {
		if ns, ok := coerceToTimestampNano(req.TimeBucket.EndTime); ok {
			_, maxNano = TruncateTimeBucket(ns, req.TimeBucket.Interval)
		}
	}
	type groupCombo struct {
		suffix string
		dims   map[string]any
	}
	combos := make(map[string]groupCombo)
	for _, grp := range groups {
		if grp.RollupLevel > 0 {
			continue
		}
		if bStr, ok := grp.Dimensions[tbAlias].(string); ok {
			if ns, ok := coerceToTimestampNano(bStr); ok {
				if !hasBounds || ns < minNano {
					minNano = ns
				}
				if !hasBounds || ns > maxNano {
					maxNano = ns
				}
				hasBounds = true
			}
		}
		var suffixParts []string
		cDims := make(map[string]any, len(req.GroupBy))
		for _, gCol := range req.GroupBy {
			clean := strings.TrimSpace(gCol)
			if clean == "" {
				continue
			}
			v := grp.Dimensions[clean]
			cDims[clean] = v
			suffixParts = append(suffixParts, clean+"="+coerceToString(v))
		}
		sfx := strings.Join(suffixParts, "|")
		if _, exists := combos[sfx]; !exists {
			combos[sfx] = groupCombo{suffix: sfx, dims: cDims}
		}
	}
	if len(combos) == 0 {
		combos[""] = groupCombo{suffix: "", dims: map[string]any{}}
	}
	if !hasBounds || maxNano < minNano {
		return
	}
	cur := time.Unix(0, minNano).UTC()
	end := time.Unix(0, maxNano).UTC()
	for step := 0; !cur.After(end) && step < 10000; step++ {
		bStr, _ := TruncateTimeBucket(cur.UnixNano(), req.TimeBucket.Interval)
		for _, combo := range combos {
			gKey := tbAlias + "=" + bStr
			if combo.suffix != "" {
				gKey += "|" + combo.suffix
			}
			if _, exists := groups[gKey]; !exists {
				metrics := make(map[string]PartialMetricState, len(aggs))
				for _, agg := range aggs {
					alias := agg.resolvedAlias()
					metrics[alias] = PartialMetricState{
						Count:     0,
						Sum:       req.TimeBucket.FillValue,
						Min:       req.TimeBucket.FillValue,
						Max:       req.TimeBucket.FillValue,
						HasMinMax: req.TimeBucket.FillValue != 0,
					}
				}
				dims := make(map[string]any, len(combo.dims)+1)
				dims[tbAlias] = bStr
				for k, v := range combo.dims {
					dims[k] = v
				}
				groups[gKey] = &PartialGroupState{
					Key:        gKey,
					Dimensions: dims,
					RowCount:   0,
					Metrics:    metrics,
				}
				*groupOrder = append(*groupOrder, gKey)
			}
		}
		cur = stepTimeBucket(cur, req.TimeBucket.Interval)
	}
}

func evaluatePartialMetric(fn AggFunc, ms PartialMetricState, fillVal float64) any {
	norm := AggFunc(strings.ToLower(strings.TrimSpace(string(fn))))
	switch norm {
	case AggCount:
		return ms.Count
	case AggCountDistinct:
		return int64(len(ms.Distinct))
	case AggSum:
		return roundMetric(ms.Sum)
	case AggAvg:
		if ms.Count == 0 {
			return fillVal
		}
		return roundMetric(ms.Sum / float64(ms.Count))
	case AggMin:
		if !ms.HasMinMax {
			return fillVal
		}
		return roundMetric(ms.Min)
	case AggMax:
		if !ms.HasMinMax {
			return fillVal
		}
		return roundMetric(ms.Max)
	case AggVariance:
		if ms.Count == 0 {
			return 0.0
		}
		mean := ms.Sum / float64(ms.Count)
		v := (ms.SumSq / float64(ms.Count)) - (mean * mean)
		if v < 0 {
			v = 0
		}
		return roundMetric(v)
	case AggStdDev:
		if ms.Count == 0 {
			return 0.0
		}
		mean := ms.Sum / float64(ms.Count)
		v := (ms.SumSq / float64(ms.Count)) - (mean * mean)
		if v < 0 {
			v = 0
		}
		return roundMetric(math.Sqrt(v))
	case AggMedian, AggP50:
		if len(ms.Samples) == 0 {
			return fillVal
		}
		return roundMetric(computeQuantileSorted(sortFloat64s(ms.Samples), 0.50))
	case AggP90:
		if len(ms.Samples) == 0 {
			return fillVal
		}
		return roundMetric(computeQuantileSorted(sortFloat64s(ms.Samples), 0.90))
	case AggP95:
		if len(ms.Samples) == 0 {
			return fillVal
		}
		return roundMetric(computeQuantileSorted(sortFloat64s(ms.Samples), 0.95))
	case AggP99:
		if len(ms.Samples) == 0 {
			return fillVal
		}
		return roundMetric(computeQuantileSorted(sortFloat64s(ms.Samples), 0.99))
	case AggFirst:
		return ms.First
	case AggLast:
		return ms.Last
	default:
		return roundMetric(ms.Sum)
	}
}

func finalizeGroupedRows(req QueryRequest, aggs []AggSpec, partials []PartialGroupState) ([]map[string]any, int) {
	var fillVal float64
	if req.TimeBucket != nil {
		fillVal = req.TimeBucket.FillValue
	}
	rows := make([]map[string]any, 0, len(partials))
	for _, grp := range partials {
		row := make(map[string]any, len(grp.Dimensions)+len(aggs)+1)
		for k, v := range grp.Dimensions {
			row[k] = v
		}
		for _, agg := range aggs {
			alias := agg.resolvedAlias()
			ms := grp.Metrics[alias]
			row[alias] = evaluatePartialMetric(agg.Function, ms, fillVal)
		}
		passedHaving := true
		for _, hf := range req.Having {
			if !evalFilterOnMapRow(row, hf) {
				passedHaving = false
				break
			}
		}
		if passedHaving {
			rows = append(rows, row)
		}
	}

	// Default deterministic ordering for time-bucketed queries when OrderBy is omitted
	if len(req.OrderBy) == 0 && req.TimeBucket != nil {
		tbAlias := req.TimeBucket.resolvedAlias()
		sortResultRows(rows, []OrderSpec{{Column: tbAlias, Desc: false}})
	}
	if len(req.Windows) > 0 {
		applyWindowFunctions(rows, req.Windows)
	}
	if len(req.OrderBy) > 0 {
		sortResultRows(rows, req.OrderBy)
	}
	total := len(rows)
	rows = paginateResultRows(rows, req.Offset, req.Limit)
	return rows, total
}

func applyWindowFunctions(rows []map[string]any, specs []WindowSpec) {
	if len(rows) == 0 || len(specs) == 0 {
		return
	}
	for _, spec := range specs {
		alias := spec.resolvedAlias()
		fn := WindowFunc(strings.ToLower(strings.TrimSpace(string(spec.Function))))
		targetCol := strings.TrimSpace(spec.Column)

		// Group row indices by PartitionBy key
		partitions := make(map[string][]int)
		var partOrder []string
		for idx, r := range rows {
			var pkParts []string
			for _, pCol := range spec.PartitionBy {
				pkParts = append(pkParts, pCol+"="+coerceToString(r[pCol]))
			}
			pKey := strings.Join(pkParts, "|")
			if _, exists := partitions[pKey]; !exists {
				partOrder = append(partOrder, pKey)
			}
			partitions[pKey] = append(partitions[pKey], idx)
		}

		for _, pKey := range partOrder {
			pIndices := partitions[pKey]
			if len(spec.OrderBy) > 0 {
				sort.SliceStable(pIndices, func(i, j int) bool {
					return compareMapRows(rows[pIndices[i]], rows[pIndices[j]], spec.OrderBy) < 0
				})
			}

			// Precompute partition total if needed for pct_of_total
			var partTotal float64
			if fn == WinPercentOfTotal {
				for _, rIdx := range pIndices {
					if fv, ok := coerceToFloat64(rows[rIdx][targetCol]); ok {
						partTotal += fv
					}
				}
			}

			var runSum float64
			var denseRank int
			for pos, rIdx := range pIndices {
				curRow := rows[rIdx]
				curVal, _ := coerceToFloat64(curRow[targetCol])

				switch fn {
				case WinRowNumber:
					curRow[alias] = pos + 1
				case WinRank:
					if pos == 0 {
						curRow[alias] = 1
					} else {
						prevRow := rows[pIndices[pos-1]]
						if compareWindowOrderValues(curRow, prevRow, spec.OrderBy, targetCol) == 0 {
							curRow[alias] = prevRow[alias]
						} else {
							curRow[alias] = pos + 1
						}
					}
				case WinDenseRank:
					if pos == 0 {
						denseRank = 1
					} else {
						prevRow := rows[pIndices[pos-1]]
						if compareWindowOrderValues(curRow, prevRow, spec.OrderBy, targetCol) != 0 {
							denseRank++
						}
					}
					curRow[alias] = denseRank
				case WinLag:
					offset := spec.Offset
					if offset <= 0 {
						offset = 1
					}
					if pos-offset >= 0 {
						curRow[alias] = rows[pIndices[pos-offset]][targetCol]
					} else {
						curRow[alias] = spec.Default
					}
				case WinLead:
					offset := spec.Offset
					if offset <= 0 {
						offset = 1
					}
					if pos+offset < len(pIndices) {
						curRow[alias] = rows[pIndices[pos+offset]][targetCol]
					} else {
						curRow[alias] = spec.Default
					}
				case WinRunningSum, WinCumulativeSum:
					runSum += curVal
					curRow[alias] = roundMetric(runSum)
				case WinRunningAvg:
					runSum += curVal
					curRow[alias] = roundMetric(runSum / float64(pos+1))
				case WinMovingAvg:
					frame := spec.FrameSize
					if frame <= 0 {
						frame = 3
					}
					startPos := pos - frame + 1
					if startPos < 0 {
						startPos = 0
					}
					var winSum float64
					count := 0
					for k := startPos; k <= pos; k++ {
						if v, ok := coerceToFloat64(rows[pIndices[k]][targetCol]); ok {
							winSum += v
							count++
						}
					}
					if count > 0 {
						curRow[alias] = roundMetric(winSum / float64(count))
					} else {
						curRow[alias] = 0.0
					}
				case WinDelta:
					if pos == 0 {
						curRow[alias] = 0.0
					} else {
						prevVal, _ := coerceToFloat64(rows[pIndices[pos-1]][targetCol])
						curRow[alias] = roundMetric(curVal - prevVal)
					}
				case WinPctChange:
					if pos == 0 {
						curRow[alias] = 0.0
					} else {
						prevVal, _ := coerceToFloat64(rows[pIndices[pos-1]][targetCol])
						if prevVal == 0 {
							curRow[alias] = 0.0
						} else {
							curRow[alias] = roundMetric(((curVal - prevVal) / math.Abs(prevVal)) * 100.0)
						}
					}
				case WinPercentOfTotal:
					if partTotal == 0 {
						curRow[alias] = 0.0
					} else {
						curRow[alias] = roundMetric((curVal / partTotal) * 100.0)
					}
				}
			}
		}
	}
}

func compareWindowOrderValues(a, b map[string]any, orderBy []OrderSpec, fallbackCol string) int {
	if len(orderBy) > 0 {
		return compareMapRows(a, b, orderBy)
	}
	if fallbackCol != "" {
		return compareAnyValues(a[fallbackCol], b[fallbackCol])
	}
	return 0
}

func compareAnyValues(a, b any) int {
	if a == nil && b == nil {
		return 0
	}
	if a == nil {
		return -1
	}
	if b == nil {
		return 1
	}
	fa, aOk := coerceToFloat64(a)
	fb, bOk := coerceToFloat64(b)
	if aOk && bOk {
		if fa < fb {
			return -1
		}
		if fa > fb {
			return 1
		}
		return 0
	}
	sa := coerceToString(a)
	sb := coerceToString(b)
	if sa < sb {
		return -1
	}
	if sa > sb {
		return 1
	}
	return 0
}

func compareMapRows(a, b map[string]any, orderBy []OrderSpec) int {
	for _, ord := range orderBy {
		cmp := compareAnyValues(a[ord.Column], b[ord.Column])
		if cmp != 0 {
			if ord.Desc {
				return -cmp
			}
			return cmp
		}
	}
	return 0
}

func sortResultRows(rows []map[string]any, orderBy []OrderSpec) {
	if len(rows) <= 1 || len(orderBy) == 0 {
		return
	}
	sort.SliceStable(rows, func(i, j int) bool {
		return compareMapRows(rows[i], rows[j], orderBy) < 0
	})
}

func paginateResultRows(rows []map[string]any, offset, limit int) []map[string]any {
	if offset > 0 {
		if offset >= len(rows) {
			return []map[string]any{}
		}
		rows = rows[offset:]
	}
	if limit > 0 && limit < len(rows) {
		rows = rows[:limit]
	}
	return rows
}

// ============================================================================
// Incremental Materialized OLAP Rollup Cubes (Real-Time CDC Add + Retract)
// ============================================================================

// RollupDefinition configures an incremental pre-aggregated OLAP rollup cube bound to a Table.
type RollupDefinition struct {
	Name       string          `json:"name"`
	Table      string          `json:"table"`
	GroupBy    []string        `json:"group_by,omitempty"`
	TimeBucket *TimeBucketSpec `json:"time_bucket,omitempty"`
	Aggregates []AggSpec       `json:"aggregates"`
}

// RollupMetricCell stores incremental, retractable accumulator state for a single metric in a rollup cell.
type RollupMetricCell struct {
	Count     int64            `json:"count"`
	Sum       float64          `json:"sum"`
	SumSq     float64          `json:"sum_sq"`
	ValueFreq map[string]int64 `json:"value_freq,omitempty"`
}

// RollupCell stores the dimension values and metric accumulators for one composite group key.
type RollupCell struct {
	Key        string                      `json:"key"`
	Dimensions map[string]any              `json:"dimensions"`
	RowCount   int64                       `json:"row_count"`
	Metrics    map[string]RollupMetricCell `json:"metrics"`
}

// RollupStats reports cell count and update metrics for a MaterializedRollup.
type RollupStats struct {
	Name           string    `json:"name"`
	Table          string    `json:"table"`
	GroupBy        []string  `json:"group_by,omitempty"`
	CellCount      int       `json:"cell_count"`
	UpdatesApplied uint64    `json:"updates_applied"`
	LastUpdatedUTC time.Time `json:"last_updated_utc"`
}

// MaterializedRollup maintains pre-aggregated OLAP cube cells in real time as CDC events arrive.
type MaterializedRollup struct {
	mu        sync.RWMutex
	Def       RollupDefinition       `json:"definition"`
	Cells     map[string]*RollupCell `json:"cells"`
	Updates   uint64                 `json:"updates"`
	UpdatedAt time.Time              `json:"updated_at"`
}

// DefineRollup registers a new MaterializedRollup on Engine e and immediately backfills it from the target Table.
func (e *Engine) DefineRollup(def RollupDefinition) (*MaterializedRollup, error) {
	name := strings.TrimSpace(def.Name)
	tblName := strings.TrimSpace(def.Table)
	if name == "" || tblName == "" {
		return nil, ErrInvalidQuery
	}
	if len(def.Aggregates) == 0 {
		def.Aggregates = []AggSpec{{Function: AggCount, Alias: "count"}}
	}
	ru := &MaterializedRollup{
		Def:       def,
		Cells:     make(map[string]*RollupCell),
		UpdatedAt: time.Now().UTC(),
	}

	e.mu.Lock()
	tbl, hasTbl := e.tables[tblName]
	e.rollups[name] = ru
	e.mu.Unlock()

	if hasTbl && tbl != nil {
		tbl.mu.RLock()
		for r := 0; r < tbl.TotalCount; r++ {
			if !tbl.isDeletedLocked(r) {
				ru.addRow(tbl.extractRowLocked(r))
			}
		}
		tbl.mu.RUnlock()
	}
	return ru, nil
}

// QueryRollup executes a query directly against the named MaterializedRollup.
func (e *Engine) QueryRollup(name string, req QueryRequest) (QueryResult, error) {
	req.RollupName = strings.TrimSpace(name)
	return e.Query(req)
}

func (ru *MaterializedRollup) buildCellKeyAndDims(row map[string]any) (string, map[string]any, bool) {
	dims := make(map[string]any, len(ru.Def.GroupBy)+1)
	var parts []string
	if ru.Def.TimeBucket != nil && strings.TrimSpace(ru.Def.TimeBucket.Column) != "" {
		tbAlias := ru.Def.TimeBucket.resolvedAlias()
		rawTS, ok := row[strings.TrimSpace(ru.Def.TimeBucket.Column)]
		if !ok || rawTS == nil {
			return "", nil, false
		}
		ns, ok := coerceToTimestampNano(rawTS)
		if !ok {
			return "", nil, false
		}
		bStr, _ := TruncateTimeBucket(ns, ru.Def.TimeBucket.Interval)
		dims[tbAlias] = bStr
		parts = append(parts, tbAlias+"="+bStr)
	}
	for _, gCol := range ru.Def.GroupBy {
		clean := strings.TrimSpace(gCol)
		if clean == "" {
			continue
		}
		val := row[clean]
		if val == nil {
			val = ""
		}
		dims[clean] = val
		parts = append(parts, clean+"="+coerceToString(val))
	}
	return strings.Join(parts, "|"), dims, true
}

func (ru *MaterializedRollup) addRow(row map[string]any) {
	ru.mu.Lock()
	defer ru.mu.Unlock()
	key, dims, ok := ru.buildCellKeyAndDims(row)
	if !ok {
		return
	}
	cell, exists := ru.Cells[key]
	if !exists {
		cell = &RollupCell{
			Key:        key,
			Dimensions: dims,
			Metrics:    make(map[string]RollupMetricCell, len(ru.Def.Aggregates)),
		}
		ru.Cells[key] = cell
	}
	cell.RowCount++
	for _, agg := range ru.Def.Aggregates {
		alias := agg.resolvedAlias()
		mc := cell.Metrics[alias]
		cName := strings.TrimSpace(agg.Column)
		fn := AggFunc(strings.ToLower(strings.TrimSpace(string(agg.Function))))
		if fn == AggCount && (cName == "" || cName == "*") {
			mc.Count++
			cell.Metrics[alias] = mc
			continue
		}
		rawVal, hasVal := row[cName]
		if !hasVal || rawVal == nil {
			cell.Metrics[alias] = mc
			continue
		}
		mc.Count++
		sKey := coerceToString(rawVal)
		if mc.ValueFreq == nil {
			mc.ValueFreq = make(map[string]int64)
		}
		mc.ValueFreq[sKey]++
		if fv, fOk := coerceToFloat64(rawVal); fOk {
			mc.Sum += fv
			mc.SumSq += fv * fv
		}
		cell.Metrics[alias] = mc
	}
	ru.Updates++
	ru.UpdatedAt = time.Now().UTC()
}

func (ru *MaterializedRollup) retractRow(row map[string]any) {
	ru.mu.Lock()
	defer ru.mu.Unlock()
	key, _, ok := ru.buildCellKeyAndDims(row)
	if !ok {
		return
	}
	cell, exists := ru.Cells[key]
	if !exists {
		return
	}
	cell.RowCount--
	if cell.RowCount <= 0 {
		delete(ru.Cells, key)
		ru.Updates++
		ru.UpdatedAt = time.Now().UTC()
		return
	}
	for _, agg := range ru.Def.Aggregates {
		alias := agg.resolvedAlias()
		mc := cell.Metrics[alias]
		cName := strings.TrimSpace(agg.Column)
		fn := AggFunc(strings.ToLower(strings.TrimSpace(string(agg.Function))))
		if fn == AggCount && (cName == "" || cName == "*") {
			if mc.Count > 0 {
				mc.Count--
			}
			cell.Metrics[alias] = mc
			continue
		}
		rawVal, hasVal := row[cName]
		if !hasVal || rawVal == nil {
			cell.Metrics[alias] = mc
			continue
		}
		if mc.Count > 0 {
			mc.Count--
		}
		sKey := coerceToString(rawVal)
		if mc.ValueFreq != nil {
			mc.ValueFreq[sKey]--
			if mc.ValueFreq[sKey] <= 0 {
				delete(mc.ValueFreq, sKey)
			}
		}
		if fv, fOk := coerceToFloat64(rawVal); fOk {
			mc.Sum -= fv
			mc.SumSq -= fv * fv
			if mc.SumSq < 0 {
				mc.SumSq = 0
			}
		}
		cell.Metrics[alias] = mc
	}
	ru.Updates++
	ru.UpdatedAt = time.Now().UTC()
}

func (ru *MaterializedRollup) canSatisfyQuery(req QueryRequest, filters []Filter) bool {
	if ru.Def.Table != strings.TrimSpace(req.Table) {
		return false
	}
	dimSet := make(map[string]bool, len(ru.Def.GroupBy)+1)
	for _, g := range ru.Def.GroupBy {
		dimSet[strings.TrimSpace(g)] = true
	}
	if ru.Def.TimeBucket != nil {
		if req.TimeBucket == nil {
			return false
		}
		if ru.Def.TimeBucket.Column != req.TimeBucket.Column || ru.Def.TimeBucket.Interval != req.TimeBucket.Interval {
			return false
		}
		dimSet[ru.Def.TimeBucket.resolvedAlias()] = true
		dimSet[ru.Def.TimeBucket.Column] = true
	} else if req.TimeBucket != nil {
		return false
	}
	for _, qg := range req.GroupBy {
		if !dimSet[strings.TrimSpace(qg)] {
			return false
		}
	}
	for _, f := range filters {
		if !dimSet[strings.TrimSpace(f.Column)] {
			return false
		}
	}
	if len(req.Aggregates) > 0 {
		aggSet := make(map[string]bool, len(ru.Def.Aggregates))
		for _, a := range ru.Def.Aggregates {
			aggSet[strings.ToLower(string(a.Function))+":"+strings.TrimSpace(a.Column)] = true
			aggSet[a.resolvedAlias()] = true
		}
		for _, qa := range req.Aggregates {
			k := strings.ToLower(string(qa.Function)) + ":" + strings.TrimSpace(qa.Column)
			if !aggSet[k] && !aggSet[qa.resolvedAlias()] {
				return false
			}
		}
	}
	return true
}

// QueryRollup evaluates req directly against the pre-aggregated MaterializedRollup cells in sub-millisecond time.
func (ru *MaterializedRollup) QueryRollup(req QueryRequest, filters []Filter, start time.Time) (QueryResult, error) {
	ru.mu.RLock()
	defer ru.mu.RUnlock()

	aggs := req.Aggregates
	if len(aggs) == 0 {
		aggs = ru.Def.Aggregates
	}

	var tbAlias string
	if ru.Def.TimeBucket != nil {
		tbAlias = ru.Def.TimeBucket.resolvedAlias()
		if req.TimeBucket != nil && strings.TrimSpace(req.TimeBucket.Alias) != "" {
			tbAlias = strings.TrimSpace(req.TimeBucket.Alias)
		}
	}

	reqDims := make([]string, 0, len(req.GroupBy)+1)
	if tbAlias != "" && (req.TimeBucket != nil || len(req.GroupBy) == 0) {
		reqDims = append(reqDims, tbAlias)
	}
	for _, g := range req.GroupBy {
		if clean := strings.TrimSpace(g); clean != "" {
			reqDims = append(reqDims, clean)
		}
	}
	if len(reqDims) == 0 {
		for _, g := range ru.Def.GroupBy {
			reqDims = append(reqDims, g)
		}
	}

	mergedGroups := make(map[string]*PartialGroupState)
	var groupOrder []string
	var matchedRows int64

	for _, cell := range ru.Cells {
		// Check filters against cell dimensions
		passed := true
		for _, f := range filters {
			col := strings.TrimSpace(f.Column)
			if ru.Def.TimeBucket != nil && col == ru.Def.TimeBucket.Column {
				col = ru.Def.TimeBucket.resolvedAlias()
			}
			if !evalFilterOnMapRow(cell.Dimensions, Filter{
				Column:   col,
				Operator: f.Operator,
				Value:    f.Value,
				Upper:    f.Upper,
			}) {
				passed = false
				break
			}
		}
		if !passed {
			continue
		}
		matchedRows += cell.RowCount

		dims := make(map[string]any, len(reqDims))
		var keyParts []string
		for _, d := range reqDims {
			srcDim := d
			if ru.Def.TimeBucket != nil && d == tbAlias {
				srcDim = ru.Def.TimeBucket.resolvedAlias()
			}
			val := cell.Dimensions[srcDim]
			dims[d] = val
			keyParts = append(keyParts, d+"="+coerceToString(val))
		}
		gKey := strings.Join(keyParts, "|")
		grp, exists := mergedGroups[gKey]
		if !exists {
			grp = &PartialGroupState{
				Key:        gKey,
				Dimensions: dims,
				Metrics:    make(map[string]PartialMetricState, len(aggs)),
			}
			mergedGroups[gKey] = grp
			groupOrder = append(groupOrder, gKey)
		}
		grp.RowCount += cell.RowCount

		for _, agg := range aggs {
			alias := agg.resolvedAlias()
			srcCellMetric, ok := cell.Metrics[alias]
			if !ok {
				// Match by (function, column)
				for _, defAgg := range ru.Def.Aggregates {
					if strings.EqualFold(string(defAgg.Function), string(agg.Function)) && defAgg.Column == agg.Column {
						srcCellMetric = cell.Metrics[defAgg.resolvedAlias()]
						break
					}
				}
			}
			dst := grp.Metrics[alias]
			dst.Count += srcCellMetric.Count
			dst.Sum += srcCellMetric.Sum
			dst.SumSq += srcCellMetric.SumSq
			if len(srcCellMetric.ValueFreq) > 0 {
				if dst.Distinct == nil {
					dst.Distinct = make(map[string]int64, len(srcCellMetric.ValueFreq))
				}
				for valStr, freq := range srcCellMetric.ValueFreq {
					if freq <= 0 {
						continue
					}
					dst.Distinct[valStr] += freq
					if fv, fOk := coerceToFloat64(valStr); fOk {
						if !dst.HasMinMax {
							dst.Min = fv
							dst.Max = fv
							dst.HasMinMax = true
						} else {
							if fv < dst.Min {
								dst.Min = fv
							}
							if fv > dst.Max {
								dst.Max = fv
							}
						}
						fn := AggFunc(strings.ToLower(strings.TrimSpace(string(agg.Function))))
						if fn == AggMedian || fn == AggP50 || fn == AggP90 || fn == AggP95 || fn == AggP99 {
							for c := int64(0); c < freq; c++ {
								dst.Samples = append(dst.Samples, fv)
							}
						}
					}
				}
			}
			grp.Metrics[alias] = dst
		}
	}

	sort.Strings(groupOrder)
	partials := make([]PartialGroupState, 0, len(groupOrder))
	for _, gk := range groupOrder {
		partials = append(partials, *mergedGroups[gk])
	}

	rows, totalGroups := finalizeGroupedRows(req, aggs, partials)
	return QueryResult{
		Table:         ru.Def.Table,
		RollupName:    ru.Def.Name,
		TenantID:      req.TenantID,
		Rows:          rows,
		TotalGroups:   totalGroups,
		ScannedRows:   len(ru.Cells),
		MatchedRows:   int(matchedRows),
		ElapsedMicros: time.Since(start).Microseconds(),
		FromRollup:    true,
	}, nil
}

// Stats returns a RollupStats snapshot for ru.
func (ru *MaterializedRollup) Stats() RollupStats {
	ru.mu.RLock()
	defer ru.mu.RUnlock()
	return RollupStats{
		Name:           ru.Def.Name,
		Table:          ru.Def.Table,
		GroupBy:        append([]string(nil), ru.Def.GroupBy...),
		CellCount:      len(ru.Cells),
		UpdatesApplied: ru.Updates,
		LastUpdatedUTC: ru.UpdatedAt,
	}
}

// ============================================================================
// Distributed Scatter-Gather Partial Aggregation Merger (`CLUSTER.ANALYTICS.QUERY`)
// ============================================================================

// MergeQueryResults merges partial shard/node QueryResults from a distributed scatter-gather
// analytics query into a single globally accurate QueryResult, re-evaluating composite metrics
// (AVG, Variance, StdDev, CountDistinct, Quantiles), Having predicates, Window functions, OrderBy, and Limit.
func MergeQueryResults(req QueryRequest, shardResults []QueryResult) QueryResult {
	start := time.Now()
	aggs := req.Aggregates
	if len(aggs) == 0 {
		aggs = []AggSpec{{Function: AggCount, Alias: "count"}}
	}

	mergedGroups := make(map[string]*PartialGroupState)
	var groupOrder []string
	var scannedRows, matchedRows, prunedSegments int
	nodeSet := make(map[string]bool)
	var ungroupedRows []map[string]any
	hasPartials := false

	for _, sr := range shardResults {
		scannedRows += sr.ScannedRows
		matchedRows += sr.MatchedRows
		prunedSegments += sr.PrunedSegments
		for _, n := range sr.ParticipatingNodes {
			if n != "" {
				nodeSet[n] = true
			}
		}
		if len(sr.PartialGroups) > 0 {
			hasPartials = true
			for _, pg := range sr.PartialGroups {
				dst, exists := mergedGroups[pg.Key]
				if !exists {
					cpDims := make(map[string]any, len(pg.Dimensions))
					for k, v := range pg.Dimensions {
						cpDims[k] = v
					}
					dst = &PartialGroupState{
						Key:         pg.Key,
						Dimensions:  cpDims,
						RollupLevel: pg.RollupLevel,
						Metrics:     make(map[string]PartialMetricState, len(pg.Metrics)),
					}
					mergedGroups[pg.Key] = dst
					groupOrder = append(groupOrder, pg.Key)
				}
				dst.RowCount += pg.RowCount
				for alias, pm := range pg.Metrics {
					cur := dst.Metrics[alias]
					cur.Count += pm.Count
					cur.Sum += pm.Sum
					cur.SumSq += pm.SumSq
					if pm.HasMinMax {
						if !cur.HasMinMax {
							cur.Min = pm.Min
							cur.Max = pm.Max
							cur.HasMinMax = true
						} else {
							if pm.Min < cur.Min {
								cur.Min = pm.Min
							}
							if pm.Max > cur.Max {
								cur.Max = pm.Max
							}
						}
					}
					if pm.HasFirst && !cur.HasFirst {
						cur.First = pm.First
						cur.HasFirst = true
					}
					if pm.Last != nil {
						cur.Last = pm.Last
					}
					if len(pm.Distinct) > 0 {
						if cur.Distinct == nil {
							cur.Distinct = make(map[string]int64, len(pm.Distinct))
						}
						for k, v := range pm.Distinct {
							cur.Distinct[k] += v
						}
					}
					if len(pm.Samples) > 0 {
						cur.Samples = append(cur.Samples, pm.Samples...)
					}
					dst.Metrics[alias] = cur
				}
			}
		} else {
			ungroupedRows = append(ungroupedRows, sr.Rows...)
		}
	}

	nodes := make([]string, 0, len(nodeSet))
	for n := range nodeSet {
		nodes = append(nodes, n)
	}
	sort.Strings(nodes)

	if !hasPartials {
		if len(req.Windows) > 0 {
			applyWindowFunctions(ungroupedRows, req.Windows)
		}
		if len(req.OrderBy) > 0 {
			sortResultRows(ungroupedRows, req.OrderBy)
		}
		total := len(ungroupedRows)
		ungroupedRows = paginateResultRows(ungroupedRows, req.Offset, req.Limit)
		return QueryResult{
			Table:              req.Table,
			TenantID:           req.TenantID,
			Rows:               ungroupedRows,
			TotalGroups:        total,
			ScannedRows:        scannedRows,
			MatchedRows:        matchedRows,
			PrunedSegments:     prunedSegments,
			ElapsedMicros:      time.Since(start).Microseconds(),
			Federated:          true,
			ParticipatingNodes: nodes,
		}
	}

	partials := make([]PartialGroupState, 0, len(groupOrder))
	for _, gk := range groupOrder {
		partials = append(partials, *mergedGroups[gk])
	}
	rows, totalGroups := finalizeGroupedRows(req, aggs, partials)
	return QueryResult{
		Table:              req.Table,
		TenantID:           req.TenantID,
		Rows:               rows,
		TotalGroups:        totalGroups,
		ScannedRows:        scannedRows,
		MatchedRows:        matchedRows,
		PrunedSegments:     prunedSegments,
		ElapsedMicros:      time.Since(start).Microseconds(),
		Federated:          true,
		ParticipatingNodes: nodes,
	}
}
