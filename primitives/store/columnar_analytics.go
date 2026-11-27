package store

import (
	"context"
	"math"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"time"
)

// ColumnarAggSpec defines an aggregation function for Eloquent Rollup and TimeSeries queries.
type ColumnarAggSpec struct {
	Function string `json:"function"` // "count", "count_distinct", "sum", "avg", "min", "max", "variance", "stddev", "p50", "p90", "p95", "p99", "first", "last"
	Column   string `json:"column,omitempty"`
	Alias    string `json:"alias,omitempty"`
}

func (a ColumnarAggSpec) resolvedAlias() string {
	if clean := strings.TrimSpace(a.Alias); clean != "" {
		return clean
	}
	fn := strings.ToLower(strings.TrimSpace(a.Function))
	col := strings.TrimSpace(a.Column)
	if col == "" || col == "*" {
		return fn
	}
	return fn + "_" + col
}

// ColumnarWindowSpec defines an analytical window function (`OVER (PARTITION BY ... ORDER BY ...)`) on Eloquent results.
type ColumnarWindowSpec struct {
	Function    string   `json:"function"` // "row_number", "rank", "dense_rank", "lag", "lead", "running_sum", "running_avg", "moving_avg", "delta", "pct_change", "pct_of_total"
	Column      string   `json:"column,omitempty"`
	Alias       string   `json:"alias"`
	PartitionBy []string `json:"partition_by,omitempty"`
	OrderBy     string   `json:"order_by,omitempty"`
	OrderDesc   bool     `json:"order_desc,omitempty"`
	Offset      int      `json:"offset,omitempty"`
	Default     any      `json:"default,omitempty"`
	FrameSize   int      `json:"frame_size,omitempty"`
}

func (w ColumnarWindowSpec) resolvedAlias() string {
	if clean := strings.TrimSpace(w.Alias); clean != "" {
		return clean
	}
	if strings.TrimSpace(w.Column) != "" {
		return strings.ToLower(strings.TrimSpace(w.Function)) + "_" + strings.TrimSpace(w.Column)
	}
	return strings.ToLower(strings.TrimSpace(w.Function))
}

// RollupSpec configures an Eloquent columnar group-by rollup, time-series bucketing, or window query.
type RollupSpec struct {
	GroupBy          []string             `json:"group_by,omitempty"`
	Rollup           bool                 `json:"rollup,omitempty"` // Hierarchical GROUP BY ROLLUP subtotals + grand total
	TimeColumn       string               `json:"time_column,omitempty"`
	TimeInterval     string               `json:"time_interval,omitempty"` // "minute", "5m", "15m", "hour", "day", "week", "month", "year"
	TimeAlias        string               `json:"time_alias,omitempty"`
	FillEmptyBuckets bool                 `json:"fill_empty_buckets,omitempty"`
	FillValue        float64              `json:"fill_value,omitempty"`
	Aggregations     []ColumnarAggSpec    `json:"aggregations,omitempty"`
	Having           []LiveQueryFilter    `json:"having,omitempty"`
	Windows          []ColumnarWindowSpec `json:"windows,omitempty"`
	OrderBy          string               `json:"order_by,omitempty"`
	OrderDesc        bool                 `json:"order_desc,omitempty"`
	Limit            int                  `json:"limit,omitempty"`
}

// RollupResult is the result of an Eloquent Rollup or TimeSeries query.
type RollupResult struct {
	Table         string           `json:"table"`
	TenantID      string           `json:"tenant_id,omitempty"`
	Rows          []map[string]any `json:"rows"`
	TotalGroups   int              `json:"total_groups"`
	ScannedRows   int              `json:"scanned_rows"`
	MatchedRows   int              `json:"matched_rows"`
	ElapsedMicros int64            `json:"elapsed_micros"`
}

// ColumnarProjection represents a vectorized in-memory columnar projection of an Eloquent ModelQuery.
type ColumnarProjection struct {
	Table      string              `json:"table"`
	TenantID   string              `json:"tenant_id,omitempty"`
	RowCount   int                 `json:"row_count"`
	Columns    []string            `json:"columns"`
	StringDict map[string][]string `json:"string_dict,omitempty"`
	rows       []map[string]any
}

// ProjectColumnar materializes all records matching mq (respecting soft-deletes, global scopes,
// time-travel snapshots, encrypted column decryption, and Multi-Tenant RLS) into a vectorized ColumnarProjection.
func (mq *ModelQuery[T]) ProjectColumnar(ctx context.Context) (*ColumnarProjection, error) {
	tenantID, _, _, rerr := mq.resolveRLSTenant(ctx)
	if rerr != nil {
		return nil, rerr
	}
	items, err := mq.Get(ctx)
	if err != nil {
		return nil, err
	}
	rows := make([]map[string]any, 0, len(items))
	colSet := make(map[string]bool)
	dictSets := make(map[string]map[string]bool)

	for i := range items {
		m := structToColumnarMap(items[i], mq.meta)
		if tenantID != "" && m["tenant_id"] == nil {
			m["tenant_id"] = tenantID
		}
		for k, v := range m {
			colSet[k] = true
			if s, ok := v.(string); ok {
				if dictSets[k] == nil {
					dictSets[k] = make(map[string]bool)
				}
				dictSets[k][s] = true
			}
		}
		rows = append(rows, m)
	}

	cols := make([]string, 0, len(colSet))
	for c := range colSet {
		cols = append(cols, c)
	}
	sort.Strings(cols)

	dicts := make(map[string][]string, len(dictSets))
	for col, set := range dictSets {
		vals := make([]string, 0, len(set))
		for s := range set {
			vals = append(vals, s)
		}
		sort.Strings(vals)
		dicts[col] = vals
	}

	return &ColumnarProjection{
		Table:      mq.table,
		TenantID:   tenantID,
		RowCount:   len(rows),
		Columns:    cols,
		StringDict: dicts,
		rows:       rows,
	}, nil
}

// Rollup executes a vectorized group-by rollup, hierarchical subtotal/grand-total (`Rollup: true`),
// time-series bucketing, Having filter, and window function calculation over the Eloquent ModelQuery.
func (mq *ModelQuery[T]) Rollup(ctx context.Context, spec RollupSpec) (RollupResult, error) {
	start := time.Now()
	proj, err := mq.ProjectColumnar(ctx)
	if err != nil {
		return RollupResult{}, err
	}
	res := proj.ExecuteRollup(spec)
	res.ElapsedMicros = time.Since(start).Microseconds()
	return res, nil
}

// TimeSeries groups matching Eloquent records into time buckets along timeColumn (`interval` e.g. "5m", "hour", "day")
// and evaluates the specified aggregations.
func (mq *ModelQuery[T]) TimeSeries(ctx context.Context, timeColumn, interval string, aggs ...ColumnarAggSpec) (RollupResult, error) {
	if len(aggs) == 0 {
		aggs = []ColumnarAggSpec{{Function: "count", Alias: "count"}}
	}
	return mq.Rollup(ctx, RollupSpec{
		TimeColumn:   timeColumn,
		TimeInterval: interval,
		TimeAlias:    "time_bucket",
		Aggregations: aggs,
	})
}

// WindowQuery evaluates one or more analytical window functions (`row_number`, `rank`, `dense_rank`,
// `lag`, `lead`, `running_sum`, `running_avg`, `moving_avg`, `delta`, `pct_change`, `pct_of_total`)
// over the matching Eloquent records while respecting RLS and soft-deletes.
func (mq *ModelQuery[T]) WindowQuery(ctx context.Context, windows ...ColumnarWindowSpec) ([]map[string]any, error) {
	proj, err := mq.ProjectColumnar(ctx)
	if err != nil {
		return nil, err
	}
	rows := make([]map[string]any, len(proj.rows))
	for i, r := range proj.rows {
		cp := make(map[string]any, len(r)+len(windows))
		for k, v := range r {
			cp[k] = v
		}
		rows[i] = cp
	}
	applyStoreWindowSpecs(rows, windows)
	return rows, nil
}

// ExecuteRollup runs a RollupSpec against an in-memory ColumnarProjection.
func (p *ColumnarProjection) ExecuteRollup(spec RollupSpec) RollupResult {
	start := time.Now()
	aggs := spec.Aggregations
	if len(aggs) == 0 {
		aggs = []ColumnarAggSpec{{Function: "count", Alias: "count"}}
	}

	tbCol := strings.TrimSpace(spec.TimeColumn)
	tbInterval := strings.TrimSpace(spec.TimeInterval)
	tbAlias := strings.TrimSpace(spec.TimeAlias)
	if tbCol != "" && tbAlias == "" {
		tbAlias = "time_bucket"
	}

	var dimCols []string
	if tbCol != "" && tbInterval != "" {
		dimCols = append(dimCols, tbAlias)
	}
	for _, g := range spec.GroupBy {
		if clean := strings.TrimSpace(g); clean != "" {
			dimCols = append(dimCols, clean)
		}
	}

	type groupState struct {
		key         string
		dims        map[string]any
		rollupLevel int
		metrics     map[string]*storeMetricAcc
	}

	groups := make(map[string]*groupState)
	var groupOrder []string

	accumulate := func(gKey string, dims map[string]any, rollupLevel int, row map[string]any) {
		grp, exists := groups[gKey]
		if !exists {
			grp = &groupState{
				key:         gKey,
				dims:        dims,
				rollupLevel: rollupLevel,
				metrics:     make(map[string]*storeMetricAcc, len(aggs)),
			}
			for _, agg := range aggs {
				grp.metrics[agg.resolvedAlias()] = &storeMetricAcc{}
			}
			groups[gKey] = grp
			groupOrder = append(groupOrder, gKey)
		}
		for _, agg := range aggs {
			alias := agg.resolvedAlias()
			acc := grp.metrics[alias]
			fn := strings.ToLower(strings.TrimSpace(agg.Function))
			col := strings.TrimSpace(agg.Column)
			if fn == "count" && (col == "" || col == "*") {
				acc.count++
				continue
			}
			val, ok := row[col]
			if !ok || val == nil {
				continue
			}
			acc.count++
			if !acc.hasFirst {
				acc.first = val
				acc.hasFirst = true
			}
			acc.last = val
			if fn == "count_distinct" {
				if acc.distinct == nil {
					acc.distinct = make(map[string]bool)
				}
				acc.distinct[storeValToString(val)] = true
				continue
			}
			if fv, fOk := storeValToFloat(val); fOk {
				acc.sum += fv
				acc.sumSq += fv * fv
				if !acc.hasMin || fv < acc.min {
					acc.min = fv
					acc.hasMin = true
				}
				if fv > acc.max || acc.count == 1 {
					acc.max = fv
				}
				if fn == "median" || fn == "p50" || fn == "p90" || fn == "p95" || fn == "p99" {
					acc.samples = append(acc.samples, fv)
				}
			}
		}
	}

	for _, row := range p.rows {
		baseDims := make(map[string]any, len(dimCols))
		var keyParts []string
		if tbCol != "" && tbInterval != "" {
			ns, ok := storeValToTimestampNano(row[tbCol])
			if !ok {
				continue
			}
			bStr, _ := storeTruncateTimeBucket(ns, tbInterval)
			baseDims[tbAlias] = bStr
			keyParts = append(keyParts, tbAlias+"="+bStr)
		}
		for _, g := range spec.GroupBy {
			clean := strings.TrimSpace(g)
			if clean == "" {
				continue
			}
			v := row[clean]
			baseDims[clean] = v
			keyParts = append(keyParts, clean+"="+storeValToString(v))
		}
		baseKey := strings.Join(keyParts, "|")
		accumulate(baseKey, baseDims, 0, row)

		if spec.Rollup && len(dimCols) > 0 {
			for prefixLen := len(dimCols) - 1; prefixLen >= 0; prefixLen-- {
				rDims := make(map[string]any, len(dimCols)+1)
				var rParts []string
				for i := 0; i < len(dimCols); i++ {
					dName := dimCols[i]
					if i < prefixLen {
						rDims[dName] = baseDims[dName]
						rParts = append(rParts, dName+"="+storeValToString(baseDims[dName]))
					} else {
						rDims[dName] = "ALL"
						rParts = append(rParts, dName+"=*")
					}
				}
				level := len(dimCols) - prefixLen
				rDims["_rollup_level"] = level
				accumulate("rollup:"+strconv.Itoa(level)+"|"+strings.Join(rParts, "|"), rDims, level, row)
			}
		}
	}

	if spec.Rollup {
		sort.SliceStable(groupOrder, func(i, j int) bool {
			gi := groups[groupOrder[i]]
			gj := groups[groupOrder[j]]
			if gi.rollupLevel != gj.rollupLevel {
				return gi.rollupLevel < gj.rollupLevel
			}
			return gi.key < gj.key
		})
	}

	outRows := make([]map[string]any, 0, len(groupOrder))
	for _, gk := range groupOrder {
		grp := groups[gk]
		row := make(map[string]any, len(grp.dims)+len(aggs))
		for k, v := range grp.dims {
			row[k] = v
		}
		for _, agg := range aggs {
			alias := agg.resolvedAlias()
			acc := grp.metrics[alias]
			row[alias] = evalStoreMetric(agg.Function, acc, spec.FillValue)
		}
		passedHaving := true
		for _, hf := range spec.Having {
			op := strings.ToUpper(strings.TrimSpace(hf.Operator))
			if op == "" {
				op = "="
			}
			if !evaluateComparison(row[hf.Column], op, hf.Value) {
				passedHaving = false
				break
			}
		}
		if passedHaving {
			outRows = append(outRows, row)
		}
	}

	if strings.TrimSpace(spec.OrderBy) == "" && tbCol != "" && tbInterval != "" {
		sort.SliceStable(outRows, func(i, j int) bool {
			return storeValToString(outRows[i][tbAlias]) < storeValToString(outRows[j][tbAlias])
		})
	}
	if len(spec.Windows) > 0 {
		applyStoreWindowSpecs(outRows, spec.Windows)
	}
	if ordCol := strings.TrimSpace(spec.OrderBy); ordCol != "" {
		sort.SliceStable(outRows, func(i, j int) bool {
			cmp := compareStoreValues(outRows[i][ordCol], outRows[j][ordCol])
			if spec.OrderDesc {
				return cmp > 0
			}
			return cmp < 0
		})
	}
	totalGroups := len(outRows)
	if spec.Limit > 0 && spec.Limit < len(outRows) {
		outRows = outRows[:spec.Limit]
	}

	return RollupResult{
		Table:         p.Table,
		TenantID:      p.TenantID,
		Rows:          outRows,
		TotalGroups:   totalGroups,
		ScannedRows:   p.RowCount,
		MatchedRows:   p.RowCount,
		ElapsedMicros: time.Since(start).Microseconds(),
	}
}

func structToColumnarMap(item any, meta *modelMeta) map[string]any {
	m := ToMap(item)
	rv := reflect.ValueOf(item)
	for rv.Kind() == reflect.Pointer {
		if rv.IsNil() {
			return m
		}
		rv = rv.Elem()
	}
	if rv.Kind() == reflect.Struct && meta != nil {
		for _, f := range meta.Fields {
			if f.RelKind != "" || f.Column == "" {
				continue
			}
			fv := rv.FieldByIndex(f.Index)
			m[f.Column] = fv.Interface()
		}
	}
	return m
}

type storeMetricAcc struct {
	count    int64
	sum      float64
	sumSq    float64
	min      float64
	max      float64
	hasMin   bool
	first    any
	last     any
	hasFirst bool
	distinct map[string]bool
	samples  []float64
}

func evalStoreMetric(fn string, acc *storeMetricAcc, fillVal float64) any {
	switch strings.ToLower(strings.TrimSpace(fn)) {
	case "count":
		return acc.count
	case "count_distinct":
		return int64(len(acc.distinct))
	case "sum":
		return math.Round(acc.sum*1e6) / 1e6
	case "avg":
		if acc.count == 0 {
			return fillVal
		}
		return math.Round((acc.sum/float64(acc.count))*1e6) / 1e6
	case "min":
		if !acc.hasMin {
			return fillVal
		}
		return math.Round(acc.min*1e6) / 1e6
	case "max":
		if !acc.hasMin {
			return fillVal
		}
		return math.Round(acc.max*1e6) / 1e6
	case "variance":
		if acc.count == 0 {
			return 0.0
		}
		mean := acc.sum / float64(acc.count)
		v := (acc.sumSq / float64(acc.count)) - (mean * mean)
		if v < 0 {
			v = 0
		}
		return math.Round(v*1e6) / 1e6
	case "stddev":
		if acc.count == 0 {
			return 0.0
		}
		mean := acc.sum / float64(acc.count)
		v := (acc.sumSq / float64(acc.count)) - (mean * mean)
		if v < 0 {
			v = 0
		}
		return math.Round(math.Sqrt(v)*1e6) / 1e6
	case "median", "p50":
		return storeQuantile(acc.samples, 0.50, fillVal)
	case "p90":
		return storeQuantile(acc.samples, 0.90, fillVal)
	case "p95":
		return storeQuantile(acc.samples, 0.95, fillVal)
	case "p99":
		return storeQuantile(acc.samples, 0.99, fillVal)
	case "first":
		return acc.first
	case "last":
		return acc.last
	default:
		return math.Round(acc.sum*1e6) / 1e6
	}
}

func storeQuantile(samples []float64, q, fillVal float64) float64 {
	if len(samples) == 0 {
		return fillVal
	}
	cp := make([]float64, len(samples))
	copy(cp, samples)
	sort.Float64s(cp)
	if len(cp) == 1 || q <= 0 {
		return cp[0]
	}
	if q >= 1 {
		return cp[len(cp)-1]
	}
	pos := q * float64(len(cp)-1)
	lo := int(math.Floor(pos))
	hi := int(math.Ceil(pos))
	if lo == hi || hi >= len(cp) {
		return cp[lo]
	}
	frac := pos - float64(lo)
	return math.Round((cp[lo]*(1-frac)+cp[hi]*frac)*1e6) / 1e6
}

func applyStoreWindowSpecs(rows []map[string]any, specs []ColumnarWindowSpec) {
	if len(rows) == 0 || len(specs) == 0 {
		return
	}
	for _, spec := range specs {
		alias := spec.resolvedAlias()
		fn := strings.ToLower(strings.TrimSpace(spec.Function))
		col := strings.TrimSpace(spec.Column)

		partitions := make(map[string][]int)
		var partOrder []string
		for idx, r := range rows {
			var parts []string
			for _, pCol := range spec.PartitionBy {
				parts = append(parts, pCol+"="+storeValToString(r[pCol]))
			}
			pk := strings.Join(parts, "|")
			if _, exists := partitions[pk]; !exists {
				partOrder = append(partOrder, pk)
			}
			partitions[pk] = append(partitions[pk], idx)
		}

		for _, pk := range partOrder {
			indices := partitions[pk]
			if ordCol := strings.TrimSpace(spec.OrderBy); ordCol != "" {
				sort.SliceStable(indices, func(i, j int) bool {
					cmp := compareStoreValues(rows[indices[i]][ordCol], rows[indices[j]][ordCol])
					if spec.OrderDesc {
						return cmp > 0
					}
					return cmp < 0
				})
			}
			var partTotal float64
			if fn == "pct_of_total" {
				for _, rIdx := range indices {
					if fv, ok := storeValToFloat(rows[rIdx][col]); ok {
						partTotal += fv
					}
				}
			}
			var runSum float64
			var runCount int64
			var curRank, denseRank int64
			for pos, rIdx := range indices {
				row := rows[rIdx]
				curVal, _ := storeValToFloat(row[col])
				switch fn {
				case "row_number":
					row[alias] = int64(pos + 1)
				case "rank":
					if pos == 0 {
						curRank = 1
					} else if ordCol := strings.TrimSpace(spec.OrderBy); ordCol == "" || compareStoreValues(row[ordCol], rows[indices[pos-1]][ordCol]) != 0 {
						curRank = int64(pos + 1)
					}
					row[alias] = curRank
				case "dense_rank":
					if pos == 0 {
						denseRank = 1
					} else if ordCol := strings.TrimSpace(spec.OrderBy); ordCol == "" || compareStoreValues(row[ordCol], rows[indices[pos-1]][ordCol]) != 0 {
						denseRank++
					}
					row[alias] = denseRank
				case "lag":
					off := spec.Offset
					if off <= 0 {
						off = 1
					}
					if pos-off >= 0 {
						row[alias] = rows[indices[pos-off]][col]
					} else {
						row[alias] = spec.Default
					}
				case "lead":
					off := spec.Offset
					if off <= 0 {
						off = 1
					}
					if pos+off < len(indices) {
						row[alias] = rows[indices[pos+off]][col]
					} else {
						row[alias] = spec.Default
					}
				case "running_sum", "cumulative_sum":
					runSum += curVal
					row[alias] = math.Round(runSum*1e6) / 1e6
				case "running_avg":
					runSum += curVal
					runCount++
					row[alias] = math.Round((runSum/float64(runCount))*1e6) / 1e6
				case "moving_avg":
					frame := spec.FrameSize
					if frame <= 0 {
						frame = 3
					}
					startPos := pos - frame + 1
					if startPos < 0 {
						startPos = 0
					}
					var fSum float64
					var fCnt int
					for k := startPos; k <= pos; k++ {
						if fv, ok := storeValToFloat(rows[indices[k]][col]); ok {
							fSum += fv
							fCnt++
						}
					}
					if fCnt == 0 {
						row[alias] = 0.0
					} else {
						row[alias] = math.Round((fSum/float64(fCnt))*1e6) / 1e6
					}
				case "delta":
					if pos == 0 {
						row[alias] = 0.0
					} else {
						prevVal, _ := storeValToFloat(rows[indices[pos-1]][col])
						row[alias] = math.Round((curVal-prevVal)*1e6) / 1e6
					}
				case "pct_change":
					if pos == 0 {
						row[alias] = 0.0
					} else {
						prevVal, _ := storeValToFloat(rows[indices[pos-1]][col])
						if prevVal == 0 {
							row[alias] = 0.0
						} else {
							row[alias] = math.Round(((curVal-prevVal)/math.Abs(prevVal))*100.0*1e6) / 1e6
						}
					}
				case "pct_of_total":
					if partTotal == 0 {
						row[alias] = 0.0
					} else {
						row[alias] = math.Round((curVal/partTotal)*100.0*1e6) / 1e6
					}
				}
			}
		}
	}
}

func storeValToString(v any) string {
	if v == nil {
		return ""
	}
	switch tv := v.(type) {
	case string:
		return tv
	case time.Time:
		return tv.UTC().Format(time.RFC3339Nano)
	default:
		return strconv.FormatFloat(0, 'f', 0, 64)[:0] + toStringAny(v)
	}
}

func toStringAny(v any) string {
	switch tv := v.(type) {
	case string:
		return tv
	case int:
		return strconv.Itoa(tv)
	case int64:
		return strconv.FormatInt(tv, 10)
	case float64:
		return strconv.FormatFloat(tv, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(tv)
	default:
		return ""
	}
}

func storeValToFloat(v any) (float64, bool) {
	switch tv := v.(type) {
	case float64:
		return tv, true
	case float32:
		return float64(tv), true
	case int:
		return float64(tv), true
	case int64:
		return float64(tv), true
	case int32:
		return float64(tv), true
	case uint:
		return float64(tv), true
	case uint64:
		return float64(tv), true
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(tv), 64)
		return f, err == nil
	}
	return 0, false
}

func storeValToTimestampNano(v any) (int64, bool) {
	switch tv := v.(type) {
	case time.Time:
		if tv.IsZero() {
			return 0, false
		}
		return tv.UTC().UnixNano(), true
	case string:
		clean := strings.TrimSpace(tv)
		for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02 15:04:05", "2006-01-02"} {
			if t, err := time.Parse(layout, clean); err == nil {
				return t.UTC().UnixNano(), true
			}
		}
	case int64:
		return tv, true
	}
	return 0, false
}

func storeTruncateTimeBucket(unixNano int64, interval string) (string, int64) {
	t := time.Unix(0, unixNano).UTC()
	var bt time.Time
	switch strings.ToLower(strings.TrimSpace(interval)) {
	case "minute", "1m", "m":
		bt = t.Truncate(time.Minute)
	case "5m":
		bt = t.Truncate(5 * time.Minute)
	case "15m":
		bt = t.Truncate(15 * time.Minute)
	case "hour", "1h", "h":
		bt = t.Truncate(time.Hour)
	case "day", "1d", "d":
		bt = time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
	case "month", "1mo", "mo":
		bt = time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, time.UTC)
	case "year", "1y", "y":
		bt = time.Date(t.Year(), 1, 1, 0, 0, 0, 0, time.UTC)
	default:
		bt = t.Truncate(time.Hour)
	}
	return bt.Format(time.RFC3339), bt.UnixNano()
}

func compareStoreValues(a, b any) int {
	fa, okA := storeValToFloat(a)
	fb, okB := storeValToFloat(b)
	if okA && okB {
		if fa < fb {
			return -1
		}
		if fa > fb {
			return 1
		}
		return 0
	}
	sa := storeValToString(a)
	sb := storeValToString(b)
	if sa < sb {
		return -1
	}
	if sa > sb {
		return 1
	}
	return 0
}
