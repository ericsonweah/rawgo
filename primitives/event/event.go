// Package event provides RawGo's standalone, zero-dependency local in-process
// event dispatch and subscription primitive (rawgo-events).
//
// # Overview and Capabilities
//
// Package event implements deterministic synchronous dispatch and explicitly started,
// bounded asynchronous dispatch across multiple independent Bus (or Dispatcher)
// instances. Importing this package never starts background goroutines, opens
// network connections, or mutates global application state.
//
// Supported event identification models and their tradeoffs:
//
//  1. Topic-Named Events (Event + HandlerFunc + MatchesTopic):
//     Events are identified by hierarchical dot-delimited names (for example,
//     "order.created", "store.tx.committed") with exact and wildcard matching
//     ("*", "**", "prefix.*", "*.suffix", "a.*.c", "a.**.z"). This model excels at
//     cross-cutting telemetry, audit trails, dynamic routing, and wildcard fan-out,
//     at the cost of an interface payload field (Event.Payload).
//
//  2. Compile-Time Generic Typed Events (Topic[T], SubscribeTyped[T], PublishTyped[T], NamedEvent):
//     Bind a concrete Go payload type T to a topic descriptor without reflection or
//     a mandatory base struct. Handlers receive strongly typed T payloads directly
//     while remaining compatible with wildcard observers and middleware on the same Bus.
//
// Out of scope for this primitive: durable persistence, cross-process brokers,
// distributed network delivery, cron scheduling, and multi-attempt retry workflows.
// Those capabilities belong to rawgo-store, rawgo-queue, and rawgo-microservice
// and can be composed at the application or MVC layer.
//
// # Delivery and Concurrency Behavior Matrix
//
//   - Publication vs. Subscription / Unsubscription / Cancellation / Shutdown Races:
//     Each publication captures an atomic point-in-time snapshot of active subscriptions.
//     Subscriptions registered after the snapshot are not eligible for that publication.
//     Subscriptions unsubscribed before the snapshot are excluded. If Unsubscribe races
//     after snapshot capture (during synchronous iteration or while an async delivery is
//     queued) before handler invocation begins, the delivery checks the subscription's
//     atomic removal flag and skips invocation. If Unsubscribe occurs while a handler is
//     already executing, the in-flight call completes cooperatively; callers can await
//     quiescence via Subscription.Wait(ctx) or Subscription.UnsubscribeWait(ctx).
//
//   - Ordering Guarantees (Priority, FIFO Tie-Breaking, Invocation vs. Completion):
//     Matching subscriptions are ordered by descending Priority (int, default 0) and
//     ascending registration sequence ID (FIFO) on ties.
//     In synchronous dispatch (Publish / PublishWithReport), handlers run sequentially on
//     the caller's goroutine in exact (Priority DESC, ID ASC) order; invocation order
//     therefore equals completion order for that publication.
//     In asynchronous dispatch (PublishAsync / PublishAsyncWithReport), tasks are enqueued
//     in (Priority DESC, ID ASC) order. With 1 worker or SubscribeOptions{Serial: true},
//     both invocation and completion order are sequential for that stream. With multiple
//     workers and Serial: false, concurrent worker execution means completion order is
//     not globally serialized across distinct concurrent handlers.
//
//   - Handler Concurrency and Serialization:
//     By default (Serial: false, MaxConcurrent: 0), a handler may run concurrently with
//     itself when invoked by concurrent publishers or multiple async workers. Setting
//     SubscribeOptions{Serial: true} (or MaxConcurrent: 1) serializes execution per
//     subscription so the callback never runs concurrently with itself. Setting
//     MaxConcurrent: N bounds concurrent executions of that subscription to N.
//
//   - Meaning of Publication & Distinguishable Outcomes:
//     Synchronous Publish returns after all eligible handlers have completed (or stopped
//     on first error / cancellation). Asynchronous PublishAsync returns once admission
//     completes (queued, rejected, dropped, or coalesced); callers can optionally await
//     execution completion via AsyncReceipt.Wait(ctx). PublishReport distinguishes
//     OutcomeCompleted, OutcomeAccepted, OutcomeUnmatched, OutcomePartial, OutcomeRejected,
//     OutcomeDropped, OutcomeCoalesced, OutcomeCanceled, and OutcomeFailed.
//
//   - Unmatched Events, Invalid Inputs, Duplicate Registrations, and Post-Shutdown Calls:
//     Unmatched valid events succeed with nil error and OutcomeUnmatched. Empty event
//     names fail with ErrInvalidEventName. Duplicate registrations of the same function
//     create independent Subscription handles with distinct IDs. Calling PublishAsync
//     before StartAsyncWorkers or after ShutdownAsyncWorkers returns ErrAsyncNotStarted;
//     calling Publish or PublishAsync after Close returns ErrDispatcherClosed.
//
//   - Payload Ownership and Lifetime:
//     Event headers are copied by value on publication. If Event.Payload contains pointers,
//     slices, maps, or channels, subscribers observe the shared referenced memory unless
//     the publisher supplies an immutable value or clone. Internal synchronization protects
//     dispatcher state, not concurrent mutation of caller-owned reference payloads.
//     Completed, dropped, canceled, or unsubscribed references are zeroed promptly.
package event

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var (
	// ErrAsyncNotStarted indicates PublishAsync was called when the async worker pool is not running.
	ErrAsyncNotStarted = errors.New("event: async worker pool is not running")
	// ErrAsyncQueueFull indicates the bounded async dispatch buffer or subscriber pending quota is at capacity.
	ErrAsyncQueueFull = errors.New("event: async dispatch queue is full")
	// ErrAsyncByteBudgetExceeded indicates the async queue's configured byte budget is exhausted.
	// It wraps ErrAsyncQueueFull so errors.Is(err, ErrAsyncQueueFull) evaluates to true.
	ErrAsyncByteBudgetExceeded = fmt.Errorf("%w: byte budget exceeded", ErrAsyncQueueFull)
	// ErrAsyncDropped indicates an async event delivery was explicitly dropped under AdmissionDropNewest.
	ErrAsyncDropped = errors.New("event: async delivery dropped by admission policy")
	// ErrDispatcherClosed indicates the Bus/Dispatcher has been permanently closed.
	ErrDispatcherClosed = fmt.Errorf("event: dispatcher is closed (%w)", ErrAsyncNotStarted)
	// ErrInvalidEventName indicates an Event with an empty or whitespace-only Name was published.
	ErrInvalidEventName = errors.New("event: event name must not be empty")
	// ErrInvalidPattern indicates a subscription topic pattern is empty or invalid.
	ErrInvalidPattern = errors.New("event: subscription pattern must not be empty")
	// ErrNilHandler indicates a nil handler function was provided to Subscribe.
	ErrNilHandler = errors.New("event: subscription handler must not be nil")
	// ErrNilBus indicates a nil *Bus / *Dispatcher was passed to a helper function.
	ErrNilBus = errors.New("event: nil Bus")
	// ErrSubscriptionLimitReached indicates the dispatcher's MaxSubscriptions limit has been reached.
	ErrSubscriptionLimitReached = errors.New("event: maximum active subscriptions limit reached")
	// ErrMaxPublishDepthExceeded indicates nested synchronous Publish calls exceeded MaxPublishDepth.
	ErrMaxPublishDepthExceeded = errors.New("event: maximum synchronous publish reentrancy depth exceeded")
	// ErrReentrantWait indicates Subscription.Wait or UnsubscribeWait was called from within that subscription's own active callback.
	ErrReentrantWait = errors.New("event: cannot wait for subscription quiescence from inside its own active callback")
	// ErrReentrantLifecycle indicates a blocking lifecycle shutdown or saturated wait was invoked from inside an async worker callback.
	ErrReentrantLifecycle = errors.New("event: cannot block on worker lifecycle from inside an active async worker callback")
	// ErrHandlerPanic indicates a subscriber callback panicked during execution.
	ErrHandlerPanic = errors.New("event: listener panic")
	// ErrPayloadTypeMismatch indicates a generic typed subscriber received an incompatible payload type.
	ErrPayloadTypeMismatch = errors.New("event: payload type mismatch")
)

const (
	// DefaultHistoryLimit is the default ring-buffer capacity for the Bus flight recorder.
	DefaultHistoryLimit = 256
	// DefaultDeadLetterLimit is the default ring-buffer capacity for failed dispatches.
	DefaultDeadLetterLimit = 256
	// DefaultAsyncWorkers is the default number of worker goroutines when StartAsyncWorkers is called with <= 0.
	DefaultAsyncWorkers = 2
	// DefaultAsyncQueueCapacity is the default bounded queue depth when StartAsyncWorkers is called with <= 0.
	DefaultAsyncQueueCapacity = 128
	// DefaultMaxQueuedBytes is the default byte budget (16 MiB) for queued asynchronous payloads.
	DefaultMaxQueuedBytes int64 = 16 * 1024 * 1024
	// DefaultMaxSubscriptions is the default upper bound on active subscriptions per Bus.
	DefaultMaxSubscriptions = 10000
	// DefaultMaxPublishDepth is the default maximum nested synchronous Publish depth before ErrMaxPublishDepthExceeded.
	DefaultMaxPublishDepth = 32
	// DefaultMaxAsyncErrors is the default ring-buffer capacity for retained asynchronous handler errors.
	DefaultMaxAsyncErrors = 128
	// DefaultMaxHistoryPayloadBytes bounds retained payload byte slices in the flight recorder.
	DefaultMaxHistoryPayloadBytes = 4096
)

// PanicPolicy controls how subscriber panics are handled during event dispatch.
type PanicPolicy int

const (
	// PanicRecoverAndContinue (default) recovers subscriber panics, converts them into
	// structured *HandlerError values wrapping ErrHandlerPanic, increments PanicsTotal
	// and ErrorsTotal, and continues or stops dispatch according to StopOnFirstError.
	PanicRecoverAndContinue PanicPolicy = iota
	// PanicPropagate re-panics after updating error/panic telemetry and cleaning up in-flight state.
	PanicPropagate
)

// AdmissionPolicy defines how asynchronous publication behaves when queue depth,
// byte budgets, or per-subscriber pending limits are full.
type AdmissionPolicy int

const (
	// AdmissionReject (default) immediately rejects the delivery with ErrAsyncQueueFull
	// (or ErrAsyncByteBudgetExceeded) without blocking or spawning goroutines.
	AdmissionReject AdmissionPolicy = iota
	// AdmissionWait blocks the publisher until capacity is reclaimed or ctx expires.
	// If invoked reentrantly from an async worker while the pool is saturated, it fails
	// fast with ErrAsyncQueueFull to prevent worker self-deadlock.
	AdmissionWait
	// AdmissionDropNewest drops the incoming delivery, increments DeliveriesDroppedTotal
	// and AsyncDroppedTotal, invokes observation hooks, and returns OutcomeDropped / ErrAsyncDropped.
	AdmissionDropNewest
	// AdmissionDropOldest evicts the oldest unstarted delivery from the async queue to admit
	// the new delivery, incrementing DeliveriesDroppedTotal and DeliveriesEvictedTotal.
	AdmissionDropOldest
	// AdmissionCoalesce updates an existing unstarted queued delivery for the same subscription
	// and CoalesceKey (or Event.Name) in place, incrementing DeliveriesCoalescedTotal.
	AdmissionCoalesce
)

// PublishOutcome classifies the overall result of a Publish or PublishAsync call.
type PublishOutcome string

const (
	OutcomeCompleted PublishOutcome = "completed"
	OutcomeAccepted  PublishOutcome = "accepted"
	OutcomeUnmatched PublishOutcome = "unmatched"
	OutcomePartial   PublishOutcome = "partial"
	OutcomeRejected  PublishOutcome = "rejected"
	OutcomeDropped   PublishOutcome = "dropped"
	OutcomeCoalesced PublishOutcome = "coalesced"
	OutcomeCanceled  PublishOutcome = "canceled"
	OutcomeFailed    PublishOutcome = "failed"
)

// DeliveryStatus classifies the outcome of an individual subscriber delivery attempt.
type DeliveryStatus string

const (
	StatusCompleted           DeliveryStatus = "completed"
	StatusAccepted            DeliveryStatus = "accepted"
	StatusFailed              DeliveryStatus = "failed"
	StatusPanicked            DeliveryStatus = "panicked"
	StatusRejected            DeliveryStatus = "rejected"
	StatusDropped             DeliveryStatus = "dropped"
	StatusEvicted             DeliveryStatus = "evicted"
	StatusCoalesced           DeliveryStatus = "coalesced"
	StatusCanceled            DeliveryStatus = "canceled"
	StatusAbandoned           DeliveryStatus = "abandoned"
	StatusSkippedUnsubscribed DeliveryStatus = "skipped_unsubscribed"
	StatusUnauthorized        DeliveryStatus = "unauthorized"
)

// ByteSizer may be implemented by custom event payloads to report their memory footprint
// in bytes for accurate async queue byte-budget accounting.
type ByteSizer interface {
	ByteSize() int
}

// Event represents an application, domain, or system telemetry event dispatched through a Bus.
type Event struct {
	ID             string         `json:"id"`
	Name           string         `json:"name"`
	Source         string         `json:"source,omitempty"`
	TraceID        string         `json:"trace_id,omitempty"`
	SpanID         string         `json:"span_id,omitempty"`
	Broadcast      bool           `json:"broadcast,omitempty"`
	BroadcastTopic string         `json:"broadcast_topic,omitempty"`
	CoalesceKey    string         `json:"coalesce_key,omitempty"`
	ByteSize       int            `json:"byte_size,omitempty"`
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

// HandlerError wraps an error or recovered panic from a subscriber callback while preserving
// subscriber identity (SubscriptionID, Pattern, SubscriberName) and event identity.
type HandlerError struct {
	EventID        string
	EventName      string
	SubscriptionID uint64
	Pattern        string
	SubscriberName string
	Cause          error
	PanicValue     any
	Panicked       bool
}

// Error formats the handler error with event and subscriber identity.
func (e *HandlerError) Error() string {
	if e == nil {
		return ""
	}
	subDesc := fmt.Sprintf("sub=%d pattern=%q", e.SubscriptionID, e.Pattern)
	if e.SubscriberName != "" {
		subDesc += fmt.Sprintf(" name=%q", e.SubscriberName)
	}
	if e.Panicked {
		return fmt.Sprintf("event: listener panic on %q (%s): %v", e.EventName, subDesc, e.PanicValue)
	}
	return fmt.Sprintf("event: listener error on %q (%s): %v", e.EventName, subDesc, e.Cause)
}

// Unwrap returns the underlying error cause so errors.Is and errors.As inspect it transparently.
func (e *HandlerError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

// HandlerErrors extracts all *HandlerError instances from err (including joined error trees).
func HandlerErrors(err error) []*HandlerError {
	if err == nil {
		return nil
	}
	var out []*HandlerError
	collectHandlerErrors(err, &out)
	return out
}

func collectHandlerErrors(err error, out *[]*HandlerError) {
	if err == nil {
		return
	}
	if he, ok := err.(*HandlerError); ok {
		*out = append(*out, he)
		return
	}
	if multi, ok := err.(interface{ Unwrap() []error }); ok {
		for _, child := range multi.Unwrap() {
			collectHandlerErrors(child, out)
		}
		return
	}
	if single, ok := err.(interface{ Unwrap() error }); ok {
		collectHandlerErrors(single.Unwrap(), out)
	}
}

// SubscribeOptions configures listener priority, lifetime, concurrency, and overload behavior.
type SubscribeOptions struct {
	// Name is an optional human-readable label for diagnostics and error attribution.
	Name string
	// Priority determines execution order (higher values run first; ties run in FIFO registration order).
	Priority int
	// Once atomically claims and unsubscribes the listener on its first accepted invocation.
	Once bool
	// Serial ensures this subscription never executes concurrently with itself across
	// concurrent synchronous publishers or multiple asynchronous workers.
	Serial bool
	// MaxConcurrent bounds how many invocations of this subscription may execute concurrently.
	// When Serial is true, MaxConcurrent is forced to 1.
	MaxConcurrent int
	// MaxPending bounds how many deliveries for this subscription may be queued or in-flight
	// simultaneously in asynchronous mode. 0 uses the Bus global queue capacity.
	MaxPending int
	// HandlerTimeout optionally wraps each invocation of this listener with context.WithTimeout.
	HandlerTimeout time.Duration
}

// PublishOptions configures per-publication admission, timeout, and context behavior.
type PublishOptions struct {
	// AdmissionPolicy overrides the Bus default async admission policy for this call.
	AdmissionPolicy *AdmissionPolicy
	// AtomicAdmission requires all matching subscribers to have available capacity before
	// any delivery is enqueued. When false, PartialAdmission applies per subscriber.
	AtomicAdmission *bool
	// DetachContext explicitly detaches cancellation from ctx via context.WithoutCancel
	// when enqueuing async work. By default (false), ctx is propagated without detachment.
	DetachContext bool
	// HandlerTimeout overrides the per-handler execution timeout for this publication.
	HandlerTimeout time.Duration
	// IsolateSubscriberPayloads deep-clones mutable map/slice payloads per subscriber delivery
	// so one listener mutating a payload cannot corrupt downstream listeners or the flight recorder.
	IsolateSubscriberPayloads bool
}

// SubscriberResult reports the delivery outcome for a single matched subscriber.
type SubscriberResult struct {
	SubscriptionID uint64         `json:"subscription_id"`
	SubscriberName string         `json:"subscriber_name,omitempty"`
	Pattern        string         `json:"pattern"`
	Status         DeliveryStatus `json:"status"`
	Duration       time.Duration  `json:"duration_ns"`
	Panicked       bool           `json:"panicked,omitempty"`
	Err            error          `json:"-"`
	Error          string         `json:"error,omitempty"`
}

// PublishReport provides a detailed breakdown of a synchronous or asynchronous publication.
type PublishReport struct {
	EventID             string             `json:"event_id"`
	EventName           string             `json:"event_name"`
	Outcome             PublishOutcome     `json:"outcome"`
	MatchedSubscribers  int                `json:"matched_subscribers"`
	AcceptedDeliveries  int                `json:"accepted_deliveries"`
	StartedDeliveries   int                `json:"started_deliveries"`
	CompletedDeliveries int                `json:"completed_deliveries"`
	FailedDeliveries    int                `json:"failed_deliveries"`
	PanickedDeliveries  int                `json:"panicked_deliveries"`
	RejectedDeliveries  int                `json:"rejected_deliveries"`
	DroppedDeliveries   int                `json:"dropped_deliveries"`
	CoalescedDeliveries int                `json:"coalesced_deliveries"`
	CanceledDeliveries  int                `json:"canceled_deliveries"`
	AbandonedDeliveries int                `json:"abandoned_deliveries"`
	SkippedUnsubscribed int                `json:"skipped_unsubscribed"`
	SubscriberResults   []SubscriberResult `json:"subscriber_results,omitempty"`
	Duration            time.Duration      `json:"duration_ns"`
	Err                 error              `json:"-"`
}

// SubscriptionStats reports point-in-time state for a single Subscription.
type SubscriptionStats struct {
	ID            uint64 `json:"id"`
	Name          string `json:"name,omitempty"`
	Pattern       string `json:"pattern"`
	Priority      int    `json:"priority"`
	Once          bool   `json:"once"`
	Serial        bool   `json:"serial"`
	MaxConcurrent int    `json:"max_concurrent"`
	MaxPending    int    `json:"max_pending"`
	Active        bool   `json:"active"`
	InFlight      int    `json:"in_flight"`
	PendingAsync  int    `json:"pending_async"`
}

// Subscription represents an active listener registration with explicit ownership and cleanup.
type Subscription struct {
	id  uint64
	bus *Bus
	l   *listener
}

// ID returns the unique monotonic identifier of the subscription (0 if inactive/invalid).
func (s Subscription) ID() uint64 { return s.id }

// Name returns the optional human-readable subscriber name.
func (s Subscription) Name() string {
	if s.l == nil {
		return ""
	}
	return s.l.name
}

// Pattern returns the normalized subscription topic pattern.
func (s Subscription) Pattern() string {
	if s.l == nil {
		return ""
	}
	return s.l.pattern
}

// IsActive reports whether the subscription is currently registered and unclaimed.
func (s Subscription) IsActive() bool {
	if s.bus == nil || s.id == 0 || s.l == nil {
		return false
	}
	return !s.l.removed.Load()
}

// InFlight returns the number of currently executing callbacks for this subscription.
func (s Subscription) InFlight() int {
	if s.l == nil {
		return 0
	}
	return int(s.l.inFlight.Load())
}

// Stats returns a point-in-time diagnostic snapshot for this subscription.
func (s Subscription) Stats() SubscriptionStats {
	if s.l == nil {
		return SubscriptionStats{}
	}
	return SubscriptionStats{
		ID:            s.id,
		Name:          s.l.name,
		Pattern:       s.l.pattern,
		Priority:      s.l.priority,
		Once:          s.l.once,
		Serial:        s.l.serial,
		MaxConcurrent: s.l.maxConc,
		MaxPending:    s.l.maxPending,
		Active:        !s.l.removed.Load(),
		InFlight:      int(s.l.inFlight.Load()),
		PendingAsync:  int(s.l.pending.Load()),
	}
}

// Unsubscribe removes the listener from the Bus. It is idempotent and safe to call
// concurrently or from inside a running handler. Any queued async deliveries for
// this subscription that have not yet started execution will be skipped.
func (s Subscription) Unsubscribe() {
	if s.bus != nil && s.id != 0 {
		s.bus.unsubscribe(s.id)
	}
}

// Wait blocks until all currently running callbacks for this subscription finish,
// or until ctx expires. Calling Wait from inside the subscription's own callback
// returns ErrReentrantWait immediately to prevent self-deadlock.
func (s Subscription) Wait(ctx context.Context) error {
	if s.l == nil {
		return nil
	}
	return s.l.waitQuiescent(ctx)
}

// UnsubscribeWait unsubscribes the listener and waits until all in-flight invocations
// of this listener have completed or ctx expires.
func (s Subscription) UnsubscribeWait(ctx context.Context) error {
	s.Unsubscribe()
	return s.Wait(ctx)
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
// Counters are updated atomically; Stats() returns a consistent point-in-time snapshot.
type BusStats struct {
	PublishedTotal            uint64 `json:"published_total"`
	DispatchedTotal           uint64 `json:"dispatched_total"`
	ErrorsTotal               uint64 `json:"errors_total"`
	PanicsTotal               uint64 `json:"panics_total"`
	UnmatchedTotal            uint64 `json:"unmatched_total"`
	AsyncQueuedTotal          uint64 `json:"async_queued_total"`
	AsyncDroppedTotal         uint64 `json:"async_dropped_total"`
	DeliveriesAcceptedTotal   uint64 `json:"deliveries_accepted_total"`
	DeliveriesStartedTotal    uint64 `json:"deliveries_started_total"`
	DeliveriesCompletedTotal  uint64 `json:"deliveries_completed_total"`
	DeliveriesFailedTotal     uint64 `json:"deliveries_failed_total"`
	DeliveriesRejectedTotal   uint64 `json:"deliveries_rejected_total"`
	DeliveriesDroppedTotal    uint64 `json:"deliveries_dropped_total"`
	DeliveriesEvictedTotal    uint64 `json:"deliveries_evicted_total"`
	DeliveriesCoalescedTotal  uint64 `json:"deliveries_coalesced_total"`
	DeliveriesCanceledTotal   uint64 `json:"deliveries_canceled_total"`
	DeliveriesAbandonedTotal  uint64 `json:"deliveries_abandoned_total"`
	ActiveListeners           int    `json:"active_listeners"`
	ActiveHandlers            int    `json:"active_handlers"`
	ActiveAsyncWorkers        int    `json:"active_async_workers"`
	QueueDepth                int    `json:"queue_depth"`
	QueueCapacity             int    `json:"queue_capacity"`
	QueuedBytes               int64  `json:"queued_bytes"`
	MaxQueuedBytes            int64  `json:"max_queued_bytes"`
	HistoryCount              int    `json:"history_count"`
	DeadLetterCount           int    `json:"dead_letter_count"`
	TotalDispatchDurationNs   uint64 `json:"total_dispatch_duration_ns"`
	MaxDispatchDurationNs     uint64 `json:"max_dispatch_duration_ns"`
	TotalQueueWaitDurationNs  uint64 `json:"total_queue_wait_duration_ns"`
	MaxQueueWaitDurationNs    uint64 `json:"max_queue_wait_duration_ns"`
	AuditPublishedTotal       uint64 `json:"audit_published_total"`
	AuditFailedTotal          uint64 `json:"audit_failed_total"`
	OperationalPublishedTotal uint64 `json:"operational_published_total"`
	OperationalDroppedTotal   uint64 `json:"operational_dropped_total"`
	RealtimeAuthorizedTotal   uint64 `json:"realtime_authorized_total"`
	RealtimeDeniedTotal       uint64 `json:"realtime_denied_total"`
}

// DispatcherConfig configures a Bus / Dispatcher instance.
type DispatcherConfig struct {
	// StopOnFirstError stops synchronous handler execution on the first handler error or panic.
	StopOnFirstError bool
	// PanicPolicy controls whether handler panics are recovered (default) or re-panicked.
	PanicPolicy PanicPolicy
	// MaxSubscriptions bounds total active subscriptions (default DefaultMaxSubscriptions).
	MaxSubscriptions int
	// MaxPublishDepth bounds nested synchronous Publish calls (default DefaultMaxPublishDepth).
	MaxPublishDepth int
	// HistoryLimit sets the flight-recorder ring buffer capacity (default DefaultHistoryLimit; <0 disables).
	HistoryLimit int
	// DeadLetterLimit sets the failed-dispatch ring buffer capacity (default DefaultDeadLetterLimit; <0 disables).
	DeadLetterLimit int
	// MaxHistoryPayloadBytes truncates oversized byte/string payloads stored in flight-recorder history.
	MaxHistoryPayloadBytes int
	// DefaultAdmissionPolicy sets the default overload policy for PublishAsync (default AdmissionReject).
	DefaultAdmissionPolicy AdmissionPolicy
	// AtomicMultiSubscriberAdmission makes multi-subscriber async admission all-or-nothing by default.
	AtomicMultiSubscriberAdmission bool
	// DefaultHandlerTimeout sets an optional default timeout per handler execution.
	DefaultHandlerTimeout time.Duration
	// CloneMetadata clones Event.Metadata on publication so handler mutations do not race.
	CloneMetadata bool
	// IsolateSubscriberPayloads deep-clones mutable map/slice payloads per subscriber delivery
	// so one listener mutating a payload cannot corrupt downstream listeners or the flight recorder.
	IsolateSubscriberPayloads bool
	// DisableHistoryRedaction disables automatic recursive secret redaction before flight-recorder retention.
	// By default (false), sensitive keys (password, secret, token, api_key, etc.) are redacted in retained history.
	DisableHistoryRedaction bool
	// MaxTrackedTopics bounds distinct topic names tracked by Bus operational topic metrics (default DefaultMaxTrackedTopics).
	MaxTrackedTopics int
	// AuditSinks registers mandatory synchronous AuditSink targets on Bus construction.
	AuditSinks []AuditSink
	// Hooks registers optional lightweight telemetry callbacks.
	Hooks ObservationHooks
}

// DefaultConfig returns the standard DispatcherConfig with safe resource budgets.
func DefaultConfig() DispatcherConfig {
	return DispatcherConfig{
		StopOnFirstError:       false,
		PanicPolicy:            PanicRecoverAndContinue,
		MaxSubscriptions:       DefaultMaxSubscriptions,
		MaxPublishDepth:        DefaultMaxPublishDepth,
		HistoryLimit:           DefaultHistoryLimit,
		DeadLetterLimit:        DefaultDeadLetterLimit,
		MaxHistoryPayloadBytes: DefaultMaxHistoryPayloadBytes,
		DefaultAdmissionPolicy: AdmissionReject,
	}
}

type patternKind uint8

const (
	patternInvalid patternKind = iota
	patternExact
	patternMatchAll
	patternPrefix
	patternSuffix
	patternSegments
)

type compiledPattern struct {
	raw      string
	kind     patternKind
	affix    string
	segments []string
}

func compilePattern(raw string) compiledPattern {
	p := strings.TrimSpace(raw)
	if p == "" {
		return compiledPattern{raw: p, kind: patternInvalid}
	}
	if p == "*" || p == "**" {
		return compiledPattern{raw: p, kind: patternMatchAll}
	}
	if !strings.Contains(p, "*") {
		return compiledPattern{raw: p, kind: patternExact}
	}
	if strings.HasSuffix(p, ".*") && !strings.Contains(strings.TrimSuffix(p, ".*"), "*") {
		return compiledPattern{
			raw:   p,
			kind:  patternPrefix,
			affix: strings.TrimSuffix(p, "*"),
		}
	}
	if strings.HasPrefix(p, "*.") && !strings.Contains(strings.TrimPrefix(p, "*."), "*") {
		return compiledPattern{
			raw:   p,
			kind:  patternSuffix,
			affix: strings.TrimPrefix(p, "*"),
		}
	}
	return compiledPattern{
		raw:      p,
		kind:     patternSegments,
		segments: strings.Split(p, "."),
	}
}

func (cp *compiledPattern) matches(eventName string) bool {
	if eventName == "" {
		return false
	}
	switch cp.kind {
	case patternExact:
		return cp.raw == eventName
	case patternMatchAll:
		return true
	case patternPrefix:
		return strings.HasPrefix(eventName, cp.affix)
	case patternSuffix:
		return strings.HasSuffix(eventName, cp.affix)
	case patternSegments:
		return matchCompiledSegments(cp.segments, eventName)
	default:
		return false
	}
}

// MatchesTopic evaluates whether eventName matches pattern using zero heap allocations.
// Supported patterns:
//   - "*" or "**": matches any non-empty event name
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
	if !strings.Contains(pattern, "*") {
		return false
	}
	if strings.HasSuffix(pattern, ".*") && !strings.Contains(strings.TrimSuffix(pattern, ".*"), "*") {
		prefix := strings.TrimSuffix(pattern, "*")
		return strings.HasPrefix(eventName, prefix)
	}
	if strings.HasPrefix(pattern, "*.") && !strings.Contains(strings.TrimPrefix(pattern, "*."), "*") {
		suffix := strings.TrimPrefix(pattern, "*")
		return strings.HasSuffix(eventName, suffix)
	}
	return matchRawStrings(pattern, eventName)
}

// matchRawStrings matches dot-separated pattern and eventName with "*" and "**" wildcards
// using an iterative/recursive index scanner with zero slice allocations.
func matchRawStrings(pattern, eventName string) bool {
	if pattern == "" {
		return eventName == ""
	}
	pSeg, pRest, pMore := nextDotSegment(pattern)
	if pSeg == "**" {
		if !pMore {
			return true
		}
		cur := eventName
		for {
			if matchRawStrings(pRest, cur) {
				return true
			}
			_, eRest, eMore := nextDotSegment(cur)
			if !eMore {
				return matchRawStrings(pRest, "")
			}
			cur = eRest
		}
	}
	if eventName == "" {
		return false
	}
	eSeg, eRest, eMore := nextDotSegment(eventName)
	if pSeg == "*" || pSeg == eSeg {
		if pMore != eMore {
			if pMore {
				// Remaining pattern could still match empty if it is only "**"
				return matchRawStrings(pRest, "") && !eMore
			}
			return false
		}
		if !pMore {
			return true
		}
		return matchRawStrings(pRest, eRest)
	}
	return false
}

func matchCompiledSegments(pSegs []string, eventName string) bool {
	if len(pSegs) == 0 {
		return eventName == ""
	}
	if pSegs[0] == "**" {
		if len(pSegs) == 1 {
			return true
		}
		cur := eventName
		for {
			if matchCompiledSegments(pSegs[1:], cur) {
				return true
			}
			_, eRest, eMore := nextDotSegment(cur)
			if !eMore {
				return matchCompiledSegments(pSegs[1:], "")
			}
			cur = eRest
		}
	}
	if eventName == "" {
		return false
	}
	eSeg, eRest, eMore := nextDotSegment(eventName)
	if pSegs[0] == "*" || pSegs[0] == eSeg {
		if len(pSegs) == 1 {
			return !eMore
		}
		if !eMore {
			return matchCompiledSegments(pSegs[1:], "")
		}
		return matchCompiledSegments(pSegs[1:], eRest)
	}
	return false
}

func nextDotSegment(s string) (seg, rest string, hasMore bool) {
	idx := strings.IndexByte(s, '.')
	if idx < 0 {
		return s, "", false
	}
	return s[:idx], s[idx+1:], true
}

type listener struct {
	id         uint64
	name       string
	pattern    string
	compiled   compiledPattern
	priority   int
	once       bool
	serial     bool
	maxConc    int
	maxPending int
	timeout    time.Duration

	removed  atomic.Bool
	claimed  atomic.Bool
	inFlight atomic.Int64
	pending  atomic.Int64

	fnMu       sync.RWMutex
	fn         HandlerFunc
	authorizer SubscriptionAuthorizer
	serialMu   sync.Mutex
	concSem    chan struct{}

	waitMu sync.Mutex
	waitCh chan struct{}
}

func (l *listener) notifyInFlightZero() {
	l.waitMu.Lock()
	if l.waitCh != nil {
		close(l.waitCh)
		l.waitCh = nil
	}
	l.waitMu.Unlock()
	if l.removed.Load() && l.pending.Load() <= 0 {
		l.fnMu.Lock()
		l.fn = nil
		l.fnMu.Unlock()
	}
}

func (l *listener) waitQuiescent(ctx context.Context) error {
	if activeSubIDFromContext(ctx) == l.id {
		return ErrReentrantWait
	}
	for {
		if l.inFlight.Load() <= 0 {
			return nil
		}
		l.waitMu.Lock()
		if l.inFlight.Load() <= 0 {
			l.waitMu.Unlock()
			return nil
		}
		if l.waitCh == nil {
			l.waitCh = make(chan struct{})
		}
		ch := l.waitCh
		l.waitMu.Unlock()

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ch:
		}
	}
}

type listenerSnapshot struct {
	all               []*listener
	byExact           map[string][]*listener
	hasWildcard       bool
	middlewares       []MiddlewareFunc
	compiledSyncChain HandlerFunc
}

type dispatchCtxKey struct{}
type inHookKey struct{}

type mwDispatchState struct {
	recordFinalEv bool
	listenersRun  int
	matchedCount  int
	finalEv       Event
}

type dispatchCtx struct {
	parent          context.Context
	depth           int
	activeSubID     uint64
	timeout         time.Duration
	pubAuthorizer   SubscriptionAuthorizer
	mw              *mwDispatchState
	isWorker        bool
	isolatePayloads bool
	recoverPanics   bool
	subAssigned     bool
}

func (d *dispatchCtx) Deadline() (time.Time, bool) { return d.parent.Deadline() }
func (d *dispatchCtx) Done() <-chan struct{}       { return d.parent.Done() }
func (d *dispatchCtx) Err() error                  { return d.parent.Err() }
func (d *dispatchCtx) Value(key any) any {
	if key == (dispatchCtxKey{}) {
		return d
	}
	return d.parent.Value(key)
}

func newDispatchCtx(parent context.Context, depth int, activeSubID uint64, isWorker bool, timeout time.Duration) *dispatchCtx {
	return &dispatchCtx{
		parent:      parent,
		depth:       depth,
		activeSubID: activeSubID,
		timeout:     timeout,
		isWorker:    isWorker,
		subAssigned: activeSubID != 0,
	}
}

func getDispatchCtx(ctx context.Context) *dispatchCtx {
	if ctx == nil {
		return nil
	}
	if d, ok := ctx.(*dispatchCtx); ok {
		return d
	}
	if d, ok := ctx.Value(dispatchCtxKey{}).(*dispatchCtx); ok {
		return d
	}
	return nil
}

func publishDepthFromContext(ctx context.Context) int {
	if d := getDispatchCtx(ctx); d != nil {
		return d.depth
	}
	return 0
}

func activeSubIDFromContext(ctx context.Context) uint64 {
	if d := getDispatchCtx(ctx); d != nil {
		return d.activeSubID
	}
	return 0
}

func isAsyncWorkerContext(ctx context.Context) bool {
	if d := getDispatchCtx(ctx); d != nil {
		return d.isWorker
	}
	return false
}

func withAsyncWorkerContext(ctx context.Context) context.Context {
	if d := getDispatchCtx(ctx); d != nil {
		return &dispatchCtx{
			parent:      ctx,
			depth:       d.depth,
			activeSubID: d.activeSubID,
			isWorker:    true,
			timeout:     d.timeout,
		}
	}
	return &dispatchCtx{
		parent:   ctx,
		isWorker: true,
	}
}

func isInHookContext(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	v, _ := ctx.Value(inHookKey{}).(bool)
	return v
}

func withInHookContext(ctx context.Context) context.Context {
	return context.WithValue(ctx, inHookKey{}, true)
}

// Dispatcher is an alias for Bus so applications may refer to either name idiomatically.
type Dispatcher = Bus

// Bus coordinates event subscriptions, synchronous priority-ordered dispatch,
// middleware interception, flight-recorder history, and bounded asynchronous worker execution.
type Bus struct {
	cfg       DispatcherConfig
	idPrefix  string
	eventSeq  atomic.Uint64
	nextSubID atomic.Uint64

	mu          sync.Mutex
	listeners   []*listener
	middlewares []MiddlewareFunc
	snap        atomic.Pointer[listenerSnapshot]
	closed      atomic.Bool

	hooksMu sync.RWMutex
	hooks            ObservationHooks
	hasHook          atomic.Bool
	hasUnmatchedHook atomic.Bool

	// Async subsystem
	asyncMu          sync.Mutex
	asyncRunning     atomic.Bool
	asyncQueue       *boundedQueue
	asyncWorkerDone  chan struct{}
	asyncWorkersLeft atomic.Int32
	asyncMaxWorkers  int
	asyncDefaultPol  AdmissionPolicy
	asyncAtomicMulti bool
	asyncDetachCtx   bool

	// Error ring buffer
	errMu       sync.Mutex
	asyncErrors []*HandlerError
	errHead     int
	errCount    int
	errLimit    int

	// Flight-recorder ring buffer
	historyMu      sync.RWMutex
	historyLimit   atomic.Int32
	historyBuf     []RecordedEvent
	historyHead    int
	historyCount   int
	deadLetterLim  int
	deadLetterBuf  []RecordedEvent
	deadLetterHead int
	deadLetterCnt  int

	// Audit sinks and bounded operational topic cardinality limiter
	auditMu      sync.RWMutex
	auditSinks   []AuditSink
	topicLimiter *TopicMetricsLimiter

	// Atomic telemetry counters
	publishedTotal            atomic.Uint64
	dispatchedTotal           atomic.Uint64
	errorsTotal               atomic.Uint64
	panicsTotal               atomic.Uint64
	unmatchedTotal            atomic.Uint64
	asyncQueuedTotal          atomic.Uint64
	asyncDroppedTotal         atomic.Uint64
	deliveriesAccepted        atomic.Uint64
	deliveriesStarted         atomic.Uint64
	deliveriesCompleted       atomic.Uint64
	deliveriesFailed          atomic.Uint64
	deliveriesRejected        atomic.Uint64
	deliveriesDropped         atomic.Uint64
	deliveriesEvicted         atomic.Uint64
	deliveriesCoalesced       atomic.Uint64
	deliveriesCanceled        atomic.Uint64
	deliveriesAbandoned       atomic.Uint64
	activeHandlers            atomic.Int64
	totalDispatchDurationNs   atomic.Uint64
	maxDispatchDurationNs     atomic.Uint64
	totalQueueWaitNs          atomic.Uint64
	maxQueueWaitNs            atomic.Uint64
	auditPublishedTotal       atomic.Uint64
	auditFailedTotal          atomic.Uint64
	operationalPublishedTotal atomic.Uint64
	operationalDroppedTotal   atomic.Uint64
	realtimeAuthorizedTotal   atomic.Uint64
	realtimeDeniedTotal       atomic.Uint64
}

// NewBus creates a new Event Bus with default resource limits. No background
// goroutines are started until StartAsyncWorkers or StartAsync is explicitly called.
func NewBus(stopOnFirstError bool) *Bus {
	cfg := DefaultConfig()
	cfg.StopOnFirstError = stopOnFirstError
	return NewDispatcher(cfg)
}

// NewDispatcher creates a new Event Bus / Dispatcher configured with cfg.
// Zero background goroutines are started at construction.
func NewDispatcher(cfg DispatcherConfig) *Bus {
	if cfg.MaxSubscriptions <= 0 {
		cfg.MaxSubscriptions = DefaultMaxSubscriptions
	}
	if cfg.MaxPublishDepth <= 0 {
		cfg.MaxPublishDepth = DefaultMaxPublishDepth
	}
	if cfg.HistoryLimit == 0 {
		cfg.HistoryLimit = DefaultHistoryLimit
	} else if cfg.HistoryLimit < 0 {
		cfg.HistoryLimit = 0
	}
	if cfg.DeadLetterLimit == 0 {
		cfg.DeadLetterLimit = DefaultDeadLetterLimit
	} else if cfg.DeadLetterLimit < 0 {
		cfg.DeadLetterLimit = 0
	}
	if cfg.MaxHistoryPayloadBytes <= 0 {
		cfg.MaxHistoryPayloadBytes = DefaultMaxHistoryPayloadBytes
	}

	var rnd [4]byte
	_, _ = rand.Read(rnd[:])
	prefix := "ev_" + hex.EncodeToString(rnd[:]) + "_"

	b := &Bus{
		cfg:              cfg,
		idPrefix:         prefix,
		errLimit:         DefaultMaxAsyncErrors,
		deadLetterLim:    cfg.DeadLetterLimit,
		asyncDefaultPol:  cfg.DefaultAdmissionPolicy,
		asyncAtomicMulti: cfg.AtomicMultiSubscriberAdmission,
		topicLimiter:     NewTopicMetricsLimiter(cfg.MaxTrackedTopics),
	}
	for _, s := range cfg.AuditSinks {
		if s != nil {
			b.auditSinks = append(b.auditSinks, s)
		}
	}
	b.historyLimit.Store(int32(cfg.HistoryLimit))
	if cfg.HistoryLimit > 0 {
		b.historyBuf = make([]RecordedEvent, cfg.HistoryLimit)
	}
	if cfg.DeadLetterLimit > 0 {
		b.deadLetterBuf = make([]RecordedEvent, cfg.DeadLetterLimit)
	}
	b.snap.Store(&listenerSnapshot{
		byExact: make(map[string][]*listener),
	})
	b.SetHooks(cfg.Hooks)
	return b
}

func (b *Bus) nextEventID() string {
	seq := b.eventSeq.Add(1)
	var buf [32]byte
	n := copy(buf[:], b.idPrefix)
	bSlice := strconv.AppendUint(buf[:n], seq, 10)
	return string(bSlice)
}

func (b *Bus) rebuildSnapshotLocked() {
	n := len(b.listeners)
	all := make([]*listener, n)
	copy(all, b.listeners)

	byExact := make(map[string][]*listener, n)
	hasWild := false
	for _, l := range all {
		if l.compiled.kind == patternExact {
			byExact[l.compiled.raw] = append(byExact[l.compiled.raw], l)
		} else {
			hasWild = true
		}
	}

	var mws []MiddlewareFunc
	if len(b.middlewares) > 0 {
		mws = make([]MiddlewareFunc, len(b.middlewares))
		copy(mws, b.middlewares)
	}

	ls := &listenerSnapshot{
		all:         all,
		byExact:     byExact,
		hasWildcard: hasWild,
		middlewares: mws,
	}
	if len(mws) > 0 {
		chain := HandlerFunc(func(dispatchCtx context.Context, dispatchEv Event) error {
			return b.execSyncCoreFromMiddleware(ls, dispatchCtx, dispatchEv)
		})
		for i := len(mws) - 1; i >= 0; i-- {
			chain = mws[i](chain)
		}
		ls.compiledSyncChain = chain
	}
	b.snap.Store(ls)
}

func (b *Bus) execSyncCoreFromMiddleware(snap *listenerSnapshot, dispatchCtx context.Context, dispatchEv Event) error {
	listenersRun, matchedCount, err := b.dispatchSyncCore(dispatchCtx, snap, dispatchEv, nil)
	if d := getDispatchCtx(dispatchCtx); d != nil && d.mw != nil {
		d.mw.listenersRun = listenersRun
		d.mw.matchedCount = matchedCount
		if d.mw.recordFinalEv || err != nil {
			if b.cfg.IsolateSubscriberPayloads {
				d.mw.finalEv = CloneEventSafe(dispatchEv)
			} else {
				d.mw.finalEv = dispatchEv
			}
		}
	}
	return err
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
	b.rebuildSnapshotLocked()
}

// SetHistoryLimit configures the maximum number of RecordedEvents retained in the flight recorder.
// Setting limit <= 0 disables flight-recorder history retention and releases retained entries.
func (b *Bus) SetHistoryLimit(limit int) {
	b.historyMu.Lock()
	defer b.historyMu.Unlock()
	if limit <= 0 {
		b.historyLimit.Store(0)
		b.historyBuf = nil
		b.historyHead = 0
		b.historyCount = 0
		return
	}
	existing := b.recentLocked(limit)
	b.historyLimit.Store(int32(limit))
	b.historyBuf = make([]RecordedEvent, limit)
	b.historyHead = 0
	b.historyCount = len(existing)
	for i := 0; i < len(existing); i++ {
		// existing is newest-first; store oldest-first
		b.historyBuf[i] = existing[len(existing)-1-i]
	}
}

// HistoryLimit returns the configured flight-recorder ring buffer capacity (0 when disabled).
func (b *Bus) HistoryLimit() int {
	if b == nil {
		return 0
	}
	return int(b.historyLimit.Load())
}

// MiddlewareCount returns the number of registered Bus dispatch middlewares.
func (b *Bus) MiddlewareCount() int {
	if b == nil {
		return 0
	}
	snap := b.snap.Load()
	if snap == nil {
		return 0
	}
	return len(snap.middlewares)
}

// HasPublishObserver reports in O(1) lock-free time whether an event named eventName
// would be observed by flight-recorder history, telemetry hooks, extra middlewares
// beyond baselineMiddlewares, or at least one matching subscriber.
func (b *Bus) HasPublishObserver(eventName string, baselineMiddlewares int) bool {
	if b == nil || b.closed.Load() {
		return false
	}
	if b.historyLimit.Load() > 0 || b.hasUnmatchedHook.Load() {
		return true
	}
	snap := b.snap.Load()
	if snap == nil {
		return false
	}
	if len(snap.middlewares) > baselineMiddlewares {
		return true
	}
	if !snap.hasWildcard {
		return len(snap.byExact[eventName]) > 0
	}
	for _, l := range snap.all {
		if !l.removed.Load() && l.compiled.matches(eventName) {
			return true
		}
	}
	return false
}

// RecordUnmatchedFast records a synchronous unmatched event publication in O(1) zero-allocation
// time when the caller has already verified via HasPublishObserver that no history, hooks,
// extra middlewares, or matching subscribers observe the event.
func (b *Bus) RecordUnmatchedFast(ctx context.Context) error {
	if b == nil {
		return ErrNilBus
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			b.deliveriesCanceled.Add(1)
			return err
		}
	}
	if b.closed.Load() {
		b.deliveriesRejected.Add(1)
		return ErrDispatcherClosed
	}
	b.publishedTotal.Add(1)
	b.unmatchedTotal.Add(1)
	return nil
}

// MatchingSubscriberCount returns the number of active subscriptions whose pattern matches eventName.
func (b *Bus) MatchingSubscriberCount(eventName string) int {
	if b == nil || b.closed.Load() {
		return 0
	}
	clean := strings.TrimSpace(eventName)
	if clean == "" {
		return 0
	}
	snap := b.snap.Load()
	if snap == nil {
		return 0
	}
	if !snap.hasWildcard {
		return len(snap.byExact[clean])
	}
	n := 0
	for _, l := range snap.all {
		if !l.removed.Load() && l.compiled.matches(clean) {
			n++
		}
	}
	return n
}

// Subscribe registers a listener for pattern (exact event name, "*", "**", "prefix.*", "*.suffix", or "a.*.c").
// If fn is nil, pattern is empty, or the Bus is closed, an inactive Subscription is returned.
func (b *Bus) Subscribe(pattern string, fn HandlerFunc, opts ...SubscribeOptions) Subscription {
	sub, _ := b.SubscribeWithError(pattern, fn, opts...)
	return sub
}

// SubscribeWithError registers a listener for pattern and returns an explicit error if
// validation fails, the Bus is closed, or MaxSubscriptions has been reached.
func (b *Bus) SubscribeWithError(pattern string, fn HandlerFunc, opts ...SubscribeOptions) (Subscription, error) {
	if b == nil {
		return Subscription{}, ErrNilBus
	}
	if b.closed.Load() {
		return Subscription{}, ErrDispatcherClosed
	}
	if fn == nil {
		return Subscription{}, ErrNilHandler
	}
	compiled := compilePattern(pattern)
	if compiled.kind == patternInvalid {
		return Subscription{}, ErrInvalidPattern
	}
	var o SubscribeOptions
	if len(opts) > 0 {
		o = opts[0]
	}
	maxConc := o.MaxConcurrent
	if o.Serial {
		maxConc = 1
	}

	b.mu.Lock()
	if b.closed.Load() {
		b.mu.Unlock()
		return Subscription{}, ErrDispatcherClosed
	}
	if b.cfg.MaxSubscriptions > 0 && len(b.listeners) >= b.cfg.MaxSubscriptions {
		b.mu.Unlock()
		return Subscription{}, ErrSubscriptionLimitReached
	}

	id := b.nextSubID.Add(1)
	l := &listener{
		id:         id,
		name:       strings.TrimSpace(o.Name),
		pattern:    compiled.raw,
		compiled:   compiled,
		priority:   o.Priority,
		once:       o.Once,
		serial:     o.Serial || maxConc == 1,
		maxConc:    maxConc,
		maxPending: o.MaxPending,
		timeout:    o.HandlerTimeout,
		fn:         fn,
	}
	if maxConc > 1 {
		l.concSem = make(chan struct{}, maxConc)
	}

	b.listeners = append(b.listeners, l)
	sort.SliceStable(b.listeners, func(i, j int) bool {
		if b.listeners[i].priority != b.listeners[j].priority {
			return b.listeners[i].priority > b.listeners[j].priority
		}
		return b.listeners[i].id < b.listeners[j].id
	})
	b.rebuildSnapshotLocked()
	b.mu.Unlock()

	return Subscription{id: id, bus: b, l: l}, nil
}

func (b *Bus) unsubscribe(id uint64) bool {
	b.mu.Lock()
	var removedListener *listener
	for i, l := range b.listeners {
		if l.id == id {
			removedListener = l
			l.removed.Store(true)
			last := len(b.listeners) - 1
			copy(b.listeners[i:], b.listeners[i+1:])
			b.listeners[last] = nil
			b.listeners = b.listeners[:last]
			b.rebuildSnapshotLocked()
			break
		}
	}
	b.mu.Unlock()

	if removedListener == nil {
		return false
	}
	if removedListener.inFlight.Load() <= 0 && removedListener.pending.Load() <= 0 {
		removedListener.fnMu.Lock()
		removedListener.fn = nil
		removedListener.fnMu.Unlock()
	}
	return true
}

func cloneMetadataMap(in map[string]any) map[string]any {
	if in == nil {
		return nil
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

// Publish synchronously dispatches ev through any registered middlewares and to all matching
// listeners in priority order, recording the outcome in the Bus flight recorder.
func (b *Bus) Publish(ctx context.Context, ev Event) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		b.deliveriesCanceled.Add(1)
		return err
	}
	if b.closed.Load() {
		b.deliveriesRejected.Add(1)
		return ErrDispatcherClosed
	}
	ev.Name = strings.TrimSpace(ev.Name)
	if ev.Name == "" {
		b.deliveriesRejected.Add(1)
		return ErrInvalidEventName
	}
	prevD := getDispatchCtx(ctx)
	var depth int
	var prevSubID uint64
	var prevWorker bool
	var prevTimeout time.Duration
	if prevD != nil {
		depth = prevD.depth
		prevSubID = prevD.activeSubID
		prevWorker = prevD.isWorker
		prevTimeout = prevD.timeout
	}
	if depth >= b.cfg.MaxPublishDepth {
		b.deliveriesRejected.Add(1)
		return ErrMaxPublishDepthExceeded
	}

	if ev.ID == "" {
		ev.ID = b.nextEventID()
	}
	if ev.CreatedAt.IsZero() {
		ev.CreatedAt = time.Now().UTC()
	}
	if b.cfg.CloneMetadata && ev.Metadata != nil {
		ev.Metadata = cloneMetadataMap(ev.Metadata)
	}

	b.publishedTotal.Add(1)
	snap := b.snap.Load()
	hasHistory := b.historyLimit.Load() > 0
	hasHooks := b.hasHook.Load()
	flightEv := ev
	if b.cfg.IsolateSubscriberPayloads {
		flightEv = CloneEventSafe(ev)
	}

	// Fast path when no middlewares are registered
	if len(snap.middlewares) == 0 {
		if !snap.hasWildcard && len(snap.byExact[ev.Name]) == 0 {
			b.unmatchedTotal.Add(1)
			if hasHistory {
				b.recordFlight(flightEv, 0, 0, nil)
			}
			if hasHooks {
				b.emitPublishHook(ctx, PublishTelemetry{
					EventID:   ev.ID,
					EventName: ev.Name,
					Async:     false,
					Outcome:   OutcomeUnmatched,
				})
			}
			return nil
		}

		dctx := newDispatchCtx(ctx, depth+1, prevSubID, prevWorker, prevTimeout)
		dctx.isolatePayloads = b.cfg.IsolateSubscriberPayloads
		ctx = dctx

		var start time.Time
		if hasHistory || hasHooks {
			start = time.Now()
		}
		listenersRun, matchedCount, err := b.dispatchSyncCore(ctx, snap, ev, nil)
		var dur time.Duration
		if !start.IsZero() {
			dur = time.Since(start)
			b.recordDispatchLatency(dur)
		}
		if matchedCount == 0 {
			b.unmatchedTotal.Add(1)
		}
		if err != nil {
			b.errorsTotal.Add(1)
		}
		if hasHistory || err != nil {
			b.recordFlight(flightEv, dur, listenersRun, err)
		}
		if hasHooks {
			outcome := OutcomeCompleted
			if matchedCount == 0 {
				outcome = OutcomeUnmatched
			} else if err != nil {
				outcome = OutcomeFailed
			}
			b.emitPublishHook(ctx, PublishTelemetry{
				EventID:            ev.ID,
				EventName:          ev.Name,
				Async:              false,
				Outcome:            outcome,
				MatchedSubscribers: matchedCount,
				AcceptedDeliveries: listenersRun,
				Duration:           dur,
				Err:                err,
			})
		}
		return err
	}

	// Middleware chain path (uses pre-compiled snap.compiledSyncChain)
	var start time.Time
	if hasHistory || hasHooks {
		start = time.Now()
	}
	mwState := &mwDispatchState{
		recordFinalEv: hasHistory || hasHooks,
		finalEv:       flightEv,
	}
	dctx := newDispatchCtx(ctx, depth+1, prevSubID, prevWorker, prevTimeout)
	dctx.isolatePayloads = b.cfg.IsolateSubscriberPayloads
	dctx.mw = mwState
	ctx = dctx

	err := snap.compiledSyncChain(ctx, ev)
	listenersRun := mwState.listenersRun
	matchedCount := mwState.matchedCount
	var dur time.Duration
	if !start.IsZero() {
		dur = time.Since(start)
		b.recordDispatchLatency(dur)
	}
	if matchedCount == 0 {
		b.unmatchedTotal.Add(1)
	}
	if err != nil {
		b.errorsTotal.Add(1)
	}
	if hasHistory || err != nil {
		b.recordFlight(mwState.finalEv, dur, listenersRun, err)
	}
	if hasHooks {
		outcome := OutcomeCompleted
		if matchedCount == 0 {
			outcome = OutcomeUnmatched
		} else if err != nil {
			outcome = OutcomeFailed
		}
		b.emitPublishHook(ctx, PublishTelemetry{
			EventID:            mwState.finalEv.ID,
			EventName:          mwState.finalEv.Name,
			Async:              false,
			Outcome:            outcome,
			MatchedSubscribers: matchedCount,
			AcceptedDeliveries: listenersRun,
			Duration:           dur,
			Err:                err,
		})
	}
	return err
}

// PublishWithReport synchronously dispatches ev and returns a detailed PublishReport
// containing per-subscriber outcomes, timings, and errors.
func (b *Bus) PublishWithReport(ctx context.Context, ev Event, opts ...PublishOptions) (PublishReport, error) {
	var pubOpt PublishOptions
	if len(opts) > 0 {
		pubOpt = opts[0]
	}
	return b.publishWithReportInternal(ctx, ev, pubOpt, nil, false)
}

func (b *Bus) publishWithReportInternal(
	ctx context.Context,
	ev Event,
	pubOpt PublishOptions,
	pubAuth SubscriptionAuthorizer,
	recoverPanics bool,
) (PublishReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	report := PublishReport{
		EventID:   ev.ID,
		EventName: strings.TrimSpace(ev.Name),
	}
	if err := ctx.Err(); err != nil {
		b.deliveriesCanceled.Add(1)
		report.Outcome = OutcomeCanceled
		report.Err = err
		return report, err
	}
	if b.closed.Load() {
		b.deliveriesRejected.Add(1)
		report.Outcome = OutcomeRejected
		report.Err = ErrDispatcherClosed
		return report, ErrDispatcherClosed
	}
	if report.EventName == "" {
		b.deliveriesRejected.Add(1)
		report.Outcome = OutcomeRejected
		report.Err = ErrInvalidEventName
		return report, ErrInvalidEventName
	}
	prevD := getDispatchCtx(ctx)
	var depth int
	var prevSubID uint64
	var prevWorker bool
	var prevTimeout time.Duration
	if prevD != nil {
		depth = prevD.depth
		prevSubID = prevD.activeSubID
		prevWorker = prevD.isWorker
		prevTimeout = prevD.timeout
	}
	if depth >= b.cfg.MaxPublishDepth {
		b.deliveriesRejected.Add(1)
		report.Outcome = OutcomeRejected
		report.Err = ErrMaxPublishDepthExceeded
		return report, ErrMaxPublishDepthExceeded
	}

	ev.Name = report.EventName
	if ev.ID == "" {
		ev.ID = b.nextEventID()
	}
	report.EventID = ev.ID
	if ev.CreatedAt.IsZero() {
		ev.CreatedAt = time.Now().UTC()
	}
	if b.cfg.CloneMetadata && ev.Metadata != nil {
		ev.Metadata = cloneMetadataMap(ev.Metadata)
	}
	if pubOpt.HandlerTimeout > 0 {
		prevTimeout = pubOpt.HandlerTimeout
	}
	dctx := newDispatchCtx(ctx, depth+1, prevSubID, prevWorker, prevTimeout)
	dctx.isolatePayloads = b.cfg.IsolateSubscriberPayloads || pubOpt.IsolateSubscriberPayloads
	dctx.pubAuthorizer = pubAuth
	dctx.recoverPanics = recoverPanics
	ctx = dctx

	b.publishedTotal.Add(1)
	snap := b.snap.Load()
	start := time.Now()
	finalEv := ev
	if dctx.isolatePayloads {
		finalEv = CloneEventSafe(ev)
	}

	coreDispatch := func(dispatchCtx context.Context, dispatchEv Event) error {
		if dctx.isolatePayloads {
			finalEv = CloneEventSafe(dispatchEv)
		} else {
			finalEv = dispatchEv
		}
		_, _, err := b.dispatchSyncCore(dispatchCtx, snap, dispatchEv, &report)
		return err
	}

	var err error
	if len(snap.middlewares) == 0 {
		err = coreDispatch(ctx, ev)
	} else {
		chain := HandlerFunc(coreDispatch)
		for i := len(snap.middlewares) - 1; i >= 0; i-- {
			chain = snap.middlewares[i](chain)
		}
		err = chain(ctx, ev)
	}

	dur := time.Since(start)
	report.Duration = dur
	report.Err = err
	b.recordDispatchLatency(dur)

	if report.MatchedSubscribers == 0 {
		b.unmatchedTotal.Add(1)
		report.Outcome = OutcomeUnmatched
	} else if err != nil {
		b.errorsTotal.Add(1)
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			if report.CompletedDeliveries == 0 && report.FailedDeliveries == 0 {
				report.Outcome = OutcomeCanceled
			} else {
				report.Outcome = OutcomePartial
			}
		} else {
			report.Outcome = OutcomeFailed
		}
	} else if report.RejectedDeliveries > 0 {
		if report.CompletedDeliveries > 0 {
			report.Outcome = OutcomePartial
		} else {
			report.Outcome = OutcomeRejected
		}
	} else {
		report.Outcome = OutcomeCompleted
	}

	if b.historyLimit.Load() > 0 || err != nil {
		b.recordFlight(finalEv, dur, report.StartedDeliveries, err)
	}
	if b.hasHook.Load() {
		b.emitPublishHook(ctx, PublishTelemetry{
			EventID:            finalEv.ID,
			EventName:          finalEv.Name,
			Async:              false,
			Outcome:            report.Outcome,
			MatchedSubscribers: report.MatchedSubscribers,
			AcceptedDeliveries: report.AcceptedDeliveries,
			Duration:           dur,
			Err:                err,
		})
	}
	return report, err
}

type pubTimeoutOverrideKey struct{}

func (b *Bus) dispatchSyncCore(
	dispatchCtx context.Context,
	snap *listenerSnapshot,
	dispatchEv Event,
	report *PublishReport,
) (listenersRun int, matchedCount int, retErr error) {
	// Fast path: no wildcards registered
	var matched []*listener
	var stackBuf [16]*listener
	if !snap.hasWildcard {
		matched = snap.byExact[dispatchEv.Name]
	} else {
		matched = stackBuf[:0]
		for _, l := range snap.all {
			if l.compiled.matches(dispatchEv.Name) {
				matched = append(matched, l)
			}
		}
	}

	matchedCount = len(matched)
	if report != nil {
		report.MatchedSubscribers = matchedCount
		if matchedCount > 0 {
			report.SubscriberResults = make([]SubscriberResult, 0, matchedCount)
		}
	}
	if matchedCount == 0 {
		return 0, 0, nil
	}

	stopFirst := b.cfg.StopOnFirstError
	var errs []error
	hasHooks := b.hasHook.Load()
	d := getDispatchCtx(dispatchCtx)
	isolate := b.cfg.IsolateSubscriberPayloads
	var pubAuth SubscriptionAuthorizer
	if d != nil {
		if d.isolatePayloads {
			isolate = true
		}
		pubAuth = d.pubAuthorizer
	}

	for idx, l := range matched {
		if err := dispatchCtx.Err(); err != nil {
			remaining := matchedCount - idx
			b.deliveriesCanceled.Add(uint64(remaining))
			if report != nil {
				report.CanceledDeliveries += remaining
				for _, rem := range matched[idx:] {
					report.SubscriberResults = append(report.SubscriberResults, SubscriberResult{
						SubscriptionID: rem.id,
						SubscriberName: rem.name,
						Pattern:        rem.pattern,
						Status:         StatusCanceled,
						Err:            err,
						Error:          err.Error(),
					})
				}
			}
			errs = append(errs, err)
			break
		}

		// Check if subscription was concurrently removed
		if l.removed.Load() {
			if report != nil {
				report.SkippedUnsubscribed++
				report.SubscriberResults = append(report.SubscriberResults, SubscriberResult{
					SubscriptionID: l.id,
					SubscriberName: l.name,
					Pattern:        l.pattern,
					Status:         StatusSkippedUnsubscribed,
				})
			}
			continue
		}

		subEv := dispatchEv
		if l.authorizer != nil || pubAuth != nil {
			subEv = RedactEvent(CloneEventSafe(dispatchEv))
			if !evalAuthorizers(dispatchCtx, l.id, subEv, l.authorizer, pubAuth) {
				b.realtimeDeniedTotal.Add(1)
				b.deliveriesRejected.Add(1)
				if report != nil {
					report.RejectedDeliveries++
					report.SubscriberResults = append(report.SubscriberResults, SubscriberResult{
						SubscriptionID: l.id,
						SubscriberName: l.name,
						Pattern:        l.pattern,
						Status:         StatusUnauthorized,
						Err:            ErrSubscriptionUnauthorized,
						Error:          ErrSubscriptionUnauthorized.Error(),
					})
				}
				continue
			}
			b.realtimeAuthorizedTotal.Add(1)
		} else if isolate {
			subEv = CloneEventSafe(dispatchEv)
		}

		// Atomic one-shot claim
		if l.once {
			if !l.claimed.CompareAndSwap(false, true) {
				if report != nil {
					report.SkippedUnsubscribed++
					report.SubscriberResults = append(report.SubscriberResults, SubscriberResult{
						SubscriptionID: l.id,
						SubscriberName: l.name,
						Pattern:        l.pattern,
						Status:         StatusSkippedUnsubscribed,
					})
				}
				continue
			}
			l.pending.Add(1)
			b.unsubscribe(l.id)
		}

		b.deliveriesAccepted.Add(1)
		if report != nil {
			report.AcceptedDeliveries++
		}

		listenersRun++
		b.dispatchedTotal.Add(1)
		b.deliveriesStarted.Add(1)
		if report != nil {
			report.StartedDeliveries++
		}

		hErr, panicked, dur, skipped := b.executeListener(dispatchCtx, l, subEv, 0, hasHooks)
		if l.once {
			if l.pending.Add(-1) <= 0 && l.inFlight.Load() <= 0 && l.removed.Load() {
				l.fnMu.Lock()
				l.fn = nil
				l.fnMu.Unlock()
			}
		}
		if skipped {
			if report != nil {
				report.SkippedUnsubscribed++
				report.SubscriberResults = append(report.SubscriberResults, SubscriberResult{
					SubscriptionID: l.id,
					SubscriberName: l.name,
					Pattern:        l.pattern,
					Status:         StatusSkippedUnsubscribed,
				})
			}
			continue
		}

		if hErr != nil {
			b.deliveriesFailed.Add(1)
			if panicked {
				b.panicsTotal.Add(1)
			}
			if report != nil {
				report.FailedDeliveries++
				if panicked {
					report.PanickedDeliveries++
				}
				status := StatusFailed
				if panicked {
					status = StatusPanicked
				}
				report.SubscriberResults = append(report.SubscriberResults, SubscriberResult{
					SubscriptionID: l.id,
					SubscriberName: l.name,
					Pattern:        l.pattern,
					Status:         status,
					Duration:       dur,
					Panicked:       panicked,
					Err:            hErr,
					Error:          hErr.Error(),
				})
			}
			errs = append(errs, hErr)
			if stopFirst {
				break
			}
		} else {
			b.deliveriesCompleted.Add(1)
			if report != nil {
				report.CompletedDeliveries++
				report.SubscriberResults = append(report.SubscriberResults, SubscriberResult{
					SubscriptionID: l.id,
					SubscriberName: l.name,
					Pattern:        l.pattern,
					Status:         StatusCompleted,
					Duration:       dur,
				})
			}
		}
	}

	if len(errs) == 0 {
		return listenersRun, matchedCount, nil
	}
	if len(errs) == 1 {
		return listenersRun, matchedCount, errs[0]
	}
	return listenersRun, matchedCount, errors.Join(errs...)
}

func (b *Bus) executeListener(
	ctx context.Context,
	l *listener,
	ev Event,
	queueWait time.Duration,
	hasHooks bool,
) (hErr *HandlerError, panicked bool, dur time.Duration, skipped bool) {
	l.inFlight.Add(1)
	b.activeHandlers.Add(1)
	defer func() {
		b.activeHandlers.Add(-1)
		if l.inFlight.Add(-1) <= 0 {
			l.notifyInFlightZero()
		}
	}()

	l.fnMu.RLock()
	fn := l.fn
	l.fnMu.RUnlock()
	if fn == nil {
		return nil, false, 0, true
	}

	// Enforce per-subscription serialization or concurrency bound
	if l.serial {
		l.serialMu.Lock()
		defer l.serialMu.Unlock()
	} else if l.concSem != nil {
		select {
		case l.concSem <- struct{}{}:
			defer func() { <-l.concSem }()
		case <-ctx.Done():
			return &HandlerError{
				EventID:        ev.ID,
				EventName:      ev.Name,
				SubscriptionID: l.id,
				Pattern:        l.pattern,
				SubscriberName: l.name,
				Cause:          ctx.Err(),
			}, false, 0, false
		}
	}

	// Re-check removal if it waited on serialMu or concSem
	if l.removed.Load() && !l.once {
		return nil, false, 0, true
	}

	var callCtx context.Context = ctx
	var dctx *dispatchCtx
	if d, ok := ctx.(*dispatchCtx); ok && (!d.subAssigned || d.activeSubID == l.id) {
		d.activeSubID = l.id
		d.subAssigned = true
		dctx = d
	} else {
		d := getDispatchCtx(ctx)
		var depth int
		var isWorker bool
		var pubTimeout time.Duration
		var isolate bool
		var pubAuth SubscriptionAuthorizer
		var recov bool
		if d != nil {
			depth = d.depth
			isWorker = d.isWorker
			pubTimeout = d.timeout
			isolate = d.isolatePayloads
			pubAuth = d.pubAuthorizer
			recov = d.recoverPanics
		}
		dctx = newDispatchCtx(ctx, depth, l.id, isWorker, pubTimeout)
		dctx.isolatePayloads = isolate
		dctx.pubAuthorizer = pubAuth
		dctx.recoverPanics = recov
		callCtx = dctx
	}

	timeout := l.timeout
	if timeout <= 0 {
		timeout = b.cfg.DefaultHandlerTimeout
	}
	if dctx != nil && dctx.timeout > 0 {
		timeout = dctx.timeout
	}
	if override, ok := ctx.Value(pubTimeoutOverrideKey{}).(time.Duration); ok && override > 0 {
		timeout = override
	}
	var cancel context.CancelFunc
	if timeout > 0 {
		callCtx, cancel = context.WithTimeout(callCtx, timeout)
		defer cancel()
	}

	if hasHooks {
		b.emitDeliveryStartHook(callCtx, DeliveryTelemetry{
			EventID:        ev.ID,
			EventName:      ev.Name,
			SubscriptionID: l.id,
			SubscriberName: l.name,
			Pattern:        l.pattern,
			Status:         StatusAccepted,
			QueueWait:      queueWait,
		})
	}

	var start time.Time
	if hasHooks || b.historyLimit.Load() > 0 {
		start = time.Now()
	}

	var panicVal any
	var rawErr error
	func() {
		defer func() {
			if rec := recover(); rec != nil {
				panicked = true
				panicVal = rec
				hErr = &HandlerError{
					EventID:        ev.ID,
					EventName:      ev.Name,
					SubscriptionID: l.id,
					Pattern:        l.pattern,
					SubscriberName: l.name,
					Cause:          fmt.Errorf("%w: %v", ErrHandlerPanic, rec),
					PanicValue:     rec,
					Panicked:       true,
				}
			}
		}()
		rawErr = fn(callCtx, ev)
	}()

	if !start.IsZero() {
		dur = time.Since(start)
	}
	if !panicked && rawErr != nil {
		if existing, ok := rawErr.(*HandlerError); ok {
			hErr = existing
		} else {
			hErr = &HandlerError{
				EventID:        ev.ID,
				EventName:      ev.Name,
				SubscriptionID: l.id,
				Pattern:        l.pattern,
				SubscriberName: l.name,
				Cause:          rawErr,
			}
		}
	}

	if hasHooks {
		status := StatusCompleted
		if panicked {
			status = StatusPanicked
		} else if hErr != nil {
			status = StatusFailed
		}
		b.emitDeliveryCompleteHook(callCtx, DeliveryTelemetry{
			EventID:        ev.ID,
			EventName:      ev.Name,
			SubscriptionID: l.id,
			SubscriberName: l.name,
			Pattern:        l.pattern,
			Status:         status,
			QueueWait:      queueWait,
			Duration:       dur,
			Panicked:       panicked,
			Err:            hErr,
		})
	}

	if panicked && b.cfg.PanicPolicy == PanicPropagate && (dctx == nil || !dctx.recoverPanics) {
		panic(panicVal)
	}

	return hErr, panicked, dur, false
}

// Topic binds a compile-time payload type T to an event topic name, providing
// strongly typed publish and subscribe operations on any *Bus / *Dispatcher.
type Topic[T any] struct {
	name string
}

// NewTopic creates a strongly typed Topic[T] descriptor for the given event name.
func NewTopic[T any](name string) Topic[T] {
	return Topic[T]{name: strings.TrimSpace(name)}
}

// Name returns the canonical event topic name.
func (t Topic[T]) Name() string { return t.name }

// Subscribe registers a strongly typed listener for Topic[T] on bus.
func (t Topic[T]) Subscribe(bus *Bus, fn func(ctx context.Context, payload T, ev Event) error, opts ...SubscribeOptions) Subscription {
	return SubscribeTyped[T](bus, t.name, fn, opts...)
}

// Publish dispatches payload synchronously under Topic[T] on bus.
func (t Topic[T]) Publish(ctx context.Context, bus *Bus, payload T, metadata ...map[string]any) error {
	return PublishTyped[T](ctx, bus, t.name, payload, metadata...)
}

// PublishAsync enqueues payload for bounded asynchronous dispatch under Topic[T] on bus.
func (t Topic[T]) PublishAsync(ctx context.Context, bus *Bus, payload T, metadata ...map[string]any) error {
	return PublishAsyncTyped[T](ctx, bus, t.name, payload, metadata...)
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
		return fmt.Errorf("%w for %q: got %T", ErrPayloadTypeMismatch, ev.Name, ev.Payload)
	}, opts...)
}

// PublishTyped publishes a strongly typed payload T under event name.
func PublishTyped[T any](ctx context.Context, bus *Bus, name string, payload T, metadata ...map[string]any) error {
	if bus == nil {
		return ErrNilBus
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

// PublishAsyncTyped enqueues a strongly typed payload T for bounded asynchronous dispatch.
func PublishAsyncTyped[T any](ctx context.Context, bus *Bus, name string, payload T, metadata ...map[string]any) error {
	if bus == nil {
		return ErrNilBus
	}
	var meta map[string]any
	if len(metadata) > 0 {
		meta = metadata[0]
	}
	return bus.PublishAsync(ctx, Event{
		Name:     name,
		Payload:  payload,
		Metadata: meta,
	})
}

// PublishStruct publishes a struct implementing NamedEvent using its canonical EventName().
func PublishStruct[T NamedEvent](ctx context.Context, bus *Bus, payload T, metadata ...map[string]any) error {
	return PublishTyped(ctx, bus, payload.EventName(), payload, metadata...)
}
