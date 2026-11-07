package redis

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// ObserverFunc is a lightweight diagnostic callback compatible with RawGo telemetry conventions.
// Metadata maps never contain credentials or unredacted payload values.
type ObserverFunc func(ctx context.Context, event string, meta map[string]any)

// CommandEvent describes a single command execution passed to registered Hooks.
type CommandEvent struct {
	Addr         string
	Command      string
	RedactedArgs []string
	Duration     time.Duration
	Attempt      int
	Err          error
}

// PoolEventKind classifies connection lifecycle events reported to Hooks.
type PoolEventKind string

const (
	PoolEventDialed       PoolEventKind = "conn.dialed"
	PoolEventHandshook    PoolEventKind = "conn.handshook"
	PoolEventClosed       PoolEventKind = "conn.closed"
	PoolEventStaleEvicted PoolEventKind = "conn.stale_evicted"
	PoolEventExhausted    PoolEventKind = "pool.exhausted"
)

// Hook allows applications to integrate OpenTelemetry, Prometheus, structured logging,
// or custom tracing without introducing third-party dependencies into rawgo-redis.
type Hook interface {
	BeforeCommand(ctx context.Context, cmd string, redactedArgs []string) context.Context
	AfterCommand(ctx context.Context, ev CommandEvent)
	OnPoolEvent(kind PoolEventKind, addr string, err error)
}

// BaseHook provides no-op default methods so callers can embed it and override selectively.
type BaseHook struct{}

func (BaseHook) BeforeCommand(ctx context.Context, _ string, _ []string) context.Context { return ctx }
func (BaseHook) AfterCommand(context.Context, CommandEvent)                              {}
func (BaseHook) OnPoolEvent(PoolEventKind, string, error)                                {}

// CredentialsProvider dynamically supplies ACL username and password during connection
// establishment and reconnects, supporting zero-downtime secret rotation.
type CredentialsProvider func(ctx context.Context) (username, password string, err error)

// Options configures a standalone Redis Client and its underlying connection pool.
type Options struct {
	// Network is "tcp" (default) or "unix".
	Network string
	// Addr is "host:port" (default "127.0.0.1:6379") or unix socket path.
	Addr string

	// Dialer optionally overrides raw socket creation.
	Dialer func(ctx context.Context, network, addr string) (net.Conn, error)
	// TLSConfig enables TLS when non-nil (enforcing TLS 1.2+ by default).
	TLSConfig *tls.Config

	// Username and Password configure Redis 6+ ACL AUTH or legacy AUTH.
	Username string
	Password string
	// CredentialsProvider overrides Username/Password dynamically on every connect/reconnect when non-nil.
	CredentialsProvider CredentialsProvider

	// DB selects the logical Redis database (0 by default; ignored in Cluster mode).
	DB int
	// Protocol selects RESP version: 0 (auto-negotiate RESP3 with fallback to RESP2), 2 (RESP2), or 3 (RESP3).
	Protocol int
	// ClientName sets CLIENT SETNAME / HELLO SETNAME on each connection when non-empty.
	ClientName string
	// ReadOnly sends READONLY during handshake (used for Cluster replica connections).
	ReadOnly bool

	// MaxConns caps total open + dialing connections in the pool (default 32).
	MaxConns int
	// MinIdleConns sets warm idle connections maintained once Connect(ctx) is invoked (default 0).
	MinIdleConns int
	// MaxIdleConns caps idle connections retained in the pool (default MaxConns).
	MaxIdleConns int
	// MaxConnLifetime retires connections older than this duration (default 30m).
	MaxConnLifetime time.Duration
	// MaxConnIdleTime closes idle connections unused for longer than this duration (default 5m).
	MaxConnIdleTime time.Duration
	// HealthCheckInterval triggers a liveness PING on checkout if idle longer than this duration (default 30s).
	HealthCheckInterval time.Duration

	// DialTimeout bounds TCP + TLS + AUTH handshake time (default 5s).
	DialTimeout time.Duration
	// ReadTimeout bounds individual socket reads (default 3s; <0 disables default socket read timeout).
	ReadTimeout time.Duration
	// WriteTimeout bounds individual socket writes (default 3s; <0 disables default socket write timeout).
	WriteTimeout time.Duration
	// PoolTimeout bounds waiting for a free connection permit when MaxConns are in use (default 4s).
	PoolTimeout time.Duration

	// MaxRetries sets maximum retries for pre-write connection errors (default 2; <0 disables retries).
	MaxRetries int
	// MinRetryBackoff and MaxRetryBackoff bound exponential retry jitter (defaults 8ms..256ms).
	MinRetryBackoff time.Duration
	MaxRetryBackoff time.Duration
	// RetryReadOnlyCommands enables automatic retry of demonstrably idempotent read-only commands
	// (e.g., GET, MGET, HGET, EXISTS) on transient network read failures. Non-idempotent commands
	// are NEVER retried after bytes have been written.
	RetryReadOnlyCommands bool

	// ReadBufferSize and WriteBufferSize configure per-connection bufio buffers (default 32 KiB).
	ReadBufferSize  int
	WriteBufferSize int
	// Limits bounds maximum RESP bulk, collection, line, and nesting sizes.
	Limits ProtoLimits

	// OnPush receives out-of-band RESP3 push frames (e.g., CLIENT TRACKING invalidations).
	OnPush func(Value)

	// Hooks and Observer provide dependency-free diagnostics and metrics integration.
	Hooks    []Hook
	Observer ObserverFunc
}

// String returns a safe, credential-redacted representation of Options.
func (o Options) String() string {
	hasTLS := o.TLSConfig != nil
	hasAuth := o.Password != "" || o.CredentialsProvider != nil
	authLabel := "none"
	if hasAuth {
		if o.Username != "" {
			authLabel = o.Username + ":[REDACTED]"
		} else {
			authLabel = "[REDACTED]"
		}
	}
	return fmt.Sprintf("redis.Options{Network:%q Addr:%q DB:%d Proto:%d TLS:%t Auth:%s MaxConns:%d}",
		o.networkOrDefault(), o.addrOrDefault(), o.DB, o.Protocol, hasTLS, authLabel, o.maxConnsOrDefault())
}

// GoString ensures %#v formatting also redacts secrets.
func (o Options) GoString() string {
	return o.String()
}

// RedactedURL formats Options as a safe redis:// or rediss:// URL with redacted password.
func (o Options) RedactedURL() string {
	scheme := "redis"
	if o.TLSConfig != nil {
		scheme = "rediss"
	}
	if o.networkOrDefault() == "unix" {
		return "unix://" + o.addrOrDefault()
	}
	authPart := ""
	if o.Password != "" || o.CredentialsProvider != nil {
		if o.Username != "" {
			authPart = o.Username + ":[REDACTED]@"
		} else {
			authPart = ":[REDACTED]@"
		}
	}
	dbSuffix := ""
	if o.DB > 0 {
		dbSuffix = "/" + strconv.Itoa(o.DB)
	}
	return scheme + "://" + authPart + o.addrOrDefault() + dbSuffix
}

func (o Options) networkOrDefault() string {
	if strings.TrimSpace(o.Network) == "" {
		return "tcp"
	}
	return o.Network
}

func (o Options) addrOrDefault() string {
	if strings.TrimSpace(o.Addr) == "" {
		return "127.0.0.1:6379"
	}
	return o.Addr
}

func (o Options) maxConnsOrDefault() int {
	if o.MaxConns <= 0 {
		return 32
	}
	return o.MaxConns
}

func (o Options) normalize() Options {
	out := o
	out.Network = out.networkOrDefault()
	out.Addr = out.addrOrDefault()
	if out.MaxConns <= 0 {
		out.MaxConns = 32
	}
	if out.MaxIdleConns <= 0 || out.MaxIdleConns > out.MaxConns {
		out.MaxIdleConns = out.MaxConns
	}
	if out.MinIdleConns < 0 {
		out.MinIdleConns = 0
	}
	if out.MinIdleConns > out.MaxIdleConns {
		out.MinIdleConns = out.MaxIdleConns
	}
	if out.MaxConnLifetime == 0 {
		out.MaxConnLifetime = 30 * time.Minute
	}
	if out.MaxConnIdleTime == 0 {
		out.MaxConnIdleTime = 5 * time.Minute
	}
	if out.HealthCheckInterval == 0 {
		out.HealthCheckInterval = 30 * time.Second
	}
	if out.DialTimeout <= 0 {
		out.DialTimeout = 5 * time.Second
	}
	if out.ReadTimeout == 0 {
		out.ReadTimeout = 3 * time.Second
	}
	if out.WriteTimeout == 0 {
		out.WriteTimeout = 3 * time.Second
	}
	if out.PoolTimeout <= 0 {
		out.PoolTimeout = 4 * time.Second
	}
	if out.MaxRetries == 0 {
		out.MaxRetries = 2
	}
	if out.MinRetryBackoff <= 0 {
		out.MinRetryBackoff = 8 * time.Millisecond
	}
	if out.MaxRetryBackoff <= 0 {
		out.MaxRetryBackoff = 256 * time.Millisecond
	}
	if out.ReadBufferSize <= 0 {
		out.ReadBufferSize = 32 * 1024
	}
	if out.WriteBufferSize <= 0 {
		out.WriteBufferSize = 32 * 1024
	}
	out.Limits = out.Limits.withDefaults()
	return out
}

// ----------------------------------------------------------------------------
// Lock-Free Metrics & Latency Histogram
// ----------------------------------------------------------------------------

var latencyBucketUpperMicros = [16]int64{
	50,         // 0: <= 50 µs
	100,        // 1: <= 100 µs
	250,        // 2: <= 250 µs
	500,        // 3: <= 500 µs
	1_000,      // 4: <= 1 ms
	2_500,      // 5: <= 2.5 ms
	5_000,      // 6: <= 5 ms
	10_000,     // 7: <= 10 ms
	25_000,     // 8: <= 25 ms
	50_000,     // 9: <= 50 ms
	100_000,    // 10: <= 100 ms
	250_000,    // 11: <= 250 ms
	500_000,    // 12: <= 500 ms
	1_000_000,  // 13: <= 1 s
	5_000_000,  // 14: <= 5 s
	1<<62 - 1,  // 15: > 5 s
}

// Metrics tracks lock-free command, pool, error, redirection, Pub/Sub, and Stream telemetry.
type Metrics struct {
	commandsTotal    atomic.Uint64
	commandErrors    atomic.Uint64
	timeouts         atomic.Uint64
	networkErrors    atomic.Uint64
	protocolErrors   atomic.Uint64
	ambiguousErrors  atomic.Uint64
	retries          atomic.Uint64

	poolHits          atomic.Uint64
	poolMisses        atomic.Uint64
	poolTimeouts      atomic.Uint64
	poolWaitNanos     atomic.Uint64
	connsCreated      atomic.Uint64
	connsClosed       atomic.Uint64
	staleConnsEvicted atomic.Uint64
	authFailures      atomic.Uint64
	reconnects        atomic.Uint64

	redirectsMoved atomic.Uint64
	redirectsAsk   atomic.Uint64

	pubSubPublished  atomic.Uint64
	pubSubDelivered  atomic.Uint64
	pubSubDropped    atomic.Uint64
	pubSubReconnects atomic.Uint64

	streamsRead    atomic.Uint64
	streamsAcked   atomic.Uint64
	streamsClaimed atomic.Uint64

	latencySumMicros atomic.Uint64
	latencyBuckets   [16]atomic.Uint64
}

// MetricsSnapshot is a point-in-time read-only view of client and pool health.
type MetricsSnapshot struct {
	CommandsTotal   uint64        `json:"commands_total"`
	CommandErrors   uint64        `json:"command_errors"`
	Timeouts        uint64        `json:"timeouts"`
	NetworkErrors   uint64        `json:"network_errors"`
	ProtocolErrors  uint64        `json:"protocol_errors"`
	AmbiguousErrors uint64        `json:"ambiguous_errors"`
	Retries         uint64        `json:"retries"`

	PoolHits          uint64        `json:"pool_hits"`
	PoolMisses        uint64        `json:"pool_misses"`
	PoolTimeouts      uint64        `json:"pool_timeouts"`
	PoolWaitTotal     time.Duration `json:"pool_wait_total"`
	OpenConns         int           `json:"open_conns"`
	IdleConns         int           `json:"idle_conns"`
	InUseConns        int           `json:"in_use_conns"`
	MaxConns          int           `json:"max_conns"`
	ConnsCreated      uint64        `json:"conns_created"`
	ConnsClosed       uint64        `json:"conns_closed"`
	StaleConnsEvicted uint64        `json:"stale_conns_evicted"`
	AuthFailures      uint64        `json:"auth_failures"`
	Reconnects        uint64        `json:"reconnects"`

	RedirectsMoved uint64 `json:"redirects_moved"`
	RedirectsAsk   uint64 `json:"redirects_ask"`

	PubSubPublished  uint64 `json:"pubsub_published"`
	PubSubDelivered  uint64 `json:"pubsub_delivered"`
	PubSubDropped    uint64 `json:"pubsub_dropped"`
	PubSubReconnects uint64 `json:"pubsub_reconnects"`

	StreamsRead    uint64 `json:"streams_read"`
	StreamsAcked   uint64 `json:"streams_acked"`
	StreamsClaimed uint64 `json:"streams_claimed"`

	LatencyP50 time.Duration `json:"latency_p50"`
	LatencyP95 time.Duration `json:"latency_p95"`
	LatencyP99 time.Duration `json:"latency_p99"`
	LatencyAvg time.Duration `json:"latency_avg"`
}

func (m *Metrics) recordCommandLatency(d time.Duration) {
	us := d.Microseconds()
	if us < 0 {
		us = 0
	}
	m.commandsTotal.Add(1)
	m.latencySumMicros.Add(uint64(us))
	for i, bound := range latencyBucketUpperMicros {
		if us <= bound {
			m.latencyBuckets[i].Add(1)
			return
		}
	}
	m.latencyBuckets[15].Add(1)
}

func (m *Metrics) classifyError(err error) {
	if err == nil || errors.Is(err, ErrNil) || errors.Is(err, ErrWatchConflict) {
		return
	}
	m.commandErrors.Add(1)
	if IsAmbiguousOutcome(err) {
		m.ambiguousErrors.Add(1)
	}
	if IsTimeoutError(err) {
		m.timeouts.Add(1)
	}
	if errors.Is(err, ErrProtocol) || errors.Is(err, ErrProtocolLimit) {
		m.protocolErrors.Add(1)
		return
	}
	if errors.Is(err, ErrPoolExhausted) || errors.Is(err, ErrClosed) || errors.Is(err, ErrLockNotHeld) || errors.Is(err, ErrCrossSlot) {
		return
	}
	if _, isRedisErr := AsRedisError(err); !isRedisErr {
		m.networkErrors.Add(1)
	}
}

func (m *Metrics) snapshot(open, idle, inUse, maxConns int) MetricsSnapshot {
	var counts [16]uint64
	var totalSamples uint64
	for i := 0; i < 16; i++ {
		counts[i] = m.latencyBuckets[i].Load()
		totalSamples += counts[i]
	}

	percentile := func(q float64) time.Duration {
		if totalSamples == 0 {
			return 0
		}
		target := uint64(float64(totalSamples)*q + 0.999999)
		if target == 0 {
			target = 1
		}
		var cum uint64
		for i, c := range counts {
			cum += c
			if cum >= target {
				if i == 15 {
					return 5 * time.Second
				}
				return time.Duration(latencyBucketUpperMicros[i]) * time.Microsecond
			}
		}
		return 0
	}

	cmds := m.commandsTotal.Load()
	var avg time.Duration
	if cmds > 0 {
		avg = time.Duration(m.latencySumMicros.Load()/cmds) * time.Microsecond
	}

	return MetricsSnapshot{
		CommandsTotal:     cmds,
		CommandErrors:     m.commandErrors.Load(),
		Timeouts:          m.timeouts.Load(),
		NetworkErrors:     m.networkErrors.Load(),
		ProtocolErrors:    m.protocolErrors.Load(),
		AmbiguousErrors:   m.ambiguousErrors.Load(),
		Retries:           m.retries.Load(),
		PoolHits:          m.poolHits.Load(),
		PoolMisses:        m.poolMisses.Load(),
		PoolTimeouts:      m.poolTimeouts.Load(),
		PoolWaitTotal:     time.Duration(m.poolWaitNanos.Load()),
		OpenConns:         open,
		IdleConns:         idle,
		InUseConns:        inUse,
		MaxConns:          maxConns,
		ConnsCreated:      m.connsCreated.Load(),
		ConnsClosed:       m.connsClosed.Load(),
		StaleConnsEvicted: m.staleConnsEvicted.Load(),
		AuthFailures:      m.authFailures.Load(),
		Reconnects:        m.reconnects.Load(),
		RedirectsMoved:    m.redirectsMoved.Load(),
		RedirectsAsk:      m.redirectsAsk.Load(),
		PubSubPublished:   m.pubSubPublished.Load(),
		PubSubDelivered:   m.pubSubDelivered.Load(),
		PubSubDropped:     m.pubSubDropped.Load(),
		PubSubReconnects:  m.pubSubReconnects.Load(),
		StreamsRead:       m.streamsRead.Load(),
		StreamsAcked:      m.streamsAcked.Load(),
		StreamsClaimed:    m.streamsClaimed.Load(),
		LatencyP50:        percentile(0.50),
		LatencyP95:        percentile(0.95),
		LatencyP99:        percentile(0.99),
		LatencyAvg:        avg,
	}
}

// ----------------------------------------------------------------------------
// Pooled Connection & Bounded Connection Pool
// ----------------------------------------------------------------------------

type countingConn struct {
	net.Conn
	bytesWritten atomic.Int64
}

func (cc *countingConn) Write(p []byte) (int, error) {
	n, err := cc.Conn.Write(p)
	if n > 0 {
		cc.bytesWritten.Add(int64(n))
	}
	return n, err
}

func (cc *countingConn) resetWriteCounter() {
	cc.bytesWritten.Store(0)
}

func (cc *countingConn) wroteBytes() bool {
	return cc.bytesWritten.Load() > 0
}

type pooledConn struct {
	cc        *countingConn
	rd        *Reader
	wr        *Writer
	protoVer  int
	createdAt time.Time
	lastUsed  time.Time
	tainted   atomic.Bool
}

func (pc *pooledConn) markTainted() {
	pc.tainted.Store(true)
}

func (pc *pooledConn) isTainted() bool {
	return pc.tainted.Load() || pc.rd.Buffered() > 0
}

func (pc *pooledConn) expired(now time.Time, maxLifetime, maxIdle time.Duration) bool {
	if maxLifetime > 0 && now.Sub(pc.createdAt) >= maxLifetime {
		return true
	}
	if maxIdle > 0 && now.Sub(pc.lastUsed) >= maxIdle {
		return true
	}
	return false
}

func (pc *pooledConn) close() error {
	return pc.cc.Close()
}

type connPool struct {
	opts    Options
	metrics *Metrics

	sem chan struct{} // Capacity == opts.MaxConns; bounds total open + dialing conns

	mu          sync.Mutex
	idle        []*pooledConn
	openConns   int
	closed      bool
	reaperStart sync.Once
	stopReaper  chan struct{}
	reaperDone  chan struct{}
}

func newConnPool(opts Options, metrics *Metrics) *connPool {
	opts = opts.normalize()
	return &connPool{
		opts:       opts,
		metrics:    metrics,
		sem:        make(chan struct{}, opts.MaxConns),
		idle:       make([]*pooledConn, 0, opts.MaxIdleConns),
		stopReaper: make(chan struct{}),
		reaperDone: make(chan struct{}),
	}
}

func (p *connPool) ensureReaperStarted() {
	if p.opts.MaxConnIdleTime <= 0 && p.opts.MaxConnLifetime <= 0 {
		return
	}
	p.reaperStart.Do(func() {
		go p.reapLoop()
	})
}

func (p *connPool) reapLoop() {
	defer close(p.reaperDone)
	interval := p.opts.MaxConnIdleTime / 2
	if interval <= 0 || interval > 15*time.Second {
		interval = 15 * time.Second
	}
	if interval < 50*time.Millisecond {
		interval = 50 * time.Millisecond
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-p.stopReaper:
			return
		case now := <-ticker.C:
			p.reapExpired(now)
		}
	}
}

func (p *connPool) reapExpired(now time.Time) {
	var stale []*pooledConn
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	keep := p.idle[:0]
	for _, pc := range p.idle {
		if pc.expired(now, p.opts.MaxConnLifetime, p.opts.MaxConnIdleTime) {
			stale = append(stale, pc)
			p.openConns--
		} else {
			keep = append(keep, pc)
		}
	}
	p.idle = keep
	p.mu.Unlock()

	for _, pc := range stale {
		_ = pc.close()
		p.metrics.connsClosed.Add(1)
		p.metrics.staleConnsEvicted.Add(1)
		p.notifyPoolEvent(PoolEventStaleEvicted, nil)
	}
}

func (p *connPool) acquirePermit(ctx context.Context) error {
	// Fast non-blocking path
	select {
	case p.sem <- struct{}{}:
		return nil
	default:
	}

	waitStart := time.Now()
	timer := time.NewTimer(p.opts.PoolTimeout)
	defer timer.Stop()

	select {
	case p.sem <- struct{}{}:
		p.metrics.poolWaitNanos.Add(uint64(time.Since(waitStart).Nanoseconds()))
		return nil
	case <-ctx.Done():
		p.metrics.poolWaitNanos.Add(uint64(time.Since(waitStart).Nanoseconds()))
		return ctx.Err()
	case <-timer.C:
		p.metrics.poolWaitNanos.Add(uint64(time.Since(waitStart).Nanoseconds()))
		p.metrics.poolTimeouts.Add(1)
		p.notifyPoolEvent(PoolEventExhausted, ErrPoolExhausted)
		return ErrPoolExhausted
	}
}

func (p *connPool) releasePermit() {
	select {
	case <-p.sem:
	default:
	}
}

// acquire returns a healthy *pooledConn and a boolean indicating whether it was reused from idle (true) or freshly dialed (false).
func (p *connPool) acquire(ctx context.Context) (*pooledConn, bool, error) {
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil, false, ErrClosed
	}
	p.mu.Unlock()

	p.ensureReaperStarted()

	// Acquire an active checkout permit (bounds concurrent checked-out + dialing connections to MaxConns).
	if err := p.acquirePermit(ctx); err != nil {
		return nil, false, err
	}

	for {
		now := time.Now()
		p.mu.Lock()
		if p.closed {
			p.mu.Unlock()
			p.releasePermit()
			return nil, false, ErrClosed
		}
		n := len(p.idle)
		if n > 0 {
			// Pop LIFO from idle stack.
			pc := p.idle[n-1]
			p.idle = p.idle[:n-1]
			p.mu.Unlock()

			if pc.isTainted() || pc.expired(now, p.opts.MaxConnLifetime, p.opts.MaxConnIdleTime) || isIdleConnDead(pc.cc, p.opts.OnPush != nil) {
				p.closeDiscardedConn(pc, PoolEventStaleEvicted)
				p.metrics.staleConnsEvicted.Add(1)
				continue
			}

			if p.opts.HealthCheckInterval > 0 && now.Sub(pc.lastUsed) >= p.opts.HealthCheckInterval {
				if err := p.pingConn(ctx, pc); err != nil {
					p.closeDiscardedConn(pc, PoolEventStaleEvicted)
					p.metrics.staleConnsEvicted.Add(1)
					continue
				}
			}

			p.metrics.poolHits.Add(1)
			return pc, true, nil
		}

		p.openConns++
		isReconnect := p.metrics.connsClosed.Load() > 0
		p.mu.Unlock()

		pc, err := p.dialAndHandshake(ctx)
		if err != nil {
			p.mu.Lock()
			p.openConns--
			p.mu.Unlock()
			p.releasePermit()
			return nil, false, err
		}

		p.metrics.poolMisses.Add(1)
		p.metrics.connsCreated.Add(1)
		if isReconnect {
			p.metrics.reconnects.Add(1)
		}
		return pc, false, nil
	}
}

func (p *connPool) release(pc *pooledConn, unhealthy bool) {
	if pc == nil {
		return
	}
	now := time.Now()
	if unhealthy || pc.isTainted() || pc.expired(now, p.opts.MaxConnLifetime, 0) {
		p.closeDiscardedConn(pc, PoolEventClosed)
		p.releasePermit()
		return
	}

	pc.lastUsed = now
	_ = pc.cc.SetDeadline(time.Time{})

	p.mu.Lock()
	if p.closed || len(p.idle) >= p.opts.MaxIdleConns {
		p.openConns--
		p.mu.Unlock()
		p.releasePermit()
		_ = pc.close()
		p.metrics.connsClosed.Add(1)
		p.notifyPoolEvent(PoolEventClosed, nil)
		return
	}
	p.idle = append(p.idle, pc)
	p.mu.Unlock()
	p.releasePermit()
}

func (p *connPool) closeDiscardedConn(pc *pooledConn, kind PoolEventKind) {
	p.mu.Lock()
	p.openConns--
	p.mu.Unlock()
	_ = pc.close()
	p.metrics.connsClosed.Add(1)
	p.notifyPoolEvent(kind, nil)
}

func (p *connPool) warmMinIdle(ctx context.Context) error {
	if p.opts.MinIdleConns <= 0 {
		// Verify connectivity with at least 1 connection checkout + release
		pc, _, err := p.acquire(ctx)
		if err != nil {
			return err
		}
		if err := p.pingConn(ctx, pc); err != nil {
			p.release(pc, true)
			return err
		}
		p.release(pc, false)
		return nil
	}

	conns := make([]*pooledConn, 0, p.opts.MinIdleConns)
	var firstErr error
	for i := 0; i < p.opts.MinIdleConns; i++ {
		pc, _, err := p.acquire(ctx)
		if err != nil {
			firstErr = err
			break
		}
		conns = append(conns, pc)
	}
	for _, pc := range conns {
		p.release(pc, false)
	}
	return firstErr
}

func (p *connPool) stats() (open, idle, inUse, max int) {
	p.mu.Lock()
	open = p.openConns
	idle = len(p.idle)
	p.mu.Unlock()
	inUse = open - idle
	if inUse < 0 {
		inUse = 0
	}
	return open, idle, inUse, p.opts.MaxConns
}

func (p *connPool) close() error {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil
	}
	p.closed = true
	idle := p.idle
	p.idle = nil
	p.openConns -= len(idle)
	p.mu.Unlock()

	close(p.stopReaper)
	// Wait for reaper if it was started
	if p.opts.MaxConnIdleTime > 0 || p.opts.MaxConnLifetime > 0 {
		// Only wait if reaperStart ran; non-blocking check via select or short sync
		// Note: if reaperStart never ran, reaperDone won't close unless we trigger once as no-op!
		started := true
		p.reaperStart.Do(func() {
			started = false
			close(p.reaperDone)
		})
		if started {
			<-p.reaperDone
		}
	}

	var firstErr error
	for _, pc := range idle {
		if err := pc.close(); err != nil && firstErr == nil {
			firstErr = err
		}
		p.metrics.connsClosed.Add(1)
	}
	return firstErr
}

// dialRaw establishes an unpooled, authenticated *pooledConn (also used by dedicated PubSub sockets).
func (p *connPool) dialAndHandshake(ctx context.Context) (*pooledConn, error) {
	dialCtx := ctx
	var cancel context.CancelFunc
	if p.opts.DialTimeout > 0 {
		if dl, ok := ctx.Deadline(); !ok || time.Until(dl) > p.opts.DialTimeout {
			dialCtx, cancel = context.WithTimeout(ctx, p.opts.DialTimeout)
			defer cancel()
		}
	}

	rawConn, err := p.dialSocket(dialCtx)
	if err != nil {
		p.notifyPoolEvent(PoolEventDialed, err)
		return nil, err
	}
	p.notifyPoolEvent(PoolEventDialed, nil)

	now := time.Now()
	cc := &countingConn{Conn: rawConn}
	rd := NewReaderWithLimits(cc, p.opts.ReadBufferSize, p.opts.Limits)
	rd.OnPush = p.opts.OnPush
	wr := NewWriterSize(cc, p.opts.WriteBufferSize)

	pc := &pooledConn{
		cc:        cc,
		rd:        rd,
		wr:        wr,
		protoVer:  2,
		createdAt: now,
		lastUsed:  now,
	}

	if err := p.handshake(dialCtx, pc); err != nil {
		_ = rawConn.Close()
		p.notifyPoolEvent(PoolEventHandshook, err)
		return nil, err
	}
	_ = cc.SetDeadline(time.Time{})
	cc.resetWriteCounter()
	p.notifyPoolEvent(PoolEventHandshook, nil)
	return pc, nil
}

func (p *connPool) dialSocket(ctx context.Context) (net.Conn, error) {
	if p.opts.Dialer != nil {
		conn, err := p.opts.Dialer(ctx, p.opts.Network, p.opts.Addr)
		if err != nil {
			return nil, err
		}
		if p.opts.TLSConfig != nil {
			tlsCfg := p.cloneTLSConfig()
			tlsConn := tls.Client(conn, tlsCfg)
			if err := tlsConn.HandshakeContext(ctx); err != nil {
				_ = conn.Close()
				return nil, err
			}
			return tlsConn, nil
		}
		return conn, nil
	}

	nd := &net.Dialer{
		Timeout:   p.opts.DialTimeout,
		KeepAlive: 30 * time.Second,
	}
	if p.opts.TLSConfig != nil && p.opts.Network != "unix" {
		tlsCfg := p.cloneTLSConfig()
		return tls.DialWithDialer(nd, p.opts.Network, p.opts.Addr, tlsCfg)
	}
	return nd.DialContext(ctx, p.opts.Network, p.opts.Addr)
}

func (p *connPool) cloneTLSConfig() *tls.Config {
	cfg := p.opts.TLSConfig.Clone()
	if cfg.MinVersion == 0 {
		cfg.MinVersion = tls.VersionTLS12
	}
	if cfg.ServerName == "" && !cfg.InsecureSkipVerify {
		host, _, err := net.SplitHostPort(p.opts.Addr)
		if err == nil && host != "" {
			cfg.ServerName = host
		} else if p.opts.Addr != "" {
			cfg.ServerName = p.opts.Addr
		}
	}
	return cfg
}

func (p *connPool) handshake(ctx context.Context, pc *pooledConn) error {
	dl := time.Now().Add(p.opts.DialTimeout)
	if ctxDL, ok := ctx.Deadline(); ok && ctxDL.Before(dl) {
		dl = ctxDL
	}
	_ = pc.cc.SetDeadline(dl)

	username := p.opts.Username
	password := p.opts.Password
	if p.opts.CredentialsProvider != nil {
		u, pw, err := p.opts.CredentialsProvider(ctx)
		if err != nil {
			p.metrics.authFailures.Add(1)
			return fmt.Errorf("redis: credentials provider failed: %w", err)
		}
		username = u
		password = pw
	}

	wantProto := p.opts.Protocol
	//Negotiate RESP3 when Protocol == 3 or Protocol == 0 (auto-negotiate with RESP2 fallback)
	if wantProto == 3 || wantProto == 0 {
		helloArgs := []any{"HELLO", 3}
		if password != "" {
			user := username
			if user == "" {
				user = "default"
			}
			helloArgs = append(helloArgs, "AUTH", user, password)
		}
		if p.opts.ClientName != "" {
			helloArgs = append(helloArgs, "SETNAME", p.opts.ClientName)
		}
		if err := pc.wr.WriteCommand(helloArgs...); err != nil {
			return err
		}
		if err := pc.wr.Flush(); err != nil {
			return err
		}
		_, err := pc.rd.ReadReply()
		if err == nil {
			pc.protoVer = 3
		} else {
			if IsAuthError(err) {
				p.metrics.authFailures.Add(1)
				return err
			}
			if wantProto == 3 {
				return err
			}
			// Auto-negotiation fallback to RESP2 when server doesn't support HELLO 3
			pc.protoVer = 2
			if err := p.authAndSetNameRESP2(pc, username, password); err != nil {
				return err
			}
		}
	} else {
		pc.protoVer = 2
		if err := p.authAndSetNameRESP2(pc, username, password); err != nil {
			return err
		}
	}

	if p.opts.DB > 0 {
		if err := pc.wr.WriteCommand("SELECT", p.opts.DB); err != nil {
			return err
		}
		if err := pc.wr.Flush(); err != nil {
			return err
		}
		if _, err := pc.rd.ReadReply(); err != nil {
			return err
		}
	}

	if p.opts.ReadOnly {
		if err := pc.wr.WriteCommand("READONLY"); err != nil {
			return err
		}
		if err := pc.wr.Flush(); err != nil {
			return err
		}
		if _, err := pc.rd.ReadReply(); err != nil {
			return err
		}
	}

	return nil
}

func (p *connPool) authAndSetNameRESP2(pc *pooledConn, username, password string) error {
	if password != "" {
		var authErr error
		if username != "" {
			if err := pc.wr.WriteCommand("AUTH", username, password); err != nil {
				return err
			}
			if err := pc.wr.Flush(); err != nil {
				return err
			}
			_, authErr = pc.rd.ReadReply()
		} else {
			if err := pc.wr.WriteCommand("AUTH", password); err != nil {
				return err
			}
			if err := pc.wr.Flush(); err != nil {
				return err
			}
			_, authErr = pc.rd.ReadReply()
		}
		if authErr != nil {
			p.metrics.authFailures.Add(1)
			return authErr
		}
	}
	if p.opts.ClientName != "" {
		if err := pc.wr.WriteCommand("CLIENT", "SETNAME", p.opts.ClientName); err != nil {
			return err
		}
		if err := pc.wr.Flush(); err != nil {
			return err
		}
		// Ignore unknown CLIENT SETNAME on restricted ACL profiles, but fail on socket error
		if _, err := pc.rd.ReadReply(); err != nil {
			if _, isRE := AsRedisError(err); !isRE {
				return err
			}
		}
	}
	return nil
}

func (p *connPool) pingConn(ctx context.Context, pc *pooledConn) error {
	dl := time.Now().Add(time.Second)
	if p.opts.ReadTimeout > 0 && p.opts.ReadTimeout < time.Second {
		dl = time.Now().Add(p.opts.ReadTimeout)
	}
	if ctxDL, ok := ctx.Deadline(); ok && ctxDL.Before(dl) {
		dl = ctxDL
	}
	_ = pc.cc.SetDeadline(dl)
	if err := pc.wr.WriteCommand("PING"); err != nil {
		return err
	}
	if err := pc.wr.Flush(); err != nil {
		return err
	}
	v, err := pc.rd.ReadReply()
	if err != nil {
		return err
	}
	s := v.String()
	if s != "PONG" && s != "" {
		return fmt.Errorf("%w: unexpected PING health reply %q", ErrProtocol, s)
	}
	return nil
}

func (p *connPool) notifyPoolEvent(kind PoolEventKind, err error) {
	for _, h := range p.opts.Hooks {
		h.OnPoolEvent(kind, p.opts.Addr, err)
	}
}

// execRoundTrip writes a single command and reads its reply on pc while honoring ctx deadlines
// AND immediate context cancellation (via context.AfterFunc) without leaking goroutines.
func (p *connPool) execRoundTrip(ctx context.Context, pc *pooledConn, readTimeoutOverride time.Duration, args ...any) (Value, error) {
	pc.cc.resetWriteCounter()

	// Install zero-goroutine context cancellation interrupt if ctx can cancel
	var stopCancel func() bool
	if ctx.Done() != nil {
		stopCancel = context.AfterFunc(ctx, func() {
			pc.markTainted()
			_ = pc.cc.SetDeadline(time.Unix(1, 0))
		})
		defer func() {
			stopCancel()
		}()
	}

	if err := p.applyWriteDeadline(ctx, pc); err != nil {
		return Value{}, err
	}
	if err := pc.wr.WriteCommand(args...); err != nil {
		pc.markTainted()
		return Value{}, resolveCtxOrSocketErr(ctx, err)
	}
	if err := pc.wr.Flush(); err != nil {
		pc.markTainted()
		return Value{}, resolveCtxOrSocketErr(ctx, err)
	}

	if err := p.applyReadDeadline(ctx, pc, readTimeoutOverride); err != nil {
		pc.markTainted()
		return Value{}, err
	}
	val, err := pc.rd.ReadReply()
	if err != nil {
		if _, isRedisErr := AsRedisError(err); !isRedisErr {
			pc.markTainted()
			return Value{}, resolveCtxOrSocketErr(ctx, err)
		}
		return val, err
	}
	return val, nil
}

func resolveCtxOrSocketErr(ctx context.Context, err error) error {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	if ctxDL, ok := ctx.Deadline(); ok && !time.Now().Before(ctxDL) {
		var ne net.Error
		if errors.As(err, &ne) && ne.Timeout() {
			return context.DeadlineExceeded
		}
	}
	return err
}

func (p *connPool) applyWriteDeadline(ctx context.Context, pc *pooledConn) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	var dl time.Time
	if p.opts.WriteTimeout > 0 {
		dl = time.Now().Add(p.opts.WriteTimeout)
	}
	if ctxDL, ok := ctx.Deadline(); ok && (dl.IsZero() || ctxDL.Before(dl)) {
		dl = ctxDL
	}
	return pc.cc.SetWriteDeadline(dl)
}

func (p *connPool) applyReadDeadline(ctx context.Context, pc *pooledConn, override time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	var dl time.Time
	if override > 0 {
		dl = time.Now().Add(override)
	} else if override == 0 && p.opts.ReadTimeout > 0 {
		dl = time.Now().Add(p.opts.ReadTimeout)
	}
	// Note: override < 0 means unbounded blocking wait (e.g. BLPOP 0 / XREAD BLOCK 0), bounded only by ctx.Deadline!
	if ctxDL, ok := ctx.Deadline(); ok && (dl.IsZero() || ctxDL.Before(dl)) {
		dl = ctxDL
	}
	return pc.cc.SetReadDeadline(dl)
}
