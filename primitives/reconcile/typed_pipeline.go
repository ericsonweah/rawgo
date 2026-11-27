package reconcile

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

// ChangeNotification represents a change hint emitted by a Source.
// Notifications are treated as hints to read current desired and observed state,
// never as an authoritative event log or command payload.
type ChangeNotification struct {
	Key             Key
	Reason          string
	DesiredRevision string
	Incarnation     string
	ResetBackoff    bool
}

// SourceStatus reports the connection and health state of a registered Source.
type SourceStatus struct {
	Name              string    `json:"name"`
	Connected         bool      `json:"connected"`
	DisconnectCount   uint64    `json:"disconnect_count"`
	EventsEmitted     uint64    `json:"events_emitted"`
	LastConnectedAt   time.Time `json:"last_connected_at,omitempty"`
	LastDisconnectAt  time.Time `json:"last_disconnect_at,omitempty"`
	LastError         string    `json:"last_error,omitempty"`
	ResyncOnReconnect bool      `json:"resync_on_reconnect"`
}

// SourceSink receives change hints and status updates from a Source.
type SourceSink interface {
	Emit(ctx context.Context, notification ChangeNotification) error
	RequestResync(ctx context.Context, reason string) error
	ReportConnected()
	ReportDisconnected(err error)
}

// Source supplies external or application change hints to an Engine.
type Source interface {
	Name() string
	Watch(ctx context.Context, sink SourceSink) error
}

type engineSourceSink struct {
	engine *Engine
	name   string
}

func (s *engineSourceSink) Emit(ctx context.Context, n ChangeNotification) error {
	s.engine.sourcesMu.Lock()
	st := s.engine.sourceStatus[s.name]
	st.EventsEmitted++
	s.engine.sourceStatus[s.name] = st
	s.engine.sourcesMu.Unlock()

	reason := strings.TrimSpace(n.Reason)
	if reason == "" {
		reason = "source_notification"
	}
	_, err := s.engine.Trigger(ctx, n.Key,
		WithSource(s.name),
		WithReason(reason),
		WithTriggerDesiredRevision(n.DesiredRevision),
		WithTriggerIncarnation(n.Incarnation),
		WithResetBackoff(n.ResetBackoff),
	)
	return err
}

func (s *engineSourceSink) RequestResync(ctx context.Context, _ string) error {
	_, err := s.engine.RunResync(ctx)
	return err
}

func (s *engineSourceSink) ReportConnected() {
	now := s.engine.now()
	s.engine.sourcesMu.Lock()
	st := s.engine.sourceStatus[s.name]
	wasDisconnected := st.DisconnectCount > 0 && !st.Connected
	st.Connected = true
	st.LastConnectedAt = now
	s.engine.sourceStatus[s.name] = st
	s.engine.sourcesMu.Unlock()

	s.engine.invokeHookSafely("OnSourceStateChange", Key{}, func() {
		if s.engine.cfg.Hooks.OnSourceStateChange != nil {
			s.engine.cfg.Hooks.OnSourceStateChange(st)
		}
	})
	// When reconnecting after a disconnection, automatically run a resync pass
	// so any notifications missed during the outage are rediscovered.
	if wasDisconnected && s.engine.cfg.Resync.Enumerator != nil {
		_, _ = s.engine.RunResync(context.Background())
	}
}

func (s *engineSourceSink) ReportDisconnected(err error) {
	now := s.engine.now()
	s.engine.sourcesMu.Lock()
	st := s.engine.sourceStatus[s.name]
	st.Connected = false
	st.DisconnectCount++
	st.LastDisconnectAt = now
	if err != nil {
		st.LastError = sanitizeDiagnostic(err.Error(), s.engine.cfg.MaxDiagnosticBytes)
	}
	s.engine.sourceStatus[s.name] = st
	s.engine.sourcesMu.Unlock()

	s.engine.invokeHookSafely("OnSourceStateChange", Key{}, func() {
		if s.engine.cfg.Hooks.OnSourceStateChange != nil {
			s.engine.cfg.Hooks.OnSourceStateChange(st)
		}
	})
}

// RegisterSource attaches a change Source to the Engine.
// If the Engine is already running, the source watcher starts immediately.
func (e *Engine) RegisterSource(src Source) error {
	if src == nil {
		return fmt.Errorf("%w: Source must not be nil", ErrInvalidConfig)
	}
	name := strings.TrimSpace(src.Name())
	if name == "" {
		return fmt.Errorf("%w: Source.Name() must not be empty", ErrInvalidConfig)
	}

	e.sourcesMu.Lock()
	if _, exists := e.sources[name]; exists {
		e.sourcesMu.Unlock()
		return fmt.Errorf("%w: %q", ErrDuplicateSource, name)
	}
	e.sources[name] = src
	e.sourceStatus[name] = SourceStatus{
		Name:              name,
		ResyncOnReconnect: true,
	}
	e.sourcesMu.Unlock()

	e.mu.Lock()
	running := e.started && !e.stopping && !e.stopped
	engCtx := e.engineCtx
	e.mu.Unlock()

	if running && engCtx != nil {
		e.startSourceWatcher(engCtx, src)
	}
	return nil
}

// SourceStatuses returns a snapshot of all registered change sources and their connection health.
func (e *Engine) SourceStatuses() []SourceStatus {
	e.sourcesMu.RLock()
	out := make([]SourceStatus, 0, len(e.sourceStatus))
	for _, st := range e.sourceStatus {
		out = append(out, st)
	}
	e.sourcesMu.RUnlock()
	sort.Slice(out, func(i, j int) bool {
		return out[i].Name < out[j].Name
	})
	return out
}

func (e *Engine) startSourceWatcher(ctx context.Context, src Source) {
	sink := &engineSourceSink{
		engine: e,
		name:   strings.TrimSpace(src.Name()),
	}
	e.bgWg.Add(1)
	go func() {
		defer e.bgWg.Done()
		consecFailures := 0
		for {
			if ctx.Err() != nil {
				return
			}
			var watchErr error
			func() {
				defer func() {
					if r := recover(); r != nil {
						pErr := &PanicError{
							Boundary: "Source.Watch:" + sink.name,
							Value:    r,
						}
						e.mu.Lock()
						e.stats.panicsRecovered++
						e.mu.Unlock()
						e.invokeHookSafely("OnPanic", Key{}, func() {
							if e.cfg.Hooks.OnPanic != nil {
								e.cfg.Hooks.OnPanic(pErr)
							}
						})
						watchErr = pErr
					}
				}()
				sink.ReportConnected()
				watchErr = src.Watch(ctx, sink)
			}()
			if ctx.Err() != nil {
				return
			}
			if watchErr == nil {
				return
			}
			sink.ReportDisconnected(watchErr)
			consecFailures++
			backoff := e.cfg.Retry.computeBackoff(consecFailures)
			select {
			case <-ctx.Done():
				return
			case <-time.After(backoff):
			}
		}
	}()
}

// ChannelSource is a thread-safe, bounded in-memory Source that applications can push
// ChangeNotifications into and optionally simulate or signal disconnections on.
type ChannelSource struct {
	name   string
	ch     chan ChangeNotification
	errCh  chan error
	mu     sync.Mutex
	closed bool
}

// NewChannelSource constructs a ChannelSource with a bounded notification buffer.
func NewChannelSource(name string, buffer int) *ChannelSource {
	if strings.TrimSpace(name) == "" {
		name = "channel_source"
	}
	if buffer <= 0 {
		buffer = 128
	}
	return &ChannelSource{
		name:  strings.TrimSpace(name),
		ch:    make(chan ChangeNotification, buffer),
		errCh: make(chan error, 1),
	}
}

// Name returns the source name.
func (s *ChannelSource) Name() string {
	return s.name
}

// Notify enqueues a change hint into the ChannelSource.
// If the buffer is full, it returns ErrQueueFull without blocking indefinitely.
func (s *ChannelSource) Notify(n ChangeNotification) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return ErrEngineStopped
	}
	s.mu.Unlock()

	select {
	case s.ch <- n:
		return nil
	default:
		return ErrQueueFull
	}
}

// SimulateDisconnect injects a source disconnection error into Watch so the Engine
// records the disconnection, backs off, reconnects, and executes a catch-up resync.
func (s *ChannelSource) SimulateDisconnect(err error) {
	if err == nil {
		err = fmt.Errorf("source %q disconnected", s.name)
	}
	select {
	case s.errCh <- err:
	default:
	}
}

// Watch streams notifications from s to sink until ctx is canceled or an error is injected.
func (s *ChannelSource) Watch(ctx context.Context, sink SourceSink) error {
	for {
		select {
		case <-ctx.Done():
			return nil
		case err := <-s.errCh:
			return err
		case n := <-s.ch:
			_ = sink.Emit(ctx, n)
		}
	}
}

// DesiredLifecycle represents the desired existence state of a resource.
type DesiredLifecycle string

const (
	// DesiredPresent indicates the resource should exist and match DesiredState.Spec.
	DesiredPresent DesiredLifecycle = "present"
	// DesiredDeleting indicates the resource is marked for deletion/finalizer cleanup.
	DesiredDeleting DesiredLifecycle = "deleting"
	// DesiredAbsent indicates the resource is desired not to exist.
	DesiredAbsent DesiredLifecycle = "absent"
)

// DesiredState wraps an application-defined specification Spec with revision, incarnation,
// and lifecycle metadata.
type DesiredState[Spec any] struct {
	Lifecycle               DesiredLifecycle `json:"lifecycle"`
	Incarnation             string           `json:"incarnation,omitempty"`
	Revision                string           `json:"revision,omitempty"`
	Finalizers              []string         `json:"finalizers,omitempty"`
	MinObservationWatermark uint64           `json:"min_observation_watermark,omitempty"`
	Spec                    Spec             `json:"spec"`
}

// ObservedState wraps an application-defined observed resource state Observed with existence,
// incarnation, version/ETag, and freshness metadata.
type ObservedState[Observed any] struct {
	Exists      bool      `json:"exists"`
	Incarnation string    `json:"incarnation,omitempty"`
	Version     string    `json:"version,omitempty"`
	ObservedAt  time.Time `json:"observed_at,omitempty"`
	Watermark   uint64    `json:"watermark,omitempty"`
	State       Observed  `json:"state"`
}

// DriftReport describes whether normalized DesiredState and ObservedState have converged,
// separating actionable drift from tolerated drift.
type DriftReport struct {
	Converged      bool     `json:"converged"`
	Diffs          []string `json:"diffs,omitempty"`
	ToleratedDrift []string `json:"tolerated_drift,omitempty"`
}

// ActuationAction classifies the bounded work performed by a TypedControllerSpec.Actuate call.
type ActuationAction string

const (
	ActionNone            ActuationAction = "none"
	ActionCreated         ActuationAction = "created"
	ActionUpdated         ActuationAction = "updated"
	ActionDeleted         ActuationAction = "deleted"
	ActionFinalizerStep   ActuationAction = "finalizer_step"
	ActionAsyncInProgress ActuationAction = "async_in_progress"
)

// ActuationResult reports the bounded work performed during an actuation step.
// If VerifiedObserved is nil after a mutation, NewTypedHandler returns OutcomeProgressed
// to force an independent post-mutation observation before claiming OutcomeConverged.
type ActuationResult[Observed any] struct {
	Action           ActuationAction
	VerifiedObserved *ObservedState[Observed]
	RecheckAfter     time.Duration
	Note             string
}

// TypedControllerSpec defines a strongly-typed state convergence pipeline without reflection
// or mandatory base types.
type TypedControllerSpec[Spec any, Observed any] struct {
	LoadDesired          func(ctx context.Context, key Key) (DesiredState[Spec], error)
	ObserveActual        func(ctx context.Context, key Key) (ObservedState[Observed], error)
	Normalize            func(spec Spec) Spec
	Compare              func(desired Spec, observed Observed) DriftReport
	CheckPrerequisites   func(ctx context.Context, attempt *Attempt, desired DesiredState[Spec], observed ObservedState[Observed]) (blocked bool, reason string, waitOnKey Key, recheckAfter time.Duration, err error)
	Actuate              func(ctx context.Context, attempt *Attempt, desired DesiredState[Spec], observed ObservedState[Observed], drift DriftReport) (ActuationResult[Observed], error)
	CleanupDelete        func(ctx context.Context, attempt *Attempt, desired DesiredState[Spec], observed ObservedState[Observed]) (recheckAfter time.Duration, note string, err error)
	VerifyUncertainEffect func(ctx context.Context, attempt *Attempt, effect EffectRecord, desired DesiredState[Spec], observed ObservedState[Observed]) (EffectResolution, string, error)
}

// NewTypedHandler builds a HandlerFunc from a TypedControllerSpec[Spec, Observed].
// It enforces observation freshness, incarnation fencing, uncertain-effect verification,
// normalization, tolerated-drift comparison, and post-mutation observation before convergence.
func NewTypedHandler[Spec any, Observed any](spec TypedControllerSpec[Spec, Observed]) (HandlerFunc, error) {
	if spec.LoadDesired == nil {
		return nil, fmt.Errorf("%w: TypedControllerSpec.LoadDesired must not be nil", ErrInvalidConfig)
	}
	if spec.ObserveActual == nil {
		return nil, fmt.Errorf("%w: TypedControllerSpec.ObserveActual must not be nil", ErrInvalidConfig)
	}
	if spec.Compare == nil {
		return nil, fmt.Errorf("%w: TypedControllerSpec.Compare must not be nil", ErrInvalidConfig)
	}
	if spec.Actuate == nil {
		return nil, fmt.Errorf("%w: TypedControllerSpec.Actuate must not be nil", ErrInvalidConfig)
	}

	return func(ctx context.Context, attempt *Attempt) (Result, error) {
		desired, err := spec.LoadDesired(ctx, attempt.Key)
		if err != nil {
			return Result{}, err
		}
		if desired.Lifecycle == "" {
			desired.Lifecycle = DesiredPresent
		}

		observed, err := spec.ObserveActual(ctx, attempt.Key)
		if err != nil {
			return Result{}, err
		}

		// 1. Verify observation freshness against staleness and watermarks
		if err := attempt.VerifyObservationFreshness(observed.ObservedAt, observed.Watermark, desired.MinObservationWatermark); err != nil {
			return ConflictError(err), nil
		}

		// 2. If the attempt has an unresolved uncertain effect, verify before any mutation
		if uRec, hasUncertain := attempt.UncertainEffect(); hasUncertain {
			if spec.VerifyUncertainEffect == nil {
				return UncertainOutcome(uRec.OperationID, uRec.Step, ErrUncertainEffectPending), nil
			}
			res, extRef, vErr := spec.VerifyUncertainEffect(ctx, attempt, uRec, desired, observed)
			if vErr != nil {
				return Result{}, vErr
			}
			switch res {
			case ResolutionConfirmedApplied:
				if err := attempt.ResolveUncertainConfirmed(extRef, nil, "verified_applied_by_typed_controller"); err != nil {
					return Result{}, err
				}
				// Re-observe actual state after resolving uncertainty
				observed, err = spec.ObserveActual(ctx, attempt.Key)
				if err != nil {
					return Result{}, err
				}
			case ResolutionConfirmedAbsent:
				if err := attempt.ResolveUncertainAbsent("verified_absent_by_typed_controller"); err != nil {
					return Result{}, err
				}
			default:
				return UncertainOutcome(uRec.OperationID, uRec.Step, ErrUncertainEffectPending), nil
			}
		}

		// 3. Handle DesiredAbsent and DesiredDeleting lifecycles
		if desired.Lifecycle == DesiredAbsent || desired.Lifecycle == DesiredDeleting {
			if !observed.Exists && len(desired.Finalizers) == 0 {
				return ConvergedAbsent(
					WithDesiredRevision(desired.Revision),
					WithResultIncarnation(desired.Incarnation),
					WithNote("verified_absent"),
				), nil
			}
			if spec.CleanupDelete == nil {
				return PermanentError(fmt.Errorf("resource %q requires deletion/cleanup but CleanupDelete is nil", attempt.Key.String())), nil
			}
			recheckAfter, note, cErr := spec.CleanupDelete(ctx, attempt, desired, observed)
			if cErr != nil {
				return Result{}, cErr
			}
			if note == "" {
				note = "cleanup_step_applied_awaiting_verification"
			}
			// Always require a post-delete observation to verify external absence
			return Progressed(recheckAfter, note,
				WithDesiredRevision(desired.Revision),
				WithResultIncarnation(desired.Incarnation),
			), nil
		}

		// 4. Handle Incarnation mismatch between existing external resource and desired incarnation
		if observed.Exists && observed.Incarnation != "" && desired.Incarnation != "" && observed.Incarnation != desired.Incarnation {
			// Old external incarnation still exists while a new desired incarnation is requested:
			// clean up the old incarnation first before creating the new incarnation.
			if spec.CleanupDelete != nil {
				recheckAfter, note, cErr := spec.CleanupDelete(ctx, attempt, desired, observed)
				if cErr != nil {
					return Result{}, cErr
				}
				if note == "" {
					note = "retiring_previous_incarnation:" + observed.Incarnation
				}
				return Progressed(recheckAfter, note,
					WithDesiredRevision(desired.Revision),
					WithResultIncarnation(desired.Incarnation),
				), nil
			}
			return ConflictError(fmt.Errorf("%w: desired incarnation %q != observed %q",
				ErrIncarnationMismatch, desired.Incarnation, observed.Incarnation)), nil
		}

		// 5. Check optional prerequisites
		if spec.CheckPrerequisites != nil {
			blocked, reason, waitKey, recheckAfter, pErr := spec.CheckPrerequisites(ctx, attempt, desired, observed)
			if pErr != nil {
				return Result{}, pErr
			}
			if blocked {
				return BlockedPrerequisite(reason, recheckAfter,
					WithWaitOnKey(waitKey),
					WithDesiredRevision(desired.Revision),
					WithResultIncarnation(desired.Incarnation),
				), nil
			}
		}

		// 6. Normalize desired spec and run drift detection
		normSpec := desired.Spec
		if spec.Normalize != nil {
			normSpec = spec.Normalize(normSpec)
		}

		var drift DriftReport
		if observed.Exists {
			drift = spec.Compare(normSpec, observed.State)
			if drift.Converged {
				note := "converged"
				if len(drift.ToleratedDrift) > 0 {
					note = "converged (tolerated: " + strings.Join(drift.ToleratedDrift, ",") + ")"
				}
				return Converged(observed.Version,
					WithDesiredRevision(desired.Revision),
					WithResultIncarnation(desired.Incarnation),
					WithNote(note),
				), nil
			}
		} else {
			drift = DriftReport{
				Converged: false,
				Diffs:     []string{"resource_missing"},
			}
		}

		// 7. Apply bounded actuation changes
		actRes, err := spec.Actuate(ctx, attempt, desired, observed, drift)
		if err != nil {
			return Result{}, err
		}

		// If Actuate returned a verified post-mutation observation, check whether it converged
		if actRes.VerifiedObserved != nil && actRes.VerifiedObserved.Exists {
			if actRes.VerifiedObserved.Incarnation == "" || desired.Incarnation == "" || actRes.VerifiedObserved.Incarnation == desired.Incarnation {
				postDrift := spec.Compare(normSpec, actRes.VerifiedObserved.State)
				if postDrift.Converged {
					return Converged(actRes.VerifiedObserved.Version,
						WithDesiredRevision(desired.Revision),
						WithResultIncarnation(desired.Incarnation),
						WithNote(actRes.Note),
					), nil
				}
			}
		}

		reason := actRes.Note
		if reason == "" {
			reason = string(actRes.Action)
		}
		if reason == "" {
			reason = "actuated_awaiting_verification"
		}
		return Progressed(actRes.RecheckAfter, reason,
			WithDesiredRevision(desired.Revision),
			WithResultIncarnation(desired.Incarnation),
		), nil
	}, nil
}
