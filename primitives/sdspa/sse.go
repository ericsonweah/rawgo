package sdspa

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// TopicAuthorizer validates whether r is authorized to subscribe to a real-time SDSPA SSE topic.
type TopicAuthorizer func(r *http.Request, topic string) error

// SSEEventType enumerates server-driven real-time SDSPA event types.
type SSEEventType string

const (
	SSEEventOOB        SSEEventType = "oob"
	SSEEventInvalidate SSEEventType = "invalidate"
	SSEEventReload     SSEEventType = "reload"
	SSEEventNavigate   SSEEventType = "navigate"
)

// SSEMessage represents a wire-serialized Server-Sent Event pushed to subscribed SDSPA clients.
type SSEMessage struct {
	ID         uint64       `json:"id"`
	Topic      string       `json:"topic"`
	Type       SSEEventType `json:"type"`
	Target     string       `json:"target,omitempty"`
	Swap       SwapMode     `json:"swap,omitempty"`
	HTML       string       `json:"html,omitempty"`
	URL        string       `json:"url,omitempty"`
	Revalidate bool         `json:"revalidate,omitempty"`
	Version    string       `json:"version,omitempty"`
	Timestamp  int64        `json:"ts"`
}

type sseClient struct {
	id     uint64
	topics map[string]struct{}
	sendCh chan []byte
	doneCh chan struct{}
	once   sync.Once
}

func (c *sseClient) close() {
	c.once.Do(func() {
		close(c.doneCh)
	})
}

type sseReplayItem struct {
	id     uint64
	topics map[string]struct{}
	frame  []byte
}

// sseBroker manages optional Server-Sent Events subscriptions for server-driven OOB swaps and cache invalidation.
// Zero goroutines are started until a client actually connects, and all connections close cleanly on Shutdown.
type sseBroker struct {
	mu               sync.RWMutex
	clients          map[uint64]*sseClient
	nextClientID     atomic.Uint64
	nextEventID      atomic.Uint64
	replay           []sseReplayItem
	replayCap        int
	sendBufSize      int
	maxClients       int
	heartbeat        time.Duration
	disconnectOnSlow bool
	authorizer       TopicAuthorizer
	closed           atomic.Bool

	activeClients atomic.Int64
	published     atomic.Uint64
	dropped       atomic.Uint64
}

func newSSEBroker(cfg Config) *sseBroker {
	replayCap := cfg.SSEReplayCapacity
	if replayCap <= 0 {
		replayCap = 128
	}
	bufSize := cfg.SSESendBufferSize
	if bufSize <= 0 {
		bufSize = 32
	}
	maxClients := cfg.SSEMaxClients
	if maxClients <= 0 {
		maxClients = 1024
	}
	hb := cfg.SSEHeartbeatInterval
	if hb <= 0 {
		hb = 20 * time.Second
	}
	return &sseBroker{
		clients:          make(map[uint64]*sseClient),
		replay:           make([]sseReplayItem, 0, replayCap),
		replayCap:        replayCap,
		sendBufSize:      bufSize,
		maxClients:       maxClients,
		heartbeat:        hb,
		disconnectOnSlow: cfg.SSEDisconnectSlowConsumer,
		authorizer:       cfg.TopicAuthorizer,
	}
}

func formatSSEFrame(id uint64, eventType SSEEventType, payload []byte) []byte {
	var b strings.Builder
	b.Grow(len(payload) + 48)
	b.WriteString("id: ")
	b.WriteString(strconv.FormatUint(id, 10))
	b.WriteByte('\n')
	b.WriteString("event: ")
	b.WriteString(string(eventType))
	b.WriteByte('\n')
	b.WriteString("data: ")
	b.Write(payload)
	b.WriteString("\n\n")
	return []byte(b.String())
}

func (b *sseBroker) publish(msg SSEMessage, topics ...string) (int, error) {
	if b.closed.Load() {
		return 0, ErrEngineClosed
	}
	if len(topics) == 0 {
		topics = []string{"global"}
	}
	topicSet := make(map[string]struct{}, len(topics))
	for _, t := range topics {
		clean := strings.TrimSpace(t)
		if clean != "" {
			topicSet[clean] = struct{}{}
			if msg.Topic == "" {
				msg.Topic = clean
			}
		}
	}
	if len(topicSet) == 0 {
		return 0, errors.New("sdspa: empty SSE topic")
	}

	id := b.nextEventID.Add(1)
	msg.ID = id
	msg.Timestamp = time.Now().UTC().UnixMilli()

	rawJSON, err := json.Marshal(msg)
	if err != nil {
		return 0, err
	}
	frame := formatSSEFrame(id, msg.Type, rawJSON)

	b.mu.Lock()
	if len(b.replay) >= b.replayCap {
		copy(b.replay, b.replay[1:])
		b.replay[len(b.replay)-1] = sseReplayItem{id: id, topics: topicSet, frame: frame}
	} else {
		b.replay = append(b.replay, sseReplayItem{id: id, topics: topicSet, frame: frame})
	}

	var matched []*sseClient
	for _, cl := range b.clients {
		for t := range topicSet {
			if _, ok := cl.topics[t]; ok {
				matched = append(matched, cl)
				break
			}
		}
	}
	b.mu.Unlock()

	delivered := 0
	for _, cl := range matched {
		select {
		case cl.sendCh <- frame:
			delivered++
		default:
			b.dropped.Add(1)
			if b.disconnectOnSlow {
				cl.close()
			}
		}
	}
	b.published.Add(1)
	return delivered, nil
}

func (b *sseBroker) serveHTTP(w http.ResponseWriter, r *http.Request) {
	if b.closed.Load() {
		http.Error(w, "service shutting down", http.StatusServiceUnavailable)
		return
	}
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}

	rawTopics := r.URL.Query()["topic"]
	if len(rawTopics) == 0 {
		if csv := strings.TrimSpace(r.URL.Query().Get("topics")); csv != "" {
			rawTopics = strings.Split(csv, ",")
		}
	}
	if len(rawTopics) == 0 {
		rawTopics = []string{"global"}
	}

	topicMap := make(map[string]struct{}, len(rawTopics))
	for _, rt := range rawTopics {
		for _, part := range strings.Split(rt, ",") {
			t := strings.TrimSpace(part)
			if t == "" || len(t) > 128 || containsControlChars(t) {
				continue
			}
			if b.authorizer != nil {
				if err := b.authorizer(r, t); err != nil {
					http.Error(w, "forbidden topic", http.StatusForbidden)
					return
				}
			} else if !strings.HasPrefix(t, "public:") && t != "global" {
				// Fail closed on private-looking topics when no custom TopicAuthorizer is configured!
				http.Error(w, "topic authorizer required for non-public topics", http.StatusForbidden)
				return
			}
			topicMap[t] = struct{}{}
		}
	}
	if len(topicMap) == 0 {
		http.Error(w, "no valid topics", http.StatusBadRequest)
		return
	}

	cl := &sseClient{
		id:     b.nextClientID.Add(1),
		topics: topicMap,
		sendCh: make(chan []byte, b.sendBufSize),
		doneCh: make(chan struct{}),
	}

	var replayFrames [][]byte
	lastIDStr := strings.TrimSpace(r.Header.Get("Last-Event-ID"))
	if lastIDStr == "" {
		lastIDStr = strings.TrimSpace(r.URL.Query().Get("lastEventId"))
	}
	lastID, hasLastID := uint64(0), false
	if lastIDStr != "" {
		if parsed, err := strconv.ParseUint(lastIDStr, 10, 64); err == nil {
			lastID = parsed
			hasLastID = true
		}
	}

	b.mu.Lock()
	if len(b.clients) >= b.maxClients {
		b.mu.Unlock()
		http.Error(w, "too many active SSE connections", http.StatusServiceUnavailable)
		return
	}
	b.clients[cl.id] = cl
	b.activeClients.Add(1)
	if hasLastID {
		for _, item := range b.replay {
			if item.id <= lastID {
				continue
			}
			for t := range item.topics {
				if _, ok := topicMap[t]; ok {
					replayFrames = append(replayFrames, item.frame)
					break
				}
			}
		}
	}
	b.mu.Unlock()

	defer func() {
		cl.close()
		b.mu.Lock()
		if _, exists := b.clients[cl.id]; exists {
			delete(b.clients, cl.id)
			b.activeClients.Add(-1)
		}
		b.mu.Unlock()
	}()

	h := w.Header()
	h.Set("Content-Type", "text/event-stream; charset=utf-8")
	h.Set("Cache-Control", "no-cache, no-store, must-revalidate")
	h.Set("Connection", "keep-alive")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
	w.WriteHeader(http.StatusOK)

	_, _ = fmt.Fprintf(w, "retry: 2500\n: connected id=%d\n\n", cl.id)
	for _, rf := range replayFrames {
		if _, err := w.Write(rf); err != nil {
			return
		}
	}
	flusher.Flush()

	ticker := time.NewTicker(b.heartbeat)
	defer ticker.Stop()

	ctx := r.Context()
	for {
		select {
		case <-ctx.Done():
			return
		case <-cl.doneCh:
			return
		case frame := <-cl.sendCh:
			if _, err := w.Write(frame); err != nil {
				return
			}
			flusher.Flush()
		case <-ticker.C:
			if _, err := w.Write([]byte(": heartbeat\n\n")); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}

func (b *sseBroker) shutdown(ctx context.Context) error {
	b.closed.Store(true)
	b.mu.Lock()
	clients := make([]*sseClient, 0, len(b.clients))
	for _, cl := range b.clients {
		clients = append(clients, cl)
	}
	b.mu.Unlock()

	for _, cl := range clients {
		cl.close()
	}

	// Wait briefly for handler goroutines to exit or ctx deadline
	for {
		if b.activeClients.Load() <= 0 {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(5 * time.Millisecond):
		}
	}
}
