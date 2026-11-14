package store

import (
	"context"
	"fmt"
	"reflect"
	"sort"
	"strings"
)

// ============================================================================
// Partial-Projection Model Write Guard Tracking
// ============================================================================

func partialModelKey(table, id string) string {
	return strings.TrimSpace(table) + "\x00" + strings.TrimSpace(id)
}

func (db *DB) markPartialModel(table, id string) {
	if db == nil {
		return
	}
	t := strings.TrimSpace(table)
	k := strings.TrimSpace(id)
	if t == "" || k == "" {
		return
	}
	db.eloquentMu.Lock()
	if db.partialModelIDs == nil {
		db.partialModelIDs = make(map[string]bool)
	}
	db.partialModelIDs[partialModelKey(t, k)] = true
	db.eloquentMu.Unlock()
}

func (db *DB) clearPartialModel(table, id string) {
	if db == nil {
		return
	}
	t := strings.TrimSpace(table)
	k := strings.TrimSpace(id)
	if t == "" || k == "" {
		return
	}
	db.eloquentMu.Lock()
	if db.partialModelIDs != nil {
		delete(db.partialModelIDs, partialModelKey(t, k))
	}
	db.eloquentMu.Unlock()
}

func (db *DB) isPartialModel(table, id string) bool {
	if db == nil {
		return false
	}
	t := strings.TrimSpace(table)
	k := strings.TrimSpace(id)
	if t == "" || k == "" {
		return false
	}
	db.eloquentMu.RLock()
	marked := db.partialModelIDs != nil && db.partialModelIDs[partialModelKey(t, k)]
	db.eloquentMu.RUnlock()
	return marked
}

// ============================================================================
// Typed Changeset[T] & Mass-Assignment Safe Patching
// ============================================================================

// Changeset builds a typed, column-validated partial update patch for model T.
// Explicit Set and SetNull calls allow trusted application code to mutate specific columns
// (including explicit SQL/store NULL writes), while FromMap enforces fillable/guarded
// mass-assignment rules and rejects unauthorized keys with ErrMassAssignmentBlocked.
type Changeset[T any] struct {
	meta              *modelMeta
	ops               map[string]any
	omitted           map[string]bool
	customFillable    map[string]bool
	hasCustomFillable bool
	customGuarded     map[string]bool
	err               error
}

// NewPatch constructs a new empty Changeset[T] for model T.
func NewPatch[T any]() *Changeset[T] {
	var zero T
	meta, err := inspectModelType(reflect.TypeOf(zero))
	return &Changeset[T]{
		meta:          meta,
		ops:           make(map[string]any),
		omitted:       make(map[string]bool),
		customGuarded: make(map[string]bool),
		err:           err,
	}
}

// NewChangeset is an alias for NewPatch[T].
func NewChangeset[T any]() *Changeset[T] {
	return NewPatch[T]()
}

// PatchFromMap constructs a Changeset[T] from an untrusted map, enforcing fillable/guarded rules.
func PatchFromMap[T any](raw map[string]any) (*Changeset[T], error) {
	cs := NewPatch[T]().FromMap(raw)
	if cs.err != nil {
		return nil, cs.err
	}
	return cs, nil
}

// Clone returns an independent copy of cs.
func (cs *Changeset[T]) Clone() *Changeset[T] {
	if cs == nil {
		return nil
	}
	cp := &Changeset[T]{
		meta:              cs.meta,
		ops:               make(map[string]any, len(cs.ops)),
		omitted:           make(map[string]bool, len(cs.omitted)),
		hasCustomFillable: cs.hasCustomFillable,
		customGuarded:     make(map[string]bool, len(cs.customGuarded)),
		err:               cs.err,
	}
	for k, v := range cs.ops {
		cp.ops[k] = cloneValue(v)
	}
	for k, v := range cs.omitted {
		cp.omitted[k] = v
	}
	if cs.customFillable != nil {
		cp.customFillable = make(map[string]bool, len(cs.customFillable))
		for k, v := range cs.customFillable {
			cp.customFillable[k] = v
		}
	}
	for k, v := range cs.customGuarded {
		cp.customGuarded[k] = v
	}
	return cp
}

func (cs *Changeset[T]) resolveColumn(name string) (string, *fieldMeta, bool) {
	clean := strings.TrimSpace(name)
	if clean == "" {
		return "", nil, false
	}
	if cs == nil || cs.meta == nil {
		return clean, nil, true
	}
	col := resolveMetaFieldColumn(cs.meta, clean)
	if col == "" {
		return "", nil, false
	}
	return col, cs.meta.ByColumn[col], true
}

// Fillable overrides the allowed mass-assignable columns for subsequent FromMap calls on cs.
func (cs *Changeset[T]) Fillable(columns ...string) *Changeset[T] {
	if cs == nil {
		return nil
	}
	if cs.customFillable == nil {
		cs.customFillable = make(map[string]bool, len(columns))
	}
	cs.hasCustomFillable = true
	for _, raw := range columns {
		if col, _, ok := cs.resolveColumn(raw); ok {
			cs.customFillable[col] = true
		}
	}
	return cs
}

// Guarded marks additional columns as guarded against FromMap mass assignment on cs.
func (cs *Changeset[T]) Guarded(columns ...string) *Changeset[T] {
	if cs == nil {
		return nil
	}
	for _, raw := range columns {
		if col, _, ok := cs.resolveColumn(raw); ok {
			cs.customGuarded[col] = true
		} else if clean := strings.TrimSpace(raw); clean != "" {
			cs.customGuarded[clean] = true
		}
	}
	return cs
}

// Set assigns value to column in the changeset. Passing nil or a typed nil pointer records an explicit NULL write.
func (cs *Changeset[T]) Set(column string, value any) *Changeset[T] {
	if cs == nil || cs.err != nil {
		return cs
	}
	col, _, ok := cs.resolveColumn(column)
	if !ok {
		tableName := "model"
		if cs.meta != nil {
			tableName = cs.meta.TableName
		}
		cs.err = fmt.Errorf("%w: unknown column %q on %s", ErrSchemaViolation, column, tableName)
		return cs
	}
	delete(cs.omitted, col)
	if isExplicitNullValue(value) {
		cs.ops[col] = nil
	} else {
		cs.ops[col] = value
	}
	return cs
}

// SetNull explicitly assigns NULL (nil) to column, distinguishing SQL NULL from an empty string "".
func (cs *Changeset[T]) SetNull(column string) *Changeset[T] {
	if cs == nil || cs.err != nil {
		return cs
	}
	col, _, ok := cs.resolveColumn(column)
	if !ok {
		tableName := "model"
		if cs.meta != nil {
			tableName = cs.meta.TableName
		}
		cs.err = fmt.Errorf("%w: unknown column %q on %s", ErrSchemaViolation, column, tableName)
		return cs
	}
	delete(cs.omitted, col)
	cs.ops[col] = nil
	return cs
}

// Omit removes columns from the changeset and ignores them in subsequent FromMap calls.
func (cs *Changeset[T]) Omit(columns ...string) *Changeset[T] {
	if cs == nil {
		return nil
	}
	for _, raw := range columns {
		clean := strings.TrimSpace(raw)
		if clean == "" {
			continue
		}
		cs.omitted[clean] = true
		delete(cs.ops, clean)
		if col, _, ok := cs.resolveColumn(clean); ok {
			cs.omitted[col] = true
			delete(cs.ops, col)
		}
	}
	return cs
}

func (cs *Changeset[T]) isSystemManagedColumn(col string, fm *fieldMeta) bool {
	if col == "id" || col == "created_at" || col == "updated_at" || col == "deleted_at" {
		return true
	}
	if fm == nil {
		return false
	}
	if fm.IsPrimary || fm.AutoNowAdd || fm.AutoNow || fm.SoftDelete || fm.VersionLock || fm.IsRLS {
		return true
	}
	return false
}

func (cs *Changeset[T]) checkMassAssignable(rawKey, col string, fm *fieldMeta) error {
	tableName := "model"
	if cs.meta != nil {
		tableName = cs.meta.TableName
	}
	if col == "" || (cs.meta != nil && fm == nil) {
		return fmt.Errorf("%w: unknown or unmapped field %q on %s", ErrMassAssignmentBlocked, rawKey, tableName)
	}
	if cs.customGuarded[col] || cs.customGuarded[rawKey] || cs.customGuarded["*"] {
		return fmt.Errorf("%w: field %q (%s) is guarded on %s", ErrMassAssignmentBlocked, rawKey, col, tableName)
	}
	if cs.hasCustomFillable {
		if !cs.customFillable[col] && !cs.customFillable["*"] {
			return fmt.Errorf("%w: field %q (%s) is not in custom fillable list on %s", ErrMassAssignmentBlocked, rawKey, col, tableName)
		}
		return nil
	}
	if cs.meta != nil {
		if cs.meta.GuardedSet[col] || cs.meta.GuardedSet["*"] {
			return fmt.Errorf("%w: field %q (%s) is guarded on %s", ErrMassAssignmentBlocked, rawKey, col, tableName)
		}
		if cs.isSystemManagedColumn(col, fm) && !cs.meta.FillableSet[col] {
			return fmt.Errorf("%w: system column %q (%s) cannot be mass-assigned on %s", ErrMassAssignmentBlocked, rawKey, col, tableName)
		}
		if cs.meta.HasFillable && !cs.meta.FillableSet[col] && !cs.meta.FillableSet["*"] {
			return fmt.Errorf("%w: field %q (%s) is not fillable on %s", ErrMassAssignmentBlocked, rawKey, col, tableName)
		}
	}
	return nil
}

// FromMap populates cs from an untrusted map (such as decoded JSON/form input),
// enforcing fillable and guarded mass-assignment rules. Any disallowed or unknown field
// taints cs with ErrMassAssignmentBlocked.
func (cs *Changeset[T]) FromMap(raw map[string]any) *Changeset[T] {
	if cs == nil || cs.err != nil || len(raw) == 0 {
		return cs
	}
	keys := make([]string, 0, len(raw))
	for k := range raw {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, rawKey := range keys {
		cleanKey := strings.TrimSpace(rawKey)
		if cs.omitted[rawKey] || cs.omitted[cleanKey] {
			continue
		}
		col, fm, ok := cs.resolveColumn(cleanKey)
		if ok && cs.omitted[col] {
			continue
		}
		if !ok {
			cs.err = cs.checkMassAssignable(rawKey, "", nil)
			return cs
		}
		if err := cs.checkMassAssignable(rawKey, col, fm); err != nil {
			cs.err = err
			return cs
		}
		val := raw[rawKey]
		if isExplicitNullValue(val) {
			cs.ops[col] = nil
		} else {
			cs.ops[col] = val
		}
	}
	return cs
}

// Err returns any validation or mass-assignment error accumulated on cs.
func (cs *Changeset[T]) Err() error {
	if cs == nil {
		return nil
	}
	return cs.err
}

// Len returns the number of column assignments queued in cs.
func (cs *Changeset[T]) Len() int {
	if cs == nil {
		return 0
	}
	return len(cs.ops)
}

// HasChanges reports whether cs contains at least one column assignment and has no error.
func (cs *Changeset[T]) HasChanges() bool {
	return cs != nil && cs.err == nil && len(cs.ops) > 0
}

// ToMap validates cs and returns a defensive copy of its column patch map.
func (cs *Changeset[T]) ToMap() (map[string]any, error) {
	if cs == nil {
		return nil, fmt.Errorf("%w: nil changeset", ErrSchemaViolation)
	}
	if cs.err != nil {
		return nil, cs.err
	}
	out := make(map[string]any, len(cs.ops))
	for k, v := range cs.ops {
		out[k] = cloneValue(v)
	}
	return out, nil
}

// Changes returns a snapshot of queued column assignments without clearing error state.
func (cs *Changeset[T]) Changes() map[string]any {
	if cs == nil {
		return nil
	}
	out := make(map[string]any, len(cs.ops))
	for k, v := range cs.ops {
		out[k] = cloneValue(v)
	}
	return out
}

// ApplyPatch applies a typed Changeset[T] to the record identified by id, preserving all
// unmentioned columns (safe for updating models loaded via partial .Select(...) projections).
func (mq *ModelQuery[T]) ApplyPatch(ctx context.Context, id string, patch *Changeset[T]) (T, error) {
	var zero T
	if patch == nil {
		return zero, fmt.Errorf("%w: nil changeset", ErrSchemaViolation)
	}
	patchMap, err := patch.ToMap()
	if err != nil {
		return zero, err
	}
	if len(patchMap) == 0 {
		return mq.Find(ctx, id)
	}
	return mq.Update(ctx, id, patchMap)
}

// ApplyPatchQuietly applies patch without firing model hooks or observers.
func (mq *ModelQuery[T]) ApplyPatchQuietly(ctx context.Context, id string, patch *Changeset[T]) (T, error) {
	return mq.WithoutEvents().ApplyPatch(ctx, id, patch)
}

// ============================================================================
// Post-Commit Model Observers (AfterCommitObserver[T])
// ============================================================================

// AfterCommitObserver receives model lifecycle notifications strictly AFTER the enclosing
// transaction has durably committed. Callbacks are never invoked when a transaction rolls back.
type AfterCommitObserver[T any] interface {
	AfterCreated(ctx context.Context, model *T)
	AfterUpdated(ctx context.Context, model *T, changes *DirtyChanges)
	AfterSaved(ctx context.Context, model *T)
	AfterDeleted(ctx context.Context, model *T)
	AfterRestored(ctx context.Context, model *T)
	AfterForceDeleted(ctx context.Context, model *T)
}

// BaseAfterCommitObserver provides no-op defaults for embedding in custom AfterCommitObserver[T] implementations.
type BaseAfterCommitObserver[T any] struct{}

func (BaseAfterCommitObserver[T]) AfterCreated(context.Context, *T)                     {}
func (BaseAfterCommitObserver[T]) AfterUpdated(context.Context, *T, *DirtyChanges)      {}
func (BaseAfterCommitObserver[T]) AfterSaved(context.Context, *T)                       {}
func (BaseAfterCommitObserver[T]) AfterDeleted(context.Context, *T)                     {}
func (BaseAfterCommitObserver[T]) AfterRestored(context.Context, *T)                    {}
func (BaseAfterCommitObserver[T]) AfterForceDeleted(context.Context, *T)                {}

type funcAfterCommitObserver[T any] struct {
	fn func(ctx context.Context, stage string, model *T, changes *DirtyChanges)
}

func (f funcAfterCommitObserver[T]) AfterCreated(ctx context.Context, m *T) {
	f.fn(ctx, "created", m, nil)
}
func (f funcAfterCommitObserver[T]) AfterUpdated(ctx context.Context, m *T, c *DirtyChanges) {
	f.fn(ctx, "updated", m, c)
}
func (f funcAfterCommitObserver[T]) AfterSaved(ctx context.Context, m *T) {
	f.fn(ctx, "saved", m, nil)
}
func (f funcAfterCommitObserver[T]) AfterDeleted(ctx context.Context, m *T) {
	f.fn(ctx, "deleted", m, nil)
}
func (f funcAfterCommitObserver[T]) AfterRestored(ctx context.Context, m *T) {
	f.fn(ctx, "restored", m, nil)
}
func (f funcAfterCommitObserver[T]) AfterForceDeleted(ctx context.Context, m *T) {
	f.fn(ctx, "force_deleted", m, nil)
}

// ObserveAfterCommit registers an AfterCommitObserver[T] on db that fires strictly after confirmed commit.
func ObserveAfterCommit[T any](db *DB, observer AfterCommitObserver[T]) {
	if db == nil || observer == nil {
		return
	}
	var zero T
	meta, err := inspectModelType(reflect.TypeOf(zero))
	if err != nil || meta == nil {
		return
	}
	db.eloquentMu.Lock()
	if db.afterCommitObservers == nil {
		db.afterCommitObservers = make(map[reflect.Type][]any)
	}
	db.afterCommitObservers[meta.StructType] = append(db.afterCommitObservers[meta.StructType], observer)
	db.eloquentMu.Unlock()
}

// ObserveAfterCommitFunc registers a function callback for post-commit lifecycle stages on model T.
func ObserveAfterCommitFunc[T any](db *DB, fn func(ctx context.Context, stage string, model *T, changes *DirtyChanges)) {
	if db == nil || fn == nil {
		return
	}
	ObserveAfterCommit[T](db, funcAfterCommitObserver[T]{fn: fn})
}

func (mq *ModelQuery[T]) getAfterCommitObservers() []AfterCommitObserver[T] {
	db := mq.effectiveDB()
	if db == nil || mq.meta == nil {
		return nil
	}
	db.eloquentMu.RLock()
	rawList := db.afterCommitObservers[mq.meta.StructType]
	if len(rawList) == 0 {
		db.eloquentMu.RUnlock()
		return nil
	}
	out := make([]AfterCommitObserver[T], 0, len(rawList))
	for _, raw := range rawList {
		if obs, ok := raw.(AfterCommitObserver[T]); ok {
			out = append(out, obs)
		}
	}
	db.eloquentMu.RUnlock()
	return out
}

func cloneDirtyChanges(dc *DirtyChanges) *DirtyChanges {
	if dc == nil {
		return nil
	}
	cp := &DirtyChanges{
		original: make(map[string]any, len(dc.original)),
		current:  make(map[string]any, len(dc.current)),
		changed:  make(map[string]DirtyField, len(dc.changed)),
	}
	for k, v := range dc.original {
		cp.original[k] = cloneValue(v)
	}
	for k, v := range dc.current {
		cp.current[k] = cloneValue(v)
	}
	for k, v := range dc.changed {
		cp.changed[k] = DirtyField{Old: cloneValue(v.Old), New: cloneValue(v.New)}
	}
	return cp
}

func (mq *ModelQuery[T]) scheduleAfterCommit(tx *Tx, stage string, model *T, changes *DirtyChanges) {
	if tx == nil || model == nil || mq.withoutEvents {
		return
	}
	observers := mq.getAfterCommitObservers()
	if len(observers) == 0 {
		return
	}
	modelSnapshot := *model
	changesSnapshot := cloneDirtyChanges(changes)
	tx.AfterCommit(func(commitCtx context.Context) {
		if commitCtx == nil {
			commitCtx = context.Background()
		}
		for _, obs := range observers {
			mCopy := modelSnapshot
			switch stage {
			case "created":
				obs.AfterCreated(commitCtx, &mCopy)
			case "updated":
				obs.AfterUpdated(commitCtx, &mCopy, changesSnapshot)
			case "saved":
				obs.AfterSaved(commitCtx, &mCopy)
			case "deleted":
				obs.AfterDeleted(commitCtx, &mCopy)
			case "restored":
				obs.AfterRestored(commitCtx, &mCopy)
			case "force_deleted":
				obs.AfterForceDeleted(commitCtx, &mCopy)
			}
		}
	})
}

// ============================================================================
// Structured Query Plan Inspection (Explain / InspectPlan)
// ============================================================================

// StorePreloadPlan describes an eager-load relationship step planned by ModelQuery[T].With(...).
type StorePreloadPlan struct {
	Relation            string `json:"relation"`
	Kind                string `json:"kind"`
	TargetTable         string `json:"target_table,omitempty"`
	PivotOrThroughTable string `json:"pivot_or_through_table,omitempty"`
	Constrained         bool   `json:"constrained,omitempty"`
	EstimatedQueries    int    `json:"estimated_queries"`
	Detail              string `json:"detail"`
}

// StoreQueryPlan reports the execution plan for a ModelQuery[T] or QueryBuilder,
// including index selection vs. full scan, blind-index usage, RLS tenant isolation,
// projection columns, eager-load preload steps, and estimated query count.
type StoreQueryPlan struct {
	Table             string             `json:"table"`
	Operation         string             `json:"operation"`
	Strategy          string             `json:"strategy"`
	IndexUsed         string             `json:"index_used,omitempty"`
	FullScan          bool               `json:"full_scan"`
	BlindIndexUsed    bool               `json:"blind_index_used"`
	BlindIndexColumns []string           `json:"blind_index_columns,omitempty"`
	RLSEnforced       bool               `json:"rls_enforced"`
	RLSTenantColumn   string             `json:"rls_tenant_column,omitempty"`
	RLSTenantID       string             `json:"rls_tenant_id,omitempty"`
	SelectedColumns   []string           `json:"selected_columns,omitempty"`
	PartialProjection bool               `json:"partial_projection"`
	SoftDeleteMode    string             `json:"soft_delete_mode,omitempty"`
	OrderBy           string             `json:"order_by,omitempty"`
	Limit             int                `json:"limit,omitempty"`
	Offset            int                `json:"offset,omitempty"`
	Preloads          []StorePreloadPlan `json:"preloads,omitempty"`
	WithCounts        []string           `json:"with_counts,omitempty"`
	EstimatedQueries  int                `json:"estimated_queries"`
	Details           []string           `json:"details,omitempty"`
}

func resolveAvailableIndexedColumns(tx *Tx, table string, meta *modelMeta) map[string]bool {
	indexed := make(map[string]bool)
	if tx != nil {
		if td, ok := tx.tables[table]; ok && td != nil {
			for col := range td.indexes {
				indexed[col] = true
			}
			for _, colDef := range td.Schema.Columns {
				if colDef.Index || colDef.Unique {
					indexed[colDef.Name] = true
				}
			}
		}
	}
	if meta != nil {
		for _, fm := range meta.Fields {
			if fm.Indexed || fm.Unique {
				indexed[fm.Column] = true
			}
			if fm.BlindIndexColumn != "" {
				indexed[fm.BlindIndexColumn] = true
			}
			if fm.GeohashColumn != "" {
				indexed[fm.GeohashColumn] = true
			}
		}
	}
	return indexed
}

func analyzeEqFilterStrategy(table string, eqFilters []eqFilter, hasOr bool, indexedCols map[string]bool) (strategy, indexUsed string, fullScan, blindUsed bool, blindCols []string, detail string) {
	seenBlind := make(map[string]bool)
	for _, f := range eqFilters {
		if f.blindCol != "" && !seenBlind[f.blindCol] {
			seenBlind[f.blindCol] = true
			blindCols = append(blindCols, f.blindCol)
		} else if strings.HasSuffix(f.column, "_bidx") && !seenBlind[f.column] {
			seenBlind[f.column] = true
			blindCols = append(blindCols, f.column)
		}
	}
	blindUsed = len(blindCols) > 0

	if hasOr {
		return "FULL_SCAN", "", true, blindUsed, blindCols, fmt.Sprintf("SCAN %s (disjunctive OR predicates require full table scan)", table)
	}
	for _, f := range eqFilters {
		if f.column == "id" && f.blindCol == "" {
			return "PRIMARY_KEY_LOOKUP", "PRIMARY(id)", false, blindUsed, blindCols, fmt.Sprintf("SEARCH %s USING PRIMARY KEY (id=?)", table)
		}
	}
	for _, f := range eqFilters {
		if f.blindCol != "" && indexedCols[f.blindCol] {
			return "BLIND_INDEX_SCAN", f.blindCol, false, true, blindCols, fmt.Sprintf("SEARCH %s USING BLIND INDEX %s (%s=?)", table, f.blindCol, f.blindCol)
		}
		if strings.HasSuffix(f.column, "_bidx") && indexedCols[f.column] {
			return "BLIND_INDEX_SCAN", f.column, false, true, blindCols, fmt.Sprintf("SEARCH %s USING BLIND INDEX %s (%s=?)", table, f.column, f.column)
		}
	}
	for _, f := range eqFilters {
		if indexedCols[f.column] {
			return "SECONDARY_INDEX_SCAN", f.column, false, blindUsed, blindCols, fmt.Sprintf("SEARCH %s USING INDEX idx_%s_%s (%s=?)", table, table, f.column, f.column)
		}
	}
	return "FULL_SCAN", "", true, blindUsed, blindCols, fmt.Sprintf("SCAN %s", table)
}

func planPreloadSteps(rootMeta *modelMeta, rootTable string, preloads []string, constraints map[string]func(*QueryBuilder)) ([]StorePreloadPlan, int) {
	if len(preloads) == 0 {
		return nil, 0
	}
	var steps []StorePreloadPlan
	totalExtra := 0
	seen := make(map[string]bool)

	for _, rawPath := range preloads {
		segments := strings.Split(strings.TrimSpace(rawPath), ".")
		curMeta := rootMeta
		curTable := rootTable
		var prefix string
		for _, seg := range segments {
			seg = strings.TrimSpace(seg)
			if seg == "" {
				continue
			}
			if prefix == "" {
				prefix = seg
			} else {
				prefix = prefix + "." + seg
			}
			if seen[prefix] {
				if curMeta != nil {
					if rel := lookupRelationField(curMeta, seg); rel != nil {
						nextMeta, _, _, _, _ := resolveRelationTargetMeta(rel)
						if nextMeta != nil {
							curMeta = nextMeta
							curTable = nextMeta.TableName
						}
					}
				}
				continue
			}
			seen[prefix] = true

			step := StorePreloadPlan{
				Relation:         prefix,
				Kind:             "relation",
				EstimatedQueries: 1,
				Constrained:      constraints != nil && constraints[prefix] != nil,
			}
			if curMeta != nil {
				if rel := lookupRelationField(curMeta, seg); rel != nil {
					step.Kind = string(rel.RelKind)
					targetMeta, _, _, _, _ := resolveRelationTargetMeta(rel)
					targetTable := rel.RelTargetTable
					if targetTable == "" && targetMeta != nil {
						targetTable = targetMeta.TableName
					}
					step.TargetTable = targetTable
					switch rel.RelKind {
					case relBelongsToMany, relMorphToMany, relMorphedByMany:
						pivot := rel.PivotTable
						if pivot == "" && curTable != "" && targetTable != "" {
							pivot, _, _ = resolvePivotNames(curTable, targetTable, rel)
						}
						step.PivotOrThroughTable = pivot
						step.EstimatedQueries = 2
						step.Detail = fmt.Sprintf("EAGER LOAD %s (%s via pivot %s -> %s)", prefix, step.Kind, pivot, targetTable)
					case relHasManyThrough, relHasOneThrough:
						step.PivotOrThroughTable = rel.ThroughTable
						step.EstimatedQueries = 2
						step.Detail = fmt.Sprintf("EAGER LOAD %s (%s through %s -> %s)", prefix, step.Kind, rel.ThroughTable, targetTable)
					case relMorphTo:
						step.EstimatedQueries = 1
						step.Detail = fmt.Sprintf("EAGER LOAD %s (polymorphic %s)", prefix, step.Kind)
					default:
						step.EstimatedQueries = 1
						step.Detail = fmt.Sprintf("EAGER LOAD %s (%s -> %s)", prefix, step.Kind, targetTable)
					}
					if targetMeta != nil {
						curMeta = targetMeta
						curTable = targetTable
					}
				}
			}
			if step.Detail == "" {
				step.Detail = fmt.Sprintf("EAGER LOAD %s", prefix)
			}
			totalExtra += step.EstimatedQueries
			steps = append(steps, step)
		}
	}
	return steps, totalExtra
}

// InspectPlan analyzes mq without mutating it and returns a StoreQueryPlan describing index selection,
// blind-index usage, RLS tenant filtering, projections, eager-load preload steps, and estimated query count.
func (mq *ModelQuery[T]) InspectPlan(ctx ...context.Context) StoreQueryPlan {
	if mq == nil {
		return StoreQueryPlan{Operation: "SELECT"}
	}
	var evalCtx context.Context
	if len(ctx) > 0 && ctx[0] != nil {
		evalCtx = ctx[0]
	} else {
		evalCtx = context.Background()
	}

	eff := mq.withRegisteredGlobalScopes()
	plan := StoreQueryPlan{
		Table:             eff.table,
		Operation:         "SELECT",
		PartialProjection: eff.isPartialProjection(),
		Limit:             eff.limit,
		Offset:            eff.offset,
	}
	if len(eff.selectCols) > 0 {
		plan.SelectedColumns = append([]string(nil), eff.selectCols...)
	}
	if eff.orderCol != "" {
		dir := "ASC"
		if eff.orderDesc {
			dir = "DESC"
		}
		plan.OrderBy = eff.orderCol + " " + dir
	}

	if eff.meta != nil && eff.meta.SoftDeleteField != nil {
		switch {
		case eff.onlyTrashed:
			plan.SoftDeleteMode = "only_trashed"
		case eff.withTrashed:
			plan.SoftDeleteMode = "with_trashed"
		default:
			plan.SoftDeleteMode = "active_only"
		}
	} else {
		plan.SoftDeleteMode = "none"
	}

	effectiveFilters := append([]eqFilter(nil), eff.eqFilters...)
	if eff.meta != nil && eff.meta.RLSField != nil {
		rlsCol := eff.meta.RLSField.Column
		plan.RLSTenantColumn = rlsCol
		tenantID, _, enforced, rlsErr := eff.resolveRLSTenant(evalCtx)
		if rlsErr == nil {
			activeFilterTenant := ""
			if enforced {
				activeFilterTenant = tenantID
			} else if strings.TrimSpace(eff.tenantID) != "" {
				activeFilterTenant = strings.TrimSpace(eff.tenantID)
			}
			plan.RLSEnforced = enforced || activeFilterTenant != ""
			plan.RLSTenantID = activeFilterTenant
			if activeFilterTenant != "" {
				alreadyFiltered := false
				for _, f := range effectiveFilters {
					if f.column == rlsCol {
						alreadyFiltered = true
						break
					}
				}
				if !alreadyFiltered {
					effectiveFilters = append(effectiveFilters, eqFilter{column: rlsCol, value: activeFilterTenant})
				}
			}
		} else {
			plan.RLSEnforced = true
		}
	}

	var indexedCols map[string]bool
	if eff.tx != nil {
		indexedCols = resolveAvailableIndexedColumns(eff.tx, eff.table, eff.meta)
	} else if activeTx := TxFromContext(evalCtx); activeTx != nil && activeTx.db == eff.db {
		indexedCols = resolveAvailableIndexedColumns(activeTx, eff.table, eff.meta)
	} else if eff.db != nil {
		_ = eff.db.WithReadTx(evalCtx, func(tx *Tx) error {
			indexedCols = resolveAvailableIndexedColumns(tx, eff.table, eff.meta)
			return nil
		})
	}
	if indexedCols == nil {
		indexedCols = resolveAvailableIndexedColumns(nil, eff.table, eff.meta)
	}

	hasOr := len(eff.orPredicates) > 0 || len(eff.orTxPredicates) > 0
	strategy, indexUsed, fullScan, blindUsed, blindCols, primaryDetail := analyzeEqFilterStrategy(
		eff.table,
		effectiveFilters,
		hasOr,
		indexedCols,
	)
	plan.Strategy = strategy
	plan.IndexUsed = indexUsed
	plan.FullScan = fullScan
	plan.BlindIndexUsed = blindUsed
	plan.BlindIndexColumns = blindCols
	plan.Details = append(plan.Details, primaryDetail)

	if plan.RLSEnforced {
		if plan.RLSTenantID != "" {
			plan.Details = append(plan.Details, fmt.Sprintf("RLS FILTER %s=%q", plan.RLSTenantColumn, plan.RLSTenantID))
		} else {
			plan.Details = append(plan.Details, fmt.Sprintf("RLS ENFORCED ON %s (requires tenant context)", plan.RLSTenantColumn))
		}
	}
	if plan.PartialProjection {
		plan.Details = append(plan.Details, fmt.Sprintf("PROJECTION (%s)", strings.Join(plan.SelectedColumns, ", ")))
	}

	preloadSteps, preloadQueries := planPreloadSteps(eff.meta, eff.table, eff.preloads, eff.preloadConstraints)
	plan.Preloads = preloadSteps
	for _, step := range preloadSteps {
		plan.Details = append(plan.Details, step.Detail)
	}
	if len(eff.withCounts) > 0 {
		plan.WithCounts = append([]string(nil), eff.withCounts...)
		preloadQueries += len(eff.withCounts)
		plan.Details = append(plan.Details, fmt.Sprintf("WITH COUNT (%s)", strings.Join(eff.withCounts, ", ")))
	}
	plan.EstimatedQueries = 1 + preloadQueries
	return plan
}

// Explain is an alias for InspectPlan on ModelQuery[T].
func (mq *ModelQuery[T]) Explain(ctx ...context.Context) StoreQueryPlan {
	return mq.InspectPlan(ctx...)
}

// InspectPlan analyzes a low-level QueryBuilder without mutating it and returns its StoreQueryPlan.
func (qb *QueryBuilder) InspectPlan() StoreQueryPlan {
	if qb == nil {
		return StoreQueryPlan{Operation: "SELECT"}
	}
	indexedCols := resolveAvailableIndexedColumns(qb.tx, qb.table, lookupTableMeta(qb.table))
	strategy, indexUsed, fullScan, blindUsed, blindCols, detail := analyzeEqFilterStrategy(
		qb.table,
		qb.eqFilters,
		false,
		indexedCols,
	)
	var orderStr string
	if qb.orderCol != "" {
		dir := "ASC"
		if qb.orderDesc {
			dir = "DESC"
		}
		orderStr = qb.orderCol + " " + dir
	}
	return StoreQueryPlan{
		Table:             qb.table,
		Operation:         "SELECT",
		Strategy:          strategy,
		IndexUsed:         indexUsed,
		FullScan:          fullScan,
		BlindIndexUsed:    blindUsed,
		BlindIndexColumns: blindCols,
		SelectedColumns:   append([]string(nil), qb.selectCols...),
		PartialProjection: len(qb.selectCols) > 0 && !(len(qb.selectCols) == 1 && qb.selectCols[0] == "*"),
		OrderBy:           orderStr,
		Limit:             qb.limit,
		Offset:            qb.offset,
		EstimatedQueries:  1,
		Details:           []string{detail},
	}
}

// Explain is an alias for InspectPlan on QueryBuilder.
func (qb *QueryBuilder) Explain() StoreQueryPlan {
	return qb.InspectPlan()
}

// execExplain implements EXPLAIN [QUERY PLAN] SELECT ... in the store SQL engine.
func (c *rawgoSQLConn) execExplain(ctx context.Context, p *sqlParser) (SQLQueryResult, error) {
	p.next() // consume EXPLAIN
	if p.matchKeyword("QUERY") {
		_ = p.matchKeyword("PLAN")
	}

	var table string
	var eqCols []string
	hasOr := false

	for p.peek().typ != sqlTokEOF {
		tok := p.next()
		upper := strings.ToUpper(tok.val)
		if upper == "FROM" && p.peek().typ != sqlTokEOF {
			table = p.next().val
			continue
		}
		if upper == "WHERE" {
			for p.peek().typ != sqlTokEOF {
				wTok := p.next()
				wUpper := strings.ToUpper(wTok.val)
				if wUpper == "ORDER" || wUpper == "LIMIT" || wUpper == "OFFSET" || wUpper == "GROUP" {
					break
				}
				if wUpper == "OR" {
					hasOr = true
					continue
				}
				if wTok.typ == sqlTokIdent && p.peek().val == "=" {
					p.next() // consume '='
					if p.peek().typ != sqlTokEOF {
						p.next() // consume rhs value/param
					}
					eqCols = append(eqCols, bareColumnName(wTok.val))
				}
			}
		}
	}

	var filters []eqFilter
	for _, col := range eqCols {
		filters = append(filters, eqFilter{column: col, value: "?"})
	}

	var detail string
	_ = c.withReadScope(ctx, func(tx *Tx) error {
		indexedCols := resolveAvailableIndexedColumns(tx, table, lookupTableMeta(table))
		_, _, _, _, _, d := analyzeEqFilterStrategy(table, filters, hasOr, indexedCols)
		detail = d
		return nil
	})
	if detail == "" {
		detail = fmt.Sprintf("SCAN %s", table)
	}
	return SQLQueryResult{
		Columns:    []string{"id", "parent", "notused", "detail"},
		Rows:       [][]any{{int64(2), int64(0), int64(0), detail}},
		CommandTag: "EXPLAIN",
	}, nil
}
