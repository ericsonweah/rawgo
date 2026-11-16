package scheduler

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Sentinel errors returned by package scheduler.
var (
	ErrInvalidDefinition       = errors.New("scheduler: invalid schedule definition")
	ErrInvalidCronExpression   = errors.New("scheduler: invalid cron expression")
	ErrImpossibleCalendarDate  = errors.New("scheduler: cron expression specifies an impossible calendar date")
	ErrInvalidTimeZone         = errors.New("scheduler: invalid or unknown time zone")
	ErrDuplicateSchedule       = errors.New("scheduler: schedule ID or name already exists")
	ErrScheduleNotFound        = errors.New("scheduler: schedule not found")
	ErrUnregisteredHandler     = errors.New("scheduler: no handler or dispatcher registered for task")
	ErrSchedulerClosed         = errors.New("scheduler: scheduler has been shut down")
	ErrSchedulerNotRunning     = errors.New("scheduler: scheduler is not running")
	ErrCapacityExceeded        = errors.New("scheduler: active or pending execution capacity exceeded")
	ErrOverlapSkipped          = errors.New("scheduler: occurrence skipped due to active overlapping execution")
	ErrSchedulePaused          = errors.New("scheduler: schedule is paused")
	ErrShutdownTimeout         = errors.New("scheduler: graceful shutdown drain deadline exceeded with active executions")
	ErrCorruptState            = errors.New("scheduler: corrupt or malformed persisted state")
	ErrUnsupportedStateVersion = errors.New("scheduler: unsupported persisted state format version")
	ErrStorageLocked           = errors.New("scheduler: durable storage directory is locked by another instance")
	ErrLeaseNotAcquired        = errors.New("scheduler: distributed lease not acquired for occurrence")
	ErrStaleFencingToken       = errors.New("scheduler: stale or invalid fencing token rejected")
	ErrScheduleDependencyCycle = errors.New("scheduler: schedule dependency cycle detected")
)

// ScheduleKind identifies the recurrence or one-shot semantics of a [Definition].
type ScheduleKind string

const (
	// KindOneTimeAt runs once at a specific target [Definition.RunAt] instant.
	KindOneTimeAt ScheduleKind = "one_time_at"
	// KindOneTimeDelay runs once after [Definition.Delay] elapses from registration
	// (or from [Definition.RunAt] if non-zero).
	KindOneTimeDelay ScheduleKind = "one_time_delay"
	// KindFixedRate runs repeatedly at a nominal interval [Definition.Interval]
	// anchored to scheduled occurrence times (t0, t0+d, t0+2d, ...).
	KindFixedRate ScheduleKind = "fixed_rate"
	// KindFixedDelay runs repeatedly with [Definition.Interval] measured from the
	// completion of the previous execution attempt.
	KindFixedDelay ScheduleKind = "fixed_delay"
	// KindCron runs repeatedly according to a calendar cron expression
	// ([Definition.CronExpr]) evaluated in [Definition.TimeZone].
	KindCron ScheduleKind = "cron"
	// KindDependency runs exclusively when triggered by parent schedule completion
	// ([Definition.TriggerAfterSuccessOf] / [Scheduler.RegisterDependency]) or manual [Scheduler.Trigger].
	KindDependency ScheduleKind = "dependency"
)

// OverlapPolicy governs what happens when a schedule becomes due while an earlier
// execution attempt of the same schedule is still active.
type OverlapPolicy string

const (
	// OverlapSkip (default) skips the newly due occurrence and increments
	// SkippedOverlapCount when an earlier execution is still running.
	OverlapSkip OverlapPolicy = "skip"
	// OverlapAllow permits concurrent executions of the same schedule up to
	// [Definition.MaxConcurrent] and global scheduler capacity.
	OverlapAllow OverlapPolicy = "allow"
	// OverlapDefer queues due occurrences in a bounded per-schedule FIFO queue
	// (up to [Definition.MaxPendingOccurrences]) to run sequentially after the
	// active execution finishes.
	OverlapDefer OverlapPolicy = "defer"
	// OverlapCoalesce merges one or more overlapping due occurrences into a single
	// pending occurrence (incrementing CoalescedCount) that runs once immediately
	// after the active execution finishes.
	OverlapCoalesce OverlapPolicy = "coalesce"
	// OverlapReplace requests cooperative context cancellation on the currently
	// running execution attempt and waits until that handler actually exits before
	// starting the replacement occurrence. Cancellation is never assumed to mean
	// immediate termination.
	OverlapReplace OverlapPolicy = "replace"
)

// MisfirePolicy governs how overdue occurrences are handled after downtime,
// process suspension, overload, clock jump, or schedule resume.
type MisfirePolicy string

const (
	// MisfireSkip (default) skips overdue missed slots, increments
	// SkippedMisfireCount, and advances NextRunAt to the next future occurrence.
	MisfireSkip MisfirePolicy = "skip"
	// MisfireCoalesce collapses all missed slots within [Definition.MaxCatchUpAge]
	// into a single immediate recovery occurrence with CoalescedCount set to the
	// number of coalesced slots.
	MisfireCoalesce MisfirePolicy = "coalesce"
	// MisfireCatchUp replays missed slots in chronological order bounded by
	// [Definition.MaxCatchUpCount] and [Definition.MaxCatchUpAge].
	MisfireCatchUp MisfirePolicy = "catch_up"
)

// CronDOMDOWMode controls how a cron expression is evaluated when both the
// Day-of-Month (field 3) and Day-of-Week (field 5) fields are restricted (not '*' or '?').
type CronDOMDOWMode string

const (
	// DOMDOWOr (default) follows standard POSIX/Vixie cron semantics: when both
	// Day-of-Month and Day-of-Week are restricted, a date matches if EITHER matches.
	DOMDOWOr CronDOMDOWMode = "or"
	// DOMDOWAnd requires BOTH Day-of-Month and Day-of-Week to match when both are
	// restricted (useful for expressions like "Friday the 13th").
	DOMDOWAnd CronDOMDOWMode = "and"
)

// DSTPolicy controls how calendar ([KindCron]) schedules behave across Daylight
// Saving Time (DST) transitions in local IANA time zones.
type DSTPolicy string

const (
	// DSTSkipForwardRunOnce (default) coalesces nonexistent local times during a
	// spring-forward gap to fire once at the transition boundary (e.g. 03:00 EDT),
	// and runs repeated local times during a fall-back fold only on the first pass.
	DSTSkipForwardRunOnce DSTPolicy = "skip_forward_run_once"
	// DSTSkipNonexistent skips nonexistent local times during a spring-forward gap
	// entirely, and runs repeated local times during a fall-back fold on the first pass.
	DSTSkipNonexistent DSTPolicy = "skip_nonexistent"
	// DSTRepeatFold coalesces nonexistent spring-forward times to the transition
	// boundary and runs on BOTH passes of a repeated local time during a fall-back fold.
	DSTRepeatFold DSTPolicy = "repeat_fold"
)

// AdmissionPolicy governs behavior when global active executions reach
// [Options.MaxActiveExecutions].
type AdmissionPolicy string

const (
	// AdmissionQueue queues ready occurrences up to [Options.MaxPendingTotal]
	// and rejects excess occurrences with [OccurrenceRejectedCapacity].
	AdmissionQueue AdmissionPolicy = "queue"
	// AdmissionReject immediately rejects occurrences when all global execution
	// slots are busy.
	AdmissionReject AdmissionPolicy = "reject"
)

// ExecutionMode specifies how a schedule executes due occurrences.
type ExecutionMode string

const (
	// ExecutionModeAuto (default) invokes a registered direct [HandlerFunc] if
	// present, or falls back to the configured [Dispatcher] if one is set.
	ExecutionModeAuto ExecutionMode = "auto"
	// ExecutionModeDirect requires a direct [HandlerFunc].
	ExecutionModeDirect ExecutionMode = "direct"
	// ExecutionModeDispatch dispatches due occurrences exclusively through the
	// configured [Dispatcher] extension point.
	ExecutionModeDispatch ExecutionMode = "dispatch"
)

// TriggerSource identifies why an [Occurrence] was created.
type TriggerSource string

const (
	TriggerScheduled         TriggerSource = "scheduled"
	TriggerManual            TriggerSource = "manual"
	TriggerRecoveryCoalesced TriggerSource = "recovery_coalesced"
	TriggerRecoveryCatchUp   TriggerSource = "recovery_catch_up"
	TriggerDeferredOverlap   TriggerSource = "deferred_overlap"
	TriggerDependencyChain   TriggerSource = "dependency_chain"
)

// OccurrenceState describes the lifecycle state of a scheduled [Occurrence].
type OccurrenceState string

const (
	OccurrencePending          OccurrenceState = "pending"
	OccurrenceRunning          OccurrenceState = "running"
	OccurrenceDispatched       OccurrenceState = "dispatched"
	OccurrenceSucceeded        OccurrenceState = "succeeded"
	OccurrenceFailed           OccurrenceState = "failed"
	OccurrenceSkippedOverlap   OccurrenceState = "skipped_overlap"
	OccurrenceSkippedMisfire   OccurrenceState = "skipped_misfire"
	OccurrenceRejectedCapacity OccurrenceState = "rejected_capacity"
	OccurrenceCanceled         OccurrenceState = "canceled"
	OccurrenceUncertain        OccurrenceState = "uncertain"
)

// AttemptOutcome describes the result of a single [Attempt].
type AttemptOutcome string

const (
	AttemptRunning    AttemptOutcome = "running"
	AttemptSucceeded  AttemptOutcome = "succeeded"
	AttemptDispatched AttemptOutcome = "dispatched"
	AttemptFailed     AttemptOutcome = "failed"
	AttemptPanicked   AttemptOutcome = "panicked"
	AttemptCanceled   AttemptOutcome = "canceled"
	AttemptTimedOut   AttemptOutcome = "timed_out"
	AttemptUncertain  AttemptOutcome = "uncertain"
)

// ScheduleStatus describes the operational status of a registered [Definition].
type ScheduleStatus string

const (
	StatusActive              ScheduleStatus = "active"
	StatusPaused              ScheduleStatus = "paused"
	StatusCompleted           ScheduleStatus = "completed"
	StatusUnregisteredHandler ScheduleStatus = "unregistered_handler"
)

// RecoveryMode controls how durable state loading handles corrupted or torn WAL records.
type RecoveryMode string

const (
	// RecoveryTolerateTruncatedTail (default) repairs a torn/truncated final WAL
	// line caused by an interrupted write on crash while rejecting corruption in
	// earlier records or snapshots.
	RecoveryTolerateTruncatedTail RecoveryMode = "tolerate_truncated_tail"
	// RecoveryStrict fails startup on any malformed or checksum-mismatched WAL
	// line or snapshot.
	RecoveryStrict RecoveryMode = "strict"
)

// RetryPolicy configures bounded within-occurrence retry attempts when a direct
// handler returns an error. Occurrence retries are distinct from schedule recurrence.
type RetryPolicy struct {
	// MaxAttempts is the total number of attempts per occurrence (1 = no retry).
	MaxAttempts int `json:"max_attempts"`
	// InitialBackoff is the delay before the second attempt.
	InitialBackoff time.Duration `json:"initial_backoff"`
	// MaxBackoff caps exponential retry backoff.
	MaxBackoff time.Duration `json:"max_backoff"`
	// Multiplier scales backoff after each failed attempt (default 2.0).
	Multiplier float64 `json:"multiplier"`
	// AllowDispatchRetries permits retrying Dispatcher.Dispatch calls when
	// ExecutionModeDispatch is used. False by default to avoid multiplying
	// scheduler retries with downstream queue retries.
	AllowDispatchRetries bool `json:"allow_dispatch_retries,omitempty"`
}

// Definition is a declarative schedule definition.
type Definition struct {
	// ID is the stable unique schedule identifier. If empty, defaults to Name.
	ID string `json:"id"`
	// Name is the human-readable schedule name. If empty, defaults to ID.
	Name string `json:"name"`
	// TaskName binds this schedule to a registered HandlerFunc or Dispatcher task.
	// If empty, defaults to ID.
	TaskName string `json:"task_name"`
	// Kind selects the schedule type (one_time_at, one_time_delay, fixed_rate, fixed_delay, cron).
	// If empty, inferred from CronExpr, Interval, Delay, or RunAt.
	Kind ScheduleKind `json:"kind"`
	// RunAt is the target execution time for KindOneTimeAt, or an optional initial
	// anchor timestamp for recurring schedules.
	RunAt time.Time `json:"run_at,omitempty"`
	// Delay is the wait duration for KindOneTimeDelay, or optional initial delay
	// before a fixed-rate or fixed-delay schedule starts.
	Delay time.Duration `json:"delay,omitempty"`
	// Interval is the recurrence period for KindFixedRate and KindFixedDelay.
	Interval time.Duration `json:"interval,omitempty"`
	// CronExpr is the cron expression for KindCron.
	CronExpr string `json:"cron_expr,omitempty"`
	// Cron is a convenience alias for CronExpr when constructing a Definition literal.
	Cron string `json:"-"`
	// CronSeconds enables 6-field second-precision cron parsing ("sec min hour dom month dow").
	CronSeconds bool `json:"cron_seconds,omitempty"`
	// TimeZone is the IANA time zone name (e.g. "UTC", "America/New_York") or fixed
	// offset ("UTC+02:00"). Empty uses the Scheduler's DefaultTimeZone ("UTC").
	TimeZone string `json:"time_zone,omitempty"`
	// DOMDOWMode controls DOM/DOW matching when both are restricted (default DOMDOWOr).
	DOMDOWMode CronDOMDOWMode `json:"dom_dow_mode,omitempty"`
	// DSTPolicy controls DST spring-forward and fall-back handling (default DSTSkipForwardRunOnce).
	DSTPolicy DSTPolicy `json:"dst_policy,omitempty"`
	// Jitter adds a random duration in [0, Jitter) to each scheduled occurrence time.
	Jitter time.Duration `json:"jitter,omitempty"`
	// OverlapPolicy governs concurrent due occurrences (default OverlapSkip).
	OverlapPolicy OverlapPolicy `json:"overlap_policy,omitempty"`
	// SkipIfRunning is a convenience boolean that selects OverlapSkip when true.
	SkipIfRunning bool `json:"-"`
	// MaxConcurrent bounds concurrent runs when OverlapPolicy is OverlapAllow (default 2).
	MaxConcurrent int `json:"max_concurrent,omitempty"`
	// MaxPendingOccurrences bounds deferred runs when OverlapPolicy is OverlapDefer (default 1).
	MaxPendingOccurrences int `json:"max_pending_occurrences,omitempty"`
	// MisfirePolicy governs missed-run recovery after downtime or pause (default MisfireSkip).
	MisfirePolicy MisfirePolicy `json:"misfire_policy,omitempty"`
	// MisfireThreshold is the grace duration beyond which a late slot is treated as a misfire.
	MisfireThreshold time.Duration `json:"misfire_threshold,omitempty"`
	// MaxCatchUpCount bounds how many missed slots MisfireCatchUp replays (default 10).
	MaxCatchUpCount int `json:"max_catch_up_count,omitempty"`
	// MaxCatchUpAge bounds the maximum age of missed slots eligible for MisfireCoalesce or MisfireCatchUp (default 24h).
	MaxCatchUpAge time.Duration `json:"max_catch_up_age,omitempty"`
	// Timeout is the per-attempt context timeout (default 30s).
	Timeout time.Duration `json:"timeout,omitempty"`
	// RetryPolicy configures bounded within-occurrence retries on handler failure.
	RetryPolicy RetryPolicy `json:"retry_policy,omitempty"`
	// ExecutionMode selects direct execution vs external Dispatcher (default ExecutionModeAuto).
	ExecutionMode ExecutionMode `json:"execution_mode,omitempty"`
	// RecoverInterrupted controls whether an execution interrupted by a process crash
	// (marked OccurrenceUncertain on recovery) should also schedule an immediate
	// recovery occurrence. False by default to prevent duplicate non-idempotent side effects.
	RecoverInterrupted bool `json:"recover_interrupted,omitempty"`
	// Paused starts the schedule in a paused state when true.
	Paused bool `json:"paused,omitempty"`
	// OnOneServer ensures that when running across a multi-node cluster with a
	// configured LeaseCoordinator / ClusterLeaseCoordinator, each scheduled occurrence
	// executes on at most one server across the cluster.
	OnOneServer bool `json:"on_one_server,omitempty"`
	// LeaseTTL overrides Options.LeaseTTL for this schedule's distributed singleton lock.
	LeaseTTL time.Duration `json:"lease_ttl,omitempty"`
	// CalendarName binds an optional registered HolidayCalendar (via Scheduler.RegisterCalendar
	// or Options.Calendars) to skip or shift occurrences landing on excluded holidays/weekdays.
	CalendarName string `json:"calendar_name,omitempty"`
	// TriggerAfterSuccessOf declares parent schedule IDs (or names) whose AttemptSucceeded
	// completion automatically fires an occurrence of this schedule (TriggerDependencyChain).
	TriggerAfterSuccessOf []string `json:"trigger_after_success_of,omitempty"`
	// OnSuccessTrigger declares downstream child schedule IDs (or names) to fire automatically
	// whenever this schedule completes an occurrence with AttemptSucceeded.
	OnSuccessTrigger []string `json:"on_success_trigger,omitempty"`
	// Durable persists this schedule when durable storage is configured on the Scheduler.
	// Defaults to true when durable storage is enabled unless EphemeralOnly is set.
	EphemeralOnly bool `json:"ephemeral_only,omitempty"`
	// Args holds non-sensitive task metadata passed to the handler or dispatcher.
	// Sensitive keys are redacted in diagnostic snapshots.
	Args map[string]string `json:"args,omitempty"`
	// Handler is an optional in-memory callback registered alongside Definition.
	// Not serialized to disk; durable schedules bind handlers via TaskName.
	Handler HandlerFunc `json:"-"`
	// Fn is a convenience simple callback (`func(ctx context.Context) error`) wrapped into Handler.
	Fn func(ctx context.Context) error `json:"-"`
}

// WithOnOneServer returns a copy of Definition marked to execute on at most one server per occurrence across a cluster.
func (d Definition) WithOnOneServer(ttl ...time.Duration) Definition {
	d.OnOneServer = true
	if len(ttl) > 0 && ttl[0] > 0 {
		d.LeaseTTL = ttl[0]
	}
	return d
}

// Occurrence represents a single scheduled or manually triggered occurrence of a [Definition].
type Occurrence struct {
	ID                   string          `json:"id"`
	ScheduleID           string          `json:"schedule_id"`
	ScheduleName         string          `json:"schedule_name"`
	TaskName             string          `json:"task_name"`
	Sequence             uint64          `json:"sequence"`
	NominalTime          time.Time       `json:"nominal_time"`
	ScheduledTime        time.Time       `json:"scheduled_time"`
	TriggerSource        TriggerSource   `json:"trigger_source"`
	CoalescedCount       int             `json:"coalesced_count"`
	FencingToken         uint64          `json:"fencing_token,omitempty"`
	ParentScheduleID     string          `json:"parent_schedule_id,omitempty"`
	ParentOccurrenceID   string          `json:"parent_occurrence_id,omitempty"`
	ParentIdempotencyKey string          `json:"parent_idempotency_key,omitempty"`
	State                OccurrenceState `json:"state"`
	Attempts             int             `json:"attempts"`
	LastError            string          `json:"last_error,omitempty"`
	CreatedAt            time.Time       `json:"created_at"`
	CompletedAt          time.Time       `json:"completed_at,omitempty"`
}

// Attempt represents a single execution invocation for an [Occurrence].
type Attempt struct {
	AttemptID     string         `json:"attempt_id"`
	OccurrenceID  string         `json:"occurrence_id"`
	ScheduleID    string         `json:"schedule_id"`
	ScheduleName  string         `json:"schedule_name"`
	TaskName      string         `json:"task_name"`
	Sequence      uint64         `json:"sequence"`
	AttemptNumber int            `json:"attempt_number"`
	TriggerSource TriggerSource  `json:"trigger_source"`
	NominalTime   time.Time      `json:"nominal_time"`
	ScheduledTime time.Time      `json:"scheduled_time"`
	StartedAt     time.Time      `json:"started_at"`
	FinishedAt    time.Time      `json:"finished_at,omitempty"`
	SchedulingLag time.Duration  `json:"scheduling_lag"`
	Duration      time.Duration  `json:"duration"`
	Outcome       AttemptOutcome `json:"outcome"`
	Error         string         `json:"error,omitempty"`
}

// ExecutionContext provides schedule, occurrence, and attempt metadata to a
// running [HandlerFunc].
type ExecutionContext struct {
	ScheduleID           string            `json:"schedule_id"`
	ScheduleName         string            `json:"schedule_name"`
	TaskName             string            `json:"task_name"`
	Kind                 ScheduleKind      `json:"kind"`
	OccurrenceID         string            `json:"occurrence_id"`
	AttemptID            string            `json:"attempt_id"`
	Sequence             uint64            `json:"sequence"`
	AttemptNumber        int               `json:"attempt_number"`
	MaxAttempts          int               `json:"max_attempts"`
	NominalTime          time.Time         `json:"nominal_time"`
	ScheduledTime        time.Time         `json:"scheduled_time"`
	StartedAt            time.Time         `json:"started_at"`
	SchedulingLag        time.Duration     `json:"scheduling_lag"`
	TriggerSource        TriggerSource     `json:"trigger_source"`
	CoalescedCount       int               `json:"coalesced_count"`
	FencingToken         uint64            `json:"fencing_token,omitempty"`
	ParentScheduleID     string            `json:"parent_schedule_id,omitempty"`
	ParentOccurrenceID   string            `json:"parent_occurrence_id,omitempty"`
	ParentIdempotencyKey string            `json:"parent_idempotency_key,omitempty"`
	IdempotencyKey       string            `json:"idempotency_key"`
	Args                 map[string]string `json:"args,omitempty"`
}

// HandlerFunc is the callback signature executed for due occurrences in direct mode.
type HandlerFunc func(ctx context.Context, exec ExecutionContext) error

// DispatchEnvelope is the serializable payload passed to a [Dispatcher] when a
// schedule occurrence is dispatched to an external worker pool or queue.
type DispatchEnvelope struct {
	OccurrenceID         string            `json:"occurrence_id"`
	ScheduleID           string            `json:"schedule_id"`
	ScheduleName         string            `json:"schedule_name"`
	TaskName             string            `json:"task_name"`
	Sequence             uint64            `json:"sequence"`
	NominalTime          time.Time         `json:"nominal_time"`
	ScheduledTime        time.Time         `json:"scheduled_time"`
	DispatchedAt         time.Time         `json:"dispatched_at"`
	TriggerSource        TriggerSource     `json:"trigger_source"`
	CoalescedCount       int               `json:"coalesced_count"`
	FencingToken         uint64            `json:"fencing_token,omitempty"`
	ParentScheduleID     string            `json:"parent_schedule_id,omitempty"`
	ParentOccurrenceID   string            `json:"parent_occurrence_id,omitempty"`
	ParentIdempotencyKey string            `json:"parent_idempotency_key,omitempty"`
	IdempotencyKey       string            `json:"idempotency_key"`
	Timeout              time.Duration     `json:"timeout"`
	Args                 map[string]string `json:"args,omitempty"`
}

// Dispatcher is the focused extension contract allowing consuming applications
// or MVC to forward due occurrences to an external executor or queue (such as
// rawgo-queue) while keeping rawgo-scheduler 100% independent of sibling modules.
type Dispatcher interface {
	Dispatch(ctx context.Context, env DispatchEnvelope) error
}

// DispatcherFunc adapts an ordinary function to the [Dispatcher] interface.
type DispatcherFunc func(ctx context.Context, env DispatchEnvelope) error

// Dispatch implements [Dispatcher].
func (f DispatcherFunc) Dispatch(ctx context.Context, env DispatchEnvelope) error {
	return f(ctx, env)
}

// LeaseToken represents a fenced distributed ownership token returned by a
// [LeaseCoordinator].
type LeaseToken struct {
	OwnerID      string    `json:"owner_id"`
	ScheduleID   string    `json:"schedule_id"`
	OccurrenceID string    `json:"occurrence_id,omitempty"`
	FenceToken   uint64    `json:"fence_token"`
	FencingToken uint64    `json:"fencing_token,omitempty"`
	ExpiresAt    time.Time `json:"expires_at"`
}

// LeaseCoordinator is an optional extension contract for multi-host deployments
// that require distributed coordination before firing an occurrence.
// Built-in overlap protection coordinates a single scheduler instance on one host.
type LeaseCoordinator interface {
	Acquire(ctx context.Context, scheduleID, occurrenceID string, ttl time.Duration) (LeaseToken, bool, error)
	Renew(ctx context.Context, token LeaseToken, ttl time.Duration) (LeaseToken, error)
	Release(ctx context.Context, token LeaseToken) error
}

// EventType identifies an observability lifecycle event emitted by [Scheduler].
type EventType string

const (
	EventScheduleRegistered   EventType = "scheduler.schedule.registered"
	EventScheduleUpdated      EventType = "scheduler.schedule.updated"
	EventSchedulePaused       EventType = "scheduler.schedule.paused"
	EventScheduleResumed      EventType = "scheduler.schedule.resumed"
	EventScheduleRemoved      EventType = "scheduler.schedule.removed"
	EventOccurrenceScheduled  EventType = "scheduler.occurrence.scheduled"
	EventOccurrenceStarted    EventType = "scheduler.occurrence.started"
	EventOccurrenceCompleted  EventType = "scheduler.occurrence.completed"
	EventOccurrenceDispatched EventType = "scheduler.occurrence.dispatched"
	EventOccurrenceFailed     EventType = "scheduler.occurrence.failed"
	EventOccurrenceCanceled   EventType = "scheduler.occurrence.canceled"
	EventOccurrenceSkipped    EventType = "scheduler.occurrence.skipped"
	EventOccurrenceMisfired   EventType = "scheduler.occurrence.misfired"
	EventOccurrenceRejected   EventType = "scheduler.occurrence.rejected"
	EventOccurrenceUncertain  EventType = "scheduler.occurrence.uncertain"
	EventUnregisteredHandler  EventType = "scheduler.handler.unregistered"
	EventPersistenceError     EventType = "scheduler.persistence.error"
	EventRecoveryCompleted    EventType = "scheduler.recovery.completed"
)

// Event carries structured, redacted telemetry for an [Observer].
type Event struct {
	Type           EventType      `json:"type"`
	Timestamp      time.Time      `json:"timestamp"`
	ScheduleID     string         `json:"schedule_id,omitempty"`
	ScheduleName   string         `json:"schedule_name,omitempty"`
	TaskName       string         `json:"task_name,omitempty"`
	OccurrenceID   string         `json:"occurrence_id,omitempty"`
	AttemptID      string         `json:"attempt_id,omitempty"`
	Sequence       uint64         `json:"sequence,omitempty"`
	AttemptNumber  int            `json:"attempt_number,omitempty"`
	TriggerSource  TriggerSource  `json:"trigger_source,omitempty"`
	CoalescedCount int            `json:"coalesced_count,omitempty"`
	SchedulingLag  time.Duration  `json:"scheduling_lag,omitempty"`
	Duration       time.Duration  `json:"duration,omitempty"`
	Outcome        AttemptOutcome `json:"outcome,omitempty"`
	Reason         string         `json:"reason,omitempty"`
	Error          string         `json:"error,omitempty"`
}

// Observer receives synchronous, non-blocking notifications of scheduler events.
type Observer func(event Event)

// ScheduleInfo is an immutable inspection snapshot of a registered schedule's
// definition, current runtime state, counters, and bounded attempt history.
type ScheduleInfo struct {
	Definition              Definition     `json:"definition"`
	Version                 uint64         `json:"version"`
	Status                  ScheduleStatus `json:"status"`
	HandlerRegistered       bool           `json:"handler_registered"`
	ActiveRuns              int            `json:"active_runs"`
	PendingOccurrences      int            `json:"pending_occurrences"`
	Sequence                uint64         `json:"sequence"`
	NextRunAt               time.Time      `json:"next_run_at,omitempty"`
	LastNominalAt           time.Time      `json:"last_nominal_at,omitempty"`
	LastRunAt               time.Time      `json:"last_run_at,omitempty"`
	LastCompletedAt         time.Time      `json:"last_completed_at,omitempty"`
	LastDuration            time.Duration  `json:"last_duration,omitempty"`
	LastSchedulingLag       time.Duration  `json:"last_scheduling_lag,omitempty"`
	LastOutcome             AttemptOutcome `json:"last_outcome,omitempty"`
	LastError               string         `json:"last_error,omitempty"`
	ScheduledCount          int64          `json:"scheduled_count"`
	StartedCount            int64          `json:"started_count"`
	CompletedCount          int64          `json:"completed_count"`
	DispatchedCount         int64          `json:"dispatched_count"`
	FailedCount             int64          `json:"failed_count"`
	PanickedCount           int64          `json:"panicked_count"`
	CanceledCount           int64          `json:"canceled_count"`
	TimedOutCount           int64          `json:"timed_out_count"`
	RetryAttemptsCount      int64          `json:"retry_attempts_count"`
	SkippedOverlapCount     int64          `json:"skipped_overlap_count"`
	DeferredOverlapCount    int64          `json:"deferred_overlap_count"`
	CoalescedOverlapCount   int64          `json:"coalesced_overlap_count"`
	ReplacedOverlapCount    int64          `json:"replaced_overlap_count"`
	SkippedMisfireCount     int64          `json:"skipped_misfire_count"`
	CoalescedMisfireCount   int64          `json:"coalesced_misfire_count"`
	CatchUpCount            int64          `json:"catch_up_count"`
	RejectedCapacityCount   int64          `json:"rejected_capacity_count"`
	UncertainCount          int64          `json:"uncertain_count"`
	UnregisteredHandlerHits int64          `json:"unregistered_handler_hits"`
	RecentOccurrences       []Occurrence   `json:"recent_occurrences,omitempty"`
	RecentAttempts          []Attempt      `json:"recent_attempts,omitempty"`
}

// Metrics is a point-in-time aggregate telemetry snapshot across the entire [Scheduler].
type Metrics struct {
	State                  string        `json:"state"`
	Durable                bool          `json:"durable"`
	DefaultTimeZone        string        `json:"default_time_zone"`
	RegisteredSchedules    int           `json:"registered_schedules"`
	ActiveSchedules        int           `json:"active_schedules"`
	PausedSchedules        int           `json:"paused_schedules"`
	CompletedSchedules     int           `json:"completed_schedules"`
	ActiveExecutions       int           `json:"active_executions"`
	MaxActiveExecutions    int           `json:"max_active_executions"`
	PendingOccurrences     int           `json:"pending_occurrences"`
	MaxPendingTotal        int           `json:"max_pending_total"`
	TotalScheduled         int64         `json:"total_scheduled"`
	TotalStarted           int64         `json:"total_started"`
	TotalCompleted         int64         `json:"total_completed"`
	TotalDispatched        int64         `json:"total_dispatched"`
	TotalFailed            int64         `json:"total_failed"`
	TotalPanicked          int64         `json:"total_panicked"`
	TotalCanceled          int64         `json:"total_canceled"`
	TotalTimedOut          int64         `json:"total_timed_out"`
	TotalRetries           int64         `json:"total_retries"`
	TotalSkippedOverlap    int64         `json:"total_skipped_overlap"`
	TotalDeferredOverlap   int64         `json:"total_deferred_overlap"`
	TotalCoalescedOverlap  int64         `json:"total_coalesced_overlap"`
	TotalReplacedOverlap   int64         `json:"total_replaced_overlap"`
	TotalSkippedMisfire    int64         `json:"total_skipped_misfire"`
	TotalCoalescedMisfire  int64         `json:"total_coalesced_misfire"`
	TotalCatchUp           int64         `json:"total_catch_up"`
	TotalRejectedCapacity  int64         `json:"total_rejected_capacity"`
	TotalUncertain         int64         `json:"total_uncertain"`
	TotalUnregisteredHits  int64         `json:"total_unregistered_hits"`
	TotalPersistenceErrors int64         `json:"total_persistence_errors"`
	TotalLeaseRejections   int64         `json:"total_lease_rejections"`
	LastSchedulingLag      time.Duration `json:"last_scheduling_lag"`
	MaxSchedulingLag       time.Duration `json:"max_scheduling_lag"`
	LastExecutionDuration  time.Duration `json:"last_execution_duration"`
	MaxExecutionDuration   time.Duration `json:"max_execution_duration"`
}

// RecoveryReport summarizes durable state reconstruction performed when opening
// a [Scheduler] with durable storage enabled.
type RecoveryReport struct {
	StorageDir              string   `json:"storage_dir"`
	SnapshotLoaded          bool     `json:"snapshot_loaded"`
	WALRecordsReplayed      int      `json:"wal_records_replayed"`
	CorruptTailRepaired     bool     `json:"corrupt_tail_repaired"`
	RestoredSchedules       int      `json:"restored_schedules"`
	UncertainExecutions     int      `json:"uncertain_executions"`
	UncertainScheduleIDs    []string `json:"uncertain_schedule_ids,omitempty"`
	UnregisteredScheduleIDs []string `json:"unregistered_schedule_ids,omitempty"`
}

// ShutdownDrainError is returned by [Scheduler.Shutdown] when the drain context
// expires while one or more execution attempts are still running. Those attempts
// have their contexts canceled and are recorded as [OccurrenceUncertain].
type ShutdownDrainError struct {
	Cause            error
	ActiveCount      int
	StuckScheduleIDs []string
}

func (e *ShutdownDrainError) Error() string {
	return fmt.Sprintf("scheduler: shutdown drain expired with %d execution(s) still running %v: %v",
		e.ActiveCount, e.StuckScheduleIDs, e.Cause)
}

func (e *ShutdownDrainError) Unwrap() error {
	return e.Cause
}

func (e *ShutdownDrainError) Is(target error) bool {
	return target == ErrShutdownTimeout
}

// ScheduledTask provides an ergonomic registration struct compatible with
// simple periodic/cron task definitions (such as MVC and OpsBoard tasks).
type ScheduledTask struct {
	ID            string
	Name          string
	TaskName      string
	Interval      time.Duration
	Cron          string
	TimeZone      string
	Jitter        time.Duration
	SkipIfRunning bool
	OnOneServer           bool
	LeaseTTL              time.Duration
	CalendarName          string
	TriggerAfterSuccessOf []string
	OnSuccessTrigger      []string
	OverlapPolicy         OverlapPolicy
	MisfirePolicy MisfirePolicy
	Timeout       time.Duration
	Durable       bool
	Args          map[string]string
	Fn            func(ctx context.Context) error
}

// WithOnOneServer returns a copy of ScheduledTask configured to execute on at most one server across a cluster per occurrence.
func (t ScheduledTask) WithOnOneServer(ttl ...time.Duration) ScheduledTask {
	t.OnOneServer = true
	if len(ttl) > 0 && ttl[0] > 0 {
		t.LeaseTTL = ttl[0]
	}
	return t
}

// TaskStats provides a concise per-task summary snapshot.
type TaskStats struct {
	ID             string         `json:"id"`
	Name           string         `json:"name"`
	Kind           ScheduleKind   `json:"kind"`
	Status         ScheduleStatus `json:"status"`
	Interval       string         `json:"interval"`
	Cron           string         `json:"cron,omitempty"`
	TimeZone       string         `json:"time_zone"`
	OnOneServer    bool           `json:"on_one_server,omitempty"`
	Runs           int64          `json:"runs"`
	Failures       int64          `json:"failures"`
	SkippedOverlap int64          `json:"skipped_overlap"`
	SkippedMisfire int64          `json:"skipped_misfire"`
	Uncertain      int64          `json:"uncertain"`
	NextRunAt      time.Time      `json:"next_run_at,omitempty"`
	LastRunAt      time.Time      `json:"last_run_at,omitempty"`
	LastError      string         `json:"last_error,omitempty"`
}

// TriggerOption configures manual [Scheduler.Trigger] behavior.
type TriggerOption func(*triggerConfig)

type triggerConfig struct {
	resetRecurrence bool
	allowWhenPaused bool
	bypassOverlap   bool
	argsOverride    map[string]string
}

// WithResetRecurrence specifies whether a manual trigger re-anchors future
// recurring execution times from the manual trigger's execution. By default
// (false), manual triggers are out-of-band and do not alter nominal fixed-rate
// or cron recurrence.
func WithResetRecurrence(reset bool) TriggerOption {
	return func(c *triggerConfig) {
		c.resetRecurrence = reset
	}
}

// WithAllowWhenPaused controls whether [Scheduler.Trigger] executes a schedule
// that is currently paused (default true for manual triggers).
func WithAllowWhenPaused(allow bool) TriggerOption {
	return func(c *triggerConfig) {
		c.allowWhenPaused = allow
	}
}

// WithBypassOverlap allows a manual trigger to run even if the schedule's normal
// OverlapPolicy is OverlapSkip (still subject to global MaxActiveExecutions).
func WithBypassOverlap(bypass bool) TriggerOption {
	return func(c *triggerConfig) {
		c.bypassOverlap = bypass
	}
}

// WithTriggerArgs supplies per-trigger arguments merged over Definition.Args.
func WithTriggerArgs(args map[string]string) TriggerOption {
	return func(c *triggerConfig) {
		c.argsOverride = args
	}
}

func redactArgsMap(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		lower := strings.ToLower(k)
		if strings.Contains(lower, "secret") ||
			strings.Contains(lower, "password") ||
			strings.Contains(lower, "token") ||
			strings.Contains(lower, "key") ||
			strings.Contains(lower, "credential") ||
			strings.Contains(lower, "auth") {
			out[k] = "[REDACTED]"
		} else {
			out[k] = v
		}
	}
	return out
}

func cloneArgsMap(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}
