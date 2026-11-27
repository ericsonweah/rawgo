package sqlite

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// ============================================================================
// 1. GENERATED ALWAYS AS (<expr>) [VIRTUAL | STORED] Computed Columns
// ============================================================================

func (ts *tableSchema) physicalCols() []int {
	if len(ts.PhysicalColIndices) > 0 || ts.HasVirtualGenerated {
		return ts.PhysicalColIndices
	}
	out := make([]int, len(ts.Columns))
	for i := range ts.Columns {
		out[i] = i
	}
	return out
}

func (ts *tableSchema) writableCols() []int {
	if len(ts.WritableColIndices) > 0 || ts.HasGenerated {
		return ts.WritableColIndices
	}
	out := make([]int, len(ts.Columns))
	for i := range ts.Columns {
		out[i] = i
	}
	return out
}

func finalizeTableGeneratedColumns(ts *tableSchema) error {
	n := len(ts.Columns)
	ts.PhysicalColIndices = make([]int, 0, n)
	ts.WritableColIndices = make([]int, 0, n)

	var genIndices []int
	for i, col := range ts.Columns {
		if !col.IsGenerated {
			ts.PhysicalColIndices = append(ts.PhysicalColIndices, i)
			ts.WritableColIndices = append(ts.WritableColIndices, i)
			continue
		}
		ts.HasGenerated = true
		if col.GeneratedStored {
			ts.PhysicalColIndices = append(ts.PhysicalColIndices, i)
		} else {
			ts.HasVirtualGenerated = true
		}
		if col.GeneratedExpr == nil {
			return fmt.Errorf("%w: generated column %q missing AS expression", ErrSyntax, col.Name)
		}
		genIndices = append(genIndices, i)
	}

	if len(genIndices) == 0 {
		return nil
	}

	deps := make(map[int][]int, len(genIndices))
	for _, gi := range genIndices {
		refSet := make(map[int]bool)
		if err := collectAndValidateGeneratedExprDeps(ts, gi, ts.Columns[gi].GeneratedExpr, refSet); err != nil {
			return err
		}
		var depList []int
		for depIdx := range refSet {
			if ts.Columns[depIdx].IsGenerated {
				depList = append(depList, depIdx)
			}
		}
		sort.Ints(depList)
		deps[gi] = depList
	}

	// Deterministic DFS topological sort with cycle detection across generated columns.
	const (
		stateUnvisited = 0
		stateVisiting  = 1
		stateVisited   = 2
	)
	state := make(map[int]int, len(genIndices))
	order := make([]int, 0, len(genIndices))

	var visit func(u int) error
	visit = func(u int) error {
		switch state[u] {
		case stateVisiting:
			return fmt.Errorf("%w: generated column loop on %q", ErrSyntax, ts.Columns[u].Name)
		case stateVisited:
			return nil
		}
		state[u] = stateVisiting
		for _, dep := range deps[u] {
			if err := visit(dep); err != nil {
				return err
			}
		}
		state[u] = stateVisited
		order = append(order, u)
		return nil
	}

	for _, gi := range genIndices {
		if state[gi] == stateUnvisited {
			if err := visit(gi); err != nil {
				return err
			}
		}
	}
	ts.GeneratedOrder = order
	return nil
}

func collectAndValidateGeneratedExprDeps(ts *tableSchema, selfIdx int, ex Expr, refCols map[int]bool) error {
	if ex == nil {
		return nil
	}
	switch n := ex.(type) {
	case *LiteralExpr:
		return nil

	case *PlaceholderExpr:
		return fmt.Errorf("%w: parameters prohibited in generated columns", ErrSyntax)

	case *IdentExpr:
		if n.Table != "" {
			return fmt.Errorf("%w: qualified column names prohibited in generated column %q", ErrSyntax, ts.Columns[selfIdx].Name)
		}
		low := strings.ToLower(n.Name)
		ci, ok := ts.ColIndex[low]
		if !ok {
			if isRowIDPseudoCol(low) {
				return fmt.Errorf("%w: cannot use rowid in generated column %q", ErrSyntax, ts.Columns[selfIdx].Name)
			}
			return fmt.Errorf("%w: %s", ErrNoSuchColumn, n.Name)
		}
		if ci == selfIdx {
			return fmt.Errorf("%w: generated column loop on %q", ErrSyntax, ts.Columns[selfIdx].Name)
		}
		refCols[ci] = true
		return nil

	case *UnaryExpr:
		return collectAndValidateGeneratedExprDeps(ts, selfIdx, n.Expr, refCols)

	case *BinaryExpr:
		if err := collectAndValidateGeneratedExprDeps(ts, selfIdx, n.Left, refCols); err != nil {
			return err
		}
		return collectAndValidateGeneratedExprDeps(ts, selfIdx, n.Right, refCols)

	case *IsNullExpr:
		return collectAndValidateGeneratedExprDeps(ts, selfIdx, n.Expr, refCols)

	case *BetweenExpr:
		if err := collectAndValidateGeneratedExprDeps(ts, selfIdx, n.Expr, refCols); err != nil {
			return err
		}
		if err := collectAndValidateGeneratedExprDeps(ts, selfIdx, n.Low, refCols); err != nil {
			return err
		}
		return collectAndValidateGeneratedExprDeps(ts, selfIdx, n.High, refCols)

	case *InExpr:
		if n.Subquery != nil {
			return fmt.Errorf("%w: subqueries prohibited in generated columns", ErrSyntax)
		}
		if err := collectAndValidateGeneratedExprDeps(ts, selfIdx, n.Expr, refCols); err != nil {
			return err
		}
		for _, it := range n.List {
			if err := collectAndValidateGeneratedExprDeps(ts, selfIdx, it, refCols); err != nil {
				return err
			}
		}
		return nil

	case *RowValueExpr:
		for _, el := range n.Elems {
			if err := collectAndValidateGeneratedExprDeps(ts, selfIdx, el, refCols); err != nil {
				return err
			}
		}
		return nil

	case *LikeExpr:
		if err := collectAndValidateGeneratedExprDeps(ts, selfIdx, n.Expr, refCols); err != nil {
			return err
		}
		if err := collectAndValidateGeneratedExprDeps(ts, selfIdx, n.Pattern, refCols); err != nil {
			return err
		}
		return collectAndValidateGeneratedExprDeps(ts, selfIdx, n.Escape, refCols)

	case *FuncCallExpr:
		if isAggregateFuncName(n.Name) {
			return fmt.Errorf("%w: aggregate functions prohibited in generated columns", ErrSyntax)
		}
		switch strings.ToUpper(n.Name) {
		case "RANDOM", "RANDOMBLOB", "CHANGES", "TOTAL_CHANGES", "LAST_INSERT_ROWID",
			"CURRENT_TIME", "CURRENT_DATE", "CURRENT_TIMESTAMP":
			return fmt.Errorf("%w: non-deterministic function %s prohibited in generated columns", ErrSyntax, n.Name)
		}
		if n.Filter != nil {
			return fmt.Errorf("%w: FILTER prohibited in generated columns", ErrSyntax)
		}
		for _, a := range n.Args {
			if err := collectAndValidateGeneratedExprDeps(ts, selfIdx, a, refCols); err != nil {
				return err
			}
		}
		return nil

	case *WindowExpr:
		return fmt.Errorf("%w: window functions prohibited in generated columns", ErrSyntax)

	case *CaseExpr:
		if err := collectAndValidateGeneratedExprDeps(ts, selfIdx, n.Operand, refCols); err != nil {
			return err
		}
		for _, w := range n.Whens {
			if err := collectAndValidateGeneratedExprDeps(ts, selfIdx, w.Cond, refCols); err != nil {
				return err
			}
			if err := collectAndValidateGeneratedExprDeps(ts, selfIdx, w.Then, refCols); err != nil {
				return err
			}
		}
		return collectAndValidateGeneratedExprDeps(ts, selfIdx, n.Else, refCols)

	case *CastExpr:
		return collectAndValidateGeneratedExprDeps(ts, selfIdx, n.Expr, refCols)

	case *SubqueryExpr:
		return fmt.Errorf("%w: subqueries prohibited in generated columns", ErrSyntax)

	case *RaiseExpr:
		return fmt.Errorf("%w: RAISE() prohibited in generated columns", ErrSyntax)

	case *MatchExpr:
		return fmt.Errorf("%w: MATCH prohibited in generated columns", ErrSyntax)

	default:
		return nil
	}
}

func decodeTableLogicalValues(ts *tableSchema, rowid int64, raw []Value) ([]Value, error) {
	out := make([]Value, len(ts.Columns))
	physCols := ts.physicalCols()
	for pSlot, lIdx := range physCols {
		if lIdx == ts.RowIDColIdx {
			out[lIdx] = IntValue(rowid)
		} else if pSlot < len(raw) {
			out[lIdx] = raw[pSlot]
		} else if ts.Columns[lIdx].HasLiteralDefault {
			out[lIdx] = ts.Columns[lIdx].DefaultVal
		} else {
			out[lIdx] = NullValue()
		}
	}
	if ts.HasVirtualGenerated {
		if err := evalVirtualGeneratedColumns(ts, rowid, true, out); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func evalVirtualGeneratedColumns(ts *tableSchema, rowid int64, hasRowID bool, logicalVals []Value) error {
	if !ts.HasVirtualGenerated {
		return nil
	}
	ec := &evalContext{
		ctx:      context.Background(),
		bindings: singleTableBinding(ts, ""),
		row:      &evalRow{slices: []rowSlice{{rowid: rowid, hasRowID: hasRowID, values: logicalVals}}},
	}
	for _, gi := range ts.GeneratedOrder {
		col := ts.Columns[gi]
		if !col.IsGenerated || col.GeneratedStored {
			continue
		}
		v, err := evalExpr(ec, col.GeneratedExpr)
		if err != nil {
			return err
		}
		logicalVals[gi] = ApplyAffinity(v, col.Affinity)
	}
	return nil
}

func (e *Engine) computeAllGeneratedColumns(ctx context.Context, ts *tableSchema, rowid int64, hasRowID bool, logicalVals []Value) error {
	if !ts.HasGenerated {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	ec := &evalContext{
		ctx:      ctx,
		engine:   e,
		bindings: singleTableBinding(ts, ""),
		row:      &evalRow{slices: []rowSlice{{rowid: rowid, hasRowID: hasRowID, values: logicalVals}}},
	}
	for _, gi := range ts.GeneratedOrder {
		col := ts.Columns[gi]
		if !col.IsGenerated {
			continue
		}
		v, err := evalExpr(ec, col.GeneratedExpr)
		if err != nil {
			return err
		}
		logicalVals[gi] = ApplyAffinity(v, col.Affinity)
	}
	return nil
}

// ============================================================================
// 2. ANALYZE [target] & sqlite_stat1 Cost-Based Index Selection
// ============================================================================

type stat1Stats struct {
	Raw      string
	RowCount int64
	AvgEq    []int64
}

func parseStat1String(raw string) (*stat1Stats, bool) {
	fields := strings.Fields(raw)
	if len(fields) == 0 {
		return nil, false
	}
	nums := make([]int64, 0, len(fields))
	for _, f := range fields {
		n, err := strconv.ParseInt(f, 10, 64)
		if err != nil {
			// SQLite stat1 strings may contain trailing tags (e.g. "unordered") after integers; stop at non-int.
			break
		}
		if n < 0 {
			n = 0
		}
		nums = append(nums, n)
	}
	if len(nums) == 0 {
		return nil, false
	}
	st := &stat1Stats{
		Raw:      strings.TrimSpace(raw),
		RowCount: nums[0],
	}
	if len(nums) > 1 {
		st.AvgEq = nums[1:]
	}
	return st, true
}

func (p *pager) loadStat1IntoCatalog(cat *catalog) {
	statTbl := cat.tables["sqlite_stat1"]
	if statTbl == nil || statTbl.RootPage == 0 {
		return
	}
	var entries []Stat1Entry
	_ = p.tableScan(statTbl.RootPage, func(rowid int64, payload []byte) (bool, error) {
		vals, err := decodeTableRow(statTbl, rowid, payload)
		if err != nil || len(vals) < 3 {
			return true, nil
		}
		if vals[0].IsNull() || vals[2].IsNull() {
			return true, nil
		}
		tblName := vals[0].AsString()
		idxName := ""
		hasIdx := !vals[1].IsNull()
		if hasIdx {
			idxName = vals[1].AsString()
		}
		statStr := vals[2].AsString()
		entries = append(entries, Stat1Entry{
			Table: tblName,
			Index: idxName,
			Stat:  statStr,
		})

		parsed, ok := parseStat1String(statStr)
		if !ok {
			return true, nil
		}
		ts := cat.tables[strings.ToLower(tblName)]
		if ts == nil {
			return true, nil
		}
		ts.HasStat1 = true
		if parsed.RowCount > ts.Stat1RowCount {
			ts.Stat1RowCount = parsed.RowCount
		}
		if !hasIdx || idxName == "" {
			return true, nil
		}
		if ts.WithoutRowID && strings.EqualFold(idxName, ts.Name) {
			ts.PKStat1 = parsed
			return true, nil
		}
		for _, idx := range ts.Indexes {
			if strings.EqualFold(idx.Name, idxName) {
				idx.Stat1 = parsed
				break
			}
		}
		return true, nil
	})

	sort.Slice(entries, func(i, j int) bool {
		if !strings.EqualFold(entries[i].Table, entries[j].Table) {
			return strings.ToLower(entries[i].Table) < strings.ToLower(entries[j].Table)
		}
		return strings.ToLower(entries[i].Index) < strings.ToLower(entries[j].Index)
	})
	cat.stat1Entries = entries
}

func isAnalyzableUserTable(cat *catalog, ts *tableSchema) bool {
	if ts == nil {
		return false
	}
	low := strings.ToLower(ts.Name)
	if low == "sqlite_schema" || low == "sqlite_master" || low == "sqlite_sequence" || low == "sqlite_stat1" || strings.HasPrefix(low, "sqlite_") {
		return false
	}
	if isVirtualShadowTable(cat, ts.Name) {
		return false
	}
	return true
}

func (e *Engine) execAnalyzeStmt(ctx context.Context, stmt *AnalyzeStmt) (*QueryResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	// Case 1: bare ANALYZE -> analyze main and any attached schemas.
	if stmt.Schema == "" && stmt.Target == "" {
		root := e.rootCoordinator()
		for _, target := range root.allManagedEngines() {
			if _, err := e.runTargetMutatingOp(target, func() (*QueryResult, error) {
				if err := target.analyzeAllTablesInEngine(ctx); err != nil {
					return nil, err
				}
				return &QueryResult{LastID: e.getLastInsertID()}, nil
			}); err != nil {
				return nil, err
			}
		}
		return &QueryResult{LastID: e.getLastInsertID()}, nil
	}

	// Case 2: ANALYZE <single_ident> -> may name sqlite_schema, a database schema, a table, or an index.
	if stmt.Schema == "" {
		tLow := strings.ToLower(stmt.Target)
		if tLow == "sqlite_schema" || tLow == "sqlite_master" {
			if err := e.reloadCatalog(); err != nil {
				return nil, err
			}
			return &QueryResult{LastID: e.getLastInsertID()}, nil
		}
		if dbEng, _, dbErr := e.resolveDatabase(stmt.Target); dbErr == nil {
			return e.runTargetMutatingOp(dbEng, func() (*QueryResult, error) {
				if err := dbEng.analyzeAllTablesInEngine(ctx); err != nil {
					return nil, err
				}
				return &QueryResult{LastID: e.getLastInsertID()}, nil
			})
		}
		if relEng, _, relErr := e.resolveRelationEngine("", stmt.Target); relErr == nil && relEng.catalog.tables[tLow] != nil {
			return e.runTargetMutatingOp(relEng, func() (*QueryResult, error) {
				if err := relEng.analyzeSingleTable(ctx, relEng.catalog.tables[tLow]); err != nil {
					return nil, err
				}
				return &QueryResult{LastID: e.getLastInsertID()}, nil
			})
		}
		if idxEng, _, idxErr := e.resolveIndexEngine("", stmt.Target); idxErr == nil && idxEng.catalog.indexes[tLow] != nil {
			return e.runTargetMutatingOp(idxEng, func() (*QueryResult, error) {
				if err := idxEng.analyzeSingleIndex(ctx, idxEng.catalog.indexes[tLow]); err != nil {
					return nil, err
				}
				return &QueryResult{LastID: e.getLastInsertID()}, nil
			})
		}
		return nil, fmt.Errorf("%w: %s", ErrNoSuchTable, stmt.Target)
	}

	// Case 3: ANALYZE <schema>.<table_or_index>
	targetEng, _, err := e.resolveDatabase(stmt.Schema)
	if err != nil {
		return nil, err
	}
	tLow := strings.ToLower(stmt.Target)
	if tLow == "sqlite_schema" || tLow == "sqlite_master" {
		if err := targetEng.reloadCatalog(); err != nil {
			return nil, err
		}
		return &QueryResult{LastID: e.getLastInsertID()}, nil
	}
	if ts := targetEng.catalog.tables[tLow]; ts != nil {
		return e.runTargetMutatingOp(targetEng, func() (*QueryResult, error) {
			if err := targetEng.analyzeSingleTable(ctx, ts); err != nil {
				return nil, err
			}
			return &QueryResult{LastID: e.getLastInsertID()}, nil
		})
	}
	if idx := targetEng.catalog.indexes[tLow]; idx != nil {
		return e.runTargetMutatingOp(targetEng, func() (*QueryResult, error) {
			if err := targetEng.analyzeSingleIndex(ctx, idx); err != nil {
				return nil, err
			}
			return &QueryResult{LastID: e.getLastInsertID()}, nil
		})
	}
	return nil, fmt.Errorf("%w: %s.%s", ErrNoSuchTable, stmt.Schema, stmt.Target)
}

func (e *Engine) ensureStat1Table() (*tableSchema, error) {
	if st := e.catalog.tables["sqlite_stat1"]; st != nil {
		return st, nil
	}
	statRoot, err := e.pager.allocBTreeRootPage(e.catalog)
	if err != nil {
		return nil, err
	}
	if err := e.pager.initBTreeRootPage(statRoot, PageTypeLeafTable); err != nil {
		return nil, err
	}
	const statSQL = "CREATE TABLE sqlite_stat1(tbl,idx,stat)"
	if _, err := e.pager.insertSchemaEntry("table", "sqlite_stat1", "sqlite_stat1", statRoot, TextValue(statSQL)); err != nil {
		return nil, err
	}
	if err := e.reloadCatalog(); err != nil {
		return nil, err
	}
	return e.catalog.tables["sqlite_stat1"], nil
}

func (e *Engine) insertStat1Row(statTbl *tableSchema, tblName string, idxVal Value, statStr string) error {
	maxID, ok, err := e.pager.tableMaxRowID(statTbl.RootPage)
	if err != nil {
		return err
	}
	nextID := int64(1)
	if ok && maxID >= 0 {
		nextID = maxID + 1
	}
	rec := EncodeRecord([]Value{
		TextValue(tblName),
		idxVal,
		TextValue(statStr),
	})
	_, err = e.pager.tableInsert(statTbl.RootPage, nextID, rec, false)
	return err
}

func (e *Engine) analyzeAllTablesInEngine(ctx context.Context) error {
	var userTables []*tableSchema
	for _, ts := range sortedCatalogTables(e.catalog) {
		if isAnalyzableUserTable(e.catalog, ts) {
			userTables = append(userTables, ts)
		}
	}
	if len(userTables) == 0 && e.catalog.tables["sqlite_stat1"] == nil && e.catalog.tables["sqlite_stat4"] == nil {
		return nil
	}
	if _, err := e.ensureStat1Table(); err != nil {
		return err
	}
	if _, err := e.ensureStat4Table(); err != nil {
		return err
	}
	statTbl := e.catalog.tables["sqlite_stat1"]
	stat4Tbl := e.catalog.tables["sqlite_stat4"]
	// Re-resolve userTables after potential catalog reload in ensureStat1Table / ensureStat4Table.
	userTables = userTables[:0]
	for _, ts := range sortedCatalogTables(e.catalog) {
		if isAnalyzableUserTable(e.catalog, ts) {
			userTables = append(userTables, ts)
		}
	}
	if err := e.pager.resetBTreeKeepRoot(statTbl.RootPage, PageTypeLeafTable); err != nil {
		return err
	}
	if err := e.pager.resetBTreeKeepRoot(stat4Tbl.RootPage, PageTypeLeafTable); err != nil {
		return err
	}
	for _, ts := range userTables {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := e.collectAndWriteTableStat1(ctx, statTbl, ts); err != nil {
			return err
		}
		if err := e.collectAndWriteTableStat4(ctx, stat4Tbl, ts); err != nil {
			return err
		}
	}
	return e.bumpCookieAndReloadCatalog()
}

func (e *Engine) analyzeSingleTable(ctx context.Context, ts *tableSchema) error {
	if !isAnalyzableUserTable(e.catalog, ts) {
		return nil
	}
	tblName := ts.Name
	if _, err := e.ensureStat1Table(); err != nil {
		return err
	}
	if _, err := e.ensureStat4Table(); err != nil {
		return err
	}
	statTbl := e.catalog.tables["sqlite_stat1"]
	stat4Tbl := e.catalog.tables["sqlite_stat4"]
	ts = e.catalog.tables[strings.ToLower(tblName)]
	if ts == nil {
		return nil
	}
	if err := e.deleteStat1ForTable(ts.Name); err != nil {
		return err
	}
	if err := e.deleteStat4ForTable(ts.Name); err != nil {
		return err
	}
	if err := e.collectAndWriteTableStat1(ctx, statTbl, ts); err != nil {
		return err
	}
	if err := e.collectAndWriteTableStat4(ctx, stat4Tbl, ts); err != nil {
		return err
	}
	return e.bumpCookieAndReloadCatalog()
}

func (e *Engine) analyzeSingleIndex(ctx context.Context, idx *indexSchema) error {
	idxName := idx.Name
	tblName := idx.Table
	if _, err := e.ensureStat1Table(); err != nil {
		return err
	}
	if _, err := e.ensureStat4Table(); err != nil {
		return err
	}
	statTbl := e.catalog.tables["sqlite_stat1"]
	stat4Tbl := e.catalog.tables["sqlite_stat4"]
	idx = e.catalog.indexes[strings.ToLower(idxName)]
	if idx == nil {
		return nil
	}
	if err := e.deleteStat1ForIndex(tblName, idxName); err != nil {
		return err
	}
	if err := e.deleteStat4ForIndex(tblName, idxName); err != nil {
		return err
	}
	// Clear any unindexed-table placeholder row (tbl, NULL, N) only when analyzing a full (non-partial) index.
	if !idx.IsPartial {
		if err := e.deleteStat1NullIndexRow(tblName); err != nil {
			return err
		}
	}
	statStr, n, err := computeIndexBTreeStat1(ctx, e.pager, idx.RootPage, len(idx.ColIndices))
	if err != nil {
		return err
	}
	if n > 0 {
		if err := e.insertStat1Row(statTbl, idx.Table, TextValue(idx.Name), statStr); err != nil {
			return err
		}
		if err := e.collectAndWriteIndexStat4(ctx, stat4Tbl, idx); err != nil {
			return err
		}
	}
	return e.bumpCookieAndReloadCatalog()
}

func (e *Engine) bumpCookieAndReloadCatalog() error {
	e.pager.txHeader.SchemaCookie++
	if e.pager.txHeader.SchemaCookie == 0 {
		e.pager.txHeader.SchemaCookie = 1
	}
	if err := e.pager.syncTxHeaderToPage1(); err != nil {
		return err
	}
	return e.reloadCatalog()
}

func (e *Engine) collectAndWriteTableStat1(ctx context.Context, statTbl *tableSchema, ts *tableSchema) error {
	if ts.WithoutRowID {
		pkStat, n, err := computeIndexBTreeStat1(ctx, e.pager, ts.RootPage, len(ts.PKColIndices))
		if err != nil {
			return err
		}
		if n > 0 {
			if err := e.insertStat1Row(statTbl, ts.Name, TextValue(ts.Name), pkStat); err != nil {
				return err
			}
		}
		for _, idx := range ts.Indexes {
			idxStat, idxN, err := computeIndexBTreeStat1(ctx, e.pager, idx.RootPage, len(idx.ColIndices))
			if err != nil {
				return err
			}
			if idxN > 0 {
				if err := e.insertStat1Row(statTbl, ts.Name, TextValue(idx.Name), idxStat); err != nil {
					return err
				}
			}
		}
		return nil
	}

	hasFullIndex := false
	for _, idx := range ts.Indexes {
		if !idx.IsPartial {
			hasFullIndex = true
			break
		}
	}
	if !hasFullIndex {
		var rowCount int64
		err := e.pager.tableScan(ts.RootPage, func(_ int64, _ []byte) (bool, error) {
			if cerr := ctx.Err(); cerr != nil {
				return false, cerr
			}
			rowCount++
			return true, nil
		})
		if err != nil {
			return err
		}
		if rowCount > 0 {
			if err := e.insertStat1Row(statTbl, ts.Name, NullValue(), strconv.FormatInt(rowCount, 10)); err != nil {
				return err
			}
		}
		if len(ts.Indexes) == 0 {
			return nil
		}
	}

	for _, idx := range ts.Indexes {
		idxStat, idxN, err := computeIndexBTreeStat1(ctx, e.pager, idx.RootPage, len(idx.ColIndices))
		if err != nil {
			return err
		}
		if idxN > 0 {
			if err := e.insertStat1Row(statTbl, ts.Name, TextValue(idx.Name), idxStat); err != nil {
				return err
			}
		}
	}
	return nil
}

// computeIndexBTreeStat1 scans an Index B-Tree (secondary index or WITHOUT ROWID clustered PK)
// in sorted key order and computes SQLite's canonical space-separated stat1 string:
// "N avgEq_1 avgEq_2 ... avgEq_K" where avgEq_j = max(1, (N + ndv_j - 1) / ndv_j).
func computeIndexBTreeStat1(ctx context.Context, p *pager, rootPg uint32, keyColCount int) (string, int64, error) {
	if keyColCount < 0 {
		keyColCount = 0
	}
	var total int64
	ndv := make([]int64, keyColCount)
	var prev []Value

	err := p.indexBTreeScan(rootPg, func(keys []Value) (bool, error) {
		if cerr := ctx.Err(); cerr != nil {
			return false, cerr
		}
		total++
		if keyColCount == 0 {
			return true, nil
		}
		if prev == nil {
			for j := 0; j < keyColCount; j++ {
				ndv[j] = 1
			}
			prev = make([]Value, keyColCount)
			for j := 0; j < keyColCount && j < len(keys); j++ {
				prev[j] = keys[j]
			}
			return true, nil
		}

		firstDiff := -1
		for j := 0; j < keyColCount; j++ {
			var curV Value
			if j < len(keys) {
				curV = keys[j]
			}
			if CompareValues(prev[j], curV) != 0 {
				firstDiff = j
				break
			}
		}
		if firstDiff >= 0 {
			for j := firstDiff; j < keyColCount; j++ {
				ndv[j]++
				if j < len(keys) {
					prev[j] = keys[j]
				} else {
					prev[j] = NullValue()
				}
			}
		}
		return true, nil
	})
	if err != nil {
		return "", 0, err
	}
	if total == 0 {
		return "", 0, nil
	}

	var b strings.Builder
	b.WriteString(strconv.FormatInt(total, 10))
	for j := 0; j < keyColCount; j++ {
		d := ndv[j]
		if d < 1 {
			d = 1
		}
		avg := (total + d - 1) / d
		if avg < 1 {
			avg = 1
		}
		b.WriteByte(' ')
		b.WriteString(strconv.FormatInt(avg, 10))
	}
	return b.String(), total, nil
}

func (e *Engine) deleteStat1ForTable(tblName string) error {
	statTbl := e.catalog.tables["sqlite_stat1"]
	if statTbl == nil {
		return nil
	}
	var delIDs []int64
	err := e.pager.tableScan(statTbl.RootPage, func(rowid int64, payload []byte) (bool, error) {
		vals, err := decodeTableRow(statTbl, rowid, payload)
		if err == nil && len(vals) >= 1 && !vals[0].IsNull() && strings.EqualFold(vals[0].AsString(), tblName) {
			delIDs = append(delIDs, rowid)
		}
		return true, nil
	})
	if err != nil {
		return err
	}
	for _, rid := range delIDs {
		if _, err := e.pager.tableDelete(statTbl.RootPage, rid); err != nil {
			return err
		}
	}
	return nil
}

func (e *Engine) deleteStat1ForIndex(tblName, idxName string) error {
	statTbl := e.catalog.tables["sqlite_stat1"]
	if statTbl == nil {
		return nil
	}
	var delIDs []int64
	err := e.pager.tableScan(statTbl.RootPage, func(rowid int64, payload []byte) (bool, error) {
		vals, err := decodeTableRow(statTbl, rowid, payload)
		if err == nil && len(vals) >= 2 &&
			!vals[0].IsNull() && strings.EqualFold(vals[0].AsString(), tblName) &&
			!vals[1].IsNull() && strings.EqualFold(vals[1].AsString(), idxName) {
			delIDs = append(delIDs, rowid)
		}
		return true, nil
	})
	if err != nil {
		return err
	}
	for _, rid := range delIDs {
		if _, err := e.pager.tableDelete(statTbl.RootPage, rid); err != nil {
			return err
		}
	}
	return nil
}

func (e *Engine) deleteStat1NullIndexRow(tblName string) error {
	statTbl := e.catalog.tables["sqlite_stat1"]
	if statTbl == nil {
		return nil
	}
	var delIDs []int64
	err := e.pager.tableScan(statTbl.RootPage, func(rowid int64, payload []byte) (bool, error) {
		vals, err := decodeTableRow(statTbl, rowid, payload)
		if err == nil && len(vals) >= 2 &&
			!vals[0].IsNull() && strings.EqualFold(vals[0].AsString(), tblName) &&
			vals[1].IsNull() {
			delIDs = append(delIDs, rowid)
		}
		return true, nil
	})
	if err != nil {
		return err
	}
	for _, rid := range delIDs {
		if _, err := e.pager.tableDelete(statTbl.RootPage, rid); err != nil {
			return err
		}
	}
	return nil
}

func (e *Engine) renameStat1Table(oldName, newName string) error {
	statTbl := e.catalog.tables["sqlite_stat1"]
	if statTbl == nil {
		return nil
	}
	type statUpdate struct {
		rowid int64
		idx   Value
		stat  Value
	}
	var updates []statUpdate
	err := e.pager.tableScan(statTbl.RootPage, func(rowid int64, payload []byte) (bool, error) {
		vals, err := decodeTableRow(statTbl, rowid, payload)
		if err != nil || len(vals) < 3 {
			return true, nil
		}
		if !vals[0].IsNull() && strings.EqualFold(vals[0].AsString(), oldName) {
			idxVal := vals[1]
			if !idxVal.IsNull() && strings.EqualFold(idxVal.AsString(), oldName) {
				idxVal = TextValue(newName)
			}
			updates = append(updates, statUpdate{rowid: rowid, idx: idxVal, stat: vals[2]})
		}
		return true, nil
	})
	if err != nil {
		return err
	}
	for _, u := range updates {
		rec := EncodeRecord([]Value{TextValue(newName), u.idx, u.stat})
		if _, err := e.pager.tableInsert(statTbl.RootPage, u.rowid, rec, true); err != nil {
			return err
		}
	}
	return nil
}

// collectWhereReferencedCols collects table column indices referenced in where so cost-based
// tie-breaking can award a bonus to indexes covering all filter columns.
func collectWhereReferencedCols(ts *tableSchema, alias string, where Expr) map[int]bool {
	cols := make(map[int]bool)
	var walk func(ex Expr)
	walk = func(ex Expr) {
		if ex == nil {
			return
		}
		switch n := ex.(type) {
		case *IdentExpr:
			if n.Table != "" {
				if !strings.EqualFold(n.Table, ts.Name) && (alias == "" || !strings.EqualFold(n.Table, alias)) {
					return
				}
			}
			if ci, ok := ts.ColIndex[strings.ToLower(n.Name)]; ok {
				cols[ci] = true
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
			if n.Subquery == nil {
				for _, it := range n.List {
					walk(it)
				}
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
		}
	}
	walk(where)
	return cols
}

func indexCoversColumns(ts *tableSchema, idx *indexSchema, neededCols map[int]bool) bool {
	if len(neededCols) == 0 {
		return false
	}
	for ci := range neededCols {
		if !ts.WithoutRowID && ci == ts.RowIDColIdx {
			continue
		}
		if ts.WithoutRowID && ts.Columns[ci].PrimaryKeyOrd > 0 {
			continue
		}
		found := false
		for _, ic := range idx.ColIndices {
			if ic == ci {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

// estimateStat1CandidateCost computes a deterministic integer cost (lower is better) for an index
// or WITHOUT ROWID clustered PK candidate when sqlite_stat1 statistics exist for ts.
func estimateStat1CandidateCost(
	tableRows int64,
	stat *stat1Stats,
	totalKeyCols int,
	isUnique bool,
	isPartial bool,
	noTableLookup bool,
	coversWhere bool,
	eqCount int,
	hasRange bool,
) int64 {
	if tableRows < 1 {
		tableRows = 1
	}
	if stat != nil && stat.RowCount > tableRows {
		tableRows = stat.RowCount
	}

	var estRows int64
	if isUnique && totalKeyCols > 0 && eqCount >= totalKeyCols {
		estRows = 1
	} else if eqCount > 0 {
		if stat != nil && len(stat.AvgEq) > 0 {
			k := eqCount - 1
			if k >= len(stat.AvgEq) {
				k = len(stat.AvgEq) - 1
			}
			estRows = stat.AvgEq[k]
		} else {
			// Default SQLite unanalyzed fallback selectivity when an index lacks its own stat1 row.
			estRows = 10
			for i := 1; i < eqCount && estRows > 1; i++ {
				estRows = (estRows + 1) / 2
			}
			if estRows > tableRows {
				estRows = tableRows
			}
		}
		if estRows < 1 {
			estRows = 1
		}
		if hasRange {
			estRows = (estRows + 3) / 4
			if estRows < 1 {
				estRows = 1
			}
		}
	} else {
		// Range-only scan on leading index column (eqCount == 0 && hasRange).
		baseRows := tableRows
		if stat != nil && stat.RowCount > 0 {
			baseRows = stat.RowCount
		}
		estRows = (baseRows + 3) / 4
		if estRows < 1 {
			estRows = 1
		}
	}

	// Clustered PK or covering secondary index scan reads only 1 B-Tree (100 units/row);
	// non-covering secondary index scan reads index entry + performs primary table/PK lookup (200 units/row).
	unitCost := int64(200)
	if noTableLookup {
		unitCost = 100
	}
	cost := estRows * unitCost

	// Deterministic tie-breaking bonuses when estimated cardinality is equal:
	if hasRange {
		cost -= 20
	}
	if isUnique && totalKeyCols > 0 && eqCount >= totalKeyCols {
		cost -= 15
	}
	if coversWhere {
		cost -= 10
	}
	if isPartial {
		cost -= 4
	}
	eqBonus := int64(eqCount)
	if eqBonus > 8 {
		eqBonus = 8
	}
	cost -= eqBonus
	if cost < 1 {
		cost = 1
	}
	return cost
}

func indexSlotMatchesEq(
	ts *tableSchema,
	idx *indexSchema,
	slot int,
	hasColEq func(colIdx int) bool,
	hasExprEq func(sig string) bool,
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
		return hasColEq(ci)
	}
	if slot < len(idx.ColExprs) && idx.ColExprs[slot] != nil && hasExprEq != nil {
		return hasExprEq(normalizeIndexExpr(ts, "", idx.ColExprs[slot]))
	}
	return false
}

func indexSlotMatchesRange(
	ts *tableSchema,
	idx *indexSchema,
	slot int,
	hasColRange func(colIdx int) bool,
	hasExprRange func(sig string) bool,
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
		return hasColRange(ci)
	}
	if slot < len(idx.ColExprs) && idx.ColExprs[slot] != nil && hasExprRange != nil {
		return hasExprRange(normalizeIndexExpr(ts, "", idx.ColExprs[slot]))
	}
	return false
}

func selectBestRowIDIndexCore(
	ts *tableSchema,
	hasColEq func(colIdx int) bool,
	hasColRange func(colIdx int) bool,
	hasExprEq func(sig string) bool,
	hasExprRange func(sig string) bool,
	alias string,
	where Expr,
	covSpec *coveringScanSpec,
	concretePreds *tableIndexPredicates,
) (bestOrd int, bestEqCount int, bestUseRange bool) {
	bestOrd = -1
	if len(ts.Indexes) == 0 {
		return -1, 0, false
	}

	if !ts.HasStat1 && !ts.HasStat4 {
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
			useRange := eqCount < len(idx.ColIndices) && indexSlotMatchesRange(ts, idx, eqCount, hasColRange, hasExprRange)
			if eqCount == 0 && !useRange {
				continue
			}
			score := eqCount * 8
			if useRange {
				score += 4
			}
			if isCoveringRowIDIndex(ts, idx, covSpec) {
				score += 2
			}
			if idx.IsPartial {
				score++
			}
			if score > bestScore {
				bestScore = score
				bestOrd = i
				bestEqCount = eqCount
				bestUseRange = useRange
			}
		}
		return bestOrd, bestEqCount, bestUseRange
	}

	whereCols := collectWhereReferencedCols(ts, alias, where)
	var bestCost int64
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
		useRange := eqCount < len(idx.ColIndices) && indexSlotMatchesRange(ts, idx, eqCount, hasColRange, hasExprRange)
		if eqCount == 0 && !useRange {
			continue
		}
		isCov := isCoveringRowIDIndex(ts, idx, covSpec)
		coversWhere := isCov || indexCoversColumns(ts, idx, whereCols)
		cPref, cRange, hasConc := tryExtractConcreteIndexStat4Bounds(ts, idx, eqCount, useRange, concretePreds)
		cost := estimateCandidateCostWithStat4(
			ts.Stat1RowCount,
			idx.Stat1,
			idx.Stat4,
			stat4IndexSortDesc(ts, idx),
			len(idx.ColIndices),
			idx.Unique,
			idx.IsPartial,
			isCov,
			coversWhere,
			eqCount,
			useRange,
			hasConc,
			cPref,
			cRange,
		)
		if bestOrd < 0 || cost < bestCost {
			bestOrd = i
			bestCost = cost
			bestEqCount = eqCount
			bestUseRange = useRange
		}
	}
	return bestOrd, bestEqCount, bestUseRange
}

func extractIndexPrefixAndRange(
	ts *tableSchema,
	idx *indexSchema,
	eqCount int,
	useRange bool,
	preds tableIndexPredicates,
) ([]Value, *sqlColRangeBound) {
	var prefix []Value
	if eqCount > 0 {
		prefix = make([]Value, eqCount)
		for slot := 0; slot < eqCount; slot++ {
			ci := idx.ColIndices[slot]
			if ci >= 0 {
				prefix[slot] = preds.eqByCol[ci]
			} else if slot < len(idx.ColExprs) && idx.ColExprs[slot] != nil {
				prefix[slot] = preds.eqByExpr[normalizeIndexExpr(ts, "", idx.ColExprs[slot])]
			}
		}
	}
	var ir *sqlColRangeBound
	if useRange && eqCount < len(idx.ColIndices) {
		ci := idx.ColIndices[eqCount]
		if ci >= 0 {
			ir = preds.rangeByCol[ci]
		} else if eqCount < len(idx.ColExprs) && idx.ColExprs[eqCount] != nil {
			ir = preds.rangeByExpr[normalizeIndexExpr(ts, "", idx.ColExprs[eqCount])]
		}
	}
	return prefix, ir
}

func chooseBestRowIDIndex(
	ts *tableSchema,
	preds tableIndexPredicates,
	alias string,
	where Expr,
	covSpec *coveringScanSpec,
) (*indexSchema, []Value, *sqlColRangeBound) {
	ord, eqCount, useRange := selectBestRowIDIndexCore(
		ts,
		func(ci int) bool { _, ok := preds.eqByCol[ci]; return ok },
		func(ci int) bool { return preds.rangeByCol[ci] != nil },
		func(sig string) bool { _, ok := preds.eqByExpr[sig]; return ok },
		func(sig string) bool { return preds.rangeByExpr[sig] != nil },
		alias,
		where,
		covSpec,
		&preds,
	)
	if ord < 0 {
		return nil, nil, nil
	}
	idx := ts.Indexes[ord]
	prefix, ir := extractIndexPrefixAndRange(ts, idx, eqCount, useRange, preds)
	return idx, prefix, ir
}

func chooseBestExplainRowIDIndex(
	ts *tableSchema,
	eqCols map[int]bool,
	rangeCols map[int]*explainRangeFlags,
	eqExprs map[string]bool,
	rangeExprs map[string]*explainRangeFlags,
	alias string,
	where Expr,
	covSpec *coveringScanSpec,
) (*indexSchema, int, *explainRangeFlags) {
	return chooseBestExplainRowIDIndexWithStat4(ts, eqCols, rangeCols, eqExprs, rangeExprs, alias, where, covSpec, nil)
}

func chooseBestExplainRowIDIndexWithStat4(
	ts *tableSchema,
	eqCols map[int]bool,
	rangeCols map[int]*explainRangeFlags,
	eqExprs map[string]bool,
	rangeExprs map[string]*explainRangeFlags,
	alias string,
	where Expr,
	covSpec *coveringScanSpec,
	concretePreds *tableIndexPredicates,
) (*indexSchema, int, *explainRangeFlags) {
	ord, eqCount, useRange := selectBestRowIDIndexCore(
		ts,
		func(ci int) bool { return eqCols[ci] },
		func(ci int) bool { return rangeCols[ci] != nil },
		func(sig string) bool { return eqExprs[sig] },
		func(sig string) bool { return rangeExprs[sig] != nil },
		alias,
		where,
		covSpec,
		concretePreds,
	)
	if ord < 0 {
		return nil, 0, nil
	}
	idx := ts.Indexes[ord]
	var rf *explainRangeFlags
	if useRange && eqCount < len(idx.ColIndices) {
		ci := idx.ColIndices[eqCount]
		if ci >= 0 {
			rf = rangeCols[ci]
		} else if eqCount < len(idx.ColExprs) && idx.ColExprs[eqCount] != nil {
			rf = rangeExprs[normalizeIndexExpr(ts, "", idx.ColExprs[eqCount])]
		}
	}
	return idx, eqCount, rf
}

func selectBestWithoutRowIDCore(
	ts *tableSchema,
	pkEqCount int,
	pkHasRange bool,
	hasColEq func(colIdx int) bool,
	hasColRange func(colIdx int) bool,
	hasExprEq func(sig string) bool,
	hasExprRange func(sig string) bool,
	alias string,
	where Expr,
	concretePreds *tableIndexPredicates,
) (usePK bool, bestOrd int, bestEqCount int, bestUseRange bool) {
	bestOrd = -1
	// Full clustered PRIMARY KEY point lookup is always O(log N) direct lookup with zero secondary hop.
	if len(ts.PKColIndices) > 0 && pkEqCount == len(ts.PKColIndices) {
		return true, -1, 0, false
	}

	if !ts.HasStat1 && !ts.HasStat4 {
		pkScore := pkEqCount * 8
		if pkHasRange {
			pkScore += 4
		}
		bestIdxScore := 0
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
			useRange := eqCount < len(idx.ColIndices) && indexSlotMatchesRange(ts, idx, eqCount, hasColRange, hasExprRange)
			if eqCount == 0 && !useRange {
				continue
			}
			score := eqCount * 8
			if useRange {
				score += 4
			}
			if idx.IsPartial {
				score++
			}
			if score > bestIdxScore {
				bestIdxScore = score
				bestOrd = i
				bestEqCount = eqCount
				bestUseRange = useRange
			}
		}
		if pkScore > 0 && pkScore >= bestIdxScore {
			return true, -1, 0, false
		}
		if bestIdxScore > 0 {
			return false, bestOrd, bestEqCount, bestUseRange
		}
		return false, -1, 0, false
	}

	whereCols := collectWhereReferencedCols(ts, alias, where)
	hasPKCand := pkEqCount > 0 || pkHasRange
	var pkCost int64
	if hasPKCand {
		pkPref, pkRng, hasPKConc := tryExtractConcretePKStat4Bounds(ts, pkEqCount, pkHasRange, concretePreds)
		pkCost = estimateCandidateCostWithStat4(
			ts.Stat1RowCount,
			ts.PKStat1,
			ts.PKStat4,
			ts.PKDesc,
			len(ts.PKColIndices),
			true,
			false,
			true,
			len(whereCols) > 0,
			pkEqCount,
			pkHasRange,
			hasPKConc,
			pkPref,
			pkRng,
		)
	}

	var bestIdxCost int64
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
		useRange := eqCount < len(idx.ColIndices) && indexSlotMatchesRange(ts, idx, eqCount, hasColRange, hasExprRange)
		if eqCount == 0 && !useRange {
			continue
		}
		covers := indexCoversColumns(ts, idx, whereCols)
		cPref, cRng, hasConc := tryExtractConcreteIndexStat4Bounds(ts, idx, eqCount, useRange, concretePreds)
		cost := estimateCandidateCostWithStat4(
			ts.Stat1RowCount,
			idx.Stat1,
			idx.Stat4,
			stat4IndexSortDesc(ts, idx),
			len(idx.ColIndices),
			idx.Unique,
			idx.IsPartial,
			false,
			covers,
			eqCount,
			useRange,
			hasConc,
			cPref,
			cRng,
		)
		if bestOrd < 0 || cost < bestIdxCost {
			bestOrd = i
			bestIdxCost = cost
			bestEqCount = eqCount
			bestUseRange = useRange
		}
	}

	if hasPKCand && (bestOrd < 0 || pkCost <= bestIdxCost) {
		return true, -1, 0, false
	}
	if bestOrd >= 0 {
		return false, bestOrd, bestEqCount, bestUseRange
	}
	return false, -1, 0, false
}

func chooseBestWithoutRowIDPlan(
	ts *tableSchema,
	pkPrefix []Value,
	pkRange *sqlColRangeBound,
	preds tableIndexPredicates,
	alias string,
	where Expr,
) (usePK bool, bestIdx *indexSchema, bestPrefix []Value, bestRange *sqlColRangeBound) {
	usePK, ord, eqCount, useRange := selectBestWithoutRowIDCore(
		ts,
		len(pkPrefix),
		pkRange != nil,
		func(ci int) bool { _, ok := preds.eqByCol[ci]; return ok },
		func(ci int) bool { return preds.rangeByCol[ci] != nil },
		func(sig string) bool { _, ok := preds.eqByExpr[sig]; return ok },
		func(sig string) bool { return preds.rangeByExpr[sig] != nil },
		alias,
		where,
		&preds,
	)
	if usePK || ord < 0 {
		return usePK, nil, nil, nil
	}
	idx := ts.Indexes[ord]
	bestPrefix, bestRange = extractIndexPrefixAndRange(ts, idx, eqCount, useRange, preds)
	return false, idx, bestPrefix, bestRange
}

func chooseBestExplainWithoutRowIDPlan(
	ts *tableSchema,
	pkEqCount int,
	pkRange *explainRangeFlags,
	eqCols map[int]bool,
	rangeCols map[int]*explainRangeFlags,
	eqExprs map[string]bool,
	rangeExprs map[string]*explainRangeFlags,
	alias string,
	where Expr,
) (usePK bool, bestIdx *indexSchema, bestEqCount int, bestRange *explainRangeFlags) {
	return chooseBestExplainWithoutRowIDPlanWithStat4(ts, pkEqCount, pkRange, eqCols, rangeCols, eqExprs, rangeExprs, alias, where, nil)
}

func chooseBestExplainWithoutRowIDPlanWithStat4(
	ts *tableSchema,
	pkEqCount int,
	pkRange *explainRangeFlags,
	eqCols map[int]bool,
	rangeCols map[int]*explainRangeFlags,
	eqExprs map[string]bool,
	rangeExprs map[string]*explainRangeFlags,
	alias string,
	where Expr,
	concretePreds *tableIndexPredicates,
) (usePK bool, bestIdx *indexSchema, bestEqCount int, bestRange *explainRangeFlags) {
	usePK, ord, eqCount, useRange := selectBestWithoutRowIDCore(
		ts,
		pkEqCount,
		pkRange != nil,
		func(ci int) bool { return eqCols[ci] },
		func(ci int) bool { return rangeCols[ci] != nil },
		func(sig string) bool { return eqExprs[sig] },
		func(sig string) bool { return rangeExprs[sig] != nil },
		alias,
		where,
		concretePreds,
	)
	if usePK || ord < 0 {
		return usePK, nil, 0, nil
	}
	idx := ts.Indexes[ord]
	if useRange && eqCount < len(idx.ColIndices) {
		ci := idx.ColIndices[eqCount]
		if ci >= 0 {
			bestRange = rangeCols[ci]
		} else if eqCount < len(idx.ColExprs) && idx.ColExprs[eqCount] != nil {
			bestRange = rangeExprs[normalizeIndexExpr(ts, "", idx.ColExprs[eqCount])]
		}
	}
	return false, idx, eqCount, bestRange
}

// ============================================================================
// 3. Online Consistent Hot Snapshot (Engine.BackupTo & VACUUM INTO)
// ============================================================================

func (e *Engine) execVacuumStmt(ctx context.Context, stmt *VacuumStmt, params []NamedParam) (*QueryResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	root := e.rootCoordinator()
	if root.explicitTx || len(root.savepoints) > 0 || root.pager.inTx {
		return nil, fmt.Errorf("%w: cannot VACUUM from within a transaction", ErrTransactionState)
	}

	target := e
	if stmt.Schema != "" {
		var err error
		target, _, err = e.resolveDatabase(stmt.Schema)
		if err != nil {
			return nil, err
		}
	}

	if stmt.IntoExpr == nil {
		if target.pager.wal != nil {
			if _, _, _, err := target.pager.walCheckpoint("TRUNCATE"); err != nil {
				return nil, err
			}
		}
		qr, err := e.runTargetMutatingOp(target, func() (*QueryResult, error) {
			if err := target.rebuildDatabaseWithAutoVacuumInTx(ctx, target.currentAutoVacuumModeInt()); err != nil {
				return nil, err
			}
			return &QueryResult{LastID: e.getLastInsertID()}, nil
		})
		if err != nil {
			return nil, err
		}
		if target.pager.wal != nil {
			_, _, _, _ = target.pager.walCheckpoint("TRUNCATE")
		}
		return qr, nil
	}

	ec := &evalContext{ctx: ctx, engine: e, params: params}
	dstVal, err := evalExpr(ec, stmt.IntoExpr)
	if err != nil {
		return nil, err
	}
	if dstVal.IsNull() {
		return nil, fmt.Errorf("sqlite: VACUUM INTO destination path cannot be NULL")
	}
	dstPath := dstVal.AsString()
	absDst, err := e.validateBackupDestination(dstPath)
	if err != nil {
		return nil, err
	}
	if err := materializeConsistentSnapshotToFile(ctx, target.pager, target.catalog, absDst); err != nil {
		return nil, err
	}
	return &QueryResult{LastID: e.getLastInsertID()}, nil
}

// BackupTo creates a consistent, compacted, zero-freelist single-file SQLite3 hot snapshot
// of the database at dstPath (writing atomically via <dstPath>.tmp + os.Rename).
func (e *Engine) BackupTo(ctx context.Context, dstPath string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if e == nil || e.shared == nil {
		return fmt.Errorf("sqlite: database is closed")
	}

	absDst, err := e.validateBackupDestination(dstPath)
	if err != nil {
		return err
	}

	// Fast lock-free WAL snapshot path: pins maxCommittedFrame without blocking concurrent readers or writers.
	readEng, release, ok, err := e.tryAcquireWALReadSnapshot()
	if err != nil {
		return err
	}
	if ok {
		defer release()
		return materializeConsistentSnapshotToFile(ctx, readEng.pager, readEng.catalog, absDst)
	}

	// Rollback-journal / in-memory path: acquire serialized consistent access honoring ctx.Done().
	backupCaller := nextConnID.Add(1)
	if _, err := e.acquireForCaller(ctx, backupCaller); err != nil {
		return err
	}
	defer e.finishForCaller(backupCaller)

	return materializeConsistentSnapshotToFile(ctx, e.pager, e.catalog, absDst)
}

func (e *Engine) validateBackupDestination(dstPath string) (string, error) {
	trimmed := strings.TrimSpace(dstPath)
	if trimmed == "" {
		return "", fmt.Errorf("sqlite: backup destination path cannot be empty")
	}
	if strings.EqualFold(trimmed, ":memory:") {
		return "", fmt.Errorf("sqlite: backup destination path cannot be :memory:")
	}

	absDst, err := filepath.Abs(filepath.Clean(dstPath))
	if err != nil {
		return "", err
	}
	dstInfo, dstStatErr := os.Stat(absDst)
	if dstStatErr == nil && dstInfo.IsDir() {
		return "", fmt.Errorf("sqlite: backup destination %q is a directory", dstPath)
	}

	activePaths := e.collectActiveDatabaseFilePaths()
	for _, ap := range activePaths {
		if ap == "" {
			continue
		}
		absActive, aerr := filepath.Abs(filepath.Clean(ap))
		if aerr == nil && absActive == absDst {
			return "", fmt.Errorf("sqlite: cannot overwrite active open database path %q", dstPath)
		}
		if dstStatErr == nil {
			if aInfo, serr := os.Stat(ap); serr == nil && os.SameFile(aInfo, dstInfo) {
				return "", fmt.Errorf("sqlite: cannot overwrite active open database file %q", dstPath)
			}
		}
	}
	return absDst, nil
}

func (e *Engine) collectActiveDatabaseFilePaths() []string {
	var paths []string
	addEngPaths := func(eng *Engine) {
		if eng == nil || eng.pager == nil || eng.pager.inMemory {
			return
		}
		p := strings.TrimSpace(eng.pager.path)
		if p == "" || p == ":memory:" {
			return
		}
		paths = append(paths, p, p+"-wal", p+"-journal")
	}

	root := e.rootCoordinator()
	addEngPaths(root)
	if root != e {
		addEngPaths(e)
	}
	if root.shared != nil {
		root.shared.attachMu.RLock()
		for _, att := range root.shared.attached {
			addEngPaths(att.engine)
		}
		addEngPaths(root.shared.tempEngine)
		root.shared.attachMu.RUnlock()
	}
	return paths
}

func materializeConsistentSnapshotToFile(ctx context.Context, snapPager *pager, snapCat *catalog, absDst string) (retErr error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	parentDir := filepath.Dir(absDst)
	if err := os.MkdirAll(parentDir, 0o755); err != nil {
		return err
	}

	tmpPath := absDst + ".tmp"
	_ = os.Remove(tmpPath)
	_ = os.Remove(tmpPath + "-wal")
	_ = os.Remove(tmpPath + "-journal")

	var dstPager *pager
	defer func() {
		if dstPager != nil {
			_ = dstPager.close()
		}
		if retErr != nil {
			_ = os.Remove(tmpPath)
			_ = os.Remove(tmpPath + "-wal")
			_ = os.Remove(tmpPath + "-journal")
		}
	}()

	var err error
	dstPager, err = openPager(tmpPath, false)
	if err != nil {
		return err
	}
	if err := dstPager.beginTx(); err != nil {
		return err
	}

	snapHdr := snapPager.currentHeader()
	dstPager.txHeader.UserVersion = snapHdr.UserVersion
	dstPager.txHeader.ApplicationID = snapHdr.ApplicationID
	dstPager.txHeader.SchemaFormat = 4

	for _, obj := range snapCat.objects {
		if err := ctx.Err(); err != nil {
			return err
		}
		sqlVal := NullValue()
		if obj.HasSQL {
			sqlVal = TextValue(obj.SQL)
		}

		switch strings.ToLower(obj.Type) {
		case "table":
			if obj.RootPage == 0 {
				// Virtual table schema declaration (rootpage = 0); shadow tables carry B-Tree storage.
				if _, err := dstPager.insertSchemaEntry("table", obj.Name, obj.TblName, 0, sqlVal); err != nil {
					return err
				}
				continue
			}

			ts := snapCat.tables[strings.ToLower(obj.Name)]
			newRoot, err := dstPager.allocPage()
			if err != nil {
				return err
			}
			rootType := byte(PageTypeLeafTable)
			if ts != nil && ts.WithoutRowID {
				rootType = PageTypeLeafIndex
			}
			if err := dstPager.initBTreeRootPage(newRoot, rootType); err != nil {
				return err
			}
			if _, err := dstPager.insertSchemaEntry("table", obj.Name, obj.TblName, newRoot, sqlVal); err != nil {
				return err
			}

			if ts != nil && ts.WithoutRowID {
				pkCount := len(ts.PKColIndices)
				pkDesc := ts.PKDesc
				err = snapPager.indexBTreeScan(obj.RootPage, func(keys []Value) (bool, error) {
					if cerr := ctx.Err(); cerr != nil {
						return false, cerr
					}
					if ierr := dstPager.insertIndexKeyCount(newRoot, keys, pkCount, pkDesc); ierr != nil {
						return false, ierr
					}
					return true, nil
				})
				if err != nil {
					return err
				}
			} else {
				err = snapPager.tableScan(obj.RootPage, func(rowid int64, payload []byte) (bool, error) {
					if cerr := ctx.Err(); cerr != nil {
						return false, cerr
					}
					if _, ierr := dstPager.tableInsert(newRoot, rowid, payload, false); ierr != nil {
						return false, ierr
					}
					return true, nil
				})
				if err != nil {
					return err
				}
			}

		case "index":
			newIdxRoot, err := dstPager.allocPage()
			if err != nil {
				return err
			}
			if err := dstPager.initBTreeRootPage(newIdxRoot, PageTypeLeafIndex); err != nil {
				return err
			}
			if _, err := dstPager.insertSchemaEntry("index", obj.Name, obj.TblName, newIdxRoot, sqlVal); err != nil {
				return err
			}

			var fullDesc []bool
			if ts := snapCat.tables[strings.ToLower(obj.TblName)]; ts != nil {
				var matchedIdx *indexSchema
				for _, cand := range ts.Indexes {
					if cand.SchemaRowID == obj.RowID || strings.EqualFold(cand.Name, obj.Name) {
						matchedIdx = cand
						break
					}
				}
				if matchedIdx != nil {
					if ts.WithoutRowID {
						_, fullDesc, _ = withoutRowIDSecondaryLayout(ts, matchedIdx)
					} else {
						fullDesc = make([]bool, len(matchedIdx.Desc)+1)
						copy(fullDesc, matchedIdx.Desc)
					}
				}
			}

			err = snapPager.indexBTreeScan(obj.RootPage, func(keys []Value) (bool, error) {
				if cerr := ctx.Err(); cerr != nil {
					return false, cerr
				}
				if ierr := dstPager.insertIndexKeyCount(newIdxRoot, keys, len(keys), fullDesc); ierr != nil {
					return false, ierr
				}
				return true, nil
			})
			if err != nil {
				return err
			}

		case "view", "trigger":
			if _, err := dstPager.insertSchemaEntry(obj.Type, obj.Name, obj.TblName, 0, sqlVal); err != nil {
				return err
			}
		}
	}

	if err := dstPager.syncTxHeaderToPage1(); err != nil {
		return err
	}
	if err := dstPager.commitTx(); err != nil {
		return err
	}
	if dstPager.file != nil {
		if err := dstPager.file.Sync(); err != nil {
			return err
		}
	}
	if err := dstPager.close(); err != nil {
		dstPager = nil
		return err
	}
	dstPager = nil

	if err := ctx.Err(); err != nil {
		return err
	}

	// Remove any stale sidecar files if replacing a non-active previous backup file, then rename atomically.
	_ = os.Remove(absDst + "-wal")
	_ = os.Remove(absDst + "-journal")
	if err := os.Rename(tmpPath, absDst); err != nil {
		return err
	}
	return nil
}
