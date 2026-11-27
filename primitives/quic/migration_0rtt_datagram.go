package quic

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Version is the semantic version of the rawgo/primitives/quic module.
const Version = "v0.3.0"

const (
	// FrameTypePathChallenge is the RFC 9000 Section 19.17 PATH_CHALLENGE frame type (0x1a).
	FrameTypePathChallenge FrameType = 0x1a
	// FrameTypePathResponse is the RFC 9000 Section 19.18 PATH_RESPONSE frame type (0x1b).
	FrameTypePathResponse FrameType = 0x1b
	// FrameTypeDatagram is the RFC 9221 DATAGRAM frame type without explicit length (0x30).
	FrameTypeDatagram FrameType = 0x30
	// FrameTypeDatagramLen is the RFC 9221 DATAGRAM frame type with explicit length (0x31).
	FrameTypeDatagramLen FrameType = 0x31

	tpOriginalDestinationConnID uint64 = 0x00
	tpMaxIdleTimeout            uint64 = 0x01
	tpMaxUDPPayloadSize         uint64 = 0x03
	tpInitialMaxData            uint64 = 0x04
	tpInitialMaxStreamDataBidiL uint64 = 0x05
	tpInitialMaxStreamDataBidiR uint64 = 0x06
	tpInitialMaxStreamDataUni   uint64 = 0x07
	tpInitialMaxStreamsBidi     uint64 = 0x08
	tpInitialMaxStreamsUni      uint64 = 0x09
	tpDisableActiveMigration    uint64 = 0x0c
	tpInitialSourceConnID       uint64 = 0x0f
	tpMaxDatagramFrameSize      uint64 = 0x20

	numStrikeShards = 64
)

var (
	// ErrAntiAmplificationLimit is returned when sending on an unvalidated peer address would exceed 3x bytes received.
	ErrAntiAmplificationLimit = errors.New("quic: 3x anti-amplification send limit reached on unvalidated peer address")
	// ErrPathValidationTimeout is returned when RFC 9000 Section 9 PATH_CHALLENGE validation does not complete in time.
	ErrPathValidationTimeout = errors.New("quic: path validation timed out waiting for PATH_RESPONSE")
	// ErrZeroRTTReplayRejected is returned when AntiReplayStrikeRegister detects a replayed 0-RTT token or nonce.
	ErrZeroRTTReplayRejected = errors.New("quic: 0-RTT early data replay rejected")
	// ErrUnsafeZeroRTTMethod is returned when a non-idempotent request method is submitted in 0-RTT early data.
	ErrUnsafeZeroRTTMethod = errors.New("quic: unsafe non-idempotent request rejected for 0-RTT early data")
	// ErrEarlyDataLimitExceeded is returned when 0-RTT payload exceeds the ticket's max_early_data_size.
	ErrEarlyDataLimitExceeded = errors.New("quic: 0-RTT early data exceeds max_early_data_size")
	// ErrDatagramsDisabled is returned when sending an RFC 9221 datagram to a peer with max_datagram_frame_size == 0.
	ErrDatagramsDisabled = errors.New("quic: RFC 9221 datagrams not negotiated by peer")
	// ErrDatagramTooLarge is returned when a datagram payload exceeds negotiated max_datagram_frame_size or path MTU.
	ErrDatagramTooLarge = errors.New("quic: datagram exceeds max_datagram_frame_size or path MTU")
)

// ============================================================================
// 1. RFC 9000 §9 Connection Migration, Path Validation & 3x Anti-Amplification
// ============================================================================

// GeneratePathChallengeToken generates a cryptographically random 8-byte RFC 9000 §8.2.1 PATH_CHALLENGE token.
func GeneratePathChallengeToken() ([8]byte, error) {
	var tok [8]byte
	if _, err := rand.Read(tok[:]); err != nil {
		return tok, err
	}
	return tok, nil
}

// PeerPathMetrics snapshots validation and RFC 9000 §8.1 anti-amplification accounting for a peer UDP address.
type PeerPathMetrics struct {
	Address          string    `json:"address"`
	Validated        bool      `json:"validated"`
	BytesReceived    int64     `json:"bytes_received"`
	BytesSent        int64     `json:"bytes_sent"`
	ChallengePending bool      `json:"challenge_pending"`
	ChallengeToken   [8]byte   `json:"challenge_token"`
	ValidatedAt      time.Time `json:"validated_at,omitempty"`
}

type peerPathEntry struct {
	addr             string
	validated        bool
	bytesReceived    int64
	bytesSent        int64
	challengePending bool
	challengeToken   [8]byte
	validatedAt      time.Time
	validatedCh      chan struct{}
}

// PathValidationManager enforces RFC 9000 §8.1 3x anti-amplification limits on unvalidated peer addresses
// and tracks cryptographic PATH_CHALLENGE / PATH_RESPONSE validation across active connection migrations.
type PathValidationManager struct {
	mu             sync.Mutex
	isClient       bool
	activeAddr     string
	migrationCount int
	paths          map[string]*peerPathEntry
}

// NewPathValidationManager creates a path validation and anti-amplification tracker for a QUIC endpoint.
func NewPathValidationManager(initialAddr net.Addr, isClient bool) *PathValidationManager {
	m := &PathValidationManager{
		isClient: isClient,
		paths:    make(map[string]*peerPathEntry),
	}
	if initialAddr != nil {
		key := initialAddr.String()
		m.activeAddr = key
		m.paths[key] = &peerPathEntry{
			addr:        key,
			validated:   isClient, // Client dialed explicit server address; server validates client via Initial/Handshake/Challenge.
			validatedCh: make(chan struct{}),
		}
		if isClient {
			close(m.paths[key].validatedCh)
			m.paths[key].validatedAt = time.Now()
		}
	}
	return m
}

func (m *PathValidationManager) getOrCreateLocked(addrStr string) *peerPathEntry {
	if p, ok := m.paths[addrStr]; ok {
		return p
	}
	p := &peerPathEntry{
		addr:        addrStr,
		validated:   false,
		validatedCh: make(chan struct{}),
	}
	m.paths[addrStr] = p
	return p
}

// OnAuthenticatedDatagram records authenticated UDP bytes received from addr, detecting peer address migration
// and generating a fresh 8-byte PATH_CHALLENGE token whenever the peer migrates to an unvalidated address.
func (m *PathValidationManager) OnAuthenticatedDatagram(addr net.Addr, nBytes int) (migrated bool, challenge [8]byte) {
	if addr == nil {
		return false, challenge
	}
	key := addr.String()
	m.mu.Lock()
	defer m.mu.Unlock()

	p := m.getOrCreateLocked(key)
	p.bytesReceived += int64(nBytes)

	if m.activeAddr != "" && m.activeAddr != key {
		m.activeAddr = key
		m.migrationCount++
		if !p.validated {
			tok, _ := GeneratePathChallengeToken()
			p.challengeToken = tok
			p.challengePending = true
			return true, tok
		}
		return true, challenge
	}
	if m.activeAddr == "" {
		m.activeAddr = key
	}
	return false, challenge
}

// RegisterOutboundChallenge registers an outbound PATH_CHALLENGE token for addr and returns a channel closed upon PATH_RESPONSE verification.
func (m *PathValidationManager) RegisterOutboundChallenge(addr net.Addr, token [8]byte, markUnvalidated bool) <-chan struct{} {
	key := addr.String()
	m.mu.Lock()
	defer m.mu.Unlock()

	p := m.getOrCreateLocked(key)
	if markUnvalidated && p.validated {
		p.validated = false
		p.validatedCh = make(chan struct{})
	} else if !p.validated {
		select {
		case <-p.validatedCh:
			p.validatedCh = make(chan struct{})
		default:
		}
	}
	p.challengeToken = token
	p.challengePending = true
	return p.validatedCh
}

// OnPathResponse verifies an incoming 8-byte PATH_RESPONSE payload in constant time against pending PATH_CHALLENGE state.
func (m *PathValidationManager) OnPathResponse(addr net.Addr, echoed [8]byte) bool {
	m.mu.Lock()
	defer m.mu.Unlock()

	// Check specific address first, then check any pending challenge (e.g. client validating local socket migration against fixed server addr).
	if addr != nil {
		if p, ok := m.paths[addr.String()]; ok && p.challengePending {
			if subtle.ConstantTimeCompare(p.challengeToken[:], echoed[:]) == 1 {
				p.challengePending = false
				m.markEntryValidatedLocked(p)
				return true
			}
		}
	}
	for _, p := range m.paths {
		if p.challengePending && subtle.ConstantTimeCompare(p.challengeToken[:], echoed[:]) == 1 {
			p.challengePending = false
			m.markEntryValidatedLocked(p)
			return true
		}
	}
	return false
}

func (m *PathValidationManager) markEntryValidatedLocked(p *peerPathEntry) {
	if !p.validated {
		p.validated = true
		p.validatedAt = time.Now()
		select {
		case <-p.validatedCh:
		default:
			close(p.validatedCh)
		}
	}
}

// MarkValidated explicitly marks addr as path-validated (used upon TLS 1.3 handshake completion per RFC 9000 §8.1).
func (m *PathValidationManager) MarkValidated(addr net.Addr) {
	if addr == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	p := m.getOrCreateLocked(addr.String())
	m.markEntryValidatedLocked(p)
}

// ConsumeSendBudget enforces the RFC 9000 §8.1 3x anti-amplification send limit when transmitting to an unvalidated peer address.
func (m *PathValidationManager) ConsumeSendBudget(addr net.Addr, bytesToSend int) error {
	if addr == nil || bytesToSend <= 0 {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	p := m.getOrCreateLocked(addr.String())
	if !p.validated {
		if p.bytesSent+int64(bytesToSend) > 3*p.bytesReceived {
			return ErrAntiAmplificationLimit
		}
	}
	p.bytesSent += int64(bytesToSend)
	return nil
}

// IsPathValidated reports whether addr has completed cryptographic path validation.
func (m *PathValidationManager) IsPathValidated(addr net.Addr) bool {
	if addr == nil {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.paths[addr.String()]
	return ok && p.validated
}

// MigrationCount returns the number of authenticated peer UDP address migrations observed on this connection.
func (m *PathValidationManager) MigrationCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.migrationCount
}

// PathMetrics returns a snapshot of bytes received/sent and validation state for addr.
func (m *PathValidationManager) PathMetrics(addr net.Addr) (PeerPathMetrics, bool) {
	if addr == nil {
		return PeerPathMetrics{}, false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.paths[addr.String()]
	if !ok {
		return PeerPathMetrics{}, false
	}
	return PeerPathMetrics{
		Address:          p.addr,
		Validated:        p.validated,
		BytesReceived:    p.bytesReceived,
		BytesSent:        p.bytesSent,
		ChallengePending: p.challengePending,
		ChallengeToken:   p.challengeToken,
		ValidatedAt:      p.validatedAt,
	}, true
}

func (c *Conn) startClientReadLoop(pc net.PacketConn) {
	go func() {
		buf := make([]byte, 65535)
		for {
			n, from, rErr := pc.ReadFrom(buf)
			if rErr != nil {
				if !c.closed.Load() {
					c.mu.Lock()
					stillCurrent := (c.pc == pc)
					if stillCurrent {
						c.abortAllLocked(rErr)
					}
					c.mu.Unlock()
				}
				return
			}
			cp := append([]byte(nil), buf[:n]...)
			c.handleDatagram(cp, from)
		}
	}()
}

// PathValidation returns the connection's RFC 9000 §9 PathValidationManager.
func (c *Conn) PathValidation() *PathValidationManager {
	return c.pathMgr
}

// MigrateClientAddress seamlessly migrates an active client QUIC connection to a new local UDP socket
// (if newPC is nil, a fresh ephemeral UDP socket is bound automatically), executes RFC 9000 §9
// PATH_CHALLENGE / PATH_RESPONSE validation padded to >= 1200 bytes over live UDP, and preserves all open streams!
func (c *Conn) MigrateClientAddress(ctx context.Context, newPC net.PacketConn, ownsNewPC bool) error {
	select {
	case <-c.handshakeCh:
	case <-c.closedCh:
		return ErrConnectionClosed
	case <-ctx.Done():
		return ctx.Err()
	}

	c.mu.Lock()
	if !c.isClient {
		c.mu.Unlock()
		return errors.New("quic: active socket migration can only be initiated by client endpoint")
	}
	if c.closed.Load() {
		c.mu.Unlock()
		return ErrConnectionClosed
	}
	if c.peerTransportP.DisableActiveMigration {
		c.mu.Unlock()
		return errors.New("quic: peer disabled active connection migration")
	}
	raddr := c.remoteAddr
	c.mu.Unlock()

	createdSocket := false
	if newPC == nil {
		bindNet := "udp4"
		bindHost := ":0"
		if udpAddr, ok := raddr.(*net.UDPAddr); ok && udpAddr.IP != nil {
			if udpAddr.IP.To4() == nil {
				bindNet = "udp6"
			}
			if udpAddr.IP.IsLoopback() {
				bindHost = net.JoinHostPort(udpAddr.IP.String(), "0")
			}
		}
		var err error
		newPC, err = net.ListenPacket(bindNet, bindHost)
		if err != nil {
			return err
		}
		ownsNewPC = true
		createdSocket = true
	}

	tok, err := GeneratePathChallengeToken()
	if err != nil {
		if createdSocket {
			_ = newPC.Close()
		}
		return err
	}

	c.mu.Lock()
	oldPC := c.pc
	oldOwns := c.ownsPC
	c.pc = newPC
	c.ownsPC = ownsNewPC
	validatedCh := c.pathMgr.RegisterOutboundChallenge(c.remoteAddr, tok, false)
	c.startClientReadLoop(newPC)

	// Build a >= 1200-byte RFC 9000 §8.2.1 path-probing frame list (PATH_CHALLENGE + PADDING)
	probeFrames := buildPaddedPathChallengeFrames(tok, MinInitialPacketSize-32)
	sendErr := c.sendPacketAtLevelLocked(tls.QUICEncryptionLevelApplication, probeFrames, false)
	c.mu.Unlock()

	if oldOwns && oldPC != nil && oldPC != newPC {
		_ = oldPC.Close()
	}
	if sendErr != nil {
		return sendErr
	}

	retryTicker := time.NewTicker(40 * time.Millisecond)
	defer retryTicker.Stop()

	for {
		select {
		case <-validatedCh:
			return nil
		case <-c.closedCh:
			return ErrConnectionClosed
		case <-ctx.Done():
			return fmt.Errorf("%w: %v", ErrPathValidationTimeout, ctx.Err())
		case <-retryTicker.C:
			c.mu.Lock()
			if !c.closed.Load() {
				_ = c.sendPacketAtLevelLocked(tls.QUICEncryptionLevelApplication, probeFrames, false)
			}
			c.mu.Unlock()
		}
	}
}

func buildPaddedPathChallengeFrames(tok [8]byte, padBytes int) []WireFrame {
	if padBytes < 0 {
		padBytes = 0
	}
	frames := make([]WireFrame, 0, 1+padBytes)
	frames = append(frames, WireFrame{
		Type:     wireFramePathChallenge,
		PathData: tok,
	})
	for i := 0; i < padBytes; i++ {
		frames = append(frames, WireFrame{Type: wireFramePadding})
	}
	return frames
}

// MigrateClientAddress seamlessly migrates the underlying QUIC UDP socket of a live WebTransportSession
// without dropping open WebTransport streams or datagrams.
func (ws *WebTransportSession) MigrateClientAddress(ctx context.Context, newPC net.PacketConn, ownsNewPC bool) error {
	return ws.conn.MigrateClientAddress(ctx, newPC, ownsNewPC)
}

// ============================================================================
// 2. RFC 9001 0-RTT Early Data & Lock-Sharded Anti-Replay Strike Register
// ============================================================================

type strikeShard struct {
	mu          sync.Mutex
	bloom       [32]uint64 // 2048-bit fast Bloom filter per shard (131,072 bits total across 64 shards)
	strikes     map[[32]byte]int64
	lastCompact int64
}

// AntiReplayStrikeRegister implements a thread-safe 64-way lock-sharded Bloom + exact digest
// strike register for RFC 9001 §9.2 0-RTT anti-replay enforcement within a bounded TTL horizon.
type AntiReplayStrikeRegister struct {
	windowTTL time.Duration
	maxPerShd int
	shards    [numStrikeShards]strikeShard
}

// NewAntiReplayStrikeRegister creates a lock-sharded 0-RTT strike register with bounded TTL & memory.
func NewAntiReplayStrikeRegister(windowTTL time.Duration, maxEntries int) *AntiReplayStrikeRegister {
	if windowTTL <= 0 {
		windowTTL = 10 * time.Minute
	}
	if maxEntries <= 0 {
		maxEntries = 65536
	}
	perShard := maxEntries / numStrikeShards
	if perShard < 32 {
		perShard = 32
	}
	reg := &AntiReplayStrikeRegister{
		windowTTL: windowTTL,
		maxPerShd: perShard,
	}
	for i := 0; i < numStrikeShards; i++ {
		reg.shards[i].strikes = make(map[[32]byte]int64, 64)
	}
	return reg
}

// CheckAndStrike atomically checks whether tokenOrNonce has already been observed within the active
// anti-replay horizon; if so it returns ErrZeroRTTReplayRejected, otherwise it records the strike.
func (r *AntiReplayStrikeRegister) CheckAndStrike(tokenOrNonce []byte, now time.Time) error {
	if len(tokenOrNonce) == 0 {
		return ErrZeroRTTReplayRejected
	}
	digest := sha256.Sum256(tokenOrNonce)
	shardIdx := binary.LittleEndian.Uint64(digest[0:8]) % numStrikeShards
	sh := &r.shards[shardIdx]

	h1 := binary.LittleEndian.Uint64(digest[0:8])
	h2 := binary.LittleEndian.Uint64(digest[8:16])
	h3 := binary.LittleEndian.Uint64(digest[16:24])
	h4 := binary.LittleEndian.Uint64(digest[24:32])

	b1, m1 := (h1>>6)&31, uint64(1)<<(h1&63)
	b2, m2 := (h2>>6)&31, uint64(1)<<(h2&63)
	b3, m3 := (h3>>6)&31, uint64(1)<<(h3&63)
	b4, m4 := (h4>>6)&31, uint64(1)<<(h4&63)

	nowNano := now.UnixNano()
	expNano := now.Add(r.windowTTL).UnixNano()

	sh.mu.Lock()
	defer sh.mu.Unlock()

	// Fast Bloom filter probe followed by exact SHA-256 verification (zero false negatives & zero false positives).
	maybeSeen := (sh.bloom[b1]&m1) != 0 &&
		(sh.bloom[b2]&m2) != 0 &&
		(sh.bloom[b3]&m3) != 0 &&
		(sh.bloom[b4]&m4) != 0
	if maybeSeen {
		if existingExp, exists := sh.strikes[digest]; exists {
			if nowNano <= existingExp {
				return ErrZeroRTTReplayRejected
			}
			delete(sh.strikes, digest)
		}
	}

	// Compact expired strikes and rebuild shard Bloom bits when capacity is reached.
	if len(sh.strikes) >= r.maxPerShd {
		sh.bloom = [32]uint64{}
		for d, exp := range sh.strikes {
			if nowNano > exp {
				delete(sh.strikes, d)
				continue
			}
			x1 := binary.LittleEndian.Uint64(d[0:8])
			x2 := binary.LittleEndian.Uint64(d[8:16])
			x3 := binary.LittleEndian.Uint64(d[16:24])
			x4 := binary.LittleEndian.Uint64(d[24:32])
			sh.bloom[(x1>>6)&31] |= uint64(1) << (x1 & 63)
			sh.bloom[(x2>>6)&31] |= uint64(1) << (x2 & 63)
			sh.bloom[(x3>>6)&31] |= uint64(1) << (x3 & 63)
			sh.bloom[(x4>>6)&31] |= uint64(1) << (x4 & 63)
		}
		// If still full (all active), evict one oldest entry to preserve strict memory bound.
		if len(sh.strikes) >= r.maxPerShd {
			var oldestKey [32]byte
			var oldestExp int64
			first := true
			for d, exp := range sh.strikes {
				if first || exp < oldestExp {
					oldestKey = d
					oldestExp = exp
					first = false
				}
			}
			if !first {
				delete(sh.strikes, oldestKey)
			}
		}
		sh.lastCompact = nowNano
	}

	sh.bloom[b1] |= m1
	sh.bloom[b2] |= m2
	sh.bloom[b3] |= m3
	sh.bloom[b4] |= m4
	sh.strikes[digest] = expNano
	return nil
}

// ZeroRTTResumptionTicket holds sealed session resumption metadata & client PSK secret for 0-RTT early data.
type ZeroRTTResumptionTicket struct {
	SealedTicket     []byte    `json:"sealed_ticket"`
	ResumptionSecret []byte    `json:"resumption_secret"`
	ClientID         string    `json:"client_id"`
	ALPN             string    `json:"alpn"`
	MaxEarlyData     uint32    `json:"max_early_data"`
	IssuedAt         time.Time `json:"issued_at"`
	ExpiresAt        time.Time `json:"expires_at"`
}

// ZeroRTTEarlyDataPacket bundles a sealed resumption ticket with an RFC 9000/9001 0-RTT Long Header QUIC packet.
type ZeroRTTEarlyDataPacket struct {
	SealedTicket []byte `json:"sealed_ticket"`
	ClientNonce  []byte `json:"client_nonce"`
	Method       string `json:"method"`
	WirePacket   []byte `json:"wire_packet"`
}

// AcceptedZeroRTTData represents validated, replay-checked 0-RTT early data opened by ZeroRTTTicketStore.
type AcceptedZeroRTTData struct {
	ClientID     string      `json:"client_id"`
	ALPN         string      `json:"alpn"`
	Method       string      `json:"method"`
	MaxEarlyData uint32      `json:"max_early_data"`
	Frames       []WireFrame `json:"frames"`
}

// ZeroRTTTicketStore seals and opens TLS 1.3 / QUIC 0-RTT resumption tickets using HKDF-SHA256 + AES-256-GCM
// with bounded TTL and integrated AntiReplayStrikeRegister enforcement.
type ZeroRTTTicketStore struct {
	masterSecret []byte
	ttl          time.Duration
	strikeReg    *AntiReplayStrikeRegister
}

// NewZeroRTTTicketStore constructs an HKDF-SHA256 + AES-256-GCM 0-RTT ticket store with anti-replay protection.
func NewZeroRTTTicketStore(masterSecret []byte, ttl time.Duration, strikeReg *AntiReplayStrikeRegister) (*ZeroRTTTicketStore, error) {
	if len(masterSecret) < 16 {
		return nil, errors.New("quic: ZeroRTTTicketStore masterSecret must be at least 16 bytes")
	}
	if ttl <= 0 {
		ttl = 10 * time.Minute
	}
	if strikeReg == nil {
		strikeReg = NewAntiReplayStrikeRegister(2*ttl, 65536)
	}
	return &ZeroRTTTicketStore{
		masterSecret: append([]byte(nil), masterSecret...),
		ttl:          ttl,
		strikeReg:    strikeReg,
	}, nil
}

// StrikeRegister returns the store's underlying AntiReplayStrikeRegister.
func (s *ZeroRTTTicketStore) StrikeRegister() *AntiReplayStrikeRegister {
	return s.strikeReg
}

func (s *ZeroRTTTicketStore) deriveTicketAEAD(salt []byte) (cipher.AEAD, error) {
	prk, err := hkdf.Extract(sha256.New, s.masterSecret, salt)
	if err != nil {
		return nil, err
	}
	key, err := hkdf.Expand(sha256.New, prk, "rawgo-quic-v030-0rtt-ticket-aes256gcm", 32)
	if err != nil {
		return nil, err
	}
	blk, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(blk)
}

func deriveZeroRTTPacketKeys(resumptionSecret, clientNonce []byte) (*PacketProtectionKeys, error) {
	earlyPRK, err := hkdf.Extract(sha256.New, resumptionSecret, clientNonce)
	if err != nil {
		return nil, err
	}
	earlyTrafficSecret, err := HKDFExpandLabel(sha256.New, earlyPRK, "c e traffic", clientNonce, 32)
	if err != nil {
		return nil, err
	}
	return DerivePacketProtectionKeys(tls.TLS_AES_128_GCM_SHA256, earlyTrafficSecret)
}

// IssueTicket mints an AES-256-GCM sealed 0-RTT resumption ticket derived via HKDF-SHA256 with bounded TTL.
func (s *ZeroRTTTicketStore) IssueTicket(clientID, alpn string, maxEarlyData uint32, now time.Time) (ZeroRTTResumptionTicket, error) {
	if maxEarlyData == 0 {
		maxEarlyData = 16384
	}
	var salt [16]byte
	var nonce [12]byte
	var ticketID [16]byte
	var resumptionSecret [32]byte
	if _, err := rand.Read(salt[:]); err != nil {
		return ZeroRTTResumptionTicket{}, err
	}
	if _, err := rand.Read(nonce[:]); err != nil {
		return ZeroRTTResumptionTicket{}, err
	}
	if _, err := rand.Read(ticketID[:]); err != nil {
		return ZeroRTTResumptionTicket{}, err
	}
	if _, err := rand.Read(resumptionSecret[:]); err != nil {
		return ZeroRTTResumptionTicket{}, err
	}

	aead, err := s.deriveTicketAEAD(salt[:])
	if err != nil {
		return ZeroRTTResumptionTicket{}, err
	}

	issued := now.UTC()
	expires := issued.Add(s.ttl)

	// Plaintext wire layout:
	// [16B ticketID][32B resumptionSecret][8B issuedUnixNano][8B expiresUnixNano][4B maxEarlyData][2B alpnLen][alpn][2B clientIDLen][clientID]
	plain := make([]byte, 0, 72+len(alpn)+len(clientID))
	plain = append(plain, ticketID[:]...)
	plain = append(plain, resumptionSecret[:]...)
	var meta [20]byte
	binary.BigEndian.PutUint64(meta[0:8], uint64(issued.UnixNano()))
	binary.BigEndian.PutUint64(meta[8:16], uint64(expires.UnixNano()))
	binary.BigEndian.PutUint32(meta[16:20], maxEarlyData)
	plain = append(plain, meta[:]...)
	plain = append(plain, byte(len(alpn)>>8), byte(len(alpn)))
	plain = append(plain, alpn...)
	plain = append(plain, byte(len(clientID)>>8), byte(len(clientID)))
	plain = append(plain, clientID...)

	aad := append([]byte("rawgo-0rtt-v1:"), salt[:]...)
	ct := aead.Seal(nil, nonce[:], plain, aad)

	sealed := make([]byte, 0, 16+12+len(ct))
	sealed = append(sealed, salt[:]...)
	sealed = append(sealed, nonce[:]...)
	sealed = append(sealed, ct...)

	return ZeroRTTResumptionTicket{
		SealedTicket:     sealed,
		ResumptionSecret: append([]byte(nil), resumptionSecret[:]...),
		ClientID:         clientID,
		ALPN:             alpn,
		MaxEarlyData:     maxEarlyData,
		IssuedAt:         issued,
		ExpiresAt:        expires,
	}, nil
}

// SealZeroRTTEarlyData encrypts safe/idempotent 0-RTT early data frames inside an RFC 9000 0-RTT Long Header packet (0x01).
func SealZeroRTTEarlyData(
	ticket ZeroRTTResumptionTicket,
	dcid, scid []byte,
	pn uint64,
	method string,
	frames []WireFrame,
) (ZeroRTTEarlyDataPacket, error) {
	var clientNonce [16]byte
	if _, err := rand.Read(clientNonce[:]); err != nil {
		return ZeroRTTEarlyDataPacket{}, err
	}
	keys, err := deriveZeroRTTPacketKeys(ticket.ResumptionSecret, clientNonce[:])
	if err != nil {
		return ZeroRTTEarlyDataPacket{}, err
	}
	// Long Header type 0x01 = 0-RTT Protected (RFC 9000 Section 17.2.3)
	wirePkt, err := SealLongHeaderPacket(0x01, dcid, scid, pn, frames, keys, 0)
	if err != nil {
		return ZeroRTTEarlyDataPacket{}, err
	}
	return ZeroRTTEarlyDataPacket{
		SealedTicket: append([]byte(nil), ticket.SealedTicket...),
		ClientNonce:  append([]byte(nil), clientNonce[:]...),
		Method:       method,
		WirePacket:   wirePkt,
	}, nil
}

// IsSafeZeroRTTMethod reports whether an HTTP/3 request method is RFC 8470 / RFC 9110 safe & idempotent for 0-RTT.
func IsSafeZeroRTTMethod(method string) bool {
	switch strings.ToUpper(strings.TrimSpace(method)) {
	case "", http.MethodGet, http.MethodHead, http.MethodOptions:
		return true
	default:
		return false
	}
}

// AcceptZeroRTTEarlyData decrypts the sealed ticket via HKDF-SHA256 + AES-256-GCM, validates bounded TTL,
// checks HTTP method safety, enforces anti-replay via AntiReplayStrikeRegister, and opens the 0-RTT wire packet.
func (s *ZeroRTTTicketStore) AcceptZeroRTTEarlyData(pkt ZeroRTTEarlyDataPacket, now time.Time) (AcceptedZeroRTTData, error) {
	if !IsSafeZeroRTTMethod(pkt.Method) {
		return AcceptedZeroRTTData{}, fmt.Errorf("%w: %s", ErrUnsafeZeroRTTMethod, pkt.Method)
	}
	if len(pkt.SealedTicket) < 16+12+16 || len(pkt.ClientNonce) < 8 {
		return AcceptedZeroRTTData{}, ErrTruncatedPacket
	}
	salt := pkt.SealedTicket[:16]
	nonce := pkt.SealedTicket[16:28]
	ct := pkt.SealedTicket[28:]

	aead, err := s.deriveTicketAEAD(salt)
	if err != nil {
		return AcceptedZeroRTTData{}, err
	}
	aad := append([]byte("rawgo-0rtt-v1:"), salt...)
	plain, err := aead.Open(nil, nonce, ct, aad)
	if err != nil {
		return AcceptedZeroRTTData{}, ErrAuthFailed
	}
	if len(plain) < 72 {
		return AcceptedZeroRTTData{}, ErrTruncatedPacket
	}

	ticketID := plain[0:16]
	resumptionSecret := plain[16:48]
	issuedNano := int64(binary.BigEndian.Uint64(plain[48:56]))
	expiresNano := int64(binary.BigEndian.Uint64(plain[56:64]))
	maxEarlyData := binary.BigEndian.Uint32(plain[64:68])

	off := 68
	alpnLen := int(binary.BigEndian.Uint16(plain[off : off+2]))
	off += 2
	if off+alpnLen+2 > len(plain) {
		return AcceptedZeroRTTData{}, ErrTruncatedPacket
	}
	alpn := string(plain[off : off+alpnLen])
	off += alpnLen
	cidLen := int(binary.BigEndian.Uint16(plain[off : off+2]))
	off += 2
	if off+cidLen != len(plain) {
		return AcceptedZeroRTTData{}, ErrTruncatedPacket
	}
	clientID := string(plain[off : off+cidLen])

	nowNano := now.UTC().UnixNano()
	// Enforce bounded TTL + clock skew sanity.
	if nowNano > expiresNano || nowNano < issuedNano-int64(time.Minute) {
		return AcceptedZeroRTTData{}, ErrTicketExpired
	}

	// Strike both the ticketID (single-use ticket anti-replay) AND composite (ticketID || clientNonce).
	strikeKey := make([]byte, 0, len(ticketID)+len(pkt.ClientNonce))
	strikeKey = append(strikeKey, ticketID...)
	strikeKey = append(strikeKey, pkt.ClientNonce...)
	if err := s.strikeReg.CheckAndStrike(ticketID, now); err != nil {
		return AcceptedZeroRTTData{}, ErrZeroRTTReplayRejected
	}
	if err := s.strikeReg.CheckAndStrike(strikeKey, now); err != nil {
		return AcceptedZeroRTTData{}, ErrZeroRTTReplayRejected
	}

	keys, err := deriveZeroRTTPacketKeys(resumptionSecret, pkt.ClientNonce)
	if err != nil {
		return AcceptedZeroRTTData{}, err
	}
	opened, err := OpenWirePacket(pkt.WirePacket, defaultConnIDLen, keys)
	if err != nil {
		return AcceptedZeroRTTData{}, err
	}
	if !opened.IsLong || opened.LongType != 0x01 {
		return AcceptedZeroRTTData{}, errors.New("quic: expected 0-RTT Long Header packet type 0x01")
	}

	var totalEarlyBytes uint64
	for _, f := range opened.Frames {
		if f.Stream != nil {
			totalEarlyBytes += uint64(len(f.Stream.Data))
		}
		totalEarlyBytes += uint64(len(f.Datagram))
	}
	if totalEarlyBytes > uint64(maxEarlyData) {
		return AcceptedZeroRTTData{}, ErrEarlyDataLimitExceeded
	}

	return AcceptedZeroRTTData{
		ClientID:     clientID,
		ALPN:         alpn,
		Method:       pkt.Method,
		MaxEarlyData: maxEarlyData,
		Frames:       opened.Frames,
	}, nil
}

// ============================================================================
// 3. RFC 9221 QUIC DATAGRAM Negotiation & RFC 9297 WebTransport Datagrams
// ============================================================================

// TransportParameters represents decoded RFC 9000 Section 18.2 & RFC 9221 transport parameters.
type TransportParameters struct {
	OriginalDestinationConnID []byte `json:"original_destination_conn_id,omitempty"`
	InitialSourceConnID       []byte `json:"initial_source_conn_id,omitempty"`
	MaxIdleTimeoutMS          uint64 `json:"max_idle_timeout_ms"`
	MaxUDPPayloadSize         uint64 `json:"max_udp_payload_size"`
	InitialMaxData            uint64 `json:"initial_max_data"`
	InitialMaxStreamDataBidiL uint64 `json:"initial_max_stream_data_bidi_local"`
	InitialMaxStreamDataBidiR uint64 `json:"initial_max_stream_data_bidi_remote"`
	InitialMaxStreamDataUni   uint64 `json:"initial_max_stream_data_uni"`
	InitialMaxStreamsBidi     uint64 `json:"initial_max_streams_bidi"`
	InitialMaxStreamsUni      uint64 `json:"initial_max_streams_uni"`
	DisableActiveMigration    bool   `json:"disable_active_migration"`
	MaxDatagramFrameSize      uint64 `json:"max_datagram_frame_size"`
}

// MarshalTransportParametersWithConfig serializes TransportParameters into wire format per RFC 9000 §18 & RFC 9221.
func MarshalTransportParametersWithConfig(tp TransportParameters) []byte {
	var b []byte
	appendVarParam := func(id, val uint64) {
		var valBuf []byte
		valBuf = EncodeVarInt(valBuf, val)
		b = EncodeVarInt(b, id)
		b = EncodeVarInt(b, uint64(len(valBuf)))
		b = append(b, valBuf...)
	}
	appendBytesParam := func(id uint64, raw []byte) {
		b = EncodeVarInt(b, id)
		b = EncodeVarInt(b, uint64(len(raw)))
		b = append(b, raw...)
	}

	if len(tp.OriginalDestinationConnID) > 0 {
		appendBytesParam(tpOriginalDestinationConnID, tp.OriginalDestinationConnID)
	}
	if tp.MaxIdleTimeoutMS > 0 {
		appendVarParam(tpMaxIdleTimeout, tp.MaxIdleTimeoutMS)
	}
	if tp.MaxUDPPayloadSize > 0 {
		appendVarParam(tpMaxUDPPayloadSize, tp.MaxUDPPayloadSize)
	}
	if tp.InitialMaxData > 0 {
		appendVarParam(tpInitialMaxData, tp.InitialMaxData)
	}
	if tp.InitialMaxStreamDataBidiL > 0 {
		appendVarParam(tpInitialMaxStreamDataBidiL, tp.InitialMaxStreamDataBidiL)
	}
	if tp.InitialMaxStreamDataBidiR > 0 {
		appendVarParam(tpInitialMaxStreamDataBidiR, tp.InitialMaxStreamDataBidiR)
	}
	if tp.InitialMaxStreamDataUni > 0 {
		appendVarParam(tpInitialMaxStreamDataUni, tp.InitialMaxStreamDataUni)
	}
	if tp.InitialMaxStreamsBidi > 0 {
		appendVarParam(tpInitialMaxStreamsBidi, tp.InitialMaxStreamsBidi)
	}
	if tp.InitialMaxStreamsUni > 0 {
		appendVarParam(tpInitialMaxStreamsUni, tp.InitialMaxStreamsUni)
	}
	if tp.DisableActiveMigration {
		appendBytesParam(tpDisableActiveMigration, nil)
	}
	if len(tp.InitialSourceConnID) > 0 {
		appendBytesParam(tpInitialSourceConnID, tp.InitialSourceConnID)
	}
	if tp.MaxDatagramFrameSize > 0 {
		appendVarParam(tpMaxDatagramFrameSize, tp.MaxDatagramFrameSize)
	}
	return b
}

// ParseTransportParameters decodes RFC 9000 Section 18.2 & RFC 9221 transport parameters, including max_datagram_frame_size (0x20).
func ParseTransportParameters(raw []byte) (TransportParameters, error) {
	var tp TransportParameters
	tp.MaxUDPPayloadSize = 65527 // RFC 9000 default
	off := 0
	for off < len(raw) {
		id, n, err := DecodeVarInt(raw[off:])
		if err != nil {
			return tp, err
		}
		off += n
		pLen, n, err := DecodeVarInt(raw[off:])
		if err != nil {
			return tp, err
		}
		off += n
		if pLen > uint64(len(raw)-off) {
			return tp, ErrTruncatedPacket
		}
		valSlice := raw[off : off+int(pLen)]
		off += int(pLen)

		decodeParamVarInt := func() (uint64, error) {
			v, consumed, vErr := DecodeVarInt(valSlice)
			if vErr != nil || consumed != len(valSlice) {
				return 0, ErrTruncatedPacket
			}
			return v, nil
		}

		switch id {
		case tpOriginalDestinationConnID:
			tp.OriginalDestinationConnID = append([]byte(nil), valSlice...)
		case tpInitialSourceConnID:
			tp.InitialSourceConnID = append([]byte(nil), valSlice...)
		case tpMaxIdleTimeout:
			if v, vErr := decodeParamVarInt(); vErr == nil {
				tp.MaxIdleTimeoutMS = v
			} else {
				return tp, vErr
			}
		case tpMaxUDPPayloadSize:
			if v, vErr := decodeParamVarInt(); vErr == nil {
				tp.MaxUDPPayloadSize = v
			} else {
				return tp, vErr
			}
		case tpInitialMaxData:
			if v, vErr := decodeParamVarInt(); vErr == nil {
				tp.InitialMaxData = v
			} else {
				return tp, vErr
			}
		case tpInitialMaxStreamDataBidiL:
			if v, vErr := decodeParamVarInt(); vErr == nil {
				tp.InitialMaxStreamDataBidiL = v
			} else {
				return tp, vErr
			}
		case tpInitialMaxStreamDataBidiR:
			if v, vErr := decodeParamVarInt(); vErr == nil {
				tp.InitialMaxStreamDataBidiR = v
			} else {
				return tp, vErr
			}
		case tpInitialMaxStreamDataUni:
			if v, vErr := decodeParamVarInt(); vErr == nil {
				tp.InitialMaxStreamDataUni = v
			} else {
				return tp, vErr
			}
		case tpInitialMaxStreamsBidi:
			if v, vErr := decodeParamVarInt(); vErr == nil {
				tp.InitialMaxStreamsBidi = v
			} else {
				return tp, vErr
			}
		case tpInitialMaxStreamsUni:
			if v, vErr := decodeParamVarInt(); vErr == nil {
				tp.InitialMaxStreamsUni = v
			} else {
				return tp, vErr
			}
		case tpDisableActiveMigration:
			if len(valSlice) != 0 {
				return tp, ErrTruncatedPacket
			}
			tp.DisableActiveMigration = true
		case tpMaxDatagramFrameSize:
			if v, vErr := decodeParamVarInt(); vErr == nil {
				tp.MaxDatagramFrameSize = v
			} else {
				return tp, vErr
			}
		default:
			// Ignore unknown/GREASE transport parameters per RFC 9000 §18.1
		}
	}
	return tp, nil
}

// PeerTransportParameters returns the peer's RFC 9000 / RFC 9221 transport parameters negotiated during TLS 1.3 handshake.
func (c *Conn) PeerTransportParameters() TransportParameters {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.peerTransportP
}

// PeerMaxDatagramFrameSize returns the peer's negotiated RFC 9221 max_datagram_frame_size (0 if disabled).
func (c *Conn) PeerMaxDatagramFrameSize() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.peerTransportP.MaxDatagramFrameSize
}

// SetMaxDatagramMTU updates the local path MTU ceiling (in bytes) enforced on outbound QUIC DATAGRAM packets.
func (c *Conn) SetMaxDatagramMTU(mtu int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if mtu > 0 {
		c.maxDatagramMTU = mtu
	}
}

// MaxDatagramPayloadSize computes the maximum application payload bytes that fit inside a single 1-RTT
// QUIC DATAGRAM frame given the peer's negotiated max_datagram_frame_size and local path MTU overhead.
func (c *Conn) MaxDatagramPayloadSize() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.maxDatagramPayloadSizeLocked(wireFrameDatagramLen)
}

func (c *Conn) maxDatagramPayloadSizeLocked(frameType uint64) int {
	// Short header overhead = 1 (flags) + len(remoteCID) + 4 (PN) + 16 (AEAD tag)
	shortOverhead := 1 + len(c.remoteCID) + 4 + 16
	mtuCap := 1400
	if c.maxDatagramMTU > 0 {
		mtuCap = c.maxDatagramMTU
	}
	maxFrameBytes := mtuCap - shortOverhead
	if c.hasPeerTransportP {
		if c.peerTransportP.MaxDatagramFrameSize == 0 {
			return 0
		}
		if int(c.peerTransportP.MaxDatagramFrameSize) < maxFrameBytes {
			maxFrameBytes = int(c.peerTransportP.MaxDatagramFrameSize)
		}
	}
	// Subtract frame header (1 byte type 0x30/0x31 + up to 2 bytes length varint for 0x31)
	frameHdr := 1
	if frameType == wireFrameDatagramLen {
		frameHdr = 3
	}
	if maxFrameBytes <= frameHdr {
		return 0
	}
	return maxFrameBytes - frameHdr
}

func (c *Conn) sendDatagramWithType(frameType uint64, payload []byte) error {
	select {
	case <-c.handshakeCh:
	case <-c.closedCh:
		return ErrConnectionClosed
	}

	c.mu.Lock()
	if c.closed.Load() {
		c.mu.Unlock()
		return ErrConnectionClosed
	}
	if c.handshakeErr != nil {
		err := c.handshakeErr
		c.mu.Unlock()
		return err
	}
	if c.hasPeerTransportP && c.peerTransportP.MaxDatagramFrameSize == 0 {
		c.mu.Unlock()
		return ErrDatagramsDisabled
	}

	// Compute exact encoded frame size per RFC 9221 Section 3
	var encodedFrame []byte
	encodedFrame = EncodeWireFrame(encodedFrame, WireFrame{
		Type:     frameType,
		Datagram: payload,
	})
	if c.hasPeerTransportP && uint64(len(encodedFrame)) > c.peerTransportP.MaxDatagramFrameSize {
		c.mu.Unlock()
		return ErrDatagramTooLarge
	}
	shortOverhead := 1 + len(c.remoteCID) + 4 + 16
	if c.maxDatagramMTU > 0 && shortOverhead+len(encodedFrame) > c.maxDatagramMTU {
		c.mu.Unlock()
		return ErrDatagramTooLarge
	}

	cp := append([]byte(nil), payload...)
	err := c.sendPacketAtLevelLocked(tls.QUICEncryptionLevelApplication, []WireFrame{{
		Type:     frameType,
		Datagram: cp,
	}}, false)
	c.mu.Unlock()
	return err
}

// SendDatagramNoLength transmits an unreliable RFC 9221 QUIC DATAGRAM frame using type 0x30 (no explicit length field).
func (c *Conn) SendDatagramNoLength(payload []byte) error {
	return c.sendDatagramWithType(wireFrameDatagram, payload)
}

func (c *Conn) ensureWTClientRouter() *wtSessionRouter {
	c.mu.Lock()
	if c.wtClientRouter != nil {
		r := c.wtClientRouter
		c.mu.Unlock()
		return r
	}
	r := newWTSessionRouter(c)
	c.wtClientRouter = r
	c.mu.Unlock()

	// Route incoming server-initiated WebTransport bidi streams to the matching session
	go func() {
		for {
			st, aErr := c.AcceptStream(context.Background())
			if aErr != nil {
				return
			}
			go func(s *Stream) {
				sig, rErr := readVarIntFromReader(s)
				if rErr != nil || sig != wtBidiStreamSignal {
					_ = s.Close()
					return
				}
				sid, rErr := readVarIntFromReader(s)
				if rErr != nil {
					_ = s.Close()
					return
				}
				r.deliverBidi(sid, s)
			}(st)
		}
	}()
	return r
}

// EncodeWebTransportDatagram prefixes payload with RFC 9297 Quarter-Stream-ID = sessionStreamID / 4.
func EncodeWebTransportDatagram(sessionStreamID uint64, payload []byte) []byte {
	var out []byte
	out = EncodeVarInt(out, sessionStreamID/4)
	return append(out, payload...)
}

// DecodeWebTransportDatagram extracts the RFC 9297 Quarter-Stream-ID (returning sessionStreamID = qsid * 4) and payload.
func DecodeWebTransportDatagram(raw []byte) (sessionStreamID uint64, payload []byte, err error) {
	qsid, n, err := DecodeVarInt(raw)
	if err != nil {
		return 0, nil, err
	}
	return qsid * 4, append([]byte(nil), raw[n:]...), nil
}

// Conn returns the underlying QUIC *Conn carrying this WebTransportSession.
func (ws *WebTransportSession) Conn() *Conn {
	return ws.conn
}

// QuarterStreamID returns the RFC 9297 HTTP/3 Quarter-Stream-ID (SessionID / 4) used to multiplex datagrams.
func (ws *WebTransportSession) QuarterStreamID() uint64 {
	return ws.SessionID / 4
}

// SendWebTransportDatagram transmits an unreliable RFC 9297 Quarter-Stream-ID-multiplexed WebTransport datagram.
func (ws *WebTransportSession) SendWebTransportDatagram(payload []byte) error {
	return ws.SendDatagram(payload)
}

// RecvWebTransportDatagram awaits the next unreliable RFC 9297 Quarter-Stream-ID-multiplexed WebTransport datagram.
func (ws *WebTransportSession) RecvWebTransportDatagram(ctx context.Context) ([]byte, error) {
	return ws.ReceiveDatagram(ctx)
}

// SendWebTransportDatagram transmits an RFC 9297 Quarter-Stream-ID WebTransport datagram on ws.
func SendWebTransportDatagram(ws *WebTransportSession, payload []byte) error {
	if ws == nil {
		return errors.New("quic/webtransport: nil session")
	}
	return ws.SendWebTransportDatagram(payload)
}

// RecvWebTransportDatagram awaits an RFC 9297 Quarter-Stream-ID WebTransport datagram on ws.
func RecvWebTransportDatagram(ctx context.Context, ws *WebTransportSession) ([]byte, error) {
	if ws == nil {
		return nil, errors.New("quic/webtransport: nil session")
	}
	return ws.RecvWebTransportDatagram(ctx)
}
