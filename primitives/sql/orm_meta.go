package rawsql

import (
	"container/list"
	"database/sql/driver"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
)

// OrderDirection specifies deterministic sort direction (`ASC` or `DESC`).
type OrderDirection string

const (
	Asc  OrderDirection = "ASC"
	Desc OrderDirection = "DESC"
)

// OrderSpec pairs a validated column identifier with an OrderDirection.
type OrderSpec struct {
	Column    string
	Direction OrderDirection
}

// ValidateColumnIdent validates a column identifier (`col` or `table.col` or `schema.table.col`).
func ValidateColumnIdent(ident string) error {
	trimmed := strings.TrimSpace(ident)
	if trimmed == "" {
		return fmt.Errorf("%w: empty column identifier", ErrInvalidIdentifier)
	}
	identPart, _, err := splitIdentAlias(trimmed)
	if err != nil {
		return err
	}
	parts := strings.Split(identPart, ".")
	if len(parts) > 3 {
		return fmt.Errorf("%w: too many dot segments in %q", ErrInvalidIdentifier, ident)
	}
	for idx, p := range parts {
		if p == "*" && idx == len(parts)-1 {
			continue
		}
		if err := ValidateSimpleIdent(p); err != nil {
			return err
		}
	}
	return nil
}

// ValidateTableIdent validates a table identifier (`table` or `schema.table` or `table AS alias`).
func ValidateTableIdent(ident string) error {
	trimmed := strings.TrimSpace(ident)
	if trimmed == "" {
		return fmt.Errorf("%w: empty table identifier", ErrInvalidIdentifier)
	}
	tblPart, _, err := splitIdentAlias(trimmed)
	if err != nil {
		return err
	}
	parts := strings.Split(tblPart, ".")
	if len(parts) > 2 {
		return fmt.Errorf("%w: too many dot segments in table %q", ErrInvalidIdentifier, ident)
	}
	for _, p := range parts {
		if err := ValidateSimpleIdent(p); err != nil {
			return err
		}
	}
	return nil
}

// TableNamer may be implemented by a model struct (on value T or pointer *T)
// to specify its canonical SQL table name.
type TableNamer interface {
	TableName() string
}

// RelationKind identifies a supported relational association type.
type RelationKind string

const (
	RelationBelongsTo  RelationKind = "belongs_to"
	RelationHasOne     RelationKind = "has_one"
	RelationHasMany    RelationKind = "has_many"
	RelationManyToMany RelationKind = "many_to_many"
)

// RelationSpec explicitly defines or overrides a relationship on a model struct.
type RelationSpec struct {
	// Name is the Go struct field name holding the related struct or slice (e.g. "Customer", "Items", "Tags").
	Name string

	// Kind is RelationBelongsTo, RelationHasOne, RelationHasMany, or RelationManyToMany.
	Kind RelationKind

	// ForeignKey is:
	//   - on belongs_to: the column on the parent table referencing the related table's OwnerKey (e.g. "customer_id")
	//   - on has_one / has_many: the column on the related table referencing the parent table's LocalKey (e.g. "order_id")
	//   - on many_to_many: the column on the PivotTable referencing the parent table's LocalKey (e.g. "order_id")
	ForeignKey string

	// OwnerKey is the referenced key column on the target table for belongs_to (default "id").
	OwnerKey string

	// LocalKey is the referenced key column on the parent table for has_one / has_many / many_to_many (default "id").
	LocalKey string

	// PivotTable is the join table name for many_to_many (e.g. "order_tags").
	PivotTable string

	// RelatedPivotKey is the column on PivotTable referencing the related table's RelatedKey (e.g. "tag_id").
	RelatedPivotKey string

	// RelatedKey is the primary/target key column on the related table for many_to_many (default "id").
	RelatedKey string

	// DefaultOrder specifies optional deterministic default ordering (e.g. "id ASC").
	DefaultOrder []OrderSpec
}

type columnMeta struct {
	Name          string
	FieldName     string
	IndexPath     []int
	FieldType     reflect.Type
	IsPK          bool
	AutoIncrement bool
	CreatedAt     bool
	UpdatedAt     bool
	SoftDelete    bool
	Tenant        bool
	Version       bool
	ReadOnly      bool
	Fillable      bool
	Guarded       bool
	DefaultOnZero bool
	CountOfRel    string // Populated when field has orm:"count:Items" or db:"items_count,count_of=Items"
}

type relationMeta struct {
	Name            string
	FieldIndexPath  []int
	FieldType       reflect.Type
	TargetType      reflect.Type // Dereferenced element struct type
	IsSlice         bool
	IsPointer       bool
	Kind            RelationKind
	ForeignKey      string
	OwnerKey        string
	LocalKey        string
	PivotTable      string
	RelatedPivotKey string
	RelatedKey      string
	DefaultOrder    []OrderSpec
}

type modelMeta struct {
	modelType       reflect.Type
	tableName       string
	columns         []columnMeta
	colByName       map[string]*columnMeta
	colByField      map[string]*columnMeta
	pkColumns       []columnMeta
	createdAtCol    *columnMeta
	updatedAtCol    *columnMeta
	softDeleteCol   *columnMeta
	tenantCol       *columnMeta
	versionCol      *columnMeta
	hasExplicitFill bool
	relations       map[string]*relationMeta
	countFields     map[string]*columnMeta // relationName -> destination count columnMeta
}

// ModelOption customizes table, column, key, tenant, soft-delete, or relationship
// metadata for a ModelQuery[T] without requiring struct tag changes.
type ModelOption func(*modelMetaOverride)

type modelMetaOverride struct {
	tableName      string
	pkColumns      []string
	columnRenames  map[string]string // GoFieldName or oldCol -> newCol
	softDeleteCol  string
	disableSoftDel bool
	tenantCol      string
	versionCol     string
	fillableCols   []string
	guardedCols    []string
	relations      []RelationSpec
}

// WithTable overrides the SQL table name for a ModelQuery.
func WithTable(tableName string) ModelOption {
	return func(o *modelMetaOverride) {
		o.tableName = strings.TrimSpace(tableName)
	}
}

// WithPrimaryKey overrides the primary key column name(s) for a ModelQuery (for example for legacy schemas).
func WithPrimaryKey(columns ...string) ModelOption {
	return func(o *modelMetaOverride) {
		o.pkColumns = slices.Clone(columns)
	}
}

// WithColumnMap overrides Go struct field-to-column names (keyed by Go field name or default snake_case name).
func WithColumnMap(mapping map[string]string) ModelOption {
	return func(o *modelMetaOverride) {
		if o.columnRenames == nil {
			o.columnRenames = make(map[string]string, len(mapping))
		}
		for k, v := range mapping {
			o.columnRenames[k] = v
		}
	}
}

// WithSoftDeleteColumn overrides the soft-delete timestamp column name (or "" to disable).
func WithSoftDeleteColumn(column string) ModelOption {
	return func(o *modelMetaOverride) {
		col := strings.TrimSpace(column)
		if col == "" {
			o.disableSoftDel = true
		} else {
			o.softDeleteCol = col
		}
	}
}

// WithTenantColumn overrides the tenant discriminator column name on the model.
func WithTenantColumn(column string) ModelOption {
	return func(o *modelMetaOverride) {
		o.tenantCol = strings.TrimSpace(column)
	}
}

// WithVersionColumn overrides the optimistic-concurrency version column name on the model.
func WithVersionColumn(column string) ModelOption {
	return func(o *modelMetaOverride) {
		o.versionCol = strings.TrimSpace(column)
	}
}

// WithFillable specifies the mass-assignable column allowlist for the model.
func WithFillable(columns ...string) ModelOption {
	return func(o *modelMetaOverride) {
		o.fillableCols = slices.Clone(columns)
	}
}

// WithGuarded specifies columns blocked from mass-assignment on the model.
func WithGuarded(columns ...string) ModelOption {
	return func(o *modelMetaOverride) {
		o.guardedCols = slices.Clone(columns)
	}
}

// WithRelation registers or overrides a relationship definition on the model.
func WithRelation(spec RelationSpec) ModelOption {
	return func(o *modelMetaOverride) {
		o.relations = append(o.relations, spec)
	}
}

// Bounded LRU cache for base modelMeta (keyed by reflect.Type, bounded to 512 entries).
const maxModelMetaCacheEntries = 512

type boundedModelMetaCache struct {
	mu    sync.Mutex
	order *list.List
	items map[reflect.Type]*list.Element
}

type modelMetaCacheItem struct {
	key  reflect.Type
	meta *modelMeta
}

var globalModelMetaCache = &boundedModelMetaCache{
	order: list.New(),
	items: make(map[reflect.Type]*list.Element, 64),
}

func resolveModelMeta(t reflect.Type, opts ...ModelOption) (*modelMeta, error) {
	for t != nil && t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t == nil || t.Kind() != reflect.Struct {
		return nil, &Error{
			Kind:      KindMapping,
			Operation: "resolve_model_meta",
			Message:   fmt.Sprintf("ORM model type must be a struct, got %v", t),
		}
	}

	base, err := getOrBuildBaseModelMeta(t)
	if err != nil {
		return nil, err
	}
	if len(opts) == 0 {
		return base, nil
	}

	var ov modelMetaOverride
	for _, opt := range opts {
		if opt != nil {
			opt(&ov)
		}
	}
	return applyModelMetaOverride(base, ov)
}

func getOrBuildBaseModelMeta(t reflect.Type) (*modelMeta, error) {
	globalModelMetaCache.mu.Lock()
	if el, ok := globalModelMetaCache.items[t]; ok {
		globalModelMetaCache.order.MoveToFront(el)
		meta := el.Value.(*modelMetaCacheItem).meta
		globalModelMetaCache.mu.Unlock()
		return meta, nil
	}
	globalModelMetaCache.mu.Unlock()

	built, err := buildBaseModelMeta(t)
	if err != nil {
		return nil, err
	}

	globalModelMetaCache.mu.Lock()
	defer globalModelMetaCache.mu.Unlock()
	if el, ok := globalModelMetaCache.items[t]; ok {
		globalModelMetaCache.order.MoveToFront(el)
		return el.Value.(*modelMetaCacheItem).meta, nil
	}
	if globalModelMetaCache.order.Len() >= maxModelMetaCacheEntries {
		oldest := globalModelMetaCache.order.Back()
		if oldest != nil {
			evicted := oldest.Value.(*modelMetaCacheItem)
			delete(globalModelMetaCache.items, evicted.key)
			globalModelMetaCache.order.Remove(oldest)
		}
	}
	el := globalModelMetaCache.order.PushFront(&modelMetaCacheItem{key: t, meta: built})
	globalModelMetaCache.items[t] = el
	return built, nil
}

func buildBaseModelMeta(t reflect.Type) (*modelMeta, error) {
	tableName := inferModelTableName(t)
	if err := ValidateTableIdent(tableName); err != nil {
		return nil, &Error{
			Kind:      KindConfig,
			Operation: "resolve_model_meta",
			Message:   fmt.Sprintf("invalid table name %q for model %s", tableName, t.Name()),
			Sentinel:  ErrInvalidIdentifier,
			Cause:     err,
		}
	}

	meta := &modelMeta{
		modelType:   t,
		tableName:   tableName,
		colByName:   make(map[string]*columnMeta),
		colByField:  make(map[string]*columnMeta),
		relations:   make(map[string]*relationMeta),
		countFields: make(map[string]*columnMeta),
	}

	if err := inspectModelStructFields(t, nil, meta); err != nil {
		return nil, err
	}

	// Default PK to "id" column if no column explicitly marked `pk`.
	if len(meta.pkColumns) == 0 {
		for i := range meta.columns {
			if meta.columns[i].Name == "id" {
				meta.columns[i].IsPK = true
				if isIntegerKind(meta.columns[i].FieldType) {
					meta.columns[i].AutoIncrement = true
				}
				break
			}
		}
	}

	rebuildModelMetaIndexPointers(meta)
	return meta, nil
}

func rebuildModelMetaIndexPointers(meta *modelMeta) {
	meta.colByName = make(map[string]*columnMeta, len(meta.columns))
	meta.colByField = make(map[string]*columnMeta, len(meta.columns))
	meta.pkColumns = meta.pkColumns[:0]
	meta.createdAtCol = nil
	meta.updatedAtCol = nil
	meta.softDeleteCol = nil
	meta.tenantCol = nil
	meta.versionCol = nil
	meta.hasExplicitFill = false

	for i := range meta.columns {
		c := &meta.columns[i]
		if c.CountOfRel != "" {
			meta.countFields[c.CountOfRel] = c
			meta.colByName[c.Name] = c
			meta.colByField[c.FieldName] = c
			continue
		}
		meta.colByName[c.Name] = c
		meta.colByField[c.FieldName] = c
		if c.IsPK {
			meta.pkColumns = append(meta.pkColumns, *c)
		}
		if c.CreatedAt && meta.createdAtCol == nil {
			meta.createdAtCol = c
		}
		if c.UpdatedAt && meta.updatedAtCol == nil {
			meta.updatedAtCol = c
		}
		if c.SoftDelete && meta.softDeleteCol == nil {
			meta.softDeleteCol = c
		}
		if c.Tenant && meta.tenantCol == nil {
			meta.tenantCol = c
		}
		if c.Version && meta.versionCol == nil {
			meta.versionCol = c
		}
		if c.Fillable {
			meta.hasExplicitFill = true
		}
	}
}

func inspectModelStructFields(t reflect.Type, prefix []int, meta *modelMeta) error {
	for i := 0; i < t.NumField(); i++ {
		sf := t.Field(i)
		if sf.PkgPath != "" && !sf.Anonymous {
			continue
		}
		if sf.Type == projectionStateType {
			continue
		}
		idxPath := append(slices.Clone(prefix), i)

		dbTag := strings.TrimSpace(sf.Tag.Get("db"))
		ormTag := strings.TrimSpace(sf.Tag.Get("orm"))
		rawgoTag := strings.TrimSpace(sf.Tag.Get("rawgo"))
		if rawgoTag != "" {
			if ormTag == "" {
				ormTag = rawgoTag
			} else if rawgoTag != "-" {
				ormTag = ormTag + ";" + rawgoTag
			}
		}

		// Check if field declares a relationship via `orm:"relation:..."` or `db:"-,belongs_to,..."`
		relMeta, isRel, err := parseFieldRelationMeta(sf, idxPath, dbTag, ormTag, meta.modelType)
		if err != nil {
			return err
		}
		if isRel {
			meta.relations[sf.Name] = relMeta
			continue
		}

		// Handle anonymous embedded structs that are not atomic SQL values
		ft := sf.Type
		for ft.Kind() == reflect.Pointer {
			ft = ft.Elem()
		}
		if sf.Anonymous && ft.Kind() == reflect.Struct && !isAtomicSQLStruct(sf.Type) && dbTag == "" && ormTag == "" {
			if err := inspectModelStructFields(ft, idxPath, meta); err != nil {
				return err
			}
			continue
		}

		if dbTag == "-" || ormTag == "-" {
			continue
		}

		// Skip unannotated slice/struct fields that are not scalar/JSON/Scanner/Valuer columns
		if dbTag == "" && ormTag == "" {
			if sf.Type.Kind() == reflect.Slice && sf.Type.Elem().Kind() != reflect.Uint8 {
				continue
			}
			if ft.Kind() == reflect.Struct && !isAtomicSQLStruct(sf.Type) {
				continue
			}
		}

		col, err := parseScalarColumnMeta(sf, idxPath, dbTag, ormTag)
		if err != nil {
			return err
		}
		meta.columns = append(meta.columns, col)
	}
	return nil
}

func parseFieldRelationMeta(sf reflect.StructField, idxPath []int, dbTag, ormTag string, parentType reflect.Type) (*relationMeta, bool, error) {
	kv := make(map[string]string)

	if ormTag != "" && ormTag != "-" {
		parts := strings.FieldsFunc(ormTag, func(r rune) bool { return r == ';' || r == ',' })
		for _, rawPart := range parts {
			p := strings.TrimSpace(rawPart)
			if p == "" {
				continue
			}
			if k, v, ok := strings.Cut(p, ":"); ok {
				kv[strings.ToLower(strings.TrimSpace(k))] = strings.TrimSpace(v)
			} else if k, v, ok := strings.Cut(p, "="); ok {
				kv[strings.ToLower(strings.TrimSpace(k))] = strings.TrimSpace(v)
			} else {
				low := strings.ToLower(p)
				switch low {
				case "belongs_to", "belongsto", "has_one", "hasone", "has_many", "hasmany", "many_to_many", "manytomany", "belongs_to_many":
					kv["relation"] = normalizeRelationKindString(low)
				}
			}
		}
	}

	if strings.HasPrefix(dbTag, "-,") {
		opts := strings.Split(dbTag[2:], ",")
		for _, rawOpt := range opts {
			p := strings.TrimSpace(rawOpt)
			if p == "" {
				continue
			}
			if k, v, ok := strings.Cut(p, "="); ok {
				kv[strings.ToLower(strings.TrimSpace(k))] = strings.TrimSpace(v)
			} else if k, v, ok := strings.Cut(p, ":"); ok {
				kv[strings.ToLower(strings.TrimSpace(k))] = strings.TrimSpace(v)
			} else {
				low := strings.ToLower(p)
				switch low {
				case "belongs_to", "belongsto", "has_one", "hasone", "has_many", "hasmany", "many_to_many", "manytomany", "belongs_to_many":
					kv["relation"] = normalizeRelationKindString(low)
				}
			}
		}
	}

	relKindStr := normalizeRelationKindString(kv["relation"])
	if relKindStr == "" {
		return nil, false, nil
	}

	ft := sf.Type
	isSlice := false
	isPointer := false
	targetType := ft
	if targetType.Kind() == reflect.Slice {
		isSlice = true
		targetType = targetType.Elem()
	}
	if targetType.Kind() == reflect.Pointer {
		isPointer = true
		targetType = targetType.Elem()
	}
	if targetType.Kind() != reflect.Struct {
		return nil, false, &Error{
			Kind:      KindMapping,
			Operation: "parse_relation_meta",
			Message:   fmt.Sprintf("relation field %s.%s must be a struct, *struct, or []struct (got %s)", parentType.Name(), sf.Name, sf.Type),
		}
	}

	kind := RelationKind(relKindStr)
	fk := firstNonEmpty(kv["foreign_key"], kv["fk"], kv["foreign_pivot_key"])
	ownerKey := firstNonEmpty(kv["owner_key"], kv["references"], kv["ref"], "id")
	localKey := firstNonEmpty(kv["local_key"], kv["parent_key"], kv["ref"], "id")
	pivotTable := firstNonEmpty(kv["pivot_table"], kv["pivot"], kv["join_table"])
	relatedPivotKey := firstNonEmpty(kv["related_pivot_key"], kv["rfk"], kv["association_foreign_key"])
	relatedKey := firstNonEmpty(kv["related_key"], kv["rref"], "id")

	parentSnake := toSnakeCase(parentType.Name())
	targetSnake := toSnakeCase(targetType.Name())

	switch kind {
	case RelationBelongsTo:
		if fk == "" {
			fk = toSnakeCase(sf.Name) + "_id"
		}
	case RelationHasOne, RelationHasMany:
		if fk == "" {
			fk = parentSnake + "_id"
		}
	case RelationManyToMany:
		if fk == "" {
			fk = parentSnake + "_id"
		}
		if relatedPivotKey == "" {
			relatedPivotKey = targetSnake + "_id"
		}
		if pivotTable == "" {
			names := []string{pluralizeSnake(parentSnake), pluralizeSnake(targetSnake)}
			slices.Sort(names)
			pivotTable = names[0] + "_" + names[1]
		}
	default:
		return nil, false, &Error{
			Kind:      KindMapping,
			Operation: "parse_relation_meta",
			Message:   fmt.Sprintf("unsupported relation kind %q on %s.%s", relKindStr, parentType.Name(), sf.Name),
		}
	}

	var defaultOrders []OrderSpec
	if orderRaw := firstNonEmpty(kv["order_by"], kv["order"]); orderRaw != "" {
		clauses := strings.Split(orderRaw, ",")
		for _, cl := range clauses {
			fields := strings.Fields(strings.TrimSpace(cl))
			if len(fields) == 0 {
				continue
			}
			dir := Asc
			if len(fields) > 1 && strings.EqualFold(fields[1], "DESC") {
				dir = Desc
			}
			defaultOrders = append(defaultOrders, OrderSpec{Column: fields[0], Direction: dir})
		}
	}

	return &relationMeta{
		Name:            sf.Name,
		FieldIndexPath:  idxPath,
		FieldType:       sf.Type,
		TargetType:      targetType,
		IsSlice:         isSlice,
		IsPointer:       isPointer,
		Kind:            kind,
		ForeignKey:      fk,
		OwnerKey:        ownerKey,
		LocalKey:        localKey,
		PivotTable:      pivotTable,
		RelatedPivotKey: relatedPivotKey,
		RelatedKey:      relatedKey,
		DefaultOrder:    defaultOrders,
	}, true, nil
}

func parseScalarColumnMeta(sf reflect.StructField, idxPath []int, dbTag, ormTag string) (columnMeta, error) {
	col := columnMeta{
		FieldName: sf.Name,
		IndexPath: idxPath,
		FieldType: sf.Type,
	}

	var opts []string
	if dbTag != "" {
		parts := strings.Split(dbTag, ",")
		col.Name = strings.TrimSpace(parts[0])
		opts = append(opts, parts[1:]...)
	}
	if ormTag != "" {
		parts := strings.FieldsFunc(ormTag, func(r rune) bool { return r == ';' || r == ',' })
		for _, p := range parts {
			p = strings.TrimSpace(p)
			if strings.HasPrefix(strings.ToLower(p), "column:") || strings.HasPrefix(strings.ToLower(p), "column=") {
				if col.Name == "" {
					col.Name = strings.TrimSpace(p[7:])
				}
				continue
			}
			opts = append(opts, p)
		}
	}
	if col.Name == "" {
		col.Name = toSnakeCase(sf.Name)
	}
	if err := ValidateSimpleIdent(col.Name); err != nil {
		return col, &Error{
			Kind:      KindConfig,
			Operation: "parse_column_meta",
			Message:   fmt.Sprintf("invalid column name %q on field %s", col.Name, sf.Name),
			Sentinel:  ErrInvalidIdentifier,
			Cause:     err,
		}
	}

	for _, rawOpt := range opts {
		opt := strings.TrimSpace(rawOpt)
		low := strings.ToLower(opt)
		if strings.HasPrefix(low, "count:") || strings.HasPrefix(low, "count=") {
			col.CountOfRel = strings.TrimSpace(opt[6:])
			col.ReadOnly = true
			continue
		}
		if strings.HasPrefix(low, "count_of:") || strings.HasPrefix(low, "count_of=") {
			col.CountOfRel = strings.TrimSpace(opt[9:])
			col.ReadOnly = true
			continue
		}
		switch low {
		case "pk", "primary_key", "primarykey":
			col.IsPK = true
		case "auto", "auto_increment", "autoincrement", "serial":
			col.AutoIncrement = true
		case "created_at", "auto_now_add":
			col.CreatedAt = true
		case "updated_at", "auto_now":
			col.UpdatedAt = true
		case "soft_delete", "softdelete", "deleted_at":
			col.SoftDelete = true
		case "tenant", "tenant_id":
			col.Tenant = true
		case "version", "optimistic_lock":
			col.Version = true
		case "readonly", "read_only", "<-:false":
			col.ReadOnly = true
		case "fillable":
			col.Fillable = true
		case "guarded":
			col.Guarded = true
		case "default", "omit_zero":
			col.DefaultOnZero = true
		}
	}

	switch col.Name {
	case "created_at":
		if isTimeCompatibleType(sf.Type) {
			col.CreatedAt = true
		}
	case "updated_at":
		if isTimeCompatibleType(sf.Type) {
			col.UpdatedAt = true
		}
	case "deleted_at":
		if isNullableTimeType(sf.Type) {
			col.SoftDelete = true
		}
	}
	if col.IsPK && !col.AutoIncrement && col.Name == "id" && isIntegerKind(sf.Type) {
		col.AutoIncrement = true
	}

	return col, nil
}

func applyModelMetaOverride(base *modelMeta, ov modelMetaOverride) (*modelMeta, error) {
	cloned := &modelMeta{
		modelType:       base.modelType,
		tableName:       base.tableName,
		columns:         slices.Clone(base.columns),
		relations:       make(map[string]*relationMeta, len(base.relations)),
		countFields:     make(map[string]*columnMeta, len(base.countFields)),
		hasExplicitFill: base.hasExplicitFill,
	}
	for k, v := range base.relations {
		cp := *v
		cp.FieldIndexPath = slices.Clone(v.FieldIndexPath)
		cp.DefaultOrder = slices.Clone(v.DefaultOrder)
		cloned.relations[k] = &cp
	}

	if ov.tableName != "" {
		if err := ValidateTableIdent(ov.tableName); err != nil {
			return nil, &Error{
				Kind:      KindConfig,
				Operation: "with_table",
				Message:   fmt.Sprintf("invalid override table name %q", ov.tableName),
				Sentinel:  ErrInvalidIdentifier,
				Cause:     err,
			}
		}
		cloned.tableName = ov.tableName
	}

	if len(ov.columnRenames) > 0 {
		for i := range cloned.columns {
			c := &cloned.columns[i]
			if newName, ok := ov.columnRenames[c.FieldName]; ok && newName != "" {
				if err := ValidateSimpleIdent(newName); err != nil {
					return nil, err
				}
				c.Name = newName
			} else if newName, ok := ov.columnRenames[c.Name]; ok && newName != "" {
				if err := ValidateSimpleIdent(newName); err != nil {
					return nil, err
				}
				c.Name = newName
			}
		}
	}

	if len(ov.pkColumns) > 0 {
		pkSet := toStringSet(ov.pkColumns)
		for i := range cloned.columns {
			c := &cloned.columns[i]
			c.IsPK = pkSet[c.Name] || pkSet[c.FieldName]
		}
	}

	if ov.disableSoftDel {
		for i := range cloned.columns {
			cloned.columns[i].SoftDelete = false
		}
	} else if ov.softDeleteCol != "" {
		for i := range cloned.columns {
			c := &cloned.columns[i]
			c.SoftDelete = (c.Name == ov.softDeleteCol || c.FieldName == ov.softDeleteCol)
		}
	}

	if ov.tenantCol != "" {
		for i := range cloned.columns {
			c := &cloned.columns[i]
			c.Tenant = (c.Name == ov.tenantCol || c.FieldName == ov.tenantCol)
		}
	}

	if ov.versionCol != "" {
		for i := range cloned.columns {
			c := &cloned.columns[i]
			c.Version = (c.Name == ov.versionCol || c.FieldName == ov.versionCol)
		}
	}

	if len(ov.fillableCols) > 0 {
		fSet := toStringSet(ov.fillableCols)
		for i := range cloned.columns {
			c := &cloned.columns[i]
			c.Fillable = fSet[c.Name] || fSet[c.FieldName]
		}
	}

	if len(ov.guardedCols) > 0 {
		gSet := toStringSet(ov.guardedCols)
		for i := range cloned.columns {
			c := &cloned.columns[i]
			if gSet[c.Name] || gSet[c.FieldName] {
				c.Guarded = true
			}
		}
	}

	rebuildModelMetaIndexPointers(cloned)

	for _, spec := range ov.relations {
		sf, ok := cloned.modelType.FieldByName(spec.Name)
		if !ok {
			return nil, &Error{
				Kind:      KindMapping,
				Operation: "with_relation",
				Message:   fmt.Sprintf("relation field %q not found on struct %s", spec.Name, cloned.modelType.Name()),
			}
		}
		ft := sf.Type
		isSlice := false
		isPtr := false
		target := ft
		if target.Kind() == reflect.Slice {
			isSlice = true
			target = target.Elem()
		}
		if target.Kind() == reflect.Pointer {
			isPtr = true
			target = target.Elem()
		}
		ownerKey := firstNonEmpty(spec.OwnerKey, "id")
		localKey := firstNonEmpty(spec.LocalKey, "id")
		relatedKey := firstNonEmpty(spec.RelatedKey, "id")
		cloned.relations[spec.Name] = &relationMeta{
			Name:            spec.Name,
			FieldIndexPath:  sf.Index,
			FieldType:       sf.Type,
			TargetType:      target,
			IsSlice:         isSlice,
			IsPointer:       isPtr,
			Kind:            spec.Kind,
			ForeignKey:      spec.ForeignKey,
			OwnerKey:        ownerKey,
			LocalKey:        localKey,
			PivotTable:      spec.PivotTable,
			RelatedPivotKey: spec.RelatedPivotKey,
			RelatedKey:      relatedKey,
			DefaultOrder:    slices.Clone(spec.DefaultOrder),
		}
	}

	return cloned, nil
}

func inferModelTableName(t reflect.Type) string {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	zeroVal := reflect.New(t)
	if namer, ok := zeroVal.Interface().(TableNamer); ok {
		if tbl := strings.TrimSpace(namer.TableName()); tbl != "" {
			return tbl
		}
	}
	if namer, ok := zeroVal.Elem().Interface().(TableNamer); ok {
		if tbl := strings.TrimSpace(namer.TableName()); tbl != "" {
			return tbl
		}
	}
	return pluralizeSnake(toSnakeCase(t.Name()))
}

func toSnakeCase(s string) string {
	if s == "" {
		return ""
	}
	runes := []rune(s)
	var b strings.Builder
	b.Grow(len(runes) + 4)
	for i, r := range runes {
		if unicode.IsUpper(r) {
			if i > 0 {
				prev := runes[i-1]
				nextIsLower := i+1 < len(runes) && unicode.IsLower(runes[i+1])
				if unicode.IsLower(prev) || unicode.IsDigit(prev) || (unicode.IsUpper(prev) && nextIsLower) {
					if prev != '_' {
						b.WriteByte('_')
					}
				}
			}
			b.WriteRune(unicode.ToLower(r))
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func pluralizeSnake(snake string) string {
	if snake == "" {
		return "records"
	}
	if strings.HasSuffix(snake, "s") || strings.HasSuffix(snake, "x") ||
		strings.HasSuffix(snake, "z") || strings.HasSuffix(snake, "ch") || strings.HasSuffix(snake, "sh") {
		if strings.HasSuffix(snake, "status") || strings.HasSuffix(snake, "address") ||
			strings.HasSuffix(snake, "tax") || strings.HasSuffix(snake, "box") ||
			strings.HasSuffix(snake, "match") || strings.HasSuffix(snake, "batch") {
			return snake + "es"
		}
		if strings.HasSuffix(snake, "s") {
			return snake
		}
		return snake + "es"
	}
	if len(snake) >= 2 && strings.HasSuffix(snake, "y") {
		prev := snake[len(snake)-2]
		if prev != 'a' && prev != 'e' && prev != 'i' && prev != 'o' && prev != 'u' {
			return snake[:len(snake)-1] + "ies"
		}
	}
	return snake + "s"
}

func normalizeRelationKindString(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "belongs_to", "belongsto":
		return string(RelationBelongsTo)
	case "has_one", "hasone":
		return string(RelationHasOne)
	case "has_many", "hasmany":
		return string(RelationHasMany)
	case "many_to_many", "manytomany", "belongs_to_many", "belongstomany":
		return string(RelationManyToMany)
	default:
		return ""
	}
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func isIntegerKind(t reflect.Type) bool {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	switch t.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return true
	default:
		return false
	}
}

var driverValuerType = reflect.TypeFor[driver.Valuer]()

func isAtomicSQLStruct(t reflect.Type) bool {
	deref := t
	for deref.Kind() == reflect.Pointer {
		deref = deref.Elem()
	}
	if deref == timeValueType || deref == decimalValueType {
		return true
	}
	if t.Implements(scannerInterfaceType) || reflect.PointerTo(t).Implements(scannerInterfaceType) {
		return true
	}
	if t.Implements(driverValuerType) || reflect.PointerTo(t).Implements(driverValuerType) {
		return true
	}
	return false
}

func isTimeCompatibleType(t reflect.Type) bool {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t == timeValueType {
		return true
	}
	if t.Kind() == reflect.Struct && (strings.HasPrefix(t.Name(), "Null[") || t.Name() == "NullTime") {
		return true
	}
	return false
}

func isNullableTimeType(t reflect.Type) bool {
	if t.Kind() == reflect.Pointer && t.Elem() == timeValueType {
		return true
	}
	if t.Kind() == reflect.Struct && (strings.HasPrefix(t.Name(), "Null[") || t.Name() == "NullTime") {
		return true
	}
	return false
}

func fieldByIndexMustAlloc(v reflect.Value, index []int) reflect.Value {
	fv, err := fieldByIndexAlloc(v, index)
	if err != nil {
		return reflect.Value{}
	}
	return fv
}

func assignGeneratedIntPK(fv reflect.Value, id int64) {
	if !fv.IsValid() || !fv.CanSet() {
		return
	}
	switch fv.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		fv.SetInt(id)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		if id >= 0 {
			fv.SetUint(uint64(id))
		}
	}
}

// ============================================================================
// Partial Projection Write Safety Tracker
// ============================================================================

// ModelProjectionState may be optionally embedded in a model struct to track which columns
// were populated when a query uses .Select(...). Even when not embedded, RawGo's ORM tracks
// recent partial-select fingerprints in a bounded ring so ReplaceModel refuses to overwrite
// omitted columns with zero values.
type ModelProjectionState struct {
	partialSelected bool
	loadedColumns   map[string]bool
}

// IsPartialProjection reports whether this struct instance was populated by a partial .Select(...) query.
func (s ModelProjectionState) IsPartialProjection() bool {
	return s.partialSelected
}

// WasColumnLoaded reports whether col was included in the .Select(...) list that populated this struct.
func (s ModelProjectionState) WasColumnLoaded(col string) bool {
	if !s.partialSelected {
		return true
	}
	return s.loadedColumns[col]
}

var projectionStateType = reflect.TypeFor[ModelProjectionState]()

type partialSelectTracker struct {
	mu      sync.Mutex
	entries map[string]map[string]bool // key: "table|pkVal" -> loadedColumns set
	order   []string
	cap     int
}

var globalPartialSelectTracker = &partialSelectTracker{
	entries: make(map[string]map[string]bool, 256),
	order:   make([]string, 0, 256),
	cap:     512,
}

func markStructPartialProjection(v reflect.Value, meta *modelMeta, loadedCols map[string]bool) {
	for v.Kind() == reflect.Pointer {
		if v.IsNil() {
			return
		}
		v = v.Elem()
	}
	if v.Kind() != reflect.Struct {
		return
	}
	for i := 0; i < v.NumField(); i++ {
		f := v.Field(i)
		if f.Type() == projectionStateType && f.CanSet() {
			f.Set(reflect.ValueOf(ModelProjectionState{
				partialSelected: true,
				loadedColumns:   loadedCols,
			}))
			break
		}
	}
	pkKey, ok := extractPKKeyString(v, meta)
	if !ok {
		return
	}
	fullKey := meta.tableName + "|" + pkKey
	globalPartialSelectTracker.mu.Lock()
	defer globalPartialSelectTracker.mu.Unlock()
	if _, exists := globalPartialSelectTracker.entries[fullKey]; !exists {
		if len(globalPartialSelectTracker.order) >= globalPartialSelectTracker.cap {
			evict := globalPartialSelectTracker.order[0]
			globalPartialSelectTracker.order = globalPartialSelectTracker.order[1:]
			delete(globalPartialSelectTracker.entries, evict)
		}
		globalPartialSelectTracker.order = append(globalPartialSelectTracker.order, fullKey)
	}
	globalPartialSelectTracker.entries[fullKey] = loadedCols
}

func clearStructPartialProjection(v reflect.Value, meta *modelMeta) {
	for v.Kind() == reflect.Pointer {
		if v.IsNil() {
			return
		}
		v = v.Elem()
	}
	if v.Kind() != reflect.Struct {
		return
	}
	for i := 0; i < v.NumField(); i++ {
		f := v.Field(i)
		if f.Type() == projectionStateType && f.CanSet() {
			f.Set(reflect.ValueOf(ModelProjectionState{}))
			break
		}
	}
	if pkKey, ok := extractPKKeyString(v, meta); ok {
		fullKey := meta.tableName + "|" + pkKey
		globalPartialSelectTracker.mu.Lock()
		delete(globalPartialSelectTracker.entries, fullKey)
		globalPartialSelectTracker.mu.Unlock()
	}
}

func isStructPartialProjection(v reflect.Value, meta *modelMeta) (map[string]bool, bool) {
	for v.Kind() == reflect.Pointer {
		if v.IsNil() {
			return nil, false
		}
		v = v.Elem()
	}
	if v.Kind() != reflect.Struct {
		return nil, false
	}
	for i := 0; i < v.NumField(); i++ {
		f := v.Field(i)
		if f.Type() == projectionStateType {
			st := f.Interface().(ModelProjectionState)
			if st.partialSelected {
				return st.loadedColumns, true
			}
		}
	}
	pkKey, ok := extractPKKeyString(v, meta)
	if !ok {
		return nil, false
	}
	fullKey := meta.tableName + "|" + pkKey
	globalPartialSelectTracker.mu.Lock()
	cols, exists := globalPartialSelectTracker.entries[fullKey]
	globalPartialSelectTracker.mu.Unlock()
	if !exists {
		return nil, false
	}
	for _, col := range meta.columns {
		if col.CountOfRel != "" || col.IsPK || cols[col.Name] {
			continue
		}
		if fv, ok := fieldByIndexReadOnly(v, col.IndexPath); ok && isEffectiveZero(fv) {
			return cols, true
		}
	}
	return nil, false
}

func extractPKKeyString(v reflect.Value, meta *modelMeta) (string, bool) {
	if len(meta.pkColumns) == 0 {
		return "", false
	}
	var b strings.Builder
	for i, pk := range meta.pkColumns {
		fv, ok := fieldByIndexReadOnly(v, pk.IndexPath)
		if !ok || isEffectiveZero(fv) {
			return "", false
		}
		if i > 0 {
			b.WriteByte(':')
		}
		val, ok := unwrapComparableKey(fv)
		if !ok {
			return "", false
		}
		fmt.Fprint(&b, val)
	}
	return b.String(), true
}

func unwrapComparableKey(fv reflect.Value) (any, bool) {
	for fv.Kind() == reflect.Pointer {
		if fv.IsNil() {
			return nil, false
		}
		fv = fv.Elem()
	}
	if !fv.IsValid() {
		return nil, false
	}
	if valuer, ok := fv.Interface().(driver.Valuer); ok {
		dv, err := valuer.Value()
		if err != nil || dv == nil {
			return nil, false
		}
		if b, isBytes := dv.([]byte); isBytes {
			return string(b), true
		}
		return dv, true
	}
	switch fv.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return fv.Int(), true
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return fv.Uint(), true
	case reflect.String:
		s := fv.String()
		if s == "" {
			return nil, false
		}
		return s, true
	default:
		return fmt.Sprint(fv.Interface()), true
	}
}

func setTimestampValue(fv reflect.Value, now time.Time) {
	if !fv.IsValid() || !fv.CanSet() {
		return
	}
	if fv.Type() == timeValueType {
		fv.Set(reflect.ValueOf(now))
		return
	}
	if fv.Kind() == reflect.Pointer && fv.Type().Elem() == timeValueType {
		cp := now
		fv.Set(reflect.ValueOf(&cp))
		return
	}
	if fv.Type() == reflect.TypeFor[Null[time.Time]]() {
		fv.Set(reflect.ValueOf(Some(now)))
		return
	}
	if s, ok := fv.Addr().Interface().(interface{ Scan(any) error }); ok {
		_ = s.Scan(now)
	}
}
