package ai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Sentinel errors for deadline-budgeted tool execution and high-fanout stream hubs.
var (
	ErrDeadlineReserveExhausted = errors.New("ai: remaining context deadline is within synthesis reserve budget")
	ErrStreamHubClosed          = errors.New("ai: stream broadcast hub is closed")
	ErrStreamHubMaxSubscribers  = errors.New("ai: stream broadcast hub subscriber limit reached")
)

// BatchToolOptions configures bounded concurrent fan-out and deadline reserve budgeting
// when executing multiple model-requested ToolCalls in a single turn.
type BatchToolOptions struct {
	// MaxConcurrency bounds simultaneous tool executions. Defaults to min(len(calls), 8).
	// Set to 1 to force deterministic serial execution.
	MaxConcurrency int

	// PerToolTimeout bounds each individual tool invocation (defaults to 15s).
	PerToolTimeout time.Duration

	// DeadlineReserve preserves at least this duration before ctx.Deadline() so downstream
	// LLM synthesis has guaranteed budget remaining after tool calls complete.
	DeadlineReserve time.Duration
}

func computeToolCallBudget(ctx context.Context, perToolTimeout, reserve time.Duration) (time.Duration, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if perToolTimeout <= 0 {
		perToolTimeout = 15 * time.Second
	}
	if deadline, hasDeadline := ctx.Deadline(); hasDeadline {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return 0, context.DeadlineExceeded
		}
		if reserve > 0 {
			usable := remaining - reserve
			if usable <= 0 {
				return 0, ErrDeadlineReserveExhausted
			}
			if usable < perToolTimeout {
				return usable, nil
			}
		} else if remaining < perToolTimeout {
			return remaining, nil
		}
	}
	return perToolTimeout, nil
}

func makeToolErrorStep(tc ToolCall, err error) Step {
	rawErr, _ := json.Marshal(map[string]string{"error": err.Error()})
	return Step{
		Type: StepFunctionResult,
		FunctionResult: &ToolResult{
			CallID:  tc.ID,
			Name:    tc.Name,
			Content: rawErr,
			IsError: true,
		},
	}
}

// ExecuteBatch runs calls concurrently (up to opts.MaxConcurrency) while preserving the exact
// input slice order in the returned StepFunctionResult slice, enforcing panic recovery, context
// cancellation, and parent DeadlineReserve budgeting.
func (r *ToolRegistry) ExecuteBatch(ctx context.Context, calls []ToolCall, opts BatchToolOptions) []Step {
	if len(calls) == 0 {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	results := make([]Step, len(calls))
	if r == nil {
		for i, tc := range calls {
			results[i] = makeToolErrorStep(tc, ErrToolNotFound)
		}
		return results
	}

	effTimeout, budgetErr := computeToolCallBudget(ctx, opts.PerToolTimeout, opts.DeadlineReserve)
	if budgetErr != nil {
		for i, tc := range calls {
			results[i] = makeToolErrorStep(tc, budgetErr)
		}
		return results
	}

	// Fast serial path when only 1 call or MaxConcurrency == 1 (zero goroutine spawn overhead).
	workers := opts.MaxConcurrency
	if workers <= 0 {
		workers = min(len(calls), 8)
	}
	if len(calls) == 1 || workers == 1 {
		for i, tc := range calls {
			t, bErr := computeToolCallBudget(ctx, opts.PerToolTimeout, opts.DeadlineReserve)
			if bErr != nil {
				results[i] = makeToolErrorStep(tc, bErr)
				continue
			}
			results[i] = executeSingleToolSafely(ctx, r, tc, t)
		}
		return results
	}

	if workers > len(calls) {
		workers = len(calls)
	}
	sem := make(chan struct{}, workers)
	var wg sync.WaitGroup
	wg.Add(len(calls))

	for i, tc := range calls {
		idx := i
		call := tc
		go func() {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				results[idx] = makeToolErrorStep(call, ctx.Err())
				return
			}
			defer func() { <-sem }()

			callTimeout, bErr := computeToolCallBudget(ctx, effTimeout, opts.DeadlineReserve)
			if bErr != nil {
				results[idx] = makeToolErrorStep(call, bErr)
				return
			}
			results[idx] = executeSingleToolSafely(ctx, r, call, callTimeout)
		}()
	}
	wg.Wait()
	return results
}

// SequencedStreamEvent pairs a monotonically increasing 1-based sequence ID with a StreamEvent
// and its pre-marshaled JSON payload so fan-out to N SSE subscribers incurs a single JSON marshal.
type SequencedStreamEvent struct {
	Seq     uint64      `json:"seq"`
	Event   StreamEvent `json:"event"`
	RawJSON []byte      `json:"-"`
}

// StreamHubOptions configures a high-fanout StreamBroadcastHub.
type StreamHubOptions struct {
	ReplayCapacity   int           // Bounded ring buffer size for Last-Event-ID replay (defaults to 256)
	SubscriberBuffer int           // Per-subscriber channel capacity before oldest unread live frame is dropped (defaults to 64)
	MaxSubscribers   int           // Admission ceiling for concurrent subscribers (defaults to 512)
	WriteTimeout     time.Duration // Per-frame HTTP write deadline via http.ResponseController (defaults to 10s)
}

// StreamHubStats reports live operational telemetry for a StreamBroadcastHub.
type StreamHubStats struct {
	PublishedEvents   uint64 `json:"published_events"`
	ActiveSubscribers int    `json:"active_subscribers"`
	DroppedFrames     uint64 `json:"dropped_frames"`
	Completed         bool   `json:"completed"`
	Closed            bool   `json:"closed"`
}

type streamHubSubscriber struct {
	id     uint64
	ch     chan SequencedStreamEvent
	doneCh chan struct{}
}

// StreamBroadcastHub fans out a single upstream AI Stream (or programmatic StreamEvents) to
// many concurrent HTTP SSE or Go channel subscribers with O(1) pre-serialized framing, W3C
// Last-Event-ID ring-buffer catch-up, slow-consumer isolation, and deterministic Close().
type StreamBroadcastHub struct {
	replayCap  int
	subBuf     int
	maxSubs    int
	writeLimit time.Duration

	mu        sync.RWMutex
	ring      []SequencedStreamEvent
	ringStart int
	ringCount int
	nextSeq   uint64
	subSeq    uint64
	subs      map[uint64]*streamHubSubscriber
	completed bool
	streamErr error
	closed    bool
	doneCh    chan struct{}

	droppedFrames atomic.Uint64
}

// NewStreamBroadcastHub creates a StreamBroadcastHub without spawning any background goroutines.
func NewStreamBroadcastHub(opts ...StreamHubOptions) *StreamBroadcastHub {
	var cfg StreamHubOptions
	if len(opts) > 0 {
		cfg = opts[0]
	}
	if cfg.ReplayCapacity <= 0 {
		cfg.ReplayCapacity = 256
	}
	if cfg.SubscriberBuffer <= 0 {
		cfg.SubscriberBuffer = 64
	}
	if cfg.MaxSubscribers <= 0 {
		cfg.MaxSubscribers = 512
	}
	if cfg.WriteTimeout <= 0 {
		cfg.WriteTimeout = 10 * time.Second
	}
	return &StreamBroadcastHub{
		replayCap:  cfg.ReplayCapacity,
		subBuf:     cfg.SubscriberBuffer,
		maxSubs:    cfg.MaxSubscribers,
		writeLimit: cfg.WriteTimeout,
		ring:       make([]SequencedStreamEvent, cfg.ReplayCapacity),
		subs:       make(map[uint64]*streamHubSubscriber),
		doneCh:     make(chan struct{}),
	}
}

// Publish marshals ev once, appends it to the replay ring, and delivers it non-blockingly
// to all active subscribers (evicting the subscriber's oldest unread live frame on backpressure).
func (h *StreamBroadcastHub) Publish(ev StreamEvent) (uint64, error) {
	if h == nil {
		return 0, ErrStreamHubClosed
	}
	raw, err := json.Marshal(ev)
	if err != nil {
		return 0, err
	}

	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return 0, ErrStreamHubClosed
	}
	h.nextSeq++
	seq := h.nextSeq
	item := SequencedStreamEvent{
		Seq:     seq,
		Event:   ev,
		RawJSON: raw,
	}
	if h.ringCount < h.replayCap {
		idx := (h.ringStart + h.ringCount) % h.replayCap
		h.ring[idx] = item
		h.ringCount++
	} else {
		h.ring[h.ringStart] = item
		h.ringStart = (h.ringStart + 1) % h.replayCap
	}

	for _, sub := range h.subs {
		select {
		case sub.ch <- item:
		default:
			// Slow consumer isolation: drop oldest buffered item so upstream LLM never stalls.
			select {
			case <-sub.ch:
				h.droppedFrames.Add(1)
			default:
			}
			select {
			case sub.ch <- item:
			default:
			}
		}
	}
	h.mu.Unlock()
	return seq, nil
}

// Complete marks the upstream stream as finished (with optional terminal err) and notifies
// all subscribers to drain remaining buffered frames and exit cleanly.
func (h *StreamBroadcastHub) Complete(err error) {
	if h == nil {
		return
	}
	h.mu.Lock()
	if !h.completed && !h.closed {
		h.completed = true
		h.streamErr = err
		close(h.doneCh)
	}
	h.mu.Unlock()
}

// Close terminates the hub immediately and unblocks all active subscribers.
func (h *StreamBroadcastHub) Close() error {
	if h == nil {
		return nil
	}
	h.mu.Lock()
	if !h.closed {
		h.closed = true
		if !h.completed {
			h.completed = true
			close(h.doneCh)
		}
		for id, sub := range h.subs {
			close(sub.doneCh)
			delete(h.subs, id)
		}
	}
	h.mu.Unlock()
	return nil
}

// PumpStream consumes src until io.EOF, error, or ctx cancellation, publishing every
// StreamEvent into h and calling h.Complete(...) before closing src.
func (h *StreamBroadcastHub) PumpStream(ctx context.Context, src Stream) error {
	if h == nil {
		if src != nil {
			_ = src.Close()
		}
		return ErrStreamHubClosed
	}
	if src == nil {
		h.Complete(ErrInvalidRequest)
		return ErrInvalidRequest
	}
	defer func() { _ = src.Close() }()

	for {
		if ctx != nil && ctx.Err() != nil {
			err := ctx.Err()
			h.Complete(err)
			return err
		}
		ev, err := src.Next()
		if err != nil {
			if errors.Is(err, io.EOF) {
				h.Complete(nil)
				return nil
			}
			h.Complete(err)
			return err
		}
		if _, pubErr := h.Publish(ev); pubErr != nil {
			h.Complete(pubErr)
			return pubErr
		}
	}
}

// Stats returns a point-in-time operational snapshot of the hub.
func (h *StreamBroadcastHub) Stats() StreamHubStats {
	if h == nil {
		return StreamHubStats{Closed: true}
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	return StreamHubStats{
		PublishedEvents:   h.nextSeq,
		ActiveSubscribers: len(h.subs),
		DroppedFrames:     h.droppedFrames.Load(),
		Completed:         h.completed,
		Closed:            h.closed,
	}
}

func (h *StreamBroadcastHub) snapshotReplaySinceLocked(afterSeq uint64) []SequencedStreamEvent {
	if h.ringCount == 0 {
		return nil
	}
	out := make([]SequencedStreamEvent, 0, h.ringCount)
	for i := 0; i < h.ringCount; i++ {
		item := h.ring[(h.ringStart+i)%h.replayCap]
		if item.Seq > afterSeq {
			out = append(out, item)
		}
	}
	return out
}

// Subscribe registers a bounded subscriber catching up from afterSeq (pass 0 for all retained
// replay events). Call the returned cancel func when finished to release the subscriber slot.
func (h *StreamBroadcastHub) Subscribe(afterSeq uint64) (replay []SequencedStreamEvent, live <-chan SequencedStreamEvent, cancel func(), err error) {
	if h == nil {
		return nil, nil, func() {}, ErrStreamHubClosed
	}
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return nil, nil, func() {}, ErrStreamHubClosed
	}
	replay = h.snapshotReplaySinceLocked(afterSeq)
	if h.completed {
		closedCh := make(chan SequencedStreamEvent)
		close(closedCh)
		h.mu.Unlock()
		return replay, closedCh, func() {}, nil
	}
	if len(h.subs) >= h.maxSubs {
		h.mu.Unlock()
		return nil, nil, func() {}, ErrStreamHubMaxSubscribers
	}
	h.subSeq++
	id := h.subSeq
	sub := &streamHubSubscriber{
		id:     id,
		ch:     make(chan SequencedStreamEvent, h.subBuf),
		doneCh: make(chan struct{}),
	}
	h.subs[id] = sub
	h.mu.Unlock()

	var once sync.Once
	cleanup := func() {
		once.Do(func() {
			h.mu.Lock()
			if _, ok := h.subs[id]; ok {
				close(sub.doneCh)
				delete(h.subs, id)
			}
			h.mu.Unlock()
		})
	}
	return replay, sub.ch, cleanup, nil
}

func parseLastEventSeq(r *http.Request) uint64 {
	if r == nil {
		return 0
	}
	raw := strings.TrimSpace(r.Header.Get("Last-Event-ID"))
	if raw == "" && r.URL != nil {
		raw = strings.TrimSpace(r.URL.Query().Get("last_event_id"))
	}
	if raw == "" {
		return 0
	}
	n, err := strconv.ParseUint(raw, 10, 64)
	if err != nil {
		return 0
	}
	return n
}

// ServeSSE streams replayed (after Last-Event-ID) and live StreamEvents to w as W3C
// text/event-stream (`id: <seq>\nevent: <type>\ndata: <json>\n\n`), enforcing per-frame
// write deadlines via http.ResponseController and returning 503 if MaxSubscribers is full.
func (h *StreamBroadcastHub) ServeSSE(w http.ResponseWriter, r *http.Request) error {
	afterSeq := parseLastEventSeq(r)
	replay, liveCh, unsubscribe, err := h.Subscribe(afterSeq)
	if err != nil {
		if errors.Is(err, ErrStreamHubMaxSubscribers) {
			w.Header().Set("Retry-After", "2")
			http.Error(w, err.Error(), http.StatusServiceUnavailable)
			return err
		}
		http.Error(w, err.Error(), http.StatusGone)
		return err
	}
	defer unsubscribe()

	rc := http.NewResponseController(w)
	flusher, _ := w.(http.Flusher)

	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	writeFrame := func(item SequencedStreamEvent) error {
		_ = rc.SetWriteDeadline(time.Now().Add(h.writeLimit))
		evType := string(item.Event.Type)
		if evType == "" {
			evType = "message"
		}
		if _, wErr := fmt.Fprintf(w, "id: %d\nevent: %s\ndata: %s\n\n", item.Seq, evType, string(item.RawJSON)); wErr != nil {
			return wErr
		}
		if flusher != nil {
			flusher.Flush()
		}
		return nil
	}

	var highestSent uint64 = afterSeq
	for _, item := range replay {
		if item.Seq <= highestSent {
			continue
		}
		if wErr := writeFrame(item); wErr != nil {
			return wErr
		}
		highestSent = item.Seq
	}

	writeTerminal := func() error {
		h.mu.RLock()
		termErr := h.streamErr
		h.mu.RUnlock()
		_ = rc.SetWriteDeadline(time.Now().Add(h.writeLimit))
		if termErr != nil {
			errJSON, _ := json.Marshal(map[string]string{"error": termErr.Error()})
			_, wErr := fmt.Fprintf(w, "event: error\ndata: %s\n\n", string(errJSON))
			if flusher != nil {
				flusher.Flush()
			}
			return wErr
		}
		_, wErr := fmt.Fprint(w, "event: done\ndata: [DONE]\n\n")
		if flusher != nil {
			flusher.Flush()
		}
		return wErr
	}

	var reqDone <-chan struct{}
	if r != nil {
		reqDone = r.Context().Done()
	}

	for {
		select {
		case <-reqDone:
			return r.Context().Err()
		case item, ok := <-liveCh:
			if !ok {
				return writeTerminal()
			}
			if item.Seq <= highestSent {
				continue
			}
			if wErr := writeFrame(item); wErr != nil {
				return wErr
			}
			highestSent = item.Seq
		case <-h.doneCh:
			// Drain any buffered frames queued before completion signal.
			for {
				select {
				case item, ok := <-liveCh:
					if !ok {
						return writeTerminal()
					}
					if item.Seq > highestSent {
						if wErr := writeFrame(item); wErr != nil {
							return wErr
						}
						highestSent = item.Seq
					}
				default:
					return writeTerminal()
				}
			}
		}
	}
}
