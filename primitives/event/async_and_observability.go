package event

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// AsyncConfig configures the bounded asynchronous worker pool and queue budgets.
type AsyncConfig struct {
	// Workers sets the exact number of background worker goroutines (default DefaultAsyncWorkers).
	Workers int
	// QueueCapacity sets the maximum number of queued subscriber deliveries (default DefaultAsyncQueueCapacity).
	QueueCapacity int
	// MaxQueuedBytes sets the maximum total byte budget across queued async deliveries (default DefaultMaxQueuedBytes).
	MaxQueuedBytes int64
	// AdmissionPolicy sets the default overload policy when QueueCapacity or MaxQueuedBytes is reached.
	AdmissionPolicy AdmissionPolicy
	// AtomicMultiSubscriberAdmission requires all matched subscribers for an event to have
	// available capacity before any delivery is enqueued. When false, PartialAdmission applies.
	AtomicMultiSubscriberAdmission bool
	// DetachPublishContext detaches cancellation from the publisher's context when enqueuing.
	// By default (false), the publisher's context is propagated directly so queued or running
	// deliveries observe caller cancellation.
	DetachPublishContext bool
}

// DefaultAsyncConfig returns the default bounded AsyncConfig.
func DefaultAsyncConfig() AsyncConfig {
	return AsyncConfig{
		Workers:         DefaultAsyncWorkers,
		QueueCapacity:   DefaultAsyncQueueCapacity,
		MaxQueuedBytes:  DefaultMaxQueuedBytes,
		AdmissionPolicy: AdmissionReject,
	}
}

// ShutdownOptions configures how Shutdown and Close handle pending asynchronous work.
type ShutdownOptions struct {
	// CancelPending immediately evacuates and abandons any unstarted queued deliveries
	// instead of draining them before stopping workers.
	CancelPending bool
}

// ShutdownReport describes the state of the Bus after a Shutdown or ShutdownAsyncWorkers call.
type ShutdownReport struct {
	TimedOut                  bool     `json:"timed_out"`
	ActiveWorkersRemaining    int      `json:"active_workers_remaining"`
	ActiveSyncRemaining       int      `json:"active_sync_remaining"`
	AbandonedQueuedDeliveries int      `json:"abandoned_queued_deliveries"`
	OccupiedSubscriptions     []uint64 `json:"occupied_subscriptions,omitempty"`
}

// ShutdownError is returned when a caller-supplied shutdown context expires before
// all active handlers have completed. It wraps the context error (for example,
// context.DeadlineExceeded) and carries a diagnostic ShutdownReport.
type ShutdownError struct {
	Cause  error
	Report ShutdownReport
}

func (e *ShutdownError) Error() string {
	if e == nil {
		return ""
	}
	return fmt.Sprintf(
		"event: shutdown incomplete (%v): active_workers=%d active_sync=%d abandoned_queued=%d occupied_subscriptions=%v",
		e.Cause,
		e.Report.ActiveWorkersRemaining,
		e.Report.ActiveSyncRemaining,
		e.Report.AbandonedQueuedDeliveries,
		e.Report.OccupiedSubscriptions,
	)
}

func (e *ShutdownError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

// PublishTelemetry is passed to ObservationHooks.OnPublish without retaining event payloads.
type PublishTelemetry struct {
	EventID             string
	EventName           string
	Async               bool
	Outcome             PublishOutcome
	MatchedSubscribers  int
	AcceptedDeliveries  int
	RejectedDeliveries  int
	DroppedDeliveries   int
	CoalescedDeliveries int
	Duration            time.Duration
	Err                 error
}

// DeliveryTelemetry is passed to ObservationHooks.OnDeliveryStart and OnDeliveryComplete.
type DeliveryTelemetry struct {
	EventID        string
	EventName      string
	SubscriptionID uint64
	SubscriberName string
	Pattern        string
	Status         DeliveryStatus
	QueueWait      time.Duration
	Duration       time.Duration
	Panicked       bool
	Err            error
}

// ObservationHooks provides dependency-free, non-allocating telemetry callbacks for
// observing publication and delivery lifecycle transitions without retaining payloads.
// All hooks are wrapped in panic recovery and reentrancy guards.
type ObservationHooks struct {
	OnPublish              func(info PublishTelemetry)
	OnDeliveryStart        func(info DeliveryTelemetry)
	OnDeliveryComplete     func(info DeliveryTelemetry)
	SkipUnmatchedOnPublish bool
}

// SetHooks installs or replaces the observation hooks on the Bus.
func (b *Bus) SetHooks(hooks ObservationHooks) {
	b.hooksMu.Lock()
	b.hooks = hooks
	active := hooks.OnPublish != nil || hooks.OnDeliveryStart != nil || hooks.OnDeliveryComplete != nil
	b.hasHook.Store(active)
	b.hasUnmatchedHook.Store(hooks.OnPublish != nil && !hooks.SkipUnmatchedOnPublish)
	b.hooksMu.Unlock()
}

func (b *Bus) emitPublishHook(ctx context.Context, info PublishTelemetry) {
	if isInHookContext(ctx) {
		return
	}
	b.hooksMu.RLock()
	fn := b.hooks.OnPublish
	b.hooksMu.RUnlock()
	if fn == nil {
		return
	}
	defer func() { _ = recover() }()
	fn(info)
}

func (b *Bus) emitDeliveryStartHook(ctx context.Context, info DeliveryTelemetry) {
	if isInHookContext(ctx) {
		return
	}
	b.hooksMu.RLock()
	fn := b.hooks.OnDeliveryStart
	b.hooksMu.RUnlock()
	if fn == nil {
		return
	}
	defer func() { _ = recover() }()
	fn(info)
}

func (b *Bus) emitDeliveryCompleteHook(ctx context.Context, info DeliveryTelemetry) {
	if isInHookContext(ctx) {
		return
	}
	b.hooksMu.RLock()
	fn := b.hooks.OnDeliveryComplete
	b.hooksMu.RUnlock()
	if fn == nil {
		return
	}
	defer func() { _ = recover() }()
	fn(info)
}

// EstimateEventBytes computes the memory budget footprint of ev in bytes.
// Callers may set Event.ByteSize explicitly or implement ByteSizer on their payload;
// otherwise common Go types ([]byte, string, maps, slices) are measured directly
// alongside a 128-byte base envelope header.
func EstimateEventBytes(ev Event) int64 {
	const baseOverhead = 128
	total := int64(baseOverhead + len(ev.ID) + len(ev.Name) + len(ev.Source) + len(ev.TraceID) + len(ev.SpanID) + len(ev.BroadcastTopic) + len(ev.CoalesceKey))
	if ev.ByteSize > 0 {
		total += int64(ev.ByteSize)
	} else if ev.Payload != nil {
		switch p := ev.Payload.(type) {
		case ByteSizer:
			if n := p.ByteSize(); n > 0 {
				total += int64(n)
			}
		case []byte:
			total += int64(len(p))
		case string:
			total += int64(len(p))
		case []string:
			for _, s := range p {
				total += int64(16 + len(s))
			}
		case map[string]string:
			for k, v := range p {
				total += int64(32 + len(k) + len(v))
			}
		case map[string]any:
			for k, v := range p {
				total += int64(32 + len(k))
				if s, ok := v.(string); ok {
					total += int64(len(s))
				} else if bs, ok := v.([]byte); ok {
					total += int64(len(bs))
				}
			}
		default:
			total += 64
		}
	}
	for k, v := range ev.Metadata {
		total += int64(32 + len(k))
		if s, ok := v.(string); ok {
			total += int64(len(s))
		}
	}
	return total
}

// AsyncReceipt represents an accepted or partially accepted asynchronous publication
// and allows callers to wait for its matched deliveries to complete.
type AsyncReceipt struct {
	done      chan struct{}
	remaining atomic.Int32
	mu        sync.Mutex
	report    PublishReport
	errs      []error
	bus       *Bus
	ev        Event
	start     time.Time
}

func newAsyncReceipt(bus *Bus, ev Event, initialReport PublishReport, pendingCount int) *AsyncReceipt {
	r := &AsyncReceipt{
		done:   make(chan struct{}),
		report: initialReport,
		bus:    bus,
		ev:     ev,
		start:  time.Now(),
	}
	r.remaining.Store(int32(pendingCount))
	if pendingCount <= 0 {
		r.finalize()
	}
	return r
}

func (r *AsyncReceipt) recordSubscriberOutcome(res SubscriberResult) {
	r.mu.Lock()
	for i := range r.report.SubscriberResults {
		if r.report.SubscriberResults[i].SubscriptionID == res.SubscriptionID &&
			r.report.SubscriberResults[i].Status == StatusAccepted {
			r.report.SubscriberResults[i] = res
			break
		}
	}
	switch res.Status {
	case StatusCompleted:
		r.report.StartedDeliveries++
		r.report.CompletedDeliveries++
	case StatusFailed:
		r.report.StartedDeliveries++
		r.report.FailedDeliveries++
		if res.Err != nil {
			r.errs = append(r.errs, res.Err)
		}
	case StatusPanicked:
		r.report.StartedDeliveries++
		r.report.FailedDeliveries++
		r.report.PanickedDeliveries++
		if res.Err != nil {
			r.errs = append(r.errs, res.Err)
		}
	case StatusCanceled:
		r.report.CanceledDeliveries++
		if res.Err != nil {
			r.errs = append(r.errs, res.Err)
		}
	case StatusAbandoned:
		r.report.AbandonedDeliveries++
	case StatusEvicted:
		r.report.DroppedDeliveries++
	case StatusSkippedUnsubscribed:
		r.report.SkippedUnsubscribed++
	case StatusUnauthorized:
		r.report.RejectedDeliveries++
	}
	r.mu.Unlock()

	if r.remaining.Add(-1) == 0 {
		r.finalize()
	}
}

func (r *AsyncReceipt) finalize() {
	r.mu.Lock()
	r.report.Duration = time.Since(r.start)
	if len(r.errs) == 1 {
		r.report.Err = r.errs[0]
	} else if len(r.errs) > 1 {
		r.report.Err = errors.Join(r.errs...)
	}
	if r.report.MatchedSubscribers == 0 {
		r.report.Outcome = OutcomeUnmatched
	} else if r.report.FailedDeliveries > 0 {
		r.report.Outcome = OutcomeFailed
	} else if r.report.AbandonedDeliveries > 0 || r.report.RejectedDeliveries > 0 || r.report.DroppedDeliveries > 0 {
		if r.report.CompletedDeliveries > 0 {
			r.report.Outcome = OutcomePartial
		} else if r.report.DroppedDeliveries > 0 {
			r.report.Outcome = OutcomeDropped
		} else {
			r.report.Outcome = OutcomeRejected
		}
	} else if r.report.CanceledDeliveries > 0 && r.report.CompletedDeliveries == 0 {
		r.report.Outcome = OutcomeCanceled
	} else if r.report.CompletedDeliveries > 0 {
		r.report.Outcome = OutcomeCompleted
	}
	repCopy := r.report
	errCopy := r.report.Err
	r.mu.Unlock()

	if r.bus != nil && (r.bus.historyLimit.Load() > 0 || errCopy != nil) {
		r.bus.recordFlight(r.ev, repCopy.Duration, repCopy.StartedDeliveries, errCopy)
	}
	close(r.done)
}

// Done returns a channel that is closed when all accepted deliveries for this
// asynchronous publication have finished, been canceled, or been abandoned.
func (r *AsyncReceipt) Done() <-chan struct{} {
	return r.done
}

// Wait blocks until all accepted deliveries for this asynchronous publication finish
// or ctx expires, returning the completed PublishReport and any handler errors.
func (r *AsyncReceipt) Wait(ctx context.Context) (PublishReport, error) {
	if r == nil {
		return PublishReport{}, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	select {
	case <-r.done:
		r.mu.Lock()
		rep := r.report
		rep.SubscriberResults = append([]SubscriberResult(nil), r.report.SubscriberResults...)
		err := r.report.Err
		r.mu.Unlock()
		return rep, err
	case <-ctx.Done():
		r.mu.Lock()
		rep := r.report
		rep.SubscriberResults = append([]SubscriberResult(nil), r.report.SubscriberResults...)
		r.mu.Unlock()
		return rep, ctx.Err()
	}
}

type asyncDeliveryTask struct {
	ctx         context.Context
	ev          Event
	sub         *listener
	coalesceKey string
	bytes       int64
	enqueuedAt  time.Time
	receipt     *AsyncReceipt
}

type boundedQueue struct {
	mu           sync.Mutex
	buf          []asyncDeliveryTask
	head         int
	tail         int
	count        int
	capacity     int
	bytes        int64
	maxBytes     int64
	closing      bool
	stateChanged chan struct{}
}

func newBoundedQueue(capacity int, maxBytes int64) *boundedQueue {
	if capacity <= 0 {
		capacity = DefaultAsyncQueueCapacity
	}
	if maxBytes <= 0 {
		maxBytes = DefaultMaxQueuedBytes
	}
	return &boundedQueue{
		buf:          make([]asyncDeliveryTask, capacity),
		capacity:     capacity,
		maxBytes:     maxBytes,
		stateChanged: make(chan struct{}),
	}
}

func (q *boundedQueue) broadcastLocked() {
	close(q.stateChanged)
	q.stateChanged = make(chan struct{})
}

func (q *boundedQueue) stats() (depth, capacity int, bytes, maxBytes int64) {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.count, q.capacity, q.bytes, q.maxBytes
}

func (q *boundedQueue) pop(ctx context.Context) (asyncDeliveryTask, bool) {
	q.mu.Lock()
	for q.count == 0 && !q.closing {
		waitCh := q.stateChanged
		q.mu.Unlock()
		select {
		case <-waitCh:
		case <-ctx.Done():
			return asyncDeliveryTask{}, false
		}
		q.mu.Lock()
	}
	if q.count == 0 {
		q.mu.Unlock()
		return asyncDeliveryTask{}, false
	}
	task := q.buf[q.head]
	q.buf[q.head] = asyncDeliveryTask{} // release references immediately for GC
	q.head = (q.head + 1) % q.capacity
	q.count--
	q.bytes -= task.bytes
	if q.bytes < 0 {
		q.bytes = 0
	}
	q.broadcastLocked()
	q.mu.Unlock()
	return task, true
}

func (q *boundedQueue) evacuateLocked() []asyncDeliveryTask {
	if q.count == 0 {
		return nil
	}
	evacuated := make([]asyncDeliveryTask, 0, q.count)
	for i := 0; i < q.count; i++ {
		idx := (q.head + i) % q.capacity
		t := q.buf[idx]
		q.buf[idx] = asyncDeliveryTask{}
		if t.sub != nil {
			t.sub.pending.Add(-1)
		}
		evacuated = append(evacuated, t)
	}
	q.head = 0
	q.tail = 0
	q.count = 0
	q.bytes = 0
	q.broadcastLocked()
	return evacuated
}

// StartAsyncWorkers starts a bounded pool of background goroutines for PublishAsync.
// If workers <= 0, DefaultAsyncWorkers (2) is used. If queueCapacity <= 0, DefaultAsyncQueueCapacity (128) is used.
func (b *Bus) StartAsyncWorkers(workers, queueCapacity int) {
	cfg := DefaultAsyncConfig()
	if workers > 0 {
		cfg.Workers = workers
	}
	if queueCapacity > 0 {
		cfg.QueueCapacity = queueCapacity
	}
	cfg.AdmissionPolicy = b.cfg.DefaultAdmissionPolicy
	cfg.AtomicMultiSubscriberAdmission = b.cfg.AtomicMultiSubscriberAdmission
	_ = b.StartAsync(cfg)
}

// StartAsync configures and starts the bounded asynchronous worker pool.
// Calling StartAsync when workers are already running is a safe no-op.
func (b *Bus) StartAsync(cfg AsyncConfig) error {
	if b.closed.Load() {
		return ErrDispatcherClosed
	}
	if cfg.Workers <= 0 {
		cfg.Workers = DefaultAsyncWorkers
	}
	if cfg.QueueCapacity <= 0 {
		cfg.QueueCapacity = DefaultAsyncQueueCapacity
	}
	if cfg.MaxQueuedBytes <= 0 {
		cfg.MaxQueuedBytes = DefaultMaxQueuedBytes
	}

	b.asyncMu.Lock()
	if b.closed.Load() {
		b.asyncMu.Unlock()
		return ErrDispatcherClosed
	}
	if b.asyncRunning.Load() {
		b.asyncMu.Unlock()
		return nil
	}
	// If previous workers are still winding down after a timed-out shutdown, wait briefly or reject
	if b.asyncWorkersLeft.Load() > 0 {
		b.asyncMu.Unlock()
		return errors.New("event: previous async workers are still occupied")
	}

	q := newBoundedQueue(cfg.QueueCapacity, cfg.MaxQueuedBytes)
	doneCh := make(chan struct{})
	b.asyncQueue = q
	b.asyncWorkerDone = doneCh
	b.asyncMaxWorkers = cfg.Workers
	b.asyncDefaultPol = cfg.AdmissionPolicy
	b.asyncAtomicMulti = cfg.AtomicMultiSubscriberAdmission
	b.asyncDetachCtx = cfg.DetachPublishContext
	b.asyncWorkersLeft.Store(int32(cfg.Workers))
	b.asyncRunning.Store(true)
	b.asyncMu.Unlock()

	for i := 0; i < cfg.Workers; i++ {
		go b.runAsyncWorker(q, doneCh)
	}
	return nil
}

func (b *Bus) runAsyncWorker(q *boundedQueue, doneCh chan struct{}) {
	defer func() {
		if b.asyncWorkersLeft.Add(-1) == 0 {
			close(doneCh)
		}
	}()

	for {
		task, ok := q.pop(context.Background())
		if !ok {
			return
		}
		b.processAsyncTask(task)
	}
}

func (b *Bus) processAsyncTask(task asyncDeliveryTask) {
	l := task.sub
	if l != nil {
		defer func() {
			if l.pending.Add(-1) <= 0 && l.inFlight.Load() <= 0 && l.removed.Load() {
				l.fnMu.Lock()
				l.fn = nil
				l.fnMu.Unlock()
			}
		}()
	}
	queueWait := time.Since(task.enqueuedAt)
	b.recordQueueWaitLatency(queueWait)
	hasHooks := b.hasHook.Load()

	// Check if subscription was unsubscribed while task was queued
	if l == nil || (l.removed.Load() && !l.once) {
		if task.receipt != nil {
			task.receipt.recordSubscriberOutcome(SubscriberResult{
				SubscriptionID: subIDOrZero(l),
				SubscriberName: subNameOrEmpty(l),
				Pattern:        subPatternOrEmpty(l),
				Status:         StatusSkippedUnsubscribed,
			})
		}
		return
	}

	// Check if context was canceled while task was queued before execution
	if err := task.ctx.Err(); err != nil {
		b.deliveriesCanceled.Add(1)
		if hasHooks {
			b.emitDeliveryCompleteHook(task.ctx, DeliveryTelemetry{
				EventID:        task.ev.ID,
				EventName:      task.ev.Name,
				SubscriptionID: l.id,
				SubscriberName: l.name,
				Pattern:        l.pattern,
				Status:         StatusCanceled,
				QueueWait:      queueWait,
				Err:            err,
			})
		}
		if task.receipt != nil {
			task.receipt.recordSubscriberOutcome(SubscriberResult{
				SubscriptionID: l.id,
				SubscriberName: l.name,
				Pattern:        l.pattern,
				Status:         StatusCanceled,
				Err:            err,
				Error:          err.Error(),
			})
		}
		return
	}

	b.dispatchedTotal.Add(1)
	b.deliveriesStarted.Add(1)

	d := getDispatchCtx(task.ctx)
	var depth int
	var pubTimeout time.Duration
	if d != nil {
		depth = d.depth
		pubTimeout = d.timeout
	}
	workerCtx := newDispatchCtx(task.ctx, depth, l.id, true, pubTimeout)

	hErr, panicked, dur, skipped := b.executeListener(workerCtx, l, task.ev, queueWait, hasHooks)
	if skipped {
		if task.receipt != nil {
			task.receipt.recordSubscriberOutcome(SubscriberResult{
				SubscriptionID: l.id,
				SubscriberName: l.name,
				Pattern:        l.pattern,
				Status:         StatusSkippedUnsubscribed,
			})
		}
		return
	}

	b.recordDispatchLatency(dur)
	if hErr != nil {
		b.errorsTotal.Add(1)
		b.deliveriesFailed.Add(1)
		if panicked {
			b.panicsTotal.Add(1)
		}
		b.recordAsyncError(hErr)
		status := StatusFailed
		if panicked {
			status = StatusPanicked
		}
		if task.receipt != nil {
			task.receipt.recordSubscriberOutcome(SubscriberResult{
				SubscriptionID: l.id,
				SubscriberName: l.name,
				Pattern:        l.pattern,
				Status:         status,
				Duration:       dur,
				Panicked:       panicked,
				Err:            hErr,
				Error:          hErr.Error(),
			})
		} else {
			b.recordFlight(task.ev, dur, 1, hErr)
		}
	} else {
		b.deliveriesCompleted.Add(1)
		if task.receipt != nil {
			task.receipt.recordSubscriberOutcome(SubscriberResult{
				SubscriptionID: l.id,
				SubscriberName: l.name,
				Pattern:        l.pattern,
				Status:         StatusCompleted,
				Duration:       dur,
			})
		} else if b.historyLimit.Load() > 0 {
			b.recordFlight(task.ev, dur, 1, nil)
		}
	}
}

func subIDOrZero(l *listener) uint64 {
	if l == nil {
		return 0
	}
	return l.id
}

func subNameOrEmpty(l *listener) string {
	if l == nil {
		return ""
	}
	return l.name
}

func subPatternOrEmpty(l *listener) string {
	if l == nil {
		return ""
	}
	return l.pattern
}

// PublishAsync enqueues ev for bounded asynchronous dispatch according to the Bus
// admission policy. Returns ErrAsyncNotStarted if StartAsyncWorkers/StartAsync has
// not been called, or ErrAsyncQueueFull / ErrAsyncByteBudgetExceeded on overload.
func (b *Bus) PublishAsync(ctx context.Context, ev Event) error {
	_, _, err := b.publishAsyncInternal(ctx, ev, false, PublishOptions{})
	return err
}

// PublishAsyncWithReport enqueues ev for bounded asynchronous dispatch and returns an
// *AsyncReceipt (to optionally Wait for handler completion) and an admission PublishReport.
func (b *Bus) PublishAsyncWithReport(ctx context.Context, ev Event, opts ...PublishOptions) (*AsyncReceipt, PublishReport, error) {
	var opt PublishOptions
	if len(opts) > 0 {
		opt = opts[0]
	}
	return b.publishAsyncInternal(ctx, ev, true, opt)
}

func (b *Bus) publishAsyncInternal(
	ctx context.Context,
	ev Event,
	withReceipt bool,
	opt PublishOptions,
) (*AsyncReceipt, PublishReport, error) {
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
		return nil, report, err
	}
	if b.closed.Load() {
		b.deliveriesRejected.Add(1)
		report.Outcome = OutcomeRejected
		report.Err = ErrDispatcherClosed
		return nil, report, ErrDispatcherClosed
	}
	if !b.asyncRunning.Load() {
		b.deliveriesRejected.Add(1)
		report.Outcome = OutcomeRejected
		report.Err = ErrAsyncNotStarted
		return nil, report, ErrAsyncNotStarted
	}
	if report.EventName == "" {
		b.deliveriesRejected.Add(1)
		report.Outcome = OutcomeRejected
		report.Err = ErrInvalidEventName
		return nil, report, ErrInvalidEventName
	}

	b.asyncMu.Lock()
	running := b.asyncRunning.Load()
	q := b.asyncQueue
	defaultPol := b.asyncDefaultPol
	defaultAtomic := b.asyncAtomicMulti
	defaultDetach := b.asyncDetachCtx
	b.asyncMu.Unlock()

	if !running || q == nil {
		b.deliveriesRejected.Add(1)
		report.Outcome = OutcomeRejected
		report.Err = ErrAsyncNotStarted
		return nil, report, ErrAsyncNotStarted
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

	policy := defaultPol
	if opt.AdmissionPolicy != nil {
		policy = *opt.AdmissionPolicy
	}
	atomicMulti := defaultAtomic
	if opt.AtomicAdmission != nil {
		atomicMulti = *opt.AtomicAdmission
	}
	detach := defaultDetach || opt.DetachContext

	taskCtx := ctx
	if detach {
		taskCtx = context.WithoutCancel(ctx)
	}
	if opt.HandlerTimeout > 0 {
		taskCtx = context.WithValue(taskCtx, pubTimeoutOverrideKey{}, opt.HandlerTimeout)
	}

	snap := b.snap.Load()
	var matched []*listener
	var stackBuf [16]*listener
	if !snap.hasWildcard {
		matched = snap.byExact[ev.Name]
	} else {
		matched = stackBuf[:0]
		for _, l := range snap.all {
			if l.compiled.matches(ev.Name) {
				matched = append(matched, l)
			}
		}
	}

	// Filter out already removed listeners
	eligible := make([]*listener, 0, len(matched))
	for _, l := range matched {
		if !l.removed.Load() {
			eligible = append(eligible, l)
		}
	}

	report.MatchedSubscribers = len(eligible)
	if len(eligible) == 0 {
		b.publishedTotal.Add(1)
		b.unmatchedTotal.Add(1)
		report.Outcome = OutcomeUnmatched
		var receipt *AsyncReceipt
		if withReceipt {
			receipt = newAsyncReceipt(b, ev, report, 0)
		}
		if b.hasHook.Load() {
			b.emitPublishHook(ctx, PublishTelemetry{
				EventID:   ev.ID,
				EventName: ev.Name,
				Async:     true,
				Outcome:   OutcomeUnmatched,
			})
		}
		return receipt, report, nil
	}

	itemBytes := EstimateEventBytes(ev)
	coalesceKey := ev.CoalesceKey
	if coalesceKey == "" {
		coalesceKey = ev.Name
	}
	now := time.Now()
	hasHooks := b.hasHook.Load()

	// Pre-clone payloads, redact sensitive fields, and evaluate per-subscriber authorizers
	// OUTSIDE q.mu.Lock() so user PayloadCloner or SubscriptionAuthorizer callbacks that
	// re-entrantly invoke bus.Stats() or bus.PublishAsync(...) can never self-deadlock.
	isolate := b.cfg.IsolateSubscriberPayloads || opt.IsolateSubscriberPayloads
	receiptEv := ev
	if withReceipt && isolate {
		receiptEv = CloneEventSafe(ev)
	}

	type preparedAsyncSub struct {
		sub        *listener
		taskEv     Event
		hasAuth    bool
		authorized bool
	}
	var prepStack [16]preparedAsyncSub
	var prepared []preparedAsyncSub
	if len(eligible) <= len(prepStack) {
		prepared = prepStack[:len(eligible)]
	} else {
		prepared = make([]preparedAsyncSub, len(eligible))
	}
	var admStack [16]*listener
	admissible := admStack[:0]
	if len(eligible) > len(admStack) {
		admissible = make([]*listener, 0, len(eligible))
	}

	for i, l := range eligible {
		p := preparedAsyncSub{
			sub:        l,
			taskEv:     ev,
			authorized: true,
		}
		if !l.removed.Load() {
			if l.authorizer != nil {
				p.hasAuth = true
				p.taskEv = RedactEvent(CloneEventSafe(ev))
				p.authorized = evalAuthorizers(taskCtx, l.id, p.taskEv, l.authorizer, nil)
			} else if isolate {
				p.taskEv = CloneEventSafe(ev)
			}
			if p.authorized {
				admissible = append(admissible, l)
			}
		}
		prepared[i] = p
	}

	q.mu.Lock()
	if q.closing || !b.asyncRunning.Load() {
		q.mu.Unlock()
		b.deliveriesRejected.Add(uint64(len(eligible)))
		report.Outcome = OutcomeRejected
		report.RejectedDeliveries = len(eligible)
		report.Err = ErrAsyncNotStarted
		return nil, report, ErrAsyncNotStarted
	}

	// If AdmissionWait is selected, wait for capacity (unless called reentrantly from a worker when saturated)
	if policy == AdmissionWait && len(admissible) > 0 {
		if isAsyncWorkerContext(ctx) && !q.canAdmitAnyLocked(admissible, itemBytes, atomicMulti) {
			q.mu.Unlock()
			b.asyncDroppedTotal.Add(1)
			b.deliveriesRejected.Add(uint64(len(eligible)))
			report.Outcome = OutcomeRejected
			report.RejectedDeliveries = len(eligible)
			report.Err = ErrReentrantLifecycle
			return nil, report, fmt.Errorf("%w: %w", ErrAsyncQueueFull, ErrReentrantLifecycle)
		}
		for !q.closing && !q.canAdmitAnyLocked(admissible, itemBytes, atomicMulti) {
			waitCh := q.stateChanged
			q.mu.Unlock()
			select {
			case <-ctx.Done():
				err := ctx.Err()
				b.deliveriesCanceled.Add(uint64(len(eligible)))
				report.Outcome = OutcomeCanceled
				report.CanceledDeliveries = len(eligible)
				report.Err = err
				return nil, report, err
			case <-waitCh:
			}
			q.mu.Lock()
		}
		if q.closing || !b.asyncRunning.Load() {
			q.mu.Unlock()
			b.deliveriesRejected.Add(uint64(len(eligible)))
			report.Outcome = OutcomeRejected
			report.RejectedDeliveries = len(eligible)
			report.Err = ErrAsyncNotStarted
			return nil, report, ErrAsyncNotStarted
		}
	}

	// If AtomicMultiSubscriberAdmission is enabled (and policy is Reject or Wait), verify all admissible subscribers can fit
	if atomicMulti && (policy == AdmissionReject || policy == AdmissionWait) && len(admissible) > 0 {
		neededSlots := len(admissible)
		neededBytes := int64(neededSlots) * itemBytes
		byteBlocked := q.bytes+neededBytes > q.maxBytes
		slotBlocked := q.count+neededSlots > q.capacity
		subBlocked := false
		for _, l := range admissible {
			if l.removed.Load() {
				continue
			}
			if l.maxPending > 0 && int(l.pending.Load())+1 > l.maxPending {
				subBlocked = true
				break
			}
		}
		if byteBlocked || slotBlocked || subBlocked {
			q.mu.Unlock()
			b.asyncDroppedTotal.Add(1)
			b.deliveriesRejected.Add(uint64(len(eligible)))
			retErr := ErrAsyncQueueFull
			if byteBlocked {
				retErr = ErrAsyncByteBudgetExceeded
			}
			report.Outcome = OutcomeRejected
			report.RejectedDeliveries = len(eligible)
			report.Err = retErr
			report.SubscriberResults = make([]SubscriberResult, len(eligible))
			for i, p := range prepared {
				l := p.sub
				if p.hasAuth && !p.authorized {
					b.realtimeDeniedTotal.Add(1)
					report.SubscriberResults[i] = SubscriberResult{
						SubscriptionID: l.id,
						SubscriberName: l.name,
						Pattern:        l.pattern,
						Status:         StatusUnauthorized,
						Err:            ErrSubscriptionUnauthorized,
						Error:          ErrSubscriptionUnauthorized.Error(),
					}
					continue
				}
				report.SubscriberResults[i] = SubscriberResult{
					SubscriptionID: l.id,
					SubscriberName: l.name,
					Pattern:        l.pattern,
					Status:         StatusRejected,
					Err:            retErr,
					Error:          retErr.Error(),
				}
			}
			if hasHooks {
				b.emitPublishHook(ctx, PublishTelemetry{
					EventID:            ev.ID,
					EventName:          ev.Name,
					Async:              true,
					Outcome:            OutcomeRejected,
					MatchedSubscribers: len(eligible),
					RejectedDeliveries: len(eligible),
					Err:                retErr,
				})
			}
			return nil, report, retErr
		}
	}

	report.SubscriberResults = make([]SubscriberResult, 0, len(eligible))
	var receipt *AsyncReceipt
	if withReceipt {
		receipt = &AsyncReceipt{
			done:  make(chan struct{}),
			bus:   b,
			ev:    receiptEv,
			start: now,
		}
	}

	var evictedTasks []asyncDeliveryTask
	var claimedOnceIDs []uint64
	var firstRejectErr error

	for _, p := range prepared {
		l := p.sub
		if l.removed.Load() {
			report.SkippedUnsubscribed++
			report.SubscriberResults = append(report.SubscriberResults, SubscriberResult{
				SubscriptionID: l.id,
				SubscriberName: l.name,
				Pattern:        l.pattern,
				Status:         StatusSkippedUnsubscribed,
			})
			continue
		}

		taskEv := p.taskEv
		if p.hasAuth {
			if !p.authorized {
				b.realtimeDeniedTotal.Add(1)
				b.deliveriesRejected.Add(1)
				report.RejectedDeliveries++
				report.SubscriberResults = append(report.SubscriberResults, SubscriberResult{
					SubscriptionID: l.id,
					SubscriberName: l.name,
					Pattern:        l.pattern,
					Status:         StatusUnauthorized,
					Err:            ErrSubscriptionUnauthorized,
					Error:          ErrSubscriptionUnauthorized.Error(),
				})
				continue
			}
			b.realtimeAuthorizedTotal.Add(1)
		}

		// Try coalescing first when AdmissionCoalesce is selected
		if policy == AdmissionCoalesce {
			if q.coalesceInPlaceLocked(l, coalesceKey, taskCtx, taskEv, itemBytes) {
				b.deliveriesCoalesced.Add(1)
				report.CoalescedDeliveries++
				report.SubscriberResults = append(report.SubscriberResults, SubscriberResult{
					SubscriptionID: l.id,
					SubscriberName: l.name,
					Pattern:        l.pattern,
					Status:         StatusCoalesced,
				})
				continue
			}
		}

		// Check capacity for this subscriber delivery
		subOver := l.maxPending > 0 && int(l.pending.Load()) >= l.maxPending
		byteOver := q.bytes+itemBytes > q.maxBytes
		slotOver := q.count >= q.capacity

		if subOver || byteOver || slotOver {
			if policy == AdmissionDropOldest && !subOver && q.count > 0 {
				for (q.count >= q.capacity || q.bytes+itemBytes > q.maxBytes) && q.count > 0 {
					evicted := q.buf[q.head]
					q.buf[q.head] = asyncDeliveryTask{}
					q.head = (q.head + 1) % q.capacity
					q.count--
					q.bytes -= evicted.bytes
					if q.bytes < 0 {
						q.bytes = 0
					}
					if evicted.sub != nil {
						evicted.sub.pending.Add(-1)
					}
					evictedTasks = append(evictedTasks, evicted)
					b.deliveriesDropped.Add(1)
					b.deliveriesEvicted.Add(1)
					b.asyncDroppedTotal.Add(1)
				}
				byteOver = q.bytes+itemBytes > q.maxBytes
				slotOver = q.count >= q.capacity
			}
		}

		if subOver || byteOver || slotOver {
			if policy == AdmissionDropNewest {
				b.deliveriesDropped.Add(1)
				b.asyncDroppedTotal.Add(1)
				report.DroppedDeliveries++
				if firstRejectErr == nil {
					firstRejectErr = ErrAsyncDropped
				}
				report.SubscriberResults = append(report.SubscriberResults, SubscriberResult{
					SubscriptionID: l.id,
					SubscriberName: l.name,
					Pattern:        l.pattern,
					Status:         StatusDropped,
					Err:            ErrAsyncDropped,
					Error:          ErrAsyncDropped.Error(),
				})
				continue
			}

			b.deliveriesRejected.Add(1)
			b.asyncDroppedTotal.Add(1)
			report.RejectedDeliveries++
			rejErr := ErrAsyncQueueFull
			if byteOver {
				rejErr = ErrAsyncByteBudgetExceeded
			}
			if firstRejectErr == nil {
				firstRejectErr = rejErr
			}
			report.SubscriberResults = append(report.SubscriberResults, SubscriberResult{
				SubscriptionID: l.id,
				SubscriberName: l.name,
				Pattern:        l.pattern,
				Status:         StatusRejected,
				Err:            rejErr,
				Error:          rejErr.Error(),
			})
			continue
		}

		// Atomically claim one-shot listener only when capacity is confirmed
		if l.once {
			if !l.claimed.CompareAndSwap(false, true) {
				report.SkippedUnsubscribed++
				report.SubscriberResults = append(report.SubscriberResults, SubscriberResult{
					SubscriptionID: l.id,
					SubscriberName: l.name,
					Pattern:        l.pattern,
					Status:         StatusSkippedUnsubscribed,
				})
				continue
			}
			claimedOnceIDs = append(claimedOnceIDs, l.id)
		}

		l.pending.Add(1)
		q.buf[q.tail] = asyncDeliveryTask{
			ctx:         taskCtx,
			ev:          taskEv,
			sub:         l,
			coalesceKey: coalesceKey,
			bytes:       itemBytes,
			enqueuedAt:  now,
			receipt:     receipt,
		}
		q.tail = (q.tail + 1) % q.capacity
		q.count++
		q.bytes += itemBytes

		b.deliveriesAccepted.Add(1)
		report.AcceptedDeliveries++
		report.SubscriberResults = append(report.SubscriberResults, SubscriberResult{
			SubscriptionID: l.id,
			SubscriberName: l.name,
			Pattern:        l.pattern,
			Status:         StatusAccepted,
		})
	}

	if report.AcceptedDeliveries > 0 {
		b.publishedTotal.Add(1)
		b.asyncQueuedTotal.Add(1)
		q.broadcastLocked()
	} else if report.CoalescedDeliveries > 0 {
		b.publishedTotal.Add(1)
		b.asyncQueuedTotal.Add(1)
	}

	if receipt != nil {
		receipt.report = report
		receipt.remaining.Store(int32(report.AcceptedDeliveries))
		if report.AcceptedDeliveries == 0 {
			close(receipt.done)
		}
	}
	q.mu.Unlock()

	for _, onceID := range claimedOnceIDs {
		b.unsubscribe(onceID)
	}

	// Finalize evicted tasks outside q.mu
	for _, evTask := range evictedTasks {
		if hasHooks && evTask.sub != nil {
			b.emitDeliveryCompleteHook(evTask.ctx, DeliveryTelemetry{
				EventID:        evTask.ev.ID,
				EventName:      evTask.ev.Name,
				SubscriptionID: evTask.sub.id,
				SubscriberName: evTask.sub.name,
				Pattern:        evTask.sub.pattern,
				Status:         StatusEvicted,
			})
		}
		if evTask.receipt != nil && evTask.sub != nil {
			evTask.receipt.recordSubscriberOutcome(SubscriberResult{
				SubscriptionID: evTask.sub.id,
				SubscriberName: evTask.sub.name,
				Pattern:        evTask.sub.pattern,
				Status:         StatusEvicted,
			})
		}
	}

	// Determine overall admission outcome
	var retErr error
	switch {
	case report.AcceptedDeliveries > 0 && (report.RejectedDeliveries > 0 || report.DroppedDeliveries > 0):
		report.Outcome = OutcomePartial
		retErr = firstRejectErr
	case report.AcceptedDeliveries > 0:
		report.Outcome = OutcomeAccepted
	case report.CoalescedDeliveries > 0:
		report.Outcome = OutcomeCoalesced
	case report.DroppedDeliveries > 0:
		report.Outcome = OutcomeDropped
		retErr = firstRejectErr
	case report.RejectedDeliveries > 0:
		report.Outcome = OutcomeRejected
		retErr = firstRejectErr
	default:
		report.Outcome = OutcomeUnmatched
	}
	report.Err = retErr

	if hasHooks {
		b.emitPublishHook(ctx, PublishTelemetry{
			EventID:             ev.ID,
			EventName:           ev.Name,
			Async:               true,
			Outcome:             report.Outcome,
			MatchedSubscribers:  report.MatchedSubscribers,
			AcceptedDeliveries:  report.AcceptedDeliveries,
			RejectedDeliveries:  report.RejectedDeliveries,
			DroppedDeliveries:   report.DroppedDeliveries,
			CoalescedDeliveries: report.CoalescedDeliveries,
			Err:                 retErr,
		})
	}

	return receipt, report, retErr
}

func (q *boundedQueue) canAdmitAnyLocked(eligible []*listener, itemBytes int64, atomicMulti bool) bool {
	if atomicMulti {
		needed := len(eligible)
		if q.count+needed > q.capacity || q.bytes+int64(needed)*itemBytes > q.maxBytes {
			return false
		}
		for _, l := range eligible {
			if l.maxPending > 0 && int(l.pending.Load()) >= l.maxPending {
				return false
			}
		}
		return true
	}
	if q.count >= q.capacity || q.bytes+itemBytes > q.maxBytes {
		return false
	}
	for _, l := range eligible {
		if l.maxPending <= 0 || int(l.pending.Load()) < l.maxPending {
			return true
		}
	}
	return false
}

func (q *boundedQueue) coalesceInPlaceLocked(l *listener, key string, ctx context.Context, ev Event, newBytes int64) bool {
	for i := q.count - 1; i >= 0; i-- {
		idx := (q.head + i) % q.capacity
		t := &q.buf[idx]
		if t.sub == l && t.coalesceKey == key {
			delta := newBytes - t.bytes
			if q.bytes+delta > q.maxBytes {
				return false
			}
			t.ctx = ctx
			t.ev = ev
			t.bytes = newBytes
			q.bytes += delta
			return true
		}
	}
	return false
}

// ShutdownAsyncWorkers closes async admission, drains queued async events (unless ctx expires),
// and waits for workers to exit until ctx expires. It spawns zero helper goroutines.
func (b *Bus) ShutdownAsyncWorkers(ctx context.Context) error {
	_, err := b.Shutdown(ctx, ShutdownOptions{CancelPending: false})
	return err
}

// Shutdown closes async admission, optionally cancels pending queued deliveries, and waits
// for active workers to finish until ctx expires, returning a diagnostic ShutdownReport.
// Calling Shutdown from inside an active async worker callback returns ErrReentrantLifecycle
// immediately after closing admission to prevent worker self-deadlock.
func (b *Bus) Shutdown(ctx context.Context, opts ...ShutdownOptions) (ShutdownReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	var opt ShutdownOptions
	if len(opts) > 0 {
		opt = opts[0]
	}

	b.asyncMu.Lock()
	q := b.asyncQueue
	doneCh := b.asyncWorkerDone
	b.asyncRunning.Store(false)
	b.asyncMu.Unlock()

	if q == nil || doneCh == nil {
		return b.buildShutdownReport(false, 0), nil
	}

	var abandonedCount int
	q.mu.Lock()
	q.closing = true
	var evacuated []asyncDeliveryTask
	if opt.CancelPending {
		evacuated = q.evacuateLocked()
	} else {
		q.broadcastLocked()
	}
	q.mu.Unlock()

	if len(evacuated) > 0 {
		abandonedCount += len(evacuated)
		b.deliveriesAbandoned.Add(uint64(len(evacuated)))
		b.finalizeAbandonedTasks(evacuated)
	}

	// Self-deadlock prevention when Shutdown is called from inside an async worker
	if isAsyncWorkerContext(ctx) {
		rep := b.buildShutdownReport(true, abandonedCount)
		return rep, ErrReentrantLifecycle
	}

	select {
	case <-doneCh:
		return b.buildShutdownReport(false, abandonedCount), nil
	case <-ctx.Done():
		// Evacuate any remaining unstarted queued tasks so stuck workers exit as soon as current handler finishes
		q.mu.Lock()
		extraEvac := q.evacuateLocked()
		q.mu.Unlock()
		if len(extraEvac) > 0 {
			abandonedCount += len(extraEvac)
			b.deliveriesAbandoned.Add(uint64(len(extraEvac)))
			b.finalizeAbandonedTasks(extraEvac)
		}
		rep := b.buildShutdownReport(true, abandonedCount)
		return rep, &ShutdownError{
			Cause:  ctx.Err(),
			Report: rep,
		}
	}
}

// Close permanently closes the Bus, rejecting all future Publish, PublishAsync, and
// Subscribe calls, and shuts down any running asynchronous workers.
func (b *Bus) Close(ctx context.Context, opts ...ShutdownOptions) error {
	b.closed.Store(true)
	_, err := b.Shutdown(ctx, opts...)
	return err
}

func (b *Bus) finalizeAbandonedTasks(tasks []asyncDeliveryTask) {
	hasHooks := b.hasHook.Load()
	for _, t := range tasks {
		if hasHooks && t.sub != nil {
			b.emitDeliveryCompleteHook(t.ctx, DeliveryTelemetry{
				EventID:        t.ev.ID,
				EventName:      t.ev.Name,
				SubscriptionID: t.sub.id,
				SubscriberName: t.sub.name,
				Pattern:        t.sub.pattern,
				Status:         StatusAbandoned,
			})
		}
		if t.receipt != nil && t.sub != nil {
			t.receipt.recordSubscriberOutcome(SubscriberResult{
				SubscriptionID: t.sub.id,
				SubscriberName: t.sub.name,
				Pattern:        t.sub.pattern,
				Status:         StatusAbandoned,
			})
		}
	}
}

func (b *Bus) buildShutdownReport(timedOut bool, abandoned int) ShutdownReport {
	workersRem := int(b.asyncWorkersLeft.Load())
	if workersRem < 0 {
		workersRem = 0
	}
	totalActive := int(b.activeHandlers.Load())
	syncRem := totalActive - workersRem
	if syncRem < 0 {
		syncRem = 0
	}
	var occupied []uint64
	snap := b.snap.Load()
	if snap != nil {
		for _, l := range snap.all {
			if l.inFlight.Load() > 0 {
				occupied = append(occupied, l.id)
			}
		}
	}
	return ShutdownReport{
		TimedOut:                  timedOut,
		ActiveWorkersRemaining:    workersRem,
		ActiveSyncRemaining:       syncRem,
		AbandonedQueuedDeliveries: abandoned,
		OccupiedSubscriptions:     occupied,
	}
}

func (b *Bus) recordAsyncError(err *HandlerError) {
	if err == nil {
		return
	}
	b.errMu.Lock()
	defer b.errMu.Unlock()
	if b.errLimit <= 0 {
		return
	}
	if len(b.asyncErrors) < b.errLimit {
		b.asyncErrors = append(b.asyncErrors, err)
		b.errCount = len(b.asyncErrors)
		return
	}
	b.asyncErrors[b.errHead] = err
	b.errHead = (b.errHead + 1) % b.errLimit
}

// AsyncErrors returns any errors recorded during asynchronous event processing in oldest-first order.
func (b *Bus) AsyncErrors() []error {
	b.errMu.Lock()
	defer b.errMu.Unlock()
	if b.errCount == 0 {
		return nil
	}
	out := make([]error, b.errCount)
	for i := 0; i < b.errCount; i++ {
		idx := (b.errHead + i) % len(b.asyncErrors)
		out[i] = b.asyncErrors[idx]
	}
	return out
}

// AsyncHandlerErrors returns the structured *HandlerError entries recorded during asynchronous processing.
func (b *Bus) AsyncHandlerErrors() []*HandlerError {
	b.errMu.Lock()
	defer b.errMu.Unlock()
	if b.errCount == 0 {
		return nil
	}
	out := make([]*HandlerError, b.errCount)
	for i := 0; i < b.errCount; i++ {
		idx := (b.errHead + i) % len(b.asyncErrors)
		out[i] = b.asyncErrors[idx]
	}
	return out
}

func (b *Bus) recordDispatchLatency(dur time.Duration) {
	ns := uint64(dur.Nanoseconds())
	b.totalDispatchDurationNs.Add(ns)
	for {
		cur := b.maxDispatchDurationNs.Load()
		if ns <= cur || b.maxDispatchDurationNs.CompareAndSwap(cur, ns) {
			break
		}
	}
}

func (b *Bus) recordQueueWaitLatency(dur time.Duration) {
	ns := uint64(dur.Nanoseconds())
	b.totalQueueWaitNs.Add(ns)
	for {
		cur := b.maxQueueWaitNs.Load()
		if ns <= cur || b.maxQueueWaitNs.CompareAndSwap(cur, ns) {
			break
		}
	}
}

func sanitizeHistoryEvent(ev Event, maxBytes int) Event {
	if maxBytes <= 0 {
		return ev
	}
	switch p := ev.Payload.(type) {
	case []byte:
		if len(p) > maxBytes {
			cp := make([]byte, maxBytes)
			copy(cp, p[:maxBytes])
			ev.Payload = cp
		}
	case string:
		if len(p) > maxBytes {
			ev.Payload = strings.Clone(p[:maxBytes])
		}
	}
	return ev
}

func (b *Bus) recordFlight(ev Event, dur time.Duration, listenersRun int, err error) {
	ev = prepareFlightRecorderEvent(ev, b.cfg.MaxHistoryPayloadBytes, !b.cfg.DisableHistoryRedaction)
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

	hLim := int(b.historyLimit.Load())
	if hLim > 0 && len(b.historyBuf) == hLim {
		if b.historyCount < hLim {
			idx := (b.historyHead + b.historyCount) % hLim
			b.historyBuf[idx] = rec
			b.historyCount++
		} else {
			b.historyBuf[b.historyHead] = rec
			b.historyHead = (b.historyHead + 1) % hLim
		}
	}

	if err != nil && b.deadLetterLim > 0 && len(b.deadLetterBuf) == b.deadLetterLim {
		if b.deadLetterCnt < b.deadLetterLim {
			idx := (b.deadLetterHead + b.deadLetterCnt) % b.deadLetterLim
			b.deadLetterBuf[idx] = rec
			b.deadLetterCnt++
		} else {
			b.deadLetterBuf[b.deadLetterHead] = rec
			b.deadLetterHead = (b.deadLetterHead + 1) % b.deadLetterLim
		}
	}
}

func (b *Bus) recentLocked(limit int) []RecordedEvent {
	n := b.historyCount
	if n == 0 {
		return nil
	}
	if limit <= 0 || limit > n {
		limit = n
	}
	hLim := len(b.historyBuf)
	out := make([]RecordedEvent, limit)
	for i := 0; i < limit; i++ {
		idx := (b.historyHead + n - 1 - i) % hLim
		out[i] = b.historyBuf[idx]
	}
	return out
}

// Recent returns up to limit most recently published events in newest-first order.
// If limit <= 0 or exceeds the buffer size, all retained events are returned.
func (b *Bus) Recent(limit int) []RecordedEvent {
	b.historyMu.RLock()
	defer b.historyMu.RUnlock()
	return b.recentLocked(limit)
}

// RecentByPattern returns up to limit most recent events matching pattern in newest-first order.
func (b *Bus) RecentByPattern(pattern string, limit int) []RecordedEvent {
	cp := compilePattern(pattern)
	if cp.kind == patternInvalid {
		return nil
	}
	b.historyMu.RLock()
	defer b.historyMu.RUnlock()
	n := b.historyCount
	hLim := len(b.historyBuf)
	var out []RecordedEvent
	for i := 0; i < n; i++ {
		idx := (b.historyHead + n - 1 - i) % hLim
		rec := b.historyBuf[idx]
		if cp.matches(rec.Event.Name) {
			out = append(out, rec)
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
	n := b.deadLetterCnt
	if n == 0 {
		return nil
	}
	dLim := len(b.deadLetterBuf)
	out := make([]RecordedEvent, n)
	for i := 0; i < n; i++ {
		idx := (b.deadLetterHead + n - 1 - i) % dLim
		out[i] = b.deadLetterBuf[idx]
	}
	return out
}

// ClearHistory clears the flight-recorder history, dead-letter buffer, and retained async errors,
// zeroing their backing arrays so any referenced payloads are eligible for garbage collection.
func (b *Bus) ClearHistory() {
	b.historyMu.Lock()
	for i := range b.historyBuf {
		b.historyBuf[i] = RecordedEvent{}
	}
	b.historyHead = 0
	b.historyCount = 0
	for i := range b.deadLetterBuf {
		b.deadLetterBuf[i] = RecordedEvent{}
	}
	b.deadLetterHead = 0
	b.deadLetterCnt = 0
	b.historyMu.Unlock()

	b.errMu.Lock()
	for i := range b.asyncErrors {
		b.asyncErrors[i] = nil
	}
	b.asyncErrors = nil
	b.errHead = 0
	b.errCount = 0
	b.errMu.Unlock()
}

// Stats returns a point-in-time snapshot of Bus metrics, queue occupancy, and listener counts.
func (b *Bus) Stats() BusStats {
	snap := b.snap.Load()
	var activeListeners int
	if snap != nil {
		activeListeners = len(snap.all)
	}

	b.historyMu.RLock()
	histCount := b.historyCount
	dlCount := b.deadLetterCnt
	b.historyMu.RUnlock()

	b.asyncMu.Lock()
	q := b.asyncQueue
	b.asyncMu.Unlock()

	var qDepth, qCap int
	var qBytes, qMaxBytes int64
	if q != nil {
		qDepth, qCap, qBytes, qMaxBytes = q.stats()
	}

	return BusStats{
		PublishedTotal:            b.publishedTotal.Load(),
		DispatchedTotal:           b.dispatchedTotal.Load(),
		ErrorsTotal:               b.errorsTotal.Load(),
		PanicsTotal:               b.panicsTotal.Load(),
		UnmatchedTotal:            b.unmatchedTotal.Load(),
		AsyncQueuedTotal:          b.asyncQueuedTotal.Load(),
		AsyncDroppedTotal:         b.asyncDroppedTotal.Load(),
		DeliveriesAcceptedTotal:   b.deliveriesAccepted.Load(),
		DeliveriesStartedTotal:    b.deliveriesStarted.Load(),
		DeliveriesCompletedTotal:  b.deliveriesCompleted.Load(),
		DeliveriesFailedTotal:     b.deliveriesFailed.Load(),
		DeliveriesRejectedTotal:   b.deliveriesRejected.Load(),
		DeliveriesDroppedTotal:    b.deliveriesDropped.Load(),
		DeliveriesEvictedTotal:    b.deliveriesEvicted.Load(),
		DeliveriesCoalescedTotal:  b.deliveriesCoalesced.Load(),
		DeliveriesCanceledTotal:   b.deliveriesCanceled.Load(),
		DeliveriesAbandonedTotal:  b.deliveriesAbandoned.Load(),
		ActiveListeners:           activeListeners,
		ActiveHandlers:            int(b.activeHandlers.Load()),
		ActiveAsyncWorkers:        int(b.asyncWorkersLeft.Load()),
		QueueDepth:                qDepth,
		QueueCapacity:             qCap,
		QueuedBytes:               qBytes,
		MaxQueuedBytes:            qMaxBytes,
		HistoryCount:              histCount,
		DeadLetterCount:           dlCount,
		TotalDispatchDurationNs:   b.totalDispatchDurationNs.Load(),
		MaxDispatchDurationNs:     b.maxDispatchDurationNs.Load(),
		TotalQueueWaitDurationNs:  b.totalQueueWaitNs.Load(),
		MaxQueueWaitDurationNs:    b.maxQueueWaitNs.Load(),
		AuditPublishedTotal:       b.auditPublishedTotal.Load(),
		AuditFailedTotal:          b.auditFailedTotal.Load(),
		OperationalPublishedTotal: b.operationalPublishedTotal.Load(),
		OperationalDroppedTotal:   b.operationalDroppedTotal.Load(),
		RealtimeAuthorizedTotal:   b.realtimeAuthorizedTotal.Load(),
		RealtimeDeniedTotal:       b.realtimeDeniedTotal.Load(),
	}
}
