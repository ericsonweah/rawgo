package microservice

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// Sentinel messaging and workflow errors.
var (
	ErrEventBufferFull = errors.New("microservice: subscriber event buffer is full (backpressure)")
	ErrEventExpired    = errors.New("microservice: event envelope has expired")
	ErrDuplicateEvent  = errors.New("microservice: duplicate event idempotency key skipped")
)

// ============================================================================
// 1. Asynchronous Event-Driven Messaging (EventBroker)
// ============================================================================

// EventEnvelope is the wire and storage envelope for asynchronous service events.
type EventEnvelope struct {
	ID             string            `json:"id"`
	Topic          string            `json:"topic"`
	SourceService  string            `json:"source_service"`
	SchemaVersion  string            `json:"schema_version"`
	Timestamp      time.Time         `json:"timestamp"`
	ExpiresAt      time.Time         `json:"expires_at,omitempty"`
	IdempotencyKey string            `json:"idempotency_key,omitempty"`
	PartitionKey   string            `json:"partition_key,omitempty"`
	TraceParent    string            `json:"traceparent,omitempty"`
	CorrelationID  string            `json:"correlation_id,omitempty"`
	Headers        map[string]string `json:"headers,omitempty"`
	Payload        []byte            `json:"payload"`
	Attempt        int               `json:"attempt"`
	LastError      string            `json:"last_error,omitempty"`
}

// DeliveryContext represents an in-flight event delivery to a subscriber with explicit Ack/Nack control.
type DeliveryContext struct {
	Envelope EventEnvelope
	acked    bool
	nacked   bool
	requeue  bool
	reason   string
}

// Ack acknowledges successful processing of the event.
func (d *DeliveryContext) Ack() {
	d.acked = true
	d.nacked = false
}

// Nack negatively acknowledges the event, optionally requesting redelivery (`requeue=true`) or immediate dead-lettering (`requeue=false`).
func (d *DeliveryContext) Nack(requeue bool, reason string) {
	d.nacked = true
	d.acked = false
	d.requeue = requeue
	d.reason = reason
}

// DecodeJSON unmarshals d.Envelope.Payload into dst and validates it if dst implements Validator.
func (d *DeliveryContext) DecodeJSON(dst any) error {
	if err := json.Unmarshal(d.Envelope.Payload, dst); err != nil {
		return err
	}
	if v, ok := dst.(Validator); ok {
		return v.Validate()
	}
	return nil
}

// ConsumerOptions configures a topic subscription on an EventBroker.
type ConsumerOptions struct {
	Group                 string
	Concurrency           int
	BufferSize            int
	MaxDeliveries         int
	RetryDelay            time.Duration
	OrderedByPartitionKey bool
	DeduplicationCapacity int
}

// EventHandlerFunc processes a delivered event. If it returns nil and neither Ack() nor Nack()
// was explicitly called, the delivery is automatically acknowledged.
type EventHandlerFunc func(ctx context.Context, d *DeliveryContext) error

type topicSubscriber struct {
	topic      string
	opts       ConsumerOptions
	handler    EventHandlerFunc
	lanes      []chan EventEnvelope
	dedupMu    sync.Mutex
	dedupSeen  map[string]struct{}
	dedupOrder []string
}

// EventBrokerConfig configures an EventBroker.
type EventBrokerConfig struct {
	SpoolDir  string // Optional directory for durable crash-recoverable event spooling
	Telemetry *TelemetryCollector
}

// EventBroker manages asynchronous topic publication, partitioned/concurrent consumption,
// explicit Ack/Nack redelivery, deduplication, optional disk spooling, and dead-lettering.
type EventBroker struct {
	cfg         EventBrokerConfig
	spoolDir    string
	telemetry   *TelemetryCollector

	mu          sync.RWMutex
	subscribers map[string][]*topicSubscriber
	deadLetters map[string]EventEnvelope
	spooled     map[string]EventEnvelope

	lifecycleMu sync.Mutex
	started     bool
	closed      bool
	stopCh      chan struct{}
	wg          sync.WaitGroup
}

// NewEventBroker constructs an EventBroker without starting background worker goroutines until Start(ctx) is called.
func NewEventBroker(cfg EventBrokerConfig) (*EventBroker, error) {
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
	tel := cfg.Telemetry
	if tel == nil {
		tel = NewTelemetryCollector()
	}
	eb := &EventBroker{
		cfg:         cfg,
		spoolDir:    absSpool,
		telemetry:   tel,
		subscribers: make(map[string][]*topicSubscriber),
		deadLetters: make(map[string]EventEnvelope),
		spooled:     make(map[string]EventEnvelope),
		stopCh:      make(chan struct{}),
	}
	if absSpool != "" {
		_ = eb.loadSpooledFromDisk()
	}
	return eb, nil
}

func (eb *EventBroker) loadSpooledFromDisk() error {
	entries, err := os.ReadDir(eb.spoolDir)
	if err != nil {
		return err
	}
	eb.mu.Lock()
	defer eb.mu.Unlock()
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") || strings.HasSuffix(e.Name(), ".tmp") {
			continue
		}
		raw, rerr := os.ReadFile(filepath.Join(eb.spoolDir, e.Name()))
		if rerr != nil {
			continue
		}
		var env EventEnvelope
		if json.Unmarshal(raw, &env) != nil || env.ID == "" {
			continue
		}
		if strings.HasPrefix(e.Name(), "dlq_") {
			eb.deadLetters[env.ID] = env
		} else {
			eb.spooled[env.ID] = env
		}
	}
	return nil
}

func (eb *EventBroker) writeSpoolFile(prefix, id string, env EventEnvelope) error {
	if eb.spoolDir == "" {
		return nil
	}
	raw, err := json.MarshalIndent(env, "", "  ")
	if err != nil {
		return err
	}
	target := filepath.Join(eb.spoolDir, prefix+id+".json")
	tmp := target + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, target)
}

func (eb *EventBroker) removeSpoolFile(prefix, id string) {
	if eb.spoolDir == "" {
		return
	}
	_ = os.Remove(filepath.Join(eb.spoolDir, prefix+id+".json"))
}

// Subscribe registers a consumer group handler for topic.
func (eb *EventBroker) Subscribe(topic string, opts ConsumerOptions, handler EventHandlerFunc) error {
	topic = strings.TrimSpace(topic)
	if topic == "" || handler == nil {
		return errors.New("microservice: Subscribe requires non-empty topic and handler")
	}
	if opts.Concurrency <= 0 {
		opts.Concurrency = 2
	}
	if opts.BufferSize <= 0 {
		opts.BufferSize = 128
	}
	if opts.MaxDeliveries <= 0 {
		opts.MaxDeliveries = 3
	}
	if opts.RetryDelay <= 0 {
		opts.RetryDelay = 20 * time.Millisecond
	}
	if opts.DeduplicationCapacity <= 0 {
		opts.DeduplicationCapacity = 4096
	}

	lanes := make([]chan EventEnvelope, opts.Concurrency)
	for i := 0; i < opts.Concurrency; i++ {
		lanes[i] = make(chan EventEnvelope, opts.BufferSize)
	}
	sub := &topicSubscriber{
		topic:     topic,
		opts:      opts,
		handler:   handler,
		lanes:     lanes,
		dedupSeen: make(map[string]struct{}, 128),
	}

	eb.mu.Lock()
	eb.subscribers[topic] = append(eb.subscribers[topic], sub)
	eb.mu.Unlock()

	eb.lifecycleMu.Lock()
	if eb.started && !eb.closed {
		eb.startSubscriberWorkersLocked(context.Background(), sub)
	}
	eb.lifecycleMu.Unlock()
	return nil
}

// Start launches subscriber worker goroutines and replays any recovered disk-spooled events.
func (eb *EventBroker) Start(ctx context.Context) {
	eb.lifecycleMu.Lock()
	if eb.started || eb.closed {
		eb.lifecycleMu.Unlock()
		return
	}
	eb.started = true

	eb.mu.RLock()
	var allSubs []*topicSubscriber
	for _, list := range eb.subscribers {
		allSubs = append(allSubs, list...)
	}
	var recovered []EventEnvelope
	for _, env := range eb.spooled {
		recovered = append(recovered, env)
	}
	eb.mu.RUnlock()

	for _, sub := range allSubs {
		eb.startSubscriberWorkersLocked(ctx, sub)
	}
	eb.lifecycleMu.Unlock()

	// Enqueue any recovered spooled messages
	sort.Slice(recovered, func(i, j int) bool { return recovered[i].Timestamp.Before(recovered[j].Timestamp) })
	for _, env := range recovered {
		_ = eb.enqueueToSubscribers(env)
	}
}

func (eb *EventBroker) startSubscriberWorkersLocked(ctx context.Context, sub *topicSubscriber) {
	for laneIdx, ch := range sub.lanes {
		eb.wg.Add(1)
		go eb.workerLoop(ctx, sub, laneIdx, ch)
	}
}

// Publish validates and dispatches env to all matching topic subscribers with backpressure protection.
func (eb *EventBroker) Publish(ctx context.Context, env EventEnvelope) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	env.Topic = strings.TrimSpace(env.Topic)
	if env.Topic == "" {
		return "", errors.New("microservice: EventEnvelope.Topic is required")
	}
	now := time.Now().UTC()
	if !env.ExpiresAt.IsZero() && !now.Before(env.ExpiresAt) {
		return "", ErrEventExpired
	}
	if strings.TrimSpace(env.ID) == "" {
		var b [10]byte
		_, _ = rand.Read(b[:])
		env.ID = "ev_" + hex.EncodeToString(b[:])
	}
	if env.Timestamp.IsZero() {
		env.Timestamp = now
	}
	if strings.TrimSpace(env.SchemaVersion) == "" {
		env.SchemaVersion = "v1"
	}
	if tc, ok := TraceContextFromContext(ctx); ok {
		if env.TraceParent == "" {
			env.TraceParent = tc.TraceParent()
		}
		if env.CorrelationID == "" {
			env.CorrelationID = tc.CorrelationID
		}
	}

	eb.mu.Lock()
	if eb.spoolDir != "" {
		eb.spooled[env.ID] = env
		_ = eb.writeSpoolFile("msg_", env.ID, env)
	}
	eb.mu.Unlock()

	if err := eb.enqueueToSubscribers(env); err != nil {
		return env.ID, err
	}
	eb.telemetry.eventsPublishedTotal.Add(1)
	return env.ID, nil
}

// PublishJSON serializes payload as JSON and publishes an EventEnvelope to topic.
func (eb *EventBroker) PublishJSON(ctx context.Context, topic, sourceService string, payload any, partitionKey, idempotencyKey string) (string, error) {
	if val, ok := payload.(Validator); ok {
		if err := val.Validate(); err != nil {
			return "", &ContractError{Code: CodeInvalidArgument, Message: err.Error()}
		}
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	return eb.Publish(ctx, EventEnvelope{
		Topic:          topic,
		SourceService:  sourceService,
		PartitionKey:   partitionKey,
		IdempotencyKey: idempotencyKey,
		Payload:        raw,
	})
}

func (eb *EventBroker) enqueueToSubscribers(env EventEnvelope) error {
	eb.mu.RLock()
	subs := eb.subscribers[env.Topic]
	eb.mu.RUnlock()

	for _, sub := range subs {
		laneIdx := 0
		if sub.opts.OrderedByPartitionKey && env.PartitionKey != "" && len(sub.lanes) > 1 {
			h := fnv.New32a()
			_, _ = h.Write([]byte(env.PartitionKey))
			laneIdx = int(h.Sum32() % uint32(len(sub.lanes)))
		} else if len(sub.lanes) > 1 {
			var b [1]byte
			_, _ = rand.Read(b[:])
			laneIdx = int(b[0]) % len(sub.lanes)
		}
		select {
		case sub.lanes[laneIdx] <- env:
		default:
			return ErrEventBufferFull
		}
	}
	return nil
}

func (eb *EventBroker) workerLoop(ctx context.Context, sub *topicSubscriber, _ int, ch chan EventEnvelope) {
	defer eb.wg.Done()
	for {
		select {
		case <-ctx.Done():
			return
		case <-eb.stopCh:
			// Drain remaining queued items before exiting
			for {
				select {
				case env := <-ch:
					eb.processDelivery(context.Background(), sub, env)
				default:
					return
				}
			}
		case env := <-ch:
			eb.processDelivery(ctx, sub, env)
		}
	}
}

func (eb *EventBroker) processDelivery(ctx context.Context, sub *topicSubscriber, env EventEnvelope) {
	now := time.Now().UTC()
	if !env.ExpiresAt.IsZero() && !now.Before(env.ExpiresAt) {
		eb.ackComplete(env.ID)
		return
	}

	// Consumer-side deduplication by IdempotencyKey (or Event ID on initial attempt)
	dedupKey := strings.TrimSpace(env.IdempotencyKey)
	if dedupKey != "" && env.Attempt == 0 {
		sub.dedupMu.Lock()
		if _, seen := sub.dedupSeen[dedupKey]; seen {
			sub.dedupMu.Unlock()
			eb.ackComplete(env.ID)
			return
		}
		sub.dedupMu.Unlock()
	}

	// Retry loop within worker lane to preserve partition ordering during transient failures
	maxDeliveries := sub.opts.MaxDeliveries
	if maxDeliveries <= 0 {
		maxDeliveries = 3
	}

	for attempt := 1; attempt <= maxDeliveries; attempt++ {
		env.Attempt = attempt
		dCtx := &DeliveryContext{Envelope: env}
		callCtx := ctx
		if env.TraceParent != "" {
			if tc, err := ParseTraceParent(env.TraceParent); err == nil {
				callCtx = WithTraceContext(ctx, tc.ChildSpan())
			}
		}

		err := sub.handler(callCtx, dCtx)
		if err == nil && !dCtx.nacked {
			dCtx.Ack()
		}
		if dCtx.acked {
			if dedupKey != "" {
				sub.dedupMu.Lock()
				if len(sub.dedupSeen) >= sub.opts.DeduplicationCapacity && len(sub.dedupOrder) > 0 {
					oldest := sub.dedupOrder[0]
					sub.dedupOrder = sub.dedupOrder[1:]
					delete(sub.dedupSeen, oldest)
				}
				sub.dedupSeen[dedupKey] = struct{}{}
				sub.dedupOrder = append(sub.dedupOrder, dedupKey)
				sub.dedupMu.Unlock()
			}
			eb.telemetry.eventsDeliveredTotal.Add(1)
			eb.ackComplete(env.ID)
			return
		}

		reason := dCtx.reason
		if reason == "" && err != nil {
			reason = err.Error()
		}
		env.LastError = reason

		// If explicitly Nacked with requeue=false, send straight to DLQ without further retries
		if dCtx.nacked && !dCtx.requeue {
			break
		}
		if attempt < maxDeliveries {
			delay := sub.opts.RetryDelay * time.Duration(1<<(attempt-1))
			select {
			case <-ctx.Done():
				return
			case <-eb.stopCh:
				return
			case <-time.After(delay):
			}
		}
	}

	// Move to Dead-Letter Queue
	eb.mu.Lock()
	delete(eb.spooled, env.ID)
	eb.deadLetters[env.ID] = env
	eb.removeSpoolFile("msg_", env.ID)
	_ = eb.writeSpoolFile("dlq_", env.ID, env)
	eb.mu.Unlock()
	eb.telemetry.eventsDeadLetteredTotal.Add(1)
}

func (eb *EventBroker) ackComplete(eventID string) {
	eb.mu.Lock()
	delete(eb.spooled, eventID)
	eb.removeSpoolFile("msg_", eventID)
	eb.mu.Unlock()
}

// DeadLetters returns a snapshot of all dead-lettered EventEnvelopes sorted by Timestamp.
func (eb *EventBroker) DeadLetters() []EventEnvelope {
	eb.mu.RLock()
	out := make([]EventEnvelope, 0, len(eb.deadLetters))
	for _, env := range eb.deadLetters {
		out = append(out, env)
	}
	eb.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool { return out[i].Timestamp.Before(out[j].Timestamp) })
	return out
}

// ReplayDeadLetter moves a dead-lettered event back into active delivery.
func (eb *EventBroker) ReplayDeadLetter(ctx context.Context, eventID string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	eb.mu.Lock()
	env, ok := eb.deadLetters[strings.TrimSpace(eventID)]
	if !ok {
		eb.mu.Unlock()
		return fmt.Errorf("microservice: dead-letter event %q not found", eventID)
	}
	delete(eb.deadLetters, env.ID)
	eb.removeSpoolFile("dlq_", env.ID)
	env.Attempt = 0
	env.LastError = ""
	if eb.spoolDir != "" {
		eb.spooled[env.ID] = env
		_ = eb.writeSpoolFile("msg_", env.ID, env)
	}
	eb.mu.Unlock()
	return eb.enqueueToSubscribers(env)
}

// ServeHTTP exposes an HTTP endpoint (`POST /events/publish`) so remote processes can publish events.
func (eb *EventBroker) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var env EventEnvelope
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20)).Decode(&env); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
		return
	}
	id, err := eb.Publish(r.Context(), env)
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, ErrEventBufferFull) {
			status = http.StatusTooManyRequests
		}
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusAccepted)
	_ = json.NewEncoder(w).Encode(map[string]string{"id": id, "status": "published"})
}

// Shutdown stops background subscriber workers after draining queued events or when ctx expires.
func (eb *EventBroker) Shutdown(ctx context.Context) error {
	eb.lifecycleMu.Lock()
	if !eb.closed {
		eb.closed = true
		close(eb.stopCh)
	}
	eb.lifecycleMu.Unlock()

	done := make(chan struct{})
	go func() {
		eb.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// ============================================================================
// 2. Distributed Workflows & Saga Orchestration (SagaOrchestrator)
// ============================================================================

// SagaStatus represents the terminal outcome of a distributed Saga workflow.
type SagaStatus string

const (
	SagaCompleted          SagaStatus = "completed"
	SagaCompensated        SagaStatus = "compensated"
	SagaCompensationFailed SagaStatus = "compensation_failed"
)

// SagaStep defines one forward action and its corresponding reverse compensating action.
type SagaStep struct {
	Name       string
	Timeout    time.Duration
	Retries    int
	Action     func(ctx context.Context, state map[string]any) error
	Compensate func(ctx context.Context, state map[string]any) error
}

// SagaStepLog records the execution and compensation trace of a single SagaStep.
type SagaStepLog struct {
	StepName        string        `json:"step_name"`
	ActionSucceeded bool          `json:"action_succeeded"`
	ActionError     string        `json:"action_error,omitempty"`
	Compensated     bool          `json:"compensated"`
	CompensateError string        `json:"compensate_error,omitempty"`
	Duration        time.Duration `json:"duration"`
}

// SagaReport summarizes the outcome of a multi-service Saga execution.
type SagaReport struct {
	SagaID       string         `json:"saga_id"`
	Name         string         `json:"name"`
	Status       SagaStatus     `json:"status"`
	FailedStep   string         `json:"failed_step,omitempty"`
	FailureError string         `json:"failure_error,omitempty"`
	Steps        []SagaStepLog  `json:"steps"`
	State        map[string]any `json:"state"`
	Duration     time.Duration  `json:"duration"`
}

// SagaOrchestrator coordinates multi-step distributed workflows with automatic reverse-order
// compensation on step failure and idempotent execution history by sagaID.
type SagaOrchestrator struct {
	mu      sync.RWMutex
	reports map[string]*SagaReport
}

// NewSagaOrchestrator creates a SagaOrchestrator.
func NewSagaOrchestrator() *SagaOrchestrator {
	return &SagaOrchestrator{
		reports: make(map[string]*SagaReport),
	}
}

// Execute runs steps sequentially. If any step fails after its configured retries,
// Compensate is invoked in reverse order (`k-1 ... 0`) for all previously completed steps.
// Executing with an already-completed `sagaID` returns the cached SagaReport idempotently.
func (so *SagaOrchestrator) Execute(ctx context.Context, sagaID, name string, initialState map[string]any, steps []SagaStep) (*SagaReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	id := strings.TrimSpace(sagaID)
	if id != "" {
		so.mu.RLock()
		existing, ok := so.reports[id]
		so.mu.RUnlock()
		if ok && existing.Status == SagaCompleted {
			return existing, nil
		}
	} else {
		var b [8]byte
		_, _ = rand.Read(b[:])
		id = "saga_" + hex.EncodeToString(b[:])
	}

	state := make(map[string]any, len(initialState))
	for k, v := range initialState {
		state[k] = v
	}

	started := time.Now()
	stepLogs := make([]SagaStepLog, 0, len(steps))
	completedIndices := make([]int, 0, len(steps))

	var failedStepName string
	var forwardErr error

	for i, step := range steps {
		stepStart := time.Now()
		maxAttempts := step.Retries + 1
		if maxAttempts < 1 {
			maxAttempts = 1
		}
		var stepErr error
		for attempt := 1; attempt <= maxAttempts; attempt++ {
			stepCtx := ctx
			var cancel context.CancelFunc
			if step.Timeout > 0 {
				stepCtx, cancel = context.WithTimeout(ctx, step.Timeout)
			}
			stepErr = step.Action(stepCtx, state)
			if cancel != nil {
				cancel()
			}
			if stepErr == nil {
				break
			}
		}

		logEntry := SagaStepLog{
			StepName:        step.Name,
			ActionSucceeded: stepErr == nil,
			Duration:        time.Since(stepStart),
		}
		if stepErr != nil {
			logEntry.ActionError = stepErr.Error()
			stepLogs = append(stepLogs, logEntry)
			failedStepName = step.Name
			forwardErr = stepErr
			break
		}
		stepLogs = append(stepLogs, logEntry)
		completedIndices = append(completedIndices, i)
	}

	if forwardErr == nil {
		report := &SagaReport{
			SagaID:   id,
			Name:     name,
			Status:   SagaCompleted,
			Steps:    stepLogs,
			State:    state,
			Duration: time.Since(started),
		}
		so.mu.Lock()
		so.reports[id] = report
		so.mu.Unlock()
		return report, nil
	}

	// Execute compensations in reverse order using context.WithoutCancel so a timed-out
	// forward context does not abort cleanup of earlier steps!
	compBaseCtx := context.WithoutCancel(ctx)
	status := SagaCompensated
	for idx := len(completedIndices) - 1; idx >= 0; idx-- {
		stepIdx := completedIndices[idx]
		step := steps[stepIdx]
		if step.Compensate == nil {
			continue
		}
		compCtx, cancel := context.WithTimeout(compBaseCtx, 5*time.Second)
		cerr := step.Compensate(compCtx, state)
		cancel()
		if cerr != nil {
			stepLogs[stepIdx].CompensateError = cerr.Error()
			status = SagaCompensationFailed
		} else {
			stepLogs[stepIdx].Compensated = true
		}
	}

	report := &SagaReport{
		SagaID:       id,
		Name:         name,
		Status:       status,
		FailedStep:   failedStepName,
		FailureError: forwardErr.Error(),
		Steps:        stepLogs,
		State:        state,
		Duration:     time.Since(started),
	}
	so.mu.Lock()
	so.reports[id] = report
	so.mu.Unlock()
	return report, forwardErr
}

// GetReport retrieves a recorded SagaReport by sagaID.
func (so *SagaOrchestrator) GetReport(sagaID string) (*SagaReport, bool) {
	so.mu.RLock()
	defer so.mu.RUnlock()
	r, ok := so.reports[strings.TrimSpace(sagaID)]
	return r, ok
}
