package support

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
)

// Optional represents an explicitly present or absent value of type T without requiring heap pointer allocation.
type Optional[T any] struct {
	value   T
	present bool
}

// Some returns an Optional[T] containing v.
func Some[T any](v T) Optional[T] {
	return Optional[T]{value: v, present: true}
}

// None returns an empty Optional[T].
func None[T any]() Optional[T] {
	return Optional[T]{present: false}
}

// FromPtr constructs an Optional[T] from a pointer (None if ptr is nil, Some(*ptr) otherwise).
func FromPtr[T any](ptr *T) Optional[T] {
	if ptr == nil {
		return None[T]()
	}
	return Some(*ptr)
}

// IsPresent reports whether a value is present.
func (o Optional[T]) IsPresent() bool {
	return o.present
}

// IsEmpty reports whether no value is present.
func (o Optional[T]) IsEmpty() bool {
	return !o.present
}

// Get returns the underlying value and a boolean indicating presence.
func (o Optional[T]) Get() (T, bool) {
	return o.value, o.present
}

// ValueOr returns the underlying value if present, or fallback if absent.
func (o Optional[T]) ValueOr(fallback T) T {
	if o.present {
		return o.value
	}
	return fallback
}

// ToPtr returns a pointer to a copy of the value if present, or nil if absent.
func (o Optional[T]) ToPtr() *T {
	if !o.present {
		return nil
	}
	v := o.value
	return &v
}

// MarshalJSON encodes Some(v) as JSON v, and None() as JSON null.
func (o Optional[T]) MarshalJSON() ([]byte, error) {
	if !o.present {
		return []byte("null"), nil
	}
	return json.Marshal(o.value)
}

// UnmarshalJSON decodes JSON null into None(), and any non-null JSON value into Some(v).
func (o *Optional[T]) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		var zero T
		o.value = zero
		o.present = false
		return nil
	}
	var val T
	if err := json.Unmarshal(trimmed, &val); err != nil {
		return err
	}
	o.value = val
	o.present = true
	return nil
}

// MapOptional transforms o using fn if present, or returns None[R]() if absent.
func MapOptional[T any, R any](o Optional[T], fn func(T) R) Optional[R] {
	if !o.present {
		return None[R]()
	}
	return Some(fn(o.value))
}

// Outcome represents either a successful value of type T or an error, useful in batch and settled parallel processing.
type Outcome[T any] struct {
	Value T
	Err   error
}

// Ok constructs a successful Outcome[T].
func Ok[T any](v T) Outcome[T] {
	return Outcome[T]{Value: v}
}

// Err constructs a failed Outcome[T].
func Err[T any](err error) Outcome[T] {
	return Outcome[T]{Err: err}
}

// IsOk reports whether the Outcome succeeded.
func (o Outcome[T]) IsOk() bool {
	return o.Err == nil
}

// Unwrap returns (Value, Err).
func (o Outcome[T]) Unwrap() (T, error) {
	return o.Value, o.Err
}

// StageError wraps a pipeline step failure with the stage name and 0-based stage index.
type StageError struct {
	StageName  string
	StageIndex int
	Err        error
}

func (e *StageError) Error() string {
	return fmt.Sprintf("pipeline stage %d (%s) failed: %v", e.StageIndex, e.StageName, e.Err)
}

func (e *StageError) Unwrap() error {
	return e.Err
}

// StepFunc is a context-aware transformation step in a Pipeline[T].
type StepFunc[T any] func(ctx context.Context, val T) (T, error)

// Stage represents a named step in a Pipeline[T].
type Stage[T any] struct {
	Name string
	Fn   StepFunc[T]
}

// Pipeline is a reusable, immutable or composable sequence of typed transformation stages.
type Pipeline[T any] struct {
	stages   []Stage[T]
	fallback func(ctx context.Context, input T, err error) (T, error)
}

// NewPipeline creates a typed Pipeline[T] with optional initial stages.
func NewPipeline[T any](stages ...Stage[T]) *Pipeline[T] {
	cp := make([]Stage[T], len(stages))
	copy(cp, stages)
	return &Pipeline[T]{stages: cp}
}

// Pipe appends a named transformation step to the pipeline.
func (p *Pipeline[T]) Pipe(name string, fn StepFunc[T]) *Pipeline[T] {
	if fn == nil {
		return p
	}
	if name == "" {
		name = fmt.Sprintf("stage_%d", len(p.stages))
	}
	p.stages = append(p.stages, Stage[T]{Name: name, Fn: fn})
	return p
}

// When appends a conditional transformation step that executes only when cond(val) is true.
func (p *Pipeline[T]) When(name string, cond func(T) bool, fn StepFunc[T]) *Pipeline[T] {
	return p.Pipe(name, func(ctx context.Context, val T) (T, error) {
		if cond != nil && !cond(val) {
			return val, nil
		}
		return fn(ctx, val)
	})
}

// Tap appends a side-effect / observation hook that inspects val without modifying it.
func (p *Pipeline[T]) Tap(name string, hook func(ctx context.Context, val T) error) *Pipeline[T] {
	return p.Pipe(name, func(ctx context.Context, val T) (T, error) {
		if hook != nil {
			if err := hook(ctx, val); err != nil {
				return val, err
			}
		}
		return val, nil
	})
}

// WithFallback registers an error recovery handler invoked if any stage returns an error.
func (p *Pipeline[T]) WithFallback(fn func(ctx context.Context, input T, err error) (T, error)) *Pipeline[T] {
	p.fallback = fn
	return p
}

// Execute runs all stages sequentially, checking context cancellation before each stage.
func (p *Pipeline[T]) Execute(ctx context.Context, initial T) (T, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	cur := initial
	for i, st := range p.stages {
		if err := ctx.Err(); err != nil {
			return cur, err
		}
		next, err := st.Fn(ctx, cur)
		if err != nil {
			stErr := &StageError{
				StageName:  st.Name,
				StageIndex: i,
				Err:        err,
			}
			if p.fallback != nil {
				return p.fallback(ctx, initial, stErr)
			}
			return cur, stErr
		}
		cur = next
	}
	return cur, nil
}
