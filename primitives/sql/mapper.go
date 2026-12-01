package rawsql

import (
	"container/list"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"unicode"
)

// MaxStructMetaCacheEntries bounds reflection metadata retention so dynamic or test-generated
// reflect.Types can never grow memory unboundedly.
const MaxStructMetaCacheEntries = 1024

// Rows wraps *sql.Rows with strict struct, scalar, map, and incremental stream mapping.
//
// Ownership Contract:
//   - When obtained directly from Executor.Query(ctx, ...), the caller owns calling rows.Close().
//   - Higher-level helpers (ScanOne, ScanAll, StreamRows, SelectOne, SelectAll, SelectScalar, Stream)
//     take ownership of closing *Rows on every return path (including early break, cancellation, or error)
//     and always check rows.Err().
//   - Calling rows.Close() multiple times is safe and idempotent.
type Rows struct {
	*sql.Rows
	dialect     Dialect
	target      string
	scanOpts    ScanOptions
	releaseOnce *sync.Once
	releaseFn   func()
}

// Close closes the underlying *sql.Rows and releases any reference-counted statement cache lease.
// Calling Close multiple times is safe and idempotent.
func (r *Rows) Close() error {
	if r == nil || r.Rows == nil {
		return nil
	}
	err := r.Rows.Close()
	if r.releaseFn != nil && r.releaseOnce != nil {
		r.releaseOnce.Do(r.releaseFn)
	}
	return err
}

// WithScanOptions returns a shallow view of r using custom ScanOptions.
func (r *Rows) WithScanOptions(opts ScanOptions) *Rows {
	cp := *r
	cp.scanOpts = opts
	return &cp
}

type structFieldPlan struct {
	name      string
	column    string
	indexPath []int
}

type structMappingPlan struct {
	structType reflect.Type
	byColumn   map[string]structFieldPlan // exact column name -> plan
	byLower    map[string]structFieldPlan // lowercase fallback ONLY when unambiguous
}

type boundedTypeCache struct {
	mu       sync.RWMutex
	capacity int
	order    *list.List
	items    map[reflect.Type]*list.Element
}

type typeCacheEntry struct {
	typ  reflect.Type
	plan *structMappingPlan
}

var globalStructPlanCache = &boundedTypeCache{
	capacity: MaxStructMetaCacheEntries,
	order:    list.New(),
	items:    make(map[reflect.Type]*list.Element, 64),
}

// PurgeMapperCache clears all cached struct reflection metadata plans.
// Safe to call concurrently at any time.
func PurgeMapperCache() {
	globalStructPlanCache.mu.Lock()
	defer globalStructPlanCache.mu.Unlock()
	globalStructPlanCache.items = make(map[reflect.Type]*list.Element, 64)
	globalStructPlanCache.order.Init()
}

// MapperCacheLen returns the number of struct types currently cached in the bounded reflection cache.
func MapperCacheLen() int {
	globalStructPlanCache.mu.RLock()
	defer globalStructPlanCache.mu.RUnlock()
	return globalStructPlanCache.order.Len()
}

func getStructMappingPlan(t reflect.Type) (*structMappingPlan, error) {
	if t.Kind() != reflect.Struct {
		return nil, fmt.Errorf("rawsql: %v is not a struct", t)
	}
	globalStructPlanCache.mu.RLock()
	if el, ok := globalStructPlanCache.items[t]; ok {
		plan := el.Value.(*typeCacheEntry).plan
		globalStructPlanCache.mu.RUnlock()
		return plan, nil
	}
	globalStructPlanCache.mu.RUnlock()

	plan, err := buildStructMappingPlan(t)
	if err != nil {
		return nil, err
	}

	globalStructPlanCache.mu.Lock()
	if el, ok := globalStructPlanCache.items[t]; ok {
		globalStructPlanCache.order.MoveToFront(el)
		winner := el.Value.(*typeCacheEntry).plan
		globalStructPlanCache.mu.Unlock()
		return winner, nil
	}
	if globalStructPlanCache.order.Len() >= globalStructPlanCache.capacity {
		if back := globalStructPlanCache.order.Back(); back != nil {
			globalStructPlanCache.order.Remove(back)
			delete(globalStructPlanCache.items, back.Value.(*typeCacheEntry).typ)
		}
	}
	el := globalStructPlanCache.order.PushFront(&typeCacheEntry{typ: t, plan: plan})
	globalStructPlanCache.items[t] = el
	globalStructPlanCache.mu.Unlock()
	return plan, nil
}

type candidateField struct {
	plan   structFieldPlan
	depth  int
	tagged bool
}

// buildStructMappingPlan inspects exported struct fields with deterministic breadth-first
// shadowing rules matching encoding/json:
//   - `db:"-"` ignores a field.
//   - `db:"col_name,..."` maps explicitly to `col_name`.
//   - Anonymous embedded structs (that do NOT implement sql.Scanner and are NOT time.Time / Decimal)
//     are flattened; outer fields at shallower depth shadow deeper embedded fields with the same column.
//   - Untagged exported fields default to snake_case(FieldName).
func buildStructMappingPlan(root reflect.Type) (*structMappingPlan, error) {
	var candidates []candidateField

	type queueItem struct {
		typ       reflect.Type
		indexPath []int
		depth     int
	}
	queue := []queueItem{{typ: root, depth: 0}}
	visited := make(map[reflect.Type]int)

	for len(queue) > 0 {
		curr := queue[0]
		queue = queue[1:]
		if prevDepth, seen := visited[curr.typ]; seen && prevDepth < curr.depth {
			continue
		}
		visited[curr.typ] = curr.depth

		for i := 0; i < curr.typ.NumField(); i++ {
			sf := curr.typ.Field(i)
			if !sf.IsExported() {
				continue
			}
			if sf.Type == projectionStateType {
				continue
			}
			tag := sf.Tag.Get("db")
			if tag == "-" {
				continue
			}
			rawgoTag := strings.TrimSpace(sf.Tag.Get("rawgo"))
			if rawgoTag == "-" {
				continue
			}
			idxPath := make([]int, len(curr.indexPath)+1)
			copy(idxPath, curr.indexPath)
			idxPath[len(curr.indexPath)] = i

			explicitName := ""
			if tag != "" {
				comma := strings.IndexByte(tag, ',')
				if comma >= 0 {
					explicitName = strings.TrimSpace(tag[:comma])
				} else {
					explicitName = strings.TrimSpace(tag)
				}
				if explicitName == "-" {
					continue
				}
			}
			if rawgoTag != "" {
				isRel := false
				for _, part := range strings.Split(rawgoTag, ",") {
					kv := strings.SplitN(strings.TrimSpace(part), ":", 2)
					k := strings.ToLower(strings.TrimSpace(kv[0]))
					v := ""
					if len(kv) == 2 {
						v = strings.TrimSpace(kv[1])
					}
					if k == "relation" || k == "rel" {
						isRel = true
						break
					}
					if (k == "column" || k == "col") && v != "" && explicitName == "" {
						explicitName = v
					}
				}
				if isRel {
					continue
				}
			}

			// Flatten anonymous embedded structs if not explicitly named and not a leaf value/scanner type
			fieldType := sf.Type
			if sf.Anonymous && explicitName == "" {
				deref := fieldType
				if deref.Kind() == reflect.Pointer {
					deref = deref.Elem()
				}
				if deref.Kind() == reflect.Struct &&
					deref != timeValueType &&
					deref != decimalValueType &&
					!reflect.PointerTo(deref).Implements(scannerInterfaceType) {
					queue = append(queue, queueItem{
						typ:       deref,
						indexPath: idxPath,
						depth:     curr.depth + 1,
					})
					continue
				}
			}

			colName := explicitName
			if colName == "" {
				colName = toSnakeColumn(sf.Name)
			}
			candidates = append(candidates, candidateField{
				plan: structFieldPlan{
					name:      sf.Name,
					column:    colName,
					indexPath: idxPath,
				},
				depth:  curr.depth,
				tagged: explicitName != "",
			})
		}
	}

	byCol := make(map[string]candidateField, len(candidates))
	ambiguousExact := make(map[string]bool)
	for _, cand := range candidates {
		col := cand.plan.column
		existing, exists := byCol[col]
		if !exists {
			byCol[col] = cand
			continue
		}
		// Shallower depth wins; at equal depth, explicitly tagged wins over untagged; two equal-depth conflicts are ambiguous.
		if cand.depth < existing.depth || (cand.depth == existing.depth && cand.tagged && !existing.tagged) {
			byCol[col] = cand
			delete(ambiguousExact, col)
		} else if cand.depth == existing.depth && cand.tagged == existing.tagged {
			ambiguousExact[col] = true
		}
	}

	plan := &structMappingPlan{
		structType: root,
		byColumn:   make(map[string]structFieldPlan, len(byCol)),
		byLower:    make(map[string]structFieldPlan, len(byCol)),
	}
	lowerCounts := make(map[string]int, len(byCol))
	for col, cand := range byCol {
		if ambiguousExact[col] {
			return nil, &Error{
				Kind:    KindMapping,
				Message: fmt.Sprintf("ambiguous embedded struct fields for column %q on %s", col, root),
			}
		}
		plan.byColumn[col] = cand.plan
		lc := strings.ToLower(col)
		lowerCounts[lc]++
		plan.byLower[lc] = cand.plan
	}
	for lc, count := range lowerCounts {
		if count > 1 {
			delete(plan.byLower, lc)
		}
	}
	return plan, nil
}

func toSnakeColumn(name string) string {
	if name == "" {
		return ""
	}
	runes := []rune(name)
	var out strings.Builder
	out.Grow(len(name) + 4)
	for i, r := range runes {
		if unicode.IsUpper(r) {
			if i > 0 {
				prev := runes[i-1]
				nextLower := i+1 < len(runes) && unicode.IsLower(runes[i+1])
				if unicode.IsLower(prev) || unicode.IsDigit(prev) || (unicode.IsUpper(prev) && nextLower) {
					out.WriteByte('_')
				}
			}
			out.WriteRune(unicode.ToLower(r))
		} else {
			out.WriteRune(r)
		}
	}
	return out.String()
}

func isScalarTargetType(t reflect.Type) bool {
	if reflect.PointerTo(t).Implements(scannerInterfaceType) {
		return true
	}
	deref := t
	for deref.Kind() == reflect.Pointer {
		deref = deref.Elem()
		if reflect.PointerTo(deref).Implements(scannerInterfaceType) {
			return true
		}
	}
	if deref == timeValueType || deref == decimalValueType || deref == byteSliceType || deref == rawBytesType {
		return true
	}
	if deref.Kind() == reflect.Array && deref.Len() == 16 && deref.Elem().Kind() == reflect.Uint8 {
		return true
	}
	if deref.Kind() == reflect.Slice {
		if deref.Elem().Kind() == reflect.Uint8 {
			return true
		}
		// 1D slice of scalar values (e.g. []int64, []string, []*int64) is a single-column array value,
		// whereas []MyStruct is not.
		elem := deref.Elem()
		for elem.Kind() == reflect.Pointer {
			elem = elem.Elem()
		}
		if elem.Kind() != reflect.Slice && isScalarTargetType(deref.Elem()) {
			return true
		}
		return false
	}
	switch deref.Kind() {
	case reflect.Bool,
		reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64,
		reflect.Float32, reflect.Float64,
		reflect.String,
		reflect.Interface:
		return true
	default:
		return false
	}
}

type compiledRowBinder struct {
	isScalar     bool
	isStructPtr  bool
	elemType     reflect.Type // struct value type when struct/structPtr
	colFieldPath [][]int      // nil entry means discard column (when AllowUnmappedColumns || duplicate)
}

func compileRowBinder(targetType reflect.Type, cols []string, opts ScanOptions) (*compiledRowBinder, error) {
	if len(cols) == 0 {
		return nil, &Error{Kind: KindMapping, Message: "result set has zero columns"}
	}

	// Check duplicate column names first
	seenCols := make(map[string]bool, len(cols))
	duplicateIdx := make([]bool, len(cols))
	for i, c := range cols {
		if seenCols[c] {
			if !opts.AllowDuplicateColumns {
				return nil, &Error{
					Kind:     KindMapping,
					Message:  fmt.Sprintf("duplicate column %q in result set", c),
					Sentinel: ErrDuplicateColumn,
				}
			}
			duplicateIdx[i] = true
		}
		seenCols[c] = true
	}

	if isScalarTargetType(targetType) {
		if len(cols) != 1 {
			return nil, &Error{
				Kind:    KindMapping,
				Message: fmt.Sprintf("scalar destination %s requires 1 column, got %d (%v)", targetType, len(cols), cols),
			}
		}
		return &compiledRowBinder{isScalar: true, elemType: targetType}, nil
	}

	isPtr := false
	structType := targetType
	if structType.Kind() == reflect.Pointer {
		isPtr = true
		structType = structType.Elem()
	}
	if structType.Kind() != reflect.Struct {
		return nil, &Error{
			Kind:    KindMapping,
			Message: fmt.Sprintf("unsupported scan destination type %s (expected scalar, struct, or *struct)", targetType),
		}
	}

	plan, err := getStructMappingPlan(structType)
	if err != nil {
		return nil, err
	}

	paths := make([][]int, len(cols))
	for i, col := range cols {
		if duplicateIdx[i] {
			continue
		}
		fp, ok := plan.byColumn[col]
		if !ok {
			fp, ok = plan.byLower[strings.ToLower(col)]
		}
		if !ok {
			if !opts.AllowUnmappedColumns {
				return nil, &Error{
					Kind:     KindMapping,
					Message:  fmt.Sprintf("column %q has no mapped field on %s", col, structType),
					Sentinel: ErrUnmappedColumn,
				}
			}
			continue
		}
		paths[i] = fp.indexPath
	}

	return &compiledRowBinder{
		isScalar:     false,
		isStructPtr:  isPtr,
		elemType:     structType,
		colFieldPath: paths,
	}, nil
}

func scanCurrentRow[T any](rows *sql.Rows, binder *compiledRowBinder, rawVals []any, scanPtrs []any, opts ScanOptions) (T, error) {
	var zero T
	if err := rows.Scan(scanPtrs...); err != nil {
		return zero, &Error{Kind: KindMapping, Operation: "scan_row", Cause: err}
	}

	if binder.isScalar {
		var dst T
		dstVal := reflect.ValueOf(&dst).Elem()
		if err := convertAssignStrict(dstVal, rawVals[0], opts); err != nil {
			return zero, &Error{Kind: KindMapping, Operation: "scan_scalar", Cause: err}
		}
		return dst, nil
	}

	structPtrVal := reflect.New(binder.elemType)
	structVal := structPtrVal.Elem()
	for i, path := range binder.colFieldPath {
		if path == nil {
			continue
		}
		fv, err := fieldByIndexAlloc(structVal, path)
		if err != nil {
			return zero, &Error{Kind: KindMapping, Operation: "scan_field", Cause: err}
		}
		if err := convertAssignStrict(fv, rawVals[i], opts); err != nil {
			return zero, &Error{
				Kind:      KindMapping,
				Operation: "scan_field",
				Message:   fmt.Sprintf("column index %d into %s", i, binder.elemType),
				Cause:     err,
			}
		}
	}

	if binder.isStructPtr {
		return structPtrVal.Interface().(T), nil
	}
	return structVal.Interface().(T), nil
}

func fieldByIndexAlloc(v reflect.Value, index []int) (reflect.Value, error) {
	for i, x := range index {
		if i > 0 {
			if v.Kind() == reflect.Pointer {
				if v.IsNil() {
					if !v.CanSet() {
						return reflect.Value{}, errors.New("rawsql: cannot allocate nil embedded struct pointer")
					}
					v.Set(reflect.New(v.Type().Elem()))
				}
				v = v.Elem()
			}
		}
		v = v.Field(x)
	}
	return v, nil
}

type scanRowScratch struct {
	vals [32]any
	ptrs [32]any
}

var scanRowScratchPool = sync.Pool{
	New: func() any {
		s := &scanRowScratch{}
		for i := range s.vals {
			s.ptrs[i] = &s.vals[i]
		}
		return s
	},
}

var errStopAfterFirstRow = errors.New("rawsql: stop after first row")

// StreamRows incrementally scans each row in r into T and passes it to fn without
// buffering the entire result set in memory.
//
// StreamRows ALWAYS closes r before returning, checks r.Err(), stops immediately if
// ctx is canceled or fn returns a non-nil error, and never retains driver byte buffers.
func StreamRows[T any](ctx context.Context, r *Rows, fn func(item T) error) (retErr error) {
	if r == nil || r.Rows == nil {
		return &Error{Kind: KindConfig, Operation: "stream_rows", Message: "Rows must not be nil"}
	}
	defer func() {
		closeErr := r.Close()
		if retErr == nil && closeErr != nil {
			retErr = WrapError("close_rows", dialectName(r.dialect), r.target, closeErr)
		}
	}()
	if fn == nil {
		return &Error{Kind: KindConfig, Operation: "stream_rows", Message: "row callback fn must not be nil"}
	}

	cols, err := r.Columns()
	if err != nil {
		return WrapError("columns", dialectName(r.dialect), r.target, err)
	}

	targetType := reflect.TypeFor[T]()
	binder, err := compileRowBinder(targetType, cols, r.scanOpts)
	if err != nil {
		return err
	}

	var rawVals, scanPtrs []any
	if len(cols) <= 32 {
		scratch := scanRowScratchPool.Get().(*scanRowScratch)
		defer func() {
			for i := 0; i < len(cols); i++ {
				scratch.vals[i] = nil
			}
			scanRowScratchPool.Put(scratch)
		}()
		rawVals = scratch.vals[:len(cols)]
		scanPtrs = scratch.ptrs[:len(cols)]
	} else {
		rawVals = make([]any, len(cols))
		scanPtrs = make([]any, len(cols))
		for i := range rawVals {
			scanPtrs[i] = &rawVals[i]
		}
	}

	for r.Next() {
		if ctx != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return WrapError("stream_rows", dialectName(r.dialect), r.target, ctxErr)
			}
		}
		for i := range rawVals {
			rawVals[i] = nil
		}
		item, scanErr := scanCurrentRow[T](r.Rows, binder, rawVals, scanPtrs, r.scanOpts)
		if scanErr != nil {
			return scanErr
		}
		if cbErr := fn(item); cbErr != nil {
			return cbErr
		}
	}
	if err := r.Err(); err != nil {
		return WrapError("rows_err", dialectName(r.dialect), r.target, err)
	}
	return nil
}

// ScanAll consumes and closes r, returning all mapped rows as []T (returns an empty
// non-nil slice when zero rows match so JSON serialization emits `[]` cleanly).
func ScanAll[T any](ctx context.Context, r *Rows) ([]T, error) {
	out := make([]T, 0)
	err := StreamRows[T](ctx, r, func(item T) error {
		out = append(out, item)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// ScanOne consumes and closes r, returning the first mapped T or ErrNoRows when empty.
func ScanOne[T any](ctx context.Context, r *Rows) (T, error) {
	var (
		zero  T
		found bool
		first T
	)
	err := StreamRows[T](ctx, r, func(item T) error {
		first = item
		found = true
		return errStopAfterFirstRow
	})
	if err != nil && !errors.Is(err, errStopAfterFirstRow) {
		return zero, err
	}
	if !found {
		return zero, &Error{
			Kind:           KindNotFound,
			Operation:      "scan_one",
			Dialect:        dialectName(r.dialect),
			RedactedTarget: r.target,
			Message:        "no rows in result set",
			Sentinel:       ErrNoRows,
			Cause:          sql.ErrNoRows,
		}
	}
	return first, nil
}

// ScanMaps consumes and closes r, returning each row as map[string]any with defensive
// byte-slice copies so borrowed driver buffers are never retained after Rows.Close().
func ScanMaps(ctx context.Context, r *Rows) (out []map[string]any, retErr error) {
	if r == nil || r.Rows == nil {
		return nil, &Error{Kind: KindConfig, Operation: "scan_maps", Message: "Rows must not be nil"}
	}
	defer func() {
		closeErr := r.Close()
		if retErr == nil && closeErr != nil {
			retErr = WrapError("close_rows", dialectName(r.dialect), r.target, closeErr)
		}
	}()

	cols, err := r.Columns()
	if err != nil {
		return nil, WrapError("columns", dialectName(r.dialect), r.target, err)
	}
	seen := make(map[string]bool, len(cols))
	for _, c := range cols {
		if seen[c] && !r.scanOpts.AllowDuplicateColumns {
			return nil, &Error{
				Kind:     KindMapping,
				Message:  fmt.Sprintf("duplicate column %q in result set", c),
				Sentinel: ErrDuplicateColumn,
			}
		}
		seen[c] = true
	}

	out = make([]map[string]any, 0)
	rawVals := make([]any, len(cols))
	scanPtrs := make([]any, len(cols))
	for i := range rawVals {
		scanPtrs[i] = &rawVals[i]
	}

	for r.Next() {
		if ctx != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return nil, WrapError("scan_maps", dialectName(r.dialect), r.target, ctxErr)
			}
		}
		for i := range rawVals {
			rawVals[i] = nil
		}
		if err := r.Rows.Scan(scanPtrs...); err != nil {
			return nil, &Error{Kind: KindMapping, Operation: "scan_maps", Cause: err}
		}
		m := make(map[string]any, len(cols))
		for i, c := range cols {
			if _, exists := m[c]; exists {
				continue
			}
			v := rawVals[i]
			if rb, ok := v.(sql.RawBytes); ok {
				v = []byte(rb)
			}
			if b, ok := v.([]byte); ok {
				cp := make([]byte, len(b))
				copy(cp, b)
				v = cp
			}
			m[c] = v
		}
		out = append(out, m)
	}
	if err := r.Err(); err != nil {
		return nil, WrapError("rows_err", dialectName(r.dialect), r.target, err)
	}
	return out, nil
}

// SelectAll executes query on exec and maps all resulting rows into []T (struct, *struct, or scalar).
func SelectAll[T any](ctx context.Context, exec Executor, query string, args ...any) ([]T, error) {
	rows, err := exec.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	return ScanAll[T](ctx, rows)
}

// SelectOne executes query on exec and maps the first row into T (returning ErrNoRows if empty).
func SelectOne[T any](ctx context.Context, exec Executor, query string, args ...any) (T, error) {
	var zero T
	rows, err := exec.Query(ctx, query, args...)
	if err != nil {
		return zero, err
	}
	return ScanOne[T](ctx, rows)
}

// SelectScalar executes a single-column query on exec and returns the first row's scalar value T.
func SelectScalar[T any](ctx context.Context, exec Executor, query string, args ...any) (T, error) {
	return SelectOne[T](ctx, exec, query, args...)
}

// Stream executes query on exec and streams mapped T items one-by-one into fn, guaranteeing
// prompt row closure and context cancellation enforcement.
func Stream[T any](ctx context.Context, exec Executor, query string, args []any, fn func(item T) error) error {
	rows, err := exec.Query(ctx, query, args...)
	if err != nil {
		return err
	}
	return StreamRows[T](ctx, rows, fn)
}

func dialectName(d Dialect) string {
	if d == nil {
		return ""
	}
	return d.Name()
}
