package rawmongo

import (
	"context"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"time"
)

// Changeset builds a typed, mass-assignment-safe partial update ($set / $unset / $inc) for model T,
// distinguishing omitted fields from explicit zero values (0, "", false), explicit BSON Null, and $unset.
type Changeset[T any] struct {
	meta        *modelMeta
	sets        D
	unsets      D
	incs        D
	omitted     map[string]bool
	hasFillable bool
	fillable    map[string]bool
	guarded     map[string]bool
	err         error
}

// NewChangeset creates an empty typed Changeset[T].
func NewChangeset[T any]() *Changeset[T] {
	var zero T
	meta, err := inspectModelMeta(reflect.TypeOf(zero))
	cs := &Changeset[T]{
		meta:     meta,
		omitted:  make(map[string]bool),
		fillable: make(map[string]bool),
		guarded:  make(map[string]bool),
		err:      err,
	}
	if meta != nil {
		cs.hasFillable = meta.HasFillable
		maps.Copy(cs.fillable, meta.FillableSet)
		maps.Copy(cs.guarded, meta.GuardedSet)
	}
	return cs
}

// NewPatch is a shorthand alias for NewChangeset[T].
func NewPatch[T any]() *Changeset[T] {
	return NewChangeset[T]()
}

// Clone returns an isolated deep copy of cs.
func (cs *Changeset[T]) Clone() *Changeset[T] {
	if cs == nil {
		return NewChangeset[T]()
	}
	cp := &Changeset[T]{
		meta:        cs.meta,
		sets:        cloneBSONDoc(cs.sets),
		unsets:      cloneBSONDoc(cs.unsets),
		incs:        cloneBSONDoc(cs.incs),
		omitted:     maps.Clone(cs.omitted),
		hasFillable: cs.hasFillable,
		fillable:    maps.Clone(cs.fillable),
		guarded:     maps.Clone(cs.guarded),
		err:         cs.err,
	}
	if cp.omitted == nil {
		cp.omitted = make(map[string]bool)
	}
	if cp.fillable == nil {
		cp.fillable = make(map[string]bool)
	}
	if cp.guarded == nil {
		cp.guarded = make(map[string]bool)
	}
	return cp
}

// Err returns the first validation or mass-assignment error recorded on cs.
func (cs *Changeset[T]) Err() error {
	if cs == nil {
		return nil
	}
	return cs.err
}

// HasChanges reports whether cs has at least one non-omitted $set, $unset, or $inc mutation.
func (cs *Changeset[T]) HasChanges() bool {
	if cs == nil {
		return false
	}
	for _, el := range cs.sets {
		if !cs.omitted[el.Key] {
			return true
		}
	}
	for _, el := range cs.unsets {
		if !cs.omitted[el.Key] {
			return true
		}
	}
	for _, el := range cs.incs {
		if !cs.omitted[el.Key] {
			return true
		}
	}
	return false
}

func (cs *Changeset[T]) resolveBSONField(field string) (string, *modelFieldMeta) {
	clean := strings.TrimSpace(field)
	if cs == nil || cs.meta == nil {
		return clean, nil
	}
	if fm := cs.meta.lookupField(clean); fm != nil {
		return fm.BSONName, fm
	}
	return clean, nil
}

func (cs *Changeset[T]) validateMappedField(rawField string, fm *modelFieldMeta) error {
	if strings.TrimSpace(rawField) == "" {
		return fmt.Errorf("%w: empty field name in changeset", ErrModelValidation)
	}
	if strings.HasPrefix(strings.TrimSpace(rawField), "$") {
		return fmt.Errorf("%w: operator key %q is forbidden in changeset", ErrUnsafeQueryOperator, rawField)
	}
	if cs != nil && cs.meta != nil && fm == nil {
		return fmt.Errorf("%w: unknown field %q on model %s", ErrModelValidation, rawField, cs.meta.StructType.Name())
	}
	return nil
}

func transformChangesetValue(fm *modelFieldMeta, val any) any {
	if val == nil {
		return Null{}
	}
	if fm != nil && (fm.Trim || fm.Lowercase || fm.Uppercase) {
		if s, ok := val.(string); ok {
			if fm.Trim {
				s = strings.TrimSpace(s)
			}
			if fm.Lowercase {
				s = strings.ToLower(s)
			} else if fm.Uppercase {
				s = strings.ToUpper(s)
			}
			return s
		}
	}
	return cloneBSONElemValue(val)
}

// Set assigns val to field in the changeset's $set document (preserving explicit zero values such as
// 0, "", and false, and removing any pending $unset or $inc on field). Passing nil sets BSON Null.
func (cs *Changeset[T]) Set(field string, val any) *Changeset[T] {
	next := cs.Clone()
	bsonKey, fm := next.resolveBSONField(field)
	if err := next.validateMappedField(field, fm); err != nil {
		if next.err == nil {
			next.err = err
		}
		return next
	}
	if next.omitted[bsonKey] {
		return next
	}
	if isDollarOperatorPayload(val) {
		if next.err == nil {
			next.err = fmt.Errorf("%w: unsafe operator value for field %q", ErrUnsafeQueryOperator, field)
		}
		return next
	}
	next.unsets.Delete(bsonKey)
	next.incs.Delete(bsonKey)
	next.sets.Set(bsonKey, transformChangesetValue(fm, val))
	return next
}

// SetNull explicitly sets each field to BSON Null in the changeset's $set document.
func (cs *Changeset[T]) SetNull(fields ...string) *Changeset[T] {
	next := cs.Clone()
	for _, f := range fields {
		bsonKey, fm := next.resolveBSONField(f)
		if err := next.validateMappedField(f, fm); err != nil {
			if next.err == nil {
				next.err = err
			}
			return next
		}
		if next.omitted[bsonKey] {
			continue
		}
		next.unsets.Delete(bsonKey)
		next.incs.Delete(bsonKey)
		next.sets.Set(bsonKey, Null{})
	}
	return next
}

// Unset removes each field from the document via MongoDB $unset (clearing any pending $set or $inc on that field).
func (cs *Changeset[T]) Unset(fields ...string) *Changeset[T] {
	next := cs.Clone()
	for _, f := range fields {
		bsonKey, fm := next.resolveBSONField(f)
		if err := next.validateMappedField(f, fm); err != nil {
			if next.err == nil {
				next.err = err
			}
			return next
		}
		if next.omitted[bsonKey] {
			continue
		}
		next.sets.Delete(bsonKey)
		next.incs.Delete(bsonKey)
		next.unsets.Set(bsonKey, "")
	}
	return next
}

// Inc atomically increments field by delta via MongoDB $inc (clearing any pending $set or $unset on field).
func (cs *Changeset[T]) Inc(field string, delta any) *Changeset[T] {
	next := cs.Clone()
	bsonKey, fm := next.resolveBSONField(field)
	if err := next.validateMappedField(field, fm); err != nil {
		if next.err == nil {
			next.err = err
		}
		return next
	}
	if next.omitted[bsonKey] {
		return next
	}
	if err := ValidateSafeScalar(delta); err != nil || delta == nil {
		if next.err == nil {
			next.err = fmt.Errorf("%w: invalid numeric delta for Inc(%q)", ErrModelValidation, field)
		}
		return next
	}
	next.sets.Delete(bsonKey)
	next.unsets.Delete(bsonKey)
	next.incs.Set(bsonKey, delta)
	return next
}

// Omit excludes fields from this changeset, removing any pending $set/$unset/$inc entries and ignoring them in FromMap.
func (cs *Changeset[T]) Omit(fields ...string) *Changeset[T] {
	next := cs.Clone()
	for _, f := range fields {
		bsonKey, _ := next.resolveBSONField(f)
		if bsonKey == "" {
			continue
		}
		next.omitted[bsonKey] = true
		next.sets.Delete(bsonKey)
		next.unsets.Delete(bsonKey)
		next.incs.Delete(bsonKey)
	}
	return next
}

// Fillable configures an explicit mass-assignment allowlist on this changeset.
func (cs *Changeset[T]) Fillable(fields ...string) *Changeset[T] {
	next := cs.Clone()
	next.hasFillable = true
	for _, f := range fields {
		bsonKey, _ := next.resolveBSONField(f)
		if bsonKey != "" {
			next.fillable[bsonKey] = true
		}
	}
	return next
}

// Guarded marks fields as blocked from mass assignment in FromMap.
func (cs *Changeset[T]) Guarded(fields ...string) *Changeset[T] {
	next := cs.Clone()
	for _, f := range fields {
		bsonKey, _ := next.resolveBSONField(f)
		if bsonKey != "" {
			next.guarded[bsonKey] = true
		}
	}
	return next
}

// FromMap populates cs from an untrusted map (such as decoded JSON/form input), strictly enforcing
// model `fillable` and `guarded` policies, valid mapped fields, and $-operator injection blocks.
// Optional allowedFields further restrict or allow mass-assignable keys for this call.
func (cs *Changeset[T]) FromMap(values map[string]any, allowedFields ...string) *Changeset[T] {
	next := cs.Clone()
	if len(allowedFields) > 0 {
		next = next.Fillable(allowedFields...)
	}
	if next.err != nil || len(values) == 0 {
		return next
	}

	keys := make([]string, 0, len(values))
	for k := range values {
		keys = append(keys, k)
	}
	slices.Sort(keys)

	for _, rawKey := range keys {
		cleanKey := strings.TrimSpace(rawKey)
		if strings.HasPrefix(cleanKey, "$") {
			next.err = fmt.Errorf("%w: operator key %q is forbidden", ErrMassAssignmentBlocked, rawKey)
			return next
		}
		bsonKey, fm := next.resolveBSONField(cleanKey)
		if next.omitted[bsonKey] || next.omitted[cleanKey] {
			continue
		}
		if fm == nil {
			next.err = fmt.Errorf("%w: unknown field %q on model", ErrMassAssignmentBlocked, rawKey)
			return next
		}
		if next.guarded[bsonKey] || fm.Guarded {
			next.err = fmt.Errorf("%w: field %q is guarded", ErrMassAssignmentBlocked, rawKey)
			return next
		}
		// Primary key, auto timestamps, and soft-delete fields are guarded unless explicitly marked fillable.
		if (fm.IsPrimary || fm.AutoNowAdd || fm.AutoNow || fm.SoftDelete) && !next.fillable[bsonKey] && !fm.Fillable {
			next.err = fmt.Errorf("%w: system field %q is guarded", ErrMassAssignmentBlocked, rawKey)
			return next
		}
		if next.hasFillable && !next.fillable[bsonKey] {
			next.err = fmt.Errorf("%w: field %q is not fillable", ErrMassAssignmentBlocked, rawKey)
			return next
		}

		val := values[rawKey]
		if err := ValidateSafeScalar(val); err != nil {
			// Allow slices of scalars, embedded structs, or nil, but block maps/documents with $-operators.
			if isDollarOperatorPayload(val) {
				next.err = fmt.Errorf("%w: unsafe operator value for field %q", ErrMassAssignmentBlocked, rawKey)
				return next
			}
		}
		next.unsets.Delete(bsonKey)
		next.incs.Delete(bsonKey)
		next.sets.Set(bsonKey, transformChangesetValue(fm, val))
	}
	return next
}

func isDollarOperatorPayload(val any) bool {
	switch v := val.(type) {
	case M:
		for k := range v {
			if strings.HasPrefix(k, "$") {
				return true
			}
		}
	case map[string]any:
		for k := range v {
			if strings.HasPrefix(k, "$") {
				return true
			}
		}
	case D:
		for _, el := range v {
			if strings.HasPrefix(el.Key, "$") {
				return true
			}
		}
	}
	return false
}

// BuildUpdate compiles the changeset into a MongoDB $set / $unset / $inc update document,
// automatically updating any `auto_now` timestamp field when changes are present.
func (cs *Changeset[T]) BuildUpdate() (D, error) {
	if cs == nil {
		return nil, ErrNilDecodeTarget
	}
	if cs.err != nil {
		return nil, cs.err
	}

	var setDoc D
	for _, el := range cs.sets {
		if !cs.omitted[el.Key] {
			setDoc = append(setDoc, E{Key: el.Key, Value: cloneBSONElemValue(el.Value)})
		}
	}
	var unsetDoc D
	for _, el := range cs.unsets {
		if !cs.omitted[el.Key] {
			unsetDoc = append(unsetDoc, E{Key: el.Key, Value: ""})
		}
	}
	var incDoc D
	for _, el := range cs.incs {
		if !cs.omitted[el.Key] {
			incDoc = append(incDoc, E{Key: el.Key, Value: cloneBSONElemValue(el.Value)})
		}
	}

	if len(setDoc) == 0 && len(unsetDoc) == 0 && len(incDoc) == 0 {
		return D{}, nil
	}

	if cs.meta != nil {
		now := time.Now().UTC().Truncate(time.Millisecond)
		for _, fm := range cs.meta.Fields {
			if fm.AutoNow && !cs.omitted[fm.BSONName] &&
				setDoc.Index(fm.BSONName) < 0 &&
				unsetDoc.Index(fm.BSONName) < 0 &&
				incDoc.Index(fm.BSONName) < 0 {
				setDoc = append(setDoc, E{Key: fm.BSONName, Value: now})
			}
		}
	}

	var update D
	if len(setDoc) > 0 {
		update = append(update, E{Key: "$set", Value: setDoc})
	}
	if len(unsetDoc) > 0 {
		update = append(update, E{Key: "$unset", Value: unsetDoc})
	}
	if len(incDoc) > 0 {
		update = append(update, E{Key: "$inc", Value: incDoc})
	}
	return update, nil
}

// ApplyChangeset applies a typed Changeset[T] to documents matching mq's filter.
// Requires a non-empty filter (such as WhereEq("_id", id) or ForTenant) or explicit AllowUnrestricted().
func (mq *ModelQuery[T]) ApplyChangeset(ctx context.Context, patch *Changeset[T]) (*UpdateResult, error) {
	q := mq.Clone()
	if q.err != nil {
		return nil, q.err
	}
	if patch == nil {
		return nil, ErrNilDecodeTarget
	}
	updateDoc, err := patch.BuildUpdate()
	if err != nil {
		return nil, err
	}
	if err := q.ensureWriteRestricted(); err != nil {
		return nil, err
	}
	filterDoc, err := q.buildEffectiveFilter()
	if err != nil {
		return nil, err
	}
	ctx = q.effectiveContext(ctx)
	if len(updateDoc) == 0 {
		return &UpdateResult{}, nil
	}
	if q.limit == 1 {
		return q.db.Collection(q.collName).UpdateOne(ctx, filterDoc, updateDoc)
	}
	return q.db.Collection(q.collName).UpdateMany(ctx, filterDoc, updateDoc)
}

// ApplyPatch applies a typed Changeset[T] to a single document identified by id (`_id`),
// safely updating only the patched fields without overwriting unprojected fields.
func (mq *ModelQuery[T]) ApplyPatch(ctx context.Context, id any, patch *Changeset[T]) (*UpdateResult, error) {
	if mq.err != nil {
		return nil, mq.err
	}
	if patch == nil {
		return nil, ErrNilDecodeTarget
	}
	updateDoc, err := patch.BuildUpdate()
	if err != nil {
		return nil, err
	}
	pkName := "_id"
	if mq.meta != nil && mq.meta.PrimaryField != nil {
		pkName = mq.meta.PrimaryField.BSONName
	}
	q := mq.WhereEq(pkName, id)
	filterDoc, err := q.buildEffectiveFilter()
	if err != nil {
		return nil, err
	}
	ctx = q.effectiveContext(ctx)
	if len(updateDoc) == 0 {
		cnt, err := q.db.Collection(q.collName).CountDocuments(ctx, filterDoc, CountOptions{Limit: 1})
		if err != nil {
			return nil, err
		}
		if cnt == 0 {
			return nil, ErrNoDocuments
		}
		return &UpdateResult{MatchedCount: 1, ModifiedCount: 0}, nil
	}
	ur, err := q.db.Collection(q.collName).UpdateOne(ctx, filterDoc, updateDoc)
	if err != nil {
		return nil, err
	}
	if ur.MatchedCount == 0 {
		return nil, ErrNoDocuments
	}
	return ur, nil
}

// UpdatePatch applies a typed Changeset[T] across all documents matching the query filter.
func (mq *ModelQuery[T]) UpdatePatch(ctx context.Context, patch *Changeset[T]) (*UpdateResult, error) {
	return mq.ApplyChangeset(ctx, patch)
}

// ApplyPatch applies patch to the document with primary key id via the repository.
func (r *Repository[T]) ApplyPatch(ctx context.Context, id any, patch *Changeset[T]) (*UpdateResult, error) {
	return r.Query().ApplyPatch(ctx, id, patch)
}

// ApplyChangeset applies patch via a repository query scoped to id.
func (r *Repository[T]) ApplyChangeset(ctx context.Context, id any, patch *Changeset[T]) (*UpdateResult, error) {
	return r.Query().ApplyPatch(ctx, id, patch)
}
