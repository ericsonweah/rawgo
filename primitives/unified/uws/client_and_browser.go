package uws

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// DestinationValidator inspects the resolved host, IP, and port before a client
// dials a remote WebSocket endpoint (e.g. to enforce SSRF policies).
type DestinationValidator func(ctx context.Context, host string, ip net.IP, port string) error

// AuthRefreshHook returns updated HTTP headers (such as refreshed Bearer tokens)
// prior to initial connection or automatic reconnection attempts.
type AuthRefreshHook func(ctx context.Context) (http.Header, error)

// ClientConfig configures a RawGo WebSocket Client.
type ClientConfig struct {
	Headers                         http.Header
	Subprotocols                    []string
	TLSConfig                       *tls.Config
	HandshakeTimeout                time.Duration
	MaxFrameBytes                   int64
	MaxMessageBytes                 int64
	MessageAssemblyTimeout          time.Duration
	WriteTimeout                    time.Duration
	EnableCompression               bool
	CompressionMinBytes             int
	MaxPendingRPC                   int
	Codec                           Codec
	DisableReadLoop                 bool
	BlockPrivateDestinations        bool
	DestinationValidator            DestinationValidator
	AutoReconnect                   bool
	ReconnectMinBackoff             time.Duration
	ReconnectMaxBackoff             time.Duration
	ReconnectMaxAttempts            int
	RestoreSubscriptionsOnReconnect bool
	AuthRefreshHook                 AuthRefreshHook
	OnReconnect                     func(c *Client)
	OnDisconnect                    func(c *Client, err error)
}

// DefaultClientConfig returns a ClientConfig with safe production defaults.
func DefaultClientConfig() ClientConfig {
	return ClientConfig{
		HandshakeTimeout:                10 * time.Second,
		MaxFrameBytes:                   1 * 1024 * 1024,
		MaxMessageBytes:                 4 * 1024 * 1024,
		MessageAssemblyTimeout:          15 * time.Second,
		WriteTimeout:                    10 * time.Second,
		EnableCompression:               false,
		CompressionMinBytes:             256,
		MaxPendingRPC:                   256,
		Codec:                           DefaultJSONCodec(),
		ReconnectMinBackoff:             100 * time.Millisecond,
		ReconnectMaxBackoff:             5 * time.Second,
		ReconnectMaxAttempts:            10,
		RestoreSubscriptionsOnReconnect: true,
	}
}

// IsPrivateOrLocalIP reports whether ip is loopback, private RFC1918/RFC4193,
// link-local, multicast, or unspecified.
func IsPrivateOrLocalIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	return ip.IsLoopback() ||
		ip.IsPrivate() ||
		ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() ||
		ip.IsMulticast() ||
		ip.IsUnspecified()
}

// Client is a full-featured WebSocket client supporting ws:// and wss://,
// bidirectional RPC, client-side message routing, room subscriptions, and
// optional automatic reconnection with backoff and subscription restoration.
type Client struct {
	rawURL        string
	cfg           ClientConfig
	codec         Codec
	router        *Router
	rpc           *rpcTracker

	connMu        sync.RWMutex
	conn          *Conn
	subprotocol   string
	compressed    bool

	subsMu        sync.RWMutex
	subscriptions map[string]struct{}

	ctx           context.Context
	cancel        context.CancelFunc
	closed        atomic.Bool
	reconnecting  atomic.Bool
	reconnects    atomic.Uint64
	loopDone      chan struct{}
}

// Dial connects to a ws:// or wss:// URL and returns a ready Client.
func Dial(ctx context.Context, rawURL string, cfg ClientConfig) (*Client, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if cfg.HandshakeTimeout <= 0 {
		cfg.HandshakeTimeout = 10 * time.Second
	}
	if cfg.MaxFrameBytes <= 0 {
		cfg.MaxFrameBytes = 1 * 1024 * 1024
	}
	if cfg.MaxMessageBytes <= 0 {
		cfg.MaxMessageBytes = 4 * 1024 * 1024
	}
	if cfg.MessageAssemblyTimeout <= 0 {
		cfg.MessageAssemblyTimeout = 15 * time.Second
	}
	if cfg.WriteTimeout <= 0 {
		cfg.WriteTimeout = 10 * time.Second
	}
	if cfg.MaxPendingRPC <= 0 {
		cfg.MaxPendingRPC = 256
	}
	if cfg.Codec == nil {
		cfg.Codec = DefaultJSONCodec()
	}
	if cfg.ReconnectMinBackoff <= 0 {
		cfg.ReconnectMinBackoff = 100 * time.Millisecond
	}
	if cfg.ReconnectMaxBackoff <= 0 {
		cfg.ReconnectMaxBackoff = 5 * time.Second
	}

	clientCtx, cancel := context.WithCancel(context.Background())
	c := &Client{
		rawURL:        rawURL,
		cfg:           cfg,
		codec:         cfg.Codec,
		router:        NewRouter(),
		rpc:           newRPCTracker(cfg.MaxPendingRPC),
		subscriptions: make(map[string]struct{}),
		ctx:           clientCtx,
		cancel:        cancel,
		loopDone:      make(chan struct{}),
	}

	conn, err := c.dialOnce(ctx)
	if err != nil {
		cancel()
		return nil, err
	}
	c.conn = conn
	c.subprotocol = conn.Subprotocol()
	c.compressed = conn.CompressionEnabled()

	if !cfg.DisableReadLoop {
		go c.readLoop()
	} else {
		close(c.loopDone)
	}
	return c, nil
}

func (c *Client) dialOnce(ctx context.Context) (*Conn, error) {
	u, err := url.Parse(strings.TrimSpace(c.rawURL))
	if err != nil {
		return nil, &WSError{Code: CodeHandshakeFailed, Message: "invalid websocket URL", Cause: err}
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "ws" && scheme != "wss" {
		return nil, &WSError{Code: CodeHandshakeFailed, Message: fmt.Sprintf("unsupported websocket scheme %q (expected ws or wss)", u.Scheme)}
	}
	host := u.Hostname()
	if host == "" {
		return nil, &WSError{Code: CodeHandshakeFailed, Message: "websocket URL missing host"}
	}
	port := u.Port()
	if port == "" {
		if scheme == "wss" {
			port = "443"
		} else {
			port = "80"
		}
	}

	dialCtx, cancel := context.WithTimeout(ctx, c.cfg.HandshakeTimeout)
	defer cancel()

	// Resolve and validate destination IPs when SSRF protection or DestinationValidator is set.
	if c.cfg.BlockPrivateDestinations || c.cfg.DestinationValidator != nil {
		ips, lookupErr := net.DefaultResolver.LookupIPAddr(dialCtx, host)
		if lookupErr != nil {
			return nil, &WSError{Code: CodeDestinationBlocked, Message: "failed to resolve destination host", Cause: lookupErr}
		}
		if len(ips) == 0 {
			return nil, &WSError{Code: CodeDestinationBlocked, Message: "destination host resolved to no IPs"}
		}
		for _, ipAddr := range ips {
			if c.cfg.BlockPrivateDestinations && IsPrivateOrLocalIP(ipAddr.IP) {
				return nil, &WSError{
					Code:    CodeDestinationBlocked,
					Message: fmt.Sprintf("destination %s (%s) blocked by private/local IP policy", host, ipAddr.IP.String()),
					Cause:   ErrDestinationBlocked,
				}
			}
			if c.cfg.DestinationValidator != nil {
				if vErr := c.cfg.DestinationValidator(dialCtx, host, ipAddr.IP, port); vErr != nil {
					return nil, &WSError{
						Code:    CodeDestinationBlocked,
						Message: "destination rejected by validator: " + vErr.Error(),
						Cause:   ErrDestinationBlocked,
					}
				}
			}
		}
	}

	targetAddr := net.JoinHostPort(host, port)
	var d net.Dialer
	rawConn, err := d.DialContext(dialCtx, "tcp", targetAddr)
	if err != nil {
		return nil, &WSError{Code: CodeHandshakeFailed, Message: "TCP dial failed", Cause: err}
	}

	var netConn net.Conn = rawConn
	if scheme == "wss" {
		var tlsCfg *tls.Config
		if c.cfg.TLSConfig != nil {
			tlsCfg = c.cfg.TLSConfig.Clone()
		} else {
			tlsCfg = &tls.Config{}
		}
		if tlsCfg.MinVersion == 0 {
			tlsCfg.MinVersion = tls.VersionTLS12
		}
		if tlsCfg.ServerName == "" && !tlsCfg.InsecureSkipVerify {
			tlsCfg.ServerName = host
		}
		tlsConn := tls.Client(rawConn, tlsCfg)
		if err := tlsConn.HandshakeContext(dialCtx); err != nil {
			_ = rawConn.Close()
			return nil, &WSError{Code: CodeHandshakeFailed, Message: "TLS handshake failed", Cause: err}
		}
		netConn = tlsConn
	}

	if deadline, ok := dialCtx.Deadline(); ok {
		_ = netConn.SetDeadline(deadline)
	}

	keyBytes := make([]byte, 16)
	if _, err := io.ReadFull(rand.Reader, keyBytes); err != nil {
		_ = netConn.Close()
		return nil, err
	}
	secKey := base64.StdEncoding.EncodeToString(keyBytes)

	reqURI := u.RequestURI()
	if reqURI == "" {
		reqURI = "/"
	}
	hostHeader := u.Host
	if hostHeader == "" {
		hostHeader = host
	}

	reqHeaders := make(http.Header)
	for k, vals := range c.cfg.Headers {
		for _, v := range vals {
			reqHeaders.Add(k, v)
		}
	}
	if c.cfg.AuthRefreshHook != nil {
		refreshed, rErr := c.cfg.AuthRefreshHook(dialCtx)
		if rErr != nil {
			_ = netConn.Close()
			return nil, &WSError{Code: CodeUnauthorized, Message: "auth refresh hook failed", Cause: rErr}
		}
		for k, vals := range refreshed {
			reqHeaders.Del(k)
			for _, v := range vals {
				reqHeaders.Add(k, v)
			}
		}
	}

	var sb strings.Builder
	sb.WriteString("GET " + reqURI + " HTTP/1.1\r\n")
	sb.WriteString("Host: " + hostHeader + "\r\n")
	sb.WriteString("Upgrade: websocket\r\n")
	sb.WriteString("Connection: Upgrade\r\n")
	sb.WriteString("Sec-WebSocket-Key: " + secKey + "\r\n")
	sb.WriteString("Sec-WebSocket-Version: 13\r\n")
	if len(c.cfg.Subprotocols) > 0 {
		sb.WriteString("Sec-WebSocket-Protocol: " + strings.Join(c.cfg.Subprotocols, ", ") + "\r\n")
	}
	if c.cfg.EnableCompression {
		sb.WriteString("Sec-WebSocket-Extensions: permessage-deflate; client_no_context_takeover; server_no_context_takeover\r\n")
	}
	for k, vals := range reqHeaders {
		lk := strings.ToLower(k)
		if lk == "host" || lk == "upgrade" || lk == "connection" || lk == "sec-websocket-key" || lk == "sec-websocket-version" {
			continue
		}
		for _, v := range vals {
			sb.WriteString(k + ": " + v + "\r\n")
		}
	}
	sb.WriteString("\r\n")

	if _, err := io.WriteString(netConn, sb.String()); err != nil {
		_ = netConn.Close()
		return nil, &WSError{Code: CodeHandshakeFailed, Message: "failed writing HTTP upgrade request", Cause: err}
	}

	br := bufio.NewReaderSize(netConn, 4096)
	resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodGet})
	if err != nil {
		_ = netConn.Close()
		return nil, &WSError{Code: CodeHandshakeFailed, Message: "failed reading HTTP upgrade response", Cause: err}
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		_ = resp.Body.Close()
		_ = netConn.Close()
		return nil, &WSError{
			Code:    CodeHandshakeFailed,
			Message: fmt.Sprintf("unexpected upgrade status %d (%s)", resp.StatusCode, resp.Status),
			Cause:   ErrHandshakeFailed,
		}
	}
	if !headerContainsToken(resp.Header, "Upgrade", "websocket") ||
		!headerContainsToken(resp.Header, "Connection", "upgrade") {
		_ = netConn.Close()
		return nil, &WSError{
			Code:    CodeHandshakeFailed,
			Message: "server response missing Upgrade: websocket or Connection: Upgrade",
			Cause:   ErrHandshakeFailed,
		}
	}

	expectedAccept := ComputeAcceptKey(secKey)
	if strings.TrimSpace(resp.Header.Get("Sec-WebSocket-Accept")) != expectedAccept {
		_ = netConn.Close()
		return nil, &WSError{
			Code:    CodeHandshakeFailed,
			Message: "invalid Sec-WebSocket-Accept header from server",
			Cause:   ErrHandshakeFailed,
		}
	}

	selectedProto := strings.TrimSpace(resp.Header.Get("Sec-WebSocket-Protocol"))
	if selectedProto != "" {
		allowed := false
		for _, p := range c.cfg.Subprotocols {
			if strings.TrimSpace(p) == selectedProto {
				allowed = true
				break
			}
		}
		if !allowed {
			_ = netConn.Close()
			return nil, &WSError{
				Code:    CodeHandshakeFailed,
				Message: fmt.Sprintf("server selected unrequested subprotocol %q", selectedProto),
				Cause:   ErrHandshakeFailed,
			}
		}
	}

	compressed := false
	if c.cfg.EnableCompression {
		extHeader := strings.ToLower(resp.Header.Get("Sec-WebSocket-Extensions"))
		if strings.Contains(extHeader, "permessage-deflate") {
			compressed = true
		}
	}

	// Clear handshake deadline on the upgraded socket.
	_ = netConn.SetDeadline(time.Time{})

	return newConn(netConn, br, nil, connConfig{
		isServer:               false,
		subprotocol:            selectedProto,
		compression:            compressed,
		compressionMinBytes:    c.cfg.CompressionMinBytes,
		maxFrameBytes:          c.cfg.MaxFrameBytes,
		maxMessageBytes:        c.cfg.MaxMessageBytes,
		messageAssemblyTimeout: c.cfg.MessageAssemblyTimeout,
		writeTimeout:           c.cfg.WriteTimeout,
	}), nil
}

// Conn returns the underlying low-level WebSocket Conn.
func (c *Client) Conn() *Conn {
	c.connMu.RLock()
	defer c.connMu.RUnlock()
	return c.conn
}

// Subprotocol returns the negotiated subprotocol.
func (c *Client) Subprotocol() string {
	c.connMu.RLock()
	defer c.connMu.RUnlock()
	return c.subprotocol
}

// CompressionEnabled reports whether RFC 7692 permessage-deflate is active.
func (c *Client) CompressionEnabled() bool {
	c.connMu.RLock()
	defer c.connMu.RUnlock()
	return c.compressed
}

// Router returns the client-side Router used for handling server-sent events and Server-to-Client RPC calls.
func (c *Client) Router() *Router { return c.router }

// On registers a client-side route handler on the Client's Router.
func (c *Client) On(pattern string, handler HandlerFunc, mws ...MiddlewareFunc) {
	c.router.On(pattern, handler, mws...)
}

// ReconnectCount returns the total number of successful automatic reconnections.
func (c *Client) ReconnectCount() uint64 { return c.reconnects.Load() }

// Subscriptions returns a sorted list of room names the client is subscribed to.
func (c *Client) Subscriptions() []string {
	c.subsMu.RLock()
	defer c.subsMu.RUnlock()
	out := make([]string, 0, len(c.subscriptions))
	for r := range c.subscriptions {
		out = append(out, r)
	}
	sort.Strings(out)
	return out
}

// WriteText writes a UTF-8 text message on the active connection.
func (c *Client) WriteText(ctx context.Context, text string) error {
	conn := c.Conn()
	if conn == nil {
		return ErrClosed
	}
	return conn.WriteText(ctx, text)
}

// WriteBinary writes a binary message on the active connection.
func (c *Client) WriteBinary(ctx context.Context, data []byte) error {
	conn := c.Conn()
	if conn == nil {
		return ErrClosed
	}
	return conn.WriteBinary(ctx, data)
}

// SendEnvelope encodes and writes env on the active connection.
func (c *Client) SendEnvelope(ctx context.Context, env Envelope) error {
	conn := c.Conn()
	if conn == nil {
		return ErrClosed
	}
	op, data, err := c.codec.Encode(env)
	if err != nil {
		return err
	}
	if op == OpcodeText {
		return conn.WriteText(ctx, string(data))
	}
	return conn.WriteBinary(ctx, data)
}

// SendEvent sends a one-way event Envelope to the server.
func (c *Client) SendEvent(ctx context.Context, route string, payload any) error {
	env, err := NewEventEnvelope(route, payload)
	if err != nil {
		return err
	}
	return c.SendEnvelope(ctx, env)
}

// ClientTraceHook is an optional hook invoked on outbound Client.Call / SendEvent requests
// to inject W3C traceparent/tracestate into Envelope Meta and record client spans.
type ClientTraceHook func(ctx context.Context, route, peerAddr string, meta map[string]string) (context.Context, map[string]string, func(status int, err error))

var defaultWSClientTraceHook atomic.Pointer[ClientTraceHook]

// SetDefaultClientTraceHook installs a process-wide default ClientTraceHook for WebSocket clients.
func SetDefaultClientTraceHook(fn ClientTraceHook) {
	if fn == nil {
		defaultWSClientTraceHook.Store(nil)
		return
	}
	defaultWSClientTraceHook.Store(&fn)
}

// Call executes a Client-to-Server RPC request, waiting for a correlated response
// or until ctx expires/is cancelled. When ctx is cancelled prior to receiving a
// response, Call sends a KindCancel Envelope to cancel the server's in-flight handler.
func (c *Client) Call(ctx context.Context, route string, payload any) (finalResp Envelope, finalErr error) {
	if ctx == nil {
		ctx = context.Background()
	}
	reqID := c.rpc.nextID("cli")
	reqEnv, err := NewRequestEnvelope(reqID, route, payload)
	if err != nil {
		return Envelope{}, err
	}
	if hookPtr := defaultWSClientTraceHook.Load(); hookPtr != nil && *hookPtr != nil {
		var finishSpan func(status int, err error)
		ctx, reqEnv.Meta, finishSpan = (*hookPtr)(ctx, route, c.rawURL, reqEnv.Meta)
		if finishSpan != nil {
			defer func() {
				st := finalResp.Status
				if st == 0 {
					if finalErr != nil {
						st = 500
					} else {
						st = 200
					}
				}
				finishSpan(st, finalErr)
			}()
		}
	}
	ch, err := c.rpc.registerPending(reqID)
	if err != nil {
		return Envelope{}, err
	}
	defer c.rpc.removePending(reqID)

	if err := c.SendEnvelope(ctx, reqEnv); err != nil {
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
				msg = fmt.Sprintf("RPC error (status %d)", resp.Status)
			}
			return resp, &WSError{Code: code, Message: msg}
		}
		return resp, nil

	case <-ctx.Done():
		cancelCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = c.SendEnvelope(cancelCtx, NewCancelEnvelope(reqID, route))
		cancel()
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return Envelope{}, &WSError{Code: CodeTimeout, Message: "RPC deadline exceeded", Cause: ErrTimeout}
		}
		return Envelope{}, &WSError{Code: CodeCanceled, Message: "RPC cancelled", Cause: ctx.Err()}

	case <-c.ctx.Done():
		return Envelope{}, ErrClosed
	}
}

// Subscribe sends a correlated room subscription request and records the subscription
// for optional automatic restoration after reconnect.
func (c *Client) Subscribe(ctx context.Context, room string) error {
	room = strings.TrimSpace(room)
	if room == "" {
		return &WSError{Code: CodeInvalidEnvelope, Message: "room must not be empty"}
	}
	reqID := c.rpc.nextID("sub")
	ch, err := c.rpc.registerPending(reqID)
	if err != nil {
		return err
	}
	defer c.rpc.removePending(reqID)

	env := Envelope{
		Version: ProtocolVersion1,
		Kind:    KindSubscribe,
		ID:      reqID,
		Room:    room,
	}
	if err := c.SendEnvelope(ctx, env); err != nil {
		return err
	}

	select {
	case resp, ok := <-ch:
		if !ok {
			return ErrClosed
		}
		if resp.Kind == KindError || resp.Code != "" || resp.Status >= 400 {
			code := resp.Code
			if code == "" {
				code = CodeForbidden
			}
			return &WSError{Code: code, Message: resp.Error, Cause: ErrForbidden}
		}
		c.subsMu.Lock()
		c.subscriptions[room] = struct{}{}
		c.subsMu.Unlock()
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-c.ctx.Done():
		return ErrClosed
	}
}

// Unsubscribe leaves room on the server and removes it from the client's tracked subscriptions.
func (c *Client) Unsubscribe(ctx context.Context, room string) error {
	room = strings.TrimSpace(room)
	c.subsMu.Lock()
	delete(c.subscriptions, room)
	c.subsMu.Unlock()

	reqID := c.rpc.nextID("unsub")
	ch, err := c.rpc.registerPending(reqID)
	if err != nil {
		return err
	}
	defer c.rpc.removePending(reqID)

	env := Envelope{
		Version: ProtocolVersion1,
		Kind:    KindUnsubscribe,
		ID:      reqID,
		Room:    room,
	}
	if err := c.SendEnvelope(ctx, env); err != nil {
		return err
	}
	select {
	case <-ch:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-c.ctx.Done():
		return ErrClosed
	}
}

// Publish publishes payload to room on the server and waits for acknowledgment.
func (c *Client) Publish(ctx context.Context, room, route string, payload any) error {
	raw, err := marshalPayload(payload)
	if err != nil {
		return err
	}
	reqID := c.rpc.nextID("pub")
	ch, err := c.rpc.registerPending(reqID)
	if err != nil {
		return err
	}
	defer c.rpc.removePending(reqID)

	env := Envelope{
		Version: ProtocolVersion1,
		Kind:    KindPublish,
		ID:      reqID,
		Room:    room,
		Route:   route,
		Payload: raw,
	}
	if err := c.SendEnvelope(ctx, env); err != nil {
		return err
	}
	select {
	case resp, ok := <-ch:
		if !ok {
			return ErrClosed
		}
		if resp.Kind == KindError || resp.Code != "" || resp.Status >= 400 {
			return &WSError{Code: resp.Code, Message: resp.Error, Cause: ErrForbidden}
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-c.ctx.Done():
		return ErrClosed
	}
}

func (c *Client) readLoop() {
	defer close(c.loopDone)
	for {
		if c.closed.Load() {
			return
		}
		conn := c.Conn()
		if conn == nil {
			return
		}
		op, data, err := conn.ReadMessage(c.ctx)
		if err != nil {
			if c.closed.Load() {
				return
			}
			if c.cfg.OnDisconnect != nil {
				c.cfg.OnDisconnect(c, err)
			}
			if !c.cfg.AutoReconnect || !c.attemptReconnect() {
				c.rpc.closeAll()
				return
			}
			continue
		}

		c.handleIncoming(conn, op, data)
	}
}

func (c *Client) handleIncoming(conn *Conn, op Opcode, data []byte) {
	if op == OpcodeBinary {
		c.router.mu.RLock()
		rawBin := c.router.rawBinaryHandler
		c.router.mu.RUnlock()
		if rawBin != nil {
			go func() {
				_ = rawBin(c.ctx, nil, data)
			}()
			return
		}
	}

	env, err := c.codec.Decode(op, data)
	if err != nil {
		if op == OpcodeText {
			c.router.mu.RLock()
			rawTxt := c.router.rawTextHandler
			c.router.mu.RUnlock()
			if rawTxt != nil {
				go func() {
					_ = rawTxt(c.ctx, nil, string(data))
				}()
			}
		}
		return
	}

	switch env.Kind {
	case KindResponse, KindError, KindAck:
		c.rpc.resolve(env)
	case KindCancel:
		c.rpc.cancelInFlight(env.ID)
	case KindRequest, KindEvent:
		go func() {
			reqCtx, cancel := context.WithCancel(c.ctx)
			if env.ID != "" {
				c.rpc.registerInFlight(env.ID, cancel)
				defer c.rpc.finishInFlight(env.ID)
			}
			defer cancel()

			msgCtx := NewContext(reqCtx, nil, conn, env, nil)
			if dErr := c.router.Dispatch(msgCtx); dErr != nil && !msgCtx.Replied() && env.Kind == KindRequest && env.ID != "" {
				_ = msgCtx.ReplyError(500, CodeInternal, dErr.Error())
			}
		}()
	}
}

func (c *Client) attemptReconnect() bool {
	c.reconnecting.Store(true)
	defer c.reconnecting.Store(false)

	backoff := c.cfg.ReconnectMinBackoff
	maxAttempts := c.cfg.ReconnectMaxAttempts
	for attempt := 1; maxAttempts <= 0 || attempt <= maxAttempts; attempt++ {
		if c.closed.Load() {
			return false
		}
		var jitterByte [1]byte
		_, _ = rand.Read(jitterByte[:])
		jitterFrac := float64(jitterByte[0]) / 255.0 * 0.3 // 0..30% jitter
		sleepDur := time.Duration(float64(backoff) * (1.0 + jitterFrac))

		timer := time.NewTimer(sleepDur)
		select {
		case <-c.ctx.Done():
			timer.Stop()
			return false
		case <-timer.C:
		}

		newConn, err := c.dialOnce(c.ctx)
		if err == nil {
			c.connMu.Lock()
			old := c.conn
			c.conn = newConn
			c.subprotocol = newConn.Subprotocol()
			c.compressed = newConn.CompressionEnabled()
			c.connMu.Unlock()
			if old != nil {
				_ = old.Close(CloseGoingAway, "reconnected")
			}
			c.reconnects.Add(1)

			if c.cfg.RestoreSubscriptionsOnReconnect {
				rooms := c.Subscriptions()
				for _, r := range rooms {
					subEnv := Envelope{
						Version: ProtocolVersion1,
						Kind:    KindSubscribe,
						Room:    r,
					}
					_ = c.SendEnvelope(c.ctx, subEnv)
				}
			}
			if c.cfg.OnReconnect != nil {
				c.cfg.OnReconnect(c)
			}
			return true
		}

		backoff *= 2
		if backoff > c.cfg.ReconnectMaxBackoff {
			backoff = c.cfg.ReconnectMaxBackoff
		}
	}
	return false
}

// Close performs a clean WebSocket close handshake and stops background loops.
func (c *Client) Close(code uint16, reason string) error {
	if !c.closed.CompareAndSwap(false, true) {
		return nil
	}
	c.rpc.closeAll()
	conn := c.Conn()
	var err error
	if conn != nil {
		err = conn.Close(code, reason)
	}
	c.cancel()
	<-c.loopDone
	return err
}

// BrowserClientJS is the complete, zero-third-party-dependency vanilla JavaScript
// browser WebSocket client built on native browser WebSocket, AbortController,
// and TextEncoder APIs. It speaks the exact RawGo Envelope protocol v1.
const BrowserClientJS = `(function (global) {
  "use strict";

  class RawGoWSClient {
    constructor(url, options) {
      const opts = options || {};
      this.url = url;
      this.protocols = opts.protocols || [];
      this.autoReconnect = opts.autoReconnect !== false;
      this.minBackoffMs = opts.minBackoffMs || 150;
      this.maxBackoffMs = opts.maxBackoffMs || 5000;
      this.maxReconnectAttempts = opts.maxReconnectAttempts || 10;
      this.restoreSubscriptions = opts.restoreSubscriptions !== false;
      this.maxQueueMessages = opts.maxQueueMessages || 128;
      this.maxQueueBytes = opts.maxQueueBytes || 1048576;
      this.defaultTimeoutMs = opts.defaultTimeoutMs || 10000;
      this.heartbeatIntervalMs = opts.heartbeatIntervalMs || 0;
      this.authRefresh = typeof opts.authRefresh === "function" ? opts.authRefresh : null;

      this.ws = null;
      this.seq = 0;
      this.closedExplicitly = false;
      this.reconnectAttempts = 0;
      this.pendingRPC = new Map();
      this.routes = new Map();
      this.lifecycle = { open: [], close: [], error: [], reconnect: [] };
      this.subscriptions = new Set();
      this.outboundQueue = [];
      this.outboundBytes = 0;
      this.heartbeatTimer = null;
    }

    nextId(prefix) {
      this.seq += 1;
      return (prefix || "js") + "-" + this.seq;
    }

    onLifecycle(event, fn) {
      if (this.lifecycle[event]) {
        this.lifecycle[event].push(fn);
      }
      return this;
    }

    emitLifecycle(event, arg) {
      const list = this.lifecycle[event] || [];
      for (let i = 0; i < list.length; i += 1) {
        try {
          list[i](arg);
        } catch (_) {}
      }
    }

    on(route, handler) {
      this.routes.set(route, handler);
      return this;
    }

    async connect() {
      this.closedExplicitly = false;
      let targetUrl = this.url;
      if (this.authRefresh) {
        const refreshed = await this.authRefresh();
        if (typeof refreshed === "string" && refreshed.length > 0) {
          targetUrl = refreshed;
        }
      }

      return new Promise((resolve, reject) => {
        let settled = false;
        const ws = this.protocols.length > 0
          ? new WebSocket(targetUrl, this.protocols)
          : new WebSocket(targetUrl);
        ws.binaryType = "arraybuffer";
        this.ws = ws;

        ws.onopen = () => {
          settled = true;
          this.reconnectAttempts = 0;
          this.flushQueue();
          if (this.restoreSubscriptions && this.subscriptions.size > 0) {
            for (const room of this.subscriptions) {
              this.sendRawEnvelope({ v: 1, kind: "subscribe", room: room });
            }
          }
          if (this.heartbeatIntervalMs > 0) {
            this.startHeartbeat();
          }
          this.emitLifecycle("open", ws);
          resolve(this);
        };

        ws.onmessage = (ev) => {
          this.handleMessage(ev);
        };

        ws.onerror = (err) => {
          this.emitLifecycle("error", err);
          if (!settled) {
            settled = true;
            reject(err);
          }
        };

        ws.onclose = (ev) => {
          this.stopHeartbeat();
          this.emitLifecycle("close", ev);
          if (!this.closedExplicitly && this.autoReconnect) {
            this.scheduleReconnect();
          } else {
            this.rejectAllPending(new Error("WebSocket closed (" + ev.code + ")"));
          }
        };
      });
    }

    startHeartbeat() {
      this.stopHeartbeat();
      this.heartbeatTimer = setInterval(() => {
        if (this.ws && this.ws.readyState === WebSocket.OPEN) {
          this.sendRawEnvelope({ v: 1, kind: "heartbeat", id: this.nextId("hb") });
        }
      }, this.heartbeatIntervalMs);
    }

    stopHeartbeat() {
      if (this.heartbeatTimer) {
        clearInterval(this.heartbeatTimer);
        this.heartbeatTimer = null;
      }
    }

    scheduleReconnect() {
      if (this.maxReconnectAttempts > 0 && this.reconnectAttempts >= this.maxReconnectAttempts) {
        this.rejectAllPending(new Error("Exceeded maximum reconnect attempts"));
        return;
      }
      this.reconnectAttempts += 1;
      const exp = Math.min(
        this.maxBackoffMs,
        this.minBackoffMs * Math.pow(2, this.reconnectAttempts - 1)
      );
      const jitter = exp * (Math.random() * 0.3);
      setTimeout(async () => {
        if (this.closedExplicitly) return;
        try {
          await this.connect();
          this.emitLifecycle("reconnect", this.reconnectAttempts);
        } catch (_) {}
      }, Math.floor(exp + jitter));
    }

    sendRawEnvelope(env) {
      const raw = JSON.stringify(env);
      const byteLen = typeof TextEncoder !== "undefined"
        ? new TextEncoder().encode(raw).byteLength
        : raw.length;

      if (this.ws && this.ws.readyState === WebSocket.OPEN) {
        this.ws.send(raw);
        return true;
      }
      if (this.outboundQueue.length >= this.maxQueueMessages ||
          (this.outboundBytes + byteLen) > this.maxQueueBytes) {
        throw new Error("RawGoWSClient outbound queue overflow");
      }
      this.outboundQueue.push({ raw: raw, bytes: byteLen });
      this.outboundBytes += byteLen;
      return false;
    }

    flushQueue() {
      while (this.outboundQueue.length > 0 && this.ws && this.ws.readyState === WebSocket.OPEN) {
        const item = this.outboundQueue.shift();
        this.outboundBytes -= item.bytes;
        this.ws.send(item.raw);
      }
    }

    sendEvent(route, payload, meta) {
      return this.sendRawEnvelope({
        v: 1,
        kind: "event",
        route: route,
        meta: meta || undefined,
        payload: payload
      });
    }

    call(route, payload, options) {
      const opts = options || {};
      const id = this.nextId("req");
      const timeoutMs = opts.timeoutMs || this.defaultTimeoutMs;
      const signal = opts.signal || null;

      return new Promise((resolve, reject) => {
        if (signal && signal.aborted) {
          reject(new Error("RPC aborted before send"));
          return;
        }

        const timer = setTimeout(() => {
          if (this.pendingRPC.has(id)) {
            this.pendingRPC.delete(id);
            try {
              this.sendRawEnvelope({ v: 1, kind: "cancel", id: id, route: route });
            } catch (_) {}
            reject(new Error("RPC timeout on route " + route));
          }
        }, timeoutMs);

        const onAbort = () => {
          if (this.pendingRPC.has(id)) {
            clearTimeout(timer);
            this.pendingRPC.delete(id);
            try {
              this.sendRawEnvelope({ v: 1, kind: "cancel", id: id, route: route });
            } catch (_) {}
            reject(new Error("RPC cancelled by AbortSignal"));
          }
        };

        if (signal) {
          signal.addEventListener("abort", onAbort, { once: true });
        }

        this.pendingRPC.set(id, { resolve: resolve, reject: reject, timer: timer, signal: signal, onAbort: onAbort });

        try {
          this.sendRawEnvelope({
            v: 1,
            kind: "request",
            id: id,
            route: route,
            meta: opts.meta || undefined,
            payload: payload
          });
        } catch (err) {
          clearTimeout(timer);
          this.pendingRPC.delete(id);
          reject(err);
        }
      });
    }

    subscribe(room) {
      this.subscriptions.add(room);
      const id = this.nextId("sub");
      return new Promise((resolve, reject) => {
        const timer = setTimeout(() => {
          this.pendingRPC.delete(id);
          reject(new Error("Subscribe timeout for room " + room));
        }, this.defaultTimeoutMs);
        this.pendingRPC.set(id, { resolve: resolve, reject: reject, timer: timer });
        this.sendRawEnvelope({ v: 1, kind: "subscribe", id: id, room: room });
      });
    }

    unsubscribe(room) {
      this.subscriptions.delete(room);
      const id = this.nextId("unsub");
      return new Promise((resolve, reject) => {
        const timer = setTimeout(() => {
          this.pendingRPC.delete(id);
          reject(new Error("Unsubscribe timeout for room " + room));
        }, this.defaultTimeoutMs);
        this.pendingRPC.set(id, { resolve: resolve, reject: reject, timer: timer });
        this.sendRawEnvelope({ v: 1, kind: "unsubscribe", id: id, room: room });
      });
    }

    publish(room, route, payload) {
      const id = this.nextId("pub");
      return new Promise((resolve, reject) => {
        const timer = setTimeout(() => {
          this.pendingRPC.delete(id);
          reject(new Error("Publish timeout for room " + room));
        }, this.defaultTimeoutMs);
        this.pendingRPC.set(id, { resolve: resolve, reject: reject, timer: timer });
        this.sendRawEnvelope({ v: 1, kind: "publish", id: id, room: room, route: route, payload: payload });
      });
    }

    async handleMessage(ev) {
      if (typeof ev.data !== "string") {
        return;
      }
      let env;
      try {
        env = JSON.parse(ev.data);
      } catch (_) {
        return;
      }

      if (env.kind === "response" || env.kind === "error" || env.kind === "ack") {
        const entry = this.pendingRPC.get(env.id);
        if (!entry) return;
        this.pendingRPC.delete(env.id);
        clearTimeout(entry.timer);
        if (entry.signal && entry.onAbort) {
          entry.signal.removeEventListener("abort", entry.onAbort);
        }
        if (env.kind === "error" || env.code || (env.status && env.status >= 400)) {
          const err = new Error(env.error || ("RPC failed with status " + env.status));
          err.code = env.code;
          err.status = env.status;
          entry.reject(err);
        } else {
          entry.resolve(env);
        }
        return;
      }

      if (env.kind === "request" || env.kind === "event") {
        const handler = this.routes.get(env.route);
        if (!handler) {
          if (env.kind === "request" && env.id) {
            this.sendRawEnvelope({
              v: 1,
              kind: "response",
              id: env.id,
              route: env.route,
              status: 404,
              code: "UNKNOWN_ROUTE",
              error: "unknown client route " + env.route
            });
          }
          return;
        }
        try {
          const result = await handler(env.payload, env);
          if (env.kind === "request" && env.id) {
            this.sendRawEnvelope({
              v: 1,
              kind: "response",
              id: env.id,
              route: env.route,
              status: 200,
              payload: result !== undefined ? result : { ok: true }
            });
          }
        } catch (err) {
          if (env.kind === "request" && env.id) {
            this.sendRawEnvelope({
              v: 1,
              kind: "response",
              id: env.id,
              route: env.route,
              status: 500,
              code: "INTERNAL_ERROR",
              error: err && err.message ? err.message : "client handler failed"
            });
          }
        }
      }
    }

    rejectAllPending(err) {
      for (const [, entry] of this.pendingRPC) {
        clearTimeout(entry.timer);
        entry.reject(err);
      }
      this.pendingRPC.clear();
    }

    close(code, reason) {
      this.closedExplicitly = true;
      this.stopHeartbeat();
      this.rejectAllPending(new Error("Client closed explicitly"));
      if (this.ws) {
        this.ws.close(code || 1000, reason || "client closing");
      }
    }
  }

  global.RawGoWSClient = RawGoWSClient;
  if (typeof module !== "undefined" && module.exports) {
    module.exports = { RawGoWSClient: RawGoWSClient };
  }
})(typeof globalThis !== "undefined" ? globalThis : window);
`

// BrowserClientHandler returns an http.Handler that serves the zero-dependency
// vanilla JavaScript RawGoWSClient asset.
func BrowserClientHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
		w.Header().Set("Cache-Control", "public, max-age=300")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, BrowserClientJS)
	})
}
