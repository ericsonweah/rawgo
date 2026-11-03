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

// FilterBuilder constructs composable MongoDB filter documents.
type FilterBuilder struct {
	clauses D
	err     error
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
	out := make(D, len(f.clauses))
	copy(out, f.clauses)
	return out
}

func (f *FilterBuilder) addOp(field, op string, val any) *FilterBuilder {
	for i := range f.clauses {
		if f.clauses[i].Key == field {
			if sub, ok := f.clauses[i].Value.(D); ok && len(sub) > 0 && strings.HasPrefix(sub[0].Key, "$") {
				sub.Set(op, val)
				f.clauses[i].Value = sub
				return f
			}
		}
	}
	f.clauses = append(f.clauses, E{Key: field, Value: D{{Key: op, Value: val}}})
	return f
}

// Eq adds a `$eq` filter on field.
func (f *FilterBuilder) Eq(field string, val any) *FilterBuilder {
	return f.addOp(field, "$eq", val)
}

// SafeEq validates that val is a safe scalar (rejecting operator maps/documents) and adds a `$eq` filter.
func (f *FilterBuilder) SafeEq(field string, val any) *FilterBuilder {
	if err := ValidateSafeScalar(val); err != nil && f.err == nil {
		f.err = err
		return f
	}
	return f.addOp(field, "$eq", val)
}

func (f *FilterBuilder) Ne(field string, val any) *FilterBuilder  { return f.addOp(field, "$ne", val) }
func (f *FilterBuilder) Gt(field string, val any) *FilterBuilder  { return f.addOp(field, "$gt", val) }
func (f *FilterBuilder) Gte(field string, val any) *FilterBuilder { return f.addOp(field, "$gte", val) }
func (f *FilterBuilder) Lt(field string, val any) *FilterBuilder  { return f.addOp(field, "$lt", val) }
func (f *FilterBuilder) Lte(field string, val any) *FilterBuilder { return f.addOp(field, "$lte", val) }

func (f *FilterBuilder) Between(field string, min, max any) *FilterBuilder {
	f.addOp(field, "$gte", min)
	return f.addOp(field, "$lte", max)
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
	spec := D{{Key: "$search", Value: search}}
	if len(language) > 0 && language[0] != "" {
		spec = append(spec, E{Key: "$language", Value: language[0]})
	}
	f.clauses = append(f.clauses, E{Key: "$text", Value: spec})
	return f
}

func (f *FilterBuilder) Expr(expr any) *FilterBuilder {
	f.clauses = append(f.clauses, E{Key: "$expr", Value: expr})
	return f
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
	f.clauses = append(f.clauses, And(subFilters...)...)
	return f
}

func (f *FilterBuilder) Or(subFilters ...any) *FilterBuilder {
	f.clauses = append(f.clauses, Or(subFilters...)...)
	return f
}

func (f *FilterBuilder) Nor(subFilters ...any) *FilterBuilder {
	f.clauses = append(f.clauses, Nor(subFilters...)...)
	return f
}

func (f *FilterBuilder) Not(field string, opExpr any) *FilterBuilder {
	return f.addOp(field, "$not", opExpr)
}

func (f *FilterBuilder) Raw(elem E) *FilterBuilder {
	f.clauses = append(f.clauses, elem)
	return f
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
	if u == nil {
		return D{}
	}
	out := make(D, len(u.ops))
	copy(out, u.ops)
	return out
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

// ModelQuery provides an expressive, chainable MongoDB query builder and ORM executor for struct T.
type ModelQuery[T any] struct {
	db          *Database
	meta        *modelMeta
	collName    string
	filter      *FilterBuilder
	projection  D
	sort        D
	limit       int64
	skip        int64
	hint        any
	collation   *Collation
	withTrashed bool
	onlyTrashed bool
	preloads    []string
	lookups     []string
	err         error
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

// Collection overrides the target MongoDB collection name for this query.
func (mq *ModelQuery[T]) Collection(name string) *ModelQuery[T] {
	if clean := strings.TrimSpace(name); clean != "" {
		mq.collName = clean
	}
	return mq
}

// Scopes applies one or more reusable Scope[T] functions to the query.
func (mq *ModelQuery[T]) Scopes(scopes ...Scope[T]) *ModelQuery[T] {
	cur := mq
	for _, s := range scopes {
		if s != nil {
			cur = s(cur)
		}
	}
	return cur
}

// With registers relationship names for batch eager-loading (HasOne, HasMany, BelongsTo, ManyToMany).
func (mq *ModelQuery[T]) With(relations ...string) *ModelQuery[T] {
	for _, r := range relations {
		for _, part := range strings.Split(r, ",") {
			if clean := strings.TrimSpace(part); clean != "" {
				mq.preloads = append(mq.preloads, clean)
			}
		}
	}
	return mq
}

// WithLookup registers relationship names to join on the MongoDB server via aggregation $lookup stages.
func (mq *ModelQuery[T]) WithLookup(relations ...string) *ModelQuery[T] {
	for _, r := range relations {
		for _, part := range strings.Split(r, ",") {
			if clean := strings.TrimSpace(part); clean != "" {
				mq.lookups = append(mq.lookups, clean)
			}
		}
	}
	return mq
}

// WithTrashed includes soft-deleted documents in query results.
func (mq *ModelQuery[T]) WithTrashed() *ModelQuery[T] {
	mq.withTrashed = true
	mq.onlyTrashed = false
	return mq
}

// OnlyTrashed restricts query results to soft-deleted documents only.
func (mq *ModelQuery[T]) OnlyTrashed() *ModelQuery[T] {
	mq.onlyTrashed = true
	mq.withTrashed = true
	return mq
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

// WhereEq adds an equality filter on field.
func (mq *ModelQuery[T]) WhereEq(field string, val any) *ModelQuery[T] {
	mq.filter.Eq(mq.resolveFieldName(field), val)
	return mq
}

// WhereSafeEq validates that val is a safe scalar (preventing NoSQL operator injection) and adds a $eq filter.
func (mq *ModelQuery[T]) WhereSafeEq(field string, val any) *ModelQuery[T] {
	mq.filter.SafeEq(mq.resolveFieldName(field), val)
	if mq.filter.Err() != nil && mq.err == nil {
		mq.err = mq.filter.Err()
	}
	return mq
}

// Where adds a comparison filter supporting "=", "==", "!=", "<>", ">", ">=", "<", "<=",
// "IN", "NIN", "NOT IN", "EXISTS", and "REGEX".
func (mq *ModelQuery[T]) Where(field, operator string, val any) *ModelQuery[T] {
	f := mq.resolveFieldName(field)
	switch strings.ToUpper(strings.TrimSpace(operator)) {
	case "=", "==", "$EQ":
		mq.filter.Eq(f, val)
	case "!=", "<>", "$NE":
		mq.filter.Ne(f, val)
	case ">", "$GT":
		mq.filter.Gt(f, val)
	case ">=", "$GTE":
		mq.filter.Gte(f, val)
	case "<", "$LT":
		mq.filter.Lt(f, val)
	case "<=", "$LTE":
		mq.filter.Lte(f, val)
	case "EXISTS", "$EXISTS":
		b, _ := val.(bool)
		mq.filter.Exists(f, b)
	case "REGEX", "$REGEX":
		mq.filter.Regex(f, fmt.Sprint(val), "")
	default:
		mq.err = fmt.Errorf("rawmongo: unsupported Where operator %q", operator)
	}
	return mq
}

// WhereIn filters documents where field's value is in vals.
func (mq *ModelQuery[T]) WhereIn(field string, vals ...any) *ModelQuery[T] {
	mq.filter.In(mq.resolveFieldName(field), vals...)
	return mq
}

// WhereNotIn filters documents where field's value is not in vals.
func (mq *ModelQuery[T]) WhereNotIn(field string, vals ...any) *ModelQuery[T] {
	mq.filter.Nin(mq.resolveFieldName(field), vals...)
	return mq
}

// WhereBetween filters documents where field is between min and max (inclusive).
func (mq *ModelQuery[T]) WhereBetween(field string, min, max any) *ModelQuery[T] {
	mq.filter.Between(mq.resolveFieldName(field), min, max)
	return mq
}

// WhereNull filters documents where field is null or does not exist.
func (mq *ModelQuery[T]) WhereNull(field string) *ModelQuery[T] {
	f := mq.resolveFieldName(field)
	mq.filter.Raw(E{Key: f, Value: Null{}})
	return mq
}

// WhereNotNull filters documents where field exists and is not null.
func (mq *ModelQuery[T]) WhereNotNull(field string) *ModelQuery[T] {
	f := mq.resolveFieldName(field)
	mq.filter.Ne(f, Null{})
	return mq
}

// WhereExists filters documents by field existence.
func (mq *ModelQuery[T]) WhereExists(field string, exists bool) *ModelQuery[T] {
	mq.filter.Exists(mq.resolveFieldName(field), exists)
	return mq
}

// WhereRegex filters documents matching a regular expression.
func (mq *ModelQuery[T]) WhereRegex(field, pattern, options string) *ModelQuery[T] {
	mq.filter.Regex(mq.resolveFieldName(field), pattern, options)
	return mq
}

// WhereElemMatch filters array field elements matching subFilter.
func (mq *ModelQuery[T]) WhereElemMatch(field string, subFilter any) *ModelQuery[T] {
	mq.filter.ElemMatch(mq.resolveFieldName(field), subFilter)
	return mq
}

// WhereFilter appends raw BSON filter elements or a *FilterBuilder to the query.
func (mq *ModelQuery[T]) WhereFilter(f any) *ModelQuery[T] {
	switch v := f.(type) {
	case *FilterBuilder:
		if v != nil {
			if v.Err() != nil && mq.err == nil {
				mq.err = v.Err()
			}
			for _, el := range v.Build() {
				mq.filter.Raw(el)
			}
		}
	case FilterBuilder:
		if v.Err() != nil && mq.err == nil {
			mq.err = v.Err()
		}
		for _, el := range v.Build() {
			mq.filter.Raw(el)
		}
	case D:
		for _, el := range v {
			mq.filter.Raw(el)
		}
	case M:
		for k, val := range v {
			mq.filter.Raw(E{Key: k, Value: val})
		}
	}
	return mq
}

// OrWhere adds an $or branch constructed by branches.
func (mq *ModelQuery[T]) OrWhere(branches ...func(*FilterBuilder)) *ModelQuery[T] {
	var docs []any
	for _, fn := range branches {
		if fn != nil {
			fb := NewFilter()
			fn(fb)
			if fb.Err() != nil && mq.err == nil {
				mq.err = fb.Err()
			}
			docs = append(docs, fb.Build())
		}
	}
	if len(docs) > 0 {
		mq.filter.Or(docs...)
	}
	return mq
}

// Select specifies fields to include in the query projection.
func (mq *ModelQuery[T]) Select(fields ...string) *ModelQuery[T] {
	for _, f := range fields {
		mq.projection.Set(mq.resolveFieldName(f), int32(1))
	}
	return mq
}

// Omit specifies fields to exclude in the query projection.
func (mq *ModelQuery[T]) Omit(fields ...string) *ModelQuery[T] {
	for _, f := range fields {
		mq.projection.Set(mq.resolveFieldName(f), int32(0))
	}
	return mq
}

// OrderBy appends a sort clause on field.
func (mq *ModelQuery[T]) OrderBy(field string, desc bool) *ModelQuery[T] {
	dir := int32(1)
	if desc {
		dir = -1
	}
	mq.sort.Set(mq.resolveFieldName(field), dir)
	return mq
}

func (mq *ModelQuery[T]) OrderByAsc(field string) *ModelQuery[T]  { return mq.OrderBy(field, false) }
func (mq *ModelQuery[T]) OrderByDesc(field string) *ModelQuery[T] { return mq.OrderBy(field, true) }

// Limit caps the maximum number of documents returned.
func (mq *ModelQuery[T]) Limit(n int64) *ModelQuery[T] {
	mq.limit = n
	return mq
}

// Skip (alias Offset) skips the first n matching documents.
func (mq *ModelQuery[T]) Skip(n int64) *ModelQuery[T] {
	mq.skip = n
	return mq
}

func (mq *ModelQuery[T]) Offset(n int64) *ModelQuery[T] {
	mq.skip = n
	return mq
}

// Hint sets the index hint for the query.
func (mq *ModelQuery[T]) Hint(hint any) *ModelQuery[T] {
	mq.hint = hint
	return mq
}

// Collation sets the Collation for the query.
func (mq *ModelQuery[T]) Collation(coll *Collation) *ModelQuery[T] {
	mq.collation = coll
	return mq
}

func (mq *ModelQuery[T]) buildEffectiveFilter() (D, error) {
	if mq.err != nil {
		return nil, mq.err
	}
	if mq.filter.Err() != nil {
		return nil, mq.filter.Err()
	}
	d := mq.filter.Build()
	if mq.meta != nil && mq.meta.SoftDeleteField != nil {
		sdField := mq.meta.SoftDeleteField.BSONName
		if mq.onlyTrashed {
			d = append(d, E{Key: sdField, Value: D{{Key: "$ne", Value: Null{}}, {Key: "$exists", Value: true}}})
		} else if !mq.withTrashed {
			d = append(d, E{Key: sdField, Value: Null{}})
		}
	}
	return d, nil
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
		case "BeforeUpdate":
			if obs.BeforeUpdate != nil {
				err = obs.BeforeUpdate(ctx, model)
			}
		case "AfterUpdate":
			if obs.AfterUpdate != nil {
				err = obs.AfterUpdate(ctx, model)
			}
		case "BeforeSave":
			if obs.BeforeSave != nil {
				err = obs.BeforeSave(ctx, model)
			}
		case "AfterSave":
			if obs.AfterSave != nil {
				err = obs.AfterSave(ctx, model)
			}
		case "BeforeDelete":
			if obs.BeforeDelete != nil {
				err = obs.BeforeDelete(ctx, model)
			}
		case "AfterDelete":
			if obs.AfterDelete != nil {
				err = obs.AfterDelete(ctx, model)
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

// Create validates and inserts a new model into the collection, running lifecycle hooks and observers.
func (mq *ModelQuery[T]) Create(ctx context.Context, model *T) error {
	if mq.err != nil {
		return mq.err
	}
	if model == nil || mq.meta == nil {
		return ErrNilDecodeTarget
	}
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
	return mq.runObservers(ctx, "AfterSave", model)
}

// CreateMany validates and inserts multiple models in a batch.
func (mq *ModelQuery[T]) CreateMany(ctx context.Context, models []*T) (*InsertManyResult, error) {
	if mq.err != nil {
		return nil, mq.err
	}
	if len(models) == 0 {
		return &InsertManyResult{}, nil
	}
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

	for _, model := range models {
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
	}
	return res, nil
}

// Update validates and replaces an existing model by its primary key (`_id`).
func (mq *ModelQuery[T]) Update(ctx context.Context, model *T) error {
	if mq.err != nil {
		return mq.err
	}
	if model == nil || mq.meta == nil || mq.meta.PrimaryField == nil {
		return ErrNilDecodeTarget
	}
	rv := reflect.ValueOf(model).Elem()
	pkVal, ok := fieldByIndexRead(rv, mq.meta.PrimaryField.Index)
	if !ok || pkVal.IsZero() {
		return fmt.Errorf("%w: primary key %s is empty on Update", ErrModelValidation, mq.meta.PrimaryField.StructFieldName)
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
		D{{Key: mq.meta.PrimaryField.BSONName, Value: pkVal.Interface()}},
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
	return mq.runObservers(ctx, "AfterSave", model)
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
	if model == nil || mq.meta == nil || mq.meta.PrimaryField == nil {
		return nil, ErrNilDecodeTarget
	}
	rv := reflect.ValueOf(model).Elem()
	pkVal, _ := fieldByIndexRead(rv, mq.meta.PrimaryField.Index)
	isCreate := pkVal.IsZero()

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
		D{{Key: mq.meta.PrimaryField.BSONName, Value: pkVal.Interface()}},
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
		D{{Key: mq.meta.PrimaryField.BSONName, Value: pkVal.Interface()}},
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
	return ur, mq.runObservers(ctx, "AfterSave", model)
}

// UpdateFields updates all documents matching the current query filter.
// If updates does not start with a '$' operator key, it is wrapped in `$set` automatically.
func (mq *ModelQuery[T]) UpdateFields(ctx context.Context, updates any) (*UpdateResult, error) {
	filterDoc, err := mq.buildEffectiveFilter()
	if err != nil {
		return nil, err
	}
	uDoc := normalizeModelUpdateDoc(updates, mq.meta)
	return mq.db.Collection(mq.collName).UpdateMany(ctx, filterDoc, uDoc)
}

func normalizeModelUpdateDoc(updates any, meta *modelMeta) any {
	switch u := updates.(type) {
	case *UpdateBuilder:
		return u.Build()
	case UpdateBuilder:
		return u.Build()
	case D:
		if len(u) > 0 && !strings.HasPrefix(u[0].Key, "$") {
			setD := u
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
	filterDoc, err := mq.buildEffectiveFilter()
	if err != nil {
		return nil, err
	}
	f := mq.resolveFieldName(field)
	return mq.db.Collection(mq.collName).UpdateMany(ctx, filterDoc, D{{Key: "$inc", Value: D{{Key: f, Value: delta}}}})
}

// FindAndUpdate atomically updates a single document matching the query and returns the decoded model.
func (mq *ModelQuery[T]) FindAndUpdate(ctx context.Context, update any, returnAfter bool) (*T, error) {
	filterDoc, err := mq.buildEffectiveFilter()
	if err != nil {
		return nil, err
	}
	ret := ReturnBefore
	if returnAfter {
		ret = ReturnAfter
	}
	uDoc := normalizeModelUpdateDoc(update, mq.meta)
	opts := FindOneAndUpdateOptions{
		ReturnDocument: ret,
	}
	if len(mq.sort) > 0 {
		opts.Sort = mq.sort
	}
	if len(mq.projection) > 0 {
		opts.Projection = mq.projection
	}
	sr := mq.db.Collection(mq.collName).FindOneAndUpdate(ctx, filterDoc, uDoc, opts)
	var out T
	if err := sr.Decode(&out); err != nil {
		return nil, err
	}
	if err := mq.postLoadSlice(ctx, []T{out}); err != nil {
		return nil, err
	}
	return &out, nil
}

// FindAndDelete atomically deletes a single document matching the query and returns the deleted model.
func (mq *ModelQuery[T]) FindAndDelete(ctx context.Context) (*T, error) {
	filterDoc, err := mq.buildEffectiveFilter()
	if err != nil {
		return nil, err
	}
	opts := FindOneAndDeleteOptions{}
	if len(mq.sort) > 0 {
		opts.Sort = mq.sort
	}
	if len(mq.projection) > 0 {
		opts.Projection = mq.projection
	}
	sr := mq.db.Collection(mq.collName).FindOneAndDelete(ctx, filterDoc, opts)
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
			D{{Key: mq.meta.PrimaryField.BSONName, Value: pkVal.Interface()}},
			D{{Key: "$set", Value: D{{Key: sdField.BSONName, Value: now}}}},
		)
		if err != nil {
			return err
		}
	} else {
		_, err := mq.db.Collection(mq.collName).DeleteOne(
			ctx,
			D{{Key: mq.meta.PrimaryField.BSONName, Value: pkVal.Interface()}},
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
	return mq.runObservers(ctx, "AfterDelete", model)
}

// DeleteMatching deletes (or soft-deletes if model has soft_delete) all documents matching the query filter.
func (mq *ModelQuery[T]) DeleteMatching(ctx context.Context) (*DeleteResult, error) {
	filterDoc, err := mq.buildEffectiveFilter()
	if err != nil {
		return nil, err
	}
	if mq.meta != nil && mq.meta.SoftDeleteField != nil {
		now := time.Now().UTC().Truncate(time.Millisecond)
		ur, err := mq.db.Collection(mq.collName).UpdateMany(
			ctx,
			filterDoc,
			D{{Key: "$set", Value: D{{Key: mq.meta.SoftDeleteField.BSONName, Value: now}}}},
		)
		if err != nil {
			return nil, err
		}
		return &DeleteResult{DeletedCount: ur.ModifiedCount}, nil
	}
	return mq.db.Collection(mq.collName).DeleteMany(ctx, filterDoc)
}

// Restore clears the soft-delete timestamp (`deleted_at = null`) on matching soft-deleted documents.
func (mq *ModelQuery[T]) Restore(ctx context.Context) (*UpdateResult, error) {
	if mq.meta == nil || mq.meta.SoftDeleteField == nil {
		return &UpdateResult{}, nil
	}
	mq.WithTrashed()
	filterDoc, err := mq.buildEffectiveFilter()
	if err != nil {
		return nil, err
	}
	return mq.db.Collection(mq.collName).UpdateMany(
		ctx,
		filterDoc,
		D{{Key: "$set", Value: D{{Key: mq.meta.SoftDeleteField.BSONName, Value: Null{}}}}},
	)
}

// ForceDelete permanently deletes matching documents from MongoDB, bypassing soft-delete.
func (mq *ModelQuery[T]) ForceDelete(ctx context.Context) (*DeleteResult, error) {
	mq.WithTrashed()
	filterDoc, err := mq.buildEffectiveFilter()
	if err != nil {
		return nil, err
	}
	return mq.db.Collection(mq.collName).DeleteMany(ctx, filterDoc)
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
	cur, err := mq.Cursor(ctx)
	if err != nil {
		return nil, err
	}
	items, err := cur.All(ctx)
	if err != nil {
		return nil, err
	}
	if err := mq.postLoadSlice(ctx, items); err != nil {
		return nil, err
	}
	return items, nil
}

// Cursor executes the query and returns a streaming *TypedCursor[T].
func (mq *ModelQuery[T]) Cursor(ctx context.Context) (*TypedCursor[T], error) {
	filterDoc, err := mq.buildEffectiveFilter()
	if err != nil {
		return nil, err
	}

	coll := mq.db.Collection(mq.collName)

	// If server-side $lookup joins are requested, execute via Aggregate!
	if len(mq.lookups) > 0 {
		pb := NewPipeline()
		if len(filterDoc) > 0 {
			pb.Match(filterDoc)
		}
		if len(mq.sort) > 0 {
			pb.Sort(mq.sort)
		}
		if mq.skip > 0 {
			pb.Skip(mq.skip)
		}
		if mq.limit > 0 {
			pb.Limit(mq.limit)
		}
		lookupStages, err := mq.buildLookupStages()
		if err != nil {
			return nil, err
		}
		for _, st := range lookupStages {
			pb.Stage(st)
		}
		if len(mq.projection) > 0 {
			pb.Project(mq.projection)
		}
		cur, err := coll.Aggregate(ctx, pb.Stages(), AggregateOptions{
			Hint:      mq.hint,
			Collation: mq.collation,
		})
		if err != nil {
			return nil, err
		}
		return NewTypedCursor[T](cur), nil
	}

	findOpts := FindOptions{
		Limit:     mq.limit,
		Skip:      mq.skip,
		Hint:      mq.hint,
		Collation: mq.collation,
	}
	if len(mq.sort) > 0 {
		findOpts.Sort = mq.sort
	}
	if len(mq.projection) > 0 {
		findOpts.Projection = mq.projection
	}
	cur, err := coll.Find(ctx, filterDoc, findOpts)
	if err != nil {
		return nil, err
	}
	return NewTypedCursor[T](cur), nil
}

func (mq *ModelQuery[T]) postLoadSlice(ctx context.Context, items []T) error {
	if len(items) == 0 {
		return nil
	}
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
	if batchSize <= 0 {
		batchSize = 100
	}
	cur, err := mq.Cursor(ctx)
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
			if err := mq.postLoadSlice(ctx, batch); err != nil {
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
		if err := mq.postLoadSlice(ctx, batch); err != nil {
			return err
		}
		return fn(batch)
	}
	return nil
}

// Count returns the exact count of documents matching the query filter.
func (mq *ModelQuery[T]) Count(ctx context.Context) (int64, error) {
	filterDoc, err := mq.buildEffectiveFilter()
	if err != nil {
		return 0, err
	}
	return mq.db.Collection(mq.collName).CountDocuments(ctx, filterDoc, CountOptions{
		Limit:     mq.limit,
		Skip:      mq.skip,
		Hint:      mq.hint,
		Collation: mq.collation,
	})
}

// Exists reports whether at least one document matches the query filter.
func (mq *ModelQuery[T]) Exists(ctx context.Context) (bool, error) {
	n, err := mq.Limit(1).Count(ctx)
	return n > 0, err
}

// Distinct returns the distinct values of field across matching documents.
func (mq *ModelQuery[T]) Distinct(ctx context.Context, field string) ([]any, error) {
	filterDoc, err := mq.buildEffectiveFilter()
	if err != nil {
		return nil, err
	}
	return mq.db.Collection(mq.collName).Distinct(ctx, mq.resolveFieldName(field), filterDoc, DistinctOptions{
		Collation: mq.collation,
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
	fName := mq.resolveFieldName(field)
	mq.Select(fName)
	filterDoc, err := mq.buildEffectiveFilter()
	if err != nil {
		return err
	}
	findOpts := FindOptions{
		Projection: D{{Key: fName, Value: int32(1)}},
		Sort:       mq.sort,
		Limit:      mq.limit,
		Skip:       mq.skip,
	}
	cur, err := mq.db.Collection(mq.collName).Find(ctx, filterDoc, findOpts)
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
	if page < 1 {
		page = 1
	}
	if perPage < 1 {
		perPage = 20
	}
	total, err := mq.Count(ctx)
	if err != nil {
		return nil, err
	}
	totalPages := int((total + int64(perPage) - 1) / int64(perPage))
	items, err := mq.Skip(int64((page - 1) * perPage)).Limit(int64(perPage)).Get(ctx)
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
	if afterID != nil {
		if desc {
			mq.Where(pkName, "<", afterID)
		} else {
			mq.Where(pkName, ">", afterID)
		}
	}
	mq.OrderBy(pkName, desc)
	items, err := mq.Limit(int64(limit + 1)).Get(ctx)
	if err != nil {
		return nil, err
	}
	hasMore := len(items) > limit
	if hasMore {
		items = items[:limit]
	}
	var nextCur any
	if len(items) > 0 && mq.meta != nil && mq.meta.PrimaryField != nil {
		lastRV := reflect.ValueOf(items[len(items)-1])
		if fv, ok := fieldByIndexRead(lastRV, mq.meta.PrimaryField.Index); ok {
			nextCur = fv.Interface()
		}
	}
	return &CursorPageResult[T]{
		Items:      items,
		NextCursor: nextCur,
		HasMore:    hasMore,
	}, nil
}
