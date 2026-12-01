package queue

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// ============================================================================
// JobOption Builders for Payload Versioning, Metadata, Expiry, Leases & Idempotency
// ============================================================================

// WithPayloadVersion sets the application schema version for the job's payload.
func WithPayloadVersion(version int) JobOption {
	return func(j *Job) {
		j.PayloadVersion = version
	}
}

// WithMetadata attaches bounded operational metadata key/value pairs to the job.
func WithMetadata(meta map[string]string) JobOption {
	return func(j *Job) {
		if len(meta) == 0 {
			return
		}
		if j.Metadata == nil {
			j.Metadata = make(map[string]string, len(meta))
		}
		for k, v := range meta {
			j.Metadata[k] = v
		}
	}
}

// WithExpiresAt sets a hard UTC timestamp after which the job transitions to StatusExpired
// instead of starting a new attempt or scheduling a further retry.
func WithExpiresAt(expiresAt time.Time) JobOption {
	return func(j *Job) {
		if !expiresAt.IsZero() {
			j.ExpiresAt = expiresAt.UTC()
		}
	}
}

// WithTTL sets a relative time-to-live from enqueue time (`ExpiresAt = now + ttl`).
func WithTTL(ttl time.Duration) JobOption {
	return func(j *Job) {
		if ttl > 0 {
			j.ExpiresAt = time.Now().UTC().Add(ttl)
		}
	}
}

// WithLeaseDuration sets the visibility lease duration granted when a worker reserves or claims the job.
func WithLeaseDuration(leaseDuration time.Duration) JobOption {
	return func(j *Job) {
		if leaseDuration > 0 {
			j.LeaseDuration = leaseDuration
		}
	}
}

// WithIdempotencyKey sets a producer idempotency key scoped by (TenantID, Queue, IdempotencyKey).
// Unlike DedupKey (which only deduplicates while a job is active), IdempotencyKey persists across
// completion and restarts for the configured IdempotencyWindow:
//   - Re-submitting the same IdempotencyKey with an identical payload returns the existing Job idempotently.
//   - Re-submitting the same IdempotencyKey with a different payload or type returns ErrIdempotencyConflict.
func WithIdempotencyKey(key string) JobOption {
	return func(j *Job) {
		j.IdempotencyKey = strings.TrimSpace(key)
	}
}

// WithIdempotencyWindow overrides the retention window for the job's IdempotencyKey.
func WithIdempotencyWindow(window time.Duration) JobOption {
	return func(j *Job) {
		if window > 0 {
			j.IdempotencyWindow = window
		}
	}
}

// DeterministicSlotIdempotencyKey generates a deterministic producer idempotency key for a named
// schedule and UTC time slot so external or periodic schedulers can safely enqueue without duplicate jobs.
func DeterministicSlotIdempotencyKey(scheduleName string, slotTime time.Time) string {
	name := strings.TrimSpace(scheduleName)
	if name == "" {
		name = "schedule"
	}
	return fmt.Sprintf("sched:%s:%s", name, slotTime.UTC().Format(time.RFC3339))
}

// ============================================================================
// Schema Versioning, Admission Validation & Producer Idempotency Keys
// ============================================================================

// RegisterSchemaVersions registers the supported PayloadVersion numbers for jobType.
// When at least one version is registered for jobType, jobs of that type carrying an unregistered
// PayloadVersion are handled according to Options.UnknownSchemaPolicy.
func (q *Queue) RegisterSchemaVersions(jobType string, versions ...int) {
	jt := strings.TrimSpace(jobType)
	if jt == "" || len(versions) == 0 {
		return
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.schemaVersions[jt] == nil {
		q.schemaVersions[jt] = make(map[int]bool, len(versions))
	}
	for _, v := range versions {
		q.schemaVersions[jt][v] = true
	}
}

func (q *Queue) isSchemaVersionAllowedLocked(jobType string, version int) bool {
	allowed, hasRestrictions := q.schemaVersions[jobType]
	if !hasRestrictions || len(allowed) == 0 {
		return true
	}
	return allowed[version]
}

func idempotencyScopeKey(tenantID, queueName, idempotencyKey string) string {
	qName := strings.TrimSpace(queueName)
	if qName == "" {
		qName = "default"
	}
	return strings.TrimSpace(tenantID) + "\x00" + qName + "\x00" + strings.TrimSpace(idempotencyKey)
}

func computeJobPayloadFingerprint(job *Job) string {
	h := sha256.New()
	_, _ = io.WriteString(h, job.Type)
	_, _ = io.WriteString(h, "\x00")
	_, _ = io.WriteString(h, strconv.Itoa(job.PayloadVersion))
	_, _ = io.WriteString(h, "\x00")
	if len(job.Payload) > 0 {
		keys := make([]string, 0, len(job.Payload))
		for k := range job.Payload {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			_, _ = io.WriteString(h, k)
			_, _ = io.WriteString(h, "=")
			_, _ = io.WriteString(h, job.Payload[k])
			_, _ = io.WriteString(h, "\x00")
		}
	}
	_, _ = io.WriteString(h, "\x00")
	if len(job.Data) > 0 {
		_, _ = h.Write(job.Data)
	}
	sum := h.Sum(nil)
	return hex.EncodeToString(sum[:16])
}

func estimateJobPayloadBytes(job *Job) int {
	total := len(job.Data)
	for k, v := range job.Payload {
		total += len(k) + len(v)
	}
	return total
}

func (q *Queue) validateJobAdmissionLocked(job *Job, now time.Time) (*Job, error) {
	if q.maxPayloadBytes > 0 {
		if sz := estimateJobPayloadBytes(job); sz > q.maxPayloadBytes {
			return nil, fmt.Errorf("%w: payload size %d bytes exceeds MaxPayloadBytes (%d)", ErrPayloadTooLarge, sz, q.maxPayloadBytes)
		}
	}
	if len(job.Metadata) > 0 {
		if q.maxMetadataEntries > 0 && len(job.Metadata) > q.maxMetadataEntries {
			return nil, fmt.Errorf("%w: %d entries exceeds MaxMetadataEntries (%d)", ErrMetadataLimitExceeded, len(job.Metadata), q.maxMetadataEntries)
		}
		for k, v := range job.Metadata {
			if q.maxMetadataKeyBytes > 0 && len(k) > q.maxMetadataKeyBytes {
				return nil, fmt.Errorf("%w: metadata key %q length %d exceeds MaxMetadataKeyBytes (%d)", ErrMetadataLimitExceeded, k, len(k), q.maxMetadataKeyBytes)
			}
			if q.maxMetadataValueBytes > 0 && len(v) > q.maxMetadataValueBytes {
				return nil, fmt.Errorf("%w: metadata value for key %q length %d exceeds MaxMetadataValueBytes (%d)", ErrMetadataLimitExceeded, k, len(v), q.maxMetadataValueBytes)
			}
		}
	}
	if !q.isSchemaVersionAllowedLocked(job.Type, job.PayloadVersion) && q.unknownSchemaPolicy == UnknownSchemaRejectAtEnqueue {
		return nil, fmt.Errorf("%w: job type %q does not accept payload version %d", ErrUnsupportedPayloadVersion, job.Type, job.PayloadVersion)
	}
	if !job.ExpiresAt.IsZero() && !now.Before(job.ExpiresAt) {
		return nil, fmt.Errorf("%w: ExpiresAt (%s) is not in the future (now=%s)", ErrJobExpired, job.ExpiresAt.Format(time.RFC3339Nano), now.Format(time.RFC3339Nano))
	}

	job.PayloadFingerprint = computeJobPayloadFingerprint(job)

	if job.IdempotencyKey != "" {
		iKey := idempotencyScopeKey(job.TenantID, job.Queue, job.IdempotencyKey)
		if existingID, ok := q.idempotencyIndex[iKey]; ok {
			if existing := q.jobs[existingID]; existing != nil {
				expiredWindow := !existing.IdempotencyExpiresAt.IsZero() && !now.Before(existing.IdempotencyExpiresAt)
				if !expiredWindow {
					existingFP := existing.PayloadFingerprint
					if existingFP == "" {
						existingFP = computeJobPayloadFingerprint(existing)
					}
					if existing.Type != job.Type || existingFP != job.PayloadFingerprint {
						return nil, fmt.Errorf("%w: idempotency key %q in scope (%q, %q) already bound to job %s with different payload or type", ErrIdempotencyConflict, job.IdempotencyKey, job.TenantID, job.Queue, existing.ID)
					}
					return existing, nil
				}
				delete(q.idempotencyIndex, iKey)
			} else {
				delete(q.idempotencyIndex, iKey)
			}
		}
		win := job.IdempotencyWindow
		if win <= 0 {
			win = q.defaultIdempotencyWindow
		}
		if win > 0 && job.IdempotencyExpiresAt.IsZero() {
			job.IdempotencyExpiresAt = now.Add(win)
		}
	}

	if q.maxStorageBytes > 0 && q.storagePath != "" {
		if info, err := os.Stat(q.storagePath); err == nil && info.Size() >= q.maxStorageBytes {
			return nil, fmt.Errorf("%w: storage file size %d bytes reached MaxStorageBytes (%d)", ErrStorageQuotaExceeded, info.Size(), q.maxStorageBytes)
		}
	}

	return nil, nil
}

// LookupByIdempotencyKey looks up an existing job by its scoped (tenantID, queueName, idempotencyKey).
func (q *Queue) LookupByIdempotencyKey(tenantID, queueName, idempotencyKey string) (Job, bool) {
	idempotencyKey = strings.TrimSpace(idempotencyKey)
	if idempotencyKey == "" {
		return Job{}, false
	}
	now := time.Now().UTC()
	iKey := idempotencyScopeKey(tenantID, queueName, idempotencyKey)
	q.mu.Lock()
	defer q.mu.Unlock()
	jobID, ok := q.idempotencyIndex[iKey]
	if !ok {
		return Job{}, false
	}
	j, exists := q.jobs[jobID]
	if !exists || j == nil {
		return Job{}, false
	}
	if !j.IdempotencyExpiresAt.IsZero() && !now.Before(j.IdempotencyExpiresAt) {
		return Job{}, false
	}
	return j.Clone(), true
}

// LookupByDedupKey looks up the currently active job holding dedupKey, if any.
func (q *Queue) LookupByDedupKey(dedupKey string) (Job, bool) {
	return q.LookupByTenantDedupKey("", dedupKey)
}

// LookupByTenantDedupKey returns the currently active job matching (tenantID, dedupKey).
func (q *Queue) LookupByTenantDedupKey(tenantID, dedupKey string) (Job, bool) {
	dedupKey = strings.TrimSpace(dedupKey)
	if dedupKey == "" {
		return Job{}, false
	}
	scope := dedupScopeKey(tenantID, dedupKey)
	q.mu.Lock()
	defer q.mu.Unlock()
	jobID, ok := q.dedupActive[scope]
	if !ok {
		return Job{}, false
	}
	j, exists := q.jobs[jobID]
	if !exists || j == nil || !isJobActiveForDedup(j.Status) {
		return Job{}, false
	}
	return j.Clone(), true
}

// ============================================================================
// Uncertain Enqueue Commit & Shutdown Timeout Errors
// ============================================================================

// UncertainCommitError is returned when an enqueue or state transition wrote bytes toward the durable
// WAL, and synchronization then failed ambiguously (ErrStorageSyncAmbiguous). Callers can inspect
// IsCommitUncertain(err) and safely retry with the same IdempotencyKey or reconcile via LookupByIdempotencyKey / Get.
type UncertainCommitError struct {
	JobID          string
	IdempotencyKey string
	DedupKey       string
	Cause          error
}

func (e *UncertainCommitError) Error() string {
	if e == nil {
		return ""
	}
	return fmt.Sprintf("queue: commit outcome uncertain for job %q (idempotency_key=%q): %v", e.JobID, e.IdempotencyKey, e.Cause)
}

func (e *UncertainCommitError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

// IsCommitUncertain reports whether err indicates that an enqueue or state transition reached an
// ambiguous synchronization boundary where the record may already be on disk. When true, producers
// should reconcile via LookupByIdempotencyKey / Get or retry using the same IdempotencyKey.
func IsCommitUncertain(err error) bool {
	if err == nil {
		return false
	}
	var uc *UncertainCommitError
	return errors.As(err, &uc) || errors.Is(err, ErrStorageSyncAmbiguous) || errors.Is(err, ErrUncertainOutcome)
}

// IsDefiniteRejection reports whether err is a definite pre-commit rejection (meaning the job was
// definitely not accepted into the queue).
func IsDefiniteRejection(err error) bool {
	if err == nil {
		return false
	}
	return !IsCommitUncertain(err)
}

// ShutdownTimeoutError is returned by Shutdown(ctx) when ctx expires while uncooperative in-process
// handlers are still running. It unwraps to both the context error and ErrUncooperativeHandlers.
type ShutdownTimeoutError struct {
	Cause                 error
	UncooperativeHandlers int
}

func (e *ShutdownTimeoutError) Error() string {
	if e == nil {
		return ""
	}
	return fmt.Sprintf("queue: shutdown deadline exceeded with %d uncooperative handler(s) still running: %v", e.UncooperativeHandlers, e.Cause)
}

func (e *ShutdownTimeoutError) Unwrap() []error {
	if e == nil {
		return nil
	}
	return []error{ErrUncooperativeHandlers, e.Cause}
}

// ============================================================================
// Batch Enqueue API (`EnqueueBatch`)
// ============================================================================

// BatchEnqueueMode controls atomicity for EnqueueBatch.
type BatchEnqueueMode string

const (
	// BatchAtomic validates and commits all jobs in the batch as a single unit. If any item fails
	// validation, capacity, or conflict checks, zero jobs from the batch are committed.
	BatchAtomic BatchEnqueueMode = "atomic"
	// BatchBestEffort validates each job independently and commits all valid jobs in a single
	// group-committed WAL write, reporting per-item outcomes in BatchEnqueueResult.
	BatchBestEffort BatchEnqueueMode = "best_effort"
)

// BatchEnqueueOptions configures EnqueueBatch.
type BatchEnqueueOptions struct {
	Mode BatchEnqueueMode
}

// BatchItemOutcome reports the result for a single item in EnqueueBatch.
type BatchItemOutcome struct {
	Index               int    `json:"index"`
	Job                 Job    `json:"job,omitempty"`
	Accepted            bool   `json:"accepted"`
	IdempotentDuplicate bool   `json:"idempotent_duplicate,omitempty"`
	Error               error  `json:"-"`
	ErrorMessage        string `json:"error,omitempty"`
}

// BatchEnqueueResult reports the aggregate and per-item outcomes of EnqueueBatch.
type BatchEnqueueResult struct {
	Mode            BatchEnqueueMode   `json:"mode"`
	AcceptedCount   int                `json:"accepted_count"`
	IdempotentCount int                `json:"idempotent_count"`
	RejectedCount   int                `json:"rejected_count"`
	Outcomes        []BatchItemOutcome `json:"outcomes"`
}

// EnqueueBatch submits multiple jobs with explicit BatchAtomic (default) or BatchBestEffort semantics
// and per-item outcomes.
func (q *Queue) EnqueueBatch(ctx context.Context, jobs []Job, opts BatchEnqueueOptions) (BatchEnqueueResult, error) {
	if err := ctx.Err(); err != nil {
		return BatchEnqueueResult{}, err
	}
	mode := opts.Mode
	if mode == "" {
		mode = BatchAtomic
	}
	res := BatchEnqueueResult{
		Mode:     mode,
		Outcomes: make([]BatchItemOutcome, len(jobs)),
	}
	if len(jobs) == 0 {
		return res, nil
	}

	tLock := time.Now()
	q.mu.Lock()
	if q.closed {
		q.mu.Unlock()
		return res, ErrQueueClosed
	}

	var (
		newlyCreatedIDs   []Job
		allPriorSnapshots []Job
		allCancels        []context.CancelCauseFunc
		lastTicket        persistTicket
		firstErr          error
	)

	rollbackBatchLocked := func() {
		for i := len(newlyCreatedIDs) - 1; i >= 0; i-- {
			nj := newlyCreatedIDs[i]
			q.rollbackEnqueuedJobLocked(nj.ID, nj.DedupKey)
		}
		q.restorePriorSnapshotsLocked(allPriorSnapshots)
	}

	for i, item := range jobs {
		preJobExisted := false
		if item.IdempotencyKey != "" {
			qName := strings.TrimSpace(item.Queue)
			if qName == "" {
				qName = "default"
			}
			iKey := idempotencyScopeKey(item.TenantID, qName, item.IdempotencyKey)
			if existingID, ok := q.idempotencyIndex[iKey]; ok && q.jobs[existingID] != nil {
				preJobExisted = true
			}
		}

		cloned, ticket, cancels, err := q.enqueuePrepareLocked(ctx, item, false)
		if err != nil {
			res.RejectedCount++
			res.Outcomes[i] = BatchItemOutcome{
				Index:        i,
				Accepted:     false,
				Error:        err,
				ErrorMessage: err.Error(),
			}
			if firstErr == nil {
				firstErr = err
			}
			if mode == BatchAtomic {
				rollbackBatchLocked()
				for j := range res.Outcomes {
					if res.Outcomes[j].Accepted {
						res.Outcomes[j].Accepted = false
						res.Outcomes[j].Job = Job{}
					}
				}
				res.AcceptedCount = 0
				res.IdempotentCount = 0
				q.statsMutexHoldNanos.Add(time.Since(tLock).Nanoseconds())
				q.mu.Unlock()
				return res, firstErr
			}
			continue
		}

		idempHit := preJobExisted && ticket.seq == 0 && !ticket.legacyDone
		res.AcceptedCount++
		if idempHit {
			res.IdempotentCount++
		} else {
			newlyCreatedIDs = append(newlyCreatedIDs, cloned)
			allPriorSnapshots = append(allPriorSnapshots, ticket.priorSnapshots...)
			allCancels = append(allCancels, cancels...)
			if ticket.seq > 0 || ticket.legacyDone {
				lastTicket = ticket
			}
		}
		res.Outcomes[i] = BatchItemOutcome{
			Index:               i,
			Job:                 cloned,
			Accepted:            true,
			IdempotentDuplicate: idempHit,
		}
	}
	q.statsMutexHoldNanos.Add(time.Since(tLock).Nanoseconds())
	q.mu.Unlock()

	if len(newlyCreatedIDs) > 0 {
		if err := q.commitPersistTicket(lastTicket); err != nil {
			if errors.Is(err, ErrStorageSyncAmbiguous) || q.storageAmbiguous.Load() {
				return res, &UncertainCommitError{
					JobID: newlyCreatedIDs[0].ID,
					Cause: err,
				}
			}
			q.mu.Lock()
			rollbackBatchLocked()
			q.mu.Unlock()
			return BatchEnqueueResult{Mode: mode, RejectedCount: len(jobs), Outcomes: res.Outcomes}, err
		}
		for _, cancelFn := range allCancels {
			cancelFn(ErrJobCancelled)
		}
		select {
		case q.wakeCh <- struct{}{}:
		default:
		}
	}

	if mode == BatchBestEffort && firstErr != nil && res.AcceptedCount == 0 {
		return res, firstErr
	}
	return res, nil
}

// ============================================================================
// Candidate Selection, Priority Fairness & Automatic Lease/Expiry Sweeping
// ============================================================================

func (q *Queue) recordAttemptHistoryLocked(j *Job, attempt int, leaseEpoch uint64, startedAt, finishedAt time.Time, outcome, errMsg string) {
	if j == nil || attempt <= 0 {
		return
	}
	rec := JobAttemptRecord{
		Attempt:    attempt,
		LeaseEpoch: leaseEpoch,
		StartedAt:  startedAt,
		FinishedAt: finishedAt,
		Outcome:    outcome,
		Error:      errMsg,
	}
	j.AttemptHistory = append(j.AttemptHistory, rec)
	const maxAttemptHistory = 64
	if len(j.AttemptHistory) > maxAttemptHistory {
		excess := len(j.AttemptHistory) - maxAttemptHistory
		trimmed := make([]JobAttemptRecord, maxAttemptHistory)
		copy(trimmed, j.AttemptHistory[excess:])
		j.AttemptHistory = trimmed
	}
}

func (q *Queue) sweepExpiredLeasesAndPendingLocked(now time.Time) ([]*Job, []context.CancelCauseFunc) {
	var mutated []*Job
	var cancels []context.CancelCauseFunc

	// 1. Reap running/cancelling jobs whose visibility lease (LeaseExpiresAt) has elapsed.
	for _, j := range q.activeSet {
		if j == nil || (j.Status != StatusRunning && j.Status != StatusCancelling) {
			continue
		}
		if j.LeaseExpiresAt.IsZero() || now.Before(j.LeaseExpiresAt) {
			continue
		}
		startedAt := j.HeartbeatAt
		if startedAt.IsZero() {
			startedAt = j.UpdatedAt
		}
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
			j.LastError = "visibility lease expired with external side effect in flight"
			q.recordAttemptHistoryLocked(j, j.Attempts, j.LeaseEpoch, startedAt, now, "lease_expired_uncertain", j.LastError)
			q.syncJobIndexesLocked(j)
			q.appendJobEventLocked(j, "job.uncertain", j.LastError, "", j.Progress, nil)
		} else if j.Status == StatusCancelling {
			j.Status = StatusCancelled
			j.CancelledAt = now
			j.CancelAcknowledged = false
			q.totalCancelled.Add(1)
			q.recordAttemptHistoryLocked(j, j.Attempts, j.LeaseEpoch, startedAt, now, "lease_expired_cancelled", "Cancelling job lease expired")
			q.syncJobIndexesLocked(j)
			q.appendJobEventLocked(j, "job.cancelled", "Cancelling job lease expired", "", j.Progress, nil)
		} else if !j.ExpiresAt.IsZero() && !now.Before(j.ExpiresAt) {
			j.Status = StatusExpired
			j.ExpiredAt = now
			j.LastError = "visibility lease expired and job ExpiresAt deadline elapsed"
			q.totalExpired.Add(1)
			q.recordAttemptHistoryLocked(j, j.Attempts, j.LeaseEpoch, startedAt, now, "lease_expired_deadline", j.LastError)
			q.syncJobIndexesLocked(j)
			q.appendJobEventLocked(j, "job.expired", j.LastError, "", j.Progress, nil)
		} else if j.Attempts < j.MaxAttempts {
			j.Status = StatusPending
			j.LastError = "visibility lease expired; re-queued"
			j.RunAt = now
			q.recordAttemptHistoryLocked(j, j.Attempts, j.LeaseEpoch, startedAt, now, "lease_expired_retried", j.LastError)
			q.syncJobIndexesLocked(j)
			q.totalRetried.Add(1)
			q.appendJobEventLocked(j, "job.retried", j.LastError, "", j.Progress, nil)
		} else {
			j.Status = StatusFailed
			j.LastError = "visibility lease expired and max attempts reached"
			q.recordAttemptHistoryLocked(j, j.Attempts, j.LeaseEpoch, startedAt, now, "lease_expired_failed", j.LastError)
			q.syncJobIndexesLocked(j)
			q.totalFailed.Add(1)
			q.appendJobEventLocked(j, "job.failed", j.LastError, "", j.Progress, nil)
		}
		mutated = append(mutated, j)
	}

	// 2. Sweep pending (and dependency-blocked) jobs whose ExpiresAt deadline has elapsed before execution.
	for _, set := range []map[string]*Job{q.pendingSet, q.blockedSet} {
		for _, j := range set {
			if j == nil || j.Status != StatusPending {
				continue
			}
			if j.ExpiresAt.IsZero() || now.Before(j.ExpiresAt) {
				continue
			}
			j.Status = StatusExpired
			j.BlockedByDependencies = false
			j.ExpiredAt = now
			j.UpdatedAt = now
			if j.LastError == "" {
				j.LastError = ErrJobExpired.Error()
			}
			q.totalExpired.Add(1)
			q.syncJobIndexesLocked(j)
			q.appendJobEventLocked(j, "job.expired", "Job expired before execution started", "", j.Progress, nil)
			mutated = append(mutated, j)
		}
	}

	if len(mutated) > 0 && len(q.dependents) > 0 {
		origLen := len(mutated)
		for i := 0; i < origLen; i++ {
			if isTerminalStatus(mutated[i].Status) {
				if depMut := q.resolveDependentsOnTerminalLocked(mutated[i], now); len(depMut) > 0 {
					mutated = append(mutated, depMut...)
				}
			}
		}
	}

	return mutated, cancels
}

// ReapExpiredLeases explicitly sweeps any jobs in StatusRunning or StatusCancelling whose
// LeaseExpiresAt has elapsed, plus any pending jobs whose ExpiresAt has elapsed.
func (q *Queue) ReapExpiredLeases(ctx context.Context) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	now := time.Now().UTC()
	q.mu.Lock()
	mutated, cancels := q.sweepExpiredLeasesAndPendingLocked(now)
	var ticket persistTicket
	var err error
	if len(mutated) > 0 {
		ticket, err = q.preparePersistJobsLocked(mutated...)
	}
	q.mu.Unlock()
	for _, cfn := range cancels {
		cfn(ErrLeaseLost)
	}
	if err != nil {
		return 0, err
	}
	if len(mutated) > 0 {
		if err := q.commitPersistTicket(ticket); err != nil {
			return 0, err
		}
		select {
		case q.wakeCh <- struct{}{}:
		default:
		}
	}
	return len(mutated), nil
}

func (q *Queue) selectCandidateJobLocked(now time.Time, allowed map[string]bool) *Job {
	var runningByQueue map[string]int
	var runningByTenant map[string]int
	activeResources := make(map[string]bool)

	if len(q.maxConcurrentPerQueue) > 0 || q.maxConcurrentPerTenant > 0 || len(q.tenantQuotas) > 0 {
		runningByQueue = make(map[string]int)
		runningByTenant = make(map[string]int)
	}

	totalRunning := int(q.uncooperativeHandlers.Load())
	for _, existing := range q.activeSet {
		if existing == nil {
			continue
		}
		if existing.Status == StatusRunning || existing.Status == StatusCancelling {
			totalRunning++
			if runningByQueue != nil {
				qn := existing.Queue
				if qn == "" {
					qn = "default"
				}
				runningByQueue[qn]++
			}
			if runningByTenant != nil && existing.TenantID != "" {
				runningByTenant[existing.TenantID]++
			}
		}
		if existing.ResourceKey != "" && (existing.Status == StatusRunning || existing.Status == StatusCancelling || existing.Status == StatusUncertain) {
			activeResources[resourceScopeKey(existing.TenantID, existing.ResourceKey)] = true
		}
	}

	if q.maxInFlight > 0 && totalRunning >= q.maxInFlight {
		return nil
	}

	var bestOverall *Job
	var bestLower *Job
	var bestStarved *Job
	var minRateWait time.Duration
	rateNow := q.rateClockNowLocked()

	for _, j := range q.pendingSet {
		if j == nil || j.Status != StatusPending || j.BlockedByDependencies || now.Before(j.RunAt) {
			continue
		}
		qName := j.Queue
		if qName == "" {
			qName = "default"
		}
		if len(q.paused) > 0 && q.paused[qName] {
			continue
		}
		if len(allowed) > 0 && !allowed[qName] {
			continue
		}
		if len(q.maxConcurrentPerQueue) > 0 {
			if limit := q.maxConcurrentPerQueue[qName]; limit > 0 && runningByQueue[qName] >= limit {
				continue
			}
		}
		if j.TenantID != "" {
			if maxConc := q.effectiveTenantMaxConcurrentLocked(j.TenantID); maxConc > 0 && runningByTenant[j.TenantID] >= maxConc {
				continue
			}
		}
		if j.ResourceKey != "" && j.ConflictPolicy != "" && j.ConflictPolicy != ConflictAllow {
			if activeResources[resourceScopeKey(j.TenantID, j.ResourceKey)] {
				continue
			}
			if j.ConflictPolicy == ConflictSerialize && q.hasEarlierPendingOnResourceLocked(j) {
				continue
			}
		}
		if len(q.queueRateLimits) > 0 {
			if ok, wait := q.canClaimFromRateLimitedQueueLocked(qName, rateNow); !ok {
				if wait > 0 && (minRateWait == 0 || wait < minRateWait) {
					minRateWait = wait
				}
				continue
			}
		}

		if q.maxStarvationWait > 0 && !j.RunAt.IsZero() && now.Sub(j.RunAt) >= q.maxStarvationWait {
			if bestStarved == nil || isEarlierReadyCandidate(j, bestStarved) {
				bestStarved = j
			}
		}
		if j.Priority <= PriorityNormal {
			if bestLower == nil || isHigherPriorityCandidate(j, bestLower) {
				bestLower = j
			}
		}
		if bestOverall == nil || isHigherPriorityCandidate(j, bestOverall) {
			bestOverall = j
		}
	}

	if bestOverall == nil {
		if minRateWait > 0 {
			q.armRateWakeTimerLocked(minRateWait)
		}
		return nil
	}
	if bestStarved != nil {
		q.highPriorityStreak = 0
		return bestStarved
	}
	if q.priorityFairnessQuantum > 0 && q.highPriorityStreak >= q.priorityFairnessQuantum && bestLower != nil {
		q.highPriorityStreak = 0
		return bestLower
	}
	if bestOverall.Priority > PriorityNormal {
		q.highPriorityStreak++
	} else {
		q.highPriorityStreak = 0
	}
	return bestOverall
}

func isEarlierReadyCandidate(candidate, current *Job) bool {
	if !candidate.RunAt.Equal(current.RunAt) {
		return candidate.RunAt.Before(current.RunAt)
	}
	return candidate.Seq < current.Seq
}

// ============================================================================
// Pull-Based Atomic Job Reservation, Visibility Lease Renewal, Ack & Nack
// ============================================================================

// AttemptReceipt is a per-attempt fenced ownership token returned by Reserve and required by
// RenewLease, Ack, and Nack. An expired or superseded attempt receipt is rejected with ErrLeaseLost.
type AttemptReceipt struct {
	JobID          string    `json:"job_id"`
	Queue          string    `json:"queue"`
	Attempt        int       `json:"attempt"`
	LeaseEpoch     uint64    `json:"lease_epoch"`
	ResourceEpoch  uint64    `json:"resource_epoch,omitempty"`
	LeaseToken     string    `json:"lease_token"`
	ReservedAt     time.Time `json:"reserved_at"`
	LeaseExpiresAt time.Time `json:"lease_expires_at"`
}

// Reservation pairs a reserved Job snapshot with its fenced AttemptReceipt.
type Reservation struct {
	Job     Job            `json:"job"`
	Receipt AttemptReceipt `json:"receipt"`
}

// AckResult reports the outcome of acknowledging a reserved job attempt.
type AckResult struct {
	Job                    Job  `json:"job"`
	AlreadyCompleted       bool `json:"already_completed,omitempty"`
	CompletedDespiteCancel bool `json:"completed_despite_cancel,omitempty"`
}

// NackOptions configures how Nack handles a failed or abandoned job reservation.
type NackOptions struct {
	Reason       string        `json:"reason,omitempty"`
	Permanent    bool          `json:"permanent,omitempty"`
	RetryDelay   time.Duration `json:"retry_delay,omitempty"`
	DeferAttempt bool          `json:"defer_attempt,omitempty"`
	Uncertain    bool          `json:"uncertain,omitempty"`
}

// Reserve atomically claims the highest-priority due pending job across the specified named queues
// (or any non-paused queue when queues is empty) and grants a visibility lease represented by Reservation.Receipt.
// It returns (Reservation{}, false, nil) if no eligible job is ready.
func (q *Queue) Reserve(ctx context.Context, queues ...string) (Reservation, bool, error) {
	items, err := q.ReserveBatch(ctx, 1, queues...)
	if err != nil || len(items) == 0 {
		return Reservation{}, false, err
	}
	return items[0], true, nil
}

// ReserveBatch atomically reserves up to maxItems ready jobs (capped by Options.MaxPrefetch).
func (q *Queue) ReserveBatch(ctx context.Context, maxItems int, queues ...string) ([]Reservation, error) {
	if q.broker != nil {
		return q.reserveBatchViaBroker(ctx, maxItems, queues...)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if maxItems <= 0 {
		maxItems = 1
	}
	now := time.Now().UTC()

	var allowed map[string]bool
	if len(queues) > 0 {
		allowed = make(map[string]bool, len(queues))
		for _, qn := range queues {
			if trimmed := strings.TrimSpace(qn); trimmed != "" {
				allowed[trimmed] = true
			}
		}
	}

	tLock := time.Now()
	q.mu.Lock()
	if q.closed {
		q.mu.Unlock()
		return nil, ErrQueueClosed
	}
	if q.maxPrefetch > 0 && maxItems > q.maxPrefetch {
		maxItems = q.maxPrefetch
	}

	sweptMutated, sweepCancels := q.sweepExpiredLeasesAndPendingLocked(now)

	type claimUndo struct {
		job               *Job
		preSnapshot       Job
		resourceScope     string
		prevResourceEpoch uint64
		rateUndo          queueRateUndo
		hadRate           bool
	}
	var (
		undolist     []claimUndo
		reservations []Reservation
		persistJobs  = append([]*Job(nil), sweptMutated...)
	)

	rateNow := q.rateClockNowLocked()
	for len(reservations) < maxItems {
		claimed := q.selectCandidateJobLocked(now, allowed)
		if claimed == nil {
			break
		}
		rUndo, hadR := q.consumeQueueRateTokenLocked(claimed.Queue, rateNow)
		undo := claimUndo{
			job:         claimed,
			preSnapshot: claimed.Clone(),
			rateUndo:    rUndo,
			hadRate:     hadR,
		}
		claimed.Status = StatusRunning
		claimed.Attempts++
		claimed.LeaseEpoch++
		if claimed.ResourceKey != "" {
			undo.resourceScope = resourceScopeKey(claimed.TenantID, claimed.ResourceKey)
			undo.prevResourceEpoch = q.resourceEpochs[undo.resourceScope]
			q.resourceEpochs[undo.resourceScope]++
			claimed.ResourceEpoch = q.resourceEpochs[undo.resourceScope]
		}
		claimed.LeaseToken = newLeaseToken()
		leaseDur := claimed.LeaseDuration
		if leaseDur <= 0 {
			leaseDur = q.leaseDuration
		}
		if leaseDur <= 0 {
			leaseDur = 30 * time.Second
		}
		claimed.LeaseDuration = leaseDur
		claimed.LeaseExpiresAt = now.Add(leaseDur)
		claimed.UpdatedAt = now
		claimed.HeartbeatAt = now
		q.syncJobIndexesLocked(claimed)
		q.appendJobEventLocked(claimed, "job.reserved", fmt.Sprintf("Job reserved (attempt %d, lease epoch %d)", claimed.Attempts, claimed.LeaseEpoch), "", claimed.Progress, map[string]string{
			"attempt":          strconv.Itoa(claimed.Attempts),
			"lease_epoch":      strconv.FormatUint(claimed.LeaseEpoch, 10),
			"lease_expires_at": claimed.LeaseExpiresAt.Format(time.RFC3339Nano),
		})
		undolist = append(undolist, undo)
		persistJobs = append(persistJobs, claimed)
		snap := claimed.Clone()
		reservations = append(reservations, Reservation{
			Job: snap,
			Receipt: AttemptReceipt{
				JobID:          snap.ID,
				Queue:          snap.Queue,
				Attempt:        snap.Attempts,
				LeaseEpoch:     snap.LeaseEpoch,
				ResourceEpoch:  snap.ResourceEpoch,
				LeaseToken:     snap.LeaseToken,
				ReservedAt:     now,
				LeaseExpiresAt: snap.LeaseExpiresAt,
			},
		})
	}

	if len(persistJobs) == 0 {
		q.statsMutexHoldNanos.Add(time.Since(tLock).Nanoseconds())
		q.mu.Unlock()
		return nil, nil
	}

	ticket, prepErr := q.preparePersistJobsLocked(persistJobs...)
	if prepErr != nil {
		for i := len(undolist) - 1; i >= 0; i-- {
			u := undolist[i]
			*u.job = u.preSnapshot
			q.restoreQueueRateTokenLocked(u.preSnapshot.Queue, u.rateUndo, u.hadRate)
			if u.resourceScope != "" {
				if u.prevResourceEpoch == 0 {
					delete(q.resourceEpochs, u.resourceScope)
				} else {
					q.resourceEpochs[u.resourceScope] = u.prevResourceEpoch
				}
			}
			q.syncJobIndexesLocked(u.job)
		}
		q.statsMutexHoldNanos.Add(time.Since(tLock).Nanoseconds())
		q.mu.Unlock()
		return nil, prepErr
	}
	q.statsMutexHoldNanos.Add(time.Since(tLock).Nanoseconds())
	q.mu.Unlock()

	for _, cfn := range sweepCancels {
		cfn(ErrLeaseLost)
	}

	if commitErr := q.commitPersistTicket(ticket); commitErr != nil {
		q.mu.Lock()
		for i := len(undolist) - 1; i >= 0; i-- {
			u := undolist[i]
			if cur, ok := q.jobs[u.preSnapshot.ID]; ok && cur.LeaseEpoch == u.preSnapshot.LeaseEpoch+1 {
				*cur = u.preSnapshot
				q.restoreQueueRateTokenLocked(u.preSnapshot.Queue, u.rateUndo, u.hadRate)
				if u.resourceScope != "" {
					if u.prevResourceEpoch == 0 {
						delete(q.resourceEpochs, u.resourceScope)
					} else {
						q.resourceEpochs[u.resourceScope] = u.prevResourceEpoch
					}
				}
				q.syncJobIndexesLocked(cur)
			}
		}
		q.mu.Unlock()
		return nil, commitErr
	}

	return reservations, nil
}

// RenewLease extends the visibility lease for the active attempt identified by receipt.
// It returns ErrLeaseLost if the lease already expired or was superseded, or ErrJobCancelled if
// cooperative cancellation has been requested for the job.
func (q *Queue) RenewLease(ctx context.Context, receipt AttemptReceipt, extension time.Duration) (AttemptReceipt, error) {
	if err := ctx.Err(); err != nil {
		return AttemptReceipt{}, err
	}
	if q.broker != nil {
		return q.broker.RenewLease(ctx, receipt, extension)
	}
	if receipt.JobID == "" || receipt.LeaseEpoch == 0 || receipt.LeaseToken == "" {
		return AttemptReceipt{}, ErrLeaseLost
	}
	now := time.Now().UTC()

	tLock := time.Now()
	q.mu.Lock()
	j, ok := q.jobs[receipt.JobID]
	if !ok {
		q.statsMutexHoldNanos.Add(time.Since(tLock).Nanoseconds())
		q.mu.Unlock()
		return AttemptReceipt{}, ErrJobNotFound
	}
	if !j.LeaseExpiresAt.IsZero() && !now.Before(j.LeaseExpiresAt) {
		q.statsMutexHoldNanos.Add(time.Since(tLock).Nanoseconds())
		q.mu.Unlock()
		return AttemptReceipt{}, ErrLeaseLost
	}
	if err := q.verifyJobLeaseLocked(j, receipt.LeaseEpoch, receipt.LeaseToken); err != nil {
		q.statsMutexHoldNanos.Add(time.Since(tLock).Nanoseconds())
		q.mu.Unlock()
		return AttemptReceipt{}, err
	}
	if extension <= 0 {
		extension = j.LeaseDuration
		if extension <= 0 {
			extension = q.leaseDuration
		}
	}
	prevSnapshot := j.Clone()
	j.HeartbeatAt = now
	j.UpdatedAt = now
	j.LeaseExpiresAt = now.Add(extension)
	updatedReceipt := receipt
	updatedReceipt.LeaseExpiresAt = j.LeaseExpiresAt

	ticket, prepErr := q.preparePersistJobsLocked(j)
	if prepErr != nil {
		*j = prevSnapshot
		q.statsMutexHoldNanos.Add(time.Since(tLock).Nanoseconds())
		q.mu.Unlock()
		return AttemptReceipt{}, prepErr
	}
	q.statsMutexHoldNanos.Add(time.Since(tLock).Nanoseconds())
	q.mu.Unlock()
	if err := q.commitPersistTicket(ticket); err != nil {
		q.mu.Lock()
		if cur, exists := q.jobs[receipt.JobID]; exists && cur.LeaseEpoch == receipt.LeaseEpoch {
			*cur = prevSnapshot
		}
		q.mu.Unlock()
		return AttemptReceipt{}, err
	}
	return updatedReceipt, nil
}

// RenewLeaseInHandler extends the active job's visibility lease from inside a registered HandlerFunc.
func RenewLeaseInHandler(ctx context.Context, extension time.Duration) (time.Time, error) {
	h, ok := ctx.Value(jobContextKey{}).(activeJobHandle)
	if !ok || h.queue == nil {
		return time.Time{}, errors.New("queue: RenewLeaseInHandler called outside an active job handler context")
	}
	rec, err := h.queue.RenewLease(ctx, AttemptReceipt{
		JobID:         h.jobID,
		LeaseEpoch:    h.leaseEpoch,
		ResourceEpoch: h.resourceEpoch,
		LeaseToken:    h.leaseToken,
	}, extension)
	if err != nil {
		return time.Time{}, err
	}
	return rec.LeaseExpiresAt, nil
}

// Ack durably acknowledges completion of the reserved attempt identified by receipt.
// Repeated Ack calls for the same LeaseEpoch that already completed are idempotent and return
// AckResult{AlreadyCompleted: true}. Stale receipts whose lease expired or moved to a newer
// LeaseEpoch are rejected with ErrLeaseLost.
func (q *Queue) Ack(ctx context.Context, receipt AttemptReceipt) (AckResult, error) {
	if err := ctx.Err(); err != nil {
		return AckResult{}, err
	}
	if q.broker != nil {
		return q.broker.Ack(ctx, receipt)
	}
	if receipt.JobID == "" || receipt.LeaseEpoch == 0 || receipt.LeaseToken == "" {
		return AckResult{}, ErrLeaseLost
	}
	now := time.Now().UTC()

	tLock := time.Now()
	q.mu.Lock()
	j, ok := q.jobs[receipt.JobID]
	if !ok {
		q.statsMutexHoldNanos.Add(time.Since(tLock).Nanoseconds())
		q.mu.Unlock()
		return AckResult{}, ErrJobNotFound
	}
	// Idempotent duplicate Ack of the exact same attempt epoch that already completed.
	if j.Status == StatusCompleted && j.LeaseEpoch == receipt.LeaseEpoch {
		cloned := j.Clone()
		q.statsMutexHoldNanos.Add(time.Since(tLock).Nanoseconds())
		q.mu.Unlock()
		return AckResult{Job: cloned, AlreadyCompleted: true}, nil
	}
	if j.LeaseEpoch != receipt.LeaseEpoch || j.LeaseToken == "" || j.LeaseToken != receipt.LeaseToken {
		q.statsMutexHoldNanos.Add(time.Since(tLock).Nanoseconds())
		q.mu.Unlock()
		return AckResult{}, ErrLeaseLost
	}
	if !j.LeaseExpiresAt.IsZero() && !now.Before(j.LeaseExpiresAt) {
		q.statsMutexHoldNanos.Add(time.Since(tLock).Nanoseconds())
		q.mu.Unlock()
		return AckResult{}, ErrLeaseLost
	}
	if j.Status != StatusRunning && j.Status != StatusCancelling {
		q.statsMutexHoldNanos.Add(time.Since(tLock).Nanoseconds())
		q.mu.Unlock()
		return AckResult{}, ErrLeaseLost
	}
	if hasInFlightExternalEffect(j.Effects) {
		q.statsMutexHoldNanos.Add(time.Since(tLock).Nanoseconds())
		q.mu.Unlock()
		return AckResult{}, fmt.Errorf("%w: cannot Ack job %s while an external effect is still EffectInFlight", ErrUncertainOutcome, j.ID)
	}

	prevSnapshot := j.Clone()
	wasCancelling := j.Status == StatusCancelling
	j.Status = StatusCompleted
	j.Progress = 100
	j.LastError = ""
	j.CompletedAt = now
	j.UpdatedAt = now
	j.CancelAcknowledged = false
	j.LeaseToken = ""
	j.LeaseExpiresAt = time.Time{}
	q.recordAttemptHistoryLocked(j, j.Attempts, receipt.LeaseEpoch, receipt.ReservedAt, now, "completed", "")
	q.syncJobIndexesLocked(j)
	if wasCancelling {
		q.appendJobEventLocked(j, "job.completed_despite_cancel_request", "Job acknowledged before cancellation took effect", "", 100, map[string]string{
			"cancel_reason": j.CancelReason,
		})
	}
	q.appendJobEventLocked(j, "job.completed", "Job completed via Ack", "", 100, nil)

	var (
		nextChainStep    *Job
		chainCancels     []context.CancelCauseFunc
		chainCompletedID string
		batchCallbackFn  func()
		mutatedJobs      = []*Job{j}
	)
	if len(j.ChainSteps) > 0 {
		next := j.ChainSteps[0].Clone()
		next.ChainID = j.ChainID
		if len(j.ChainSteps) > 1 {
			next.ChainSteps = j.ChainSteps[1:]
		} else {
			next.ChainSteps = nil
		}
		j.ChainSteps = nil
		enqStep, _, cc, err := q.enqueuePrepareLocked(ctx, next, false)
		if err == nil {
			nextChainStep = &enqStep
			chainCancels = cc
			if nj := q.jobs[enqStep.ID]; nj != nil {
				mutatedJobs = append(mutatedJobs, nj)
			}
		}
	} else if j.ChainID != "" {
		chainCompletedID = j.ChainID
	}
	if j.BatchID != "" {
		batchCallbackFn = q.recordBatchJobOutcomeLocked(ctx, j.BatchID, j.Clone(), true)
	}
	depMut, depPriors := q.resolveDependentsWithPriorsLocked(j, now)
	if len(depMut) > 0 {
		mutatedJobs = append(mutatedJobs, depMut...)
	}

	ticket, prepErr := q.preparePersistJobsLocked(mutatedJobs...)
	if prepErr != nil {
		*j = prevSnapshot
		q.syncJobIndexesLocked(j)
		q.restorePriorSnapshotsLocked(depPriors)
		q.statsMutexHoldNanos.Add(time.Since(tLock).Nanoseconds())
		q.mu.Unlock()
		return AckResult{}, prepErr
	}
	cloned := j.Clone()
	q.statsMutexHoldNanos.Add(time.Since(tLock).Nanoseconds())
	q.mu.Unlock()

	if err := q.commitPersistTicket(ticket); err != nil {
		if !errors.Is(err, ErrStorageSyncAmbiguous) && !q.storageAmbiguous.Load() {
			q.mu.Lock()
			if cur, exists := q.jobs[receipt.JobID]; exists && cur.LeaseEpoch == receipt.LeaseEpoch {
				*cur = prevSnapshot
				q.syncJobIndexesLocked(cur)
			}
			q.restorePriorSnapshotsLocked(depPriors)
			q.mu.Unlock()
		}
		return AckResult{}, err
	}
	q.totalProcessed.Add(1)
	for _, cancelFn := range chainCancels {
		cancelFn(ErrJobCancelled)
	}
	select {
	case q.wakeCh <- struct{}{}:
	default:
	}
	if q.hasObserver.Load() {
		q.emitEvent(ctx, "queue.job.completed", map[string]any{
			"job_id":   cloned.ID,
			"job_type": cloned.Type,
			"queue":    cloned.Queue,
			"attempts": cloned.Attempts,
		})
	}
	if nextChainStep != nil {
		q.emitEvent(ctx, "queue.job.enqueued", map[string]any{
			"job_id":   nextChainStep.ID,
			"job_type": nextChainStep.Type,
			"chain_id": nextChainStep.ChainID,
		})
	}
	if chainCompletedID != "" {
		q.emitEvent(ctx, "queue.chain.completed", map[string]any{"chain_id": chainCompletedID})
	}
	if batchCallbackFn != nil {
		batchCallbackFn()
	}
	return AckResult{
		Job:                    cloned,
		CompletedDespiteCancel: wasCancelling,
	}, nil
}

// Nack reports negative acknowledgement (failure, retryable deferral, cancellation acknowledgement,
// or uncertain external outcome) for the reserved attempt identified by receipt.
// Stale receipts whose lease expired or moved to a newer LeaseEpoch are rejected with ErrLeaseLost.
func (q *Queue) Nack(ctx context.Context, receipt AttemptReceipt, opts NackOptions) (Job, error) {
	if err := ctx.Err(); err != nil {
		return Job{}, err
	}
	if q.broker != nil {
		return q.broker.Nack(ctx, receipt, opts)
	}
	if receipt.JobID == "" || receipt.LeaseEpoch == 0 || receipt.LeaseToken == "" {
		return Job{}, ErrLeaseLost
	}
	now := time.Now().UTC()
	reason := strings.TrimSpace(opts.Reason)
	if reason == "" {
		reason = "negative acknowledgement by worker"
	}

	tLock := time.Now()
	q.mu.Lock()
	j, ok := q.jobs[receipt.JobID]
	if !ok {
		q.statsMutexHoldNanos.Add(time.Since(tLock).Nanoseconds())
		q.mu.Unlock()
		return Job{}, ErrJobNotFound
	}
	if j.LeaseEpoch != receipt.LeaseEpoch || j.LeaseToken == "" || j.LeaseToken != receipt.LeaseToken {
		q.statsMutexHoldNanos.Add(time.Since(tLock).Nanoseconds())
		q.mu.Unlock()
		return Job{}, ErrLeaseLost
	}
	if !j.LeaseExpiresAt.IsZero() && !now.Before(j.LeaseExpiresAt) {
		q.statsMutexHoldNanos.Add(time.Since(tLock).Nanoseconds())
		q.mu.Unlock()
		return Job{}, ErrLeaseLost
	}
	if j.Status != StatusRunning && j.Status != StatusCancelling {
		q.statsMutexHoldNanos.Add(time.Since(tLock).Nanoseconds())
		q.mu.Unlock()
		return Job{}, ErrLeaseLost
	}

	prevSnapshot := j.Clone()
	j.UpdatedAt = now
	j.LeaseToken = ""
	j.LeaseExpiresAt = time.Time{}

	var (
		outcomeEvent    string
		chainFailedID   string
		batchCallbackFn func()
		retriedDelta    int64
		failedDelta     int64
		cancelledDelta  int64
		expiredDelta    int64
	)

	if opts.Uncertain || hasInFlightExternalEffect(j.Effects) {
		j.Status = StatusUncertain
		j.CancelAcknowledged = false
		j.LastError = reason
		q.recordAttemptHistoryLocked(j, j.Attempts, receipt.LeaseEpoch, receipt.ReservedAt, now, "uncertain", reason)
		q.syncJobIndexesLocked(j)
		q.appendJobEventLocked(j, "job.uncertain", reason, "", j.Progress, nil)
		outcomeEvent = "queue.job.uncertain"
	} else if j.Status == StatusCancelling {
		j.Status = StatusCancelled
		j.CancelledAt = now
		j.CancelAcknowledged = true
		if j.CancelRequestedAt.IsZero() {
			j.CancelRequestedAt = now
		}
		if j.CancelReason == "" {
			j.CancelReason = reason
		}
		cancelledDelta = 1
		q.recordAttemptHistoryLocked(j, j.Attempts, receipt.LeaseEpoch, receipt.ReservedAt, now, "cancelled", j.CancelReason)
		q.syncJobIndexesLocked(j)
		q.appendJobEventLocked(j, "job.cancelled", "Job cancellation acknowledged via Nack", "", j.Progress, map[string]string{
			"reason": j.CancelReason,
		})
		outcomeEvent = "queue.job.cancelled"
		if j.ChainID != "" {
			chainFailedID = j.ChainID
		}
		if j.BatchID != "" {
			batchCallbackFn = q.recordBatchJobOutcomeLocked(ctx, j.BatchID, j.Clone(), false)
		}
	} else if !j.ExpiresAt.IsZero() && !now.Before(j.ExpiresAt) {
		j.Status = StatusExpired
		j.ExpiredAt = now
		j.LastError = reason
		expiredDelta = 1
		q.recordAttemptHistoryLocked(j, j.Attempts, receipt.LeaseEpoch, receipt.ReservedAt, now, "expired", reason)
		q.syncJobIndexesLocked(j)
		q.appendJobEventLocked(j, "job.expired", "Job expired before retry could be scheduled: "+reason, "", j.Progress, nil)
		outcomeEvent = "queue.job.expired"
		if j.ChainID != "" {
			chainFailedID = j.ChainID
		}
		if j.BatchID != "" {
			batchCallbackFn = q.recordBatchJobOutcomeLocked(ctx, j.BatchID, j.Clone(), false)
		}
	} else if opts.DeferAttempt {
		if j.Attempts > 0 {
			j.Attempts--
		}
		j.Status = StatusPending
		j.LastError = reason
		delay := opts.RetryDelay
		if delay <= 0 {
			delay = q.retryBackoff
		}
		j.RunAt = now.Add(delay)
		retriedDelta = 1
		q.recordAttemptHistoryLocked(j, receipt.Attempt, receipt.LeaseEpoch, receipt.ReservedAt, now, "deferred", reason)
		q.syncJobIndexesLocked(j)
		q.appendJobEventLocked(j, "job.retried", reason, "", j.Progress, nil)
		outcomeEvent = "queue.job.retried"
	} else if !opts.Permanent && j.Attempts < j.MaxAttempts {
		j.Status = StatusPending
		j.LastError = reason
		delay := opts.RetryDelay
		if delay <= 0 {
			delay = q.computeBackoff(j.Attempts)
		}
		j.RunAt = now.Add(delay)
		retriedDelta = 1
		q.recordAttemptHistoryLocked(j, j.Attempts, receipt.LeaseEpoch, receipt.ReservedAt, now, "retried", reason)
		q.syncJobIndexesLocked(j)
		q.appendJobEventLocked(j, "job.retried", reason, "", j.Progress, nil)
		outcomeEvent = "queue.job.retried"
	} else {
		j.Status = StatusFailed
		j.LastError = reason
		failedDelta = 1
		q.recordAttemptHistoryLocked(j, j.Attempts, receipt.LeaseEpoch, receipt.ReservedAt, now, "failed", reason)
		q.syncJobIndexesLocked(j)
		q.appendJobEventLocked(j, "job.failed", reason, "", j.Progress, nil)
		outcomeEvent = "queue.job.failed"
		if j.ChainID != "" {
			chainFailedID = j.ChainID
		}
		if j.BatchID != "" {
			batchCallbackFn = q.recordBatchJobOutcomeLocked(ctx, j.BatchID, j.Clone(), false)
		}
	}

	nackPersist := []*Job{j}
	var depPriors []Job
	if isTerminalStatus(j.Status) {
		var depMut []*Job
		depMut, depPriors = q.resolveDependentsWithPriorsLocked(j, now)
		if len(depMut) > 0 {
			nackPersist = append(nackPersist, depMut...)
		}
	}

	ticket, prepErr := q.preparePersistJobsLocked(nackPersist...)
	if prepErr != nil {
		*j = prevSnapshot
		q.syncJobIndexesLocked(j)
		q.restorePriorSnapshotsLocked(depPriors)
		q.statsMutexHoldNanos.Add(time.Since(tLock).Nanoseconds())
		q.mu.Unlock()
		return Job{}, prepErr
	}
	cloned := j.Clone()
	q.statsMutexHoldNanos.Add(time.Since(tLock).Nanoseconds())
	q.mu.Unlock()

	if err := q.commitPersistTicket(ticket); err != nil {
		if !errors.Is(err, ErrStorageSyncAmbiguous) && !q.storageAmbiguous.Load() {
			q.mu.Lock()
			if cur, exists := q.jobs[receipt.JobID]; exists && cur.LeaseEpoch == receipt.LeaseEpoch {
				*cur = prevSnapshot
				q.syncJobIndexesLocked(cur)
			}
			q.restorePriorSnapshotsLocked(depPriors)
			q.mu.Unlock()
		}
		return Job{}, err
	}
	if retriedDelta > 0 {
		q.totalRetried.Add(retriedDelta)
	}
	if failedDelta > 0 {
		q.totalFailed.Add(failedDelta)
	}
	if cancelledDelta > 0 {
		q.totalCancelled.Add(cancelledDelta)
	}
	if expiredDelta > 0 {
		q.totalExpired.Add(expiredDelta)
	}

	select {
	case q.wakeCh <- struct{}{}:
	default:
	}
	if q.hasObserver.Load() && outcomeEvent != "" {
		q.emitEvent(ctx, outcomeEvent, map[string]any{
			"job_id":   cloned.ID,
			"job_type": cloned.Type,
			"queue":    cloned.Queue,
			"attempts": cloned.Attempts,
			"error":    reason,
		})
	}
	if chainFailedID != "" {
		q.emitEvent(ctx, "queue.chain.failed", map[string]any{"chain_id": chainFailedID})
	}
	if batchCallbackFn != nil {
		batchCallbackFn()
	}
	return cloned, nil
}

// ============================================================================
// Deliberate Replay (`ReplayJob`) with Traceable Lineage & Explicit Policies
// ============================================================================

// ReplayMode controls whether ReplayJob re-queues the existing terminal job in place or clones
// a new Job with ReplayedFromJobID pointing to the original job.
type ReplayMode string

const (
	ReplayInPlace     ReplayMode = "in_place"
	ReplayCloneNewJob ReplayMode = "clone_new_job"
)

// ReplayPayloadPolicy specifies whether ReplayJob keeps the original payload or replaces it.
type ReplayPayloadPolicy string

const (
	ReplayKeepPayload    ReplayPayloadPolicy = "keep_payload"
	ReplayReplacePayload ReplayPayloadPolicy = "replace_payload"
)

// ReplayDedupPolicy specifies how ReplayJob handles DedupKey and IdempotencyKey on replay.
type ReplayDedupPolicy string

const (
	ReplayKeepDedup             ReplayDedupPolicy = "keep_dedup"
	ReplayClearDedup            ReplayDedupPolicy = "clear_dedup"
	ReplayReplaceIdempotencyKey ReplayDedupPolicy = "replace_idempotency_key"
)

// ReplayBudgetPolicy specifies how ReplayJob adjusts the retry budget (`Attempts` / `MaxAttempts`).
type ReplayBudgetPolicy string

const (
	ReplayResetAttempts ReplayBudgetPolicy = "reset_attempts"
	ReplayAddAttempts   ReplayBudgetPolicy = "add_attempts"
)

// ReplayOptions requires explicit operator choices for mode, payload handling, deduplication handling,
// and retry budget when replaying a Failed, Cancelled, or Expired job.
type ReplayOptions struct {
	Mode              ReplayMode
	PayloadPolicy     ReplayPayloadPolicy
	ReplacementData   []byte
	ReplacementMap    map[string]string
	NewPayloadVersion *int
	DedupPolicy       ReplayDedupPolicy
	NewIdempotencyKey string
	BudgetPolicy      ReplayBudgetPolicy
	MaxAttempts       int
	NewExpiresAt      time.Time
	OperatorReason    string
}

// ReplayJob executes a deliberate, auditable replay of a terminal non-completed job (StatusFailed,
// StatusCancelled, or StatusExpired) while preserving prior AttemptHistory and tracking ReplayCount
// and ReplayedFromJobID.
func (q *Queue) ReplayJob(ctx context.Context, jobID string, opts ReplayOptions) (Job, error) {
	if err := ctx.Err(); err != nil {
		return Job{}, err
	}
	if opts.Mode != ReplayInPlace && opts.Mode != ReplayCloneNewJob {
		return Job{}, errors.New("queue: ReplayOptions.Mode must be explicitly set to ReplayInPlace or ReplayCloneNewJob")
	}
	if opts.PayloadPolicy != ReplayKeepPayload && opts.PayloadPolicy != ReplayReplacePayload {
		return Job{}, errors.New("queue: ReplayOptions.PayloadPolicy must be explicitly set to ReplayKeepPayload or ReplayReplacePayload")
	}
	if opts.DedupPolicy != ReplayKeepDedup && opts.DedupPolicy != ReplayClearDedup && opts.DedupPolicy != ReplayReplaceIdempotencyKey {
		return Job{}, errors.New("queue: ReplayOptions.DedupPolicy must be explicitly set to ReplayKeepDedup, ReplayClearDedup, or ReplayReplaceIdempotencyKey")
	}
	if opts.BudgetPolicy != ReplayResetAttempts && opts.BudgetPolicy != ReplayAddAttempts {
		return Job{}, errors.New("queue: ReplayOptions.BudgetPolicy must be explicitly set to ReplayResetAttempts or ReplayAddAttempts")
	}

	now := time.Now().UTC()
	q.mu.Lock()
	orig, ok := q.jobs[jobID]
	if !ok {
		q.mu.Unlock()
		return Job{}, ErrJobNotFound
	}
	if orig.Status != StatusFailed && orig.Status != StatusCancelled && orig.Status != StatusExpired {
		st := orig.Status
		q.mu.Unlock()
		return Job{}, fmt.Errorf("queue: job %q is in status %q (only failed, cancelled, or expired jobs can be replayed)", jobID, st)
	}

	if len(orig.AttemptHistory) == 0 && orig.Attempts > 0 {
		q.recordAttemptHistoryLocked(orig, orig.Attempts, orig.LeaseEpoch, orig.CreatedAt, orig.UpdatedAt, string(orig.Status), orig.LastError)
	}

	if opts.Mode == ReplayCloneNewJob {
		clone := orig.Clone()
		clone.ID = newJobID()
		clone.ReplayedFromJobID = orig.ID
		clone.ReplayCount = orig.ReplayCount + 1
		clone.Status = StatusPending
		clone.Progress = 0
		clone.ProgressMessage = ""
		clone.LastError = ""
		clone.LeaseToken = ""
		clone.LeaseExpiresAt = time.Time{}
		clone.CancelRequestedAt = time.Time{}
		clone.CancelledAt = time.Time{}
		clone.CancelReason = ""
		clone.CancelAcknowledged = false
		clone.CompletedAt = time.Time{}
		clone.ExpiredAt = time.Time{}
		clone.ExpiresAt = opts.NewExpiresAt
		clone.RunAt = now

		if opts.PayloadPolicy == ReplayReplacePayload {
			clone.Data = append([]byte(nil), opts.ReplacementData...)
			if opts.ReplacementMap != nil {
				clone.Payload = make(map[string]string, len(opts.ReplacementMap))
				for k, v := range opts.ReplacementMap {
					clone.Payload[k] = v
				}
			} else {
				clone.Payload = nil
			}
			if opts.NewPayloadVersion != nil {
				clone.PayloadVersion = *opts.NewPayloadVersion
			}
		}
		switch opts.DedupPolicy {
		case ReplayClearDedup:
			clone.DedupKey = ""
			clone.IdempotencyKey = ""
			clone.IdempotencyExpiresAt = time.Time{}
		case ReplayReplaceIdempotencyKey:
			clone.IdempotencyKey = strings.TrimSpace(opts.NewIdempotencyKey)
			clone.IdempotencyExpiresAt = time.Time{}
		case ReplayKeepDedup:
			// Note: keeping the same IdempotencyKey on a clone would hit the original job in idempotencyIndex
			// unless we rebind or clear the original index entry. Rebind the index to the new replayed clone.
			if clone.IdempotencyKey != "" {
				delete(q.idempotencyIndex, idempotencyScopeKey(orig.TenantID, orig.Queue, orig.IdempotencyKey))
			}
		}
		if opts.BudgetPolicy == ReplayResetAttempts {
			clone.Attempts = 0
			if opts.MaxAttempts > 0 {
				clone.MaxAttempts = opts.MaxAttempts
			}
		} else {
			add := opts.MaxAttempts
			if add <= 0 {
				add = q.defaultMaxRetries
			}
			clone.MaxAttempts = clone.Attempts + add
		}
		enqueued, err := q.enqueueLocked(ctx, clone)
		q.mu.Unlock()
		return enqueued, err
	}

	// ReplayInPlace
	prevSnapshot := orig.Clone()
	oldIdempKey := orig.IdempotencyKey
	if opts.PayloadPolicy == ReplayReplacePayload {
		orig.Data = append([]byte(nil), opts.ReplacementData...)
		if opts.ReplacementMap != nil {
			orig.Payload = make(map[string]string, len(opts.ReplacementMap))
			for k, v := range opts.ReplacementMap {
				orig.Payload[k] = v
			}
		} else {
			orig.Payload = nil
		}
		if opts.NewPayloadVersion != nil {
			orig.PayloadVersion = *opts.NewPayloadVersion
		}
		orig.PayloadFingerprint = computeJobPayloadFingerprint(orig)
	}
	switch opts.DedupPolicy {
	case ReplayClearDedup:
		if oldIdempKey != "" {
			delete(q.idempotencyIndex, idempotencyScopeKey(orig.TenantID, orig.Queue, oldIdempKey))
		}
		if orig.DedupKey != "" && q.dedupActive[dedupScopeKey(orig.TenantID, orig.DedupKey)] == orig.ID {
			delete(q.dedupActive, dedupScopeKey(orig.TenantID, orig.DedupKey))
		}
		orig.DedupKey = ""
		orig.IdempotencyKey = ""
		orig.IdempotencyExpiresAt = time.Time{}
	case ReplayReplaceIdempotencyKey:
		if oldIdempKey != "" {
			delete(q.idempotencyIndex, idempotencyScopeKey(orig.TenantID, orig.Queue, oldIdempKey))
		}
		orig.IdempotencyKey = strings.TrimSpace(opts.NewIdempotencyKey)
		if orig.IdempotencyKey != "" {
			win := orig.IdempotencyWindow
			if win <= 0 {
				win = q.defaultIdempotencyWindow
			}
			orig.IdempotencyExpiresAt = now.Add(win)
		}
	}
	if opts.BudgetPolicy == ReplayResetAttempts {
		orig.Attempts = 0
		if opts.MaxAttempts > 0 {
			orig.MaxAttempts = opts.MaxAttempts
		}
	} else {
		add := opts.MaxAttempts
		if add <= 0 {
			add = q.defaultMaxRetries
		}
		orig.MaxAttempts = orig.Attempts + add
	}
	orig.ReplayCount++
	orig.Status = StatusPending
	orig.LastError = ""
	orig.CancelRequestedAt = time.Time{}
	orig.CancelledAt = time.Time{}
	orig.CancelReason = ""
	orig.CancelAcknowledged = false
	orig.ExpiredAt = time.Time{}
	if !opts.NewExpiresAt.IsZero() {
		orig.ExpiresAt = opts.NewExpiresAt.UTC()
	} else if !orig.ExpiresAt.IsZero() && !now.Before(orig.ExpiresAt) {
		orig.ExpiresAt = time.Time{}
	}
	orig.RunAt = now
	orig.UpdatedAt = now
	orig.Seq = q.seq.Add(1)
	q.syncJobIndexesLocked(orig)
	q.appendJobEventLocked(orig, "job.replayed", "Job replayed in place", "", orig.Progress, map[string]string{
		"replay_count":    strconv.Itoa(orig.ReplayCount),
		"operator_reason": opts.OperatorReason,
	})
	ticket, prepErr := q.preparePersistJobsLocked(orig)
	if prepErr != nil {
		*orig = prevSnapshot
		q.syncJobIndexesLocked(orig)
		q.mu.Unlock()
		return Job{}, prepErr
	}
	cloned := orig.Clone()
	q.mu.Unlock()
	if err := q.commitPersistTicket(ticket); err != nil {
		return Job{}, err
	}
	select {
	case q.wakeCh <- struct{}{}:
	default:
	}
	return cloned, nil
}

// ============================================================================
// Bounded Terminal Retention (`PurgeTerminal`)
// ============================================================================

// RetentionPolicy configures bounded cleanup of terminal jobs (`StatusCompleted`, `StatusFailed`,
// `StatusCancelled`, `StatusExpired`). Note that `StatusUncertain` jobs are never purged automatically
// because they await explicit reconciliation.
type RetentionPolicy struct {
	CompletedOlderThan *time.Duration
	FailedOlderThan    *time.Duration
	CancelledOlderThan *time.Duration
	ExpiredOlderThan   *time.Duration
	// MaxTerminalJobs caps the total number of retained terminal jobs (oldest purged first).
	MaxTerminalJobs int
}

// PurgeReport summarizes how many terminal jobs of each status were removed by PurgeTerminal.
type PurgeReport struct {
	CompletedPurged int `json:"completed_purged"`
	FailedPurged    int `json:"failed_purged"`
	CancelledPurged int `json:"cancelled_purged"`
	ExpiredPurged   int `json:"expired_purged"`
	TotalPurged     int `json:"total_purged"`
}

// PurgeTerminal removes terminal jobs matching policy and persists a WAL purge record (or compacted snapshot).
func (q *Queue) PurgeTerminal(ctx context.Context, policy RetentionPolicy) (PurgeReport, error) {
	if err := ctx.Err(); err != nil {
		return PurgeReport{}, err
	}
	now := time.Now().UTC()
	var rep PurgeReport

	q.mu.Lock()
	var purgedIDs []string
	var remainingTerminalIDs []string

	shouldPurgeByAge := func(j *Job) bool {
		switch j.Status {
		case StatusCompleted:
			if policy.CompletedOlderThan == nil {
				return false
			}
			ts := j.CompletedAt
			if ts.IsZero() {
				ts = j.UpdatedAt
			}
			return *policy.CompletedOlderThan <= 0 || !ts.After(now.Add(-*policy.CompletedOlderThan))
		case StatusFailed:
			if policy.FailedOlderThan == nil {
				return false
			}
			return *policy.FailedOlderThan <= 0 || !j.UpdatedAt.After(now.Add(-*policy.FailedOlderThan))
		case StatusCancelled:
			if policy.CancelledOlderThan == nil {
				return false
			}
			ts := j.CancelledAt
			if ts.IsZero() {
				ts = j.UpdatedAt
			}
			return *policy.CancelledOlderThan <= 0 || !ts.After(now.Add(-*policy.CancelledOlderThan))
		case StatusExpired:
			if policy.ExpiredOlderThan == nil {
				return false
			}
			ts := j.ExpiredAt
			if ts.IsZero() {
				ts = j.UpdatedAt
			}
			return *policy.ExpiredOlderThan <= 0 || !ts.After(now.Add(-*policy.ExpiredOlderThan))
		default:
			return false
		}
	}

	purgeJobByID := func(id string) {
		j := q.jobs[id]
		if j == nil {
			return
		}
		switch j.Status {
		case StatusCompleted:
			rep.CompletedPurged++
		case StatusFailed:
			rep.FailedPurged++
		case StatusCancelled:
			rep.CancelledPurged++
		case StatusExpired:
			rep.ExpiredPurged++
		}
		rep.TotalPurged++
		if j.IdempotencyKey != "" {
			iKey := idempotencyScopeKey(j.TenantID, j.Queue, j.IdempotencyKey)
			if q.idempotencyIndex[iKey] == id {
				delete(q.idempotencyIndex, iKey)
			}
		}
		if j.DedupKey != "" && q.dedupActive[dedupScopeKey(j.TenantID, j.DedupKey)] == id {
			delete(q.dedupActive, dedupScopeKey(j.TenantID, j.DedupKey))
		}
		delete(q.jobs, id)
		delete(q.activeSet, id)
		delete(q.pendingSet, id)
		purgedIDs = append(purgedIDs, id)
	}

	for _, id := range q.order {
		j := q.jobs[id]
		if j == nil {
			continue
		}
		if shouldPurgeByAge(j) {
			purgeJobByID(id)
			continue
		}
		if j.Status == StatusCompleted || j.Status == StatusFailed || j.Status == StatusCancelled || j.Status == StatusExpired {
			remainingTerminalIDs = append(remainingTerminalIDs, id)
		}
	}

	if policy.MaxTerminalJobs > 0 && len(remainingTerminalIDs) > policy.MaxTerminalJobs {
		excess := len(remainingTerminalIDs) - policy.MaxTerminalJobs
		for i := 0; i < excess; i++ {
			purgeJobByID(remainingTerminalIDs[i])
		}
	}

	if rep.TotalPurged > 0 {
		keptOrder := make([]string, 0, len(q.jobs))
		for _, id := range q.order {
			if _, ok := q.jobs[id]; ok {
				keptOrder = append(keptOrder, id)
			}
		}
		q.order = keptOrder
	}

	var ticket persistTicket
	var prepErr error
	if rep.TotalPurged > 0 {
		ticket, prepErr = q.preparePersistPurgeLocked(purgedIDs)
	}
	q.mu.Unlock()
	if prepErr != nil {
		return rep, prepErr
	}
	if rep.TotalPurged > 0 {
		if err := q.commitPersistTicket(ticket); err != nil {
			return rep, err
		}
	}
	return rep, nil
}

// ============================================================================
// Crash-Safe Online Backup, Verification, Restore & Storage Health
// ============================================================================

// BackupManifest describes a verified snapshot backup created by Queue.Backup.
type BackupManifest struct {
	Path           string    `json:"path"`
	FormatVersion  int       `json:"format_version"`
	SnapshotWALSeq uint64    `json:"snapshot_wal_seq"`
	JobCount       int       `json:"job_count"`
	Bytes          int64     `json:"bytes"`
	CRC32          uint32    `json:"crc32"`
	CreatedAt      time.Time `json:"created_at"`
}

// StorageVerificationReport summarizes the structural and checksum verification of a WAL/snapshot file.
type StorageVerificationReport struct {
	Path               string `json:"path"`
	FormatVersion      int    `json:"format_version"`
	TotalFrames        int    `json:"total_frames"`
	SnapshotFrames     int    `json:"snapshot_frames"`
	UpsertFrames       int    `json:"upsert_frames"`
	PurgeFrames        int    `json:"purge_frames"`
	MaxWALSeq          uint64 `json:"max_wal_seq"`
	LiveJobs           int    `json:"live_jobs"`
	IncompleteTailSize int    `json:"incomplete_tail_size,omitempty"`
	Bytes              int64  `json:"bytes"`
}

// StorageHealth reports the operational health of the queue's persistence layer.
type StorageHealth struct {
	Mode                   string `json:"mode"` // "durable" or "volatile_memory"
	StoragePath            string `json:"storage_path,omitempty"`
	Healthy                bool   `json:"healthy"`
	AmbiguousSync          bool   `json:"ambiguous_sync"`
	Closed                 bool   `json:"closed"`
	StorageBytes           int64  `json:"storage_bytes"`
	MaxStorageBytes        int64  `json:"max_storage_bytes,omitempty"`
	WALRecordsSinceCompact int    `json:"wal_records_since_compact"`
}

// Health returns a structured StorageHealth report for operational readiness and liveness probes.
func (q *Queue) Health() StorageHealth {
	q.mu.Lock()
	mode := "volatile_memory"
	if q.storagePath != "" {
		mode = "durable"
	}
	h := StorageHealth{
		Mode:                   mode,
		StoragePath:            q.storagePath,
		Healthy:                !q.storageAmbiguous.Load() && !q.closed,
		AmbiguousSync:          q.storageAmbiguous.Load(),
		Closed:                 q.closed,
		MaxStorageBytes:        q.maxStorageBytes,
		WALRecordsSinceCompact: q.walRecordsSinceCompact,
	}
	path := q.storagePath
	q.mu.Unlock()
	if path != "" {
		if info, err := os.Stat(path); err == nil {
			h.StorageBytes = info.Size()
		}
	}
	return h
}

// Backup writes a crash-safe, CRC32-verified compacted snapshot of the queue's current durable state
// to destPath (via temp file write -> fsync -> atomic rename -> parent directory fsync) without blocking
// ongoing worker execution after the in-memory state snapshot is cloned.
func (q *Queue) Backup(ctx context.Context, destPath string) (BackupManifest, error) {
	if err := ctx.Err(); err != nil {
		return BackupManifest{}, err
	}
	destPath = strings.TrimSpace(destPath)
	if destPath == "" {
		return BackupManifest{}, errors.New("queue: destPath is required for Backup")
	}
	if q.storageAmbiguous.Load() {
		return BackupManifest{}, ErrStorageSyncAmbiguous
	}

	q.mu.Lock()
	if q.storagePath != "" && filepath.Clean(destPath) == filepath.Clean(q.storagePath) {
		q.mu.Unlock()
		return BackupManifest{}, errors.New("queue: Backup destPath must differ from active StoragePath")
	}
	q.walQueueMu.Lock()
	snapshotSeq := q.walNextSeq
	q.walQueueMu.Unlock()

	list := make([]*Job, 0, len(q.order))
	for _, id := range q.order {
		if j, ok := q.jobs[id]; ok && j != nil {
			cp := j.Clone()
			list = append(list, &cp)
		}
	}
	var epochsCopy map[string]uint64
	if len(q.resourceEpochs) > 0 {
		epochsCopy = make(map[string]uint64, len(q.resourceEpochs))
		for rk, ep := range q.resourceEpochs {
			epochsCopy[rk] = ep
		}
	}
	maxRecBytes := q.maxWALRecordBytes
	q.mu.Unlock()

	snapPayload := walSnapshotPayload{
		Version:        WALFormatVersion,
		SnapshotWALSeq: snapshotSeq,
		ResourceEpochs: epochsCopy,
		Jobs:           list,
	}
	dataBytes, err := json.Marshal(snapPayload)
	if err != nil {
		return BackupManifest{}, err
	}
	crc := crc32.ChecksumIEEE(dataBytes)
	rec := walRecord{
		Version: WALFormatVersion,
		Op:      "snapshot",
		Seq:     snapshotSeq,
		CRC:     crc,
		Data:    dataBytes,
	}
	lineBytes, err := json.Marshal(rec)
	if err != nil {
		return BackupManifest{}, err
	}
	lineBytes = append(lineBytes, '\n')
	if maxRecBytes > 0 && len(lineBytes) > maxRecBytes {
		return BackupManifest{}, fmt.Errorf("%w: backup snapshot size %d bytes exceeds MaxWALRecordBytes (%d)", ErrRecordTooLarge, len(lineBytes), maxRecBytes)
	}

	if err := os.MkdirAll(filepath.Dir(destPath), 0o755); err != nil {
		return BackupManifest{}, err
	}
	tmpPath := destPath + ".tmp"
	f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return BackupManifest{}, err
	}
	if _, err := f.Write(lineBytes); err != nil {
		_ = f.Close()
		_ = os.Remove(tmpPath)
		return BackupManifest{}, err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmpPath)
		return BackupManifest{}, err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return BackupManifest{}, err
	}
	if err := os.Rename(tmpPath, destPath); err != nil {
		_ = os.Remove(tmpPath)
		return BackupManifest{}, err
	}
	if dirFile, err := os.Open(filepath.Dir(destPath)); err == nil {
		_ = dirFile.Sync()
		_ = dirFile.Close()
	}

	return BackupManifest{
		Path:           destPath,
		FormatVersion:  WALFormatVersion,
		SnapshotWALSeq: snapshotSeq,
		JobCount:       len(list),
		Bytes:          int64(len(lineBytes)),
		CRC32:          crc,
		CreatedAt:      time.Now().UTC(),
	}, nil
}

// VerifyStorageFile validates every frame, version header, and IEEE CRC32 checksum in a storage
// or backup file without mutating the file. Any mid-log corruption or incomplete tail frame causes
// VerifyStorageFile to return an error wrapping ErrBackupCorrupt / ErrStorageCorrupt.
func VerifyStorageFile(path string, maxRecordBytes int) (StorageVerificationReport, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return StorageVerificationReport{}, errors.New("queue: path is required")
	}
	if maxRecordBytes <= 0 {
		maxRecordBytes = DefaultMaxWALRecordBytes
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return StorageVerificationReport{}, err
	}
	rep := StorageVerificationReport{
		Path:          path,
		FormatVersion: WALFormatVersion,
		Bytes:         int64(len(raw)),
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return rep, nil
	}
	if trimmed[0] == '[' {
		var list []*Job
		if err := json.Unmarshal(trimmed, &list); err != nil {
			return rep, fmt.Errorf("%w: %w: invalid legacy JSON snapshot: %v", ErrBackupCorrupt, ErrCorruptStorage, err)
		}
		rep.TotalFrames = 1
		rep.SnapshotFrames = 1
		rep.LiveJobs = len(list)
		return rep, nil
	}

	liveJobs := make(map[string]bool)
	reader := bufio.NewReaderSize(bytes.NewReader(raw), 64*1024)
	lineNo := 0
	for {
		lineNo++
		line, readErr := reader.ReadSlice('\n')
		if errors.Is(readErr, bufio.ErrBufferFull) {
			var fullLine bytes.Buffer
			fullLine.Write(line)
			for errors.Is(readErr, bufio.ErrBufferFull) {
				if fullLine.Len() > maxRecordBytes {
					return rep, fmt.Errorf("%w: %w: WAL record at line %d exceeds maxRecordBytes (%d)", ErrBackupCorrupt, ErrRecordTooLarge, lineNo, maxRecordBytes)
				}
				line, readErr = reader.ReadSlice('\n')
				fullLine.Write(line)
			}
			line = fullLine.Bytes()
		}
		if len(line) > maxRecordBytes {
			return rep, fmt.Errorf("%w: %w: WAL record at line %d (%d bytes) exceeds maxRecordBytes (%d)", ErrBackupCorrupt, ErrRecordTooLarge, lineNo, len(line), maxRecordBytes)
		}
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			return rep, readErr
		}
		if len(line) > 0 && line[len(line)-1] != '\n' {
			rep.IncompleteTailSize = len(line)
			return rep, fmt.Errorf("%w: %w: incomplete trailing WAL frame at line %d (%d bytes without newline)", ErrBackupCorrupt, ErrCorruptStorage, lineNo, len(line))
		}
		clean := bytes.TrimSpace(line)
		if len(clean) == 0 {
			if errors.Is(readErr, io.EOF) {
				break
			}
			continue
		}
		var rec walRecord
		if err := json.Unmarshal(clean, &rec); err != nil {
			return rep, fmt.Errorf("%w: %w: invalid WAL JSON at line %d: %v", ErrBackupCorrupt, ErrCorruptStorage, lineNo, err)
		}
		if rec.Version != WALFormatVersion {
			return rep, fmt.Errorf("%w: %w: unsupported WAL version %d at line %d", ErrBackupCorrupt, ErrCorruptStorage, rec.Version, lineNo)
		}
		if crc32.ChecksumIEEE(rec.Data) != rec.CRC {
			return rep, fmt.Errorf("%w: %w: WAL CRC32 mismatch at line %d", ErrBackupCorrupt, ErrCorruptStorage, lineNo)
		}
		rep.TotalFrames++
		if rec.Seq > rep.MaxWALSeq {
			rep.MaxWALSeq = rec.Seq
		}
		switch rec.Op {
		case "snapshot":
			var snap walSnapshotPayload
			if err := json.Unmarshal(rec.Data, &snap); err != nil {
				return rep, fmt.Errorf("%w: %w: invalid snapshot payload at line %d: %v", ErrBackupCorrupt, ErrCorruptStorage, lineNo, err)
			}
			rep.SnapshotFrames++
			liveJobs = make(map[string]bool, len(snap.Jobs))
			for _, j := range snap.Jobs {
				if j != nil && j.ID != "" {
					liveJobs[j.ID] = true
				}
			}
		case "upsert":
			var j Job
			if err := json.Unmarshal(rec.Data, &j); err != nil || j.ID == "" {
				return rep, fmt.Errorf("%w: %w: invalid upsert payload at line %d", ErrBackupCorrupt, ErrCorruptStorage, lineNo)
			}
			rep.UpsertFrames++
			liveJobs[j.ID] = true
		case "purge":
			var ids []string
			if err := json.Unmarshal(rec.Data, &ids); err != nil {
				return rep, fmt.Errorf("%w: %w: invalid purge payload at line %d", ErrBackupCorrupt, ErrCorruptStorage, lineNo)
			}
			rep.PurgeFrames++
			for _, id := range ids {
				delete(liveJobs, id)
			}
		default:
			return rep, fmt.Errorf("%w: %w: unknown WAL op %q at line %d", ErrBackupCorrupt, ErrCorruptStorage, rec.Op, lineNo)
		}
		if errors.Is(readErr, io.EOF) {
			break
		}
	}
	rep.LiveJobs = len(liveJobs)
	return rep, nil
}

// RestoreBackup verifies backupPath via VerifyStorageFile, acquires the advisory single-writer lock on
// targetStoragePath (failing with ErrStorageLocked if an active Queue writer owns targetStoragePath),
// and atomically installs the verified backup at targetStoragePath (write temp -> fsync -> rename -> dir fsync).
func RestoreBackup(ctx context.Context, backupPath, targetStoragePath string) (StorageVerificationReport, error) {
	if err := ctx.Err(); err != nil {
		return StorageVerificationReport{}, err
	}
	backupPath = strings.TrimSpace(backupPath)
	targetStoragePath = strings.TrimSpace(targetStoragePath)
	if backupPath == "" || targetStoragePath == "" {
		return StorageVerificationReport{}, errors.New("queue: backupPath and targetStoragePath are required")
	}
	rep, err := VerifyStorageFile(backupPath, DefaultMaxWALRecordBytes)
	if err != nil {
		return rep, err
	}
	raw, err := os.ReadFile(backupPath)
	if err != nil {
		return rep, err
	}

	if err := os.MkdirAll(filepath.Dir(targetStoragePath), 0o755); err != nil {
		return rep, err
	}
	// Acquire the single-writer lock on targetStoragePath to ensure no active Queue owns the target store.
	holder := &Queue{storagePath: targetStoragePath}
	if err := holder.acquireStorageLock(); err != nil {
		return rep, err
	}
	defer holder.releaseStorageLock()

	tmpPath := targetStoragePath + ".restore.tmp"
	f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return rep, err
	}
	if _, err := f.Write(raw); err != nil {
		_ = f.Close()
		_ = os.Remove(tmpPath)
		return rep, err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmpPath)
		return rep, err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return rep, err
	}
	if err := os.Rename(tmpPath, targetStoragePath); err != nil {
		_ = os.Remove(tmpPath)
		return rep, err
	}
	if dirFile, err := os.Open(filepath.Dir(targetStoragePath)); err == nil {
		_ = dirFile.Sync()
		_ = dirFile.Close()
	}
	return rep, nil
}
