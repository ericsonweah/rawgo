package mcp

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Standard MCP Streamable HTTP headers (2025-03-26).
const (
	HeaderSessionID       = "Mcp-Session-Id"
	HeaderProtocolVersion = "MCP-Protocol-Version"
)

const (
	defaultMaxHTTPSessions    = 1024
	defaultSessionIdleTimeout = 30 * time.Minute
)

// Authenticator validates an incoming HTTP request (and extracted Bearer token, if any)
// and returns verified AuthInfo or an error to reject with 401 Unauthorized.
type Authenticator func(ctx context.Context, r *http.Request, bearerToken string) (*AuthInfo, error)

// BearerTokenAuthenticator returns a constant-time static Bearer token Authenticator.
func BearerTokenAuthenticator(expectedToken, principal string) Authenticator {
	expectedBytes := []byte(expectedToken)
	return func(_ context.Context, _ *http.Request, bearerToken string) (*AuthInfo, error) {
		if len(expectedBytes) == 0 || len(bearerToken) == 0 {
			return nil, errors.New("missing bearer token")
		}
		if subtle.ConstantTimeCompare([]byte(bearerToken), expectedBytes) != 1 {
			return nil, errors.New("invalid bearer token")
		}
		p := principal
		if p == "" {
			p = "authenticated-client"
		}
		return &AuthInfo{Principal: p}, nil
	}
}

// HTTPConfig configures the Streamable HTTP + SSE MCP server handler.
type HTTPConfig struct {
	// AllowedOrigins lists browser Origin values permitted to access this endpoint
	// (e.g. "https://app.example.com" or "http://localhost:3000").
	// When empty, cross-origin browser requests carrying an Origin header are rejected
	// with 403 Forbidden by default.
	AllowedOrigins []string

	// RequireOrigin rejects requests that omit the Origin header when true.
	RequireOrigin bool

	// AllowedHosts lists non-loopback Host header values (e.g. "mcp.example.com" or
	// "mcp.example.com:8443") permitted in addition to loopback (localhost, 127.0.0.1, ::1).
	AllowedHosts []string

	// DisableDNSRebindingProtection disables Host header loopback/allowlist enforcement when true.
	DisableDNSRebindingProtection bool

	// Authenticator optionally enforces Bearer/token/request authentication on all requests.
	Authenticator Authenticator

	// ForceSSE forces POST request responses to stream as text/event-stream whenever
	// the client's Accept header permits text/event-stream, even if no intermediate
	// progress or sampling events occur.
	ForceSSE bool

	// MaxMessageBytes bounds incoming JSON-RPC HTTP request bodies (defaults to Server.MaxMessageBytes()).
	MaxMessageBytes int

	// MaxSessions bounds concurrent active Mcp-Session-Id sessions (defaults to 1024).
	MaxSessions int

	// SessionIdleTimeout evicts inactive sessions lazily on subsequent requests (defaults to 30m).
	SessionIdleTimeout time.Duration
}

// HTTPError represents a non-2xx HTTP status returned to an MCP HTTP client.
type HTTPError struct {
	StatusCode int
	Status     string
	Body       string
}

func (e *HTTPError) Error() string {
	if e.Body != "" {
		return fmt.Sprintf("mcp http error %d (%s): %s", e.StatusCode, e.Status, e.Body)
	}
	return fmt.Sprintf("mcp http error %d (%s)", e.StatusCode, e.Status)
}

var sseFramePool = sync.Pool{
	New: func() any {
		return bytes.NewBuffer(make([]byte, 0, 1024))
	},
}

func resolveSSEFlusher(w http.ResponseWriter) (func() error, bool) {
	if f, ok := w.(http.Flusher); ok {
		return func() error {
			f.Flush()
			return nil
		}, true
	}
	cur := w
	for cur != nil {
		if _, ok := cur.(http.Flusher); ok {
			rc := http.NewResponseController(w)
			return rc.Flush, true
		}
		u, ok := cur.(interface{ Unwrap() http.ResponseWriter })
		if !ok {
			break
		}
		next := u.Unwrap()
		if next == cur {
			break
		}
		cur = next
	}
	return nil, false
}

func writeSSEMessageFrame(w io.Writer, flush func() error, rawJSON []byte) error {
	buf := sseFramePool.Get().(*bytes.Buffer)
	buf.Reset()
	buf.Grow(len(rawJSON) + 24)
	_, _ = buf.WriteString("event: message\ndata: ")
	_, _ = buf.Write(rawJSON)
	_, _ = buf.WriteString("\n\n")
	_, err := w.Write(buf.Bytes())
	if buf.Cap() <= 64*1024 {
		sseFramePool.Put(buf)
	}
	if err != nil {
		return err
	}
	if flush != nil {
		return flush()
	}
	return nil
}

type httpPostSink struct {
	mu         sync.Mutex
	w          http.ResponseWriter
	flush      func() error
	sessionID  string
	protoVer   string
	canSSE     bool
	sseStarted bool
	closed     bool
}

func (s *httpPostSink) startSSELocked() error {
	if s.sseStarted {
		return nil
	}
	if !s.canSSE || s.flush == nil {
		return errors.New("mcp: client response writer does not accept SSE")
	}
	h := s.w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("Connection", "keep-alive")
	if s.sessionID != "" {
		h.Set(HeaderSessionID, s.sessionID)
	}
	if s.protoVer != "" {
		h.Set(HeaderProtocolVersion, s.protoVer)
	}
	s.w.WriteHeader(http.StatusOK)
	if err := s.flush(); err != nil {
		return err
	}
	s.sseStarted = true
	return nil
}

func (s *httpPostSink) writeSSEFrame(rawJSON []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrSessionClosed
	}
	if err := s.startSSELocked(); err != nil {
		return err
	}
	return writeSSEMessageFrame(s.w, s.flush, rawJSON)
}

func (s *httpPostSink) finishWithResponse(resp *Response, forceSSE bool) error {
	raw, err := json.Marshal(resp)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true

	if forceSSE && s.canSSE && s.flush != nil && !s.sseStarted {
		_ = s.startSSELocked()
	}
	if s.sseStarted {
		return writeSSEMessageFrame(s.w, s.flush, raw)
	}

	h := s.w.Header()
	h.Set("Content-Type", "application/json")
	if s.sessionID != "" {
		h.Set(HeaderSessionID, s.sessionID)
	}
	if s.protoVer != "" {
		h.Set(HeaderProtocolVersion, s.protoVer)
	}
	s.w.WriteHeader(http.StatusOK)
	_, wErr := s.w.Write(raw)
	return wErr
}

func (s *httpPostSink) finishCancelled() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	s.closed = true
	if !s.sseStarted {
		if s.sessionID != "" {
			s.w.Header().Set(HeaderSessionID, s.sessionID)
		}
		s.w.WriteHeader(http.StatusNoContent)
	}
}

type httpSession struct {
	id                string
	sess              *serverSession
	lastTouchUnixNano atomic.Int64
	mu                sync.RWMutex
	postSinks         map[string]*httpPostSink
	pushSubs          map[uint64]chan []byte
	nextPushID        uint64
}

func (hs *httpSession) touch(now time.Time) {
	hs.lastTouchUnixNano.Store(now.UnixNano())
}

func (hs *httpSession) idleSince(now time.Time) time.Duration {
	last := hs.lastTouchUnixNano.Load()
	if last <= 0 {
		return 0
	}
	return now.Sub(time.Unix(0, last))
}

func (hs *httpSession) setPostSink(reqKey string, sink *httpPostSink) {
	hs.mu.Lock()
	hs.postSinks[reqKey] = sink
	hs.mu.Unlock()
}

func (hs *httpSession) removePostSink(reqKey string) {
	hs.mu.Lock()
	delete(hs.postSinks, reqKey)
	hs.mu.Unlock()
}

func (hs *httpSession) addPushSubscriber() (uint64, chan []byte) {
	ch := make(chan []byte, 64)
	hs.mu.Lock()
	hs.nextPushID++
	id := hs.nextPushID
	hs.pushSubs[id] = ch
	hs.mu.Unlock()
	return id, ch
}

func (hs *httpSession) removePushSubscriber(id uint64) {
	hs.mu.Lock()
	delete(hs.pushSubs, id)
	hs.mu.Unlock()
}

func (hs *httpSession) sendOutbound(originReqID ID, rawJSON []byte) error {
	cp := make([]byte, len(rawJSON))
	copy(cp, rawJSON)

	if originReqID.IsValidRequestID() {
		hs.mu.RLock()
		sink := hs.postSinks[originReqID.Key()]
		hs.mu.RUnlock()
		if sink != nil {
			if err := sink.writeSSEFrame(cp); err == nil {
				return nil
			}
		}
	}

	hs.mu.RLock()
	subs := make([]chan []byte, 0, len(hs.pushSubs))
	for _, ch := range hs.pushSubs {
		subs = append(subs, ch)
	}
	hs.mu.RUnlock()

	if len(subs) == 0 {
		return nil
	}
	for _, ch := range subs {
		select {
		case ch <- cp:
		default:
		}
	}
	return nil
}

// HTTPHandler implements net/http.Handler for the MCP Streamable HTTP + SSE transport.
type HTTPHandler struct {
	server *Server
	cfg    HTTPConfig

	mu        sync.RWMutex
	sessions  map[string]*httpSession
	reaperWG  sync.WaitGroup
	closeOnce sync.Once
	closed    chan struct{}
}

// NewHTTPHandler constructs a Streamable HTTP + SSE net/http.Handler for server.
// Constructing an HTTPHandler starts zero background goroutines.
func NewHTTPHandler(server *Server, cfg HTTPConfig) *HTTPHandler {
	if cfg.MaxMessageBytes <= 0 && server != nil {
		cfg.MaxMessageBytes = server.MaxMessageBytes()
	}
	if cfg.MaxMessageBytes <= 0 {
		cfg.MaxMessageBytes = DefaultMaxMessageBytes
	}
	if cfg.MaxSessions <= 0 {
		cfg.MaxSessions = defaultMaxHTTPSessions
	}
	if cfg.SessionIdleTimeout <= 0 {
		cfg.SessionIdleTimeout = defaultSessionIdleTimeout
	}
	return &HTTPHandler{
		server:   server,
		cfg:      cfg,
		sessions: make(map[string]*httpSession),
		closed:   make(chan struct{}),
	}
}

// ActiveSessionCount returns the number of currently registered HTTP sessions.
func (h *HTTPHandler) ActiveSessionCount() int {
	h.mu.RLock()
	n := len(h.sessions)
	h.mu.RUnlock()
	return n
}

// ReapIdleSessions evicts all HTTP sessions that have been idle longer than SessionIdleTimeout
// as of now and returns the number of evicted sessions.
func (h *HTTPHandler) ReapIdleSessions(now time.Time) int {
	if h.cfg.SessionIdleTimeout <= 0 {
		return 0
	}
	var evicted []string
	h.mu.Lock()
	for id, hs := range h.sessions {
		if hs.idleSince(now) > h.cfg.SessionIdleTimeout {
			delete(h.sessions, id)
			evicted = append(evicted, id)
		}
	}
	h.mu.Unlock()

	for _, id := range evicted {
		h.server.unregisterSession(id)
	}
	return len(evicted)
}

// StartIdleReaper starts an explicit background goroutine that periodically calls ReapIdleSessions
// until ctx is cancelled, the returned stop function is called, or h.Close() is invoked.
func (h *HTTPHandler) StartIdleReaper(ctx context.Context, interval time.Duration) (stop func()) {
	if interval <= 0 {
		interval = time.Minute
	}
	select {
	case <-h.closed:
		return func() {}
	default:
	}

	stopCh := make(chan struct{})
	var stopOnce sync.Once
	stopFn := func() {
		stopOnce.Do(func() {
			close(stopCh)
		})
	}

	h.reaperWG.Add(1)
	go func() {
		defer h.reaperWG.Done()
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-stopCh:
				return
			case <-h.closed:
				return
			case now := <-ticker.C:
				h.ReapIdleSessions(now)
			}
		}
	}()
	return stopFn
}

// Close terminates all active HTTP sessions, stops any active idle reaper goroutines,
// and immediately unblocks any open SSE streams.
func (h *HTTPHandler) Close() error {
	h.closeOnce.Do(func() {
		close(h.closed)
		h.reaperWG.Wait()

		h.mu.Lock()
		ids := make([]string, 0, len(h.sessions))
		for id := range h.sessions {
			ids = append(ids, id)
		}
		h.sessions = make(map[string]*httpSession)
		h.mu.Unlock()

		for _, id := range ids {
			h.server.unregisterSession(id)
		}
	})
	return nil
}

// ServeHTTP handles MCP POST, GET (SSE push), DELETE (session termination), and OPTIONS requests.
func (h *HTTPHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	select {
	case <-h.closed:
		http.Error(w, "mcp: handler closed", http.StatusServiceUnavailable)
		return
	default:
	}

	if !h.validateHost(r.Host) {
		http.Error(w, "mcp: forbidden Host header (DNS rebinding protection)", http.StatusForbidden)
		return
	}

	allowedOrigin, ok := h.validateOrigin(r)
	if !ok {
		http.Error(w, "mcp: forbidden Origin header", http.StatusForbidden)
		return
	}
	if allowedOrigin != "" {
		w.Header().Set("Access-Control-Allow-Origin", allowedOrigin)
		w.Header().Set("Vary", "Origin")
		w.Header().Set("Access-Control-Expose-Headers", HeaderSessionID+", "+HeaderProtocolVersion)
	}

	if r.Method == http.MethodOptions {
		w.Header().Set("Access-Control-Allow-Methods", "POST, GET, DELETE, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Accept, Authorization, "+HeaderSessionID+", "+HeaderProtocolVersion)
		w.WriteHeader(http.StatusNoContent)
		return
	}

	var authInfo *AuthInfo
	if h.cfg.Authenticator != nil {
		token := extractBearerToken(r.Header.Get("Authorization"))
		info, err := h.cfg.Authenticator(r.Context(), r, token)
		if err != nil {
			w.Header().Set("WWW-Authenticate", "Bearer")
			http.Error(w, "mcp: unauthorized", http.StatusUnauthorized)
			return
		}
		authInfo = info
	}

	switch r.Method {
	case http.MethodPost:
		h.handlePOST(w, r, authInfo)
	case http.MethodGet:
		h.handleGET(w, r, authInfo)
	case http.MethodDelete:
		h.handleDELETE(w, r, authInfo)
	default:
		w.Header().Set("Allow", "POST, GET, DELETE, OPTIONS")
		http.Error(w, "mcp: method not allowed", http.StatusMethodNotAllowed)
	}
}

func (h *HTTPHandler) validateHost(hostHeader string) bool {
	if h.cfg.DisableDNSRebindingProtection {
		return true
	}
	if strings.TrimSpace(hostHeader) == "" {
		return false
	}
	host := hostHeader
	if sh, _, err := net.SplitHostPort(hostHeader); err == nil {
		host = sh
	} else if strings.HasPrefix(hostHeader, "[") && strings.HasSuffix(hostHeader, "]") {
		host = hostHeader[1 : len(hostHeader)-1]
	}
	lowerHost := strings.ToLower(host)
	if lowerHost == "localhost" || lowerHost == "127.0.0.1" || lowerHost == "::1" {
		return true
	}
	lowerHeader := strings.ToLower(hostHeader)
	for _, allowed := range h.cfg.AllowedHosts {
		a := strings.ToLower(strings.TrimSpace(allowed))
		if a == "" {
			continue
		}
		if a == lowerHeader || a == lowerHost {
			return true
		}
	}
	return false
}

func (h *HTTPHandler) validateOrigin(r *http.Request) (string, bool) {
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" {
		if h.cfg.RequireOrigin {
			return "", false
		}
		return "", true
	}
	if strings.EqualFold(origin, "null") {
		return "", false
	}
	parsed, err := url.Parse(origin)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return "", false
	}
	normalized := strings.ToLower(parsed.Scheme) + "://" + strings.ToLower(parsed.Host)

	if len(h.cfg.AllowedOrigins) > 0 {
		for _, candidate := range h.cfg.AllowedOrigins {
			c := strings.TrimSpace(candidate)
			if c == "*" {
				return origin, true
			}
			cu, err := url.Parse(c)
			if err != nil || cu.Scheme == "" || cu.Host == "" {
				continue
			}
			normCand := strings.ToLower(cu.Scheme) + "://" + strings.ToLower(cu.Host)
			if len(normalized) == len(normCand) && subtle.ConstantTimeCompare([]byte(normalized), []byte(normCand)) == 1 {
				return origin, true
			}
		}
		return "", false
	}

	// Default strict policy: block all cross-origin browser requests; allow only exact same-origin.
	if strings.EqualFold(parsed.Host, r.Host) {
		return origin, true
	}
	return "", false
}

func extractBearerToken(authHeader string) string {
	authHeader = strings.TrimSpace(authHeader)
	if len(authHeader) > 7 && strings.EqualFold(authHeader[:7], "bearer ") {
		return strings.TrimSpace(authHeader[7:])
	}
	return ""
}

func generateSessionID() (string, error) {
	var raw [24]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw[:]), nil
}

func (h *HTTPHandler) lookupSession(id string, auth *AuthInfo) (*httpSession, int) {
	now := time.Now()
	h.mu.RLock()
	hs, exists := h.sessions[id]
	h.mu.RUnlock()
	if !exists {
		return nil, http.StatusNotFound
	}
	if h.cfg.SessionIdleTimeout > 0 && hs.idleSince(now) > h.cfg.SessionIdleTimeout {
		evicted := false
		h.mu.Lock()
		if cur, ok := h.sessions[id]; ok && cur == hs && hs.idleSince(now) > h.cfg.SessionIdleTimeout {
			delete(h.sessions, id)
			evicted = true
		}
		h.mu.Unlock()
		if evicted {
			h.server.unregisterSession(id)
			return nil, http.StatusNotFound
		}
	}
	if sessAuth := hs.sess.getAuth(); sessAuth != nil && sessAuth.Principal != "" {
		if auth == nil || auth.Principal != sessAuth.Principal {
			return nil, http.StatusForbidden
		}
	}
	hs.touch(now)
	return hs, http.StatusOK
}

func acceptsContentType(acceptHeader, mediaType string) bool {
	acceptHeader = strings.TrimSpace(acceptHeader)
	if acceptHeader == "" {
		return true
	}
	lower := strings.ToLower(acceptHeader)
	return strings.Contains(lower, mediaType) || strings.Contains(lower, "*/*")
}

func (h *HTTPHandler) handlePOST(w http.ResponseWriter, r *http.Request, auth *AuthInfo) {
	maxBytes := h.cfg.MaxMessageBytes
	limited := http.MaxBytesReader(w, r.Body, int64(maxBytes))
	defer limited.Close()

	body, err := io.ReadAll(limited)
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusRequestEntityTooLarge)
			_ = json.NewEncoder(w).Encode(NewErrorResponse(NullID(), NewError(CodeInvalidRequest, ErrMessageTooLarge.Error())))
			return
		}
		http.Error(w, "mcp: failed reading request body", http.StatusBadRequest)
		return
	}

	payload := decodePayload(body, maxBytes)
	if payload.fatalErr != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(payload.fatalErr)
		return
	}
	if payload.isBatch && h.server != nil && len(payload.items) > h.server.MaxBatchSize() {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(NewErrorResponse(NullID(), NewError(CodeInvalidRequest, fmt.Sprintf("mcp: json-rpc batch size %d exceeds maximum %d", len(payload.items), h.server.MaxBatchSize()))))
		return
	}

	sid := strings.TrimSpace(r.Header.Get(HeaderSessionID))
	isInitReq := !payload.isBatch && len(payload.items) == 1 &&
		payload.items[0].kind == kindRequest &&
		payload.items[0].req.Method == MethodInitialize

	var hs *httpSession
	if isInitReq && sid == "" {
		newID, err := generateSessionID()
		if err != nil {
			http.Error(w, "mcp: session id generation failed", http.StatusInternalServerError)
			return
		}
		now := time.Now()
		h.ReapIdleSessions(now)

		h.mu.Lock()
		if len(h.sessions) >= h.cfg.MaxSessions {
			h.mu.Unlock()
			http.Error(w, "mcp: maximum concurrent sessions reached", http.StatusServiceUnavailable)
			return
		}
		hs = &httpSession{
			id:        newID,
			postSinks: make(map[string]*httpPostSink),
			pushSubs:  make(map[uint64]chan []byte),
		}
		hs.touch(now)
		sess := newServerSession(h.server, newID, hs.sendOutbound)
		sess.setAuth(auth)
		hs.sess = sess
		h.sessions[newID] = hs
		h.mu.Unlock()
		h.server.registerSession(sess)

		req := payload.items[0].req
		resp, _ := sess.handleRequest(r.Context(), req, auth)
		if resp != nil && resp.Error != nil {
			h.mu.Lock()
			delete(h.sessions, newID)
			h.mu.Unlock()
			h.server.unregisterSession(newID)

			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(resp)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set(HeaderSessionID, newID)
		w.Header().Set(HeaderProtocolVersion, sess.NegotiatedVersion())
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(resp)
		return
	}

	if sid == "" {
		http.Error(w, "mcp: missing Mcp-Session-Id header", http.StatusBadRequest)
		return
	}
	var status int
	hs, status = h.lookupSession(sid, auth)
	if status != http.StatusOK {
		http.Error(w, http.StatusText(status), status)
		return
	}

	if payload.isBatch {
		responses := executeServerBatch(r.Context(), hs.sess, payload.items, auth)
		if len(responses) == 0 {
			w.Header().Set(HeaderSessionID, hs.id)
			w.WriteHeader(http.StatusAccepted)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set(HeaderSessionID, hs.id)
		w.Header().Set(HeaderProtocolVersion, hs.sess.NegotiatedVersion())
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(responses)
		return
	}

	item := payload.items[0]
	switch item.kind {
	case kindInvalid:
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set(HeaderSessionID, hs.id)
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(item.errRsp)

	case kindNotification:
		hs.sess.handleNotification(item.notif)
		w.Header().Set(HeaderSessionID, hs.id)
		w.WriteHeader(http.StatusAccepted)

	case kindResponse:
		hs.sess.deliverResponse(item.resp)
		w.Header().Set(HeaderSessionID, hs.id)
		w.WriteHeader(http.StatusAccepted)

	case kindRequest:
		flushFn, okFlush := resolveSSEFlusher(w)
		canSSE := okFlush && acceptsContentType(r.Header.Get("Accept"), "text/event-stream")
		sink := &httpPostSink{
			w:         w,
			flush:     flushFn,
			sessionID: hs.id,
			protoVer:  hs.sess.NegotiatedVersion(),
			canSSE:    canSSE,
		}
		reqKey := item.req.ID.Key()
		hs.setPostSink(reqKey, sink)
		defer hs.removePostSink(reqKey)

		forceSSE := h.cfg.ForceSSE || strings.EqualFold(r.Header.Get("X-MCP-Stream"), "sse")
		if forceSSE && canSSE {
			sink.mu.Lock()
			_ = sink.startSSELocked()
			sink.mu.Unlock()
		}

		resp, cancelled := hs.sess.handleRequest(r.Context(), item.req, auth)
		if cancelled || resp == nil {
			sink.finishCancelled()
			return
		}
		_ = sink.finishWithResponse(resp, forceSSE)
	}
}

func (h *HTTPHandler) handleGET(w http.ResponseWriter, r *http.Request, auth *AuthInfo) {
	if !acceptsContentType(r.Header.Get("Accept"), "text/event-stream") {
		http.Error(w, "mcp: GET requires Accept: text/event-stream", http.StatusNotAcceptable)
		return
	}
	flushFn, ok := resolveSSEFlusher(w)
	if !ok {
		http.Error(w, "mcp: streaming unsupported by ResponseWriter", http.StatusInternalServerError)
		return
	}

	sid := strings.TrimSpace(r.Header.Get(HeaderSessionID))
	if sid == "" {
		http.Error(w, "mcp: missing Mcp-Session-Id header", http.StatusBadRequest)
		return
	}
	hs, status := h.lookupSession(sid, auth)
	if status != http.StatusOK {
		http.Error(w, http.StatusText(status), status)
		return
	}

	subID, subCh := hs.addPushSubscriber()
	defer hs.removePushSubscriber(subID)

	hdr := w.Header()
	hdr.Set("Content-Type", "text/event-stream")
	hdr.Set("Cache-Control", "no-cache")
	hdr.Set("Connection", "keep-alive")
	hdr.Set(HeaderSessionID, hs.id)
	hdr.Set(HeaderProtocolVersion, hs.sess.NegotiatedVersion())
	w.WriteHeader(http.StatusOK)
	if err := flushFn(); err != nil {
		return
	}

	for {
		select {
		case <-r.Context().Done():
			return
		case <-hs.sess.done:
			return
		case <-h.closed:
			return
		case msg := <-subCh:
			if err := writeSSEMessageFrame(w, flushFn, msg); err != nil {
				return
			}
		}
	}
}

func (h *HTTPHandler) handleDELETE(w http.ResponseWriter, r *http.Request, auth *AuthInfo) {
	sid := strings.TrimSpace(r.Header.Get(HeaderSessionID))
	if sid == "" {
		http.Error(w, "mcp: missing Mcp-Session-Id header", http.StatusBadRequest)
		return
	}
	hs, status := h.lookupSession(sid, auth)
	if status != http.StatusOK {
		http.Error(w, http.StatusText(status), status)
		return
	}
	h.mu.Lock()
	delete(h.sessions, hs.id)
	h.mu.Unlock()
	h.server.unregisterSession(hs.id)
	w.WriteHeader(http.StatusNoContent)
}

// HTTPClientConfig configures DialHTTP for connecting an MCP Client over Streamable HTTP + SSE.
type HTTPClientConfig struct {
	ClientInfo         Implementation
	ProtocolVersion    string
	SamplingHandler    SamplingHandler
	ElicitationHandler ElicitationHandler
	Roots              []Root
	CapabilityToken    string
	OnProgress         func(ProgressNotification)
	OnToolsChanged     func()
	OnResourcesChanged func()
	OnResourceUpdated  func(uri string)
	OnPromptsChanged   func()

	// HTTPClient overrides http.DefaultClient when non-nil.
	HTTPClient *http.Client

	// BearerToken attaches `Authorization: Bearer <token>` on every HTTP request when non-empty.
	BearerToken string

	// TokenSource dynamically supplies a Bearer token per request when non-nil.
	TokenSource func(ctx context.Context) (string, error)

	// Origin sets an explicit HTTP Origin header when non-empty.
	Origin string

	// Headers attaches additional custom HTTP headers to every request.
	Headers map[string]string

	// DisablePushStream disables opening the background GET text/event-stream channel after initialize.
	DisablePushStream bool

	// MaxMessageBytes bounds JSON-RPC and SSE event payload sizes (defaults to 4 MiB).
	MaxMessageBytes int

	// SkipHandshake skips the automatic initialize -> notifications/initialized sequence when true.
	SkipHandshake bool
}

type httpClientTransport struct {
	endpointURL string
	httpClient  *http.Client
	cfg         HTTPClientConfig
	maxBytes    int
	client      *Client

	mu        sync.RWMutex
	sessionID string
	protoVer  string

	pushCancel context.CancelFunc
	pushWG     sync.WaitGroup
	closeOnce  sync.Once
	closed     chan struct{}
}

// DialHTTP connects an MCP Client to a Streamable HTTP + SSE endpoint, performing
// the `initialize` -> `notifications/initialized` handshake and opening a server-push
// GET SSE channel unless disabled.
func DialHTTP(ctx context.Context, endpointURL string, cfg HTTPClientConfig) (*Client, error) {
	if strings.TrimSpace(endpointURL) == "" {
		return nil, errors.New("mcp: endpointURL must not be empty")
	}
	if _, err := url.ParseRequestURI(endpointURL); err != nil {
		return nil, fmt.Errorf("mcp: invalid endpointURL %q: %w", endpointURL, err)
	}

	hc := cfg.HTTPClient
	if hc == nil {
		hc = &http.Client{}
	}
	maxBytes := cfg.MaxMessageBytes
	if maxBytes <= 0 {
		maxBytes = DefaultMaxMessageBytes
	}

	tr := &httpClientTransport{
		endpointURL: endpointURL,
		httpClient:  hc,
		cfg:         cfg,
		maxBytes:    maxBytes,
		closed:      make(chan struct{}),
	}
	ccfg := ClientConfig{
		ClientInfo:         cfg.ClientInfo,
		ProtocolVersion:    cfg.ProtocolVersion,
		SamplingHandler:    cfg.SamplingHandler,
		ElicitationHandler: cfg.ElicitationHandler,
		Roots:              cfg.Roots,
		CapabilityToken:    cfg.CapabilityToken,
		OnProgress:         cfg.OnProgress,
		OnToolsChanged:     cfg.OnToolsChanged,
		OnResourcesChanged: cfg.OnResourcesChanged,
		OnResourceUpdated:  cfg.OnResourceUpdated,
		OnPromptsChanged:   cfg.OnPromptsChanged,
		MaxMessageBytes:    maxBytes,
		SkipHandshake:      cfg.SkipHandshake,
	}
	client := newClient(ccfg, tr)
	tr.client = client

	if !cfg.SkipHandshake {
		initRes, err := client.Handshake(ctx)
		if err != nil {
			_ = client.Close()
			return nil, err
		}
		tr.mu.Lock()
		tr.protoVer = initRes.ProtocolVersion
		tr.mu.Unlock()

		if !cfg.DisablePushStream && tr.SessionID() != "" {
			tr.startPushStream()
		}
	}
	return client, nil
}

func (t *httpClientTransport) SessionID() string {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.sessionID
}

func (t *httpClientTransport) setSessionHeaders(resp *http.Response) {
	sid := strings.TrimSpace(resp.Header.Get(HeaderSessionID))
	pv := strings.TrimSpace(resp.Header.Get(HeaderProtocolVersion))
	if sid == "" && pv == "" {
		return
	}
	t.mu.Lock()
	if sid != "" && t.sessionID == "" {
		t.sessionID = sid
	}
	if pv != "" {
		t.protoVer = pv
	}
	t.mu.Unlock()
}

func (t *httpClientTransport) applyCommonHeaders(ctx context.Context, req *http.Request) error {
	for k, v := range t.cfg.Headers {
		req.Header.Set(k, v)
	}
	if t.cfg.Origin != "" {
		req.Header.Set("Origin", t.cfg.Origin)
	}
	token := t.cfg.BearerToken
	if t.cfg.TokenSource != nil {
		tok, err := t.cfg.TokenSource(ctx)
		if err != nil {
			return err
		}
		token = tok
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	t.mu.RLock()
	sid := t.sessionID
	pv := t.protoVer
	t.mu.RUnlock()
	if sid != "" {
		req.Header.Set(HeaderSessionID, sid)
	}
	if pv != "" {
		req.Header.Set(HeaderProtocolVersion, pv)
	}
	return nil
}

func (t *httpClientTransport) startPushStream() {
	pushCtx, cancel := context.WithCancel(context.Background())
	t.mu.Lock()
	t.pushCancel = cancel
	t.mu.Unlock()

	req, err := http.NewRequestWithContext(pushCtx, http.MethodGet, t.endpointURL, nil)
	if err != nil {
		cancel()
		return
	}
	req.Header.Set("Accept", "text/event-stream")
	if err := t.applyCommonHeaders(pushCtx, req); err != nil {
		cancel()
		return
	}

	resp, err := t.httpClient.Do(req)
	if err != nil {
		cancel()
		return
	}
	if resp.StatusCode != http.StatusOK || !strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "text/event-stream") {
		_ = resp.Body.Close()
		cancel()
		return
	}

	t.pushWG.Add(1)
	go func() {
		defer t.pushWG.Done()
		defer resp.Body.Close()
		_ = t.consumeSSE(resp.Body, ID{})
	}()
}

func (t *httpClientTransport) RoundTrip(ctx context.Context, req *Request) (*Response, error) {
	bodyBytes, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	if len(bodyBytes) > t.maxBytes {
		return nil, ErrMessageTooLarge
	}

	reqCtx, reqCancel := context.WithCancel(context.Background())
	defer reqCancel()

	// Watch caller ctx so cancellation sends an explicit MCP notifications/cancelled POST
	// before aborting the underlying HTTP stream.
	watchDone := make(chan struct{})
	defer close(watchDone)
	go func() {
		select {
		case <-ctx.Done():
			cCtx, cCancel := context.WithTimeout(context.Background(), 2*time.Second)
			if notif, nErr := NewNotification(NotificationCancelled, CancelledNotification{
				RequestID: req.ID,
				Reason:    ctx.Err().Error(),
			}); nErr == nil {
				_ = t.SendNotification(cCtx, notif)
			}
			cCancel()
			reqCancel()
		case <-watchDone:
		case <-t.closed:
			reqCancel()
		}
	}()

	httpReq, err := http.NewRequestWithContext(reqCtx, http.MethodPost, t.endpointURL, bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json, text/event-stream")
	if err := t.applyCommonHeaders(ctx, httpReq); err != nil {
		return nil, err
	}

	resp, err := t.httpClient.Do(httpReq)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, err
	}
	defer resp.Body.Close()

	t.setSessionHeaders(resp)

	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		rawErrBody, _ := io.ReadAll(io.LimitReader(resp.Body, int64(t.maxBytes)))
		if strings.Contains(ct, "application/json") && len(rawErrBody) > 0 {
			var rpcResp Response
			if json.Unmarshal(rawErrBody, &rpcResp) == nil && rpcResp.Error != nil {
				return &rpcResp, nil
			}
		}
		return nil, &HTTPError{
			StatusCode: resp.StatusCode,
			Status:     resp.Status,
			Body:       strings.TrimSpace(string(rawErrBody)),
		}
	}

	if strings.Contains(ct, "text/event-stream") {
		rpcResp, err := t.consumeSSEForRequest(resp.Body, req.ID)
		if err != nil && ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return rpcResp, err
	}

	rawBody, err := readBoundedBody(resp.Body, t.maxBytes)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, err
	}
	payload := decodePayload(rawBody, t.maxBytes)
	if payload.fatalErr != nil {
		return payload.fatalErr, nil
	}
	for _, item := range payload.items {
		if item.kind == kindResponse && item.resp != nil {
			return item.resp, nil
		}
	}
	return nil, errors.New("mcp: HTTP response did not contain a JSON-RPC Response")
}

func (t *httpClientTransport) consumeSSEForRequest(r io.Reader, targetID ID) (*Response, error) {
	var matched *Response
	err := readSSEEvents(r, t.maxBytes, func(eventType string, data []byte) (stop bool, err error) {
		if eventType != "" && eventType != "message" {
			return false, nil
		}
		payload := decodePayload(data, t.maxBytes)
		if payload.fatalErr != nil {
			return false, nil
		}
		for _, item := range payload.items {
			if item.kind == kindResponse && item.resp != nil && item.resp.ID.Key() == targetID.Key() {
				matched = item.resp
				return true, nil
			}
			t.client.handleIncomingItem(item)
		}
		return false, nil
	})
	if matched != nil {
		return matched, nil
	}
	if err != nil {
		return nil, err
	}
	return nil, errors.New("mcp: SSE stream ended before delivering matching JSON-RPC Response")
}

func (t *httpClientTransport) consumeSSE(r io.Reader, _ ID) error {
	return readSSEEvents(r, t.maxBytes, func(eventType string, data []byte) (bool, error) {
		if eventType != "" && eventType != "message" {
			return false, nil
		}
		payload := decodePayload(data, t.maxBytes)
		if payload.fatalErr != nil {
			return false, nil
		}
		for _, item := range payload.items {
			t.client.handleIncomingItem(item)
		}
		return false, nil
	})
}

func readSSEEvents(r io.Reader, maxBytes int, onEvent func(eventType string, data []byte) (bool, error)) error {
	br := bufio.NewReaderSize(r, 32*1024)
	var eventType string
	var dataBuf bytes.Buffer
	hasData := false

	dispatch := func() (bool, error) {
		if !hasData {
			eventType = ""
			return false, nil
		}
		cp := make([]byte, dataBuf.Len())
		copy(cp, dataBuf.Bytes())
		ev := eventType
		eventType = ""
		dataBuf.Reset()
		hasData = false
		return onEvent(ev, cp)
	}

	for {
		line, err := readBoundedLine(br, maxBytes)
		if err != nil {
			if errors.Is(err, io.EOF) {
				_, dErr := dispatch()
				return dErr
			}
			return err
		}

		if len(line) == 0 {
			stop, dErr := dispatch()
			if dErr != nil || stop {
				return dErr
			}
			continue
		}
		if line[0] == ':' {
			continue // SSE comment / keepalive
		}

		var field, value string
		if idx := bytes.IndexByte(line, ':'); idx != -1 {
			field = string(line[:idx])
			valBytes := line[idx+1:]
			if len(valBytes) > 0 && valBytes[0] == ' ' {
				valBytes = valBytes[1:]
			}
			value = string(valBytes)
		} else {
			field = string(line)
		}

		switch field {
		case "event":
			eventType = value
		case "data":
			if hasData {
				dataBuf.WriteByte('\n')
			}
			if dataBuf.Len()+len(value) > maxBytes {
				return ErrMessageTooLarge
			}
			dataBuf.WriteString(value)
			hasData = true
		}
	}
}

func readBoundedBody(r io.Reader, maxBytes int) ([]byte, error) {
	if maxBytes <= 0 {
		maxBytes = DefaultMaxMessageBytes
	}
	b, err := io.ReadAll(io.LimitReader(r, int64(maxBytes)+1))
	if err != nil {
		return nil, err
	}
	if len(b) > maxBytes {
		return nil, ErrMessageTooLarge
	}
	return b, nil
}

func (t *httpClientTransport) postOneWay(ctx context.Context, v any) error {
	select {
	case <-t.closed:
		return ErrSessionClosed
	default:
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if len(raw) > t.maxBytes {
		return ErrMessageTooLarge
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, t.endpointURL, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json, text/event-stream")
	if err := t.applyCommonHeaders(ctx, httpReq); err != nil {
		return err
	}
	resp, err := t.httpClient.Do(httpReq)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return &HTTPError{StatusCode: resp.StatusCode, Status: resp.Status}
	}
	return nil
}

func (t *httpClientTransport) SendNotification(ctx context.Context, notif *Notification) error {
	return t.postOneWay(ctx, notif)
}

func (t *httpClientTransport) SendResponse(ctx context.Context, resp *Response) error {
	return t.postOneWay(ctx, resp)
}

func (t *httpClientTransport) Close() error {
	var closeErr error
	t.closeOnce.Do(func() {
		t.mu.RLock()
		cancel := t.pushCancel
		sid := t.sessionID
		t.mu.RUnlock()

		if cancel != nil {
			cancel()
		}
		t.pushWG.Wait()

		if sid != "" {
			delCtx, delCancel := context.WithTimeout(context.Background(), 2*time.Second)
			req, err := http.NewRequestWithContext(delCtx, http.MethodDelete, t.endpointURL, nil)
			if err == nil {
				if hErr := t.applyCommonHeaders(delCtx, req); hErr == nil {
					if resp, doErr := t.httpClient.Do(req); doErr == nil {
						_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
						_ = resp.Body.Close()
					}
				}
			}
			delCancel()
		}
		close(t.closed)
	})
	return closeErr
}
