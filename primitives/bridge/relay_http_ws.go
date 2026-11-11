package bridge

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// HTTPRelayConfig configures full-duplex HTTP/SSE streaming and RFC 6455 WebSocket upgrade relaying.
type HTTPRelayConfig struct {
	Target              TargetEndpoint
	Policy              DestinationPolicy
	HeaderPolicy        ForwardedHeaderPolicy
	StripPathPrefix     string
	DialTimeout         time.Duration
	ResponseHeaderLimit time.Duration
	StallTimeout        time.Duration
	MaxConcurrent       int
	MaxIdleConnsPerHost int
	EventHook           func(DiagnosticEvent)
}

// DefaultHTTPRelayConfig returns production-hardened HTTP + WebSocket relay defaults for an explicit target.
func DefaultHTTPRelayConfig(target TargetEndpoint) HTTPRelayConfig {
	return HTTPRelayConfig{
		Target:              target,
		Policy:              DefaultLocalWorkerPolicy(),
		HeaderPolicy:        DefaultForwardedHeaderPolicy(),
		DialTimeout:         3 * time.Second,
		ResponseHeaderLimit: 15 * time.Second,
		StallTimeout:        30 * time.Second,
		MaxConcurrent:       512,
		MaxIdleConnsPerHost: 64,
	}
}

type prebufferedStreamConn struct {
	net.Conn
	prefix []byte
}

func (p *prebufferedStreamConn) Read(b []byte) (int, error) {
	if len(p.prefix) > 0 {
		n := copy(b, p.prefix)
		p.prefix = p.prefix[n:]
		if len(p.prefix) == 0 {
			p.prefix = nil
		}
		return n, nil
	}
	return p.Conn.Read(b)
}

func (p *prebufferedStreamConn) Unwrap() net.Conn {
	return p.Conn
}

type countingReadCloser struct {
	io.ReadCloser
	readBytes *atomic.Int64
}

func (c *countingReadCloser) Read(p []byte) (int, error) {
	n, err := c.ReadCloser.Read(p)
	if n > 0 {
		c.readBytes.Add(int64(n))
	}
	return n, err
}

// HTTPRelay forwards HTTP/1.1 requests, chunked/SSE streams, and RFC 6455 WebSocket upgrades
// to an explicit TCP, TLS, or Unix domain socket backend while enforcing DestinationPolicy,
// sanitizing forwarded headers, preserving buffered post-upgrade frames, and never silently
// replaying requests that fail after dispatch.
type HTTPRelay struct {
	cfg       HTTPRelayConfig
	transport *http.Transport
	metrics   BridgeMetrics
	sem       chan struct{}
	corrSeq   atomic.Uint64

	wsMu     sync.Mutex
	wsActive map[uint64]activePair
	wsWG     sync.WaitGroup
	closed   atomic.Bool
}

// NewHTTPRelay validates cfg and builds a dedicated http.Transport bound strictly to cfg.Target.
func NewHTTPRelay(cfg HTTPRelayConfig) (*HTTPRelay, error) {
	if strings.TrimSpace(cfg.Target.Network) == "" {
		cfg.Target.Network = "tcp"
	}
	if err := cfg.Policy.ValidateTarget(context.Background(), cfg.Target); err != nil {
		return nil, err
	}
	if cfg.DialTimeout <= 0 {
		cfg.DialTimeout = 3 * time.Second
	}
	if cfg.ResponseHeaderLimit <= 0 {
		cfg.ResponseHeaderLimit = 15 * time.Second
	}
	if cfg.MaxIdleConnsPerHost <= 0 {
		cfg.MaxIdleConnsPerHost = 64
	}

	tr := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			// Always dial the configured TargetEndpoint, ignoring request Host/URL tampering!
			return DialValidatedStream(ctx, cfg.Target, cfg.Policy, cfg.DialTimeout)
		},
		DialTLSContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return DialValidatedStream(ctx, cfg.Target, cfg.Policy, cfg.DialTimeout)
		},
		MaxIdleConns:          cfg.MaxIdleConnsPerHost * 2,
		MaxIdleConnsPerHost:   cfg.MaxIdleConnsPerHost,
		IdleConnTimeout:       60 * time.Second,
		ResponseHeaderTimeout: cfg.ResponseHeaderLimit,
		DisableCompression:    true, // preserve transparent end-to-end encoding & SSE chunk flushing
	}

	var sem chan struct{}
	if cfg.MaxConcurrent > 0 {
		sem = make(chan struct{}, cfg.MaxConcurrent)
	}

	return &HTTPRelay{
		cfg:       cfg,
		transport: tr,
		sem:       sem,
		wsActive:  make(map[uint64]activePair),
	}, nil
}

// Metrics returns the atomic telemetry counters for this HTTP/WS relay.
func (r *HTTPRelay) Metrics() *BridgeMetrics {
	return &r.metrics
}

// ServeHTTP implements net/http.Handler directly so HTTPRelay mounts seamlessly onto
// rawgo-unified, mvc, or standard net/http routers.
func (r *HTTPRelay) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	if r.closed.Load() {
		r.writeErrorResponse(w, http.StatusServiceUnavailable, &BridgeError{
			Category: CategoryUpstreamUnavailable,
			Code:     "RELAY_SHUTTING_DOWN",
			Stage:    StageBeforeWrite,
			Target:   r.cfg.Target.String(),
			Message:  "bridge HTTP relay is shutting down",
		})
		return
	}

	if r.sem != nil {
		select {
		case r.sem <- struct{}{}:
			defer func() { <-r.sem }()
		default:
			bErr := &BridgeError{
				Category: CategoryLocalOverload,
				Code:     "HTTP_RELAY_OVERLOADED",
				Stage:    StageBeforeWrite,
				Target:   r.cfg.Target.String(),
				Message:  "HTTPRelay MaxConcurrent limit reached",
			}
			r.metrics.recordError(bErr)
			r.writeErrorResponse(w, http.StatusServiceUnavailable, bErr)
			return
		}
	}

	corrID := r.corrSeq.Add(1)
	r.metrics.RequestsStarted.Add(1)
	r.metrics.ActiveInFlight.Add(1)
	defer r.metrics.ActiveInFlight.Add(-1)

	if isWebSocketUpgradeRequest(req) {
		if !r.cfg.HeaderPolicy.AllowWebSocketUpgrade {
			bErr := &BridgeError{
				Category:      CategoryPolicyRejected,
				Code:          "WEBSOCKET_UPGRADE_DISABLED",
				Stage:         StageBeforeWrite,
				Target:        r.cfg.Target.String(),
				CorrelationID: corrID,
				Message:       "WebSocket upgrades are disabled on this bridge route",
			}
			r.metrics.recordError(bErr)
			r.writeErrorResponse(w, http.StatusForbidden, bErr)
			return
		}
		r.serveWebSocketUpgrade(w, req, corrID)
		return
	}

	r.serveHTTPStream(w, req, corrID)
}

func isWebSocketUpgradeRequest(r *http.Request) bool {
	if r.Method != http.MethodGet {
		return false
	}
	hasUpgradeConn := false
	for _, v := range r.Header.Values("Connection") {
		for _, tok := range strings.Split(v, ",") {
			if strings.EqualFold(strings.TrimSpace(tok), "upgrade") {
				hasUpgradeConn = true
				break
			}
		}
	}
	return hasUpgradeConn && strings.EqualFold(strings.TrimSpace(r.Header.Get("Upgrade")), "websocket")
}

func (r *HTTPRelay) rewritePath(inPath string) string {
	p := inPath
	if r.cfg.StripPathPrefix != "" && strings.HasPrefix(p, r.cfg.StripPathPrefix) {
		p = strings.TrimPrefix(p, r.cfg.StripPathPrefix)
		if !strings.HasPrefix(p, "/") {
			p = "/" + p
		}
	}
	if p == "" {
		p = "/"
	}
	return p
}

func (r *HTTPRelay) upstreamHostHeader(inHost string) string {
	if r.cfg.Target.Network == "unix" {
		if inHost != "" {
			return inHost
		}
		return "localhost"
	}
	return r.cfg.Target.Address
}

func (r *HTTPRelay) serveHTTPStream(w http.ResponseWriter, req *http.Request, corrID uint64) {
	start := time.Now()
	ctx := req.Context()

	var bodyBytesSent atomic.Int64
	var dispatchedHeader atomic.Bool

	scheme := "http"
	if r.cfg.Target.TLSConfig != nil {
		scheme = "https"
	}

	outReq := req.Clone(ctx)
	outReq.RequestURI = ""
	outReq.URL.Scheme = scheme
	outReq.URL.Host = r.upstreamHostHeader(req.Host)
	outReq.URL.Path = r.rewritePath(req.URL.Path)
	outReq.URL.RawPath = ""
	outReq.Host = outReq.URL.Host
	outReq.Close = false

	// Prevent stdlib http.Transport from ever retrying requests automatically!
	// Even GET/HEAD or body-bearing requests are strictly single-attempt inside HTTPRelay.
	outReq.GetBody = nil

	if req.Body != nil && req.Body != http.NoBody {
		outReq.Body = &countingReadCloser{
			ReadCloser: req.Body,
			readBytes:  &bodyBytesSent,
		}
	}

	outReq.Header = SanitizeForwardedHeaders(
		req.Header,
		req.RemoteAddr,
		req.Host,
		req.TLS != nil,
		false,
		r.cfg.HeaderPolicy,
	)
	if outReq.Header.Get("X-Rawgo-Correlation-Id") == "" {
		outReq.Header.Set("X-Rawgo-Correlation-Id", strconv.FormatUint(corrID, 10))
	}
	if dl, ok := ctx.Deadline(); ok {
		remMs := time.Until(dl).Milliseconds()
		if remMs < 1 {
			remMs = 1
		}
		outReq.Header.Set("X-Rawgo-Deadline-Ms", strconv.FormatInt(remMs, 10))
	}

	// Detect whether we wrote bytes over the wire by marking dispatchedHeader true for non-idempotent
	// methods or once any request body bytes are read by the transport.
	isIdempotent := req.Method == http.MethodGet || req.Method == http.MethodHead || req.Method == http.MethodOptions
	if !isIdempotent {
		dispatchedHeader.Store(true)
	}

	resp, err := r.transport.RoundTrip(outReq)
	r.metrics.BytesDownstreamToUp.Add(uint64(bodyBytesSent.Load()))
	if err != nil {
		var existingBE *BridgeError
		if errors.As(err, &existingBE) && existingBE.Stage == StageBeforeWrite {
			r.metrics.recordError(existingBE)
			status := http.StatusBadGateway
			if existingBE.Category == CategoryPolicyRejected {
				status = http.StatusForbidden
			} else if existingBE.Category == CategoryTimeout {
				status = http.StatusGatewayTimeout
			} else if existingBE.Category == CategoryDownstreamCancelled {
				return
			}
			r.writeErrorResponse(w, status, existingBE)
			return
		}

		if ctx.Err() != nil {
			cat := CategoryDownstreamCancelled
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				cat = CategoryTimeout
			}
			bErr := &BridgeError{
				Category:      cat,
				Code:          "HTTP_DOWNSTREAM_CONTEXT_ENDED",
				Stage:         StageDispatchedUncertain,
				Uncertain:     bodyBytesSent.Load() > 0 || dispatchedHeader.Load(),
				Target:        r.cfg.Target.String(),
				CorrelationID: corrID,
				Message:       "request context cancelled or timed out before upstream response",
				Cause:         ctx.Err(),
			}
			r.metrics.recordError(bErr)
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				r.writeErrorResponse(w, http.StatusGatewayTimeout, bErr)
			}
			return
		}

		// RoundTrip failed after dial! If non-idempotent or body bytes were sent, outcome is UNCERTAIN
		// and we NEVER replay the request.
		uncertain := bodyBytesSent.Load() > 0 || dispatchedHeader.Load()
		stage := StageBeforeWrite
		cat := CategoryUpstreamProtocolError
		if uncertain {
			stage = StageDispatchedUncertain
			cat = CategoryUncertainOutcome
		}
		bErr := &BridgeError{
			Category:      cat,
			Code:          "HTTP_UPSTREAM_ROUNDTRIP_FAILED",
			Stage:         stage,
			Uncertain:     uncertain,
			Target:        r.cfg.Target.String(),
			CorrelationID: corrID,
			Message:       "upstream disconnected before sending HTTP response headers; request was not replayed",
			Cause:         err,
		}
		r.metrics.recordError(bErr)
		r.emit(DiagnosticEvent{
			Timestamp:     time.Now(),
			Transport:     "http",
			Target:        r.cfg.Target.String(),
			CorrelationID: corrID,
			Category:      bErr.Category,
			Stage:         bErr.Stage,
			Uncertain:     bErr.Uncertain,
			Duration:      time.Since(start),
			BytesIn:       bodyBytesSent.Load(),
			Message:       bErr.Message,
		})
		r.writeErrorResponse(w, http.StatusBadGateway, bErr)
		return
	}
	defer func() { _ = resp.Body.Close() }()

	SanitizeUpstreamResponseHeaders(w.Header(), resp.Header, false, r.cfg.HeaderPolicy.StripUpstreamResponseHeaders)
	w.Header().Set("X-Rawgo-Bridge-Correlation-Id", strconv.FormatUint(corrID, 10))
	w.WriteHeader(resp.StatusCode)

	rc := http.NewResponseController(w)
	_ = rc.Flush()

	bp := relayCopyPool.Get().(*[]byte)
	defer relayCopyPool.Put(bp)
	buf := *bp

	var outBytes int64
	for {
		if r.cfg.StallTimeout > 0 {
			_ = rc.SetWriteDeadline(time.Now().Add(r.cfg.StallTimeout))
		}
		n, readErr := resp.Body.Read(buf)
		if n > 0 {
			wn, writeErr := w.Write(buf[:n])
			outBytes += int64(wn)
			_ = rc.Flush()
			if writeErr != nil {
				r.metrics.BytesUpstreamToDown.Add(uint64(outBytes))
				return
			}
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				break
			}
			// Mid-stream abort after headers were committed.
			r.metrics.BytesUpstreamToDown.Add(uint64(outBytes))
			bErr := &BridgeError{
				Category:      CategoryUncertainOutcome,
				Code:          "HTTP_STREAM_INTERRUPTED",
				Stage:         StageDispatchedUncertain,
				Uncertain:     true,
				Target:        r.cfg.Target.String(),
				CorrelationID: corrID,
				Message:       "upstream HTTP stream terminated mid-body",
				Cause:         readErr,
			}
			r.metrics.recordError(bErr)
			return
		}
	}

	r.metrics.BytesUpstreamToDown.Add(uint64(outBytes))
	r.metrics.RequestsCompleted.Add(1)
}

func (r *HTTPRelay) serveWebSocketUpgrade(w http.ResponseWriter, req *http.Request, corrID uint64) {
	ctx := req.Context()
	upstreamConn, dialErr := DialValidatedStream(ctx, r.cfg.Target, r.cfg.Policy, r.cfg.DialTimeout)
	if dialErr != nil {
		r.metrics.recordError(dialErr)
		status := http.StatusBadGateway
		if CategoryOf(dialErr) == CategoryPolicyRejected {
			status = http.StatusForbidden
		}
		r.writeErrorResponse(w, status, dialErr)
		return
	}

	upClosed := false
	closeUp := func() {
		if !upClosed {
			upClosed = true
			_ = upstreamConn.Close()
		}
	}
	defer closeUp()

	// Build sanitized HTTP/1.1 WebSocket Upgrade request for upstream.
	sanitized := SanitizeForwardedHeaders(
		req.Header,
		req.RemoteAddr,
		req.Host,
		req.TLS != nil,
		true,
		r.cfg.HeaderPolicy,
	)
	sanitized.Set("X-Rawgo-Correlation-Id", strconv.FormatUint(corrID, 10))

	targetURI := r.rewritePath(req.URL.Path)
	if req.URL.RawQuery != "" {
		targetURI += "?" + req.URL.RawQuery
	}

	var handshakeBuf bytes.Buffer
	fmt.Fprintf(&handshakeBuf, "GET %s HTTP/1.1\r\n", targetURI)
	fmt.Fprintf(&handshakeBuf, "Host: %s\r\n", r.upstreamHostHeader(req.Host))
	_ = sanitized.Write(&handshakeBuf)
	handshakeBuf.WriteString("\r\n")

	_ = upstreamConn.SetDeadline(time.Now().Add(r.cfg.DialTimeout))
	if _, wErr := upstreamConn.Write(handshakeBuf.Bytes()); wErr != nil {
		bErr := &BridgeError{
			Category:      CategoryUpstreamProtocolError,
			Code:          "WS_UPSTREAM_WRITE_FAILED",
			Stage:         StageDispatchedUncertain,
			Uncertain:     true,
			Target:        r.cfg.Target.String(),
			CorrelationID: corrID,
			Message:       "failed writing WebSocket upgrade handshake to upstream",
			Cause:         wErr,
		}
		r.metrics.recordError(bErr)
		r.writeErrorResponse(w, http.StatusBadGateway, bErr)
		return
	}

	upReader := bufio.NewReaderSize(upstreamConn, 8192)
	upResp, rErr := http.ReadResponse(upReader, req)
	_ = upstreamConn.SetDeadline(time.Time{})
	if rErr != nil {
		bErr := &BridgeError{
			Category:      CategoryUpstreamProtocolError,
			Code:          "WS_UPSTREAM_HANDSHAKE_EOF",
			Stage:         StageDispatchedUncertain,
			Uncertain:     true,
			Target:        r.cfg.Target.String(),
			CorrelationID: corrID,
			Message:       "failed reading upstream WebSocket handshake response",
			Cause:         rErr,
		}
		r.metrics.recordError(bErr)
		r.writeErrorResponse(w, http.StatusBadGateway, bErr)
		return
	}

	// If upstream rejected the WebSocket upgrade (e.g. 401/403/404), relay that HTTP rejection cleanly!
	if upResp.StatusCode != http.StatusSwitchingProtocols {
		defer func() { _ = upResp.Body.Close() }()
		SanitizeUpstreamResponseHeaders(w.Header(), upResp.Header, false, r.cfg.HeaderPolicy.StripUpstreamResponseHeaders)
		w.WriteHeader(upResp.StatusCode)
		_, _ = io.Copy(w, io.LimitReader(upResp.Body, 64*1024))
		return
	}

	// Hijack downstream HTTP connection and preserve ANY buffered client post-upgrade WS frames!
	rc := http.NewResponseController(w)
	downConn, downRW, hijackErr := rc.Hijack()
	if hijackErr != nil {
		bErr := &BridgeError{
			Category:      CategoryUpstreamProtocolError,
			Code:          "WS_DOWNSTREAM_HIJACK_FAILED",
			Stage:         StageBeforeWrite,
			Target:        r.cfg.Target.String(),
			CorrelationID: corrID,
			Message:       "downstream HTTP ResponseWriter does not support WebSocket Hijack",
			Cause:         hijackErr,
		}
		r.metrics.recordError(bErr)
		r.writeErrorResponse(w, http.StatusInternalServerError, bErr)
		return
	}
	defer func() { _ = downConn.Close() }()

	// Write 101 Switching Protocols response back to downstream client.
	respHdr := make(http.Header)
	SanitizeUpstreamResponseHeaders(respHdr, upResp.Header, true, r.cfg.HeaderPolicy.StripUpstreamResponseHeaders)
	var downRespBuf bytes.Buffer
	statusText := upResp.Status
	if statusText == "" {
		statusText = "101 Switching Protocols"
	}
	fmt.Fprintf(&downRespBuf, "HTTP/1.1 %s\r\n", statusText)
	_ = respHdr.Write(&downRespBuf)
	downRespBuf.WriteString("\r\n")

	if _, err := downConn.Write(downRespBuf.Bytes()); err != nil {
		return
	}

	// Extract buffered post-upgrade frames from both downstream (client pipelined frames)
	// and upstream (server immediate frames sent right after 101)!
	var downBuffered []byte
	if downRW != nil && downRW.Reader != nil && downRW.Reader.Buffered() > 0 {
		downBuffered = make([]byte, downRW.Reader.Buffered())
		_, _ = io.ReadFull(downRW.Reader, downBuffered)
	}
	var upBuffered []byte
	if upReader.Buffered() > 0 {
		upBuffered = make([]byte, upReader.Buffered())
		_, _ = io.ReadFull(upReader, upBuffered)
	}

	wrappedDown := &prebufferedStreamConn{Conn: downConn, prefix: downBuffered}
	wrappedUp := &prebufferedStreamConn{Conn: upstreamConn, prefix: upBuffered}

	r.metrics.WebSocketUpgrades.Add(1)
	r.wsMu.Lock()
	if r.closed.Load() {
		r.wsMu.Unlock()
		return
	}
	r.wsActive[corrID] = activePair{down: downConn, up: upstreamConn}
	r.wsWG.Add(1)
	r.wsMu.Unlock()

	defer func() {
		r.wsMu.Lock()
		delete(r.wsActive, corrID)
		r.wsMu.Unlock()
		r.wsWG.Done()
	}()

	bytesIn, bytesOut, _ := relayBidirectionalStream(ctx, wrappedDown, wrappedUp, r.cfg.StallTimeout, r.cfg.Target.String())
	r.metrics.BytesDownstreamToUp.Add(uint64(bytesIn))
	r.metrics.BytesUpstreamToDown.Add(uint64(bytesOut))
	r.metrics.RequestsCompleted.Add(1)
}

func (r *HTTPRelay) writeErrorResponse(w http.ResponseWriter, statusCode int, err error) {
	cat := CategoryOf(err)
	unc := IsUncertainOutcome(err)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Rawgo-Bridge-Category", string(cat))
	w.Header().Set("X-Rawgo-Bridge-Uncertain", strconv.FormatBool(unc))
	w.WriteHeader(statusCode)
	_, _ = fmt.Fprintf(w, `{"ok":false,"category":%q,"uncertain":%v,"error":%q}`, cat, unc, err.Error())
}

// Shutdown closes idle pooled HTTP connections and drains hijacked WebSocket relay streams within ctx.
func (r *HTTPRelay) Shutdown(ctx context.Context) error {
	r.closed.Store(true)
	r.transport.CloseIdleConnections()
	if ctx == nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
	}
	done := make(chan struct{})
	go func() {
		r.wsWG.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		r.wsMu.Lock()
		for _, pair := range r.wsActive {
			_ = pair.down.Close()
			_ = pair.up.Close()
		}
		r.wsMu.Unlock()
		r.wsWG.Wait()
		return ctx.Err()
	}
}

func (r *HTTPRelay) emit(ev DiagnosticEvent) {
	if r.cfg.EventHook != nil {
		r.cfg.EventHook(ev)
	}
}
