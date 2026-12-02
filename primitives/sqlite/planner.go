package sqlite

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// ExecResult summarizes the outcome of a non-query statement execution.
type ExecResult struct {
	LastInsertID int64
	RowsAffected int64
}

// QueryResult holds column metadata and materialized rows from a SELECT, PRAGMA, or RETURNING statement.
type QueryResult struct {
	Columns  []string
	ColTypes []string
	Rows     [][]Value
	LastID   int64
	Affected int64
}

func encodeTableRow(ts *tableSchema, logicalVals []Value) []byte {
	physCols := ts.physicalCols()
	stored := make([]Value, len(physCols))
	for pSlot, lIdx := range physCols {
		if lIdx == ts.RowIDColIdx {
			// SQLite stores NULL in the record slot of an INTEGER PRIMARY KEY (rowid alias).
			stored[pSlot] = NullValue()
		} else if lIdx < len(logicalVals) {
			stored[pSlot] = logicalVals[lIdx]
		} else {
			stored[pSlot] = NullValue()
		}
	}
	return EncodeRecord(stored)
}

func decodeTableRow(ts *tableSchema, rowid int64, payload []byte) ([]Value, error) {
	return decodeTableRowProjectedInto(nil, ts, rowid, payload, ^uint64(0))
}

func extractIndexKeyCols(idx *indexSchema, logicalVals []Value) []Value {
	keys := make([]Value, len(idx.ColIndices))
	for i, ci := range idx.ColIndices {
		if ci >= 0 && ci < len(logicalVals) {
			keys[i] = logicalVals[ci]
		} else {
			keys[i] = NullValue()
		}
	}
	return keys
}

func (e *Engine) nextAutoRowID(ts *tableSchema) (int64, error) {
	maxID, ok, err := e.pager.tableMaxRowID(ts.RootPage)
	if err != nil {
		return 0, err
	}
	next := int64(1)
	if ok && maxID >= 0 {
		next = maxID + 1
	}
	if ts.AutoIncrement {
		seqVal, found, err := e.readSqliteSequence(ts.Name)
		if err != nil {
			return 0, err
		}
		if found && seqVal+1 > next {
			next = seqVal + 1
		}
	}
	return next, nil
}

func (e *Engine) readSqliteSequence(tblName string) (int64, bool, error) {
	seqTbl := e.catalog.tables["sqlite_sequence"]
	if seqTbl == nil {
		return 0, false, nil
	}
	var seq int64
	var found bool
	err := e.pager.tableScan(seqTbl.RootPage, func(rowid int64, payload []byte) (bool, error) {
		vals, err := decodeTableRow(seqTbl, rowid, payload)
		if err != nil {
			return false, err
		}
		if len(vals) >= 2 && strings.EqualFold(vals[0].AsString(), tblName) {
			seq = toNumericValue(vals[1]).Int64()
			found = true
			return false, nil
		}
		return true, nil
	})
	return seq, found, err
}

func (e *Engine) updateSqliteSequence(tblName string, insertedRowID int64) error {
	seqTbl := e.catalog.tables["sqlite_sequence"]
	if seqTbl == nil {
		return nil
	}
	var existingRowID int64
	var existingSeq int64
	var found bool
	err := e.pager.tableScan(seqTbl.RootPage, func(rowid int64, payload []byte) (bool, error) {
		vals, err := decodeTableRow(seqTbl, rowid, payload)
		if err != nil {
			return false, err
		}
		if len(vals) >= 2 && strings.EqualFold(vals[0].AsString(), tblName) {
			existingRowID = rowid
			existingSeq = toNumericValue(vals[1]).Int64()
			found = true
			return false, nil
		}
		return true, nil
	})
	if err != nil {
		return err
	}
	if found {
		if insertedRowID > existingSeq {
			rec := EncodeRecord([]Value{TextValue(tblName), IntValue(insertedRowID)})
			_, err = e.pager.tableInsert(seqTbl.RootPage, existingRowID, rec, true)
			return err
		}
		return nil
	}
	maxID, ok, err := e.pager.tableMaxRowID(seqTbl.RootPage)
	if err != nil {
		return err
	}
	rid := int64(1)
	if ok {
		rid = maxID + 1
	}
	rec := EncodeRecord([]Value{TextValue(tblName), IntValue(insertedRowID)})
	_, err = e.pager.tableInsert(seqTbl.RootPage, rid, rec, false)
	return err
}

func (e *Engine) deleteSqliteSequence(tblName string) error {
	seqTbl := e.catalog.tables["sqlite_sequence"]
	if seqTbl == nil {
		return nil
	}
	var delIDs []int64
	err := e.pager.tableScan(seqTbl.RootPage, func(rowid int64, payload []byte) (bool, error) {
		vals, err := decodeTableRow(seqTbl, rowid, payload)
		if err != nil {
			return false, err
		}
		if len(vals) >= 1 && strings.EqualFold(vals[0].AsString(), tblName) {
			delIDs = append(delIDs, rowid)
		}
		return true, nil
	})
	if err != nil {
		return err
	}
	for _, rid := range delIDs {
		if _, err := e.pager.tableDelete(seqTbl.RootPage, rid); err != nil {
			return err
		}
	}
	return nil
}

// ============================================================================
// DDL Execution
// ============================================================================

func (e *Engine) execCreateTable(stmt *CreateTableStmt) error {
	low := strings.ToLower(stmt.Name)
	if low == "sqlite_schema" || low == "sqlite_master" || isSQLiteDbPageTable(low) {
		return fmt.Errorf("%w: table %s may not be created", ErrSyntax, stmt.Name)
	}
	if e.catalog.tables[low] != nil || e.catalog.views[low] != nil || e.catalog.vtabs[low] != nil {
		if stmt.IfNotExists {
			return nil
		}
		return fmt.Errorf("sqlite: table %s already exists", stmt.Name)
	}

	rootPg, err := e.pager.allocBTreeRootPage(e.catalog)
	if err != nil {
		return err
	}
	rootType := byte(PageTypeLeafTable)
	if stmt.WithoutRowID {
		rootType = PageTypeLeafIndex
	}
	if err := e.pager.initBTreeRootPage(rootPg, rootType); err != nil {
		return err
	}

	ts, autoSpecs, err := buildTableSchemaFromAST(0, rootPg, stmt.RawSQL, stmt)
	if err != nil {
		return err
	}

	if _, err := e.pager.insertSchemaEntry("table", stmt.Name, stmt.Name, rootPg, TextValue(stmt.RawSQL)); err != nil {
		return err
	}

	for _, spec := range autoSpecs {
		if spec.isClusteredPK {
			continue
		}
		idxRoot, err := e.pager.allocBTreeRootPage(e.catalog)
		if err != nil {
			return err
		}
		if err := e.pager.initBTreeRootPage(idxRoot, PageTypeLeafIndex); err != nil {
			return err
		}
		autoName := fmt.Sprintf("sqlite_autoindex_%s_%d", stmt.Name, spec.seq)
		if _, err := e.pager.insertSchemaEntry("index", autoName, stmt.Name, idxRoot, NullValue()); err != nil {
			return err
		}
	}

	if ts.AutoIncrement && e.catalog.tables["sqlite_sequence"] == nil {
		seqRoot, err := e.pager.allocBTreeRootPage(e.catalog)
		if err != nil {
			return err
		}
		if err := e.pager.initBTreeRootPage(seqRoot, PageTypeLeafTable); err != nil {
			return err
		}
		const seqSQL = "CREATE TABLE sqlite_sequence(name,seq)"
		if _, err := e.pager.insertSchemaEntry("table", "sqlite_sequence", "sqlite_sequence", seqRoot, TextValue(seqSQL)); err != nil {
			return err
		}
	}

	return e.reloadCatalog()
}

func (e *Engine) execDropTable(stmt *DropTableStmt) error {
	low := strings.ToLower(stmt.Name)
	if low == "sqlite_schema" || low == "sqlite_master" || isSQLiteDbPageTable(low) {
		return fmt.Errorf("sqlite: table %s may not be dropped", stmt.Name)
	}
	if vt := e.catalog.vtabs[low]; vt != nil {
		return e.execDropVirtualTable(vt)
	}
	if e.catalog.views[low] != nil {
		return fmt.Errorf("sqlite: use DROP VIEW to delete view %s", stmt.Name)
	}
	ts := e.catalog.tables[low]
	if ts == nil {
		if stmt.IfExists {
			return nil
		}
		return fmt.Errorf("%w: %s", ErrNoSuchTable, stmt.Name)
	}

	if err := e.dropTriggersForObject(ts.Name); err != nil {
		return err
	}

	for _, idx := range ts.Indexes {
		if err := e.pager.deleteSchemaEntry(idx.SchemaRowID); err != nil {
			return err
		}
		if err := e.pager.freeBTreeWithRoot(idx.RootPage, e.catalog); err != nil {
			return err
		}
	}
	if err := e.pager.deleteSchemaEntry(ts.SchemaRowID); err != nil {
		return err
	}
	if err := e.pager.freeBTreeWithRoot(ts.RootPage, e.catalog); err != nil {
		return err
	}
	if err := e.deleteSqliteSequence(ts.Name); err != nil {
		return err
	}
	if !strings.EqualFold(ts.Name, "sqlite_stat1") {
		if err := e.deleteStat1ForTable(ts.Name); err != nil {
			return err
		}
	}
	if !strings.EqualFold(ts.Name, "sqlite_stat4") {
		if err := e.deleteStat4ForTable(ts.Name); err != nil {
			return err
		}
	}
	return e.reloadCatalog()
}

func (e *Engine) execCreateIndex(stmt *CreateIndexStmt) error {
	idxLow := strings.ToLower(stmt.Name)
	if e.catalog.indexes[idxLow] != nil {
		if stmt.IfNotExists {
			return nil
		}
		return fmt.Errorf("sqlite: index %s already exists", stmt.Name)
	}
	ts := e.catalog.tables[strings.ToLower(stmt.Table)]
	if ts == nil {
		return fmt.Errorf("%w: %s", ErrNoSuchTable, stmt.Table)
	}
	if err := validateCreateIndexStmt(ts, stmt); err != nil {
		return err
	}

	idxRoot, err := e.pager.allocBTreeRootPage(e.catalog)
	if err != nil {
		return err
	}
	if err := e.pager.initBTreeRootPage(idxRoot, PageTypeLeafIndex); err != nil {
		return err
	}
	if _, err := e.pager.insertSchemaEntry("index", stmt.Name, ts.Name, idxRoot, TextValue(stmt.RawSQL)); err != nil {
		return err
	}

	idxSchema := buildIndexSchema(0, stmt.Name, ts, idxRoot, stmt.Unique, false, stmt.Columns, stmt.Where, stmt.RawSQL)

	// Backfill existing rows from ts into the new index B-Tree.
	if ts.WithoutRowID {
		err = e.pager.clusteredScan(ts.RootPage, ts, func(_ []Value, vals []Value) (bool, error) {
			if err := withoutRowIDSecondaryInsert(e.pager, ts, idxSchema, vals); err != nil {
				return false, err
			}
			return true, nil
		})
	} else {
		err = e.pager.tableScan(ts.RootPage, func(rowid int64, payload []byte) (bool, error) {
			vals, err := decodeTableRow(ts, rowid, payload)
			if err != nil {
				return false, err
			}
			matched, err := indexRowMatchesWhere(ts, idxSchema, rowid, true, vals)
			if err != nil {
				return false, err
			}
			if !matched {
				return true, nil
			}
			keys, err := evalIndexKeyCols(ts, idxSchema, rowid, true, vals)
			if err != nil {
				return false, err
			}
			if err := e.pager.indexInsert(idxRoot, keys, rowid, stmt.Unique, idxSchema.Desc, stmt.Name); err != nil {
				return false, err
			}
			return true, nil
		})
	}
	if err != nil {
		return err
	}

	return e.reloadCatalog()
}

func (e *Engine) execDropIndex(stmt *DropIndexStmt) error {
	idx := e.catalog.indexes[strings.ToLower(stmt.Name)]
	if idx == nil {
		if stmt.IfExists {
			return nil
		}
		return fmt.Errorf("sqlite: no such index: %s", stmt.Name)
	}
	if idx.AutoIndex {
		return fmt.Errorf("sqlite: index associated with UNIQUE or PRIMARY KEY constraint cannot be dropped")
	}
	if err := e.pager.deleteSchemaEntry(idx.SchemaRowID); err != nil {
		return err
	}
	if err := e.pager.freeBTreeWithRoot(idx.RootPage, e.catalog); err != nil {
		return err
	}
	if err := e.deleteStat1ForIndex(idx.Table, idx.Name); err != nil {
		return err
	}
	if err := e.deleteStat4ForIndex(idx.Table, idx.Name); err != nil {
		return err
	}
	return e.reloadCatalog()
}

// ============================================================================
// Constraint Enforcement Helpers
// ============================================================================

func singleTableBinding(ts *tableSchema, alias string) []tableBinding {
	names := make([]string, len(ts.Columns))
	for i, c := range ts.Columns {
		names[i] = c.Name
	}
	return []tableBinding{{
		schema:    ts,
		tableName: ts.Name,
		alias:     alias,
		colNames:  names,
		colIndex:  ts.ColIndex,
	}}
}

func (e *Engine) validateRowConstraints(ctx context.Context, ts *tableSchema, rowid int64, logicalVals []Value, params []NamedParam) error {
	if err := validateStrictRowTypes(ts, logicalVals); err != nil {
		return err
	}
	for i, col := range ts.Columns {
		if col.NotNull && logicalVals[i].IsNull() {
			return fmt.Errorf("%w: NOT NULL constraint failed: %s.%s", ErrConstraint, ts.Name, col.Name)
		}
	}
	if len(ts.Checks) > 0 {
		ec := &evalContext{
			ctx:      ctx,
			engine:   e,
			params:   params,
			bindings: singleTableBinding(ts, ""),
			row:      &evalRow{slices: []rowSlice{{rowid: rowid, hasRowID: !ts.WithoutRowID, values: logicalVals}}},
		}
		for _, chk := range ts.Checks {
			v, err := evalExpr(ec, chk)
			if err != nil {
				return err
			}
			// In SQLite, CHECK passes if expression is NULL or non-zero; fails ONLY if definitively false (0).
			b, isNull := evalTruth(v)
			if !isNull && !b {
				return fmt.Errorf("%w: CHECK constraint failed: %s", ErrConstraint, ts.Name)
			}
		}
	}
	return nil
}

// ============================================================================
// DML Execution: INSERT, UPDATE, DELETE
// ============================================================================

type uniquenessConflict struct {
	rowid   int64
	idx     *indexSchema
	colSet  map[string]bool
	summary string
}

func (e *Engine) findUniquenessConflict(ts *tableSchema, rowid int64, explicitRowID bool, logicalVals []Value, ignoreRowID int64) (*uniquenessConflict, error) {
	if explicitRowID && rowid != ignoreRowID {
		_, exists, err := e.pager.tableGet(ts.RootPage, rowid)
		if err != nil {
			return nil, err
		}
		if exists {
			cols := make(map[string]bool)
			summary := "rowid"
			if ts.RowIDColIdx >= 0 {
				cName := ts.Columns[ts.RowIDColIdx].Name
				cols[strings.ToLower(cName)] = true
				summary = ts.Name + "." + cName
			}
			return &uniquenessConflict{rowid: rowid, colSet: cols, summary: summary}, nil
		}
	}

	for _, idx := range ts.Indexes {
		if !idx.Unique || len(idx.ColIndices) == 0 {
			continue
		}
		matched, err := indexRowMatchesWhere(ts, idx, rowid, true, logicalVals)
		if err != nil {
			return nil, err
		}
		if !matched {
			continue
		}
		keys, err := evalIndexKeyCols(ts, idx, rowid, true, logicalVals)
		if err != nil {
			return nil, err
		}
		allNonNull := true
		for _, kv := range keys {
			if kv.IsNull() {
				allNonNull = false
				break
			}
		}
		if !allNonNull {
			continue
		}
		var foundID int64
		var conflict bool
		err = e.pager.indexLookupEqual(idx.RootPage, keys, idx.Desc, func(_ []Value, existingID int64) (bool, error) {
			if existingID != ignoreRowID {
				foundID = existingID
				conflict = true
				return false, nil
			}
			return true, nil
		})
		if err != nil {
			return nil, err
		}
		if conflict {
			cols, summary := formatConflictSummaryForIndex(ts, idx)
			return &uniquenessConflict{
				rowid:   foundID,
				idx:     idx,
				colSet:  cols,
				summary: summary,
			}, nil
		}
	}

	return nil, nil
}

func upsertTargetMatches(targetCols []string, conflictCols map[string]bool) bool {
	if len(targetCols) == 0 {
		return true
	}
	if len(targetCols) != len(conflictCols) {
		return false
	}
	for _, tc := range targetCols {
		if !conflictCols[strings.ToLower(tc)] {
			return false
		}
	}
	return true
}

func (e *Engine) execInsert(ctx context.Context, stmt *InsertStmt, params []NamedParam) (*QueryResult, error) {
	tblLow := strings.ToLower(stmt.Table)
	if vt := e.catalog.vtabs[tblLow]; vt != nil {
		if isRTreeVTab(vt) {
			return e.execInsertRTree(ctx, vt, stmt, params)
		}
		return e.execInsertFTS(ctx, vt, stmt, params)
	}
	if vs := e.catalog.views[tblLow]; vs != nil {
		return e.execInsertView(ctx, vs, stmt, params)
	}
	ts := e.catalog.tables[tblLow]
	if ts == nil {
		return nil, fmt.Errorf("%w: %s", ErrNoSuchTable, stmt.Table)
	}
	if ts.WithoutRowID {
		return e.execInsertWithoutRowID(ctx, ts, stmt, params)
	}
	var targetColIdx []int
	explicitRowIDSlot := -1
	if len(stmt.Columns) == 0 {
		wCols := ts.writableCols()
		targetColIdx = make([]int, len(wCols))
		copy(targetColIdx, wCols)
	} else {
		targetColIdx = make([]int, len(stmt.Columns))
		seen := make(map[int]bool, len(stmt.Columns))
		for i, cname := range stmt.Columns {
			cLow := strings.ToLower(cname)
			ci, ok := ts.ColIndex[cLow]
			if !ok {
				if isRowIDPseudoCol(cLow) {
					if explicitRowIDSlot >= 0 || (ts.RowIDColIdx >= 0 && seen[ts.RowIDColIdx]) {
						return nil, fmt.Errorf("%w: duplicate rowid column %s in INSERT", ErrSyntax, cname)
					}
					explicitRowIDSlot = i
					targetColIdx[i] = -1
					continue
				}
				return nil, fmt.Errorf("%w: %s", ErrNoSuchColumn, cname)
			}
			if ts.Columns[ci].IsGenerated {
				return nil, fmt.Errorf("%w: cannot INSERT into generated column %q", ErrConstraint, ts.Columns[ci].Name)
			}
			if seen[ci] || (ci == ts.RowIDColIdx && explicitRowIDSlot >= 0) {
				return nil, fmt.Errorf("%w: duplicate column %s in INSERT", ErrSyntax, cname)
			}
			seen[ci] = true
			targetColIdx[i] = ci
		}
	}
	if stmt.Upsert != nil {
		if err := validateUpsertTarget(ts, stmt.Alias, stmt.Upsert); err != nil {
			return nil, err
		}
		if !stmt.Upsert.DoNothing {
			for _, a := range stmt.Upsert.Assignments {
				if ci, ok := ts.ColIndex[strings.ToLower(a.Column)]; ok && ts.Columns[ci].IsGenerated {
					return nil, fmt.Errorf("%w: cannot UPDATE generated column %q", ErrConstraint, ts.Columns[ci].Name)
				}
			}
		}
	}

	// Materialize source value tuples
	var inputRows [][]Value
	baseEC := &evalContext{ctx: ctx, engine: e, params: params}

	if stmt.DefaultValues {
		inputRows = [][]Value{nil}
	} else if stmt.Select != nil {
		selRes, err := e.execSelectInternal(ctx, stmt.Select, params)
		if err != nil {
			return nil, err
		}
		if len(selRes.Columns) != len(targetColIdx) {
			return nil, fmt.Errorf("%w: INSERT has %d target columns but SELECT returns %d",
				ErrSyntax, len(targetColIdx), len(selRes.Columns))
		}
		inputRows = selRes.Rows
	} else {
		inputRows = make([][]Value, len(stmt.Values))
		for ri, exprList := range stmt.Values {
			if len(exprList) != len(targetColIdx) {
				return nil, fmt.Errorf("%w: %d values for %d columns", ErrSyntax, len(exprList), len(targetColIdx))
			}
			vals := make([]Value, len(exprList))
			for ci, ex := range exprList {
				v, err := evalExpr(baseEC, ex)
				if err != nil {
					return nil, err
				}
				vals[ci] = v
			}
			inputRows[ri] = vals
		}
	}

	var retCols []string
	var retRows [][]Value
	if len(stmt.Returning) > 0 {
		retCols = buildReturningHeader(ts, stmt.Alias, stmt.Returning)
	}

	var rowsAffected int64
	root := e.rootCoordinator()
	var lastID int64 = root.getLastInsertID()

	for _, tup := range inputRows {
		if err := ctx.Err(); err != nil {
			return nil, err
		}

		logicalVals := make([]Value, len(ts.Columns))
		supplied := make([]bool, len(ts.Columns))
		var explicitPseudoRowID Value
		hasExplicitPseudoRowID := false
		if !stmt.DefaultValues {
			for i, ci := range targetColIdx {
				if ci < 0 {
					explicitPseudoRowID = tup[i]
					hasExplicitPseudoRowID = true
					continue
				}
				logicalVals[ci] = tup[i]
				supplied[ci] = true
			}
		}

		// Fill defaults for unsupplied columns
		for i, col := range ts.Columns {
			if !supplied[i] {
				if col.HasDefault && col.DefaultExpr != nil {
					dv, err := evalExpr(baseEC, col.DefaultExpr)
					if err != nil {
						return nil, err
					}
					logicalVals[i] = dv
				} else {
					logicalVals[i] = NullValue()
				}
			}
		}

		// Resolve rowid vs INTEGER PRIMARY KEY alias
		var rowid int64
		explicitRowID := false
		if hasExplicitPseudoRowID && !explicitPseudoRowID.IsNull() {
			coerced := ApplyAffinity(explicitPseudoRowID, AffinityInteger)
			if coerced.Kind() != KindInt64 {
				return nil, strictRowIDMismatchErr(ts, ts.RowIDColIdx, explicitPseudoRowID, "rowid must be integer")
			}
			rowid = coerced.Int64()
			if ts.RowIDColIdx >= 0 {
				logicalVals[ts.RowIDColIdx] = IntValue(rowid)
			}
			explicitRowID = true
		} else if ts.RowIDColIdx >= 0 && !logicalVals[ts.RowIDColIdx].IsNull() {
			coerced := ApplyAffinity(logicalVals[ts.RowIDColIdx], AffinityInteger)
			if coerced.Kind() != KindInt64 {
				return nil, strictRowIDMismatchErr(ts, ts.RowIDColIdx, logicalVals[ts.RowIDColIdx], "INTEGER PRIMARY KEY must be integer")
			}
			rowid = coerced.Int64()
			logicalVals[ts.RowIDColIdx] = IntValue(rowid)
			explicitRowID = true
		} else {
			var err error
			rowid, err = e.nextAutoRowID(ts)
			if err != nil {
				return nil, err
			}
			if ts.RowIDColIdx >= 0 {
				logicalVals[ts.RowIDColIdx] = IntValue(rowid)
			}
		}

		// Apply column affinities
		for i, col := range ts.Columns {
			if i == ts.RowIDColIdx || col.IsGenerated {
				continue
			}
			logicalVals[i] = applyColumnValueAffinity(col, logicalVals[i])
		}
		if err := e.computeAllGeneratedColumns(ctx, ts, rowid, true, logicalVals); err != nil {
			return nil, err
		}

		// Fire BEFORE INSERT triggers (with defaults and column affinities resolved in NEW.*)
		beforeScope := &triggerRowScope{
			hasNew:      true,
			newRowID:    rowid,
			hasNewRowID: explicitRowID,
			newCols:     buildTriggerColMap(ts.Columns, logicalVals),
		}
		skippedBefore, err := e.fireRowTriggers(ctx, ts.Name, TriggerBefore, TriggerInsert, nil, beforeScope)
		if err != nil {
			return nil, err
		}
		if skippedBefore {
			continue
		}

		// If rowid was auto-assigned and a BEFORE INSERT trigger inserted into ts, advance auto-rowid cleanly.
		if !explicitRowID {
			if _, existsNow, err := e.pager.tableGet(ts.RootPage, rowid); err == nil && existsNow {
				rowid, err = e.nextAutoRowID(ts)
				if err != nil {
					return nil, err
				}
				if ts.RowIDColIdx >= 0 {
					logicalVals[ts.RowIDColIdx] = IntValue(rowid)
					if err := e.computeAllGeneratedColumns(ctx, ts, rowid, true, logicalVals); err != nil {
						return nil, err
					}
				}
			}
		}

		if err := validateStrictRowTypes(ts, logicalVals); err != nil {
			return nil, err
		}

		// Check uniqueness conflicts first so ON CONFLICT can intercept them cleanly.
		conflict, err := e.findUniquenessConflict(ts, rowid, explicitRowID, logicalVals, -1<<63)
		if err != nil {
			return nil, err
		}

		if conflict != nil {
			if stmt.Upsert != nil {
				matchedUpsert := (conflict.idx == nil && upsertMatchesPK(ts, stmt.Alias, stmt.Upsert)) ||
					(conflict.idx != nil && upsertMatchesUniqueIndex(ts, stmt.Alias, stmt.Upsert, conflict.idx))
				if !matchedUpsert {
					return nil, fmt.Errorf("%w: UNIQUE constraint failed: %s", ErrConstraint, conflict.summary)
				}
				if stmt.Upsert.DoNothing {
					continue
				}
				// DO UPDATE SET ...
				rawExisting, ok, err := e.pager.tableGet(ts.RootPage, conflict.rowid)
				if err != nil || !ok {
					return nil, fmt.Errorf("sqlite: conflict row %d vanished: %w", conflict.rowid, err)
				}
				existingVals, err := decodeTableRow(ts, conflict.rowid, rawExisting)
				if err != nil {
					return nil, err
				}
				exclMap := make(map[string]Value, len(ts.Columns))
				for i, c := range ts.Columns {
					exclMap[strings.ToLower(c.Name)] = logicalVals[i]
				}
				upEC := &evalContext{
					ctx:      ctx,
					engine:   e,
					params:   params,
					bindings: singleTableBinding(ts, stmt.Alias),
					row:      &evalRow{slices: []rowSlice{{rowid: conflict.rowid, hasRowID: true, values: existingVals}}},
					excluded: exclMap,
				}
				if stmt.Upsert.Where != nil {
					wv, err := evalExpr(upEC, stmt.Upsert.Where)
					if err != nil {
						return nil, err
					}
					if !isTruthyWhere(wv) {
						continue
					}
				}
				newRowID, updatedVals, err := e.evalRowAssignments(upEC, ts, conflict.rowid, existingVals, stmt.Upsert.Assignments)
				if err != nil {
					return nil, err
				}
				upsertModCols := make(map[string]bool, len(stmt.Upsert.Assignments))
				for _, a := range stmt.Upsert.Assignments {
					cLow := strings.ToLower(a.Column)
					upsertModCols[cLow] = true
					if isRowIDPseudoCol(cLow) && ts.RowIDColIdx >= 0 {
						upsertModCols[strings.ToLower(ts.Columns[ts.RowIDColIdx].Name)] = true
					}
				}
				upScope := &triggerRowScope{
					hasOld:      true,
					oldRowID:    conflict.rowid,
					hasOldRowID: true,
					oldCols:     buildTriggerColMap(ts.Columns, existingVals),
					hasNew:      true,
					newRowID:    newRowID,
					hasNewRowID: true,
					newCols:     buildTriggerColMap(ts.Columns, updatedVals),
				}
				skippedUpsert, err := e.fireRowTriggers(ctx, ts.Name, TriggerBefore, TriggerUpdate, upsertModCols, upScope)
				if err != nil {
					return nil, err
				}
				if skippedUpsert {
					continue
				}
				if err := e.updateSingleRow(ctx, ts, conflict.rowid, existingVals, newRowID, updatedVals, params); err != nil {
					return nil, err
				}
				rowsAffected++
				if _, err := e.fireRowTriggers(ctx, ts.Name, TriggerAfter, TriggerUpdate, upsertModCols, upScope); err != nil {
					return nil, err
				}
				if len(stmt.Returning) > 0 {
					rRow, err := e.evalReturningRow(ctx, ts, stmt.Alias, newRowID, updatedVals, stmt.Returning, params)
					if err != nil {
						return nil, err
					}
					retRows = append(retRows, rRow)
				}
				continue
			}

			switch stmt.OrAction {
			case ConflictIgnore:
				continue
			case ConflictReplace:
				// Delete all conflicting rows and re-check until clear.
				for conflict != nil {
					rawOld, ok, err := e.pager.tableGet(ts.RootPage, conflict.rowid)
					if err != nil {
						return nil, err
					}
					if ok {
						oldVals, err := decodeTableRow(ts, conflict.rowid, rawOld)
						if err != nil {
							return nil, err
						}
						if err := e.deleteSingleRowWithDepth(ctx, ts, conflict.rowid, oldVals, params, 0); err != nil {
							return nil, err
						}
					}
					conflict, err = e.findUniquenessConflict(ts, rowid, true, logicalVals, -1<<63)
					if err != nil {
						return nil, err
					}
				}
			default:
				return nil, fmt.Errorf("%w: UNIQUE constraint failed: %s", ErrConstraint, conflict.summary)
			}
		}

		// Validate NOT NULL and CHECK constraints prior to insert so INSERT OR IGNORE can skip cleanly.
		if err := e.validateRowConstraints(ctx, ts, rowid, logicalVals, params); err != nil {
			if stmt.OrAction == ConflictIgnore {
				continue
			}
			return nil, err
		}

		// Write to table B-Tree and secondary/auto indexes
		e.recordSessionBaselineInsert(ts, logicalVals)
		if _, err := e.pager.tableInsert(ts.RootPage, rowid, encodeTableRow(ts, logicalVals), false); err != nil {
			return nil, err
		}
		for _, idx := range ts.Indexes {
			matched, err := indexRowMatchesWhere(ts, idx, rowid, true, logicalVals)
			if err != nil {
				return nil, err
			}
			if !matched {
				continue
			}
			keys, err := evalIndexKeyCols(ts, idx, rowid, true, logicalVals)
			if err != nil {
				return nil, err
			}
			if err := e.pager.indexInsert(idx.RootPage, keys, rowid, idx.Unique, idx.Desc, idx.Name); err != nil {
				return nil, err
			}
		}
		// Validate enforced FOREIGN KEY constraints after B-Tree insert (enabling self-referential inserts;
		// any violation aborts the statement and rolls back via runMutatingOp).
		if err := e.validateChildForeignKeys(ts, logicalVals); err != nil {
			return nil, err
		}
		if ts.AutoIncrement {
			if err := e.updateSqliteSequence(ts.Name, rowid); err != nil {
				return nil, err
			}
		}

		lastID = rowid
		e.setLastInsertID(rowid)
		root.setLastInsertID(rowid)
		rowsAffected++

		// Fire AFTER INSERT triggers with the newly assigned rowid and INTEGER PRIMARY KEY populated in NEW.*
		afterScope := &triggerRowScope{
			hasNew:      true,
			newRowID:    rowid,
			hasNewRowID: true,
			newCols:     buildTriggerColMap(ts.Columns, logicalVals),
		}
		if _, err := e.fireRowTriggers(ctx, ts.Name, TriggerAfter, TriggerInsert, nil, afterScope); err != nil {
			return nil, err
		}

		if len(stmt.Returning) > 0 {
			rRow, err := e.evalReturningRow(ctx, ts, stmt.Alias, rowid, logicalVals, stmt.Returning, params)
			if err != nil {
				return nil, err
			}
			retRows = append(retRows, rRow)
		}
	}

	if rowsAffected > 0 && (strings.EqualFold(ts.Name, "sqlite_stat1") || strings.EqualFold(ts.Name, "sqlite_stat4")) {
		_ = e.bumpCookieAndReloadCatalog()
	}
	e.setLastChanges(rowsAffected)
	root.setLastChanges(rowsAffected)
	return &QueryResult{
		Columns:  retCols,
		Rows:     retRows,
		LastID:   lastID,
		Affected: rowsAffected,
	}, nil
}

func (e *Engine) evalRowAssignments(ec *evalContext, ts *tableSchema, oldRowID int64, oldVals []Value, assigns []Assignment) (int64, []Value, error) {
	newVals := make([]Value, len(oldVals))
	copy(newVals, oldVals)
	newRowID := oldRowID

	for _, a := range assigns {
		colLow := strings.ToLower(a.Column)
		val, err := evalExpr(ec, a.Expr)
		if err != nil {
			return 0, nil, err
		}
		if ci, ok := ts.ColIndex[colLow]; ok {
			if ts.Columns[ci].IsGenerated {
				return 0, nil, fmt.Errorf("%w: cannot UPDATE generated column %q", ErrConstraint, ts.Columns[ci].Name)
			}
			if ci == ts.RowIDColIdx {
				coerced := ApplyAffinity(val, AffinityInteger)
				if coerced.Kind() != KindInt64 {
					return 0, nil, strictRowIDMismatchErr(ts, ci, val, "INTEGER PRIMARY KEY must be integer")
				}
				newRowID = coerced.Int64()
				newVals[ci] = IntValue(newRowID)
			} else {
				newVals[ci] = applyColumnValueAffinity(ts.Columns[ci], val)
			}
		} else if isRowIDPseudoCol(colLow) {
			coerced := ApplyAffinity(val, AffinityInteger)
			if coerced.Kind() != KindInt64 {
				return 0, nil, strictRowIDMismatchErr(ts, ts.RowIDColIdx, val, "rowid must be integer")
			}
			newRowID = coerced.Int64()
			if ts.RowIDColIdx >= 0 {
				newVals[ts.RowIDColIdx] = IntValue(newRowID)
			}
		} else {
			return 0, nil, fmt.Errorf("%w: %s", ErrNoSuchColumn, a.Column)
		}
	}
	if err := e.computeAllGeneratedColumns(ec.ctx, ts, newRowID, true, newVals); err != nil {
		return 0, nil, err
	}
	return newRowID, newVals, nil
}

func (e *Engine) updateSingleRow(ctx context.Context, ts *tableSchema, oldRowID int64, oldVals []Value, newRowID int64, newVals []Value, params []NamedParam) error {
	return e.updateSingleRowWithDepth(ctx, ts, oldRowID, oldVals, newRowID, newVals, params, 0)
}

func (e *Engine) updateSingleRowWithDepth(
	ctx context.Context,
	ts *tableSchema,
	oldRowID int64,
	oldVals []Value,
	newRowID int64,
	newVals []Value,
	params []NamedParam,
	depth int,
) error {
	conflict, err := e.findUniquenessConflict(ts, newRowID, true, newVals, oldRowID)
	if err != nil {
		return err
	}
	if conflict != nil {
		return fmt.Errorf("%w: UNIQUE constraint failed: %s", ErrConstraint, conflict.summary)
	}
	if err := e.validateRowConstraints(ctx, ts, newRowID, newVals, params); err != nil {
		return err
	}

	e.recordSessionBaselineUpdate(ts, oldVals, newVals)

	// Remove old index entries
	for _, idx := range ts.Indexes {
		oldMatched, err := indexRowMatchesWhere(ts, idx, oldRowID, true, oldVals)
		if err != nil {
			return err
		}
		if !oldMatched {
			continue
		}
		oldKeys, err := evalIndexKeyCols(ts, idx, oldRowID, true, oldVals)
		if err != nil {
			return err
		}
		if _, err := e.pager.indexDelete(idx.RootPage, oldKeys, oldRowID, idx.Desc); err != nil {
			return err
		}
	}

	if oldRowID != newRowID {
		if _, err := e.pager.tableDelete(ts.RootPage, oldRowID); err != nil {
			return err
		}
		if _, err := e.pager.tableInsert(ts.RootPage, newRowID, encodeTableRow(ts, newVals), false); err != nil {
			return err
		}
	} else {
		if _, err := e.pager.tableInsert(ts.RootPage, newRowID, encodeTableRow(ts, newVals), true); err != nil {
			return err
		}
	}

	// Insert updated index entries
	for _, idx := range ts.Indexes {
		newMatched, err := indexRowMatchesWhere(ts, idx, newRowID, true, newVals)
		if err != nil {
			return err
		}
		if !newMatched {
			continue
		}
		newKeys, err := evalIndexKeyCols(ts, idx, newRowID, true, newVals)
		if err != nil {
			return err
		}
		if err := e.pager.indexInsert(idx.RootPage, newKeys, newRowID, idx.Unique, idx.Desc, idx.Name); err != nil {
			return err
		}
	}
	if ts.AutoIncrement && newRowID > oldRowID {
		if err := e.updateSqliteSequence(ts.Name, newRowID); err != nil {
			return err
		}
	}

	// Validate child-side foreign keys on ts and enforce parent-side ON UPDATE actions on referencing child tables.
	if err := e.validateChildForeignKeys(ts, newVals); err != nil {
		return err
	}
	return e.handleForeignKeysAfterParentUpdate(ctx, ts, oldVals, newVals, params, depth)
}

func (e *Engine) deleteSingleRow(ts *tableSchema, rowid int64, oldVals []Value) error {
	return e.deleteSingleRowWithDepth(context.Background(), ts, rowid, oldVals, nil, 0)
}

func (e *Engine) deleteSingleRowWithDepth(
	ctx context.Context,
	ts *tableSchema,
	rowid int64,
	oldVals []Value,
	params []NamedParam,
	depth int,
) error {
	e.recordSessionBaselineDelete(ts, oldVals)
	for _, idx := range ts.Indexes {
		oldMatched, err := indexRowMatchesWhere(ts, idx, rowid, true, oldVals)
		if err != nil {
			return err
		}
		if !oldMatched {
			continue
		}
		oldKeys, err := evalIndexKeyCols(ts, idx, rowid, true, oldVals)
		if err != nil {
			return err
		}
		if _, err := e.pager.indexDelete(idx.RootPage, oldKeys, rowid, idx.Desc); err != nil {
			return err
		}
	}
	if _, err := e.pager.tableDelete(ts.RootPage, rowid); err != nil {
		return err
	}
	return e.handleForeignKeysAfterParentDelete(ctx, ts, oldVals, params, depth)
}

func (e *Engine) execUpdate(ctx context.Context, stmt *UpdateStmt, params []NamedParam) (*QueryResult, error) {
	hint := indexHintSpec{indexedBy: stmt.IndexedBy, notIndexed: stmt.NotIndexed}
	tblLow := strings.ToLower(stmt.Table)
	if vt := e.catalog.vtabs[tblLow]; vt != nil {
		if err := validateNonTableIndexHint(hint); err != nil {
			return nil, err
		}
		if isRTreeVTab(vt) {
			return e.execUpdateRTree(ctx, vt, stmt, params)
		}
		return e.execUpdateFTS(ctx, vt, stmt, params)
	}
	if vs := e.catalog.views[tblLow]; vs != nil {
		if err := validateNonTableIndexHint(hint); err != nil {
			return nil, err
		}
		return e.execUpdateView(ctx, vs, stmt, params)
	}
	ts := e.catalog.tables[tblLow]
	if ts == nil {
		return nil, fmt.Errorf("%w: %s", ErrNoSuchTable, stmt.Table)
	}
	if ts.WithoutRowID {
		return e.execUpdateWithoutRowID(ctx, ts, stmt, params)
	}

	modCols := make(map[string]bool, len(stmt.Assignments))
	for _, a := range stmt.Assignments {
		cLow := strings.ToLower(a.Column)
		if ci, ok := ts.ColIndex[cLow]; ok && ts.Columns[ci].IsGenerated {
			return nil, fmt.Errorf("%w: cannot UPDATE generated column %q", ErrConstraint, ts.Columns[ci].Name)
		}
		modCols[cLow] = true
		if isRowIDPseudoCol(cLow) && ts.RowIDColIdx >= 0 {
			modCols[strings.ToLower(ts.Columns[ts.RowIDColIdx].Name)] = true
		}
	}

	bindings := singleTableBinding(ts, stmt.Alias)
	type matchedRow struct {
		rowid int64
		vals  []Value
	}
	var targets []matchedRow

	rows, err := e.scanSingleTableWithFilterHinted(ctx, ts, stmt.Alias, stmt.Where, params, nil, nil, hint)
	if err != nil {
		return nil, err
	}
	for _, rs := range rows {
		targets = append(targets, matchedRow{rowid: rs.rowid, vals: rs.values})
	}

	var retCols []string
	var retRows [][]Value
	if len(stmt.Returning) > 0 {
		retCols = buildReturningHeader(ts, stmt.Alias, stmt.Returning)
	}

	ec := &evalContext{
		ctx:      ctx,
		engine:   e,
		params:   params,
		bindings: bindings,
	}

	var affected int64
	for _, t := range targets {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		ec.row = &evalRow{slices: []rowSlice{{rowid: t.rowid, hasRowID: true, values: t.vals}}}
		newRowID, newVals, err := e.evalRowAssignments(ec, ts, t.rowid, t.vals, stmt.Assignments)
		if err != nil {
			return nil, err
		}

		scope := &triggerRowScope{
			hasOld:      true,
			oldRowID:    t.rowid,
			hasOldRowID: true,
			oldCols:     buildTriggerColMap(ts.Columns, t.vals),
			hasNew:      true,
			newRowID:    newRowID,
			hasNewRowID: true,
			newCols:     buildTriggerColMap(ts.Columns, newVals),
		}
		skippedBefore, err := e.fireRowTriggers(ctx, ts.Name, TriggerBefore, TriggerUpdate, modCols, scope)
		if err != nil {
			return nil, err
		}
		if skippedBefore {
			continue
		}

		if err := e.updateSingleRow(ctx, ts, t.rowid, t.vals, newRowID, newVals, params); err != nil {
			return nil, err
		}
		affected++

		if _, err := e.fireRowTriggers(ctx, ts.Name, TriggerAfter, TriggerUpdate, modCols, scope); err != nil {
			return nil, err
		}

		if len(stmt.Returning) > 0 {
			rRow, err := e.evalReturningRow(ctx, ts, stmt.Alias, newRowID, newVals, stmt.Returning, params)
			if err != nil {
				return nil, err
			}
			retRows = append(retRows, rRow)
		}
	}

	if affected > 0 && (strings.EqualFold(ts.Name, "sqlite_stat1") || strings.EqualFold(ts.Name, "sqlite_stat4")) {
		_ = e.bumpCookieAndReloadCatalog()
	}
	root := e.rootCoordinator()
	e.setLastChanges(affected)
	root.setLastChanges(affected)
	return &QueryResult{
		Columns:  retCols,
		Rows:     retRows,
		LastID:   root.getLastInsertID(),
		Affected: affected,
	}, nil
}

func (e *Engine) execDelete(ctx context.Context, stmt *DeleteStmt, params []NamedParam) (*QueryResult, error) {
	hint := indexHintSpec{indexedBy: stmt.IndexedBy, notIndexed: stmt.NotIndexed}
	tblLow := strings.ToLower(stmt.Table)
	if vt := e.catalog.vtabs[tblLow]; vt != nil {
		if err := validateNonTableIndexHint(hint); err != nil {
			return nil, err
		}
		if isRTreeVTab(vt) {
			return e.execDeleteRTree(ctx, vt, stmt, params)
		}
		return e.execDeleteFTS(ctx, vt, stmt, params)
	}
	if vs := e.catalog.views[tblLow]; vs != nil {
		if err := validateNonTableIndexHint(hint); err != nil {
			return nil, err
		}
		return e.execDeleteView(ctx, vs, stmt, params)
	}
	ts := e.catalog.tables[tblLow]
	if ts == nil {
		return nil, fmt.Errorf("%w: %s", ErrNoSuchTable, stmt.Table)
	}
	if ts.WithoutRowID {
		return e.execDeleteWithoutRowID(ctx, ts, stmt, params)
	}

	rows, err := e.scanSingleTableWithFilterHinted(ctx, ts, stmt.Alias, stmt.Where, params, nil, nil, hint)
	if err != nil {
		return nil, err
	}

	var retCols []string
	var retRows [][]Value
	if len(stmt.Returning) > 0 {
		retCols = buildReturningHeader(ts, stmt.Alias, stmt.Returning)
	}

	var affected int64
	for _, rs := range rows {
		if err := ctx.Err(); err != nil {
			return nil, err
		}

		scope := &triggerRowScope{
			hasOld:      true,
			oldRowID:    rs.rowid,
			hasOldRowID: true,
			oldCols:     buildTriggerColMap(ts.Columns, rs.values),
		}
		skippedBefore, err := e.fireRowTriggers(ctx, ts.Name, TriggerBefore, TriggerDelete, nil, scope)
		if err != nil {
			return nil, err
		}
		if skippedBefore {
			continue
		}

		if len(stmt.Returning) > 0 {
			rRow, err := e.evalReturningRow(ctx, ts, stmt.Alias, rs.rowid, rs.values, stmt.Returning, params)
			if err != nil {
				return nil, err
			}
			retRows = append(retRows, rRow)
		}
		if err := e.deleteSingleRowWithDepth(ctx, ts, rs.rowid, rs.values, params, 0); err != nil {
			return nil, err
		}
		affected++

		if _, err := e.fireRowTriggers(ctx, ts.Name, TriggerAfter, TriggerDelete, nil, scope); err != nil {
			return nil, err
		}
	}

	if affected > 0 && (strings.EqualFold(ts.Name, "sqlite_stat1") || strings.EqualFold(ts.Name, "sqlite_stat4")) {
		_ = e.bumpCookieAndReloadCatalog()
	}
	root := e.rootCoordinator()
	e.setLastChanges(affected)
	root.setLastChanges(affected)
	return &QueryResult{
		Columns:  retCols,
		Rows:     retRows,
		LastID:   root.getLastInsertID(),
		Affected: affected,
	}, nil
}

func buildReturningHeader(ts *tableSchema, alias string, items []SelectItem) []string {
	var cols []string
	for _, it := range items {
		if it.Star || it.TableStar != "" {
			for _, c := range ts.Columns {
				cols = append(cols, c.Name)
			}
		} else if it.Alias != "" {
			cols = append(cols, it.Alias)
		} else {
			cols = append(cols, it.RawLabel)
		}
	}
	return cols
}

func (e *Engine) evalReturningRow(ctx context.Context, ts *tableSchema, alias string, rowid int64, vals []Value, items []SelectItem, params []NamedParam) ([]Value, error) {
	ec := &evalContext{
		ctx:      ctx,
		engine:   e,
		params:   params,
		bindings: singleTableBinding(ts, alias),
		row:      &evalRow{slices: []rowSlice{{rowid: rowid, hasRowID: !ts.WithoutRowID, values: vals}}},
	}
	var out []Value
	for _, it := range items {
		if it.Star || it.TableStar != "" {
			out = append(out, vals...)
		} else {
			v, err := evalExpr(ec, it.Expr)
			if err != nil {
				return nil, err
			}
			out = append(out, v)
		}
	}
	return out, nil
}

// ============================================================================
// Index-Accelerated Single-Table Scan & Full SELECT Planner
// ============================================================================

func splitConjuncts(e Expr) []Expr {
	if e == nil {
		return nil
	}
	if b, ok := e.(*BinaryExpr); ok && b.Op == OpAnd {
		return append(splitConjuncts(b.Left), splitConjuncts(b.Right)...)
	}
	return []Expr{e}
}

func (e *Engine) tryExtractColumnEqConst(ctx context.Context, ts *tableSchema, alias string, conj Expr, params []NamedParam) (colIdx int, isRowID bool, val Value, ok bool) {
	be, isBin := conj.(*BinaryExpr)
	if !isBin || be.Op != OpEq {
		return 0, false, Value{}, false
	}

	checkSide := func(colSide, valSide Expr) (int, bool, Value, bool) {
		id, isID := colSide.(*IdentExpr)
		if !isID {
			return 0, false, Value{}, false
		}
		if id.Table != "" {
			tMatch := strings.EqualFold(id.Table, ts.Name) || (alias != "" && strings.EqualFold(id.Table, alias))
			if !tMatch {
				return 0, false, Value{}, false
			}
		}
		// Ensure valSide does not reference target table columns (allow NEW.* / OLD.* when inside a trigger).
		if exprReferencesIdentCtx(ctx, valSide) {
			return 0, false, Value{}, false
		}
		ec := &evalContext{ctx: ctx, engine: e, params: params}
		v, err := evalExpr(ec, valSide)
		if err != nil || v.IsNull() {
			return 0, false, Value{}, false
		}
		cLow := strings.ToLower(id.Name)
		if ci, exists := ts.ColIndex[cLow]; exists {
			if ci == ts.RowIDColIdx {
				co := ApplyAffinity(v, AffinityInteger)
				if co.Kind() == KindInt64 {
					return ci, true, co, true
				}
				return 0, false, Value{}, false
			}
			return ci, false, ApplyAffinity(v, ts.Columns[ci].Affinity), true
		}
		if isRowIDPseudoCol(cLow) && !ts.WithoutRowID {
			co := ApplyAffinity(v, AffinityInteger)
			if co.Kind() == KindInt64 {
				return -1, true, co, true
			}
		}
		return 0, false, Value{}, false
	}

	if ci, isRID, v, ok := checkSide(be.Left, be.Right); ok {
		return ci, isRID, v, true
	}
	return checkSide(be.Right, be.Left)
}

func exprReferencesIdent(e Expr) bool {
	return exprReferencesIdentCtx(nil, e)
}

func exprReferencesIdentCtx(ctx context.Context, e Expr) bool {
	if e == nil {
		return false
	}
	switch n := e.(type) {
	case *LiteralExpr, *PlaceholderExpr:
		return false
	case *IdentExpr:
		if n.Schema == "" && triggerScopeFromContext(ctx) != nil {
			if strings.EqualFold(n.Table, "new") || strings.EqualFold(n.Table, "old") {
				return false
			}
		}
		return true
	case *UnaryExpr:
		return exprReferencesIdentCtx(ctx, n.Expr)
	case *BinaryExpr:
		return exprReferencesIdentCtx(ctx, n.Left) || exprReferencesIdentCtx(ctx, n.Right)
	case *FuncCallExpr:
		for _, a := range n.Args {
			if exprReferencesIdentCtx(ctx, a) {
				return true
			}
		}
		for _, wg := range n.WithinGroup {
			if exprReferencesIdentCtx(ctx, wg.Expr) {
				return true
			}
		}
		return exprReferencesIdentCtx(ctx, n.Filter)
	case *CastExpr:
		return exprReferencesIdentCtx(ctx, n.Expr)
	case *RowValueExpr:
		for _, el := range n.Elems {
			if exprReferencesIdentCtx(ctx, el) {
				return true
			}
		}
		return false
	default:
		return true
	}
}

func (e *Engine) scanSingleTableWithFilter(ctx context.Context, ts *tableSchema, alias string, where Expr, params []NamedParam) ([]rowSlice, error) {
	return e.scanSingleTableWithFilterCovering(ctx, ts, alias, where, params, nil, nil)
}

func (e *Engine) scanSingleTableWithFilterCTE(
	ctx context.Context,
	ts *tableSchema,
	alias string,
	where Expr,
	params []NamedParam,
	cteScope map[string]*materializedCTE,
) ([]rowSlice, error) {
	return e.scanSingleTableWithFilterCovering(ctx, ts, alias, where, params, cteScope, nil)
}

func (e *Engine) scanSingleTableWithFilterCovering(
	ctx context.Context,
	ts *tableSchema,
	alias string,
	where Expr,
	params []NamedParam,
	cteScope map[string]*materializedCTE,
	covSpec *coveringScanSpec,
) ([]rowSlice, error) {
	if ts.WithoutRowID {
		return e.scanWithoutRowIDTableWithFilterOrder(ctx, ts, alias, where, params, cteScope, covSpec)
	}
	bindings := singleTableBinding(ts, alias)
	ec := evalContext{
		ctx:      ctx,
		engine:   e,
		params:   params,
		bindings: bindings,
		cteScope: cteScope,
	}
	var filterRowSlices [1]rowSlice
	filterRow := evalRow{slices: filterRowSlices[:]}

	matchesFilter := func(rs rowSlice) (bool, error) {
		if where == nil {
			return true, nil
		}
		filterRowSlices[0] = rs
		ec.row = &filterRow
		v, err := evalExpr(&ec, where)
		if err != nil {
			return false, err
		}
		return isTruthyWhere(v), nil
	}

	neededMask := ^uint64(0)
	if covSpec != nil && covSpec.hasNeededMask {
		neededMask = covSpec.neededMask
	}
	nCols := len(ts.Columns)
	slabRows := 8
	if covSpec != nil && covSpec.stopLimit > 0 {
		if covSpec.stopLimit <= 32 {
			slabRows = covSpec.stopLimit
		} else {
			slabRows = 32
		}
	}
	var valSlab []Value
	slabPos := 0
	allocRowVals := func() []Value {
		if nCols == 0 {
			return nil
		}
		if slabPos+nCols > len(valSlab) {
			valSlab = make([]Value, slabRows*nCols)
			slabPos = 0
			if slabRows < 32 {
				slabRows *= 2
				if slabRows > 32 {
					slabRows = 32
				}
			}
		}
		dst := valSlab[slabPos : slabPos : slabPos+nCols]
		slabPos += nCols
		return dst
	}
	rewindRowVals := func() {
		if slabPos >= nCols {
			slabPos -= nCols
		}
	}

	// Attempt O(log N) rowid or B-Tree index seek using equality & range predicates.
	if where != nil {
		preds := e.extractTableIndexPredicates(ctx, ts, alias, where, params)
		if preds.impossible {
			return nil, nil
		}

		if preds.hasRowIDEq {
			targetID := preds.rowIDVal
			payload, exists, err := e.pager.tableGetBorrowed(ts.RootPage, targetID)
			if err != nil || !exists {
				return nil, err
			}
			vals, err := decodeTableRowProjectedInto(nil, ts, targetID, payload, neededMask)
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

		if exprHasRowValuePredicate(where) {
			if out, handled, err := e.tryExecRowIDCompositeTupleSeek(ctx, ts, alias, where, preds, params, covSpec, nil, matchesFilter); handled || err != nil {
				return out, err
			}
		}

		bestIdx, bestPrefix, bestRange := chooseBestRowIDIndex(ts, preds, alias, where, covSpec)

		if bestIdx != nil {
			useCovering := isCoveringRowIDOrExprIndex(ts, bestIdx, covSpec)
			stopLim := -1
			if covSpec != nil && covSpec.stopLimit >= 0 {
				if len(covSpec.orderBy) == 0 || isOrderByCoveredByIndexSchema(ts, alias, covSpec.orderBy, bestIdx, len(bestPrefix)) {
					stopLim = covSpec.stopLimit
				}
			}
			if stopLim == 0 {
				return nil, nil
			}
			initCap := 16
			if stopLim > 0 && stopLim < 64 {
				initCap = stopLim
			}
			if bestRange == nil && len(bestPrefix) > 0 {
				out := make([]rowSlice, 0, initCap)
				if !useCovering {
					err := e.pager.indexLookupEqualRowIDs(bestIdx.RootPage, bestPrefix, bestIdx.Desc, func(rowid int64) (bool, error) {
						if err := ctx.Err(); err != nil {
							return false, err
						}
						payload, exists, err := e.pager.tableGetBorrowed(ts.RootPage, rowid)
						if err != nil || !exists {
							return true, err
						}
						vals, err := decodeTableRowProjectedInto(allocRowVals(), ts, rowid, payload, neededMask)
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
							if stopLim > 0 && len(out) >= stopLim {
								return false, nil
							}
						} else {
							rewindRowVals()
						}
						return true, nil
					})
					return out, err
				}
				err := e.pager.indexLookupEqual(bestIdx.RootPage, bestPrefix, bestIdx.Desc, func(entryKeys []Value, rowid int64) (bool, error) {
					if err := ctx.Err(); err != nil {
						return false, err
					}
					rs, exists, err := e.fetchRowSliceFromRowIDIndexEntry(ts, bestIdx, entryKeys, rowid, true)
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
				})
				return out, err
			}
			isDescNext := len(bestPrefix) < len(bestIdx.Desc) && bestIdx.Desc[len(bestPrefix)]
			hasStart, startV, startInc, hasEnd, endV, endInc, skipNull := sqlBoundToBTreeBound(bestRange, isDescNext)
			out := make([]rowSlice, 0, initCap)
			if !useCovering {
				err := e.pager.indexBTreeRangeScanRowIDs(
					bestIdx.RootPage,
					bestPrefix,
					hasStart, startV, startInc,
					hasEnd, endV, endInc,
					skipNull,
					bestIdx.Desc,
					func(rowid int64) (bool, error) {
						if err := ctx.Err(); err != nil {
							return false, err
						}
						payload, exists, err := e.pager.tableGetBorrowed(ts.RootPage, rowid)
						if err != nil || !exists {
							return true, err
						}
						vals, err := decodeTableRowProjectedInto(allocRowVals(), ts, rowid, payload, neededMask)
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
							if stopLim > 0 && len(out) >= stopLim {
								return false, nil
							}
						} else {
							rewindRowVals()
						}
						return true, nil
					},
				)
				return out, err
			}
			err := e.pager.indexBTreeRangeScan(
				bestIdx.RootPage,
				bestPrefix,
				hasStart, startV, startInc,
				hasEnd, endV, endInc,
				skipNull,
				bestIdx.Desc,
				func(entryKeys []Value) (bool, error) {
					if err := ctx.Err(); err != nil {
						return false, err
					}
					if len(entryKeys) == 0 {
						return true, nil
					}
					rowid := entryKeys[len(entryKeys)-1].Int64()
					rs, exists, err := e.fetchRowSliceFromRowIDIndexEntry(ts, bestIdx, entryKeys, rowid, true)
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
				},
			)
			return out, err
		}

		if inIdx, inPrefix, inVals := chooseBestRowIDIndexInPlan(ts, preds, alias, where, covSpec); inIdx != nil {
			useCovering := isCoveringRowIDOrExprIndex(ts, inIdx, covSpec)
			return e.execRowIDIndexMultiSeekIn(ctx, ts, inIdx, inPrefix, inVals, useCovering, matchesFilter)
		}
	}

	if orderIdx, orderRev := chooseBestOrderByScanIndex(ts, alias, where, covSpec); orderIdx != nil {
		return e.execRowIDOrderByIndexScan(ctx, ts, orderIdx, orderRev, covSpec, matchesFilter)
	}

	// Full covering index-only scan (`SCAN <table> USING COVERING INDEX <idx>`) when no SEARCH seek applies
	// and a secondary index covers every column of ts referenced by the SELECT statement.
	if scanIdx := chooseBestCoveringScanIndex(ts, alias, where, covSpec); scanIdx != nil {
		var out []rowSlice
		err := e.pager.indexBTreeScan(scanIdx.RootPage, func(entryKeys []Value) (bool, error) {
			if err := ctx.Err(); err != nil {
				return false, err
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

	// Full B-Tree table scan
	var out []rowSlice
	err := e.pager.tableScanBorrowed(ts.RootPage, func(rowid int64, payload []byte) (bool, error) {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		vals, err := decodeTableRowProjectedInto(allocRowVals(), ts, rowid, payload, neededMask)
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
		} else {
			rewindRowVals()
		}
		return true, nil
	})
	return out, err
}

func combineAndExpr(a, b Expr) Expr {
	if a == nil {
		return b
	}
	if b == nil {
		return a
	}
	return &BinaryExpr{Op: OpAnd, Left: a, Right: b}
}

func validateSelectExprIdents(ec *evalContext, e Expr) error {
	if e == nil {
		return nil
	}
	switch n := e.(type) {
	case *IdentExpr:
		_, _, _, err := ec.resolveIdent(n)
		return err
	case *UnaryExpr:
		return validateSelectExprIdents(ec, n.Expr)
	case *BinaryExpr:
		if err := validateSelectExprIdents(ec, n.Left); err != nil {
			return err
		}
		return validateSelectExprIdents(ec, n.Right)
	case *IsNullExpr:
		return validateSelectExprIdents(ec, n.Expr)
	case *BetweenExpr:
		if err := validateSelectExprIdents(ec, n.Expr); err != nil {
			return err
		}
		if err := validateSelectExprIdents(ec, n.Low); err != nil {
			return err
		}
		return validateSelectExprIdents(ec, n.High)
	case *LikeExpr:
		if err := validateSelectExprIdents(ec, n.Expr); err != nil {
			return err
		}
		if err := validateSelectExprIdents(ec, n.Pattern); err != nil {
			return err
		}
		return validateSelectExprIdents(ec, n.Escape)
	case *InExpr:
		if err := validateSelectExprIdents(ec, n.Expr); err != nil {
			return err
		}
		for _, it := range n.List {
			if err := validateSelectExprIdents(ec, it); err != nil {
				return err
			}
		}
		return nil
	case *RowValueExpr:
		for _, el := range n.Elems {
			if err := validateSelectExprIdents(ec, el); err != nil {
				return err
			}
		}
		return nil
	case *FuncCallExpr:
		for _, a := range n.Args {
			if err := validateSelectExprIdents(ec, a); err != nil {
				return err
			}
		}
		for _, wg := range n.WithinGroup {
			if err := validateSelectExprIdents(ec, wg.Expr); err != nil {
				return err
			}
		}
		return validateSelectExprIdents(ec, n.Filter)
	case *WindowExpr:
		if n.Func != nil {
			if err := validateSelectExprIdents(ec, n.Func); err != nil {
				return err
			}
		}
		if err := validateSelectExprIdents(ec, n.Filter); err != nil {
			return err
		}
		for _, pe := range n.Spec.PartitionBy {
			if err := validateSelectExprIdents(ec, pe); err != nil {
				return err
			}
		}
		for _, ob := range n.Spec.OrderBy {
			if err := validateSelectExprIdents(ec, ob.Expr); err != nil {
				return err
			}
		}
		if n.Spec.Frame != nil {
			if err := validateSelectExprIdents(ec, n.Spec.Frame.Start.Offset); err != nil {
				return err
			}
			if err := validateSelectExprIdents(ec, n.Spec.Frame.End.Offset); err != nil {
				return err
			}
		}
		return nil
	case *CaseExpr:
		if err := validateSelectExprIdents(ec, n.Operand); err != nil {
			return err
		}
		for _, br := range n.Whens {
			if err := validateSelectExprIdents(ec, br.Cond); err != nil {
				return err
			}
			if err := validateSelectExprIdents(ec, br.Then); err != nil {
				return err
			}
		}
		return validateSelectExprIdents(ec, n.Else)
	case *CastExpr:
		return validateSelectExprIdents(ec, n.Expr)
	default:
		// Do not descend into *SubqueryExpr (subqueries manage their own table bindings).
		return nil
	}
}

func (e *Engine) loadTableRef(
	ctx context.Context,
	parentSelect *SelectStmt,
	ref TableRef,
	singleWhere Expr,
	ftsPushdownWhere Expr,
	params []NamedParam,
	cteScope map[string]*materializedCTE,
) (tableBinding, []rowSlice, error) {
	if ref.HasPivotOrUnpivot() {
		return e.evalPivotOrUnpivotTableRef(ctx, ref, singleWhere, params, cteScope)
	}
	if ref.Subquery != nil {
		qr, err := e.execSelectWithCTEs(ctx, ref.Subquery, params, cteScope)
		if err != nil {
			return tableBinding{}, nil, err
		}
		outCols, err := applySubqueryColumnAliases(qr.Columns, ref.ColumnAliases, ref.Alias)
		if err != nil {
			return tableBinding{}, nil, err
		}
		colIdx := make(map[string]int, len(outCols))
		for i, c := range outCols {
			low := strings.ToLower(c)
			if _, exists := colIdx[low]; !exists {
				colIdx[low] = i
			}
		}
		b := tableBinding{
			tableName: ref.Alias,
			alias:     ref.Alias,
			colNames:  outCols,
			colIndex:  colIdx,
		}
		slices := make([]rowSlice, len(qr.Rows))
		for i, r := range qr.Rows {
			slices[i] = rowSlice{values: r}
		}
		return b, slices, nil
	}

	if ref.IsTableFunc {
		if !isSupportedTableFuncName(ref.Name) {
			return tableBinding{}, nil, fmt.Errorf("%w: %s", ErrNoSuchTable, ref.Name)
		}
		outerEC := &evalContext{
			ctx:      ctx,
			engine:   e,
			params:   params,
			cteScope: cteScope,
		}
		b, rawSlices, err := e.evalSupportedTableFunc(outerEC, ref)
		if err != nil {
			return tableBinding{}, nil, err
		}
		if singleWhere == nil {
			return b, rawSlices, nil
		}
		filterEC := &evalContext{
			ctx:      ctx,
			engine:   e,
			params:   params,
			bindings: []tableBinding{b},
			cteScope: cteScope,
		}
		var filtered []rowSlice
		for _, rs := range rawSlices {
			filterEC.row = &evalRow{slices: []rowSlice{rs}}
			v, err := evalExpr(filterEC, singleWhere)
			if err != nil {
				return tableBinding{}, nil, err
			}
			if isTruthyWhere(v) {
				filtered = append(filtered, rs)
			}
		}
		return b, filtered, nil
	}

	hint := indexHintSpec{indexedBy: ref.IndexedBy, notIndexed: ref.NotIndexed}

	// Check active CTE scope first when unqualified (CTEs shadow catalog tables of the same name per SQLite rules).
	if ref.Schema == "" && cteScope != nil {
		if cte, ok := cteScope[strings.ToLower(ref.Name)]; ok {
			if err := validateNonTableIndexHint(hint); err != nil {
				return tableBinding{}, nil, err
			}
			b := tableBinding{
				tableName: cte.name,
				alias:     ref.Alias,
				colNames:  cte.columns,
				colIndex:  cte.colIndex,
			}
			if singleWhere == nil {
				slices := make([]rowSlice, len(cte.rows))
				for i, r := range cte.rows {
					slices[i] = rowSlice{values: r}
				}
				return b, slices, nil
			}
			ec := &evalContext{
				ctx:      ctx,
				engine:   e,
				params:   params,
				bindings: []tableBinding{b},
				cteScope: cteScope,
			}
			var slices []rowSlice
			for _, r := range cte.rows {
				rs := rowSlice{values: r}
				ec.row = &evalRow{slices: []rowSlice{rs}}
				v, err := evalExpr(ec, singleWhere)
				if err != nil {
					return tableBinding{}, nil, err
				}
				if isTruthyWhere(v) {
					slices = append(slices, rs)
				}
			}
			return b, slices, nil
		}
	}

	relEng, schName, err := e.resolveRelationEngine(ref.Schema, ref.Name)
	if err != nil {
		return tableBinding{}, nil, err
	}

	// Special handling for SELECT ... FROM [schema.]sqlite_schema / sqlite_master / sqlite_temp_schema.
	lowRef := strings.ToLower(ref.Name)
	if lowRef == "sqlite_schema" || lowRef == "sqlite_master" || lowRef == "sqlite_temp_schema" || lowRef == "sqlite_temp_master" {
		if err := validateNonTableIndexHint(hint); err != nil {
			return tableBinding{}, nil, err
		}
		ts := sqliteSchemaVirtualTable()
		colNames := make([]string, len(ts.Columns))
		for i, c := range ts.Columns {
			colNames[i] = c.Name
		}
		b := tableBinding{
			schema:     ts,
			schemaName: schName,
			tableName:  ref.Name,
			alias:      ref.Alias,
			colNames:   colNames,
			colIndex:   ts.ColIndex,
		}
		slices, err := relEng.scanSingleTableWithFilterCTE(ctx, ts, ref.Alias, singleWhere, params, cteScope)
		if err != nil {
			return tableBinding{}, nil, err
		}
		return b, slices, nil
	}

	if isSQLiteDbPageTable(lowRef) {
		if err := validateNonTableIndexHint(hint); err != nil {
			return tableBinding{}, nil, err
		}
		return relEng.loadDbPageTableRows(ctx, schName, ref, ftsPushdownWhere, singleWhere, params, cteScope)
	}

	if vt := relEng.catalog.vtabs[lowRef]; vt != nil {
		if err := validateNonTableIndexHint(hint); err != nil {
			return tableBinding{}, nil, err
		}
		ftsPred := singleWhere
		if ftsPushdownWhere != nil {
			ftsPred = ftsPushdownWhere
		}
		if hint.notIndexed {
			ftsPred = nil
		}
		if isRTreeVTab(vt) {
			return relEng.loadRTreeTableRef(ctx, vt, schName, ref.Alias, singleWhere, ftsPred, params, cteScope)
		}
		return relEng.loadFTSTableRefForSelect(ctx, vt, schName, ref.Alias, singleWhere, ftsPred, params, cteScope)
	}

	if vs := relEng.catalog.views[lowRef]; vs != nil {
		if err := validateNonTableIndexHint(hint); err != nil {
			return tableBinding{}, nil, err
		}
		return relEng.loadViewTableRef(ctx, vs, schName, ref.Alias, singleWhere, params, cteScope)
	}

	ts := relEng.catalog.getTable(ref.Name)
	if ts == nil {
		if ref.Schema != "" {
			return tableBinding{}, nil, fmt.Errorf("%w: %s.%s", ErrNoSuchTable, ref.Schema, ref.Name)
		}
		return tableBinding{}, nil, fmt.Errorf("%w: %s", ErrNoSuchTable, ref.Name)
	}
	colNames := make([]string, len(ts.Columns))
	for i, c := range ts.Columns {
		colNames[i] = c.Name
	}
	b := tableBinding{
		schema:     ts,
		schemaName: schName,
		tableName:  ts.Name,
		alias:      ref.Alias,
		colNames:   colNames,
		colIndex:   ts.ColIndex,
	}
	covSpec := buildSelectTableCoveringSpec(parentSelect, schName, ts, ref.Alias)
	if covSpec != nil && len(covSpec.orderBy) > 0 && parentSelect != nil && singleWhere == parentSelect.Where {
		covSpec.stopLimit = computeOrderScanStopLimit(ctx, relEng, parentSelect, params)
	}
	slices, err := relEng.scanSingleTableWithFilterHinted(ctx, ts, ref.Alias, singleWhere, params, cteScope, covSpec, hint)
	if err != nil {
		return tableBinding{}, nil, err
	}
	return b, slices, nil
}

func (e *Engine) execSelectInternal(ctx context.Context, stmt *SelectStmt, params []NamedParam) (*QueryResult, error) {
	return e.execSelectWithCTEs(ctx, stmt, params, nil)
}

func (e *Engine) execSelectWithCTEs(
	ctx context.Context,
	stmt *SelectStmt,
	params []NamedParam,
	outerCTEs map[string]*materializedCTE,
) (*QueryResult, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}

	cteScope := outerCTEs
	if stmt.With != nil {
		var err error
		cteScope, err = e.materializeWithClause(ctx, stmt.With, params, outerCTEs)
		if err != nil {
			return nil, err
		}
	}

	if len(stmt.Compounds) > 0 || len(stmt.ValuesRows) > 0 {
		firstCore := *stmt
		firstCore.With = nil
		firstCore.Compounds = nil
		firstCore.OrderBy = nil
		firstCore.Limit = nil
		firstCore.Offset = nil

		res, err := e.execSelectCore(ctx, &firstCore, params, cteScope)
		if err != nil {
			return nil, err
		}
		for _, cb := range stmt.Compounds {
			rhs, err := e.execSelectCore(ctx, cb.Core, params, cteScope)
			if err != nil {
				return nil, err
			}
			if len(rhs.Columns) != len(res.Columns) {
				return nil, fmt.Errorf("%w: SELECTs to the left and right of compound operator do not have the same number of result columns", ErrSyntax)
			}
			res.Rows = applyCompoundOp(cb.Op, res.Rows, rhs.Rows)
		}
		if len(stmt.OrderBy) > 0 || stmt.Limit != nil || stmt.Offset != nil {
			res.Rows, err = e.applyCompoundOrderAndLimit(ctx, res.Columns, res.Rows, stmt.OrderBy, stmt.Offset, stmt.Limit, params, cteScope)
			if err != nil {
				return nil, err
			}
		}
		return res, nil
	}

	return e.execSingleSelectQuery(ctx, stmt, params, cteScope)
}

func (e *Engine) execSelectCore(
	ctx context.Context,
	stmt *SelectStmt,
	params []NamedParam,
	cteScope map[string]*materializedCTE,
) (*QueryResult, error) {
	if len(stmt.ValuesRows) > 0 {
		return e.evalValuesCore(ctx, stmt, params, cteScope)
	}
	return e.execSingleSelectQuery(ctx, stmt, params, cteScope)
}

func exprMayContainSubquery(e Expr) bool {
	if e == nil {
		return false
	}
	switch n := e.(type) {
	case *LiteralExpr, *PlaceholderExpr, *IdentExpr:
		return false
	case *UnaryExpr:
		return exprMayContainSubquery(n.Expr)
	case *BinaryExpr:
		return exprMayContainSubquery(n.Left) || exprMayContainSubquery(n.Right)
	case *IsNullExpr:
		return exprMayContainSubquery(n.Expr)
	case *BetweenExpr:
		return exprMayContainSubquery(n.Expr) || exprMayContainSubquery(n.Low) || exprMayContainSubquery(n.High)
	case *InExpr:
		if n.Subquery != nil {
			return true
		}
		if exprMayContainSubquery(n.Expr) {
			return true
		}
		for _, it := range n.List {
			if exprMayContainSubquery(it) {
				return true
			}
		}
		return false
	case *LikeExpr:
		return exprMayContainSubquery(n.Expr) || exprMayContainSubquery(n.Pattern) || exprMayContainSubquery(n.Escape)
	case *CastExpr:
		return exprMayContainSubquery(n.Expr)
	case *RowValueExpr:
		for _, el := range n.Elems {
			if exprMayContainSubquery(el) {
				return true
			}
		}
		return false
	case *FuncCallExpr:
		for _, a := range n.Args {
			if exprMayContainSubquery(a) {
				return true
			}
		}
		for _, wg := range n.WithinGroup {
			if exprMayContainSubquery(wg.Expr) {
				return true
			}
		}
		return exprMayContainSubquery(n.Filter)
	case *CaseExpr:
		if exprMayContainSubquery(n.Operand) || exprMayContainSubquery(n.Else) {
			return true
		}
		for _, w := range n.Whens {
			if exprMayContainSubquery(w.Cond) || exprMayContainSubquery(w.Then) {
				return true
			}
		}
		return false
	default:
		return true
	}
}

func (e *Engine) execSingleSelectQuery(
	ctx context.Context,
	stmt *SelectStmt,
	params []NamedParam,
	cteScope map[string]*materializedCTE,
) (*QueryResult, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}

	if vres, handled, verr := e.tryExecVectorizedSelect(ctx, stmt, params, cteScope); handled || verr != nil {
		return vres, verr
	}

	var bindings []tableBinding
	var workingRows []*evalRow
	var singleSlices []rowSlice
	hasSingleSlices := false

	if stmt.From == nil {
		workingRows = []*evalRow{{}}
	} else if len(stmt.Joins) == 0 {
		effectiveWhere := stmt.Where
		var semiPlans []*bloomSemiAntiPlan
		if stmt.Where != nil && e.bloomJoinEnabled() && exprMayContainSubquery(stmt.Where) {
			var cteCols map[string][]string
			if len(cteScope) > 0 {
				cteCols = make(map[string][]string, len(cteScope))
				for k, v := range cteScope {
					cteCols[k] = v.columns
				}
			}
			if _, preBindings, berr := e.buildJoinTableMetas(ctx, stmt, params, cteScope, cteCols, true); berr == nil {
				effectiveWhere, semiPlans = e.extractBloomSemiAntiPlans(ctx, preBindings, stmt.Where, cteCols)
			}
		}
		firstBind, firstSlices, err := e.loadTableRef(ctx, stmt, *stmt.From, effectiveWhere, effectiveWhere, params, cteScope)
		if err != nil {
			return nil, err
		}
		bindings = []tableBinding{firstBind}
		if len(semiPlans) > 0 {
			workingRows = make([]*evalRow, len(firstSlices))
			if len(firstSlices) > 0 {
				rowArena := make([]evalRow, len(firstSlices))
				for i := range firstSlices {
					rowArena[i].slices = firstSlices[i : i+1 : i+1]
					workingRows[i] = &rowArena[i]
				}
				workingRows, err = e.applyBloomSemiAntiPlans(ctx, bindings, workingRows, semiPlans, params, cteScope)
				if err != nil {
					return nil, err
				}
			}
		} else {
			singleSlices = firstSlices
			hasSingleSlices = true
		}
	} else {
		var err error
		bindings, workingRows, err = e.execSelectFromAndJoins(ctx, stmt, params, cteScope)
		if err != nil {
			return nil, err
		}
	}

	// Expand SELECT * and tbl.* into concrete output columns
	var expBuf [8]expandedItem
	var expItems []expandedItem
	if len(stmt.Items) <= len(expBuf) {
		expItems = expBuf[:0]
	} else {
		expItems = make([]expandedItem, 0, len(stmt.Items))
	}
	var allWindowExprs []*WindowExpr
	canDirectSingleBind := len(bindings) == 1 && triggerScopeFromContext(ctx) == nil

	for _, it := range stmt.Items {
		if it.Star {
			for bi, b := range bindings {
				for ci, cname := range b.colNames {
					cType := ""
					if b.schema != nil && ci < len(b.schema.Columns) {
						cType = b.schema.Columns[ci].TypeName
					}
					expItems = append(expItems, expandedItem{
						label:    cname,
						colType:  cType,
						bindIdx:  bi,
						colIdx:   ci,
						isDirect: true,
					})
				}
			}
		} else if it.TableStar != "" {
			matched := false
			for bi, b := range bindings {
				if it.SchemaStar != "" && b.schemaName != "" && !strings.EqualFold(b.schemaName, it.SchemaStar) {
					continue
				}
				matchAlias := it.SchemaStar == "" && strings.EqualFold(b.alias, it.TableStar)
				matchTbl := (b.alias == "" || it.SchemaStar != "") && strings.EqualFold(b.tableName, it.TableStar)
				if matchAlias || matchTbl {
					matched = true
					for ci, cname := range b.colNames {
						cType := ""
						if b.schema != nil && ci < len(b.schema.Columns) {
							cType = b.schema.Columns[ci].TypeName
						}
						expItems = append(expItems, expandedItem{
							label:    cname,
							colType:  cType,
							bindIdx:  bi,
							colIdx:   ci,
							isDirect: true,
						})
					}
				}
			}
			if !matched {
				if it.SchemaStar != "" {
					return nil, fmt.Errorf("%w: %s.%s", ErrNoSuchTable, it.SchemaStar, it.TableStar)
				}
				return nil, fmt.Errorf("%w: %s", ErrNoSuchTable, it.TableStar)
			}
		} else {
			lbl := it.RawLabel
			if it.Alias != "" {
				lbl = it.Alias
			} else if id, ok := it.Expr.(*IdentExpr); ok {
				lbl = id.Name
			}
			prevWinLen := len(allWindowExprs)
			collectWindowExprs(it.Expr, &allWindowExprs)
			hasWin := len(allWindowExprs) > prevWinLen
			if !hasWin && canDirectSingleBind {
				if id, ok := it.Expr.(*IdentExpr); ok && id.Schema == "" && id.Table == "" {
					if ci, exists := bindings[0].colIndex[strings.ToLower(id.Name)]; exists {
						cType := ""
						if bindings[0].schema != nil && ci < len(bindings[0].schema.Columns) {
							cType = bindings[0].schema.Columns[ci].TypeName
						}
						expItems = append(expItems, expandedItem{
							label:    lbl,
							alias:    it.Alias,
							colType:  cType,
							bindIdx:  0,
							colIdx:   ci,
							isDirect: true,
							expr:     it.Expr,
						})
						continue
					}
				}
			}
			expItems = append(expItems, expandedItem{
				label:     lbl,
				alias:     it.Alias,
				hasWindow: hasWin,
				expr:      it.Expr,
			})
		}
	}
	if stmt.Qualify != nil {
		collectWindowExprs(stmt.Qualify, &allWindowExprs)
	}
	for _, ob := range stmt.OrderBy {
		collectWindowExprs(ob.Expr, &allWindowExprs)
	}

	outCols := make([]string, len(expItems))
	outTypes := make([]string, len(expItems))
	for i, ei := range expItems {
		outCols[i] = ei.label
		outTypes[i] = ei.colType
	}

	isEmptyInput := (hasSingleSlices && len(singleSlices) == 0) || (!hasSingleSlices && len(workingRows) == 0)
	if len(bindings) > 0 && isEmptyInput {
		checkAliases := make(map[string]Value, len(expItems)*2)
		for _, ei := range expItems {
			if ei.alias != "" {
				checkAliases[strings.ToLower(ei.alias)] = NullValue()
			}
			checkAliases[strings.ToLower(ei.label)] = NullValue()
		}
		checkEC := &evalContext{
			ctx:      ctx,
			engine:   e,
			params:   params,
			bindings: bindings,
			cteScope: cteScope,
		}
		for _, ei := range expItems {
			if !ei.isDirect && ei.expr != nil {
				if err := validateSelectExprIdents(checkEC, ei.expr); err != nil {
					return nil, err
				}
			}
		}
		if stmt.Where != nil {
			if err := validateSelectExprIdents(checkEC, stmt.Where); err != nil {
				return nil, err
			}
		}
		if stmt.Qualify != nil {
			checkEC.aliases = checkAliases
			if err := validateSelectExprIdents(checkEC, stmt.Qualify); err != nil {
				return nil, err
			}
		}
	}

	// Determine whether query uses grouping/aggregation
	isAggQuery := len(stmt.GroupBy) > 0 || stmt.HasGroupingSets || stmt.Having != nil
	if !isAggQuery {
		for _, ei := range expItems {
			if !ei.isDirect && exprContainsAggregate(ei.expr) {
				isAggQuery = true
				break
			}
		}
	}
	if !isAggQuery && stmt.Qualify != nil && exprContainsAggregate(stmt.Qualify) {
		isAggQuery = true
	}
	if !isAggQuery {
		for _, ob := range stmt.OrderBy {
			if exprContainsAggregate(ob.Expr) {
				isAggQuery = true
				break
			}
		}
	}

	// Fast OLTP path for single-table, non-aggregate, non-window queries whose ORDER BY
	// references projected columns or base table columns directly.
	if hasSingleSlices && !isAggQuery && len(allWindowExprs) == 0 && stmt.Qualify == nil && len(stmt.OrderBy) <= 8 {
		type fastOBSlot struct {
			projIdx int
			colIdx  int
		}
		var obSlots [8]fastOBSlot
		canFastOrder := true
		for oi, ob := range stmt.OrderBy {
			slot := fastOBSlot{projIdx: -1, colIdx: -1}
			if lit, ok := ob.Expr.(*LiteralExpr); ok && lit.Val.Kind() == KindInt64 {
				ord := int(lit.Val.Int64())
				if ord < 1 || ord > len(expItems) {
					canFastOrder = false
					break
				}
				slot.projIdx = ord - 1
			} else if id, ok := ob.Expr.(*IdentExpr); ok && id.Schema == "" {
				if id.Table == "" {
					for colIdx, ei := range expItems {
						if (ei.alias != "" && strings.EqualFold(ei.alias, id.Name)) || strings.EqualFold(ei.label, id.Name) {
							slot.projIdx = colIdx
						}
					}
				}
				if slot.projIdx < 0 && canDirectSingleBind &&
					(id.Table == "" || strings.EqualFold(id.Table, bindings[0].alias) || (bindings[0].alias == "" && strings.EqualFold(id.Table, bindings[0].tableName))) {
					if ci, exists := bindings[0].colIndex[strings.ToLower(id.Name)]; exists {
						slot.colIdx = ci
					}
				}
				if slot.projIdx < 0 && slot.colIdx < 0 {
					canFastOrder = false
					break
				}
			} else {
				canFastOrder = false
				break
			}
			obSlots[oi] = slot
		}
		if canFastOrder {
			nRows := len(singleSlices)
			nExp := len(expItems)
			var outRows [][]Value
			if nRows > 0 {
				outRows = make([][]Value, nRows)
				var projArena []Value
				if nExp > 0 {
					projArena = make([]Value, nRows*nExp)
				}
				var singleRowBuf [1]rowSlice
				singleRow := evalRow{slices: singleRowBuf[:]}
				projEC := evalContext{
					ctx:      ctx,
					engine:   e,
					params:   params,
					bindings: bindings,
					row:      &singleRow,
					cteScope: cteScope,
				}
				for i := 0; i < nRows; i++ {
					rs := singleSlices[i]
					var proj []Value
					if nExp > 0 {
						base := i * nExp
						proj = projArena[base : base+nExp : base+nExp]
					}
					singleRowBuf[0] = rs
					for colIdx, ei := range expItems {
						if ei.isDirect {
							if rs.isNullRow {
								proj[colIdx] = NullValue()
							} else {
								proj[colIdx] = rs.values[ei.colIdx]
							}
						} else {
							v, err := evalExpr(&projEC, ei.expr)
							if err != nil {
								return nil, err
							}
							proj[colIdx] = v
						}
					}
					outRows[i] = proj
				}

				if len(stmt.OrderBy) > 0 && nRows > 1 {
					nOB := len(stmt.OrderBy)
					fillKeys := func(rowIdx int, dst []Value) {
						proj := outRows[rowIdx]
						rs := singleSlices[rowIdx]
						for oi := 0; oi < nOB; oi++ {
							sl := obSlots[oi]
							if sl.projIdx >= 0 {
								dst[oi] = proj[sl.projIdx]
							} else if rs.isNullRow {
								dst[oi] = NullValue()
							} else {
								dst[oi] = rs.values[sl.colIdx]
							}
						}
					}
					var prevKeys, curKeys [8]Value
					fillKeys(0, prevKeys[:nOB])
					alreadySorted := true
					for i := 1; i < nRows; i++ {
						fillKeys(i, curKeys[:nOB])
						if compareOrderKeysLess(curKeys[:nOB], prevKeys[:nOB], stmt.OrderBy) {
							alreadySorted = false
							break
						}
						prevKeys = curKeys
					}
					if !alreadySorted {
						sortKeyFlat := make([]Value, nRows*nOB)
						indices := make([]int, nRows)
						for i := 0; i < nRows; i++ {
							indices[i] = i
							fillKeys(i, sortKeyFlat[i*nOB:(i+1)*nOB])
						}
						sort.SliceStable(indices, func(a, b int) bool {
							ia, ib := indices[a], indices[b]
							return compareOrderKeysLess(sortKeyFlat[ia*nOB:(ia+1)*nOB], sortKeyFlat[ib*nOB:(ib+1)*nOB], stmt.OrderBy)
						})
						sortedRows := make([][]Value, nRows)
						for i, origIdx := range indices {
							sortedRows[i] = outRows[origIdx]
						}
						outRows = sortedRows
					}
				}

				if stmt.Distinct {
					seen := make(map[string]bool, len(outRows))
					dedup := outRows[:0]
					for _, row := range outRows {
						key := canonicalRowKey(row)
						if seen[key] {
							continue
						}
						seen[key] = true
						dedup = append(dedup, row)
					}
					outRows = dedup
				}
			}

			if stmt.Offset != nil || stmt.Limit != nil {
				constEC := evalContext{ctx: ctx, engine: e, params: params, cteScope: cteScope}
				if stmt.Offset != nil {
					ov, err := evalExpr(&constEC, stmt.Offset)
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
				if stmt.Limit != nil {
					lv, err := evalExpr(&constEC, stmt.Limit)
					if err != nil {
						return nil, err
					}
					lim := int(toNumericValue(lv).Int64())
					if lim >= 0 && lim < len(outRows) {
						outRows = outRows[:lim]
					}
				}
			}

			return &QueryResult{
				Columns:  outCols,
				ColTypes: outTypes,
				Rows:     outRows,
			}, nil
		}
	}

	if hasSingleSlices {
		workingRows = make([]*evalRow, len(singleSlices))
		if len(singleSlices) > 0 {
			rowArena := make([]evalRow, len(singleSlices))
			for i := range singleSlices {
				rowArena[i].slices = singleSlices[i : i+1 : i+1]
				workingRows[i] = &rowArena[i]
			}
		}
	}

	// Build pre-window rows (post-GROUP BY and post-HAVING).
	var preWindowRows []windowInputRow

	if isAggQuery && stmt.HasGroupingSets {
		var err error
		preWindowRows, err = e.execGroupingSetsAggregation(ctx, stmt, expItems, workingRows, bindings, params, cteScope)
		if err != nil {
			return nil, err
		}
	} else if isAggQuery {
		defaultGrpState := buildPlainGroupingEvalState(stmt.GroupBy, expItems, bindings)
		type groupBucket struct {
			rows []*evalRow
		}
		var groups []groupBucket

		if len(stmt.GroupBy) == 0 {
			// Single implicit group (produces 1 row even when workingRows is empty, per SQL standard).
			groups = []groupBucket{{rows: workingRows}}
		} else {
			groupMap := make(map[string]int)
			grpEC := &evalContext{
				ctx:      ctx,
				engine:   e,
				params:   params,
				bindings: bindings,
				cteScope: cteScope,
			}
			for _, r := range workingRows {
				grpEC.row = r
				keyVals := make([]Value, len(stmt.GroupBy))
				for gi, ge := range stmt.GroupBy {
					if lit, ok := ge.(*LiteralExpr); ok && lit.Val.Kind() == KindInt64 {
						ord := int(lit.Val.Int64())
						if ord >= 1 && ord <= len(expItems) {
							ei := expItems[ord-1]
							if ei.isDirect {
								if r.slices[ei.bindIdx].isNullRow {
									keyVals[gi] = NullValue()
								} else {
									keyVals[gi] = r.slices[ei.bindIdx].values[ei.colIdx]
								}
								continue
							}
							v, err := evalExpr(grpEC, ei.expr)
							if err != nil {
								return nil, err
							}
							keyVals[gi] = canonicalGroupValue(v)
							continue
						}
					}
					v, err := evalExpr(grpEC, ge)
					if err != nil {
						if id, ok := ge.(*IdentExpr); ok && id.Table == "" {
							matchedAlias := false
							for _, ei := range expItems {
								if strings.EqualFold(ei.alias, id.Name) && !ei.isDirect && !ei.hasWindow {
									av, aerr := evalExpr(grpEC, ei.expr)
									if aerr == nil {
										v = av
										matchedAlias = true
										break
									}
								}
							}
							if !matchedAlias {
								return nil, err
							}
						} else {
							return nil, err
						}
					}
					keyVals[gi] = canonicalGroupValue(v)
				}
				kBytes := string(EncodeRecord(keyVals))
				if idx, exists := groupMap[kBytes]; exists {
					groups[idx].rows = append(groups[idx].rows, r)
				} else {
					groupMap[kBytes] = len(groups)
					groups = append(groups, groupBucket{rows: []*evalRow{r}})
				}
			}
		}

		for _, g := range groups {
			var rep *evalRow
			if len(g.rows) > 0 {
				rep = g.rows[0]
			}
			if stmt.Having != nil {
				ec := &evalContext{
					ctx:       ctx,
					engine:    e,
					params:    params,
					bindings:  bindings,
					row:       rep,
					groupRows: g.rows,
					cteScope:  cteScope,
					grouping:  defaultGrpState,
				}
				// Populate non-window SELECT aliases for HAVING resolution.
				havingAliases := make(map[string]Value, len(expItems))
				for _, ei := range expItems {
					if ei.hasWindow {
						continue
					}
					var v Value
					if ei.isDirect {
						if rep == nil || ei.bindIdx >= len(rep.slices) || rep.slices[ei.bindIdx].isNullRow {
							v = NullValue()
						} else {
							v = rep.slices[ei.bindIdx].values[ei.colIdx]
						}
					} else if av, aerr := evalExpr(ec, ei.expr); aerr == nil {
						v = av
					} else {
						continue
					}
					if ei.alias != "" {
						havingAliases[strings.ToLower(ei.alias)] = v
					}
					havingAliases[strings.ToLower(ei.label)] = v
				}
				ec.aliases = havingAliases
				hv, err := evalExpr(ec, stmt.Having)
				if err != nil {
					return nil, err
				}
				if !isTruthyWhere(hv) {
					continue
				}
			}
			preWindowRows = append(preWindowRows, windowInputRow{
				repRow:    rep,
				groupRows: g.rows,
				grouping:  defaultGrpState,
			})
		}
	} else {
		preWindowRows = make([]windowInputRow, len(workingRows))
		for i, r := range workingRows {
			preWindowRows[i] = windowInputRow{repRow: r}
		}
	}

	// Validate named WINDOW definitions and window chaining rules, then evaluate Window Functions.
	if len(stmt.NamedWindows) > 0 || len(allWindowExprs) > 0 {
		if err := validateWindowSpecs(stmt.NamedWindows, allWindowExprs); err != nil {
			return nil, err
		}
	}
	var winValsPerRow []map[*WindowExpr]Value
	if len(allWindowExprs) > 0 && len(preWindowRows) > 0 {
		var err error
		winValsPerRow, err = e.evaluateWindowFunctions(ctx, allWindowExprs, stmt.NamedWindows, preWindowRows, bindings, params, cteScope)
		if err != nil {
			return nil, err
		}
	}

	// Post-window QUALIFY filtering (prior to SELECT projection finalization, DISTINCT, ORDER BY, and LIMIT/OFFSET).
	if stmt.Qualify != nil && len(preWindowRows) > 0 {
		var err error
		preWindowRows, winValsPerRow, err = e.applyQualifyPostWindowFilter(
			ctx, stmt.Qualify, expItems, preWindowRows, winValsPerRow, bindings, params, cteScope,
		)
		if err != nil {
			return nil, err
		}
	}

	type orderByFastSlot struct {
		projIdx      int
		directBind   int
		directColIdx int
	}
	var fastOrderBuf [8]orderByFastSlot
	var fastOrder []orderByFastSlot
	needRowAliases := false
	if len(stmt.OrderBy) > 0 && len(preWindowRows) > 1 {
		if len(stmt.OrderBy) <= len(fastOrderBuf) {
			fastOrder = fastOrderBuf[:len(stmt.OrderBy)]
		} else {
			fastOrder = make([]orderByFastSlot, len(stmt.OrderBy))
		}
		for oi, ob := range stmt.OrderBy {
			slot := orderByFastSlot{projIdx: -1, directBind: -1, directColIdx: -1}
			if lit, ok := ob.Expr.(*LiteralExpr); ok && lit.Val.Kind() == KindInt64 {
				ord := int(lit.Val.Int64())
				if ord >= 1 && ord <= len(expItems) {
					slot.projIdx = ord - 1
				}
			} else if id, ok := ob.Expr.(*IdentExpr); ok {
				if id.Table == "" && id.Schema == "" {
					for colIdx, ei := range expItems {
						if (ei.alias != "" && strings.EqualFold(ei.alias, id.Name)) || strings.EqualFold(ei.label, id.Name) {
							slot.projIdx = colIdx
						}
					}
				}
				if slot.projIdx < 0 && canDirectSingleBind && id.Schema == "" &&
					(id.Table == "" || strings.EqualFold(id.Table, bindings[0].alias) || (bindings[0].alias == "" && strings.EqualFold(id.Table, bindings[0].tableName))) {
					if ci, exists := bindings[0].colIndex[strings.ToLower(id.Name)]; exists {
						slot.directBind = 0
						slot.directColIdx = ci
					}
				}
			} else {
				needRowAliases = true
			}
			fastOrder[oi] = slot
		}
	}

	type resultCandidate struct {
		proj       []Value
		repRow     *evalRow
		groupRows  []*evalRow
		aliases    map[string]Value
		windowVals map[*WindowExpr]Value
		grouping   *groupingEvalState
	}
	candidates := make([]resultCandidate, len(preWindowRows))
	nExp := len(expItems)
	var projArena []Value
	if len(preWindowRows) > 0 && nExp > 0 {
		projArena = make([]Value, len(preWindowRows)*nExp)
	}
	projEC := evalContext{
		ctx:      ctx,
		engine:   e,
		params:   params,
		bindings: bindings,
		cteScope: cteScope,
	}

	for i, wr := range preWindowRows {
		var wMap map[*WindowExpr]Value
		if i < len(winValsPerRow) {
			wMap = winValsPerRow[i]
		}
		projEC.row = wr.repRow
		projEC.groupRows = wr.groupRows
		projEC.windowVals = wMap
		projEC.grouping = wr.grouping

		var proj []Value
		if nExp > 0 {
			base := i * nExp
			proj = projArena[base : base+nExp : base+nExp]
		}
		var aliases map[string]Value
		if needRowAliases {
			aliases = make(map[string]Value, nExp)
		}
		for colIdx, ei := range expItems {
			var v Value
			if ei.isDirect {
				r := projEC.row
				if r == nil && len(projEC.groupRows) > 0 {
					r = projEC.groupRows[0]
				}
				if r == nil || ei.bindIdx >= len(r.slices) || r.slices[ei.bindIdx].isNullRow {
					v = NullValue()
				} else {
					v = r.slices[ei.bindIdx].values[ei.colIdx]
				}
			} else {
				var err error
				v, err = evalExpr(&projEC, ei.expr)
				if err != nil {
					return nil, err
				}
			}
			proj[colIdx] = v
			if needRowAliases {
				if ei.alias != "" {
					aliases[strings.ToLower(ei.alias)] = v
				}
				aliases[strings.ToLower(ei.label)] = v
			}
		}
		candidates[i] = resultCandidate{
			proj:       proj,
			repRow:     wr.repRow,
			groupRows:  wr.groupRows,
			aliases:    aliases,
			windowVals: wMap,
			grouping:   wr.grouping,
		}
	}

	// ORDER BY evaluation & stable sort
	if len(stmt.OrderBy) > 0 && len(candidates) > 1 {
		nOB := len(stmt.OrderBy)
		sortKeyFlat := make([]Value, len(candidates)*nOB)
		sortKeys := make([][]Value, len(candidates))
		sortEC := evalContext{
			ctx:      ctx,
			engine:   e,
			params:   params,
			bindings: bindings,
			cteScope: cteScope,
		}
		for ci := range candidates {
			cand := &candidates[ci]
			kBase := ci * nOB
			keys := sortKeyFlat[kBase : kBase+nOB : kBase+nOB]
			for oi, ob := range stmt.OrderBy {
				fs := fastOrder[oi]
				if fs.projIdx >= 0 {
					keys[oi] = cand.proj[fs.projIdx]
					continue
				}
				if fs.directBind >= 0 {
					r := cand.repRow
					if r == nil && len(cand.groupRows) > 0 {
						r = cand.groupRows[0]
					}
					if r == nil || fs.directBind >= len(r.slices) || r.slices[fs.directBind].isNullRow {
						keys[oi] = NullValue()
					} else {
						keys[oi] = r.slices[fs.directBind].values[fs.directColIdx]
					}
					continue
				}
				if lit, ok := ob.Expr.(*LiteralExpr); ok && lit.Val.Kind() == KindInt64 {
					ord := int(lit.Val.Int64())
					if ord < 1 || ord > len(cand.proj) {
						return nil, fmt.Errorf("%w: ORDER BY term %d out of range (1..%d)", ErrSyntax, ord, len(cand.proj))
					}
					keys[oi] = cand.proj[ord-1]
					continue
				}
				sortEC.row = cand.repRow
				sortEC.groupRows = cand.groupRows
				sortEC.aliases = cand.aliases
				sortEC.windowVals = cand.windowVals
				sortEC.grouping = cand.grouping
				kv, err := evalExpr(&sortEC, ob.Expr)
				if err != nil {
					return nil, err
				}
				keys[oi] = kv
			}
			sortKeys[ci] = keys
		}

		alreadySorted := true
		for i := 1; i < len(candidates); i++ {
			if compareOrderKeysLess(sortKeys[i], sortKeys[i-1], stmt.OrderBy) {
				alreadySorted = false
				break
			}
		}
		if !alreadySorted {
			indices := make([]int, len(candidates))
			for i := range indices {
				indices[i] = i
			}
			sort.SliceStable(indices, func(a, b int) bool {
				return compareOrderKeysLess(sortKeys[indices[a]], sortKeys[indices[b]], stmt.OrderBy)
			})

			sorted := make([]resultCandidate, len(candidates))
			for i, origIdx := range indices {
				sorted[i] = candidates[origIdx]
			}
			candidates = sorted
		}
	}

	// DISTINCT deduplication
	outRows := make([][]Value, 0, len(candidates))
	if stmt.Distinct {
		seen := make(map[string]bool, len(candidates))
		for _, c := range candidates {
			key := canonicalRowKey(c.proj)
			if seen[key] {
				continue
			}
			seen[key] = true
			outRows = append(outRows, c.proj)
		}
	} else {
		for _, c := range candidates {
			outRows = append(outRows, c.proj)
		}
	}

	// OFFSET & LIMIT
	constEC := &evalContext{ctx: ctx, engine: e, params: params, cteScope: cteScope}
	if stmt.Offset != nil {
		ov, err := evalExpr(constEC, stmt.Offset)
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
	if stmt.Limit != nil {
		lv, err := evalExpr(constEC, stmt.Limit)
		if err != nil {
			return nil, err
		}
		lim := int(toNumericValue(lv).Int64())
		if lim >= 0 && lim < len(outRows) {
			outRows = outRows[:lim]
		}
	}

	return &QueryResult{
		Columns:  outCols,
		ColTypes: outTypes,
		Rows:     outRows,
	}, nil
}

func canonicalGroupValue(v Value) Value {
	if v.Kind() == KindFloat64 {
		return ApplyAffinity(v, AffinityNumeric)
	}
	return v
}

// ============================================================================
// PRAGMA Execution
// ============================================================================

func (e *Engine) execPragma(ctx context.Context, stmt *PragmaStmt, params []NamedParam) (*QueryResult, bool, error) {
	up := strings.ToUpper(stmt.Name)
	ec := &evalContext{ctx: ctx, engine: e, params: params}

	switch up {
	case "INTEGRITY_CHECK", "QUICK_CHECK":
		msgs, err := e.pager.runIntegrityCheck()
		if err != nil {
			return nil, false, err
		}
		rows := make([][]Value, len(msgs))
		for i, m := range msgs {
			rows[i] = []Value{TextValue(m)}
		}
		return &QueryResult{
			Columns: []string{"integrity_check"},
			Rows:    rows,
		}, false, nil

	case "TABLE_INFO", "TABLE_XINFO":
		xinfo := up == "TABLE_XINFO"
		tblName := stmt.Arg
		if tblName == "" && stmt.HasValue && stmt.Value != nil {
			v, err := evalExpr(ec, stmt.Value)
			if err == nil {
				tblName = v.AsString()
			}
		}
		cols := []string{"cid", "name", "type", "notnull", "dflt_value", "pk"}
		if xinfo {
			cols = append(cols, "hidden")
		}
		ts := e.catalog.getTable(tblName)
		if ts == nil && isSQLiteDbPageTable(tblName) {
			ts = sqliteDbPageVirtualTable()
		}
		if ts == nil {
			low := strings.ToLower(tblName)
			if vt := e.catalog.vtabs[low]; vt != nil {
				rows := make([][]Value, len(vt.ColNames))
				for i, cname := range vt.ColNames {
					row := []Value{
						IntValue(int64(i)),
						TextValue(cname),
						TextValue(""),
						IntValue(0),
						NullValue(),
						IntValue(0),
					}
					if xinfo {
						row = append(row, IntValue(0))
					}
					rows[i] = row
				}
				return &QueryResult{Columns: cols, Rows: rows}, false, nil
			}
			if vs := e.catalog.views[low]; vs != nil {
				vCols, _, err := e.materializeView(ctx, vs)
				if err != nil {
					return nil, false, err
				}
				rows := make([][]Value, len(vCols))
				for i, cname := range vCols {
					row := []Value{
						IntValue(int64(i)),
						TextValue(cname),
						TextValue(""),
						IntValue(0),
						NullValue(),
						IntValue(0),
					}
					if xinfo {
						row = append(row, IntValue(0))
					}
					rows[i] = row
				}
				return &QueryResult{Columns: cols, Rows: rows}, false, nil
			}
			return &QueryResult{Columns: cols}, false, nil
		}
		var rows [][]Value
		cid := int64(0)
		for i, c := range ts.Columns {
			if !xinfo && c.IsGenerated {
				continue
			}
			nn := int64(0)
			if c.NotNull {
				nn = 1
			}
			dflt := NullValue()
			if c.HasDefault {
				dflt = TextValue(c.DefaultRaw)
			}
			outCID := cid
			if xinfo {
				outCID = int64(i)
			}
			row := []Value{
				IntValue(outCID),
				TextValue(c.Name),
				TextValue(c.TypeName),
				IntValue(nn),
				dflt,
				IntValue(int64(c.PrimaryKeyOrd)),
			}
			if xinfo {
				hidden := int64(0)
				if c.IsGenerated {
					if c.GeneratedStored {
						hidden = 3
					} else {
						hidden = 2
					}
				}
				row = append(row, IntValue(hidden))
			}
			rows = append(rows, row)
			cid++
		}
		return &QueryResult{Columns: cols, Rows: rows}, false, nil

	case "USER_VERSION":
		if stmt.HasValue || stmt.Arg != "" {
			var uv uint32
			if stmt.HasValue {
				v, err := evalExpr(ec, stmt.Value)
				if err != nil {
					return nil, false, err
				}
				uv = uint32(toNumericValue(v).Int64())
			} else {
				n, err := strconv.ParseInt(stmt.Arg, 10, 64)
				if err != nil {
					return nil, false, err
				}
				uv = uint32(n)
			}
			return nil, true, e.setUserVersionInTx(uv)
		}
		hdr := e.pager.currentHeader()
		return &QueryResult{
			Columns: []string{"user_version"},
			Rows:    [][]Value{{IntValue(int64(hdr.UserVersion))}},
		}, false, nil

	case "RECURSIVE_TRIGGERS":
		if stmt.HasValue || stmt.Arg != "" {
			var enabled bool
			if stmt.HasValue {
				v, err := evalExpr(ec, stmt.Value)
				if err != nil {
					return nil, false, err
				}
				if v.Kind() == KindText {
					s := strings.ToUpper(strings.TrimSpace(v.Text()))
					enabled = (s == "1" || s == "ON" || s == "TRUE" || s == "YES")
				} else {
					enabled = toNumericValue(v).Int64() != 0
				}
			} else {
				s := strings.ToUpper(strings.TrimSpace(stmt.Arg))
				enabled = (s == "1" || s == "ON" || s == "TRUE" || s == "YES")
			}
			e.setRecursiveTriggersEnabled(enabled)
			return &QueryResult{}, false, nil
		}
		flag := int64(0)
		if e.recursiveTriggersEnabled() {
			flag = 1
		}
		return &QueryResult{
			Columns: []string{"recursive_triggers"},
			Rows:    [][]Value{{IntValue(flag)}},
		}, false, nil

	case "ADAPTIVE_EXECUTION":
		if stmt.HasValue || stmt.Arg != "" {
			var enabled bool
			if stmt.HasValue {
				v, err := evalExpr(ec, stmt.Value)
				if err != nil {
					return nil, false, err
				}
				if v.Kind() == KindText {
					s := strings.ToUpper(strings.TrimSpace(v.Text()))
					enabled = (s == "1" || s == "ON" || s == "TRUE" || s == "YES")
				} else {
					enabled = toNumericValue(v).Int64() != 0
				}
			} else {
				s := strings.ToUpper(strings.TrimSpace(stmt.Arg))
				enabled = (s == "1" || s == "ON" || s == "TRUE" || s == "YES")
			}
			e.SetAdaptiveExecutionEnabled(enabled)
			return &QueryResult{}, false, nil
		}
		flag := int64(0)
		if e.AdaptiveExecutionEnabled() {
			flag = 1
		}
		return &QueryResult{
			Columns: []string{"adaptive_execution"},
			Rows:    [][]Value{{IntValue(flag)}},
		}, false, nil

	case "DATABASE_LIST":
		return e.execPragmaDatabaseList(), false, nil

	case "FOREIGN_KEYS":
		if stmt.HasValue || stmt.Arg != "" {
			var enabled bool
			if stmt.HasValue {
				v, err := evalExpr(ec, stmt.Value)
				if err != nil {
					return nil, false, err
				}
				if v.Kind() == KindText {
					s := strings.ToUpper(strings.TrimSpace(v.Text()))
					enabled = (s == "1" || s == "ON" || s == "TRUE" || s == "YES")
				} else {
					enabled = toNumericValue(v).Int64() != 0
				}
			} else {
				s := strings.ToUpper(strings.TrimSpace(stmt.Arg))
				enabled = (s == "1" || s == "ON" || s == "TRUE" || s == "YES")
			}
			e.setForeignKeysEnabled(enabled)
			return &QueryResult{}, false, nil
		}
		flag := int64(0)
		if e.foreignKeysEnabled() {
			flag = 1
		}
		return &QueryResult{
			Columns: []string{"foreign_keys"},
			Rows:    [][]Value{{IntValue(flag)}},
		}, false, nil

	case "FOREIGN_KEY_CHECK":
		tblArg := stmt.Arg
		if tblArg == "" && stmt.HasValue && stmt.Value != nil {
			if v, err := evalExpr(ec, stmt.Value); err == nil {
				tblArg = v.AsString()
			}
		}
		qr, err := e.execForeignKeyCheck(ctx, tblArg)
		return qr, false, err

	case "PAGE_SIZE":
		hdr := e.pager.currentHeader()
		return &QueryResult{
			Columns: []string{"page_size"},
			Rows:    [][]Value{{IntValue(int64(hdr.PageSize))}},
		}, false, nil

	case "PAGE_COUNT":
		return &QueryResult{
			Columns: []string{"page_count"},
			Rows:    [][]Value{{IntValue(int64(e.pager.currentPageCount()))}},
		}, false, nil

	case "FREELIST_COUNT":
		hdr := e.pager.currentHeader()
		return &QueryResult{
			Columns: []string{"freelist_count"},
			Rows:    [][]Value{{IntValue(int64(hdr.TotalFreelistPages))}},
		}, false, nil

	case "SCHEMA_VERSION":
		hdr := e.pager.currentHeader()
		return &QueryResult{
			Columns: []string{"schema_version"},
			Rows:    [][]Value{{IntValue(int64(hdr.SchemaCookie))}},
		}, false, nil

	case "ENCODING":
		return &QueryResult{
			Columns: []string{"encoding"},
			Rows:    [][]Value{{TextValue("UTF-8")}},
		}, false, nil

	case "JOURNAL_MODE":
		if stmt.HasValue || stmt.Arg != "" {
			reqMode := stmt.Arg
			if stmt.HasValue {
				v, err := evalExpr(ec, stmt.Value)
				if err != nil {
					return nil, false, err
				}
				reqMode = v.AsString()
			}
			newMode, err := e.switchJournalMode(reqMode)
			if err != nil {
				return nil, false, err
			}
			return &QueryResult{
				Columns: []string{"journal_mode"},
				Rows:    [][]Value{{TextValue(newMode)}},
			}, false, nil
		}
		return &QueryResult{
			Columns: []string{"journal_mode"},
			Rows:    [][]Value{{TextValue(e.pager.journalMode)}},
		}, false, nil

	case "WAL_CHECKPOINT":
		modeArg := stmt.Arg
		if modeArg == "" && stmt.HasValue && stmt.Value != nil {
			if v, err := evalExpr(ec, stmt.Value); err == nil {
				modeArg = v.AsString()
			}
		}
		busy, logFrames, ckptFrames, err := e.pager.walCheckpoint(modeArg)
		if err != nil {
			return nil, false, err
		}
		return &QueryResult{
			Columns: []string{"busy", "log", "checkpointed"},
			Rows: [][]Value{{
				IntValue(int64(busy)),
				IntValue(int64(logFrames)),
				IntValue(int64(ckptFrames)),
			}},
		}, false, nil

	case "AUTO_VACUUM":
		if stmt.HasValue || stmt.Arg != "" {
			var reqMode int
			if stmt.HasValue {
				v, err := evalExpr(ec, stmt.Value)
				if err != nil {
					return nil, false, err
				}
				if v.Kind() == KindInt64 || v.Kind() == KindFloat64 {
					reqMode, err = parseAutoVacuumModeValue("", true, toNumericValue(v).Int64())
				} else {
					reqMode, err = parseAutoVacuumModeValue(v.AsString(), false, 0)
				}
				if err != nil {
					return nil, false, err
				}
			} else {
				var err error
				if n, nerr := strconv.ParseInt(strings.TrimSpace(stmt.Arg), 10, 64); nerr == nil {
					reqMode, err = parseAutoVacuumModeValue("", true, n)
				} else {
					reqMode, err = parseAutoVacuumModeValue(stmt.Arg, false, 0)
				}
				if err != nil {
					return nil, false, err
				}
			}
			if err := e.setAutoVacuumMode(ctx, reqMode); err != nil {
				return nil, true, err
			}
			return &QueryResult{}, true, nil
		}
		return &QueryResult{
			Columns: []string{"auto_vacuum"},
			Rows:    [][]Value{{IntValue(int64(e.currentAutoVacuumModeInt()))}},
		}, false, nil

	case "INCREMENTAL_VACUUM":
		maxPages := 0
		if stmt.HasValue && stmt.Value != nil {
			v, err := evalExpr(ec, stmt.Value)
			if err != nil {
				return nil, false, err
			}
			maxPages = int(toNumericValue(v).Int64())
		} else if strings.TrimSpace(stmt.Arg) != "" {
			n, err := strconv.ParseInt(strings.TrimSpace(stmt.Arg), 10, 64)
			if err != nil {
				return nil, false, fmt.Errorf("%w: invalid incremental_vacuum page count %q", ErrSyntax, stmt.Arg)
			}
			maxPages = int(n)
		}
		if _, err := e.pager.incrementalVacuumPages(maxPages, e.catalog); err != nil {
			return nil, true, err
		}
		cat, err := e.pager.loadCatalog()
		if err != nil {
			return nil, true, err
		}
		e.catalog = cat
		return &QueryResult{}, true, nil

	case "PREFER_MERGE_JOIN":
		if stmt.HasValue || stmt.Arg != "" {
			var enabled bool
			if stmt.HasValue {
				v, err := evalExpr(ec, stmt.Value)
				if err != nil {
					return nil, false, err
				}
				if v.Kind() == KindText {
					s := strings.ToUpper(strings.TrimSpace(v.Text()))
					enabled = (s == "1" || s == "ON" || s == "TRUE" || s == "YES")
				} else {
					enabled = toNumericValue(v).Int64() != 0
				}
			} else {
				s := strings.ToUpper(strings.TrimSpace(stmt.Arg))
				enabled = (s == "1" || s == "ON" || s == "TRUE" || s == "YES")
			}
			e.setPreferMergeJoinEnabled(enabled)
			return &QueryResult{}, false, nil
		}
		flag := int64(0)
		if e.preferMergeJoinEnabled() {
			flag = 1
		}
		return &QueryResult{
			Columns: []string{"prefer_merge_join"},
			Rows:    [][]Value{{IntValue(flag)}},
		}, false, nil

	case "BLOOM_JOIN", "BLOOM_SEMI_JOIN":
		if stmt.HasValue || stmt.Arg != "" {
			var enabled bool
			if stmt.HasValue {
				v, err := evalExpr(ec, stmt.Value)
				if err != nil {
					return nil, false, err
				}
				if v.Kind() == KindText {
					s := strings.ToUpper(strings.TrimSpace(v.Text()))
					enabled = (s == "1" || s == "ON" || s == "TRUE" || s == "YES")
				} else {
					enabled = toNumericValue(v).Int64() != 0
				}
			} else {
				s := strings.ToUpper(strings.TrimSpace(stmt.Arg))
				enabled = (s == "1" || s == "ON" || s == "TRUE" || s == "YES")
			}
			e.setBloomJoinEnabled(enabled)
			return &QueryResult{}, false, nil
		}
		flag := int64(0)
		if e.bloomJoinEnabled() {
			flag = 1
		}
		return &QueryResult{
			Columns: []string{strings.ToLower(stmt.Name)},
			Rows:    [][]Value{{IntValue(flag)}},
		}, false, nil

	case "HEXKEY":
		res, err := e.execPragmaHexKey(ec, stmt)
		return res, false, err

	case "REKEY":
		res, err := e.execPragmaRekey(ec, stmt)
		return res, false, err

	case "CIPHER_STATUS":
		return e.execPragmaCipherStatus(), false, nil

	case "VECTORIZED_EXECUTION":
		return e.execPragmaVectorizedExecution(ec, stmt), false, nil

	case "JOIN_ORDER_FIXED":
		return e.execPragmaJoinOrderFixed(ec, stmt), false, nil

	default:
		// SQLite ignores unknown PRAGMAs gracefully without error.
		if stmt.Arg != "" {
			if n, err := strconv.ParseInt(stmt.Arg, 10, 64); err == nil && up == "CACHE_SIZE" {
				_ = n
			}
		}
		return &QueryResult{}, false, nil
	}
}

func (e *Engine) setUserVersionInTx(uv uint32) error {
	e.pager.txHeader.UserVersion = uv
	return e.pager.syncTxHeaderToPage1()
}
