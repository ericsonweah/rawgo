package scheduler

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"runtime/debug"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Options configures a [Scheduler] instance.
type Options struct {
	// Clock supplies time and timers (defaults to RealClock{}).
	Clock Clock
	// DefaultTimeZone is the default IANA time zone for schedules that omit TimeZone (defaults to "UTC").
	DefaultTimeZone string
	// TickResolution is the background ticker wakeup resolution (defaults to 25ms).
	TickResolution time.Duration
	// MaxActiveExecutions bounds total concurrent handler/dispatch executions across the scheduler (defaults to 64).
	MaxActiveExecutions int
	// MaxPendingTotal bounds total queued occurrences across all schedules and the global ready queue (defaults to 256).
	MaxPendingTotal int
	// MaxSchedules bounds the total number of registered schedules (defaults to 10000).
	MaxSchedules int
	// MaxHistoryPerSchedule bounds retained recent occurrences and attempts per schedule (defaults to 32).
	MaxHistoryPerSchedule int
	// DefaultTimeout is the default per-attempt timeout when Definition.Timeout <= 0 (defaults to 30s).
	DefaultTimeout time.Duration
	// AdmissionPolicy governs behavior when MaxActiveExecutions is saturated (defaults to AdmissionQueue).
	AdmissionPolicy AdmissionPolicy
	// Dispatcher is an optional extension point for forwarding due occurrences to an external queue or executor.
	Dispatcher Dispatcher
	// LeaseCoordinator is an optional distributed lease coordinator for multi-host deployments.
	LeaseCoordinator LeaseCoordinator
	// LeaseTTL is the lease duration requested from LeaseCoordinator (defaults to 30s).
	LeaseTTL time.Duration
	// Calendars optionally registers named HolidayCalendar instances at startup before durable recovery.
	Calendars map[string]*HolidayCalendar
	// StorageDir enables crash-safe durable persistence in the specified directory.
	StorageDir string
	// StoragePath is an alias for StorageDir (accepts either a directory path or a state file path).
	StoragePath string
	// SyncWrites controls whether durable WAL writes and snapshots call fsync (defaults to true).
	SyncWrites *bool
	// CompactionThreshold is the number of WAL operations before automatic snapshot compaction (defaults to 500).
	CompactionThreshold int
	// RecoveryMode controls how durable startup handles torn WAL tails (defaults to RecoveryTolerateTruncatedTail).
	RecoveryMode RecoveryMode
	// FaultInjector enables deterministic storage fault injection in tests.
	FaultInjector *StorageFaultInjector
	// Observer receives structured lifecycle events.
	Observer Observer
}

type activeAttemptHandle struct {
	attemptID       string
	occurrenceID    string
	occurrence      Occurrence
	attempt         Attempt
	cancel          context.CancelFunc
	cancelRequested bool
}

type readyQueueItem struct {
	st    *scheduleState
	occ   Occurrence
	async bool
}

type scheduleState struct {
	def                     Definition
	cronSched               *CronSchedule
	loc                     *time.Location
	version                 uint64
	status                  ScheduleStatus
	removed                 bool
	sequence                uint64
	nextRunAt               time.Time
	lastNominalAt           time.Time
	lastRunAt               time.Time
	lastCompletedAt         time.Time
	lastDuration            time.Duration
	lastSchedulingLag       time.Duration
	lastOutcome             AttemptOutcome
	lastError               string
	scheduledCount          int64
	startedCount            int64
	completedCount          int64
	dispatchedCount         int64
	failedCount             int64
	panickedCount           int64
	canceledCount           int64
	timedOutCount           int64
	retryAttemptsCount      int64
	skippedOverlapCount     int64
	deferredOverlapCount    int64
	coalescedOverlapCount   int64
	replacedOverlapCount    int64
	skippedMisfireCount     int64
	coalescedMisfireCount   int64
	catchUpCount            int64
	rejectedCapacityCount   int64
	uncertainCount          int64
	unregisteredHandlerHits int64
	activeAttempts          map[string]*activeAttemptHandle
	deferredQueue           []Occurrence
	coalescedPending        *Occurrence
	replacementPending      *Occurrence
	recentOccurrences       []Occurrence
	recentAttempts          []Attempt
}

// Scheduler manages one-time, delayed, fixed-rate, fixed-delay, and cron
// schedules with overlap protection, misfire recovery, time-zone & DST handling,
// optional durable persistence, and bounded lifecycle management.
type Scheduler struct {
	mu               sync.Mutex
	opts             Options
	clock            Clock
	defaultLoc       *time.Location
	defaultTZName    string
	state            string // "created", "running", "stopping", "stopped"
	stopCh           chan struct{}
	wakeCh           chan struct{}
	loopDoneCh       chan struct{}
	runCtx           context.Context
	runCancel        context.CancelFunc
	wg               sync.WaitGroup
	schedulesByID     map[string]*scheduleState
	schedulesByName   map[string]*scheduleState
	handlers          map[string]HandlerFunc
	calendars         map[string]*HolidayCalendar
	depChildren       map[string]map[string]struct{}
	depParents        map[string]map[string]struct{}
	dispatcher        Dispatcher
	leaseCoord        LeaseCoordinator
	clusterLeaseCoord LeaseCoordinator
	observer          atomic.Value // holds Observer
	store            *durableStore
	recoveryReport   RecoveryReport
	activeExecutions int
	globalReadyQueue []readyQueueItem
	lastTickWall     time.Time
	lastTickMono     time.Duration

	totalScheduled        atomic.Int64
	totalStarted          atomic.Int64
	totalCompleted        atomic.Int64
	totalDispatched       atomic.Int64
	totalFailed           atomic.Int64
	totalPanicked         atomic.Int64
	totalCanceled         atomic.Int64
	totalTimedOut         atomic.Int64
	totalRetries          atomic.Int64
	totalSkippedOverlap   atomic.Int64
	totalDeferredOverlap  atomic.Int64
	totalCoalescedOverlap atomic.Int64
	totalReplacedOverlap  atomic.Int64
	totalSkippedMisfire   atomic.Int64
	totalCoalescedMisfire atomic.Int64
	totalCatchUp          atomic.Int64
	totalRejectedCapacity atomic.Int64
	totalUncertain        atomic.Int64
	totalUnregisteredHits atomic.Int64
	totalPersistenceErrs  atomic.Int64
	totalLeaseRejections  atomic.Int64
	lastSchedulingLagNs   atomic.Int64
	maxSchedulingLagNs    atomic.Int64
	lastExecDurationNs    atomic.Int64
	maxExecDurationNs     atomic.Int64
}

// New creates and initializes a [Scheduler] with the provided [Options].
// It starts zero background goroutines until [Scheduler.Start] is called.
func New(opts ...Options) (*Scheduler, error) {
	var cfg Options
	if len(opts) > 0 {
		cfg = opts[0]
	}
	if cfg.Clock == nil {
		cfg.Clock = RealClock{}
	}
	tzName := strings.TrimSpace(cfg.DefaultTimeZone)
	if tzName == "" {
		tzName = "UTC"
	}
	defaultLoc, err := ResolveLocation(tzName)
	if err != nil {
		return nil, err
	}
	if cfg.TickResolution <= 0 {
		cfg.TickResolution = 25 * time.Millisecond
	}
	if cfg.MaxActiveExecutions <= 0 {
		cfg.MaxActiveExecutions = 64
	}
	if cfg.MaxPendingTotal <= 0 {
		cfg.MaxPendingTotal = 256
	}
	if cfg.MaxSchedules <= 0 {
		cfg.MaxSchedules = 10000
	}
	if cfg.MaxHistoryPerSchedule <= 0 {
		cfg.MaxHistoryPerSchedule = 32
	}
	if cfg.DefaultTimeout <= 0 {
		cfg.DefaultTimeout = 30 * time.Second
	}
	if cfg.AdmissionPolicy == "" {
		cfg.AdmissionPolicy = AdmissionQueue
	}
	if cfg.AdmissionPolicy != AdmissionQueue && cfg.AdmissionPolicy != AdmissionReject {
		return nil, fmt.Errorf("%w: invalid AdmissionPolicy %q", ErrInvalidDefinition, cfg.AdmissionPolicy)
	}
	if cfg.LeaseTTL <= 0 {
		cfg.LeaseTTL = 30 * time.Second
	}

	s := &Scheduler{
		opts:            cfg,
		clock:           cfg.Clock,
		defaultLoc:      defaultLoc,
		defaultTZName:   tzName,
		state:           "created",
		wakeCh:          make(chan struct{}, 1),
		schedulesByID:   make(map[string]*scheduleState),
		schedulesByName: make(map[string]*scheduleState),
		handlers:        make(map[string]HandlerFunc),
		calendars:       make(map[string]*HolidayCalendar),
		depChildren:     make(map[string]map[string]struct{}),
		depParents:      make(map[string]map[string]struct{}),
		dispatcher:      cfg.Dispatcher,
		leaseCoord:      cfg.LeaseCoordinator,
	}
	for calName, cal := range cfg.Calendars {
		if err := s.registerCalendarLocked(calName, cal, false); err != nil {
			return nil, err
		}
	}
	if cfg.Observer != nil {
		s.observer.Store(cfg.Observer)
	}

	storageTarget := strings.TrimSpace(cfg.StorageDir)
	if storageTarget == "" {
		storageTarget = strings.TrimSpace(cfg.StoragePath)
	}
	if storageTarget != "" {
		syncWrites := true
		if cfg.SyncWrites != nil {
			syncWrites = *cfg.SyncWrites
		}
		ds, snap, report, err := openDurableStore(storageTarget, syncWrites, cfg.CompactionThreshold, cfg.RecoveryMode, cfg.FaultInjector)
		if err != nil {
			return nil, err
		}
		s.store = ds
		if err := s.reconstructFromSnapshot(snap, &report); err != nil {
			_ = ds.Close()
			return nil, err
		}
		s.recoveryReport = report
		s.emitEvent(Event{
			Type:      EventRecoveryCompleted,
			Timestamp: s.clock.Now().UTC(),
			Reason:    fmt.Sprintf("restored=%d uncertain=%d wal_replayed=%d", report.RestoredSchedules, report.UncertainExecutions, report.WALRecordsReplayed),
		})
	}

	return s, nil
}

// NewScheduler creates a default ephemeral [Scheduler] without starting any background goroutines.
func NewScheduler() *Scheduler {
	s, _ := New()
	return s
}

func (s *Scheduler) reconstructFromSnapshot(snap *persistedSnapshot, report *RecoveryReport) error {
	if snap == nil {
		return nil
	}
	now := s.clock.Now().UTC()

	// Sort schedule IDs for deterministic reconstruction
	ids := make([]string, 0, len(snap.Schedules))
	for id := range snap.Schedules {
		ids = append(ids, id)
	}
	sort.Strings(ids)

	for _, id := range ids {
		rec := snap.Schedules[id]
		if rec == nil {
			continue
		}
		normDef, cronSched, loc, err := s.normalizeAndValidateDefinition(rec.Definition)
		if err != nil {
			return fmt.Errorf("%w: persisted schedule %q: %v", ErrCorruptState, id, err)
		}
		st := &scheduleState{
			def:                     normDef,
			cronSched:               cronSched,
			loc:                     loc,
			version:                 rec.Version,
			status:                  rec.Status,
			sequence:                rec.Sequence,
			nextRunAt:               rec.NextRunAt,
			lastNominalAt:           rec.LastNominalAt,
			lastRunAt:               rec.LastRunAt,
			lastCompletedAt:         rec.LastCompletedAt,
			lastDuration:            rec.LastDuration,
			lastSchedulingLag:       rec.LastSchedulingLag,
			lastOutcome:             rec.LastOutcome,
			lastError:               rec.LastError,
			scheduledCount:          rec.ScheduledCount,
			startedCount:            rec.StartedCount,
			completedCount:          rec.CompletedCount,
			dispatchedCount:         rec.DispatchedCount,
			failedCount:             rec.FailedCount,
			panickedCount:           rec.PanickedCount,
			canceledCount:           rec.CanceledCount,
			timedOutCount:           rec.TimedOutCount,
			retryAttemptsCount:      rec.RetryAttemptsCount,
			skippedOverlapCount:     rec.SkippedOverlapCount,
			deferredOverlapCount:    rec.DeferredOverlapCount,
			coalescedOverlapCount:   rec.CoalescedOverlapCount,
			replacedOverlapCount:    rec.ReplacedOverlapCount,
			skippedMisfireCount:     rec.SkippedMisfireCount,
			coalescedMisfireCount:   rec.CoalescedMisfireCount,
			catchUpCount:            rec.CatchUpCount,
			rejectedCapacityCount:   rec.RejectedCapacityCount,
			uncertainCount:          rec.UncertainCount,
			unregisteredHandlerHits: rec.UnregisteredHandlerHits,
			activeAttempts:          make(map[string]*activeAttemptHandle),
			recentOccurrences:       rec.RecentOccurrences,
			recentAttempts:          rec.RecentAttempts,
		}
		if st.status == "" {
			if st.def.Paused {
				st.status = StatusPaused
			} else {
				st.status = StatusActive
			}
		}
		s.schedulesByID[st.def.ID] = st
		s.schedulesByName[st.def.Name] = st
		report.RestoredSchedules++
	}

	// Reconcile any in-flight attempts that were interrupted by process termination
	inFlightIDs := make([]string, 0, len(snap.InFlight))
	for attID := range snap.InFlight {
		inFlightIDs = append(inFlightIDs, attID)
	}
	sort.Strings(inFlightIDs)

	for _, attID := range inFlightIDs {
		inf := snap.InFlight[attID]
		st, ok := s.schedulesByID[inf.Attempt.ScheduleID]
		if !ok {
			continue
		}
		occ := inf.Occurrence
		occ.State = OccurrenceUncertain
		occ.LastError = "execution interrupted by process termination before completion"
		occ.CompletedAt = now

		att := inf.Attempt
		att.FinishedAt = now
		if !att.StartedAt.IsZero() && now.After(att.StartedAt) {
			att.Duration = now.Sub(att.StartedAt)
		}
		att.Outcome = AttemptUncertain
		att.Error = occ.LastError

		st.uncertainCount++
		s.totalUncertain.Add(1)
		st.lastOutcome = AttemptUncertain
		st.lastError = occ.LastError
		st.lastCompletedAt = now
		s.appendOccurrenceHistoryLocked(st, occ)
		s.appendAttemptHistoryLocked(st, att)

		// If the interrupted schedule was KindFixedDelay or requested RecoverInterrupted,
		// ensure NextRunAt is set so it does not stall permanently after crash recovery.
		if st.def.RecoverInterrupted && st.status == StatusActive {
			st.nextRunAt = now
			if st.lastNominalAt.IsZero() {
				st.lastNominalAt = now
			}
		} else if st.def.Kind == KindFixedDelay && st.nextRunAt.IsZero() && st.status == StatusActive {
			nominal := now.Add(st.def.Interval)
			st.lastNominalAt = nominal
			st.nextRunAt = s.applyJitter(nominal, st.def.Jitter)
		} else if (st.def.Kind == KindOneTimeAt || st.def.Kind == KindOneTimeDelay) && !st.def.RecoverInterrupted {
			st.status = StatusCompleted
			st.nextRunAt = time.Time{}
		}

		report.UncertainExecutions++
		report.UncertainScheduleIDs = append(report.UncertainScheduleIDs, st.def.ID)

		// Persist the reconciled uncertain finish record so subsequent restarts don't double-count it
		if s.store != nil {
			_ = s.store.appendEntry(walEntry{
				Op:         walOpAttemptFinish,
				Timestamp:  now,
				ScheduleID: st.def.ID,
				AttemptID:  attID,
				Schedule:   s.toPersistedRecordLocked(st),
			}, nil)
		}

		s.emitEvent(Event{
			Type:         EventOccurrenceUncertain,
			Timestamp:    now,
			ScheduleID:   st.def.ID,
			ScheduleName: st.def.Name,
			TaskName:     st.def.TaskName,
			OccurrenceID: occ.ID,
			AttemptID:    att.AttemptID,
			Sequence:     occ.Sequence,
			Outcome:      AttemptUncertain,
			Error:        occ.LastError,
		})
	}

	for _, id := range ids {
		st := s.schedulesByID[id]
		if !s.hasExecutorForLocked(st) {
			report.UnregisteredScheduleIDs = append(report.UnregisteredScheduleIDs, st.def.ID)
		}
	}
	if err := s.rebuildDependenciesFromSchedulesLocked(); err != nil {
		return err
	}

	return nil
}

// RecoveryReport returns the durable startup recovery summary.
func (s *Scheduler) RecoveryReport() RecoveryReport {
	s.mu.Lock()
	defer s.mu.Unlock()
	rep := s.recoveryReport
	rep.UncertainScheduleIDs = append([]string(nil), s.recoveryReport.UncertainScheduleIDs...)
	rep.UnregisteredScheduleIDs = append([]string(nil), s.recoveryReport.UnregisteredScheduleIDs...)
	return rep
}

// RegisterHandler binds an executable [HandlerFunc] to taskName.
// If any persisted schedules were awaiting taskName in [StatusUnregisteredHandler],
// they transition back to [StatusActive] (or [StatusPaused]).
func (s *Scheduler) RegisterHandler(taskName string, fn HandlerFunc) error {
	taskName = strings.TrimSpace(taskName)
	if taskName == "" || fn == nil {
		return fmt.Errorf("%w: taskName and handler function must be non-empty", ErrInvalidDefinition)
	}
	s.mu.Lock()
	s.handlers[taskName] = fn
	now := s.clock.Now().UTC()
	for _, st := range s.schedulesByID {
		if st.def.TaskName == taskName && st.status == StatusUnregisteredHandler {
			if st.def.Paused {
				st.status = StatusPaused
			} else {
				st.status = StatusActive
				if st.nextRunAt.IsZero() && st.def.Kind != KindOneTimeAt && st.def.Kind != KindOneTimeDelay {
					nominal, ok := s.computeInitialNominalLocked(st.def, cronSchedOrNil(st), st.loc, now)
					if ok {
						st.lastNominalAt = nominal
						st.nextRunAt = s.applyJitter(nominal, st.def.Jitter)
					}
				}
			}
		}
	}
	s.mu.Unlock()
	s.signalWake()
	return nil
}

// RegisterSimpleHandler binds a `func(ctx context.Context) error` to taskName.
func (s *Scheduler) RegisterSimpleHandler(taskName string, fn func(ctx context.Context) error) error {
	if fn == nil {
		return fmt.Errorf("%w: handler function must not be nil", ErrInvalidDefinition)
	}
	return s.RegisterHandler(taskName, func(ctx context.Context, _ ExecutionContext) error {
		return fn(ctx)
	})
}

// SetDispatcher sets or updates the external [Dispatcher] extension point.
func (s *Scheduler) SetDispatcher(d Dispatcher) {
	s.mu.Lock()
	s.dispatcher = d
	s.mu.Unlock()
}

// SetLeaseCoordinator sets or updates the distributed [LeaseCoordinator].
func (s *Scheduler) SetLeaseCoordinator(lc LeaseCoordinator) {
	s.mu.Lock()
	s.leaseCoord = lc
	s.mu.Unlock()
}

// SetClusterLeaseCoordinator sets or updates the cluster [LeaseCoordinator] used by schedules
// that opt into distributed singleton execution via [Definition.OnOneServer] or [Scheduler.OnOneServer].
func (s *Scheduler) SetClusterLeaseCoordinator(lc LeaseCoordinator) {
	s.mu.Lock()
	s.clusterLeaseCoord = lc
	s.mu.Unlock()
}

// OnOneServer marks an existing registered schedule identified by idOrName to execute on at most
// one server per scheduled occurrence across the cluster.
func (s *Scheduler) OnOneServer(idOrName string, ttl ...time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.state == "stopping" || s.state == "stopped" {
		return ErrSchedulerClosed
	}
	st := s.lookupLocked(idOrName)
	if st == nil {
		return fmt.Errorf("%w: %q", ErrScheduleNotFound, idOrName)
	}
	st.def.OnOneServer = true
	if len(ttl) > 0 && ttl[0] > 0 {
		st.def.LeaseTTL = ttl[0]
	}
	return s.persistScheduleUpsertLocked(st, s.clock.Now().UTC())
}

// SetObserver registers or replaces the telemetry [Observer] callback.
func (s *Scheduler) SetObserver(obs Observer) {
	if obs == nil {
		s.observer.Store(Observer(nil))
		return
	}
	s.observer.Store(obs)
}

// Register adds a new schedule [Definition] to the scheduler.
// Returns [ErrDuplicateSchedule] if a schedule with the same ID or Name already exists.
func (s *Scheduler) Register(def Definition) (ScheduleInfo, error) {
	s.mu.Lock()
	if s.state == "stopping" || s.state == "stopped" {
		s.mu.Unlock()
		return ScheduleInfo{}, ErrSchedulerClosed
	}
	if len(s.schedulesByID) >= s.opts.MaxSchedules {
		s.mu.Unlock()
		return ScheduleInfo{}, fmt.Errorf("%w: max schedules (%d) reached", ErrCapacityExceeded, s.opts.MaxSchedules)
	}

	normDef, cronSched, loc, err := s.normalizeAndValidateDefinition(def)
	if err != nil {
		s.mu.Unlock()
		return ScheduleInfo{}, err
	}

	if _, exists := s.schedulesByID[normDef.ID]; exists {
		s.mu.Unlock()
		return ScheduleInfo{}, fmt.Errorf("%w: id=%q", ErrDuplicateSchedule, normDef.ID)
	}
	if _, exists := s.schedulesByName[normDef.Name]; exists {
		s.mu.Unlock()
		return ScheduleInfo{}, fmt.Errorf("%w: name=%q", ErrDuplicateSchedule, normDef.Name)
	}
	if normDef.CalendarName != "" && s.calendars[normDef.CalendarName] == nil {
		s.mu.Unlock()
		return ScheduleInfo{}, fmt.Errorf("%w: unknown holiday calendar %q", ErrInvalidDefinition, normDef.CalendarName)
	}
	if err := s.validateCandidateDependenciesLocked(normDef.ID, normDef.TriggerAfterSuccessOf, normDef.OnSuccessTrigger); err != nil {
		s.mu.Unlock()
		return ScheduleInfo{}, err
	}

	if normDef.Handler != nil {
		s.handlers[normDef.TaskName] = normDef.Handler
	}

	// In ephemeral mode (no durable store), require a handler or dispatcher at registration
	// unless durable storage is enabled (where handlers can be bound separately).
	if s.store == nil && !s.hasExecutorForTaskLocked(normDef.TaskName, normDef.ExecutionMode) {
		s.mu.Unlock()
		return ScheduleInfo{}, fmt.Errorf("%w: task=%q", ErrUnregisteredHandler, normDef.TaskName)
	}

	now := s.clock.Now().UTC()
	nominal, ok := s.computeInitialNominalLocked(normDef, cronSched, loc, now)
	if !ok {
		s.mu.Unlock()
		return ScheduleInfo{}, fmt.Errorf("%w: schedule %q produced no valid next occurrence", ErrInvalidDefinition, normDef.ID)
	}

	status := StatusActive
	if normDef.Paused {
		status = StatusPaused
	} else if !s.hasExecutorForTaskLocked(normDef.TaskName, normDef.ExecutionMode) {
		status = StatusUnregisteredHandler
	}

	st := &scheduleState{
		def:            normDef,
		cronSched:      cronSched,
		loc:            loc,
		version:        1,
		status:         status,
		lastNominalAt:  nominal,
		nextRunAt:      s.applyJitter(nominal, normDef.Jitter),
		activeAttempts: make(map[string]*activeAttemptHandle),
	}

	s.schedulesByID[normDef.ID] = st
	s.schedulesByName[normDef.Name] = st
	s.applyScheduleDependenciesLocked(normDef.ID, normDef.TriggerAfterSuccessOf, normDef.OnSuccessTrigger)

	if err := s.persistScheduleUpsertLocked(st, now); err != nil {
		s.removeScheduleDependenciesLocked(normDef.ID)
		delete(s.schedulesByID, normDef.ID)
		delete(s.schedulesByName, normDef.Name)
		s.mu.Unlock()
		return ScheduleInfo{}, err
	}

	info := s.snapshotScheduleLocked(st)
	s.mu.Unlock()

	s.emitEvent(Event{
		Type:         EventScheduleRegistered,
		Timestamp:    now,
		ScheduleID:   normDef.ID,
		ScheduleName: normDef.Name,
		TaskName:     normDef.TaskName,
	})
	s.signalWake()
	return info, nil
}

// RegisterTask registers a concise [ScheduledTask] definition (compatible with
// MVC and OpsBoard periodic/cron task registration).
func (s *Scheduler) RegisterTask(task ScheduledTask) error {
	name := strings.TrimSpace(task.Name)
	id := strings.TrimSpace(task.ID)
	if id == "" {
		id = name
	}
	if name == "" {
		name = id
	}
	cronExpr := strings.TrimSpace(task.Cron)
	if name == "" || (task.Interval <= 0 && cronExpr == "" && len(task.TriggerAfterSuccessOf) == 0) || (task.Fn == nil && s.store == nil && s.dispatcher == nil) {
		return fmt.Errorf("%w: invalid scheduled task definition", ErrInvalidDefinition)
	}

	var kind ScheduleKind
	if cronExpr != "" {
		kind = KindCron
	} else if task.Interval > 0 {
		kind = KindFixedRate
	} else {
		kind = KindDependency
	}

	overlap := task.OverlapPolicy
	if overlap == "" {
		if task.SkipIfRunning {
			overlap = OverlapSkip
		} else {
			overlap = OverlapAllow
		}
	}

	var handler HandlerFunc
	if task.Fn != nil {
		fn := task.Fn
		handler = func(ctx context.Context, _ ExecutionContext) error {
			return fn(ctx)
		}
	}

	def := Definition{
		ID:                    id,
		Name:                  name,
		TaskName:              task.TaskName,
		Kind:                  kind,
		Interval:              task.Interval,
		CronExpr:              cronExpr,
		TimeZone:              task.TimeZone,
		Jitter:                task.Jitter,
		OnOneServer:           task.OnOneServer,
		LeaseTTL:              task.LeaseTTL,
		CalendarName:          task.CalendarName,
		TriggerAfterSuccessOf: task.TriggerAfterSuccessOf,
		OnSuccessTrigger:      task.OnSuccessTrigger,
		OverlapPolicy:         overlap,
		MisfirePolicy:         task.MisfirePolicy,
		Timeout:               task.Timeout,
		EphemeralOnly:         !task.Durable && s.store == nil,
		Args:                  task.Args,
		Handler:               handler,
	}

	// Allow overwriting/updating if RegisterTask is called with an existing task name
	s.mu.Lock()
	_, exists := s.schedulesByID[id]
	if !exists {
		_, exists = s.schedulesByName[name]
	}
	s.mu.Unlock()

	if exists {
		_, err := s.Update(def)
		return err
	}
	_, err := s.Register(def)
	return err
}

// Update modifies an existing schedule definition identified by def.ID or def.Name.
// Active execution attempts continue running with their existing context; queued
// deferred occurrences under the previous definition are cleared, and NextRunAt is
// recomputed immediately from the current clock time.
func (s *Scheduler) Update(def Definition) (ScheduleInfo, error) {
	s.mu.Lock()
	if s.state == "stopping" || s.state == "stopped" {
		s.mu.Unlock()
		return ScheduleInfo{}, ErrSchedulerClosed
	}

	normDef, cronSched, loc, err := s.normalizeAndValidateDefinition(def)
	if err != nil {
		s.mu.Unlock()
		return ScheduleInfo{}, err
	}

	st := s.lookupLocked(normDef.ID)
	if st == nil {
		st = s.lookupLocked(normDef.Name)
	}
	if st == nil {
		s.mu.Unlock()
		return ScheduleInfo{}, fmt.Errorf("%w: %q", ErrScheduleNotFound, normDef.ID)
	}

	// Ensure renaming does not collide with a different schedule
	if existing, ok := s.schedulesByName[normDef.Name]; ok && existing != st {
		s.mu.Unlock()
		return ScheduleInfo{}, fmt.Errorf("%w: name=%q", ErrDuplicateSchedule, normDef.Name)
	}
	if normDef.CalendarName != "" && s.calendars[normDef.CalendarName] == nil {
		s.mu.Unlock()
		return ScheduleInfo{}, fmt.Errorf("%w: unknown holiday calendar %q", ErrInvalidDefinition, normDef.CalendarName)
	}
	if err := s.validateCandidateDependenciesLocked(st.def.ID, normDef.TriggerAfterSuccessOf, normDef.OnSuccessTrigger); err != nil {
		s.mu.Unlock()
		return ScheduleInfo{}, err
	}

	if normDef.Handler != nil {
		s.handlers[normDef.TaskName] = normDef.Handler
	}

	now := s.clock.Now().UTC()
	nominal, ok := s.computeInitialNominalLocked(normDef, cronSched, loc, now)
	if !ok {
		s.mu.Unlock()
		return ScheduleInfo{}, fmt.Errorf("%w: updated schedule %q produced no valid next occurrence", ErrInvalidDefinition, normDef.ID)
	}

	delete(s.schedulesByName, st.def.Name)
	normDef.ID = st.def.ID
	st.def = normDef
	s.applyScheduleDependenciesLocked(st.def.ID, normDef.TriggerAfterSuccessOf, normDef.OnSuccessTrigger)
	st.cronSched = cronSched
	st.loc = loc
	st.version++
	st.deferredQueue = nil
	st.coalescedPending = nil
	st.lastNominalAt = nominal
	if normDef.Kind == KindFixedDelay && len(st.activeAttempts) > 0 {
		// NextRunAt will be anchored when the active attempt finishes
		st.nextRunAt = time.Time{}
	} else {
		st.nextRunAt = s.applyJitter(nominal, normDef.Jitter)
	}

	if normDef.Paused {
		st.status = StatusPaused
	} else if !s.hasExecutorForLocked(st) {
		st.status = StatusUnregisteredHandler
	} else {
		st.status = StatusActive
	}
	s.schedulesByName[st.def.Name] = st

	if err := s.persistScheduleUpsertLocked(st, now); err != nil {
		s.mu.Unlock()
		return ScheduleInfo{}, err
	}

	info := s.snapshotScheduleLocked(st)
	s.mu.Unlock()

	s.emitEvent(Event{
		Type:         EventScheduleUpdated,
		Timestamp:    now,
		ScheduleID:   st.def.ID,
		ScheduleName: st.def.Name,
		TaskName:     st.def.TaskName,
	})
	s.signalWake()
	return info, nil
}

// Pause pauses the schedule identified by idOrName.
// Active execution attempts are allowed to complete normally, queued deferred
// occurrences are cleared, and no new scheduled occurrences fire until [Scheduler.Resume].
func (s *Scheduler) Pause(idOrName string) error {
	s.mu.Lock()
	if s.state == "stopping" || s.state == "stopped" {
		s.mu.Unlock()
		return ErrSchedulerClosed
	}
	st := s.lookupLocked(idOrName)
	if st == nil {
		s.mu.Unlock()
		return fmt.Errorf("%w: %q", ErrScheduleNotFound, idOrName)
	}
	now := s.clock.Now().UTC()
	st.def.Paused = true
	st.status = StatusPaused
	st.deferredQueue = nil
	st.coalescedPending = nil
	if err := s.persistScheduleUpsertLocked(st, now); err != nil {
		s.mu.Unlock()
		return err
	}
	schedID, schedName, taskName := st.def.ID, st.def.Name, st.def.TaskName
	s.mu.Unlock()

	s.emitEvent(Event{
		Type:         EventSchedulePaused,
		Timestamp:    now,
		ScheduleID:   schedID,
		ScheduleName: schedName,
		TaskName:     taskName,
	})
	return nil
}

// Resume resumes a paused schedule identified by idOrName.
// If occurrences fell during the paused window, they are evaluated on the next tick
// according to the schedule's [MisfirePolicy] (default [MisfireSkip] advances NextRunAt
// to the next future occurrence after now).
func (s *Scheduler) Resume(idOrName string) error {
	s.mu.Lock()
	if s.state == "stopping" || s.state == "stopped" {
		s.mu.Unlock()
		return ErrSchedulerClosed
	}
	st := s.lookupLocked(idOrName)
	if st == nil {
		s.mu.Unlock()
		return fmt.Errorf("%w: %q", ErrScheduleNotFound, idOrName)
	}
	now := s.clock.Now().UTC()
	st.def.Paused = false
	if !s.hasExecutorForLocked(st) {
		st.status = StatusUnregisteredHandler
	} else {
		st.status = StatusActive
	}

	// Under MisfireSkip (default), fast-forward overdue NextRunAt past the paused window
	// so resuming does not unexpectedly fire a stale pre-pause timestamp unless
	// MisfireCoalesce or MisfireCatchUp was explicitly configured.
	if st.def.MisfirePolicy == MisfireSkip && !st.nextRunAt.IsZero() && st.nextRunAt.Before(now) {
		switch st.def.Kind {
		case KindFixedRate, KindCron:
			if nextNom, ok := s.computeNextNominalAfterLocked(st, now); ok {
				st.lastNominalAt = nextNom
				st.nextRunAt = s.applyJitter(nextNom, st.def.Jitter)
			}
		case KindFixedDelay:
			nextNom := now.Add(st.def.Interval)
			st.lastNominalAt = nextNom
			st.nextRunAt = s.applyJitter(nextNom, st.def.Jitter)
		}
	}

	if err := s.persistScheduleUpsertLocked(st, now); err != nil {
		s.mu.Unlock()
		return err
	}
	schedID, schedName, taskName := st.def.ID, st.def.Name, st.def.TaskName
	s.mu.Unlock()

	s.emitEvent(Event{
		Type:         EventScheduleResumed,
		Timestamp:    now,
		ScheduleID:   schedID,
		ScheduleName: schedName,
		TaskName:     taskName,
	})
	s.signalWake()
	return nil
}

// Remove unregisters the schedule identified by idOrName, cancels any queued
// pending/replacement occurrences, requests cooperative context cancellation on
// any active execution attempts of that schedule, and removes it from durable state.
func (s *Scheduler) Remove(idOrName string) error {
	s.mu.Lock()
	if s.state == "stopping" || s.state == "stopped" {
		s.mu.Unlock()
		return ErrSchedulerClosed
	}
	st := s.lookupLocked(idOrName)
	if st == nil {
		s.mu.Unlock()
		return fmt.Errorf("%w: %q", ErrScheduleNotFound, idOrName)
	}
	now := s.clock.Now().UTC()
	st.removed = true
	st.deferredQueue = nil
	st.coalescedPending = nil
	st.replacementPending = nil
	for _, h := range st.activeAttempts {
		h.cancelRequested = true
		if h.cancel != nil {
			h.cancel()
		}
	}
	delete(s.schedulesByID, st.def.ID)
	delete(s.schedulesByName, st.def.Name)
	s.removeScheduleDependenciesLocked(st.def.ID)

	// Remove any waiting items in globalReadyQueue
	filtered := s.globalReadyQueue[:0]
	for _, item := range s.globalReadyQueue {
		if item.st != st {
			filtered = append(filtered, item)
		}
	}
	s.globalReadyQueue = filtered

	if s.store != nil && !st.def.EphemeralOnly {
		if err := s.store.appendEntry(walEntry{
			Op:         walOpRemoveSchedule,
			Timestamp:  now,
			ScheduleID: st.def.ID,
		}, s.exportPersistedStateLocked); err != nil {
			s.totalPersistenceErrs.Add(1)
			s.mu.Unlock()
			return err
		}
	}

	schedID, schedName, taskName := st.def.ID, st.def.Name, st.def.TaskName
	s.mu.Unlock()

	s.emitEvent(Event{
		Type:         EventScheduleRemoved,
		Timestamp:    now,
		ScheduleID:   schedID,
		ScheduleName: schedName,
		TaskName:     taskName,
	})
	return nil
}

// Trigger manually triggers an immediate occurrence for the schedule identified
// by idOrName. By default, manual triggers execute out-of-band without shifting
// future nominal fixed-rate or cron recurrence unless [WithResetRecurrence](true)
// is supplied.
func (s *Scheduler) Trigger(ctx context.Context, idOrName string, opts ...TriggerOption) (Occurrence, error) {
	if err := ctx.Err(); err != nil {
		return Occurrence{}, err
	}
	tcfg := triggerConfig{
		allowWhenPaused: true,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&tcfg)
		}
	}

	s.mu.Lock()
	if s.state == "stopping" || s.state == "stopped" {
		s.mu.Unlock()
		return Occurrence{}, ErrSchedulerClosed
	}
	st := s.lookupLocked(idOrName)
	if st == nil {
		s.mu.Unlock()
		return Occurrence{}, fmt.Errorf("%w: %q", ErrScheduleNotFound, idOrName)
	}
	if st.def.Paused && !tcfg.allowWhenPaused {
		s.mu.Unlock()
		return Occurrence{}, fmt.Errorf("%w: %q", ErrSchedulePaused, idOrName)
	}

	now := s.clock.Now().UTC()
	st.sequence++
	occ := Occurrence{
		ID:             fmt.Sprintf("occ-%s-%d", st.def.ID, st.sequence),
		ScheduleID:     st.def.ID,
		ScheduleName:   st.def.Name,
		TaskName:       st.def.TaskName,
		Sequence:       st.sequence,
		NominalTime:    now,
		ScheduledTime:  now,
		TriggerSource:  TriggerManual,
		CoalescedCount: 1,
		State:          OccurrencePending,
		CreatedAt:      now,
	}
	st.scheduledCount++
	s.totalScheduled.Add(1)

	if tcfg.resetRecurrence {
		switch st.def.Kind {
		case KindFixedRate:
			nextNom := now.Add(st.def.Interval)
			st.lastNominalAt = nextNom
			st.nextRunAt = s.applyJitter(nextNom, st.def.Jitter)
		case KindCron:
			if nextNom, ok := s.computeNextNominalAfterLocked(st, now); ok {
				st.lastNominalAt = nextNom
				st.nextRunAt = s.applyJitter(nextNom, st.def.Jitter)
			}
		}
	}

	async := s.state == "running"
	finalOcc, toLaunch := s.admitOccurrenceLocked(st, occ, now, tcfg.bypassOverlap, async)
	s.mu.Unlock()

	for _, item := range toLaunch {
		s.launchExecution(ctx, item.st, item.occ, item.async, tcfg.argsOverride)
	}

	// Refresh snapshot of occurrence state
	s.mu.Lock()
	for i := len(st.recentOccurrences) - 1; i >= 0; i-- {
		if st.recentOccurrences[i].ID == finalOcc.ID {
			finalOcc = st.recentOccurrences[i]
			break
		}
	}
	s.mu.Unlock()

	switch finalOcc.State {
	case OccurrenceSkippedOverlap:
		return finalOcc, ErrOverlapSkipped
	case OccurrenceRejectedCapacity:
		return finalOcc, ErrCapacityExceeded
	}
	return finalOcc, nil
}

// Inspect returns a point-in-time [ScheduleInfo] snapshot for idOrName.
func (s *Scheduler) Inspect(idOrName string) (ScheduleInfo, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.lookupLocked(idOrName)
	if st == nil {
		return ScheduleInfo{}, false
	}
	return s.snapshotScheduleLocked(st), true
}

// List returns point-in-time [ScheduleInfo] snapshots for all registered schedules,
// sorted deterministically by schedule ID.
func (s *Scheduler) List() []ScheduleInfo {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]ScheduleInfo, 0, len(s.schedulesByID))
	for _, st := range s.schedulesByID {
		out = append(out, s.snapshotScheduleLocked(st))
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Definition.ID < out[j].Definition.ID
	})
	return out
}

// NextRun returns the next scheduled run time for idOrName, and a boolean
// reporting whether a future run is scheduled.
func (s *Scheduler) NextRun(idOrName string) (time.Time, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.lookupLocked(idOrName)
	if st == nil {
		return time.Time{}, false, fmt.Errorf("%w: %q", ErrScheduleNotFound, idOrName)
	}
	if st.def.Paused || st.status == StatusCompleted || st.nextRunAt.IsZero() {
		return time.Time{}, false, nil
	}
	return st.nextRunAt.In(st.loc), true, nil
}

// Preview computes up to count future nominal occurrence times for the schedule
// identified by idOrName starting strictly after from (or current clock time if from.IsZero()).
// Count is clamped to [0, MaxPreviewCount].
func (s *Scheduler) Preview(idOrName string, from time.Time, count int) ([]time.Time, error) {
	if count <= 0 {
		return nil, nil
	}
	if count > MaxPreviewCount {
		count = MaxPreviewCount
	}
	s.mu.Lock()
	st := s.lookupLocked(idOrName)
	if st == nil {
		s.mu.Unlock()
		return nil, fmt.Errorf("%w: %q", ErrScheduleNotFound, idOrName)
	}
	def := st.def
	cronSched := st.cronSched
	loc := st.loc
	cal := s.calendarForLocked(st)
	nextNominal := st.lastNominalAt
	status := st.status
	now := s.clock.Now().UTC()
	s.mu.Unlock()

	if status == StatusCompleted {
		return nil, nil
	}
	if from.IsZero() {
		from = now
	}
	if cal != nil {
		return previewWithHolidayCalendar(def, cronSched, loc, cal, nextNominal, from, count), nil
	}

	switch def.Kind {
	case KindOneTimeAt, KindOneTimeDelay:
		if !nextNominal.IsZero() && nextNominal.After(from) {
			return []time.Time{nextNominal.In(loc)}, nil
		}
		return nil, nil
	case KindFixedRate, KindFixedDelay:
		out := make([]time.Time, 0, count)
		cur := nextNominal
		if cur.IsZero() || !cur.After(from) {
			if !cur.IsZero() && def.Kind == KindFixedRate {
				diff := from.Sub(cur)
				steps := int64(diff/def.Interval) + 1
				cur = cur.Add(time.Duration(steps) * def.Interval)
			} else {
				cur = from.Add(def.Interval)
			}
		}
		for i := 0; i < count; i++ {
			out = append(out, cur.In(loc))
			cur = cur.Add(def.Interval)
		}
		return out, nil
	case KindCron:
		if cronSched == nil {
			return nil, nil
		}
		return cronSched.PreviewInLocation(from, count, loc, def.DOMDOWMode, def.DSTPolicy), nil
	default:
		return nil, nil
	}
}

// Metrics returns an aggregate point-in-time [Metrics] snapshot across the scheduler.
func (s *Scheduler) Metrics() Metrics {
	s.mu.Lock()
	state := s.state
	durable := s.store != nil
	tz := s.defaultTZName
	regCount := len(s.schedulesByID)
	var activeScheds, pausedScheds, completedScheds, pendingOccs int
	for _, st := range s.schedulesByID {
		switch st.status {
		case StatusActive:
			activeScheds++
		case StatusPaused:
			pausedScheds++
		case StatusCompleted:
			completedScheds++
		}
		pendingOccs += s.pendingCountForScheduleLocked(st)
	}
	pendingOccs += len(s.globalReadyQueue)
	activeExecs := s.activeExecutions
	maxActive := s.opts.MaxActiveExecutions
	maxPending := s.opts.MaxPendingTotal
	s.mu.Unlock()

	return Metrics{
		State:                  state,
		Durable:                durable,
		DefaultTimeZone:        tz,
		RegisteredSchedules:    regCount,
		ActiveSchedules:        activeScheds,
		PausedSchedules:        pausedScheds,
		CompletedSchedules:     completedScheds,
		ActiveExecutions:       activeExecs,
		MaxActiveExecutions:    maxActive,
		PendingOccurrences:     pendingOccs,
		MaxPendingTotal:        maxPending,
		TotalScheduled:         s.totalScheduled.Load(),
		TotalStarted:           s.totalStarted.Load(),
		TotalCompleted:         s.totalCompleted.Load(),
		TotalDispatched:        s.totalDispatched.Load(),
		TotalFailed:            s.totalFailed.Load(),
		TotalPanicked:          s.totalPanicked.Load(),
		TotalCanceled:          s.totalCanceled.Load(),
		TotalTimedOut:          s.totalTimedOut.Load(),
		TotalRetries:           s.totalRetries.Load(),
		TotalSkippedOverlap:    s.totalSkippedOverlap.Load(),
		TotalDeferredOverlap:   s.totalDeferredOverlap.Load(),
		TotalCoalescedOverlap:  s.totalCoalescedOverlap.Load(),
		TotalReplacedOverlap:   s.totalReplacedOverlap.Load(),
		TotalSkippedMisfire:    s.totalSkippedMisfire.Load(),
		TotalCoalescedMisfire:  s.totalCoalescedMisfire.Load(),
		TotalCatchUp:           s.totalCatchUp.Load(),
		TotalRejectedCapacity:  s.totalRejectedCapacity.Load(),
		TotalUncertain:         s.totalUncertain.Load(),
		TotalUnregisteredHits:  s.totalUnregisteredHits.Load(),
		TotalPersistenceErrors: s.totalPersistenceErrs.Load(),
		TotalLeaseRejections:   s.totalLeaseRejections.Load(),
		LastSchedulingLag:      time.Duration(s.lastSchedulingLagNs.Load()),
		MaxSchedulingLag:       time.Duration(s.maxSchedulingLagNs.Load()),
		LastExecutionDuration:  time.Duration(s.lastExecDurationNs.Load()),
		MaxExecutionDuration:   time.Duration(s.maxExecDurationNs.Load()),
	}
}

// Stats returns a sorted slice of concise [TaskStats] snapshots for all registered schedules.
func (s *Scheduler) Stats() []TaskStats {
	infos := s.List()
	out := make([]TaskStats, 0, len(infos))
	for _, info := range infos {
		intervalStr := info.Definition.Interval.String()
		if info.Definition.CronExpr != "" {
			intervalStr = info.Definition.CronExpr
		} else if info.Definition.Kind == KindOneTimeDelay {
			intervalStr = info.Definition.Delay.String()
		} else if info.Definition.Kind == KindOneTimeAt {
			intervalStr = info.Definition.RunAt.Format(time.RFC3339)
		}
		out = append(out, TaskStats{
			ID:             info.Definition.ID,
			Name:           info.Definition.Name,
			Kind:           info.Definition.Kind,
			Status:         info.Status,
			Interval:       intervalStr,
			Cron:           info.Definition.CronExpr,
			TimeZone:       info.Definition.TimeZone,
			OnOneServer:    info.Definition.OnOneServer,
			Runs:           info.CompletedCount + info.DispatchedCount + info.FailedCount + info.PanickedCount,
			Failures:       info.FailedCount + info.PanickedCount + info.TimedOutCount,
			SkippedOverlap: info.SkippedOverlapCount,
			SkippedMisfire: info.SkippedMisfireCount,
			Uncertain:      info.UncertainCount,
			NextRunAt:      info.NextRunAt,
			LastRunAt:      info.LastRunAt,
			LastError:      info.LastError,
		})
	}
	return out
}

// Compact forces an immediate atomic snapshot compaction of the durable store.
// In ephemeral mode, Compact is a no-op returning nil.
func (s *Scheduler) Compact() error {
	s.mu.Lock()
	if s.store == nil {
		s.mu.Unlock()
		return nil
	}
	scheds, inflight := s.exportPersistedStateLocked()
	store := s.store
	s.mu.Unlock()

	if err := store.Compact(scheds, inflight); err != nil {
		s.totalPersistenceErrs.Add(1)
		s.emitEvent(Event{
			Type:      EventPersistenceError,
			Timestamp: s.clock.Now().UTC(),
			Error:     err.Error(),
		})
		return err
	}
	return nil
}

// Start begins the background scheduler loop. An optional resolution override
// may be passed for backward compatibility with `Start(ctx, resolution)`.
// Repeated calls to Start while running are idempotent no-ops; calling Start
// after Shutdown returns [ErrSchedulerClosed].
func (s *Scheduler) Start(ctx context.Context, resolution ...time.Duration) error {
	s.mu.Lock()
	if s.state == "stopping" || s.state == "stopped" {
		s.mu.Unlock()
		return ErrSchedulerClosed
	}
	if s.state == "running" {
		s.mu.Unlock()
		return nil
	}
	if len(resolution) > 0 && resolution[0] > 0 {
		s.opts.TickResolution = resolution[0]
	}
	res := s.opts.TickResolution
	if res <= 0 {
		res = 25 * time.Millisecond
	}

	runCtx, runCancel := context.WithCancel(ctx)
	s.runCtx = runCtx
	s.runCancel = runCancel
	s.stopCh = make(chan struct{})
	s.loopDoneCh = make(chan struct{})
	stopCh := s.stopCh
	loopDoneCh := s.loopDoneCh
	s.state = "running"
	s.lastTickWall = s.clock.Now()
	s.mu.Unlock()

	go func() {
		defer close(loopDoneCh)
		// Perform an immediate initial evaluation on startup
		s.Tick(runCtx, s.clock.Now(), true)

		timer := s.clock.NewTimer(s.nextSleepDuration(res))
		defer timer.Stop()

		for {
			select {
			case <-stopCh:
				return
			case <-runCtx.Done():
				return
			case <-s.wakeCh:
				s.Tick(runCtx, s.clock.Now(), true)
				timer.Reset(s.nextSleepDuration(res))
			case now := <-timer.C():
				s.Tick(runCtx, now, true)
				timer.Reset(s.nextSleepDuration(res))
			}
		}
	}()

	return nil
}

func (s *Scheduler) nextSleepDuration(defaultRes time.Duration) time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.clock.Now().UTC()
	sleep := defaultRes
	for _, st := range s.schedulesByID {
		if st.status != StatusActive || st.def.Paused || st.nextRunAt.IsZero() {
			continue
		}
		until := st.nextRunAt.Sub(now)
		if until <= 0 {
			return time.Millisecond
		}
		if until < sleep {
			sleep = until
		}
	}
	if sleep <= 0 {
		sleep = time.Millisecond
	}
	return sleep
}

// Shutdown stops the background scheduler loop, prevents new occurrences from
// starting, and waits for in-flight execution attempts to complete until ctx
// expires (the bounded drain period).
//
// If ctx expires while execution attempts are still running, Shutdown requests
// cooperative context cancellation on all remaining attempts, records them as
// [OccurrenceUncertain] ([AttemptUncertain]), closes durable storage, and returns
// a [*ShutdownDrainError] wrapping [ErrShutdownTimeout].
//
// Repeated calls to Shutdown are safe and idempotent.
func (s *Scheduler) Shutdown(ctx context.Context) error {
	s.mu.Lock()
	if s.state == "stopped" {
		s.mu.Unlock()
		return nil
	}
	wasRunning := s.state == "running"
	stopCh := s.stopCh
	loopDoneCh := s.loopDoneCh
	s.state = "stopping"
	// Clear queued global ready items so no new work starts during drain
	s.globalReadyQueue = nil
	s.mu.Unlock()

	if wasRunning && stopCh != nil {
		close(stopCh)
		if loopDoneCh != nil {
			<-loopDoneCh
		}
	}

	waitDone := make(chan struct{})
	go func() {
		s.wg.Wait()
		close(waitDone)
	}()

	var drainErr error
	select {
	case <-waitDone:
	case <-ctx.Done():
		// Drain deadline expired with handlers still running: cancel runCtx and all active attempts,
		// and record remaining active attempts as OccurrenceUncertain.
		s.mu.Lock()
		if s.runCancel != nil {
			s.runCancel()
		}
		now := s.clock.Now().UTC()
		var stuckIDs []string
		activeCount := 0
		for _, st := range s.schedulesByID {
			for attID, h := range st.activeAttempts {
				activeCount++
				stuckIDs = append(stuckIDs, st.def.ID)
				h.cancelRequested = true
				if h.cancel != nil {
					h.cancel()
				}

				occ := h.occurrence
				occ.State = OccurrenceUncertain
				occ.LastError = "shutdown drain deadline expired while handler was still running"
				occ.CompletedAt = now

				att := h.attempt
				att.FinishedAt = now
				att.Duration = now.Sub(att.StartedAt)
				att.Outcome = AttemptUncertain
				att.Error = occ.LastError

				st.uncertainCount++
				s.totalUncertain.Add(1)
				st.lastOutcome = AttemptUncertain
				st.lastError = occ.LastError
				s.appendOccurrenceHistoryLocked(st, occ)
				s.appendAttemptHistoryLocked(st, att)

				if s.store != nil && !st.def.EphemeralOnly {
					_ = s.store.appendEntry(walEntry{
						Op:         walOpAttemptFinish,
						Timestamp:  now,
						ScheduleID: st.def.ID,
						AttemptID:  attID,
						Schedule:   s.toPersistedRecordLocked(st),
					}, nil)
				}
			}
		}
		sort.Strings(stuckIDs)
		s.mu.Unlock()

		if activeCount > 0 {
			drainErr = &ShutdownDrainError{
				Cause:            errors.Join(ErrShutdownTimeout, ctx.Err()),
				ActiveCount:      activeCount,
				StuckScheduleIDs: stuckIDs,
			}
		} else {
			<-waitDone
		}
	}

	s.mu.Lock()
	if s.runCancel != nil {
		s.runCancel()
	}
	s.state = "stopped"
	store := s.store
	s.store = nil
	s.mu.Unlock()

	var storeErr error
	if store != nil {
		storeErr = store.Close()
	}
	return errors.Join(drainErr, storeErr)
}

// Tick evaluates all registered schedules against now and runs any due occurrences.
// When async is true, due occurrences run in tracked goroutines subject to
// overlap and concurrency policies; when async is false, due occurrences execute
// synchronously before Tick returns.
func (s *Scheduler) Tick(ctx context.Context, now time.Time, async bool) {
	if ctx.Err() != nil {
		return
	}
	nowUTC := now.UTC()

	s.mu.Lock()
	if s.state == "stopping" || s.state == "stopped" {
		s.mu.Unlock()
		return
	}

	// Detect backward wall-clock adjustment (e.g. NTP step backward)
	if !s.lastTickWall.IsZero() && nowUTC.Before(s.lastTickWall.UTC()) {
		backDelta := s.lastTickWall.UTC().Sub(nowUTC)
		s.reanchorOnBackwardClockJumpLocked(nowUTC, backDelta)
	}
	s.lastTickWall = now

	// Collect only schedules that are due at nowUTC (zero allocations when no schedule is due)
	var dueStates []*scheduleState
	for _, st := range s.schedulesByID {
		if st == nil || st.removed || st.def.Paused || st.status == StatusPaused || st.status == StatusCompleted {
			continue
		}
		if st.nextRunAt.IsZero() || nowUTC.Before(st.nextRunAt) {
			continue
		}
		dueStates = append(dueStates, st)
	}
	if len(dueStates) == 0 {
		s.mu.Unlock()
		return
	}
	if len(dueStates) > 1 {
		sort.Slice(dueStates, func(i, j int) bool {
			return dueStates[i].def.ID < dueStates[j].def.ID
		})
	}

	var toLaunch []readyQueueItem

	for _, st := range dueStates {

		// Verify executor availability before consuming occurrence slots
		if !s.hasExecutorForLocked(st) {
			st.status = StatusUnregisteredHandler
			st.unregisteredHandlerHits++
			s.totalUnregisteredHits.Add(1)
			st.lastError = ErrUnregisteredHandler.Error()
			_ = s.persistScheduleUpsertLocked(st, nowUTC)
			s.emitEvent(Event{
				Type:         EventUnregisteredHandler,
				Timestamp:    nowUTC,
				ScheduleID:   st.def.ID,
				ScheduleName: st.def.Name,
				TaskName:     st.def.TaskName,
				Error:        ErrUnregisteredHandler.Error(),
			})
			continue
		}
		if st.status == StatusUnregisteredHandler {
			st.status = StatusActive
		}

		dueOccs := s.collectDueOccurrencesLocked(st, nowUTC)
		for _, occ := range dueOccs {
			_, items := s.admitOccurrenceLocked(st, occ, nowUTC, false, async)
			toLaunch = append(toLaunch, items...)
		}
	}
	s.mu.Unlock()

	for _, item := range toLaunch {
		s.launchExecution(ctx, item.st, item.occ, item.async, nil)
	}
}

func (s *Scheduler) reanchorOnBackwardClockJumpLocked(nowUTC time.Time, backDelta time.Duration) {
	for _, st := range s.schedulesByID {
		if st.status != StatusActive || st.nextRunAt.IsZero() {
			continue
		}
		switch st.def.Kind {
		case KindFixedRate, KindFixedDelay, KindOneTimeDelay:
			// Elapsed-time schedules preserve their remaining duration relative to the new wall clock
			st.nextRunAt = st.nextRunAt.Add(-backDelta)
			if !st.lastNominalAt.IsZero() {
				st.lastNominalAt = st.lastNominalAt.Add(-backDelta)
			}
		case KindCron:
			// Calendar schedules re-evaluate from nowUTC while avoiding re-firing an instant already run
			anchor := nowUTC
			if !st.lastRunAt.IsZero() && st.lastRunAt.After(anchor) {
				anchor = st.lastRunAt
			}
			if nextNom, ok := s.computeNextNominalAfterLocked(st, anchor); ok {
				st.lastNominalAt = nextNom
				st.nextRunAt = s.applyJitter(nextNom, st.def.Jitter)
			}
		}
	}
}

func (s *Scheduler) collectDueOccurrencesLocked(st *scheduleState, nowUTC time.Time) []Occurrence {
	def := st.def
	firstNominal := st.lastNominalAt
	if firstNominal.IsZero() {
		firstNominal = st.nextRunAt
	}
	firstSched := st.nextRunAt

	switch def.Kind {
	case KindOneTimeAt, KindOneTimeDelay:
		st.nextRunAt = time.Time{}
		if def.MisfireThreshold > 0 && nowUTC.Sub(firstSched) > def.MisfireThreshold && def.MisfirePolicy == MisfireSkip {
			s.recordSkippedMisfireLocked(st, firstNominal, nowUTC, 1)
			st.status = StatusCompleted
			_ = s.persistScheduleUpsertLocked(st, nowUTC)
			return nil
		}
		trig := TriggerScheduled
		if def.MisfireThreshold > 0 && nowUTC.Sub(firstSched) > def.MisfireThreshold {
			if def.MisfirePolicy == MisfireCoalesce {
				trig = TriggerRecoveryCoalesced
			} else if def.MisfirePolicy == MisfireCatchUp {
				trig = TriggerRecoveryCatchUp
			}
		}
		occ := s.newOccurrenceLocked(st, firstNominal, firstSched, trig, 1, nowUTC)
		return []Occurrence{occ}

	case KindFixedDelay:
		// Clear NextRunAt while in-flight; next run will be anchored on attempt completion
		st.nextRunAt = time.Time{}
		if def.MisfireThreshold > 0 && nowUTC.Sub(firstSched) > def.MisfireThreshold {
			switch def.MisfirePolicy {
			case MisfireSkip:
				s.recordSkippedMisfireLocked(st, firstNominal, nowUTC, 1)
				nextNom := nowUTC.Add(def.Interval)
				st.lastNominalAt = nextNom
				st.nextRunAt = s.applyJitter(nextNom, def.Jitter)
				_ = s.persistScheduleUpsertLocked(st, nowUTC)
				return nil
			case MisfireCoalesce:
				if nowUTC.Sub(firstNominal) > def.MaxCatchUpAge {
					s.recordSkippedMisfireLocked(st, firstNominal, nowUTC, 1)
					nextNom := nowUTC.Add(def.Interval)
					st.lastNominalAt = nextNom
					st.nextRunAt = s.applyJitter(nextNom, def.Jitter)
					_ = s.persistScheduleUpsertLocked(st, nowUTC)
					return nil
				}
				st.coalescedMisfireCount++
				s.totalCoalescedMisfire.Add(1)
				return []Occurrence{s.newOccurrenceLocked(st, firstNominal, nowUTC, TriggerRecoveryCoalesced, 1, nowUTC)}
			case MisfireCatchUp:
				if nowUTC.Sub(firstNominal) > def.MaxCatchUpAge {
					s.recordSkippedMisfireLocked(st, firstNominal, nowUTC, 1)
					nextNom := nowUTC.Add(def.Interval)
					st.lastNominalAt = nextNom
					st.nextRunAt = s.applyJitter(nextNom, def.Jitter)
					_ = s.persistScheduleUpsertLocked(st, nowUTC)
					return nil
				}
				st.catchUpCount++
				s.totalCatchUp.Add(1)
				return []Occurrence{s.newOccurrenceLocked(st, firstNominal, nowUTC, TriggerRecoveryCatchUp, 1, nowUTC)}
			}
		}
		return []Occurrence{s.newOccurrenceLocked(st, firstNominal, firstSched, TriggerScheduled, 1, nowUTC)}

	case KindFixedRate, KindCron:
		slots, extraSkipped, nextFutureNom := s.enumerateDueSlotsLocked(st, firstNominal, nowUTC)
		if !nextFutureNom.IsZero() {
			st.lastNominalAt = nextFutureNom
			st.nextRunAt = s.applyJitter(nextFutureNom, def.Jitter)
		} else {
			st.nextRunAt = time.Time{}
		}
		if extraSkipped > 0 {
			s.recordSkippedMisfireLocked(st, firstNominal, nowUTC, extraSkipped)
		}
		if len(slots) == 0 {
			_ = s.persistScheduleUpsertLocked(st, nowUTC)
			return nil
		}

		// Single timely slot
		if len(slots) == 1 && extraSkipped == 0 {
			isMisfire := def.MisfireThreshold > 0 && nowUTC.Sub(firstSched) > def.MisfireThreshold
			if !isMisfire {
				return []Occurrence{s.newOccurrenceLocked(st, slots[0], firstSched, TriggerScheduled, 1, nowUTC)}
			}
			switch def.MisfirePolicy {
			case MisfireSkip:
				s.recordSkippedMisfireLocked(st, slots[0], nowUTC, 1)
				_ = s.persistScheduleUpsertLocked(st, nowUTC)
				return nil
			case MisfireCoalesce:
				if nowUTC.Sub(slots[0]) > def.MaxCatchUpAge {
					s.recordSkippedMisfireLocked(st, slots[0], nowUTC, 1)
					_ = s.persistScheduleUpsertLocked(st, nowUTC)
					return nil
				}
				st.coalescedMisfireCount++
				s.totalCoalescedMisfire.Add(1)
				return []Occurrence{s.newOccurrenceLocked(st, slots[0], nowUTC, TriggerRecoveryCoalesced, 1, nowUTC)}
			case MisfireCatchUp:
				if nowUTC.Sub(slots[0]) > def.MaxCatchUpAge {
					s.recordSkippedMisfireLocked(st, slots[0], nowUTC, 1)
					_ = s.persistScheduleUpsertLocked(st, nowUTC)
					return nil
				}
				st.catchUpCount++
				s.totalCatchUp.Add(1)
				return []Occurrence{s.newOccurrenceLocked(st, slots[0], slots[0], TriggerRecoveryCatchUp, 1, nowUTC)}
			}
		}

		// Multiple overdue slots (downtime, suspension, pause, or overload)
		switch def.MisfirePolicy {
		case MisfireSkip:
			lastSlot := slots[len(slots)-1]
			// If MisfireThreshold is set and even the latest slot is older than MisfireThreshold, skip all
			if def.MisfireThreshold > 0 && nowUTC.Sub(lastSlot) > def.MisfireThreshold {
				s.recordSkippedMisfireLocked(st, slots[0], nowUTC, int64(len(slots)))
				_ = s.persistScheduleUpsertLocked(st, nowUTC)
				return nil
			}
			// Otherwise skip the strictly older missed slots and run the current slot once
			if len(slots) > 1 {
				s.recordSkippedMisfireLocked(st, slots[0], nowUTC, int64(len(slots)-1))
			}
			return []Occurrence{s.newOccurrenceLocked(st, lastSlot, lastSlot, TriggerScheduled, 1, nowUTC)}

		case MisfireCoalesce:
			var eligible []time.Time
			var tooOld int64
			for _, sl := range slots {
				if nowUTC.Sub(sl) <= def.MaxCatchUpAge {
					eligible = append(eligible, sl)
				} else {
					tooOld++
				}
			}
			if tooOld > 0 {
				s.recordSkippedMisfireLocked(st, slots[0], nowUTC, tooOld)
			}
			if len(eligible) == 0 {
				_ = s.persistScheduleUpsertLocked(st, nowUTC)
				return nil
			}
			st.coalescedMisfireCount++
			s.totalCoalescedMisfire.Add(1)
			latest := eligible[len(eligible)-1]
			return []Occurrence{s.newOccurrenceLocked(st, latest, nowUTC, TriggerRecoveryCoalesced, len(eligible), nowUTC)}

		case MisfireCatchUp:
			var eligible []time.Time
			var skipped int64
			for _, sl := range slots {
				if nowUTC.Sub(sl) <= def.MaxCatchUpAge {
					eligible = append(eligible, sl)
				} else {
					skipped++
				}
			}
			maxCatchUp := def.MaxCatchUpCount
			if maxCatchUp <= 0 {
				maxCatchUp = 10
			}
			if len(eligible) > maxCatchUp {
				excess := len(eligible) - maxCatchUp
				skipped += int64(excess)
				eligible = eligible[excess:]
			}
			if skipped > 0 {
				s.recordSkippedMisfireLocked(st, slots[0], nowUTC, skipped)
			}
			if len(eligible) == 0 {
				_ = s.persistScheduleUpsertLocked(st, nowUTC)
				return nil
			}
			out := make([]Occurrence, 0, len(eligible))
			for _, sl := range eligible {
				st.catchUpCount++
				s.totalCatchUp.Add(1)
				out = append(out, s.newOccurrenceLocked(st, sl, sl, TriggerRecoveryCatchUp, 1, nowUTC))
			}
			return out
		}
	}
	return nil
}

func (s *Scheduler) enumerateDueSlotsLocked(st *scheduleState, firstNominal, nowUTC time.Time) (slots []time.Time, extraSkipped int64, nextFuture time.Time) {
	if cal := s.calendarForLocked(st); cal != nil {
		return s.enumerateDueSlotsWithCalendarLocked(st, cal, firstNominal, nowUTC)
	}
	maxMaterialized := st.def.MaxCatchUpCount
	if maxMaterialized < 64 {
		maxMaterialized = 64
	}
	if maxMaterialized > 512 {
		maxMaterialized = 512
	}

	if st.def.Kind == KindFixedRate {
		interval := st.def.Interval
		if interval <= 0 {
			return []time.Time{firstNominal}, 0, time.Time{}
		}
		if nowUTC.Before(firstNominal) {
			return []time.Time{firstNominal}, 0, firstNominal.Add(interval)
		}
		totalSteps := int64(nowUTC.Sub(firstNominal)/interval) + 1
		nextFuture = firstNominal.Add(time.Duration(totalSteps) * interval)
		startStep := int64(0)
		if totalSteps > int64(maxMaterialized) {
			startStep = totalSteps - int64(maxMaterialized)
			extraSkipped = startStep
		}
		slots = make([]time.Time, 0, int(totalSteps-startStep))
		for i := startStep; i < totalSteps; i++ {
			slots = append(slots, firstNominal.Add(time.Duration(i)*interval))
		}
		return slots, extraSkipped, nextFuture
	}

	// KindCron
	if st.cronSched == nil {
		return nil, 0, time.Time{}
	}
	cur := firstNominal
	for !nowUTC.Before(cur) {
		if len(slots) >= maxMaterialized {
			// Drop oldest slot and count as extraSkipped to bound memory
			slots = append(slots[1:], cur)
			extraSkipped++
		} else {
			slots = append(slots, cur)
		}
		next, ok := st.cronSched.NextInLocation(cur, st.loc, st.def.DOMDOWMode, st.def.DSTPolicy)
		if !ok || !next.UTC().After(cur.UTC()) {
			return slots, extraSkipped, time.Time{}
		}
		cur = next.UTC()
	}
	return slots, extraSkipped, cur
}

func (s *Scheduler) recordSkippedMisfireLocked(st *scheduleState, nominal, nowUTC time.Time, count int64) {
	if count <= 0 {
		return
	}
	st.skippedMisfireCount += count
	s.totalSkippedMisfire.Add(count)
	st.sequence++
	occ := Occurrence{
		ID:             fmt.Sprintf("occ-%s-%d", st.def.ID, st.sequence),
		ScheduleID:     st.def.ID,
		ScheduleName:   st.def.Name,
		TaskName:       st.def.TaskName,
		Sequence:       st.sequence,
		NominalTime:    nominal,
		ScheduledTime:  nominal,
		TriggerSource:  TriggerScheduled,
		CoalescedCount: int(count),
		State:          OccurrenceSkippedMisfire,
		CreatedAt:      nowUTC,
		CompletedAt:    nowUTC,
	}
	s.appendOccurrenceHistoryLocked(st, occ)
	s.emitEvent(Event{
		Type:           EventOccurrenceMisfired,
		Timestamp:      nowUTC,
		ScheduleID:     st.def.ID,
		ScheduleName:   st.def.Name,
		TaskName:       st.def.TaskName,
		OccurrenceID:   occ.ID,
		Sequence:       occ.Sequence,
		CoalescedCount: int(count),
		Reason:         "skipped_misfire",
	})
}

func (s *Scheduler) newOccurrenceLocked(st *scheduleState, nominal, schedTime time.Time, source TriggerSource, coalesced int, nowUTC time.Time) Occurrence {
	st.sequence++
	st.scheduledCount++
	s.totalScheduled.Add(1)
	if coalesced <= 0 {
		coalesced = 1
	}
	occ := Occurrence{
		ID:             fmt.Sprintf("occ-%s-%d", st.def.ID, st.sequence),
		ScheduleID:     st.def.ID,
		ScheduleName:   st.def.Name,
		TaskName:       st.def.TaskName,
		Sequence:       st.sequence,
		NominalTime:    nominal,
		ScheduledTime:  schedTime,
		TriggerSource:  source,
		CoalescedCount: coalesced,
		State:          OccurrencePending,
		CreatedAt:      nowUTC,
	}
	s.emitEvent(Event{
		Type:           EventOccurrenceScheduled,
		Timestamp:      nowUTC,
		ScheduleID:     st.def.ID,
		ScheduleName:   st.def.Name,
		TaskName:       st.def.TaskName,
		OccurrenceID:   occ.ID,
		Sequence:       occ.Sequence,
		TriggerSource:  source,
		CoalescedCount: coalesced,
	})
	return occ
}

func (s *Scheduler) admitOccurrenceLocked(st *scheduleState, occ Occurrence, nowUTC time.Time, bypassOverlap bool, async bool) (Occurrence, []readyQueueItem) {
	activeCount := len(st.activeAttempts)

	if activeCount > 0 && !bypassOverlap {
		switch st.def.OverlapPolicy {
		case OverlapSkip:
			occ.State = OccurrenceSkippedOverlap
			occ.CompletedAt = nowUTC
			st.skippedOverlapCount++
			s.totalSkippedOverlap.Add(1)
			s.appendOccurrenceHistoryLocked(st, occ)
			_ = s.persistScheduleUpsertLocked(st, nowUTC)
			s.emitEvent(Event{
				Type:         EventOccurrenceSkipped,
				Timestamp:    nowUTC,
				ScheduleID:   st.def.ID,
				ScheduleName: st.def.Name,
				TaskName:     st.def.TaskName,
				OccurrenceID: occ.ID,
				Sequence:     occ.Sequence,
				Reason:       "overlap_skip",
			})
			return occ, nil

		case OverlapAllow:
			if activeCount >= st.def.MaxConcurrent {
				occ.State = OccurrenceSkippedOverlap
				occ.CompletedAt = nowUTC
				st.skippedOverlapCount++
				s.totalSkippedOverlap.Add(1)
				s.appendOccurrenceHistoryLocked(st, occ)
				_ = s.persistScheduleUpsertLocked(st, nowUTC)
				s.emitEvent(Event{
					Type:         EventOccurrenceSkipped,
					Timestamp:    nowUTC,
					ScheduleID:   st.def.ID,
					ScheduleName: st.def.Name,
					TaskName:     st.def.TaskName,
					OccurrenceID: occ.ID,
					Sequence:     occ.Sequence,
					Reason:       "max_concurrent_reached",
				})
				return occ, nil
			}

		case OverlapDefer:
			if len(st.deferredQueue) < st.def.MaxPendingOccurrences && s.totalPendingCountLocked() < s.opts.MaxPendingTotal {
				occ.TriggerSource = TriggerDeferredOverlap
				st.deferredQueue = append(st.deferredQueue, occ)
				st.deferredOverlapCount++
				s.totalDeferredOverlap.Add(1)
				s.appendOccurrenceHistoryLocked(st, occ)
				return occ, nil
			}
			occ.State = OccurrenceSkippedOverlap
			occ.CompletedAt = nowUTC
			st.skippedOverlapCount++
			s.totalSkippedOverlap.Add(1)
			s.appendOccurrenceHistoryLocked(st, occ)
			_ = s.persistScheduleUpsertLocked(st, nowUTC)
			s.emitEvent(Event{
				Type:         EventOccurrenceSkipped,
				Timestamp:    nowUTC,
				ScheduleID:   st.def.ID,
				ScheduleName: st.def.Name,
				TaskName:     st.def.TaskName,
				OccurrenceID: occ.ID,
				Sequence:     occ.Sequence,
				Reason:       "defer_queue_full",
			})
			return occ, nil

		case OverlapCoalesce:
			if st.coalescedPending == nil {
				cp := occ
				cp.TriggerSource = TriggerDeferredOverlap
				st.coalescedPending = &cp
			} else {
				st.coalescedPending.CoalescedCount += occ.CoalescedCount
				st.coalescedPending.NominalTime = occ.NominalTime
				st.coalescedPending.ScheduledTime = occ.ScheduledTime
			}
			st.coalescedOverlapCount++
			s.totalCoalescedOverlap.Add(1)
			return *st.coalescedPending, nil

		case OverlapReplace:
			// Request cooperative cancellation on all active attempts for this schedule.
			// Never assume cancellation means the handler stopped: replacementPending
			// is only launched once len(st.activeAttempts) reaches 0 in finishExecution.
			for _, h := range st.activeAttempts {
				h.cancelRequested = true
				if h.cancel != nil {
					h.cancel()
				}
			}
			if st.replacementPending != nil {
				superseded := *st.replacementPending
				superseded.State = OccurrenceCanceled
				superseded.CompletedAt = nowUTC
				superseded.LastError = "superseded by newer replacement occurrence"
				st.canceledCount++
				s.totalCanceled.Add(1)
				s.appendOccurrenceHistoryLocked(st, superseded)
			}
			cp := occ
			st.replacementPending = &cp
			st.replacedOverlapCount++
			s.totalReplacedOverlap.Add(1)
			return cp, nil
		}
	}

	// Global capacity check
	if s.activeExecutions >= s.opts.MaxActiveExecutions {
		if s.opts.AdmissionPolicy == AdmissionQueue && s.totalPendingCountLocked() < s.opts.MaxPendingTotal {
			s.globalReadyQueue = append(s.globalReadyQueue, readyQueueItem{st: st, occ: occ, async: async})
			s.appendOccurrenceHistoryLocked(st, occ)
			return occ, nil
		}
		occ.State = OccurrenceRejectedCapacity
		occ.CompletedAt = nowUTC
		occ.LastError = ErrCapacityExceeded.Error()
		st.rejectedCapacityCount++
		s.totalRejectedCapacity.Add(1)
		if st.def.Kind == KindFixedDelay && st.nextRunAt.IsZero() {
			nextNom := nowUTC.Add(st.def.Interval)
			st.lastNominalAt = nextNom
			st.nextRunAt = s.applyJitter(nextNom, st.def.Jitter)
		}
		s.appendOccurrenceHistoryLocked(st, occ)
		_ = s.persistScheduleUpsertLocked(st, nowUTC)
		s.emitEvent(Event{
			Type:         EventOccurrenceRejected,
			Timestamp:    nowUTC,
			ScheduleID:   st.def.ID,
			ScheduleName: st.def.Name,
			TaskName:     st.def.TaskName,
			OccurrenceID: occ.ID,
			Sequence:     occ.Sequence,
			Reason:       "global_capacity_exceeded",
		})
		return occ, nil
	}

	return s.reserveExecutionSlotLocked(st, occ, nowUTC, async)
}

func (s *Scheduler) reserveExecutionSlotLocked(st *scheduleState, occ Occurrence, nowUTC time.Time, async bool) (Occurrence, []readyQueueItem) {
	s.activeExecutions++
	occ.State = OccurrenceRunning
	attID := fmt.Sprintf("att-%s-1", occ.ID)
	// Store nil-cancel placeholder before unlocking so concurrent ticks see activeAttempts > 0 immediately
	// without allocating a throwaway context.WithCancel per occurrence.
	s.wg.Add(1)
	st.activeAttempts[attID] = &activeAttemptHandle{
		attemptID:    attID,
		occurrenceID: occ.ID,
		occurrence:   occ,
		attempt: Attempt{
			AttemptID:     attID,
			OccurrenceID:  occ.ID,
			ScheduleID:    st.def.ID,
			ScheduleName:  st.def.Name,
			TaskName:      st.def.TaskName,
			Sequence:      occ.Sequence,
			AttemptNumber: 1,
			TriggerSource: occ.TriggerSource,
			NominalTime:   occ.NominalTime,
			ScheduledTime: occ.ScheduledTime,
			StartedAt:     nowUTC,
			Outcome:       AttemptRunning,
		},
		cancel: nil,
	}
	s.appendOccurrenceHistoryLocked(st, occ)
	return occ, []readyQueueItem{{st: st, occ: occ, async: async}}
}

func (s *Scheduler) launchExecution(parentCtx context.Context, st *scheduleState, occ Occurrence, async bool, argsOverride map[string]string) {
	run := func() {
		defer s.wg.Done()
		s.executeOccurrence(parentCtx, st, occ, async, argsOverride)
	}
	if async {
		go run()
	} else {
		run()
	}
}

func (s *Scheduler) executeOccurrence(parentCtx context.Context, st *scheduleState, occ Occurrence, async bool, argsOverride map[string]string) {
	initialAttID := fmt.Sprintf("att-%s-1", occ.ID)

	s.mu.Lock()
	def := st.def
	handler := s.handlers[def.TaskName]
	dispatcher := s.dispatcher
	leaseCoord := s.leaseCoord
	if leaseCoord == nil && def.OnOneServer {
		leaseCoord = s.clusterLeaseCoord
	}
	leaseTTL := s.opts.LeaseTTL
	if def.LeaseTTL > 0 {
		leaseTTL = def.LeaseTTL
	}
	useDispatch := def.ExecutionMode == ExecutionModeDispatch || (def.ExecutionMode == ExecutionModeAuto && handler == nil && dispatcher != nil)
	baseCtx := parentCtx
	if s.runCtx != nil && parentCtx == context.Background() {
		baseCtx = s.runCtx
	}
	execCtx, execCancel := context.WithCancel(baseCtx)
	if h, ok := st.activeAttempts[initialAttID]; ok {
		h.cancel = execCancel
		if h.cancelRequested {
			execCancel()
		}
	}
	s.mu.Unlock()
	defer execCancel()

	// Optional distributed LeaseCoordinator check + active fencing renewal heartbeat
	var activeFenceToken uint64
	if leaseCoord != nil {
		tok, acquired, lerr := leaseCoord.Acquire(execCtx, def.ID, occ.ID, leaseTTL)
		if lerr != nil || !acquired {
			s.totalLeaseRejections.Add(1)
			s.finishOccurrenceWithoutRun(st, occ, initialAttID, OccurrenceSkippedOverlap, AttemptCanceled, "distributed lease not acquired", async)
			return
		}
		curToken := tok
		activeFenceToken = effectiveFencingToken(tok)
		occ.FencingToken = activeFenceToken
		s.mu.Lock()
		if h, ok := st.activeAttempts[initialAttID]; ok {
			h.occurrence.FencingToken = activeFenceToken
		}
		s.appendOccurrenceHistoryLocked(st, occ)
		s.mu.Unlock()

		defer func() {
			relCtx, relCancel := context.WithTimeout(context.Background(), 2*time.Second)
			_ = leaseCoord.Release(relCtx, curToken)
			relCancel()
		}()

		if leaseTTL > 0 {
			renewInterval := leaseTTL / 3
			if renewInterval <= 0 {
				renewInterval = time.Millisecond
			}
			stopRenew := make(chan struct{})
			renewDone := make(chan struct{})
			go func() {
				defer close(renewDone)
				timer := s.clock.NewTimer(renewInterval)
				defer timer.Stop()
				for {
					select {
					case <-stopRenew:
						return
					case <-execCtx.Done():
						return
					case <-timer.C():
						renewed, rerr := leaseCoord.Renew(execCtx, curToken, leaseTTL)
						if rerr != nil {
							execCancel()
							return
						}
						curToken = renewed
						timer.Reset(renewInterval)
					}
				}
			}()
			defer func() {
				close(stopRenew)
				<-renewDone
			}()
		}
	}

	mergedArgs := cloneArgsMap(def.Args)
	if len(argsOverride) > 0 {
		if mergedArgs == nil {
			mergedArgs = make(map[string]string, len(argsOverride))
		}
		for k, v := range argsOverride {
			mergedArgs[k] = v
		}
	}

	maxAttempts := def.RetryPolicy.MaxAttempts
	if maxAttempts <= 0 {
		maxAttempts = 1
	}
	if useDispatch && !def.RetryPolicy.AllowDispatchRetries {
		maxAttempts = 1
	}

	idempotencyKey := occurrenceIdempotencyKey(def.ID, occ)
	var finalOutcome AttemptOutcome
	var finalErr error
	var lastAtt Attempt

	for attemptNum := 1; attemptNum <= maxAttempts; attemptNum++ {
		if attemptNum > 1 {
			s.totalRetries.Add(1)
			s.mu.Lock()
			st.retryAttemptsCount++
			s.mu.Unlock()

			backoff := computeRetryBackoff(def.RetryPolicy, attemptNum-1)
			if backoff > 0 {
				retryTimer := s.clock.NewTimer(backoff)
				select {
				case <-execCtx.Done():
					retryTimer.Stop()
					finalOutcome = AttemptCanceled
					finalErr = execCtx.Err()
					break
				case <-retryTimer.C():
				}
				if finalOutcome == AttemptCanceled {
					break
				}
			}
		}

		startNow := s.clock.Now().UTC()
		lag := startNow.Sub(occ.ScheduledTime.UTC())
		if lag < 0 {
			lag = 0
		}
		s.recordLagMetric(lag)

		attID := fmt.Sprintf("att-%s-%d", occ.ID, attemptNum)
		att := Attempt{
			AttemptID:     attID,
			OccurrenceID:  occ.ID,
			ScheduleID:    def.ID,
			ScheduleName:  def.Name,
			TaskName:      def.TaskName,
			Sequence:      occ.Sequence,
			AttemptNumber: attemptNum,
			TriggerSource: occ.TriggerSource,
			NominalTime:   occ.NominalTime,
			ScheduledTime: occ.ScheduledTime,
			StartedAt:     startNow,
			SchedulingLag: lag,
			Outcome:       AttemptRunning,
		}

		s.mu.Lock()
		st.startedCount++
		s.totalStarted.Add(1)
		st.lastRunAt = startNow
		st.lastSchedulingLag = lag
		if attemptNum > 1 {
			delete(st.activeAttempts, fmt.Sprintf("att-%s-%d", occ.ID, attemptNum-1))
			st.activeAttempts[attID] = &activeAttemptHandle{
				attemptID:    attID,
				occurrenceID: occ.ID,
				occurrence:   occ,
				attempt:      att,
				cancel:       execCancel,
			}
		} else if h, ok := st.activeAttempts[initialAttID]; ok {
			h.attempt = att
		}
		if s.store != nil && !def.EphemeralOnly {
			if perr := s.store.appendEntry(walEntry{
				Op:         walOpAttemptStart,
				Timestamp:  startNow,
				ScheduleID: def.ID,
				AttemptID:  attID,
				InFlight:   &persistedInFlightAttempt{Occurrence: occ, Attempt: att},
				Schedule:   s.toPersistedRecordLocked(st),
			}, nil); perr != nil {
				s.totalPersistenceErrs.Add(1)
				s.emitEvent(Event{
					Type:       EventPersistenceError,
					Timestamp:  startNow,
					ScheduleID: def.ID,
					Error:      perr.Error(),
				})
			}
		}
		s.mu.Unlock()

		s.emitEvent(Event{
			Type:          EventOccurrenceStarted,
			Timestamp:     startNow,
			ScheduleID:    def.ID,
			ScheduleName:  def.Name,
			TaskName:      def.TaskName,
			OccurrenceID:  occ.ID,
			AttemptID:     attID,
			Sequence:      occ.Sequence,
			AttemptNumber: attemptNum,
			TriggerSource: occ.TriggerSource,
			SchedulingLag: lag,
		})

		timeout := def.Timeout
		if timeout <= 0 {
			timeout = s.opts.DefaultTimeout
		}
		attCtx, attCancel := context.WithTimeout(execCtx, timeout)

		var panicked bool
		var callErr error
		if useDispatch {
			if dispatcher == nil {
				callErr = ErrUnregisteredHandler
			} else {
				env := DispatchEnvelope{
					OccurrenceID:         occ.ID,
					ScheduleID:           def.ID,
					ScheduleName:         def.Name,
					TaskName:             def.TaskName,
					Sequence:             occ.Sequence,
					NominalTime:          occ.NominalTime,
					ScheduledTime:        occ.ScheduledTime,
					DispatchedAt:         startNow,
					TriggerSource:        occ.TriggerSource,
					CoalescedCount:       occ.CoalescedCount,
					FencingToken:         activeFenceToken,
					ParentScheduleID:     occ.ParentScheduleID,
					ParentOccurrenceID:   occ.ParentOccurrenceID,
					ParentIdempotencyKey: occ.ParentIdempotencyKey,
					IdempotencyKey:       idempotencyKey,
					Timeout:              timeout,
					Args:                 cloneArgsMap(mergedArgs),
				}
				callErr, panicked = invokeDispatcherSafe(attCtx, dispatcher, env)
			}
		} else {
			if handler == nil {
				callErr = ErrUnregisteredHandler
			} else {
				ec := ExecutionContext{
					ScheduleID:           def.ID,
					ScheduleName:         def.Name,
					TaskName:             def.TaskName,
					Kind:                 def.Kind,
					OccurrenceID:         occ.ID,
					AttemptID:            attID,
					Sequence:             occ.Sequence,
					AttemptNumber:        attemptNum,
					MaxAttempts:          maxAttempts,
					NominalTime:          occ.NominalTime,
					ScheduledTime:        occ.ScheduledTime,
					StartedAt:            startNow,
					SchedulingLag:        lag,
					TriggerSource:        occ.TriggerSource,
					CoalescedCount:       occ.CoalescedCount,
					FencingToken:         activeFenceToken,
					ParentScheduleID:     occ.ParentScheduleID,
					ParentOccurrenceID:   occ.ParentOccurrenceID,
					ParentIdempotencyKey: occ.ParentIdempotencyKey,
					IdempotencyKey:       idempotencyKey,
					Args:                 cloneArgsMap(mergedArgs),
				}
				callErr, panicked = invokeHandlerSafe(attCtx, handler, ec)
			}
		}

		finishNow := s.clock.Now().UTC()
		dur := finishNow.Sub(startNow)
		if dur < 0 {
			dur = 0
		}
		s.recordDurationMetric(dur)
		att.FinishedAt = finishNow
		att.Duration = dur

		attCtxErr := attCtx.Err()
		execCtxErr := execCtx.Err()
		attCancel()

		if callErr == nil {
			if useDispatch {
				att.Outcome = AttemptDispatched
				finalOutcome = AttemptDispatched
			} else {
				att.Outcome = AttemptSucceeded
				finalOutcome = AttemptSucceeded
			}
			finalErr = nil
			lastAtt = att
			s.mu.Lock()
			s.appendAttemptHistoryLocked(st, att)
			s.mu.Unlock()
			break
		}

		finalErr = callErr
		att.Error = callErr.Error()
		if panicked {
			att.Outcome = AttemptPanicked
			finalOutcome = AttemptPanicked
		} else if errors.Is(callErr, context.DeadlineExceeded) || errors.Is(attCtxErr, context.DeadlineExceeded) {
			att.Outcome = AttemptTimedOut
			finalOutcome = AttemptTimedOut
		} else if errors.Is(callErr, context.Canceled) || errors.Is(execCtxErr, context.Canceled) {
			att.Outcome = AttemptCanceled
			finalOutcome = AttemptCanceled
		} else {
			att.Outcome = AttemptFailed
			finalOutcome = AttemptFailed
		}
		lastAtt = att

		s.mu.Lock()
		s.appendAttemptHistoryLocked(st, att)
		s.mu.Unlock()

		// Do not retry if canceled or if handler is unregistered
		if finalOutcome == AttemptCanceled || errors.Is(callErr, ErrUnregisteredHandler) {
			break
		}
	}

	s.completeExecution(parentCtx, st, occ, lastAtt, finalOutcome, finalErr, async)
}

func (s *Scheduler) finishOccurrenceWithoutRun(st *scheduleState, occ Occurrence, attID string, occState OccurrenceState, outcome AttemptOutcome, reason string, async bool) {
	nowUTC := s.clock.Now().UTC()
	s.mu.Lock()
	delete(st.activeAttempts, attID)
	s.activeExecutions--
	occ.State = occState
	occ.LastError = reason
	occ.CompletedAt = nowUTC
	s.appendOccurrenceHistoryLocked(st, occ)
	nextItems := s.advanceQueueAfterCompletionLocked(st, nowUTC, async)
	s.mu.Unlock()

	for _, item := range nextItems {
		s.launchExecution(context.Background(), item.st, item.occ, item.async, nil)
	}
}

func (s *Scheduler) completeExecution(parentCtx context.Context, st *scheduleState, occ Occurrence, lastAtt Attempt, outcome AttemptOutcome, finalErr error, async bool) {
	finishNow := s.clock.Now().UTC()

	s.mu.Lock()
	for k, h := range st.activeAttempts {
		if h.occurrenceID == occ.ID {
			delete(st.activeAttempts, k)
		}
	}
	s.activeExecutions--

	occ.Attempts = lastAtt.AttemptNumber
	occ.CompletedAt = finishNow
	st.lastCompletedAt = finishNow
	st.lastDuration = lastAtt.Duration
	st.lastOutcome = outcome

	var evType EventType
	switch outcome {
	case AttemptSucceeded:
		occ.State = OccurrenceSucceeded
		occ.LastError = ""
		st.lastError = ""
		st.completedCount++
		s.totalCompleted.Add(1)
		evType = EventOccurrenceCompleted
	case AttemptDispatched:
		occ.State = OccurrenceDispatched
		occ.LastError = ""
		st.lastError = ""
		st.dispatchedCount++
		s.totalDispatched.Add(1)
		evType = EventOccurrenceDispatched
	case AttemptPanicked:
		occ.State = OccurrenceFailed
		if finalErr != nil {
			occ.LastError = finalErr.Error()
			st.lastError = finalErr.Error()
		}
		st.panickedCount++
		st.failedCount++
		s.totalPanicked.Add(1)
		s.totalFailed.Add(1)
		evType = EventOccurrenceFailed
	case AttemptTimedOut:
		occ.State = OccurrenceFailed
		if finalErr != nil {
			occ.LastError = finalErr.Error()
			st.lastError = finalErr.Error()
		}
		st.timedOutCount++
		st.failedCount++
		s.totalTimedOut.Add(1)
		s.totalFailed.Add(1)
		evType = EventOccurrenceFailed
	case AttemptCanceled:
		occ.State = OccurrenceCanceled
		if finalErr != nil {
			occ.LastError = finalErr.Error()
			st.lastError = finalErr.Error()
		}
		st.canceledCount++
		s.totalCanceled.Add(1)
		evType = EventOccurrenceCanceled
	default:
		occ.State = OccurrenceFailed
		if finalErr != nil {
			occ.LastError = finalErr.Error()
			st.lastError = finalErr.Error()
		}
		st.failedCount++
		s.totalFailed.Add(1)
		evType = EventOccurrenceFailed
	}

	if !st.removed {
		if st.def.Kind == KindOneTimeAt || st.def.Kind == KindOneTimeDelay {
			if len(st.activeAttempts) == 0 && len(st.deferredQueue) == 0 && st.coalescedPending == nil && st.replacementPending == nil {
				st.status = StatusCompleted
				st.nextRunAt = time.Time{}
			}
		} else if st.def.Kind == KindFixedDelay && !st.def.Paused && st.status == StatusActive {
			// Fixed-delay recurrence is measured from completion of the execution attempt
			nextNom := finishNow.Add(st.def.Interval)
			if cal := s.calendarForLocked(st); cal != nil {
				if adj, ok := cal.adjustFixedSlot(nextNom, st.def.Interval, finishNow, st.loc, st.def.DSTPolicy); ok {
					nextNom = adj
				}
			}
			st.lastNominalAt = nextNom
			st.nextRunAt = s.applyJitter(nextNom, st.def.Jitter)
		}
	}

	s.appendOccurrenceHistoryLocked(st, occ)

	if s.store != nil && !st.def.EphemeralOnly && !st.removed {
		if perr := s.store.appendEntry(walEntry{
			Op:         walOpAttemptFinish,
			Timestamp:  finishNow,
			ScheduleID: st.def.ID,
			AttemptID:  lastAtt.AttemptID,
			Schedule:   s.toPersistedRecordLocked(st),
		}, s.exportPersistedStateLocked); perr != nil {
			s.totalPersistenceErrs.Add(1)
			s.emitEvent(Event{
				Type:       EventPersistenceError,
				Timestamp:  finishNow,
				ScheduleID: st.def.ID,
				Error:      perr.Error(),
			})
		}
	}

	schedID, schedName, taskName, schedKind := st.def.ID, st.def.Name, st.def.TaskName, st.def.Kind
	nextItems := s.advanceQueueAfterCompletionLocked(st, finishNow, async)
	if outcome == AttemptSucceeded && !st.removed {
		depItems := s.enqueueDependentChildrenLocked(schedID, occ, finishNow, async)
		nextItems = append(nextItems, depItems...)
	}
	s.mu.Unlock()

	s.emitEvent(Event{
		Type:          evType,
		Timestamp:     finishNow,
		ScheduleID:    schedID,
		ScheduleName:  schedName,
		TaskName:      taskName,
		OccurrenceID:  occ.ID,
		AttemptID:     lastAtt.AttemptID,
		Sequence:      occ.Sequence,
		AttemptNumber: lastAtt.AttemptNumber,
		TriggerSource: occ.TriggerSource,
		SchedulingLag: lastAtt.SchedulingLag,
		Duration:      lastAtt.Duration,
		Outcome:       outcome,
		Error:         occ.LastError,
	})

	if schedKind == KindFixedDelay {
		s.signalWake()
	}

	for _, item := range nextItems {
		s.launchExecution(parentCtx, item.st, item.occ, item.async, nil)
	}
}

func (s *Scheduler) advanceQueueAfterCompletionLocked(st *scheduleState, nowUTC time.Time, async bool) []readyQueueItem {
	if s.state == "stopping" || s.state == "stopped" {
		return nil
	}
	var out []readyQueueItem

	// 1. Check per-schedule replacement, coalesced, or deferred occurrences if schedule now has 0 active runs
	if !st.removed && !st.def.Paused && len(st.activeAttempts) == 0 && s.activeExecutions < s.opts.MaxActiveExecutions {
		if st.replacementPending != nil {
			nextOcc := *st.replacementPending
			st.replacementPending = nil
			_, items := s.reserveExecutionSlotLocked(st, nextOcc, nowUTC, async)
			out = append(out, items...)
		} else if st.coalescedPending != nil {
			nextOcc := *st.coalescedPending
			st.coalescedPending = nil
			_, items := s.reserveExecutionSlotLocked(st, nextOcc, nowUTC, async)
			out = append(out, items...)
		} else if len(st.deferredQueue) > 0 {
			nextOcc := st.deferredQueue[0]
			st.deferredQueue = st.deferredQueue[1:]
			_, items := s.reserveExecutionSlotLocked(st, nextOcc, nowUTC, async)
			out = append(out, items...)
		}
	}

	// 2. Drain globalReadyQueue while global capacity permits
	for len(s.globalReadyQueue) > 0 && s.activeExecutions < s.opts.MaxActiveExecutions {
		item := s.globalReadyQueue[0]
		s.globalReadyQueue = s.globalReadyQueue[1:]
		if item.st.removed || item.st.def.Paused {
			continue
		}
		_, items := s.reserveExecutionSlotLocked(item.st, item.occ, nowUTC, item.async)
		out = append(out, items...)
	}

	return out
}

func invokeHandlerSafe(ctx context.Context, fn HandlerFunc, ec ExecutionContext) (err error, panicked bool) {
	defer func() {
		if rec := recover(); rec != nil {
			panicked = true
			stack := string(debug.Stack())
			if len(stack) > 512 {
				stack = stack[:512]
			}
			err = fmt.Errorf("scheduled handler panic: %v (%s)", rec, strings.TrimSpace(stack))
		}
	}()
	return fn(ctx, ec), false
}

func invokeDispatcherSafe(ctx context.Context, d Dispatcher, env DispatchEnvelope) (err error, panicked bool) {
	defer func() {
		if rec := recover(); rec != nil {
			panicked = true
			err = fmt.Errorf("scheduled dispatcher panic: %v", rec)
		}
	}()
	return d.Dispatch(ctx, env), false
}

func computeRetryBackoff(rp RetryPolicy, retryIndex int) time.Duration {
	base := rp.InitialBackoff
	if base <= 0 {
		return 0
	}
	mult := rp.Multiplier
	if mult <= 1.0 {
		mult = 2.0
	}
	d := float64(base)
	for i := 1; i < retryIndex; i++ {
		d *= mult
		if rp.MaxBackoff > 0 && time.Duration(d) >= rp.MaxBackoff {
			return rp.MaxBackoff
		}
	}
	res := time.Duration(d)
	if rp.MaxBackoff > 0 && res > rp.MaxBackoff {
		res = rp.MaxBackoff
	}
	return res
}

func (s *Scheduler) normalizeAndValidateDefinition(def Definition) (Definition, *CronSchedule, *time.Location, error) {
	def.ID = strings.TrimSpace(def.ID)
	def.Name = strings.TrimSpace(def.Name)
	def.TaskName = strings.TrimSpace(def.TaskName)
	def.CronExpr = strings.TrimSpace(def.CronExpr)
	if def.CronExpr == "" && strings.TrimSpace(def.Cron) != "" {
		def.CronExpr = strings.TrimSpace(def.Cron)
	}
	def.Cron = ""
	if def.Handler == nil && def.Fn != nil {
		fn := def.Fn
		def.Handler = func(ctx context.Context, _ ExecutionContext) error {
			return fn(ctx)
		}
	}
	def.Fn = nil
	def.TimeZone = strings.TrimSpace(def.TimeZone)
	def.CalendarName = strings.TrimSpace(def.CalendarName)
	def.TriggerAfterSuccessOf = cleanScheduleRefSlice(def.TriggerAfterSuccessOf)
	def.OnSuccessTrigger = cleanScheduleRefSlice(def.OnSuccessTrigger)

	if def.ID == "" && def.Name == "" {
		return def, nil, nil, fmt.Errorf("%w: schedule ID or Name is required", ErrInvalidDefinition)
	}
	if def.ID == "" {
		def.ID = def.Name
	}
	if def.Name == "" {
		def.Name = def.ID
	}
	if def.TaskName == "" {
		def.TaskName = def.ID
	}

	loc := s.defaultLoc
	if def.TimeZone == "" {
		def.TimeZone = s.defaultTZName
	} else {
		var err error
		loc, err = ResolveLocation(def.TimeZone)
		if err != nil {
			return def, nil, nil, err
		}
	}

	// Infer ScheduleKind if omitted
	if def.Kind == "" {
		switch {
		case def.CronExpr != "":
			def.Kind = KindCron
		case def.Interval > 0:
			def.Kind = KindFixedRate
		case def.Delay > 0:
			def.Kind = KindOneTimeDelay
		case !def.RunAt.IsZero():
			def.Kind = KindOneTimeAt
		case len(def.TriggerAfterSuccessOf) > 0:
			def.Kind = KindDependency
		default:
			return def, nil, nil, fmt.Errorf("%w: cannot infer ScheduleKind for %q", ErrInvalidDefinition, def.ID)
		}
	}

	var cronSched *CronSchedule
	switch def.Kind {
	case KindDependency:
		// Purely event/dependency-triggered schedule (fires on parent AttemptSucceeded or manual Trigger).
	case KindOneTimeAt:
		if def.RunAt.IsZero() {
			return def, nil, nil, fmt.Errorf("%w: KindOneTimeAt requires non-zero RunAt", ErrInvalidDefinition)
		}
	case KindOneTimeDelay:
		if def.Delay <= 0 {
			return def, nil, nil, fmt.Errorf("%w: KindOneTimeDelay requires Delay > 0", ErrInvalidDefinition)
		}
	case KindFixedRate, KindFixedDelay:
		if def.Interval <= 0 {
			return def, nil, nil, fmt.Errorf("%w: %s requires Interval > 0", ErrInvalidDefinition, def.Kind)
		}
		if def.Delay < 0 {
			return def, nil, nil, fmt.Errorf("%w: Delay cannot be negative", ErrInvalidDefinition)
		}
	case KindCron:
		if def.CronExpr == "" {
			return def, nil, nil, fmt.Errorf("%w: KindCron requires CronExpr", ErrInvalidDefinition)
		}
		if def.DOMDOWMode == "" {
			def.DOMDOWMode = DOMDOWOr
		}
		if def.DSTPolicy == "" {
			def.DSTPolicy = DSTSkipForwardRunOnce
		}
		var err error
		cronSched, err = ParseCronWithOptions(def.CronExpr, CronOptions{
			WithSeconds: def.CronSeconds,
			DOMDOWMode:  def.DOMDOWMode,
			DSTPolicy:   def.DSTPolicy,
			Location:    loc,
		})
		if err != nil {
			return def, nil, nil, err
		}
		def.CronExpr = cronSched.String()
	default:
		return def, nil, nil, fmt.Errorf("%w: unsupported ScheduleKind %q", ErrInvalidDefinition, def.Kind)
	}

	if def.Jitter < 0 {
		return def, nil, nil, fmt.Errorf("%w: Jitter cannot be negative", ErrInvalidDefinition)
	}
	if def.OverlapPolicy == "" {
		def.OverlapPolicy = OverlapSkip
	}
	switch def.OverlapPolicy {
	case OverlapSkip, OverlapAllow, OverlapDefer, OverlapCoalesce, OverlapReplace:
	default:
		return def, nil, nil, fmt.Errorf("%w: invalid OverlapPolicy %q", ErrInvalidDefinition, def.OverlapPolicy)
	}
	if def.MaxConcurrent <= 0 {
		if def.OverlapPolicy == OverlapAllow {
			def.MaxConcurrent = 4
		} else {
			def.MaxConcurrent = 1
		}
	}
	if def.MaxPendingOccurrences <= 0 {
		def.MaxPendingOccurrences = 1
	}
	if def.MaxPendingOccurrences > s.opts.MaxPendingTotal {
		def.MaxPendingOccurrences = s.opts.MaxPendingTotal
	}

	if def.MisfirePolicy == "" {
		def.MisfirePolicy = MisfireSkip
	}
	switch def.MisfirePolicy {
	case MisfireSkip, MisfireCoalesce, MisfireCatchUp:
	default:
		return def, nil, nil, fmt.Errorf("%w: invalid MisfirePolicy %q", ErrInvalidDefinition, def.MisfirePolicy)
	}
	if def.MaxCatchUpCount <= 0 {
		def.MaxCatchUpCount = 10
	}
	if def.MaxCatchUpAge <= 0 {
		def.MaxCatchUpAge = 24 * time.Hour
	}
	if def.Timeout <= 0 {
		def.Timeout = s.opts.DefaultTimeout
	}
	if def.ExecutionMode == "" {
		def.ExecutionMode = ExecutionModeAuto
	}
	switch def.ExecutionMode {
	case ExecutionModeAuto, ExecutionModeDirect, ExecutionModeDispatch:
	default:
		return def, nil, nil, fmt.Errorf("%w: invalid ExecutionMode %q", ErrInvalidDefinition, def.ExecutionMode)
	}
	if def.RetryPolicy.MaxAttempts <= 0 {
		def.RetryPolicy.MaxAttempts = 1
	}

	return def, cronSched, loc, nil
}

func (s *Scheduler) computeInitialNominalLocked(def Definition, cronSched *CronSchedule, loc *time.Location, nowUTC time.Time) (time.Time, bool) {
	if def.Kind == KindDependency {
		return time.Time{}, true
	}
	if def.CalendarName != "" {
		if cal := s.calendars[def.CalendarName]; cal != nil {
			return s.computeInitialNominalWithCalendarLocked(def, cronSched, loc, cal, nowUTC)
		}
	}
	switch def.Kind {
	case KindOneTimeAt:
		return def.RunAt.UTC(), true
	case KindOneTimeDelay:
		anchor := nowUTC
		if !def.RunAt.IsZero() {
			anchor = def.RunAt.UTC()
		}
		return anchor.Add(def.Delay), true
	case KindFixedRate, KindFixedDelay:
		if !def.RunAt.IsZero() {
			return def.RunAt.UTC(), true
		}
		if def.Delay > 0 {
			return nowUTC.Add(def.Delay), true
		}
		return nowUTC.Add(def.Interval), true
	case KindCron:
		anchor := nowUTC
		if !def.RunAt.IsZero() && def.RunAt.UTC().After(nowUTC) {
			anchor = def.RunAt.UTC().Add(-time.Second)
		}
		next, ok := cronSched.NextInLocation(anchor, loc, def.DOMDOWMode, def.DSTPolicy)
		if !ok {
			return time.Time{}, false
		}
		return next.UTC(), true
	default:
		return time.Time{}, false
	}
}

func (s *Scheduler) computeNextNominalAfterLocked(st *scheduleState, afterUTC time.Time) (time.Time, bool) {
	if st.def.Kind == KindDependency {
		return time.Time{}, false
	}
	if cal := s.calendarForLocked(st); cal != nil {
		return s.computeNextNominalWithCalendarLocked(st, cal, afterUTC)
	}
	switch st.def.Kind {
	case KindFixedRate, KindFixedDelay:
		return afterUTC.Add(st.def.Interval), true
	case KindCron:
		if st.cronSched == nil {
			return time.Time{}, false
		}
		next, ok := st.cronSched.NextInLocation(afterUTC, st.loc, st.def.DOMDOWMode, st.def.DSTPolicy)
		return next.UTC(), ok
	default:
		return time.Time{}, false
	}
}

func (s *Scheduler) applyJitter(base time.Time, jitter time.Duration) time.Time {
	if base.IsZero() || jitter <= 0 {
		return base
	}
	var b [8]byte
	_, _ = rand.Read(b[:])
	jitterNs := int64(binary.LittleEndian.Uint64(b[:]) % uint64(jitter))
	return base.Add(time.Duration(jitterNs))
}

func (s *Scheduler) lookupLocked(idOrName string) *scheduleState {
	key := strings.TrimSpace(idOrName)
	if st, ok := s.schedulesByID[key]; ok {
		return st
	}
	if st, ok := s.schedulesByName[key]; ok {
		return st
	}
	return nil
}

func (s *Scheduler) hasExecutorForLocked(st *scheduleState) bool {
	return s.hasExecutorForTaskLocked(st.def.TaskName, st.def.ExecutionMode)
}

func (s *Scheduler) hasExecutorForTaskLocked(taskName string, mode ExecutionMode) bool {
	_, hasHandler := s.handlers[taskName]
	hasDispatcher := s.dispatcher != nil
	switch mode {
	case ExecutionModeDirect:
		return hasHandler
	case ExecutionModeDispatch:
		return hasDispatcher
	default:
		return hasHandler || hasDispatcher
	}
}

func (s *Scheduler) pendingCountForScheduleLocked(st *scheduleState) int {
	n := len(st.deferredQueue)
	if st.coalescedPending != nil {
		n++
	}
	if st.replacementPending != nil {
		n++
	}
	return n
}

func (s *Scheduler) totalPendingCountLocked() int {
	total := len(s.globalReadyQueue)
	for _, st := range s.schedulesByID {
		total += s.pendingCountForScheduleLocked(st)
	}
	return total
}

func (s *Scheduler) appendOccurrenceHistoryLocked(st *scheduleState, occ Occurrence) {
	maxHist := s.opts.MaxHistoryPerSchedule
	if maxHist <= 0 {
		maxHist = 32
	}
	for i := len(st.recentOccurrences) - 1; i >= 0; i-- {
		if st.recentOccurrences[i].ID == occ.ID {
			st.recentOccurrences[i] = occ
			return
		}
	}
	if len(st.recentOccurrences) >= maxHist {
		copy(st.recentOccurrences, st.recentOccurrences[1:])
		st.recentOccurrences[len(st.recentOccurrences)-1] = occ
	} else {
		st.recentOccurrences = append(st.recentOccurrences, occ)
	}
}

func (s *Scheduler) appendAttemptHistoryLocked(st *scheduleState, att Attempt) {
	maxHist := s.opts.MaxHistoryPerSchedule
	if maxHist <= 0 {
		maxHist = 32
	}
	if len(st.recentAttempts) >= maxHist {
		copy(st.recentAttempts, st.recentAttempts[1:])
		st.recentAttempts[len(st.recentAttempts)-1] = att
	} else {
		st.recentAttempts = append(st.recentAttempts, att)
	}
}

func (s *Scheduler) snapshotScheduleLocked(st *scheduleState) ScheduleInfo {
	defCopy := st.def
	defCopy.Handler = nil
	defCopy.Fn = nil
	defCopy.Cron = ""
	defCopy.Args = redactArgsMap(st.def.Args)

	occs := make([]Occurrence, len(st.recentOccurrences))
	copy(occs, st.recentOccurrences)

	atts := make([]Attempt, len(st.recentAttempts))
	copy(atts, st.recentAttempts)

	var nextInLoc time.Time
	if !st.nextRunAt.IsZero() {
		nextInLoc = st.nextRunAt.In(st.loc)
	}

	return ScheduleInfo{
		Definition:              defCopy,
		Version:                 st.version,
		Status:                  st.status,
		HandlerRegistered:       s.hasExecutorForLocked(st),
		ActiveRuns:              len(st.activeAttempts),
		PendingOccurrences:      s.pendingCountForScheduleLocked(st),
		Sequence:                st.sequence,
		NextRunAt:               nextInLoc,
		LastNominalAt:           st.lastNominalAt,
		LastRunAt:               st.lastRunAt,
		LastCompletedAt:         st.lastCompletedAt,
		LastDuration:            st.lastDuration,
		LastSchedulingLag:       st.lastSchedulingLag,
		LastOutcome:             st.lastOutcome,
		LastError:               st.lastError,
		ScheduledCount:          st.scheduledCount,
		StartedCount:            st.startedCount,
		CompletedCount:          st.completedCount,
		DispatchedCount:         st.dispatchedCount,
		FailedCount:             st.failedCount,
		PanickedCount:           st.panickedCount,
		CanceledCount:           st.canceledCount,
		TimedOutCount:           st.timedOutCount,
		RetryAttemptsCount:      st.retryAttemptsCount,
		SkippedOverlapCount:     st.skippedOverlapCount,
		DeferredOverlapCount:    st.deferredOverlapCount,
		CoalescedOverlapCount:   st.coalescedOverlapCount,
		ReplacedOverlapCount:    st.replacedOverlapCount,
		SkippedMisfireCount:     st.skippedMisfireCount,
		CoalescedMisfireCount:   st.coalescedMisfireCount,
		CatchUpCount:            st.catchUpCount,
		RejectedCapacityCount:   st.rejectedCapacityCount,
		UncertainCount:          st.uncertainCount,
		UnregisteredHandlerHits: st.unregisteredHandlerHits,
		RecentOccurrences:       occs,
		RecentAttempts:          atts,
	}
}

func (s *Scheduler) toPersistedRecordLocked(st *scheduleState) *persistedScheduleRecord {
	defCopy := st.def
	defCopy.Handler = nil
	defCopy.Fn = nil
	defCopy.Cron = ""
	defCopy.Args = cloneArgsMap(st.def.Args)

	occs := make([]Occurrence, len(st.recentOccurrences))
	copy(occs, st.recentOccurrences)

	atts := make([]Attempt, len(st.recentAttempts))
	copy(atts, st.recentAttempts)

	return &persistedScheduleRecord{
		Definition:              defCopy,
		Version:                 st.version,
		Status:                  st.status,
		Sequence:                st.sequence,
		NextRunAt:               st.nextRunAt,
		LastNominalAt:           st.lastNominalAt,
		LastRunAt:               st.lastRunAt,
		LastCompletedAt:         st.lastCompletedAt,
		LastDuration:            st.lastDuration,
		LastSchedulingLag:       st.lastSchedulingLag,
		LastOutcome:             st.lastOutcome,
		LastError:               st.lastError,
		ScheduledCount:          st.scheduledCount,
		StartedCount:            st.startedCount,
		CompletedCount:          st.completedCount,
		DispatchedCount:         st.dispatchedCount,
		FailedCount:             st.failedCount,
		PanickedCount:           st.panickedCount,
		CanceledCount:           st.canceledCount,
		TimedOutCount:           st.timedOutCount,
		RetryAttemptsCount:      st.retryAttemptsCount,
		SkippedOverlapCount:     st.skippedOverlapCount,
		DeferredOverlapCount:    st.deferredOverlapCount,
		CoalescedOverlapCount:   st.coalescedOverlapCount,
		ReplacedOverlapCount:    st.replacedOverlapCount,
		SkippedMisfireCount:     st.skippedMisfireCount,
		CoalescedMisfireCount:   st.coalescedMisfireCount,
		CatchUpCount:            st.catchUpCount,
		RejectedCapacityCount:   st.rejectedCapacityCount,
		UncertainCount:          st.uncertainCount,
		UnregisteredHandlerHits: st.unregisteredHandlerHits,
		RecentOccurrences:       occs,
		RecentAttempts:          atts,
	}
}

func (s *Scheduler) exportPersistedStateLocked() (map[string]*persistedScheduleRecord, map[string]persistedInFlightAttempt) {
	scheds := make(map[string]*persistedScheduleRecord, len(s.schedulesByID))
	inFlight := make(map[string]persistedInFlightAttempt)
	for id, st := range s.schedulesByID {
		if st.def.EphemeralOnly {
			continue
		}
		scheds[id] = s.toPersistedRecordLocked(st)
		for attID, h := range st.activeAttempts {
			inFlight[attID] = persistedInFlightAttempt{
				Occurrence: h.occurrence,
				Attempt:    h.attempt,
			}
		}
	}
	return scheds, inFlight
}

func (s *Scheduler) persistScheduleUpsertLocked(st *scheduleState, nowUTC time.Time) error {
	if s.store == nil || st.def.EphemeralOnly {
		return nil
	}
	err := s.store.appendEntry(walEntry{
		Op:         walOpUpsertSchedule,
		Timestamp:  nowUTC,
		ScheduleID: st.def.ID,
		Schedule:   s.toPersistedRecordLocked(st),
	}, s.exportPersistedStateLocked)
	if err != nil {
		s.totalPersistenceErrs.Add(1)
		s.emitEvent(Event{
			Type:       EventPersistenceError,
			Timestamp:  nowUTC,
			ScheduleID: st.def.ID,
			Error:      err.Error(),
		})
	}
	return err
}

func (s *Scheduler) recordLagMetric(lag time.Duration) {
	ns := int64(lag)
	s.lastSchedulingLagNs.Store(ns)
	for {
		cur := s.maxSchedulingLagNs.Load()
		if ns <= cur || s.maxSchedulingLagNs.CompareAndSwap(cur, ns) {
			return
		}
	}
}

func (s *Scheduler) recordDurationMetric(dur time.Duration) {
	ns := int64(dur)
	s.lastExecDurationNs.Store(ns)
	for {
		cur := s.maxExecDurationNs.Load()
		if ns <= cur || s.maxExecDurationNs.CompareAndSwap(cur, ns) {
			return
		}
	}
}

func (s *Scheduler) emitEvent(ev Event) {
	v := s.observer.Load()
	if v == nil {
		return
	}
	obs, ok := v.(Observer)
	if !ok || obs == nil {
		return
	}
	defer func() { _ = recover() }()
	obs(ev)
}

func (s *Scheduler) signalWake() {
	select {
	case s.wakeCh <- struct{}{}:
	default:
	}
}

func cronSchedOrNil(st *scheduleState) *CronSchedule {
	if st == nil {
		return nil
	}
	return st.cronSched
}
