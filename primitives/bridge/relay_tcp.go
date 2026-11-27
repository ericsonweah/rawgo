package bridge

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var relayCopyPool = sync.Pool{
	New: func() any {
		buf := make([]byte, 32*1024)
		return &buf
	},
}

// halfCloseWrite issues TCP/Unix/TLS CloseWrite if supported by conn or an unwrapped net.Conn.
func halfCloseWrite(conn net.Conn) error {
	cur := conn
	for cur != nil {
		if cw, ok := cur.(interface{ CloseWrite() error }); ok {
			return cw.CloseWrite()
		}
		if uw, ok := cur.(interface{ Unwrap() net.Conn }); ok {
			cur = uw.Unwrap()
			continue
		}
		break
	}
	return nil
}

type stallAwareConn struct {
	net.Conn
	stallTimeout time.Duration
}

func (c *stallAwareConn) Read(p []byte) (int, error) {
	if c.stallTimeout > 0 {
		_ = c.Conn.SetReadDeadline(time.Now().Add(c.stallTimeout))
	}
	return c.Conn.Read(p)
}

func (c *stallAwareConn) Write(p []byte) (int, error) {
	if c.stallTimeout > 0 {
		_ = c.Conn.SetWriteDeadline(time.Now().Add(c.stallTimeout))
	}
	return c.Conn.Write(p)
}

func (c *stallAwareConn) Unwrap() net.Conn {
	return c.Conn
}

// TCPRelayConfig configures a bidirectional byte-stream TCPRelay.
type TCPRelayConfig struct {
	Target               TargetEndpoint
	Policy               DestinationPolicy
	StripInitialPrefix   []byte
	DialTimeout          time.Duration
	StallTimeout         time.Duration
	MaxConcurrentStreams int
	EventHook            func(DiagnosticEvent)
}

// DefaultTCPRelayConfig returns safe defaults for relaying TCP streams to an explicit local worker.
func DefaultTCPRelayConfig(target TargetEndpoint) TCPRelayConfig {
	return TCPRelayConfig{
		Target:               target,
		Policy:               DefaultLocalWorkerPolicy(),
		DialTimeout:          3 * time.Second,
		StallTimeout:         30 * time.Second,
		MaxConcurrentStreams: 512,
	}
}

type activePair struct {
	down net.Conn
	up   net.Conn
}

// TCPRelay forwards raw or framed TCP byte streams bidirectionally to a validated TCP/TLS or
// Unix domain socket target with natural OS backpressure, half-close (CloseWrite) propagation,
// bounded concurrency, and explicit uncertain-outcome tracking (never silently replaying).
type TCPRelay struct {
	cfg     TCPRelayConfig
	metrics BridgeMetrics
	sem     chan struct{}

	mu     sync.Mutex
	active map[uint64]activePair
	seq    atomic.Uint64
	wg     sync.WaitGroup
	closed atomic.Bool
}

// NewTCPRelay validates cfg and constructs a TCPRelay without opening connections.
func NewTCPRelay(cfg TCPRelayConfig) (*TCPRelay, error) {
	if strings.TrimSpace(cfg.Target.Network) == "" || strings.TrimSpace(cfg.Target.Address) == "" {
		return nil, &BridgeError{
			Category: CategoryPolicyRejected,
			Code:     "EMPTY_TCP_TARGET",
			Stage:    StageBeforeWrite,
			Message:  "TCPRelay requires an explicit TargetEndpoint",
		}
	}
	if cfg.DialTimeout <= 0 {
		cfg.DialTimeout = 3 * time.Second
	}
	var sem chan struct{}
	if cfg.MaxConcurrentStreams > 0 {
		sem = make(chan struct{}, cfg.MaxConcurrentStreams)
	}
	return &TCPRelay{
		cfg:    cfg,
		sem:    sem,
		active: make(map[uint64]activePair),
	}, nil
}

// Metrics returns the atomic telemetry counters for this relay.
func (r *TCPRelay) Metrics() *BridgeMetrics {
	return &r.metrics
}

// HandleConn satisfies rawgo-unified's TCPService.ConnHandler signature directly.
// It dials the upstream endpoint once (never retrying after any downstream bytes are read/written),
// relays bytes full-duplex with natural backpressure and CloseWrite half-close, and returns a
// typed *BridgeError if a failure occurs.
func (r *TCPRelay) HandleConn(ctx context.Context, downstream net.Conn) error {
	defer func() { _ = downstream.Close() }()

	if r.closed.Load() {
		return ErrBridgeClosed
	}
	if r.sem != nil {
		select {
		case r.sem <- struct{}{}:
			defer func() { <-r.sem }()
		default:
			err := &BridgeError{
				Category: CategoryLocalOverload,
				Code:     "TCP_RELAY_OVERLOADED",
				Stage:    StageBeforeWrite,
				Target:   r.cfg.Target.String(),
				Message:  "TCPRelay MaxConcurrentStreams reached",
			}
			r.metrics.recordError(err)
			r.emit(DiagnosticEvent{
				Timestamp: time.Now(),
				Transport: "tcp",
				Target:    r.cfg.Target.String(),
				Category:  CategoryLocalOverload,
				Stage:     StageBeforeWrite,
				Message:   err.Message,
			})
			return err
		}
	}

	start := time.Now()
	r.metrics.RequestsStarted.Add(1)
	r.metrics.ActiveInFlight.Add(1)
	defer r.metrics.ActiveInFlight.Add(-1)

	upstream, dialErr := DialValidatedStream(ctx, r.cfg.Target, r.cfg.Policy, r.cfg.DialTimeout)
	if dialErr != nil {
		r.metrics.recordError(dialErr)
		r.emit(DiagnosticEvent{
			Timestamp: time.Now(),
			Transport: "tcp",
			Target:    r.cfg.Target.String(),
			Category:  CategoryOf(dialErr),
			Stage:     StageBeforeWrite,
			Duration:  time.Since(start),
			Message:   dialErr.Error(),
		})
		return dialErr
	}
	defer func() { _ = upstream.Close() }()

	id := r.seq.Add(1)
	r.mu.Lock()
	if r.closed.Load() {
		r.mu.Unlock()
		return ErrBridgeClosed
	}
	r.active[id] = activePair{down: downstream, up: upstream}
	r.wg.Add(1)
	r.mu.Unlock()

	defer func() {
		r.mu.Lock()
		delete(r.active, id)
		r.mu.Unlock()
		r.wg.Done()
	}()

	if len(r.cfg.StripInitialPrefix) > 0 {
		pfx := make([]byte, len(r.cfg.StripInitialPrefix))
		if _, err := io.ReadFull(downstream, pfx); err != nil {
			return err
		}
		if !bytes.Equal(pfx, r.cfg.StripInitialPrefix) {
			return &BridgeError{
				Category: CategorySelectionRejected,
				Code:     "PREFIX_MISMATCH",
				Stage:    StageBeforeWrite,
				Target:   r.cfg.Target.String(),
				Message:  "initial stream bytes did not match StripInitialPrefix",
			}
		}
	}

	bytesIn, bytesOut, relayErr := relayBidirectionalStream(ctx, downstream, upstream, r.cfg.StallTimeout, r.cfg.Target.String())
	r.metrics.BytesDownstreamToUp.Add(uint64(bytesIn))
	r.metrics.BytesUpstreamToDown.Add(uint64(bytesOut))

	if relayErr != nil {
		r.metrics.recordError(relayErr)
		r.emit(DiagnosticEvent{
			Timestamp: time.Now(),
			Transport: "tcp",
			Target:    r.cfg.Target.String(),
			Category:  CategoryOf(relayErr),
			Stage:     StageOf(relayErr),
			Uncertain: IsUncertainOutcome(relayErr),
			Duration:  time.Since(start),
			BytesIn:   bytesIn,
			BytesOut:  bytesOut,
			Message:   relayErr.Error(),
		})
		return relayErr
	}

	r.metrics.RequestsCompleted.Add(1)
	r.emit(DiagnosticEvent{
		Timestamp: time.Now(),
		Transport: "tcp",
		Target:    r.cfg.Target.String(),
		Stage:     StageConfirmed,
		Duration:  time.Since(start),
		BytesIn:   bytesIn,
		BytesOut:  bytesOut,
		Message:   "tcp stream relay completed",
	})
	return nil
}

// relayBidirectionalStream copies full-duplex between downstream and upstream with pooled 32 KiB
// buffers, natural backpressure, CloseWrite half-close, context cancellation wakeup, and uncertain
// outcome detection when upstream aborts after receiving downstream payload bytes without replying.
func relayBidirectionalStream(
	ctx context.Context,
	downstream net.Conn,
	upstream net.Conn,
	stallTimeout time.Duration,
	targetLabel string,
) (bytesDownToUp int64, bytesUpToDown int64, err error) {
	var downWrap net.Conn = downstream
	var upWrap net.Conn = upstream
	if stallTimeout > 0 {
		downWrap = &stallAwareConn{Conn: downstream, stallTimeout: stallTimeout}
		upWrap = &stallAwareConn{Conn: upstream, stallTimeout: stallTimeout}
	}

	doneWatch := make(chan struct{})
	defer close(doneWatch)
	go func() {
		select {
		case <-ctx.Done():
			_ = downstream.SetDeadline(time.Now())
			_ = upstream.SetDeadline(time.Now())
		case <-doneWatch:
		}
	}()

	var (
		nDownToUp atomic.Int64
		nUpToDown atomic.Int64
		errDownUp error
		errUpDown error
		copyWG    sync.WaitGroup
	)

	copyWG.Add(2)
	// Downstream -> Upstream
	go func() {
		defer copyWG.Done()
		bp := relayCopyPool.Get().(*[]byte)
		defer relayCopyPool.Put(bp)
		n, cErr := io.CopyBuffer(upWrap, downWrap, *bp)
		nDownToUp.Store(n)
		errDownUp = cErr
		_ = halfCloseWrite(upstream)
	}()

	// Upstream -> Downstream
	go func() {
		defer copyWG.Done()
		bp := relayCopyPool.Get().(*[]byte)
		defer relayCopyPool.Put(bp)
		n, cErr := io.CopyBuffer(downWrap, upWrap, *bp)
		nUpToDown.Store(n)
		errUpDown = cErr
		_ = halfCloseWrite(downstream)
	}()

	copyWG.Wait()

	inB := nDownToUp.Load()
	outB := nUpToDown.Load()

	if ctx.Err() != nil {
		stage := StageBeforeWrite
		uncertain := false
		if inB > 0 && outB == 0 {
			stage = StageDispatchedUncertain
			uncertain = true
		}
		cat := CategoryDownstreamCancelled
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			cat = CategoryTimeout
		}
		return inB, outB, &BridgeError{
			Category:  cat,
			Code:      "STREAM_CONTEXT_ENDED",
			Stage:     stage,
			Uncertain: uncertain,
			Target:    targetLabel,
			Message:   "stream cancelled or timed out",
			Cause:     ctx.Err(),
		}
	}

	firstErr := errUpDown
	if firstErr == nil {
		firstErr = errDownUp
	}
	if firstErr != nil && !errors.Is(firstErr, net.ErrClosed) && !errors.Is(firstErr, io.EOF) {
		var ne net.Error
		if errors.As(firstErr, &ne) && ne.Timeout() {
			uncertain := inB > 0
			stage := StageBeforeWrite
			if uncertain {
				stage = StageDispatchedUncertain
			}
			return inB, outB, &BridgeError{
				Category:  CategoryTimeout,
				Code:      "STREAM_STALL_TIMEOUT",
				Stage:     stage,
				Uncertain: uncertain,
				Target:    targetLabel,
				Message:   "stream exceeded StallTimeout without progress",
				Cause:     firstErr,
			}
		}
		if inB > 0 {
			return inB, outB, &BridgeError{
				Category:  CategoryUncertainOutcome,
				Code:      "UPSTREAM_RESET_AFTER_DISPATCH",
				Stage:     StageDispatchedUncertain,
				Uncertain: true,
				Target:    targetLabel,
				Message:   "upstream connection failed after downstream bytes were dispatched; not replayed",
				Cause:     firstErr,
			}
		}
		return inB, outB, &BridgeError{
			Category: CategoryUpstreamProtocolError,
			Code:     "STREAM_IO_ERROR",
			Stage:    StageBeforeWrite,
			Target:   targetLabel,
			Message:  "stream relay failed before payload dispatch",
			Cause:    firstErr,
		}
	}

	return inB, outB, nil
}

// Shutdown stops accepting new streams and waits up to ctx for active streams to complete
// before forcefully closing any stragglers.
func (r *TCPRelay) Shutdown(ctx context.Context) error {
	r.closed.Store(true)
	if ctx == nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
	}
	done := make(chan struct{})
	go func() {
		r.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		r.mu.Lock()
		for _, pair := range r.active {
			_ = pair.down.Close()
			_ = pair.up.Close()
		}
		r.mu.Unlock()
		r.wg.Wait()
		return ctx.Err()
	}
}

func (r *TCPRelay) emit(ev DiagnosticEvent) {
	if r.cfg.EventHook != nil {
		r.cfg.EventHook(ev)
	}
}
