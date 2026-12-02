package gossip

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
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// RGS1Magic identifies RawGo SWIM UDP datagrams.
	RGS1Magic = "RGS1"
	// RGST1Magic identifies RawGo TCP push-pull Merkle anti-entropy streams.
	RGST1Magic = "RGST1"

	rgs1HeaderBytes  = 10
	rgst1HeaderBytes = 11
	hmacTagBytes     = 32

	rgsFlagHMAC uint8 = 0x01

	swimMsgPing       uint8 = 1
	swimMsgAck        uint8 = 2
	swimMsgPingReq    uint8 = 3
	swimMsgPushGossip uint8 = 4

	tcpFrameSynDigest    uint8 = 1
	tcpFrameDiffExchange uint8 = 2
	tcpFrameAckPush      uint8 = 3
	tcpFrameDone         uint8 = 4
)

// SWIMWireMessage is the logical body inside an "RGS1" UDP datagram.
type SWIMWireMessage struct {
	MsgType     uint8          `json:"msg_type"`
	Seq         uint64         `json:"seq"`
	FromID      string         `json:"from_id"`
	FromAddr    string         `json:"from_addr"`
	FromTCPAddr string         `json:"from_tcp_addr,omitempty"`
	TargetID    string         `json:"target_id,omitempty"`
	TargetAddr  string         `json:"target_addr,omitempty"`
	OriginID    string         `json:"origin_id,omitempty"`
	OriginAddr  string         `json:"origin_addr,omitempty"`
	Updates     []GossipUpdate `json:"updates,omitempty"`
}

// EncodeRGS1Datagram serializes a SWIMWireMessage into a bounded "RGS1" UDP datagram with optional HMAC-SHA256 authentication.
func EncodeRGS1Datagram(msg SWIMWireMessage, secret []byte, maxBytes int) ([]byte, error) {
	if maxBytes <= 0 {
		maxBytes = 1400
	}
	body, err := json.Marshal(msg)
	if err != nil {
		return nil, err
	}
	if len(body) > 0xFFFF {
		return nil, ErrPayloadTooLarge
	}
	macBytes := 0
	var flags uint8
	if len(secret) > 0 {
		macBytes = hmacTagBytes
		flags |= rgsFlagHMAC
	}
	total := rgs1HeaderBytes + len(body) + macBytes
	if total > maxBytes {
		return nil, ErrPayloadTooLarge
	}
	pkt := make([]byte, total)
	copy(pkt[0:4], RGS1Magic)
	pkt[4] = 1
	pkt[5] = msg.MsgType
	pkt[6] = flags
	pkt[7] = 0
	binary.BigEndian.PutUint16(pkt[8:10], uint16(len(body)))
	copy(pkt[10:10+len(body)], body)
	if macBytes > 0 {
		mac := hmac.New(sha256.New, secret)
		_, _ = mac.Write(pkt[:10+len(body)])
		_ = mac.Sum(pkt[10+len(body) : 10+len(body) : total])
	}
	return pkt, nil
}

// DecodeRGS1Datagram validates and parses an "RGS1" UDP datagram, enforcing constant-time HMAC-SHA256 verification when secret is non-empty.
func DecodeRGS1Datagram(pkt []byte, secret []byte) (SWIMWireMessage, error) {
	if len(pkt) < rgs1HeaderBytes {
		return SWIMWireMessage{}, ErrInvalidDatagram
	}
	if string(pkt[0:4]) != RGS1Magic || pkt[4] != 1 {
		return SWIMWireMessage{}, ErrInvalidDatagram
	}
	msgType := pkt[5]
	flags := pkt[6]
	bodyLen := int(binary.BigEndian.Uint16(pkt[8:10]))
	hasMAC := (flags & rgsFlagHMAC) != 0

	if len(secret) > 0 {
		if !hasMAC {
			return SWIMWireMessage{}, ErrAuthFailed
		}
		if len(pkt) != rgs1HeaderBytes+bodyLen+hmacTagBytes {
			return SWIMWireMessage{}, ErrInvalidDatagram
		}
		mac := hmac.New(sha256.New, secret)
		_, _ = mac.Write(pkt[:rgs1HeaderBytes+bodyLen])
		expected := mac.Sum(nil)
		actual := pkt[rgs1HeaderBytes+bodyLen:]
		if !hmac.Equal(expected, actual) {
			return SWIMWireMessage{}, ErrAuthFailed
		}
	} else {
		if hasMAC {
			return SWIMWireMessage{}, ErrAuthFailed
		}
		if len(pkt) != rgs1HeaderBytes+bodyLen {
			return SWIMWireMessage{}, ErrInvalidDatagram
		}
	}

	var msg SWIMWireMessage
	if err := json.Unmarshal(pkt[rgs1HeaderBytes:rgs1HeaderBytes+bodyLen], &msg); err != nil {
		return SWIMWireMessage{}, ErrInvalidDatagram
	}
	if msg.MsgType == 0 {
		msg.MsgType = msgType
	}
	if msg.MsgType != msgType || msg.FromID == "" {
		return SWIMWireMessage{}, ErrInvalidDatagram
	}
	return msg, nil
}

// ClusterConfig configures a networked SWIM + Merkle Anti-Entropy ClusterAgent.
type ClusterConfig struct {
	NodeID               string
	BindUDPAddr          string
	BindTCPAddr          string
	ClusterSecret        []byte
	MaxDatagramBytes     int
	MaxStreamBytes       int
	MaxPiggybackPerPkt   int
	MaxTransmits         int
	IndirectPeers        int
	ProtocolInterval     time.Duration
	DirectProbeTimeout   time.Duration
	IndirectProbeTimeout time.Duration
	SuspectTimeout       time.Duration
	DeadRetention        time.Duration
	AntiEntropyInterval  time.Duration
	TCPTimeout           time.Duration
	StoreOptions         AntiEntropyOptions
	OnMemberChange       func(Member)
}

// AgentStats exposes operational counters for a ClusterAgent.
type AgentStats struct {
	UDPPacketsSent       uint64 `json:"udp_packets_sent"`
	UDPPacketsRecv       uint64 `json:"udp_packets_recv"`
	UDPAuthFailures      uint64 `json:"udp_auth_failures"`
	UDPMalformedDrops    uint64 `json:"udp_malformed_drops"`
	UDPPiggybackTrimmed  uint64 `json:"udp_piggyback_trimmed"`
	DirectProbes         uint64 `json:"direct_probes"`
	IndirectProbes       uint64 `json:"indirect_probes"`
	IndirectProbeRescues uint64 `json:"indirect_probe_rescues"`
	SuspicionsRaised     uint64 `json:"suspicions_raised"`
	DeathsDeclared       uint64 `json:"deaths_declared"`
	TCPSyncRuns          uint64 `json:"tcp_sync_runs"`
	TCPEntriesPushed     uint64 `json:"tcp_entries_pushed"`
	TCPEntriesPulled     uint64 `json:"tcp_entries_pulled"`
}

// PacketDropFunc allows deterministic simulation of asymmetric UDP link drops in tests.
// Returning true drops the datagram before send ("tx") or on receive ("rx").
type PacketDropFunc func(direction string, remoteAddr string, msgType uint8) bool

// ClusterAgent runs SWIM failure detection and epidemic membership over UDP ("RGS1")
// paired with push-pull Merkle anti-entropy state synchronization over TCP ("RGST1").
type ClusterAgent struct {
	cfg      ClusterConfig
	swim     *SWIMNode
	detector *PhiAccrualDetector
	store    *AntiEntropyStore

	mu          sync.RWMutex
	udpConn     *net.UDPConn
	tcpLn       net.Listener
	udpAddr     string
	tcpAddr     string
	started     bool
	closing     atomic.Bool
	stopCh      chan struct{}
	stopCtx     context.Context
	stopCancel  context.CancelFunc
	wg          sync.WaitGroup
	relaySem    chan struct{}
	tcpSem      chan struct{}
	tcpConnsMu  sync.Mutex
	tcpConns    map[net.Conn]struct{}
	seq         atomic.Uint64
	pendingMu   sync.Mutex
	pendingAcks map[uint64]chan struct{}
	dropFilter  atomic.Value // stores PacketDropFunc

	udpSent          atomic.Uint64
	udpRecv          atomic.Uint64
	udpAuthFail      atomic.Uint64
	udpMalformed     atomic.Uint64
	piggybackTrimmed atomic.Uint64
	directProbes     atomic.Uint64
	indirectProbes   atomic.Uint64
	indirectRescues  atomic.Uint64
	suspicionsRaised atomic.Uint64
	deathsDeclared   atomic.Uint64
	tcpSyncRuns      atomic.Uint64
	tcpPushed        atomic.Uint64
	tcpPulled        atomic.Uint64
}

// NewClusterAgent constructs an unstarted ClusterAgent (no sockets or goroutines are opened until Start).
func NewClusterAgent(cfg ClusterConfig) (*ClusterAgent, error) {
	cfg.NodeID = strings.TrimSpace(cfg.NodeID)
	if cfg.NodeID == "" {
		return nil, errors.New("gossip: ClusterConfig.NodeID is required")
	}
	if strings.TrimSpace(cfg.BindUDPAddr) == "" {
		cfg.BindUDPAddr = "127.0.0.1:0"
	}
	if strings.TrimSpace(cfg.BindTCPAddr) == "" {
		cfg.BindTCPAddr = "127.0.0.1:0"
	}
	if cfg.MaxDatagramBytes <= 0 {
		cfg.MaxDatagramBytes = 1400
	}
	if cfg.MaxStreamBytes <= 0 {
		cfg.MaxStreamBytes = 4 << 20 // 4 MiB
	}
	if cfg.MaxPiggybackPerPkt <= 0 {
		cfg.MaxPiggybackPerPkt = 8
	}
	if cfg.MaxTransmits <= 0 {
		cfg.MaxTransmits = 4
	}
	if cfg.IndirectPeers <= 0 {
		cfg.IndirectPeers = 3
	}
	if cfg.DirectProbeTimeout <= 0 {
		cfg.DirectProbeTimeout = 150 * time.Millisecond
	}
	if cfg.IndirectProbeTimeout <= 0 {
		cfg.IndirectProbeTimeout = 300 * time.Millisecond
	}
	if cfg.SuspectTimeout <= 0 {
		cfg.SuspectTimeout = 1200 * time.Millisecond
	}
	if cfg.TCPTimeout <= 0 {
		cfg.TCPTimeout = 2 * time.Second
	}
	// Clone ClusterSecret so caller mutation cannot race
	if len(cfg.ClusterSecret) > 0 {
		sec := make([]byte, len(cfg.ClusterSecret))
		copy(sec, cfg.ClusterSecret)
		cfg.ClusterSecret = sec
	}

	det := NewPhiAccrualDetector(32, 10.0)
	swim := NewSWIMNodeWithConfig(cfg.NodeID, cfg.BindUDPAddr, SWIMConfig{
		SelfTCPAddr:    cfg.BindTCPAddr,
		MaxTransmits:   cfg.MaxTransmits,
		SuspectTimeout: cfg.SuspectTimeout,
		DeadRetention:  cfg.DeadRetention,
		OnChange:       cfg.OnMemberChange,
	})
	swim.onPeerReaped = det.Forget
	store := NewAntiEntropyStoreWithOptions(cfg.NodeID, cfg.StoreOptions)
	stopCtx, stopCancel := context.WithCancel(context.Background())

	return &ClusterAgent{
		cfg:         cfg,
		swim:        swim,
		detector:    det,
		store:       store,
		stopCh:      make(chan struct{}),
		stopCtx:     stopCtx,
		stopCancel:  stopCancel,
		relaySem:    make(chan struct{}, 32),
		tcpSem:      make(chan struct{}, 64),
		tcpConns:    make(map[net.Conn]struct{}),
		pendingAcks: make(map[uint64]chan struct{}),
	}, nil
}

// SWIM returns the underlying SWIMNode membership table.
func (a *ClusterAgent) SWIM() *SWIMNode { return a.swim }

// Detector returns the underlying Hayashibara Phi-Accrual failure detector.
func (a *ClusterAgent) Detector() *PhiAccrualDetector { return a.detector }

// Store returns the underlying incremental Merkle AntiEntropyStore.
func (a *ClusterAgent) Store() *AntiEntropyStore { return a.store }

// UDPAddr returns the bound UDP socket address (valid after Start).
func (a *ClusterAgent) UDPAddr() string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.udpAddr
}

// TCPAddr returns the bound TCP anti-entropy listener address (valid after Start).
func (a *ClusterAgent) TCPAddr() string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.tcpAddr
}

// SetPacketDropFilter installs an optional packet drop hook (for testing asymmetric network drops).
func (a *ClusterAgent) SetPacketDropFilter(fn PacketDropFunc) {
	a.dropFilter.Store(fn)
}

func (a *ClusterAgent) shouldDrop(dir, remoteAddr string, msgType uint8) bool {
	v := a.dropFilter.Load()
	if v == nil {
		return false
	}
	fn, ok := v.(PacketDropFunc)
	if !ok || fn == nil {
		return false
	}
	return fn(dir, remoteAddr, msgType)
}

// Start binds the UDP ("RGS1") and TCP ("RGST1") sockets and launches background protocol loops.
func (a *ClusterAgent) Start(ctx context.Context) error {
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	a.mu.Lock()
	if a.started {
		a.mu.Unlock()
		return nil
	}
	if a.closing.Load() {
		a.mu.Unlock()
		return ErrAgentClosed
	}

	uAddr, err := resolvePeerUDPAddr(a.cfg.BindUDPAddr)
	if err != nil {
		a.mu.Unlock()
		return err
	}
	udpConn, err := net.ListenUDP("udp", uAddr)
	if err != nil {
		a.mu.Unlock()
		return err
	}

	var lc net.ListenConfig
	if ctx == nil {
		ctx = context.Background()
	}
	tcpLn, err := lc.Listen(ctx, "tcp", a.cfg.BindTCPAddr)
	if err != nil {
		_ = udpConn.Close()
		a.mu.Unlock()
		return err
	}

	a.udpConn = udpConn
	a.tcpLn = tcpLn
	a.udpAddr = udpConn.LocalAddr().String()
	a.tcpAddr = tcpLn.Addr().String()
	a.started = true
	a.swim.SetSelfAddresses(a.udpAddr, a.tcpAddr)
	a.mu.Unlock()

	a.wg.Add(2)
	go a.udpReadLoop()
	go a.tcpAcceptLoop()

	if a.cfg.ProtocolInterval > 0 {
		a.wg.Add(1)
		go a.protocolLoop()
	}
	if a.cfg.AntiEntropyInterval > 0 {
		a.wg.Add(1)
		go a.antiEntropyLoop()
	}
	return nil
}

func (a *ClusterAgent) trackTCPConn(c net.Conn) bool {
	a.tcpConnsMu.Lock()
	if a.closing.Load() {
		a.tcpConnsMu.Unlock()
		_ = c.Close()
		return false
	}
	a.tcpConns[c] = struct{}{}
	a.tcpConnsMu.Unlock()
	return true
}

func (a *ClusterAgent) untrackTCPConn(c net.Conn) {
	a.tcpConnsMu.Lock()
	delete(a.tcpConns, c)
	a.tcpConnsMu.Unlock()
}

func (a *ClusterAgent) closeActiveTCPConns() {
	a.tcpConnsMu.Lock()
	for c := range a.tcpConns {
		_ = c.Close()
	}
	clear(a.tcpConns)
	a.tcpConnsMu.Unlock()
}

// Shutdown gracefully stops background loops, closes UDP and TCP sockets, and waits for goroutine drain.
func (a *ClusterAgent) Shutdown(ctx context.Context) error {
	if !a.closing.CompareAndSwap(false, true) {
		return nil
	}
	a.stopCancel()
	close(a.stopCh)

	a.mu.RLock()
	uc := a.udpConn
	tl := a.tcpLn
	a.mu.RUnlock()

	if uc != nil {
		_ = uc.Close()
	}
	if tl != nil {
		_ = tl.Close()
	}
	a.closeActiveTCPConns()

	done := make(chan struct{})
	go func() {
		a.wg.Wait()
		close(done)
	}()

	if ctx == nil {
		<-done
		return nil
	}
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		a.closeActiveTCPConns()
		return ctx.Err()
	}
}

// Join contacts one or more seed UDP addresses using direct SWIM PING/ACK to exchange initial membership.
func (a *ClusterAgent) Join(ctx context.Context, seedUDPAddrs ...string) error {
	if a.closing.Load() {
		return ErrAgentClosed
	}
	var lastErr error
	joined := 0
	for _, seed := range seedUDPAddrs {
		seed = strings.TrimSpace(seed)
		if seed == "" || seed == a.UDPAddr() {
			continue
		}
		if err := a.pingAddressDirect(ctx, seed); err != nil {
			lastErr = err
			continue
		}
		joined++
	}
	if joined == 0 && lastErr != nil {
		return lastErr
	}
	return nil
}

// Leave broadcasts an authoritative DEAD (incarnation+1) transition to known alive/suspect peers.
func (a *ClusterAgent) Leave(ctx context.Context) error {
	if a.closing.Load() {
		return ErrAgentClosed
	}
	leaveUpd := a.swim.Leave()
	members := a.swim.Members()
	for _, m := range members {
		if m.NodeID == a.cfg.NodeID || m.Addr == "" {
			continue
		}
		if ctx != nil && ctx.Err() != nil {
			return ctx.Err()
		}
		_ = a.sendUDPMessage(m.Addr, SWIMWireMessage{
			MsgType: swimMsgPushGossip,
			Seq:     a.seq.Add(1),
			Updates: []GossipUpdate{leaveUpd},
		}, false)
	}
	return nil
}

// Stats returns a point-in-time snapshot of UDP SWIM and TCP Anti-Entropy operational counters.
func (a *ClusterAgent) Stats() AgentStats {
	return AgentStats{
		UDPPacketsSent:       a.udpSent.Load(),
		UDPPacketsRecv:       a.udpRecv.Load(),
		UDPAuthFailures:      a.udpAuthFail.Load(),
		UDPMalformedDrops:    a.udpMalformed.Load(),
		UDPPiggybackTrimmed:  a.piggybackTrimmed.Load(),
		DirectProbes:         a.directProbes.Load(),
		IndirectProbes:       a.indirectProbes.Load(),
		IndirectProbeRescues: a.indirectRescues.Load(),
		SuspicionsRaised:     a.suspicionsRaised.Load(),
		DeathsDeclared:       a.deathsDeclared.Load(),
		TCPSyncRuns:          a.tcpSyncRuns.Load(),
		TCPEntriesPushed:     a.tcpPushed.Load(),
		TCPEntriesPulled:     a.tcpPulled.Load(),
	}
}

func (a *ClusterAgent) registerAck(seq uint64) chan struct{} {
	ch := make(chan struct{}, 1)
	a.pendingMu.Lock()
	a.pendingAcks[seq] = ch
	a.pendingMu.Unlock()
	return ch
}

func (a *ClusterAgent) removeAck(seq uint64) {
	a.pendingMu.Lock()
	delete(a.pendingAcks, seq)
	a.pendingMu.Unlock()
}

func (a *ClusterAgent) fulfillAck(seq uint64) bool {
	a.pendingMu.Lock()
	ch, ok := a.pendingAcks[seq]
	if ok {
		delete(a.pendingAcks, seq)
	}
	a.pendingMu.Unlock()
	if ok {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
	return ok
}

func resolvePeerUDPAddr(remoteAddr string) (*net.UDPAddr, error) {
	if ap, err := netip.ParseAddrPort(remoteAddr); err == nil {
		return net.UDPAddrFromAddrPort(ap), nil
	}
	return net.ResolveUDPAddr("udp", remoteAddr)
}

func (a *ClusterAgent) sendUDPMessage(remoteAddr string, base SWIMWireMessage, attachPiggyback bool) error {
	a.mu.RLock()
	uc := a.udpConn
	selfUDP := a.udpAddr
	selfTCP := a.tcpAddr
	a.mu.RUnlock()
	if uc == nil || a.closing.Load() {
		return ErrAgentClosed
	}

	if base.FromID == "" {
		base.FromID = a.cfg.NodeID
	}
	if base.FromAddr == "" {
		base.FromAddr = selfUDP
	}
	if base.FromTCPAddr == "" {
		base.FromTCPAddr = selfTCP
	}

	var pkt []byte
	var err error
	if attachPiggyback && len(base.Updates) == 0 {
		selected, trimmed := a.swim.SelectPiggybackFitting(a.cfg.MaxPiggybackPerPkt, func(cand []GossipUpdate) bool {
			probe := base
			probe.Updates = cand
			encoded, encErr := EncodeRGS1Datagram(probe, a.cfg.ClusterSecret, a.cfg.MaxDatagramBytes)
			if encErr != nil {
				return false
			}
			pkt = encoded
			return true
		})
		base.Updates = selected
		if trimmed > 0 {
			a.piggybackTrimmed.Add(uint64(trimmed))
		}
		if len(selected) == 0 {
			pkt = nil
		}
	}

	if pkt == nil {
		pkt, err = EncodeRGS1Datagram(base, a.cfg.ClusterSecret, a.cfg.MaxDatagramBytes)
		if err != nil {
			return err
		}
	}
	rAddr, err := resolvePeerUDPAddr(remoteAddr)
	if err != nil {
		return err
	}
	if a.shouldDrop("tx", rAddr.String(), base.MsgType) {
		a.udpSent.Add(1)
		return nil
	}
	_ = uc.SetWriteDeadline(time.Now().Add(a.cfg.DirectProbeTimeout))
	if _, err := uc.WriteToUDP(pkt, rAddr); err != nil {
		return err
	}
	a.udpSent.Add(1)
	return nil
}

func (a *ClusterAgent) pingAddressDirect(ctx context.Context, targetAddr string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	seq := a.seq.Add(1)
	ackCh := a.registerAck(seq)
	defer a.removeAck(seq)

	a.directProbes.Add(1)
	if err := a.sendUDPMessage(targetAddr, SWIMWireMessage{
		MsgType: swimMsgPing,
		Seq:     seq,
	}, true); err != nil {
		return err
	}

	timer := time.NewTimer(a.cfg.DirectProbeTimeout)
	defer timer.Stop()
	select {
	case <-ackCh:
		return nil
	case <-timer.C:
		return ErrProbeTimeout
	case <-ctx.Done():
		return ctx.Err()
	case <-a.stopCh:
		return ErrAgentClosed
	}
}

// ProbePeer executes SWIM's two-stage failure detection against peer:
//  1. Direct UDP PING -> await ACK within DirectProbeTimeout.
//  2. On timeout, fan out PING-REQ(k) through up to IndirectPeers healthy relays -> await relayed ACK within IndirectProbeTimeout.
//  3. Only if both direct and indirect probes time out, transition peer to SUSPECT.
func (a *ClusterAgent) ProbePeer(ctx context.Context, peer Member) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if a.closing.Load() {
		return ErrAgentClosed
	}

	seq := a.seq.Add(1)
	ackCh := a.registerAck(seq)
	defer a.removeAck(seq)

	a.directProbes.Add(1)
	if err := a.sendUDPMessage(peer.Addr, SWIMWireMessage{
		MsgType:    swimMsgPing,
		Seq:        seq,
		TargetID:   peer.NodeID,
		TargetAddr: peer.Addr,
	}, true); err != nil {
		return err
	}

	directTimer := time.NewTimer(a.cfg.DirectProbeTimeout)
	select {
	case <-ackCh:
		directTimer.Stop()
		return nil
	case <-ctx.Done():
		directTimer.Stop()
		return ctx.Err()
	case <-a.stopCh:
		directTimer.Stop()
		return ErrAgentClosed
	case <-directTimer.C:
	}

	// Direct PING timed out -> initiate indirect PING-REQ(k) through healthy peers
	relays := a.swim.SelectIndirectRelays(peer.NodeID, a.cfg.IndirectPeers)
	if len(relays) > 0 {
		a.indirectProbes.Add(1)
		for _, r := range relays {
			_ = a.sendUDPMessage(r.Addr, SWIMWireMessage{
				MsgType:    swimMsgPingReq,
				Seq:        seq,
				TargetID:   peer.NodeID,
				TargetAddr: peer.Addr,
				OriginID:   a.cfg.NodeID,
				OriginAddr: a.UDPAddr(),
			}, true)
		}
		indirectTimer := time.NewTimer(a.cfg.IndirectProbeTimeout)
		select {
		case <-ackCh:
			indirectTimer.Stop()
			a.indirectRescues.Add(1)
			return nil
		case <-ctx.Done():
			indirectTimer.Stop()
			return ctx.Err()
		case <-a.stopCh:
			indirectTimer.Stop()
			return ErrAgentClosed
		case <-indirectTimer.C:
		}
	}

	if a.swim.MarkSuspect(peer.NodeID, time.Now().UTC()) {
		a.suspicionsRaised.Add(1)
	}
	return ErrProbeTimeout
}

func (a *ClusterAgent) udpReadLoop() {
	defer a.wg.Done()
	buf := make([]byte, a.cfg.MaxDatagramBytes+hmacTagBytes+64)
	for {
		n, rAddr, err := a.udpConn.ReadFromUDP(buf)
		if err != nil {
			if a.closing.Load() || errors.Is(err, net.ErrClosed) {
				return
			}
			continue
		}
		if n > a.cfg.MaxDatagramBytes {
			a.udpMalformed.Add(1)
			continue
		}
		msg, decErr := DecodeRGS1Datagram(buf[:n], a.cfg.ClusterSecret)
		if decErr != nil {
			if errors.Is(decErr, ErrAuthFailed) {
				a.udpAuthFail.Add(1)
			} else {
				a.udpMalformed.Add(1)
			}
			continue
		}
		remoteStr := rAddr.String()
		if a.shouldDrop("rx", remoteStr, msg.MsgType) {
			continue
		}
		a.udpRecv.Add(1)
		a.handleUDPMessage(msg, remoteStr)
	}
}

func (a *ClusterAgent) handleUDPMessage(msg SWIMWireMessage, remoteUDPAddr string) {
	now := time.Now().UTC()
	nowMs := now.UnixMilli()

	senderUDP := msg.FromAddr
	if senderUDP == "" {
		senderUDP = remoteUDPAddr
	}
	if msg.FromID != "" && msg.FromID != a.cfg.NodeID {
		a.detector.RecordHeartbeat(msg.FromID, nowMs)
		// Ensure newly discovered sender is registered at least at incarnation 1 if unknown
		a.swim.ApplyUpdateAt(GossipUpdate{
			NodeID:      msg.FromID,
			Addr:        senderUDP,
			TCPAddr:     msg.FromTCPAddr,
			Status:      StatusAlive,
			Incarnation: 1,
		}, now)
	}
	for _, upd := range msg.Updates {
		a.swim.ApplyUpdateAt(upd, now)
	}

	switch msg.MsgType {
	case swimMsgPing:
		_ = a.sendUDPMessage(senderUDP, SWIMWireMessage{
			MsgType: swimMsgAck,
			Seq:     msg.Seq,
		}, true)

	case swimMsgAck:
		if msg.TargetID != "" && msg.TargetID != a.cfg.NodeID {
			a.detector.RecordHeartbeat(msg.TargetID, nowMs)
		}
		a.fulfillAck(msg.Seq)

	case swimMsgPingReq:
		if msg.TargetAddr == "" || msg.OriginAddr == "" || a.closing.Load() {
			return
		}
		select {
		case a.relaySem <- struct{}{}:
		default:
			return
		}
		a.wg.Add(1)
		go func(req SWIMWireMessage) {
			defer a.wg.Done()
			defer func() { <-a.relaySem }()
			if err := a.pingAddressDirect(a.stopCtx, req.TargetAddr); err == nil {
				_ = a.sendUDPMessage(req.OriginAddr, SWIMWireMessage{
					MsgType:    swimMsgAck,
					Seq:        req.Seq,
					TargetID:   req.TargetID,
					TargetAddr: req.TargetAddr,
				}, true)
			}
		}(msg)

	case swimMsgPushGossip:
		// Piggyback updates already applied above
	}
}

func (a *ClusterAgent) protocolLoop() {
	defer a.wg.Done()
	ticker := time.NewTicker(a.cfg.ProtocolInterval)
	defer ticker.Stop()
	for {
		select {
		case <-a.stopCh:
			return
		case now := <-ticker.C:
			deaths := a.swim.SweepTimeouts(now.UTC())
			if len(deaths) > 0 {
				a.deathsDeclared.Add(uint64(len(deaths)))
			}
			if target, ok := a.swim.NextProbeTarget(); ok {
				_ = a.ProbePeer(a.stopCtx, target)
			}
		}
	}
}

func (a *ClusterAgent) antiEntropyLoop() {
	defer a.wg.Done()
	ticker := time.NewTicker(a.cfg.AntiEntropyInterval)
	defer ticker.Stop()
	cursor := 0
	for {
		select {
		case <-a.stopCh:
			return
		case <-ticker.C:
			members := a.swim.Members()
			var candidates []Member
			for _, m := range members {
				if m.NodeID != a.cfg.NodeID && m.Status != StatusDead && m.TCPAddr != "" {
					candidates = append(candidates, m)
				}
			}
			if len(candidates) == 0 {
				continue
			}
			peer := candidates[cursor%len(candidates)]
			cursor++
			ctx, cancel := context.WithTimeout(a.stopCtx, a.cfg.TCPTimeout)
			_, _, _ = a.SyncAntiEntropyTCP(ctx, peer.TCPAddr)
			cancel()
		}
	}
}

// ============================================================================
// "RGST1" TCP Stream Push-Pull Merkle Anti-Entropy Synchronization
// ============================================================================

type tcpSynDigestPayload struct {
	NodeID string       `json:"node_id"`
	Digest MerkleDigest `json:"digest"`
}

type tcpDiffExchangePayload struct {
	DiffBuckets []int        `json:"diff_buckets"`
	Entries     []StateEntry `json:"entries,omitempty"`
}

type tcpAckPushPayload struct {
	Entries []StateEntry `json:"entries,omitempty"`
}

type tcpDonePayload struct {
	Applied int `json:"applied"`
}

func writeRGST1Frame(w io.Writer, frameType uint8, payload any, secret []byte, maxBytes int) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	if len(body) > maxBytes {
		return ErrPayloadTooLarge
	}
	var flags uint8
	macLen := 0
	if len(secret) > 0 {
		flags |= rgsFlagHMAC
		macLen = hmacTagBytes
	}
	frame := make([]byte, rgst1HeaderBytes+len(body)+macLen)
	copy(frame[0:5], RGST1Magic)
	frame[5] = frameType
	frame[6] = flags
	binary.BigEndian.PutUint32(frame[7:11], uint32(len(body)))
	copy(frame[11:11+len(body)], body)
	if macLen > 0 {
		mac := hmac.New(sha256.New, secret)
		_, _ = mac.Write(frame[:11+len(body)])
		_ = mac.Sum(frame[11+len(body) : 11+len(body) : len(frame)])
	}
	_, err = w.Write(frame)
	return err
}

func readRGST1Frame(r io.Reader, secret []byte, maxBytes int) (uint8, []byte, error) {
	var hdr [rgst1HeaderBytes]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return 0, nil, err
	}
	if string(hdr[0:5]) != RGST1Magic {
		return 0, nil, ErrInvalidDatagram
	}
	frameType := hdr[5]
	flags := hdr[6]
	bodyLen := int(binary.BigEndian.Uint32(hdr[7:11]))
	if bodyLen < 0 || bodyLen > maxBytes {
		return 0, nil, ErrPayloadTooLarge
	}
	hasMAC := (flags & rgsFlagHMAC) != 0
	if (len(secret) > 0) != hasMAC {
		return 0, nil, ErrAuthFailed
	}

	body := make([]byte, bodyLen)
	if bodyLen > 0 {
		if _, err := io.ReadFull(r, body); err != nil {
			return 0, nil, err
		}
	}
	if hasMAC {
		var tag [hmacTagBytes]byte
		if _, err := io.ReadFull(r, tag[:]); err != nil {
			return 0, nil, err
		}
		mac := hmac.New(sha256.New, secret)
		_, _ = mac.Write(hdr[:])
		_, _ = mac.Write(body)
		if !hmac.Equal(mac.Sum(nil), tag[:]) {
			return 0, nil, ErrAuthFailed
		}
	}
	return frameType, body, nil
}

func (a *ClusterAgent) tcpAcceptLoop() {
	defer a.wg.Done()
	for {
		conn, err := a.tcpLn.Accept()
		if err != nil {
			if a.closing.Load() || errors.Is(err, net.ErrClosed) {
				return
			}
			continue
		}
		select {
		case a.tcpSem <- struct{}{}:
		case <-a.stopCh:
			_ = conn.Close()
			return
		default:
			_ = conn.Close()
			continue
		}
		if !a.trackTCPConn(conn) {
			<-a.tcpSem
			return
		}
		a.wg.Add(1)
		go func(c net.Conn) {
			defer a.wg.Done()
			defer func() {
				a.untrackTCPConn(c)
				_ = c.Close()
				<-a.tcpSem
			}()
			_ = c.SetDeadline(time.Now().Add(a.cfg.TCPTimeout))
			a.handleTCPSyncConn(c)
		}(conn)
	}
}

func (a *ClusterAgent) handleTCPSyncConn(conn net.Conn) {
	fType, raw, err := readRGST1Frame(conn, a.cfg.ClusterSecret, a.cfg.MaxStreamBytes)
	if err != nil || fType != tcpFrameSynDigest {
		return
	}
	var syn tcpSynDigestPayload
	if err := json.Unmarshal(raw, &syn); err != nil {
		return
	}

	diffs := a.store.DiffBuckets(syn.Digest)
	if len(diffs) == 0 {
		_ = writeRGST1Frame(conn, tcpFrameDiffExchange, tcpDiffExchangePayload{}, a.cfg.ClusterSecret, a.cfg.MaxStreamBytes)
		return
	}
	localEntries := a.store.EntriesForBuckets(diffs)
	if err := writeRGST1Frame(conn, tcpFrameDiffExchange, tcpDiffExchangePayload{
		DiffBuckets: diffs,
		Entries:     localEntries,
	}, a.cfg.ClusterSecret, a.cfg.MaxStreamBytes); err != nil {
		return
	}

	fType2, raw2, err := readRGST1Frame(conn, a.cfg.ClusterSecret, a.cfg.MaxStreamBytes)
	if err != nil || fType2 != tcpFrameAckPush {
		return
	}
	var push tcpAckPushPayload
	if err := json.Unmarshal(raw2, &push); err != nil {
		return
	}
	applied := a.store.Merge(push.Entries)
	a.tcpPulled.Add(uint64(applied))
	_ = writeRGST1Frame(conn, tcpFrameDone, tcpDonePayload{Applied: applied}, a.cfg.ClusterSecret, a.cfg.MaxStreamBytes)
}

// SyncAntiEntropyTCP performs a single bounded push-pull Merkle anti-entropy exchange with peerTCPAddr over TCP ("RGST1").
// When root hashes already match, zero state entries are transferred.
func (a *ClusterAgent) SyncAntiEntropyTCP(ctx context.Context, peerTCPAddr string) (pushed int, pulled int, err error) {
	if a.closing.Load() {
		return 0, 0, ErrAgentClosed
	}
	if ctx == nil {
		ctx = context.Background()
	}
	timeout := a.cfg.TCPTimeout
	if dl, ok := ctx.Deadline(); ok {
		if rem := time.Until(dl); rem > 0 && rem < timeout {
			timeout = rem
		}
	}
	dialer := net.Dialer{Timeout: timeout}
	conn, err := dialer.DialContext(ctx, "tcp", peerTCPAddr)
	if err != nil {
		return 0, 0, fmt.Errorf("gossip tcp sync dial %s: %w", peerTCPAddr, err)
	}
	if !a.trackTCPConn(conn) {
		return 0, 0, ErrAgentClosed
	}
	defer func() {
		a.untrackTCPConn(conn)
		_ = conn.Close()
	}()
	if ctx.Done() != nil {
		stop := context.AfterFunc(ctx, func() {
			_ = conn.Close()
		})
		defer stop()
	}
	_ = conn.SetDeadline(time.Now().Add(timeout))

	a.tcpSyncRuns.Add(1)
	localDigest := a.store.ComputeDigest()
	if err := writeRGST1Frame(conn, tcpFrameSynDigest, tcpSynDigestPayload{
		NodeID: a.cfg.NodeID,
		Digest: localDigest,
	}, a.cfg.ClusterSecret, a.cfg.MaxStreamBytes); err != nil {
		return 0, 0, err
	}

	fType, raw, err := readRGST1Frame(conn, a.cfg.ClusterSecret, a.cfg.MaxStreamBytes)
	if err != nil {
		return 0, 0, err
	}
	if fType != tcpFrameDiffExchange {
		return 0, 0, ErrInvalidDatagram
	}
	var diffMsg tcpDiffExchangePayload
	if err := json.Unmarshal(raw, &diffMsg); err != nil {
		return 0, 0, ErrInvalidDatagram
	}
	if len(diffMsg.DiffBuckets) == 0 {
		return 0, 0, nil
	}

	toPush := a.store.EntriesForBuckets(diffMsg.DiffBuckets)
	pulled = a.store.Merge(diffMsg.Entries)
	a.tcpPulled.Add(uint64(pulled))

	if err := writeRGST1Frame(conn, tcpFrameAckPush, tcpAckPushPayload{
		Entries: toPush,
	}, a.cfg.ClusterSecret, a.cfg.MaxStreamBytes); err != nil {
		return 0, pulled, err
	}
	fTypeDone, rawDone, err := readRGST1Frame(conn, a.cfg.ClusterSecret, a.cfg.MaxStreamBytes)
	if err != nil {
		return 0, pulled, err
	}
	if fTypeDone != tcpFrameDone {
		return 0, pulled, ErrInvalidDatagram
	}
	var done tcpDonePayload
	if err := json.Unmarshal(rawDone, &done); err != nil {
		return 0, pulled, ErrInvalidDatagram
	}
	pushed = done.Applied
	a.tcpPushed.Add(uint64(pushed))
	return pushed, pulled, nil
}
