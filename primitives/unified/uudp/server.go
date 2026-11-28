package uudp

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

const socketMsgTrunc = 0x10 | 0x20

func classifyWindowsUDPRecvError(err error) (truncated, transientReset bool) {
	if runtime.GOOS != "windows" || err == nil {
		return false, false
	}
	var se syscall.Errno
	if errors.As(err, &se) {
		switch uintptr(se) {
		case 10040: // WSAEMSGSIZE
			return true, false
		case 10054: // WSAECONNRESET (ICMP Port Unreachable on UDP socket)
			return false, true
		}
	}
	return false, false
}

// OverloadPolicy specifies how the UDP Server behaves when MaxInFlight worker slots are full.
type OverloadPolicy uint8

const (
	// OverloadDrop immediately drops incoming datagrams when MaxInFlight is full (default).
	OverloadDrop OverloadPolicy = 0
	// OverloadReject sends a compact ErrCodeServerOverloaded response (when safe) and drops the datagram.
	OverloadReject OverloadPolicy = 1
	// OverloadBlock blocks the socket read loop until a worker slot frees up or context expires.
	OverloadBlock OverloadPolicy = 2
)

// RawHandlerFunc handles raw incoming UDP datagrams directly without classification or routing.
type RawHandlerFunc func(c *Context) error

// ServerConfig configures a rawgo-udp Server instance.
type ServerConfig struct {
	// Network is "udp", "udp4", or "udp6" (default "udp").
	Network string
	// Addr is the local UDP bind address (e.g. "127.0.0.1:0" or "[::1]:9000").
	Addr string
	// ReadBufferBytes sets the kernel socket SO_RCVBUF size if > 0.
	ReadBufferBytes int
	// WriteBufferBytes sets the kernel socket SO_SNDBUF size if > 0.
	WriteBufferBytes int
	// MaxPacketBytes is the maximum accepted UDP payload size (default 4096, max 65507).
	MaxPacketBytes int
	// MaxResponseBytes is the maximum outgoing UDP payload size (default 4096, max 65507).
	MaxResponseBytes int
	// MaxAmplificationFactor limits responses to unverified peers to N * request bytes (default 3; 0 disables).
	MaxAmplificationFactor int
	// AllowTruncated delivers truncated datagrams with Context.Truncated=true instead of dropping them (default false).
	AllowTruncated bool
	// AllowEmptyPackets delivers 0-byte datagrams instead of dropping them (default false).
	AllowEmptyPackets bool
	// MaxInFlight limits concurrent datagram handler goroutines (default 128; 1 = synchronous single-reader loop).
	MaxInFlight int
	// OverloadPolicy controls behavior when MaxInFlight is reached (default OverloadDrop).
	OverloadPolicy OverloadPolicy
	// HandlerTimeout sets a per-datagram context deadline for handler execution (default 5s).
	HandlerTimeout time.Duration
	// WriteTimeout sets the socket write deadline for outgoing replies (default 2s).
	WriteTimeout time.Duration
	// OutboundRateLimit limits outgoing server packets/sec if > 0.
	OutboundRateLimit float64
	// OutboundBurst sets the token-bucket burst for OutboundRateLimit.
	OutboundBurst int
	// Classifier extracts route keys and Envelopes from incoming datagrams (default HybridClassifier).
	Classifier Classifier
	// RawHandler, if set, receives all valid incoming datagrams directly instead of Router dispatch.
	RawHandler RawHandlerFunc
	// SourceFilter optionally filters source addresses before allocation or parsing (return false to drop).
	SourceFilter func(addr net.Addr) bool
	// ValidationHook optionally inspects raw packet bytes before classification/routing.
	ValidationHook func(raw []byte, addr net.Addr) error
	// Protector optionally authenticates/decrypts incoming Envelopes and signs/encrypts outgoing replies.
	Protector *PacketProtector
	// CookieProtector optionally provides stateless HMAC-SHA256 source-address verification.
	CookieProtector *CookieProtector
	// PreSlotRateLimiter optionally enforces per-IP rate limiting directly in the socket reader
	// loop BEFORE acquiring a MaxInFlight worker slot, spawning a goroutine, or decompressing payloads.
	PreSlotRateLimiter *PerIPRateLimiter
	// PreSlotCookieProtector optionally enforces stateless HMAC-SHA256 source-address cookie verification
	// directly in the socket reader loop BEFORE acquiring a MaxInFlight worker slot, spawning a goroutine,
	// or running flate decompression.
	PreSlotCookieProtector *CookieProtector
	// PeerTable optionally tracks bounded per-peer verification and state.
	PeerTable *PeerTable
	// EventHook receives non-blocking lifecycle and security diagnostic events.
	EventHook func(ev Event)
	// ErrorHandler is invoked when a route or raw handler returns an error.
	ErrorHandler func(c *Context, err error)
	// Logger is the structured logger used by the server.
	Logger *slog.Logger
}

// DefaultServerConfig returns production-hardened defaults for a UDP Server.
func DefaultServerConfig() ServerConfig {
	return ServerConfig{
		Network:                "udp",
		Addr:                   "127.0.0.1:0",
		MaxPacketBytes:         DefaultMaxPacketBytes,
		MaxResponseBytes:       DefaultMaxPacketBytes,
		MaxAmplificationFactor: 3,
		AllowTruncated:         false,
		AllowEmptyPackets:      false,
		MaxInFlight:            128,
		OverloadPolicy:         OverloadDrop,
		HandlerTimeout:         5 * time.Second,
		WriteTimeout:           2 * time.Second,
		Classifier:             HybridClassifier{},
	}
}

type managedConn struct {
	pc    net.PacketConn
	owned bool
}

// Server is a concurrency-safe, bounded UDP server supporting both raw datagrams and
// structured/routed request-response workflows.
type Server struct {
	cfg     ServerConfig
	router  *Router
	metrics *MetricsCollector
	pacer   *OutboundPacer
	bufPool sync.Pool

	mu           sync.Mutex
	conns        map[net.PacketConn]managedConn
	primaryAddr  net.Addr
	shuttingDown atomic.Bool
	wg           sync.WaitGroup

	cancelMu        sync.Mutex
	inFlightCancels map[string]context.CancelFunc

	preDispatchHook   func(ctx context.Context, pc net.PacketConn, remoteAddr net.Addr, packet []byte) (bool, error)
	preDispatchHookEx func(ctx context.Context, pc net.PacketConn, remoteAddr net.Addr, packet []byte, truncated bool) (bool, error)
}

// SetPreDispatchHook registers an optional custom datagram interceptor invoked before standard
// Envelope/Router classification. If it returns handled == true, standard routing is skipped.
func (s *Server) SetPreDispatchHook(fn func(ctx context.Context, pc net.PacketConn, remoteAddr net.Addr, packet []byte) (bool, error)) {
	s.mu.Lock()
	s.preDispatchHook = fn
	s.mu.Unlock()
}

// SetPreDispatchHookWithMeta registers an optional custom datagram interceptor that also receives
// whether the incoming datagram was truncated (MSG_TRUNC or > MaxPacketBytes when AllowTruncated is true).
func (s *Server) SetPreDispatchHookWithMeta(fn func(ctx context.Context, pc net.PacketConn, remoteAddr net.Addr, packet []byte, truncated bool) (bool, error)) {
	s.mu.Lock()
	s.preDispatchHookEx = fn
	s.mu.Unlock()
}

// SetRawHandler configures a raw datagram handler that receives every incoming datagram directly.
func (s *Server) SetRawHandler(fn RawHandlerFunc) {
	s.mu.Lock()
	s.cfg.RawHandler = fn
	s.mu.Unlock()
}

// NewServer validates cfg and constructs a new UDP Server without opening any sockets or starting goroutines.
func NewServer(cfg ServerConfig) (*Server, error) {
	def := DefaultServerConfig()
	if cfg.Network == "" {
		cfg.Network = def.Network
	}
	switch cfg.Network {
	case "udp", "udp4", "udp6":
	default:
		return nil, fmt.Errorf("rawudp: unsupported network %q (must be udp, udp4, or udp6)", cfg.Network)
	}
	if cfg.MaxPacketBytes <= 0 {
		cfg.MaxPacketBytes = def.MaxPacketBytes
	}
	if cfg.MaxPacketBytes > MaxUDPPayloadSize {
		return nil, fmt.Errorf("%w: MaxPacketBytes %d exceeds %d", ErrPacketTooLarge, cfg.MaxPacketBytes, MaxUDPPayloadSize)
	}
	if cfg.MaxResponseBytes <= 0 {
		cfg.MaxResponseBytes = def.MaxResponseBytes
	}
	if cfg.MaxAmplificationFactor < 0 {
		cfg.MaxAmplificationFactor = 0
	}
	if cfg.MaxInFlight <= 0 {
		cfg.MaxInFlight = def.MaxInFlight
	}
	if cfg.HandlerTimeout <= 0 {
		cfg.HandlerTimeout = def.HandlerTimeout
	}
	if cfg.WriteTimeout <= 0 {
		cfg.WriteTimeout = def.WriteTimeout
	}
	if cfg.Classifier == nil {
		cfg.Classifier = HybridClassifier{}
	}

	// Allocate +1 sentinel byte so ReadFrom/ReadMsgUDP can detect datagrams exceeding MaxPacketBytes.
	// On Windows Winsock2, WSARecvMsg/WSARecvFrom fails with WSAEMSGSIZE (discarding n and peer addr)
	// whenever the socket buffer is smaller than the incoming datagram, so pool 64 KiB buffers on Windows.
	readBufCap := cfg.MaxPacketBytes + 1
	if runtime.GOOS == "windows" && readBufCap < 65536 {
		readBufCap = 65536
	}
	if readBufCap > 65536 {
		readBufCap = 65536
	}

	s := &Server{
		cfg:             cfg,
		router:          NewRouter(),
		metrics:         NewMetricsCollector(),
		pacer:           NewOutboundPacer(cfg.OutboundRateLimit, cfg.OutboundBurst),
		conns:           make(map[net.PacketConn]managedConn),
		inFlightCancels: make(map[string]context.CancelFunc),
	}
	s.bufPool.New = func() any {
		b := make([]byte, readBufCap)
		return &b
	}
	return s, nil
}

// Router returns the Server's datagram Router.
func (s *Server) Router() *Router {
	return s.router
}

// Metrics returns the Server's operational MetricsCollector.
func (s *Server) Metrics() *MetricsCollector {
	return s.metrics
}

// Addr returns the local bound net.Addr of the primary listener (or nil if not yet listening).
func (s *Server) Addr() net.Addr {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.primaryAddr
}

// Listen binds a local UDP socket according to ServerConfig and configures socket buffers.
func (s *Server) Listen() (net.PacketConn, error) {
	if s.shuttingDown.Load() {
		return nil, ErrServerClosed
	}
	addrStr := s.cfg.Addr
	if addrStr == "" {
		addrStr = "127.0.0.1:0"
	}
	uaddr, err := net.ResolveUDPAddr(s.cfg.Network, addrStr)
	if err != nil {
		return nil, err
	}
	uc, err := net.ListenUDP(s.cfg.Network, uaddr)
	if err != nil {
		return nil, err
	}
	if s.cfg.ReadBufferBytes > 0 {
		if err := uc.SetReadBuffer(s.cfg.ReadBufferBytes); err != nil {
			_ = uc.Close()
			return nil, fmt.Errorf("rawudp: SetReadBuffer(%d): %w", s.cfg.ReadBufferBytes, err)
		}
	}
	if s.cfg.WriteBufferBytes > 0 {
		if err := uc.SetWriteBuffer(s.cfg.WriteBufferBytes); err != nil {
			_ = uc.Close()
			return nil, fmt.Errorf("rawudp: SetWriteBuffer(%d): %w", s.cfg.WriteBufferBytes, err)
		}
	}

	s.mu.Lock()
	if s.shuttingDown.Load() {
		s.mu.Unlock()
		_ = uc.Close()
		return nil, ErrServerClosed
	}
	s.conns[uc] = managedConn{pc: uc, owned: true}
	if s.primaryAddr == nil {
		s.primaryAddr = uc.LocalAddr()
	}
	s.mu.Unlock()
	return uc, nil
}

// ListenAndServe binds the configured UDP address and serves incoming datagrams until ctx is cancelled or Shutdown is called.
func (s *Server) ListenAndServe(ctx context.Context) error {
	pc, err := s.Listen()
	if err != nil {
		return err
	}
	return s.ServePacketConn(ctx, pc, true)
}

// ServePacketConn serves datagrams from a caller-provided or Server-created net.PacketConn.
//
// Ownership rule: When ownConn is true, Shutdown (or ctx cancellation) closes pc.
// When ownConn is false, the caller retains ownership of pc; Shutdown wakes the read loop
// using SetReadDeadline without closing pc.
func (s *Server) ServePacketConn(ctx context.Context, pc net.PacketConn, ownConn bool) error {
	if pc == nil {
		return errors.New("rawudp: nil net.PacketConn")
	}
	s.mu.Lock()
	if s.shuttingDown.Load() {
		s.mu.Unlock()
		if ownConn {
			_ = pc.Close()
		}
		return ErrServerClosed
	}
	s.conns[pc] = managedConn{pc: pc, owned: ownConn}
	if s.primaryAddr == nil {
		s.primaryAddr = pc.LocalAddr()
	}
	s.mu.Unlock()

	s.router.Freeze()
	s.emitEvent(Event{
		Type:       EventServerStarted,
		RemoteAddr: addrString(pc.LocalAddr()),
	})

	var connWG sync.WaitGroup
	stopDone := make(chan struct{})
	var watchWG sync.WaitGroup
	watchWG.Add(1)
	go func() {
		defer watchWG.Done()
		select {
		case <-ctx.Done():
			_ = pc.SetReadDeadline(time.Now())
		case <-stopDone:
		}
	}()

	defer func() {
		close(stopDone)
		watchWG.Wait()
		connWG.Wait()
		s.mu.Lock()
		delete(s.conns, pc)
		s.mu.Unlock()
		if ownConn {
			_ = pc.Close()
		} else {
			_ = pc.SetReadDeadline(time.Time{})
		}
		s.emitEvent(Event{
			Type:       EventServerStopped,
			RemoteAddr: addrString(pc.LocalAddr()),
		})
	}()

	if !ownConn {
		_ = pc.SetReadDeadline(time.Time{})
	}

	var sem chan struct{}
	if s.cfg.MaxInFlight > 1 {
		sem = make(chan struct{}, s.cfg.MaxInFlight)
	}

	udpConn, isUDPConn := pc.(*net.UDPConn)
	if isUDPConn && !ownConn {
		if s.cfg.ReadBufferBytes > 0 {
			_ = udpConn.SetReadBuffer(s.cfg.ReadBufferBytes)
		}
		if s.cfg.WriteBufferBytes > 0 {
			_ = udpConn.SetWriteBuffer(s.cfg.WriteBufferBytes)
		}
	}

	for {
		if s.shuttingDown.Load() || ctx.Err() != nil {
			return nil
		}

		bufPtr := s.bufPool.Get().(*[]byte)
		buf := *bufPtr

		var (
			n       int
			flags   int
			addr    net.Addr
			readErr error
		)

		if isUDPConn {
			var uaddr *net.UDPAddr
			n, _, flags, uaddr, readErr = udpConn.ReadMsgUDP(buf, nil)
			if uaddr != nil {
				addr = uaddr
			}
		} else {
			n, addr, readErr = pc.ReadFrom(buf)
		}

		if readErr != nil {
			s.bufPool.Put(bufPtr)
			if s.shuttingDown.Load() || ctx.Err() != nil || errors.Is(readErr, net.ErrClosed) {
				return nil
			}
			if truncErr, resetErr := classifyWindowsUDPRecvError(readErr); truncErr || resetErr {
				if truncErr {
					s.metrics.PacketsReceived.Add(1)
					s.metrics.TruncatedDropped.Add(1)
					s.emitEvent(Event{
						Type:       EventPacketTruncated,
						RemoteAddr: addrString(addr),
						Error:      ErrPacketTruncated,
					})
				}
				continue
			}
			var ne net.Error
			if errors.As(readErr, &ne) && ne.Timeout() {
				continue
			}
			return readErr
		}

		s.metrics.PacketsReceived.Add(1)
		s.metrics.BytesReceived.Add(uint64(n))

		if n == 0 && !s.cfg.AllowEmptyPackets {
			s.metrics.EmptyDropped.Add(1)
			s.bufPool.Put(bufPtr)
			continue
		}

		if s.cfg.SourceFilter != nil && !s.cfg.SourceFilter(addr) {
			s.metrics.SourceFiltered.Add(1)
			s.bufPool.Put(bufPtr)
			continue
		}

		// Detect socket-level truncation (MSG_TRUNC) or application-level oversized payload (> MaxPacketBytes).
		isMsgTrunc := (flags & socketMsgTrunc) != 0
		isOversized := n > s.cfg.MaxPacketBytes
		truncated := false
		s.mu.Lock()
		hasPreHookEx := s.preDispatchHookEx != nil
		s.mu.Unlock()
		if isMsgTrunc || isOversized {
			if !s.cfg.AllowTruncated && !hasPreHookEx {
				if isMsgTrunc {
					s.metrics.TruncatedDropped.Add(1)
					s.emitEvent(Event{
						Type:       EventPacketTruncated,
						RemoteAddr: addrString(addr),
						Bytes:      n,
						Error:      ErrPacketTruncated,
					})
				} else {
					s.metrics.OversizedDropped.Add(1)
					s.emitEvent(Event{
						Type:       EventPacketOversized,
						RemoteAddr: addrString(addr),
						Bytes:      n,
						Error:      ErrPacketTooLarge,
					})
				}
				s.bufPool.Put(bufPtr)
				continue
			}
			truncated = true
			if !hasPreHookEx && n > s.cfg.MaxPacketBytes {
				n = s.cfg.MaxPacketBytes
			}
		}

		rawSlice := buf[:n]

		// Early pre-slot per-IP rate limiting BEFORE worker slot acquisition, goroutine spawning, or decompression.
		if s.cfg.PreSlotRateLimiter != nil && !s.cfg.PreSlotRateLimiter.Allow(addr) {
			s.metrics.RateLimitedDropped.Add(1)
			s.metrics.PreSlotDropped.Add(1)
			s.emitEvent(Event{
				Type:       EventRateLimited,
				RemoteAddr: addrString(addr),
				Bytes:      n,
				Error:      errors.New("pre-slot per-IP rate limit exceeded"),
			})
			s.bufPool.Put(bufPtr)
			continue
		}

		// Early pre-slot stateless source-address cookie verification BEFORE worker slot acquisition,
		// goroutine spawning, or flate decompression.
		preVerified := false
		if cp := s.cfg.PreSlotCookieProtector; cp != nil {
			if s.cfg.PeerTable != nil && addr != nil && s.cfg.PeerTable.IsVerified(addr.String()) {
				preVerified = true
			} else if !IsEnvelopePacket(rawSlice) {
				s.metrics.PreSlotDropped.Add(1)
				s.bufPool.Put(bufPtr)
				continue
			} else {
				msgType, _, reqID, route, cookie, inspErr := InspectEnvelopeHeaderAndCookie(rawSlice, s.cfg.MaxPacketBytes)
				if inspErr != nil {
					s.metrics.MalformedDropped.Add(1)
					s.metrics.PreSlotDropped.Add(1)
					s.bufPool.Put(bufPtr)
					continue
				}
				if cookie != "" && cp.Verify(addr, cookie) {
					preVerified = true
					if s.cfg.PeerTable != nil && addr != nil {
						s.cfg.PeerTable.MarkVerified(addr.String())
					}
					s.metrics.CookieChallengesVerified.Add(1)
					s.emitEvent(Event{
						Type:       EventCookieVerified,
						RemoteAddr: addrString(addr),
						Route:      route,
						RequestID:  reqID,
					})
				} else {
					s.metrics.PreSlotDropped.Add(1)
					s.metrics.CookieChallengesIssued.Add(1)
					s.emitEvent(Event{
						Type:       EventCookieChallenged,
						RemoteAddr: addrString(addr),
						Route:      route,
						RequestID:  reqID,
						Error:      ErrCookieRequired,
					})
					if (msgType == MsgRequest || msgType == MsgPing) && (s.pacer == nil || s.pacer.TryAllow()) {
						chEnv := &Envelope{
							Version:    EnvelopeVersion1,
							Type:       MsgError,
							StatusCode: ErrCodeCookieRequired,
							RequestID:  reqID,
							Route:      route,
							Metadata: map[string]string{
								"_cookie_challenge": cp.Issue(addr),
							},
							Payload: []byte("source address verification cookie required"),
						}
						if s.cfg.Protector != nil {
							_ = s.cfg.Protector.Protect(chEnv)
						}
						if chWire, encErr := EncodeEnvelope(chEnv); encErr == nil {
							if s.cfg.WriteTimeout > 0 {
								_ = pc.SetWriteDeadline(time.Now().Add(s.cfg.WriteTimeout))
							}
							if nw, wErr := pc.WriteTo(chWire, addr); wErr == nil {
								s.metrics.PacketsSent.Add(1)
								s.metrics.BytesSent.Add(uint64(nw))
							}
						}
					}
					s.bufPool.Put(bufPtr)
					continue
				}
			}
		}

		// Fast-path inline handling for cooperative MsgCancel frames on the read loop
		// without flate decompression so cancellations work even when all MaxInFlight worker slots are busy!
		if IsEnvelopePacket(rawSlice) && MsgType(rawSlice[3]) == MsgCancel {
			if _, _, reqID, _, _, err := InspectEnvelopeHeaderAndCookie(rawSlice, s.cfg.MaxPacketBytes); err == nil {
				s.cancelInFlightRequest(addr, reqID)
			}
			s.bufPool.Put(bufPtr)
			continue
		}

		if sem == nil {
			s.wg.Add(1)
			s.metrics.ActiveInFlight.Add(1)
			s.dispatchDatagram(ctx, pc, rawSlice, addr, truncated, preVerified)
			s.metrics.ActiveInFlight.Add(-1)
			s.wg.Done()
			s.bufPool.Put(bufPtr)
			continue
		}

		// Multi-worker bounded concurrency dispatch.
		switch s.cfg.OverloadPolicy {
		case OverloadBlock:
			select {
			case sem <- struct{}{}:
				s.spawnWorker(ctx, pc, &connWG, bufPtr, n, addr, truncated, preVerified, sem)
			case <-ctx.Done():
				s.bufPool.Put(bufPtr)
				return nil
			}
		case OverloadReject:
			select {
			case sem <- struct{}{}:
				s.spawnWorker(ctx, pc, &connWG, bufPtr, n, addr, truncated, preVerified, sem)
			default:
				s.metrics.OverloadDropped.Add(1)
				s.emitEvent(Event{
					Type:       EventOverloadDropped,
					RemoteAddr: addrString(addr),
					Bytes:      n,
					Error:      ErrTooManyInFlight,
				})
				if IsEnvelopePacket(rawSlice) && n >= EnvelopeHeaderBytes {
					reqID := binary.BigEndian.Uint64(rawSlice[8:16])
					errWire, encErr := EncodeEnvelope(&Envelope{
						Version:    EnvelopeVersion1,
						Type:       MsgError,
						StatusCode: ErrCodeServerOverloaded,
						RequestID:  reqID,
						Payload:    []byte("server in-flight concurrency limit reached"),
					})
					if encErr == nil && len(errWire) <= len(rawSlice)*max(s.cfg.MaxAmplificationFactor, 1) {
						_, _ = pc.WriteTo(errWire, addr)
					}
				}
				s.bufPool.Put(bufPtr)
			}
		default: // OverloadDrop
			select {
			case sem <- struct{}{}:
				s.spawnWorker(ctx, pc, &connWG, bufPtr, n, addr, truncated, preVerified, sem)
			default:
				s.metrics.OverloadDropped.Add(1)
				s.emitEvent(Event{
					Type:       EventOverloadDropped,
					RemoteAddr: addrString(addr),
					Bytes:      n,
					Error:      ErrTooManyInFlight,
				})
				s.bufPool.Put(bufPtr)
			}
		}
	}
}

func (s *Server) spawnWorker(ctx context.Context, pc net.PacketConn, connWG *sync.WaitGroup, bufPtr *[]byte, n int, addr net.Addr, truncated bool, preVerified bool, sem chan struct{}) {
	s.wg.Add(1)
	if connWG != nil {
		connWG.Add(1)
	}
	s.metrics.ActiveInFlight.Add(1)
	go func(bp *[]byte, size int, peer net.Addr, trunc bool, verified bool) {
		defer func() {
			s.bufPool.Put(bp)
			<-sem
			s.metrics.ActiveInFlight.Add(-1)
			if connWG != nil {
				connWG.Done()
			}
			s.wg.Done()
		}()
		s.dispatchDatagram(ctx, pc, (*bp)[:size], peer, trunc, verified)
	}(bufPtr, n, addr, truncated, preVerified)
}

func (s *Server) registerInFlightCancel(addr net.Addr, reqID uint64, cancel context.CancelFunc) string {
	if reqID == 0 {
		return ""
	}
	key := fmt.Sprintf("%s#%d", extractPeerIP(addr), reqID)
	s.cancelMu.Lock()
	s.inFlightCancels[key] = cancel
	s.cancelMu.Unlock()
	return key
}

func (s *Server) unregisterInFlightCancel(key string) {
	if key == "" {
		return
	}
	s.cancelMu.Lock()
	delete(s.inFlightCancels, key)
	s.cancelMu.Unlock()
}

func (s *Server) cancelInFlightRequest(addr net.Addr, reqID uint64) {
	if reqID == 0 {
		return
	}
	key := fmt.Sprintf("%s#%d", extractPeerIP(addr), reqID)
	s.cancelMu.Lock()
	cancel, ok := s.inFlightCancels[key]
	if ok {
		delete(s.inFlightCancels, key)
	}
	s.cancelMu.Unlock()
	if ok && cancel != nil {
		s.metrics.RemoteCancelsReceived.Add(1)
		cancel()
		s.emitEvent(Event{
			Type:       EventRequestCancelled,
			RemoteAddr: addrString(addr),
			RequestID:  reqID,
		})
	}
}

func (s *Server) dispatchDatagram(parentCtx context.Context, pc net.PacketConn, raw []byte, addr net.Addr, truncated bool, preVerified bool) {
	start := time.Now()
	defer func() {
		s.metrics.RecordLatency(time.Since(start))
	}()

	if s.cfg.ValidationHook != nil {
		if err := s.cfg.ValidationHook(raw, addr); err != nil {
			s.metrics.MalformedDropped.Add(1)
			return
		}
	}

	dCtx, cancel := context.WithTimeout(parentCtx, s.cfg.HandlerTimeout)
	defer cancel()

	c := &Context{
		ctx:          dCtx,
		Server:       s,
		PacketConn:   pc,
		RemoteAddr:   addr,
		RawPacket:    raw,
		Payload:      raw,
		Truncated:    truncated,
		peerVerified: preVerified,
	}

	defer func() {
		if rec := recover(); rec != nil {
			s.metrics.PanicsRecovered.Add(1)
			s.emitEvent(Event{
				Type:       EventPanicRecovered,
				RemoteAddr: addrString(addr),
				Route:      c.Route,
				Error:      fmt.Errorf("panic: %v", rec),
			})
		}
	}()

	// Raw datagram mode bypasses classification and routing.
	s.mu.Lock()
	preHookEx := s.preDispatchHookEx
	preHook := s.preDispatchHook
	rawH := s.cfg.RawHandler
	s.mu.Unlock()

	if preHookEx != nil {
		handled, err := preHookEx(dCtx, pc, addr, raw, truncated)
		if handled {
			if err != nil && s.cfg.ErrorHandler != nil {
				s.cfg.ErrorHandler(c, err)
			}
			return
		}
		if truncated && !s.cfg.AllowTruncated {
			if len(raw) > s.cfg.MaxPacketBytes {
				s.metrics.OversizedDropped.Add(1)
				s.emitEvent(Event{
					Type:       EventPacketOversized,
					RemoteAddr: addrString(addr),
					Bytes:      len(raw),
					Error:      ErrPacketTooLarge,
				})
			} else {
				s.metrics.TruncatedDropped.Add(1)
				s.emitEvent(Event{
					Type:       EventPacketTruncated,
					RemoteAddr: addrString(addr),
					Bytes:      len(raw),
					Error:      ErrPacketTruncated,
				})
			}
			return
		}
		if truncated && len(raw) > s.cfg.MaxPacketBytes {
			raw = raw[:s.cfg.MaxPacketBytes]
			c.RawPacket = raw
			c.Payload = raw
		}
	} else if preHook != nil {
		handled, err := preHook(dCtx, pc, addr, raw)
		if handled {
			if err != nil && s.cfg.ErrorHandler != nil {
				s.cfg.ErrorHandler(c, err)
			}
			return
		}
	}

	if rawH != nil {
		s.metrics.RawPacketsHandled.Add(1)
		if err := rawH(c); err != nil && s.cfg.ErrorHandler != nil {
			s.cfg.ErrorHandler(c, err)
		}
		return
	}

	route, payload, env, err := s.cfg.Classifier.Classify(raw, addr, s.cfg.MaxPacketBytes)
	if err != nil {
		s.metrics.MalformedDropped.Add(1)
		if s.cfg.ErrorHandler != nil {
			s.cfg.ErrorHandler(c, err)
		}
		return
	}

	c.Route = route
	c.Payload = payload
	c.Envelope = env

	if env != nil {
		// Verify server-level PacketProtector if configured and packet has not been verified by route middleware yet.
		if s.cfg.Protector != nil {
			if err := s.cfg.Protector.VerifyAndUnprotect(env); err != nil {
				if errors.Is(err, ErrReplayDetected) {
					s.metrics.ReplaysRejected.Add(1)
					s.emitEvent(Event{
						Type:       EventReplayRejected,
						RemoteAddr: addrString(addr),
						Route:      route,
						RequestID:  env.RequestID,
						Error:      err,
					})
				} else {
					s.metrics.AuthFailures.Add(1)
					s.emitEvent(Event{
						Type:       EventAuthFailed,
						RemoteAddr: addrString(addr),
						Route:      route,
						RequestID:  env.RequestID,
						Error:      err,
					})
				}
				return
			}
			c.Payload = env.Payload
			c.MarkPeerVerified()
		}

		// Built-in MsgPing -> MsgPong handling.
		if env.Type == MsgPing {
			_ = c.ReplyEnvelope(&Envelope{
				Version:    EnvelopeVersion1,
				Type:       MsgPong,
				StatusCode: StatusOK,
				RequestID:  env.RequestID,
				Route:      env.Route,
				Payload:    env.Payload,
			})
			return
		}

		// Emit automatic protocol receipt MsgAck when FlagAckRequired is set on MsgDatagram or MsgRequest.
		if env.Flags&FlagAckRequired != 0 {
			_ = c.SendAck()
		}

		if env.RequestID != 0 {
			cancelKey := s.registerInFlightCancel(addr, env.RequestID, cancel)
			defer s.unregisterInFlightCancel(cancelKey)
		}
	}

	// If Envelope is a MsgFragment, allow Router middleware (such as FragmentAssemblerMiddleware) to run on the target route.
	handler, params, ok := s.router.Match(c.Route)
	if !ok {
		if env != nil && env.Type == MsgRequest {
			_ = c.ReplyError(ErrCodeNotFound, "route not found: "+c.Route)
		}
		if s.cfg.ErrorHandler != nil {
			s.cfg.ErrorHandler(c, ErrRouteNotFound)
		}
		return
	}

	c.Params = params
	s.metrics.PacketsRouted.Add(1)
	s.emitEvent(Event{
		Type:       EventPacketRouted,
		RemoteAddr: addrString(addr),
		Route:      c.Route,
		Bytes:      len(raw),
	})

	if err := handler(c); err != nil && s.cfg.ErrorHandler != nil {
		s.cfg.ErrorHandler(c, err)
	}
}

// Shutdown stops admitting new datagrams, wakes all active listeners, waits for in-flight
// handlers to complete up to ctx.Done(), and cancels any remaining in-flight handler contexts.
func (s *Server) Shutdown(ctx context.Context) error {
	s.shuttingDown.Store(true)

	s.mu.Lock()
	ownedConns := make([]net.PacketConn, 0, len(s.conns))
	for _, mc := range s.conns {
		if mc.owned {
			ownedConns = append(ownedConns, mc.pc)
		}
		_ = mc.pc.SetReadDeadline(time.Now())
	}
	s.mu.Unlock()

	closeOwned := func() {
		for _, pc := range ownedConns {
			_ = pc.Close()
		}
	}

	done := make(chan struct{})
	go func() {
		s.wg.Wait()
		close(done)
	}()

	select {
	case <-done:
		closeOwned()
		return nil
	case <-ctx.Done():
		// Cancel any remaining in-flight handlers that have not completed before the shutdown deadline.
		s.cancelMu.Lock()
		for k, cancel := range s.inFlightCancels {
			if cancel != nil {
				cancel()
			}
			delete(s.inFlightCancels, k)
		}
		s.cancelMu.Unlock()
		closeOwned()
		return ctx.Err()
	}
}

func (s *Server) emitEvent(ev Event) {
	if s.cfg.EventHook != nil {
		defer func() { _ = recover() }()
		s.cfg.EventHook(ev)
	}
}
