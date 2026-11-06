package mail

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// EventKind identifies the lifecycle stage of a MailEvent.
type EventKind string

const (
	EventQueued       EventKind = "mail.queued"
	EventSent         EventKind = "mail.sent"
	EventSendFailed   EventKind = "mail.send_failed"
	EventRetrying     EventKind = "mail.retrying"
	EventDeadLettered EventKind = "mail.dead_lettered"
	EventCancelled    EventKind = "mail.cancelled"
	EventRecovered    EventKind = "mail.recovered"
)

// MailEvent carries structured diagnostic and telemetry metadata without exposing
// SMTP passwords, raw message bodies, or unmasked recipient addresses unless inspected directly.
type MailEvent struct {
	Kind           EventKind      `json:"kind"`
	MessageID      string         `json:"message_id,omitempty"`
	JobID          string         `json:"job_id,omitempty"`
	RecipientCount int            `json:"recipient_count"`
	AcceptedCount  int            `json:"accepted_count"`
	RejectedCount  int            `json:"rejected_count"`
	Duration       time.Duration  `json:"duration"`
	Status         DeliveryStatus `json:"status"`
	Error          string         `json:"error,omitempty"`
	Timestamp      time.Time      `json:"timestamp"`
}

// ObserverFunc receives structured MailEvent notifications.
type ObserverFunc func(event MailEvent)

func (c *SMTPClient) emitEvent(kind EventKind, msgID, jobID string, rcptCount, accCount, rejCount int, dur time.Duration, status DeliveryStatus, err error) {
	if c.opts.Observer == nil {
		return
	}
	errStr := ""
	if err != nil {
		errStr = err.Error()
	}
	c.opts.Observer(MailEvent{
		Kind:           kind,
		MessageID:      msgID,
		JobID:          jobID,
		RecipientCount: rcptCount,
		AcceptedCount:  accCount,
		RejectedCount:  rejCount,
		Duration:       dur,
		Status:         status,
		Error:          errStr,
		Timestamp:      time.Now().UTC(),
	})
}

// MaskEmailAddress masks the local part of an email address for privacy-safe logging
// (e.g., "alice@example.org" -> "a***e@example.org").
func MaskEmailAddress(raw string) string {
	clean, err := parseCleanAddr(raw)
	if err != nil {
		return "[invalid-email]"
	}
	at := strings.LastIndexByte(clean, '@')
	if at <= 0 {
		return "***"
	}
	local := clean[:at]
	domain := clean[at+1:]
	if len(local) <= 2 {
		return local[:1] + "***@" + domain
	}
	return local[:1] + "***" + local[len(local)-1:] + "@" + domain
}

// ============================================================================
// Durable & In-Memory Background Mail Queue (MailQueue)
// ============================================================================

// QueueConfig configures a background MailQueue.
type QueueConfig struct {
	Transport      Transport
	SpoolDir       string // Optional directory for durable crash-recoverable disk persistence
	Concurrency    int
	MaxPending     int
	MaxAttempts    int
	BaseRetryDelay time.Duration
	PollInterval   time.Duration
	Observer       ObserverFunc
}

// QueuedMailJob represents a durable queued email delivery task and its recipient-level state.
type QueuedMailJob struct {
	ID                  string         `json:"id"`
	Message             Message        `json:"message"`
	Status              DeliveryStatus `json:"status"`
	Attempts            int            `json:"attempts"`
	MaxAttempts         int            `json:"max_attempts"`
	SendAt              time.Time      `json:"send_at"`
	CreatedAt           time.Time      `json:"created_at"`
	UpdatedAt           time.Time      `json:"updated_at"`
	AcceptedRecipients  []string       `json:"accepted_recipients,omitempty"`
	RemainingRecipients []string       `json:"remaining_recipients"`
	LastError           string         `json:"last_error,omitempty"`
	LastReceipt         *SendReceipt   `json:"last_receipt,omitempty"`
}

// QueueStats summarizes current MailQueue depth and cumulative delivery outcomes.
type QueueStats struct {
	PendingCount       int    `json:"pending_count"`
	ScheduledCount     int    `json:"scheduled_count"`
	AttemptingCount    int    `json:"attempting_count"`
	RelayAcceptedCount uint64 `json:"relay_accepted_count"`
	DeadLetterCount    int    `json:"dead_letter_count"`
	AmbiguousCount     int    `json:"ambiguous_count"`
	TotalRetries       uint64 `json:"total_retries"`
}

// MailQueue provides bounded, backpressure-aware, crash-recoverable background email delivery
// with recipient-subset retry logic so partial deliveries never duplicate already-accepted recipients.
type MailQueue struct {
	cfg            QueueConfig
	spoolDir       string
	mu             sync.Mutex
	jobs           map[string]*QueuedMailJob
	idempotencyMap map[string]string
	wakeCh         chan struct{}
	stopCh         chan struct{}
	started        bool
	closed         bool
	wg             sync.WaitGroup
	acceptedTotal  atomic.Uint64
	retriesTotal   atomic.Uint64
}

// NewMailQueue initializes a MailQueue (and recovers any persisted spool jobs if SpoolDir is set).
// Importing or constructing MailQueue does not start background goroutines until Start(ctx) is called.
func NewMailQueue(cfg QueueConfig) (*MailQueue, error) {
	if cfg.Transport == nil {
		return nil, errors.New("mail: QueueConfig.Transport is required")
	}
	if cfg.Concurrency <= 0 {
		cfg.Concurrency = 2
	}
	if cfg.MaxPending <= 0 {
		cfg.MaxPending = 1000
	}
	if cfg.MaxAttempts <= 0 {
		cfg.MaxAttempts = 3
	}
	if cfg.BaseRetryDelay <= 0 {
		cfg.BaseRetryDelay = 25 * time.Millisecond
	}
	if cfg.PollInterval <= 0 {
		cfg.PollInterval = 20 * time.Millisecond
	}

	var absSpool string
	if strings.TrimSpace(cfg.SpoolDir) != "" {
		var err error
		absSpool, err = filepath.Abs(filepath.Clean(cfg.SpoolDir))
		if err != nil {
			return nil, err
		}
		if err := os.MkdirAll(absSpool, 0o700); err != nil {
			return nil, err
		}
	}

	mq := &MailQueue{
		cfg:            cfg,
		spoolDir:       absSpool,
		jobs:           make(map[string]*QueuedMailJob),
		idempotencyMap: make(map[string]string),
		wakeCh:         make(chan struct{}, 1),
		stopCh:         make(chan struct{}),
	}
	if absSpool != "" {
		if _, err := mq.Recover(); err != nil {
			return nil, err
		}
	}
	return mq, nil
}

// Recover reloads persisted jobs from SpoolDir after a process restart.
// Jobs that were interrupted mid-transmission (`StatusAttempting`) are safely transitioned:
// if `AmbiguousPostData` was set, they remain in `StatusAmbiguousPostData` for operator review;
// otherwise they are re-queued (`StatusQueued`) targeting only `RemainingRecipients`.
func (mq *MailQueue) Recover() (int, error) {
	if mq.spoolDir == "" {
		return 0, nil
	}
	entries, err := os.ReadDir(mq.spoolDir)
	if err != nil {
		return 0, err
	}
	mq.mu.Lock()
	defer mq.mu.Unlock()

	recovered := 0
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") || strings.HasSuffix(e.Name(), ".tmp") {
			continue
		}
		fullPath := filepath.Join(mq.spoolDir, e.Name())
		raw, rerr := os.ReadFile(fullPath)
		if rerr != nil {
			continue
		}
		var job QueuedMailJob
		if uerr := json.Unmarshal(raw, &job); uerr != nil || job.ID == "" {
			continue
		}
		if job.Status == StatusAttempting {
			if job.LastReceipt != nil && job.LastReceipt.AmbiguousPostData {
				job.Status = StatusAmbiguousPostData
			} else {
				job.Status = StatusQueued
			}
			job.UpdatedAt = time.Now().UTC()
			_ = mq.persistJobLocked(&job)
		}
		mq.jobs[job.ID] = &job
		if job.Message.IdempotencyKey != "" {
			mq.idempotencyMap[job.Message.IdempotencyKey] = job.ID
		}
		recovered++
		mq.emitEvent(EventRecovered, &job, 0, nil)
	}
	return recovered, nil
}

func (mq *MailQueue) persistJobLocked(job *QueuedMailJob) error {
	if mq.spoolDir == "" {
		return nil
	}
	data, err := json.MarshalIndent(job, "", "  ")
	if err != nil {
		return err
	}
	target := filepath.Join(mq.spoolDir, job.ID+".json")
	return writeFileAtomic(target, data)
}

func newMailJobID() string {
	var b [10]byte
	_, _ = rand.Read(b[:])
	return "mjob_" + hex.EncodeToString(b[:])
}

// Enqueue validates msg and schedules it for immediate background delivery.
func (mq *MailQueue) Enqueue(ctx context.Context, msg Message) (string, error) {
	return mq.EnqueueAt(ctx, msg, time.Now().UTC())
}

// EnqueueAt validates msg and schedules it for background delivery at sendAt.
func (mq *MailQueue) EnqueueAt(ctx context.Context, msg Message, sendAt time.Time) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	_, rcpts, err := msg.Validate()
	if err != nil {
		return "", err
	}
	// Materialize any Reader-based attachments into Data so the queued job is self-contained and durable
	for i := range msg.Attachments {
		if msg.Attachments[i].Reader != nil && len(msg.Attachments[i].Data) == 0 {
			var buf bytes.Buffer
			if err := writeBase64Stream(&buf, msg.Attachments[i].Reader, msg.MaxAttachmentBytes); err != nil {
				return "", err
			}
			decoded, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(buf.String(), "\r\n", ""))
			if err != nil {
				return "", err
			}
			msg.Attachments[i].Data = decoded
			msg.Attachments[i].Reader = nil
		}
	}

	now := time.Now().UTC()
	if sendAt.IsZero() {
		sendAt = now
	} else {
		sendAt = sendAt.UTC()
	}

	mq.mu.Lock()
	if mq.closed {
		mq.mu.Unlock()
		return "", errors.New("mail: queue is closed")
	}
	if msg.IdempotencyKey != "" {
		if existingID, exists := mq.idempotencyMap[msg.IdempotencyKey]; exists {
			mq.mu.Unlock()
			return existingID, ErrDuplicateMessage
		}
	}
	pending := 0
	for _, j := range mq.jobs {
		if j.Status == StatusQueued || j.Status == StatusScheduled || j.Status == StatusDeferredRetry || j.Status == StatusAttempting {
			pending++
		}
	}
	if pending >= mq.cfg.MaxPending {
		mq.mu.Unlock()
		return "", ErrQueueFull
	}

	status := StatusQueued
	if sendAt.After(now) {
		status = StatusScheduled
	}
	jobID := newMailJobID()
	job := &QueuedMailJob{
		ID:                  jobID,
		Message:             msg,
		Status:              status,
		Attempts:            0,
		MaxAttempts:         mq.cfg.MaxAttempts,
		SendAt:              sendAt,
		CreatedAt:           now,
		UpdatedAt:           now,
		RemainingRecipients: append([]string(nil), rcpts...),
	}
	if err := mq.persistJobLocked(job); err != nil {
		mq.mu.Unlock()
		return "", err
	}
	mq.jobs[jobID] = job
	if msg.IdempotencyKey != "" {
		mq.idempotencyMap[msg.IdempotencyKey] = jobID
	}
	mq.mu.Unlock()

	mq.emitEvent(EventQueued, job, 0, nil)
	mq.signalWake()
	return jobID, nil
}

func (mq *MailQueue) signalWake() {
	select {
	case mq.wakeCh <- struct{}{}:
	default:
	}
}

// Start launches the configured background worker goroutines.
func (mq *MailQueue) Start(ctx context.Context) {
	mq.mu.Lock()
	if mq.started || mq.closed {
		mq.mu.Unlock()
		return
	}
	mq.started = true
	workers := mq.cfg.Concurrency
	mq.mu.Unlock()

	for i := 0; i < workers; i++ {
		mq.wg.Add(1)
		go mq.workerLoop(ctx)
	}
}

// Shutdown stops background workers and waits for in-flight deliveries to finish or ctx to expire.
func (mq *MailQueue) Shutdown(ctx context.Context) error {
	mq.mu.Lock()
	if !mq.closed {
		mq.closed = true
		close(mq.stopCh)
	}
	mq.mu.Unlock()

	done := make(chan struct{})
	go func() {
		mq.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (mq *MailQueue) workerLoop(ctx context.Context) {
	defer mq.wg.Done()
	ticker := time.NewTicker(mq.cfg.PollInterval)
	defer ticker.Stop()

	for {
		for mq.ProcessOne(ctx) {
		}
		select {
		case <-ctx.Done():
			return
		case <-mq.stopCh:
			return
		case <-mq.wakeCh:
		case <-ticker.C:
		}
	}
}

// ProcessOne claims and executes the next ready QueuedMailJob synchronously, returning true if a job was processed.
func (mq *MailQueue) ProcessOne(ctx context.Context) bool {
	if err := ctx.Err(); err != nil {
		return false
	}
	now := time.Now().UTC()

	mq.mu.Lock()
	if mq.closed {
		mq.mu.Unlock()
		return false
	}
	var candidate *QueuedMailJob
	for _, j := range mq.jobs {
		if (j.Status == StatusQueued || j.Status == StatusScheduled || j.Status == StatusDeferredRetry) && !j.SendAt.After(now) {
			if candidate == nil || j.SendAt.Before(candidate.SendAt) || (j.SendAt.Equal(candidate.SendAt) && j.CreatedAt.Before(candidate.CreatedAt)) {
				candidate = j
			}
		}
	}
	if candidate == nil {
		mq.mu.Unlock()
		return false
	}

	candidate.Status = StatusAttempting
	candidate.Attempts++
	candidate.UpdatedAt = now
	_ = mq.persistJobLocked(candidate)

	// Prepare copy of Message with EnvelopeTo restricted to RemainingRecipients!
	msgCopy := candidate.Message
	msgCopy.EnvelopeTo = append([]string(nil), candidate.RemainingRecipients...)
	jobID := candidate.ID
	attemptNum := candidate.Attempts
	maxAttempts := candidate.MaxAttempts
	mq.mu.Unlock()

	started := time.Now()
	receipt, sendErr := mq.cfg.Transport.SendMessage(ctx, &msgCopy)
	dur := time.Since(started)

	mq.mu.Lock()
	job, exists := mq.jobs[jobID]
	if !exists || job.Status == StatusCancelled {
		mq.mu.Unlock()
		return true
	}
	job.UpdatedAt = time.Now().UTC()
	job.LastReceipt = receipt

	// Record any newly accepted recipients so they are never re-sent on future retries!
	if receipt != nil && len(receipt.AcceptedRecipients) > 0 {
		accSet := make(map[string]bool, len(job.AcceptedRecipients)+len(receipt.AcceptedRecipients))
		for _, a := range job.AcceptedRecipients {
			accSet[strings.ToLower(a)] = true
		}
		for _, a := range receipt.AcceptedRecipients {
			lower := strings.ToLower(a)
			if !accSet[lower] {
				accSet[lower] = true
				job.AcceptedRecipients = append(job.AcceptedRecipients, a)
			}
		}
	}

	// Determine which recipients still need retry (only transient 4xx or network failures, never 5xx!)
	var stillRemaining []string
	var hadPermanentRej bool
	if receipt != nil && len(receipt.RecipientOutcomes) > 0 {
		for _, ro := range receipt.RecipientOutcomes {
			if ro.Accepted {
				continue
			}
			if ro.Classification == FailurePermanent5xx {
				hadPermanentRej = true
				continue
			}
			stillRemaining = append(stillRemaining, ro.Address)
		}
	} else if sendErr != nil {
		stillRemaining = job.RemainingRecipients
	}

	if sendErr == nil {
		job.RemainingRecipients = nil
		job.Status = StatusRelayAccepted
		job.LastError = ""
		_ = mq.persistJobLocked(job)
		mq.acceptedTotal.Add(1)
		mq.mu.Unlock()
		mq.emitEvent(EventSent, job, dur, nil)
		return true
	}

	job.LastError = sendErr.Error()
	if receipt != nil && receipt.AmbiguousPostData {
		// Never auto-retry ambiguous post-DATA outcomes to avoid duplicate delivery blasts
		job.Status = StatusAmbiguousPostData
		_ = mq.persistJobLocked(job)
		mq.mu.Unlock()
		mq.emitEvent(EventDeadLettered, job, dur, sendErr)
		return true
	}

	isPerm := errors.Is(sendErr, ErrHeaderInjection) ||
		errors.Is(sendErr, ErrInvalidMessage) ||
		errors.Is(sendErr, ErrMessageTooLarge) ||
		(receipt != nil && receipt.Classification == FailurePermanent5xx && len(stillRemaining) == 0) ||
		(hadPermanentRej && len(stillRemaining) == 0)

	if isPerm || attemptNum >= maxAttempts || len(stillRemaining) == 0 {
		job.RemainingRecipients = stillRemaining
		if len(job.AcceptedRecipients) > 0 && len(stillRemaining) == 0 && !hadPermanentRej {
			job.Status = StatusRelayAccepted
		} else {
			job.Status = StatusFailedPermanent
		}
		_ = mq.persistJobLocked(job)
		mq.mu.Unlock()
		mq.emitEvent(EventDeadLettered, job, dur, sendErr)
		return true
	}

	// Schedule exponential backoff retry for remaining transient recipients only
	job.RemainingRecipients = stillRemaining
	backoff := mq.cfg.BaseRetryDelay * time.Duration(1<<(attemptNum-1))
	job.SendAt = time.Now().UTC().Add(backoff)
	job.Status = StatusDeferredRetry
	_ = mq.persistJobLocked(job)
	mq.retriesTotal.Add(1)
	mq.mu.Unlock()

	mq.emitEvent(EventRetrying, job, dur, sendErr)
	return true
}

// Inspect returns a copy of the QueuedMailJob for jobID.
func (mq *MailQueue) Inspect(jobID string) (QueuedMailJob, bool) {
	mq.mu.Lock()
	defer mq.mu.Unlock()
	j, ok := mq.jobs[jobID]
	if !ok {
		return QueuedMailJob{}, false
	}
	return cloneQueuedJob(j), true
}

// ListJobs returns all jobs in deterministic CreatedAt order.
func (mq *MailQueue) ListJobs() []QueuedMailJob {
	mq.mu.Lock()
	defer mq.mu.Unlock()
	out := make([]QueuedMailJob, 0, len(mq.jobs))
	for _, j := range mq.jobs {
		out = append(out, cloneQueuedJob(j))
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].CreatedAt.Before(out[j].CreatedAt)
	})
	return out
}

// DeadLetters returns all permanently failed or ambiguous post-DATA jobs.
func (mq *MailQueue) DeadLetters() []QueuedMailJob {
	mq.mu.Lock()
	defer mq.mu.Unlock()
	var out []QueuedMailJob
	for _, j := range mq.jobs {
		if j.Status == StatusFailedPermanent || j.Status == StatusAmbiguousPostData {
			out = append(out, cloneQueuedJob(j))
		}
	}
	return out
}

// Cancel cancels a queued, scheduled, or deferred job before it is transmitted.
func (mq *MailQueue) Cancel(jobID string) error {
	mq.mu.Lock()
	j, ok := mq.jobs[jobID]
	if !ok {
		mq.mu.Unlock()
		return errors.New("mail: job not found")
	}
	if j.Status == StatusRelayAccepted {
		mq.mu.Unlock()
		return errors.New("mail: cannot cancel already accepted job")
	}
	j.Status = StatusCancelled
	j.UpdatedAt = time.Now().UTC()
	_ = mq.persistJobLocked(j)
	mq.mu.Unlock()
	mq.emitEvent(EventCancelled, j, 0, nil)
	return nil
}

// RetryDeadLetter resets a dead-lettered job back to StatusQueued for another delivery attempt.
func (mq *MailQueue) RetryDeadLetter(jobID string) error {
	mq.mu.Lock()
	j, ok := mq.jobs[jobID]
	if !ok {
		mq.mu.Unlock()
		return errors.New("mail: job not found")
	}
	if j.Status != StatusFailedPermanent && j.Status != StatusAmbiguousPostData {
		mq.mu.Unlock()
		return fmt.Errorf("mail: job %s is in status %s, not dead-lettered", jobID, j.Status)
	}
	if len(j.RemainingRecipients) == 0 {
		_, rcpts, _ := j.Message.Validate()
		j.RemainingRecipients = rcpts
	}
	j.Status = StatusQueued
	j.Attempts = 0
	j.SendAt = time.Now().UTC()
	j.UpdatedAt = j.SendAt
	_ = mq.persistJobLocked(j)
	mq.mu.Unlock()
	mq.signalWake()
	return nil
}

// Stats returns a point-in-time snapshot of queue metrics.
func (mq *MailQueue) Stats() QueueStats {
	mq.mu.Lock()
	defer mq.mu.Unlock()
	var st QueueStats
	st.RelayAcceptedCount = mq.acceptedTotal.Load()
	st.TotalRetries = mq.retriesTotal.Load()
	for _, j := range mq.jobs {
		switch j.Status {
		case StatusQueued, StatusDeferredRetry:
			st.PendingCount++
		case StatusScheduled:
			st.ScheduledCount++
		case StatusAttempting:
			st.AttemptingCount++
		case StatusFailedPermanent:
			st.DeadLetterCount++
		case StatusAmbiguousPostData:
			st.AmbiguousCount++
		}
	}
	return st
}

func cloneQueuedJob(j *QueuedMailJob) QueuedMailJob {
	cp := *j
	cp.AcceptedRecipients = append([]string(nil), j.AcceptedRecipients...)
	cp.RemainingRecipients = append([]string(nil), j.RemainingRecipients...)
	return cp
}

func (mq *MailQueue) emitEvent(kind EventKind, job *QueuedMailJob, dur time.Duration, err error) {
	if mq.cfg.Observer == nil || job == nil {
		return
	}
	mq.mu.Lock()
	errStr := job.LastError
	if err != nil {
		errStr = err.Error()
	}
	ev := MailEvent{
		Kind:           kind,
		MessageID:      job.Message.MessageID,
		JobID:          job.ID,
		RecipientCount: len(job.AcceptedRecipients) + len(job.RemainingRecipients),
		AcceptedCount:  len(job.AcceptedRecipients),
		RejectedCount:  len(job.RemainingRecipients),
		Duration:       dur,
		Status:         job.Status,
		Error:          errStr,
		Timestamp:      time.Now().UTC(),
	}
	mq.mu.Unlock()
	mq.cfg.Observer(ev)
}
