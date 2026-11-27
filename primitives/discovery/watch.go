package discovery

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"
)

// WatchEventType identifies the kind of catalog change delivered to a Watcher.
type WatchEventType string

const (
	// EventSnapshot is the initial consistent catalog snapshot emitted when SinceRevision == 0.
	EventSnapshot WatchEventType = "snapshot"
	// EventRegistered is emitted when an instance is newly registered or replaced by a newer generation.
	EventRegistered WatchEventType = "registered"
	// EventUpdated is emitted when an instance's readiness, liveness, metadata, weight, or endpoints change.
	EventUpdated WatchEventType = "updated"
	// EventDraining is emitted when an instance transitions into LifecycleDraining.
	EventDraining WatchEventType = "draining"
	// EventWithdrawn is emitted when an instance transitions into LifecycleWithdrawn.
	EventWithdrawn WatchEventType = "withdrawn"
	// EventExpired is emitted when an instance's lease expires.
	EventExpired WatchEventType = "expired"
	// EventDeregistered is emitted when an instance is explicitly deregistered.
	EventDeregistered WatchEventType = "deregistered"
	// EventRemovedFromFilter is emitted to a filtered watcher (e.g. EligibilityOnly or Metadata/Zone filter)
	// when an instance that previously matched the watcher's filter transitions to a state that no longer
	// matches (such as becoming draining, unready, expired, or changing metadata), ensuring consumers
	// always learn when an endpoint leaves their eligible result set.
	EventRemovedFromFilter WatchEventType = "removed_from_filter"
	// EventResyncRequired is emitted when continuity cannot be maintained (e.g., cursor older than
	// retained history, registry restarted with a new RegistryID/Epoch, or slow consumer buffer lag).
	// After emitting EventResyncRequired, the Watcher closes its channel and Watcher.Err() returns
	// ErrCursorExpired, ErrRegistryRestarted, or ErrWatchLagged.
	EventResyncRequired WatchEventType = "resync_required"
)

// WatchEvent represents an atomic catalog snapshot or transition at a specific monotonic Revision.
type WatchEvent struct {
	Type       WatchEventType `json:"type"`
	Reason     string         `json:"reason,omitempty"`
	Revision   uint64         `json:"revision"`
	RegistryID string         `json:"registry_id"`
	Epoch      uint64         `json:"epoch"`
	Namespace  string         `json:"namespace,omitempty"`
	Service    string         `json:"service,omitempty"`
	InstanceID string         `json:"instance_id,omitempty"`
	Instance   *Instance      `json:"instance,omitempty"`
	Previous   *Instance      `json:"previous,omitempty"`
	Instances  []Instance     `json:"instances,omitempty"` // populated for EventSnapshot
	ObservedAt time.Time      `json:"observed_at"`
}

// Clone returns a caller-safe deep copy of WatchEvent.
func (ev WatchEvent) Clone() WatchEvent {
	cp := ev
	if ev.Instance != nil {
		inst := ev.Instance.Clone()
		cp.Instance = &inst
	}
	if ev.Previous != nil {
		prev := ev.Previous.Clone()
		cp.Previous = &prev
	}
	if len(ev.Instances) > 0 {
		cp.Instances = make([]Instance, len(ev.Instances))
		for i := range ev.Instances {
			cp.Instances[i] = ev.Instances[i].Clone()
		}
	}
	return cp
}

// WatchQuery configures a Watch subscription.
type WatchQuery struct {
	Namespace       string            `json:"namespace,omitempty"` // empty watches DefaultNamespace; "*" watches all namespaces
	Service         string            `json:"service,omitempty"`   // empty watches all services in Namespace
	Zone            string            `json:"zone,omitempty"`
	Version         string            `json:"version,omitempty"`
	Metadata        map[string]string `json:"metadata,omitempty"`
	EligibilityOnly bool              `json:"eligibility_only,omitempty"`
	SinceRevision   uint64            `json:"since_revision,omitempty"`
	RegistryID      string            `json:"registry_id,omitempty"`
	Epoch           uint64            `json:"epoch,omitempty"`
}

// Watcher delivers ordered catalog events and releases subscription resources on Close.
type Watcher interface {
	// ID returns the unique subscription identifier.
	ID() string
	// Events returns the channel of ordered WatchEvents. Closed when the watch ends or requires resync.
	Events() <-chan WatchEvent
	// Err returns the terminal reason if the watch ended due to cursor expiry, registry restart,
	// slow-consumer lag, context cancellation, or registry closure.
	Err() error
	// Close cancels the subscription and releases all associated registry resources immediately.
	Close() error
}

type historyTransition struct {
	eventType  WatchEventType
	reason     string
	revision   uint64
	namespace  string
	service    string
	instanceID string
	current    *Instance
	previous   *Instance
	observedAt time.Time
}

type registryWatcher struct {
	id          string
	reg         *Registry
	query       WatchQuery
	ch          chan WatchEvent
	matchedKeys map[string]Instance // tracks instances currently in the consumer's filtered view

	mu          sync.Mutex
	closed      bool
	terminalErr error
	stopAfterFn func() bool
}

func (w *registryWatcher) ID() string {
	return w.id
}

func (w *registryWatcher) Events() <-chan WatchEvent {
	return w.ch
}

func (w *registryWatcher) Err() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.terminalErr
}

func (w *registryWatcher) Close() error {
	return w.closeWithErr(nil)
}

func (w *registryWatcher) closeWithErr(err error) error {
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return nil
	}
	w.closed = true
	if w.terminalErr == nil && err != nil {
		w.terminalErr = err
	}
	stopFn := w.stopAfterFn
	w.stopAfterFn = nil
	w.mu.Unlock()

	if stopFn != nil {
		stopFn()
	}
	if w.reg != nil {
		w.reg.removeWatcher(w.id)
	}
	close(w.ch)
	return nil
}

// matchesInstance reports whether inst satisfies w.query's scope and attribute filters.
func (w *registryWatcher) matchesInstance(inst Instance) bool {
	if w.query.Namespace != "*" {
		ns := w.query.Namespace
		if ns == "" {
			ns = DefaultNamespace
		}
		if inst.Namespace != ns {
			return false
		}
	}
	if w.query.Service != "" && inst.Service != w.query.Service {
		return false
	}
	if w.query.EligibilityOnly && !inst.Eligible {
		return false
	}
	if w.query.Zone != "" && !strings.EqualFold(inst.Zone, w.query.Zone) {
		return false
	}
	if w.query.Version != "" && inst.Version != w.query.Version {
		return false
	}
	for k, v := range w.query.Metadata {
		if inst.Metadata == nil || inst.Metadata[k] != v {
			return false
		}
	}
	return true
}

// matchesScope reports whether (namespace, service) is in scope for this watcher.
func (w *registryWatcher) matchesScope(namespace, service string) bool {
	if w.query.Namespace != "*" {
		ns := w.query.Namespace
		if ns == "" {
			ns = DefaultNamespace
		}
		if namespace != ns {
			return false
		}
	}
	if w.query.Service != "" && service != w.query.Service {
		return false
	}
	return true
}

// buildEventForTransition determines whether a historyTransition affects this watcher
// (including when an instance leaves a filtered watcher's result set!).
func (w *registryWatcher) buildEventForTransition(ht historyTransition, registryID string, epoch uint64) (WatchEvent, bool) {
	if !w.matchesScope(ht.namespace, ht.service) {
		return WatchEvent{}, false
	}
	key := ht.namespace + "/" + ht.service + "/" + ht.instanceID
	_, wasInSet := w.matchedKeys[key]

	nowMatches := false
	if ht.current != nil && ht.eventType != EventDeregistered && ht.eventType != EventExpired {
		nowMatches = w.matchesInstance(*ht.current)
	}

	if !wasInSet && !nowMatches {
		return WatchEvent{}, false
	}

	var evType WatchEventType
	reason := ht.reason
	if nowMatches {
		w.matchedKeys[key] = ht.current.Clone()
		evType = ht.eventType
	} else {
		// It was previously in the watcher's result set, and now no longer matches!
		delete(w.matchedKeys, key)
		switch ht.eventType {
		case EventDeregistered, EventExpired:
			evType = ht.eventType
		default:
			evType = EventRemovedFromFilter
			if reason == "" {
				if ht.current != nil {
					if ht.current.Lifecycle == LifecycleDraining {
						reason = "draining"
					} else if ht.current.Lifecycle == LifecycleWithdrawn {
						reason = "withdrawn"
					} else if ht.current.Readiness != ReadinessReady {
						reason = "unready"
					} else if ht.current.Liveness != LivenessHealthy {
						reason = "unhealthy"
					} else if ht.current.Expired {
						reason = "lease_expired"
					} else {
						reason = "filter_mismatch"
					}
				} else {
					reason = "removed"
				}
			}
		}
	}

	var curCopy *Instance
	if ht.current != nil {
		c := ht.current.Clone()
		curCopy = &c
	}
	var prevCopy *Instance
	if ht.previous != nil {
		p := ht.previous.Clone()
		prevCopy = &p
	}

	return WatchEvent{
		Type:       evType,
		Reason:     reason,
		Revision:   ht.revision,
		RegistryID: registryID,
		Epoch:      epoch,
		Namespace:  ht.namespace,
		Service:    ht.service,
		InstanceID: ht.instanceID,
		Instance:   curCopy,
		Previous:   prevCopy,
		ObservedAt: ht.observedAt,
	}, true
}

// trySend non-blockingly delivers ev to w.ch. If the consumer buffer is full,
// itreturns false so the registry can evict the lagged watcher with EventResyncRequired.
func (w *registryWatcher) trySend(ev WatchEvent) bool {
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return true
	}
	// Reserve 1 slot in w.ch for a terminal EventResyncRequired event if buffer is saturated.
	if len(w.ch) >= cap(w.ch)-1 && ev.Type != EventResyncRequired {
		w.mu.Unlock()
		return false
	}
	select {
	case w.ch <- ev:
		w.mu.Unlock()
		return true
	default:
		w.mu.Unlock()
		return false
	}
}

// triggerLagResync sends a terminal EventResyncRequired event and closes the watcher with ErrWatchLagged.
func (w *registryWatcher) triggerLagResync(registryID string, epoch, revision uint64, now time.Time) {
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return
	}
	w.closed = true
	w.terminalErr = &Error{
		Code:       CodeWatchLagged,
		Message:    fmt.Sprintf("watcher %s buffer full at revision %d; resynchronization required", w.id, revision),
		RegistryID: registryID,
		Epoch:      epoch,
		Revision:   revision,
		Cause:      ErrWatchLagged,
	}
	stopFn := w.stopAfterFn
	w.stopAfterFn = nil
	select {
	case w.ch <- WatchEvent{
		Type:       EventResyncRequired,
		Reason:     "slow_consumer_lag",
		Revision:   revision,
		RegistryID: registryID,
		Epoch:      epoch,
		Namespace:  w.query.Namespace,
		Service:    w.query.Service,
		ObservedAt: now,
	}:
	default:
	}
	close(w.ch)
	w.mu.Unlock()

	if stopFn != nil {
		stopFn()
	}
	if w.reg != nil {
		w.reg.removeWatcher(w.id)
	}
}

// Watch subscribes to ordered catalog changes matching query.
//
// Ordering & Gap-Free Guarantees:
//   - Every transition is emitted in strict monotonic Revision order.
//   - Notifications describe every committed transition (not coalesced), so watchers observe
//     exact lifecycle transitions (e.g. Registered -> Draining -> Deregistered).
//   - When query.SinceRevision == 0, Watch atomically captures an EventSnapshot at the current
//     Revision R and streams all subsequent transitions with Revision > R without any observation gap.
//   - When query.SinceRevision > 0, Watch validates query.RegistryID and query.Epoch (if supplied)
//     and replays retained transitions with Revision > SinceRevision from the bounded history ring buffer.
//     If RegistryID/Epoch changed or SinceRevision has aged out of the history buffer, Watch immediately
//     emits EventResyncRequired and closes with ErrRegistryRestarted or ErrCursorExpired.
func (r *Registry) Watch(ctx context.Context, query WatchQuery) (Watcher, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	q := query
	if q.Namespace == "" {
		q.Namespace = DefaultNamespace
	} else if q.Namespace != "*" {
		ns, err := ValidateIdentifier("namespace", q.Namespace, 63)
		if err != nil {
			r.metrics.rejectedValidationTotal.Add(1)
			return nil, err
		}
		q.Namespace = ns
	}
	if strings.TrimSpace(q.Service) != "" {
		svc, err := ValidateIdentifier("service", q.Service, 127)
		if err != nil {
			r.metrics.rejectedValidationTotal.Add(1)
			return nil, err
		}
		q.Service = svc
	}
	if q.Metadata != nil {
		q.Metadata = cloneMap(q.Metadata)
	}

	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return nil, newError(CodeClosed, "registry is closed", ErrClosed)
	}
	if len(r.watchers) >= r.limits.MaxWatchers {
		r.metrics.rejectedOverloadTotal.Add(1)
		r.mu.Unlock()
		return nil, newError(CodeResourceExhausted,
			fmt.Sprintf("max watchers limit (%d) reached", r.limits.MaxWatchers),
			ErrResourceExhausted)
	}

	now, elapsed := r.nowAndElapsed()
	r.sweepExpiredLocked(now, elapsed)

	wID := fmt.Sprintf("w-%d", r.nextWatcherSeq.Add(1))
	// Allocate enough capacity for initial snapshot / replay burst + configured buffer + 1 terminal slot
	bufCap := r.limits.WatcherBufferSize + 2
	if q.SinceRevision > 0 && len(r.history) > 0 {
		replayLen := len(r.history) + r.limits.WatcherBufferSize + 2
		if replayLen > bufCap {
			bufCap = replayLen
		}
	}

	w := &registryWatcher{
		id:          wID,
		reg:         r,
		query:       q,
		ch:          make(chan WatchEvent, bufCap),
		matchedKeys: make(map[string]Instance),
	}
	r.metrics.watchSubscriptionsTotal.Add(1)

	// 1. Validate authority identity (RegistryID & Epoch) when resuming from a cursor
	if (q.RegistryID != "" && q.RegistryID != r.registryID) || (q.Epoch > 0 && q.Epoch != r.epoch) {
		r.metrics.watchResyncsTotal.Add(1)
		resyncEv := WatchEvent{
			Type:       EventResyncRequired,
			Reason:     "registry_restarted",
			Revision:   r.revision,
			RegistryID: r.registryID,
			Epoch:      r.epoch,
			Namespace:  q.Namespace,
			Service:    q.Service,
			ObservedAt: now,
		}
		w.ch <- resyncEv
		w.closed = true
		w.terminalErr = &Error{
			Code:       CodeRegistryRestarted,
			Message:    fmt.Sprintf("registry authority changed (expected id=%q epoch=%d, got id=%q epoch=%d)", q.RegistryID, q.Epoch, r.registryID, r.epoch),
			RegistryID: r.registryID,
			Epoch:      r.epoch,
			Revision:   r.revision,
			Cause:      ErrRegistryRestarted,
		}
		close(w.ch)
		hooks := r.hooks
		r.mu.Unlock()
		if hooks.OnWatchResync != nil {
			safeInvoke(func() { hooks.OnWatchResync(wID, "registry_restarted") })
		}
		return w, nil
	}

	// 2. Handle cursor replay when SinceRevision > 0
	if q.SinceRevision > 0 {
		minBaseRev := r.oldestHistoryBaseRevisionLocked()
		if q.SinceRevision > r.revision || q.SinceRevision < minBaseRev {
			reason := "cursor_expired"
			if q.SinceRevision > r.revision {
				reason = "invalid_future_cursor"
			}
			r.metrics.watchResyncsTotal.Add(1)
			w.ch <- WatchEvent{
				Type:       EventResyncRequired,
				Reason:     reason,
				Revision:   r.revision,
				RegistryID: r.registryID,
				Epoch:      r.epoch,
				Namespace:  q.Namespace,
				Service:    q.Service,
				ObservedAt: now,
			}
			w.closed = true
			w.terminalErr = &Error{
				Code:       CodeCursorExpired,
				Message:    fmt.Sprintf("watch cursor revision %d outside retained history window [%d, %d]", q.SinceRevision, minBaseRev, r.revision),
				RegistryID: r.registryID,
				Epoch:      r.epoch,
				Revision:   r.revision,
				Cause:      ErrCursorExpired,
			}
			close(w.ch)
			hooks := r.hooks
			r.mu.Unlock()
			if hooks.OnWatchResync != nil {
				safeInvoke(func() { hooks.OnWatchResync(wID, reason) })
			}
			return w, nil
		}

		// Reconstruct matchedKeys at SinceRevision so filtered removals during replay or live updates work accurately
		r.seedWatcherMatchedKeysAtRevisionLocked(w, q.SinceRevision)

		// Replay all retained transitions with Revision > SinceRevision
		for _, ht := range r.history {
			if ht.revision <= q.SinceRevision {
				continue
			}
			if ev, ok := w.buildEventForTransition(ht, r.registryID, r.epoch); ok {
				w.ch <- ev
				r.metrics.watchEventsEmittedTotal.Add(1)
			}
		}
	} else {
		// 3. SinceRevision == 0: emit gap-free initial EventSnapshot
		snapInstances := r.collectMatchingSnapshotLocked(w)
		for _, inst := range snapInstances {
			key := inst.Namespace + "/" + inst.Service + "/" + inst.InstanceID
			w.matchedKeys[key] = inst.Clone()
		}
		w.ch <- WatchEvent{
			Type:       EventSnapshot,
			Revision:   r.revision,
			RegistryID: r.registryID,
			Epoch:      r.epoch,
			Namespace:  q.Namespace,
			Service:    q.Service,
			Instances:  snapInstances,
			ObservedAt: now,
		}
		r.metrics.watchEventsEmittedTotal.Add(1)
	}

	r.watchers[wID] = w
	w.stopAfterFn = context.AfterFunc(ctx, func() {
		_ = w.closeWithErr(ctx.Err())
	})
	r.mu.Unlock()
	return w, nil
}
