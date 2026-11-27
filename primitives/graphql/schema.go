package graphql

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Type is implemented by all GraphQL schema types.
type Type interface {
	Name() string
	Kind() string
	Description() string
}

// ScalarConfig configures a ScalarType.
type ScalarConfig struct {
	Name         string
	Description  string
	Serialize    func(value any) any
	ParseValue   func(value any) (any, error)
	ParseLiteral func(val Value) (any, error)
}

// ScalarType represents a primitive leaf value in GraphQL.
type ScalarType struct {
	cfg ScalarConfig
}

// NewScalar creates a new custom ScalarType.
func NewScalar(cfg ScalarConfig) *ScalarType {
	return &ScalarType{cfg: cfg}
}

func (s *ScalarType) Name() string        { return s.cfg.Name }
func (s *ScalarType) Kind() string        { return "SCALAR" }
func (s *ScalarType) Description() string { return s.cfg.Description }

// Built-in GraphQL scalar types.
var (
	GraphQLString = NewScalar(ScalarConfig{
		Name:        "String",
		Description: "UTF-8 character sequence.",
		Serialize: func(v any) any {
			if v == nil {
				return nil
			}
			return fmt.Sprint(v)
		},
		ParseValue: func(v any) (any, error) {
			if v == nil {
				return nil, nil
			}
			if s, ok := v.(string); ok {
				return s, nil
			}
			return fmt.Sprint(v), nil
		},
	})

	GraphQLID = NewScalar(ScalarConfig{
		Name:        "ID",
		Description: "Unique identifier serialized as a String.",
		Serialize: func(v any) any {
			if v == nil {
				return nil
			}
			return fmt.Sprint(v)
		},
		ParseValue: func(v any) (any, error) {
			if v == nil {
				return nil, nil
			}
			return fmt.Sprint(v), nil
		},
	})

	GraphQLInt = NewScalar(ScalarConfig{
		Name:        "Int",
		Description: "Signed 32-bit/64-bit integer.",
		Serialize: func(v any) any {
			switch tv := v.(type) {
			case nil:
				return nil
			case int:
				return tv
			case int64:
				return int(tv)
			case int32:
				return int(tv)
			case float64:
				return int(tv)
			case string:
				n, err := strconv.Atoi(strings.TrimSpace(tv))
				if err == nil {
					return n
				}
				return 0
			default:
				return 0
			}
		},
		ParseValue: func(v any) (any, error) {
			switch tv := v.(type) {
			case nil:
				return nil, nil
			case int:
				return tv, nil
			case int64:
				return int(tv), nil
			case float64:
				return int(tv), nil
			case string:
				return strconv.Atoi(strings.TrimSpace(tv))
			default:
				return 0, fmt.Errorf("cannot coerce %T to Int", v)
			}
		},
	})

	GraphQLFloat = NewScalar(ScalarConfig{
		Name:        "Float",
		Description: "Signed double-precision floating-point value.",
		Serialize: func(v any) any {
			switch tv := v.(type) {
			case nil:
				return nil
			case float64:
				return tv
			case float32:
				return float64(tv)
			case int:
				return float64(tv)
			case int64:
				return float64(tv)
			case string:
				f, err := strconv.ParseFloat(strings.TrimSpace(tv), 64)
				if err == nil {
					return f
				}
				return 0.0
			default:
				return 0.0
			}
		},
		ParseValue: func(v any) (any, error) {
			switch tv := v.(type) {
			case nil:
				return nil, nil
			case float64:
				return tv, nil
			case float32:
				return float64(tv), nil
			case int:
				return float64(tv), nil
			case int64:
				return float64(tv), nil
			case string:
				return strconv.ParseFloat(strings.TrimSpace(tv), 64)
			default:
				return 0.0, fmt.Errorf("cannot coerce %T to Float", v)
			}
		},
	})

	GraphQLBoolean = NewScalar(ScalarConfig{
		Name:        "Boolean",
		Description: "Boolean true or false.",
		Serialize: func(v any) any {
			switch tv := v.(type) {
			case nil:
				return nil
			case bool:
				return tv
			case string:
				return strings.EqualFold(strings.TrimSpace(tv), "true") || strings.TrimSpace(tv) == "1"
			case int:
				return tv != 0
			default:
				return false
			}
		},
		ParseValue: func(v any) (any, error) {
			switch tv := v.(type) {
			case nil:
				return nil, nil
			case bool:
				return tv, nil
			case string:
				return strconv.ParseBool(strings.TrimSpace(tv))
			default:
				return false, fmt.Errorf("cannot coerce %T to Boolean", v)
			}
		},
	})

	GraphQLJSON = NewScalar(ScalarConfig{
		Name:        "JSON",
		Description: "Arbitrary structured JSON value (object, array, string, number, boolean).",
		Serialize:   func(v any) any { return v },
		ParseValue:  func(v any) (any, error) { return v, nil },
	})
)

// ListType wraps an inner Type in a GraphQL list `[T]`.
type ListType struct {
	OfType Type
}

// NewList creates a new ListType wrapping ofType.
func NewList(ofType Type) *ListType {
	return &ListType{OfType: ofType}
}

func (l *ListType) Name() string        { return "" }
func (l *ListType) Kind() string        { return "LIST" }
func (l *ListType) Description() string { return "" }

// NonNullType wraps an inner Type in a GraphQL non-null constraint `T!`.
type NonNullType struct {
	OfType Type
}

// NewNonNull creates a new NonNullType wrapping ofType.
func NewNonNull(ofType Type) *NonNullType {
	return &NonNullType{OfType: ofType}
}

func (n *NonNullType) Name() string        { return "" }
func (n *NonNullType) Kind() string        { return "NON_NULL" }
func (n *NonNullType) Description() string { return "" }

// EnumValueConfig configures a single enum value.
type EnumValueConfig struct {
	Value       any
	Description string
}

// EnumConfig configures an EnumType.
type EnumConfig struct {
	Name        string
	Description string
	Values      map[string]EnumValueConfig
}

// EnumType represents a finite set of allowed symbolic values.
type EnumType struct {
	cfg EnumConfig
}

// NewEnum creates a new EnumType.
func NewEnum(cfg EnumConfig) *EnumType {
	return &EnumType{cfg: cfg}
}

func (e *EnumType) Name() string                           { return e.cfg.Name }
func (e *EnumType) Kind() string                           { return "ENUM" }
func (e *EnumType) Description() string                    { return e.cfg.Description }
func (e *EnumType) Values() map[string]EnumValueConfig     { return e.cfg.Values }

// InputField defines a single field on an InputObjectType.
type InputField struct {
	Type         Type
	DefaultValue any
	Description  string
}

// InputFieldMap maps input field names to their InputField definitions.
type InputFieldMap map[string]*InputField

// InputObjectConfig configures an InputObjectType.
type InputObjectConfig struct {
	Name        string
	Description string
	Fields      InputFieldMap
}

// InputObjectType represents a structured input object for field arguments and variables.
type InputObjectType struct {
	cfg InputObjectConfig
}

// NewInputObject creates a new InputObjectType.
func NewInputObject(cfg InputObjectConfig) *InputObjectType {
	return &InputObjectType{cfg: cfg}
}

func (in *InputObjectType) Name() string        { return in.cfg.Name }
func (in *InputObjectType) Kind() string        { return "INPUT_OBJECT" }
func (in *InputObjectType) Description() string { return in.cfg.Description }
func (in *InputObjectType) Fields() InputFieldMap {
	return in.cfg.Fields
}

// ArgumentConfig defines an argument accepted by a GraphQL field.
type ArgumentConfig struct {
	Type         Type
	DefaultValue any
	Description  string
}

// ArgumentConfigMap maps argument names to their ArgumentConfig.
type ArgumentConfigMap map[string]*ArgumentConfig

// ResolveInfo provides execution metadata to a field resolver.
type ResolveInfo struct {
	FieldName  string
	Path       []any
	ParentType *ObjectType
	ReturnType Type
	Operation  *OperationDefinition
	Schema     *Schema
	Fragments  map[string]*FragmentDefinition
	Variables  map[string]any
}

// ResolveParams is passed to ResolveFunc and SubscriptionResolveFunc.
type ResolveParams struct {
	Source  any
	Args    map[string]any
	Context context.Context
	Info    ResolveInfo
}

// ResolveFunc resolves a single GraphQL field value.
type ResolveFunc func(ctx context.Context, p ResolveParams) (any, error)

// SubscriptionResolveFunc resolves a real-time GraphQL subscription field into a source event channel.
type SubscriptionResolveFunc func(ctx context.Context, p ResolveParams) (<-chan any, error)

// FieldDefinition defines a field on an ObjectType or InterfaceType.
type FieldDefinition struct {
	Name        string
	Description string
	Type        Type
	Args        ArgumentConfigMap
	Resolve     ResolveFunc
	Subscribe   SubscriptionResolveFunc
}

// FieldMap maps field names to their FieldDefinition.
type FieldMap map[string]*FieldDefinition

// InterfaceConfig configures an InterfaceType.
type InterfaceConfig struct {
	Name        string
	Description string
	Fields      FieldMap
	ResolveType func(value any) string
}

// InterfaceType represents a GraphQL interface implemented by one or more ObjectTypes.
type InterfaceType struct {
	cfg InterfaceConfig
}

// NewInterface creates a new InterfaceType.
func NewInterface(cfg InterfaceConfig) *InterfaceType {
	return &InterfaceType{cfg: cfg}
}

func (i *InterfaceType) Name() string        { return i.cfg.Name }
func (i *InterfaceType) Kind() string        { return "INTERFACE" }
func (i *InterfaceType) Description() string { return i.cfg.Description }
func (i *InterfaceType) Fields() FieldMap    { return i.cfg.Fields }

// UnionConfig configures a UnionType.
type UnionConfig struct {
	Name        string
	Description string
	Types       []*ObjectType
	ResolveType func(value any) string
}

// UnionType represents a GraphQL union of multiple ObjectTypes.
type UnionType struct {
	cfg UnionConfig
}

// NewUnion creates a new UnionType.
func NewUnion(cfg UnionConfig) *UnionType {
	return &UnionType{cfg: cfg}
}

func (u *UnionType) Name() string            { return u.cfg.Name }
func (u *UnionType) Kind() string            { return "UNION" }
func (u *UnionType) Description() string     { return u.cfg.Description }
func (u *UnionType) Types() []*ObjectType    { return u.cfg.Types }

// ObjectConfig configures an ObjectType.
type ObjectConfig struct {
	Name        string
	Description string
	Fields      FieldMap
	FieldsThunk func() FieldMap
	Interfaces  []*InterfaceType
}

// ObjectType represents a GraphQL object type with selectable fields.
type ObjectType struct {
	mu     sync.RWMutex
	cfg    ObjectConfig
	fields FieldMap
}

// NewObject creates a new ObjectType.
func NewObject(cfg ObjectConfig) *ObjectType {
	fields := make(FieldMap)
	for k, v := range cfg.Fields {
		if v != nil && v.Name == "" {
			v.Name = k
		}
		fields[k] = v
	}
	return &ObjectType{
		cfg:    cfg,
		fields: fields,
	}
}

func (o *ObjectType) Name() string                 { return o.cfg.Name }
func (o *ObjectType) Kind() string                 { return "OBJECT" }
func (o *ObjectType) Description() string          { return o.cfg.Description }
func (o *ObjectType) Interfaces() []*InterfaceType { return o.cfg.Interfaces }

// Fields returns the resolved FieldMap for this ObjectType (evaluating FieldsThunk once if configured).
func (o *ObjectType) Fields() FieldMap {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.cfg.FieldsThunk != nil {
		thunkFields := o.cfg.FieldsThunk()
		o.cfg.FieldsThunk = nil
		for k, v := range thunkFields {
			if v != nil && v.Name == "" {
				v.Name = k
			}
			o.fields[k] = v
		}
	}
	cp := make(FieldMap, len(o.fields))
	for k, v := range o.fields {
		cp[k] = v
	}
	return cp
}

// AddField registers or replaces a field on the ObjectType concurrency-safely.
func (o *ObjectType) AddField(name string, fd *FieldDefinition) {
	if o == nil || fd == nil {
		return
	}
	if fd.Name == "" {
		fd.Name = name
	}
	o.mu.Lock()
	if o.fields == nil {
		o.fields = make(FieldMap)
	}
	o.fields[name] = fd
	o.mu.Unlock()
}

// SchemaConfig configures a GraphQL Schema.
type SchemaConfig struct {
	Query         *ObjectType
	Mutation      *ObjectType
	Subscription  *ObjectType
	Types         []Type
	MaxDepth      int
	LoaderFactory func(ctx context.Context) *LoaderRegistry
}

// Schema represents an executable GraphQL schema.
type Schema struct {
	mu            sync.RWMutex
	query         *ObjectType
	mutation      *ObjectType
	subscription  *ObjectType
	typeMap       map[string]Type
	maxDepth      int
	loaderFactory func(ctx context.Context) *LoaderRegistry
}

// NewSchema constructs and validates a GraphQL Schema.
func NewSchema(cfg SchemaConfig) (*Schema, error) {
	if cfg.Query == nil {
		return nil, errors.New("graphql: Schema requires a non-nil Query ObjectType")
	}
	maxDepth := cfg.MaxDepth
	if maxDepth <= 0 {
		maxDepth = 15
	}
	s := &Schema{
		query:         cfg.Query,
		mutation:      cfg.Mutation,
		subscription:  cfg.Subscription,
		typeMap:       make(map[string]Type),
		maxDepth:      maxDepth,
		loaderFactory: cfg.LoaderFactory,
	}
	s.rebuildTypeMap(cfg.Types)
	return s, nil
}

// QueryType returns the root Query ObjectType.
func (s *Schema) QueryType() *ObjectType { return s.query }

// MutationType returns the root Mutation ObjectType (creating one if EnsureMutationType is used).
func (s *Schema) MutationType() *ObjectType {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.mutation
}

// EnsureMutationType returns the root Mutation ObjectType, creating a default "Mutation" ObjectType if nil.
func (s *Schema) EnsureMutationType() *ObjectType {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.mutation == nil {
		s.mutation = NewObject(ObjectConfig{
			Name:   "Mutation",
			Fields: FieldMap{},
		})
		s.typeMap["Mutation"] = s.mutation
	}
	return s.mutation
}

// SubscriptionType returns the root Subscription ObjectType.
func (s *Schema) SubscriptionType() *ObjectType {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.subscription
}

// EnsureSubscriptionType returns the root Subscription ObjectType, creating a default "Subscription" ObjectType if nil.
func (s *Schema) EnsureSubscriptionType() *ObjectType {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.subscription == nil {
		s.subscription = NewObject(ObjectConfig{
			Name:   "Subscription",
			Fields: FieldMap{},
		})
		s.typeMap["Subscription"] = s.subscription
	}
	return s.subscription
}

// RegisterType registers a named Type in the schema's type map for introspection and fragment resolution.
func (s *Schema) RegisterType(t Type) {
	if s == nil || t == nil {
		return
	}
	s.mu.Lock()
	s.collectTypeLocked(t)
	s.mu.Unlock()
}

// Type looks up a named Type in the schema.
func (s *Schema) Type(name string) Type {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.typeMap[name]
}

// Types returns all registered named types sorted by name.
func (s *Schema) Types() []Type {
	s.mu.RLock()
	defer s.mu.RUnlock()
	names := make([]string, 0, len(s.typeMap))
	for k := range s.typeMap {
		names = append(names, k)
	}
	sort.Strings(names)
	out := make([]Type, 0, len(names))
	for _, n := range names {
		out = append(out, s.typeMap[n])
	}
	return out
}

func (s *Schema) rebuildTypeMap(extra []Type) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, builtIn := range []Type{GraphQLString, GraphQLInt, GraphQLFloat, GraphQLBoolean, GraphQLID, GraphQLJSON} {
		s.typeMap[builtIn.Name()] = builtIn
	}
	s.collectTypeLocked(s.query)
	if s.mutation != nil {
		s.collectTypeLocked(s.mutation)
	}
	if s.subscription != nil {
		s.collectTypeLocked(s.subscription)
	}
	for _, t := range extra {
		s.collectTypeLocked(t)
	}
}

func (s *Schema) collectTypeLocked(t Type) {
	if t == nil {
		return
	}
	switch tv := t.(type) {
	case *NonNullType:
		s.collectTypeLocked(tv.OfType)
		return
	case *ListType:
		s.collectTypeLocked(tv.OfType)
		return
	}
	name := t.Name()
	if name == "" {
		return
	}
	if _, exists := s.typeMap[name]; exists {
		return
	}
	s.typeMap[name] = t

	switch tv := t.(type) {
	case *ObjectType:
		for _, iface := range tv.Interfaces() {
			s.collectTypeLocked(iface)
		}
		for _, fd := range tv.Fields() {
			if fd == nil {
				continue
			}
			s.collectTypeLocked(fd.Type)
			for _, arg := range fd.Args {
				if arg != nil {
					s.collectTypeLocked(arg.Type)
				}
			}
		}
	case *InterfaceType:
		for _, fd := range tv.Fields() {
			if fd != nil {
				s.collectTypeLocked(fd.Type)
			}
		}
	case *UnionType:
		for _, member := range tv.Types() {
			s.collectTypeLocked(member)
		}
	case *InputObjectType:
		for _, f := range tv.Fields() {
			if f != nil {
				s.collectTypeLocked(f.Type)
			}
		}
	}
}

// StructToObjectType reflects a Go struct T into a GraphQL *ObjectType, skipping `db:"hidden"` fields
// and merging any customFields overrides.
func StructToObjectType[T any](typeName string, customFields FieldMap) *ObjectType {
	var zero T
	rt := reflect.TypeOf(zero)
	for rt != nil && rt.Kind() == reflect.Pointer {
		rt = rt.Elem()
	}
	if typeName == "" && rt != nil {
		typeName = rt.Name()
	}
	fields := make(FieldMap)
	if rt != nil && rt.Kind() == reflect.Struct {
		for i := 0; i < rt.NumField(); i++ {
			sf := rt.Field(i)
			if !sf.IsExported() {
				continue
			}
			dbTag := sf.Tag.Get("db")
			if strings.Contains(dbTag, "hidden") || dbTag == "-" {
				continue
			}
			jsonTag := sf.Tag.Get("json")
			if jsonTag == "-" {
				continue
			}
			fieldName := deriveGraphQLFieldName(sf)
			gqlType := goTypeToGraphQLScalar(sf.Type, fieldName)
			if gqlType == nil {
				continue
			}
			fields[fieldName] = &FieldDefinition{
				Name: fieldName,
				Type: gqlType,
			}
		}
	}
	for k, v := range customFields {
		if v != nil {
			if v.Name == "" {
				v.Name = k
			}
			fields[k] = v
		}
	}
	return NewObject(ObjectConfig{
		Name:   typeName,
		Fields: fields,
	})
}

func deriveGraphQLFieldName(sf reflect.StructField) string {
	if jt := sf.Tag.Get("json"); jt != "" {
		parts := strings.Split(jt, ",")
		if parts[0] != "" && parts[0] != "-" {
			return parts[0]
		}
	}
	if dt := sf.Tag.Get("db"); dt != "" {
		parts := strings.Split(dt, ",")
		first := strings.TrimSpace(parts[0])
		if first != "" && !strings.Contains(first, "=") {
			return first
		}
	}
	return toSnakeOrCamel(sf.Name)
}

func toSnakeOrCamel(s string) string {
	if s == "" {
		return ""
	}
	if s == "ID" {
		return "id"
	}
	var out strings.Builder
	for i, r := range s {
		if r >= 'A' && r <= 'Z' {
			if i > 0 {
				out.WriteByte('_')
			}
			out.WriteRune(r + ('a' - 'A'))
		} else {
			out.WriteRune(r)
		}
	}
	return out.String()
}

func goTypeToGraphQLScalar(t reflect.Type, fieldName string) Type {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t == reflect.TypeOf(time.Time{}) {
		return GraphQLString
	}
	if fieldName == "id" || strings.HasSuffix(fieldName, "_id") {
		if t.Kind() == reflect.String || t.Kind() == reflect.Int || t.Kind() == reflect.Int64 {
			return GraphQLID
		}
	}
	switch t.Kind() {
	case reflect.String:
		return GraphQLString
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return GraphQLInt
	case reflect.Float32, reflect.Float64:
		return GraphQLFloat
	case reflect.Bool:
		return GraphQLBoolean
	case reflect.Map:
		return GraphQLJSON
	case reflect.Slice:
		elem := goTypeToGraphQLScalar(t.Elem(), "")
		if elem != nil {
			return NewList(elem)
		}
		return GraphQLJSON
	default:
		return nil
	}
}
