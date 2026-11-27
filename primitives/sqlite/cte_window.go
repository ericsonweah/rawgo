package sqlite

import (
	"context"
	"fmt"
	"sort"
	"strings"
)

const (
	maxRecursiveCTEIterations = 10000
	maxRecursiveCTERows       = 500000
)

func selectReferencesTable(stmt *SelectStmt, targetName string) bool {
	if stmt == nil {
		return false
	}
	if stmt.With != nil {
		for _, cte := range stmt.With.CTEs {
			if strings.EqualFold(cte.Name, targetName) {
				// Shadowed by inner WITH of the same name.
				return false
			}
			if selectReferencesTable(cte.Select, targetName) {
				return true
			}
		}
	}
	if tableRefReferences(stmt.From, targetName) {
		return true
	}
	for _, jc := range stmt.Joins {
		if tableRefReferences(&jc.Right, targetName) || exprReferencesTable(jc.On, targetName) {
			return true
		}
	}
	for _, it := range stmt.Items {
		if exprReferencesTable(it.Expr, targetName) {
			return true
		}
	}
	for _, row := range stmt.ValuesRows {
		for _, ex := range row {
			if exprReferencesTable(ex, targetName) {
				return true
			}
		}
	}
	if exprReferencesTable(stmt.Where, targetName) || exprReferencesTable(stmt.Having, targetName) || exprReferencesTable(stmt.Qualify, targetName) {
		return true
	}
	for _, ge := range stmt.GroupBy {
		if exprReferencesTable(ge, targetName) {
			return true
		}
	}
	for _, cb := range stmt.Compounds {
		if selectReferencesTable(cb.Core, targetName) {
			return true
		}
	}
	for _, ob := range stmt.OrderBy {
		if exprReferencesTable(ob.Expr, targetName) {
			return true
		}
	}
	return false
}

func tableRefReferences(ref *TableRef, targetName string) bool {
	if ref == nil {
		return false
	}
	if ref.Source != nil {
		return tableRefReferences(ref.Source, targetName)
	}
	if ref.Subquery != nil {
		return selectReferencesTable(ref.Subquery, targetName)
	}
	if ref.IsTableFunc {
		for _, a := range ref.TableFuncArgs {
			if exprReferencesTable(a, targetName) {
				return true
			}
		}
		return false
	}
	return strings.EqualFold(ref.Name, targetName)
}

func exprReferencesTable(e Expr, targetName string) bool {
	if e == nil {
		return false
	}
	switch n := e.(type) {
	case *SubqueryExpr:
		return selectReferencesTable(n.Select, targetName)
	case *InExpr:
		if exprReferencesTable(n.Expr, targetName) || selectReferencesTable(n.Subquery, targetName) {
			return true
		}
		for _, it := range n.List {
			if exprReferencesTable(it, targetName) {
				return true
			}
		}
		return false
	case *RowValueExpr:
		for _, el := range n.Elems {
			if exprReferencesTable(el, targetName) {
				return true
			}
		}
		return false
	case *UnaryExpr:
		return exprReferencesTable(n.Expr, targetName)
	case *BinaryExpr:
		return exprReferencesTable(n.Left, targetName) || exprReferencesTable(n.Right, targetName)
	case *IsNullExpr:
		return exprReferencesTable(n.Expr, targetName)
	case *BetweenExpr:
		return exprReferencesTable(n.Expr, targetName) || exprReferencesTable(n.Low, targetName) || exprReferencesTable(n.High, targetName)
	case *LikeExpr:
		return exprReferencesTable(n.Expr, targetName) || exprReferencesTable(n.Pattern, targetName) || exprReferencesTable(n.Escape, targetName)
	case *FuncCallExpr:
		for _, a := range n.Args {
			if exprReferencesTable(a, targetName) {
				return true
			}
		}
		return exprReferencesTable(n.Filter, targetName)
	case *WindowExpr:
		if n.Func != nil {
			for _, a := range n.Func.Args {
				if exprReferencesTable(a, targetName) {
					return true
				}
			}
		}
		if exprReferencesTable(n.Filter, targetName) {
			return true
		}
		for _, pe := range n.Spec.PartitionBy {
			if exprReferencesTable(pe, targetName) {
				return true
			}
		}
		for _, ob := range n.Spec.OrderBy {
			if exprReferencesTable(ob.Expr, targetName) {
				return true
			}
		}
		if n.Spec.Frame != nil {
			if exprReferencesTable(n.Spec.Frame.Start.Offset, targetName) || exprReferencesTable(n.Spec.Frame.End.Offset, targetName) {
				return true
			}
		}
		return false
	case *CaseExpr:
		if exprReferencesTable(n.Operand, targetName) || exprReferencesTable(n.Else, targetName) {
			return true
		}
		for _, w := range n.Whens {
			if exprReferencesTable(w.Cond, targetName) || exprReferencesTable(w.Then, targetName) {
				return true
			}
		}
		return false
	case *CastExpr:
		return exprReferencesTable(n.Expr, targetName)
	default:
		return false
	}
}

func cloneCTEScope(in map[string]*materializedCTE) map[string]*materializedCTE {
	out := make(map[string]*materializedCTE, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func buildMaterializedCTE(name string, explicitCols []string, defaultCols []string, rows [][]Value) (*materializedCTE, error) {
	cols := defaultCols
	if len(explicitCols) > 0 {
		if len(defaultCols) > 0 && len(explicitCols) != len(defaultCols) {
			return nil, fmt.Errorf("%w: table %s has %d values for %d columns", ErrSyntax, name, len(defaultCols), len(explicitCols))
		}
		cols = explicitCols
	}
	colIdx := make(map[string]int, len(cols))
	for i, c := range cols {
		low := strings.ToLower(c)
		if _, dup := colIdx[low]; !dup {
			colIdx[low] = i
		}
	}
	return &materializedCTE{
		name:     name,
		columns:  cols,
		colIndex: colIdx,
		rows:     rows,
	}, nil
}

func canonicalRowKey(row []Value) string {
	norm := make([]Value, len(row))
	for i, v := range row {
		norm[i] = canonicalGroupValue(v)
	}
	return string(EncodeRecord(norm))
}

func copyValueRow(row []Value) []Value {
	cp := make([]Value, len(row))
	copy(cp, row)
	return cp
}

func (e *Engine) materializeWithClause(
	ctx context.Context,
	wc *WithClause,
	params []NamedParam,
	outerScope map[string]*materializedCTE,
) (map[string]*materializedCTE, error) {
	scope := cloneCTEScope(outerScope)
	for _, cte := range wc.CTEs {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		low := strings.ToLower(cte.Name)
		if wc.Recursive && selectReferencesTable(cte.Select, cte.Name) {
			mat, err := e.evalRecursiveCTE(ctx, cte, params, scope)
			if err != nil {
				return nil, err
			}
			scope[low] = mat
			continue
		}

		// Non-recursive CTE: ensure it is evaluated without binding itself unless an outer CTE/table exists.
		evalScope := cloneCTEScope(scope)
		delete(evalScope, low)
		qr, err := e.execSelectWithCTEs(ctx, cte.Select, params, evalScope)
		if err != nil {
			return nil, err
		}
		mat, err := buildMaterializedCTE(cte.Name, cte.Columns, qr.Columns, qr.Rows)
		if err != nil {
			return nil, err
		}
		scope[low] = mat
	}
	return scope, nil
}

func (e *Engine) evalRecursiveCTE(
	ctx context.Context,
	cte CTEDef,
	params []NamedParam,
	baseScope map[string]*materializedCTE,
) (*materializedCTE, error) {
	sel := cte.Select
	if sel == nil || len(sel.Compounds) == 0 {
		return nil, fmt.Errorf("%w: recursive CTE %s requires UNION or UNION ALL", ErrSyntax, cte.Name)
	}

	lastIdx := len(sel.Compounds) - 1
	recBranch := sel.Compounds[lastIdx]
	if recBranch.Op != CompoundUnion && recBranch.Op != CompoundUnionAll {
		return nil, fmt.Errorf("%w: recursive CTE %s must use UNION or UNION ALL", ErrSyntax, cte.Name)
	}

	anchorStmt := *sel
	anchorStmt.With = sel.With
	anchorStmt.Compounds = sel.Compounds[:lastIdx]
	anchorStmt.OrderBy = nil
	anchorStmt.Limit = nil
	anchorStmt.Offset = nil

	if selectReferencesTable(&anchorStmt, cte.Name) {
		return nil, fmt.Errorf("%w: circular reference in anchor of recursive CTE %s", ErrSyntax, cte.Name)
	}

	low := strings.ToLower(cte.Name)
	anchorScope := cloneCTEScope(baseScope)
	delete(anchorScope, low)

	anchorRes, err := e.execSelectWithCTEs(ctx, &anchorStmt, params, anchorScope)
	if err != nil {
		return nil, err
	}

	cols := anchorRes.Columns
	if len(cte.Columns) > 0 {
		if len(cte.Columns) != len(anchorRes.Columns) {
			return nil, fmt.Errorf("%w: table %s has %d values for %d columns", ErrSyntax, cte.Name, len(anchorRes.Columns), len(cte.Columns))
		}
		cols = cte.Columns
	}

	dedup := recBranch.Op == CompoundUnion
	seen := make(map[string]bool)
	var allRows [][]Value
	var working [][]Value

	for _, r := range anchorRes.Rows {
		rc := copyValueRow(r)
		if dedup {
			k := canonicalRowKey(rc)
			if seen[k] {
				continue
			}
			seen[k] = true
		}
		allRows = append(allRows, rc)
		working = append(working, rc)
	}

	for iter := 0; len(working) > 0; iter++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if iter >= maxRecursiveCTEIterations {
			return nil, fmt.Errorf("sqlite: recursive CTE %q exceeded maximum recursion depth (%d iterations)", cte.Name, maxRecursiveCTEIterations)
		}
		if len(allRows) > maxRecursiveCTERows {
			return nil, fmt.Errorf("sqlite: recursive CTE %q exceeded maximum row cap (%d rows)", cte.Name, maxRecursiveCTERows)
		}

		workCTE, err := buildMaterializedCTE(cte.Name, cols, cols, working)
		if err != nil {
			return nil, err
		}
		stepScope := cloneCTEScope(baseScope)
		stepScope[low] = workCTE

		stepRes, err := e.execSelectCore(ctx, recBranch.Core, params, stepScope)
		if err != nil {
			return nil, err
		}
		if len(stepRes.Columns) != len(cols) {
			return nil, fmt.Errorf("%w: SELECTs to the left and right of UNION do not have the same number of result columns", ErrSyntax)
		}

		var nextWorking [][]Value
		for _, r := range stepRes.Rows {
			rc := copyValueRow(r)
			if dedup {
				k := canonicalRowKey(rc)
				if seen[k] {
					continue
				}
				seen[k] = true
			}
			allRows = append(allRows, rc)
			nextWorking = append(nextWorking, rc)
		}
		working = nextWorking
	}

	if len(sel.OrderBy) > 0 || sel.Limit != nil || sel.Offset != nil {
		allRows, err = e.applyCompoundOrderAndLimit(ctx, cols, allRows, sel.OrderBy, sel.Offset, sel.Limit, params, baseScope)
		if err != nil {
			return nil, err
		}
	}

	return buildMaterializedCTE(cte.Name, cols, cols, allRows)
}

func (e *Engine) evalValuesCore(ctx context.Context, stmt *SelectStmt, params []NamedParam, cteScope map[string]*materializedCTE) (*QueryResult, error) {
	arity := len(stmt.ValuesRows[0])
	cols := make([]string, arity)
	for i := 0; i < arity; i++ {
		cols[i] = fmt.Sprintf("column%d", i+1)
	}
	ec := &evalContext{
		ctx:      ctx,
		engine:   e,
		params:   params,
		cteScope: cteScope,
	}
	rows := make([][]Value, len(stmt.ValuesRows))
	for ri, exprRow := range stmt.ValuesRows {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		vals := make([]Value, arity)
		for ci, ex := range exprRow {
			v, err := evalExpr(ec, ex)
			if err != nil {
				return nil, err
			}
			vals[ci] = v
		}
		rows[ri] = vals
	}
	return &QueryResult{
		Columns: cols,
		Rows:    rows,
	}, nil
}

func applyCompoundOp(op CompoundOp, leftRows, rightRows [][]Value) [][]Value {
	switch op {
	case CompoundUnionAll:
		out := make([][]Value, 0, len(leftRows)+len(rightRows))
		out = append(out, leftRows...)
		out = append(out, rightRows...)
		return out

	case CompoundUnion:
		seen := make(map[string]bool, len(leftRows)+len(rightRows))
		var out [][]Value
		for _, r := range leftRows {
			k := canonicalRowKey(r)
			if !seen[k] {
				seen[k] = true
				out = append(out, r)
			}
		}
		for _, r := range rightRows {
			k := canonicalRowKey(r)
			if !seen[k] {
				seen[k] = true
				out = append(out, r)
			}
		}
		return out

	case CompoundIntersect:
		rightSet := make(map[string]bool, len(rightRows))
		for _, r := range rightRows {
			rightSet[canonicalRowKey(r)] = true
		}
		seen := make(map[string]bool)
		var out [][]Value
		for _, r := range leftRows {
			k := canonicalRowKey(r)
			if rightSet[k] && !seen[k] {
				seen[k] = true
				out = append(out, r)
			}
		}
		return out

	case CompoundExcept:
		rightSet := make(map[string]bool, len(rightRows))
		for _, r := range rightRows {
			rightSet[canonicalRowKey(r)] = true
		}
		seen := make(map[string]bool)
		var out [][]Value
		for _, r := range leftRows {
			k := canonicalRowKey(r)
			if !rightSet[k] && !seen[k] {
				seen[k] = true
				out = append(out, r)
			}
		}
		return out
	}
	return leftRows
}

func (e *Engine) applyCompoundOrderAndLimit(
	ctx context.Context,
	cols []string,
	rows [][]Value,
	orderBy []OrderByItem,
	offsetExpr Expr,
	limitExpr Expr,
	params []NamedParam,
	cteScope map[string]*materializedCTE,
) ([][]Value, error) {
	outRows := rows
	if len(orderBy) > 0 && len(outRows) > 1 {
		colIndex := make(map[string]int, len(cols))
		for i, c := range cols {
			low := strings.ToLower(c)
			if _, exists := colIndex[low]; !exists {
				colIndex[low] = i
			}
		}
		binds := []tableBinding{{
			colNames: cols,
			colIndex: colIndex,
		}}

		sortKeys := make([][]Value, len(outRows))
		for ri, row := range outRows {
			ec := &evalContext{
				ctx:      ctx,
				engine:   e,
				params:   params,
				bindings: binds,
				row:      &evalRow{slices: []rowSlice{{values: row}}},
				cteScope: cteScope,
			}
			keys := make([]Value, len(orderBy))
			for oi, ob := range orderBy {
				if lit, ok := ob.Expr.(*LiteralExpr); ok && lit.Val.Kind() == KindInt64 {
					ord := int(lit.Val.Int64())
					if ord < 1 || ord > len(cols) {
						return nil, fmt.Errorf("%w: ORDER BY term %d out of range (1..%d)", ErrSyntax, ord, len(cols))
					}
					keys[oi] = row[ord-1]
					continue
				}
				kv, err := evalExpr(ec, ob.Expr)
				if err != nil {
					return nil, err
				}
				keys[oi] = kv
			}
			sortKeys[ri] = keys
		}

		indices := make([]int, len(outRows))
		for i := range indices {
			indices[i] = i
		}
		sort.SliceStable(indices, func(a, b int) bool {
			return compareOrderKeysLess(sortKeys[indices[a]], sortKeys[indices[b]], orderBy)
		})
		sorted := make([][]Value, len(outRows))
		for i, idx := range indices {
			sorted[i] = outRows[idx]
		}
		outRows = sorted
	}

	constEC := &evalContext{ctx: ctx, engine: e, params: params, cteScope: cteScope}
	if offsetExpr != nil {
		ov, err := evalExpr(constEC, offsetExpr)
		if err != nil {
			return nil, err
		}
		off := int(toNumericValue(ov).Int64())
		if off < 0 {
			off = 0
		}
		if off >= len(outRows) {
			outRows = nil
		} else {
			outRows = outRows[off:]
		}
	}
	if limitExpr != nil {
		lv, err := evalExpr(constEC, limitExpr)
		if err != nil {
			return nil, err
		}
		lim := int(toNumericValue(lv).Int64())
		if lim >= 0 && lim < len(outRows) {
			outRows = outRows[:lim]
		}
	}
	return outRows, nil
}

func compareOrderKeysLess(ka, kb []Value, orderBy []OrderByItem) bool {
	for oi, ob := range orderBy {
		va, vb := ka[oi], kb[oi]
		if va.IsNull() && vb.IsNull() {
			continue
		}
		if va.IsNull() || vb.IsNull() {
			nullsFirst := !ob.Desc
			if ob.NullsFirst != nil {
				nullsFirst = *ob.NullsFirst
			}
			if va.IsNull() {
				return nullsFirst
			}
			return !nullsFirst
		}
		cmp := CompareValues(va, vb)
		if cmp != 0 {
			if ob.Desc {
				return cmp > 0
			}
			return cmp < 0
		}
	}
	return false
}

func orderKeysEqual(ka, kb []Value) bool {
	if len(ka) != len(kb) {
		return false
	}
	for i := range ka {
		if ka[i].IsNull() && kb[i].IsNull() {
			continue
		}
		if ka[i].IsNull() || kb[i].IsNull() {
			return false
		}
		if CompareValues(ka[i], kb[i]) != 0 {
			return false
		}
	}
	return true
}

// ============================================================================
// Window Function Evaluation Engine
// ============================================================================

type windowInputRow struct {
	repRow    *evalRow
	groupRows []*evalRow
	grouping  *groupingEvalState
}

func validateWindowSpecs(named []NamedWindowDef, winExprs []*WindowExpr) error {
	seen := make(map[string]bool, len(named))
	for _, nw := range named {
		low := strings.ToLower(nw.Name)
		if seen[low] {
			return fmt.Errorf("%w: duplicate WINDOW name: %s", ErrSyntax, nw.Name)
		}
		seen[low] = true
	}
	for _, nw := range named {
		if _, err := resolveWindowSpecWithVisited(nw.Spec, named, map[string]bool{strings.ToLower(nw.Name): true}); err != nil {
			return err
		}
	}
	for _, we := range winExprs {
		if _, err := resolveWindowSpec(we.Spec, named); err != nil {
			return err
		}
	}
	return nil
}

func resolveWindowSpec(spec WindowSpec, named []NamedWindowDef) (WindowSpec, error) {
	return resolveWindowSpecWithVisited(spec, named, make(map[string]bool))
}

func resolveWindowSpecWithVisited(spec WindowSpec, named []NamedWindowDef, visited map[string]bool) (WindowSpec, error) {
	if spec.BaseName == "" {
		return spec, nil
	}
	low := strings.ToLower(spec.BaseName)
	if visited[low] {
		return WindowSpec{}, fmt.Errorf("%w: circular window definition: %s", ErrSyntax, spec.BaseName)
	}
	var found *NamedWindowDef
	for i := range named {
		if strings.EqualFold(named[i].Name, spec.BaseName) {
			found = &named[i]
			break
		}
	}
	if found == nil {
		return WindowSpec{}, fmt.Errorf("%w: no such window: %s", ErrSyntax, spec.BaseName)
	}
	visited[low] = true
	baseResolved, err := resolveWindowSpecWithVisited(found.Spec, named, visited)
	delete(visited, low)
	if err != nil {
		return WindowSpec{}, err
	}

	// Bare reference `OVER w` (without parentheses) inherits the named window verbatim.
	if !spec.HasParens {
		return baseResolved, nil
	}

	// Chained window `OVER (w ...)` or `WINDOW w2 AS (w ...)`: enforce SQLite / SQL:2003 chaining rules.
	if len(spec.PartitionBy) > 0 {
		return WindowSpec{}, fmt.Errorf("%w: cannot override PARTITION clause of window: %s", ErrSyntax, spec.BaseName)
	}
	if len(spec.OrderBy) > 0 && len(baseResolved.OrderBy) > 0 {
		return WindowSpec{}, fmt.Errorf("%w: cannot override ORDER BY clause of window: %s", ErrSyntax, spec.BaseName)
	}
	if baseResolved.Frame != nil {
		return WindowSpec{}, fmt.Errorf("%w: cannot override frame specification of window: %s", ErrSyntax, spec.BaseName)
	}

	out := WindowSpec{
		HasParens:   true,
		PartitionBy: baseResolved.PartitionBy,
		OrderBy:     baseResolved.OrderBy,
		Frame:       spec.Frame,
	}
	if len(spec.OrderBy) > 0 {
		out.OrderBy = spec.OrderBy
	}
	return out, nil
}

func buildExcludedFramePositions(
	startPos, endPos, pos int,
	peerStart, peerEnd []int,
	exclude FrameExclude,
) []int {
	if startPos > endPos {
		return nil
	}
	out := make([]int, 0, endPos-startPos+1)
	pStart, pEnd := peerStart[pos], peerEnd[pos]
	for q := startPos; q <= endPos; q++ {
		switch exclude {
		case ExcludeCurrentRow:
			if q == pos {
				continue
			}
		case ExcludeGroup:
			if q >= pStart && q <= pEnd {
				continue
			}
		case ExcludeTies:
			if q >= pStart && q <= pEnd && q != pos {
				continue
			}
		}
		out = append(out, q)
	}
	return out
}

func (e *Engine) evaluateWindowFunctions(
	ctx context.Context,
	winExprs []*WindowExpr,
	namedWindows []NamedWindowDef,
	inputRows []windowInputRow,
	bindings []tableBinding,
	params []NamedParam,
	cteScope map[string]*materializedCTE,
) ([]map[*WindowExpr]Value, error) {
	res := make([]map[*WindowExpr]Value, len(inputRows))
	for i := range res {
		res[i] = make(map[*WindowExpr]Value, len(winExprs))
	}
	if len(inputRows) == 0 || len(winExprs) == 0 {
		return res, nil
	}

	makeRowEC := func(rIdx int) *evalContext {
		wr := inputRows[rIdx]
		return &evalContext{
			ctx:       ctx,
			engine:    e,
			params:    params,
			bindings:  bindings,
			row:       wr.repRow,
			groupRows: wr.groupRows,
			cteScope:  cteScope,
			grouping:  wr.grouping,
		}
	}

	for _, we := range winExprs {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		spec, err := resolveWindowSpec(we.Spec, namedWindows)
		if err != nil {
			return nil, err
		}

		// 1. Partition input row indices while preserving arrival order within each partition.
		var partitions [][]int
		if len(spec.PartitionBy) == 0 {
			all := make([]int, len(inputRows))
			for i := range all {
				all[i] = i
			}
			partitions = [][]int{all}
		} else {
			partMap := make(map[string]int)
			for rIdx := range inputRows {
				ec := makeRowEC(rIdx)
				pKeys := make([]Value, len(spec.PartitionBy))
				for pi, pe := range spec.PartitionBy {
					pv, err := evalExpr(ec, pe)
					if err != nil {
						return nil, err
					}
					pKeys[pi] = canonicalGroupValue(pv)
				}
				k := string(EncodeRecord(pKeys))
				if pIdx, exists := partMap[k]; exists {
					partitions[pIdx] = append(partitions[pIdx], rIdx)
				} else {
					partMap[k] = len(partitions)
					partitions = append(partitions, []int{rIdx})
				}
			}
		}

		// 2. Process each partition independently.
		for _, part := range partitions {
			n := len(part)
			if n == 0 {
				continue
			}

			orderKeys := make([][]Value, n)
			if len(spec.OrderBy) > 0 {
				rawKeys := make([][]Value, n)
				for pos, rIdx := range part {
					ec := makeRowEC(rIdx)
					kv := make([]Value, len(spec.OrderBy))
					for oi, ob := range spec.OrderBy {
						v, err := evalExpr(ec, ob.Expr)
						if err != nil {
							return nil, err
						}
						kv[oi] = v
					}
					rawKeys[pos] = kv
				}
				localIdx := make([]int, n)
				for i := range localIdx {
					localIdx[i] = i
				}
				sort.SliceStable(localIdx, func(a, b int) bool {
					return compareOrderKeysLess(rawKeys[localIdx[a]], rawKeys[localIdx[b]], spec.OrderBy)
				})
				sortedPart := make([]int, n)
				for i, li := range localIdx {
					sortedPart[i] = part[li]
					orderKeys[i] = rawKeys[li]
				}
				part = sortedPart
			}

			// Compute peer group bounds and ranks across sorted partition positions 0..n-1.
			peerStart := make([]int, n)
			peerEnd := make([]int, n)
			peerGroupIdx := make([]int, n)
			var groupStarts []int
			var groupEnds []int

			if len(spec.OrderBy) == 0 {
				groupStarts = []int{0}
				groupEnds = []int{n - 1}
				for i := 0; i < n; i++ {
					peerStart[i] = 0
					peerEnd[i] = n - 1
					peerGroupIdx[i] = 0
				}
			} else {
				curStart := 0
				for i := 1; i <= n; i++ {
					if i == n || !orderKeysEqual(orderKeys[curStart], orderKeys[i]) {
						gIdx := len(groupStarts)
						groupStarts = append(groupStarts, curStart)
						groupEnds = append(groupEnds, i-1)
						for j := curStart; j < i; j++ {
							peerStart[j] = curStart
							peerEnd[j] = i - 1
							peerGroupIdx[j] = gIdx
						}
						curStart = i
					}
				}
			}

			fnName := ""
			if we.Func != nil {
				fnName = we.Func.Name
			}

			switch fnName {
			case "ROW_NUMBER":
				if len(we.Func.Args) != 0 {
					return nil, fmt.Errorf("%w: ROW_NUMBER() takes no arguments", ErrSyntax)
				}
				for pos, rIdx := range part {
					res[rIdx][we] = IntValue(int64(pos + 1))
				}

			case "RANK":
				if len(we.Func.Args) != 0 {
					return nil, fmt.Errorf("%w: RANK() takes no arguments", ErrSyntax)
				}
				for pos, rIdx := range part {
					res[rIdx][we] = IntValue(int64(peerStart[pos] + 1))
				}

			case "DENSE_RANK":
				if len(we.Func.Args) != 0 {
					return nil, fmt.Errorf("%w: DENSE_RANK() takes no arguments", ErrSyntax)
				}
				for pos, rIdx := range part {
					res[rIdx][we] = IntValue(int64(peerGroupIdx[pos] + 1))
				}

			case "PERCENT_RANK":
				if len(we.Func.Args) != 0 {
					return nil, fmt.Errorf("%w: PERCENT_RANK() takes no arguments", ErrSyntax)
				}
				for pos, rIdx := range part {
					if n <= 1 {
						res[rIdx][we] = RealValue(0.0)
					} else {
						res[rIdx][we] = RealValue(float64(peerStart[pos]) / float64(n-1))
					}
				}

			case "CUME_DIST":
				if len(we.Func.Args) != 0 {
					return nil, fmt.Errorf("%w: CUME_DIST() takes no arguments", ErrSyntax)
				}
				for pos, rIdx := range part {
					res[rIdx][we] = RealValue(float64(peerEnd[pos]+1) / float64(n))
				}

			case "NTILE":
				if len(we.Func.Args) != 1 {
					return nil, fmt.Errorf("%w: NTILE() requires 1 argument", ErrSyntax)
				}
				for pos, rIdx := range part {
					ec := makeRowEC(rIdx)
					kv, err := evalExpr(ec, we.Func.Args[0])
					if err != nil {
						return nil, err
					}
					if kv.IsNull() {
						return nil, fmt.Errorf("%w: argument of ntile must be a positive integer", ErrSyntax)
					}
					num := toNumericValue(kv)
					k := int(num.Int64())
					if k <= 0 {
						return nil, fmt.Errorf("%w: argument of ntile must be a positive integer", ErrSyntax)
					}
					var bucket int
					if k >= n {
						bucket = pos + 1
					} else {
						base := n / k
						rem := n % k
						largeTotal := rem * (base + 1)
						if pos < largeTotal {
							bucket = pos/(base+1) + 1
						} else {
							bucket = rem + (pos-largeTotal)/base + 1
						}
					}
					res[rIdx][we] = IntValue(int64(bucket))
				}

			case "LAG", "LEAD":
				if len(we.Func.Args) < 1 || len(we.Func.Args) > 3 {
					return nil, fmt.Errorf("%w: %s() expects 1 to 3 arguments", ErrSyntax, fnName)
				}
				for pos, rIdx := range part {
					curEC := makeRowEC(rIdx)
					offset := 1
					if len(we.Func.Args) >= 2 {
						ov, err := evalExpr(curEC, we.Func.Args[1])
						if err != nil {
							return nil, err
						}
						if ov.IsNull() {
							offset = 0
						} else {
							offset = int(toNumericValue(ov).Int64())
						}
					}
					defVal := NullValue()
					if len(we.Func.Args) == 3 {
						dv, err := evalExpr(curEC, we.Func.Args[2])
						if err != nil {
							return nil, err
						}
						defVal = dv
					}
					target := pos - offset
					if fnName == "LEAD" {
						target = pos + offset
					}
					if target < 0 || target >= n {
						res[rIdx][we] = defVal
					} else {
						targetEC := makeRowEC(part[target])
						val, err := evalExpr(targetEC, we.Func.Args[0])
						if err != nil {
							return nil, err
						}
						res[rIdx][we] = val
					}
				}

			case "FIRST_VALUE", "LAST_VALUE", "NTH_VALUE",
				"SUM", "TOTAL", "COUNT", "AVG", "MIN", "MAX", "GROUP_CONCAT", "STRING_AGG",
				"JSON_GROUP_ARRAY", "ARRAY_AGG", "JSON_GROUP_OBJECT",
				"PERCENTILE_CONT", "PERCENTILE_DISC", "MEDIAN", "MODE":
				// Default SQLite window frame:
				// - RANGE BETWEEN UNBOUNDED PRECEDING AND CURRENT ROW when ORDER BY is present
				// - RANGE BETWEEN UNBOUNDED PRECEDING AND UNBOUNDED FOLLOWING when ORDER BY is omitted
				effFrame := spec.Frame
				if effFrame == nil {
					endBound := FrameBound{Kind: BoundUnboundedFollowing}
					if len(spec.OrderBy) > 0 {
						endBound = FrameBound{Kind: BoundCurrentRow}
					}
					effFrame = &FrameSpec{
						Mode:  FrameRange,
						Start: FrameBound{Kind: BoundUnboundedPreceding},
						End:   endBound,
					}
				}

				for pos, rIdx := range part {
					curEC := makeRowEC(rIdx)
					startPos, endPos, err := computeWindowFrameBounds(
						curEC, effFrame, pos, n, spec.OrderBy, orderKeys,
						peerStart, peerEnd, peerGroupIdx, groupStarts, groupEnds,
					)
					if err != nil {
						return nil, err
					}

					framePositions := buildExcludedFramePositions(
						startPos, endPos, pos, peerStart, peerEnd, effFrame.Exclude,
					)

					switch fnName {
					case "FIRST_VALUE":
						if len(we.Func.Args) != 1 {
							return nil, fmt.Errorf("%w: FIRST_VALUE() expects 1 argument", ErrSyntax)
						}
						if len(framePositions) == 0 {
							res[rIdx][we] = NullValue()
						} else {
							fEC := makeRowEC(part[framePositions[0]])
							v, err := evalExpr(fEC, we.Func.Args[0])
							if err != nil {
								return nil, err
							}
							res[rIdx][we] = v
						}

					case "LAST_VALUE":
						if len(we.Func.Args) != 1 {
							return nil, fmt.Errorf("%w: LAST_VALUE() expects 1 argument", ErrSyntax)
						}
						if len(framePositions) == 0 {
							res[rIdx][we] = NullValue()
						} else {
							lEC := makeRowEC(part[framePositions[len(framePositions)-1]])
							v, err := evalExpr(lEC, we.Func.Args[0])
							if err != nil {
								return nil, err
							}
							res[rIdx][we] = v
						}

					case "NTH_VALUE":
						if len(we.Func.Args) != 2 {
							return nil, fmt.Errorf("%w: NTH_VALUE() expects 2 arguments", ErrSyntax)
						}
						nv, err := evalExpr(curEC, we.Func.Args[1])
						if err != nil {
							return nil, err
						}
						if nv.IsNull() || nv.Kind() != KindInt64 || nv.Int64() <= 0 {
							return nil, fmt.Errorf("%w: second argument to nth_value must be a positive integer", ErrSyntax)
						}
						nth := int(nv.Int64())
						if nth > len(framePositions) {
							res[rIdx][we] = NullValue()
						} else {
							nEC := makeRowEC(part[framePositions[nth-1]])
							v, err := evalExpr(nEC, we.Func.Args[0])
							if err != nil {
								return nil, err
							}
							res[rIdx][we] = v
						}

					default:
						// Windowed aggregate (SUM, TOTAL, COUNT, AVG, MIN, MAX, GROUP_CONCAT, JSON_GROUP_ARRAY, JSON_GROUP_OBJECT)
						frameRows := make([]*evalRow, 0, len(framePositions))
						for _, q := range framePositions {
							wr := inputRows[part[q]]
							if wr.repRow != nil {
								frameRows = append(frameRows, wr.repRow)
							} else {
								frameRows = append(frameRows, &evalRow{})
							}
						}
						aggEC := &evalContext{
							ctx:       ctx,
							engine:    e,
							params:    params,
							bindings:  bindings,
							groupRows: frameRows,
							cteScope:  cteScope,
						}
						fcCopy := *we.Func
						if we.Filter != nil {
							fcCopy.Filter = we.Filter
						}
						v, err := evalAggregateFunc(aggEC, &fcCopy)
						if err != nil {
							return nil, err
						}
						res[rIdx][we] = v
					}
				}

			default:
				return nil, fmt.Errorf("%w: unknown window function %s", ErrSyntax, fnName)
			}
		}
	}

	return res, nil
}

func computeWindowFrameBounds(
	curEC *evalContext,
	frame *FrameSpec,
	pos int,
	n int,
	orderBy []OrderByItem,
	orderKeys [][]Value,
	peerStart []int,
	peerEnd []int,
	peerGroupIdx []int,
	groupStarts []int,
	groupEnds []int,
) (int, int, error) {
	evalNonNegIntOffset := func(e Expr) (int, error) {
		v, err := evalExpr(curEC, e)
		if err != nil {
			return 0, err
		}
		if v.IsNull() || v.Kind() != KindInt64 || v.Int64() < 0 {
			return 0, fmt.Errorf("%w: frame offset must be a non-negative integer", ErrSyntax)
		}
		return int(v.Int64()), nil
	}

	evalNonNegFloatOffset := func(e Expr) (float64, error) {
		v, err := evalExpr(curEC, e)
		if err != nil {
			return 0, err
		}
		if v.IsNull() {
			return 0, fmt.Errorf("%w: RANGE offset must not be NULL", ErrSyntax)
		}
		f := toNumericValue(v).Float64()
		if f < 0 {
			return 0, fmt.Errorf("%w: frame offset must be non-negative", ErrSyntax)
		}
		return f, nil
	}

	switch frame.Mode {
	case FrameRows:
		var sIdx, eIdx int
		switch frame.Start.Kind {
		case BoundUnboundedPreceding:
			sIdx = 0
		case BoundCurrentRow:
			sIdx = pos
		case BoundPreceding:
			off, err := evalNonNegIntOffset(frame.Start.Offset)
			if err != nil {
				return 1, 0, err
			}
			sIdx = pos - off
		case BoundFollowing:
			off, err := evalNonNegIntOffset(frame.Start.Offset)
			if err != nil {
				return 1, 0, err
			}
			sIdx = pos + off
		}
		switch frame.End.Kind {
		case BoundUnboundedFollowing:
			eIdx = n - 1
		case BoundCurrentRow:
			eIdx = pos
		case BoundPreceding:
			off, err := evalNonNegIntOffset(frame.End.Offset)
			if err != nil {
				return 1, 0, err
			}
			eIdx = pos - off
		case BoundFollowing:
			off, err := evalNonNegIntOffset(frame.End.Offset)
			if err != nil {
				return 1, 0, err
			}
			eIdx = pos + off
		}
		if sIdx < 0 {
			sIdx = 0
		}
		if eIdx >= n {
			eIdx = n - 1
		}
		if sIdx > eIdx || sIdx >= n || eIdx < 0 {
			return 1, 0, nil
		}
		return sIdx, eIdx, nil

	case FrameGroups:
		gCur := peerGroupIdx[pos]
		numGroups := len(groupStarts)
		var gStart, gEnd int
		switch frame.Start.Kind {
		case BoundUnboundedPreceding:
			gStart = 0
		case BoundCurrentRow:
			gStart = gCur
		case BoundPreceding:
			off, err := evalNonNegIntOffset(frame.Start.Offset)
			if err != nil {
				return 1, 0, err
			}
			gStart = gCur - off
		case BoundFollowing:
			off, err := evalNonNegIntOffset(frame.Start.Offset)
			if err != nil {
				return 1, 0, err
			}
			gStart = gCur + off
		}
		switch frame.End.Kind {
		case BoundUnboundedFollowing:
			gEnd = numGroups - 1
		case BoundCurrentRow:
			gEnd = gCur
		case BoundPreceding:
			off, err := evalNonNegIntOffset(frame.End.Offset)
			if err != nil {
				return 1, 0, err
			}
			gEnd = gCur - off
		case BoundFollowing:
			off, err := evalNonNegIntOffset(frame.End.Offset)
			if err != nil {
				return 1, 0, err
			}
			gEnd = gCur + off
		}
		if gStart < 0 {
			gStart = 0
		}
		if gEnd >= numGroups {
			gEnd = numGroups - 1
		}
		if gStart > gEnd || gStart >= numGroups || gEnd < 0 {
			return 1, 0, nil
		}
		return groupStarts[gStart], groupEnds[gEnd], nil

	default: // FrameRange
		hasOffsetBound := frame.Start.Kind == BoundPreceding || frame.Start.Kind == BoundFollowing ||
			frame.End.Kind == BoundPreceding || frame.End.Kind == BoundFollowing
		if !hasOffsetBound {
			var sIdx, eIdx int
			switch frame.Start.Kind {
			case BoundUnboundedPreceding:
				sIdx = 0
			case BoundCurrentRow:
				sIdx = peerStart[pos]
			}
			switch frame.End.Kind {
			case BoundUnboundedFollowing:
				eIdx = n - 1
			case BoundCurrentRow:
				eIdx = peerEnd[pos]
			}
			if sIdx > eIdx {
				return 1, 0, nil
			}
			return sIdx, eIdx, nil
		}

		// RANGE with numeric offset PRECEDING / FOLLOWING requires exactly 1 ORDER BY expression per SQLite.
		if len(orderBy) != 1 {
			return 1, 0, fmt.Errorf("%w: RANGE with offset PRECEDING/FOLLOWING requires one ORDER BY expression", ErrSyntax)
		}
		desc := orderBy[0].Desc
		curKey := orderKeys[pos][0]
		if curKey.IsNull() {
			var sIdx, eIdx int
			if frame.Start.Kind == BoundUnboundedPreceding {
				sIdx = 0
			} else {
				sIdx = peerStart[pos]
			}
			if frame.End.Kind == BoundUnboundedFollowing {
				eIdx = n - 1
			} else {
				eIdx = peerEnd[pos]
			}
			return sIdx, eIdx, nil
		}

		curVal := toNumericValue(curKey).Float64()
		sIdx := 0
		switch frame.Start.Kind {
		case BoundUnboundedPreceding:
			sIdx = 0
		case BoundCurrentRow:
			sIdx = peerStart[pos]
		case BoundPreceding:
			off, err := evalNonNegFloatOffset(frame.Start.Offset)
			if err != nil {
				return 1, 0, err
			}
			sIdx = n
			for q := 0; q < n; q++ {
				qk := orderKeys[q][0]
				if qk.IsNull() {
					continue
				}
				qf := toNumericValue(qk).Float64()
				if (!desc && qf >= curVal-off) || (desc && qf <= curVal+off) {
					sIdx = q
					break
				}
			}
		case BoundFollowing:
			off, err := evalNonNegFloatOffset(frame.Start.Offset)
			if err != nil {
				return 1, 0, err
			}
			sIdx = n
			for q := 0; q < n; q++ {
				qk := orderKeys[q][0]
				if qk.IsNull() {
					continue
				}
				qf := toNumericValue(qk).Float64()
				if (!desc && qf >= curVal+off) || (desc && qf <= curVal-off) {
					sIdx = q
					break
				}
			}
		}

		eIdx := n - 1
		switch frame.End.Kind {
		case BoundUnboundedFollowing:
			eIdx = n - 1
		case BoundCurrentRow:
			eIdx = peerEnd[pos]
		case BoundPreceding:
			off, err := evalNonNegFloatOffset(frame.End.Offset)
			if err != nil {
				return 1, 0, err
			}
			eIdx = -1
			for q := n - 1; q >= 0; q-- {
				qk := orderKeys[q][0]
				if qk.IsNull() {
					continue
				}
				qf := toNumericValue(qk).Float64()
				if (!desc && qf <= curVal-off) || (desc && qf >= curVal+off) {
					eIdx = q
					break
				}
			}
		case BoundFollowing:
			off, err := evalNonNegFloatOffset(frame.End.Offset)
			if err != nil {
				return 1, 0, err
			}
			eIdx = -1
			for q := n - 1; q >= 0; q-- {
				qk := orderKeys[q][0]
				if qk.IsNull() {
					continue
				}
				qf := toNumericValue(qk).Float64()
				if (!desc && qf <= curVal+off) || (desc && qf >= curVal-off) {
					eIdx = q
					break
				}
			}
		}

		if sIdx > eIdx || sIdx >= n || eIdx < 0 {
			return 1, 0, nil
		}
		return sIdx, eIdx, nil
	}
}
