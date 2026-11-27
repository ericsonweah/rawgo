package rawmongo

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"time"
)

// ValidateSafeScalar checks that val is a scalar value and does not contain a BSON document
// or map with $-prefixed operator keys (preventing NoSQL operator injection from untrusted inputs).
func ValidateSafeScalar(val any) error {
	if val == nil {
		return nil
	}
	switch v := val.(type) {
	case M:
		for k := range v {
			if strings.HasPrefix(k, "$") {
				return fmt.Errorf("%w: key %q", ErrUnsafeQueryOperator, k)
			}
		}
		return fmt.Errorf("%w: map value not allowed in scalar filter", ErrUnsafeQueryOperator)
	case map[string]any:
		for k := range v {
			if strings.HasPrefix(k, "$") {
				return fmt.Errorf("%w: key %q", ErrUnsafeQueryOperator, k)
			}
		}
		return fmt.Errorf("%w: map value not allowed in scalar filter", ErrUnsafeQueryOperator)
	case D:
		for _, el := range v {
			if strings.HasPrefix(el.Key, "$") {
				return fmt.Errorf("%w: key %q", ErrUnsafeQueryOperator, el.Key)
			}
		}
		return fmt.Errorf("%w: document value not allowed in scalar filter", ErrUnsafeQueryOperator)
	case Raw:
		if elems, err := v.Elements(); err == nil {
			for _, el := range elems {
				if strings.HasPrefix(el.Key(), "$") {
					return fmt.Errorf("%w: key %q", ErrUnsafeQueryOperator, el.Key())
				}
			}
		}
		return fmt.Errorf("%w: raw document not allowed in scalar filter", ErrUnsafeQueryOperator)
	}
	rv := reflect.ValueOf(val)
	for rv.Kind() == reflect.Pointer {
		if rv.IsNil() {
			return nil
		}
		rv = rv.Elem()
	}
	if rv.Kind() == reflect.Map {
		return fmt.Errorf("%w: map value not allowed in scalar filter", ErrUnsafeQueryOperator)
	}
	return nil
}

// Standalone filter expression constructors.
func Eq(field string, val any) D     { return D{{Key: field, Value: D{{Key: "$eq", Value: val}}}} }
func Ne(field string, val any) D     { return D{{Key: field, Value: D{{Key: "$ne", Value: val}}}} }
func Gt(field string, val any) D     { return D{{Key: field, Value: D{{Key: "$gt", Value: val}}}} }
func Gte(field string, val any) D    { return D{{Key: field, Value: D{{Key: "$gte", Value: val}}}} }
func Lt(field string, val any) D     { return D{{Key: field, Value: D{{Key: "$lt", Value: val}}}} }
func Lte(field string, val any) D    { return D{{Key: field, Value: D{{Key: "$lte", Value: val}}}} }
func Exists(field string, b bool) D  { return D{{Key: field, Value: D{{Key: "$exists", Value: b}}}} }
func ElemMatch(field string, f any) D { return D{{Key: field, Value: D{{Key: "$elemMatch", Value: f}}}} }

func In(field string, vals ...any) D {
	arr := make(A, len(vals))
	copy(arr, vals)
	return D{{Key: field, Value: D{{Key: "$in", Value: arr}}}}
}

func Nin(field string, vals ...any) D {
	arr := make(A, len(vals))
	copy(arr, vals)
	return D{{Key: field, Value: D{{Key: "$nin", Value: arr}}}}
}

func And(filters ...any) D {
	arr := make(A, len(filters))
	for i, f := range filters {
		if fb, ok := f.(*FilterBuilder); ok && fb != nil {
			arr[i] = fb.Build()
		} else {
			arr[i] = f
		}
	}
	return D{{Key: "$and", Value: arr}}
}

func Or(filters ...any) D {
	arr := make(A, len(filters))
	for i, f := range filters {
		if fb, ok := f.(*FilterBuilder); ok && fb != nil {
			arr[i] = fb.Build()
		} else {
			arr[i] = f
		}
	}
	return D{{Key: "$or", Value: arr}}
}

func Nor(filters ...any) D {
	arr := make(A, len(filters))
	for i, f := range filters {
		if fb, ok := f.(*FilterBuilder); ok && fb != nil {
			arr[i] = fb.Build()
		} else {
			arr[i] = f
		}
	}
	return D{{Key: "$nor", Value: arr}}
}

// FilterBuilder constructs composable, copy-on-write MongoDB filter documents.
type FilterBuilder struct {
	clauses D
	err     error
	inPlace bool
}

// NewFilter creates a new empty *FilterBuilder.
func NewFilter() *FilterBuilder {
	return &FilterBuilder{}
}

// Err returns any validation error encountered while building the filter (such as unsafe scalar input).
func (f *FilterBuilder) Err() error {
	if f == nil {
		return nil
	}
	return f.err
}

// Build returns the constructed BSON filter document D.
func (f *FilterBuilder) Build() D {
	if f == nil || len(f.clauses) == 0 {
		return D{}
	}
	return cloneBSONDoc(f.clauses)
}

// Clone returns a deep copy of f so subsequent mutations do not affect the original FilterBuilder.
func (f *FilterBuilder) Clone() *FilterBuilder {
	if f == nil {
		return NewFilter()
	}
	return &FilterBuilder{
		clauses: cloneBSONDoc(f.clauses),
		err:     f.err,
	}
}

func (f *FilterBuilder) writable() *FilterBuilder {
	if f == nil {
		return NewFilter()
	}
	if f.inPlace {
		return f
	}
	return f.Clone()
}

func cloneBSONDoc(d D) D {
	if len(d) == 0 {
		return nil
	}
	out := make(D, len(d))
	for i, el := range d {
		out[i] = E{Key: el.Key, Value: cloneBSONElemValue(el.Value)}
	}
	return out
}

func cloneBSONElemValue(v any) any {
	switch tv := v.(type) {
	case D:
		return cloneBSONDoc(tv)
	case A:
		if len(tv) == 0 {
			return A{}
		}
		arr := make(A, len(tv))
		for i, item := range tv {
			arr[i] = cloneBSONElemValue(item)
		}
		return arr
	case Raw:
		return tv.Clone()
	default:
		return v
	}
}

func (f *FilterBuilder) addOp(field, op string, val any) *FilterBuilder {
	next := f.writable()
	clonedVal := cloneBSONElemValue(val)
	for i := range next.clauses {
		if next.clauses[i].Key == field {
			if sub, ok := next.clauses[i].Value.(D); ok && len(sub) > 0 && strings.HasPrefix(sub[0].Key, "$") {
				sub.Set(op, clonedVal)
				next.clauses[i].Value = sub
				return next
			}
		}
	}
	next.clauses = append(next.clauses, E{Key: field, Value: D{{Key: op, Value: clonedVal}}})
	return next
}

// Eq adds a `$eq` filter on field.
func (f *FilterBuilder) Eq(field string, val any) *FilterBuilder {
	return f.addOp(field, "$eq", val)
}

// SafeEq validates that val is a safe scalar (rejecting operator maps/documents) and adds a `$eq` filter.
func (f *FilterBuilder) SafeEq(field string, val any) *FilterBuilder {
	if err := ValidateSafeScalar(val); err != nil {
		next := f.writable()
		if next.err == nil {
			next.err = err
		}
		return next
	}
	return f.addOp(field, "$eq", val)
}

func (f *FilterBuilder) Ne(field string, val any) *FilterBuilder  { return f.addOp(field, "$ne", val) }
func (f *FilterBuilder) Gt(field string, val any) *FilterBuilder  { return f.addOp(field, "$gt", val) }
func (f *FilterBuilder) Gte(field string, val any) *FilterBuilder { return f.addOp(field, "$gte", val) }
func (f *FilterBuilder) Lt(field string, val any) *FilterBuilder  { return f.addOp(field, "$lt", val) }
func (f *FilterBuilder) Lte(field string, val any) *FilterBuilder { return f.addOp(field, "$lte", val) }

func (f *FilterBuilder) Between(field string, min, max any) *FilterBuilder {
	return f.addOp(field, "$gte", min).addOp(field, "$lte", max)
}

func (f *FilterBuilder) In(field string, vals ...any) *FilterBuilder {
	arr := make(A, len(vals))
	copy(arr, vals)
	return f.addOp(field, "$in", arr)
}

func (f *FilterBuilder) Nin(field string, vals ...any) *FilterBuilder {
	arr := make(A, len(vals))
	copy(arr, vals)
	return f.addOp(field, "$nin", arr)
}

func (f *FilterBuilder) Exists(field string, exists bool) *FilterBuilder {
	return f.addOp(field, "$exists", exists)
}

func (f *FilterBuilder) TypeIs(field string, bsonType any) *FilterBuilder {
	return f.addOp(field, "$type", bsonType)
}

func (f *FilterBuilder) Regex(field, pattern, options string) *FilterBuilder {
	return f.addOp(field, "$regex", Regex{Pattern: pattern, Options: options})
}

func (f *FilterBuilder) All(field string, vals ...any) *FilterBuilder {
	arr := make(A, len(vals))
	copy(arr, vals)
	return f.addOp(field, "$all", arr)
}

func (f *FilterBuilder) ElemMatch(field string, subFilter any) *FilterBuilder {
	if fb, ok := subFilter.(*FilterBuilder); ok && fb != nil {
		subFilter = fb.Build()
	}
	return f.addOp(field, "$elemMatch", subFilter)
}

func (f *FilterBuilder) Size(field string, size int) *FilterBuilder {
	return f.addOp(field, "$size", int32(size))
}

func (f *FilterBuilder) Mod(field string, divisor, remainder int64) *FilterBuilder {
	return f.addOp(field, "$mod", A{divisor, remainder})
}

func (f *FilterBuilder) Text(search string, language ...string) *FilterBuilder {
	next := f.writable()
	spec := D{{Key: "$search", Value: search}}
	if len(language) > 0 && language[0] != "" {
		spec = append(spec, E{Key: "$language", Value: language[0]})
	}
	next.clauses = append(next.clauses, E{Key: "$text", Value: spec})
	return next
}

func (f *FilterBuilder) Expr(expr any) *FilterBuilder {
	next := f.writable()
	next.clauses = append(next.clauses, E{Key: "$expr", Value: cloneBSONElemValue(expr)})
	return next
}

func (f *FilterBuilder) GeoWithinCenterSphere(field string, lon, lat, radiusRadians float64) *FilterBuilder {
	return f.addOp(field, "$geoWithin", D{
		{Key: "$centerSphere", Value: A{A{lon, lat}, radiusRadians}},
	})
}

func (f *FilterBuilder) GeoNearSphere(field string, lon, lat, maxMeters float64) *FilterBuilder {
	nearSpec := D{
		{Key: "$geometry", Value: D{
			{Key: "type", Value: "Point"},
			{Key: "coordinates", Value: A{lon, lat}},
		}},
	}
	if maxMeters > 0 {
		nearSpec = append(nearSpec, E{Key: "$maxDistance", Value: maxMeters})
	}
	return f.addOp(field, "$nearSphere", nearSpec)
}

func (f *FilterBuilder) And(subFilters ...any) *FilterBuilder {
	next := f.writable()
	next.clauses = append(next.clauses, And(subFilters...)...)
	return next
}

func (f *FilterBuilder) Or(subFilters ...any) *FilterBuilder {
	next := f.writable()
	next.clauses = append(next.clauses, Or(subFilters...)...)
	return next
}

func (f *FilterBuilder) Nor(subFilters ...any) *FilterBuilder {
	next := f.writable()
	next.clauses = append(next.clauses, Nor(subFilters...)...)
	return next
}

func (f *FilterBuilder) Not(field string, opExpr any) *FilterBuilder {
	return f.addOp(field, "$not", opExpr)
}

func (f *FilterBuilder) Raw(elem E) *FilterBuilder {
	next := f.writable()
	next.clauses = append(next.clauses, E{Key: elem.Key, Value: cloneBSONElemValue(elem.Value)})
	return next
}

// UpdateBuilder constructs MongoDB update operator documents ($set, $unset, $inc, $push, etc.).
type UpdateBuilder struct {
	ops D
}

// NewUpdate creates a new *UpdateBuilder.
func NewUpdate() *UpdateBuilder {
	return &UpdateBuilder{}
}

func (u *UpdateBuilder) addToOperator(op, field string, val any) *UpdateBuilder {
	for i := range u.ops {
		if u.ops[i].Key == op {
			if sub, ok := u.ops[i].Value.(D); ok {
				sub.Set(field, val)
				u.ops[i].Value = sub
				return u
			}
		}
	}
	u.ops = append(u.ops, E{Key: op, Value: D{{Key: field, Value: val}}})
	return u
}

func (u *UpdateBuilder) Set(field string, val any) *UpdateBuilder {
	return u.addToOperator("$set", field, val)
}

func (u *UpdateBuilder) SetMap(fields M) *UpdateBuilder {
	for k, v := range fields {
		u.addToOperator("$set", k, v)
	}
	return u
}

func (u *UpdateBuilder) SetOnInsert(field string, val any) *UpdateBuilder {
	return u.addToOperator("$setOnInsert", field, val)
}

func (u *UpdateBuilder) Unset(fields ...string) *UpdateBuilder {
	for _, f := range fields {
		u.addToOperator("$unset", f, "")
	}
	return u
}

func (u *UpdateBuilder) Inc(field string, delta any) *UpdateBuilder {
	return u.addToOperator("$inc", field, delta)
}

func (u *UpdateBuilder) Mul(field string, factor any) *UpdateBuilder {
	return u.addToOperator("$mul", field, factor)
}

func (u *UpdateBuilder) Min(field string, val any) *UpdateBuilder {
	return u.addToOperator("$min", field, val)
}

func (u *UpdateBuilder) Max(field string, val any) *UpdateBuilder {
	return u.addToOperator("$max", field, val)
}

func (u *UpdateBuilder) Rename(oldField, newField string) *UpdateBuilder {
	return u.addToOperator("$rename", oldField, newField)
}

func (u *UpdateBuilder) CurrentDate(field string) *UpdateBuilder {
	return u.addToOperator("$currentDate", field, true)
}

func (u *UpdateBuilder) Push(field string, val any) *UpdateBuilder {
	return u.addToOperator("$push", field, val)
}

func (u *UpdateBuilder) PushEach(field string, vals []any, slice *int, sort any) *UpdateBuilder {
	arr := make(A, len(vals))
	copy(arr, vals)
	mod := D{{Key: "$each", Value: arr}}
	if slice != nil {
		mod = append(mod, E{Key: "$slice", Value: int32(*slice)})
	}
	if sort != nil {
		mod = append(mod, E{Key: "$sort", Value: sort})
	}
	return u.addToOperator("$push", field, mod)
}

func (u *UpdateBuilder) AddToSet(field string, val any) *UpdateBuilder {
	return u.addToOperator("$addToSet", field, val)
}

func (u *UpdateBuilder) AddToSetEach(field string, vals ...any) *UpdateBuilder {
	arr := make(A, len(vals))
	copy(arr, vals)
	return u.addToOperator("$addToSet", field, D{{Key: "$each", Value: arr}})
}

func (u *UpdateBuilder) PopFirst(field string) *UpdateBuilder {
	return u.addToOperator("$pop", field, int32(-1))
}

func (u *UpdateBuilder) PopLast(field string) *UpdateBuilder {
	return u.addToOperator("$pop", field, int32(1))
}

func (u *UpdateBuilder) Pull(field string, condition any) *UpdateBuilder {
	return u.addToOperator("$pull", field, condition)
}

func (u *UpdateBuilder) PullAll(field string, vals ...any) *UpdateBuilder {
	arr := make(A, len(vals))
	copy(arr, vals)
	return u.addToOperator("$pullAll", field, arr)
}

func (u *UpdateBuilder) Build() D {
	if u == nil || len(u.ops) == 0 {
		return D{}
	}
	return cloneBSONDoc(u.ops)
}

// Clone returns a deep copy of u so subsequent mutations do not affect the original UpdateBuilder.
func (u *UpdateBuilder) Clone() *UpdateBuilder {
	if u == nil {
		return NewUpdate()
	}
	return &UpdateBuilder{
		ops: cloneBSONDoc(u.ops),
	}
}

// PageResult holds an offset-paginated slice of typed models T and pagination metadata.
type PageResult[T any] struct {
	Items      []T   `json:"items"`
	Total      int64 `json:"total"`
	Page       int   `json:"page"`
	PerPage    int   `json:"per_page"`
	TotalPages int   `json:"total_pages"`
	HasNext    bool  `json:"has_next"`
	HasPrev    bool  `json:"has_prev"`
}

// CursorPageResult holds a keyset/cursor-paginated slice of typed models T.
type CursorPageResult[T any] struct {
	Items      []T  `json:"items"`
	NextCursor any  `json:"next_cursor,omitempty"`
	HasMore    bool `json:"has_more"`
}

// Scope is a reusable query transformation function for ModelQuery[T].
type Scope[T any] func(q *ModelQuery[T]) *ModelQuery[T]

// Repository provides a reusable, domain-friendly generic repository for model T.
type Repository[T any] struct {
	db       *Database
	collName string
}

// NewRepository creates a new Repository[T] bound to db.
func NewRepository[T any](db *Database, customCollection ...string) *Repository[T] {
	var zero T
	coll := "documents"
	if meta, err := inspectModelMeta(reflect.TypeOf(zero)); err == nil && meta != nil {
		coll = meta.CollectionName
	}
	if len(customCollection) > 0 && strings.TrimSpace(customCollection[0]) != "" {
		coll = strings.TrimSpace(customCollection[0])
	}
	return &Repository[T]{db: db, collName: coll}
}

// Query starts a new fluent *ModelQuery[T] from the repository.
func (r *Repository[T]) Query() *ModelQuery[T] {
	return Model[T](r.db).Collection(r.collName)
}

func (r *Repository[T]) Collection() *Collection {
	return r.db.Collection(r.collName)
}

func (r *Repository[T]) Create(ctx context.Context, model *T) error {
	return r.Query().Create(ctx, model)
}

func (r *Repository[T]) CreateMany(ctx context.Context, models []*T) (*InsertManyResult, error) {
	return r.Query().CreateMany(ctx, models)
}

func (r *Repository[T]) FindByID(ctx context.Context, id any) (*T, error) {
	return r.Query().FindByID(ctx, id)
}

func (r *Repository[T]) Save(ctx context.Context, model *T) error {
	return r.Query().Save(ctx, model)
}

func (r *Repository[T]) Update(ctx context.Context, model *T) error {
	return r.Query().Update(ctx, model)
}

func (r *Repository[T]) UpdateChanges(ctx context.Context, tracker *ChangeTracker[T], model *T) (*UpdateResult, error) {
	return r.Query().UpdateChanges(ctx, tracker, model)
}

func (r *Repository[T]) Delete(ctx context.Context, model *T) error {
	return r.Query().Delete(ctx, model)
}

// ModelQuery provides an expressive, chainable, copy-on-write MongoDB query builder and ORM executor for struct T.
type ModelQuery[T any] struct {
	db                *Database
	meta              *modelMeta
	collName          string
	filter            *FilterBuilder
	orGroups          []A
	projection        D
	sort              D
	limit             int64
	skip              int64
	hint              any
	collation         *Collation
	withTrashed       bool
	onlyTrashed       bool
	tenantField       string
	tenantID          any
	hasTenant         bool
	allowUnrestricted bool
	preloadBatchSize  int
	session           *Session
	preloads          []string
	lookups           []string
	err               error
}

// Model creates a new *ModelQuery[T] bound to db.
func Model[T any](db *Database) *ModelQuery[T] {
	var zero T
	meta, err := inspectModelMeta(reflect.TypeOf(zero))
	coll := "documents"
	if err == nil && meta != nil {
		coll = meta.CollectionName
	}
	return &ModelQuery[T]{
		db:       db,
		meta:     meta,
		collName: coll,
		filter:   NewFilter(),
		err:      err,
	}
}

func (mq *ModelQuery[T]) clone() *ModelQuery[T] {
	return mq.Clone()
}

// Clone returns an isolated deep copy of mq so branching or reusing a base ModelQuery[T]
// never leaks filter, sort, limit, skip, projection, tenant, soft-delete, or preload state across branches.
func (mq *ModelQuery[T]) Clone() *ModelQuery[T] {
	if mq == nil {
		return &ModelQuery[T]{filter: NewFilter()}
	}
	var collCopy *Collation
	if mq.collation != nil {
		cp := *mq.collation
		collCopy = &cp
	}
	var preloadsCopy []string
	if len(mq.preloads) > 0 {
		preloadsCopy = make([]string, len(mq.preloads))
		copy(preloadsCopy, mq.preloads)
	}
	var lookupsCopy []string
	if len(mq.lookups) > 0 {
		lookupsCopy = make([]string, len(mq.lookups))
		copy(lookupsCopy, mq.lookups)
	}
	var orGroupsCopy []A
	if len(mq.orGroups) > 0 {
		orGroupsCopy = make([]A, len(mq.orGroups))
		for i, grp := range mq.orGroups {
			if cloned, ok := cloneBSONElemValue(grp).(A); ok {
				orGroupsCopy[i] = cloned
			}
		}
	}
	return &ModelQuery[T]{
		db:                mq.db,
		meta:              mq.meta,
		collName:          mq.collName,
		filter:            mq.filter.Clone(),
		orGroups:          orGroupsCopy,
		projection:        cloneBSONDoc(mq.projection),
		sort:              cloneBSONDoc(mq.sort),
		limit:             mq.limit,
		skip:              mq.skip,
		hint:              cloneBSONElemValue(mq.hint),
		collation:         collCopy,
		withTrashed:       mq.withTrashed,
		onlyTrashed:       mq.onlyTrashed,
		tenantField:       mq.tenantField,
		tenantID:          cloneBSONElemValue(mq.tenantID),
		hasTenant:         mq.hasTenant,
		allowUnrestricted: mq.allowUnrestricted,
		preloadBatchSize:  mq.preloadBatchSize,
		session:           mq.session,
		preloads:          preloadsCopy,
		lookups:           lookupsCopy,
		err:               mq.err,
	}
}

// Collection overrides the target MongoDB collection name for this query.
func (mq *ModelQuery[T]) Collection(name string) *ModelQuery[T] {
	next := mq.Clone()
	if clean := strings.TrimSpace(name); clean != "" {
		next.collName = clean
	}
	return next
}

// Scopes applies one or more reusable Scope[T] functions to a cloned query.
func (mq *ModelQuery[T]) Scopes(scopes ...Scope[T]) *ModelQuery[T] {
	cur := mq.Clone()
	for _, s := range scopes {
		if s != nil {
			cur = s(cur)
		}
	}
	return cur
}

// ForTenant scopes the query and writes strictly to tenantID on field, ensuring user OrWhere
// branches or conflicting predicates cannot escape tenant isolation.
func (mq *ModelQuery[T]) ForTenant(field string, tenantID any) *ModelQuery[T] {
	next := mq.Clone()
	clean := strings.TrimSpace(field)
	if clean == "" {
		if next.err == nil {
			next.err = fmt.Errorf("%w: ForTenant requires a non-empty field name", ErrModelValidation)
		}
		return next
	}
	if err := ValidateSafeScalar(tenantID); err != nil {
		if next.err == nil {
			next.err = err
		}
		return next
	}
	next.tenantField = next.resolveFieldName(clean)
	next.tenantID = cloneBSONElemValue(tenantID)
	next.hasTenant = true
	return next
}

// AllowUnrestricted explicitly opts in to executing a bulk write or delete without a user filter.
func (mq *ModelQuery[T]) AllowUnrestricted() *ModelQuery[T] {
	next := mq.Clone()
	next.allowUnrestricted = true
	return next
}

// WithSession binds all operations on the returned ModelQuery[T] (reads, writes, and preloads)
// to sess for causal consistency and multi-document transactions.
func (mq *ModelQuery[T]) WithSession(sess *Session) *ModelQuery[T] {
	next := mq.Clone()
	next.session = sess
	return next
}

// PreloadBatchSize configures the maximum number of keys per `$in` batch when eager-loading relationships.
func (mq *ModelQuery[T]) PreloadBatchSize(size int) *ModelQuery[T] {
	next := mq.Clone()
	next.preloadBatchSize = size
	return next
}

func (mq *ModelQuery[T]) effectiveContext(ctx context.Context) context.Context {
	if mq != nil && mq.session != nil && SessionFromContext(ctx) != mq.session {
		return WithSession(ctx, mq.session)
	}
	return ctx
}

func (mq *ModelQuery[T]) activeSession(ctx context.Context) *Session {
	if mq != nil && mq.session != nil {
		return mq.session
	}
	return SessionFromContext(ctx)
}

// With registers relationship names for batch eager-loading (HasOne, HasMany, BelongsTo, ManyToMany).
func (mq *ModelQuery[T]) With(relations ...string) *ModelQuery[T] {
	next := mq.Clone()
	for _, r := range relations {
		for _, part := range strings.Split(r, ",") {
			if clean := strings.TrimSpace(part); clean != "" {
				next.preloads = append(next.preloads, clean)
			}
		}
	}
	return next
}

// WithLookup registers relationship names to join on the MongoDB server via aggregation $lookup stages.
func (mq *ModelQuery[T]) WithLookup(relations ...string) *ModelQuery[T] {
	next := mq.Clone()
	for _, r := range relations {
		for _, part := range strings.Split(r, ",") {
			if clean := strings.TrimSpace(part); clean != "" {
				next.lookups = append(next.lookups, clean)
			}
		}
	}
	return next
}

// WithTrashed includes soft-deleted documents in query results and eager-loaded relationships.
func (mq *ModelQuery[T]) WithTrashed() *ModelQuery[T] {
	next := mq.Clone()
	next.withTrashed = true
	next.onlyTrashed = false
	return next
}

// OnlyTrashed restricts query results to soft-deleted documents only.
func (mq *ModelQuery[T]) OnlyTrashed() *ModelQuery[T] {
	next := mq.Clone()
	next.onlyTrashed = true
	next.withTrashed = true
	return next
}

func (mq *ModelQuery[T]) resolveFieldName(field string) string {
	if mq.meta == nil {
		return field
	}
	if strings.EqualFold(field, "id") && mq.meta.PrimaryField != nil {
		return mq.meta.PrimaryField.BSONName
	}
	if fm, ok := mq.meta.ByBSONName[field]; ok {
		return fm.BSONName
	}
	if fm, ok := mq.meta.ByStructName[field]; ok {
		return fm.BSONName
	}
	if fm, ok := mq.meta.ByStructName[strings.ToLower(field)]; ok {
		return fm.BSONName
	}
	return field
}

func (mq *ModelQuery[T]) resolveFilterDocFields(d D) D {
	if len(d) == 0 {
		return D{}
	}
	out := make(D, len(d))
	for i, el := range d {
		k := el.Key
		v := cloneBSONElemValue(el.Value)
		if strings.HasPrefix(k, "$") {
			if arr, ok := v.(A); ok && (k == "$and" || k == "$or" || k == "$nor") {
				resolvedArr := make(A, len(arr))
				for j, item := range arr {
					if subD, isD := item.(D); isD {
						resolvedArr[j] = mq.resolveFilterDocFields(subD)
					} else {
						resolvedArr[j] = item
					}
				}
				v = resolvedArr
			}
		} else {
			k = mq.resolveFieldName(k)
		}
		out[i] = E{Key: k, Value: v}
	}
	return out
}

// WhereEq adds an equality filter on field.
func (mq *ModelQuery[T]) WhereEq(field string, val any) *ModelQuery[T] {
	next := mq.Clone()
	next.filter = next.filter.Eq(next.resolveFieldName(field), val)
	return next
}

// WhereSafeEq validates that val is a safe scalar (preventing NoSQL operator injection) and adds a $eq filter.
func (mq *ModelQuery[T]) WhereSafeEq(field string, val any) *ModelQuery[T] {
	next := mq.Clone()
	next.filter = next.filter.SafeEq(next.resolveFieldName(field), val)
	if next.filter.Err() != nil && next.err == nil {
		next.err = next.filter.Err()
	}
	return next
}

// Where adds a comparison filter supporting "=", "==", "!=", "<>", ">", ">=", "<", "<=",
// "IN", "NIN", "NOT IN", "EXISTS", and "REGEX".
func (mq *ModelQuery[T]) Where(field, operator string, val any) *ModelQuery[T] {
	next := mq.Clone()
	f := next.resolveFieldName(field)
	switch strings.ToUpper(strings.TrimSpace(operator)) {
	case "=", "==", "$EQ":
		next.filter = next.filter.Eq(f, val)
	case "!=", "<>", "$NE":
		next.filter = next.filter.Ne(f, val)
	case ">", "$GT":
		next.filter = next.filter.Gt(f, val)
	case ">=", "$GTE":
		next.filter = next.filter.Gte(f, val)
	case "<", "$LT":
		next.filter = next.filter.Lt(f, val)
	case "<=", "$LTE":
		next.filter = next.filter.Lte(f, val)
	case "IN", "$IN":
		next.filter = next.filter.In(f, flattenWhereSlice(val)...)
	case "NIN", "NOT IN", "$NIN":
		next.filter = next.filter.Nin(f, flattenWhereSlice(val)...)
	case "EXISTS", "$EXISTS":
		b, _ := val.(bool)
		next.filter = next.filter.Exists(f, b)
	case "REGEX", "$REGEX":
		next.filter = next.filter.Regex(f, fmt.Sprint(val), "")
	default:
		next.err = fmt.Errorf("rawmongo: unsupported Where operator %q", operator)
	}
	return next
}

func flattenWhereSlice(val any) []any {
	if val == nil {
		return nil
	}
	if s, ok := val.([]any); ok {
		return s
	}
	rv := reflect.ValueOf(val)
	if rv.Kind() == reflect.Slice || rv.Kind() == reflect.Array {
		out := make([]any, rv.Len())
		for i := 0; i < rv.Len(); i++ {
			out[i] = rv.Index(i).Interface()
		}
		return out
	}
	return []any{val}
}

// WhereIn filters documents where field's value is in vals.
func (mq *ModelQuery[T]) WhereIn(field string, vals ...any) *ModelQuery[T] {
	next := mq.Clone()
	next.filter = next.filter.In(next.resolveFieldName(field), vals...)
	return next
}

// WhereNotIn filters documents where field's value is not in vals.
func (mq *ModelQuery[T]) WhereNotIn(field string, vals ...any) *ModelQuery[T] {
	next := mq.Clone()
	next.filter = next.filter.Nin(next.resolveFieldName(field), vals...)
	return next
}

// WhereBetween filters documents where field is between min and max (inclusive).
func (mq *ModelQuery[T]) WhereBetween(field string, min, max any) *ModelQuery[T] {
	next := mq.Clone()
	next.filter = next.filter.Between(next.resolveFieldName(field), min, max)
	return next
}

// WhereNull filters documents where field is null or does not exist.
func (mq *ModelQuery[T]) WhereNull(field string) *ModelQuery[T] {
	next := mq.Clone()
	f := next.resolveFieldName(field)
	next.filter = next.filter.Raw(E{Key: f, Value: Null{}})
	return next
}

// WhereNotNull filters documents where field exists and is not null.
func (mq *ModelQuery[T]) WhereNotNull(field string) *ModelQuery[T] {
	next := mq.Clone()
	f := next.resolveFieldName(field)
	next.filter = next.filter.Ne(f, Null{})
	return next
}

// WhereExists filters documents by field existence.
func (mq *ModelQuery[T]) WhereExists(field string, exists bool) *ModelQuery[T] {
	next := mq.Clone()
	next.filter = next.filter.Exists(next.resolveFieldName(field), exists)
	return next
}

// WhereRegex filters documents matching a regular expression.
func (mq *ModelQuery[T]) WhereRegex(field, pattern, options string) *ModelQuery[T] {
	next := mq.Clone()
	next.filter = next.filter.Regex(next.resolveFieldName(field), pattern, options)
	return next
}

// WhereElemMatch filters array field elements matching subFilter.
func (mq *ModelQuery[T]) WhereElemMatch(field string, subFilter any) *ModelQuery[T] {
	next := mq.Clone()
	next.filter = next.filter.ElemMatch(next.resolveFieldName(field), subFilter)
	return next
}

// WhereFilter appends raw BSON filter elements or a *FilterBuilder to the query.
func (mq *ModelQuery[T]) WhereFilter(f any) *ModelQuery[T] {
	next := mq.Clone()
	switch v := f.(type) {
	case *FilterBuilder:
		if v != nil {
			if v.Err() != nil && next.err == nil {
				next.err = v.Err()
			}
			for _, el := range next.resolveFilterDocFields(v.Build()) {
				next.filter = next.filter.Raw(el)
			}
		}
	case FilterBuilder:
		if v.Err() != nil && next.err == nil {
			next.err = v.Err()
		}
		for _, el := range next.resolveFilterDocFields(v.Build()) {
			next.filter = next.filter.Raw(el)
		}
	case D:
		for _, el := range next.resolveFilterDocFields(v) {
			next.filter = next.filter.Raw(el)
		}
	case M:
		for k, val := range v {
			rk := k
			if !strings.HasPrefix(rk, "$") {
				rk = next.resolveFieldName(rk)
			}
			next.filter = next.filter.Raw(E{Key: rk, Value: cloneBSONElemValue(val)})
		}
	}
	return next
}

// OrWhere adds a parenthesized $or group constructed by branches, isolated inside $and so
// no branch can bypass ForTenant or soft-delete guards.
func (mq *ModelQuery[T]) OrWhere(branches ...func(*FilterBuilder)) *ModelQuery[T] {
	next := mq.Clone()
	var grp A
	for _, fn := range branches {
		if fn != nil {
			fb := &FilterBuilder{inPlace: true}
			fn(fb)
			if fb.Err() != nil && next.err == nil {
				next.err = fb.Err()
			}
			built := next.resolveFilterDocFields(fb.Build())
			if len(built) > 0 {
				grp = append(grp, built)
			}
		}
	}
	if len(grp) > 0 {
		next.orGroups = append(next.orGroups, grp)
	}
	return next
}

// Select specifies fields to include in the query projection.
func (mq *ModelQuery[T]) Select(fields ...string) *ModelQuery[T] {
	next := mq.Clone()
	for _, f := range fields {
		next.projection.Set(next.resolveFieldName(f), int32(1))
	}
	return next
}

// Omit specifies fields to exclude in the query projection.
func (mq *ModelQuery[T]) Omit(fields ...string) *ModelQuery[T] {
	next := mq.Clone()
	for _, f := range fields {
		next.projection.Set(next.resolveFieldName(f), int32(0))
	}
	return next
}

// OrderBy appends a sort clause on field.
func (mq *ModelQuery[T]) OrderBy(field string, desc bool) *ModelQuery[T] {
	next := mq.Clone()
	dir := int32(1)
	if desc {
		dir = -1
	}
	next.sort.Set(next.resolveFieldName(field), dir)
	return next
}

func (mq *ModelQuery[T]) OrderByAsc(field string) *ModelQuery[T]  { return mq.OrderBy(field, false) }
func (mq *ModelQuery[T]) OrderByDesc(field string) *ModelQuery[T] { return mq.OrderBy(field, true) }

// Limit caps the maximum number of documents returned.
func (mq *ModelQuery[T]) Limit(n int64) *ModelQuery[T] {
	next := mq.Clone()
	next.limit = n
	return next
}

// Skip (alias Offset) skips the first n matching documents.
func (mq *ModelQuery[T]) Skip(n int64) *ModelQuery[T] {
	next := mq.Clone()
	next.skip = n
	return next
}

func (mq *ModelQuery[T]) Offset(n int64) *ModelQuery[T] {
	next := mq.Clone()
	next.skip = n
	return next
}

// Hint sets the index hint for the query.
func (mq *ModelQuery[T]) Hint(hint any) *ModelQuery[T] {
	next := mq.Clone()
	next.hint = cloneBSONElemValue(hint)
	return next
}

// Collation sets the Collation for the query.
func (mq *ModelQuery[T]) Collation(coll *Collation) *ModelQuery[T] {
	next := mq.Clone()
	if coll != nil {
		cp := *coll
		next.collation = &cp
	} else {
		next.collation = nil
	}
	return next
}

func (mq *ModelQuery[T]) hasExplicitFilter() bool {
	if mq == nil {
		return false
	}
	return (mq.filter != nil && len(mq.filter.clauses) > 0) ||
		len(mq.orGroups) > 0 ||
		mq.hasTenant ||
		mq.onlyTrashed
}

func (mq *ModelQuery[T]) ensureWriteRestricted() error {
	if mq != nil && !mq.allowUnrestricted && !mq.hasExplicitFilter() {
		return ErrUnsafeUnrestrictedWrite
	}
	return nil
}

func docNeedsAndEnvelope(userDoc D, tenantField, sdField string) bool {
	for _, el := range userDoc {
		switch el.Key {
		case "$or", "$nor", "$and":
			return true
		}
		if tenantField != "" && el.Key == tenantField {
			return true
		}
		if sdField != "" && el.Key == sdField {
			return true
		}
	}
	return false
}

func (mq *ModelQuery[T]) buildEffectiveFilter() (D, error) {
	if mq.err != nil {
		return nil, mq.err
	}
	if mq.filter.Err() != nil {
		return nil, mq.filter.Err()
	}
	userDoc := mq.filter.Build()

	var tenantGuard D
	if mq.hasTenant {
		tenantGuard = D{{Key: mq.tenantField, Value: D{{Key: "$eq", Value: cloneBSONElemValue(mq.tenantID)}}}}
	}

	var sdField string
	var sdGuard D
	if mq.meta != nil && mq.meta.SoftDeleteField != nil {
		sdField = mq.meta.SoftDeleteField.BSONName
		if mq.onlyTrashed {
			sdGuard = D{{Key: sdField, Value: D{{Key: "$ne", Value: Null{}}, {Key: "$exists", Value: true}}}}
		} else if !mq.withTrashed {
			sdGuard = D{{Key: sdField, Value: Null{}}}
		}
	}

	if len(mq.orGroups) > 0 || docNeedsAndEnvelope(userDoc, mq.tenantField, sdField) {
		var andClauses A
		if len(tenantGuard) > 0 {
			andClauses = append(andClauses, tenantGuard)
		}
		if len(sdGuard) > 0 {
			andClauses = append(andClauses, sdGuard)
		}
		if len(userDoc) > 0 {
			andClauses = append(andClauses, userDoc)
		}
		for _, grp := range mq.orGroups {
			andClauses = append(andClauses, D{{Key: "$or", Value: cloneBSONElemValue(grp)}})
		}
		if len(andClauses) == 0 {
			return D{}, nil
		}
		if len(andClauses) == 1 {
			if single, ok := andClauses[0].(D); ok {
				return single, nil
			}
		}
		return D{{Key: "$and", Value: andClauses}}, nil
	}

	var out D
	if len(tenantGuard) > 0 {
		out = append(out, tenantGuard...)
	}
	if len(userDoc) > 0 {
		out = append(out, userDoc...)
	}
	if len(sdGuard) > 0 {
		out = append(out, sdGuard...)
	}
	return out, nil
}

func (mq *ModelQuery[T]) runObservers(ctx context.Context, stage string, model *T) error {
	if mq.db == nil || mq.db.client == nil || mq.meta == nil {
		return nil
	}
	mq.db.client.observersMu.RLock()
	list := mq.db.client.observers[mq.meta.CollectionName]
	mq.db.client.observersMu.RUnlock()
	for _, rawObs := range list {
		obs, ok := rawObs.(ModelObserver[T])
		if !ok {
			continue
		}
		var err error
		switch stage {
		case "BeforeCreate":
			if obs.BeforeCreate != nil {
				err = obs.BeforeCreate(ctx, model)
			}
		case "AfterCreate":
			if obs.AfterCreate != nil {
				err = obs.AfterCreate(ctx, model)
			}
		case "AfterCommitCreate":
			if obs.AfterCommitCreate != nil {
				err = obs.AfterCommitCreate(ctx, model)
			}
		case "BeforeUpdate":
			if obs.BeforeUpdate != nil {
				err = obs.BeforeUpdate(ctx, model)
			}
		case "AfterUpdate":
			if obs.AfterUpdate != nil {
				err = obs.AfterUpdate(ctx, model)
			}
		case "AfterCommitUpdate":
			if obs.AfterCommitUpdate != nil {
				err = obs.AfterCommitUpdate(ctx, model)
			}
		case "BeforeSave":
			if obs.BeforeSave != nil {
				err = obs.BeforeSave(ctx, model)
			}
		case "AfterSave":
			if obs.AfterSave != nil {
				err = obs.AfterSave(ctx, model)
			}
		case "AfterCommitSave":
			if obs.AfterCommitSave != nil {
				err = obs.AfterCommitSave(ctx, model)
			}
		case "BeforeDelete":
			if obs.BeforeDelete != nil {
				err = obs.BeforeDelete(ctx, model)
			}
		case "AfterDelete":
			if obs.AfterDelete != nil {
				err = obs.AfterDelete(ctx, model)
			}
		case "AfterCommitDelete":
			if obs.AfterCommitDelete != nil {
				err = obs.AfterCommitDelete(ctx, model)
			}
		case "AfterFind":
			if obs.AfterFind != nil {
				err = obs.AfterFind(ctx, model)
			}
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func (mq *ModelQuery[T]) invokeAfterCommit(ctx context.Context, model *T, kind string) error {
	if model == nil {
		return nil
	}
	switch kind {
	case "create":
		if h, ok := any(model).(AfterCommitCreateHook); ok {
			if err := h.AfterCommitCreate(ctx); err != nil {
				return err
			}
		}
		if err := mq.runObservers(ctx, "AfterCommitCreate", model); err != nil {
			return err
		}
		if h, ok := any(model).(AfterCommitSaveHook); ok {
			if err := h.AfterCommitSave(ctx); err != nil {
				return err
			}
		}
		return mq.runObservers(ctx, "AfterCommitSave", model)
	case "update":
		if h, ok := any(model).(AfterCommitUpdateHook); ok {
			if err := h.AfterCommitUpdate(ctx); err != nil {
				return err
			}
		}
		if err := mq.runObservers(ctx, "AfterCommitUpdate", model); err != nil {
			return err
		}
		if h, ok := any(model).(AfterCommitSaveHook); ok {
			if err := h.AfterCommitSave(ctx); err != nil {
				return err
			}
		}
		return mq.runObservers(ctx, "AfterCommitSave", model)
	case "delete":
		if h, ok := any(model).(AfterCommitDeleteHook); ok {
			if err := h.AfterCommitDelete(ctx); err != nil {
				return err
			}
		}
		return mq.runObservers(ctx, "AfterCommitDelete", model)
	default:
		return nil
	}
}

func (mq *ModelQuery[T]) scheduleAfterCommit(ctx context.Context, model *T, kind string) error {
	sess := mq.activeSession(ctx)
	if sess != nil && sess.InTransaction() {
		sess.OnAfterCommit(func() {
			_ = mq.invokeAfterCommit(ctx, model, kind)
		})
		return nil
	}
	return mq.invokeAfterCommit(ctx, model, kind)
}

func (mq *ModelQuery[T]) pkWriteFilter(pk any) D {
	pkName := "_id"
	if mq.meta != nil && mq.meta.PrimaryField != nil {
		pkName = mq.meta.PrimaryField.BSONName
	}
	f := D{{Key: pkName, Value: pk}}
	if mq.hasTenant {
		f = append(f, E{Key: mq.tenantField, Value: cloneBSONElemValue(mq.tenantID)})
	}
	return f
}

// Create validates and inserts a new model into the collection, running lifecycle hooks and observers.
func (mq *ModelQuery[T]) Create(ctx context.Context, model *T) error {
	if mq.err != nil {
		return mq.err
	}
	if model == nil || mq.meta == nil {
		return ErrNilDecodeTarget
	}
	ctx = mq.effectiveContext(ctx)
	if h, ok := any(model).(BeforeSaveHook); ok {
		if err := h.BeforeSave(ctx); err != nil {
			return err
		}
	}
	if err := mq.runObservers(ctx, "BeforeSave", model); err != nil {
		return err
	}
	if h, ok := any(model).(BeforeCreateHook); ok {
		if err := h.BeforeCreate(ctx); err != nil {
			return err
		}
	}
	if err := mq.runObservers(ctx, "BeforeCreate", model); err != nil {
		return err
	}

	rv := reflect.ValueOf(model).Elem()
	prepareModelForSave(rv, mq.meta, true)
	if err := validateModelInstance(ctx, model, rv, mq.meta); err != nil {
		return err
	}

	res, err := mq.db.Collection(mq.collName).InsertOne(ctx, model)
	if err != nil {
		return err
	}
	if mq.meta.PrimaryField != nil && res != nil && res.InsertedID != nil {
		fv := fieldByIndexAlloc(rv, mq.meta.PrimaryField.Index)
		if fv.CanSet() && fv.IsZero() {
			rID := reflect.ValueOf(res.InsertedID)
			if rID.Type().AssignableTo(fv.Type()) {
				fv.Set(rID)
			}
		}
	}
	mq.clearProjectionStateForModel(model)

	if h, ok := any(model).(AfterCreateHook); ok {
		if err := h.AfterCreate(ctx); err != nil {
			return err
		}
	}
	if err := mq.runObservers(ctx, "AfterCreate", model); err != nil {
		return err
	}
	if h, ok := any(model).(AfterSaveHook); ok {
		if err := h.AfterSave(ctx); err != nil {
			return err
		}
	}
	if err := mq.runObservers(ctx, "AfterSave", model); err != nil {
		return err
	}
	return mq.scheduleAfterCommit(ctx, model, "create")
}

// CreateMany validates and inserts multiple models in a batch.
func (mq *ModelQuery[T]) CreateMany(ctx context.Context, models []*T) (*InsertManyResult, error) {
	if mq.err != nil {
		return nil, mq.err
	}
	if len(models) == 0 {
		return &InsertManyResult{}, nil
	}
	ctx = mq.effectiveContext(ctx)
	docs := make([]any, len(models))
	for i, model := range models {
		if model == nil {
			return nil, ErrNilDecodeTarget
		}
		if h, ok := any(model).(BeforeSaveHook); ok {
			if err := h.BeforeSave(ctx); err != nil {
				return nil, err
			}
		}
		if err := mq.runObservers(ctx, "BeforeSave", model); err != nil {
			return nil, err
		}
		if h, ok := any(model).(BeforeCreateHook); ok {
			if err := h.BeforeCreate(ctx); err != nil {
				return nil, err
			}
		}
		if err := mq.runObservers(ctx, "BeforeCreate", model); err != nil {
			return nil, err
		}
		rv := reflect.ValueOf(model).Elem()
		prepareModelForSave(rv, mq.meta, true)
		if err := validateModelInstance(ctx, model, rv, mq.meta); err != nil {
			return nil, err
		}
		docs[i] = model
	}

	res, err := mq.db.Collection(mq.collName).InsertMany(ctx, docs)
	if err != nil {
		return res, err
	}

	for i, model := range models {
		if mq.meta != nil && mq.meta.PrimaryField != nil && res != nil && i < len(res.InsertedIDs) && res.InsertedIDs[i] != nil {
			rv := reflect.ValueOf(model).Elem()
			fv := fieldByIndexAlloc(rv, mq.meta.PrimaryField.Index)
			if fv.CanSet() && fv.IsZero() {
				rID := reflect.ValueOf(res.InsertedIDs[i])
				if rID.Type().AssignableTo(fv.Type()) {
					fv.Set(rID)
				}
			}
		}
		mq.clearProjectionStateForModel(model)
		if h, ok := any(model).(AfterCreateHook); ok {
			if err := h.AfterCreate(ctx); err != nil {
				return res, err
			}
		}
		if err := mq.runObservers(ctx, "AfterCreate", model); err != nil {
			return res, err
		}
		if h, ok := any(model).(AfterSaveHook); ok {
			if err := h.AfterSave(ctx); err != nil {
				return res, err
			}
		}
		if err := mq.runObservers(ctx, "AfterSave", model); err != nil {
			return res, err
		}
		if err := mq.scheduleAfterCommit(ctx, model, "create"); err != nil {
			return res, err
		}
	}
	return res, nil
}

// Replace validates and replaces an existing model document by its primary key (`_id`).
// Full-document replacement is rejected with ErrPartialModelWrite if the model was hydrated via Select or Omit.
func (mq *ModelQuery[T]) Replace(ctx context.Context, model *T) error {
	return mq.Update(ctx, model)
}

// Update validates and replaces an existing model by its primary key (`_id`).
func (mq *ModelQuery[T]) Update(ctx context.Context, model *T) error {
	if mq.err != nil {
		return mq.err
	}
	if mq.isPartialProjection() {
		return ErrPartialModelWrite
	}
	if model == nil || mq.meta == nil || mq.meta.PrimaryField == nil {
		return ErrNilDecodeTarget
	}
	ctx = mq.effectiveContext(ctx)
	rv := reflect.ValueOf(model).Elem()
	pkVal, ok := fieldByIndexRead(rv, mq.meta.PrimaryField.Index)
	if !ok || pkVal.IsZero() {
		return fmt.Errorf("%w: primary key %s is empty on Update", ErrModelValidation, mq.meta.PrimaryField.StructFieldName)
	}
	if mq.isModelMarkedPartial(pkVal.Interface()) {
		return ErrPartialModelWrite
	}

	if h, ok := any(model).(BeforeSaveHook); ok {
		if err := h.BeforeSave(ctx); err != nil {
			return err
		}
	}
	if err := mq.runObservers(ctx, "BeforeSave", model); err != nil {
		return err
	}
	if h, ok := any(model).(BeforeUpdateHook); ok {
		if err := h.BeforeUpdate(ctx); err != nil {
			return err
		}
	}
	if err := mq.runObservers(ctx, "BeforeUpdate", model); err != nil {
		return err
	}

	prepareModelForSave(rv, mq.meta, false)
	if err := validateModelInstance(ctx, model, rv, mq.meta); err != nil {
		return err
	}

	ur, err := mq.db.Collection(mq.collName).ReplaceOne(
		ctx,
		mq.pkWriteFilter(pkVal.Interface()),
		model,
	)
	if err != nil {
		return err
	}
	if ur.MatchedCount == 0 {
		return ErrNoDocuments
	}

	if h, ok := any(model).(AfterUpdateHook); ok {
		if err := h.AfterUpdate(ctx); err != nil {
			return err
		}
	}
	if err := mq.runObservers(ctx, "AfterUpdate", model); err != nil {
		return err
	}
	if h, ok := any(model).(AfterSaveHook); ok {
		if err := h.AfterSave(ctx); err != nil {
			return err
		}
	}
	if err := mq.runObservers(ctx, "AfterSave", model); err != nil {
		return err
	}
	return mq.scheduleAfterCommit(ctx, model, "update")
}

// Save creates model if its primary key is zero, or upserts it if its primary key is already set.
func (mq *ModelQuery[T]) Save(ctx context.Context, model *T) error {
	if model == nil || mq.meta == nil {
		return ErrNilDecodeTarget
	}
	rv := reflect.ValueOf(model).Elem()
	if mq.meta.PrimaryField != nil {
		if pkVal, ok := fieldByIndexRead(rv, mq.meta.PrimaryField.Index); !ok || pkVal.IsZero() {
			return mq.Create(ctx, model)
		}
	}
	_, err := mq.Upsert(ctx, model)
	return err
}

// Upsert validates and upserts model by its primary key.
func (mq *ModelQuery[T]) Upsert(ctx context.Context, model *T) (*UpdateResult, error) {
	if mq.err != nil {
		return nil, mq.err
	}
	if mq.isPartialProjection() {
		return nil, ErrPartialModelWrite
	}
	if model == nil || mq.meta == nil || mq.meta.PrimaryField == nil {
		return nil, ErrNilDecodeTarget
	}
	ctx = mq.effectiveContext(ctx)
	rv := reflect.ValueOf(model).Elem()
	pkVal, _ := fieldByIndexRead(rv, mq.meta.PrimaryField.Index)
	isCreate := pkVal.IsZero()
	if !isCreate && mq.isModelMarkedPartial(pkVal.Interface()) {
		return nil, ErrPartialModelWrite
	}

	if h, ok := any(model).(BeforeSaveHook); ok {
		if err := h.BeforeSave(ctx); err != nil {
			return nil, err
		}
	}
	if err := mq.runObservers(ctx, "BeforeSave", model); err != nil {
		return nil, err
	}

	prepareModelForSave(rv, mq.meta, isCreate)
	if err := validateModelInstance(ctx, model, rv, mq.meta); err != nil {
		return nil, err
	}
	pkVal, _ = fieldByIndexRead(rv, mq.meta.PrimaryField.Index)

	ur, err := mq.db.Collection(mq.collName).ReplaceOne(
		ctx,
		mq.pkWriteFilter(pkVal.Interface()),
		model,
		ReplaceOptions{Upsert: true},
	)
	if err != nil {
		return nil, err
	}
	if h, ok := any(model).(AfterSaveHook); ok {
		if err := h.AfterSave(ctx); err != nil {
			return ur, err
		}
	}
	if err := mq.runObservers(ctx, "AfterSave", model); err != nil {
		return ur, err
	}
	commitKind := "update"
	if isCreate || (ur != nil && ur.UpsertedCount > 0) {
		commitKind = "create"
	}
	if err := mq.scheduleAfterCommit(ctx, model, commitKind); err != nil {
		return ur, err
	}
	return ur, nil
}

// UpdateChanges computes dirty fields between tracker and model and executes a minimal $set/$unset UpdateOne.
func (mq *ModelQuery[T]) UpdateChanges(ctx context.Context, tracker *ChangeTracker[T], model *T) (*UpdateResult, error) {
	if mq.err != nil {
		return nil, mq.err
	}
	if tracker == nil || model == nil || mq.meta == nil || mq.meta.PrimaryField == nil {
		return nil, ErrNilDecodeTarget
	}
	ctx = mq.effectiveContext(ctx)
	rv := reflect.ValueOf(model).Elem()
	pkVal, ok := fieldByIndexRead(rv, mq.meta.PrimaryField.Index)
	if !ok || pkVal.IsZero() {
		return nil, fmt.Errorf("%w: primary key is empty on UpdateChanges", ErrModelValidation)
	}

	// Apply string transformations before computing diff
	for _, fm := range mq.meta.Fields {
		if fm.Trim || fm.Lowercase || fm.Uppercase {
			fv := fieldByIndexAlloc(rv, fm.Index)
			applyStringTransforms(fv, fm.Trim, fm.Lowercase, fm.Uppercase)
		}
	}

	dirtyNames, updateDoc, err := tracker.DirtyFields(model)
	if err != nil {
		return nil, err
	}
	if len(dirtyNames) == 0 {
		return &UpdateResult{MatchedCount: 1, ModifiedCount: 0}, nil
	}

	if h, ok := any(model).(BeforeSaveHook); ok {
		if err := h.BeforeSave(ctx); err != nil {
			return nil, err
		}
	}
	if err := mq.runObservers(ctx, "BeforeSave", model); err != nil {
		return nil, err
	}
	if h, ok := any(model).(BeforeUpdateHook); ok {
		if err := h.BeforeUpdate(ctx); err != nil {
			return nil, err
		}
	}
	if err := mq.runObservers(ctx, "BeforeUpdate", model); err != nil {
		return nil, err
	}

	if err := validateModelInstance(ctx, model, rv, mq.meta); err != nil {
		return nil, err
	}

	ur, err := mq.db.Collection(mq.collName).UpdateOne(
		ctx,
		mq.pkWriteFilter(pkVal.Interface()),
		updateDoc,
	)
	if err != nil {
		return nil, err
	}

	// Refresh baseline snapshot in tracker after successful update
	if refreshed, err := TrackModel(model); err == nil {
		tracker.baseline = refreshed.baseline
	}

	if h, ok := any(model).(AfterUpdateHook); ok {
		if err := h.AfterUpdate(ctx); err != nil {
			return ur, err
		}
	}
	if err := mq.runObservers(ctx, "AfterUpdate", model); err != nil {
		return ur, err
	}
	if h, ok := any(model).(AfterSaveHook); ok {
		if err := h.AfterSave(ctx); err != nil {
			return ur, err
		}
	}
	if err := mq.runObservers(ctx, "AfterSave", model); err != nil {
		return ur, err
	}
	if err := mq.scheduleAfterCommit(ctx, model, "update"); err != nil {
		return ur, err
	}
	return ur, nil
}

// UpdateFields updates all documents matching the current query filter.
// Requires a non-empty filter or explicit AllowUnrestricted().
// If updates does not start with a '$' operator key, it is wrapped in `$set` automatically.
func (mq *ModelQuery[T]) UpdateFields(ctx context.Context, updates any) (*UpdateResult, error) {
	q := mq.Clone()
	if err := q.ensureWriteRestricted(); err != nil {
		return nil, err
	}
	filterDoc, err := q.buildEffectiveFilter()
	if err != nil {
		return nil, err
	}
	ctx = q.effectiveContext(ctx)
	uDoc := normalizeModelUpdateDoc(updates, q.meta)
	return q.db.Collection(q.collName).UpdateMany(ctx, filterDoc, uDoc)
}

func normalizeModelUpdateDoc(updates any, meta *modelMeta) any {
	switch u := updates.(type) {
	case *UpdateBuilder:
		return u.Build()
	case UpdateBuilder:
		return u.Build()
	case D:
		if len(u) > 0 && !strings.HasPrefix(u[0].Key, "$") {
			setD := cloneBSONDoc(u)
			if meta != nil {
				for _, fm := range meta.Fields {
					if fm.AutoNow && setD.Index(fm.BSONName) < 0 {
						setD = append(setD, E{Key: fm.BSONName, Value: time.Now().UTC().Truncate(time.Millisecond)})
					}
				}
			}
			return D{{Key: "$set", Value: setD}}
		}
		return cloneBSONDoc(u)
	case M:
		hasOp := false
		for k := range u {
			if strings.HasPrefix(k, "$") {
				hasOp = true
				break
			}
		}
		if !hasOp {
			setD := make(D, 0, len(u)+1)
			for k, v := range u {
				setD = append(setD, E{Key: k, Value: v})
			}
			if meta != nil {
				for _, fm := range meta.Fields {
					if fm.AutoNow && setD.Index(fm.BSONName) < 0 {
						setD = append(setD, E{Key: fm.BSONName, Value: time.Now().UTC().Truncate(time.Millisecond)})
					}
				}
			}
			return D{{Key: "$set", Value: setD}}
		}
		return u
	default:
		return updates
	}
}

// Increment atomically increments field by delta across matching documents.
func (mq *ModelQuery[T]) Increment(ctx context.Context, field string, delta any) (*UpdateResult, error) {
	q := mq.Clone()
	filterDoc, err := q.buildEffectiveFilter()
	if err != nil {
		return nil, err
	}
	ctx = q.effectiveContext(ctx)
	f := q.resolveFieldName(field)
	return q.db.Collection(q.collName).UpdateMany(ctx, filterDoc, D{{Key: "$inc", Value: D{{Key: f, Value: delta}}}})
}

// FindAndUpdate atomically updates a single document matching the query and returns the decoded model.
func (mq *ModelQuery[T]) FindAndUpdate(ctx context.Context, update any, returnAfter bool) (*T, error) {
	q := mq.Clone()
	filterDoc, err := q.buildEffectiveFilter()
	if err != nil {
		return nil, err
	}
	ctx = q.effectiveContext(ctx)
	ret := ReturnBefore
	if returnAfter {
		ret = ReturnAfter
	}
	uDoc := normalizeModelUpdateDoc(update, q.meta)
	opts := FindOneAndUpdateOptions{
		ReturnDocument: ret,
	}
	if len(q.sort) > 0 {
		opts.Sort = cloneBSONDoc(q.sort)
	}
	if len(q.projection) > 0 {
		opts.Projection = cloneBSONDoc(q.projection)
	}
	sr := q.db.Collection(q.collName).FindOneAndUpdate(ctx, filterDoc, uDoc, opts)
	var out T
	if err := sr.Decode(&out); err != nil {
		return nil, err
	}
	q.recordProjectionState(&out)
	items := []T{out}
	if err := q.postLoadSlice(ctx, items); err != nil {
		return nil, err
	}
	out = items[0]
	return &out, nil
}

// FindAndDelete atomically deletes a single document matching the query and returns the deleted model.
func (mq *ModelQuery[T]) FindAndDelete(ctx context.Context) (*T, error) {
	q := mq.Clone()
	filterDoc, err := q.buildEffectiveFilter()
	if err != nil {
		return nil, err
	}
	ctx = q.effectiveContext(ctx)
	opts := FindOneAndDeleteOptions{}
	if len(q.sort) > 0 {
		opts.Sort = cloneBSONDoc(q.sort)
	}
	if len(q.projection) > 0 {
		opts.Projection = cloneBSONDoc(q.projection)
	}
	sr := q.db.Collection(q.collName).FindOneAndDelete(ctx, filterDoc, opts)
	var out T
	if err := sr.Decode(&out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Delete deletes model by its primary key. If model has a `soft_delete` field, sets `deleted_at`
// to the current UTC timestamp; otherwise removes the document from MongoDB.
func (mq *ModelQuery[T]) Delete(ctx context.Context, model *T) error {
	if mq.err != nil {
		return mq.err
	}
	if model == nil || mq.meta == nil || mq.meta.PrimaryField == nil {
		return ErrNilDecodeTarget
	}
	ctx = mq.effectiveContext(ctx)
	rv := reflect.ValueOf(model).Elem()
	pkVal, ok := fieldByIndexRead(rv, mq.meta.PrimaryField.Index)
	if !ok || pkVal.IsZero() {
		return fmt.Errorf("%w: primary key is empty on Delete", ErrModelValidation)
	}

	if h, ok := any(model).(BeforeDeleteHook); ok {
		if err := h.BeforeDelete(ctx); err != nil {
			return err
		}
	}
	if err := mq.runObservers(ctx, "BeforeDelete", model); err != nil {
		return err
	}

	if mq.meta.SoftDeleteField != nil {
		now := time.Now().UTC().Truncate(time.Millisecond)
		sdField := mq.meta.SoftDeleteField
		fv := fieldByIndexAlloc(rv, sdField.Index)
		if fv.CanSet() {
			if fv.Type() == timeType {
				fv.Set(reflect.ValueOf(now))
			} else if fv.Type() == reflect.PointerTo(timeType) {
				cp := now
				fv.Set(reflect.ValueOf(&cp))
			}
		}
		_, err := mq.db.Collection(mq.collName).UpdateOne(
			ctx,
			mq.pkWriteFilter(pkVal.Interface()),
			D{{Key: "$set", Value: D{{Key: sdField.BSONName, Value: now}}}},
		)
		if err != nil {
			return err
		}
	} else {
		_, err := mq.db.Collection(mq.collName).DeleteOne(
			ctx,
			mq.pkWriteFilter(pkVal.Interface()),
		)
		if err != nil {
			return err
		}
	}

	if h, ok := any(model).(AfterDeleteHook); ok {
		if err := h.AfterDelete(ctx); err != nil {
			return err
		}
	}
	if err := mq.runObservers(ctx, "AfterDelete", model); err != nil {
		return err
	}
	return mq.scheduleAfterCommit(ctx, model, "delete")
}

// DeleteMatching deletes (or soft-deletes if model has soft_delete) all documents matching the query filter.
// Requires a non-empty filter or explicit AllowUnrestricted().
func (mq *ModelQuery[T]) DeleteMatching(ctx context.Context) (*DeleteResult, error) {
	q := mq.Clone()
	if err := q.ensureWriteRestricted(); err != nil {
		return nil, err
	}
	filterDoc, err := q.buildEffectiveFilter()
	if err != nil {
		return nil, err
	}
	ctx = q.effectiveContext(ctx)
	if q.meta != nil && q.meta.SoftDeleteField != nil {
		now := time.Now().UTC().Truncate(time.Millisecond)
		ur, err := q.db.Collection(q.collName).UpdateMany(
			ctx,
			filterDoc,
			D{{Key: "$set", Value: D{{Key: q.meta.SoftDeleteField.BSONName, Value: now}}}},
		)
		if err != nil {
			return nil, err
		}
		return &DeleteResult{DeletedCount: ur.ModifiedCount}, nil
	}
	return q.db.Collection(q.collName).DeleteMany(ctx, filterDoc)
}

// Restore clears the soft-delete timestamp (`deleted_at = null`) on matching soft-deleted documents.
func (mq *ModelQuery[T]) Restore(ctx context.Context) (*UpdateResult, error) {
	if mq.meta == nil || mq.meta.SoftDeleteField == nil {
		return &UpdateResult{}, nil
	}
	q := mq.WithTrashed()
	filterDoc, err := q.buildEffectiveFilter()
	if err != nil {
		return nil, err
	}
	ctx = q.effectiveContext(ctx)
	return q.db.Collection(q.collName).UpdateMany(
		ctx,
		filterDoc,
		D{{Key: "$set", Value: D{{Key: q.meta.SoftDeleteField.BSONName, Value: Null{}}}}},
	)
}

// ForceDelete permanently deletes matching documents from MongoDB, bypassing soft-delete.
// Requires a non-empty filter or explicit AllowUnrestricted().
func (mq *ModelQuery[T]) ForceDelete(ctx context.Context) (*DeleteResult, error) {
	if err := mq.ensureWriteRestricted(); err != nil {
		return nil, err
	}
	q := mq.WithTrashed()
	filterDoc, err := q.buildEffectiveFilter()
	if err != nil {
		return nil, err
	}
	ctx = q.effectiveContext(ctx)
	return q.db.Collection(q.collName).DeleteMany(ctx, filterDoc)
}

// FindByID retrieves a single model by its primary key (`_id`).
func (mq *ModelQuery[T]) FindByID(ctx context.Context, id any) (*T, error) {
	pkName := "_id"
	if mq.meta != nil && mq.meta.PrimaryField != nil {
		pkName = mq.meta.PrimaryField.BSONName
	}
	return mq.WhereEq(pkName, id).First(ctx)
}

// First retrieves the first document matching the query or returns ErrNoDocuments.
func (mq *ModelQuery[T]) First(ctx context.Context) (*T, error) {
	items, err := mq.Limit(1).Get(ctx)
	if err != nil {
		return nil, err
	}
	if len(items) == 0 {
		return nil, ErrNoDocuments
	}
	first := items[0]
	return &first, nil
}

// Get executes the query (using Find or Aggregate when WithLookup is used), eager-loads
// any requested relationships (`With`), runs AfterFind hooks/observers, and returns []T.
func (mq *ModelQuery[T]) Get(ctx context.Context) ([]T, error) {
	q := mq.Clone()
	ctx = q.effectiveContext(ctx)
	cur, err := q.Cursor(ctx)
	if err != nil {
		return nil, err
	}
	items, err := cur.All(ctx)
	if err != nil {
		return nil, err
	}
	if err := q.postLoadSlice(ctx, items); err != nil {
		return nil, err
	}
	return items, nil
}

// Cursor executes the query and returns a streaming *TypedCursor[T].
func (mq *ModelQuery[T]) Cursor(ctx context.Context) (*TypedCursor[T], error) {
	q := mq.Clone()
	ctx = q.effectiveContext(ctx)
	filterDoc, err := q.buildEffectiveFilter()
	if err != nil {
		return nil, err
	}

	coll := q.db.Collection(q.collName)

	// If server-side $lookup joins are requested, execute via Aggregate!
	if len(q.lookups) > 0 {
		pb := NewPipeline()
		if len(filterDoc) > 0 {
			pb.Match(filterDoc)
		}
		if len(q.sort) > 0 {
			pb.Sort(cloneBSONDoc(q.sort))
		}
		if q.skip > 0 {
			pb.Skip(q.skip)
		}
		if q.limit > 0 {
			pb.Limit(q.limit)
		}
		lookupStages, err := q.buildLookupStages()
		if err != nil {
			return nil, err
		}
		for _, st := range lookupStages {
			pb.Stage(st)
		}
		if len(q.projection) > 0 {
			pb.Project(cloneBSONDoc(q.projection))
		}
		cur, err := coll.Aggregate(ctx, pb.Stages(), AggregateOptions{
			Hint:      q.hint,
			Collation: q.collation,
		})
		if err != nil {
			return nil, err
		}
		tc := NewTypedCursor[T](cur)
		tc.onDecode = q.recordProjectionState
		return tc, nil
	}

	findOpts := FindOptions{
		Limit:     q.limit,
		Skip:      q.skip,
		Hint:      q.hint,
		Collation: q.collation,
	}
	if len(q.sort) > 0 {
		findOpts.Sort = cloneBSONDoc(q.sort)
	}
	if len(q.projection) > 0 {
		findOpts.Projection = cloneBSONDoc(q.projection)
	}
	cur, err := coll.Find(ctx, filterDoc, findOpts)
	if err != nil {
		return nil, err
	}
	tc := NewTypedCursor[T](cur)
	tc.onDecode = q.recordProjectionState
	return tc, nil
}

func (mq *ModelQuery[T]) isPartialProjection() bool {
	if mq == nil || len(mq.projection) == 0 {
		return false
	}
	if mq.meta == nil {
		return true
	}
	hasInclusion := false
	includeID := true
	included := make(map[string]bool, len(mq.projection)+1)
	excluded := make(map[string]bool, len(mq.projection))

	for _, el := range mq.projection {
		isZero := false
		switch v := el.Value.(type) {
		case bool:
			isZero = !v
		case int:
			isZero = v == 0
		case int32:
			isZero = v == 0
		case int64:
			isZero = v == 0
		case float64:
			isZero = v == 0
		}
		if el.Key == "_id" {
			if isZero {
				includeID = false
				excluded["_id"] = true
			} else {
				included["_id"] = true
			}
			continue
		}
		if isZero {
			excluded[el.Key] = true
		} else {
			hasInclusion = true
			included[el.Key] = true
		}
	}

	if !hasInclusion {
		for k := range excluded {
			if _, ok := mq.meta.ByBSONName[k]; ok {
				return true
			}
		}
		return false
	}
	if includeID {
		included["_id"] = true
	}
	for _, fm := range mq.meta.Fields {
		if !included[fm.BSONName] {
			return true
		}
	}
	return false
}

func (mq *ModelQuery[T]) extractModelPK(model *T) (any, bool) {
	if mq == nil || model == nil || mq.meta == nil || mq.meta.PrimaryField == nil {
		return nil, false
	}
	rv := reflect.ValueOf(model).Elem()
	pkVal, ok := fieldByIndexRead(rv, mq.meta.PrimaryField.Index)
	if !ok || pkVal.IsZero() {
		return nil, false
	}
	return pkVal.Interface(), true
}

func (mq *ModelQuery[T]) recordProjectionState(model *T) {
	if mq == nil || mq.db == nil || mq.db.client == nil {
		return
	}
	pk, ok := mq.extractModelPK(model)
	if !ok {
		return
	}
	if mq.isPartialProjection() {
		mq.db.client.markPartialProjected(mq.db.name, mq.collName, pk)
	} else {
		mq.db.client.clearPartialProjected(mq.db.name, mq.collName, pk)
	}
}

func (mq *ModelQuery[T]) clearProjectionStateForModel(model *T) {
	if mq == nil || mq.db == nil || mq.db.client == nil {
		return
	}
	if pk, ok := mq.extractModelPK(model); ok {
		mq.db.client.clearPartialProjected(mq.db.name, mq.collName, pk)
	}
}

func (mq *ModelQuery[T]) isModelMarkedPartial(pk any) bool {
	if mq == nil || mq.db == nil || mq.db.client == nil || pk == nil {
		return false
	}
	return mq.db.client.isPartialProjected(mq.db.name, mq.collName, pk)
}

func (mq *ModelQuery[T]) postLoadSlice(ctx context.Context, items []T) error {
	if len(items) == 0 {
		return nil
	}
	ctx = mq.effectiveContext(ctx)
	if len(mq.preloads) > 0 {
		if err := mq.eagerLoadRelations(ctx, items); err != nil {
			return err
		}
	}
	for i := range items {
		if h, ok := any(&items[i]).(AfterFindHook); ok {
			if err := h.AfterFind(ctx); err != nil {
				return err
			}
		}
		if err := mq.runObservers(ctx, "AfterFind", &items[i]); err != nil {
			return err
		}
	}
	return nil
}

// Chunk streams results in batches of batchSize and invokes fn for each slice.
func (mq *ModelQuery[T]) Chunk(ctx context.Context, batchSize int, fn func([]T) error) error {
	q := mq.Clone()
	ctx = q.effectiveContext(ctx)
	if batchSize <= 0 {
		batchSize = 100
	}
	cur, err := q.Cursor(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = cur.Close(ctx) }()

	batch := make([]T, 0, batchSize)
	for cur.Next(ctx) {
		item, err := cur.Decode(ctx)
		if err != nil {
			return err
		}
		batch = append(batch, item)
		if len(batch) >= batchSize {
			if err := q.postLoadSlice(ctx, batch); err != nil {
				return err
			}
			if err := fn(batch); err != nil {
				return err
			}
			batch = make([]T, 0, batchSize)
		}
	}
	if err := cur.Err(); err != nil {
		return err
	}
	if len(batch) > 0 {
		if err := q.postLoadSlice(ctx, batch); err != nil {
			return err
		}
		return fn(batch)
	}
	return nil
}

// Count returns the exact count of documents matching the query filter.
func (mq *ModelQuery[T]) Count(ctx context.Context) (int64, error) {
	q := mq.Clone()
	ctx = q.effectiveContext(ctx)
	filterDoc, err := q.buildEffectiveFilter()
	if err != nil {
		return 0, err
	}
	return q.db.Collection(q.collName).CountDocuments(ctx, filterDoc, CountOptions{
		Limit:     q.limit,
		Skip:      q.skip,
		Hint:      q.hint,
		Collation: q.collation,
	})
}

// Exists reports whether at least one document matches the query filter.
func (mq *ModelQuery[T]) Exists(ctx context.Context) (bool, error) {
	n, err := mq.Limit(1).Count(ctx)
	return n > 0, err
}

// Distinct returns the distinct values of field across matching documents.
func (mq *ModelQuery[T]) Distinct(ctx context.Context, field string) ([]any, error) {
	q := mq.Clone()
	ctx = q.effectiveContext(ctx)
	filterDoc, err := q.buildEffectiveFilter()
	if err != nil {
		return nil, err
	}
	return q.db.Collection(q.collName).Distinct(ctx, q.resolveFieldName(field), filterDoc, DistinctOptions{
		Collation: q.collation,
	})
}

// Pluck extracts a single field from matching documents into dstSlicePtr (e.g. *[]string or *[]ObjectID).
func (mq *ModelQuery[T]) Pluck(ctx context.Context, field string, dstSlicePtr any) error {
	if dstSlicePtr == nil {
		return ErrNilDecodeTarget
	}
	rv := reflect.ValueOf(dstSlicePtr)
	if rv.Kind() != reflect.Pointer || rv.IsNil() || rv.Elem().Kind() != reflect.Slice {
		return fmt.Errorf("%w: Pluck requires a non-nil pointer to a slice", ErrNilDecodeTarget)
	}
	q := mq.Clone()
	ctx = q.effectiveContext(ctx)
	fName := q.resolveFieldName(field)
	filterDoc, err := q.buildEffectiveFilter()
	if err != nil {
		return err
	}
	findOpts := FindOptions{
		Projection: D{{Key: fName, Value: int32(1)}},
		Sort:       cloneBSONDoc(q.sort),
		Limit:      q.limit,
		Skip:       q.skip,
	}
	cur, err := q.db.Collection(q.collName).Find(ctx, filterDoc, findOpts)
	if err != nil {
		return err
	}
	defer func() { _ = cur.Close(ctx) }()

	sliceVal := rv.Elem()
	elemType := sliceVal.Type().Elem()
	for cur.Next(ctx) {
		valRV, err := cur.Current().Lookup(fName)
		if err != nil {
			continue
		}
		targetPtr := reflect.New(elemType)
		if err := UnmarshalValue(valRV.Type, valRV.Value, targetPtr.Interface()); err != nil {
			return err
		}
		sliceVal = reflect.Append(sliceVal, targetPtr.Elem())
	}
	if err := cur.Err(); err != nil {
		return err
	}
	rv.Elem().Set(sliceVal)
	return nil
}

// Paginate executes offset pagination and returns a *PageResult[T].
func (mq *ModelQuery[T]) Paginate(ctx context.Context, page, perPage int) (*PageResult[T], error) {
	q := mq.Clone()
	if page < 1 {
		page = 1
	}
	if perPage < 1 {
		perPage = 20
	}
	total, err := q.Count(ctx)
	if err != nil {
		return nil, err
	}
	totalPages := int((total + int64(perPage) - 1) / int64(perPage))
	items, err := q.Skip(int64((page - 1) * perPage)).Limit(int64(perPage)).Get(ctx)
	if err != nil {
		return nil, err
	}
	return &PageResult[T]{
		Items:      items,
		Total:      total,
		Page:       page,
		PerPage:    perPage,
		TotalPages: totalPages,
		HasNext:    page < totalPages,
		HasPrev:    page > 1,
	}, nil
}

// CursorPaginate executes high-performance keyset pagination ordered by `_id` without offset scan overhead.
func (mq *ModelQuery[T]) CursorPaginate(ctx context.Context, afterID any, limit int, desc bool) (*CursorPageResult[T], error) {
	if limit < 1 {
		limit = 20
	}
	pkName := "_id"
	if mq.meta != nil && mq.meta.PrimaryField != nil {
		pkName = mq.meta.PrimaryField.BSONName
	}
	q := mq.Clone()
	if afterID != nil {
		if desc {
			q = q.Where(pkName, "<", afterID)
		} else {
			q = q.Where(pkName, ">", afterID)
		}
	}
	q = q.OrderBy(pkName, desc)
	items, err := q.Limit(int64(limit + 1)).Get(ctx)
	if err != nil {
		return nil, err
	}
	hasMore := len(items) > limit
	if hasMore {
		items = items[:limit]
	}
	var nextCur any
	if len(items) > 0 && q.meta != nil && q.meta.PrimaryField != nil {
		lastRV := reflect.ValueOf(items[len(items)-1])
		if fv, ok := fieldByIndexRead(lastRV, q.meta.PrimaryField.Index); ok {
			nextCur = fv.Interface()
		}
	}
	return &CursorPageResult[T]{
		Items:      items,
		NextCursor: nextCur,
		HasMore:    hasMore,
	}, nil
}
