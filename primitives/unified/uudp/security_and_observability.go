package uudp

import (
	"container/list"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"io"
	"net"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// CookieProtector generates and verifies stateless HMAC-SHA256 source-address verification
// cookies (analogous to DTLS HelloVerifyRequest / QUIC Retry tokens).
// Because cookies are statelessly computed over the peer IP and a coarse time bucket,
// spoofed source floods allocate zero server memory prior to verification.
type CookieProtector struct {
	mu         sync.RWMutex
	currentKey [32]byte
	prevKey    [32]byte
	hasPrev    bool
	window     time.Duration
}

// NewCookieProtector creates a stateless source-address CookieProtector.
// If secret is empty, a cryptographically random 32-byte key is generated.
func NewCookieProtector(secret []byte, validityWindow time.Duration) (*CookieProtector, error) {
	cp := &CookieProtector{
		window: validityWindow,
	}
	if cp.window <= 0 {
		cp.window = 30 * time.Second
	}
	if len(secret) == 0 {
		if _, err := io.ReadFull(rand.Reader, cp.currentKey[:]); err != nil {
			return nil, err
		}
	} else {
		sum := sha256.Sum256(secret)
		cp.currentKey = sum
	}
	return cp, nil
}

// RotateSecret rotates the active HMAC key while retaining the previous key for graceful verification.
func (cp *CookieProtector) RotateSecret(newSecret []byte) {
	sum := sha256.Sum256(newSecret)
	cp.mu.Lock()
	cp.prevKey = cp.currentKey
	cp.hasPrev = true
	cp.currentKey = sum
	cp.mu.Unlock()
}

// Issue creates a hex-encoded stateless token bound to the peer's IP address and current time bucket.
func (cp *CookieProtector) Issue(addr net.Addr) string {
	ipStr := extractPeerIP(addr)
	cp.mu.RLock()
	key := cp.currentKey
	win := cp.window
	cp.mu.RUnlock()

	bucket := time.Now().UnixNano() / int64(win)
	return hexEncode(computeCookieMAC(key[:], ipStr, bucket))
}

// Verify checks whether token is a valid stateless cookie for addr within the current or previous time bucket.
func (cp *CookieProtector) Verify(addr net.Addr, token string) bool {
	rawTok, err := hexDecode(token)
	if err != nil || len(rawTok) != sha256.Size {
		return false
	}
	ipStr := extractPeerIP(addr)

	cp.mu.RLock()
	curKey := cp.currentKey
	prevKey := cp.prevKey
	hasPrev := cp.hasPrev
	win := cp.window
	cp.mu.RUnlock()

	nowBucket := time.Now().UnixNano() / int64(win)
	for b := nowBucket; b >= nowBucket-1; b-- {
		if hmac.Equal(rawTok, computeCookieMAC(curKey[:], ipStr, b)) {
			return true
		}
		if hasPrev && hmac.Equal(rawTok, computeCookieMAC(prevKey[:], ipStr, b)) {
			return true
		}
	}
	return false
}

func computeCookieMAC(key []byte, ipStr string, bucket int64) []byte {
	mac := hmac.New(sha256.New, key)
	var bBuf [8]byte
	binary.BigEndian.PutUint64(bBuf[:], uint64(bucket))
	_, _ = mac.Write(bBuf[:])
	_, _ = mac.Write([]byte(ipStr))
	return mac.Sum(nil)
}

func extractPeerIP(addr net.Addr) string {
	if addr == nil {
		return ""
	}
	if ua, ok := addr.(*net.UDPAddr); ok && ua.IP != nil {
		return ua.IP.String()
	}
	host, _, err := net.SplitHostPort(addr.String())
	if err == nil {
		return host
	}
	return addr.String()
}

type ipBucket struct {
	ip         string
	tokens     float64
	lastRefill time.Time
	elem       *list.Element
}

// PerIPRateLimiter enforces a token-bucket rate limit per source IP with a strictly bounded
// LRU table so spoofed source IPs cannot exhaust server memory.
type PerIPRateLimiter struct {
	mu       sync.Mutex
	rate     float64
	burst    float64
	maxPeers int
	buckets  map[string]*ipBucket
	lru      *list.List
}

// NewPerIPRateLimiter creates a bounded per-IP token-bucket rate limiter.
func NewPerIPRateLimiter(packetsPerSec float64, burst int, maxTrackedIPs int) *PerIPRateLimiter {
	if packetsPerSec <= 0 {
		packetsPerSec = 100
	}
	if burst <= 0 {
		burst = 50
	}
	if maxTrackedIPs <= 0 {
		maxTrackedIPs = 4096
	}
	return &PerIPRateLimiter{
		rate:     packetsPerSec,
		burst:    float64(burst),
		maxPeers: maxTrackedIPs,
		buckets:  make(map[string]*ipBucket, min(maxTrackedIPs, 256)),
		lru:      list.New(),
	}
}

// Allow reports whether a datagram from addr is permitted within its rate budget.
func (rl *PerIPRateLimiter) Allow(addr net.Addr) bool {
	ip := extractPeerIP(addr)
	now := time.Now()

	rl.mu.Lock()
	defer rl.mu.Unlock()

	b, ok := rl.buckets[ip]
	if !ok {
		if len(rl.buckets) >= rl.maxPeers {
			if oldest := rl.lru.Back(); oldest != nil {
				ev := oldest.Value.(*ipBucket)
				rl.lru.Remove(oldest)
				delete(rl.buckets, ev.ip)
			}
		}
		b = &ipBucket{
			ip:         ip,
			tokens:     rl.burst - 1,
			lastRefill: now,
		}
		b.elem = rl.lru.PushFront(b)
		rl.buckets[ip] = b
		return true
	}

	elapsed := now.Sub(b.lastRefill).Seconds()
	if elapsed > 0 {
		b.tokens += elapsed * rl.rate
		if b.tokens > rl.burst {
			b.tokens = rl.burst
		}
		b.lastRefill = now
	}
	rl.lru.MoveToFront(b.elem)
	if b.tokens < 1.0 {
		return false
	}
	b.tokens -= 1.0
	return true
}

// OutboundPacer paces outgoing UDP packets using a token bucket to prevent burst-induced socket drops.
type OutboundPacer struct {
	mu         sync.Mutex
	rate       float64
	burst      float64
	tokens     float64
	lastRefill time.Time
}

// NewOutboundPacer creates a token-bucket pacer for outgoing UDP transmissions.
func NewOutboundPacer(packetsPerSec float64, burst int) *OutboundPacer {
	if packetsPerSec <= 0 {
		return nil
	}
	if burst <= 0 {
		burst = 32
	}
	return &OutboundPacer{
		rate:       packetsPerSec,
		burst:      float64(burst),
		tokens:     float64(burst),
		lastRefill: time.Now(),
	}
}

// WaitDuration returns the duration the caller should wait before transmitting a packet.
func (op *OutboundPacer) WaitDuration() time.Duration {
	if op == nil {
		return 0
	}
	now := time.Now()
	op.mu.Lock()
	defer op.mu.Unlock()

	elapsed := now.Sub(op.lastRefill).Seconds()
	if elapsed > 0 {
		op.tokens += elapsed * op.rate
		if op.tokens > op.burst {
			op.tokens = op.burst
		}
		op.lastRefill = now
	}
	if op.tokens >= 1.0 {
		op.tokens -= 1.0
		return 0
	}
	needed := 1.0 - op.tokens
	waitSec := needed / op.rate
	op.tokens = 0
	op.lastRefill = now.Add(time.Duration(waitSec * float64(time.Second)))
	return time.Duration(waitSec * float64(time.Second))
}

// Wait blocks until an outbound pacing token is available or ctx is cancelled.
func (op *OutboundPacer) Wait(ctx context.Context) error {
	if op == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	d := op.WaitDuration()
	if d <= 0 {
		return nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// TryAllow consumes one outbound pacing token without blocking, returning false if rate-limited.
func (op *OutboundPacer) TryAllow() bool {
	if op == nil {
		return true
	}
	now := time.Now()
	op.mu.Lock()
	defer op.mu.Unlock()

	elapsed := now.Sub(op.lastRefill).Seconds()
	if elapsed > 0 {
		op.tokens += elapsed * op.rate
		if op.tokens > op.burst {
			op.tokens = op.burst
		}
		op.lastRefill = now
	}
	if op.tokens < 1.0 {
		return false
	}
	op.tokens -= 1.0
	return true
}

type peerStateEntry struct {
	peer      string
	values    map[string]any
	verified  bool
	expiresAt time.Time
	elem      *list.Element
}

// PeerTable is an optional, strictly bounded LRU + TTL table for storing lightweight per-peer state.
type PeerTable struct {
	mu       sync.Mutex
	maxPeers int
	ttl      time.Duration
	entries  map[string]*peerStateEntry
	lru      *list.List
}

// NewPeerTable creates a bounded LRU+TTL peer state table.
func NewPeerTable(maxPeers int, ttl time.Duration) *PeerTable {
	if maxPeers <= 0 {
		maxPeers = 1024
	}
	if ttl <= 0 {
		ttl = 5 * time.Minute
	}
	return &PeerTable{
		maxPeers: maxPeers,
		ttl:      ttl,
		entries:  make(map[string]*peerStateEntry, min(maxPeers, 256)),
		lru:      list.New(),
	}
}

// Set stores a key/value attribute for peerAddr.
func (pt *PeerTable) Set(peerAddr, key string, val any) {
	now := time.Now()
	pt.mu.Lock()
	defer pt.mu.Unlock()

	if ent, ok := pt.entries[peerAddr]; ok {
		ent.expiresAt = now.Add(pt.ttl)
		ent.values[key] = val
		pt.lru.MoveToFront(ent.elem)
		return
	}
	if len(pt.entries) >= pt.maxPeers {
		if oldest := pt.lru.Back(); oldest != nil {
			ev := oldest.Value.(*peerStateEntry)
			pt.lru.Remove(oldest)
			delete(pt.entries, ev.peer)
		}
	}
	ent := &peerStateEntry{
		peer:      peerAddr,
		values:    map[string]any{key: val},
		expiresAt: now.Add(pt.ttl),
	}
	ent.elem = pt.lru.PushFront(ent)
	pt.entries[peerAddr] = ent
}

// Get retrieves a stored attribute for peerAddr if present and unexpired.
func (pt *PeerTable) Get(peerAddr, key string) (any, bool) {
	now := time.Now()
	pt.mu.Lock()
	defer pt.mu.Unlock()

	ent, ok := pt.entries[peerAddr]
	if !ok {
		return nil, false
	}
	if now.After(ent.expiresAt) {
		pt.lru.Remove(ent.elem)
		delete(pt.entries, peerAddr)
		return nil, false
	}
	ent.expiresAt = now.Add(pt.ttl)
	pt.lru.MoveToFront(ent.elem)
	v, exists := ent.values[key]
	return v, exists
}

// MarkVerified marks peerAddr as return-path verified in the bounded peer table.
func (pt *PeerTable) MarkVerified(peerAddr string) {
	pt.Set(peerAddr, "_verified", true)
}

// IsVerified reports whether peerAddr has been marked verified and has not expired.
func (pt *PeerTable) IsVerified(peerAddr string) bool {
	v, ok := pt.Get(peerAddr, "_verified")
	if !ok {
		return false
	}
	b, _ := v.(bool)
	return b
}

// Len returns the current number of peers in the bounded table.
func (pt *PeerTable) Len() int {
	pt.mu.Lock()
	defer pt.mu.Unlock()
	return len(pt.entries)
}

// EventType identifies a lifecycle or security event emitted by Server or Client.
type EventType string

const (
	EventServerStarted          EventType = "server.started"
	EventServerStopped          EventType = "server.stopped"
	EventPacketReceived         EventType = "packet.received"
	EventPacketRouted           EventType = "packet.routed"
	EventPacketTruncated        EventType = "packet.truncated"
	EventPacketOversized        EventType = "packet.oversized"
	EventCookieChallenged       EventType = "security.cookie_challenged"
	EventCookieVerified         EventType = "security.cookie_verified"
	EventAuthFailed             EventType = "security.auth_failed"
	EventReplayRejected         EventType = "security.replay_rejected"
	EventAmplificationBlocked   EventType = "security.amplification_blocked"
	EventRateLimited            EventType = "security.rate_limited"
	EventOverloadDropped        EventType = "overload.dropped"
	EventRequestRetried         EventType = "client.retried"
	EventRequestTimedOut        EventType = "client.timed_out"
	EventSpoofedResponseDropped EventType = "client.spoofed_response"
	EventRequestCancelled       EventType = "request.cancelled"
	EventPanicRecovered         EventType = "handler.panic_recovered"
)

// Event carries structured diagnostic information to an EventHook.
type Event struct {
	Type       EventType
	RemoteAddr string
	Route      string
	RequestID  uint64
	Bytes      int
	Duration   time.Duration
	Error      error
}

// MetricsSnapshot captures a point-in-time snapshot of UDP server and client telemetry.
type MetricsSnapshot struct {
	PacketsReceived          uint64        `json:"packets_received"`
	PacketsSent              uint64        `json:"packets_sent"`
	BytesReceived            uint64        `json:"bytes_received"`
	BytesSent                uint64        `json:"bytes_sent"`
	PacketsRouted            uint64        `json:"packets_routed"`
	RawPacketsHandled        uint64        `json:"raw_packets_handled"`
	TruncatedDropped         uint64        `json:"truncated_dropped"`
	OversizedDropped         uint64        `json:"oversized_dropped"`
	EmptyDropped             uint64        `json:"empty_dropped"`
	MalformedDropped         uint64        `json:"malformed_dropped"`
	SourceFiltered           uint64        `json:"source_filtered"`
	RateLimitedDropped       uint64        `json:"rate_limited_dropped"`
	PreSlotDropped           uint64        `json:"pre_slot_dropped"`
	OverloadDropped          uint64        `json:"overload_dropped"`
	CookieChallengesIssued   uint64        `json:"cookie_challenges_issued"`
	CookieChallengesVerified uint64        `json:"cookie_challenges_verified"`
	AuthFailures             uint64        `json:"auth_failures"`
	ReplaysRejected          uint64        `json:"replays_rejected"`
	AmplificationBlocked     uint64        `json:"amplification_blocked"`
	AcksSent                 uint64        `json:"acks_sent"`
	AcksReceived             uint64        `json:"acks_received"`
	RemoteCancelsSent        uint64        `json:"remote_cancels_sent"`
	RemoteCancelsReceived    uint64        `json:"remote_cancels_received"`
	FragmentsReassembled     uint64        `json:"fragments_reassembled"`
	FragmentsFailed          uint64        `json:"fragments_failed"`
	RequestsSent             uint64        `json:"requests_sent"`
	ResponsesReceived        uint64        `json:"responses_received"`
	RetriesAttempted         uint64        `json:"retries_attempted"`
	RequestsTimedOut         uint64        `json:"requests_timed_out"`
	LateResponsesDiscarded   uint64        `json:"late_responses_discarded"`
	SpoofedResponsesRejected uint64        `json:"spoofed_responses_rejected"`
	IdempotentHits           uint64        `json:"idempotent_hits"`
	PanicsRecovered          uint64        `json:"panics_recovered"`
	ActiveInFlight           int64         `json:"active_in_flight"`
	PendingClientRequests    int64         `json:"pending_client_requests"`
	LatencyP50               time.Duration `json:"latency_p50"`
	LatencyP95               time.Duration `json:"latency_p95"`
	LatencyP99               time.Duration `json:"latency_p99"`
}

// MetricsCollector records atomic operational counters and a bounded latency ring buffer.
type MetricsCollector struct {
	PacketsReceived          atomic.Uint64
	PacketsSent              atomic.Uint64
	BytesReceived            atomic.Uint64
	BytesSent                atomic.Uint64
	PacketsRouted            atomic.Uint64
	RawPacketsHandled        atomic.Uint64
	TruncatedDropped         atomic.Uint64
	OversizedDropped         atomic.Uint64
	EmptyDropped             atomic.Uint64
	MalformedDropped         atomic.Uint64
	SourceFiltered           atomic.Uint64
	RateLimitedDropped       atomic.Uint64
	PreSlotDropped           atomic.Uint64
	OverloadDropped          atomic.Uint64
	CookieChallengesIssued   atomic.Uint64
	CookieChallengesVerified atomic.Uint64
	AuthFailures             atomic.Uint64
	ReplaysRejected          atomic.Uint64
	AmplificationBlocked     atomic.Uint64
	AcksSent                 atomic.Uint64
	AcksReceived             atomic.Uint64
	RemoteCancelsSent        atomic.Uint64
	RemoteCancelsReceived    atomic.Uint64
	FragmentsReassembled     atomic.Uint64
	FragmentsFailed          atomic.Uint64
	RequestsSent             atomic.Uint64
	ResponsesReceived        atomic.Uint64
	RetriesAttempted         atomic.Uint64
	RequestsTimedOut         atomic.Uint64
	LateResponsesDiscarded   atomic.Uint64
	SpoofedResponsesRejected atomic.Uint64
	IdempotentHits           atomic.Uint64
	PanicsRecovered          atomic.Uint64
	ActiveInFlight           atomic.Int64
	PendingClientRequests    atomic.Int64

	latMu      sync.Mutex
	latSamples []time.Duration
	latCursor  int
}

// NewMetricsCollector creates a bounded MetricsCollector.
func NewMetricsCollector() *MetricsCollector {
	return &MetricsCollector{
		latSamples: make([]time.Duration, 0, 512),
	}
}

// RecordLatency records a handler or RTT duration sample in a bounded 512-slot ring buffer.
func (mc *MetricsCollector) RecordLatency(d time.Duration) {
	mc.latMu.Lock()
	if len(mc.latSamples) < 512 {
		mc.latSamples = append(mc.latSamples, d)
	} else {
		mc.latSamples[mc.latCursor] = d
		mc.latCursor = (mc.latCursor + 1) % 512
	}
	mc.latMu.Unlock()
}

// Snapshot returns a point-in-time MetricsSnapshot including P50, P95, and P99 latency percentiles.
func (mc *MetricsCollector) Snapshot() MetricsSnapshot {
	var p50, p95, p99 time.Duration
	mc.latMu.Lock()
	if n := len(mc.latSamples); n > 0 {
		cp := make([]time.Duration, n)
		copy(cp, mc.latSamples)
		mc.latMu.Unlock()
		slices.Sort(cp)
		p50 = cp[(n*50)/100]
		p95Idx := (n * 95) / 100
		if p95Idx >= n {
			p95Idx = n - 1
		}
		p99Idx := (n * 99) / 100
		if p99Idx >= n {
			p99Idx = n - 1
		}
		p95 = cp[p95Idx]
		p99 = cp[p99Idx]
	} else {
		mc.latMu.Unlock()
	}

	return MetricsSnapshot{
		PacketsReceived:          mc.PacketsReceived.Load(),
		PacketsSent:              mc.PacketsSent.Load(),
		BytesReceived:            mc.BytesReceived.Load(),
		BytesSent:                mc.BytesSent.Load(),
		PacketsRouted:            mc.PacketsRouted.Load(),
		RawPacketsHandled:        mc.RawPacketsHandled.Load(),
		TruncatedDropped:         mc.TruncatedDropped.Load(),
		OversizedDropped:         mc.OversizedDropped.Load(),
		EmptyDropped:             mc.EmptyDropped.Load(),
		MalformedDropped:         mc.MalformedDropped.Load(),
		SourceFiltered:           mc.SourceFiltered.Load(),
		RateLimitedDropped:       mc.RateLimitedDropped.Load(),
		PreSlotDropped:           mc.PreSlotDropped.Load(),
		OverloadDropped:          mc.OverloadDropped.Load(),
		CookieChallengesIssued:   mc.CookieChallengesIssued.Load(),
		CookieChallengesVerified: mc.CookieChallengesVerified.Load(),
		AuthFailures:             mc.AuthFailures.Load(),
		ReplaysRejected:          mc.ReplaysRejected.Load(),
		AmplificationBlocked:     mc.AmplificationBlocked.Load(),
		AcksSent:                 mc.AcksSent.Load(),
		AcksReceived:             mc.AcksReceived.Load(),
		RemoteCancelsSent:        mc.RemoteCancelsSent.Load(),
		RemoteCancelsReceived:    mc.RemoteCancelsReceived.Load(),
		FragmentsReassembled:     mc.FragmentsReassembled.Load(),
		FragmentsFailed:          mc.FragmentsFailed.Load(),
		RequestsSent:             mc.RequestsSent.Load(),
		ResponsesReceived:        mc.ResponsesReceived.Load(),
		RetriesAttempted:         mc.RetriesAttempted.Load(),
		RequestsTimedOut:         mc.RequestsTimedOut.Load(),
		LateResponsesDiscarded:   mc.LateResponsesDiscarded.Load(),
		SpoofedResponsesRejected: mc.SpoofedResponsesRejected.Load(),
		IdempotentHits:           mc.IdempotentHits.Load(),
		PanicsRecovered:          mc.PanicsRecovered.Load(),
		ActiveInFlight:           mc.ActiveInFlight.Load(),
		PendingClientRequests:    mc.PendingClientRequests.Load(),
		LatencyP50:               p50,
		LatencyP95:               p95,
		LatencyP99:               p99,
	}
}

// RedactSensitiveMetadata returns a copy of meta with secret, token, password, key, and signature values redacted.
func RedactSensitiveMetadata(meta map[string]string) map[string]string {
	if len(meta) == 0 {
		return nil
	}
	out := make(map[string]string, len(meta))
	for k, v := range meta {
		lower := strings.ToLower(k)
		if strings.Contains(lower, "secret") ||
			strings.Contains(lower, "token") ||
			strings.Contains(lower, "password") ||
			strings.Contains(lower, "authorization") ||
			strings.Contains(lower, "api_key") ||
			strings.Contains(lower, "apikey") ||
			strings.Contains(lower, "_sig") ||
			strings.Contains(lower, "cookie") {
			out[k] = "[REDACTED]"
		} else {
			out[k] = v
		}
	}
	return out
}
