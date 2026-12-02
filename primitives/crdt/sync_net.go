package crdt

import (
	"bufio"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// WireMagic is the 5-byte frame magic prefix for the RCRD1 TCP wire protocol.
	WireMagic = "RCRD1"

	// DefaultMaxFrameBytes is the default maximum TCP/HTTP wire payload size (4 MiB).
	DefaultMaxFrameBytes uint32 = 4 << 20

	defaultMaxConns  = 128
	defaultIOTimeout = 10 * time.Second

	// Frame header: 5B magic ("RCRD1") + 1B type + 4B big-endian length + 32B HMAC-SHA256 = 42 bytes.
	wireHeaderBytes = 42

	frameHello     uint8 = 1
	frameHelloAck  uint8 = 2
	framePushDelta uint8 = 3
	frameSyncDone  uint8 = 4
	frameError     uint8 = 5
)

var (
	ErrFrameTooLarge = errors.New("crdt: wire frame exceeds MaxFrameBytes")
	ErrInvalidFrame  = errors.New("crdt: invalid RCRD1 wire frame")
	ErrAuthFailed    = errors.New("crdt: cluster HMAC-SHA256 authentication failed")
	ErrNodeClosed    = errors.New("crdt: sync node is closed")
)

// SyncStats tracks cumulative operational counters for a SyncNode across TCP and HTTP syncs.
type SyncStats struct {
	SyncRuns           uint64 `json:"sync_runs"`
	ShortCircuits      uint64 `json:"short_circuits"`
	OpsPushed          uint64 `json:"ops_pushed"`
	OpsPulled          uint64 `json:"ops_pulled"`
	FullStateFallbacks uint64 `json:"full_state_fallbacks"`
	AuthFailures       uint64 `json:"auth_failures"`
}

// SyncReport summarizes the outcome of a single SyncDocumentTCP anti-entropy session.
type SyncReport struct {
	DocID            string `json:"doc_id"`
	PeerNodeID       string `json:"peer_node_id"`
	ShortCircuited   bool   `json:"short_circuited"`
	FullStateUsed    bool   `json:"full_state_used"`
	Converged        bool   `json:"converged"`
	OpsPushed        int    `json:"ops_pushed"`
	OpsPulled        int    `json:"ops_pulled"`
	MerkleDigest     string `json:"merkle_digest"`
}

// SyncNodeConfig configures a multi-master CRDT SyncNode.
type SyncNodeConfig struct {
	NodeID        string
	ListenAddr    string
	ClusterSecret string
	MaxFrameBytes uint32
	MaxConns      int
	IOTimeout     time.Duration
	DocOptions    DocumentOptions
	Store         *DocumentStore
}

type helloPayload struct {
	DocID          string      `json:"doc_id"`
	FromNodeID     string      `json:"from_node_id"`
	VClock         VectorClock `json:"vclock"`
	CompactedClock VectorClock `json:"compacted_clock,omitempty"`
	MerkleDigest   string      `json:"merkle_digest"`
}

type helloAckPayload struct {
	DocID          string      `json:"doc_id"`
	FromNodeID     string      `json:"from_node_id"`
	VClock         VectorClock `json:"vclock"`
	CompactedClock VectorClock `json:"compacted_clock,omitempty"`
	MerkleDigest   string      `json:"merkle_digest"`
	ShortCircuit   bool        `json:"short_circuit,omitempty"`
	Delta          *DeltaBatch `json:"delta,omitempty"`
}

type pushDeltaPayload struct {
	DocID          string      `json:"doc_id"`
	FromNodeID     string      `json:"from_node_id"`
	Delta          *DeltaBatch `json:"delta,omitempty"`
	PostSyncDigest string      `json:"post_sync_digest"`
}

type syncDonePayload struct {
	DocID             string            `json:"doc_id"`
	FromNodeID        string            `json:"from_node_id"`
	Converged         bool              `json:"converged"`
	MerkleDigest      string            `json:"merkle_digest"`
	ReconcileSnapshot *DocumentSnapshot `json:"reconcile_snapshot,omitempty"`
}

type errorPayload struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// SyncNode manages CRDT Documents and serves "RCRD1" framed TCP anti-entropy sync and HTTP endpoints.
type SyncNode struct {
	mu          sync.RWMutex
	cfg         SyncNodeConfig
	docs        map[string]*Document
	listener    net.Listener
	activeConns map[net.Conn]struct{}
	connSem     chan struct{}
	wg          sync.WaitGroup
	closed      bool

	syncRuns           atomic.Uint64
	shortCircuits      atomic.Uint64
	opsPushed          atomic.Uint64
	opsPulled          atomic.Uint64
	fullStateFallbacks atomic.Uint64
	authFailures       atomic.Uint64
}

// NewSyncNode creates a SyncNode without opening network listeners until StartTCP is called.
func NewSyncNode(cfg SyncNodeConfig) *SyncNode {
	if strings.TrimSpace(cfg.NodeID) == "" {
		cfg.NodeID = "node-1"
	} else {
		cfg.NodeID = strings.TrimSpace(cfg.NodeID)
	}
	if cfg.MaxFrameBytes == 0 {
		cfg.MaxFrameBytes = DefaultMaxFrameBytes
	}
	if cfg.MaxConns <= 0 {
		cfg.MaxConns = defaultMaxConns
	}
	if cfg.IOTimeout <= 0 {
		cfg.IOTimeout = defaultIOTimeout
	}

	n := &SyncNode{
		cfg:         cfg,
		docs:        make(map[string]*Document),
		activeConns: make(map[net.Conn]struct{}),
		connSem:     make(chan struct{}, cfg.MaxConns),
	}

	if cfg.Store != nil {
		for _, id := range cfg.Store.DocumentIDs() {
			if storedDoc, ok := cfg.Store.GetDocument(id); ok {
				n.docs[id] = storedDoc.cloneForNode(cfg.NodeID, cfg.DocOptions)
			}
		}
	}
	return n
}

// NodeID returns this SyncNode's replica identifier.
func (n *SyncNode) NodeID() string {
	return n.cfg.NodeID
}

// Addr returns the bound TCP listener address if StartTCP has been called, or empty string otherwise.
func (n *SyncNode) Addr() string {
	n.mu.RLock()
	defer n.mu.RUnlock()
	if n.listener == nil {
		return ""
	}
	return n.listener.Addr().String()
}

// Stats returns an atomic snapshot of the node's SyncStats counters.
func (n *SyncNode) Stats() SyncStats {
	return SyncStats{
		SyncRuns:           n.syncRuns.Load(),
		ShortCircuits:      n.shortCircuits.Load(),
		OpsPushed:          n.opsPushed.Load(),
		OpsPulled:          n.opsPulled.Load(),
		FullStateFallbacks: n.fullStateFallbacks.Load(),
		AuthFailures:       n.authFailures.Load(),
	}
}

// GetDocument looks up a managed Document by docID.
func (n *SyncNode) GetDocument(docID string) (*Document, bool) {
	n.mu.RLock()
	defer n.mu.RUnlock()
	doc, ok := n.docs[docID]
	return doc, ok
}

// GetOrCreateDocument retrieves or initializes a managed Document for docID.
func (n *SyncNode) GetOrCreateDocument(docID string) *Document {
	docID = strings.TrimSpace(docID)
	if docID == "" {
		docID = "doc-default"
	}
	n.mu.RLock()
	if doc, ok := n.docs[docID]; ok {
		n.mu.RUnlock()
		return doc
	}
	n.mu.RUnlock()

	n.mu.Lock()
	defer n.mu.Unlock()
	if doc, ok := n.docs[docID]; ok {
		return doc
	}
	doc := NewDocumentWithOptions(docID, n.cfg.NodeID, n.cfg.DocOptions)
	n.docs[docID] = doc
	return doc
}

// PutDocument registers or replaces a Document instance on this SyncNode.
func (n *SyncNode) PutDocument(doc *Document) {
	if doc == nil {
		return
	}
	n.mu.Lock()
	n.docs[doc.DocID] = doc
	n.mu.Unlock()
	if n.cfg.Store != nil {
		_ = n.cfg.Store.SaveDocument(doc)
	}
}

// DocumentIDs returns sorted IDs of all documents managed by this SyncNode.
func (n *SyncNode) DocumentIDs() []string {
	n.mu.RLock()
	defer n.mu.RUnlock()
	ids := make([]string, 0, len(n.docs))
	for id := range n.docs {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

func (n *SyncNode) persistDocIfConfigured(doc *Document) {
	if n.cfg.Store != nil && doc != nil {
		_ = n.cfg.Store.SaveDocument(doc)
	}
}

// StartTCP starts serving the "RCRD1" framed TCP sync protocol on addr (or cfg.ListenAddr / "127.0.0.1:0")
// and returns the bound listener address.
func (n *SyncNode) StartTCP(addr string) (string, error) {
	n.mu.Lock()
	if n.closed {
		n.mu.Unlock()
		return "", ErrNodeClosed
	}
	if n.listener != nil {
		bound := n.listener.Addr().String()
		n.mu.Unlock()
		return bound, nil
	}
	if strings.TrimSpace(addr) == "" {
		addr = strings.TrimSpace(n.cfg.ListenAddr)
	}
	if addr == "" {
		addr = "127.0.0.1:0"
	}

	ln, err := net.Listen("tcp", addr)
	if err != nil {
		n.mu.Unlock()
		return "", err
	}
	n.listener = ln
	boundAddr := ln.Addr().String()
	n.wg.Add(1)
	n.mu.Unlock()

	go n.acceptLoop(ln)
	return boundAddr, nil
}

func (n *SyncNode) acceptLoop(ln net.Listener) {
	defer n.wg.Done()
	for {
		conn, err := ln.Accept()
		if err != nil {
			n.mu.RLock()
			closed := n.closed
			n.mu.RUnlock()
			if closed || errors.Is(err, net.ErrClosed) {
				return
			}
			continue
		}

		// Bounded concurrency admission
		select {
		case n.connSem <- struct{}{}:
		default:
			_ = conn.Close()
			continue
		}

		n.mu.Lock()
		if n.closed {
			n.mu.Unlock()
			<-n.connSem
			_ = conn.Close()
			return
		}
		n.activeConns[conn] = struct{}{}
		n.wg.Add(1)
		n.mu.Unlock()

		go func(c net.Conn) {
			defer func() {
				_ = c.Close()
				n.mu.Lock()
				delete(n.activeConns, c)
				n.mu.Unlock()
				<-n.connSem
				n.wg.Done()
			}()
			n.handleInboundConn(c)
		}(conn)
	}
}

// Close gracefully shuts down the TCP listener, aborts active connections, and waits for workers to exit.
func (n *SyncNode) Close() error {
	n.mu.Lock()
	if n.closed {
		n.mu.Unlock()
		return nil
	}
	n.closed = true
	ln := n.listener
	n.listener = nil
	conns := make([]net.Conn, 0, len(n.activeConns))
	for c := range n.activeConns {
		conns = append(conns, c)
	}
	n.mu.Unlock()

	var firstErr error
	if ln != nil {
		if err := ln.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
			firstErr = err
		}
	}
	for _, c := range conns {
		_ = c.Close()
	}
	n.wg.Wait()
	return firstErr
}

func computeFrameMAC(secret string, hdrPrefix []byte, payload []byte) [32]byte {
	var out [32]byte
	if secret == "" {
		return out
	}
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write(hdrPrefix)
	_, _ = mac.Write(payload)
	_ = mac.Sum(out[:0])
	return out
}

var crdtConnReaderPool = sync.Pool{
	New: func() any {
		return bufio.NewReaderSize(nil, 4096)
	},
}

func acquireConnReader(r io.Reader) *bufio.Reader {
	br := crdtConnReaderPool.Get().(*bufio.Reader)
	br.Reset(r)
	return br
}

func releaseConnReader(br *bufio.Reader) {
	br.Reset(nil)
	crdtConnReaderPool.Put(br)
}

func (n *SyncNode) writeFrame(w io.Writer, frameType uint8, v any) error {
	payload, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if uint64(len(payload)) > uint64(n.cfg.MaxFrameBytes) {
		return ErrFrameTooLarge
	}

	var hdr [wireHeaderBytes]byte
	copy(hdr[0:5], WireMagic)
	hdr[5] = frameType
	binary.BigEndian.PutUint32(hdr[6:10], uint32(len(payload)))
	mac := computeFrameMAC(n.cfg.ClusterSecret, hdr[0:10], payload)
	copy(hdr[10:42], mac[:])

	bufs := net.Buffers{hdr[:], payload}
	_, err = (&bufs).WriteTo(w)
	return err
}

func (n *SyncNode) readFrame(r io.Reader, verifyAuth bool) (uint8, []byte, error) {
	var hdr [wireHeaderBytes]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return 0, nil, err
	}
	if string(hdr[0:5]) != WireMagic {
		return 0, nil, fmt.Errorf("%w: bad magic %q", ErrInvalidFrame, string(hdr[0:5]))
	}
	frameType := hdr[5]
	payloadLen := binary.BigEndian.Uint32(hdr[6:10])
	if payloadLen > n.cfg.MaxFrameBytes {
		return frameType, nil, ErrFrameTooLarge
	}

	payload := make([]byte, payloadLen)
	if payloadLen > 0 {
		if _, err := io.ReadFull(r, payload); err != nil {
			return frameType, nil, err
		}
	}

	// If peer sent an unauthenticated error frame (e.g. reporting auth_failed), allow parsing the error before MAC check
	// only when frameType == frameError and MAC mismatch; otherwise enforce strict constant-time HMAC-SHA256.
	if verifyAuth && n.cfg.ClusterSecret != "" {
		expectedMAC := computeFrameMAC(n.cfg.ClusterSecret, hdr[0:10], payload)
		if !hmac.Equal(hdr[10:42], expectedMAC[:]) {
			if frameType == frameError {
				var ep errorPayload
				if json.Unmarshal(payload, &ep) == nil && ep.Code == "auth_failed" {
					n.authFailures.Add(1)
					return frameError, payload, ErrAuthFailed
				}
			}
			n.authFailures.Add(1)
			return frameType, nil, ErrAuthFailed
		}
	}
	return frameType, payload, nil
}

func (n *SyncNode) writeErrorFrame(w io.Writer, code, msg string) error {
	payload, err := json.Marshal(errorPayload{Code: code, Message: msg})
	if err != nil {
		return err
	}
	var hdr [wireHeaderBytes]byte
	copy(hdr[0:5], WireMagic)
	hdr[5] = frameError
	binary.BigEndian.PutUint32(hdr[6:10], uint32(len(payload)))
	mac := computeFrameMAC(n.cfg.ClusterSecret, hdr[0:10], payload)
	copy(hdr[10:42], mac[:])
	bufs := net.Buffers{hdr[:], payload}
	_, err = (&bufs).WriteTo(w)
	return err
}

func (n *SyncNode) sendErrorAndHalfClose(conn net.Conn, code, msg string) {
	// Drain a small bounded window if unread bytes remain so the OS TCP stack does not emit an immediate RST
	// that races ahead of the outbound error frame.
	_ = conn.SetReadDeadline(time.Now().Add(20 * time.Millisecond))
	_, _ = io.CopyN(io.Discard, conn, 64<<10)
	_ = conn.SetWriteDeadline(time.Now().Add(n.cfg.IOTimeout))
	_ = n.writeErrorFrame(conn, code, msg)
	if tc, ok := conn.(*net.TCPConn); ok {
		_ = tc.CloseWrite()
	}
	_ = conn.SetReadDeadline(time.Now().Add(50 * time.Millisecond))
	var b [1]byte
	_, _ = conn.Read(b[:])
}

func (n *SyncNode) readPendingRemoteError(conn net.Conn, r io.Reader) error {
	_ = conn.SetReadDeadline(time.Now().Add(50 * time.Millisecond))
	fType, payload, err := n.readFrame(r, false)
	if err != nil || fType != frameError {
		return nil
	}
	var ep errorPayload
	if json.Unmarshal(payload, &ep) != nil {
		return nil
	}
	switch ep.Code {
	case "auth_failed":
		n.authFailures.Add(1)
		return ErrAuthFailed
	case "frame_too_large":
		return ErrFrameTooLarge
	case "payload_too_large":
		return ErrPayloadTooLarge
	default:
		return fmt.Errorf("crdt: remote error (%s): %s", ep.Code, ep.Message)
	}
}

func (n *SyncNode) handleInboundConn(conn net.Conn) {
	_ = conn.SetDeadline(time.Now().Add(n.cfg.IOTimeout))
	br := acquireConnReader(conn)
	defer releaseConnReader(br)

	fType, payload, err := n.readFrame(br, true)
	if err != nil {
		if errors.Is(err, ErrAuthFailed) {
			n.sendErrorAndHalfClose(conn, "auth_failed", ErrAuthFailed.Error())
			return
		}
		if errors.Is(err, ErrFrameTooLarge) {
			n.sendErrorAndHalfClose(conn, "frame_too_large", ErrFrameTooLarge.Error())
			return
		}
		return
	}

	if fType != frameHello {
		n.sendErrorAndHalfClose(conn, "unexpected_frame", "expected RCRD1 HELLO frame")
		return
	}

	var hello helloPayload
	if err := json.Unmarshal(payload, &hello); err != nil || strings.TrimSpace(hello.DocID) == "" {
		n.sendErrorAndHalfClose(conn, "bad_hello", "invalid HELLO payload")
		return
	}

	doc := n.GetOrCreateDocument(hello.DocID)
	_, localVClock, localCompacted, localDigest := doc.SnapshotSyncMeta()

	// 1-RTT Short-Circuit: if MerkleDigest and VectorClock already match, transfer 0 ops!
	if localDigest == hello.MerkleDigest && localVClock.Compare(hello.VClock) == CausalEqual {
		ack := helloAckPayload{
			DocID:          doc.DocID,
			FromNodeID:     n.cfg.NodeID,
			VClock:         localVClock,
			CompactedClock: localCompacted,
			MerkleDigest:   localDigest,
			ShortCircuit:   true,
		}
		if err := n.writeFrame(conn, frameHelloAck, ack); err == nil {
			n.shortCircuits.Add(1)
			n.syncRuns.Add(1)
		}
		return
	}

	deltaOut := doc.ExportDeltaSince(hello.VClock)
	ack := helloAckPayload{
		DocID:          doc.DocID,
		FromNodeID:     n.cfg.NodeID,
		VClock:         localVClock,
		CompactedClock: localCompacted,
		MerkleDigest:   localDigest,
		ShortCircuit:   false,
		Delta:          &deltaOut,
	}
	if err := n.writeFrame(conn, frameHelloAck, ack); err != nil {
		if errors.Is(err, ErrFrameTooLarge) {
			n.sendErrorAndHalfClose(conn, "frame_too_large", ErrFrameTooLarge.Error())
		}
		return
	}

	// Read peer's incremental delta (or full state fallback)
	fType2, payload2, err := n.readFrame(br, true)
	if err != nil {
		if errors.Is(err, ErrAuthFailed) {
			n.sendErrorAndHalfClose(conn, "auth_failed", ErrAuthFailed.Error())
		} else if errors.Is(err, ErrFrameTooLarge) {
			n.sendErrorAndHalfClose(conn, "frame_too_large", ErrFrameTooLarge.Error())
		}
		return
	}
	if fType2 != framePushDelta {
		return
	}

	var push pushDeltaPayload
	if err := json.Unmarshal(payload2, &push); err != nil {
		return
	}

	opsPulled := 0
	fullFallback := deltaOut.FullStateRequired
	if push.Delta != nil {
		if _, err := doc.ApplyDeltaChecked(*push.Delta); err != nil {
			n.sendErrorAndHalfClose(conn, "payload_too_large", err.Error())
			return
		}
		opsPulled = len(push.Delta.Ops)
		if push.Delta.FullStateRequired {
			fullFallback = true
		}
	}

	finalDigest := doc.MerkleDigest()
	converged := finalDigest == push.PostSyncDigest
	var reconcileSnap *DocumentSnapshot
	if !converged {
		reconcileSnap = doc.ExportSnapshot()
	}

	n.persistDocIfConfigured(doc)

	done := syncDonePayload{
		DocID:             doc.DocID,
		FromNodeID:        n.cfg.NodeID,
		Converged:         converged,
		MerkleDigest:      finalDigest,
		ReconcileSnapshot: reconcileSnap,
	}
	if err := n.writeFrame(conn, frameSyncDone, done); err != nil {
		return
	}

	n.opsPushed.Add(uint64(len(deltaOut.Ops)))
	n.opsPulled.Add(uint64(opsPulled))
	if fullFallback {
		n.fullStateFallbacks.Add(1)
	}
	n.syncRuns.Add(1)
}

// SyncDocumentTCP executes a bidirectional "RCRD1" framed TCP anti-entropy & delta sync with peerAddr for docID.
func (n *SyncNode) SyncDocumentTCP(ctx context.Context, peerAddr, docID string) (SyncReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	n.mu.RLock()
	closed := n.closed
	n.mu.RUnlock()
	if closed {
		return SyncReport{}, ErrNodeClosed
	}

	dialer := net.Dialer{Timeout: n.cfg.IOTimeout}
	conn, err := dialer.DialContext(ctx, "tcp", peerAddr)
	if err != nil {
		return SyncReport{}, err
	}
	defer conn.Close()

	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	} else {
		_ = conn.SetDeadline(time.Now().Add(n.cfg.IOTimeout))
	}

	// Abort socket immediately if ctx is cancelled mid-exchange.
	if ctx.Done() != nil {
		stop := context.AfterFunc(ctx, func() {
			_ = conn.Close()
		})
		defer stop()
	}

	br := acquireConnReader(conn)
	defer releaseConnReader(br)

	doc := n.GetOrCreateDocument(docID)
	dID, localVClock, localCompacted, localDigest := doc.SnapshotSyncMeta()

	hello := helloPayload{
		DocID:          dID,
		FromNodeID:     n.cfg.NodeID,
		VClock:         localVClock,
		CompactedClock: localCompacted,
		MerkleDigest:   localDigest,
	}
	if err := n.writeFrame(conn, frameHello, hello); err != nil {
		if remErr := n.readPendingRemoteError(conn, br); remErr != nil {
			return SyncReport{}, remErr
		}
		if ctx.Err() != nil {
			return SyncReport{}, ctx.Err()
		}
		return SyncReport{}, err
	}

	fType, ackBytes, err := n.readFrame(br, true)
	if err != nil {
		if errors.Is(err, ErrAuthFailed) {
			return SyncReport{}, ErrAuthFailed
		}
		if ctx.Err() != nil {
			return SyncReport{}, ctx.Err()
		}
		return SyncReport{}, err
	}

	if fType == frameError {
		var ep errorPayload
		_ = json.Unmarshal(ackBytes, &ep)
		switch ep.Code {
		case "auth_failed":
			n.authFailures.Add(1)
			return SyncReport{}, ErrAuthFailed
		case "frame_too_large":
			return SyncReport{}, ErrFrameTooLarge
		default:
			return SyncReport{}, fmt.Errorf("crdt: remote error (%s): %s", ep.Code, ep.Message)
		}
	}
	if fType != frameHelloAck {
		return SyncReport{}, fmt.Errorf("%w: expected HELLO_ACK, got %d", ErrInvalidFrame, fType)
	}

	var ack helloAckPayload
	if err := json.Unmarshal(ackBytes, &ack); err != nil {
		return SyncReport{}, err
	}

	if ack.ShortCircuit {
		n.shortCircuits.Add(1)
		n.syncRuns.Add(1)
		return SyncReport{
			DocID:          dID,
			PeerNodeID:     ack.FromNodeID,
			ShortCircuited: true,
			Converged:      true,
			MerkleDigest:   ack.MerkleDigest,
		}, nil
	}

	// Export our unseen delta for peer BEFORE applying peer's delta so we only send what peer lacks.
	deltaOut := doc.ExportDeltaSince(ack.VClock)

	opsPulled := 0
	fullStateUsed := deltaOut.FullStateRequired
	if ack.Delta != nil {
		if _, err := doc.ApplyDeltaChecked(*ack.Delta); err != nil {
			return SyncReport{}, err
		}
		opsPulled = len(ack.Delta.Ops)
		if ack.Delta.FullStateRequired {
			fullStateUsed = true
		}
	}

	postDigest := doc.MerkleDigest()
	push := pushDeltaPayload{
		DocID:          dID,
		FromNodeID:     n.cfg.NodeID,
		Delta:          &deltaOut,
		PostSyncDigest: postDigest,
	}
	if err := n.writeFrame(conn, framePushDelta, push); err != nil {
		if remErr := n.readPendingRemoteError(conn, br); remErr != nil {
			return SyncReport{}, remErr
		}
		if ctx.Err() != nil {
			return SyncReport{}, ctx.Err()
		}
		return SyncReport{}, err
	}

	fTypeDone, doneBytes, err := n.readFrame(br, true)
	if err != nil {
		if errors.Is(err, ErrAuthFailed) {
			return SyncReport{}, ErrAuthFailed
		}
		if ctx.Err() != nil {
			return SyncReport{}, ctx.Err()
		}
		return SyncReport{}, err
	}
	if fTypeDone == frameError {
		var ep errorPayload
		_ = json.Unmarshal(doneBytes, &ep)
		switch ep.Code {
		case "auth_failed":
			n.authFailures.Add(1)
			return SyncReport{}, ErrAuthFailed
		case "frame_too_large":
			return SyncReport{}, ErrFrameTooLarge
		case "payload_too_large":
			return SyncReport{}, ErrPayloadTooLarge
		default:
			return SyncReport{}, fmt.Errorf("crdt: remote sync error (%s): %s", ep.Code, ep.Message)
		}
	}
	if fTypeDone != frameSyncDone {
		return SyncReport{}, fmt.Errorf("%w: expected SYNC_DONE, got %d", ErrInvalidFrame, fTypeDone)
	}

	var done syncDonePayload
	if err := json.Unmarshal(doneBytes, &done); err != nil {
		return SyncReport{}, err
	}
	if !done.Converged && done.ReconcileSnapshot != nil {
		doc.mu.Lock()
		doc.mergeSnapshotLocked(done.ReconcileSnapshot)
		doc.mu.Unlock()
		fullStateUsed = true
	}

	finalLocalDigest := doc.MerkleDigest()
	converged := done.Converged || (finalLocalDigest == done.MerkleDigest)

	n.persistDocIfConfigured(doc)

	n.opsPushed.Add(uint64(len(deltaOut.Ops)))
	n.opsPulled.Add(uint64(opsPulled))
	if fullStateUsed {
		n.fullStateFallbacks.Add(1)
	}
	n.syncRuns.Add(1)

	return SyncReport{
		DocID:          dID,
		PeerNodeID:     ack.FromNodeID,
		ShortCircuited: false,
		FullStateUsed:  fullStateUsed,
		Converged:      converged,
		OpsPushed:      len(deltaOut.Ops),
		OpsPulled:      opsPulled,
		MerkleDigest:   finalLocalDigest,
	}, nil
}

// ============================================================================
// Standalone HTTP Handler (GET /doc, POST /mutate, POST /delta, GET /stats)
// ============================================================================

// HTTPMutateRequest describes a JSON mutation submitted to POST /mutate on SyncNode.HTTPHandler().
type HTTPMutateRequest struct {
	DocID   string `json:"doc_id"`
	Kind    string `json:"kind"`
	Op      string `json:"op,omitempty"`
	Key     string `json:"key"`
	Value   any    `json:"value,omitempty"`
	Delta   int64  `json:"delta,omitempty"`
	Element string `json:"element,omitempty"`
	Index   int    `json:"index,omitempty"`
	Length  int    `json:"length,omitempty"`
	Text    string `json:"text,omitempty"`
}

func (n *SyncNode) checkHTTPAuth(r *http.Request, body []byte) bool {
	secret := n.cfg.ClusterSecret
	if secret == "" {
		return true
	}
	if sigHex := strings.TrimSpace(r.Header.Get("X-CRDT-Signature")); sigHex != "" {
		gotMAC, err := hex.DecodeString(sigHex)
		if err == nil {
			mac := hmac.New(sha256.New, []byte(secret))
			_, _ = mac.Write(body)
			expected := mac.Sum(nil)
			if hmac.Equal(gotMAC, expected) {
				return true
			}
		}
	}
	if hdrSecret := strings.TrimSpace(r.Header.Get("X-CRDT-Secret")); hdrSecret != "" {
		if subtle.ConstantTimeCompare([]byte(hdrSecret), []byte(secret)) == 1 {
			return true
		}
	}
	if auth := strings.TrimSpace(r.Header.Get("Authorization")); strings.HasPrefix(auth, "Bearer ") {
		tok := strings.TrimSpace(strings.TrimPrefix(auth, "Bearer "))
		if subtle.ConstantTimeCompare([]byte(tok), []byte(secret)) == 1 {
			return true
		}
	}
	n.authFailures.Add(1)
	return false
}

func writeJSONResponse(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

// HTTPHandler returns a standalone net/http Handler exposing:
//   - GET  /doc?id=... : fetch converged document snapshot, VectorClock, and MerkleDigest
//   - POST /mutate     : apply local register, counter, ORSet, AWSet, or RGAText mutations
//   - POST /delta      : exchange causal DeltaBatch anti-entropy payloads
//   - GET  /stats      : inspect SyncStats operational counters
func (n *SyncNode) HTTPHandler() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("/doc", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writeJSONResponse(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
			return
		}
		if !n.checkHTTPAuth(r, nil) {
			writeJSONResponse(w, http.StatusUnauthorized, map[string]any{"error": ErrAuthFailed.Error()})
			return
		}
		docID := strings.TrimSpace(r.URL.Query().Get("id"))
		if docID == "" {
			writeJSONResponse(w, http.StatusBadRequest, map[string]any{"error": "missing query parameter: id"})
			return
		}
		doc, ok := n.GetDocument(docID)
		if !ok {
			writeJSONResponse(w, http.StatusNotFound, map[string]any{"error": "document not found", "doc_id": docID})
			return
		}
		_, vclock, compacted, digest := doc.SnapshotSyncMeta()
		writeJSONResponse(w, http.StatusOK, map[string]any{
			"doc_id":          doc.DocID,
			"node_id":         n.cfg.NodeID,
			"vclock":          vclock,
			"compacted_clock": compacted,
			"merkle_digest":   digest,
			"snapshot":        doc.SnapshotMap(),
		})
	})

	mux.HandleFunc("/mutate", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSONResponse(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
			return
		}
		limited := http.MaxBytesReader(w, r.Body, int64(n.cfg.MaxFrameBytes))
		defer limited.Close()
		body, err := io.ReadAll(limited)
		if err != nil {
			writeJSONResponse(w, http.StatusRequestEntityTooLarge, map[string]any{"error": ErrFrameTooLarge.Error()})
			return
		}
		if !n.checkHTTPAuth(r, body) {
			writeJSONResponse(w, http.StatusUnauthorized, map[string]any{"error": ErrAuthFailed.Error()})
			return
		}

		var req HTTPMutateRequest
		if err := json.Unmarshal(body, &req); err != nil {
			writeJSONResponse(w, http.StatusBadRequest, map[string]any{"error": "invalid JSON body"})
			return
		}
		if strings.TrimSpace(req.DocID) == "" {
			writeJSONResponse(w, http.StatusBadRequest, map[string]any{"error": "doc_id is required"})
			return
		}

		kind := strings.ToUpper(strings.TrimSpace(req.Kind))
		if kind == "" {
			kind = strings.ToUpper(strings.TrimSpace(req.Op))
		}

		doc := n.GetOrCreateDocument(req.DocID)
		var emitted []OpEntry

		switch kind {
		case string(OpSetRegister), "REGISTER":
			op, err := doc.SetRegisterChecked(req.Key, req.Value)
			if err != nil {
				status := http.StatusBadRequest
				if errors.Is(err, ErrPayloadTooLarge) {
					status = http.StatusRequestEntityTooLarge
				}
				writeJSONResponse(w, status, map[string]any{"error": err.Error()})
				return
			}
			emitted = []OpEntry{op}

		case string(OpIncCounter), "ADD_COUNTER", "COUNTER":
			op := doc.AddCounter(req.Key, req.Delta)
			if op.OpID == "" && doc.LastError() != nil {
				writeJSONResponse(w, http.StatusRequestEntityTooLarge, map[string]any{"error": doc.LastError().Error()})
				return
			}
			emitted = []OpEntry{op}

		case string(OpSetAdd), "ADD_SET":
			op, err := doc.AddSetElementChecked(req.Key, req.Element)
			if err != nil {
				status := http.StatusBadRequest
				if errors.Is(err, ErrPayloadTooLarge) {
					status = http.StatusRequestEntityTooLarge
				}
				writeJSONResponse(w, status, map[string]any{"error": err.Error()})
				return
			}
			emitted = []OpEntry{op}

		case string(OpSetRemove), "REMOVE_SET":
			emitted = []OpEntry{doc.RemoveSetElement(req.Key, req.Element)}

		case "AWSET_ADD", string(OpAWSetDelta):
			op, err := doc.AddAWSetElementChecked(req.Key, req.Element)
			if err != nil {
				status := http.StatusBadRequest
				if errors.Is(err, ErrPayloadTooLarge) {
					status = http.StatusRequestEntityTooLarge
				}
				writeJSONResponse(w, status, map[string]any{"error": err.Error()})
				return
			}
			emitted = []OpEntry{op}

		case "AWSET_REMOVE":
			emitted = []OpEntry{doc.RemoveAWSetElement(req.Key, req.Element)}

		case "INSERT_TEXT", "TEXT_INSERT":
			ops, err := doc.InsertText(req.Key, req.Index, req.Text)
			if err != nil {
				status := http.StatusBadRequest
				if errors.Is(err, ErrPayloadTooLarge) {
					status = http.StatusRequestEntityTooLarge
				}
				writeJSONResponse(w, status, map[string]any{"error": err.Error()})
				return
			}
			emitted = ops

		case "DELETE_TEXT", "TEXT_DELETE":
			ops, err := doc.DeleteText(req.Key, req.Index, req.Length)
			if err != nil {
				writeJSONResponse(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
				return
			}
			emitted = ops

		default:
			writeJSONResponse(w, http.StatusBadRequest, map[string]any{"error": fmt.Sprintf("unsupported mutation kind %q", kind)})
			return
		}

		n.persistDocIfConfigured(doc)
		_, vclock, _, digest := doc.SnapshotSyncMeta()
		writeJSONResponse(w, http.StatusOK, map[string]any{
			"doc_id":        doc.DocID,
			"vclock":        vclock,
			"merkle_digest": digest,
			"ops":           emitted,
			"snapshot":      doc.SnapshotMap(),
		})
	})

	mux.HandleFunc("/delta", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSONResponse(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
			return
		}
		limited := http.MaxBytesReader(w, r.Body, int64(n.cfg.MaxFrameBytes))
		defer limited.Close()
		body, err := io.ReadAll(limited)
		if err != nil {
			writeJSONResponse(w, http.StatusRequestEntityTooLarge, map[string]any{"error": ErrFrameTooLarge.Error()})
			return
		}
		if !n.checkHTTPAuth(r, body) {
			writeJSONResponse(w, http.StatusUnauthorized, map[string]any{"error": ErrAuthFailed.Error()})
			return
		}

		var incoming DeltaBatch
		if err := json.Unmarshal(body, &incoming); err != nil {
			writeJSONResponse(w, http.StatusBadRequest, map[string]any{"error": "invalid DeltaBatch JSON"})
			return
		}
		if strings.TrimSpace(incoming.DocID) == "" {
			writeJSONResponse(w, http.StatusBadRequest, map[string]any{"error": "doc_id is required"})
			return
		}

		doc := n.GetOrCreateDocument(incoming.DocID)
		_, localClock, localCompacted, localDigest := doc.SnapshotSyncMeta()

		if len(incoming.Ops) == 0 && !incoming.FullStateRequired && incoming.StateSnapshot == nil &&
			incoming.MerkleDigest != "" && incoming.MerkleDigest == localDigest &&
			localClock.Compare(incoming.Clock) == CausalEqual {
			n.shortCircuits.Add(1)
			n.syncRuns.Add(1)
			writeJSONResponse(w, http.StatusOK, DeltaBatch{
				DocID:          doc.DocID,
				FromNodeID:     n.cfg.NodeID,
				Clock:          localClock,
				CompactedClock: localCompacted,
				MerkleDigest:   localDigest,
			})
			return
		}

		reply := doc.ExportDeltaSince(incoming.Clock)
		applied, err := doc.ApplyDeltaChecked(incoming)
		if err != nil {
			status := http.StatusBadRequest
			if errors.Is(err, ErrPayloadTooLarge) {
				status = http.StatusRequestEntityTooLarge
			}
			writeJSONResponse(w, status, map[string]any{"error": err.Error()})
			return
		}

		n.persistDocIfConfigured(doc)

		_, updatedClock, updatedCompacted, updatedDigest := doc.SnapshotSyncMeta()
		reply.Clock = updatedClock
		reply.CompactedClock = updatedCompacted
		reply.MerkleDigest = updatedDigest
		reply.Applied = applied

		n.opsPulled.Add(uint64(len(incoming.Ops)))
		n.opsPushed.Add(uint64(len(reply.Ops)))
		if incoming.FullStateRequired || reply.FullStateRequired {
			n.fullStateFallbacks.Add(1)
		}
		n.syncRuns.Add(1)

		writeJSONResponse(w, http.StatusOK, reply)
	})

	mux.HandleFunc("/stats", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writeJSONResponse(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
			return
		}
		if !n.checkHTTPAuth(r, nil) {
			writeJSONResponse(w, http.StatusUnauthorized, map[string]any{"error": ErrAuthFailed.Error()})
			return
		}
		writeJSONResponse(w, http.StatusOK, n.Stats())
	})

	return mux
}
