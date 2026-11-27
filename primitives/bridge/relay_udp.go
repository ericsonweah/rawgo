package bridge

import (
	"container/list"
	"context"
	"errors"
	"net"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// UDPRelayConfig configures a datagram-boundary-preserving UDPRelay with bounded per-peer sessions.
type UDPRelayConfig struct {
	Target                 TargetEndpoint
	Policy                 DestinationPolicy
	MaxDatagramBytes       int
	MaxSessions            int
	SessionIdleTTL         time.Duration
	MaxAmplificationFactor int
	EvictOldestOnFull      bool
	EventHook              func(DiagnosticEvent)
}

// DefaultUDPRelayConfig returns safe defaults for relaying UDP datagrams to an explicit local worker.
func DefaultUDPRelayConfig(target TargetEndpoint) UDPRelayConfig {
	return UDPRelayConfig{
		Target:                 target,
		Policy:                 DefaultLocalWorkerPolicy(),
		MaxDatagramBytes:       4096,
		MaxSessions:            512,
		SessionIdleTTL:         30 * time.Second,
		MaxAmplificationFactor: 3,
		EvictOldestOnFull:      false,
	}
}

type udpPeerSession struct {
	peerKey        string
	downstreamPC   net.PacketConn
	downstreamAddr net.Addr
	upstreamConn   *net.UDPConn
	lastSeenUnix   atomic.Int64
	lastReqBytes   atomic.Int64
	lruElem        *list.Element
	closeOnce      sync.Once
}

func (s *udpPeerSession) close() {
	s.closeOnce.Do(func() {
		if s.upstreamConn != nil {
			_ = s.upstreamConn.Close()
		}
	})
}

// UDPRelay forwards UDP datagrams 1-to-1 while preserving exact datagram boundaries, maintaining
// a bounded TTL+LRU session table of connected upstream sockets so spoofed or flooded UDP sources
// cannot exhaust file descriptors or memory, and enforcing anti-amplification on replies.
type UDPRelay struct {
	cfg        UDPRelayConfig
	targetAddr *net.UDPAddr
	metrics    BridgeMetrics

	mu       sync.Mutex
	sessions map[string]*udpPeerSession
	lru      *list.List // front = most recently active, back = least recently active

	stopSweep    chan struct{}
	stopOnce     sync.Once
	sweepStarted bool
	wg           sync.WaitGroup
	closed       atomic.Bool
}

// NewUDPRelay validates cfg against DestinationPolicy without starting background goroutines
// until the first UDP datagram session is created.
func NewUDPRelay(cfg UDPRelayConfig) (*UDPRelay, error) {
	netName := strings.ToLower(strings.TrimSpace(cfg.Target.Network))
	if netName == "" {
		netName = "udp"
		cfg.Target.Network = "udp"
	}
	if netName != "udp" && netName != "udp4" && netName != "udp6" {
		return nil, &BridgeError{
			Category: CategoryPolicyRejected,
			Code:     "INVALID_UDP_NETWORK",
			Stage:    StageBeforeWrite,
			Target:   cfg.Target.String(),
			Message:  "UDPRelay requires Network 'udp', 'udp4', or 'udp6'",
		}
	}
	if err := cfg.Policy.ValidateTarget(context.Background(), cfg.Target); err != nil {
		return nil, err
	}
	uAddr, err := net.ResolveUDPAddr(netName, cfg.Target.Address)
	if err != nil {
		return nil, &BridgeError{
			Category: CategoryUpstreamUnavailable,
			Code:     "UDP_RESOLVE_FAILED",
			Stage:    StageBeforeWrite,
			Target:   cfg.Target.String(),
			Message:  "failed resolving upstream UDP address",
			Cause:    err,
		}
	}
	if parsedIP, ok := netip.AddrFromSlice(uAddr.IP); ok {
		if err := cfg.Policy.ValidateResolvedIP(parsedIP.Unmap(), cfg.Target.String()); err != nil {
			return nil, err
		}
	}
	if cfg.MaxDatagramBytes <= 0 {
		cfg.MaxDatagramBytes = 4096
	}
	if cfg.MaxSessions <= 0 {
		cfg.MaxSessions = 512
	}
	if cfg.SessionIdleTTL <= 0 {
		cfg.SessionIdleTTL = 30 * time.Second
	}

	r := &UDPRelay{
		cfg:        cfg,
		targetAddr: uAddr,
		sessions:   make(map[string]*udpPeerSession, 64),
		lru:        list.New(),
		stopSweep:  make(chan struct{}),
	}
	return r, nil
}

// Metrics returns the atomic telemetry counters for this UDP relay.
func (r *UDPRelay) Metrics() *BridgeMetrics {
	return &r.metrics
}

// ActiveSessionCount returns the current number of active NAT/peer UDP sessions.
func (r *UDPRelay) ActiveSessionCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.sessions)
}

// HandlePacket satisfies rawgo-unified's UDPService.Handler signature directly.
// Each datagram is written as an atomic datagram to the peer's connected upstream UDP socket
// without coalescing or splitting.
func (r *UDPRelay) HandlePacket(ctx context.Context, downstreamPC net.PacketConn, remoteAddr net.Addr, packet []byte) error {
	if r.closed.Load() {
		return ErrBridgeClosed
	}
	if len(packet) > r.cfg.MaxDatagramBytes {
		err := &BridgeError{
			Category: CategoryPolicyRejected,
			Code:     "OVERSIZED_UDP_DATAGRAM",
			Stage:    StageBeforeWrite,
			Target:   r.cfg.Target.String(),
			Message:  ErrOversizedDatagram.Error(),
			Cause:    ErrOversizedDatagram,
		}
		r.metrics.recordError(err)
		return err
	}
	if ctx.Err() != nil {
		err := &BridgeError{
			Category: CategoryDownstreamCancelled,
			Code:     "UDP_CONTEXT_CANCELLED",
			Stage:    StageBeforeWrite,
			Target:   r.cfg.Target.String(),
			Message:  "downstream UDP context cancelled before dispatch",
			Cause:    ctx.Err(),
		}
		r.metrics.recordError(err)
		return err
	}

	r.metrics.RequestsStarted.Add(1)
	sess, err := r.getOrCreateSession(downstreamPC, remoteAddr, len(packet))
	if err != nil {
		r.metrics.recordError(err)
		return err
	}

	_ = sess.upstreamConn.SetWriteDeadline(time.Now().Add(2 * time.Second))
	n, wErr := sess.upstreamConn.Write(packet)
	if wErr != nil {
		err := &BridgeError{
			Category: CategoryUpstreamUnavailable,
			Code:     "UDP_UPSTREAM_WRITE_FAILED",
			Stage:    StageBeforeWrite,
			Target:   r.cfg.Target.String(),
			Message:  "failed writing UDP datagram to upstream",
			Cause:    wErr,
		}
		r.metrics.recordError(err)
		return err
	}
	r.metrics.BytesDownstreamToUp.Add(uint64(n))
	r.metrics.RequestsCompleted.Add(1)
	return nil
}

func (r *UDPRelay) getOrCreateSession(downstreamPC net.PacketConn, remoteAddr net.Addr, reqBytes int) (*udpPeerSession, error) {
	key := remoteAddr.String()
	now := time.Now().UnixNano()

	r.mu.Lock()
	if r.closed.Load() {
		r.mu.Unlock()
		return nil, ErrBridgeClosed
	}
	if existing, ok := r.sessions[key]; ok {
		existing.lastSeenUnix.Store(now)
		if reqBytes > 0 {
			existing.lastReqBytes.Store(int64(reqBytes))
		}
		r.lru.MoveToFront(existing.lruElem)
		r.mu.Unlock()
		return existing, nil
	}

	// Reclaim expired idle sessions first if at capacity.
	if len(r.sessions) >= r.cfg.MaxSessions {
		r.evictExpiredLocked(now)
	}
	var evicted *udpPeerSession
	if len(r.sessions) >= r.cfg.MaxSessions {
		if !r.cfg.EvictOldestOnFull {
			r.mu.Unlock()
			return nil, &BridgeError{
				Category: CategoryLocalOverload,
				Code:     "UDP_SESSION_TABLE_FULL",
				Stage:    StageBeforeWrite,
				Target:   r.cfg.Target.String(),
				Message:  "UDPRelay MaxSessions limit reached",
				Cause:    ErrOverloaded,
			}
		}
		if back := r.lru.Back(); back != nil {
			evicted = back.Value.(*udpPeerSession)
			r.removeSessionLocked(evicted)
			r.metrics.UDPSessionsEvicted.Add(1)
		}
	}
	r.mu.Unlock()

	if evicted != nil {
		evicted.close()
	}

	upConn, err := net.DialUDP(r.cfg.Target.Network, nil, r.targetAddr)
	if err != nil {
		return nil, &BridgeError{
			Category: CategoryUpstreamUnavailable,
			Code:     "UDP_DIAL_FAILED",
			Stage:    StageBeforeWrite,
			Target:   r.cfg.Target.String(),
			Message:  "failed opening connected upstream UDP socket",
			Cause:    err,
		}
	}

	sess := &udpPeerSession{
		peerKey:        key,
		downstreamPC:   downstreamPC,
		downstreamAddr: remoteAddr,
		upstreamConn:   upConn,
	}
	sess.lastSeenUnix.Store(now)
	sess.lastReqBytes.Store(int64(max(reqBytes, 1)))

	r.mu.Lock()
	if r.closed.Load() {
		r.mu.Unlock()
		sess.close()
		return nil, ErrBridgeClosed
	}
	// Check if a concurrent packet created the session while dialing.
	if raced, ok := r.sessions[key]; ok {
		raced.lastSeenUnix.Store(now)
		r.lru.MoveToFront(raced.lruElem)
		r.mu.Unlock()
		sess.close()
		return raced, nil
	}
	if len(r.sessions) >= r.cfg.MaxSessions && !r.cfg.EvictOldestOnFull {
		r.mu.Unlock()
		sess.close()
		return nil, &BridgeError{
			Category: CategoryLocalOverload,
			Code:     "UDP_SESSION_TABLE_FULL",
			Stage:    StageBeforeWrite,
			Target:   r.cfg.Target.String(),
			Message:  "UDPRelay MaxSessions limit reached",
			Cause:    ErrOverloaded,
		}
	}
	sess.lruElem = r.lru.PushFront(sess)
	r.sessions[key] = sess
	r.metrics.UDPActiveSessions.Store(int64(len(r.sessions)))
	if !r.sweepStarted {
		r.sweepStarted = true
		r.wg.Add(1)
		go r.sweepIdleLoop()
	}
	r.wg.Add(1)
	r.mu.Unlock()

	go r.readUpstreamSessionLoop(sess)
	return sess, nil
}

func (r *UDPRelay) readUpstreamSessionLoop(sess *udpPeerSession) {
	defer r.wg.Done()
	defer func() {
		r.mu.Lock()
		if cur, ok := r.sessions[sess.peerKey]; ok && cur == sess {
			r.removeSessionLocked(sess)
		}
		r.mu.Unlock()
		sess.close()
	}()

	buf := make([]byte, r.cfg.MaxDatagramBytes+1)
	for {
		if r.closed.Load() {
			return
		}
		_ = sess.upstreamConn.SetReadDeadline(time.Now().Add(r.cfg.SessionIdleTTL))
		n, err := sess.upstreamConn.Read(buf)
		if err != nil {
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				if time.Since(time.Unix(0, sess.lastSeenUnix.Load())) >= r.cfg.SessionIdleTTL {
					return
				}
				continue
			}
			return
		}
		if n > r.cfg.MaxDatagramBytes {
			// Never forward silently truncated datagrams.
			continue
		}
		if r.cfg.MaxAmplificationFactor > 0 {
			maxReply := int(sess.lastReqBytes.Load()) * r.cfg.MaxAmplificationFactor
			if n > maxReply {
				r.metrics.UDPAmplificationDrops.Add(1)
				continue
			}
		}
		sess.lastSeenUnix.Store(time.Now().UnixNano())
		if wn, wErr := sess.downstreamPC.WriteTo(buf[:n], sess.downstreamAddr); wErr == nil {
			r.metrics.BytesUpstreamToDown.Add(uint64(wn))
		}
	}
}

func (r *UDPRelay) sweepIdleLoop() {
	defer r.wg.Done()
	interval := r.cfg.SessionIdleTTL / 2
	if interval < 25*time.Millisecond {
		interval = 25 * time.Millisecond
	}
	if interval > time.Second {
		interval = time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-r.stopSweep:
			return
		case <-ticker.C:
			var stale []*udpPeerSession
			now := time.Now().UnixNano()
			r.mu.Lock()
			stale = r.evictExpiredLocked(now)
			r.mu.Unlock()
			for _, s := range stale {
				s.close()
			}
		}
	}
}

func (r *UDPRelay) evictExpiredLocked(nowNano int64) []*udpPeerSession {
	ttlNano := r.cfg.SessionIdleTTL.Nanoseconds()
	var evicted []*udpPeerSession
	for elem := r.lru.Back(); elem != nil; {
		prev := elem.Prev()
		sess := elem.Value.(*udpPeerSession)
		if nowNano-sess.lastSeenUnix.Load() >= ttlNano {
			r.removeSessionLocked(sess)
			r.metrics.UDPSessionsEvicted.Add(1)
			evicted = append(evicted, sess)
		}
		elem = prev
	}
	return evicted
}

func (r *UDPRelay) removeSessionLocked(sess *udpPeerSession) {
	delete(r.sessions, sess.peerKey)
	if sess.lruElem != nil {
		r.lru.Remove(sess.lruElem)
		sess.lruElem = nil
	}
	r.metrics.UDPActiveSessions.Store(int64(len(r.sessions)))
}

// Shutdown closes all active upstream UDP session sockets and waits up to ctx for session goroutines to exit.
func (r *UDPRelay) Shutdown(ctx context.Context) error {
	r.closed.Store(true)
	r.stopOnce.Do(func() {
		close(r.stopSweep)
	})

	r.mu.Lock()
	all := make([]*udpPeerSession, 0, len(r.sessions))
	for _, s := range r.sessions {
		all = append(all, s)
	}
	r.sessions = make(map[string]*udpPeerSession)
	r.lru.Init()
	r.metrics.UDPActiveSessions.Store(0)
	r.mu.Unlock()

	for _, s := range all {
		s.close()
	}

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
		return ctx.Err()
	}
}
