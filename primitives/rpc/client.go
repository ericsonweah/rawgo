package rpc

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// ClientConfig configures a RawGo-RPC Client.
type ClientConfig struct {
	Endpoint               string // e.g. "127.0.0.1:9000", "tcp://...", "tls://...", "unix:///tmp/rpc.sock", "http://...", "https://..."
	Network                string // Default "tcp" for frame transport
	TransportMode          string // "frame" (default for host:port), "http" (for http:// or https://), or "inproc"
	HTTPBasePath           string // Default "/rpc" when using HTTP transport
	HTTPClient             *http.Client
	HTTPTransport          http.RoundTripper
	Dialer                 func(ctx context.Context, network, addr string) (net.Conn, error)
	TLSConfig              *tls.Config
	ProductionMode         bool
	AllowInsecurePlaintext bool
	DefaultVersion         string // Default "v1"
	DefaultCodec           string // Default "json"
	DefaultTimeout         time.Duration
	Limits                 Limits
	RetryPolicy            RetryPolicy
	Codecs                 *CodecRegistry
	Interceptors           []UnaryClientInterceptor
	Hooks                  Hooks
	Metrics                *MetricsCollector
	InProcessServer        *Server
}

// DefaultClientConfig returns a production-ready ClientConfig with automatic retries disabled by default.
func DefaultClientConfig(endpoint string) ClientConfig {
	return ClientConfig{
		Endpoint:               endpoint,
		Network:                "tcp",
		HTTPBasePath:           "/rpc",
		AllowInsecurePlaintext: true,
		DefaultVersion:         "v1",
		DefaultCodec:           "json",
		DefaultTimeout:         10 * time.Second,
		Limits:                 DefaultLimits(),
		RetryPolicy:            DisabledRetryPolicy(),
	}
}

// CallOptions customizes an individual outbound RPC invocation.
type CallOptions struct {
	Version        string
	CodecName      string
	Timeout        time.Duration
	Idempotent     bool
	IdempotencyKey string
	CompressGzip   bool
	AckRequested   bool
	Metadata       Metadata
	RetryPolicy    *RetryPolicy
}

type pendingCall struct {
	callID     uint64
	service    string
	method     string
	version    string
	doneCh     chan struct{}
	ackedCh    chan struct{}
	ackOnce    sync.Once
	finishOnce sync.Once
	frame      WireFrame
	err        error
}

func (pc *pendingCall) markAcked() {
	if pc.ackedCh == nil {
		return
	}
	pc.ackOnce.Do(func() {
		close(pc.ackedCh)
	})
}

func (pc *pendingCall) resolve(f WireFrame, err error) bool {
	resolved := false
	pc.finishOnce.Do(func() {
		pc.frame = f
		pc.err = err
		close(pc.doneCh)
		resolved = true
	})
	return resolved
}

type clientConn struct {
	client       *Client
	rawConn      net.Conn
	writeMu      sync.Mutex
	queuedBytes  atomic.Int64
	tainted      atomic.Bool
	draining     atomic.Bool
	closed       atomic.Bool
	activeCalls  atomic.Int64

	pendingMu    sync.Mutex
	pending      map[uint64]*pendingCall
}

func (cc *clientConn) registerPending(pc *pendingCall) error {
	cc.pendingMu.Lock()
	defer cc.pendingMu.Unlock()
	if cc.closed.Load() || cc.tainted.Load() || cc.draining.Load() {
		return ErrUnavailable
	}
	if len(cc.pending) >= cc.client.limits.MaxConcurrentCallsPerConn {
		return ErrResourceExhausted
	}
	cc.pending[pc.callID] = pc
	cc.activeCalls.Add(1)
	return nil
}

func (cc *clientConn) removePending(callID uint64) bool {
	cc.pendingMu.Lock()
	_, existed := cc.pending[callID]
	if existed {
		delete(cc.pending, callID)
		cc.activeCalls.Add(-1)
	}
	cc.pendingMu.Unlock()
	return existed
}

func (cc *clientConn) writeFrame(f WireFrame) (bytesWritten int, err error) {
	if cc.closed.Load() || cc.tainted.Load() {
		return 0, ErrUnavailable
	}
	raw, pooledPtr, err := encodeWireFramePooled(f, cc.client.limits, cc.client.limits.MaxRequestBytes)
	if err != nil {
		return 0, err
	}
	defer releaseWireFrameBuf(pooledPtr)
	frameLen := int64(len(raw))
	if cc.queuedBytes.Add(frameLen) > int64(cc.client.limits.MaxQueuedWriteBytes) {
		cc.queuedBytes.Add(-frameLen)
		return 0, &RPCError{
			Code:          CodeResourceExhausted,
			Message:       "client connection write queue full",
			Outcome:       OutcomeNotDispatched,
			RetryableHint: true,
			Cause:         ErrResourceExhausted,
		}
	}
	defer cc.queuedBytes.Add(-frameLen)

	cc.writeMu.Lock()
	defer cc.writeMu.Unlock()
	if cc.closed.Load() || cc.tainted.Load() {
		return 0, ErrUnavailable
	}
	if cc.client.limits.WriteTimeout > 0 {
		_ = cc.rawConn.SetWriteDeadline(time.Now().Add(cc.client.limits.WriteTimeout))
	}
	n, werr := cc.rawConn.Write(raw)
	if werr != nil || n != len(raw) {
		cc.tainted.Store(true)
		cc.client.metrics.corruptedConnsEvicted.Add(1)
		_ = cc.closeWithErr(werr)
		if werr != nil {
			return n, werr
		}
		return n, io.ErrShortWrite
	}
	cc.client.metrics.bytesSent.Add(uint64(n))
	return n, nil
}

func (cc *clientConn) readLoop() {
	br := acquireWireBufioReader(cc.rawConn)
	defer releaseWireBufioReader(br)
	for {
		if cc.closed.Load() {
			return
		}
		frame, err := ReadWireFrame(br, cc.client.limits, cc.client.limits.MaxResponseBytes)
		if err != nil {
			if !errors.Is(err, io.EOF) && !errors.Is(err, net.ErrClosed) {
				cc.client.metrics.protocolErrors.Add(1)
				cc.tainted.Store(true)
				cc.client.metrics.corruptedConnsEvicted.Add(1)
			}
			_ = cc.closeWithErr(err)
			return
		}
		cc.client.metrics.bytesReceived.Add(uint64(RPCHeaderSize + len(frame.Payload)))

		switch frame.FrameType {
		case FrameAck:
			cc.pendingMu.Lock()
			pc, ok := cc.pending[frame.CallID]
			cc.pendingMu.Unlock()
			if ok {
				pc.markAcked()
			} else {
				cc.client.metrics.lateResponsesDiscarded.Add(1)
			}

		case FrameResponse:
			cc.pendingMu.Lock()
			pc, ok := cc.pending[frame.CallID]
			if ok {
				delete(cc.pending, frame.CallID)
				cc.activeCalls.Add(-1)
			}
			cc.pendingMu.Unlock()
			if !ok {
				// Late, duplicate, or already-canceled CallID: discard safely!
				cc.client.metrics.lateResponsesDiscarded.Add(1)
				continue
			}
			if !pc.resolve(frame, nil) {
				cc.client.metrics.lateResponsesDiscarded.Add(1)
			}

		case FrameGoAway:
			cc.draining.Store(true)
			lastServerCallID := frame.CallID
			cc.pendingMu.Lock()
			var unaccepted []*pendingCall
			for cid, pc := range cc.pending {
				if lastServerCallID > 0 && cid > lastServerCallID {
					unaccepted = append(unaccepted, pc)
					delete(cc.pending, cid)
					cc.activeCalls.Add(-1)
				}
			}
			cc.pendingMu.Unlock()
			for _, pc := range unaccepted {
				pc.resolve(WireFrame{}, &RPCError{
					Code:          CodeUnavailable,
					Message:       "server sent GOAWAY before accepting call",
					Service:       pc.service,
					Method:        pc.method,
					Version:       pc.version,
					CallID:        pc.callID,
					Outcome:       OutcomeNotDispatched,
					RetryableHint: true,
					Cause:         ErrServerDraining,
				})
			}

		case FramePing:
			_, _ = cc.writeFrame(WireFrame{
				WireVersion: WireVersion1,
				FrameType:   FramePong,
				CallID:      frame.CallID,
				Payload:     frame.Payload,
			})

		case FramePong:
			// Keepalive pong received

		default:
			cc.client.metrics.protocolErrors.Add(1)
			cc.tainted.Store(true)
			_ = cc.closeWithErr(&RPCError{
				Code:    CodeProtocolError,
				Message: fmt.Sprintf("unexpected frame type %s on client", frame.FrameType.String()),
				Cause:   ErrProtocolError,
			})
			return
		}
	}
}

func (cc *clientConn) closeWithErr(cause error) error {
	if !cc.closed.CompareAndSwap(false, true) {
		return nil
	}
	cc.client.metrics.activeConns.Add(-1)
	_ = cc.rawConn.Close()

	cc.pendingMu.Lock()
	waiters := make([]*pendingCall, 0, len(cc.pending))
	for _, pc := range cc.pending {
		waiters = append(waiters, pc)
	}
	cc.pending = make(map[uint64]*pendingCall)
	cc.activeCalls.Store(0)
	cc.pendingMu.Unlock()

	for _, pc := range waiters {
		var re *RPCError
		if errors.As(cause, &re) {
			cp := *re
			cp.Service = pc.service
			cp.Method = pc.method
			cp.Version = pc.version
			cp.CallID = pc.callID
			if cp.Outcome == "" {
				cp.Outcome = OutcomeUncertain
			}
			pc.resolve(WireFrame{}, &cp)
			continue
		}
		msg := "connection closed while waiting for RPC response"
		if cause != nil && !errors.Is(cause, io.EOF) {
			msg += ": " + cause.Error()
		}
		pc.resolve(WireFrame{}, &RPCError{
			Code:          CodeUnavailable,
			Message:       msg,
			Service:       pc.service,
			Method:        pc.method,
			Version:       pc.version,
			CallID:        pc.callID,
			Outcome:       OutcomeUncertain,
			RetryableHint: true,
			Cause:         ErrUncertainOutcome,
		})
	}
	return nil
}

// Client is a concurrent-safe RawGo-RPC client supporting connection pooling,
// multiplexing, HTTP/1.1 & HTTP/2, in-process invocation, interceptors, and safe retries.
type Client struct {
	cfg               ClientConfig
	limits            Limits
	transportMode     string // "frame", "http", "inproc"
	dialNetwork       string
	dialAddr          string
	httpEndpoint      string
	httpClient        *http.Client
	ownsHTTPTransport bool
	httpTransport     *http.Transport
	codecs            *CodecRegistry
	chain             UnaryClientInterceptor
	metrics           *MetricsCollector
	nextCallID        atomic.Uint64
	corrPrefix        string
	corrSeq           atomic.Uint64
	pendingSem        chan struct{}

	poolMu            sync.Mutex
	conns             []*clientConn
	rrIdx             uint64
	closed            atomic.Bool
}

// NewClient constructs a new RawGo-RPC Client without opening any network connections eagerly.
func NewClient(cfg ClientConfig) (*Client, error) {
	lim := cfg.Limits.normalized()
	if strings.TrimSpace(cfg.DefaultVersion) == "" {
		cfg.DefaultVersion = "v1"
	}
	if strings.TrimSpace(cfg.DefaultCodec) == "" {
		cfg.DefaultCodec = "json"
	}
	if cfg.DefaultTimeout <= 0 {
		cfg.DefaultTimeout = 10 * time.Second
	}
	basePath := strings.TrimSpace(cfg.HTTPBasePath)
	if basePath == "" {
		basePath = "/rpc"
	}
	if !strings.HasPrefix(basePath, "/") {
		basePath = "/" + basePath
	}
	cfg.HTTPBasePath = strings.TrimRight(basePath, "/")

	mode := strings.ToLower(strings.TrimSpace(cfg.TransportMode))
	ep := strings.TrimSpace(cfg.Endpoint)
	dialNet := strings.TrimSpace(cfg.Network)
	if dialNet == "" {
		dialNet = "tcp"
	}
	dialAddr := ep
	httpEP := ""

	if cfg.InProcessServer != nil || mode == "inproc" {
		mode = "inproc"
		if cfg.InProcessServer == nil {
			return nil, errors.New("rpc: InProcessServer is required when TransportMode is \"inproc\"")
		}
	} else if strings.HasPrefix(ep, "http://") || strings.HasPrefix(ep, "https://") || mode == "http" {
		mode = "http"
		if !strings.HasPrefix(ep, "http://") && !strings.HasPrefix(ep, "https://") {
			scheme := "http://"
			if cfg.TLSConfig != nil {
				scheme = "https://"
			}
			httpEP = scheme + ep
		} else {
			httpEP = strings.TrimRight(ep, "/")
		}
		if cfg.ProductionMode && !cfg.AllowInsecurePlaintext && strings.HasPrefix(httpEP, "http://") {
			return nil, ErrInsecureTransportDisallowed
		}
	} else {
		mode = "frame"
		switch {
		case strings.HasPrefix(ep, "tcp://"):
			dialNet = "tcp"
			dialAddr = strings.TrimPrefix(ep, "tcp://")
		case strings.HasPrefix(ep, "tls://"):
			dialNet = "tcp"
			dialAddr = strings.TrimPrefix(ep, "tls://")
		case strings.HasPrefix(ep, "unix://"):
			dialNet = "unix"
			dialAddr = strings.TrimPrefix(ep, "unix://")
		}
		if dialAddr == "" && cfg.Dialer == nil {
			return nil, errors.New("rpc: ClientConfig.Endpoint is required")
		}
		if cfg.ProductionMode && !cfg.AllowInsecurePlaintext && cfg.TLSConfig == nil && dialNet != "unix" {
			return nil, ErrInsecureTransportDisallowed
		}
	}

	codecs := cfg.Codecs
	if codecs == nil {
		codecs = NewCodecRegistry()
	}
	metrics := cfg.Metrics
	if metrics == nil {
		metrics = NewMetricsCollector(256)
	}

	var hc *http.Client
	var ownedTr *http.Transport
	ownsHTTP := false
	if mode == "http" {
		if cfg.HTTPClient != nil {
			hc = cfg.HTTPClient
			ownsHTTP = false
		} else if cfg.HTTPTransport != nil {
			hc = &http.Client{Transport: cfg.HTTPTransport}
			ownsHTTP = false
		} else {
			tr := &http.Transport{
				Proxy: http.ProxyFromEnvironment,
				DialContext: (&net.Dialer{
					Timeout:   lim.HandshakeTimeout,
					KeepAlive: 30 * time.Second,
				}).DialContext,
				ForceAttemptHTTP2:     true,
				MaxIdleConns:          lim.MaxConnsPerEndpoint * 4,
				MaxIdleConnsPerHost:   lim.MaxConnsPerEndpoint,
				IdleConnTimeout:       lim.IdleTimeout,
				TLSHandshakeTimeout:   lim.HandshakeTimeout,
				ExpectContinueTimeout: 1 * time.Second,
			}
			if cfg.TLSConfig != nil {
				tr.TLSClientConfig = cfg.TLSConfig.Clone()
			}
			ownedTr = tr
			hc = &http.Client{Transport: tr}
			ownsHTTP = true
		}
	}

	var prefixBytes [6]byte
	_, _ = rand.Read(prefixBytes[:])

	return &Client{
		cfg:               cfg,
		limits:            lim,
		transportMode:     mode,
		dialNetwork:       dialNet,
		dialAddr:          dialAddr,
		httpEndpoint:      httpEP,
		httpClient:        hc,
		ownsHTTPTransport: ownsHTTP,
		httpTransport:     ownedTr,
		codecs:            codecs,
		chain:             ChainUnaryClientInterceptors(cfg.Interceptors...),
		metrics:           metrics,
		corrPrefix:        hex.EncodeToString(prefixBytes[:]) + "-",
		pendingSem:        make(chan struct{}, lim.MaxPendingClientCalls),
	}, nil
}

// NewInProcessClient creates a Client bound directly to srv in-process.
func NewInProcessClient(srv *Server, opts ...func(*ClientConfig)) (*Client, error) {
	cfg := DefaultClientConfig("inproc")
	cfg.TransportMode = "inproc"
	cfg.InProcessServer = srv
	for _, fn := range opts {
		if fn != nil {
			fn(&cfg)
		}
	}
	return NewClient(cfg)
}

// Metrics returns the Client's MetricsCollector.
func (c *Client) Metrics() *MetricsCollector { return c.metrics }

// Codecs returns the Client's CodecRegistry.
func (c *Client) Codecs() *CodecRegistry { return c.codecs }

// CallTyped invokes a strongly-typed unary RPC method and unmarshals the response into Resp.
func CallTyped[Req any, Resp any](ctx context.Context, c *Client, service, method string, req Req, opts ...CallOptions) (Resp, error) {
	var zero Resp
	var opt CallOptions
	if len(opts) > 0 {
		opt = opts[0]
	}
	inResp, err := c.Invoke(ctx, service, method, req, opt)
	if err != nil {
		return zero, err
	}
	if inResp == nil || len(inResp.RawPayload) == 0 {
		return zero, nil
	}
	codecName := opt.CodecName
	if codecName == "" {
		codecName = c.cfg.DefaultCodec
	}
	codec, ok := c.codecs.ByName(codecName)
	if !ok {
		codec, _ = c.codecs.ByID(CodecIDJSON)
	}
	var out Resp
	if err := codec.Unmarshal(inResp.RawPayload, &out); err != nil {
		return zero, &RPCError{
			Code:              CodeProtocolError,
			Message:           fmt.Sprintf("failed decoding %s response: %v", codec.Name(), err),
			Service:           service,
			Method:            method,
			Version:           inResp.NegotiatedVersion,
			CallID:            inResp.CallID,
			CorrelationID:     inResp.Metadata[MetaKeyCorrelationID],
			Outcome:           OutcomeAcknowledged,
			Cause:             ErrProtocolError,
		}
	}
	respType := reflect.TypeFor[Resp]()
	valImpl, ptrImpl := typeImplementsValidator(respType)
	if valImpl {
		if err := runValidator(out); err != nil {
			return zero, &RPCError{
				Code:          CodeProtocolError,
				Message:       "decoded response failed contract validation: " + err.Error(),
				Service:       service,
				Method:        method,
				Version:       inResp.NegotiatedVersion,
				CallID:        inResp.CallID,
				CorrelationID: inResp.Metadata[MetaKeyCorrelationID],
				Outcome:       OutcomeAcknowledged,
				Cause:         ErrProtocolError,
			}
		}
	}
	if ptrImpl {
		if err := runValidator(&out); err != nil {
			return zero, &RPCError{
				Code:          CodeProtocolError,
				Message:       "decoded response failed contract validation: " + err.Error(),
				Service:       service,
				Method:        method,
				Version:       inResp.NegotiatedVersion,
				CallID:        inResp.CallID,
				CorrelationID: inResp.Metadata[MetaKeyCorrelationID],
				Outcome:       OutcomeAcknowledged,
				Cause:         ErrProtocolError,
			}
		}
	}
	return out, nil
}

// CallRaw invokes an RPC method with raw payload bytes and returns the InboundResponse.
func (c *Client) CallRaw(ctx context.Context, service, method string, rawPayload []byte, opts ...CallOptions) (*InboundResponse, error) {
	var opt CallOptions
	if len(opts) > 0 {
		opt = opts[0]
	}
	return c.Invoke(ctx, service, method, rawPayload, opt)
}

// Invoke executes a unary RPC call with full interceptor, deadline budget, correlation, and retry handling.
func (c *Client) Invoke(ctx context.Context, service, method string, req any, opt CallOptions) (*InboundResponse, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if c.closed.Load() {
		return nil, &RPCError{
			Code:    CodeUnavailable,
			Message: "rpc client is closed",
			Service: service,
			Method:  method,
			Outcome: OutcomeNotDispatched,
			Cause:   ErrClientClosed,
		}
	}
	svc := strings.TrimSpace(service)
	mth := strings.TrimSpace(method)
	ver := strings.TrimSpace(opt.Version)
	if ver == "" {
		ver = c.cfg.DefaultVersion
	}
	codecName := strings.TrimSpace(opt.CodecName)
	if codecName == "" {
		codecName = c.cfg.DefaultCodec
	}
	if !IsValidIdentifier(svc) || !IsValidIdentifier(mth) {
		return nil, &RPCError{
			Code:    CodeInvalidArgument,
			Message: fmt.Sprintf("invalid service %q or method %q identifier", svc, mth),
			Service: svc,
			Method:  mth,
			Version: ver,
			Outcome: OutcomeNotDispatched,
			Cause:   ErrInvalidArgument,
		}
	}
	if !IsValidContractVersion(ver) {
		return nil, &RPCError{
			Code:    CodeInvalidArgument,
			Message: fmt.Sprintf("invalid contract version %q", ver),
			Service: svc,
			Method:  mth,
			Version: ver,
			Outcome: OutcomeNotDispatched,
			Cause:   ErrInvalidArgument,
		}
	}

	// Check caller context BEFORE acquiring pending call slot or serializing
	if err := ctx.Err(); err != nil {
		code := CodeCanceled
		if errors.Is(err, context.DeadlineExceeded) {
			code = CodeDeadlineExceeded
		}
		return nil, &RPCError{
			Code:    code,
			Message: "caller context already done before dispatch: " + err.Error(),
			Service: svc,
			Method:  mth,
			Version: ver,
			Outcome: OutcomeNotDispatched,
			Cause:   err,
		}
	}

	// Enforce bounded client pending calls
	select {
	case c.pendingSem <- struct{}{}:
		defer func() { <-c.pendingSem }()
	default:
		c.metrics.overloadRejections.Add(1)
		c.cfg.Hooks.safeOnOverload(ctx, svc, mth, "client_max_pending_calls")
		return nil, &RPCError{
			Code:          CodeResourceExhausted,
			Message:       fmt.Sprintf("client pending call limit (%d) exceeded", c.limits.MaxPendingClientCalls),
			Service:       svc,
			Method:        mth,
			Version:       ver,
			Outcome:       OutcomeNotDispatched,
			RetryableHint: true,
			Cause:         ErrResourceExhausted,
		}
	}

	md := CloneMetadata(opt.Metadata)
	if md == nil {
		md = make(Metadata, 2)
	}
	if opt.IdempotencyKey != "" {
		md[MetaKeyIdempotencyKey] = trimASCIIWhitespace(opt.IdempotencyKey)
	}
	if md[MetaKeyCorrelationID] == "" {
		var corrBuf [40]byte
		b := append(corrBuf[:0], c.corrPrefix...)
		b = strconv.AppendUint(b, c.corrSeq.Add(1), 16)
		md[MetaKeyCorrelationID] = string(b)
	}
	if err := ValidateMetadata(md, c.limits); err != nil {
		re := ClassifyServerError(err, svc, mth, ver, md[MetaKeyCorrelationID], 0, true)
		re.Outcome = OutcomeNotDispatched
		return nil, re
	}

	outCall := &OutboundCall{
		Service:        svc,
		Method:         mth,
		Version:        ver,
		CodecName:      codecName,
		Idempotent:     opt.Idempotent || opt.IdempotencyKey != "",
		IdempotencyKey: md[MetaKeyIdempotencyKey],
		Timeout:        opt.Timeout,
		CompressGzip:   opt.CompressGzip,
		AckRequested:   opt.AckRequested,
		Metadata:       md,
		Request:        req,
	}

	finalInvoker := func(invCtx context.Context, call *OutboundCall) (*InboundResponse, error) {
		return c.invokeWithRetryPolicy(invCtx, call, opt.RetryPolicy)
	}
	if c.chain != nil {
		return c.chain(ctx, outCall, finalInvoker)
	}
	return finalInvoker(ctx, outCall)
}

func (c *Client) invokeWithRetryPolicy(ctx context.Context, call *OutboundCall, overrideRP *RetryPolicy) (*InboundResponse, error) {
	codec, ok := c.codecs.ByName(call.CodecName)
	if !ok {
		return nil, &RPCError{
			Code:    CodeUnsupportedCodec,
			Message: fmt.Sprintf("unknown client codec %q", call.CodecName),
			Service: call.Service,
			Method:  call.Method,
			Version: call.Version,
			Outcome: OutcomeNotDispatched,
			Cause:   ErrUnsupportedCodec,
		}
	}

	// Validate and serialize request payload once before dispatch
	var rawPayload []byte
	if len(call.RawPayload) > 0 {
		rawPayload = call.RawPayload
	} else if call.Request != nil {
		if err := runValidator(call.Request); err != nil {
			return nil, &RPCError{
				Code:    CodeInvalidArgument,
				Message: "request contract validation failed: " + err.Error(),
				Service: call.Service,
				Method:  call.Method,
				Version: call.Version,
				Outcome: OutcomeNotDispatched,
				Cause:   ErrInvalidArgument,
			}
		}
		enc, err := codec.Marshal(call.Request)
		if err != nil {
			return nil, &RPCError{
				Code:    CodeInvalidArgument,
				Message: fmt.Sprintf("marshal %s request failed: %v", codec.Name(), err),
				Service: call.Service,
				Method:  call.Method,
				Version: call.Version,
				Outcome: OutcomeNotDispatched,
				Cause:   ErrInvalidArgument,
			}
		}
		rawPayload = enc
	}
	if len(rawPayload) > c.limits.MaxRequestBytes {
		return nil, &RPCError{
			Code:    CodeMessageTooLarge,
			Message: fmt.Sprintf("request payload (%d bytes) exceeds MaxRequestBytes (%d)", len(rawPayload), c.limits.MaxRequestBytes),
			Service: call.Service,
			Method:  call.Method,
			Version: call.Version,
			Outcome: OutcomeNotDispatched,
			Cause:   ErrMessageTooLarge,
		}
	}

	rp := c.cfg.RetryPolicy
	if overrideRP != nil {
		rp = *overrideRP
	}
	if rp.Budget != nil {
		rp.Budget.Deposit()
	}

	// Establish total call context deadline if Timeout is configured
	totalTimeout := call.Timeout
	if totalTimeout <= 0 {
		totalTimeout = c.cfg.DefaultTimeout
	}
	callCtx := ctx
	var callCancel context.CancelFunc
	if totalTimeout > 0 {
		callCtx, callCancel = context.WithTimeout(ctx, totalTimeout)
		defer callCancel()
	}

	maxAttempts := 1
	if rp.Enabled && rp.MaxAttempts > 1 {
		maxAttempts = rp.MaxAttempts
	}

	var lastErr error
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		if attempt > 1 {
			if rp.Budget != nil && !rp.Budget.Withdraw() {
				break
			}
			c.metrics.retriesAttempted.Add(1)
		}

		resp, err := c.dispatchOnce(callCtx, call, codec, rawPayload)
		if err == nil {
			return resp, nil
		}
		lastErr = err

		shouldRetry, delay := rp.ShouldRetry(err, attempt, call.Idempotent)
		if !shouldRetry {
			break
		}
		// Check whether sleeping for delay would exceed callCtx deadline
		if dl, hasDL := callCtx.Deadline(); hasDL && time.Now().Add(delay).After(dl) {
			break
		}
		timer := time.NewTimer(delay)
		select {
		case <-callCtx.Done():
			timer.Stop()
			return nil, lastErr
		case <-timer.C:
		}
	}
	return nil, lastErr
}

func (c *Client) dispatchOnce(ctx context.Context, call *OutboundCall, codec Codec, rawPayload []byte) (*InboundResponse, error) {
	started := time.Now()
	c.metrics.callsStarted.Add(1)
	c.metrics.activeCalls.Add(1)
	defer c.metrics.activeCalls.Add(-1)

	switch c.transportMode {
	case "inproc":
		out, err := c.cfg.InProcessServer.CallLocal(ctx, call.Service, call.Method, call.Version, rawPayload, call.Metadata)
		dur := time.Since(started)
		if err != nil {
			c.metrics.RecordCall(call.Service, call.Method, call.Version, dur, len(rawPayload), 0, CodeOf(err))
			return nil, err
		}
		c.metrics.RecordCall(call.Service, call.Method, call.Version, dur, len(rawPayload), len(out.Payload), CodeOK)
		return &InboundResponse{
			CallID:            1,
			NegotiatedVersion: out.Metadata[MetaKeyNegotiatedVersion],
			Metadata:          out.Metadata,
			RawPayload:        out.Payload,
			Deprecated:        out.Metadata[MetaKeyDeprecated] == "true",
			DeprecationNotice: out.Metadata[MetaKeyDeprecationNotice],
		}, nil

	case "http":
		return c.dispatchHTTPOnce(ctx, call, codec, rawPayload, started)

	default:
		return c.dispatchFrameOnce(ctx, call, codec, rawPayload, started)
	}
}

func (c *Client) acquireConn(ctx context.Context) (*clientConn, error) {
	if c.closed.Load() {
		return nil, ErrClientClosed
	}

	c.poolMu.Lock()
	// Prune closed, tainted, or draining connections with 0 active calls
	w := 0
	for _, cc := range c.conns {
		if cc.closed.Load() || cc.tainted.Load() || (cc.draining.Load() && cc.activeCalls.Load() == 0) {
			continue
		}
		c.conns[w] = cc
		w++
	}
	c.conns = c.conns[:w]

	// Try selecting an existing healthy connection with available concurrency capacity
	n := len(c.conns)
	for i := 0; i < n; i++ {
		idx := int((c.rrIdx + uint64(i)) % uint64(n))
		cand := c.conns[idx]
		if !cand.closed.Load() && !cand.tainted.Load() && !cand.draining.Load() &&
			int(cand.activeCalls.Load()) < c.limits.MaxConcurrentCallsPerConn {
			c.rrIdx++
			c.poolMu.Unlock()
			return cand, nil
		}
	}
	canDialNew := len(c.conns) < c.limits.MaxConnsPerEndpoint
	c.poolMu.Unlock()

	if !canDialNew {
		return nil, &RPCError{
			Code:          CodeResourceExhausted,
			Message:       "all pooled connections are at MaxConcurrentCallsPerConn capacity",
			Outcome:       OutcomeNotDispatched,
			RetryableHint: true,
			Cause:         ErrResourceExhausted,
		}
	}

	// Dial a new connection honoring ctx
	var rawConn net.Conn
	var err error
	if c.cfg.Dialer != nil {
		rawConn, err = c.cfg.Dialer(ctx, c.dialNetwork, c.dialAddr)
	} else {
		d := net.Dialer{Timeout: c.limits.HandshakeTimeout, KeepAlive: 30 * time.Second}
		rawConn, err = d.DialContext(ctx, c.dialNetwork, c.dialAddr)
	}
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(ctx.Err(), context.Canceled) {
			return nil, &RPCError{
				Code:    CodeCanceled,
				Message: "canceled while dialing RPC server: " + err.Error(),
				Outcome: OutcomeNotDispatched,
				Cause:   context.Canceled,
			}
		}
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return nil, &RPCError{
				Code:    CodeDeadlineExceeded,
				Message: "deadline exceeded while dialing RPC server: " + err.Error(),
				Outcome: OutcomeNotDispatched,
				Cause:   context.DeadlineExceeded,
			}
		}
		return nil, &RPCError{
			Code:          CodeUnavailable,
			Message:       "dial failed: " + err.Error(),
			Outcome:       OutcomeNotDispatched,
			RetryableHint: true,
			Cause:         ErrUnavailable,
		}
	}

	if c.cfg.TLSConfig != nil {
		tlsCfg := c.cfg.TLSConfig.Clone()
		if tlsCfg.ServerName == "" {
			if host, _, serr := net.SplitHostPort(c.dialAddr); serr == nil && host != "" {
				tlsCfg.ServerName = host
			}
		}
		tlsConn := tls.Client(rawConn, tlsCfg)
		hsCtx := ctx
		var hsCancel context.CancelFunc
		if c.limits.HandshakeTimeout > 0 {
			hsCtx, hsCancel = context.WithTimeout(ctx, c.limits.HandshakeTimeout)
		}
		herr := tlsConn.HandshakeContext(hsCtx)
		if hsCancel != nil {
			hsCancel()
		}
		if herr != nil {
			_ = rawConn.Close()
			if errors.Is(herr, context.Canceled) {
				return nil, &RPCError{Code: CodeCanceled, Message: "TLS handshake canceled", Outcome: OutcomeNotDispatched, Cause: context.Canceled}
			}
			if errors.Is(herr, context.DeadlineExceeded) {
				return nil, &RPCError{Code: CodeDeadlineExceeded, Message: "TLS handshake timed out", Outcome: OutcomeNotDispatched, Cause: context.DeadlineExceeded}
			}
			return nil, &RPCError{
				Code:    CodeUnauthenticated,
				Message: "TLS handshake verification failed: " + herr.Error(),
				Outcome: OutcomeNotDispatched,
				Cause:   ErrUnauthenticated,
			}
		}
		rawConn = tlsConn
	}

	cc := &clientConn{
		client:  c,
		rawConn: rawConn,
		pending: make(map[uint64]*pendingCall),
	}
	c.metrics.activeConns.Add(1)

	c.poolMu.Lock()
	if c.closed.Load() {
		c.poolMu.Unlock()
		_ = cc.closeWithErr(ErrClientClosed)
		return nil, ErrClientClosed
	}
	c.conns = append(c.conns, cc)
	c.poolMu.Unlock()

	go cc.readLoop()
	return cc, nil
}

func (c *Client) dispatchFrameOnce(ctx context.Context, call *OutboundCall, codec Codec, rawPayload []byte, started time.Time) (*InboundResponse, error) {
	if err := ctx.Err(); err != nil {
		code := CodeCanceled
		if errors.Is(err, context.DeadlineExceeded) {
			code = CodeDeadlineExceeded
		}
		re := &RPCError{
			Code:          code,
			Message:       "context done before connection acquisition: " + err.Error(),
			Service:       call.Service,
			Method:        call.Method,
			Version:       call.Version,
			CorrelationID: call.Metadata[MetaKeyCorrelationID],
			Outcome:       OutcomeNotDispatched,
			Cause:         err,
		}
		c.metrics.RecordCall(call.Service, call.Method, call.Version, time.Since(started), len(rawPayload), 0, re.Code)
		return nil, re
	}

	cc, err := c.acquireConn(ctx)
	if err != nil {
		re := ClassifyServerError(err, call.Service, call.Method, call.Version, call.Metadata[MetaKeyCorrelationID], 0, true)
		re.Outcome = OutcomeNotDispatched
		c.metrics.RecordCall(call.Service, call.Method, call.Version, time.Since(started), len(rawPayload), 0, re.Code)
		return nil, re
	}

	// Recompute remaining budget AFTER connection dial/acquisition!
	remUs, hasDL, expired := ComputeRemainingMicros(ctx, 0, c.limits.MaxWireTimeout)
	if expired {
		re := &RPCError{
			Code:          CodeDeadlineExceeded,
			Message:       "call deadline expired during connection establishment before request dispatch",
			Service:       call.Service,
			Method:        call.Method,
			Version:       call.Version,
			CorrelationID: call.Metadata[MetaKeyCorrelationID],
			Outcome:       OutcomeNotDispatched,
			Cause:         context.DeadlineExceeded,
		}
		c.metrics.RecordCall(call.Service, call.Method, call.Version, time.Since(started), len(rawPayload), 0, re.Code)
		return nil, re
	}

	callID := c.nextCallID.Add(1)
	wirePayload := rawPayload
	var flags uint8
	if hasDL {
		flags |= FlagDeadlineSet
	}
	if call.Idempotent {
		flags |= FlagIdempotent
	}
	if call.AckRequested {
		flags |= FlagAckRequested
	}
	if call.CompressGzip && len(wirePayload) > 0 {
		gz, cerr := CompressGzip(wirePayload)
		if cerr != nil {
			return nil, &RPCError{
				Code:    CodeInternal,
				Message: "gzip compression failed: " + cerr.Error(),
				Service: call.Service,
				Method:  call.Method,
				Version: call.Version,
				CallID:  callID,
				Outcome: OutcomeNotDispatched,
				Cause:   ErrInternal,
			}
		}
		wirePayload = gz
		flags |= FlagCompressedGzip
	}

	var ackedCh chan struct{}
	if call.AckRequested {
		ackedCh = make(chan struct{})
	}
	pc := &pendingCall{
		callID:  callID,
		service: call.Service,
		method:  call.Method,
		version: call.Version,
		doneCh:  make(chan struct{}),
		ackedCh: ackedCh,
	}
	if rerr := cc.registerPending(pc); rerr != nil {
		code := CodeUnavailable
		if errors.Is(rerr, ErrResourceExhausted) {
			code = CodeResourceExhausted
		}
		re := &RPCError{
			Code:          code,
			Message:       "cannot register pending call on connection: " + rerr.Error(),
			Service:       call.Service,
			Method:        call.Method,
			Version:       call.Version,
			CallID:        callID,
			CorrelationID: call.Metadata[MetaKeyCorrelationID],
			Outcome:       OutcomeNotDispatched,
			RetryableHint: true,
			Cause:         rerr,
		}
		c.metrics.RecordCall(call.Service, call.Method, call.Version, time.Since(started), len(rawPayload), 0, re.Code)
		return nil, re
	}

	reqFrame := WireFrame{
		WireVersion:   WireVersion1,
		FrameType:     FrameRequest,
		Flags:         flags,
		CodecID:       codec.ID(),
		CallID:        callID,
		TimeoutMicros: remUs,
		Service:       call.Service,
		Method:        call.Method,
		Version:       call.Version,
		Metadata:      call.Metadata,
		Payload:       wirePayload,
	}

	bytesWritten, werr := cc.writeFrame(reqFrame)
	if werr != nil {
		cc.removePending(callID)
		outcome := OutcomeNotDispatched
		cause := werr
		if bytesWritten > 0 {
			// Bytes left the socket buffer before failing -> outcome is UNCERTAIN!
			outcome = OutcomeUncertain
			cause = ErrUncertainOutcome
		}
		re := ClassifyServerError(werr, call.Service, call.Method, call.Version, call.Metadata[MetaKeyCorrelationID], callID, true)
		if re.Code == CodeInternal {
			re.Code = CodeUnavailable
		}
		re.Outcome = outcome
		re.Cause = cause
		c.metrics.RecordCall(call.Service, call.Method, call.Version, time.Since(started), len(rawPayload), 0, re.Code)
		return nil, re
	}

	// Wait for response OR caller context cancellation/deadline expiry
	select {
	case <-pc.doneCh:
		return c.processCompletedFrame(pc, call, codec, rawPayload, started)

	case <-ctx.Done():
		// Remove waiter promptly from connection table
		removed := cc.removePending(callID)
		if !removed {
			// Race: readLoop just popped pc from pending and resolved it!
			<-pc.doneCh
			return c.processCompletedFrame(pc, call, codec, rawPayload, started)
		}
		// Transmit cooperative FrameCancel asynchronously without blocking the caller or closing the shared socket!
		c.metrics.remoteCancelsSent.Add(1)
		go func() {
			_, _ = cc.writeFrame(WireFrame{
				WireVersion: WireVersion1,
				FrameType:   FrameCancel,
				CallID:      callID,
				Service:     call.Service,
				Method:      call.Method,
				Version:     call.Version,
			})
		}()

		ctxErr := ctx.Err()
		code := CodeCanceled
		msg := "rpc call canceled by caller after request dispatch"
		if errors.Is(ctxErr, context.DeadlineExceeded) {
			code = CodeDeadlineExceeded
			msg = "rpc call deadline exceeded while awaiting server response"
		}
		re := &RPCError{
			Code:          code,
			Message:       msg,
			Service:       call.Service,
			Method:        call.Method,
			Version:       call.Version,
			CallID:        callID,
			CorrelationID: call.Metadata[MetaKeyCorrelationID],
			Outcome:       OutcomeUncertain,
			Cause:         ctxErr,
		}
		c.metrics.RecordCall(call.Service, call.Method, call.Version, time.Since(started), len(rawPayload), 0, re.Code)
		return nil, re
	}
}

func (c *Client) processCompletedFrame(pc *pendingCall, call *OutboundCall, codec Codec, rawPayload []byte, started time.Time) (*InboundResponse, error) {
	dur := time.Since(started)
	if pc.err != nil {
		c.metrics.RecordCall(call.Service, call.Method, call.Version, dur, len(rawPayload), 0, CodeOf(pc.err))
		return nil, pc.err
	}

	respFrame := pc.frame
	payload := respFrame.Payload
	if respFrame.Flags&FlagCompressedGzip != 0 && len(payload) > 0 {
		dec, derr := DecompressGzipBounded(payload, c.limits.MaxDecompressedBytes)
		if derr != nil {
			re := ClassifyServerError(derr, call.Service, call.Method, call.Version, call.Metadata[MetaKeyCorrelationID], pc.callID, true)
			re.Outcome = OutcomeAcknowledged
			c.metrics.RecordCall(call.Service, call.Method, call.Version, dur, len(rawPayload), len(payload), re.Code)
			return nil, re
		}
		payload = dec
	}

	if respFrame.Flags&FlagError != 0 || respFrame.StatusCode != CodeOK {
		var env WireErrorEnvelope
		if len(payload) > 0 && json.Unmarshal(payload, &env) == nil && (env.Code != CodeOK || env.CodeNum != 0 || env.Message != "") {
			re := ErrorFromWireEnvelope(env, pc.callID)
			c.metrics.RecordCall(call.Service, call.Method, call.Version, dur, len(rawPayload), len(payload), re.Code)
			return nil, re
		}
		re := &RPCError{
			Code:          respFrame.StatusCode,
			Message:       string(payload),
			Service:       call.Service,
			Method:        call.Method,
			Version:       call.Version,
			CallID:        pc.callID,
			CorrelationID: call.Metadata[MetaKeyCorrelationID],
			Outcome:       OutcomeAcknowledged,
			Cause:         sentinelForCode(respFrame.StatusCode),
		}
		c.metrics.RecordCall(call.Service, call.Method, call.Version, dur, len(rawPayload), len(payload), re.Code)
		return nil, re
	}

	c.metrics.RecordCall(call.Service, call.Method, call.Version, dur, len(rawPayload), len(payload), CodeOK)
	negVer := respFrame.Version
	if negVer == "" && respFrame.Metadata != nil {
		negVer = respFrame.Metadata[MetaKeyNegotiatedVersion]
	}
	if negVer == "" {
		negVer = call.Version
	}
	var deprecated bool
	var depNotice string
	if respFrame.Metadata != nil {
		deprecated = respFrame.Metadata[MetaKeyDeprecated] == "true"
		depNotice = respFrame.Metadata[MetaKeyDeprecationNotice]
	}
	return &InboundResponse{
		CallID:            pc.callID,
		NegotiatedVersion: negVer,
		Metadata:          respFrame.Metadata,
		RawPayload:        payload,
		Deprecated:        deprecated,
		DeprecationNotice: depNotice,
	}, nil
}

type writeTrackerReader struct {
	r       io.Reader
	started *atomic.Bool
}

func (w *writeTrackerReader) Read(p []byte) (int, error) {
	w.started.Store(true)
	return w.r.Read(p)
}

func (c *Client) dispatchHTTPOnce(ctx context.Context, call *OutboundCall, codec Codec, rawPayload []byte, started time.Time) (*InboundResponse, error) {
	remUs, hasDL, expired := ComputeRemainingMicros(ctx, 0, c.limits.MaxWireTimeout)
	if expired {
		re := &RPCError{
			Code:          CodeDeadlineExceeded,
			Message:       "call deadline already expired before HTTP dispatch",
			Service:       call.Service,
			Method:        call.Method,
			Version:       call.Version,
			CorrelationID: call.Metadata[MetaKeyCorrelationID],
			Outcome:       OutcomeNotDispatched,
			Cause:         context.DeadlineExceeded,
		}
		c.metrics.RecordCall(call.Service, call.Method, call.Version, time.Since(started), len(rawPayload), 0, re.Code)
		return nil, re
	}

	callID := c.nextCallID.Add(1)
	wireBody := rawPayload
	if call.CompressGzip && len(wireBody) > 0 {
		gz, cerr := CompressGzip(wireBody)
		if cerr != nil {
			return nil, &RPCError{
				Code:    CodeInternal,
				Message: "gzip compression failed: " + cerr.Error(),
				Service: call.Service,
				Method:  call.Method,
				Version: call.Version,
				CallID:  callID,
				Outcome: OutcomeNotDispatched,
				Cause:   ErrInternal,
			}
		}
		wireBody = gz
	}

	var writeStarted atomic.Bool
	bodyReader := &writeTrackerReader{
		r:       bytes.NewReader(wireBody),
		started: &writeStarted,
	}

	targetURL := c.httpEndpoint + c.cfg.HTTPBasePath + "/" + call.Service + "/" + call.Method
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, bodyReader)
	if err != nil {
		return nil, &RPCError{
			Code:    CodeInvalidArgument,
			Message: "failed creating HTTP request: " + err.Error(),
			Service: call.Service,
			Method:  call.Method,
			Version: call.Version,
			CallID:  callID,
			Outcome: OutcomeNotDispatched,
			Cause:   ErrInvalidArgument,
		}
	}
	httpReq.ContentLength = int64(len(wireBody))
	httpReq.Header.Set("Content-Type", codec.ContentType()+"; charset=utf-8")
	httpReq.Header.Set(HeaderWireVersion, "1")
	httpReq.Header.Set(HeaderContractVersion, call.Version)
	httpReq.Header.Set(HeaderCallID, fmt.Sprintf("%d", callID))
	if hasDL {
		httpReq.Header.Set(HeaderTimeoutMicros, fmt.Sprintf("%d", remUs))
	}
	if call.Idempotent {
		httpReq.Header.Set(HeaderIdempotent, "true")
	}
	if call.IdempotencyKey != "" {
		httpReq.Header.Set(HeaderIdempotencyKey, call.IdempotencyKey)
	}
	if call.CompressGzip && len(wireBody) > 0 {
		httpReq.Header.Set("Content-Encoding", "gzip")
	}
	for k, v := range call.Metadata {
		switch k {
		case MetaKeyCorrelationID:
			httpReq.Header.Set(HeaderCorrelationID, v)
		case MetaKeyTraceParent:
			httpReq.Header.Set("Traceparent", v)
		case MetaKeyAuthToken:
			httpReq.Header.Set("Authorization", v)
		default:
			httpReq.Header.Set(HeaderMetaPrefix+k, v)
		}
	}

	c.metrics.bytesSent.Add(uint64(len(wireBody)))
	httpResp, err := c.httpClient.Do(httpReq)
	dur := time.Since(started)
	if err != nil {
		outcome := OutcomeNotDispatched
		if writeStarted.Load() {
			outcome = OutcomeUncertain
		}
		code := CodeUnavailable
		var cause error = ErrUnavailable
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
			code = CodeDeadlineExceeded
			cause = context.DeadlineExceeded
		} else if errors.Is(err, context.Canceled) || errors.Is(ctx.Err(), context.Canceled) {
			code = CodeCanceled
			cause = context.Canceled
		}
		re := &RPCError{
			Code:          code,
			Message:       "HTTP RPC transport error: " + err.Error(),
			Service:       call.Service,
			Method:        call.Method,
			Version:       call.Version,
			CallID:        callID,
			CorrelationID: call.Metadata[MetaKeyCorrelationID],
			Outcome:       outcome,
			RetryableHint: code == CodeUnavailable,
			Cause:         cause,
		}
		c.metrics.RecordCall(call.Service, call.Method, call.Version, dur, len(rawPayload), 0, re.Code)
		return nil, re
	}
	defer httpResp.Body.Close()

	respBytes, err := io.ReadAll(io.LimitReader(httpResp.Body, int64(c.limits.MaxResponseBytes)+1))
	if err != nil {
		re := &RPCError{
			Code:          CodeUnavailable,
			Message:       "failed reading HTTP RPC response body: " + err.Error(),
			Service:       call.Service,
			Method:        call.Method,
			Version:       call.Version,
			CallID:        callID,
			CorrelationID: call.Metadata[MetaKeyCorrelationID],
			Outcome:       OutcomeUncertain,
			Cause:         ErrUncertainOutcome,
		}
		c.metrics.RecordCall(call.Service, call.Method, call.Version, dur, len(rawPayload), 0, re.Code)
		return nil, re
	}
	c.metrics.bytesReceived.Add(uint64(len(respBytes)))
	if len(respBytes) > c.limits.MaxResponseBytes {
		re := &RPCError{
			Code:          CodeMessageTooLarge,
			Message:       fmt.Sprintf("HTTP RPC response exceeds MaxResponseBytes (%d)", c.limits.MaxResponseBytes),
			Service:       call.Service,
			Method:        call.Method,
			Version:       call.Version,
			CallID:        callID,
			CorrelationID: call.Metadata[MetaKeyCorrelationID],
			Outcome:       OutcomeAcknowledged,
			Cause:         ErrMessageTooLarge,
		}
		c.metrics.RecordCall(call.Service, call.Method, call.Version, dur, len(rawPayload), len(respBytes), re.Code)
		return nil, re
	}

	if strings.EqualFold(strings.TrimSpace(httpResp.Header.Get("Content-Encoding")), "gzip") {
		dec, derr := DecompressGzipBounded(respBytes, c.limits.MaxDecompressedBytes)
		if derr != nil {
			re := ClassifyServerError(derr, call.Service, call.Method, call.Version, call.Metadata[MetaKeyCorrelationID], callID, true)
			re.Outcome = OutcomeAcknowledged
			c.metrics.RecordCall(call.Service, call.Method, call.Version, dur, len(rawPayload), len(respBytes), re.Code)
			return nil, re
		}
		respBytes = dec
	}

	errCodeHdr := strings.TrimSpace(httpResp.Header.Get(HeaderErrorCode))
	if httpResp.StatusCode >= 400 || (errCodeHdr != "" && errCodeHdr != CodeOK.String()) {
		var env WireErrorEnvelope
		if len(respBytes) > 0 && json.Unmarshal(respBytes, &env) == nil && (env.Code != CodeOK || env.CodeNum != 0 || env.Message != "") {
			re := ErrorFromWireEnvelope(env, callID)
			c.metrics.RecordCall(call.Service, call.Method, call.Version, dur, len(rawPayload), len(respBytes), re.Code)
			return nil, re
		}
		// Fallback for non-RPC intermediary/proxy errors before a valid RPC envelope is available
		mappedCode := ErrorCodeFromHTTPStatus(httpResp.StatusCode)
		if parsed, ok := ParseErrorCode(errCodeHdr); ok && parsed != CodeOK {
			mappedCode = parsed
		}
		outcome := OutcomeAcknowledged
		if httpResp.StatusCode == http.StatusBadGateway || httpResp.StatusCode == http.StatusGatewayTimeout {
			outcome = OutcomeUncertain
		}
		msg := strings.TrimSpace(string(respBytes))
		if msg == "" {
			msg = fmt.Sprintf("HTTP status %d (%s)", httpResp.StatusCode, http.StatusText(httpResp.StatusCode))
		}
		re := &RPCError{
			Code:          mappedCode,
			Message:       msg,
			Service:       call.Service,
			Method:        call.Method,
			Version:       call.Version,
			CallID:        callID,
			CorrelationID: call.Metadata[MetaKeyCorrelationID],
			Outcome:       outcome,
			RetryableHint: httpResp.StatusCode == http.StatusTooManyRequests || httpResp.StatusCode == http.StatusServiceUnavailable,
			Cause:         sentinelForCode(mappedCode),
		}
		c.metrics.RecordCall(call.Service, call.Method, call.Version, dur, len(rawPayload), len(respBytes), re.Code)
		return nil, re
	}

	respMD := make(Metadata)
	for k, vals := range httpResp.Header {
		if len(vals) == 0 {
			continue
		}
		if len(k) > len(HeaderMetaPrefix) && strings.EqualFold(k[:len(HeaderMetaPrefix)], HeaderMetaPrefix) {
			metaKey := NormalizeMetadataKey(k[len(HeaderMetaPrefix):])
			respMD[metaKey] = vals[0]
		}
	}
	if corr := strings.TrimSpace(httpResp.Header.Get(HeaderCorrelationID)); corr != "" {
		respMD[MetaKeyCorrelationID] = corr
	}
	negVer := strings.TrimSpace(httpResp.Header.Get(HeaderNegotiatedVersion))
	if negVer == "" {
		negVer = respMD[MetaKeyNegotiatedVersion]
	}
	if negVer == "" {
		negVer = call.Version
	}
	respMD[MetaKeyNegotiatedVersion] = negVer

	c.metrics.RecordCall(call.Service, call.Method, call.Version, dur, len(rawPayload), len(respBytes), CodeOK)
	return &InboundResponse{
		CallID:            callID,
		NegotiatedVersion: negVer,
		Metadata:          respMD,
		RawPayload:        respBytes,
		Deprecated:        respMD[MetaKeyDeprecated] == "true",
		DeprecationNotice: respMD[MetaKeyDeprecationNotice],
	}, nil
}

// Ping sends a Wire Protocol v1 FramePing to verify binary connection liveness.
func (c *Client) Ping(ctx context.Context, payload []byte) ([]byte, error) {
	if c.transportMode != "frame" {
		return payload, nil
	}
	cc, err := c.acquireConn(ctx)
	if err != nil {
		return nil, err
	}
	_, err = cc.writeFrame(WireFrame{
		WireVersion: WireVersion1,
		FrameType:   FramePing,
		CallID:      0,
		Payload:     payload,
	})
	return payload, err
}

// Close closes all Client-owned network connections and transports.
// Caller-supplied HTTPClient or HTTPTransport instances are NOT closed.
// Repeated calls to Close are idempotent.
func (c *Client) Close() error {
	if !c.closed.CompareAndSwap(false, true) {
		return nil
	}
	c.poolMu.Lock()
	conns := make([]*clientConn, len(c.conns))
	copy(conns, c.conns)
	c.conns = nil
	c.poolMu.Unlock()

	for _, cc := range conns {
		_ = cc.closeWithErr(ErrClientClosed)
	}
	if c.ownsHTTPTransport && c.httpTransport != nil {
		c.httpTransport.CloseIdleConnections()
	}
	return nil
}
