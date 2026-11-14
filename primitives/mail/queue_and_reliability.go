package mail

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// ErrSuppressedRecipient indicates all target recipients are on the queue's SuppressionList.
var ErrSuppressedRecipient = errors.New("mail: recipient address is suppressed")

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
	EventBounced      EventKind = "mail.bounced"
	EventComplained   EventKind = "mail.complained"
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

// SuppressionEntry records why and when an email address was suppressed from future sends.
type SuppressionEntry struct {
	Address        string     `json:"address"`
	Reason         BounceKind `json:"reason"`
	DiagnosticCode string     `json:"diagnostic_code,omitempty"`
	MessageID      string     `json:"message_id,omitempty"`
	CreatedAt      time.Time  `json:"created_at"`
}

// SuppressionList maintains a thread-safe set of suppressed recipient addresses populated by
// hard bounces, abuse complaints, or explicit operator additions.
type SuppressionList struct {
	mu      sync.RWMutex
	entries map[string]SuppressionEntry
}

// NewSuppressionList creates an empty thread-safe SuppressionList.
func NewSuppressionList() *SuppressionList {
	return &SuppressionList{
		entries: make(map[string]SuppressionEntry),
	}
}

// Add inserts or updates a suppressed recipient address.
func (sl *SuppressionList) Add(entry SuppressionEntry) {
	if sl == nil {
		return
	}
	clean, err := parseCleanAddr(entry.Address)
	if err != nil {
		clean = strings.TrimSpace(entry.Address)
	}
	if clean == "" {
		return
	}
	entry.Address = clean
	if entry.CreatedAt.IsZero() {
		entry.CreatedAt = time.Now().UTC()
	}
	sl.mu.Lock()
	if sl.entries == nil {
		sl.entries = make(map[string]SuppressionEntry)
	}
	sl.entries[strings.ToLower(clean)] = entry
	sl.mu.Unlock()
}

// Remove deletes address from the SuppressionList.
func (sl *SuppressionList) Remove(address string) {
	if sl == nil {
		return
	}
	clean, err := parseCleanAddr(address)
	if err != nil {
		clean = strings.TrimSpace(address)
	}
	sl.mu.Lock()
	delete(sl.entries, strings.ToLower(clean))
	sl.mu.Unlock()
}

// IsSuppressed reports whether address is currently suppressed.
func (sl *SuppressionList) IsSuppressed(address string) bool {
	_, ok := sl.Lookup(address)
	return ok
}

// Lookup returns the SuppressionEntry for address if suppressed.
func (sl *SuppressionList) Lookup(address string) (SuppressionEntry, bool) {
	if sl == nil {
		return SuppressionEntry{}, false
	}
	clean, err := parseCleanAddr(address)
	if err != nil {
		clean = strings.TrimSpace(address)
	}
	sl.mu.RLock()
	entry, ok := sl.entries[strings.ToLower(clean)]
	sl.mu.RUnlock()
	return entry, ok
}

// Entries returns a deterministic snapshot of all suppressed addresses.
func (sl *SuppressionList) Entries() []SuppressionEntry {
	if sl == nil {
		return nil
	}
	sl.mu.RLock()
	out := make([]SuppressionEntry, 0, len(sl.entries))
	for _, e := range sl.entries {
		out = append(out, e)
	}
	sl.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool {
		return strings.ToLower(out[i].Address) < strings.ToLower(out[j].Address)
	})
	return out
}

// QueueConfig configures a background MailQueue.
type QueueConfig struct {
	Transport       Transport
	SpoolDir        string // Optional directory for durable crash-recoverable disk persistence
	Concurrency     int
	MaxPending      int
	MaxAttempts     int
	MaxMessageBytes int64 // Maximum rendered MIME message size in bytes (defaults to transport limit or 25 MiB)
	BaseRetryDelay  time.Duration
	PollInterval    time.Duration
	SuppressionList *SuppressionList
	Observer        ObserverFunc
}

// QueuedMailJob represents a durable queued email delivery task and its recipient-level state.
type QueuedMailJob struct {
	ID                  string         `json:"id"`
	MessageID           string         `json:"message_id,omitempty"`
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
	Bounce              *BounceReport  `json:"bounce,omitempty"`
	BouncedAt           *time.Time     `json:"bounced_at,omitempty"`
}

// QueueStats summarizes current MailQueue depth and cumulative delivery outcomes.
type QueueStats struct {
	PendingCount       int    `json:"pending_count"`
	ScheduledCount     int    `json:"scheduled_count"`
	AttemptingCount    int    `json:"attempting_count"`
	RelayAcceptedCount uint64 `json:"relay_accepted_count"`
	DeadLetterCount    int    `json:"dead_letter_count"`
	AmbiguousCount     int    `json:"ambiguous_count"`
	BouncedCount       int    `json:"bounced_count"`
	ComplainedCount    int    `json:"complained_count"`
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
	if cfg.MaxMessageBytes <= 0 {
		if sc, ok := cfg.Transport.(*SMTPClient); ok && sc.opts.MaxMessageBytes > 0 {
			cfg.MaxMessageBytes = sc.opts.MaxMessageBytes
		} else {
			cfg.MaxMessageBytes = 25 << 20 // 25 MiB sensible default
		}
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
	recovered := 0
	var recoveredSnaps []QueuedMailJob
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
		if job.MessageID == "" {
			if job.LastReceipt != nil && strings.TrimSpace(job.LastReceipt.MessageID) != "" {
				job.MessageID = normalizeMessageID(job.LastReceipt.MessageID)
			} else if strings.TrimSpace(job.Message.MessageID) != "" {
				job.MessageID = normalizeMessageID(job.Message.MessageID)
			}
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
		if mq.cfg.Observer != nil {
			recoveredSnaps = append(recoveredSnaps, cloneQueuedJob(&job))
		}
	}
	mq.mu.Unlock()

	for i := range recoveredSnaps {
		mq.emitEvent(EventRecovered, &recoveredSnaps[i], 0, nil)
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

func normalizeMessageID(id string) string {
	s := strings.TrimSpace(id)
	s = strings.TrimPrefix(s, "<")
	s = strings.TrimSuffix(s, ">")
	return strings.TrimSpace(s)
}

func readBoundedBytes(r io.Reader, maxBytes int64) ([]byte, error) {
	if maxBytes <= 0 {
		maxBytes = 25 << 20
	}
	data, err := io.ReadAll(io.LimitReader(r, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, ErrMessageTooLarge
	}
	return data, nil
}

// EnqueueAt validates msg, materializes any streaming Attachment or InlineResource Readers
// within MaxMessageBytes, enforces total MaxMessageBytes, and schedules background delivery at sendAt.
func (mq *MailQueue) EnqueueAt(ctx context.Context, msg Message, sendAt time.Time) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	envFrom, rcpts, err := msg.Validate()
	if err != nil {
		return "", err
	}

	if mq.cfg.SuppressionList != nil {
		filtered := make([]string, 0, len(rcpts))
		for _, r := range rcpts {
			if !mq.cfg.SuppressionList.IsSuppressed(r) {
				filtered = append(filtered, r)
			}
		}
		if len(filtered) == 0 {
			return "", ErrSuppressedRecipient
		}
		rcpts = filtered
	}

	maxBytes := mq.cfg.MaxMessageBytes
	if maxBytes <= 0 {
		maxBytes = 25 << 20
	}
	rawCumulative := int64(len(msg.TextBody) + len(msg.HTMLBody))
	if rawCumulative > maxBytes {
		return "", ErrMessageTooLarge
	}

	// Ensure deterministic outbound Message-ID before persisting or transmitting
	msgID := strings.TrimSpace(msg.MessageID)
	if msgID == "" {
		msgID = generateMessageID(envFrom)
	} else if !strings.HasPrefix(msgID, "<") {
		msgID = "<" + msgID + ">"
	}
	msg.MessageID = msgID

	// Materialize Reader-based Attachments into independent byte slices bounded by MaxMessageBytes
	if len(msg.Attachments) > 0 {
		atts := make([]Attachment, len(msg.Attachments))
		copy(atts, msg.Attachments)
		for i := range atts {
			partMax := maxBytes - rawCumulative
			if partMax < 0 {
				return "", ErrMessageTooLarge
			}
			if msg.MaxAttachmentBytes > 0 && msg.MaxAttachmentBytes < partMax {
				partMax = msg.MaxAttachmentBytes
			}
			if atts[i].Reader != nil && len(atts[i].Data) == 0 {
				data, rerr := readBoundedBytes(atts[i].Reader, partMax)
				if rerr != nil {
					return "", rerr
				}
				atts[i].Data = data
				atts[i].Reader = nil
			} else {
				if int64(len(atts[i].Data)) > partMax {
					return "", ErrMessageTooLarge
				}
				atts[i].Data = append([]byte(nil), atts[i].Data...)
				atts[i].Reader = nil
			}
			rawCumulative += int64(len(atts[i].Data))
			if rawCumulative > maxBytes {
				return "", ErrMessageTooLarge
			}
		}
		msg.Attachments = atts
	}

	// Materialize Reader-based InlineResources into independent byte slices bounded by MaxMessageBytes
	if len(msg.InlineResources) > 0 {
		inlines := make([]InlineResource, len(msg.InlineResources))
		copy(inlines, msg.InlineResources)
		for i := range inlines {
			partMax := maxBytes - rawCumulative
			if partMax < 0 {
				return "", ErrMessageTooLarge
			}
			if msg.MaxAttachmentBytes > 0 && msg.MaxAttachmentBytes < partMax {
				partMax = msg.MaxAttachmentBytes
			}
			if inlines[i].Reader != nil && len(inlines[i].Data) == 0 {
				data, rerr := readBoundedBytes(inlines[i].Reader, partMax)
				if rerr != nil {
					return "", rerr
				}
				inlines[i].Data = data
				inlines[i].Reader = nil
			} else {
				if int64(len(inlines[i].Data)) > partMax {
					return "", ErrMessageTooLarge
				}
				inlines[i].Data = append([]byte(nil), inlines[i].Data...)
				inlines[i].Reader = nil
			}
			rawCumulative += int64(len(inlines[i].Data))
			if rawCumulative > maxBytes {
				return "", ErrMessageTooLarge
			}
		}
		msg.InlineResources = inlines
	}

	// Clone Headers and Metadata maps so caller mutations cannot race with background workers
	if len(msg.Headers) > 0 {
		hdrCopy := make(map[string]string, len(msg.Headers))
		for k, v := range msg.Headers {
			hdrCopy[k] = v
		}
		msg.Headers = hdrCopy
	}
	if len(msg.Metadata) > 0 {
		metaCopy := make(map[string]string, len(msg.Metadata))
		for k, v := range msg.Metadata {
			metaCopy[k] = v
		}
		msg.Metadata = metaCopy
	}

	// Enforce exact rendered MIME size limit before queueing (including headers, boundaries, and base64 overhead)
	if _, err := msg.WriteMIMETo(io.Discard, maxBytes); err != nil {
		return "", err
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
		MessageID:           normalizeMessageID(msg.MessageID),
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
	jobSnap := cloneQueuedJob(job)
	mq.mu.Unlock()

	mq.emitEvent(EventQueued, &jobSnap, 0, nil)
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

func prepareDeliveryMessageCopy(src *Message, remainingRcpts []string) Message {
	msgCopy := *src
	msgCopy.To = append([]string(nil), src.To...)
	msgCopy.Cc = append([]string(nil), src.Cc...)
	msgCopy.Bcc = append([]string(nil), src.Bcc...)
	msgCopy.EnvelopeTo = append([]string(nil), remainingRcpts...)
	if len(src.Attachments) > 0 {
		atts := make([]Attachment, len(src.Attachments))
		for i, a := range src.Attachments {
			atts[i] = Attachment{
				Filename:    a.Filename,
				ContentType: a.ContentType,
				Data:        a.Data,
				Reader:      bytes.NewReader(a.Data),
			}
		}
		msgCopy.Attachments = atts
	}
	if len(src.InlineResources) > 0 {
		inls := make([]InlineResource, len(src.InlineResources))
		for i, inl := range src.InlineResources {
			inls[i] = InlineResource{
				ContentID:   inl.ContentID,
				Filename:    inl.Filename,
				ContentType: inl.ContentType,
				Data:        inl.Data,
				Reader:      bytes.NewReader(inl.Data),
			}
		}
		msgCopy.InlineResources = inls
	}
	return msgCopy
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

	// Prepare copy of Message with EnvelopeTo restricted to RemainingRecipients and fresh byte Readers!
	sizeCheckCopy := prepareDeliveryMessageCopy(&candidate.Message, candidate.RemainingRecipients)
	msgCopy := prepareDeliveryMessageCopy(&candidate.Message, candidate.RemainingRecipients)
	jobID := candidate.ID
	attemptNum := candidate.Attempts
	maxAttempts := candidate.MaxAttempts
	maxBytes := mq.cfg.MaxMessageBytes
	mq.mu.Unlock()

	started := time.Now()
	var receipt *SendReceipt
	var sendErr error
	if maxBytes > 0 {
		_, sendErr = sizeCheckCopy.WriteMIMETo(io.Discard, maxBytes)
	}
	if sendErr == nil {
		receipt, sendErr = mq.cfg.Transport.SendMessage(ctx, &msgCopy)
	}
	dur := time.Since(started)

	mq.mu.Lock()
	job, exists := mq.jobs[jobID]
	if !exists || job.Status == StatusCancelled {
		mq.mu.Unlock()
		return true
	}
	job.UpdatedAt = time.Now().UTC()
	job.LastReceipt = receipt
	if receipt != nil && strings.TrimSpace(receipt.MessageID) != "" {
		job.MessageID = normalizeMessageID(receipt.MessageID)
		if strings.TrimSpace(job.Message.MessageID) == "" {
			job.Message.MessageID = receipt.MessageID
		}
	} else if job.MessageID == "" && strings.TrimSpace(job.Message.MessageID) != "" {
		job.MessageID = normalizeMessageID(job.Message.MessageID)
	}

	// Record newly accepted recipients ONLY when DATA actually succeeded (StatusRelayAccepted or StatusPartiallyAccepted)!
	// If DATA itself was rejected (StatusRejected), no recipient received the message.
	dataAccepted := receipt != nil && (receipt.Status == StatusRelayAccepted || receipt.Status == StatusPartiallyAccepted)
	if dataAccepted && len(receipt.AcceptedRecipients) > 0 {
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
	if dataAccepted && len(receipt.RecipientOutcomes) > 0 {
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
	} else if receipt != nil && receipt.Status == StatusRejected {
		if receipt.Classification == FailurePermanent5xx {
			hadPermanentRej = true
		} else if len(receipt.RecipientOutcomes) > 0 {
			for _, ro := range receipt.RecipientOutcomes {
				if ro.Classification == FailurePermanent5xx {
					hadPermanentRej = true
					continue
				}
				stillRemaining = append(stillRemaining, ro.Address)
			}
		} else {
			stillRemaining = job.RemainingRecipients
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
		jobSnap := cloneQueuedJob(job)
		mq.mu.Unlock()
		mq.emitEvent(EventSent, &jobSnap, dur, nil)
		return true
	}

	job.LastError = sendErr.Error()
	if receipt != nil && receipt.AmbiguousPostData {
		// Never auto-retry ambiguous post-DATA outcomes to avoid duplicate delivery blasts
		job.Status = StatusAmbiguousPostData
		_ = mq.persistJobLocked(job)
		jobSnap := cloneQueuedJob(job)
		mq.mu.Unlock()
		mq.emitEvent(EventDeadLettered, &jobSnap, dur, sendErr)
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
		jobSnap := cloneQueuedJob(job)
		mq.mu.Unlock()
		mq.emitEvent(EventDeadLettered, &jobSnap, dur, sendErr)
		return true
	}

	// Schedule exponential backoff retry for remaining transient recipients only
	job.RemainingRecipients = stillRemaining
	backoff := mq.cfg.BaseRetryDelay * time.Duration(1<<(attemptNum-1))
	job.SendAt = time.Now().UTC().Add(backoff)
	job.Status = StatusDeferredRetry
	_ = mq.persistJobLocked(job)
	mq.retriesTotal.Add(1)
	jobSnap := cloneQueuedJob(job)
	mq.mu.Unlock()

	mq.emitEvent(EventRetrying, &jobSnap, dur, sendErr)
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
	jobSnap := cloneQueuedJob(j)
	mq.mu.Unlock()
	mq.emitEvent(EventCancelled, &jobSnap, 0, nil)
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

// SuppressionList returns the SuppressionList configured on this MailQueue (or nil if none).
func (mq *MailQueue) SuppressionList() *SuppressionList {
	return mq.cfg.SuppressionList
}

func jobMatchesMessageID(j *QueuedMailJob, normalizedTarget string) bool {
	if normalizedTarget == "" || j == nil {
		return false
	}
	if j.MessageID != "" && strings.EqualFold(normalizeMessageID(j.MessageID), normalizedTarget) {
		return true
	}
	if j.Message.MessageID != "" && strings.EqualFold(normalizeMessageID(j.Message.MessageID), normalizedTarget) {
		return true
	}
	if j.LastReceipt != nil && j.LastReceipt.MessageID != "" && strings.EqualFold(normalizeMessageID(j.LastReceipt.MessageID), normalizedTarget) {
		return true
	}
	return false
}

// ReconcileBounce correlates an inbound BounceReport against previously relay-accepted jobs
// by OriginalMessageID (normalizing angle brackets `<id>` vs `id`), transitioning the matched
// job to StatusComplained for ARF/feedback complaints or StatusBounced for hard/soft bounces,
// recording bounce diagnostics and timestamps, optionally updating SuppressionList, and
// persisting the updated job state to SpoolDir if durable.
func (mq *MailQueue) ReconcileBounce(bounce BounceReport) (bool, error) {
	targetID := normalizeMessageID(bounce.OriginalMessageID)
	if targetID == "" {
		return false, fmt.Errorf("%w: bounce report missing OriginalMessageID", ErrInvalidMessage)
	}

	isComplaint := bounce.Kind == BounceComplaint ||
		strings.EqualFold(strings.TrimSpace(bounce.Action), "complaint") ||
		strings.TrimSpace(bounce.FeedbackType) != ""
	newStatus := StatusBounced
	evKind := EventBounced
	if isComplaint {
		newStatus = StatusComplained
		evKind = EventComplained
	}

	now := time.Now().UTC()

	mq.mu.Lock()
	var matched *QueuedMailJob
	for _, j := range mq.jobs {
		if !jobMatchesMessageID(j, targetID) {
			continue
		}
		if j.Status == StatusRelayAccepted || j.Status == StatusPartiallyAccepted || (j.Status == StatusBounced && newStatus == StatusComplained) {
			matched = j
			break
		}
	}
	if matched == nil {
		mq.mu.Unlock()
		return false, nil
	}

	bounceCopy := bounce
	matched.Status = newStatus
	matched.Bounce = &bounceCopy
	matched.BouncedAt = &now
	matched.UpdatedAt = now
	switch {
	case strings.TrimSpace(bounce.DiagnosticCode) != "":
		matched.LastError = strings.TrimSpace(bounce.DiagnosticCode)
	case strings.TrimSpace(bounce.FeedbackType) != "":
		matched.LastError = "complaint: " + strings.TrimSpace(bounce.FeedbackType)
	case strings.TrimSpace(bounce.Status) != "":
		matched.LastError = "bounce status " + strings.TrimSpace(bounce.Status)
	default:
		matched.LastError = string(newStatus)
	}

	if err := mq.persistJobLocked(matched); err != nil {
		mq.mu.Unlock()
		return false, err
	}

	if mq.cfg.SuppressionList != nil && (bounce.Kind == BounceHard || isComplaint) {
		suppressedAddr := strings.TrimSpace(bounce.FinalRecipient)
		if suppressedAddr == "" && len(matched.AcceptedRecipients) == 1 {
			suppressedAddr = matched.AcceptedRecipients[0]
		}
		if suppressedAddr != "" {
			reason := bounce.Kind
			if isComplaint {
				reason = BounceComplaint
			}
			mq.cfg.SuppressionList.Add(SuppressionEntry{
				Address:        suppressedAddr,
				Reason:         reason,
				DiagnosticCode: bounce.DiagnosticCode,
				MessageID:      matched.MessageID,
				CreatedAt:      now,
			})
		}
	}
	matchedSnap := cloneQueuedJob(matched)
	mq.mu.Unlock()

	mq.emitEvent(evKind, &matchedSnap, 0, nil)
	return true, nil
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
		case StatusBounced:
			st.BouncedCount++
		case StatusComplained:
			st.ComplainedCount++
		}
	}
	return st
}

func cloneQueuedJob(j *QueuedMailJob) QueuedMailJob {
	cp := *j
	cp.Message.To = append([]string(nil), j.Message.To...)
	cp.Message.Cc = append([]string(nil), j.Message.Cc...)
	cp.Message.Bcc = append([]string(nil), j.Message.Bcc...)
	cp.Message.EnvelopeTo = append([]string(nil), j.Message.EnvelopeTo...)
	if len(j.Message.Headers) > 0 {
		hdrCopy := make(map[string]string, len(j.Message.Headers))
		for k, v := range j.Message.Headers {
			hdrCopy[k] = v
		}
		cp.Message.Headers = hdrCopy
	}
	if len(j.Message.Metadata) > 0 {
		metaCopy := make(map[string]string, len(j.Message.Metadata))
		for k, v := range j.Message.Metadata {
			metaCopy[k] = v
		}
		cp.Message.Metadata = metaCopy
	}
	cp.AcceptedRecipients = append([]string(nil), j.AcceptedRecipients...)
	cp.RemainingRecipients = append([]string(nil), j.RemainingRecipients...)
	if j.Bounce != nil {
		b := *j.Bounce
		cp.Bounce = &b
	}
	if j.BouncedAt != nil {
		t := *j.BouncedAt
		cp.BouncedAt = &t
	}
	if j.LastReceipt != nil {
		r := *j.LastReceipt
		r.AcceptedRecipients = append([]string(nil), j.LastReceipt.AcceptedRecipients...)
		r.RejectedRecipients = append([]RecipientOutcome(nil), j.LastReceipt.RejectedRecipients...)
		r.RecipientOutcomes = append([]RecipientOutcome(nil), j.LastReceipt.RecipientOutcomes...)
		cp.LastReceipt = &r
	}
	return cp
}

func (mq *MailQueue) emitEvent(kind EventKind, jobSnap *QueuedMailJob, dur time.Duration, err error) {
	if mq.cfg.Observer == nil || jobSnap == nil {
		return
	}
	errStr := jobSnap.LastError
	if err != nil {
		errStr = err.Error()
	}
	ev := MailEvent{
		Kind:           kind,
		MessageID:      jobSnap.Message.MessageID,
		JobID:          jobSnap.ID,
		RecipientCount: len(jobSnap.AcceptedRecipients) + len(jobSnap.RemainingRecipients),
		AcceptedCount:  len(jobSnap.AcceptedRecipients),
		RejectedCount:  len(jobSnap.RemainingRecipients),
		Duration:       dur,
		Status:         jobSnap.Status,
		Error:          errStr,
		Timestamp:      time.Now().UTC(),
	}
	mq.cfg.Observer(ev)
}
