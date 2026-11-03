package config

import (
	"encoding"
	"fmt"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	secretValueType     = reflect.TypeOf(SecretValue{})
	durationType        = reflect.TypeOf(time.Duration(0))
	timeType            = reflect.TypeOf(time.Time{})
	textUnmarshalerType = reflect.TypeOf((*encoding.TextUnmarshaler)(nil)).Elem()
	structMetaCache     sync.Map // metaCacheKey -> *structMeta
)

type metaCacheKey struct {
	typ     reflect.Type
	tagName string
}

type structFieldMeta struct {
	name        string
	envOverride string
	index       []int
	typ         reflect.Type
	anonymous   bool
	required    bool
	sensitive   bool
	hasDefault  bool
	defaultVal  string
}

type structMeta struct {
	fields []structFieldMeta
}

// DecodeOption customizes Unmarshal, UnmarshalKey, and Decode[T].
type DecodeOption func(*decodeConfig)

type decodeConfig struct {
	tagName     string
	errorUnused bool
}

func defaultDecodeConfig() decodeConfig {
	return decodeConfig{
		tagName: "config",
	}
}

// WithErrorUnused causes struct decoding to return a *DecodeError (ErrCodeUnusedKeys)
// if keys exist under the target namespace that do not correspond to any struct field.
func WithErrorUnused() DecodeOption {
	return func(c *decodeConfig) {
		c.errorUnused = true
	}
}

// WithTagName overrides the struct tag inspected during decoding (default "config").
func WithTagName(tag string) DecodeOption {
	return func(c *decodeConfig) {
		if strings.TrimSpace(tag) != "" {
			c.tagName = strings.TrimSpace(tag)
		}
	}
}

// Decode decodes the configuration (or sub-namespace when prefix != "") into a new
// value of type T using Go generics.
func Decode[T any](c *Config, prefix string, opts ...DecodeOption) (T, error) {
	var zero T
	if c == nil {
		return zero, &DecodeError{Code: ErrCodeDecodeTarget, Message: "nil *Config"}
	}
	return DecodeSnapshot[T](c.Snapshot(), prefix, opts...)
}

// DecodeSnapshot decodes an immutable Snapshot (or sub-namespace when prefix != "")
// into a new value of type T.
func DecodeSnapshot[T any](s *Snapshot, prefix string, opts ...DecodeOption) (T, error) {
	var out T
	if err := s.UnmarshalKey(prefix, &out, opts...); err != nil {
		var zero T
		return zero, err
	}
	return out, nil
}

// Scalar is the constraint for generic GetTyped lookups (includes time.Duration via ~int64).
type Scalar interface {
	~string | ~bool | ~int | ~int64 | ~uint64 | ~float64
}

// GetTyped retrieves a strongly typed scalar value from c using Go generics.
func GetTyped[T Scalar](c *Config, key string, fallback T) (T, error) {
	if c == nil {
		return fallback, nil
	}
	snap := c.Snapshot()
	var sample any = fallback
	switch sample.(type) {
	case time.Duration:
		d, err := snap.Duration(key, time.Duration(reflect.ValueOf(fallback).Int()))
		if err != nil {
			return fallback, err
		}
		return any(d).(T), nil
	}

	rv := reflect.ValueOf(fallback)
	switch rv.Kind() {
	case reflect.String:
		s := snap.String(key, rv.String())
		var out T
		reflect.ValueOf(&out).Elem().SetString(s)
		return out, nil
	case reflect.Bool:
		b, err := snap.Bool(key, rv.Bool())
		if err != nil {
			return fallback, err
		}
		var out T
		reflect.ValueOf(&out).Elem().SetBool(b)
		return out, nil
	case reflect.Int:
		n, err := snap.Int(key, int(rv.Int()))
		if err != nil {
			return fallback, err
		}
		var out T
		reflect.ValueOf(&out).Elem().SetInt(int64(n))
		return out, nil
	case reflect.Int64:
		n, err := snap.Int64(key, rv.Int())
		if err != nil {
			return fallback, err
		}
		var out T
		reflect.ValueOf(&out).Elem().SetInt(n)
		return out, nil
	case reflect.Uint64:
		u, err := snap.Uint64(key, rv.Uint())
		if err != nil {
			return fallback, err
		}
		var out T
		reflect.ValueOf(&out).Elem().SetUint(u)
		return out, nil
	case reflect.Float64:
		f, err := snap.Float64(key, rv.Float())
		if err != nil {
			return fallback, err
		}
		var out T
		reflect.ValueOf(&out).Elem().SetFloat(f)
		return out, nil
	default:
		return fallback, nil
	}
}

// Unmarshal decodes the full snapshot into target (which must be a non-nil pointer to a struct or map).
func (s *Snapshot) Unmarshal(target any, opts ...DecodeOption) error {
	return s.UnmarshalKey("", target, opts...)
}

// UnmarshalKey decodes the configuration namespace at prefix (or root if prefix == "")
// into target (which must be a non-nil pointer to a struct, slice, map, or scalar).
func (s *Snapshot) UnmarshalKey(prefix string, target any, opts ...DecodeOption) error {
	if s == nil {
		return &DecodeError{Code: ErrCodeDecodeTarget, Message: "cannot decode from nil Snapshot"}
	}
	if target == nil {
		return &DecodeError{Code: ErrCodeDecodeTarget, Message: "decode target must be a non-nil pointer"}
	}
	rv := reflect.ValueOf(target)
	if rv.Kind() != reflect.Pointer || rv.IsNil() {
		return &DecodeError{Code: ErrCodeDecodeTarget, Message: "decode target must be a non-nil pointer"}
	}

	cfg := defaultDecodeConfig()
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	segs := splitPathSegments(prefix)
	usedFlats := make(map[string]bool)
	elem := rv.Elem()
	if err := s.decodeValue(segs, elem, fieldDecodeCtx{tagName: cfg.tagName, usedFlats: usedFlats}); err != nil {
		return err
	}

	if cfg.errorUnused {
		if unused := s.findUnusedKeys(segs, usedFlats); len(unused) > 0 {
			return &DecodeError{
				FieldPath: joinCanonicalPath(segs),
				Code:      ErrCodeUnusedKeys,
				Message:   fmt.Sprintf("unused configuration key(s): %s", strings.Join(unused, ", ")),
			}
		}
	}
	return nil
}

type fieldDecodeCtx struct {
	tagName     string
	envOverride string
	required    bool
	sensitive   bool
	hasDefault  bool
	defaultVal  string
	usedFlats   map[string]bool
}

func (s *Snapshot) decodeValue(segs []string, dst reflect.Value, fctx fieldDecodeCtx) error {
	dotPath := joinCanonicalPath(segs)

	// Handle pointer indirection
	if dst.Kind() == reflect.Pointer {
		if e, ok := s.resolveDecodeEntry(segs, fctx.envOverride); ok && e.kind == KindNull {
			fctx.usedFlats[e.flatKey] = true
			if fctx.required {
				return &DecodeError{FieldPath: dotPath, Code: ErrCodeNull, Message: "required field cannot be null"}
			}
			dst.Set(reflect.Zero(dst.Type()))
			return nil
		}
		elemType := dst.Type().Elem()
		if elemType.Kind() == reflect.Struct && !isScalarStructType(elemType) {
			if !s.hasAnyUnderPrefix(segs) && !fctx.required {
				return nil
			}
			if dst.IsNil() {
				dst.Set(reflect.New(elemType))
			}
			return s.decodeStruct(segs, dst.Elem(), fctx)
		}
		_, hasLeaf := s.resolveDecodeEntry(segs, fctx.envOverride)
		if !hasLeaf && !fctx.hasDefault && !fctx.required {
			return nil
		}
		if dst.IsNil() {
			dst.Set(reflect.New(elemType))
		}
		return s.decodeValue(segs, dst.Elem(), fctx)
	}

	// SecretValue scalar handling
	if dst.Type() == secretValueType {
		e, ok := s.resolveDecodeEntry(segs, fctx.envOverride)
		if ok {
			fctx.usedFlats[e.flatKey] = true
		}
		val, present, isNull, err := resolveScalarCandidate(e, ok, fctx)
		if err != nil {
			return &DecodeError{FieldPath: dotPath, Code: ErrCodeInvalidType, Message: err.Error(), Cause: err}
		}
		if isNull {
			if fctx.required {
				return &DecodeError{FieldPath: dotPath, Code: ErrCodeNull, Message: "required secret field is null"}
			}
			dst.Set(reflect.ValueOf(SecretValue{}))
			return nil
		}
		if !present || val == "" {
			if fctx.required {
				return &DecodeError{FieldPath: dotPath, Code: ErrCodeMissing, Message: "required secret field is missing"}
			}
			return nil
		}
		dst.Set(reflect.ValueOf(NewSecret(val)))
		return nil
	}

	// time.Duration
	if dst.Type() == durationType {
		e, ok := s.resolveDecodeEntry(segs, fctx.envOverride)
		if ok {
			fctx.usedFlats[e.flatKey] = true
		}
		if (!ok || e.kind == KindNull || e.str == "") && fctx.hasDefault {
			d, err := time.ParseDuration(strings.TrimSpace(fctx.defaultVal))
			if err != nil {
				return &DecodeError{FieldPath: dotPath, Code: ErrCodeInvalidType, Message: "invalid default duration", Cause: err}
			}
			dst.SetInt(int64(d))
			return nil
		}
		if !ok || (e.kind == KindString && e.str == "") {
			if fctx.required {
				return &DecodeError{FieldPath: dotPath, Code: ErrCodeMissing, Message: "required duration field is missing"}
			}
			return nil
		}
		if e.kind == KindNull {
			if fctx.required {
				return &DecodeError{FieldPath: dotPath, Code: ErrCodeNull, Message: "required duration field is null"}
			}
			return nil
		}
		d, err := parseEntryDuration(e)
		if err != nil {
			return &DecodeError{FieldPath: dotPath, Code: ErrCodeInvalidType, Message: "invalid duration", Cause: err}
		}
		dst.SetInt(int64(d))
		return nil
	}

	// time.Time (RFC3339 / RFC3339Nano)
	if dst.Type() == timeType {
		e, ok := s.resolveDecodeEntry(segs, fctx.envOverride)
		if ok {
			fctx.usedFlats[e.flatKey] = true
		}
		raw, present, isNull, err := resolveScalarCandidate(e, ok, fctx)
		if err != nil {
			return &DecodeError{FieldPath: dotPath, Code: ErrCodeInvalidType, Message: err.Error(), Cause: err}
		}
		if isNull {
			if fctx.required {
				return &DecodeError{FieldPath: dotPath, Code: ErrCodeNull, Message: "required timestamp field is null"}
			}
			return nil
		}
		if !present || strings.TrimSpace(raw) == "" {
			if fctx.required {
				return &DecodeError{FieldPath: dotPath, Code: ErrCodeMissing, Message: "required timestamp field is missing"}
			}
			return nil
		}
		tm, parseErr := time.Parse(time.RFC3339Nano, strings.TrimSpace(raw))
		if parseErr != nil {
			return &DecodeError{FieldPath: dotPath, Code: ErrCodeInvalidType, Message: "expected RFC3339 timestamp", Cause: parseErr}
		}
		dst.Set(reflect.ValueOf(tm))
		return nil
	}

	// encoding.TextUnmarshaler (value or pointer receiver)
	if dst.CanAddr() && dst.Addr().Type().Implements(textUnmarshalerType) {
		e, ok := s.resolveDecodeEntry(segs, fctx.envOverride)
		if ok {
			fctx.usedFlats[e.flatKey] = true
		}
		raw, present, isNull, err := resolveScalarCandidate(e, ok, fctx)
		if err != nil {
			return &DecodeError{FieldPath: dotPath, Code: ErrCodeInvalidType, Message: err.Error(), Cause: err}
		}
		if isNull {
			if fctx.required {
				return &DecodeError{FieldPath: dotPath, Code: ErrCodeNull, Message: "required field is null"}
			}
			return nil
		}
		if !present {
			if fctx.required {
				return &DecodeError{FieldPath: dotPath, Code: ErrCodeMissing, Message: "required field is missing"}
			}
			return nil
		}
		unmarshaler := dst.Addr().Interface().(encoding.TextUnmarshaler)
		if uErr := unmarshaler.UnmarshalText([]byte(raw)); uErr != nil {
			// Do not include uErr directly if sensitive, in case custom UnmarshalText echoes input!
			if fctx.sensitive || e.sensitive || IsSensitiveKey(dotPath) {
				return &DecodeError{FieldPath: dotPath, Code: ErrCodeInvalidType, Message: "text unmarshal failed on sensitive value"}
			}
			return &DecodeError{FieldPath: dotPath, Code: ErrCodeInvalidType, Message: uErr.Error(), Cause: uErr}
		}
		return nil
	}

	switch dst.Kind() {
	case reflect.Struct:
		return s.decodeStruct(segs, dst, fctx)
	case reflect.Slice:
		return s.decodeSlice(segs, dst, fctx)
	case reflect.Map:
		return s.decodeMap(segs, dst, fctx)
	case reflect.String:
		e, ok := s.resolveDecodeEntry(segs, fctx.envOverride)
		if ok {
			fctx.usedFlats[e.flatKey] = true
		}
		raw, present, isNull, err := resolveScalarCandidate(e, ok, fctx)
		if err != nil {
			return &DecodeError{FieldPath: dotPath, Code: ErrCodeInvalidType, Message: err.Error(), Cause: err}
		}
		if isNull {
			if fctx.required {
				return &DecodeError{FieldPath: dotPath, Code: ErrCodeNull, Message: "required string field is null"}
			}
			return nil
		}
		if !present || (raw == "" && fctx.required) {
			if fctx.required {
				return &DecodeError{FieldPath: dotPath, Code: ErrCodeMissing, Message: "required string field is missing"}
			}
			if !present {
				return nil
			}
		}
		dst.SetString(raw)
		return nil

	case reflect.Bool:
		e, ok := s.resolveDecodeEntry(segs, fctx.envOverride)
		if ok {
			fctx.usedFlats[e.flatKey] = true
		}
		if (!ok || e.kind == KindNull || e.str == "") && fctx.hasDefault {
			e = entry{kind: KindString, str: fctx.defaultVal}
			ok = true
		}
		if !ok || (e.kind == KindString && e.str == "") {
			if fctx.required {
				return &DecodeError{FieldPath: dotPath, Code: ErrCodeMissing, Message: "required boolean field is missing"}
			}
			return nil
		}
		if e.kind == KindNull {
			if fctx.required {
				return &DecodeError{FieldPath: dotPath, Code: ErrCodeNull, Message: "required boolean field is null"}
			}
			return nil
		}
		b, err := parseEntryBool(e)
		if err != nil {
			return &DecodeError{FieldPath: dotPath, Code: ErrCodeInvalidType, Message: "invalid boolean", Cause: err}
		}
		dst.SetBool(b)
		return nil

	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		e, ok := s.resolveDecodeEntry(segs, fctx.envOverride)
		if ok {
			fctx.usedFlats[e.flatKey] = true
		}
		if (!ok || e.kind == KindNull || e.str == "") && fctx.hasDefault {
			e = entry{kind: KindString, str: fctx.defaultVal}
			ok = true
		}
		if !ok || (e.kind == KindString && e.str == "") {
			if fctx.required {
				return &DecodeError{FieldPath: dotPath, Code: ErrCodeMissing, Message: "required integer field is missing"}
			}
			return nil
		}
		if e.kind == KindNull {
			if fctx.required {
				return &DecodeError{FieldPath: dotPath, Code: ErrCodeNull, Message: "required integer field is null"}
			}
			return nil
		}
		n, err := parseEntryInt64(e, dst.Type().Bits())
		if err != nil {
			return &DecodeError{FieldPath: dotPath, Code: ErrCodeInvalidType, Message: "invalid integer or out of range", Cause: err}
		}
		dst.SetInt(n)
		return nil

	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		e, ok := s.resolveDecodeEntry(segs, fctx.envOverride)
		if ok {
			fctx.usedFlats[e.flatKey] = true
		}
		if (!ok || e.kind == KindNull || e.str == "") && fctx.hasDefault {
			e = entry{kind: KindString, str: fctx.defaultVal}
			ok = true
		}
		if !ok || (e.kind == KindString && e.str == "") {
			if fctx.required {
				return &DecodeError{FieldPath: dotPath, Code: ErrCodeMissing, Message: "required unsigned integer field is missing"}
			}
			return nil
		}
		if e.kind == KindNull {
			if fctx.required {
				return &DecodeError{FieldPath: dotPath, Code: ErrCodeNull, Message: "required unsigned integer field is null"}
			}
			return nil
		}
		u, err := parseEntryUint64(e, dst.Type().Bits())
		if err != nil {
			return &DecodeError{FieldPath: dotPath, Code: ErrCodeInvalidType, Message: "invalid unsigned integer or out of range", Cause: err}
		}
		dst.SetUint(u)
		return nil

	case reflect.Float32, reflect.Float64:
		e, ok := s.resolveDecodeEntry(segs, fctx.envOverride)
		if ok {
			fctx.usedFlats[e.flatKey] = true
		}
		if (!ok || e.kind == KindNull || e.str == "") && fctx.hasDefault {
			e = entry{kind: KindString, str: fctx.defaultVal}
			ok = true
		}
		if !ok || (e.kind == KindString && e.str == "") {
			if fctx.required {
				return &DecodeError{FieldPath: dotPath, Code: ErrCodeMissing, Message: "required float field is missing"}
			}
			return nil
		}
		if e.kind == KindNull {
			if fctx.required {
				return &DecodeError{FieldPath: dotPath, Code: ErrCodeNull, Message: "required float field is null"}
			}
			return nil
		}
		f, err := parseEntryFloat64(e, dst.Type().Bits())
		if err != nil {
			return &DecodeError{FieldPath: dotPath, Code: ErrCodeInvalidType, Message: "invalid floating-point value", Cause: err}
		}
		dst.SetFloat(f)
		return nil

	default:
		return &DecodeError{
			FieldPath: dotPath,
			Code:      ErrCodeDecodeTarget,
			Message:   fmt.Sprintf("unsupported struct field kind %s", dst.Kind()),
		}
	}
}

func (s *Snapshot) decodeStruct(segs []string, dst reflect.Value, fctx fieldDecodeCtx) error {
	meta := getStructMeta(dst.Type(), fctx.tagName)
	for _, f := range meta.fields {
		fv := dst.FieldByIndex(f.index)
		var childSegs []string
		if f.anonymous {
			childSegs = segs
		} else {
			fSegs := splitPathSegments(f.name)
			childSegs = make([]string, 0, len(segs)+len(fSegs))
			childSegs = append(childSegs, segs...)
			childSegs = append(childSegs, fSegs...)
		}
		childCtx := fieldDecodeCtx{
			tagName:     fctx.tagName,
			envOverride: f.envOverride,
			required:    f.required,
			sensitive:   fctx.sensitive || f.sensitive,
			hasDefault:  f.hasDefault,
			defaultVal:  f.defaultVal,
			usedFlats:   fctx.usedFlats,
		}
		if err := s.decodeValue(childSegs, fv, childCtx); err != nil {
			return err
		}
	}
	return nil
}

func (s *Snapshot) decodeSlice(segs []string, dst reflect.Value, fctx fieldDecodeCtx) error {
	dotPath := joinCanonicalPath(segs)
	e, ok := s.resolveDecodeEntry(segs, fctx.envOverride)
	if ok {
		fctx.usedFlats[e.flatKey] = true
	}
	if (!ok || e.kind == KindNull || (e.kind == KindString && e.str == "")) && fctx.hasDefault {
		e = entry{kind: KindString, str: fctx.defaultVal}
		ok = true
	}
	if !ok {
		if fctx.required {
			return &DecodeError{FieldPath: dotPath, Code: ErrCodeMissing, Message: "required slice field is missing"}
		}
		return nil
	}
	if e.kind == KindNull {
		if fctx.required {
			return &DecodeError{FieldPath: dotPath, Code: ErrCodeNull, Message: "required slice field is null"}
		}
		dst.Set(reflect.Zero(dst.Type()))
		return nil
	}

	var items []entry
	if e.kind == KindSlice {
		items = e.sliceVal
	} else if e.kind == KindString {
		if strings.TrimSpace(e.str) == "" {
			if fctx.required {
				return &DecodeError{FieldPath: dotPath, Code: ErrCodeMissing, Message: "required slice field is empty"}
			}
			dst.Set(reflect.MakeSlice(dst.Type(), 0, 0))
			return nil
		}
		rawParts := strings.Split(e.str, ",")
		items = make([]entry, 0, len(rawParts))
		for _, p := range rawParts {
			trimmed := strings.TrimSpace(p)
			if trimmed != "" {
				items = append(items, entry{kind: KindString, str: trimmed, sensitive: e.sensitive})
			}
		}
	} else {
		return &DecodeError{FieldPath: dotPath, Code: ErrCodeInvalidType, Message: "expected slice or comma-separated string"}
	}

	if fctx.required && len(items) == 0 {
		return &DecodeError{FieldPath: dotPath, Code: ErrCodeMissing, Message: "required slice field is empty"}
	}

	elemType := dst.Type().Elem()
	sliceVal := reflect.MakeSlice(dst.Type(), len(items), len(items))
	for i, item := range items {
		elemPath := fmt.Sprintf("%s[%d]", dotPath, i)
		if err := decodeDetachedEntry(elemPath, item, sliceVal.Index(i), fctx.tagName, fctx.sensitive || e.sensitive); err != nil {
			return err
		}
		_ = elemType
	}
	dst.Set(sliceVal)
	return nil
}

func decodeDetachedEntry(elemPath string, item entry, dst reflect.Value, tagName string, sens bool) error {
	if dst.Kind() == reflect.Pointer {
		if item.kind == KindNull {
			dst.Set(reflect.Zero(dst.Type()))
			return nil
		}
		ptr := reflect.New(dst.Type().Elem())
		if err := decodeDetachedEntry(elemPath, item, ptr.Elem(), tagName, sens); err != nil {
			return err
		}
		dst.Set(ptr)
		return nil
	}

	if item.kind == KindMap && dst.Kind() == reflect.Struct && !isScalarStructType(dst.Type()) {
		subSnap := snapshotFromMapEntry(item)
		return subSnap.UnmarshalKey("", dst.Addr().Interface(), WithTagName(tagName))
	}

	miniSnap := &Snapshot{
		flat:       map[string]entry{"VAL": item},
		paths:      map[string]entry{"val": item},
		root:       map[string]entry{"val": item},
		flatToPath: map[string]string{"VAL": "val"},
	}
	err := miniSnap.decodeValue([]string{"val"}, dst, fieldDecodeCtx{
		tagName:   tagName,
		sensitive: sens || item.sensitive,
		usedFlats: make(map[string]bool),
	})
	if err != nil {
		if de, ok := err.(*DecodeError); ok {
			return &DecodeError{FieldPath: elemPath, Code: de.Code, Message: de.Message, Cause: de.Cause}
		}
		return err
	}
	return nil
}

func snapshotFromMapEntry(mapItem entry) *Snapshot {
	st := newBuildState(LoadOptions{})
	for k, child := range mapItem.mapVal {
		_ = st.putKey(mapItem.source, k, entryToRawPreservingSecrets(child), child.sensitive)
	}
	return st.freeze(1)
}

func entryToRawPreservingSecrets(e entry) any {
	switch e.kind {
	case KindNull, KindMissing:
		return nil
	case KindBool:
		return e.boolVal
	case KindInt:
		return e.intVal
	case KindFloat:
		return e.floatVal
	case KindSlice:
		out := make([]any, len(e.sliceVal))
		for i, it := range e.sliceVal {
			out[i] = entryToRawPreservingSecrets(it)
		}
		return out
	case KindMap:
		out := make(map[string]any, len(e.mapVal))
		for k, it := range e.mapVal {
			out[k] = entryToRawPreservingSecrets(it)
		}
		return out
	default:
		if e.sensitive {
			return NewSecret(e.str)
		}
		return e.str
	}
}

func (s *Snapshot) decodeMap(segs []string, dst reflect.Value, fctx fieldDecodeCtx) error {
	dotPath := joinCanonicalPath(segs)
	if dst.Type().Key().Kind() != reflect.String {
		return &DecodeError{FieldPath: dotPath, Code: ErrCodeDecodeTarget, Message: "only map[string]T is supported"}
	}

	cur := s.root
	for _, seg := range segs {
		next, ok := cur[seg]
		if !ok {
			if fctx.required {
				return &DecodeError{FieldPath: dotPath, Code: ErrCodeMissing, Message: "required map field is missing"}
			}
			return nil
		}
		if next.kind == KindNull {
			fctx.usedFlats[next.flatKey] = true
			if fctx.required {
				return &DecodeError{FieldPath: dotPath, Code: ErrCodeNull, Message: "required map field is null"}
			}
			dst.Set(reflect.Zero(dst.Type()))
			return nil
		}
		if next.kind != KindMap {
			return &DecodeError{FieldPath: dotPath, Code: ErrCodeInvalidType, Message: "expected nested map object"}
		}
		cur = next.mapVal
	}

	if len(cur) == 0 {
		if fctx.required {
			return &DecodeError{FieldPath: dotPath, Code: ErrCodeMissing, Message: "required map field is empty"}
		}
		return nil
	}

	outMap := reflect.MakeMapWithSize(dst.Type(), len(cur))
	valType := dst.Type().Elem()
	for k, child := range cur {
		childSegs := make([]string, 0, len(segs)+1)
		childSegs = append(childSegs, segs...)
		childSegs = append(childSegs, k)
		elem := reflect.New(valType).Elem()
		if err := s.decodeValue(childSegs, elem, fieldDecodeCtx{
			tagName:   fctx.tagName,
			sensitive: fctx.sensitive || child.sensitive,
			usedFlats: fctx.usedFlats,
		}); err != nil {
			return err
		}
		outMap.SetMapIndex(reflect.ValueOf(k), elem)
	}
	dst.Set(outMap)
	return nil
}

func (s *Snapshot) resolveDecodeEntry(segs []string, envOverride string) (entry, bool) {
	var best entry
	found := false

	if envOverride != "" {
		if e, ok := s.lookupEntry(envOverride); ok {
			best = e
			found = true
		}
	}
	if len(segs) > 0 {
		dotPath := joinCanonicalPath(segs)
		if e, ok := s.paths[dotPath]; ok {
			if !found || e.seq >= best.seq {
				best = e
				found = true
			}
		}
		flatKey := segmentsToFlatKey(segs)
		if s.envMapper != nil {
			if mapped := normalizeFlatKey(s.envMapper(dotPath)); mapped != "" {
				flatKey = mapped
			}
		}
		if e, ok := s.flat[flatKey]; ok {
			if !found || e.seq >= best.seq {
				best = e
				found = true
			}
		}
	}
	return best, found
}

func (s *Snapshot) hasAnyUnderPrefix(segs []string) bool {
	if len(segs) == 0 {
		return len(s.flat) > 0
	}
	dotPrefix := joinCanonicalPath(segs) + "."
	flatPrefix := segmentsToFlatKey(segs) + "_"
	for p := range s.paths {
		if strings.HasPrefix(p, dotPrefix) {
			return true
		}
	}
	for k := range s.flat {
		if strings.HasPrefix(k, flatPrefix) {
			return true
		}
	}
	return false
}

func (s *Snapshot) findUnusedKeys(segs []string, usedFlats map[string]bool) []string {
	var unused []string
	if len(segs) == 0 {
		for k := range s.flat {
			if !usedFlats[k] {
				unused = append(unused, k)
			}
		}
	} else {
		dotPrefix := joinCanonicalPath(segs) + "."
		flatPrefix := segmentsToFlatKey(segs) + "_"
		for k, e := range s.flat {
			if usedFlats[k] {
				continue
			}
			if strings.HasPrefix(e.dotPath, dotPrefix) || strings.HasPrefix(k, flatPrefix) {
				unused = append(unused, k)
			}
		}
	}
	sort.Strings(unused)
	return unused
}

func resolveScalarCandidate(e entry, ok bool, fctx fieldDecodeCtx) (string, bool, bool, error) {
	if ok && e.kind == KindNull {
		if fctx.hasDefault {
			return fctx.defaultVal, true, false, nil
		}
		return "", true, true, nil
	}
	if ok && (e.kind == KindMap || e.kind == KindSlice) {
		return "", false, false, fmt.Errorf("cannot decode %s into scalar", e.kind)
	}
	if ok && e.str != "" {
		return e.str, true, false, nil
	}
	if fctx.hasDefault {
		return fctx.defaultVal, true, false, nil
	}
	if ok {
		return e.str, true, false, nil
	}
	return "", false, false, nil
}

func isScalarStructType(t reflect.Type) bool {
	if t == secretValueType || t == timeType {
		return true
	}
	if t.Implements(textUnmarshalerType) || reflect.PointerTo(t).Implements(textUnmarshalerType) {
		return true
	}
	return false
}

func getStructMeta(t reflect.Type, tagName string) *structMeta {
	if tagName == "" {
		tagName = "config"
	}
	ck := metaCacheKey{typ: t, tagName: tagName}
	if cached, ok := structMetaCache.Load(ck); ok {
		return cached.(*structMeta)
	}

	meta := &structMeta{}
	numField := t.NumField()
	for i := 0; i < numField; i++ {
		sf := t.Field(i)
		if sf.PkgPath != "" && !sf.Anonymous {
			continue
		}
		rawTag, hasConfigTag := sf.Tag.Lookup(tagName)
		if rawTag == "-" {
			continue
		}

		fm := structFieldMeta{
			index: sf.Index,
			typ:   sf.Type,
		}
		if hasConfigTag {
			parts := splitStructTag(rawTag)
			if len(parts) > 0 && strings.TrimSpace(parts[0]) != "" {
				fm.name = strings.ToLower(strings.TrimSpace(parts[0]))
			}
			for _, opt := range parts[1:] {
				opt = strings.TrimSpace(opt)
				switch {
				case opt == "required":
					fm.required = true
				case opt == "sensitive":
					fm.sensitive = true
				case opt == "squash":
					fm.anonymous = true
				case strings.HasPrefix(opt, "default="):
					fm.hasDefault = true
					fm.defaultVal = opt[len("default="):]
				case strings.HasPrefix(opt, "env="):
					fm.envOverride = strings.TrimSpace(opt[len("env="):])
				}
			}
		} else if jsonTag, hasJSON := sf.Tag.Lookup("json"); hasJSON && jsonTag != "-" {
			jParts := strings.Split(jsonTag, ",")
			if strings.TrimSpace(jParts[0]) != "" {
				fm.name = strings.ToLower(strings.TrimSpace(jParts[0]))
			}
		}

		if sf.Anonymous && fm.name == "" && sf.Type.Kind() == reflect.Struct && !isScalarStructType(sf.Type) {
			fm.anonymous = true
		}
		if fm.name == "" && !fm.anonymous {
			fm.name = camelToSnake(sf.Name)
		}
		if IsSensitiveKey(fm.name) || IsSensitiveKey(sf.Name) {
			fm.sensitive = true
		}
		meta.fields = append(meta.fields, fm)
	}

	actual, _ := structMetaCache.LoadOrStore(ck, meta)
	return actual.(*structMeta)
}

// splitStructTag splits a struct tag on commas while allowing `\,` escaped commas inside default= values.
func splitStructTag(tag string) []string {
	if !strings.Contains(tag, `\,`) {
		return strings.Split(tag, ",")
	}
	var out []string
	var cur strings.Builder
	for i := 0; i < len(tag); i++ {
		if tag[i] == '\\' && i+1 < len(tag) && tag[i+1] == ',' {
			cur.WriteByte(',')
			i++
			continue
		}
		if tag[i] == ',' {
			out = append(out, cur.String())
			cur.Reset()
			continue
		}
		cur.WriteByte(tag[i])
	}
	out = append(out, cur.String())
	return out
}

func camelToSnake(s string) string {
	if s == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(s) + 4)
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			if i > 0 {
				prevLower := s[i-1] >= 'a' && s[i-1] <= 'z'
				prevDigit := s[i-1] >= '0' && s[i-1] <= '9'
				nextLower := i+1 < len(s) && s[i+1] >= 'a' && s[i+1] <= 'z'
				if prevLower || prevDigit || nextLower {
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

// parseIntCheck helper ensures strconv imported symbols are utilized cleanly
var _ = strconv.IntSize
