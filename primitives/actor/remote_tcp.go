package actor

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// RACT1Magic identifies RawGo remote actor TCP frames.
	RACT1Magic = "RACT1"

	ractHeaderBytes = 12
	ractHMACBytes   = 32

	ractFlagHMAC uint8 = 0x01

	ractFrameEnvelope uint8 = 1
	ractFrameAck      uint8 = 2

	ractAckOK             uint8 = 0
	ractAckActorNotFound  uint8 = 1
	ractAckMailboxFull    uint8 = 2
	ractAckShuttingDown   uint8 = 3
	ractAckAuthFailed     uint8 = 4
	ractAckMalformed      uint8 = 5
	ractAckDeliveryFailed uint8 = 6
)

// TCPTransportConfig configures a framed "RACT1" TCP remote actor transport.
type TCPTransportConfig struct {
	BindAddr        string
	ClusterSecret   []byte
	MaxFrameBytes   int
	MaxConnsPerPeer int
	DialTimeout     time.Duration
	IOTimeout       time.Duration
}

// TCPTransportStats reports operational counters for a TCPTransport instance.
type TCPTransportStats struct {
	FramesSent        uint64 `json:"frames_sent"`
	FramesRecv        uint64 `json:"frames_recv"`
	AuthFailures      uint64 `json:"auth_failures"`
	MalformedFrames   uint64 `json:"malformed_frames"`
	UncertainOutcomes uint64 `json:"uncertain_outcomes"`
}

// EncodeRACT1Envelope encodes a RemoteEnvelope into a binary "RACT1" wire frame.
func EncodeRACT1Envelope(env RemoteEnvelope, secret []byte, maxFrameBytes int) ([]byte, error) {
	if maxFrameBytes <= 0 {
		maxFrameBytes = 4 << 20
	}
	body, err := json.Marshal(env)
	if err != nil {
		return nil, err
	}
	if len(body) > maxFrameBytes {
		return nil, ErrFrameTooLarge
	}
	var flags uint8
	macLen := 0
	if len(secret) > 0 {
		flags |= ractFlagHMAC
		macLen = ractHMACBytes
	}
	frame := make([]byte, ractHeaderBytes+len(body)+macLen)
	copy(frame[0:5], RACT1Magic)
	frame[5] = 1
	frame[6] = ractFrameEnvelope
	frame[7] = flags
	binary.BigEndian.PutUint32(frame[8:12], uint32(len(body)))
	copy(frame[12:12+len(body)], body)
	if macLen > 0 {
		mac := hmac.New(sha256.New, secret)
		_, _ = mac.Write(frame[:12+len(body)])
		_ = mac.Sum(frame[12+len(body) : 12+len(body) : len(frame)])
	}
	return frame, nil
}

// DecodeRACT1Envelope reads and validates a single "RACT1" envelope frame from r.
func DecodeRACT1Envelope(r io.Reader, secret []byte, maxFrameBytes int) (RemoteEnvelope, error) {
	if maxFrameBytes <= 0 {
		maxFrameBytes = 4 << 20
	}
	var hdr [ractHeaderBytes]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return RemoteEnvelope{}, err
	}
	if string(hdr[0:5]) != RACT1Magic || hdr[5] != 1 || hdr[6] != ractFrameEnvelope {
		return RemoteEnvelope{}, ErrMalformedFrame
	}
	flags := hdr[7]
	bodyLen := int(binary.BigEndian.Uint32(hdr[8:12]))
	if bodyLen < 0 || bodyLen > maxFrameBytes {
		return RemoteEnvelope{}, ErrFrameTooLarge
	}
	hasMAC := (flags & ractFlagHMAC) != 0
	if (len(secret) > 0) != hasMAC {
		return RemoteEnvelope{}, ErrRemoteAuthFailed
	}

	body := make([]byte, bodyLen)
	if bodyLen > 0 {
		if _, err := io.ReadFull(r, body); err != nil {
			return RemoteEnvelope{}, ErrMalformedFrame
		}
	}
	if hasMAC {
		var tag [ractHMACBytes]byte
		if _, err := io.ReadFull(r, tag[:]); err != nil {
			return RemoteEnvelope{}, ErrMalformedFrame
		}
		mac := hmac.New(sha256.New, secret)
		_, _ = mac.Write(hdr[:])
		_, _ = mac.Write(body)
		if !hmac.Equal(mac.Sum(nil), tag[:]) {
			return RemoteEnvelope{}, ErrRemoteAuthFailed
		}
	}
	var env RemoteEnvelope
	if err := json.Unmarshal(body, &env); err != nil {
		return RemoteEnvelope{}, ErrMalformedFrame
	}
	return env, nil
}

func writeRACT1Ack(w io.Writer, status uint8, secret []byte) error {
	var flags uint8
	macLen := 0
	if len(secret) > 0 {
		flags |= ractFlagHMAC
		macLen = ractHMACBytes
	}
	buf := make([]byte, ractHeaderBytes+macLen)
	copy(buf[0:5], RACT1Magic)
	buf[5] = 1
	buf[6] = ractFrameAck
	buf[7] = flags
	buf[8] = status
	if macLen > 0 {
		mac := hmac.New(sha256.New, secret)
		_, _ = mac.Write(buf[:ractHeaderBytes])
		_ = mac.Sum(buf[ractHeaderBytes:ractHeaderBytes:len(buf)])
	}
	_, err := w.Write(buf)
	return err
}

func readRACT1Ack(r io.Reader, secret []byte) (uint8, error) {
	var hdr [ractHeaderBytes]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return 0, err
	}
	if string(hdr[0:5]) != RACT1Magic || hdr[5] != 1 || hdr[6] != ractFrameAck {
		return 0, ErrMalformedFrame
	}
	hasMAC := (hdr[7] & ractFlagHMAC) != 0
	if (len(secret) > 0) != hasMAC {
		return 0, ErrRemoteAuthFailed
	}
	if hasMAC {
		var tag [ractHMACBytes]byte
		if _, err := io.ReadFull(r, tag[:]); err != nil {
			return 0, err
		}
		mac := hmac.New(sha256.New, secret)
		_, _ = mac.Write(hdr[:])
		if !hmac.Equal(mac.Sum(nil), tag[:]) {
			return 0, ErrRemoteAuthFailed
		}
	}
	return hdr[8], nil
}

// TCPTransport provides real OS TCP socket remoting ("RACT1") between Actor Systems
// with pooled outbound connections, constant-time HMAC-SHA256 authentication, remote mailbox backpressure propagation,
// and explicit *UncertainDeliveryError reporting on post-write socket drops.
type TCPTransport struct {
	cfg     TCPTransportConfig
	mu      sync.RWMutex
	system  *System
	ln      net.Listener
	addr    string
	peers   map[string]string
	pools   map[string]chan net.Conn
	inbound map[net.Conn]struct{}

	closing  atomic.Bool
	wg       sync.WaitGroup
	sent     atomic.Uint64
	recv     atomic.Uint64
	authFail atomic.Uint64
	malform  atomic.Uint64
	uncert   atomic.Uint64
}

// NewTCPTransport constructs an unstarted TCPTransport. Call Start(ctx) to bind its listener.
func NewTCPTransport(cfg TCPTransportConfig) *TCPTransport {
	if strings.TrimSpace(cfg.BindAddr) == "" {
		cfg.BindAddr = "127.0.0.1:0"
	}
	if cfg.MaxFrameBytes <= 0 {
		cfg.MaxFrameBytes = 4 << 20
	}
	if cfg.MaxConnsPerPeer <= 0 {
		cfg.MaxConnsPerPeer = 4
	}
	if cfg.DialTimeout <= 0 {
		cfg.DialTimeout = 2 * time.Second
	}
	if cfg.IOTimeout <= 0 {
		cfg.IOTimeout = 2 * time.Second
	}
	if len(cfg.ClusterSecret) > 0 {
		sec := make([]byte, len(cfg.ClusterSecret))
		copy(sec, cfg.ClusterSecret)
		cfg.ClusterSecret = sec
	}
	return &TCPTransport{
		cfg:     cfg,
		peers:   make(map[string]string),
		pools:   make(map[string]chan net.Conn),
		inbound: make(map[net.Conn]struct{}),
	}
}

// BindSystem associates the inbound delivery target System.
func (t *TCPTransport) BindSystem(sys *System) {
	t.mu.Lock()
	t.system = sys
	t.mu.Unlock()
}

// RegisterPeer maps a logical Actor System node name to its TCP listener host:port.
func (t *TCPTransport) RegisterPeer(nodeName, tcpAddr string) {
	nodeName = strings.TrimSpace(nodeName)
	tcpAddr = strings.TrimSpace(tcpAddr)
	if nodeName == "" || tcpAddr == "" {
		return
	}
	t.mu.Lock()
	t.peers[nodeName] = tcpAddr
	if _, exists := t.pools[tcpAddr]; !exists {
		t.pools[tcpAddr] = make(chan net.Conn, t.cfg.MaxConnsPerPeer)
	}
	t.mu.Unlock()
}

// Addr returns the bound TCP listener address (valid after Start).
func (t *TCPTransport) Addr() string {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.addr
}

// Start opens the TCP listener and begins accepting inbound "RACT1" connections.
func (t *TCPTransport) Start(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	t.mu.Lock()
	if t.ln != nil {
		t.mu.Unlock()
		return nil
	}
	if t.closing.Load() {
		t.mu.Unlock()
		return ErrSystemShuttingDown
	}
	var lc net.ListenConfig
	ln, err := lc.Listen(ctx, "tcp", t.cfg.BindAddr)
	if err != nil {
		t.mu.Unlock()
		return err
	}
	t.ln = ln
	t.addr = ln.Addr().String()
	t.mu.Unlock()

	t.wg.Add(1)
	go t.acceptLoop()
	return nil
}

// Close shuts down the TCP listener, drains all pooled outbound and active inbound connections, and waits for handlers to finish.
func (t *TCPTransport) Close() error {
	if !t.closing.CompareAndSwap(false, true) {
		return nil
	}
	t.mu.Lock()
	ln := t.ln
	pools := t.pools
	t.pools = make(map[string]chan net.Conn)
	inboundList := make([]net.Conn, 0, len(t.inbound))
	for c := range t.inbound {
		inboundList = append(inboundList, c)
	}
	t.inbound = make(map[net.Conn]struct{})
	t.mu.Unlock()

	if ln != nil {
		_ = ln.Close()
	}
	for _, c := range inboundList {
		_ = c.Close()
	}
	for _, ch := range pools {
		for {
			select {
			case c := <-ch:
				_ = c.Close()
			default:
				goto nextPool
			}
		}
	nextPool:
	}
	t.wg.Wait()
	return nil
}

// Stats returns operational counters for this TCPTransport.
func (t *TCPTransport) Stats() TCPTransportStats {
	return TCPTransportStats{
		FramesSent:        t.sent.Load(),
		FramesRecv:        t.recv.Load(),
		AuthFailures:      t.authFail.Load(),
		MalformedFrames:   t.malform.Load(),
		UncertainOutcomes: t.uncert.Load(),
	}
}

func (t *TCPTransport) acceptLoop() {
	defer t.wg.Done()
	for {
		conn, err := t.ln.Accept()
		if err != nil {
			if t.closing.Load() || errors.Is(err, net.ErrClosed) {
				return
			}
			continue
		}
		t.mu.Lock()
		if t.closing.Load() {
			t.mu.Unlock()
			_ = conn.Close()
			return
		}
		t.inbound[conn] = struct{}{}
		t.mu.Unlock()

		t.wg.Add(1)
		go func(c net.Conn) {
			defer t.wg.Done()
			defer func() {
				t.mu.Lock()
				delete(t.inbound, c)
				t.mu.Unlock()
				_ = c.Close()
			}()
			t.serveInboundConn(c)
		}(conn)
	}
}

func (t *TCPTransport) serveInboundConn(conn net.Conn) {
	for !t.closing.Load() {
		_ = conn.SetReadDeadline(time.Time{}) // Idle keep-alive wait between frames
		env, err := DecodeRACT1Envelope(conn, t.cfg.ClusterSecret, t.cfg.MaxFrameBytes)
		if err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, net.ErrClosed) {
				return
			}
			if errors.Is(err, ErrRemoteAuthFailed) {
				t.authFail.Add(1)
				_ = conn.SetWriteDeadline(time.Now().Add(t.cfg.IOTimeout))
				_ = writeRACT1Ack(conn, ractAckAuthFailed, nil)
				return
			}
			t.malform.Add(1)
			return
		}
		t.recv.Add(1)

		t.mu.RLock()
		sys := t.system
		t.mu.RUnlock()

		var status = ractAckOK
		if sys == nil {
			status = ractAckShuttingDown
		} else {
			// When env is a remote Ask request, DeliverRemote itself sends an error reply if needed,
			// OR we propagate backpressure/not-found synchronously in the transport ACK!
			// Avoid duplicate error replies by letting the synchronous ACK report immediate enqueue errors.
			corrSaved := env.CorrelationID
			var delivErr error
			if !env.IsReply && corrSaved != "" {
				// Deliver with correlation ID intact for Respond(), but suppress duplicate error reply on immediate failure
				delivErr = sys.deliver(PID{Node: sys.nodeName, ID: env.Target.ID}, env.Sender, decodeJSONAny(env.Payload), nil, 0, corrSaved, true, env.HighPri)
				sys.remoteRecv.Add(1)
			} else {
				delivErr = sys.DeliverRemote(env)
			}
			if delivErr != nil {
				switch {
				case errors.Is(delivErr, ErrActorNotFound):
					status = ractAckActorNotFound
				case errors.Is(delivErr, ErrMailboxFull):
					status = ractAckMailboxFull
				case errors.Is(delivErr, ErrSystemShuttingDown):
					status = ractAckShuttingDown
				default:
					status = ractAckDeliveryFailed
				}
			}
		}

		_ = conn.SetWriteDeadline(time.Now().Add(t.cfg.IOTimeout))
		if err := writeRACT1Ack(conn, status, t.cfg.ClusterSecret); err != nil {
			return
		}
	}
}

func decodeJSONAny(raw json.RawMessage) any {
	if len(raw) == 0 {
		return nil
	}
	var out any
	_ = json.Unmarshal(raw, &out)
	return out
}

func (t *TCPTransport) resolvePeerAddr(node string) (string, chan net.Conn, error) {
	t.mu.RLock()
	addr, ok := t.peers[node]
	if !ok && strings.Contains(node, ":") {
		// Allow direct host:port in PID.Node as an explicit address fallback
		addr = node
		ok = true
	}
	var pool chan net.Conn
	if ok {
		pool = t.pools[addr]
	}
	t.mu.RUnlock()
	if !ok || addr == "" {
		return "", nil, fmt.Errorf("%w: unknown peer node %q", ErrNoRemoteTransport, node)
	}
	if pool == nil {
		t.mu.Lock()
		pool = t.pools[addr]
		if pool == nil {
			pool = make(chan net.Conn, t.cfg.MaxConnsPerPeer)
			t.pools[addr] = pool
		}
		t.mu.Unlock()
	}
	return addr, pool, nil
}

// SendEnvelope implements RemoteTransport over pooled "RACT1" TCP connections.
func (t *TCPTransport) SendEnvelope(env RemoteEnvelope) error {
	if t.closing.Load() {
		return ErrSystemShuttingDown
	}
	frame, err := EncodeRACT1Envelope(env, t.cfg.ClusterSecret, t.cfg.MaxFrameBytes)
	if err != nil {
		return err
	}
	addr, pool, err := t.resolvePeerAddr(env.Target.Node)
	if err != nil {
		return err
	}

	// Attempt reuse of a pooled connection once; if write fails at 0 bytes on a stale idle socket, dial fresh.
	for attempt := 0; attempt < 2; attempt++ {
		var conn net.Conn
		fromPool := false
		if attempt == 0 {
			select {
			case c := <-pool:
				conn = c
				fromPool = true
			default:
			}
		}
		if conn == nil {
			d := net.Dialer{Timeout: t.cfg.DialTimeout}
			c, dialErr := d.Dial("tcp", addr)
			if dialErr != nil {
				return dialErr
			}
			conn = c
		}

		_ = conn.SetDeadline(time.Now().Add(t.cfg.IOTimeout))
		n, writeErr := conn.Write(frame)
		if writeErr != nil {
			_ = conn.Close()
			if n == 0 && fromPool && attempt == 0 {
				continue // Stale pooled socket before any bytes left user-space; safe to redial
			}
			if n > 0 {
				t.uncert.Add(1)
				return &UncertainDeliveryError{
					Target:        env.Target,
					CorrelationID: env.CorrelationID,
					BytesWritten:  n,
					Cause:         writeErr,
				}
			}
			return writeErr
		}

		t.sent.Add(1)
		status, ackErr := readRACT1Ack(conn, t.cfg.ClusterSecret)
		if ackErr != nil {
			_ = conn.Close()
			if errors.Is(ackErr, ErrRemoteAuthFailed) {
				t.authFail.Add(1)
				return ErrRemoteAuthFailed
			}
			t.uncert.Add(1)
			return &UncertainDeliveryError{
				Target:        env.Target,
				CorrelationID: env.CorrelationID,
				BytesWritten:  n,
				Cause:         ackErr,
			}
		}

		// Connection is healthy; return to pool if capacity permits
		_ = conn.SetDeadline(time.Time{})
		select {
		case pool <- conn:
		default:
			_ = conn.Close()
		}

		switch status {
		case ractAckOK:
			return nil
		case ractAckActorNotFound:
			return ErrActorNotFound
		case ractAckMailboxFull:
			return ErrMailboxFull
		case ractAckShuttingDown:
			return ErrSystemShuttingDown
		case ractAckAuthFailed:
			t.authFail.Add(1)
			return ErrRemoteAuthFailed
		default:
			return errors.New("actor: remote node rejected envelope")
		}
	}
	return ErrNoRemoteTransport
}
