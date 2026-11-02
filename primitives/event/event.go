// Package event provides a priority-ordered synchronous and bounded asynchronous
// event dispatcher with wildcard topic matching, listener lifetime management,
// error propagation, and explicit worker lifecycle using only the Go standard library.
package event

import (
	"context"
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

// Event represents an application or domain event dispatched through a Bus.
type Event struct {
	ID        string         `json:"id"`
	Name      string         `json:"name"`
	Payload   any            `json:"payload"`
	Metadata  map[string]any `json:"metadata,omitempty"`
	CreatedAt time.Time      `json:"created_at"`
}

// HandlerFunc processes an Event.
type HandlerFunc func(ctx context.Context, ev Event) error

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
// and optional bounded asynchronous worker execution.
type Bus struct {
	mu           sync.RWMutex
	nextID       atomic.Uint64
	listeners    []*listener
	stopOnError  bool
	asyncRunning bool
	asyncCh      chan asyncTask
	asyncWG      sync.WaitGroup
	asyncErrors  []error
	errMu        sync.Mutex
}

// NewBus creates a new Event Bus. No background goroutines are started until
// StartAsyncWorkers is explicitly called.
func NewBus(stopOnFirstError bool) *Bus {
	return &Bus{
		stopOnError: stopOnFirstError,
	}
}

// Subscribe registers a listener for pattern (exact event name, "*" wildcard, or "prefix.*" wildcard).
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

func matchesTopic(pattern, eventName string) bool {
	if pattern == "*" || pattern == eventName {
		return true
	}
	if strings.HasSuffix(pattern, ".*") {
		prefix := strings.TrimSuffix(pattern, "*")
		return strings.HasPrefix(eventName, prefix)
	}
	return false
}

// Publish synchronously dispatches ev to all matching listeners in priority order.
func (b *Bus) Publish(ctx context.Context, ev Event) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if ev.CreatedAt.IsZero() {
		ev.CreatedAt = time.Now().UTC()
	}

	b.mu.RLock()
	matched := make([]*listener, 0, len(b.listeners))
	for _, l := range b.listeners {
		if matchesTopic(l.pattern, ev.Name) {
			matched = append(matched, l)
		}
	}
	stopFirst := b.stopOnError
	b.mu.RUnlock()

	var errs []error
	for _, l := range matched {
		if err := ctx.Err(); err != nil {
			errs = append(errs, err)
			break
		}
		if l.once {
			b.unsubscribe(l.id)
		}
		err := invokeSafe(ctx, l.fn, ev)
		if err != nil {
			errs = append(errs, err)
			if stopFirst {
				break
			}
		}
	}
	return errors.Join(errs...)
}

func invokeSafe(ctx context.Context, fn HandlerFunc, ev Event) (err error) {
	defer func() {
		if rec := recover(); rec != nil {
			err = fmt.Errorf("event: listener panic on %q: %v", ev.Name, rec)
		}
	}()
	return fn(ctx, ev)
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
	if ev.CreatedAt.IsZero() {
		ev.CreatedAt = time.Now().UTC()
	}
	select {
	case ch <- asyncTask{ctx: context.WithoutCancel(ctx), ev: ev}:
		return nil
	default:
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
