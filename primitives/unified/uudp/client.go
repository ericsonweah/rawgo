package uudp

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"runtime"
	"sync"
	"sync/atomic"
	"time"
)

// DeliveryStage describes how far a UDP client operation progressed before completing or failing.
type DeliveryStage uint8

const (
	// StageNotSent indicates the operation failed before any datagram was transmitted on the socket.
	StageNotSent DeliveryStage = 0
	// StageDatagramSent indicates at least one UDP datagram was written to the socket,
	// but no acknowledgement or response was received.
	StageDatagramSent DeliveryStage = 1
	// StageAckReceived indicates the remote server explicitly acknowledged receipt (MsgAck).
	StageAckReceived DeliveryStage = 2
	// StageResponseReceived indicates a correlated response arrived from the target peer.
	StageResponseReceived DeliveryStage = 3
)

// String returns the human-readable name of DeliveryStage.
func (s DeliveryStage) String() string {
	switch s {
	case StageNotSent:
		return "NOT_SENT"
	case StageDatagramSent:
		return "DATAGRAM_SENT"
	case StageAckReceived:
		return "ACK_RECEIVED"
	case StageResponseReceived:
		return "RESPONSE_RECEIVED"
	default:
		return "UNKNOWN"
	}
}

// DeliveryError wraps a client transport or timeout error with its exact DeliveryStage,
// attempt count, and whether the remote execution outcome is uncertain.
type DeliveryError struct {
	Stage     DeliveryStage
	Attempts  int
	Uncertain bool
	Err       error
}

// Error implements error.
func (e *DeliveryError) Error() string {
	return fmt.Sprintf("rawudp: delivery failed at stage %s after %d attempt(s) (uncertain=%v): %v",
		e.Stage, e.Attempts, e.Uncertain, e.Err)
}

// Unwrap returns the underlying error and matches ErrUncertainOutcome when Uncertain is true.
func (e *DeliveryError) Unwrap() error {
	return e.Err
}

// Is allows errors.Is(err, ErrUncertainOutcome) to succeed when Uncertain is true.
func (e *DeliveryError) Is(target error) bool {
	if target == ErrUncertainOutcome && e.Uncertain {
		return true
	}
	return errors.Is(e.Err, target)
}

// ApplicationError represents an explicit MsgError returned by the remote server handler.
type ApplicationError struct {
	StatusCode uint16
	Message    string
	Metadata   map[string]string
}

// Error implements error.
func (e *ApplicationError) Error() string {
	return fmt.Sprintf("rawudp: server error %d: %s", e.StatusCode, e.Message)
}

// RetryPolicy configures client retransmission behavior on packet loss or timeout.
type RetryPolicy struct {
	// MaxAttempts is the total number of transmission attempts (1 = no retries; default 3 for idempotent requests).
	MaxAttempts int
	// InitialBackoff is the delay before the first retry (default 25ms).
	InitialBackoff time.Duration
	// MaxBackoff is the upper bound on exponential backoff delay (default 250ms).
	MaxBackoff time.Duration
	// JitterRatio adds random jitter in [0, JitterRatio] to backoff delays (default 0.25).
	JitterRatio float64
	// RetryNonIdempotent, if true, permits retrying requests even when Request.Idempotent is false (default false).
	RetryNonIdempotent bool
}

// DefaultRetryPolicy returns conservative retry settings for UDP request-response exchanges.
func DefaultRetryPolicy() RetryPolicy {
	return RetryPolicy{
		MaxAttempts:        3,
		InitialBackoff:     25 * time.Millisecond,
		MaxBackoff:         250 * time.Millisecond,
		JitterRatio:        0.25,
		RetryNonIdempotent: false,
	}
}

// ClientConfig configures a rawgo-udp Client.
type ClientConfig struct {
	// Network is "udp", "udp4", or "udp6" (default "udp").
	Network string
	// Addr is the default remote UDP server address ("host:port").
	Addr string
	// LocalAddr is the optional local bind address (default "" = ephemeral port).
	LocalAddr string
	// MaxPacketBytes is the maximum incoming datagram size accepted by the client (default 4096).
	MaxPacketBytes int
	// DefaultTimeout is the per-attempt timeout when ctx has no deadline or for individual retry attempts (default 500ms).
	DefaultTimeout time.Duration
	// MaxPendingRequests bounds the number of concurrent in-flight requests (default 1024).
	MaxPendingRequests int
	// VerifyResponsePeer rejects responses whose source IP/port does not match the target server (default true).
	VerifyResponsePeer bool
	// SendCancelOnAbort transmits a best-effort MsgCancel datagram when a caller's context is cancelled (default true).
	SendCancelOnAbort bool
	// AutoSolveCookieChallenge automatically echoes stateless ErrCodeCookieRequired challenges (default true).
	AutoSolveCookieChallenge bool
	// RetryPolicy controls retransmission behavior.
	RetryPolicy RetryPolicy
	// OutboundRateLimit limits outgoing client packets/sec if > 0.
	OutboundRateLimit float64
	// OutboundBurst sets the token-bucket burst for OutboundRateLimit.
	OutboundBurst int
	// Protector optionally signs/encrypts outgoing Envelopes and verifies incoming replies.
	Protector *PacketProtector
	// PushHandler receives unsolicited server-pushed MsgDatagram envelopes on the client socket.
	PushHandler func(env *Envelope)
	// EventHook receives client diagnostic events.
	EventHook func(ev Event)
}

// DefaultClientConfig returns production-hardened defaults targeting addr.
func DefaultClientConfig(addr string) ClientConfig {
	return ClientConfig{
		Network:                  "udp",
		Addr:                     addr,
		MaxPacketBytes:           DefaultMaxPacketBytes,
		DefaultTimeout:           500 * time.Millisecond,
		MaxPendingRequests:       1024,
		VerifyResponsePeer:       true,
		SendCancelOnAbort:        true,
		AutoSolveCookieChallenge: true,
		RetryPolicy:              DefaultRetryPolicy(),
	}
}

// Request represents a structured outgoing UDP request or datagram.
type Request struct {
	Route       string
	Payload     []byte
	Metadata    map[string]string
	Compress    bool
	AckRequired bool
	Idempotent  bool
	TargetAddr  *net.UDPAddr // Optional override of Client's default Addr
}

// Response represents a correlated UDP response received from the server.
type Response struct {
	RequestID  uint64
	StatusCode uint16
	Metadata   map[string]string
	Payload    []byte
	RemoteAddr net.Addr
	Stage      DeliveryStage
	Attempts   int
}

// DecodeJSON unmarshals Response.Payload as JSON into dst.
func (r *Response) DecodeJSON(dst any) error {
	if r == nil || len(r.Payload) == 0 {
		return errors.New("rawudp: empty response payload")
	}
	return json.Unmarshal(r.Payload, dst)
}

type pendingWaiter struct {
	reqID        uint64
	expectedPeer *net.UDPAddr
	verifyPeer   bool
	wantAckOnly  bool
	multiMode    bool
	ackCh        chan struct{}
	respCh       chan *Envelope
	peerCh       chan net.Addr
	ackOnce      sync.Once
}

// Client is a concurrency-safe UDP client supporting raw datagrams, one-way envelopes,
// acknowledged delivery, correlated request-response with retries, fragmented requests,
// and multi-response scatter/gather queries.
type Client struct {
	cfg        ClientConfig
	targetAddr *net.UDPAddr
	pc         net.PacketConn
	metrics    *MetricsCollector
	pacer      *OutboundPacer

	reqIDSeq atomic.Uint64
	closed   atomic.Bool
	closeCh  chan struct{}
	wg       sync.WaitGroup

	mu      sync.Mutex
	pending map[uint64]*pendingWaiter
	cookie  string
}

// NewClient resolves cfg.Addr, binds a local UDP socket, and starts the response demultiplexer.
func NewClient(cfg ClientConfig) (*Client, error) {
	def := DefaultClientConfig(cfg.Addr)
	if cfg.Network == "" {
		cfg.Network = def.Network
	}
	if cfg.MaxPacketBytes <= 0 {
		cfg.MaxPacketBytes = def.MaxPacketBytes
	}
	if cfg.DefaultTimeout <= 0 {
		cfg.DefaultTimeout = def.DefaultTimeout
	}
	if cfg.MaxPendingRequests <= 0 {
		cfg.MaxPendingRequests = def.MaxPendingRequests
	}
	if cfg.RetryPolicy.MaxAttempts <= 0 {
		cfg.RetryPolicy.MaxAttempts = def.RetryPolicy.MaxAttempts
	}
	if cfg.RetryPolicy.InitialBackoff <= 0 {
		cfg.RetryPolicy.InitialBackoff = def.RetryPolicy.InitialBackoff
	}
	if cfg.RetryPolicy.MaxBackoff <= 0 {
		cfg.RetryPolicy.MaxBackoff = def.RetryPolicy.MaxBackoff
	}

	var target *net.UDPAddr
	if cfg.Addr != "" {
		var err error
		target, err = net.ResolveUDPAddr(cfg.Network, cfg.Addr)
		if err != nil {
			return nil, err
		}
	}

	bindNetwork := cfg.Network
	localAddr := cfg.LocalAddr
	if localAddr == "" {
		if target != nil && target.IP != nil {
			if target.IP.IsLoopback() {
				if target.IP.To4() == nil {
					localAddr = "[::1]:0"
				} else {
					localAddr = "127.0.0.1:0"
				}
			} else if target.IP.To4() == nil {
				localAddr = "[::]:0"
			} else {
				localAddr = "0.0.0.0:0"
			}
		} else {
			localAddr = "0.0.0.0:0"
		}
	}
	laddr, err := net.ResolveUDPAddr(bindNetwork, localAddr)
	if err != nil {
		return nil, err
	}
	uc, err := net.ListenUDP(bindNetwork, laddr)
	if err != nil {
		return nil, err
	}

	var seedBuf [8]byte
	_, _ = rand.Read(seedBuf[:])
	seed := binary.BigEndian.Uint64(seedBuf[:])
	if seed == 0 {
		seed = 1
	}

	c := &Client{
		cfg:        cfg,
		targetAddr: target,
		pc:         uc,
		metrics:    NewMetricsCollector(),
		pacer:      NewOutboundPacer(cfg.OutboundRateLimit, cfg.OutboundBurst),
		closeCh:    make(chan struct{}),
		pending:    make(map[uint64]*pendingWaiter),
	}
	c.reqIDSeq.Store(seed)

	c.wg.Add(1)
	go c.readLoop()
	return c, nil
}

// Metrics returns the Client's operational MetricsCollector.
func (c *Client) Metrics() *MetricsCollector {
	return c.metrics
}

// LocalAddr returns the Client's local bound UDP address.
func (c *Client) LocalAddr() net.Addr {
	return c.pc.LocalAddr()
}

// Close closes the Client socket and aborts any pending requests.
func (c *Client) Close() error {
	if !c.closed.CompareAndSwap(false, true) {
		return nil
	}
	close(c.closeCh)
	err := c.pc.Close()
	c.wg.Wait()
	return err
}

func (c *Client) nextRequestID() uint64 {
	for {
		id := c.reqIDSeq.Add(1)
		if id != 0 {
			return id
		}
	}
}

func (c *Client) readLoop() {
	defer c.wg.Done()
	readCap := max(c.cfg.MaxPacketBytes, MaxUDPPayloadSize)
	buf := make([]byte, min(readCap+1, 65536))

	for {
		n, addr, err := c.pc.ReadFrom(buf)
		if err != nil {
			if c.closed.Load() || errors.Is(err, net.ErrClosed) {
				return
			}
			if truncErr, resetErr := classifyWindowsUDPRecvError(err); truncErr || resetErr {
				if truncErr {
					c.metrics.PacketsReceived.Add(1)
					c.metrics.OversizedDropped.Add(1)
				}
				continue
			}
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				continue
			}
			return
		}

		c.metrics.PacketsReceived.Add(1)
		c.metrics.BytesReceived.Add(uint64(n))

		if n > readCap {
			c.metrics.OversizedDropped.Add(1)
			continue
		}

		raw := buf[:n]
		if !IsEnvelopePacket(raw) {
			continue
		}
		env, err := DecodeEnvelope(raw, max(c.cfg.MaxPacketBytes, MaxUDPPayloadSize))
		if err != nil {
			c.metrics.MalformedDropped.Add(1)
			continue
		}

		if c.cfg.Protector != nil && env.StatusCode != ErrCodeCookieRequired && env.Type != MsgAck {
			if err := c.cfg.Protector.VerifyAndUnprotect(env); err != nil {
				c.metrics.AuthFailures.Add(1)
				continue
			}
		}

		c.mu.Lock()
		waiter, ok := c.pending[env.RequestID]
		c.mu.Unlock()
		if !ok {
			if env.Type == MsgDatagram && c.cfg.PushHandler != nil {
				if c.cfg.VerifyResponsePeer && c.targetAddr != nil && !sameUDPPeer(c.targetAddr, addr) {
					c.metrics.SpoofedResponsesRejected.Add(1)
					continue
				}
				c.cfg.PushHandler(env)
				continue
			}
			c.metrics.LateResponsesDiscarded.Add(1)
			continue
		}

		if waiter.verifyPeer && waiter.expectedPeer != nil && !sameUDPPeer(waiter.expectedPeer, addr) {
			c.metrics.SpoofedResponsesRejected.Add(1)
			c.emitEvent(Event{
				Type:       EventSpoofedResponseDropped,
				RemoteAddr: addrString(addr),
				RequestID:  env.RequestID,
				Error:      ErrSpoofedResponsePeer,
			})
			continue
		}

		if env.Type == MsgAck {
			c.metrics.AcksReceived.Add(1)
			waiter.ackOnce.Do(func() {
				close(waiter.ackCh)
			})
			continue
		}

		c.metrics.ResponsesReceived.Add(1)
		select {
		case waiter.respCh <- env:
			select {
			case waiter.peerCh <- addr:
			default:
			}
		default:
		}
	}
}

func sameUDPPeer(expected *net.UDPAddr, actual net.Addr) bool {
	if expected == nil || actual == nil {
		return false
	}
	ua, ok := actual.(*net.UDPAddr)
	if !ok {
		return expected.String() == actual.String()
	}
	if expected.Port != ua.Port {
		return false
	}
	if expected.IP == nil || expected.IP.IsUnspecified() {
		return true
	}
	if expected.IP.IsLoopback() && ua.IP.IsLoopback() {
		return true
	}
	return expected.IP.Equal(ua.IP)
}

func (c *Client) writeDatagram(data []byte, dst net.Addr) error {
	if c.closed.Load() {
		return ErrClientClosed
	}
	if len(data) > c.cfg.MaxPacketBytes {
		return ErrPacketTooLarge
	}
	if c.pacer != nil {
		if d := c.pacer.WaitDuration(); d > 0 {
			time.Sleep(d)
		}
	}
	n, err := c.pc.WriteTo(data, dst)
	if err == nil {
		c.metrics.PacketsSent.Add(1)
		c.metrics.BytesSent.Add(uint64(n))
	}
	return err
}

// SendRaw transmits a raw byte slice to the Client's default server address without adding an Envelope.
func (c *Client) SendRaw(ctx context.Context, payload []byte) error {
	return c.SendRawTo(ctx, c.targetAddr, payload)
}

// SendRawTo transmits a raw byte slice to dst without adding an Envelope.
func (c *Client) SendRawTo(ctx context.Context, dst net.Addr, payload []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if dst == nil {
		return errors.New("rawudp: nil destination address")
	}
	return c.writeDatagram(payload, dst)
}

// CallRaw performs a raw byte-level UDP request-response exchange on a dedicated ephemeral socket,
// verifying that the reply originates from the target server peer.
func (c *Client) CallRaw(ctx context.Context, payload []byte) ([]byte, error) {
	if c.closed.Load() {
		return nil, ErrClientClosed
	}
	if c.targetAddr == nil {
		return nil, errors.New("rawudp: CallRaw requires ClientConfig.Addr")
	}
	if len(payload) > c.cfg.MaxPacketBytes {
		return nil, ErrPacketTooLarge
	}

	conn, err := net.DialUDP(c.cfg.Network, nil, c.targetAddr)
	if err != nil {
		return nil, err
	}
	defer func() { _ = conn.Close() }()

	deadline, hasDeadline := ctx.Deadline()
	if !hasDeadline {
		deadline = time.Now().Add(c.cfg.DefaultTimeout)
	}
	_ = conn.SetDeadline(deadline)

	stopDone := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_ = conn.SetDeadline(time.Now())
		case <-stopDone:
		}
	}()
	defer close(stopDone)

	n, err := conn.Write(payload)
	if err != nil {
		return nil, err
	}
	c.metrics.PacketsSent.Add(1)
	c.metrics.BytesSent.Add(uint64(n))

	rawBufCap := c.cfg.MaxPacketBytes + 1
	if runtime.GOOS == "windows" && rawBufCap < 65536 {
		rawBufCap = 65536
	}
	if rawBufCap > 65536 {
		rawBufCap = 65536
	}
	buf := make([]byte, rawBufCap)
	rn, _, flags, _, err := conn.ReadMsgUDP(buf, nil)
	if err != nil {
		if truncErr, _ := classifyWindowsUDPRecvError(err); truncErr {
			c.metrics.PacketsReceived.Add(1)
			c.metrics.TruncatedDropped.Add(1)
			return nil, ErrPacketTruncated
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, err
	}
	c.metrics.PacketsReceived.Add(1)
	c.metrics.BytesReceived.Add(uint64(rn))
	if (flags&0x10 != 0) || rn > c.cfg.MaxPacketBytes {
		c.metrics.TruncatedDropped.Add(1)
		return nil, ErrPacketTruncated
	}
	return append([]byte(nil), buf[:rn]...), nil
}

// Send transmits a one-way MsgDatagram Envelope without waiting for a reply.
func (c *Client) Send(ctx context.Context, req Request) error {
	if err := ctx.Err(); err != nil {
		return &DeliveryError{Stage: StageNotSent, Attempts: 0, Err: err}
	}
	dst := req.TargetAddr
	if dst == nil {
		dst = c.targetAddr
	}
	if dst == nil {
		return &DeliveryError{Stage: StageNotSent, Attempts: 0, Err: errors.New("rawudp: missing target address")}
	}

	env := c.buildEnvelope(MsgDatagram, c.nextRequestID(), req)
	if c.cfg.Protector != nil {
		if err := c.cfg.Protector.Protect(env); err != nil {
			return &DeliveryError{Stage: StageNotSent, Attempts: 0, Err: err}
		}
	}
	wire, err := EncodeEnvelope(env)
	if err != nil {
		return &DeliveryError{Stage: StageNotSent, Attempts: 0, Err: err}
	}
	if err := c.writeDatagram(wire, dst); err != nil {
		return &DeliveryError{Stage: StageNotSent, Attempts: 1, Err: err}
	}
	return nil
}

// SendWithAck transmits a MsgDatagram with FlagAckRequired and waits for an explicit MsgAck
// receipt confirmation from the server, retrying according to RetryPolicy.
func (c *Client) SendWithAck(ctx context.Context, req Request) (*Response, error) {
	req.AckRequired = true
	req.Idempotent = true
	return c.executeExchange(ctx, MsgDatagram, req, true)
}

// Call performs a correlated MsgRequest -> MsgResponse exchange with peer verification,
// stateless cookie challenge solving, cooperative cancellation, and policy-driven retries.
func (c *Client) Call(ctx context.Context, req Request) (*Response, error) {
	return c.executeExchange(ctx, MsgRequest, req, false)
}

// CallJSON marshals in as JSON, executes a correlated Call on route, and unmarshals the response payload into out (if non-nil).
func (c *Client) CallJSON(ctx context.Context, route string, in any, out any) (*Response, error) {
	var body []byte
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return nil, &DeliveryError{Stage: StageNotSent, Err: err}
		}
		body = b
	}
	resp, err := c.Call(ctx, Request{
		Route:      route,
		Payload:    body,
		Idempotent: true,
	})
	if err != nil {
		return nil, err
	}
	if out != nil && len(resp.Payload) > 0 {
		if err := json.Unmarshal(resp.Payload, out); err != nil {
			return resp, err
		}
	}
	return resp, nil
}

// Ping sends a MsgPing probe to the server and returns the measured round-trip duration.
func (c *Client) Ping(ctx context.Context) (time.Duration, error) {
	start := time.Now()
	_, err := c.executeExchange(ctx, MsgPing, Request{
		Route:      "PING",
		Payload:    []byte("ping"),
		Idempotent: true,
	}, false)
	if err != nil {
		return 0, err
	}
	rtt := time.Since(start)
	if rtt <= 0 {
		rtt = time.Nanosecond
	}
	return rtt, nil
}

// CallFragmented splits a large Request into multiple MsgFragment Envelopes (each at most
// maxFragmentPayloadBytes), transmits them sequentially, and waits for the correlated MsgResponse.
func (c *Client) CallFragmented(ctx context.Context, req Request, maxFragmentPayloadBytes int) (*Response, error) {
	if c.closed.Load() {
		return nil, &DeliveryError{Stage: StageNotSent, Err: ErrClientClosed}
	}
	dst := req.TargetAddr
	if dst == nil {
		dst = c.targetAddr
	}
	if dst == nil {
		return nil, &DeliveryError{Stage: StageNotSent, Err: errors.New("rawudp: missing target address")}
	}

	reqID := c.nextRequestID()
	baseEnv := c.buildEnvelope(MsgRequest, reqID, req)
	if c.cfg.Protector != nil {
		if err := c.cfg.Protector.Protect(baseEnv); err != nil {
			return nil, &DeliveryError{Stage: StageNotSent, Err: err}
		}
	}

	frags, err := FragmentEnvelope(baseEnv, maxFragmentPayloadBytes)
	if err != nil {
		return nil, &DeliveryError{Stage: StageNotSent, Err: err}
	}

	waiter, err := c.registerWaiter(reqID, dst, false, false)
	if err != nil {
		return nil, &DeliveryError{Stage: StageNotSent, Err: err}
	}
	defer c.unregisterWaiter(reqID)

	for i, frag := range frags {
		wire, err := EncodeEnvelope(frag)
		if err != nil {
			return nil, &DeliveryError{Stage: StageNotSent, Attempts: 1, Err: err}
		}
		if err := c.writeDatagram(wire, dst); err != nil {
			stage := StageNotSent
			if i > 0 {
				stage = StageDatagramSent
			}
			return nil, &DeliveryError{Stage: stage, Attempts: 1, Uncertain: i > 0 && !req.Idempotent, Err: err}
		}
	}
	c.metrics.RequestsSent.Add(1)

	attemptTimeout := c.cfg.DefaultTimeout
	attemptCtx, cancel := context.WithTimeout(ctx, attemptTimeout)
	defer cancel()

	select {
	case respEnv := <-waiter.respCh:
		var rAddr net.Addr
		select {
		case rAddr = <-waiter.peerCh:
		default:
			rAddr = dst
		}
		if respEnv.Type == MsgError {
			return nil, &ApplicationError{
				StatusCode: respEnv.StatusCode,
				Message:    string(respEnv.Payload),
				Metadata:   respEnv.Metadata,
			}
		}
		return &Response{
			RequestID:  reqID,
			StatusCode: respEnv.StatusCode,
			Metadata:   respEnv.Metadata,
			Payload:    respEnv.Payload,
			RemoteAddr: rAddr,
			Stage:      StageResponseReceived,
			Attempts:   1,
		}, nil
	case <-attemptCtx.Done():
		c.metrics.RequestsTimedOut.Add(1)
		return nil, &DeliveryError{
			Stage:     StageDatagramSent,
			Attempts:  1,
			Uncertain: !req.Idempotent,
			Err:       attemptCtx.Err(),
		}
	}
}

// CallMulti transmits req and collects up to maxResponses correlated replies within waitWindow
// (useful for service discovery, multicast/broadcast queries, or fan-out probes).
func (c *Client) CallMulti(ctx context.Context, req Request, maxResponses int, waitWindow time.Duration) ([]*Response, error) {
	if c.closed.Load() {
		return nil, ErrClientClosed
	}
	dst := req.TargetAddr
	if dst == nil {
		dst = c.targetAddr
	}
	if dst == nil {
		return nil, errors.New("rawudp: missing target address")
	}
	if maxResponses <= 0 {
		maxResponses = 8
	}
	if waitWindow <= 0 {
		waitWindow = 100 * time.Millisecond
	}

	reqID := c.nextRequestID()
	waiter, err := c.registerWaiter(reqID, dst, false, true)
	if err != nil {
		return nil, err
	}
	defer c.unregisterWaiter(reqID)

	env := c.buildEnvelope(MsgRequest, reqID, req)
	if c.cfg.Protector != nil {
		if err := c.cfg.Protector.Protect(env); err != nil {
			return nil, err
		}
	}
	wire, err := EncodeEnvelope(env)
	if err != nil {
		return nil, err
	}
	if err := c.writeDatagram(wire, dst); err != nil {
		return nil, err
	}
	c.metrics.RequestsSent.Add(1)

	wCtx, cancel := context.WithTimeout(ctx, waitWindow)
	defer cancel()

	var out []*Response
	for len(out) < maxResponses {
		select {
		case respEnv := <-waiter.respCh:
			var rAddr net.Addr
			select {
			case rAddr = <-waiter.peerCh:
			default:
				rAddr = dst
			}
			out = append(out, &Response{
				RequestID:  reqID,
				StatusCode: respEnv.StatusCode,
				Metadata:   respEnv.Metadata,
				Payload:    respEnv.Payload,
				RemoteAddr: rAddr,
				Stage:      StageResponseReceived,
				Attempts:   1,
			})
		case <-wCtx.Done():
			return out, nil
		}
	}
	return out, nil
}

// ClientTraceHook is an optional hook invoked on outbound UDP Client.Call / Send requests
// to inject W3C traceparent/tracestate into Envelope v1 Metadata and record client spans.
type ClientTraceHook func(ctx context.Context, route, peerAddr string, meta map[string]string) (context.Context, map[string]string, func(status int, err error))

var defaultUDPClientTraceHook atomic.Pointer[ClientTraceHook]

// SetDefaultClientTraceHook installs a process-wide default ClientTraceHook for UDP clients.
func SetDefaultClientTraceHook(fn ClientTraceHook) {
	if fn == nil {
		defaultUDPClientTraceHook.Store(nil)
		return
	}
	defaultUDPClientTraceHook.Store(&fn)
}

func (c *Client) executeExchange(ctx context.Context, msgType MsgType, req Request, wantAckOnly bool) (finalResp *Response, finalErr error) {
	if c.closed.Load() {
		return nil, &DeliveryError{Stage: StageNotSent, Err: ErrClientClosed}
	}
	if err := ctx.Err(); err != nil {
		return nil, &DeliveryError{Stage: StageNotSent, Err: err}
	}
	dst := req.TargetAddr
	if dst == nil {
		dst = c.targetAddr
	}
	if dst == nil {
		return nil, &DeliveryError{Stage: StageNotSent, Err: errors.New("rawudp: missing target address")}
	}
	if hookPtr := defaultUDPClientTraceHook.Load(); hookPtr != nil && *hookPtr != nil {
		var finishSpan func(status int, err error)
		ctx, req.Metadata, finishSpan = (*hookPtr)(ctx, req.Route, dst.String(), req.Metadata)
		if finishSpan != nil {
			defer func() {
				st := 200
				if finalResp != nil && finalResp.StatusCode > 0 {
					st = int(finalResp.StatusCode)
				} else if finalErr != nil {
					st = 500
				}
				finishSpan(st, finalErr)
			}()
		}
	}

	reqID := c.nextRequestID()
	waiter, err := c.registerWaiter(reqID, dst, wantAckOnly, false)
	if err != nil {
		return nil, &DeliveryError{Stage: StageNotSent, Err: err}
	}
	defer c.unregisterWaiter(reqID)

	isSafeToRetry := req.Idempotent || (req.Metadata != nil && req.Metadata["Idempotency-Key"] != "") || c.cfg.RetryPolicy.RetryNonIdempotent
	maxAttempts := 1
	if isSafeToRetry && c.cfg.RetryPolicy.MaxAttempts > 1 {
		maxAttempts = c.cfg.RetryPolicy.MaxAttempts
	}

	stage := StageNotSent
	cookieRetried := false

	for attempt := 1; attempt <= maxAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return nil, &DeliveryError{
				Stage:     stage,
				Attempts:  attempt - 1,
				Uncertain: stage == StageDatagramSent && !isSafeToRetry,
				Err:       err,
			}
		}

		if attempt > 1 {
			c.metrics.RetriesAttempted.Add(1)
			c.emitEvent(Event{
				Type:       EventRequestRetried,
				RemoteAddr: dst.String(),
				Route:      req.Route,
				RequestID:  reqID,
			})
			backoff := c.computeBackoff(attempt - 1)
			timer := time.NewTimer(backoff)
			select {
			case <-timer.C:
			case <-ctx.Done():
				timer.Stop()
				return nil, &DeliveryError{
					Stage:     stage,
					Attempts:  attempt - 1,
					Uncertain: stage == StageDatagramSent && !isSafeToRetry,
					Err:       ctx.Err(),
				}
			}
		}

		env := c.buildEnvelope(msgType, reqID, req)
		if c.cfg.Protector != nil {
			if err := c.cfg.Protector.Protect(env); err != nil {
				return nil, &DeliveryError{Stage: stage, Attempts: attempt, Err: err}
			}
		}
		wire, err := EncodeEnvelope(env)
		if err != nil {
			return nil, &DeliveryError{Stage: stage, Attempts: attempt, Err: err}
		}

		if err := c.writeDatagram(wire, dst); err != nil {
			return nil, &DeliveryError{
				Stage:     stage,
				Attempts:  attempt,
				Uncertain: stage == StageDatagramSent && !isSafeToRetry,
				Err:       err,
			}
		}
		if stage < StageDatagramSent {
			stage = StageDatagramSent
		}
		c.metrics.RequestsSent.Add(1)

		attemptCtx, cancel := context.WithTimeout(ctx, c.cfg.DefaultTimeout)
		if wantAckOnly {
			select {
			case <-waiter.ackCh:
				cancel()
				return &Response{
					RequestID:  reqID,
					StatusCode: StatusOK,
					RemoteAddr: dst,
					Stage:      StageAckReceived,
					Attempts:   attempt,
				}, nil
			case <-ctx.Done():
				cancel()
				c.maybeSendCancel(dst, reqID)
				return nil, &DeliveryError{
					Stage:     stage,
					Attempts:  attempt,
					Uncertain: !isSafeToRetry,
					Err:       ctx.Err(),
				}
			case <-attemptCtx.Done():
				cancel()
				continue
			}
		}

		// Wait for full response while tracking any intermediate MsgAck
		var respEnv *Envelope
		waiting := true
		for waiting {
			select {
			case <-waiter.ackCh:
				stage = StageAckReceived
				waiter.ackCh = nil // disable further selects on closed ackCh
			case respEnv = <-waiter.respCh:
				waiting = false
			case <-ctx.Done():
				cancel()
				c.maybeSendCancel(dst, reqID)
				return nil, &DeliveryError{
					Stage:     stage,
					Attempts:  attempt,
					Uncertain: !isSafeToRetry,
					Err:       ctx.Err(),
				}
			case <-attemptCtx.Done():
				waiting = false
			}
		}
		cancel()

		if respEnv == nil {
			// Attempt timed out
			continue
		}

		var rAddr net.Addr
		select {
		case rAddr = <-waiter.peerCh:
		default:
			rAddr = dst
		}

		// Handle stateless source-address verification cookie challenge transparently!
		if respEnv.Type == MsgError && respEnv.StatusCode == ErrCodeCookieRequired && c.cfg.AutoSolveCookieChallenge && !cookieRetried {
			if challenge := respEnv.Metadata["_cookie_challenge"]; challenge != "" {
				c.mu.Lock()
				c.cookie = challenge
				c.mu.Unlock()
				cookieRetried = true
				attempt-- // Do not penalize retry budget for solving the stateless cookie challenge
				continue
			}
		}

		if respEnv.Type == MsgError {
			return nil, &ApplicationError{
				StatusCode: respEnv.StatusCode,
				Message:    string(respEnv.Payload),
				Metadata:   respEnv.Metadata,
			}
		}

		return &Response{
			RequestID:  reqID,
			StatusCode: respEnv.StatusCode,
			Metadata:   respEnv.Metadata,
			Payload:    respEnv.Payload,
			RemoteAddr: rAddr,
			Stage:      StageResponseReceived,
			Attempts:   attempt,
		}, nil
	}

	c.metrics.RequestsTimedOut.Add(1)
	c.emitEvent(Event{
		Type:       EventRequestTimedOut,
		RemoteAddr: dst.String(),
		Route:      req.Route,
		RequestID:  reqID,
		Error:      context.DeadlineExceeded,
	})
	if !isSafeToRetry && stage >= StageDatagramSent {
		return nil, &DeliveryError{
			Stage:     stage,
			Attempts:  maxAttempts,
			Uncertain: true,
			Err:       fmt.Errorf("%w: %v", ErrUncertainOutcome, context.DeadlineExceeded),
		}
	}
	return nil, &DeliveryError{
		Stage:     stage,
		Attempts:  maxAttempts,
		Uncertain: false,
		Err:       context.DeadlineExceeded,
	}
}

func (c *Client) maybeSendCancel(dst net.Addr, reqID uint64) {
	if !c.cfg.SendCancelOnAbort || reqID == 0 || dst == nil {
		return
	}
	wire, err := EncodeEnvelope(&Envelope{
		Version:   EnvelopeVersion1,
		Type:      MsgCancel,
		RequestID: reqID,
	})
	if err == nil {
		if wErr := c.writeDatagram(wire, dst); wErr == nil {
			c.metrics.RemoteCancelsSent.Add(1)
		}
	}
}

func (c *Client) buildEnvelope(msgType MsgType, reqID uint64, req Request) *Envelope {
	var flags uint16
	if req.Compress {
		flags |= FlagCompressed
	}
	if req.AckRequired {
		flags |= FlagAckRequired
	}
	if req.Idempotent {
		flags |= FlagIdempotent
	}
	meta := make(map[string]string, len(req.Metadata)+1)
	for k, v := range req.Metadata {
		meta[k] = v
	}
	c.mu.Lock()
	cookie := c.cookie
	c.mu.Unlock()
	if cookie != "" && meta["_cookie"] == "" {
		meta["_cookie"] = cookie
	}
	return &Envelope{
		Version:   EnvelopeVersion1,
		Type:      msgType,
		Flags:     flags,
		RequestID: reqID,
		Route:     req.Route,
		Metadata:  meta,
		Payload:   req.Payload,
	}
}

func (c *Client) registerWaiter(reqID uint64, expectedPeer *net.UDPAddr, wantAckOnly, multiMode bool) (*pendingWaiter, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if len(c.pending) >= c.cfg.MaxPendingRequests {
		return nil, ErrTooManyPendingRequests
	}
	capSize := 1
	if multiMode {
		capSize = 32
	}
	w := &pendingWaiter{
		reqID:        reqID,
		expectedPeer: expectedPeer,
		verifyPeer:   c.cfg.VerifyResponsePeer && !multiMode,
		wantAckOnly:  wantAckOnly,
		multiMode:    multiMode,
		ackCh:        make(chan struct{}),
		respCh:       make(chan *Envelope, capSize),
		peerCh:       make(chan net.Addr, capSize),
	}
	c.pending[reqID] = w
	c.metrics.PendingClientRequests.Add(1)
	return w, nil
}

func (c *Client) unregisterWaiter(reqID uint64) {
	c.mu.Lock()
	if _, ok := c.pending[reqID]; ok {
		delete(c.pending, reqID)
		c.metrics.PendingClientRequests.Add(-1)
	}
	c.mu.Unlock()
}

func (c *Client) computeBackoff(retryIndex int) time.Duration {
	base := c.cfg.RetryPolicy.InitialBackoff
	for i := 1; i < retryIndex; i++ {
		base *= 2
		if base > c.cfg.RetryPolicy.MaxBackoff {
			base = c.cfg.RetryPolicy.MaxBackoff
			break
		}
	}
	if c.cfg.RetryPolicy.JitterRatio > 0 {
		var rBuf [2]byte
		_, _ = rand.Read(rBuf[:])
		unit := float64(binary.BigEndian.Uint16(rBuf[:])) / 65535.0
		jitter := time.Duration(float64(base) * c.cfg.RetryPolicy.JitterRatio * unit)
		base += jitter
	}
	if base > c.cfg.RetryPolicy.MaxBackoff {
		base = c.cfg.RetryPolicy.MaxBackoff
	}
	return base
}

func (c *Client) emitEvent(ev Event) {
	if c.cfg.EventHook != nil {
		defer func() { _ = recover() }()
		c.cfg.EventHook(ev)
	}
}
