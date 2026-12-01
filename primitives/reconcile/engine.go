package reconcile

import (
	"container/heap"
	"context"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"runtime/debug"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// HandlerFunc executes a single reconciliation attempt for Attempt.Key.
// Returning a zero Result{} with nil error is rejected with ErrUnspecifiedOutcome.
type HandlerFunc func(ctx context.Context, attempt *Attempt) (Result, error)

// OverloadPolicy defines how the Engine behaves when admission limits (MaxTrackedKeys,
// MaxPendingQueue, MaxDelayedQueue) are reached.
type OverloadPolicy string

const (
	// OverloadReject immediately rejects new triggers with ErrQueueFull or ErrMaxKeysExceeded
	// after attempting to evict expired idle converged keys.
	OverloadReject OverloadPolicy = "reject"
	// OverloadBlock blocks Trigger callers until capacity frees up or ctx expires.
	OverloadBlock OverloadPolicy = "block"
	// OverloadEvictIdle aggressively evicts any idle converged key metadata (regardless of TTL)
	// before rejecting if all keys are active, pending, blocked, or uncertain.
	OverloadEvictIdle OverloadPolicy = "evict_idle"
)

// ShutdownPolicy defines how pending and active work is handled when Shutdown is called.
type ShutdownPolicy string

const (
	// ShutdownCancelInFlight stops admission, cancels pending/delayed work, immediately cancels
	// active attempt contexts, and waits up to ctx.Done() for workers to exit.
	ShutdownCancelInFlight ShutdownPolicy = "cancel_in_flight"
	// ShutdownDrainActive stops admission, cancels pending/delayed work, allows active attempts
	// to finish within ctx.Done(), and cancels them if ctx expires.
	ShutdownDrainActive ShutdownPolicy = "drain_active"
	// ShutdownDrainPending stops admission, drains currently queued ready work and active attempts
	// within ctx.Done(), and cancels any remaining work if ctx expires.
	ShutdownDrainPending ShutdownPolicy = "drain_pending"
)

// PanicPolicy defines how a panic recovered from a user reconciliation HandlerFunc is classified.
type PanicPolicy string

const (
	// PanicFailPermanent classifies a handler panic as OutcomePermanentError for the current revision.
	PanicFailPermanent PanicPolicy = "fail_permanent"
	// PanicRetryTransient classifies a handler panic as OutcomeTransientError subject to retry backoff.
	PanicRetryTransient PanicPolicy = "retry_transient"
)

// RetryBudgetConfig bounds the rate of failure retries across the Engine within a sliding window
// so widespread downstream outages cannot trigger retry storms.
type RetryBudgetConfig struct {
	Window              time.Duration
	MaxRetriesPerWindow int
}

// RetryPolicy configures bounded exponential backoff, jitter, attempt limits, and retry budgets.
type RetryPolicy struct {
	InitialBackoff         time.Duration
	MaxBackoff             time.Duration
	Multiplier             float64
	JitterFactor           float64
	MaxAttemptsPerRevision int
	Budget                 *RetryBudgetConfig
	// RandFloat64 optionally supplies a deterministic [0.0, 1.0) source for jitter tests.
	RandFloat64 func() float64
}

// DefaultRetryPolicy returns a safe default RetryPolicy with bounded exponential backoff and jitter.
func DefaultRetryPolicy() RetryPolicy {
	return RetryPolicy{
		InitialBackoff:         25 * time.Millisecond,
		MaxBackoff:             5 * time.Second,
		Multiplier:             2.0,
		JitterFactor:           0.2,
		MaxAttemptsPerRevision: 8,
	}
}

func (p RetryPolicy) computeBackoff(consecutiveFailures int) time.Duration {
	if consecutiveFailures <= 0 {
		consecutiveFailures = 1
	}
	initB := p.InitialBackoff
	if initB <= 0 {
		initB = 25 * time.Millisecond
	}
	maxB := p.MaxBackoff
	if maxB <= 0 {
		maxB = 5 * time.Second
	}
	if maxB < initB {
		maxB = initB
	}
	mult := p.Multiplier
	if mult < 1.0 {
		mult = 2.0
	}

	exp := float64(consecutiveFailures - 1)
	if exp > 30 {
		exp = 30
	}
	raw := float64(initB) * math.Pow(mult, exp)
	if raw > float64(maxB) || math.IsInf(raw, 0) || math.IsNaN(raw) {
		raw = float64(maxB)
	}

	jf := p.JitterFactor
	if jf > 0 {
		if jf > 1.0 {
			jf = 1.0
		}
		var r float64
		if p.RandFloat64 != nil {
			r = p.RandFloat64()
		} else {
			r = rand.Float64()
		}
		if r < 0 {
			r = 0
		} else if r > 1 {
			r = 1
		}
		// Symmetric jitter around raw in [raw*(1-jf), raw*(1+jf)] clamped to [initB/2, maxB]
		delta := (r*2.0 - 1.0) * jf * raw
		raw += delta
		if raw < float64(initB)/2 {
			raw = float64(initB) / 2
		}
		if raw > float64(maxB) {
			raw = float64(maxB)
		}
	}
	return time.Duration(raw)
}

// KeyPage represents a single bounded page of resource keys returned by a KeyEnumerator.
type KeyPage struct {
	Keys       []Key
	NextCursor string
}

// KeyEnumerator enumerates known desired and/or observed resource keys in bounded pages
// for periodic drift resynchronization and startup recovery.
type KeyEnumerator interface {
	ListKeys(ctx context.Context, cursor string, limit int) (KeyPage, error)
}

// KeyEnumeratorFunc adapts a function to the KeyEnumerator interface.
type KeyEnumeratorFunc func(ctx context.Context, cursor string, limit int) (KeyPage, error)

// ListKeys calls fn(ctx, cursor, limit).
func (fn KeyEnumeratorFunc) ListKeys(ctx context.Context, cursor string, limit int) (KeyPage, error) {
	return fn(ctx, cursor, limit)
}

// ResyncConfig configures bounded periodic drift-detection resynchronization.
type ResyncConfig struct {
	Interval         time.Duration
	PageSize         int
	MaxKeysPerResync int
	PagePacingDelay  time.Duration
	Enumerator       KeyEnumerator
}

// TriggerEvent is emitted to Hooks.OnTrigger when a trigger is processed.
type TriggerEvent struct {
	Key             Key
	Reason          string
	Source          string
	DesiredRevision string
	Incarnation     string
	Coalesced       bool
	Timestamp       time.Time
}

// AttemptStartEvent is emitted to Hooks.OnAttemptStart when a worker begins an attempt.
type AttemptStartEvent struct {
	Key             Key
	AttemptID       uint64
	FencingToken    uint64
	AttemptNumber   int
	RevisionAttempt int
	DesiredRevision string
	Incarnation     string
	ScheduleDelay   time.Duration
	StartedAt       time.Time
}

// AttemptCompleteEvent is emitted to Hooks.OnAttemptComplete when an attempt finishes.
type AttemptCompleteEvent struct {
	Key                 Key
	AttemptID           uint64
	FencingToken        uint64
	Outcome             Outcome
	Phase               Phase
	DesiredRevision     string
	ObservedRevision    string
	Incarnation         string
	Duration            time.Duration
	ConsecutiveFailures int
	DirtyRequeued       bool
	NextScheduledAt     time.Time
	ErrorText           string
}

// PhaseTransitionEvent is emitted when a resource Key transitions between lifecycle phases.
type PhaseTransitionEvent struct {
	Key       Key
	From      Phase
	To        Phase
	Reason    string
	Timestamp time.Time
}

// Hooks provides opt-in, panic-safe observability callbacks.
// Every hook is invoked outside the Engine's internal coordinator mutex and is wrapped
// in a panic recovery boundary so instrumentation can never crash or deadlock the Engine.
type Hooks struct {
	OnTrigger           func(ev TriggerEvent)
	OnAttemptStart      func(ev AttemptStartEvent)
	OnAttemptComplete   func(ev AttemptCompleteEvent)
	OnPhaseTransition   func(ev PhaseTransitionEvent)
	OnUncertainEffect   func(rec EffectRecord)
	OnPanic             func(err *PanicError)
	OnAdmissionRejected func(key Key, err error)
	OnResync            func(rep ResyncReport)
	OnSourceStateChange func(status SourceStatus)
}

// Config configures a reconciliation Engine instance.
type Config struct {
	Name                     string
	Owner                    OwnerRef
	Handler                  HandlerFunc
	MaxWorkers               int
	MaxTrackedKeys           int
	MaxPendingQueue          int
	MaxDelayedQueue          int
	MaxIdleKeys              int
	IdleKeyTTL               time.Duration
	MinAttemptInterval       time.Duration
	MaxImmediateBurst        int
	AttemptTimeout           time.Duration
	MaxObservationStaleness  time.Duration
	DefaultBlockedRecheck    time.Duration
	UncertainRecheckInterval time.Duration
	MaxDiagnosticBytes       int
	OverloadPolicy           OverloadPolicy
	ShutdownPolicy           ShutdownPolicy
	PanicPolicy              PanicPolicy
	Retry                    RetryPolicy
	Resync                   ResyncConfig
	EffectLedger             EffectLedger
	EffectVerifier           EffectVerifierFunc
	ErrorClassifier          func(err error) ErrorClass
	Clock                    Clock
	Hooks                    Hooks
}

// DefaultConfig returns a Config populated with safe, bounded defaults for handler.
func DefaultConfig(handler HandlerFunc) Config {
	return Config{
		Name:                     "default",
		Handler:                  handler,
		MaxWorkers:               4,
		MaxTrackedKeys:           4096,
		MaxPendingQueue:          2048,
		MaxDelayedQueue:          2048,
		MaxIdleKeys:              1024,
		IdleKeyTTL:               10 * time.Minute,
		MinAttemptInterval:       2 * time.Millisecond,
		MaxImmediateBurst:        1,
		AttemptTimeout:           30 * time.Second,
		DefaultBlockedRecheck:    0,
		UncertainRecheckInterval: 0,
		MaxDiagnosticBytes:       512,
		OverloadPolicy:           OverloadReject,
		ShutdownPolicy:           ShutdownCancelInFlight,
		PanicPolicy:              PanicFailPermanent,
		Retry:                    DefaultRetryPolicy(),
		Clock:                    RealClock{},
	}
}

func normalizeAndValidateConfig(cfg *Config) error {
	if cfg.Handler == nil {
		return fmt.Errorf("%w: Handler must not be nil", ErrInvalidConfig)
	}
	if strings.TrimSpace(cfg.Name) == "" {
		cfg.Name = "default"
	}
	if cfg.MaxWorkers <= 0 {
		cfg.MaxWorkers = 4
	}
	if cfg.MaxTrackedKeys <= 0 {
		cfg.MaxTrackedKeys = 4096
	}
	if cfg.MaxPendingQueue <= 0 {
		cfg.MaxPendingQueue = 2048
	}
	if cfg.MaxDelayedQueue <= 0 {
		cfg.MaxDelayedQueue = 2048
	}
	if cfg.MaxIdleKeys <= 0 || cfg.MaxIdleKeys > cfg.MaxTrackedKeys {
		cfg.MaxIdleKeys = cfg.MaxTrackedKeys
	}
	if cfg.MinAttemptInterval < 0 {
		return fmt.Errorf("%w: MinAttemptInterval must not be negative", ErrInvalidConfig)
	}
	if cfg.MaxImmediateBurst <= 0 {
		cfg.MaxImmediateBurst = 1
	}
	if cfg.AttemptTimeout < 0 {
		return fmt.Errorf("%w: AttemptTimeout must not be negative", ErrInvalidConfig)
	}
	if cfg.MaxDiagnosticBytes <= 0 {
		cfg.MaxDiagnosticBytes = 512
	}
	if cfg.OverloadPolicy == "" {
		cfg.OverloadPolicy = OverloadReject
	}
	switch cfg.OverloadPolicy {
	case OverloadReject, OverloadBlock, OverloadEvictIdle:
	default:
		return fmt.Errorf("%w: unknown OverloadPolicy %q", ErrInvalidConfig, cfg.OverloadPolicy)
	}
	if cfg.ShutdownPolicy == "" {
		cfg.ShutdownPolicy = ShutdownCancelInFlight
	}
	switch cfg.ShutdownPolicy {
	case ShutdownCancelInFlight, ShutdownDrainActive, ShutdownDrainPending:
	default:
		return fmt.Errorf("%w: unknown ShutdownPolicy %q", ErrInvalidConfig, cfg.ShutdownPolicy)
	}
	if cfg.PanicPolicy == "" {
		cfg.PanicPolicy = PanicFailPermanent
	}
	switch cfg.PanicPolicy {
	case PanicFailPermanent, PanicRetryTransient:
	default:
		return fmt.Errorf("%w: unknown PanicPolicy %q", ErrInvalidConfig, cfg.PanicPolicy)
	}
	if cfg.Retry.InitialBackoff <= 0 {
		cfg.Retry.InitialBackoff = 25 * time.Millisecond
	}
	if cfg.Retry.MaxBackoff <= 0 {
		cfg.Retry.MaxBackoff = 5 * time.Second
	}
	if cfg.Retry.MaxBackoff < cfg.Retry.InitialBackoff {
		return fmt.Errorf("%w: Retry.MaxBackoff (%s) must be >= Retry.InitialBackoff (%s)",
			ErrInvalidConfig, cfg.Retry.MaxBackoff, cfg.Retry.InitialBackoff)
	}
	if cfg.Retry.Multiplier <= 0 {
		cfg.Retry.Multiplier = 2.0
	}
	if cfg.Retry.Multiplier < 1.0 {
		return fmt.Errorf("%w: Retry.Multiplier (%v) must be >= 1.0", ErrInvalidConfig, cfg.Retry.Multiplier)
	}
	if cfg.Retry.JitterFactor < 0 || cfg.Retry.JitterFactor > 1.0 {
		return fmt.Errorf("%w: Retry.JitterFactor (%v) must be in [0.0, 1.0]", ErrInvalidConfig, cfg.Retry.JitterFactor)
	}
	if cfg.EffectLedger == nil {
		cfg.EffectLedger = NewMemoryEffectLedger(cfg.MaxTrackedKeys * 2)
	}
	if cfg.Clock == nil {
		cfg.Clock = RealClock{}
	}
	return nil
}

// Attempt provides per-attempt context, revision metadata, fencing tokens, and external
// side-effect guards to a reconciliation HandlerFunc.
type Attempt struct {
	Key                  Key
	AttemptID            uint64
	FencingToken         uint64
	AttemptNumber        int
	RevisionAttempt      int
	ConsecutiveFailures  int
	KnownIncarnation     string
	KnownDesiredRevision string
	LastObservedRevision string
	TriggerReason        string
	TriggerSource        string
	CoalescedCount       int
	StartedAt            time.Time

	engine         *Engine
	ctx            context.Context
	mu             sync.Mutex
	inFlightGuard  *EffectGuard
	uncertainRec   *EffectRecord
	uncertaintyRes bool
	waitOnKey      Key
}

// EffectGuard guards an in-flight external side effect initiated via Attempt.BeginEffect.
// If neither Commit nor AbortConfirmedAbsent is called before the attempt returns or panics,
// the Engine automatically records the effect as EffectStatusUncertain and blocks blind replay.
type EffectGuard struct {
	attempt  *Attempt
	record   EffectRecord
	resolved bool
}

// Record returns a copy of the guarded EffectRecord.
func (g *EffectGuard) Record() EffectRecord {
	g.attempt.mu.Lock()
	defer g.attempt.mu.Unlock()
	return g.record.Clone()
}

// Commit marks the external side effect as confirmed completed with externalRef and metadata.
func (g *EffectGuard) Commit(externalRef string, metadata map[string]string) error {
	g.attempt.mu.Lock()
	defer g.attempt.mu.Unlock()
	if g.resolved {
		return nil
	}
	g.record.Status = EffectStatusCommitted
	g.record.ExternalRef = strings.TrimSpace(externalRef)
	if len(metadata) > 0 {
		if g.record.Metadata == nil {
			g.record.Metadata = make(map[string]string, len(metadata))
		}
		for k, v := range metadata {
			g.record.Metadata[k] = v
		}
	}
	g.record.UpdatedAt = g.attempt.engine.now()
	if err := g.attempt.engine.cfg.EffectLedger.RecordUpdate(context.Background(), g.record); err != nil {
		return err
	}
	g.resolved = true
	if g.attempt.inFlightGuard == g {
		g.attempt.inFlightGuard = nil
	}
	return nil
}

// AbortConfirmedAbsent marks the external side effect as confirmed NOT executed
// (for example, rejected by pre-flight validation before any external mutation occurred).
func (g *EffectGuard) AbortConfirmedAbsent(cause error) error {
	g.attempt.mu.Lock()
	defer g.attempt.mu.Unlock()
	if g.resolved {
		return nil
	}
	g.record.Status = EffectStatusAbortedAbsent
	if cause != nil {
		g.record.ErrorText = sanitizeDiagnostic(cause.Error(), g.attempt.engine.cfg.MaxDiagnosticBytes)
	}
	g.record.UpdatedAt = g.attempt.engine.now()
	if err := g.attempt.engine.cfg.EffectLedger.RecordUpdate(context.Background(), g.record); err != nil {
		return err
	}
	g.resolved = true
	if g.attempt.inFlightGuard == g {
		g.attempt.inFlightGuard = nil
	}
	return nil
}

// FailUncertain explicitly transitions the guarded effect to EffectStatusUncertain when
// a timeout, cancellation, or connection reset leaves the external mutation's outcome unknown.
func (g *EffectGuard) FailUncertain(cause error) error {
	g.attempt.mu.Lock()
	defer g.attempt.mu.Unlock()
	if g.resolved {
		return nil
	}
	g.record.Status = EffectStatusUncertain
	if cause != nil {
		g.record.ErrorText = sanitizeDiagnostic(cause.Error(), g.attempt.engine.cfg.MaxDiagnosticBytes)
	} else {
		g.record.ErrorText = "external effect outcome uncertain"
	}
	g.record.UpdatedAt = g.attempt.engine.now()
	if err := g.attempt.engine.cfg.EffectLedger.RecordUpdate(context.Background(), g.record); err != nil {
		return err
	}
	cp := g.record.Clone()
	g.attempt.uncertainRec = &cp
	g.resolved = true
	if g.attempt.inFlightGuard == g {
		g.attempt.inFlightGuard = nil
	}
	return nil
}

// BeginEffect records the intent to execute an external side effect and returns an EffectGuard.
// If an unresolved uncertain effect already exists for this Key, BeginEffect returns
// *UncertainEffectError (matching errors.Is(err, ErrUncertainEffectPending)) and refuses to
// allow a blind duplicate execution.
func (a *Attempt) BeginEffect(intent EffectIntent) (*EffectGuard, error) {
	if err := a.ctx.Err(); err != nil {
		return nil, err
	}
	a.mu.Lock()
	defer a.mu.Unlock()

	if a.uncertainRec != nil && a.uncertainRec.Status.IsBlockingUncertainty() && !a.uncertaintyRes {
		return nil, &UncertainEffectError{Record: a.uncertainRec.Clone()}
	}
	if a.inFlightGuard != nil && !a.inFlightGuard.resolved {
		return nil, &UncertainEffectError{
			Record: a.inFlightGuard.record.Clone(),
			Cause:  errors.New("previous effect guard in same attempt was not committed or aborted"),
		}
	}

	inc := strings.TrimSpace(intent.Incarnation)
	if inc == "" {
		inc = a.KnownIncarnation
	}
	rev := strings.TrimSpace(intent.DesiredRevision)
	if rev == "" {
		rev = a.KnownDesiredRevision
	}
	step := strings.TrimSpace(intent.Step)
	if step == "" {
		step = "default"
	}
	opID := strings.TrimSpace(intent.OperationID)
	if opID == "" {
		opID = DeriveOperationID(a.Key, inc, rev, step)
	}

	now := a.engine.now()
	rec := EffectRecord{
		Key:             a.Key,
		OperationID:     opID,
		Step:            step,
		Description:     strings.TrimSpace(intent.Description),
		Incarnation:     inc,
		DesiredRevision: rev,
		FencingToken:    a.FencingToken,
		Status:          EffectStatusInFlight,
		Metadata:        intent.Metadata,
		StartedAt:       now,
		UpdatedAt:       now,
	}
	if err := a.engine.cfg.EffectLedger.RecordBegin(a.ctx, rec); err != nil {
		return nil, err
	}
	guard := &EffectGuard{
		attempt: a,
		record:  rec.Clone(),
	}
	a.inFlightGuard = guard
	return guard, nil
}

// UncertainEffect returns the unresolved EffectRecord for this Key if the Key is currently
// in PhaseUncertain or has an interrupted in-flight effect.
func (a *Attempt) UncertainEffect() (EffectRecord, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.uncertainRec != nil && a.uncertainRec.Status.IsBlockingUncertainty() && !a.uncertaintyRes {
		return a.uncertainRec.Clone(), true
	}
	return EffectRecord{}, false
}

// CompletedEffect checks whether an operation with opID was already confirmed completed
// for this Key in a prior attempt.
func (a *Attempt) CompletedEffect(opID string) (EffectRecord, bool) {
	return a.engine.cfg.EffectLedger.GetCompleted(a.Key, opID)
}

// ResolveUncertainConfirmed resolves a pending uncertain effect for this Key as having
// succeeded externally (recording externalRef and metadata) so the attempt can proceed
// without re-executing the side effect.
func (a *Attempt) ResolveUncertainConfirmed(externalRef string, metadata map[string]string, note string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.uncertainRec == nil {
		return nil
	}
	rec := a.uncertainRec.Clone()
	rec.Status = EffectStatusResolvedConfirmed
	rec.ExternalRef = strings.TrimSpace(externalRef)
	rec.ResolutionNote = sanitizeDiagnostic(note, a.engine.cfg.MaxDiagnosticBytes)
	if len(metadata) > 0 {
		if rec.Metadata == nil {
			rec.Metadata = make(map[string]string, len(metadata))
		}
		for k, v := range metadata {
			rec.Metadata[k] = v
		}
	}
	rec.UpdatedAt = a.engine.now()
	if err := a.engine.cfg.EffectLedger.RecordUpdate(context.Background(), rec); err != nil {
		return err
	}
	a.uncertaintyRes = true
	a.uncertainRec = nil
	return nil
}

// ResolveUncertainAbsent resolves a pending uncertain effect for this Key as confirmed NOT
// having occurred externally, clearing the uncertainty barrier so the effect can be safely retried.
func (a *Attempt) ResolveUncertainAbsent(note string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.uncertainRec == nil {
		return nil
	}
	rec := a.uncertainRec.Clone()
	rec.Status = EffectStatusResolvedAbsent
	rec.ResolutionNote = sanitizeDiagnostic(note, a.engine.cfg.MaxDiagnosticBytes)
	rec.UpdatedAt = a.engine.now()
	if err := a.engine.cfg.EffectLedger.RecordUpdate(context.Background(), rec); err != nil {
		return err
	}
	a.uncertaintyRes = true
	a.uncertainRec = nil
	return nil
}

// VerifyIncarnation checks that observedIncarnation matches the attempt's KnownIncarnation
// and has not been retired while the attempt was running.
func (a *Attempt) VerifyIncarnation(observedIncarnation string) error {
	obs := strings.TrimSpace(observedIncarnation)
	if obs != "" && a.KnownIncarnation != "" && obs != a.KnownIncarnation {
		return fmt.Errorf("%w: attempt incarnation=%q observed=%q", ErrIncarnationMismatch, a.KnownIncarnation, obs)
	}
	if a.engine.isIncarnationRetiredForKey(a.Key, a.KnownIncarnation, obs) {
		return fmt.Errorf("%w: incarnation for key %q has been retired", ErrIncarnationMismatch, a.Key.String())
	}
	return nil
}

// VerifyObservationFreshness verifies that an observed state's timestamp is within
// Config.MaxObservationStaleness (if configured) and its watermark is >= minWatermark.
func (a *Attempt) VerifyObservationFreshness(observedAt time.Time, observedWatermark, minWatermark uint64) error {
	if minWatermark > 0 && observedWatermark < minWatermark {
		return fmt.Errorf("%w: observed watermark %d < required %d", ErrStaleObservation, observedWatermark, minWatermark)
	}
	if a.engine.cfg.MaxObservationStaleness > 0 && !observedAt.IsZero() {
		age := a.engine.now().Sub(observedAt)
		if age > a.engine.cfg.MaxObservationStaleness {
			return fmt.Errorf("%w: observation age %s exceeds max staleness %s",
				ErrStaleObservation, age, a.engine.cfg.MaxObservationStaleness)
		}
	}
	return nil
}

// WaitOnPrerequisite registers depKey as a blocking prerequisite for this Key and returns
// a BlockedPrerequisite Result. When depKey converges (or NotifyPrerequisiteReady is called),
// this Key will be automatically retriggered.
func (a *Attempt) WaitOnPrerequisite(depKey Key, reason string, fallbackRecheck time.Duration) Result {
	a.mu.Lock()
	a.waitOnKey = depKey
	a.mu.Unlock()
	return BlockedPrerequisite(reason, fallbackRecheck, WithWaitOnKey(depKey))
}

// TriggerOptions configures a Trigger call.
type TriggerOptions struct {
	Reason          string
	Source          string
	DesiredRevision string
	Incarnation     string
	Delay           time.Duration
	ResetBackoff    bool
}

// TriggerOption customizes TriggerOptions.
type TriggerOption func(*TriggerOptions)

// WithReason attaches a diagnostic reason to a trigger (e.g. "spec_updated", "webhook_hint").
func WithReason(reason string) TriggerOption {
	return func(o *TriggerOptions) {
		o.Reason = strings.TrimSpace(reason)
	}
}

// WithSource attaches the change source name to a trigger.
func WithSource(source string) TriggerOption {
	return func(o *TriggerOptions) {
		o.Source = strings.TrimSpace(source)
	}
}

// WithTriggerDesiredRevision supplies the latest known DesiredRevision with a trigger.
// If it differs from the key's previously seen DesiredRevision, failure exhaustion and
// backoff counters are automatically reset for the new revision.
func WithTriggerDesiredRevision(rev string) TriggerOption {
	return func(o *TriggerOptions) {
		o.DesiredRevision = strings.TrimSpace(rev)
	}
}

// WithTriggerIncarnation supplies the resource lifecycle incarnation (UID/epoch) with a trigger.
// If a newer incarnation replaces an older one, the prior incarnation is retired and fenced.
func WithTriggerIncarnation(incarnation string) TriggerOption {
	return func(o *TriggerOptions) {
		o.Incarnation = strings.TrimSpace(incarnation)
	}
}

// WithTriggerDelay schedules the assessment after d instead of immediately.
func WithTriggerDelay(d time.Duration) TriggerOption {
	return func(o *TriggerOptions) {
		if d > 0 {
			o.Delay = d
		}
	}
}

// WithResetBackoff explicitly clears failure backoff, retry exhaustion, and permanent failure
// status for the triggered key.
func WithResetBackoff(reset bool) TriggerOption {
	return func(o *TriggerOptions) {
		o.ResetBackoff = reset
	}
}

// TriggerReceipt reports how a Trigger request was handled by the Engine coordinator.
type TriggerReceipt struct {
	Key                          Key       `json:"key"`
	Accepted                     bool      `json:"accepted"`
	Coalesced                    bool      `json:"coalesced"`
	ActiveInFlight               bool      `json:"active_in_flight"`
	QueuedReady                  bool      `json:"queued_ready"`
	ScheduledDelayed             bool      `json:"scheduled_delayed"`
	SuppressedByTerminalRevision bool      `json:"suppressed_by_terminal_revision"`
	Phase                        Phase     `json:"phase"`
	ScheduledFor                 time.Time `json:"scheduled_for,omitempty"`
}

// AttemptSummary summarizes the result of a completed attempt returned by ReconcileSync.
type AttemptSummary struct {
	Key              Key           `json:"key"`
	AttemptID        uint64        `json:"attempt_id"`
	FencingToken     uint64        `json:"fencing_token"`
	Outcome          Outcome       `json:"outcome"`
	Phase            Phase         `json:"phase"`
	DesiredRevision  string        `json:"desired_revision,omitempty"`
	ObservedRevision string        `json:"observed_revision,omitempty"`
	Incarnation      string        `json:"incarnation,omitempty"`
	Duration         time.Duration `json:"duration"`
	ErrorText        string        `json:"error_text,omitempty"`
}

type delayKind string

const (
	delayKindRecheck      delayKind = "recheck"
	delayKindRetryBackoff delayKind = "retry_backoff"
	delayKindPacing       delayKind = "pacing"
	delayKindBlocked      delayKind = "blocked"
	delayKindUncertain    delayKind = "uncertain"
	delayKindTriggerDelay delayKind = "trigger_delay"
)

type delayedItem struct {
	key         Key
	dueAt       time.Time
	timerEpoch  uint64
	incarnation string
	kind        delayKind
	seq         uint64
}

type delayedHeap []*delayedItem

func (h delayedHeap) Len() int { return len(h) }
func (h delayedHeap) Less(i, j int) bool {
	if h[i].dueAt.Equal(h[j].dueAt) {
		return h[i].seq < h[j].seq
	}
	return h[i].dueAt.Before(h[j].dueAt)
}
func (h delayedHeap) Swap(i, j int) { h[i], h[j] = h[j], h[i] }
func (h *delayedHeap) Push(x any)   { *h = append(*h, x.(*delayedItem)) }
func (h *delayedHeap) Pop() any {
	old := *h
	n := len(old)
	it := old[n-1]
	old[n-1] = nil
	*h = old[:n-1]
	return it
}

type keyEntry struct {
	key                    Key
	phase                  Phase
	incarnation            string
	retiredIncarnations    []string
	desiredRevision        string
	observedRevision       string
	inReady                bool
	inDelayed              bool
	delayedDueAt           time.Time
	delayedKind            delayKind
	timerEpoch             uint64
	active                 bool
	activeAttemptID        uint64
	activeStartedAt        time.Time
	activeDeadline         time.Time
	activeCancel           context.CancelFunc
	cancelRequestedAt      time.Time
	dirty                  bool
	dirtyForceReset        bool
	pendingReason          string
	pendingSource          string
	coalescedCurrent       int
	totalTriggers          uint64
	totalCoalesced         uint64
	attemptCount           int
	revisionAttempts       int
	consecutiveFailures    int
	consecutiveImmediate   int
	fencingToken           uint64
	lastOutcome            Outcome
	lastError              string
	lastNote               string
	blockedReason          string
	waitingOnKey           Key
	uncertainEffect        *EffectRecord
	lastEnqueuedAt         time.Time
	lastAttemptStartedAt   time.Time
	lastAttemptCompletedAt time.Time
	lastAttemptDuration    time.Duration
	lastScheduleDelay      time.Duration
	lastConvergedAt        time.Time
	updatedAt              time.Time
	waiters                []chan AttemptSummary
}

func (e *keyEntry) retireIncarnation(inc string) {
	inc = strings.TrimSpace(inc)
	if inc == "" {
		return
	}
	for _, existing := range e.retiredIncarnations {
		if existing == inc {
			return
		}
	}
	e.retiredIncarnations = append(e.retiredIncarnations, inc)
	if len(e.retiredIncarnations) > 16 {
		e.retiredIncarnations = e.retiredIncarnations[len(e.retiredIncarnations)-16:]
	}
}

func (e *keyEntry) isIncarnationRetired(inc string) bool {
	inc = strings.TrimSpace(inc)
	if inc == "" {
		return false
	}
	for _, r := range e.retiredIncarnations {
		if r == inc {
			return true
		}
	}
	return false
}

func (e *keyEntry) isStuck(now time.Time) bool {
	if !e.active {
		return false
	}
	if !e.cancelRequestedAt.IsZero() {
		return true
	}
	if !e.activeDeadline.IsZero() && now.After(e.activeDeadline) {
		return true
	}
	return false
}

func (e *keyEntry) isEvictableIdle() bool {
	if e.active || e.inReady || e.inDelayed || e.dirty || len(e.waiters) > 0 {
		return false
	}
	return e.phase == PhaseConverged || e.phase == PhaseConvergedAbsent || e.phase == PhaseIdle || e.phase == PhaseCanceled
}

// KeyStatus provides a consistent, read-only inspection snapshot of a tracked resource Key.
type KeyStatus struct {
	Key                    Key           `json:"key"`
	Phase                  Phase         `json:"phase"`
	Incarnation            string        `json:"incarnation,omitempty"`
	RetiredIncarnations    []string      `json:"retired_incarnations,omitempty"`
	DesiredRevision        string        `json:"desired_revision,omitempty"`
	ObservedRevision       string        `json:"observed_revision,omitempty"`
	Active                 bool          `json:"active"`
	QueuedReady            bool          `json:"queued_ready"`
	ScheduledDelayed       bool          `json:"scheduled_delayed"`
	Dirty                  bool          `json:"dirty"`
	Stuck                  bool          `json:"stuck"`
	AttemptCount           int           `json:"attempt_count"`
	RevisionAttempts       int           `json:"revision_attempts"`
	ConsecutiveFailures    int           `json:"consecutive_failures"`
	TotalTriggers          uint64        `json:"total_triggers"`
	TotalCoalesced         uint64        `json:"total_coalesced"`
	FencingToken           uint64        `json:"fencing_token"`
	LastOutcome            Outcome       `json:"last_outcome,omitempty"`
	LastError              string        `json:"last_error,omitempty"`
	LastNote               string        `json:"last_note,omitempty"`
	BlockedReason          string        `json:"blocked_reason,omitempty"`
	WaitingOnKey           Key           `json:"waiting_on_key,omitempty"`
	UncertainEffect        *EffectRecord `json:"uncertain_effect,omitempty"`
	LastAttemptStartedAt   time.Time     `json:"last_attempt_started_at,omitempty"`
	LastAttemptCompletedAt time.Time     `json:"last_attempt_completed_at,omitempty"`
	LastAttemptDuration    time.Duration `json:"last_attempt_duration,omitempty"`
	LastScheduleDelay      time.Duration `json:"last_schedule_delay,omitempty"`
	LastConvergedAt        time.Time     `json:"last_converged_at,omitempty"`
	NextScheduledAt        time.Time     `json:"next_scheduled_at,omitempty"`
}

// KeyFilter filters keys returned by Engine.ListKeys.
type KeyFilter struct {
	Namespace string
	Kind      string
	Phase     Phase
	OnlyStuck bool
	Limit     int
}

// StatsSnapshot provides an aggregate point-in-time snapshot of Engine metrics and queue pressure.
type StatsSnapshot struct {
	EngineName                string        `json:"engine_name"`
	Running                   bool          `json:"running"`
	Stopping                  bool          `json:"stopping"`
	Stopped                   bool          `json:"stopped"`
	MaxWorkers                int           `json:"max_workers"`
	ActiveWorkers             int           `json:"active_workers"`
	TrackedKeys               int           `json:"tracked_keys"`
	MaxTrackedKeys            int           `json:"max_tracked_keys"`
	ReadyQueueLen             int           `json:"ready_queue_len"`
	ReadyQueueCap             int           `json:"ready_queue_cap"`
	DelayedQueueLen           int           `json:"delayed_queue_len"`
	DelayedQueueCap           int           `json:"delayed_queue_cap"`
	PhasePending              int           `json:"phase_pending"`
	PhaseDelayed              int           `json:"phase_delayed"`
	PhaseActive               int           `json:"phase_active"`
	PhaseConverged            int           `json:"phase_converged"`
	PhaseConvergedAbsent      int           `json:"phase_converged_absent"`
	PhaseBlocked              int           `json:"phase_blocked"`
	PhaseRetrying             int           `json:"phase_retrying"`
	PhaseExhausted            int           `json:"phase_exhausted"`
	PhaseFailedPermanent      int           `json:"phase_failed_permanent"`
	PhaseUncertain            int           `json:"phase_uncertain"`
	PhaseCanceled             int           `json:"phase_canceled"`
	StuckKeys                 int           `json:"stuck_keys"`
	TriggersAccepted          uint64        `json:"triggers_accepted"`
	TriggersCoalesced         uint64        `json:"triggers_coalesced"`
	TriggersRejected          uint64        `json:"triggers_rejected"`
	AttemptsStarted           uint64        `json:"attempts_started"`
	AttemptsConverged         uint64        `json:"attempts_converged"`
	AttemptsProgressed        uint64        `json:"attempts_progressed"`
	AttemptsRechecked         uint64        `json:"attempts_rechecked"`
	AttemptsBlocked           uint64        `json:"attempts_blocked"`
	AttemptsConflicted        uint64        `json:"attempts_conflicted"`
	AttemptsTransientErr      uint64        `json:"attempts_transient_err"`
	AttemptsPermanentErr      uint64        `json:"attempts_permanent_err"`
	AttemptsUncertain         uint64        `json:"attempts_uncertain"`
	AttemptsCanceled          uint64        `json:"attempts_canceled"`
	RetryExhaustions          uint64        `json:"retry_exhaustions"`
	RetryBudgetExhaustions    uint64        `json:"retry_budget_exhaustions"`
	PanicsRecovered           uint64        `json:"panics_recovered"`
	IdleKeysEvicted           uint64        `json:"idle_keys_evicted"`
	ResyncRuns                uint64        `json:"resync_runs"`
	ResyncKeysDiscovered      uint64        `json:"resync_keys_discovered"`
	StaleObservationsRejected uint64        `json:"stale_observations_rejected"`
	TotalAttemptDuration      time.Duration `json:"total_attempt_duration"`
	TotalScheduleDelay        time.Duration `json:"total_schedule_delay"`
}

// TelemetryReport provides a cardinality-safe, privacy-preserving summary of Engine state
// that never embeds raw resource names or sensitive error payloads.
type TelemetryReport struct {
	EngineName   string            `json:"engine_name"`
	PhaseCounts  map[Phase]int     `json:"phase_counts"`
	Counters     map[string]uint64 `json:"counters"`
	QueueLoadPct float64           `json:"queue_load_pct"`
	Sources      []SourceStatus    `json:"sources,omitempty"`
}

// ShutdownReport summarizes the completion of Engine.Shutdown or Engine.ShutdownWithPolicy.
type ShutdownReport struct {
	Policy           ShutdownPolicy `json:"policy"`
	CompletedCleanly bool           `json:"completed_cleanly"`
	DrainedAttempts  int            `json:"drained_attempts"`
	CanceledPending  int            `json:"canceled_pending"`
	CanceledDelayed  int            `json:"canceled_delayed"`
	InFlightAtExit   int            `json:"in_flight_at_exit"`
	StuckKeys        []Key          `json:"stuck_keys,omitempty"`
	Duration         time.Duration  `json:"duration"`
}

// ResyncReport summarizes a bounded drift-detection resynchronization run.
type ResyncReport struct {
	StartedAt      time.Time     `json:"started_at"`
	Duration       time.Duration `json:"duration"`
	PagesRead      int           `json:"pages_read"`
	KeysDiscovered int           `json:"keys_discovered"`
	KeysTriggered  int           `json:"keys_triggered"`
	KeysCoalesced  int           `json:"keys_coalesced"`
	Truncated      bool          `json:"truncated"`
}

// RecoveryReport summarizes Engine.Recover after startup or process restart.
type RecoveryReport struct {
	UncertainEffectsRecovered int          `json:"uncertain_effects_recovered"`
	UncertainKeys             []Key        `json:"uncertain_keys,omitempty"`
	Resync                    ResyncReport `json:"resync"`
}

type engineCounters struct {
	triggersAccepted          uint64
	triggersCoalesced         uint64
	triggersRejected          uint64
	attemptsStarted           uint64
	attemptsConverged         uint64
	attemptsProgressed        uint64
	attemptsRechecked         uint64
	attemptsBlocked           uint64
	attemptsConflicted        uint64
	attemptsTransientErr      uint64
	attemptsPermanentErr      uint64
	attemptsUncertain         uint64
	attemptsCanceled          uint64
	retryExhaustions          uint64
	retryBudgetExhaustions    uint64
	panicsRecovered           uint64
	idleKeysEvicted           uint64
	resyncRuns                uint64
	resyncKeysDiscovered      uint64
	staleObservationsRejected uint64
	totalAttemptDuration      time.Duration
	totalScheduleDelay        time.Duration
}

// Engine coordinates state-convergence control loops across tracked resource keys.
type Engine struct {
	cfg Config

	mu              sync.Mutex
	cond            *sync.Cond
	started         bool
	stopping        bool
	stopped         bool
	drainPending    bool
	lastShutdownRep *ShutdownReport
	lastShutdownErr error

	entries         map[Key]*keyEntry
	readyQueue      []Key
	delayed         delayedHeap
	delayedSeq      uint64
	dependents      map[Key]map[Key]struct{} // prerequisiteKey -> waitingKeys
	retiredGlobal   map[Key][]string         // retained across key eviction inside bounded ring
	retiredOrder    []Key
	retryTimestamps []time.Time

	activeWorkers    int
	drainedCount     int
	nextAttemptID    atomic.Uint64
	nextFencingToken atomic.Uint64
	stats            engineCounters

	timerWakeCh  chan struct{}
	engineCtx    context.Context
	engineCancel context.CancelFunc
	workersDone  chan struct{}
	workersWg    sync.WaitGroup
	bgWg         sync.WaitGroup

	sourcesMu    sync.RWMutex
	sources      map[string]Source
	sourceStatus map[string]SourceStatus
}

// NewEngine validates cfg and constructs a new Engine without starting any goroutines or timers.
func NewEngine(cfg Config) (*Engine, error) {
	if err := normalizeAndValidateConfig(&cfg); err != nil {
		return nil, err
	}
	e := &Engine{
		cfg:           cfg,
		entries:       make(map[Key]*keyEntry),
		dependents:    make(map[Key]map[Key]struct{}),
		retiredGlobal: make(map[Key][]string),
		timerWakeCh:   make(chan struct{}, 1),
		workersDone:   make(chan struct{}),
		sources:       make(map[string]Source),
		sourceStatus:  make(map[string]SourceStatus),
	}
	e.cond = sync.NewCond(&e.mu)
	heap.Init(&e.delayed)

	if mc, ok := cfg.Clock.(*ManualClock); ok {
		mc.subscribe(func(_ time.Time) {
			e.StepTimers()
		})
	}
	return e, nil
}

func (e *Engine) now() time.Time {
	return e.cfg.Clock.Now().UTC()
}

// Start launches the Engine's worker pool, delayed timer coordinator, optional periodic resync
// loop, and any registered ChangeSources. Importing or constructing an Engine starts nothing
// until Start is called explicitly.
func (e *Engine) Start(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	e.mu.Lock()
	if e.stopped || e.stopping {
		e.mu.Unlock()
		return ErrEngineStopped
	}
	if e.started {
		e.mu.Unlock()
		return ErrAlreadyStarted
	}
	e.started = true
	e.engineCtx, e.engineCancel = context.WithCancel(ctx)
	engCtx := e.engineCtx
	e.mu.Unlock()

	// Watch parent context cancellation
	e.bgWg.Add(1)
	go func() {
		defer e.bgWg.Done()
		select {
		case <-ctx.Done():
			e.mu.Lock()
			if !e.stopping && !e.stopped {
				e.cond.Broadcast()
			}
			e.mu.Unlock()
		case <-engCtx.Done():
		}
	}()

	// Start delayed timer coordinator loop
	e.bgWg.Add(1)
	go func() {
		defer e.bgWg.Done()
		e.timerCoordinatorLoop(engCtx)
	}()

	// Start periodic drift-detection resynchronization loop if configured
	if e.cfg.Resync.Interval > 0 && e.cfg.Resync.Enumerator != nil {
		e.bgWg.Add(1)
		go func() {
			defer e.bgWg.Done()
			e.periodicResyncLoop(engCtx)
		}()
	}

	// Start registered change sources
	e.sourcesMu.RLock()
	srcs := make([]Source, 0, len(e.sources))
	for _, s := range e.sources {
		srcs = append(srcs, s)
	}
	e.sourcesMu.RUnlock()
	for _, s := range srcs {
		e.startSourceWatcher(engCtx, s)
	}

	// Start bounded worker pool
	for i := 0; i < e.cfg.MaxWorkers; i++ {
		e.workersWg.Add(1)
		go func() {
			defer e.workersWg.Done()
			e.workerLoop(engCtx)
		}()
	}

	go func() {
		e.workersWg.Wait()
		close(e.workersDone)
	}()

	return nil
}

// Shutdown stops the Engine using Config.ShutdownPolicy.
func (e *Engine) Shutdown(ctx context.Context) (*ShutdownReport, error) {
	return e.ShutdownWithPolicy(ctx, e.cfg.ShutdownPolicy)
}

// ShutdownWithPolicy stops the Engine using the specified ShutdownPolicy, waiting up to
// ctx.Done() for active work to finish and reporting any stuck uncooperative keys honestly.
func (e *Engine) ShutdownWithPolicy(ctx context.Context, policy ShutdownPolicy) (*ShutdownReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if policy == "" {
		policy = e.cfg.ShutdownPolicy
	}
	start := e.now()

	e.mu.Lock()
	if e.stopped {
		rep := e.lastShutdownRep
		err := e.lastShutdownErr
		e.mu.Unlock()
		return rep, err
	}
	wasStarted := e.started
	e.stopping = true

	var canceledPending, canceledDelayed int
	// Always cancel delayed timers during shutdown
	canceledDelayed = len(e.delayed)
	for _, it := range e.delayed {
		if ent, ok := e.entries[it.key]; ok && ent.inDelayed {
			ent.inDelayed = false
			ent.delayedDueAt = time.Time{}
			ent.timerEpoch++
			if !ent.active {
				ent.phase = PhaseCanceled
			}
		}
	}
	e.delayed = nil

	switch policy {
	case ShutdownDrainPending:
		e.drainPending = true
	case ShutdownDrainActive:
		e.drainPending = false
		canceledPending = len(e.readyQueue)
		for _, k := range e.readyQueue {
			if ent, ok := e.entries[k]; ok {
				ent.inReady = false
				ent.dirty = false
				if !ent.active {
					ent.phase = PhaseCanceled
				}
				e.notifyWaitersLocked(ent, AttemptSummary{
					Key:       k,
					Outcome:   OutcomeCanceled,
					Phase:     PhaseCanceled,
					ErrorText: ErrEngineShuttingDown.Error(),
				})
			}
		}
		e.readyQueue = nil
	default: // ShutdownCancelInFlight
		e.drainPending = false
		canceledPending = len(e.readyQueue)
		for _, k := range e.readyQueue {
			if ent, ok := e.entries[k]; ok {
				ent.inReady = false
				ent.dirty = false
				if !ent.active {
					ent.phase = PhaseCanceled
				}
				e.notifyWaitersLocked(ent, AttemptSummary{
					Key:       k,
					Outcome:   OutcomeCanceled,
					Phase:     PhaseCanceled,
					ErrorText: ErrEngineShuttingDown.Error(),
				})
			}
		}
		e.readyQueue = nil
		now := e.now()
		for _, ent := range e.entries {
			if ent.active && ent.activeCancel != nil {
				if ent.cancelRequestedAt.IsZero() {
					ent.cancelRequestedAt = now
				}
				ent.activeCancel()
			}
		}
	}

	e.cond.Broadcast()
	e.wakeTimerCoordinator()
	e.mu.Unlock()

	if !wasStarted {
		e.mu.Lock()
		e.stopped = true
		_ = e.cfg.EffectLedger.Close()
		rep := &ShutdownReport{
			Policy:           policy,
			CompletedCleanly: true,
			CanceledPending:  canceledPending,
			CanceledDelayed:  canceledDelayed,
			Duration:         e.now().Sub(start),
		}
		e.lastShutdownRep = rep
		e.mu.Unlock()
		return rep, nil
	}

	// Wait for workers to finish or caller's shutdown context to expire
	var timedOut bool
	select {
	case <-e.workersDone:
		timedOut = false
	case <-ctx.Done():
		timedOut = true
	}

	e.mu.Lock()
	if timedOut {
		// Cancel any remaining ready work and cancel all active attempts
		if len(e.readyQueue) > 0 {
			canceledPending += len(e.readyQueue)
			for _, k := range e.readyQueue {
				if ent, ok := e.entries[k]; ok {
					ent.inReady = false
					ent.dirty = false
					if !ent.active {
						ent.phase = PhaseCanceled
					}
				}
			}
			e.readyQueue = nil
		}
		e.drainPending = false
		now := e.now()
		for _, ent := range e.entries {
			if ent.active && ent.activeCancel != nil {
				if ent.cancelRequestedAt.IsZero() {
					ent.cancelRequestedAt = now
				}
				ent.activeCancel()
			}
		}
		e.cond.Broadcast()
	}
	if e.engineCancel != nil {
		e.engineCancel()
	}
	e.cond.Broadcast()
	e.wakeTimerCoordinator()
	e.mu.Unlock()

	if timedOut {
		// Give cooperative goroutines a tiny yield to react to cancellation
		select {
		case <-e.workersDone:
			timedOut = false
		case <-time.After(5 * time.Millisecond):
		}
	}

	e.mu.Lock()
	var stuckKeys []Key
	for k, ent := range e.entries {
		if ent.active {
			stuckKeys = append(stuckKeys, k)
		}
	}
	sort.Slice(stuckKeys, func(i, j int) bool {
		return stuckKeys[i].String() < stuckKeys[j].String()
	})

	drained := e.drainedCount
	e.stopped = true
	if len(stuckKeys) == 0 {
		_ = e.cfg.EffectLedger.Close()
	}

	rep := &ShutdownReport{
		Policy:           policy,
		CompletedCleanly: len(stuckKeys) == 0 && !timedOut,
		DrainedAttempts:  drained,
		CanceledPending:  canceledPending,
		CanceledDelayed:  canceledDelayed,
		InFlightAtExit:   len(stuckKeys),
		StuckKeys:        stuckKeys,
		Duration:         e.now().Sub(start),
	}
	var retErr error
	if len(stuckKeys) > 0 || timedOut {
		cause := ctx.Err()
		if cause == nil {
			cause = ErrShutdownTimeout
		}
		retErr = &ShutdownTimeoutError{
			Cause:     cause,
			StuckKeys: stuckKeys,
		}
	}
	e.lastShutdownRep = rep
	e.lastShutdownErr = retErr
	e.mu.Unlock()

	if !timedOut {
		e.bgWg.Wait()
	}
	return rep, retErr
}

func (e *Engine) isIncarnationRetiredForKey(key Key, incA, incB string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	if ent, ok := e.entries[key]; ok {
		if ent.isIncarnationRetired(incA) || ent.isIncarnationRetired(incB) {
			return true
		}
	}
	for _, r := range e.retiredGlobal[key] {
		if (incA != "" && r == incA) || (incB != "" && r == incB) {
			return true
		}
	}
	return false
}

func (e *Engine) recordGlobalRetiredIncarnationLocked(key Key, inc string) {
	inc = strings.TrimSpace(inc)
	if inc == "" {
		return
	}
	list := e.retiredGlobal[key]
	for _, existing := range list {
		if existing == inc {
			return
		}
	}
	if _, exists := e.retiredGlobal[key]; !exists {
		e.retiredOrder = append(e.retiredOrder, key)
	}
	list = append(list, inc)
	if len(list) > 16 {
		list = list[len(list)-16:]
	}
	e.retiredGlobal[key] = list
	for len(e.retiredOrder) > e.cfg.MaxTrackedKeys {
		oldest := e.retiredOrder[0]
		e.retiredOrder = e.retiredOrder[1:]
		delete(e.retiredGlobal, oldest)
	}
}

// RetireIncarnation explicitly retires a resource incarnation so any active attempt or
// delayed timer for that incarnation is fenced and cannot mutate or revive the resource.
func (e *Engine) RetireIncarnation(key Key, incarnation string) error {
	if err := key.Valid(); err != nil {
		return err
	}
	inc := strings.TrimSpace(incarnation)
	if inc == "" {
		return fmt.Errorf("%w: incarnation to retire must not be empty", ErrInvalidKey)
	}

	e.mu.Lock()
	defer e.mu.Unlock()

	e.recordGlobalRetiredIncarnationLocked(key, inc)
	if ent, ok := e.entries[key]; ok {
		ent.retireIncarnation(inc)
		if ent.incarnation == inc {
			ent.timerEpoch++
			if ent.inDelayed {
				ent.inDelayed = false
				ent.delayedDueAt = time.Time{}
			}
			if ent.active && ent.activeCancel != nil {
				ent.cancelRequestedAt = e.now()
				ent.activeCancel()
			}
		}
	}
	return nil
}

// CancelKey cancels any pending, delayed, or active work for key.
func (e *Engine) CancelKey(key Key, reason string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()

	ent, ok := e.entries[key]
	if !ok {
		return false
	}
	now := e.now()
	ent.timerEpoch++
	ent.dirty = false
	if ent.inDelayed {
		ent.inDelayed = false
		ent.delayedDueAt = time.Time{}
	}
	if ent.inReady {
		ent.inReady = false
		filtered := e.readyQueue[:0]
		for _, k := range e.readyQueue {
			if k != key {
				filtered = append(filtered, k)
			}
		}
		e.readyQueue = filtered
	}
	if ent.active && ent.activeCancel != nil {
		if ent.cancelRequestedAt.IsZero() {
			ent.cancelRequestedAt = now
		}
		ent.activeCancel()
	} else {
		prev := ent.phase
		ent.phase = PhaseCanceled
		ent.lastOutcome = OutcomeCanceled
		ent.lastNote = sanitizeDiagnostic(reason, e.cfg.MaxDiagnosticBytes)
		ent.updatedAt = now
		e.emitPhaseTransitionAsync(key, prev, PhaseCanceled, reason, now)
	}
	e.notifyWaitersLocked(ent, AttemptSummary{
		Key:       key,
		Outcome:   OutcomeCanceled,
		Phase:     PhaseCanceled,
		ErrorText: sanitizeDiagnostic(reason, e.cfg.MaxDiagnosticBytes),
	})
	e.cond.Broadcast()
	return true
}

// ForgetKey removes idle/converged/canceled key metadata from the Engine.
// It returns false if the key is currently active or in PhaseUncertain.
func (e *Engine) ForgetKey(key Key) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	ent, ok := e.entries[key]
	if !ok {
		return false
	}
	if ent.active || ent.phase == PhaseUncertain {
		return false
	}
	ent.timerEpoch++
	if ent.inReady {
		filtered := e.readyQueue[:0]
		for _, k := range e.readyQueue {
			if k != key {
				filtered = append(filtered, k)
			}
		}
		e.readyQueue = filtered
	}
	e.clearPrerequisiteWaitLocked(ent)
	_ = e.cfg.EffectLedger.DeleteKey(context.Background(), key)
	delete(e.entries, key)
	e.cond.Broadcast()
	return true
}

// Trigger requests an assessment of current desired and observed state for key.
// Redundant triggers for the same key are coalesced while preserving the obligation
// to observe the latest state after any active attempt completes.
func (e *Engine) Trigger(ctx context.Context, key Key, opts ...TriggerOption) (TriggerReceipt, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return TriggerReceipt{Key: key}, err
	}
	if err := key.Valid(); err != nil {
		return TriggerReceipt{Key: key}, err
	}

	var tOpts TriggerOptions
	for _, fn := range opts {
		if fn != nil {
			fn(&tOpts)
		}
	}
	if tOpts.Reason == "" {
		tOpts.Reason = "manual_trigger"
	}
	if tOpts.Source == "" {
		tOpts.Source = "api"
	}

	e.mu.Lock()
	if e.stopped {
		e.mu.Unlock()
		return TriggerReceipt{Key: key}, ErrEngineStopped
	}
	if e.stopping {
		e.mu.Unlock()
		return TriggerReceipt{Key: key}, ErrEngineShuttingDown
	}

	now := e.now()

	// Check if incarnation was already retired globally
	if tOpts.Incarnation != "" {
		for _, r := range e.retiredGlobal[key] {
			if r == tOpts.Incarnation {
				e.stats.triggersRejected++
				e.mu.Unlock()
				err := fmt.Errorf("%w: incarnation %q for key %q is retired", ErrIncarnationMismatch, tOpts.Incarnation, key.String())
				e.invokeHookSafely("OnAdmissionRejected", key, func() {
					if e.cfg.Hooks.OnAdmissionRejected != nil {
						e.cfg.Hooks.OnAdmissionRejected(key, err)
					}
				})
				return TriggerReceipt{Key: key}, err
			}
		}
	}

	ent, exists := e.entries[key]
	if !exists {
		if err := e.ensureKeyCapacityLocked(ctx, key, now); err != nil {
			e.stats.triggersRejected++
			e.mu.Unlock()
			e.invokeHookSafely("OnAdmissionRejected", key, func() {
				if e.cfg.Hooks.OnAdmissionRejected != nil {
					e.cfg.Hooks.OnAdmissionRejected(key, err)
				}
			})
			return TriggerReceipt{Key: key}, err
		}
		ent = &keyEntry{
			key:       key,
			phase:     PhaseIdle,
			updatedAt: now,
		}
		e.entries[key] = ent
	} else if tOpts.Incarnation != "" && ent.isIncarnationRetired(tOpts.Incarnation) {
		e.stats.triggersRejected++
		e.mu.Unlock()
		err := fmt.Errorf("%w: incarnation %q for key %q is retired", ErrIncarnationMismatch, tOpts.Incarnation, key.String())
		e.invokeHookSafely("OnAdmissionRejected", key, func() {
			if e.cfg.Hooks.OnAdmissionRejected != nil {
				e.cfg.Hooks.OnAdmissionRejected(key, err)
			}
		})
		return TriggerReceipt{Key: key}, err
	}

	incarnationChanged := false
	if tOpts.Incarnation != "" && tOpts.Incarnation != ent.incarnation {
		if ent.incarnation != "" {
			ent.retireIncarnation(ent.incarnation)
			e.recordGlobalRetiredIncarnationLocked(key, ent.incarnation)
			incarnationChanged = true
		}
		ent.incarnation = tOpts.Incarnation
		if incarnationChanged {
			// New incarnation at the same key resets prior incarnation's failure and uncertainty state
			ent.revisionAttempts = 0
			ent.consecutiveFailures = 0
			ent.lastError = ""
			ent.uncertainEffect = nil
			_ = e.cfg.EffectLedger.DeleteKey(context.Background(), key)
			ent.timerEpoch++
			if ent.inDelayed {
				ent.inDelayed = false
				ent.delayedDueAt = time.Time{}
			}
			if ent.active && ent.activeCancel != nil {
				if ent.cancelRequestedAt.IsZero() {
					ent.cancelRequestedAt = now
				}
				ent.activeCancel()
			}
		}
	}

	revisionChanged := false
	if tOpts.DesiredRevision != "" && tOpts.DesiredRevision != ent.desiredRevision {
		revisionChanged = true
		ent.desiredRevision = tOpts.DesiredRevision
		ent.revisionAttempts = 0
		ent.consecutiveFailures = 0
		ent.lastError = ""
	}

	if tOpts.ResetBackoff {
		ent.consecutiveFailures = 0
		ent.revisionAttempts = 0
		ent.lastError = ""
	}

	ent.totalTriggers++
	ent.pendingReason = tOpts.Reason
	ent.pendingSource = tOpts.Source
	ent.updatedAt = now
	e.stats.triggersAccepted++

	// Case 1: Key has an active in-flight attempt.
	// Coalesce into the dirty flag so completion is guaranteed to schedule another assessment.
	if ent.active {
		ent.dirty = true
		if tOpts.ResetBackoff || revisionChanged || incarnationChanged {
			ent.dirtyForceReset = true
		}
		ent.coalescedCurrent++
		ent.totalCoalesced++
		e.stats.triggersCoalesced++
		receipt := TriggerReceipt{
			Key:            key,
			Accepted:       true,
			Coalesced:      true,
			ActiveInFlight: true,
			Phase:          ent.phase,
		}
		e.mu.Unlock()
		e.emitTriggerHook(key, tOpts, true, now)
		return receipt, nil
	}

	// Case 2: Key is already queued in readyQueue.
	if ent.inReady {
		ent.coalescedCurrent++
		ent.totalCoalesced++
		e.stats.triggersCoalesced++
		receipt := TriggerReceipt{
			Key:         key,
			Accepted:    true,
			Coalesced:   true,
			QueuedReady: true,
			Phase:       ent.phase,
		}
		e.mu.Unlock()
		e.emitTriggerHook(key, tOpts, true, now)
		return receipt, nil
	}

	// Case 3: Key is in a terminal revision failure state (PhaseFailedPermanent or PhaseExhausted)
	// and neither a new DesiredRevision, a new Incarnation, nor ResetBackoff was supplied.
	if (ent.phase == PhaseFailedPermanent || ent.phase == PhaseExhausted) &&
		!revisionChanged && !incarnationChanged && !tOpts.ResetBackoff {
		receipt := TriggerReceipt{
			Key:                          key,
			Accepted:                     true,
			SuppressedByTerminalRevision: true,
			Phase:                        ent.phase,
		}
		e.mu.Unlock()
		e.emitTriggerHook(key, tOpts, true, now)
		return receipt, nil
	}

	// Case 4: Key is currently in the delayed timer heap.
	if ent.inDelayed {
		// If the key is backing off from a transient failure and the trigger does not supply a new
		// revision, incarnation, or ResetBackoff, coalesce into the existing backoff timer so
		// external notification bursts cannot defeat failure backoff.
		if ent.delayedKind == delayKindRetryBackoff && !revisionChanged && !incarnationChanged && !tOpts.ResetBackoff {
			ent.dirty = true
			ent.coalescedCurrent++
			ent.totalCoalesced++
			e.stats.triggersCoalesced++
			receipt := TriggerReceipt{
				Key:              key,
				Accepted:         true,
				Coalesced:        true,
				ScheduledDelayed: true,
				Phase:            ent.phase,
				ScheduledFor:     ent.delayedDueAt,
			}
			e.mu.Unlock()
			e.emitTriggerHook(key, tOpts, true, now)
			return receipt, nil
		}

		// For deliberate rechecks, blocked prerequisites, or explicit resets, promote if the
		// new trigger wants an earlier assessment.
		targetDue := now.Add(tOpts.Delay)
		if !targetDue.Before(ent.delayedDueAt) {
			ent.coalescedCurrent++
			ent.totalCoalesced++
			e.stats.triggersCoalesced++
			receipt := TriggerReceipt{
				Key:              key,
				Accepted:         true,
				Coalesced:        true,
				ScheduledDelayed: true,
				Phase:            ent.phase,
				ScheduledFor:     ent.delayedDueAt,
			}
			e.mu.Unlock()
			e.emitTriggerHook(key, tOpts, true, now)
			return receipt, nil
		}
		// Supersede the existing delayed timer
		ent.timerEpoch++
		ent.inDelayed = false
		ent.delayedDueAt = time.Time{}
	}

	// Case 5: Schedule delayed if tOpts.Delay > 0, or enqueue into readyQueue.
	if tOpts.Delay > 0 {
		due := now.Add(tOpts.Delay)
		if err := e.scheduleDelayedLocked(ctx, ent, due, delayKindTriggerDelay, now); err != nil {
			e.stats.triggersRejected++
			e.mu.Unlock()
			e.invokeHookSafely("OnAdmissionRejected", key, func() {
				if e.cfg.Hooks.OnAdmissionRejected != nil {
					e.cfg.Hooks.OnAdmissionRejected(key, err)
				}
			})
			return TriggerReceipt{Key: key}, err
		}
		receipt := TriggerReceipt{
			Key:              key,
			Accepted:         true,
			ScheduledDelayed: true,
			Phase:            ent.phase,
			ScheduledFor:     due,
		}
		e.mu.Unlock()
		e.emitTriggerHook(key, tOpts, false, now)
		return receipt, nil
	}

	if err := e.enqueueReadyLocked(ctx, ent, now); err != nil {
		e.stats.triggersRejected++
		e.mu.Unlock()
		e.invokeHookSafely("OnAdmissionRejected", key, func() {
			if e.cfg.Hooks.OnAdmissionRejected != nil {
				e.cfg.Hooks.OnAdmissionRejected(key, err)
			}
		})
		return TriggerReceipt{Key: key}, err
	}

	receipt := TriggerReceipt{
		Key:         key,
		Accepted:    true,
		QueuedReady: true,
		Phase:       ent.phase,
	}
	e.mu.Unlock()
	e.emitTriggerHook(key, tOpts, false, now)
	return receipt, nil
}

// ReconcileSync triggers an assessment for key and waits until an attempt that started
// after (or in response to) this call completes, or until ctx expires.
func (e *Engine) ReconcileSync(ctx context.Context, key Key, opts ...TriggerOption) (AttemptSummary, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := key.Valid(); err != nil {
		return AttemptSummary{}, err
	}

	waitCh := make(chan AttemptSummary, 1)
	e.mu.Lock()
	if e.stopped {
		e.mu.Unlock()
		return AttemptSummary{}, ErrEngineStopped
	}
	if e.stopping {
		e.mu.Unlock()
		return AttemptSummary{}, ErrEngineShuttingDown
	}
	now := e.now()
	ent, exists := e.entries[key]
	if !exists {
		if err := e.ensureKeyCapacityLocked(ctx, key, now); err != nil {
			e.mu.Unlock()
			return AttemptSummary{}, err
		}
		ent = &keyEntry{
			key:       key,
			phase:     PhaseIdle,
			updatedAt: now,
		}
		e.entries[key] = ent
	}
	ent.waiters = append(ent.waiters, waitCh)
	e.mu.Unlock()

	if _, err := e.Trigger(ctx, key, opts...); err != nil {
		e.removeWaiter(key, waitCh)
		return AttemptSummary{}, err
	}

	select {
	case sum := <-waitCh:
		return sum, nil
	case <-ctx.Done():
		e.removeWaiter(key, waitCh)
		return AttemptSummary{}, ctx.Err()
	}
}

func (e *Engine) removeWaiter(key Key, target chan AttemptSummary) {
	e.mu.Lock()
	defer e.mu.Unlock()
	ent, ok := e.entries[key]
	if !ok {
		return
	}
	filtered := ent.waiters[:0]
	for _, ch := range ent.waiters {
		if ch != target {
			filtered = append(filtered, ch)
		}
	}
	ent.waiters = filtered
}

func (e *Engine) notifyWaitersLocked(ent *keyEntry, sum AttemptSummary) {
	if len(ent.waiters) == 0 {
		return
	}
	for _, ch := range ent.waiters {
		select {
		case ch <- sum:
		default:
		}
	}
	ent.waiters = nil
}

// ResetFailureState clears permanent failure or retry exhaustion for key and immediately
// schedules a fresh reconciliation assessment.
func (e *Engine) ResetFailureState(ctx context.Context, key Key, opts ...TriggerOption) error {
	allOpts := make([]TriggerOption, 0, len(opts)+2)
	allOpts = append(allOpts, WithResetBackoff(true), WithReason("operator_reset_failure"))
	allOpts = append(allOpts, opts...)
	_, err := e.Trigger(ctx, key, allOpts...)
	return err
}

// ResolveUncertainEffect resolves an uncertain external side effect for key outside an attempt
// (for example, from an operator CLI or administrative inspection endpoint) and triggers a
// follow-up reconciliation assessment.
func (e *Engine) ResolveUncertainEffect(
	ctx context.Context,
	key Key,
	resolution EffectResolution,
	externalRef string,
	metadata map[string]string,
	note string,
) error {
	if err := key.Valid(); err != nil {
		return err
	}
	if resolution != ResolutionConfirmedApplied && resolution != ResolutionConfirmedAbsent {
		return fmt.Errorf("%w: resolution must be confirmed_applied or confirmed_absent", ErrInvalidConfig)
	}

	e.mu.Lock()
	rec, ok := e.cfg.EffectLedger.GetActiveOrUncertain(key)
	if !ok {
		if ent, exists := e.entries[key]; exists && ent.uncertainEffect != nil {
			rec = ent.uncertainEffect.Clone()
			ok = true
		}
	}
	if !ok {
		e.mu.Unlock()
		return ErrKeyNotFound
	}

	if resolution == ResolutionConfirmedApplied {
		rec.Status = EffectStatusResolvedConfirmed
		rec.ExternalRef = strings.TrimSpace(externalRef)
	} else {
		rec.Status = EffectStatusResolvedAbsent
	}
	if len(metadata) > 0 {
		if rec.Metadata == nil {
			rec.Metadata = make(map[string]string, len(metadata))
		}
		for k, v := range metadata {
			rec.Metadata[k] = v
		}
	}
	rec.ResolutionNote = sanitizeDiagnostic(note, e.cfg.MaxDiagnosticBytes)
	rec.UpdatedAt = e.now()
	if err := e.cfg.EffectLedger.RecordUpdate(ctx, rec); err != nil {
		e.mu.Unlock()
		return err
	}

	if ent, exists := e.entries[key]; exists {
		ent.uncertainEffect = nil
		if ent.phase == PhaseUncertain {
			ent.phase = PhaseIdle
		}
	}
	e.mu.Unlock()

	_, err := e.Trigger(ctx, key, WithReason("uncertain_effect_resolved"), WithResetBackoff(true))
	return err
}

// NotifyPrerequisiteReady retriggers all keys that registered a blocked dependency on
// prerequisiteKey via Attempt.WaitOnPrerequisite or ResultOption WithWaitOnKey.
func (e *Engine) NotifyPrerequisiteReady(ctx context.Context, prerequisiteKey Key) (int, error) {
	if err := prerequisiteKey.Valid(); err != nil {
		return 0, err
	}
	e.mu.Lock()
	waitSet := e.dependents[prerequisiteKey]
	if len(waitSet) == 0 {
		e.mu.Unlock()
		return 0, nil
	}
	keys := make([]Key, 0, len(waitSet))
	for k := range waitSet {
		keys = append(keys, k)
	}
	delete(e.dependents, prerequisiteKey)
	e.mu.Unlock()

	sort.Slice(keys, func(i, j int) bool {
		return keys[i].String() < keys[j].String()
	})

	triggered := 0
	for _, k := range keys {
		if _, err := e.Trigger(ctx, k,
			WithReason("prerequisite_ready:"+prerequisiteKey.String()),
			WithSource("prerequisite_tracker"),
		); err == nil {
			triggered++
		}
	}
	return triggered, nil
}

func (e *Engine) ensureKeyCapacityLocked(ctx context.Context, incoming Key, now time.Time) error {
	for len(e.entries) >= e.cfg.MaxTrackedKeys {
		// 1. Always evict expired idle keys if IdleKeyTTL > 0
		if e.cfg.IdleKeyTTL > 0 {
			if e.evictIdleKeysLocked(now, false, 1) > 0 {
				continue
			}
		}
		// 2. If OverloadEvictIdle (or idle count exceeds MaxIdleKeys), evict oldest idle key regardless of TTL
		if e.cfg.OverloadPolicy == OverloadEvictIdle || e.countIdleKeysLocked() > e.cfg.MaxIdleKeys {
			if e.evictIdleKeysLocked(now, true, 1) > 0 {
				continue
			}
		}
		// 3. If OverloadBlock, wait until capacity frees or ctx expires
		if e.cfg.OverloadPolicy == OverloadBlock {
			if err := e.waitWithContextLocked(ctx); err != nil {
				return err
			}
			now = e.now()
			if _, exists := e.entries[incoming]; exists {
				return nil
			}
			continue
		}
		return fmt.Errorf("%w (max=%d)", ErrMaxKeysExceeded, e.cfg.MaxTrackedKeys)
	}
	return nil
}

func (e *Engine) countIdleKeysLocked() int {
	n := 0
	for _, ent := range e.entries {
		if ent.isEvictableIdle() {
			n++
		}
	}
	return n
}

func (e *Engine) evictIdleKeysLocked(now time.Time, ignoreTTL bool, needed int) int {
	if needed <= 0 {
		needed = 1
	}
	if needed == 1 {
		var bestKey Key
		var bestTime time.Time
		var bestAbsent bool
		found := false
		for k, ent := range e.entries {
			if !ent.isEvictableIdle() {
				continue
			}
			if !ignoreTTL && e.cfg.IdleKeyTTL > 0 {
				if now.Sub(ent.updatedAt) < e.cfg.IdleKeyTTL && ent.phase != PhaseConvergedAbsent {
					continue
				}
			}
			absent := ent.phase == PhaseConvergedAbsent
			if !found ||
				(absent && !bestAbsent) ||
				(absent == bestAbsent && ent.updatedAt.Before(bestTime)) ||
				(absent == bestAbsent && ent.updatedAt.Equal(bestTime) && k.String() < bestKey.String()) {
				bestKey = k
				bestTime = ent.updatedAt
				bestAbsent = absent
				found = true
			}
		}
		if !found {
			return 0
		}
		if ent, ok := e.entries[bestKey]; ok && ent.isEvictableIdle() {
			if ent.incarnation != "" {
				e.recordGlobalRetiredIncarnationLocked(bestKey, ent.incarnation)
			}
			for _, ri := range ent.retiredIncarnations {
				e.recordGlobalRetiredIncarnationLocked(bestKey, ri)
			}
			e.clearPrerequisiteWaitLocked(ent)
			delete(e.entries, bestKey)
			e.stats.idleKeysEvicted++
			e.cond.Broadcast()
			return 1
		}
		return 0
	}
	type candidate struct {
		key       Key
		updatedAt time.Time
		absent    bool
	}
	var cands []candidate
	for k, ent := range e.entries {
		if !ent.isEvictableIdle() {
			continue
		}
		if !ignoreTTL && e.cfg.IdleKeyTTL > 0 {
			if now.Sub(ent.updatedAt) < e.cfg.IdleKeyTTL && ent.phase != PhaseConvergedAbsent {
				continue
			}
		}
		cands = append(cands, candidate{
			key:       k,
			updatedAt: ent.updatedAt,
			absent:    ent.phase == PhaseConvergedAbsent,
		})
	}
	if len(cands) == 0 {
		return 0
	}
	// Evict ConvergedAbsent first, then oldest updatedAt (LRU)
	sort.Slice(cands, func(i, j int) bool {
		if cands[i].absent != cands[j].absent {
			return cands[i].absent
		}
		if cands[i].updatedAt.Equal(cands[j].updatedAt) {
			return cands[i].key.String() < cands[j].key.String()
		}
		return cands[i].updatedAt.Before(cands[j].updatedAt)
	})

	evicted := 0
	for _, c := range cands {
		if evicted >= needed {
			break
		}
		if ent, ok := e.entries[c.key]; ok && ent.isEvictableIdle() {
			if ent.incarnation != "" {
				e.recordGlobalRetiredIncarnationLocked(c.key, ent.incarnation)
			}
			for _, ri := range ent.retiredIncarnations {
				e.recordGlobalRetiredIncarnationLocked(c.key, ri)
			}
			e.clearPrerequisiteWaitLocked(ent)
			delete(e.entries, c.key)
			e.stats.idleKeysEvicted++
			evicted++
		}
	}
	if evicted > 0 {
		e.cond.Broadcast()
	}
	return evicted
}

func (e *Engine) waitWithContextLocked(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	done := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			e.mu.Lock()
			e.cond.Broadcast()
			e.mu.Unlock()
		case <-done:
		}
	}()
	e.cond.Wait()
	close(done)
	if e.stopped {
		return ErrEngineStopped
	}
	if e.stopping {
		return ErrEngineShuttingDown
	}
	return ctx.Err()
}

func (e *Engine) enqueueReadyLocked(ctx context.Context, ent *keyEntry, now time.Time) error {
	if ent.inReady {
		return nil
	}
	for len(e.readyQueue) >= e.cfg.MaxPendingQueue {
		if e.cfg.OverloadPolicy == OverloadBlock && ctx != nil {
			if err := e.waitWithContextLocked(ctx); err != nil {
				return err
			}
			if ent.inReady || ent.active {
				return nil
			}
			continue
		}
		return fmt.Errorf("%w: ready queue depth %d reached max %d", ErrQueueFull, len(e.readyQueue), e.cfg.MaxPendingQueue)
	}
	prevPhase := ent.phase
	ent.inReady = true
	ent.inDelayed = false
	ent.delayedDueAt = time.Time{}
	ent.lastEnqueuedAt = now
	ent.phase = PhasePending
	ent.updatedAt = now
	e.readyQueue = append(e.readyQueue, ent.key)
	e.cond.Signal()
	if prevPhase != PhasePending {
		e.emitPhaseTransitionAsync(ent.key, prevPhase, PhasePending, ent.pendingReason, now)
	}
	return nil
}

func (e *Engine) scheduleDelayedLocked(ctx context.Context, ent *keyEntry, dueAt time.Time, kind delayKind, now time.Time) error {
	for len(e.delayed) >= e.cfg.MaxDelayedQueue {
		if e.cfg.OverloadPolicy == OverloadBlock && ctx != nil {
			if err := e.waitWithContextLocked(ctx); err != nil {
				return err
			}
			continue
		}
		return fmt.Errorf("%w: delayed queue depth %d reached max %d", ErrQueueFull, len(e.delayed), e.cfg.MaxDelayedQueue)
	}

	prevPhase := ent.phase
	ent.timerEpoch++
	ent.inDelayed = true
	ent.delayedDueAt = dueAt
	ent.delayedKind = kind
	switch kind {
	case delayKindRetryBackoff:
		ent.phase = PhaseRetrying
	case delayKindBlocked:
		ent.phase = PhaseBlocked
	case delayKindUncertain:
		ent.phase = PhaseUncertain
	default:
		ent.phase = PhaseDelayed
	}
	ent.updatedAt = now

	e.delayedSeq++
	heap.Push(&e.delayed, &delayedItem{
		key:         ent.key,
		dueAt:       dueAt,
		timerEpoch:  ent.timerEpoch,
		incarnation: ent.incarnation,
		kind:        kind,
		seq:         e.delayedSeq,
	})
	e.wakeTimerCoordinator()
	if prevPhase != ent.phase {
		e.emitPhaseTransitionAsync(ent.key, prevPhase, ent.phase, string(kind), now)
	}
	return nil
}

func (e *Engine) wakeTimerCoordinator() {
	select {
	case e.timerWakeCh <- struct{}{}:
	default:
	}
}

// StepTimers promotes any delayed work whose scheduled dueAt <= Clock.Now() into the ready queue
// and evicts expired idle keys. When using ManualClock, Advance automatically invokes StepTimers.
func (e *Engine) StepTimers() int {
	e.mu.Lock()
	promoted := e.promoteDueTimersLocked(e.now())
	e.mu.Unlock()
	return promoted
}

func (e *Engine) promoteDueTimersLocked(now time.Time) int {
	if e.stopping || e.stopped {
		return 0
	}
	promoted := 0
	for len(e.delayed) > 0 {
		top := e.delayed[0]
		if top.dueAt.After(now) {
			break
		}
		it := heap.Pop(&e.delayed).(*delayedItem)
		ent, ok := e.entries[it.key]
		if !ok || !ent.inDelayed || ent.timerEpoch != it.timerEpoch {
			continue
		}
		if it.incarnation != "" && ent.isIncarnationRetired(it.incarnation) {
			ent.inDelayed = false
			ent.delayedDueAt = time.Time{}
			continue
		}
		ent.inDelayed = false
		ent.delayedDueAt = time.Time{}
		if ent.active || ent.inReady {
			ent.dirty = true
			continue
		}
		if len(e.readyQueue) < e.cfg.MaxPendingQueue {
			_ = e.enqueueReadyLocked(nil, ent, now)
			promoted++
		} else {
			// Ready queue temporarily full; reschedule briefly
			_ = e.scheduleDelayedLocked(nil, ent, now.Add(5*time.Millisecond), it.kind, now)
			break
		}
	}
	if e.cfg.IdleKeyTTL > 0 {
		e.evictIdleKeysLocked(now, false, 8)
	}
	return promoted
}

func (e *Engine) timerCoordinatorLoop(ctx context.Context) {
	var timer *time.Timer
	defer func() {
		if timer != nil {
			timer.Stop()
		}
	}()

	for {
		e.mu.Lock()
		if e.stopping || e.stopped {
			e.mu.Unlock()
			return
		}
		now := e.now()
		e.promoteDueTimersLocked(now)

		var nextWait time.Duration = 250 * time.Millisecond
		if len(e.delayed) > 0 {
			wait := e.delayed[0].dueAt.Sub(now)
			if wait <= 0 {
				wait = time.Millisecond
			}
			if wait < nextWait {
				nextWait = wait
			}
		}
		e.mu.Unlock()

		if timer == nil {
			timer = time.NewTimer(nextWait)
		} else {
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			timer.Reset(nextWait)
		}

		select {
		case <-ctx.Done():
			return
		case <-e.timerWakeCh:
		case <-timer.C:
		}
	}
}

func (e *Engine) workerLoop(engCtx context.Context) {
	for {
		e.mu.Lock()
		for len(e.readyQueue) == 0 && !(e.stopping && !e.drainPending) && !e.stopped {
			if e.stopping && e.drainPending && len(e.readyQueue) == 0 {
				break
			}
			e.cond.Wait()
		}
		if (e.stopping && (!e.drainPending || len(e.readyQueue) == 0)) || e.stopped {
			e.mu.Unlock()
			return
		}
		if len(e.readyQueue) == 0 {
			e.mu.Unlock()
			continue
		}

		// Pop head of FIFO ready queue
		key := e.readyQueue[0]
		e.readyQueue = e.readyQueue[1:]
		ent, ok := e.entries[key]
		if !ok || !ent.inReady {
			e.cond.Broadcast()
			e.mu.Unlock()
			continue
		}
		if ent.active {
			// Guard against any double activation: leave dirty=true so active attempt re-queues on exit
			ent.inReady = false
			ent.dirty = true
			e.cond.Broadcast()
			e.mu.Unlock()
			continue
		}

		now := e.now()
		prevPhase := ent.phase
		ent.inReady = false
		ent.active = true
		ent.dirty = false
		ent.dirtyForceReset = false
		ent.cancelRequestedAt = time.Time{}
		ent.phase = PhaseActive
		ent.attemptCount++
		ent.revisionAttempts++

		attemptID := e.nextAttemptID.Add(1)
		fencingToken := e.nextFencingToken.Add(1)
		ent.activeAttemptID = attemptID
		ent.fencingToken = fencingToken
		ent.activeStartedAt = now
		ent.lastAttemptStartedAt = now

		var schedDelay time.Duration
		if !ent.lastEnqueuedAt.IsZero() && now.After(ent.lastEnqueuedAt) {
			schedDelay = now.Sub(ent.lastEnqueuedAt)
		}
		ent.lastScheduleDelay = schedDelay
		e.stats.totalScheduleDelay += schedDelay
		e.stats.attemptsStarted++
		e.activeWorkers++

		baseCtx := engCtx
		if e.stopping && e.drainPending {
			baseCtx = context.Background()
		}
		var attemptCtx context.Context
		var attemptCancel context.CancelFunc
		if e.cfg.AttemptTimeout > 0 {
			ent.activeDeadline = now.Add(e.cfg.AttemptTimeout)
			attemptCtx, attemptCancel = context.WithTimeout(baseCtx, e.cfg.AttemptTimeout)
		} else {
			ent.activeDeadline = time.Time{}
			attemptCtx, attemptCancel = context.WithCancel(baseCtx)
		}
		ent.activeCancel = attemptCancel

		// Snapshot existing uncertain effect from ledger or entry
		var uncertainCopy *EffectRecord
		if uRec, hasU := e.cfg.EffectLedger.GetActiveOrUncertain(key); hasU {
			cp := uRec.Clone()
			uncertainCopy = &cp
			ent.uncertainEffect = &cp
		} else if ent.uncertainEffect != nil {
			cp := ent.uncertainEffect.Clone()
			uncertainCopy = &cp
		}

		attempt := &Attempt{
			Key:                  key,
			AttemptID:            attemptID,
			FencingToken:         fencingToken,
			AttemptNumber:        ent.attemptCount,
			RevisionAttempt:      ent.revisionAttempts,
			ConsecutiveFailures:  ent.consecutiveFailures,
			KnownIncarnation:     ent.incarnation,
			KnownDesiredRevision: ent.desiredRevision,
			LastObservedRevision: ent.observedRevision,
			TriggerReason:        ent.pendingReason,
			TriggerSource:        ent.pendingSource,
			CoalescedCount:       ent.coalescedCurrent,
			StartedAt:            now,
			engine:               e,
			ctx:                  attemptCtx,
			uncertainRec:         uncertainCopy,
		}
		ent.coalescedCurrent = 0
		e.cond.Broadcast()
		e.mu.Unlock()

		if prevPhase != PhaseActive {
			e.emitPhaseTransitionAsync(key, prevPhase, PhaseActive, attempt.TriggerReason, now)
		}
		if e.cfg.Hooks.OnAttemptStart != nil {
			e.invokeHookSafely("OnAttemptStart", key, func() {
				e.cfg.Hooks.OnAttemptStart(AttemptStartEvent{
					Key:             key,
					AttemptID:       attemptID,
					FencingToken:    fencingToken,
					AttemptNumber:   attempt.AttemptNumber,
					RevisionAttempt: attempt.RevisionAttempt,
					DesiredRevision: attempt.KnownDesiredRevision,
					Incarnation:     attempt.KnownIncarnation,
					ScheduleDelay:   schedDelay,
					StartedAt:       now,
				})
			})
		}

		// If the key has an unresolved uncertain effect and an EffectVerifier is configured,
		// run automatic pre-attempt verification before invoking the user Handler.
		e.maybeRunEffectVerifier(attemptCtx, attempt)

		// Execute user Handler inside panic-recovery boundary
		res, handlerErr, panicErr := e.executeHandlerSafely(attemptCtx, attempt)
		attemptCancel()

		// Complete attempt and transition state under coordinator lock
		e.completeAttempt(attempt, res, handlerErr, panicErr)
	}
}

func (e *Engine) maybeRunEffectVerifier(ctx context.Context, attempt *Attempt) {
	if e.cfg.EffectVerifier == nil {
		return
	}
	uRec, ok := attempt.UncertainEffect()
	if !ok {
		return
	}
	var resolution EffectResolution
	var extRef string
	var meta map[string]string
	var vErr error
	func() {
		defer func() {
			if r := recover(); r != nil {
				pErr := &PanicError{
					Key:        attempt.Key,
					Boundary:   "EffectVerifier",
					Value:      r,
					StackBrief: sanitizeDiagnostic(string(debug.Stack()), 256),
				}
				e.mu.Lock()
				e.stats.panicsRecovered++
				e.mu.Unlock()
				e.invokeHookSafely("OnPanic", attempt.Key, func() {
					if e.cfg.Hooks.OnPanic != nil {
						e.cfg.Hooks.OnPanic(pErr)
					}
				})
				vErr = pErr
			}
		}()
		resolution, extRef, meta, vErr = e.cfg.EffectVerifier(ctx, attempt.Key, uRec)
	}()
	if vErr != nil {
		return
	}
	switch resolution {
	case ResolutionConfirmedApplied:
		_ = attempt.ResolveUncertainConfirmed(extRef, meta, "verified_confirmed_by_effect_verifier")
	case ResolutionConfirmedAbsent:
		_ = attempt.ResolveUncertainAbsent("verified_absent_by_effect_verifier")
	}
}

func (e *Engine) executeHandlerSafely(ctx context.Context, attempt *Attempt) (res Result, err error, panicErr *PanicError) {
	defer func() {
		if r := recover(); r != nil {
			panicErr = &PanicError{
				Key:        attempt.Key,
				Boundary:   "HandlerFunc",
				Value:      r,
				StackBrief: sanitizeDiagnostic(string(debug.Stack()), 256),
			}
		}
	}()
	res, err = e.cfg.Handler(ctx, attempt)
	return res, err, nil
}

func (e *Engine) classifyResult(attempt *Attempt, res Result, err error, panicErr *PanicError) Result {
	// 1. Check if an in-flight EffectGuard was left uncommitted when the handler returned or panicked.
	attempt.mu.Lock()
	uncommittedGuard := attempt.inFlightGuard
	attempt.inFlightGuard = nil
	attempt.mu.Unlock()

	if uncommittedGuard != nil && !uncommittedGuard.resolved {
		cause := err
		if panicErr != nil {
			cause = panicErr
		} else if cause == nil {
			cause = attempt.ctx.Err()
		}
		_ = uncommittedGuard.FailUncertain(cause)
	}

	// If the attempt has an unresolved uncertain effect, enforce OutcomeUncertain.
	if uRec, hasUncertain := attempt.UncertainEffect(); hasUncertain {
		cause := err
		if panicErr != nil {
			cause = panicErr
		} else if cause == nil && res.Err != nil {
			cause = res.Err
		}
		return Result{
			Outcome:       OutcomeUncertain,
			UncertainOpID: uRec.OperationID,
			UncertainStep: uRec.Step,
			Reason:        uRec.ErrorText,
			Err:           cause,
		}
	}

	// 2. Handle recovered panic
	if panicErr != nil {
		if e.cfg.PanicPolicy == PanicRetryTransient {
			return TransientError(panicErr)
		}
		return PermanentError(panicErr)
	}

	// 3. Handle non-nil error returned by HandlerFunc
	if err != nil {
		if errors.Is(err, ErrUncertainEffectPending) {
			var uee *UncertainEffectError
			if errors.As(err, &uee) {
				return UncertainOutcome(uee.Record.OperationID, uee.Record.Step, err)
			}
			return UncertainOutcome("", "", err)
		}
		var ce *ClassifiedError
		if errors.As(err, &ce) {
			switch ce.Class {
			case ErrorClassPermanent:
				return PermanentError(err, WithNote(ce.Reason))
			case ErrorClassConflict:
				return ConflictError(err, WithNote(ce.Reason))
			case ErrorClassBlocked:
				return BlockedPrerequisite(ce.Reason, ce.RecheckAfter, WithWaitOnKey(ce.WaitOnKey))
			case ErrorClassUncertain:
				return UncertainOutcome(ce.OperationID, ce.Step, err)
			case ErrorClassCanceled:
				return Result{Outcome: OutcomeCanceled, Err: err, Reason: err.Error()}
			default:
				return TransientError(err, WithNote(ce.Reason))
			}
		}
		if errors.Is(err, ErrVersionConflict) || errors.Is(err, ErrIncarnationMismatch) || errors.Is(err, ErrStaleObservation) {
			return ConflictError(err)
		}
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			if attempt.ctx.Err() != nil {
				return Result{Outcome: OutcomeCanceled, Err: err, Reason: err.Error()}
			}
		}
		if e.cfg.ErrorClassifier != nil {
			switch e.cfg.ErrorClassifier(err) {
			case ErrorClassPermanent:
				return PermanentError(err)
			case ErrorClassConflict:
				return ConflictError(err)
			case ErrorClassBlocked:
				return BlockedPrerequisite(err.Error(), e.cfg.DefaultBlockedRecheck)
			case ErrorClassUncertain:
				return UncertainOutcome("", "", err)
			case ErrorClassCanceled:
				return Result{Outcome: OutcomeCanceled, Err: err, Reason: err.Error()}
			}
		}
		return TransientError(err)
	}

	// 4. Reject empty Result{} with nil error so returning nil never silently claims convergence
	if res.Outcome == "" {
		return TransientError(ErrUnspecifiedOutcome)
	}
	return res
}

func (e *Engine) completeAttempt(attempt *Attempt, rawRes Result, handlerErr error, panicErr *PanicError) {
	if panicErr != nil {
		e.mu.Lock()
		e.stats.panicsRecovered++
		e.mu.Unlock()
		e.invokeHookSafely("OnPanic", attempt.Key, func() {
			if e.cfg.Hooks.OnPanic != nil {
				e.cfg.Hooks.OnPanic(panicErr)
			}
		})
	}

	res := e.classifyResult(attempt, rawRes, handlerErr, panicErr)
	now := e.now()
	dur := now.Sub(attempt.StartedAt)
	if dur < 0 {
		dur = 0
	}

	e.mu.Lock()
	e.activeWorkers--
	if e.stopping {
		e.drainedCount++
	}
	e.stats.totalAttemptDuration += dur
	if errors.Is(handlerErr, ErrStaleObservation) || errors.Is(res.Err, ErrStaleObservation) {
		e.stats.staleObservationsRejected++
	}

	ent, ok := e.entries[attempt.Key]
	if !ok {
		e.cond.Broadcast()
		e.mu.Unlock()
		return
	}

	prevPhase := ent.phase
	ent.active = false
	ent.activeCancel = nil
	ent.activeDeadline = time.Time{}
	ent.cancelRequestedAt = time.Time{}
	ent.lastAttemptCompletedAt = now
	ent.lastAttemptDuration = dur
	ent.updatedAt = now

	// Check whether the attempt's incarnation was retired while the attempt was running!
	incarnationStale := false
	if res.Incarnation != "" && ent.isIncarnationRetired(res.Incarnation) {
		incarnationStale = true
	}
	if attempt.KnownIncarnation != "" && ent.isIncarnationRetired(attempt.KnownIncarnation) {
		incarnationStale = true
	}
	if ent.incarnation != "" && attempt.KnownIncarnation != "" && ent.incarnation != attempt.KnownIncarnation {
		incarnationStale = true
	}
	if incarnationStale && (res.Outcome == OutcomeConverged || res.Outcome == OutcomeConvergedAbsent || res.Outcome == OutcomeProgressed || res.Outcome == OutcomeRecheckAfter) {
		// Prevent old incarnation's attempt from claiming convergence for or mutating metadata of the new incarnation
		res = ConflictError(ErrIncarnationMismatch)
		ent.dirty = true
	}

	// Update incarnation and desired revision metadata if discovered during the attempt
	if !incarnationStale {
		if res.Incarnation != "" && ent.incarnation == "" {
			ent.incarnation = res.Incarnation
		}
		if res.DesiredRevision != "" && ent.desiredRevision == "" {
			ent.desiredRevision = res.DesiredRevision
		}
	}

	var convergedNow bool
	var nextDue time.Time
	var uncertainHookRec *EffectRecord

	switch res.Outcome {
	case OutcomeConverged, OutcomeConvergedAbsent:
		e.stats.attemptsConverged++
		ent.lastOutcome = res.Outcome
		if res.ObservedRevision != "" {
			ent.observedRevision = res.ObservedRevision
		}
		ent.lastConvergedAt = now
		ent.consecutiveFailures = 0
		ent.revisionAttempts = 0
		ent.consecutiveImmediate = 0
		ent.lastError = ""
		ent.lastNote = sanitizeDiagnostic(res.Note, e.cfg.MaxDiagnosticBytes)
		ent.blockedReason = ""
		ent.uncertainEffect = nil
		e.clearPrerequisiteWaitLocked(ent)
		if res.Outcome == OutcomeConvergedAbsent {
			ent.phase = PhaseConvergedAbsent
			if ent.incarnation != "" {
				ent.retireIncarnation(ent.incarnation)
				e.recordGlobalRetiredIncarnationLocked(ent.key, ent.incarnation)
			}
		} else {
			ent.phase = PhaseConverged
			convergedNow = true
		}

	case OutcomeProgressed:
		e.stats.attemptsProgressed++
		ent.lastOutcome = OutcomeProgressed
		ent.consecutiveFailures = 0
		ent.lastError = ""
		ent.lastNote = sanitizeDiagnostic(res.Reason, e.cfg.MaxDiagnosticBytes)
		e.clearPrerequisiteWaitLocked(ent)
		if !e.stopping {
			delay := res.After
			if delay <= 0 {
				ent.consecutiveImmediate++
				if ent.consecutiveImmediate > e.cfg.MaxImmediateBurst && e.cfg.MinAttemptInterval > 0 {
					mult := ent.consecutiveImmediate - e.cfg.MaxImmediateBurst
					if mult > 8 {
						mult = 8
					}
					delay = e.cfg.MinAttemptInterval * time.Duration(mult)
				}
			} else {
				ent.consecutiveImmediate = 0
			}
			if delay > 0 {
				nextDue = now.Add(delay)
				_ = e.scheduleDelayedLocked(nil, ent, nextDue, delayKindRecheck, now)
			} else {
				_ = e.enqueueReadyLocked(nil, ent, now)
			}
		}

	case OutcomeRecheckAfter:
		e.stats.attemptsRechecked++
		ent.lastOutcome = OutcomeRecheckAfter
		ent.consecutiveFailures = 0
		ent.consecutiveImmediate = 0
		ent.lastError = ""
		ent.lastNote = sanitizeDiagnostic(res.Reason, e.cfg.MaxDiagnosticBytes)
		e.clearPrerequisiteWaitLocked(ent)
		if !e.stopping {
			delay := res.After
			if delay <= 0 {
				delay = e.cfg.MinAttemptInterval
				if delay <= 0 {
					delay = time.Millisecond
				}
			}
			nextDue = now.Add(delay)
			_ = e.scheduleDelayedLocked(nil, ent, nextDue, delayKindRecheck, now)
		}

	case OutcomeBlocked:
		e.stats.attemptsBlocked++
		ent.lastOutcome = OutcomeBlocked
		ent.phase = PhaseBlocked
		ent.consecutiveImmediate = 0
		ent.blockedReason = sanitizeDiagnostic(res.Reason, e.cfg.MaxDiagnosticBytes)
		ent.lastNote = ent.blockedReason
		waitKey := res.WaitOnKey
		if waitKey.IsZero() {
			attempt.mu.Lock()
			waitKey = attempt.waitOnKey
			attempt.mu.Unlock()
		}
		e.setPrerequisiteWaitLocked(ent, waitKey)
		if !e.stopping {
			recheck := res.After
			if recheck <= 0 {
				recheck = e.cfg.DefaultBlockedRecheck
			}
			if recheck > 0 {
				nextDue = now.Add(recheck)
				_ = e.scheduleDelayedLocked(nil, ent, nextDue, delayKindBlocked, now)
				ent.phase = PhaseBlocked
			}
		}

	case OutcomeConflict:
		e.stats.attemptsConflicted++
		ent.lastOutcome = OutcomeConflict
		ent.lastError = sanitizeDiagnostic(res.Reason, e.cfg.MaxDiagnosticBytes)
		if !e.stopping {
			ent.consecutiveImmediate++
			delay := e.cfg.MinAttemptInterval
			if delay <= 0 {
				delay = time.Millisecond
			}
			if ent.consecutiveImmediate > 1 {
				mult := ent.consecutiveImmediate
				if mult > 8 {
					mult = 8
				}
				delay *= time.Duration(mult)
			}
			nextDue = now.Add(delay)
			_ = e.scheduleDelayedLocked(nil, ent, nextDue, delayKindPacing, now)
		}

	case OutcomeTransientError:
		e.stats.attemptsTransientErr++
		ent.lastOutcome = OutcomeTransientError
		ent.consecutiveFailures++
		ent.consecutiveImmediate = 0
		ent.lastError = sanitizeDiagnostic(res.Reason, e.cfg.MaxDiagnosticBytes)

		maxRev := e.cfg.Retry.MaxAttemptsPerRevision
		exhaustedByCount := maxRev > 0 && ent.consecutiveFailures >= maxRev
		exhaustedByBudget := !e.consumeRetryBudgetLocked(now)
		if exhaustedByBudget {
			e.stats.retryBudgetExhaustions++
		}
		if exhaustedByCount || exhaustedByBudget {
			e.stats.retryExhaustions++
			ent.phase = PhaseExhausted
		} else if !e.stopping {
			backoff := e.cfg.Retry.computeBackoff(ent.consecutiveFailures)
			nextDue = now.Add(backoff)
			_ = e.scheduleDelayedLocked(nil, ent, nextDue, delayKindRetryBackoff, now)
		}

	case OutcomePermanentError:
		e.stats.attemptsPermanentErr++
		ent.lastOutcome = OutcomePermanentError
		ent.consecutiveFailures++
		ent.consecutiveImmediate = 0
		ent.lastError = sanitizeDiagnostic(res.Reason, e.cfg.MaxDiagnosticBytes)
		ent.phase = PhaseFailedPermanent

	case OutcomeUncertain:
		e.stats.attemptsUncertain++
		ent.lastOutcome = OutcomeUncertain
		ent.phase = PhaseUncertain
		ent.consecutiveImmediate = 0
		ent.lastError = sanitizeDiagnostic(res.Reason, e.cfg.MaxDiagnosticBytes)
		if uRec, ok := e.cfg.EffectLedger.GetActiveOrUncertain(attempt.Key); ok {
			cp := uRec.Clone()
			ent.uncertainEffect = &cp
			uncertainHookRec = &cp
		} else {
			nowRec := EffectRecord{
				Key:             attempt.Key,
				OperationID:     res.UncertainOpID,
				Step:            res.UncertainStep,
				Incarnation:     ent.incarnation,
				DesiredRevision: ent.desiredRevision,
				FencingToken:    attempt.FencingToken,
				Status:          EffectStatusUncertain,
				StartedAt:       attempt.StartedAt,
				UpdatedAt:       now,
				ErrorText:       ent.lastError,
			}
			if nowRec.OperationID == "" {
				nowRec.OperationID = DeriveOperationID(attempt.Key, ent.incarnation, ent.desiredRevision, nowRec.Step)
			}
			_ = e.cfg.EffectLedger.RecordUpdate(context.Background(), nowRec)
			ent.uncertainEffect = &nowRec
			cp := nowRec.Clone()
			uncertainHookRec = &cp
		}
		if !e.stopping && e.cfg.UncertainRecheckInterval > 0 {
			nextDue = now.Add(e.cfg.UncertainRecheckInterval)
			_ = e.scheduleDelayedLocked(nil, ent, nextDue, delayKindUncertain, now)
			ent.phase = PhaseUncertain
		}

	case OutcomeCanceled:
		e.stats.attemptsCanceled++
		ent.lastOutcome = OutcomeCanceled
		ent.phase = PhaseCanceled
		ent.lastError = sanitizeDiagnostic(res.Reason, e.cfg.MaxDiagnosticBytes)
	}

	// Critical dirty-bit check: if a trigger arrived while this attempt was active,
	// ensure a follow-up assessment is scheduled (unless the key is in PhaseUncertain
	// without an EffectVerifier or the engine is shutting down).
	dirtyRequeued := false
	if ent.dirty && !e.stopping && !ent.inReady {
		canRequeue := true
		if ent.phase == PhaseUncertain && e.cfg.EffectVerifier == nil && !ent.dirtyForceReset {
			canRequeue = false
		}
		if (ent.phase == PhaseExhausted || ent.phase == PhaseFailedPermanent) && !ent.dirtyForceReset {
			canRequeue = false
		}
		if canRequeue {
			ent.dirty = false
			ent.dirtyForceReset = false
			if ent.inDelayed {
				ent.timerEpoch++
				ent.inDelayed = false
				ent.delayedDueAt = time.Time{}
			}
			ent.consecutiveImmediate++
			if ent.consecutiveImmediate > e.cfg.MaxImmediateBurst && e.cfg.MinAttemptInterval > 0 {
				nextDue = now.Add(e.cfg.MinAttemptInterval)
				_ = e.scheduleDelayedLocked(nil, ent, nextDue, delayKindPacing, now)
			} else {
				_ = e.enqueueReadyLocked(nil, ent, now)
			}
			dirtyRequeued = true
		}
	}

	summary := AttemptSummary{
		Key:              attempt.Key,
		AttemptID:        attempt.AttemptID,
		FencingToken:     attempt.FencingToken,
		Outcome:          res.Outcome,
		Phase:            ent.phase,
		DesiredRevision:  ent.desiredRevision,
		ObservedRevision: ent.observedRevision,
		Incarnation:      ent.incarnation,
		Duration:         dur,
		ErrorText:        ent.lastError,
	}
	finalPhase := ent.phase
	errText := ent.lastError
	consecFail := ent.consecutiveFailures
	hasCompletionHooks := (prevPhase != finalPhase && e.cfg.Hooks.OnPhaseTransition != nil) ||
		(uncertainHookRec != nil && e.cfg.Hooks.OnUncertainEffect != nil) ||
		e.cfg.Hooks.OnAttemptComplete != nil
	deferRestingPublish := hasCompletionHooks && !ent.inReady && !ent.inDelayed && !dirtyRequeued

	var dependentsToWake []Key
	if deferRestingPublish {
		// Keep the attempt marked active in its previous phase until completion hooks
		// finish so external observers (InspectKey / TriggerAndWait) observe post-hook
		// metrics and events with a happens-before guarantee.
		ent.active = true
		ent.phase = prevPhase
		e.activeWorkers++
		if e.stopping {
			e.drainedCount--
		}
	} else {
		if !dirtyRequeued {
			e.notifyWaitersLocked(ent, summary)
		}
		if convergedNow {
			if waitSet := e.dependents[attempt.Key]; len(waitSet) > 0 {
				for k := range waitSet {
					dependentsToWake = append(dependentsToWake, k)
				}
				delete(e.dependents, attempt.Key)
			}
		}
		e.cond.Broadcast()
	}
	e.mu.Unlock()

	if prevPhase != finalPhase {
		e.emitPhaseTransitionAsync(attempt.Key, prevPhase, finalPhase, string(res.Outcome), now)
	}
	if uncertainHookRec != nil && e.cfg.Hooks.OnUncertainEffect != nil {
		recCopy := uncertainHookRec.Clone()
		e.invokeHookSafely("OnUncertainEffect", attempt.Key, func() {
			e.cfg.Hooks.OnUncertainEffect(recCopy)
		})
	}
	if e.cfg.Hooks.OnAttemptComplete != nil {
		e.invokeHookSafely("OnAttemptComplete", attempt.Key, func() {
			e.cfg.Hooks.OnAttemptComplete(AttemptCompleteEvent{
				Key:                 attempt.Key,
				AttemptID:           attempt.AttemptID,
				FencingToken:        attempt.FencingToken,
				Outcome:             res.Outcome,
				Phase:               finalPhase,
				DesiredRevision:     summary.DesiredRevision,
				ObservedRevision:    summary.ObservedRevision,
				Incarnation:         summary.Incarnation,
				Duration:            dur,
				ConsecutiveFailures: consecFail,
				DirtyRequeued:       dirtyRequeued,
				NextScheduledAt:     nextDue,
				ErrorText:           errText,
			})
		})
	}

	if deferRestingPublish {
		e.mu.Lock()
		e.activeWorkers--
		if e.stopping {
			e.drainedCount++
		}
		if curEnt, exists := e.entries[attempt.Key]; exists && curEnt == ent {
			ent.active = false
			ent.phase = finalPhase
			hookDirtyRequeued := false
			if ent.dirty && !e.stopping && !ent.inReady {
				canRequeue := true
				if ent.phase == PhaseUncertain && e.cfg.EffectVerifier == nil && !ent.dirtyForceReset {
					canRequeue = false
				}
				if (ent.phase == PhaseExhausted || ent.phase == PhaseFailedPermanent) && !ent.dirtyForceReset {
					canRequeue = false
				}
				if canRequeue {
					ent.dirty = false
					ent.dirtyForceReset = false
					if ent.inDelayed {
						ent.timerEpoch++
						ent.inDelayed = false
						ent.delayedDueAt = time.Time{}
					}
					ent.consecutiveImmediate++
					if ent.consecutiveImmediate > e.cfg.MaxImmediateBurst && e.cfg.MinAttemptInterval > 0 {
						due := e.now().Add(e.cfg.MinAttemptInterval)
						_ = e.scheduleDelayedLocked(nil, ent, due, delayKindPacing, e.now())
					} else {
						_ = e.enqueueReadyLocked(nil, ent, e.now())
					}
					hookDirtyRequeued = true
				}
			}
			if !hookDirtyRequeued {
				e.notifyWaitersLocked(ent, summary)
			}
			if convergedNow && !hookDirtyRequeued {
				if waitSet := e.dependents[attempt.Key]; len(waitSet) > 0 {
					for k := range waitSet {
						dependentsToWake = append(dependentsToWake, k)
					}
					delete(e.dependents, attempt.Key)
				}
			}
		}
		e.cond.Broadcast()
		e.mu.Unlock()
	}

	for _, depKey := range dependentsToWake {
		_, _ = e.Trigger(context.Background(), depKey,
			WithReason("prerequisite_converged:"+attempt.Key.String()),
			WithSource("prerequisite_tracker"),
		)
	}
}

func (e *Engine) setPrerequisiteWaitLocked(ent *keyEntry, depKey Key) {
	e.clearPrerequisiteWaitLocked(ent)
	if depKey.IsZero() || depKey == ent.key {
		return
	}
	ent.waitingOnKey = depKey
	set := e.dependents[depKey]
	if set == nil {
		set = make(map[Key]struct{})
		e.dependents[depKey] = set
	}
	set[ent.key] = struct{}{}
}

func (e *Engine) clearPrerequisiteWaitLocked(ent *keyEntry) {
	if ent.waitingOnKey.IsZero() {
		return
	}
	if set, ok := e.dependents[ent.waitingOnKey]; ok {
		delete(set, ent.key)
		if len(set) == 0 {
			delete(e.dependents, ent.waitingOnKey)
		}
	}
	ent.waitingOnKey = Key{}
}

func (e *Engine) consumeRetryBudgetLocked(now time.Time) bool {
	b := e.cfg.Retry.Budget
	if b == nil || b.MaxRetriesPerWindow <= 0 || b.Window <= 0 {
		return true
	}
	cutoff := now.Add(-b.Window)
	filtered := e.retryTimestamps[:0]
	for _, ts := range e.retryTimestamps {
		if !ts.Before(cutoff) {
			filtered = append(filtered, ts)
		}
	}
	e.retryTimestamps = filtered
	if len(e.retryTimestamps) >= b.MaxRetriesPerWindow {
		return false
	}
	e.retryTimestamps = append(e.retryTimestamps, now)
	return true
}

func (e *Engine) emitTriggerHook(key Key, opts TriggerOptions, coalesced bool, ts time.Time) {
	if e.cfg.Hooks.OnTrigger == nil {
		return
	}
	e.invokeHookSafely("OnTrigger", key, func() {
		e.cfg.Hooks.OnTrigger(TriggerEvent{
			Key:             key,
			Reason:          opts.Reason,
			Source:          opts.Source,
			DesiredRevision: opts.DesiredRevision,
			Incarnation:     opts.Incarnation,
			Coalesced:       coalesced,
			Timestamp:       ts,
		})
	})
}

func (e *Engine) emitPhaseTransitionAsync(key Key, from, to Phase, reason string, ts time.Time) {
	if e.cfg.Hooks.OnPhaseTransition == nil || from == to {
		return
	}
	e.invokeHookSafely("OnPhaseTransition", key, func() {
		e.cfg.Hooks.OnPhaseTransition(PhaseTransitionEvent{
			Key:       key,
			From:      from,
			To:        to,
			Reason:    reason,
			Timestamp: ts,
		})
	})
}

func (e *Engine) invokeHookSafely(boundary string, key Key, fn func()) {
	defer func() {
		if r := recover(); r != nil {
			pErr := &PanicError{
				Key:        key,
				Boundary:   "Hook:" + boundary,
				Value:      r,
				StackBrief: sanitizeDiagnostic(string(debug.Stack()), 256),
			}
			e.mu.Lock()
			e.stats.panicsRecovered++
			e.mu.Unlock()
			if boundary != "OnPanic" && e.cfg.Hooks.OnPanic != nil {
				func() {
					defer func() { _ = recover() }()
					e.cfg.Hooks.OnPanic(pErr)
				}()
			}
		}
	}()
	fn()
}

// RunResync executes a bounded drift-detection resynchronization pass using Config.Resync.Enumerator.
func (e *Engine) RunResync(ctx context.Context) (ResyncReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	start := e.now()
	rep := ResyncReport{StartedAt: start}
	enum := e.cfg.Resync.Enumerator
	if enum == nil {
		return rep, nil
	}

	pageSize := e.cfg.Resync.PageSize
	if pageSize <= 0 {
		pageSize = 128
	}
	maxKeys := e.cfg.Resync.MaxKeysPerResync
	if maxKeys <= 0 {
		maxKeys = e.cfg.MaxTrackedKeys
	}

	var cursor string
	for {
		if err := ctx.Err(); err != nil {
			rep.Duration = e.now().Sub(start)
			return rep, err
		}
		limit := pageSize
		if rem := maxKeys - rep.KeysDiscovered; rem < limit {
			limit = rem
		}
		if limit <= 0 {
			rep.Truncated = true
			break
		}

		page, err := enum.ListKeys(ctx, cursor, limit)
		if err != nil {
			rep.Duration = e.now().Sub(start)
			return rep, err
		}
		rep.PagesRead++
		for _, k := range page.Keys {
			if rep.KeysDiscovered >= maxKeys {
				rep.Truncated = true
				break
			}
			rep.KeysDiscovered++
			rec, tErr := e.Trigger(ctx, k,
				WithReason("periodic_resync"),
				WithSource("resync"),
			)
			if tErr == nil {
				if rec.Coalesced || rec.SuppressedByTerminalRevision {
					rep.KeysCoalesced++
				} else {
					rep.KeysTriggered++
				}
			}
		}
		if page.NextCursor == "" || len(page.Keys) == 0 || rep.Truncated {
			break
		}
		cursor = page.NextCursor
		if e.cfg.Resync.PagePacingDelay > 0 {
			select {
			case <-ctx.Done():
				rep.Duration = e.now().Sub(start)
				return rep, ctx.Err()
			case <-time.After(e.cfg.Resync.PagePacingDelay):
			}
		}
	}

	rep.Duration = e.now().Sub(start)
	e.mu.Lock()
	e.stats.resyncRuns++
	e.stats.resyncKeysDiscovered += uint64(rep.KeysDiscovered)
	e.mu.Unlock()

	e.invokeHookSafely("OnResync", Key{}, func() {
		if e.cfg.Hooks.OnResync != nil {
			e.cfg.Hooks.OnResync(rep)
		}
	})
	return rep, nil
}

func (e *Engine) periodicResyncLoop(ctx context.Context) {
	ticker := time.NewTicker(e.cfg.Resync.Interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			_, _ = e.RunResync(ctx)
		}
	}
}

// Recover recovers interrupted in-flight effects from Config.EffectLedger (transitioning them
// to PhaseUncertain so they are never blindly replayed) and runs a bounded resynchronization
// pass if Config.Resync.Enumerator is configured.
func (e *Engine) Recover(ctx context.Context) (RecoveryReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	var report RecoveryReport
	records, err := e.cfg.EffectLedger.Recover(ctx)
	if err != nil {
		return report, err
	}

	now := e.now()
	e.mu.Lock()
	for _, rec := range records {
		cp := rec.Clone()
		ent, exists := e.entries[rec.Key]
		if !exists {
			ent = &keyEntry{
				key:       rec.Key,
				updatedAt: now,
			}
			e.entries[rec.Key] = ent
		}
		ent.incarnation = rec.Incarnation
		ent.desiredRevision = rec.DesiredRevision
		ent.phase = PhaseUncertain
		ent.lastOutcome = OutcomeUncertain
		ent.lastError = sanitizeDiagnostic(rec.ErrorText, e.cfg.MaxDiagnosticBytes)
		ent.uncertainEffect = &cp
		report.UncertainEffectsRecovered++
		report.UncertainKeys = append(report.UncertainKeys, rec.Key)
	}
	e.mu.Unlock()

	// Enqueue recovered uncertain keys so EffectVerifier or Handler can inspect and heal them
	for _, k := range report.UncertainKeys {
		_, _ = e.Trigger(ctx, k,
			WithReason("crash_recovery_uncertain_effect"),
			WithSource("recovery"),
		)
	}

	if e.cfg.Resync.Enumerator != nil {
		resyncRep, rErr := e.RunResync(ctx)
		report.Resync = resyncRep
		if rErr != nil {
			return report, rErr
		}
	}
	return report, nil
}

// InspectKey returns a point-in-time KeyStatus snapshot for key.
func (e *Engine) InspectKey(key Key) (KeyStatus, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	ent, ok := e.entries[key]
	if !ok {
		return KeyStatus{}, false
	}
	return e.snapshotEntryLocked(ent, e.now()), true
}

func (e *Engine) snapshotEntryLocked(ent *keyEntry, now time.Time) KeyStatus {
	st := KeyStatus{
		Key:                    ent.key,
		Phase:                  ent.phase,
		Incarnation:            ent.incarnation,
		RetiredIncarnations:    append([]string(nil), ent.retiredIncarnations...),
		DesiredRevision:        ent.desiredRevision,
		ObservedRevision:       ent.observedRevision,
		Active:                 ent.active,
		QueuedReady:            ent.inReady,
		ScheduledDelayed:       ent.inDelayed,
		Dirty:                  ent.dirty,
		Stuck:                  ent.isStuck(now),
		AttemptCount:           ent.attemptCount,
		RevisionAttempts:       ent.revisionAttempts,
		ConsecutiveFailures:    ent.consecutiveFailures,
		TotalTriggers:          ent.totalTriggers,
		TotalCoalesced:         ent.totalCoalesced,
		FencingToken:           ent.fencingToken,
		LastOutcome:            ent.lastOutcome,
		LastError:              ent.lastError,
		LastNote:               ent.lastNote,
		BlockedReason:          ent.blockedReason,
		WaitingOnKey:           ent.waitingOnKey,
		LastAttemptStartedAt:   ent.lastAttemptStartedAt,
		LastAttemptCompletedAt: ent.lastAttemptCompletedAt,
		LastAttemptDuration:    ent.lastAttemptDuration,
		LastScheduleDelay:      ent.lastScheduleDelay,
		LastConvergedAt:        ent.lastConvergedAt,
		NextScheduledAt:        ent.delayedDueAt,
	}
	if ent.uncertainEffect != nil {
		cp := ent.uncertainEffect.Clone()
		st.UncertainEffect = &cp
	}
	return st
}

// ListKeys returns point-in-time KeyStatus snapshots matching filter, ordered canonically by Key.
func (e *Engine) ListKeys(filter KeyFilter) []KeyStatus {
	e.mu.Lock()
	now := e.now()
	out := make([]KeyStatus, 0, len(e.entries))
	for _, ent := range e.entries {
		if filter.Namespace != "" && ent.key.Namespace != filter.Namespace {
			continue
		}
		if filter.Kind != "" && ent.key.Kind != filter.Kind {
			continue
		}
		if filter.Phase != "" && ent.phase != filter.Phase {
			continue
		}
		if filter.OnlyStuck && !ent.isStuck(now) {
			continue
		}
		out = append(out, e.snapshotEntryLocked(ent, now))
	}
	e.mu.Unlock()

	sort.Slice(out, func(i, j int) bool {
		return out[i].Key.String() < out[j].Key.String()
	})
	if filter.Limit > 0 && len(out) > filter.Limit {
		out = out[:filter.Limit]
	}
	return out
}

// Stats returns a consistent point-in-time StatsSnapshot of Engine health, phases, and counters.
func (e *Engine) Stats() StatsSnapshot {
	e.mu.Lock()
	defer e.mu.Unlock()
	now := e.now()
	snap := StatsSnapshot{
		EngineName:                e.cfg.Name,
		Running:                   e.started && !e.stopping && !e.stopped,
		Stopping:                  e.stopping && !e.stopped,
		Stopped:                   e.stopped,
		MaxWorkers:                e.cfg.MaxWorkers,
		ActiveWorkers:             e.activeWorkers,
		TrackedKeys:               len(e.entries),
		MaxTrackedKeys:            e.cfg.MaxTrackedKeys,
		ReadyQueueLen:             len(e.readyQueue),
		ReadyQueueCap:             e.cfg.MaxPendingQueue,
		DelayedQueueLen:           len(e.delayed),
		DelayedQueueCap:           e.cfg.MaxDelayedQueue,
		TriggersAccepted:          e.stats.triggersAccepted,
		TriggersCoalesced:         e.stats.triggersCoalesced,
		TriggersRejected:          e.stats.triggersRejected,
		AttemptsStarted:           e.stats.attemptsStarted,
		AttemptsConverged:         e.stats.attemptsConverged,
		AttemptsProgressed:        e.stats.attemptsProgressed,
		AttemptsRechecked:         e.stats.attemptsRechecked,
		AttemptsBlocked:           e.stats.attemptsBlocked,
		AttemptsConflicted:        e.stats.attemptsConflicted,
		AttemptsTransientErr:      e.stats.attemptsTransientErr,
		AttemptsPermanentErr:      e.stats.attemptsPermanentErr,
		AttemptsUncertain:         e.stats.attemptsUncertain,
		AttemptsCanceled:          e.stats.attemptsCanceled,
		RetryExhaustions:          e.stats.retryExhaustions,
		RetryBudgetExhaustions:    e.stats.retryBudgetExhaustions,
		PanicsRecovered:           e.stats.panicsRecovered,
		IdleKeysEvicted:           e.stats.idleKeysEvicted,
		ResyncRuns:                e.stats.resyncRuns,
		ResyncKeysDiscovered:      e.stats.resyncKeysDiscovered,
		StaleObservationsRejected: e.stats.staleObservationsRejected,
		TotalAttemptDuration:      e.stats.totalAttemptDuration,
		TotalScheduleDelay:        e.stats.totalScheduleDelay,
	}

	for _, ent := range e.entries {
		if ent.isStuck(now) {
			snap.StuckKeys++
		}
		switch ent.phase {
		case PhasePending:
			snap.PhasePending++
		case PhaseDelayed:
			snap.PhaseDelayed++
		case PhaseActive:
			snap.PhaseActive++
		case PhaseConverged:
			snap.PhaseConverged++
		case PhaseConvergedAbsent:
			snap.PhaseConvergedAbsent++
		case PhaseBlocked:
			snap.PhaseBlocked++
		case PhaseRetrying:
			snap.PhaseRetrying++
		case PhaseExhausted:
			snap.PhaseExhausted++
		case PhaseFailedPermanent:
			snap.PhaseFailedPermanent++
		case PhaseUncertain:
			snap.PhaseUncertain++
		case PhaseCanceled:
			snap.PhaseCanceled++
		}
	}
	return snap
}

// TelemetrySummary returns a cardinality-bounded, secret-free telemetry summary.
func (e *Engine) TelemetrySummary() TelemetryReport {
	st := e.Stats()
	phaseCounts := map[Phase]int{
		PhasePending:         st.PhasePending,
		PhaseDelayed:         st.PhaseDelayed,
		PhaseActive:          st.PhaseActive,
		PhaseConverged:       st.PhaseConverged,
		PhaseConvergedAbsent: st.PhaseConvergedAbsent,
		PhaseBlocked:         st.PhaseBlocked,
		PhaseRetrying:        st.PhaseRetrying,
		PhaseExhausted:       st.PhaseExhausted,
		PhaseFailedPermanent: st.PhaseFailedPermanent,
		PhaseUncertain:       st.PhaseUncertain,
		PhaseCanceled:        st.PhaseCanceled,
	}
	counters := map[string]uint64{
		"triggers_accepted":           st.TriggersAccepted,
		"triggers_coalesced":          st.TriggersCoalesced,
		"triggers_rejected":           st.TriggersRejected,
		"attempts_started":            st.AttemptsStarted,
		"attempts_converged":          st.AttemptsConverged,
		"attempts_progressed":         st.AttemptsProgressed,
		"attempts_rechecked":          st.AttemptsRechecked,
		"attempts_blocked":            st.AttemptsBlocked,
		"attempts_conflicted":         st.AttemptsConflicted,
		"attempts_transient_err":      st.AttemptsTransientErr,
		"attempts_permanent_err":      st.AttemptsPermanentErr,
		"attempts_uncertain":          st.AttemptsUncertain,
		"attempts_canceled":           st.AttemptsCanceled,
		"retry_exhaustions":           st.RetryExhaustions,
		"retry_budget_exhaustions":    st.RetryBudgetExhaustions,
		"panics_recovered":            st.PanicsRecovered,
		"idle_keys_evicted":           st.IdleKeysEvicted,
		"resync_runs":                 st.ResyncRuns,
		"resync_keys_discovered":      st.ResyncKeysDiscovered,
		"stale_observations_rejected": st.StaleObservationsRejected,
	}
	var loadPct float64
	if st.ReadyQueueCap > 0 {
		loadPct = float64(st.ReadyQueueLen) * 100.0 / float64(st.ReadyQueueCap)
	}
	return TelemetryReport{
		EngineName:   st.EngineName,
		PhaseCounts:  phaseCounts,
		Counters:     counters,
		QueueLoadPct: loadPct,
		Sources:      e.SourceStatuses(),
	}
}
