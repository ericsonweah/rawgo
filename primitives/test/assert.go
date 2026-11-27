// Package test provides RawGo's zero-dependency standalone testing primitive (rawgo-test):
// fast generic and reflective assertions, goroutine-safe fatal/late-call guards,
// deterministic fixtures and spies, dual-mode HTTP handler/loopback testing,
// bounded async synchronization + testing/synctest helpers, atomic golden snapshots,
// reproducible property testing with shrinking, and go test -json reporting.
package test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"reflect"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

const (
	// DefaultMaxCompareDepth bounds recursive struct/map/slice traversal.
	DefaultMaxCompareDepth = 64
	// DefaultMaxDiffBytes bounds rendered expected/actual diff output.
	DefaultMaxDiffBytes = 16 * 1024
)

// CompareConfig configures deep equality comparison semantics and output bounds.
type CompareConfig struct {
	MaxDepth      int
	MaxDiffBytes  int
	EquateEmpty   bool
	EquateNaNs    bool
	FloatDelta    float64
	HasFloatDelta bool
	IgnoreFields  map[string]struct{}
	Redactor      func(path string, val string) string
	customCmp     []customComparerEntry
}

type customComparerEntry struct {
	typ reflect.Type
	fn  func(a, b reflect.Value) bool
}

// CompareOption customizes DeepCompare and DeepEqual behavior.
type CompareOption func(*CompareConfig)

func defaultCompareConfig() CompareConfig {
	return CompareConfig{
		MaxDepth:     DefaultMaxCompareDepth,
		MaxDiffBytes: DefaultMaxDiffBytes,
	}
}

// WithMaxDepth sets the maximum recursion depth for DeepCompare.
func WithMaxDepth(depth int) CompareOption {
	return func(c *CompareConfig) {
		if depth > 0 {
			c.MaxDepth = depth
		}
	}
}

// WithMaxDiffBytes sets the maximum byte budget for formatted failure diffs.
func WithMaxDiffBytes(maxBytes int) CompareOption {
	return func(c *CompareConfig) {
		if maxBytes > 0 {
			c.MaxDiffBytes = maxBytes
		}
	}
}

// WithEquateEmpty treats nil slices and empty slices (and nil maps and empty maps)
// of the same concrete type as equal.
func WithEquateEmpty() CompareOption {
	return func(c *CompareConfig) {
		c.EquateEmpty = true
	}
}

// WithEquateNaNs treats two NaN floating-point values as equal.
func WithEquateNaNs() CompareOption {
	return func(c *CompareConfig) {
		c.EquateNaNs = true
	}
}

// WithFloatDelta compares float32/float64 values within absolute tolerance delta.
func WithFloatDelta(delta float64) CompareOption {
	return func(c *CompareConfig) {
		c.FloatDelta = delta
		c.HasFloatDelta = true
	}
}

// WithIgnoreStructFields ignores the named struct fields (by field name or dotted path suffix).
func WithIgnoreStructFields(fields ...string) CompareOption {
	return func(c *CompareConfig) {
		if c.IgnoreFields == nil {
			c.IgnoreFields = make(map[string]struct{}, len(fields))
		}
		for _, f := range fields {
			c.IgnoreFields[f] = struct{}{}
		}
	}
}

// WithRedactor applies a custom redaction function to rendered values in failure diagnostics.
func WithRedactor(fn func(path string, val string) string) CompareOption {
	return func(c *CompareConfig) {
		c.Redactor = fn
	}
}

// WithCustomComparer registers a typed equality function for values of type T.
func WithCustomComparer[T any](eq func(a, b T) bool) CompareOption {
	t := reflect.TypeFor[T]()
	return func(c *CompareConfig) {
		c.customCmp = append(c.customCmp, customComparerEntry{
			typ: t,
			fn: func(a, b reflect.Value) bool {
				return eq(a.Interface().(T), b.Interface().(T))
			},
		})
	}
}

// Equal checks got == want using Go's native comparable constraint on the fast path
// (zero allocations, zero reflection when equal). Returns true on pass, false on failure.
func Equal[T comparable](tb testing.TB, got, want T, msgAndArgs ...any) bool {
	tb.Helper()
	if got == want {
		return true
	}
	reportFailure(tb, false, formatMismatch("Equal", fmt.Sprintf("%#v (%T)", got, got), fmt.Sprintf("%#v (%T)", want, want), DefaultMaxDiffBytes, msgAndArgs...))
	return false
}

// RequireEqual checks got == want and stops the current test via FailNow on mismatch.
func RequireEqual[T comparable](tb testing.TB, got, want T, msgAndArgs ...any) {
	tb.Helper()
	if got == want {
		return
	}
	reportFailure(tb, true, formatMismatch("RequireEqual", fmt.Sprintf("%#v (%T)", got, got), fmt.Sprintf("%#v (%T)", want, want), DefaultMaxDiffBytes, msgAndArgs...))
}

// NotEqual checks got != want using Go's comparable constraint.
func NotEqual[T comparable](tb testing.TB, got, unexpected T, msgAndArgs ...any) bool {
	tb.Helper()
	if got != unexpected {
		return true
	}
	reportFailure(tb, false, formatSimpleFailure("NotEqual", fmt.Sprintf("expected value different from %#v (%T)", unexpected, unexpected), msgAndArgs...))
	return false
}

// RequireNotEqual checks got != unexpected and stops the test on failure.
func RequireNotEqual[T comparable](tb testing.TB, got, unexpected T, msgAndArgs ...any) {
	tb.Helper()
	if got != unexpected {
		return
	}
	reportFailure(tb, true, formatSimpleFailure("RequireNotEqual", fmt.Sprintf("expected value different from %#v (%T)", unexpected, unexpected), msgAndArgs...))
}

// DeepEqual performs a deep, cycle-safe, bounded comparison of got and want.
func DeepEqual(tb testing.TB, got, want any, opts ...CompareOption) bool {
	tb.Helper()
	ok, reason := DeepCompare(got, want, opts...)
	if ok {
		return true
	}
	cfg := defaultCompareConfig()
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	reportFailure(tb, false, formatSimpleFailure("DeepEqual", truncateString(reason, cfg.MaxDiffBytes)))
	return false
}

// RequireDeepEqual performs DeepEqual and stops the current test on mismatch.
func RequireDeepEqual(tb testing.TB, got, want any, opts ...CompareOption) {
	tb.Helper()
	ok, reason := DeepCompare(got, want, opts...)
	if ok {
		return
	}
	cfg := defaultCompareConfig()
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	reportFailure(tb, true, formatSimpleFailure("RequireDeepEqual", truncateString(reason, cfg.MaxDiffBytes)))
}

type visitPair struct {
	a1  uintptr
	a2  uintptr
	typ reflect.Type
}

// DeepCompare compares got and want under opts and returns (true, "") on match
// or (false, diagnosticMessage) on mismatch.
func DeepCompare(got, want any, opts ...CompareOption) (bool, string) {
	cfg := defaultCompareConfig()
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	if cfg.HasFloatDelta && (math.IsNaN(cfg.FloatDelta) || cfg.FloatDelta < 0) {
		return false, fmt.Sprintf("invalid FloatDelta %v (must be >= 0 and not NaN)", cfg.FloatDelta)
	}
	visited := make(map[visitPair]bool)
	return deepCompareValue(reflect.ValueOf(got), reflect.ValueOf(want), "$", 0, &cfg, visited)
}

func deepCompareValue(vGot, vWant reflect.Value, path string, depth int, cfg *CompareConfig, visited map[visitPair]bool) (bool, string) {
	if depth > cfg.MaxCompareDepth() {
		return false, fmt.Sprintf("at %s: <max depth %d reached>", path, cfg.MaxCompareDepth())
	}
	if !vGot.IsValid() && !vWant.IsValid() {
		return true, ""
	}
	if !vGot.IsValid() || !vWant.IsValid() {
		return false, fmt.Sprintf("at %s:\n  got:  %s\n  want: %s", path, describeReflectValue(vGot, path, cfg), describeReflectValue(vWant, path, cfg))
	}
	if vGot.Type() != vWant.Type() {
		return false, fmt.Sprintf("at %s: type mismatch:\n  got:  %s (%s)\n  want: %s (%s)",
			path,
			describeReflectValue(vGot, path, cfg), vGot.Type(),
			describeReflectValue(vWant, path, cfg), vWant.Type())
	}

	for _, cc := range cfg.customCmp {
		if vGot.Type() == cc.typ {
			if cc.fn(vGot, vWant) {
				return true, ""
			}
			return false, fmt.Sprintf("at %s: custom comparer rejected values:\n  got:  %s\n  want: %s",
				path, describeReflectValue(vGot, path, cfg), describeReflectValue(vWant, path, cfg))
		}
	}

	// Cycle detection for reference types
	switch vGot.Kind() {
	case reflect.Pointer, reflect.Map, reflect.Slice:
		if vGot.IsNil() || vWant.IsNil() {
			break
		}
		p1 := vGot.Pointer()
		p2 := vWant.Pointer()
		if p1 == p2 {
			return true, ""
		}
		vp := visitPair{a1: p1, a2: p2, typ: vGot.Type()}
		if visited[vp] {
			return true, ""
		}
		visited[vp] = true
	}

	switch vGot.Kind() {
	case reflect.Float32, reflect.Float64:
		fGot := vGot.Float()
		fWant := vWant.Float()
		if math.IsNaN(fGot) && math.IsNaN(fWant) {
			if cfg.EquateNaNs {
				return true, ""
			}
			return false, fmt.Sprintf("at %s: both values are NaN (use WithEquateNaNs to allow)", path)
		}
		if cfg.HasFloatDelta {
			if math.Abs(fGot-fWant) <= cfg.FloatDelta {
				return true, ""
			}
			return false, fmt.Sprintf("at %s: float difference |%v - %v| = %v exceeds delta %v",
				path, fGot, fWant, math.Abs(fGot-fWant), cfg.FloatDelta)
		}
		if fGot == fWant {
			return true, ""
		}
		return false, fmt.Sprintf("at %s:\n  got:  %v\n  want: %v", path, fGot, fWant)

	case reflect.String:
		sGot := vGot.String()
		sWant := vWant.String()
		if sGot == sWant {
			return true, ""
		}
		if cfg != nil && cfg.Redactor != nil {
			sGot = cfg.Redactor(path, sGot)
			sWant = cfg.Redactor(path, sWant)
		}
		return false, fmt.Sprintf("at %s:\n%s", path, DiffStrings(sWant, sGot, cfg.MaxDiffBytes))

	case reflect.Slice:
		if vGot.IsNil() != vWant.IsNil() {
			if !(cfg.EquateEmpty && vGot.Len() == 0 && vWant.Len() == 0) {
				return false, fmt.Sprintf("at %s: nil vs empty slice mismatch:\n  got:  %s\n  want: %s",
					path, describeSliceState(vGot), describeSliceState(vWant))
			}
		}
		if vGot.Len() != vWant.Len() {
			return false, fmt.Sprintf("at %s: slice length mismatch (got len=%d, want len=%d):\n  got:  %s\n  want: %s",
				path, vGot.Len(), vWant.Len(), describeReflectValue(vGot, path, cfg), describeReflectValue(vWant, path, cfg))
		}
		for i := 0; i < vGot.Len(); i++ {
			elemPath := fmt.Sprintf("%s[%d]", path, i)
			if ok, reason := deepCompareValue(vGot.Index(i), vWant.Index(i), elemPath, depth+1, cfg, visited); !ok {
				return false, reason
			}
		}
		return true, ""

	case reflect.Array:
		for i := 0; i < vGot.Len(); i++ {
			elemPath := fmt.Sprintf("%s[%d]", path, i)
			if ok, reason := deepCompareValue(vGot.Index(i), vWant.Index(i), elemPath, depth+1, cfg, visited); !ok {
				return false, reason
			}
		}
		return true, ""

	case reflect.Map:
		if vGot.IsNil() != vWant.IsNil() {
			if !(cfg.EquateEmpty && vGot.Len() == 0 && vWant.Len() == 0) {
				return false, fmt.Sprintf("at %s: nil vs empty map mismatch:\n  got:  %s\n  want: %s",
					path, describeMapState(vGot), describeMapState(vWant))
			}
		}
		if vGot.Len() != vWant.Len() {
			return false, fmt.Sprintf("at %s: map length mismatch (got len=%d, want len=%d)", path, vGot.Len(), vWant.Len())
		}
		for _, k := range vGot.MapKeys() {
			keyPath := fmt.Sprintf("%s[%v]", path, k)
			valGot := vGot.MapIndex(k)
			valWant := vWant.MapIndex(k)
			if !valWant.IsValid() {
				return false, fmt.Sprintf("at %s: unexpected key present in got map", keyPath)
			}
			if ok, reason := deepCompareValue(valGot, valWant, keyPath, depth+1, cfg, visited); !ok {
				return false, reason
			}
		}
		return true, ""

	case reflect.Pointer:
		if vGot.IsNil() && vWant.IsNil() {
			return true, ""
		}
		if vGot.IsNil() || vWant.IsNil() {
			return false, fmt.Sprintf("at %s:\n  got:  %s\n  want: %s",
				path, describeReflectValue(vGot, path, cfg), describeReflectValue(vWant, path, cfg))
		}
		return deepCompareValue(vGot.Elem(), vWant.Elem(), path, depth+1, cfg, visited)

	case reflect.Interface:
		if vGot.IsNil() && vWant.IsNil() {
			return true, ""
		}
		if vGot.IsNil() || vWant.IsNil() {
			return false, fmt.Sprintf("at %s:\n  got:  %s\n  want: %s",
				path, describeReflectValue(vGot, path, cfg), describeReflectValue(vWant, path, cfg))
		}
		return deepCompareValue(vGot.Elem(), vWant.Elem(), path, depth+1, cfg, visited)

	case reflect.Struct:
		typ := vGot.Type()
		for i := 0; i < vGot.NumField(); i++ {
			sf := typ.Field(i)
			fieldPath := path + "." + sf.Name
			if cfg.shouldIgnoreField(sf.Name, fieldPath) {
				continue
			}
			if !sf.IsExported() {
				continue
			}
			if ok, reason := deepCompareValue(vGot.Field(i), vWant.Field(i), fieldPath, depth+1, cfg, visited); !ok {
				return false, reason
			}
		}
		return true, ""

	default:
		if vGot.CanInterface() && vWant.CanInterface() {
			if reflect.DeepEqual(vGot.Interface(), vWant.Interface()) {
				return true, ""
			}
		}
		return false, fmt.Sprintf("at %s:\n  got:  %s\n  want: %s",
			path, describeReflectValue(vGot, path, cfg), describeReflectValue(vWant, path, cfg))
	}
}

func (c *CompareConfig) MaxCompareDepth() int {
	if c.MaxDepth <= 0 {
		return DefaultMaxCompareDepth
	}
	return c.MaxDepth
}

func (c *CompareConfig) shouldIgnoreField(name, fullPath string) bool {
	if len(c.IgnoreFields) == 0 {
		return false
	}
	if _, ok := c.IgnoreFields[name]; ok {
		return true
	}
	trimmed := strings.TrimPrefix(fullPath, "$.")
	_, ok := c.IgnoreFields[trimmed]
	return ok
}

func describeSliceState(v reflect.Value) string {
	if v.IsNil() {
		return fmt.Sprintf("%s(nil)", v.Type())
	}
	return fmt.Sprintf("%s{} (non-nil, len=%d)", v.Type(), v.Len())
}

func describeMapState(v reflect.Value) string {
	if v.IsNil() {
		return fmt.Sprintf("%s(nil)", v.Type())
	}
	return fmt.Sprintf("%s{} (non-nil, len=%d)", v.Type(), v.Len())
}

func describeReflectValue(v reflect.Value, path string, cfg *CompareConfig) string {
	if !v.IsValid() {
		return "<untyped nil>"
	}
	var raw string
	if isNilableKind(v.Kind()) && v.IsNil() {
		raw = fmt.Sprintf("(%s)(nil)", v.Type())
	} else if v.CanInterface() {
		raw = fmt.Sprintf("%#v", v.Interface())
	} else {
		raw = fmt.Sprintf("<%s>", v.Type())
	}
	if cfg != nil && cfg.Redactor != nil {
		raw = cfg.Redactor(path, raw)
	}
	return raw
}

func isNilableKind(k reflect.Kind) bool {
	switch k {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice, reflect.UnsafePointer:
		return true
	default:
		return false
	}
}

// IsNil returns true if v is an untyped nil or a typed nil of a nilable kind.
func IsNil(v any) bool {
	if v == nil {
		return true
	}
	rv := reflect.ValueOf(v)
	return isNilableKind(rv.Kind()) && rv.IsNil()
}

// Nil checks that v is untyped nil or a typed nil.
func Nil(tb testing.TB, v any, msgAndArgs ...any) bool {
	tb.Helper()
	if IsNil(v) {
		return true
	}
	reportFailure(tb, false, formatSimpleFailure("Nil", fmt.Sprintf("expected nil, got %#v (%T)", v, v), msgAndArgs...))
	return false
}

// RequireNil checks that v is nil and stops the test on failure.
func RequireNil(tb testing.TB, v any, msgAndArgs ...any) {
	tb.Helper()
	if IsNil(v) {
		return
	}
	reportFailure(tb, true, formatSimpleFailure("RequireNil", fmt.Sprintf("expected nil, got %#v (%T)", v, v), msgAndArgs...))
}

// NotNil checks that v is neither untyped nil nor a typed nil.
func NotNil(tb testing.TB, v any, msgAndArgs ...any) bool {
	tb.Helper()
	if !IsNil(v) {
		return true
	}
	reportFailure(tb, false, formatSimpleFailure("NotNil", fmt.Sprintf("expected non-nil value, got %s", describeReflectValue(reflect.ValueOf(v), "$", nil)), msgAndArgs...))
	return false
}

// RequireNotNil checks that v is not nil and stops the test on failure.
func RequireNotNil(tb testing.TB, v any, msgAndArgs ...any) {
	tb.Helper()
	if !IsNil(v) {
		return
	}
	reportFailure(tb, true, formatSimpleFailure("RequireNotNil", fmt.Sprintf("expected non-nil value, got %s", describeReflectValue(reflect.ValueOf(v), "$", nil)), msgAndArgs...))
}

// True checks that cond is true.
func True(tb testing.TB, cond bool, msgAndArgs ...any) bool {
	tb.Helper()
	if cond {
		return true
	}
	reportFailure(tb, false, formatSimpleFailure("True", "expected condition to be true, got false", msgAndArgs...))
	return false
}

// RequireTrue checks that cond is true and stops the test on failure.
func RequireTrue(tb testing.TB, cond bool, msgAndArgs ...any) {
	tb.Helper()
	if cond {
		return
	}
	reportFailure(tb, true, formatSimpleFailure("RequireTrue", "expected condition to be true, got false", msgAndArgs...))
}

// False checks that cond is false.
func False(tb testing.TB, cond bool, msgAndArgs ...any) bool {
	tb.Helper()
	if !cond {
		return true
	}
	reportFailure(tb, false, formatSimpleFailure("False", "expected condition to be false, got true", msgAndArgs...))
	return false
}

// RequireFalse checks that cond is false and stops the test on failure.
func RequireFalse(tb testing.TB, cond bool, msgAndArgs ...any) {
	tb.Helper()
	if !cond {
		return
	}
	reportFailure(tb, true, formatSimpleFailure("RequireFalse", "expected condition to be false, got true", msgAndArgs...))
}

// NoError checks that err == nil.
func NoError(tb testing.TB, err error, msgAndArgs ...any) bool {
	tb.Helper()
	if err == nil {
		return true
	}
	reportFailure(tb, false, formatSimpleFailure("NoError", fmt.Sprintf("unexpected error: %v (%T)", err, err), msgAndArgs...))
	return false
}

// RequireNoError checks that err == nil and stops the test on failure.
func RequireNoError(tb testing.TB, err error, msgAndArgs ...any) {
	tb.Helper()
	if err == nil {
		return
	}
	reportFailure(tb, true, formatSimpleFailure("RequireNoError", fmt.Sprintf("unexpected error: %v (%T)", err, err), msgAndArgs...))
}

// Error checks that err != nil.
func Error(tb testing.TB, err error, msgAndArgs ...any) bool {
	tb.Helper()
	if err != nil {
		return true
	}
	reportFailure(tb, false, formatSimpleFailure("Error", "expected non-nil error, got nil", msgAndArgs...))
	return false
}

// RequireError checks that err != nil and stops the test on failure.
func RequireError(tb testing.TB, err error, msgAndArgs ...any) {
	tb.Helper()
	if err != nil {
		return
	}
	reportFailure(tb, true, formatSimpleFailure("RequireError", "expected non-nil error, got nil", msgAndArgs...))
}

// ErrorIs checks errors.Is(err, target).
func ErrorIs(tb testing.TB, err, target error, msgAndArgs ...any) bool {
	tb.Helper()
	if errors.Is(err, target) {
		return true
	}
	reportFailure(tb, false, formatSimpleFailure("ErrorIs", fmt.Sprintf("errors.Is(%v, %v) is false", err, target), msgAndArgs...))
	return false
}

// RequireErrorIs checks errors.Is(err, target) and stops the test on failure.
func RequireErrorIs(tb testing.TB, err, target error, msgAndArgs ...any) {
	tb.Helper()
	if errors.Is(err, target) {
		return
	}
	reportFailure(tb, true, formatSimpleFailure("RequireErrorIs", fmt.Sprintf("errors.Is(%v, %v) is false", err, target), msgAndArgs...))
}

// ErrorAs checks errors.As(err, target).
func ErrorAs[T any](tb testing.TB, err error, target *T, msgAndArgs ...any) bool {
	tb.Helper()
	if err != nil && target != nil && errors.As(err, target) {
		return true
	}
	var zero T
	reportFailure(tb, false, formatSimpleFailure("ErrorAs", fmt.Sprintf("errors.As(%v, *%T) is false", err, zero), msgAndArgs...))
	return false
}

// RequireErrorAs checks errors.As(err, target) and stops the test on failure.
func RequireErrorAs[T any](tb testing.TB, err error, target *T, msgAndArgs ...any) {
	tb.Helper()
	if err != nil && target != nil && errors.As(err, target) {
		return
	}
	var zero T
	reportFailure(tb, true, formatSimpleFailure("RequireErrorAs", fmt.Sprintf("errors.As(%v, *%T) is false", err, zero), msgAndArgs...))
}

// ErrorContains checks that err is non-nil and err.Error() contains substr.
func ErrorContains(tb testing.TB, err error, substr string, msgAndArgs ...any) bool {
	tb.Helper()
	if err != nil && strings.Contains(err.Error(), substr) {
		return true
	}
	reportFailure(tb, false, formatSimpleFailure("ErrorContains", fmt.Sprintf("expected error containing %q, got %v", substr, err), msgAndArgs...))
	return false
}

// RequireErrorContains checks that err is non-nil and contains substr, stopping on failure.
func RequireErrorContains(tb testing.TB, err error, substr string, msgAndArgs ...any) {
	tb.Helper()
	if err != nil && strings.Contains(err.Error(), substr) {
		return
	}
	reportFailure(tb, true, formatSimpleFailure("RequireErrorContains", fmt.Sprintf("expected error containing %q, got %v", substr, err), msgAndArgs...))
}

// InDelta checks |got - want| <= delta for floating-point values, rejecting NaN or negative delta.
func InDelta(tb testing.TB, got, want, delta float64, msgAndArgs ...any) bool {
	tb.Helper()
	if !math.IsNaN(got) && !math.IsNaN(want) && !math.IsNaN(delta) && delta >= 0 && math.Abs(got-want) <= delta {
		return true
	}
	reportFailure(tb, false, formatSimpleFailure("InDelta", fmt.Sprintf("expected |%v - %v| <= %v (diff=%v)", got, want, delta, math.Abs(got-want)), msgAndArgs...))
	return false
}

// RequireInDelta checks |got - want| <= delta and stops the test on failure.
func RequireInDelta(tb testing.TB, got, want, delta float64, msgAndArgs ...any) {
	tb.Helper()
	if !math.IsNaN(got) && !math.IsNaN(want) && !math.IsNaN(delta) && delta >= 0 && math.Abs(got-want) <= delta {
		return
	}
	reportFailure(tb, true, formatSimpleFailure("RequireInDelta", fmt.Sprintf("expected |%v - %v| <= %v (diff=%v)", got, want, delta, math.Abs(got-want)), msgAndArgs...))
}

// InEpsilon checks relative error |got - want| / |want| <= epsilon.
func InEpsilon(tb testing.TB, got, want, epsilon float64, msgAndArgs ...any) bool {
	tb.Helper()
	if !math.IsNaN(got) && !math.IsNaN(want) && !math.IsNaN(epsilon) && epsilon >= 0 {
		if got == want {
			return true
		}
		if want != 0 && math.Abs(got-want)/math.Abs(want) <= epsilon {
			return true
		}
	}
	reportFailure(tb, false, formatSimpleFailure("InEpsilon", fmt.Sprintf("expected relative error between %v and %v <= %v", got, want, epsilon), msgAndArgs...))
	return false
}

// Len checks that collection (slice, array, map, string, or chan) has length wantLen.
func Len(tb testing.TB, collection any, wantLen int, msgAndArgs ...any) bool {
	tb.Helper()
	n, ok := collectionLength(collection)
	if ok && n == wantLen {
		return true
	}
	if !ok {
		reportFailure(tb, false, formatSimpleFailure("Len", fmt.Sprintf("value of type %T has no length", collection), msgAndArgs...))
		return false
	}
	reportFailure(tb, false, formatSimpleFailure("Len", fmt.Sprintf("expected length %d, got %d for %T", wantLen, n, collection), msgAndArgs...))
	return false
}

// RequireLen checks collection length and stops the test on failure.
func RequireLen(tb testing.TB, collection any, wantLen int, msgAndArgs ...any) {
	tb.Helper()
	if !Len(tb, collection, wantLen, msgAndArgs...) {
		failNowSafe(tb)
	}
}

// Empty checks that a collection or string has length 0, or a value is zero/nil.
func Empty(tb testing.TB, v any, msgAndArgs ...any) bool {
	tb.Helper()
	if isEmptyValue(v) {
		return true
	}
	reportFailure(tb, false, formatSimpleFailure("Empty", fmt.Sprintf("expected empty value, got %#v", v), msgAndArgs...))
	return false
}

// NotEmpty checks that v is not empty.
func NotEmpty(tb testing.TB, v any, msgAndArgs ...any) bool {
	tb.Helper()
	if !isEmptyValue(v) {
		return true
	}
	reportFailure(tb, false, formatSimpleFailure("NotEmpty", fmt.Sprintf("expected non-empty value, got %#v", v), msgAndArgs...))
	return false
}

func collectionLength(v any) (int, bool) {
	if v == nil {
		return 0, false
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Slice, reflect.Array, reflect.Map, reflect.String, reflect.Chan:
		return rv.Len(), true
	default:
		return 0, false
	}
}

func isEmptyValue(v any) bool {
	if IsNil(v) {
		return true
	}
	if n, ok := collectionLength(v); ok {
		return n == 0
	}
	return reflect.ValueOf(v).IsZero()
}

// Contains checks whether slice contains elem using comparable equality.
func Contains[T comparable](tb testing.TB, slice []T, elem T, msgAndArgs ...any) bool {
	tb.Helper()
	for _, item := range slice {
		if item == elem {
			return true
		}
	}
	reportFailure(tb, false, formatSimpleFailure("Contains", fmt.Sprintf("slice %#v does not contain %#v", slice, elem), msgAndArgs...))
	return false
}

// NotContains checks that slice does not contain elem.
func NotContains[T comparable](tb testing.TB, slice []T, elem T, msgAndArgs ...any) bool {
	tb.Helper()
	for _, item := range slice {
		if item == elem {
			reportFailure(tb, false, formatSimpleFailure("NotContains", fmt.Sprintf("slice unexpectedly contains %#v", elem), msgAndArgs...))
			return false
		}
	}
	return true
}

// ElementsMatch checks that two slices contain the same elements regardless of order (including multiplicity).
func ElementsMatch[T comparable](tb testing.TB, got, want []T, msgAndArgs ...any) bool {
	tb.Helper()
	if len(got) == len(want) {
		counts := make(map[T]int, len(want))
		for _, v := range want {
			counts[v]++
		}
		matched := true
		for _, v := range got {
			if counts[v] == 0 {
				matched = false
				break
			}
			counts[v]--
		}
		if matched {
			return true
		}
	}
	reportFailure(tb, false, formatMismatch("ElementsMatch", fmt.Sprintf("%#v", got), fmt.Sprintf("%#v", want), DefaultMaxDiffBytes, msgAndArgs...))
	return false
}

// ContainsSubstring checks strings.Contains(s, substr).
func ContainsSubstring(tb testing.TB, s, substr string, msgAndArgs ...any) bool {
	tb.Helper()
	if strings.Contains(s, substr) {
		return true
	}
	reportFailure(tb, false, formatSimpleFailure("ContainsSubstring", fmt.Sprintf("string %q does not contain substring %q", truncateString(s, 512), substr), msgAndArgs...))
	return false
}

// HasPrefix checks strings.HasPrefix(s, prefix).
func HasPrefix(tb testing.TB, s, prefix string, msgAndArgs ...any) bool {
	tb.Helper()
	if strings.HasPrefix(s, prefix) {
		return true
	}
	reportFailure(tb, false, formatSimpleFailure("HasPrefix", fmt.Sprintf("string %q does not have prefix %q", truncateString(s, 512), prefix), msgAndArgs...))
	return false
}

// HasSuffix checks strings.HasSuffix(s, suffix).
func HasSuffix(tb testing.TB, s, suffix string, msgAndArgs ...any) bool {
	tb.Helper()
	if strings.HasSuffix(s, suffix) {
		return true
	}
	reportFailure(tb, false, formatSimpleFailure("HasSuffix", fmt.Sprintf("string %q does not have suffix %q", truncateString(s, 512), suffix), msgAndArgs...))
	return false
}

// MatchesRegexp checks whether s matches pattern.
func MatchesRegexp(tb testing.TB, s, pattern string, msgAndArgs ...any) bool {
	tb.Helper()
	re, err := regexp.Compile(pattern)
	if err != nil {
		reportFailure(tb, false, formatSimpleFailure("MatchesRegexp", fmt.Sprintf("invalid regexp %q: %v", pattern, err), msgAndArgs...))
		return false
	}
	if re.MatchString(s) {
		return true
	}
	reportFailure(tb, false, formatSimpleFailure("MatchesRegexp", fmt.Sprintf("string %q does not match regexp %q", truncateString(s, 512), pattern), msgAndArgs...))
	return false
}

// BytesEqual checks bytes.Equal(got, want).
func BytesEqual(tb testing.TB, got, want []byte, msgAndArgs ...any) bool {
	tb.Helper()
	if bytes.Equal(got, want) {
		return true
	}
	reportFailure(tb, false, formatMismatch("BytesEqual", fmt.Sprintf("%x (len=%d)", got, len(got)), fmt.Sprintf("%x (len=%d)", want, len(want)), DefaultMaxDiffBytes, msgAndArgs...))
	return false
}

// JSONEqual compares two JSON documents (string or []byte) semantically, ignoring key ordering and insignificant whitespace.
func JSONEqual(tb testing.TB, gotJSON, wantJSON string, msgAndArgs ...any) bool {
	tb.Helper()
	normGot, errGot := CanonicalizeJSON([]byte(gotJSON))
	if errGot != nil {
		reportFailure(tb, false, formatSimpleFailure("JSONEqual", fmt.Sprintf("invalid got JSON: %v", errGot), msgAndArgs...))
		return false
	}
	normWant, errWant := CanonicalizeJSON([]byte(wantJSON))
	if errWant != nil {
		reportFailure(tb, false, formatSimpleFailure("JSONEqual", fmt.Sprintf("invalid want JSON: %v", errWant), msgAndArgs...))
		return false
	}
	if string(normGot) == string(normWant) {
		return true
	}
	reportFailure(tb, false, formatSimpleFailure("JSONEqual", DiffStrings(string(normWant), string(normGot), DefaultMaxDiffBytes), msgAndArgs...))
	return false
}

// RequireJSONEqual compares two JSON documents and stops the test on mismatch.
func RequireJSONEqual(tb testing.TB, gotJSON, wantJSON string, msgAndArgs ...any) {
	tb.Helper()
	if !JSONEqual(tb, gotJSON, wantJSON, msgAndArgs...) {
		failNowSafe(tb)
	}
}

// CanonicalizeJSON parses raw JSON with UseNumber() and re-encodes it with sorted keys and 2-space indentation.
func CanonicalizeJSON(raw []byte) ([]byte, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var val any
	if err := dec.Decode(&val); err != nil {
		return nil, err
	}
	if dec.More() {
		return nil, errors.New("trailing data after top-level JSON value")
	}
	var extra any
	if err := dec.Decode(&extra); err != nil && !errors.Is(err, context.Canceled) && err.Error() != "EOF" {
		return nil, fmt.Errorf("trailing token after JSON value: %w", err)
	}
	return json.MarshalIndent(val, "", "  ")
}

// Panics checks that fn panics when executed.
func Panics(tb testing.TB, fn func(), msgAndArgs ...any) bool {
	tb.Helper()
	didPanic, _ := catchPanic(fn)
	if didPanic {
		return true
	}
	reportFailure(tb, false, formatSimpleFailure("Panics", "expected function to panic, but it returned normally", msgAndArgs...))
	return false
}

// RequirePanics checks that fn panics and stops the test on failure.
func RequirePanics(tb testing.TB, fn func(), msgAndArgs ...any) {
	tb.Helper()
	if !Panics(tb, fn, msgAndArgs...) {
		failNowSafe(tb)
	}
}

// NotPanics checks that fn does not panic when executed.
func NotPanics(tb testing.TB, fn func(), msgAndArgs ...any) bool {
	tb.Helper()
	didPanic, recovered := catchPanic(fn)
	if !didPanic {
		return true
	}
	reportFailure(tb, false, formatSimpleFailure("NotPanics", fmt.Sprintf("unexpected panic: %#v", recovered), msgAndArgs...))
	return false
}

func catchPanic(fn func()) (didPanic bool, val any) {
	defer func() {
		if r := recover(); r != nil {
			didPanic = true
			val = r
		}
	}()
	fn()
	return false, nil
}

// DiffStrings computes a bounded line-by-line unified diff between want and got.
func DiffStrings(want, got string, maxBytes int) string {
	if maxBytes <= 0 {
		maxBytes = DefaultMaxDiffBytes
	}
	wantLines := strings.Split(want, "\n")
	gotLines := strings.Split(got, "\n")

	var b strings.Builder
	b.WriteString("--- want\n+++ got\n")

	// Bounded LCS matrix for readable diffs; fall back to line-by-line comparison if huge.
	if len(wantLines)*len(gotLines) <= 40000 {
		m, n := len(wantLines), len(gotLines)
		dp := make([][]int, m+1)
		for i := range dp {
			dp[i] = make([]int, n+1)
		}
		for i := m - 1; i >= 0; i-- {
			for j := n - 1; j >= 0; j-- {
				if wantLines[i] == gotLines[j] {
					dp[i][j] = 1 + dp[i+1][j+1]
				} else if dp[i+1][j] >= dp[i][j+1] {
					dp[i][j] = dp[i+1][j]
				} else {
					dp[i][j] = dp[i][j+1]
				}
			}
		}
		i, j := 0, 0
		for i < m || j < n {
			if i < m && j < n && wantLines[i] == gotLines[j] {
				fmt.Fprintf(&b, "  %s\n", wantLines[i])
				i++
				j++
			} else if j < n && (i == m || dp[i][j+1] >= dp[i+1][j]) {
				fmt.Fprintf(&b, "+ %s\n", gotLines[j])
				j++
			} else {
				fmt.Fprintf(&b, "- %s\n", wantLines[i])
				i++
			}
			if b.Len() > maxBytes {
				break
			}
		}
	} else {
		maxLen := len(wantLines)
		if len(gotLines) > maxLen {
			maxLen = len(gotLines)
		}
		for i := 0; i < maxLen; i++ {
			var wLine, gLine string
			hasW := i < len(wantLines)
			hasG := i < len(gotLines)
			if hasW {
				wLine = wantLines[i]
			}
			if hasG {
				gLine = gotLines[i]
			}
			if hasW && hasG && wLine == gLine {
				fmt.Fprintf(&b, "  %s\n", wLine)
			} else {
				if hasW {
					fmt.Fprintf(&b, "- %s\n", wLine)
				}
				if hasG {
					fmt.Fprintf(&b, "+ %s\n", gLine)
				}
			}
			if b.Len() > maxBytes {
				break
			}
		}
	}
	return truncateString(b.String(), maxBytes)
}

func truncateString(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	omitted := len(s) - maxBytes
	return s[:maxBytes] + fmt.Sprintf("\n... [truncated %d bytes]", omitted)
}

func formatMismatch(checkName, gotStr, wantStr string, maxBytes int, msgAndArgs ...any) string {
	var b strings.Builder
	fmt.Fprintf(&b, "[%s] mismatch", checkName)
	if note := formatUserNote(msgAndArgs...); note != "" {
		fmt.Fprintf(&b, " (%s)", note)
	}
	fmt.Fprintf(&b, ":\n  got:  %s\n  want: %s", gotStr, wantStr)
	return truncateString(b.String(), maxBytes)
}

func formatSimpleFailure(checkName, detail string, msgAndArgs ...any) string {
	var b strings.Builder
	fmt.Fprintf(&b, "[%s] %s", checkName, detail)
	if note := formatUserNote(msgAndArgs...); note != "" {
		fmt.Fprintf(&b, " (%s)", note)
	}
	return b.String()
}

func formatUserNote(msgAndArgs ...any) string {
	if len(msgAndArgs) == 0 {
		return ""
	}
	if s, ok := msgAndArgs[0].(string); ok && len(msgAndArgs) > 1 {
		return fmt.Sprintf(s, msgAndArgs[1:]...)
	}
	parts := make([]string, len(msgAndArgs))
	for i, a := range msgAndArgs {
		parts[i] = fmt.Sprint(a)
	}
	return strings.Join(parts, " ")
}

func reportFailure(tb testing.TB, fatal bool, msg string) {
	tb.Helper()
	if stb, ok := tb.(*SafeTB); ok {
		stb.recordFailure(fatal, msg)
		return
	}
	if rtb, ok := tb.(*RecorderTB); ok {
		rtb.recordFailure(fatal, msg)
		return
	}
	tb.Errorf("%s", msg)
	if fatal {
		tb.FailNow()
	}
}

func failNowSafe(tb testing.TB) {
	tb.Helper()
	if stb, ok := tb.(*SafeTB); ok {
		stb.FailNow()
		return
	}
	if rtb, ok := tb.(*RecorderTB); ok {
		rtb.FailNow()
		return
	}
	tb.FailNow()
}

// RecorderTB wraps a parent testing.TB so tests can verify deliberate assertion failures,
// fatal stops, and diagnostic messages in-process without failing the outer test suite.
type RecorderTB struct {
	testing.TB
	mu       sync.Mutex
	failed   bool
	fatal    bool
	skipped  bool
	messages []string
	logs     []string
}

type recorderAbortPanic struct{}

// NewRecorderTB creates an isolated RecorderTB backed by parent for temp dirs and context.
func NewRecorderTB(parent testing.TB) *RecorderTB {
	return &RecorderTB{TB: parent}
}

// RunGuarded executes fn and catches any FailNow() triggered inside RecorderTB.
func (r *RecorderTB) RunGuarded(fn func(tb testing.TB)) (abortedByFailNow bool) {
	defer func() {
		if rec := recover(); rec != nil {
			if _, ok := rec.(recorderAbortPanic); ok {
				abortedByFailNow = true
				return
			}
			panic(rec)
		}
	}()
	fn(r)
	return false
}

func (r *RecorderTB) recordFailure(fatal bool, msg string) {
	r.mu.Lock()
	r.failed = true
	if fatal {
		r.fatal = true
	}
	r.messages = append(r.messages, msg)
	r.mu.Unlock()
	if fatal {
		panic(recorderAbortPanic{})
	}
}

func (r *RecorderTB) Helper() {}

func (r *RecorderTB) Error(args ...any) {
	r.recordFailure(false, fmt.Sprint(args...))
}

func (r *RecorderTB) Errorf(format string, args ...any) {
	r.recordFailure(false, fmt.Sprintf(format, args...))
}

func (r *RecorderTB) Fail() {
	r.mu.Lock()
	r.failed = true
	r.mu.Unlock()
}

func (r *RecorderTB) FailNow() {
	r.mu.Lock()
	r.failed = true
	r.fatal = true
	r.mu.Unlock()
	panic(recorderAbortPanic{})
}

func (r *RecorderTB) Fatal(args ...any) {
	r.recordFailure(true, fmt.Sprint(args...))
}

func (r *RecorderTB) Fatalf(format string, args ...any) {
	r.recordFailure(true, fmt.Sprintf(format, args...))
}

func (r *RecorderTB) Failed() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.failed
}

func (r *RecorderTB) WasFatal() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.fatal
}

func (r *RecorderTB) Messages() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]string, len(r.messages))
	copy(out, r.messages)
	return out
}

func (r *RecorderTB) Log(args ...any) {
	r.mu.Lock()
	r.logs = append(r.logs, fmt.Sprint(args...))
	r.mu.Unlock()
}

func (r *RecorderTB) Logf(format string, args ...any) {
	r.mu.Lock()
	r.logs = append(r.logs, fmt.Sprintf(format, args...))
	r.mu.Unlock()
}

// SafeTB wraps testing.TB to make fatal assertions from child goroutines safe and
// to prevent panics if an orphaned goroutine logs or asserts after the test finishes.
type SafeTB struct {
	testing.TB
	ownerGID   uint64
	ctx        context.Context
	cancel     context.CancelFunc
	completed  atomic.Bool
	failed     atomic.Bool
	wg         sync.WaitGroup
	mu         sync.Mutex
	lateCalls  []string
	childFails []string
}

type childFatalSentinel struct{}

// NewSafeTB wraps tb with goroutine-ownership tracking and post-completion guards.
func NewSafeTB(tb testing.TB) *SafeTB {
	tb.Helper()
	ctx, cancel := context.WithCancel(tb.Context())
	s := &SafeTB{
		TB:       tb,
		ownerGID: currentGoroutineID(),
		ctx:      ctx,
		cancel:   cancel,
	}
	tb.Cleanup(func() {
		s.cancel()
		s.wg.Wait()
		s.completed.Store(true)
	})
	return s
}

// Context returns a context canceled when the test ends or when any child goroutine triggers a fatal failure.
func (s *SafeTB) Context() context.Context {
	return s.ctx
}

// MarkCompleted marks the owning test as completed so subsequent calls are captured in LateCalls()
// instead of invoking the finished testing.TB.
func (s *SafeTB) MarkCompleted() {
	s.completed.Store(true)
	s.cancel()
}

// LateCalls returns any log or assertion messages attempted after the owning test completed.
func (s *SafeTB) LateCalls() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, len(s.lateCalls))
	copy(out, s.lateCalls)
	return out
}

// Go launches fn in a tracked goroutine that catches child FailNow/Fatalf calls safely.
func (s *SafeTB) Go(fn func(tb testing.TB)) {
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		defer func() {
			if rec := recover(); rec != nil {
				if _, ok := rec.(childFatalSentinel); ok {
					return
				}
				s.recordFailure(false, fmt.Sprintf("panic in SafeTB.Go goroutine: %v", rec))
			}
		}()
		fn(s)
	}()
}

// Wait waits for all goroutines launched via SafeTB.Go to finish and fails the owner test if any failed.
func (s *SafeTB) Wait() {
	s.TB.Helper()
	s.wg.Wait()
	s.mu.Lock()
	fails := append([]string(nil), s.childFails...)
	s.childFails = nil
	s.mu.Unlock()
	for _, msg := range fails {
		s.TB.Errorf("%s", msg)
	}
	if len(fails) > 0 && currentGoroutineID() == s.ownerGID {
		s.TB.FailNow()
	}
}

func (s *SafeTB) recordFailure(fatal bool, msg string) {
	s.failed.Store(true)
	if s.completed.Load() {
		s.mu.Lock()
		s.lateCalls = append(s.lateCalls, "ERROR: "+msg)
		s.mu.Unlock()
		return
	}
	if currentGoroutineID() == s.ownerGID {
		s.TB.Helper()
		s.TB.Errorf("%s", msg)
		if fatal {
			s.cancel()
			s.TB.FailNow()
		}
		return
	}
	s.mu.Lock()
	s.childFails = append(s.childFails, msg)
	s.mu.Unlock()
	if fatal {
		s.cancel()
		panic(childFatalSentinel{})
	}
}

func (s *SafeTB) Error(args ...any) {
	s.recordFailure(false, fmt.Sprint(args...))
}

func (s *SafeTB) Errorf(format string, args ...any) {
	s.recordFailure(false, fmt.Sprintf(format, args...))
}

func (s *SafeTB) Fatal(args ...any) {
	s.recordFailure(true, fmt.Sprint(args...))
}

func (s *SafeTB) Fatalf(format string, args ...any) {
	s.recordFailure(true, fmt.Sprintf(format, args...))
}

func (s *SafeTB) FailNow() {
	s.recordFailure(true, "FailNow called")
}

func (s *SafeTB) Log(args ...any) {
	msg := fmt.Sprint(args...)
	if s.completed.Load() {
		s.mu.Lock()
		s.lateCalls = append(s.lateCalls, "LOG: "+msg)
		s.mu.Unlock()
		return
	}
	s.TB.Log(msg)
}

func (s *SafeTB) Logf(format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	if s.completed.Load() {
		s.mu.Lock()
		s.lateCalls = append(s.lateCalls, "LOG: "+msg)
		s.mu.Unlock()
		return
	}
	s.TB.Log(msg)
}

func currentGoroutineID() uint64 {
	var buf [64]byte
	n := runtime.Stack(buf[:], false)
	line := strings.TrimPrefix(string(buf[:n]), "goroutine ")
	idx := strings.IndexByte(line, ' ')
	if idx <= 0 {
		return 0
	}
	var id uint64
	for i := 0; i < idx; i++ {
		ch := line[i]
		if ch < '0' || ch > '9' {
			break
		}
		id = id*10 + uint64(ch-'0')
	}
	return id
}

// SortedKeys returns the sorted keys of map m for deterministic test diagnostics.
func SortedKeys[K cmpKey, V any](m map[K]V) []K {
	keys := make([]K, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })
	return keys
}

type cmpKey interface {
	~string | ~int | ~int64 | ~uint64
}
