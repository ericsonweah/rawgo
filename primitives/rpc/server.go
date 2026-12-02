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
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// ServerState represents the lifecycle state of a RawGo-RPC Server.
type ServerState string

const (
	ServerStateCreated  ServerState = "created"
	ServerStateRunning  ServerState = "running"
	ServerStateDraining ServerState = "draining"
	ServerStateClosed   ServerState = "closed"
)

// ServerConfig configures a RawGo-RPC Server.
type ServerConfig struct {
	Network                     string
	Addr                        string
	HTTPBasePath                string
	EnableHTTPIntrospection     bool
	Limits                      Limits
	TLSConfig                   *tls.Config
	ProductionMode              bool
	AllowInsecurePlaintext      bool
	LeaveListenerOpenOnShutdown bool
	ExposeInternalErrors        bool
	TrustPeerWallClock          bool
	WriteEarlyCancelResponse    bool
	IgnoredCancelGracePeriod    time.Duration
	Registry                    *Registry
	Codecs                      *CodecRegistry
	Authenticator               Authenticator
	Authorizer                  Authorizer
	OriginPolicy                OriginPolicy
	Idempotency                 IdempotencyStore
	Interceptors                []UnaryServerInterceptor
	Hooks                       Hooks
	Metrics                     *MetricsCollector
}

// DefaultServerConfig returns a production-ready ServerConfig with safe defaults.
func DefaultServerConfig() ServerConfig {
	return ServerConfig{
		Network:                  "tcp",
		Addr:                     "127.0.0.1:0",
		HTTPBasePath:             "/rpc",
		Limits:                   DefaultLimits(),
		AllowInsecurePlaintext:   true,
		WriteEarlyCancelResponse: true,
		IgnoredCancelGracePeriod: 50 * time.Millisecond,
	}
}

// Server is a concurrent, resource-bounded RawGo-RPC server supporting both the
// RawGo-RPC v1 multiplexed binary protocol and standard net/http Handler integration.
type Server struct {
	cfg         ServerConfig
	limits      Limits
	registry    *Registry
	codecs      *CodecRegistry
	idempotency IdempotencyStore
	chain       UnaryServerInterceptor
	metrics     *MetricsCollector
	state       atomic.Value // ServerState

	// Global handler concurrency & admission queue semaphores
	execSem      chan struct{}
	queueSem     chan struct{}
	handshakeSem chan struct{}

	lifecycleMu  sync.Mutex
	listener     net.Listener
	ownsListener bool
	acceptWg     sync.WaitGroup
	connsMu      sync.Mutex
	activeConns  map[*serverConn]struct{}
	connsByIP    map[string]int
	inFlightWg   sync.WaitGroup
	corrPrefix   string
	corrSeq      atomic.Uint64
}

type serverConn struct {
	server       *Server
	rawConn      net.Conn
	peerAddr     string
	peerIP       string
	verifiedPeer *VerifiedPeerIdentity

	writeMu     sync.Mutex
	queuedBytes atomic.Int64
	tainted     atomic.Bool
	closed      atomic.Bool
	ready       atomic.Bool
	maxCallID   atomic.Uint64
	activeSem   chan struct{}

	inFlightMu sync.Mutex
	inFlight   map[uint64]context.CancelFunc
}

func (sc *serverConn) registerCallCancel(callID uint64, cancel context.CancelFunc) bool {
	sc.inFlightMu.Lock()
	defer sc.inFlightMu.Unlock()
	if sc.closed.Load() {
		return false
	}
	sc.inFlight[callID] = cancel
	for {
		cur := sc.maxCallID.Load()
		if callID <= cur || sc.maxCallID.CompareAndSwap(cur, callID) {
			break
		}
	}
	return true
}

func (sc *serverConn) unregisterCallCancel(callID uint64) {
	sc.inFlightMu.Lock()
	delete(sc.inFlight, callID)
	sc.inFlightMu.Unlock()
}

func (sc *serverConn) cancelCall(callID uint64) bool {
	sc.inFlightMu.Lock()
	cancel, ok := sc.inFlight[callID]
	sc.inFlightMu.Unlock()
	if ok && cancel != nil {
		cancel()
		return true
	}
	return false
}

func (sc *serverConn) cancelAllCalls() {
	sc.inFlightMu.Lock()
	cancels := make([]context.CancelFunc, 0, len(sc.inFlight))
	for _, fn := range sc.inFlight {
		if fn != nil {
			cancels = append(cancels, fn)
		}
	}
	sc.inFlight = make(map[uint64]context.CancelFunc)
	sc.inFlightMu.Unlock()
	for _, fn := range cancels {
		fn()
	}
}

func (sc *serverConn) sendFrame(f WireFrame) error {
	if sc.tainted.Load() || sc.closed.Load() {
		return ErrServerClosed
	}
	raw, pooledPtr, err := encodeWireFramePooled(f, sc.server.limits, sc.server.limits.MaxResponseBytes)
	if err != nil {
		// If encoding response failed (e.g., response exceeded MaxResponseBytes), send a compact error frame instead.
		var re *RPCError
		if !errors.As(err, &re) {
			re = &RPCError{Code: CodeInternal, Message: err.Error()}
		}
		errEnv := re.ToWireEnvelope()
		errBytes, _ := json.Marshal(errEnv)
		fallback := WireFrame{
			WireVersion: WireVersion1,
			FrameType:   FrameResponse,
			Flags:       FlagError,
			CodecID:     CodecIDJSON,
			StatusCode:  re.Code,
			CallID:      f.CallID,
			Payload:     errBytes,
		}
		raw, pooledPtr, err = encodeWireFramePooled(fallback, sc.server.limits, sc.server.limits.MaxResponseBytes)
		if err != nil {
			return err
		}
	}
	defer releaseWireFrameBuf(pooledPtr)

	frameLen := int64(len(raw))
	if sc.queuedBytes.Add(frameLen) > int64(sc.server.limits.MaxQueuedWriteBytes) {
		sc.queuedBytes.Add(-frameLen)
		return &RPCError{
			Code:    CodeResourceExhausted,
			Message: "connection outbound write queue full",
			Cause:   ErrResourceExhausted,
		}
	}
	defer sc.queuedBytes.Add(-frameLen)

	sc.writeMu.Lock()
	defer sc.writeMu.Unlock()
	if sc.tainted.Load() || sc.closed.Load() {
		return ErrServerClosed
	}
	if sc.server.limits.WriteTimeout > 0 {
		_ = sc.rawConn.SetWriteDeadline(time.Now().Add(sc.server.limits.WriteTimeout))
	}
	n, werr := sc.rawConn.Write(raw)
	if werr != nil || n != len(raw) {
		// Taint connection immediately on partial or failed write so framing cannot desynchronize.
		sc.tainted.Store(true)
		sc.server.metrics.corruptedConnsEvicted.Add(1)
		_ = sc.closeConn()
		if werr != nil {
			return werr
		}
		return io.ErrShortWrite
	}
	return nil
}

func (sc *serverConn) closeConn() error {
	if !sc.closed.CompareAndSwap(false, true) {
		return nil
	}
	sc.cancelAllCalls()
	sc.writeMu.Lock()
	rc := sc.rawConn
	sc.writeMu.Unlock()
	return rc.Close()
}

// NewServer constructs a new RawGo-RPC Server without starting any network listeners or goroutines.
func NewServer(cfg ServerConfig) (*Server, error) {
	if cfg.ProductionMode && !cfg.AllowInsecurePlaintext && cfg.TLSConfig == nil {
		return nil, ErrInsecureTransportDisallowed
	}
	lim := cfg.Limits.normalized()
	if strings.TrimSpace(cfg.Network) == "" {
		cfg.Network = "tcp"
	}
	if strings.TrimSpace(cfg.Addr) == "" {
		cfg.Addr = "127.0.0.1:0"
	}
	basePath := strings.TrimSpace(cfg.HTTPBasePath)
	if basePath == "" {
		basePath = "/rpc"
	}
	if !strings.HasPrefix(basePath, "/") {
		basePath = "/" + basePath
	}
	cfg.HTTPBasePath = strings.TrimRight(basePath, "/")
	if cfg.HTTPBasePath == "" {
		cfg.HTTPBasePath = "/rpc"
	}
	if cfg.IgnoredCancelGracePeriod <= 0 {
		cfg.IgnoredCancelGracePeriod = 50 * time.Millisecond
	}

	reg := cfg.Registry
	if reg == nil {
		reg = NewRegistry()
	}
	codecs := cfg.Codecs
	if codecs == nil {
		codecs = NewCodecRegistry()
	}
	idem := cfg.Idempotency
	if idem == nil {
		idem = NewMemoryIdempotencyStore(DefaultIdempotencyConfig())
	}
	metrics := cfg.Metrics
	if metrics == nil {
		metrics = NewMetricsCollector(256)
	}

	var queueSem chan struct{}
	if lim.MaxAdmissionQueue > 0 {
		queueSem = make(chan struct{}, lim.MaxAdmissionQueue)
	}

	var prefixBytes [6]byte
	_, _ = rand.Read(prefixBytes[:])

	srv := &Server{
		cfg:          cfg,
		limits:       lim,
		registry:     reg,
		codecs:       codecs,
		idempotency:  idem,
		chain:        ChainUnaryServerInterceptors(cfg.Interceptors...),
		metrics:      metrics,
		execSem:      make(chan struct{}, lim.MaxConcurrentCalls),
		queueSem:     queueSem,
		handshakeSem: make(chan struct{}, lim.MaxPendingHandshakes),
		activeConns:  make(map[*serverConn]struct{}),
		connsByIP:    make(map[string]int),
		corrPrefix:   hex.EncodeToString(prefixBytes[:]) + "-",
	}
	srv.state.Store(ServerStateCreated)
	return srv, nil
}

// Registry returns the Server's method Registry.
func (s *Server) Registry() *Registry { return s.registry }

// Codecs returns the Server's CodecRegistry.
func (s *Server) Codecs() *CodecRegistry { return s.codecs }

// Metrics returns the Server's MetricsCollector.
func (s *Server) Metrics() *MetricsCollector { return s.metrics }

// State returns the current ServerState.
func (s *Server) State() ServerState {
	if v := s.state.Load(); v != nil {
		return v.(ServerState)
	}
	return ServerStateCreated
}

// Addr returns the bound network address if the server is listening, or "" otherwise.
func (s *Server) Addr() string {
	s.lifecycleMu.Lock()
	defer s.lifecycleMu.Unlock()
	if s.listener == nil {
		return ""
	}
	return s.listener.Addr().String()
}

// RegisterMethod registers a strongly-typed RPC method directly on s.Registry().
func RegisterServerMethod[Req any, Resp any](s *Server, spec MethodSpec, handler TypedHandler[Req, Resp]) error {
	if s == nil {
		return fmt.Errorf("%w: nil Server", ErrInvalidRegistration)
	}
	return RegisterMethod(s.registry, spec, handler)
}

// ListenAndServe binds a listener on s.cfg.Addr (or addrOverride if non-empty) and serves
// binary multiplexed RPC connections until ctx is canceled or Shutdown is called.
func (s *Server) ListenAndServe(ctx context.Context, addrOverride ...string) error {
	if s.cfg.ProductionMode && !s.cfg.AllowInsecurePlaintext && s.cfg.TLSConfig == nil {
		return ErrInsecureTransportDisallowed
	}
	addr := s.cfg.Addr
	if len(addrOverride) > 0 && strings.TrimSpace(addrOverride[0]) != "" {
		addr = strings.TrimSpace(addrOverride[0])
	}
	ln, err := net.Listen(s.cfg.Network, addr)
	if err != nil {
		return err
	}
	return s.serveWithOwnership(ctx, ln, true)
}

// Serve accepts incoming binary RPC connections on a caller-supplied net.Listener.
// By default, Shutdown closes ln unless ServerConfig.LeaveListenerOpenOnShutdown is true.
func (s *Server) Serve(ctx context.Context, ln net.Listener) error {
	if ln == nil {
		return errors.New("rpc: cannot Serve on nil net.Listener")
	}
	if s.cfg.ProductionMode && !s.cfg.AllowInsecurePlaintext && s.cfg.TLSConfig == nil {
		return ErrInsecureTransportDisallowed
	}
	return s.serveWithOwnership(ctx, ln, !s.cfg.LeaveListenerOpenOnShutdown)
}

func (s *Server) serveWithOwnership(ctx context.Context, ln net.Listener, ownsListener bool) error {
	s.lifecycleMu.Lock()
	cur := s.State()
	if cur == ServerStateClosed || cur == ServerStateDraining {
		s.lifecycleMu.Unlock()
		return ErrServerClosed
	}
	s.listener = ln
	s.ownsListener = ownsListener
	s.state.Store(ServerStateRunning)
	s.acceptWg.Add(1)
	s.lifecycleMu.Unlock()

	defer func() {
		if !ownsListener {
			if dl, ok := ln.(interface{ SetDeadline(time.Time) error }); ok {
				_ = dl.SetDeadline(time.Time{})
			}
		}
		s.acceptWg.Done()
	}()

	if ctx != nil {
		stopAfter := context.AfterFunc(ctx, func() {
			shutCtx, cancel := context.WithTimeout(context.Background(), s.limits.ShutdownDrainTimeout)
			defer cancel()
			_ = s.Shutdown(shutCtx)
		})
		defer stopAfter()
	}

	for {
		rawConn, err := ln.Accept()
		if err != nil {
			if s.State() == ServerStateDraining || s.State() == ServerStateClosed || errors.Is(err, net.ErrClosed) {
				return nil
			}
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				time.Sleep(5 * time.Millisecond)
				continue
			}
			return err
		}

		if s.State() == ServerStateClosed {
			_ = rawConn.Close()
			continue
		}

		peerAddr := rawConn.RemoteAddr().String()
		peerIP := extractHostIP(peerAddr)

		s.connsMu.Lock()
		if len(s.activeConns) >= s.limits.MaxConns || (peerIP != "" && s.connsByIP[peerIP] >= s.limits.MaxConnsPerIP) {
			s.connsMu.Unlock()
			s.metrics.overloadRejections.Add(1)
			s.cfg.Hooks.safeOnOverload(context.Background(), "", "", "max_conns_exceeded")
			_ = rawConn.Close()
			continue
		}
		sc := &serverConn{
			server:    s,
			rawConn:   rawConn,
			peerAddr:  peerAddr,
			peerIP:    peerIP,
			activeSem: make(chan struct{}, s.limits.MaxConcurrentCallsPerConn),
			inFlight:  make(map[uint64]context.CancelFunc),
		}
		s.activeConns[sc] = struct{}{}
		if peerIP != "" {
			s.connsByIP[peerIP]++
		}
		s.metrics.activeConns.Add(1)
		s.connsMu.Unlock()

		go s.handleConn(sc)
	}
}

func extractHostIP(addr string) string {
	if h, _, err := net.SplitHostPort(addr); err == nil {
		return h
	}
	return addr
}

func (s *Server) handleConn(sc *serverConn) {
	defer func() {
		_ = sc.closeConn()
		s.connsMu.Lock()
		delete(s.activeConns, sc)
		if sc.peerIP != "" {
			s.connsByIP[sc.peerIP]--
			if s.connsByIP[sc.peerIP] <= 0 {
				delete(s.connsByIP, sc.peerIP)
			}
		}
		s.connsMu.Unlock()
		s.metrics.activeConns.Add(-1)
	}()

	// Perform bounded TLS handshake if TLSConfig is configured on the server
	if s.cfg.TLSConfig != nil {
		select {
		case s.handshakeSem <- struct{}{}:
		default:
			s.metrics.overloadRejections.Add(1)
			s.cfg.Hooks.safeOnOverload(context.Background(), "", "", "tls_handshake_limit")
			return
		}
		tlsConn := tls.Server(sc.rawConn, s.cfg.TLSConfig.Clone())
		hsCtx, hsCancel := context.WithTimeout(context.Background(), s.limits.HandshakeTimeout)
		err := tlsConn.HandshakeContext(hsCtx)
		hsCancel()
		<-s.handshakeSem
		if err != nil {
			s.metrics.authFailures.Add(1)
			s.cfg.Hooks.safeOnAuthFailure(sc.peerAddr, "", "", err)
			return
		}
		sc.writeMu.Lock()
		if sc.closed.Load() {
			sc.writeMu.Unlock()
			_ = tlsConn.Close()
			return
		}
		sc.rawConn = tlsConn
		sc.ready.Store(true)
		sc.writeMu.Unlock()
		sc.verifiedPeer = ExtractVerifiedPeerIdentity(tlsConn.ConnectionState())
	} else {
		if existingTLS, ok := sc.rawConn.(*tls.Conn); ok {
			sc.verifiedPeer = ExtractVerifiedPeerIdentity(existingTLS.ConnectionState())
		}
		sc.ready.Store(true)
	}
	if curState, _ := s.state.Load().(ServerState); curState == ServerStateDraining {
		_ = sc.sendFrame(WireFrame{
			WireVersion: WireVersion1,
			FrameType:   FrameGoAway,
			CallID:      sc.maxCallID.Load(),
			Payload:     []byte("server_draining"),
		})
	}

	sc.writeMu.Lock()
	readConn := sc.rawConn
	sc.writeMu.Unlock()
	br := acquireWireBufioReader(readConn)
	defer releaseWireBufioReader(br)
	for {
		if sc.closed.Load() || sc.tainted.Load() {
			return
		}
		// 1. Apply IdleTimeout while waiting for the first byte of the next frame
		if s.limits.IdleTimeout > 0 {
			_ = readConn.SetReadDeadline(time.Now().Add(s.limits.IdleTimeout))
		}
		if _, err := br.Peek(1); err != nil {
			if !errors.Is(err, io.EOF) && !errors.Is(err, net.ErrClosed) {
				var ne net.Error
				if !errors.As(err, &ne) || !ne.Timeout() {
					s.metrics.protocolErrors.Add(1)
				}
			}
			return
		}

		// 2. First byte arrived: apply non-resetting FrameReadTimeout for the whole frame (slowloris defense)
		frameStart := time.Now()
		if s.limits.FrameReadTimeout > 0 {
			_ = readConn.SetReadDeadline(frameStart.Add(s.limits.FrameReadTimeout))
		}
		frame, err := ReadWireFrame(br, s.limits, s.limits.MaxRequestBytes)
		if err != nil {
			s.metrics.protocolErrors.Add(1)
			s.cfg.Hooks.safeOnProtocolError(sc.peerAddr, err)
			var re *RPCError
			if errors.As(err, &re) {
				// Send deterministic protocol/version/size error response before closing tainted socket
				errEnv := re.ToWireEnvelope()
				errPayload, _ := json.Marshal(errEnv)
				_ = sc.sendFrame(WireFrame{
					WireVersion: WireVersion1,
					FrameType:   FrameResponse,
					Flags:       FlagError,
					CodecID:     CodecIDJSON,
					StatusCode:  re.Code,
					CallID:      frame.CallID,
					Payload:     errPayload,
				})
			}
			sc.tainted.Store(true)
			s.metrics.corruptedConnsEvicted.Add(1)
			return
		}
		_ = readConn.SetReadDeadline(time.Time{})
		s.metrics.bytesReceived.Add(uint64(RPCHeaderSize + len(frame.Payload)))

		switch frame.FrameType {
		case FramePing:
			_ = sc.sendFrame(WireFrame{
				WireVersion: WireVersion1,
				FrameType:   FramePong,
				CodecID:     frame.CodecID,
				CallID:      frame.CallID,
				Payload:     frame.Payload,
			})

		case FramePong:
			// Keepalive acknowledgement; no-op

		case FrameCancel:
			s.metrics.remoteCancelsReceived.Add(1)
			if sc.cancelCall(frame.CallID) {
				s.cfg.Hooks.safeOnCancel(context.Background(), frame.CallID, frame.Service, frame.Method)
			}

		case FrameRequest:
			if s.State() != ServerStateRunning {
				re := &RPCError{
					Code:          CodeUnavailable,
					Message:       "rpc server is draining and not accepting new calls",
					Service:       frame.Service,
					Method:        frame.Method,
					Version:       frame.Version,
					CallID:        frame.CallID,
					Outcome:       OutcomeNotDispatched,
					RetryableHint: true,
					Cause:         ErrServerDraining,
				}
				s.sendWireError(sc, frame.CallID, frame.Service, frame.Method, frame.Version, re)
				continue
			}

			// Enforce per-connection concurrency limit
			select {
			case sc.activeSem <- struct{}{}:
			default:
				s.metrics.overloadRejections.Add(1)
				s.cfg.Hooks.safeOnOverload(context.Background(), frame.Service, frame.Method, "per_conn_concurrency_limit")
				re := &RPCError{
					Code:          CodeResourceExhausted,
					Message:       fmt.Sprintf("per-connection concurrent call limit (%d) exceeded", s.limits.MaxConcurrentCallsPerConn),
					Service:       frame.Service,
					Method:        frame.Method,
					Version:       frame.Version,
					CallID:        frame.CallID,
					Outcome:       OutcomeNotDispatched,
					RetryableHint: true,
					Cause:         ErrResourceExhausted,
				}
				s.sendWireError(sc, frame.CallID, frame.Service, frame.Method, frame.Version, re)
				continue
			}

			if frame.Flags&FlagAckRequested != 0 {
				_ = sc.sendFrame(WireFrame{
					WireVersion: WireVersion1,
					FrameType:   FrameAck,
					CallID:      frame.CallID,
				})
			}

			callCtx, callCancel := context.WithCancel(context.Background())
			if !sc.registerCallCancel(frame.CallID, callCancel) {
				callCancel()
				<-sc.activeSem
				continue
			}

			s.inFlightWg.Add(1)
			go func(reqFrame WireFrame, receivedAt time.Time, ctx context.Context, cancel context.CancelFunc) {
				defer s.inFlightWg.Done()
				defer func() {
					sc.unregisterCallCancel(reqFrame.CallID)
					cancel()
					<-sc.activeSem
				}()
				s.handleBinaryRequest(ctx, sc, reqFrame, receivedAt)
			}(frame, frameStart, callCtx, callCancel)

		default:
			s.metrics.protocolErrors.Add(1)
			re := &RPCError{
				Code:    CodeProtocolError,
				Message: fmt.Sprintf("unexpected frame type %s on server", frame.FrameType.String()),
				CallID:  frame.CallID,
				Cause:   ErrProtocolError,
			}
			s.sendWireError(sc, frame.CallID, frame.Service, frame.Method, frame.Version, re)
			sc.tainted.Store(true)
			return
		}
	}
}

func (s *Server) sendWireError(sc *serverConn, callID uint64, svc, mth, ver string, re *RPCError) {
	if re.Service == "" {
		re.Service = svc
	}
	if re.Method == "" {
		re.Method = mth
	}
	if re.Version == "" {
		re.Version = ver
	}
	re.CallID = callID
	env := re.ToWireEnvelope()
	payload, _ := json.Marshal(env)
	_ = sc.sendFrame(WireFrame{
		WireVersion: WireVersion1,
		FrameType:   FrameResponse,
		Flags:       FlagError,
		CodecID:     CodecIDJSON,
		StatusCode:  re.Code,
		CallID:      callID,
		Service:     svc,
		Method:      mth,
		Version:     ver,
		Payload:     payload,
	})
}

func (s *Server) handleBinaryRequest(baseCtx context.Context, sc *serverConn, frame WireFrame, receivedAt time.Time) {
	codec, ok := s.codecs.ByID(frame.CodecID)
	if !ok {
		re := &RPCError{
			Code:    CodeUnsupportedCodec,
			Message: fmt.Sprintf("unsupported wire codec ID %d", frame.CodecID),
			Service: frame.Service,
			Method:  frame.Method,
			Version: frame.Version,
			CallID:  frame.CallID,
			Outcome: OutcomeNotDispatched,
			Cause:   ErrUnsupportedCodec,
		}
		s.metrics.RecordCall(frame.Service, frame.Method, frame.Version, time.Since(receivedAt), len(frame.Payload), 0, re.Code)
		s.sendWireError(sc, frame.CallID, frame.Service, frame.Method, frame.Version, re)
		return
	}

	payload := frame.Payload
	if frame.Flags&FlagCompressedGzip != 0 {
		dec, err := DecompressGzipBounded(payload, s.limits.MaxDecompressedBytes)
		if err != nil {
			re := ClassifyServerError(err, frame.Service, frame.Method, frame.Version, frame.Metadata[MetaKeyCorrelationID], frame.CallID, s.cfg.ExposeInternalErrors)
			re.Outcome = OutcomeNotDispatched
			s.metrics.RecordCall(frame.Service, frame.Method, frame.Version, time.Since(receivedAt), len(frame.Payload), 0, re.Code)
			s.sendWireError(sc, frame.CallID, frame.Service, frame.Method, frame.Version, re)
			return
		}
		payload = dec
	}

	hasDeadlineFlag := (frame.Flags & FlagDeadlineSet) != 0
	remBudget, hasDL, expired, err := ParseWireTimeoutMicros(frame.TimeoutMicros, hasDeadlineFlag, time.Since(receivedAt), s.limits.MaxWireTimeout)
	if err != nil {
		re := ClassifyServerError(err, frame.Service, frame.Method, frame.Version, frame.Metadata[MetaKeyCorrelationID], frame.CallID, s.cfg.ExposeInternalErrors)
		re.Outcome = OutcomeNotDispatched
		s.metrics.protocolErrors.Add(1)
		s.metrics.RecordCall(frame.Service, frame.Method, frame.Version, time.Since(receivedAt), len(frame.Payload), 0, re.Code)
		s.sendWireError(sc, frame.CallID, frame.Service, frame.Method, frame.Version, re)
		return
	}
	if expired {
		re := &RPCError{
			Code:          CodeDeadlineExceeded,
			Message:       "call deadline budget already expired before server admission",
			Service:       frame.Service,
			Method:        frame.Method,
			Version:       frame.Version,
			CallID:        frame.CallID,
			CorrelationID: frame.Metadata[MetaKeyCorrelationID],
			Outcome:       OutcomeNotDispatched,
			Cause:         ErrDeadlineExceeded,
		}
		s.metrics.RecordCall(frame.Service, frame.Method, frame.Version, time.Since(receivedAt), len(frame.Payload), 0, re.Code)
		s.sendWireError(sc, frame.CallID, frame.Service, frame.Method, frame.Version, re)
		return
	}

	outResp, rpcErr := s.executeUnaryCall(baseCtx, unaryDispatchParams{
		Service:          frame.Service,
		Method:           frame.Method,
		RequestedVersion: frame.Version,
		CallID:           frame.CallID,
		HasWireDeadline:  hasDL,
		RemainingBudget:  remBudget,
		IdempotentFlag:   (frame.Flags & FlagIdempotent) != 0,
		Transport:        "frame",
		PeerAddr:         sc.peerAddr,
		VerifiedPeer:     sc.verifiedPeer,
		Codec:            codec,
		Metadata:         frame.Metadata,
		Payload:          payload,
		ReceivedAt:       receivedAt,
	})
	if rpcErr != nil {
		s.sendWireError(sc, frame.CallID, frame.Service, frame.Method, frame.Version, rpcErr)
		return
	}

	respPayload := outResp.Payload
	var respFlags uint8
	if frame.Flags&FlagCompressedGzip != 0 && len(respPayload) > 256 {
		if gz, cerr := CompressGzip(respPayload); cerr == nil {
			respPayload = gz
			respFlags |= FlagCompressedGzip
		}
	}
	_ = sc.sendFrame(WireFrame{
		WireVersion: WireVersion1,
		FrameType:   FrameResponse,
		Flags:       respFlags,
		CodecID:     codec.ID(),
		StatusCode:  CodeOK,
		CallID:      frame.CallID,
		Service:     frame.Service,
		Method:      frame.Method,
		Version:     outResp.Metadata[MetaKeyNegotiatedVersion],
		Metadata:    outResp.Metadata,
		Payload:     respPayload,
	})
}

type unaryDispatchParams struct {
	Service          string
	Method           string
	RequestedVersion string
	CallID           uint64
	HasWireDeadline  bool
	RemainingBudget  time.Duration
	IdempotentFlag   bool
	Transport        string
	PeerAddr         string
	VerifiedPeer     *VerifiedPeerIdentity
	Codec            Codec
	Metadata         Metadata
	Payload          []byte
	ReceivedAt       time.Time
}

func (s *Server) acquireAdmission(ctx context.Context, service, method, corrID string, callID uint64) (func(), *RPCError) {
	// Fast path: try immediate non-blocking slot acquisition
	select {
	case s.execSem <- struct{}{}:
		return func() { <-s.execSem }, nil
	default:
	}

	// Execution slots are full: check if admission wait queue is enabled and has capacity
	if s.queueSem == nil {
		s.metrics.overloadRejections.Add(1)
		s.cfg.Hooks.safeOnOverload(ctx, service, method, "concurrency_limit_reached")
		return nil, &RPCError{
			Code:          CodeResourceExhausted,
			Message:       fmt.Sprintf("server concurrent call limit (%d) reached", s.limits.MaxConcurrentCalls),
			Service:       service,
			Method:        method,
			CallID:        callID,
			CorrelationID: corrID,
			Outcome:       OutcomeNotDispatched,
			RetryableHint: true,
			Cause:         ErrResourceExhausted,
		}
	}

	select {
	case s.queueSem <- struct{}{}:
	default:
		s.metrics.overloadRejections.Add(1)
		s.cfg.Hooks.safeOnOverload(ctx, service, method, "admission_queue_full")
		return nil, &RPCError{
			Code:          CodeResourceExhausted,
			Message:       fmt.Sprintf("server admission queue (%d) is full", s.limits.MaxAdmissionQueue),
			Service:       service,
			Method:        method,
			CallID:        callID,
			CorrelationID: corrID,
			Outcome:       OutcomeNotDispatched,
			RetryableHint: true,
			Cause:         ErrResourceExhausted,
		}
	}
	defer func() { <-s.queueSem }()

	waitTimer := time.NewTimer(s.limits.MaxAdmissionWait)
	defer waitTimer.Stop()

	select {
	case s.execSem <- struct{}{}:
		return func() { <-s.execSem }, nil
	case <-ctx.Done():
		code := CodeCanceled
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			code = CodeDeadlineExceeded
		}
		return nil, &RPCError{
			Code:          code,
			Message:       "call canceled or timed out while waiting in server admission queue",
			Service:       service,
			Method:        method,
			CallID:        callID,
			CorrelationID: corrID,
			Outcome:       OutcomeNotDispatched,
			Cause:         ctx.Err(),
		}
	case <-waitTimer.C:
		s.metrics.overloadRejections.Add(1)
		s.cfg.Hooks.safeOnOverload(ctx, service, method, "admission_wait_timeout")
		return nil, &RPCError{
			Code:          CodeResourceExhausted,
			Message:       "timed out waiting for server admission slot",
			Service:       service,
			Method:        method,
			CallID:        callID,
			CorrelationID: corrID,
			Outcome:       OutcomeNotDispatched,
			RetryableHint: true,
			Cause:         ErrResourceExhausted,
		}
	}
}

func (s *Server) executeUnaryCall(baseCtx context.Context, p unaryDispatchParams) (*OutboundResponse, *RPCError) {
	s.metrics.callsStarted.Add(1)
	s.metrics.activeCalls.Add(1)
	defer s.metrics.activeCalls.Add(-1)

	md := CloneMetadata(p.Metadata)
	if md == nil {
		md = make(Metadata)
	}
	corrID := md[MetaKeyCorrelationID]
	if corrID == "" {
		corrID = s.corrPrefix + strconv.FormatUint(s.corrSeq.Add(1), 36)
		md[MetaKeyCorrelationID] = corrID
	}

	if s.State() != ServerStateRunning && s.State() != ServerStateCreated {
		re := &RPCError{
			Code:          CodeUnavailable,
			Message:       "server is draining or closed",
			Service:       p.Service,
			Method:        p.Method,
			Version:       p.RequestedVersion,
			CallID:        p.CallID,
			CorrelationID: corrID,
			Outcome:       OutcomeNotDispatched,
			RetryableHint: true,
			Cause:         ErrServerDraining,
		}
		s.metrics.RecordCall(p.Service, p.Method, p.RequestedVersion, time.Since(p.ReceivedAt), len(p.Payload), 0, re.Code)
		return nil, re
	}

	// 1. Resolve Service, Method, and Negotiated Contract Version
	rm, negotiatedVer, resolveErr := s.registry.Resolve(p.Service, p.Method, p.RequestedVersion)
	if resolveErr != nil {
		resolveErr.CallID = p.CallID
		resolveErr.CorrelationID = corrID
		s.metrics.RecordCall(p.Service, p.Method, p.RequestedVersion, time.Since(p.ReceivedAt), len(p.Payload), 0, resolveErr.Code)
		return nil, resolveErr
	}

	// 2. Enforce per-method MaxRequestBytes if configured
	maxReq := s.limits.MaxRequestBytes
	if rm.spec.MaxRequestBytes > 0 && rm.spec.MaxRequestBytes < maxReq {
		maxReq = rm.spec.MaxRequestBytes
	}
	if len(p.Payload) > maxReq {
		re := &RPCError{
			Code:          CodeMessageTooLarge,
			Message:       fmt.Sprintf("request payload (%d bytes) exceeds method limit (%d bytes)", len(p.Payload), maxReq),
			Service:       rm.spec.Service,
			Method:        rm.spec.Method,
			Version:       negotiatedVer,
			CallID:        p.CallID,
			CorrelationID: corrID,
			Outcome:       OutcomeNotDispatched,
			Cause:         ErrMessageTooLarge,
		}
		s.metrics.RecordCall(rm.spec.Service, rm.spec.Method, negotiatedVer, time.Since(p.ReceivedAt), len(p.Payload), 0, re.Code)
		return nil, re
	}

	// 3. Authenticate and Authorize before admission or handler execution
	var principal *Principal
	if rm.spec.RequireAuth || s.cfg.Authenticator != nil {
		if s.cfg.Authenticator == nil {
			re := &RPCError{
				Code:          CodeUnauthenticated,
				Message:       "method requires authentication, but no Authenticator is configured",
				Service:       rm.spec.Service,
				Method:        rm.spec.Method,
				Version:       negotiatedVer,
				CallID:        p.CallID,
				CorrelationID: corrID,
				Outcome:       OutcomeNotDispatched,
				Cause:         ErrUnauthenticated,
			}
			s.metrics.authFailures.Add(1)
			s.cfg.Hooks.safeOnAuthFailure(p.PeerAddr, rm.spec.Service, rm.spec.Method, re)
			s.metrics.RecordCall(rm.spec.Service, rm.spec.Method, negotiatedVer, time.Since(p.ReceivedAt), len(p.Payload), 0, re.Code)
			return nil, re
		}
		princ, aerr := s.cfg.Authenticator.Authenticate(baseCtx, AuthContext{
			Service:      rm.spec.Service,
			Method:       rm.spec.Method,
			Version:      negotiatedVer,
			PeerAddr:     p.PeerAddr,
			VerifiedPeer: p.VerifiedPeer,
			Metadata:     md,
			Payload:      p.Payload,
		})
		if aerr != nil {
			re := ClassifyServerError(aerr, rm.spec.Service, rm.spec.Method, negotiatedVer, corrID, p.CallID, s.cfg.ExposeInternalErrors)
			re.Outcome = OutcomeNotDispatched
			s.metrics.authFailures.Add(1)
			s.cfg.Hooks.safeOnAuthFailure(p.PeerAddr, rm.spec.Service, rm.spec.Method, re)
			s.metrics.RecordCall(rm.spec.Service, rm.spec.Method, negotiatedVer, time.Since(p.ReceivedAt), len(p.Payload), 0, re.Code)
			return nil, re
		}
		principal = princ
	}

	if len(rm.spec.RequiredRoles) > 0 {
		allowed := false
		for _, role := range rm.spec.RequiredRoles {
			if principal != nil && principal.HasRole(role) {
				allowed = true
				break
			}
		}
		if !allowed {
			re := &RPCError{
				Code:          CodePermissionDenied,
				Message:       fmt.Sprintf("caller lacks required role for %s/%s", rm.spec.Service, rm.spec.Method),
				Service:       rm.spec.Service,
				Method:        rm.spec.Method,
				Version:       negotiatedVer,
				CallID:        p.CallID,
				CorrelationID: corrID,
				Outcome:       OutcomeNotDispatched,
				Cause:         ErrPermissionDenied,
			}
			s.metrics.authFailures.Add(1)
			s.cfg.Hooks.safeOnAuthFailure(p.PeerAddr, rm.spec.Service, rm.spec.Method, re)
			s.metrics.RecordCall(rm.spec.Service, rm.spec.Method, negotiatedVer, time.Since(p.ReceivedAt), len(p.Payload), 0, re.Code)
			return nil, re
		}
	}
	if s.cfg.Authorizer != nil {
		if zerr := s.cfg.Authorizer.Authorize(baseCtx, principal, rm.spec); zerr != nil {
			re := ClassifyServerError(zerr, rm.spec.Service, rm.spec.Method, negotiatedVer, corrID, p.CallID, s.cfg.ExposeInternalErrors)
			if re.Code == CodeInternal {
				re.Code = CodePermissionDenied
			}
			re.Outcome = OutcomeNotDispatched
			s.metrics.authFailures.Add(1)
			s.cfg.Hooks.safeOnAuthFailure(p.PeerAddr, rm.spec.Service, rm.spec.Method, re)
			s.metrics.RecordCall(rm.spec.Service, rm.spec.Method, negotiatedVer, time.Since(p.ReceivedAt), len(p.Payload), 0, re.Code)
			return nil, re
		}
	}

	// 4. Compute effective timeout budget before entering admission queue
	effectiveBudget := s.limits.MaxHandlerTimeout
	if rm.spec.Timeout > 0 && (effectiveBudget == 0 || rm.spec.Timeout < effectiveBudget) {
		effectiveBudget = rm.spec.Timeout
	}
	if p.HasWireDeadline && (effectiveBudget == 0 || p.RemainingBudget < effectiveBudget) {
		effectiveBudget = p.RemainingBudget
	}

	if err := baseCtx.Err(); err != nil {
		re := ClassifyServerError(err, rm.spec.Service, rm.spec.Method, negotiatedVer, corrID, p.CallID, s.cfg.ExposeInternalErrors)
		re.Outcome = OutcomeNotDispatched
		s.metrics.RecordCall(rm.spec.Service, rm.spec.Method, negotiatedVer, time.Since(p.ReceivedAt), len(p.Payload), 0, re.Code)
		return nil, re
	}

	queueStart := time.Now()
	admitCtx := baseCtx
	var admitCancel context.CancelFunc
	if effectiveBudget > 0 {
		admitCtx, admitCancel = context.WithTimeout(baseCtx, effectiveBudget)
	}
	releaseExecSlot, admitErr := s.acquireAdmission(admitCtx, rm.spec.Service, rm.spec.Method, corrID, p.CallID)
	if admitCancel != nil {
		admitCancel()
	}
	if admitErr != nil {
		s.metrics.RecordCall(rm.spec.Service, rm.spec.Method, negotiatedVer, time.Since(p.ReceivedAt), len(p.Payload), 0, admitErr.Code)
		return nil, admitErr
	}

	// Subtract queue wait time from the remaining handler budget!
	queueElapsed := time.Since(queueStart)
	if effectiveBudget > 0 {
		effectiveBudget -= queueElapsed
		if effectiveBudget <= 0 {
			releaseExecSlot()
			re := &RPCError{
				Code:          CodeDeadlineExceeded,
				Message:       "call deadline budget exhausted while waiting in admission queue",
				Service:       rm.spec.Service,
				Method:        rm.spec.Method,
				Version:       negotiatedVer,
				CallID:        p.CallID,
				CorrelationID: corrID,
				Outcome:       OutcomeNotDispatched,
				Cause:         ErrDeadlineExceeded,
			}
			s.metrics.RecordCall(rm.spec.Service, rm.spec.Method, negotiatedVer, time.Since(p.ReceivedAt), len(p.Payload), 0, re.Code)
			return nil, re
		}
	}

	// 5. Check IdempotencyStore if an IdempotencyKey is present
	idemKey := strings.TrimSpace(md[MetaKeyIdempotencyKey])
	var idemComplete func(rec IdempotencyRecord)
	var idemAbort func()
	if idemKey != "" && s.idempotency != nil {
		callerID := "anonymous"
		if principal != nil && principal.ID != "" {
			callerID = principal.ID
		} else if p.VerifiedPeer != nil && p.VerifiedPeer.SubjectCommonName != "" {
			callerID = p.VerifiedPeer.SubjectCommonName
		}
		scopeKey := FormatIdempotencyScope(callerID, rm.spec.Service, rm.spec.Method, negotiatedVer, idemKey)
		payloadHash := HashPayloadSHA256(p.Payload)

		status, cachedRec, completeFn, abortFn, ierr := s.idempotency.BeginOrLookup(baseCtx, scopeKey, payloadHash)
		if ierr != nil {
			releaseExecSlot()
			re := ClassifyServerError(ierr, rm.spec.Service, rm.spec.Method, negotiatedVer, corrID, p.CallID, s.cfg.ExposeInternalErrors)
			s.metrics.RecordCall(rm.spec.Service, rm.spec.Method, negotiatedVer, time.Since(p.ReceivedAt), len(p.Payload), 0, re.Code)
			return nil, re
		}
		if status == IdempotencyReplayed && cachedRec != nil {
			releaseExecSlot()
			s.metrics.idempotentReplays.Add(1)
			if cachedRec.ErrEnvelope != nil {
				re := ErrorFromWireEnvelope(*cachedRec.ErrEnvelope, p.CallID)
				s.metrics.RecordCall(rm.spec.Service, rm.spec.Method, negotiatedVer, time.Since(p.ReceivedAt), len(p.Payload), 0, re.Code)
				return nil, re
			}
			outMD := CloneMetadata(cachedRec.Metadata)
			if outMD == nil {
				outMD = make(Metadata)
			}
			outMD[MetaKeyIdempotentReplay] = "true"
			outMD[MetaKeyNegotiatedVersion] = negotiatedVer
			s.metrics.RecordCall(rm.spec.Service, rm.spec.Method, negotiatedVer, time.Since(p.ReceivedAt), len(p.Payload), len(cachedRec.Payload), CodeOK)
			return &OutboundResponse{
				Payload:  append([]byte(nil), cachedRec.Payload...),
				Metadata: outMD,
			}, nil
		}
		idemComplete = completeFn
		idemAbort = abortFn
	}

	// 6. Build CallInfo and handler context
	info := &CallInfo{
		Service:           rm.spec.Service,
		Method:            rm.spec.Method,
		RequestedVersion:  p.RequestedVersion,
		NegotiatedVersion: negotiatedVer,
		CallID:            p.CallID,
		CorrelationID:     corrID,
		TraceParent:       md[MetaKeyTraceParent],
		IdempotencyKey:    idemKey,
		Idempotent:        rm.spec.Idempotent || p.IdempotentFlag || idemKey != "",
		Transport:         p.Transport,
		PeerAddr:          p.PeerAddr,
		CodecName:         p.Codec.Name(),
		VerifiedPeer:      p.VerifiedPeer,
		Principal:         principal,
		RequestMetadata:   md,
	}
	_ = info.SetResponseMetadata(MetaKeyCorrelationID, corrID)
	_ = info.SetResponseMetadata(MetaKeyNegotiatedVersion, negotiatedVer)
	if rm.spec.Deprecated {
		_ = info.SetResponseMetadata(MetaKeyDeprecated, "true")
		if rm.spec.DeprecationNotice != "" {
			_ = info.SetResponseMetadata(MetaKeyDeprecationNotice, rm.spec.DeprecationNotice)
		}
	}

	callCtx := WithCallInfo(baseCtx, info)
	if principal != nil {
		callCtx = WithPrincipal(callCtx, principal)
	}
	var handlerCancel context.CancelFunc
	if effectiveBudget > 0 {
		callCtx, handlerCancel = context.WithTimeout(callCtx, effectiveBudget)
	} else {
		callCtx, handlerCancel = context.WithCancel(callCtx)
	}

	s.cfg.Hooks.safeOnCallStart(callCtx, info)

	inbound := &InboundCall{
		Info:    info,
		Codec:   p.Codec,
		Payload: p.Payload,
	}
	targetHandler := rm.invoke
	if s.chain != nil {
		baseInvoke := rm.invoke
		targetHandler = func(c context.Context, in *InboundCall) (*OutboundResponse, error) {
			return s.chain(c, in, baseInvoke)
		}
	}

	type handlerOutcome struct {
		resp           *OutboundResponse
		err            error
		panicRecovered bool
		panicVal       any
	}
	resCh := make(chan handlerOutcome, 1)

	// IMPORTANT: releaseExecSlot and activeHandlers are bound to the actual handler goroutine's
	// termination so a handler that ignores cancellation never frees its admission slot early!
	s.metrics.activeHandlers.Add(1)
	go func() {
		defer func() {
			s.metrics.activeHandlers.Add(-1)
			releaseExecSlot()
		}()
		var out handlerOutcome
		defer func() {
			if r := recover(); r != nil {
				out.panicRecovered = true
				out.panicVal = r
				out.err = &RPCError{
					Code:          CodeInternal,
					Message:       "internal rpc handler panic recovered",
					Service:       rm.spec.Service,
					Method:        rm.spec.Method,
					Version:       negotiatedVer,
					CallID:        p.CallID,
					CorrelationID: corrID,
					Outcome:       OutcomeAcknowledged,
					Cause:         fmt.Errorf("%w: panic: %v", ErrInternal, r),
				}
			}
			resCh <- out
		}()
		out.resp, out.err = targetHandler(callCtx, inbound)
	}()

	var finalOutcome handlerOutcome
	select {
	case finalOutcome = <-resCh:
		handlerCancel()
	case <-callCtx.Done():
		// Context canceled or deadline expired while handler is running.
		// Give the handler a short grace window to observe ctx.Done() and return cleanly.
		graceTimer := time.NewTimer(s.cfg.IgnoredCancelGracePeriod)
		select {
		case finalOutcome = <-resCh:
			graceTimer.Stop()
			handlerCancel()
		case <-graceTimer.C:
			// Handler ignored cancellation past the grace window!
			s.metrics.ignoredCancelHandlers.Add(1)
			if s.cfg.WriteEarlyCancelResponse {
				handlerCancel()
				if idemAbort != nil {
					idemAbort()
				}
				ctxErr := callCtx.Err()
				re := ClassifyServerError(ctxErr, rm.spec.Service, rm.spec.Method, negotiatedVer, corrID, p.CallID, s.cfg.ExposeInternalErrors)
				dur := time.Since(p.ReceivedAt)
				s.metrics.RecordCall(rm.spec.Service, rm.spec.Method, negotiatedVer, dur, len(p.Payload), 0, re.Code)
				s.cfg.Hooks.safeOnCallFinish(callCtx, CallRecord{
					Service:           rm.spec.Service,
					Method:            rm.spec.Method,
					RequestedVersion:  p.RequestedVersion,
					NegotiatedVersion: negotiatedVer,
					CallID:            p.CallID,
					CorrelationID:     corrID,
					Transport:         p.Transport,
					PeerAddr:          p.PeerAddr,
					Duration:          dur,
					RequestBytes:      len(p.Payload),
					Code:              re.Code,
					Outcome:           re.Outcome,
					Canceled:          re.Code == CodeCanceled,
					Error:             re,
				})
				return nil, re
			}
			// If WriteEarlyCancelResponse is false, wait until the handler goroutine finishes.
			finalOutcome = <-resCh
			handlerCancel()
		}
	}

	if finalOutcome.panicRecovered {
		s.metrics.panicsRecovered.Add(1)
		s.cfg.Hooks.safeOnPanic(callCtx, rm.spec.Service, rm.spec.Method, finalOutcome.panicVal)
	}

	dur := time.Since(p.ReceivedAt)
	callerID := ""
	if principal != nil {
		callerID = principal.ID
	}

	if finalOutcome.err != nil {
		re := ClassifyServerError(finalOutcome.err, rm.spec.Service, rm.spec.Method, negotiatedVer, corrID, p.CallID, s.cfg.ExposeInternalErrors)
		if finalOutcome.panicRecovered && !s.cfg.ExposeInternalErrors {
			re.Message = "internal rpc handler error"
		}
		if idemComplete != nil && re.Code == CodeInvalidArgument {
			env := re.ToWireEnvelope()
			idemComplete(IdempotencyRecord{
				StatusCode:  re.Code,
				ErrEnvelope: &env,
			})
		} else if idemAbort != nil {
			idemAbort()
		}
		s.metrics.RecordCall(rm.spec.Service, rm.spec.Method, negotiatedVer, dur, len(p.Payload), 0, re.Code)
		s.cfg.Hooks.safeOnCallFinish(callCtx, CallRecord{
			Service:           rm.spec.Service,
			Method:            rm.spec.Method,
			RequestedVersion:  p.RequestedVersion,
			NegotiatedVersion: negotiatedVer,
			CallID:            p.CallID,
			CorrelationID:     corrID,
			Transport:         p.Transport,
			PeerAddr:          p.PeerAddr,
			CallerID:          callerID,
			Duration:          dur,
			RequestBytes:      len(p.Payload),
			Code:              re.Code,
			Outcome:           re.Outcome,
			PanicRecovered:    finalOutcome.panicRecovered,
			Canceled:          re.Code == CodeCanceled,
			Error:             re,
		})
		return nil, re
	}

	outResp := finalOutcome.resp
	if outResp == nil {
		outResp = &OutboundResponse{}
	}
	maxResp := s.limits.MaxResponseBytes
	if rm.spec.MaxResponseBytes > 0 && rm.spec.MaxResponseBytes < maxResp {
		maxResp = rm.spec.MaxResponseBytes
	}
	if len(outResp.Payload) > maxResp {
		if idemAbort != nil {
			idemAbort()
		}
		re := &RPCError{
			Code:          CodeMessageTooLarge,
			Message:       fmt.Sprintf("response payload (%d bytes) exceeds limit (%d bytes)", len(outResp.Payload), maxResp),
			Service:       rm.spec.Service,
			Method:        rm.spec.Method,
			Version:       negotiatedVer,
			CallID:        p.CallID,
			CorrelationID: corrID,
			Outcome:       OutcomeAcknowledged,
			Cause:         ErrMessageTooLarge,
		}
		s.metrics.RecordCall(rm.spec.Service, rm.spec.Method, negotiatedVer, dur, len(p.Payload), len(outResp.Payload), re.Code)
		return nil, re
	}

	mergedRespMD := info.takeResponseMetadata()
	if mergedRespMD == nil && len(outResp.Metadata) > 0 {
		mergedRespMD = make(Metadata, len(outResp.Metadata))
	}
	for k, v := range outResp.Metadata {
		mergedRespMD[NormalizeMetadataKey(k)] = v
	}
	outResp.Metadata = mergedRespMD

	if idemComplete != nil {
		idemComplete(IdempotencyRecord{
			StatusCode: CodeOK,
			Payload:    outResp.Payload,
			Metadata:   mergedRespMD,
		})
	}

	s.metrics.RecordCall(rm.spec.Service, rm.spec.Method, negotiatedVer, dur, len(p.Payload), len(outResp.Payload), CodeOK)
	if s.cfg.Hooks.OnCallFinish != nil {
		s.cfg.Hooks.safeOnCallFinish(callCtx, CallRecord{
			Service:           rm.spec.Service,
			Method:            rm.spec.Method,
			RequestedVersion:  p.RequestedVersion,
			NegotiatedVersion: negotiatedVer,
			CallID:            p.CallID,
			CorrelationID:     corrID,
			Transport:         p.Transport,
			PeerAddr:          p.PeerAddr,
			CallerID:          callerID,
			Duration:          dur,
			RequestBytes:      len(p.Payload),
			ResponseBytes:     len(outResp.Payload),
			Code:              CodeOK,
			Outcome:           OutcomeAcknowledged,
		})
	}
	return outResp, nil
}

// ServeHTTP implements standard net/http.Handler for HTTP/1.1 and HTTP/2 RPC requests.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	receivedAt := time.Now()
	w.Header().Set("X-Content-Type-Options", "nosniff")

	// 1. Validate browser OriginPolicy before any state change or body read
	if err := s.cfg.OriginPolicy.ValidateHTTPOrigin(r); err != nil {
		var re *RPCError
		if !errors.As(err, &re) {
			re = &RPCError{Code: CodePermissionDenied, Message: err.Error(), Outcome: OutcomeNotDispatched}
		}
		s.writeHTTPError(w, re)
		return
	}

	// Optional introspection endpoints when EnableHTTPIntrospection is true
	if s.cfg.EnableHTTPIntrospection {
		switch r.URL.Path {
		case s.cfg.HTTPBasePath + "/_rpc/healthz":
			st := s.State()
			code := http.StatusOK
			if st == ServerStateDraining || st == ServerStateClosed {
				code = http.StatusServiceUnavailable
			}
			w.Header().Set("Content-Type", ContentTypeJSON)
			w.WriteHeader(code)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"state":   st,
				"healthy": st == ServerStateRunning || st == ServerStateCreated,
			})
			return
		case s.cfg.HTTPBasePath + "/_rpc/contracts":
			w.Header().Set("Content-Type", ContentTypeJSON)
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"wire_version": WireVersion1,
				"methods":      s.registry.Descriptors(),
			})
			return
		}
	}

	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		s.writeHTTPError(w, &RPCError{
			Code:    CodeProtocolError,
			Message: fmt.Sprintf("HTTP method %s is not allowed for RPC; use POST", r.Method),
			Outcome: OutcomeNotDispatched,
			Cause:   ErrProtocolError,
		})
		return
	}

	// Parse path: <HTTPBasePath>/<Service>/<Method>
	trimmedPath := strings.TrimPrefix(r.URL.Path, s.cfg.HTTPBasePath)
	trimmedPath = strings.TrimPrefix(trimmedPath, "/")
	parts := strings.Split(trimmedPath, "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		s.writeHTTPError(w, &RPCError{
			Code:    CodeUnknownMethod,
			Message: fmt.Sprintf("invalid RPC URL path %q (expected %s/<Service>/<Method>)", r.URL.Path, s.cfg.HTTPBasePath),
			Outcome: OutcomeNotDispatched,
			Cause:   ErrUnknownMethod,
		})
		return
	}
	service, method := parts[0], parts[1]

	if wireVerStr := strings.TrimSpace(r.Header.Get(HeaderWireVersion)); wireVerStr != "" && wireVerStr != "1" {
		s.writeHTTPError(w, &RPCError{
			Code:    CodeUnsupportedVersion,
			Message: fmt.Sprintf("unsupported HTTP wire version %q (supported: 1)", wireVerStr),
			Service: service,
			Method:  method,
			Outcome: OutcomeNotDispatched,
			Cause:   ErrUnsupportedVersion,
		})
		return
	}

	reqVer := strings.TrimSpace(r.Header.Get(HeaderContractVersion))
	if reqVer == "" {
		reqVer = "v1"
	}
	var callID uint64 = 1
	if cidStr := strings.TrimSpace(r.Header.Get(HeaderCallID)); cidStr != "" {
		if parsed, err := strconv.ParseUint(cidStr, 10, 64); err == nil && parsed > 0 {
			callID = parsed
		}
	}

	codec, ok := s.codecs.ByContentType(r.Header.Get("Content-Type"))
	if !ok {
		s.writeHTTPError(w, &RPCError{
			Code:    CodeUnsupportedCodec,
			Message: fmt.Sprintf("unsupported Content-Type %q", r.Header.Get("Content-Type")),
			Service: service,
			Method:  method,
			Version: reqVer,
			CallID:  callID,
			Outcome: OutcomeNotDispatched,
			Cause:   ErrUnsupportedCodec,
		})
		return
	}

	// Extract metadata headers
	md := make(Metadata)
	if corr := strings.TrimSpace(r.Header.Get(HeaderCorrelationID)); corr != "" {
		md[MetaKeyCorrelationID] = corr
	}
	if tp := strings.TrimSpace(r.Header.Get("Traceparent")); tp != "" {
		md[MetaKeyTraceParent] = tp
	}
	if ik := strings.TrimSpace(r.Header.Get(HeaderIdempotencyKey)); ik != "" {
		md[MetaKeyIdempotencyKey] = ik
	}
	if auth := strings.TrimSpace(r.Header.Get("Authorization")); auth != "" {
		md[MetaKeyAuthToken] = auth
	}
	for k, vals := range r.Header {
		if len(vals) == 0 {
			continue
		}
		if len(k) > len(HeaderMetaPrefix) && strings.EqualFold(k[:len(HeaderMetaPrefix)], HeaderMetaPrefix) {
			metaKey := NormalizeMetadataKey(k[len(HeaderMetaPrefix):])
			md[metaKey] = vals[0]
		}
	}
	if err := ValidateMetadata(md, s.limits); err != nil {
		re := ClassifyServerError(err, service, method, reqVer, md[MetaKeyCorrelationID], callID, s.cfg.ExposeInternalErrors)
		re.Outcome = OutcomeNotDispatched
		s.writeHTTPError(w, re)
		return
	}

	// Parse timeout budget from HeaderTimeoutMicros (and optional HeaderDeadlineUnixMs if TrustPeerWallClock)
	var timeoutMicros uint64
	var hasWireDL bool
	if usStr := strings.TrimSpace(r.Header.Get(HeaderTimeoutMicros)); usStr != "" {
		parsedUs, err := strconv.ParseUint(usStr, 10, 64)
		if err != nil {
			s.writeHTTPError(w, &RPCError{
				Code:    CodeProtocolError,
				Message: fmt.Sprintf("invalid %s header %q", HeaderTimeoutMicros, usStr),
				Service: service,
				Method:  method,
				Version: reqVer,
				CallID:  callID,
				Outcome: OutcomeNotDispatched,
				Cause:   ErrProtocolError,
			})
			return
		}
		timeoutMicros = parsedUs
		hasWireDL = true
	} else if s.cfg.TrustPeerWallClock {
		if dlMsStr := strings.TrimSpace(r.Header.Get(HeaderDeadlineUnixMs)); dlMsStr != "" {
			if dlMs, err := strconv.ParseInt(dlMsStr, 10, 64); err == nil {
				rem := time.Until(time.UnixMilli(dlMs))
				hasWireDL = true
				if rem > 0 {
					timeoutMicros = uint64(rem / time.Microsecond)
					if timeoutMicros == 0 {
						timeoutMicros = 1
					}
				} else {
					timeoutMicros = 0
				}
			}
		}
	}

	remBudget, hasDL, expired, err := ParseWireTimeoutMicros(timeoutMicros, hasWireDL, time.Since(receivedAt), s.limits.MaxWireTimeout)
	if err != nil {
		re := ClassifyServerError(err, service, method, reqVer, md[MetaKeyCorrelationID], callID, s.cfg.ExposeInternalErrors)
		re.Outcome = OutcomeNotDispatched
		s.writeHTTPError(w, re)
		return
	}
	if expired {
		s.writeHTTPError(w, &RPCError{
			Code:          CodeDeadlineExceeded,
			Message:       "call deadline budget already expired before HTTP server execution",
			Service:       service,
			Method:        method,
			Version:       reqVer,
			CallID:        callID,
			CorrelationID: md[MetaKeyCorrelationID],
			Outcome:       OutcomeNotDispatched,
			Cause:         ErrDeadlineExceeded,
		})
		return
	}

	// Reject early if Content-Length exceeds MaxRequestBytes before reading body
	if r.ContentLength > int64(s.limits.MaxRequestBytes) {
		s.writeHTTPError(w, &RPCError{
			Code:          CodeMessageTooLarge,
			Message:       fmt.Sprintf("HTTP Content-Length %d exceeds MaxRequestBytes %d", r.ContentLength, s.limits.MaxRequestBytes),
			Service:       service,
			Method:        method,
			Version:       reqVer,
			CallID:        callID,
			CorrelationID: md[MetaKeyCorrelationID],
			Outcome:       OutcomeNotDispatched,
			Cause:         ErrMessageTooLarge,
		})
		return
	}

	bodyBytes, err := io.ReadAll(io.LimitReader(r.Body, int64(s.limits.MaxRequestBytes)+1))
	if err != nil {
		s.writeHTTPError(w, &RPCError{
			Code:          CodeProtocolError,
			Message:       "failed reading HTTP request body: " + err.Error(),
			Service:       service,
			Method:        method,
			Version:       reqVer,
			CallID:        callID,
			CorrelationID: md[MetaKeyCorrelationID],
			Outcome:       OutcomeNotDispatched,
			Cause:         ErrProtocolError,
		})
		return
	}
	if len(bodyBytes) > s.limits.MaxRequestBytes {
		s.writeHTTPError(w, &RPCError{
			Code:          CodeMessageTooLarge,
			Message:       fmt.Sprintf("HTTP request body exceeds MaxRequestBytes (%d bytes)", s.limits.MaxRequestBytes),
			Service:       service,
			Method:        method,
			Version:       reqVer,
			CallID:        callID,
			CorrelationID: md[MetaKeyCorrelationID],
			Outcome:       OutcomeNotDispatched,
			Cause:         ErrMessageTooLarge,
		})
		return
	}

	if strings.EqualFold(strings.TrimSpace(r.Header.Get("Content-Encoding")), "gzip") {
		dec, derr := DecompressGzipBounded(bodyBytes, s.limits.MaxDecompressedBytes)
		if derr != nil {
			re := ClassifyServerError(derr, service, method, reqVer, md[MetaKeyCorrelationID], callID, s.cfg.ExposeInternalErrors)
			re.Outcome = OutcomeNotDispatched
			s.writeHTTPError(w, re)
			return
		}
		bodyBytes = dec
	}

	var verifiedPeer *VerifiedPeerIdentity
	if r.TLS != nil {
		verifiedPeer = ExtractVerifiedPeerIdentity(*r.TLS)
	}

	s.inFlightWg.Add(1)
	defer s.inFlightWg.Done()

	outResp, rpcErr := s.executeUnaryCall(r.Context(), unaryDispatchParams{
		Service:          service,
		Method:           method,
		RequestedVersion: reqVer,
		CallID:           callID,
		HasWireDeadline:  hasDL,
		RemainingBudget:  remBudget,
		IdempotentFlag:   strings.EqualFold(strings.TrimSpace(r.Header.Get(HeaderIdempotent)), "true"),
		Transport:        "http",
		PeerAddr:         r.RemoteAddr,
		VerifiedPeer:     verifiedPeer,
		Codec:            codec,
		Metadata:         md,
		Payload:          bodyBytes,
		ReceivedAt:       receivedAt,
	})
	if rpcErr != nil {
		s.writeHTTPError(w, rpcErr)
		return
	}

	for k, v := range outResp.Metadata {
		w.Header().Set(HeaderMetaPrefix+k, v)
	}
	if negVer := outResp.Metadata[MetaKeyNegotiatedVersion]; negVer != "" {
		w.Header().Set(HeaderNegotiatedVersion, negVer)
	}
	if corr := outResp.Metadata[MetaKeyCorrelationID]; corr != "" {
		w.Header().Set(HeaderCorrelationID, corr)
	}
	w.Header().Set(HeaderWireVersion, "1")
	w.Header().Set(HeaderCallID, strconv.FormatUint(callID, 10))
	w.Header().Set(HeaderErrorCode, CodeOK.String())
	w.Header().Set("Content-Type", codec.ContentType()+"; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	if len(outResp.Payload) > 0 {
		_, _ = w.Write(outResp.Payload)
	}
}

func (s *Server) writeHTTPError(w http.ResponseWriter, re *RPCError) {
	if re == nil {
		return
	}
	env := re.ToWireEnvelope()
	w.Header().Set("Content-Type", ContentTypeRPCJSON+"; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set(HeaderWireVersion, "1")
	w.Header().Set(HeaderErrorCode, re.Code.String())
	if re.CorrelationID != "" {
		w.Header().Set(HeaderCorrelationID, re.CorrelationID)
	}
	if re.CallID > 0 {
		w.Header().Set(HeaderCallID, strconv.FormatUint(re.CallID, 10))
	}
	w.WriteHeader(re.Code.HTTPStatus())
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(env)
	_, _ = w.Write(bytes.TrimRight(buf.Bytes(), "\n"))
}

// CallLocal invokes a registered method in-process on s without socket overhead while enforcing
// the full RPC lifecycle: contract version resolution, auth, admission bulkhead, deadline budget,
// idempotency store, interceptors, panic recovery, and telemetry.
func (s *Server) CallLocal(ctx context.Context, service, method, version string, reqPayload []byte, md Metadata) (*OutboundResponse, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	codec, _ := s.codecs.ByID(CodecIDJSON)
	remUs, hasDL, expired := ComputeRemainingMicros(ctx, 0, s.limits.MaxWireTimeout)
	if expired {
		return nil, &RPCError{
			Code:    CodeDeadlineExceeded,
			Message: "caller context deadline already expired before local dispatch",
			Service: service,
			Method:  method,
			Version: version,
			Outcome: OutcomeNotDispatched,
			Cause:   ErrDeadlineExceeded,
		}
	}
	out, rpcErr := s.executeUnaryCall(ctx, unaryDispatchParams{
		Service:          service,
		Method:           method,
		RequestedVersion: version,
		CallID:           1,
		HasWireDeadline:  hasDL,
		RemainingBudget:  time.Duration(remUs) * time.Microsecond,
		Transport:        "inproc",
		PeerAddr:         "inproc",
		Codec:            codec,
		Metadata:         md,
		Payload:          reqPayload,
		ReceivedAt:       time.Now(),
	})
	if rpcErr != nil {
		return nil, rpcErr
	}
	return out, nil
}

// CallLocalTyped invokes a typed RPC method in-process and decodes the response into Resp.
func CallLocalTyped[Req any, Resp any](ctx context.Context, s *Server, service, method, version string, req Req, md Metadata) (Resp, error) {
	var zero Resp
	codec, _ := s.codecs.ByID(CodecIDJSON)
	rawReq, err := codec.Marshal(req)
	if err != nil {
		return zero, &RPCError{
			Code:    CodeInvalidArgument,
			Message: "marshal local request: " + err.Error(),
			Service: service,
			Method:  method,
			Version: version,
			Outcome: OutcomeNotDispatched,
			Cause:   ErrInvalidArgument,
		}
	}
	out, err := s.CallLocal(ctx, service, method, version, rawReq, md)
	if err != nil {
		return zero, err
	}
	if out == nil || len(out.Payload) == 0 {
		return zero, nil
	}
	var resp Resp
	if err := codec.Unmarshal(out.Payload, &resp); err != nil {
		return zero, &RPCError{
			Code:    CodeInternal,
			Message: "unmarshal local response: " + err.Error(),
			Service: service,
			Method:  method,
			Version: version,
			Outcome: OutcomeAcknowledged,
			Cause:   ErrInternal,
		}
	}
	return resp, nil
}

// Drain transitions the Server to ServerStateDraining, sends FrameGoAway to all connected
// binary peers so they stop sending new calls on those connections, and rejects new incoming
// RPC calls while allowing in-flight calls to complete.
func (s *Server) Drain() {
	s.lifecycleMu.Lock()
	cur := s.State()
	if cur == ServerStateClosed || cur == ServerStateDraining {
		s.lifecycleMu.Unlock()
		return
	}
	s.state.Store(ServerStateDraining)
	s.lifecycleMu.Unlock()

	s.connsMu.Lock()
	conns := make([]*serverConn, 0, len(s.activeConns))
	for sc := range s.activeConns {
		conns = append(conns, sc)
	}
	s.connsMu.Unlock()

	for _, sc := range conns {
		if !sc.ready.Load() {
			_ = sc.closeConn()
			continue
		}
		_ = sc.sendFrame(WireFrame{
			WireVersion: WireVersion1,
			FrameType:   FrameGoAway,
			CallID:      sc.maxCallID.Load(),
			Payload:     []byte("server_draining"),
		})
	}
}

// Shutdown gracefully drains the server, closes owned listeners, waits for in-flight RPC calls
// up to ctx.Done() (or Limits.ShutdownDrainTimeout), and force-closes remaining connections if
// the deadline expires. Repeated calls to Shutdown are idempotent.
func (s *Server) Shutdown(ctx context.Context) error {
	s.Drain()

	s.lifecycleMu.Lock()
	ln := s.listener
	ownsLn := s.ownsListener
	s.listener = nil
	s.lifecycleMu.Unlock()

	wokeListener := false
	if ln != nil {
		if ownsLn {
			_ = ln.Close()
			wokeListener = true
		} else if dl, ok := ln.(interface{ SetDeadline(time.Time) error }); ok {
			_ = dl.SetDeadline(time.Now())
			wokeListener = true
		}
	}

	if ctx == nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.Background(), s.limits.ShutdownDrainTimeout)
		defer cancel()
	}

	doneCh := make(chan struct{})
	go func() {
		if wokeListener {
			s.acceptWg.Wait()
		}
		s.inFlightWg.Wait()
		close(doneCh)
	}()

	var shutErr error
	select {
	case <-doneCh:
	case <-ctx.Done():
		shutErr = ctx.Err()
	}

	s.lifecycleMu.Lock()
	s.state.Store(ServerStateClosed)
	s.lifecycleMu.Unlock()

	// Close all remaining active binary connections
	s.connsMu.Lock()
	conns := make([]*serverConn, 0, len(s.activeConns))
	for sc := range s.activeConns {
		conns = append(conns, sc)
	}
	s.connsMu.Unlock()

	for _, sc := range conns {
		_ = sc.closeConn()
	}
	return shutErr
}

// Close immediately closes owned listeners and active connections.
func (s *Server) Close() error {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	return s.Shutdown(ctx)
}
