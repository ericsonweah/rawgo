package store

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
)

// TableNamer can be implemented by a model struct to specify a custom table name.
type TableNamer interface {
	TableName() string
}

// BeforeCreateHook runs before a new model is inserted.
type BeforeCreateHook interface {
	BeforeCreate(ctx context.Context) error
}

// AfterCreateHook runs after a new model is inserted.
type AfterCreateHook interface {
	AfterCreate(ctx context.Context) error
}

// BeforeUpdateHook runs before an existing model is updated.
type BeforeUpdateHook interface {
	BeforeUpdate(ctx context.Context) error
}

// AfterUpdateHook runs after an existing model is updated.
type AfterUpdateHook interface {
	AfterUpdate(ctx context.Context) error
}

// BeforeSaveHook runs before Create or Save.
type BeforeSaveHook interface {
	BeforeSave(ctx context.Context) error
}

// AfterSaveHook runs after Create or Save.
type AfterSaveHook interface {
	AfterSave(ctx context.Context) error
}

// BeforeDeleteHook runs before Delete or ForceDelete.
type BeforeDeleteHook interface {
	BeforeDelete(ctx context.Context) error
}

// AfterDeleteHook runs after Delete or ForceDelete.
type AfterDeleteHook interface {
	AfterDelete(ctx context.Context) error
}

// FillableProvider may be implemented by a model struct to declare its mass-assignable columns for Changeset.FromMap.
type FillableProvider interface {
	Fillable() []string
}

// GuardedProvider may be implemented by a model struct to declare columns blocked from mass assignment in Changeset.FromMap.
type GuardedProvider interface {
	Guarded() []string
}

type relationKind string

const (
	relNone           relationKind = ""
	relHasOne         relationKind = "has_one"
	relHasMany        relationKind = "has_many"
	relBelongsTo      relationKind = "belongs_to"
	relBelongsToMany  relationKind = "many_to_many"
	relMorphOne       relationKind = "morph_one"
	relMorphMany      relationKind = "morph_many"
	relMorphTo        relationKind = "morph_to"
	relMorphToMany    relationKind = "morph_to_many"
	relMorphedByMany  relationKind = "morphed_by_many"
	relHasManyThrough relationKind = "has_many_through"
	relHasOneThrough  relationKind = "has_one_through"
)

type fieldMeta struct {
	StructFieldName   string
	Index             []int
	FieldType         reflect.Type
	Column            string
	JSONName          string
	IsPrimary         bool
	Required          bool
	Unique            bool
	Indexed           bool
	HasDefault        bool
	DefaultValue      any
	AutoNowAdd        bool
	AutoNow           bool
	SoftDelete        bool
	Ignored           bool
	RelKind           relationKind
	RelTargetTable    string
	ForeignKey        string
	OwnerKey          string
	PivotTable        string
	RelatedKey        string
	MorphName         string
	ThroughTable      string
	ThroughForeignKey string
	SecondKey         string
	CountOfRelation   string
	Touches           []string
	Cast              string
	Hidden            bool
	VersionLock       bool
	Encrypted         bool
	CipherAlg         string
	BlindIndexColumn  string
	IsRLS             bool
	IsGeo             bool
	GeohashColumn     string
	IsOwner           bool
	Fillable          bool
	Guarded           bool
}

type modelMeta struct {
	StructType          reflect.Type
	TableName           string
	ReBACResourceType   string
	PrimaryField        *fieldMeta
	SoftDeleteField     *fieldMeta
	VersionField        *fieldMeta
	RLSField            *fieldMeta
	GeoField            *fieldMeta
	OwnerField          *fieldMeta
	OutboxEnabled       bool
	OutboxTopic         string
	Fields              []*fieldMeta
	ByColumn            map[string]*fieldMeta
	BlindIndexForColumn map[string]string
	GeohashForColumn    map[string]string
	Relations           map[string]*fieldMeta
	CountFields         map[string]*fieldMeta
	Touches             []string
	HasFillable         bool
	FillableSet         map[string]bool
	GuardedSet          map[string]bool
}

var (
	modelMetaCache sync.Map // map[reflect.Type]*modelMeta
	tableMetaCache sync.Map // map[string]*modelMeta
)

func lookupTableMeta(table string) *modelMeta {
	if cached, ok := tableMetaCache.Load(strings.TrimSpace(table)); ok {
		return cached.(*modelMeta)
	}
	return nil
}

func inspectModelType(t reflect.Type) (*modelMeta, error) {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t.Kind() != reflect.Struct {
		return nil, fmt.Errorf("%w: model type %v must be a struct", ErrSchemaViolation, t)
	}
	if cached, ok := modelMetaCache.Load(t); ok {
		return cached.(*modelMeta), nil
	}

	tableName := pluralizeSnake(t.Name())
	zeroVal := reflect.New(t)
	if namer, ok := zeroVal.Interface().(TableNamer); ok {
		if custom := strings.TrimSpace(namer.TableName()); custom != "" {
			tableName = custom
		}
	} else if namer, ok := zeroVal.Elem().Interface().(TableNamer); ok {
		if custom := strings.TrimSpace(namer.TableName()); custom != "" {
			tableName = custom
		}
	}

	meta := &modelMeta{
		StructType:          t,
		TableName:           tableName,
		ByColumn:            make(map[string]*fieldMeta),
		BlindIndexForColumn: make(map[string]string),
		GeohashForColumn:    make(map[string]string),
		Relations:           make(map[string]*fieldMeta),
		CountFields:         make(map[string]*fieldMeta),
		FillableSet:         make(map[string]bool),
		GuardedSet:          make(map[string]bool),
	}

	if topicNamer, ok := zeroVal.Interface().(OutboxTopicNamer); ok {
		if customTopic := strings.TrimSpace(topicNamer.OutboxTopic()); customTopic != "" {
			meta.OutboxEnabled = true
			meta.OutboxTopic = customTopic
		}
	} else if topicNamer, ok := zeroVal.Elem().Interface().(OutboxTopicNamer); ok {
		if customTopic := strings.TrimSpace(topicNamer.OutboxTopic()); customTopic != "" {
			meta.OutboxEnabled = true
			meta.OutboxTopic = customTopic
		}
	}

	if rebacNamer, ok := zeroVal.Interface().(ReBACResourceNamer); ok {
		if customRes := strings.TrimSpace(rebacNamer.ReBACResourceType()); customRes != "" {
			meta.ReBACResourceType = customRes
		}
	} else if rebacNamer, ok := zeroVal.Elem().Interface().(ReBACResourceNamer); ok {
		if customRes := strings.TrimSpace(rebacNamer.ReBACResourceType()); customRes != "" {
			meta.ReBACResourceType = customRes
		}
	}

	parseStructFields(t, nil, meta)

	if fp, ok := zeroVal.Interface().(FillableProvider); ok {
		meta.HasFillable = true
		for _, name := range fp.Fillable() {
			if col := resolveMetaFieldColumn(meta, name); col != "" {
				meta.FillableSet[col] = true
			}
		}
	} else if fp, ok := zeroVal.Elem().Interface().(FillableProvider); ok {
		meta.HasFillable = true
		for _, name := range fp.Fillable() {
			if col := resolveMetaFieldColumn(meta, name); col != "" {
				meta.FillableSet[col] = true
			}
		}
	}

	if gp, ok := zeroVal.Interface().(GuardedProvider); ok {
		for _, name := range gp.Guarded() {
			if strings.TrimSpace(name) == "*" {
				meta.GuardedSet["*"] = true
				continue
			}
			if col := resolveMetaFieldColumn(meta, name); col != "" {
				meta.GuardedSet[col] = true
			}
		}
	} else if gp, ok := zeroVal.Elem().Interface().(GuardedProvider); ok {
		for _, name := range gp.Guarded() {
			if strings.TrimSpace(name) == "*" {
				meta.GuardedSet["*"] = true
				continue
			}
			if col := resolveMetaFieldColumn(meta, name); col != "" {
				meta.GuardedSet[col] = true
			}
		}
	}

	if meta.PrimaryField == nil {
		if idField, ok := meta.ByColumn["id"]; ok {
			idField.IsPrimary = true
			meta.PrimaryField = idField
		}
	}

	modelMetaCache.Store(t, meta)
	tableMetaCache.Store(tableName, meta)
	return meta, nil
}

func resolveMetaFieldColumn(meta *modelMeta, raw string) string {
	clean := strings.TrimSpace(raw)
	if clean == "" || meta == nil {
		return ""
	}
	if fm, ok := meta.ByColumn[clean]; ok {
		return fm.Column
	}
	for _, fm := range meta.Fields {
		if strings.EqualFold(fm.Column, clean) ||
			strings.EqualFold(fm.StructFieldName, clean) ||
			(fm.JSONName != "" && strings.EqualFold(fm.JSONName, clean)) {
			return fm.Column
		}
	}
	return toSnakeCase(clean)
}

func parseStructFields(t reflect.Type, prefixIndex []int, meta *modelMeta) {
	for i := 0; i < t.NumField(); i++ {
		sf := t.Field(i)
		if !sf.IsExported() {
			continue
		}
		idx := append(append([]int(nil), prefixIndex...), i)
		ft := sf.Type
		for ft.Kind() == reflect.Pointer {
			ft = ft.Elem()
		}
		if sf.Anonymous && ft.Kind() == reflect.Struct && ft != reflect.TypeOf(time.Time{}) {
			parseStructFields(ft, idx, meta)
			continue
		}

		fm := &fieldMeta{
			StructFieldName: sf.Name,
			Index:           idx,
			FieldType:       sf.Type,
			Column:          toSnakeCase(sf.Name),
		}

		if jsonTag := sf.Tag.Get("json"); jsonTag != "" {
			parts := strings.Split(jsonTag, ",")
			if parts[0] != "" && parts[0] != "-" {
				fm.JSONName = parts[0]
				fm.Column = parts[0]
			}
		}

		if fTag := strings.ToLower(strings.TrimSpace(sf.Tag.Get("fillable"))); fTag == "true" || fTag == "1" || fTag == "yes" {
			fm.Fillable = true
		} else if fTag == "false" || fTag == "0" || fTag == "no" {
			fm.Guarded = true
		}
		if gTag := strings.ToLower(strings.TrimSpace(sf.Tag.Get("guarded"))); gTag == "true" || gTag == "1" || gTag == "yes" {
			fm.Guarded = true
		}

		dbTag := sf.Tag.Get("db")
		if dbTag == "-" {
			fm.Ignored = true
			continue
		}

		if dbTag != "" {
			parts := strings.Split(dbTag, ",")
			if col := strings.TrimSpace(parts[0]); col != "" && !strings.Contains(col, "=") {
				if !isDBFlagKeyword(col) {
					fm.Column = col
				} else {
					applyDBTagOption(fm, col, meta)
				}
			} else if strings.Contains(col, "=") {
				applyDBTagOption(fm, col, meta)
			}
			for _, rawOpt := range parts[1:] {
				applyDBTagOption(fm, strings.TrimSpace(rawOpt), meta)
			}
		}

		if len(fm.Touches) > 0 {
			meta.Touches = append(meta.Touches, fm.Touches...)
		}

		if fm.CountOfRelation != "" {
			fm.Ignored = true
			meta.CountFields[fm.CountOfRelation] = fm
			meta.CountFields[strings.ToLower(fm.CountOfRelation)] = fm
			continue
		}

		// Auto-detect conventions if not explicitly tagged
		switch fm.Column {
		case "id":
			fm.IsPrimary = true
		case "created_at":
			fm.AutoNowAdd = true
		case "updated_at":
			fm.AutoNow = true
		case "deleted_at":
			fm.SoftDelete = true
		}

		if fm.RelKind != relNone {
			meta.Relations[sf.Name] = fm
			meta.Relations[strings.ToLower(sf.Name)] = fm
			meta.Relations[fm.Column] = fm
			continue
		}

		meta.Fields = append(meta.Fields, fm)
		meta.ByColumn[fm.Column] = fm
		if fm.Fillable {
			meta.HasFillable = true
			meta.FillableSet[fm.Column] = true
		}
		if fm.Guarded {
			meta.GuardedSet[fm.Column] = true
		}
		if fm.BlindIndexColumn == "_bidx" {
			fm.BlindIndexColumn = fm.Column + "_bidx"
		}
		if fm.BlindIndexColumn != "" {
			meta.BlindIndexForColumn[fm.Column] = fm.BlindIndexColumn
			meta.BlindIndexForColumn[strings.ToLower(fm.Column)] = fm.BlindIndexColumn
			meta.BlindIndexForColumn[fm.StructFieldName] = fm.BlindIndexColumn
			meta.BlindIndexForColumn[strings.ToLower(fm.StructFieldName)] = fm.BlindIndexColumn
			meta.BlindIndexForColumn[fm.BlindIndexColumn] = fm.BlindIndexColumn
		}
		if fm.IsPrimary && meta.PrimaryField == nil {
			meta.PrimaryField = fm
		}
		if fm.SoftDelete && meta.SoftDeleteField == nil {
			meta.SoftDeleteField = fm
		}
		if fm.VersionLock && meta.VersionField == nil {
			meta.VersionField = fm
		}
		if fm.IsRLS && meta.RLSField == nil {
			meta.RLSField = fm
		}
		if fm.IsGeo {
			if fm.GeohashColumn == "_geohash" || fm.GeohashColumn == "" {
				fm.GeohashColumn = fm.Column + "_geohash"
			}
			meta.GeohashForColumn[fm.Column] = fm.GeohashColumn
			meta.GeohashForColumn[strings.ToLower(fm.Column)] = fm.GeohashColumn
			meta.GeohashForColumn[fm.StructFieldName] = fm.GeohashColumn
			meta.GeohashForColumn[strings.ToLower(fm.StructFieldName)] = fm.GeohashColumn
			if meta.GeoField == nil {
				meta.GeoField = fm
			}
		}
		if (fm.IsOwner || fm.Column == "owner_id") && meta.OwnerField == nil {
			meta.OwnerField = fm
		}
	}
}

func isDBFlagKeyword(s string) bool {
	switch strings.ToLower(s) {
	case "primary", "pk", "required", "notnull", "not_null", "unique", "index", "auto_now_add", "auto_now", "soft_delete",
		"has_one", "has_many", "belongs_to", "many_to_many", "belongs_to_many",
		"morph_one", "morph_many", "morph_to", "morph_to_many", "morphed_by_many", "has_many_through", "has_one_through",
		"hidden", "version", "encrypted", "blind_index", "bidx", "rls", "tenant", "row_level_security", "outbox", "cdc",
		"geo", "geospatial", "spatial", "geohash", "owner", "fillable", "guarded":
		return true
	default:
		return false
	}
}

func applyDBTagOption(fm *fieldMeta, opt string, meta *modelMeta) {
	if opt == "" {
		return
	}
	lower := strings.ToLower(opt)
	switch {
	case lower == "primary" || lower == "pk":
		fm.IsPrimary = true
	case lower == "fillable":
		fm.Fillable = true
	case lower == "guarded":
		fm.Guarded = true
	case lower == "required" || lower == "notnull" || lower == "not_null":
		fm.Required = true
	case lower == "unique":
		fm.Unique = true
	case lower == "index":
		fm.Indexed = true
	case lower == "rls" || lower == "tenant" || lower == "row_level_security":
		fm.IsRLS = true
		fm.Required = true
		fm.Indexed = true
	case lower == "owner":
		fm.IsOwner = true
		fm.Indexed = true
	case strings.HasPrefix(lower, "rebac="):
		if meta != nil {
			if rt := strings.TrimSpace(opt[len("rebac="):]); rt != "" {
				meta.ReBACResourceType = rt
			}
		}
	case lower == "geo" || lower == "geospatial" || lower == "spatial" || lower == "geohash":
		fm.IsGeo = true
		fm.Indexed = true
		if fm.GeohashColumn == "" {
			fm.GeohashColumn = fm.Column + "_geohash"
		}
	case strings.HasPrefix(lower, "geohash="):
		fm.IsGeo = true
		fm.Indexed = true
		fm.GeohashColumn = strings.TrimSpace(opt[len("geohash="):])
		if fm.GeohashColumn == "" {
			fm.GeohashColumn = fm.Column + "_geohash"
		}
	case lower == "outbox" || lower == "cdc":
		if meta != nil {
			meta.OutboxEnabled = true
		}
	case strings.HasPrefix(lower, "outbox="):
		if meta != nil {
			meta.OutboxEnabled = true
			if topic := strings.TrimSpace(opt[len("outbox="):]); topic != "" {
				meta.OutboxTopic = topic
			}
		}
	case strings.HasPrefix(lower, "cdc="):
		if meta != nil {
			meta.OutboxEnabled = true
			if topic := strings.TrimSpace(opt[len("cdc="):]); topic != "" {
				meta.OutboxTopic = topic
			}
		}
	case lower == "auto_now_add":
		fm.AutoNowAdd = true
	case lower == "auto_now":
		fm.AutoNow = true
	case lower == "soft_delete":
		fm.SoftDelete = true
	case lower == "hidden":
		fm.Hidden = true
	case lower == "version":
		fm.VersionLock = true
		if !fm.HasDefault {
			fm.HasDefault = true
			fm.DefaultValue = 1
		}
	case lower == "encrypted":
		fm.Encrypted = true
		if fm.Cast == "" {
			fm.Cast = "encrypted"
		} else if fm.Cast == "json" {
			fm.Cast = "encrypted_json"
		}
	case strings.HasPrefix(lower, "encrypted="):
		fm.Encrypted = true
		fm.CipherAlg = normalizeStoreCipherAlg(opt[len("encrypted="):])
		if fm.Cast == "" {
			fm.Cast = "encrypted"
		} else if fm.Cast == "json" {
			fm.Cast = "encrypted_json"
		}
	case strings.HasPrefix(lower, "cipher="):
		fm.Encrypted = true
		fm.CipherAlg = normalizeStoreCipherAlg(opt[len("cipher="):])
		if fm.Cast == "" {
			fm.Cast = "encrypted"
		} else if fm.Cast == "json" {
			fm.Cast = "encrypted_json"
		}
	case strings.HasPrefix(lower, "algorithm="):
		fm.Encrypted = true
		fm.CipherAlg = normalizeStoreCipherAlg(opt[len("algorithm="):])
		if fm.Cast == "" {
			fm.Cast = "encrypted"
		} else if fm.Cast == "json" {
			fm.Cast = "encrypted_json"
		}
	case lower == "blind_index" || lower == "bidx":
		if fm.BlindIndexColumn == "" {
			fm.BlindIndexColumn = fm.Column + "_bidx"
		}
		fm.Encrypted = true
		if fm.Cast == "" {
			fm.Cast = "encrypted"
		} else if fm.Cast == "json" {
			fm.Cast = "encrypted_json"
		}
	case strings.HasPrefix(lower, "blind_index="):
		fm.BlindIndexColumn = strings.TrimSpace(opt[len("blind_index="):])
		if fm.BlindIndexColumn == "" {
			fm.BlindIndexColumn = fm.Column + "_bidx"
		}
		fm.Encrypted = true
		if fm.Cast == "" {
			fm.Cast = "encrypted"
		} else if fm.Cast == "json" {
			fm.Cast = "encrypted_json"
		}
	case strings.HasPrefix(lower, "bidx="):
		fm.BlindIndexColumn = strings.TrimSpace(opt[len("bidx="):])
		if fm.BlindIndexColumn == "" {
			fm.BlindIndexColumn = fm.Column + "_bidx"
		}
		fm.Encrypted = true
		if fm.Cast == "" {
			fm.Cast = "encrypted"
		} else if fm.Cast == "json" {
			fm.Cast = "encrypted_json"
		}
	case strings.HasPrefix(lower, "cast="):
		rawCast := strings.ToLower(strings.TrimSpace(opt[len("cast="):]))
		switch {
		case rawCast == "encrypted":
			fm.Cast = "encrypted"
			fm.Encrypted = true
		case strings.HasPrefix(rawCast, "encrypted:"):
			fm.Cast = "encrypted"
			fm.Encrypted = true
			fm.CipherAlg = normalizeStoreCipherAlg(rawCast[len("encrypted:"):])
		case rawCast == "encrypted_json":
			fm.Cast = "encrypted_json"
			fm.Encrypted = true
		case strings.HasPrefix(rawCast, "encrypted_json:"):
			fm.Cast = "encrypted_json"
			fm.Encrypted = true
			fm.CipherAlg = normalizeStoreCipherAlg(rawCast[len("encrypted_json:"):])
		case rawCast == "json" && fm.Encrypted:
			fm.Cast = "encrypted_json"
		default:
			fm.Cast = rawCast
		}
	case strings.HasPrefix(lower, "default="):
		fm.HasDefault = true
		fm.DefaultValue = parseTagDefaultValue(opt[len("default="):], fm.FieldType)
	case strings.HasPrefix(lower, "has_one="):
		fm.RelKind = relHasOne
		fm.RelTargetTable = strings.TrimSpace(opt[len("has_one="):])
	case lower == "has_one":
		fm.RelKind = relHasOne
	case strings.HasPrefix(lower, "has_many="):
		fm.RelKind = relHasMany
		fm.RelTargetTable = strings.TrimSpace(opt[len("has_many="):])
	case lower == "has_many":
		fm.RelKind = relHasMany
	case strings.HasPrefix(lower, "belongs_to="):
		fm.RelKind = relBelongsTo
		fm.RelTargetTable = strings.TrimSpace(opt[len("belongs_to="):])
	case lower == "belongs_to":
		fm.RelKind = relBelongsTo
	case strings.HasPrefix(lower, "many_to_many="):
		fm.RelKind = relBelongsToMany
		fm.PivotTable = strings.TrimSpace(opt[len("many_to_many="):])
	case lower == "many_to_many" || lower == "belongs_to_many":
		fm.RelKind = relBelongsToMany
	case strings.HasPrefix(lower, "morph_one="):
		fm.RelKind = relMorphOne
		fm.RelTargetTable = strings.TrimSpace(opt[len("morph_one="):])
	case lower == "morph_one":
		fm.RelKind = relMorphOne
	case strings.HasPrefix(lower, "morph_many="):
		fm.RelKind = relMorphMany
		fm.RelTargetTable = strings.TrimSpace(opt[len("morph_many="):])
	case lower == "morph_many":
		fm.RelKind = relMorphMany
	case strings.HasPrefix(lower, "morph_to="):
		fm.RelKind = relMorphTo
		fm.MorphName = strings.TrimSpace(opt[len("morph_to="):])
	case lower == "morph_to":
		fm.RelKind = relMorphTo
	case strings.HasPrefix(lower, "morph_to_many="):
		fm.RelKind = relMorphToMany
		if fm.PivotTable == "" {
			fm.PivotTable = strings.TrimSpace(opt[len("morph_to_many="):])
		} else {
			fm.RelTargetTable = strings.TrimSpace(opt[len("morph_to_many="):])
		}
	case lower == "morph_to_many":
		fm.RelKind = relMorphToMany
	case strings.HasPrefix(lower, "morphed_by_many="):
		fm.RelKind = relMorphedByMany
		if fm.PivotTable == "" {
			fm.PivotTable = strings.TrimSpace(opt[len("morphed_by_many="):])
		} else {
			fm.RelTargetTable = strings.TrimSpace(opt[len("morphed_by_many="):])
		}
	case lower == "morphed_by_many":
		fm.RelKind = relMorphedByMany
	case strings.HasPrefix(lower, "morph="):
		fm.MorphName = strings.TrimSpace(opt[len("morph="):])
	case strings.HasPrefix(lower, "has_many_through="):
		fm.RelKind = relHasManyThrough
		fm.RelTargetTable = strings.TrimSpace(opt[len("has_many_through="):])
	case lower == "has_many_through":
		fm.RelKind = relHasManyThrough
	case strings.HasPrefix(lower, "has_one_through="):
		fm.RelKind = relHasOneThrough
		fm.RelTargetTable = strings.TrimSpace(opt[len("has_one_through="):])
	case lower == "has_one_through":
		fm.RelKind = relHasOneThrough
	case strings.HasPrefix(lower, "through="):
		fm.ThroughTable = strings.TrimSpace(opt[len("through="):])
	case strings.HasPrefix(lower, "through_fk="):
		fm.ThroughForeignKey = strings.TrimSpace(opt[len("through_fk="):])
	case strings.HasPrefix(lower, "second_key="):
		fm.SecondKey = strings.TrimSpace(opt[len("second_key="):])
	case strings.HasPrefix(lower, "count_of="):
		fm.CountOfRelation = strings.TrimSpace(opt[len("count_of="):])
	case strings.HasPrefix(lower, "touches="):
		for _, p := range strings.Split(opt[len("touches="):], "|") {
			if clean := strings.TrimSpace(p); clean != "" {
				fm.Touches = append(fm.Touches, clean)
			}
		}
	case strings.HasPrefix(lower, "pivot="):
		if fm.PivotTable != "" && fm.RelTargetTable == "" {
			fm.RelTargetTable = fm.PivotTable
		}
		fm.PivotTable = strings.TrimSpace(opt[len("pivot="):])
	case strings.HasPrefix(lower, "foreign_key="):
		fm.ForeignKey = strings.TrimSpace(opt[len("foreign_key="):])
	case strings.HasPrefix(lower, "owner_key="):
		fm.OwnerKey = strings.TrimSpace(opt[len("owner_key="):])
	case strings.HasPrefix(lower, "related_key="):
		fm.RelatedKey = strings.TrimSpace(opt[len("related_key="):])
	}
}

func parseTagDefaultValue(raw string, ft reflect.Type) any {
	for ft.Kind() == reflect.Pointer {
		ft = ft.Elem()
	}
	switch ft.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		if n, err := strconv.Atoi(raw); err == nil {
			return n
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

func toSnakeCase(s string) string {
	if s == "" {
		return ""
	}
	if strings.ToUpper(s) == s {
		return strings.ToLower(s)
	}
	var out strings.Builder
	runes := []rune(s)
	for i, r := range runes {
		if unicode.IsUpper(r) {
			if i > 0 {
				prev := runes[i-1]
				nextIsLower := i+1 < len(runes) && unicode.IsLower(runes[i+1])
				if unicode.IsLower(prev) || unicode.IsDigit(prev) || (unicode.IsUpper(prev) && nextIsLower) {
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

func pluralizeSnake(name string) string {
	snake := toSnakeCase(name)
	if snake == "" {
		return "records"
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

func singularSnake(table string) string {
	if strings.HasSuffix(table, "ies") && len(table) > 3 {
		return table[:len(table)-3] + "y"
	}
	if strings.HasSuffix(table, "ses") || strings.HasSuffix(table, "xes") {
		return table[:len(table)-2]
	}
	if strings.HasSuffix(table, "s") && len(table) > 1 {
		return table[:len(table)-1]
	}
	return table
}

func newModelID(prefix string) string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	if prefix == "" {
		return hex.EncodeToString(b[:])
	}
	return prefix + "-" + hex.EncodeToString(b[:6])
}

func structToRecord(val reflect.Value, meta *modelMeta) Record {
	return structToRecordWithDB(val, meta, nil)
}

func structToRecordWithDB(val reflect.Value, meta *modelMeta, db *DB) Record {
	for val.Kind() == reflect.Pointer {
		val = val.Elem()
	}
	rowTenant := extractStructRLSTenant(val, meta)
	rec := make(Record, len(meta.Fields)+len(meta.BlindIndexForColumn))
	for _, fm := range meta.Fields {
		fv := val.FieldByIndex(fm.Index)
		if fv.Kind() == reflect.Pointer && fv.IsNil() {
			rec[fm.Column] = nil
			continue
		}
		actual := fv
		for actual.Kind() == reflect.Pointer {
			actual = actual.Elem()
		}
		if fm.Cast != "" {
			rec[fm.Column] = encodeCastValueWithTenant(actual, fm, meta.TableName, rowTenant, db)
			continue
		}
		if t, ok := actual.Interface().(time.Time); ok {
			if t.IsZero() {
				rec[fm.Column] = ""
			} else {
				rec[fm.Column] = t.UTC().Format(time.RFC3339Nano)
			}
			continue
		}
		if gp, ok := actual.Interface().(GeoPoint); ok {
			if gp.IsZero() {
				rec[fm.Column] = ""
			} else {
				rec[fm.Column] = gp.String()
			}
			continue
		}
		rec[fm.Column] = actual.Interface()
	}
	for _, fm := range meta.Fields {
		if fm.GeohashColumn == "" {
			continue
		}
		fv := val.FieldByIndex(fm.Index)
		if fv.Kind() == reflect.Pointer && fv.IsNil() {
			continue
		}
		actual := fv
		for actual.Kind() == reflect.Pointer {
			actual = actual.Elem()
		}
		if pt, ok := ParseGeoPoint(actual.Interface()); ok && !pt.IsZero() {
			rec[fm.GeohashColumn] = EncodeStoreGeohash(pt.Lat, pt.Lon, 9)
		} else if existing, hasExisting := rec[fm.GeohashColumn]; !hasExisting || strings.TrimSpace(fmt.Sprint(existing)) == "" {
			rec[fm.GeohashColumn] = ""
		}
	}
	for _, fm := range meta.Fields {
		if fm.BlindIndexColumn == "" {
			continue
		}
		fv := val.FieldByIndex(fm.Index)
		if fv.Kind() == reflect.Pointer && fv.IsNil() {
			rec[fm.BlindIndexColumn] = ""
			continue
		}
		actual := fv
		for actual.Kind() == reflect.Pointer {
			actual = actual.Elem()
		}
		plainStr := strings.TrimSpace(fmt.Sprint(actual.Interface()))
		if strings.HasPrefix(plainStr, encryptedValuePrefix) || strings.HasPrefix(plainStr, "enc:v2:") {
			if rowTenant != "" {
				plainStr = db.decryptFieldValueForTenant(rowTenant, plainStr, meta.TableName, fm.Column)
			} else {
				plainStr = db.decryptFieldValue(plainStr, meta.TableName, fm.Column)
			}
		}
		if plainStr != "" {
			if rowTenant != "" {
				rec[fm.BlindIndexColumn] = db.ComputeBlindIndexForTenant(rowTenant, meta.TableName, fm.BlindIndexColumn, plainStr)
			} else {
				rec[fm.BlindIndexColumn] = db.ComputeBlindIndex(meta.TableName, fm.BlindIndexColumn, plainStr)
			}
		} else {
			rec[fm.BlindIndexColumn] = ""
		}
	}
	return rec
}

func recordToStructValue(rec Record, meta *modelMeta) reflect.Value {
	return recordToStructValueWithDB(rec, meta, nil)
}

func populateStructFieldsFromRecordWithDB(elem reflect.Value, rec Record, meta *modelMeta, db *DB) {
	if meta == nil || !elem.IsValid() || elem.Kind() != reflect.Struct {
		return
	}
	rowTenant := ""
	if meta.RLSField != nil && rec != nil {
		rowTenant = strings.TrimSpace(rec.String(meta.RLSField.Column))
	}
	for _, fm := range meta.Fields {
		fv := elem.FieldByIndex(fm.Index)
		raw, ok := rec[fm.Column]
		if !ok {
			continue
		}
		if raw == nil {
			if fv.CanSet() {
				fv.Set(reflect.Zero(fv.Type()))
			}
			continue
		}
		if fm.Cast != "" {
			decodeCastValueWithTenant(fv, raw, fm, meta.TableName, rowTenant, db)
			continue
		}
		assignReflectedValue(fv, raw)
	}
}

func recordToStructValueWithDB(rec Record, meta *modelMeta, db *DB) reflect.Value {
	ptrVal := reflect.New(meta.StructType)
	elem := ptrVal.Elem()
	populateStructFieldsFromRecordWithDB(elem, rec, meta, db)
	return elem
}

var (
	reflectedTimeType     = reflect.TypeOf(time.Time{})
	reflectedGeoPointType = reflect.TypeOf(GeoPoint{})
	ormTimeParseLayouts   = [...]string{time.RFC3339Nano, time.RFC3339, "2006-01-02 15:04:05", "2006-01-02"}
)

func isExplicitNullValue(v any) bool {
	if v == nil {
		return true
	}
	switch v.(type) {
	case string, int, int64, float64, bool, uint, uint64, int32, float32, time.Time, GeoPoint:
		return false
	}
	rv := reflect.ValueOf(v)
	return rv.Kind() == reflect.Pointer && rv.IsNil()
}

func assignReflectedValue(target reflect.Value, raw any) {
	if !target.CanSet() || isExplicitNullValue(raw) {
		return
	}
	switch target.Kind() {
	case reflect.String:
		if s, ok := raw.(string); ok {
			target.SetString(s)
		} else {
			target.SetString(fmt.Sprint(raw))
		}
		return
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		switch tv := raw.(type) {
		case int:
			target.SetInt(int64(tv))
		case int64:
			target.SetInt(tv)
		case float64:
			target.SetInt(int64(tv))
		case string:
			if n, err := strconv.ParseInt(strings.TrimSpace(tv), 10, 64); err == nil {
				target.SetInt(n)
			}
		default:
			if n, err := strconv.ParseInt(strings.TrimSpace(fmt.Sprint(raw)), 10, 64); err == nil {
				target.SetInt(n)
			}
		}
		return
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		switch tv := raw.(type) {
		case uint64:
			target.SetUint(tv)
		case uint:
			target.SetUint(uint64(tv))
		case int:
			if tv >= 0 {
				target.SetUint(uint64(tv))
			}
		case int64:
			if tv >= 0 {
				target.SetUint(uint64(tv))
			}
		default:
			if u, err := strconv.ParseUint(strings.TrimSpace(fmt.Sprint(raw)), 10, 64); err == nil {
				target.SetUint(u)
			}
		}
		return
	case reflect.Float32, reflect.Float64:
		switch tv := raw.(type) {
		case float64:
			target.SetFloat(tv)
		case float32:
			target.SetFloat(float64(tv))
		case int:
			target.SetFloat(float64(tv))
		case int64:
			target.SetFloat(float64(tv))
		default:
			if f, err := strconv.ParseFloat(strings.TrimSpace(fmt.Sprint(raw)), 64); err == nil {
				target.SetFloat(f)
			}
		}
		return
	case reflect.Bool:
		switch tv := raw.(type) {
		case bool:
			target.SetBool(tv)
		default:
			if b, err := strconv.ParseBool(strings.TrimSpace(fmt.Sprint(raw))); err == nil {
				target.SetBool(b)
			}
		}
		return
	case reflect.Pointer:
		if s, ok := raw.(string); ok {
			trimmed := strings.TrimSpace(s)
			if trimmed == "<nil>" {
				target.Set(reflect.Zero(target.Type()))
				return
			}
			elemType := target.Type().Elem()
			if trimmed == "" && elemType.Kind() != reflect.String {
				target.Set(reflect.Zero(target.Type()))
				return
			}
			if elemType.Kind() == reflect.String {
				cp := s
				target.Set(reflect.ValueOf(&cp))
				return
			}
			elemPtr := reflect.New(elemType)
			assignReflectedValue(elemPtr.Elem(), raw)
			target.Set(elemPtr)
			return
		}
		str := strings.TrimSpace(fmt.Sprint(raw))
		if str == "<nil>" {
			target.Set(reflect.Zero(target.Type()))
			return
		}
		if str == "" && target.Type().Elem().Kind() != reflect.String {
			target.Set(reflect.Zero(target.Type()))
			return
		}
		elemPtr := reflect.New(target.Type().Elem())
		assignReflectedValue(elemPtr.Elem(), raw)
		target.Set(elemPtr)
		return
	case reflect.Struct:
		tt := target.Type()
		if tt == reflectedTimeType {
			switch tv := raw.(type) {
			case time.Time:
				target.Set(reflect.ValueOf(tv.UTC()))
			case string:
				if tv != "" {
					for i := range ormTimeParseLayouts {
						if parsed, err := time.Parse(ormTimeParseLayouts[i], tv); err == nil {
							target.Set(reflect.ValueOf(parsed.UTC()))
							return
						}
					}
				}
			}
			return
		}
		if tt == reflectedGeoPointType {
			if pt, ok := ParseGeoPoint(raw); ok {
				target.Set(reflect.ValueOf(pt))
			}
			return
		}
	}

	rv := reflect.ValueOf(raw)
	if rv.IsValid() && rv.Type().AssignableTo(target.Type()) {
		target.Set(rv)
	} else if rv.IsValid() && rv.Type().ConvertibleTo(target.Type()) {
		target.Set(rv.Convert(target.Type()))
	}
}

// BuildTableSchema derives a TableSchema from model struct T's `db:"..."` tags.
func BuildTableSchema[T any]() (TableSchema, error) {
	var zero T
	meta, err := inspectModelType(reflect.TypeOf(zero))
	if err != nil {
		return TableSchema{}, err
	}
	cols := make([]ColumnDef, 0, len(meta.Fields)+len(meta.BlindIndexForColumn))
	seen := make(map[string]int, len(meta.Fields)+len(meta.BlindIndexForColumn))
	for _, fm := range meta.Fields {
		if fm.IsPrimary && fm.Column == "id" {
			continue
		}
		uniqueCol := fm.Unique
		if fm.Encrypted && fm.BlindIndexColumn != "" {
			// Randomized AEAD ciphertexts are non-deterministic; enforce uniqueness on the deterministic blind_index column instead.
			uniqueCol = false
		}
		col := ColumnDef{
			Name:     fm.Column,
			Required: fm.Required || fm.IsRLS,
			Unique:   uniqueCol,
			Index:    fm.Indexed || fm.IsRLS || fm.SoftDelete || strings.HasSuffix(fm.Column, "_id"),
		}
		if fm.HasDefault {
			col.Default = fm.DefaultValue
		}
		seen[col.Name] = len(cols)
		cols = append(cols, col)
	}
	for _, fm := range meta.Fields {
		if fm.BlindIndexColumn == "" {
			continue
		}
		if idx, exists := seen[fm.BlindIndexColumn]; exists {
			cols[idx].Index = true
			if fm.Unique {
				cols[idx].Unique = true
			}
			continue
		}
		seen[fm.BlindIndexColumn] = len(cols)
		cols = append(cols, ColumnDef{
			Name:   fm.BlindIndexColumn,
			Index:  true,
			Unique: fm.Unique,
		})
	}
	for _, fm := range meta.Fields {
		if fm.GeohashColumn == "" {
			continue
		}
		if idx, exists := seen[fm.GeohashColumn]; exists {
			cols[idx].Index = true
			continue
		}
		seen[fm.GeohashColumn] = len(cols)
		cols = append(cols, ColumnDef{
			Name:  fm.GeohashColumn,
			Index: true,
		})
	}
	return TableSchema{
		Name:    meta.TableName,
		Columns: cols,
	}, nil
}

// AutoMigrate creates or evolves the database table for struct model T based on its `db:"..."` tags.
func AutoMigrate[T any](ctx context.Context, db *DB) error {
	registerModelEvaluator[T](db)
	schema, err := BuildTableSchema[T]()
	if err != nil {
		return err
	}
	return db.WithTx(ctx, func(tx *Tx) error {
		if !tx.HasTable(schema.Name) {
			return tx.CreateTable(schema)
		}
		td := tx.tables[schema.Name]
		existing := make(map[string]bool, len(td.Schema.Columns))
		for _, c := range td.Schema.Columns {
			existing[c.Name] = true
		}
		for _, col := range schema.Columns {
			if !existing[col.Name] {
				if err := tx.AlterTableAddColumn(schema.Name, col); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// ModelPageResult holds a paginated slice of typed models T and pagination metadata.
type ModelPageResult[T any] struct {
	Items      []T  `json:"items"`
	Total      int  `json:"total"`
	Page       int  `json:"page"`
	PerPage    int  `json:"per_page"`
	TotalPages int  `json:"total_pages"`
	HasNext    bool `json:"has_next"`
	HasPrev    bool `json:"has_prev"`
}

// ModelScope is a reusable query transformation function for ModelQuery[T].
type ModelScope[T any] func(q *ModelQuery[T]) *ModelQuery[T]

// ModelQuery provides an Eloquent-style generic query builder and repository for model T.
type ModelQuery[T any] struct {
	db                      *DB
	tx                      *Tx
	meta                    *modelMeta
	table                   string
	eqFilters               []eqFilter
	predicates              []func(Record) bool
	orPredicates            []func(Record) bool
	txPredicates            []func(*Tx, Record) bool
	orTxPredicates          []func(*Tx, Record) bool
	orderCol                string
	orderDesc               bool
	customRecordSorter      func(a, b Record) bool
	customRecordBatchFilter func(all []Record) []Record
	lastHybridScores        map[string]HybridScoreBreakdown
	hybridScoresPtr         *map[string]HybridScoreBreakdown
	limit                   int
	offset                  int
	selectCols              []string
	withTrashed             bool
	onlyTrashed             bool
	preloads                []string
	preloadConstraints      map[string]func(*QueryBuilder)
	withCounts              []string
	withoutEvents           bool
	withoutGlobalScopes     bool
	excludedScopes          map[string]bool
	appliedGlobalScopes     bool
	asOfTx                  *uint64
	asOfTime                *time.Time
	tenantID                string
	withoutRLS              bool
	hasAuthFilter           bool
	mutateInPlace           bool
}

// Model starts a new Eloquent-style ModelQuery[T] bound to db.
func Model[T any](db *DB) *ModelQuery[T] {
	registerModelEvaluator[T](db)
	var zero T
	meta, err := inspectModelType(reflect.TypeOf(zero))
	table := "records"
	if err == nil && meta != nil {
		table = meta.TableName
	}
	return &ModelQuery[T]{
		db:    db,
		meta:  meta,
		table: table,
	}
}

// ModelTx starts a new ModelQuery[T] bound to an active transaction tx.
func ModelTx[T any](tx *Tx) *ModelQuery[T] {
	var zero T
	meta, err := inspectModelType(reflect.TypeOf(zero))
	table := "records"
	if err == nil && meta != nil {
		table = meta.TableName
	}
	var db *DB
	if tx != nil {
		db = tx.db
	}
	return &ModelQuery[T]{
		db:    db,
		tx:    tx,
		meta:  meta,
		table: table,
	}
}

func (mq *ModelQuery[T]) effectiveDB() *DB {
	if mq.db != nil {
		return mq.db
	}
	if mq.tx != nil {
		return mq.tx.db
	}
	return nil
}

func (mq *ModelQuery[T]) cow() *ModelQuery[T] {
	if mq == nil || mq.mutateInPlace {
		return mq
	}
	return mq.Clone()
}

// Table overrides the target table name for the query.
func (mq *ModelQuery[T]) Table(name string) *ModelQuery[T] {
	mq = mq.cow()
	mq.table = strings.TrimSpace(name)
	return mq
}

// Select restricts hydrated model fields to the specified columns (always retaining the primary key).
// Models loaded via a partial Select projection are guarded against full-model Save overwrites (ErrPartialModelWrite);
// use ApplyPatch or Update for partial updates.
func (mq *ModelQuery[T]) Select(columns ...string) *ModelQuery[T] {
	mq = mq.cow()
	var cleaned []string
	for _, c := range columns {
		for _, part := range strings.Split(c, ",") {
			if col := strings.TrimSpace(part); col != "" {
				if mq.meta != nil && col != "*" {
					if resolved := resolveMetaFieldColumn(mq.meta, col); resolved != "" {
						col = resolved
					}
				}
				cleaned = append(cleaned, col)
			}
		}
	}
	mq.selectCols = cleaned
	return mq
}

// Scopes applies one or more reusable ModelScope[T] functions to the query.
func (mq *ModelQuery[T]) Scopes(scopes ...ModelScope[T]) *ModelQuery[T] {
	cur := mq.cow()
	for _, s := range scopes {
		if s != nil {
			if next := s(cur); next != nil {
				cur = next
			}
		}
	}
	return cur
}

// With registers relationship names (including nested dot-paths like "Posts.Comments.Author") to eager-load without N+1 queries.
func (mq *ModelQuery[T]) With(relations ...string) *ModelQuery[T] {
	mq = mq.cow()
	for _, r := range relations {
		for _, part := range strings.Split(r, ",") {
			if clean := strings.TrimSpace(part); clean != "" {
				mq.preloads = append(mq.preloads, clean)
			}
		}
	}
	return mq
}

// WithTrashed includes soft-deleted records in query results.
func (mq *ModelQuery[T]) WithTrashed() *ModelQuery[T] {
	mq = mq.cow()
	mq.withTrashed = true
	mq.onlyTrashed = false
	return mq
}

// OnlyTrashed restricts query results to soft-deleted records only.
func (mq *ModelQuery[T]) OnlyTrashed() *ModelQuery[T] {
	mq = mq.cow()
	mq.onlyTrashed = true
	mq.withTrashed = true
	return mq
}

func (mq *ModelQuery[T]) resolveBlindIndexColumn(column string) (string, bool) {
	if mq == nil || mq.meta == nil || len(mq.meta.BlindIndexForColumn) == 0 {
		return "", false
	}
	clean := strings.TrimSpace(column)
	if bCol, ok := mq.meta.BlindIndexForColumn[clean]; ok && bCol != "" {
		return bCol, true
	}
	if bCol, ok := mq.meta.BlindIndexForColumn[strings.ToLower(clean)]; ok && bCol != "" {
		return bCol, true
	}
	return "", false
}

func (mq *ModelQuery[T]) blindCandidateSetForValues(blindCol string, values ...any) map[string]bool {
	db := mq.effectiveDB()
	set := make(map[string]bool, len(values)*2)
	for _, v := range values {
		rv := reflect.ValueOf(v)
		if rv.IsValid() && rv.Kind() == reflect.Slice {
			for i := 0; i < rv.Len(); i++ {
				elemStr := fmt.Sprint(rv.Index(i).Interface())
				for _, tok := range db.ComputeBlindIndexCandidatesForTenant(mq.tenantID, mq.table, blindCol, elemStr) {
					set[tok] = true
				}
			}
			continue
		}
		valStr := fmt.Sprint(v)
		for _, tok := range db.ComputeBlindIndexCandidatesForTenant(mq.tenantID, mq.table, blindCol, valStr) {
			set[tok] = true
		}
	}
	return set
}

func (mq *ModelQuery[T]) recordBlindCandidateSet(r Record, blindCol string, values ...any) map[string]bool {
	rowTenant := strings.TrimSpace(mq.tenantID)
	if rowTenant == "" && mq != nil && mq.meta != nil && mq.meta.RLSField != nil && r != nil {
		rowTenant = strings.TrimSpace(r.String(mq.meta.RLSField.Column))
	}
	db := mq.effectiveDB()
	set := make(map[string]bool, len(values)*2)
	for _, v := range values {
		rv := reflect.ValueOf(v)
		if rv.IsValid() && rv.Kind() == reflect.Slice {
			for i := 0; i < rv.Len(); i++ {
				elemStr := fmt.Sprint(rv.Index(i).Interface())
				for _, tok := range db.ComputeBlindIndexCandidatesForTenant(rowTenant, mq.table, blindCol, elemStr) {
					set[tok] = true
				}
			}
			continue
		}
		valStr := fmt.Sprint(v)
		for _, tok := range db.ComputeBlindIndexCandidatesForTenant(rowTenant, mq.table, blindCol, valStr) {
			set[tok] = true
		}
	}
	return set
}

// WhereEq adds an equality filter (utilizing O(1) secondary indexes when available, and automatically
// routing through HMAC-SHA256 blind indexes when column has a `blind_index` tag).
func (mq *ModelQuery[T]) WhereEq(column string, value any) *ModelQuery[T] {
	mq = mq.cow()
	if blindCol, ok := mq.resolveBlindIndexColumn(column); ok {
		plainVal := fmt.Sprint(value)
		if mq.meta != nil && mq.meta.RLSField != nil {
			mq.eqFilters = append(mq.eqFilters, eqFilter{
				column:   blindCol,
				value:    plainVal,
				blindCol: blindCol,
				plainVal: plainVal,
			})
			return mq
		}
		candidates := mq.effectiveDB().ComputeBlindIndexCandidates(mq.table, blindCol, plainVal)
		if len(candidates) == 1 {
			mq.eqFilters = append(mq.eqFilters, eqFilter{column: blindCol, value: candidates[0]})
			return mq
		}
		if len(candidates) > 1 {
			set := make(map[string]bool, len(candidates))
			for _, c := range candidates {
				set[c] = true
			}
			mq.predicates = append(mq.predicates, func(r Record) bool {
				return set[r.String(blindCol)]
			})
			return mq
		}
	}
	mq.eqFilters = append(mq.eqFilters, eqFilter{column: column, value: fmt.Sprint(value)})
	return mq
}

// WhereBlind adds an explicit zero-knowledge HMAC-SHA256 blind-index equality filter on column.
func (mq *ModelQuery[T]) WhereBlind(column string, value any) *ModelQuery[T] {
	if _, ok := mq.resolveBlindIndexColumn(column); ok {
		return mq.WhereEq(column, value)
	}
	mq = mq.cow()
	blindCol := strings.TrimSpace(column)
	if !strings.HasSuffix(blindCol, "_bidx") {
		blindCol = blindCol + "_bidx"
	}
	plainVal := fmt.Sprint(value)
	if mq.meta != nil && mq.meta.RLSField != nil {
		mq.eqFilters = append(mq.eqFilters, eqFilter{
			column:   blindCol,
			value:    plainVal,
			blindCol: blindCol,
			plainVal: plainVal,
		})
		return mq
	}
	candidates := mq.effectiveDB().ComputeBlindIndexCandidates(mq.table, blindCol, plainVal)
	if len(candidates) == 1 {
		mq.eqFilters = append(mq.eqFilters, eqFilter{column: blindCol, value: candidates[0]})
		return mq
	}
	if len(candidates) > 1 {
		set := make(map[string]bool, len(candidates))
		for _, c := range candidates {
			set[c] = true
		}
		mq.predicates = append(mq.predicates, func(r Record) bool {
			return set[r.String(blindCol)]
		})
	}
	return mq
}

// OrWhereBlind adds a disjunctive (OR) zero-knowledge HMAC-SHA256 blind-index equality filter on column.
func (mq *ModelQuery[T]) OrWhereBlind(column string, value any) *ModelQuery[T] {
	mq = mq.cow()
	blindCol, ok := mq.resolveBlindIndexColumn(column)
	if !ok {
		blindCol = strings.TrimSpace(column)
		if !strings.HasSuffix(blindCol, "_bidx") {
			blindCol = blindCol + "_bidx"
		}
	}
	if mq.meta != nil && mq.meta.RLSField != nil {
		mq.orPredicates = append(mq.orPredicates, func(r Record) bool {
			set := mq.recordBlindCandidateSet(r, blindCol, value)
			return set[r.String(blindCol)]
		})
		return mq
	}
	set := mq.blindCandidateSetForValues(blindCol, value)
	mq.orPredicates = append(mq.orPredicates, func(r Record) bool {
		return set[r.String(blindCol)]
	})
	return mq
}

// Where adds a comparison filter supporting "=", "!=", "<>", "<", "<=", ">", ">=",
// "IN", "NOT IN", "LIKE", "CONTAINS", "IS NULL", and "IS NOT NULL".
func (mq *ModelQuery[T]) Where(column, operator string, value any) *ModelQuery[T] {
	op := strings.ToUpper(strings.TrimSpace(operator))
	if op == "=" || op == "==" {
		return mq.WhereEq(column, value)
	}
	mq = mq.cow()
	if blindCol, ok := mq.resolveBlindIndexColumn(column); ok {
		isRLS := mq.meta != nil && mq.meta.RLSField != nil
		switch op {
		case "!=", "<>":
			if isRLS {
				mq.predicates = append(mq.predicates, func(r Record) bool {
					set := mq.recordBlindCandidateSet(r, blindCol, value)
					return !set[r.String(blindCol)]
				})
				return mq
			}
			set := mq.blindCandidateSetForValues(blindCol, value)
			mq.predicates = append(mq.predicates, func(r Record) bool {
				return !set[r.String(blindCol)]
			})
			return mq
		case "IN":
			if isRLS {
				mq.predicates = append(mq.predicates, func(r Record) bool {
					set := mq.recordBlindCandidateSet(r, blindCol, value)
					return set[r.String(blindCol)]
				})
				return mq
			}
			set := mq.blindCandidateSetForValues(blindCol, value)
			mq.predicates = append(mq.predicates, func(r Record) bool {
				return set[r.String(blindCol)]
			})
			return mq
		case "NOT IN":
			if isRLS {
				mq.predicates = append(mq.predicates, func(r Record) bool {
					set := mq.recordBlindCandidateSet(r, blindCol, value)
					return !set[r.String(blindCol)]
				})
				return mq
			}
			set := mq.blindCandidateSetForValues(blindCol, value)
			mq.predicates = append(mq.predicates, func(r Record) bool {
				return !set[r.String(blindCol)]
			})
			return mq
		}
	}
	mq.predicates = append(mq.predicates, func(r Record) bool {
		return evaluateComparison(r[column], op, value)
	})
	return mq
}

// WhereIn filters records where column's value is in values.
func (mq *ModelQuery[T]) WhereIn(column string, values ...any) *ModelQuery[T] {
	mq = mq.cow()
	if blindCol, ok := mq.resolveBlindIndexColumn(column); ok {
		if mq.meta != nil && mq.meta.RLSField != nil {
			cpVals := append([]any{}, values...)
			mq.predicates = append(mq.predicates, func(r Record) bool {
				set := mq.recordBlindCandidateSet(r, blindCol, cpVals...)
				return set[r.String(blindCol)]
			})
			return mq
		}
		set := mq.blindCandidateSetForValues(blindCol, values...)
		mq.predicates = append(mq.predicates, func(r Record) bool {
			return set[r.String(blindCol)]
		})
		return mq
	}
	set := make(map[string]bool, len(values))
	for _, v := range values {
		set[fmt.Sprint(v)] = true
	}
	mq.predicates = append(mq.predicates, func(r Record) bool {
		return set[r.String(column)]
	})
	return mq
}

// OrderBy sets the sort column and direction.
func (mq *ModelQuery[T]) OrderBy(column string, desc bool) *ModelQuery[T] {
	mq = mq.cow()
	mq.orderCol = column
	mq.orderDesc = desc
	return mq
}

// OrderByDesc sets descending sort order on column.
func (mq *ModelQuery[T]) OrderByDesc(column string) *ModelQuery[T] {
	return mq.OrderBy(column, true)
}

// Limit caps the maximum number of models returned.
func (mq *ModelQuery[T]) Limit(n int) *ModelQuery[T] {
	mq = mq.cow()
	mq.limit = n
	return mq
}

// Offset skips the first n matching models.
func (mq *ModelQuery[T]) Offset(n int) *ModelQuery[T] {
	mq = mq.cow()
	mq.offset = n
	return mq
}

// AsOfTx configures the query to evaluate against the immutable MVCC snapshot at (or immediately preceding) txID.
// All read methods, including deep With(...) eager loads, WithCount(...), and WhereHas(...), evaluate against the historical snapshot.
// Write operations on a time-travel query return ErrTimeTravelReadOnly.
func (mq *ModelQuery[T]) AsOfTx(txID uint64) *ModelQuery[T] {
	mq = mq.cow()
	cp := txID
	mq.asOfTx = &cp
	mq.asOfTime = nil
	return mq
}

// AsOfTime configures the query to evaluate against the latest immutable MVCC snapshot committed at or before ts.
// All read methods, including deep With(...) eager loads, WithCount(...), and WhereHas(...), evaluate against the historical snapshot.
// Write operations on a time-travel query return ErrTimeTravelReadOnly.
func (mq *ModelQuery[T]) AsOfTime(ts time.Time) *ModelQuery[T] {
	mq = mq.cow()
	cp := ts.UTC()
	mq.asOfTime = &cp
	mq.asOfTx = nil
	return mq
}

func (mq *ModelQuery[T]) isTimeTravel() bool {
	return mq != nil && (mq.asOfTx != nil || mq.asOfTime != nil)
}

func (mq *ModelQuery[T]) runRead(ctx context.Context, fn func(tx *Tx) error) error {
	db := mq.effectiveDB()
	observe := db.hasObservers()
	var start time.Time
	if observe {
		start = time.Now().UTC()
	}
	var err error
	if mq.isTimeTravel() {
		err = db.WithHistoricalReadTx(ctx, mq.asOfTx, mq.asOfTime, fn)
	} else if mq.tx != nil {
		err = runWithBoundTxContext(mq.tx, ctx, fn)
	} else {
		err = db.WithReadTx(ctx, fn)
	}
	if observe {
		end := time.Now().UTC()
		meta := mq.buildObserverMeta(ctx, "select", start, end, err, true)
		db.emitEvent(ctx, "store.eloquent.query", meta)
	}
	return err
}

func (mq *ModelQuery[T]) runWrite(ctx context.Context, fn func(tx *Tx) error) error {
	if mq.isTimeTravel() {
		return ErrTimeTravelReadOnly
	}
	db := mq.effectiveDB()
	observe := db.hasObservers()
	var start time.Time
	if observe {
		start = time.Now().UTC()
	}
	var err error
	if mq.tx != nil {
		if mq.tx.readOnly {
			err = ErrReadOnlyTx
		} else {
			err = runWithBoundTxContext(mq.tx, ctx, fn)
		}
	} else {
		err = db.WithTx(ctx, fn)
	}
	if observe {
		end := time.Now().UTC()
		meta := mq.buildObserverMeta(ctx, "write", start, end, err, false)
		db.emitEvent(ctx, "store.eloquent.query", meta)
	}
	return err
}

func (mq *ModelQuery[T]) buildObserverMeta(ctx context.Context, op string, start, end time.Time, err error, ignoreNotFound bool) map[string]any {
	orderBy := ""
	if mq.orderCol != "" {
		dir := "ASC"
		if mq.orderDesc {
			dir = "DESC"
		}
		orderBy = mq.orderCol + " " + dir
	}
	var asOfTx uint64
	if mq.asOfTx != nil {
		asOfTx = *mq.asOfTx
	}
	asOfTime := ""
	if mq.asOfTime != nil {
		asOfTime = mq.asOfTime.UTC().Format(time.RFC3339)
	}
	tid := strings.TrimSpace(mq.tenantID)
	if tid == "" && ctx != nil {
		tid = CurrentTenantID(ctx)
	}
	rlsEnforced := mq.meta != nil && mq.meta.RLSField != nil && !mq.withoutRLS && !IsRLSBypassed(ctx)
	blindUsed := false
	for _, f := range mq.eqFilters {
		if f.blindCol != "" || strings.HasSuffix(f.column, "_bidx") {
			blindUsed = true
			break
		}
	}
	meta := map[string]any{
		"op":               op,
		"table":            mq.table,
		"time_travel":      mq.isTimeTravel(),
		"as_of_tx":         asOfTx,
		"as_of_time":       asOfTime,
		"order_by":         orderBy,
		"limit":            mq.limit,
		"offset":           mq.offset,
		"tenant_id":        tid,
		"rls_enforced":     rlsEnforced,
		"blind_index_used": blindUsed,
		"filters_count":    len(mq.eqFilters) + len(mq.predicates) + len(mq.txPredicates),
		"preloads":         strings.Join(mq.preloads, ","),
		"start_unix_nano":  start.UnixNano(),
		"end_unix_nano":    end.UnixNano(),
		"duration_ns":      end.Sub(start).Nanoseconds(),
	}
	if err != nil && (!ignoreNotFound || !errors.Is(err, ErrNotFound)) {
		meta["error"] = err.Error()
	}
	return meta
}

func (mq *ModelQuery[T]) recordMatchesBase(tx *Tx, r Record) bool {
	var txCtx context.Context
	if tx != nil {
		txCtx = tx.Context()
	}
	tenantID, rlsCol, enforced, err := mq.resolveRLSTenant(txCtx)
	if err != nil {
		return false
	}
	if rlsCol != "" && (enforced || tenantID != "") {
		if strings.TrimSpace(r.String(rlsCol)) != tenantID {
			return false
		}
	}
	db := mq.effectiveDB()
	for _, eq := range mq.eqFilters {
		if eq.blindCol != "" {
			rowTenant := tenantID
			if rowTenant == "" && rlsCol != "" {
				rowTenant = strings.TrimSpace(r.String(rlsCol))
			}
			candidates := db.ComputeBlindIndexCandidatesForTenant(rowTenant, mq.table, eq.blindCol, eq.plainVal)
			matched := false
			actual := r.String(eq.blindCol)
			for _, c := range candidates {
				if actual == c {
					matched = true
					break
				}
			}
			if !matched {
				return false
			}
			continue
		}
		if r.String(eq.column) != eq.value {
			return false
		}
	}
	for _, pred := range mq.predicates {
		if !pred(r) {
			return false
		}
	}
	for _, txPred := range mq.txPredicates {
		if !txPred(tx, r) {
			return false
		}
	}
	return true
}

func (mq *ModelQuery[T]) isPartialProjection() bool {
	if mq == nil || len(mq.selectCols) == 0 {
		return false
	}
	selected := make(map[string]bool, len(mq.selectCols)+1)
	for _, c := range mq.selectCols {
		if c == "*" {
			return false
		}
		selected[c] = true
	}
	if mq.meta == nil {
		return true
	}
	selected[mq.primaryKeyColumn()] = true
	for _, fm := range mq.meta.Fields {
		if !selected[fm.Column] {
			return true
		}
	}
	return false
}

func (mq *ModelQuery[T]) hydrateRecordsIntoSlice(items []T, recs []Record, db *DB) {
	if len(recs) == 0 || mq.meta == nil {
		return
	}
	pkCol := mq.primaryKeyColumn()
	partial := mq.isPartialProjection()
	tClean := strings.TrimSpace(mq.table)

	if partial {
		selected := make(map[string]bool, len(mq.selectCols)+1)
		selected[pkCol] = true
		for _, c := range mq.selectCols {
			selected[c] = true
		}
		// Pre-resolve active field subset once for all rows
		activeFields := make([]*fieldMeta, 0, len(mq.selectCols)+1)
		for _, fm := range mq.meta.Fields {
			if selected[fm.Column] || fm.IsPrimary {
				activeFields = append(activeFields, fm)
			}
		}
		if db != nil && tClean != "" {
			db.eloquentMu.Lock()
			if db.partialModelIDs == nil {
				db.partialModelIDs = make(map[string]bool, len(recs))
			}
			for _, rec := range recs {
				if id := strings.TrimSpace(rec.String(pkCol)); id != "" {
					db.partialModelIDs[partialModelKey(tClean, id)] = true
				}
			}
			db.eloquentMu.Unlock()
		}
		itemsVal := reflect.ValueOf(items)
		hasRLS := mq.meta.RLSField != nil
		for i, rec := range recs {
			elem := itemsVal.Index(i)
			rowTenant := ""
			if hasRLS && rec != nil {
				rowTenant = strings.TrimSpace(rec.String(mq.meta.RLSField.Column))
			}
			for _, fm := range activeFields {
				raw, ok := rec[fm.Column]
				if !ok || raw == nil {
					continue
				}
				fv := elem.FieldByIndex(fm.Index)
				if fm.Cast != "" {
					decodeCastValueWithTenant(fv, raw, fm, mq.meta.TableName, rowTenant, db)
					continue
				}
				assignReflectedValue(fv, raw)
			}
		}
		return
	}

	if db != nil && tClean != "" {
		db.eloquentMu.RLock()
		hasPartials := len(db.partialModelIDs) > 0
		db.eloquentMu.RUnlock()
		if hasPartials {
			db.eloquentMu.Lock()
			for _, rec := range recs {
				if id := strings.TrimSpace(rec.String(pkCol)); id != "" {
					delete(db.partialModelIDs, partialModelKey(tClean, id))
				}
			}
			db.eloquentMu.Unlock()
		}
	}

	itemsVal := reflect.ValueOf(items)
	for i, rec := range recs {
		populateStructFieldsFromRecordWithDB(itemsVal.Index(i), rec, mq.meta, db)
	}
}

func (mq *ModelQuery[T]) hydrateSingleRecord(rec Record, db *DB) T {
	pkCol := mq.primaryKeyColumn()
	id := strings.TrimSpace(rec.String(pkCol))
	if !mq.isPartialProjection() {
		if db != nil && id != "" {
			db.clearPartialModel(mq.table, id)
		}
		return recordToStructValueWithDB(rec, mq.meta, db).Interface().(T)
	}
	if db != nil && id != "" {
		db.markPartialModel(mq.table, id)
	}
	selected := make(map[string]bool, len(mq.selectCols)+1)
	selected[pkCol] = true
	for _, c := range mq.selectCols {
		selected[c] = true
	}
	if mq.meta == nil {
		var zero T
		return zero
	}
	ptrVal := reflect.New(mq.meta.StructType)
	elem := ptrVal.Elem()
	rowTenant := ""
	if mq.meta.RLSField != nil && rec != nil {
		rowTenant = strings.TrimSpace(rec.String(mq.meta.RLSField.Column))
	}
	for _, fm := range mq.meta.Fields {
		if !selected[fm.Column] && !fm.IsPrimary {
			continue
		}
		raw, ok := rec[fm.Column]
		if !ok || raw == nil {
			continue
		}
		fv := elem.FieldByIndex(fm.Index)
		if fm.Cast != "" {
			decodeCastValueWithTenant(fv, raw, fm, mq.meta.TableName, rowTenant, db)
			continue
		}
		assignReflectedValue(fv, raw)
	}
	return elem.Interface().(T)
}

func (mq *ModelQuery[T]) matchingRecords(tx *Tx) ([]Record, error) {
	mq = mq.withRegisteredGlobalScopes()
	var txCtx context.Context
	if tx != nil {
		txCtx = tx.Context()
	}
	tenantID, rlsCol, enforced, err := mq.resolveRLSTenant(txCtx)
	if err != nil {
		return nil, err
	}
	db := mq.effectiveDB()
	qb := tx.Query(mq.table)
	if rlsCol != "" && (enforced || tenantID != "") {
		qb = qb.WhereEq(rlsCol, tenantID)
	}
	if len(mq.orPredicates) == 0 && len(mq.orTxPredicates) == 0 && len(mq.txPredicates) == 0 {
		for _, eq := range mq.eqFilters {
			if eq.blindCol != "" {
				if tenantID != "" || rlsCol == "" {
					candidates := db.ComputeBlindIndexCandidatesForTenant(tenantID, mq.table, eq.blindCol, eq.plainVal)
					if len(candidates) == 1 {
						qb = qb.WhereEq(eq.blindCol, candidates[0])
						continue
					}
					if len(candidates) > 1 {
						set := make(map[string]bool, len(candidates))
						for _, c := range candidates {
							set[c] = true
						}
						bCol := eq.blindCol
						qb = qb.Where(func(r Record) bool {
							return set[r.String(bCol)]
						})
						continue
					}
				}
				bCol := eq.blindCol
				pVal := eq.plainVal
				qb = qb.Where(func(r Record) bool {
					set := mq.recordBlindCandidateSet(r, bCol, pVal)
					return set[r.String(bCol)]
				})
				continue
			}
			qb = qb.WhereEq(eq.column, eq.value)
		}
		for _, pred := range mq.predicates {
			qb = qb.Where(pred)
		}
	} else {
		qb = qb.Where(func(r Record) bool {
			if mq.recordMatchesBase(tx, r) {
				return true
			}
			for _, orPred := range mq.orPredicates {
				if orPred(r) {
					return true
				}
			}
			for _, orTxPred := range mq.orTxPredicates {
				if orTxPred(tx, r) {
					return true
				}
			}
			return false
		})
	}
	if mq.meta != nil && mq.meta.SoftDeleteField != nil {
		sdCol := mq.meta.SoftDeleteField.Column
		if mq.onlyTrashed {
			qb = qb.Where(func(r Record) bool {
				return strings.TrimSpace(r.String(sdCol)) != ""
			})
		} else if !mq.withTrashed {
			qb = qb.Where(func(r Record) bool {
				return strings.TrimSpace(r.String(sdCol)) == ""
			})
		}
	}
	if mq.orderCol != "" {
		qb = qb.OrderBy(mq.orderCol, mq.orderDesc)
	}
	all, err := qb.All()
	if err != nil {
		return nil, err
	}
	if mq.customRecordBatchFilter != nil && len(all) > 0 {
		all = mq.customRecordBatchFilter(all)
	}
	if mq.customRecordSorter != nil && len(all) > 1 {
		sort.SliceStable(all, func(i, j int) bool {
			return mq.customRecordSorter(all[i], all[j])
		})
	}
	if rlsCol != "" && len(all) > 0 {
		for _, r := range all {
			rowTenant := tenantID
			if rowTenant == "" {
				rowTenant = strings.TrimSpace(r.String(rlsCol))
			}
			if verr := verifyRecordTenantCryptography(r, rowTenant, mq.meta, db); verr != nil {
				return nil, verr
			}
		}
	}
	if mq.offset > 0 {
		if mq.offset >= len(all) {
			return nil, nil
		}
		all = all[mq.offset:]
	}
	if mq.limit > 0 && len(all) > mq.limit {
		all = all[:mq.limit]
	}
	return all, nil
}

// Create inserts a new model into the database, executing BeforeSave/BeforeCreate, Observer Creating/Saving, and AfterCreate/AfterSave hooks.
func (mq *ModelQuery[T]) Create(ctx context.Context, model *T) error {
	if mq.isTimeTravel() {
		return ErrTimeTravelReadOnly
	}
	if model == nil || mq.meta == nil {
		return ErrSchemaViolation
	}
	db := mq.effectiveDB()
	return mq.runWrite(ctx, func(tx *Tx) error {
		txCtx := tx.Context()
		rv := reflect.ValueOf(model).Elem()
		if _, err := mq.resolveAndBindModelTenant(txCtx, rv); err != nil {
			return err
		}
		if !mq.withoutEvents {
			if h, ok := any(model).(BeforeSaveHook); ok {
				if err := h.BeforeSave(txCtx); err != nil {
					return err
				}
			}
			if err := mq.fireObserverSaving(txCtx, model); err != nil {
				return err
			}
			if h, ok := any(model).(BeforeCreateHook); ok {
				if err := h.BeforeCreate(txCtx); err != nil {
					return err
				}
			}
			if err := mq.fireObserverCreating(txCtx, model); err != nil {
				return err
			}
		}

		now := time.Now().UTC()
		rv = reflect.ValueOf(model).Elem()
		if _, err := mq.resolveAndBindModelTenant(txCtx, rv); err != nil {
			return err
		}
		for _, fm := range mq.meta.Fields {
			fv := rv.FieldByIndex(fm.Index)
			if fm.IsPrimary && strings.TrimSpace(fmt.Sprint(fv.Interface())) == "" {
				assignReflectedValue(fv, newModelID(singularSnake(mq.table)))
			}
			if fm.VersionLock {
				curVer := int64(0)
				if fv.CanInt() {
					curVer = fv.Int()
				}
				if curVer <= 0 {
					assignReflectedValue(fv, 1)
				}
			}
			if fm.AutoNowAdd || fm.AutoNow {
				if fv.Type() == reflect.TypeOf(time.Time{}) {
					if fv.Interface().(time.Time).IsZero() || fm.AutoNow {
						fv.Set(reflect.ValueOf(now))
					}
				} else if fv.Kind() == reflect.String {
					if fv.String() == "" || fm.AutoNow {
						fv.SetString(now.Format(time.RFC3339Nano))
					}
				}
			}
		}

		rec := structToRecordWithDB(rv, mq.meta, db)
		inserted, ierr := tx.Insert(mq.table, rec)
		if ierr != nil {
			return ierr
		}
		if err := mq.touchParentTimestamps(tx, inserted, now); err != nil {
			return err
		}
		if db != nil {
			db.clearPartialModel(mq.table, inserted.String(mq.primaryKeyColumn()))
		}
		populateStructFieldsFromRecordWithDB(rv, inserted, mq.meta, db)

		if !mq.withoutEvents {
			if h, ok := any(model).(AfterCreateHook); ok {
				if err := h.AfterCreate(txCtx); err != nil {
					return err
				}
			}
			if err := mq.fireObserverCreated(txCtx, model); err != nil {
				return err
			}
			if h, ok := any(model).(AfterSaveHook); ok {
				if err := h.AfterSave(txCtx); err != nil {
					return err
				}
			}
			if err := mq.fireObserverSaved(txCtx, model); err != nil {
				return err
			}
			mq.scheduleAfterCommit(tx, "created", model, nil)
			mq.scheduleAfterCommit(tx, "saved", model, nil)
		}
		return nil
	})
}

// Save inserts or updates model in the database, executing hooks, observers, dirty tracking, and optimistic locking.
func (mq *ModelQuery[T]) Save(ctx context.Context, model *T) error {
	if mq.isTimeTravel() {
		return ErrTimeTravelReadOnly
	}
	if model == nil || mq.meta == nil {
		return ErrSchemaViolation
	}
	if mq.isPartialProjection() {
		return ErrPartialModelWrite
	}
	db := mq.effectiveDB()
	rv := reflect.ValueOf(model).Elem()
	var id string
	if mq.meta.PrimaryField != nil {
		id = strings.TrimSpace(fmt.Sprint(rv.FieldByIndex(mq.meta.PrimaryField.Index).Interface()))
	}
	if id != "" && db != nil && db.isPartialModel(mq.table, id) {
		return ErrPartialModelWrite
	}

	return mq.runWrite(ctx, func(tx *Tx) error {
		txCtx := tx.Context()
		var existingRec Record
		isExisting := false
		if id != "" {
			if r, err := tx.Get(mq.table, id); err == nil {
				existingRec = r
				isExisting = true
			}
		}
		if !isExisting {
			return mq.Create(txCtx, model)
		}

		tenantID, rlsCol, enforced, err := mq.resolveRLSTenant(txCtx)
		if err != nil {
			return err
		}
		if rlsCol != "" {
			existingTenant := strings.TrimSpace(existingRec.String(rlsCol))
			if (enforced || tenantID != "") && existingTenant != tenantID {
				return fmt.Errorf("%w: cannot save record %q belonging to tenant %q from tenant context %q", ErrCrossTenantAccess, id, existingTenant, tenantID)
			}
			modelTenant := extractStructRLSTenant(rv, mq.meta)
			if modelTenant != "" && existingTenant != "" && modelTenant != existingTenant {
				return fmt.Errorf("%w: cannot reassign record %q from tenant %q to tenant %q", ErrCrossTenantAccess, id, existingTenant, modelTenant)
			}
			if mq.meta.RLSField != nil && modelTenant == "" && existingTenant != "" {
				assignReflectedValue(rv.FieldByIndex(mq.meta.RLSField.Index), existingTenant)
			}
			if verr := verifyRecordTenantCryptography(existingRec, existingTenant, mq.meta, db); verr != nil {
				return verr
			}
		}

		oldModel := recordToStructValueWithDB(existingRec, mq.meta, db).Interface().(T)
		changes := DiffModels(oldModel, *model)

		if !mq.withoutEvents {
			if h, ok := any(model).(BeforeSaveHook); ok {
				if err := h.BeforeSave(txCtx); err != nil {
					return err
				}
			}
			if err := mq.fireObserverSaving(txCtx, model); err != nil {
				return err
			}
			if h, ok := any(model).(BeforeUpdateHook); ok {
				if err := h.BeforeUpdate(txCtx); err != nil {
					return err
				}
			}
			if err := mq.fireObserverUpdating(txCtx, model, changes); err != nil {
				return err
			}
		}

		now := time.Now().UTC()
		rv = reflect.ValueOf(model).Elem()
		var expectedVersion int64
		if mq.meta.VersionField != nil {
			vf := rv.FieldByIndex(mq.meta.VersionField.Index)
			if vf.CanInt() {
				expectedVersion = vf.Int()
			}
			if expectedVersion <= 0 {
				expectedVersion = int64(existingRec.Int(mq.meta.VersionField.Column))
			}
		}

		for _, fm := range mq.meta.Fields {
			fv := rv.FieldByIndex(fm.Index)
			if fm.IsPrimary && strings.TrimSpace(fmt.Sprint(fv.Interface())) == "" {
				assignReflectedValue(fv, newModelID(singularSnake(mq.table)))
			}
			if fm.AutoNow {
				if fv.Type() == reflect.TypeOf(time.Time{}) {
					fv.Set(reflect.ValueOf(now))
				} else if fv.Kind() == reflect.String {
					fv.SetString(now.Format(time.RFC3339Nano))
				} else {
					assignReflectedValue(fv, now)
				}
			}
			if fm.AutoNowAdd {
				if fv.Type() == reflect.TypeOf(time.Time{}) && fv.Interface().(time.Time).IsZero() {
					fv.Set(reflect.ValueOf(now))
				} else if fv.Kind() == reflect.String && fv.String() == "" {
					fv.SetString(now.Format(time.RFC3339Nano))
				}
			}
		}

		if mq.meta.VersionField != nil {
			curRec, gerr := tx.Get(mq.table, id)
			if gerr != nil {
				return gerr
			}
			storedVersion := int64(curRec.Int(mq.meta.VersionField.Column))
			if storedVersion != expectedVersion {
				return fmt.Errorf("%w: table %s id %s expected version %d but found %d", ErrOptimisticLock, mq.table, id, expectedVersion, storedVersion)
			}
			assignReflectedValue(rv.FieldByIndex(mq.meta.VersionField.Index), storedVersion+1)
		}
		rec := structToRecordWithDB(rv, mq.meta, db)
		saved, uerr := tx.Upsert(mq.table, rec)
		if uerr != nil {
			return uerr
		}
		if err := mq.touchParentTimestamps(tx, saved, now); err != nil {
			return err
		}
		if db != nil {
			db.clearPartialModel(mq.table, id)
		}
		populateStructFieldsFromRecordWithDB(rv, saved, mq.meta, db)
		finalChanges := DiffModels(oldModel, *model)

		if !mq.withoutEvents {
			if h, ok := any(model).(AfterUpdateHook); ok {
				if err := h.AfterUpdate(txCtx); err != nil {
					return err
				}
			}
			if err := mq.fireObserverUpdated(txCtx, model, finalChanges); err != nil {
				return err
			}
			if h, ok := any(model).(AfterSaveHook); ok {
				if err := h.AfterSave(txCtx); err != nil {
					return err
				}
			}
			if err := mq.fireObserverSaved(txCtx, model); err != nil {
				return err
			}
			mq.scheduleAfterCommit(tx, "updated", model, finalChanges)
			mq.scheduleAfterCommit(tx, "saved", model, nil)
		}
		return nil
	})
}

// Update updates a record by id with patch (automatically refreshing updated_at, checking version locks, and firing observers).
func (mq *ModelQuery[T]) Update(ctx context.Context, id string, patch map[string]any) (T, error) {
	var zero T
	if mq.isTimeTravel() {
		return zero, ErrTimeTravelReadOnly
	}
	db := mq.effectiveDB()
	var out T
	err := mq.runWrite(ctx, func(tx *Tx) error {
		txCtx := tx.Context()
		tenantID, rlsCol, enforced, err := mq.resolveRLSTenant(txCtx)
		if err != nil {
			return err
		}
		now := time.Now().UTC()

		existingRec, gerr := tx.Get(mq.table, id)
		if gerr != nil {
			return gerr
		}
		if mq.hasAuthFilter && !mq.recordMatchesBase(tx, existingRec) {
			return ErrUnauthorized
		}

		rowTenant := tenantID
		if rlsCol != "" {
			existingTenant := strings.TrimSpace(existingRec.String(rlsCol))
			if (enforced || tenantID != "") && existingTenant != tenantID {
				return fmt.Errorf("%w: cannot update record %q belonging to tenant %q from tenant context %q", ErrCrossTenantAccess, id, existingTenant, tenantID)
			}
			if patchedTenant, hasPatch := patch[rlsCol]; hasPatch {
				pt := strings.TrimSpace(fmt.Sprint(patchedTenant))
				if pt != "" && pt != existingTenant {
					return fmt.Errorf("%w: cannot reassign record %q from tenant %q to tenant %q", ErrCrossTenantAccess, id, existingTenant, pt)
				}
			}
			if rowTenant == "" {
				rowTenant = existingTenant
			}
			if verr := verifyRecordTenantCryptography(existingRec, rowTenant, mq.meta, db); verr != nil {
				return verr
			}
		}

		oldModel := recordToStructValueWithDB(existingRec, mq.meta, db).Interface().(T)
		previewRec := cloneRecord(existingRec)
		cp := make(map[string]any, len(patch)+4)
		for k, v := range patch {
			plainVal := v
			isNull := isExplicitNullValue(plainVal)
			if isNull {
				v = nil
			}
			if mq.meta != nil {
				if fm, ok := mq.meta.ByColumn[k]; ok {
					if !isNull && fm.Cast != "" {
						v = encodeRawCastValueWithTenant(v, fm, mq.table, rowTenant, db)
					}
					if fm.BlindIndexColumn != "" {
						if isNull {
							cp[fm.BlindIndexColumn] = ""
							previewRec[fm.BlindIndexColumn] = ""
						} else {
							plainStr := strings.TrimSpace(fmt.Sprint(plainVal))
							if strings.HasPrefix(plainStr, encryptedValuePrefix) || strings.HasPrefix(plainStr, "enc:v2:") {
								plainStr = db.decryptFieldValueForTenant(rowTenant, plainStr, mq.table, fm.Column)
							}
							bidx := db.ComputeBlindIndexForTenant(rowTenant, mq.table, fm.BlindIndexColumn, plainStr)
							cp[fm.BlindIndexColumn] = bidx
							previewRec[fm.BlindIndexColumn] = bidx
						}
					}
					if fm.GeohashColumn != "" {
						if isNull {
							cp[fm.GeohashColumn] = ""
							previewRec[fm.GeohashColumn] = ""
						} else {
							if gp, ok := plainVal.(GeoPoint); ok {
								v = gp.String()
							}
							if pt, ok := ParseGeoPoint(plainVal); ok && !pt.IsZero() {
								gh := EncodeStoreGeohash(pt.Lat, pt.Lon, 9)
								cp[fm.GeohashColumn] = gh
								previewRec[fm.GeohashColumn] = gh
							}
						}
					}
				}
			}
			cp[k] = v
			previewRec[k] = v
		}
		if mq.meta != nil {
			if _, hasUpdatedAt := mq.meta.ByColumn["updated_at"]; hasUpdatedAt {
				cp["updated_at"] = now.Format(time.RFC3339Nano)
				previewRec["updated_at"] = cp["updated_at"]
			}
		}
		previewModel := recordToStructValueWithDB(previewRec, mq.meta, db).Interface().(T)
		changes := DiffModels(oldModel, previewModel)

		if !mq.withoutEvents {
			if err := mq.fireObserverSaving(txCtx, &previewModel); err != nil {
				return err
			}
			if err := mq.fireObserverUpdating(txCtx, &previewModel, changes); err != nil {
				return err
			}
		}

		if mq.meta != nil && mq.meta.VersionField != nil {
			vCol := mq.meta.VersionField.Column
			curRec, gerr := tx.Get(mq.table, id)
			if gerr != nil {
				return gerr
			}
			storedVer := curRec.Int(vCol)
			if reqVer, hasVer := patch[vCol]; hasVer {
				reqInt, _ := strconv.Atoi(fmt.Sprint(reqVer))
				if reqInt != storedVer {
					return fmt.Errorf("%w: table %s id %s expected version %d but found %d", ErrOptimisticLock, mq.table, id, reqInt, storedVer)
				}
			}
			cp[vCol] = storedVer + 1
		}
		updated, uerr := tx.Update(mq.table, id, cp)
		if uerr != nil {
			return uerr
		}
		if err := mq.touchParentTimestamps(tx, updated, now); err != nil {
			return err
		}
		out = recordToStructValueWithDB(updated, mq.meta, db).Interface().(T)
		finalChanges := DiffModels(oldModel, out)
		if !mq.withoutEvents {
			if err := mq.fireObserverUpdated(txCtx, &out, finalChanges); err != nil {
				return err
			}
			if err := mq.fireObserverSaved(txCtx, &out); err != nil {
				return err
			}
			mq.scheduleAfterCommit(tx, "updated", &out, finalChanges)
			mq.scheduleAfterCommit(tx, "saved", &out, nil)
		}
		return nil
	})
	if err != nil {
		return zero, err
	}
	return out, nil
}

// Delete soft-deletes the record by id if T has a soft_delete field (deleted_at), or hard-deletes it otherwise.
func (mq *ModelQuery[T]) Delete(ctx context.Context, id string) error {
	if mq.isTimeTravel() {
		return ErrTimeTravelReadOnly
	}
	db := mq.effectiveDB()
	return mq.runWrite(ctx, func(tx *Tx) error {
		txCtx := tx.Context()
		tenantID, rlsCol, enforced, err := mq.resolveRLSTenant(txCtx)
		if err != nil {
			return err
		}
		var target T
		if r, gerr := tx.Get(mq.table, id); gerr == nil {
			if mq.hasAuthFilter && !mq.recordMatchesBase(tx, r) {
				return ErrUnauthorized
			}
			if rlsCol != "" {
				existingTenant := strings.TrimSpace(r.String(rlsCol))
				if (enforced || tenantID != "") && existingTenant != tenantID {
					return fmt.Errorf("%w: cannot delete record %q belonging to tenant %q from tenant context %q", ErrCrossTenantAccess, id, existingTenant, tenantID)
				}
				if verr := verifyRecordTenantCryptography(r, existingTenant, mq.meta, db); verr != nil {
					return verr
				}
			}
			target = recordToStructValueWithDB(r, mq.meta, db).Interface().(T)
		}
		if !mq.withoutEvents {
			if h, ok := any(&target).(BeforeDeleteHook); ok {
				if err := h.BeforeDelete(txCtx); err != nil {
					return err
				}
			}
			if err := mq.fireObserverDeleting(txCtx, &target); err != nil {
				return err
			}
		}
		if mq.meta != nil && mq.meta.SoftDeleteField != nil {
			sdCol := mq.meta.SoftDeleteField.Column
			if _, uerr := tx.Update(mq.table, id, map[string]any{
				sdCol: time.Now().UTC().Format(time.RFC3339Nano),
			}); uerr != nil {
				return uerr
			}
		} else {
			if derr := tx.Delete(mq.table, id); derr != nil {
				return derr
			}
		}
		if db != nil {
			db.clearPartialModel(mq.table, id)
		}
		if !mq.withoutEvents {
			if h, ok := any(&target).(AfterDeleteHook); ok {
				if err := h.AfterDelete(txCtx); err != nil {
					return err
				}
			}
			if err := mq.fireObserverDeleted(txCtx, &target); err != nil {
				return err
			}
			mq.scheduleAfterCommit(tx, "deleted", &target, nil)
		}
		return nil
	})
}

// ForceDelete permanently removes the record from the database even on soft-deletable models.
func (mq *ModelQuery[T]) ForceDelete(ctx context.Context, id string) error {
	if mq.isTimeTravel() {
		return ErrTimeTravelReadOnly
	}
	db := mq.effectiveDB()
	return mq.runWrite(ctx, func(tx *Tx) error {
		txCtx := tx.Context()
		tenantID, rlsCol, enforced, err := mq.resolveRLSTenant(txCtx)
		if err != nil {
			return err
		}
		var target T
		if r, gerr := tx.Get(mq.table, id); gerr == nil {
			if mq.hasAuthFilter && !mq.recordMatchesBase(tx, r) {
				return ErrUnauthorized
			}
			if rlsCol != "" {
				existingTenant := strings.TrimSpace(r.String(rlsCol))
				if (enforced || tenantID != "") && existingTenant != tenantID {
					return fmt.Errorf("%w: cannot force-delete record %q belonging to tenant %q from tenant context %q", ErrCrossTenantAccess, id, existingTenant, tenantID)
				}
				if verr := verifyRecordTenantCryptography(r, existingTenant, mq.meta, db); verr != nil {
					return verr
				}
			}
			target = recordToStructValueWithDB(r, mq.meta, db).Interface().(T)
		}
		if !mq.withoutEvents {
			if h, ok := any(&target).(BeforeDeleteHook); ok {
				if err := h.BeforeDelete(txCtx); err != nil {
					return err
				}
			}
			if err := mq.fireObserverDeleting(txCtx, &target); err != nil {
				return err
			}
			if err := mq.fireObserverForceDeleting(txCtx, &target); err != nil {
				return err
			}
		}
		if derr := tx.Delete(mq.table, id); derr != nil {
			return derr
		}
		if db != nil {
			db.clearPartialModel(mq.table, id)
		}
		if !mq.withoutEvents {
			if h, ok := any(&target).(AfterDeleteHook); ok {
				if err := h.AfterDelete(txCtx); err != nil {
					return err
				}
			}
			if err := mq.fireObserverDeleted(txCtx, &target); err != nil {
				return err
			}
			if err := mq.fireObserverForceDeleted(txCtx, &target); err != nil {
				return err
			}
			mq.scheduleAfterCommit(tx, "deleted", &target, nil)
			mq.scheduleAfterCommit(tx, "force_deleted", &target, nil)
		}
		return nil
	})
}

// Restore clears the soft-delete timestamp (deleted_at) on a soft-deleted record.
func (mq *ModelQuery[T]) Restore(ctx context.Context, id string) error {
	if mq.isTimeTravel() {
		return ErrTimeTravelReadOnly
	}
	if mq.meta == nil || mq.meta.SoftDeleteField == nil {
		return nil
	}
	db := mq.effectiveDB()
	return mq.runWrite(ctx, func(tx *Tx) error {
		txCtx := tx.Context()
		tenantID, rlsCol, enforced, err := mq.resolveRLSTenant(txCtx)
		if err != nil {
			return err
		}
		var target T
		if r, gerr := tx.Get(mq.table, id); gerr == nil {
			if mq.hasAuthFilter && !mq.recordMatchesBase(tx, r) {
				return ErrUnauthorized
			}
			if rlsCol != "" {
				existingTenant := strings.TrimSpace(r.String(rlsCol))
				if (enforced || tenantID != "") && existingTenant != tenantID {
					return fmt.Errorf("%w: cannot restore record %q belonging to tenant %q from tenant context %q", ErrCrossTenantAccess, id, existingTenant, tenantID)
				}
				if verr := verifyRecordTenantCryptography(r, existingTenant, mq.meta, db); verr != nil {
					return verr
				}
			}
			target = recordToStructValueWithDB(r, mq.meta, db).Interface().(T)
		}
		if !mq.withoutEvents {
			if err := mq.fireObserverRestoring(txCtx, &target); err != nil {
				return err
			}
		}
		sdCol := mq.meta.SoftDeleteField.Column
		var clearVal any = ""
		if mq.meta.SoftDeleteField.FieldType.Kind() == reflect.Pointer {
			clearVal = nil
		}
		restoredRec, uerr := tx.Update(mq.table, id, map[string]any{sdCol: clearVal})
		if uerr != nil {
			return uerr
		}
		if !mq.withoutEvents {
			target = recordToStructValueWithDB(restoredRec, mq.meta, db).Interface().(T)
			if err := mq.fireObserverRestored(txCtx, &target); err != nil {
				return err
			}
			mq.scheduleAfterCommit(tx, "restored", &target, nil)
		}
		return nil
	})
}

// Find retrieves a single model by primary key id (and eager-loads any configured With relations).
func (mq *ModelQuery[T]) Find(ctx context.Context, id string) (T, error) {
	var zero T
	mq = mq.withRegisteredGlobalScopes()
	db := mq.effectiveDB()
	var rec Record
	err := mq.runRead(ctx, func(tx *Tx) error {
		tenantID, rlsCol, enforced, rerr := mq.resolveRLSTenant(tx.Context())
		if rerr != nil {
			return rerr
		}
		r, gerr := tx.Get(mq.table, id)
		if gerr != nil {
			return gerr
		}
		if rlsCol != "" {
			rowTenant := strings.TrimSpace(r.String(rlsCol))
			if (enforced || tenantID != "") && rowTenant != tenantID {
				return ErrNotFound
			}
			if verr := verifyRecordTenantCryptography(r, rowTenant, mq.meta, db); verr != nil {
				return verr
			}
		}
		if mq.meta != nil && mq.meta.SoftDeleteField != nil && !mq.withTrashed {
			if strings.TrimSpace(r.String(mq.meta.SoftDeleteField.Column)) != "" {
				return ErrNotFound
			}
		}
		if !mq.recordMatchesBase(tx, r) {
			return ErrNotFound
		}
		rec = r
		return nil
	})
	if err != nil {
		return zero, err
	}
	items := []T{mq.hydrateSingleRecord(rec, db)}
	if err := mq.hydrateRelationsCountsAndObservers(ctx, items, []Record{rec}); err != nil {
		return zero, err
	}
	return items[0], nil
}

// First returns the first model matching the query filters, or ErrNotFound.
// First clones the query so calling First never mutates the receiver's limit.
func (mq *ModelQuery[T]) First(ctx context.Context) (T, error) {
	var zero T
	cloned := mq.Clone()
	cloned.limit = 1
	items, err := cloned.Get(ctx)
	if err != nil {
		return zero, err
	}
	if len(items) == 0 {
		return zero, ErrNotFound
	}
	return items[0], nil
}

// Get executes the query, hydrates all matching models of type T, and runs any configured With(...) eager loads.
func (mq *ModelQuery[T]) Get(ctx context.Context) ([]T, error) {
	var recs []Record
	err := mq.runRead(ctx, func(tx *Tx) error {
		var merr error
		recs, merr = mq.matchingRecords(tx)
		return merr
	})
	if err != nil {
		return nil, err
	}
	db := mq.effectiveDB()
	items := make([]T, len(recs))
	mq.hydrateRecordsIntoSlice(items, recs, db)
	if len(items) > 0 {
		if err := mq.hydrateRelationsCountsAndObservers(ctx, items, recs); err != nil {
			return nil, err
		}
	}
	return items, nil
}

// Count returns the number of models matching the query.
func (mq *ModelQuery[T]) Count(ctx context.Context) (int, error) {
	var count int
	err := mq.runRead(ctx, func(tx *Tx) error {
		recs, merr := mq.matchingRecords(tx)
		if merr != nil {
			return merr
		}
		count = len(recs)
		return nil
	})
	return count, err
}

// Paginate returns a 1-based page of typed models T along with total count and page metadata.
// Paginate clones the query so calling Paginate never mutates the receiver's limit or offset.
func (mq *ModelQuery[T]) Paginate(ctx context.Context, page, perPage int) (ModelPageResult[T], error) {
	if page < 1 {
		page = 1
	}
	if perPage <= 0 {
		perPage = 20
	}
	cloned := mq.Clone()
	cloned.limit, cloned.offset = 0, 0
	var allRecs []Record
	err := cloned.runRead(ctx, func(tx *Tx) error {
		var merr error
		allRecs, merr = cloned.matchingRecords(tx)
		return merr
	})
	if err != nil {
		return ModelPageResult[T]{}, err
	}

	total := len(allRecs)
	totalPages := 1
	if total > 0 {
		totalPages = (total + perPage - 1) / perPage
	}
	start := (page - 1) * perPage
	var pageRecs []Record
	if start < total {
		end := start + perPage
		if end > total {
			end = total
		}
		pageRecs = allRecs[start:end]
	}

	db := mq.effectiveDB()
	items := make([]T, len(pageRecs))
	mq.hydrateRecordsIntoSlice(items, pageRecs, db)
	if len(items) > 0 {
		if err := mq.hydrateRelationsCountsAndObservers(ctx, items, pageRecs); err != nil {
			return ModelPageResult[T]{}, err
		}
	}
	return ModelPageResult[T]{
		Items:      items,
		Total:      total,
		Page:       page,
		PerPage:    perPage,
		TotalPages: totalPages,
		HasNext:    page < totalPages,
		HasPrev:    page > 1,
	}, nil
}

func (mq *ModelQuery[T]) eagerLoadAll(ctx context.Context, items []T, parentRecs []Record) error {
	if mq.meta == nil || len(items) == 0 {
		return nil
	}
	return mq.runRead(ctx, func(tx *Tx) error {
		itemVals := make([]reflect.Value, len(items))
		for i := range items {
			itemVals[i] = reflect.ValueOf(&items[i]).Elem()
		}
		for _, relPath := range mq.preloads {
			if err := eagerLoadPathReflect(tx, mq.effectiveDB(), mq.meta, mq.table, itemVals, parentRecs, relPath, mq.preloadConstraints); err != nil {
				return err
			}
		}
		return nil
	})
}

func looksPossiblyNumericString(s string) bool {
	if len(s) == 0 {
		return false
	}
	c := s[0]
	return (c >= '0' && c <= '9') || c == '-' || c == '+' || c == '.' || c == ' '
}

const maxExactFloat53Int = 1 << 53

func tryExactSignedInt64(v any) (int64, bool) {
	switch tv := v.(type) {
	case int:
		return int64(tv), true
	case int64:
		return tv, true
	case int32:
		return int64(tv), true
	case int16:
		return int64(tv), true
	case int8:
		return int64(tv), true
	case uint:
		if uint64(tv) <= math.MaxInt64 {
			return int64(tv), true
		}
	case uint64:
		if tv <= math.MaxInt64 {
			return int64(tv), true
		}
	case uint32:
		return int64(tv), true
	case uint16:
		return int64(tv), true
	case uint8:
		return int64(tv), true
	}
	return 0, false
}

func tryExactNumericFloat(v any) (float64, bool) {
	switch tv := v.(type) {
	case int:
		if tv >= -maxExactFloat53Int && tv <= maxExactFloat53Int {
			return float64(tv), true
		}
	case int64:
		if tv >= -maxExactFloat53Int && tv <= maxExactFloat53Int {
			return float64(tv), true
		}
	case float64:
		return tv, true
	case float32:
		return float64(tv), true
	case int32:
		return float64(tv), true
	case int16:
		return float64(tv), true
	case int8:
		return float64(tv), true
	case uint:
		if uint64(tv) <= maxExactFloat53Int {
			return float64(tv), true
		}
	case uint64:
		if tv <= maxExactFloat53Int {
			return float64(tv), true
		}
	case uint32:
		return float64(tv), true
	case uint16:
		return float64(tv), true
	case uint8:
		return float64(tv), true
	}
	return 0, false
}

func evaluateComparison(rawActual any, op string, rawExpected any) bool {
	switch op {
	case "IS NULL":
		return isExplicitNullValue(rawActual)
	case "IS NOT NULL":
		return !isExplicitNullValue(rawActual)
	}

	// Fast path for non-numeric string comparisons (IDs, codes, statuses, tenants)
	if sa, okA := rawActual.(string); okA {
		if se, okE := rawExpected.(string); okE && (!looksPossiblyNumericString(sa) || !looksPossiblyNumericString(se)) {
			switch op {
			case "=", "==":
				return sa == se
			case "!=", "<>":
				return sa != se
			case "<":
				return sa < se
			case "<=":
				return sa <= se
			case ">":
				return sa > se
			case ">=":
				return sa >= se
			}
		}
	}

	// Fast path for exact 64-bit integer comparisons (preserving full precision above 2^53)
	if ai, okA := tryExactSignedInt64(rawActual); okA {
		if ei, okE := tryExactSignedInt64(rawExpected); okE {
			switch op {
			case "=", "==":
				return ai == ei
			case "!=", "<>":
				return ai != ei
			case "<":
				return ai < ei
			case "<=":
				return ai <= ei
			case ">":
				return ai > ei
			case ">=":
				return ai >= ei
			}
		}
	}

	// Fast path for native numeric comparisons without fmt.Sprint / ParseFloat
	if af, okA := tryExactNumericFloat(rawActual); okA {
		if ef, okE := tryExactNumericFloat(rawExpected); okE {
			switch op {
			case "=", "==":
				return af == ef
			case "!=", "<>":
				return af != ef
			case "<":
				return af < ef
			case "<=":
				return af <= ef
			case ">":
				return af > ef
			case ">=":
				return af >= ef
			}
		}
	}

	actualStr := ""
	if !isExplicitNullValue(rawActual) {
		if s, ok := rawActual.(string); ok {
			actualStr = s
		} else {
			actualStr = fmt.Sprint(rawActual)
		}
	}
	switch op {
	case "IS NULL":
		return isExplicitNullValue(rawActual)
	case "IS NOT NULL":
		return !isExplicitNullValue(rawActual)
	case "IN", "NOT IN":
		matched := false
		rv := reflect.ValueOf(rawExpected)
		if rv.IsValid() && rv.Kind() == reflect.Slice {
			for i := 0; i < rv.Len(); i++ {
				if fmt.Sprint(rv.Index(i).Interface()) == actualStr {
					matched = true
					break
				}
			}
		} else {
			for _, part := range strings.Split(fmt.Sprint(rawExpected), ",") {
				if strings.TrimSpace(part) == actualStr {
					matched = true
					break
				}
			}
		}
		if op == "NOT IN" {
			return !matched
		}
		return matched
	case "LIKE", "ILIKE":
		pattern := strings.ToLower(fmt.Sprint(rawExpected))
		target := strings.ToLower(actualStr)
		if strings.HasPrefix(pattern, "%") && strings.HasSuffix(pattern, "%") && len(pattern) >= 2 {
			return strings.Contains(target, pattern[1:len(pattern)-1])
		}
		if strings.HasPrefix(pattern, "%") {
			return strings.HasSuffix(target, pattern[1:])
		}
		if strings.HasSuffix(pattern, "%") {
			return strings.HasPrefix(target, pattern[:len(pattern)-1])
		}
		return target == pattern
	case "CONTAINS":
		return strings.Contains(strings.ToLower(actualStr), strings.ToLower(fmt.Sprint(rawExpected)))
	}

	// Try numeric comparison if both parse as float64
	expStr := fmt.Sprint(rawExpected)
	if af, err1 := strconv.ParseFloat(actualStr, 64); err1 == nil {
		if ef, err2 := strconv.ParseFloat(expStr, 64); err2 == nil {
			switch op {
			case "=", "==":
				return af == ef
			case "!=", "<>":
				return af != ef
			case "<":
				return af < ef
			case "<=":
				return af <= ef
			case ">":
				return af > ef
			case ">=":
				return af >= ef
			}
		}
	}

	switch op {
	case "=", "==":
		return actualStr == expStr
	case "!=", "<>":
		return actualStr != expStr
	case "<":
		return actualStr < expStr
	case "<=":
		return actualStr <= expStr
	case ">":
		return actualStr > expStr
	case ">=":
		return actualStr >= expStr
	default:
		return false
	}
}

// ============================================================================
// Pillar 3: Laravel-Style Schema Blueprint DSL, Model Factories & Seeders
// ============================================================================

// ColumnBuilder provides a fluent chainable modifier API for a column on a Blueprint.
type ColumnBuilder struct {
	col *ColumnDef
}

// Required marks the column as NOT NULL / required.
func (cb *ColumnBuilder) Required() *ColumnBuilder {
	cb.col.Required = true
	return cb
}

// NotNull is an alias for Required().
func (cb *ColumnBuilder) NotNull() *ColumnBuilder {
	cb.col.Required = true
	return cb
}

// Nullable marks the column as optional (not required).
func (cb *ColumnBuilder) Nullable() *ColumnBuilder {
	cb.col.Required = false
	return cb
}

// Unique adds a unique constraint and secondary index to the column.
func (cb *ColumnBuilder) Unique() *ColumnBuilder {
	cb.col.Unique = true
	cb.col.Index = true
	return cb
}

// Index adds an O(1) secondary hash index to the column.
func (cb *ColumnBuilder) Index() *ColumnBuilder {
	cb.col.Index = true
	return cb
}

// Default sets the default value populated when the column is omitted or empty.
func (cb *ColumnBuilder) Default(val any) *ColumnBuilder {
	cb.col.Default = val
	return cb
}

// Blueprint defines a table's columns and indexes using a fluent Laravel-style DSL.
type Blueprint struct {
	name    string
	columns []*ColumnDef
}

func (b *Blueprint) addCol(name string) *ColumnBuilder {
	c := &ColumnDef{Name: strings.TrimSpace(name)}
	b.columns = append(b.columns, c)
	return &ColumnBuilder{col: c}
}

// ID declares the primary key column ("id").
func (b *Blueprint) ID(name ...string) *ColumnBuilder {
	colName := "id"
	if len(name) > 0 && strings.TrimSpace(name[0]) != "" {
		colName = strings.TrimSpace(name[0])
	}
	return b.addCol(colName).Required().Unique()
}

// String declares a string/varchar column.
func (b *Blueprint) String(name string) *ColumnBuilder { return b.addCol(name) }

// Text declares a text column.
func (b *Blueprint) Text(name string) *ColumnBuilder { return b.addCol(name) }

// Integer declares an integer column.
func (b *Blueprint) Integer(name string) *ColumnBuilder { return b.addCol(name) }

// Float declares a floating-point column.
func (b *Blueprint) Float(name string) *ColumnBuilder { return b.addCol(name) }

// Boolean declares a boolean column.
func (b *Blueprint) Boolean(name string) *ColumnBuilder { return b.addCol(name) }

// Timestamp declares a timestamp column.
func (b *Blueprint) Timestamp(name string) *ColumnBuilder { return b.addCol(name) }

// ForeignID declares an indexed foreign key column (e.g., "user_id").
func (b *Blueprint) ForeignID(name string) *ColumnBuilder { return b.addCol(name).Index() }

// Timestamps adds "created_at" and "updated_at" columns.
func (b *Blueprint) Timestamps() {
	b.addCol("created_at")
	b.addCol("updated_at")
}

// SoftDeletes adds an indexed "deleted_at" column for soft deletion.
func (b *Blueprint) SoftDeletes() {
	b.addCol("deleted_at").Index()
}

func (b *Blueprint) toTableSchema() TableSchema {
	cols := make([]ColumnDef, 0, len(b.columns))
	for _, c := range b.columns {
		if c.Name == "id" {
			continue
		}
		cols = append(cols, *c)
	}
	return TableSchema{
		Name:    b.name,
		Columns: cols,
	}
}

// SchemaBuilder provides a fluent schema manipulation facade over DB.
type SchemaBuilder struct {
	db *DB
}

// Schema returns a SchemaBuilder for db.
func (db *DB) Schema() *SchemaBuilder {
	return &SchemaBuilder{db: db}
}

// Create creates a new table using the Blueprint callback.
func (sb *SchemaBuilder) Create(ctx context.Context, table string, fn func(t *Blueprint)) error {
	bp := &Blueprint{name: strings.TrimSpace(table)}
	if fn != nil {
		fn(bp)
	}
	schema := bp.toTableSchema()
	return sb.db.WithTx(ctx, func(tx *Tx) error {
		return tx.CreateTableIfNotExists(schema)
	})
}

// Table modifies an existing table by adding any columns defined on the Blueprint.
func (sb *SchemaBuilder) Table(ctx context.Context, table string, fn func(t *Blueprint)) error {
	bp := &Blueprint{name: strings.TrimSpace(table)}
	if fn != nil {
		fn(bp)
	}
	return sb.db.WithTx(ctx, func(tx *Tx) error {
		for _, col := range bp.columns {
			if col.Name == "id" {
				continue
			}
			if err := tx.AlterTableAddColumn(bp.name, *col); err != nil {
				return err
			}
		}
		return nil
	})
}

// DropIfExists removes table if it exists.
func (sb *SchemaBuilder) DropIfExists(ctx context.Context, table string) error {
	return sb.db.WithTx(ctx, func(tx *Tx) error {
		if !tx.HasTable(table) {
			return nil
		}
		return tx.DropTable(table)
	})
}

// HasTable reports whether table exists in the database.
func (sb *SchemaBuilder) HasTable(ctx context.Context, table string) bool {
	has := false
	_ = sb.db.WithReadTx(ctx, func(tx *Tx) error {
		has = tx.HasTable(table)
		return nil
	})
	return has
}

// Factory builds and persists deterministic test/seed models of type T.
type Factory[T any] struct {
	db         *DB
	definition func(seq int) T
	states     []func(item *T)
	count      int
	seq        int
}

// NewFactory creates a model Factory[T] bound to db.
func NewFactory[T any](db *DB, definition func(seq int) T) *Factory[T] {
	return &Factory[T]{
		db:         db,
		definition: definition,
		count:      1,
	}
}

// Count returns a cloned Factory[T] configured to produce n models.
func (f *Factory[T]) Count(n int) *Factory[T] {
	if n < 1 {
		n = 1
	}
	return &Factory[T]{
		db:         f.db,
		definition: f.definition,
		states:     append([]func(item *T){}, f.states...),
		count:      n,
		seq:        f.seq,
	}
}

// State returns a cloned Factory[T] with an additional state override callback.
func (f *Factory[T]) State(override func(item *T)) *Factory[T] {
	next := f.Count(f.count)
	if override != nil {
		next.states = append(next.states, override)
	}
	return next
}

// Make constructs Count(n) model instances in memory without persisting them.
func (f *Factory[T]) Make() []T {
	out := make([]T, f.count)
	for i := 0; i < f.count; i++ {
		f.seq++
		item := f.definition(f.seq)
		for _, st := range f.states {
			st(&item)
		}
		out[i] = item
	}
	return out
}

// Create constructs and persists Count(n) model instances in the database (auto-migrating the table if needed).
func (f *Factory[T]) Create(ctx context.Context) ([]T, error) {
	if err := AutoMigrate[T](ctx, f.db); err != nil {
		return nil, err
	}
	items := f.Make()
	mq := Model[T](f.db)
	for i := range items {
		if err := mq.Create(ctx, &items[i]); err != nil {
			return nil, err
		}
	}
	return items, nil
}

const seedersTable = "_database_seeders"

// SeederEntry represents a named database seeder function.
type SeederEntry struct {
	Name string
	Run  func(ctx context.Context, db *DB) error
}

// SeederRunner executes ordered database seeders idempotently.
type SeederRunner struct {
	db      *DB
	seeders []SeederEntry
}

// NewSeederRunner creates a SeederRunner for db.
func NewSeederRunner(db *DB) *SeederRunner {
	return &SeederRunner{db: db}
}

// Register adds a named seeder function to the runner.
func (sr *SeederRunner) Register(name string, fn func(ctx context.Context, db *DB) error) *SeederRunner {
	sr.seeders = append(sr.seeders, SeederEntry{
		Name: strings.TrimSpace(name),
		Run:  fn,
	})
	return sr
}

// Run executes all registered seeders that have not yet been recorded in _database_seeders.
func (sr *SeederRunner) Run(ctx context.Context) (int, error) {
	if err := sr.db.WithTx(ctx, func(tx *Tx) error {
		return tx.CreateTableIfNotExists(TableSchema{
			Name: seedersTable,
			Columns: []ColumnDef{
				{Name: "name", Required: true, Unique: true},
				{Name: "seeded_at", Required: true},
			},
		})
	}); err != nil {
		return 0, err
	}

	ran := 0
	for _, s := range sr.seeders {
		if s.Name == "" || s.Run == nil {
			continue
		}
		already := false
		_ = sr.db.WithReadTx(ctx, func(tx *Tx) error {
			_, err := tx.Get(seedersTable, s.Name)
			already = (err == nil)
			return nil
		})
		if already {
			continue
		}
		if err := s.Run(ctx, sr.db); err != nil {
			return ran, fmt.Errorf("seeder %q failed: %w", s.Name, err)
		}
		if err := sr.db.WithTx(ctx, func(tx *Tx) error {
			_, err := tx.Upsert(seedersTable, Record{
				"id":        s.Name,
				"name":      s.Name,
				"seeded_at": time.Now().UTC().Format(time.RFC3339Nano),
			})
			return err
		}); err != nil {
			return ran, err
		}
		ran++
	}
	return ran, nil
}
