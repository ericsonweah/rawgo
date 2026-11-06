package test

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

// RunSyncBubble runs fn inside Go 1.27's native testing/synctest isolated concurrency bubble
// with a synthetic clock (starting at 2000-01-01T00:00:00Z) that advances instantaneously
// whenever all goroutines in the bubble are durably blocked.
//
// Scope restriction: Do not use real network sockets, external OS processes, or goroutines
// woken from outside the bubble inside fn. Use net.Pipe() or in-memory channels instead.
func RunSyncBubble(t *testing.T, fn func(t *testing.T)) {
	t.Helper()
	synctest.Test(t, func(inner *testing.T) {
		inner.Helper()
		fn(inner)
	})
}

// WaitBubble blocks inside a RunSyncBubble execution until all other goroutines in the
// bubble are durably blocked (wrapping testing/synctest.Wait).
func WaitBubble() {
	synctest.Wait()
}

// Eventually polls cond at interval until it returns (true, nil) or timeout (or tb.Context()) expires.
// It never uses blind sleeps: it evaluates cond immediately on entry before waiting on a ticker.
func Eventually(tb testing.TB, cond func(ctx context.Context) (bool, error), timeout, interval time.Duration, msgAndArgs ...any) bool {
	tb.Helper()
	if timeout <= 0 {
		timeout = time.Second
	}
	if interval <= 0 {
		interval = 10 * time.Millisecond
	}
	ctx, cancel := context.WithTimeout(tb.Context(), timeout)
	defer cancel()

	var (
		lastErr error
		polls   int
	)
	check := func() bool {
		polls++
		ok, err := cond(ctx)
		lastErr = err
		return err == nil && ok
	}
	if check() {
		return true
	}

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			detail := fmt.Sprintf("condition not satisfied within %s (%d polls)", timeout, polls)
			if lastErr != nil {
				detail += fmt.Sprintf("; last error: %v", lastErr)
			}
			reportFailure(tb, false, formatSimpleFailure("Eventually", detail, msgAndArgs...))
			return false
		case <-ticker.C:
			if check() {
				return true
			}
		}
	}
}

// RequireEventually polls cond via Eventually and stops the current test on timeout.
func RequireEventually(tb testing.TB, cond func(ctx context.Context) (bool, error), timeout, interval time.Duration, msgAndArgs ...any) {
	tb.Helper()
	if !Eventually(tb, cond, timeout, interval, msgAndArgs...) {
		failNowSafe(tb)
	}
}

// Consistently verifies that cond remains (true, nil) across every poll over duration at interval.
func Consistently(tb testing.TB, cond func(ctx context.Context) (bool, error), duration, interval time.Duration, msgAndArgs ...any) bool {
	tb.Helper()
	if duration <= 0 {
		duration = 100 * time.Millisecond
	}
	if interval <= 0 {
		interval = 10 * time.Millisecond
	}
	ctx, cancel := context.WithTimeout(tb.Context(), duration)
	defer cancel()

	polls := 0
	check := func() (bool, error) {
		polls++
		return cond(ctx)
	}
	if ok, err := check(); !ok || err != nil {
		reportFailure(tb, false, formatSimpleFailure("Consistently", fmt.Sprintf("failed on initial check (ok=%v, err=%v)", ok, err), msgAndArgs...))
		return false
	}

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			if tb.Context().Err() != nil {
				reportFailure(tb, false, formatSimpleFailure("Consistently", fmt.Sprintf("parent test context canceled: %v", tb.Context().Err()), msgAndArgs...))
				return false
			}
			return true
		case <-ticker.C:
			if ok, err := check(); !ok || err != nil {
				reportFailure(tb, false, formatSimpleFailure("Consistently", fmt.Sprintf("invariant violated at poll #%d (ok=%v, err=%v)", polls, ok, err), msgAndArgs...))
				return false
			}
		}
	}
}

// RecvWithin waits up to timeout (or tb.Context() cancellation) to receive a value from ch.
func RecvWithin[T any](tb testing.TB, ch <-chan T, timeout time.Duration, msgAndArgs ...any) (T, bool) {
	tb.Helper()
	if timeout <= 0 {
		timeout = time.Second
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()

	select {
	case v, ok := <-ch:
		if !ok {
			var zero T
			reportFailure(tb, false, formatSimpleFailure("RecvWithin", "channel closed before delivering a value", msgAndArgs...))
			return zero, false
		}
		return v, true
	case <-tb.Context().Done():
		var zero T
		reportFailure(tb, false, formatSimpleFailure("RecvWithin", fmt.Sprintf("test context canceled while waiting on channel: %v", tb.Context().Err()), msgAndArgs...))
		return zero, false
	case <-timer.C:
		var zero T
		reportFailure(tb, false, formatSimpleFailure("RecvWithin", fmt.Sprintf("timed out after %s waiting on channel", timeout), msgAndArgs...))
		return zero, false
	}
}

// RequireRecvWithin waits for a value from ch and stops the test if it times out or closes empty.
func RequireRecvWithin[T any](tb testing.TB, ch <-chan T, timeout time.Duration, msgAndArgs ...any) T {
	tb.Helper()
	v, ok := RecvWithin(tb, ch, timeout, msgAndArgs...)
	if !ok {
		failNowSafe(tb)
	}
	return v
}

// AssertNoRecv verifies that no value is received on ch during quietWindow (and ch is not closed).
func AssertNoRecv[T any](tb testing.TB, ch <-chan T, quietWindow time.Duration, msgAndArgs ...any) bool {
	tb.Helper()
	if quietWindow <= 0 {
		quietWindow = 25 * time.Millisecond
	}
	timer := time.NewTimer(quietWindow)
	defer timer.Stop()

	select {
	case v, ok := <-ch:
		if !ok {
			reportFailure(tb, false, formatSimpleFailure("AssertNoRecv", "channel unexpectedly closed during quiet window", msgAndArgs...))
			return false
		}
		reportFailure(tb, false, formatSimpleFailure("AssertNoRecv", fmt.Sprintf("unexpectedly received %#v during %s quiet window", v, quietWindow), msgAndArgs...))
		return false
	case <-tb.Context().Done():
		reportFailure(tb, false, formatSimpleFailure("AssertNoRecv", fmt.Sprintf("test context canceled: %v", tb.Context().Err()), msgAndArgs...))
		return false
	case <-timer.C:
		return true
	}
}

// Barrier is a reusable N-party rendezvous barrier for deterministic concurrent contention tests.
type Barrier struct {
	parties int
	mu      sync.Mutex
	count   int
	gen     int
	ch      chan struct{}
}

// NewBarrier creates a Barrier that releases when parties goroutines have called Arrive.
func NewBarrier(parties int) *Barrier {
	if parties < 1 {
		parties = 1
	}
	return &Barrier{
		parties: parties,
		ch:      make(chan struct{}),
	}
}

// Arrive blocks until all parties have arrived at the barrier or ctx is canceled.
func (b *Barrier) Arrive(ctx context.Context) error {
	b.mu.Lock()
	myGen := b.gen
	b.count++
	if b.count == b.parties {
		b.count = 0
		b.gen++
		close(b.ch)
		b.ch = make(chan struct{})
		b.mu.Unlock()
		return nil
	}
	waitCh := b.ch
	b.mu.Unlock()

	select {
	case <-waitCh:
		return nil
	case <-ctx.Done():
		b.mu.Lock()
		if b.gen == myGen && b.count > 0 {
			b.count--
		}
		b.mu.Unlock()
		return ctx.Err()
	}
}
