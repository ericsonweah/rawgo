package unified

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// HitlessHandoffProtocolDomain is the domain-separation prefix bound into every
	// HMAC-SHA-256 challenge-response handshake before listener FDs are exported.
	HitlessHandoffProtocolDomain = "rawgo-hitless-v1"

	hitlessMinAuthSecretBytes = 16
	hitlessNonceBytes         = 32
	hitlessMaxControlFrameLen = 4096
)

// Drain transitions any attached DrainController to DRAINING, gracefully stops accepting new
// connections/datagrams on s, and waits within ctx for all active HTTP, WebSocket, custom TCP,
// and UDP in-flight work to finish cleanly.
func (s *Server) Drain(ctx context.Context) error {
	if s != nil {
		if dc := s.drainCtrl.Load(); dc != nil {
			dc.BeginDrain()
		}
	}
	return s.Shutdown(ctx)
}

// HitlessHandoffConfig configures the authenticated Unix-domain SCM_RIGHTS generation handoff coordinator.
type HitlessHandoffConfig struct {
	// SocketPath is the filesystem path for the 0600 Unix-domain ("unix") handoff socket.
	SocketPath string

	// AuthSecret is the shared HMAC-SHA-256 secret (mandatory >= 16 bytes) used to authenticate
	// a candidate successor process before any TCP or UDP listener file descriptor is exported.
	AuthSecret []byte

	// Generation identifies this predecessor Server instance (e.g. 1).
	Generation uint64

	// HandshakeTimeout bounds both the HMAC challenge-response exchange and waiting for the
	// successor's "READY\n" or "ABORT:<reason>\n" cutover verdict (default: 5s).
	HandshakeTimeout time.Duration

	// DrainTimeout bounds graceful predecessor drain when AutoDrainOnReadyAck triggers (default: ServerConfig.ShutdownTimeout or 10s).
	DrainTimeout time.Duration

	// AutoDrainOnReadyAck, when true, automatically triggers graceful s.Drain(drainCtx) in a
	// tracked background goroutine as soon as an authenticated successor sends "READY\n".
	AutoDrainOnReadyAck bool

	// RemoveStaleSocket permits unlinking a pre-existing Unix domain socket file at SocketPath
	// prior to binding (never unlinks regular files, directories, or symlinks).
	RemoveStaleSocket bool
}

// DefaultHitlessHandoffConfig returns a secure HitlessHandoffConfig with AutoDrainOnReadyAck enabled.
func DefaultHitlessHandoffConfig(socketPath string, authSecret []byte) HitlessHandoffConfig {
	return HitlessHandoffConfig{
		SocketPath:          socketPath,
		AuthSecret:          authSecret,
		Generation:          1,
		HandshakeTimeout:    5 * time.Second,
		DrainTimeout:        10 * time.Second,
		AutoDrainOnReadyAck: true,
		RemoveStaleSocket:   true,
	}
}

// Validate checks mandatory security and path invariants on HitlessHandoffConfig.
func (cfg *HitlessHandoffConfig) Validate() error {
	if cfg == nil {
		return &UnifiedError{Code: ErrCodeInvalidConfig, Transport: "unix", Message: "nil HitlessHandoffConfig"}
	}
	if strings.TrimSpace(cfg.SocketPath) == "" {
		return &UnifiedError{Code: ErrCodeInvalidConfig, Transport: "unix", Message: "HitlessHandoffConfig.SocketPath must not be empty"}
	}
	if len(cfg.AuthSecret) < hitlessMinAuthSecretBytes {
		return &UnifiedError{
			Code:      ErrCodeInvalidConfig,
			Transport: "unix",
			Addr:      cfg.SocketPath,
			Message:   fmt.Sprintf("HitlessHandoffConfig.AuthSecret must be at least %d bytes (got %d)", hitlessMinAuthSecretBytes, len(cfg.AuthSecret)),
		}
	}
	if cfg.HandshakeTimeout < 0 || cfg.DrainTimeout < 0 {
		return &UnifiedError{Code: ErrCodeInvalidConfig, Transport: "unix", Addr: cfg.SocketPath, Message: "HitlessHandoffConfig timeouts must not be negative"}
	}
	return nil
}

// HitlessHandoffSnapshot provides an atomic, thread-safe point-in-time view of coordinator state and counters.
type HitlessHandoffSnapshot struct {
	SocketPath              string `json:"socket_path"`
	Generation              uint64 `json:"generation"`
	CompletedHandoffs       uint64 `json:"completed_handoffs"`
	AbortedHandoffs         uint64 `json:"aborted_handoffs"`
	RejectedAuthAttempts    uint64 `json:"rejected_auth_attempts"`
	LastSuccessorGeneration uint64 `json:"last_successor_generation"`
	DrainingTriggered       bool   `json:"draining_triggered"`
	LastAbortReason         string `json:"last_abort_reason,omitempty"`
}

type hitlessChallengeFrame struct {
	Protocol       string `json:"protocol"`
	Generation     uint64 `json:"generation"`
	Addr           string `json:"addr"`
	Port           int    `json:"port"`
	ServerNonceHex string `json:"server_nonce_hex"`
}

type hitlessAuthResponseFrame struct {
	SuccessorGeneration uint64 `json:"successor_generation"`
	ClientNonceHex      string `json:"client_nonce_hex"`
	HMACHex             string `json:"hmac_hex"`
}

// HitlessHandoffCoordinator serves the authenticated Unix-domain SCM_RIGHTS socket handoff protocol
// on behalf of a live predecessor unified.Server.
type HitlessHandoffCoordinator struct {
	srv                 *Server
	socketPath          string
	authSecret          []byte
	generation          uint64
	handshakeTimeout    time.Duration
	drainTimeout        time.Duration
	autoDrainOnReadyAck bool

	unixLn *net.UnixListener

	completedHandoffs       atomic.Uint64
	abortedHandoffs         atomic.Uint64
	rejectedAuthAttempts    atomic.Uint64
	lastSuccessorGeneration atomic.Uint64
	drainingTriggered       atomic.Bool
	closed                  atomic.Bool

	cutoverMu sync.Mutex
	stateMu   sync.RWMutex
	abortNote string
	drainErr  error

	connSem        chan struct{}
	closedCh       chan struct{}
	drainTriggered chan struct{}
	drainTrigOnce  sync.Once
	drainDoneCh    chan struct{}
	drainDoneOnce  sync.Once
	closeOnce      sync.Once
	wg             sync.WaitGroup
	drainWG        sync.WaitGroup
}

// HitlessHandoffServer aliases HitlessHandoffCoordinator for caller naming symmetry.
type HitlessHandoffServer = HitlessHandoffCoordinator

// StartHitlessHandoffCoordinator binds a 0600 Unix-domain listener at cfg.SocketPath and starts
// serving authenticated SCM_RIGHTS listener handoffs for s.
func (s *Server) StartHitlessHandoffCoordinator(ctx context.Context, cfg HitlessHandoffConfig) (*HitlessHandoffCoordinator, error) {
	if s == nil {
		return nil, &UnifiedError{Code: ErrCodeInvalidConfig, Transport: "unix", Message: "nil Server in StartHitlessHandoffCoordinator"}
	}
	if s.closed.Load() || s.draining.Load() {
		return nil, ErrServerClosed
	}
	if !s.started.Load() {
		return nil, &UnifiedError{
			Code:      ErrCodeInvalidConfig,
			Transport: "unix",
			Message:   "Server must be started before StartHitlessHandoffCoordinator",
		}
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	if ctx == nil {
		ctx = context.Background()
	}

	socketPath := filepath.Clean(strings.TrimSpace(cfg.SocketPath))
	parentDir := filepath.Dir(socketPath)
	if err := os.MkdirAll(parentDir, 0o700); err != nil {
		return nil, &UnifiedError{
			Code:      ErrCodeBindFailed,
			Transport: "unix",
			Addr:      socketPath,
			Message:   "failed creating parent directory for handoff socket",
			Cause:     err,
		}
	}

	if st, statErr := os.Lstat(socketPath); statErr == nil {
		if st.Mode()&os.ModeSocket == 0 {
			return nil, &UnifiedError{
				Code:      ErrCodeBindFailed,
				Transport: "unix",
				Addr:      socketPath,
				Message:   "handoff SocketPath already exists and is not a Unix domain socket",
			}
		}
		if !cfg.RemoveStaleSocket && !isOwnedDirectoryPlatform(parentDir) {
			return nil, &UnifiedError{
				Code:      ErrCodeBindFailed,
				Transport: "unix",
				Addr:      socketPath,
				Message:   "stale Unix socket exists and neither RemoveStaleSocket nor owned 0700 parent directory applies",
			}
		}
		if rmErr := os.Remove(socketPath); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
			return nil, &UnifiedError{
				Code:      ErrCodeBindFailed,
				Transport: "unix",
				Addr:      socketPath,
				Message:   "failed removing stale Unix handoff socket",
				Cause:     rmErr,
			}
		}
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return nil, &UnifiedError{
			Code:      ErrCodeBindFailed,
			Transport: "unix",
			Addr:      socketPath,
			Message:   "failed inspecting Unix handoff socket path",
			Cause:     statErr,
		}
	}

	unixAddr := &net.UnixAddr{Name: socketPath, Net: "unix"}
	unixLn, err := net.ListenUnix("unix", unixAddr)
	if err != nil {
		return nil, &UnifiedError{
			Code:      ErrCodeBindFailed,
			Transport: "unix",
			Addr:      socketPath,
			Message:   "failed binding Unix domain handoff listener",
			Cause:     err,
		}
	}
	unixLn.SetUnlinkOnClose(true)
	if err := os.Chmod(socketPath, 0o600); err != nil {
		_ = unixLn.Close()
		_ = os.Remove(socketPath)
		return nil, &UnifiedError{
			Code:      ErrCodeBindFailed,
			Transport: "unix",
			Addr:      socketPath,
			Message:   "failed enforcing 0600 permissions on Unix handoff socket",
			Cause:     err,
		}
	}

	hsTimeout := cfg.HandshakeTimeout
	if hsTimeout <= 0 {
		hsTimeout = 5 * time.Second
	}
	drainTimeout := cfg.DrainTimeout
	if drainTimeout <= 0 {
		drainTimeout = s.cfg.ShutdownTimeout
		if drainTimeout <= 0 {
			drainTimeout = 10 * time.Second
		}
	}

	secretCopy := make([]byte, len(cfg.AuthSecret))
	copy(secretCopy, cfg.AuthSecret)

	coord := &HitlessHandoffCoordinator{
		srv:                 s,
		socketPath:          socketPath,
		authSecret:          secretCopy,
		generation:          cfg.Generation,
		handshakeTimeout:    hsTimeout,
		drainTimeout:        drainTimeout,
		autoDrainOnReadyAck: cfg.AutoDrainOnReadyAck,
		unixLn:              unixLn,
		connSem:             make(chan struct{}, 16),
		closedCh:            make(chan struct{}),
		drainTriggered:      make(chan struct{}),
		drainDoneCh:         make(chan struct{}),
	}

	coord.wg.Add(1)
	go coord.acceptLoop()

	go func() {
		select {
		case <-ctx.Done():
			_ = coord.Close()
		case <-s.serveDoneCh:
			_ = coord.Close()
		case <-coord.closedCh:
		}
	}()

	return coord, nil
}

// SocketPath returns the bound Unix-domain socket path.
func (c *HitlessHandoffCoordinator) SocketPath() string {
	if c == nil {
		return ""
	}
	return c.socketPath
}

// Snapshot returns an atomic point-in-time snapshot of handoff coordinator telemetry.
func (c *HitlessHandoffCoordinator) Snapshot() HitlessHandoffSnapshot {
	if c == nil {
		return HitlessHandoffSnapshot{}
	}
	c.stateMu.RLock()
	lastAbort := c.abortNote
	c.stateMu.RUnlock()

	return HitlessHandoffSnapshot{
		SocketPath:              c.socketPath,
		Generation:              c.generation,
		CompletedHandoffs:       c.completedHandoffs.Load(),
		AbortedHandoffs:         c.abortedHandoffs.Load(),
		RejectedAuthAttempts:    c.rejectedAuthAttempts.Load(),
		LastSuccessorGeneration: c.lastSuccessorGeneration.Load(),
		DrainingTriggered:       c.drainingTriggered.Load(),
		LastAbortReason:         lastAbort,
	}
}

// WaitDrain blocks until an auto-triggered predecessor drain completes (or ctx expires).
func (c *HitlessHandoffCoordinator) WaitDrain(ctx context.Context) error {
	if c == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	select {
	case <-c.drainTriggered:
	case <-ctx.Done():
		return ctx.Err()
	}
	select {
	case <-c.drainDoneCh:
		c.stateMu.RLock()
		err := c.drainErr
		c.stateMu.RUnlock()
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Close stops accepting new handoff connections, cleans up the Unix socket file, and waits
// for active handshake goroutines to exit. Safe to call multiple times.
func (c *HitlessHandoffCoordinator) Close() error {
	if c == nil {
		return nil
	}
	var closeErr error
	c.closeOnce.Do(func() {
		c.closed.Store(true)
		close(c.closedCh)
		if c.unixLn != nil {
			closeErr = c.unixLn.Close()
		}
		if st, err := os.Lstat(c.socketPath); err == nil && st.Mode()&os.ModeSocket != 0 {
			_ = os.Remove(c.socketPath)
		}
	})
	c.wg.Wait()
	return closeErr
}

func (c *HitlessHandoffCoordinator) acceptLoop() {
	defer c.wg.Done()
	for {
		uConn, err := c.unixLn.AcceptUnix()
		if err != nil {
			if c.closed.Load() || errors.Is(err, net.ErrClosed) {
				return
			}
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				time.Sleep(5 * time.Millisecond)
				continue
			}
			return
		}
		if c.closed.Load() {
			_ = uConn.Close()
			return
		}
		select {
		case c.connSem <- struct{}{}:
			c.wg.Add(1)
			go func(conn *net.UnixConn) {
				defer c.wg.Done()
				defer func() { <-c.connSem }()
				c.handleUnixConn(conn)
			}(uConn)
		default:
			_ = uConn.Close()
		}
	}
}

func (c *HitlessHandoffCoordinator) handleUnixConn(unixConn *net.UnixConn) {
	defer func() {
		_ = unixConn.Close()
	}()

	_ = unixConn.SetDeadline(time.Now().Add(c.handshakeTimeout))

	// 1. Send random 32-byte server challenge nonce + predecessor metadata JSON.
	var serverNonce [hitlessNonceBytes]byte
	if _, err := io.ReadFull(rand.Reader, serverNonce[:]); err != nil {
		return
	}
	challenge := hitlessChallengeFrame{
		Protocol:       HitlessHandoffProtocolDomain,
		Generation:     c.generation,
		Addr:           c.srv.Addr(),
		Port:           c.srv.Port(),
		ServerNonceHex: hex.EncodeToString(serverNonce[:]),
	}
	if err := writeHitlessJSONFrame(unixConn, challenge); err != nil {
		return
	}

	// 2. Read successor authentication response & verify HMAC-SHA-256 in constant time BEFORE exporting FDs.
	var resp hitlessAuthResponseFrame
	readBytes, err := readHitlessJSONFrame(unixConn, &resp)
	if err != nil {
		if readBytes > 0 {
			c.rejectedAuthAttempts.Add(1)
		}
		return
	}
	clientNonce, nonceErr := hex.DecodeString(resp.ClientNonceHex)
	gotMAC, macErr := hex.DecodeString(resp.HMACHex)
	if nonceErr != nil || len(clientNonce) != hitlessNonceBytes || macErr != nil || len(gotMAC) != sha256.Size {
		c.rejectedAuthAttempts.Add(1)
		return
	}

	expectedMAC := computeHitlessHandoffHMAC(c.authSecret, serverNonce[:], clientNonce, resp.SuccessorGeneration)
	if !hmac.Equal(gotMAC, expectedMAC) {
		c.rejectedAuthAttempts.Add(1)
		return
	}

	// 3. Authenticated! Serialize cutover, duplicate listener FDs, transmit via SCM_RIGHTS, and close local copies immediately.
	c.cutoverMu.Lock()
	defer c.cutoverMu.Unlock()

	if c.drainingTriggered.Load() || c.srv.IsDraining() || c.srv.closed.Load() {
		return
	}

	tcpFile, udpFile, expErr := c.srv.ExportListenerFiles()
	if expErr != nil {
		return
	}
	sendErr := SendListenersUnix(unixConn, tcpFile, udpFile)
	if tcpFile != nil {
		_ = tcpFile.Close()
	}
	if udpFile != nil {
		_ = udpFile.Close()
	}
	if sendErr != nil {
		return
	}

	c.lastSuccessorGeneration.Store(resp.SuccessorGeneration)

	// 4. Wait up to HandshakeTimeout for successor cutover verdict line ("READY\n" or "ABORT:<reason>\n").
	_ = unixConn.SetReadDeadline(time.Now().Add(c.handshakeTimeout))
	verdictLine, vErr := ReadLineHelper(unixConn, 1024)
	if vErr != nil {
		c.recordAbort("verdict read failed: " + vErr.Error())
		return
	}

	if verdictLine == "READY" {
		c.completedHandoffs.Add(1)
		triggerDrain := c.autoDrainOnReadyAck && c.drainingTriggered.CompareAndSwap(false, true)
		if triggerDrain {
			if dc := c.srv.drainCtrl.Load(); dc != nil {
				dc.BeginDrain()
			}
			c.drainTrigOnce.Do(func() {
				close(c.drainTriggered)
			})
		}

		_ = unixConn.SetWriteDeadline(time.Now().Add(c.handshakeTimeout))
		_, _ = unixConn.Write([]byte("DRAINING\n"))

		if triggerDrain {
			c.drainWG.Add(1)
			go func() {
				defer c.drainWG.Done()
				drainCtx, cancel := context.WithTimeout(context.Background(), c.drainTimeout)
				defer cancel()
				dErr := c.srv.Drain(drainCtx)
				c.stateMu.Lock()
				c.drainErr = dErr
				c.stateMu.Unlock()
				c.drainDoneOnce.Do(func() {
					close(c.drainDoneCh)
				})
			}()
		}
		return
	}

	reason := verdictLine
	if strings.HasPrefix(verdictLine, "ABORT:") {
		reason = strings.TrimSpace(strings.TrimPrefix(verdictLine, "ABORT:"))
	}
	if reason == "" {
		reason = "successor aborted handoff"
	}
	c.recordAbort(reason)
}

func (c *HitlessHandoffCoordinator) recordAbort(reason string) {
	c.abortedHandoffs.Add(1)
	c.stateMu.Lock()
	c.abortNote = reason
	c.stateMu.Unlock()
}

// HitlessInheritedSession holds inherited predecessor TCP/UDP listener FDs and the open control
// channel used by the successor generation to commit ("READY\n") or roll back ("ABORT:<reason>\n").
type HitlessInheritedSession struct {
	PredecessorGeneration uint64
	PredecessorAddr       string
	PredecessorPort       int
	TCPFile               *os.File
	UDPFile               *os.File

	unixConn    *net.UnixConn
	timeout     time.Duration
	filesOnce   sync.Once
	connOnce    sync.Once
	verdictMu   sync.Mutex
	verdictSent bool
}

// InheritHitlessListeners connects to a predecessor's HitlessHandoffCoordinator Unix socket,
// completes the mutual-nonce HMAC-SHA-256 authentication challenge, and receives duplicated
// TCP and UDP listener file descriptors via kernel SCM_RIGHTS.
func InheritHitlessListeners(
	ctx context.Context,
	socketPath string,
	authSecret []byte,
	successorGen uint64,
	timeout time.Duration,
) (*HitlessInheritedSession, error) {
	cleanPath := filepath.Clean(strings.TrimSpace(socketPath))
	if cleanPath == "" || strings.TrimSpace(socketPath) == "" {
		return nil, &UnifiedError{Code: ErrCodeInvalidConfig, Transport: "unix", Message: "InheritHitlessListeners requires a non-empty socketPath"}
	}
	if len(authSecret) < hitlessMinAuthSecretBytes {
		return nil, &UnifiedError{
			Code:      ErrCodeInvalidConfig,
			Transport: "unix",
			Addr:      cleanPath,
			Message:   fmt.Sprintf("InheritHitlessListeners requires authSecret >= %d bytes (got %d)", hitlessMinAuthSecretBytes, len(authSecret)),
		}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if timeout <= 0 {
		timeout = 5 * time.Second
	}

	dialer := net.Dialer{Timeout: timeout}
	rawConn, err := dialer.DialContext(ctx, "unix", cleanPath)
	if err != nil {
		return nil, &UnifiedError{
			Code:      ErrCodeBindFailed,
			Transport: "unix",
			Addr:      cleanPath,
			Message:   "failed dialing Unix handoff coordinator socket",
			Cause:     err,
		}
	}
	unixConn, ok := rawConn.(*net.UnixConn)
	if !ok {
		_ = rawConn.Close()
		return nil, &UnifiedError{Code: ErrCodeBindFailed, Transport: "unix", Addr: cleanPath, Message: "dialed connection is not *net.UnixConn"}
	}

	deadline := time.Now().Add(timeout)
	if dl, hasDL := ctx.Deadline(); hasDL && dl.Before(deadline) {
		deadline = dl
	}
	_ = unixConn.SetDeadline(deadline)

	// 1. Read predecessor challenge + metadata.
	var challenge hitlessChallengeFrame
	if _, err := readHitlessJSONFrame(unixConn, &challenge); err != nil {
		_ = unixConn.Close()
		return nil, &UnifiedError{
			Code:      ErrCodeBindFailed,
			Transport: "unix",
			Addr:      cleanPath,
			Message:   "failed reading predecessor hitless handoff challenge",
			Cause:     err,
		}
	}
	if challenge.Protocol != HitlessHandoffProtocolDomain {
		_ = unixConn.Close()
		return nil, &UnifiedError{
			Code:      ErrCodeInvalidConfig,
			Transport: "unix",
			Addr:      cleanPath,
			Message:   fmt.Sprintf("unsupported hitless handoff protocol %q", challenge.Protocol),
		}
	}
	serverNonce, err := hex.DecodeString(challenge.ServerNonceHex)
	if err != nil || len(serverNonce) != hitlessNonceBytes {
		_ = unixConn.Close()
		return nil, &UnifiedError{Code: ErrCodeInvalidConfig, Transport: "unix", Addr: cleanPath, Message: "invalid server challenge nonce"}
	}

	// 2. Generate 32-byte client nonce & transmit HMAC-SHA-256 response.
	var clientNonce [hitlessNonceBytes]byte
	if _, err := io.ReadFull(rand.Reader, clientNonce[:]); err != nil {
		_ = unixConn.Close()
		return nil, &UnifiedError{Code: ErrCodeBindFailed, Transport: "unix", Addr: cleanPath, Message: "failed generating client nonce", Cause: err}
	}
	mac := computeHitlessHandoffHMAC(authSecret, serverNonce, clientNonce[:], successorGen)
	resp := hitlessAuthResponseFrame{
		SuccessorGeneration: successorGen,
		ClientNonceHex:      hex.EncodeToString(clientNonce[:]),
		HMACHex:             hex.EncodeToString(mac),
	}
	if err := writeHitlessJSONFrame(unixConn, resp); err != nil {
		_ = unixConn.Close()
		return nil, &UnifiedError{Code: ErrCodeBindFailed, Transport: "unix", Addr: cleanPath, Message: "failed sending hitless auth response", Cause: err}
	}

	// 3. Receive duplicated TCP & UDP listener FDs via SCM_RIGHTS.
	// If authentication failed, the predecessor immediately closed unixConn without sending SCM_RIGHTS.
	tcpFile, udpFile, recvErr := RecvListenersUnix(unixConn)
	if recvErr != nil {
		_ = unixConn.Close()
		return nil, &UnifiedError{
			Code:      ErrCodeHandoffAuthFailed,
			Transport: "unix",
			Addr:      cleanPath,
			Message:   "hitless handoff rejected before FD export (authentication failed or predecessor unavailable)",
			Cause:     recvErr,
		}
	}

	// Clear temporary handshake deadline while successor initializes routes/migrations before SignalReady/Abort.
	_ = unixConn.SetDeadline(time.Time{})

	return &HitlessInheritedSession{
		PredecessorGeneration: challenge.Generation,
		PredecessorAddr:       challenge.Addr,
		PredecessorPort:       challenge.Port,
		TCPFile:               tcpFile,
		UDPFile:               udpFile,
		unixConn:              unixConn,
		timeout:               timeout,
	}, nil
}

func (s *HitlessInheritedSession) closeInheritedFiles() {
	if s == nil {
		return
	}
	s.filesOnce.Do(func() {
		if s.TCPFile != nil {
			_ = s.TCPFile.Close()
		}
		if s.UDPFile != nil {
			_ = s.UDPFile.Close()
		}
	})
}

func (s *HitlessInheritedSession) closeUnixConn() error {
	if s == nil || s.unixConn == nil {
		return nil
	}
	var err error
	s.connOnce.Do(func() {
		err = s.unixConn.Close()
	})
	return err
}

// StartServer starts srv on the inherited TCP and UDP listener descriptors and releases the
// session's intermediate *os.File handles once srv has duplicated them into net.Listener / net.PacketConn.
func (s *HitlessInheritedSession) StartServer(ctx context.Context, srv *Server) error {
	if s == nil {
		return &UnifiedError{Code: ErrCodeInvalidConfig, Transport: "unix", Message: "nil HitlessInheritedSession"}
	}
	if srv == nil {
		return &UnifiedError{Code: ErrCodeInvalidConfig, Transport: "unix", Message: "nil Server passed to HitlessInheritedSession.StartServer"}
	}
	if err := srv.StartInheritedFiles(ctx, s.TCPFile, s.UDPFile, true); err != nil {
		return err
	}
	s.closeInheritedFiles()
	return nil
}

// SignalReady notifies the predecessor coordinator ("READY\n") that the successor generation is
// healthy and actively serving on the inherited sockets, awaits the predecessor's "DRAINING\n"
// acknowledgment, and closes the handoff session cleanly.
func (s *HitlessInheritedSession) SignalReady() error {
	if s == nil {
		return &UnifiedError{Code: ErrCodeInvalidConfig, Transport: "unix", Message: "nil HitlessInheritedSession"}
	}
	s.verdictMu.Lock()
	defer s.verdictMu.Unlock()
	if s.verdictSent {
		return &UnifiedError{Code: ErrCodeInvalidConfig, Transport: "unix", Message: "hitless handoff session verdict already sent"}
	}
	s.verdictSent = true
	defer func() {
		s.closeInheritedFiles()
		_ = s.closeUnixConn()
	}()

	_ = s.unixConn.SetDeadline(time.Now().Add(s.timeout))
	if _, err := s.unixConn.Write([]byte("READY\n")); err != nil {
		return &UnifiedError{Code: ErrCodeBindFailed, Transport: "unix", Message: "failed writing READY verdict", Cause: err}
	}
	ack, err := ReadLineHelper(s.unixConn, 256)
	if err != nil {
		return &UnifiedError{Code: ErrCodeBindFailed, Transport: "unix", Message: "failed awaiting predecessor DRAINING ack", Cause: err}
	}
	if ack != "DRAINING" {
		return &UnifiedError{Code: ErrCodeBindFailed, Transport: "unix", Message: fmt.Sprintf("unexpected predecessor handoff ack %q", ack)}
	}
	return nil
}

// Abort closes the inherited TCP/UDP listener file descriptors and sends "ABORT:<reason>\n"
// to the predecessor coordinator so the predecessor remains live with zero downtime.
func (s *HitlessInheritedSession) Abort(reason string) error {
	if s == nil {
		return &UnifiedError{Code: ErrCodeInvalidConfig, Transport: "unix", Message: "nil HitlessInheritedSession"}
	}
	s.verdictMu.Lock()
	defer s.verdictMu.Unlock()
	if s.verdictSent {
		s.closeInheritedFiles()
		_ = s.closeUnixConn()
		return nil
	}
	s.verdictSent = true
	s.closeInheritedFiles()
	defer func() {
		_ = s.closeUnixConn()
	}()

	cleanReason := strings.NewReplacer("\r", " ", "\n", " ").Replace(strings.TrimSpace(reason))
	if cleanReason == "" {
		cleanReason = "aborted"
	}
	_ = s.unixConn.SetWriteDeadline(time.Now().Add(s.timeout))
	if _, err := s.unixConn.Write([]byte("ABORT:" + cleanReason + "\n")); err != nil {
		return &UnifiedError{Code: ErrCodeBindFailed, Transport: "unix", Message: "failed writing ABORT verdict", Cause: err}
	}
	return nil
}

// Close releases any remaining inherited file descriptors and closes the Unix control socket.
func (s *HitlessInheritedSession) Close() error {
	if s == nil {
		return nil
	}
	s.closeInheritedFiles()
	return s.closeUnixConn()
}

func computeHitlessHandoffHMAC(secret, serverNonce, clientNonce []byte, successorGen uint64) []byte {
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(HitlessHandoffProtocolDomain))
	mac.Write(serverNonce)
	mac.Write(clientNonce)
	var genBuf [8]byte
	binary.BigEndian.PutUint64(genBuf[:], successorGen)
	mac.Write(genBuf[:])
	return mac.Sum(nil)
}

func writeHitlessJSONFrame(w io.Writer, v any) error {
	payload, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if len(payload) == 0 || len(payload) > hitlessMaxControlFrameLen {
		return errors.New("unified: hitless control frame exceeds maximum length")
	}
	buf := make([]byte, 4+len(payload))
	binary.BigEndian.PutUint32(buf[0:4], uint32(len(payload)))
	copy(buf[4:], payload)
	_, err = w.Write(buf)
	return err
}

func readHitlessJSONFrame(r io.Reader, dst any) (int, error) {
	var hdr [4]byte
	nHdr, err := io.ReadFull(r, hdr[:])
	if err != nil {
		return nHdr, err
	}
	frameLen := binary.BigEndian.Uint32(hdr[:])
	if frameLen == 0 || frameLen > hitlessMaxControlFrameLen {
		return nHdr, fmt.Errorf("unified: invalid hitless control frame length %d", frameLen)
	}
	payload := make([]byte, frameLen)
	nBody, err := io.ReadFull(r, payload)
	if err != nil {
		return nHdr + nBody, err
	}
	if err := json.Unmarshal(payload, dst); err != nil {
		return nHdr + nBody, err
	}
	return nHdr + nBody, nil
}
