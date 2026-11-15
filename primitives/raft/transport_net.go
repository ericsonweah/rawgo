package raft

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

var (
	// ErrFrameTooLarge indicates an inbound or outbound Raft RPC payload exceeded MaxRPCBytes/MaxFrameBytes.
	ErrFrameTooLarge = errors.New("raft transport: RPC payload exceeds configured maximum bytes")
	// ErrUnauthorizedPeer indicates a peer RPC failed HMAC-SHA256 cluster authentication.
	ErrUnauthorizedPeer = errors.New("raft transport: peer HMAC signature verification failed")
	// ErrTransportClosed indicates a network transport has been closed.
	ErrTransportClosed = errors.New("raft transport: closed")
)

const (
	defaultMaxRPCBytes      = 16 << 20 // 16 MiB
	defaultTransportTimeout = 2 * time.Second
	raftSignatureHeader     = "X-RawGo-Raft-Signature"

	tcpFrameMagic       = "RFT1"
	tcpFrameHeaderSize  = 41 // [magic:4][rpcType:1][payloadLen:4][mac:32]
	tcpRPCRequestVote   = byte(1)
	tcpRPCAppendEntries = byte(2)
	tcpRPCInstallSnap   = byte(3)
	tcpRPCResponseBit   = byte(0x80)
	tcpRPCErrorResp     = byte(0xFF)
)

func computePeerMAC(secret string, rpcTag byte, payload []byte) [32]byte {
	var out [32]byte
	if secret == "" {
		return out
	}
	mac := hmac.New(sha256.New, []byte("rawgo-raft-rpc:"+secret))
	mac.Write([]byte{rpcTag})
	mac.Write(payload)
	copy(out[:], mac.Sum(nil))
	return out
}

func verifyPeerMAC(secret string, rpcTag byte, payload []byte, provided []byte) bool {
	if secret == "" {
		return true
	}
	if len(provided) != 32 {
		return false
	}
	want := computePeerMAC(secret, rpcTag, payload)
	return hmac.Equal(want[:], provided)
}

// HTTPServerOptions configures a Node's inbound Raft HTTP RPC handler.
type HTTPServerOptions struct {
	ClusterSecret string
	MaxRPCBytes   int64
}

// HTTPHandler returns an http.Handler serving Raft peer RPC endpoints:
//   - POST /raft/request-vote
//   - POST /raft/append-entries
//   - POST /raft/install-snapshot
//   - GET  /raft/status
func (n *Node) HTTPHandler(opts ...HTTPServerOptions) http.Handler {
	var cfg HTTPServerOptions
	if len(opts) > 0 {
		cfg = opts[0]
	}
	if cfg.MaxRPCBytes <= 0 {
		cfg.MaxRPCBytes = defaultMaxRPCBytes
	}

	readSignedJSON := func(w http.ResponseWriter, r *http.Request, rpcTag byte, dst any) bool {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return false
		}
		limited := http.MaxBytesReader(w, r.Body, cfg.MaxRPCBytes)
		defer limited.Close()
		raw, err := io.ReadAll(limited)
		if err != nil {
			var maxErr *http.MaxBytesError
			if errors.As(err, &maxErr) {
				http.Error(w, ErrFrameTooLarge.Error(), http.StatusRequestEntityTooLarge)
				return false
			}
			http.Error(w, "invalid request body", http.StatusBadRequest)
			return false
		}
		if cfg.ClusterSecret != "" {
			sigHex := strings.TrimSpace(r.Header.Get(raftSignatureHeader))
			sigBytes, decErr := hex.DecodeString(sigHex)
			if decErr != nil || !verifyPeerMAC(cfg.ClusterSecret, rpcTag, raw, sigBytes) {
				http.Error(w, ErrUnauthorizedPeer.Error(), http.StatusUnauthorized)
				return false
			}
		}
		if err := json.Unmarshal(raw, dst); err != nil {
			http.Error(w, "invalid JSON payload", http.StatusBadRequest)
			return false
		}
		return true
	}

	writeSignedJSON := func(w http.ResponseWriter, rpcTag byte, v any) {
		raw, err := json.Marshal(v)
		if err != nil {
			http.Error(w, "marshal error", http.StatusInternalServerError)
			return
		}
		if cfg.ClusterSecret != "" {
			mac := computePeerMAC(cfg.ClusterSecret, rpcTag|tcpRPCResponseBit, raw)
			w.Header().Set(raftSignatureHeader, hex.EncodeToString(mac[:]))
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(raw)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/raft/request-vote", func(w http.ResponseWriter, r *http.Request) {
		var req RequestVoteRequest
		if !readSignedJSON(w, r, tcpRPCRequestVote, &req) {
			return
		}
		resp := n.HandleRequestVote(req)
		writeSignedJSON(w, tcpRPCRequestVote, resp)
	})
	mux.HandleFunc("/raft/append-entries", func(w http.ResponseWriter, r *http.Request) {
		var req AppendEntriesRequest
		if !readSignedJSON(w, r, tcpRPCAppendEntries, &req) {
			return
		}
		resp := n.HandleAppendEntries(req)
		writeSignedJSON(w, tcpRPCAppendEntries, resp)
	})
	mux.HandleFunc("/raft/install-snapshot", func(w http.ResponseWriter, r *http.Request) {
		var req InstallSnapshotRequest
		if !readSignedJSON(w, r, tcpRPCInstallSnap, &req) {
			return
		}
		resp := n.HandleInstallSnapshot(req)
		writeSignedJSON(w, tcpRPCInstallSnap, resp)
	})
	mux.HandleFunc("/raft/status", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(n.Status())
	})
	return mux
}

// HTTPTransportConfig configures an outbound HTTP/JSON Raft peer Transport.
type HTTPTransportConfig struct {
	SelfID        string
	Peers         map[string]string // peerID -> base URL (e.g. "http://127.0.0.1:9001")
	ClusterSecret string
	MaxRPCBytes   int64
	Timeout       time.Duration
	Client        *http.Client
}

// HTTPTransport implements Transport over standard net/http with connection pooling,
// payload bounds, context deadlines, and optional HMAC-SHA256 peer authentication.
type HTTPTransport struct {
	mu          sync.RWMutex
	closed      bool
	selfID      string
	peers       map[string]string
	secret      string
	maxRPCBytes int64
	timeout     time.Duration
	client      *http.Client
	ownTr       *http.Transport
}

// NewHTTPTransport constructs a network HTTPTransport.
func NewHTTPTransport(cfg HTTPTransportConfig) *HTTPTransport {
	if cfg.MaxRPCBytes <= 0 {
		cfg.MaxRPCBytes = defaultMaxRPCBytes
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = defaultTransportTimeout
	}
	peersCopy := make(map[string]string, len(cfg.Peers))
	for id, u := range cfg.Peers {
		peersCopy[id] = strings.TrimRight(strings.TrimSpace(u), "/")
	}
	client := cfg.Client
	var ownTr *http.Transport
	if client == nil {
		ownTr = &http.Transport{
			MaxIdleConns:        64,
			MaxIdleConnsPerHost: 8,
			IdleConnTimeout:     30 * time.Second,
		}
		client = &http.Client{Transport: ownTr}
	}
	return &HTTPTransport{
		selfID:      cfg.SelfID,
		peers:       peersCopy,
		secret:      cfg.ClusterSecret,
		maxRPCBytes: cfg.MaxRPCBytes,
		timeout:     cfg.Timeout,
		client:      client,
		ownTr:       ownTr,
	}
}

// SetPeer registers or updates the base URL for a peer ID.
func (t *HTTPTransport) SetPeer(peerID, baseURL string) {
	t.mu.Lock()
	t.peers[peerID] = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	t.mu.Unlock()
}

// SetPeerAddress implements PeerAddressRegistrar for dynamic membership reconfiguration.
func (t *HTTPTransport) SetPeerAddress(peerID, addr string) {
	if strings.TrimSpace(peerID) == "" || strings.TrimSpace(addr) == "" {
		return
	}
	t.SetPeer(peerID, addr)
}

// RemovePeer removes a peer URL mapping from the HTTPTransport.
func (t *HTTPTransport) RemovePeer(peerID string) {
	t.mu.Lock()
	delete(t.peers, peerID)
	t.mu.Unlock()
}

// RemovePeerAddress implements PeerAddressRegistrar for dynamic membership reconfiguration.
func (t *HTTPTransport) RemovePeerAddress(peerID string) {
	t.RemovePeer(peerID)
}

func (t *HTTPTransport) callJSON(ctx context.Context, target, path string, rpcTag byte, reqBody any, respBody any) error {
	t.mu.RLock()
	if t.closed {
		t.mu.RUnlock()
		return ErrTransportClosed
	}
	baseURL, ok := t.peers[target]
	secret := t.secret
	maxBytes := t.maxRPCBytes
	timeout := t.timeout
	t.mu.RUnlock()

	if !ok || baseURL == "" {
		return fmt.Errorf("raft http transport: unknown peer %q", target)
	}
	rawReq, err := json.Marshal(reqBody)
	if err != nil {
		return err
	}
	if int64(len(rawReq)) > maxBytes {
		return ErrFrameTooLarge
	}

	if ctx == nil {
		ctx = context.Background()
	}
	if _, hasDeadline := ctx.Deadline(); !hasDeadline && timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+path, bytes.NewReader(rawReq))
	if err != nil {
		return err
	}
	httpReq.Header.Set("Content-Type", "application/json; charset=utf-8")
	if secret != "" {
		mac := computePeerMAC(secret, rpcTag, rawReq)
		httpReq.Header.Set(raftSignatureHeader, hex.EncodeToString(mac[:]))
	}

	resp, err := t.client.Do(httpReq)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	rawResp, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return err
	}
	if int64(len(rawResp)) > maxBytes {
		return ErrFrameTooLarge
	}
	if resp.StatusCode == http.StatusUnauthorized {
		return ErrUnauthorizedPeer
	}
	if resp.StatusCode == http.StatusRequestEntityTooLarge {
		return ErrFrameTooLarge
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("raft http transport: peer %s status %d: %s", target, resp.StatusCode, strings.TrimSpace(string(rawResp)))
	}
	if secret != "" {
		sigBytes, decErr := hex.DecodeString(strings.TrimSpace(resp.Header.Get(raftSignatureHeader)))
		if decErr != nil || !verifyPeerMAC(secret, rpcTag|tcpRPCResponseBit, rawResp, sigBytes) {
			return ErrUnauthorizedPeer
		}
	}
	return json.Unmarshal(rawResp, respBody)
}

// SendRequestVote sends a RequestVote RPC over HTTP.
func (t *HTTPTransport) SendRequestVote(ctx context.Context, target string, req RequestVoteRequest) (RequestVoteResponse, error) {
	var resp RequestVoteResponse
	err := t.callJSON(ctx, target, "/raft/request-vote", tcpRPCRequestVote, req, &resp)
	return resp, err
}

// SendAppendEntries sends an AppendEntries RPC over HTTP.
func (t *HTTPTransport) SendAppendEntries(ctx context.Context, target string, req AppendEntriesRequest) (AppendEntriesResponse, error) {
	var resp AppendEntriesResponse
	err := t.callJSON(ctx, target, "/raft/append-entries", tcpRPCAppendEntries, req, &resp)
	return resp, err
}

// SendInstallSnapshot sends an InstallSnapshot RPC over HTTP.
func (t *HTTPTransport) SendInstallSnapshot(ctx context.Context, target string, req InstallSnapshotRequest) (InstallSnapshotResponse, error) {
	var resp InstallSnapshotResponse
	err := t.callJSON(ctx, target, "/raft/install-snapshot", tcpRPCInstallSnap, req, &resp)
	return resp, err
}

// Close shuts down idle HTTP connections held by the transport.
func (t *HTTPTransport) Close() error {
	t.mu.Lock()
	t.closed = true
	ownTr := t.ownTr
	t.mu.Unlock()
	if ownTr != nil {
		ownTr.CloseIdleConnections()
	}
	return nil
}

// TCPTransportConfig configures a length-prefixed binary TCP Raft Transport.
type TCPTransportConfig struct {
	NodeID          string
	ListenAddr      string            // e.g. "127.0.0.1:0"
	Peers           map[string]string // peerID -> host:port
	ClusterSecret   string
	MaxFrameBytes   uint32
	MaxInboundConns int
	DialTimeout     time.Duration
	IOTimeout       time.Duration
}

type pooledTCPPeerConn struct {
	mu   sync.Mutex
	conn net.Conn
}

// TCPTransport implements Transport over persistent length-prefixed TCP sockets
// with frame size bounds, deadlines, HMAC-SHA256 peer authentication, and clean shutdown.
type TCPTransport struct {
	mu            sync.RWMutex
	closed        bool
	node          *Node
	cfg           TCPTransportConfig
	ln            net.Listener
	peers         map[string]string
	pool          map[string]*pooledTCPPeerConn
	inboundSem    chan struct{}
	activeInbound map[net.Conn]struct{}
	wg            sync.WaitGroup
}

// NewTCPTransport binds a TCP listener on cfg.ListenAddr and serves inbound Raft RPCs for node.
func NewTCPTransport(node *Node, cfg TCPTransportConfig) (*TCPTransport, error) {
	if cfg.MaxFrameBytes == 0 {
		cfg.MaxFrameBytes = defaultMaxRPCBytes
	}
	if cfg.MaxInboundConns <= 0 {
		cfg.MaxInboundConns = 128
	}
	if cfg.DialTimeout <= 0 {
		cfg.DialTimeout = time.Second
	}
	if cfg.IOTimeout <= 0 {
		cfg.IOTimeout = defaultTransportTimeout
	}
	if strings.TrimSpace(cfg.ListenAddr) == "" {
		cfg.ListenAddr = "127.0.0.1:0"
	}
	ln, err := net.Listen("tcp", cfg.ListenAddr)
	if err != nil {
		return nil, err
	}
	peersCopy := make(map[string]string, len(cfg.Peers))
	for k, v := range cfg.Peers {
		peersCopy[k] = strings.TrimSpace(v)
	}
	tr := &TCPTransport{
		node:          node,
		cfg:           cfg,
		ln:            ln,
		peers:         peersCopy,
		pool:          make(map[string]*pooledTCPPeerConn),
		inboundSem:    make(chan struct{}, cfg.MaxInboundConns),
		activeInbound: make(map[net.Conn]struct{}),
	}
	tr.wg.Add(1)
	go tr.acceptLoop()
	return tr, nil
}

// Addr returns the bound TCP listener address ("host:port").
func (t *TCPTransport) Addr() string {
	if t.ln == nil {
		return ""
	}
	return t.ln.Addr().String()
}

// SetPeers replaces or populates the peerID -> host:port address map.
func (t *TCPTransport) SetPeers(peers map[string]string) {
	for k, v := range peers {
		t.SetPeer(k, v)
	}
}

// SetPeer registers or updates a single peerID -> host:port address mapping.
func (t *TCPTransport) SetPeer(peerID, addr string) {
	peerID = strings.TrimSpace(peerID)
	addr = strings.TrimSpace(addr)
	if peerID == "" {
		return
	}
	var oldSlot *pooledTCPPeerConn
	t.mu.Lock()
	if prev, ok := t.peers[peerID]; ok && prev != addr {
		oldSlot = t.pool[peerID]
		delete(t.pool, peerID)
	}
	t.peers[peerID] = addr
	t.mu.Unlock()
	if oldSlot != nil {
		oldSlot.mu.Lock()
		if oldSlot.conn != nil {
			_ = oldSlot.conn.Close()
			oldSlot.conn = nil
		}
		oldSlot.mu.Unlock()
	}
}

// SetPeerAddress implements PeerAddressRegistrar for dynamic membership reconfiguration.
func (t *TCPTransport) SetPeerAddress(peerID, addr string) {
	if strings.TrimSpace(peerID) == "" || strings.TrimSpace(addr) == "" {
		return
	}
	t.SetPeer(peerID, addr)
}

// RemovePeer removes a peerID address mapping and closes any pooled outbound socket.
func (t *TCPTransport) RemovePeer(peerID string) {
	t.mu.Lock()
	delete(t.peers, peerID)
	oldSlot := t.pool[peerID]
	delete(t.pool, peerID)
	t.mu.Unlock()
	if oldSlot != nil {
		oldSlot.mu.Lock()
		if oldSlot.conn != nil {
			_ = oldSlot.conn.Close()
			oldSlot.conn = nil
		}
		oldSlot.mu.Unlock()
	}
}

// RemovePeerAddress implements PeerAddressRegistrar for dynamic membership reconfiguration.
func (t *TCPTransport) RemovePeerAddress(peerID string) {
	t.RemovePeer(peerID)
}

func (t *TCPTransport) acceptLoop() {
	defer t.wg.Done()
	for {
		conn, err := t.ln.Accept()
		if err != nil {
			t.mu.RLock()
			closed := t.closed
			t.mu.RUnlock()
			if closed || errors.Is(err, net.ErrClosed) {
				return
			}
			continue
		}
		select {
		case t.inboundSem <- struct{}{}:
		default:
			_ = conn.Close()
			continue
		}
		t.mu.Lock()
		if t.closed {
			t.mu.Unlock()
			<-t.inboundSem
			_ = conn.Close()
			return
		}
		t.activeInbound[conn] = struct{}{}
		t.mu.Unlock()

		t.wg.Add(1)
		go func(c net.Conn) {
			defer t.wg.Done()
			defer func() {
				<-t.inboundSem
				t.mu.Lock()
				delete(t.activeInbound, c)
				t.mu.Unlock()
				_ = c.Close()
			}()
			t.serveInboundConn(c)
		}(conn)
	}
}

func writeTCPFrame(w io.Writer, secret string, maxFrame uint32, rpcType byte, payload []byte) error {
	if uint32(len(payload)) > maxFrame {
		return ErrFrameTooLarge
	}
	var hdr [tcpFrameHeaderSize]byte
	copy(hdr[0:4], tcpFrameMagic)
	hdr[4] = rpcType
	binary.BigEndian.PutUint32(hdr[5:9], uint32(len(payload)))
	mac := computePeerMAC(secret, rpcType, payload)
	copy(hdr[9:41], mac[:])
	if _, err := w.Write(hdr[:]); err != nil {
		return err
	}
	if len(payload) > 0 {
		if _, err := w.Write(payload); err != nil {
			return err
		}
	}
	return nil
}

func readTCPFrame(r io.Reader, secret string, maxFrame uint32) (byte, []byte, error) {
	var hdr [tcpFrameHeaderSize]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return 0, nil, err
	}
	if string(hdr[0:4]) != tcpFrameMagic {
		return 0, nil, errors.New("raft tcp transport: invalid frame magic")
	}
	rpcType := hdr[4]
	payloadLen := binary.BigEndian.Uint32(hdr[5:9])
	if payloadLen > maxFrame {
		return 0, nil, ErrFrameTooLarge
	}
	payload := make([]byte, payloadLen)
	if payloadLen > 0 {
		if _, err := io.ReadFull(r, payload); err != nil {
			return 0, nil, err
		}
	}
	if !verifyPeerMAC(secret, rpcType, payload, hdr[9:41]) {
		return 0, nil, ErrUnauthorizedPeer
	}
	return rpcType, payload, nil
}

func (t *TCPTransport) serveInboundConn(conn net.Conn) {
	for {
		_ = conn.SetReadDeadline(time.Now().Add(30 * time.Second))
		rpcType, payload, err := readTCPFrame(conn, t.cfg.ClusterSecret, t.cfg.MaxFrameBytes)
		if err != nil {
			if errors.Is(err, ErrUnauthorizedPeer) || errors.Is(err, ErrFrameTooLarge) {
				_ = conn.SetWriteDeadline(time.Now().Add(t.cfg.IOTimeout))
				_ = writeTCPFrame(conn, t.cfg.ClusterSecret, t.cfg.MaxFrameBytes, tcpRPCErrorResp, []byte(err.Error()))
			}
			return
		}
		var respBytes []byte
		var respType = rpcType | tcpRPCResponseBit
		switch rpcType {
		case tcpRPCRequestVote:
			var req RequestVoteRequest
			if err := json.Unmarshal(payload, &req); err != nil {
				respType = tcpRPCErrorResp
				respBytes = []byte(err.Error())
			} else {
				resp := t.node.HandleRequestVote(req)
				respBytes, _ = json.Marshal(resp)
			}
		case tcpRPCAppendEntries:
			var req AppendEntriesRequest
			if err := json.Unmarshal(payload, &req); err != nil {
				respType = tcpRPCErrorResp
				respBytes = []byte(err.Error())
			} else {
				resp := t.node.HandleAppendEntries(req)
				respBytes, _ = json.Marshal(resp)
			}
		case tcpRPCInstallSnap:
			var req InstallSnapshotRequest
			if err := json.Unmarshal(payload, &req); err != nil {
				respType = tcpRPCErrorResp
				respBytes = []byte(err.Error())
			} else {
				resp := t.node.HandleInstallSnapshot(req)
				respBytes, _ = json.Marshal(resp)
			}
		default:
			respType = tcpRPCErrorResp
			respBytes = []byte("unknown raft rpc type")
		}
		_ = conn.SetWriteDeadline(time.Now().Add(t.cfg.IOTimeout))
		if err := writeTCPFrame(conn, t.cfg.ClusterSecret, t.cfg.MaxFrameBytes, respType, respBytes); err != nil {
			return
		}
	}
}

func (t *TCPTransport) getPeerSlot(target string) (*pooledTCPPeerConn, string, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return nil, "", ErrTransportClosed
	}
	addr, ok := t.peers[target]
	if !ok || addr == "" {
		return nil, "", fmt.Errorf("raft tcp transport: unknown peer %q", target)
	}
	slot, ok := t.pool[target]
	if !ok {
		slot = &pooledTCPPeerConn{}
		t.pool[target] = slot
	}
	return slot, addr, nil
}

func (t *TCPTransport) callTCP(ctx context.Context, target string, rpcType byte, reqObj any, respObj any) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	slot, addr, err := t.getPeerSlot(target)
	if err != nil {
		return err
	}
	rawReq, err := json.Marshal(reqObj)
	if err != nil {
		return err
	}
	if uint32(len(rawReq)) > t.cfg.MaxFrameBytes {
		return ErrFrameTooLarge
	}

	slot.mu.Lock()
	defer slot.mu.Unlock()

	for attempt := 0; attempt < 2; attempt++ {
		t.mu.RLock()
		closed := t.closed
		t.mu.RUnlock()
		if closed {
			return ErrTransportClosed
		}
		if slot.conn == nil {
			dialer := net.Dialer{Timeout: t.cfg.DialTimeout}
			c, dialErr := dialer.DialContext(ctx, "tcp", addr)
			if dialErr != nil {
				return dialErr
			}
			slot.conn = c
		}
		deadline := time.Now().Add(t.cfg.IOTimeout)
		if ctxDL, ok := ctx.Deadline(); ok && ctxDL.Before(deadline) {
			deadline = ctxDL
		}
		_ = slot.conn.SetDeadline(deadline)

		doneIO := make(chan struct{})
		go func(c net.Conn) {
			select {
			case <-ctx.Done():
				_ = c.SetDeadline(time.Now())
			case <-doneIO:
			}
		}(slot.conn)

		wErr := writeTCPFrame(slot.conn, t.cfg.ClusterSecret, t.cfg.MaxFrameBytes, rpcType, rawReq)
		var gotType byte
		var respBytes []byte
		var rErr error
		if wErr == nil {
			gotType, respBytes, rErr = readTCPFrame(slot.conn, t.cfg.ClusterSecret, t.cfg.MaxFrameBytes)
		}
		close(doneIO)

		ioErr := wErr
		if ioErr == nil {
			ioErr = rErr
		}
		if ioErr != nil {
			_ = slot.conn.Close()
			slot.conn = nil
			if errors.Is(ioErr, ErrUnauthorizedPeer) || errors.Is(ioErr, ErrFrameTooLarge) || ctx.Err() != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				return ioErr
			}
			if attempt == 0 {
				continue
			}
			return ioErr
		}
		if gotType == tcpRPCErrorResp {
			msg := string(respBytes)
			if strings.Contains(msg, ErrUnauthorizedPeer.Error()) {
				return ErrUnauthorizedPeer
			}
			if strings.Contains(msg, ErrFrameTooLarge.Error()) {
				return ErrFrameTooLarge
			}
			return fmt.Errorf("raft tcp remote error: %s", msg)
		}
		if gotType != (rpcType | tcpRPCResponseBit) {
			_ = slot.conn.Close()
			slot.conn = nil
			return fmt.Errorf("raft tcp transport: unexpected response type 0x%x", gotType)
		}
		return json.Unmarshal(respBytes, respObj)
	}
	return errors.New("raft tcp transport: retry exhausted")
}

// SendRequestVote sends a RequestVote RPC over TCP.
func (t *TCPTransport) SendRequestVote(ctx context.Context, target string, req RequestVoteRequest) (RequestVoteResponse, error) {
	var resp RequestVoteResponse
	err := t.callTCP(ctx, target, tcpRPCRequestVote, req, &resp)
	return resp, err
}

// SendAppendEntries sends an AppendEntries RPC over TCP.
func (t *TCPTransport) SendAppendEntries(ctx context.Context, target string, req AppendEntriesRequest) (AppendEntriesResponse, error) {
	var resp AppendEntriesResponse
	err := t.callTCP(ctx, target, tcpRPCAppendEntries, req, &resp)
	return resp, err
}

// SendInstallSnapshot sends an InstallSnapshot RPC over TCP.
func (t *TCPTransport) SendInstallSnapshot(ctx context.Context, target string, req InstallSnapshotRequest) (InstallSnapshotResponse, error) {
	var resp InstallSnapshotResponse
	err := t.callTCP(ctx, target, tcpRPCInstallSnap, req, &resp)
	return resp, err
}

// Close stops accepting inbound TCP connections, closes all active inbound and pooled outbound sockets, and waits for worker goroutines.
func (t *TCPTransport) Close() error {
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return nil
	}
	t.closed = true
	ln := t.ln
	inbound := make([]net.Conn, 0, len(t.activeInbound))
	for c := range t.activeInbound {
		inbound = append(inbound, c)
	}
	slots := make([]*pooledTCPPeerConn, 0, len(t.pool))
	for _, s := range t.pool {
		slots = append(slots, s)
	}
	t.mu.Unlock()

	var firstErr error
	if ln != nil {
		if err := ln.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
			firstErr = err
		}
	}
	for _, c := range inbound {
		_ = c.Close()
	}
	for _, s := range slots {
		s.mu.Lock()
		if s.conn != nil {
			_ = s.conn.Close()
			s.conn = nil
		}
		s.mu.Unlock()
	}
	t.wg.Wait()
	return firstErr
}
