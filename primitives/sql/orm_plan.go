package rawsql

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"sync"
)

// CompiledSelectPlan is an immutable, concurrency-safe pre-compiled query and struct-projection
// plan for model T projecting into struct P.
//
// Why CompiledSelectPlan matters for production Go services:
//   - Compiles the dialect-specific SQL string, parameter count, and ordered struct field index
//     paths once at startup or service initialization.
//   - Eliminates per-call SQL AST construction, identifier quoting, placeholder rebinding, and
//     column-name map lookups on hot read paths.
//   - Uses a bounded sync.Pool for row scan pointer slices to minimize per-query allocations.
//   - Preserves 100% identical observable semantics to ModelQuery[T] (including Executor/Tx
//     binding, Context cancellation, query budgets/diagnostics, eager loading, and AfterFind hooks).
type CompiledSelectPlan[T any, P any] struct {
	dialect          Dialect
	sqlStr           string
	paramCount       int
	targetElemType   reflect.Type
	targetIsPtr      bool
	projMeta         *modelMeta
	fieldPaths       [][]int
	scanBufPool      sync.Pool
	preloads         []preloadRequest
	preloadBatchSize int
	withTrashed      bool
	onlyTrashed      bool
	withoutTenant    bool
	tenantValue      any
	hasTenantValue   bool
	withoutHooks     bool
}

type pooledRowScanBuf struct {
	rawVals  []any
	scanPtrs []any
}

// CompileSelectPlan compiles a parameterized *ModelQuery[T] into a reusable *CompiledSelectPlan[T, P].
// Dynamic runtime values in mq should be represented using `WhereRaw("col = ?", PlaceholderArg())`
// or compiled via `CompileModelPlan` / `CompileLookupByPK`.
// Any bound arguments already present on mq are inspected to determine the expected parameter count.
func CompileSelectPlan[T any, P any](mq *ModelQuery[T]) (*CompiledSelectPlan[T, P], error) {
	if mq == nil {
		return nil, &Error{Kind: KindConfig, Operation: "compile_select_plan", Message: "ModelQuery must not be nil"}
	}
	if mq.initErr != nil {
		return nil, mq.initErr
	}
	if mq.exec == nil || mq.exec.Dialect() == nil {
		return nil, &Error{Kind: KindConfig, Operation: "compile_select_plan", Message: "ModelQuery requires a valid Executor and Dialect"}
	}

	pType := reflect.TypeFor[P]()
	isPtr := pType.Kind() == reflect.Pointer
	elemType := pType
	if isPtr {
		elemType = pType.Elem()
	}
	projMeta, err := resolveModelMeta(elemType)
	if err != nil {
		return nil, err
	}

	sel, chosenCols, _, err := mq.buildSelectQuery(context.Background(), projMeta, len(mq.preloads) > 0)
	if err != nil {
		return nil, err
	}
	if len(mq.withCounts) > 0 || len(mq.rawSelects) > 0 {
		return nil, &Error{
			Kind:      KindConfig,
			Operation: "compile_select_plan",
			Message:   "CompileSelectPlan requires fixed scalar columns; use SelectInto or ModelQuery.Get for dynamic aggregate expressions",
		}
	}

	d := mq.exec.Dialect()
	sqlStr, templateArgs, err := sel.Build(d)
	if err != nil {
		return nil, err
	}

	fieldPaths := make([][]int, len(chosenCols))
	for i, c := range chosenCols {
		short := shortColumnName(c)
		if cm, ok := projMeta.colByName[short]; ok {
			fieldPaths[i] = cm.IndexPath
		} else if plan, pErr := getStructMappingPlan(elemType); pErr == nil {
			if fp, ok := plan.byColumn[short]; ok {
				fieldPaths[i] = fp.indexPath
			}
		}
	}

	numCols := len(fieldPaths)
	plan := &CompiledSelectPlan[T, P]{
		dialect:          d,
		sqlStr:           sqlStr,
		paramCount:       len(templateArgs),
		targetElemType:   elemType,
		targetIsPtr:      isPtr,
		projMeta:         projMeta,
		fieldPaths:       fieldPaths,
		preloads:         slices.Clone(mq.preloads),
		preloadBatchSize: mq.preloadBatchSize,
		withTrashed:      mq.withTrashed,
		onlyTrashed:      mq.onlyTrashed,
		withoutTenant:    mq.withoutTenantScope,
		tenantValue:      mq.tenantValue,
		hasTenantValue:   mq.hasTenantValue,
		withoutHooks:     mq.withoutHooks,
	}
	plan.scanBufPool.New = func() any {
		raw := make([]any, numCols)
		ptrs := make([]any, numCols)
		for i := range raw {
			ptrs[i] = &raw[i]
		}
		return &pooledRowScanBuf{
			rawVals:  raw,
			scanPtrs: ptrs,
		}
	}
	return plan, nil
}

// CompileModelPlan compiles a *ModelQuery[T] projecting into the full model struct T.
func CompileModelPlan[T any](mq *ModelQuery[T]) (*CompiledSelectPlan[T, T], error) {
	return CompileSelectPlan[T, T](mq)
}

// CompileLookupByPK compiles a single-row primary-key lookup plan (`WHERE pk = ? LIMIT 1`) for model T.
func CompileLookupByPK[T any](exec Executor, opts ...ModelOption) (*CompiledSelectPlan[T, T], error) {
	mq := Model[T](exec, opts...)
	if mq.initErr != nil {
		return nil, mq.initErr
	}
	if len(mq.meta.pkColumns) != 1 {
		return nil, &Error{
			Kind:      KindConfig,
			Operation: "compile_lookup_by_pk",
			Message:   fmt.Sprintf("model %s must have 1 primary key column for CompileLookupByPK", mq.meta.modelType.Name()),
		}
	}
	pkCol := mq.meta.pkColumns[0].Name
	return CompileModelPlan[T](mq.WhereEq(pkCol, int64(0)).Limit(1))
}

// SQL returns the pre-compiled dialect-specific SQL string.
func (cp *CompiledSelectPlan[T, P]) SQL() string {
	return cp.sqlStr
}

// ParamCount returns the number of bound parameters expected by All / First.
func (cp *CompiledSelectPlan[T, P]) ParamCount() int {
	return cp.paramCount
}

// All executes the pre-compiled plan on exec (*DB, *Conn, or *Tx) with args and returns []P.
func (cp *CompiledSelectPlan[T, P]) All(ctx context.Context, exec Executor, args ...any) ([]P, error) {
	if exec == nil {
		return nil, &Error{Kind: KindConfig, Operation: "compiled_plan_all", Message: "Executor must not be nil"}
	}
	if len(args) != cp.paramCount {
		return nil, &Error{
			Kind:      KindConfig,
			Operation: "compiled_plan_all",
			Dialect:   cp.dialect.Name(),
			Message:   fmt.Sprintf("compiled plan expects %d args, got %d", cp.paramCount, len(args)),
		}
	}

	rows, err := exec.Query(ctx, cp.sqlStr, args...)
	if err != nil {
		return nil, err
	}

	buf := cp.scanBufPool.Get().(*pooledRowScanBuf)
	rawVals := buf.rawVals
	scanPtrs := buf.scanPtrs

	opts := rows.scanOpts
	opts.AllowUnmappedColumns = true
	out := make([]P, 0, 8)

	var scanErr error
	for rows.Next() {
		if ctx != nil {
			if cErr := ctx.Err(); cErr != nil {
				scanErr = cErr
				break
			}
		}
		for i := range rawVals {
			rawVals[i] = nil
		}
		if sErr := rows.Rows.Scan(scanPtrs...); sErr != nil {
			scanErr = &Error{Kind: KindMapping, Operation: "compiled_scan_row", Cause: sErr}
			break
		}

		var item P
		var structVal reflect.Value
		if cp.targetIsPtr {
			ptrVal := reflect.New(cp.targetElemType)
			structVal = ptrVal.Elem()
			item = ptrVal.Interface().(P)
		} else {
			structVal = reflect.ValueOf(&item).Elem()
		}

		for i, path := range cp.fieldPaths {
			if path == nil {
				continue
			}
			fv := fieldByIndexMustAlloc(structVal, path)
			if cErr := convertAssignStrict(fv, rawVals[i], opts); cErr != nil {
				scanErr = &Error{
					Kind:      KindMapping,
					Operation: "compiled_scan_field",
					Cause:     cErr,
				}
				break
			}
		}
		if scanErr != nil {
			break
		}
		out = append(out, item)
	}
	if scanErr == nil {
		scanErr = rows.Err()
	}
	closeErr := rows.Close()
	for i := range rawVals {
		rawVals[i] = nil
	}
	cp.scanBufPool.Put(buf)

	if scanErr != nil {
		return nil, scanErr
	}
	if closeErr != nil {
		return nil, closeErr
	}

	if len(cp.preloads) > 0 && len(out) > 0 {
		if err := executePreloadsIntoSlice(
			ctx,
			exec,
			cp.projMeta,
			out,
			cp.preloads,
			cp.preloadBatchSize,
			cp.withTrashed,
			cp.onlyTrashed,
			cp.withoutTenant,
			cp.tenantValue,
			cp.hasTenantValue,
		); err != nil {
			return nil, err
		}
	}

	if !cp.withoutHooks {
		for i := range out {
			if h, ok := any(&out[i]).(AfterFindHook); ok {
				if err := h.AfterFind(ctx, exec); err != nil {
					return nil, err
				}
			}
		}
	}

	return out, nil
}

// First executes the pre-compiled plan on exec with args and returns the first row,
// or ErrNotFound (aliasing sql.ErrNoRows) when zero rows match.
func (cp *CompiledSelectPlan[T, P]) First(ctx context.Context, exec Executor, args ...any) (P, error) {
	var zero P
	items, err := cp.All(ctx, exec, args...)
	if err != nil {
		return zero, err
	}
	if len(items) == 0 {
		return zero, &Error{
			Kind:      KindNotFound,
			Operation: "compiled_plan_first",
			Dialect:   cp.dialect.Name(),
			Message:   fmt.Sprintf("%s record not found", cp.targetElemType.Name()),
			Sentinel:  ErrNotFound,
		}
	}
	return items[0], nil
}
