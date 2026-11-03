package rawmongo

import (
	"context"
	"fmt"
	"reflect"
	"strings"
)

// LoadRelations lazily/on-demand resolves one or more relationships on a model pointer (*T),
// slice of models ([]T), or slice of model pointers ([]*T) using batched N+1-free queries.
func LoadRelations[T any](ctx context.Context, db *Database, target any, relations ...string) error {
	if db == nil || target == nil || len(relations) == 0 {
		return nil
	}
	var relList []string
	for _, r := range relations {
		for _, part := range strings.Split(r, ",") {
			if clean := strings.TrimSpace(part); clean != "" {
				relList = append(relList, clean)
			}
		}
	}
	if len(relList) == 0 {
		return nil
	}

	rv := reflect.ValueOf(target)
	if !rv.IsValid() {
		return ErrNilDecodeTarget
	}

	// Case 1: *T (single model pointer)
	if rv.Kind() == reflect.Pointer && rv.Elem().Kind() == reflect.Struct {
		elem := rv.Elem()
		meta, err := inspectModelMeta(elem.Type())
		if err != nil {
			return err
		}
		return loadRelationsReflect(ctx, db, meta, []reflect.Value{elem}, relList)
	}

	// Case 2: *[]T or *[]*T
	if rv.Kind() == reflect.Pointer && rv.Elem().Kind() == reflect.Slice {
		rv = rv.Elem()
	}

	// Case 3: []T or []*T
	if rv.Kind() == reflect.Slice {
		if rv.Len() == 0 {
			return nil
		}
		var zero T
		meta, err := inspectModelMeta(reflect.TypeOf(zero))
		if err != nil {
			return err
		}
		vals := make([]reflect.Value, 0, rv.Len())
		for i := 0; i < rv.Len(); i++ {
			el := rv.Index(i)
			for el.Kind() == reflect.Pointer {
				if el.IsNil() {
					break
				}
				el = el.Elem()
			}
			if el.Kind() == reflect.Struct {
				vals = append(vals, el)
			}
		}
		return loadRelationsReflect(ctx, db, meta, vals, relList)
	}

	return fmt.Errorf("%w: unsupported target %T for LoadRelations", ErrInvalidRelationship, target)
}

func (mq *ModelQuery[T]) eagerLoadRelations(ctx context.Context, items []T) error {
	if len(items) == 0 || len(mq.preloads) == 0 || mq.meta == nil {
		return nil
	}
	vals := make([]reflect.Value, len(items))
	for i := range items {
		vals[i] = reflect.ValueOf(&items[i]).Elem()
	}
	return loadRelationsReflect(ctx, mq.db, mq.meta, vals, mq.preloads)
}

func loadRelationsReflect(ctx context.Context, db *Database, parentMeta *modelMeta, parents []reflect.Value, relations []string) error {
	if len(parents) == 0 || len(relations) == 0 || parentMeta == nil {
		return nil
	}

	// Group top-level relations and any nested dot-relations (e.g., "Posts.Comments").
	var topOrder []string
	nestedMap := make(map[string][]string)
	seenTop := make(map[string]bool)

	for _, rel := range relations {
		top := rel
		sub := ""
		if dot := strings.IndexByte(rel, '.'); dot >= 0 {
			top = strings.TrimSpace(rel[:dot])
			sub = strings.TrimSpace(rel[dot+1:])
		}
		if top == "" {
			continue
		}
		if !seenTop[top] {
			seenTop[top] = true
			topOrder = append(topOrder, top)
		}
		if sub != "" {
			nestedMap[top] = append(nestedMap[top], sub)
		}
	}

	for _, relName := range topOrder {
		// Check if it is an embedded field first (embedded fields are already populated by BSON decoding).
		if fm, ok := parentMeta.ByStructName[relName]; ok && fm.RelKind == relEmbedded {
			continue
		}
		if fm, ok := parentMeta.ByBSONName[relName]; ok && fm.RelKind == relEmbedded {
			continue
		}

		relField := findRelationField(parentMeta, relName)
		if relField == nil {
			return fmt.Errorf("%w: unknown relationship %q on model %s", ErrInvalidRelationship, relName, parentMeta.StructType.Name())
		}

		targetMeta, isSlice, elemIsPtr, err := resolveRelationTargetMeta(relField)
		if err != nil {
			return err
		}
		targetColl := targetMeta.CollectionName
		if relField.RelTargetColl != "" {
			targetColl = relField.RelTargetColl
		}

		switch relField.RelKind {
		case relHasOne, relHasMany:
			if err := loadHasOneOrMany(ctx, db, parentMeta, parents, relField, targetMeta, targetColl, isSlice, elemIsPtr); err != nil {
				return err
			}
		case relBelongsTo:
			if err := loadBelongsTo(ctx, db, parentMeta, parents, relField, targetMeta, targetColl, elemIsPtr); err != nil {
				return err
			}
		case relManyToMany:
			if err := loadManyToMany(ctx, db, parentMeta, parents, relField, targetMeta, targetColl, elemIsPtr); err != nil {
				return err
			}
		}

		// If nested relations were requested (e.g. "Posts.Comments"), gather child structs and recurse!
		if subs := nestedMap[relName]; len(subs) > 0 {
			var childVals []reflect.Value
			for _, pv := range parents {
				fv, ok := fieldByIndexRead(pv, relField.Index)
				if !ok {
					continue
				}
				if isSlice {
					for i := 0; i < fv.Len(); i++ {
						el := fv.Index(i)
						if el.Kind() == reflect.Pointer {
							if el.IsNil() {
								continue
							}
							el = el.Elem()
						}
						if el.Kind() == reflect.Struct {
							childVals = append(childVals, el)
						}
					}
				} else {
					el := fv
					if el.Kind() == reflect.Pointer {
						if el.IsNil() {
							continue
						}
						el = el.Elem()
					}
					if el.Kind() == reflect.Struct {
						childVals = append(childVals, el)
					}
				}
			}
			if len(childVals) > 0 {
				if err := loadRelationsReflect(ctx, db, targetMeta, childVals, subs); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func findRelationField(meta *modelMeta, name string) *modelFieldMeta {
	if fm, ok := meta.Relations[name]; ok {
		return fm
	}
	if fm, ok := meta.Relations[strings.ToLower(name)]; ok {
		return fm
	}
	if fm, ok := meta.Relations[toSnakeCaseName(name)]; ok {
		return fm
	}
	return nil
}

func resolveRelationTargetMeta(relField *modelFieldMeta) (targetMeta *modelMeta, isSlice bool, elemIsPtr bool, err error) {
	ft := relField.FieldType
	if ft.Kind() == reflect.Slice {
		isSlice = true
		elem := ft.Elem()
		if elem.Kind() == reflect.Pointer {
			elemIsPtr = true
			elem = elem.Elem()
		}
		targetMeta, err = inspectModelMeta(elem)
		return targetMeta, isSlice, elemIsPtr, err
	}
	if ft.Kind() == reflect.Pointer {
		elemIsPtr = true
		ft = ft.Elem()
	}
	targetMeta, err = inspectModelMeta(ft)
	return targetMeta, false, elemIsPtr, err
}

func resolveParentFieldMeta(meta *modelMeta, name string) *modelFieldMeta {
	if name == "" {
		return meta.PrimaryField
	}
	if fm, ok := meta.ByBSONName[name]; ok {
		return fm
	}
	if fm, ok := meta.ByStructName[name]; ok {
		return fm
	}
	if fm, ok := meta.ByStructName[strings.ToLower(name)]; ok {
		return fm
	}
	return nil
}

func loadHasOneOrMany(
	ctx context.Context,
	db *Database,
	parentMeta *modelMeta,
	parents []reflect.Value,
	relField *modelFieldMeta,
	targetMeta *modelMeta,
	targetColl string,
	isSlice bool,
	elemIsPtr bool,
) error {
	localKey := relField.LocalKey
	if localKey == "" {
		if parentMeta.PrimaryField != nil {
			localKey = parentMeta.PrimaryField.BSONName
		} else {
			localKey = "_id"
		}
	}
	foreignKey := relField.ForeignKey
	if foreignKey == "" {
		foreignKey = singularSnake(parentMeta.CollectionName) + "_id"
	}

	parentKeyField := resolveParentFieldMeta(parentMeta, localKey)
	if parentKeyField == nil {
		return fmt.Errorf("%w: local_key %q not found on %s", ErrInvalidRelationship, localKey, parentMeta.StructType.Name())
	}
	targetFKField := resolveParentFieldMeta(targetMeta, foreignKey)
	if targetFKField == nil {
		return fmt.Errorf("%w: foreign_key %q not found on target %s", ErrInvalidRelationship, foreignKey, targetMeta.StructType.Name())
	}

	var keys []any
	seen := make(map[string]bool, len(parents))
	for _, pv := range parents {
		kv, ok := fieldByIndexRead(pv, parentKeyField.Index)
		if !ok || kv.IsZero() {
			continue
		}
		kStr := relationKeyString(kv)
		if !seen[kStr] {
			seen[kStr] = true
			keys = append(keys, derefInterface(kv))
		}
	}
	if len(keys) == 0 {
		return nil
	}

	filter := D{{Key: targetFKField.BSONName, Value: D{{Key: "$in", Value: keys}}}}
	if targetMeta.SoftDeleteField != nil {
		filter = append(filter, E{Key: targetMeta.SoftDeleteField.BSONName, Value: Null{}})
	}

	cur, err := db.Collection(targetColl).Find(ctx, filter)
	if err != nil {
		return err
	}
	defer func() { _ = cur.Close(ctx) }()

	grouped := make(map[string][]reflect.Value)
	for cur.Next(ctx) {
		childPtr := reflect.New(targetMeta.StructType)
		if err := cur.Decode(childPtr.Interface()); err != nil {
			return err
		}
		childElem := childPtr.Elem()
		fkv, ok := fieldByIndexRead(childElem, targetFKField.Index)
		if !ok || fkv.IsZero() {
			continue
		}
		kStr := relationKeyString(fkv)
		grouped[kStr] = append(grouped[kStr], childElem)
	}
	if err := cur.Err(); err != nil {
		return err
	}

	for _, pv := range parents {
		kv, ok := fieldByIndexRead(pv, parentKeyField.Index)
		dest := fieldByIndexAlloc(pv, relField.Index)
		if !dest.CanSet() {
			continue
		}
		if !ok || kv.IsZero() {
			continue
		}
		matches := grouped[relationKeyString(kv)]
		if isSlice {
			sliceVal := reflect.MakeSlice(relField.FieldType, 0, len(matches))
			for _, m := range matches {
				if elemIsPtr {
					ptr := reflect.New(targetMeta.StructType)
					ptr.Elem().Set(m)
					sliceVal = reflect.Append(sliceVal, ptr)
				} else {
					sliceVal = reflect.Append(sliceVal, m)
				}
			}
			dest.Set(sliceVal)
		} else if len(matches) > 0 {
			if elemIsPtr {
				ptr := reflect.New(targetMeta.StructType)
				ptr.Elem().Set(matches[0])
				dest.Set(ptr)
			} else {
				dest.Set(matches[0])
			}
		} else if elemIsPtr {
			dest.Set(reflect.Zero(relField.FieldType))
		}
	}
	return nil
}

func loadBelongsTo(
	ctx context.Context,
	db *Database,
	parentMeta *modelMeta,
	parents []reflect.Value,
	relField *modelFieldMeta,
	targetMeta *modelMeta,
	targetColl string,
	elemIsPtr bool,
) error {
	foreignKey := relField.ForeignKey
	if foreignKey == "" {
		candidate := toSnakeCaseName(relField.StructFieldName) + "_id"
		if resolveParentFieldMeta(parentMeta, candidate) != nil {
			foreignKey = candidate
		} else {
			foreignKey = singularSnake(targetColl) + "_id"
		}
	}
	ownerKey := relField.LocalKey
	if ownerKey == "" {
		if targetMeta.PrimaryField != nil {
			ownerKey = targetMeta.PrimaryField.BSONName
		} else {
			ownerKey = "_id"
		}
	}

	parentFKField := resolveParentFieldMeta(parentMeta, foreignKey)
	if parentFKField == nil {
		return fmt.Errorf("%w: foreign_key %q not found on %s", ErrInvalidRelationship, foreignKey, parentMeta.StructType.Name())
	}
	targetOwnerField := resolveParentFieldMeta(targetMeta, ownerKey)
	if targetOwnerField == nil {
		return fmt.Errorf("%w: owner_key %q not found on target %s", ErrInvalidRelationship, ownerKey, targetMeta.StructType.Name())
	}

	var keys []any
	seen := make(map[string]bool, len(parents))
	for _, pv := range parents {
		fkv, ok := fieldByIndexRead(pv, parentFKField.Index)
		if !ok || fkv.IsZero() {
			continue
		}
		kStr := relationKeyString(fkv)
		if !seen[kStr] {
			seen[kStr] = true
			keys = append(keys, derefInterface(fkv))
		}
	}
	if len(keys) == 0 {
		return nil
	}

	filter := D{{Key: targetOwnerField.BSONName, Value: D{{Key: "$in", Value: keys}}}}
	if targetMeta.SoftDeleteField != nil {
		filter = append(filter, E{Key: targetMeta.SoftDeleteField.BSONName, Value: Null{}})
	}

	cur, err := db.Collection(targetColl).Find(ctx, filter)
	if err != nil {
		return err
	}
	defer func() { _ = cur.Close(ctx) }()

	byKey := make(map[string]reflect.Value)
	for cur.Next(ctx) {
		targetPtr := reflect.New(targetMeta.StructType)
		if err := cur.Decode(targetPtr.Interface()); err != nil {
			return err
		}
		targetElem := targetPtr.Elem()
		okv, ok := fieldByIndexRead(targetElem, targetOwnerField.Index)
		if !ok || okv.IsZero() {
			continue
		}
		byKey[relationKeyString(okv)] = targetElem
	}
	if err := cur.Err(); err != nil {
		return err
	}

	for _, pv := range parents {
		dest := fieldByIndexAlloc(pv, relField.Index)
		if !dest.CanSet() {
			continue
		}
		fkv, ok := fieldByIndexRead(pv, parentFKField.Index)
		if !ok || fkv.IsZero() {
			if elemIsPtr {
				dest.Set(reflect.Zero(relField.FieldType))
			}
			continue
		}
		if match, found := byKey[relationKeyString(fkv)]; found {
			if elemIsPtr {
				ptr := reflect.New(targetMeta.StructType)
				ptr.Elem().Set(match)
				dest.Set(ptr)
			} else {
				dest.Set(match)
			}
		} else if elemIsPtr {
			dest.Set(reflect.Zero(relField.FieldType))
		}
	}
	return nil
}

func loadManyToMany(
	ctx context.Context,
	db *Database,
	parentMeta *modelMeta,
	parents []reflect.Value,
	relField *modelFieldMeta,
	targetMeta *modelMeta,
	targetColl string,
	elemIsPtr bool,
) error {
	// Determine if parent holds an array of reference IDs (Pattern A, idiomatic MongoDB)
	// or if target documents hold an array of parent IDs (Pattern B).
	refFieldName := relField.ReferencesField
	if refFieldName == "" {
		refFieldName = relField.ForeignKey
	}
	var parentRefSliceField *modelFieldMeta
	if refFieldName != "" {
		parentRefSliceField = resolveParentFieldMeta(parentMeta, refFieldName)
	}
	if parentRefSliceField == nil {
		c1 := singularSnake(toSnakeCaseName(relField.StructFieldName)) + "_ids"
		parentRefSliceField = resolveParentFieldMeta(parentMeta, c1)
	}
	if parentRefSliceField == nil {
		c2 := singularSnake(targetColl) + "_ids"
		parentRefSliceField = resolveParentFieldMeta(parentMeta, c2)
	}

	targetPK := relField.LocalKey
	if targetPK == "" {
		if targetMeta.PrimaryField != nil {
			targetPK = targetMeta.PrimaryField.BSONName
		} else {
			targetPK = "_id"
		}
	}
	targetKeyField := resolveParentFieldMeta(targetMeta, targetPK)
	if targetKeyField == nil {
		return fmt.Errorf("%w: target key %q not found on %s", ErrInvalidRelationship, targetPK, targetMeta.StructType.Name())
	}

	// Pattern A: Parent holds slice of target IDs (e.g., TagIDs []ObjectID / RoleIDs []string)
	if parentRefSliceField != nil && parentRefSliceField.FieldType.Kind() == reflect.Slice {
		var allKeys []any
		seen := make(map[string]bool)
		for _, pv := range parents {
			sv, ok := fieldByIndexRead(pv, parentRefSliceField.Index)
			if !ok || sv.Kind() != reflect.Slice {
				continue
			}
			for i := 0; i < sv.Len(); i++ {
				item := sv.Index(i)
				if item.IsZero() {
					continue
				}
				kStr := relationKeyString(item)
				if !seen[kStr] {
					seen[kStr] = true
					allKeys = append(allKeys, derefInterface(item))
				}
			}
		}

		byKey := make(map[string]reflect.Value, len(allKeys))
		if len(allKeys) > 0 {
			filter := D{{Key: targetKeyField.BSONName, Value: D{{Key: "$in", Value: allKeys}}}}
			if targetMeta.SoftDeleteField != nil {
				filter = append(filter, E{Key: targetMeta.SoftDeleteField.BSONName, Value: Null{}})
			}
			cur, err := db.Collection(targetColl).Find(ctx, filter)
			if err != nil {
				return err
			}
			defer func() { _ = cur.Close(ctx) }()

			for cur.Next(ctx) {
				targetPtr := reflect.New(targetMeta.StructType)
				if err := cur.Decode(targetPtr.Interface()); err != nil {
					return err
				}
				targetElem := targetPtr.Elem()
				tkv, ok := fieldByIndexRead(targetElem, targetKeyField.Index)
				if !ok || tkv.IsZero() {
					continue
				}
				byKey[relationKeyString(tkv)] = targetElem
			}
			if err := cur.Err(); err != nil {
				return err
			}
		}

		for _, pv := range parents {
			dest := fieldByIndexAlloc(pv, relField.Index)
			if !dest.CanSet() {
				continue
			}
			sv, ok := fieldByIndexRead(pv, parentRefSliceField.Index)
			if !ok || sv.Kind() != reflect.Slice || sv.Len() == 0 {
				dest.Set(reflect.MakeSlice(relField.FieldType, 0, 0))
				continue
			}
			sliceVal := reflect.MakeSlice(relField.FieldType, 0, sv.Len())
			for i := 0; i < sv.Len(); i++ {
				kStr := relationKeyString(sv.Index(i))
				match, found := byKey[kStr]
				if !found {
					// Predictably skip missing or soft-deleted reference IDs without error.
					continue
				}
				if elemIsPtr {
					ptr := reflect.New(targetMeta.StructType)
					ptr.Elem().Set(match)
					sliceVal = reflect.Append(sliceVal, ptr)
				} else {
					sliceVal = reflect.Append(sliceVal, match)
				}
			}
			dest.Set(sliceVal)
		}
		return nil
	}

	// Pattern B: Target holds slice of parent IDs (e.g., ForeignKey on target)
	foreignKey := relField.ForeignKey
	if foreignKey == "" {
		foreignKey = singularSnake(parentMeta.CollectionName) + "_ids"
	}
	targetFKSliceField := resolveParentFieldMeta(targetMeta, foreignKey)
	if targetFKSliceField == nil || targetFKSliceField.FieldType.Kind() != reflect.Slice {
		return fmt.Errorf("%w: many_to_many relationship %q requires a reference ID slice on parent or target", ErrInvalidRelationship, relField.StructFieldName)
	}
	parentPKField := parentMeta.PrimaryField
	if parentPKField == nil {
		return fmt.Errorf("%w: parent primary key not found on %s", ErrInvalidRelationship, parentMeta.StructType.Name())
	}

	var pKeys []any
	seen := make(map[string]bool)
	for _, pv := range parents {
		kv, ok := fieldByIndexRead(pv, parentPKField.Index)
		if !ok || kv.IsZero() {
			continue
		}
		kStr := relationKeyString(kv)
		if !seen[kStr] {
			seen[kStr] = true
			pKeys = append(pKeys, derefInterface(kv))
		}
	}
	if len(pKeys) == 0 {
		return nil
	}

	filter := D{{Key: targetFKSliceField.BSONName, Value: D{{Key: "$in", Value: pKeys}}}}
	if targetMeta.SoftDeleteField != nil {
		filter = append(filter, E{Key: targetMeta.SoftDeleteField.BSONName, Value: Null{}})
	}
	cur, err := db.Collection(targetColl).Find(ctx, filter)
	if err != nil {
		return err
	}
	defer func() { _ = cur.Close(ctx) }()

	grouped := make(map[string][]reflect.Value)
	for cur.Next(ctx) {
		targetPtr := reflect.New(targetMeta.StructType)
		if err := cur.Decode(targetPtr.Interface()); err != nil {
			return err
		}
		targetElem := targetPtr.Elem()
		fkv, ok := fieldByIndexRead(targetElem, targetFKSliceField.Index)
		if !ok || fkv.Kind() != reflect.Slice {
			continue
		}
		for i := 0; i < fkv.Len(); i++ {
			kStr := relationKeyString(fkv.Index(i))
			grouped[kStr] = append(grouped[kStr], targetElem)
		}
	}
	if err := cur.Err(); err != nil {
		return err
	}

	for _, pv := range parents {
		dest := fieldByIndexAlloc(pv, relField.Index)
		if !dest.CanSet() {
			continue
		}
		kv, ok := fieldByIndexRead(pv, parentPKField.Index)
		if !ok || kv.IsZero() {
			dest.Set(reflect.MakeSlice(relField.FieldType, 0, 0))
			continue
		}
		matches := grouped[relationKeyString(kv)]
		sliceVal := reflect.MakeSlice(relField.FieldType, 0, len(matches))
		for _, m := range matches {
			if elemIsPtr {
				ptr := reflect.New(targetMeta.StructType)
				ptr.Elem().Set(m)
				sliceVal = reflect.Append(sliceVal, ptr)
			} else {
				sliceVal = reflect.Append(sliceVal, m)
			}
		}
		dest.Set(sliceVal)
	}
	return nil
}

func (mq *ModelQuery[T]) buildLookupStages() ([]D, error) {
	if mq.meta == nil || len(mq.lookups) == 0 {
		return nil, nil
	}
	var stages []D
	for _, relName := range mq.lookups {
		relField := findRelationField(mq.meta, relName)
		if relField == nil {
			return nil, fmt.Errorf("%w: unknown relationship %q on model %s for WithLookup", ErrInvalidRelationship, relName, mq.meta.StructType.Name())
		}
		targetMeta, isSlice, _, err := resolveRelationTargetMeta(relField)
		if err != nil {
			return nil, err
		}
		fromColl := targetMeta.CollectionName
		if relField.RelTargetColl != "" {
			fromColl = relField.RelTargetColl
		}
		asField := relField.BSONName

		var localField, foreignField string
		switch relField.RelKind {
		case relHasOne, relHasMany:
			localField = relField.LocalKey
			if localField == "" {
				if mq.meta.PrimaryField != nil {
					localField = mq.meta.PrimaryField.BSONName
				} else {
					localField = "_id"
				}
			} else if fm := resolveParentFieldMeta(mq.meta, localField); fm != nil {
				localField = fm.BSONName
			}
			foreignField = relField.ForeignKey
			if foreignField == "" {
				foreignField = singularSnake(mq.meta.CollectionName) + "_id"
			} else if fm := resolveParentFieldMeta(targetMeta, foreignField); fm != nil {
				foreignField = fm.BSONName
			}
		case relBelongsTo:
			localField = relField.ForeignKey
			if localField == "" {
				c := toSnakeCaseName(relField.StructFieldName) + "_id"
				if fm := resolveParentFieldMeta(mq.meta, c); fm != nil {
					localField = fm.BSONName
				} else {
					localField = singularSnake(fromColl) + "_id"
				}
			} else if fm := resolveParentFieldMeta(mq.meta, localField); fm != nil {
				localField = fm.BSONName
			}
			foreignField = relField.LocalKey
			if foreignField == "" {
				if targetMeta.PrimaryField != nil {
					foreignField = targetMeta.PrimaryField.BSONName
				} else {
					foreignField = "_id"
				}
			} else if fm := resolveParentFieldMeta(targetMeta, foreignField); fm != nil {
				foreignField = fm.BSONName
			}
		case relManyToMany:
			refName := relField.ReferencesField
			if refName == "" {
				refName = relField.ForeignKey
			}
			if refName != "" {
				if fm := resolveParentFieldMeta(mq.meta, refName); fm != nil {
					localField = fm.BSONName
				}
			}
			if localField == "" {
				c1 := singularSnake(toSnakeCaseName(relField.StructFieldName)) + "_ids"
				if fm := resolveParentFieldMeta(mq.meta, c1); fm != nil {
					localField = fm.BSONName
				} else {
					c2 := singularSnake(fromColl) + "_ids"
					if fm := resolveParentFieldMeta(mq.meta, c2); fm != nil {
						localField = fm.BSONName
					}
				}
			}
			foreignField = relField.LocalKey
			if foreignField == "" {
				if targetMeta.PrimaryField != nil {
					foreignField = targetMeta.PrimaryField.BSONName
				} else {
					foreignField = "_id"
				}
			}
		default:
			continue
		}

		lookupDoc := D{
			{Key: "from", Value: fromColl},
			{Key: "localField", Value: localField},
			{Key: "foreignField", Value: foreignField},
			{Key: "as", Value: asField},
		}
		stages = append(stages, D{{Key: "$lookup", Value: lookupDoc}})

		// For singular relationships (HasOne, BelongsTo), unwind with preserveNullAndEmptyArrays
		// so the BSON decoder decodes a single embedded document into *Target / Target.
		if !isSlice {
			stages = append(stages, D{{Key: "$unwind", Value: D{
				{Key: "path", Value: "$" + asField},
				{Key: "preserveNullAndEmptyArrays", Value: true},
			}}})
		}
	}
	return stages, nil
}

func relationKeyString(rv reflect.Value) string {
	for rv.Kind() == reflect.Pointer {
		if rv.IsNil() {
			return ""
		}
		rv = rv.Elem()
	}
	if !rv.IsValid() {
		return ""
	}
	switch v := rv.Interface().(type) {
	case ObjectID:
		return "oid:" + v.Hex()
	case UUID:
		return "uuid:" + v.String()
	case string:
		return "str:" + v
	default:
		return fmt.Sprintf("%T:%v", v, v)
	}
}

func derefInterface(rv reflect.Value) any {
	for rv.Kind() == reflect.Pointer {
		if rv.IsNil() {
			return nil
		}
		rv = rv.Elem()
	}
	return rv.Interface()
}
