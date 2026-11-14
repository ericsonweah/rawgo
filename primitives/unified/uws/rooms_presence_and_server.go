package uws

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// SlowConsumerPolicy defines how a Session behaves when its outbound queue
// reaches MaxOutboundMessages or MaxOutboundBytes.
type SlowConsumerPolicy uint8

const (
	// SlowConsumerDisconnect closes the slow client connection with ClosePolicyViolation (1008).
	SlowConsumerDisconnect SlowConsumerPolicy = iota
	// SlowConsumerDropNewest drops the newly enqueued message and keeps the session open.
	SlowConsumerDropNewest
	// SlowConsumerDropOldest evicts the oldest queued message(s) to make room for the new message.
	SlowConsumerDropOldest
)

// RoomPermission identifies the operation being authorized on a room.
type RoomPermission string

const (
	PermSubscribe RoomPermission = "subscribe"
	PermPublish   RoomPermission = "publish"
)

// RoomAuthorizer validates whether session is permitted to subscribe or publish to room.
type RoomAuthorizer func(ctx context.Context, session *Session, room string, perm RoomPermission) error

// ConnectionAuthenticator authenticates an incoming HTTP upgrade request before or during upgrade.
type ConnectionAuthenticator func(r *http.Request) (principal string, namespace string, meta map[string]string, expiresAt time.Time, err error)

// CredentialRevalidator re-checks credentials for a long-lived session when its credential expiry is reached.
type CredentialRevalidator func(ctx context.Context, session *Session) (newExpiresAt time.Time, err error)

// MessageAuthorizer authorizes an individual routed Envelope before its handler executes.
type MessageAuthorizer func(ctx *Context) error

// EventType identifies a structured diagnostic lifecycle event.
type EventType string

const (
	EventUpgradeSuccess  EventType = "ws.upgrade.success"
	EventUpgradeRejected EventType = "ws.upgrade.rejected"
	EventSessionClosed   EventType = "ws.session.closed"
	EventAuthFailure     EventType = "ws.auth.failure"
	EventRateLimited     EventType = "ws.rate.limited"
	EventSlowConsumer    EventType = "ws.slow.consumer"
	EventRoomJoined      EventType = "ws.room.joined"
	EventRoomLeft        EventType = "ws.room.left"
	EventRPCTimeout      EventType = "ws.rpc.timeout"
	EventOverload        EventType = "ws.overload.dropped"
	EventHandlerPanic    EventType = "ws.handler.panic"
)

// DiagnosticEvent carries structured, secret-redacted diagnostic telemetry.
type DiagnosticEvent struct {
	Type       EventType
	Timestamp  time.Time
	SessionID  string
	Principal  string
	Namespace  string
	RemoteAddr string
	Route      string
	Room       string
	Code       ErrorCode
	Message    string
	Meta       map[string]string
}

// EventHook receives structured diagnostic events from the Server.
type EventHook func(ev DiagnosticEvent)

// MetricsSnapshot provides a point-in-time view of WebSocket server operational counters.
type MetricsSnapshot struct {
	ActiveConnections       int64
	ActiveInFlight          int64
	TotalUpgrades           uint64
	RejectedUpgrades        uint64
	TotalMessagesIn         uint64
	TotalMessagesOut        uint64
	TotalBytesIn            uint64
	TotalBytesOut           uint64
	TotalRPCRequests        uint64
	TotalRPCTimeouts        uint64
	LateRPCResponses        uint64
	SlowConsumerDrops       uint64
	SlowConsumerDisconnects uint64
	RateLimitDrops          uint64
	InFlightOverloadDrops   uint64
	AuthFailures            uint64
	ActiveRooms             int64
	ActiveSubscriptions     int64
	HandlerErrors           uint64
	HandlerPanics           uint64
}

type serverMetrics struct {
	activeConnections       atomic.Int64
	activeInFlight          atomic.Int64
	totalUpgrades           atomic.Uint64
	rejectedUpgrades        atomic.Uint64
	totalMessagesIn         atomic.Uint64
	totalMessagesOut        atomic.Uint64
	totalBytesIn            atomic.Uint64
	totalBytesOut           atomic.Uint64
	totalRPCRequests        atomic.Uint64
	totalRPCTimeouts        atomic.Uint64
	lateRPCResponses        atomic.Uint64
	slowConsumerDrops       atomic.Uint64
	slowConsumerDisconnects atomic.Uint64
	rateLimitDrops          atomic.Uint64
	inFlightOverloadDrops   atomic.Uint64
	authFailures            atomic.Uint64
	activeRooms             atomic.Int64
	activeSubscriptions     atomic.Int64
	handlerErrors           atomic.Uint64
	handlerPanics           atomic.Uint64
}

type outboundItem struct {
	op                   Opcode
	data                 []byte
	preCompressed        []byte
	compressionAttempted bool
	preValidatedUTF8     bool
}

func isJSONCodec(c Codec) bool {
	_, ok := c.(*JSONCodec)
	return ok
}

func isBinaryOpcodeCodec(c Codec) bool {
	switch c.(type) {
	case *BinaryOpcodeCodec, BinaryOpcodeCodec:
		return true
	default:
		return false
	}
}

// TokenBucketLimiter implements a concurrency-safe token bucket rate limiter.
type TokenBucketLimiter struct {
	mu         sync.Mutex
	ratePerSec float64
	burst      float64
	tokens     float64
	lastRefill time.Time
}

// NewTokenBucketLimiter creates a token bucket limiter with ratePerSec and burst capacity.
func NewTokenBucketLimiter(ratePerSec float64, burst int) *TokenBucketLimiter {
	if burst <= 0 {
		burst = 1
	}
	return &TokenBucketLimiter{
		ratePerSec: ratePerSec,
		burst:      float64(burst),
		tokens:     float64(burst),
		lastRefill: time.Now(),
	}
}

// Allow consumes one token if available and returns true, or returns false if rate-limited.
func (l *TokenBucketLimiter) Allow() bool {
	if l == nil || l.ratePerSec <= 0 {
		return true
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	elapsed := now.Sub(l.lastRefill).Seconds()
	if elapsed > 0 {
		l.tokens += elapsed * l.ratePerSec
		if l.tokens > l.burst {
			l.tokens = l.burst
		}
		l.lastRefill = now
	}
	if l.tokens >= 1.0 {
		l.tokens -= 1.0
		return true
	}
	return false
}

// Session represents an active server-side WebSocket connection with bounded
// outbound queuing, room subscriptions, metadata, and bidirectional RPC support.
type Session struct {
	id          string
	conn        *Conn
	server      *Server
	hub         *Hub
	codec       Codec
	rpc         *rpcTracker
	limiter     *TokenBucketLimiter
	ctx         context.Context
	cancel      context.CancelFunc

	metaMu      sync.RWMutex
	principal   string
	namespace   string
	meta        map[string]string
	credExpiry  time.Time
	rooms       map[string]struct{}

	queueMu     sync.Mutex
	queueCond   *sync.Cond
	queue       []outboundItem
	queuedBytes int64
	maxMsgs     int
	maxBytes    int64
	policy      SlowConsumerPolicy
	queueClosed bool

	closeOnce   sync.Once
	writerDone  chan struct{}
	inFlightWG  sync.WaitGroup
	inFlightSem chan struct{}
}

func newSession(
	id string,
	conn *Conn,
	server *Server,
	hub *Hub,
	codec Codec,
	maxMsgs int,
	maxBytes int64,
	policy SlowConsumerPolicy,
	maxPendingRPC int,
	limiter *TokenBucketLimiter,
) *Session {
	if maxMsgs <= 0 {
		maxMsgs = 128
	}
	if maxBytes <= 0 {
		maxBytes = 4 * 1024 * 1024
	}
	if codec == nil {
		codec = DefaultJSONCodec()
	}
	var inFlightSem chan struct{}
	if server != nil && server.cfg.MaxInFlightPerSession > 0 {
		inFlightSem = make(chan struct{}, server.cfg.MaxInFlightPerSession)
	}
	ctx, cancel := context.WithCancel(context.Background())
	s := &Session{
		id:          id,
		conn:        conn,
		server:      server,
		hub:         hub,
		codec:       codec,
		rpc:         newRPCTracker(maxPendingRPC),
		limiter:     limiter,
		ctx:         ctx,
		cancel:      cancel,
		namespace:   "default",
		meta:        make(map[string]string),
		rooms:       make(map[string]struct{}),
		queue:       make([]outboundItem, 0, 16),
		maxMsgs:     maxMsgs,
		maxBytes:    maxBytes,
		policy:      policy,
		writerDone:  make(chan struct{}),
		inFlightSem: inFlightSem,
	}
	s.queueCond = sync.NewCond(&s.queueMu)
	return s
}

// ID returns the unique session identifier.
func (s *Session) ID() string { return s.id }

// Conn returns the underlying WebSocket Conn.
func (s *Session) Conn() *Conn { return s.conn }

// Hub returns the multi-tenant Hub managing this Session.
func (s *Session) Hub() *Hub { return s.hub }

// ServerHub returns the multi-tenant Hub managing this Session (alias for Hub).
func (s *Session) ServerHub() *Hub { return s.hub }

// Context returns the session lifecycle context.
func (s *Session) Context() context.Context { return s.ctx }

// Principal returns the authenticated principal identity for the session.
func (s *Session) Principal() string {
	s.metaMu.RLock()
	defer s.metaMu.RUnlock()
	return s.principal
}

// SetPrincipal updates the authenticated principal identity.
func (s *Session) SetPrincipal(p string) {
	s.metaMu.Lock()
	s.principal = p
	s.metaMu.Unlock()
}

// Namespace returns the tenant namespace assigned to the session.
func (s *Session) Namespace() string {
	s.metaMu.RLock()
	defer s.metaMu.RUnlock()
	if s.namespace == "" {
		return "default"
	}
	return s.namespace
}

// SetNamespace updates the tenant namespace for the session.
func (s *Session) SetNamespace(ns string) {
	if strings.TrimSpace(ns) == "" {
		ns = "default"
	}
	s.metaMu.Lock()
	s.namespace = ns
	s.metaMu.Unlock()
}

// SetMeta sets a key/value metadata entry on the session.
func (s *Session) SetMeta(key, value string) {
	s.metaMu.Lock()
	if s.meta == nil {
		s.meta = make(map[string]string)
	}
	s.meta[key] = value
	s.metaMu.Unlock()
}

// GetMeta retrieves a metadata entry from the session.
func (s *Session) GetMeta(key string) string {
	s.metaMu.RLock()
	defer s.metaMu.RUnlock()
	return s.meta[key]
}

// Metadata returns a copy of the session's metadata map.
func (s *Session) Metadata() map[string]string {
	s.metaMu.RLock()
	defer s.metaMu.RUnlock()
	if len(s.meta) == 0 {
		return nil
	}
	out := make(map[string]string, len(s.meta))
	for k, v := range s.meta {
		out[k] = v
	}
	return out
}

// SetCredentialExpiry sets the timestamp at which the session's credentials expire.
func (s *Session) SetCredentialExpiry(expiresAt time.Time) {
	s.metaMu.Lock()
	s.credExpiry = expiresAt
	s.metaMu.Unlock()
}

// CredentialExpiry returns the session's credential expiry timestamp.
func (s *Session) CredentialExpiry() time.Time {
	s.metaMu.RLock()
	defer s.metaMu.RUnlock()
	return s.credExpiry
}

// IsCredentialExpired reports whether the session's credentials have expired at now.
func (s *Session) IsCredentialExpired(now time.Time) bool {
	s.metaMu.RLock()
	exp := s.credExpiry
	s.metaMu.RUnlock()
	return !exp.IsZero() && !now.Before(exp)
}

// Rooms returns a sorted slice of room names the session is currently subscribed to.
func (s *Session) Rooms() []string {
	s.metaMu.RLock()
	defer s.metaMu.RUnlock()
	out := make([]string, 0, len(s.rooms))
	for r := range s.rooms {
		out = append(out, r)
	}
	sort.Strings(out)
	return out
}

// QueuedMessages returns the current number of messages in the session's outbound buffer.
func (s *Session) QueuedMessages() int {
	s.queueMu.Lock()
	defer s.queueMu.Unlock()
	return len(s.queue)
}

// QueuedBytes returns the current number of bytes in the session's outbound buffer.
func (s *Session) QueuedBytes() int64 {
	s.queueMu.Lock()
	defer s.queueMu.Unlock()
	return s.queuedBytes
}

// SendEnvelope encodes env with the session's Codec and enqueues it into the bounded outbound queue.
func (s *Session) SendEnvelope(env Envelope) error {
	op, data, err := s.codec.Encode(env)
	if err != nil {
		return err
	}
	return s.enqueuePrepared(outboundItem{
		op:               op,
		data:             data,
		preValidatedUTF8: op == OpcodeText && isJSONCodec(s.codec),
	})
}

// SendEvent constructs an event Envelope and enqueues it for delivery.
func (s *Session) SendEvent(route string, payload any) error {
	env, err := NewEventEnvelope(route, payload)
	if err != nil {
		return err
	}
	return s.SendEnvelope(env)
}

// SendText enqueues a raw UTF-8 text message.
func (s *Session) SendText(text string) error {
	b := []byte(text)
	if !isValidUTF8(b) {
		return ErrInvalidUTF8
	}
	return s.enqueuePrepared(outboundItem{
		op:               OpcodeText,
		data:             b,
		preValidatedUTF8: true,
	})
}

// SendBinary enqueues a raw binary message.
func (s *Session) SendBinary(data []byte) error {
	cp := make([]byte, len(data))
	copy(cp, data)
	return s.enqueueRaw(OpcodeBinary, cp)
}

func (s *Session) enqueueRaw(op Opcode, data []byte) error {
	return s.enqueuePrepared(outboundItem{op: op, data: data})
}

func (s *Session) enqueuePrepared(item outboundItem) error {
	itemBytes := int64(len(item.data))
	if itemBytes > s.maxBytes {
		return &WSError{
			Code:    CodeMessageTooLarge,
			Message: fmt.Sprintf("outbound message (%d bytes) exceeds session queue byte cap (%d)", itemBytes, s.maxBytes),
			Cause:   ErrMessageTooLarge,
		}
	}

	s.queueMu.Lock()
	if s.queueClosed {
		s.queueMu.Unlock()
		return ErrClosed
	}

	wouldOverflow := func() bool {
		return len(s.queue) >= s.maxMsgs || (s.queuedBytes+itemBytes) > s.maxBytes
	}

	if wouldOverflow() {
		switch s.policy {
		case SlowConsumerDropNewest:
			s.queueMu.Unlock()
			if s.server != nil {
				s.server.metrics.slowConsumerDrops.Add(1)
				s.server.emitEvent(DiagnosticEvent{
					Type:      EventSlowConsumer,
					SessionID: s.id,
					Principal: s.Principal(),
					Namespace: s.Namespace(),
					Code:      CodeSlowConsumer,
					Message:   "dropped newest outbound message for slow consumer",
				})
			}
			return &WSError{Code: CodeSlowConsumer, Message: "outbound queue full (dropped newest)", Cause: ErrSlowConsumer}

		case SlowConsumerDropOldest:
			dropped := uint64(0)
			for len(s.queue) > 0 && wouldOverflow() {
				oldest := s.queue[0]
				s.queue[0] = outboundItem{}
				s.queue = s.queue[1:]
				s.queuedBytes -= int64(len(oldest.data))
				dropped++
			}
			if s.server != nil && dropped > 0 {
				s.server.metrics.slowConsumerDrops.Add(dropped)
				s.server.emitEvent(DiagnosticEvent{
					Type:      EventSlowConsumer,
					SessionID: s.id,
					Principal: s.Principal(),
					Namespace: s.Namespace(),
					Code:      CodeSlowConsumer,
					Message:   fmt.Sprintf("evicted %d oldest queued message(s) for slow consumer", dropped),
				})
			}
			if wouldOverflow() {
				s.queueMu.Unlock()
				return &WSError{Code: CodeSlowConsumer, Message: "outbound queue full", Cause: ErrSlowConsumer}
			}

		default: // SlowConsumerDisconnect
			s.queueClosed = true
			s.queueCond.Broadcast()
			s.queueMu.Unlock()
			if s.server != nil {
				s.server.metrics.slowConsumerDisconnects.Add(1)
				s.server.emitEvent(DiagnosticEvent{
					Type:      EventSlowConsumer,
					SessionID: s.id,
					Principal: s.Principal(),
					Namespace: s.Namespace(),
					Code:      CodeSlowConsumer,
					Message:   "disconnecting slow consumer exceeding outbound queue limits",
				})
			}
			go func() {
				_ = s.Close(ClosePolicyViolation, "slow consumer")
			}()
			return &WSError{Code: CodeSlowConsumer, Message: "slow consumer disconnected", Cause: ErrSlowConsumer}
		}
	}

	s.queue = append(s.queue, item)
	s.queuedBytes += itemBytes
	s.queueCond.Signal()
	s.queueMu.Unlock()
	return nil
}

func (s *Session) startWriter() {
	go func() {
		defer close(s.writerDone)
		for {
			s.queueMu.Lock()
			for len(s.queue) == 0 && !s.queueClosed {
				s.queueCond.Wait()
			}
			if len(s.queue) == 0 && s.queueClosed {
				s.queueMu.Unlock()
				return
			}
			item := s.queue[0]
			s.queue[0] = outboundItem{}
			s.queue = s.queue[1:]
			s.queuedBytes -= int64(len(item.data))
			s.queueMu.Unlock()

			msgType := MessageBinary
			if item.op == OpcodeText {
				msgType = MessageText
			}
			err := s.conn.writePreparedMessage(
				s.ctx,
				msgType,
				item.data,
				item.preCompressed,
				item.compressionAttempted,
				item.preValidatedUTF8,
			)
			if err != nil {
				_ = s.Close(CloseGoingAway, "write error")
				return
			}
			if s.server != nil {
				s.server.metrics.totalMessagesOut.Add(1)
				s.server.metrics.totalBytesOut.Add(uint64(len(item.data)))
			}
		}
	}()
}

// Call executes a bidirectional Server-to-Client RPC request over the session,
// waiting for a correlated response or until ctx is cancelled/timed out.
// If ctx is cancelled before a response arrives, Call sends an explicit KindCancel
// envelope to the client.
func (s *Session) Call(ctx context.Context, route string, payload any) (Envelope, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	reqID := s.rpc.nextID("srv")
	reqEnv, err := NewRequestEnvelope(reqID, route, payload)
	if err != nil {
		return Envelope{}, err
	}
	ch, err := s.rpc.registerPending(reqID)
	if err != nil {
		return Envelope{}, err
	}
	defer s.rpc.removePending(reqID)

	if s.server != nil {
		s.server.metrics.totalRPCRequests.Add(1)
	}
	if err := s.SendEnvelope(reqEnv); err != nil {
		return Envelope{}, err
	}

	select {
	case resp, ok := <-ch:
		if !ok {
			return Envelope{}, ErrClosed
		}
		if resp.Kind == KindError || resp.Code != "" || resp.Status >= 400 {
			code := resp.Code
			if code == "" {
				code = CodeInternal
			}
			msg := resp.Error
			if msg == "" {
				msg = fmt.Sprintf("remote RPC error (status %d)", resp.Status)
			}
			return resp, &WSError{Code: code, Message: msg}
		}
		return resp, nil

	case <-ctx.Done():
		if s.server != nil {
			s.server.metrics.totalRPCTimeouts.Add(1)
			s.server.emitEvent(DiagnosticEvent{
				Type:      EventRPCTimeout,
				SessionID: s.id,
				Principal: s.Principal(),
				Namespace: s.Namespace(),
				Route:     route,
				Code:      CodeTimeout,
				Message:   "server-to-client RPC timed out or cancelled",
			})
		}
		_ = s.SendEnvelope(NewCancelEnvelope(reqID, route))
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return Envelope{}, &WSError{Code: CodeTimeout, Message: "RPC deadline exceeded", Cause: ErrTimeout}
		}
		return Envelope{}, &WSError{Code: CodeCanceled, Message: "RPC cancelled", Cause: ctx.Err()}

	case <-s.ctx.Done():
		return Envelope{}, ErrClosed
	}
}

// Close initiates a graceful WebSocket close handshake and releases all session resources.
func (s *Session) Close(code uint16, reason string) error {
	var closeErr error
	s.closeOnce.Do(func() {
		s.queueMu.Lock()
		s.queueClosed = true
		s.queueCond.Broadcast()
		s.queueMu.Unlock()

		s.rpc.closeAll()
		if s.hub != nil {
			s.hub.removeSessionAllRooms(s)
		}
		closeErr = s.conn.Close(code, reason)
		s.cancel()
	})
	return closeErr
}

// PresenceEntry describes a session's presence in a room.
type PresenceEntry struct {
	SessionID string            `json:"session_id"`
	Principal string            `json:"principal,omitempty"`
	Namespace string            `json:"namespace"`
	Room      string            `json:"room"`
	JoinedAt  time.Time         `json:"joined_at"`
	Meta      map[string]string `json:"meta,omitempty"`
}

type roomState struct {
	namespace   string
	name        string
	subscribers map[string]*Session
	presence    map[string]PresenceEntry
}

// Hub manages multi-tenant rooms, subscriptions, presence tracking, and bounded fan-out.
type Hub struct {
	mu                      sync.RWMutex
	sessions                map[string]*Session
	rooms                   map[string]*roomState
	authorizer              RoomAuthorizer
	maxSubscriptionsPerConn int
	maxSubscribersPerRoom   int
	server                  *Server
}

// NewHub creates a new multi-tenant room and presence Hub.
func NewHub(maxSubsPerConn, maxSubsPerRoom int, authorizer RoomAuthorizer) *Hub {
	if maxSubsPerConn <= 0 {
		maxSubsPerConn = 64
	}
	if maxSubsPerRoom <= 0 {
		maxSubsPerRoom = 10000
	}
	return &Hub{
		sessions:                make(map[string]*Session),
		rooms:                   make(map[string]*roomState),
		authorizer:              authorizer,
		maxSubscriptionsPerConn: maxSubsPerConn,
		maxSubscribersPerRoom:   maxSubsPerRoom,
	}
}

func qualifyRoomKey(namespace, room string) string {
	ns := strings.TrimSpace(namespace)
	if ns == "" {
		ns = "default"
	}
	return ns + "\x00" + strings.TrimSpace(room)
}

func (h *Hub) registerSession(s *Session) {
	h.mu.Lock()
	h.sessions[s.id] = s
	h.mu.Unlock()
}

func (h *Hub) unregisterSession(s *Session) {
	h.removeSessionAllRooms(s)
	h.mu.Lock()
	delete(h.sessions, s.id)
	h.mu.Unlock()
}

// GetSession looks up an active Session by ID.
func (h *Hub) GetSession(sessionID string) (*Session, bool) {
	h.mu.RLock()
	s, ok := h.sessions[sessionID]
	h.mu.RUnlock()
	return s, ok
}

// JoinRoom subscribes session to room within session.Namespace() after enforcing
// room authorization and subscription limits.
func (h *Hub) JoinRoom(ctx context.Context, session *Session, room string) error {
	room = strings.TrimSpace(room)
	if room == "" {
		return &WSError{Code: CodeInvalidEnvelope, Message: "room name must not be empty"}
	}
	if session == nil {
		return ErrClosed
	}
	if h.authorizer != nil {
		if err := h.authorizer(ctx, session, room, PermSubscribe); err != nil {
			if h.server != nil {
				h.server.metrics.authFailures.Add(1)
				h.server.emitEvent(DiagnosticEvent{
					Type:      EventAuthFailure,
					SessionID: session.id,
					Principal: session.Principal(),
					Namespace: session.Namespace(),
					Room:      room,
					Code:      CodeForbidden,
					Message:   err.Error(),
				})
			}
			return &WSError{Code: CodeForbidden, Message: "room subscription forbidden", Cause: ErrForbidden}
		}
	}

	ns := session.Namespace()
	rKey := qualifyRoomKey(ns, room)

	h.mu.Lock()
	session.metaMu.Lock()
	if _, already := session.rooms[room]; already {
		session.metaMu.Unlock()
		h.mu.Unlock()
		return nil
	}
	if len(session.rooms) >= h.maxSubscriptionsPerConn {
		session.metaMu.Unlock()
		h.mu.Unlock()
		return &WSError{
			Code:    CodeSubscriptionCap,
			Message: fmt.Sprintf("exceeded max subscriptions per connection (%d)", h.maxSubscriptionsPerConn),
			Cause:   ErrSubscriptionLimit,
		}
	}

	rs, exists := h.rooms[rKey]
	if !exists {
		rs = &roomState{
			namespace:   ns,
			name:        room,
			subscribers: make(map[string]*Session),
			presence:    make(map[string]PresenceEntry),
		}
		h.rooms[rKey] = rs
		if h.server != nil {
			h.server.metrics.activeRooms.Add(1)
		}
	}
	if len(rs.subscribers) >= h.maxSubscribersPerRoom {
		session.metaMu.Unlock()
		h.mu.Unlock()
		return &WSError{
			Code:    CodeSubscriptionCap,
			Message: fmt.Sprintf("room %q reached max subscribers (%d)", room, h.maxSubscribersPerRoom),
			Cause:   ErrSubscriptionLimit,
		}
	}

	session.rooms[room] = struct{}{}
	metaCopy := RedactSensitiveMeta(session.meta)
	principal := session.principal
	session.metaMu.Unlock()

	rs.subscribers[session.id] = session
	rs.presence[session.id] = PresenceEntry{
		SessionID: session.id,
		Principal: principal,
		Namespace: ns,
		Room:      room,
		JoinedAt:  time.Now().UTC(),
		Meta:      metaCopy,
	}
	if h.server != nil {
		h.server.metrics.activeSubscriptions.Add(1)
	}
	h.mu.Unlock()

	if h.server != nil {
		h.server.emitEvent(DiagnosticEvent{
			Type:      EventRoomJoined,
			SessionID: session.id,
			Principal: principal,
			Namespace: ns,
			Room:      room,
		})
	}
	return nil
}

// LeaveRoom unsubscribes session from room and cleans up empty room state.
func (h *Hub) LeaveRoom(session *Session, room string) bool {
	if session == nil {
		return false
	}
	room = strings.TrimSpace(room)
	ns := session.Namespace()
	rKey := qualifyRoomKey(ns, room)

	h.mu.Lock()
	session.metaMu.Lock()
	if _, ok := session.rooms[room]; !ok {
		session.metaMu.Unlock()
		h.mu.Unlock()
		return false
	}
	delete(session.rooms, room)
	principal := session.principal
	session.metaMu.Unlock()

	if rs, exists := h.rooms[rKey]; exists {
		delete(rs.subscribers, session.id)
		delete(rs.presence, session.id)
		if len(rs.subscribers) == 0 {
			delete(h.rooms, rKey)
			if h.server != nil {
				h.server.metrics.activeRooms.Add(-1)
			}
		}
	}
	if h.server != nil {
		h.server.metrics.activeSubscriptions.Add(-1)
	}
	h.mu.Unlock()

	if h.server != nil {
		h.server.emitEvent(DiagnosticEvent{
			Type:      EventRoomLeft,
			SessionID: session.id,
			Principal: principal,
			Namespace: ns,
			Room:      room,
		})
	}
	return true
}

func (h *Hub) removeSessionAllRooms(session *Session) {
	if session == nil {
		return
	}
	h.mu.Lock()
	session.metaMu.Lock()
	if len(session.rooms) == 0 {
		session.metaMu.Unlock()
		h.mu.Unlock()
		return
	}
	ns := session.namespace
	if ns == "" {
		ns = "default"
	}
	rooms := make([]string, 0, len(session.rooms))
	for r := range session.rooms {
		rooms = append(rooms, r)
	}
	session.rooms = make(map[string]struct{})
	session.metaMu.Unlock()

	for _, room := range rooms {
		rKey := qualifyRoomKey(ns, room)
		if rs, exists := h.rooms[rKey]; exists {
			delete(rs.subscribers, session.id)
			delete(rs.presence, session.id)
			if len(rs.subscribers) == 0 {
				delete(h.rooms, rKey)
				if h.server != nil {
					h.server.metrics.activeRooms.Add(-1)
				}
			}
		}
		if h.server != nil {
			h.server.metrics.activeSubscriptions.Add(-1)
		}
	}
	h.mu.Unlock()
}

// PublishToRoom fans out env to all subscribers of room within namespace.
// If sender is non-nil and a RoomAuthorizer is configured, PermPublish is verified first.
func (h *Hub) PublishToRoom(ctx context.Context, sender *Session, namespace, room string, env Envelope, excludeSender bool) (delivered int, dropped int, err error) {
	room = strings.TrimSpace(room)
	if room == "" {
		return 0, 0, &WSError{Code: CodeInvalidEnvelope, Message: "room name must not be empty"}
	}
	if namespace == "" {
		if sender != nil {
			namespace = sender.Namespace()
		} else {
			namespace = "default"
		}
	}
	if sender != nil && h.authorizer != nil {
		if err := h.authorizer(ctx, sender, room, PermPublish); err != nil {
			if h.server != nil {
				h.server.metrics.authFailures.Add(1)
			}
			return 0, 0, &WSError{Code: CodeForbidden, Message: "room publish forbidden", Cause: ErrForbidden}
		}
	}

	env.Room = room
	env.Namespace = namespace
	if env.Kind == "" {
		env.Kind = KindEvent
	}
	if env.Route == "" {
		env.Route = "room." + room
	}

	rKey := qualifyRoomKey(namespace, room)
	h.mu.RLock()
	rs, exists := h.rooms[rKey]
	if !exists || len(rs.subscribers) == 0 {
		h.mu.RUnlock()
		return 0, 0, nil
	}
	targets := make([]*Session, 0, len(rs.subscribers))
	for _, sub := range rs.subscribers {
		if excludeSender && sender != nil && sub.id == sender.id {
			continue
		}
		targets = append(targets, sub)
	}
	h.mu.RUnlock()

	delivered, dropped = h.fanOutEnvelope(targets, env)
	return delivered, dropped, nil
}

// Broadcast sends env to all connected sessions in namespace (or all namespaces if namespace == "*").
func (h *Hub) Broadcast(namespace string, env Envelope) (delivered int, dropped int) {
	h.mu.RLock()
	targets := make([]*Session, 0, len(h.sessions))
	for _, s := range h.sessions {
		if namespace == "" || namespace == "*" || s.Namespace() == namespace {
			targets = append(targets, s)
		}
	}
	h.mu.RUnlock()

	return h.fanOutEnvelope(targets, env)
}

func (h *Hub) fanOutEnvelope(targets []*Session, env Envelope) (delivered int, dropped int) {
	if len(targets) == 0 {
		return 0, 0
	}

	var baseCodec Codec
	if h.server != nil && h.server.cfg.Codec != nil {
		baseCodec = h.server.cfg.Codec
	} else if targets[0].codec != nil {
		baseCodec = targets[0].codec
	} else {
		baseCodec = DefaultJSONCodec()
	}

	baseIsJSON := isJSONCodec(baseCodec)
	baseIsBinOp := isBinaryOpcodeCodec(baseCodec)
	if !baseIsJSON && !baseIsBinOp {
		for _, sub := range targets {
			if err := sub.SendEnvelope(env); err != nil {
				dropped++
			} else {
				delivered++
			}
		}
		return delivered, dropped
	}

	op, rawData, encErr := baseCodec.Encode(env)
	if encErr != nil {
		for _, sub := range targets {
			if err := sub.SendEnvelope(env); err != nil {
				dropped++
			} else {
				delivered++
			}
		}
		return delivered, dropped
	}

	var (
		preCompressed        []byte
		compressionAttempted bool
	)
	for _, sub := range targets {
		if sub.conn != nil && sub.conn.CompressionEnabled() && len(rawData) >= sub.conn.compressionMinBytes {
			if comp, cErr := compressDeflate(rawData, 0); cErr == nil {
				preCompressed = comp
				compressionAttempted = true
			}
			break
		}
	}

	prepared := outboundItem{
		op:                   op,
		data:                 rawData,
		preCompressed:        preCompressed,
		compressionAttempted: compressionAttempted,
		preValidatedUTF8:     op == OpcodeText && baseIsJSON,
	}

	for _, sub := range targets {
		compat := (baseIsJSON && isJSONCodec(sub.codec)) || (baseIsBinOp && isBinaryOpcodeCodec(sub.codec))
		var sendErr error
		if compat {
			sendErr = sub.enqueuePrepared(prepared)
		} else {
			sendErr = sub.SendEnvelope(env)
		}
		if sendErr != nil {
			dropped++
		} else {
			delivered++
		}
	}
	return delivered, dropped
}

// SendToSession sends env directly to a specific Session ID.
func (h *Hub) SendToSession(sessionID string, env Envelope) error {
	s, ok := h.GetSession(sessionID)
	if !ok {
		return ErrClosed
	}
	return s.SendEnvelope(env)
}

// RoomPresence returns a deterministic snapshot of PresenceEntry records for room in namespace.
func (h *Hub) RoomPresence(namespace, room string) []PresenceEntry {
	rKey := qualifyRoomKey(namespace, room)
	h.mu.RLock()
	defer h.mu.RUnlock()
	rs, exists := h.rooms[rKey]
	if !exists {
		return nil
	}
	out := make([]PresenceEntry, 0, len(rs.presence))
	for _, p := range rs.presence {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].SessionID < out[j].SessionID
	})
	return out
}

// ListRooms returns sorted active room names within namespace.
func (h *Hub) ListRooms(namespace string) []string {
	if strings.TrimSpace(namespace) == "" {
		namespace = "default"
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	var names []string
	for _, rs := range h.rooms {
		if rs.namespace == namespace {
			names = append(names, rs.name)
		}
	}
	sort.Strings(names)
	return names
}

// ServerConfig configures a RawGo WebSocket Server.
type ServerConfig struct {
	Addr                    string
	Upgrader                Upgrader
	Codec                   Codec
	MaxConnections          int
	MaxConnectionsPerIP     int
	MaxGlobalInFlight       int
	MaxInFlightPerSession   int
	InFlightAcquireTimeout  time.Duration
	MaxOutboundMessages     int
	MaxOutboundBytes        int64
	SlowConsumerPolicy      SlowConsumerPolicy
	MaxPendingRPC           int
	MaxSubscriptionsPerConn int
	MaxSubscribersPerRoom   int
	HeartbeatInterval       time.Duration
	IdleTimeout             time.Duration
	MessageHandlerTimeout   time.Duration
	ShutdownDrainTimeout    time.Duration
	RateLimitPerSec         float64
	RateLimitBurst          int
	Authenticator           ConnectionAuthenticator
	CredentialRevalidator   CredentialRevalidator
	MessageAuthorizer       MessageAuthorizer
	RoomAuthorizer          RoomAuthorizer
	EventHook               EventHook
}

// DefaultServerConfig returns a ServerConfig with safe production defaults.
func DefaultServerConfig() ServerConfig {
	return ServerConfig{
		Addr:                    "127.0.0.1:8080",
		Upgrader:                DefaultUpgrader(),
		Codec:                   DefaultJSONCodec(),
		MaxConnections:          10000,
		MaxConnectionsPerIP:     256,
		MaxGlobalInFlight:       2048,
		MaxInFlightPerSession:   32,
		InFlightAcquireTimeout:  250 * time.Millisecond,
		MaxOutboundMessages:     256,
		MaxOutboundBytes:        4 * 1024 * 1024, // 4 MiB
		SlowConsumerPolicy:      SlowConsumerDisconnect,
		MaxPendingRPC:           256,
		MaxSubscriptionsPerConn: 64,
		MaxSubscribersPerRoom:   10000,
		HeartbeatInterval:       25 * time.Second,
		IdleTimeout:             60 * time.Second,
		MessageHandlerTimeout:   15 * time.Second,
		ShutdownDrainTimeout:    10 * time.Second,
		RateLimitPerSec:         200,
		RateLimitBurst:          400,
	}
}

// Server is a full-featured WebSocket application server supporting standalone
// listener operation as well as mounting onto any standard http.Handler router.
type Server struct {
	cfg               ServerConfig
	upgrader          Upgrader
	router            *Router
	hub               *Hub
	metrics           serverMetrics
	sessionSeq        atomic.Uint64
	shuttingDown      atomic.Bool
	globalInFlightSem chan struct{}

	ipMu       sync.Mutex
	connsPerIP map[string]int

	httpMu     sync.Mutex
	httpServer *http.Server
	boundAddr  string
}

// NewServer creates a new WebSocket Server with cfg and router.
func NewServer(cfg ServerConfig, router *Router) *Server {
	if router == nil {
		router = NewRouter()
	}
	if cfg.Codec == nil {
		cfg.Codec = DefaultJSONCodec()
	}
	if cfg.MaxGlobalInFlight == 0 {
		cfg.MaxGlobalInFlight = 2048
	}
	if cfg.MaxInFlightPerSession == 0 {
		cfg.MaxInFlightPerSession = 32
	}
	if cfg.InFlightAcquireTimeout == 0 {
		cfg.InFlightAcquireTimeout = 250 * time.Millisecond
	}
	if cfg.MaxOutboundMessages <= 0 {
		cfg.MaxOutboundMessages = 256
	}
	if cfg.MaxOutboundBytes <= 0 {
		cfg.MaxOutboundBytes = 4 * 1024 * 1024
	}
	if cfg.MaxPendingRPC <= 0 {
		cfg.MaxPendingRPC = 256
	}
	if cfg.ShutdownDrainTimeout <= 0 {
		cfg.ShutdownDrainTimeout = 10 * time.Second
	}
	var globalSem chan struct{}
	if cfg.MaxGlobalInFlight > 0 {
		globalSem = make(chan struct{}, cfg.MaxGlobalInFlight)
	}
	hub := NewHub(cfg.MaxSubscriptionsPerConn, cfg.MaxSubscribersPerRoom, cfg.RoomAuthorizer)
	srv := &Server{
		cfg:               cfg,
		upgrader:          cfg.Upgrader,
		router:            router,
		hub:               hub,
		globalInFlightSem: globalSem,
		connsPerIP:        make(map[string]int),
	}
	hub.server = srv
	return srv
}

// Router returns the Server's message Router.
func (s *Server) Router() *Router { return s.router }

// Hub returns the Server's multi-tenant room and presence Hub.
func (s *Server) Hub() *Hub { return s.hub }

// SetUpgrader updates the Server's RFC 6455 Upgrader configuration.
func (s *Server) SetUpgrader(u Upgrader) {
	s.httpMu.Lock()
	s.upgrader = u
	s.cfg.Upgrader = u
	s.httpMu.Unlock()
}

// BoundAddr returns the network address when started via Serve or ListenAndServe.
func (s *Server) BoundAddr() string {
	s.httpMu.Lock()
	defer s.httpMu.Unlock()
	return s.boundAddr
}

// Metrics returns a point-in-time MetricsSnapshot of server counters.
func (s *Server) Metrics() MetricsSnapshot {
	return MetricsSnapshot{
		ActiveConnections:       s.metrics.activeConnections.Load(),
		ActiveInFlight:          s.metrics.activeInFlight.Load(),
		TotalUpgrades:           s.metrics.totalUpgrades.Load(),
		RejectedUpgrades:        s.metrics.rejectedUpgrades.Load(),
		TotalMessagesIn:         s.metrics.totalMessagesIn.Load(),
		TotalMessagesOut:        s.metrics.totalMessagesOut.Load(),
		TotalBytesIn:            s.metrics.totalBytesIn.Load(),
		TotalBytesOut:           s.metrics.totalBytesOut.Load(),
		TotalRPCRequests:        s.metrics.totalRPCRequests.Load(),
		TotalRPCTimeouts:        s.metrics.totalRPCTimeouts.Load(),
		LateRPCResponses:        s.metrics.lateRPCResponses.Load(),
		SlowConsumerDrops:       s.metrics.slowConsumerDrops.Load(),
		SlowConsumerDisconnects: s.metrics.slowConsumerDisconnects.Load(),
		RateLimitDrops:          s.metrics.rateLimitDrops.Load(),
		InFlightOverloadDrops:   s.metrics.inFlightOverloadDrops.Load(),
		AuthFailures:            s.metrics.authFailures.Load(),
		ActiveRooms:             s.metrics.activeRooms.Load(),
		ActiveSubscriptions:     s.metrics.activeSubscriptions.Load(),
		HandlerErrors:           s.metrics.handlerErrors.Load(),
		HandlerPanics:           s.metrics.handlerPanics.Load(),
	}
}

func (s *Server) emitEvent(ev DiagnosticEvent) {
	if s.cfg.EventHook == nil {
		return
	}
	if ev.Timestamp.IsZero() {
		ev.Timestamp = time.Now().UTC()
	}
	if len(ev.Meta) > 0 {
		ev.Meta = RedactSensitiveMeta(ev.Meta)
	}
	s.cfg.EventHook(ev)
}

func extractClientIP(remoteAddr string) string {
	host, _, err := net.SplitHostPort(strings.TrimSpace(remoteAddr))
	if err != nil {
		return strings.TrimSpace(remoteAddr)
	}
	return host
}

// ServeHTTP implements http.Handler, upgrading valid HTTP requests to managed WebSocket Sessions.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if s.shuttingDown.Load() {
		s.metrics.rejectedUpgrades.Add(1)
		http.Error(w, "websocket server shutting down", http.StatusServiceUnavailable)
		return
	}

	if s.cfg.MaxConnections > 0 && s.metrics.activeConnections.Load() >= int64(s.cfg.MaxConnections) {
		s.metrics.rejectedUpgrades.Add(1)
		s.emitEvent(DiagnosticEvent{
			Type:       EventUpgradeRejected,
			RemoteAddr: r.RemoteAddr,
			Code:       CodeRateLimited,
			Message:    "max connections reached",
		})
		http.Error(w, "max connections reached", http.StatusServiceUnavailable)
		return
	}

	clientIP := extractClientIP(r.RemoteAddr)
	if s.cfg.MaxConnectionsPerIP > 0 && clientIP != "" {
		s.ipMu.Lock()
		cur := s.connsPerIP[clientIP]
		if cur >= s.cfg.MaxConnectionsPerIP {
			s.ipMu.Unlock()
			s.metrics.rejectedUpgrades.Add(1)
			s.emitEvent(DiagnosticEvent{
				Type:       EventUpgradeRejected,
				RemoteAddr: r.RemoteAddr,
				Code:       CodeRateLimited,
				Message:    "max connections per IP reached",
			})
			http.Error(w, "too many connections from IP", http.StatusTooManyRequests)
			return
		}
		s.connsPerIP[clientIP] = cur + 1
		s.ipMu.Unlock()
		defer func() {
			s.ipMu.Lock()
			s.connsPerIP[clientIP]--
			if s.connsPerIP[clientIP] <= 0 {
				delete(s.connsPerIP, clientIP)
			}
			s.ipMu.Unlock()
		}()
	}

	var (
		principal string
		namespace = "default"
		meta      map[string]string
		expiresAt time.Time
	)
	if s.cfg.Authenticator != nil {
		var authErr error
		principal, namespace, meta, expiresAt, authErr = s.cfg.Authenticator(r)
		if authErr != nil {
			s.metrics.rejectedUpgrades.Add(1)
			s.metrics.authFailures.Add(1)
			s.emitEvent(DiagnosticEvent{
				Type:       EventAuthFailure,
				RemoteAddr: r.RemoteAddr,
				Code:       CodeUnauthorized,
				Message:    authErr.Error(),
			})
			http.Error(w, "unauthorized websocket upgrade", http.StatusUnauthorized)
			return
		}
	}

	conn, err := s.upgrader.Upgrade(w, r)
	if err != nil {
		s.metrics.rejectedUpgrades.Add(1)
		code := CodeHandshakeFailed
		if errors.Is(err, ErrOriginNotAllowed) {
			code = CodeOriginRejected
		}
		s.emitEvent(DiagnosticEvent{
			Type:       EventUpgradeRejected,
			RemoteAddr: r.RemoteAddr,
			Code:       code,
			Message:    err.Error(),
		})
		return
	}

	s.metrics.totalUpgrades.Add(1)
	s.metrics.activeConnections.Add(1)
	defer s.metrics.activeConnections.Add(-1)

	sessID := fmt.Sprintf("ws-%d", s.sessionSeq.Add(1))
	var limiter *TokenBucketLimiter
	if s.cfg.RateLimitPerSec > 0 {
		limiter = NewTokenBucketLimiter(s.cfg.RateLimitPerSec, s.cfg.RateLimitBurst)
	}

	sess := newSession(
		sessID,
		conn,
		s,
		s.hub,
		s.cfg.Codec,
		s.cfg.MaxOutboundMessages,
		s.cfg.MaxOutboundBytes,
		s.cfg.SlowConsumerPolicy,
		s.cfg.MaxPendingRPC,
		limiter,
	)
	sess.SetPrincipal(principal)
	sess.SetNamespace(namespace)
	sess.SetCredentialExpiry(expiresAt)
	for _, hdrKey := range []string{"traceparent", "tracestate", "x-trace-id", "x-node-id"} {
		if v := strings.TrimSpace(r.Header.Get(hdrKey)); v != "" {
			sess.SetMeta(hdrKey, v)
		}
	}
	for k, v := range meta {
		sess.SetMeta(k, v)
	}

	s.hub.registerSession(sess)
	sess.startWriter()

	s.emitEvent(DiagnosticEvent{
		Type:       EventUpgradeSuccess,
		SessionID:  sess.id,
		Principal:  sess.Principal(),
		Namespace:  sess.Namespace(),
		RemoteAddr: conn.RemoteAddr(),
		Meta:       sess.Metadata(),
	})

	defer func() {
		_ = sess.Close(CloseNormalClosure, "session ended")
		s.hub.unregisterSession(sess)
		sess.inFlightWG.Wait()
		<-sess.writerDone
		s.metrics.lateRPCResponses.Add(sess.rpc.lateResponseCount())
		s.emitEvent(DiagnosticEvent{
			Type:       EventSessionClosed,
			SessionID:  sess.id,
			Principal:  sess.Principal(),
			Namespace:  sess.Namespace(),
			RemoteAddr: conn.RemoteAddr(),
		})
	}()

	// Execute connection middlewares if configured.
	s.router.mu.RLock()
	connMws := s.router.connMiddlewares
	s.router.mu.RUnlock()
	if len(connMws) > 0 {
		entry := chainConnMiddleware(connMws, func(c context.Context, session *Session) error {
			return nil
		})
		if err := entry(sess.ctx, sess); err != nil {
			_ = sess.Close(ClosePolicyViolation, "connection rejected by middleware")
			return
		}
	}

	s.runSessionLoop(sess)
}

func (s *Server) runSessionLoop(sess *Session) {
	if s.cfg.HeartbeatInterval > 0 {
		go s.runHeartbeatLoop(sess)
	}

	for {
		readCtx := sess.ctx
		var cancelRead context.CancelFunc
		if s.cfg.IdleTimeout > 0 {
			readCtx, cancelRead = context.WithTimeout(sess.ctx, s.cfg.IdleTimeout)
		}
		op, data, err := sess.conn.ReadMessage(readCtx)
		if cancelRead != nil {
			cancelRead()
		}
		if err != nil {
			return
		}

		s.metrics.totalMessagesIn.Add(1)
		s.metrics.totalBytesIn.Add(uint64(len(data)))

		// Check credential expiration on long-lived sessions.
		if sess.IsCredentialExpired(time.Now()) {
			if s.cfg.CredentialRevalidator != nil {
				newExp, revErr := s.cfg.CredentialRevalidator(sess.ctx, sess)
				if revErr != nil {
					s.metrics.authFailures.Add(1)
					s.emitEvent(DiagnosticEvent{
						Type:      EventAuthFailure,
						SessionID: sess.id,
						Principal: sess.Principal(),
						Namespace: sess.Namespace(),
						Code:      CodeUnauthorized,
						Message:   "credential revalidation failed: " + revErr.Error(),
					})
					_ = sess.Close(ClosePolicyViolation, "credentials expired")
					return
				}
				sess.SetCredentialExpiry(newExp)
			} else {
				s.metrics.authFailures.Add(1)
				_ = sess.Close(ClosePolicyViolation, "credentials expired")
				return
			}
		}

		// Enforce per-session message rate limiting.
		if sess.limiter != nil && !sess.limiter.Allow() {
			s.metrics.rateLimitDrops.Add(1)
			s.emitEvent(DiagnosticEvent{
				Type:      EventRateLimited,
				SessionID: sess.id,
				Principal: sess.Principal(),
				Namespace: sess.Namespace(),
				Code:      CodeRateLimited,
				Message:   "per-session message rate limit exceeded",
			})
			_ = sess.SendEnvelope(NewErrorEnvelope("", "", 429, CodeRateLimited, "rate limit exceeded"))
			continue
		}

		if op == OpcodeBinary {
			s.handleBinaryFrame(sess, data)
			continue
		}

		s.handleTextFrame(sess, data)
	}
}

func (s *Server) runHeartbeatLoop(sess *Session) {
	ticker := time.NewTicker(s.cfg.HeartbeatInterval)
	defer ticker.Stop()
	for {
		select {
		case <-sess.ctx.Done():
			return
		case <-ticker.C:
			pingCtx, cancel := context.WithTimeout(sess.ctx, s.cfg.HeartbeatInterval)
			err := sess.conn.Ping(pingCtx, []byte("hb"))
			cancel()
			if err != nil {
				_ = sess.Close(CloseGoingAway, "heartbeat failed")
				return
			}
			// Also Check IdleTimeout against LastPong if Pings were sent.
			if s.cfg.IdleTimeout > 0 {
				lastPong := sess.conn.LastPong()
				if !lastPong.IsZero() && time.Since(lastPong) > s.cfg.IdleTimeout {
					_ = sess.Close(ClosePolicyViolation, "heartbeat pong timeout")
					return
				}
			}
		}
	}
}

func (s *Server) handleBinaryFrame(sess *Session, data []byte) {
	s.router.mu.RLock()
	hasOpRoutes := len(s.router.binaryOpRoutes) > 0
	rawBinHandler := s.router.rawBinaryHandler
	s.router.mu.RUnlock()

	if hasOpRoutes && len(data) >= 2 {
		env, err := (BinaryOpcodeCodec{}).Decode(OpcodeBinary, data)
		if err == nil {
			s.router.mu.RLock()
			opHandler, ok := s.router.binaryOpRoutes[env.BinaryOp]
			s.router.mu.RUnlock()
			if ok && opHandler != nil {
				s.execAsync(sess, "", func(ctx context.Context) {
					if hErr := opHandler(ctx, sess, env.BinaryOp, env.RawBinary); hErr != nil {
						s.metrics.handlerErrors.Add(1)
					}
				})
				return
			}
		}
	}

	if rawBinHandler != nil {
		cp := make([]byte, len(data))
		copy(cp, data)
		s.execAsync(sess, "", func(ctx context.Context) {
			if hErr := rawBinHandler(ctx, sess, cp); hErr != nil {
				s.metrics.handlerErrors.Add(1)
			}
		})
	}
}

func (s *Server) handleTextFrame(sess *Session, data []byte) {
	trimmed := strings.TrimSpace(string(data))
	if !strings.HasPrefix(trimmed, "{") {
		s.router.mu.RLock()
		rawTxt := s.router.rawTextHandler
		s.router.mu.RUnlock()
		if rawTxt != nil {
			s.execAsync(sess, "", func(ctx context.Context) {
				if hErr := rawTxt(ctx, sess, string(data)); hErr != nil {
					s.metrics.handlerErrors.Add(1)
				}
			})
			return
		}
	}

	env, err := sess.codec.Decode(OpcodeText, data)
	if err != nil {
		s.router.mu.RLock()
		rawTxt := s.router.rawTextHandler
		s.router.mu.RUnlock()
		if rawTxt != nil && !strings.HasPrefix(trimmed, "{") {
			s.execAsync(sess, "", func(ctx context.Context) {
				_ = rawTxt(ctx, sess, string(data))
			})
			return
		}
		_ = sess.SendEnvelope(NewErrorEnvelope("", "", 400, CodeInvalidEnvelope, err.Error()))
		return
	}

	switch env.Kind {
	case KindResponse, KindError, KindAck:
		sess.rpc.resolve(env)
		return

	case KindCancel:
		sess.rpc.cancelInFlight(env.ID)
		return

	case KindHeartbeat:
		_ = sess.SendEnvelope(Envelope{
			Version: ProtocolVersion1,
			Kind:    KindHeartbeat,
			ID:      env.ID,
		})
		return

	case KindSubscribe:
		s.execAsync(sess, env.ID, func(ctx context.Context) {
			if jErr := s.hub.JoinRoom(ctx, sess, env.Room); jErr != nil {
				code := CodeForbidden
				if errors.Is(jErr, ErrSubscriptionLimit) {
					code = CodeSubscriptionCap
				}
				_ = sess.SendEnvelope(NewErrorEnvelope(env.ID, env.Route, 403, code, jErr.Error()))
				return
			}
			if env.ID != "" {
				resp, _ := NewResponseEnvelope(env.ID, env.Route, 200, map[string]any{
					"subscribed": true,
					"room":       env.Room,
					"namespace":  sess.Namespace(),
				})
				_ = sess.SendEnvelope(resp)
			}
		})
		return

	case KindUnsubscribe:
		s.execAsync(sess, env.ID, func(ctx context.Context) {
			left := s.hub.LeaveRoom(sess, env.Room)
			if env.ID != "" {
				resp, _ := NewResponseEnvelope(env.ID, env.Route, 200, map[string]any{
					"unsubscribed": left,
					"room":         env.Room,
				})
				_ = sess.SendEnvelope(resp)
			}
		})
		return

	case KindPublish:
		s.execAsync(sess, env.ID, func(ctx context.Context) {
			pubEnv := Envelope{
				Version:   ProtocolVersion1,
				Kind:      KindEvent,
				Route:     env.Route,
				Room:      env.Room,
				Namespace: sess.Namespace(),
				Meta:      env.Meta,
				Payload:   env.Payload,
			}
			delivered, dropped, pubErr := s.hub.PublishToRoom(ctx, sess, sess.Namespace(), env.Room, pubEnv, false)
			if pubErr != nil {
				_ = sess.SendEnvelope(NewErrorEnvelope(env.ID, env.Route, 403, CodeForbidden, pubErr.Error()))
				return
			}
			if env.ID != "" {
				resp, _ := NewResponseEnvelope(env.ID, env.Route, 200, map[string]any{
					"delivered": delivered,
					"dropped":   dropped,
					"room":      env.Room,
				})
				_ = sess.SendEnvelope(resp)
			}
		})
		return

	case KindRequest, KindEvent:
		if env.Kind == KindRequest {
			s.metrics.totalRPCRequests.Add(1)
		}
		s.execAsync(sess, env.ID, func(ctx context.Context) {
			msgCtx := NewContext(ctx, sess, sess.conn, env, nil)
			if s.cfg.MessageAuthorizer != nil {
				if authzErr := s.cfg.MessageAuthorizer(msgCtx); authzErr != nil {
					s.metrics.authFailures.Add(1)
					_ = msgCtx.ReplyError(403, CodeForbidden, authzErr.Error())
					return
				}
			}
			if dErr := s.router.Dispatch(msgCtx); dErr != nil {
				s.metrics.handlerErrors.Add(1)
				if !msgCtx.Replied() && env.Kind == KindRequest && env.ID != "" {
					code := CodeInternal
					status := 500
					var wsErr *WSError
					if errors.As(dErr, &wsErr) && wsErr.Code != "" {
						code = wsErr.Code
						if code == CodeUnknownRoute {
							status = 404
						} else if code == CodeForbidden || code == CodeUnauthorized {
							status = 403
						} else if code == CodeInvalidEnvelope {
							status = 400
						}
					}
					_ = msgCtx.ReplyError(status, code, dErr.Error())
				}
			}
		})
	}
}

func (s *Server) acquireSem(ctx context.Context, sem chan struct{}) bool {
	if sem == nil {
		return true
	}
	select {
	case sem <- struct{}{}:
		return true
	default:
	}
	if s.cfg.InFlightAcquireTimeout < 0 {
		return false
	}
	timer := time.NewTimer(s.cfg.InFlightAcquireTimeout)
	defer timer.Stop()
	select {
	case sem <- struct{}{}:
		return true
	case <-ctx.Done():
		return false
	case <-timer.C:
		return false
	}
}

func (s *Server) acquireInFlightSlots(sess *Session) (func(), bool) {
	if !s.acquireSem(sess.ctx, sess.inFlightSem) {
		return nil, false
	}
	if !s.acquireSem(sess.ctx, s.globalInFlightSem) {
		if sess.inFlightSem != nil {
			<-sess.inFlightSem
		}
		return nil, false
	}
	s.metrics.activeInFlight.Add(1)
	return func() {
		s.metrics.activeInFlight.Add(-1)
		if s.globalInFlightSem != nil {
			<-s.globalInFlightSem
		}
		if sess.inFlightSem != nil {
			<-sess.inFlightSem
		}
	}, true
}

func (s *Server) execAsync(sess *Session, reqID string, fn func(ctx context.Context)) {
	releaseSlots, ok := s.acquireInFlightSlots(sess)
	if !ok {
		if sess.ctx.Err() != nil {
			return
		}
		s.metrics.inFlightOverloadDrops.Add(1)
		s.emitEvent(DiagnosticEvent{
			Type:      EventOverload,
			SessionID: sess.id,
			Principal: sess.Principal(),
			Namespace: sess.Namespace(),
			Code:      CodeOverloaded,
			Message:   "in-flight message concurrency limit exceeded",
		})
		if reqID != "" {
			_ = sess.SendEnvelope(NewErrorEnvelope(reqID, "", 503, CodeOverloaded, "in-flight message concurrency limit exceeded"))
		}
		return
	}

	sess.inFlightWG.Add(1)
	go func() {
		defer sess.inFlightWG.Done()
		defer releaseSlots()
		baseCtx := sess.ctx
		var cancel context.CancelFunc
		if s.cfg.MessageHandlerTimeout > 0 {
			baseCtx, cancel = context.WithTimeout(sess.ctx, s.cfg.MessageHandlerTimeout)
		} else {
			baseCtx, cancel = context.WithCancel(sess.ctx)
		}
		if reqID != "" {
			sess.rpc.registerInFlight(reqID, cancel)
			defer sess.rpc.finishInFlight(reqID)
		}
		defer cancel()

		defer func() {
			if rec := recover(); rec != nil {
				s.metrics.handlerPanics.Add(1)
				s.emitEvent(DiagnosticEvent{
					Type:      EventHandlerPanic,
					SessionID: sess.id,
					Principal: sess.Principal(),
					Namespace: sess.Namespace(),
					Code:      CodeInternal,
					Message:   fmt.Sprintf("handler panic recovered: %v", rec),
				})
				if reqID != "" {
					_ = sess.SendEnvelope(NewErrorEnvelope(reqID, "", 500, CodeInternal, "internal handler error"))
				}
			}
		}()

		fn(baseCtx)
	}()
}

// Serve accepts incoming HTTP upgrade connections on ln until ctx is cancelled or Shutdown is called.
func (s *Server) Serve(ctx context.Context, ln net.Listener) error {
	if ln == nil {
		return errors.New("rawws: listener must not be nil")
	}
	httpSrv := &http.Server{
		Handler:           s,
		ReadHeaderTimeout: 10 * time.Second,
	}
	s.httpMu.Lock()
	s.httpServer = httpSrv
	s.boundAddr = ln.Addr().String()
	s.httpMu.Unlock()

	if ctx != nil {
		go func() {
			<-ctx.Done()
			shutCtx, cancel := context.WithTimeout(context.Background(), s.cfg.ShutdownDrainTimeout)
			defer cancel()
			_ = s.Shutdown(shutCtx)
		}()
	}

	err := httpSrv.Serve(ln)
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

// ListenAndServe binds to ServerConfig.Addr and serves WebSocket connections.
func (s *Server) ListenAndServe(ctx context.Context) error {
	addr := s.cfg.Addr
	if addr == "" {
		addr = "127.0.0.1:0"
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	return s.Serve(ctx, ln)
}

// Shutdown stops accepting new upgrades, sends CloseGoingAway (1001) to all active
// sessions, waits for in-flight handlers to drain, and shuts down the HTTP listener.
func (s *Server) Shutdown(ctx context.Context) error {
	s.shuttingDown.Store(true)

	s.hub.mu.RLock()
	active := make([]*Session, 0, len(s.hub.sessions))
	for _, sess := range s.hub.sessions {
		active = append(active, sess)
	}
	s.hub.mu.RUnlock()

	for _, sess := range active {
		_ = sess.Close(CloseGoingAway, "server shutting down")
	}

	done := make(chan struct{})
	go func() {
		for _, sess := range active {
			sess.inFlightWG.Wait()
		}
		close(done)
	}()

	if ctx == nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.Background(), s.cfg.ShutdownDrainTimeout)
		defer cancel()
	}

	select {
	case <-done:
	case <-ctx.Done():
	}

	s.httpMu.Lock()
	httpSrv := s.httpServer
	s.httpMu.Unlock()
	if httpSrv != nil {
		return httpSrv.Shutdown(ctx)
	}
	return nil
}
