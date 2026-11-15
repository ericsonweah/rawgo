package sqlite

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

const maxFKCascadeDepth = 64

// ============================================================================
// ALTER TABLE Execution (ADD COLUMN, RENAME TO, RENAME COLUMN, DROP COLUMN)
// ============================================================================

func isReservedSystemTable(name string) bool {
	low := strings.ToLower(strings.TrimSpace(name))
	return low == "sqlite_schema" || low == "sqlite_master" || strings.HasPrefix(low, "sqlite_")
}

func parseTableAST(ts *tableSchema) (*CreateTableStmt, error) {
	stmts, err := ParseSQL(ts.SQL)
	if err != nil || len(stmts) == 0 {
		return nil, fmt.Errorf("sqlite: failed to parse schema SQL for table %s: %w", ts.Name, err)
	}
	ct, ok := stmts[0].(*CreateTableStmt)
	if !ok {
		return nil, fmt.Errorf("sqlite: unexpected schema AST for table %s", ts.Name)
	}
	return ct, nil
}

func (e *Engine) execAlterTable(ctx context.Context, stmt *AlterTableStmt, params []NamedParam) error {
	if isReservedSystemTable(stmt.Table) {
		return fmt.Errorf("%w: table %s may not be altered", ErrSyntax, stmt.Table)
	}
	ts := e.catalog.tables[strings.ToLower(stmt.Table)]
	if ts == nil {
		return fmt.Errorf("%w: %s", ErrNoSuchTable, stmt.Table)
	}

	switch stmt.Action {
	case AlterAddColumn:
		return e.execAlterAddColumn(ctx, ts, stmt.NewColumn, params)
	case AlterRenameTable:
		return e.execAlterRenameTable(ts, stmt.NewTableName)
	case AlterRenameColumn:
		return e.execAlterRenameColumn(ts, stmt.OldColumnName, stmt.NewColumnName)
	case AlterDropColumn:
		return e.execAlterDropColumn(ts, stmt.DropColumnName)
	default:
		return fmt.Errorf("%w: unsupported ALTER TABLE action", ErrSyntax)
	}
}

func (e *Engine) execAlterAddColumn(ctx context.Context, ts *tableSchema, newCol ColumnDef, params []NamedParam) error {
	if _, exists := ts.ColIndex[strings.ToLower(newCol.Name)]; exists {
		return fmt.Errorf("%w: duplicate column name: %s", ErrSyntax, newCol.Name)
	}
	if newCol.PrimaryKey {
		return fmt.Errorf("%w: Cannot add a PRIMARY KEY column", ErrSyntax)
	}
	if newCol.Unique {
		return fmt.Errorf("%w: Cannot add a UNIQUE column", ErrSyntax)
	}

	strictType := ""
	aff := DetermineAffinity(newCol.TypeName)
	if ts.Strict {
		var err error
		strictType, aff, err = parseStrictColumnType(ts.Name, newCol.Name, newCol.TypeName)
		if err != nil {
			return err
		}
	}
	tmpCol := columnSchema{
		Name:       newCol.Name,
		TypeName:   newCol.TypeName,
		StrictType: strictType,
		Affinity:   aff,
	}
	defaultVal := NullValue()
	if newCol.HasDefault && newCol.DefaultExpr != nil {
		if exprReferencesIdent(newCol.DefaultExpr) {
			if fc, isFC := newCol.DefaultExpr.(*FuncCallExpr); !isFC ||
				(fc.Name != "CURRENT_TIMESTAMP" && fc.Name != "CURRENT_DATE" && fc.Name != "CURRENT_TIME") {
				return fmt.Errorf("%w: Cannot add a column with non-constant default", ErrSyntax)
			}
		}
		ec := &evalContext{ctx: ctx, engine: e, params: params}
		dv, err := evalExpr(ec, newCol.DefaultExpr)
		if err != nil {
			return err
		}
		if !dv.IsNull() {
			defaultVal = applyColumnValueAffinity(tmpCol, dv)
		}
	}

	if !newCol.IsGenerated && newCol.NotNull && defaultVal.IsNull() {
		return fmt.Errorf("%w: Cannot add a NOT NULL column with default value NULL", ErrConstraint)
	}

	ct, err := parseTableAST(ts)
	if err != nil {
		return err
	}
	ct.Strict = ts.Strict
	if ts.WithoutRowID {
		return e.execAlterAddColumnWithoutRowID(ctx, ts, ct, newCol, defaultVal, params)
	}

	// Materialize existing rows prior to updating table schema & rewriting records.
	type existingRow struct {
		rowid int64
		vals  []Value
	}
	var existing []existingRow
	err = e.pager.tableScan(ts.RootPage, func(rowid int64, payload []byte) (bool, error) {
		vals, derr := decodeTableRow(ts, rowid, payload)
		if derr != nil {
			return false, derr
		}
		existing = append(existing, existingRow{rowid: rowid, vals: vals})
		return true, nil
	})
	if err != nil {
		return err
	}

	ct.Columns = append(ct.Columns, newCol)
	newSQL := formatCreateTableSQL(ct)
	if err := e.pager.updateSchemaEntry(ts.SchemaRowID, "table", ts.Name, ts.Name, ts.RootPage, TextValue(newSQL)); err != nil {
		return err
	}
	if err := e.reloadCatalog(); err != nil {
		return err
	}

	newTS := e.catalog.tables[strings.ToLower(ts.Name)]
	for _, r := range existing {
		newVals := make([]Value, len(r.vals)+1)
		copy(newVals, r.vals)
		newVals[len(r.vals)] = defaultVal
		if err := e.computeAllGeneratedColumns(ctx, newTS, r.rowid, true, newVals); err != nil {
			return err
		}
		if err := e.validateRowConstraints(ctx, newTS, r.rowid, newVals, params); err != nil {
			return err
		}
		if err := e.validateChildForeignKeys(newTS, newVals); err != nil {
			return err
		}
		if _, err := e.pager.tableInsert(newTS.RootPage, r.rowid, encodeTableRow(newTS, newVals), true); err != nil {
			return err
		}
	}
	return nil
}

func (e *Engine) execAlterRenameTable(ts *tableSchema, newName string) error {
	if isReservedSystemTable(newName) {
		return fmt.Errorf("%w: table %s may not be created", ErrSyntax, newName)
	}
	newLow := strings.ToLower(newName)
	if e.catalog.tables[newLow] != nil || e.catalog.indexes[newLow] != nil {
		return fmt.Errorf("%w: there is already another table or index with this name: %s", ErrSyntax, newName)
	}

	oldName := ts.Name
	ct, err := parseTableAST(ts)
	if err != nil {
		return err
	}
	ct.Name = newName
	renameTableRefsInCreateAST(ct, oldName, newName)
	newTableSQL := formatCreateTableSQL(ct)

	if err := e.pager.updateSchemaEntry(ts.SchemaRowID, "table", newName, newName, ts.RootPage, TextValue(newTableSQL)); err != nil {
		return err
	}

	// Update indexes owned by ts (autoindexes and explicit CREATE INDEX entries).
	autoOrd := 0
	for _, idx := range ts.Indexes {
		if idx.AutoIndex {
			autoOrd++
			autoName := fmt.Sprintf("sqlite_autoindex_%s_%d", newName, autoOrd)
			if err := e.pager.updateSchemaEntry(idx.SchemaRowID, "index", autoName, newName, idx.RootPage, NullValue()); err != nil {
				return err
			}
			continue
		}
		stmts, err := ParseSQL(idx.SQL)
		if err != nil || len(stmts) == 0 {
			return fmt.Errorf("sqlite: failed to parse index %s SQL: %w", idx.Name, err)
		}
		ci, ok := stmts[0].(*CreateIndexStmt)
		if !ok {
			return fmt.Errorf("sqlite: unexpected AST for index %s", idx.Name)
		}
		ci.Table = newName
		for j := range ci.Columns {
			if ci.Columns[j].Expr != nil && renameTableQualifierInExpr(ci.Columns[j].Expr, oldName, newName) {
				ci.Columns[j].RawExpr = ""
			}
		}
		if ci.Where != nil {
			renameTableQualifierInExpr(ci.Where, oldName, newName)
		}
		newIdxSQL := formatCreateIndexSQL(ci)
		if err := e.pager.updateSchemaEntry(idx.SchemaRowID, "index", ci.Name, newName, idx.RootPage, TextValue(newIdxSQL)); err != nil {
			return err
		}
	}

	// Update sqlite_sequence table entry if AUTOINCREMENT was used.
	if ts.AutoIncrement {
		if err := e.renameSqliteSequenceTable(oldName, newName); err != nil {
			return err
		}
	}
	if err := e.renameStat1Table(oldName, newName); err != nil {
		return err
	}
	if err := e.renameStat4Table(oldName, newName); err != nil {
		return err
	}

	// Update child foreign-key REFERENCES in other tables (matching SQLite 3.25+ behavior).
	for otherLow, otherTS := range e.catalog.tables {
		if otherLow == strings.ToLower(oldName) || isReservedSystemTable(otherTS.Name) {
			continue
		}
		referencesOld := false
		for _, fk := range otherTS.ForeignKeys {
			if strings.EqualFold(fk.RefTable, oldName) {
				referencesOld = true
				break
			}
		}
		if !referencesOld {
			continue
		}
		otherCT, err := parseTableAST(otherTS)
		if err != nil {
			return err
		}
		if renameTableRefsInCreateAST(otherCT, oldName, newName) {
			otherSQL := formatCreateTableSQL(otherCT)
			if err := e.pager.updateSchemaEntry(otherTS.SchemaRowID, "table", otherTS.Name, otherTS.Name, otherTS.RootPage, TextValue(otherSQL)); err != nil {
				return err
			}
		}
	}

	return e.reloadCatalog()
}

func renameTableRefsInCreateAST(ct *CreateTableStmt, oldTable, newTable string) bool {
	changed := false
	for i := range ct.Columns {
		if ct.Columns[i].References != nil && strings.EqualFold(ct.Columns[i].References.Table, oldTable) {
			ct.Columns[i].References.Table = newTable
			changed = true
		}
	}
	for i := range ct.Constraints {
		if ct.Constraints[i].ForeignKey != nil && strings.EqualFold(ct.Constraints[i].ForeignKey.Table, oldTable) {
			ct.Constraints[i].ForeignKey.Table = newTable
			changed = true
		}
	}
	return changed
}

func (e *Engine) renameSqliteSequenceTable(oldName, newName string) error {
	seqTbl := e.catalog.tables["sqlite_sequence"]
	if seqTbl == nil {
		return nil
	}
	type seqUpdate struct {
		rowid int64
		seq   Value
	}
	var updates []seqUpdate
	err := e.pager.tableScan(seqTbl.RootPage, func(rowid int64, payload []byte) (bool, error) {
		vals, err := decodeTableRow(seqTbl, rowid, payload)
		if err != nil {
			return false, err
		}
		if len(vals) >= 2 && strings.EqualFold(vals[0].AsString(), oldName) {
			updates = append(updates, seqUpdate{rowid: rowid, seq: vals[1]})
		}
		return true, nil
	})
	if err != nil {
		return err
	}
	for _, u := range updates {
		rec := EncodeRecord([]Value{TextValue(newName), u.seq})
		if _, err := e.pager.tableInsert(seqTbl.RootPage, u.rowid, rec, true); err != nil {
			return err
		}
	}
	return nil
}

func (e *Engine) execAlterRenameColumn(ts *tableSchema, oldCol, newCol string) error {
	oldIdx, exists := ts.ColIndex[strings.ToLower(oldCol)]
	if !exists {
		return fmt.Errorf("%w: no such column: %q", ErrNoSuchColumn, oldCol)
	}
	if !strings.EqualFold(oldCol, newCol) {
		if _, dup := ts.ColIndex[strings.ToLower(newCol)]; dup {
			return fmt.Errorf("%w: duplicate column name: %s", ErrSyntax, newCol)
		}
	}

	ct, err := parseTableAST(ts)
	if err != nil {
		return err
	}
	ct.Columns[oldIdx].Name = newCol
	for i := range ct.Columns {
		renameColumnInExpr(ct.Columns[i].CheckExpr, oldCol, newCol)
		renameColumnInExpr(ct.Columns[i].GeneratedExpr, oldCol, newCol)
		if ct.Columns[i].References != nil && strings.EqualFold(ct.Columns[i].References.Table, ts.Name) {
			for j, rc := range ct.Columns[i].References.Columns {
				if strings.EqualFold(rc, oldCol) {
					ct.Columns[i].References.Columns[j] = newCol
				}
			}
		}
	}
	for i := range ct.Constraints {
		tc := &ct.Constraints[i]
		for j := range tc.Columns {
			if strings.EqualFold(tc.Columns[j].Name, oldCol) {
				tc.Columns[j].Name = newCol
			}
		}
		for j := range tc.LocalCols {
			if strings.EqualFold(tc.LocalCols[j], oldCol) {
				tc.LocalCols[j] = newCol
			}
		}
		if tc.ForeignKey != nil && strings.EqualFold(tc.ForeignKey.Table, ts.Name) {
			for j, rc := range tc.ForeignKey.Columns {
				if strings.EqualFold(rc, oldCol) {
					tc.ForeignKey.Columns[j] = newCol
				}
			}
		}
		renameColumnInExpr(tc.CheckExpr, oldCol, newCol)
	}

	newTableSQL := formatCreateTableSQL(ct)
	if err := e.pager.updateSchemaEntry(ts.SchemaRowID, "table", ts.Name, ts.Name, ts.RootPage, TextValue(newTableSQL)); err != nil {
		return err
	}

	// Update explicit CREATE INDEX SQL definitions that reference oldCol.
	for _, idx := range ts.Indexes {
		if idx.AutoIndex {
			continue
		}
		stmts, err := ParseSQL(idx.SQL)
		if err != nil || len(stmts) == 0 {
			return fmt.Errorf("sqlite: failed to parse index %s SQL: %w", idx.Name, err)
		}
		ci, ok := stmts[0].(*CreateIndexStmt)
		if !ok {
			continue
		}
		changed := false
		for j := range ci.Columns {
			if ci.Columns[j].Expr != nil {
				if exprReferencesColumnName(ci.Columns[j].Expr, oldCol) {
					renameColumnInExpr(ci.Columns[j].Expr, oldCol, newCol)
					ci.Columns[j].RawExpr = ""
					changed = true
				}
			} else if strings.EqualFold(ci.Columns[j].Name, oldCol) {
				ci.Columns[j].Name = newCol
				changed = true
			}
		}
		if ci.Where != nil && exprReferencesColumnName(ci.Where, oldCol) {
			renameColumnInExpr(ci.Where, oldCol, newCol)
			changed = true
		}
		if changed {
			newIdxSQL := formatCreateIndexSQL(ci)
			if err := e.pager.updateSchemaEntry(idx.SchemaRowID, "index", ci.Name, ts.Name, idx.RootPage, TextValue(newIdxSQL)); err != nil {
				return err
			}
		}
	}

	// Update any child tables referencing ts(oldCol) in FOREIGN KEY constraints.
	for otherLow, otherTS := range e.catalog.tables {
		if otherLow == strings.ToLower(ts.Name) || isReservedSystemTable(otherTS.Name) {
			continue
		}
		otherCT, err := parseTableAST(otherTS)
		if err != nil {
			return err
		}
		changed := false
		for i := range otherCT.Columns {
			ref := otherCT.Columns[i].References
			if ref != nil && strings.EqualFold(ref.Table, ts.Name) {
				for j, rc := range ref.Columns {
					if strings.EqualFold(rc, oldCol) {
						ref.Columns[j] = newCol
						changed = true
					}
				}
			}
		}
		for i := range otherCT.Constraints {
			ref := otherCT.Constraints[i].ForeignKey
			if ref != nil && strings.EqualFold(ref.Table, ts.Name) {
				for j, rc := range ref.Columns {
					if strings.EqualFold(rc, oldCol) {
						ref.Columns[j] = newCol
						changed = true
					}
				}
			}
		}
		if changed {
			otherSQL := formatCreateTableSQL(otherCT)
			if err := e.pager.updateSchemaEntry(otherTS.SchemaRowID, "table", otherTS.Name, otherTS.Name, otherTS.RootPage, TextValue(otherSQL)); err != nil {
				return err
			}
		}
	}

	return e.reloadCatalog()
}

func (e *Engine) execAlterDropColumn(ts *tableSchema, colName string) error {
	dropIdx, exists := ts.ColIndex[strings.ToLower(colName)]
	if !exists {
		return fmt.Errorf("%w: no such column: %q", ErrNoSuchColumn, colName)
	}
	if len(ts.Columns) <= 1 {
		return fmt.Errorf("%w: cannot drop column %q: no other columns exist", ErrConstraint, colName)
	}
	if ts.Columns[dropIdx].PrimaryKeyOrd > 0 {
		return fmt.Errorf("%w: cannot drop PRIMARY KEY column: %q", ErrConstraint, colName)
	}

	// Reject if column is referenced by any index (UNIQUE autoindex, expression index, or partial CREATE INDEX).
	for _, idx := range ts.Indexes {
		for _, ci := range idx.ColIndices {
			if ci == dropIdx {
				return fmt.Errorf("%w: cannot drop column %q: column is indexed by %s", ErrConstraint, colName, idx.Name)
			}
		}
		for _, ex := range idx.ColExprs {
			if exprReferencesColumnName(ex, colName) {
				return fmt.Errorf("%w: cannot drop column %q: column is referenced in index %s expression", ErrConstraint, colName, idx.Name)
			}
		}
		if exprReferencesColumnName(idx.Where, colName) {
			return fmt.Errorf("%w: cannot drop column %q: column is referenced in partial index %s WHERE clause", ErrConstraint, colName, idx.Name)
		}
	}

	// Reject if column participates in an outgoing foreign key on ts.
	for _, fk := range ts.ForeignKeys {
		for _, lci := range fk.LocalCols {
			if lci == dropIdx {
				return fmt.Errorf("%w: cannot drop column %q: column is part of a foreign key", ErrConstraint, colName)
			}
		}
	}

	// Reject if column is referenced by any incoming foreign key from any table (including self).
	for _, otherTS := range e.catalog.tables {
		for _, fk := range otherTS.ForeignKeys {
			if !strings.EqualFold(fk.RefTable, ts.Name) {
				continue
			}
			for _, rc := range fk.RefCols {
				if strings.EqualFold(rc, colName) {
					return fmt.Errorf("%w: cannot drop column %q: referenced by foreign key in %s", ErrConstraint, colName, otherTS.Name)
				}
			}
		}
	}

	ct, err := parseTableAST(ts)
	if err != nil {
		return err
	}
	if ct.Columns[dropIdx].Unique {
		return fmt.Errorf("%w: cannot drop UNIQUE column: %q", ErrConstraint, colName)
	}
	if ct.Columns[dropIdx].References != nil {
		return fmt.Errorf("%w: cannot drop column %q: column has foreign key constraint", ErrConstraint, colName)
	}
	for idxCol, cd := range ct.Columns {
		if exprReferencesColumnName(cd.CheckExpr, colName) {
			return fmt.Errorf("%w: cannot drop column %q: referenced in CHECK constraint", ErrConstraint, colName)
		}
		if idxCol != dropIdx && exprReferencesColumnName(cd.GeneratedExpr, colName) {
			return fmt.Errorf("%w: cannot drop column %q: referenced in generated column %q", ErrConstraint, colName, cd.Name)
		}
	}
	for _, tc := range ct.Constraints {
		for _, ic := range tc.Columns {
			if strings.EqualFold(ic.Name, colName) {
				return fmt.Errorf("%w: cannot drop column %q: referenced in table constraint", ErrConstraint, colName)
			}
		}
		for _, lc := range tc.LocalCols {
			if strings.EqualFold(lc, colName) {
				return fmt.Errorf("%w: cannot drop column %q: referenced in FOREIGN KEY constraint", ErrConstraint, colName)
			}
		}
		if exprReferencesColumnName(tc.CheckExpr, colName) {
			return fmt.Errorf("%w: cannot drop column %q: referenced in CHECK constraint", ErrConstraint, colName)
		}
	}
	if ts.WithoutRowID {
		return e.execAlterDropColumnWithoutRowID(ts, ct, dropIdx)
	}

	// Materialize all existing rows before schema update.
	type existingRow struct {
		rowid int64
		vals  []Value
	}
	var existing []existingRow
	err = e.pager.tableScan(ts.RootPage, func(rowid int64, payload []byte) (bool, error) {
		vals, derr := decodeTableRow(ts, rowid, payload)
		if derr != nil {
			return false, derr
		}
		existing = append(existing, existingRow{rowid: rowid, vals: vals})
		return true, nil
	})
	if err != nil {
		return err
	}

	ct.Columns = append(ct.Columns[:dropIdx], ct.Columns[dropIdx+1:]...)
	newTableSQL := formatCreateTableSQL(ct)
	if err := e.pager.updateSchemaEntry(ts.SchemaRowID, "table", ts.Name, ts.Name, ts.RootPage, TextValue(newTableSQL)); err != nil {
		return err
	}
	if err := e.reloadCatalog(); err != nil {
		return err
	}

	newTS := e.catalog.tables[strings.ToLower(ts.Name)]
	for _, r := range existing {
		newVals := make([]Value, 0, len(r.vals)-1)
		for i, v := range r.vals {
			if i != dropIdx {
				newVals = append(newVals, v)
			}
		}
		if _, err := e.pager.tableInsert(newTS.RootPage, r.rowid, encodeTableRow(newTS, newVals), true); err != nil {
			return err
		}
	}
	return nil
}

// ============================================================================
// Enforced Foreign Keys & PRAGMA foreign_key_check
// ============================================================================

func resolveParentFKCols(parent *tableSchema, fk foreignKeySchema) ([]int, error) {
	if parent == nil {
		return nil, fmt.Errorf("%w: FOREIGN KEY constraint failed", ErrConstraint)
	}
	refColIndices := make([]int, len(fk.LocalCols))
	if len(fk.RefCols) == 0 {
		if len(parent.PKColIndices) == 0 || len(parent.PKColIndices) != len(fk.LocalCols) {
			return nil, fmt.Errorf("%w: foreign key mismatch - referencing %s", ErrConstraint, parent.Name)
		}
		copy(refColIndices, parent.PKColIndices)
		return refColIndices, nil
	}
	if len(fk.RefCols) != len(fk.LocalCols) {
		return nil, fmt.Errorf("%w: foreign key mismatch - column count mismatch on %s", ErrConstraint, parent.Name)
	}
	for i, rc := range fk.RefCols {
		ci, ok := parent.ColIndex[strings.ToLower(rc)]
		if !ok {
			return nil, fmt.Errorf("%w: foreign key mismatch - unknown column %s.%s", ErrConstraint, parent.Name, rc)
		}
		refColIndices[i] = ci
	}
	return refColIndices, nil
}

func (e *Engine) parentKeyExists(parent *tableSchema, refColIndices []int, rawChildVals []Value) (bool, error) {
	coerced := make([]Value, len(refColIndices))
	for i, rci := range refColIndices {
		coerced[i] = ApplyAffinity(rawChildVals[i], parent.Columns[rci].Affinity)
	}
	if parent.WithoutRowID {
		return e.parentKeyExistsWithoutRowID(parent, refColIndices, coerced)
	}

	// Fast path 1: single-column INTEGER PRIMARY KEY (rowid alias) -> O(log N) B-Tree point get.
	if len(refColIndices) == 1 && refColIndices[0] == parent.RowIDColIdx {
		if coerced[0].Kind() != KindInt64 {
			return false, nil
		}
		_, exists, err := e.pager.tableGet(parent.RootPage, coerced[0].Int64())
		return exists, err
	}

	// Fast path 2: matching B-Tree index prefix on parent -> O(log N) index lookup.
	for _, idx := range parent.Indexes {
		if idx.IsPartial || len(idx.ColIndices) < len(refColIndices) {
			continue
		}
		prefixMatch := true
		for i, rci := range refColIndices {
			if idx.ColIndices[i] != rci || !isBinaryCollation(idx.Columns[i].Collation) {
				prefixMatch = false
				break
			}
		}
		if prefixMatch {
			found := false
			err := e.pager.indexLookupEqual(idx.RootPage, coerced, idx.Desc, func(_ []Value, _ int64) (bool, error) {
				found = true
				return false, nil
			})
			return found, err
		}
	}

	// Fallback: full parent B-Tree scan.
	matched := false
	err := e.pager.tableScan(parent.RootPage, func(prid int64, payload []byte) (bool, error) {
		pvals, err := decodeTableRow(parent, prid, payload)
		if err != nil {
			return false, err
		}
		for i, rci := range refColIndices {
			if pvals[rci].IsNull() || CompareValues(coerced[i], pvals[rci]) != 0 {
				return true, nil
			}
		}
		matched = true
		return false, nil
	})
	return matched, err
}

func (e *Engine) validateChildForeignKeys(ts *tableSchema, logicalVals []Value) error {
	if !e.foreignKeysEnabled() || len(ts.ForeignKeys) == 0 {
		return nil
	}
	for _, fk := range ts.ForeignKeys {
		allNonNull := true
		fkVals := make([]Value, len(fk.LocalCols))
		for i, lci := range fk.LocalCols {
			fkVals[i] = logicalVals[lci]
			if fkVals[i].IsNull() {
				allNonNull = false
				break
			}
		}
		if !allNonNull {
			continue
		}
		parent := e.catalog.tables[strings.ToLower(fk.RefTable)]
		refColIndices, err := resolveParentFKCols(parent, fk)
		if err != nil {
			return err
		}
		ok, err := e.parentKeyExists(parent, refColIndices, fkVals)
		if err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf("%w: FOREIGN KEY constraint failed", ErrConstraint)
		}
	}
	return nil
}

func sortedCatalogTables(cat *catalog) []*tableSchema {
	keys := make([]string, 0, len(cat.tables))
	for k := range cat.tables {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]*tableSchema, len(keys))
	for i, k := range keys {
		out[i] = cat.tables[k]
	}
	return out
}

type fkChildRef struct {
	hasRowID bool
	rowid    int64
	pkVals   []Value
	key      string
}

func (e *Engine) findReferencingChildRefs(child *tableSchema, fk foreignKeySchema, parent *tableSchema, refColIndices []int, parentKeyVals []Value) ([]fkChildRef, error) {
	// If any referenced column in the parent row was NULL, no child row can match it via SQL equality.
	targetKeys := make([]Value, len(refColIndices))
	for i, rci := range refColIndices {
		if parentKeyVals[rci].IsNull() {
			return nil, nil
		}
		targetKeys[i] = parentKeyVals[rci]
	}

	matchesChildVals := func(cvals []Value) bool {
		for i, lci := range fk.LocalCols {
			if cvals[lci].IsNull() {
				return false
			}
			if CompareValues(ApplyAffinity(cvals[lci], parent.Columns[refColIndices[i]].Affinity), targetKeys[i]) != 0 {
				return false
			}
		}
		return true
	}

	var depRefs []fkChildRef
	if child.WithoutRowID {
		err := e.pager.clusteredScan(child.RootPage, child, func(pk []Value, cvals []Value) (bool, error) {
			if matchesChildVals(cvals) {
				depRefs = append(depRefs, fkChildRef{
					hasRowID: false,
					pkVals:   pk,
					key:      canonicalRowKey(pk),
				})
			}
			return true, nil
		})
		return depRefs, err
	}

	err := e.pager.tableScan(child.RootPage, func(crid int64, payload []byte) (bool, error) {
		cvals, err := decodeTableRow(child, crid, payload)
		if err != nil {
			return false, err
		}
		if matchesChildVals(cvals) {
			depRefs = append(depRefs, fkChildRef{
				hasRowID: true,
				rowid:    crid,
				key:      strconv.FormatInt(crid, 10),
			})
		}
		return true, nil
	})
	return depRefs, err
}

func (e *Engine) getChildRowByRef(child *tableSchema, ref fkChildRef) ([]Value, bool, error) {
	if !ref.hasRowID {
		return e.pager.clusteredGet(child.RootPage, child, ref.pkVals)
	}
	raw, ok, err := e.pager.tableGet(child.RootPage, ref.rowid)
	if err != nil || !ok {
		return nil, ok, err
	}
	cvals, err := decodeTableRow(child, ref.rowid, raw)
	if err != nil {
		return nil, false, err
	}
	return cvals, true, nil
}

func (e *Engine) evalChildColumnDefault(ctx context.Context, col columnSchema, params []NamedParam) (Value, error) {
	if !col.HasDefault || col.DefaultExpr == nil {
		return NullValue(), nil
	}
	if col.HasLiteralDefault {
		return col.DefaultVal, nil
	}
	ec := &evalContext{ctx: ctx, engine: e, params: params}
	dv, err := evalExpr(ec, col.DefaultExpr)
	if err != nil {
		return Value{}, err
	}
	if dv.IsNull() {
		return NullValue(), nil
	}
	return ApplyAffinity(dv, col.Affinity), nil
}

type pendingChildRowUpdate struct {
	ref      fkChildRef
	oldVals  []Value
	newRowID int64
	newVals  []Value
}

// handleForeignKeysAfterParentDelete enforces ON DELETE actions AFTER the parent row has been removed from parent's B-Tree.
func (e *Engine) handleForeignKeysAfterParentDelete(
	ctx context.Context,
	parent *tableSchema,
	deletedParentVals []Value,
	params []NamedParam,
	depth int,
) error {
	if !e.foreignKeysEnabled() {
		return nil
	}
	if depth > maxFKCascadeDepth {
		return fmt.Errorf("%w: FOREIGN KEY cascade depth limit (%d) exceeded", ErrConstraint, maxFKCascadeDepth)
	}

	for _, child := range sortedCatalogTables(e.catalog) {
		var deleteOrder []fkChildRef
		deleteSeen := make(map[string]bool)
		var updateOrder []string
		pendingUpdates := make(map[string]*pendingChildRowUpdate)

		getPending := func(ref fkChildRef) (*pendingChildRowUpdate, bool, error) {
			if p, exists := pendingUpdates[ref.key]; exists {
				return p, true, nil
			}
			cvals, ok, err := e.getChildRowByRef(child, ref)
			if err != nil || !ok {
				return nil, ok, err
			}
			nv := make([]Value, len(cvals))
			copy(nv, cvals)
			p := &pendingChildRowUpdate{
				ref:      ref,
				oldVals:  cvals,
				newRowID: ref.rowid,
				newVals:  nv,
			}
			pendingUpdates[ref.key] = p
			updateOrder = append(updateOrder, ref.key)
			return p, true, nil
		}

		for _, fk := range child.ForeignKeys {
			if !strings.EqualFold(fk.RefTable, parent.Name) {
				continue
			}
			refColIndices, err := resolveParentFKCols(parent, fk)
			if err != nil {
				return err
			}
			depRefs, err := e.findReferencingChildRefs(child, fk, parent, refColIndices, deletedParentVals)
			if err != nil {
				return err
			}
			if len(depRefs) == 0 {
				continue
			}

			action := strings.ToUpper(strings.TrimSpace(fk.OnDelete))
			switch action {
			case "CASCADE":
				for _, cref := range depRefs {
					if !deleteSeen[cref.key] {
						deleteSeen[cref.key] = true
						deleteOrder = append(deleteOrder, cref)
					}
				}

			case "SET NULL":
				for _, cref := range depRefs {
					if deleteSeen[cref.key] {
						continue
					}
					pu, ok, err := getPending(cref)
					if err != nil {
						return err
					}
					if !ok {
						continue
					}
					for _, lci := range fk.LocalCols {
						if lci == child.RowIDColIdx || (child.WithoutRowID && child.Columns[lci].PrimaryKeyOrd > 0) {
							return fmt.Errorf("%w: NOT NULL constraint failed: %s.%s", ErrConstraint, child.Name, child.Columns[lci].Name)
						}
						pu.newVals[lci] = NullValue()
					}
				}

			case "SET DEFAULT":
				for _, cref := range depRefs {
					if deleteSeen[cref.key] {
						continue
					}
					pu, ok, err := getPending(cref)
					if err != nil {
						return err
					}
					if !ok {
						continue
					}
					for _, lci := range fk.LocalCols {
						dv, err := e.evalChildColumnDefault(ctx, child.Columns[lci], params)
						if err != nil {
							return err
						}
						if lci == child.RowIDColIdx {
							co := ApplyAffinity(dv, AffinityInteger)
							if co.Kind() != KindInt64 {
								return fmt.Errorf("%w: FOREIGN KEY constraint failed", ErrConstraint)
							}
							pu.newRowID = co.Int64()
							pu.newVals[lci] = IntValue(pu.newRowID)
						} else {
							pu.newVals[lci] = dv
						}
					}
				}

			default: // "RESTRICT", "NO ACTION", ""
				return fmt.Errorf("%w: FOREIGN KEY constraint failed", ErrConstraint)
			}
		}

		for _, cref := range deleteOrder {
			cvals, ok, err := e.getChildRowByRef(child, cref)
			if err != nil {
				return err
			}
			if !ok {
				continue
			}
			if child.WithoutRowID {
				if err := e.deleteWithoutRowIDSingleRowWithDepth(ctx, child, cref.pkVals, cvals, params, depth+1); err != nil {
					return err
				}
			} else {
				if err := e.deleteSingleRowWithDepth(ctx, child, cref.rowid, cvals, params, depth+1); err != nil {
					return err
				}
			}
		}

		for _, k := range updateOrder {
			if deleteSeen[k] {
				continue
			}
			pu := pendingUpdates[k]
			if child.HasGenerated {
				if err := e.computeAllGeneratedColumns(ctx, child, pu.newRowID, !child.WithoutRowID, pu.newVals); err != nil {
					return err
				}
			}
			if child.WithoutRowID {
				if err := e.updateWithoutRowIDSingleRowWithDepth(ctx, child, pu.ref.pkVals, pu.oldVals, pu.newVals, params, depth+1); err != nil {
					return err
				}
			} else {
				if err := e.updateSingleRowWithDepth(ctx, child, pu.ref.rowid, pu.oldVals, pu.newRowID, pu.newVals, params, depth+1); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// handleForeignKeysAfterParentUpdate enforces ON UPDATE actions AFTER the parent row has been updated in parent's B-Tree.
func (e *Engine) handleForeignKeysAfterParentUpdate(
	ctx context.Context,
	parent *tableSchema,
	oldParentVals []Value,
	newParentVals []Value,
	params []NamedParam,
	depth int,
) error {
	if !e.foreignKeysEnabled() {
		return nil
	}
	if depth > maxFKCascadeDepth {
		return fmt.Errorf("%w: FOREIGN KEY cascade depth limit (%d) exceeded", ErrConstraint, maxFKCascadeDepth)
	}

	for _, child := range sortedCatalogTables(e.catalog) {
		var updateOrder []string
		pendingUpdates := make(map[string]*pendingChildRowUpdate)

		getPending := func(ref fkChildRef) (*pendingChildRowUpdate, bool, error) {
			if p, exists := pendingUpdates[ref.key]; exists {
				return p, true, nil
			}
			cvals, ok, err := e.getChildRowByRef(child, ref)
			if err != nil || !ok {
				return nil, ok, err
			}
			nv := make([]Value, len(cvals))
			copy(nv, cvals)
			p := &pendingChildRowUpdate{
				ref:      ref,
				oldVals:  cvals,
				newRowID: ref.rowid,
				newVals:  nv,
			}
			pendingUpdates[ref.key] = p
			updateOrder = append(updateOrder, ref.key)
			return p, true, nil
		}

		for _, fk := range child.ForeignKeys {
			if !strings.EqualFold(fk.RefTable, parent.Name) {
				continue
			}
			refColIndices, err := resolveParentFKCols(parent, fk)
			if err != nil {
				return err
			}

			// Fire ON UPDATE only when at least one referenced key column actually changed value.
			keyChanged := false
			for _, rci := range refColIndices {
				ov, nv := oldParentVals[rci], newParentVals[rci]
				if ov.IsNull() != nv.IsNull() || (!ov.IsNull() && CompareValues(ov, nv) != 0) {
					keyChanged = true
					break
				}
			}
			if !keyChanged {
				continue
			}

			depRefs, err := e.findReferencingChildRefs(child, fk, parent, refColIndices, oldParentVals)
			if err != nil {
				return err
			}
			if len(depRefs) == 0 {
				continue
			}

			action := strings.ToUpper(strings.TrimSpace(fk.OnUpdate))
			switch action {
			case "CASCADE":
				for _, cref := range depRefs {
					pu, ok, err := getPending(cref)
					if err != nil {
						return err
					}
					if !ok {
						continue
					}
					for i, lci := range fk.LocalCols {
						updatedVal := newParentVals[refColIndices[i]]
						if lci == child.RowIDColIdx {
							co := ApplyAffinity(updatedVal, AffinityInteger)
							if co.Kind() != KindInt64 {
								return fmt.Errorf("%w: INTEGER PRIMARY KEY must be integer", ErrTypeMismatch)
							}
							pu.newRowID = co.Int64()
							pu.newVals[lci] = IntValue(pu.newRowID)
						} else {
							pu.newVals[lci] = ApplyAffinity(updatedVal, child.Columns[lci].Affinity)
						}
					}
				}

			case "SET NULL":
				for _, cref := range depRefs {
					pu, ok, err := getPending(cref)
					if err != nil {
						return err
					}
					if !ok {
						continue
					}
					for _, lci := range fk.LocalCols {
						if lci == child.RowIDColIdx || (child.WithoutRowID && child.Columns[lci].PrimaryKeyOrd > 0) {
							return fmt.Errorf("%w: NOT NULL constraint failed: %s.%s", ErrConstraint, child.Name, child.Columns[lci].Name)
						}
						pu.newVals[lci] = NullValue()
					}
				}

			case "SET DEFAULT":
				for _, cref := range depRefs {
					pu, ok, err := getPending(cref)
					if err != nil {
						return err
					}
					if !ok {
						continue
					}
					for _, lci := range fk.LocalCols {
						dv, err := e.evalChildColumnDefault(ctx, child.Columns[lci], params)
						if err != nil {
							return err
						}
						if lci == child.RowIDColIdx {
							co := ApplyAffinity(dv, AffinityInteger)
							if co.Kind() != KindInt64 {
								return fmt.Errorf("%w: FOREIGN KEY constraint failed", ErrConstraint)
							}
							pu.newRowID = co.Int64()
							pu.newVals[lci] = IntValue(pu.newRowID)
						} else {
							pu.newVals[lci] = dv
						}
					}
				}

			default: // "RESTRICT", "NO ACTION", ""
				return fmt.Errorf("%w: FOREIGN KEY constraint failed", ErrConstraint)
			}
		}

		for _, k := range updateOrder {
			pu := pendingUpdates[k]
			if child.HasGenerated {
				if err := e.computeAllGeneratedColumns(ctx, child, pu.newRowID, !child.WithoutRowID, pu.newVals); err != nil {
					return err
				}
			}
			if child.WithoutRowID {
				if err := e.updateWithoutRowIDSingleRowWithDepth(ctx, child, pu.ref.pkVals, pu.oldVals, pu.newVals, params, depth+1); err != nil {
					return err
				}
			} else {
				if err := e.updateSingleRowWithDepth(ctx, child, pu.ref.rowid, pu.oldVals, pu.newRowID, pu.newVals, params, depth+1); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// execForeignKeyCheck executes PRAGMA foreign_key_check / PRAGMA foreign_key_check(table_name),
// returning (table, rowid, parent, fkid) rows for any violated foreign key constraints.
func (e *Engine) execForeignKeyCheck(ctx context.Context, targetTable string) (*QueryResult, error) {
	cols := []string{"table", "rowid", "parent", "fkid"}
	var tables []*tableSchema
	if strings.TrimSpace(targetTable) != "" {
		ts := e.catalog.tables[strings.ToLower(strings.TrimSpace(targetTable))]
		if ts == nil {
			return nil, fmt.Errorf("%w: %s", ErrNoSuchTable, targetTable)
		}
		tables = []*tableSchema{ts}
	} else {
		tables = sortedCatalogTables(e.catalog)
	}

	var rows [][]Value
	for _, child := range tables {
		if len(child.ForeignKeys) == 0 {
			continue
		}
		checkChildVals := func(rowidVal Value, cvals []Value) error {
			for fkID, fk := range child.ForeignKeys {
				allNonNull := true
				fkVals := make([]Value, len(fk.LocalCols))
				for i, lci := range fk.LocalCols {
					fkVals[i] = cvals[lci]
					if fkVals[i].IsNull() {
						allNonNull = false
						break
					}
				}
				if !allNonNull {
					continue
				}
				parent := e.catalog.tables[strings.ToLower(fk.RefTable)]
				refColIndices, rerr := resolveParentFKCols(parent, fk)
				if rerr != nil {
					rows = append(rows, []Value{
						TextValue(child.Name),
						rowidVal,
						TextValue(fk.RefTable),
						IntValue(int64(fkID)),
					})
					continue
				}
				exists, perr := e.parentKeyExists(parent, refColIndices, fkVals)
				if perr != nil {
					return perr
				}
				if !exists {
					rows = append(rows, []Value{
						TextValue(child.Name),
						rowidVal,
						TextValue(fk.RefTable),
						IntValue(int64(fkID)),
					})
				}
			}
			return nil
		}

		var err error
		if child.WithoutRowID {
			err = e.pager.clusteredScan(child.RootPage, child, func(_ []Value, cvals []Value) (bool, error) {
				if err := ctx.Err(); err != nil {
					return false, err
				}
				if cerr := checkChildVals(NullValue(), cvals); cerr != nil {
					return false, cerr
				}
				return true, nil
			})
		} else {
			err = e.pager.tableScan(child.RootPage, func(rowid int64, payload []byte) (bool, error) {
				if err := ctx.Err(); err != nil {
					return false, err
				}
				cvals, derr := decodeTableRow(child, rowid, payload)
				if derr != nil {
					return false, derr
				}
				if cerr := checkChildVals(IntValue(rowid), cvals); cerr != nil {
					return false, cerr
				}
				return true, nil
			})
		}
		if err != nil {
			return nil, err
		}
	}

	return &QueryResult{
		Columns: cols,
		Rows:    rows,
	}, nil
}
