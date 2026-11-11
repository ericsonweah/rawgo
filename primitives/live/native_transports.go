package live

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var (
	// ErrNativeTCPFrameTooLarge is returned when a length-prefixed TCP frame header
	// declares zero bytes or exceeds the configured MaxFrameBytes limit.
	ErrNativeTCPFrameTooLarge = errors.New("live: native tcp frame exceeds maximum allowed size")

	// ErrNativeTCPAuthRequired is returned when a native TCP client sends a mount,
	// action, or room operation before completing the initial auth handshake.
	ErrNativeTCPAuthRequired = errors.New("live: native tcp authentication handshake required")

	// ErrNativeTCPInvalidToken is returned when a native TCP auth token signature,
	// format, or expiration check fails.
	ErrNativeTCPInvalidToken = errors.New("live: invalid or expired native tcp auth token")

	// ErrUDPDatagramTooLarge is returned when a UDP telemetry datagram exceeds MaxDatagramBytes.
	ErrUDPDatagramTooLarge = errors.New("live: udp telemetry datagram exceeds maximum allowed size")

	// ErrUDPStateMutationForbidden is returned when a caller attempts to send a
	// state-changing Live message (mount, action, recovery_sync, join, leave) over UDP.
	ErrUDPStateMutationForbidden = errors.New("live: state-changing operations are forbidden over lossy UDP transport")

	// ErrUDPInvalidSignature is returned when a UDP telemetry packet fails HMAC-SHA256 verification.
	ErrUDPInvalidSignature = errors.New("live: invalid udp telemetry hmac signature")

	// ErrUDPReplayOrSkew is returned when a UDP telemetry packet timestamp falls outside
	// MaxClockSkew or reuses a previously observed Nonce.
	ErrUDPReplayOrSkew = errors.New("live: udp telemetry packet replay or clock skew rejected")
)

// NativeTCPAuthenticator verifies a native TCP client handshake token and resolves
// the authenticated Principal for the connection.
type NativeTCPAuthenticator func(ctx context.Context, token string, remoteAddr net.Addr) (Principal, error)

// NativeTCPConfig configures the length-prefixed native TCP transport for concrete
// non-browser native workloads (such as CLI/desktop operator terminals).
type NativeTCPConfig struct {
	// Authenticator verifies the mandatory first-frame {"v":2,"type":"auth","params":{"token":"..."}}
	// handshake. When nil, the Engine verifies tokens using VerifyHMACNativeTCPToken with Engine.cfg.Secret.
	Authenticator NativeTCPAuthenticator

	// MaxFrameBytes bounds the 4-byte big-endian length-prefixed JSON payload size.
	// Defaults to Engine.cfg.MaxMessageBytes (64 KiB).
	MaxFrameBytes int64

	// HandshakeTimeout bounds how long the server waits for the initial "auth" frame.
	// Defaults to 5s.
	HandshakeTimeout time.Duration

	// ReadTimeout bounds idle periods between client frames or heartbeats.
	// Defaults to Engine.cfg.ReadTimeout (60s).
	ReadTimeout time.Duration

	// WriteTimeout bounds individual length-prefixed frame writes.
	// Defaults to Engine.cfg.WriteTimeout (10s).
	WriteTimeout time.Duration
}

// IssueHMACNativeTCPToken mints an HMAC-SHA256 authenticated token binding SessionID,
// UserID, TenantID, Roles, and expiration timestamp for native TCP client handshakes.
func IssueHMACNativeTCPToken(secret []byte, p Principal, ttl time.Duration, now time.Time) (string, error) {
	if len(secret) < 16 {
		return "", errors.New("live: secret must be at least 16 bytes")
	}
	if strings.TrimSpace(p.SessionID) == "" || strings.TrimSpace(p.UserID) == "" {
		return "", errors.New("live: native tcp token requires non-empty SessionID and UserID")
	}
	if ttl <= 0 {
		ttl = 15 * time.Minute
	}
	if now.IsZero() {
		now = time.Now()
	}
	claims := map[string]any{
		"sid":   p.SessionID,
		"uid":   p.UserID,
		"tid":   p.TenantID,
		"roles": p.Roles,
		"exp":   now.Add(ttl).UnixMilli(),
	}
	rawJSON, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	payloadB64 := base64.RawURLEncoding.EncodeToString(rawJSON)
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write([]byte("rawgo-live-native-tcp-v2:"))
	_, _ = mac.Write([]byte(payloadB64))
	sigB64 := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return payloadB64 + "." + sigB64, nil
}

// VerifyHMACNativeTCPToken validates a token minted by IssueHMACNativeTCPToken and
// returns the authenticated Principal.
func VerifyHMACNativeTCPToken(secret []byte, token string, now time.Time) (Principal, error) {
	parts := strings.Split(strings.TrimSpace(token), ".")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return Principal{}, ErrNativeTCPInvalidToken
	}
	sigBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return Principal{}, ErrNativeTCPInvalidToken
	}
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write([]byte("rawgo-live-native-tcp-v2:"))
	_, _ = mac.Write([]byte(parts[0]))
	if !hmac.Equal(sigBytes, mac.Sum(nil)) {
		return Principal{}, ErrNativeTCPInvalidToken
	}
	rawJSON, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return Principal{}, ErrNativeTCPInvalidToken
	}
	var claims struct {
		SID   string   `json:"sid"`
		UID   string   `json:"uid"`
		TID   string   `json:"tid"`
		Roles []string `json:"roles"`
		Exp   int64    `json:"exp"`
	}
	if err := json.Unmarshal(rawJSON, &claims); err != nil {
		return Principal{}, ErrNativeTCPInvalidToken
	}
	if now.IsZero() {
		now = time.Now()
	}
	if claims.SID == "" || claims.UID == "" || now.UnixMilli() > claims.Exp {
		return Principal{}, ErrNativeTCPInvalidToken
	}
	return Principal{
		SessionID: claims.SID,
		UserID:    claims.UID,
		TenantID:  claims.TID,
		Roles:     claims.Roles,
	}, nil
}

// WriteLengthPrefixedEnvelope encodes env as JSON prefixed by a 4-byte unsigned big-endian
// byte length header (uint32) and writes it atomically to w.
func WriteLengthPrefixedEnvelope(w io.Writer, env Envelope, maxFrameBytes int64) error {
	if env.Version == 0 {
		env.Version = ProtocolVersion
	}
	raw, err := json.Marshal(env)
	if err != nil {
		return err
	}
	if maxFrameBytes <= 0 {
		maxFrameBytes = 64 << 10
	}
	if int64(len(raw)) == 0 || int64(len(raw)) > maxFrameBytes {
		return ErrNativeTCPFrameTooLarge
	}
	buf := make([]byte, 4+len(raw))
	binary.BigEndian.PutUint32(buf[:4], uint32(len(raw)))
	copy(buf[4:], raw)
	_, err = w.Write(buf)
	return err
}

// ReadLengthPrefixedEnvelope reads a 4-byte unsigned big-endian length header from r,
// enforces maxFrameBytes before allocating the payload buffer, and unmarshals the JSON Envelope.
func ReadLengthPrefixedEnvelope(r io.Reader, maxFrameBytes int64) (Envelope, error) {
	if maxFrameBytes <= 0 {
		maxFrameBytes = 64 << 10
	}
	var hdr [4]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return Envelope{}, err
	}
	frameLen := int64(binary.BigEndian.Uint32(hdr[:]))
	if frameLen <= 0 || frameLen > maxFrameBytes {
		return Envelope{}, ErrNativeTCPFrameTooLarge
	}
	payload := make([]byte, frameLen)
	if _, err := io.ReadFull(r, payload); err != nil {
		return Envelope{}, err
	}
	var env Envelope
	if err := json.Unmarshal(payload, &env); err != nil {
		return Envelope{}, err
	}
	return env, nil
}

// ServeNativeTCP accepts connections on ln and dispatches each connection to HandleNativeTCPConn
// until ctx is cancelled, ln is closed, or Engine.Shutdown is called.
func (e *Engine) ServeNativeTCP(ctx context.Context, ln net.Listener, cfg NativeTCPConfig) error {
	if ln == nil {
		return errors.New("live: nil net.Listener")
	}
	var wg sync.WaitGroup
	defer wg.Wait()

	go func() {
		select {
		case <-ctx.Done():
			_ = ln.Close()
		case <-e.closeCh:
			_ = ln.Close()
		}
	}()

	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil || e.closed.Load() || errors.Is(err, net.ErrClosed) {
				return nil
			}
			return err
		}
		wg.Add(1)
		go func(c net.Conn) {
			defer wg.Done()
			e.HandleNativeTCPConn(ctx, c, cfg)
		}(conn)
	}
}

// HandleNativeTCPConn serves a single native TCP client connection using 4-byte big-endian
// length-prefixed Protocol v2 JSON frames and a mandatory first-frame authentication handshake.
func (e *Engine) HandleNativeTCPConn(ctx context.Context, conn net.Conn, cfg NativeTCPConfig) {
	defer func() { _ = conn.Close() }()
	if e.closed.Load() {
		return
	}

	maxFrame := cfg.MaxFrameBytes
	if maxFrame <= 0 {
		maxFrame = e.cfg.MaxMessageBytes
	}
	if maxFrame <= 0 {
		maxFrame = 64 << 10
	}
	hsTimeout := cfg.HandshakeTimeout
	if hsTimeout <= 0 {
		hsTimeout = 5 * time.Second
	}
	readTimeout := cfg.ReadTimeout
	if readTimeout <= 0 {
		readTimeout = e.cfg.ReadTimeout
	}
	writeTimeout := cfg.WriteTimeout
	if writeTimeout <= 0 {
		writeTimeout = e.cfg.WriteTimeout
	}

	maxOutboundFrame := maxFrame * 8
	if maxOutboundFrame < 256<<10 {
		maxOutboundFrame = 256 << 10
	}

	var writeMu sync.Mutex
	writeFrame := func(env Envelope) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		if writeTimeout > 0 {
			_ = conn.SetWriteDeadline(time.Now().Add(writeTimeout))
		}
		return WriteLengthPrefixedEnvelope(conn, env, maxOutboundFrame)
	}

	// Step 1: Mandatory authentication handshake within HandshakeTimeout
	_ = conn.SetReadDeadline(time.Now().Add(hsTimeout))
	firstEnv, err := ReadLengthPrefixedEnvelope(conn, maxFrame)
	if err != nil {
		if errors.Is(err, ErrNativeTCPFrameTooLarge) {
			e.recordSecurityReject("tcp_frame_too_large", err, nil)
			_ = writeFrame(Envelope{
				Version:   ProtocolVersion,
				Type:      "ack",
				Status:    "error",
				ErrorCode: "frame_too_large",
				Error:     "Frame exceeds maximum allowed byte length.",
			})
		}
		return
	}
	if firstEnv.Type != "auth" {
		e.recordSecurityReject("tcp_unauthenticated_frame", ErrNativeTCPAuthRequired, nil)
		_ = writeFrame(Envelope{
			Version:   ProtocolVersion,
			Type:      "ack",
			ID:        firstEnv.ID,
			ActionID:  firstEnv.ActionID,
			Status:    "error",
			ErrorCode: "unauthorized",
			Error:     "Authentication handshake required before Live session operations.",
		})
		return
	}

	token := ""
	if firstEnv.Params != nil {
		if s, ok := firstEnv.Params["token"].(string); ok {
			token = strings.TrimSpace(s)
		}
	}
	authFn := cfg.Authenticator
	if authFn == nil {
		authFn = func(_ context.Context, tok string, _ net.Addr) (Principal, error) {
			return VerifyHMACNativeTCPToken(e.cfg.Secret, tok, e.now())
		}
	}
	principal, err := authFn(ctx, token, conn.RemoteAddr())
	if err != nil || strings.TrimSpace(principal.SessionID) == "" || strings.TrimSpace(principal.UserID) == "" {
		if err == nil {
			err = ErrNativeTCPInvalidToken
		}
		e.recordSecurityReject("tcp_auth_failed", err, nil)
		_ = writeFrame(Envelope{
			Version:   ProtocolVersion,
			Type:      "ack",
			Status:    "error",
			ErrorCode: "unauthorized",
			Error:     "Invalid or expired native TCP authentication token.",
		})
		return
	}
	if err := e.validatePrincipalSession(ctx, principal); err != nil {
		e.sessionExpiredTotal.Add(1)
		e.recordSecurityReject("tcp_session_expired", err, nil)
		code, msg := SanitizeError(ErrSessionExpired)
		_ = writeFrame(Envelope{
			Version:   ProtocolVersion,
			Type:      "ack",
			Status:    "error",
			ErrorCode: code,
			Error:     msg,
		})
		return
	}

	sess, err := e.newClientSession("tcp", principal, nil)
	if err != nil {
		_ = writeFrame(Envelope{
			Version:   ProtocolVersion,
			Type:      "ack",
			Status:    "error",
			ErrorCode: "server_busy",
			Error:     "Maximum Live connections reached.",
		})
		return
	}
	sess.onRevoke = func(revEnv Envelope) {
		_ = writeFrame(revEnv)
	}
	sess.rawClose = func(_ uint16, _ string) {
		_ = conn.Close()
	}
	defer sess.closeSession("tcp_client_disconnected")

	// Acknowledge handshake
	if err := writeFrame(Envelope{
		Version:  ProtocolVersion,
		Type:     "ack",
		Status:   "authenticated",
		Sequence: e.seqCounter.Add(1),
	}); err != nil {
		return
	}

	// Dedicated writer + session heartbeat validation goroutine
	go func() {
		ticker := time.NewTicker(e.cfg.HeartbeatInterval)
		defer ticker.Stop()
		for {
			select {
			case <-sess.closedCh:
				return
			case env := <-sess.sendCh:
				if err := writeFrame(env); err != nil {
					sess.closeSession("tcp_write_error")
					return
				}
			case <-ticker.C:
				if err := e.validatePrincipalSession(sess.ctx, sess.principal); err != nil {
					e.sessionExpiredTotal.Add(1)
					code, msg := SanitizeError(ErrSessionExpired)
					_ = writeFrame(Envelope{
						Version:   ProtocolVersion,
						Type:      "event",
						Event:     "session_expired",
						Status:    "error",
						ErrorCode: code,
						Error:     msg,
					})
					sess.closeSessionWithCode(4401, "session_expired")
					return
				}
			}
		}
	}()

	// Frame reader loop
	for {
		if readTimeout > 0 {
			_ = conn.SetReadDeadline(time.Now().Add(readTimeout))
		}
		var hdr [4]byte
		if _, err := io.ReadFull(conn, hdr[:]); err != nil {
			return
		}
		frameLen := int64(binary.BigEndian.Uint32(hdr[:]))
		if frameLen <= 0 || frameLen > maxFrame {
			e.recordSecurityReject("tcp_frame_too_large", ErrNativeTCPFrameTooLarge, nil)
			_ = writeFrame(Envelope{
				Version:   ProtocolVersion,
				Type:      "ack",
				Status:    "error",
				ErrorCode: "frame_too_large",
				Error:     "Frame exceeds maximum allowed byte length.",
			})
			return
		}
		raw := make([]byte, frameLen)
		if _, err := io.ReadFull(conn, raw); err != nil {
			return
		}
		var env Envelope
		if err := json.Unmarshal(raw, &env); err != nil {
			sess.enqueue(Envelope{
				Type:      "ack",
				Status:    "error",
				ErrorCode: "malformed_json",
				Error:     "Malformed protocol frame.",
			})
			continue
		}
		if allowed, _ := e.limiter.Allow("tcp:"+sess.principal.SessionID, e.now()); !allowed {
			sess.enqueue(Envelope{
				Type:      "ack",
				ID:        env.ID,
				ActionID:  env.ActionID,
				Status:    "error",
				ErrorCode: "rate_limited",
				Error:     "Too many requests. Please slow down.",
			})
			continue
		}
		e.dispatchSocketEnvelope(sess, nil, env)
	}
}

// NativeTCPClient is a concrete native Go client for CLI / desktop operator terminals
// communicating with an Engine over length-prefixed TCP.
type NativeTCPClient struct {
	conn         net.Conn
	maxFrameSize int64
	writeMu      sync.Mutex
}

// DialNativeTCP connects to addr over TCP, sends the mandatory {"type":"auth"} handshake
// frame with token, and verifies the server's {"type":"ack","status":"authenticated"} reply.
func DialNativeTCP(ctx context.Context, addr, token string, maxFrameBytes int64) (*NativeTCPClient, error) {
	if maxFrameBytes <= 0 {
		maxFrameBytes = 64 << 10
	}
	var d net.Dialer
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, err
	}
	c := &NativeTCPClient{
		conn:         conn,
		maxFrameSize: maxFrameBytes,
	}
	if err := c.Send(Envelope{
		Version: ProtocolVersion,
		Type:    "auth",
		Params:  Params{"token": token},
	}); err != nil {
		_ = conn.Close()
		return nil, err
	}
	ack, err := c.ReadEnvelope(5 * time.Second)
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	if ack.Status != "authenticated" {
		_ = conn.Close()
		return nil, fmt.Errorf("live: native tcp auth rejected (%s): %s", ack.ErrorCode, ack.Error)
	}
	return c, nil
}

// Send writes a length-prefixed Protocol v2 Envelope to the TCP connection.
func (c *NativeTCPClient) Send(env Envelope) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	_ = c.conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	return WriteLengthPrefixedEnvelope(c.conn, env, c.maxFrameSize)
}

// ReadEnvelope reads the next length-prefixed Protocol v2 Envelope from the TCP connection.
func (c *NativeTCPClient) ReadEnvelope(timeout time.Duration) (Envelope, error) {
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	_ = c.conn.SetReadDeadline(time.Now().Add(timeout))
	return ReadLengthPrefixedEnvelope(c.conn, c.maxFrameSize)
}

// Close closes the underlying TCP connection.
func (c *NativeTCPClient) Close() error {
	if c == nil || c.conn == nil {
		return nil
	}
	return c.conn.Close()
}

// --- Ephemeral Loss-Tolerant UDP Telemetry Transport ---

// UDPTelemetryPacket defines the wire schema for loss-tolerant ephemeral presence and
// cursor/viewport telemetry datagrams. Authoritative state mutations are forbidden on UDP.
type UDPTelemetryPacket struct {
	Version     int            `json:"v"`
	Type        string         `json:"type"` // must be "telemetry" or "cursor_ephemeral"
	SessionID   string         `json:"sessionId"`
	UserID      string         `json:"userId"`
	TenantID    string         `json:"tenantId"`
	Room        string         `json:"room"`
	ComponentID string         `json:"componentId,omitempty"`
	Nonce       string         `json:"nonce"`
	TimestampMs int64          `json:"timestampMs"`
	Payload     map[string]any `json:"payload,omitempty"`
	Signature   string         `json:"signature"`
}

// UDPTelemetryConfig configures the Engine's loss-tolerant UDP telemetry listener.
type UDPTelemetryConfig struct {
	// MaxDatagramBytes bounds individual UDP datagram sizes (default 1024 bytes).
	MaxDatagramBytes int

	// MaxClockSkew bounds the allowed age/skew of TimestampMs (default 30s).
	MaxClockSkew time.Duration

	// RateLimitPerSec bounds packets per second per SessionID/source (default 60).
	RateLimitPerSec float64

	// RateLimitBurst bounds burst capacity per SessionID/source (default 120).
	RateLimitBurst int
}

// UDPTelemetryStats reports operational metrics for the UDP telemetry listener.
type UDPTelemetryStats struct {
	AcceptedDatagrams      uint64 `json:"accepted_datagrams"`
	RejectedOversized      uint64 `json:"rejected_oversized"`
	RejectedStateMutations uint64 `json:"rejected_state_mutations"`
	RejectedInvalidMAC     uint64 `json:"rejected_invalid_mac"`
	RejectedReplayOrSkew   uint64 `json:"rejected_replay_or_skew"`
	RejectedUnauthorized   uint64 `json:"rejected_unauthorized"`
	RejectedRateLimited    uint64 `json:"rejected_rate_limited"`
}

// UDPTelemetryServer processes authenticated, loss-tolerant ephemeral telemetry datagrams
// and fans them out to authorized room subscribers on an Engine while strictly forbidding
// state-changing operations.
type UDPTelemetryServer struct {
	engine  *Engine
	cfg     UDPTelemetryConfig
	limiter *RateLimiter
	nonces  *IdempotencyRing

	acceptedDatagrams      atomic.Uint64
	rejectedOversized      atomic.Uint64
	rejectedStateMutations atomic.Uint64
	rejectedInvalidMAC     atomic.Uint64
	rejectedReplayOrSkew   atomic.Uint64
	rejectedUnauthorized   atomic.Uint64
	rejectedRateLimited    atomic.Uint64
}

// NewUDPTelemetryServer constructs a UDPTelemetryServer bound to e.
func (e *Engine) NewUDPTelemetryServer(cfg UDPTelemetryConfig) *UDPTelemetryServer {
	if cfg.MaxDatagramBytes <= 0 {
		cfg.MaxDatagramBytes = 1024
	}
	if cfg.MaxClockSkew <= 0 {
		cfg.MaxClockSkew = 30 * time.Second
	}
	if cfg.RateLimitPerSec <= 0 {
		cfg.RateLimitPerSec = 60
	}
	if cfg.RateLimitBurst <= 0 {
		cfg.RateLimitBurst = 120
	}
	return &UDPTelemetryServer{
		engine:  e,
		cfg:     cfg,
		limiter: NewRateLimiter(cfg.RateLimitPerSec, cfg.RateLimitBurst),
		nonces:  NewIdempotencyRing(1024),
	}
}

// Stats returns a point-in-time snapshot of UDP telemetry counters.
func (u *UDPTelemetryServer) Stats() UDPTelemetryStats {
	return UDPTelemetryStats{
		AcceptedDatagrams:      u.acceptedDatagrams.Load(),
		RejectedOversized:      u.rejectedOversized.Load(),
		RejectedStateMutations: u.rejectedStateMutations.Load(),
		RejectedInvalidMAC:     u.rejectedInvalidMAC.Load(),
		RejectedReplayOrSkew:   u.rejectedReplayOrSkew.Load(),
		RejectedUnauthorized:   u.rejectedUnauthorized.Load(),
		RejectedRateLimited:    u.rejectedRateLimited.Load(),
	}
}

func canonicalUDPTelemetrySigningBytes(pkt UDPTelemetryPacket) ([]byte, error) {
	payloadJSON, err := json.Marshal(pkt.Payload)
	if err != nil {
		return nil, err
	}
	var b strings.Builder
	b.WriteString("rawgo-live-udp-v2|")
	b.WriteString( strconv.Itoa(pkt.Version))
	b.WriteByte('|')
	b.WriteString(pkt.Type)
	b.WriteByte('|')
	b.WriteString(pkt.SessionID)
	b.WriteByte('|')
	b.WriteString(pkt.UserID)
	b.WriteByte('|')
	b.WriteString(pkt.TenantID)
	b.WriteByte('|')
	b.WriteString(pkt.Room)
	b.WriteByte('|')
	b.WriteString(pkt.ComponentID)
	b.WriteByte('|')
	b.WriteString(pkt.Nonce)
	b.WriteByte('|')
	b.WriteString(strconv.FormatInt(pkt.TimestampMs, 10))
	b.WriteByte('|')
	b.Write(payloadJSON)
	return []byte(b.String()), nil
}

// SignUDPTelemetryPacket populates Version, TimestampMs (if 0), and HMAC-SHA256 Signature on pkt.
func SignUDPTelemetryPacket(secret []byte, pkt *UDPTelemetryPacket, now time.Time) error {
	if pkt == nil {
		return errors.New("live: nil UDPTelemetryPacket")
	}
	if pkt.Version == 0 {
		pkt.Version = ProtocolVersion
	}
	if pkt.TimestampMs == 0 {
		if now.IsZero() {
			now = time.Now()
		}
		pkt.TimestampMs = now.UnixMilli()
	}
	signingBytes, err := canonicalUDPTelemetrySigningBytes(*pkt)
	if err != nil {
		return err
	}
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write(signingBytes)
	pkt.Signature = hex.EncodeToString(mac.Sum(nil))
	return nil
}

// ProcessDatagram validates and processes a single raw UDP datagram. It returns an error
// whenever a security, size, rate-limit, or state-mutation boundary is violated.
func (u *UDPTelemetryServer) ProcessDatagram(ctx context.Context, raw []byte, remoteAddr net.Addr) error {
	if len(raw) == 0 || len(raw) > u.cfg.MaxDatagramBytes {
		u.rejectedOversized.Add(1)
		u.engine.recordSecurityReject("udp_oversized", ErrUDPDatagramTooLarge, nil)
		return ErrUDPDatagramTooLarge
	}

	var pkt UDPTelemetryPacket
	if err := json.Unmarshal(raw, &pkt); err != nil {
		u.rejectedInvalidMAC.Add(1)
		return err
	}

	// Enforce strict transport boundary: UDP is reserved ONLY for loss-tolerant ephemeral signals.
	if pkt.Type != "telemetry" && pkt.Type != "cursor_ephemeral" {
		u.rejectedStateMutations.Add(1)
		u.engine.recordSecurityReject("udp_state_mutation_forbidden", ErrUDPStateMutationForbidden, nil)
		return ErrUDPStateMutationForbidden
	}

	rateKey := "udp:" + pkt.SessionID
	if pkt.SessionID == "" && remoteAddr != nil {
		rateKey = "udp:" + remoteAddr.String()
	}
	if allowed, _ := u.limiter.Allow(rateKey, u.engine.now()); !allowed {
		u.rejectedRateLimited.Add(1)
		return errors.New("live: udp telemetry rate limit exceeded")
	}

	// Verify HMAC-SHA256 authenticity before trusting identity fields
	sigBytes, err := hex.DecodeString(strings.TrimSpace(pkt.Signature))
	if err != nil {
		u.rejectedInvalidMAC.Add(1)
		u.engine.recordSecurityReject("udp_invalid_mac", ErrUDPInvalidSignature, nil)
		return ErrUDPInvalidSignature
	}
	signingBytes, err := canonicalUDPTelemetrySigningBytes(pkt)
	if err != nil {
		u.rejectedInvalidMAC.Add(1)
		return ErrUDPInvalidSignature
	}
	mac := hmac.New(sha256.New, u.engine.cfg.Secret)
	_, _ = mac.Write(signingBytes)
	if !hmac.Equal(sigBytes, mac.Sum(nil)) {
		u.rejectedInvalidMAC.Add(1)
		u.engine.recordSecurityReject("udp_invalid_mac", ErrUDPInvalidSignature, nil)
		return ErrUDPInvalidSignature
	}

	// Verify timestamp window and replay nonce
	now := u.engine.now()
	pktTime := time.UnixMilli(pkt.TimestampMs)
	skew := now.Sub(pktTime)
	if skew < 0 {
		skew = -skew
	}
	if strings.TrimSpace(pkt.Nonce) == "" || skew > u.cfg.MaxClockSkew {
		u.rejectedReplayOrSkew.Add(1)
		u.engine.recordSecurityReject("udp_clock_skew", ErrUDPReplayOrSkew, nil)
		return ErrUDPReplayOrSkew
	}
	nonceKey := pkt.SessionID + "|" + pkt.Nonce
	if _, seen := u.nonces.LookupWithTTL(nonceKey, now, u.cfg.MaxClockSkew*2); seen {
		u.rejectedReplayOrSkew.Add(1)
		u.engine.recordSecurityReject("udp_replay", ErrUDPReplayOrSkew, nil)
		return ErrUDPReplayOrSkew
	}
	u.nonces.Store(nonceKey, cachedActionAck{storedAt: now})

	// Verify Principal session validity (RevocationRegistry + SessionValidator) and room/tenant authorization
	principal := Principal{
		SessionID: strings.TrimSpace(pkt.SessionID),
		UserID:    strings.TrimSpace(pkt.UserID),
		TenantID:  strings.TrimSpace(pkt.TenantID),
	}
	if principal.SessionID == "" || principal.UserID == "" {
		u.rejectedUnauthorized.Add(1)
		return ErrUnauthorizedRoom
	}
	if err := u.engine.validatePrincipalSession(ctx, principal); err != nil {
		u.rejectedUnauthorized.Add(1)
		u.engine.recordSecurityReject("udp_session_expired", err, nil)
		return err
	}
	room := strings.TrimSpace(pkt.Room)
	if room == "" {
		u.rejectedUnauthorized.Add(1)
		return ErrUnauthorizedRoom
	}
	// Enforce tenant room isolation when room uses "tenant:<tenantID>:..." convention
	if strings.HasPrefix(room, "tenant:") {
		expectedPrefix := "tenant:" + principal.TenantID + ":"
		if principal.TenantID == "" || !strings.HasPrefix(room, expectedPrefix) {
			u.rejectedUnauthorized.Add(1)
			u.engine.recordSecurityReject("udp_tenant_isolation", ErrUnauthorizedRoom, nil)
			return ErrUnauthorizedRoom
		}
	}
	if err := u.engine.authorizeRoom(ContextWithPrincipal(ctx, principal), principal, room); err != nil {
		u.rejectedUnauthorized.Add(1)
		u.engine.recordSecurityReject("udp_room_forbidden", err, nil)
		return err
	}

	u.acceptedDatagrams.Add(1)
	u.engine.BroadcastRoom(ctx, room, "live:ephemeral_telemetry", map[string]any{
		"type":        pkt.Type,
		"userId":      principal.UserID,
		"tenantId":    principal.TenantID,
		"componentId": pkt.ComponentID,
		"timestampMs": pkt.TimestampMs,
		"payload":     pkt.Payload,
	})
	return nil
}

// ServePacketConn reads UDP datagrams from pc and dispatches each to ProcessDatagram
// until ctx is cancelled, pc is closed, or Engine.Shutdown is called.
func (u *UDPTelemetryServer) ServePacketConn(ctx context.Context, pc net.PacketConn) error {
	if pc == nil {
		return errors.New("live: nil net.PacketConn")
	}
	go func() {
		select {
		case <-ctx.Done():
			_ = pc.Close()
		case <-u.engine.closeCh:
			_ = pc.Close()
		}
	}()

	buf := make([]byte, u.cfg.MaxDatagramBytes+256)
	for {
		n, addr, err := pc.ReadFrom(buf)
		if err != nil {
			if ctx.Err() != nil || u.engine.closed.Load() || errors.Is(err, net.ErrClosed) {
				return nil
			}
			return err
		}
		datagram := make([]byte, n)
		copy(datagram, buf[:n])
		_ = u.ProcessDatagram(ctx, datagram, addr)
	}
}
