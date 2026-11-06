package reconcile

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

// Sentinel errors returned by the reconciliation engine and its subsystems.
var (
	ErrInvalidKey              = errors.New("reconcile: invalid resource key")
	ErrInvalidConfig           = errors.New("reconcile: invalid configuration")
	ErrAlreadyStarted          = errors.New("reconcile: engine already started")
	ErrEngineNotStarted        = errors.New("reconcile: engine not started")
	ErrEngineShuttingDown      = errors.New("reconcile: engine is shutting down")
	ErrEngineStopped           = errors.New("reconcile: engine is stopped")
	ErrQueueFull               = errors.New("reconcile: admission rejected because pending or delayed queue is full")
	ErrMaxKeysExceeded         = errors.New("reconcile: admission rejected because max tracked keys limit is reached")
	ErrUnspecifiedOutcome      = errors.New("reconcile: handler returned empty Result without an explicit Outcome")
	ErrUncertainEffectPending  = errors.New("reconcile: unresolved uncertain external effect blocks blind retry")
	ErrIncarnationMismatch     = errors.New("reconcile: resource incarnation mismatch (stale or retired resource identity)")
	ErrVersionConflict         = errors.New("reconcile: conditional write version conflict")
	ErrStaleObservation        = errors.New("reconcile: observed state is stale relative to required watermark or timestamp")
	ErrShutdownTimeout         = errors.New("reconcile: shutdown deadline expired with work still in flight")
	ErrLedgerLocked            = errors.New("reconcile: effect ledger file is locked by another writer")
	ErrCorruptLedger           = errors.New("reconcile: effect ledger storage is corrupt")
	ErrKeyNotFound             = errors.New("reconcile: resource key not found")
	ErrDuplicateSource         = errors.New("reconcile: change source with this name is already registered")
)

// Key uniquely identifies a reconcilable resource within an Engine.
// It is a comparable value type suitable for direct use as a Go map key with zero heap allocations.
type Key struct {
	Namespace string `json:"namespace,omitempty"`
	Kind      string `json:"kind,omitempty"`
	Name      string `json:"name"`
}

// SimpleKey creates a Key in the default namespace and kind with the given resource name.
func SimpleKey(name string) Key {
	return Key{Name: strings.TrimSpace(name)}
}

// NewKey constructs a normalized Key from namespace, kind, and name.
func NewKey(namespace, kind, name string) Key {
	return Key{
		Namespace: strings.TrimSpace(namespace),
		Kind:      strings.TrimSpace(kind),
		Name:      strings.TrimSpace(name),
	}
}

// ParseKey parses a canonical key string ("name", "kind/name", or "namespace/kind/name").
func ParseKey(raw string) (Key, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return Key{}, fmt.Errorf("%w: empty key string", ErrInvalidKey)
	}
	parts := strings.Split(s, "/")
	switch len(parts) {
	case 1:
		k := Key{Name: strings.TrimSpace(parts[0])}
		return k, k.Valid()
	case 2:
		k := Key{
			Kind: strings.TrimSpace(parts[0]),
			Name: strings.TrimSpace(parts[1]),
		}
		if k.Kind == "" {
			return Key{}, fmt.Errorf("%w: empty kind segment in %q", ErrInvalidKey, raw)
		}
		return k, k.Valid()
	case 3:
		k := Key{
			Namespace: strings.TrimSpace(parts[0]),
			Kind:      strings.TrimSpace(parts[1]),
			Name:      strings.TrimSpace(parts[2]),
		}
		if k.Namespace == "" || k.Kind == "" {
			return Key{}, fmt.Errorf("%w: empty namespace or kind segment in %q", ErrInvalidKey, raw)
		}
		return k, k.Valid()
	default:
		return Key{}, fmt.Errorf("%w: key %q has more than 3 slash-separated segments", ErrInvalidKey, raw)
	}
}

// IsZero reports whether the Key is the zero value.
func (k Key) IsZero() bool {
	return k.Namespace == "" && k.Kind == "" && k.Name == ""
}

// Valid validates that the Key has a non-empty Name and contains no forbidden control characters or path separators.
func (k Key) Valid() error {
	name := strings.TrimSpace(k.Name)
	if name == "" {
		return fmt.Errorf("%w: resource Name must not be empty", ErrInvalidKey)
	}
	for _, seg := range []struct {
		label string
		val   string
	}{
		{"Namespace", k.Namespace},
		{"Kind", k.Kind},
		{"Name", k.Name},
	} {
		if strings.ContainsAny(seg.val, "/\x00\r\n\t") {
			return fmt.Errorf("%w: %s %q contains forbidden separator or control character", ErrInvalidKey, seg.label, seg.val)
		}
	}
	return nil
}

// String returns the canonical string representation of k.
func (k Key) String() string {
	if k.Namespace != "" && k.Kind != "" {
		return k.Namespace + "/" + k.Kind + "/" + k.Name
	}
	if k.Kind != "" {
		return k.Kind + "/" + k.Name
	}
	if k.Namespace != "" {
		return k.Namespace + "/default/" + k.Name
	}
	return k.Name
}

// RedactedHash returns a non-reversible short SHA-256 identifier (`key_<12hex>`)
// suitable for low-cardinality or privacy-preserving telemetry logs.
func (k Key) RedactedHash() string {
	sum := sha256.Sum256([]byte(k.String()))
	return "key_" + hex.EncodeToString(sum[:6])
}

// OwnerRef describes the controller or owner identity associated with a resource or attempt.
type OwnerRef struct {
	Controller string `json:"controller,omitempty"`
	OwnerID    string `json:"owner_id,omitempty"`
	LeaseID    string `json:"lease_id,omitempty"`
	Epoch      uint64 `json:"epoch,omitempty"`
}

// Phase represents the current lifecycle phase of a tracked resource Key in the Engine.
type Phase string

const (
	PhaseIdle            Phase = "idle"
	PhasePending         Phase = "pending"
	PhaseDelayed         Phase = "delayed"
	PhaseActive          Phase = "active"
	PhaseConverged       Phase = "converged"
	PhaseConvergedAbsent Phase = "converged_absent"
	PhaseProgressed      Phase = "progressed"
	PhaseBlocked         Phase = "blocked"
	PhaseRetrying        Phase = "retrying"
	PhaseExhausted       Phase = "exhausted"
	PhaseFailedPermanent Phase = "failed_permanent"
	PhaseUncertain       Phase = "uncertain"
	PhaseCanceled        Phase = "canceled"
)

// Outcome represents the explicit terminal classification of a single reconciliation attempt.
type Outcome string

const (
	OutcomeConverged       Outcome = "converged"
	OutcomeConvergedAbsent Outcome = "converged_absent"
	OutcomeProgressed      Outcome = "progressed"
	OutcomeRecheckAfter    Outcome = "recheck_after"
	OutcomeBlocked         Outcome = "blocked"
	OutcomeConflict        Outcome = "conflict"
	OutcomeTransientError  Outcome = "transient_error"
	OutcomePermanentError  Outcome = "permanent_error"
	OutcomeUncertain       Outcome = "uncertain"
	OutcomeCanceled        Outcome = "canceled"
)

// Result describes the explicit outcome returned by a reconciliation HandlerFunc.
// Returning a zero Result{} with nil error is rejected with ErrUnspecifiedOutcome so that
// a handler returning nil never accidentally claims external convergence.
type Result struct {
	Outcome           Outcome       `json:"outcome"`
	ObservedRevision  string        `json:"observed_revision,omitempty"`
	DesiredRevision   string        `json:"desired_revision,omitempty"`
	Incarnation       string        `json:"incarnation,omitempty"`
	After             time.Duration `json:"after,omitempty"`
	Reason            string        `json:"reason,omitempty"`
	Note              string        `json:"note,omitempty"`
	WaitOnKey         Key           `json:"wait_on_key,omitempty"`
	UncertainOpID     string        `json:"uncertain_op_id,omitempty"`
	UncertainStep     string        `json:"uncertain_step,omitempty"`
	Err               error         `json:"-"`
}

// ResultOption customizes a Result.
type ResultOption func(*Result)

// WithObservedRevision attaches the verified observed state revision to a Result.
func WithObservedRevision(rev string) ResultOption {
	return func(r *Result) {
		r.ObservedRevision = strings.TrimSpace(rev)
	}
}

// WithDesiredRevision records the desired state revision assessed during the attempt.
func WithDesiredRevision(rev string) ResultOption {
	return func(r *Result) {
		r.DesiredRevision = strings.TrimSpace(rev)
	}
}

// WithResultIncarnation records the resource incarnation assessed during the attempt.
func WithResultIncarnation(incarnation string) ResultOption {
	return func(r *Result) {
		r.Incarnation = strings.TrimSpace(incarnation)
	}
}

// WithNote attaches a bounded human-readable diagnostic note to a Result.
func WithNote(note string) ResultOption {
	return func(r *Result) {
		r.Note = strings.TrimSpace(note)
	}
}

// WithWaitOnKey records a prerequisite resource Key that this resource is waiting on.
// When WaitOnKey converges (or NotifyPrerequisiteReady is called for it), this key is
// automatically retriggered.
func WithWaitOnKey(depKey Key) ResultOption {
	return func(r *Result) {
		r.WaitOnKey = depKey
	}
}

// Converged constructs a Result declaring that observed state has been verified to match
// desired state at observedRevision.
func Converged(observedRevision string, opts ...ResultOption) Result {
	res := Result{
		Outcome:          OutcomeConverged,
		ObservedRevision: strings.TrimSpace(observedRevision),
	}
	for _, fn := range opts {
		if fn != nil {
			fn(&res)
		}
	}
	return res
}

// ConvergedAbsent constructs a Result declaring that the resource is desired absent and
// its external absence/cleanup has been verified.
func ConvergedAbsent(opts ...ResultOption) Result {
	res := Result{
		Outcome: OutcomeConvergedAbsent,
	}
	for _, fn := range opts {
		if fn != nil {
			fn(&res)
		}
	}
	return res
}

// Progressed constructs a Result declaring that bounded changes were applied and another
// observation is required (immediately subject to pacing when after <= 0, or after the
// specified delay) to verify external convergence. It does NOT count as a failure retry.
func Progressed(after time.Duration, reason string, opts ...ResultOption) Result {
	res := Result{
		Outcome: OutcomeProgressed,
		After:   after,
		Reason:  strings.TrimSpace(reason),
	}
	for _, fn := range opts {
		if fn != nil {
			fn(&res)
		}
	}
	return res
}

// RecheckAfter constructs a Result requesting a deliberate delayed observation after the
// specified duration without marking the attempt as a failure.
func RecheckAfter(after time.Duration, reason string, opts ...ResultOption) Result {
	if after < 0 {
		after = 0
	}
	res := Result{
		Outcome: OutcomeRecheckAfter,
		After:   after,
		Reason:  strings.TrimSpace(reason),
	}
	for _, fn := range opts {
		if fn != nil {
			fn(&res)
		}
	}
	return res
}

// BlockedPrerequisite constructs a Result declaring that progress is blocked on an external
// prerequisite (or another resource via WithWaitOnKey). It avoids busy polling and does not
// consume failure retry budgets.
func BlockedPrerequisite(reason string, recheckAfter time.Duration, opts ...ResultOption) Result {
	if recheckAfter < 0 {
		recheckAfter = 0
	}
	res := Result{
		Outcome: OutcomeBlocked,
		After:   recheckAfter,
		Reason:  strings.TrimSpace(reason),
	}
	for _, fn := range opts {
		if fn != nil {
			fn(&res)
		}
	}
	return res
}

// ConflictError constructs a Result indicating a conditional write conflict (CAS/version
// mismatch) or concurrent desired-state update. The key is rescheduled for a fresh
// observation with minimum pacing without consuming permanent failure budgets.
func ConflictError(err error, opts ...ResultOption) Result {
	res := Result{
		Outcome: OutcomeConflict,
		Err:     err,
	}
	if err != nil {
		res.Reason = err.Error()
	}
	for _, fn := range opts {
		if fn != nil {
			fn(&res)
		}
	}
	return res
}

// TransientError constructs a Result for a retryable failure subject to exponential backoff,
// jitter, and retry budget limits.
func TransientError(err error, opts ...ResultOption) Result {
	res := Result{
		Outcome: OutcomeTransientError,
		Err:     err,
	}
	if err != nil {
		res.Reason = err.Error()
	}
	for _, fn := range opts {
		if fn != nil {
			fn(&res)
		}
	}
	return res
}

// PermanentError constructs a Result for a non-retryable failure on the current DesiredRevision.
// Automatic retries stop for this revision until a new DesiredRevision or explicit reset arrives.
func PermanentError(err error, opts ...ResultOption) Result {
	res := Result{
		Outcome: OutcomePermanentError,
		Err:     err,
	}
	if err != nil {
		res.Reason = err.Error()
	}
	for _, fn := range opts {
		if fn != nil {
			fn(&res)
		}
	}
	return res
}

// UncertainOutcome constructs a Result declaring that an external operation was initiated
// and its result is unknown (for example, due to a timeout or connection drop after sending
// a request). The key enters PhaseUncertain and will not blindly replay the operation.
func UncertainOutcome(opID, step string, err error, opts ...ResultOption) Result {
	res := Result{
		Outcome:       OutcomeUncertain,
		UncertainOpID: strings.TrimSpace(opID),
		UncertainStep: strings.TrimSpace(step),
		Err:           err,
	}
	if err != nil {
		res.Reason = err.Error()
	}
	for _, fn := range opts {
		if fn != nil {
			fn(&res)
		}
	}
	return res
}

// ErrorClass identifies how an ordinary error returned from a callback should be treated.
type ErrorClass string

const (
	ErrorClassTransient ErrorClass = "transient"
	ErrorClassPermanent ErrorClass = "permanent"
	ErrorClassConflict  ErrorClass = "conflict"
	ErrorClassBlocked   ErrorClass = "blocked"
	ErrorClassUncertain ErrorClass = "uncertain"
	ErrorClassCanceled  ErrorClass = "canceled"
)

// ClassifiedError wraps an error with an explicit ErrorClass and optional metadata.
type ClassifiedError struct {
	Class        ErrorClass
	Reason       string
	RecheckAfter time.Duration
	OperationID  string
	Step         string
	WaitOnKey    Key
	Cause        error
}

func (e *ClassifiedError) Error() string {
	if e == nil {
		return ""
	}
	if e.Reason != "" && e.Cause != nil {
		return fmt.Sprintf("reconcile %s (%s): %v", e.Class, e.Reason, e.Cause)
	}
	if e.Reason != "" {
		return fmt.Sprintf("reconcile %s: %s", e.Class, e.Reason)
	}
	if e.Cause != nil {
		return fmt.Sprintf("reconcile %s: %v", e.Class, e.Cause)
	}
	return fmt.Sprintf("reconcile %s", e.Class)
}

func (e *ClassifiedError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

// Transient wraps err as an explicitly retryable transient failure.
func Transient(err error) error {
	if err == nil {
		return nil
	}
	return &ClassifiedError{Class: ErrorClassTransient, Cause: err}
}

// Permanent wraps err as a non-retryable permanent failure for the current DesiredRevision.
func Permanent(err error) error {
	if err == nil {
		return nil
	}
	return &ClassifiedError{Class: ErrorClassPermanent, Cause: err}
}

// Conflict wraps err as a conditional write or stale-observation conflict.
func Conflict(err error) error {
	if err == nil {
		err = ErrVersionConflict
	}
	return &ClassifiedError{Class: ErrorClassConflict, Cause: err}
}

// BlockedErr wraps err (or creates a blocked error) indicating a prerequisite is not yet ready.
func BlockedErr(reason string, recheckAfter time.Duration, cause error) error {
	return &ClassifiedError{
		Class:        ErrorClassBlocked,
		Reason:       strings.TrimSpace(reason),
		RecheckAfter: recheckAfter,
		Cause:        cause,
	}
}

// UncertainErr wraps cause as an uncertain external operation outcome.
func UncertainErr(opID, step string, cause error) error {
	return &ClassifiedError{
		Class:       ErrorClassUncertain,
		OperationID: strings.TrimSpace(opID),
		Step:        strings.TrimSpace(step),
		Cause:       cause,
	}
}

// IsTransient reports whether err is classified as transient.
func IsTransient(err error) bool {
	var ce *ClassifiedError
	return errors.As(err, &ce) && ce.Class == ErrorClassTransient
}

// IsPermanent reports whether err is classified as permanent.
func IsPermanent(err error) bool {
	var ce *ClassifiedError
	return errors.As(err, &ce) && ce.Class == ErrorClassPermanent
}

// IsConflict reports whether err is a conditional write or revision conflict.
func IsConflict(err error) bool {
	if errors.Is(err, ErrVersionConflict) || errors.Is(err, ErrIncarnationMismatch) {
		return true
	}
	var ce *ClassifiedError
	return errors.As(err, &ce) && ce.Class == ErrorClassConflict
}

// IsUncertain reports whether err indicates an uncertain external side effect.
func IsUncertain(err error) bool {
	if errors.Is(err, ErrUncertainEffectPending) {
		return true
	}
	var ce *ClassifiedError
	return errors.As(err, &ce) && ce.Class == ErrorClassUncertain
}

// PanicError captures a panic recovered at a user callback boundary.
type PanicError struct {
	Key        Key
	Boundary   string
	Value      any
	StackBrief string
}

func (e *PanicError) Error() string {
	return fmt.Sprintf("reconcile: panic recovered in %s for key %q: %v", e.Boundary, e.Key.String(), e.Value)
}

// ShutdownTimeoutError is returned when Shutdown expires while one or more uncooperative
// user callbacks are still running.
type ShutdownTimeoutError struct {
	Cause     error
	StuckKeys []Key
}

func (e *ShutdownTimeoutError) Error() string {
	names := make([]string, len(e.StuckKeys))
	for i, k := range e.StuckKeys {
		names[i] = k.String()
	}
	return fmt.Sprintf("%s: %v (in-flight keys: [%s])", ErrShutdownTimeout.Error(), e.Cause, strings.Join(names, ", "))
}

func (e *ShutdownTimeoutError) Unwrap() error {
	return errors.Join(ErrShutdownTimeout, e.Cause)
}

// DeriveOperationID computes a deterministic, collision-resistant operation identity
// from a resource Key, its lifecycle Incarnation, its DesiredRevision, and the logical step name.
// Retrying the same step for the same (Key, Incarnation, DesiredRevision) yields the exact same ID,
// whereas a recreated resource (new Incarnation) or updated spec (new DesiredRevision) yields a new ID.
func DeriveOperationID(key Key, incarnation, desiredRevision, step string) string {
	cleanStep := strings.TrimSpace(step)
	if cleanStep == "" {
		cleanStep = "op"
	}
	var sb strings.Builder
	for i := 0; i < len(cleanStep) && sb.Len() < 24; i++ {
		c := cleanStep[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_' {
			sb.WriteByte(c)
		} else {
			sb.WriteByte('_')
		}
	}
	prefix := sb.String()
	if prefix == "" {
		prefix = "op"
	}

	h := sha256.New()
	_, _ = h.Write([]byte(key.String()))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(strings.TrimSpace(incarnation)))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(strings.TrimSpace(desiredRevision)))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(cleanStep))
	sum := h.Sum(nil)
	return "op_" + prefix + "_" + hex.EncodeToString(sum[:12])
}

// CASCondition specifies expected version and incarnation preconditions for a conditional write.
type CASCondition struct {
	ExpectedIncarnation string
	ActualIncarnation   string
	ExpectedVersion     string
	ActualVersion       string
	MinFencingToken     uint64
	AttemptFencingToken uint64
}

// VerifyConditions checks incarnation identity, optimistic concurrency version, and fencing token
// preconditions before applying an external write.
func VerifyConditions(cond CASCondition) error {
	if cond.ExpectedIncarnation != "" && cond.ActualIncarnation != "" && cond.ExpectedIncarnation != cond.ActualIncarnation {
		return fmt.Errorf("%w: expected incarnation %q, observed %q", ErrIncarnationMismatch, cond.ExpectedIncarnation, cond.ActualIncarnation)
	}
	if cond.ExpectedVersion != "" && cond.ExpectedVersion != cond.ActualVersion {
		return fmt.Errorf("%w: expected version %q, actual %q", ErrVersionConflict, cond.ExpectedVersion, cond.ActualVersion)
	}
	if cond.MinFencingToken > 0 && cond.AttemptFencingToken < cond.MinFencingToken {
		return fmt.Errorf("%w: attempt fencing token %d is older than resource token %d", ErrVersionConflict, cond.AttemptFencingToken, cond.MinFencingToken)
	}
	return nil
}

// Clock abstracts time measurement so reconciliation timing, backoff, retry budgets,
// and idle eviction can be tested deterministically without real wall-clock sleeps.
type Clock interface {
	Now() time.Time
}

// RealClock is the default production Clock backed by time.Now().UTC().
type RealClock struct{}

// Now returns the current UTC time.
func (RealClock) Now() time.Time {
	return time.Now().UTC()
}

// ManualClock is a thread-safe controllable Clock for deterministic testing.
// Advancing the clock automatically notifies any registered Engine timer loops.
type ManualClock struct {
	mu        sync.RWMutex
	now       time.Time
	listeners []func(time.Time)
}

// NewManualClock creates a ManualClock initialized to initial (or 2026-01-01T00:00:00Z if zero).
func NewManualClock(initial time.Time) *ManualClock {
	if initial.IsZero() {
		initial = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	}
	return &ManualClock{now: initial.UTC()}
}

// Now returns the current simulated UTC time.
func (c *ManualClock) Now() time.Time {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.now
}

// Advance moves the simulated clock forward by d and notifies registered listeners.
func (c *ManualClock) Advance(d time.Duration) time.Time {
	c.mu.Lock()
	c.now = c.now.Add(d)
	cur := c.now
	cbs := make([]func(time.Time), len(c.listeners))
	copy(cbs, c.listeners)
	c.mu.Unlock()
	for _, fn := range cbs {
		if fn != nil {
			fn(cur)
		}
	}
	return cur
}

// Set sets the simulated clock to t and notifies registered listeners.
func (c *ManualClock) Set(t time.Time) {
	c.mu.Lock()
	c.now = t.UTC()
	cur := c.now
	cbs := make([]func(time.Time), len(c.listeners))
	copy(cbs, c.listeners)
	c.mu.Unlock()
	for _, fn := range cbs {
		if fn != nil {
			fn(cur)
		}
	}
}

func (c *ManualClock) subscribe(fn func(time.Time)) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.listeners = append(c.listeners, fn)
}

// sanitizeDiagnostic bounds diagnostic string length and redacts obvious inline credentials
// so inspection snapshots and telemetry hooks never retain secrets or unbounded payloads.
func sanitizeDiagnostic(raw string, maxBytes int) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if maxBytes <= 0 {
		maxBytes = 512
	}
	lower := strings.ToLower(s)
	for _, marker := range []string{"password=", "secret=", "token=", "api_key=", "apikey=", "authorization: bearer ", "bearer "} {
		idx := strings.Index(lower, marker)
		for idx >= 0 {
			valStart := idx + len(marker)
			valEnd := valStart
			for valEnd < len(s) && s[valEnd] != ' ' && s[valEnd] != ',' && s[valEnd] != ';' && s[valEnd] != '"' && s[valEnd] != '\'' && s[valEnd] != '&' {
				valEnd++
			}
			if valEnd > valStart {
				s = s[:valStart] + "[REDACTED]" + s[valEnd:]
				lower = strings.ToLower(s)
			}
			next := strings.Index(lower[valStart:], marker)
			if next < 0 {
				break
			}
			idx = valStart + next
		}
	}
	if len(s) > maxBytes {
		return s[:maxBytes] + "...(truncated)"
	}
	return s
}
