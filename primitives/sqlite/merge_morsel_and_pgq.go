package sqlite

import (
	"context"
	"encoding/binary"
	"fmt"
	"math"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
)

// ============================================================================
// v0.15.0:
//   1. Native SQL:2016 MERGE INTO Statement Execution (Atomic B-Tree Upsert/Sync)
//   2. Adaptive Morsel-Driven Parallel Scan & Hash-Aggregate Executor
//   3. SQL/PGQ-Inspired Bounded Graph-Path MATCH Engine
// ============================================================================

// ============================================================================
// 1. SQL:2016 MERGE INTO Parser, EXPLAIN QUERY PLAN & Atomic B-Tree Executor
// ============================================================================

func (p *parser) parseMerge() (*MergeStmt, error) {
	p.next() // MERGE
	p.matchKeyword("INTO")

	schema, tbl, err := p.parseQualifiedName()
	if err != nil {
		return nil, err
	}
	alias := p.parseOptionalAlias()

	if err := p.expectKeyword("USING"); err != nil {
		return nil, err
	}

	var usingRef TableRef
	var colRename []string

	if p.peek().kind == tokLParen {
		p.next() // (
		sub, err := p.parseSelect()
		if err != nil {
			return nil, err
		}
		if _, err := p.expectKind(tokRParen, ")"); err != nil {
			return nil, err
		}
		srcAlias := p.parseOptionalAlias()
		if p.matchKind(tokLParen) {
			cols, err := p.parseIdentListUntilRParen()
			if err != nil {
				return nil, err
			}
			colRename = cols
		}
		usingRef = TableRef{Subquery: sub, Alias: srcAlias}
	} else {
		uSchema, uName, err := p.parseQualifiedName()
		if err != nil {
			return nil, err
		}
		srcAlias := p.parseOptionalAlias()
		if p.matchKind(tokLParen) {
			cols, err := p.parseIdentListUntilRParen()
			if err != nil {
				return nil, err
			}
			colRename = cols
		}
		usingRef = TableRef{
			Schema: uSchema,
			Name:   uName,
			Alias:  srcAlias,
		}
	}

	if err := p.expectKeyword("ON"); err != nil {
		return nil, err
	}
	onExpr, err := p.parseExpr()
	if err != nil {
		return nil, err
	}

	stmt := &MergeStmt{
		Schema:            schema,
		Table:             tbl,
		Alias:             alias,
		Using:             usingRef,
		UsingColumnRename: colRename,
		On:                onExpr,
	}

	for p.matchKeyword("WHEN") {
		var clause MergeWhenClause
		if p.matchKeyword("MATCHED") {
			clause.MatchKind = MergeWhenMatched
		} else if p.matchKeyword("NOT") {
			if err := p.expectKeyword("MATCHED"); err != nil {
				return nil, err
			}
			clause.MatchKind = MergeWhenNotMatchedByTarget
			if p.matchKeyword("BY") {
				if p.matchKeyword("SOURCE") {
					clause.MatchKind = MergeWhenNotMatchedBySource
				} else if err := p.expectKeyword("TARGET"); err != nil {
					return nil, err
				}
			}
		} else {
			return nil, fmt.Errorf("%w: expected MATCHED or NOT MATCHED after WHEN in MERGE", ErrSyntax)
		}

		if p.matchKeyword("AND") {
			cond, err := p.parseExpr()
			if err != nil {
				return nil, err
			}
			clause.AndCond = cond
		}

		if err := p.expectKeyword("THEN"); err != nil {
			return nil, err
		}

		switch {
		case p.matchKeyword("UPDATE"):
			if clause.MatchKind == MergeWhenNotMatchedByTarget {
				return nil, fmt.Errorf("%w: UPDATE action is not allowed in WHEN NOT MATCHED BY TARGET", ErrSyntax)
			}
			if err := p.expectKeyword("SET"); err != nil {
				return nil, err
			}
			assigns, err := p.parseMergeAssignments(tbl, alias)
			if err != nil {
				return nil, err
			}
			clause.Action = MergeActionUpdate
			clause.Assignments = assigns

		case p.matchKeyword("DELETE"):
			if clause.MatchKind == MergeWhenNotMatchedByTarget {
				return nil, fmt.Errorf("%w: DELETE action is not allowed in WHEN NOT MATCHED BY TARGET", ErrSyntax)
			}
			clause.Action = MergeActionDelete

		case p.matchKeyword("INSERT"):
			if clause.MatchKind != MergeWhenNotMatchedByTarget {
				return nil, fmt.Errorf("%w: INSERT action is only allowed in WHEN NOT MATCHED [BY TARGET]", ErrSyntax)
			}
			clause.Action = MergeActionInsert
			if p.matchKind(tokLParen) {
				cols, err := p.parseMergeInsertColumnList(tbl, alias)
				if err != nil {
					return nil, err
				}
				clause.InsertColumns = cols
			}
			if p.matchKeyword("DEFAULT") {
				if err := p.expectKeyword("VALUES"); err != nil {
					return nil, err
				}
				clause.DefaultValues = true
			} else {
				if err := p.expectKeyword("VALUES"); err != nil {
					return nil, err
				}
				if _, err := p.expectKind(tokLParen, "("); err != nil {
					return nil, err
				}
				var vals []Expr
				for !p.atEOF() && p.peek().kind != tokRParen {
					ex, err := p.parseExpr()
					if err != nil {
						return nil, err
					}
					vals = append(vals, ex)
					if !p.matchKind(tokComma) {
						break
					}
				}
				if _, err := p.expectKind(tokRParen, ")"); err != nil {
					return nil, err
				}
				if len(vals) == 0 {
					return nil, fmt.Errorf("%w: MERGE INSERT VALUES cannot be empty", ErrSyntax)
				}
				clause.InsertValues = vals
			}

		case p.matchKeyword("DO"):
			if err := p.expectKeyword("NOTHING"); err != nil {
				return nil, err
			}
			clause.Action = MergeActionDoNothing

		default:
			return nil, fmt.Errorf("%w: expected UPDATE, DELETE, INSERT, or DO NOTHING after THEN in MERGE", ErrSyntax)
		}

		stmt.WhenClauses = append(stmt.WhenClauses, clause)
	}

	if len(stmt.WhenClauses) == 0 {
		return nil, fmt.Errorf("%w: MERGE requires at least one WHEN clause", ErrSyntax)
	}

	if p.matchKeyword("RETURNING") {
		ret, err := p.parseSelectItems()
		if err != nil {
			return nil, err
		}
		stmt.Returning = ret
	}

	return stmt, nil
}

func (p *parser) parseIdentListUntilRParen() ([]string, error) {
	var cols []string
	for !p.atEOF() && p.peek().kind != tokRParen {
		c, err := p.expectIdent()
		if err != nil {
			return nil, err
		}
		cols = append(cols, c)
		if !p.matchKind(tokComma) {
			break
		}
	}
	if _, err := p.expectKind(tokRParen, ")"); err != nil {
		return nil, err
	}
	return cols, nil
}

func (p *parser) parseMergeTargetColumnName(targetTable, targetAlias string) (string, error) {
	first, err := p.expectIdent()
	if err != nil {
		return "", err
	}
	if p.matchKind(tokDot) {
		second, err := p.expectIdent()
		if err != nil {
			return "", err
		}
		validPrefix := (targetAlias != "" && strings.EqualFold(first, targetAlias)) ||
			(targetAlias == "" && strings.EqualFold(first, targetTable)) ||
			strings.EqualFold(first, targetTable)
		if !validPrefix {
			return "", fmt.Errorf("%w: invalid target column qualifier %q in MERGE", ErrSyntax, first)
		}
		return second, nil
	}
	return first, nil
}

func (p *parser) parseMergeAssignments(targetTable, targetAlias string) ([]Assignment, error) {
	var assigns []Assignment
	for {
		col, err := p.parseMergeTargetColumnName(targetTable, targetAlias)
		if err != nil {
			return nil, err
		}
		if _, err := p.expectKind(tokEq, "="); err != nil {
			return nil, err
		}
		val, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		assigns = append(assigns, Assignment{Column: col, Expr: val})
		if !p.matchKind(tokComma) {
			break
		}
	}
	return assigns, nil
}

func (p *parser) parseMergeInsertColumnList(targetTable, targetAlias string) ([]string, error) {
	var cols []string
	for !p.atEOF() && p.peek().kind != tokRParen {
		c, err := p.parseMergeTargetColumnName(targetTable, targetAlias)
		if err != nil {
			return nil, err
		}
		cols = append(cols, c)
		if !p.matchKind(tokComma) {
			break
		}
	}
	if _, err := p.expectKind(tokRParen, ")"); err != nil {
		return nil, err
	}
	return cols, nil
}

func (e *Engine) explainMergeInto(
	ctx context.Context,
	b *explainPlanBuilder,
	parentID int64,
	s *MergeStmt,
	params []NamedParam,
	outerCTEs map[string]bool,
) error {
	cteNames := cloneCTENameSet(outerCTEs)
	if s.With != nil {
		for _, cte := range s.With.CTEs {
			cteNames[strings.ToLower(cte.Name)] = true
			matID := b.add(parentID, fmt.Sprintf("MATERIALIZE %s", cte.Name))
			if err := e.explainSelectInto(ctx, b, matID, cte.Select, params, cteNames); err != nil {
				return err
			}
		}
	}
	mergeID := b.add(parentID, fmt.Sprintf("MERGE INTO %s", formatExplainTableLabel(s.Table, s.Alias)))
	if s.Using.Subquery != nil {
		subAlias := s.Using.Alias
		if subAlias == "" {
			subAlias = "subquery"
		}
		subID := b.add(mergeID, fmt.Sprintf("CO-ROUTINE %s", subAlias))
		if err := e.explainSelectInto(ctx, b, subID, s.Using.Subquery, params, cteNames); err != nil {
			return err
		}
		b.add(mergeID, fmt.Sprintf("SCAN %s", subAlias))
	} else {
		b.add(mergeID, fmt.Sprintf("SCAN %s", formatExplainTableLabel(s.Using.Name, s.Using.Alias)))
	}
	b.add(mergeID, fmt.Sprintf("SEARCH %s USING MERGE ON PREDICATE", formatExplainTableLabel(s.Table, s.Alias)))
	return nil
}

type mergeEquiPair struct {
	targetColIdx int
	sourceColIdx int
}

func extractMergeEquiJoinPairs(onExpr Expr, tBind, sBind tableBinding) []mergeEquiPair {
	var pairs []mergeEquiPair
	var walk func(ex Expr)
	walk = func(ex Expr) {
		bin, ok := ex.(*BinaryExpr)
		if !ok {
			return
		}
		if bin.Op == OpAnd {
			walk(bin.Left)
			walk(bin.Right)
			return
		}
		if bin.Op != OpEq {
			return
		}
		lId, lok := bin.Left.(*IdentExpr)
		rId, rok := bin.Right.(*IdentExpr)
		if !lok || !rok {
			return
		}
		if tIdx, sIdx, ok := resolveMergePairSides(lId, rId, tBind, sBind); ok {
			pairs = append(pairs, mergeEquiPair{targetColIdx: tIdx, sourceColIdx: sIdx})
		} else if tIdx, sIdx, ok := resolveMergePairSides(rId, lId, tBind, sBind); ok {
			pairs = append(pairs, mergeEquiPair{targetColIdx: tIdx, sourceColIdx: sIdx})
		}
	}
	walk(onExpr)
	return pairs
}

func resolveMergePairSides(candT, candS *IdentExpr, tBind, sBind tableBinding) (int, int, bool) {
	matchBinding := func(id *IdentExpr, b tableBinding, other tableBinding) (int, bool) {
		cLow := strings.ToLower(id.Name)
		ci, exists := b.colIndex[cLow]
		if !exists {
			return -1, false
		}
		if id.Table != "" {
			if b.alias != "" {
				return ci, strings.EqualFold(id.Table, b.alias)
			}
			return ci, strings.EqualFold(id.Table, b.tableName)
		}
		// Unqualified: valid only if not ambiguous in other binding.
		if _, inOther := other.colIndex[cLow]; inOther {
			return -1, false
		}
		return ci, true
	}
	ti, okT := matchBinding(candT, tBind, sBind)
	if !okT {
		return -1, -1, false
	}
	si, okS := matchBinding(candS, sBind, tBind)
	if !okS {
		return -1, -1, false
	}
	return ti, si, true
}

func appendCanonicalHashKeyValue(buf []byte, v Value) ([]byte, bool) {
	if v.IsNull() {
		return nil, false
	}
	switch v.Kind() {
	case KindInt64:
		// Canonicalize numeric values via float64 when lossless or int64->float64 equivalence holds in SQLite '='!
		iv := v.Int64()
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
	case KindFloat64:
		fv := v.Float64()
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
	case KindText:
		s := v.Text()
		buf = append(buf, 'T')
		var b [4]byte
		binary.LittleEndian.PutUint32(b[:], uint32(len(s)))
		buf = append(buf, b[:]...)
		return append(buf, s...), true
	case KindBlob:
		bl := v.blob
		buf = append(buf, 'B')
		var b [4]byte
		binary.LittleEndian.PutUint32(b[:], uint32(len(bl)))
		buf = append(buf, b[:]...)
		return append(buf, bl...), true
	default:
		return nil, false
	}
}

func (e *Engine) execMergeStmt(ctx context.Context, stmt *MergeStmt, params []NamedParam) (*QueryResult, error) {
	targetEng, targetSchName, err := e.resolveRelationEngine(stmt.Schema, stmt.Table)
	if err != nil {
		return nil, err
	}
	return e.runTargetMutatingOp(targetEng, func() (*QueryResult, error) {
		return e.execMergeInTx(ctx, targetEng, targetSchName, stmt, params)
	})
}

type validatedMergeInsertPlan struct {
	targetColIdx       []int
	explicitRowIDSlot  int
}

func (e *Engine) execMergeInTx(
	ctx context.Context,
	targetEng *Engine,
	targetSchName string,
	stmt *MergeStmt,
	params []NamedParam,
) (*QueryResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	tblLow := strings.ToLower(stmt.Table)
	ts := targetEng.catalog.tables[tblLow]
	if ts == nil {
		if vs := targetEng.catalog.views[tblLow]; vs != nil {
			return nil, fmt.Errorf("%w: cannot MERGE into view %s", ErrConstraint, vs.Name)
		}
		return nil, fmt.Errorf("%w: %s", ErrNoSuchTable, stmt.Table)
	}

	// Pre-validate all WHEN clause column references/insert schemas up front.
	clauseModCols := make([]map[string]bool, len(stmt.WhenClauses))
	clauseInsertPlans := make([]validatedMergeInsertPlan, len(stmt.WhenClauses))

	for ciIdx, wc := range stmt.WhenClauses {
		switch wc.Action {
		case MergeActionUpdate:
			modCols := make(map[string]bool, len(wc.Assignments))
			for _, a := range wc.Assignments {
				cLow := strings.ToLower(a.Column)
				if ci, ok := ts.ColIndex[cLow]; ok {
					if ts.Columns[ci].IsGenerated {
						return nil, fmt.Errorf("%w: cannot UPDATE generated column %q", ErrConstraint, ts.Columns[ci].Name)
					}
					modCols[cLow] = true
				} else if !ts.WithoutRowID && isRowIDPseudoCol(cLow) {
					modCols[cLow] = true
					if ts.RowIDColIdx >= 0 {
						modCols[strings.ToLower(ts.Columns[ts.RowIDColIdx].Name)] = true
					}
				} else {
					return nil, fmt.Errorf("%w: %s", ErrNoSuchColumn, a.Column)
				}
			}
			clauseModCols[ciIdx] = modCols

		case MergeActionInsert:
			plan := validatedMergeInsertPlan{explicitRowIDSlot: -1}
			if len(wc.InsertColumns) == 0 {
				wCols := ts.writableCols()
				plan.targetColIdx = make([]int, len(wCols))
				copy(plan.targetColIdx, wCols)
			} else {
				plan.targetColIdx = make([]int, len(wc.InsertColumns))
				seen := make(map[int]bool, len(wc.InsertColumns))
				for i, cname := range wc.InsertColumns {
					cLow := strings.ToLower(cname)
					ci, ok := ts.ColIndex[cLow]
					if !ok {
						if !ts.WithoutRowID && isRowIDPseudoCol(cLow) {
							if plan.explicitRowIDSlot >= 0 || (ts.RowIDColIdx >= 0 && seen[ts.RowIDColIdx]) {
								return nil, fmt.Errorf("%w: duplicate rowid column %s in MERGE INSERT", ErrSyntax, cname)
							}
							plan.explicitRowIDSlot = i
							plan.targetColIdx[i] = -1
							continue
						}
						return nil, fmt.Errorf("%w: %s", ErrNoSuchColumn, cname)
					}
					if ts.Columns[ci].IsGenerated {
						return nil, fmt.Errorf("%w: cannot INSERT into generated column %q", ErrConstraint, ts.Columns[ci].Name)
					}
					if seen[ci] || (ci == ts.RowIDColIdx && plan.explicitRowIDSlot >= 0) {
						return nil, fmt.Errorf("%w: duplicate column %s in MERGE INSERT", ErrSyntax, cname)
					}
					seen[ci] = true
					plan.targetColIdx[i] = ci
				}
			}
			if !wc.DefaultValues && len(wc.InsertValues) != len(plan.targetColIdx) {
				return nil, fmt.Errorf("%w: MERGE INSERT has %d values for %d target columns",
					ErrSyntax, len(wc.InsertValues), len(plan.targetColIdx))
			}
			clauseInsertPlans[ciIdx] = plan
		}
	}

	var cteScope map[string]*materializedCTE
	if stmt.With != nil {
		var err error
		cteScope, err = e.materializeWithClause(ctx, stmt.With, params, nil)
		if err != nil {
			return nil, err
		}
	}

	// Load source relation rows.
	sBind, srcSlices, err := e.loadTableRef(ctx, nil, stmt.Using, nil, nil, params, cteScope)
	if err != nil {
		return nil, err
	}
	if len(stmt.UsingColumnRename) > 0 {
		if len(stmt.UsingColumnRename) != len(sBind.colNames) {
			return nil, fmt.Errorf("%w: USING column alias list has %d columns, source has %d",
				ErrSyntax, len(stmt.UsingColumnRename), len(sBind.colNames))
		}
		newNames := make([]string, len(stmt.UsingColumnRename))
		newIdx := make(map[string]int, len(stmt.UsingColumnRename))
		for i, c := range stmt.UsingColumnRename {
			newNames[i] = c
			newIdx[strings.ToLower(c)] = i
		}
		sBind.colNames = newNames
		sBind.colIndex = newIdx
	}

	// Snapshot pre-merge target rows so newly inserted/updated rows in this MERGE do not self-match.
	var targetSlices []rowSlice
	if ts.WithoutRowID {
		targetSlices, err = targetEng.scanWithoutRowIDTableWithFilterHinted(ctx, ts, stmt.Alias, nil, params, cteScope, indexHintSpec{})
	} else {
		targetSlices, err = targetEng.scanSingleTableWithFilterHinted(ctx, ts, stmt.Alias, nil, params, cteScope, nil, indexHintSpec{})
	}
	if err != nil {
		return nil, err
	}

	tColNames := make([]string, len(ts.Columns))
	for i, c := range ts.Columns {
		tColNames[i] = c.Name
	}
	tBind := tableBinding{
		schema:     ts,
		schemaName: targetSchName,
		tableName:  ts.Name,
		alias:      stmt.Alias,
		colNames:   tColNames,
		colIndex:   ts.ColIndex,
	}
	bindings := []tableBinding{tBind, sBind}

	nullTargetSlice := rowSlice{
		isNullRow: true,
		values:    make([]Value, len(ts.Columns)),
	}
	for i := range nullTargetSlice.values {
		nullTargetSlice.values[i] = NullValue()
	}
	nullSourceSlice := rowSlice{
		isNullRow: true,
		values:    make([]Value, len(sBind.colNames)),
	}
	for i := range nullSourceSlice.values {
		nullSourceSlice.values[i] = NullValue()
	}

	// Build optional in-memory hash index over target snapshot rows when ON contains equi-join conjuncts
	// and target columns do not use custom collations (e.g. NOCASE/RTRIM).
	equiPairs := extractMergeEquiJoinPairs(stmt.On, tBind, sBind)
	for _, ep := range equiPairs {
		if ep.targetColIdx >= 0 && ep.targetColIdx < len(ts.Columns) {
			coll := strings.ToUpper(ts.Columns[ep.targetColIdx].Collation)
			if coll != "" && coll != "BINARY" {
				equiPairs = nil
				break
			}
		}
	}

	var targetHash map[string][]int
	var keyScratch []byte
	if len(equiPairs) > 0 && len(targetSlices) > 0 {
		targetHash = make(map[string][]int, len(targetSlices))
		for tIdx := range targetSlices {
			keyScratch = keyScratch[:0]
			allNonNull := true
			for _, ep := range equiPairs {
				var v Value
				if ep.targetColIdx < len(targetSlices[tIdx].values) {
					v = targetSlices[tIdx].values[ep.targetColIdx]
				} else {
					v = NullValue()
				}
				var ok bool
				keyScratch, ok = appendCanonicalHashKeyValue(keyScratch, v)
				if !ok {
					allNonNull = false
					break
				}
			}
			if allNonNull {
				k := string(keyScratch)
				targetHash[k] = append(targetHash[k], tIdx)
			}
		}
	}

	ec := &evalContext{
		ctx:      ctx,
		engine:   e,
		params:   params,
		bindings: bindings,
		cteScope: cteScope,
	}
	defaultEC := &evalContext{
		ctx:    ctx,
		engine: targetEng,
		params: params,
	}

	var retCols []string
	var retRows [][]Value
	if len(stmt.Returning) > 0 {
		retCols = buildUpdateFromReturningHeader(ts, stmt.Alias, bindings, stmt.Returning)
	}

	targetMatchedAnySource := make([]bool, len(targetSlices))
	targetAffected := make([]bool, len(targetSlices))

	root := e.rootCoordinator()
	lastID := root.getLastInsertID()
	var affected int64

	execMatchedUpdateOrDelete := func(tIdx int, sRow rowSlice, ciIdx int, wc MergeWhenClause) error {
		if targetAffected[tIdx] {
			return fmt.Errorf("%w: MERGE command cannot affect row a second time", ErrConstraint)
		}
		targetAffected[tIdx] = true
		tRow := targetSlices[tIdx]
		joined := &evalRow{slices: []rowSlice{tRow, sRow}}

		switch wc.Action {
		case MergeActionUpdate:
			ec.row = joined
			modCols := clauseModCols[ciIdx]
			if ts.WithoutRowID {
				oldPK := extractPKValues(ts, tRow.values)
				newVals, err := targetEng.evalWithoutRowIDAssignments(ec, ts, tRow.values, wc.Assignments)
				if err != nil {
					return err
				}
				scope := &triggerRowScope{
					withoutRowID: true,
					hasOld:       true,
					oldCols:      buildTriggerColMap(ts.Columns, tRow.values),
					hasNew:       true,
					newCols:      buildTriggerColMap(ts.Columns, newVals),
				}
				skipped, err := targetEng.fireRowTriggers(ctx, ts.Name, TriggerBefore, TriggerUpdate, modCols, scope)
				if err != nil {
					return err
				}
				if skipped {
					return nil
				}
				if err := targetEng.updateWithoutRowIDSingleRowWithDepth(ctx, ts, oldPK, tRow.values, newVals, params, 0); err != nil {
					return err
				}
				affected++
				if _, err := targetEng.fireRowTriggers(ctx, ts.Name, TriggerAfter, TriggerUpdate, modCols, scope); err != nil {
					return err
				}
				if len(stmt.Returning) > 0 {
					rRow, err := e.evalUpdateFromReturningRow(ctx, ts, stmt.Alias, bindings, joined, 0, newVals, stmt.Returning, params, cteScope)
					if err != nil {
						return err
					}
					retRows = append(retRows, rRow)
				}
				return nil
			}

			newRowID, newVals, err := targetEng.evalRowAssignments(ec, ts, tRow.rowid, tRow.values, wc.Assignments)
			if err != nil {
				return err
			}
			scope := &triggerRowScope{
				hasOld:      true,
				oldRowID:    tRow.rowid,
				hasOldRowID: true,
				oldCols:     buildTriggerColMap(ts.Columns, tRow.values),
				hasNew:      true,
				newRowID:    newRowID,
				hasNewRowID: true,
				newCols:     buildTriggerColMap(ts.Columns, newVals),
			}
			skipped, err := targetEng.fireRowTriggers(ctx, ts.Name, TriggerBefore, TriggerUpdate, modCols, scope)
			if err != nil {
				return err
			}
			if skipped {
				return nil
			}
			if err := targetEng.updateSingleRowWithDepth(ctx, ts, tRow.rowid, tRow.values, newRowID, newVals, params, 0); err != nil {
				return err
			}
			affected++
			if _, err := targetEng.fireRowTriggers(ctx, ts.Name, TriggerAfter, TriggerUpdate, modCols, scope); err != nil {
				return err
			}
			if len(stmt.Returning) > 0 {
				rRow, err := e.evalUpdateFromReturningRow(ctx, ts, stmt.Alias, bindings, joined, newRowID, newVals, stmt.Returning, params, cteScope)
				if err != nil {
					return err
				}
				retRows = append(retRows, rRow)
			}
			return nil

		case MergeActionDelete:
			if ts.WithoutRowID {
				oldPK := extractPKValues(ts, tRow.values)
				scope := &triggerRowScope{
					withoutRowID: true,
					hasOld:       true,
					oldCols:      buildTriggerColMap(ts.Columns, tRow.values),
				}
				skipped, err := targetEng.fireRowTriggers(ctx, ts.Name, TriggerBefore, TriggerDelete, nil, scope)
				if err != nil {
					return err
				}
				if skipped {
					return nil
				}
				if len(stmt.Returning) > 0 {
					rRow, err := e.evalUpdateFromReturningRow(ctx, ts, stmt.Alias, bindings, joined, 0, tRow.values, stmt.Returning, params, cteScope)
					if err != nil {
						return err
					}
					retRows = append(retRows, rRow)
				}
				if err := targetEng.deleteWithoutRowIDSingleRowWithDepth(ctx, ts, oldPK, tRow.values, params, 0); err != nil {
					return err
				}
				affected++
				if _, err := targetEng.fireRowTriggers(ctx, ts.Name, TriggerAfter, TriggerDelete, nil, scope); err != nil {
					return err
				}
				return nil
			}

			scope := &triggerRowScope{
				hasOld:      true,
				oldRowID:    tRow.rowid,
				hasOldRowID: true,
				oldCols:     buildTriggerColMap(ts.Columns, tRow.values),
			}
			skipped, err := targetEng.fireRowTriggers(ctx, ts.Name, TriggerBefore, TriggerDelete, nil, scope)
			if err != nil {
				return err
			}
			if skipped {
				return nil
			}
			if len(stmt.Returning) > 0 {
				rRow, err := e.evalUpdateFromReturningRow(ctx, ts, stmt.Alias, bindings, joined, tRow.rowid, tRow.values, stmt.Returning, params, cteScope)
				if err != nil {
					return err
				}
				retRows = append(retRows, rRow)
			}
			if err := targetEng.deleteSingleRowWithDepth(ctx, ts, tRow.rowid, tRow.values, params, 0); err != nil {
				return err
			}
			affected++
			if _, err := targetEng.fireRowTriggers(ctx, ts.Name, TriggerAfter, TriggerDelete, nil, scope); err != nil {
				return err
			}
			return nil
		}
		return nil
	}

	execNotMatchedInsert := func(sRow rowSlice, ciIdx int, wc MergeWhenClause) error {
		joined := &evalRow{slices: []rowSlice{nullTargetSlice, sRow}}
		ec.row = joined
		plan := clauseInsertPlans[ciIdx]

		logicalVals := make([]Value, len(ts.Columns))
		supplied := make([]bool, len(ts.Columns))
		var explicitPseudoRowID Value
		hasExplicitPseudoRowID := false

		if !wc.DefaultValues {
			for i, ex := range wc.InsertValues {
				v, err := evalExpr(ec, ex)
				if err != nil {
					return err
				}
				ci := plan.targetColIdx[i]
				if ci < 0 {
					explicitPseudoRowID = v
					hasExplicitPseudoRowID = true
					continue
				}
				logicalVals[ci] = v
				supplied[ci] = true
			}
		}

		for i, col := range ts.Columns {
			if col.IsGenerated {
				continue
			}
			if !supplied[i] {
				if col.HasDefault && col.DefaultExpr != nil {
					dv, err := evalExpr(defaultEC, col.DefaultExpr)
					if err != nil {
						return err
					}
					logicalVals[i] = dv
				} else {
					logicalVals[i] = NullValue()
				}
			}
		}

		if ts.WithoutRowID {
			for i, col := range ts.Columns {
				if col.IsGenerated {
					continue
				}
				logicalVals[i] = applyColumnValueAffinity(col, logicalVals[i])
			}
			if err := targetEng.computeAllGeneratedColumns(ctx, ts, 0, false, logicalVals); err != nil {
				return err
			}
			beforeScope := &triggerRowScope{
				withoutRowID: true,
				hasNew:       true,
				newCols:      buildTriggerColMap(ts.Columns, logicalVals),
			}
			skipped, err := targetEng.fireRowTriggers(ctx, ts.Name, TriggerBefore, TriggerInsert, nil, beforeScope)
			if err != nil {
				return err
			}
			if skipped {
				return nil
			}
			if err := validateStrictRowTypes(ts, logicalVals); err != nil {
				return err
			}
			if err := validateWithoutRowIDPKNotNull(ts, logicalVals); err != nil {
				return err
			}
			conflict, err := targetEng.findWithoutRowIDUniquenessConflict(ts, logicalVals, nil)
			if err != nil {
				return err
			}
			if conflict != nil {
				return fmt.Errorf("%w: UNIQUE constraint failed: %s", ErrConstraint, conflict.summary)
			}
			if err := targetEng.validateRowConstraints(ctx, ts, 0, logicalVals, params); err != nil {
				return err
			}

			targetEng.recordSessionBaselineInsert(ts, logicalVals)
			clusteredRec := encodeClusteredRow(ts, logicalVals)
			if err := targetEng.pager.insertIndexKeyCount(ts.RootPage, clusteredRec, len(ts.PKColIndices), ts.PKDesc); err != nil {
				return err
			}
			for _, idx := range ts.Indexes {
				if err := withoutRowIDSecondaryInsert(targetEng.pager, ts, idx, logicalVals); err != nil {
					return err
				}
			}
			if err := targetEng.validateChildForeignKeys(ts, logicalVals); err != nil {
				return err
			}
			affected++
			afterScope := &triggerRowScope{
				withoutRowID: true,
				hasNew:       true,
				newCols:      buildTriggerColMap(ts.Columns, logicalVals),
			}
			if _, err := targetEng.fireRowTriggers(ctx, ts.Name, TriggerAfter, TriggerInsert, nil, afterScope); err != nil {
				return err
			}
			if len(stmt.Returning) > 0 {
				rRow, err := e.evalUpdateFromReturningRow(ctx, ts, stmt.Alias, bindings, joined, 0, logicalVals, stmt.Returning, params, cteScope)
				if err != nil {
					return err
				}
				retRows = append(retRows, rRow)
			}
			return nil
		}

		// Rowid-backed target insert
		var rowid int64
		explicitRowID := false
		if hasExplicitPseudoRowID && !explicitPseudoRowID.IsNull() {
			coerced := ApplyAffinity(explicitPseudoRowID, AffinityInteger)
			if coerced.Kind() != KindInt64 {
				return strictRowIDMismatchErr(ts, ts.RowIDColIdx, explicitPseudoRowID, "rowid must be integer")
			}
			rowid = coerced.Int64()
			if ts.RowIDColIdx >= 0 {
				logicalVals[ts.RowIDColIdx] = IntValue(rowid)
			}
			explicitRowID = true
		} else if ts.RowIDColIdx >= 0 && !logicalVals[ts.RowIDColIdx].IsNull() {
			coerced := ApplyAffinity(logicalVals[ts.RowIDColIdx], AffinityInteger)
			if coerced.Kind() != KindInt64 {
				return strictRowIDMismatchErr(ts, ts.RowIDColIdx, logicalVals[ts.RowIDColIdx], "INTEGER PRIMARY KEY must be integer")
			}
			rowid = coerced.Int64()
			logicalVals[ts.RowIDColIdx] = IntValue(rowid)
			explicitRowID = true
		} else {
			rowid, err = targetEng.nextAutoRowID(ts)
			if err != nil {
				return err
			}
			if ts.RowIDColIdx >= 0 {
				logicalVals[ts.RowIDColIdx] = IntValue(rowid)
			}
		}

		for i, col := range ts.Columns {
			if i == ts.RowIDColIdx || col.IsGenerated {
				continue
			}
			logicalVals[i] = applyColumnValueAffinity(col, logicalVals[i])
		}
		if err := targetEng.computeAllGeneratedColumns(ctx, ts, rowid, true, logicalVals); err != nil {
			return err
		}

		beforeScope := &triggerRowScope{
			hasNew:      true,
			newRowID:    rowid,
			hasNewRowID: explicitRowID,
			newCols:     buildTriggerColMap(ts.Columns, logicalVals),
		}
		skipped, err := targetEng.fireRowTriggers(ctx, ts.Name, TriggerBefore, TriggerInsert, nil, beforeScope)
		if err != nil {
			return err
		}
		if skipped {
			return nil
		}

		if !explicitRowID {
			if _, existsNow, err := targetEng.pager.tableGet(ts.RootPage, rowid); err == nil && existsNow {
				rowid, err = targetEng.nextAutoRowID(ts)
				if err != nil {
					return err
				}
				if ts.RowIDColIdx >= 0 {
					logicalVals[ts.RowIDColIdx] = IntValue(rowid)
					if err := targetEng.computeAllGeneratedColumns(ctx, ts, rowid, true, logicalVals); err != nil {
						return err
					}
				}
			}
		}

		if err := validateStrictRowTypes(ts, logicalVals); err != nil {
			return err
		}
		conflict, err := targetEng.findUniquenessConflict(ts, rowid, explicitRowID, logicalVals, -1<<63)
		if err != nil {
			return err
		}
		if conflict != nil {
			return fmt.Errorf("%w: UNIQUE constraint failed: %s", ErrConstraint, conflict.summary)
		}
		if err := targetEng.validateRowConstraints(ctx, ts, rowid, logicalVals, params); err != nil {
			return err
		}

		targetEng.recordSessionBaselineInsert(ts, logicalVals)
		if _, err := targetEng.pager.tableInsert(ts.RootPage, rowid, encodeTableRow(ts, logicalVals), false); err != nil {
			return err
		}
		for _, idx := range ts.Indexes {
			matched, err := indexRowMatchesWhere(ts, idx, rowid, true, logicalVals)
			if err != nil {
				return err
			}
			if !matched {
				continue
			}
			keys, err := evalIndexKeyCols(ts, idx, rowid, true, logicalVals)
			if err != nil {
				return err
			}
			if err := targetEng.pager.indexInsert(idx.RootPage, keys, rowid, idx.Unique, idx.Desc, idx.Name); err != nil {
				return err
			}
		}
		if err := targetEng.validateChildForeignKeys(ts, logicalVals); err != nil {
			return err
		}
		if ts.AutoIncrement {
			if err := targetEng.updateSqliteSequence(ts.Name, rowid); err != nil {
				return err
			}
		}

		lastID = rowid
		targetEng.setLastInsertID(rowid)
		root.setLastInsertID(rowid)
		affected++

		afterScope := &triggerRowScope{
			hasNew:      true,
			newRowID:    rowid,
			hasNewRowID: true,
			newCols:     buildTriggerColMap(ts.Columns, logicalVals),
		}
		if _, err := targetEng.fireRowTriggers(ctx, ts.Name, TriggerAfter, TriggerInsert, nil, afterScope); err != nil {
			return err
		}
		if len(stmt.Returning) > 0 {
			rRow, err := e.evalUpdateFromReturningRow(ctx, ts, stmt.Alias, bindings, joined, rowid, logicalVals, stmt.Returning, params, cteScope)
			if err != nil {
				return err
			}
			retRows = append(retRows, rRow)
		}
		return nil
	}

	var matchedIdxs []int
	evalRowPair := &evalRow{slices: make([]rowSlice, 2)}

	for _, sRow := range srcSlices {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		matchedIdxs = matchedIdxs[:0]

		if targetHash != nil {
			keyScratch = keyScratch[:0]
			allNonNull := true
			for _, ep := range equiPairs {
				var v Value
				if ep.sourceColIdx < len(sRow.values) {
					v = sRow.values[ep.sourceColIdx]
				} else {
					v = NullValue()
				}
				var ok bool
				keyScratch, ok = appendCanonicalHashKeyValue(keyScratch, v)
				if !ok {
					allNonNull = false
					break
				}
			}
			if allNonNull {
				cands := targetHash[string(keyScratch)]
				for _, tIdx := range cands {
					evalRowPair.slices[0] = targetSlices[tIdx]
					evalRowPair.slices[1] = sRow
					ec.row = evalRowPair
					onVal, err := evalExpr(ec, stmt.On)
					if err != nil {
						return nil, err
					}
					if isTruthyWhere(onVal) {
						matchedIdxs = append(matchedIdxs, tIdx)
					}
				}
			}
		} else {
			for tIdx := range targetSlices {
				evalRowPair.slices[0] = targetSlices[tIdx]
				evalRowPair.slices[1] = sRow
				ec.row = evalRowPair
				onVal, err := evalExpr(ec, stmt.On)
				if err != nil {
					return nil, err
				}
				if isTruthyWhere(onVal) {
					matchedIdxs = append(matchedIdxs, tIdx)
				}
			}
		}

		if len(matchedIdxs) == 0 {
			// Evaluate WHEN NOT MATCHED [BY TARGET] clauses in lexical order.
			evalRowPair.slices[0] = nullTargetSlice
			evalRowPair.slices[1] = sRow
			for ciIdx, wc := range stmt.WhenClauses {
				if wc.MatchKind != MergeWhenNotMatchedByTarget {
					continue
				}
				if wc.AndCond != nil {
					ec.row = evalRowPair
					cv, err := evalExpr(ec, wc.AndCond)
					if err != nil {
						return nil, err
					}
					if !isTruthyWhere(cv) {
						continue
					}
				}
				if wc.Action == MergeActionInsert {
					if err := execNotMatchedInsert(sRow, ciIdx, wc); err != nil {
						return nil, err
					}
				}
				break
			}
			continue
		}

		// Source row matched >= 1 target row(s): evaluate WHEN MATCHED clauses for each matched target row.
		for _, tIdx := range matchedIdxs {
			targetMatchedAnySource[tIdx] = true
			evalRowPair.slices[0] = targetSlices[tIdx]
			evalRowPair.slices[1] = sRow
			for ciIdx, wc := range stmt.WhenClauses {
				if wc.MatchKind != MergeWhenMatched {
					continue
				}
				if wc.AndCond != nil {
					ec.row = evalRowPair
					cv, err := evalExpr(ec, wc.AndCond)
					if err != nil {
						return nil, err
					}
					if !isTruthyWhere(cv) {
						continue
					}
				}
				if wc.Action != MergeActionDoNothing {
					if err := execMatchedUpdateOrDelete(tIdx, sRow, ciIdx, wc); err != nil {
						return nil, err
					}
				}
				break
			}
		}
	}

	// Optional WHEN NOT MATCHED BY SOURCE clauses for target rows that matched 0 source rows.
	hasNotMatchedBySource := false
	for _, wc := range stmt.WhenClauses {
		if wc.MatchKind == MergeWhenNotMatchedBySource {
			hasNotMatchedBySource = true
			break
		}
	}
	if hasNotMatchedBySource {
		for tIdx := range targetSlices {
			if targetMatchedAnySource[tIdx] {
				continue
			}
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			evalRowPair.slices[0] = targetSlices[tIdx]
			evalRowPair.slices[1] = nullSourceSlice
			for ciIdx, wc := range stmt.WhenClauses {
				if wc.MatchKind != MergeWhenNotMatchedBySource {
					continue
				}
				if wc.AndCond != nil {
					ec.row = evalRowPair
					cv, err := evalExpr(ec, wc.AndCond)
					if err != nil {
						return nil, err
					}
					if !isTruthyWhere(cv) {
						continue
					}
				}
				if wc.Action != MergeActionDoNothing {
					if err := execMatchedUpdateOrDelete(tIdx, nullSourceSlice, ciIdx, wc); err != nil {
						return nil, err
					}
				}
				break
			}
		}
	}

	if affected > 0 && (strings.EqualFold(ts.Name, "sqlite_stat1") || strings.EqualFold(ts.Name, "sqlite_stat4")) {
		_ = targetEng.bumpCookieAndReloadCatalog()
	}
	targetEng.setLastChanges(affected)
	root.setLastChanges(affected)
	return &QueryResult{
		Columns:  retCols,
		Rows:     retRows,
		LastID:   lastID,
		Affected: affected,
	}, nil
}

// ============================================================================
// 2. Adaptive Morsel-Driven Parallel Scan & Hash-Aggregate Executor
//    (Leis et al., SIGMOD 2014)
// ============================================================================

// MorselParallelConfig configures morsel-driven work-stealing parallel scan & hash aggregation.
type MorselParallelConfig struct {
	Table           string   `json:"table"`
	GroupColumns    []string `json:"group_columns"`
	MorselSize      int      `json:"morsel_size"`
	Workers         int      `json:"workers"`
	SkipParityCheck bool     `json:"skip_parity_check,omitempty"`
}

// MorselAggSpec specifies a parallel aggregate function ("SUM", "COUNT", "MIN", "MAX") over Column.
type MorselAggSpec struct {
	Op     string `json:"op"`     // "SUM", "COUNT", "MIN", "MAX"
	Column string `json:"column"` // "*" or "" allowed for COUNT(*)
	Alias  string `json:"alias,omitempty"`
}

// MorselAggResult holds the merged canonical group-by output and execution telemetry.
type MorselAggResult struct {
	Columns          []string  `json:"columns"`
	Rows             [][]Value `json:"rows"`
	GroupCount       int       `json:"group_count"`
	RowsScanned      int64     `json:"rows_scanned"`
	MorselCount      int       `json:"morsel_count"`
	WorkersUsed      int       `json:"workers_used"`
	MorselsPerWorker []int64   `json:"morsels_per_worker"`
	ParityVerified   bool      `json:"parity_verified"`
}

type morselOpKind uint8

const (
	morselOpCountStar morselOpKind = iota + 1
	morselOpCountCol
	morselOpSum
	morselOpMin
	morselOpMax
)

type resolvedMorselAgg struct {
	kind   morselOpKind
	colIdx int // index into projected morsel columns (-1 for COUNT(*))
	alias  string
}

type morselAggCell struct {
	count    int64
	hasFloat bool
	intSum   int64
	fltSum   float64
	hasMin   bool
	minVal   Value
	hasMax   bool
	maxVal   Value
}

func (c *morselAggCell) addInt64(op morselOpKind, v int64) {
	switch op {
	case morselOpCountStar, morselOpCountCol:
		c.count++
	case morselOpSum:
		c.count++
		if !c.hasFloat {
			next, overflow := addInt64Checked(c.intSum, v)
			if overflow {
				c.hasFloat = true
				c.fltSum = float64(c.intSum) + float64(v)
			} else {
				c.intSum = next
			}
		} else {
			c.fltSum += float64(v)
		}
	case morselOpMin:
		iv := IntValue(v)
		if !c.hasMin || CompareValues(iv, c.minVal) < 0 {
			c.minVal = iv
			c.hasMin = true
		}
	case morselOpMax:
		iv := IntValue(v)
		if !c.hasMax || CompareValues(iv, c.maxVal) > 0 {
			c.maxVal = iv
			c.hasMax = true
		}
	}
}

func (c *morselAggCell) addFloat64(op morselOpKind, v float64) {
	switch op {
	case morselOpCountStar, morselOpCountCol:
		c.count++
	case morselOpSum:
		c.count++
		if !c.hasFloat {
			c.hasFloat = true
			c.fltSum = float64(c.intSum) + v
		} else {
			c.fltSum += v
		}
	case morselOpMin:
		fv := FloatValue(v)
		if !c.hasMin || CompareValues(fv, c.minVal) < 0 {
			c.minVal = fv
			c.hasMin = true
		}
	case morselOpMax:
		fv := FloatValue(v)
		if !c.hasMax || CompareValues(fv, c.maxVal) > 0 {
			c.maxVal = fv
			c.hasMax = true
		}
	}
}

func (c *morselAggCell) addValue(op morselOpKind, v Value) {
	if op == morselOpCountStar {
		c.count++
		return
	}
	if v.IsNull() {
		return
	}
	switch op {
	case morselOpCountCol:
		c.count++
	case morselOpSum:
		switch v.Kind() {
		case KindInt64:
			c.addInt64(morselOpSum, v.Int64())
		case KindFloat64:
			c.addFloat64(morselOpSum, v.Float64())
		default:
			c.count++
			coerced := ApplyAffinity(v, AffinityNumeric)
			if coerced.Kind() == KindInt64 {
				if !c.hasFloat {
					next, overflow := addInt64Checked(c.intSum, coerced.Int64())
					if overflow {
						c.hasFloat = true
						c.fltSum = float64(c.intSum) + float64(coerced.Int64())
					} else {
						c.intSum = next
					}
				} else {
					c.fltSum += float64(coerced.Int64())
				}
			} else if coerced.Kind() == KindFloat64 {
				if !c.hasFloat {
					c.hasFloat = true
					c.fltSum = float64(c.intSum) + coerced.Float64()
				} else {
					c.fltSum += coerced.Float64()
				}
			}
		}
	case morselOpMin:
		if !c.hasMin || CompareValues(v, c.minVal) < 0 {
			c.minVal = v
			c.hasMin = true
		}
	case morselOpMax:
		if !c.hasMax || CompareValues(v, c.maxVal) > 0 {
			c.maxVal = v
			c.hasMax = true
		}
	}
}

func (c *morselAggCell) mergeFrom(op morselOpKind, other *morselAggCell) {
	switch op {
	case morselOpCountStar, morselOpCountCol:
		c.count += other.count
	case morselOpSum:
		if other.count == 0 {
			return
		}
		if c.count == 0 {
			*c = *other
			return
		}
		c.count += other.count
		if !c.hasFloat && !other.hasFloat {
			next, overflow := addInt64Checked(c.intSum, other.intSum)
			if overflow {
				c.hasFloat = true
				c.fltSum = float64(c.intSum) + float64(other.intSum)
			} else {
				c.intSum = next
			}
		} else {
			lhs := c.fltSum
			if !c.hasFloat {
				lhs = float64(c.intSum)
			}
			rhs := other.fltSum
			if !other.hasFloat {
				rhs = float64(other.intSum)
			}
			c.hasFloat = true
			c.fltSum = lhs + rhs
		}
	case morselOpMin:
		if other.hasMin && (!c.hasMin || CompareValues(other.minVal, c.minVal) < 0) {
			c.minVal = other.minVal
			c.hasMin = true
		}
	case morselOpMax:
		if other.hasMax && (!c.hasMax || CompareValues(other.maxVal, c.maxVal) > 0) {
			c.maxVal = other.maxVal
			c.hasMax = true
		}
	}
}

func (c *morselAggCell) finalize(op morselOpKind) Value {
	switch op {
	case morselOpCountStar, morselOpCountCol:
		return IntValue(c.count)
	case morselOpSum:
		if c.count == 0 {
			return NullValue()
		}
		if c.hasFloat {
			return FloatValue(c.fltSum)
		}
		return IntValue(c.intSum)
	case morselOpMin:
		if !c.hasMin {
			return NullValue()
		}
		return c.minVal
	case morselOpMax:
		if !c.hasMax {
			return NullValue()
		}
		return c.maxVal
	default:
		return NullValue()
	}
}

func addInt64Checked(a, b int64) (int64, bool) {
	res := a + b
	if (b > 0 && res < a) || (b < 0 && res > a) {
		return 0, true
	}
	return res, false
}

type morselGroupBucket struct {
	keys  []Value
	cells []morselAggCell
}

func encodeGroupValueKey(buf []byte, v Value) []byte {
	if v.IsNull() {
		return append(buf, 0)
	}
	switch v.Kind() {
	case KindInt64:
		iv := v.Int64()
		fv := float64(iv)
		if int64(fv) == iv {
			if fv == 0 {
				fv = 0
			}
			buf = append(buf, 1)
			var b [8]byte
			binary.LittleEndian.PutUint64(b[:], math.Float64bits(fv))
			return append(buf, b[:]...)
		}
		buf = append(buf, 2)
		var b [8]byte
		binary.LittleEndian.PutUint64(b[:], uint64(iv))
		return append(buf, b[:]...)
	case KindFloat64:
		fv := v.Float64()
		if fv == 0 {
			fv = 0
		}
		buf = append(buf, 1)
		var b [8]byte
		binary.LittleEndian.PutUint64(b[:], math.Float64bits(fv))
		return append(buf, b[:]...)
	case KindText:
		s := v.Text()
		buf = append(buf, 3)
		var b [4]byte
		binary.LittleEndian.PutUint32(b[:], uint32(len(s)))
		buf = append(buf, b[:]...)
		return append(buf, s...)
	case KindBlob:
		bl := v.blob
		buf = append(buf, 4)
		var b [4]byte
		binary.LittleEndian.PutUint32(b[:], uint32(len(bl)))
		buf = append(buf, b[:]...)
		return append(buf, bl...)
	default:
		return append(buf, 0)
	}
}

func extractVectorValueAt(col *VectorColumn, r int) Value {
	if !col.IsValid(r) {
		return NullValue()
	}
	switch col.Kind {
	case VectorColInt64:
		return IntValue(col.Int64s[r])
	case VectorColFloat64:
		return FloatValue(col.Float64s[r])
	case VectorColString:
		return TextValue(col.Strings[r])
	default:
		return NullValue()
	}
}

// ExecuteMorselParallelScanAgg partitions `cfg.Table` into fixed-size morsels (`cfg.MorselSize`,
// default 1024), dispatches morsels across `cfg.Workers` bounded goroutines using an atomic
// work-stealing cursor + context cancellation, computes lock-free per-worker hash aggregates
// (SUM, COUNT, MIN, MAX over exact int64/float64/Value types), deterministically merges in
// canonical group-key order, and verifies parity against SQL GROUP BY (unless SkipParityCheck is set).
func ExecuteMorselParallelScanAgg(
	ctx context.Context,
	eng *Engine,
	cfg MorselParallelConfig,
	aggs []MorselAggSpec,
) (*MorselAggResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if eng == nil {
		return nil, fmt.Errorf("sqlite: nil engine in ExecuteMorselParallelScanAgg")
	}
	tbl := strings.TrimSpace(cfg.Table)
	if tbl == "" {
		return nil, fmt.Errorf("%w: empty table name in MorselParallelConfig", ErrSyntax)
	}
	if len(aggs) == 0 && len(cfg.GroupColumns) == 0 {
		return nil, fmt.Errorf("%w: MorselParallelScanAgg requires at least one group column or aggregate", ErrSyntax)
	}

	morselSize := cfg.MorselSize
	if morselSize <= 0 {
		morselSize = DefaultVectorBatchSize
	}
	workers := cfg.Workers
	if workers <= 0 {
		workers = runtime.GOMAXPROCS(0)
		if workers <= 0 {
			workers = 1
		}
	}

	// Build deduplicated projected column list covering group columns + aggregate columns.
	projCols := make([]string, 0, len(cfg.GroupColumns)+len(aggs))
	colPos := make(map[string]int, len(cfg.GroupColumns)+len(aggs))
	addProj := func(c string) int {
		low := strings.ToLower(strings.TrimSpace(c))
		if idx, exists := colPos[low]; exists {
			return idx
		}
		idx := len(projCols)
		projCols = append(projCols, strings.TrimSpace(c))
		colPos[low] = idx
		return idx
	}

	groupIdxs := make([]int, len(cfg.GroupColumns))
	for i, gc := range cfg.GroupColumns {
		if strings.TrimSpace(gc) == "" {
			return nil, fmt.Errorf("%w: empty group column name", ErrSyntax)
		}
		groupIdxs[i] = addProj(gc)
	}

	resolvedAggs := make([]resolvedMorselAgg, len(aggs))
	for i, ag := range aggs {
		opUp := strings.ToUpper(strings.TrimSpace(ag.Op))
		colTrim := strings.TrimSpace(ag.Column)
		alias := strings.TrimSpace(ag.Alias)
		switch opUp {
		case "COUNT":
			if colTrim == "" || colTrim == "*" {
				if alias == "" {
					alias = "COUNT(*)"
				}
				resolvedAggs[i] = resolvedMorselAgg{kind: morselOpCountStar, colIdx: -1, alias: alias}
			} else {
				if alias == "" {
					alias = fmt.Sprintf("COUNT(%s)", colTrim)
				}
				resolvedAggs[i] = resolvedMorselAgg{kind: morselOpCountCol, colIdx: addProj(colTrim), alias: alias}
			}
		case "SUM":
			if colTrim == "" || colTrim == "*" {
				return nil, fmt.Errorf("%w: SUM requires a column name", ErrSyntax)
			}
			if alias == "" {
				alias = fmt.Sprintf("SUM(%s)", colTrim)
			}
			resolvedAggs[i] = resolvedMorselAgg{kind: morselOpSum, colIdx: addProj(colTrim), alias: alias}
		case "MIN":
			if colTrim == "" || colTrim == "*" {
				return nil, fmt.Errorf("%w: MIN requires a column name", ErrSyntax)
			}
			if alias == "" {
				alias = fmt.Sprintf("MIN(%s)", colTrim)
			}
			resolvedAggs[i] = resolvedMorselAgg{kind: morselOpMin, colIdx: addProj(colTrim), alias: alias}
		case "MAX":
			if colTrim == "" || colTrim == "*" {
				return nil, fmt.Errorf("%w: MAX requires a column name", ErrSyntax)
			}
			if alias == "" {
				alias = fmt.Sprintf("MAX(%s)", colTrim)
			}
			resolvedAggs[i] = resolvedMorselAgg{kind: morselOpMax, colIdx: addProj(colTrim), alias: alias}
		default:
			return nil, fmt.Errorf("%w: unsupported morsel aggregate op %q", ErrSyntax, ag.Op)
		}
	}

	// Fast path: lossless columnar B+Tree morsel scan via scanTableVectorizedInternal (strictLossless = true).
	var vecMorsels []*VectorizedBatch
	losslessOK := false
	if len(projCols) > 0 {
		vecMorsels, losslessOK = scanLosslessMorselBatches(ctx, eng, tbl, projCols, morselSize)
	} else {
		// Ungrouped COUNT(*) only: scan rowid pseudo-column or fall back cleanly.
		vecMorsels, losslessOK = scanLosslessMorselBatches(ctx, eng, tbl, nil, morselSize)
	}

	var res *MorselAggResult
	var err error
	if losslessOK {
		res, err = executeMorselWorkersOnVectorBatches(ctx, vecMorsels, cfg.GroupColumns, groupIdxs, resolvedAggs, workers)
	} else {
		// Dynamic SQLite storage-class fallback: partition exact decoded Value rows into morsels of size morselSize.
		rowMorsels, scanErr := scanDynamicRowMorsels(ctx, eng, tbl, projCols, morselSize)
		if scanErr != nil {
			return nil, scanErr
		}
		res, err = executeMorselWorkersOnRowChunks(ctx, rowMorsels, cfg.GroupColumns, groupIdxs, resolvedAggs, workers)
	}
	if err != nil {
		return nil, err
	}

	if !cfg.SkipParityCheck {
		if err := verifyMorselAggSQLParity(ctx, eng, tbl, cfg.GroupColumns, aggs, resolvedAggs, res); err != nil {
			return nil, err
		}
		res.ParityVerified = true
	}
	return res, nil
}

// ExecuteMorselParallelBatchesAgg runs the adaptive work-stealing morsel hash-aggregate executor
// directly over pre-materialized columnar VectorizedBatch morsels (ideal for in-memory analytics
// and pure parallel scaling benchmarks).
func ExecuteMorselParallelBatchesAgg(
	ctx context.Context,
	morsels []*VectorizedBatch,
	groupCols []string,
	aggs []MorselAggSpec,
	workers int,
) (*MorselAggResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if workers <= 0 {
		workers = runtime.GOMAXPROCS(0)
		if workers <= 0 {
			workers = 1
		}
	}
	if len(morsels) == 0 {
		outCols := make([]string, 0, len(groupCols)+len(aggs))
		outCols = append(outCols, groupCols...)
		for _, ag := range aggs {
			if ag.Alias != "" {
				outCols = append(outCols, ag.Alias)
			} else {
				outCols = append(outCols, fmt.Sprintf("%s(%s)", strings.ToUpper(ag.Op), ag.Column))
			}
		}
		return &MorselAggResult{Columns: outCols, WorkersUsed: workers}, nil
	}

	refBatch := morsels[0]
	groupIdxs := make([]int, len(groupCols))
	for i, gc := range groupCols {
		ci := refBatch.ColumnIndex(gc)
		if ci < 0 {
			return nil, fmt.Errorf("%w: %s", ErrNoSuchColumn, gc)
		}
		groupIdxs[i] = ci
	}
	resolvedAggs := make([]resolvedMorselAgg, len(aggs))
	for i, ag := range aggs {
		opUp := strings.ToUpper(strings.TrimSpace(ag.Op))
		colTrim := strings.TrimSpace(ag.Column)
		alias := strings.TrimSpace(ag.Alias)
		switch opUp {
		case "COUNT":
			if colTrim == "" || colTrim == "*" {
				if alias == "" {
					alias = "COUNT(*)"
				}
				resolvedAggs[i] = resolvedMorselAgg{kind: morselOpCountStar, colIdx: -1, alias: alias}
			} else {
				ci := refBatch.ColumnIndex(colTrim)
				if ci < 0 {
					return nil, fmt.Errorf("%w: %s", ErrNoSuchColumn, colTrim)
				}
				if alias == "" {
					alias = fmt.Sprintf("COUNT(%s)", colTrim)
				}
				resolvedAggs[i] = resolvedMorselAgg{kind: morselOpCountCol, colIdx: ci, alias: alias}
			}
		case "SUM", "MIN", "MAX":
			ci := refBatch.ColumnIndex(colTrim)
			if ci < 0 {
				return nil, fmt.Errorf("%w: %s", ErrNoSuchColumn, colTrim)
			}
			if alias == "" {
				alias = fmt.Sprintf("%s(%s)", opUp, colTrim)
			}
			var k morselOpKind
			switch opUp {
			case "SUM":
				k = morselOpSum
			case "MIN":
				k = morselOpMin
			case "MAX":
				k = morselOpMax
			}
			resolvedAggs[i] = resolvedMorselAgg{kind: k, colIdx: ci, alias: alias}
		default:
			return nil, fmt.Errorf("%w: unsupported morsel aggregate op %q", ErrSyntax, ag.Op)
		}
	}
	return executeMorselWorkersOnVectorBatches(ctx, morsels, groupCols, groupIdxs, resolvedAggs, workers)
}

func scanLosslessMorselBatches(
	ctx context.Context,
	eng *Engine,
	table string,
	projCols []string,
	morselSize int,
) ([]*VectorizedBatch, bool) {
	var batches []*VectorizedBatch
	runScan := func(target *Engine) error {
		relEng, _, err := target.resolveRelationEngine("", table)
		if err != nil {
			return err
		}
		return relEng.scanTableVectorizedInternal(ctx, table, projCols, nil, morselSize, false, true, func(b *VectorizedBatch) (bool, error) {
			batches = append(batches, b)
			return true, nil
		})
	}

	var err error
	if eng.pager != nil && eng.pager.isSnapshot {
		err = runScan(eng)
	} else if !eng.hasAttachedOrTemp() && !eng.explicitTx && len(eng.savepoints) == 0 {
		if readEng, release, ok, rerr := eng.tryAcquireWALReadSnapshot(); rerr == nil && ok {
			err = runScan(readEng)
			release()
		} else {
			alreadyOwned, aerr := eng.acquireForCaller(ctx, directCallerID)
			if aerr != nil {
				return nil, false
			}
			if !alreadyOwned {
				defer eng.finishForCaller(directCallerID)
			}
			err = runScan(eng)
		}
	} else {
		alreadyOwned, aerr := eng.acquireForCaller(ctx, directCallerID)
		if aerr != nil {
			return nil, false
		}
		if !alreadyOwned {
			defer eng.finishForCaller(directCallerID)
		}
		err = runScan(eng)
	}
	if err != nil {
		return nil, false
	}
	return batches, true
}

func scanDynamicRowMorsels(
	ctx context.Context,
	eng *Engine,
	table string,
	projCols []string,
	morselSize int,
) ([][][]Value, error) {
	var selectList string
	if len(projCols) == 0 {
		selectList = "1"
	} else {
		quoted := make([]string, len(projCols))
		for i, c := range projCols {
			quoted[i] = quoteSQLIdent(c)
		}
		selectList = strings.Join(quoted, ", ")
	}
	sqlText := fmt.Sprintf("SELECT %s FROM %s", selectList, quoteSQLIdent(table))
	qr, err := eng.Query(ctx, sqlText)
	if err != nil {
		return nil, err
	}
	var morsels [][][]Value
	for i := 0; i < len(qr.Rows); i += morselSize {
		end := i + morselSize
		if end > len(qr.Rows) {
			end = len(qr.Rows)
		}
		morsels = append(morsels, qr.Rows[i:end])
	}
	return morsels, nil
}

func executeMorselWorkersOnVectorBatches(
	ctx context.Context,
	morsels []*VectorizedBatch,
	groupCols []string,
	groupIdxs []int,
	aggs []resolvedMorselAgg,
	workers int,
) (*MorselAggResult, error) {
	numMorsels := len(morsels)
	effWorkers := workers
	if numMorsels > 0 && effWorkers > numMorsels {
		effWorkers = numMorsels
	}
	if effWorkers < 1 {
		effWorkers = 1
	}

	var cursor atomic.Int64
	var rowsScanned atomic.Int64
	workerMaps := make([]map[string]*morselGroupBucket, effWorkers)
	morselsClaimed := make([]int64, effWorkers)

	var firstErr error
	var errOnce sync.Once
	var wg sync.WaitGroup

	for w := 0; w < effWorkers; w++ {
		workerID := w
		wg.Add(1)
		go func() {
			defer wg.Done()
			localMap := make(map[string]*morselGroupBucket, 64)
			var keyScratch []byte
			var claimed int64
			var localRows int64

			for {
				if err := ctx.Err(); err != nil {
					errOnce.Do(func() { firstErr = err })
					return
				}
				mIdx := int(cursor.Add(1) - 1)
				if mIdx >= numMorsels {
					break
				}
				b := morsels[mIdx]
				if b == nil || b.RowCount == 0 {
					continue
				}
				claimed++
				localRows += int64(b.RowCount)

				if len(groupIdxs) == 0 {
					bkt, ok := localMap[""]
					if !ok {
						bkt = &morselGroupBucket{cells: make([]morselAggCell, len(aggs))}
						localMap[""] = bkt
					}
					accumulateBatchAllRows(b, aggs, bkt.cells)
					continue
				}

				for r := 0; r < b.RowCount; r++ {
					keyScratch = keyScratch[:0]
					for _, gi := range groupIdxs {
						gv := extractVectorValueAt(&b.Columns[gi], r)
						keyScratch = encodeGroupValueKey(keyScratch, gv)
					}
					bkt, ok := localMap[string(keyScratch)]
					if !ok {
						keys := make([]Value, len(groupIdxs))
						for kIdx, gi := range groupIdxs {
							keys[kIdx] = extractVectorValueAt(&b.Columns[gi], r)
						}
						bkt = &morselGroupBucket{
							keys:  keys,
							cells: make([]morselAggCell, len(aggs)),
						}
						localMap[string(keyScratch)] = bkt
					}
					for aIdx, spec := range aggs {
						if spec.kind == morselOpCountStar {
							bkt.cells[aIdx].count++
							continue
						}
						vc := &b.Columns[spec.colIdx]
						if !vc.IsValid(r) {
							continue
						}
						switch vc.Kind {
						case VectorColInt64:
							bkt.cells[aIdx].addInt64(spec.kind, vc.Int64s[r])
						case VectorColFloat64:
							bkt.cells[aIdx].addFloat64(spec.kind, vc.Float64s[r])
						default:
							bkt.cells[aIdx].addValue(spec.kind, TextValue(vc.Strings[r]))
						}
					}
				}
			}

			workerMaps[workerID] = localMap
			morselsClaimed[workerID] = claimed
			rowsScanned.Add(localRows)
		}()
	}

	wg.Wait()
	if firstErr != nil {
		return nil, firstErr
	}
	return finalizeMorselMerge(workerMaps, groupCols, aggs, rowsScanned.Load(), numMorsels, effWorkers, morselsClaimed), nil
}

func accumulateBatchAllRows(b *VectorizedBatch, aggs []resolvedMorselAgg, cells []morselAggCell) {
	n := b.RowCount
	for aIdx, spec := range aggs {
		if spec.kind == morselOpCountStar {
			cells[aIdx].count += int64(n)
			continue
		}
		vc := &b.Columns[spec.colIdx]
		if spec.kind == morselOpCountCol {
			cells[aIdx].count += int64(vc.ValidCount(n))
			continue
		}
		switch vc.Kind {
		case VectorColInt64:
			for r := 0; r < n; r++ {
				if vc.IsValid(r) {
					cells[aIdx].addInt64(spec.kind, vc.Int64s[r])
				}
			}
		case VectorColFloat64:
			for r := 0; r < n; r++ {
				if vc.IsValid(r) {
					cells[aIdx].addFloat64(spec.kind, vc.Float64s[r])
				}
			}
		default:
			for r := 0; r < n; r++ {
				if vc.IsValid(r) {
					cells[aIdx].addValue(spec.kind, TextValue(vc.Strings[r]))
				}
			}
		}
	}
}

func executeMorselWorkersOnRowChunks(
	ctx context.Context,
	morsels [][][]Value,
	groupCols []string,
	groupIdxs []int,
	aggs []resolvedMorselAgg,
	workers int,
) (*MorselAggResult, error) {
	numMorsels := len(morsels)
	effWorkers := workers
	if numMorsels > 0 && effWorkers > numMorsels {
		effWorkers = numMorsels
	}
	if effWorkers < 1 {
		effWorkers = 1
	}

	var cursor atomic.Int64
	var rowsScanned atomic.Int64
	workerMaps := make([]map[string]*morselGroupBucket, effWorkers)
	morselsClaimed := make([]int64, effWorkers)

	var firstErr error
	var errOnce sync.Once
	var wg sync.WaitGroup

	for w := 0; w < effWorkers; w++ {
		workerID := w
		wg.Add(1)
		go func() {
			defer wg.Done()
			localMap := make(map[string]*morselGroupBucket, 64)
			var keyScratch []byte
			var claimed int64
			var localRows int64

			for {
				if err := ctx.Err(); err != nil {
					errOnce.Do(func() { firstErr = err })
					return
				}
				mIdx := int(cursor.Add(1) - 1)
				if mIdx >= numMorsels {
					break
				}
				chunk := morsels[mIdx]
				claimed++
				localRows += int64(len(chunk))

				for _, row := range chunk {
					keyScratch = keyScratch[:0]
					for _, gi := range groupIdxs {
						keyScratch = encodeGroupValueKey(keyScratch, row[gi])
					}
					bkt, ok := localMap[string(keyScratch)]
					if !ok {
						keys := make([]Value, len(groupIdxs))
						for kIdx, gi := range groupIdxs {
							keys[kIdx] = row[gi]
						}
						bkt = &morselGroupBucket{
							keys:  keys,
							cells: make([]morselAggCell, len(aggs)),
						}
						localMap[string(keyScratch)] = bkt
					}
					for aIdx, spec := range aggs {
						if spec.kind == morselOpCountStar {
							bkt.cells[aIdx].count++
						} else {
							bkt.cells[aIdx].addValue(spec.kind, row[spec.colIdx])
						}
					}
				}
			}

			workerMaps[workerID] = localMap
			morselsClaimed[workerID] = claimed
			rowsScanned.Add(localRows)
		}()
	}

	wg.Wait()
	if firstErr != nil {
		return nil, firstErr
	}
	return finalizeMorselMerge(workerMaps, groupCols, aggs, rowsScanned.Load(), numMorsels, effWorkers, morselsClaimed), nil
}

func finalizeMorselMerge(
	workerMaps []map[string]*morselGroupBucket,
	groupCols []string,
	aggs []resolvedMorselAgg,
	totalRows int64,
	numMorsels int,
	effWorkers int,
	morselsClaimed []int64,
) *MorselAggResult {
	merged := make(map[string]*morselGroupBucket)
	for _, wm := range workerMaps {
		for k, bkt := range wm {
			dst, exists := merged[k]
			if !exists {
				cellsCopy := make([]morselAggCell, len(bkt.cells))
				copy(cellsCopy, bkt.cells)
				merged[k] = &morselGroupBucket{
					keys:  bkt.keys,
					cells: cellsCopy,
				}
				continue
			}
			for aIdx, spec := range aggs {
				dst.cells[aIdx].mergeFrom(spec.kind, &bkt.cells[aIdx])
			}
		}
	}

	// SQLite ungrouped aggregate on empty table emits 1 summary row (e.g. COUNT(*) = 0, SUM = NULL).
	if len(merged) == 0 && len(groupCols) == 0 && len(aggs) > 0 {
		merged[""] = &morselGroupBucket{
			cells: make([]morselAggCell, len(aggs)),
		}
	}

	groups := make([]*morselGroupBucket, 0, len(merged))
	for _, bkt := range merged {
		groups = append(groups, bkt)
	}

	// Canonical group-key order matching SQLite ORDER BY k1 ASC, k2 ASC, ...
	sort.Slice(groups, func(i, j int) bool {
		ka, kb := groups[i].keys, groups[j].keys
		for c := 0; c < len(ka) && c < len(kb); c++ {
			if cmp := CompareValues(ka[c], kb[c]); cmp != 0 {
				return cmp < 0
			}
		}
		return false
	})

	outCols := make([]string, 0, len(groupCols)+len(aggs))
	outCols = append(outCols, groupCols...)
	for _, spec := range aggs {
		outCols = append(outCols, spec.alias)
	}

	nCols := len(outCols)
	rows := make([][]Value, len(groups))
	if len(groups) > 0 && nCols > 0 {
		flat := make([]Value, len(groups)*nCols)
		for gIdx, g := range groups {
			r := flat[gIdx*nCols : (gIdx+1)*nCols]
			copy(r, g.keys)
			base := len(groupCols)
			for aIdx, spec := range aggs {
				r[base+aIdx] = g.cells[aIdx].finalize(spec.kind)
			}
			rows[gIdx] = r
		}
	}

	return &MorselAggResult{
		Columns:          outCols,
		Rows:             rows,
		GroupCount:       len(groups),
		RowsScanned:      totalRows,
		MorselCount:      numMorsels,
		WorkersUsed:      effWorkers,
		MorselsPerWorker: morselsClaimed,
	}
}

func quoteSQLIdent(ident string) string {
	return `"` + strings.ReplaceAll(ident, `"`, `""`) + `"`
}

func verifyMorselAggSQLParity(
	ctx context.Context,
	eng *Engine,
	table string,
	groupCols []string,
	rawAggs []MorselAggSpec,
	resolvedAggs []resolvedMorselAgg,
	got *MorselAggResult,
) error {
	var selectParts []string
	var groupParts []string
	var orderParts []string

	for i, gc := range groupCols {
		q := quoteSQLIdent(gc)
		selectParts = append(selectParts, q)
		groupParts = append(groupParts, q)
		orderParts = append(orderParts, fmt.Sprintf("%d ASC", i+1))
	}
	for i, ag := range rawAggs {
		switch resolvedAggs[i].kind {
		case morselOpCountStar:
			selectParts = append(selectParts, "COUNT(*)")
		case morselOpCountCol:
			selectParts = append(selectParts, fmt.Sprintf("COUNT(%s)", quoteSQLIdent(ag.Column)))
		case morselOpSum:
			selectParts = append(selectParts, fmt.Sprintf("SUM(%s)", quoteSQLIdent(ag.Column)))
		case morselOpMin:
			selectParts = append(selectParts, fmt.Sprintf("MIN(%s)", quoteSQLIdent(ag.Column)))
		case morselOpMax:
			selectParts = append(selectParts, fmt.Sprintf("MAX(%s)", quoteSQLIdent(ag.Column)))
		}
	}

	var sb strings.Builder
	sb.WriteString("SELECT ")
	sb.WriteString(strings.Join(selectParts, ", "))
	sb.WriteString(" FROM ")
	sb.WriteString(quoteSQLIdent(table))
	if len(groupParts) > 0 {
		sb.WriteString(" GROUP BY ")
		sb.WriteString(strings.Join(groupParts, ", "))
		sb.WriteString(" ORDER BY ")
		sb.WriteString(strings.Join(orderParts, ", "))
	}

	refQR, err := eng.Query(ctx, sb.String())
	if err != nil {
		return fmt.Errorf("sqlite: morsel parity SQL query failed: %w", err)
	}
	if len(refQR.Rows) != len(got.Rows) {
		return fmt.Errorf("sqlite: morsel parity row count mismatch: morsel=%d sql=%d", len(got.Rows), len(refQR.Rows))
	}
	for r := range got.Rows {
		if len(got.Rows[r]) != len(refQR.Rows[r]) {
			return fmt.Errorf("sqlite: morsel parity col count mismatch at row %d", r)
		}
		for c := range got.Rows[r] {
			gv := got.Rows[r][c]
			rv := refQR.Rows[r][c]
			if gv.Kind() == KindFloat64 && rv.Kind() == KindFloat64 {
				diff := math.Abs(gv.Float64() - rv.Float64())
				scale := math.Max(1.0, math.Abs(rv.Float64()))
				if diff > 1e-9*scale {
					return fmt.Errorf("sqlite: morsel parity float mismatch at (%d,%d): morsel=%v sql=%v", r, c, gv, rv)
				}
				continue
			}
			if CompareValues(gv, rv) != 0 || gv.IsNull() != rv.IsNull() {
				return fmt.Errorf("sqlite: morsel parity value mismatch at (%d,%d): morsel=%v sql=%v", r, c, gv, rv)
			}
		}
	}
	return nil
}

// ============================================================================
// 3. SQL/PGQ-Inspired Bounded Graph-Path MATCH Engine
// ============================================================================

// GraphEdgeSpec maps SQLite vertex and directed edge tables (e.g., interbank settlement
// obligations `(src_account, dst_account, amount_minor, fee_bps)`) into the PGQ engine.
type GraphEdgeSpec struct {
	VertexTable     string `json:"vertex_table,omitempty"`
	VertexIDColumn  string `json:"vertex_id_column,omitempty"`
	VertexWhere     string `json:"vertex_where,omitempty"`
	EdgeTable       string `json:"edge_table"`
	EdgeIDColumn    string `json:"edge_id_column,omitempty"`
	SrcColumn       string `json:"src_column"`
	DstColumn       string `json:"dst_column"`
	AmountColumn    string `json:"amount_column,omitempty"`  // e.g. "amount_minor"
	FeeBpsColumn    string `json:"fee_bps_column,omitempty"` // e.g. "fee_bps"
	EdgeWhere       string `json:"edge_where,omitempty"`
}

// GraphPathQuery specifies a bounded-hop `(src)-[e*MinHops..MaxHops]->(dst)` simple-path query.
type GraphPathQuery struct {
	SrcVertex          string `json:"src_vertex,omitempty"`
	DstVertex          string `json:"dst_vertex,omitempty"`
	MinHops            int    `json:"min_hops,omitempty"`
	MaxHops            int    `json:"max_hops"`
	MinBottleneckMinor int64  `json:"min_bottleneck_minor,omitempty"`
	MaxTotalFeeBps     int64  `json:"max_total_fee_bps,omitempty"` // 0 means unbounded unless HasMaxTotalFeeBps
	HasMaxTotalFeeBps  bool   `json:"has_max_total_fee_bps,omitempty"`
	Limit              int    `json:"limit,omitempty"`
}

// GraphPathMatch represents one cycle-free directed simple path matching `(src)-[e*1..MaxHops]->(dst)`.
type GraphPathMatch struct {
	SrcVertex               string   `json:"src_vertex"`
	DstVertex               string   `json:"dst_vertex"`
	Vertices                []string `json:"vertices"`
	EdgeIDs                 []int64  `json:"edge_ids"`
	HopCount                int      `json:"hop_count"`
	BottleneckCapacityMinor int64    `json:"bottleneck_capacity_minor"`
	TotalFeeBps             int64    `json:"total_fee_bps"`
	EffectiveSettledMinor   int64    `json:"effective_settled_minor"`
}

// GraphPathReport summarizes bounded-hop reachability, cycle-free simple paths, bottleneck
// capacities, and shortest / minimum-fee / widest-capacity settlement chains.
type GraphPathReport struct {
	Matches           []GraphPathMatch `json:"matches"`
	ReachableVertices []string         `json:"reachable_vertices"`
	ShortestPath      *GraphPathMatch  `json:"shortest_path,omitempty"`
	MinFeePath        *GraphPathMatch  `json:"min_fee_path,omitempty"`
	MaxBottleneckPath *GraphPathMatch  `json:"max_bottleneck_path,omitempty"`
	VerticesLoaded    int              `json:"vertices_loaded"`
	EdgesLoaded       int              `json:"edges_loaded"`
	PathsExplored     int              `json:"paths_explored"`
	CyclesPruned      int              `json:"cycles_pruned"`
}

type pgqDirectedEdge struct {
	edgeID     int64
	srcID      int
	dstID      int
	amount     int64
	feeBps     int64
}

// ExecuteGraphPathMatch evaluates a SQL/PGQ-inspired bounded-hop `(src)-[e*MinHops..MaxHops]->(dst)`
// simple-path query over SQLite vertex and directed edge tables.
func ExecuteGraphPathMatch(
	ctx context.Context,
	eng *Engine,
	spec GraphEdgeSpec,
	query GraphPathQuery,
) (*GraphPathReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if eng == nil {
		return nil, fmt.Errorf("sqlite: nil engine in ExecuteGraphPathMatch")
	}
	if strings.TrimSpace(spec.EdgeTable) == "" || strings.TrimSpace(spec.SrcColumn) == "" || strings.TrimSpace(spec.DstColumn) == "" {
		return nil, fmt.Errorf("%w: GraphEdgeSpec requires EdgeTable, SrcColumn, and DstColumn", ErrSyntax)
	}
	if query.MaxHops < 1 {
		return nil, fmt.Errorf("%w: GraphPathQuery.MaxHops must be >= 1, got %d", ErrSyntax, query.MaxHops)
	}
	minHops := query.MinHops
	if minHops <= 0 {
		minHops = 1
	}
	if minHops > query.MaxHops {
		return nil, fmt.Errorf("%w: GraphPathQuery.MinHops (%d) > MaxHops (%d)", ErrSyntax, minHops, query.MaxHops)
	}

	vertexToID := make(map[string]int)
	var idToVertex []string
	internVertex := func(v string) int {
		if id, ok := vertexToID[v]; ok {
			return id
		}
		id := len(idToVertex)
		vertexToID[v] = id
		idToVertex = append(idToVertex, v)
		return id
	}

	explicitVertexFilter := false
	allowedVertex := make(map[string]bool)
	if strings.TrimSpace(spec.VertexTable) != "" {
		explicitVertexFilter = true
		vCol := strings.TrimSpace(spec.VertexIDColumn)
		if vCol == "" {
			vCol = "id"
		}
		var vsb strings.Builder
		vsb.WriteString("SELECT ")
		vsb.WriteString(quoteSQLIdent(vCol))
		vsb.WriteString(" FROM ")
		vsb.WriteString(quoteSQLIdent(spec.VertexTable))
		if strings.TrimSpace(spec.VertexWhere) != "" {
			vsb.WriteString(" WHERE ")
			vsb.WriteString(spec.VertexWhere)
		}
		vQR, err := eng.Query(ctx, vsb.String())
		if err != nil {
			return nil, fmt.Errorf("sqlite: PGQ vertex query failed: %w", err)
		}
		for _, r := range vQR.Rows {
			if len(r) == 0 || r[0].IsNull() {
				continue
			}
			vKey := r[0].AsString()
			allowedVertex[vKey] = true
			internVertex(vKey)
		}
	}

	// Build edge projection query.
	var edgeCols []string
	if strings.TrimSpace(spec.EdgeIDColumn) != "" {
		edgeCols = append(edgeCols, quoteSQLIdent(spec.EdgeIDColumn))
	} else {
		edgeCols = append(edgeCols, "0")
	}
	edgeCols = append(edgeCols, quoteSQLIdent(spec.SrcColumn), quoteSQLIdent(spec.DstColumn))
	if strings.TrimSpace(spec.AmountColumn) != "" {
		edgeCols = append(edgeCols, quoteSQLIdent(spec.AmountColumn))
	} else {
		edgeCols = append(edgeCols, "0")
	}
	if strings.TrimSpace(spec.FeeBpsColumn) != "" {
		edgeCols = append(edgeCols, quoteSQLIdent(spec.FeeBpsColumn))
	} else {
		edgeCols = append(edgeCols, "0")
	}

	var esb strings.Builder
	esb.WriteString("SELECT ")
	esb.WriteString(strings.Join(edgeCols, ", "))
	esb.WriteString(" FROM ")
	esb.WriteString(quoteSQLIdent(spec.EdgeTable))
	if strings.TrimSpace(spec.EdgeWhere) != "" {
		esb.WriteString(" WHERE ")
		esb.WriteString(spec.EdgeWhere)
	}

	eQR, err := eng.Query(ctx, esb.String())
	if err != nil {
		return nil, fmt.Errorf("sqlite: PGQ edge query failed: %w", err)
	}

	hasAmountCol := strings.TrimSpace(spec.AmountColumn) != ""
	var rawEdges []pgqDirectedEdge
	for idx, r := range eQR.Rows {
		if r[1].IsNull() || r[2].IsNull() {
			continue
		}
		srcStr := r[1].AsString()
		dstStr := r[2].AsString()
		if explicitVertexFilter && (!allowedVertex[srcStr] || !allowedVertex[dstStr]) {
			continue
		}
		edgeID := int64(idx + 1)
		if strings.TrimSpace(spec.EdgeIDColumn) != "" && !r[0].IsNull() {
			edgeID = valueAsInt64(r[0])
		}
		amt := int64(0)
		if hasAmountCol && !r[3].IsNull() {
			amt = valueAsInt64(r[3])
		}
		if query.MinBottleneckMinor > 0 && amt < query.MinBottleneckMinor {
			continue // Edge capacity already below requested path bottleneck floor.
		}
		fee := int64(0)
		if !r[4].IsNull() {
			fee = valueAsInt64(r[4])
		}
		srcID := internVertex(srcStr)
		dstID := internVertex(dstStr)
		rawEdges = append(rawEdges, pgqDirectedEdge{
			edgeID: edgeID,
			srcID:  srcID,
			dstID:  dstID,
			amount: amt,
			feeBps: fee,
		})
	}

	adj := make([][]pgqDirectedEdge, len(idToVertex))
	for _, ed := range rawEdges {
		adj[ed.srcID] = append(adj[ed.srcID], ed)
	}
	// Sort outgoing edges deterministically by (dst vertex name, feeBps ASC, amount DESC, edgeID ASC).
	for u := range adj {
		sort.Slice(adj[u], func(i, j int) bool {
			di, dj := idToVertex[adj[u][i].dstID], idToVertex[adj[u][j].dstID]
			if di != dj {
				return di < dj
			}
			if adj[u][i].feeBps != adj[u][j].feeBps {
				return adj[u][i].feeBps < adj[u][j].feeBps
			}
			if adj[u][i].amount != adj[u][j].amount {
				return adj[u][i].amount > adj[u][j].amount
			}
			return adj[u][i].edgeID < adj[u][j].edgeID
		})
	}

	report := &GraphPathReport{
		VerticesLoaded: len(idToVertex),
		EdgesLoaded:    len(rawEdges),
	}

	var startIDs []int
	if query.SrcVertex != "" {
		sID, ok := vertexToID[query.SrcVertex]
		if !ok {
			return report, nil
		}
		startIDs = []int{sID}
	} else {
		startIDs = make([]int, len(idToVertex))
		for i := range idToVertex {
			startIDs[i] = i
		}
		sort.Slice(startIDs, func(i, j int) bool {
			return idToVertex[startIDs[i]] < idToVertex[startIDs[j]]
		})
	}

	targetFilterID := -1
	if query.DstVertex != "" {
		tID, ok := vertexToID[query.DstVertex]
		if !ok {
			return report, nil
		}
		targetFilterID = tID
	}

	maxFeeCap := query.MaxTotalFeeBps
	enforceMaxFee := query.HasMaxTotalFeeBps || query.MaxTotalFeeBps > 0

	visited := make([]bool, len(idToVertex))
	pathVerts := make([]int, 0, query.MaxHops+1)
	pathEdges := make([]pgqDirectedEdge, 0, query.MaxHops)
	reachableSet := make(map[string]bool)

	computeEffectiveSettled := func(bottleneck int64, edges []pgqDirectedEdge) int64 {
		cur := bottleneck
		for _, ed := range edges {
			if ed.feeBps <= 0 {
				continue
			}
			if ed.feeBps >= 10000 {
				return 0
			}
			feeAmt := (cur * ed.feeBps) / 10000
			cur -= feeAmt
		}
		return cur
	}

	var dfs func(curID int, hop int, bottleneck int64, totalFee int64) error
	dfs = func(curID int, hop int, bottleneck int64, totalFee int64) error {
		if (report.PathsExplored & 255) == 0 {
			if err := ctx.Err(); err != nil {
				return err
			}
		}
		if hop >= minHops {
			reachableSet[idToVertex[curID]] = true
			if targetFilterID < 0 || curID == targetFilterID {
				verts := make([]string, len(pathVerts))
				for i, vid := range pathVerts {
					verts[i] = idToVertex[vid]
				}
				eids := make([]int64, len(pathEdges))
				for i, ed := range pathEdges {
					eids[i] = ed.edgeID
				}
				bCap := bottleneck
				if !hasAmountCol {
					bCap = 0
				}
				m := GraphPathMatch{
					SrcVertex:               verts[0],
					DstVertex:               verts[len(verts)-1],
					Vertices:                verts,
					EdgeIDs:                 eids,
					HopCount:                hop,
					BottleneckCapacityMinor: bCap,
					TotalFeeBps:             totalFee,
					EffectiveSettledMinor:   computeEffectiveSettled(bCap, pathEdges),
				}
				report.Matches = append(report.Matches, m)
			}
		}
		if hop >= query.MaxHops {
			return nil
		}

		for _, ed := range adj[curID] {
			if visited[ed.dstID] {
				report.CyclesPruned++
				continue
			}
			nextFee := totalFee + ed.feeBps
			if enforceMaxFee && nextFee > maxFeeCap {
				continue
			}
			nextBottleneck := bottleneck
			if hop == 0 || ed.amount < nextBottleneck {
				nextBottleneck = ed.amount
			}
			if query.MinBottleneckMinor > 0 && nextBottleneck < query.MinBottleneckMinor {
				continue
			}

			report.PathsExplored++
			visited[ed.dstID] = true
			pathVerts = append(pathVerts, ed.dstID)
			pathEdges = append(pathEdges, ed)

			if err := dfs(ed.dstID, hop+1, nextBottleneck, nextFee); err != nil {
				return err
			}

			pathEdges = pathEdges[:len(pathEdges)-1]
			pathVerts = pathVerts[:len(pathVerts)-1]
			visited[ed.dstID] = false
		}
		return nil
	}

	for _, sID := range startIDs {
		visited[sID] = true
		pathVerts = append(pathVerts[:0], sID)
		pathEdges = pathEdges[:0]
		if err := dfs(sID, 0, math.MaxInt64, 0); err != nil {
			return nil, err
		}
		visited[sID] = false
	}

	reachable := make([]string, 0, len(reachableSet))
	for v := range reachableSet {
		reachable = append(reachable, v)
	}
	sort.Strings(reachable)
	report.ReachableVertices = reachable

	// Rank matches deterministically: HopCount ASC, TotalFeeBps ASC, BottleneckCapacityMinor DESC, Vertices lexicographic.
	sort.Slice(report.Matches, func(i, j int) bool {
		a, b := &report.Matches[i], &report.Matches[j]
		if a.HopCount != b.HopCount {
			return a.HopCount < b.HopCount
		}
		if a.TotalFeeBps != b.TotalFeeBps {
			return a.TotalFeeBps < b.TotalFeeBps
		}
		if a.BottleneckCapacityMinor != b.BottleneckCapacityMinor {
			return a.BottleneckCapacityMinor > b.BottleneckCapacityMinor
		}
		return compareStringSlices(a.Vertices, b.Vertices) < 0
	})

	// Select optimal summary paths across all discovered matches before applying Limit.
	for i := range report.Matches {
		cand := report.Matches[i]
		if report.ShortestPath == nil || betterShortestPath(&cand, report.ShortestPath) {
			cp := cand
			report.ShortestPath = &cp
		}
		if report.MinFeePath == nil || betterMinFeePath(&cand, report.MinFeePath) {
			cp := cand
			report.MinFeePath = &cp
		}
		if report.MaxBottleneckPath == nil || betterMaxBottleneckPath(&cand, report.MaxBottleneckPath) {
			cp := cand
			report.MaxBottleneckPath = &cp
		}
	}

	if query.Limit > 0 && len(report.Matches) > query.Limit {
		report.Matches = report.Matches[:query.Limit]
	}

	return report, nil
}

func valueAsInt64(v Value) int64 {
	switch v.Kind() {
	case KindInt64:
		return v.Int64()
	case KindFloat64:
		return int64(v.Float64())
	default:
		coerced := ApplyAffinity(v, AffinityInteger)
		if coerced.Kind() == KindInt64 {
			return coerced.Int64()
		}
		return 0
	}
}

func compareStringSlices(a, b []string) int {
	n := len(a)
	if len(b) < n {
		n = len(b)
	}
	for i := 0; i < n; i++ {
		if a[i] < b[i] {
			return -1
		}
		if a[i] > b[i] {
			return 1
		}
	}
	if len(a) < len(b) {
		return -1
	}
	if len(a) > len(b) {
		return 1
	}
	return 0
}

func betterShortestPath(a, b *GraphPathMatch) bool {
	if a.HopCount != b.HopCount {
		return a.HopCount < b.HopCount
	}
	if a.TotalFeeBps != b.TotalFeeBps {
		return a.TotalFeeBps < b.TotalFeeBps
	}
	if a.BottleneckCapacityMinor != b.BottleneckCapacityMinor {
		return a.BottleneckCapacityMinor > b.BottleneckCapacityMinor
	}
	return compareStringSlices(a.Vertices, b.Vertices) < 0
}

func betterMinFeePath(a, b *GraphPathMatch) bool {
	if a.TotalFeeBps != b.TotalFeeBps {
		return a.TotalFeeBps < b.TotalFeeBps
	}
	if a.HopCount != b.HopCount {
		return a.HopCount < b.HopCount
	}
	if a.BottleneckCapacityMinor != b.BottleneckCapacityMinor {
		return a.BottleneckCapacityMinor > b.BottleneckCapacityMinor
	}
	return compareStringSlices(a.Vertices, b.Vertices) < 0
}

func betterMaxBottleneckPath(a, b *GraphPathMatch) bool {
	if a.BottleneckCapacityMinor != b.BottleneckCapacityMinor {
		return a.BottleneckCapacityMinor > b.BottleneckCapacityMinor
	}
	if a.TotalFeeBps != b.TotalFeeBps {
		return a.TotalFeeBps < b.TotalFeeBps
	}
	if a.HopCount != b.HopCount {
		return a.HopCount < b.HopCount
	}
	return compareStringSlices(a.Vertices, b.Vertices) < 0
}
