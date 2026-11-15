package sqlite

import (
	"context"
	"encoding/hex"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// NamedParam binds a positional (1-based) and/or named SQL parameter.
type NamedParam struct {
	Name    string
	Ordinal int
	Val     Value
}

type tableBinding struct {
	schema     *tableSchema // nil for subquery, view, or virtual/table-valued functions
	schemaName string
	tableName  string
	alias      string
	colNames   []string
	colIndex   map[string]int
	isFTS      bool
	isRTree    bool
}

type rowSlice struct {
	rowid        int64
	hasRowID     bool
	isNullRow    bool
	values       []Value
	fts          *ftsRowMeta
	coveredTS    *tableSchema
	coveredExprs map[string]Value
}

type evalRow struct {
	slices []rowSlice
}

type materializedCTE struct {
	name     string
	columns  []string
	colIndex map[string]int
	rows     [][]Value
}

type evalContext struct {
	ctx            context.Context
	engine         *Engine
	params         []NamedParam
	bindings       []tableBinding
	row            *evalRow
	groupRows      []*evalRow
	excluded       map[string]Value            // lowercase col -> Value for ON CONFLICT DO UPDATE
	aliases        map[string]Value            // lowercase SELECT alias -> Value for HAVING / ORDER BY
	cteScope       map[string]*materializedCTE // lowercase CTE name -> materialized rows
	windowVals     map[*WindowExpr]Value       // precomputed window function values for current row
	grouping       *groupingEvalState          // active & masked grouping expressions for GROUPING SETS / ROLLUP / CUBE
	uncorrSubCache map[*SelectStmt]*QueryResult
}

func isAggregateFuncName(up string) bool {
	switch up {
	case "COUNT", "SUM", "TOTAL", "AVG", "MIN", "MAX", "GROUP_CONCAT", "STRING_AGG",
		"JSON_GROUP_ARRAY", "ARRAY_AGG", "JSON_GROUP_OBJECT",
		"PERCENTILE_CONT", "PERCENTILE_DISC", "MEDIAN", "MODE":
		return true
	default:
		return false
	}
}

func exprContainsAggregate(e Expr) bool {
	if e == nil {
		return false
	}
	switch n := e.(type) {
	case *FuncCallExpr:
		if isAggregateFuncName(n.Name) || n.Name == "GROUPING" {
			return true
		}
		for _, a := range n.Args {
			if exprContainsAggregate(a) {
				return true
			}
		}
		for _, wg := range n.WithinGroup {
			if exprContainsAggregate(wg.Expr) {
				return true
			}
		}
		return exprContainsAggregate(n.Filter)
	case *WindowExpr:
		if n.Func != nil {
			for _, a := range n.Func.Args {
				if exprContainsAggregate(a) {
					return true
				}
			}
		}
		if exprContainsAggregate(n.Filter) {
			return true
		}
		for _, pe := range n.Spec.PartitionBy {
			if exprContainsAggregate(pe) {
				return true
			}
		}
		for _, ob := range n.Spec.OrderBy {
			if exprContainsAggregate(ob.Expr) {
				return true
			}
		}
		if n.Spec.Frame != nil {
			if exprContainsAggregate(n.Spec.Frame.Start.Offset) || exprContainsAggregate(n.Spec.Frame.End.Offset) {
				return true
			}
		}
		return false
	case *UnaryExpr:
		return exprContainsAggregate(n.Expr)
	case *BinaryExpr:
		return exprContainsAggregate(n.Left) || exprContainsAggregate(n.Right)
	case *IsNullExpr:
		return exprContainsAggregate(n.Expr)
	case *BetweenExpr:
		return exprContainsAggregate(n.Expr) || exprContainsAggregate(n.Low) || exprContainsAggregate(n.High)
	case *InExpr:
		if exprContainsAggregate(n.Expr) {
			return true
		}
		for _, it := range n.List {
			if exprContainsAggregate(it) {
				return true
			}
		}
		return false
	case *RowValueExpr:
		for _, el := range n.Elems {
			if exprContainsAggregate(el) {
				return true
			}
		}
		return false
	case *LikeExpr:
		return exprContainsAggregate(n.Expr) || exprContainsAggregate(n.Pattern) || exprContainsAggregate(n.Escape)
	case *CaseExpr:
		if exprContainsAggregate(n.Operand) || exprContainsAggregate(n.Else) {
			return true
		}
		for _, w := range n.Whens {
			if exprContainsAggregate(w.Cond) || exprContainsAggregate(w.Then) {
				return true
			}
		}
		return false
	case *CastExpr:
		return exprContainsAggregate(n.Expr)
	case *MatchExpr:
		return exprContainsAggregate(n.Expr) || exprContainsAggregate(n.Pattern)
	case *RaiseExpr:
		return exprContainsAggregate(n.Message)
	default:
		return false
	}
}

func collectWindowExprs(e Expr, out *[]*WindowExpr) {
	if e == nil {
		return
	}
	switch n := e.(type) {
	case *WindowExpr:
		*out = append(*out, n)
	case *UnaryExpr:
		collectWindowExprs(n.Expr, out)
	case *BinaryExpr:
		collectWindowExprs(n.Left, out)
		collectWindowExprs(n.Right, out)
	case *IsNullExpr:
		collectWindowExprs(n.Expr, out)
	case *BetweenExpr:
		collectWindowExprs(n.Expr, out)
		collectWindowExprs(n.Low, out)
		collectWindowExprs(n.High, out)
	case *InExpr:
		collectWindowExprs(n.Expr, out)
		for _, it := range n.List {
			collectWindowExprs(it, out)
		}
	case *RowValueExpr:
		for _, el := range n.Elems {
			collectWindowExprs(el, out)
		}
	case *LikeExpr:
		collectWindowExprs(n.Expr, out)
		collectWindowExprs(n.Pattern, out)
		collectWindowExprs(n.Escape, out)
	case *MatchExpr:
		collectWindowExprs(n.Expr, out)
		collectWindowExprs(n.Pattern, out)
	case *RaiseExpr:
		collectWindowExprs(n.Message, out)
	case *FuncCallExpr:
		for _, a := range n.Args {
			collectWindowExprs(a, out)
		}
		for _, wg := range n.WithinGroup {
			collectWindowExprs(wg.Expr, out)
		}
		collectWindowExprs(n.Filter, out)
	case *CaseExpr:
		collectWindowExprs(n.Operand, out)
		for _, w := range n.Whens {
			collectWindowExprs(w.Cond, out)
			collectWindowExprs(w.Then, out)
		}
		collectWindowExprs(n.Else, out)
	case *CastExpr:
		collectWindowExprs(n.Expr, out)
	}
}

func (ec *evalContext) resolveParam(ph *PlaceholderExpr) (Value, error) {
	if ph.Name != "" {
		for _, p := range ec.params {
			if strings.EqualFold(p.Name, ph.Name) {
				return p.Val, nil
			}
		}
	}
	if ph.Index >= 1 && ph.Index <= len(ec.params) {
		return ec.params[ph.Index-1].Val, nil
	}
	for _, p := range ec.params {
		if p.Ordinal == ph.Index {
			return p.Val, nil
		}
	}
	return Value{}, fmt.Errorf("sqlite: missing parameter at index %d (%s)", ph.Index, ph.Name)
}

func isRowIDPseudoCol(low string) bool {
	return low == "rowid" || low == "_rowid_" || low == "oid"
}

func (ec *evalContext) resolveIdent(id *IdentExpr) (Value, ColumnAffinity, bool, error) {
	colLow := strings.ToLower(id.Name)

	// 1. excluded.col inside ON CONFLICT DO UPDATE
	if id.Schema == "" && strings.EqualFold(id.Table, "excluded") && ec.excluded != nil {
		if v, ok := ec.excluded[colLow]; ok {
			return v, AffinityBlob, true, nil
		}
		return Value{}, AffinityBlob, false, fmt.Errorf("%w: excluded.%s", ErrNoSuchColumn, id.Name)
	}

	// 1b. NEW.col and OLD.col inside trigger WHEN / body execution
	if id.Schema == "" && (strings.EqualFold(id.Table, "new") || strings.EqualFold(id.Table, "old")) {
		if sc := triggerScopeFromContext(ec.ctx); sc != nil {
			if strings.EqualFold(id.Table, "new") && sc.hasNew {
				if v, ok := sc.newCols[colLow]; ok {
					return v, AffinityBlob, true, nil
				}
				if isRowIDPseudoCol(colLow) && !sc.withoutRowID {
					if sc.hasNewRowID {
						return IntValue(sc.newRowID), AffinityInteger, true, nil
					}
					return NullValue(), AffinityInteger, true, nil
				}
				return Value{}, AffinityBlob, false, fmt.Errorf("%w: NEW.%s", ErrNoSuchColumn, id.Name)
			}
			if strings.EqualFold(id.Table, "old") && sc.hasOld {
				if v, ok := sc.oldCols[colLow]; ok {
					return v, AffinityBlob, true, nil
				}
				if isRowIDPseudoCol(colLow) && !sc.withoutRowID {
					if sc.hasOldRowID {
						return IntValue(sc.oldRowID), AffinityInteger, true, nil
					}
					return NullValue(), AffinityInteger, true, nil
				}
				return Value{}, AffinityBlob, false, fmt.Errorf("%w: OLD.%s", ErrNoSuchColumn, id.Name)
			}
		}
	}

	row := ec.row
	if row == nil && len(ec.groupRows) > 0 {
		row = ec.groupRows[0]
	}

	// 2. Qualified [schema.]table/alias lookup
	if id.Table != "" {
		tLow := strings.ToLower(id.Table)
		for bi, b := range ec.bindings {
			if id.Schema != "" && b.schemaName != "" && !strings.EqualFold(id.Schema, b.schemaName) {
				continue
			}
			matchAlias := id.Schema == "" && b.alias != "" && strings.ToLower(b.alias) == tLow
			matchTable := b.alias == "" && strings.ToLower(b.tableName) == tLow
			if !matchAlias && !matchTable && strings.ToLower(b.tableName) != tLow {
				continue
			}
			if ci, ok := b.colIndex[colLow]; ok {
				if row == nil || bi >= len(row.slices) || row.slices[bi].isNullRow {
					return NullValue(), b.colAffinity(ci), true, nil
				}
				return row.slices[bi].values[ci], b.colAffinity(ci), true, nil
			}
			if isRowIDPseudoCol(colLow) && ((b.schema != nil && !b.schema.WithoutRowID) || b.isFTS || b.isRTree) {
				if row == nil || bi >= len(row.slices) || row.slices[bi].isNullRow || !row.slices[bi].hasRowID {
					return NullValue(), AffinityInteger, true, nil
				}
				return IntValue(row.slices[bi].rowid), AffinityInteger, true, nil
			}
			if colLow == "rank" && b.isFTS {
				if row == nil || bi >= len(row.slices) || row.slices[bi].isNullRow || row.slices[bi].fts == nil {
					return FloatValue(0), AffinityReal, true, nil
				}
				return FloatValue(row.slices[bi].fts.bm25), AffinityReal, true, nil
			}
		}
		if ov, oaff, okOuter, oerr := resolveIdentFromOuterScope(ec.ctx, id); oerr != nil || okOuter {
			return ov, oaff, okOuter, oerr
		}
		if id.Schema != "" {
			return Value{}, AffinityBlob, false, fmt.Errorf("%w: %s.%s.%s", ErrNoSuchColumn, id.Schema, id.Table, id.Name)
		}
		return Value{}, AffinityBlob, false, fmt.Errorf("%w: %s.%s", ErrNoSuchColumn, id.Table, id.Name)
	}

	// 3. Unqualified column lookup across bound tables
	foundCount := 0
	var foundVal Value
	var foundAff ColumnAffinity
	for bi, b := range ec.bindings {
		if ci, ok := b.colIndex[colLow]; ok {
			foundCount++
			foundAff = b.colAffinity(ci)
			if row == nil || bi >= len(row.slices) || row.slices[bi].isNullRow {
				foundVal = NullValue()
			} else {
				foundVal = row.slices[bi].values[ci]
			}
		}
	}
	if foundCount == 1 {
		return foundVal, foundAff, true, nil
	}
	if foundCount > 1 {
		return Value{}, AffinityBlob, false, fmt.Errorf("sqlite: ambiguous column name: %s", id.Name)
	}

	// 4. Unqualified SELECT alias fallback (for HAVING / ORDER BY)
	if ec.aliases != nil {
		if v, ok := ec.aliases[colLow]; ok {
			return v, AffinityBlob, true, nil
		}
	}

	// 5. Unqualified rowid / _rowid_ / oid on single rowid table or virtual table
	if isRowIDPseudoCol(colLow) && len(ec.bindings) == 1 && ((ec.bindings[0].schema != nil && !ec.bindings[0].schema.WithoutRowID) || ec.bindings[0].isFTS || ec.bindings[0].isRTree) {
		if row == nil || len(row.slices) == 0 || row.slices[0].isNullRow || !row.slices[0].hasRowID {
			return NullValue(), AffinityInteger, true, nil
		}
		return IntValue(row.slices[0].rowid), AffinityInteger, true, nil
	}

	// 6. Unqualified rank hidden column on an unambiguous FTS virtual table
	if colLow == "rank" {
		ftsHits := 0
		var ftsScore float64
		for bi, b := range ec.bindings {
			if b.isFTS {
				ftsHits++
				if row != nil && bi < len(row.slices) && !row.slices[bi].isNullRow && row.slices[bi].fts != nil {
					ftsScore = row.slices[bi].fts.bm25
				}
			}
		}
		if ftsHits == 1 {
			return FloatValue(ftsScore), AffinityReal, true, nil
		}
	}

	if ov, oaff, okOuter, oerr := resolveIdentFromOuterScope(ec.ctx, id); oerr != nil || okOuter {
		return ov, oaff, okOuter, oerr
	}

	return Value{}, AffinityBlob, false, fmt.Errorf("%w: %s", ErrNoSuchColumn, id.Name)
}

func (b tableBinding) colAffinity(ci int) ColumnAffinity {
	if b.schema != nil && ci >= 0 && ci < len(b.schema.Columns) {
		return b.schema.Columns[ci].Affinity
	}
	return AffinityBlob
}

func evalExpr(ec *evalContext, e Expr) (Value, error) {
	if ec.ctx != nil {
		if err := ec.ctx.Err(); err != nil {
			return Value{}, err
		}
	}
	if e == nil {
		return NullValue(), nil
	}
	if ec.grouping != nil && !ec.grouping.inAggArg && ec.grouping.isMaskedSuperAggregateExpr(e, ec.aliases != nil) {
		return NullValue(), nil
	}
	if covV, ok := lookupCoveredExprValue(ec, e); ok {
		return covV, nil
	}

	switch n := e.(type) {
	case *LiteralExpr:
		return n.Val, nil

	case *PlaceholderExpr:
		return ec.resolveParam(n)

	case *IdentExpr:
		v, _, _, err := ec.resolveIdent(n)
		return v, err

	case *UnaryExpr:
		v, err := evalExpr(ec, n.Expr)
		if err != nil {
			return Value{}, err
		}
		switch n.Op {
		case OpPos:
			return v, nil
		case OpNeg:
			if v.IsNull() {
				return NullValue(), nil
			}
			num := toNumericValue(v)
			if num.Kind() == KindInt64 {
				return IntValue(-num.Int64()), nil
			}
			return FloatValue(-num.Float64()), nil
		case OpNot:
			b, isNull := evalTruth(v)
			if isNull {
				return NullValue(), nil
			}
			if !b {
				return IntValue(1), nil
			}
			return IntValue(0), nil
		default:
			return NullValue(), nil
		}

	case *BinaryExpr:
		return evalBinaryExpr(ec, n)

	case *IsNullExpr:
		v, err := evalExpr(ec, n.Expr)
		if err != nil {
			return Value{}, err
		}
		res := v.IsNull()
		if n.Not {
			res = !res
		}
		if res {
			return IntValue(1), nil
		}
		return IntValue(0), nil

	case *BetweenExpr:
		if isRowValueExprNode(n.Expr) || isRowValueExprNode(n.Low) || isRowValueExprNode(n.High) {
			return evalRowValueBetweenExpr(ec, n)
		}
		val, err := evalExpr(ec, n.Expr)
		if err != nil {
			return Value{}, err
		}
		low, err := evalExpr(ec, n.Low)
		if err != nil {
			return Value{}, err
		}
		high, err := evalExpr(ec, n.High)
		if err != nil {
			return Value{}, err
		}
		// (val >= low) AND (val <= high) with three-valued logic
		ge := evalComparison(OpGte, val, low)
		le := evalComparison(OpLte, val, high)
		combined := evalThreeValuedAnd(ge, le)
		if n.Not {
			b, isNull := evalTruth(combined)
			if isNull {
				return NullValue(), nil
			}
			if !b {
				return IntValue(1), nil
			}
			return IntValue(0), nil
		}
		return combined, nil

	case *InExpr:
		if isRowValueExprNode(n.Expr) {
			return evalRowValueInExpr(ec, n)
		}
		lhs, err := evalExpr(ec, n.Expr)
		if err != nil {
			return Value{}, err
		}
		var candidates []Value
		if n.Subquery != nil {
			if ec.engine == nil {
				return Value{}, fmt.Errorf("sqlite: subquery requires active engine")
			}
			subCtx := withOuterQueryScope(ec.ctx, ec)
			qr, err := ec.engine.execSelectWithCTEs(subCtx, n.Subquery, ec.params, ec.cteScope)
			if err != nil {
				return Value{}, err
			}
			if len(qr.Columns) != 1 {
				return Value{}, fmt.Errorf("%w: subquery in IN must return 1 column, got %d", ErrSyntax, len(qr.Columns))
			}
			for _, r := range qr.Rows {
				candidates = append(candidates, r[0])
			}
		} else {
			candidates = make([]Value, 0, len(n.List))
			for _, item := range n.List {
				iv, err := evalExpr(ec, item)
				if err != nil {
					return Value{}, err
				}
				candidates = append(candidates, iv)
			}
		}

		if len(candidates) == 0 {
			if n.Not {
				return IntValue(1), nil
			}
			return IntValue(0), nil
		}
		if lhs.IsNull() {
			return NullValue(), nil
		}
		sawNull := false
		matched := false
		for _, cv := range candidates {
			if cv.IsNull() {
				sawNull = true
				continue
			}
			if CompareValues(lhs, cv) == 0 {
				matched = true
				break
			}
		}
		if matched {
			if n.Not {
				return IntValue(0), nil
			}
			return IntValue(1), nil
		}
		if sawNull {
			return NullValue(), nil
		}
		if n.Not {
			return IntValue(1), nil
		}
		return IntValue(0), nil

	case *LikeExpr:
		lhs, err := evalExpr(ec, n.Expr)
		if err != nil {
			return Value{}, err
		}
		pat, err := evalExpr(ec, n.Pattern)
		if err != nil {
			return Value{}, err
		}
		var escRune rune
		hasEsc := false
		if n.Escape != nil {
			ev, err := evalExpr(ec, n.Escape)
			if err != nil {
				return Value{}, err
			}
			if ev.IsNull() {
				return NullValue(), nil
			}
			es := []rune(ev.AsString())
			if len(es) != 1 {
				return Value{}, fmt.Errorf("%w: ESCAPE expression must be a single character", ErrSyntax)
			}
			escRune = es[0]
			hasEsc = true
		}
		if lhs.IsNull() || pat.IsNull() {
			return NullValue(), nil
		}
		matched := matchSQLiteLike(lhs.AsString(), pat.AsString(), escRune, hasEsc)
		if n.Not {
			matched = !matched
		}
		if matched {
			return IntValue(1), nil
		}
		return IntValue(0), nil

	case *FuncCallExpr:
		if n.Name == "GROUPING" {
			return evalGroupingMetaFunc(ec, n)
		}
		if isAggregateFuncName(n.Name) {
			return evalAggregateFunc(ec, n)
		}
		return evalScalarFunc(ec, n)

	case *WindowExpr:
		if ec.windowVals != nil {
			if v, ok := ec.windowVals[n]; ok {
				return v, nil
			}
		}
		fnName := ""
		if n.Func != nil {
			fnName = n.Func.Name
		}
		return Value{}, fmt.Errorf("%w: misuse of window function %s()", ErrSyntax, fnName)

	case *CaseExpr:
		var opVal Value
		hasOp := n.Operand != nil
		if hasOp {
			var err error
			opVal, err = evalExpr(ec, n.Operand)
			if err != nil {
				return Value{}, err
			}
		}
		for _, w := range n.Whens {
			cv, err := evalExpr(ec, w.Cond)
			if err != nil {
				return Value{}, err
			}
			if hasOp {
				if !opVal.IsNull() && !cv.IsNull() && CompareValues(opVal, cv) == 0 {
					return evalExpr(ec, w.Then)
				}
			} else {
				if b, isNull := evalTruth(cv); !isNull && b {
					return evalExpr(ec, w.Then)
				}
			}
		}
		if n.Else != nil {
			return evalExpr(ec, n.Else)
		}
		return NullValue(), nil

	case *CastExpr:
		v, err := evalExpr(ec, n.Expr)
		if err != nil {
			return Value{}, err
		}
		return evalCast(v, n.TypeName), nil

	case *MatchExpr:
		return evalMatchExpr(ec, n)

	case *RaiseExpr:
		return evalRaiseExpr(ec, n)

	case *SubqueryExpr:
		if ec.engine == nil {
			return Value{}, fmt.Errorf("sqlite: subquery requires active engine")
		}
		subCtx := withOuterQueryScope(ec.ctx, ec)
		qr, err := ec.engine.execSelectWithCTEs(subCtx, n.Select, ec.params, ec.cteScope)
		if err != nil {
			return Value{}, err
		}
		if n.Exists {
			exists := len(qr.Rows) > 0
			if n.Not {
				exists = !exists
			}
			if exists {
				return IntValue(1), nil
			}
			return IntValue(0), nil
		}
		if len(qr.Rows) == 0 || len(qr.Rows[0]) == 0 {
			return NullValue(), nil
		}
		return qr.Rows[0][0], nil

	case *RowValueExpr:
		return NullValue(), fmt.Errorf("%w: row value misused", ErrSyntax)

	default:
		return NullValue(), fmt.Errorf("sqlite: unsupported expression %T", e)
	}
}

func evalBinaryExpr(ec *evalContext, n *BinaryExpr) (Value, error) {
	switch n.Op {
	case OpAnd:
		lv, err := evalExpr(ec, n.Left)
		if err != nil {
			return Value{}, err
		}
		lb, lNull := evalTruth(lv)
		if !lNull && !lb {
			return IntValue(0), nil
		}
		rv, err := evalExpr(ec, n.Right)
		if err != nil {
			return Value{}, err
		}
		return evalThreeValuedAnd(lv, rv), nil

	case OpOr:
		lv, err := evalExpr(ec, n.Left)
		if err != nil {
			return Value{}, err
		}
		lb, lNull := evalTruth(lv)
		if !lNull && lb {
			return IntValue(1), nil
		}
		rv, err := evalExpr(ec, n.Right)
		if err != nil {
			return Value{}, err
		}
		rb, rNull := evalTruth(rv)
		if !rNull && rb {
			return IntValue(1), nil
		}
		if lNull || rNull {
			return NullValue(), nil
		}
		return IntValue(0), nil
	}

	if isRowValueExprNode(n.Left) || isRowValueExprNode(n.Right) {
		return evalRowValueBinaryExpr(ec, n)
	}

	if n.Op == OpEq {
		if id, ok := n.Left.(*IdentExpr); ok && id.Table == "" {
			if rs, colScope, found := resolveFTSBindingForExpr(ec, id); found && rs != nil && colScope < 0 {
				return evalMatchExpr(ec, &MatchExpr{Expr: n.Left, Pattern: n.Right})
			}
		}
	}

	lv, err := evalExpr(ec, n.Left)
	if err != nil {
		return Value{}, err
	}
	rv, err := evalExpr(ec, n.Right)
	if err != nil {
		return Value{}, err
	}

	// Apply column affinity in column-to-value comparisons (matching SQLite's affinity comparison rules).
	switch n.Op {
	case OpEq, OpNeq, OpLt, OpLte, OpGt, OpGte, OpIs, OpIsNot:
		if id, ok := n.Left.(*IdentExpr); ok {
			if _, aff, okAff, err := ec.resolveIdent(id); err == nil && okAff && aff != AffinityBlob {
				if _, rightIsIdent := n.Right.(*IdentExpr); !rightIsIdent {
					rv = ApplyAffinity(rv, aff)
				}
			}
		} else if id, ok := n.Right.(*IdentExpr); ok {
			if _, aff, okAff, err := ec.resolveIdent(id); err == nil && okAff && aff != AffinityBlob {
				lv = ApplyAffinity(lv, aff)
			}
		}
	}

	switch n.Op {
	case OpIs:
		if lv.IsNull() && rv.IsNull() {
			return IntValue(1), nil
		}
		if lv.IsNull() || rv.IsNull() {
			return IntValue(0), nil
		}
		if CompareValues(lv, rv) == 0 {
			return IntValue(1), nil
		}
		return IntValue(0), nil

	case OpIsNot:
		if lv.IsNull() && rv.IsNull() {
			return IntValue(0), nil
		}
		if lv.IsNull() || rv.IsNull() {
			return IntValue(1), nil
		}
		if CompareValues(lv, rv) != 0 {
			return IntValue(1), nil
		}
		return IntValue(0), nil

	case OpEq, OpNeq, OpLt, OpLte, OpGt, OpGte:
		return evalComparison(n.Op, lv, rv), nil

	case OpJSONExtractJson:
		return evalJSONArrow(lv, rv, false)

	case OpJSONExtractSql:
		return evalJSONArrow(lv, rv, true)

	case OpConcat:
		if lv.IsNull() || rv.IsNull() {
			return NullValue(), nil
		}
		return TextValue(lv.AsString() + rv.AsString()), nil

	case OpAdd, OpSub, OpMul, OpDiv, OpMod:
		if lv.IsNull() || rv.IsNull() {
			return NullValue(), nil
		}
		ln := toNumericValue(lv)
		rn := toNumericValue(rv)
		if ln.Kind() == KindInt64 && rn.Kind() == KindInt64 {
			li, ri := ln.Int64(), rn.Int64()
			switch n.Op {
			case OpAdd:
				return IntValue(li + ri), nil
			case OpSub:
				return IntValue(li - ri), nil
			case OpMul:
				return IntValue(li * ri), nil
			case OpDiv:
				if ri == 0 {
					return NullValue(), nil
				}
				return IntValue(li / ri), nil
			case OpMod:
				if ri == 0 {
					return NullValue(), nil
				}
				return IntValue(li % ri), nil
			}
		}
		lf, rf := ln.Float64(), rn.Float64()
		switch n.Op {
		case OpAdd:
			return FloatValue(lf + rf), nil
		case OpSub:
			return FloatValue(lf - rf), nil
		case OpMul:
			return FloatValue(lf * rf), nil
		case OpDiv:
			if rf == 0 {
				return NullValue(), nil
			}
			return FloatValue(lf / rf), nil
		case OpMod:
			if rf == 0 {
				return NullValue(), nil
			}
			return FloatValue(math.Mod(lf, rf)), nil
		}
	}

	return NullValue(), nil
}

func evalComparison(op BinaryOp, lv, rv Value) Value {
	if lv.IsNull() || rv.IsNull() {
		return NullValue()
	}
	cmp := CompareValues(lv, rv)
	var ok bool
	switch op {
	case OpEq:
		ok = cmp == 0
	case OpNeq:
		ok = cmp != 0
	case OpLt:
		ok = cmp < 0
	case OpLte:
		ok = cmp <= 0
	case OpGt:
		ok = cmp > 0
	case OpGte:
		ok = cmp >= 0
	}
	if ok {
		return IntValue(1)
	}
	return IntValue(0)
}

func evalThreeValuedAnd(lv, rv Value) Value {
	lb, lNull := evalTruth(lv)
	rb, rNull := evalTruth(rv)
	if (!lNull && !lb) || (!rNull && !rb) {
		return IntValue(0)
	}
	if lNull || rNull {
		return NullValue()
	}
	return IntValue(1)
}

func evalTruth(v Value) (bool, bool) {
	switch v.Kind() {
	case KindNull:
		return false, true
	case KindInt64:
		return v.Int64() != 0, false
	case KindFloat64:
		return v.Float64() != 0, false
	case KindText:
		n := toNumericValue(v)
		if n.Kind() == KindInt64 {
			return n.Int64() != 0, false
		}
		return n.Float64() != 0, false
	default:
		return false, false
	}
}

func isTruthyWhere(v Value) bool {
	b, isNull := evalTruth(v)
	return !isNull && b
}

func toNumericValue(v Value) Value {
	switch v.Kind() {
	case KindInt64, KindFloat64:
		return v
	case KindText:
		s := strings.TrimSpace(v.Text())
		if i, err := strconv.ParseInt(s, 10, 64); err == nil {
			return IntValue(i)
		}
		if f, err := strconv.ParseFloat(s, 64); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) {
			return FloatValue(f)
		}
		return IntValue(0)
	default:
		return IntValue(0)
	}
}

func evalCast(v Value, typeName string) Value {
	if v.IsNull() {
		return v
	}
	aff := DetermineAffinity(typeName)
	switch aff {
	case AffinityText:
		return TextValue(v.AsString())
	case AffinityBlob:
		if v.Kind() == KindBlob {
			return v
		}
		return BlobValue([]byte(v.AsString()))
	case AffinityInteger:
		switch v.Kind() {
		case KindInt64:
			return v
		case KindFloat64:
			return IntValue(int64(v.Float64()))
		default:
			s := strings.TrimSpace(v.AsString())
			if i, err := strconv.ParseInt(s, 10, 64); err == nil {
				return IntValue(i)
			}
			if f, err := strconv.ParseFloat(s, 64); err == nil {
				return IntValue(int64(f))
			}
			return IntValue(0)
		}
	case AffinityReal:
		switch v.Kind() {
		case KindFloat64:
			return v
		case KindInt64:
			return FloatValue(float64(v.Int64()))
		default:
			if f, err := strconv.ParseFloat(strings.TrimSpace(v.AsString()), 64); err == nil {
				return FloatValue(f)
			}
			return FloatValue(0)
		}
	default:
		return ApplyAffinity(v, AffinityNumeric)
	}
}

func matchSQLiteLike(str, pattern string, escRune rune, hasEsc bool) bool {
	sr := []rune(str)
	pr := []rune(pattern)

	type patTok struct {
		anySeq  bool
		anyChar bool
		lit     rune
	}
	var ptoks []patTok
	for i := 0; i < len(pr); i++ {
		c := pr[i]
		if hasEsc && c == escRune && i+1 < len(pr) {
			i++
			ptoks = append(ptoks, patTok{lit: foldASCII(pr[i])})
			continue
		}
		switch c {
		case '%':
			if len(ptoks) == 0 || !ptoks[len(ptoks)-1].anySeq {
				ptoks = append(ptoks, patTok{anySeq: true})
			}
		case '_':
			ptoks = append(ptoks, patTok{anyChar: true})
		default:
			ptoks = append(ptoks, patTok{lit: foldASCII(c)})
		}
	}

	// Standard two-pointer glob DP (O(N*M) worst-case, O(N) typical, zero recursion stack risk).
	si, pi := 0, 0
	starIdx, matchSi := -1, 0
	for si < len(sr) {
		if pi < len(ptoks) && (ptoks[pi].anyChar || (!ptoks[pi].anySeq && ptoks[pi].lit == foldASCII(sr[si]))) {
			si++
			pi++
		} else if pi < len(ptoks) && ptoks[pi].anySeq {
			starIdx = pi
			matchSi = si
			pi++
		} else if starIdx != -1 {
			pi = starIdx + 1
			matchSi++
			si = matchSi
		} else {
			return false
		}
	}
	for pi < len(ptoks) && ptoks[pi].anySeq {
		pi++
	}
	return pi == len(ptoks)
}

func foldASCII(r rune) rune {
	if r >= 'A' && r <= 'Z' {
		return r + ('a' - 'A')
	}
	return unicode.ToLower(r)
}

func evalScalarFunc(ec *evalContext, fc *FuncCallExpr) (Value, error) {
	switch fc.Name {
	case "JSON", "JSON_VALID", "JSON_TYPE", "JSON_EXTRACT",
		"JSON_ARRAY", "JSON_OBJECT", "JSON_ARRAY_LENGTH", "JSON_QUOTE",
		"JSON_SET", "JSON_INSERT", "JSON_REPLACE", "JSON_REMOVE":
		return evalJSONScalarFunc(ec, fc)

	case "JSON_PATCH", "JSONB", "JSONB_ARRAY", "JSONB_OBJECT", "JSONB_EXTRACT",
		"JSONB_SET", "JSONB_INSERT", "JSONB_REPLACE", "JSONB_REMOVE", "JSONB_PATCH":
		return evalJSONBScalarFunc(ec, fc)

	case "RTREE_AREA", "RTREE_INTERSECTS", "RTREE_DISTANCE":
		return evalRTreeScalarFunc(ec, fc)

	case "COALESCE", "IFNULL":
		for _, a := range fc.Args {
			v, err := evalExpr(ec, a)
			if err != nil {
				return Value{}, err
			}
			if !v.IsNull() {
				return v, nil
			}
		}
		return NullValue(), nil

	case "IIF":
		if len(fc.Args) != 3 {
			return Value{}, fmt.Errorf("%w: IIF expects 3 arguments", ErrSyntax)
		}
		cond, err := evalExpr(ec, fc.Args[0])
		if err != nil {
			return Value{}, err
		}
		if isTruthyWhere(cond) {
			return evalExpr(ec, fc.Args[1])
		}
		return evalExpr(ec, fc.Args[2])

	case "NULLIF":
		if len(fc.Args) != 2 {
			return Value{}, fmt.Errorf("%w: NULLIF expects 2 arguments", ErrSyntax)
		}
		a, err := evalExpr(ec, fc.Args[0])
		if err != nil {
			return Value{}, err
		}
		b, err := evalExpr(ec, fc.Args[1])
		if err != nil {
			return Value{}, err
		}
		if !a.IsNull() && !b.IsNull() && CompareValues(a, b) == 0 {
			return NullValue(), nil
		}
		return a, nil

	case "LOWER":
		if len(fc.Args) != 1 {
			return Value{}, fmt.Errorf("%w: LOWER expects 1 argument", ErrSyntax)
		}
		v, err := evalExpr(ec, fc.Args[0])
		if err != nil || v.IsNull() {
			return v, err
		}
		return TextValue(strings.ToLower(v.AsString())), nil

	case "UPPER":
		if len(fc.Args) != 1 {
			return Value{}, fmt.Errorf("%w: UPPER expects 1 argument", ErrSyntax)
		}
		v, err := evalExpr(ec, fc.Args[0])
		if err != nil || v.IsNull() {
			return v, err
		}
		return TextValue(strings.ToUpper(v.AsString())), nil

	case "LENGTH":
		if len(fc.Args) != 1 {
			return Value{}, fmt.Errorf("%w: LENGTH expects 1 argument", ErrSyntax)
		}
		v, err := evalExpr(ec, fc.Args[0])
		if err != nil || v.IsNull() {
			return v, err
		}
		if v.Kind() == KindBlob {
			return IntValue(int64(len(v.blob))), nil
		}
		return IntValue(int64(utf8.RuneCountInString(v.AsString()))), nil

	case "OCTET_LENGTH":
		if len(fc.Args) != 1 {
			return Value{}, fmt.Errorf("%w: OCTET_LENGTH expects 1 argument", ErrSyntax)
		}
		v, err := evalExpr(ec, fc.Args[0])
		if err != nil || v.IsNull() {
			return v, err
		}
		if v.Kind() == KindBlob {
			return IntValue(int64(len(v.blob))), nil
		}
		return IntValue(int64(len(v.AsString()))), nil

	case "ABS":
		if len(fc.Args) != 1 {
			return Value{}, fmt.Errorf("%w: ABS expects 1 argument", ErrSyntax)
		}
		v, err := evalExpr(ec, fc.Args[0])
		if err != nil || v.IsNull() {
			return v, err
		}
		n := toNumericValue(v)
		if n.Kind() == KindInt64 {
			if n.Int64() < 0 {
				return IntValue(-n.Int64()), nil
			}
			return n, nil
		}
		return FloatValue(math.Abs(n.Float64())), nil

	case "ROUND":
		if len(fc.Args) < 1 || len(fc.Args) > 2 {
			return Value{}, fmt.Errorf("%w: ROUND expects 1 or 2 arguments", ErrSyntax)
		}
		v, err := evalExpr(ec, fc.Args[0])
		if err != nil || v.IsNull() {
			return v, err
		}
		digits := int64(0)
		if len(fc.Args) == 2 {
			dv, err := evalExpr(ec, fc.Args[1])
			if err != nil {
				return Value{}, err
			}
			if dv.IsNull() {
				return NullValue(), nil
			}
			digits = toNumericValue(dv).Int64()
		}
		f := toNumericValue(v).Float64()
		pow := math.Pow(10, float64(digits))
		return FloatValue(math.Round(f*pow) / pow), nil

	case "PRINTF", "FORMAT":
		if len(fc.Args) < 1 {
			return Value{}, fmt.Errorf("%w: %s expects at least 1 argument", ErrSyntax, fc.Name)
		}
		fmtVal, err := evalExpr(ec, fc.Args[0])
		if err != nil || fmtVal.IsNull() {
			return NullValue(), err
		}
		argVals := make([]Value, len(fc.Args)-1)
		for i := 1; i < len(fc.Args); i++ {
			av, err := evalExpr(ec, fc.Args[i])
			if err != nil {
				return Value{}, err
			}
			argVals[i-1] = av
		}
		return TextValue(evalSQLitePrintf(fmtVal.AsString(), argVals)), nil

	case "TRIM", "LTRIM", "RTRIM":
		if len(fc.Args) < 1 || len(fc.Args) > 2 {
			return Value{}, fmt.Errorf("%w: %s expects 1 or 2 arguments", ErrSyntax, fc.Name)
		}
		v, err := evalExpr(ec, fc.Args[0])
		if err != nil || v.IsNull() {
			return v, err
		}
		cutset := " "
		if len(fc.Args) == 2 {
			cv, err := evalExpr(ec, fc.Args[1])
			if err != nil || cv.IsNull() {
				return cv, err
			}
			cutset = cv.AsString()
		}
		s := v.AsString()
		switch fc.Name {
		case "TRIM":
			return TextValue(strings.Trim(s, cutset)), nil
		case "LTRIM":
			return TextValue(strings.TrimLeft(s, cutset)), nil
		default:
			return TextValue(strings.TrimRight(s, cutset)), nil
		}

	case "SUBSTR", "SUBSTRING":
		if len(fc.Args) < 2 || len(fc.Args) > 3 {
			return Value{}, fmt.Errorf("%w: SUBSTR expects 2 or 3 arguments", ErrSyntax)
		}
		sv, err := evalExpr(ec, fc.Args[0])
		if err != nil || sv.IsNull() {
			return sv, err
		}
		startV, err := evalExpr(ec, fc.Args[1])
		if err != nil || startV.IsNull() {
			return NullValue(), err
		}
		runes := []rune(sv.AsString())
		start := int(toNumericValue(startV).Int64())
		if start > 0 {
			start--
		} else if start < 0 {
			start = len(runes) + start
		}
		if start < 0 {
			start = 0
		}
		if start > len(runes) {
			return TextValue(""), nil
		}
		end := len(runes)
		if len(fc.Args) == 3 {
			lenV, err := evalExpr(ec, fc.Args[2])
			if err != nil || lenV.IsNull() {
				return NullValue(), err
			}
			l := int(toNumericValue(lenV).Int64())
			if l < 0 {
				l = 0
			}
			if start+l < end {
				end = start + l
			}
		}
		return TextValue(string(runes[start:end])), nil

	case "REPLACE":
		if len(fc.Args) != 3 {
			return Value{}, fmt.Errorf("%w: REPLACE expects 3 arguments", ErrSyntax)
		}
		sv, err := evalExpr(ec, fc.Args[0])
		if err != nil || sv.IsNull() {
			return sv, err
		}
		ov, err := evalExpr(ec, fc.Args[1])
		if err != nil || ov.IsNull() {
			return NullValue(), err
		}
		nv, err := evalExpr(ec, fc.Args[2])
		if err != nil || nv.IsNull() {
			return NullValue(), err
		}
		return TextValue(strings.ReplaceAll(sv.AsString(), ov.AsString(), nv.AsString())), nil

	case "TYPEOF":
		if len(fc.Args) != 1 {
			return Value{}, fmt.Errorf("%w: TYPEOF expects 1 argument", ErrSyntax)
		}
		v, err := evalExpr(ec, fc.Args[0])
		if err != nil {
			return Value{}, err
		}
		switch v.Kind() {
		case KindNull:
			return TextValue("null"), nil
		case KindInt64:
			return TextValue("integer"), nil
		case KindFloat64:
			return TextValue("real"), nil
		case KindText:
			return TextValue("text"), nil
		case KindBlob:
			return TextValue("blob"), nil
		}
		return TextValue("null"), nil

	case "CHAR":
		var sb strings.Builder
		for _, a := range fc.Args {
			v, err := evalExpr(ec, a)
			if err != nil {
				return Value{}, err
			}
			var cp int64
			if !v.IsNull() {
				cp = toNumericValue(v).Int64()
			}
			r := rune(cp)
			if cp < 0 || cp > 0x10FFFF || (cp >= 0xD800 && cp <= 0xDFFF) {
				r = '\uFFFD'
			}
			sb.WriteRune(r)
		}
		return TextValue(sb.String()), nil

	case "UNICODE":
		if len(fc.Args) != 1 {
			return Value{}, fmt.Errorf("%w: UNICODE expects 1 argument", ErrSyntax)
		}
		v, err := evalExpr(ec, fc.Args[0])
		if err != nil || v.IsNull() {
			return v, err
		}
		s := v.AsString()
		if len(s) == 0 {
			return NullValue(), nil
		}
		for _, r := range s {
			return IntValue(int64(r)), nil
		}
		return NullValue(), nil

	case "HEX":
		if len(fc.Args) != 1 {
			return Value{}, fmt.Errorf("%w: HEX expects 1 argument", ErrSyntax)
		}
		v, err := evalExpr(ec, fc.Args[0])
		if err != nil || v.IsNull() {
			return v, err
		}
		if v.Kind() == KindBlob {
			return TextValue(strings.ToUpper(hex.EncodeToString(v.blob))), nil
		}
		return TextValue(strings.ToUpper(hex.EncodeToString([]byte(v.AsString())))), nil

	case "SQLITE_VERSION":
		return TextValue("3.43.2"), nil

	case "BM25":
		return evalFTSBM25(ec, fc)

	case "HIGHLIGHT":
		return evalFTSHighlight(ec, fc)

	case "SNIPPET":
		return evalFTSSnippet(ec, fc)

	case "LAST_INSERT_ROWID":
		if ec.engine != nil {
			return IntValue(ec.engine.rootCoordinator().getLastInsertID()), nil
		}
		return IntValue(0), nil

	case "CHANGES":
		if ec.engine != nil {
			return IntValue(ec.engine.rootCoordinator().getLastChanges()), nil
		}
		return IntValue(0), nil

	case "CURRENT_TIMESTAMP":
		return TextValue(time.Now().UTC().Format("2006-01-02 15:04:05")), nil
	case "CURRENT_DATE":
		return TextValue(time.Now().UTC().Format("2006-01-02")), nil
	case "CURRENT_TIME":
		return TextValue(time.Now().UTC().Format("15:04:05")), nil

	default:
		return Value{}, fmt.Errorf("%w: unknown function %s", ErrSyntax, fc.Name)
	}
}

func evalAggregateFunc(ec *evalContext, fc *FuncCallExpr) (Value, error) {
	rows := ec.groupRows
	if rows == nil && ec.row != nil {
		rows = []*evalRow{ec.row}
	}

	subEC := *ec
	subEC.groupRows = nil
	if subEC.grouping != nil {
		gCopy := *subEC.grouping
		gCopy.inAggArg = true
		subEC.grouping = &gCopy
	}
	if fc.Filter != nil && len(rows) > 0 {
		filtered := make([]*evalRow, 0, len(rows))
		for _, r := range rows {
			subEC.row = r
			fv, err := evalExpr(&subEC, fc.Filter)
			if err != nil {
				return Value{}, err
			}
			if isTruthyWhere(fv) {
				filtered = append(filtered, r)
			}
		}
		rows = filtered
	}

	if fc.Name == "COUNT" && fc.Star {
		return IntValue(int64(len(rows))), nil
	}
	if fc.Name == "JSON_GROUP_ARRAY" || fc.Name == "ARRAY_AGG" {
		return evalJSONGroupArray(&subEC, fc, rows)
	}
	if fc.Name == "JSON_GROUP_OBJECT" {
		return evalJSONGroupObject(&subEC, fc, rows)
	}
	if isOrderedSetQuantileFuncName(fc.Name) {
		return evalOrderedSetQuantileAggregate(&subEC, fc, rows)
	}
	if len(fc.Args) < 1 {
		return Value{}, fmt.Errorf("%w: aggregate %s requires an argument", ErrSyntax, fc.Name)
	}

	var vals []Value
	for _, r := range rows {
		subEC.row = r
		v, err := evalExpr(&subEC, fc.Args[0])
		if err != nil {
			return Value{}, err
		}
		if v.IsNull() {
			continue
		}
		if fc.Distinct {
			dup := false
			for _, existing := range vals {
				if CompareValues(existing, v) == 0 {
					dup = true
					break
				}
			}
			if dup {
				continue
			}
		}
		vals = append(vals, v)
	}

	switch fc.Name {
	case "COUNT":
		return IntValue(int64(len(vals))), nil

	case "SUM", "TOTAL":
		if len(vals) == 0 {
			if fc.Name == "TOTAL" {
				return FloatValue(0), nil
			}
			return NullValue(), nil
		}
		allInt := fc.Name == "SUM"
		var intSum int64
		var floatSum float64
		for _, v := range vals {
			n := toNumericValue(v)
			if n.Kind() == KindInt64 && allInt {
				intSum += n.Int64()
				floatSum += float64(n.Int64())
			} else {
				allInt = false
				floatSum += n.Float64()
			}
		}
		if allInt {
			return IntValue(intSum), nil
		}
		return FloatValue(floatSum), nil

	case "AVG":
		if len(vals) == 0 {
			return NullValue(), nil
		}
		var sum float64
		for _, v := range vals {
			sum += toNumericValue(v).Float64()
		}
		return FloatValue(sum / float64(len(vals))), nil

	case "MIN":
		if len(vals) == 0 {
			return NullValue(), nil
		}
		best := vals[0]
		for _, v := range vals[1:] {
			if CompareValues(v, best) < 0 {
				best = v
			}
		}
		return best, nil

	case "MAX":
		if len(vals) == 0 {
			return NullValue(), nil
		}
		best := vals[0]
		for _, v := range vals[1:] {
			if CompareValues(v, best) > 0 {
				best = v
			}
		}
		return best, nil

	case "GROUP_CONCAT", "STRING_AGG":
		if len(vals) == 0 {
			return NullValue(), nil
		}
		sep := ","
		if len(fc.Args) >= 2 && len(rows) > 0 {
			subEC.row = rows[0]
			sv, err := evalExpr(&subEC, fc.Args[1])
			if err != nil {
				return Value{}, err
			}
			if !sv.IsNull() {
				sep = sv.AsString()
			}
		}
		parts := make([]string, len(vals))
		for i, v := range vals {
			parts[i] = v.AsString()
		}
		return TextValue(strings.Join(parts, sep)), nil

	default:
		return Value{}, fmt.Errorf("%w: unsupported aggregate %s", ErrSyntax, fc.Name)
	}
}
