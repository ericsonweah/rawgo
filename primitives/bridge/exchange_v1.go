package bridge

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// =============================================================================
// rawgo.bridge/v1 Request, Response, and Streaming Types
// =============================================================================

// CallRequest describes a correlated cross-runtime invocation over rawgo.bridge/v1.
type CallRequest struct {
	Operation   string
	Payload     []byte
	ContentType string
	TraceID     string
	Headers     map[string]string
	Idempotent  bool
}

// CallResponse is the correlated unary or final stream response returned by a worker.
type CallResponse struct {
	CorrelationID uint64
	Status        int
	ContentType   string
	Headers       map[string]string
	Payload       []byte
}

// StreamChunk represents one ordered chunk emitted during a streaming call.
type StreamChunk struct {
	CorrelationID uint64
	Sequence      uint64
	ContentType   string
	Payload       []byte
}

// =============================================================================
// rawgo.bridge/v1 Multiplexed Client & Bounded ClientPool
// =============================================================================

// ClientConfig configures a rawgo.bridge/v1 Client or ClientPool.
type ClientConfig struct {
	Target               TargetEndpoint
	Policy               DestinationPolicy
	ServiceName          string
	RequiredCapabilities []string
	DialTimeout          time.Duration
	HandshakeTimeout     time.Duration
	WriteTimeout         time.Duration
	MaxMetaBytes         uint32
	MaxPayloadBytes      uint32
	MaxInFlightPerConn   int
	MaxPoolSize          int
	HostHandler          UnaryHandler
	MaxHostCallsInFlight int
	EventHook            func(DiagnosticEvent)
}

// DefaultClientConfig returns hardened defaults for talking to a local rawgo.bridge/v1 worker.
func DefaultClientConfig(target TargetEndpoint) ClientConfig {
	return ClientConfig{
		Target:             target,
		Policy:             DefaultLocalWorkerPolicy(),
		DialTimeout:        3 * time.Second,
		HandshakeTimeout:   3 * time.Second,
		WriteTimeout:       5 * time.Second,
		MaxMetaBytes:       DefaultMaxMetaBytes,
		MaxPayloadBytes:    DefaultMaxPayloadBytes,
		MaxInFlightPerConn: 64,
		MaxPoolSize:        4,
	}
}

type pendingCall struct {
	corrID      uint64
	streaming   bool
	respCh      chan *Frame
	chunkCh     chan *Frame
	errCh       chan error
	doneOnce    sync.Once
	closedChunk atomic.Bool
}

func (p *pendingCall) fail(err error) {
	p.doneOnce.Do(func() {
		p.errCh <- err
		if p.streaming && p.closedChunk.CompareAndSwap(false, true) {
			close(p.chunkCh)
		}
	})
}

// Client is a multiplexed, capability-negotiated rawgo.bridge/v1 client connection.
type Client struct {
	cfg            ClientConfig
	conn           net.Conn
	peerAck        HelloAckMeta
	negotiatedMeta uint32
	negotiatedPay  uint32
	metrics        *BridgeMetrics

	writeMu sync.Mutex
	inFlSem chan struct{}
	hostSem chan struct{}

	hostCancelMu sync.Mutex
	hostCancels  map[uint64]context.CancelFunc

	pendMu   sync.Mutex
	pending  map[uint64]*pendingCall
	corrSeq  atomic.Uint64
	draining atomic.Bool
	closed   atomic.Bool
	closeCh  chan struct{}
	closeErr error
	closeMu  sync.Mutex
}

// DialClient dials cfg.Target, completes and verifies the rawgo.bridge/v1 HELLO/HELLO_ACK
// handshake (rejecting incompatible contracts or missing capabilities deterministically before
// dispatching work), and starts the multiplexed frame reader loop.
func DialClient(ctx context.Context, cfg ClientConfig) (*Client, error) {
	return dialClientWithMetrics(ctx, cfg, &BridgeMetrics{})
}

func dialClientWithMetrics(ctx context.Context, cfg ClientConfig, sharedMetrics *BridgeMetrics) (*Client, error) {
	if cfg.MaxMetaBytes == 0 {
		cfg.MaxMetaBytes = DefaultMaxMetaBytes
	}
	if cfg.MaxPayloadBytes == 0 {
		cfg.MaxPayloadBytes = DefaultMaxPayloadBytes
	}
	if cfg.HandshakeTimeout <= 0 {
		cfg.HandshakeTimeout = 3 * time.Second
	}
	if cfg.WriteTimeout <= 0 {
		cfg.WriteTimeout = 5 * time.Second
	}
	if cfg.MaxInFlightPerConn <= 0 {
		cfg.MaxInFlightPerConn = 64
	}
	if cfg.MaxHostCallsInFlight <= 0 {
		cfg.MaxHostCallsInFlight = 32
	}

	conn, err := DialValidatedStream(ctx, cfg.Target, cfg.Policy, cfg.DialTimeout)
	if err != nil {
		sharedMetrics.recordError(err)
		return nil, err
	}

	// Execute bounded HELLO -> HELLO_ACK capability & version handshake.
	hsDeadline := time.Now().Add(cfg.HandshakeTimeout)
	if dl, ok := ctx.Deadline(); ok && dl.Before(hsDeadline) {
		hsDeadline = dl
	}
	_ = conn.SetDeadline(hsDeadline)

	caps := []string{CapUnary, CapStreaming, CapCancel, CapGoAway}
	if cfg.HostHandler != nil {
		caps = append(caps, CapBidirectional)
	}
	helloMeta, _ := marshalMeta(HelloMeta{
		Contract:        ContractName,
		Runtime:         "go",
		Service:         cfg.ServiceName,
		Capabilities:    caps,
		MaxMetaBytes:    cfg.MaxMetaBytes,
		MaxPayloadBytes: cfg.MaxPayloadBytes,
	})
	if err := EncodeFrame(conn, &Frame{
		VersionMajor: WireMajorVersion,
		VersionMinor: WireMinorVersion,
		Type:         FrameHello,
		Meta:         helloMeta,
	}, cfg.MaxMetaBytes, cfg.MaxPayloadBytes); err != nil {
		_ = conn.Close()
		bErr := &BridgeError{
			Category: CategoryUpstreamProtocolError,
			Code:     "HELLO_WRITE_FAILED",
			Stage:    StageBeforeWrite,
			Target:   cfg.Target.String(),
			Message:  "failed sending rawgo.bridge/v1 HELLO",
			Cause:    err,
		}
		sharedMetrics.recordError(bErr)
		return nil, bErr
	}

	ackFrame, err := DecodeFrame(conn, cfg.MaxMetaBytes, cfg.MaxPayloadBytes)
	_ = conn.SetDeadline(time.Time{})
	if err != nil {
		_ = conn.Close()
		var existingBE *BridgeError
		if errors.As(err, &existingBE) {
			existingBE.Target = cfg.Target.String()
			sharedMetrics.recordError(existingBE)
			return nil, existingBE
		}
		bErr := &BridgeError{
			Category: CategoryIncompatibleContract,
			Code:     "HELLO_ACK_READ_FAILED",
			Stage:    StageBeforeWrite,
			Target:   cfg.Target.String(),
			Message:  "peer failed to return a valid rawgo.bridge/v1 HELLO_ACK",
			Cause:    err,
		}
		sharedMetrics.recordError(bErr)
		return nil, bErr
	}

	if ackFrame.Type != FrameHelloAck {
		_ = conn.Close()
		bErr := &BridgeError{
			Category: CategoryIncompatibleContract,
			Code:     "UNEXPECTED_HANDSHAKE_FRAME",
			Stage:    StageBeforeWrite,
			Target:   cfg.Target.String(),
			Message:  fmt.Sprintf("expected HELLO_ACK during handshake, got %s", ackFrame.Type),
			Cause:    ErrIncompatiblePeer,
		}
		sharedMetrics.recordError(bErr)
		return nil, bErr
	}

	var ack HelloAckMeta
	if err := json.Unmarshal(ackFrame.Meta, &ack); err != nil {
		_ = conn.Close()
		bErr := &BridgeError{
			Category: CategoryIncompatibleContract,
			Code:     "INVALID_HELLO_ACK_JSON",
			Stage:    StageBeforeWrite,
			Target:   cfg.Target.String(),
			Message:  "malformed HELLO_ACK JSON metadata",
			Cause:    err,
		}
		sharedMetrics.recordError(bErr)
		return nil, bErr
	}
	if !ack.Accepted || ack.Contract != ContractName {
		_ = conn.Close()
		code := ack.RejectCode
		if code == "" {
			code = "PEER_REJECTED_CONTRACT"
		}
		reason := ack.RejectReason
		if reason == "" {
			reason = fmt.Sprintf("peer contract=%q accepted=%v (expected %q)", ack.Contract, ack.Accepted, ContractName)
		}
		bErr := &BridgeError{
			Category: CategoryIncompatibleContract,
			Code:     code,
			Stage:    StageBeforeWrite,
			Target:   cfg.Target.String(),
			Message:  reason,
			Cause:    ErrIncompatiblePeer,
		}
		sharedMetrics.recordError(bErr)
		return nil, bErr
	}

	for _, reqCap := range cfg.RequiredCapabilities {
		found := false
		for _, gotCap := range ack.Capabilities {
			if strings.EqualFold(strings.TrimSpace(reqCap), strings.TrimSpace(gotCap)) {
				found = true
				break
			}
		}
		if !found {
			_ = conn.Close()
			bErr := &BridgeError{
				Category: CategoryIncompatibleContract,
				Code:     "MISSING_REQUIRED_CAPABILITY",
				Stage:    StageBeforeWrite,
				Target:   cfg.Target.String(),
				Message:  fmt.Sprintf("peer %q does not advertise required capability %q (peer caps: %v)", ack.Service, reqCap, ack.Capabilities),
				Cause:    ErrIncompatiblePeer,
			}
			sharedMetrics.recordError(bErr)
			return nil, bErr
		}
	}

	negMeta := cfg.MaxMetaBytes
	if ack.MaxMetaBytes > 0 && ack.MaxMetaBytes < negMeta {
		negMeta = ack.MaxMetaBytes
	}
	negPay := cfg.MaxPayloadBytes
	if ack.MaxPayloadBytes > 0 && ack.MaxPayloadBytes < negPay {
		negPay = ack.MaxPayloadBytes
	}

	c := &Client{
		cfg:            cfg,
		conn:           conn,
		peerAck:        ack,
		negotiatedMeta: negMeta,
		negotiatedPay:  negPay,
		metrics:        sharedMetrics,
		inFlSem:        make(chan struct{}, cfg.MaxInFlightPerConn),
		hostSem:        make(chan struct{}, cfg.MaxHostCallsInFlight),
		hostCancels:    make(map[uint64]context.CancelFunc),
		pending:        make(map[uint64]*pendingCall),
		closeCh:        make(chan struct{}),
	}
	go c.readLoop()
	return c, nil
}

// PeerHandshake returns the negotiated HelloAckMeta reported by the worker.
func (c *Client) PeerHandshake() HelloAckMeta {
	return c.peerAck
}

// Healthy reports whether the client connection is open and not draining.
func (c *Client) Healthy() bool {
	return !c.closed.Load() && !c.draining.Load()
}

// Metrics returns the atomic telemetry counters associated with this Client.
func (c *Client) Metrics() *BridgeMetrics {
	return c.metrics
}

func (c *Client) writeFrameLocked(f *Frame) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if c.closed.Load() {
		return ErrBridgeClosed
	}
	raw, err := EncodeFrameBytes(f, c.negotiatedMeta, c.negotiatedPay)
	if err != nil {
		return err
	}
	_ = c.conn.SetWriteDeadline(time.Now().Add(c.cfg.WriteTimeout))
	n, wErr := c.conn.Write(raw)
	_ = c.conn.SetWriteDeadline(time.Time{})
	if n > 0 {
		c.metrics.BytesDownstreamToUp.Add(uint64(n))
	}
	if wErr != nil {
		if n > 0 {
			return &BridgeError{
				Category:      CategoryUncertainOutcome,
				Code:          "PARTIAL_FRAME_WRITE",
				Stage:         StageDispatchedUncertain,
				Uncertain:     true,
				Target:        c.cfg.Target.String(),
				CorrelationID: f.CorrelationID,
				Message:       "connection broke during frame write; partial bytes sent, never replayed",
				Cause:         wErr,
			}
		}
		return &BridgeError{
			Category:      CategoryUpstreamUnavailable,
			Code:          "FRAME_WRITE_FAILED",
			Stage:         StageBeforeWrite,
			Uncertain:     false,
			Target:        c.cfg.Target.String(),
			CorrelationID: f.CorrelationID,
			Message:       "failed writing frame before bytes entered socket",
			Cause:         wErr,
		}
	}
	return nil
}

// Ping verifies wire liveness using FramePing -> FramePong.
func (c *Client) Ping(ctx context.Context) error {
	if c.closed.Load() {
		return ErrBridgeClosed
	}
	corrID := c.corrSeq.Add(1)
	pc := &pendingCall{
		corrID: corrID,
		respCh: make(chan *Frame, 1),
		errCh:  make(chan error, 1),
	}
	c.pendMu.Lock()
	c.pending[corrID] = pc
	c.pendMu.Unlock()
	defer func() {
		c.pendMu.Lock()
		delete(c.pending, corrID)
		c.pendMu.Unlock()
	}()

	if err := c.writeFrameLocked(&Frame{Type: FramePing, CorrelationID: corrID}); err != nil {
		return err
	}
	select {
	case <-pc.respCh:
		return nil
	case err := <-pc.errCh:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Call executes a correlated unary invocation. If ctx expires or is cancelled after FrameCall
// is dispatched, Call immediately transmits FrameCancel on the wire and returns an explicit
// StageDispatchedUncertain error without replaying the call.
func (c *Client) Call(ctx context.Context, req CallRequest) (*CallResponse, error) {
	if strings.TrimSpace(req.Operation) == "" {
		return nil, &BridgeError{
			Category: CategoryPolicyRejected,
			Code:     "EMPTY_OPERATION",
			Stage:    StageBeforeWrite,
			Target:   c.cfg.Target.String(),
			Message:  "CallRequest.Operation must not be empty",
		}
	}
	if c.closed.Load() || c.draining.Load() {
		return nil, &BridgeError{
			Category: CategoryUpstreamUnavailable,
			Code:     "CLIENT_UNAVAILABLE",
			Stage:    StageBeforeWrite,
			Target:   c.cfg.Target.String(),
			Message:  "bridge client connection is closed or draining",
			Cause:    ErrBridgeClosed,
		}
	}

	select {
	case c.inFlSem <- struct{}{}:
		defer func() { <-c.inFlSem }()
	default:
		bErr := &BridgeError{
			Category: CategoryLocalOverload,
			Code:     "CLIENT_MAX_INFLIGHT",
			Stage:    StageBeforeWrite,
			Target:   c.cfg.Target.String(),
			Message:  "rawgo.bridge/v1 MaxInFlightPerConn exceeded",
			Cause:    ErrOverloaded,
		}
		c.metrics.recordError(bErr)
		return nil, bErr
	}

	corrID := c.corrSeq.Add(1)
	var dlMs int64
	if dl, ok := ctx.Deadline(); ok {
		dlMs = time.Until(dl).Milliseconds()
		if dlMs < 1 {
			dlMs = 1
		}
	}
	metaBytes, err := marshalMeta(CallMeta{
		Operation:   req.Operation,
		DeadlineMs:  dlMs,
		TraceID:     req.TraceID,
		ContentType: req.ContentType,
		Headers:     req.Headers,
	})
	if err != nil {
		return nil, err
	}

	var flags uint8 = FlagEndStream
	if req.Idempotent {
		flags |= FlagIdempotent
	}

	pc := &pendingCall{
		corrID: corrID,
		respCh: make(chan *Frame, 1),
		errCh:  make(chan error, 1),
	}
	c.pendMu.Lock()
	if c.closed.Load() || c.draining.Load() {
		c.pendMu.Unlock()
		return nil, &BridgeError{
			Category: CategoryUpstreamUnavailable,
			Code:     "CLIENT_CLOSED_BEFORE_CALL",
			Stage:    StageBeforeWrite,
			Target:   c.cfg.Target.String(),
			Message:  "bridge client closed before call dispatch",
			Cause:    ErrBridgeClosed,
		}
	}
	c.pending[corrID] = pc
	c.pendMu.Unlock()

	defer func() {
		c.pendMu.Lock()
		delete(c.pending, corrID)
		c.pendMu.Unlock()
	}()

	c.metrics.RequestsStarted.Add(1)
	c.metrics.ActiveInFlight.Add(1)
	defer c.metrics.ActiveInFlight.Add(-1)

	if wErr := c.writeFrameLocked(&Frame{
		Type:          FrameCall,
		Flags:         flags,
		CorrelationID: corrID,
		Meta:          metaBytes,
		Payload:       req.Payload,
	}); wErr != nil {
		c.metrics.recordError(wErr)
		return nil, wErr
	}

	select {
	case respFrame := <-pc.respCh:
		var rm ResponseMeta
		if len(respFrame.Meta) > 0 {
			_ = json.Unmarshal(respFrame.Meta, &rm)
		}
		if rm.Status == 0 {
			rm.Status = 200
		}
		c.metrics.RequestsCompleted.Add(1)
		return &CallResponse{
			CorrelationID: corrID,
			Status:        rm.Status,
			ContentType:   rm.ContentType,
			Headers:       rm.Headers,
			Payload:       respFrame.Payload,
		}, nil

	case callErr := <-pc.errCh:
		c.metrics.recordError(callErr)
		return nil, callErr

	case <-ctx.Done():
		// Best-effort cooperative cancellation frame over the wire!
		_ = c.writeFrameLocked(&Frame{
			Type:          FrameCancel,
			CorrelationID: corrID,
		})
		cat := CategoryDownstreamCancelled
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			cat = CategoryTimeout
		}
		bErr := &BridgeError{
			Category:      cat,
			Code:          "CALL_CANCELLED_AFTER_DISPATCH",
			Stage:         StageDispatchedUncertain,
			Uncertain:     true,
			Target:        c.cfg.Target.String(),
			CorrelationID: corrID,
			Message:       "caller context ended after FrameCall dispatch; FrameCancel sent, call not replayed",
			Cause:         ctx.Err(),
		}
		c.metrics.recordError(bErr)
		return nil, bErr
	}
}

// CallStream executes a correlated server-streaming invocation, invoking onChunk sequentially
// for each FrameStreamChunk until FrameStreamEnd completes the stream.
func (c *Client) CallStream(ctx context.Context, req CallRequest, onChunk func(StreamChunk) error) (*CallResponse, error) {
	if strings.TrimSpace(req.Operation) == "" {
		return nil, &BridgeError{
			Category: CategoryPolicyRejected,
			Code:     "EMPTY_OPERATION",
			Stage:    StageBeforeWrite,
			Target:   c.cfg.Target.String(),
			Message:  "CallRequest.Operation must not be empty",
		}
	}
	if c.closed.Load() || c.draining.Load() {
		return nil, &BridgeError{
			Category: CategoryUpstreamUnavailable,
			Code:     "CLIENT_UNAVAILABLE",
			Stage:    StageBeforeWrite,
			Target:   c.cfg.Target.String(),
			Message:  "bridge client connection is closed or draining",
			Cause:    ErrBridgeClosed,
		}
	}

	select {
	case c.inFlSem <- struct{}{}:
		defer func() { <-c.inFlSem }()
	default:
		bErr := &BridgeError{
			Category: CategoryLocalOverload,
			Code:     "CLIENT_MAX_INFLIGHT",
			Stage:    StageBeforeWrite,
			Target:   c.cfg.Target.String(),
			Message:  "rawgo.bridge/v1 MaxInFlightPerConn exceeded",
			Cause:    ErrOverloaded,
		}
		c.metrics.recordError(bErr)
		return nil, bErr
	}

	corrID := c.corrSeq.Add(1)
	var dlMs int64
	if dl, ok := ctx.Deadline(); ok {
		dlMs = time.Until(dl).Milliseconds()
		if dlMs < 1 {
			dlMs = 1
		}
	}
	metaBytes, err := marshalMeta(CallMeta{
		Operation:   req.Operation,
		DeadlineMs:  dlMs,
		TraceID:     req.TraceID,
		ContentType: req.ContentType,
		Headers:     req.Headers,
	})
	if err != nil {
		return nil, err
	}

	var flags uint8 = FlagEndStream | FlagStreaming
	if req.Idempotent {
		flags |= FlagIdempotent
	}

	pc := &pendingCall{
		corrID:    corrID,
		streaming: true,
		respCh:    make(chan *Frame, 1),
		chunkCh:   make(chan *Frame, 32),
		errCh:     make(chan error, 1),
	}
	c.pendMu.Lock()
	if c.closed.Load() || c.draining.Load() {
		c.pendMu.Unlock()
		return nil, ErrBridgeClosed
	}
	c.pending[corrID] = pc
	c.pendMu.Unlock()

	defer func() {
		c.pendMu.Lock()
		delete(c.pending, corrID)
		c.pendMu.Unlock()
	}()

	c.metrics.RequestsStarted.Add(1)
	c.metrics.ActiveInFlight.Add(1)
	defer c.metrics.ActiveInFlight.Add(-1)

	if wErr := c.writeFrameLocked(&Frame{
		Type:          FrameCall,
		Flags:         flags,
		CorrelationID: corrID,
		Meta:          metaBytes,
		Payload:       req.Payload,
	}); wErr != nil {
		c.metrics.recordError(wErr)
		return nil, wErr
	}

	var seqFallback uint64
	for {
		select {
		case chunkFrame, ok := <-pc.chunkCh:
			if !ok {
				// Stream chunks finished; inspect terminal response or error.
				select {
				case endFrame := <-pc.respCh:
					var rm ResponseMeta
					if len(endFrame.Meta) > 0 {
						_ = json.Unmarshal(endFrame.Meta, &rm)
					}
					if rm.Status == 0 {
						rm.Status = 200
					}
					c.metrics.RequestsCompleted.Add(1)
					return &CallResponse{
						CorrelationID: corrID,
						Status:        rm.Status,
						ContentType:   rm.ContentType,
						Headers:       rm.Headers,
						Payload:       endFrame.Payload,
					}, nil
				case callErr := <-pc.errCh:
					c.metrics.recordError(callErr)
					return nil, callErr
				}
			}
			seqFallback++
			var sm StreamMeta
			if len(chunkFrame.Meta) > 0 {
				_ = json.Unmarshal(chunkFrame.Meta, &sm)
			}
			if sm.Sequence == 0 {
				sm.Sequence = seqFallback
			}
			if onChunk != nil {
				if cbErr := onChunk(StreamChunk{
					CorrelationID: corrID,
					Sequence:      sm.Sequence,
					ContentType:   sm.ContentType,
					Payload:       chunkFrame.Payload,
				}); cbErr != nil {
					_ = c.writeFrameLocked(&Frame{Type: FrameCancel, CorrelationID: corrID})
					return nil, cbErr
				}
			}

		case callErr := <-pc.errCh:
			c.metrics.recordError(callErr)
			return nil, callErr

		case <-ctx.Done():
			_ = c.writeFrameLocked(&Frame{Type: FrameCancel, CorrelationID: corrID})
			cat := CategoryDownstreamCancelled
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				cat = CategoryTimeout
			}
			bErr := &BridgeError{
				Category:      cat,
				Code:          "STREAM_CANCELLED_AFTER_DISPATCH",
				Stage:         StageDispatchedUncertain,
				Uncertain:     true,
				Target:        c.cfg.Target.String(),
				CorrelationID: corrID,
				Message:       "stream context ended after dispatch; FrameCancel transmitted",
				Cause:         ctx.Err(),
			}
			c.metrics.recordError(bErr)
			return nil, bErr
		}
	}
}

func (c *Client) readLoop() {
	br := bufio.NewReaderSize(c.conn, 32*1024)
	for {
		f, err := DecodeFrame(br, c.negotiatedMeta, c.negotiatedPay)
		if err != nil {
			c.abortAllPending(err)
			return
		}
		frameBytes := WireHeaderSize + len(f.Meta) + len(f.Payload)
		c.metrics.BytesUpstreamToDown.Add(uint64(frameBytes))

		switch f.Type {
		case FramePing:
			_ = c.writeFrameLocked(&Frame{
				Type:          FramePong,
				CorrelationID: f.CorrelationID,
				Payload:       f.Payload,
			})

		case FrameGoAway:
			c.draining.Store(true)

		case FrameCancel:
			c.hostCancelMu.Lock()
			fn := c.hostCancels[f.CorrelationID]
			delete(c.hostCancels, f.CorrelationID)
			c.hostCancelMu.Unlock()
			if fn != nil {
				fn()
			}

		case FrameCall:
			c.handleWorkerReverseCall(f)

		case FramePong, FrameResponse:
			c.pendMu.Lock()
			pc := c.pending[f.CorrelationID]
			c.pendMu.Unlock()
			if pc != nil {
				pc.doneOnce.Do(func() {
					pc.respCh <- f
					if pc.streaming && pc.closedChunk.CompareAndSwap(false, true) {
						close(pc.chunkCh)
					}
				})
			}

		case FrameStreamChunk:
			c.pendMu.Lock()
			pc := c.pending[f.CorrelationID]
			c.pendMu.Unlock()
			if pc != nil && pc.streaming && !pc.closedChunk.Load() {
				select {
				case pc.chunkCh <- f:
				case <-c.closeCh:
				}
			}

		case FrameStreamEnd:
			c.pendMu.Lock()
			pc := c.pending[f.CorrelationID]
			c.pendMu.Unlock()
			if pc != nil {
				pc.doneOnce.Do(func() {
					pc.respCh <- f
					if pc.streaming && pc.closedChunk.CompareAndSwap(false, true) {
						close(pc.chunkCh)
					}
				})
			}

		case FrameError:
			c.pendMu.Lock()
			pc := c.pending[f.CorrelationID]
			c.pendMu.Unlock()
			if pc != nil {
				var em ErrorMeta
				_ = json.Unmarshal(f.Meta, &em)
				cat := em.Category
				if cat == "" {
					cat = CategoryUpstreamProtocolError
				}
				code := em.Code
				if code == "" {
					code = "UPSTREAM_WORKER_ERROR"
				}
				// Because the worker explicitly sent a structured FrameError for this correlation ID,
				// delivery stage is StageConfirmed (or StageBeforeWrite if retryable overload).
				stage := StageConfirmed
				if em.Retryable {
					stage = StageBeforeWrite
				}
				pc.fail(&BridgeError{
					Category:      cat,
					Code:          code,
					Stage:         stage,
					Uncertain:     false,
					Target:        c.cfg.Target.String(),
					CorrelationID: f.CorrelationID,
					Message:       em.Message,
				})
			}
		}
	}
}

func (c *Client) handleWorkerReverseCall(f *Frame) {
	if c.cfg.HostHandler == nil {
		em, _ := marshalMeta(ErrorMeta{
			Category: CategorySelectionRejected,
			Code:     "HOST_CALLBACKS_DISABLED",
			Message:  "host client did not configure HostHandler for bidirectional calls",
		})
		_ = c.writeFrameLocked(&Frame{Type: FrameError, CorrelationID: f.CorrelationID, Meta: em})
		return
	}
	select {
	case c.hostSem <- struct{}{}:
	default:
		em, _ := marshalMeta(ErrorMeta{
			Category:  CategoryLocalOverload,
			Code:      "HOST_CALLBACK_OVERLOAD",
			Message:   "MaxHostCallsInFlight exceeded",
			Retryable: true,
		})
		_ = c.writeFrameLocked(&Frame{Type: FrameError, CorrelationID: f.CorrelationID, Meta: em})
		return
	}

	var cm CallMeta
	if err := json.Unmarshal(f.Meta, &cm); err != nil {
		<-c.hostSem
		em, _ := marshalMeta(ErrorMeta{
			Category: CategoryUpstreamProtocolError,
			Code:     "INVALID_CALL_META",
			Message:  err.Error(),
		})
		_ = c.writeFrameLocked(&Frame{Type: FrameError, CorrelationID: f.CorrelationID, Meta: em})
		return
	}

	baseCtx := context.Background()
	var hCtx context.Context
	var hCancel context.CancelFunc
	if cm.DeadlineMs > 0 {
		hCtx, hCancel = context.WithTimeout(baseCtx, time.Duration(cm.DeadlineMs)*time.Millisecond)
	} else {
		hCtx, hCancel = context.WithTimeout(baseCtx, 10*time.Second)
	}
	c.hostCancelMu.Lock()
	c.hostCancels[f.CorrelationID] = hCancel
	c.hostCancelMu.Unlock()

	go func(frame *Frame, meta CallMeta, ctx context.Context, cancel context.CancelFunc) {
		defer func() {
			cancel()
			c.hostCancelMu.Lock()
			delete(c.hostCancels, frame.CorrelationID)
			c.hostCancelMu.Unlock()
			<-c.hostSem
		}()

		c.metrics.HostCallbacksHandled.Add(1)
		cc := &CallContext{
			CorrelationID: frame.CorrelationID,
			Operation:     meta.Operation,
			TraceID:       meta.TraceID,
			ContentType:   meta.ContentType,
			Headers:       meta.Headers,
			Idempotent:    frame.Flags&FlagIdempotent != 0,
			Payload:       frame.Payload,
			RemoteAddr:    c.conn.RemoteAddr(),
		}
		resp, err := c.cfg.HostHandler(ctx, cc)
		if err != nil {
			cat := CategoryOf(err)
			code := "HOST_HANDLER_ERROR"
			var be *BridgeError
			if errors.As(err, &be) && be.Code != "" {
				code = be.Code
			}
			em, _ := marshalMeta(ErrorMeta{Category: cat, Code: code, Message: err.Error()})
			_ = c.writeFrameLocked(&Frame{Type: FrameError, CorrelationID: frame.CorrelationID, Meta: em})
			return
		}
		status := 200
		var ctype string
		var hdrs map[string]string
		var pay []byte
		if resp != nil {
			if resp.Status != 0 {
				status = resp.Status
			}
			ctype = resp.ContentType
			hdrs = resp.Headers
			pay = resp.Payload
		}
		rm, _ := marshalMeta(ResponseMeta{Status: status, ContentType: ctype, Headers: hdrs})
		_ = c.writeFrameLocked(&Frame{
			Type:          FrameResponse,
			Flags:         FlagEndStream,
			CorrelationID: frame.CorrelationID,
			Meta:          rm,
			Payload:       pay,
		})
	}(f, cm, hCtx, hCancel)
}

func (c *Client) abortAllPending(cause error) {
	c.hostCancelMu.Lock()
	for id, fn := range c.hostCancels {
		fn()
		delete(c.hostCancels, id)
	}
	c.hostCancelMu.Unlock()
	c.closeMu.Lock()
	if !c.closed.Swap(true) {
		c.closeErr = cause
		close(c.closeCh)
		_ = c.conn.Close()
	}
	c.closeMu.Unlock()

	c.pendMu.Lock()
	snapshot := make([]*pendingCall, 0, len(c.pending))
	for _, pc := range c.pending {
		snapshot = append(snapshot, pc)
	}
	c.pendMu.Unlock()

	for _, pc := range snapshot {
		// Every call in c.pending had already written its FrameCall onto the wire before the
		// upstream socket died, so its execution state on the worker is strictly UNCERTAIN!
		pc.fail(&BridgeError{
			Category:      CategoryUncertainOutcome,
			Code:          "UPSTREAM_DISCONNECTED_IN_FLIGHT",
			Stage:         StageDispatchedUncertain,
			Uncertain:     true,
			Target:        c.cfg.Target.String(),
			CorrelationID: pc.corrID,
			Message:       "worker disconnected after call was dispatched; outcome is uncertain and was not replayed",
			Cause:         cause,
		})
	}
}

// Close closes the underlying client transport and aborts any still-pending calls.
func (c *Client) Close() error {
	c.abortAllPending(ErrBridgeClosed)
	return nil
}

// ClientPool manages a bounded pool of capability-negotiated rawgo.bridge/v1 Client connections.
// Importantly, ClientPool ONLY reconnects when acquiring a healthy connection BEFORE writing a call;
// it NEVER silently replays a call that failed in StageDispatchedUncertain!
type ClientPool struct {
	cfg     ClientConfig
	metrics BridgeMetrics

	mu      sync.Mutex
	clients []*Client
	rr      atomic.Uint64
	closed  atomic.Bool
}

// NewClientPool validates cfg and constructs a bounded lazy ClientPool without opening sockets on import/init.
func NewClientPool(cfg ClientConfig) (*ClientPool, error) {
	if err := cfg.Policy.ValidateTarget(context.Background(), cfg.Target); err != nil {
		return nil, err
	}
	if cfg.MaxPoolSize <= 0 {
		cfg.MaxPoolSize = 4
	}
	return &ClientPool{cfg: cfg}, nil
}

// Metrics returns the shared BridgeMetrics across all pooled connections.
func (p *ClientPool) Metrics() *BridgeMetrics {
	return &p.metrics
}

func (p *ClientPool) acquire(ctx context.Context) (*Client, error) {
	p.mu.Lock()
	if p.closed.Load() {
		p.mu.Unlock()
		return nil, ErrBridgeClosed
	}

	// Prune dead connections first.
	alive := p.clients[:0]
	for _, c := range p.clients {
		if c.Healthy() {
			alive = append(alive, c)
		} else if c.closed.Load() {
			_ = c.Close()
		} else {
			// Draining via GOAWAY: keep out of new selection, let existing calls finish.
			alive = append(alive, c)
		}
	}
	p.clients = alive

	var healthy []*Client
	for _, c := range p.clients {
		if c.Healthy() {
			healthy = append(healthy, c)
		}
	}
	if len(healthy) >= p.cfg.MaxPoolSize {
		idx := int(p.rr.Add(1)-1) % len(healthy)
		chosen := healthy[idx]
		p.mu.Unlock()
		return chosen, nil
	}
	p.mu.Unlock()

	fresh, err := dialClientWithMetrics(ctx, p.cfg, &p.metrics)
	if err != nil {
		// Fall back to an existing healthy connection if available.
		p.mu.Lock()
		for _, c := range p.clients {
			if c.Healthy() {
				p.mu.Unlock()
				return c, nil
			}
		}
		p.mu.Unlock()
		return nil, err
	}

	p.mu.Lock()
	if p.closed.Load() {
		p.mu.Unlock()
		_ = fresh.Close()
		return nil, ErrBridgeClosed
	}
	p.clients = append(p.clients, fresh)
	p.mu.Unlock()
	return fresh, nil
}

// Call dispatches req over a healthy pooled connection. It retries connection acquisition ONLY
// if a pooled connection failed in StageBeforeWrite (zero bytes sent); it NEVER replays StageDispatchedUncertain.
func (p *ClientPool) Call(ctx context.Context, req CallRequest) (*CallResponse, error) {
	cli, err := p.acquire(ctx)
	if err != nil {
		return nil, err
	}
	resp, callErr := cli.Call(ctx, req)
	if callErr == nil {
		return resp, nil
	}
	// ONLY if zero bytes were written (e.g. pooled socket died idle right before write) may we
	// dial a fresh connection once. NEVER replay StageDispatchedUncertain!
	if StageOf(callErr) == StageBeforeWrite && !IsUncertainOutcome(callErr) &&
		CategoryOf(callErr) == CategoryUpstreamUnavailable && ctx.Err() == nil {
		_ = cli.Close()
		cli2, err2 := p.acquire(ctx)
		if err2 != nil {
			return nil, callErr
		}
		return cli2.Call(ctx, req)
	}
	return nil, callErr
}

// CallStream dispatches a streaming request over a healthy pooled connection without ever
// replaying StageDispatchedUncertain failures.
func (p *ClientPool) CallStream(ctx context.Context, req CallRequest, onChunk func(StreamChunk) error) (*CallResponse, error) {
	cli, err := p.acquire(ctx)
	if err != nil {
		return nil, err
	}
	return cli.CallStream(ctx, req, onChunk)
}

// Close closes all pooled connections and reclaims their sockets.
func (p *ClientPool) Close() error {
	p.closed.Store(true)
	p.mu.Lock()
	list := p.clients
	p.clients = nil
	p.mu.Unlock()
	for _, c := range list {
		_ = c.Close()
	}
	return nil
}

// =============================================================================
// rawgo.bridge/v1 Server (Go Worker / Unified Custom TCPService Endpoint)
// =============================================================================

// UnaryHandler handles a correlated unary rawgo.bridge/v1 call.
type UnaryHandler func(ctx context.Context, call *CallContext) (*CallResponse, error)

// StreamHandler handles a correlated server-streaming rawgo.bridge/v1 call.
type StreamHandler func(ctx context.Context, call *CallContext, stream *StreamWriter) (*CallResponse, error)

// CallContext carries per-call metadata and payload into a Server handler.
type CallContext struct {
	CorrelationID uint64
	Operation     string
	TraceID       string
	ContentType   string
	Headers       map[string]string
	Idempotent    bool
	Payload       []byte
	RemoteAddr    net.Addr
	callPeerFn    func(ctx context.Context, req CallRequest) (*CallResponse, error)
}

// CallPeer invokes a bidirectional host callback over the active rawgo.bridge/v1 connection
// when the connected peer advertised CapBidirectional.
func (cc *CallContext) CallPeer(ctx context.Context, req CallRequest) (*CallResponse, error) {
	if cc == nil || cc.callPeerFn == nil {
		return nil, &BridgeError{
			Category: CategoryIncompatibleContract,
			Code:     "PEER_CALLBACK_UNSUPPORTED",
			Stage:    StageBeforeWrite,
			Message:  "connected peer does not support bidirectional callbacks",
		}
	}
	return cc.callPeerFn(ctx, req)
}

// StreamWriter emits ordered FrameStreamChunk frames for a streaming call.
type StreamWriter struct {
	sendFn func(seq uint64, contentType string, payload []byte) error
	seq    atomic.Uint64
}

// Send writes the next ordered chunk to the caller.
func (sw *StreamWriter) Send(contentType string, payload []byte) error {
	n := sw.seq.Add(1)
	return sw.sendFn(n, contentType, payload)
}

// ServerConfig configures a native Go rawgo.bridge/v1 Server.
type ServerConfig struct {
	ServiceName        string
	HandshakeTimeout   time.Duration
	WriteTimeout       time.Duration
	MaxMetaBytes       uint32
	MaxPayloadBytes    uint32
	MaxInFlightPerConn int
}

// DefaultServerConfig returns safe defaults for a rawgo.bridge/v1 Server.
func DefaultServerConfig(serviceName string) ServerConfig {
	return ServerConfig{
		ServiceName:        serviceName,
		HandshakeTimeout:   3 * time.Second,
		WriteTimeout:       5 * time.Second,
		MaxMetaBytes:       DefaultMaxMetaBytes,
		MaxPayloadBytes:    DefaultMaxPayloadBytes,
		MaxInFlightPerConn: 64,
	}
}

// Server serves the rawgo.bridge/v1 wire protocol over any net.Conn (TCP, TLS, Unix socket, or
// rawgo-unified TCPService.ConnHandler).
type Server struct {
	cfg     ServerConfig
	metrics BridgeMetrics

	mu             sync.RWMutex
	unary          map[string]UnaryHandler
	streams        map[string]StreamHandler
	fallbackUnary  UnaryHandler
	fallbackStream StreamHandler
	draining       atomic.Bool
	connWG         sync.WaitGroup
}

// NewServer constructs a rawgo.bridge/v1 Server.
func NewServer(cfg ServerConfig) *Server {
	if cfg.HandshakeTimeout <= 0 {
		cfg.HandshakeTimeout = 3 * time.Second
	}
	if cfg.WriteTimeout <= 0 {
		cfg.WriteTimeout = 5 * time.Second
	}
	if cfg.MaxMetaBytes == 0 {
		cfg.MaxMetaBytes = DefaultMaxMetaBytes
	}
	if cfg.MaxPayloadBytes == 0 {
		cfg.MaxPayloadBytes = DefaultMaxPayloadBytes
	}
	if cfg.MaxInFlightPerConn <= 0 {
		cfg.MaxInFlightPerConn = 64
	}
	return &Server{
		cfg:     cfg,
		unary:   make(map[string]UnaryHandler),
		streams: make(map[string]StreamHandler),
	}
}

// Handle registers a unary operation handler.
func (s *Server) Handle(operation string, fn UnaryHandler) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.unary[strings.TrimSpace(operation)] = fn
}

// HandleStream registers a streaming operation handler.
func (s *Server) HandleStream(operation string, fn StreamHandler) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.streams[strings.TrimSpace(operation)] = fn
}

// SetFallbackUnaryHandler registers a catch-all unary handler invoked when no exact operation matches.
func (s *Server) SetFallbackUnaryHandler(fn UnaryHandler) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.fallbackUnary = fn
}

// SetFallbackStreamHandler registers a catch-all streaming handler invoked when FlagStreaming is set
// and no exact operation matches.
func (s *Server) SetFallbackStreamHandler(fn StreamHandler) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.fallbackStream = fn
}

// Metrics returns the server's atomic telemetry counters.
func (s *Server) Metrics() *BridgeMetrics {
	return &s.metrics
}

// HandleConn satisfies rawgo-unified's TCPService.ConnHandler directly.
func (s *Server) HandleConn(ctx context.Context, conn net.Conn) error {
	defer func() { _ = conn.Close() }()
	if s.draining.Load() {
		return ErrBridgeClosed
	}

	s.connWG.Add(1)
	defer s.connWG.Done()

	br := bufio.NewReaderSize(conn, 32*1024)
	var writeMu sync.Mutex
	writeFrame := func(f *Frame) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		_ = conn.SetWriteDeadline(time.Now().Add(s.cfg.WriteTimeout))
		err := EncodeFrame(conn, f, s.cfg.MaxMetaBytes, s.cfg.MaxPayloadBytes)
		_ = conn.SetWriteDeadline(time.Time{})
		return err
	}

	// Step 1: Read & validate FrameHello within HandshakeTimeout.
	_ = conn.SetReadDeadline(time.Now().Add(s.cfg.HandshakeTimeout))
	helloFrame, err := DecodeFrame(br, s.cfg.MaxMetaBytes, s.cfg.MaxPayloadBytes)
	_ = conn.SetReadDeadline(time.Time{})
	if err != nil {
		var be *BridgeError
		if errors.As(err, &be) && be.Category == CategoryIncompatibleContract {
			s.metrics.IncompatibleRejects.Add(1)
			ackMeta, _ := marshalMeta(HelloAckMeta{
				Accepted:     false,
				Contract:     ContractName,
				Runtime:      "go",
				Service:      s.cfg.ServiceName,
				RejectCode:   be.Code,
				RejectReason: be.Message,
			})
			_ = writeFrame(&Frame{Type: FrameHelloAck, Meta: ackMeta})
		}
		return err
	}

	if helloFrame.Type != FrameHello {
		s.metrics.IncompatibleRejects.Add(1)
		ackMeta, _ := marshalMeta(HelloAckMeta{
			Accepted:     false,
			Contract:     ContractName,
			Runtime:      "go",
			Service:      s.cfg.ServiceName,
			RejectCode:   "EXPECTED_HELLO",
			RejectReason: "first frame must be HELLO",
		})
		_ = writeFrame(&Frame{Type: FrameHelloAck, Meta: ackMeta})
		return ErrIncompatiblePeer
	}

	var hm HelloMeta
	if err := json.Unmarshal(helloFrame.Meta, &hm); err != nil || hm.Contract != ContractName {
		s.metrics.IncompatibleRejects.Add(1)
		ackMeta, _ := marshalMeta(HelloAckMeta{
			Accepted:     false,
			Contract:     ContractName,
			Runtime:      "go",
			Service:      s.cfg.ServiceName,
			RejectCode:   "INCOMPATIBLE_CONTRACT",
			RejectReason: fmt.Sprintf("unsupported contract %q (expected %q)", hm.Contract, ContractName),
		})
		_ = writeFrame(&Frame{Type: FrameHelloAck, Meta: ackMeta})
		return ErrIncompatiblePeer
	}

	negMeta := s.cfg.MaxMetaBytes
	if hm.MaxMetaBytes > 0 && hm.MaxMetaBytes < negMeta {
		negMeta = hm.MaxMetaBytes
	}
	negPay := s.cfg.MaxPayloadBytes
	if hm.MaxPayloadBytes > 0 && hm.MaxPayloadBytes < negPay {
		negPay = hm.MaxPayloadBytes
	}

	ackMeta, _ := marshalMeta(HelloAckMeta{
		Accepted:        true,
		Contract:        ContractName,
		Runtime:         "go",
		Service:         s.cfg.ServiceName,
		Capabilities:    []string{CapUnary, CapStreaming, CapCancel, CapGoAway, CapBidirectional},
		MaxMetaBytes:    negMeta,
		MaxPayloadBytes: negPay,
	})
	if err := writeFrame(&Frame{Type: FrameHelloAck, Meta: ackMeta}); err != nil {
		return err
	}

	var (
		cancelMu   sync.Mutex
		cancels    = make(map[uint64]context.CancelFunc)
		revMu      sync.Mutex
		revPending = make(map[uint64]*pendingCall)
		revSeq     atomic.Uint64
		callWG     sync.WaitGroup
		sem        = make(chan struct{}, s.cfg.MaxInFlightPerConn)
		lastCorr   atomic.Uint64
	)

	callPeer := func(pCtx context.Context, req CallRequest) (*CallResponse, error) {
		cid := revSeq.Add(1)
		var dlMs int64
		if dl, ok := pCtx.Deadline(); ok {
			dlMs = time.Until(dl).Milliseconds()
			if dlMs < 1 {
				dlMs = 1
			}
		}
		mb, mErr := marshalMeta(CallMeta{
			Operation:   req.Operation,
			DeadlineMs:  dlMs,
			TraceID:     req.TraceID,
			ContentType: req.ContentType,
			Headers:     req.Headers,
		})
		if mErr != nil {
			return nil, mErr
		}
		pc := &pendingCall{
			corrID: cid,
			respCh: make(chan *Frame, 1),
			errCh:  make(chan error, 1),
		}
		revMu.Lock()
		revPending[cid] = pc
		revMu.Unlock()
		defer func() {
			revMu.Lock()
			delete(revPending, cid)
			revMu.Unlock()
		}()
		if wErr := writeFrame(&Frame{
			Type:          FrameCall,
			Flags:         FlagEndStream,
			CorrelationID: cid,
			Meta:          mb,
			Payload:       req.Payload,
		}); wErr != nil {
			return nil, wErr
		}
		select {
		case rf := <-pc.respCh:
			var rm ResponseMeta
			if len(rf.Meta) > 0 {
				_ = json.Unmarshal(rf.Meta, &rm)
			}
			if rm.Status == 0 {
				rm.Status = 200
			}
			return &CallResponse{
				CorrelationID: cid,
				Status:        rm.Status,
				ContentType:   rm.ContentType,
				Headers:       rm.Headers,
				Payload:       rf.Payload,
			}, nil
		case e := <-pc.errCh:
			return nil, e
		case <-pCtx.Done():
			_ = writeFrame(&Frame{Type: FrameCancel, CorrelationID: cid})
			return nil, pCtx.Err()
		}
	}

	stopWatch := make(chan struct{})
	defer close(stopWatch)
	go func() {
		select {
		case <-ctx.Done():
			goAwayBytes, _ := marshalMeta(GoAwayMeta{
				LastCorrelationID: lastCorr.Load(),
				Reason:            "server_draining",
			})
			_ = writeFrame(&Frame{Type: FrameGoAway, Meta: goAwayBytes})
			_ = conn.SetReadDeadline(time.Now().Add(50 * time.Millisecond))
		case <-stopWatch:
		}
	}()

	for {
		f, rErr := DecodeFrame(br, negMeta, negPay)
		if rErr != nil {
			break
		}
		switch f.Type {
		case FramePing:
			_ = writeFrame(&Frame{Type: FramePong, CorrelationID: f.CorrelationID, Payload: f.Payload})

		case FrameResponse:
			revMu.Lock()
			pc := revPending[f.CorrelationID]
			revMu.Unlock()
			if pc != nil {
				pc.doneOnce.Do(func() { pc.respCh <- f })
			}

		case FrameError:
			revMu.Lock()
			pc := revPending[f.CorrelationID]
			revMu.Unlock()
			if pc != nil {
				var em ErrorMeta
				_ = json.Unmarshal(f.Meta, &em)
				pc.fail(&BridgeError{
					Category:      em.Category,
					Code:          em.Code,
					Stage:         StageConfirmed,
					CorrelationID: f.CorrelationID,
					Message:       em.Message,
				})
			}

		case FrameCancel:
			cancelMu.Lock()
			fn := cancels[f.CorrelationID]
			delete(cancels, f.CorrelationID)
			cancelMu.Unlock()
			if fn != nil {
				s.metrics.DownstreamCancels.Add(1)
				fn()
			}

		case FrameCall:
			lastCorr.Store(f.CorrelationID)
			if s.draining.Load() {
				em, _ := marshalMeta(ErrorMeta{
					Category:  CategoryUpstreamUnavailable,
					Code:      "SERVER_DRAINING",
					Message:   "worker is draining",
					Retryable: true,
				})
				_ = writeFrame(&Frame{Type: FrameError, CorrelationID: f.CorrelationID, Meta: em})
				continue
			}

			select {
			case sem <- struct{}{}:
			default:
				s.metrics.OverloadRejections.Add(1)
				em, _ := marshalMeta(ErrorMeta{
					Category:  CategoryLocalOverload,
					Code:      "WORKER_OVERLOADED",
					Message:   "MaxInFlightPerConn reached",
					Retryable: true,
				})
				_ = writeFrame(&Frame{Type: FrameError, CorrelationID: f.CorrelationID, Meta: em})
				continue
			}

			var cm CallMeta
			if err := json.Unmarshal(f.Meta, &cm); err != nil {
				<-sem
				em, _ := marshalMeta(ErrorMeta{
					Category: CategoryUpstreamProtocolError,
					Code:     "INVALID_CALL_META",
					Message:  err.Error(),
				})
				_ = writeFrame(&Frame{Type: FrameError, CorrelationID: f.CorrelationID, Meta: em})
				continue
			}

			var callCtx context.Context
			var callCancel context.CancelFunc
			if cm.DeadlineMs > 0 {
				callCtx, callCancel = context.WithTimeout(ctx, time.Duration(cm.DeadlineMs)*time.Millisecond)
			} else {
				callCtx, callCancel = context.WithCancel(ctx)
			}

			cancelMu.Lock()
			cancels[f.CorrelationID] = callCancel
			cancelMu.Unlock()

			callWG.Add(1)
			go func(frame *Frame, meta CallMeta, cCtx context.Context, cCancel context.CancelFunc) {
				defer func() {
					cCancel()
					cancelMu.Lock()
					delete(cancels, frame.CorrelationID)
					cancelMu.Unlock()
					<-sem
					callWG.Done()
				}()

				s.metrics.RequestsStarted.Add(1)
				s.metrics.ActiveInFlight.Add(1)
				defer s.metrics.ActiveInFlight.Add(-1)

				cc := &CallContext{
					CorrelationID: frame.CorrelationID,
					Operation:     meta.Operation,
					TraceID:       meta.TraceID,
					ContentType:   meta.ContentType,
					Headers:       meta.Headers,
					Idempotent:    frame.Flags&FlagIdempotent != 0,
					Payload:       frame.Payload,
					RemoteAddr:    conn.RemoteAddr(),
					callPeerFn:    callPeer,
				}

				s.mu.RLock()
				sh := s.streams[meta.Operation]
				uh := s.unary[meta.Operation]
				if sh == nil && frame.Flags&FlagStreaming != 0 {
					sh = s.fallbackStream
				}
				if sh == nil && uh == nil {
					uh = s.fallbackUnary
				}
				s.mu.RUnlock()

				if sh != nil {
					sw := &StreamWriter{
						sendFn: func(seq uint64, contentType string, payload []byte) error {
							if cCtx.Err() != nil {
								return cCtx.Err()
							}
							sm, _ := marshalMeta(StreamMeta{Sequence: seq, ContentType: contentType})
							return writeFrame(&Frame{
								Type:          FrameStreamChunk,
								CorrelationID: frame.CorrelationID,
								Meta:          sm,
								Payload:       payload,
							})
						},
					}
					resp, hErr := sh(cCtx, cc, sw)
					if hErr != nil {
						s.sendHandlerError(writeFrame, frame.CorrelationID, hErr)
						return
					}
					status := 200
					var ctype string
					var hdrs map[string]string
					var pay []byte
					if resp != nil {
						if resp.Status != 0 {
							status = resp.Status
						}
						ctype = resp.ContentType
						hdrs = resp.Headers
						pay = resp.Payload
					}
					rm, _ := marshalMeta(ResponseMeta{Status: status, ContentType: ctype, Headers: hdrs})
					if wErr := writeFrame(&Frame{
						Type:          FrameStreamEnd,
						Flags:         FlagEndStream,
						CorrelationID: frame.CorrelationID,
						Meta:          rm,
						Payload:       pay,
					}); wErr == nil {
						s.metrics.RequestsCompleted.Add(1)
					}
					return
				}

				if uh == nil {
					em, _ := marshalMeta(ErrorMeta{
						Category: CategorySelectionRejected,
						Code:     "UNKNOWN_OPERATION",
						Message:  fmt.Sprintf("unknown operation %q", meta.Operation),
					})
					_ = writeFrame(&Frame{Type: FrameError, CorrelationID: frame.CorrelationID, Meta: em})
					return
				}

				resp, hErr := uh(cCtx, cc)
				if hErr != nil {
					s.sendHandlerError(writeFrame, frame.CorrelationID, hErr)
					return
				}
				status := 200
				var ctype string
				var hdrs map[string]string
				var pay []byte
				if resp != nil {
					if resp.Status != 0 {
						status = resp.Status
					}
					ctype = resp.ContentType
					hdrs = resp.Headers
					pay = resp.Payload
				}
				rm, _ := marshalMeta(ResponseMeta{Status: status, ContentType: ctype, Headers: hdrs})
				if wErr := writeFrame(&Frame{
					Type:          FrameResponse,
					Flags:         FlagEndStream,
					CorrelationID: frame.CorrelationID,
					Meta:          rm,
					Payload:       pay,
				}); wErr == nil {
					s.metrics.RequestsCompleted.Add(1)
				}
			}(f, cm, callCtx, callCancel)
		}
	}

	revMu.Lock()
	for _, pc := range revPending {
		pc.fail(ErrBridgeClosed)
	}
	revMu.Unlock()
	callWG.Wait()
	return nil
}

func (s *Server) sendHandlerError(writeFrame func(*Frame) error, corrID uint64, err error) {
	cat := CategoryOf(err)
	code := "HANDLER_ERROR"
	var be *BridgeError
	if errors.As(err, &be) && be.Code != "" {
		code = be.Code
	}
	em, _ := marshalMeta(ErrorMeta{
		Category: cat,
		Code:     code,
		Message:  err.Error(),
	})
	_ = writeFrame(&Frame{Type: FrameError, CorrelationID: corrID, Meta: em})
}

// Serve accepts incoming connections on ln until ctx is cancelled or Shutdown is called.
func (s *Server) Serve(ctx context.Context, ln net.Listener) error {
	stopWatch := make(chan struct{})
	defer close(stopWatch)
	go func() {
		select {
		case <-ctx.Done():
			_ = ln.Close()
		case <-stopWatch:
		}
	}()
	for {
		c, err := ln.Accept()
		if err != nil {
			if s.draining.Load() || ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return nil
			}
			return err
		}
		go func(conn net.Conn) {
			_ = s.HandleConn(ctx, conn)
		}(c)
	}
}

// Shutdown marks the server draining and waits up to ctx for active connections to drain.
func (s *Server) Shutdown(ctx context.Context) error {
	s.draining.Store(true)
	if ctx == nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
	}
	done := make(chan struct{})
	go func() {
		s.connWG.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
