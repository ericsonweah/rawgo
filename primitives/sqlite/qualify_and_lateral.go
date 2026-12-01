package sqlite

import (
	"context"
	"fmt"
	"strings"
)

// ============================================================================
// v0.17.0: Native SQL QUALIFY Post-Window Filtering & LATERAL Correlated Joins
// ============================================================================

func collectUnqualifiedIdentNames(e Expr, out map[string]bool) {
	if e == nil {
		return
	}
	switch n := e.(type) {
	case *IdentExpr:
		if n.Table == "" && n.Schema == "" {
			out[strings.ToLower(n.Name)] = true
		}
	case *UnaryExpr:
		collectUnqualifiedIdentNames(n.Expr, out)
	case *BinaryExpr:
		collectUnqualifiedIdentNames(n.Left, out)
		collectUnqualifiedIdentNames(n.Right, out)
	case *IsNullExpr:
		collectUnqualifiedIdentNames(n.Expr, out)
	case *BetweenExpr:
		collectUnqualifiedIdentNames(n.Expr, out)
		collectUnqualifiedIdentNames(n.Low, out)
		collectUnqualifiedIdentNames(n.High, out)
	case *InExpr:
		collectUnqualifiedIdentNames(n.Expr, out)
		for _, it := range n.List {
			collectUnqualifiedIdentNames(it, out)
		}
	case *RowValueExpr:
		for _, el := range n.Elems {
			collectUnqualifiedIdentNames(el, out)
		}
	case *LikeExpr:
		collectUnqualifiedIdentNames(n.Expr, out)
		collectUnqualifiedIdentNames(n.Pattern, out)
		collectUnqualifiedIdentNames(n.Escape, out)
	case *MatchExpr:
		collectUnqualifiedIdentNames(n.Expr, out)
		collectUnqualifiedIdentNames(n.Pattern, out)
	case *FuncCallExpr:
		for _, a := range n.Args {
			collectUnqualifiedIdentNames(a, out)
		}
		for _, wg := range n.WithinGroup {
			collectUnqualifiedIdentNames(wg.Expr, out)
		}
		collectUnqualifiedIdentNames(n.Filter, out)
	case *WindowExpr:
		if n.Func != nil {
			collectUnqualifiedIdentNames(n.Func, out)
		}
		collectUnqualifiedIdentNames(n.Filter, out)
		for _, pe := range n.Spec.PartitionBy {
			collectUnqualifiedIdentNames(pe, out)
		}
		for _, ob := range n.Spec.OrderBy {
			collectUnqualifiedIdentNames(ob.Expr, out)
		}
		if n.Spec.Frame != nil {
			collectUnqualifiedIdentNames(n.Spec.Frame.Start.Offset, out)
			collectUnqualifiedIdentNames(n.Spec.Frame.End.Offset, out)
		}
	case *CaseExpr:
		collectUnqualifiedIdentNames(n.Operand, out)
		for _, w := range n.Whens {
			collectUnqualifiedIdentNames(w.Cond, out)
			collectUnqualifiedIdentNames(w.Then, out)
		}
		collectUnqualifiedIdentNames(n.Else, out)
	case *CastExpr:
		collectUnqualifiedIdentNames(n.Expr, out)
	}
}

// applyQualifyPostWindowFilter evaluates stmt.Qualify after window functions have been computed
// over preWindowRows and BEFORE SELECT projection finalization, DISTINCT, ORDER BY, and LIMIT/OFFSET.
func (e *Engine) applyQualifyPostWindowFilter(
	ctx context.Context,
	qualify Expr,
	expItems []expandedItem,
	preWindowRows []windowInputRow,
	winValsPerRow []map[*WindowExpr]Value,
	bindings []tableBinding,
	params []NamedParam,
	cteScope map[string]*materializedCTE,
) ([]windowInputRow, []map[*WindowExpr]Value, error) {
	if qualify == nil || len(preWindowRows) == 0 {
		return preWindowRows, winValsPerRow, nil
	}

	referencedIdents := make(map[string]bool)
	collectUnqualifiedIdentNames(qualify, referencedIdents)

	// Identify which SELECT projection items define an alias/label referenced by QUALIFY
	// so unreferenced projection items are NOT evaluated on rows filtered out by QUALIFY.
	var neededAliasIdxs []int
	if len(referencedIdents) > 0 {
		for idx, ei := range expItems {
			aLow := strings.ToLower(ei.alias)
			lLow := strings.ToLower(ei.label)
			if (aLow != "" && referencedIdents[aLow]) || (lLow != "" && referencedIdents[lLow]) {
				neededAliasIdxs = append(neededAliasIdxs, idx)
			}
		}
	}

	keptRows := make([]windowInputRow, 0, len(preWindowRows))
	var keptWins []map[*WindowExpr]Value
	if len(winValsPerRow) > 0 {
		keptWins = make([]map[*WindowExpr]Value, 0, len(preWindowRows))
	}

	for i, wr := range preWindowRows {
		if ctx != nil {
			if err := ctx.Err(); err != nil {
				return nil, nil, err
			}
		}
		var wMap map[*WindowExpr]Value
		if i < len(winValsPerRow) {
			wMap = winValsPerRow[i]
		}
		ec := &evalContext{
			ctx:        ctx,
			engine:     e,
			params:     params,
			bindings:   bindings,
			row:        wr.repRow,
			groupRows:  wr.groupRows,
			cteScope:   cteScope,
			windowVals: wMap,
			grouping:   wr.grouping,
		}
		if len(neededAliasIdxs) > 0 {
			aliases := make(map[string]Value, len(neededAliasIdxs)*2)
			for _, colIdx := range neededAliasIdxs {
				ei := expItems[colIdx]
				var v Value
				if ei.isDirect {
					r := ec.row
					if r == nil && len(ec.groupRows) > 0 {
						r = ec.groupRows[0]
					}
					if r == nil || ei.bindIdx >= len(r.slices) || r.slices[ei.bindIdx].isNullRow {
						v = NullValue()
					} else {
						v = r.slices[ei.bindIdx].values[ei.colIdx]
					}
				} else {
					var err error
					v, err = evalExpr(ec, ei.expr)
					if err != nil {
						return nil, nil, err
					}
				}
				if ei.alias != "" {
					aliases[strings.ToLower(ei.alias)] = v
				}
				aliases[strings.ToLower(ei.label)] = v
			}
			ec.aliases = aliases
		}

		qv, err := evalExpr(ec, qualify)
		if err != nil {
			return nil, nil, err
		}
		if !isTruthyWhere(qv) {
			continue
		}
		keptRows = append(keptRows, wr)
		if keptWins != nil {
			keptWins = append(keptWins, wMap)
		}
	}

	return keptRows, keptWins, nil
}

func applySubqueryColumnAliases(rawCols []string, colAliases []string, aliasName string) ([]string, error) {
	if len(colAliases) == 0 {
		return rawCols, nil
	}
	if len(rawCols) > 0 && len(colAliases) != len(rawCols) {
		lbl := aliasName
		if lbl == "" {
			lbl = "subquery"
		}
		return nil, fmt.Errorf("%w: subquery %s has %d values for %d columns", ErrSyntax, lbl, len(rawCols), len(colAliases))
	}
	cp := make([]string, len(colAliases))
	copy(cp, colAliases)
	return cp, nil
}

func (e *Engine) inferLateralSubqueryColumns(
	ref TableRef,
	precedingBindings []tableBinding,
	cteScope map[string]*materializedCTE,
	explainCTECols map[string][]string,
) ([]string, error) {
	cteCols := make(map[string][]string)
	for k, v := range explainCTECols {
		cteCols[k] = v
	}
	for k, v := range cteScope {
		if _, exists := cteCols[k]; !exists && v != nil {
			cteCols[k] = v.columns
		}
	}
	cols := e.inferSelectColumnsReadOnly(ref.Subquery, cteCols, 0)
	// Expand any outer_tbl.* items that matched preceding outer bindings in LATERAL scope!
	if ref.Subquery != nil && len(precedingBindings) > 0 {
		hasOuterTableStar := false
		for _, it := range ref.Subquery.Items {
			if it.TableStar != "" {
				hasOuterTableStar = true
				break
			}
		}
		if hasOuterTableStar && len(cols) == 0 {
			for _, it := range ref.Subquery.Items {
				if it.TableStar != "" {
					for _, b := range precedingBindings {
						if (b.alias != "" && strings.EqualFold(b.alias, it.TableStar)) ||
							(b.alias == "" && strings.EqualFold(b.tableName, it.TableStar)) {
							cols = append(cols, b.colNames...)
						}
					}
				} else if it.Alias != "" {
					cols = append(cols, it.Alias)
				} else if id, ok := it.Expr.(*IdentExpr); ok {
					cols = append(cols, id.Name)
				} else if !it.Star {
					cols = append(cols, it.RawLabel)
				}
			}
		}
	}
	return applySubqueryColumnAliases(cols, ref.ColumnAliases, ref.Alias)
}

func (e *Engine) execLateralJoinPinnedStep(
	ctx context.Context,
	m *joinTableMeta,
	slot int,
	total int,
	bindings []tableBinding,
	boundMask []bool,
	workingRows []*evalRow,
	params []NamedParam,
	cteScope map[string]*materializedCTE,
) ([]*evalRow, error) {
	if len(workingRows) == 0 {
		return nil, nil
	}

	// Collect all preceding bound tables (guaranteed to be 0..slot-1 for LATERAL barriers)
	// so the LATERAL subquery can reference preceding FROM tables and enclosing outer scopes,
	// while never seeing itself or right-hand tables after slot.
	var prefixIndices []int
	var prefixBindings []tableBinding
	for bi := 0; bi < total; bi++ {
		if boundMask[bi] {
			prefixIndices = append(prefixIndices, bi)
			prefixBindings = append(prefixBindings, bindings[bi])
		}
	}

	evalRowEC := &evalContext{
		ctx:      ctx,
		engine:   e,
		params:   params,
		bindings: bindings,
		cteScope: cteScope,
	}

	bindingSynchronized := false
	var joined []*evalRow

	for _, lRow := range workingRows {
		if ctx != nil {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}

		prefixSlices := make([]rowSlice, len(prefixIndices))
		for k, bi := range prefixIndices {
			prefixSlices[k] = lRow.slices[bi]
		}
		outerEC := &evalContext{
			ctx:      ctx,
			engine:   e,
			params:   params,
			bindings: prefixBindings,
			row:      &evalRow{slices: prefixSlices},
			cteScope: cteScope,
		}
		subCtx := withOuterQueryScope(ctx, outerEC)
		qr, err := e.execSelectWithCTEs(subCtx, m.ref.Subquery, params, cteScope)
		if err != nil {
			return nil, err
		}

		if !bindingSynchronized {
			resolvedCols, err := applySubqueryColumnAliases(qr.Columns, m.ref.ColumnAliases, m.ref.Alias)
			if err != nil {
				return nil, err
			}
			if len(m.binding.colNames) != len(resolvedCols) {
				m.binding = tableBinding{
					tableName: m.ref.Alias,
					alias:     m.ref.Alias,
					colNames:  resolvedCols,
					colIndex:  makeColIndexMap(resolvedCols),
				}
				bindings[slot] = m.binding
			}
			bindingSynchronized = true
		}

		matchedAny := false
		for _, rVals := range qr.Rows {
			candSlices := make([]rowSlice, total)
			copy(candSlices, lRow.slices)
			candSlices[slot] = rowSlice{values: rVals}
			cand := &evalRow{slices: candSlices}
			if m.onExpr != nil {
				evalRowEC.row = cand
				onVal, err := evalExpr(evalRowEC, m.onExpr)
				if err != nil {
					return nil, err
				}
				if !isTruthyWhere(onVal) {
					continue
				}
			}
			matchedAny = true
			joined = append(joined, cand)
		}

		if !matchedAny && m.joinType == JoinLeft {
			nullRight := rowSlice{
				isNullRow: true,
				values:    make([]Value, len(m.binding.colNames)),
			}
			candSlices := make([]rowSlice, total)
			copy(candSlices, lRow.slices)
			candSlices[slot] = nullRight
			joined = append(joined, &evalRow{slices: candSlices})
		}
	}

	return joined, nil
}

// exprResolvesOnlyParamsOrOuterScope reports whether ex can be evaluated as a constant
// with respect to target table (ts, alias) using bound parameters and any enclosing outerQueryScope
// (enabling O(log N) B-Tree index seeks inside correlated LATERAL / EXISTS / scalar subqueries).
func exprResolvesOnlyParamsOrOuterScope(ctx context.Context, ts *tableSchema, alias string, ex Expr) bool {
	if ctx == nil || ctx.Value(outerQueryScopeKey{}) == nil || ex == nil {
		return false
	}
	okOnlyOuter := true
	var walk func(e Expr)
	walk = func(e Expr) {
		if e == nil || !okOnlyOuter {
			return
		}
		switch n := e.(type) {
		case *LiteralExpr, *PlaceholderExpr:
			return
		case *IdentExpr:
			// Reject if n could bind to the local table (ts, alias).
			if n.Table != "" {
				if strings.EqualFold(n.Table, ts.Name) || (alias != "" && strings.EqualFold(n.Table, alias)) {
					okOnlyOuter = false
					return
				}
			} else {
				cLow := strings.ToLower(n.Name)
				if _, isLocal := ts.ColIndex[cLow]; isLocal || (!ts.WithoutRowID && isRowIDPseudoCol(cLow)) {
					okOnlyOuter = false
					return
				}
			}
			_, _, okOut, err := resolveIdentFromOuterScope(ctx, n)
			if err != nil || !okOut {
				okOnlyOuter = false
			}
		case *UnaryExpr:
			walk(n.Expr)
		case *BinaryExpr:
			walk(n.Left)
			walk(n.Right)
		case *CastExpr:
			walk(n.Expr)
		case *FuncCallExpr:
			up := strings.ToUpper(n.Name)
			if up == "RANDOM" || up == "RANDOMBLOB" || isAggregateFuncName(up) {
				okOnlyOuter = false
				return
			}
			for _, a := range n.Args {
				walk(a)
			}
			if n.Filter != nil || len(n.WithinGroup) > 0 {
				okOnlyOuter = false
			}
		default:
			okOnlyOuter = false
		}
	}
	walk(ex)
	return okOnlyOuter
}
