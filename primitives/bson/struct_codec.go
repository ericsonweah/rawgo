package bson

import (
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

var (
	zeroerType = reflect.TypeFor[Zeroer]()
	structCache sync.Map // map[reflect.Type]*structPlan
)

func getStructPlan(t reflect.Type) (*structPlan, error) {
	if cached, ok := structCache.Load(t); ok {
		return cached.(*structPlan), nil
	}
	plan, err := compileStructPlan(t)
	if err != nil {
		return nil, err
	}
	actual, _ := structCache.LoadOrStore(t, plan)
	return actual.(*structPlan), nil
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

		name, flags, err := parseBSONTag(sf.Name, tagVal, hasTag, sf.Anonymous)
		if err != nil {
			return err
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
