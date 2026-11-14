package rawmongo

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// CollectionNamer may be implemented by a model struct to specify a custom MongoDB collection name.
type CollectionNamer interface {
	CollectionName() string
}

// ModelIndexer may be implemented by a model struct to declare compound or specialized IndexModels.
type ModelIndexer interface {
	ModelIndexes() []IndexModel
}

// ModelValidator may be implemented by a model struct to run custom validation logic before persistence.
type ModelValidator interface {
	ValidateModel(ctx context.Context) error
}

// FillableModel may be implemented by a model struct to declare explicit mass-assignable field names.
type FillableModel interface {
	FillableFields() []string
}

// GuardedModel may be implemented by a model struct to declare fields blocked from mass assignment.
type GuardedModel interface {
	GuardedFields() []string
}

// Model lifecycle hook interfaces.
type BeforeCreateHook interface {
	BeforeCreate(ctx context.Context) error
}

type AfterCreateHook interface {
	AfterCreate(ctx context.Context) error
}

type BeforeUpdateHook interface {
	BeforeUpdate(ctx context.Context) error
}

type AfterUpdateHook interface {
	AfterUpdate(ctx context.Context) error
}

type BeforeSaveHook interface {
	BeforeSave(ctx context.Context) error
}

type AfterSaveHook interface {
	AfterSave(ctx context.Context) error
}

type BeforeDeleteHook interface {
	BeforeDelete(ctx context.Context) error
}

type AfterDeleteHook interface {
	AfterDelete(ctx context.Context) error
}

type AfterCommitCreateHook interface {
	AfterCommitCreate(ctx context.Context) error
}

type AfterCommitUpdateHook interface {
	AfterCommitUpdate(ctx context.Context) error
}

type AfterCommitSaveHook interface {
	AfterCommitSave(ctx context.Context) error
}

type AfterCommitDeleteHook interface {
	AfterCommitDelete(ctx context.Context) error
}

type AfterFindHook interface {
	AfterFind(ctx context.Context) error
}

// ModelObserver allows registering external lifecycle observers for model type T on a Client
// without modifying the model struct itself.
type ModelObserver[T any] struct {
	BeforeCreate      func(ctx context.Context, model *T) error
	AfterCreate       func(ctx context.Context, model *T) error
	AfterCommitCreate func(ctx context.Context, model *T) error
	BeforeUpdate      func(ctx context.Context, model *T) error
	AfterUpdate       func(ctx context.Context, model *T) error
	AfterCommitUpdate func(ctx context.Context, model *T) error
	BeforeSave        func(ctx context.Context, model *T) error
	AfterSave         func(ctx context.Context, model *T) error
	AfterCommitSave   func(ctx context.Context, model *T) error
	BeforeDelete      func(ctx context.Context, model *T) error
	AfterDelete       func(ctx context.Context, model *T) error
	AfterCommitDelete func(ctx context.Context, model *T) error
	AfterFind         func(ctx context.Context, model *T) error
}

// RegisterObserver registers an external ModelObserver[T] on client.
func RegisterObserver[T any](client *Client, obs ModelObserver[T]) {
	if client == nil {
		return
	}
	var zero T
	meta, err := inspectModelMeta(reflect.TypeOf(zero))
	if err != nil {
		return
	}
	client.observersMu.Lock()
	client.observers[meta.CollectionName] = append(client.observers[meta.CollectionName], obs)
	client.observersMu.Unlock()
}

// ModelValidationError reports field-level validation failures on a model struct.
type ModelValidationError struct {
	Model      string            `json:"model"`
	Violations map[string]string `json:"violations"`
}

func (e *ModelValidationError) Error() string {
	keys := make([]string, 0, len(e.Violations))
	for k := range e.Violations {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	parts := make([]string, len(keys))
	for i, k := range keys {
		parts[i] = k + ": " + e.Violations[k]
	}
	return fmt.Sprintf("%v (%s): %s", ErrModelValidation, e.Model, strings.Join(parts, "; "))
}

func (e *ModelValidationError) Unwrap() error { return ErrModelValidation }

type relationKind string

const (
	relNone           relationKind = ""
	relHasOne         relationKind = "has_one"
	relHasMany        relationKind = "has_many"
	relBelongsTo      relationKind = "belongs_to"
	relManyToMany     relationKind = "many_to_many"
	relEmbedded       relationKind = "embedded"
)

type modelFieldMeta struct {
	StructFieldName string
	Index           []int
	FieldType       reflect.Type
	BSONName        string
	IsPrimary       bool
	Required        bool
	Unique          bool
	Indexed         bool
	Sparse          bool
	Fillable        bool
	Guarded         bool
	TTLDuration     time.Duration
	IndexType       string // "", "text", "2dsphere", "2d", "hashed"
	HasDefault      bool
	DefaultValue    any
	AutoNowAdd      bool
	AutoNow         bool
	SoftDelete      bool
	Trim            bool
	Lowercase       bool
	Uppercase       bool
	MinNum          *float64
	MaxNum          *float64
	AllowedValues   []string
	RelKind         relationKind
	RelTargetColl   string
	ForeignKey      string
	LocalKey        string
	ReferencesField string
}

type modelMeta struct {
	StructType      reflect.Type
	CollectionName  string
	PrimaryField    *modelFieldMeta
	SoftDeleteField *modelFieldMeta
	Fields          []*modelFieldMeta
	ByBSONName      map[string]*modelFieldMeta
	ByStructName    map[string]*modelFieldMeta
	Relations       map[string]*modelFieldMeta
	CustomIndexes   []IndexModel
	HasFillable     bool
	FillableSet     map[string]bool
	GuardedSet      map[string]bool
}

const maxModelMetaCacheEntries = 512

var modelMetaRegistry = newBoundedTypeCache[*modelMeta](maxModelMetaCacheEntries)

func inspectModelMeta(t reflect.Type) (*modelMeta, error) {
	if t == nil {
		return nil, fmt.Errorf("%w: model type is nil", ErrModelValidation)
	}
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t.Kind() != reflect.Struct {
		return nil, fmt.Errorf("%w: model type %v must be a struct", ErrModelValidation, t)
	}
	if cached, ok := modelMetaRegistry.Load(t); ok {
		return cached, nil
	}

	collName := pluralizeSnake(t.Name())
	zeroPtr := reflect.New(t)
	if namer, ok := zeroPtr.Interface().(CollectionNamer); ok {
		if custom := strings.TrimSpace(namer.CollectionName()); custom != "" {
			collName = custom
		}
	} else if namer, ok := zeroPtr.Elem().Interface().(CollectionNamer); ok {
		if custom := strings.TrimSpace(namer.CollectionName()); custom != "" {
			collName = custom
		}
	}

	meta := &modelMeta{
		StructType:     t,
		CollectionName: collName,
		ByBSONName:     make(map[string]*modelFieldMeta),
		ByStructName:   make(map[string]*modelFieldMeta),
		Relations:      make(map[string]*modelFieldMeta),
		FillableSet:    make(map[string]bool),
		GuardedSet:     make(map[string]bool),
	}

	if indexer, ok := zeroPtr.Interface().(ModelIndexer); ok {
		meta.CustomIndexes = indexer.ModelIndexes()
	} else if indexer, ok := zeroPtr.Elem().Interface().(ModelIndexer); ok {
		meta.CustomIndexes = indexer.ModelIndexes()
	}

	parseModelStructFields(t, nil, meta)

	if meta.PrimaryField == nil {
		if idField, ok := meta.ByBSONName["_id"]; ok {
			idField.IsPrimary = true
			meta.PrimaryField = idField
		} else if idField, ok := meta.ByBSONName["id"]; ok {
			idField.IsPrimary = true
			meta.PrimaryField = idField
		}
	}

	for _, fm := range meta.Fields {
		if fm.Fillable {
			meta.HasFillable = true
			meta.FillableSet[fm.BSONName] = true
		}
		if fm.Guarded {
			meta.GuardedSet[fm.BSONName] = true
		}
	}

	var rawFillable, rawGuarded []string
	if fModel, ok := zeroPtr.Interface().(FillableModel); ok {
		rawFillable = fModel.FillableFields()
	} else if fModel, ok := zeroPtr.Elem().Interface().(FillableModel); ok {
		rawFillable = fModel.FillableFields()
	}
	if len(rawFillable) > 0 {
		meta.HasFillable = true
		for _, name := range rawFillable {
			if fm := meta.lookupField(name); fm != nil {
				meta.FillableSet[fm.BSONName] = true
			} else if clean := strings.TrimSpace(name); clean != "" {
				meta.FillableSet[clean] = true
			}
		}
	}

	if gModel, ok := zeroPtr.Interface().(GuardedModel); ok {
		rawGuarded = gModel.GuardedFields()
	} else if gModel, ok := zeroPtr.Elem().Interface().(GuardedModel); ok {
		rawGuarded = gModel.GuardedFields()
	}
	for _, name := range rawGuarded {
		if fm := meta.lookupField(name); fm != nil {
			meta.GuardedSet[fm.BSONName] = true
		} else if clean := strings.TrimSpace(name); clean != "" {
			meta.GuardedSet[clean] = true
		}
	}

	modelMetaRegistry.Store(t, meta)
	return meta, nil
}

func (m *modelMeta) lookupField(field string) *modelFieldMeta {
	if m == nil {
		return nil
	}
	clean := strings.TrimSpace(field)
	if clean == "" {
		return nil
	}
	if strings.EqualFold(clean, "id") && m.PrimaryField != nil {
		return m.PrimaryField
	}
	if fm, ok := m.ByBSONName[clean]; ok {
		return fm
	}
	if fm, ok := m.ByStructName[clean]; ok {
		return fm
	}
	if fm, ok := m.ByStructName[strings.ToLower(clean)]; ok {
		return fm
	}
	snake := toSnakeCaseName(clean)
	if fm, ok := m.ByBSONName[snake]; ok {
		return fm
	}
	return nil
}

func parseModelStructFields(t reflect.Type, prefixIndex []int, meta *modelMeta) {
	for i := 0; i < t.NumField(); i++ {
		sf := t.Field(i)
		if !sf.IsExported() {
			continue
		}
		bsonTag, hasBSON := sf.Tag.Lookup("bson")
		if bsonTag == "-" {
			continue
		}
		mongoTag, hasMongo := sf.Tag.Lookup("mongo")
		if !hasMongo {
			mongoTag, hasMongo = sf.Tag.Lookup("rawmongo")
		}
		if !hasMongo {
			mongoTag, hasMongo = sf.Tag.Lookup("model")
		}
		if mongoTag == "-" {
			continue
		}

		idx := append(append([]int(nil), prefixIndex...), i)
		ft := sf.Type
		for ft.Kind() == reflect.Pointer {
			ft = ft.Elem()
		}

		// Handle anonymous embedded structs or `bson:",inline"` structs.
		isInline := sf.Anonymous && ft.Kind() == reflect.Struct && ft != timeType && ft != oidType && ft != dec128Type && ft != uuidType
		if hasBSON && strings.Contains(bsonTag, ",inline") && ft.Kind() == reflect.Struct {
			isInline = true
		}
		if isInline {
			parseModelStructFields(ft, idx, meta)
			continue
		}

		bsonName := strings.ToLower(sf.Name)
		if hasBSON {
			parts := strings.Split(bsonTag, ",")
			if parts[0] != "" {
				bsonName = parts[0]
			}
		} else if hasMongo {
			bsonName = toSnakeCaseName(sf.Name)
		}

		fm := &modelFieldMeta{
			StructFieldName: sf.Name,
			Index:           idx,
			FieldType:       sf.Type,
			BSONName:        bsonName,
		}

		if hasMongo {
			parts := strings.Split(mongoTag, ",")
			for pIdx, rawPart := range parts {
				opt := strings.TrimSpace(rawPart)
				if opt == "" {
					continue
				}
				if pIdx == 0 && !hasBSON && !strings.Contains(opt, "=") && !isMongoPlanKeyword(strings.ToLower(opt)) {
					fm.BSONName = opt
					continue
				}
				applyMongoFieldOption(fm, opt)
			}
		}

		// Auto-detect conventions for _id, created_at, updated_at, deleted_at.
		if fm.BSONName == "_id" || (strings.EqualFold(sf.Name, "id") && (!hasBSON || fm.BSONName == "_id")) {
			fm.IsPrimary = true
			if !hasBSON {
				fm.BSONName = "_id"
			}
		}
		switch fm.BSONName {
		case "created_at", "createdat":
			fm.AutoNowAdd = true
		case "updated_at", "updatedat":
			fm.AutoNow = true
		case "deleted_at", "deletedat":
			fm.SoftDelete = true
		}

		if fm.RelKind != relNone && fm.RelKind != relEmbedded {
			meta.Relations[sf.Name] = fm
			meta.Relations[strings.ToLower(sf.Name)] = fm
			meta.Relations[fm.BSONName] = fm
			continue
		}

		meta.Fields = append(meta.Fields, fm)
		meta.ByBSONName[fm.BSONName] = fm
		meta.ByStructName[sf.Name] = fm
		meta.ByStructName[strings.ToLower(sf.Name)] = fm
		if fm.IsPrimary && meta.PrimaryField == nil {
			meta.PrimaryField = fm
		}
		if fm.SoftDelete && meta.SoftDeleteField == nil {
			meta.SoftDeleteField = fm
		}
	}
}

func applyMongoFieldOption(fm *modelFieldMeta, opt string) {
	lower := strings.ToLower(opt)
	switch {
	case lower == "primary" || lower == "pk":
		fm.IsPrimary = true
	case lower == "required" || lower == "notnull" || lower == "not_null":
		fm.Required = true
	case lower == "unique":
		fm.Unique = true
		fm.Indexed = true
	case lower == "index":
		fm.Indexed = true
	case lower == "sparse":
		fm.Sparse = true
		fm.Indexed = true
	case lower == "fillable":
		fm.Fillable = true
	case lower == "guarded":
		fm.Guarded = true
	case strings.HasPrefix(lower, "ttl="):
		if d, err := time.ParseDuration(strings.TrimSpace(opt[4:])); err == nil && d > 0 {
			fm.TTLDuration = d
			fm.Indexed = true
		}
	case lower == "text":
		fm.IndexType = "text"
		fm.Indexed = true
	case lower == "2dsphere":
		fm.IndexType = "2dsphere"
		fm.Indexed = true
	case lower == "2d":
		fm.IndexType = "2d"
		fm.Indexed = true
	case lower == "hashed":
		fm.IndexType = "hashed"
		fm.Indexed = true
	case lower == "auto_now_add":
		fm.AutoNowAdd = true
	case lower == "auto_now":
		fm.AutoNow = true
	case lower == "soft_delete":
		fm.SoftDelete = true
	case lower == "trim":
		fm.Trim = true
	case lower == "lowercase":
		fm.Lowercase = true
	case lower == "uppercase":
		fm.Uppercase = true
	case strings.HasPrefix(lower, "default="):
		fm.HasDefault = true
		fm.DefaultValue = parseModelDefault(opt[len("default="):], fm.FieldType)
	case strings.HasPrefix(lower, "min="):
		if v, err := strconv.ParseFloat(strings.TrimSpace(opt[4:]), 64); err == nil {
			fm.MinNum = &v
		}
	case strings.HasPrefix(lower, "max="):
		if v, err := strconv.ParseFloat(strings.TrimSpace(opt[4:]), 64); err == nil {
			fm.MaxNum = &v
		}
	case strings.HasPrefix(lower, "in="):
		rawList := opt[3:]
		for _, item := range strings.Split(rawList, "|") {
			if clean := strings.TrimSpace(item); clean != "" {
				fm.AllowedValues = append(fm.AllowedValues, clean)
			}
		}
	case lower == "embedded" || lower == "embedded_many":
		fm.RelKind = relEmbedded
	case lower == "has_one":
		fm.RelKind = relHasOne
	case strings.HasPrefix(lower, "has_one="):
		fm.RelKind = relHasOne
		fm.RelTargetColl = strings.TrimSpace(opt[len("has_one="):])
	case lower == "has_many":
		fm.RelKind = relHasMany
	case strings.HasPrefix(lower, "has_many="):
		fm.RelKind = relHasMany
		fm.RelTargetColl = strings.TrimSpace(opt[len("has_many="):])
	case lower == "belongs_to":
		fm.RelKind = relBelongsTo
	case strings.HasPrefix(lower, "belongs_to="):
		fm.RelKind = relBelongsTo
		fm.RelTargetColl = strings.TrimSpace(opt[len("belongs_to="):])
	case lower == "many_to_many" || lower == "belongs_to_many" || lower == "references_many":
		fm.RelKind = relManyToMany
	case strings.HasPrefix(lower, "many_to_many="):
		fm.RelKind = relManyToMany
		fm.RelTargetColl = strings.TrimSpace(opt[len("many_to_many="):])
	case strings.HasPrefix(lower, "references_many="):
		fm.RelKind = relManyToMany
		fm.RelTargetColl = strings.TrimSpace(opt[len("references_many="):])
	case strings.HasPrefix(lower, "foreign_key="):
		fm.ForeignKey = strings.TrimSpace(opt[len("foreign_key="):])
	case strings.HasPrefix(lower, "local_key="):
		fm.LocalKey = strings.TrimSpace(opt[len("local_key="):])
	case strings.HasPrefix(lower, "owner_key="):
		fm.LocalKey = strings.TrimSpace(opt[len("owner_key="):])
	case strings.HasPrefix(lower, "references="):
		fm.ReferencesField = strings.TrimSpace(opt[len("references="):])
	}
}

func parseModelDefault(raw string, ft reflect.Type) any {
	for ft.Kind() == reflect.Pointer {
		ft = ft.Elem()
	}
	switch ft.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		if n, err := strconv.ParseInt(raw, 10, 64); err == nil {
			return n
		}
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		if u, err := strconv.ParseUint(raw, 10, 64); err == nil {
			return u
		}
	case reflect.Float32, reflect.Float64:
		if f, err := strconv.ParseFloat(raw, 64); err == nil {
			return f
		}
	case reflect.Bool:
		if b, err := strconv.ParseBool(raw); err == nil {
			return b
		}
	}
	return raw
}

func pluralizeSnake(name string) string {
	snake := toSnakeCaseName(name)
	if snake == "" {
		return "documents"
	}
	if strings.HasSuffix(snake, "y") && len(snake) > 1 {
		prev := snake[len(snake)-2]
		if prev != 'a' && prev != 'e' && prev != 'i' && prev != 'o' && prev != 'u' {
			return snake[:len(snake)-1] + "ies"
		}
	}
	if strings.HasSuffix(snake, "s") || strings.HasSuffix(snake, "x") || strings.HasSuffix(snake, "ch") || strings.HasSuffix(snake, "sh") {
		return snake + "es"
	}
	return snake + "s"
}

func singularSnake(coll string) string {
	if strings.HasSuffix(coll, "ies") && len(coll) > 3 {
		return coll[:len(coll)-3] + "y"
	}
	if strings.HasSuffix(coll, "ses") || strings.HasSuffix(coll, "xes") {
		return coll[:len(coll)-2]
	}
	if strings.HasSuffix(coll, "s") && len(coll) > 1 {
		return coll[:len(coll)-1]
	}
	return coll
}

func newPrefixedStringID(prefix string) string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	if prefix == "" {
		return hex.EncodeToString(b[:])
	}
	return prefix + "_" + hex.EncodeToString(b[:6])
}

// prepareModelForSave applies field defaults (when isCreate is true), string transformations
// (trim, lowercase, uppercase), primary key generation (when isCreate is true), and timestamps.
func prepareModelForSave(rv reflect.Value, meta *modelMeta, isCreate bool) {
	now := time.Now().UTC().Truncate(time.Millisecond)
	for _, fm := range meta.Fields {
		fv := fieldByIndexAlloc(rv, fm.Index)
		if !fv.CanSet() {
			continue
		}

		// Primary key auto-generation on Create
		if isCreate && fm.IsPrimary && fv.IsZero() {
			switch fv.Type() {
			case oidType:
				fv.Set(reflect.ValueOf(NewObjectID()))
			case uuidType:
				if u, err := NewUUIDV4(); err == nil {
					fv.Set(reflect.ValueOf(u))
				}
			default:
				if fv.Kind() == reflect.String {
					fv.SetString(newPrefixedStringID(singularSnake(meta.CollectionName)))
				}
			}
		}

		// Apply default value on Create when field is zero
		if isCreate && fm.HasDefault && fv.IsZero() {
			assignDefaultToField(fv, fm.DefaultValue)
		}

		// Apply string transformations
		if fm.Trim || fm.Lowercase || fm.Uppercase {
			applyStringTransforms(fv, fm.Trim, fm.Lowercase, fm.Uppercase)
		}

		// Apply automatic timestamps
		if (isCreate && fm.AutoNowAdd) || fm.AutoNow {
			if fv.Type() == timeType {
				if !isCreate || fv.Interface().(time.Time).IsZero() || fm.AutoNow {
					fv.Set(reflect.ValueOf(now))
				}
			} else if fv.Type() == reflect.PointerTo(timeType) {
				if !isCreate || fv.IsNil() || fm.AutoNow {
					cp := now
					fv.Set(reflect.ValueOf(&cp))
				}
			} else if fv.Type() == dateTimeType {
				if dt, err := NewDateTimeFromTime(now); err == nil {
					if !isCreate || fv.Int() == 0 || fm.AutoNow {
						fv.SetInt(int64(dt))
					}
				}
			}
		}
	}
}

func assignDefaultToField(fv reflect.Value, def any) {
	if def == nil || !fv.CanSet() {
		return
	}
	if fv.Kind() == reflect.Pointer {
		ptr := reflect.New(fv.Type().Elem())
		assignDefaultToField(ptr.Elem(), def)
		fv.Set(ptr)
		return
	}
	switch fv.Kind() {
	case reflect.String:
		fv.SetString(fmt.Sprint(def))
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		if n, ok := def.(int64); ok {
			fv.SetInt(n)
		}
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		if u, ok := def.(uint64); ok {
			fv.SetUint(u)
		}
	case reflect.Float32, reflect.Float64:
		if f, ok := def.(float64); ok {
			fv.SetFloat(f)
		}
	case reflect.Bool:
		if b, ok := def.(bool); ok {
			fv.SetBool(b)
		}
	}
}

func applyStringTransforms(fv reflect.Value, trim, lower, upper bool) {
	if fv.Kind() == reflect.Pointer {
		if fv.IsNil() {
			return
		}
		applyStringTransforms(fv.Elem(), trim, lower, upper)
		return
	}
	if fv.Kind() != reflect.String {
		return
	}
	s := fv.String()
	if trim {
		s = strings.TrimSpace(s)
	}
	if lower {
		s = strings.ToLower(s)
	} else if upper {
		s = strings.ToUpper(s)
	}
	fv.SetString(s)
}

// validateModelInstance evaluates declarative struct tag rules and any ModelValidator interface.
func validateModelInstance(ctx context.Context, modelPtr any, rv reflect.Value, meta *modelMeta) error {
	violations := make(map[string]string)
	for _, fm := range meta.Fields {
		fv, ok := fieldByIndexRead(rv, fm.Index)
		if !ok {
			if fm.Required {
				violations[fm.BSONName] = "field is required"
			}
			continue
		}
		isZero := fv.IsZero()
		if fv.Kind() == reflect.String && strings.TrimSpace(fv.String()) == "" {
			isZero = true
		}
		if fm.Required && isZero {
			violations[fm.BSONName] = "field is required"
			continue
		}
		if isZero {
			continue
		}

		actual := fv
		for actual.Kind() == reflect.Pointer {
			if actual.IsNil() {
				break
			}
			actual = actual.Elem()
		}

		// Check min / max (numeric value or string/slice length)
		if fm.MinNum != nil || fm.MaxNum != nil {
			var numVal float64
			hasNum := false
			isLen := false
			switch actual.Kind() {
			case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
				numVal = float64(actual.Int())
				hasNum = true
			case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
				numVal = float64(actual.Uint())
				hasNum = true
			case reflect.Float32, reflect.Float64:
				numVal = actual.Float()
				hasNum = true
			case reflect.String, reflect.Slice, reflect.Array:
				numVal = float64(actual.Len())
				hasNum = true
				isLen = true
			}
			if hasNum {
				if fm.MinNum != nil && numVal < *fm.MinNum {
					if isLen {
						violations[fm.BSONName] = fmt.Sprintf("length must be at least %v", *fm.MinNum)
					} else {
						violations[fm.BSONName] = fmt.Sprintf("must be >= %v", *fm.MinNum)
					}
				}
				if fm.MaxNum != nil && numVal > *fm.MaxNum {
					if isLen {
						violations[fm.BSONName] = fmt.Sprintf("length must be at most %v", *fm.MaxNum)
					} else {
						violations[fm.BSONName] = fmt.Sprintf("must be <= %v", *fm.MaxNum)
					}
				}
			}
		}

		if len(fm.AllowedValues) > 0 {
			sVal := fmt.Sprint(actual.Interface())
			if !slices.Contains(fm.AllowedValues, sVal) {
				violations[fm.BSONName] = fmt.Sprintf("must be one of [%s]", strings.Join(fm.AllowedValues, ", "))
			}
		}
	}

	if len(violations) > 0 {
		return &ModelValidationError{
			Model:      meta.StructType.Name(),
			Violations: violations,
		}
	}

	if v, ok := modelPtr.(ModelValidator); ok {
		if err := v.ValidateModel(ctx); err != nil {
			return fmt.Errorf("%w: %v", ErrModelValidation, err)
		}
	}
	return nil
}

// BuildModelIndexes derives IndexModels from struct model T's `mongo:"..."` tags and ModelIndexer interface.
func BuildModelIndexes[T any]() ([]IndexModel, error) {
	var zero T
	meta, err := inspectModelMeta(reflect.TypeOf(zero))
	if err != nil {
		return nil, err
	}
	var models []IndexModel
	for _, fm := range meta.Fields {
		if fm.IsPrimary && fm.BSONName == "_id" {
			continue
		}
		if !fm.Indexed && !fm.Unique && !fm.Sparse && fm.TTLDuration == 0 && fm.IndexType == "" && !fm.SoftDelete {
			continue
		}
		var keyElem E
		switch fm.IndexType {
		case "text":
			keyElem = TextKey(fm.BSONName)
		case "2dsphere":
			keyElem = Geo2DSphereKey(fm.BSONName)
		case "2d":
			keyElem = Geo2DKey(fm.BSONName)
		case "hashed":
			keyElem = HashedKey(fm.BSONName)
		default:
			keyElem = Asc(fm.BSONName)
		}
		im := NewIndexModel(keyElem).WithUnique(fm.Unique).WithSparse(fm.Sparse)
		if fm.TTLDuration > 0 {
			im = im.WithTTL(fm.TTLDuration)
		}
		models = append(models, im)
	}
	models = append(models, meta.CustomIndexes...)
	return models, nil
}

// BuildModelJSONSchema derives a MongoDB $jsonSchema validator document from model T's struct tags.
func BuildModelJSONSchema[T any]() (D, error) {
	var zero T
	meta, err := inspectModelMeta(reflect.TypeOf(zero))
	if err != nil {
		return nil, err
	}
	builder := NewJSONSchema()
	for _, fm := range meta.Fields {
		if fm.Required {
			builder.Required(fm.BSONName)
		}
		ft := fm.FieldType
		for ft.Kind() == reflect.Pointer {
			ft = ft.Elem()
		}
		if len(fm.AllowedValues) > 0 {
			vals := make([]any, len(fm.AllowedValues))
			for i, v := range fm.AllowedValues {
				vals[i] = v
			}
			builder.Property(fm.BSONName, SchemaEnum("string", vals...))
			continue
		}
		switch ft {
		case oidType:
			builder.Property(fm.BSONName, D{{Key: "bsonType", Value: "objectId"}})
		case dec128Type:
			builder.Property(fm.BSONName, D{{Key: "bsonType", Value: "decimal"}})
		case timeType, dateTimeType:
			builder.Property(fm.BSONName, D{{Key: "bsonType", Value: "date"}})
		default:
			switch ft.Kind() {
			case reflect.String:
				minL, maxL := 0, 0
				if fm.MinNum != nil {
					minL = int(*fm.MinNum)
				}
				if fm.MaxNum != nil {
					maxL = int(*fm.MaxNum)
				}
				builder.Property(fm.BSONName, SchemaString(minL, maxL, ""))
			case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
				reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64,
				reflect.Float32, reflect.Float64:
				builder.Property(fm.BSONName, SchemaNumber("", fm.MinNum, fm.MaxNum))
			case reflect.Bool:
				builder.Property(fm.BSONName, D{{Key: "bsonType", Value: "bool"}})
			}
		}
	}
	return builder.Build(), nil
}

// AutoMigrateOptions configures AutoMigrate[T].
type AutoMigrateOptions struct {
	ApplyValidator      bool
	ValidationLevel     ValidationLevel
	ValidationAction    ValidationAction
	ReconcileOptions    ReconcileOptions
}

// AutoMigrate ensures the collection for model T exists, safely reconciles all model indexes,
// and optionally applies the model's $jsonSchema validator.
func AutoMigrate[T any](ctx context.Context, db *Database, opts ...AutoMigrateOptions) (*IndexReconcileReport, error) {
	var zero T
	meta, err := inspectModelMeta(reflect.TypeOf(zero))
	if err != nil {
		return nil, err
	}
	var amo AutoMigrateOptions
	if len(opts) > 0 {
		amo = opts[0]
	}

	existingNames, err := db.ListCollectionNames(ctx, D{{Key: "name", Value: meta.CollectionName}})
	if err != nil {
		return nil, err
	}
	exists := slices.Contains(existingNames, meta.CollectionName)

	var validator D
	if amo.ApplyValidator {
		validator, err = BuildModelJSONSchema[T]()
		if err != nil {
			return nil, err
		}
	}

	if !exists {
		createOpts := CreateCollectionOptions{}
		if amo.ApplyValidator {
			createOpts.Validator = validator
			createOpts.ValidationLevel = amo.ValidationLevel
			createOpts.ValidationAction = amo.ValidationAction
		}
		if err := db.CreateCollection(ctx, meta.CollectionName, createOpts); err != nil {
			var se *ServerError
			if !errors.As(err, &se) || se.Code != 48 { // NamespaceExists
				return nil, err
			}
		}
	} else if amo.ApplyValidator {
		if err := db.UpdateValidator(ctx, meta.CollectionName, validator, amo.ValidationLevel, amo.ValidationAction); err != nil {
			return nil, err
		}
	}

	idxModels, err := BuildModelIndexes[T]()
	if err != nil {
		return nil, err
	}
	if len(idxModels) == 0 {
		return &IndexReconcileReport{}, nil
	}
	return db.Collection(meta.CollectionName).Indexes().Reconcile(ctx, idxModels, amo.ReconcileOptions)
}

// ChangeTracker tracks baseline BSON field values for a model instance to compute
// minimal dirty-field $set updates.
type ChangeTracker[T any] struct {
	meta     *modelMeta
	baseline map[string]RawValue
}

// TrackModel captures a baseline snapshot of model's persisted BSON fields for dirty-field tracking.
func TrackModel[T any](model *T) (*ChangeTracker[T], error) {
	if model == nil {
		return nil, ErrNilDecodeTarget
	}
	meta, err := inspectModelMeta(reflect.TypeOf(*model))
	if err != nil {
		return nil, err
	}
	raw, err := Marshal(model)
	if err != nil {
		return nil, err
	}
	elems, err := Raw(raw).Elements()
	if err != nil {
		return nil, err
	}
	base := make(map[string]RawValue, len(elems))
	for _, el := range elems {
		base[el.Key()] = el.Value().Clone()
	}
	return &ChangeTracker[T]{
		meta:     meta,
		baseline: base,
	}, nil
}

// DirtyFields compares current against the tracked baseline and returns the list of modified
// BSON field names and a `$set` / `$unset` update document containing only changed fields.
func (ct *ChangeTracker[T]) DirtyFields(current *T) ([]string, D, error) {
	if ct == nil || current == nil {
		return nil, nil, ErrNilDecodeTarget
	}
	raw, err := Marshal(current)
	if err != nil {
		return nil, nil, err
	}
	elems, err := Raw(raw).Elements()
	if err != nil {
		return nil, nil, err
	}

	curMap := make(map[string]RawValue, len(elems))
	for _, el := range elems {
		curMap[el.Key()] = el.Value()
	}

	var dirtyNames []string
	var setDoc D
	var unsetDoc D

	for _, fm := range ct.meta.Fields {
		if fm.IsPrimary {
			continue
		}
		k := fm.BSONName
		curVal, hasCur := curMap[k]
		baseVal, hasBase := ct.baseline[k]

		if hasCur && !hasBase {
			dirtyNames = append(dirtyNames, k)
			setDoc = append(setDoc, E{Key: k, Value: rawValueToGoAny(curVal)})
		} else if !hasCur && hasBase {
			dirtyNames = append(dirtyNames, k)
			unsetDoc = append(unsetDoc, E{Key: k, Value: ""})
		} else if hasCur && hasBase {
			if curVal.Type != baseVal.Type || !bytes.Equal(curVal.Value, baseVal.Value) {
				dirtyNames = append(dirtyNames, k)
				setDoc = append(setDoc, E{Key: k, Value: rawValueToGoAny(curVal)})
			}
		}
	}

	// If any field is dirty and the model has an AutoNow (updated_at) field not already in setDoc, include it.
	if len(dirtyNames) > 0 {
		now := time.Now().UTC().Truncate(time.Millisecond)
		for _, fm := range ct.meta.Fields {
			if fm.AutoNow && !slices.Contains(dirtyNames, fm.BSONName) {
				dirtyNames = append(dirtyNames, fm.BSONName)
				setDoc = append(setDoc, E{Key: fm.BSONName, Value: now})
				rv := reflect.ValueOf(current).Elem()
				fv := fieldByIndexAlloc(rv, fm.Index)
				if fv.CanSet() && fv.Type() == timeType {
					fv.Set(reflect.ValueOf(now))
				}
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
	return dirtyNames, update, nil
}

// IsDirty reports whether any persisted field on current differs from the baseline snapshot.
func (ct *ChangeTracker[T]) IsDirty(current *T) (bool, error) {
	names, _, err := ct.DirtyFields(current)
	return len(names) > 0, err
}

var _ = unicode.IsUpper
