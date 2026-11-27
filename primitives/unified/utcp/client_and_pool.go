package utcp

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"
)

// RetryPolicy governs transport reconnection backoff and operation replay rules.
//
// Architectural Invariant:
//   - Transport failures occurring in StageNotSent (before any request bytes are written)
//     are safe to retry on a freshly dialed or healthy pooled connection.
//   - Transport failures occurring in StageWriteInProgress or StageWriteCommitted have an
//     uncertain remote outcome (ErrCodeUncertainOutcome). They are NEVER replayed unless
//     the request is explicitly marked Idempotent=true AND RetryIdempotentOnUncertain=true.
type RetryPolicy struct {
	MaxAttempts                int
	InitialBackoff             time.Duration
	MaxBackoff                 time.Duration
	BackoffMultiplier          float64
	Jitter                     bool
	RetryIdempotentOnUncertain bool
}

// DefaultRetryPolicy returns a conservative RetryPolicy that retries pre-write dial/pool
// failures up to 3 attempts and never replays uncertain post-write operations by default.
func DefaultRetryPolicy() RetryPolicy {
	return RetryPolicy{
		MaxAttempts:                3,
		InitialBackoff:             20 * time.Millisecond,
		MaxBackoff:                 500 * time.Millisecond,
		BackoffMultiplier:          2.0,
		Jitter:                     true,
		RetryIdempotentOnUncertain: false,
	}
}

func (p RetryPolicy) computeBackoff(attempt int) time.Duration {
	base := p.InitialBackoff
	if base <= 0 {
		base = 20 * time.Millisecond
	}
	mult := p.BackoffMultiplier
	if mult <= 1.0 {
		mult = 2.0
	}
	d := float64(base)
	for i := 1; i < attempt; i++ {
		d *= mult
		if p.MaxBackoff > 0 && time.Duration(d) >= p.MaxBackoff {
			d = float64(p.MaxBackoff)
			break
		}
	}
	dur := time.Duration(d)
	if p.MaxBackoff > 0 && dur > p.MaxBackoff {
		dur = p.MaxBackoff
	}
	if p.Jitter && dur > 1 {
		var b [8]byte
		if _, err := rand.Read(b[:]); err == nil {
			n := binary.BigEndian.Uint64(b[:])
			// Full jitter in [dur/2, dur].
			half := uint64(dur) / 2
			if half > 0 {
				dur = time.Duration(half + (n % half))
			}
		}
	}
	return dur
}

// ClientConfig configures a TCP Client, its connection pool, framing, TLS, and retry semantics.
type ClientConfig struct {
	Addr                   string
	Network                string // "tcp", "tcp4", or "tcp6" (default "tcp")
	Dialer                 func(ctx context.Context, network, addr string) (net.Conn, error)
	ProductionMode         bool
	AllowInsecurePlaintext bool
	TLS                    *TLSConfig

	Framer Framer
	Codec  Codec

	DialTimeout           time.Duration
	HandshakeTimeout      time.Duration
	WriteTimeout          time.Duration
	DefaultRequestTimeout time.Duration

	MaxFrameBytes   int
	ReadBufferBytes int

	PoolMaxActive       int
	PoolMaxIdle         int
	PoolMaxConnLifetime time.Duration
	PoolMaxIdleTime     time.Duration
	PoolAcquireTimeout  time.Duration
	MaxInFlightPerConn  int

	KeepAliveEnabled bool
	KeepAlivePeriod  time.Duration
	TCPNoDelay       bool

	RetryPolicy   RetryPolicy
	PushHandler   func(env *Envelope)
	StreamHandler func(env *Envelope)
	HealthCheck   func(ctx context.Context, conn *ClientConn) error
	EventHook     EventHook
	Metrics       *MetricsCollector
}

// DefaultClientConfig returns a production-ready baseline ClientConfig for addr.
func DefaultClientConfig(addr string) ClientConfig {
	return ClientConfig{
		Addr:                   addr,
		Network:                "tcp",
		AllowInsecurePlaintext: true,
		Framer:                 NewEnvelopeFramer(),
		Codec:                  JSONCodec{DisallowUnknownFields: true},
		DialTimeout:            5 * time.Second,
		HandshakeTimeout:       5 * time.Second,
		WriteTimeout:           10 * time.Second,
		DefaultRequestTimeout:  15 * time.Second,
		MaxFrameBytes:          1 << 20, // 1 MiB
		ReadBufferBytes:        8192,
		PoolMaxActive:          8,
		PoolMaxIdle:            4,
		PoolMaxConnLifetime:    30 * time.Minute,
		PoolMaxIdleTime:        5 * time.Minute,
		PoolAcquireTimeout:     5 * time.Second,
		MaxInFlightPerConn:     64,
		KeepAliveEnabled:       true,
		KeepAlivePeriod:        30 * time.Second,
		TCPNoDelay:             true,
		RetryPolicy:            DefaultRetryPolicy(),
	}
}

// Validate checks ClientConfig for security or resource configuration errors.
func (cfg *ClientConfig) Validate() error {
	if cfg == nil {
		return NewTCPError(ErrCodeBadRequest, StageNotSent, "rawtcp: nil ClientConfig", nil)
	}
	if cfg.Addr == "" && cfg.Dialer == nil {
		return NewTCPError(ErrCodeBadRequest, StageNotSent, "rawtcp: ClientConfig requires Addr or custom Dialer", nil)
	}
	if cfg.Network == "" {
		cfg.Network = "tcp"
	}
	if cfg.ProductionMode && cfg.TLS == nil && !cfg.AllowInsecurePlaintext {
		return NewTCPError(ErrCodeHandshakeFailed, StageNotSent,
			"rawtcp: Client ProductionMode requires TLSConfig or explicit AllowInsecurePlaintext=true", nil)
	}
	if cfg.MaxFrameBytes <= 0 {
		cfg.MaxFrameBytes = 1 << 20
	}
	if cfg.ReadBufferBytes <= 0 {
		cfg.ReadBufferBytes = 8192
	}
	if cfg.PoolMaxActive <= 0 {
		cfg.PoolMaxActive = 8
	}
	if cfg.PoolMaxIdle <= 0 {
		cfg.PoolMaxIdle = 4
	}
	if cfg.PoolMaxIdle > cfg.PoolMaxActive {
		cfg.PoolMaxIdle = cfg.PoolMaxActive
	}
	if cfg.MaxInFlightPerConn <= 0 {
		cfg.MaxInFlightPerConn = 64
	}
	if cfg.Framer == nil {
		cfg.Framer = NewEnvelopeFramer()
	}
	if cfg.Codec == nil {
		cfg.Codec = JSONCodec{DisallowUnknownFields: true}
	}
	return nil
}

// Request describes an outbound application message for Client.Call, Client.SendWithAck, or Client.SendOneWay.
type Request struct {
	Route          string
	Payload        []byte
	Meta           map[string]string
	Idempotent     bool
	IdempotencyKey string
	Compress       bool
	AckRequired    bool
}

// Response describes a correlated response received from the server, including the
// connection generation ID and the number of attempts executed.
type Response struct {
	Status         uint16
	Flags          EnvelopeFlags
	CorrelationID  uint64
	ConnGeneration uint64
	Attempts       int
	Stage          DeliveryStage
	Meta           map[string]string
	Payload        []byte
	codec          Codec
}

// Bind unmarshals the response payload into dst using the Client's configured Codec.
func (r *Response) Bind(dst any) error {
	if r == nil {
		return ErrBadRequest
	}
	c := r.codec
	if c == nil {
		c = JSONCodec{}
	}
	return c.Unmarshal(r.Payload, dst)
}

// =============================================================================
// Exclusive Client Connection Checkout (Raw-Stream & Sequential Framers)
// =============================================================================

// ClientConn is an exclusively owned pooled connection checked out via Client.AcquireExclusive.
// If any partial write, truncated frame, or unread buffered data occurs, ClientConn marks
// itself tainted and Release() closes and evicts it rather than returning it to the idle pool.
type ClientConn struct {
	client     *Client
	genID      uint64
	raw        net.Conn
	br         *bufio.Reader
	framer     Framer
	createdAt  time.Time
	lastUsedAt time.Time
	tainted    atomic.Bool
	released   atomic.Bool
	closed     atomic.Bool
}

// Generation returns the monotonic connection generation epoch.
func (cc *ClientConn) Generation() uint64 { return cc.genID }

// RawConn returns the underlying net.Conn for direct stream reads/writes.
func (cc *ClientConn) RawConn() net.Conn { return cc.raw }

// Reader returns the connection's buffered reader.
func (cc *ClientConn) Reader() *bufio.Reader { return cc.br }

// MarkTainted marks the connection state as potentially corrupted so Release() destroys it.
func (cc *ClientConn) MarkTainted() {
	if cc.tainted.CompareAndSwap(false, true) && cc.client != nil && cc.client.metrics != nil {
		cc.client.metrics.CorruptedConnsEvicted.Add(1)
	}
}

// IsTainted reports whether the connection has been marked tainted/corrupted.
func (cc *ClientConn) IsTainted() bool { return cc.tainted.Load() }

// WriteFrame writes a single frame using the configured Framer, tainting the connection
// if a partial write or socket error occurs.
func (cc *ClientConn) WriteFrame(payload []byte) error {
	if cc == nil || cc.closed.Load() {
		return ErrClosed
	}
	if cc.tainted.Load() {
		return ErrCorruptedConn
	}
	if cc.client.cfg.WriteTimeout > 0 {
		_ = cc.raw.SetWriteDeadline(time.Now().Add(cc.client.cfg.WriteTimeout))
	}
	if err := cc.framer.WriteFrame(cc.raw, payload); err != nil {
		cc.MarkTainted()
		return err
	}
	cc.lastUsedAt = time.Now()
	cc.client.metrics.FramesWritten.Add(1)
	cc.client.metrics.BytesWritten.Add(uint64(len(payload)))
	return nil
}

// ReadFrame reads a single frame under ctx's deadline, tainting the connection if a timeout,
// truncation, or framing error occurs.
func (cc *ClientConn) ReadFrame(ctx context.Context) ([]byte, error) {
	if cc == nil || cc.closed.Load() {
		return nil, ErrClosed
	}
	if cc.tainted.Load() {
		return nil, ErrCorruptedConn
	}
	if err := ctx.Err(); err != nil {
		return nil, NewTCPError(ErrCodeCancelled, StageNotSent, "rawtcp: context cancelled before ReadFrame", err)
	}

	dl, hasDL := ctx.Deadline()
	if !hasDL && cc.client.cfg.DefaultRequestTimeout > 0 {
		dl = time.Now().Add(cc.client.cfg.DefaultRequestTimeout)
		hasDL = true
	}
	if hasDL {
		_ = cc.raw.SetReadDeadline(dl)
		defer func() { _ = cc.raw.SetReadDeadline(time.Time{}) }()
	}

	stopCancel := make(chan struct{})
	if ctx.Done() != nil {
		go func() {
			select {
			case <-ctx.Done():
				cc.MarkTainted()
				_ = cc.raw.SetReadDeadline(time.Now())
			case <-stopCancel:
			}
		}()
	}
	frame, err := cc.framer.ReadFrame(cc.br, cc.client.cfg.MaxFrameBytes)
	close(stopCancel)

	if err != nil {
		cc.MarkTainted()
		if ctx.Err() != nil {
			return nil, NewTCPError(ErrCodeCancelled, StageWriteCommitted, "rawtcp: ReadFrame cancelled", ctx.Err())
		}
		var ne net.Error
		if errors.As(err, &ne) && ne.Timeout() {
			return nil, NewTCPError(ErrCodeTimeout, StageWriteCommitted, "rawtcp: ReadFrame timed out", err)
		}
		return nil, err
	}
	cc.lastUsedAt = time.Now()
	cc.client.metrics.FramesRead.Add(1)
	cc.client.metrics.BytesRead.Add(uint64(len(frame)))
	return frame, nil
}

// RoundTripFrame writes payload and reads the next response frame on this exclusive connection.
func (cc *ClientConn) RoundTripFrame(ctx context.Context, payload []byte) ([]byte, error) {
	if err := cc.WriteFrame(payload); err != nil {
		return nil, err
	}
	frame, err := cc.ReadFrame(ctx)
	if err != nil {
		return nil, NewTCPError(ErrCodeUncertainOutcome, StageWriteCommitted,
			"rawtcp: failed reading response after frame write", err)
	}
	return frame, nil
}

// Release returns the exclusive connection to the Client's idle pool if healthy, or closes
// and evicts it if tainted, expired, or carrying unread buffered bytes.
func (cc *ClientConn) Release() {
	if cc == nil || !cc.released.CompareAndSwap(false, true) {
		return
	}
	cc.client.releaseExclusive(cc)
}

func (cc *ClientConn) forceClose() {
	if cc.closed.CompareAndSwap(false, true) {
		_ = cc.raw.Close()
	}
}

// =============================================================================
// Shared Multiplexed Envelope Connection (muxConn)
// =============================================================================

type pendingCall struct {
	genID  uint64
	corrID uint64
	acked  atomic.Bool
	ackCh  chan *Envelope
	ch     chan *Envelope
	errCh  chan error
}

type muxConn struct {
	client     *Client
	genID      uint64
	raw        net.Conn
	br         *bufio.Reader
	framer     *EnvelopeFramer
	createdAt  time.Time
	lastUsedAt atomic.Int64 // UnixNano

	writeMu    sync.Mutex
	nextCorrID atomic.Uint64
	inFlight   atomic.Int64
	goAway     atomic.Bool
	tainted    atomic.Bool
	closed     atomic.Bool

	pendingMu sync.Mutex
	pending   map[uint64]*pendingCall
	readErr   error
}

func (mc *muxConn) isHealthy(now time.Time, maxLifetime, maxIdle time.Duration) bool {
	if mc == nil || mc.closed.Load() || mc.tainted.Load() || mc.goAway.Load() {
		return false
	}
	if maxLifetime > 0 && now.Sub(mc.createdAt) > maxLifetime {
		return false
	}
	last := time.Unix(0, mc.lastUsedAt.Load())
	if maxIdle > 0 && mc.inFlight.Load() == 0 && now.Sub(last) > maxIdle {
		return false
	}
	return true
}

func (mc *muxConn) readLoop() {
	for {
		frame, err := mc.framer.ReadFrame(mc.br, mc.client.cfg.MaxFrameBytes)
		if err != nil {
			mc.failAllPending(err)
			return
		}
		mc.lastUsedAt.Store(time.Now().UnixNano())
		mc.client.metrics.FramesRead.Add(1)
		mc.client.metrics.BytesRead.Add(uint64(len(frame)))

		env, decErr := DecodeEnvelope(frame, mc.client.cfg.MaxFrameBytes)
		if decErr != nil {
			mc.client.metrics.ProtocolErrors.Add(1)
			mc.failAllPending(decErr)
			return
		}

		switch env.Type {
		case MsgGoAway:
			mc.goAway.Store(true)
			if mc.inFlight.Load() == 0 {
				mc.failAllPending(ErrClosed)
				return
			}

		case MsgServerPush:
			if mc.client.cfg.PushHandler != nil {
				mc.client.cfg.PushHandler(env)
			}

		case MsgStreamChunk, MsgStreamEnd:
			if mc.client.cfg.StreamHandler != nil {
				mc.client.cfg.StreamHandler(env)
			} else if mc.client.cfg.PushHandler != nil {
				mc.client.cfg.PushHandler(env)
			}

		case MsgAck:
			mc.client.metrics.AcksReceived.Add(1)
			mc.pendingMu.Lock()
			pc, ok := mc.pending[env.CorrelationID]
			if !ok || pc.genID != mc.genID {
				pc = nil
			}
			mc.pendingMu.Unlock()
			if pc != nil {
				pc.acked.Store(true)
				if pc.ackCh != nil {
					select {
					case pc.ackCh <- env:
					default:
					}
				}
			}

		case MsgPing:
			// Respond to server-initiated ping automatically.
			_ = mc.writeEnvelope(&Envelope{
				Version:       EnvelopeVersion1,
				Type:          MsgPong,
				CorrelationID: env.CorrelationID,
				Payload:       env.Payload,
			})

		case MsgResponse, MsgPong, MsgAuthAck:
			mc.pendingMu.Lock()
			pc, ok := mc.pending[env.CorrelationID]
			if ok && pc.genID == mc.genID {
				delete(mc.pending, env.CorrelationID)
			} else {
				pc = nil
			}
			mc.pendingMu.Unlock()

			if pc != nil {
				pc.ch <- env
			} else {
				// Late response for a previously cancelled or timed-out request on this connection.
				// Safely discard without affecting any other in-flight request.
				mc.client.metrics.LateResponsesDiscarded.Add(1)
			}
		}
	}
}

func (mc *muxConn) writeEnvelope(env *Envelope) error {
	encoded, err := EncodeEnvelope(env, mc.client.cfg.MaxFrameBytes)
	if err != nil {
		return err
	}
	mc.writeMu.Lock()
	defer mc.writeMu.Unlock()

	if mc.closed.Load() {
		return NewTCPError(ErrCodeClosed, StageNotSent, "rawtcp: multiplexed connection closed before write", ErrClosed)
	}
	if mc.tainted.Load() {
		return NewTCPError(ErrCodeCorruptedConn, StageNotSent, "rawtcp: multiplexed connection is tainted", ErrCorruptedConn)
	}
	if mc.client.cfg.WriteTimeout > 0 {
		_ = mc.raw.SetWriteDeadline(time.Now().Add(mc.client.cfg.WriteTimeout))
	}
	if err := mc.framer.WriteFrame(mc.raw, encoded); err != nil {
		mc.tainted.Store(true)
		mc.client.metrics.CorruptedConnsEvicted.Add(1)
		_ = mc.raw.Close()
		return err
	}
	mc.lastUsedAt.Store(time.Now().UnixNano())
	mc.client.metrics.FramesWritten.Add(1)
	mc.client.metrics.BytesWritten.Add(uint64(len(encoded)))
	return nil
}

func (mc *muxConn) failAllPending(cause error) {
	mc.closed.Store(true)
	_ = mc.raw.Close()

	mc.pendingMu.Lock()
	mc.readErr = cause
	pendingList := make([]*pendingCall, 0, len(mc.pending))
	for id, pc := range mc.pending {
		pendingList = append(pendingList, pc)
		delete(mc.pending, id)
	}
	mc.pendingMu.Unlock()

	for _, pc := range pendingList {
		stage := StageWriteCommitted
		if pc.acked.Load() {
			stage = StageRemoteAcknowledged
		}
		pc.errCh <- NewTCPError(ErrCodeUncertainOutcome, stage,
			"rawtcp: connection closed while waiting for correlated response", cause)
	}
	mc.client.evictMuxConn(mc)
}

// =============================================================================
// Client Implementation
// =============================================================================

// Client provides pooled, reconnecting, full-duplex TCP communication supporting both
// multiplexed Envelope RPCs and exclusive raw/framed connection checkouts.
type Client struct {
	cfg     ClientConfig
	tlsCfg  *tls.Config
	metrics *MetricsCollector

	genSeq     atomic.Uint64
	streamSeq  atomic.Uint32
	closed     atomic.Bool
	activeSem  chan struct{} // bounds total active connections (PoolMaxActive)

	exclMu   sync.Mutex
	exclIdle []*ClientConn

	muxMu    sync.Mutex
	muxConns []*muxConn
}

// NewClient validates cfg and constructs a *Client without dialing any connections at construction time.
func NewClient(cfg ClientConfig) (*Client, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	host := ""
	if cfg.Addr != "" {
		h, _, err := net.SplitHostPort(cfg.Addr)
		if err == nil {
			host = h
		}
	}
	var tlsCfg *tls.Config
	if cfg.TLS != nil {
		var err error
		tlsCfg, err = cfg.TLS.BuildClientTLS(host)
		if err != nil {
			return nil, err
		}
	}
	metrics := cfg.Metrics
	if metrics == nil {
		metrics = NewMetricsCollector()
	}
	return &Client{
		cfg:       cfg,
		tlsCfg:    tlsCfg,
		metrics:   metrics,
		activeSem: make(chan struct{}, cfg.PoolMaxActive),
	}, nil
}

// Metrics returns the client's MetricsCollector.
func (c *Client) Metrics() *MetricsCollector { return c.metrics }

func (c *Client) emitEvent(ev Event) {
	if c.cfg.EventHook != nil {
		if ev.Timestamp.IsZero() {
			ev.Timestamp = time.Now()
		}
		if len(ev.Meta) > 0 {
			ev.Meta = RedactSensitiveMeta(ev.Meta)
		}
		c.cfg.EventHook(ev)
	}
}

func (c *Client) dialRaw(ctx context.Context) (net.Conn, uint64, error) {
	if c.closed.Load() {
		return nil, 0, NewTCPError(ErrCodeClosed, StageNotSent, "rawtcp: client is closed", ErrClosed)
	}
	dialCtx := ctx
	var cancel context.CancelFunc
	if c.cfg.DialTimeout > 0 {
		dialCtx, cancel = context.WithTimeout(ctx, c.cfg.DialTimeout)
		defer cancel()
	}

	var rawConn net.Conn
	var err error
	if c.cfg.Dialer != nil {
		rawConn, err = c.cfg.Dialer(dialCtx, c.cfg.Network, c.cfg.Addr)
	} else {
		var d net.Dialer
		d.KeepAlive = c.cfg.KeepAlivePeriod
		if !c.cfg.KeepAliveEnabled {
			d.KeepAlive = -1
		}
		rawConn, err = d.DialContext(dialCtx, c.cfg.Network, c.cfg.Addr)
	}
	if err != nil {
		if ctx.Err() != nil {
			return nil, 0, NewTCPError(ErrCodeCancelled, StageNotSent, "rawtcp: dial cancelled", ctx.Err())
		}
		return nil, 0, NewTCPError(ErrCodeOverloaded, StageNotSent, "rawtcp: dial failed", err)
	}

	if tc, ok := rawConn.(*net.TCPConn); ok {
		_ = tc.SetNoDelay(c.cfg.TCPNoDelay)
		_ = tc.SetKeepAlive(c.cfg.KeepAliveEnabled)
		if c.cfg.KeepAliveEnabled && c.cfg.KeepAlivePeriod > 0 {
			_ = tc.SetKeepAlivePeriod(c.cfg.KeepAlivePeriod)
		}
	}

	if c.tlsCfg != nil {
		tlsConn := tls.Client(rawConn, c.tlsCfg)
		hsTimeout := c.cfg.HandshakeTimeout
		if hsTimeout <= 0 {
			hsTimeout = 5 * time.Second
		}
		hsCtx, hsCancel := context.WithTimeout(ctx, hsTimeout)
		_ = tlsConn.SetDeadline(time.Now().Add(hsTimeout))
		hsErr := tlsConn.HandshakeContext(hsCtx)
		hsCancel()
		_ = tlsConn.SetDeadline(time.Time{})
		if hsErr != nil {
			_ = rawConn.Close()
			c.metrics.TLSHandshakeFailures.Add(1)
			return nil, 0, NewTCPError(ErrCodeHandshakeFailed, StageNotSent, "rawtcp: client TLS handshake failed", hsErr)
		}
		rawConn = tlsConn
	}

	gen := c.genSeq.Add(1)
	c.metrics.TotalConns.Add(1)
	c.metrics.ActiveConns.Add(1)
	c.emitEvent(Event{Type: EventClientConnected, ConnID: gen, RemoteAddr: c.cfg.Addr})
	return rawConn, gen, nil
}

// AcquireExclusive checks out an exclusively owned *ClientConn from the pool (or dials a new one)
// within PoolAcquireTimeout / ctx deadline. Callers MUST call conn.Release() when done.
func (c *Client) AcquireExclusive(ctx context.Context) (*ClientConn, error) {
	if c.closed.Load() {
		return nil, ErrClosed
	}
	now := time.Now()

	// 1. Try reusing a healthy idle exclusive connection first.
	c.exclMu.Lock()
	for len(c.exclIdle) > 0 {
		lastIdx := len(c.exclIdle) - 1
		cand := c.exclIdle[lastIdx]
		c.exclIdle = c.exclIdle[:lastIdx]

		expiredLifetime := c.cfg.PoolMaxConnLifetime > 0 && now.Sub(cand.createdAt) > c.cfg.PoolMaxConnLifetime
		expiredIdle := c.cfg.PoolMaxIdleTime > 0 && now.Sub(cand.lastUsedAt) > c.cfg.PoolMaxIdleTime
		if cand.IsTainted() || cand.closed.Load() || expiredLifetime || expiredIdle || cand.br.Buffered() > 0 {
			cand.forceClose()
			c.metrics.ActiveConns.Add(-1)
			<-c.activeSem
			continue
		}
		cand.released.Store(false)
		c.exclMu.Unlock()
		if c.cfg.HealthCheck != nil {
			if err := c.cfg.HealthCheck(ctx, cand); err != nil {
				cand.forceClose()
				c.metrics.ActiveConns.Add(-1)
				<-c.activeSem
				c.exclMu.Lock()
				continue
			}
		}
		return cand, nil
	}
	c.exclMu.Unlock()

	// 2. Acquire a pool capacity slot within PoolAcquireTimeout / ctx deadline.
	acqCtx := ctx
	var cancel context.CancelFunc
	if c.cfg.PoolAcquireTimeout > 0 {
		acqCtx, cancel = context.WithTimeout(ctx, c.cfg.PoolAcquireTimeout)
		defer cancel()
	}
	select {
	case c.activeSem <- struct{}{}:
	case <-acqCtx.Done():
		c.metrics.QueueFullRejections.Add(1)
		if ctx.Err() != nil {
			return nil, NewTCPError(ErrCodeCancelled, StageNotSent, "rawtcp: pool acquisition cancelled", ctx.Err())
		}
		return nil, NewTCPError(ErrCodeTimeout, StageNotSent, "rawtcp: pool acquisition timed out", acqCtx.Err())
	}

	rawConn, gen, err := c.dialRaw(ctx)
	if err != nil {
		<-c.activeSem
		return nil, err
	}
	now = time.Now()
	return &ClientConn{
		client:     c,
		genID:      gen,
		raw:        rawConn,
		br:         bufio.NewReaderSize(rawConn, c.cfg.ReadBufferBytes),
		framer:     c.cfg.Framer,
		createdAt:  now,
		lastUsedAt: now,
	}, nil
}

func (c *Client) releaseExclusive(cc *ClientConn) {
	if cc == nil {
		return
	}
	now := time.Now()
	expiredLifetime := c.cfg.PoolMaxConnLifetime > 0 && now.Sub(cc.createdAt) > c.cfg.PoolMaxConnLifetime
	expiredIdle := c.cfg.PoolMaxIdleTime > 0 && now.Sub(cc.lastUsedAt) > c.cfg.PoolMaxIdleTime

	if c.closed.Load() || cc.IsTainted() || cc.closed.Load() || expiredLifetime || expiredIdle || cc.br.Buffered() > 0 {
		cc.forceClose()
		c.metrics.ActiveConns.Add(-1)
		<-c.activeSem
		return
	}

	c.exclMu.Lock()
	if len(c.exclIdle) >= c.cfg.PoolMaxIdle {
		c.exclMu.Unlock()
		cc.forceClose()
		c.metrics.ActiveConns.Add(-1)
		<-c.activeSem
		return
	}
	c.exclIdle = append(c.exclIdle, cc)
	c.exclMu.Unlock()
}

func (c *Client) acquireMuxConn(ctx context.Context) (*muxConn, error) {
	if c.closed.Load() {
		return nil, ErrClosed
	}
	now := time.Now()

	c.muxMu.Lock()
	// Evict unhealthy connections and find the healthy connection with the lowest in-flight count.
	var best *muxConn
	valid := c.muxConns[:0]
	for _, mc := range c.muxConns {
		if !mc.isHealthy(now, c.cfg.PoolMaxConnLifetime, c.cfg.PoolMaxIdleTime) {
			if mc.inFlight.Load() == 0 {
				mc.closed.Store(true)
				_ = mc.raw.Close()
				c.metrics.ActiveConns.Add(-1)
				<-c.activeSem
				continue
			}
		} else if int(mc.inFlight.Load()) < c.cfg.MaxInFlightPerConn {
			if best == nil || mc.inFlight.Load() < best.inFlight.Load() {
				best = mc
			}
		}
		valid = append(valid, mc)
	}
	c.muxConns = valid
	if best != nil {
		best.inFlight.Add(1)
		c.muxMu.Unlock()
		return best, nil
	}
	c.muxMu.Unlock()

	// Try to open a new multiplexed connection if pool has capacity.
	acqCtx := ctx
	var cancel context.CancelFunc
	if c.cfg.PoolAcquireTimeout > 0 {
		acqCtx, cancel = context.WithTimeout(ctx, c.cfg.PoolAcquireTimeout)
		defer cancel()
	}

	select {
	case c.activeSem <- struct{}{}:
		rawConn, gen, err := c.dialRaw(ctx)
		if err != nil {
			<-c.activeSem
			return nil, err
		}
		now = time.Now()
		mc := &muxConn{
			client:    c,
			genID:     gen,
			raw:       rawConn,
			br:        bufio.NewReaderSize(rawConn, c.cfg.ReadBufferBytes),
			framer:    NewEnvelopeFramer(),
			createdAt: now,
			pending:   make(map[uint64]*pendingCall),
		}
		mc.lastUsedAt.Store(now.UnixNano())
		mc.inFlight.Store(1)

		c.muxMu.Lock()
		c.muxConns = append(c.muxConns, mc)
		c.muxMu.Unlock()

		go mc.readLoop()
		return mc, nil

	case <-acqCtx.Done():
		c.metrics.QueueFullRejections.Add(1)
		if ctx.Err() != nil {
			return nil, NewTCPError(ErrCodeCancelled, StageNotSent, "rawtcp: mux pool acquisition cancelled", ctx.Err())
		}
		return nil, NewTCPError(ErrCodeOverloaded, StageNotSent, "rawtcp: mux pool capacity and in-flight limits reached", ErrOverloaded)
	}
}

func (c *Client) evictMuxConn(target *muxConn) {
	c.muxMu.Lock()
	defer c.muxMu.Unlock()
	for i, mc := range c.muxConns {
		if mc == target {
			c.muxConns = append(c.muxConns[:i], c.muxConns[i+1:]...)
			c.metrics.ActiveConns.Add(-1)
			select {
			case <-c.activeSem:
			default:
			}
			return
		}
	}
}

// ClientTraceHook is an optional hook invoked on outbound Client.Call / SendOneWay requests
// to inject W3C traceparent/tracestate into Envelope v1 Meta and record client RPC spans.
type ClientTraceHook func(ctx context.Context, route, peerAddr string, meta map[string]string) (context.Context, map[string]string, func(status int, err error))

var defaultTCPClientTraceHook atomic.Pointer[ClientTraceHook]

// SetDefaultClientTraceHook installs a process-wide default ClientTraceHook for TCP clients.
func SetDefaultClientTraceHook(fn ClientTraceHook) {
	if fn == nil {
		defaultTCPClientTraceHook.Store(nil)
		return
	}
	defaultTCPClientTraceHook.Store(&fn)
}

// Call executes a request-response exchange with the server.
//   - When using EnvelopeFramer (the default), Call multiplexes concurrent requests over
//     pooled connections with per-request correlation IDs, connection generation protection,
//     and isolated request cancellation that never corrupts sibling requests' socket deadlines.
//   - Reconnection vs Replay: if an attempt fails in StageNotSent (e.g., dial failure or stale
//     idle socket before write), Call reconnects with bounded backoff + jitter up to RetryPolicy.MaxAttempts.
//     If an attempt fails in StageWriteInProgress or StageWriteCommitted, Call returns
//     ErrUncertainOutcome immediately unless req.Idempotent && RetryPolicy.RetryIdempotentOnUncertain.
func (c *Client) Call(ctx context.Context, req Request) (finalResp *Response, finalErr error) {
	if c.closed.Load() {
		return nil, ErrClosed
	}
	if hookPtr := defaultTCPClientTraceHook.Load(); hookPtr != nil && *hookPtr != nil {
		var finishSpan func(status int, err error)
		ctx, req.Meta, finishSpan = (*hookPtr)(ctx, req.Route, c.cfg.Addr, req.Meta)
		if finishSpan != nil {
			defer func() {
				st := 200
				if finalResp != nil && finalResp.Status > 0 {
					st = int(finalResp.Status)
				} else if finalErr != nil {
					st = 500
				}
				finishSpan(st, finalErr)
			}()
		}
	}
	reqCtx := ctx
	var cancel context.CancelFunc
	if _, hasDL := ctx.Deadline(); !hasDL && c.cfg.DefaultRequestTimeout > 0 {
		reqCtx, cancel = context.WithTimeout(ctx, c.cfg.DefaultRequestTimeout)
		defer cancel()
	}

	maxAttempts := c.cfg.RetryPolicy.MaxAttempts
	if maxAttempts <= 0 {
		maxAttempts = 1
	}

	_, isEnvelope := c.cfg.Framer.(*EnvelopeFramer)
	var lastErr error

	for attempt := 1; attempt <= maxAttempts; attempt++ {
		if err := reqCtx.Err(); err != nil {
			return nil, NewTCPError(ErrCodeCancelled, StageNotSent, "rawtcp: request context expired", err)
		}
		if attempt > 1 {
			c.metrics.ClientReconnects.Add(1)
			c.emitEvent(Event{Type: EventClientReconnect, Route: req.Route, Error: lastErr})
			backoff := c.cfg.RetryPolicy.computeBackoff(attempt - 1)
			timer := time.NewTimer(backoff)
			select {
			case <-timer.C:
			case <-reqCtx.Done():
				timer.Stop()
				return nil, NewTCPError(ErrCodeCancelled, StageNotSent, "rawtcp: cancelled during retry backoff", reqCtx.Err())
			}
		}

		var resp *Response
		var err error
		if isEnvelope {
			resp, err = c.callMuxAttempt(reqCtx, req, attempt)
		} else {
			resp, err = c.callExclusiveAttempt(reqCtx, req, attempt)
		}
		if err == nil {
			return resp, nil
		}
		lastErr = err

		var te *TCPError
		canRetry := false
		if errors.As(err, &te) {
			canRetry = te.CanRetry(req.Idempotent && c.cfg.RetryPolicy.RetryIdempotentOnUncertain)
		}
		if !canRetry || attempt == maxAttempts {
			return nil, err
		}
	}
	return nil, lastErr
}

func (c *Client) callMuxAttempt(ctx context.Context, req Request, attempt int) (*Response, error) {
	mc, err := c.acquireMuxConn(ctx)
	if err != nil {
		return nil, err
	}
	defer func() {
		if mc.inFlight.Add(-1) == 0 && mc.goAway.Load() {
			mc.failAllPending(ErrClosed)
		}
	}()

	corrID := mc.nextCorrID.Add(1)
	var flags EnvelopeFlags
	if req.Idempotent {
		flags |= FlagIdempotent
	}
	if req.Compress {
		flags |= FlagCompressed
	}
	if req.AckRequired {
		flags |= FlagAckRequired
	}

	var meta map[string]string
	if len(req.Meta) > 0 || req.IdempotencyKey != "" {
		meta = make(map[string]string, len(req.Meta)+1)
		for k, v := range req.Meta {
			meta[k] = v
		}
		if req.IdempotencyKey != "" {
			meta["idempotency_key"] = req.IdempotencyKey
		}
	}

	env := &Envelope{
		Version:       EnvelopeVersion1,
		Flags:         flags,
		Type:          MsgRequest,
		CorrelationID: corrID,
		Route:         req.Route,
		Meta:          meta,
		Payload:       req.Payload,
	}

	pc := &pendingCall{
		genID:  mc.genID,
		corrID: corrID,
		ch:     make(chan *Envelope, 1),
		errCh:  make(chan error, 1),
	}

	mc.pendingMu.Lock()
	if mc.closed.Load() {
		mc.pendingMu.Unlock()
		return nil, NewTCPError(ErrCodeClosed, StageNotSent, "rawtcp: connection closed before write", ErrClosed)
	}
	mc.pending[corrID] = pc
	mc.pendingMu.Unlock()

	c.metrics.InFlightRequests.Add(1)
	start := time.Now()
	defer func() {
		c.metrics.InFlightRequests.Add(-1)
		c.metrics.ObserveLatency(time.Since(start))
	}()

	if writeErr := mc.writeEnvelope(env); writeErr != nil {
		mc.pendingMu.Lock()
		delete(mc.pending, corrID)
		mc.pendingMu.Unlock()
		c.evictMuxConn(mc)

		var te *TCPError
		if errors.As(writeErr, &te) && te.Stage == StageWriteInProgress {
			c.metrics.UncertainOutcomes.Add(1)
			c.emitEvent(Event{Type: EventClientUncertain, ConnID: mc.genID, Route: req.Route, Error: writeErr})
			return nil, NewTCPError(ErrCodeUncertainOutcome, StageWriteInProgress,
				"rawtcp: partial write before failure; remote execution outcome is uncertain", writeErr)
		}
		return nil, writeErr
	}

	select {
	case respEnv := <-pc.ch:
		if respEnv.Flags&FlagError != 0 || respEnv.Status >= 400 {
			code := StatusToErrorCode(respEnv.Status)
			if ec := respEnv.Meta["error_code"]; ec != "" {
				code = ErrorCode(ec)
			}
			return &Response{
				Status:         respEnv.Status,
				Flags:          respEnv.Flags,
				CorrelationID:  respEnv.CorrelationID,
				ConnGeneration: mc.genID,
				Attempts:       attempt,
				Stage:          StageApplicationProcessed,
				Meta:           respEnv.Meta,
				Payload:        respEnv.Payload,
				codec:          c.cfg.Codec,
			}, NewTCPError(code, StageApplicationProcessed, string(respEnv.Payload), nil)
		}
		return &Response{
			Status:         respEnv.Status,
			Flags:          respEnv.Flags,
			CorrelationID:  respEnv.CorrelationID,
			ConnGeneration: mc.genID,
			Attempts:       attempt,
			Stage:          StageApplicationProcessed,
			Meta:           respEnv.Meta,
			Payload:        respEnv.Payload,
			codec:          c.cfg.Codec,
		}, nil

	case readErr := <-pc.errCh:
		c.metrics.UncertainOutcomes.Add(1)
		c.emitEvent(Event{Type: EventClientUncertain, ConnID: mc.genID, Route: req.Route, Error: readErr})
		return nil, readErr

	case <-ctx.Done():
		// Remove pending call entry without altering the shared socket's read deadline!
		// When the late response eventually arrives, readLoop will safely discard it.
		mc.pendingMu.Lock()
		delete(mc.pending, corrID)
		mc.pendingMu.Unlock()

		// Best-effort transmit MsgCancel over the wire so the server immediately cancels
		// the in-flight handler's context without disturbing sibling multiplexed requests.
		if !mc.closed.Load() && !mc.tainted.Load() {
			if cancelErr := mc.writeEnvelope(&Envelope{
				Version:       EnvelopeVersion1,
				Type:          MsgCancel,
				CorrelationID: corrID,
				Route:         req.Route,
			}); cancelErr == nil {
				c.metrics.RemoteCancelsSent.Add(1)
			}
		}

		c.metrics.UncertainOutcomes.Add(1)
		stage := StageWriteCommitted
		if pc.acked.Load() {
			stage = StageRemoteAcknowledged
		}
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return nil, NewTCPError(ErrCodeTimeout, stage,
				"rawtcp: request deadline exceeded after write; remote outcome is uncertain", ctx.Err())
		}
		return nil, NewTCPError(ErrCodeCancelled, stage,
			"rawtcp: request cancelled after write; remote outcome is uncertain", ctx.Err())
	}
}

func (c *Client) callExclusiveAttempt(ctx context.Context, req Request, attempt int) (*Response, error) {
	cc, err := c.AcquireExclusive(ctx)
	if err != nil {
		return nil, err
	}
	defer cc.Release()

	payload := req.Payload
	if len(payload) == 0 && req.Route != "" {
		payload = []byte(req.Route)
	}
	if err := cc.WriteFrame(payload); err != nil {
		return nil, err
	}
	respBytes, err := cc.ReadFrame(ctx)
	if err != nil {
		c.metrics.UncertainOutcomes.Add(1)
		return nil, NewTCPError(ErrCodeUncertainOutcome, StageWriteCommitted,
			"rawtcp: failed reading response after frame write", err)
	}
	return &Response{
		Status:         200,
		ConnGeneration: cc.Generation(),
		Attempts:       attempt,
		Stage:          StageApplicationProcessed,
		Payload:        respBytes,
		codec:          c.cfg.Codec,
	}, nil
}

// CallJSON marshals reqBody using the Client's Codec, invokes Call, and unmarshals the
// response payload into respDst (when respDst != nil).
func (c *Client) CallJSON(ctx context.Context, route string, reqBody any, respDst any) (*Response, error) {
	var payload []byte
	if reqBody != nil {
		var err error
		payload, err = c.cfg.Codec.Marshal(reqBody)
		if err != nil {
			return nil, NewTCPError(ErrCodeBadRequest, StageNotSent, "rawtcp: failed marshaling request body", err)
		}
	}
	resp, err := c.Call(ctx, Request{Route: route, Payload: payload})
	if err != nil {
		return resp, err
	}
	if respDst != nil && len(resp.Payload) > 0 {
		if uErr := c.cfg.Codec.Unmarshal(resp.Payload, respDst); uErr != nil {
			return resp, NewTCPError(ErrCodeMalformedFrame, StageApplicationProcessed, "rawtcp: failed unmarshaling response body", uErr)
		}
	}
	return resp, nil
}

// SendOneWay transmits a fire-and-forget message (MsgOneWay) without waiting for an application response.
// Its delivery guarantee is StageWriteCommitted (written to local socket buffer).
func (c *Client) SendOneWay(ctx context.Context, req Request) error {
	_, isEnvelope := c.cfg.Framer.(*EnvelopeFramer)
	if isEnvelope {
		mc, err := c.acquireMuxConn(ctx)
		if err != nil {
			return err
		}
		defer mc.inFlight.Add(-1)
		return mc.writeEnvelope(&Envelope{
			Version: EnvelopeVersion1,
			Type:    MsgOneWay,
			Route:   req.Route,
			Meta:    req.Meta,
			Payload: req.Payload,
		})
	}
	cc, err := c.AcquireExclusive(ctx)
	if err != nil {
		return err
	}
	defer cc.Release()
	return cc.WriteFrame(req.Payload)
}

// SendWithAck transmits a message with FlagAckRequired and waits for the remote peer's
// protocol-level MsgAck frame, returning a Response with StageRemoteAcknowledged.
// This distinguishes remote receipt acknowledgement (StageRemoteAcknowledged) from local
// socket buffer write (StageWriteCommitted) and full application handler completion (StageApplicationProcessed).
func (c *Client) SendWithAck(ctx context.Context, req Request) (*Response, error) {
	mc, err := c.acquireMuxConn(ctx)
	if err != nil {
		return nil, err
	}
	defer func() {
		if mc.inFlight.Add(-1) == 0 && mc.goAway.Load() {
			mc.failAllPending(ErrClosed)
		}
	}()

	corrID := mc.nextCorrID.Add(1)
	flags := FlagAckRequired
	if req.Idempotent {
		flags |= FlagIdempotent
	}
	if req.Compress {
		flags |= FlagCompressed
	}

	pc := &pendingCall{
		genID:  mc.genID,
		corrID: corrID,
		ackCh:  make(chan *Envelope, 1),
		ch:     make(chan *Envelope, 1),
		errCh:  make(chan error, 1),
	}
	mc.pendingMu.Lock()
	if mc.closed.Load() {
		mc.pendingMu.Unlock()
		return nil, NewTCPError(ErrCodeClosed, StageNotSent, "rawtcp: connection closed before write", ErrClosed)
	}
	mc.pending[corrID] = pc
	mc.pendingMu.Unlock()
	defer func() {
		mc.pendingMu.Lock()
		delete(mc.pending, corrID)
		mc.pendingMu.Unlock()
	}()

	env := &Envelope{
		Version:       EnvelopeVersion1,
		Flags:         flags,
		Type:          MsgOneWay,
		CorrelationID: corrID,
		Route:         req.Route,
		Meta:          req.Meta,
		Payload:       req.Payload,
	}
	if err := mc.writeEnvelope(env); err != nil {
		c.evictMuxConn(mc)
		return nil, err
	}

	select {
	case ackEnv := <-pc.ackCh:
		return &Response{
			Status:         ackEnv.Status,
			Flags:          ackEnv.Flags,
			CorrelationID:  corrID,
			ConnGeneration: mc.genID,
			Attempts:       1,
			Stage:          StageRemoteAcknowledged,
			codec:          c.cfg.Codec,
		}, nil
	case respEnv := <-pc.ch:
		return &Response{
			Status:         respEnv.Status,
			Flags:          respEnv.Flags,
			CorrelationID:  corrID,
			ConnGeneration: mc.genID,
			Attempts:       1,
			Stage:          StageApplicationProcessed,
			Payload:        respEnv.Payload,
			codec:          c.cfg.Codec,
		}, nil
	case rErr := <-pc.errCh:
		return nil, rErr
	case <-ctx.Done():
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return nil, NewTCPError(ErrCodeTimeout, StageWriteCommitted, "rawtcp: timed out waiting for protocol MsgAck", ctx.Err())
		}
		return nil, NewTCPError(ErrCodeCancelled, StageWriteCommitted, "rawtcp: cancelled waiting for protocol MsgAck", ctx.Err())
	}
}

// CleanupIdleConnections evicts expired, tainted, or draining idle connections from both
// the exclusive and multiplexed connection pools, returning the number of evicted connections.
func (c *Client) CleanupIdleConnections() int {
	if c == nil || c.closed.Load() {
		return 0
	}
	now := time.Now()
	evicted := 0

	c.exclMu.Lock()
	keptExcl := c.exclIdle[:0]
	for _, cand := range c.exclIdle {
		expiredLifetime := c.cfg.PoolMaxConnLifetime > 0 && now.Sub(cand.createdAt) > c.cfg.PoolMaxConnLifetime
		expiredIdle := c.cfg.PoolMaxIdleTime > 0 && now.Sub(cand.lastUsedAt) > c.cfg.PoolMaxIdleTime
		if cand.IsTainted() || cand.closed.Load() || expiredLifetime || expiredIdle || cand.br.Buffered() > 0 {
			cand.forceClose()
			c.metrics.ActiveConns.Add(-1)
			select {
			case <-c.activeSem:
			default:
			}
			evicted++
		} else {
			keptExcl = append(keptExcl, cand)
		}
	}
	c.exclIdle = keptExcl
	c.exclMu.Unlock()

	c.muxMu.Lock()
	keptMux := c.muxConns[:0]
	for _, mc := range c.muxConns {
		if !mc.isHealthy(now, c.cfg.PoolMaxConnLifetime, c.cfg.PoolMaxIdleTime) && mc.inFlight.Load() == 0 {
			mc.closed.Store(true)
			_ = mc.raw.Close()
			c.metrics.ActiveConns.Add(-1)
			select {
			case <-c.activeSem:
			default:
			}
			evicted++
		} else {
			keptMux = append(keptMux, mc)
		}
	}
	c.muxConns = keptMux
	c.muxMu.Unlock()

	return evicted
}

// SendStream transmits a large io.Reader stream in bounded chunks (MsgStreamChunk + MsgStreamEnd)
// without buffering the entire stream in memory.
func (c *Client) SendStream(ctx context.Context, route string, src io.Reader, chunkSize int) (int64, error) {
	mc, err := c.acquireMuxConn(ctx)
	if err != nil {
		return 0, err
	}
	defer mc.inFlight.Add(-1)

	streamID := c.streamSeq.Add(1)
	return WriteStreamChunks(streamID, route, src, chunkSize, func(env *Envelope) error {
		if err := ctx.Err(); err != nil {
			return NewTCPError(ErrCodeCancelled, StageWriteInProgress, "rawtcp: stream cancelled", err)
		}
		return mc.writeEnvelope(env)
	})
}

// Ping verifies round-trip connectivity over a multiplexed Envelope connection.
func (c *Client) Ping(ctx context.Context) (time.Duration, error) {
	mc, err := c.acquireMuxConn(ctx)
	if err != nil {
		return 0, err
	}
	defer mc.inFlight.Add(-1)

	corrID := mc.nextCorrID.Add(1)
	pc := &pendingCall{
		genID:  mc.genID,
		corrID: corrID,
		ch:     make(chan *Envelope, 1),
		errCh:  make(chan error, 1),
	}
	mc.pendingMu.Lock()
	mc.pending[corrID] = pc
	mc.pendingMu.Unlock()

	start := time.Now()
	if err := mc.writeEnvelope(&Envelope{
		Version:       EnvelopeVersion1,
		Type:          MsgPing,
		CorrelationID: corrID,
		Payload:       []byte("ping"),
	}); err != nil {
		mc.pendingMu.Lock()
		delete(mc.pending, corrID)
		mc.pendingMu.Unlock()
		return 0, err
	}

	select {
	case <-pc.ch:
		return time.Since(start), nil
	case rErr := <-pc.errCh:
		return 0, rErr
	case <-ctx.Done():
		mc.pendingMu.Lock()
		delete(mc.pending, corrID)
		mc.pendingMu.Unlock()
		return 0, ctx.Err()
	}
}

// Close closes all pooled exclusive and multiplexed connections idempotently.
func (c *Client) Close() error {
	if !c.closed.CompareAndSwap(false, true) {
		return nil
	}
	c.exclMu.Lock()
	excl := c.exclIdle
	c.exclIdle = nil
	c.exclMu.Unlock()
	for _, cc := range excl {
		cc.forceClose()
		c.metrics.ActiveConns.Add(-1)
	}

	c.muxMu.Lock()
	muxes := append([]*muxConn(nil), c.muxConns...)
	c.muxConns = nil
	c.muxMu.Unlock()
	for _, mc := range muxes {
		mc.failAllPending(ErrClosed)
	}
	return nil
}
