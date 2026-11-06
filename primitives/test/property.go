package test

import (
	"fmt"
	"math/rand/v2"
	"testing"
)

const (
	// DefaultPropertyIterations is the default number of inputs tested by CheckProperty.
	DefaultPropertyIterations = 100
	// DefaultMaxShrinkSteps bounds counterexample shrinking work.
	DefaultMaxShrinkSteps = 64
)

// Generator produces random test inputs of type T from a seeded *rand.Rand and offers
// deterministic shrinking candidates when a property fails.
type Generator[T any] struct {
	Sample func(rng *rand.Rand, size int) T
	Shrink func(val T) []T
}

// PropertyConfig configures CheckProperty execution.
type PropertyConfig struct {
	Iterations     int
	Seed           int64
	MaxShrinkSteps int
}

// PropertyOption customizes PropertyConfig.
type PropertyOption func(*PropertyConfig)

// WithIterations sets the number of generated test cases for CheckProperty.
func WithIterations(n int) PropertyOption {
	return func(c *PropertyConfig) {
		if n > 0 {
			c.Iterations = n
		}
	}
}

// WithPropertySeed sets an explicit deterministic PRNG seed for CheckProperty.
func WithPropertySeed(seed int64) PropertyOption {
	return func(c *PropertyConfig) {
		c.Seed = seed
	}
}

// WithMaxShrinkSteps bounds the number of shrinking steps when simplifying a counterexample.
func WithMaxShrinkSteps(steps int) PropertyOption {
	return func(c *PropertyConfig) {
		if steps >= 0 {
			c.MaxShrinkSteps = steps
		}
	}
}

// PropertyFailure records a counterexample discovered by CheckProperty.
type PropertyFailure[T any] struct {
	Iteration     int
	Seed          int64
	OriginalInput T
	ShrunkInput   T
	ShrinkSteps   int
	OriginalError error
	ShrunkError   error
}

// CheckProperty runs prop across bounded generated inputs, shrinks any failing counterexample
// deterministically, and reports the seed and minimal failing value to tb.
func CheckProperty[T any](tb testing.TB, gen Generator[T], prop func(T) error, opts ...PropertyOption) bool {
	tb.Helper()
	failure, ok := RunProperty(tb, gen, prop, opts...)
	if ok {
		return true
	}
	reportFailure(tb, false, fmt.Sprintf(
		"[CheckProperty] failed at iteration %d (seed=%d, reproduce with WithPropertySeed(%d) or RAWGO_TEST_SEED=%d):\n  shrunk input (%d steps): %#v\n  shrunk error:            %v\n  original input:          %#v\n  original error:          %v",
		failure.Iteration, failure.Seed, failure.Seed, failure.Seed,
		failure.ShrinkSteps, failure.ShrunkInput, failure.ShrunkError,
		failure.OriginalInput, failure.OriginalError,
	))
	return false
}

// RunProperty executes a property check and returns (*PropertyFailure[T], false) on failure or (nil, true) on pass.
func RunProperty[T any](tb testing.TB, gen Generator[T], prop func(T) error, opts ...PropertyOption) (*PropertyFailure[T], bool) {
	tb.Helper()
	cfg := PropertyConfig{
		Iterations:     DefaultPropertyIterations,
		MaxShrinkSteps: DefaultMaxShrinkSteps,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	var (
		rng  *rand.Rand
		seed int64
	)
	if cfg.Seed != 0 {
		rng, seed = NewSeededRand(tb, cfg.Seed)
	} else {
		rng, seed = NewSeededRand(tb)
	}

	for i := 0; i < cfg.Iterations; i++ {
		if err := tb.Context().Err(); err != nil {
			return &PropertyFailure[T]{
				Iteration:     i,
				Seed:          seed,
				OriginalError: err,
				ShrunkError:   err,
			}, false
		}
		size := (i % 64) + 1
		input := gen.Sample(rng, size)
		if err := prop(input); err != nil {
			shrunk, shrunkErr, steps := shrinkCounterexample(input, err, gen.Shrink, prop, cfg.MaxShrinkSteps)
			return &PropertyFailure[T]{
				Iteration:     i + 1,
				Seed:          seed,
				OriginalInput: input,
				ShrunkInput:   shrunk,
				ShrinkSteps:   steps,
				OriginalError: err,
				ShrunkError:   shrunkErr,
			}, false
		}
	}
	return nil, true
}

func shrinkCounterexample[T any](initial T, initialErr error, shrinkFn func(T) []T, prop func(T) error, maxSteps int) (T, error, int) {
	if shrinkFn == nil || maxSteps <= 0 {
		return initial, initialErr, 0
	}
	cur := initial
	curErr := initialErr
	steps := 0
	for steps < maxSteps {
		candidates := shrinkFn(cur)
		advanced := false
		for _, cand := range candidates {
			if err := prop(cand); err != nil {
				cur = cand
				curErr = err
				steps++
				advanced = true
				break
			}
		}
		if !advanced {
			break
		}
	}
	return cur, curErr, steps
}

// GenIntRange generates integers in [minVal, maxVal] and shrinks toward 0 (or the nearest bound).
func GenIntRange(minVal, maxVal int) Generator[int] {
	if maxVal < minVal {
		minVal, maxVal = maxVal, minVal
	}
	return Generator[int]{
		Sample: func(rng *rand.Rand, _ int) int {
			if minVal == maxVal {
				return minVal
			}
			span := uint64(maxVal - minVal + 1)
			return minVal + int(rng.Uint64N(span))
		},
		Shrink: func(v int) []int {
			target := 0
			if minVal > 0 {
				target = minVal
			} else if maxVal < 0 {
				target = maxVal
			}
			if v == target {
				return nil
			}
			var out []int
			out = append(out, target)
			diff := v - target
			for half := diff / 2; half != 0; half /= 2 {
				cand := v - half
				if cand >= minVal && cand <= maxVal && cand != v {
					out = append(out, cand)
				}
			}
			if v > target && v-1 >= minVal {
				out = append(out, v-1)
			} else if v < target && v+1 <= maxVal {
				out = append(out, v+1)
			}
			return out
		},
	}
}

// GenStringASCII generates printable ASCII strings up to maxLen and shrinks by halving and character deletion.
func GenStringASCII(maxLen int) Generator[string] {
	if maxLen <= 0 {
		maxLen = 32
	}
	const alphabet = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_-./:"
	return Generator[string]{
		Sample: func(rng *rand.Rand, size int) string {
			limit := size
			if limit > maxLen {
				limit = maxLen
			}
			n := rng.IntN(limit + 1)
			buf := make([]byte, n)
			for i := range buf {
				buf[i] = alphabet[rng.IntN(len(alphabet))]
			}
			return string(buf)
		},
		Shrink: func(s string) []string {
			if len(s) == 0 {
				return nil
			}
			var out []string
			out = append(out, "")
			if len(s) > 1 {
				out = append(out, s[:len(s)/2], s[len(s)/2:])
			}
			for i := 0; i < len(s) && len(out) < 16; i++ {
				out = append(out, s[:i]+s[i+1:])
			}
			return out
		},
	}
}

// GenSlice generates slices of elements from elemGen up to maxLen and shrinks by halving and element shrinking.
func GenSlice[T any](elemGen Generator[T], maxLen int) Generator[[]T] {
	if maxLen <= 0 {
		maxLen = 32
	}
	return Generator[[]T]{
		Sample: func(rng *rand.Rand, size int) []T {
			limit := size
			if limit > maxLen {
				limit = maxLen
			}
			n := rng.IntN(limit + 1)
			out := make([]T, n)
			for i := range out {
				out[i] = elemGen.Sample(rng, size)
			}
			return out
		},
		Shrink: func(xs []T) [][]T {
			if len(xs) == 0 {
				return nil
			}
			var out [][]T
			out = append(out, []T{})
			if len(xs) > 1 {
				out = append(out, append([]T(nil), xs[:len(xs)/2]...), append([]T(nil), xs[len(xs)/2:]...))
			}
			for i := 0; i < len(xs) && len(out) < 12; i++ {
				shrunk := make([]T, 0, len(xs)-1)
				shrunk = append(shrunk, xs[:i]...)
				shrunk = append(shrunk, xs[i+1:]...)
				out = append(out, shrunk)
			}
			if elemGen.Shrink != nil {
				for i, item := range xs {
					for _, sItem := range elemGen.Shrink(item) {
						cp := append([]T(nil), xs...)
						cp[i] = sItem
						out = append(out, cp)
						if len(out) >= 24 {
							return out
						}
					}
				}
			}
			return out
		},
	}
}

// SeedAndFuzzStrings registers all seeds with f.Add and runs f.Fuzz with fn.
func SeedAndFuzzStrings(f *testing.F, seeds []string, fn func(t *testing.T, input string)) {
	f.Helper()
	for _, s := range seeds {
		f.Add(s)
	}
	f.Fuzz(fn)
}

// AssertMaxAllocs measures the average allocations per run of fn over runs iterations
// (via testing.AllocsPerRun) and fails tb if the average exceeds maxAllocs.
// Note: Because Go's runtime allocation counters are process-wide, the calling test
// must not call t.Parallel(). If called while parallel tests are active, AssertMaxAllocs
// catches the stdlib panic and reports a descriptive failure instead of crashing the binary.
func AssertMaxAllocs(tb testing.TB, maxAllocs float64, runs int, fn func(), msgAndArgs ...any) bool {
	tb.Helper()
	if runs <= 0 {
		runs = 100
	}
	var (
		avg      float64
		panicked any
	)
	func() {
		defer func() {
			panicked = recover()
		}()
		avg = testing.AllocsPerRun(runs, fn)
	}()
	if panicked != nil {
		reportFailure(tb, false, formatSimpleFailure("AssertMaxAllocs", fmt.Sprintf("testing.AllocsPerRun panicked (%v): do not call t.Parallel() in tests using AssertMaxAllocs", panicked), msgAndArgs...))
		return false
	}
	if avg <= maxAllocs {
		return true
	}
	reportFailure(tb, false, formatSimpleFailure("AssertMaxAllocs", fmt.Sprintf("allocations per run %v exceeded budget %v", avg, maxAllocs), msgAndArgs...))
	return false
}
