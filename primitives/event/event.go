// Package event provides a priority-ordered synchronous and bounded asynchronous
// event dispatcher with hierarchical wildcard topic matching, generic typed events,
// interceptor middleware, a bounded flight-recorder ring buffer, dead-letter tracking,
// and explicit worker lifecycle using only the Go standard library.
package event

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var (
	// ErrAsyncNotStarted indicates PublishAsync was called before StartAsyncWorkers.
	ErrAsyncNotStarted = errors.New("event: async worker pool is not running")
	// ErrAsyncQueueFull indicates the bounded async dispatch buffer is at capacity.
	ErrAsyncQueueFull = errors.New("event: async dispatch queue is full")
)

// DefaultHistoryLimit is the default ring-buffer capacity for the Bus flight recorder.
const DefaultHistoryLimit = 256

// Event represents an application, domain, or system telemetry event dispatched through a Bus.
type Event struct {
	ID             string         `json:"id"`
	Name           string         `json:"name"`
	Source         string         `json:"source,omitempty"`
	TraceID        string         `json:"trace_id,omitempty"`
	SpanID         string         `json:"span_id,omitempty"`
	Broadcast      bool           `json:"broadcast,omitempty"`
	BroadcastTopic string         `json:"broadcast_topic,omitempty"`
	Payload        any            `json:"payload"`
	Metadata       map[string]any `json:"metadata,omitempty"`
	CreatedAt      time.Time      `json:"created_at"`
}

// NamedEvent can be implemented by domain event structs to declare their canonical event name.
type NamedEvent interface {
	EventName() string
}

// HandlerFunc processes an Event.
type HandlerFunc func(ctx context.Context, ev Event) error

// MiddlewareFunc wraps an event dispatch cycle, enabling cross-cutting interceptors
// (tracing, timing, filtering, metrics, or real-time broadcasting).
type MiddlewareFunc func(next HandlerFunc) HandlerFunc

// SubscribeOptions configures listener priority and lifetime.
type SubscribeOptions struct {
	// Priority determines execution order (higher values run first; ties run in registration order).
	Priority int
	// Once automatically unsubscribes the listener after its first invocation.
	Once bool
}

// Subscription represents an active listener registration that can be cancelled.
type Subscription struct {
	id  uint64
	bus *Bus
}

// Unsubscribe removes the listener from the Bus. It is safe to call multiple times.
func (s Subscription) Unsubscribe() {
	if s.bus != nil && s.id != 0 {
		s.bus.unsubscribe(s.id)
	}
}

// RecordedEvent is an immutable flight-recorder entry captured for each published event.
type RecordedEvent struct {
	Event        Event         `json:"event"`
	Duration     time.Duration `json:"duration_ns"`
	DurationMS   float64       `json:"duration_ms"`
	ListenersRun int           `json:"listeners_run"`
	Failed       bool          `json:"failed"`
	Error        string        `json:"error,omitempty"`
	RecordedAt   time.Time     `json:"recorded_at"`
}

// BusStats summarizes lifetime and point-in-time telemetry for an Event Bus.
type BusStats struct {
	PublishedTotal    uint64 `json:"published_total"`
	DispatchedTotal   uint64 `json:"dispatched_total"`
	ErrorsTotal       uint64 `json:"errors_total"`
	AsyncQueuedTotal  uint64 `json:"async_queued_total"`
	AsyncDroppedTotal uint64 `json:"async_dropped_total"`
	ActiveListeners   int    `json:"active_listeners"`
	HistoryCount      int    `json:"history_count"`
	DeadLetterCount   int    `json:"dead_letter_count"`
}

type listener struct {
	id       uint64
	pattern  string
	priority int
	once     bool
	fn       HandlerFunc
}

type asyncTask struct {
	ctx context.Context
	ev  Event
}

// Bus coordinates event subscriptions, synchronous priority-ordered dispatch,
// middleware interception, flight-recorder history, and bounded asynchronous worker execution.
type Bus struct {
	mu           sync.RWMutex
	nextID       atomic.Uint64
	listeners    []*listener
	middlewares  []MiddlewareFunc
	stopOnError  bool
	asyncRunning bool
	asyncCh      chan asyncTask
	asyncWG      sync.WaitGroup
	asyncErrors  []error
	errMu        sync.Mutex

	historyMu    sync.RWMutex
	historyLimit int
	history      []RecordedEvent
	deadLetters  []RecordedEvent

	publishedTotal    atomic.Uint64
	dispatchedTotal   atomic.Uint64
	errorsTotal       atomic.Uint64
	asyncQueuedTotal  atomic.Uint64
	asyncDroppedTotal atomic.Uint64
}

// NewBus creates a new Event Bus. No background goroutines are started until
// StartAsyncWorkers is explicitly called.
func NewBus(stopOnFirstError bool) *Bus {
	return &Bus{
		stopOnError:  stopOnFirstError,
		historyLimit: DefaultHistoryLimit,
		history:      make([]RecordedEvent, 0, DefaultHistoryLimit),
	}
}

// Use registers one or more interceptor middlewares that wrap every event dispatch on the Bus.
func (b *Bus) Use(mw ...MiddlewareFunc) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, m := range mw {
		if m != nil {
			b.middlewares = append(b.middlewares, m)
		}
	}
}

// SetHistoryLimit configures the maximum number of RecordedEvents retained in the flight recorder.
// Setting limit <= 0 disables flight-recorder history retention.
func (b *Bus) SetHistoryLimit(limit int) {
	b.historyMu.Lock()
	defer b.historyMu.Unlock()
	b.historyLimit = limit
	if limit <= 0 {
		b.history = nil
		return
	}
	if len(b.history) > limit {
		b.history = append([]RecordedEvent(nil), b.history[len(b.history)-limit:]...)
	}
}

// Subscribe registers a listener for pattern (exact event name, "*", "**", "prefix.*", "*.suffix", or "a.*.c").
func (b *Bus) Subscribe(pattern string, fn HandlerFunc, opts ...SubscribeOptions) Subscription {
	if fn == nil {
		return Subscription{}
	}
	var o SubscribeOptions
	if len(opts) > 0 {
		o = opts[0]
	}
	id := b.nextID.Add(1)
	l := &listener{
		id:       id,
		pattern:  strings.TrimSpace(pattern),
		priority: o.Priority,
		once:     o.Once,
		fn:       fn,
	}
	b.mu.Lock()
	b.listeners = append(b.listeners, l)
	sort.SliceStable(b.listeners, func(i, j int) bool {
		if b.listeners[i].priority != b.listeners[j].priority {
			return b.listeners[i].priority > b.listeners[j].priority
		}
		return b.listeners[i].id < b.listeners[j].id
	})
	b.mu.Unlock()
	return Subscription{id: id, bus: b}
}

func (b *Bus) unsubscribe(id uint64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for i, l := range b.listeners {
		if l.id == id {
			b.listeners = append(b.listeners[:i], b.listeners[i+1:]...)
			return
		}
	}
}

// MatchesTopic evaluates whether eventName matches pattern.
// Supported patterns:
//   - "*" or "**": matches any event name
//   - "prefix.*": matches any event starting with "prefix." (single or multi-segment)
//   - "*.suffix" or "**.suffix": matches any event ending with ".suffix"
//   - Segment globs such as "store.*.committed" or "store.**.failed"
func MatchesTopic(pattern, eventName string) bool {
	pattern = strings.TrimSpace(pattern)
	eventName = strings.TrimSpace(eventName)
	if pattern == "" || eventName == "" {
		return false
	}
	if pattern == "*" || pattern == "**" || pattern == eventName {
		return true
	}
	// Trailing ".*": match prefix for backward-compatible hierarchical subscriptions (e.g. "store.*" matches "store.tx.committed")
	if strings.HasSuffix(pattern, ".*") && !strings.Contains(strings.TrimSuffix(pattern, ".*"), "*") {
		prefix := strings.TrimSuffix(pattern, "*")
		return strings.HasPrefix(eventName, prefix)
	}
	// Leading "*." without other wildcards: match suffix (e.g. "*.failed" matches "queue.job.failed" and "incident.failed")
	if strings.HasPrefix(pattern, "*.") && !strings.Contains(strings.TrimPrefix(pattern, "*."), "*") {
		suffix := strings.TrimPrefix(pattern, "*")
		return strings.HasSuffix(eventName, suffix)
	}
	pSegs := strings.Split(pattern, ".")
	eSegs := strings.Split(eventName, ".")
	return matchSegments(pSegs, eSegs)
}

func matchSegments(pSegs, eSegs []string) bool {
	if len(pSegs) == 0 {
		return len(eSegs) == 0
	}
	if pSegs[0] == "**" {
		if len(pSegs) == 1 {
			return true
		}
		for i := 0; i <= len(eSegs); i++ {
			if matchSegments(pSegs[1:], eSegs[i:]) {
				return true
			}
		}
		return false
	}
	if len(eSegs) == 0 {
		return false
	}
	if pSegs[0] == "*" || pSegs[0] == eSegs[0] {
		return matchSegments(pSegs[1:], eSegs[1:])
	}
	return false
}

func newEventID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("ev_%d", time.Now().UnixNano())
	}
	return "ev_" + hex.EncodeToString(b[:])
}

// Publish synchronously dispatches ev through any registered middlewares and to all matching
// listeners in priority order, recording the outcome in the Bus flight recorder.
func (b *Bus) Publish(ctx context.Context, ev Event) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if ev.ID == "" {
		ev.ID = newEventID()
	}
	if ev.CreatedAt.IsZero() {
		ev.CreatedAt = time.Now().UTC()
	}

	b.publishedTotal.Add(1)
	start := time.Now()
	var listenersRun int
	finalEv := ev

	coreDispatch := func(dispatchCtx context.Context, dispatchEv Event) error {
		finalEv = dispatchEv
		b.mu.RLock()
		matched := make([]*listener, 0, len(b.listeners))
		for _, l := range b.listeners {
			if MatchesTopic(l.pattern, dispatchEv.Name) {
				matched = append(matched, l)
			}
		}
		stopFirst := b.stopOnError
		b.mu.RUnlock()

		var errs []error
		for _, l := range matched {
			if err := dispatchCtx.Err(); err != nil {
				errs = append(errs, err)
				break
			}
			if l.once {
				b.unsubscribe(l.id)
			}
			listenersRun++
			b.dispatchedTotal.Add(1)
			if err := invokeSafe(dispatchCtx, l.fn, dispatchEv); err != nil {
				errs = append(errs, err)
				if stopFirst {
					break
				}
			}
		}
		return errors.Join(errs...)
	}

	b.mu.RLock()
	mws := make([]MiddlewareFunc, len(b.middlewares))
	copy(mws, b.middlewares)
	b.mu.RUnlock()

	chain := HandlerFunc(coreDispatch)
	for i := len(mws) - 1; i >= 0; i-- {
		chain = mws[i](chain)
	}

	err := chain(ctx, ev)
	dur := time.Since(start)
	if err != nil {
		b.errorsTotal.Add(1)
	}
	b.recordFlight(finalEv, dur, listenersRun, err)
	return err
}

func (b *Bus) recordFlight(ev Event, dur time.Duration, listenersRun int, err error) {
	rec := RecordedEvent{
		Event:        ev,
		Duration:     dur,
		DurationMS:   float64(dur.Microseconds()) / 1000.0,
		ListenersRun: listenersRun,
		Failed:       err != nil,
		RecordedAt:   time.Now().UTC(),
	}
	if err != nil {
		rec.Error = err.Error()
	}

	b.historyMu.Lock()
	defer b.historyMu.Unlock()
	if b.historyLimit > 0 {
		if len(b.history) >= b.historyLimit {
			copy(b.history, b.history[1:])
			b.history[len(b.history)-1] = rec
		} else {
			b.history = append(b.history, rec)
		}
	}
	if err != nil {
		if len(b.deadLetters) >= DefaultHistoryLimit {
			copy(b.deadLetters, b.deadLetters[1:])
			b.deadLetters[len(b.deadLetters)-1] = rec
		} else {
			b.deadLetters = append(b.deadLetters, rec)
		}
	}
}

// Recent returns up to limit most recently published events in newest-first order.
// If limit <= 0 or exceeds the buffer size, all retained events are returned.
func (b *Bus) Recent(limit int) []RecordedEvent {
	b.historyMu.RLock()
	defer b.historyMu.RUnlock()
	n := len(b.history)
	if limit <= 0 || limit > n {
		limit = n
	}
	out := make([]RecordedEvent, limit)
	for i := 0; i < limit; i++ {
		out[i] = b.history[n-1-i]
	}
	return out
}

// RecentByPattern returns up to limit most recent events matching pattern in newest-first order.
func (b *Bus) RecentByPattern(pattern string, limit int) []RecordedEvent {
	b.historyMu.RLock()
	defer b.historyMu.RUnlock()
	var out []RecordedEvent
	for i := len(b.history) - 1; i >= 0; i-- {
		if MatchesTopic(pattern, b.history[i].Event.Name) {
			out = append(out, b.history[i])
			if limit > 0 && len(out) >= limit {
				break
			}
		}
	}
	return out
}

// DeadLetters returns all retained failed event dispatches in newest-first order.
func (b *Bus) DeadLetters() []RecordedEvent {
	b.historyMu.RLock()
	defer b.historyMu.RUnlock()
	n := len(b.deadLetters)
	out := make([]RecordedEvent, n)
	for i := 0; i < n; i++ {
		out[i] = b.deadLetters[n-1-i]
	}
	return out
}

// ClearHistory clears the flight-recorder history and dead-letter buffers.
func (b *Bus) ClearHistory() {
	b.historyMu.Lock()
	defer b.historyMu.Unlock()
	b.history = b.history[:0]
	b.deadLetters = b.deadLetters[:0]
}

// Stats returns a point-in-time snapshot of Bus metrics and listener counts.
func (b *Bus) Stats() BusStats {
	b.mu.RLock()
	active := len(b.listeners)
	b.mu.RUnlock()

	b.historyMu.RLock()
	histCount := len(b.history)
	dlCount := len(b.deadLetters)
	b.historyMu.RUnlock()

	return BusStats{
		PublishedTotal:    b.publishedTotal.Load(),
		DispatchedTotal:   b.dispatchedTotal.Load(),
		ErrorsTotal:       b.errorsTotal.Load(),
		AsyncQueuedTotal:  b.asyncQueuedTotal.Load(),
		AsyncDroppedTotal: b.asyncDroppedTotal.Load(),
		ActiveListeners:   active,
		HistoryCount:      histCount,
		DeadLetterCount:   dlCount,
	}
}

func invokeSafe(ctx context.Context, fn HandlerFunc, ev Event) (err error) {
	defer func() {
		if rec := recover(); rec != nil {
			err = fmt.Errorf("event: listener panic on %q: %v", ev.Name, rec)
		}
	}()
	return fn(ctx, ev)
}

// SubscribeTyped registers a type-safe generic listener for pattern that automatically extracts
// payloads of type T (or *T) before invoking fn.
func SubscribeTyped[T any](bus *Bus, pattern string, fn func(ctx context.Context, payload T, ev Event) error, opts ...SubscribeOptions) Subscription {
	if bus == nil || fn == nil {
		return Subscription{}
	}
	return bus.Subscribe(pattern, func(ctx context.Context, ev Event) error {
		if typed, ok := ev.Payload.(T); ok {
			return fn(ctx, typed, ev)
		}
		if ptr, ok := ev.Payload.(*T); ok && ptr != nil {
			return fn(ctx, *ptr, ev)
		}
		return fmt.Errorf("event: payload type mismatch for %q: got %T", ev.Name, ev.Payload)
	}, opts...)
}

// PublishTyped publishes a strongly typed payload T under event name.
func PublishTyped[T any](ctx context.Context, bus *Bus, name string, payload T, metadata ...map[string]any) error {
	if bus == nil {
		return errors.New("event: nil Bus")
	}
	var meta map[string]any
	if len(metadata) > 0 {
		meta = metadata[0]
	}
	return bus.Publish(ctx, Event{
		Name:     name,
		Payload:  payload,
		Metadata: meta,
	})
}

// PublishStruct publishes a struct implementing NamedEvent using its canonical EventName().
func PublishStruct[T NamedEvent](ctx context.Context, bus *Bus, payload T, metadata ...map[string]any) error {
	return PublishTyped(ctx, bus, payload.EventName(), payload, metadata...)
}

// StartAsyncWorkers starts a bounded pool of background goroutines for PublishAsync.
func (b *Bus) StartAsyncWorkers(workers, queueCapacity int) {
	if workers <= 0 {
		workers = 2
	}
	if queueCapacity <= 0 {
		queueCapacity = 128
	}
	b.mu.Lock()
	if b.asyncRunning {
		b.mu.Unlock()
		return
	}
	b.asyncCh = make(chan asyncTask, queueCapacity)
	b.asyncRunning = true
	ch := b.asyncCh
	b.mu.Unlock()

	for i := 0; i < workers; i++ {
		b.asyncWG.Add(1)
		go func() {
			defer b.asyncWG.Done()
			for task := range ch {
				if err := b.Publish(task.ctx, task.ev); err != nil {
					b.errMu.Lock()
					if len(b.asyncErrors) < 128 {
						b.asyncErrors = append(b.asyncErrors, err)
					}
					b.errMu.Unlock()
				}
			}
		}()
	}
}

// PublishAsync enqueues ev for asynchronous dispatch without blocking if capacity is available.
func (b *Bus) PublishAsync(ctx context.Context, ev Event) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	b.mu.RLock()
	running := b.asyncRunning
	ch := b.asyncCh
	b.mu.RUnlock()
	if !running || ch == nil {
		return ErrAsyncNotStarted
	}
	if ev.ID == "" {
		ev.ID = newEventID()
	}
	if ev.CreatedAt.IsZero() {
		ev.CreatedAt = time.Now().UTC()
	}
	select {
	case ch <- asyncTask{ctx: context.WithoutCancel(ctx), ev: ev}:
		b.asyncQueuedTotal.Add(1)
		return nil
	default:
		b.asyncDroppedTotal.Add(1)
		return ErrAsyncQueueFull
	}
}

// ShutdownAsyncWorkers drains queued async events and waits for workers to exit until ctx expires.
func (b *Bus) ShutdownAsyncWorkers(ctx context.Context) error {
	b.mu.Lock()
	if !b.asyncRunning {
		b.mu.Unlock()
		return nil
	}
	b.asyncRunning = false
	close(b.asyncCh)
	b.mu.Unlock()

	done := make(chan struct{})
	go func() {
		b.asyncWG.Wait()
		close(done)
	}()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-done:
		return nil
	}
}

// AsyncErrors returns any errors recorded during asynchronous event processing.
func (b *Bus) AsyncErrors() []error {
	b.errMu.Lock()
	defer b.errMu.Unlock()
	out := make([]error, len(b.asyncErrors))
	copy(out, b.asyncErrors)
	return out
}
