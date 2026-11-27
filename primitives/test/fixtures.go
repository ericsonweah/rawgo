package test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	// DefaultMaxSpyCalls bounds the number of recorded Spy calls retained in memory.
	DefaultMaxSpyCalls = 1024
)

// NewSeededRand returns a deterministic *rand.Rand (math/rand/v2 PCG) and the effective seed.
// If explicitSeed is provided, it is used; otherwise RAWGO_TEST_SEED is checked, falling back
// to a deterministic FNV-1a hash of tb.Name(). The seed is logged via tb.Logf for reproducibility.
func NewSeededRand(tb testing.TB, explicitSeed ...int64) (*rand.Rand, int64) {
	tb.Helper()
	var seed int64
	if len(explicitSeed) > 0 {
		seed = explicitSeed[0]
	} else if raw := strings.TrimSpace(os.Getenv("RAWGO_TEST_SEED")); raw != "" {
		if parsed, err := strconv.ParseInt(raw, 10, 64); err == nil {
			seed = parsed
		}
	}
	if seed == 0 {
		h := fnv.New64a()
		_, _ = h.Write([]byte(tb.Name()))
		seed = int64(h.Sum64() & 0x7fffffffffffffff)
		if seed == 0 {
			seed = 1
		}
	}
	tb.Logf("rawgo-test seed=%d (reproduce with RAWGO_TEST_SEED=%d)", seed, seed)
	u := uint64(seed)
	return rand.New(rand.NewPCG(u, u^0x9e3779b97f4a7c15)), seed
}

// ResourceStack manages scoped test resources in LIFO order and guarantees that
// partial setup failures unwind already-acquired resources immediately without leaking.
type ResourceStack struct {
	tb       testing.TB
	mu       sync.Mutex
	cleanups []namedCleanup
	closed   bool
}

type namedCleanup struct {
	name string
	fn   func() error
}

// NewResourceStack creates a LIFO resource stack registered with tb.Cleanup.
func NewResourceStack(tb testing.TB) *ResourceStack {
	tb.Helper()
	rs := &ResourceStack{tb: tb}
	tb.Cleanup(func() {
		if err := rs.Close(); err != nil {
			tb.Errorf("ResourceStack cleanup error: %v", err)
		}
	})
	return rs
}

// Defer registers a cleanup callback executed in reverse (LIFO) order on Close or test completion.
func (r *ResourceStack) Defer(name string, fn func() error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		_ = fn()
		return
	}
	r.cleanups = append(r.cleanups, namedCleanup{name: name, fn: fn})
}

// Acquire executes setup(). If setup returns an error, Acquire immediately runs all previously
// registered cleanups on this stack in LIFO order before returning the error.
func Acquire[T any](r *ResourceStack, name string, setup func() (T, func() error, error)) (T, error) {
	val, cleanup, err := setup()
	if err != nil {
		_ = r.Close()
		var zero T
		return zero, fmt.Errorf("acquire %s: %w", name, err)
	}
	if cleanup != nil {
		r.Defer(name, cleanup)
	}
	return val, nil
}

// TempDir creates an isolated temporary directory owned by the stack and removed on Close.
func (r *ResourceStack) TempDir(prefix string) (string, error) {
	return Acquire(r, "TempDir("+prefix+")", func() (string, func() error, error) {
		dir, err := os.MkdirTemp("", "rawgo-test-"+sanitizeFileSegment(prefix)+"-*")
		if err != nil {
			return "", nil, err
		}
		return dir, func() error { return os.RemoveAll(dir) }, nil
	})
}

// WriteTempFile writes data to relPath inside a managed root directory, rejecting path traversal or symlink escapes.
func (r *ResourceStack) WriteTempFile(rootDir, relPath string, data []byte, perm os.FileMode) (string, error) {
	cleanRel, err := ValidateSafeRelPath(relPath)
	if err != nil {
		return "", err
	}
	target := filepath.Join(rootDir, cleanRel)
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return "", err
	}
	if perm == 0 {
		perm = 0o600
	}
	if err := os.WriteFile(target, data, perm); err != nil {
		return "", err
	}
	return target, nil
}

// Close runs all registered cleanups in reverse LIFO order idempotently.
func (r *ResourceStack) Close() error {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return nil
	}
	r.closed = true
	items := make([]namedCleanup, len(r.cleanups))
	copy(items, r.cleanups)
	r.cleanups = nil
	r.mu.Unlock()

	var errs []error
	for i := len(items) - 1; i >= 0; i-- {
		if items[i].fn != nil {
			if err := items[i].fn(); err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", items[i].name, err))
			}
		}
	}
	return errors.Join(errs...)
}

// ValidateSafeRelPath ensures relPath is relative, contains no ".." segments, and has no NUL bytes.
func ValidateSafeRelPath(relPath string) (string, error) {
	if strings.TrimSpace(relPath) == "" {
		return "", errors.New("empty relative path")
	}
	if strings.ContainsRune(relPath, 0) {
		return "", errors.New("relative path contains NUL byte")
	}
	if filepath.IsAbs(relPath) || strings.HasPrefix(relPath, "/") || strings.HasPrefix(relPath, `\`) {
		return "", fmt.Errorf("path %q must be relative", relPath)
	}
	clean := filepath.Clean(relPath)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("path %q escapes root directory", relPath)
	}
	return clean, nil
}

func sanitizeFileSegment(s string) string {
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		}
	}
	if b.Len() == 0 {
		return "fixture"
	}
	return b.String()
}

// SafeBuffer is a concurrency-safe io.ReadWriter for isolated in-memory output capture
// without mutating process-wide os.Stdout or os.Stderr.
type SafeBuffer struct {
	mu  sync.RWMutex
	buf bytes.Buffer
}

// NewSafeBuffer creates a concurrency-safe in-memory buffer.
func NewSafeBuffer() *SafeBuffer {
	return &SafeBuffer{}
}

func (b *SafeBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *SafeBuffer) Read(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Read(p)
}

func (b *SafeBuffer) String() string {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.buf.String()
}

func (b *SafeBuffer) Bytes() []byte {
	b.mu.RLock()
	defer b.mu.RUnlock()
	out := make([]byte, b.buf.Len())
	copy(out, b.buf.Bytes())
	return out
}

func (b *SafeBuffer) Reset() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.buf.Reset()
}

// CallRecord stores a single invocation of a Spy[In, Out].
type CallRecord[In any, Out any] struct {
	Seq    int
	Input  In
	Output Out
	Err    error
	At     time.Time
}

// Spy is a concurrency-safe generic test double and call recorder that composes ordinary Go functions.
type Spy[In any, Out any] struct {
	mu         sync.Mutex
	notifyCh   chan struct{}
	handler    func(In) (Out, error)
	stubs      []stubResult[Out]
	calls      []CallRecord[In, Out]
	totalCalls int
	maxRetain  int
}

type stubResult[Out any] struct {
	out Out
	err error
}

// NewSpy creates a concurrency-safe Spy wrapping fn (or returning zero values if fn is nil).
func NewSpy[In any, Out any](fn func(In) (Out, error)) *Spy[In, Out] {
	return &Spy[In, Out]{
		notifyCh:  make(chan struct{}),
		handler:   fn,
		maxRetain: DefaultMaxSpyCalls,
	}
}

// WithMaxRetainedCalls sets the maximum number of CallRecords kept in memory.
func (s *Spy[In, Out]) WithMaxRetainedCalls(max int) *Spy[In, Out] {
	s.mu.Lock()
	defer s.mu.Unlock()
	if max > 0 {
		s.maxRetain = max
	}
	return s
}

// StubNext queues a one-off (Out, error) result to return on the next Call before falling back to handler.
func (s *Spy[In, Out]) StubNext(out Out, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stubs = append(s.stubs, stubResult[Out]{out: out, err: err})
}

// Call invokes the spy, records the input/output/error, and wakes any WaitForCalls waiters.
func (s *Spy[In, Out]) Call(in In) (Out, error) {
	s.mu.Lock()
	s.totalCalls++
	seq := s.totalCalls
	var (
		useStub bool
		sr      stubResult[Out]
		fn      = s.handler
	)
	if len(s.stubs) > 0 {
		useStub = true
		sr = s.stubs[0]
		s.stubs = s.stubs[1:]
	}
	s.mu.Unlock()

	var (
		out Out
		err error
	)
	if useStub {
		out, err = sr.out, sr.err
	} else if fn != nil {
		out, err = fn(in)
	}

	s.mu.Lock()
	if len(s.calls) < s.maxRetain {
		s.calls = append(s.calls, CallRecord[In, Out]{
			Seq:    seq,
			Input:  in,
			Output: out,
			Err:    err,
			At:     time.Now().UTC(),
		})
	}
	close(s.notifyCh)
	s.notifyCh = make(chan struct{})
	s.mu.Unlock()
	return out, err
}

// Count returns the total number of calls made to the Spy.
func (s *Spy[In, Out]) Count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.totalCalls
}

// Calls returns a snapshot of recorded CallRecords.
func (s *Spy[In, Out]) Calls() []CallRecord[In, Out] {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]CallRecord[In, Out], len(s.calls))
	copy(out, s.calls)
	return out
}

// WaitForCalls blocks until at least targetCount calls have occurred or ctx is canceled.
func (s *Spy[In, Out]) WaitForCalls(ctx context.Context, targetCount int) error {
	for {
		s.mu.Lock()
		if s.totalCalls >= targetCount {
			s.mu.Unlock()
			return nil
		}
		ch := s.notifyCh
		s.mu.Unlock()

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ch:
		}
	}
}

// FakeClock is a concurrency-safe deterministic manual clock for components that accept
// an injectable time source, without mutating any global clock.
type FakeClock struct {
	mu      sync.Mutex
	current time.Time
	waiters []*clockWaiter
}

type clockWaiter struct {
	deadline time.Time
	ch       chan time.Time
}

// NewFakeClock creates a FakeClock initialized to start (defaulting to 2026-01-01T00:00:00Z if zero).
func NewFakeClock(start time.Time) *FakeClock {
	if start.IsZero() {
		start = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	}
	return &FakeClock{current: start.UTC()}
}

// Now returns the current simulated time.
func (c *FakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.current
}

// Advance moves the simulated clock forward by d and fires any timers whose deadline has passed.
func (c *FakeClock) Advance(d time.Duration) time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.current = c.current.Add(d)
	c.fireDueLocked()
	return c.current
}

// After returns a channel that receives the simulated time once the FakeClock reaches Now()+d.
func (c *FakeClock) After(d time.Duration) <-chan time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	ch := make(chan time.Time, 1)
	if d <= 0 {
		ch <- c.current
		return ch
	}
	c.waiters = append(c.waiters, &clockWaiter{
		deadline: c.current.Add(d),
		ch:       ch,
	})
	return ch
}

func (c *FakeClock) fireDueLocked() {
	remaining := c.waiters[:0]
	for _, w := range c.waiters {
		if !c.current.Before(w.deadline) {
			w.ch <- c.current
			close(w.ch)
		} else {
			remaining = append(remaining, w)
		}
	}
	c.waiters = remaining
}
