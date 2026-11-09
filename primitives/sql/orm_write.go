package rawsql

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"
)

// sqlDefaultSentinel represents an explicit SQL `DEFAULT` keyword in a Changeset or INSERT.
type sqlDefaultSentinel struct{}

// DefaultVal returns a marker instructing Changeset or INSERT to emit the SQL `DEFAULT` keyword
// for that column instead of binding a parameter value.
func DefaultVal() any {
	return sqlDefaultSentinel{}
}

type columnMutationKind int

const (
	mutationBindValue columnMutationKind = iota
	mutationSetNull
	mutationSetDefault
	mutationRawExpr
)

type columnMutation struct {
	column  string
	kind    columnMutationKind
	value   any
	rawExpr string
	rawArgs []any
}

// Changeset (aliased as Patch) captures explicit, unambiguous column write intent for model T:
//   - Omitted columns are never written.
//   - Set(col, 0), Set(col, false), Set(col, "") bind the exact Go zero value.
//   - SetNull(col) or Set(col, nil) or Set(col, Null[V]{Valid: false}) writes SQL NULL.
//   - SetDefault(col) or Set(col, DefaultVal()) emits `col = DEFAULT`.
//   - SetExpr(col, "col + ?", delta) emits a parameterized SQL expression.
type Changeset[T any] struct {
	mutations []columnMutation
	byCol     map[string]int
	err       error
}

// NewChangeset constructs an empty *Changeset[T].
func NewChangeset[T any]() *Changeset[T] {
	return &Changeset[T]{
		byCol: make(map[string]int),
	}
}

// NewPatch is a concise alias for NewChangeset[T].
func NewPatch[T any]() *Changeset[T] {
	return NewChangeset[T]()
}

func (cs *Changeset[T]) put(m columnMutation) *Changeset[T] {
	if cs.err != nil {
		return cs
	}
	col := strings.TrimSpace(m.column)
	if err := ValidateSimpleIdent(col); err != nil {
		cs.err = &Error{
			Kind:      KindConfig,
			Operation: "changeset_set",
			Message:   fmt.Sprintf("invalid column identifier %q", col),
			Sentinel:  ErrInvalidIdentifier,
			Cause:     err,
		}
		return cs
	}
	m.column = col
	if cs.byCol == nil {
		cs.byCol = make(map[string]int)
	}
	if idx, exists := cs.byCol[col]; exists {
		cs.mutations[idx] = m
	} else {
		cs.byCol[col] = len(cs.mutations)
		cs.mutations = append(cs.mutations, m)
	}
	return cs
}

// Set records an explicit column assignment.
//   - Passing `0`, `false`, or `""` binds that exact non-NULL zero value.
//   - Passing `nil` or an invalid `Null[V]` binds SQL `NULL`.
//   - Passing `DefaultVal()` emits `column = DEFAULT`.
func (cs *Changeset[T]) Set(column string, value any) *Changeset[T] {
	if value == nil {
		return cs.SetNull(column)
	}
	if _, isDef := value.(sqlDefaultSentinel); isDef {
		return cs.SetDefault(column)
	}
	return cs.put(columnMutation{
		column: column,
		kind:   mutationBindValue,
		value:  value,
	})
}

// SetNull explicitly sets `column = NULL`.
func (cs *Changeset[T]) SetNull(column string) *Changeset[T] {
	return cs.put(columnMutation{
		column: column,
		kind:   mutationSetNull,
		value:  nil,
	})
}

// SetDefault explicitly sets `column = DEFAULT`.
func (cs *Changeset[T]) SetDefault(column string) *Changeset[T] {
	return cs.put(columnMutation{
		column: column,
		kind:   mutationSetDefault,
	})
}

// SetExpr sets `column = <expr>` with bound args (e.g. `SetExpr("stock", "stock - ?", qty)`).
func (cs *Changeset[T]) SetExpr(column, expr string, args ...any) *Changeset[T] {
	trimmedExpr := strings.TrimSpace(expr)
	if trimmedExpr == "" {
		if cs.err == nil {
			cs.err = &Error{Kind: KindConfig, Operation: "changeset_set_expr", Message: "empty SQL expression"}
		}
		return cs
	}
	return cs.put(columnMutation{
		column:  column,
		kind:    mutationRawExpr,
		rawExpr: trimmedExpr,
		rawArgs: slices.Clone(args),
	})
}

// FromMap populates cs from an untrusted map (such as a decoded JSON or form request),
// enforcing mass-assignment rules:
//   - If allowedColumns are provided, EVERY key in input must be in allowedColumns,
//     otherwise FromMap fails closed with ErrMassAssignmentBlocked.
//   - If allowedColumns are not provided, FromMap consults model T's struct tags,
//     blocking primary keys, tenant keys, readonly columns, guarded columns, and
//     (when any field on T has `fillable`) any column not marked `fillable`.
func (cs *Changeset[T]) FromMap(input map[string]any, allowedColumns ...string) *Changeset[T] {
	if cs.err != nil || len(input) == 0 {
		return cs
	}
	meta, err := resolveModelMeta(reflect.TypeFor[T]())
	if err != nil {
		cs.err = err
		return cs
	}
	allowSet := toStringSet(allowedColumns)

	keys := make([]string, 0, len(input))
	for k := range input {
		keys = append(keys, k)
	}
	slices.Sort(keys)

	for _, k := range keys {
		colName := strings.TrimSpace(k)
		colMeta, knownCol := meta.colByName[colName]
		if !knownCol {
			if byField, ok := meta.colByField[colName]; ok {
				colMeta = byField
				colName = byField.Name
				knownCol = true
			}
		}

		if len(allowSet) > 0 {
			if !allowSet[k] && !allowSet[colName] {
				cs.err = &Error{
					Kind:      KindSafetyGuard,
					Operation: "changeset_from_map",
					Message:   fmt.Sprintf("column %q is not in allowed mass-assignment list %v", k, allowedColumns),
					Sentinel:  ErrMassAssignmentBlocked,
				}
				return cs
			}
		} else {
			if !knownCol {
				cs.err = &Error{
					Kind:      KindSafetyGuard,
					Operation: "changeset_from_map",
					Message:   fmt.Sprintf("unknown column %q on model %s blocked from mass assignment", k, meta.modelType.Name()),
					Sentinel:  ErrMassAssignmentBlocked,
				}
				return cs
			}
			if colMeta.IsPK || colMeta.Tenant || colMeta.ReadOnly || colMeta.Guarded ||
				colMeta.CreatedAt || colMeta.UpdatedAt || colMeta.SoftDelete || colMeta.Version ||
				(meta.hasExplicitFill && !colMeta.Fillable) {
				cs.err = &Error{
					Kind:      KindSafetyGuard,
					Operation: "changeset_from_map",
					Message:   fmt.Sprintf("column %q on model %s is guarded against mass assignment", colName, meta.modelType.Name()),
					Sentinel:  ErrMassAssignmentBlocked,
				}
				return cs
			}
		}
		cs.Set(colName, input[k])
	}
	return cs
}

// FromStructColumns extracts the values of the explicitly listed columns from model
// (including explicit `0`, `false`, `""`, and `Null[V]{Valid: false}` -> NULL),
// leaving all unlisted columns untouched.
func (cs *Changeset[T]) FromStructColumns(model T, columns ...string) *Changeset[T] {
	if cs.err != nil {
		return cs
	}
	meta, err := resolveModelMeta(reflect.TypeFor[T]())
	if err != nil {
		cs.err = err
		return cs
	}
	v := reflect.ValueOf(model)
	for v.Kind() == reflect.Pointer {
		v = v.Elem()
	}
	for _, rawCol := range columns {
		colName := strings.TrimSpace(rawCol)
		cm, ok := meta.colByName[colName]
		if !ok {
			cm, ok = meta.colByField[colName]
		}
		if !ok {
			cs.err = &Error{
				Kind:      KindMapping,
				Operation: "changeset_from_struct",
				Message:   fmt.Sprintf("column or field %q not found on model %s", colName, meta.modelType.Name()),
			}
			return cs
		}
		fv, ok := fieldByIndexReadOnly(v, cm.IndexPath)
		if !ok {
			cs.SetNull(cm.Name)
		} else {
			cs.Set(cm.Name, fv.Interface())
		}
	}
	return cs
}

// Err returns any validation or mass-assignment error recorded on cs.
func (cs *Changeset[T]) Err() error {
	if cs == nil {
		return nil
	}
	return cs.err
}

// Len returns the number of column mutations in cs.
func (cs *Changeset[T]) Len() int {
	if cs == nil {
		return 0
	}
	return len(cs.mutations)
}

// ============================================================================
// Create, CreateMany, ReplaceModel, PatchModel, UpdateColumns, UpdateWhere, Upsert, Delete
// ============================================================================

// Create inserts model into the database on mq.Executor(), firing BeforeSave/BeforeCreate
// and AfterCreate/AfterSave hooks on the same Executor, populating automatic timestamps
// and generated auto-increment primary keys, and enforcing tenant isolation.
func (mq *ModelQuery[T]) Create(ctx context.Context, model *T) error {
	if mq.initErr != nil {
		return mq.initErr
	}
	if model == nil {
		return &Error{Kind: KindConfig, Operation: "orm_create", Message: "model pointer must not be nil"}
	}

	v := reflect.ValueOf(model).Elem()
	if err := mq.enforceAndAssignModelTenant(ctx, v); err != nil {
		return err
	}

	if err := runBeforeCreateHooks(ctx, mq.exec, model, mq.observer, mq.withoutHooks); err != nil {
		return err
	}

	now := time.Now().UTC().Truncate(time.Microsecond)
	if !mq.withoutTimestamps {
		if mq.meta.createdAtCol != nil {
			fv := fieldByIndexAlloc(v, mq.meta.createdAtCol.IndexPath)
			if isEffectiveZero(fv) {
				setTimestampValue(fv, now)
			}
		}
		if mq.meta.updatedAtCol != nil {
			fv := fieldByIndexAlloc(v, mq.meta.updatedAtCol.IndexPath)
			if isEffectiveZero(fv) {
				setTimestampValue(fv, now)
			}
		}
	}
	if mq.meta.versionCol != nil {
		fv := fieldByIndexAlloc(v, mq.meta.versionCol.IndexPath)
		if isEffectiveZero(fv) {
			assignGeneratedIntPK(fv, 1)
		}
	}

	cols, vals, autoPKCol, err := mq.extractInsertColumnsAndValues(v)
	if err != nil {
		return err
	}

	ins := InsertInto(mq.meta.tableName).Columns(cols...).Values(vals...)
	d := mq.exec.Dialect()

	if autoPKCol != nil && d.Capabilities().SupportsInsertReturning {
		ins = ins.Returning(autoPKCol.Name)
		sqlStr, args, err := ins.Build(d)
		if err != nil {
			return err
		}
		rows, err := mq.exec.Query(ctx, sqlStr, args...)
		if err != nil {
			return err
		}
		if rows.Next() {
			pkField := fieldByIndexAlloc(v, autoPKCol.IndexPath)
			if scanErr := rows.Scan(pkField.Addr().Interface()); scanErr != nil {
				_ = rows.Close()
				return scanErr
			}
		}
		if err := rows.Close(); err != nil {
			return err
		}
	} else {
		res, err := ins.Exec(ctx, mq.exec)
		if err != nil {
			return err
		}
		if autoPKCol != nil && res != nil {
			if lastID, idErr := res.LastInsertId(); idErr == nil && lastID > 0 {
				pkField := fieldByIndexAlloc(v, autoPKCol.IndexPath)
				assignGeneratedIntPK(pkField, lastID)
			}
		}
	}

	clearStructPartialProjection(v, mq.meta)
	return runAfterCreateHooks(ctx, mq.exec, model, mq.observer, mq.withoutHooks)
}

// CreateMany inserts multiple models in bounded multi-row INSERT batches on mq.Executor(),
// firing lifecycle hooks, enforcing tenant scope, and returning total rows affected.
func (mq *ModelQuery[T]) CreateMany(ctx context.Context, models []T, batchSize ...int) (int64, error) {
	if mq.initErr != nil {
		return 0, mq.initErr
	}
	if len(models) == 0 {
		return 0, nil
	}
	bSize := mq.preloadBatchSize
	if len(batchSize) > 0 && batchSize[0] > 0 {
		bSize = batchSize[0]
	}

	now := time.Now().UTC().Truncate(time.Microsecond)
	for i := range models {
		v := reflect.ValueOf(&models[i]).Elem()
		if err := mq.enforceAndAssignModelTenant(ctx, v); err != nil {
			return 0, err
		}
		if err := runBeforeCreateHooks(ctx, mq.exec, &models[i], mq.observer, mq.withoutHooks); err != nil {
			return 0, err
		}
		if !mq.withoutTimestamps {
			if mq.meta.createdAtCol != nil {
				fv := fieldByIndexAlloc(v, mq.meta.createdAtCol.IndexPath)
				if isEffectiveZero(fv) {
					setTimestampValue(fv, now)
				}
			}
			if mq.meta.updatedAtCol != nil {
				fv := fieldByIndexAlloc(v, mq.meta.updatedAtCol.IndexPath)
				if isEffectiveZero(fv) {
					setTimestampValue(fv, now)
				}
			}
		}
		if mq.meta.versionCol != nil {
			fv := fieldByIndexAlloc(v, mq.meta.versionCol.IndexPath)
			if isEffectiveZero(fv) {
				assignGeneratedIntPK(fv, 1)
			}
		}
	}

	// Determine whether all rows share the same omitted auto-PK state
	firstV := reflect.ValueOf(&models[0]).Elem()
	cols, _, _, err := mq.extractInsertColumnsAndValues(firstV)
	if err != nil {
		return 0, err
	}
	colSet := toStringSet(cols)

	ins := InsertInto(mq.meta.tableName).Columns(cols...)
	for i := range models {
		v := reflect.ValueOf(&models[i]).Elem()
		rowVals := make([]any, 0, len(cols))
		for _, c := range mq.meta.columns {
			if !colSet[c.Name] {
				continue
			}
			fv, ok := fieldByIndexReadOnly(v, c.IndexPath)
			if !ok {
				rowVals = append(rowVals, nil)
			} else {
				rowVals = append(rowVals, fv.Interface())
			}
		}
		ins = ins.Values(rowVals...)
	}

	affected, err := ins.ExecBatch(ctx, mq.exec, bSize)
	if err != nil {
		return affected, err
	}

	for i := range models {
		if err := runAfterCreateHooks(ctx, mq.exec, &models[i], mq.observer, mq.withoutHooks); err != nil {
			return affected, err
		}
	}
	return affected, nil
}

func (mq *ModelQuery[T]) extractInsertColumnsAndValues(v reflect.Value) ([]string, []any, *columnMeta, error) {
	var cols []string
	var vals []any
	var omittedAutoPK *columnMeta

	for i := range mq.meta.columns {
		c := &mq.meta.columns[i]
		if c.ReadOnly || c.CountOfRel != "" {
			continue
		}
		fv, ok := fieldByIndexReadOnly(v, c.IndexPath)
		if c.IsPK && c.AutoIncrement && (!ok || isEffectiveZero(fv)) {
			omittedAutoPK = c
			continue
		}
		if c.DefaultOnZero && (!ok || isEffectiveZero(fv)) {
			continue
		}
		cols = append(cols, c.Name)
		if !ok {
			vals = append(vals, nil)
		} else {
			vals = append(vals, fv.Interface())
		}
	}
	return cols, vals, omittedAutoPK, nil
}

func (mq *ModelQuery[T]) enforceAndAssignModelTenant(ctx context.Context, v reflect.Value) error {
	if mq.meta.tenantCol == nil || mq.withoutTenantScope {
		return nil
	}
	tenantVal, hasTenant, err := mq.effectiveTenant(ctx)
	if err != nil {
		return err
	}
	fv := fieldByIndexAlloc(v, mq.meta.tenantCol.IndexPath)
	if !hasTenant {
		if mq.requireTenant && isEffectiveZero(fv) {
			return &Error{
				Kind:      KindSafetyGuard,
				Operation: "tenant_check",
				Message:   fmt.Sprintf("model %s requires a non-zero tenant %q", mq.meta.modelType.Name(), mq.meta.tenantCol.Name),
				Sentinel:  ErrMissingTenantScope,
			}
		}
		return nil
	}
	if isEffectiveZero(fv) {
		if fv.CanSet() {
			tVal := reflect.ValueOf(tenantVal)
			if tVal.Type().AssignableTo(fv.Type()) {
				fv.Set(tVal)
				return nil
			}
			if tVal.Type().ConvertibleTo(fv.Type()) {
				fv.Set(tVal.Convert(fv.Type()))
				return nil
			}
		}
		return nil
	}
	existingKey, _ := unwrapComparableKey(fv)
	scopeKey, _ := unwrapComparableKey(reflect.ValueOf(tenantVal))
	if fmt.Sprint(existingKey) != fmt.Sprint(scopeKey) {
		return &Error{
			Kind:      KindSafetyGuard,
			Operation: "tenant_check",
			Message:   fmt.Sprintf("model %s has tenant %v, which violates active tenant scope %v", mq.meta.modelType.Name(), existingKey, scopeKey),
			Sentinel:  ErrCrossTenantAccess,
		}
	}
	return nil
}

// ReplaceModel performs a full-row UPDATE of all writable scalar columns on model by primary key.
//
// Partial Projection Safety Guard:
//   - If model was hydrated by a partial `.Select(...)` query that omitted columns,
//     ReplaceModel refuses the write with ErrPartialModelWrite so omitted database columns
//     are never accidentally overwritten with Go zero values. Use PatchModel or UpdateColumns
//     for partial updates.
func (mq *ModelQuery[T]) ReplaceModel(ctx context.Context, model *T) error {
	if mq.initErr != nil {
		return mq.initErr
	}
	if model == nil {
		return &Error{Kind: KindConfig, Operation: "replace_model", Message: "model pointer must not be nil"}
	}
	v := reflect.ValueOf(model).Elem()
	if loadedCols, isPartial := isStructPartialProjection(v, mq.meta); isPartial {
		return &Error{
			Kind:      KindSafetyGuard,
			Operation: "replace_model",
			Message:   fmt.Sprintf("refusing ReplaceModel on partially projected %s (loaded columns: %v); use PatchModel or UpdateColumns", mq.meta.modelType.Name(), loadedCols),
			Sentinel:  ErrPartialModelWrite,
		}
	}

	var writableCols []string
	for _, c := range mq.meta.columns {
		if c.IsPK || c.ReadOnly || c.CreatedAt || c.Tenant || c.Version || c.CountOfRel != "" {
			continue
		}
		writableCols = append(writableCols, c.Name)
	}
	cs := NewChangeset[T]().FromStructColumns(*model, writableCols...)
	return mq.PatchModel(ctx, model, cs)
}

// UpdateColumns updates ONLY the explicitly listed columns from model by primary key
// (preserving explicit `0`, `false`, `""`, and `NULL` on those columns while leaving
// all unlisted columns untouched).
func (mq *ModelQuery[T]) UpdateColumns(ctx context.Context, model *T, columns ...string) error {
	if len(columns) == 0 {
		return &Error{Kind: KindConfig, Operation: "update_columns", Message: "at least one column name is required for UpdateColumns"}
	}
	if model == nil {
		return &Error{Kind: KindConfig, Operation: "update_columns", Message: "model pointer must not be nil"}
	}
	cs := NewChangeset[T]().FromStructColumns(*model, columns...)
	return mq.PatchModel(ctx, model, cs)
}

// PatchModel applies an explicit *Changeset[T] to model by its primary key on mq.Executor(),
// firing BeforeSave/BeforeUpdate and AfterUpdate/AfterSave hooks, enforcing tenant and
// optimistic-lock version predicates, and synchronizing patched values back onto model.
func (mq *ModelQuery[T]) PatchModel(ctx context.Context, model *T, patch *Changeset[T]) error {
	if mq.initErr != nil {
		return mq.initErr
	}
	if model == nil {
		return &Error{Kind: KindConfig, Operation: "patch_model", Message: "model pointer must not be nil"}
	}
	if patch == nil {
		return &Error{Kind: KindConfig, Operation: "patch_model", Message: "Changeset must not be nil"}
	}
	if patch.err != nil {
		return patch.err
	}
	if len(patch.mutations) == 0 {
		return &Error{Kind: KindConfig, Operation: "patch_model", Message: "Changeset has no column mutations"}
	}
	if len(mq.meta.pkColumns) == 0 {
		return &Error{Kind: KindMapping, Operation: "patch_model", Message: fmt.Sprintf("model %s has no primary key column", mq.meta.modelType.Name())}
	}

	v := reflect.ValueOf(model).Elem()
	if err := mq.enforceAndAssignModelTenant(ctx, v); err != nil {
		return err
	}

	// Apply patch values to in-memory struct before running BeforeUpdate hooks so hooks observe the new state
	if err := applyMutationsToStructValue(v, mq.meta, patch.mutations); err != nil {
		return err
	}

	if err := runBeforeUpdateHooks(ctx, mq.exec, model, mq.observer, mq.withoutHooks); err != nil {
		return err
	}

	now := time.Now().UTC().Truncate(time.Microsecond)
	if !mq.withoutTimestamps && mq.meta.updatedAtCol != nil {
		if _, alreadySet := patch.byCol[mq.meta.updatedAtCol.Name]; !alreadySet {
			fv := fieldByIndexAlloc(v, mq.meta.updatedAtCol.IndexPath)
			setTimestampValue(fv, now)
			patch = patch.Set(mq.meta.updatedAtCol.Name, fv.Interface())
		}
	}

	sqlStr, args, expectedNextVersion, hasVersionCheck, err := mq.buildModelPatchSQL(ctx, v, patch)
	if err != nil {
		return err
	}

	res, err := mq.exec.Exec(ctx, sqlStr, args...)
	if err != nil {
		return err
	}
	if hasVersionCheck && res != nil {
		affected, _ := res.RowsAffected()
		if affected == 0 {
			return &Error{
				Kind:      KindSerialization,
				Operation: "patch_model_optimistic_lock",
				Dialect:   mq.dialectName(),
				Message:   fmt.Sprintf("optimistic lock conflict updating %s (version mismatch or record deleted)", mq.meta.modelType.Name()),
				Sentinel:  ErrOptimisticLockFailed,
			}
		}
		verFV := fieldByIndexAlloc(v, mq.meta.versionCol.IndexPath)
		assignGeneratedIntPK(verFV, expectedNextVersion)
	}

	return runAfterUpdateHooks(ctx, mq.exec, model, mq.observer, mq.withoutHooks)
}

func (mq *ModelQuery[T]) buildModelPatchSQL(ctx context.Context, v reflect.Value, patch *Changeset[T]) (string, []any, int64, bool, error) {
	d := mq.exec.Dialect()
	qTable, err := d.QuoteIdent(mq.meta.tableName)
	if err != nil {
		return "", nil, 0, false, err
	}

	var setFragments []string
	var setArgs []any

	for _, m := range patch.mutations {
		qCol, err := d.QuoteIdent(m.column)
		if err != nil {
			return "", nil, 0, false, err
		}
		switch m.kind {
		case mutationBindValue:
			setFragments = append(setFragments, qCol+" = ?")
			setArgs = append(setArgs, m.value)
		case mutationSetNull:
			setFragments = append(setFragments, qCol+" = NULL")
		case mutationSetDefault:
			setFragments = append(setFragments, qCol+" = DEFAULT")
		case mutationRawExpr:
			setFragments = append(setFragments, qCol+" = "+m.rawExpr)
			setArgs = append(setArgs, m.rawArgs...)
		}
	}

	var currentVersion int64
	var nextVersion int64
	hasVersion := false
	if mq.meta.versionCol != nil {
		if _, explicitVer := patch.byCol[mq.meta.versionCol.Name]; !explicitVer {
			fv, ok := fieldByIndexReadOnly(v, mq.meta.versionCol.IndexPath)
			if ok && !isEffectiveZero(fv) {
				if kv, valid := unwrapComparableKey(fv); valid {
					if parsed, pErr := parseSQLSignedInt(kv, 64); pErr == nil {
						currentVersion = parsed
						nextVersion = currentVersion + 1
						hasVersion = true
						qVer, _ := d.QuoteIdent(mq.meta.versionCol.Name)
						setFragments = append(setFragments, qVer+" = ?")
						setArgs = append(setArgs, nextVersion)
					}
				}
			}
		}
	}

	var whereFragments []string
	var whereArgs []any

	for _, pk := range mq.meta.pkColumns {
		fv, ok := fieldByIndexReadOnly(v, pk.IndexPath)
		if !ok || isEffectiveZero(fv) {
			return "", nil, 0, false, &Error{
				Kind:      KindConfig,
				Operation: "patch_model",
				Message:   fmt.Sprintf("primary key %q on %s must be non-zero for update", pk.Name, mq.meta.modelType.Name()),
			}
		}
		qPK, err := d.QuoteIdent(pk.Name)
		if err != nil {
			return "", nil, 0, false, err
		}
		whereFragments = append(whereFragments, qPK+" = ?")
		whereArgs = append(whereArgs, fv.Interface())
	}

	if hasVersion {
		qVer, _ := d.QuoteIdent(mq.meta.versionCol.Name)
		whereFragments = append(whereFragments, qVer+" = ?")
		whereArgs = append(whereArgs, currentVersion)
	}

	tenantVal, hasTenant, err := mq.effectiveTenant(ctx)
	if err != nil {
		return "", nil, 0, false, err
	}
	if hasTenant && mq.meta.tenantCol != nil {
		qTen, _ := d.QuoteIdent(mq.meta.tenantCol.Name)
		whereFragments = append(whereFragments, qTen+" = ?")
		whereArgs = append(whereArgs, tenantVal)
	}

	if mq.meta.softDeleteCol != nil && !mq.withTrashed {
		qSD, _ := d.QuoteIdent(mq.meta.softDeleteCol.Name)
		whereFragments = append(whereFragments, qSD+" IS NULL")
	}

	rawSQL := "UPDATE " + qTable + " SET " + strings.Join(setFragments, ", ") + " WHERE " + strings.Join(whereFragments, " AND ")
	allArgs := append(setArgs, whereArgs...)
	rebound, _ := Rebind(d, rawSQL)
	return rebound, allArgs, nextVersion, hasVersion, nil
}

func applyMutationsToStructValue(v reflect.Value, meta *modelMeta, mutations []columnMutation) error {
	for _, m := range mutations {
		cm, ok := meta.colByName[m.column]
		if !ok {
			continue
		}
		fv := fieldByIndexAlloc(v, cm.IndexPath)
		if !fv.CanSet() {
			continue
		}
		switch m.kind {
		case mutationSetNull:
			fv.Set(reflect.Zero(fv.Type()))
		case mutationBindValue:
			if m.value == nil {
				fv.Set(reflect.Zero(fv.Type()))
				continue
			}
			mv := reflect.ValueOf(m.value)
			if mv.Type().AssignableTo(fv.Type()) {
				fv.Set(mv)
			} else if mv.Type().ConvertibleTo(fv.Type()) {
				fv.Set(mv.Convert(fv.Type()))
			} else {
				cell := fieldCellScanner{dest: fv, colName: cm.Name}
				_ = cell.Scan(m.value)
			}
		}
	}
	return nil
}

// UpdateWhere executes a set-based SQL UPDATE applying patch to all rows matching mq's
// WHERE predicates (plus active tenant and soft-delete scopes).
//
// Broad-Write Guard:
//   - If mq has no user WHERE predicates (`Where*` or `WhereHas`) and `AllowUnrestricted()`
//     was not called, UpdateWhere fails closed with ErrUnsafeUnrestrictedWrite before touching
//     the database.
func (mq *ModelQuery[T]) UpdateWhere(ctx context.Context, patch *Changeset[T]) (int64, error) {
	if mq.initErr != nil {
		return 0, mq.initErr
	}
	if patch == nil {
		return 0, &Error{Kind: KindConfig, Operation: "update_where", Message: "Changeset must not be nil"}
	}
	if patch.err != nil {
		return 0, patch.err
	}
	if len(patch.mutations) == 0 {
		return 0, &Error{Kind: KindConfig, Operation: "update_where", Message: "Changeset has no column mutations"}
	}
	if len(mq.wheres) == 0 && len(mq.whereHasList) == 0 && !mq.allowUnrestricted {
		return 0, &Error{
			Kind:      KindSafetyGuard,
			Operation: "update_where",
			Dialect:   mq.dialectName(),
			Message:   fmt.Sprintf("refusing unrestricted UpdateWhere on %s without WHERE predicates or AllowUnrestricted()", mq.meta.tableName),
			Sentinel:  ErrUnsafeUnrestrictedWrite,
		}
	}

	tenantVal, hasTenant, err := mq.effectiveTenant(ctx)
	if err != nil {
		return 0, err
	}

	now := time.Now().UTC().Truncate(time.Microsecond)
	mutations := slices.Clone(patch.mutations)
	if !mq.withoutTimestamps && mq.meta.updatedAtCol != nil {
		if _, exists := patch.byCol[mq.meta.updatedAtCol.Name]; !exists {
			mutations = append(mutations, columnMutation{
				column: mq.meta.updatedAtCol.Name,
				kind:   mutationBindValue,
				value:  now,
			})
		}
	}

	d := mq.exec.Dialect()
	qTable, err := d.QuoteIdent(mq.meta.tableName)
	if err != nil {
		return 0, err
	}

	var setFragments []string
	var setArgs []any
	for _, m := range mutations {
		qCol, err := d.QuoteIdent(m.column)
		if err != nil {
			return 0, err
		}
		switch m.kind {
		case mutationBindValue:
			setFragments = append(setFragments, qCol+" = ?")
			setArgs = append(setArgs, m.value)
		case mutationSetNull:
			setFragments = append(setFragments, qCol+" = NULL")
		case mutationSetDefault:
			setFragments = append(setFragments, qCol+" = DEFAULT")
		case mutationRawExpr:
			setFragments = append(setFragments, qCol+" = "+m.rawExpr)
			setArgs = append(setArgs, m.rawArgs...)
		}
	}

	// Build WHERE clause using the same envelope rules as SELECT
	whereSQL, whereArgs, err := mq.buildMutationWhereSQL(ctx, hasTenant, tenantVal)
	if err != nil {
		return 0, err
	}

	rawSQL := "UPDATE " + qTable + " SET " + strings.Join(setFragments, ", ")
	if whereSQL != "" {
		rawSQL += " WHERE " + whereSQL
	}
	allArgs := append(setArgs, whereArgs...)
	res, err := mq.exec.Exec(ctx, rawSQL, allArgs...)
	if err != nil {
		return 0, err
	}
	affected, _ := res.RowsAffected()
	return affected, nil
}

func (mq *ModelQuery[T]) buildMutationWhereSQL(ctx context.Context, hasTenant bool, tenantVal any) (string, []any, error) {
	var clauses []whereClause
	if hasTenant && mq.meta.tenantCol != nil {
		var g PredicateGroup
		g.WhereEq(mq.meta.tenantCol.Name, tenantVal)
		clauses = append(clauses, g.clauses...)
	}
	if mq.meta.softDeleteCol != nil {
		var g PredicateGroup
		if mq.onlyTrashed {
			g.WhereNotNull(mq.meta.softDeleteCol.Name)
		} else if !mq.withTrashed {
			g.WhereNull(mq.meta.softDeleteCol.Name)
		}
		clauses = append(clauses, g.clauses...)
	}
	if len(mq.wheres) > 0 {
		clauses = append(clauses, whereClause{
			connector: "AND",
			group:     cloneWhereClauses(mq.wheres),
		})
	}
	if len(mq.whereHasList) > 0 {
		var sel *SelectQuery = Select().From(mq.meta.tableName)
		if err := mq.appendWhereHasClauses(ctx, &sel, hasTenant, tenantVal); err != nil {
			return "", nil, err
		}
		clauses = append(clauses, sel.wheres...)
	}
	if len(clauses) == 0 {
		return "", nil, nil
	}
	var wBuf strings.Builder
	var wArgs []any
	paramIdx := 0
	qDialect := questionIdentDialect{base: mq.exec.Dialect()}
	if err := renderWhereList(qDialect, &wBuf, &wArgs, &paramIdx, clauses); err != nil {
		return "", nil, err
	}
	return wBuf.String(), wArgs, nil
}

// ============================================================================
// Conflict-Safe Upsert (Dialect-Honest across MySQL 8.4, MariaDB 12.3, Postgres)
// ============================================================================

// UpsertSpec defines conflict columns and update policy for Upsert.
type UpsertSpec struct {
	// ConflictColumns lists the unique/primary key column(s) defining a conflict.
	ConflictColumns []string

	// UpdateColumns lists the columns to update from the proposed row when a conflict occurs.
	// Required unless DoNothing is true.
	UpdateColumns []string

	// DoNothing preserves the existing row without updating any columns when a conflict occurs.
	DoNothing bool

	// BatchSize bounds the number of rows per multi-row UPSERT statement (default 500).
	BatchSize int
}

// Upsert performs a conflict-safe multi-row INSERT / ON CONFLICT / ON DUPLICATE KEY UPDATE
// on mq.Executor() across MySQL 8.4, MariaDB 12.3, and PostgreSQL.
func (mq *ModelQuery[T]) Upsert(ctx context.Context, models []T, spec UpsertSpec) (int64, error) {
	if mq.initErr != nil {
		return 0, mq.initErr
	}
	if len(models) == 0 {
		return 0, nil
	}
	if len(spec.ConflictColumns) == 0 {
		return 0, &Error{Kind: KindConfig, Operation: "orm_upsert", Message: "UpsertSpec.ConflictColumns must not be empty"}
	}
	for _, cc := range spec.ConflictColumns {
		if err := ValidateSimpleIdent(cc); err != nil {
			return 0, err
		}
	}
	if !spec.DoNothing && len(spec.UpdateColumns) == 0 {
		return 0, &Error{Kind: KindConfig, Operation: "orm_upsert", Message: "UpsertSpec.UpdateColumns is required when DoNothing is false"}
	}
	for _, uc := range spec.UpdateColumns {
		if err := ValidateSimpleIdent(uc); err != nil {
			return 0, err
		}
	}

	now := time.Now().UTC().Truncate(time.Microsecond)
	for i := range models {
		v := reflect.ValueOf(&models[i]).Elem()
		if err := mq.enforceAndAssignModelTenant(ctx, v); err != nil {
			return 0, err
		}
		if err := runBeforeCreateHooks(ctx, mq.exec, &models[i], mq.observer, mq.withoutHooks); err != nil {
			return 0, err
		}
		if !mq.withoutTimestamps {
			if mq.meta.createdAtCol != nil {
				fv := fieldByIndexAlloc(v, mq.meta.createdAtCol.IndexPath)
				if isEffectiveZero(fv) {
					setTimestampValue(fv, now)
				}
			}
			if mq.meta.updatedAtCol != nil {
				fv := fieldByIndexAlloc(v, mq.meta.updatedAtCol.IndexPath)
				if isEffectiveZero(fv) {
					setTimestampValue(fv, now)
				}
			}
		}
	}

	firstV := reflect.ValueOf(&models[0]).Elem()
	cols, _, _, err := mq.extractInsertColumnsAndValues(firstV)
	if err != nil {
		return 0, err
	}
	colSet := toStringSet(cols)

	bSize := spec.BatchSize
	if bSize <= 0 {
		bSize = mq.preloadBatchSize
	}

	var totalAffected int64
	for start := 0; start < len(models); start += bSize {
		end := min(start+bSize, len(models))
		chunk := models[start:end]
		sqlStr, args, err := mq.buildUpsertBatchSQL(cols, colSet, chunk, spec)
		if err != nil {
			return totalAffected, err
		}
		res, err := mq.exec.Exec(ctx, sqlStr, args...)
		if err != nil {
			return totalAffected, err
		}
		if res != nil {
			aff, _ := res.RowsAffected()
			totalAffected += aff
		}
	}

	for i := range models {
		if err := runAfterCreateHooks(ctx, mq.exec, &models[i], mq.observer, mq.withoutHooks); err != nil {
			return totalAffected, err
		}
	}
	return totalAffected, nil
}

func (mq *ModelQuery[T]) buildUpsertBatchSQL(cols []string, colSet map[string]bool, chunk []T, spec UpsertSpec) (string, []any, error) {
	d := mq.exec.Dialect()
	qTable, err := d.QuoteIdent(mq.meta.tableName)
	if err != nil {
		return "", nil, err
	}
	qCols := make([]string, len(cols))
	for i, c := range cols {
		qc, err := d.QuoteIdent(c)
		if err != nil {
			return "", nil, err
		}
		qCols[i] = qc
	}

	var b strings.Builder
	var args []any
	b.WriteString("INSERT INTO ")
	b.WriteString(qTable)
	b.WriteString(" (")
	b.WriteString(strings.Join(qCols, ", "))
	b.WriteString(") VALUES ")

	for rIdx := range chunk {
		if rIdx > 0 {
			b.WriteString(", ")
		}
		b.WriteByte('(')
		v := reflect.ValueOf(&chunk[rIdx]).Elem()
		colPos := 0
		for _, c := range mq.meta.columns {
			if !colSet[c.Name] {
				continue
			}
			if colPos > 0 {
				b.WriteString(", ")
			}
			b.WriteByte('?')
			colPos++
			fv, ok := fieldByIndexReadOnly(v, c.IndexPath)
			if !ok {
				args = append(args, nil)
			} else {
				args = append(args, fv.Interface())
			}
		}
		b.WriteByte(')')
	}

	updateCols := slices.Clone(spec.UpdateColumns)
	if !spec.DoNothing && !mq.withoutTimestamps && mq.meta.updatedAtCol != nil {
		if !slices.Contains(updateCols, mq.meta.updatedAtCol.Name) && colSet[mq.meta.updatedAtCol.Name] {
			updateCols = append(updateCols, mq.meta.updatedAtCol.Name)
		}
	}

	switch d.Name() {
	case "postgres":
		qConflicts := make([]string, len(spec.ConflictColumns))
		for i, cc := range spec.ConflictColumns {
			qcc, err := d.QuoteIdent(cc)
			if err != nil {
				return "", nil, err
			}
			qConflicts[i] = qcc
		}
		b.WriteString(" ON CONFLICT (")
		b.WriteString(strings.Join(qConflicts, ", "))
		b.WriteByte(')')
		if spec.DoNothing {
			b.WriteString(" DO NOTHING")
		} else {
			b.WriteString(" DO UPDATE SET ")
			for i, uc := range updateCols {
				if i > 0 {
					b.WriteString(", ")
				}
				quc, err := d.QuoteIdent(uc)
				if err != nil {
					return "", nil, err
				}
				b.WriteString(quc + " = EXCLUDED." + quc)
			}
		}

	case "mysql":
		// MySQL 8.4 LTS supports row alias `AS _rawgo_new` (avoiding deprecated VALUES(col) warnings)
		b.WriteString(" AS _rawgo_new ON DUPLICATE KEY UPDATE ")
		if spec.DoNothing {
			qcc, _ := d.QuoteIdent(spec.ConflictColumns[0])
			b.WriteString(qcc + " = " + qTable + "." + qcc)
		} else {
			for i, uc := range updateCols {
				if i > 0 {
					b.WriteString(", ")
				}
				quc, err := d.QuoteIdent(uc)
				if err != nil {
					return "", nil, err
				}
				b.WriteString(quc + " = _rawgo_new." + quc)
			}
		}

	default:
		// MariaDB 12.3 uses standard `ON DUPLICATE KEY UPDATE col = VALUES(col)`
		b.WriteString(" ON DUPLICATE KEY UPDATE ")
		if spec.DoNothing {
			qcc, _ := d.QuoteIdent(spec.ConflictColumns[0])
			b.WriteString(qcc + " = " + qTable + "." + qcc)
		} else {
			for i, uc := range updateCols {
				if i > 0 {
					b.WriteString(", ")
				}
				quc, err := d.QuoteIdent(uc)
				if err != nil {
					return "", nil, err
				}
				b.WriteString(quc + " = VALUES(" + quc + ")")
			}
		}
	}

	rebound, _ := Rebind(d, b.String())
	return rebound, args, nil
}

// ============================================================================
// Delete, Soft Delete, ForceDelete, and Restore Operations
// ============================================================================

// DeleteModel deletes model by its primary key on mq.Executor():
//   - If model T has a soft-delete column (e.g. `deleted_at`), sets `deleted_at = now`
//     via UPDATE and updates model in memory.
//   - Otherwise executes a hard `DELETE FROM table WHERE pk = ?`.
func (mq *ModelQuery[T]) DeleteModel(ctx context.Context, model *T) error {
	return mq.deleteModelInternal(ctx, model, false)
}

// ForceDeleteModel permanently deletes model from the database even if soft deletion is configured.
func (mq *ModelQuery[T]) ForceDeleteModel(ctx context.Context, model *T) error {
	return mq.deleteModelInternal(ctx, model, true)
}

func (mq *ModelQuery[T]) deleteModelInternal(ctx context.Context, model *T, forceHard bool) error {
	if mq.initErr != nil {
		return mq.initErr
	}
	if model == nil {
		return &Error{Kind: KindConfig, Operation: "delete_model", Message: "model pointer must not be nil"}
	}
	if len(mq.meta.pkColumns) == 0 {
		return &Error{Kind: KindMapping, Operation: "delete_model", Message: fmt.Sprintf("model %s has no primary key column", mq.meta.modelType.Name())}
	}
	v := reflect.ValueOf(model).Elem()
	if err := mq.enforceAndAssignModelTenant(ctx, v); err != nil {
		return err
	}
	if err := runBeforeDeleteHooks(ctx, mq.exec, model, mq.observer, mq.withoutHooks); err != nil {
		return err
	}

	tenantVal, hasTenant, err := mq.effectiveTenant(ctx)
	if err != nil {
		return err
	}

	if mq.meta.softDeleteCol != nil && !forceHard {
		now := time.Now().UTC().Truncate(time.Microsecond)
		sdFV := fieldByIndexAlloc(v, mq.meta.softDeleteCol.IndexPath)
		setTimestampValue(sdFV, now)

		upd := Update(mq.meta.tableName).Set(mq.meta.softDeleteCol.Name, now)
		if !mq.withoutTimestamps && mq.meta.updatedAtCol != nil {
			upFV := fieldByIndexAlloc(v, mq.meta.updatedAtCol.IndexPath)
			setTimestampValue(upFV, now)
			upd = upd.Set(mq.meta.updatedAtCol.Name, now)
		}
		for _, pk := range mq.meta.pkColumns {
			fv, ok := fieldByIndexReadOnly(v, pk.IndexPath)
			if !ok || isEffectiveZero(fv) {
				return &Error{Kind: KindConfig, Operation: "delete_model", Message: fmt.Sprintf("primary key %q must be non-zero", pk.Name)}
			}
			upd = upd.WhereEq(pk.Name, fv.Interface())
		}
		if hasTenant && mq.meta.tenantCol != nil {
			upd = upd.WhereEq(mq.meta.tenantCol.Name, tenantVal)
		}
		if _, err := upd.Exec(ctx, mq.exec); err != nil {
			return err
		}
		return runAfterDeleteHooks(ctx, mq.exec, model, mq.observer, mq.withoutHooks)
	}

	del := DeleteFrom(mq.meta.tableName)
	for _, pk := range mq.meta.pkColumns {
		fv, ok := fieldByIndexReadOnly(v, pk.IndexPath)
		if !ok || isEffectiveZero(fv) {
			return &Error{Kind: KindConfig, Operation: "delete_model", Message: fmt.Sprintf("primary key %q must be non-zero", pk.Name)}
		}
		del = del.WhereEq(pk.Name, fv.Interface())
	}
	if hasTenant && mq.meta.tenantCol != nil {
		del = del.WhereEq(mq.meta.tenantCol.Name, tenantVal)
	}
	if _, err := del.Exec(ctx, mq.exec); err != nil {
		return err
	}
	return runAfterDeleteHooks(ctx, mq.exec, model, mq.observer, mq.withoutHooks)
}

// RestoreModel clears `deleted_at = NULL` on a soft-deleted model by its primary key.
func (mq *ModelQuery[T]) RestoreModel(ctx context.Context, model *T) error {
	if mq.initErr != nil {
		return mq.initErr
	}
	if model == nil {
		return &Error{Kind: KindConfig, Operation: "restore_model", Message: "model pointer must not be nil"}
	}
	if mq.meta.softDeleteCol == nil {
		return &Error{Kind: KindUnsupported, Operation: "restore_model", Message: fmt.Sprintf("model %s does not have a soft-delete column", mq.meta.modelType.Name()), Sentinel: ErrUnsupportedFeature}
	}
	v := reflect.ValueOf(model).Elem()
	if err := mq.enforceAndAssignModelTenant(ctx, v); err != nil {
		return err
	}
	cs := NewChangeset[T]().SetNull(mq.meta.softDeleteCol.Name)
	if err := mq.WithTrashed().PatchModel(ctx, model, cs); err != nil {
		return err
	}
	sdFV := fieldByIndexAlloc(v, mq.meta.softDeleteCol.IndexPath)
	if sdFV.CanSet() {
		sdFV.Set(reflect.Zero(sdFV.Type()))
	}
	return nil
}

// DeleteWhere deletes rows matching mq's WHERE predicates (performing a soft-delete UPDATE
// when the model has a soft-delete column, or a hard DELETE otherwise).
// Guarded by ErrUnsafeUnrestrictedWrite unless mq has user WHERE predicates or AllowUnrestricted().
func (mq *ModelQuery[T]) DeleteWhere(ctx context.Context) (int64, error) {
	if mq.meta != nil && mq.meta.softDeleteCol != nil {
		now := time.Now().UTC().Truncate(time.Microsecond)
		cs := NewChangeset[T]().Set(mq.meta.softDeleteCol.Name, now)
		return mq.UpdateWhere(ctx, cs)
	}
	return mq.ForceDeleteWhere(ctx)
}

// ForceDeleteWhere executes a hard SQL `DELETE FROM table WHERE ...` for rows matching mq's predicates.
// Guarded by ErrUnsafeUnrestrictedWrite unless mq has user WHERE predicates or AllowUnrestricted().
func (mq *ModelQuery[T]) ForceDeleteWhere(ctx context.Context) (int64, error) {
	if mq.initErr != nil {
		return 0, mq.initErr
	}
	if len(mq.wheres) == 0 && len(mq.whereHasList) == 0 && !mq.allowUnrestricted {
		return 0, &Error{
			Kind:      KindSafetyGuard,
			Operation: "force_delete_where",
			Dialect:   mq.dialectName(),
			Message:   fmt.Sprintf("refusing unrestricted DELETE on %s without WHERE predicates or AllowUnrestricted()", mq.meta.tableName),
			Sentinel:  ErrUnsafeUnrestrictedWrite,
		}
	}
	tenantVal, hasTenant, err := mq.effectiveTenant(ctx)
	if err != nil {
		return 0, err
	}
	d := mq.exec.Dialect()
	qTable, err := d.QuoteIdent(mq.meta.tableName)
	if err != nil {
		return 0, err
	}
	whereSQL, whereArgs, err := mq.WithTrashed().buildMutationWhereSQL(ctx, hasTenant, tenantVal)
	if err != nil {
		return 0, err
	}
	rawSQL := "DELETE FROM " + qTable
	if whereSQL != "" {
		rawSQL += " WHERE " + whereSQL
	}
	res, err := mq.exec.Exec(ctx, rawSQL, whereArgs...)
	if err != nil {
		return 0, err
	}
	affected, _ := res.RowsAffected()
	return affected, nil
}

// RestoreWhere restores soft-deleted records matching mq's WHERE predicates by setting `deleted_at = NULL`.
func (mq *ModelQuery[T]) RestoreWhere(ctx context.Context) (int64, error) {
	if mq.initErr != nil {
		return 0, mq.initErr
	}
	if mq.meta.softDeleteCol == nil {
		return 0, &Error{Kind: KindUnsupported, Operation: "restore_where", Message: fmt.Sprintf("model %s does not have a soft-delete column", mq.meta.modelType.Name()), Sentinel: ErrUnsupportedFeature}
	}
	cs := NewChangeset[T]().SetNull(mq.meta.softDeleteCol.Name)
	return mq.WithTrashed().UpdateWhere(ctx, cs)
}
