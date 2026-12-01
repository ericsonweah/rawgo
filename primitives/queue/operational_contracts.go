package queue

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// JobStepRecord records a durable, idempotent checkpoint for a named step inside a multi-step job.
type JobStepRecord struct {
	Name          string    `json:"name"`
	Status        string    `json:"status"` // "running", "completed", "failed", "skipped"
	Summary       string    `json:"summary,omitempty"`
	Attempt       int       `json:"attempt"`
	LeaseEpoch    uint64    `json:"lease_epoch"`
	ResourceEpoch uint64    `json:"resource_epoch,omitempty"`
	StartedAt     time.Time `json:"started_at"`
	CompletedAt   time.Time `json:"completed_at,omitempty"`
}

// Clone returns a copy of JobStepRecord.
func (s JobStepRecord) Clone() JobStepRecord {
	return s
}

// ExternalEffectStatus describes the state of an external side effect across the effect boundary.
type ExternalEffectStatus string

const (
	EffectInFlight            ExternalEffectStatus = "in_flight"
	EffectCompleted           ExternalEffectStatus = "completed"
	EffectAborted             ExternalEffectStatus = "aborted"
	EffectReconciledCompleted ExternalEffectStatus = "reconciled_completed"
	EffectReconciledAbsent    ExternalEffectStatus = "reconciled_absent"
)

// ExternalEffectRecord tracks an external side effect across the crash/restart gap.
// Calling BeginExternalEffect durably persists an EffectInFlight record BEFORE the external call is made.
// Calling CompleteExternalEffect durably marks it EffectCompleted AFTER the external call succeeds.
// If the process crashes or the worker loses its lease while an effect is EffectInFlight, the job
// transitions to StatusUncertain instead of blindly re-executing a non-idempotent external operation.
type ExternalEffectRecord struct {
	Key           string               `json:"key"`
	Description   string               `json:"description,omitempty"`
	Status        ExternalEffectStatus `json:"status"`
	ExternalRef   string               `json:"external_ref,omitempty"`
	Metadata      map[string]string    `json:"metadata,omitempty"`
	LeaseEpoch    uint64               `json:"lease_epoch"`
	ResourceEpoch uint64               `json:"resource_epoch,omitempty"`
	StartedAt     time.Time            `json:"started_at"`
	CompletedAt   time.Time            `json:"completed_at,omitempty"`
	ReconciledAt  time.Time            `json:"reconciled_at,omitempty"`
	ReconcileNote string               `json:"reconcile_note,omitempty"`
}

// Clone returns a deep copy of ExternalEffectRecord.
func (e ExternalEffectRecord) Clone() ExternalEffectRecord {
	cp := e
	if len(e.Metadata) > 0 {
		cp.Metadata = make(map[string]string, len(e.Metadata))
		for k, v := range e.Metadata {
			cp.Metadata[k] = v
		}
	}
	return cp
}

// JobEvent represents a bounded, monotonically sequenced progress/status/step log entry for a Job.
// Consumers can replay events after a cursor (`afterSeq`) on reconnect without losing transitions.
type JobEvent struct {
	Seq       uint64            `json:"seq"`
	JobID     string            `json:"job_id"`
	Kind      string            `json:"kind"`
	Message   string            `json:"message,omitempty"`
	Step      string            `json:"step,omitempty"`
	Progress  int               `json:"progress,omitempty"`
	Timestamp time.Time         `json:"timestamp"`
	Meta      map[string]string `json:"meta,omitempty"`
}

// Clone returns a deep copy of JobEvent.
func (ev JobEvent) Clone() JobEvent {
	cp := ev
	if len(ev.Meta) > 0 {
		cp.Meta = make(map[string]string, len(ev.Meta))
		for k, v := range ev.Meta {
			cp.Meta[k] = v
		}
	}
	return cp
}

// ReconcileOutcome describes the determination made by a ReconcileFunc for an interrupted external effect.
type ReconcileOutcome string

const (
	// ReconcileConfirmedCompleted means the external effect actually succeeded before the crash.
	// The effect is marked EffectReconciledCompleted and the job resumes (or completes if CompleteJob is true).
	ReconcileConfirmedCompleted ReconcileOutcome = "confirmed_completed"
	// ReconcileConfirmedAbsent means the external effect did not take place (or was rolled back cleanly).
	// The effect is marked EffectReconciledAbsent and the job is re-queued as StatusPending to retry safely.
	ReconcileConfirmedAbsent ReconcileOutcome = "confirmed_absent"
	// ReconcileStillUncertain means the external state cannot yet be determined; the job stays StatusUncertain.
	ReconcileStillUncertain ReconcileOutcome = "still_uncertain"
	// ReconcileFailedPermanent means the job cannot recover and should transition to StatusFailed.
	ReconcileFailedPermanent ReconcileOutcome = "failed_permanent"
)

// ReconcileResult is returned by a ReconcileFunc when inspecting an interrupted EffectInFlight record.
type ReconcileResult struct {
	Outcome     ReconcileOutcome
	ExternalRef string
	Note        string
	// CompleteJob marks the entire job as StatusCompleted immediately when all in-flight effects are confirmed completed
	// and no further steps remain. When false, the job is re-queued as StatusPending so remaining steps can run
	// (while skipping already-completed steps and effects).
	CompleteJob bool
	// UpdatePayload optionally updates or clears (when value is "") keys on Job.Payload before resuming.
	UpdatePayload map[string]string
}

// ReconcileFunc inspects external state for a job that crashed or lost its lease with an EffectInFlight record.
type ReconcileFunc func(ctx context.Context, job Job, effect ExternalEffectRecord) (ReconcileResult, error)

// JobSubscription delivers live JobEvents for a specific job over a bounded non-blocking channel.
// Slow consumers never block workers or state transitions; excess events increment DroppedCount
// and consumers can recover any missed sequence range via JobEventsSince.
type JobSubscription struct {
	id      string
	jobID   string
	queue   *Queue
	ch      chan JobEvent
	dropped atomic.Int64
	once    sync.Once
}

// Events returns the receive-only channel of live JobEvents.
func (s *JobSubscription) Events() <-chan JobEvent {
	return s.ch
}

// DroppedCount returns the number of live events dropped due to a full subscriber buffer.
func (s *JobSubscription) DroppedCount() int64 {
	return s.dropped.Load()
}

// TakeDroppedCount atomically reads and resets the count of live events dropped since the last check.
func (s *JobSubscription) TakeDroppedCount() int64 {
	return s.dropped.Swap(0)
}

// Close unsubscribes from live job events and closes the Events channel.
func (s *JobSubscription) Close() {
	if s == nil || s.queue == nil {
		return
	}
	s.once.Do(func() {
		s.queue.subMu.Lock()
		if byJob, ok := s.queue.subscribers[s.jobID]; ok {
			delete(byJob, s.id)
			if len(byJob) == 0 {
				delete(s.queue.subscribers, s.jobID)
			}
		}
		close(s.ch)
		s.queue.subMu.Unlock()
	})
}

// ============================================================================
// JobOption Builders for Operational Ownership, Resource Scope & Conflict Policy
// ============================================================================

// WithTenantID scopes the job to a tenant identifier for multi-tenant isolation and concurrency budgets.
func WithTenantID(tenantID string) JobOption {
	return func(j *Job) {
		j.TenantID = strings.TrimSpace(tenantID)
	}
}

// WithResourceKey scopes the job to a target resource identifier (e.g. "site:123", "dataset:payroll-2026")
// so conflicting operations on the same resource follow ConflictPolicy.
func WithResourceKey(resourceKey string) JobOption {
	return func(j *Job) {
		j.ResourceKey = strings.TrimSpace(resourceKey)
	}
}

// WithConflictPolicy sets the policy applied when another active job targets the same ResourceKey.
func WithConflictPolicy(policy ConflictPolicy) JobOption {
	return func(j *Job) {
		j.ConflictPolicy = policy
	}
}

// WithCreatedBy records the authenticated principal/actor that submitted the job.
func WithCreatedBy(actor string) JobOption {
	return func(j *Job) {
		j.CreatedBy = strings.TrimSpace(actor)
	}
}

// WithCorrelationID attaches a request/trace correlation identifier to the job.
func WithCorrelationID(correlationID string) JobOption {
	return func(j *Job) {
		j.CorrelationID = strings.TrimSpace(correlationID)
	}
}

// ============================================================================
// Fenced Lease Verification & Context Helpers
// ============================================================================

func newLeaseToken() string {
	var b [12]byte
	_, _ = rand.Read(b[:])
	return "lease_" + hex.EncodeToString(b[:])
}

func isJobActiveForDedup(st JobStatus) bool {
	return st == StatusPending || st == StatusRunning || st == StatusCancelling || st == StatusUncertain
}

func isJobActiveForResource(st JobStatus) bool {
	return st == StatusPending || st == StatusRunning || st == StatusCancelling || st == StatusUncertain
}

func resourceScopeKey(tenantID, resourceKey string) string {
	return tenantID + "\x00" + resourceKey
}

func hasInFlightExternalEffect(effects []ExternalEffectRecord) bool {
	for _, ef := range effects {
		if ef.Status == EffectInFlight {
			return true
		}
	}
	return false
}

func (q *Queue) hasEarlierPendingOnResourceLocked(candidate *Job) bool {
	for _, other := range q.pendingSet {
		if other == nil || other.ID == candidate.ID || other.Status != StatusPending {
			continue
		}
		if other.TenantID == candidate.TenantID && other.ResourceKey == candidate.ResourceKey {
			if isHigherPriorityCandidate(other, candidate) {
				return true
			}
		}
	}
	return false
}

// ResourceFence captures both the per-job attempt lease and the monotonic per-resource fencing generation
// so external resource adapters and state mutations can reject stale workers across both retries and superseding jobs.
type ResourceFence struct {
	JobID         string `json:"job_id"`
	TenantID      string `json:"tenant_id,omitempty"`
	ResourceKey   string `json:"resource_key,omitempty"`
	LeaseEpoch    uint64 `json:"lease_epoch"`
	ResourceEpoch uint64 `json:"resource_epoch,omitempty"`
	LeaseToken    string `json:"lease_token"`
}

func (q *Queue) verifyJobLeaseLocked(j *Job, epoch uint64, token string) error {
	if j == nil {
		return ErrJobNotFound
	}
	if j.ResourceKey != "" {
		rKey := resourceScopeKey(j.TenantID, j.ResourceKey)
		if curEpoch := q.resourceEpochs[rKey]; curEpoch > 0 && j.ResourceEpoch != curEpoch {
			return ErrLeaseLost
		}
	}
	if j.Status == StatusCancelled || j.Status == StatusCancelling {
		if j.LeaseEpoch != epoch || (token != "" && j.LeaseToken != token) {
			return ErrLeaseLost
		}
		return ErrJobCancelled
	}
	if j.Status != StatusRunning || j.LeaseEpoch != epoch || (token != "" && j.LeaseToken != token) {
		return ErrLeaseLost
	}
	return nil
}

// VerifyJobLease checks whether the given (jobID, leaseEpoch, leaseToken) is still the active fenced owner.
// It returns ErrLeaseLost if another worker claimed the job or the lease was revoked, or ErrJobCancelled
// if cancellation was requested for the job.
func (q *Queue) VerifyJobLease(jobID string, leaseEpoch uint64, leaseToken string) error {
	if q.broker != nil {
		return q.broker.VerifyLease(context.Background(), jobID, leaseEpoch, leaseToken)
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	j, ok := q.jobs[jobID]
	if !ok {
		return ErrJobNotFound
	}
	return q.verifyJobLeaseLocked(j, leaseEpoch, leaseToken)
}

// VerifyResourceLease atomically verifies that (jobID, leaseEpoch, leaseToken) holds the active job lease AND
// that resourceEpoch matches the current monotonic fencing generation for (tenantID, resourceKey).
// Resource-side mutation guards can call VerifyResourceLease immediately before applying an external mutation
// to reject both stale retries of the same job and stale workers from a superseded job on the same resource.
func (q *Queue) VerifyResourceLease(tenantID, resourceKey string, resourceEpoch uint64, jobID string, leaseEpoch uint64, leaseToken string) error {
	if q.broker != nil {
		return q.broker.VerifyLease(context.Background(), jobID, leaseEpoch, leaseToken)
	}
	tenantID = strings.TrimSpace(tenantID)
	resourceKey = strings.TrimSpace(resourceKey)
	q.mu.Lock()
	defer q.mu.Unlock()
	j, ok := q.jobs[jobID]
	if !ok {
		return ErrJobNotFound
	}
	if resourceKey != "" {
		if j.TenantID != tenantID || j.ResourceKey != resourceKey {
			return ErrLeaseLost
		}
		rKey := resourceScopeKey(tenantID, resourceKey)
		if q.resourceEpochs[rKey] != resourceEpoch || j.ResourceEpoch != resourceEpoch {
			return ErrLeaseLost
		}
	}
	return q.verifyJobLeaseLocked(j, leaseEpoch, leaseToken)
}

// CurrentLease extracts the active job's ID, fenced lease epoch, and lease token from the handler's context.
func CurrentLease(ctx context.Context) (jobID string, leaseEpoch uint64, leaseToken string, ok bool) {
	h, ok := ctx.Value(jobContextKey{}).(activeJobHandle)
	if !ok || h.queue == nil {
		return "", 0, "", false
	}
	return h.jobID, h.leaseEpoch, h.leaseToken, true
}

// CurrentResourceFence extracts the full ResourceFence (including Per-Resource ResourceEpoch and Per-Job LeaseEpoch)
// from the active handler context.
func CurrentResourceFence(ctx context.Context) (ResourceFence, bool) {
	h, ok := ctx.Value(jobContextKey{}).(activeJobHandle)
	if !ok || h.queue == nil {
		return ResourceFence{}, false
	}
	return ResourceFence{
		JobID:         h.jobID,
		TenantID:      h.tenantID,
		ResourceKey:   h.resourceKey,
		LeaseEpoch:    h.leaseEpoch,
		ResourceEpoch: h.resourceEpoch,
		LeaseToken:    h.leaseToken,
	}, true
}

// VerifyLease checks from inside a running HandlerFunc that the worker still holds the valid fenced lease
// (both per-job LeaseEpoch and per-resource ResourceEpoch) and that the job has not been cancelled.
// Call VerifyLease before executing any external side effect.
func VerifyLease(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		if cause := context.Cause(ctx); errors.Is(cause, ErrJobCancelled) || errors.Is(cause, ErrLeaseLost) {
			return cause
		}
		return err
	}
	h, ok := ctx.Value(jobContextKey{}).(activeJobHandle)
	if !ok || h.queue == nil {
		return errors.New("queue: VerifyLease called outside an active job handler context")
	}
	if h.resourceKey != "" {
		return h.queue.VerifyResourceLease(h.tenantID, h.resourceKey, h.resourceEpoch, h.jobID, h.leaseEpoch, h.leaseToken)
	}
	return h.queue.VerifyJobLease(h.jobID, h.leaseEpoch, h.leaseToken)
}

// ============================================================================
// Step Checkpointing & External Effect Gap Recording
// ============================================================================

// RecordStep durably checkpoints the status ("running", "completed", "failed", "skipped") and summary
// of a named step inside a running job, verifying the worker's fenced lease before mutating state.
func RecordStep(ctx context.Context, stepName, status, summary string) error {
	h, ok := ctx.Value(jobContextKey{}).(activeJobHandle)
	if !ok || h.queue == nil {
		return errors.New("queue: RecordStep called outside an active job handler context")
	}
	return h.queue.RecordJobStepWithLease(ctx, h.jobID, h.leaseEpoch, h.leaseToken, stepName, status, summary)
}

// IsStepCompleted reports whether the named step has already been durably checkpointed as "completed"
// in a prior attempt of the current job.
func IsStepCompleted(ctx context.Context, stepName string) bool {
	h, ok := ctx.Value(jobContextKey{}).(activeJobHandle)
	if !ok || h.queue == nil {
		return false
	}
	stepName = strings.TrimSpace(stepName)
	h.queue.mu.Lock()
	defer h.queue.mu.Unlock()
	j, exists := h.queue.jobs[h.jobID]
	if !exists {
		return false
	}
	for _, s := range j.Steps {
		if s.Name == stepName && s.Status == "completed" {
			return true
		}
	}
	return false
}

// RecordJobStepWithLease durably records a step checkpoint on jobID after verifying the fenced lease.
func (q *Queue) RecordJobStepWithLease(ctx context.Context, jobID string, leaseEpoch uint64, leaseToken, stepName, status, summary string) error {
	stepName = strings.TrimSpace(stepName)
	status = strings.TrimSpace(status)
	if stepName == "" {
		return errors.New("queue: stepName is required")
	}
	if status == "" {
		status = "completed"
	}
	now := time.Now().UTC()

	tLock := time.Now()
	q.mu.Lock()
	j, ok := q.jobs[jobID]
	if !ok {
		q.statsMutexHoldNanos.Add(time.Since(tLock).Nanoseconds())
		q.mu.Unlock()
		return ErrJobNotFound
	}
	if err := q.verifyJobLeaseLocked(j, leaseEpoch, leaseToken); err != nil {
		q.statsMutexHoldNanos.Add(time.Since(tLock).Nanoseconds())
		q.mu.Unlock()
		return err
	}

	prevJob := j.Clone()
	updated := false
	for i := range j.Steps {
		if j.Steps[i].Name == stepName {
			j.Steps[i].Status = status
			j.Steps[i].Summary = summary
			j.Steps[i].Attempt = j.Attempts
			j.Steps[i].LeaseEpoch = leaseEpoch
			j.Steps[i].ResourceEpoch = j.ResourceEpoch
			if status == "completed" || status == "failed" || status == "skipped" {
				j.Steps[i].CompletedAt = now
			}
			updated = true
			break
		}
	}
	if !updated {
		rec := JobStepRecord{
			Name:          stepName,
			Status:        status,
			Summary:       summary,
			Attempt:       j.Attempts,
			LeaseEpoch:    leaseEpoch,
			ResourceEpoch: j.ResourceEpoch,
			StartedAt:     now,
		}
		if status == "completed" || status == "failed" || status == "skipped" {
			rec.CompletedAt = now
		}
		j.Steps = append(j.Steps, rec)
	}
	j.HeartbeatAt = now
	j.UpdatedAt = now
	q.appendJobEventLocked(j, "job.step."+status, summary, stepName, j.Progress, map[string]string{
		"step":   stepName,
		"status": status,
	})
	ticket, err := q.preparePersistJobsLocked(j)
	if err != nil {
		*j = prevJob
		q.syncJobIndexesLocked(j)
		q.statsMutexHoldNanos.Add(time.Since(tLock).Nanoseconds())
		q.mu.Unlock()
		return err
	}
	q.statsMutexHoldNanos.Add(time.Since(tLock).Nanoseconds())
	q.mu.Unlock()
	if err := q.commitPersistTicket(ticket); err != nil {
		q.mu.Lock()
		if cur, ok := q.jobs[jobID]; ok && cur.LeaseEpoch == leaseEpoch {
			*cur = prevJob
			q.syncJobIndexesLocked(cur)
		}
		q.mu.Unlock()
		return err
	}

	q.emitEvent(ctx, "queue.job.step", map[string]any{
		"job_id":  jobID,
		"step":    stepName,
		"status":  status,
		"summary": summary,
	})
	return nil
}

// BeginExternalEffect durably records an EffectInFlight intent BEFORE a worker performs an external side effect
// (such as calling a cloud provider API, executing a remote SSH mutation, or charging a resource).
// It verifies the worker's fenced lease and flushes state to disk (`fsync`) before returning.
func BeginExternalEffect(ctx context.Context, effectKey, description string, meta map[string]string) error {
	h, ok := ctx.Value(jobContextKey{}).(activeJobHandle)
	if !ok || h.queue == nil {
		return errors.New("queue: BeginExternalEffect called outside an active job handler context")
	}
	return h.queue.BeginExternalEffectWithLease(ctx, h.jobID, h.leaseEpoch, h.leaseToken, effectKey, description, meta)
}

// CompleteExternalEffect durably marks a previously started external effect as EffectCompleted AFTER
// the external operation succeeds, recording the provider's externalRef (e.g. server ID, release tag, tx ID).
func CompleteExternalEffect(ctx context.Context, effectKey, externalRef string, meta map[string]string) error {
	h, ok := ctx.Value(jobContextKey{}).(activeJobHandle)
	if !ok || h.queue == nil {
		return errors.New("queue: CompleteExternalEffect called outside an active job handler context")
	}
	return h.queue.CompleteExternalEffectWithLease(ctx, h.jobID, h.leaseEpoch, h.leaseToken, effectKey, externalRef, meta)
}

// GetExternalEffect retrieves an ExternalEffectRecord by key from inside a running job handler.
// If an effect was already completed or reconciled as completed in an earlier attempt, the handler
// can read its ExternalRef and skip repeating the external mutation.
func GetExternalEffect(ctx context.Context, effectKey string) (ExternalEffectRecord, bool) {
	h, ok := ctx.Value(jobContextKey{}).(activeJobHandle)
	if !ok || h.queue == nil {
		return ExternalEffectRecord{}, false
	}
	effectKey = strings.TrimSpace(effectKey)
	h.queue.mu.Lock()
	defer h.queue.mu.Unlock()
	j, exists := h.queue.jobs[h.jobID]
	if !exists {
		return ExternalEffectRecord{}, false
	}
	for _, ef := range j.Effects {
		if ef.Key == effectKey {
			return ef.Clone(), true
		}
	}
	return ExternalEffectRecord{}, false
}

// BeginExternalEffectWithLease verifies the worker's fenced lease and durably persists an EffectInFlight record.
// If persisting the intent fails, in-memory state is rolled back so no phantom EffectInFlight remains and the
// caller receives the error before starting the external operation.
func (q *Queue) BeginExternalEffectWithLease(ctx context.Context, jobID string, leaseEpoch uint64, leaseToken, effectKey, description string, meta map[string]string) error {
	effectKey = strings.TrimSpace(effectKey)
	if effectKey == "" {
		return errors.New("queue: effectKey is required")
	}
	now := time.Now().UTC()

	tLock := time.Now()
	q.mu.Lock()
	j, ok := q.jobs[jobID]
	if !ok {
		q.statsMutexHoldNanos.Add(time.Since(tLock).Nanoseconds())
		q.mu.Unlock()
		return ErrJobNotFound
	}
	if err := q.verifyJobLeaseLocked(j, leaseEpoch, leaseToken); err != nil {
		q.statsMutexHoldNanos.Add(time.Since(tLock).Nanoseconds())
		q.mu.Unlock()
		return err
	}

	var copiedMeta map[string]string
	if len(meta) > 0 {
		copiedMeta = make(map[string]string, len(meta))
		for k, v := range meta {
			copiedMeta[k] = v
		}
	}

	prevJob := j.Clone()
	updated := false
	for i := range j.Effects {
		if j.Effects[i].Key == effectKey {
			if j.Effects[i].Status == EffectCompleted || j.Effects[i].Status == EffectReconciledCompleted {
				q.statsMutexHoldNanos.Add(time.Since(tLock).Nanoseconds())
				q.mu.Unlock()
				return nil
			}
			j.Effects[i].Status = EffectInFlight
			j.Effects[i].Description = description
			j.Effects[i].Metadata = copiedMeta
			j.Effects[i].LeaseEpoch = leaseEpoch
			j.Effects[i].ResourceEpoch = j.ResourceEpoch
			j.Effects[i].StartedAt = now
			updated = true
			break
		}
	}
	if !updated {
		j.Effects = append(j.Effects, ExternalEffectRecord{
			Key:           effectKey,
			Description:   description,
			Status:        EffectInFlight,
			Metadata:      copiedMeta,
			LeaseEpoch:    leaseEpoch,
			ResourceEpoch: j.ResourceEpoch,
			StartedAt:     now,
		})
	}
	j.HeartbeatAt = now
	j.UpdatedAt = now
	q.appendJobEventLocked(j, "job.effect.in_flight", description, effectKey, j.Progress, map[string]string{
		"effect_key": effectKey,
	})
	ticket, err := q.preparePersistJobsLocked(j)
	if err != nil {
		*j = prevJob
		q.syncJobIndexesLocked(j)
		q.statsMutexHoldNanos.Add(time.Since(tLock).Nanoseconds())
		q.mu.Unlock()
		return err
	}
	q.statsMutexHoldNanos.Add(time.Since(tLock).Nanoseconds())
	q.mu.Unlock()
	if err := q.commitPersistTicket(ticket); err != nil {
		q.mu.Lock()
		if cur, ok := q.jobs[jobID]; ok && cur.LeaseEpoch == leaseEpoch {
			*cur = prevJob
			q.syncJobIndexesLocked(cur)
		}
		q.mu.Unlock()
		return err
	}
	return nil
}

// CompleteExternalEffectWithLease marks an in-flight external effect as completed and persists to disk.
// If persisting completion fails after the external operation has already executed, the effect remains
// EffectInFlight in memory (matching disk) and CompleteExternalEffectWithLease returns an error wrapping
// ErrUncertainOutcome so the job transitions to StatusUncertain for reconciliation.
func (q *Queue) CompleteExternalEffectWithLease(ctx context.Context, jobID string, leaseEpoch uint64, leaseToken, effectKey, externalRef string, meta map[string]string) error {
	effectKey = strings.TrimSpace(effectKey)
	if effectKey == "" {
		return errors.New("queue: effectKey is required")
	}
	now := time.Now().UTC()

	tLock := time.Now()
	q.mu.Lock()
	j, ok := q.jobs[jobID]
	if !ok {
		q.statsMutexHoldNanos.Add(time.Since(tLock).Nanoseconds())
		q.mu.Unlock()
		return ErrJobNotFound
	}
	// Note: even if cancellation was requested while the external call was in flight, we still record
	// that the external effect completed if the LeaseEpoch and ResourceEpoch match so we never lose proof of completion!
	if j.LeaseEpoch != leaseEpoch || (leaseToken != "" && j.LeaseToken != "" && j.LeaseToken != leaseToken) {
		q.statsMutexHoldNanos.Add(time.Since(tLock).Nanoseconds())
		q.mu.Unlock()
		return ErrLeaseLost
	}
	if j.ResourceKey != "" {
		rKey := resourceScopeKey(j.TenantID, j.ResourceKey)
		if curEpoch := q.resourceEpochs[rKey]; curEpoch > 0 && j.ResourceEpoch != curEpoch {
			q.statsMutexHoldNanos.Add(time.Since(tLock).Nanoseconds())
			q.mu.Unlock()
			return ErrLeaseLost
		}
	}

	prevJob := j.Clone()
	found := false
	for i := range j.Effects {
		if j.Effects[i].Key == effectKey {
			j.Effects[i].Status = EffectCompleted
			j.Effects[i].ExternalRef = externalRef
			j.Effects[i].CompletedAt = now
			j.Effects[i].ResourceEpoch = j.ResourceEpoch
			if len(meta) > 0 {
				if j.Effects[i].Metadata == nil {
					j.Effects[i].Metadata = make(map[string]string, len(meta))
				}
				for k, v := range meta {
					j.Effects[i].Metadata[k] = v
				}
			}
			found = true
			break
		}
	}
	if !found {
		var copiedMeta map[string]string
		if len(meta) > 0 {
			copiedMeta = make(map[string]string, len(meta))
			for k, v := range meta {
				copiedMeta[k] = v
			}
		}
		j.Effects = append(j.Effects, ExternalEffectRecord{
			Key:           effectKey,
			Status:        EffectCompleted,
			ExternalRef:   externalRef,
			Metadata:      copiedMeta,
			LeaseEpoch:    leaseEpoch,
			ResourceEpoch: j.ResourceEpoch,
			StartedAt:     now,
			CompletedAt:   now,
		})
	}
	j.HeartbeatAt = now
	j.UpdatedAt = now
	q.appendJobEventLocked(j, "job.effect.completed", "External effect completed: "+effectKey, effectKey, j.Progress, map[string]string{
		"effect_key":   effectKey,
		"external_ref": externalRef,
	})
	ticket, err := q.preparePersistJobsLocked(j)
	if err != nil {
		*j = prevJob
		q.syncJobIndexesLocked(j)
		q.statsMutexHoldNanos.Add(time.Since(tLock).Nanoseconds())
		q.mu.Unlock()
		return fmt.Errorf("%w: failed to persist external effect completion for %q: %v", ErrUncertainOutcome, effectKey, err)
	}
	q.statsMutexHoldNanos.Add(time.Since(tLock).Nanoseconds())
	q.mu.Unlock()
	if err := q.commitPersistTicket(ticket); err != nil {
		q.mu.Lock()
		if cur, ok := q.jobs[jobID]; ok && cur.LeaseEpoch == leaseEpoch {
			*cur = prevJob
			q.syncJobIndexesLocked(cur)
		}
		q.mu.Unlock()
		return fmt.Errorf("%w: failed to persist external effect completion for %q: %v", ErrUncertainOutcome, effectKey, err)
	}
	return nil
}

// AbortExternalEffect durably marks a previously started external effect as EffectAborted AFTER
// the worker cleanly cancelled, stopped, or rolled back the external operation with certainty
// that no uncommitted external mutation remains in flight.
func AbortExternalEffect(ctx context.Context, effectKey, reason string) error {
	h, ok := ctx.Value(jobContextKey{}).(activeJobHandle)
	if !ok || h.queue == nil {
		return errors.New("queue: AbortExternalEffect called outside an active job handler context")
	}
	return h.queue.AbortExternalEffectWithLease(ctx, h.jobID, h.leaseEpoch, h.leaseToken, effectKey, reason)
}

// AbortExternalEffectWithLease marks an in-flight external effect as cleanly aborted and persists to disk.
func (q *Queue) AbortExternalEffectWithLease(ctx context.Context, jobID string, leaseEpoch uint64, leaseToken, effectKey, reason string) error {
	effectKey = strings.TrimSpace(effectKey)
	if effectKey == "" {
		return errors.New("queue: effectKey is required")
	}
	now := time.Now().UTC()

	tLock := time.Now()
	q.mu.Lock()
	j, ok := q.jobs[jobID]
	if !ok {
		q.statsMutexHoldNanos.Add(time.Since(tLock).Nanoseconds())
		q.mu.Unlock()
		return ErrJobNotFound
	}
	if j.LeaseEpoch != leaseEpoch || (leaseToken != "" && j.LeaseToken != "" && j.LeaseToken != leaseToken) {
		q.statsMutexHoldNanos.Add(time.Since(tLock).Nanoseconds())
		q.mu.Unlock()
		return ErrLeaseLost
	}
	if j.ResourceKey != "" {
		rKey := resourceScopeKey(j.TenantID, j.ResourceKey)
		if curEpoch := q.resourceEpochs[rKey]; curEpoch > 0 && j.ResourceEpoch != curEpoch {
			q.statsMutexHoldNanos.Add(time.Since(tLock).Nanoseconds())
			q.mu.Unlock()
			return ErrLeaseLost
		}
	}

	prevJob := j.Clone()
	for i := range j.Effects {
		if j.Effects[i].Key == effectKey && j.Effects[i].Status == EffectInFlight {
			j.Effects[i].Status = EffectAborted
			j.Effects[i].CompletedAt = now
			j.Effects[i].ReconcileNote = strings.TrimSpace(reason)
			break
		}
	}
	j.HeartbeatAt = now
	j.UpdatedAt = now
	q.appendJobEventLocked(j, "job.effect.aborted", "External effect cleanly aborted: "+effectKey, effectKey, j.Progress, map[string]string{
		"effect_key": effectKey,
		"reason":     reason,
	})
	ticket, err := q.preparePersistJobsLocked(j)
	if err != nil {
		*j = prevJob
		q.syncJobIndexesLocked(j)
		q.statsMutexHoldNanos.Add(time.Since(tLock).Nanoseconds())
		q.mu.Unlock()
		return fmt.Errorf("%w: failed to persist external effect abort for %q: %v", ErrUncertainOutcome, effectKey, err)
	}
	q.statsMutexHoldNanos.Add(time.Since(tLock).Nanoseconds())
	q.mu.Unlock()
	if err := q.commitPersistTicket(ticket); err != nil {
		q.mu.Lock()
		if cur, ok := q.jobs[jobID]; ok && cur.LeaseEpoch == leaseEpoch {
			*cur = prevJob
			q.syncJobIndexesLocked(cur)
		}
		q.mu.Unlock()
		return fmt.Errorf("%w: failed to persist external effect abort for %q: %v", ErrUncertainOutcome, effectKey, err)
	}
	return nil
}

// ============================================================================
// Crash / Uncertain-Outcome Reconciliation & Stale-Lease Reaping
// ============================================================================

// RegisterReconciler registers a ReconcileFunc for jobType to resolve StatusUncertain jobs
// whose workers crashed or lost their lease while an external side effect was in flight.
func (q *Queue) RegisterReconciler(jobType string, fn ReconcileFunc) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.reconcilers[strings.TrimSpace(jobType)] = fn
}

// ReconcileUncertainJobs inspects all jobs currently in StatusUncertain and invokes their registered
// ReconcileFunc for each EffectInFlight record. It returns the number of jobs resolved out of StatusUncertain.
func (q *Queue) ReconcileUncertainJobs(ctx context.Context) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	q.mu.Lock()
	var uncertainJobs []Job
	reconcilers := make(map[string]ReconcileFunc, len(q.reconcilers))
	for k, fn := range q.reconcilers {
		reconcilers[k] = fn
	}
	for _, j := range q.activeSet {
		if j != nil && j.Status == StatusUncertain {
			uncertainJobs = append(uncertainJobs, j.Clone())
		}
	}
	q.mu.Unlock()

	resolved := 0
	for _, snap := range uncertainJobs {
		fn := reconcilers[snap.Type]
		if fn == nil {
			continue
		}
		allResolved := true
		failedPerm := false
		completeJob := false
		var failNote string

		type effectResolution struct {
			key   string
			res   ReconcileResult
			recAt time.Time
		}
		var resolutions []effectResolution

		for _, ef := range snap.Effects {
			if ef.Status != EffectInFlight {
				continue
			}
			res, err := fn(ctx, snap, ef)
			if err != nil || res.Outcome == ReconcileStillUncertain || res.Outcome == "" {
				allResolved = false
				break
			}
			resolutions = append(resolutions, effectResolution{
				key:   ef.Key,
				res:   res,
				recAt: time.Now().UTC(),
			})
			if res.Outcome == ReconcileFailedPermanent {
				failedPerm = true
				failNote = res.Note
				break
			}
			if res.CompleteJob {
				completeJob = true
			}
		}

		if !allResolved && !failedPerm {
			continue
		}

		now := time.Now().UTC()
		q.mu.Lock()
		j, ok := q.jobs[snap.ID]
		if !ok || j.Status != StatusUncertain {
			q.mu.Unlock()
			continue
		}
		for _, er := range resolutions {
			if len(er.res.UpdatePayload) > 0 {
				if j.Payload == nil {
					j.Payload = make(map[string]string, len(er.res.UpdatePayload))
				}
				for pk, pv := range er.res.UpdatePayload {
					if pv == "" {
						delete(j.Payload, pk)
					} else {
						j.Payload[pk] = pv
					}
				}
			}
			for i := range j.Effects {
				if j.Effects[i].Key == er.key {
					j.Effects[i].ReconciledAt = er.recAt
					j.Effects[i].ReconcileNote = er.res.Note
					if er.res.ExternalRef != "" {
						j.Effects[i].ExternalRef = er.res.ExternalRef
					}
					switch er.res.Outcome {
					case ReconcileConfirmedCompleted:
						j.Effects[i].Status = EffectReconciledCompleted
						if j.Effects[i].CompletedAt.IsZero() {
							j.Effects[i].CompletedAt = er.recAt
						}
					case ReconcileConfirmedAbsent:
						j.Effects[i].Status = EffectReconciledAbsent
					}
				}
			}
		}

		j.UpdatedAt = now
		if failedPerm {
			j.Status = StatusFailed
			if failNote != "" {
				j.LastError = "reconciliation failed permanently: " + failNote
			}
			q.syncJobIndexesLocked(j)
			q.totalFailed.Add(1)
			q.appendJobEventLocked(j, "job.reconciled.failed", j.LastError, "", j.Progress, nil)
		} else if completeJob && !hasInFlightExternalEffect(j.Effects) {
			j.Status = StatusCompleted
			j.Progress = 100
			j.LastError = ""
			j.CompletedAt = now
			q.syncJobIndexesLocked(j)
			q.totalProcessed.Add(1)
			q.appendJobEventLocked(j, "job.reconciled.completed", "Uncertain external effect confirmed completed via reconciliation", "", 100, nil)
		} else {
			j.Status = StatusPending
			j.LastError = ""
			j.RunAt = now
			q.syncJobIndexesLocked(j)
			q.appendJobEventLocked(j, "job.reconciled.resumed", "Uncertain external effect reconciled; job re-queued for safe continuation", "", j.Progress, nil)
		}
		persistJobs := []*Job{j}
		if isTerminalStatus(j.Status) {
			if depMut := q.resolveDependentsOnTerminalLocked(j, now); len(depMut) > 0 {
				persistJobs = append(persistJobs, depMut...)
			}
		}
		ticket, _ := q.preparePersistJobsLocked(persistJobs...)
		q.mu.Unlock()
		_ = q.commitPersistTicket(ticket)
		select {
		case q.wakeCh <- struct{}{}:
		default:
		}
		resolved++
	}
	return resolved, nil
}

// ReapStaleRunningJobs inspects jobs in StatusRunning or StatusCancelling whose HeartbeatAt is older
// than staleAfter. It revokes their active lease (incrementing LeaseEpoch and clearing LeaseToken),
// cancels any local in-process context, and transitions the job to StatusUncertain (if an external effect
// was in flight), StatusCancelled (if it was StatusCancelling), or StatusPending/StatusFailed according to retry limits.
func (q *Queue) ReapStaleRunningJobs(ctx context.Context, staleAfter time.Duration) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if staleAfter <= 0 {
		staleAfter = 30 * time.Second
	}
	now := time.Now().UTC()
	cutoff := now.Add(-staleAfter)

	q.mu.Lock()
	reaped := 0
	var cancels []context.CancelCauseFunc
	var mutated []*Job
	for _, j := range q.activeSet {
		if j == nil || (j.Status != StatusRunning && j.Status != StatusCancelling) {
			continue
		}
		hb := j.HeartbeatAt
		if hb.IsZero() {
			hb = j.UpdatedAt
		}
		if hb.After(cutoff) {
			continue
		}
		// Revoke lease token so if the stalled worker wakes up later, its writes are rejected with ErrLeaseLost.
		// The next worker claim increments LeaseEpoch.
		j.LeaseToken = ""
		j.LeaseExpiresAt = time.Time{}
		j.UpdatedAt = now
		q.totalLeaseExpiries.Add(1)
		if cancelFn, ok := q.activeCancels[j.ID]; ok && cancelFn != nil {
			cancels = append(cancels, cancelFn)
			delete(q.activeCancels, j.ID)
			q.uncooperativeHandlers.Add(1)
		}

		if hasInFlightExternalEffect(j.Effects) {
			j.Status = StatusUncertain
			j.CancelAcknowledged = false
			j.LastError = "worker lease expired with external side effect in flight"
			q.recordAttemptHistoryLocked(j, j.Attempts, j.LeaseEpoch, hb, now, "lease_expired_uncertain", j.LastError)
			q.syncJobIndexesLocked(j)
			q.appendJobEventLocked(j, "job.uncertain", j.LastError, "", j.Progress, nil)
		} else if j.Status == StatusCancelling {
			j.Status = StatusCancelled
			j.CancelledAt = now
			j.CancelAcknowledged = false
			q.totalCancelled.Add(1)
			q.recordAttemptHistoryLocked(j, j.Attempts, j.LeaseEpoch, hb, now, "lease_expired_cancelled", "Stale cancelling job reaped after lease expiration")
			q.syncJobIndexesLocked(j)
			q.appendJobEventLocked(j, "job.cancelled", "Stale cancelling job reaped after lease expiration", "", j.Progress, nil)
		} else if !j.ExpiresAt.IsZero() && !now.Before(j.ExpiresAt) {
			j.Status = StatusExpired
			j.ExpiredAt = now
			j.LastError = "worker lease expired and job deadline (ExpiresAt) elapsed"
			q.totalExpired.Add(1)
			q.recordAttemptHistoryLocked(j, j.Attempts, j.LeaseEpoch, hb, now, "lease_expired_deadline", j.LastError)
			q.syncJobIndexesLocked(j)
			q.appendJobEventLocked(j, "job.expired", j.LastError, "", j.Progress, nil)
		} else if j.Attempts < j.MaxAttempts {
			j.Status = StatusPending
			j.LastError = "worker lease expired; re-queued"
			j.RunAt = now
			q.recordAttemptHistoryLocked(j, j.Attempts, j.LeaseEpoch, hb, now, "lease_expired_retried", j.LastError)
			q.syncJobIndexesLocked(j)
			q.totalRetried.Add(1)
			q.appendJobEventLocked(j, "job.retried", j.LastError, "", j.Progress, nil)
		} else {
			j.Status = StatusFailed
			j.LastError = "worker lease expired and max attempts reached"
			q.recordAttemptHistoryLocked(j, j.Attempts, j.LeaseEpoch, hb, now, "lease_expired_failed", j.LastError)
			q.syncJobIndexesLocked(j)
			q.totalFailed.Add(1)
			q.appendJobEventLocked(j, "job.failed", j.LastError, "", j.Progress, nil)
		}
		mutated = append(mutated, j)
		reaped++
	}
	var ticket persistTicket
	if reaped > 0 {
		if len(q.dependents) > 0 {
			origLen := len(mutated)
			for i := 0; i < origLen; i++ {
				if isTerminalStatus(mutated[i].Status) {
					if depMut := q.resolveDependentsOnTerminalLocked(mutated[i], now); len(depMut) > 0 {
						mutated = append(mutated, depMut...)
					}
				}
			}
		}
		ticket, _ = q.preparePersistJobsLocked(mutated...)
	}
	q.mu.Unlock()
	if reaped > 0 {
		_ = q.commitPersistTicket(ticket)
		select {
		case q.wakeCh <- struct{}{}:
		default:
		}
	}

	for _, cancelFn := range cancels {
		cancelFn(ErrLeaseLost)
	}
	return reaped, nil
}

// ============================================================================
// Bounded Per-Job Event Log, Structured Step Output & Reconnection Replay
// ============================================================================

// AppendLog appends a bounded structured step/log event from inside an active job handler after verifying its lease.
func AppendLog(ctx context.Context, stepName, message string, meta map[string]string) error {
	h, ok := ctx.Value(jobContextKey{}).(activeJobHandle)
	if !ok || h.queue == nil {
		return errors.New("queue: AppendLog called outside an active job handler context")
	}
	h.queue.mu.Lock()
	j, exists := h.queue.jobs[h.jobID]
	if !exists {
		h.queue.mu.Unlock()
		return ErrJobNotFound
	}
	if err := h.queue.verifyJobLeaseLocked(j, h.leaseEpoch, h.leaseToken); err != nil {
		h.queue.mu.Unlock()
		return err
	}
	now := time.Now().UTC()
	j.HeartbeatAt = now
	j.UpdatedAt = now
	h.queue.appendJobEventLocked(j, "job.log", message, strings.TrimSpace(stepName), j.Progress, meta)
	h.queue.mu.Unlock()
	return nil
}

// AppendJobEvent appends a custom event to jobID's bounded event log and broadcasts it to any live subscribers.
func (q *Queue) AppendJobEvent(ctx context.Context, jobID, kind, message, step string, progress int, meta map[string]string) (JobEvent, error) {
	if err := ctx.Err(); err != nil {
		return JobEvent{}, err
	}
	q.mu.Lock()
	j, ok := q.jobs[jobID]
	if !ok {
		q.mu.Unlock()
		return JobEvent{}, ErrJobNotFound
	}
	ev := q.appendJobEventLocked(j, kind, message, step, progress, meta)
	q.mu.Unlock()
	return ev, nil
}

func estimateJobEventBytes(ev JobEvent) int {
	n := 48 + len(ev.JobID) + len(ev.Kind) + len(ev.Message) + len(ev.Step)
	for k, v := range ev.Meta {
		n += len(k) + len(v) + 8
	}
	return n
}

func (q *Queue) appendJobEventLocked(j *Job, kind, message, step string, progress int, meta map[string]string) JobEvent {
	if n := len(j.Events); n > 0 && j.Events[n-1].Seq > j.EventSeq {
		j.EventSeq = j.Events[n-1].Seq
	}
	j.EventSeq++
	nextSeq := j.EventSeq

	var copiedMeta map[string]string
	if len(meta) > 0 {
		copiedMeta = make(map[string]string, len(meta))
		for k, v := range meta {
			copiedMeta[k] = v
		}
	}
	ev := JobEvent{
		Seq:       nextSeq,
		JobID:     j.ID,
		Kind:      kind,
		Message:   message,
		Step:      step,
		Progress:  progress,
		Timestamp: time.Now().UTC(),
		Meta:      copiedMeta,
	}
	j.Events = append(j.Events, ev)
	if q.maxEventsPerJob > 0 && len(j.Events) > q.maxEventsPerJob {
		excess := len(j.Events) - q.maxEventsPerJob
		trimmed := make([]JobEvent, q.maxEventsPerJob)
		copy(trimmed, j.Events[excess:])
		j.Events = trimmed
	}
	if q.maxEventBytesPerJob > 0 && len(j.Events) > 1 {
		totalBytes := 0
		keepIdx := len(j.Events) - 1
		for i := len(j.Events) - 1; i >= 0; i-- {
			eb := estimateJobEventBytes(j.Events[i])
			if i < len(j.Events)-1 && totalBytes+eb > q.maxEventBytesPerJob {
				break
			}
			totalBytes += eb
			keepIdx = i
		}
		if keepIdx > 0 {
			trimmed := make([]JobEvent, len(j.Events)-keepIdx)
			copy(trimmed, j.Events[keepIdx:])
			j.Events = trimmed
		}
	}

	// Broadcast non-blockingly to live subscribers for this job.
	q.subMu.RLock()
	if subs, ok := q.subscribers[j.ID]; ok {
		for _, sub := range subs {
			select {
			case sub.ch <- ev.Clone():
			default:
				sub.dropped.Add(1)
			}
		}
	}
	q.subMu.RUnlock()
	return ev
}

// JobEventWindow reports a replay window of JobEvents along with retention gap/truncation metadata
// and the job's authoritative current status.
type JobEventWindow struct {
	JobID             string     `json:"job_id"`
	AfterSeq          uint64     `json:"after_seq"`
	OldestRetainedSeq uint64     `json:"oldest_retained_seq"`
	LatestSeq         uint64     `json:"latest_seq"`
	Truncated         bool       `json:"truncated"`
	GapAfterSeq       uint64     `json:"gap_after_seq,omitempty"`
	FutureCursor      bool       `json:"future_cursor,omitempty"`
	JobStatus         JobStatus  `json:"job_status"`
	Terminal          bool       `json:"terminal"`
	Events            []JobEvent `json:"events"`
}

func isJobTerminalStatus(st JobStatus) bool {
	return st == StatusCompleted || st == StatusFailed || st == StatusCancelled || st == StatusExpired || st == StatusUncertain
}

// QueryJobEventsSince returns a JobEventWindow for jobID containing all retained events with `Seq > afterSeq`
// plus explicit truncation/gap and future-cursor indicators so reconnecting clients can detect missed sequences.
func (q *Queue) QueryJobEventsSince(jobID string, afterSeq uint64) (JobEventWindow, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	j, ok := q.jobs[jobID]
	if !ok {
		return JobEventWindow{}, false
	}
	latestSeq := j.EventSeq
	if n := len(j.Events); n > 0 && j.Events[n-1].Seq > latestSeq {
		latestSeq = j.Events[n-1].Seq
	}
	var oldestSeq uint64
	if len(j.Events) > 0 {
		oldestSeq = j.Events[0].Seq
	}
	truncated := false
	var gapAfter uint64
	futureCursor := false
	if afterSeq > latestSeq {
		futureCursor = true
	} else if latestSeq > 0 {
		if len(j.Events) == 0 && afterSeq < latestSeq {
			truncated = true
			gapAfter = afterSeq
		} else if oldestSeq > 0 && afterSeq+1 < oldestSeq {
			truncated = true
			gapAfter = afterSeq
		}
	}
	out := make([]JobEvent, 0, len(j.Events))
	for _, ev := range j.Events {
		if ev.Seq > afterSeq {
			out = append(out, ev.Clone())
		}
	}
	return JobEventWindow{
		JobID:             j.ID,
		AfterSeq:          afterSeq,
		OldestRetainedSeq: oldestSeq,
		LatestSeq:         latestSeq,
		Truncated:         truncated,
		GapAfterSeq:       gapAfter,
		FutureCursor:      futureCursor,
		JobStatus:         j.Status,
		Terminal:          isJobTerminalStatus(j.Status),
		Events:            out,
	}, true
}

// JobEventsSince returns all retained JobEvents for jobID with `Seq > afterSeq` in ascending sequence order.
// It returns (nil, false) if jobID does not exist.
func (q *Queue) JobEventsSince(jobID string, afterSeq uint64) ([]JobEvent, bool) {
	win, ok := q.QueryJobEventsSince(jobID, afterSeq)
	if !ok {
		return nil, false
	}
	return win.Events, true
}

// SubscribeJob atomically snapshots all existing JobEvents for jobID and registers a non-blocking
// live subscription for subsequent events.
func (q *Queue) SubscribeJob(jobID string, bufferSize int) (*JobSubscription, []JobEvent, error) {
	return q.SubscribeJobSince(jobID, 0, bufferSize)
}

// SubscribeJobSince atomically snapshots all retained JobEvents for jobID with `Seq > afterSeq`
// and registers a non-blocking live subscription for subsequent events so reconnects never miss or duplicate events.
func (q *Queue) SubscribeJobSince(jobID string, afterSeq uint64, bufferSize int) (*JobSubscription, []JobEvent, error) {
	if bufferSize <= 0 {
		bufferSize = 64
	}
	q.mu.Lock()
	j, ok := q.jobs[jobID]
	if !ok {
		q.mu.Unlock()
		return nil, nil, ErrJobNotFound
	}
	replay := make([]JobEvent, 0, len(j.Events))
	for _, ev := range j.Events {
		if ev.Seq > afterSeq {
			replay = append(replay, ev.Clone())
		}
	}

	var idBytes [8]byte
	_, _ = rand.Read(idBytes[:])
	subID := "sub_" + hex.EncodeToString(idBytes[:])
	sub := &JobSubscription{
		id:    subID,
		jobID: jobID,
		queue: q,
		ch:    make(chan JobEvent, bufferSize),
	}

	q.subMu.Lock()
	if q.subscribers[jobID] == nil {
		q.subscribers[jobID] = make(map[string]*JobSubscription)
	}
	q.subscribers[jobID][subID] = sub
	q.subMu.Unlock()
	q.mu.Unlock()

	return sub, replay, nil
}

// ============================================================================
// Durable Persistence Telemetry & Compaction Controls
// ============================================================================

// PersistenceStats reports fine-grained durable persistence cost counters so operators and benchmarks
// can separate serialization cost, filesystem sync cost, directory sync calls, group-commit coalescing,
// torn-tail repairs, and queue mutex hold time.
type PersistenceStats struct {
	PersistCalls        int64 `json:"persist_calls"`
	SyncCalls           int64 `json:"sync_calls"`
	DirSyncCalls        int64 `json:"dir_sync_calls"`
	BytesWritten        int64 `json:"bytes_written"`
	SerializeNanos      int64 `json:"serialize_nanos"`
	SyncNanos           int64 `json:"sync_nanos"`
	MutexHoldNanos      int64 `json:"mutex_hold_nanos"`
	Compactions         int64 `json:"compactions"`
	BatchCoalescedCalls int64 `json:"batch_coalesced_calls"`
	TailRepairs         int64 `json:"tail_repairs"`
	TailBytesTruncated  int64 `json:"tail_bytes_truncated"`
}

// PersistenceStats returns a snapshot of the queue's durable persistence telemetry counters.
func (q *Queue) PersistenceStats() PersistenceStats {
	return PersistenceStats{
		PersistCalls:        q.statsPersistCalls.Load(),
		SyncCalls:           q.statsSyncCalls.Load(),
		DirSyncCalls:        q.statsDirSyncCalls.Load(),
		BytesWritten:        q.statsBytesWritten.Load(),
		SerializeNanos:      q.statsSerializeNanos.Load(),
		SyncNanos:           q.statsSyncNanos.Load(),
		MutexHoldNanos:      q.statsMutexHoldNanos.Load(),
		Compactions:         q.statsCompactions.Load(),
		BatchCoalescedCalls: q.statsBatchCoalesced.Load(),
		TailRepairs:         q.statsTailRepairs.Load(),
		TailBytesTruncated:  q.statsTailBytesTruncated.Load(),
	}
}

// ResetPersistenceStats zeroes all durable persistence telemetry counters.
func (q *Queue) ResetPersistenceStats() {
	q.statsPersistCalls.Store(0)
	q.statsSyncCalls.Store(0)
	q.statsDirSyncCalls.Store(0)
	q.statsBytesWritten.Store(0)
	q.statsSerializeNanos.Store(0)
	q.statsSyncNanos.Store(0)
	q.statsMutexHoldNanos.Store(0)
	q.statsCompactions.Store(0)
	q.statsBatchCoalesced.Store(0)
	q.statsTailRepairs.Store(0)
	q.statsTailBytesTruncated.Store(0)
}

// CompactStorage rewrites the durable storage log into a single compacted snapshot record.
func (q *Queue) CompactStorage() error {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.compactSnapshotLocked()
}

