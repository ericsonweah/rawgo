package config

import (
	"fmt"
	"log/slog"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"
)

// ValueKind represents the underlying kind of a configuration value.
type ValueKind uint8

const (
	KindMissing ValueKind = iota
	KindNull
	KindString
	KindBool
	KindInt
	KindFloat
	KindSlice
	KindMap
)

func (k ValueKind) String() string {
	switch k {
	case KindMissing:
		return "missing"
	case KindNull:
		return "null"
	case KindString:
		return "string"
	case KindBool:
		return "bool"
	case KindInt:
		return "int"
	case KindFloat:
		return "float"
	case KindSlice:
		return "slice"
	case KindMap:
		return "map"
	default:
		return "unknown"
	}
}

// MapMergeStrategy controls how nested maps from later sources merge onto earlier maps.
type MapMergeStrategy uint8

const (
	// MapMergeDeep recursively merges nested keys from higher-precedence sources (default).
	MapMergeDeep MapMergeStrategy = iota
	// MapMergeReplace replaces an entire nested map when overridden by a later structured source.
	MapMergeReplace
)

// SliceMergeStrategy controls how slices/arrays from later sources merge onto earlier slices.
type SliceMergeStrategy uint8

const (
	// SliceReplace replaces earlier slice values with the overriding slice (default).
	SliceReplace SliceMergeStrategy = iota
	// SliceAppend appends elements from the overriding slice onto the existing slice.
	SliceAppend
)

type entry struct {
	kind      ValueKind
	str       string
	intVal    int64
	floatVal  float64
	boolVal   bool
	sliceVal  []entry
	mapVal    map[string]entry
	sensitive bool
	source    string
	dotPath   string
	flatKey   string
	seq       uint64
}

func (e entry) clone() entry {
	cp := e
	if e.sliceVal != nil {
		cp.sliceVal = make([]entry, len(e.sliceVal))
		for i := range e.sliceVal {
			cp.sliceVal[i] = e.sliceVal[i].clone()
		}
	}
	if e.mapVal != nil {
		cp.mapVal = make(map[string]entry, len(e.mapVal))
		for k, v := range e.mapVal {
			cp.mapVal[k] = v.clone()
		}
	}
	return cp
}

// Value represents an inspected configuration entry with explicit kind, nullability,
// provenance, and automatic secret redaction in String/LogValue formatting.
type Value struct {
	e entry
}

// Kind returns the value's ValueKind (KindMissing, KindNull, KindString, KindInt, etc.).
func (v Value) Kind() ValueKind { return v.e.kind }

// IsNull reports whether the entry was explicitly set to null.
func (v Value) IsNull() bool { return v.e.kind == KindNull }

// IsMissing reports whether the entry does not exist.
func (v Value) IsMissing() bool { return v.e.kind == KindMissing }

// IsSensitive reports whether the entry is marked sensitive.
func (v Value) IsSensitive() bool { return v.e.sensitive }

// Source returns the name of the source layer that produced this value.
func (v Value) Source() string { return v.e.source }

// Path returns the canonical dot-delimited path for this entry.
func (v Value) Path() string { return v.e.dotPath }

// String implements fmt.Stringer. Sensitive non-empty values always emit RedactedMask.
func (v Value) String() string {
	if v.e.kind == KindMissing || v.e.kind == KindNull {
		return ""
	}
	if v.e.sensitive {
		if v.e.str == "" && len(v.e.sliceVal) == 0 && len(v.e.mapVal) == 0 {
			return ""
		}
		return RedactedMask
	}
	return v.e.str
}

// ExposeRawString returns the unredacted string representation for authorized callers.
func (v Value) ExposeRawString() string {
	return v.e.str
}

// LogValue implements slog.LogValuer with automatic redaction.
func (v Value) LogValue() slog.Value {
	return slog.StringValue(v.String())
}

// Raw returns a detached Go value representation (nil, string, bool, int64, float64,
// []any, or map[string]any). Sensitive leaf values are wrapped in SecretValue so
// accidental logging of Raw() never leaks secrets.
func (v Value) Raw() any {
	return entryToSafeRaw(v.e, v.e.sensitive)
}

func entryToSafeRaw(e entry, parentSens bool) any {
	sens := e.sensitive || parentSens
	switch e.kind {
	case KindMissing, KindNull:
		return nil
	case KindString:
		if sens {
			return NewSecret(e.str)
		}
		return e.str
	case KindBool:
		return e.boolVal
	case KindInt:
		if sens {
			return NewSecret(e.str)
		}
		return e.intVal
	case KindFloat:
		if sens {
			return NewSecret(e.str)
		}
		return e.floatVal
	case KindSlice:
		out := make([]any, len(e.sliceVal))
		for i, item := range e.sliceVal {
			out[i] = entryToSafeRaw(item, sens)
		}
		return out
	case KindMap:
		out := make(map[string]any, len(e.mapVal))
		for k, item := range e.mapVal {
			out[k] = entryToSafeRaw(item, sens)
		}
		return out
	default:
		return nil
	}
}

// Snapshot is an immutable, point-in-time, lock-free view of resolved configuration.
// Concurrent goroutines can read from a Snapshot with zero lock contention and
// guaranteed consistency across multi-key lookups.
type Snapshot struct {
	version           uint64
	loadedAt          time.Time
	flat              map[string]entry
	paths             map[string]entry
	root              map[string]entry
	flatToPath        map[string]string
	envMapper         EnvKeyMapper
	hasAmbiguousPaths bool
}

func newEmptySnapshot(version uint64) *Snapshot {
	return &Snapshot{
		version:    version,
		loadedAt:   time.Now().UTC(),
		flat:       make(map[string]entry),
		paths:      make(map[string]entry),
		root:       make(map[string]entry),
		flatToPath: make(map[string]string),
	}
}

// Version returns the monotonically increasing generation number of this snapshot.
func (s *Snapshot) Version() uint64 {
	if s == nil {
		return 0
	}
	return s.version
}

// LoadedAt returns the UTC timestamp when this snapshot was constructed.
func (s *Snapshot) LoadedAt() time.Time {
	if s == nil {
		return time.Time{}
	}
	return s.loadedAt
}

// Len returns the number of leaf configuration keys stored in the snapshot.
func (s *Snapshot) Len() int {
	if s == nil {
		return 0
	}
	return len(s.flat)
}

// Keys returns all canonical flat keys in sorted order.
func (s *Snapshot) Keys() []string {
	if s == nil || len(s.flat) == 0 {
		return nil
	}
	out := make([]string, 0, len(s.flat))
	for k := range s.flat {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Paths returns all canonical hierarchical dot-paths in sorted order.
func (s *Snapshot) Paths() []string {
	if s == nil || len(s.paths) == 0 {
		return nil
	}
	out := make([]string, 0, len(s.paths))
	for p := range s.paths {
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}

// Children returns the sorted immediate child segment names under the given
// hierarchical namespace prefix (or top-level namespaces if prefix is empty).
func (s *Snapshot) Children(prefix string) []string {
	if s == nil {
		return nil
	}
	segs := splitPathSegments(prefix)
	cur := s.root
	for _, seg := range segs {
		next, ok := cur[seg]
		if !ok || next.kind != KindMap {
			return nil
		}
		cur = next.mapVal
	}
	if len(cur) == 0 {
		return nil
	}
	out := make([]string, 0, len(cur))
	for k := range cur {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func (s *Snapshot) lookupEntry(key string) (entry, bool) {
	if s == nil || len(s.flat) == 0 || key == "" {
		return entry{}, false
	}
	if isCanonicalFlatKey(key) {
		e, ok := s.flat[key]
		return e, ok
	}
	// If the snapshot contains ambiguous underscore-vs-dot paths (e.g. "a_b.c" and "a.b_c")
	// and caller passed a dot-path, disambiguate via s.paths first.
	if s.hasAmbiguousPaths && strings.IndexByte(key, '.') >= 0 {
		segs := splitPathSegments(key)
		dotPath := joinCanonicalPath(segs)
		if e, ok := s.paths[dotPath]; ok {
			return e, true
		}
	}
	var buf [128]byte
	if n, ok := formatFlatKeyStack(key, &buf); ok {
		if n == 0 {
			return entry{}, false
		}
		// Zero-allocation stack byte-slice map lookup optimized by Go's compiler.
		e, exists := s.flat[string(buf[:n])]
		if exists {
			return e, true
		}
		if s.envMapper != nil {
			mapped := s.envMapper(key)
			if mapped != "" {
				if e2, ok2 := s.flat[normalizeFlatKey(mapped)]; ok2 {
					return e2, true
				}
			}
		}
		return entry{}, false
	}
	norm := normalizeFlatKey(key)
	if norm == "" {
		return entry{}, false
	}
	e, ok := s.flat[norm]
	return e, ok
}

// Has reports whether key exists in the snapshot (including empty strings and explicit null).
func (s *Snapshot) Has(key string) bool {
	_, ok := s.lookupEntry(key)
	return ok
}

// IsNull reports whether key was explicitly set to null.
func (s *Snapshot) IsNull(key string) bool {
	e, ok := s.lookupEntry(key)
	return ok && e.kind == KindNull
}

// IsSensitive reports whether key is marked sensitive.
func (s *Snapshot) IsSensitive(key string) bool {
	e, ok := s.lookupEntry(key)
	if ok {
		return e.sensitive
	}
	return IsSensitiveKey(key)
}

// Lookup returns the structured Value for key and whether the key exists in the snapshot.
func (s *Snapshot) Lookup(key string) (Value, bool) {
	e, ok := s.lookupEntry(key)
	if !ok {
		return Value{}, false
	}
	return Value{e: e}, true
}

// Get retrieves the raw string value for key and reports whether it was present and non-empty.
func (s *Snapshot) Get(key string) (string, bool) {
	e, ok := s.lookupEntry(key)
	if !ok || e.kind == KindNull || e.kind == KindMap || e.str == "" {
		return "", false
	}
	return e.str, true
}

// String returns the string value for key, or fallback if unset, null, or empty.
func (s *Snapshot) String(key, fallback string) string {
	if v, ok := s.Get(key); ok {
		return v
	}
	return fallback
}

// RequireString returns the non-empty string value for key or a structured *AccessError.
func (s *Snapshot) RequireString(key string) (string, error) {
	e, ok := s.lookupEntry(key)
	if !ok {
		return "", &AccessError{Key: normalizeFlatKey(key), Code: ErrCodeMissing, ExpectedType: "string"}
	}
	if e.kind == KindNull {
		return "", &AccessError{Key: e.flatKey, Code: ErrCodeNull, ExpectedType: "string", Sensitive: e.sensitive}
	}
	if e.kind == KindMap || e.kind == KindSlice {
		return "", &AccessError{Key: e.flatKey, Code: ErrCodeInvalidType, ExpectedType: "string", Sensitive: e.sensitive, Detail: "got " + e.kind.String()}
	}
	if e.str == "" {
		return "", &AccessError{Key: e.flatKey, Code: ErrCodeMissing, ExpectedType: "string", Sensitive: e.sensitive}
	}
	return e.str, nil
}

// Secret returns a SecretValue wrapper for key from the immutable snapshot.
func (s *Snapshot) Secret(key string) SecretValue {
	v, _ := s.Get(key)
	return SecretValue{raw: v}
}

// RequireSecret returns a non-empty SecretValue for key or a structured *AccessError.
func (s *Snapshot) RequireSecret(key string) (SecretValue, error) {
	v, err := s.RequireString(key)
	if err != nil {
		return SecretValue{}, err
	}
	return SecretValue{raw: v}, nil
}

// Int parses the value for key as an int, returning fallback if unset or null.
func (s *Snapshot) Int(key string, fallback int) (int, error) {
	e, ok := s.lookupEntry(key)
	if !ok || e.kind == KindNull || (e.kind == KindString && e.str == "") {
		return fallback, nil
	}
	n, err := parseEntryInt64(e, strconv.IntSize)
	if err != nil {
		return fallback, &AccessError{Key: e.flatKey, Code: ErrCodeInvalidType, ExpectedType: "int", Sensitive: e.sensitive, Cause: err}
	}
	return int(n), nil
}

// RequireInt returns the int value for key or a structured *AccessError if missing, null, or invalid.
func (s *Snapshot) RequireInt(key string) (int, error) {
	e, ok := s.lookupEntry(key)
	if !ok || (e.kind == KindString && e.str == "") {
		return 0, &AccessError{Key: normalizeFlatKey(key), Code: ErrCodeMissing, ExpectedType: "int"}
	}
	if e.kind == KindNull {
		return 0, &AccessError{Key: e.flatKey, Code: ErrCodeNull, ExpectedType: "int", Sensitive: e.sensitive}
	}
	n, err := parseEntryInt64(e, strconv.IntSize)
	if err != nil {
		return 0, &AccessError{Key: e.flatKey, Code: ErrCodeInvalidType, ExpectedType: "int", Sensitive: e.sensitive, Cause: err}
	}
	return int(n), nil
}

// Int64 parses the value for key as an int64, returning fallback if unset or null.
func (s *Snapshot) Int64(key string, fallback int64) (int64, error) {
	e, ok := s.lookupEntry(key)
	if !ok || e.kind == KindNull || (e.kind == KindString && e.str == "") {
		return fallback, nil
	}
	n, err := parseEntryInt64(e, 64)
	if err != nil {
		return fallback, &AccessError{Key: e.flatKey, Code: ErrCodeInvalidType, ExpectedType: "int64", Sensitive: e.sensitive, Cause: err}
	}
	return n, nil
}

// RequireInt64 returns the int64 value for key or a structured *AccessError.
func (s *Snapshot) RequireInt64(key string) (int64, error) {
	e, ok := s.lookupEntry(key)
	if !ok || (e.kind == KindString && e.str == "") {
		return 0, &AccessError{Key: normalizeFlatKey(key), Code: ErrCodeMissing, ExpectedType: "int64"}
	}
	if e.kind == KindNull {
		return 0, &AccessError{Key: e.flatKey, Code: ErrCodeNull, ExpectedType: "int64", Sensitive: e.sensitive}
	}
	n, err := parseEntryInt64(e, 64)
	if err != nil {
		return 0, &AccessError{Key: e.flatKey, Code: ErrCodeInvalidType, ExpectedType: "int64", Sensitive: e.sensitive, Cause: err}
	}
	return n, nil
}

// Uint64 parses the value for key as a uint64, returning fallback if unset or null.
func (s *Snapshot) Uint64(key string, fallback uint64) (uint64, error) {
	e, ok := s.lookupEntry(key)
	if !ok || e.kind == KindNull || (e.kind == KindString && e.str == "") {
		return fallback, nil
	}
	u, err := parseEntryUint64(e, 64)
	if err != nil {
		return fallback, &AccessError{Key: e.flatKey, Code: ErrCodeInvalidType, ExpectedType: "uint64", Sensitive: e.sensitive, Cause: err}
	}
	return u, nil
}

// RequireUint64 returns the uint64 value for key or a structured *AccessError.
func (s *Snapshot) RequireUint64(key string) (uint64, error) {
	e, ok := s.lookupEntry(key)
	if !ok || (e.kind == KindString && e.str == "") {
		return 0, &AccessError{Key: normalizeFlatKey(key), Code: ErrCodeMissing, ExpectedType: "uint64"}
	}
	if e.kind == KindNull {
		return 0, &AccessError{Key: e.flatKey, Code: ErrCodeNull, ExpectedType: "uint64", Sensitive: e.sensitive}
	}
	u, err := parseEntryUint64(e, 64)
	if err != nil {
		return 0, &AccessError{Key: e.flatKey, Code: ErrCodeInvalidType, ExpectedType: "uint64", Sensitive: e.sensitive, Cause: err}
	}
	return u, nil
}

// Float64 parses the value for key as a finite float64, returning fallback if unset or null.
func (s *Snapshot) Float64(key string, fallback float64) (float64, error) {
	e, ok := s.lookupEntry(key)
	if !ok || e.kind == KindNull || (e.kind == KindString && e.str == "") {
		return fallback, nil
	}
	f, err := parseEntryFloat64(e, 64)
	if err != nil {
		return fallback, &AccessError{Key: e.flatKey, Code: ErrCodeInvalidType, ExpectedType: "float64", Sensitive: e.sensitive, Cause: err}
	}
	return f, nil
}

// RequireFloat64 returns the finite float64 value for key or a structured *AccessError.
func (s *Snapshot) RequireFloat64(key string) (float64, error) {
	e, ok := s.lookupEntry(key)
	if !ok || (e.kind == KindString && e.str == "") {
		return 0, &AccessError{Key: normalizeFlatKey(key), Code: ErrCodeMissing, ExpectedType: "float64"}
	}
	if e.kind == KindNull {
		return 0, &AccessError{Key: e.flatKey, Code: ErrCodeNull, ExpectedType: "float64", Sensitive: e.sensitive}
	}
	f, err := parseEntryFloat64(e, 64)
	if err != nil {
		return 0, &AccessError{Key: e.flatKey, Code: ErrCodeInvalidType, ExpectedType: "float64", Sensitive: e.sensitive, Cause: err}
	}
	return f, nil
}

// Bool parses the value for key as a boolean, returning fallback if unset or null.
func (s *Snapshot) Bool(key string, fallback bool) (bool, error) {
	e, ok := s.lookupEntry(key)
	if !ok || e.kind == KindNull || (e.kind == KindString && e.str == "") {
		return fallback, nil
	}
	b, err := parseEntryBool(e)
	if err != nil {
		return fallback, &AccessError{Key: e.flatKey, Code: ErrCodeInvalidType, ExpectedType: "bool", Sensitive: e.sensitive, Cause: err}
	}
	return b, nil
}

// RequireBool returns the bool value for key or a structured *AccessError.
func (s *Snapshot) RequireBool(key string) (bool, error) {
	e, ok := s.lookupEntry(key)
	if !ok || (e.kind == KindString && e.str == "") {
		return false, &AccessError{Key: normalizeFlatKey(key), Code: ErrCodeMissing, ExpectedType: "bool"}
	}
	if e.kind == KindNull {
		return false, &AccessError{Key: e.flatKey, Code: ErrCodeNull, ExpectedType: "bool", Sensitive: e.sensitive}
	}
	b, err := parseEntryBool(e)
	if err != nil {
		return false, &AccessError{Key: e.flatKey, Code: ErrCodeInvalidType, ExpectedType: "bool", Sensitive: e.sensitive, Cause: err}
	}
	return b, nil
}

// Duration parses the value for key as a time.Duration, returning fallback if unset or null.
func (s *Snapshot) Duration(key string, fallback time.Duration) (time.Duration, error) {
	e, ok := s.lookupEntry(key)
	if !ok || e.kind == KindNull || (e.kind == KindString && e.str == "") {
		return fallback, nil
	}
	d, err := parseEntryDuration(e)
	if err != nil {
		return fallback, &AccessError{Key: e.flatKey, Code: ErrCodeInvalidType, ExpectedType: "duration", Sensitive: e.sensitive, Cause: err}
	}
	return d, nil
}

// RequireDuration returns the time.Duration value for key or a structured *AccessError.
func (s *Snapshot) RequireDuration(key string) (time.Duration, error) {
	e, ok := s.lookupEntry(key)
	if !ok || (e.kind == KindString && e.str == "") {
		return 0, &AccessError{Key: normalizeFlatKey(key), Code: ErrCodeMissing, ExpectedType: "duration"}
	}
	if e.kind == KindNull {
		return 0, &AccessError{Key: e.flatKey, Code: ErrCodeNull, ExpectedType: "duration", Sensitive: e.sensitive}
	}
	d, err := parseEntryDuration(e)
	if err != nil {
		return 0, &AccessError{Key: e.flatKey, Code: ErrCodeInvalidType, ExpectedType: "duration", Sensitive: e.sensitive, Cause: err}
	}
	return d, nil
}

// Strings returns a string slice for key. If the underlying entry was loaded as a
// structured array (e.g. JSON ["a,b", "c"]) and sep is "" or ",", element boundaries
// are preserved verbatim without corrupting embedded commas. Otherwise, raw strings
// are split on sep (default ",") with empty items trimmed.
func (s *Snapshot) Strings(key, sep string) []string {
	e, ok := s.lookupEntry(key)
	if !ok || e.kind == KindNull {
		return nil
	}
	if e.kind == KindSlice && (sep == "" || sep == ",") {
		out := make([]string, 0, len(e.sliceVal))
		for _, item := range e.sliceVal {
			if item.kind == KindNull {
				continue
			}
			trimmed := strings.TrimSpace(item.str)
			if trimmed != "" {
				out = append(out, trimmed)
			}
		}
		return out
	}
	if e.str == "" {
		return nil
	}
	if sep == "" {
		sep = ","
	}
	rawParts := strings.Split(e.str, sep)
	out := make([]string, 0, len(rawParts))
	for _, p := range rawParts {
		trimmed := strings.TrimSpace(p)
		if trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

// StringSlice returns a slice of strings for key, preserving structured array boundaries
// (including empty strings inside JSON arrays) or splitting comma-delimited strings.
func (s *Snapshot) StringSlice(key string) ([]string, error) {
	e, ok := s.lookupEntry(key)
	if !ok || e.kind == KindNull {
		return nil, nil
	}
	if e.kind == KindSlice {
		out := make([]string, len(e.sliceVal))
		for i, item := range e.sliceVal {
			if item.kind == KindMap || item.kind == KindSlice {
				return nil, &AccessError{Key: e.flatKey, Code: ErrCodeInvalidType, ExpectedType: "[]string", Sensitive: e.sensitive}
			}
			out[i] = item.str
		}
		return out, nil
	}
	if e.kind == KindString {
		return s.Strings(key, ","), nil
	}
	return nil, &AccessError{Key: e.flatKey, Code: ErrCodeInvalidType, ExpectedType: "[]string", Sensitive: e.sensitive}
}

// IntSlice returns a slice of ints for key from either a structured array or comma-separated string.
func (s *Snapshot) IntSlice(key string) ([]int, error) {
	e, ok := s.lookupEntry(key)
	if !ok || e.kind == KindNull {
		return nil, nil
	}
	if e.kind == KindSlice {
		out := make([]int, len(e.sliceVal))
		for i, item := range e.sliceVal {
			n, err := parseEntryInt64(item, strconv.IntSize)
			if err != nil {
				return nil, &AccessError{Key: e.flatKey, Code: ErrCodeInvalidType, ExpectedType: "[]int", Sensitive: e.sensitive, Cause: err}
			}
			out[i] = int(n)
		}
		return out, nil
	}
	if e.kind == KindString {
		parts := s.Strings(key, ",")
		out := make([]int, len(parts))
		for i, p := range parts {
			n, err := strconv.Atoi(p)
			if err != nil {
				return nil, &AccessError{Key: e.flatKey, Code: ErrCodeInvalidType, ExpectedType: "[]int", Sensitive: e.sensitive, Cause: err}
			}
			out[i] = n
		}
		return out, nil
	}
	return nil, &AccessError{Key: e.flatKey, Code: ErrCodeInvalidType, ExpectedType: "[]int", Sensitive: e.sensitive}
}

// Float64Slice returns a slice of float64s for key.
func (s *Snapshot) Float64Slice(key string) ([]float64, error) {
	e, ok := s.lookupEntry(key)
	if !ok || e.kind == KindNull {
		return nil, nil
	}
	if e.kind == KindSlice {
		out := make([]float64, len(e.sliceVal))
		for i, item := range e.sliceVal {
			f, err := parseEntryFloat64(item, 64)
			if err != nil {
				return nil, &AccessError{Key: e.flatKey, Code: ErrCodeInvalidType, ExpectedType: "[]float64", Sensitive: e.sensitive, Cause: err}
			}
			out[i] = f
		}
		return out, nil
	}
	if e.kind == KindString {
		parts := s.Strings(key, ",")
		out := make([]float64, len(parts))
		for i, p := range parts {
			f, err := strconv.ParseFloat(p, 64)
			if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
				return nil, &AccessError{Key: e.flatKey, Code: ErrCodeInvalidType, ExpectedType: "[]float64", Sensitive: e.sensitive, Cause: err}
			}
			out[i] = f
		}
		return out, nil
	}
	return nil, &AccessError{Key: e.flatKey, Code: ErrCodeInvalidType, ExpectedType: "[]float64", Sensitive: e.sensitive}
}

// DurationSlice returns a slice of time.Duration values for key.
func (s *Snapshot) DurationSlice(key string) ([]time.Duration, error) {
	e, ok := s.lookupEntry(key)
	if !ok || e.kind == KindNull {
		return nil, nil
	}
	if e.kind == KindSlice {
		out := make([]time.Duration, len(e.sliceVal))
		for i, item := range e.sliceVal {
			d, err := parseEntryDuration(item)
			if err != nil {
				return nil, &AccessError{Key: e.flatKey, Code: ErrCodeInvalidType, ExpectedType: "[]duration", Sensitive: e.sensitive, Cause: err}
			}
			out[i] = d
		}
		return out, nil
	}
	if e.kind == KindString {
		parts := s.Strings(key, ",")
		out := make([]time.Duration, len(parts))
		for i, p := range parts {
			d, err := time.ParseDuration(p)
			if err != nil {
				return nil, &AccessError{Key: e.flatKey, Code: ErrCodeInvalidType, ExpectedType: "[]duration", Sensitive: e.sensitive, Cause: err}
			}
			out[i] = d
		}
		return out, nil
	}
	return nil, &AccessError{Key: e.flatKey, Code: ErrCodeInvalidType, ExpectedType: "[]duration", Sensitive: e.sensitive}
}

// StringMap returns a map of immediate child key -> string value under prefix.
func (s *Snapshot) StringMap(prefix string) (map[string]string, error) {
	if s == nil {
		return nil, nil
	}
	segs := splitPathSegments(prefix)
	cur := s.root
	for _, seg := range segs {
		next, ok := cur[seg]
		if !ok || next.kind == KindNull {
			return nil, nil
		}
		if next.kind != KindMap {
			return nil, &AccessError{Key: normalizeFlatKey(prefix), Code: ErrCodeInvalidType, ExpectedType: "map[string]string"}
		}
		cur = next.mapVal
	}
	out := make(map[string]string, len(cur))
	for k, item := range cur {
		if item.kind == KindMap || item.kind == KindSlice {
			return nil, &AccessError{Key: item.flatKey, Code: ErrCodeInvalidType, ExpectedType: "string", Sensitive: item.sensitive}
		}
		if item.kind == KindNull {
			out[k] = ""
			continue
		}
		out[k] = item.str
	}
	return out, nil
}

// RedactedSnapshot returns a map copy of all configuration values with sensitive
// non-empty entries replaced by RedactedMask.
func (s *Snapshot) RedactedSnapshot() map[string]string {
	if s == nil {
		return map[string]string{}
	}
	out := make(map[string]string, len(s.flat))
	for k, e := range s.flat {
		if e.kind == KindNull {
			continue
		}
		if e.sensitive {
			if e.str == "" {
				out[k] = ""
			} else {
				out[k] = RedactedMask
			}
		} else {
			out[k] = e.str
		}
	}
	return out
}

func parseEntryInt64(e entry, bitSize int) (int64, error) {
	switch e.kind {
	case KindInt:
		if bitSize == 32 && (e.intVal < math.MinInt32 || e.intVal > math.MaxInt32) {
			return 0, strconv.ErrRange
		}
		if bitSize == 16 && (e.intVal < math.MinInt16 || e.intVal > math.MaxInt16) {
			return 0, strconv.ErrRange
		}
		if bitSize == 8 && (e.intVal < math.MinInt8 || e.intVal > math.MaxInt8) {
			return 0, strconv.ErrRange
		}
		return e.intVal, nil
	case KindString:
		start, end := trimBoundsASCII(e.str)
		return strconv.ParseInt(e.str[start:end], 10, bitSize)
	default:
		return 0, fmt.Errorf("cannot convert %s to int", e.kind)
	}
}

func parseEntryUint64(e entry, bitSize int) (uint64, error) {
	switch e.kind {
	case KindInt:
		if e.intVal < 0 {
			return 0, strconv.ErrSyntax
		}
		u := uint64(e.intVal)
		if bitSize < 64 && u > (1<<bitSize)-1 {
			return 0, strconv.ErrRange
		}
		return u, nil
	case KindString:
		start, end := trimBoundsASCII(e.str)
		return strconv.ParseUint(e.str[start:end], 10, bitSize)
	default:
		return 0, fmt.Errorf("cannot convert %s to uint", e.kind)
	}
}

func parseEntryFloat64(e entry, bitSize int) (float64, error) {
	switch e.kind {
	case KindFloat:
		if math.IsNaN(e.floatVal) || math.IsInf(e.floatVal, 0) {
			return 0, strconv.ErrRange
		}
		if bitSize == 32 && math.Abs(e.floatVal) > math.MaxFloat32 {
			return 0, strconv.ErrRange
		}
		return e.floatVal, nil
	case KindInt:
		return float64(e.intVal), nil
	case KindString:
		start, end := trimBoundsASCII(e.str)
		f, err := strconv.ParseFloat(e.str[start:end], bitSize)
		if err != nil {
			return 0, err
		}
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return 0, strconv.ErrRange
		}
		return f, nil
	default:
		return 0, fmt.Errorf("cannot convert %s to float", e.kind)
	}
}

func parseEntryBool(e entry) (bool, error) {
	switch e.kind {
	case KindBool:
		return e.boolVal, nil
	case KindString:
		start, end := trimBoundsASCII(e.str)
		return strconv.ParseBool(e.str[start:end])
	default:
		return false, fmt.Errorf("cannot convert %s to bool", e.kind)
	}
}

func parseEntryDuration(e entry) (time.Duration, error) {
	if e.kind == KindString {
		start, end := trimBoundsASCII(e.str)
		return time.ParseDuration(e.str[start:end])
	}
	if e.kind == KindInt && e.intVal == 0 {
		return 0, nil
	}
	return 0, fmt.Errorf("cannot convert %s to duration", e.kind)
}
