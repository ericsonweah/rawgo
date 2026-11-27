// Package realtime provides a native Server-Sent Events (SSE) broker and HTTP
// handler with channel authorization, Last-Event-ID replay buffering, disconnect
// cleanup, and slow-client resource bounds using only the Go standard library.
package realtime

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

var (
	// ErrUnauthorizedTopic indicates the subscriber is not permitted to access the topic.
	ErrUnauthorizedTopic = errors.New("realtime: unauthorized topic subscription")
	// ErrMaxClientsReached indicates the broker has reached its maximum concurrent connections.
	ErrMaxClientsReached = errors.New("realtime: maximum concurrent connections reached")
	// ErrInvalidTopic indicates an empty or malformed topic name.
	ErrInvalidTopic = errors.New("realtime: invalid topic name")
)

// Message represents a single Server-Sent Event frame published to a topic.
type Message struct {
	ID        uint64    `json:"id"`
	Topic     string    `json:"topic"`
	Event     string    `json:"event"`
	Data      string    `json:"data"`
	Timestamp time.Time `json:"timestamp"`
}

// AuthorizeFunc validates whether request r is permitted to subscribe to topic.
type AuthorizeFunc func(r *http.Request, topic string) error

// Options configures a realtime SSE Broker.
type Options struct {
	Authorize                 AuthorizeFunc
	ClientBuffer              int
	ReplayCapacity            int
	MaxClients                int
	DisconnectOnSlowConsumer  bool
	HeartbeatInterval         time.Duration
}

type subscriber struct {
	id         uint64
	topic      string
	ch         chan Message
	disconnect chan struct{}
	closeOnce  sync.Once
}

func (s *subscriber) triggerDisconnect() {
	s.closeOnce.Do(func() {
		close(s.disconnect)
	})
}

// BrokerStats reports active connections, published messages, and slow-consumer drops.
type BrokerStats struct {
	ActiveClients   int   `json:"active_clients"`
	PublishedTotal  int64 `json:"published_total"`
	DroppedSlow     int64 `json:"dropped_slow"`
	SlowDisconnects int64 `json:"slow_disconnects"`
}

// Broker manages SSE topic subscriptions, bounded per-client buffers, and replay history.
type Broker struct {
	mu                       sync.RWMutex
	authorize                AuthorizeFunc
	clientBuffer             int
	replayCapacity           int
	maxClients               int
	disconnectOnSlowConsumer bool
	heartbeatInterval        time.Duration

	nextSubID atomic.Uint64
	nextMsgID atomic.Uint64
	subs      map[uint64]*subscriber
	replay    []Message
	closed    bool

	publishedTotal  atomic.Int64
	droppedSlow     atomic.Int64
	slowDisconnects atomic.Int64
}

// NewBroker creates an SSE Broker with bounded client buffers and replay history.
func NewBroker(opts Options) *Broker {
	if opts.ClientBuffer <= 0 {
		opts.ClientBuffer = 16
	}
	if opts.ReplayCapacity <= 0 {
		opts.ReplayCapacity = 64
	}
	if opts.MaxClients <= 0 {
		opts.MaxClients = 256
	}
	if opts.HeartbeatInterval <= 0 {
		opts.HeartbeatInterval = 15 * time.Second
	}
	return &Broker{
		authorize:                opts.Authorize,
		clientBuffer:             opts.ClientBuffer,
		replayCapacity:           opts.ReplayCapacity,
		maxClients:               opts.MaxClients,
		disconnectOnSlowConsumer: opts.DisconnectOnSlowConsumer,
		heartbeatInterval:        opts.HeartbeatInterval,
		subs:                     make(map[uint64]*subscriber),
		replay:                   make([]Message, 0, opts.ReplayCapacity),
	}
}

func validTopicAndEvent(s string) bool {
	return s != "" && !strings.ContainsAny(s, "\r\n\x00")
}

// Publish sends an event with payload (string, []byte, or JSON-marshaled value) to all
// subscribers matching topic. Slow clients whose buffers are full never block Publish.
func (b *Broker) Publish(topic, eventName string, payload any) (int, error) {
	topic = strings.TrimSpace(topic)
	eventName = strings.TrimSpace(eventName)
	if eventName == "" {
		eventName = "message"
	}
	if !validTopicAndEvent(topic) || !validTopicAndEvent(eventName) {
		return 0, ErrInvalidTopic
	}

	var dataStr string
	switch v := payload.(type) {
	case string:
		dataStr = v
	case []byte:
		dataStr = string(v)
	default:
		jb, err := json.Marshal(v)
		if err != nil {
			return 0, err
		}
		dataStr = string(jb)
	}

	msg := Message{
		ID:        b.nextMsgID.Add(1),
		Topic:     topic,
		Event:     eventName,
		Data:      dataStr,
		Timestamp: time.Now().UTC(),
	}

	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return 0, errors.New("realtime: broker is closed")
	}
	if len(b.replay) >= b.replayCapacity {
		copy(b.replay, b.replay[1:])
		b.replay[len(b.replay)-1] = msg
	} else {
		b.replay = append(b.replay, msg)
	}

	targets := make([]*subscriber, 0, len(b.subs))
	for _, sub := range b.subs {
		if sub.topic == topic || sub.topic == "*" {
			targets = append(targets, sub)
		}
	}
	b.mu.Unlock()

	delivered := 0
	for _, sub := range targets {
		select {
		case sub.ch <- msg:
			delivered++
		default:
			// Slow consumer pressure handling: never block publisher
			b.droppedSlow.Add(1)
			if b.disconnectOnSlowConsumer {
				b.slowDisconnects.Add(1)
				sub.triggerDisconnect()
			} else {
				// Drop oldest queued message in client's buffer to make room
				select {
				case <-sub.ch:
				default:
				}
				select {
				case sub.ch <- msg:
					delivered++
				default:
				}
			}
		}
	}
	b.publishedTotal.Add(1)
	return delivered, nil
}

// Subscribe creates an in-process subscription for topic and returns a message channel,
// disconnect signal channel, and an unsubscribe cleanup function.
func (b *Broker) Subscribe(topic string, lastEventID uint64) (<-chan Message, <-chan struct{}, func(), error) {
	topic = strings.TrimSpace(topic)
	if !validTopicAndEvent(topic) {
		return nil, nil, nil, ErrInvalidTopic
	}

	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return nil, nil, nil, errors.New("realtime: broker is closed")
	}
	if len(b.subs) >= b.maxClients {
		b.mu.Unlock()
		return nil, nil, nil, ErrMaxClientsReached
	}

	var missed []Message
	if lastEventID > 0 {
		for _, m := range b.replay {
			if m.ID > lastEventID && (m.Topic == topic || topic == "*") {
				missed = append(missed, m)
			}
		}
	}

	bufSize := b.clientBuffer
	if len(missed) > bufSize {
		bufSize = len(missed)
	}
	sub := &subscriber{
		id:         b.nextSubID.Add(1),
		topic:      topic,
		ch:         make(chan Message, bufSize),
		disconnect: make(chan struct{}),
	}
	for _, m := range missed {
		sub.ch <- m
	}
	b.subs[sub.id] = sub
	b.mu.Unlock()

	var unsubOnce sync.Once
	cleanup := func() {
		unsubOnce.Do(func() {
			b.mu.Lock()
			delete(b.subs, sub.id)
			b.mu.Unlock()
			sub.triggerDisconnect()
		})
	}
	return sub.ch, sub.disconnect, cleanup, nil
}

// ServeHTTP streams Server-Sent Events for the requested topic ("?topic=..." or default "global").
func (b *Broker) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "Streaming unsupported", http.StatusInternalServerError)
		return
	}

	topic := strings.TrimSpace(r.URL.Query().Get("topic"))
	if topic == "" {
		topic = "global"
	}
	if !validTopicAndEvent(topic) {
		http.Error(w, "Bad Request: invalid topic", http.StatusBadRequest)
		return
	}

	if b.authorize != nil {
		if err := b.authorize(r, topic); err != nil {
			if errors.Is(err, ErrUnauthorizedTopic) {
				http.Error(w, "Forbidden", http.StatusForbidden)
			} else {
				http.Error(w, "Unauthorized", http.StatusUnauthorized)
			}
			return
		}
	}

	var lastID uint64
	rawLastID := strings.TrimSpace(r.Header.Get("Last-Event-ID"))
	if rawLastID == "" {
		rawLastID = strings.TrimSpace(r.URL.Query().Get("last_event_id"))
	}
	if rawLastID != "" {
		if parsed, err := strconv.ParseUint(rawLastID, 10, 64); err == nil {
			lastID = parsed
		}
	}

	msgCh, discCh, cleanup, err := b.Subscribe(topic, lastID)
	if err != nil {
		if errors.Is(err, ErrMaxClientsReached) {
			http.Error(w, "Too Many Connections", http.StatusServiceUnavailable)
			return
		}
		http.Error(w, "Bad Request", http.StatusBadRequest)
		return
	}
	defer cleanup()

	h := w.Header()
	h.Set("Content-Type", "text/event-stream; charset=utf-8")
	h.Set("Cache-Control", "no-cache, no-transform")
	h.Set("Connection", "keep-alive")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	_, _ = fmt.Fprintf(w, ": connected topic=%s\n\n", topic)
	flusher.Flush()

	ticker := time.NewTicker(b.heartbeatInterval)
	defer ticker.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-discCh:
			return
		case <-ticker.C:
			if _, err := fmt.Fprint(w, ": heartbeat\n\n"); err != nil {
				return
			}
			flusher.Flush()
		case msg := <-msgCh:
			if err := writeSSEFrame(w, msg); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}

func writeSSEFrame(w http.ResponseWriter, msg Message) error {
	if _, err := fmt.Fprintf(w, "id: %d\nevent: %s\n", msg.ID, msg.Event); err != nil {
		return err
	}
	lines := strings.Split(msg.Data, "\n")
	for _, line := range lines {
		line = strings.TrimSuffix(line, "\r")
		if _, err := fmt.Fprintf(w, "data: %s\n", line); err != nil {
			return err
		}
	}
	_, err := fmt.Fprint(w, "\n")
	return err
}

// Shutdown disconnects all active SSE subscribers and closes the broker.
func (b *Broker) Shutdown(ctx context.Context) error {
	b.mu.Lock()
	b.closed = true
	for id, sub := range b.subs {
		sub.triggerDisconnect()
		delete(b.subs, id)
	}
	b.mu.Unlock()
	return ctx.Err()
}

// Stats returns a snapshot of broker connection and delivery counters.
func (b *Broker) Stats() BrokerStats {
	b.mu.RLock()
	active := len(b.subs)
	b.mu.RUnlock()
	return BrokerStats{
		ActiveClients:   active,
		PublishedTotal:  b.publishedTotal.Load(),
		DroppedSlow:     b.droppedSlow.Load(),
		SlowDisconnects: b.slowDisconnects.Load(),
	}
}
