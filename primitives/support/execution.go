package support

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"sync"
	"time"
)

// ParallelMap applies fn to each element of items using at most concurrency workers,
// preserving exact input index ordering in the returned slice.
// If any invocation returns an error or panics, remaining unstarted items are cancelled
// and the first error is returned.
func ParallelMap[T any, R any](ctx context.Context, items []T, concurrency int, fn func(context.Context, int, T) (R, error)) ([]R, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	n := len(items)
	if n == 0 {
		return nil, nil
	}
	if concurrency <= 0 {
		concurrency = 4
	}
	if concurrency > n {
		concurrency = n
	}

	out := make([]R, n)
	workCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	var (
		nextIdx uint64
		idxMu   sync.Mutex
		errOnce sync.Once
		firstErr error
		wg      sync.WaitGroup
	)

	claimNext := func() (int, bool) {
		idxMu.Lock()
		i := int(nextIdx)
		if i >= n {
			idxMu.Unlock()
			return 0, false
		}
		nextIdx++
		idxMu.Unlock()
		return i, true
	}

	for w := 0; w < concurrency; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				if workCtx.Err() != nil {
					return
				}
				idx, ok := claimNext()
				if !ok {
					return
				}
				res, err := invokeSafe(workCtx, idx, items[idx], fn)
				if err != nil {
					errOnce.Do(func() {
						firstErr = err
						cancel()
					})
					return
				}
				out[idx] = res
			}
		}()
	}

	wg.Wait()
	if firstErr != nil {
		return nil, firstErr
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// ParallelMapSettled applies fn to every element of items using at most concurrency workers,
// returning an ordered slice of Outcome[R] without cancelling sibling items when an individual item fails.
func ParallelMapSettled[T any, R any](ctx context.Context, items []T, concurrency int, fn func(context.Context, int, T) (R, error)) []Outcome[R] {
	if ctx == nil {
		ctx = context.Background()
	}
	n := len(items)
	if n == 0 {
		return nil
	}
	if concurrency <= 0 {
		concurrency = 4
	}
	if concurrency > n {
		concurrency = n
	}

	out := make([]Outcome[R], n)
	var (
		nextIdx int
		idxMu   sync.Mutex
		wg      sync.WaitGroup
	)

	for w := 0; w < concurrency; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				idxMu.Lock()
				idx := nextIdx
				if idx >= n {
					idxMu.Unlock()
					return
				}
				nextIdx++
				idxMu.Unlock()

				if err := ctx.Err(); err != nil {
					out[idx] = Err[R](err)
					continue
				}
				res, err := invokeSafe(ctx, idx, items[idx], fn)
				if err != nil {
					out[idx] = Err[R](err)
				} else {
					out[idx] = Ok(res)
				}
			}
		}()
	}
	wg.Wait()
	return out
}

func invokeSafe[T any, R any](ctx context.Context, idx int, item T, fn func(context.Context, int, T) (R, error)) (res R, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("support: panic in parallel worker at index %d: %v", idx, r)
		}
	}()
	return fn(ctx, idx, item)
}

// ProcessBatches processes items sequentially in chunks of at most batchSize, checking context cancellation between batches.
func ProcessBatches[T any](ctx context.Context, items []T, batchSize int, fn func(ctx context.Context, batchIndex int, batch []T) error) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if batchSize <= 0 {
		batchSize = 100
	}
	chunks := Chunk(items, batchSize)
	for i, batch := range chunks {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := fn(ctx, i, batch); err != nil {
			return err
		}
	}
	return nil
}

// Batcher buffers items up to MaxBatchSize and flushes them synchronously when full or on explicit Flush/Close.
type Batcher[T any] struct {
	mu           sync.Mutex
	maxBatchSize int
	buf          []T
	flushFn      func(context.Context, []T) error
	closed       bool
}

// NewBatcher constructs a thread-safe Batcher[T] that flushes whenever maxBatchSize items accumulate.
func NewBatcher[T any](maxBatchSize int, flushFn func(context.Context, []T) error) *Batcher[T] {
	if maxBatchSize <= 0 {
		maxBatchSize = 64
	}
	return &Batcher[T]{
		maxBatchSize: maxBatchSize,
		buf:          make([]T, 0, maxBatchSize),
		flushFn:      flushFn,
	}
}

// Add appends item to the batch buffer, triggering an immediate flush if MaxBatchSize is reached.
func (b *Batcher[T]) Add(ctx context.Context, item T) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return errors.New("support: batcher is closed")
	}
	b.buf = append(b.buf, item)
	if len(b.buf) < b.maxBatchSize {
		b.mu.Unlock()
		return nil
	}
	batch := make([]T, len(b.buf))
	copy(batch, b.buf)
	b.buf = b.buf[:0]
	b.mu.Unlock()

	if b.flushFn != nil {
		return b.flushFn(ctx, batch)
	}
	return nil
}

// Flush flushes any buffered items immediately.
func (b *Batcher[T]) Flush(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	b.mu.Lock()
	if len(b.buf) == 0 {
		b.mu.Unlock()
		return nil
	}
	batch := make([]T, len(b.buf))
	copy(batch, b.buf)
	b.buf = b.buf[:0]
	b.mu.Unlock()

	if b.flushFn != nil {
		return b.flushFn(ctx, batch)
	}
	return nil
}

// Close marks the Batcher as closed and flushes any remaining buffered items.
func (b *Batcher[T]) Close(ctx context.Context) error {
	b.mu.Lock()
	b.closed = true
	b.mu.Unlock()
	return b.Flush(ctx)
}

// RetryPolicy configures Retry[T] execution.
type RetryPolicy struct {
	MaxAttempts int
	BaseDelay   time.Duration
	MaxDelay    time.Duration
	Jitter      bool
	RetryIf     func(error) bool
}

// Retry executes fn up to policy.MaxAttempts times with exponential backoff, optional jitter,
// and context cancellation awareness.
func Retry[T any](ctx context.Context, policy RetryPolicy, fn func(ctx context.Context, attempt int) (T, error)) (T, error) {
	var zero T
	if ctx == nil {
		ctx = context.Background()
	}
	maxAttempts := policy.MaxAttempts
	if maxAttempts <= 0 {
		maxAttempts = 3
	}
	baseDelay := policy.BaseDelay
	if baseDelay <= 0 {
		baseDelay = 10 * time.Millisecond
	}
	maxDelay := policy.MaxDelay
	if maxDelay <= 0 {
		maxDelay = time.Second
	}

	var lastErr error
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return zero, err
		}
		val, err := fn(ctx, attempt)
		if err == nil {
			return val, nil
		}
		lastErr = err
		if policy.RetryIf != nil && !policy.RetryIf(err) {
			return zero, err
		}
		if attempt == maxAttempts {
			break
		}

		delay := baseDelay * time.Duration(1<<uint(minInt(attempt-1, 16)))
		if delay > maxDelay {
			delay = maxDelay
		}
		if policy.Jitter && delay > 0 {
			delay = jitterDuration(delay)
		}

		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return zero, ctx.Err()
		case <-timer.C:
		}
	}
	return zero, lastErr
}

func jitterDuration(d time.Duration) time.Duration {
	half := int64(d) / 2
	if half <= 0 {
		return d
	}
	var b [8]byte
	_, _ = rand.Read(b[:])
	rnd := int64(binary.LittleEndian.Uint64(b[:]) % uint64(half))
	return time.Duration(half + rnd)
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

type flightCall[V any] struct {
	wg     sync.WaitGroup
	val    V
	err    error
	shared bool
}

// Group is a generic singleflight deduplicator that coalesces concurrent calls for the same key K.
type Group[K comparable, V any] struct {
	mu    sync.Mutex
	calls map[K]*flightCall[V]
}

// NewGroup creates a new singleflight Group[K, V].
func NewGroup[K comparable, V any]() *Group[K, V] {
	return &Group[K, V]{
		calls: make(map[K]*flightCall[V]),
	}
}

// Do executes fn once for a given key K among concurrent callers, returning (value, err, shared).
func (g *Group[K, V]) Do(ctx context.Context, key K, fn func(context.Context) (V, error)) (V, error, bool) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		var zero V
		return zero, err, false
	}

	g.mu.Lock()
	if g.calls == nil {
		g.calls = make(map[K]*flightCall[V])
	}
	if c, exists := g.calls[key]; exists {
		c.shared = true
		g.mu.Unlock()

		done := make(chan struct{})
		go func() {
			c.wg.Wait()
			close(done)
		}()
		select {
		case <-ctx.Done():
			var zero V
			return zero, ctx.Err(), true
		case <-done:
			return c.val, c.err, true
		}
	}

	c := &flightCall[V]{}
	c.wg.Add(1)
	g.calls[key] = c
	g.mu.Unlock()

	c.val, c.err = fn(ctx)
	c.wg.Done()

	g.mu.Lock()
	delete(g.calls, key)
	shared := c.shared
	g.mu.Unlock()

	return c.val, c.err, shared
}
