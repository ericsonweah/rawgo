package queue

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	defaultBrokerJobRetentionTTL = 7 * 24 * time.Hour
	maxDistributedBrokerRetries  = 32
)

// ============================================================================
// 1. DistributedBroker Contract & Seamless Queue Delegation
// ============================================================================

// DistributedBroker enables multiple Queue instances across separate OS processes
// or hosts to share durable job submission, priority pull-based reservation, fenced
// visibility leases, retry backoff, dead-lettering, and crashed-worker recovery
// without local file locks.
type DistributedBroker interface {
	Enqueue(ctx context.Context, job Job) (Job, error)
	Reserve(ctx context.Context, queues []string, leaseDuration time.Duration) (Reservation, bool, error)
	RenewLease(ctx context.Context, receipt AttemptReceipt, extension time.Duration) (AttemptReceipt, error)
	VerifyLease(ctx context.Context, jobID string, leaseEpoch uint64, leaseToken string) error
	Ack(ctx context.Context, receipt AttemptReceipt) (AckResult, error)
	Nack(ctx context.Context, receipt AttemptReceipt, opts NackOptions) (Job, error)
	GetJob(ctx context.Context, jobID string) (Job, bool, error)
	ListJobs(ctx context.Context, statusFilter JobStatus) ([]Job, error)
	ReplayJob(ctx context.Context, jobID string) (Job, error)
	BrokerStats(ctx context.Context) (QueueStats, error)
}

func computeDistributedJobFingerprint(j *Job) string {
	h := sha256.New()
	_, _ = h.Write([]byte(j.Type))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(strconv.Itoa(j.PayloadVersion)))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write(j.Data)
	_, _ = h.Write([]byte{0})
	if len(j.Payload) > 0 {
		keys := make([]string, 0, len(j.Payload))
		for k := range j.Payload {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			_, _ = h.Write([]byte(k))
			_, _ = h.Write([]byte{'='})
			_, _ = h.Write([]byte(j.Payload[k]))
			_, _ = h.Write([]byte{0})
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}

func (q *Queue) nonPausedAllowedQueues(explicit []string) ([]string, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed {
		return nil, false
	}
	if len(explicit) > 0 {
		out := make([]string, 0, len(explicit))
		for _, qn := range explicit {
			trimmed := strings.TrimSpace(qn)
			if trimmed != "" && !q.paused[trimmed] {
				out = append(out, trimmed)
			}
		}
		if len(out) == 0 {
			return nil, false
		}
		return out, true
	}
	return nil, true
}

func (q *Queue) isQueuePaused(name string) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	if strings.TrimSpace(name) == "" {
		name = "default"
	}
	return q.paused[strings.TrimSpace(name)]
}

func (q *Queue) enqueueViaBroker(ctx context.Context, job Job) (Job, error) {
	q.mu.Lock()
	closed := q.closed
	defaultRetries := q.defaultMaxRetries
	defaultIdemWin := q.defaultIdempotencyWindow
	q.mu.Unlock()
	if closed {
		return Job{}, ErrQueueClosed
	}

	job.Type = strings.TrimSpace(job.Type)
	if job.Type == "" {
		return Job{}, errors.New("queue: job Type is required")
	}
	job.Queue = strings.TrimSpace(job.Queue)
	if job.Queue == "" {
		job.Queue = "default"
	}
	if job.MaxAttempts <= 0 {
		job.MaxAttempts = defaultRetries
	}
	if job.IdempotencyKey != "" && job.IdempotencyWindow <= 0 {
		job.IdempotencyWindow = defaultIdemWin
	}

	stored, err := q.broker.Enqueue(ctx, job)
	if err != nil {
		return Job{}, err
	}
	select {
	case q.wakeCh <- struct{}{}:
	default:
	}
	if q.hasObserver.Load() {
		q.emitEvent(ctx, "queue.job.enqueued", map[string]any{
			"job_id":          stored.ID,
			"job_type":        stored.Type,
			"queue":           stored.Queue,
			"priority":        stored.Priority,
			"idempotency_key": stored.IdempotencyKey,
		})
	}
	return stored, nil
}

func (q *Queue) reserveBatchViaBroker(ctx context.Context, maxItems int, queues ...string) ([]Reservation, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	allowed, ok := q.nonPausedAllowedQueues(queues)
	if !ok {
		return nil, ErrQueueClosed
	}
	if maxItems <= 0 {
		maxItems = 1
	}
	q.mu.Lock()
	if q.maxPrefetch > 0 && maxItems > q.maxPrefetch {
		maxItems = q.maxPrefetch
	}
	leaseDur := q.leaseDuration
	q.mu.Unlock()

	var out []Reservation
	for len(out) < maxItems {
		res, claimed, err := q.broker.Reserve(ctx, allowed, leaseDur)
		if err != nil {
			return out, err
		}
		if !claimed {
			break
		}
		if len(allowed) == 0 && q.isQueuePaused(res.Job.Queue) {
			_, _ = q.broker.Nack(ctx, res.Receipt, NackOptions{
				Reason:       "queue paused locally",
				RetryDelay:   50 * time.Millisecond,
				DeferAttempt: true,
			})
			break
		}
		out = append(out, res)
	}
	return out, nil
}

func (q *Queue) processNextViaBroker(ctx context.Context, queues ...string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	allowed, ok := q.nonPausedAllowedQueues(queues)
	if !ok {
		return false, nil
	}
	q.mu.Lock()
	if q.maxInFlight > 0 && int(q.inFlightHandlers.Load()) >= q.maxInFlight {
		q.mu.Unlock()
		return false, nil
	}
	leaseDur := q.leaseDuration
	q.mu.Unlock()

	res, claimed, err := q.broker.Reserve(ctx, allowed, leaseDur)
	if err != nil || !claimed {
		return false, err
	}
	jobSnapshot := res.Job
	receipt := res.Receipt

	if len(allowed) == 0 && q.isQueuePaused(jobSnapshot.Queue) {
		_, _ = q.broker.Nack(ctx, receipt, NackOptions{
			Reason:       "queue paused locally",
			RetryDelay:   50 * time.Millisecond,
			DeferAttempt: true,
		})
		return false, nil
	}

	q.mu.Lock()
	baseHandler := q.handlers[jobSnapshot.Type]
	schemaAllowed := q.isSchemaVersionAllowedLocked(jobSnapshot.Type, jobSnapshot.PayloadVersion)
	unknownSchemaPol := q.unknownSchemaPolicy
	unknownHandlerPol := q.unknownHandlerPolicy
	var mws []JobMiddleware
	if len(q.middlewares) > 0 {
		mws = append([]JobMiddleware(nil), q.middlewares...)
	}
	jobCancelCtx, cancelJobCause := context.WithCancelCause(ctx)
	q.activeCancels[jobSnapshot.ID] = cancelJobCause
	q.mu.Unlock()

	q.inFlightHandlers.Add(1)
	defer q.inFlightHandlers.Add(-1)

	startTime := time.Now().UTC()
	var execErr error
	if !schemaAllowed {
		verErr := fmt.Errorf("%w: job %s type %q payload version %d", ErrUnsupportedPayloadVersion, jobSnapshot.ID, jobSnapshot.Type, jobSnapshot.PayloadVersion)
		switch unknownSchemaPol {
		case UnknownSchemaDefer:
			execErr = RetryAfterError(verErr, q.retryBackoff)
		case UnknownSchemaRetry:
			execErr = verErr
		default:
			execErr = PermanentError(verErr)
		}
		cancelJobCause(nil)
	} else if baseHandler == nil {
		unkErr := fmt.Errorf("%w: %s", ErrUnknownJobType, jobSnapshot.Type)
		switch unknownHandlerPol {
		case UnknownHandlerDefer:
			execErr = RetryAfterError(unkErr, q.retryBackoff)
		case UnknownHandlerRetry:
			execErr = unkErr
		default:
			execErr = PermanentError(unkErr)
		}
		cancelJobCause(nil)
	} else {
		wrapped := baseHandler
		for i := len(mws) - 1; i >= 0; i-- {
			wrapped = mws[i](wrapped)
		}
		timeout := q.jobTimeout
		if jobSnapshot.Timeout > 0 {
			timeout = jobSnapshot.Timeout
		}
		jctx, cancelTimeout := context.WithTimeout(jobCancelCtx, timeout)
		jctx = context.WithValue(jctx, jobContextKey{}, activeJobHandle{
			queue:         q,
			jobID:         jobSnapshot.ID,
			tenantID:      jobSnapshot.TenantID,
			resourceKey:   jobSnapshot.ResourceKey,
			attempt:       jobSnapshot.Attempts,
			leaseEpoch:    receipt.LeaseEpoch,
			resourceEpoch: receipt.ResourceEpoch,
			leaseToken:    receipt.LeaseToken,
		})
		execErr = invokeJobSafe(jctx, wrapped, jobSnapshot)
		cancelTimeout()
		cancelJobCause(nil)
	}

	q.mu.Lock()
	delete(q.activeCancels, jobSnapshot.ID)
	q.mu.Unlock()

	durMS := float64(time.Since(startTime).Microseconds()) / 1000.0
	ackCtx := context.WithoutCancel(ctx)
	if execErr == nil {
		ackRes, ackErr := q.broker.Ack(ackCtx, receipt)
		if ackErr != nil {
			if errors.Is(ackErr, ErrLeaseLost) {
				return true, nil
			}
			return true, ackErr
		}
		q.totalProcessed.Add(1)
		if len(jobSnapshot.ChainSteps) > 0 {
			next := jobSnapshot.ChainSteps[0].Clone()
			next.ChainID = jobSnapshot.ChainID
			if len(jobSnapshot.ChainSteps) > 1 {
				next.ChainSteps = jobSnapshot.ChainSteps[1:]
			} else {
				next.ChainSteps = nil
			}
			_, _ = q.Enqueue(ackCtx, next)
		}
		if q.hasObserver.Load() {
			q.emitEvent(ackCtx, "queue.job.completed", map[string]any{
				"job_id":      ackRes.Job.ID,
				"job_type":    ackRes.Job.Type,
				"queue":       ackRes.Job.Queue,
				"attempts":    ackRes.Job.Attempts,
				"duration_ms": durMS,
			})
		}
		return true, nil
	}

	var retryAfter *retryAfterError
	var permErr *permanentError
	isPerm := errors.As(execErr, &permErr)
	nOpts := NackOptions{Reason: execErr.Error()}
	if errors.Is(execErr, ErrUncertainOutcome) {
		nOpts.Uncertain = true
	} else if isPerm {
		nOpts.Permanent = true
	} else if errors.As(execErr, &retryAfter) {
		nOpts.DeferAttempt = retryAfter.deferAttempt
		nOpts.RetryDelay = retryAfter.delay
		nOpts.Reason = retryAfter.Error()
	} else {
		nOpts.RetryDelay = q.computeBackoff(jobSnapshot.Attempts)
	}

	updatedJob, nackErr := q.broker.Nack(ackCtx, receipt, nOpts)
	if nackErr != nil {
		if errors.Is(nackErr, ErrLeaseLost) {
			return true, nil
		}
		return true, nackErr
	}
	if updatedJob.Status == StatusFailed {
		q.totalFailed.Add(1)
		if q.hasObserver.Load() {
			q.emitEvent(ackCtx, "queue.job.failed", map[string]any{
				"job_id":      updatedJob.ID,
				"job_type":    updatedJob.Type,
				"queue":       updatedJob.Queue,
				"attempts":    updatedJob.Attempts,
				"duration_ms": durMS,
				"error":       updatedJob.LastError,
			})
		}
	} else {
		q.totalRetried.Add(1)
		if q.hasObserver.Load() {
			q.emitEvent(ackCtx, "queue.job.retried", map[string]any{
				"job_id":      updatedJob.ID,
				"job_type":    updatedJob.Type,
				"queue":       updatedJob.Queue,
				"attempts":    updatedJob.Attempts,
				"duration_ms": durMS,
				"error":       updatedJob.LastError,
			})
		}
	}
	return true, nil
}

func (q *Queue) statsViaBroker() QueueStats {
	st, err := q.broker.BrokerStats(context.Background())
	if err != nil {
		return QueueStats{Queues: make(map[string]int), StorageHealthy: false}
	}
	if st.Queues == nil {
		st.Queues = make(map[string]int)
	}
	q.mu.Lock()
	st.ConfiguredWorkers = q.configuredWorkers
	st.ActiveWorkers = int(q.inFlightHandlers.Load())
	st.UncooperativeWorkers = int(q.uncooperativeHandlers.Load())
	for qn, isPaused := range q.paused {
		if isPaused {
			st.PausedQueues = append(st.PausedQueues, qn)
		}
	}
	q.mu.Unlock()
	slices.Sort(st.PausedQueues)
	st.TotalProcessed = max(st.TotalProcessed, q.totalProcessed.Load())
	st.TotalFailed = max(st.TotalFailed, q.totalFailed.Load())
	st.TotalRetried = max(st.TotalRetried, q.totalRetried.Load())
	st.StorageHealthy = true
	return st
}

// ============================================================================
// 2. KVBroker (AtomicKV / Redis WATCH-MULTI-EXEC Distributed Queue Broker)
// ============================================================================

// AtomicQueueKV defines the zero-dependency atomic KV + Set primitives required by [KVBroker].
type AtomicQueueKV interface {
	GetContext(ctx context.Context, key string) (string, bool, error)
	SetContext(ctx context.Context, key, val string, ttl time.Duration) error
	DelContext(ctx context.Context, keys ...string) (int, error)
	SetNXContext(ctx context.Context, key, val string, ttl time.Duration) (bool, error)
	CompareAndSwapContext(ctx context.Context, key, expectedVal, nextVal string, ttl time.Duration) (bool, error)
	IncrContext(ctx context.Context, key string, ttl time.Duration) (uint64, error)
	SetAddContext(ctx context.Context, key string, members []string, ttl time.Duration) error
	SetRemContext(ctx context.Context, key string, members ...string) error
	SetMembersContext(ctx context.Context, key string) ([]string, error)
}

// KVBrokerOptions configures a [KVBroker].
type KVBrokerOptions struct {
	// KeyPrefix namespaces broker keys (defaults to "rawgo:queue:").
	KeyPrefix string
	// RetentionTTL bounds how long job records persist in KV (defaults to 7 days).
	RetentionTTL time.Duration
	// Now overrides UTC wall clock for deterministic testing.
	Now func() time.Time
}

// KVBroker implements [DistributedBroker] over any [AtomicQueueKV] store (such as Redis).
type KVBroker struct {
	kv           AtomicQueueKV
	prefix       string
	retentionTTL time.Duration
	nowFn        func() time.Time
}

var _ DistributedBroker = (*KVBroker)(nil)

// NewKVBroker constructs a distributed [KVBroker] backed by kv.
func NewKVBroker(kv AtomicQueueKV, opts ...KVBrokerOptions) *KVBroker {
	var cfg KVBrokerOptions
	if len(opts) > 0 {
		cfg = opts[0]
	}
	prefix := strings.TrimSpace(cfg.KeyPrefix)
	if prefix == "" {
		prefix = "rawgo:queue:"
	}
	ret := cfg.RetentionTTL
	if ret <= 0 {
		ret = defaultBrokerJobRetentionTTL
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}
	return &KVBroker{
		kv:           kv,
		prefix:       prefix,
		retentionTTL: ret,
		nowFn:        nowFn,
	}
}

func (b *KVBroker) now() time.Time        { return b.nowFn().UTC() }
func (b *KVBroker) jobKey(id string) string { return b.prefix + "job:" + id }
func (b *KVBroker) allSetKey() string       { return b.prefix + "all" }
func (b *KVBroker) activeSetKey() string    { return b.prefix + "active" }
func (b *KVBroker) seqKey() string          { return b.prefix + "seq" }
func (b *KVBroker) idemKey(tenant, qName, key string) string {
	return b.prefix + "idem:" + idempotencyScopeKey(tenant, qName, key)
}
func (b *KVBroker) dedupKey(tenant, key string) string {
	return b.prefix + "dedup:" + dedupScopeKey(tenant, key)
}

func (b *KVBroker) Enqueue(ctx context.Context, job Job) (Job, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return Job{}, err
	}
	now := b.now()
	if !job.ExpiresAt.IsZero() && !now.Before(job.ExpiresAt) {
		return Job{}, ErrJobExpired
	}
	job.Type = strings.TrimSpace(job.Type)
	if job.Type == "" {
		return Job{}, errors.New("queue: job Type is required")
	}
	job.Queue = strings.TrimSpace(job.Queue)
	if job.Queue == "" {
		job.Queue = "default"
	}
	if job.ID == "" {
		job.ID = newJobID()
	}
	if job.MaxAttempts <= 0 {
		job.MaxAttempts = 3
	}
	if job.RunAt.IsZero() {
		job.RunAt = now
	}
	fp := computeDistributedJobFingerprint(&job)
	job.PayloadFingerprint = fp

	// 1. Atomic producer IdempotencyKey enforcement across nodes
	if job.IdempotencyKey != "" {
		win := job.IdempotencyWindow
		if win <= 0 {
			win = DefaultIdempotencyWindow
		}
		ik := b.idemKey(job.TenantID, job.Queue, job.IdempotencyKey)
		claimVal := job.ID + "|" + fp
		created, err := b.kv.SetNXContext(ctx, ik, claimVal, win)
		if err != nil {
			return Job{}, err
		}
		if !created {
			rawClaim, ok, gErr := b.kv.GetContext(ctx, ik)
			if gErr != nil {
				return Job{}, gErr
			}
			if ok && rawClaim != "" {
				parts := strings.SplitN(rawClaim, "|", 2)
				if len(parts) == 2 && parts[1] != fp {
					return Job{}, ErrIdempotencyConflict
				}
				if existing, found, lErr := b.GetJob(ctx, parts[0]); lErr == nil && found {
					return existing, nil
				}
			}
		}
	}

	// 2. Active DedupKey enforcement across nodes
	if job.DedupKey != "" {
		dk := b.dedupKey(job.TenantID, job.DedupKey)
		for attempt := 0; attempt < 8; attempt++ {
			created, err := b.kv.SetNXContext(ctx, dk, job.ID, b.retentionTTL)
			if err != nil {
				return Job{}, err
			}
			if created {
				break
			}
			existingID, ok, gErr := b.kv.GetContext(ctx, dk)
			if gErr != nil {
				return Job{}, gErr
			}
			if !ok || existingID == "" {
				continue
			}
			if existingJob, found, _ := b.GetJob(ctx, existingID); found && isJobActiveForDedup(existingJob.Status) {
				return Job{}, ErrDuplicateJob
			}
			// Stale terminal dedup pointer: CAS-replace with new job ID
			if swapped, _ := b.kv.CompareAndSwapContext(ctx, dk, existingID, job.ID, b.retentionTTL); swapped {
				break
			}
		}
	}

	seq, err := b.kv.IncrContext(ctx, b.seqKey(), b.retentionTTL)
	if err != nil {
		return Job{}, err
	}
	job.Seq = seq
	job.Status = StatusPending
	job.Attempts = 0
	job.CreatedAt = now
	job.UpdatedAt = now

	stored := job.Clone()
	raw, err := json.Marshal(&stored)
	if err != nil {
		return Job{}, err
	}
	if err := b.kv.SetContext(ctx, b.jobKey(stored.ID), string(raw), b.retentionTTL); err != nil {
		return Job{}, err
	}
	_ = b.kv.SetAddContext(ctx, b.allSetKey(), []string{stored.ID}, b.retentionTTL)
	_ = b.kv.SetAddContext(ctx, b.activeSetKey(), []string{stored.ID}, b.retentionTTL)
	return stored, nil
}

func (b *KVBroker) reapOrTransitionExpiredKVJob(ctx context.Context, id, raw string, j Job, now time.Time) {
	j.LeaseToken = ""
	j.LeaseExpiresAt = time.Time{}
	j.UpdatedAt = now
	if hasInFlightExternalEffect(j.Effects) {
		j.Status = StatusUncertain
		j.LastError = ErrUncertainOutcome.Error()
	} else if j.Attempts >= j.MaxAttempts {
		j.Status = StatusFailed
		if j.LastError == "" {
			j.LastError = "worker lease expired at max attempts"
		}
	} else {
		j.Status = StatusPending
		j.RunAt = now
	}
	nextRaw, err := json.Marshal(&j)
	if err != nil {
		return
	}
	if swapped, _ := b.kv.CompareAndSwapContext(ctx, b.jobKey(id), raw, string(nextRaw), b.retentionTTL); swapped {
		if j.Status == StatusFailed {
			_ = b.kv.SetRemContext(ctx, b.activeSetKey(), id)
			if j.DedupKey != "" {
				_, _ = b.kv.DelContext(ctx, b.dedupKey(j.TenantID, j.DedupKey))
			}
		}
	}
}

func (b *KVBroker) Reserve(ctx context.Context, queues []string, leaseDuration time.Duration) (Reservation, bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return Reservation{}, false, err
	}
	if leaseDuration <= 0 {
		leaseDuration = DefaultLeaseDuration
	}
	var allowed map[string]bool
	if len(queues) > 0 {
		allowed = make(map[string]bool, len(queues))
		for _, qn := range queues {
			if t := strings.TrimSpace(qn); t != "" {
				allowed[t] = true
			}
		}
	}

	for pass := 0; pass < 8; pass++ {
		ids, err := b.kv.SetMembersContext(ctx, b.activeSetKey())
		if err != nil {
			return Reservation{}, false, err
		}
		if len(ids) == 0 {
			return Reservation{}, false, nil
		}

		now := b.now()
		type cand struct {
			id  string
			raw string
			job Job
		}
		var candidates []cand
		reapedAny := false

		for _, id := range ids {
			raw, ok, gErr := b.kv.GetContext(ctx, b.jobKey(id))
			if gErr != nil {
				return Reservation{}, false, gErr
			}
			if !ok || raw == "" {
				_ = b.kv.SetRemContext(ctx, b.activeSetKey(), id)
				continue
			}
			var j Job
			if json.Unmarshal([]byte(raw), &j) != nil {
				continue
			}
			if isTerminalStatus(j.Status) {
				_ = b.kv.SetRemContext(ctx, b.activeSetKey(), id)
				continue
			}
			if j.Status == StatusRunning && !j.LeaseExpiresAt.IsZero() && !now.Before(j.LeaseExpiresAt) {
				b.reapOrTransitionExpiredKVJob(ctx, id, raw, j, now)
				reapedAny = true
				continue
			}
			if j.Status != StatusPending {
				continue
			}
			if !j.ExpiresAt.IsZero() && !now.Before(j.ExpiresAt) {
				j.Status = StatusExpired
				j.ExpiredAt = now
				j.UpdatedAt = now
				if expRaw, mErr := json.Marshal(&j); mErr == nil {
					if swapped, _ := b.kv.CompareAndSwapContext(ctx, b.jobKey(id), raw, string(expRaw), b.retentionTTL); swapped {
						_ = b.kv.SetRemContext(ctx, b.activeSetKey(), id)
						if j.DedupKey != "" {
							_, _ = b.kv.DelContext(ctx, b.dedupKey(j.TenantID, j.DedupKey))
						}
					}
				}
				continue
			}
			qName := j.Queue
			if qName == "" {
				qName = "default"
			}
			if allowed != nil && !allowed[qName] {
				continue
			}
			if now.Before(j.RunAt) {
				continue
			}
			candidates = append(candidates, cand{id: id, raw: raw, job: j})
		}

		if len(candidates) == 0 {
			if reapedAny {
				continue
			}
			return Reservation{}, false, nil
		}

		slices.SortFunc(candidates, func(a, b cand) int {
			if a.job.Priority != b.job.Priority {
				if a.job.Priority > b.job.Priority {
					return -1
				}
				return 1
			}
			if !a.job.RunAt.Equal(b.job.RunAt) {
				return a.job.RunAt.Compare(b.job.RunAt)
			}
			if a.job.Seq < b.job.Seq {
				return -1
			}
			if a.job.Seq > b.job.Seq {
				return 1
			}
			return strings.Compare(a.id, b.id)
		})

		contended := false
		for _, c := range candidates {
			claimNow := b.now()
			claimed := c.job.Clone()
			claimed.Status = StatusRunning
			claimed.Attempts++
			claimed.LeaseEpoch++
			claimed.LeaseToken = newLeaseToken()
			dur := claimed.LeaseDuration
			if dur <= 0 {
				dur = leaseDuration
			}
			claimed.LeaseDuration = dur
			claimed.LeaseExpiresAt = claimNow.Add(dur)
			claimed.HeartbeatAt = claimNow
			claimed.UpdatedAt = claimNow

			nextBytes, mErr := json.Marshal(&claimed)
			if mErr != nil {
				return Reservation{}, false, mErr
			}
			swapped, casErr := b.kv.CompareAndSwapContext(ctx, b.jobKey(c.id), c.raw, string(nextBytes), b.retentionTTL)
			if casErr != nil {
				return Reservation{}, false, casErr
			}
			if swapped {
				return Reservation{
					Job: claimed,
					Receipt: AttemptReceipt{
						JobID:          claimed.ID,
						Queue:          claimed.Queue,
						Attempt:        claimed.Attempts,
						LeaseEpoch:     claimed.LeaseEpoch,
						ResourceEpoch:  claimed.ResourceEpoch,
						LeaseToken:     claimed.LeaseToken,
						ReservedAt:     claimNow,
						LeaseExpiresAt: claimed.LeaseExpiresAt,
					},
				}, true, nil
			}
			contended = true
		}
		if !contended {
			return Reservation{}, false, nil
		}
	}
	return Reservation{}, false, nil
}

func (b *KVBroker) VerifyLease(ctx context.Context, jobID string, leaseEpoch uint64, leaseToken string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	raw, ok, err := b.kv.GetContext(ctx, b.jobKey(jobID))
	if err != nil {
		return err
	}
	if !ok || raw == "" {
		return ErrJobNotFound
	}
	var j Job
	if json.Unmarshal([]byte(raw), &j) != nil {
		return ErrJobNotFound
	}
	now := b.now()
	if j.Status == StatusCancelling {
		return ErrJobCancelled
	}
	if j.Status != StatusRunning || j.LeaseEpoch != leaseEpoch || j.LeaseToken == "" || j.LeaseToken != leaseToken {
		return ErrLeaseLost
	}
	if !j.LeaseExpiresAt.IsZero() && !now.Before(j.LeaseExpiresAt) {
		return ErrLeaseLost
	}
	return nil
}

func (b *KVBroker) RenewLease(ctx context.Context, receipt AttemptReceipt, extension time.Duration) (AttemptReceipt, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if receipt.JobID == "" || receipt.LeaseEpoch == 0 || receipt.LeaseToken == "" {
		return AttemptReceipt{}, ErrLeaseLost
	}
	for attempt := 0; attempt < maxDistributedBrokerRetries; attempt++ {
		raw, ok, err := b.kv.GetContext(ctx, b.jobKey(receipt.JobID))
		if err != nil {
			return AttemptReceipt{}, err
		}
		if !ok || raw == "" {
			return AttemptReceipt{}, ErrJobNotFound
		}
		var j Job
		if json.Unmarshal([]byte(raw), &j) != nil {
			return AttemptReceipt{}, ErrJobNotFound
		}
		now := b.now()
		if j.Status == StatusCancelling {
			return AttemptReceipt{}, ErrJobCancelled
		}
		if j.Status != StatusRunning || j.LeaseEpoch != receipt.LeaseEpoch || j.LeaseToken != receipt.LeaseToken || (!j.LeaseExpiresAt.IsZero() && !now.Before(j.LeaseExpiresAt)) {
			return AttemptReceipt{}, ErrLeaseLost
		}
		ext := extension
		if ext <= 0 {
			ext = j.LeaseDuration
			if ext <= 0 {
				ext = DefaultLeaseDuration
			}
		}
		j.HeartbeatAt = now
		j.UpdatedAt = now
		j.LeaseExpiresAt = now.Add(ext)
		nextBytes, err := json.Marshal(&j)
		if err != nil {
			return AttemptReceipt{}, err
		}
		swapped, casErr := b.kv.CompareAndSwapContext(ctx, b.jobKey(receipt.JobID), raw, string(nextBytes), b.retentionTTL)
		if casErr != nil {
			return AttemptReceipt{}, casErr
		}
		if swapped {
			upd := receipt
			upd.LeaseExpiresAt = j.LeaseExpiresAt
			return upd, nil
		}
	}
	return AttemptReceipt{}, ErrLeaseLost
}

func (b *KVBroker) Ack(ctx context.Context, receipt AttemptReceipt) (AckResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if receipt.JobID == "" || receipt.LeaseEpoch == 0 || receipt.LeaseToken == "" {
		return AckResult{}, ErrLeaseLost
	}
	for attempt := 0; attempt < maxDistributedBrokerRetries; attempt++ {
		raw, ok, err := b.kv.GetContext(ctx, b.jobKey(receipt.JobID))
		if err != nil {
			return AckResult{}, err
		}
		if !ok || raw == "" {
			return AckResult{}, ErrJobNotFound
		}
		var j Job
		if json.Unmarshal([]byte(raw), &j) != nil {
			return AckResult{}, ErrJobNotFound
		}
		if j.Status == StatusCompleted && j.LeaseEpoch == receipt.LeaseEpoch {
			return AckResult{Job: j, AlreadyCompleted: true}, nil
		}
		now := b.now()
		if (j.Status != StatusRunning && j.Status != StatusCancelling) || j.LeaseEpoch != receipt.LeaseEpoch || j.LeaseToken == "" || j.LeaseToken != receipt.LeaseToken || (!j.LeaseExpiresAt.IsZero() && !now.Before(j.LeaseExpiresAt)) {
			return AckResult{}, ErrLeaseLost
		}
		wasCancelling := j.Status == StatusCancelling
		j.Status = StatusCompleted
		j.Progress = 100
		j.LastError = ""
		j.CompletedAt = now
		j.UpdatedAt = now
		j.LeaseToken = ""
		j.LeaseExpiresAt = time.Time{}
		j.AttemptHistory = append(j.AttemptHistory, JobAttemptRecord{
			Attempt:    j.Attempts,
			LeaseEpoch: receipt.LeaseEpoch,
			Outcome:    "completed",
			StartedAt:  receipt.ReservedAt,
			FinishedAt: now,
		})
		nextBytes, err := json.Marshal(&j)
		if err != nil {
			return AckResult{}, err
		}
		swapped, casErr := b.kv.CompareAndSwapContext(ctx, b.jobKey(receipt.JobID), raw, string(nextBytes), b.retentionTTL)
		if casErr != nil {
			return AckResult{}, casErr
		}
		if swapped {
			_ = b.kv.SetRemContext(ctx, b.activeSetKey(), receipt.JobID)
			if j.DedupKey != "" {
				_, _ = b.kv.DelContext(ctx, b.dedupKey(j.TenantID, j.DedupKey))
			}
			return AckResult{Job: j, CompletedDespiteCancel: wasCancelling}, nil
		}
	}
	return AckResult{}, ErrLeaseLost
}

func (b *KVBroker) Nack(ctx context.Context, receipt AttemptReceipt, opts NackOptions) (Job, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if receipt.JobID == "" || receipt.LeaseEpoch == 0 || receipt.LeaseToken == "" {
		return Job{}, ErrLeaseLost
	}
	reason := strings.TrimSpace(opts.Reason)
	if reason == "" {
		reason = "negative acknowledgement by worker"
	}
	for attempt := 0; attempt < maxDistributedBrokerRetries; attempt++ {
		raw, ok, err := b.kv.GetContext(ctx, b.jobKey(receipt.JobID))
		if err != nil {
			return Job{}, err
		}
		if !ok || raw == "" {
			return Job{}, ErrJobNotFound
		}
		var j Job
		if json.Unmarshal([]byte(raw), &j) != nil {
			return Job{}, ErrJobNotFound
		}
		now := b.now()
		if (j.Status != StatusRunning && j.Status != StatusCancelling) || j.LeaseEpoch != receipt.LeaseEpoch || j.LeaseToken == "" || j.LeaseToken != receipt.LeaseToken || (!j.LeaseExpiresAt.IsZero() && !now.Before(j.LeaseExpiresAt)) {
			return Job{}, ErrLeaseLost
		}
		j.LeaseToken = ""
		j.LeaseExpiresAt = time.Time{}
		j.UpdatedAt = now
		j.LastError = reason

		outcome := "retried"
		if opts.Uncertain {
			j.Status = StatusUncertain
			outcome = "uncertain"
		} else if !j.ExpiresAt.IsZero() && !now.Before(j.ExpiresAt) {
			j.Status = StatusExpired
			j.ExpiredAt = now
			outcome = "expired"
		} else if opts.DeferAttempt {
			if j.Attempts > 0 {
				j.Attempts--
			}
			j.Status = StatusPending
			j.RunAt = now.Add(max(opts.RetryDelay, 0))
			outcome = "deferred"
		} else if !opts.Permanent && j.Attempts < j.MaxAttempts {
			j.Status = StatusPending
			delay := opts.RetryDelay
			if delay <= 0 {
				delay = 25 * time.Millisecond
			}
			j.RunAt = now.Add(delay)
		} else {
			j.Status = StatusFailed
			outcome = "failed"
		}

		j.AttemptHistory = append(j.AttemptHistory, JobAttemptRecord{
			Attempt:    receipt.Attempt,
			LeaseEpoch: receipt.LeaseEpoch,
			Outcome:    outcome,
			Error:      reason,
			StartedAt:  receipt.ReservedAt,
			FinishedAt: now,
		})
		nextBytes, err := json.Marshal(&j)
		if err != nil {
			return Job{}, err
		}
		swapped, casErr := b.kv.CompareAndSwapContext(ctx, b.jobKey(receipt.JobID), raw, string(nextBytes), b.retentionTTL)
		if casErr != nil {
			return Job{}, casErr
		}
		if swapped {
			if isTerminalStatus(j.Status) {
				_ = b.kv.SetRemContext(ctx, b.activeSetKey(), receipt.JobID)
				if j.DedupKey != "" {
					_, _ = b.kv.DelContext(ctx, b.dedupKey(j.TenantID, j.DedupKey))
				}
			}
			return j, nil
		}
	}
	return Job{}, ErrLeaseLost
}

func (b *KVBroker) GetJob(ctx context.Context, jobID string) (Job, bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	raw, ok, err := b.kv.GetContext(ctx, b.jobKey(strings.TrimSpace(jobID)))
	if err != nil || !ok || raw == "" {
		return Job{}, false, err
	}
	var j Job
	if err := json.Unmarshal([]byte(raw), &j); err != nil {
		return Job{}, false, err
	}
	return j, true, nil
}

func (b *KVBroker) ListJobs(ctx context.Context, statusFilter JobStatus) ([]Job, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	ids, err := b.kv.SetMembersContext(ctx, b.allSetKey())
	if err != nil {
		return nil, err
	}
	var out []Job
	for _, id := range ids {
		j, ok, gErr := b.GetJob(ctx, id)
		if gErr != nil {
			return nil, gErr
		}
		if ok && (statusFilter == "" || j.Status == statusFilter) {
			out = append(out, j)
		}
	}
	slices.SortFunc(out, func(a, b Job) int {
		if b.Seq > a.Seq {
			return 1
		}
		if b.Seq < a.Seq {
			return -1
		}
		return b.CreatedAt.Compare(a.CreatedAt)
	})
	return out, nil
}

func (b *KVBroker) ReplayJob(ctx context.Context, jobID string) (Job, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	for attempt := 0; attempt < maxDistributedBrokerRetries; attempt++ {
		raw, ok, err := b.kv.GetContext(ctx, b.jobKey(jobID))
		if err != nil {
			return Job{}, err
		}
		if !ok || raw == "" {
			return Job{}, ErrJobNotFound
		}
		var j Job
		if json.Unmarshal([]byte(raw), &j) != nil {
			return Job{}, ErrJobNotFound
		}
		if j.Status != StatusFailed && j.Status != StatusCancelled && j.Status != StatusExpired {
			return Job{}, fmt.Errorf("queue: job %q is in status %q (only failed, cancelled, or expired jobs can be replayed)", jobID, j.Status)
		}
		now := b.now()
		seq, _ := b.kv.IncrContext(ctx, b.seqKey(), b.retentionTTL)
		j.Status = StatusPending
		j.Attempts = 0
		j.ReplayCount++
		j.LastError = ""
		j.RunAt = now
		j.UpdatedAt = now
		if seq > 0 {
			j.Seq = seq
		}
		nextBytes, err := json.Marshal(&j)
		if err != nil {
			return Job{}, err
		}
		swapped, casErr := b.kv.CompareAndSwapContext(ctx, b.jobKey(jobID), raw, string(nextBytes), b.retentionTTL)
		if casErr != nil {
			return Job{}, casErr
		}
		if swapped {
			_ = b.kv.SetAddContext(ctx, b.activeSetKey(), []string{jobID}, b.retentionTTL)
			return j, nil
		}
	}
	return Job{}, errors.New("queue: exceeded ReplayJob KV CAS retries")
}

func (b *KVBroker) BrokerStats(ctx context.Context) (QueueStats, error) {
	jobs, err := b.ListJobs(ctx, "")
	if err != nil {
		return QueueStats{}, err
	}
	now := b.now()
	st := QueueStats{
		Queues:         make(map[string]int),
		StorageHealthy: true,
	}
	for _, j := range jobs {
		switch j.Status {
		case StatusPending:
			qn := j.Queue
			if qn == "" {
				qn = "default"
			}
			st.Queues[qn]++
			if now.Before(j.RunAt) {
				st.Scheduled++
			} else {
				st.Pending++
			}
		case StatusRunning:
			st.Running++
		case StatusCompleted:
			st.Completed++
			st.TotalProcessed++
		case StatusFailed:
			st.Failed++
			st.TotalFailed++
		case StatusCancelled:
			st.Cancelled++
		case StatusExpired:
			st.Expired++
		case StatusUncertain:
			st.Uncertain++
		}
	}
	return st, nil
}

// ============================================================================
// 3. SQLBroker (*database/sql.DB Multi-Node Relational Queue Broker)
// ============================================================================

// SQLDialect selects SQL parameter placeholder syntax for [SQLBroker].
type SQLDialect string

const (
	// SQLDialectQuestion uses "?" positional parameter placeholders (SQLite, MySQL, MariaDB).
	SQLDialectQuestion SQLDialect = "?"
	// SQLDialectDollar uses "$1, $2, ..." numbered parameter placeholders (PostgreSQL).
	SQLDialectDollar SQLDialect = "$"
)

// SQLBrokerOptions configures a relational [SQLBroker].
type SQLBrokerOptions struct {
	// TablePrefix prepends "<prefix>queue_jobs" and "<prefix>queue_idempotency" (default "rawgo_").
	TablePrefix string
	// Dialect selects "?" (default) or "$1" parameter placeholders.
	Dialect SQLDialect
	// SkipSchemaInit skips automatic CREATE TABLE IF NOT EXISTS / CREATE INDEX IF NOT EXISTS DDL.
	SkipSchemaInit bool
	// Now overrides UTC wall clock for deterministic testing.
	Now func() time.Time
}

// SQLBroker implements [DistributedBroker] over any standard library *sql.DB using
// vendor-neutral parameterized SQL and database-level optimistic lease CAS.
type SQLBroker struct {
	db        *sql.DB
	dialect   SQLDialect
	jobsTable string
	idemTable string
	seqTable  string
	nowFn     func() time.Time
}

var _ DistributedBroker = (*SQLBroker)(nil)

// NewSQLBroker initializes a relational [SQLBroker] backed by db.
// The caller retains ownership of db and closes it on shutdown.
func NewSQLBroker(ctx context.Context, db *sql.DB, opts ...SQLBrokerOptions) (*SQLBroker, error) {
	if db == nil {
		return nil, errors.New("queue: sql.DB must not be nil")
	}
	var cfg SQLBrokerOptions
	if len(opts) > 0 {
		cfg = opts[0]
	}
	prefix := strings.TrimSpace(cfg.TablePrefix)
	if prefix == "" {
		prefix = "rawgo_"
	}
	if !isValidSQLQueuePrefix(prefix) {
		return nil, fmt.Errorf("queue: invalid SQL table prefix %q", prefix)
	}
	dialect := cfg.Dialect
	if dialect == "" {
		dialect = SQLDialectQuestion
	}
	if dialect != SQLDialectQuestion && dialect != SQLDialectDollar {
		return nil, fmt.Errorf("queue: unsupported SQLDialect %q", dialect)
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}
	b := &SQLBroker{
		db:        db,
		dialect:   dialect,
		jobsTable: prefix + "queue_jobs",
		idemTable: prefix + "queue_idempotency",
		seqTable:  prefix + "queue_seq",
		nowFn:     nowFn,
	}
	if !cfg.SkipSchemaInit {
		if ctx == nil {
			ctx = context.Background()
		}
		if err := b.InitSchema(ctx); err != nil {
			return nil, err
		}
	}
	return b, nil
}

func isValidSQLQueuePrefix(prefix string) bool {
	if len(prefix) == 0 || len(prefix) > 64 {
		return false
	}
	for i := 0; i < len(prefix); i++ {
		c := prefix[i]
		alpha := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_'
		digit := c >= '0' && c <= '9'
		if i == 0 && !alpha {
			return false
		}
		if !alpha && !digit {
			return false
		}
	}
	return true
}

func (b *SQLBroker) now() time.Time { return b.nowFn().UTC() }

func (b *SQLBroker) bind(q string) string {
	if b.dialect != SQLDialectDollar {
		return q
	}
	var sb strings.Builder
	sb.Grow(len(q) + 16)
	idx := 1
	for i := 0; i < len(q); i++ {
		if q[i] == '?' {
			sb.WriteByte('$')
			sb.WriteString(strconv.Itoa(idx))
			idx++
		} else {
			sb.WriteByte(q[i])
		}
	}
	return sb.String()
}

func isTransientSQLQueueBusy(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "database is locked") ||
		strings.Contains(msg, "sqlite_busy") ||
		strings.Contains(msg, "busy") ||
		strings.Contains(msg, "deadlock") ||
		strings.Contains(msg, "could not serialize")
}

// InitSchema creates the queue_jobs, queue_idempotency, and queue_seq tables and indexes if absent.
func (b *SQLBroker) InitSchema(ctx context.Context) error {
	stmts := []string{
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (
			id TEXT PRIMARY KEY,
			queue_name TEXT NOT NULL,
			status TEXT NOT NULL,
			priority INTEGER NOT NULL,
			seq BIGINT NOT NULL,
			run_at_ns BIGINT NOT NULL,
			lease_expires_ns BIGINT NOT NULL,
			lease_epoch BIGINT NOT NULL,
			lease_token TEXT NOT NULL,
			dedup_scope TEXT NOT NULL,
			payload TEXT NOT NULL
		)`, b.jobsTable),
		fmt.Sprintf(`CREATE INDEX IF NOT EXISTS idx_%s_claim ON %s (status, priority, run_at_ns)`, b.jobsTable, b.jobsTable),
		fmt.Sprintf(`CREATE INDEX IF NOT EXISTS idx_%s_dedup ON %s (dedup_scope, status)`, b.jobsTable, b.jobsTable),
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (
			idem_scope TEXT PRIMARY KEY,
			job_id TEXT NOT NULL,
			fingerprint TEXT NOT NULL,
			expires_ns BIGINT NOT NULL
		)`, b.idemTable),
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (
			name TEXT PRIMARY KEY,
			seq BIGINT NOT NULL
		)`, b.seqTable),
	}
	for _, s := range stmts {
		if _, err := b.db.ExecContext(ctx, s); err != nil {
			return err
		}
	}
	return nil
}

func (b *SQLBroker) nextSeq(ctx context.Context) (uint64, error) {
	selQ := b.bind(fmt.Sprintf(`SELECT seq FROM %s WHERE name = ?`, b.seqTable))
	insQ := b.bind(fmt.Sprintf(`INSERT INTO %s (name, seq) VALUES (?, ?)`, b.seqTable))
	updQ := b.bind(fmt.Sprintf(`UPDATE %s SET seq = ? WHERE name = ? AND seq = ?`, b.seqTable))
	for attempt := 0; attempt < maxDistributedBrokerRetries*2; attempt++ {
		var cur int64
		err := b.db.QueryRowContext(ctx, selQ, "global").Scan(&cur)
		if errors.Is(err, sql.ErrNoRows) {
			if _, iErr := b.db.ExecContext(ctx, insQ, "global", int64(1)); iErr == nil {
				return 1, nil
			}
			continue
		}
		if err != nil {
			if isTransientSQLQueueBusy(err) {
				time.Sleep(time.Duration(attempt%4+1) * time.Millisecond)
				continue
			}
			return 0, err
		}
		next := cur + 1
		res, uErr := b.db.ExecContext(ctx, updQ, next, "global", cur)
		if uErr != nil {
			if isTransientSQLQueueBusy(uErr) {
				time.Sleep(time.Duration(attempt%4+1) * time.Millisecond)
				continue
			}
			return 0, uErr
		}
		if n, _ := res.RowsAffected(); n == 1 {
			return uint64(next), nil
		}
	}
	return uint64(b.now().UnixNano()), nil
}

func (b *SQLBroker) Enqueue(ctx context.Context, job Job) (Job, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return Job{}, err
	}
	now := b.now()
	if !job.ExpiresAt.IsZero() && !now.Before(job.ExpiresAt) {
		return Job{}, ErrJobExpired
	}
	job.Type = strings.TrimSpace(job.Type)
	if job.Type == "" {
		return Job{}, errors.New("queue: job Type is required")
	}
	job.Queue = strings.TrimSpace(job.Queue)
	if job.Queue == "" {
		job.Queue = "default"
	}
	if job.ID == "" {
		job.ID = newJobID()
	}
	if job.MaxAttempts <= 0 {
		job.MaxAttempts = 3
	}
	if job.RunAt.IsZero() {
		job.RunAt = now
	}
	fp := computeDistributedJobFingerprint(&job)
	job.PayloadFingerprint = fp

	// 1. Producer IdempotencyKey check & atomic claim
	if job.IdempotencyKey != "" {
		win := job.IdempotencyWindow
		if win <= 0 {
			win = DefaultIdempotencyWindow
		}
		scope := idempotencyScopeKey(job.TenantID, job.Queue, job.IdempotencyKey)
		expNs := now.Add(win).UnixNano()
		selIdem := b.bind(fmt.Sprintf(`SELECT job_id, fingerprint, expires_ns FROM %s WHERE idem_scope = ?`, b.idemTable))
		insIdem := b.bind(fmt.Sprintf(`INSERT INTO %s (idem_scope, job_id, fingerprint, expires_ns) VALUES (?, ?, ?, ?)`, b.idemTable))
		delIdem := b.bind(fmt.Sprintf(`DELETE FROM %s WHERE idem_scope = ? AND expires_ns <= ?`, b.idemTable))

		for attempt := 0; attempt < 8; attempt++ {
			var existID, existFP string
			var existExp int64
			err := b.db.QueryRowContext(ctx, selIdem, scope).Scan(&existID, &existFP, &existExp)
			if err == nil {
				if now.UnixNano() < existExp {
					if existFP != fp {
						return Job{}, ErrIdempotencyConflict
					}
					if existing, found, gErr := b.GetJob(ctx, existID); gErr == nil && found {
						return existing, nil
					}
				} else {
					_, _ = b.db.ExecContext(ctx, delIdem, scope, now.UnixNano())
				}
			} else if !errors.Is(err, sql.ErrNoRows) {
				if isTransientSQLQueueBusy(err) {
					time.Sleep(time.Duration(attempt+1) * time.Millisecond)
					continue
				}
				return Job{}, err
			}
			if _, iErr := b.db.ExecContext(ctx, insIdem, scope, job.ID, fp, expNs); iErr == nil {
				break
			}
		}
	}

	// 2. Active DedupKey check
	dedupScope := ""
	if job.DedupKey != "" {
		dedupScope = dedupScopeKey(job.TenantID, job.DedupKey)
		qDedup := b.bind(fmt.Sprintf(`SELECT id, status FROM %s WHERE dedup_scope = ?`, b.jobsTable))
		rows, err := b.db.QueryContext(ctx, qDedup, dedupScope)
		if err != nil {
			return Job{}, err
		}
		activeDup := false
		for rows.Next() {
			var eid, est string
			if rows.Scan(&eid, &est) == nil && isJobActiveForDedup(JobStatus(est)) {
				activeDup = true
				break
			}
		}
		_ = rows.Close()
		if activeDup {
			return Job{}, ErrDuplicateJob
		}
	}

	seq, err := b.nextSeq(ctx)
	if err != nil {
		return Job{}, err
	}
	job.Seq = seq
	job.Status = StatusPending
	job.Attempts = 0
	job.CreatedAt = now
	job.UpdatedAt = now

	stored := job.Clone()
	raw, err := json.Marshal(&stored)
	if err != nil {
		return Job{}, err
	}

	insJob := b.bind(fmt.Sprintf(`INSERT INTO %s (id, queue_name, status, priority, seq, run_at_ns, lease_expires_ns, lease_epoch, lease_token, dedup_scope, payload) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, b.jobsTable))
	for attempt := 0; attempt < 8; attempt++ {
		_, err = b.db.ExecContext(ctx, insJob,
			stored.ID,
			stored.Queue,
			string(stored.Status),
			stored.Priority,
			int64(stored.Seq),
			stored.RunAt.UTC().UnixNano(),
			int64(0),
			int64(0),
			"",
			dedupScope,
			string(raw),
		)
		if err == nil {
			return stored, nil
		}
		if isTransientSQLQueueBusy(err) {
			time.Sleep(time.Duration(attempt+1) * time.Millisecond)
			continue
		}
		return Job{}, err
	}
	return Job{}, err
}

func (b *SQLBroker) reapExpiredSQLLeases(ctx context.Context, now time.Time) error {
	nowNs := now.UnixNano()
	selExp := b.bind(fmt.Sprintf(`SELECT id, lease_epoch, payload FROM %s WHERE status = ? AND lease_expires_ns > 0 AND lease_expires_ns <= ?`, b.jobsTable))
	rows, err := b.db.QueryContext(ctx, selExp, string(StatusRunning), nowNs)
	if err != nil {
		return err
	}
	type expiredItem struct {
		id         string
		leaseEpoch int64
		payload    string
	}
	var expired []expiredItem
	for rows.Next() {
		var it expiredItem
		if rows.Scan(&it.id, &it.leaseEpoch, &it.payload) == nil {
			expired = append(expired, it)
		}
	}
	_ = rows.Close()

	updReap := b.bind(fmt.Sprintf(`UPDATE %s SET status = ?, run_at_ns = ?, lease_expires_ns = 0, lease_token = ?, payload = ? WHERE id = ? AND status = ? AND lease_epoch = ?`, b.jobsTable))
	for _, it := range expired {
		var j Job
		if json.Unmarshal([]byte(it.payload), &j) != nil {
			continue
		}
		j.LeaseToken = ""
		j.LeaseExpiresAt = time.Time{}
		j.UpdatedAt = now
		if hasInFlightExternalEffect(j.Effects) {
			j.Status = StatusUncertain
			j.LastError = ErrUncertainOutcome.Error()
		} else if j.Attempts >= j.MaxAttempts {
			j.Status = StatusFailed
			if j.LastError == "" {
				j.LastError = "worker lease expired at max attempts"
			}
		} else {
			j.Status = StatusPending
			j.RunAt = now
		}
		raw, mErr := json.Marshal(&j)
		if mErr != nil {
			continue
		}
		_, _ = b.db.ExecContext(ctx, updReap,
			string(j.Status),
			j.RunAt.UTC().UnixNano(),
			"",
			string(raw),
			it.id,
			string(StatusRunning),
			it.leaseEpoch,
		)
	}
	return nil
}

func (b *SQLBroker) Reserve(ctx context.Context, queues []string, leaseDuration time.Duration) (Reservation, bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return Reservation{}, false, err
	}
	if leaseDuration <= 0 {
		leaseDuration = DefaultLeaseDuration
	}
	var allowed map[string]bool
	if len(queues) > 0 {
		allowed = make(map[string]bool, len(queues))
		for _, qn := range queues {
			if t := strings.TrimSpace(qn); t != "" {
				allowed[t] = true
			}
		}
	}

	selReady := b.bind(fmt.Sprintf(`SELECT id, queue_name, lease_epoch, payload FROM %s WHERE status = ? AND run_at_ns <= ? ORDER BY priority DESC, run_at_ns ASC, seq ASC`, b.jobsTable))
	updClaim := b.bind(fmt.Sprintf(`UPDATE %s SET status = ?, lease_epoch = ?, lease_token = ?, lease_expires_ns = ?, payload = ? WHERE id = ? AND status = ? AND lease_epoch = ?`, b.jobsTable))
	updExpire := b.bind(fmt.Sprintf(`UPDATE %s SET status = ?, payload = ? WHERE id = ? AND status = ? AND lease_epoch = ?`, b.jobsTable))

	for pass := 0; pass < 8; pass++ {
		now := b.now()
		_ = b.reapExpiredSQLLeases(ctx, now)

		rows, err := b.db.QueryContext(ctx, selReady, string(StatusPending), now.UnixNano())
		if err != nil {
			if isTransientSQLQueueBusy(err) {
				time.Sleep(time.Duration(pass+1) * time.Millisecond)
				continue
			}
			return Reservation{}, false, err
		}
		type sqlCand struct {
			id         string
			queueName  string
			leaseEpoch int64
			payload    string
		}
		var cands []sqlCand
		for rows.Next() {
			var c sqlCand
			if rows.Scan(&c.id, &c.queueName, &c.leaseEpoch, &c.payload) == nil {
				if allowed == nil || allowed[c.queueName] {
					cands = append(cands, c)
				}
			}
		}
		_ = rows.Close()
		if len(cands) == 0 {
			return Reservation{}, false, nil
		}

		contended := false
		for _, c := range cands {
			var j Job
			if json.Unmarshal([]byte(c.payload), &j) != nil {
				continue
			}
			claimNow := b.now()
			if !j.ExpiresAt.IsZero() && !claimNow.Before(j.ExpiresAt) {
				j.Status = StatusExpired
				j.ExpiredAt = claimNow
				j.UpdatedAt = claimNow
				if expBytes, mErr := json.Marshal(&j); mErr == nil {
					_, _ = b.db.ExecContext(ctx, updExpire, string(StatusExpired), string(expBytes), c.id, string(StatusPending), c.leaseEpoch)
				}
				continue
			}

			nextEpoch := uint64(c.leaseEpoch) + 1
			j.Status = StatusRunning
			j.Attempts++
			j.LeaseEpoch = nextEpoch
			j.LeaseToken = newLeaseToken()
			dur := j.LeaseDuration
			if dur <= 0 {
				dur = leaseDuration
			}
			j.LeaseDuration = dur
			j.LeaseExpiresAt = claimNow.Add(dur)
			j.HeartbeatAt = claimNow
			j.UpdatedAt = claimNow

			raw, mErr := json.Marshal(&j)
			if mErr != nil {
				return Reservation{}, false, mErr
			}
			res, uErr := b.db.ExecContext(ctx, updClaim,
				string(StatusRunning),
				int64(nextEpoch),
				j.LeaseToken,
				j.LeaseExpiresAt.UTC().UnixNano(),
				string(raw),
				c.id,
				string(StatusPending),
				c.leaseEpoch,
			)
			if uErr != nil {
				if isTransientSQLQueueBusy(uErr) {
					contended = true
					time.Sleep(time.Millisecond)
					continue
				}
				return Reservation{}, false, uErr
			}
			if n, _ := res.RowsAffected(); n == 1 {
				return Reservation{
					Job: j,
					Receipt: AttemptReceipt{
						JobID:          j.ID,
						Queue:          j.Queue,
						Attempt:        j.Attempts,
						LeaseEpoch:     j.LeaseEpoch,
						ResourceEpoch:  j.ResourceEpoch,
						LeaseToken:     j.LeaseToken,
						ReservedAt:     claimNow,
						LeaseExpiresAt: j.LeaseExpiresAt,
					},
				}, true, nil
			}
			contended = true
		}
		if !contended {
			return Reservation{}, false, nil
		}
	}
	return Reservation{}, false, nil
}

func (b *SQLBroker) VerifyLease(ctx context.Context, jobID string, leaseEpoch uint64, leaseToken string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	q := b.bind(fmt.Sprintf(`SELECT status, lease_epoch, lease_token, lease_expires_ns FROM %s WHERE id = ?`, b.jobsTable))
	var status, curTok string
	var curEp, expNs int64
	err := b.db.QueryRowContext(ctx, q, jobID).Scan(&status, &curEp, &curTok, &expNs)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrJobNotFound
	}
	if err != nil {
		return err
	}
	if JobStatus(status) == StatusCancelling {
		return ErrJobCancelled
	}
	if JobStatus(status) != StatusRunning || uint64(curEp) != leaseEpoch || curTok == "" || curTok != leaseToken {
		return ErrLeaseLost
	}
	if expNs > 0 && b.now().UnixNano() >= expNs {
		return ErrLeaseLost
	}
	return nil
}

func (b *SQLBroker) RenewLease(ctx context.Context, receipt AttemptReceipt, extension time.Duration) (AttemptReceipt, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if receipt.JobID == "" || receipt.LeaseEpoch == 0 || receipt.LeaseToken == "" {
		return AttemptReceipt{}, ErrLeaseLost
	}
	selQ := b.bind(fmt.Sprintf(`SELECT status, lease_epoch, lease_token, lease_expires_ns, payload FROM %s WHERE id = ?`, b.jobsTable))
	updQ := b.bind(fmt.Sprintf(`UPDATE %s SET lease_expires_ns = ?, payload = ? WHERE id = ? AND status = ? AND lease_epoch = ? AND lease_token = ?`, b.jobsTable))

	for attempt := 0; attempt < 8; attempt++ {
		var status, curTok, raw string
		var curEp, expNs int64
		err := b.db.QueryRowContext(ctx, selQ, receipt.JobID).Scan(&status, &curEp, &curTok, &expNs, &raw)
		if errors.Is(err, sql.ErrNoRows) {
			return AttemptReceipt{}, ErrJobNotFound
		}
		if err != nil {
			if isTransientSQLQueueBusy(err) {
				time.Sleep(time.Duration(attempt+1) * time.Millisecond)
				continue
			}
			return AttemptReceipt{}, err
		}
		now := b.now()
		if JobStatus(status) == StatusCancelling {
			return AttemptReceipt{}, ErrJobCancelled
		}
		if JobStatus(status) != StatusRunning || uint64(curEp) != receipt.LeaseEpoch || curTok != receipt.LeaseToken || (expNs > 0 && now.UnixNano() >= expNs) {
			return AttemptReceipt{}, ErrLeaseLost
		}
		var j Job
		if json.Unmarshal([]byte(raw), &j) != nil {
			return AttemptReceipt{}, ErrJobNotFound
		}
		ext := extension
		if ext <= 0 {
			ext = j.LeaseDuration
			if ext <= 0 {
				ext = DefaultLeaseDuration
			}
		}
		j.HeartbeatAt = now
		j.UpdatedAt = now
		j.LeaseExpiresAt = now.Add(ext)
		nextBytes, mErr := json.Marshal(&j)
		if mErr != nil {
			return AttemptReceipt{}, mErr
		}
		res, uErr := b.db.ExecContext(ctx, updQ, j.LeaseExpiresAt.UTC().UnixNano(), string(nextBytes), receipt.JobID, string(StatusRunning), curEp, receipt.LeaseToken)
		if uErr != nil {
			if isTransientSQLQueueBusy(uErr) {
				time.Sleep(time.Duration(attempt+1) * time.Millisecond)
				continue
			}
			return AttemptReceipt{}, uErr
		}
		if n, _ := res.RowsAffected(); n == 1 {
			upd := receipt
			upd.LeaseExpiresAt = j.LeaseExpiresAt
			return upd, nil
		}
	}
	return AttemptReceipt{}, ErrLeaseLost
}

func (b *SQLBroker) Ack(ctx context.Context, receipt AttemptReceipt) (AckResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if receipt.JobID == "" || receipt.LeaseEpoch == 0 || receipt.LeaseToken == "" {
		return AckResult{}, ErrLeaseLost
	}
	selQ := b.bind(fmt.Sprintf(`SELECT status, lease_epoch, lease_token, lease_expires_ns, payload FROM %s WHERE id = ?`, b.jobsTable))
	updQ := b.bind(fmt.Sprintf(`UPDATE %s SET status = ?, lease_expires_ns = 0, lease_token = ?, payload = ? WHERE id = ? AND lease_epoch = ? AND lease_token = ?`, b.jobsTable))

	for attempt := 0; attempt < 8; attempt++ {
		var status, curTok, raw string
		var curEp, expNs int64
		err := b.db.QueryRowContext(ctx, selQ, receipt.JobID).Scan(&status, &curEp, &curTok, &expNs, &raw)
		if errors.Is(err, sql.ErrNoRows) {
			return AckResult{}, ErrJobNotFound
		}
		if err != nil {
			if isTransientSQLQueueBusy(err) {
				time.Sleep(time.Duration(attempt+1) * time.Millisecond)
				continue
			}
			return AckResult{}, err
		}
		var j Job
		if json.Unmarshal([]byte(raw), &j) != nil {
			return AckResult{}, ErrJobNotFound
		}
		if JobStatus(status) == StatusCompleted && uint64(curEp) == receipt.LeaseEpoch {
			return AckResult{Job: j, AlreadyCompleted: true}, nil
		}
		now := b.now()
		if (JobStatus(status) != StatusRunning && JobStatus(status) != StatusCancelling) || uint64(curEp) != receipt.LeaseEpoch || curTok == "" || curTok != receipt.LeaseToken || (expNs > 0 && now.UnixNano() >= expNs) {
			return AckResult{}, ErrLeaseLost
		}
		wasCancelling := JobStatus(status) == StatusCancelling
		j.Status = StatusCompleted
		j.Progress = 100
		j.LastError = ""
		j.CompletedAt = now
		j.UpdatedAt = now
		j.LeaseToken = ""
		j.LeaseExpiresAt = time.Time{}
		j.AttemptHistory = append(j.AttemptHistory, JobAttemptRecord{
			Attempt:    j.Attempts,
			LeaseEpoch: receipt.LeaseEpoch,
			Outcome:    "completed",
			StartedAt:  receipt.ReservedAt,
			FinishedAt: now,
		})
		nextBytes, mErr := json.Marshal(&j)
		if mErr != nil {
			return AckResult{}, mErr
		}
		res, uErr := b.db.ExecContext(ctx, updQ, string(StatusCompleted), "", string(nextBytes), receipt.JobID, curEp, receipt.LeaseToken)
		if uErr != nil {
			if isTransientSQLQueueBusy(uErr) {
				time.Sleep(time.Duration(attempt+1) * time.Millisecond)
				continue
			}
			return AckResult{}, uErr
		}
		if n, _ := res.RowsAffected(); n == 1 {
			return AckResult{Job: j, CompletedDespiteCancel: wasCancelling}, nil
		}
	}
	return AckResult{}, ErrLeaseLost
}

func (b *SQLBroker) Nack(ctx context.Context, receipt AttemptReceipt, opts NackOptions) (Job, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if receipt.JobID == "" || receipt.LeaseEpoch == 0 || receipt.LeaseToken == "" {
		return Job{}, ErrLeaseLost
	}
	reason := strings.TrimSpace(opts.Reason)
	if reason == "" {
		reason = "negative acknowledgement by worker"
	}
	selQ := b.bind(fmt.Sprintf(`SELECT status, lease_epoch, lease_token, lease_expires_ns, payload FROM %s WHERE id = ?`, b.jobsTable))
	updQ := b.bind(fmt.Sprintf(`UPDATE %s SET status = ?, run_at_ns = ?, lease_expires_ns = 0, lease_token = ?, payload = ? WHERE id = ? AND lease_epoch = ? AND lease_token = ?`, b.jobsTable))

	for attempt := 0; attempt < 8; attempt++ {
		var status, curTok, raw string
		var curEp, expNs int64
		err := b.db.QueryRowContext(ctx, selQ, receipt.JobID).Scan(&status, &curEp, &curTok, &expNs, &raw)
		if errors.Is(err, sql.ErrNoRows) {
			return Job{}, ErrJobNotFound
		}
		if err != nil {
			if isTransientSQLQueueBusy(err) {
				time.Sleep(time.Duration(attempt+1) * time.Millisecond)
				continue
			}
			return Job{}, err
		}
		now := b.now()
		if (JobStatus(status) != StatusRunning && JobStatus(status) != StatusCancelling) || uint64(curEp) != receipt.LeaseEpoch || curTok == "" || curTok != receipt.LeaseToken || (expNs > 0 && now.UnixNano() >= expNs) {
			return Job{}, ErrLeaseLost
		}
		var j Job
		if json.Unmarshal([]byte(raw), &j) != nil {
			return Job{}, ErrJobNotFound
		}
		j.LeaseToken = ""
		j.LeaseExpiresAt = time.Time{}
		j.UpdatedAt = now
		j.LastError = reason

		outcome := "retried"
		if opts.Uncertain {
			j.Status = StatusUncertain
			outcome = "uncertain"
		} else if !j.ExpiresAt.IsZero() && !now.Before(j.ExpiresAt) {
			j.Status = StatusExpired
			j.ExpiredAt = now
			outcome = "expired"
		} else if opts.DeferAttempt {
			if j.Attempts > 0 {
				j.Attempts--
			}
			j.Status = StatusPending
			j.RunAt = now.Add(max(opts.RetryDelay, 0))
			outcome = "deferred"
		} else if !opts.Permanent && j.Attempts < j.MaxAttempts {
			j.Status = StatusPending
			delay := opts.RetryDelay
			if delay <= 0 {
				delay = 25 * time.Millisecond
			}
			j.RunAt = now.Add(delay)
		} else {
			j.Status = StatusFailed
			outcome = "failed"
		}
		j.AttemptHistory = append(j.AttemptHistory, JobAttemptRecord{
			Attempt:    receipt.Attempt,
			LeaseEpoch: receipt.LeaseEpoch,
			Outcome:    outcome,
			Error:      reason,
			StartedAt:  receipt.ReservedAt,
			FinishedAt: now,
		})
		nextBytes, mErr := json.Marshal(&j)
		if mErr != nil {
			return Job{}, mErr
		}
		res, uErr := b.db.ExecContext(ctx, updQ, string(j.Status), j.RunAt.UTC().UnixNano(), "", string(nextBytes), receipt.JobID, curEp, receipt.LeaseToken)
		if uErr != nil {
			if isTransientSQLQueueBusy(uErr) {
				time.Sleep(time.Duration(attempt+1) * time.Millisecond)
				continue
			}
			return Job{}, uErr
		}
		if n, _ := res.RowsAffected(); n == 1 {
			return j, nil
		}
	}
	return Job{}, ErrLeaseLost
}

func (b *SQLBroker) GetJob(ctx context.Context, jobID string) (Job, bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	q := b.bind(fmt.Sprintf(`SELECT payload FROM %s WHERE id = ?`, b.jobsTable))
	var raw string
	err := b.db.QueryRowContext(ctx, q, strings.TrimSpace(jobID)).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return Job{}, false, nil
	}
	if err != nil {
		return Job{}, false, err
	}
	var j Job
	if err := json.Unmarshal([]byte(raw), &j); err != nil {
		return Job{}, false, err
	}
	return j, true, nil
}

func (b *SQLBroker) ListJobs(ctx context.Context, statusFilter JobStatus) ([]Job, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	var (
		rows *sql.Rows
		err  error
	)
	if statusFilter == "" {
		q := fmt.Sprintf(`SELECT payload FROM %s ORDER BY seq DESC`, b.jobsTable)
		rows, err = b.db.QueryContext(ctx, q)
	} else {
		q := b.bind(fmt.Sprintf(`SELECT payload FROM %s WHERE status = ? ORDER BY seq DESC`, b.jobsTable))
		rows, err = b.db.QueryContext(ctx, q, string(statusFilter))
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var out []Job
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var j Job
		if json.Unmarshal([]byte(raw), &j) == nil {
			out = append(out, j)
		}
	}
	return out, rows.Err()
}

func (b *SQLBroker) ReplayJob(ctx context.Context, jobID string) (Job, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	selQ := b.bind(fmt.Sprintf(`SELECT status, lease_epoch, payload FROM %s WHERE id = ?`, b.jobsTable))
	updQ := b.bind(fmt.Sprintf(`UPDATE %s SET status = ?, seq = ?, run_at_ns = ?, lease_expires_ns = 0, lease_token = ?, payload = ? WHERE id = ? AND status = ? AND lease_epoch = ?`, b.jobsTable))

	for attempt := 0; attempt < 8; attempt++ {
		var status, raw string
		var curEp int64
		err := b.db.QueryRowContext(ctx, selQ, jobID).Scan(&status, &curEp, &raw)
		if errors.Is(err, sql.ErrNoRows) {
			return Job{}, ErrJobNotFound
		}
		if err != nil {
			if isTransientSQLQueueBusy(err) {
				time.Sleep(time.Duration(attempt+1) * time.Millisecond)
				continue
			}
			return Job{}, err
		}
		st := JobStatus(status)
		if st != StatusFailed && st != StatusCancelled && st != StatusExpired {
			return Job{}, fmt.Errorf("queue: job %q is in status %q (only failed, cancelled, or expired jobs can be replayed)", jobID, st)
		}
		var j Job
		if json.Unmarshal([]byte(raw), &j) != nil {
			return Job{}, ErrJobNotFound
		}
		now := b.now()
		seq, _ := b.nextSeq(ctx)
		j.Status = StatusPending
		j.Attempts = 0
		j.ReplayCount++
		j.LastError = ""
		j.RunAt = now
		j.UpdatedAt = now
		if seq > 0 {
			j.Seq = seq
		}
		nextBytes, mErr := json.Marshal(&j)
		if mErr != nil {
			return Job{}, mErr
		}
		res, uErr := b.db.ExecContext(ctx, updQ, string(StatusPending), int64(j.Seq), now.UnixNano(), "", string(nextBytes), jobID, status, curEp)
		if uErr != nil {
			if isTransientSQLQueueBusy(uErr) {
				time.Sleep(time.Duration(attempt+1) * time.Millisecond)
				continue
			}
			return Job{}, uErr
		}
		if n, _ := res.RowsAffected(); n == 1 {
			return j, nil
		}
	}
	return Job{}, errors.New("queue: exceeded SQL ReplayJob retries")
}

func (b *SQLBroker) BrokerStats(ctx context.Context) (QueueStats, error) {
	jobs, err := b.ListJobs(ctx, "")
	if err != nil {
		return QueueStats{}, err
	}
	now := b.now()
	st := QueueStats{
		Queues:         make(map[string]int),
		StorageHealthy: true,
	}
	for _, j := range jobs {
		switch j.Status {
		case StatusPending:
			qn := j.Queue
			if qn == "" {
				qn = "default"
			}
			st.Queues[qn]++
			if now.Before(j.RunAt) {
				st.Scheduled++
			} else {
				st.Pending++
			}
		case StatusRunning:
			st.Running++
		case StatusCompleted:
			st.Completed++
			st.TotalProcessed++
		case StatusFailed:
			st.Failed++
			st.TotalFailed++
		case StatusCancelled:
			st.Cancelled++
		case StatusExpired:
			st.Expired++
		case StatusUncertain:
			st.Uncertain++
		}
	}
	return st, nil
}
