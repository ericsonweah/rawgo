// Provenance: First-party RawGo BSON 1.1 implementation incorporated from primitives/bson/struct_codec.go
// and maintained independently within github.com/ericsonweah/rawgo/primitives/rawmongo per AGENTS.md.
package rawmongo

import (
	"container/list"
	"fmt"
	"reflect"
	"strings"
	"sync"
)

type fieldFlags uint8

const (
	flagOmitEmpty fieldFlags = 1 << iota
	flagOmitZero
	flagMinSize
	flagTruncate
	flagInline
	flagSkipMarshal
)

type fieldPlan struct {
	name      string
	index     []int
	typ       reflect.Type
	kind      reflect.Kind
	flags     fieldFlags
	implements zeroCheckKind
}

type zeroCheckKind uint8

const (
	zeroCheckStd zeroCheckKind = iota
	zeroCheckMethod
)

type structPlan struct {
	fields       []fieldPlan
	byExactName  map[string]*fieldPlan
	byLowerName  map[string]*fieldPlan
	inlineMapIdx []int // field index path if an inline map[string]V exists
	inlineMapTyp reflect.Type
}

// Zeroer may be implemented by custom Go types to customize omitempty and omitzero checks.
type Zeroer interface {
	IsZero() bool
}

const maxStructPlanCacheEntries = 1024

type boundedTypeCacheEntry[V any] struct {
	key reflect.Type
	val V
}

type boundedTypeCache[V any] struct {
	mu    sync.Mutex
	max   int
	order *list.List
	items map[reflect.Type]*list.Element
}

func newBoundedTypeCache[V any](maxEntries int) *boundedTypeCache[V] {
	if maxEntries <= 0 {
		maxEntries = 512
	}
	return &boundedTypeCache[V]{
		max:   maxEntries,
		order: list.New(),
		items: make(map[reflect.Type]*list.Element, maxEntries),
	}
}

func (c *boundedTypeCache[V]) Load(t reflect.Type) (V, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.items[t]; ok {
		c.order.MoveToFront(el)
		return el.Value.(boundedTypeCacheEntry[V]).val, true
	}
	var zero V
	return zero, false
}

func (c *boundedTypeCache[V]) LoadOrStore(t reflect.Type, val V) (V, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.items[t]; ok {
		c.order.MoveToFront(el)
		return el.Value.(boundedTypeCacheEntry[V]).val, true
	}
	for c.order.Len() >= c.max {
		back := c.order.Back()
		if back == nil {
			break
		}
		evicted := c.order.Remove(back).(boundedTypeCacheEntry[V])
		delete(c.items, evicted.key)
	}
	el := c.order.PushFront(boundedTypeCacheEntry[V]{key: t, val: val})
	c.items[t] = el
	return val, false
}

func (c *boundedTypeCache[V]) Store(t reflect.Type, val V) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.items[t]; ok {
		el.Value = boundedTypeCacheEntry[V]{key: t, val: val}
		c.order.MoveToFront(el)
		return
	}
	for c.order.Len() >= c.max {
		back := c.order.Back()
		if back == nil {
			break
		}
		evicted := c.order.Remove(back).(boundedTypeCacheEntry[V])
		delete(c.items, evicted.key)
	}
	el := c.order.PushFront(boundedTypeCacheEntry[V]{key: t, val: val})
	c.items[t] = el
}

func (c *boundedTypeCache[V]) Len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.order.Len()
}

var (
	zeroerType  = reflect.TypeFor[Zeroer]()
	structCache = newBoundedTypeCache[*structPlan](maxStructPlanCacheEntries)
)

func getStructPlan(t reflect.Type) (*structPlan, error) {
	if cached, ok := structCache.Load(t); ok {
		return cached, nil
	}
	plan, err := compileStructPlan(t)
	if err != nil {
		return nil, err
	}
	actual, _ := structCache.LoadOrStore(t, plan)
	return actual, nil
}

func compileStructPlan(t reflect.Type) (*structPlan, error) {
	plan := &structPlan{
		byExactName: make(map[string]*fieldPlan),
		byLowerName: make(map[string]*fieldPlan),
	}
	visited := map[reflect.Type]bool{t: true}
	if err := collectStructFields(t, nil, plan, visited); err != nil {
		return nil, err
	}
	for i := range plan.fields {
		fp := &plan.fields[i]
		if _, exists := plan.byExactName[fp.name]; exists {
			return nil, &EncodeError{
				Field:  fp.name,
				GoType: t,
				Kind:   ErrDuplicateKey,
				Detail: fmt.Sprintf("duplicate struct BSON field key %q", fp.name),
			}
		}
		plan.byExactName[fp.name] = fp
		lower := strings.ToLower(fp.name)
		if _, exists := plan.byLowerName[lower]; !exists {
			plan.byLowerName[lower] = fp
		}
	}
	return plan, nil
}

func collectStructFields(t reflect.Type, prefix []int, plan *structPlan, visited map[reflect.Type]bool) error {
	for i := 0; i < t.NumField(); i++ {
		sf := t.Field(i)
		if sf.PkgPath != "" && !sf.Anonymous {
			// Unexported non-anonymous field.
			continue
		}

		tagVal, hasTag := sf.Tag.Lookup("bson")
		if tagVal == "-" {
			continue
		}
		mongoTag, hasMongoTag := sf.Tag.Lookup("mongo")
		if !hasMongoTag {
			mongoTag, hasMongoTag = sf.Tag.Lookup("rawmongo")
		}
		if mongoTag == "-" {
			continue
		}

		name, flags, err := parseBSONTag(sf.Name, tagVal, hasTag, sf.Anonymous)
		if err != nil {
			return err
		}
		if hasMongoTag {
			name, flags = applyMongoTagToBSONPlan(sf.Name, name, hasTag, flags, mongoTag)
		}

		idxPath := make([]int, len(prefix)+1)
		copy(idxPath, prefix)
		idxPath[len(prefix)] = i

		if (flags & flagInline) != 0 {
			ft := sf.Type
			if ft.Kind() == reflect.Map {
				if ft.Key().Kind() != reflect.String {
					return &EncodeError{
						Field:  sf.Name,
						GoType: ft,
						Kind:   ErrTypeMismatch,
						Detail: "inline map must have string keys",
					}
				}
				if plan.inlineMapIdx != nil {
					return &EncodeError{
						Field:  sf.Name,
						GoType: t,
						Kind:   ErrDuplicateKey,
						Detail: "at most one inline map field is permitted per struct",
					}
				}
				plan.inlineMapIdx = idxPath
				plan.inlineMapTyp = ft
				continue
			}

			subType := ft
			if subType.Kind() == reflect.Pointer {
				subType = subType.Elem()
			}
			if subType.Kind() != reflect.Struct {
				return &EncodeError{
					Field:  sf.Name,
					GoType: ft,
					Kind:   ErrTypeMismatch,
					Detail: "inline tag is only valid on struct, *struct, or map[string]T fields",
				}
			}
			if visited[subType] {
				return &EncodeError{
					Field:  sf.Name,
					GoType: ft,
					Kind:   ErrCycleDetected,
					Detail: "inline recursive struct type",
				}
			}
			visited[subType] = true
			if err := collectStructFields(subType, idxPath, plan, visited); err != nil {
				return err
			}
			delete(visited, subType)
			continue
		}

		if sf.PkgPath != "" {
			// Unexported anonymous non-inlined field.
			continue
		}

		zc := zeroCheckStd
		if sf.Type.Implements(zeroerType) {
			zc = zeroCheckMethod
		}

		plan.fields = append(plan.fields, fieldPlan{
			name:       name,
			index:      idxPath,
			typ:        sf.Type,
			kind:       sf.Type.Kind(),
			flags:      flags,
			implements: zc,
		})
	}
	return nil
}

func parseBSONTag(fieldName, rawTag string, hasTag bool, isAnonymous bool) (string, fieldFlags, error) {
	var flags fieldFlags
	if !hasTag {
		if isAnonymous {
			return strings.ToLower(fieldName), flagInline, nil
		}
		return strings.ToLower(fieldName), 0, nil
	}

	parts := strings.Split(rawTag, ",")
	name := parts[0]
	for _, opt := range parts[1:] {
		switch strings.TrimSpace(opt) {
		case "":
		case "omitempty":
			flags |= flagOmitEmpty
		case "omitzero":
			flags |= flagOmitZero
		case "minsize":
			flags |= flagMinSize
		case "truncate":
			flags |= flagTruncate
		case "inline":
			flags |= flagInline
		default:
			return "", 0, &EncodeError{
				Field:  fieldName,
				Kind:   ErrTypeMismatch,
				Detail: fmt.Sprintf("unknown bson struct tag option %q", opt),
			}
		}
	}

	if name == "" {
		name = strings.ToLower(fieldName)
	}
	if strings.IndexByte(name, 0) >= 0 {
		return "", 0, &EncodeError{Field: fieldName, Kind: ErrEmbeddedNull}
	}
	return name, flags, nil
}

func applyMongoTagToBSONPlan(fieldName, bsonName string, hasBSONTag bool, flags fieldFlags, mongoTag string) (string, fieldFlags) {
	parts := strings.Split(mongoTag, ",")
	var mongoCol string
	isPrimary := false
	isRefRelation := false
	isEmbedded := false

	for idx, rawPart := range parts {
		opt := strings.TrimSpace(rawPart)
		if opt == "" {
			continue
		}
		lower := strings.ToLower(opt)
		switch {
		case lower == "primary" || lower == "pk":
			isPrimary = true
		case lower == "omitempty":
			flags |= flagOmitEmpty
		case lower == "omitzero":
			flags |= flagOmitZero
		case lower == "inline":
			flags |= flagInline
		case lower == "embedded" || lower == "embedded_many":
			isEmbedded = true
		case lower == "has_one" || strings.HasPrefix(lower, "has_one="),
			lower == "has_many" || strings.HasPrefix(lower, "has_many="),
			lower == "belongs_to" || strings.HasPrefix(lower, "belongs_to="),
			lower == "many_to_many" || strings.HasPrefix(lower, "many_to_many="),
			lower == "belongs_to_many" || strings.HasPrefix(lower, "belongs_to_many="),
			lower == "references_many" || strings.HasPrefix(lower, "references_many="):
			isRefRelation = true
		default:
			if idx == 0 && !strings.Contains(opt, "=") && !isMongoPlanKeyword(lower) {
				mongoCol = opt
			}
		}
	}

	if isRefRelation && !isEmbedded {
		flags |= flagSkipMarshal
	}
	if !hasBSONTag {
		if isPrimary || strings.EqualFold(fieldName, "id") {
			bsonName = "_id"
			flags |= flagOmitEmpty
		} else if mongoCol != "" {
			bsonName = mongoCol
		} else {
			bsonName = toSnakeCaseName(fieldName)
		}
	}
	return bsonName, flags
}

func isMongoPlanKeyword(lower string) bool {
	switch lower {
	case "primary", "pk", "required", "notnull", "not_null", "unique", "index", "sparse",
		"fillable", "guarded",
		"auto_now_add", "auto_now", "soft_delete", "trim", "lowercase", "uppercase",
		"text", "2dsphere", "2d", "hashed", "embedded", "embedded_many",
		"has_one", "has_many", "belongs_to", "many_to_many", "belongs_to_many", "references_many":
		return true
	default:
		return false
	}
}

func toSnakeCaseName(s string) string {
	if s == "" {
		return ""
	}
	if strings.ToUpper(s) == s {
		return strings.ToLower(s)
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			if i > 0 {
				prev := s[i-1]
				nextLower := i+1 < len(s) && s[i+1] >= 'a' && s[i+1] <= 'z'
				if (prev >= 'a' && prev <= 'z') || (prev >= '0' && prev <= '9') || ((prev >= 'A' && prev <= 'Z') && nextLower) {
					b.WriteByte('_')
				}
			}
			b.WriteByte(c + ('a' - 'A'))
		} else {
			b.WriteByte(c)
		}
	}
	return b.String()
}

func fieldByIndexRead(v reflect.Value, index []int) (reflect.Value, bool) {
	if len(index) == 1 && v.Kind() == reflect.Struct {
		return v.Field(index[0]), true
	}
	cur := v
	for _, idx := range index {
		if cur.Kind() == reflect.Pointer {
			if cur.IsNil() {
				return reflect.Value{}, false
			}
			cur = cur.Elem()
		}
		cur = cur.Field(idx)
	}
	return cur, true
}

func fieldByIndexAlloc(v reflect.Value, index []int) reflect.Value {
	if len(index) == 1 && v.Kind() == reflect.Struct {
		return v.Field(index[0])
	}
	cur := v
	for _, idx := range index {
		if cur.Kind() == reflect.Pointer {
			if cur.IsNil() {
				cur.Set(reflect.New(cur.Type().Elem()))
			}
			cur = cur.Elem()
		}
		cur = cur.Field(idx)
	}
	return cur
}

func shouldOmitField(fv reflect.Value, fp *fieldPlan) bool {
	if (fp.flags & (flagOmitEmpty | flagOmitZero)) == 0 {
		return false
	}
	if fp.implements == zeroCheckMethod && fv.CanInterface() {
		if fv.Kind() != reflect.Pointer || !fv.IsNil() {
			if z, ok := fv.Interface().(Zeroer); ok {
				if z.IsZero() {
					return true
				}
			}
		}
	}
	if (fp.flags & flagOmitZero) != 0 {
		return fv.IsZero()
	}
	// flagOmitEmpty
	switch fv.Kind() {
	case reflect.Bool:
		return !fv.Bool()
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return fv.Int() == 0
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return fv.Uint() == 0
	case reflect.Float32, reflect.Float64:
		return fv.Float() == 0
	case reflect.String, reflect.Slice, reflect.Map, reflect.Array:
		return fv.Len() == 0
	case reflect.Interface, reflect.Pointer:
		return fv.IsNil()
	default:
		return fv.IsZero()
	}
}
