package sqlite

import (
	"context"
	"fmt"
	"strconv"
	"strings"
)

// ============================================================================
// 1. Engine Table B-Tree Lookup Diagnostics (v0.6.0 Covering Index Proof)
// ============================================================================

// TableLookupsLastQuery returns the number of user-table B-Tree lookups and table-page
// scans performed during the most recently executed SELECT statement on e.
// When a query is satisfied via a covering secondary index (USING COVERING INDEX),
// TableLookupsLastQuery returns 0.
func (e *Engine) TableLookupsLastQuery() int64 {
	if e == nil {
		return 0
	}
	root := e.rootCoordinator()
	if root != nil && root.shared != nil {
		return root.shared.lastQueryTableLookups.Load()
	}
	if e.shared != nil {
		return e.shared.lastQueryTableLookups.Load()
	}
	return 0
}

func (e *Engine) sumManagedTableLookups() int64 {
	if e == nil {
		return 0
	}
	var total int64
	seen := make(map[*pager]bool, 4)
	addPager := func(eng *Engine) {
		if eng != nil && eng.pager != nil && !seen[eng.pager] {
			seen[eng.pager] = true
			total += eng.pager.tableLookups.Load()
		}
	}
	addPager(e)
	root := e.rootCoordinator()
	addPager(root)
	if root != nil && root.shared != nil {
		root.shared.attachMu.RLock()
		addPager(root.shared.tempEngine)
		for _, att := range root.shared.attached {
			addPager(att.engine)
		}
		root.shared.attachMu.RUnlock()
	}
	return total
}

// ============================================================================
// 2. Partial Index & Expression Index Validation, Evaluation & Schema Helpers
// ============================================================================

func isBinaryCollation(coll string) bool {
	c := strings.TrimSpace(coll)
	return c == "" || strings.EqualFold(c, "BINARY")
}

func extractIndexWhereSQL(idx *indexSchema) string {
	if idx == nil || !idx.IsPartial || idx.Where == nil {
		return ""
	}
	if idx.SQL != "" {
		if toks, err := tokenizeSQL(idx.SQL); err == nil {
			depth := 0
			seenColsParen := false
			for _, tok := range toks {
				switch tok.kind {
				case tokLParen:
					depth++
					seenColsParen = true
				case tokRParen:
					if depth > 0 {
						depth--
					}
				case tokIdent:
					if seenColsParen && depth == 0 && tok.upper == "WHERE" {
						if tok.end <= len(idx.SQL) {
							tail := strings.TrimSpace(idx.SQL[tok.end:])
							tail = strings.TrimRight(tail, "; \t\r\n")
							if tail != "" {
								return tail
							}
						}
					}
				}
			}
		}
	}
	return formatExprSQL(idx.Where)
}

func renameTableQualifierInExpr(e Expr, oldTbl, newTbl string) bool {
	if e == nil {
		return false
	}
	changed := false
	switch n := e.(type) {
	case *IdentExpr:
		if n.Table != "" && strings.EqualFold(n.Table, oldTbl) {
			n.Table = newTbl
			changed = true
		}
	case *UnaryExpr:
		if renameTableQualifierInExpr(n.Expr, oldTbl, newTbl) {
			changed = true
		}
	case *BinaryExpr:
		if renameTableQualifierInExpr(n.Left, oldTbl, newTbl) {
			changed = true
		}
		if renameTableQualifierInExpr(n.Right, oldTbl, newTbl) {
			changed = true
		}
	case *IsNullExpr:
		if renameTableQualifierInExpr(n.Expr, oldTbl, newTbl) {
			changed = true
		}
	case *BetweenExpr:
		if renameTableQualifierInExpr(n.Expr, oldTbl, newTbl) {
			changed = true
		}
		if renameTableQualifierInExpr(n.Low, oldTbl, newTbl) {
			changed = true
		}
		if renameTableQualifierInExpr(n.High, oldTbl, newTbl) {
			changed = true
		}
	case *InExpr:
		if renameTableQualifierInExpr(n.Expr, oldTbl, newTbl) {
			changed = true
		}
		for _, it := range n.List {
			if renameTableQualifierInExpr(it, oldTbl, newTbl) {
				changed = true
			}
		}
	case *RowValueExpr:
		for _, el := range n.Elems {
			if renameTableQualifierInExpr(el, oldTbl, newTbl) {
				changed = true
			}
		}
	case *LikeExpr:
		if renameTableQualifierInExpr(n.Expr, oldTbl, newTbl) {
			changed = true
		}
		if renameTableQualifierInExpr(n.Pattern, oldTbl, newTbl) {
			changed = true
		}
		if renameTableQualifierInExpr(n.Escape, oldTbl, newTbl) {
			changed = true
		}
	case *FuncCallExpr:
		for _, a := range n.Args {
			if renameTableQualifierInExpr(a, oldTbl, newTbl) {
				changed = true
			}
		}
		for i := range n.WithinGroup {
			if renameTableQualifierInExpr(n.WithinGroup[i].Expr, oldTbl, newTbl) {
				changed = true
			}
		}
		if renameTableQualifierInExpr(n.Filter, oldTbl, newTbl) {
			changed = true
		}
	case *CaseExpr:
		if renameTableQualifierInExpr(n.Operand, oldTbl, newTbl) {
			changed = true
		}
		for _, w := range n.Whens {
			if renameTableQualifierInExpr(w.Cond, oldTbl, newTbl) {
				changed = true
			}
			if renameTableQualifierInExpr(w.Then, oldTbl, newTbl) {
				changed = true
			}
		}
		if renameTableQualifierInExpr(n.Else, oldTbl, newTbl) {
			changed = true
		}
	case *CastExpr:
		if renameTableQualifierInExpr(n.Expr, oldTbl, newTbl) {
			changed = true
		}
	}
	return changed
}

func validateCreateIndexStmt(ts *tableSchema, stmt *CreateIndexStmt) error {
	if len(stmt.Columns) == 0 {
		return fmt.Errorf("%w: index %s must have at least one column", ErrSyntax, stmt.Name)
	}
	for _, ic := range stmt.Columns {
		if ic.Expr != nil {
			if err := validateIndexExpr(ts, ic.Expr, false); err != nil {
				return err
			}
		} else {
			if _, ok := ts.ColIndex[strings.ToLower(ic.Name)]; !ok {
				return fmt.Errorf("%w: %s", ErrNoSuchColumn, ic.Name)
			}
		}
	}
	if stmt.Where != nil {
		if err := validateIndexExpr(ts, stmt.Where, true); err != nil {
			return err
		}
	}
	return nil
}

func validateIndexExpr(ts *tableSchema, ex Expr, isWhere bool) error {
	if ex == nil {
		return nil
	}
	ctxDesc := "index expressions"
	if isWhere {
		ctxDesc = "partial index WHERE clauses"
	}
	switch n := ex.(type) {
	case *LiteralExpr:
		return nil

	case *PlaceholderExpr:
		return fmt.Errorf("%w: parameters prohibited in %s", ErrSyntax, ctxDesc)

	case *SubqueryExpr:
		return fmt.Errorf("%w: subqueries prohibited in %s", ErrSyntax, ctxDesc)

	case *WindowExpr:
		return fmt.Errorf("%w: window functions prohibited in %s", ErrSyntax, ctxDesc)

	case *RaiseExpr:
		return fmt.Errorf("%w: RAISE() prohibited in %s", ErrSyntax, ctxDesc)

	case *MatchExpr:
		return fmt.Errorf("%w: MATCH prohibited in %s", ErrSyntax, ctxDesc)

	case *IdentExpr:
		if n.Schema != "" {
			return fmt.Errorf("%w: schema-qualified column names prohibited in %s", ErrSyntax, ctxDesc)
		}
		if n.Table != "" {
			if !isWhere {
				if !strings.EqualFold(n.Table, ts.Name) {
					return fmt.Errorf("%w: %s.%s", ErrNoSuchColumn, n.Table, n.Name)
				}
				return fmt.Errorf("%w: the \".\" operator prohibited in index expressions", ErrSyntax)
			}
			if !strings.EqualFold(n.Table, ts.Name) {
				return fmt.Errorf("%w: %s.%s", ErrNoSuchColumn, n.Table, n.Name)
			}
		}
		low := strings.ToLower(n.Name)
		if _, ok := ts.ColIndex[low]; ok {
			return nil
		}
		if !ts.WithoutRowID && isRowIDPseudoCol(low) {
			if isWhere {
				return nil
			}
			return fmt.Errorf("%w: rowid prohibited in index expressions", ErrSyntax)
		}
		return fmt.Errorf("%w: %s", ErrNoSuchColumn, n.Name)

	case *UnaryExpr:
		return validateIndexExpr(ts, n.Expr, isWhere)

	case *BinaryExpr:
		if err := validateIndexExpr(ts, n.Left, isWhere); err != nil {
			return err
		}
		return validateIndexExpr(ts, n.Right, isWhere)

	case *IsNullExpr:
		return validateIndexExpr(ts, n.Expr, isWhere)

	case *BetweenExpr:
		if err := validateIndexExpr(ts, n.Expr, isWhere); err != nil {
			return err
		}
		if err := validateIndexExpr(ts, n.Low, isWhere); err != nil {
			return err
		}
		return validateIndexExpr(ts, n.High, isWhere)

	case *InExpr:
		if n.Subquery != nil {
			return fmt.Errorf("%w: subqueries prohibited in %s", ErrSyntax, ctxDesc)
		}
		if err := validateIndexExpr(ts, n.Expr, isWhere); err != nil {
			return err
		}
		for _, it := range n.List {
			if err := validateIndexExpr(ts, it, isWhere); err != nil {
				return err
			}
		}
		return nil

	case *RowValueExpr:
		for _, el := range n.Elems {
			if err := validateIndexExpr(ts, el, isWhere); err != nil {
				return err
			}
		}
		return nil

	case *LikeExpr:
		if err := validateIndexExpr(ts, n.Expr, isWhere); err != nil {
			return err
		}
		if err := validateIndexExpr(ts, n.Pattern, isWhere); err != nil {
			return err
		}
		return validateIndexExpr(ts, n.Escape, isWhere)

	case *FuncCallExpr:
		if isAggregateFuncName(n.Name) {
			return fmt.Errorf("%w: aggregate functions prohibited in %s", ErrSyntax, ctxDesc)
		}
		switch strings.ToUpper(n.Name) {
		case "RANDOM", "RANDOMBLOB", "CHANGES", "TOTAL_CHANGES", "LAST_INSERT_ROWID",
			"CURRENT_TIME", "CURRENT_DATE", "CURRENT_TIMESTAMP":
			return fmt.Errorf("%w: non-deterministic function %s prohibited in %s", ErrSyntax, n.Name, ctxDesc)
		}
		if n.Filter != nil {
			return fmt.Errorf("%w: FILTER prohibited in %s", ErrSyntax, ctxDesc)
		}
		if len(n.WithinGroup) > 0 {
			return fmt.Errorf("%w: WITHIN GROUP prohibited in %s", ErrSyntax, ctxDesc)
		}
		for _, a := range n.Args {
			if err := validateIndexExpr(ts, a, isWhere); err != nil {
				return err
			}
		}
		return nil

	case *CaseExpr:
		if err := validateIndexExpr(ts, n.Operand, isWhere); err != nil {
			return err
		}
		for _, w := range n.Whens {
			if err := validateIndexExpr(ts, w.Cond, isWhere); err != nil {
				return err
			}
			if err := validateIndexExpr(ts, w.Then, isWhere); err != nil {
				return err
			}
		}
		return validateIndexExpr(ts, n.Else, isWhere)

	case *CastExpr:
		return validateIndexExpr(ts, n.Expr, isWhere)

	default:
		return fmt.Errorf("%w: unsupported expression in %s", ErrSyntax, ctxDesc)
	}
}

func evalIndexKeyCols(ts *tableSchema, idx *indexSchema, rowid int64, hasRowID bool, logicalVals []Value) ([]Value, error) {
	keys := make([]Value, len(idx.ColIndices))
	if !idx.HasExprs {
		for i, ci := range idx.ColIndices {
			if ci >= 0 && ci < len(ts.Columns) && ts.Columns[ci].IsRowIDAlias && hasRowID {
				keys[i] = IntValue(rowid)
			} else if ci >= 0 && ci < len(logicalVals) {
				keys[i] = logicalVals[ci]
			} else if ci >= 0 && ci < len(ts.Columns) && ts.Columns[ci].HasLiteralDefault {
				keys[i] = ts.Columns[ci].DefaultVal
			} else {
				keys[i] = NullValue()
			}
		}
		return keys, nil
	}

	ec := &evalContext{
		ctx:      context.Background(),
		bindings: singleTableBinding(ts, ""),
		row:      &evalRow{slices: []rowSlice{{rowid: rowid, hasRowID: hasRowID, values: logicalVals}}},
	}
	for i, ci := range idx.ColIndices {
		if i < len(idx.ColExprs) && idx.ColExprs[i] != nil {
			v, err := evalExpr(ec, idx.ColExprs[i])
			if err != nil {
				return nil, err
			}
			keys[i] = v
			continue
		}
		if ci >= 0 && ci < len(ts.Columns) && ts.Columns[ci].IsRowIDAlias && hasRowID {
			keys[i] = IntValue(rowid)
		} else if ci >= 0 && ci < len(logicalVals) {
			keys[i] = logicalVals[ci]
		} else if ci >= 0 && ci < len(ts.Columns) && ts.Columns[ci].HasLiteralDefault {
			keys[i] = ts.Columns[ci].DefaultVal
		} else {
			keys[i] = NullValue()
		}
	}
	return keys, nil
}

func indexRowMatchesWhere(ts *tableSchema, idx *indexSchema, rowid int64, hasRowID bool, logicalVals []Value) (bool, error) {
	if idx == nil || !idx.IsPartial || idx.Where == nil {
		return true, nil
	}
	ec := &evalContext{
		ctx:      context.Background(),
		bindings: singleTableBinding(ts, ""),
		row:      &evalRow{slices: []rowSlice{{rowid: rowid, hasRowID: hasRowID, values: logicalVals}}},
	}
	v, err := evalExpr(ec, idx.Where)
	if err != nil {
		return false, err
	}
	return isTruthyWhere(v), nil
}

func formatConflictSummaryForIndex(ts *tableSchema, idx *indexSchema) (map[string]bool, string) {
	cols := make(map[string]bool, len(idx.Columns))
	names := make([]string, len(idx.Columns))
	for i, ic := range idx.Columns {
		if ic.Expr != nil {
			key := "expr:" + normalizeIndexExpr(ts, "", ic.Expr)
			cols[key] = true
			if ic.RawExpr != "" {
				names[i] = ic.RawExpr
			} else {
				names[i] = formatExprSQL(ic.Expr)
			}
		} else {
			cols[strings.ToLower(ic.Name)] = true
			names[i] = ts.Name + "." + ic.Name
		}
	}
	return cols, strings.Join(names, ", ")
}

func normalizedIndexedColumnTerm(ts *tableSchema, alias string, ic IndexedColumn) string {
	if ic.Expr != nil {
		// Note: ON CONFLICT ((col)) or ON CONFLICT (LOWER(email))
		return "expr:" + normalizeIndexExpr(ts, alias, ic.Expr)
	}
	cLow := strings.ToLower(ic.Name)
	if !ts.WithoutRowID && isRowIDPseudoCol(cLow) {
		if _, exists := ts.ColIndex[cLow]; !exists {
			if ts.RowIDColIdx >= 0 {
				return strings.ToLower(ts.Columns[ts.RowIDColIdx].Name)
			}
			return "rowid"
		}
	}
	return cLow
}

func upsertTargetTermSet(ts *tableSchema, alias string, up *UpsertClause) map[string]bool {
	set := make(map[string]bool, len(up.TargetExprs))
	for _, tc := range up.TargetExprs {
		set[normalizedIndexedColumnTerm(ts, alias, tc)] = true
	}
	return set
}

func upsertMatchesPK(ts *tableSchema, alias string, up *UpsertClause) bool {
	if up == nil {
		return false
	}
	if len(up.TargetExprs) == 0 && up.TargetWhere == nil {
		return true
	}
	if up.TargetWhere != nil {
		return false
	}
	targetSet := upsertTargetTermSet(ts, alias, up)
	if !ts.WithoutRowID && ts.RowIDColIdx >= 0 {
		if len(targetSet) == 1 && targetSet[strings.ToLower(ts.Columns[ts.RowIDColIdx].Name)] {
			return true
		}
	}
	if len(ts.PKColIndices) > 0 && len(targetSet) == len(ts.PKColIndices) {
		allMatch := true
		for _, pkIdx := range ts.PKColIndices {
			if !targetSet[strings.ToLower(ts.Columns[pkIdx].Name)] {
				allMatch = false
				break
			}
		}
		if allMatch {
			return true
		}
	}
	return false
}

func upsertMatchesUniqueIndex(ts *tableSchema, alias string, up *UpsertClause, idx *indexSchema) bool {
	if up == nil || idx == nil || !idx.Unique {
		return false
	}
	if len(up.TargetExprs) == 0 && up.TargetWhere == nil {
		return true
	}
	if len(up.TargetExprs) == 0 {
		return false
	}
	targetSet := upsertTargetTermSet(ts, alias, up)
	idxSet := make(map[string]bool, len(idx.Columns))
	for _, ic := range idx.Columns {
		idxSet[normalizedIndexedColumnTerm(ts, "", ic)] = true
	}
	if len(targetSet) != len(idxSet) {
		return false
	}
	for k := range targetSet {
		if !idxSet[k] {
			return false
		}
	}
	if idx.IsPartial {
		if up.TargetWhere == nil {
			return false
		}
		return queryImpliesPartialPredicate(ts, alias, up.TargetWhere, idx.Where)
	}
	return true
}

func validateUpsertTarget(ts *tableSchema, alias string, up *UpsertClause) error {
	if up == nil || (len(up.TargetExprs) == 0 && up.TargetWhere == nil) {
		return nil
	}
	for _, tc := range up.TargetExprs {
		if tc.Expr != nil {
			if err := validateIndexExpr(ts, tc.Expr, true); err != nil {
				return err
			}
		} else {
			cLow := strings.ToLower(tc.Name)
			if _, ok := ts.ColIndex[cLow]; !ok {
				if ts.WithoutRowID || !isRowIDPseudoCol(cLow) {
					return fmt.Errorf("%w: %s", ErrNoSuchColumn, tc.Name)
				}
			}
		}
	}
	if up.TargetWhere != nil {
		if err := validateIndexExpr(ts, up.TargetWhere, true); err != nil {
			return err
		}
	}
	if upsertMatchesPK(ts, alias, up) {
		return nil
	}
	for _, idx := range ts.Indexes {
		if upsertMatchesUniqueIndex(ts, alias, up, idx) {
			return nil
		}
	}
	return fmt.Errorf("%w: ON CONFLICT clause does not match any PRIMARY KEY or UNIQUE constraint", ErrSyntax)
}

// ============================================================================
// 3. Canonical Index Expression Matching & Partial Predicate Implication
// ============================================================================

func staticNumericLiteralValue(ex Expr) (Value, bool) {
	switch n := ex.(type) {
	case *LiteralExpr:
		if n.Val.Kind() == KindInt64 || n.Val.Kind() == KindFloat64 {
			return n.Val, true
		}
	case *UnaryExpr:
		if lit, ok := n.Expr.(*LiteralExpr); ok {
			if lit.Val.Kind() == KindInt64 {
				switch n.Op {
				case OpPos:
					return lit.Val, true
				case OpNeg:
					return IntValue(-lit.Val.Int64()), true
				}
			} else if lit.Val.Kind() == KindFloat64 {
				switch n.Op {
				case OpPos:
					return lit.Val, true
				case OpNeg:
					return FloatValue(-lit.Val.Float64()), true
				}
			}
		}
	}
	return Value{}, false
}

func isLiteralNullExpr(ex Expr) bool {
	lit, ok := ex.(*LiteralExpr)
	return ok && lit.Val.IsNull()
}

// exprReferencesOnlyTable reports whether ex references at least one column of ts
// and does NOT reference columns of any other table, placeholders, or subqueries.
func exprReferencesOnlyTable(ts *tableSchema, alias string, ex Expr) bool {
	if ex == nil {
		return false
	}
	sawOwnCol := false
	valid := true
	var walk func(e Expr)
	walk = func(e Expr) {
		if e == nil || !valid {
			return
		}
		switch n := e.(type) {
		case *LiteralExpr:
			return
		case *PlaceholderExpr, *SubqueryExpr, *WindowExpr, *RaiseExpr, *MatchExpr:
			valid = false
		case *IdentExpr:
			if n.Schema != "" {
				valid = false
				return
			}
			if n.Table != "" {
				tMatch := strings.EqualFold(n.Table, ts.Name) || (alias != "" && strings.EqualFold(n.Table, alias))
				if !tMatch {
					valid = false
					return
				}
			}
			cLow := strings.ToLower(n.Name)
			if _, ok := ts.ColIndex[cLow]; ok {
				sawOwnCol = true
				return
			}
			if !ts.WithoutRowID && isRowIDPseudoCol(cLow) {
				sawOwnCol = true
				return
			}
			valid = false
		case *UnaryExpr:
			walk(n.Expr)
		case *BinaryExpr:
			walk(n.Left)
			walk(n.Right)
		case *IsNullExpr:
			walk(n.Expr)
		case *BetweenExpr:
			walk(n.Expr)
			walk(n.Low)
			walk(n.High)
		case *InExpr:
			if n.Subquery != nil {
				valid = false
				return
			}
			walk(n.Expr)
			for _, it := range n.List {
				walk(it)
			}
		case *RowValueExpr:
			for _, el := range n.Elems {
				walk(el)
			}
		case *LikeExpr:
			walk(n.Expr)
			walk(n.Pattern)
			walk(n.Escape)
		case *FuncCallExpr:
			if isAggregateFuncName(n.Name) || n.Filter != nil || len(n.WithinGroup) > 0 {
				valid = false
				return
			}
			for _, a := range n.Args {
				walk(a)
			}
		case *CaseExpr:
			walk(n.Operand)
			for _, w := range n.Whens {
				walk(w.Cond)
				walk(w.Then)
			}
			walk(n.Else)
		case *CastExpr:
			walk(n.Expr)
		default:
			valid = false
		}
	}
	walk(ex)
	return valid && sawOwnCol
}

// normalizeIndexExpr produces a canonical table-unqualified signature for ex relative to (ts, alias).
func normalizeIndexExpr(ts *tableSchema, alias string, ex Expr) string {
	if ex == nil {
		return "nil"
	}
	if numV, ok := staticNumericLiteralValue(ex); ok {
		if numV.Kind() == KindInt64 {
			return "int:" + strconv.FormatInt(numV.Int64(), 10)
		}
		return "flt:" + strconv.FormatFloat(numV.Float64(), 'g', -1, 64)
	}
	switch n := ex.(type) {
	case *LiteralExpr:
		switch n.Val.Kind() {
		case KindNull:
			return "null"
		case KindText:
			return "str:'" + strings.ReplaceAll(n.Val.Text(), "'", "''") + "'"
		case KindBlob:
			return fmt.Sprintf("blob:%x", n.Val.Bytes())
		default:
			return fmt.Sprintf("lit:%v", n.Val)
		}

	case *PlaceholderExpr:
		return fmt.Sprintf("param:%d:%s", n.Index, n.Name)

	case *IdentExpr:
		if n.Schema != "" {
			return "ext:" + strings.ToLower(n.Schema) + "." + strings.ToLower(n.Table) + "." + strings.ToLower(n.Name)
		}
		if n.Table != "" {
			tMatch := ts != nil && (strings.EqualFold(n.Table, ts.Name) || (alias != "" && strings.EqualFold(n.Table, alias)))
			if !tMatch {
				return "ext:" + strings.ToLower(n.Table) + "." + strings.ToLower(n.Name)
			}
		}
		cLow := strings.ToLower(n.Name)
		if ts != nil {
			if ci, exists := ts.ColIndex[cLow]; exists {
				if !ts.WithoutRowID && ci == ts.RowIDColIdx {
					return "id:__rowid__"
				}
				return "id:" + cLow
			}
			if !ts.WithoutRowID && isRowIDPseudoCol(cLow) {
				return "id:__rowid__"
			}
		}
		return "id:" + cLow

	case *UnaryExpr:
		return fmt.Sprintf("u(%d:%s)", n.Op, normalizeIndexExpr(ts, alias, n.Expr))

	case *BinaryExpr:
		l := normalizeIndexExpr(ts, alias, n.Left)
		r := normalizeIndexExpr(ts, alias, n.Right)
		op := n.Op
		switch op {
		case OpEq, OpNeq:
			if r < l {
				l, r = r, l
			}
		case OpGt:
			op = OpLt
			l, r = r, l
		case OpGte:
			op = OpLte
			l, r = r, l
		}
		return fmt.Sprintf("b(%d:%s,%s)", op, l, r)

	case *IsNullExpr:
		return fmt.Sprintf("isnull(%t:%s)", n.Not, normalizeIndexExpr(ts, alias, n.Expr))

	case *BetweenExpr:
		return fmt.Sprintf("between(%t:%s,%s,%s)",
			n.Not,
			normalizeIndexExpr(ts, alias, n.Expr),
			normalizeIndexExpr(ts, alias, n.Low),
			normalizeIndexExpr(ts, alias, n.High),
		)

	case *InExpr:
		if n.Subquery != nil {
			return fmt.Sprintf("insub(%p)", n)
		}
		parts := make([]string, len(n.List))
		for i, it := range n.List {
			parts[i] = normalizeIndexExpr(ts, alias, it)
		}
		return fmt.Sprintf("in(%t:%s:[%s])", n.Not, normalizeIndexExpr(ts, alias, n.Expr), strings.Join(parts, ","))

	case *RowValueExpr:
		parts := make([]string, len(n.Elems))
		for i, el := range n.Elems {
			parts[i] = normalizeIndexExpr(ts, alias, el)
		}
		return fmt.Sprintf("tuple([%s])", strings.Join(parts, ","))

	case *LikeExpr:
		return fmt.Sprintf("like(%t:%s,%s,%s)",
			n.Not,
			normalizeIndexExpr(ts, alias, n.Expr),
			normalizeIndexExpr(ts, alias, n.Pattern),
			normalizeIndexExpr(ts, alias, n.Escape),
		)

	case *FuncCallExpr:
		parts := make([]string, len(n.Args))
		for i, a := range n.Args {
			parts[i] = normalizeIndexExpr(ts, alias, a)
		}
		var wgParts []string
		for _, wg := range n.WithinGroup {
			wgParts = append(wgParts, fmt.Sprintf("%s:%t", normalizeIndexExpr(ts, alias, wg.Expr), wg.Desc))
		}
		return fmt.Sprintf("fn:%s(%t,%t,[%s],[%s],%s)",
			strings.ToUpper(n.Name),
			n.Distinct,
			n.Star,
			strings.Join(parts, ","),
			strings.Join(wgParts, ","),
			normalizeIndexExpr(ts, alias, n.Filter),
		)

	case *CaseExpr:
		var b strings.Builder
		b.WriteString("case(")
		b.WriteString(normalizeIndexExpr(ts, alias, n.Operand))
		for _, w := range n.Whens {
			b.WriteByte('|')
			b.WriteString(normalizeIndexExpr(ts, alias, w.Cond))
			b.WriteString("->")
			b.WriteString(normalizeIndexExpr(ts, alias, w.Then))
		}
		b.WriteByte('|')
		b.WriteString(normalizeIndexExpr(ts, alias, n.Else))
		b.WriteByte(')')
		return b.String()

	case *CastExpr:
		return fmt.Sprintf("cast(%s as %s)", normalizeIndexExpr(ts, alias, n.Expr), strings.ToUpper(strings.TrimSpace(n.TypeName)))

	default:
		return fmt.Sprintf("other(%p)", ex)
	}
}

// queryImpliesPartialPredicate returns true ONLY when queryWhere provably implies idxWhere
// for every row of ts (exact AST match, conjunction inclusion, IS NOT NULL subsumption,
// numeric inequality subsumption, and disjunction when both branches imply idxWhere).
func queryImpliesPartialPredicate(ts *tableSchema, alias string, queryWhere Expr, idxWhere Expr) bool {
	if idxWhere == nil {
		return true
	}
	if queryWhere == nil {
		return false
	}
	qConjs := splitConjuncts(queryWhere)
	for _, ic := range splitConjuncts(idxWhere) {
		if !conjunctListImplies(ts, alias, qConjs, ic) {
			return false
		}
	}
	return true
}

func extractIsNotNullTarget(ex Expr) (Expr, bool) {
	switch n := ex.(type) {
	case *IsNullExpr:
		if n.Not {
			return n.Expr, true
		}
	case *BinaryExpr:
		if n.Op == OpIsNot {
			if isLiteralNullExpr(n.Right) {
				return n.Left, true
			}
			if isLiteralNullExpr(n.Left) {
				return n.Right, true
			}
		}
	}
	return nil, false
}

type numericComparisonTerm struct {
	targetSig string
	op        BinaryOp
	val       Value
}

func extractNumericComparison(ts *tableSchema, alias string, ex Expr) (numericComparisonTerm, bool) {
	be, ok := ex.(*BinaryExpr)
	if !ok {
		return numericComparisonTerm{}, false
	}
	switch be.Op {
	case OpEq, OpGt, OpGte, OpLt, OpLte:
	default:
		return numericComparisonTerm{}, false
	}

	trySide := func(lhs Expr, op BinaryOp, rhs Expr) (numericComparisonTerm, bool) {
		numV, okNum := staticNumericLiteralValue(rhs)
		if !okNum || !exprReferencesOnlyTable(ts, alias, lhs) {
			return numericComparisonTerm{}, false
		}
		if id, isID := lhs.(*IdentExpr); isID {
			if ci, exists := ts.ColIndex[strings.ToLower(id.Name)]; exists {
				aff := ts.Columns[ci].Affinity
				if aff == AffinityInteger || aff == AffinityNumeric || aff == AffinityReal {
					numV = ApplyAffinity(numV, aff)
				}
			}
		}
		return numericComparisonTerm{
			targetSig: normalizeIndexExpr(ts, alias, lhs),
			op:        op,
			val:       numV,
		}, true
	}

	if term, ok := trySide(be.Left, be.Op, be.Right); ok {
		return term, true
	}
	return trySide(be.Right, flipComparisonOp(be.Op), be.Left)
}

func numericTermImplies(qTerm, idxTerm numericComparisonTerm) bool {
	if qTerm.targetSig != idxTerm.targetSig {
		return false
	}
	cmp := CompareValues(qTerm.val, idxTerm.val)
	switch idxTerm.op {
	case OpGt:
		switch qTerm.op {
		case OpGt:
			return cmp >= 0
		case OpGte, OpEq:
			return cmp > 0
		}
	case OpGte:
		switch qTerm.op {
		case OpGte, OpGt, OpEq:
			return cmp >= 0
		}
	case OpLt:
		switch qTerm.op {
		case OpLt:
			return cmp <= 0
		case OpLte, OpEq:
			return cmp < 0
		}
	case OpLte:
		switch qTerm.op {
		case OpLte, OpLt, OpEq:
			return cmp <= 0
		}
	}
	return false
}

func singleConjunctImpliesIsNotNull(ts *tableSchema, alias string, qc Expr, targetSig string) bool {
	if nnTarget, ok := extractIsNotNullTarget(qc); ok {
		return normalizeIndexExpr(ts, alias, nnTarget) == targetSig
	}
	switch n := qc.(type) {
	case *BinaryExpr:
		switch n.Op {
		case OpEq, OpNeq, OpLt, OpLte, OpGt, OpGte:
			if !isLiteralNullExpr(n.Right) && normalizeIndexExpr(ts, alias, n.Left) == targetSig {
				return true
			}
			if !isLiteralNullExpr(n.Left) && normalizeIndexExpr(ts, alias, n.Right) == targetSig {
				return true
			}
		}
	case *BetweenExpr:
		if !n.Not && !isLiteralNullExpr(n.Low) && !isLiteralNullExpr(n.High) {
			return normalizeIndexExpr(ts, alias, n.Expr) == targetSig
		}
	case *InExpr:
		if !n.Not && n.Subquery == nil && len(n.List) > 0 && normalizeIndexExpr(ts, alias, n.Expr) == targetSig {
			for _, el := range n.List {
				if isLiteralNullExpr(el) {
					return false
				}
			}
			return true
		}
	}
	return false
}

func conjunctListImplies(ts *tableSchema, alias string, qConjs []Expr, ic Expr) bool {
	icSig := normalizeIndexExpr(ts, "", ic)
	for _, qc := range qConjs {
		if normalizeIndexExpr(ts, alias, qc) == icSig {
			return true
		}
		if be, ok := qc.(*BinaryExpr); ok && be.Op == OpOr {
			if queryImpliesPartialPredicate(ts, alias, be.Left, ic) && queryImpliesPartialPredicate(ts, alias, be.Right, ic) {
				return true
			}
		}
	}

	// Subsumption 1: idxWhere conjunct is `<target> IS NOT NULL`
	if nnTarget, ok := extractIsNotNullTarget(ic); ok {
		targetSig := normalizeIndexExpr(ts, "", nnTarget)
		for _, qc := range qConjs {
			if singleConjunctImpliesIsNotNull(ts, alias, qc, targetSig) {
				return true
			}
		}
	}

	// Subsumption 2: numeric inequality (`col > 500` implies `col > 100`, `col = 600` implies `col >= 100`, etc.)
	if idxNum, ok := extractNumericComparison(ts, "", ic); ok {
		for _, qc := range qConjs {
			if qNum, okQ := extractNumericComparison(ts, alias, qc); okQ && numericTermImplies(qNum, idxNum) {
				return true
			}
			if btw, isBtw := qc.(*BetweenExpr); isBtw && !btw.Not && exprReferencesOnlyTable(ts, alias, btw.Expr) {
				lhsSig := normalizeIndexExpr(ts, alias, btw.Expr)
				if lhsSig == idxNum.targetSig {
					if loV, okLo := staticNumericLiteralValue(btw.Low); okLo {
						if numericTermImplies(numericComparisonTerm{targetSig: lhsSig, op: OpGte, val: loV}, idxNum) {
							return true
						}
					}
					if hiV, okHi := staticNumericLiteralValue(btw.High); okHi {
						if numericTermImplies(numericComparisonTerm{targetSig: lhsSig, op: OpLte, val: hiV}, idxNum) {
							return true
						}
					}
				}
			}
		}
	}

	return false
}

// ============================================================================
// 4. Predicate Extraction for Plain & Expression Index Columns
// ============================================================================

type tableIndexPredicates struct {
	hasRowIDEq  bool
	rowIDVal    int64
	hasRowIDIn  bool
	rowIDInVals []int64
	eqByCol     map[int]Value
	inByCol     map[int][]Value
	rangeByCol  map[int]*sqlColRangeBound
	eqByExpr    map[string]Value
	inByExpr    map[string][]Value
	rangeByExpr map[string]*sqlColRangeBound
	impossible  bool
}

func (e *Engine) extractTableIndexPredicates(
	ctx context.Context,
	ts *tableSchema,
	alias string,
	where Expr,
	params []NamedParam,
) tableIndexPredicates {
	res := tableIndexPredicates{
		eqByCol:     make(map[int]Value),
		rangeByCol:  make(map[int]*sqlColRangeBound),
		eqByExpr:    make(map[string]Value),
		rangeByExpr: make(map[string]*sqlColRangeBound),
	}
	if where == nil {
		return res
	}

	evalConst := func(ex Expr) (Value, bool) {
		if exprReferencesIdentCtx(ctx, ex) && !exprResolvesOnlyParamsOrOuterScope(ctx, ts, alias, ex) {
			return Value{}, false
		}
		ec := &evalContext{ctx: ctx, engine: e, params: params}
		v, err := evalExpr(ec, ex)
		if err != nil {
			return Value{}, false
		}
		return v, true
	}

	resolvePlainCol := func(ex Expr) (ci int, isRowID bool, ok bool) {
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
			if !ts.WithoutRowID && idx == ts.RowIDColIdx {
				return idx, true, true
			}
			return idx, false, true
		}
		if !ts.WithoutRowID && isRowIDPseudoCol(cLow) {
			return -1, true, true
		}
		return -1, false, false
	}

	getColBound := func(ci int) *sqlColRangeBound {
		rb := res.rangeByCol[ci]
		if rb == nil {
			rb = &sqlColRangeBound{}
			res.rangeByCol[ci] = rb
		}
		return rb
	}

	getExprBound := func(sig string) *sqlColRangeBound {
		rb := res.rangeByExpr[sig]
		if rb == nil {
			rb = &sqlColRangeBound{}
			res.rangeByExpr[sig] = rb
		}
		return rb
	}

	recordPlainOp := func(ci int, isRowID bool, op BinaryOp, rawVal Value) bool {
		if rawVal.IsNull() {
			res.impossible = true
			return false
		}
		if isRowID {
			if op == OpEq {
				co := ApplyAffinity(rawVal, AffinityInteger)
				if co.Kind() != KindInt64 {
					res.impossible = true
					return false
				}
				if res.hasRowIDEq && res.rowIDVal != co.Int64() {
					res.impossible = true
					return false
				}
				res.hasRowIDEq = true
				res.rowIDVal = co.Int64()
				if ci >= 0 {
					res.eqByCol[ci] = co
				}
			}
			return true
		}
		coerced := applyColumnValueAffinity(ts.Columns[ci], rawVal)
		switch op {
		case OpEq:
			if prev, exists := res.eqByCol[ci]; exists && CompareValues(prev, coerced) != 0 {
				res.impossible = true
				return false
			}
			res.eqByCol[ci] = coerced
		case OpGt:
			getColBound(ci).addLower(coerced, false)
		case OpGte:
			getColBound(ci).addLower(coerced, true)
		case OpLt:
			getColBound(ci).addUpper(coerced, false)
		case OpLte:
			getColBound(ci).addUpper(coerced, true)
		}
		return true
	}

	recordExprOp := func(lhs Expr, op BinaryOp, rawVal Value) bool {
		if rawVal.IsNull() {
			res.impossible = true
			return false
		}
		sig := normalizeIndexExpr(ts, alias, lhs)
		switch op {
		case OpEq:
			if prev, exists := res.eqByExpr[sig]; exists && CompareValues(prev, rawVal) != 0 {
				res.impossible = true
				return false
			}
			res.eqByExpr[sig] = rawVal
		case OpGt:
			getExprBound(sig).addLower(rawVal, false)
		case OpGte:
			getExprBound(sig).addLower(rawVal, true)
		case OpLt:
			getExprBound(sig).addUpper(rawVal, false)
		case OpLte:
			getExprBound(sig).addUpper(rawVal, true)
		}
		return true
	}

	for _, conj := range splitConjuncts(where) {
		switch n := conj.(type) {
		case *BinaryExpr:
			switch n.Op {
			case OpEq, OpLt, OpLte, OpGt, OpGte:
				if ci, isRID, okCol := resolvePlainCol(n.Left); okCol {
					if rawVal, okVal := evalConst(n.Right); okVal {
						if !recordPlainOp(ci, isRID, n.Op, rawVal) {
							return res
						}
						continue
					}
				}
				if ci, isRID, okCol := resolvePlainCol(n.Right); okCol {
					if rawVal, okVal := evalConst(n.Left); okVal {
						if !recordPlainOp(ci, isRID, flipComparisonOp(n.Op), rawVal) {
							return res
						}
						continue
					}
				}
				if exprReferencesOnlyTable(ts, alias, n.Left) {
					if rawVal, okVal := evalConst(n.Right); okVal {
						if !recordExprOp(n.Left, n.Op, rawVal) {
							return res
						}
						continue
					}
				}
				if exprReferencesOnlyTable(ts, alias, n.Right) {
					if rawVal, okVal := evalConst(n.Left); okVal {
						if !recordExprOp(n.Right, flipComparisonOp(n.Op), rawVal) {
							return res
						}
						continue
					}
				}
			}

		case *BetweenExpr:
			if n.Not {
				continue
			}
			lv, okL := evalConst(n.Low)
			hv, okH := evalConst(n.High)
			if !okL || !okH {
				continue
			}
			if lv.IsNull() || hv.IsNull() {
				res.impossible = true
				return res
			}
			if ci, isRID, okCol := resolvePlainCol(n.Expr); okCol && !isRID {
				col := ts.Columns[ci]
				getColBound(ci).addLower(applyColumnValueAffinity(col, lv), true)
				getColBound(ci).addUpper(applyColumnValueAffinity(col, hv), true)
			} else if exprReferencesOnlyTable(ts, alias, n.Expr) {
				sig := normalizeIndexExpr(ts, alias, n.Expr)
				getExprBound(sig).addLower(lv, true)
				getExprBound(sig).addUpper(hv, true)
			}

		case *InExpr:
			if !extractInConjunctPredicate(ts, alias, n, evalConst, resolvePlainCol, recordPlainOp, recordExprOp, &res) {
				return res
			}
		}
	}

	reconcileEqAndInPredicates(&res)
	if res.impossible {
		return res
	}

	for _, rb := range res.rangeByCol {
		if rb.hasLow && rb.hasHigh {
			cmp := CompareValues(rb.lowVal, rb.highVal)
			if cmp > 0 || (cmp == 0 && (!rb.lowInc || !rb.highInc)) {
				res.impossible = true
				return res
			}
		}
	}
	for _, rb := range res.rangeByExpr {
		if rb.hasLow && rb.hasHigh {
			cmp := CompareValues(rb.lowVal, rb.highVal)
			if cmp > 0 || (cmp == 0 && (!rb.lowInc || !rb.highInc)) {
				res.impossible = true
				return res
			}
		}
	}
	return res
}

// ============================================================================
// 5. Covering Index-Only Scan Analysis & Row Reconstruction (v0.6.0)
// ============================================================================

type coveringScanSpec struct {
	allowCovering bool
	neededCols    map[int]bool
	neededMask    uint64
	hasNeededMask bool
	stmt          *SelectStmt
	schName       string
	alias         string
	orderBy       []OrderByItem
	stopLimit     int
}

// buildSelectTableCoveringSpec analyzes all clauses of a single-core SELECT statement
// to determine the exact set of columns of (schName, ts, alias) needed to evaluate the query.
func buildSelectTableCoveringSpec(stmt *SelectStmt, schName string, ts *tableSchema, alias string) *coveringScanSpec {
	if stmt == nil || ts == nil || ts.RootPage <= 1 {
		return nil
	}
	if ts.WithoutRowID {
		orderItems, _ := resolveSingleTableOrderByItems(stmt, ts, alias)
		if len(orderItems) == 0 {
			return nil
		}
		return &coveringScanSpec{
			allowCovering: false,
			stmt:          stmt,
			schName:       schName,
			alias:         alias,
			orderBy:       orderItems,
			stopLimit:     -1,
		}
	}
	var needed map[int]bool
	var neededMask uint64
	useMaskOnly := len(ts.Columns) <= 64
	if !useMaskOnly {
		needed = make(map[int]bool)
	}
	allNeeded := false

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
	markAll := func() {
		allNeeded = true
		neededMask = ^uint64(0)
		if !useMaskOnly {
			for i := range ts.Columns {
				needed[i] = true
			}
		}
	}

	var walkExpr func(ex Expr)
	var walkSelect func(sel *SelectStmt)

	walkWindowSpec := func(ws WindowSpec) {
		for _, pb := range ws.PartitionBy {
			walkExpr(pb)
		}
		for _, ob := range ws.OrderBy {
			walkExpr(ob.Expr)
		}
		if ws.Frame != nil {
			walkExpr(ws.Frame.Start.Offset)
			walkExpr(ws.Frame.End.Offset)
		}
	}

	walkExpr = func(ex Expr) {
		if ex == nil || allNeeded {
			return
		}
		switch n := ex.(type) {
		case *IdentExpr:
			if n.Table != "" && !matchesTableQualifier(n.Schema, n.Table) {
				return
			}
			cLow := strings.ToLower(n.Name)
			if ci, ok := ts.ColIndex[cLow]; ok {
				if useMaskOnly {
					neededMask |= uint64(1) << uint(ci)
				} else {
					needed[ci] = true
				}
			}
		case *UnaryExpr:
			walkExpr(n.Expr)
		case *BinaryExpr:
			walkExpr(n.Left)
			walkExpr(n.Right)
		case *IsNullExpr:
			walkExpr(n.Expr)
		case *BetweenExpr:
			walkExpr(n.Expr)
			walkExpr(n.Low)
			walkExpr(n.High)
		case *InExpr:
			walkExpr(n.Expr)
			for _, it := range n.List {
				walkExpr(it)
			}
			if n.Subquery != nil {
				walkSelect(n.Subquery)
			}
		case *RowValueExpr:
			for _, el := range n.Elems {
				walkExpr(el)
			}
		case *LikeExpr:
			walkExpr(n.Expr)
			walkExpr(n.Pattern)
			walkExpr(n.Escape)
		case *MatchExpr:
			walkExpr(n.Expr)
			walkExpr(n.Pattern)
		case *FuncCallExpr:
			for _, a := range n.Args {
				walkExpr(a)
			}
			for _, wg := range n.WithinGroup {
				walkExpr(wg.Expr)
			}
			walkExpr(n.Filter)
		case *WindowExpr:
			if n.Func != nil {
				walkExpr(n.Func)
			}
			walkExpr(n.Filter)
			walkWindowSpec(n.Spec)
		case *CaseExpr:
			walkExpr(n.Operand)
			for _, w := range n.Whens {
				walkExpr(w.Cond)
				walkExpr(w.Then)
			}
			walkExpr(n.Else)
		case *CastExpr:
			walkExpr(n.Expr)
		case *SubqueryExpr:
			walkSelect(n.Select)
		}
	}

	walkSelect = func(sel *SelectStmt) {
		if sel == nil || allNeeded {
			return
		}
		if sel.With != nil {
			for _, cte := range sel.With.CTEs {
				walkSelect(cte.Select)
			}
		}
		for _, it := range sel.Items {
			if it.Star {
				if sel == stmt {
					markAll()
					return
				}
			} else if it.TableStar != "" {
				if matchesTableQualifier(it.SchemaStar, it.TableStar) {
					markAll()
					return
				}
			} else {
				walkExpr(it.Expr)
			}
		}
		for _, row := range sel.ValuesRows {
			for _, ex := range row {
				walkExpr(ex)
			}
		}
		if sel.From != nil {
			if sel.From.Subquery != nil {
				walkSelect(sel.From.Subquery)
			}
			for _, a := range sel.From.TableFuncArgs {
				walkExpr(a)
			}
		}
		for _, jc := range sel.Joins {
			if jc.Right.Subquery != nil {
				walkSelect(jc.Right.Subquery)
			}
			for _, a := range jc.Right.TableFuncArgs {
				walkExpr(a)
			}
			walkExpr(jc.On)
		}
		walkExpr(sel.Where)
		for _, gb := range sel.GroupBy {
			walkExpr(gb)
		}
		walkExpr(sel.Having)
		walkExpr(sel.Qualify)
		for _, nw := range sel.NamedWindows {
			walkWindowSpec(nw.Spec)
		}
		for _, ob := range sel.OrderBy {
			walkExpr(ob.Expr)
		}
		walkExpr(sel.Limit)
		walkExpr(sel.Offset)
		for _, cb := range sel.Compounds {
			walkSelect(cb.Core)
		}
	}

	walkSelect(stmt)
	if !useMaskOnly {
		neededMask = ^uint64(0)
	} else if allNeeded {
		neededMask = ^uint64(0)
	}
	orderItems, _ := resolveSingleTableOrderByItems(stmt, ts, alias)
	return &coveringScanSpec{
		allowCovering: true,
		neededCols:    needed,
		neededMask:    neededMask,
		hasNeededMask: true,
		stmt:          stmt,
		schName:       schName,
		alias:         alias,
		orderBy:       orderItems,
		stopLimit:     -1,
	}
}

// isCoveringRowIDIndex reports whether secondary index idx on rowid table ts covers every
// column in spec.neededCols via plain binary-collated index columns and/or the trailing rowid.
func isCoveringRowIDIndex(ts *tableSchema, idx *indexSchema, spec *coveringScanSpec) bool {
	if spec == nil || !spec.allowCovering || ts == nil || ts.WithoutRowID || ts.RootPage <= 1 || idx == nil {
		return false
	}
	// Secondary index entries on rowid tables only store plain binary values losslessly when
	// both column and index slot use binary/default collation.
	var colCovered func(ci int, visiting map[int]bool) bool
	colCovered = func(ci int, visiting map[int]bool) bool {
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
		// A VIRTUAL generated column is covered if all of its referenced base columns are covered!
		if ts.Columns[ci].IsGenerated && !ts.Columns[ci].GeneratedStored && ts.Columns[ci].GeneratedExpr != nil {
			if visiting == nil {
				visiting = make(map[int]bool)
			}
			if visiting[ci] {
				return false
			}
			visiting[ci] = true
			deps := make(map[int]bool)
			if err := collectAndValidateGeneratedExprDeps(ts, ci, ts.Columns[ci].GeneratedExpr, deps); err != nil {
				return false
			}
			for depCI := range deps {
				if !colCovered(depCI, visiting) {
					return false
				}
			}
			return true
		}
		return false
	}

	if spec.hasNeededMask && len(ts.Columns) <= 64 {
		for ci := 0; ci < len(ts.Columns); ci++ {
			if (spec.neededMask & (uint64(1) << uint(ci))) != 0 {
				if !colCovered(ci, nil) {
					return false
				}
			}
		}
		return true
	}
	for ci := range spec.neededCols {
		if !colCovered(ci, nil) {
			return false
		}
	}
	return true
}

// chooseBestCoveringScanIndex selects the narrowest covering secondary index on rowid table ts
// for a full index-only scan (SCAN tbl USING COVERING INDEX idx) when no SEARCH seek applies.
func chooseBestCoveringScanIndex(ts *tableSchema, alias string, where Expr, spec *coveringScanSpec) *indexSchema {
	if spec == nil || !spec.allowCovering || ts == nil || ts.WithoutRowID || ts.RootPage <= 1 || len(ts.Indexes) == 0 {
		return nil
	}
	var best *indexSchema
	for _, idx := range ts.Indexes {
		if idx.IsPartial && !queryImpliesPartialPredicate(ts, alias, where, idx.Where) {
			continue
		}
		if !isCoveringRowIDIndex(ts, idx, spec) {
			continue
		}
		if best == nil {
			best = idx
			continue
		}
		// If both have stat1 row counts, prefer the index with fewer entries (e.g. an implied partial covering index!).
		if idx.Stat1 != nil && best.Stat1 != nil && idx.Stat1.RowCount != best.Stat1.RowCount {
			if idx.Stat1.RowCount < best.Stat1.RowCount {
				best = idx
			}
			continue
		}
		// Prefer an implied partial index over a full index when unanalyzed, else narrower key arity.
		if idx.IsPartial && !best.IsPartial {
			best = idx
			continue
		}
		if idx.IsPartial == best.IsPartial && len(idx.ColIndices) < len(best.ColIndices) {
			best = idx
		}
	}
	return best
}

// reconstructRowFromCoveringIndex builds the logical []Value row directly from an Index B-Tree
// record's key values + trailing rowid without touching the Table B-Tree.
func reconstructRowFromCoveringIndex(ts *tableSchema, idx *indexSchema, entryKeys []Value, rowid int64) ([]Value, error) {
	vals := make([]Value, len(ts.Columns))
	populated := make([]bool, len(ts.Columns))
	if ts.RowIDColIdx >= 0 && ts.RowIDColIdx < len(vals) {
		vals[ts.RowIDColIdx] = IntValue(rowid)
		populated[ts.RowIDColIdx] = true
	}
	for k, ci := range idx.ColIndices {
		if ci < 0 || ci >= len(ts.Columns) || k >= len(entryKeys) {
			continue
		}
		if k < len(idx.ColExprs) && idx.ColExprs[k] != nil {
			continue
		}
		if ci == ts.RowIDColIdx {
			vals[ci] = IntValue(rowid)
			populated[ci] = true
			continue
		}
		if isBinaryCollation(ts.Columns[ci].Collation) && k < len(idx.Columns) && isBinaryCollation(idx.Columns[k].Collation) {
			vals[ci] = ApplyAffinity(entryKeys[k], ts.Columns[ci].Affinity)
			populated[ci] = true
		}
	}
	if ts.HasVirtualGenerated {
		ec := &evalContext{
			ctx:      context.Background(),
			bindings: singleTableBinding(ts, ""),
			row:      &evalRow{slices: []rowSlice{{rowid: rowid, hasRowID: true, values: vals}}},
		}
		for _, gi := range ts.GeneratedOrder {
			if gi < 0 || gi >= len(ts.Columns) || populated[gi] {
				continue
			}
			col := ts.Columns[gi]
			if !col.IsGenerated || col.GeneratedStored || col.GeneratedExpr == nil {
				continue
			}
			deps := make(map[int]bool)
			if err := collectAndValidateGeneratedExprDeps(ts, gi, col.GeneratedExpr, deps); err != nil {
				continue
			}
			allDepsPopulated := true
			for depCI := range deps {
				if depCI < 0 || depCI >= len(populated) || !populated[depCI] {
					allDepsPopulated = false
					break
				}
			}
			if !allDepsPopulated {
				continue
			}
			v, err := evalExpr(ec, col.GeneratedExpr)
			if err != nil {
				return nil, err
			}
			vals[gi] = ApplyAffinity(v, col.Affinity)
			populated[gi] = true
		}
	}
	return vals, nil
}
