package sqlite

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
)

// ============================================================================
// v0.12.0:
//   1. SQLite 3.37+ STRICT Tables (CREATE TABLE ... STRICT & WITHOUT ROWID, STRICT)
//   2. True Expression Indexes + IN(...) / ORDER BY / Covering Optimizer Pushdown
//   3. Ordered-Set & Statistical Quantile Aggregates (PERCENTILE_CONT, PERCENTILE_DISC, MEDIAN, MODE)
// ============================================================================

// ----------------------------------------------------------------------------
// 1. SQLite 3.37+ STRICT Table DDL & Runtime Datatype Enforcement
// ----------------------------------------------------------------------------

func parseStrictColumnType(tblName, colName, rawType string) (string, ColumnAffinity, error) {
	trimmed := strings.TrimSpace(rawType)
	if trimmed == "" {
		return "", AffinityBlob, fmt.Errorf("%w: missing datatype for %s.%s", ErrSyntax, tblName, colName)
	}
	up := strings.ToUpper(trimmed)
	switch up {
	case "INT":
		return "INT", AffinityInteger, nil
	case "INTEGER":
		return "INTEGER", AffinityInteger, nil
	case "REAL":
		return "REAL", AffinityReal, nil
	case "TEXT":
		return "TEXT", AffinityText, nil
	case "BLOB":
		return "BLOB", AffinityBlob, nil
	case "ANY":
		// In SQLite 3.37+ STRICT tables, ANY has NONE (BLOB) affinity — zero type coercion!
		return "ANY", AffinityBlob, nil
	default:
		return "", AffinityBlob, fmt.Errorf("%w: unknown datatype for %s.%s: %q", ErrSyntax, tblName, colName, trimmed)
	}
}

func isStrictSQLiteDecimalString(raw string) bool {
	s := strings.TrimSpace(raw)
	if s == "" {
		return false
	}
	i := 0
	if s[i] == '+' || s[i] == '-' {
		i++
	}
	if i >= len(s) {
		return false
	}
	sawDigit := false
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		sawDigit = true
		i++
	}
	if i < len(s) && s[i] == '.' {
		i++
		for i < len(s) && s[i] >= '0' && s[i] <= '9' {
			sawDigit = true
			i++
		}
	}
	if !sawDigit {
		return false
	}
	if i < len(s) && (s[i] == 'e' || s[i] == 'E') {
		i++
		if i < len(s) && (s[i] == '+' || s[i] == '-') {
			i++
		}
		expDigits := false
		for i < len(s) && s[i] >= '0' && s[i] <= '9' {
			expDigits = true
			i++
		}
		if !expDigits {
			return false
		}
	}
	return i == len(s)
}

func applyColumnValueAffinity(col columnSchema, v Value) Value {
	if col.StrictType == "" {
		return ApplyAffinity(v, col.Affinity)
	}
	if v.IsNull() || v.IsUndefined() {
		return v
	}
	switch col.StrictType {
	case "ANY", "BLOB":
		return v

	case "TEXT":
		switch v.Kind() {
		case KindInt64, KindFloat64:
			return TextValue(v.AsString())
		default:
			return v
		}

	case "REAL":
		switch v.Kind() {
		case KindInt64:
			return FloatValue(float64(v.Int64()))
		case KindFloat64:
			return v
		case KindText:
			if isStrictSQLiteDecimalString(v.Text()) {
				s := strings.TrimSpace(v.Text())
				if f, err := strconv.ParseFloat(s, 64); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) {
					return FloatValue(f)
				}
			}
			return v
		default:
			return v
		}

	case "INT", "INTEGER":
		switch v.Kind() {
		case KindInt64:
			return v
		case KindFloat64:
			f := v.Float64()
			if !math.IsNaN(f) && !math.IsInf(f, 0) && f >= -9223372036854775808.0 && f < 9223372036854775808.0 {
				i := int64(f)
				if float64(i) == f {
					return IntValue(i)
				}
			}
			return v
		case KindText:
			if isStrictSQLiteDecimalString(v.Text()) {
				s := strings.TrimSpace(v.Text())
				if i, err := strconv.ParseInt(s, 10, 64); err == nil {
					return IntValue(i)
				}
				if f, err := strconv.ParseFloat(s, 64); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) {
					if f >= -9223372036854775808.0 && f < 9223372036854775808.0 {
						i := int64(f)
						if float64(i) == f {
							return IntValue(i)
						}
					}
				}
			}
			return v
		default:
			return v
		}
	default:
		return ApplyAffinity(v, col.Affinity)
	}
}

func strictStorageClassName(v Value) string {
	switch v.Kind() {
	case KindNull:
		return "NULL"
	case KindInt64:
		return "INT"
	case KindFloat64:
		return "REAL"
	case KindText:
		return "TEXT"
	case KindBlob:
		return "BLOB"
	default:
		return "UNKNOWN"
	}
}

func validateStrictColumnValue(tblName string, col columnSchema, v Value) error {
	if col.StrictType == "" || v.IsNull() || v.IsUndefined() {
		return nil
	}
	switch col.StrictType {
	case "INT", "INTEGER":
		if v.Kind() != KindInt64 {
			return fmt.Errorf("%w: %w: cannot store %s value in %s column %s.%s",
				ErrConstraint, ErrTypeMismatch, strictStorageClassName(v), col.StrictType, tblName, col.Name)
		}
	case "REAL":
		if v.Kind() != KindFloat64 || math.IsNaN(v.Float64()) || math.IsInf(v.Float64(), 0) {
			return fmt.Errorf("%w: %w: cannot store %s value in REAL column %s.%s",
				ErrConstraint, ErrTypeMismatch, strictStorageClassName(v), tblName, col.Name)
		}
	case "TEXT":
		if v.Kind() != KindText {
			return fmt.Errorf("%w: %w: cannot store %s value in TEXT column %s.%s",
				ErrConstraint, ErrTypeMismatch, strictStorageClassName(v), tblName, col.Name)
		}
	case "BLOB":
		if v.Kind() != KindBlob {
			return fmt.Errorf("%w: %w: cannot store %s value in BLOB column %s.%s",
				ErrConstraint, ErrTypeMismatch, strictStorageClassName(v), tblName, col.Name)
		}
	case "ANY":
		return nil
	}
	return nil
}

func validateStrictRowTypes(ts *tableSchema, logicalVals []Value) error {
	if ts == nil || !ts.Strict {
		return nil
	}
	for i, col := range ts.Columns {
		if i >= len(logicalVals) {
			break
		}
		if err := validateStrictColumnValue(ts.Name, col, logicalVals[i]); err != nil {
			return err
		}
	}
	return nil
}

func strictRowIDMismatchErr(ts *tableSchema, colIdx int, raw Value, fallbackMsg string) error {
	if ts != nil && ts.Strict {
		colName := "rowid"
		typeLabel := "INTEGER"
		if colIdx >= 0 && colIdx < len(ts.Columns) {
			colName = ts.Columns[colIdx].Name
			if ts.Columns[colIdx].StrictType != "" {
				typeLabel = ts.Columns[colIdx].StrictType
			}
		}
		return fmt.Errorf("%w: %w: cannot store %s value in %s column %s.%s",
			ErrConstraint, ErrTypeMismatch, strictStorageClassName(raw), typeLabel, ts.Name, colName)
	}
	return fmt.Errorf("%w: %s", ErrTypeMismatch, fallbackMsg)
}

func checkStrictTableRowIntegrity(ts *tableSchema, rowLabel string, vals []Value, addIssue func(string, ...any)) {
	if ts == nil || !ts.Strict {
		return
	}
	for ci, col := range ts.Columns {
		if ci >= len(vals) {
			break
		}
		if err := validateStrictColumnValue(ts.Name, col, vals[ci]); err != nil {
			addIssue("STRICT table %s %s violates %s type on column %s: got %s",
				ts.Name, rowLabel, col.StrictType, col.Name, strictStorageClassName(vals[ci]))
		}
	}
}

// ----------------------------------------------------------------------------
// 2. Expression Index SQLite3 Parenthesization, IN(...) Multi-Seek Pushdown,
//    Reverse Index Scan, ORDER BY <expr> Scan Pushdown & Covering Expressions
// ----------------------------------------------------------------------------

// hasBalancedOuterParens reports whether raw starts with '(' and its matching ')' is the very last byte.
func hasBalancedOuterParens(raw string) bool {
	s := strings.TrimSpace(raw)
	if len(s) < 2 || s[0] != '(' || s[len(s)-1] != ')' {
		return false
	}
	depth := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch c {
		case '\'', '"', '`':
			quote := c
			i++
			for i < len(s) {
				if s[i] == quote {
					if i+1 < len(s) && s[i+1] == quote {
						i += 2
						continue
					}
					break
				}
				i++
			}
		case '[':
			for i < len(s) && s[i] != ']' {
				i++
			}
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 && i < len(s)-1 {
				return false
			}
			if depth < 0 {
				return false
			}
		}
	}
	return depth == 0
}

func formatIndexedColumnExprSQL(col IndexedColumn) string {
	if col.Expr == nil {
		return formatSQLIdent(col.Name)
	}
	exprSQL := strings.TrimSpace(col.RawExpr)
	if exprSQL == "" {
		exprSQL = formatExprSQL(col.Expr)
	}
	// SQLite 3 grammar requires any non-function-call index expression to be wrapped in (...)
	// in sqlite_schema (e.g. CREATE INDEX idx ON tbl((price * qty)) or ((doc ->> '$.tier'))).
	if _, isFC := col.Expr.(*FuncCallExpr); !isFC && !hasBalancedOuterParens(exprSQL) {
		exprSQL = "(" + exprSQL + ")"
	}
	return exprSQL
}

func indexStmtNeedsCanonicalSQL(stmt *CreateIndexStmt) bool {
	if stmt == nil {
		return false
	}
	if stmt.Schema != "" {
		return true
	}
	for _, col := range stmt.Columns {
		if col.Expr != nil {
			if _, isFC := col.Expr.(*FuncCallExpr); !isFC && !hasBalancedOuterParens(col.RawExpr) {
				return true
			}
		}
	}
	return false
}

func dedupAndSortValuesAsc(vals []Value) []Value {
	if len(vals) == 0 {
		return nil
	}
	cp := make([]Value, len(vals))
	copy(cp, vals)
	sort.Slice(cp, func(i, j int) bool {
		return CompareValues(cp[i], cp[j]) < 0
	})
	out := cp[:0]
	for _, v := range cp {
		if len(out) == 0 || CompareValues(out[len(out)-1], v) != 0 {
			out = append(out, v)
		}
	}
	return out
}

func intersectSortedValues(a, b []Value) []Value {
	var out []Value
	i, j := 0, 0
	for i < len(a) && j < len(b) {
		cmp := CompareValues(a[i], b[j])
		if cmp == 0 {
			out = append(out, a[i])
			i++
			j++
		} else if cmp < 0 {
			i++
		} else {
			j++
		}
	}
	return out
}

func dedupAndSortInt64s(vals []int64) []int64 {
	if len(vals) == 0 {
		return nil
	}
	cp := make([]int64, len(vals))
	copy(cp, vals)
	sort.Slice(cp, func(i, j int) bool { return cp[i] < cp[j] })
	out := cp[:0]
	for _, v := range cp {
		if len(out) == 0 || out[len(out)-1] != v {
			out = append(out, v)
		}
	}
	return out
}

func intersectSortedInt64s(a, b []int64) []int64 {
	var out []int64
	i, j := 0, 0
	for i < len(a) && j < len(b) {
		if a[i] == b[j] {
			out = append(out, a[i])
			i++
			j++
		} else if a[i] < b[j] {
			i++
		} else {
			j++
		}
	}
	return out
}

func extractInConjunctPredicate(
	ts *tableSchema,
	alias string,
	n *InExpr,
	evalConst func(Expr) (Value, bool),
	resolvePlainCol func(Expr) (int, bool, bool),
	recordPlainOp func(int, bool, BinaryOp, Value) bool,
	recordExprOp func(Expr, BinaryOp, Value) bool,
	res *tableIndexPredicates,
) bool {
	if n == nil || n.Not || n.Subquery != nil {
		return true
	}
	if len(n.List) == 0 {
		res.impossible = true
		return false
	}

	rawItems := make([]Value, 0, len(n.List))
	for _, item := range n.List {
		v, ok := evalConst(item)
		if !ok {
			// Non-constant IN item: leave for row-level filter evaluation.
			return true
		}
		if !v.IsNull() {
			rawItems = append(rawItems, v)
		}
	}
	if len(rawItems) == 0 {
		// x IN (NULL, ...) with 0 non-NULL constants can never evaluate to TRUE.
		res.impossible = true
		return false
	}

	if ci, isRID, okCol := resolvePlainCol(n.Expr); okCol {
		if isRID {
			var ids []int64
			for _, rv := range rawItems {
				co := ApplyAffinity(rv, AffinityInteger)
				if co.Kind() == KindInt64 {
					ids = append(ids, co.Int64())
				}
			}
			ids = dedupAndSortInt64s(ids)
			if len(ids) == 0 {
				res.impossible = true
				return false
			}
			if res.hasRowIDEq {
				found := false
				for _, id := range ids {
					if id == res.rowIDVal {
						found = true
						break
					}
				}
				if !found {
					res.impossible = true
					return false
				}
				return true
			}
			if res.hasRowIDIn {
				ids = intersectSortedInt64s(res.rowIDInVals, ids)
				if len(ids) == 0 {
					res.impossible = true
					return false
				}
			}
			if len(ids) == 1 {
				res.hasRowIDIn = false
				res.rowIDInVals = nil
				return recordPlainOp(ci, true, OpEq, IntValue(ids[0]))
			}
			res.hasRowIDIn = true
			res.rowIDInVals = ids
			if ci >= 0 {
				vals := make([]Value, len(ids))
				for i, id := range ids {
					vals[i] = IntValue(id)
				}
				if res.inByCol == nil {
					res.inByCol = make(map[int][]Value)
				}
				res.inByCol[ci] = vals
			}
			return true
		}

		coerced := make([]Value, len(rawItems))
		for i, rv := range rawItems {
			coerced[i] = applyColumnValueAffinity(ts.Columns[ci], rv)
		}
		vals := dedupAndSortValuesAsc(coerced)
		if eqV, hasEq := res.eqByCol[ci]; hasEq {
			vals = intersectSortedValues([]Value{eqV}, vals)
			if len(vals) == 0 {
				res.impossible = true
				return false
			}
			return true
		}
		if res.inByCol != nil {
			if prev, exists := res.inByCol[ci]; exists {
				vals = intersectSortedValues(prev, vals)
				if len(vals) == 0 {
					res.impossible = true
					return false
				}
			}
		}
		if len(vals) == 1 {
			if res.inByCol != nil {
				delete(res.inByCol, ci)
			}
			return recordPlainOp(ci, false, OpEq, vals[0])
		}
		if res.inByCol == nil {
			res.inByCol = make(map[int][]Value)
		}
		res.inByCol[ci] = vals
		return true
	}

	if exprReferencesOnlyTable(ts, alias, n.Expr) {
		sig := normalizeIndexExpr(ts, alias, n.Expr)
		vals := dedupAndSortValuesAsc(rawItems)
		if eqV, hasEq := res.eqByExpr[sig]; hasEq {
			vals = intersectSortedValues([]Value{eqV}, vals)
			if len(vals) == 0 {
				res.impossible = true
				return false
			}
			return true
		}
		if res.inByExpr != nil {
			if prev, exists := res.inByExpr[sig]; exists {
				vals = intersectSortedValues(prev, vals)
				if len(vals) == 0 {
					res.impossible = true
					return false
				}
			}
		}
		if len(vals) == 1 {
			if res.inByExpr != nil {
				delete(res.inByExpr, sig)
			}
			return recordExprOp(n.Expr, OpEq, vals[0])
		}
		if res.inByExpr == nil {
			res.inByExpr = make(map[string][]Value)
		}
		res.inByExpr[sig] = vals
	}
	return true
}

func reconcileEqAndInPredicates(res *tableIndexPredicates) {
	if res == nil || res.impossible {
		return
	}
	if res.hasRowIDEq && res.hasRowIDIn {
		matched := false
		for _, id := range res.rowIDInVals {
			if id == res.rowIDVal {
				matched = true
				break
			}
		}
		if !matched {
			res.impossible = true
			return
		}
		res.hasRowIDIn = false
		res.rowIDInVals = nil
	}
	for ci, eqV := range res.eqByCol {
		if inVals, ok := res.inByCol[ci]; ok {
			if len(intersectSortedValues([]Value{eqV}, inVals)) == 0 {
				res.impossible = true
				return
			}
			delete(res.inByCol, ci)
		}
	}
	for sig, eqV := range res.eqByExpr {
		if inVals, ok := res.inByExpr[sig]; ok {
			if len(intersectSortedValues([]Value{eqV}, inVals)) == 0 {
				res.impossible = true
				return
			}
			delete(res.inByExpr, sig)
		}
	}
}

func (e *Engine) extractExplainInTargets(
	ctx context.Context,
	ts *tableSchema,
	alias string,
	where Expr,
	params []NamedParam,
) (hasRowIDIn bool, inCols map[int]bool, inExprs map[string]bool) {
	if where == nil || ts == nil {
		return false, nil, nil
	}
	resolveTargetCol := func(ex Expr) (ci int, isRowID bool, ok bool) {
		id, isID := ex.(*IdentExpr)
		if !isID {
			return -1, false, false
		}
		if id.Table != "" {
			tMatch := strings.EqualFold(id.Table, ts.Name) || (alias != "" && strings.EqualFold(id.Table, alias))
			if !tMatch {
				return -1, false, false
			}
		}
		cLow := strings.ToLower(id.Name)
		if idx, exists := ts.ColIndex[cLow]; exists {
			if idx == ts.RowIDColIdx && !ts.WithoutRowID {
				return idx, true, true
			}
			return idx, false, true
		}
		if isRowIDPseudoCol(cLow) && !ts.WithoutRowID {
			return -1, true, true
		}
		return -1, false, false
	}

	for _, conj := range splitConjuncts(where) {
		n, ok := conj.(*InExpr)
		if !ok || n == nil || n.Not || n.Subquery != nil || len(n.List) == 0 {
			continue
		}
		sawSarg := false
		validList := true
		for _, item := range n.List {
			if exprReferencesIdentCtx(ctx, item) {
				validList = false
				break
			}
			if _, _, sarg := e.isSargableExplainValue(ctx, item, params); sarg {
				sawSarg = true
			}
		}
		if !validList || !sawSarg {
			continue
		}
		if ci, isRID, okCol := resolveTargetCol(n.Expr); okCol {
			if isRID {
				hasRowIDIn = true
				continue
			}
			if inCols == nil {
				inCols = make(map[int]bool)
			}
			inCols[ci] = true
			continue
		}
		if exprReferencesOnlyTable(ts, alias, n.Expr) {
			if inExprs == nil {
				inExprs = make(map[string]bool)
			}
			inExprs[normalizeIndexExpr(ts, alias, n.Expr)] = true
		}
	}
	return hasRowIDIn, inCols, inExprs
}

func (e *Engine) chooseExplainRowIDInPlan(
	ctx context.Context,
	ts *tableSchema,
	alias string,
	where Expr,
	params []NamedParam,
	eqCols map[int]bool,
	eqExprs map[string]bool,
	covSpec *coveringScanSpec,
) (hasRowIDIn bool, bestIdx *indexSchema, eqPrefixLen int) {
	hasRowIDIn, inCols, inExprs := e.extractExplainInTargets(ctx, ts, alias, where, params)
	if hasRowIDIn {
		return true, nil, 0
	}
	if len(inCols) == 0 && len(inExprs) == 0 {
		return false, nil, 0
	}
	hasColEq := func(ci int) bool { return eqCols[ci] }
	hasExprEq := func(sig string) bool { return eqExprs[sig] }
	hasColIn := func(ci int) bool { return inCols[ci] }
	hasExprIn := func(sig string) bool { return inExprs[sig] }

	bestOrd := -1
	bestEq := 0
	bestScore := 0
	for i, idx := range ts.Indexes {
		if idx.IsPartial && !queryImpliesPartialPredicate(ts, alias, where, idx.Where) {
			continue
		}
		eqCount := 0
		for slot := range idx.ColIndices {
			if indexSlotMatchesEq(ts, idx, slot, hasColEq, hasExprEq) {
				eqCount++
			} else {
				break
			}
		}
		if eqCount >= len(idx.ColIndices) || !indexSlotMatchesIn(ts, idx, eqCount, hasColIn, hasExprIn) {
			continue
		}
		score := (eqCount + 1) * 8
		if isCoveringRowIDOrExprIndex(ts, idx, covSpec) {
			score += 2
		}
		if idx.IsPartial {
			score++
		}
		if score > bestScore {
			bestScore = score
			bestOrd = i
			bestEq = eqCount
		}
	}
	if bestOrd < 0 {
		return false, nil, 0
	}
	return false, ts.Indexes[bestOrd], bestEq
}

func (e *Engine) chooseExplainWithoutRowIDInPlan(
	ctx context.Context,
	ts *tableSchema,
	alias string,
	where Expr,
	params []NamedParam,
	pkEqCount int,
	eqCols map[int]bool,
	eqExprs map[string]bool,
) (usePKIn bool, bestIdx *indexSchema, idxEqPrefixLen int) {
	_, inCols, inExprs := e.extractExplainInTargets(ctx, ts, alias, where, params)
	if len(inCols) == 0 && len(inExprs) == 0 {
		return false, nil, 0
	}
	if pkEqCount < len(ts.PKColIndices) && inCols[ts.PKColIndices[pkEqCount]] && pkEqCount+1 == len(ts.PKColIndices) {
		return true, nil, 0
	}
	hasColEq := func(ci int) bool { return eqCols[ci] }
	hasExprEq := func(sig string) bool { return eqExprs[sig] }
	hasColIn := func(ci int) bool { return inCols[ci] }
	hasExprIn := func(sig string) bool { return inExprs[sig] }

	bestOrd := -1
	bestEq := 0
	bestScore := 0
	for i, idx := range ts.Indexes {
		if idx.IsPartial && !queryImpliesPartialPredicate(ts, alias, where, idx.Where) {
			continue
		}
		eqCount := 0
		for slot := range idx.ColIndices {
			if indexSlotMatchesEq(ts, idx, slot, hasColEq, hasExprEq) {
				eqCount++
			} else {
				break
			}
		}
		if eqCount >= len(idx.ColIndices) || !indexSlotMatchesIn(ts, idx, eqCount, hasColIn, hasExprIn) {
			continue
		}
		score := (eqCount + 1) * 8
		if idx.IsPartial {
			score++
		}
		if score > bestScore {
			bestScore = score
			bestOrd = i
			bestEq = eqCount
		}
	}
	if bestOrd >= 0 {
		return false, ts.Indexes[bestOrd], bestEq
	}
	if pkEqCount < len(ts.PKColIndices) && inCols[ts.PKColIndices[pkEqCount]] {
		return true, nil, 0
	}
	return false, nil, 0
}

func indexSlotMatchesIn(
	ts *tableSchema,
	idx *indexSchema,
	slot int,
	hasColIn func(colIdx int) bool,
	hasExprIn func(sig string) bool,
) bool {
	if slot < 0 || slot >= len(idx.ColIndices) {
		return false
	}
	if slot < len(idx.Columns) && !isBinaryCollation(idx.Columns[slot].Collation) {
		return false
	}
	ci := idx.ColIndices[slot]
	if ci >= 0 {
		if ci < len(ts.Columns) && !isBinaryCollation(ts.Columns[ci].Collation) {
			return false
		}
		return hasColIn != nil && hasColIn(ci)
	}
	if slot < len(idx.ColExprs) && idx.ColExprs[slot] != nil && hasExprIn != nil {
		return hasExprIn(normalizeIndexExpr(ts, "", idx.ColExprs[slot]))
	}
	return false
}

func extractIndexInValues(ts *tableSchema, idx *indexSchema, slot int, preds tableIndexPredicates) []Value {
	if slot < 0 || slot >= len(idx.ColIndices) {
		return nil
	}
	var vals []Value
	ci := idx.ColIndices[slot]
	if ci >= 0 {
		vals = preds.inByCol[ci]
	} else if slot < len(idx.ColExprs) && idx.ColExprs[slot] != nil {
		vals = preds.inByExpr[normalizeIndexExpr(ts, "", idx.ColExprs[slot])]
	}
	if len(vals) == 0 {
		return nil
	}
	if slot < len(idx.Desc) && idx.Desc[slot] {
		rev := make([]Value, len(vals))
		for i := range vals {
			rev[i] = vals[len(vals)-1-i]
		}
		return rev
	}
	return vals
}

func chooseBestRowIDIndexInPlan(
	ts *tableSchema,
	preds tableIndexPredicates,
	alias string,
	where Expr,
	covSpec *coveringScanSpec,
) (bestIdx *indexSchema, eqPrefix []Value, inVals []Value) {
	if len(preds.inByCol) == 0 && len(preds.inByExpr) == 0 {
		return nil, nil, nil
	}
	hasColEq := func(ci int) bool { _, ok := preds.eqByCol[ci]; return ok }
	hasExprEq := func(sig string) bool { _, ok := preds.eqByExpr[sig]; return ok }
	hasColIn := func(ci int) bool { return len(preds.inByCol[ci]) > 0 }
	hasExprIn := func(sig string) bool { return len(preds.inByExpr[sig]) > 0 }

	bestOrd := -1
	bestEq := 0
	bestScore := 0
	for i, idx := range ts.Indexes {
		if idx.IsPartial && !queryImpliesPartialPredicate(ts, alias, where, idx.Where) {
			continue
		}
		eqCount := 0
		for slot := range idx.ColIndices {
			if indexSlotMatchesEq(ts, idx, slot, hasColEq, hasExprEq) {
				eqCount++
			} else {
				break
			}
		}
		if eqCount >= len(idx.ColIndices) || !indexSlotMatchesIn(ts, idx, eqCount, hasColIn, hasExprIn) {
			continue
		}
		score := (eqCount + 1) * 8
		if isCoveringRowIDOrExprIndex(ts, idx, covSpec) {
			score += 2
		}
		if idx.IsPartial {
			score++
		}
		if score > bestScore {
			bestScore = score
			bestOrd = i
			bestEq = eqCount
		}
	}
	if bestOrd < 0 {
		return nil, nil, nil
	}
	idx := ts.Indexes[bestOrd]
	pref, _ := extractIndexPrefixAndRange(ts, idx, bestEq, false, preds)
	iv := extractIndexInValues(ts, idx, bestEq, preds)
	if len(iv) == 0 {
		return nil, nil, nil
	}
	return idx, pref, iv
}

func chooseBestWithoutRowIDInPlan(
	ts *tableSchema,
	pkEqPrefix []Value,
	preds tableIndexPredicates,
	alias string,
	where Expr,
) (usePKIn bool, pkInVals []Value, bestIdx *indexSchema, idxEqPrefix []Value, idxInVals []Value) {
	if len(preds.inByCol) == 0 && len(preds.inByExpr) == 0 {
		return false, nil, nil, nil, nil
	}
	if len(pkEqPrefix) < len(ts.PKColIndices) {
		nextPKCol := ts.PKColIndices[len(pkEqPrefix)]
		if iv := preds.inByCol[nextPKCol]; len(iv) > 0 && len(pkEqPrefix)+1 == len(ts.PKColIndices) {
			if len(pkEqPrefix) < len(ts.PKDesc) && ts.PKDesc[len(pkEqPrefix)] {
				rev := make([]Value, len(iv))
				for i := range iv {
					rev[i] = iv[len(iv)-1-i]
				}
				iv = rev
			}
			return true, iv, nil, nil, nil
		}
	}

	hasColEq := func(ci int) bool { _, ok := preds.eqByCol[ci]; return ok }
	hasExprEq := func(sig string) bool { _, ok := preds.eqByExpr[sig]; return ok }
	hasColIn := func(ci int) bool { return len(preds.inByCol[ci]) > 0 }
	hasExprIn := func(sig string) bool { return len(preds.inByExpr[sig]) > 0 }

	bestOrd := -1
	bestEq := 0
	bestScore := 0
	for i, idx := range ts.Indexes {
		if idx.IsPartial && !queryImpliesPartialPredicate(ts, alias, where, idx.Where) {
			continue
		}
		eqCount := 0
		for slot := range idx.ColIndices {
			if indexSlotMatchesEq(ts, idx, slot, hasColEq, hasExprEq) {
				eqCount++
			} else {
				break
			}
		}
		if eqCount >= len(idx.ColIndices) || !indexSlotMatchesIn(ts, idx, eqCount, hasColIn, hasExprIn) {
			continue
		}
		score := (eqCount + 1) * 8
		if idx.IsPartial {
			score++
		}
		if score > bestScore {
			bestScore = score
			bestOrd = i
			bestEq = eqCount
		}
	}
	if bestOrd >= 0 {
		idx := ts.Indexes[bestOrd]
		pref, _ := extractIndexPrefixAndRange(ts, idx, bestEq, false, preds)
		iv := extractIndexInValues(ts, idx, bestEq, preds)
		if len(iv) > 0 {
			return false, nil, idx, pref, iv
		}
	}
	if len(pkEqPrefix) < len(ts.PKColIndices) {
		nextPKCol := ts.PKColIndices[len(pkEqPrefix)]
		if iv := preds.inByCol[nextPKCol]; len(iv) > 0 {
			if len(pkEqPrefix) < len(ts.PKDesc) && ts.PKDesc[len(pkEqPrefix)] {
				rev := make([]Value, len(iv))
				for i := range iv {
					rev[i] = iv[len(iv)-1-i]
				}
				iv = rev
			}
			return true, iv, nil, nil, nil
		}
	}
	return false, nil, nil, nil, nil
}

func (e *Engine) execRowIDMultiGetByIDs(
	ctx context.Context,
	ts *tableSchema,
	ids []int64,
	matchesFilter func(rowSlice) (bool, error),
) ([]rowSlice, error) {
	var out []rowSlice
	for _, rid := range ids {
		if ctx != nil {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		payload, exists, err := e.pager.tableGet(ts.RootPage, rid)
		if err != nil {
			return nil, err
		}
		if !exists {
			continue
		}
		vals, err := decodeTableRow(ts, rid, payload)
		if err != nil {
			return nil, err
		}
		rs := rowSlice{rowid: rid, hasRowID: true, values: vals}
		ok, err := matchesFilter(rs)
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, rs)
		}
	}
	return out, nil
}

func (e *Engine) execRowIDIndexMultiSeekIn(
	ctx context.Context,
	ts *tableSchema,
	idx *indexSchema,
	eqPrefix []Value,
	inVals []Value,
	useCovering bool,
	matchesFilter func(rowSlice) (bool, error),
) ([]rowSlice, error) {
	var out []rowSlice
	seen := make(map[int64]bool, len(inVals))
	probe := make([]Value, len(eqPrefix)+1)
	copy(probe, eqPrefix)

	for _, iv := range inVals {
		if ctx != nil {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		probe[len(eqPrefix)] = iv
		err := e.pager.indexLookupEqual(idx.RootPage, probe, idx.Desc, func(entryKeys []Value, rowid int64) (bool, error) {
			if ctx != nil {
				if err := ctx.Err(); err != nil {
					return false, err
				}
			}
			if seen[rowid] {
				return true, nil
			}
			rs, exists, err := e.fetchRowSliceFromRowIDIndexEntry(ts, idx, entryKeys, rowid, useCovering)
			if err != nil || !exists {
				return true, err
			}
			seen[rowid] = true
			ok, err := matchesFilter(rs)
			if err != nil {
				return false, err
			}
			if ok {
				out = append(out, rs)
			}
			return true, nil
		})
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (e *Engine) execWithoutRowIDPKMultiSeekIn(
	ctx context.Context,
	ts *tableSchema,
	eqPrefix []Value,
	inVals []Value,
	matchesFilter func(rowSlice) (bool, error),
) ([]rowSlice, error) {
	var out []rowSlice
	probe := make([]Value, len(eqPrefix)+1)
	copy(probe, eqPrefix)

	if len(probe) == len(ts.PKColIndices) {
		for _, iv := range inVals {
			if ctx != nil {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
			}
			probe[len(eqPrefix)] = iv
			vals, exists, err := e.pager.clusteredGet(ts.RootPage, ts, probe)
			if err != nil {
				return nil, err
			}
			if !exists {
				continue
			}
			rs := rowSlice{hasRowID: false, values: vals}
			ok, err := matchesFilter(rs)
			if err != nil {
				return nil, err
			}
			if ok {
				out = append(out, rs)
			}
		}
		return out, nil
	}

	seen := make(map[string]bool)
	for _, iv := range inVals {
		if ctx != nil {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		probe[len(eqPrefix)] = iv
		err := e.pager.indexBTreeRangeScan(
			ts.RootPage,
			probe,
			false, Value{}, false,
			false, Value{}, false,
			false,
			ts.PKDesc,
			func(clustered []Value) (bool, error) {
				if ctx != nil {
					if err := ctx.Err(); err != nil {
						return false, err
					}
				}
				pk := extractPKFromClustered(ts, clustered)
				k := canonicalRowKey(pk)
				if seen[k] {
					return true, nil
				}
				seen[k] = true
				vals := decodeClusteredRow(ts, clustered)
				rs := rowSlice{hasRowID: false, values: vals}
				ok, err := matchesFilter(rs)
				if err != nil {
					return false, err
				}
				if ok {
					out = append(out, rs)
				}
				return true, nil
			},
		)
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (e *Engine) execWithoutRowIDIndexMultiSeekIn(
	ctx context.Context,
	ts *tableSchema,
	idx *indexSchema,
	eqPrefix []Value,
	inVals []Value,
	matchesFilter func(rowSlice) (bool, error),
) ([]rowSlice, error) {
	_, fullDesc, _ := withoutRowIDSecondaryLayout(ts, idx)
	var out []rowSlice
	seen := make(map[string]bool)
	probe := make([]Value, len(eqPrefix)+1)
	copy(probe, eqPrefix)

	for _, iv := range inVals {
		if ctx != nil {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		probe[len(eqPrefix)] = iv
		err := e.pager.indexBTreeRangeScan(
			idx.RootPage,
			probe,
			false, Value{}, false,
			false, Value{}, false,
			false,
			fullDesc,
			func(idxRec []Value) (bool, error) {
				if ctx != nil {
					if err := ctx.Err(); err != nil {
						return false, err
					}
				}
				pkVals := extractPKFromWithoutRowIDSecondaryRecord(ts, idx, idxRec)
				pkKey := canonicalRowKey(pkVals)
				if seen[pkKey] {
					return true, nil
				}
				vals, exists, err := e.pager.clusteredGet(ts.RootPage, ts, pkVals)
				if err != nil || !exists {
					return true, err
				}
				seen[pkKey] = true
				rs := rowSlice{hasRowID: false, values: vals}
				ok, err := matchesFilter(rs)
				if err != nil {
					return false, err
				}
				if ok {
					out = append(out, rs)
				}
				return true, nil
			},
		)
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// indexBTreeScanReverse traverses an Index B-Tree (0x0a/0x02) in exact reverse key order.
func (p *pager) indexBTreeScanReverse(rootPg uint32, fn func(keys []Value) (bool, error)) error {
	visited := make(map[uint32]bool)
	var walk func(pgno uint32) (bool, error)
	walk = func(pgno uint32) (bool, error) {
		if visited[pgno] {
			return false, fmt.Errorf("%w: cycle in reverse index b-tree scan at page %d", ErrCorruptPage, pgno)
		}
		visited[pgno] = true
		pg, err := p.parseBTreePage(pgno, true)
		if err != nil {
			return false, err
		}
		switch pg.pageType {
		case PageTypeLeafIndex:
			for i := len(pg.indexLeaf) - 1; i >= 0; i-- {
				cont, err := fn(pg.indexLeaf[i].keys)
				if err != nil || !cont {
					return false, err
				}
			}
			return true, nil
		case PageTypeInteriorIndex:
			cont, err := walk(pg.rightChild)
			if err != nil || !cont {
				return false, err
			}
			for i := len(pg.indexInterior) - 1; i >= 0; i-- {
				ic := pg.indexInterior[i]
				cont, err = fn(ic.entry.keys)
				if err != nil || !cont {
					return false, err
				}
				cont, err = walk(ic.leftChild)
				if err != nil || !cont {
					return false, err
				}
			}
			return true, nil
		default:
			return false, fmt.Errorf("%w: unexpected page type 0x%02x in reverse index scan", ErrCorruptPage, pg.pageType)
		}
	}
	_, err := walk(rootPg)
	return err
}

func (e *Engine) execRowIDOrderByIndexScan(
	ctx context.Context,
	ts *tableSchema,
	orderIdx *indexSchema,
	reverse bool,
	covSpec *coveringScanSpec,
	matchesFilter func(rowSlice) (bool, error),
) ([]rowSlice, error) {
	useCovering := isCoveringRowIDOrExprIndex(ts, orderIdx, covSpec)
	stopLim := -1
	if covSpec != nil {
		stopLim = covSpec.stopLimit
	}
	if stopLim == 0 {
		return nil, nil
	}
	var out []rowSlice
	visit := func(entryKeys []Value) (bool, error) {
		if ctx != nil {
			if err := ctx.Err(); err != nil {
				return false, err
			}
		}
		if len(entryKeys) == 0 {
			return true, nil
		}
		rowid := entryKeys[len(entryKeys)-1].Int64()
		rs, exists, err := e.fetchRowSliceFromRowIDIndexEntry(ts, orderIdx, entryKeys, rowid, useCovering)
		if err != nil || !exists {
			return true, err
		}
		ok, err := matchesFilter(rs)
		if err != nil {
			return false, err
		}
		if ok {
			out = append(out, rs)
			if stopLim > 0 && len(out) >= stopLim {
				return false, nil
			}
		}
		return true, nil
	}
	var err error
	if reverse {
		err = e.pager.indexBTreeScanReverse(orderIdx.RootPage, visit)
	} else {
		err = e.pager.indexBTreeScan(orderIdx.RootPage, visit)
	}
	return out, err
}

func (e *Engine) execWithoutRowIDOrderByIndexScan(
	ctx context.Context,
	ts *tableSchema,
	orderIdx *indexSchema,
	reverse bool,
	covSpec *coveringScanSpec,
	matchesFilter func(rowSlice) (bool, error),
) ([]rowSlice, error) {
	stopLim := -1
	if covSpec != nil {
		stopLim = covSpec.stopLimit
	}
	if stopLim == 0 {
		return nil, nil
	}
	var out []rowSlice
	visit := func(idxRec []Value) (bool, error) {
		if ctx != nil {
			if err := ctx.Err(); err != nil {
				return false, err
			}
		}
		pkVals := extractPKFromWithoutRowIDSecondaryRecord(ts, orderIdx, idxRec)
		vals, exists, err := e.pager.clusteredGet(ts.RootPage, ts, pkVals)
		if err != nil || !exists {
			return true, err
		}
		rs := rowSlice{hasRowID: false, values: vals}
		ok, err := matchesFilter(rs)
		if err != nil {
			return false, err
		}
		if ok {
			out = append(out, rs)
			if stopLim > 0 && len(out) >= stopLim {
				return false, nil
			}
		}
		return true, nil
	}
	var err error
	if reverse {
		err = e.pager.indexBTreeScanReverse(orderIdx.RootPage, visit)
	} else {
		err = e.pager.indexBTreeScan(orderIdx.RootPage, visit)
	}
	return out, err
}

func selectHasAggregatesOrWindows(stmt *SelectStmt) bool {
	if stmt == nil {
		return false
	}
	if len(stmt.GroupBy) > 0 || stmt.HasGroupingSets || stmt.Having != nil || stmt.Qualify != nil || len(stmt.NamedWindows) > 0 {
		return true
	}
	var wins []*WindowExpr
	for _, it := range stmt.Items {
		if it.Expr != nil {
			if exprContainsAggregate(it.Expr) {
				return true
			}
			collectWindowExprs(it.Expr, &wins)
			if len(wins) > 0 {
				return true
			}
		}
	}
	for _, ob := range stmt.OrderBy {
		if ob.Expr != nil {
			if exprContainsAggregate(ob.Expr) {
				return true
			}
			collectWindowExprs(ob.Expr, &wins)
			if len(wins) > 0 {
				return true
			}
		}
	}
	return false
}

func resolveSingleTableOrderByItems(stmt *SelectStmt, ts *tableSchema, alias string) ([]OrderByItem, bool) {
	if stmt == nil || ts == nil || len(stmt.OrderBy) == 0 || len(stmt.Joins) > 0 || len(stmt.Compounds) > 0 ||
		stmt.Distinct || selectHasAggregatesOrWindows(stmt) {
		return nil, false
	}
	hasStar := false
	for _, it := range stmt.Items {
		if it.Star || it.TableStar != "" {
			hasStar = true
			break
		}
	}
	out := make([]OrderByItem, len(stmt.OrderBy))
	for i, ob := range stmt.OrderBy {
		if ob.NullsFirst != nil || ob.Expr == nil {
			return nil, false
		}
		ex := ob.Expr
		if lit, ok := ex.(*LiteralExpr); ok && lit.Val.Kind() == KindInt64 && !hasStar {
			ord := int(lit.Val.Int64())
			if ord >= 1 && ord <= len(stmt.Items) && stmt.Items[ord-1].Expr != nil {
				ex = stmt.Items[ord-1].Expr
			}
		} else if id, ok := ex.(*IdentExpr); ok && id.Table == "" && id.Schema == "" {
			cLow := strings.ToLower(id.Name)
			if _, isCol := ts.ColIndex[cLow]; !isCol && !(!ts.WithoutRowID && isRowIDPseudoCol(cLow)) {
				for _, it := range stmt.Items {
					if !it.Star && it.TableStar == "" && it.Alias != "" && strings.EqualFold(it.Alias, id.Name) && it.Expr != nil {
						ex = it.Expr
						break
					}
				}
			}
		}
		out[i] = OrderByItem{
			Expr: ex,
			Desc: ob.Desc,
		}
	}
	return out, true
}

func matchIndexForOrderByScan(ts *tableSchema, alias string, orderBy []OrderByItem, idx *indexSchema) (matched bool, reverse bool) {
	if ts == nil || idx == nil || len(orderBy) == 0 || len(orderBy) > len(idx.ColIndices) {
		return false, false
	}
	for pos, ob := range orderBy {
		if ob.NullsFirst != nil {
			return false, false
		}
		if pos < len(idx.Columns) && !isBinaryCollation(idx.Columns[pos].Collation) {
			return false, false
		}
		ci := idx.ColIndices[pos]
		if ci >= 0 {
			if ci < len(ts.Columns) && !isBinaryCollation(ts.Columns[ci].Collation) {
				return false, false
			}
			id, ok := ob.Expr.(*IdentExpr)
			if !ok {
				return false, false
			}
			if id.Table != "" && !strings.EqualFold(id.Table, ts.Name) && (alias == "" || !strings.EqualFold(id.Table, alias)) {
				return false, false
			}
			resolvedCI, exists := ts.ColIndex[strings.ToLower(id.Name)]
			if !exists || resolvedCI != ci {
				return false, false
			}
		} else if pos < len(idx.ColExprs) && idx.ColExprs[pos] != nil {
			if !exprReferencesOnlyTable(ts, alias, ob.Expr) ||
				normalizeIndexExpr(ts, alias, ob.Expr) != normalizeIndexExpr(ts, "", idx.ColExprs[pos]) {
				return false, false
			}
		} else {
			return false, false
		}

		idxDesc := pos < len(idx.Desc) && idx.Desc[pos]
		needRev := ob.Desc != idxDesc
		if pos == 0 {
			reverse = needRev
		} else if needRev != reverse {
			return false, false
		}
	}
	return true, reverse
}

func chooseBestOrderByScanIndex(
	ts *tableSchema,
	alias string,
	where Expr,
	spec *coveringScanSpec,
) (*indexSchema, bool) {
	if ts == nil || len(ts.Indexes) == 0 || spec == nil || len(spec.orderBy) == 0 {
		return nil, false
	}
	var best *indexSchema
	bestRev := false
	bestCov := false

	for _, idx := range ts.Indexes {
		if idx.IsPartial && !queryImpliesPartialPredicate(ts, alias, where, idx.Where) {
			continue
		}
		ok, rev := matchIndexForOrderByScan(ts, alias, spec.orderBy, idx)
		if !ok {
			continue
		}
		cov := !ts.WithoutRowID && isCoveringRowIDOrExprIndex(ts, idx, spec)
		if best == nil {
			best = idx
			bestRev = rev
			bestCov = cov
			continue
		}
		if cov != bestCov {
			if cov {
				best = idx
				bestRev = rev
				bestCov = cov
			}
			continue
		}
		if idx.Stat1 != nil && best.Stat1 != nil && idx.Stat1.RowCount != best.Stat1.RowCount {
			if idx.Stat1.RowCount < best.Stat1.RowCount {
				best = idx
				bestRev = rev
				bestCov = cov
			}
			continue
		}
		if idx.IsPartial && !best.IsPartial {
			best = idx
			bestRev = rev
			bestCov = cov
			continue
		}
		if idx.IsPartial == best.IsPartial && len(idx.ColIndices) < len(best.ColIndices) {
			best = idx
			bestRev = rev
			bestCov = cov
		}
	}
	return best, bestRev
}

func computeOrderScanStopLimit(ctx context.Context, e *Engine, stmt *SelectStmt, params []NamedParam) int {
	if stmt == nil || stmt.Limit == nil {
		return -1
	}
	if exprReferencesIdentCtx(ctx, stmt.Limit) || (stmt.Offset != nil && exprReferencesIdentCtx(ctx, stmt.Offset)) {
		return -1
	}
	ec := &evalContext{ctx: ctx, engine: e, params: params}
	lv, err := evalExpr(ec, stmt.Limit)
	if err != nil || lv.IsNull() {
		return -1
	}
	limCo := ApplyAffinity(lv, AffinityInteger)
	if limCo.Kind() != KindInt64 {
		return -1
	}
	lim := limCo.Int64()
	if lim < 0 {
		return -1
	}
	var off int64
	if stmt.Offset != nil {
		ov, err := evalExpr(ec, stmt.Offset)
		if err != nil || ov.IsNull() {
			return -1
		}
		offCo := ApplyAffinity(ov, AffinityInteger)
		if offCo.Kind() != KindInt64 {
			return -1
		}
		off = offCo.Int64()
		if off < 0 {
			off = 0
		}
	}
	if lim == 0 {
		return 0
	}
	total := off + lim
	if total < 0 || total > int64(int(^uint(0)>>1)) {
		return -1
	}
	return int(total)
}

func selectCoveredByExprIndex(
	stmt *SelectStmt,
	schName string,
	ts *tableSchema,
	alias string,
	idx *indexSchema,
	colCovered func(int, map[int]bool) bool,
) bool {
	if stmt == nil || ts == nil || idx == nil || !idx.HasExprs {
		return false
	}
	if len(stmt.Joins) > 0 || len(stmt.Compounds) > 0 || stmt.HasGroupingSets {
		return false
	}

	coveredSigs := make(map[string]bool, len(idx.ColExprs))
	for slot, ex := range idx.ColExprs {
		if ex != nil && slot < len(idx.Columns) && isBinaryCollation(idx.Columns[slot].Collation) {
			coveredSigs[normalizeIndexExpr(ts, "", ex)] = true
		}
	}
	if len(coveredSigs) == 0 {
		return false
	}

	effName := ts.Name
	if alias != "" {
		effName = alias
	}
	matchesTableQualifier := func(schema, tbl string) bool {
		if schema != "" && schName != "" && !strings.EqualFold(schema, schName) {
			return false
		}
		return strings.EqualFold(tbl, effName) || strings.EqualFold(tbl, ts.Name)
	}

	okAll := true
	var walkExpr func(ex Expr, inTopScope bool)
	var walkSelect func(sel *SelectStmt, inTopScope bool)

	walkWindowSpec := func(ws WindowSpec, inTopScope bool) {
		for _, pb := range ws.PartitionBy {
			walkExpr(pb, inTopScope)
		}
		for _, ob := range ws.OrderBy {
			walkExpr(ob.Expr, inTopScope)
		}
		if ws.Frame != nil {
			walkExpr(ws.Frame.Start.Offset, inTopScope)
			walkExpr(ws.Frame.End.Offset, inTopScope)
		}
	}

	walkExpr = func(ex Expr, inTopScope bool) {
		if ex == nil || !okAll {
			return
		}
		if inTopScope && exprReferencesOnlyTable(ts, alias, ex) && coveredSigs[normalizeIndexExpr(ts, alias, ex)] {
			return
		}
		switch n := ex.(type) {
		case *IdentExpr:
			if n.Table != "" && !matchesTableQualifier(n.Schema, n.Table) {
				return
			}
			cLow := strings.ToLower(n.Name)
			if ci, exists := ts.ColIndex[cLow]; exists {
				if !colCovered(ci, nil) {
					okAll = false
				}
			}
		case *UnaryExpr:
			walkExpr(n.Expr, inTopScope)
		case *BinaryExpr:
			walkExpr(n.Left, inTopScope)
			walkExpr(n.Right, inTopScope)
		case *IsNullExpr:
			walkExpr(n.Expr, inTopScope)
		case *BetweenExpr:
			walkExpr(n.Expr, inTopScope)
			walkExpr(n.Low, inTopScope)
			walkExpr(n.High, inTopScope)
		case *InExpr:
			walkExpr(n.Expr, inTopScope)
			for _, it := range n.List {
				walkExpr(it, inTopScope)
			}
			if n.Subquery != nil {
				walkSelect(n.Subquery, false)
			}
		case *RowValueExpr:
			for _, el := range n.Elems {
				walkExpr(el, inTopScope)
			}
		case *LikeExpr:
			walkExpr(n.Expr, inTopScope)
			walkExpr(n.Pattern, inTopScope)
			walkExpr(n.Escape, inTopScope)
		case *MatchExpr:
			walkExpr(n.Expr, inTopScope)
			walkExpr(n.Pattern, inTopScope)
		case *FuncCallExpr:
			for _, a := range n.Args {
				walkExpr(a, inTopScope)
			}
			for _, wg := range n.WithinGroup {
				walkExpr(wg.Expr, inTopScope)
			}
			walkExpr(n.Filter, inTopScope)
		case *WindowExpr:
			if n.Func != nil {
				walkExpr(n.Func, inTopScope)
			}
			walkExpr(n.Filter, inTopScope)
			walkWindowSpec(n.Spec, inTopScope)
		case *CaseExpr:
			walkExpr(n.Operand, inTopScope)
			for _, w := range n.Whens {
				walkExpr(w.Cond, inTopScope)
				walkExpr(w.Then, inTopScope)
			}
			walkExpr(n.Else, inTopScope)
		case *CastExpr:
			walkExpr(n.Expr, inTopScope)
		case *SubqueryExpr:
			walkSelect(n.Select, false)
		}
	}

	walkSelect = func(sel *SelectStmt, inTopScope bool) {
		if sel == nil || !okAll {
			return
		}
		if sel.With != nil {
			for _, cte := range sel.With.CTEs {
				walkSelect(cte.Select, false)
			}
		}
		for _, it := range sel.Items {
			if it.Star {
				if inTopScope {
					for ci := range ts.Columns {
						if !colCovered(ci, nil) {
							okAll = false
							return
						}
					}
				}
			} else if it.TableStar != "" {
				if matchesTableQualifier(it.SchemaStar, it.TableStar) {
					for ci := range ts.Columns {
						if !colCovered(ci, nil) {
							okAll = false
							return
						}
					}
				}
			} else {
				walkExpr(it.Expr, inTopScope)
			}
		}
		for _, row := range sel.ValuesRows {
			for _, ex := range row {
				walkExpr(ex, inTopScope)
			}
		}
		if sel.From != nil && sel.From.Subquery != nil {
			walkSelect(sel.From.Subquery, false)
		}
		for _, jc := range sel.Joins {
			if jc.Right.Subquery != nil {
				walkSelect(jc.Right.Subquery, false)
			}
			walkExpr(jc.On, inTopScope)
		}
		walkExpr(sel.Where, inTopScope)
		for _, gb := range sel.GroupBy {
			walkExpr(gb, inTopScope)
		}
		walkExpr(sel.Having, inTopScope)
		walkExpr(sel.Qualify, inTopScope)
		for _, nw := range sel.NamedWindows {
			walkWindowSpec(nw.Spec, inTopScope)
		}
		for _, ob := range sel.OrderBy {
			walkExpr(ob.Expr, inTopScope)
		}
		walkExpr(sel.Limit, inTopScope)
		walkExpr(sel.Offset, inTopScope)
	}

	walkSelect(stmt, true)
	return okAll
}

func isCoveringRowIDOrExprIndex(ts *tableSchema, idx *indexSchema, spec *coveringScanSpec) bool {
	if isCoveringRowIDIndex(ts, idx, spec) {
		return true
	}
	if spec == nil || !spec.allowCovering || spec.stmt == nil || ts == nil || ts.WithoutRowID || ts.RootPage <= 1 || idx == nil || !idx.HasExprs {
		return false
	}
	colCovered := func(ci int, _ map[int]bool) bool {
		if ci < 0 || ci >= len(ts.Columns) {
			return false
		}
		if ci == ts.RowIDColIdx {
			return true
		}
		if isBinaryCollation(ts.Columns[ci].Collation) {
			for slot, idxCI := range idx.ColIndices {
				if idxCI == ci && (slot >= len(idx.ColExprs) || idx.ColExprs[slot] == nil) &&
					slot < len(idx.Columns) && isBinaryCollation(idx.Columns[slot].Collation) {
					return true
				}
			}
		}
		return false
	}
	return selectCoveredByExprIndex(spec.stmt, spec.schName, ts, spec.alias, idx, colCovered)
}

func buildCoveringRowSlice(ts *tableSchema, idx *indexSchema, entryKeys []Value, rowid int64) (rowSlice, error) {
	vals, err := reconstructRowFromCoveringIndex(ts, idx, entryKeys, rowid)
	if err != nil {
		return rowSlice{}, err
	}
	rs := rowSlice{
		rowid:    rowid,
		hasRowID: true,
		values:   vals,
	}
	if idx != nil && idx.HasExprs {
		exprMap := make(map[string]Value, len(idx.ColExprs))
		for k, ex := range idx.ColExprs {
			if ex != nil && k < len(entryKeys) && k < len(idx.Columns) && isBinaryCollation(idx.Columns[k].Collation) {
				exprMap[normalizeIndexExpr(ts, "", ex)] = entryKeys[k]
			}
		}
		if len(exprMap) > 0 {
			rs.coveredTS = ts
			rs.coveredExprs = exprMap
		}
	}
	return rs, nil
}

func (e *Engine) fetchRowSliceFromRowIDIndexEntry(
	ts *tableSchema,
	idx *indexSchema,
	entryKeys []Value,
	rowid int64,
	useCovering bool,
) (rowSlice, bool, error) {
	if useCovering {
		rs, err := buildCoveringRowSlice(ts, idx, entryKeys, rowid)
		if err != nil {
			return rowSlice{}, false, err
		}
		return rs, true, nil
	}
	payload, exists, err := e.pager.tableGet(ts.RootPage, rowid)
	if err != nil || !exists {
		return rowSlice{}, false, err
	}
	vals, err := decodeTableRow(ts, rowid, payload)
	if err != nil {
		return rowSlice{}, false, err
	}
	return rowSlice{rowid: rowid, hasRowID: true, values: vals}, true, nil
}

func lookupCoveredExprValue(ec *evalContext, e Expr) (Value, bool) {
	if ec == nil || e == nil {
		return Value{}, false
	}
	row := ec.row
	if row == nil && len(ec.groupRows) > 0 {
		row = ec.groupRows[0]
	}
	if row == nil || len(row.slices) != 1 || len(ec.bindings) != 1 {
		return Value{}, false
	}
	rs := row.slices[0]
	if rs.coveredExprs == nil || rs.isNullRow || rs.coveredTS == nil {
		return Value{}, false
	}
	switch e.(type) {
	case *LiteralExpr, *PlaceholderExpr, *IdentExpr:
		return Value{}, false
	}
	b := ec.bindings[0]
	if b.schema != rs.coveredTS {
		return Value{}, false
	}
	if !exprReferencesOnlyTable(rs.coveredTS, b.alias, e) {
		return Value{}, false
	}
	v, ok := rs.coveredExprs[normalizeIndexExpr(rs.coveredTS, b.alias, e)]
	return v, ok
}

// ----------------------------------------------------------------------------
// 3. Ordered-Set & Statistical Quantile Aggregates
//    (PERCENTILE_CONT, PERCENTILE_DISC, MEDIAN, MODE)
// ----------------------------------------------------------------------------

func isOrderedSetQuantileFuncName(up string) bool {
	switch up {
	case "PERCENTILE_CONT", "PERCENTILE_DISC", "MEDIAN", "MODE":
		return true
	default:
		return false
	}
}

func (p *parser) parseOptionalWithinGroupClause(fc *FuncCallExpr) error {
	if !p.matchKeyword("WITHIN") {
		return nil
	}
	if err := p.expectKeyword("GROUP"); err != nil {
		return err
	}
	if _, err := p.expectKind(tokLParen, "("); err != nil {
		return err
	}
	if err := p.expectKeyword("ORDER"); err != nil {
		return err
	}
	if err := p.expectKeyword("BY"); err != nil {
		return err
	}
	obs, err := p.parseOrderByItems()
	if err != nil {
		return err
	}
	if _, err := p.expectKind(tokRParen, ")"); err != nil {
		return err
	}
	if !isOrderedSetQuantileFuncName(fc.Name) {
		return fmt.Errorf("%w: WITHIN GROUP is not supported for function %s", ErrSyntax, fc.Name)
	}
	fc.WithinGroup = obs
	return nil
}

func evalQuantileFractionArg(subEC *evalContext, pExpr Expr, rows []*evalRow, funcName string) (float64, bool, error) {
	savedRow := subEC.row
	defer func() { subEC.row = savedRow }()

	if len(rows) > 0 {
		subEC.row = rows[0]
	} else {
		if exprReferencesIdentCtx(subEC.ctx, pExpr) {
			return 0, true, nil
		}
		subEC.row = nil
	}
	pv, err := evalExpr(subEC, pExpr)
	if err != nil {
		return 0, false, err
	}
	if pv.IsNull() {
		return 0, true, nil
	}
	f, ok := strictNumericFloat(pv)
	if !ok {
		return 0, false, fmt.Errorf("%w: %s fraction must be numeric", ErrTypeMismatch, funcName)
	}
	if math.IsNaN(f) || math.IsInf(f, 0) || f < 0.0 || f > 1.0 {
		return 0, false, fmt.Errorf("%w: %s fraction %v out of range [0.0, 1.0]", ErrConstraint, funcName, f)
	}
	return f, false, nil
}

func strictNumericFloat(v Value) (float64, bool) {
	switch v.Kind() {
	case KindInt64:
		return float64(v.Int64()), true
	case KindFloat64:
		if math.IsNaN(v.Float64()) || math.IsInf(v.Float64(), 0) {
			return 0, false
		}
		return v.Float64(), true
	case KindText:
		if isStrictSQLiteDecimalString(v.Text()) {
			if f, err := strconv.ParseFloat(strings.TrimSpace(v.Text()), 64); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) {
				return f, true
			}
		}
		return 0, false
	default:
		return 0, false
	}
}

func collectOrderedSetValues(subEC *evalContext, valExpr Expr, distinct bool, rows []*evalRow) ([]Value, error) {
	vals := make([]Value, 0, len(rows))
	for _, r := range rows {
		subEC.row = r
		v, err := evalExpr(subEC, valExpr)
		if err != nil {
			return nil, err
		}
		if v.IsNull() {
			continue
		}
		if distinct {
			dup := false
			for _, ex := range vals {
				if CompareValues(ex, v) == 0 {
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
	return vals, nil
}

func evalOrderedSetQuantileAggregate(subEC *evalContext, fc *FuncCallExpr, rows []*evalRow) (Value, error) {
	if fc.Star {
		return Value{}, fmt.Errorf("%w: %s(*) is not supported", ErrSyntax, fc.Name)
	}

	switch fc.Name {
	case "PERCENTILE_CONT":
		var valExpr, pExpr Expr
		desc := false
		if len(fc.WithinGroup) > 0 {
			if len(fc.Args) != 1 || len(fc.WithinGroup) != 1 {
				return Value{}, fmt.Errorf("%w: PERCENTILE_CONT(p) WITHIN GROUP (ORDER BY expr) expects 1 fraction argument and 1 ORDER BY expression", ErrSyntax)
			}
			pExpr = fc.Args[0]
			valExpr = fc.WithinGroup[0].Expr
			desc = fc.WithinGroup[0].Desc
		} else {
			if len(fc.Args) != 2 {
				return Value{}, fmt.Errorf("%w: PERCENTILE_CONT(expr, p) expects 2 arguments (or WITHIN GROUP clause)", ErrSyntax)
			}
			valExpr = fc.Args[0]
			pExpr = fc.Args[1]
		}
		p, isNullP, err := evalQuantileFractionArg(subEC, pExpr, rows, "PERCENTILE_CONT")
		if err != nil {
			return Value{}, err
		}
		if isNullP {
			return NullValue(), nil
		}
		rawVals, err := collectOrderedSetValues(subEC, valExpr, fc.Distinct, rows)
		if err != nil {
			return Value{}, err
		}
		if len(rawVals) == 0 {
			return NullValue(), nil
		}
		nums := make([]float64, len(rawVals))
		for i, rv := range rawVals {
			f, ok := strictNumericFloat(rv)
			if !ok {
				return Value{}, fmt.Errorf("%w: PERCENTILE_CONT input value must be numeric", ErrTypeMismatch)
			}
			nums[i] = f
		}
		if desc {
			sort.Slice(nums, func(i, j int) bool { return nums[i] > nums[j] })
		} else {
			sort.Float64s(nums)
		}
		if len(nums) == 1 {
			return FloatValue(nums[0]), nil
		}
		pos := p * float64(len(nums)-1)
		lo := int(math.Floor(pos))
		hi := int(math.Ceil(pos))
		if lo < 0 {
			lo = 0
		}
		if hi >= len(nums) {
			hi = len(nums) - 1
		}
		frac := pos - float64(lo)
		return FloatValue(nums[lo]*(1.0-frac) + nums[hi]*frac), nil

	case "MEDIAN":
		var valExpr Expr
		desc := false
		if len(fc.WithinGroup) > 0 {
			if len(fc.Args) != 0 || len(fc.WithinGroup) != 1 {
				return Value{}, fmt.Errorf("%w: MEDIAN() WITHIN GROUP (ORDER BY expr) expects 0 arguments and 1 ORDER BY expression", ErrSyntax)
			}
			valExpr = fc.WithinGroup[0].Expr
			desc = fc.WithinGroup[0].Desc
		} else {
			if len(fc.Args) != 1 {
				return Value{}, fmt.Errorf("%w: MEDIAN(expr) expects 1 argument", ErrSyntax)
			}
			valExpr = fc.Args[0]
		}
		rawVals, err := collectOrderedSetValues(subEC, valExpr, fc.Distinct, rows)
		if err != nil {
			return Value{}, err
		}
		if len(rawVals) == 0 {
			return NullValue(), nil
		}
		nums := make([]float64, len(rawVals))
		for i, rv := range rawVals {
			f, ok := strictNumericFloat(rv)
			if !ok {
				return Value{}, fmt.Errorf("%w: MEDIAN input value must be numeric", ErrTypeMismatch)
			}
			nums[i] = f
		}
		if desc {
			sort.Slice(nums, func(i, j int) bool { return nums[i] > nums[j] })
		} else {
			sort.Float64s(nums)
		}
		n := len(nums)
		if n%2 == 1 {
			return FloatValue(nums[n/2]), nil
		}
		return FloatValue(0.5 * (nums[n/2-1] + nums[n/2])), nil

	case "PERCENTILE_DISC":
		var valExpr, pExpr Expr
		desc := false
		if len(fc.WithinGroup) > 0 {
			if len(fc.Args) != 1 || len(fc.WithinGroup) != 1 {
				return Value{}, fmt.Errorf("%w: PERCENTILE_DISC(p) WITHIN GROUP (ORDER BY expr) expects 1 fraction argument and 1 ORDER BY expression", ErrSyntax)
			}
			pExpr = fc.Args[0]
			valExpr = fc.WithinGroup[0].Expr
			desc = fc.WithinGroup[0].Desc
		} else {
			if len(fc.Args) != 2 {
				return Value{}, fmt.Errorf("%w: PERCENTILE_DISC(expr, p) expects 2 arguments (or WITHIN GROUP clause)", ErrSyntax)
			}
			valExpr = fc.Args[0]
			pExpr = fc.Args[1]
		}
		p, isNullP, err := evalQuantileFractionArg(subEC, pExpr, rows, "PERCENTILE_DISC")
		if err != nil {
			return Value{}, err
		}
		if isNullP {
			return NullValue(), nil
		}
		vals, err := collectOrderedSetValues(subEC, valExpr, fc.Distinct, rows)
		if err != nil {
			return Value{}, err
		}
		if len(vals) == 0 {
			return NullValue(), nil
		}
		sort.SliceStable(vals, func(i, j int) bool {
			c := CompareValues(vals[i], vals[j])
			if desc {
				return c > 0
			}
			return c < 0
		})
		var idx int
		if p <= 0.0 {
			idx = 0
		} else {
			idx = int(math.Ceil(p*float64(len(vals)))) - 1
			if idx < 0 {
				idx = 0
			}
			if idx >= len(vals) {
				idx = len(vals) - 1
			}
		}
		return vals[idx], nil

	case "MODE":
		var valExpr Expr
		desc := false
		if len(fc.WithinGroup) > 0 {
			if len(fc.Args) != 0 || len(fc.WithinGroup) != 1 {
				return Value{}, fmt.Errorf("%w: MODE() WITHIN GROUP (ORDER BY expr) expects 0 arguments and 1 ORDER BY expression", ErrSyntax)
			}
			valExpr = fc.WithinGroup[0].Expr
			desc = fc.WithinGroup[0].Desc
		} else {
			if len(fc.Args) != 1 {
				return Value{}, fmt.Errorf("%w: MODE(expr) expects 1 argument (or WITHIN GROUP clause)", ErrSyntax)
			}
			valExpr = fc.Args[0]
		}
		vals, err := collectOrderedSetValues(subEC, valExpr, fc.Distinct, rows)
		if err != nil {
			return Value{}, err
		}
		if len(vals) == 0 {
			return NullValue(), nil
		}
		sort.SliceStable(vals, func(i, j int) bool {
			c := CompareValues(vals[i], vals[j])
			if desc {
				return c > 0
			}
			return c < 0
		})
		bestVal := vals[0]
		bestCount := 1
		runStart := 0
		for i := 1; i <= len(vals); i++ {
			if i == len(vals) || CompareValues(vals[i], vals[runStart]) != 0 {
				cnt := i - runStart
				if cnt > bestCount {
					bestCount = cnt
					bestVal = vals[runStart]
				}
				runStart = i
			}
		}
		return bestVal, nil

	default:
		return Value{}, fmt.Errorf("%w: unsupported ordered-set aggregate %s", ErrSyntax, fc.Name)
	}
}
