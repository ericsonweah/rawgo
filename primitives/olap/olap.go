package olap

import (
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// Version is the semantic version of RawGo's standalone columnar OLAP primitive.
const Version = "v0.2.0"

var (
	ErrTableNotFound = errors.New("olap: table not found")
	ErrInvalidQuery  = errors.New("olap: invalid OLAP query specification")
)

// Row represents a logical record mapped by column name.
type Row map[string]any

// ColumnStats holds HyperLogLog-style distinct cardinality (NDV), min/max bounds, and equi-depth histogram buckets.
type ColumnStats struct {
	ColumnName string    `json:"column_name"`
	Distinct   int       `json:"distinct"`
	NullCount  int       `json:"null_count"`
	MinNumeric float64   `json:"min_numeric,omitempty"`
	MaxNumeric float64   `json:"max_numeric,omitempty"`
	Histogram  []float64 `json:"histogram,omitempty"` // 4-bucket quantile boundaries
}

// TableStats summarizes row count and per-column statistics for Cost-Based Optimization (CBO).
type TableStats struct {
	TableName string                 `json:"table_name"`
	RowCount  int                    `json:"row_count"`
	Columns   map[string]ColumnStats `json:"columns"`
}

// ColumnVector stores a single column in contiguous columnar arrays for vectorized execution.
type ColumnVector struct {
	Name    string
	Floats  []float64
	Strings []string
	IsNumeric []bool
}

// VectorBatch holds a columnar batch of rows and an active selection vector of row indices.
type VectorBatch struct {
	RowCount  int
	Selection []int
	Columns   map[string]*ColumnVector
}

// NewVectorBatch converts row-oriented records into a columnar VectorBatch.
func NewVectorBatch(rows []Row) *VectorBatch {
	vb := &VectorBatch{
		RowCount:  len(rows),
		Selection: make([]int, len(rows)),
		Columns:   make(map[string]*ColumnVector),
	}
	for i := range rows {
		vb.Selection[i] = i
	}
	colSet := make(map[string]struct{})
	for _, r := range rows {
		for k := range r {
			colSet[k] = struct{}{}
		}
	}
	for col := range colSet {
		cv := &ColumnVector{
			Name:      col,
			Floats:    make([]float64, len(rows)),
			Strings:   make([]string, len(rows)),
			IsNumeric: make([]bool, len(rows)),
		}
		for i, r := range rows {
			v := r[col]
			if num, ok := toFloat(v); ok {
				cv.Floats[i] = num
				cv.IsNumeric[i] = true
				cv.Strings[i] = strconv.FormatFloat(num, 'f', -1, 64)
			} else if v != nil {
				cv.Strings[i] = fmt.Sprintf("%v", v)
			}
		}
		vb.Columns[col] = cv
	}
	return vb
}

// ToRows materializes the active Selection indices of a VectorBatch back into []Row.
func (vb *VectorBatch) ToRows() []Row {
	out := make([]Row, 0, len(vb.Selection))
	for _, idx := range vb.Selection {
		r := make(Row, len(vb.Columns))
		for col, cv := range vb.Columns {
			if cv.IsNumeric[idx] {
				r[col] = cv.Floats[idx]
			} else {
				r[col] = cv.Strings[idx]
			}
		}
		out = append(out, r)
	}
	return out
}

func toFloat(v any) (float64, bool) {
	switch val := v.(type) {
	case float64:
		return val, true
	case float32:
		return float64(val), true
	case int:
		return float64(val), true
	case int64:
		return float64(val), true
	case int32:
		return float64(val), true
	case uint64:
		return float64(val), true
	case string:
		if f, err := strconv.ParseFloat(strings.TrimSpace(val), 64); err == nil {
			return f, true
		}
	}
	return 0, false
}

// ============================================================================
// 1. Declarative OLAP Query Specification & Cost-Based Optimizer (CBO)
// ============================================================================

// Predicate represents a filter condition (`col op value`).
type Predicate struct {
	Table  string `json:"table,omitempty"` // optional table qualifier for pushdown
	Column string `json:"column"`
	Op     string `json:"op"` // "=", "!=", ">", ">=", "<", "<="
	Value  any    `json:"value"`
}

// JoinClause specifies an equi-join between the primary table and a joined table.
type JoinClause struct {
	RightTable string `json:"right_table"`
	LeftCol    string `json:"left_col"`
	RightCol   string `json:"right_col"`
	JoinType   string `json:"join_type"` // "INNER" or "LEFT"
}

// AggSpec defines an aggregate function over a column.
type AggSpec struct {
	Func  string `json:"func"`  // "SUM", "COUNT", "AVG", "MIN", "MAX"
	Column string `json:"column"`
	Alias string `json:"alias"`
}

// GroupByMode controls standard grouping vs hierarchical ROLLUP or power-set CUBE.
type GroupByMode string

const (
	GroupStandard GroupByMode = "STANDARD"
	GroupRollup   GroupByMode = "ROLLUP"
	GroupCube     GroupByMode = "CUBE"
)

// WindowFuncSpec defines an analytical window function (`OVER (PARTITION BY ... ORDER BY ...)`).
type WindowFuncSpec struct {
	Func        string   `json:"func"`   // "ROW_NUMBER", "RANK", "DENSE_RANK", "LAG", "LEAD", "SUM"
	Column      string   `json:"column,omitempty"`
	LagOffset   int      `json:"lag_offset,omitempty"`
	PartitionBy []string `json:"partition_by,omitempty"`
	OrderBy     string   `json:"order_by"`
	OrderDesc   bool     `json:"order_desc,omitempty"`
	Alias       string   `json:"alias"`
}

// QuerySpec defines an analytical OLAP query.
type QuerySpec struct {
	FromTable   string           `json:"from_table"`
	Joins       []JoinClause     `json:"joins,omitempty"`
	Where       []Predicate      `json:"where,omitempty"`
	GroupBy     []string         `json:"group_by,omitempty"`
	GroupMode   GroupByMode      `json:"group_mode,omitempty"`
	Aggregates  []AggSpec        `json:"aggregates,omitempty"`
	Windows     []WindowFuncSpec `json:"windows,omitempty"`
	OrderBy     string           `json:"order_by,omitempty"`
	OrderDesc   bool             `json:"order_desc,omitempty"`
	Limit       int              `json:"limit,omitempty"`
}

// PhysicalPlan describes the cost-optimized execution plan produced by the CBO.
type PhysicalPlan struct {
	PushedPredicates map[string][]Predicate `json:"pushed_predicates"`
	JoinOrder        []JoinClause           `json:"join_order"`
	BuildSideTables  map[string]string      `json:"build_side_tables"` // joinRightTable -> chosen hash-build table
	EstimatedRows    int                    `json:"estimated_rows"`
	EstimatedCost    float64                `json:"estimated_cost"`
	Explanation      []string               `json:"explanation"`
}

// Engine is a concurrency-safe Columnar OLAP Engine with table statistics, CBO planner, and vectorized execution.
type Engine struct {
	mu      sync.RWMutex
	tables  map[string][]Row
	batches map[string]*VectorBatch
	stats   map[string]TableStats
}

// NewEngine creates a new OLAP Engine.
func NewEngine() *Engine {
	return &Engine{
		tables:  make(map[string][]Row),
		batches: make(map[string]*VectorBatch),
		stats:   make(map[string]TableStats),
	}
}

// LoadTable loads or replaces rows for tableName and computes fresh CBO statistics and cached VectorBatch columns.
func (e *Engine) LoadTable(tableName string, rows []Row) TableStats {
	tableName = strings.TrimSpace(tableName)
	copied := make([]Row, len(rows))
	for i, r := range rows {
		c := make(Row, len(r))
		for k, v := range r {
			c[k] = v
		}
		copied[i] = c
	}
	st := computeTableStats(tableName, copied)
	vb := NewVectorBatch(copied)

	e.mu.Lock()
	if e.tables == nil {
		e.tables = make(map[string][]Row)
	}
	if e.batches == nil {
		e.batches = make(map[string]*VectorBatch)
	}
	if e.stats == nil {
		e.stats = make(map[string]TableStats)
	}
	e.tables[tableName] = copied
	e.batches[tableName] = vb
	e.stats[tableName] = st
	e.mu.Unlock()
	return st
}

func computeTableStats(tableName string, rows []Row) TableStats {
	colDistinct := make(map[string]map[string]struct{})
	colNums := make(map[string][]float64)
	colNulls := make(map[string]int)

	for _, r := range rows {
		for k, v := range r {
			if v == nil {
				colNulls[k]++
				continue
			}
			if colDistinct[k] == nil {
				colDistinct[k] = make(map[string]struct{})
			}
			colDistinct[k][fmt.Sprintf("%v", v)] = struct{}{}
			if f, ok := toFloat(v); ok {
				colNums[k] = append(colNums[k], f)
			}
		}
	}

	cols := make(map[string]ColumnStats, len(colDistinct))
	for col, set := range colDistinct {
		cs := ColumnStats{
			ColumnName: col,
			Distinct:   len(set),
			NullCount:  colNulls[col],
		}
		if nums := colNums[col]; len(nums) > 0 {
			sort.Float64s(nums)
			cs.MinNumeric = nums[0]
			cs.MaxNumeric = nums[len(nums)-1]
			cs.Histogram = []float64{
				nums[0],
				nums[len(nums)/4],
				nums[len(nums)/2],
				nums[(3*len(nums))/4],
				nums[len(nums)-1],
			}
		}
		cols[col] = cs
	}

	return TableStats{
		TableName: tableName,
		RowCount:  len(rows),
		Columns:   cols,
	}
}

// GetTableStats returns the computed CBO statistics for tableName.
func (e *Engine) GetTableStats(tableName string) (TableStats, bool) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	st, ok := e.stats[strings.TrimSpace(tableName)]
	return st, ok
}

func estimateSelectivity(st TableStats, preds []Predicate) float64 {
	sel := 1.0
	for _, p := range preds {
		cs, ok := st.Columns[p.Column]
		if !ok || cs.Distinct <= 0 {
			sel *= 0.5
			continue
		}
		switch p.Op {
		case "=":
			sel *= 1.0 / float64(cs.Distinct)
		case "!=":
			sel *= float64(cs.Distinct-1) / float64(cs.Distinct)
		case ">", ">=", "<", "<=":
			if f, ok := toFloat(p.Value); ok && cs.MaxNumeric > cs.MinNumeric {
				ratio := (f - cs.MinNumeric) / (cs.MaxNumeric - cs.MinNumeric)
				if ratio < 0.05 {
					ratio = 0.05
				} else if ratio > 0.95 {
					ratio = 0.95
				}
				if strings.HasPrefix(p.Op, ">") {
					sel *= (1.0 - ratio)
				} else {
					sel *= ratio
				}
			} else {
				sel *= 0.33
			}
		}
	}
	return sel
}

// Optimize constructs a cost-based PhysicalPlan with predicate pushdown and join reordering.
func (e *Engine) Optimize(q QuerySpec) (PhysicalPlan, error) {
	if strings.TrimSpace(q.FromTable) == "" {
		return PhysicalPlan{}, ErrInvalidQuery
	}
	if q.GroupMode == GroupCube && len(q.GroupBy) > 20 {
		return PhysicalPlan{}, fmt.Errorf("%w: CUBE supports at most 20 dimensions, got %d", ErrInvalidQuery, len(q.GroupBy))
	}
	e.mu.RLock()
	defer e.mu.RUnlock()

	baseStats, ok := e.stats[q.FromTable]
	if !ok {
		return PhysicalPlan{}, fmt.Errorf("%w: %s", ErrTableNotFound, q.FromTable)
	}

	pushed := make(map[string][]Predicate)
	var remaining []Predicate
	for _, p := range q.Where {
		targetTable := strings.TrimSpace(p.Table)
		if targetTable == "" {
			// Infer table ownership from column stats
			if _, inBase := baseStats.Columns[p.Column]; inBase {
				targetTable = q.FromTable
			} else {
				for _, j := range q.Joins {
					if jSt, exists := e.stats[j.RightTable]; exists {
						if _, inRight := jSt.Columns[p.Column]; inRight {
							targetTable = j.RightTable
							break
						}
					}
				}
			}
		}
		if targetTable != "" {
			pushed[targetTable] = append(pushed[targetTable], p)
		} else {
			remaining = append(remaining, p)
		}
	}
	if len(remaining) > 0 {
		pushed["*"] = remaining
	}

	baseCard := math.Max(1, float64(baseStats.RowCount)*estimateSelectivity(baseStats, pushed[q.FromTable]))

	// Reorder joins by estimated filtered cardinality ascending (smallest filtered relation joined first)
	joinsCopy := make([]JoinClause, len(q.Joins))
	copy(joinsCopy, q.Joins)
	sort.SliceStable(joinsCopy, func(i, j int) bool {
		stI := e.stats[joinsCopy[i].RightTable]
		stJ := e.stats[joinsCopy[j].RightTable]
		cardI := float64(stI.RowCount) * estimateSelectivity(stI, pushed[joinsCopy[i].RightTable])
		cardJ := float64(stJ.RowCount) * estimateSelectivity(stJ, pushed[joinsCopy[j].RightTable])
		return cardI < cardJ
	})

	buildSides := make(map[string]string)
	var explanation []string
	explanation = append(explanation, fmt.Sprintf("VectorScan(%s, pushed_filters=%d, est_rows=%.0f)",
		q.FromTable, len(pushed[q.FromTable]), baseCard))

	totalCost := baseCard
	runningCard := baseCard
	for _, j := range joinsCopy {
		rSt := e.stats[j.RightTable]
		rCard := math.Max(1, float64(rSt.RowCount)*estimateSelectivity(rSt, pushed[j.RightTable]))
		buildSide := j.RightTable
		if runningCard < rCard {
			buildSide = q.FromTable
		}
		buildSides[j.RightTable] = buildSide
		totalCost += runningCard + rCard
		explanation = append(explanation, fmt.Sprintf("VectorHashJoin(right=%s, build=%s, est_right_rows=%.0f)",
			j.RightTable, buildSide, rCard))
	}

	if len(q.GroupBy) > 0 || len(q.Aggregates) > 0 {
		mode := q.GroupMode
		if mode == "" {
			mode = GroupStandard
		}
		explanation = append(explanation, fmt.Sprintf("VectorHashAggregate(mode=%s, keys=%v)", mode, q.GroupBy))
	}
	if len(q.Windows) > 0 {
		explanation = append(explanation, fmt.Sprintf("VectorWindowEval(funcs=%d)", len(q.Windows)))
	}

	return PhysicalPlan{
		PushedPredicates: pushed,
		JoinOrder:        joinsCopy,
		BuildSideTables:  buildSides,
		EstimatedRows:    int(math.Round(runningCard)),
		EstimatedCost:    totalCost,
		Explanation:      explanation,
	}, nil
}

// ============================================================================
// 2. Vectorized Execution Engine (Scan, Filter, HashJoin, Rollup/Cube, Windows)
// ============================================================================

// Execute optimizes and executes QuerySpec using vectorized batches, returning the result rows and PhysicalPlan.
func (e *Engine) Execute(q QuerySpec) ([]Row, PhysicalPlan, error) {
	plan, err := e.Optimize(q)
	if err != nil {
		return nil, PhysicalPlan{}, err
	}

	e.mu.RLock()
	baseRows, ok := e.tables[q.FromTable]
	if !ok {
		e.mu.RUnlock()
		return nil, PhysicalPlan{}, fmt.Errorf("%w: %s", ErrTableNotFound, q.FromTable)
	}
	baseCached := e.batches[q.FromTable]
	type tableSnap struct {
		rows  []Row
		batch *VectorBatch
	}
	joinSnaps := make(map[string]tableSnap, len(plan.JoinOrder))
	for _, j := range plan.JoinOrder {
		jt, exists := e.tables[j.RightTable]
		if !exists {
			e.mu.RUnlock()
			return nil, PhysicalPlan{}, fmt.Errorf("%w: %s", ErrTableNotFound, j.RightTable)
		}
		joinSnaps[j.RightTable] = tableSnap{
			rows:  jt,
			batch: e.batches[j.RightTable],
		}
	}
	e.mu.RUnlock()

	// 1. Vectorized scan & pushed filter on base table using pre-cached columnar VectorBatch
	batch := viewOrBuildVectorBatch(baseCached, baseRows)
	applyVectorPredicates(batch, plan.PushedPredicates[q.FromTable])
	currentRows := batch.ToRows()

	// 2. Execute cost-ordered hash joins with pushed filters on right tables
	for _, j := range plan.JoinOrder {
		snap := joinSnaps[j.RightTable]
		rBatch := viewOrBuildVectorBatch(snap.batch, snap.rows)
		applyVectorPredicates(rBatch, plan.PushedPredicates[j.RightTable])
		rRows := rBatch.ToRows()
		currentRows = executeHashJoin(currentRows, rRows, j)
	}

	// 3. Apply any residual multi-table predicates
	if residual := plan.PushedPredicates["*"]; len(residual) > 0 {
		resBatch := NewVectorBatch(currentRows)
		applyVectorPredicates(resBatch, residual)
		currentRows = resBatch.ToRows()
	}

	// 4. Execute GROUP BY (Standard, WITH ROLLUP, or WITH CUBE)
	if len(q.GroupBy) > 0 || len(q.Aggregates) > 0 {
		currentRows = executeGroupBy(currentRows, q.GroupBy, q.GroupMode, q.Aggregates)
	}

	// 5. Execute analytical window functions OVER (PARTITION BY ... ORDER BY ...)
	if len(q.Windows) > 0 {
		currentRows = executeWindowFunctions(currentRows, q.Windows)
	}

	// 6. Final ORDER BY & LIMIT
	if strings.TrimSpace(q.OrderBy) != "" {
		sortRowsByColumn(currentRows, q.OrderBy, q.OrderDesc)
	}
	if q.Limit > 0 && len(currentRows) > q.Limit {
		currentRows = currentRows[:q.Limit]
	}

	return currentRows, plan, nil
}

func viewOrBuildVectorBatch(cached *VectorBatch, rows []Row) *VectorBatch {
	if cached == nil {
		return NewVectorBatch(rows)
	}
	return &VectorBatch{
		RowCount:  cached.RowCount,
		Selection: cached.Selection,
		Columns:   cached.Columns,
	}
}

func formatScalarString(v any) string {
	switch val := v.(type) {
	case nil:
		return "<nil>"
	case string:
		return val
	case float64:
		return strconv.FormatFloat(val, 'g', -1, 64)
	case float32:
		return strconv.FormatFloat(float64(val), 'g', -1, 32)
	case int:
		return strconv.Itoa(val)
	case int64:
		return strconv.FormatInt(val, 10)
	case int32:
		return strconv.FormatInt(int64(val), 10)
	case uint64:
		return strconv.FormatUint(val, 10)
	case bool:
		if val {
			return "true"
		}
		return "false"
	default:
		return fmt.Sprintf("%v", val)
	}
}

func appendTypedKey(dst []byte, v any) []byte {
	switch val := v.(type) {
	case nil:
		return append(dst, 0)
	case string:
		dst = append(dst, 's')
		dst = strconv.AppendInt(dst, int64(len(val)), 10)
		dst = append(dst, ':')
		return append(dst, val...)
	case float64:
		if math.IsNaN(val) {
			return append(dst, 'f', 'N', 'a', 'N', ';')
		}
		if val == 0 {
			val = 0
		}
		if i := int64(val); float64(i) == val {
			dst = append(dst, 'n')
			dst = strconv.AppendInt(dst, i, 10)
			return append(dst, ';')
		}
		dst = append(dst, 'f')
		dst = strconv.AppendFloat(dst, val, 'g', -1, 64)
		return append(dst, ';')
	case float32:
		f := float64(val)
		if math.IsNaN(f) {
			return append(dst, 'f', 'N', 'a', 'N', ';')
		}
		if f == 0 {
			f = 0
		}
		if i := int64(f); float64(i) == f {
			dst = append(dst, 'n')
			dst = strconv.AppendInt(dst, i, 10)
			return append(dst, ';')
		}
		dst = append(dst, 'f')
		dst = strconv.AppendFloat(dst, f, 'g', -1, 64)
		return append(dst, ';')
	case int:
		dst = append(dst, 'n')
		dst = strconv.AppendInt(dst, int64(val), 10)
		return append(dst, ';')
	case int64:
		dst = append(dst, 'n')
		dst = strconv.AppendInt(dst, val, 10)
		return append(dst, ';')
	case int32:
		dst = append(dst, 'n')
		dst = strconv.AppendInt(dst, int64(val), 10)
		return append(dst, ';')
	case uint64:
		if val <= math.MaxInt64 {
			dst = append(dst, 'n')
			dst = strconv.AppendInt(dst, int64(val), 10)
			return append(dst, ';')
		}
		dst = append(dst, 'u')
		dst = strconv.AppendUint(dst, val, 10)
		return append(dst, ';')
	case uint:
		dst = append(dst, 'n')
		dst = strconv.AppendInt(dst, int64(val), 10)
		return append(dst, ';')
	case uint32:
		dst = append(dst, 'n')
		dst = strconv.AppendInt(dst, int64(val), 10)
		return append(dst, ';')
	case bool:
		if val {
			return append(dst, 'b', '1')
		}
		return append(dst, 'b', '0')
	default:
		s := fmt.Sprintf("%v", val)
		dst = append(dst, 'v')
		dst = strconv.AppendInt(dst, int64(len(s)), 10)
		dst = append(dst, ':')
		return append(dst, s...)
	}
}

func applyVectorPredicates(vb *VectorBatch, preds []Predicate) {
	if len(preds) == 0 || len(vb.Selection) == 0 {
		return
	}
	for _, p := range preds {
		cv, ok := vb.Columns[p.Column]
		if !ok {
			vb.Selection = nil
			return
		}
		pNum, pIsNum := toFloat(p.Value)
		pStr := formatScalarString(p.Value)

		var kept []int
		for _, idx := range vb.Selection {
			match := false
			if pIsNum && cv.IsNumeric[idx] {
				val := cv.Floats[idx]
				switch p.Op {
				case "=":
					match = val == pNum
				case "!=":
					match = val != pNum
				case ">":
					match = val > pNum
				case ">=":
					match = val >= pNum
				case "<":
					match = val < pNum
				case "<=":
					match = val <= pNum
				}
			} else {
				val := cv.Strings[idx]
				switch p.Op {
				case "=":
					match = val == pStr
				case "!=":
					match = val != pStr
				case ">":
					match = val > pStr
				case ">=":
					match = val >= pStr
				case "<":
					match = val < pStr
				case "<=":
					match = val <= pStr
				}
			}
			if match {
				kept = append(kept, idx)
			}
		}
		vb.Selection = kept
	}
}

func executeHashJoin(leftRows, rightRows []Row, j JoinClause) []Row {
	hashTable := make(map[string][]Row, len(rightRows))
	var keyBuf [256]byte
	for _, rr := range rightRows {
		kb := appendTypedKey(keyBuf[:0], rr[j.RightCol])
		matches, exists := hashTable[string(kb)]
		if !exists {
			hashTable[string(kb)] = []Row{rr}
		} else {
			hashTable[string(kb)] = append(matches, rr)
		}
	}

	isLeftJoin := strings.EqualFold(j.JoinType, "LEFT")
	joined := make([]Row, 0, len(leftRows))
	for _, lr := range leftRows {
		kb := appendTypedKey(keyBuf[:0], lr[j.LeftCol])
		matches := hashTable[string(kb)]
		if len(matches) == 0 {
			if isLeftJoin {
				merged := make(Row, len(lr))
				for k, v := range lr {
					merged[k] = v
				}
				joined = append(joined, merged)
			}
			continue
		}
		for _, rr := range matches {
			merged := make(Row, len(lr)+len(rr))
			for k, v := range lr {
				merged[k] = v
			}
			for k, v := range rr {
				if _, exists := merged[k]; !exists {
					merged[k] = v
				}
			}
			joined = append(joined, merged)
		}
	}
	return joined
}

func groupingSets(keys []string, mode GroupByMode) [][]string {
	switch mode {
	case GroupRollup:
		// Prefix hierarchy: [k1, k2, ..., kn], [k1, ..., kn-1], ..., []
		sets := make([][]string, 0, len(keys)+1)
		for l := len(keys); l >= 0; l-- {
			cp := make([]string, l)
			copy(cp, keys[:l])
			sets = append(sets, cp)
		}
		return sets
	case GroupCube:
		// Full power set 2^k
		total := 1 << len(keys)
		sets := make([][]string, 0, total)
		for mask := total - 1; mask >= 0; mask-- {
			var sub []string
			for i, k := range keys {
				if (mask & (1 << i)) != 0 {
					sub = append(sub, k)
				}
			}
			sets = append(sets, sub)
		}
		return sets
	default:
		return [][]string{keys}
	}
}

type streamingAggAccum struct {
	count  int64
	sum    float64
	min    any
	max    any
	minNum float64
	maxNum float64
	hasVal bool
}

func executeGroupBy(rows []Row, keys []string, mode GroupByMode, aggs []AggSpec) []Row {
	gSets := groupingSets(keys, mode)
	var out []Row

	type preparedAgg struct {
		fn      string
		col     string
		alias   string
		isCount bool
	}
	prepAggs := make([]preparedAgg, len(aggs))
	for i, ag := range aggs {
		fn := strings.ToUpper(strings.TrimSpace(ag.Func))
		alias := ag.Alias
		if alias == "" {
			alias = strings.ToLower(ag.Func) + "_" + ag.Column
		}
		prepAggs[i] = preparedAgg{
			fn:      fn,
			col:     ag.Column,
			alias:   alias,
			isCount: fn == "COUNT",
		}
	}

	var keyBuf [256]byte

	for _, activeKeys := range gSets {
		activeSet := make(map[string]bool, len(activeKeys))
		for _, k := range activeKeys {
			activeSet[k] = true
		}

		type groupBucket struct {
			keyVals  map[string]any
			rowCount int64
			accums   []streamingAggAccum
		}
		buckets := make(map[string]*groupBucket)
		var order []string

		for _, r := range rows {
			kb := keyBuf[:0]
			for _, k := range activeKeys {
				kb = appendTypedKey(kb, r[k])
			}
			b, exists := buckets[string(kb)]
			if !exists {
				kv := make(map[string]any, len(keys))
				for _, k := range keys {
					if activeSet[k] {
						kv[k] = r[k]
					} else {
						kv[k] = "ALL"
					}
				}
				bKey := string(kb)
				b = &groupBucket{
					keyVals: kv,
					accums:  make([]streamingAggAccum, len(prepAggs)),
				}
				buckets[bKey] = b
				order = append(order, bKey)
			}
			b.rowCount++
			for i := range prepAggs {
				pa := &prepAggs[i]
				if pa.isCount {
					b.accums[i].count++
					continue
				}
				if v, ok := toFloat(r[pa.col]); ok {
					acc := &b.accums[i]
					acc.count++
					acc.sum += v
					if !acc.hasVal {
						acc.minNum = v
						acc.maxNum = v
						acc.min = v
						acc.max = v
						acc.hasVal = true
					} else {
						if v < acc.minNum {
							acc.minNum = v
							acc.min = v
						}
						if v > acc.maxNum {
							acc.maxNum = v
							acc.max = v
						}
					}
				}
			}
		}
		sort.Strings(order)

		for _, bKey := range order {
			b := buckets[bKey]
			res := make(Row, len(keys)+len(prepAggs))
			for k, v := range b.keyVals {
				res[k] = v
			}
			for i := range prepAggs {
				pa := &prepAggs[i]
				if pa.isCount {
					res[pa.alias] = float64(b.rowCount)
					continue
				}
				acc := &b.accums[i]
				if !acc.hasVal || acc.count == 0 {
					res[pa.alias] = 0.0
					continue
				}
				switch pa.fn {
				case "SUM":
					res[pa.alias] = acc.sum
				case "AVG":
					res[pa.alias] = acc.sum / float64(acc.count)
				case "MIN":
					res[pa.alias] = acc.minNum
				case "MAX":
					res[pa.alias] = acc.maxNum
				default:
					res[pa.alias] = acc.sum
				}
			}
			out = append(out, res)
		}
	}
	return out
}

func executeWindowFunctions(rows []Row, specs []WindowFuncSpec) []Row {
	for _, w := range specs {
		alias := w.Alias
		if alias == "" {
			alias = strings.ToLower(w.Func)
		}

		// Partition rows
		partitions := make(map[string][]Row)
		var partOrder []string
		for _, r := range rows {
			var pKey strings.Builder
			for _, pk := range w.PartitionBy {
				pKey.WriteString(fmt.Sprintf("%v|", r[pk]))
			}
			k := pKey.String()
			if _, exists := partitions[k]; !exists {
				partOrder = append(partOrder, k)
			}
			partitions[k] = append(partitions[k], r)
		}
		sort.Strings(partOrder)

		var nextRows []Row
		for _, pk := range partOrder {
			pRows := partitions[pk]
			if w.OrderBy != "" {
				sortRowsByColumn(pRows, w.OrderBy, w.OrderDesc)
			}

			fn := strings.ToUpper(strings.TrimSpace(w.Func))
			offset := w.LagOffset
			if offset <= 0 {
				offset = 1
			}

			var runningSum float64
			currentRank := 1
			denseRank := 1
			for i, r := range pRows {
				if i > 0 && w.OrderBy != "" {
					prev := fmt.Sprintf("%v", pRows[i-1][w.OrderBy])
					curr := fmt.Sprintf("%v", r[w.OrderBy])
					if prev != curr {
						currentRank = i + 1
						denseRank++
					}
				}
				switch fn {
				case "ROW_NUMBER":
					r[alias] = float64(i + 1)
				case "RANK":
					r[alias] = float64(currentRank)
				case "DENSE_RANK":
					r[alias] = float64(denseRank)
				case "LAG":
					if i-offset >= 0 {
						r[alias] = pRows[i-offset][w.Column]
					} else {
						r[alias] = nil
					}
				case "LEAD":
					if i+offset < len(pRows) {
						r[alias] = pRows[i+offset][w.Column]
					} else {
						r[alias] = nil
					}
				case "SUM":
					if v, ok := toFloat(r[w.Column]); ok {
						runningSum += v
					}
					r[alias] = runningSum
				}
				nextRows = append(nextRows, r)
			}
		}
		rows = nextRows
	}
	return rows
}

func sortRowsByColumn(rows []Row, col string, desc bool) {
	sort.SliceStable(rows, func(i, j int) bool {
		fi, okI := toFloat(rows[i][col])
		fj, okJ := toFloat(rows[j][col])
		if okI && okJ {
			if desc {
				return fi > fj
			}
			return fi < fj
		}
		si := fmt.Sprintf("%v", rows[i][col])
		sj := fmt.Sprintf("%v", rows[j][col])
		if desc {
			return si > sj
		}
		return si < sj
	})
}
