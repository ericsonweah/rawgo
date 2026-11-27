package rawsql

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"time"
)

// PageResult holds a 1-based offset-paginated slice of models and total cardinality metadata.
type PageResult[T any] struct {
	Items        []T   `json:"items"`
	Total        int64 `json:"total"`
	PerPage      int   `json:"per_page"`
	CurrentPage  int   `json:"current_page"`
	LastPage     int   `json:"last_page"`
	HasMorePages bool  `json:"has_more_pages"`
}

// CursorPageResult holds a keyset-paginated slice of models and the opaque cursor for the next page.
type CursorPageResult[T any] struct {
	Items      []T    `json:"items"`
	PerPage    int    `json:"per_page"`
	NextCursor string `json:"next_cursor,omitempty"`
	HasMore    bool   `json:"has_more"`
}

type keysetCursorPayload struct {
	Table     string `json:"t"`
	OrderCol  string `json:"oc"`
	Dir       string `json:"d"`
	OrderKind string `json:"ok"`
	OrderVal  string `json:"ov"`
	PKCol     string `json:"pkc"`
	PKKind    string `json:"pkk"`
	PKVal     string `json:"pkv"`
}

// Paginate executes offset pagination on a cloned query branch (never mutating mq),
// running a COUNT(*) query followed by a paged SELECT + relation preloads.
func (mq *ModelQuery[T]) Paginate(ctx context.Context, page, perPage int) (PageResult[T], error) {
	if mq.initErr != nil {
		return PageResult[T]{}, mq.initErr
	}
	if page < 1 || perPage < 1 {
		return PageResult[T]{}, &Error{
			Kind:      KindConfig,
			Operation: "orm_paginate",
			Message:   fmt.Sprintf("invalid Paginate(%d, %d): page and perPage must be >= 1", page, perPage),
		}
	}

	total, err := mq.Count(ctx)
	if err != nil {
		return PageResult[T]{}, err
	}
	lastPage := int((total + int64(perPage) - 1) / int64(perPage))
	if lastPage < 1 {
		lastPage = 1
	}
	if total == 0 {
		return PageResult[T]{
			Items:        []T{},
			Total:        0,
			PerPage:      perPage,
			CurrentPage:  page,
			LastPage:     1,
			HasMorePages: false,
		}, nil
	}

	items, err := mq.Page(page, perPage).Get(ctx)
	if err != nil {
		return PageResult[T]{}, err
	}
	return PageResult[T]{
		Items:        items,
		Total:        total,
		PerPage:      perPage,
		CurrentPage:  page,
		LastPage:     lastPage,
		HasMorePages: page < lastPage,
	}, nil
}

// CursorPaginate executes deterministic keyset pagination on a cloned query branch:
//   - Requires a single primary key column on model T as a tie-breaker.
//   - Uses mq's primary OrderBy column (defaulting to `<pk> ASC`) and automatically appends
//     `<pk> <dir>` as a deterministic tie-breaker when sorting by a non-PK column so rows with
//     duplicate sort values are never skipped or duplicated across pages.
//   - Fetches `perPage + 1` rows in a single SQL query to determine `HasMore` without a `COUNT(*)` scan.
//
// Concurrent Write Behavior Disclosure:
//   - Keyset pagination seeks strictly past `(order_col, pk_col)` of the last seen item.
//   - Newly inserted rows whose `(order_col, pk_col)` sort *after* the current cursor will appear
//     in subsequent pages without shifting or duplicating already-seen rows (unlike OFFSET pagination).
func (mq *ModelQuery[T]) CursorPaginate(ctx context.Context, perPage int, afterCursor string) (CursorPageResult[T], error) {
	if mq.initErr != nil {
		return CursorPageResult[T]{}, mq.initErr
	}
	if perPage < 1 {
		return CursorPageResult[T]{}, &Error{
			Kind:      KindConfig,
			Operation: "cursor_paginate",
			Message:   fmt.Sprintf("perPage (%d) must be >= 1", perPage),
		}
	}
	if len(mq.meta.pkColumns) != 1 {
		return CursorPageResult[T]{}, &Error{
			Kind:      KindConfig,
			Operation: "cursor_paginate",
			Message:   fmt.Sprintf("model %s requires a single primary key column for CursorPaginate", mq.meta.modelType.Name()),
		}
	}

	pkCol := mq.meta.pkColumns[0]
	orderColName := pkCol.Name
	orderDir := Asc
	if len(mq.orders) > 0 {
		orderColName = shortColumnName(mq.orders[0].Column)
		orderDir = mq.orders[0].Direction
	}
	orderColMeta, ok := mq.meta.colByName[orderColName]
	if !ok {
		return CursorPageResult[T]{}, &Error{
			Kind:      KindMapping,
			Operation: "cursor_paginate",
			Message:   fmt.Sprintf("sort column %q is not a mapped column on model %s", orderColName, mq.meta.modelType.Name()),
		}
	}

	// Ensure deterministic selected columns include both orderCol and pkCol if Select(...) was customized
	cp := mq.clone()
	if len(cp.selectedCols) > 0 {
		hasOrder := false
		hasPK := false
		for _, c := range cp.selectedCols {
			sc := shortColumnName(c)
			if sc == orderColMeta.Name {
				hasOrder = true
			}
			if sc == pkCol.Name {
				hasPK = true
			}
		}
		if !hasOrder {
			cp.selectedCols = append(cp.selectedCols, orderColMeta.Name)
		}
		if !hasPK {
			cp.selectedCols = append(cp.selectedCols, pkCol.Name)
		}
	}

	// Set deterministic ORDER BY with PK tie-breaker
	cp.orders = []OrderSpec{{Column: orderColMeta.Name, Direction: orderDir}}
	if orderColMeta.Name != pkCol.Name {
		cp.orders = append(cp.orders, OrderSpec{Column: pkCol.Name, Direction: orderDir})
	}

	// Apply keyset seek predicate if afterCursor is provided
	if afterCursor != "" {
		tok, err := decodeKeysetCursor(afterCursor)
		if err != nil {
			return CursorPageResult[T]{}, err
		}
		if tok.Table != mq.meta.tableName || tok.OrderCol != orderColMeta.Name || tok.Dir != string(orderDir) || tok.PKCol != pkCol.Name {
			return CursorPageResult[T]{}, &Error{
				Kind:      KindConfig,
				Operation: "cursor_paginate",
				Message:   fmt.Sprintf("cursor signature (%s.%s %s) does not match query (%s.%s %s)", tok.Table, tok.OrderCol, tok.Dir, mq.meta.tableName, orderColMeta.Name, orderDir),
				Sentinel:  ErrInvalidCursor,
			}
		}
		ordVal, err := decodeCursorScalarValue(tok.OrderKind, tok.OrderVal)
		if err != nil {
			return CursorPageResult[T]{}, err
		}
		pkVal, err := decodeCursorScalarValue(tok.PKKind, tok.PKVal)
		if err != nil {
			return CursorPageResult[T]{}, err
		}

		seekOp := ">"
		if orderDir == Desc {
			seekOp = "<"
		}
		if orderColMeta.Name == pkCol.Name {
			cp = cp.WhereOp(pkCol.Name, seekOp, pkVal)
		} else {
			cp = cp.WhereGroup(func(g *PredicateGroup) {
				g.WhereOp(orderColMeta.Name, seekOp, ordVal).
					OrWhereGroup(func(tie *PredicateGroup) {
						tie.WhereEq(orderColMeta.Name, ordVal).
							WhereOp(pkCol.Name, seekOp, pkVal)
					})
			})
		}
	}

	// Fetch perPage + 1 rows WITHOUT preloads first so we only preload for the kept page!
	savedPreloads := cp.preloads
	cp.preloads = nil
	fetchLimit := perPage + 1
	cp.limit = &fetchLimit
	cp.offset = nil

	sel, chosenCols, isPartial, err := cp.buildSelectQuery(ctx, nil, len(savedPreloads) > 0)
	if err != nil {
		return CursorPageResult[T]{}, err
	}
	sqlStr, args, err := sel.Build(cp.exec.Dialect())
	if err != nil {
		return CursorPageResult[T]{}, err
	}
	rows, err := cp.exec.Query(ctx, sqlStr, args...)
	if err != nil {
		return CursorPageResult[T]{}, err
	}
	items, scanErr := scanModelRows[T](ctx, rows, cp.meta)
	closeErr := rows.Close()
	if scanErr != nil {
		return CursorPageResult[T]{}, scanErr
	}
	if closeErr != nil {
		return CursorPageResult[T]{}, closeErr
	}

	hasMore := false
	if len(items) > perPage {
		hasMore = true
		items = items[:perPage]
	}

	if isPartial && len(items) > 0 {
		loadedSet := make(map[string]bool, len(chosenCols))
		for _, c := range chosenCols {
			loadedSet[shortColumnName(c)] = true
		}
		for i := range items {
			markStructPartialProjection(reflect.ValueOf(&items[i]), mq.meta, loadedSet)
		}
	}

	if len(savedPreloads) > 0 && len(items) > 0 {
		cp.preloads = savedPreloads
		if err := cp.executePreloads(ctx, items); err != nil {
			return CursorPageResult[T]{}, err
		}
	}

	if err := runAfterFindHooks(ctx, mq.exec, items, mq.observer, mq.withoutHooks); err != nil {
		return CursorPageResult[T]{}, err
	}

	var nextCursor string
	if hasMore && len(items) > 0 {
		lastVal := reflect.ValueOf(&items[len(items)-1]).Elem()
		nextCursor, err = encodeKeysetCursorFromStruct(lastVal, mq.meta.tableName, orderColMeta, pkCol, orderDir)
		if err != nil {
			return CursorPageResult[T]{}, err
		}
	}

	if items == nil {
		items = []T{}
	}
	return CursorPageResult[T]{
		Items:      items,
		PerPage:    perPage,
		NextCursor: nextCursor,
		HasMore:    hasMore,
	}, nil
}

func encodeKeysetCursorFromStruct(v reflect.Value, tableName string, orderCol *columnMeta, pkCol columnMeta, dir OrderDirection) (string, error) {
	ordFV, ok1 := fieldByIndexReadOnly(v, orderCol.IndexPath)
	pkFV, ok2 := fieldByIndexReadOnly(v, pkCol.IndexPath)
	if !ok1 || !ok2 {
		return "", &Error{Kind: KindMapping, Operation: "encode_cursor", Message: "unable to read sort or PK field for cursor"}
	}
	ordKind, ordStr, err := encodeCursorScalarValue(ordFV)
	if err != nil {
		return "", err
	}
	pkKind, pkStr, err := encodeCursorScalarValue(pkFV)
	if err != nil {
		return "", err
	}
	payload := keysetCursorPayload{
		Table:     tableName,
		OrderCol:  orderCol.Name,
		Dir:       string(dir),
		OrderKind: ordKind,
		OrderVal:  ordStr,
		PKCol:     pkCol.Name,
		PKKind:    pkKind,
		PKVal:     pkStr,
	}
	rawJSON, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(rawJSON), nil
}

func encodeCursorScalarValue(fv reflect.Value) (string, string, error) {
	for fv.Kind() == reflect.Pointer {
		if fv.IsNil() {
			return "", "", &Error{Kind: KindMapping, Operation: "encode_cursor", Message: "keyset cursor column value must not be NULL", Sentinel: ErrInvalidCursor}
		}
		fv = fv.Elem()
	}
	if fv.Type() == decimalValueType {
		dec := fv.Interface().(Decimal)
		return "decimal", dec.String(), nil
	}
	if fv.Type() == timeValueType {
		tm := fv.Interface().(time.Time)
		return "time", tm.UTC().Format(time.RFC3339Nano), nil
	}
	switch fv.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return "int64", fmt.Sprintf("%d", fv.Int()), nil
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return "uint64", fmt.Sprintf("%d", fv.Uint()), nil
	case reflect.String:
		return "string", fv.String(), nil
	default:
		kv, ok := unwrapComparableKey(fv)
		if !ok {
			return "", "", &Error{Kind: KindMapping, Operation: "encode_cursor", Message: "unsupported NULL/empty keyset cursor value", Sentinel: ErrInvalidCursor}
		}
		return "string", fmt.Sprint(kv), nil
	}
}

func decodeCursorScalarValue(kind, raw string) (any, error) {
	switch kind {
	case "int64":
		v, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			return nil, &Error{Kind: KindConfig, Operation: "decode_cursor", Message: "invalid int64 in cursor", Sentinel: ErrInvalidCursor, Cause: err}
		}
		return v, nil
	case "uint64":
		v, err := strconv.ParseUint(raw, 10, 64)
		if err != nil {
			return nil, &Error{Kind: KindConfig, Operation: "decode_cursor", Message: "invalid uint64 in cursor", Sentinel: ErrInvalidCursor, Cause: err}
		}
		return v, nil
	case "decimal":
		d, err := ParseDecimal(raw)
		if err != nil {
			return nil, &Error{Kind: KindConfig, Operation: "decode_cursor", Message: "invalid decimal in cursor", Sentinel: ErrInvalidCursor, Cause: err}
		}
		return d, nil
	case "time":
		tm, err := time.Parse(time.RFC3339Nano, raw)
		if err != nil {
			return nil, &Error{Kind: KindConfig, Operation: "decode_cursor", Message: "invalid timestamp in cursor", Sentinel: ErrInvalidCursor, Cause: err}
		}
		return tm, nil
	case "string":
		return raw, nil
	default:
		return nil, &Error{Kind: KindConfig, Operation: "decode_cursor", Message: fmt.Sprintf("unknown cursor value kind %q", kind), Sentinel: ErrInvalidCursor}
	}
}

func decodeKeysetCursor(encoded string) (keysetCursorPayload, error) {
	var payload keysetCursorPayload
	rawJSON, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return payload, &Error{
			Kind:      KindConfig,
			Operation: "decode_cursor",
			Message:   "malformed base64 keyset cursor",
			Sentinel:  ErrInvalidCursor,
			Cause:     err,
		}
	}
	if err := json.Unmarshal(rawJSON, &payload); err != nil {
		return payload, &Error{
			Kind:      KindConfig,
			Operation: "decode_cursor",
			Message:   "malformed JSON keyset cursor payload",
			Sentinel:  ErrInvalidCursor,
			Cause:     err,
		}
	}
	return payload, nil
}

// ============================================================================
// Bounded Keyset Chunking (ChunkById) and Row-by-Row Streaming (Stream)
// ============================================================================

// ChunkById iterates over large result sets in bounded batches of batchSize ordered by
// the model's primary key (`WHERE pk > lastPK ORDER BY pk ASC LIMIT batchSize`).
//
// Memory & Cancellation Guarantees:
//   - Only one batch of `batchSize` items (plus any requested preloads for that batch)
//     is held in memory at a time.
//   - If fn returns ErrStopChunk, iteration stops cleanly and ChunkById returns nil.
//   - If fn returns any other non-nil error or ctx is canceled, iteration stops immediately
//     and returns that error.
func (mq *ModelQuery[T]) ChunkById(ctx context.Context, batchSize int, fn func(batch []T, batchIndex int) error) error {
	if mq.initErr != nil {
		return mq.initErr
	}
	if batchSize < 1 {
		return &Error{Kind: KindConfig, Operation: "chunk_by_id", Message: fmt.Sprintf("batchSize (%d) must be >= 1", batchSize)}
	}
	if fn == nil {
		return &Error{Kind: KindConfig, Operation: "chunk_by_id", Message: "callback fn must not be nil"}
	}
	if len(mq.meta.pkColumns) != 1 {
		return &Error{Kind: KindConfig, Operation: "chunk_by_id", Message: fmt.Sprintf("model %s requires a single primary key column for ChunkById", mq.meta.modelType.Name())}
	}
	pkCol := mq.meta.pkColumns[0]

	base := mq.clone()
	base.orders = []OrderSpec{{Column: pkCol.Name, Direction: Asc}}
	base.limit = &batchSize
	base.offset = nil
	if len(base.selectedCols) > 0 {
		hasPK := false
		for _, c := range base.selectedCols {
			if shortColumnName(c) == pkCol.Name {
				hasPK = true
				break
			}
		}
		if !hasPK {
			base.selectedCols = append(base.selectedCols, pkCol.Name)
		}
	}

	var lastPK any
	hasLastPK := false
	batchIdx := 0

	for {
		if err := ctx.Err(); err != nil {
			return WrapError("chunk_by_id", mq.dialectName(), "", err)
		}
		q := base
		if hasLastPK {
			q = base.WhereOp(pkCol.Name, ">", lastPK)
		}
		batch, err := q.Get(ctx)
		if err != nil {
			return err
		}
		if len(batch) == 0 {
			return nil
		}

		if err := fn(batch, batchIdx); err != nil {
			if errors.Is(err, ErrStopChunk) {
				return nil
			}
			return err
		}
		batchIdx++

		if len(batch) < batchSize {
			return nil
		}

		lastElem := reflect.ValueOf(&batch[len(batch)-1]).Elem()
		pkFV, ok := fieldByIndexReadOnly(lastElem, pkCol.IndexPath)
		if !ok {
			return &Error{Kind: KindMapping, Operation: "chunk_by_id", Message: "failed reading primary key from last batch item"}
		}
		lastPK = pkFV.Interface()
		hasLastPK = true
	}
}

// Stream executes mq's SELECT query and streams hydrated models one-by-one into fn
// without buffering the entire result set in memory.
//
// Resource Cleanup & Cancellation Guarantees:
//   - The underlying *Rows cursor is ALWAYS closed before Stream returns, even when
//     fn stops early (via ErrStopChunk or error) or ctx is canceled mid-stream.
//   - Note: Because Stream yields rows while the database cursor is actively open on
//     a connection, eager loading (`With(...)`) is not permitted on Stream (use ChunkById
//     when batch preloading is needed over large result sets).
func (mq *ModelQuery[T]) Stream(ctx context.Context, fn func(item T) error) error {
	if mq.initErr != nil {
		return mq.initErr
	}
	if fn == nil {
		return &Error{Kind: KindConfig, Operation: "orm_stream", Message: "Stream callback fn must not be nil"}
	}
	if len(mq.preloads) > 0 {
		return &Error{
			Kind:      KindConfig,
			Operation: "orm_stream",
			Message:   "Stream() cannot execute batch With() preloads while holding an open cursor; use ChunkById() for bounded batch preloading",
		}
	}

	sel, chosenCols, isPartial, err := mq.buildSelectQuery(ctx, nil, false)
	if err != nil {
		return err
	}
	sqlStr, args, err := sel.Build(mq.exec.Dialect())
	if err != nil {
		return err
	}
	rows, err := mq.exec.Query(ctx, sqlStr, args...)
	if err != nil {
		return err
	}
	defer rows.Close()

	cols, err := rows.Columns()
	if err != nil {
		return WrapError("stream_columns", rows.dialect.Name(), rows.target, err)
	}

	fieldIndices := make([][]int, len(cols))
	for i, c := range cols {
		if cm, ok := mq.meta.colByName[c]; ok {
			fieldIndices[i] = cm.IndexPath
		} else if cm, ok := mq.meta.colByName[strings.ToLower(c)]; ok {
			fieldIndices[i] = cm.IndexPath
		} else if plan, pErr := getStructMappingPlan(mq.meta.modelType); pErr == nil {
			if fp, ok := plan.byColumn[c]; ok {
				fieldIndices[i] = fp.indexPath
			} else if fp, ok := plan.byLower[strings.ToLower(c)]; ok {
				fieldIndices[i] = fp.indexPath
			}
		}
	}

	var loadedSet map[string]bool
	if isPartial {
		loadedSet = make(map[string]bool, len(chosenCols))
		for _, c := range chosenCols {
			loadedSet[shortColumnName(c)] = true
		}
	}

	rawVals := make([]any, len(cols))
	scanPtrs := make([]any, len(cols))
	for i := range rawVals {
		scanPtrs[i] = &rawVals[i]
	}

	scanOpts := rows.scanOpts
	scanOpts.AllowUnmappedColumns = true

	for rows.Next() {
		if err := ctx.Err(); err != nil {
			_ = rows.Close()
			return WrapError("stream_context", rows.dialect.Name(), rows.target, err)
		}
		for i := range rawVals {
			rawVals[i] = nil
		}
		if err := rows.Scan(scanPtrs...); err != nil {
			_ = rows.Close()
			return WrapError("stream_scan", rows.dialect.Name(), rows.target, err)
		}

		var item T
		elem := reflect.ValueOf(&item).Elem()
		for i := range cols {
			path := fieldIndices[i]
			if path == nil {
				continue
			}
			fv := fieldByIndexMustAlloc(elem, path)
			if err := convertAssignStrict(fv, rawVals[i], scanOpts); err != nil {
				_ = rows.Close()
				return &Error{
					Kind:      KindMapping,
					Operation: "stream_scan_field",
					Message:   fmt.Sprintf("column %q into %s", cols[i], mq.meta.modelType),
					Cause:     err,
				}
			}
		}
		if isPartial {
			markStructPartialProjection(elem, mq.meta, loadedSet)
		}
		if !mq.withoutHooks {
			if h, ok := any(&item).(AfterFindHook); ok {
				if err := h.AfterFind(ctx, mq.exec); err != nil {
					_ = rows.Close()
					return err
				}
			}
		}

		if cbErr := fn(item); cbErr != nil {
			_ = rows.Close()
			if errors.Is(cbErr, ErrStopChunk) {
				return nil
			}
			return cbErr
		}
	}

	if err := rows.Err(); err != nil {
		return WrapError("stream_rows", rows.dialect.Name(), rows.target, err)
	}
	return rows.Close()
}
