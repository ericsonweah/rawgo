package helpers

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
)

// Pair holds a typed 2-tuple for Zip, Unzip, and sorted map entry inspection.
type Pair[A, B any] struct {
	First  A `json:"first"`
	Second B `json:"second"`
}

// SliceDiff holds the deterministic difference between two slices.
type SliceDiff[T any] struct {
	Added     []T `json:"added"`
	Removed   []T `json:"removed"`
	Unchanged []T `json:"unchanged"`
}

// ConversionError provides structured diagnostic context when a type conversion fails.
type ConversionError struct {
	SourceType string
	TargetType string
	Value      string
	Reason     string
}

func (e *ConversionError) Error() string {
	return fmt.Sprintf("helpers: cannot convert %s (%q) to %s: %s", e.SourceType, e.Value, e.TargetType, e.Reason)
}

// Ptr returns a pointer to a shallow copy of v.
func Ptr[T any](v T) *T {
	return &v
}

// ValOrZero dereferences p or returns the zero value of T if p is nil.
func ValOrZero[T any](p *T) T {
	if p == nil {
		var zero T
		return zero
	}
	return *p
}

// ValOr dereferences p or returns fallback if p is nil.
func ValOr[T any](p *T, fallback T) T {
	if p == nil {
		return fallback
	}
	return *p
}

// Coalesce returns the first non-zero value in vals, or the zero value of T if all are zero.
func Coalesce[T comparable](vals ...T) T {
	var zero T
	for _, v := range vals {
		if v != zero {
			return v
		}
	}
	return zero
}

// DefaultIfZero returns fallback if v equals the zero value of T; otherwise it returns v.
func DefaultIfZero[T comparable](v, fallback T) T {
	var zero T
	if v == zero {
		return fallback
	}
	return v
}

// Ternary returns ifTrue when cond is true, and ifFalse otherwise.
func Ternary[T any](cond bool, ifTrue, ifFalse T) T {
	if cond {
		return ifTrue
	}
	return ifFalse
}

// TernaryLazy evaluates and returns ifTrue() when cond is true, or ifFalse() otherwise.
func TernaryLazy[T any](cond bool, ifTrue, ifFalse func() T) T {
	if cond {
		return ifTrue()
	}
	return ifFalse()
}

// DiffSlices computes the Added, Removed, and Unchanged elements between oldSlice and newSlice
// while preserving first-seen element order.
func DiffSlices[T comparable](oldSlice, newSlice []T) SliceDiff[T] {
	oldSet := make(map[T]struct{}, len(oldSlice))
	for _, v := range oldSlice {
		oldSet[v] = struct{}{}
	}
	newSet := make(map[T]struct{}, len(newSlice))
	for _, v := range newSlice {
		newSet[v] = struct{}{}
	}

	var diff SliceDiff[T]
	seenUnchanged := make(map[T]struct{})
	seenRemoved := make(map[T]struct{})
	for _, v := range oldSlice {
		if _, inNew := newSet[v]; inNew {
			if _, ok := seenUnchanged[v]; !ok {
				seenUnchanged[v] = struct{}{}
				diff.Unchanged = append(diff.Unchanged, v)
			}
		} else {
			if _, ok := seenRemoved[v]; !ok {
				seenRemoved[v] = struct{}{}
				diff.Removed = append(diff.Removed, v)
			}
		}
	}
	seenAdded := make(map[T]struct{})
	for _, v := range newSlice {
		if _, inOld := oldSet[v]; !inOld {
			if _, ok := seenAdded[v]; !ok {
				seenAdded[v] = struct{}{}
				diff.Added = append(diff.Added, v)
			}
		}
	}
	return diff
}

// ContainsAll reports whether haystack contains every element in needles.
func ContainsAll[T comparable](haystack, needles []T) bool {
	if len(needles) == 0 {
		return true
	}
	if len(haystack) == 0 {
		return false
	}
	set := make(map[T]struct{}, len(haystack))
	for _, v := range haystack {
		set[v] = struct{}{}
	}
	for _, n := range needles {
		if _, ok := set[n]; !ok {
			return false
		}
	}
	return true
}

// ContainsAny reports whether haystack contains at least one element from needles.
func ContainsAny[T comparable](haystack, needles []T) bool {
	if len(haystack) == 0 || len(needles) == 0 {
		return false
	}
	set := make(map[T]struct{}, len(haystack))
	for _, v := range haystack {
		set[v] = struct{}{}
	}
	for _, n := range needles {
		if _, ok := set[n]; ok {
			return true
		}
	}
	return false
}

// Zip combines two slices into a slice of Pairs up to the shorter slice's length.
func Zip[A, B any](a []A, b []B) []Pair[A, B] {
	n := len(a)
	if len(b) < n {
		n = len(b)
	}
	if n == 0 {
		return nil
	}
	out := make([]Pair[A, B], n)
	for i := 0; i < n; i++ {
		out[i] = Pair[A, B]{First: a[i], Second: b[i]}
	}
	return out
}

// Unzip splits a slice of Pairs into two separate slices.
func Unzip[A, B any](pairs []Pair[A, B]) ([]A, []B) {
	if len(pairs) == 0 {
		return nil, nil
	}
	a := make([]A, len(pairs))
	b := make([]B, len(pairs))
	for i, p := range pairs {
		a[i] = p.First
		b[i] = p.Second
	}
	return a, b
}

// KeyBy indexes a slice into a map keyed by keyFn(item).
func KeyBy[T any, K comparable](items []T, keyFn func(T) K) map[K]T {
	out := make(map[K]T, len(items))
	for _, item := range items {
		out[keyFn(item)] = item
	}
	return out
}

// GroupBy partitions items into a map of slices keyed by keyFn(item).
func GroupBy[T any, K comparable](items []T, keyFn func(T) K) map[K][]T {
	out := make(map[K][]T)
	for _, item := range items {
		k := keyFn(item)
		out[k] = append(out[k], item)
	}
	return out
}

// Pluck extracts a projected slice from items using fn.
func Pluck[T any, R any](items []T, fn func(T) R) []R {
	if len(items) == 0 {
		return nil
	}
	out := make([]R, len(items))
	for i, item := range items {
		out[i] = fn(item)
	}
	return out
}

// Compact returns a new slice with all zero-value elements removed.
func Compact[T comparable](items []T) []T {
	var zero T
	var out []T
	for _, item := range items {
		if item != zero {
			out = append(out, item)
		}
	}
	return out
}

// RotateSlice returns a new slice rotated left by k positions (or right if k < 0).
func RotateSlice[T any](items []T, k int) []T {
	n := len(items)
	if n == 0 {
		return nil
	}
	out := make([]T, n)
	shift := ((k % n) + n) % n
	for i := 0; i < n; i++ {
		out[i] = items[(i+shift)%n]
	}
	return out
}

// MergeMaps merges multiple maps left-to-right into a new map, where later maps override earlier keys.
func MergeMaps[K comparable, V any](mapsList ...map[K]V) map[K]V {
	total := 0
	for _, m := range mapsList {
		total += len(m)
	}
	out := make(map[K]V, total)
	for _, m := range mapsList {
		for k, v := range m {
			out[k] = v
		}
	}
	return out
}

// PickMap returns a new map containing only the specified keys if present in m.
func PickMap[K comparable, V any](m map[K]V, keys ...K) map[K]V {
	out := make(map[K]V, len(keys))
	for _, k := range keys {
		if v, ok := m[k]; ok {
			out[k] = v
		}
	}
	return out
}

// OmitMap returns a new map with the specified keys excluded.
func OmitMap[K comparable, V any](m map[K]V, keys ...K) map[K]V {
	exclude := make(map[K]struct{}, len(keys))
	for _, k := range keys {
		exclude[k] = struct{}{}
	}
	out := make(map[K]V, len(m))
	for k, v := range m {
		if _, skip := exclude[k]; !skip {
			out[k] = v
		}
	}
	return out
}

// InvertMap swaps keys and values into a new map[V]K.
func InvertMap[K, V comparable](m map[K]V) map[V]K {
	out := make(map[V]K, len(m))
	for k, v := range m {
		out[v] = k
	}
	return out
}

// MapKeysSorted returns the keys of m sorted in ascending order.
func MapKeysSorted[K cmp.Ordered, V any](m map[K]V) []K {
	if len(m) == 0 {
		return nil
	}
	keys := make([]K, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

// MapEntriesSorted returns key-value Pairs of m sorted by key in ascending order.
func MapEntriesSorted[K cmp.Ordered, V any](m map[K]V) []Pair[K, V] {
	keys := MapKeysSorted(m)
	if len(keys) == 0 {
		return nil
	}
	out := make([]Pair[K, V], len(keys))
	for i, k := range keys {
		out[i] = Pair[K, V]{First: k, Second: m[k]}
	}
	return out
}

// ToInt64 converts numeric, boolean, and string values to int64 with overflow checking.
func ToInt64(v any) (int64, error) {
	switch val := v.(type) {
	case int:
		return int64(val), nil
	case int8:
		return int64(val), nil
	case int16:
		return int64(val), nil
	case int32:
		return int64(val), nil
	case int64:
		return val, nil
	case uint:
		if uint64(val) > math.MaxInt64 {
			return 0, &ConversionError{SourceType: "uint", TargetType: "int64", Value: strconv.FormatUint(uint64(val), 10), Reason: "overflows math.MaxInt64"}
		}
		return int64(val), nil
	case uint8:
		return int64(val), nil
	case uint16:
		return int64(val), nil
	case uint32:
		return int64(val), nil
	case uint64:
		if val > math.MaxInt64 {
			return 0, &ConversionError{SourceType: "uint64", TargetType: "int64", Value: strconv.FormatUint(val, 10), Reason: "overflows math.MaxInt64"}
		}
		return int64(val), nil
	case float64:
		if math.IsNaN(val) || math.IsInf(val, 0) || val < float64(math.MinInt64) || val >= float64(math.MaxInt64) || math.Trunc(val) != val {
			return 0, &ConversionError{SourceType: "float64", TargetType: "int64", Value: fmt.Sprintf("%v", val), Reason: "non-integral or out-of-range float64"}
		}
		return int64(val), nil
	case float32:
		return ToInt64(float64(val))
	case bool:
		if val {
			return 1, nil
		}
		return 0, nil
	case string:
		parsed, err := strconv.ParseInt(strings.TrimSpace(val), 10, 64)
		if err != nil {
			return 0, &ConversionError{SourceType: "string", TargetType: "int64", Value: val, Reason: err.Error()}
		}
		return parsed, nil
	default:
		return 0, &ConversionError{SourceType: fmt.Sprintf("%T", v), TargetType: "int64", Value: fmt.Sprintf("%v", v), Reason: "unsupported type"}
	}
}

// ToFloat64 converts numeric, boolean, and string values to float64.
func ToFloat64(v any) (float64, error) {
	switch val := v.(type) {
	case float64:
		if math.IsNaN(val) || math.IsInf(val, 0) {
			return 0, &ConversionError{SourceType: "float64", TargetType: "float64", Value: fmt.Sprintf("%v", val), Reason: "NaN or Inf not allowed"}
		}
		return val, nil
	case float32:
		return ToFloat64(float64(val))
	case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64:
		i, err := ToInt64(val)
		if err != nil {
			return 0, err
		}
		return float64(i), nil
	case bool:
		if val {
			return 1, nil
		}
		return 0, nil
	case string:
		parsed, err := strconv.ParseFloat(strings.TrimSpace(val), 64)
		if err != nil || math.IsNaN(parsed) || math.IsInf(parsed, 0) {
			return 0, &ConversionError{SourceType: "string", TargetType: "float64", Value: val, Reason: "invalid float string"}
		}
		return parsed, nil
	default:
		return 0, &ConversionError{SourceType: fmt.Sprintf("%T", v), TargetType: "float64", Value: fmt.Sprintf("%v", v), Reason: "unsupported type"}
	}
}

// ToBool converts boolean, numeric (1/0), and common string representations to bool.
func ToBool(v any) (bool, error) {
	switch val := v.(type) {
	case bool:
		return val, nil
	case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64:
		i, err := ToInt64(val)
		if err != nil {
			return false, err
		}
		if i == 1 {
			return true, nil
		}
		if i == 0 {
			return false, nil
		}
		return false, &ConversionError{SourceType: fmt.Sprintf("%T", v), TargetType: "bool", Value: strconv.FormatInt(i, 10), Reason: "integer must be 0 or 1"}
	case string:
		switch strings.ToLower(strings.TrimSpace(val)) {
		case "true", "1", "yes", "y", "on":
			return true, nil
		case "false", "0", "no", "n", "off":
			return false, nil
		default:
			return false, &ConversionError{SourceType: "string", TargetType: "bool", Value: val, Reason: "unrecognized boolean string"}
		}
	default:
		return false, &ConversionError{SourceType: fmt.Sprintf("%T", v), TargetType: "bool", Value: fmt.Sprintf("%v", v), Reason: "unsupported type"}
	}
}
