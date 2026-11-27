package sqlite

import (
	"context"
	"fmt"
	"math"
	"strings"
)

// ============================================================================
// v0.7.0: Explicit Index Hints (INDEXED BY / NOT INDEXED), Cost-Based
// Multi-Table Join Reordering (DP <= 8 / Greedy > 8 + CROSS JOIN Pinning),
// and Indexed Nested-Loop Join Execution
// ============================================================================

type indexHintSpec struct {
	indexedBy  string
	notIndexed bool
}

func (h indexHintSpec) hasHint() bool {
	return h.notIndexed || h.indexedBy != ""
}

// validateNonTableIndexHint enforces SQLite's rule that INDEXED BY <idx> cannot match
// any index on a view, CTE, virtual table, or sqlite_schema pseudo-table.
// NOT INDEXED on views/CTEs/virtual tables is permitted and forces a non-indexed scan.
func validateNonTableIndexHint(hint indexHintSpec) error {
	if hint.indexedBy != "" {
		return fmt.Errorf("sqlite: cannot use index: %s (no such index: %s)", hint.indexedBy, hint.indexedBy)
	}
	return nil
}

// resolveExplicitIndexHint validates INDEXED BY <idx> against ts and effectiveWhere.
// Returns an error containing "cannot use index" / "no query solution" if the index
// does not exist on ts or is a partial index whose WHERE clause is not implied.
func resolveExplicitIndexHint(
	ts *tableSchema,
	alias string,
	effectiveWhere Expr,
	hint indexHintSpec,
) (*indexSchema, error) {
	if hint.notIndexed || hint.indexedBy == "" {
		return nil, nil
	}
	if ts == nil {
		return nil, fmt.Errorf("sqlite: cannot use index: %s (no such index: %s)", hint.indexedBy, hint.indexedBy)
	}
	var found *indexSchema
	for _, idx := range ts.Indexes {
		if strings.EqualFold(idx.Name, hint.indexedBy) {
			found = idx
			break
		}
	}
	if found == nil {
		return nil, fmt.Errorf("sqlite: cannot use index: %s (no such index: %s)", hint.indexedBy, hint.indexedBy)
	}
	if found.IsPartial && !queryImpliesPartialPredicate(ts, alias, effectiveWhere, found.Where) {
		return nil, fmt.Errorf("sqlite: no query solution: cannot use index %s", found.Name)
	}
	return found, nil
}

func matchForcedIndexBounds(
	ts *tableSchema,
	idx *indexSchema,
	preds tableIndexPredicates,
) (eqCount int, useRange bool, prefix []Value, rng *sqlColRangeBound) {
	hasColEq := func(ci int) bool { _, ok := preds.eqByCol[ci]; return ok }
	hasColRange := func(ci int) bool { return preds.rangeByCol[ci] != nil }
	hasExprEq := func(sig string) bool { _, ok := preds.eqByExpr[sig]; return ok }
	hasExprRange := func(sig string) bool { return preds.rangeByExpr[sig] != nil }

	for slot := range idx.ColIndices {
		if indexSlotMatchesEq(ts, idx, slot, hasColEq, hasExprEq) {
			eqCount++
		} else {
			break
		}
	}
	useRange = eqCount < len(idx.ColIndices) && indexSlotMatchesRange(ts, idx, eqCount, hasColRange, hasExprRange)
	if eqCount > 0 || useRange {
		prefix, rng = extractIndexPrefixAndRange(ts, idx, eqCount, useRange, preds)
	}
	return eqCount, useRange, prefix, rng
}

func matchForcedExplainIndexBounds(
	ts *tableSchema,
	idx *indexSchema,
	eqCols map[int]bool,
	rangeCols map[int]*explainRangeFlags,
	eqExprs map[string]bool,
	rangeExprs map[string]*explainRangeFlags,
) (eqCount int, rf *explainRangeFlags) {
	hasColEq := func(ci int) bool { return eqCols[ci] }
	hasColRange := func(ci int) bool { return rangeCols[ci] != nil }
	hasExprEq := func(sig string) bool { return eqExprs[sig] }
	hasExprRange := func(sig string) bool { return rangeExprs[sig] != nil }

	for slot := range idx.ColIndices {
		if indexSlotMatchesEq(ts, idx, slot, hasColEq, hasExprEq) {
			eqCount++
		} else {
			break
		}
	}
	useRange := eqCount < len(idx.ColIndices) && indexSlotMatchesRange(ts, idx, eqCount, hasColRange, hasExprRange)
	if useRange && eqCount < len(idx.ColIndices) {
		ci := idx.ColIndices[eqCount]
		if ci >= 0 {
			rf = rangeCols[ci]
		} else if eqCount < len(idx.ColExprs) && idx.ColExprs[eqCount] != nil {
			rf = rangeExprs[normalizeIndexExpr(ts, "", idx.ColExprs[eqCount])]
		}
	}
	return eqCount, rf
}

// scanSingleTableWithFilterHinted executes a single-table scan/seek on ts while honoring
// explicit INDEXED BY / NOT INDEXED hints across SELECT, UPDATE, and DELETE.
func (e *Engine) scanSingleTableWithFilterHinted(
	ctx context.Context,
	ts *tableSchema,
	alias string,
	where Expr,
	params []NamedParam,
	cteScope map[string]*materializedCTE,
	covSpec *coveringScanSpec,
	hint indexHintSpec,
) ([]rowSlice, error) {
	if ts.WithoutRowID {
		if !hint.hasHint() && covSpec != nil && len(covSpec.orderBy) > 0 {
			return e.scanWithoutRowIDTableWithFilterOrder(ctx, ts, alias, where, params, cteScope, covSpec)
		}
		return e.scanWithoutRowIDTableWithFilterHinted(ctx, ts, alias, where, params, cteScope, hint)
	}
	if !hint.hasHint() {
		return e.scanSingleTableWithFilterCovering(ctx, ts, alias, where, params, cteScope, covSpec)
	}

	preds := e.extractTableIndexPredicates(ctx, ts, alias, where, params)
	return e.execRowIDTableAccessWithPreds(ctx, ts, alias, where, preds, params, cteScope, covSpec, hint)
}

func (e *Engine) execRowIDTableAccessWithPreds(
	ctx context.Context,
	ts *tableSchema,
	alias string,
	filterWhere Expr,
	preds tableIndexPredicates,
	params []NamedParam,
	cteScope map[string]*materializedCTE,
	covSpec *coveringScanSpec,
	hint indexHintSpec,
) ([]rowSlice, error) {
	forcedIdx, err := resolveExplicitIndexHint(ts, alias, filterWhere, hint)
	if err != nil {
		return nil, err
	}

	bindings := singleTableBinding(ts, alias)
	ec := &evalContext{
		ctx:      ctx,
		engine:   e,
		params:   params,
		bindings: bindings,
		cteScope: cteScope,
	}
	matchesFilter := func(rs rowSlice) (bool, error) {
		if filterWhere == nil {
			return true, nil
		}
		ec.row = &evalRow{slices: []rowSlice{rs}}
		v, err := evalExpr(ec, filterWhere)
		if err != nil {
			return false, err
		}
		return isTruthyWhere(v), nil
	}

	// NOT INDEXED forces a full table B-Tree scan (SCAN <table>) and forbids any index or PK seek.
	if hint.notIndexed {
		var out []rowSlice
		err := e.pager.tableScan(ts.RootPage, func(rowid int64, payload []byte) (bool, error) {
			if ctx != nil {
				if err := ctx.Err(); err != nil {
					return false, err
				}
			}
			vals, err := decodeTableRow(ts, rowid, payload)
			if err != nil {
				return false, err
			}
			rs := rowSlice{rowid: rowid, hasRowID: true, values: vals}
			ok, err := matchesFilter(rs)
			if err != nil {
				return false, err
			}
			if ok {
				out = append(out, rs)
			}
			return true, nil
		})
		return out, err
	}

	if preds.impossible {
		return nil, nil
	}

	// INDEXED BY <idx_name>: must use forcedIdx (SEARCH if seek bounds match, else SCAN USING INDEX).
	if forcedIdx != nil {
		if exprHasRowValuePredicate(filterWhere) {
			if out, handled, err := e.tryExecRowIDCompositeTupleSeek(ctx, ts, alias, filterWhere, preds, params, covSpec, forcedIdx, matchesFilter); handled || err != nil {
				return out, err
			}
		}
		useCovering := isCoveringRowIDOrExprIndex(ts, forcedIdx, covSpec)
		eqCount, useRange, prefix, rng := matchForcedIndexBounds(ts, forcedIdx, preds)
		if eqCount > 0 && !useRange {
			var out []rowSlice
			err := e.pager.indexLookupEqual(forcedIdx.RootPage, prefix, forcedIdx.Desc, func(entryKeys []Value, rowid int64) (bool, error) {
				if ctx != nil {
					if err := ctx.Err(); err != nil {
						return false, err
					}
				}
				rs, exists, err := e.fetchRowSliceFromRowIDIndexEntry(ts, forcedIdx, entryKeys, rowid, useCovering)
				if err != nil || !exists {
					return true, err
				}
				ok, err := matchesFilter(rs)
				if err != nil {
					return false, err
				}
				if ok {
					out = append(out, rs)
				}
				return true, nil
			})
			return out, err
		}
		if eqCount > 0 || useRange {
			isDescNext := len(prefix) < len(forcedIdx.Desc) && forcedIdx.Desc[len(prefix)]
			hasStart, startV, startInc, hasEnd, endV, endInc, skipNull := sqlBoundToBTreeBound(rng, isDescNext)
			var out []rowSlice
			err := e.pager.indexBTreeRangeScan(
				forcedIdx.RootPage,
				prefix,
				hasStart, startV, startInc,
				hasEnd, endV, endInc,
				skipNull,
				forcedIdx.Desc,
				func(entryKeys []Value) (bool, error) {
					if ctx != nil {
						if err := ctx.Err(); err != nil {
							return false, err
						}
					}
					if len(entryKeys) == 0 {
						return true, nil
					}
					rowid := entryKeys[len(entryKeys)-1].Int64()
					rs, exists, err := e.fetchRowSliceFromRowIDIndexEntry(ts, forcedIdx, entryKeys, rowid, useCovering)
					if err != nil || !exists {
						return true, err
					}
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
			return out, err
		}

		// Full index scan (`SCAN <table> USING [COVERING] INDEX <forcedIdx>`)
		var out []rowSlice
		err := e.pager.indexBTreeScan(forcedIdx.RootPage, func(entryKeys []Value) (bool, error) {
			if ctx != nil {
				if err := ctx.Err(); err != nil {
					return false, err
				}
			}
			if len(entryKeys) == 0 {
				return true, nil
			}
			rowid := entryKeys[len(entryKeys)-1].Int64()
			rs, exists, err := e.fetchRowSliceFromRowIDIndexEntry(ts, forcedIdx, entryKeys, rowid, useCovering)
			if err != nil || !exists {
				return true, err
			}
			ok, err := matchesFilter(rs)
			if err != nil {
				return false, err
			}
			if ok {
				out = append(out, rs)
			}
			return true, nil
		})
		return out, err
	}

	// Unhinted standard cost-based rowid execution with pre-extracted preds.
	if preds.hasRowIDEq {
		targetID := preds.rowIDVal
		payload, exists, err := e.pager.tableGet(ts.RootPage, targetID)
		if err != nil || !exists {
			return nil, err
		}
		vals, err := decodeTableRow(ts, targetID, payload)
		if err != nil {
			return nil, err
		}
		rs := rowSlice{rowid: targetID, hasRowID: true, values: vals}
		ok, err := matchesFilter(rs)
		if err != nil || !ok {
			return nil, err
		}
		return []rowSlice{rs}, nil
	}

	if preds.hasRowIDIn {
		return e.execRowIDMultiGetByIDs(ctx, ts, preds.rowIDInVals, matchesFilter)
	}

	if exprHasRowValuePredicate(filterWhere) {
		if out, handled, err := e.tryExecRowIDCompositeTupleSeek(ctx, ts, alias, filterWhere, preds, params, covSpec, nil, matchesFilter); handled || err != nil {
			return out, err
		}
	}

	bestIdx, bestPrefix, bestRange := chooseBestRowIDIndex(ts, preds, alias, filterWhere, covSpec)
	if bestIdx != nil {
		useCovering := isCoveringRowIDOrExprIndex(ts, bestIdx, covSpec)
		if bestRange == nil && len(bestPrefix) > 0 {
			var out []rowSlice
			err := e.pager.indexLookupEqual(bestIdx.RootPage, bestPrefix, bestIdx.Desc, func(entryKeys []Value, rowid int64) (bool, error) {
				if ctx != nil {
					if err := ctx.Err(); err != nil {
						return false, err
					}
				}
				rs, exists, err := e.fetchRowSliceFromRowIDIndexEntry(ts, bestIdx, entryKeys, rowid, useCovering)
				if err != nil || !exists {
					return true, err
				}
				ok, err := matchesFilter(rs)
				if err != nil {
					return false, err
				}
				if ok {
					out = append(out, rs)
				}
				return true, nil
			})
			return out, err
		}
		isDescNext := len(bestPrefix) < len(bestIdx.Desc) && bestIdx.Desc[len(bestPrefix)]
		hasStart, startV, startInc, hasEnd, endV, endInc, skipNull := sqlBoundToBTreeBound(bestRange, isDescNext)
		var out []rowSlice
		err := e.pager.indexBTreeRangeScan(
			bestIdx.RootPage,
			bestPrefix,
			hasStart, startV, startInc,
			hasEnd, endV, endInc,
			skipNull,
			bestIdx.Desc,
			func(entryKeys []Value) (bool, error) {
				if ctx != nil {
					if err := ctx.Err(); err != nil {
						return false, err
					}
				}
				if len(entryKeys) == 0 {
					return true, nil
				}
				rowid := entryKeys[len(entryKeys)-1].Int64()
				rs, exists, err := e.fetchRowSliceFromRowIDIndexEntry(ts, bestIdx, entryKeys, rowid, useCovering)
				if err != nil || !exists {
					return true, err
				}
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
		return out, err
	}

	if inIdx, inPrefix, inVals := chooseBestRowIDIndexInPlan(ts, preds, alias, filterWhere, covSpec); inIdx != nil {
		useCovering := isCoveringRowIDOrExprIndex(ts, inIdx, covSpec)
		return e.execRowIDIndexMultiSeekIn(ctx, ts, inIdx, inPrefix, inVals, useCovering, matchesFilter)
	}

	if orderIdx, orderRev := chooseBestOrderByScanIndex(ts, alias, filterWhere, covSpec); orderIdx != nil {
		return e.execRowIDOrderByIndexScan(ctx, ts, orderIdx, orderRev, covSpec, matchesFilter)
	}

	if scanIdx := chooseBestCoveringScanIndex(ts, alias, filterWhere, covSpec); scanIdx != nil {
		var out []rowSlice
		err := e.pager.indexBTreeScan(scanIdx.RootPage, func(entryKeys []Value) (bool, error) {
			if ctx != nil {
				if err := ctx.Err(); err != nil {
					return false, err
				}
			}
			if len(entryKeys) == 0 {
				return true, nil
			}
			rowid := entryKeys[len(entryKeys)-1].Int64()
			rs, err := buildCoveringRowSlice(ts, scanIdx, entryKeys, rowid)
			if err != nil {
				return false, err
			}
			ok, err := matchesFilter(rs)
			if err != nil {
				return false, err
			}
			if ok {
				out = append(out, rs)
			}
			return true, nil
		})
		return out, err
	}

	var out []rowSlice
	err = e.pager.tableScan(ts.RootPage, func(rowid int64, payload []byte) (bool, error) {
		if ctx != nil {
			if err := ctx.Err(); err != nil {
				return false, err
			}
		}
		vals, err := decodeTableRow(ts, rowid, payload)
		if err != nil {
			return false, err
		}
		rs := rowSlice{rowid: rowid, hasRowID: true, values: vals}
		ok, err := matchesFilter(rs)
		if err != nil {
			return false, err
		}
		if ok {
			out = append(out, rs)
		}
		return true, nil
	})
	return out, err
}

func (e *Engine) fetchRowFromRowIDIndexEntry(
	ts *tableSchema,
	idx *indexSchema,
	entryKeys []Value,
	rowid int64,
	useCovering bool,
) ([]Value, bool, error) {
	if useCovering {
		vals, err := reconstructRowFromCoveringIndex(ts, idx, entryKeys, rowid)
		if err != nil {
			return nil, false, err
		}
		return vals, true, nil
	}
	payload, exists, err := e.pager.tableGet(ts.RootPage, rowid)
	if err != nil || !exists {
		return nil, false, err
	}
	vals, err := decodeTableRow(ts, rowid, payload)
	if err != nil {
		return nil, false, err
	}
	return vals, true, nil
}

func (e *Engine) scanWithoutRowIDTableWithFilterHinted(
	ctx context.Context,
	ts *tableSchema,
	alias string,
	where Expr,
	params []NamedParam,
	cteScope map[string]*materializedCTE,
	hint indexHintSpec,
) ([]rowSlice, error) {
	if !hint.hasHint() {
		return e.scanWithoutRowIDTableWithFilterCTE(ctx, ts, alias, where, params, cteScope)
	}
	preds := e.extractTableIndexPredicates(ctx, ts, alias, where, params)
	return e.execWithoutRowIDTableAccessWithPreds(ctx, ts, alias, where, preds, params, cteScope, hint)
}

func (e *Engine) execWithoutRowIDTableAccessWithPreds(
	ctx context.Context,
	ts *tableSchema,
	alias string,
	filterWhere Expr,
	preds tableIndexPredicates,
	params []NamedParam,
	cteScope map[string]*materializedCTE,
	hint indexHintSpec,
) ([]rowSlice, error) {
	forcedIdx, err := resolveExplicitIndexHint(ts, alias, filterWhere, hint)
	if err != nil {
		return nil, err
	}

	bindings := singleTableBinding(ts, alias)
	ec := &evalContext{
		ctx:      ctx,
		engine:   e,
		params:   params,
		bindings: bindings,
		cteScope: cteScope,
	}
	matchesFilter := func(rs rowSlice) (bool, error) {
		if filterWhere == nil {
			return true, nil
		}
		ec.row = &evalRow{slices: []rowSlice{rs}}
		v, err := evalExpr(ec, filterWhere)
		if err != nil {
			return false, err
		}
		return isTruthyWhere(v), nil
	}

	// NOT INDEXED forces a full clustered table scan (SCAN <table>).
	if hint.notIndexed {
		var out []rowSlice
		err := e.pager.clusteredScan(ts.RootPage, ts, func(_ []Value, vals []Value) (bool, error) {
			if ctx != nil {
				if err := ctx.Err(); err != nil {
					return false, err
				}
			}
			rs := rowSlice{hasRowID: false, values: vals}
			ok, err := matchesFilter(rs)
			if err != nil {
				return false, err
			}
			if ok {
				out = append(out, rs)
			}
			return true, nil
		})
		return out, err
	}

	if preds.impossible {
		return nil, nil
	}

	if forcedIdx != nil {
		if exprHasRowValuePredicate(filterWhere) {
			if out, handled, err := e.tryExecWithoutRowIDCompositeTupleSeek(ctx, ts, alias, filterWhere, preds, params, nil, forcedIdx, matchesFilter); handled || err != nil {
				return out, err
			}
		}
		eqCount, useRange, prefix, rng := matchForcedIndexBounds(ts, forcedIdx, preds)
		if eqCount > 0 || useRange {
			_, fullDesc, _ := withoutRowIDSecondaryLayout(ts, forcedIdx)
			isDescNext := len(prefix) < len(fullDesc) && fullDesc[len(prefix)]
			hasStart, startV, startInc, hasEnd, endV, endInc, skipNull := sqlBoundToBTreeBound(rng, isDescNext)
			var out []rowSlice
			err := e.pager.indexBTreeRangeScan(
				forcedIdx.RootPage,
				prefix,
				hasStart, startV, startInc,
				hasEnd, endV, endInc,
				skipNull,
				fullDesc,
				func(idxRec []Value) (bool, error) {
					if ctx != nil {
						if err := ctx.Err(); err != nil {
							return false, err
						}
					}
					pkVals := extractPKFromWithoutRowIDSecondaryRecord(ts, forcedIdx, idxRec)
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
					}
					return true, nil
				},
			)
			return out, err
		}

		// Full secondary index scan (`SCAN <table> USING INDEX <forcedIdx>`)
		var out []rowSlice
		err := e.pager.indexBTreeScan(forcedIdx.RootPage, func(idxRec []Value) (bool, error) {
			if ctx != nil {
				if err := ctx.Err(); err != nil {
					return false, err
				}
			}
			pkVals := extractPKFromWithoutRowIDSecondaryRecord(ts, forcedIdx, idxRec)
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
			}
			return true, nil
		})
		return out, err
	}

	// Unhinted WITHOUT ROWID execution with pre-extracted preds.
	var pkPrefix []Value
	for _, pkCol := range ts.PKColIndices {
		if v, ok := preds.eqByCol[pkCol]; ok {
			pkPrefix = append(pkPrefix, v)
		} else {
			break
		}
	}
	if len(pkPrefix) == len(ts.PKColIndices) && len(ts.PKColIndices) > 0 {
		vals, exists, err := e.pager.clusteredGet(ts.RootPage, ts, pkPrefix)
		if err != nil || !exists {
			return nil, err
		}
		rs := rowSlice{hasRowID: false, values: vals}
		ok, err := matchesFilter(rs)
		if err != nil || !ok {
			return nil, err
		}
		return []rowSlice{rs}, nil
	}

	var pkRange *sqlColRangeBound
	if len(pkPrefix) < len(ts.PKColIndices) {
		pkRange = preds.rangeByCol[ts.PKColIndices[len(pkPrefix)]]
	}
	usePK, bestIdx, bestIdxPrefix, bestIdxRange := chooseBestWithoutRowIDPlan(ts, pkPrefix, pkRange, preds, alias, filterWhere)
	if usePK {
		isDescNext := len(pkPrefix) < len(ts.PKDesc) && ts.PKDesc[len(pkPrefix)]
		hasStart, startV, startInc, hasEnd, endV, endInc, skipNull := sqlBoundToBTreeBound(pkRange, isDescNext)
		var out []rowSlice
		err := e.pager.indexBTreeRangeScan(
			ts.RootPage,
			pkPrefix,
			hasStart, startV, startInc,
			hasEnd, endV, endInc,
			skipNull,
			ts.PKDesc,
			func(clustered []Value) (bool, error) {
				if ctx != nil {
					if err := ctx.Err(); err != nil {
						return false, err
					}
				}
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
		return out, err
	}

	if bestIdx != nil {
		_, fullDesc, _ := withoutRowIDSecondaryLayout(ts, bestIdx)
		isDescNext := len(bestIdxPrefix) < len(fullDesc) && fullDesc[len(bestIdxPrefix)]
		hasStart, startV, startInc, hasEnd, endV, endInc, skipNull := sqlBoundToBTreeBound(bestIdxRange, isDescNext)
		var out []rowSlice
		err := e.pager.indexBTreeRangeScan(
			bestIdx.RootPage,
			bestIdxPrefix,
			hasStart, startV, startInc,
			hasEnd, endV, endInc,
			skipNull,
			fullDesc,
			func(idxRec []Value) (bool, error) {
				if ctx != nil {
					if err := ctx.Err(); err != nil {
						return false, err
					}
				}
				pkVals := extractPKFromWithoutRowIDSecondaryRecord(ts, bestIdx, idxRec)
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
				}
				return true, nil
			},
		)
		return out, err
	}

	if usePKIn, pkInVals, inIdx, inPrefix, inVals := chooseBestWithoutRowIDInPlan(ts, pkPrefix, preds, alias, filterWhere); usePKIn || inIdx != nil {
		if usePKIn {
			return e.execWithoutRowIDPKMultiSeekIn(ctx, ts, pkPrefix, pkInVals, matchesFilter)
		}
		return e.execWithoutRowIDIndexMultiSeekIn(ctx, ts, inIdx, inPrefix, inVals, matchesFilter)
	}

	var out []rowSlice
	err = e.pager.clusteredScan(ts.RootPage, ts, func(_ []Value, vals []Value) (bool, error) {
		if ctx != nil {
			if err := ctx.Err(); err != nil {
				return false, err
			}
		}
		rs := rowSlice{hasRowID: false, values: vals}
		ok, err := matchesFilter(rs)
		if err != nil {
			return false, err
		}
		if ok {
			out = append(out, rs)
		}
		return true, nil
	})
	return out, err
}

// ============================================================================
// Hint-Aware & Bound-Join-Aware EXPLAIN QUERY PLAN Helpers
// ============================================================================

func (e *Engine) explainRowIDTableWithHint(
	ctx context.Context,
	b *explainPlanBuilder,
	parentID int64,
	ts *tableSchema,
	alias string,
	where Expr,
	hasRowIDEq bool,
	eqCols map[int]bool,
	rangeCols map[int]*explainRangeFlags,
	eqExprs map[string]bool,
	rangeExprs map[string]*explainRangeFlags,
	concretePreds *tableIndexPredicates,
	orderBy []OrderByItem,
	canCoverOrder bool,
	covSpec *coveringScanSpec,
	hint indexHintSpec,
) (bool, error) {
	tblLabel := formatExplainTableLabel(ts.Name, alias)
	forcedIdx, err := resolveExplicitIndexHint(ts, alias, where, hint)
	if err != nil {
		return false, err
	}

	if hint.notIndexed {
		b.add(parentID, fmt.Sprintf("SCAN %s", tblLabel))
		if canCoverOrder && len(orderBy) == 1 && !orderBy[0].Desc && orderBy[0].NullsFirst == nil {
			if id, ok := orderBy[0].Expr.(*IdentExpr); ok {
				cLow := strings.ToLower(id.Name)
				if isRowIDPseudoCol(cLow) || (ts.RowIDColIdx >= 0 && strings.EqualFold(ts.Columns[ts.RowIDColIdx].Name, id.Name)) {
					return true, nil
				}
			}
		}
		return false, nil
	}

	if forcedIdx != nil {
		if exprHasRowValuePredicate(where) {
			if covered, handled := e.tryExplainRowIDCompositeTupleSeek(ctx, b, parentID, ts, alias, where, orderBy, canCoverOrder, nil, covSpec, forcedIdx); handled {
				return covered, nil
			}
		}
		eqCount, rf := matchForcedExplainIndexBounds(ts, forcedIdx, eqCols, rangeCols, eqExprs, rangeExprs)
		useCovering := isCoveringRowIDIndex(ts, forcedIdx, covSpec)
		if eqCount > 0 || rf != nil {
			var conds []string
			for i := 0; i < eqCount; i++ {
				conds = append(conds, formatExplainIndexSlotName(ts, forcedIdx, i)+"=?")
			}
			if rf != nil && eqCount < len(forcedIdx.ColIndices) {
				conds = append(conds, rf.formatConds(formatExplainIndexSlotName(ts, forcedIdx, eqCount))...)
			}
			if useCovering {
				b.add(parentID, fmt.Sprintf("SEARCH %s USING COVERING INDEX %s (%s)", tblLabel, forcedIdx.Name, strings.Join(conds, " AND ")))
			} else {
				b.add(parentID, fmt.Sprintf("SEARCH %s USING INDEX %s (%s)", tblLabel, forcedIdx.Name, strings.Join(conds, " AND ")))
			}
			return canCoverOrder && isOrderByCoveredByIndexSchema(ts, alias, orderBy, forcedIdx, eqCount), nil
		}
		if useCovering {
			b.add(parentID, fmt.Sprintf("SCAN %s USING COVERING INDEX %s", tblLabel, forcedIdx.Name))
		} else {
			b.add(parentID, fmt.Sprintf("SCAN %s USING INDEX %s", tblLabel, forcedIdx.Name))
		}
		return canCoverOrder && isOrderByCoveredByIndexSchema(ts, alias, orderBy, forcedIdx, 0), nil
	}

	if hasRowIDEq {
		b.add(parentID, fmt.Sprintf("SEARCH %s USING INTEGER PRIMARY KEY (rowid=?)", tblLabel))
		return canCoverOrder, nil
	}

	if exprHasRowValuePredicate(where) {
		if covered, handled := e.tryExplainRowIDCompositeTupleSeek(ctx, b, parentID, ts, alias, where, orderBy, canCoverOrder, nil, covSpec, nil); handled {
			return covered, nil
		}
	}

	bestIdx, bestEqCount, bestRange := chooseBestExplainRowIDIndexWithStat4(ts, eqCols, rangeCols, eqExprs, rangeExprs, alias, where, covSpec, concretePreds)
	if bestIdx != nil {
		var conds []string
		for i := 0; i < bestEqCount; i++ {
			conds = append(conds, formatExplainIndexSlotName(ts, bestIdx, i)+"=?")
		}
		if bestRange != nil && bestEqCount < len(bestIdx.ColIndices) {
			conds = append(conds, bestRange.formatConds(formatExplainIndexSlotName(ts, bestIdx, bestEqCount))...)
		}
		if isCoveringRowIDIndex(ts, bestIdx, covSpec) {
			b.add(parentID, fmt.Sprintf("SEARCH %s USING COVERING INDEX %s (%s)", tblLabel, bestIdx.Name, strings.Join(conds, " AND ")))
		} else {
			b.add(parentID, fmt.Sprintf("SEARCH %s USING INDEX %s (%s)", tblLabel, bestIdx.Name, strings.Join(conds, " AND ")))
		}
		return canCoverOrder && isOrderByCoveredByIndexSchema(ts, alias, orderBy, bestIdx, bestEqCount), nil
	}

	if hasRowIDIn, inIdx, inEqLen := e.chooseExplainRowIDInPlan(ctx, ts, alias, where, nil, eqCols, eqExprs, covSpec); hasRowIDIn || inIdx != nil {
		if hasRowIDIn {
			b.add(parentID, fmt.Sprintf("SEARCH %s USING INTEGER PRIMARY KEY (rowid=?)", tblLabel))
			return false, nil
		}
		var conds []string
		for i := 0; i <= inEqLen; i++ {
			conds = append(conds, formatExplainIndexSlotName(ts, inIdx, i)+"=?")
		}
		if isCoveringRowIDIndex(ts, inIdx, covSpec) {
			b.add(parentID, fmt.Sprintf("SEARCH %s USING COVERING INDEX %s (%s)", tblLabel, inIdx.Name, strings.Join(conds, " AND ")))
		} else {
			b.add(parentID, fmt.Sprintf("SEARCH %s USING INDEX %s (%s)", tblLabel, inIdx.Name, strings.Join(conds, " AND ")))
		}
		return false, nil
	}

	if orderIdx, _ := chooseBestOrderByScanIndex(ts, alias, where, covSpec); orderIdx != nil {
		if isCoveringRowIDIndex(ts, orderIdx, covSpec) {
			b.add(parentID, fmt.Sprintf("SCAN %s USING COVERING INDEX %s", tblLabel, orderIdx.Name))
		} else {
			b.add(parentID, fmt.Sprintf("SCAN %s USING INDEX %s", tblLabel, orderIdx.Name))
		}
		return canCoverOrder, nil
	}

	if scanIdx := chooseBestCoveringScanIndex(ts, alias, where, covSpec); scanIdx != nil {
		b.add(parentID, fmt.Sprintf("SCAN %s USING COVERING INDEX %s", tblLabel, scanIdx.Name))
		return canCoverOrder && isOrderByCoveredByIndexSchema(ts, alias, orderBy, scanIdx, 0), nil
	}

	b.add(parentID, fmt.Sprintf("SCAN %s", tblLabel))
	if canCoverOrder && len(orderBy) == 1 && !orderBy[0].Desc && orderBy[0].NullsFirst == nil {
		if id, ok := orderBy[0].Expr.(*IdentExpr); ok {
			cLow := strings.ToLower(id.Name)
			if isRowIDPseudoCol(cLow) || (ts.RowIDColIdx >= 0 && strings.EqualFold(ts.Columns[ts.RowIDColIdx].Name, id.Name)) {
				return true, nil
			}
		}
	}
	return false, nil
}

func (e *Engine) explainWithoutRowIDTableWithHint(
	ctx context.Context,
	b *explainPlanBuilder,
	parentID int64,
	ts *tableSchema,
	alias string,
	where Expr,
	eqCols map[int]bool,
	rangeCols map[int]*explainRangeFlags,
	eqExprs map[string]bool,
	rangeExprs map[string]*explainRangeFlags,
	concretePreds *tableIndexPredicates,
	orderBy []OrderByItem,
	canCoverOrder bool,
	hint indexHintSpec,
) (bool, error) {
	tblLabel := formatExplainTableLabel(ts.Name, alias)
	forcedIdx, err := resolveExplicitIndexHint(ts, alias, where, hint)
	if err != nil {
		return false, err
	}

	if hint.notIndexed {
		b.add(parentID, fmt.Sprintf("SCAN %s", tblLabel))
		return canCoverOrder && isOrderByCoveredByIndex(ts, alias, orderBy, ts.PKColIndices, ts.PKDesc, 0), nil
	}

	if forcedIdx != nil {
		if exprHasRowValuePredicate(where) {
			if covered, handled := e.tryExplainWithoutRowIDCompositeTupleSeek(ctx, b, parentID, ts, alias, where, orderBy, canCoverOrder, nil, forcedIdx); handled {
				return covered, nil
			}
		}
		eqCount, rf := matchForcedExplainIndexBounds(ts, forcedIdx, eqCols, rangeCols, eqExprs, rangeExprs)
		if eqCount > 0 || rf != nil {
			var conds []string
			for i := 0; i < eqCount; i++ {
				conds = append(conds, formatExplainIndexSlotName(ts, forcedIdx, i)+"=?")
			}
			if rf != nil && eqCount < len(forcedIdx.ColIndices) {
				conds = append(conds, rf.formatConds(formatExplainIndexSlotName(ts, forcedIdx, eqCount))...)
			}
			b.add(parentID, fmt.Sprintf("SEARCH %s USING INDEX %s (%s)", tblLabel, forcedIdx.Name, strings.Join(conds, " AND ")))
			return canCoverOrder && isOrderByCoveredByIndexSchema(ts, alias, orderBy, forcedIdx, eqCount), nil
		}
		b.add(parentID, fmt.Sprintf("SCAN %s USING INDEX %s", tblLabel, forcedIdx.Name))
		return canCoverOrder && isOrderByCoveredByIndexSchema(ts, alias, orderBy, forcedIdx, 0), nil
	}

	if exprHasRowValuePredicate(where) {
		if covered, handled := e.tryExplainWithoutRowIDCompositeTupleSeek(ctx, b, parentID, ts, alias, where, orderBy, canCoverOrder, nil, nil); handled {
			return covered, nil
		}
	}

	pkEqCount := 0
	for _, pkCol := range ts.PKColIndices {
		if eqCols[pkCol] {
			pkEqCount++
		} else {
			break
		}
	}
	var pkRange *explainRangeFlags
	if pkEqCount < len(ts.PKColIndices) {
		pkRange = rangeCols[ts.PKColIndices[pkEqCount]]
	}

	usePK, bestIdx, bestIdxEqCount, bestIdxRange := chooseBestExplainWithoutRowIDPlanWithStat4(ts, pkEqCount, pkRange, eqCols, rangeCols, eqExprs, rangeExprs, alias, where, concretePreds)
	if usePK {
		var conds []string
		for i := 0; i < pkEqCount; i++ {
			conds = append(conds, ts.Columns[ts.PKColIndices[i]].Name+"=?")
		}
		if pkRange != nil && pkEqCount < len(ts.PKColIndices) {
			conds = append(conds, pkRange.formatConds(ts.Columns[ts.PKColIndices[pkEqCount]].Name)...)
		}
		b.add(parentID, fmt.Sprintf("SEARCH %s USING PRIMARY KEY (%s)", tblLabel, strings.Join(conds, " AND ")))
		if pkEqCount == len(ts.PKColIndices) {
			return canCoverOrder, nil
		}
		return canCoverOrder && isOrderByCoveredByIndex(ts, alias, orderBy, ts.PKColIndices, ts.PKDesc, pkEqCount), nil
	}

	if bestIdx != nil {
		var conds []string
		for i := 0; i < bestIdxEqCount; i++ {
			conds = append(conds, formatExplainIndexSlotName(ts, bestIdx, i)+"=?")
		}
		if bestIdxRange != nil && bestIdxEqCount < len(bestIdx.ColIndices) {
			conds = append(conds, bestIdxRange.formatConds(formatExplainIndexSlotName(ts, bestIdx, bestIdxEqCount))...)
		}
		b.add(parentID, fmt.Sprintf("SEARCH %s USING INDEX %s (%s)", tblLabel, bestIdx.Name, strings.Join(conds, " AND ")))
		return canCoverOrder && isOrderByCoveredByIndexSchema(ts, alias, orderBy, bestIdx, bestIdxEqCount), nil
	}

	if usePKIn, inIdx, inEqLen := e.chooseExplainWithoutRowIDInPlan(ctx, ts, alias, where, nil, pkEqCount, eqCols, eqExprs); usePKIn || inIdx != nil {
		if usePKIn {
			var conds []string
			for i := 0; i <= pkEqCount && i < len(ts.PKColIndices); i++ {
				conds = append(conds, ts.Columns[ts.PKColIndices[i]].Name+"=?")
			}
			b.add(parentID, fmt.Sprintf("SEARCH %s USING PRIMARY KEY (%s)", tblLabel, strings.Join(conds, " AND ")))
			return false, nil
		}
		var conds []string
		for i := 0; i <= inEqLen; i++ {
			conds = append(conds, formatExplainIndexSlotName(ts, inIdx, i)+"=?")
		}
		b.add(parentID, fmt.Sprintf("SEARCH %s USING INDEX %s (%s)", tblLabel, inIdx.Name, strings.Join(conds, " AND ")))
		return false, nil
	}

	if canCoverOrder && len(orderBy) > 0 {
		if orderIdx, _ := chooseBestOrderByScanIndex(ts, alias, where, &coveringScanSpec{orderBy: orderBy}); orderIdx != nil {
			b.add(parentID, fmt.Sprintf("SCAN %s USING INDEX %s", tblLabel, orderIdx.Name))
			return true, nil
		}
	}

	b.add(parentID, fmt.Sprintf("SCAN %s", tblLabel))
	return canCoverOrder && isOrderByCoveredByIndex(ts, alias, orderBy, ts.PKColIndices, ts.PKDesc, 0), nil
}

// ============================================================================
// B-Tree Cardinality Estimator (Fallback When sqlite_stat1 Is Absent)
// ============================================================================

// estimateBTreeRowCount performs an O(height) leftmost-path inspection (<= 8 page reads,
// zero full-table scans) to estimate table cardinality when ANALYZE has not been run.
func estimateBTreeRowCount(p *pager, rootPg uint32) int64 {
	if p == nil || rootPg <= 1 {
		return 100
	}
	cur := rootPg
	fanout := int64(1)
	for depth := 0; depth < 8 && cur != 0; depth++ {
		pg, err := p.parseBTreePage(cur, false)
		if err != nil {
			return 100
		}
		switch pg.pageType {
		case PageTypeLeafTable:
			cnt := int64(len(pg.tableLeaf))
			if depth == 0 {
				return cnt
			}
			if cnt == 0 {
				cnt = 1
			}
			return fanout * cnt
		case PageTypeLeafIndex:
			cnt := int64(len(pg.indexLeaf))
			if depth == 0 {
				return cnt
			}
			if cnt == 0 {
				cnt = 1
			}
			return fanout * cnt
		case PageTypeInteriorTable:
			children := int64(len(pg.tableInterior)) + 1
			fanout *= children
			if len(pg.tableInterior) > 0 {
				cur = pg.tableInterior[0].leftChild
			} else {
				cur = pg.rightChild
			}
		case PageTypeInteriorIndex:
			children := int64(len(pg.indexInterior)) + 1
			fanout *= children
			if len(pg.indexInterior) > 0 {
				cur = pg.indexInterior[0].leftChild
			} else {
				cur = pg.rightChild
			}
		default:
			return 100
		}
	}
	return fanout
}

// ============================================================================
// Multi-Table Join Metadata, Segmentation & Cost-Based Join Order Optimizer
// ============================================================================

type joinRelationKind uint8

const (
	jtRegularTable joinRelationKind = iota + 1
	jtSchemaTable
	jtDbPageTable
	jtSubquery
	jtView
	jtCTE
	jtVTab
	jtTableFunc
	jtLateralSubquery
)

type joinTableMeta struct {
	origIdx     int
	ref         TableRef
	joinType    JoinType
	pinnedOrder bool
	onExpr      Expr
	hint        indexHintSpec

	kind    joinRelationKind
	relEng  *Engine
	schName string
	ts      *tableSchema
	vs      *viewSchema
	vt      *vtabSchema
	cte     *materializedCTE
	covSpec *coveringScanSpec

	binding   tableBinding
	cached    []rowSlice // populated lazily for uncorrelated subqueries/views/CTEs
	hasCached bool
}

type joinSegmentKind uint8

const (
	segInnerGroup joinSegmentKind = iota + 1 // reorderable inner-join group (len >= 1)
	segPinnedStep                            // single table step (LEFT JOIN, CROSS JOIN, or TVF)
)

type joinSegmentPlan struct {
	kind      joinSegmentKind
	origSlots []int // lexical slots in this segment
	physOrder []int // chosen execution order of lexical slots
}

// inferSelectColumnsReadOnly derives output column names for subqueries/views/CTEs
// during EXPLAIN QUERY PLAN without executing or mutating any database state.
func (e *Engine) inferSelectColumnsReadOnly(sel *SelectStmt, cteCols map[string][]string, depth int) []string {
	if sel == nil || depth > 8 {
		return nil
	}
	localCTEs := make(map[string][]string, len(cteCols))
	for k, v := range cteCols {
		localCTEs[k] = v
	}
	if sel.With != nil {
		for _, cte := range sel.With.CTEs {
			low := strings.ToLower(cte.Name)
			if len(cte.Columns) > 0 {
				localCTEs[low] = cte.Columns
			} else {
				localCTEs[low] = e.inferSelectColumnsReadOnly(cte.Select, localCTEs, depth+1)
			}
		}
	}
	if len(sel.ValuesRows) > 0 {
		cols := make([]string, len(sel.ValuesRows[0]))
		for i := range cols {
			cols[i] = fmt.Sprintf("column%d", i+1)
		}
		return cols
	}
	var refCols func(ref TableRef) (sch, tbl, alias string, cols []string)
	refCols = func(ref TableRef) (sch, tbl, alias string, cols []string) {
		alias = ref.Alias
		if ref.HasPivotOrUnpivot() {
			_, _, _, srcCols := refCols(*ref.Source)
			return "", alias, alias, inferPivotOrUnpivotColumns(ref, srcCols)
		}
		if ref.Subquery != nil {
			return "", alias, alias, e.inferSelectColumnsReadOnly(ref.Subquery, localCTEs, depth+1)
		}
		if ref.IsTableFunc {
			b := e.supportedTableFuncBinding(ref, nil)
			return "", b.tableName, alias, b.colNames
		}
		if ref.Schema == "" {
			if cCols, ok := localCTEs[strings.ToLower(ref.Name)]; ok {
				return "", ref.Name, alias, cCols
			}
		}
		relEng, sName, err := e.resolveRelationEngine(ref.Schema, ref.Name)
		if err != nil {
			return "", ref.Name, alias, nil
		}
		low := strings.ToLower(ref.Name)
		if low == "sqlite_schema" || low == "sqlite_master" || low == "sqlite_temp_schema" || low == "sqlite_temp_master" {
			ts := sqliteSchemaVirtualTable()
			out := make([]string, len(ts.Columns))
			for i, c := range ts.Columns {
				out[i] = c.Name
			}
			return sName, ref.Name, alias, out
		}
		if isSQLiteDbPageTable(low) {
			return sName, ref.Name, alias, []string{"pgno", "data"}
		}
		if vt := relEng.catalog.vtabs[low]; vt != nil {
			return sName, vt.Name, alias, vt.ColNames
		}
		if vs := relEng.catalog.views[low]; vs != nil {
			if len(vs.Columns) > 0 {
				return sName, vs.Name, alias, vs.Columns
			}
			return sName, vs.Name, alias, relEng.inferSelectColumnsReadOnly(vs.Select, nil, depth+1)
		}
		if ts := relEng.catalog.getTable(ref.Name); ts != nil {
			out := make([]string, len(ts.Columns))
			for i, c := range ts.Columns {
				out[i] = c.Name
			}
			return sName, ts.Name, alias, out
		}
		return sName, ref.Name, alias, nil
	}

	type srcCols struct {
		sch, tbl, alias string
		cols            []string
	}
	var srcs []srcCols
	if sel.From != nil {
		s, t, a, c := refCols(*sel.From)
		srcs = append(srcs, srcCols{s, t, a, c})
		for _, jc := range sel.Joins {
			s, t, a, c := refCols(jc.Right)
			srcs = append(srcs, srcCols{s, t, a, c})
		}
	}

	var out []string
	for _, it := range sel.Items {
		if it.Star {
			for _, sc := range srcs {
				out = append(out, sc.cols...)
			}
		} else if it.TableStar != "" {
			for _, sc := range srcs {
				matchAlias := it.SchemaStar == "" && sc.alias != "" && strings.EqualFold(sc.alias, it.TableStar)
				matchTbl := (sc.alias == "" || it.SchemaStar != "") && strings.EqualFold(sc.tbl, it.TableStar)
				if matchAlias || matchTbl {
					out = append(out, sc.cols...)
				}
			}
		} else if it.Alias != "" {
			out = append(out, it.Alias)
		} else if id, ok := it.Expr.(*IdentExpr); ok {
			out = append(out, id.Name)
		} else {
			out = append(out, it.RawLabel)
		}
	}
	return out
}

func makeColIndexMap(cols []string) map[string]int {
	m := make(map[string]int, len(cols))
	for i, c := range cols {
		low := strings.ToLower(c)
		if _, exists := m[low]; !exists {
			m[low] = i
		}
	}
	return m
}

func (e *Engine) buildJoinTableMetas(
	ctx context.Context,
	stmt *SelectStmt,
	params []NamedParam,
	cteScope map[string]*materializedCTE,
	explainCTECols map[string][]string,
	forExplain bool,
) ([]*joinTableMeta, []tableBinding, error) {
	total := 1 + len(stmt.Joins)
	metas := make([]*joinTableMeta, total)
	bindings := make([]tableBinding, total)

	orderFixed := stmt.JoinOrderFixed || e.JoinOrderFixed()
	resolveOne := func(origIdx int, ref TableRef, jt JoinType, pinned bool, onExpr Expr) (*joinTableMeta, error) {
		hint := indexHintSpec{indexedBy: ref.IndexedBy, notIndexed: ref.NotIndexed}
		m := &joinTableMeta{
			origIdx:     origIdx,
			ref:         ref,
			joinType:    jt,
			pinnedOrder: pinned || jt == JoinCross || jt == JoinAsof || jt == JoinLeftAsof || (origIdx > 0 && orderFixed),
			onExpr:      onExpr,
			hint:        hint,
		}

		if ref.HasPivotOrUnpivot() {
			if err := validateNonTableIndexHint(hint); err != nil {
				return nil, err
			}
			m.kind = jtSubquery
			m.relEng = e
			if forExplain {
				cols := e.inferPivotOrUnpivotRefColumnsReadOnly(ref, explainCTECols)
				m.binding = tableBinding{
					tableName: ref.Alias,
					alias:     ref.Alias,
					colNames:  cols,
					colIndex:  makeColIndexMap(cols),
				}
				return m, nil
			}
			bind, slices, err := e.evalPivotOrUnpivotTableRef(ctx, ref, nil, params, cteScope)
			if err != nil {
				return nil, err
			}
			m.binding = bind
			m.cached = slices
			m.hasCached = true
			return m, nil
		}

		if ref.Subquery != nil {
			if err := validateNonTableIndexHint(hint); err != nil {
				return nil, err
			}
			m.relEng = e
			if ref.Lateral {
				m.kind = jtLateralSubquery
				m.pinnedOrder = true
				cols, err := e.inferLateralSubqueryColumns(ref, bindings[:origIdx], cteScope, explainCTECols)
				if err != nil {
					return nil, err
				}
				m.binding = tableBinding{
					tableName: ref.Alias,
					alias:     ref.Alias,
					colNames:  cols,
					colIndex:  makeColIndexMap(cols),
				}
				return m, nil
			}
			m.kind = jtSubquery
			if forExplain {
				cols, err := applySubqueryColumnAliases(e.inferSelectColumnsReadOnly(ref.Subquery, explainCTECols, 0), ref.ColumnAliases, ref.Alias)
				if err != nil {
					return nil, err
				}
				m.binding = tableBinding{
					tableName: ref.Alias,
					alias:     ref.Alias,
					colNames:  cols,
					colIndex:  makeColIndexMap(cols),
				}
				return m, nil
			}
			qr, err := e.execSelectWithCTEs(ctx, ref.Subquery, params, cteScope)
			if err != nil {
				return nil, err
			}
			outCols, err := applySubqueryColumnAliases(qr.Columns, ref.ColumnAliases, ref.Alias)
			if err != nil {
				return nil, err
			}
			m.binding = tableBinding{
				tableName: ref.Alias,
				alias:     ref.Alias,
				colNames:  outCols,
				colIndex:  makeColIndexMap(outCols),
			}
			slices := make([]rowSlice, len(qr.Rows))
			for i, r := range qr.Rows {
				slices[i] = rowSlice{values: r}
			}
			m.cached = slices
			m.hasCached = true
			return m, nil
		}

		if ref.IsTableFunc {
			if err := validateNonTableIndexHint(hint); err != nil {
				return nil, err
			}
			if !isSupportedTableFuncName(ref.Name) {
				return nil, fmt.Errorf("%w: %s", ErrNoSuchTable, ref.Name)
			}
			m.kind = jtTableFunc
			m.relEng = e
			m.binding = e.supportedTableFuncBinding(ref, params)
			return m, nil
		}

		if ref.Schema == "" {
			low := strings.ToLower(ref.Name)
			if !forExplain && cteScope != nil {
				if cte, ok := cteScope[low]; ok {
					if err := validateNonTableIndexHint(hint); err != nil {
						return nil, err
					}
					m.kind = jtCTE
					m.relEng = e
					m.cte = cte
					m.binding = tableBinding{
						tableName: cte.name,
						alias:     ref.Alias,
						colNames:  cte.columns,
						colIndex:  cte.colIndex,
					}
					slices := make([]rowSlice, len(cte.rows))
					for i, r := range cte.rows {
						slices[i] = rowSlice{values: r}
					}
					m.cached = slices
					m.hasCached = true
					return m, nil
				}
			} else if forExplain && explainCTECols != nil {
				if cols, ok := explainCTECols[low]; ok {
					if err := validateNonTableIndexHint(hint); err != nil {
						return nil, err
					}
					m.kind = jtCTE
					m.relEng = e
					m.binding = tableBinding{
						tableName: ref.Name,
						alias:     ref.Alias,
						colNames:  cols,
						colIndex:  makeColIndexMap(cols),
					}
					return m, nil
				}
			}
		}

		relEng, schName, err := e.resolveRelationEngine(ref.Schema, ref.Name)
		if err != nil {
			return nil, err
		}
		m.relEng = relEng
		m.schName = schName

		lowRef := strings.ToLower(ref.Name)
		if lowRef == "sqlite_schema" || lowRef == "sqlite_master" || lowRef == "sqlite_temp_schema" || lowRef == "sqlite_temp_master" {
			if err := validateNonTableIndexHint(hint); err != nil {
				return nil, err
			}
			ts := sqliteSchemaVirtualTable()
			ts.Name = ref.Name
			colNames := make([]string, len(ts.Columns))
			for i, c := range ts.Columns {
				colNames[i] = c.Name
			}
			m.kind = jtSchemaTable
			m.ts = ts
			m.binding = tableBinding{
				schema:     ts,
				schemaName: schName,
				tableName:  ref.Name,
				alias:      ref.Alias,
				colNames:   colNames,
				colIndex:   ts.ColIndex,
			}
			return m, nil
		}

		if isSQLiteDbPageTable(lowRef) {
			if err := validateNonTableIndexHint(hint); err != nil {
				return nil, err
			}
			ts := sqliteDbPageVirtualTable()
			ts.Name = ref.Name
			m.kind = jtDbPageTable
			m.ts = ts
			m.binding = tableBinding{
				schema:     ts,
				schemaName: schName,
				tableName:  ref.Name,
				alias:      ref.Alias,
				colNames:   []string{"pgno", "data"},
				colIndex:   ts.ColIndex,
			}
			return m, nil
		}

		if vt := relEng.catalog.vtabs[lowRef]; vt != nil {
			if err := validateNonTableIndexHint(hint); err != nil {
				return nil, err
			}
			m.kind = jtVTab
			m.vt = vt
			m.binding = tableBinding{
				schemaName: schName,
				tableName:  vt.Name,
				alias:      ref.Alias,
				colNames:   vt.ColNames,
				colIndex:   vt.ColIndex,
				isFTS:      !isRTreeVTab(vt),
				isRTree:    isRTreeVTab(vt),
			}
			return m, nil
		}

		if vs := relEng.catalog.views[lowRef]; vs != nil {
			if err := validateNonTableIndexHint(hint); err != nil {
				return nil, err
			}
			m.kind = jtView
			m.vs = vs
			if forExplain {
				var cols []string
				if len(vs.Columns) > 0 {
					cols = vs.Columns
				} else {
					cols = relEng.inferSelectColumnsReadOnly(vs.Select, nil, 0)
				}
				m.binding = tableBinding{
					schemaName: schName,
					tableName:  vs.Name,
					alias:      ref.Alias,
					colNames:   cols,
					colIndex:   makeColIndexMap(cols),
				}
				return m, nil
			}
			vBind, vSlices, err := relEng.loadViewTableRef(ctx, vs, schName, ref.Alias, nil, params, cteScope)
			if err != nil {
				return nil, err
			}
			m.binding = vBind
			m.cached = vSlices
			m.hasCached = true
			return m, nil
		}

		ts := relEng.catalog.getTable(ref.Name)
		if ts == nil {
			if ref.Schema != "" {
				return nil, fmt.Errorf("%w: %s.%s", ErrNoSuchTable, ref.Schema, ref.Name)
			}
			return nil, fmt.Errorf("%w: %s", ErrNoSuchTable, ref.Name)
		}
		// Validate index existence up front (partial index implication is checked once predicates are assembled).
		if hint.indexedBy != "" {
			found := false
			for _, idx := range ts.Indexes {
				if strings.EqualFold(idx.Name, hint.indexedBy) {
					found = true
					break
				}
			}
			if !found {
				return nil, fmt.Errorf("sqlite: cannot use index: %s (no such index: %s)", hint.indexedBy, hint.indexedBy)
			}
		}

		colNames := make([]string, len(ts.Columns))
		for i, c := range ts.Columns {
			colNames[i] = c.Name
		}
		m.kind = jtRegularTable
		m.ts = ts
		if !ts.WithoutRowID {
			m.covSpec = buildSelectTableCoveringSpec(stmt, schName, ts, ref.Alias)
		}
		m.binding = tableBinding{
			schema:     ts,
			schemaName: schName,
			tableName:  ts.Name,
			alias:      ref.Alias,
			colNames:   colNames,
			colIndex:   ts.ColIndex,
		}
		return m, nil
	}

	m0, err := resolveOne(0, *stmt.From, JoinInner, false, nil)
	if err != nil {
		return nil, nil, err
	}
	metas[0] = m0
	bindings[0] = m0.binding

	for jIdx, jc := range stmt.Joins {
		mi, err := resolveOne(jIdx+1, jc.Right, jc.Type, jc.PinnedOrder, jc.On)
		if err != nil {
			return nil, nil, err
		}
		metas[jIdx+1] = mi
		bindings[jIdx+1] = mi.binding
	}

	return metas, bindings, nil
}

// ============================================================================
// Join Expression Table-Dependency Analysis
// ============================================================================

type exprTableRefSummary struct {
	tables   map[int]bool
	volatile bool // contains subquery, window, MATCH, RANDOM(), or unresolved/ambiguous column
}

func resolveBindingSlotForIdent(ctx context.Context, bindings []tableBinding, id *IdentExpr) (slot int, isTriggerScope bool, ok bool) {
	colLow := strings.ToLower(id.Name)
	if id.Schema == "" && triggerScopeFromContext(ctx) != nil {
		if strings.EqualFold(id.Table, "new") || strings.EqualFold(id.Table, "old") {
			return -1, true, true
		}
	}
	if id.Table != "" {
		tLow := strings.ToLower(id.Table)
		for bi, b := range bindings {
			if id.Schema != "" && b.schemaName != "" && !strings.EqualFold(id.Schema, b.schemaName) {
				continue
			}
			matchAlias := id.Schema == "" && b.alias != "" && strings.ToLower(b.alias) == tLow
			matchTable := b.alias == "" && strings.ToLower(b.tableName) == tLow
			if !matchAlias && !matchTable && (b.alias != "" || strings.ToLower(b.tableName) != tLow) {
				continue
			}
			if _, exists := b.colIndex[colLow]; exists {
				return bi, false, true
			}
			if isRowIDPseudoCol(colLow) && ((b.schema != nil && !b.schema.WithoutRowID) || b.isFTS || b.isRTree) {
				return bi, false, true
			}
			if (colLow == "rank" || strings.EqualFold(colLow, b.tableName) || (b.alias != "" && strings.EqualFold(colLow, b.alias))) && b.isFTS {
				return bi, false, true
			}
			return bi, false, false
		}
		// Fallback matching eval.go when an aliased table was referenced by base table name without ambiguity.
		for bi, b := range bindings {
			if id.Schema != "" && b.schemaName != "" && !strings.EqualFold(id.Schema, b.schemaName) {
				continue
			}
			if strings.ToLower(b.tableName) == tLow {
				if _, exists := b.colIndex[colLow]; exists {
					return bi, false, true
				}
				if isRowIDPseudoCol(colLow) && ((b.schema != nil && !b.schema.WithoutRowID) || b.isFTS || b.isRTree) {
					return bi, false, true
				}
				if (colLow == "rank" || strings.EqualFold(colLow, b.tableName)) && b.isFTS {
					return bi, false, true
				}
				return bi, false, false
			}
		}
		return -1, false, false
	}

	foundSlot := -1
	foundCount := 0
	for bi, b := range bindings {
		if _, exists := b.colIndex[colLow]; exists {
			foundSlot = bi
			foundCount++
		}
	}
	if foundCount == 1 {
		return foundSlot, false, true
	}
	if foundCount > 1 {
		return -1, false, false
	}
	if isRowIDPseudoCol(colLow) && len(bindings) == 1 && ((bindings[0].schema != nil && !bindings[0].schema.WithoutRowID) || bindings[0].isFTS || bindings[0].isRTree) {
		return 0, false, true
	}
	ftsNameSlot := -1
	ftsNameCount := 0
	for bi, b := range bindings {
		if b.isFTS && (strings.EqualFold(colLow, b.tableName) || (b.alias != "" && strings.EqualFold(colLow, b.alias))) {
			ftsNameSlot = bi
			ftsNameCount++
		}
	}
	if ftsNameCount == 1 {
		return ftsNameSlot, false, true
	}
	if colLow == "rank" {
		ftsSlot := -1
		ftsCount := 0
		for bi, b := range bindings {
			if b.isFTS {
				ftsSlot = bi
				ftsCount++
			}
		}
		if ftsCount == 1 {
			return ftsSlot, false, true
		}
	}
	return -1, false, false
}

func analyzeExprTableRefs(ctx context.Context, bindings []tableBinding, ex Expr) exprTableRefSummary {
	res := exprTableRefSummary{tables: make(map[int]bool)}
	var walk func(e Expr)
	walk = func(e Expr) {
		if e == nil {
			return
		}
		switch n := e.(type) {
		case *LiteralExpr, *PlaceholderExpr:
			return
		case *IdentExpr:
			slot, isTrig, ok := resolveBindingSlotForIdent(ctx, bindings, n)
			if !ok {
				if _, _, okOut, oerr := resolveIdentFromOuterScope(ctx, n); okOut && oerr == nil {
					return
				}
				res.volatile = true
				return
			}
			if !isTrig && slot >= 0 {
				res.tables[slot] = true
			}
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
			walk(n.Expr)
			if n.Subquery != nil {
				res.volatile = true
				return
			}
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
		case *MatchExpr:
			walk(n.Expr)
			walk(n.Pattern)
		case *FuncCallExpr:
			up := strings.ToUpper(n.Name)
			if up == "RANDOM" || up == "RANDOMBLOB" || isAggregateFuncName(up) {
				res.volatile = true
			}
			for _, a := range n.Args {
				walk(a)
			}
			walk(n.Filter)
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
			res.volatile = true
		}
	}
	walk(ex)
	return res
}

func refsSubsetOf(refs map[int]bool, allowed []bool) bool {
	for k := range refs {
		if k < 0 || k >= len(allowed) || !allowed[k] {
			return false
		}
	}
	return true
}

func combineConjunctSlice(conjs []Expr) Expr {
	var out Expr
	for _, c := range conjs {
		out = combineAndExpr(out, c)
	}
	return out
}

// qualifyExprForTargetTable rewrites unqualified column references that resolve to targetSlot
// so single-table helpers (like normalizeIndexExpr / queryImpliesPartialPredicate) never confuse
// columns in self-joins.
func rewriteTargetExprWithBoundSargability(
	ctx context.Context,
	e *Engine,
	bindings []tableBinding,
	targetSlot int,
	ts *tableSchema,
	alias string,
	boundMask []bool,
	where Expr,
	params []NamedParam,
) (
	hasRowIDEq bool,
	eqCols map[int]bool,
	rangeCols map[int]*explainRangeFlags,
	eqExprs map[string]bool,
	rangeExprs map[string]*explainRangeFlags,
	dependsOnBound bool,
) {
	eqCols = make(map[int]bool)
	rangeCols = make(map[int]*explainRangeFlags)
	eqExprs = make(map[string]bool)
	rangeExprs = make(map[string]*explainRangeFlags)
	if where == nil || ts == nil {
		return
	}

	resolveTargetCol := func(ex Expr) (ci int, isRowID bool, ok bool) {
		id, isID := ex.(*IdentExpr)
		if !isID {
			return -1, false, false
		}
		slot, isTrig, resolved := resolveBindingSlotForIdent(ctx, bindings, id)
		if !resolved || isTrig || slot != targetSlot {
			return -1, false, false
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

	exprOnlyTarget := func(ex Expr) bool {
		info := analyzeExprTableRefs(ctx, bindings, ex)
		if info.volatile || len(info.tables) != 1 || !info.tables[targetSlot] {
			return false
		}
		return true
	}

	isBoundSargable := func(ex Expr) (val Value, hasConcrete bool, sarg bool, usesBoundTbl bool) {
		if ex == nil {
			return Value{}, false, false, false
		}
		info := analyzeExprTableRefs(ctx, bindings, ex)
		if info.volatile || !refsSubsetOf(info.tables, boundMask) {
			return Value{}, false, false, false
		}
		if len(info.tables) > 0 {
			return Value{}, false, true, true
		}
		v, hasV, ok := e.isSargableExplainValue(ctx, ex, params)
		return v, hasV, ok, false
	}

	getRange := func(ci int) *explainRangeFlags {
		rf := rangeCols[ci]
		if rf == nil {
			rf = &explainRangeFlags{}
			rangeCols[ci] = rf
		}
		return rf
	}
	getExprRange := func(sig string) *explainRangeFlags {
		rf := rangeExprs[sig]
		if rf == nil {
			rf = &explainRangeFlags{}
			rangeExprs[sig] = rf
		}
		return rf
	}
	recordOpFlags := func(r *explainRangeFlags, op BinaryOp) {
		switch op {
		case OpGt:
			r.hasLow = true
		case OpGte:
			if !r.hasLow {
				r.lowInc = true
			}
			r.hasLow = true
		case OpLt:
			r.hasHigh = true
		case OpLte:
			if !r.hasHigh {
				r.highInc = true
			}
			r.hasHigh = true
		}
	}

	for _, conj := range splitConjuncts(where) {
		switch n := conj.(type) {
		case *BinaryExpr:
			switch n.Op {
			case OpEq, OpLt, OpLte, OpGt, OpGte:
				ci, isRID, okCol := resolveTargetCol(n.Left)
				rhs := n.Right
				op := n.Op
				if !okCol {
					ci, isRID, okCol = resolveTargetCol(n.Right)
					rhs = n.Left
					op = flipComparisonOp(op)
				}
				if okCol {
					val, hasVal, sarg, usesBound := isBoundSargable(rhs)
					if !sarg {
						continue
					}
					if isRID {
						if op == OpEq {
							if hasVal {
								co := ApplyAffinity(val, AffinityInteger)
								if co.Kind() != KindInt64 {
									continue
								}
							}
							hasRowIDEq = true
							if usesBound {
								dependsOnBound = true
							}
						}
						continue
					}
					if op == OpEq {
						eqCols[ci] = true
					} else {
						recordOpFlags(getRange(ci), op)
					}
					if usesBound {
						dependsOnBound = true
					}
					continue
				}

				if exprOnlyTarget(n.Left) {
					if _, _, sarg, usesBound := isBoundSargable(n.Right); sarg {
						sig := normalizeIndexExpr(ts, alias, n.Left)
						if n.Op == OpEq {
							eqExprs[sig] = true
						} else {
							recordOpFlags(getExprRange(sig), n.Op)
						}
						if usesBound {
							dependsOnBound = true
						}
						continue
					}
				}
				if exprOnlyTarget(n.Right) {
					if _, _, sarg, usesBound := isBoundSargable(n.Left); sarg {
						sig := normalizeIndexExpr(ts, alias, n.Right)
						fop := flipComparisonOp(n.Op)
						if fop == OpEq {
							eqExprs[sig] = true
						} else {
							recordOpFlags(getExprRange(sig), fop)
						}
						if usesBound {
							dependsOnBound = true
						}
						continue
					}
				}
			}

		case *BetweenExpr:
			if n.Not {
				continue
			}
			_, _, sL, uL := isBoundSargable(n.Low)
			_, _, sH, uH := isBoundSargable(n.High)
			if !sL || !sH {
				continue
			}
			if ci, isRID, okCol := resolveTargetCol(n.Expr); okCol {
				if isRID {
					continue
				}
				r := getRange(ci)
				if !r.hasLow {
					r.lowInc = true
				}
				r.hasLow = true
				if !r.hasHigh {
					r.highInc = true
				}
				r.hasHigh = true
				if uL || uH {
					dependsOnBound = true
				}
			} else if exprOnlyTarget(n.Expr) {
				r := getExprRange(normalizeIndexExpr(ts, alias, n.Expr))
				if !r.hasLow {
					r.lowInc = true
				}
				r.hasLow = true
				if !r.hasHigh {
					r.highInc = true
				}
				r.hasHigh = true
				if uL || uH {
					dependsOnBound = true
				}
			}
		}
	}
	return
}

// extractRuntimeJoinTablePredicates evaluates bound upstream expressions against lRow
// to construct concrete B-Tree seek bounds on targetSlot for the current nested-loop iteration.
func (e *Engine) extractRuntimeJoinTablePredicates(
	ctx context.Context,
	bindings []tableBinding,
	targetSlot int,
	ts *tableSchema,
	alias string,
	boundMask []bool,
	lRow *evalRow,
	where Expr,
	params []NamedParam,
	cteScope map[string]*materializedCTE,
) tableIndexPredicates {
	preds := tableIndexPredicates{
		eqByCol:     make(map[int]Value),
		rangeByCol:  make(map[int]*sqlColRangeBound),
		eqByExpr:    make(map[string]Value),
		rangeByExpr: make(map[string]*sqlColRangeBound),
	}
	if where == nil || ts == nil {
		return preds
	}

	outerEC := &evalContext{
		ctx:      ctx,
		engine:   e,
		params:   params,
		bindings: bindings,
		row:      lRow,
		cteScope: cteScope,
	}

	evalBound := func(ex Expr) (Value, bool) {
		info := analyzeExprTableRefs(ctx, bindings, ex)
		if info.volatile || !refsSubsetOf(info.tables, boundMask) {
			return Value{}, false
		}
		v, err := evalExpr(outerEC, ex)
		if err != nil {
			return Value{}, false
		}
		return v, true
	}

	resolveTargetCol := func(ex Expr) (ci int, isRowID bool, ok bool) {
		id, isID := ex.(*IdentExpr)
		if !isID {
			return -1, false, false
		}
		slot, isTrig, resolved := resolveBindingSlotForIdent(ctx, bindings, id)
		if !resolved || isTrig || slot != targetSlot {
			return -1, false, false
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

	exprOnlyTarget := func(ex Expr) bool {
		info := analyzeExprTableRefs(ctx, bindings, ex)
		return !info.volatile && len(info.tables) == 1 && info.tables[targetSlot]
	}

	getColBound := func(ci int) *sqlColRangeBound {
		rb := preds.rangeByCol[ci]
		if rb == nil {
			rb = &sqlColRangeBound{}
			preds.rangeByCol[ci] = rb
		}
		return rb
	}
	getExprBound := func(sig string) *sqlColRangeBound {
		rb := preds.rangeByExpr[sig]
		if rb == nil {
			rb = &sqlColRangeBound{}
			preds.rangeByExpr[sig] = rb
		}
		return rb
	}

	recordBoundOp := func(rb *sqlColRangeBound, op BinaryOp, v Value) {
		switch op {
		case OpGt:
			rb.addLower(v, false)
		case OpGte:
			rb.addLower(v, true)
		case OpLt:
			rb.addUpper(v, false)
		case OpLte:
			rb.addUpper(v, true)
		}
	}

	for _, conj := range splitConjuncts(where) {
		switch n := conj.(type) {
		case *BinaryExpr:
			switch n.Op {
			case OpEq, OpLt, OpLte, OpGt, OpGte:
				ci, isRID, okCol := resolveTargetCol(n.Left)
				valSide := n.Right
				op := n.Op
				if !okCol {
					ci, isRID, okCol = resolveTargetCol(n.Right)
					valSide = n.Left
					op = flipComparisonOp(op)
				}
				if okCol {
					rawVal, okVal := evalBound(valSide)
					if !okVal {
						continue
					}
					if rawVal.IsNull() {
						preds.impossible = true
						return preds
					}
					if isRID {
						if op == OpEq {
							co := ApplyAffinity(rawVal, AffinityInteger)
							if co.Kind() != KindInt64 {
								if co.Kind() == KindFloat64 {
									preds.impossible = true
									return preds
								}
								continue
							}
							if preds.hasRowIDEq && preds.rowIDVal != co.Int64() {
								preds.impossible = true
								return preds
							}
							preds.hasRowIDEq = true
							preds.rowIDVal = co.Int64()
						}
						continue
					}
					coerced := ApplyAffinity(rawVal, ts.Columns[ci].Affinity)
					if op == OpEq {
						if prev, exists := preds.eqByCol[ci]; exists && CompareValues(prev, coerced) != 0 {
							preds.impossible = true
							return preds
						}
						preds.eqByCol[ci] = coerced
					} else {
						recordBoundOp(getColBound(ci), op, coerced)
					}
					continue
				}

				if exprOnlyTarget(n.Left) {
					if rawVal, okVal := evalBound(n.Right); okVal {
						if rawVal.IsNull() {
							preds.impossible = true
							return preds
						}
						sig := normalizeIndexExpr(ts, alias, n.Left)
						aff := exprIndexTargetAffinity(ts, n.Left)
						coerced := ApplyAffinity(rawVal, aff)
						if n.Op == OpEq {
							if prev, exists := preds.eqByExpr[sig]; exists && CompareValues(prev, coerced) != 0 {
								preds.impossible = true
								return preds
							}
							preds.eqByExpr[sig] = coerced
						} else {
							recordBoundOp(getExprBound(sig), n.Op, coerced)
						}
						continue
					}
				}
				if exprOnlyTarget(n.Right) {
					if rawVal, okVal := evalBound(n.Left); okVal {
						if rawVal.IsNull() {
							preds.impossible = true
							return preds
						}
						sig := normalizeIndexExpr(ts, alias, n.Right)
						aff := exprIndexTargetAffinity(ts, n.Right)
						coerced := ApplyAffinity(rawVal, aff)
						fop := flipComparisonOp(n.Op)
						if fop == OpEq {
							if prev, exists := preds.eqByExpr[sig]; exists && CompareValues(prev, coerced) != 0 {
								preds.impossible = true
								return preds
							}
							preds.eqByExpr[sig] = coerced
						} else {
							recordBoundOp(getExprBound(sig), fop, coerced)
						}
						continue
					}
				}
			}

		case *BetweenExpr:
			if n.Not {
				continue
			}
			lv, okL := evalBound(n.Low)
			hv, okH := evalBound(n.High)
			if !okL || !okH {
				continue
			}
			if lv.IsNull() || hv.IsNull() {
				preds.impossible = true
				return preds
			}
			if ci, isRID, okCol := resolveTargetCol(n.Expr); okCol {
				if isRID {
					continue
				}
				aff := ts.Columns[ci].Affinity
				rb := getColBound(ci)
				rb.addLower(ApplyAffinity(lv, aff), true)
				rb.addUpper(ApplyAffinity(hv, aff), true)
			} else if exprOnlyTarget(n.Expr) {
				aff := exprIndexTargetAffinity(ts, n.Expr)
				rb := getExprBound(normalizeIndexExpr(ts, alias, n.Expr))
				rb.addLower(ApplyAffinity(lv, aff), true)
				rb.addUpper(ApplyAffinity(hv, aff), true)
			}
		}
	}

	for ci, eqV := range preds.eqByCol {
		if rb := preds.rangeByCol[ci]; rb != nil {
			if rb.hasLow {
				cmp := CompareValues(eqV, rb.lowVal)
				if cmp < 0 || (cmp == 0 && !rb.lowInc) {
					preds.impossible = true
					return preds
				}
			}
			if rb.hasHigh {
				cmp := CompareValues(eqV, rb.highVal)
				if cmp > 0 || (cmp == 0 && !rb.highInc) {
					preds.impossible = true
					return preds
				}
			}
		}
	}
	for _, rb := range preds.rangeByCol {
		if rb.hasLow && rb.hasHigh {
			cmp := CompareValues(rb.lowVal, rb.highVal)
			if cmp > 0 || (cmp == 0 && (!rb.lowInc || !rb.highInc)) {
				preds.impossible = true
				return preds
			}
		}
	}
	for _, rb := range preds.rangeByExpr {
		if rb.hasLow && rb.hasHigh {
			cmp := CompareValues(rb.lowVal, rb.highVal)
			if cmp > 0 || (cmp == 0 && (!rb.lowInc || !rb.highInc)) {
				preds.impossible = true
				return preds
			}
		}
	}

	return preds
}

func exprIndexTargetAffinity(_ *tableSchema, ex Expr) ColumnAffinity {
	if c, ok := ex.(*CastExpr); ok {
		return DetermineAffinity(c.TypeName)
	}
	return AffinityBlob
}

func estimatedStat1EqRows(st *stat1Stats, eqCount int) int64 {
	if st == nil || eqCount <= 0 {
		if st != nil && st.RowCount > 0 {
			return st.RowCount
		}
		return 1
	}
	if len(st.AvgEq) > 0 {
		k := eqCount - 1
		if k >= len(st.AvgEq) {
			k = len(st.AvgEq) - 1
		}
		if st.AvgEq[k] > 0 {
			return st.AvgEq[k]
		}
		return 1
	}
	est := int64(10)
	for i := 1; i < eqCount && est > 1; i++ {
		est = (est + 1) / 2
	}
	if st.RowCount > 0 && est > st.RowCount {
		est = st.RowCount
	}
	if est < 1 {
		est = 1
	}
	return est
}

// ============================================================================
// Cost-Based Join Order Optimizer (DP for <= 8 tables, Greedy for > 8 tables)
// ============================================================================

type taggedConjunct struct {
	expr Expr
	info exprTableRefSummary
}

func baseTableCardinality(m *joinTableMeta) float64 {
	switch m.kind {
	case jtRegularTable:
		ts := m.ts
		if ts.HasStat1 {
			if ts.Stat1RowCount > 0 {
				return float64(ts.Stat1RowCount)
			}
			var maxR int64
			if ts.PKStat1 != nil && ts.PKStat1.RowCount > maxR {
				maxR = ts.PKStat1.RowCount
			}
			for _, idx := range ts.Indexes {
				if idx.Stat1 != nil && idx.Stat1.RowCount > maxR {
					maxR = idx.Stat1.RowCount
				}
			}
			if maxR > 0 {
				return float64(maxR)
			}
			return 1.0
		}
		est := estimateBTreeRowCount(m.relEng.pager, ts.RootPage)
		if est < 1 {
			est = 1
		}
		return float64(est)
	case jtCTE, jtSubquery, jtView:
		if m.hasCached {
			if len(m.cached) == 0 {
				return 1.0
			}
			return float64(len(m.cached))
		}
		return 100.0
	default:
		return 100.0
	}
}

func estimateTableJoinStepCost(
	ctx context.Context,
	e *Engine,
	metas []*joinTableMeta,
	bindings []tableBinding,
	targetSlot int,
	boundMask []bool,
	pool []taggedConjunct,
	params []NamedParam,
) (buildCost float64, perProbeCost float64, estOutRows float64, feasible bool) {
	m := metas[targetSlot]
	nextMask := make([]bool, len(boundMask))
	copy(nextMask, boundMask)
	nextMask[targetSlot] = true

	var sargConjs []Expr
	totalApplicable := 0
	for _, tc := range pool {
		if tc.info.tables[targetSlot] && refsSubsetOf(tc.info.tables, nextMask) {
			sargConjs = append(sargConjs, tc.expr)
			totalApplicable++
		}
	}
	sargWhere := combineConjunctSlice(sargConjs)
	baseN := baseTableCardinality(m)

	residualFactor := func(usedByIndex int) float64 {
		rem := totalApplicable - usedByIndex
		if rem <= 0 {
			return 1.0
		}
		f := 1.0
		for i := 0; i < rem; i++ {
			f *= 0.25
		}
		return f
	}

	if m.kind != jtRegularTable {
		if m.kind == jtVTab && !m.hint.notIndexed && sargWhere != nil {
			return 0.0, 6.0, math.Max(1.0, baseN*0.1*residualFactor(1)), true
		}
		cost := 5.0 + baseN*3.0
		rows := math.Max(0.2, baseN*residualFactor(0))
		return 0.0, cost, rows, true
	}

	ts := m.ts
	alias := m.ref.Alias

	forcedIdx, err := resolveExplicitIndexHint(ts, alias, sargWhere, m.hint)
	if err != nil {
		// Forced partial index is not implied under current boundMask.
		return math.Inf(1), math.Inf(1), math.Inf(1), false
	}

	if m.hint.notIndexed {
		cost := 8.0 + baseN*4.0
		rows := math.Max(0.2, baseN*residualFactor(0))
		return 0.0, cost, rows, true
	}

	hasRowIDEq, eqCols, rangeCols, eqExprs, rangeExprs, _ := rewriteTargetExprWithBoundSargability(
		ctx, e, bindings, targetSlot, ts, alias, boundMask, sargWhere, params,
	)
	concretePreds := m.relEng.extractConcreteConstantPredicates(ctx, ts, alias, sargWhere, params)

	estimateIdxRows := func(idx *indexSchema, eqCount int, hasRange bool, isClusteredPK bool) float64 {
		var st *stat1Stats
		totalCols := 0
		isUnique := false
		if isClusteredPK {
			st = ts.PKStat1
			totalCols = len(ts.PKColIndices)
			isUnique = true
		} else if idx != nil {
			st = idx.Stat1
			totalCols = len(idx.ColIndices)
			isUnique = idx.Unique
		}
		if isUnique && totalCols > 0 && eqCount >= totalCols {
			return 1.0
		}
		if concretePreds != nil {
			if isClusteredPK {
				cPref, cRb, hasConc := tryExtractConcretePKStat4Bounds(ts, eqCount, hasRange, concretePreds)
				if est, ok := estimateCandidateRowsWithStat4(
					ts.PKStat4, ts.PKDesc, int64(baseN), ts.PKStat1, totalCols, true,
					eqCount, hasRange, hasConc, cPref, cRb,
				); ok {
					return math.Max(1.0, float64(est))
				}
			} else if idx != nil {
				cPref, cRb, hasConc := tryExtractConcreteIndexStat4Bounds(ts, idx, eqCount, hasRange, concretePreds)
				if est, ok := estimateCandidateRowsWithStat4(
					idx.Stat4, stat4IndexSortDesc(ts, idx), int64(baseN), idx.Stat1, totalCols, idx.Unique,
					eqCount, hasRange, hasConc, cPref, cRb,
				); ok {
					return math.Max(1.0, float64(est))
				}
			}
		}
		if st != nil {
			var r float64
			if eqCount > 0 {
				r = float64(estimatedStat1EqRows(st, eqCount))
				if hasRange {
					r = math.Max(1.0, r/3.0)
				}
			} else if hasRange {
				r = math.Max(1.0, float64(st.RowCount)/4.0)
			} else {
				r = math.Max(1.0, float64(st.RowCount))
			}
			return math.Max(1.0, r)
		}
		if eqCount > 0 {
			heur := math.Min(10.0, math.Max(1.0, baseN/5.0))
			for k := 1; k < eqCount; k++ {
				heur = math.Max(1.0, heur/2.0)
			}
			if hasRange {
				heur = math.Max(1.0, heur/2.0)
			}
			return heur
		}
		if hasRange {
			return math.Max(1.0, baseN/4.0)
		}
		return baseN
	}

	if forcedIdx != nil {
		eqCount, rf := matchForcedExplainIndexBounds(ts, forcedIdx, eqCols, rangeCols, eqExprs, rangeExprs)
		hasRange := rf != nil
		used := eqCount
		if hasRange {
			used++
		}
		if eqCount > 0 || hasRange {
			idxRows := estimateIdxRows(forcedIdx, eqCount, hasRange, false)
			unit := 2.0
			if !ts.WithoutRowID && isCoveringRowIDIndex(ts, forcedIdx, m.covSpec) {
				unit = 1.2
			}
			return 0.0, 2.5 + idxRows*unit, math.Max(0.2, idxRows*residualFactor(used)), true
		}
		scanN := baseN
		if forcedIdx.Stat1 != nil && forcedIdx.Stat1.RowCount > 0 {
			scanN = float64(forcedIdx.Stat1.RowCount)
		}
		unit := 3.5
		if !ts.WithoutRowID && isCoveringRowIDIndex(ts, forcedIdx, m.covSpec) {
			unit = 2.2
		}
		return 0.0, 4.0 + scanN*unit, math.Max(0.2, scanN*residualFactor(0)), true
	}

	autoIndexCost := func(autoPlan *autoJoinIndexPlan) (float64, float64, float64, bool) {
		used := len(autoPlan.cols)
		estAutoRows := math.Min(10.0, math.Max(1.0, baseN/10.0))
		for k := 1; k < used; k++ {
			estAutoRows = math.Max(1.0, estAutoRows/2.0)
		}
		return 12.0 + baseN*4.5, 2.0 + estAutoRows*1.0, math.Max(0.2, estAutoRows*residualFactor(used)), true
	}

	if ts.WithoutRowID {
		pkEqCount := 0
		for _, pkCol := range ts.PKColIndices {
			if eqCols[pkCol] {
				pkEqCount++
			} else {
				break
			}
		}
		var pkRange *explainRangeFlags
		if pkEqCount < len(ts.PKColIndices) {
			pkRange = rangeCols[ts.PKColIndices[pkEqCount]]
		}
		usePK, bestIdx, bestEqCount, bestRange := chooseBestExplainWithoutRowIDPlanWithStat4(
			ts, pkEqCount, pkRange, eqCols, rangeCols, eqExprs, rangeExprs, alias, sargWhere, concretePreds,
		)
		if usePK {
			used := pkEqCount
			if pkRange != nil {
				used++
			}
			if pkEqCount == len(ts.PKColIndices) && len(ts.PKColIndices) > 0 {
				return 0.0, 2.0, math.Max(0.1, 1.0*residualFactor(used)), true
			}
			idxRows := estimateIdxRows(nil, pkEqCount, pkRange != nil, true)
			return 0.0, 2.5 + idxRows*1.5, math.Max(0.2, idxRows*residualFactor(used)), true
		}
		if bestIdx != nil {
			used := bestEqCount
			if bestRange != nil {
				used++
			}
			idxRows := estimateIdxRows(bestIdx, bestEqCount, bestRange != nil, false)
			return 0.0, 2.5 + idxRows*2.4, math.Max(0.2, idxRows*residualFactor(used)), true
		}
		if autoPlan := e.planAutoJoinIndex(ctx, m, bindings, boundMask, sargWhere, params); autoPlan != nil {
			return autoIndexCost(autoPlan)
		}
		return 0.0, 5.0 + baseN*4.0, math.Max(0.2, baseN*residualFactor(0)), true
	}

	// Rowid table
	if hasRowIDEq {
		return 0.0, 2.0, math.Max(0.1, 1.0*residualFactor(1)), true
	}
	bestIdx, bestEqCount, bestRange := chooseBestExplainRowIDIndexWithStat4(
		ts, eqCols, rangeCols, eqExprs, rangeExprs, alias, sargWhere, m.covSpec, concretePreds,
	)
	if bestIdx != nil {
		used := bestEqCount
		if bestRange != nil {
			used++
		}
		idxRows := estimateIdxRows(bestIdx, bestEqCount, bestRange != nil, false)
		unit := 2.0
		if isCoveringRowIDIndex(ts, bestIdx, m.covSpec) {
			unit = 1.2
		}
		return 0.0, 2.5 + idxRows*unit, math.Max(0.2, idxRows*residualFactor(used)), true
	}
	if autoPlan := e.planAutoJoinIndex(ctx, m, bindings, boundMask, sargWhere, params); autoPlan != nil {
		return autoIndexCost(autoPlan)
	}
	if scanIdx := chooseBestCoveringScanIndex(ts, alias, sargWhere, m.covSpec); scanIdx != nil {
		scanN := baseN
		if scanIdx.Stat1 != nil && scanIdx.Stat1.RowCount > 0 {
			scanN = float64(scanIdx.Stat1.RowCount)
		}
		return 0.0, 4.0 + scanN*2.5, math.Max(0.2, scanN*residualFactor(0)), true
	}
	return 0.0, 5.0 + baseN*4.0, math.Max(0.2, baseN*residualFactor(0)), true
}

func lexicalOrderBetter(a, b []int) bool {
	for i := 0; i < len(a) && i < len(b); i++ {
		if a[i] != b[i] {
			return a[i] < b[i]
		}
	}
	return len(a) < len(b)
}

func (e *Engine) optimizeInnerJoinGroup(
	ctx context.Context,
	metas []*joinTableMeta,
	bindings []tableBinding,
	groupSlots []int,
	preBoundMask []bool,
	pool []taggedConjunct,
	params []NamedParam,
) ([]int, error) {
	k := len(groupSlots)
	if k <= 1 {
		out := make([]int, k)
		copy(out, groupSlots)
		// Still validate any explicit partial-index hint on a single-table segment!
		if k == 1 {
			u := groupSlots[0]
			if metas[u].kind == jtRegularTable && metas[u].hint.indexedBy != "" {
				nextMask := make([]bool, len(preBoundMask))
				copy(nextMask, preBoundMask)
				nextMask[u] = true
				var conjs []Expr
				for _, tc := range pool {
					if tc.info.tables[u] && refsSubsetOf(tc.info.tables, nextMask) {
						conjs = append(conjs, tc.expr)
					}
				}
				if _, err := resolveExplicitIndexHint(metas[u].ts, metas[u].ref.Alias, combineConjunctSlice(conjs), metas[u].hint); err != nil {
					return nil, err
				}
			}
		}
		return out, nil
	}

	// Pre-validate any INDEXED BY <partial_idx> against the full segment's combined predicates
	// so impossible hints fail deterministically with "no query solution: cannot use index".
	fullSegMask := make([]bool, len(preBoundMask))
	copy(fullSegMask, preBoundMask)
	for _, s := range groupSlots {
		fullSegMask[s] = true
	}
	for _, s := range groupSlots {
		if metas[s].kind == jtRegularTable && metas[s].hint.indexedBy != "" {
			var conjs []Expr
			for _, tc := range pool {
				if tc.info.tables[s] && refsSubsetOf(tc.info.tables, fullSegMask) {
					conjs = append(conjs, tc.expr)
				}
			}
			if _, err := resolveExplicitIndexHint(metas[s].ts, metas[s].ref.Alias, combineConjunctSlice(conjs), metas[s].hint); err != nil {
				return nil, err
			}
		}
	}

	const costTieEps = 1e-6

	// Exact bitmask dynamic programming (Selinger / DPccp) for k <= 10 inner-joined tables.
	if k <= 10 {
		numStates := 1 << k
		dpCost := make([]float64, numStates)
		dpRows := make([]float64, numStates)
		dpOrder := make([][]int, numStates)
		for s := 1; s < numStates; s++ {
			dpCost[s] = math.Inf(1)
		}

		maskBuf := make([]bool, len(preBoundMask))
		buildBoundMask := func(bitmask int) []bool {
			copy(maskBuf, preBoundMask)
			for bit := 0; bit < k; bit++ {
				if (bitmask & (1 << bit)) != 0 {
					maskBuf[groupSlots[bit]] = true
				}
			}
			return maskBuf
		}

		for i := 0; i < k; i++ {
			buildCost, stepCost, stepRows, ok := estimateTableJoinStepCost(
				ctx, e, metas, bindings, groupSlots[i], preBoundMask, pool, params,
			)
			if !ok {
				continue
			}
			st := 1 << i
			dpCost[st] = buildCost + stepCost
			dpRows[st] = math.Max(0.2, stepRows)
			dpOrder[st] = []int{groupSlots[i]}
		}

		for mask := 1; mask < numStates-1; mask++ {
			if math.IsInf(dpCost[mask], 1) {
				continue
			}
			curBound := buildBoundMask(mask)
			inRows := math.Max(1.0, dpRows[mask])
			for next := 0; next < k; next++ {
				if (mask & (1 << next)) != 0 {
					continue
				}
				slot := groupSlots[next]
				buildCost, probeCost, probeMatches, ok := estimateTableJoinStepCost(
					ctx, e, metas, bindings, slot, curBound, pool, params,
				)
				if !ok {
					continue
				}
				candCost := dpCost[mask] + buildCost + inRows*probeCost
				candRows := math.Max(0.2, dpRows[mask]*probeMatches)
				candOrder := make([]int, len(dpOrder[mask])+1)
				copy(candOrder, dpOrder[mask])
				candOrder[len(dpOrder[mask])] = slot

				nmask := mask | (1 << next)
				if candCost+costTieEps < dpCost[nmask] ||
					(math.Abs(candCost-dpCost[nmask]) <= costTieEps && dpOrder[nmask] != nil && lexicalOrderBetter(candOrder, dpOrder[nmask])) {
					dpCost[nmask] = candCost
					dpRows[nmask] = candRows
					dpOrder[nmask] = candOrder
				}
			}
		}

		full := numStates - 1
		if math.IsInf(dpCost[full], 1) || len(dpOrder[full]) != k {
			return nil, fmt.Errorf("sqlite: no query solution: cannot use index")
		}
		return dpOrder[full], nil
	}

	// Greedy min-cost selection for > 8 inner-joined tables.
	chosen := make([]int, 0, k)
	used := make([]bool, k)
	curBound := make([]bool, len(preBoundMask))
	copy(curBound, preBoundMask)
	curCost := 0.0
	curRows := 1.0

	for step := 0; step < k; step++ {
		bestIdx := -1
		bestStepTotalCost := math.Inf(1)
		bestNextRows := math.Inf(1)

		for i := 0; i < k; i++ {
			if used[i] {
				continue
			}
			slot := groupSlots[i]
			buildCost, probeCost, probeMatches, ok := estimateTableJoinStepCost(
				ctx, e, metas, bindings, slot, curBound, pool, params,
			)
			if !ok {
				continue
			}
			var candCost, candRows float64
			if step == 0 {
				candCost = buildCost + probeCost
				candRows = math.Max(0.2, probeMatches)
			} else {
				candCost = curCost + buildCost + math.Max(1.0, curRows)*probeCost
				candRows = math.Max(0.2, curRows*probeMatches)
			}
			if candCost+costTieEps < bestStepTotalCost ||
				(math.Abs(candCost-bestStepTotalCost) <= costTieEps && candRows+costTieEps < bestNextRows) {
				bestIdx = i
				bestStepTotalCost = candCost
				bestNextRows = candRows
			}
		}
		if bestIdx < 0 {
			return nil, fmt.Errorf("sqlite: no query solution: cannot use index")
		}
		used[bestIdx] = true
		slot := groupSlots[bestIdx]
		chosen = append(chosen, slot)
		curBound[slot] = true
		curCost = bestStepTotalCost
		curRows = bestNextRows
	}
	return chosen, nil
}

// planSelectJoinSegments partitions the query's FROM + JOIN chain across outer-join,
// explicit CROSS JOIN, and table-valued-function barriers, optimizing each inner-join group.
func (e *Engine) planSelectJoinSegments(
	ctx context.Context,
	stmt *SelectStmt,
	metas []*joinTableMeta,
	bindings []tableBinding,
	params []NamedParam,
) ([]joinSegmentPlan, []taggedConjunct, error) {
	total := len(metas)
	var whereTagged []taggedConjunct
	for _, wc := range splitConjuncts(stmt.Where) {
		whereTagged = append(whereTagged, taggedConjunct{
			expr: wc,
			info: analyzeExprTableRefs(ctx, bindings, wc),
		})
	}

	// Build raw segments respecting JoinLeft, JoinCross/PinnedOrder, jtLateralSubquery, and jtTableFunc barriers.
	var rawSegs []joinSegmentPlan
	for i := 0; i < total; i++ {
		m := metas[i]
		isBarrier := m.kind == jtTableFunc || m.kind == jtLateralSubquery || (i > 0 && (m.joinType != JoinInner || m.pinnedOrder))
		if i == 0 {
			if m.kind == jtTableFunc || m.kind == jtLateralSubquery {
				rawSegs = append(rawSegs, joinSegmentPlan{kind: segPinnedStep, origSlots: []int{0}, physOrder: []int{0}})
			} else {
				rawSegs = append(rawSegs, joinSegmentPlan{kind: segInnerGroup, origSlots: []int{0}})
			}
			continue
		}
		if isBarrier {
			rawSegs = append(rawSegs, joinSegmentPlan{kind: segPinnedStep, origSlots: []int{i}, physOrder: []int{i}})
			continue
		}
		last := &rawSegs[len(rawSegs)-1]
		if last.kind == segInnerGroup {
			last.origSlots = append(last.origSlots, i)
		} else {
			rawSegs = append(rawSegs, joinSegmentPlan{kind: segInnerGroup, origSlots: []int{i}})
		}
	}

	// Track which tables come from nullable LEFT JOIN right-hand sides so we never push a WHERE
	// predicate referencing a nullable table into an earlier inner/outer probe improperly.
	nullableSlots := make([]bool, total)
	for i := 1; i < total; i++ {
		if metas[i].joinType == JoinLeft || metas[i].joinType == JoinLeftAsof {
			nullableSlots[i] = true
		}
	}

	preBound := make([]bool, total)
	for si := range rawSegs {
		seg := &rawSegs[si]
		if seg.kind == segPinnedStep {
			slot := seg.origSlots[0]
			m := metas[slot]
			if m.joinType == JoinAsof || m.joinType == JoinLeftAsof {
				if _, err := e.parseAsofJoinSpec(ctx, m, slot, bindings, preBound); err != nil {
					return nil, nil, err
				}
			}
			// Validate explicit index hint on pinned step (e.g. LEFT JOIN tbl INDEXED BY idx).
			if m.kind == jtRegularTable && m.hint.indexedBy != "" {
				stepMask := make([]bool, total)
				copy(stepMask, preBound)
				stepMask[slot] = true
				var conjs []Expr
				for _, oc := range splitConjuncts(m.onExpr) {
					info := analyzeExprTableRefs(ctx, bindings, oc)
					if info.tables[slot] && refsSubsetOf(info.tables, stepMask) {
						conjs = append(conjs, oc)
					}
				}
				if m.joinType != JoinLeft && m.joinType != JoinAsof && m.joinType != JoinLeftAsof {
					for _, wc := range whereTagged {
						if wc.info.tables[slot] && refsSubsetOf(wc.info.tables, stepMask) {
							conjs = append(conjs, wc.expr)
						}
					}
				}
				if _, err := resolveExplicitIndexHint(m.ts, m.ref.Alias, combineConjunctSlice(conjs), m.hint); err != nil {
					return nil, nil, err
				}
			}
			preBound[slot] = true
			continue
		}

		segAllowed := make([]bool, total)
		copy(segAllowed, preBound)
		for _, slot := range seg.origSlots {
			segAllowed[slot] = true
		}

		var pool []taggedConjunct
		for _, slot := range seg.origSlots {
			if slot > 0 && metas[slot].onExpr != nil {
				for _, oc := range splitConjuncts(metas[slot].onExpr) {
					pool = append(pool, taggedConjunct{
						expr: oc,
						info: analyzeExprTableRefs(ctx, bindings, oc),
					})
				}
			}
		}
		for _, wc := range whereTagged {
			if refsSubsetOf(wc.info.tables, segAllowed) {
				pool = append(pool, wc)
			}
		}

		order, err := e.optimizeInnerJoinGroup(ctx, metas, bindings, seg.origSlots, preBound, pool, params)
		if err != nil {
			return nil, nil, err
		}
		seg.physOrder = order
		for _, slot := range seg.origSlots {
			preBound[slot] = true
		}
	}
	_ = nullableSlots
	return rawSegs, whereTagged, nil
}

// ============================================================================
// Multi-Table Join Execution Engine (Preserves Lexical Schema Column Order)
// ============================================================================

func (e *Engine) scanJoinMetaStep(
	ctx context.Context,
	m *joinTableMeta,
	bindings []tableBinding,
	boundMask []bool,
	lRow *evalRow,
	sargWhere Expr,
	params []NamedParam,
	cteScope map[string]*materializedCTE,
) ([]rowSlice, error) {
	switch m.kind {
	case jtSubquery, jtCTE, jtView:
		return m.cached, nil

	case jtSchemaTable:
		return m.relEng.scanSingleTableWithFilterCTE(ctx, m.ts, m.ref.Alias, nil, params, cteScope)

	case jtDbPageTable:
		preds := e.extractRuntimeJoinTablePredicates(
			ctx, bindings, m.origIdx, m.ts, m.ref.Alias, boundMask, lRow, sargWhere, params, cteScope,
		)
		if preds.impossible {
			return nil, nil
		}
		totalPages := m.relEng.pager.currentPageCount()
		var seekPgno int64
		hasSeek := false
		if preds.hasRowIDEq {
			seekPgno = preds.rowIDVal
			hasSeek = true
		} else if eqVal, ok := preds.eqByCol[0]; ok && !eqVal.IsNull() {
			co := ApplyAffinity(eqVal, AffinityInteger)
			if co.Kind() == KindInt64 {
				seekPgno = co.Int64()
				hasSeek = true
			}
		}
		if hasSeek {
			if seekPgno < 1 || uint64(seekPgno) > uint64(totalPages) {
				return nil, nil
			}
			raw, err := m.relEng.pager.readRawDbPage(uint32(seekPgno))
			if err != nil || raw == nil {
				return nil, err
			}
			return []rowSlice{{
				rowid:    seekPgno,
				hasRowID: true,
				values:   []Value{IntValue(seekPgno), {kind: KindBlob, blob: raw}},
			}}, nil
		}
		_, slices, err := m.relEng.loadDbPageTableRows(ctx, m.schName, m.ref, nil, nil, params, cteScope)
		return slices, err

	case jtVTab:
		vtabPred := sargWhere
		if m.hint.notIndexed {
			vtabPred = nil
		}
		// Only push predicates into FTS/R-Tree when they don't reference other bound tables
		// (virtual table loaders evaluate constant/param expressions).
		var constConjs []Expr
		for _, c := range splitConjuncts(vtabPred) {
			info := analyzeExprTableRefs(ctx, bindings, c)
			if !info.volatile && len(info.tables) == 1 && info.tables[m.origIdx] {
				constConjs = append(constConjs, c)
			}
		}
		cWhere := combineConjunctSlice(constConjs)
		if isRTreeVTab(m.vt) {
			tb, slices, err := m.relEng.loadRTreeTableRef(ctx, m.vt, m.schName, m.ref.Alias, nil, cWhere, params, cteScope)
			if err == nil {
				m.binding = tb
				bindings[m.origIdx] = tb
			}
			return slices, err
		}
		tb, slices, err := m.relEng.loadFTSTableRef(ctx, m.vt, m.schName, m.ref.Alias, cWhere, params)
		if err == nil {
			m.binding = tb
			bindings[m.origIdx] = tb
		}
		return slices, err

	case jtRegularTable:
		preds := e.extractRuntimeJoinTablePredicates(
			ctx, bindings, m.origIdx, m.ts, m.ref.Alias, boundMask, lRow, sargWhere, params, cteScope,
		)
		// Pass nil for single-table filterWhere when sargWhere references upstream bound tables,
		// because multi-table predicates are evaluated immediately against the combined evalRow!
		var localOnly []Expr
		for _, c := range splitConjuncts(sargWhere) {
			info := analyzeExprTableRefs(ctx, bindings, c)
			if !info.volatile && len(info.tables) == 1 && info.tables[m.origIdx] {
				localOnly = append(localOnly, c)
			}
		}
		// Note: for INDEXED BY partial index validation, sargWhere (all conjuncts on m) was already
		// verified; pass sargWhere for hint validation and localWhere for row-level single-table prefilter.
		if m.hint.indexedBy != "" {
			if _, err := resolveExplicitIndexHint(m.ts, m.ref.Alias, sargWhere, m.hint); err != nil {
				return nil, err
			}
		}
		localWhere := combineConjunctSlice(localOnly)
		effectiveHint := m.hint
		if effectiveHint.indexedBy != "" {
			// Already validated against sargWhere; run forced index access without re-failing partial check on localWhere.
			return m.relEng.execTableWithValidatedHint(ctx, m.ts, m.ref.Alias, localWhere, preds, params, cteScope, m.covSpec, effectiveHint)
		}
		if m.ts.WithoutRowID {
			return m.relEng.execWithoutRowIDTableAccessWithPreds(ctx, m.ts, m.ref.Alias, localWhere, preds, params, cteScope, effectiveHint)
		}
		return m.relEng.execRowIDTableAccessWithPreds(ctx, m.ts, m.ref.Alias, localWhere, preds, params, cteScope, m.covSpec, effectiveHint)
	}
	return nil, nil
}

func (e *Engine) execTableWithValidatedHint(
	ctx context.Context,
	ts *tableSchema,
	alias string,
	localFilter Expr,
	preds tableIndexPredicates,
	params []NamedParam,
	cteScope map[string]*materializedCTE,
	covSpec *coveringScanSpec,
	hint indexHintSpec,
) ([]rowSlice, error) {
	var forcedIdx *indexSchema
	for _, idx := range ts.Indexes {
		if strings.EqualFold(idx.Name, hint.indexedBy) {
			forcedIdx = idx
			break
		}
	}
	if forcedIdx == nil {
		return nil, fmt.Errorf("sqlite: cannot use index: %s (no such index: %s)", hint.indexedBy, hint.indexedBy)
	}
	// Temporarily pass a non-partial clone wrapper if forcedIdx is partial and was implied by multi-table join predicates.
	idxCopy := *forcedIdx
	idxCopy.IsPartial = false
	tsClone := *ts
	tsClone.Indexes = []*indexSchema{&idxCopy}
	if ts.WithoutRowID {
		return e.execWithoutRowIDTableAccessWithPreds(ctx, &tsClone, alias, localFilter, preds, params, cteScope, indexHintSpec{indexedBy: idxCopy.Name})
	}
	return e.execRowIDTableAccessWithPreds(ctx, &tsClone, alias, localFilter, preds, params, cteScope, covSpec, indexHintSpec{indexedBy: idxCopy.Name})
}

func (e *Engine) stepAccessDependsOnBound(
	ctx context.Context,
	m *joinTableMeta,
	bindings []tableBinding,
	boundMask []bool,
	sargWhere Expr,
	params []NamedParam,
) bool {
	if m.kind == jtDbPageTable {
		if m.hint.notIndexed || sargWhere == nil {
			return false
		}
		hasRowIDEq, eqCols, _, _, _, dep := rewriteTargetExprWithBoundSargability(
			ctx, e, bindings, m.origIdx, m.ts, m.ref.Alias, boundMask, sargWhere, params,
		)
		return dep && (hasRowIDEq || eqCols[0])
	}
	if m.kind != jtRegularTable || m.hint.notIndexed || sargWhere == nil {
		return false
	}
	ts := m.ts
	alias := m.ref.Alias
	hasRowIDEq, eqCols, rangeCols, eqExprs, rangeExprs, dep := rewriteTargetExprWithBoundSargability(
		ctx, e, bindings, m.origIdx, ts, alias, boundMask, sargWhere, params,
	)
	if !dep {
		return false
	}
	if m.hint.indexedBy != "" {
		for _, idx := range ts.Indexes {
			if strings.EqualFold(idx.Name, m.hint.indexedBy) {
				eqCount, rf := matchForcedExplainIndexBounds(ts, idx, eqCols, rangeCols, eqExprs, rangeExprs)
				return eqCount > 0 || rf != nil
			}
		}
		return false
	}
	concretePreds := m.relEng.extractConcreteConstantPredicates(ctx, ts, alias, sargWhere, params)
	if ts.WithoutRowID {
		pkEqCount := 0
		for _, pkCol := range ts.PKColIndices {
			if eqCols[pkCol] {
				pkEqCount++
			} else {
				break
			}
		}
		var pkRange *explainRangeFlags
		if pkEqCount < len(ts.PKColIndices) {
			pkRange = rangeCols[ts.PKColIndices[pkEqCount]]
		}
		usePK, bestIdx, _, _ := chooseBestExplainWithoutRowIDPlanWithStat4(
			ts, pkEqCount, pkRange, eqCols, rangeCols, eqExprs, rangeExprs, alias, sargWhere, concretePreds,
		)
		return usePK || bestIdx != nil
	}
	if hasRowIDEq {
		return true
	}
	bestIdx, _, _ := chooseBestExplainRowIDIndexWithStat4(
		ts, eqCols, rangeCols, eqExprs, rangeExprs, alias, sargWhere, m.covSpec, concretePreds,
	)
	return bestIdx != nil
}

func (e *Engine) execSelectFromAndJoins(
	ctx context.Context,
	stmt *SelectStmt,
	params []NamedParam,
	cteScope map[string]*materializedCTE,
) ([]tableBinding, []*evalRow, error) {
	metas, bindings, err := e.buildJoinTableMetas(ctx, stmt, params, cteScope, nil, false)
	if err != nil {
		return nil, nil, err
	}

	effectiveWhere := stmt.Where
	var semiPlans []*bloomSemiAntiPlan
	if stmt.Where != nil && e.bloomJoinEnabled() {
		var cteCols map[string][]string
		if len(cteScope) > 0 {
			cteCols = make(map[string][]string, len(cteScope))
			for k, v := range cteScope {
				cteCols[k] = v.columns
			}
		}
		effectiveWhere, semiPlans = e.extractBloomSemiAntiPlans(ctx, bindings, stmt.Where, cteCols)
	}

	planStmt := *stmt
	planStmt.Where = effectiveWhere
	segments, whereTagged, err := e.planSelectJoinSegments(ctx, &planStmt, metas, bindings, params)
	if err != nil {
		return nil, nil, err
	}

	total := len(metas)
	boundMask := make([]bool, total)

	// Seed with a single empty tuple of length `total` (each table populates its own lexical slot `origIdx`).
	workingRows := []*evalRow{{slices: make([]rowSlice, total)}}

	evalRowEC := &evalContext{
		ctx:      ctx,
		engine:   e,
		params:   params,
		bindings: bindings,
		cteScope: cteScope,
	}

	for _, seg := range segments {
		if ctx != nil {
			if err := ctx.Err(); err != nil {
				return nil, nil, err
			}
		}

		if seg.kind == segPinnedStep {
			slot := seg.origSlots[0]
			m := metas[slot]
			nextMask := make([]bool, total)
			copy(nextMask, boundMask)
			nextMask[slot] = true

			if m.kind == jtTableFunc {
				nullRight := rowSlice{
					isNullRow: true,
					values:    make([]Value, len(m.binding.colNames)),
				}
				var joined []*evalRow
				for _, lRow := range workingRows {
					evalRowEC.row = lRow
					_, rSlices, err := e.evalSupportedTableFunc(evalRowEC, m.ref)
					if err != nil {
						return nil, nil, err
					}
					matchedAny := false
					for _, rSlice := range rSlices {
						candSlices := make([]rowSlice, total)
						copy(candSlices, lRow.slices)
						candSlices[slot] = rSlice
						cand := &evalRow{slices: candSlices}
						if m.onExpr != nil {
							evalRowEC.row = cand
							onVal, err := evalExpr(evalRowEC, m.onExpr)
							if err != nil {
								return nil, nil, err
							}
							if !isTruthyWhere(onVal) {
								continue
							}
						}
						matchedAny = true
						joined = append(joined, cand)
					}
					if !matchedAny && m.joinType == JoinLeft {
						candSlices := make([]rowSlice, total)
						copy(candSlices, lRow.slices)
						candSlices[slot] = nullRight
						joined = append(joined, &evalRow{slices: candSlices})
					}
				}
				workingRows = joined
				boundMask[slot] = true
				continue
			}

			if m.kind == jtLateralSubquery {
				workingRows, err = e.execLateralJoinPinnedStep(ctx, m, slot, total, bindings, boundMask, workingRows, params, cteScope)
				if err != nil {
					return nil, nil, err
				}
				boundMask[slot] = true
				continue
			}

			if m.joinType == JoinAsof || m.joinType == JoinLeftAsof {
				workingRows, err = e.execAsofJoinPinnedStep(ctx, m, slot, total, bindings, boundMask, workingRows, params, cteScope)
				if err != nil {
					return nil, nil, err
				}
				boundMask[slot] = true
				continue
			}

			// LEFT JOIN (or pinned single-table step)
			var sargConjs []Expr
			for _, oc := range splitConjuncts(m.onExpr) {
				info := analyzeExprTableRefs(ctx, bindings, oc)
				if info.tables[slot] && refsSubsetOf(info.tables, nextMask) {
					sargConjs = append(sargConjs, oc)
				}
			}
			if m.joinType != JoinLeft {
				for _, wc := range whereTagged {
					if wc.info.tables[slot] && refsSubsetOf(wc.info.tables, nextMask) {
						sargConjs = append(sargConjs, wc.expr)
					}
				}
			}
			sargWhere := combineConjunctSlice(sargConjs)
			autoPlan := e.planAutoJoinIndex(ctx, m, bindings, boundMask, sargWhere, params)
			var autoIdx *transientAutoJoinIndex
			var depBound bool
			var preloaded []rowSlice
			if autoPlan != nil && len(workingRows) > 0 {
				autoIdx, err = e.buildTransientAutoJoinIndex(ctx, m, autoPlan, bindings, sargWhere, params, cteScope)
				if err != nil {
					return nil, nil, err
				}
			} else {
				depBound = e.stepAccessDependsOnBound(ctx, m, bindings, boundMask, sargWhere, params)
				if !depBound && len(workingRows) > 0 {
					preloaded, err = e.scanJoinMetaStep(ctx, m, bindings, boundMask, workingRows[0], sargWhere, params, cteScope)
					if err != nil {
						return nil, nil, err
					}
				}
			}

			nullRight := rowSlice{
				isNullRow: true,
				values:    make([]Value, len(m.binding.colNames)),
			}
			var joined []*evalRow
			for _, lRow := range workingRows {
				var rSlices []rowSlice
				if autoIdx != nil {
					rSlices, err = autoIdx.probe(evalRowEC, lRow)
					if err != nil {
						return nil, nil, err
					}
				} else if depBound {
					rSlices, err = e.scanJoinMetaStep(ctx, m, bindings, boundMask, lRow, sargWhere, params, cteScope)
					if err != nil {
						return nil, nil, err
					}
				} else {
					rSlices = preloaded
				}
				matchedAny := false
				for _, rSlice := range rSlices {
					candSlices := make([]rowSlice, total)
					copy(candSlices, lRow.slices)
					candSlices[slot] = rSlice
					cand := &evalRow{slices: candSlices}
					if m.onExpr != nil {
						evalRowEC.row = cand
						onVal, err := evalExpr(evalRowEC, m.onExpr)
						if err != nil {
							return nil, nil, err
						}
						if !isTruthyWhere(onVal) {
							continue
						}
					}
					matchedAny = true
					joined = append(joined, cand)
				}
				if !matchedAny && m.joinType == JoinLeft {
					candSlices := make([]rowSlice, total)
					copy(candSlices, lRow.slices)
					candSlices[slot] = nullRight
					joined = append(joined, &evalRow{slices: candSlices})
				}
			}
			workingRows = joined
			boundMask[slot] = true
			continue
		}

		// Inner-join group (executed in cost-optimized physOrder!)
		segAllowed := make([]bool, total)
		copy(segAllowed, boundMask)
		for _, slot := range seg.origSlots {
			segAllowed[slot] = true
		}

		type evalConj struct {
			expr Expr
			info exprTableRefSummary
			done bool
		}
		var segConjs []evalConj
		for _, slot := range seg.origSlots {
			if slot > 0 && metas[slot].onExpr != nil {
				for _, oc := range splitConjuncts(metas[slot].onExpr) {
					segConjs = append(segConjs, evalConj{
						expr: oc,
						info: analyzeExprTableRefs(ctx, bindings, oc),
					})
				}
			}
		}
		for _, wc := range whereTagged {
			if !wc.info.volatile && refsSubsetOf(wc.info.tables, segAllowed) {
				segConjs = append(segConjs, evalConj{
					expr: wc.expr,
					info: wc.info,
				})
			}
		}

		remainingOrder := seg.physOrder
		hasAnyBound := false
		for _, b := range boundMask {
			if b {
				hasAnyBound = true
				break
			}
		}
		if !hasAnyBound && len(seg.physOrder) >= 2 {
			tryPair := func(sL, sR int) *sortMergeJoinPlan {
				pm := make([]bool, total)
				pm[sL] = true
				pm[sR] = true
				var pExprs []Expr
				for i := range segConjs {
					if !segConjs[i].info.volatile && refsSubsetOf(segConjs[i].info.tables, pm) {
						pExprs = append(pExprs, segConjs[i].expr)
					}
				}
				return e.planSortMergeJoinPair(ctx, metas, bindings, sL, sR, pExprs, params)
			}
			slotL, slotR := seg.physOrder[0], seg.physOrder[1]
			mergePlan := tryPair(slotL, slotR)
			if mergePlan == nil && e.preferMergeJoinEnabled() && len(seg.physOrder) > 2 {
				for ii := 0; ii < len(seg.physOrder) && mergePlan == nil; ii++ {
					for jj := ii + 1; jj < len(seg.physOrder); jj++ {
						if mp := tryPair(seg.physOrder[ii], seg.physOrder[jj]); mp != nil {
							slotL, slotR = seg.physOrder[ii], seg.physOrder[jj]
							mergePlan = mp
							break
						}
					}
				}
			}
			if mergePlan != nil {
				pairMask := make([]bool, total)
				pairMask[slotL] = true
				pairMask[slotR] = true
				var mergeStepFilters []Expr
				for i := range segConjs {
					if !segConjs[i].done && !segConjs[i].info.volatile && refsSubsetOf(segConjs[i].info.tables, pairMask) {
						if len(segConjs[i].info.tables) != 1 {
							mergeStepFilters = append(mergeStepFilters, segConjs[i].expr)
						}
						segConjs[i].done = true
					}
				}
				workingRows, err = e.execSortMergeJoinPair(ctx, mergePlan, bindings, total, mergeStepFilters, params, cteScope)
				if err != nil {
					return nil, nil, err
				}
				boundMask[slotL] = true
				boundMask[slotR] = true
				rem := make([]int, 0, len(seg.physOrder)-2)
				for _, s := range seg.physOrder {
					if s != slotL && s != slotR {
						rem = append(rem, s)
					}
				}
				remainingOrder = rem
			}
		}

		for _, slot := range remainingOrder {
			if ctx != nil {
				if err := ctx.Err(); err != nil {
					return nil, nil, err
				}
			}
			m := metas[slot]
			nextMask := make([]bool, total)
			copy(nextMask, boundMask)
			nextMask[slot] = true

			var sargList []Expr
			for i := range segConjs {
				if segConjs[i].info.tables[slot] && refsSubsetOf(segConjs[i].info.tables, nextMask) {
					sargList = append(sargList, segConjs[i].expr)
				}
			}
			sargWhere := combineConjunctSlice(sargList)

			var stepFilters []Expr
			for i := range segConjs {
				if !segConjs[i].done && !segConjs[i].info.volatile && refsSubsetOf(segConjs[i].info.tables, nextMask) {
					stepFilters = append(stepFilters, segConjs[i].expr)
					segConjs[i].done = true
				}
			}
			// Also include any volatile ON-clause conjuncts whose referenced tables are all bound now.
			for i := range segConjs {
				if !segConjs[i].done && segConjs[i].info.volatile {
					// Check if all resolved tables in segConjs[i] are in nextMask; if uncertain, final post-filter handles WHERE
					// while ON clauses for this segment will be checked once all segment tables are bound.
				}
			}

			if len(workingRows) == 0 {
				boundMask[slot] = true
				continue
			}

			autoPlan := e.planAutoJoinIndex(ctx, m, bindings, boundMask, sargWhere, params)
			var autoIdx *transientAutoJoinIndex
			var depBound bool
			var preloaded []rowSlice
			if autoPlan != nil {
				autoIdx, err = e.buildTransientAutoJoinIndex(ctx, m, autoPlan, bindings, sargWhere, params, cteScope)
				if err != nil {
					return nil, nil, err
				}
			} else {
				depBound = e.stepAccessDependsOnBound(ctx, m, bindings, boundMask, sargWhere, params)
				if !depBound {
					preloaded, err = e.scanJoinMetaStep(ctx, m, bindings, boundMask, workingRows[0], sargWhere, params, cteScope)
					if err != nil {
						return nil, nil, err
					}
				}
			}

			var joined []*evalRow
			for _, lRow := range workingRows {
				var rSlices []rowSlice
				if autoIdx != nil {
					rSlices, err = autoIdx.probe(evalRowEC, lRow)
					if err != nil {
						return nil, nil, err
					}
				} else if depBound {
					rSlices, err = e.scanJoinMetaStep(ctx, m, bindings, boundMask, lRow, sargWhere, params, cteScope)
					if err != nil {
						return nil, nil, err
					}
				} else {
					rSlices = preloaded
				}
				for _, rSlice := range rSlices {
					candSlices := make([]rowSlice, total)
					copy(candSlices, lRow.slices)
					candSlices[slot] = rSlice
					cand := &evalRow{slices: candSlices}

					okRow := true
					for _, sf := range stepFilters {
						evalRowEC.row = cand
						fv, err := evalExpr(evalRowEC, sf)
						if err != nil {
							return nil, nil, err
						}
						if !isTruthyWhere(fv) {
							okRow = false
							break
						}
					}
					if okRow {
						joined = append(joined, cand)
					}
				}
			}
			workingRows = joined
			boundMask[slot] = true
		}

		// Ensure any remaining (e.g. subquery/volatile) ON expressions in this inner-join segment are enforced.
		for _, slot := range seg.origSlots {
			if slot > 0 && metas[slot].onExpr != nil && len(workingRows) > 0 {
				onEx := metas[slot].onExpr
				filtered := make([]*evalRow, 0, len(workingRows))
				for _, r := range workingRows {
					evalRowEC.row = r
					v, err := evalExpr(evalRowEC, onEx)
					if err != nil {
						return nil, nil, err
					}
					if isTruthyWhere(v) {
						filtered = append(filtered, r)
					}
				}
				workingRows = filtered
			}
		}
	}

	// Final top-level WHERE check guarantees exact semantics for ORs, subqueries, and post-LEFT-JOIN predicates.
	if effectiveWhere != nil && len(workingRows) > 0 {
		filtered := make([]*evalRow, 0, len(workingRows))
		for _, r := range workingRows {
			evalRowEC.row = r
			v, err := evalExpr(evalRowEC, effectiveWhere)
			if err != nil {
				return nil, nil, err
			}
			if isTruthyWhere(v) {
				filtered = append(filtered, r)
			}
		}
		workingRows = filtered
	}

	if len(semiPlans) > 0 && len(workingRows) > 0 {
		workingRows, err = e.applyBloomSemiAntiPlans(ctx, bindings, workingRows, semiPlans, params, cteScope)
		if err != nil {
			return nil, nil, err
		}
	}

	return bindings, workingRows, nil
}

// ============================================================================
// Multi-Table Join EXPLAIN QUERY PLAN Emission (Physical Join Order)
// ============================================================================

func (e *Engine) explainSelectFromAndJoins(
	ctx context.Context,
	b *explainPlanBuilder,
	parentID int64,
	stmt *SelectStmt,
	effectiveWhere Expr,
	params []NamedParam,
	cteScope map[string]bool,
	cteCols map[string][]string,
) error {
	metas, bindings, err := e.buildJoinTableMetas(ctx, stmt, params, nil, cteCols, true)
	if err != nil {
		return err
	}
	planStmt := *stmt
	planStmt.Where = effectiveWhere
	segments, whereTagged, err := e.planSelectJoinSegments(ctx, &planStmt, metas, bindings, params)
	if err != nil {
		return err
	}

	total := len(metas)
	boundMask := make([]bool, total)

	emitMetaExplain := func(m *joinTableMeta, sargWhere Expr) error {
		switch m.kind {
		case jtSubquery:
			subLabel := m.ref.Alias
			if subLabel == "" {
				subLabel = "subquery"
			}
			matID := b.add(parentID, fmt.Sprintf("MATERIALIZE %s", subLabel))
			if err := e.explainSelectIntoWithCols(ctx, b, matID, m.ref.Subquery, params, cteScope, cteCols); err != nil {
				return err
			}
			b.add(parentID, fmt.Sprintf("SCAN %s", subLabel))
			return nil

		case jtLateralSubquery:
			subLabel := m.ref.Alias
			if subLabel == "" {
				subLabel = "subquery"
			}
			corID := b.add(parentID, fmt.Sprintf("CORRELATED LATERAL SUBQUERY %s", subLabel))
			if err := e.explainSelectIntoWithCols(ctx, b, corID, m.ref.Subquery, params, cteScope, cteCols); err != nil {
				return err
			}
			b.add(parentID, fmt.Sprintf("SCAN %s", subLabel))
			return nil

		case jtTableFunc:
			if isRTreeKNNTableFuncName(m.ref.Name) {
				b.add(parentID, fmt.Sprintf("SEARCH TABLE FUNCTION %s USING VIRTUAL TABLE INDEX rtree_knn", formatExplainTableLabel(m.ref.Name, m.ref.Alias)))
				return nil
			}
			b.add(parentID, fmt.Sprintf("SCAN TABLE FUNCTION %s", formatExplainTableLabel(m.ref.Name, m.ref.Alias)))
			return nil

		case jtCTE:
			b.add(parentID, fmt.Sprintf("SCAN %s", formatExplainTableLabel(m.ref.Name, m.ref.Alias)))
			return nil

		case jtSchemaTable:
			m.relEng.explainRowIDTable(ctx, b, parentID, m.ts, m.ref.Alias, nil, params)
			return nil

		case jtDbPageTable:
			m.relEng.explainDbPageTable(ctx, b, parentID, m.ref.Alias, sargWhere, params)
			return nil

		case jtVTab:
			pred := sargWhere
			if m.hint.notIndexed {
				pred = nil
			}
			if isRTreeVTab(m.vt) {
				m.relEng.explainRTreeTable(ctx, b, parentID, m.vt, m.ref.Alias, pred, params)
				return nil
			}
			m.relEng.explainFTSTable(ctx, b, parentID, m.vt, m.ref.Alias, pred, params)
			return nil

		case jtView:
			matID := b.add(parentID, fmt.Sprintf("MATERIALIZE %s", m.vs.Name))
			if err := m.relEng.explainSelectIntoWithCols(ctx, b, matID, m.vs.Select, params, cteScope, nil); err != nil {
				return err
			}
			b.add(parentID, fmt.Sprintf("SCAN %s", formatExplainTableLabel(m.vs.Name, m.ref.Alias)))
			return nil

		case jtRegularTable:
			if autoPlan := e.planAutoJoinIndex(ctx, m, bindings, boundMask, sargWhere, params); autoPlan != nil {
				b.add(parentID, formatAutoJoinIndexExplain(m, autoPlan))
				return nil
			}
			hasRowIDEq, eqCols, rangeCols, eqExprs, rangeExprs, _ := rewriteTargetExprWithBoundSargability(
				ctx, e, bindings, m.origIdx, m.ts, m.ref.Alias, boundMask, sargWhere, params,
			)
			concretePreds := m.relEng.extractConcreteConstantPredicates(ctx, m.ts, m.ref.Alias, sargWhere, params)
			if m.ts.WithoutRowID {
				_, err := m.relEng.explainWithoutRowIDTableWithHint(
					ctx, b, parentID, m.ts, m.ref.Alias, sargWhere,
					eqCols, rangeCols, eqExprs, rangeExprs, concretePreds, nil, false, m.hint,
				)
				return err
			}
			_, err := m.relEng.explainRowIDTableWithHint(
				ctx, b, parentID, m.ts, m.ref.Alias, sargWhere,
				hasRowIDEq, eqCols, rangeCols, eqExprs, rangeExprs, concretePreds, nil, false, m.covSpec, m.hint,
			)
			return err
		}
		return nil
	}

	for _, seg := range segments {
		if seg.kind == segPinnedStep {
			slot := seg.origSlots[0]
			m := metas[slot]
			if m.joinType == JoinAsof || m.joinType == JoinLeftAsof {
				if err := e.explainAsofJoinPinnedStep(ctx, b, parentID, m, slot, bindings, boundMask, params, cteScope); err != nil {
					return err
				}
				boundMask[slot] = true
				continue
			}
			nextMask := make([]bool, total)
			copy(nextMask, boundMask)
			nextMask[slot] = true

			var conjs []Expr
			for _, oc := range splitConjuncts(m.onExpr) {
				info := analyzeExprTableRefs(ctx, bindings, oc)
				if info.tables[slot] && refsSubsetOf(info.tables, nextMask) {
					conjs = append(conjs, oc)
				}
			}
			if m.joinType != JoinLeft {
				for _, wc := range whereTagged {
					if wc.info.tables[slot] && refsSubsetOf(wc.info.tables, nextMask) {
						conjs = append(conjs, wc.expr)
					}
				}
			}
			if err := emitMetaExplain(m, combineConjunctSlice(conjs)); err != nil {
				return err
			}
			if m.onExpr != nil {
				if err := e.explainExprSubqueries(ctx, b, parentID, m.onExpr, params, cteScope); err != nil {
					return err
				}
			}
			boundMask[slot] = true
			continue
		}

		segAllowed := make([]bool, total)
		copy(segAllowed, boundMask)
		for _, slot := range seg.origSlots {
			segAllowed[slot] = true
		}

		var pool []taggedConjunct
		for _, slot := range seg.origSlots {
			if slot > 0 && metas[slot].onExpr != nil {
				for _, oc := range splitConjuncts(metas[slot].onExpr) {
					pool = append(pool, taggedConjunct{
						expr: oc,
						info: analyzeExprTableRefs(ctx, bindings, oc),
					})
				}
			}
		}
		for _, wc := range whereTagged {
			if refsSubsetOf(wc.info.tables, segAllowed) {
				pool = append(pool, wc)
			}
		}

		remainingOrder := seg.physOrder
		hasAnyBound := false
		for _, bm := range boundMask {
			if bm {
				hasAnyBound = true
				break
			}
		}
		if !hasAnyBound && len(seg.physOrder) >= 2 {
			tryPair := func(sL, sR int) *sortMergeJoinPlan {
				pm := make([]bool, total)
				pm[sL] = true
				pm[sR] = true
				var pExprs []Expr
				for _, tc := range pool {
					if !tc.info.volatile && refsSubsetOf(tc.info.tables, pm) {
						pExprs = append(pExprs, tc.expr)
					}
				}
				return e.planSortMergeJoinPair(ctx, metas, bindings, sL, sR, pExprs, params)
			}
			slotL, slotR := seg.physOrder[0], seg.physOrder[1]
			mergePlan := tryPair(slotL, slotR)
			if mergePlan == nil && e.preferMergeJoinEnabled() && len(seg.physOrder) > 2 {
				for ii := 0; ii < len(seg.physOrder) && mergePlan == nil; ii++ {
					for jj := ii + 1; jj < len(seg.physOrder); jj++ {
						if mp := tryPair(seg.physOrder[ii], seg.physOrder[jj]); mp != nil {
							slotL, slotR = seg.physOrder[ii], seg.physOrder[jj]
							mergePlan = mp
							break
						}
					}
				}
			}
			if mergePlan != nil {
				emitSortMergeJoinExplain(b, parentID, mergePlan)
				boundMask[slotL] = true
				boundMask[slotR] = true
				rem := make([]int, 0, len(seg.physOrder)-2)
				for _, s := range seg.physOrder {
					if s != slotL && s != slotR {
						rem = append(rem, s)
					}
				}
				remainingOrder = rem
			} else if len(seg.physOrder) == 2 && e.tryEmitVectorizedHashJoinExplain(ctx, b, parentID, stmt, metas, bindings, seg.physOrder[0], seg.physOrder[1], pool, params) {
				boundMask[seg.physOrder[0]] = true
				boundMask[seg.physOrder[1]] = true
				remainingOrder = nil
			}
		}

		for _, slot := range remainingOrder {
			m := metas[slot]
			nextMask := make([]bool, total)
			copy(nextMask, boundMask)
			nextMask[slot] = true

			var conjs []Expr
			for _, tc := range pool {
				if tc.info.tables[slot] && refsSubsetOf(tc.info.tables, nextMask) {
					conjs = append(conjs, tc.expr)
				}
			}
			if err := emitMetaExplain(m, combineConjunctSlice(conjs)); err != nil {
				return err
			}
			boundMask[slot] = true
		}
		for _, slot := range seg.origSlots {
			if slot > 0 && metas[slot].onExpr != nil {
				if err := e.explainExprSubqueries(ctx, b, parentID, metas[slot].onExpr, params, cteScope); err != nil {
					return err
				}
			}
		}
	}

	return nil
}
