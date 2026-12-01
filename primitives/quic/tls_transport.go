package quic

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"sync"
	"sync/atomic"
	"time"
)

const (
	defaultConnIDLen    = 8
	maxQUICPayloadChunk = 1100
)

var (
	ErrConnectionClosed = errors.New("quic: connection closed")
	ErrStreamClosed     = errors.New("quic: stream closed")
)

type pnSpace int

const (
	spaceInitial pnSpace = iota
	spaceHandshake
	spaceApplication
)

func spaceForLevel(lvl tls.QUICEncryptionLevel) pnSpace {
	switch lvl {
	case tls.QUICEncryptionLevelInitial:
		return spaceInitial
	case tls.QUICEncryptionLevelHandshake:
		return spaceHandshake
	default:
		return spaceApplication
	}
}

type unackedPacket struct {
	pn     uint64
	level  tls.QUICEncryptionLevel
	frames []WireFrame
	sentAt time.Time
}

// Stream represents a bidirectional or unidirectional RFC 9000 QUIC stream.
type Stream struct {
	id            uint64
	conn          *Conn
	uni           bool
	localInit     bool
	mu            sync.Mutex
	cond          *sync.Cond
	reasm         StreamBuffer
	writeOff      uint64
	writeClosed   bool
	readEOF       bool
	closedErr     error
	readDeadline  time.Time
	writeDeadline time.Time
	readTimer     *time.Timer
}

// StreamID returns the 62-bit RFC 9000 stream identifier.
func (s *Stream) StreamID() uint64 { return s.id }

func newStream(id uint64, conn *Conn) *Stream {
	isClientInit := (id & 0x01) == 0
	uni := (id & 0x02) != 0
	localInit := (conn.isClient && isClientInit) || (!conn.isClient && !isClientInit)
	st := &Stream{
		id:        id,
		conn:      conn,
		uni:       uni,
		localInit: localInit,
		reasm:     StreamBuffer{StreamID: id},
	}
	st.cond = sync.NewCond(&st.mu)
	return st
}

func (s *Stream) isFullyDoneLocked() bool {
	if s.uni {
		if s.localInit {
			return s.writeClosed
		}
		return s.readEOF
	}
	return s.readEOF && s.writeClosed
}

// SetReadDeadline sets the deadline for future and pending Read calls on the QUIC stream.
func (s *Stream) SetReadDeadline(t time.Time) error {
	s.mu.Lock()
	s.readDeadline = t
	if s.readTimer != nil {
		s.readTimer.Stop()
		s.readTimer = nil
	}
	if !t.IsZero() {
		d := time.Until(t)
		if d <= 0 {
			s.cond.Broadcast()
		} else {
			s.readTimer = time.AfterFunc(d, func() {
				s.mu.Lock()
				s.cond.Broadcast()
				s.mu.Unlock()
			})
		}
	}
	s.cond.Broadcast()
	s.mu.Unlock()
	return nil
}

// SetWriteDeadline sets the deadline for future Write calls on the QUIC stream.
func (s *Stream) SetWriteDeadline(t time.Time) error {
	s.mu.Lock()
	s.writeDeadline = t
	s.mu.Unlock()
	return nil
}

// SetDeadline sets both read and write deadlines on the QUIC stream.
func (s *Stream) SetDeadline(t time.Time) error {
	_ = s.SetReadDeadline(t)
	return s.SetWriteDeadline(t)
}

func (s *Stream) onFrame(sf StreamFrame) {
	s.mu.Lock()
	s.reasm.Push(sf)
	s.cond.Broadcast()
	s.mu.Unlock()
}

func (s *Stream) abort(err error) {
	s.mu.Lock()
	if s.closedErr == nil {
		s.closedErr = err
	}
	if s.readTimer != nil {
		s.readTimer.Stop()
		s.readTimer = nil
	}
	s.cond.Broadcast()
	s.mu.Unlock()
}

// Read reads contiguous reassembled bytes from the QUIC stream, blocking until data, FIN, or connection close.
func (s *Stream) Read(p []byte) (int, error) {
	if s.uni && s.localInit {
		return 0, errors.New("quic: cannot read from locally-initiated unidirectional stream")
	}
	s.mu.Lock()

	for {
		if s.reasm.ready.Len() > 0 {
			n, _ := s.reasm.ready.Read(p)
			if s.reasm.hasFin && s.reasm.nextOffset >= s.reasm.finOffset && s.reasm.ready.Len() == 0 {
				s.readEOF = true
				done := s.isFullyDoneLocked()
				s.mu.Unlock()
				if done {
					s.conn.retireStream(s.id)
				}
				return n, io.EOF
			}
			s.mu.Unlock()
			return n, nil
		}
		if s.reasm.hasFin && s.reasm.nextOffset >= s.reasm.finOffset {
			s.readEOF = true
			done := s.isFullyDoneLocked()
			s.mu.Unlock()
			if done {
				s.conn.retireStream(s.id)
			}
			return 0, io.EOF
		}
		if s.closedErr != nil {
			err := s.closedErr
			s.mu.Unlock()
			return 0, err
		}
		if !s.readDeadline.IsZero() && !time.Now().Before(s.readDeadline) {
			s.mu.Unlock()
			return 0, os.ErrDeadlineExceeded
		}
		s.cond.Wait()
	}
}

// Write fragments and transmits data across encrypted 1-RTT STREAM frames.
func (s *Stream) Write(p []byte) (int, error) {
	if s.uni && !s.localInit {
		return 0, errors.New("quic: cannot write to peer-initiated unidirectional stream")
	}
	s.mu.Lock()
	if s.writeClosed {
		s.mu.Unlock()
		return 0, ErrStreamClosed
	}
	if s.closedErr != nil {
		err := s.closedErr
		s.mu.Unlock()
		return 0, err
	}
	if !s.writeDeadline.IsZero() && !time.Now().Before(s.writeDeadline) {
		s.mu.Unlock()
		return 0, os.ErrDeadlineExceeded
	}
	total := 0
	for len(p) > 0 {
		if !s.writeDeadline.IsZero() && !time.Now().Before(s.writeDeadline) {
			s.mu.Unlock()
			return total, os.ErrDeadlineExceeded
		}
		chunk := p
		if len(chunk) > maxQUICPayloadChunk {
			chunk = p[:maxQUICPayloadChunk]
		}
		off := s.writeOff
		s.writeOff += uint64(len(chunk))
		s.mu.Unlock()

		cp := append([]byte(nil), chunk...)
		if err := s.conn.sendAppFrames([]WireFrame{{
			Type: wireFrameStreamBase,
			Stream: &StreamFrame{
				StreamID: s.id,
				Offset:   off,
				Fin:      false,
				Data:     cp,
			},
		}}, true); err != nil {
			return total, err
		}
		total += len(chunk)
		p = p[len(chunk):]
		s.mu.Lock()
	}
	s.mu.Unlock()
	return total, nil
}

// CloseWrite sends an empty FIN STREAM frame closing the local send side while keeping the receive side open.
func (s *Stream) CloseWrite() error {
	s.mu.Lock()
	if s.writeClosed {
		s.mu.Unlock()
		return nil
	}
	s.writeClosed = true
	off := s.writeOff
	done := s.isFullyDoneLocked()
	s.mu.Unlock()

	err := s.conn.sendAppFrames([]WireFrame{{
		Type: wireFrameStreamBase,
		Stream: &StreamFrame{
			StreamID: s.id,
			Offset:   off,
			Fin:      true,
		},
	}}, true)
	if done {
		s.conn.retireStream(s.id)
	}
	return err
}

// Close closes the local send direction with FIN.
func (s *Stream) Close() error {
	return s.CloseWrite()
}

// Conn is a live RFC 9000/9001 TLS 1.3 QUIC connection multiplexed over UDP.
type Conn struct {
	isClient   bool
	pc         net.PacketConn
	ownsPC     bool
	remoteAddr net.Addr

	localCID  []byte
	remoteCID []byte
	origDCID  []byte

	mu          sync.Mutex
	qconn       *tls.QUICConn
	readKeys    map[tls.QUICEncryptionLevel]*PacketProtectionKeys
	writeKeys   map[tls.QUICEncryptionLevel]*PacketProtectionKeys
	cryptoSend  map[tls.QUICEncryptionLevel]uint64
	cryptoRecv  map[tls.QUICEncryptionLevel]*StreamBuffer
	nextPN      [3]uint64
	largestRecv [3]uint64
	hasRecv     [3]bool
	unacked     [3][]unackedPacket

	handshakeCh   chan struct{}
	handshakeDone bool
	handshakeErr  error

	streams       map[uint64]*Stream
	nextBidiID    uint64
	nextUniID     uint64
	acceptBidiCh  chan *Stream
	acceptUniCh   chan *Stream
	datagramCh    chan []byte

	pathMgr           *PathValidationManager
	localTransportP   TransportParameters
	peerTransportP    TransportParameters
	hasPeerTransportP bool
	maxDatagramMTU    int
	wtClientRouter    *wtSessionRouter
	onClose           func()

	closedCh chan struct{}
	closed   atomic.Bool
}

func newQUICConn(isClient bool, pc net.PacketConn, ownsPC bool, remoteAddr net.Addr, localCID, remoteCID, origDCID []byte, tlsCfg *tls.Config) (*Conn, error) {
	cfgCopy := tlsCfg.Clone()
	if cfgCopy.MinVersion < tls.VersionTLS13 {
		cfgCopy.MinVersion = tls.VersionTLS13
	}
	qc := &tls.QUICConfig{TLSConfig: cfgCopy}
	var qconn *tls.QUICConn
	if isClient {
		qconn = tls.QUICClient(qc)
	} else {
		qconn = tls.QUICServer(qc)
	}
	rawTP := MarshalTransportParameters(localCID, origDCID, true)
	qconn.SetTransportParameters(rawTP)
	localTP, _ := ParseTransportParameters(rawTP)

	initDCID := origDCID
	if isClient {
		initDCID = remoteCID
	}
	cInit, sInit, err := DeriveInitialKeyPair(initDCID)
	if err != nil {
		return nil, err
	}

	c := &Conn{
		isClient:        isClient,
		pc:              pc,
		ownsPC:          ownsPC,
		remoteAddr:      remoteAddr,
		localCID:        append([]byte(nil), localCID...),
		remoteCID:       append([]byte(nil), remoteCID...),
		origDCID:        append([]byte(nil), origDCID...),
		qconn:           qconn,
		readKeys:        make(map[tls.QUICEncryptionLevel]*PacketProtectionKeys),
		writeKeys:       make(map[tls.QUICEncryptionLevel]*PacketProtectionKeys),
		cryptoSend:      make(map[tls.QUICEncryptionLevel]uint64),
		cryptoRecv:      make(map[tls.QUICEncryptionLevel]*StreamBuffer),
		handshakeCh:     make(chan struct{}),
		streams:         make(map[uint64]*Stream),
		acceptBidiCh:    make(chan *Stream, 128),
		acceptUniCh:     make(chan *Stream, 64),
		datagramCh:      make(chan []byte, 256),
		pathMgr:         NewPathValidationManager(remoteAddr, isClient),
		localTransportP: localTP,
		maxDatagramMTU:  1400,
		closedCh:        make(chan struct{}),
	}
	if isClient {
		c.writeKeys[tls.QUICEncryptionLevelInitial] = cInit
		c.readKeys[tls.QUICEncryptionLevelInitial] = sInit
		c.nextBidiID = 0
		c.nextUniID = 2
	} else {
		c.readKeys[tls.QUICEncryptionLevelInitial] = cInit
		c.writeKeys[tls.QUICEncryptionLevelInitial] = sInit
		c.nextBidiID = 1
		c.nextUniID = 3
	}
	for _, lvl := range []tls.QUICEncryptionLevel{
		tls.QUICEncryptionLevelInitial,
		tls.QUICEncryptionLevelHandshake,
		tls.QUICEncryptionLevelApplication,
	} {
		c.cryptoRecv[lvl] = &StreamBuffer{}
	}
	return c, nil
}

func (c *Conn) startTLS(ctx context.Context) error {
	c.mu.Lock()
	err := c.qconn.Start(ctx)
	if err == nil {
		err = c.drainTLSEventsLocked()
	}
	c.mu.Unlock()
	if err != nil {
		return err
	}
	go c.ptoRetransmitLoop()
	return nil
}

func (c *Conn) drainTLSEventsLocked() error {
	for {
		ev := c.qconn.NextEvent()
		switch ev.Kind {
		case tls.QUICNoEvent:
			return nil
		case tls.QUICSetReadSecret:
			secretCopy := append([]byte(nil), ev.Data...)
			keys, err := DerivePacketProtectionKeys(ev.Suite, secretCopy)
			if err != nil {
				return err
			}
			c.readKeys[ev.Level] = keys
		case tls.QUICSetWriteSecret:
			secretCopy := append([]byte(nil), ev.Data...)
			keys, err := DerivePacketProtectionKeys(ev.Suite, secretCopy)
			if err != nil {
				return err
			}
			c.writeKeys[ev.Level] = keys
		case tls.QUICWriteData:
			dataCopy := append([]byte(nil), ev.Data...)
			off := c.cryptoSend[ev.Level]
			c.cryptoSend[ev.Level] += uint64(len(dataCopy))
			for len(dataCopy) > 0 {
				chunk := dataCopy
				if len(chunk) > 900 {
					chunk = dataCopy[:900]
				}
				f := WireFrame{
					Type:       wireFrameCrypto,
					CryptoOff:  off,
					CryptoData: chunk,
				}
				if err := c.sendPacketAtLevelLocked(ev.Level, []WireFrame{f}, true); err != nil {
					return err
				}
				off += uint64(len(chunk))
				dataCopy = dataCopy[len(chunk):]
			}
		case tls.QUICTransportParameters:
			if tp, err := ParseTransportParameters(ev.Data); err == nil {
				c.peerTransportP = tp
				c.hasPeerTransportP = true
			}
		case tls.QUICHandshakeDone:
			if c.pathMgr != nil && c.remoteAddr != nil {
				c.pathMgr.MarkValidated(c.remoteAddr)
			}
			if !c.handshakeDone {
				c.handshakeDone = true
				close(c.handshakeCh)
				if !c.isClient {
					_ = c.sendPacketAtLevelLocked(tls.QUICEncryptionLevelApplication, []WireFrame{{Type: 0x1e}}, true)
				}
			}
		}
	}
}

func (c *Conn) sendPacketAtLevelLocked(lvl tls.QUICEncryptionLevel, frames []WireFrame, trackAck bool) error {
	keys := c.writeKeys[lvl]
	if keys == nil {
		return errors.New("quic: missing write keys for encryption level")
	}
	sp := spaceForLevel(lvl)
	pn := c.nextPN[sp]
	c.nextPN[sp]++

	var raw []byte
	var err error
	switch lvl {
	case tls.QUICEncryptionLevelInitial:
		padTo := 0
		if c.isClient {
			padTo = MinInitialPacketSize
		}
		raw, err = SealLongHeaderPacket(0x00, c.remoteCID, c.localCID, pn, frames, keys, padTo)
	case tls.QUICEncryptionLevelHandshake:
		raw, err = SealLongHeaderPacket(0x02, c.remoteCID, c.localCID, pn, frames, keys, 0)
	default:
		raw, err = SealShortHeaderPacket(c.remoteCID, pn, frames, keys)
	}
	if err != nil {
		return err
	}
	if c.pathMgr != nil && c.remoteAddr != nil {
		if err := c.pathMgr.ConsumeSendBudget(c.remoteAddr, len(raw)); err != nil {
			return err
		}
	}
	if trackAck {
		c.unacked[sp] = append(c.unacked[sp], unackedPacket{
			pn:     pn,
			level:  lvl,
			frames: frames,
			sentAt: time.Now(),
		})
	}
	_, err = c.pc.WriteTo(raw, c.remoteAddr)
	return err
}

func (c *Conn) sendAppFrames(frames []WireFrame, trackAck bool) error {
	select {
	case <-c.handshakeCh:
	case <-c.closedCh:
		return ErrConnectionClosed
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed.Load() {
		return ErrConnectionClosed
	}
	if c.handshakeErr != nil {
		return c.handshakeErr
	}
	return c.sendPacketAtLevelLocked(tls.QUICEncryptionLevelApplication, frames, trackAck)
}

func (c *Conn) handleDatagram(raw []byte, from net.Addr) {
	if c.closed.Load() {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	recordedDatagram := false
	rem := raw
	for len(rem) > 0 {
		isLong, longType, _, scid, err := PeekWireHeader(rem, len(c.localCID))
		if err != nil {
			return
		}
		var lvl tls.QUICEncryptionLevel
		if isLong {
			switch longType {
			case 0x00:
				lvl = tls.QUICEncryptionLevelInitial
			case 0x02:
				lvl = tls.QUICEncryptionLevelHandshake
			default:
				return
			}
		} else {
			lvl = tls.QUICEncryptionLevelApplication
		}
		keys := c.readKeys[lvl]
		if keys == nil {
			return
		}
		opened, err := OpenWirePacket(rem, len(c.localCID), keys)
		if err != nil {
			return
		}
		if !recordedDatagram && from != nil {
			recordedDatagram = true
			var migrated bool
			var probeToken [8]byte
			if c.pathMgr != nil {
				migrated, probeToken = c.pathMgr.OnAuthenticatedDatagram(from, len(raw))
			}
			c.remoteAddr = from
			if migrated && !c.isClient && c.writeKeys[tls.QUICEncryptionLevelApplication] != nil {
				_ = c.sendPacketAtLevelLocked(tls.QUICEncryptionLevelApplication, []WireFrame{{
					Type:     wireFramePathChallenge,
					PathData: probeToken,
				}}, false)
			}
		}
		if c.isClient && isLong && len(scid) > 0 && longType == 0x00 {
			// Adopt server's chosen Source Connection ID per RFC 9000 Section 7.2
			c.remoteCID = append([]byte(nil), scid...)
		}

		sp := spaceForLevel(lvl)
		if !c.hasRecv[sp] || opened.PacketNumber > c.largestRecv[sp] {
			c.largestRecv[sp] = opened.PacketNumber
			c.hasRecv[sp] = true
		}

		ackEliciting := false
		for _, f := range opened.Frames {
			switch f.Type {
			case wireFramePing:
				ackEliciting = true
			case wireFramePathChallenge:
				ackEliciting = true
				if c.writeKeys[lvl] != nil {
					_ = c.sendPacketAtLevelLocked(lvl, []WireFrame{{
						Type:     wireFramePathResponse,
						PathData: f.PathData,
					}}, false)
				}
			case wireFramePathResponse:
				ackEliciting = true
				if c.pathMgr != nil {
					c.pathMgr.OnPathResponse(from, f.PathData)
				}
			case wireFrameCrypto:
				ackEliciting = true
				sb := c.cryptoRecv[lvl]
				sb.Push(StreamFrame{Offset: f.CryptoOff, Data: f.CryptoData})
				if contig, _ := sb.ReadAvailable(); len(contig) > 0 {
					if err := c.qconn.HandleData(lvl, contig); err != nil {
						if c.writeKeys[lvl] != nil {
							_ = c.sendPacketAtLevelLocked(lvl, []WireFrame{{
								Type:      wireFrameConnectionClose,
								CloseCode: 0x100,
								CloseMsg:  err.Error(),
							}}, false)
						}
						c.handshakeErr = err
						c.abortAllLocked(err)
						return
					}
					if err := c.drainTLSEventsLocked(); err != nil {
						c.abortAllLocked(err)
						return
					}
				}
			case wireFrameStreamBase:
				ackEliciting = true
				if f.Stream != nil {
					st := c.getOrAcceptStreamLocked(f.Stream.StreamID)
					st.onFrame(*f.Stream)
				}
			case wireFrameDatagramLen, wireFrameDatagram:
				ackEliciting = true
				select {
				case c.datagramCh <- f.Datagram:
				default:
				}
			case wireFrameAck:
				if f.Ack != nil {
					c.markAckedLocked(sp, *f.Ack)
				}
			case 0x1e: // HANDSHAKE_DONE
				ackEliciting = true
			case wireFrameConnectionClose, wireFrameAppClose:
				c.abortAllLocked(fmt.Errorf("quic: peer closed connection (code=%d reason=%q)", f.CloseCode, f.CloseMsg))
				return
			}
		}

		if ackEliciting && c.writeKeys[lvl] != nil {
			ackFrame := WireFrame{
				Type: wireFrameAck,
				Ack: &AckFrame{
					LargestAcked: c.largestRecv[sp],
					Ranges:       []AckRange{{Smallest: c.largestRecv[sp], Largest: c.largestRecv[sp]}},
				},
			}
			_ = c.sendPacketAtLevelLocked(lvl, []WireFrame{ackFrame}, false)
		}

		if opened.Consumed <= 0 || opened.Consumed > len(rem) {
			break
		}
		rem = rem[opened.Consumed:]
	}
}

func (c *Conn) markAckedLocked(sp pnSpace, ack AckFrame) {
	kept := c.unacked[sp][:0]
	for _, pkt := range c.unacked[sp] {
		acked := false
		for _, r := range ack.Ranges {
			if pkt.pn >= r.Smallest && pkt.pn <= r.Largest {
				acked = true
				break
			}
		}
		if !acked {
			kept = append(kept, pkt)
		}
	}
	c.unacked[sp] = kept
}

func (c *Conn) ptoRetransmitLoop() {
	ticker := time.NewTicker(80 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-c.closedCh:
			return
		case now := <-ticker.C:
			c.mu.Lock()
			if c.closed.Load() {
				c.mu.Unlock()
				return
			}
			for sp := spaceInitial; sp <= spaceApplication; sp++ {
				pending := c.unacked[sp]
				c.unacked[sp] = nil
				for _, pkt := range pending {
					if now.Sub(pkt.sentAt) >= 80*time.Millisecond {
						_ = c.sendPacketAtLevelLocked(pkt.level, pkt.frames, true)
					} else {
						c.unacked[sp] = append(c.unacked[sp], pkt)
					}
				}
			}
			c.mu.Unlock()
		}
	}
}

func (c *Conn) getOrAcceptStreamLocked(id uint64) *Stream {
	if st, ok := c.streams[id]; ok {
		return st
	}
	st := newStream(id, c)
	c.streams[id] = st
	if !st.localInit {
		if st.uni {
			select {
			case c.acceptUniCh <- st:
			default:
			}
		} else {
			select {
			case c.acceptBidiCh <- st:
			default:
			}
		}
	}
	return st
}

func (c *Conn) retireStream(id uint64) {
	c.mu.Lock()
	delete(c.streams, id)
	c.mu.Unlock()
}

func (c *Conn) abortAllLocked(err error) {
	if c.closed.Swap(true) {
		return
	}
	if !c.handshakeDone {
		c.handshakeErr = err
		c.handshakeDone = true
		close(c.handshakeCh)
	}
	close(c.closedCh)
	_ = c.qconn.Close()
	for id, st := range c.streams {
		st.abort(err)
		delete(c.streams, id)
	}
	if c.ownsPC && c.pc != nil {
		_ = c.pc.Close()
	}
	if onClose := c.onClose; onClose != nil {
		c.onClose = nil
		onClose()
	}
}

// HandshakeComplete returns a channel closed once the TLS 1.3 QUIC handshake completes or fails.
func (c *Conn) HandshakeComplete() <-chan struct{} { return c.handshakeCh }

// ConnectionState returns the negotiated TLS 1.3 connection state (including ALPN, CipherSuite, and peer certs).
func (c *Conn) ConnectionState() tls.ConnectionState {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.qconn.ConnectionState()
}

// RemoteAddr returns the peer UDP address.
func (c *Conn) RemoteAddr() net.Addr {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.remoteAddr
}

// LocalAddr returns the local UDP socket address.
func (c *Conn) LocalAddr() net.Addr {
	c.mu.Lock()
	pc := c.pc
	c.mu.Unlock()
	if pc == nil {
		return nil
	}
	return pc.LocalAddr()
}

// OpenStream opens a new locally-initiated bidirectional QUIC stream.
func (c *Conn) OpenStream() (*Stream, error) {
	select {
	case <-c.handshakeCh:
	case <-c.closedCh:
		return nil, ErrConnectionClosed
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed.Load() {
		return nil, ErrConnectionClosed
	}
	if c.handshakeErr != nil {
		return nil, c.handshakeErr
	}
	id := c.nextBidiID
	c.nextBidiID += 4
	st := newStream(id, c)
	c.streams[id] = st
	return st, nil
}

// OpenUniStream opens a new locally-initiated unidirectional QUIC stream.
func (c *Conn) OpenUniStream() (*Stream, error) {
	select {
	case <-c.handshakeCh:
	case <-c.closedCh:
		return nil, ErrConnectionClosed
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed.Load() {
		return nil, ErrConnectionClosed
	}
	if c.handshakeErr != nil {
		return nil, c.handshakeErr
	}
	id := c.nextUniID
	c.nextUniID += 4
	st := newStream(id, c)
	c.streams[id] = st
	return st, nil
}

// AcceptStream waits for the next peer-initiated bidirectional QUIC stream.
func (c *Conn) AcceptStream(ctx context.Context) (*Stream, error) {
	select {
	case st := <-c.acceptBidiCh:
		return st, nil
	case <-c.closedCh:
		return nil, ErrConnectionClosed
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// AcceptUniStream waits for the next peer-initiated unidirectional QUIC stream.
func (c *Conn) AcceptUniStream(ctx context.Context) (*Stream, error) {
	select {
	case st := <-c.acceptUniCh:
		return st, nil
	case <-c.closedCh:
		return nil, ErrConnectionClosed
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// SendDatagram transmits an unreliable RFC 9221 QUIC DATAGRAM frame (0x31) encrypted under 1-RTT keys,
// enforcing negotiated max_datagram_frame_size and local path MTU limits without head-of-line stream blocking.
func (c *Conn) SendDatagram(payload []byte) error {
	return c.sendDatagramWithType(wireFrameDatagramLen, payload)
}

// ReceiveDatagram waits for the next unreliable RFC 9221 QUIC DATAGRAM frame.
func (c *Conn) ReceiveDatagram(ctx context.Context) ([]byte, error) {
	select {
	case dg := <-c.datagramCh:
		return dg, nil
	case <-c.closedCh:
		return nil, ErrConnectionClosed
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// CloseWithError sends an encrypted CONNECTION_CLOSE frame and tears down the QUIC connection.
func (c *Conn) CloseWithError(code uint64, reason string) error {
	c.mu.Lock()
	if !c.closed.Load() && c.writeKeys[tls.QUICEncryptionLevelApplication] != nil {
		_ = c.sendPacketAtLevelLocked(tls.QUICEncryptionLevelApplication, []WireFrame{{
			Type:      wireFrameAppClose,
			CloseCode: code,
			CloseMsg:  reason,
		}}, false)
	}
	c.abortAllLocked(ErrConnectionClosed)
	c.mu.Unlock()
	return nil
}

// Close gracefully closes the QUIC connection with application code 0.
func (c *Conn) Close() error {
	return c.CloseWithError(0, "closed")
}

// Listener accepts multiplexed RFC 9000/9001 TLS 1.3 QUIC connections over a shared UDP net.PacketConn.
type Listener struct {
	pc       net.PacketConn
	ownsPC   bool
	tlsCfg   *tls.Config
	mu       sync.Mutex
	conns    map[string]*Conn // string(localCID) -> *Conn
	origMap  map[string]*Conn // string(clientInitialDCID) -> *Conn
	acceptCh chan *Conn
	closedCh chan struct{}
	closed   atomic.Bool
}

func (l *Listener) removeConn(serverKey, origKey string, conn *Conn) {
	if l.closed.Load() {
		return
	}
	l.mu.Lock()
	if l.conns[serverKey] == conn {
		delete(l.conns, serverKey)
	}
	if l.origMap[origKey] == conn {
		delete(l.origMap, origKey)
	}
	l.mu.Unlock()
}

// ListenAddr binds a UDP socket on addr and starts an RFC 9000/9001 TLS 1.3 QUIC Listener.
func ListenAddr(addr string, tlsCfg *tls.Config) (*Listener, error) {
	pc, err := net.ListenPacket("udp", addr)
	if err != nil {
		return nil, err
	}
	ln, err := ListenPacket(pc, tlsCfg, true)
	if err != nil {
		_ = pc.Close()
		return nil, err
	}
	return ln, nil
}

// ListenPacket creates an RFC 9000/9001 TLS 1.3 QUIC Listener on an existing UDP net.PacketConn.
func ListenPacket(pc net.PacketConn, tlsCfg *tls.Config, ownsPC bool) (*Listener, error) {
	if pc == nil || tlsCfg == nil {
		return nil, errors.New("quic: non-nil net.PacketConn and *tls.Config are required")
	}
	ln := &Listener{
		pc:       pc,
		ownsPC:   ownsPC,
		tlsCfg:   tlsCfg.Clone(),
		conns:    make(map[string]*Conn),
		origMap:  make(map[string]*Conn),
		acceptCh: make(chan *Conn, 128),
		closedCh: make(chan struct{}),
	}
	go ln.readLoop()
	return ln, nil
}

func (l *Listener) readLoop() {
	buf := make([]byte, 65535)
	for {
		n, addr, err := l.pc.ReadFrom(buf)
		if err != nil {
			if l.closed.Load() {
				return
			}
			continue
		}
		pkt := append([]byte(nil), buf[:n]...)
		l.HandleDatagram(pkt, addr)
	}
}

// HandleDatagram routes a raw UDP datagram into an existing or new server QUIC connection.
// Exported so multiprotocol UDP dispatchers (such as rawgo-unified) can feed QUIC datagrams directly!
func (l *Listener) HandleDatagram(pkt []byte, addr net.Addr) {
	if l.closed.Load() {
		return
	}
	isLong, longType, dcid, scid, err := PeekWireHeader(pkt, defaultConnIDLen)
	if err != nil {
		return
	}

	l.mu.Lock()
	conn := l.conns[string(dcid)]
	if conn == nil && isLong {
		conn = l.origMap[string(dcid)]
	}
	if conn == nil {
		if !isLong || longType != 0x00 || len(pkt) < MinInitialPacketSize {
			l.mu.Unlock()
			return
		}
		var serverCID [defaultConnIDLen]byte
		_, _ = rand.Read(serverCID[:])
		serverKey := string(serverCID[:])
		origKey := string(dcid)
		var createErr error
		conn, createErr = newQUICConn(false, l.pc, false, addr, serverCID[:], scid, dcid, l.tlsCfg)
		if createErr != nil {
			l.mu.Unlock()
			return
		}
		conn.onClose = func() {
			l.removeConn(serverKey, origKey, conn)
		}
		l.conns[serverKey] = conn
		l.origMap[origKey] = conn
		l.mu.Unlock()

		if err := conn.startTLS(context.Background()); err != nil {
			_ = conn.Close()
			return
		}
		conn.handleDatagram(pkt, addr)
		go func(c *Conn, orig string) {
			select {
			case <-c.HandshakeComplete():
				c.mu.Lock()
				hsErr := c.handshakeErr
				c.mu.Unlock()
				if hsErr != nil {
					_ = c.Close()
					return
				}
				l.mu.Lock()
				if l.origMap[orig] == c {
					delete(l.origMap, orig)
				}
				l.mu.Unlock()
				select {
				case l.acceptCh <- c:
				case <-l.closedCh:
					_ = c.Close()
				}
			case <-l.closedCh:
			}
		}(conn, origKey)
		return
	}
	l.mu.Unlock()

	conn.handleDatagram(pkt, addr)
}

// Accept waits for the next TLS 1.3-authenticated QUIC connection.
func (l *Listener) Accept(ctx context.Context) (*Conn, error) {
	select {
	case c := <-l.acceptCh:
		return c, nil
	case <-l.closedCh:
		return nil, ErrConnectionClosed
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// Addr returns the listener's local UDP address.
func (l *Listener) Addr() net.Addr { return l.pc.LocalAddr() }

// Close shuts down all active QUIC connections and closes the owned UDP socket.
func (l *Listener) Close() error {
	if l.closed.Swap(true) {
		return nil
	}
	close(l.closedCh)
	l.mu.Lock()
	conns := make([]*Conn, 0, len(l.conns))
	for _, c := range l.conns {
		conns = append(conns, c)
	}
	l.conns = make(map[string]*Conn)
	l.origMap = make(map[string]*Conn)
	l.mu.Unlock()
	for _, c := range conns {
		_ = c.Close()
	}
	if l.ownsPC && l.pc != nil {
		return l.pc.Close()
	}
	return nil
}

// DialAddr establishes an outbound RFC 9000/9001 TLS 1.3 QUIC connection over UDP to addr.
func DialAddr(ctx context.Context, addr string, tlsCfg *tls.Config) (*Conn, error) {
	raddr, err := net.ResolveUDPAddr("udp", addr)
	if err != nil {
		return nil, err
	}
	bindNet := "udp4"
	if raddr.IP != nil && raddr.IP.To4() == nil {
		bindNet = "udp6"
	}
	pc, err := net.ListenPacket(bindNet, ":0")
	if err != nil {
		return nil, err
	}
	var localCID, initRemoteCID [defaultConnIDLen]byte
	_, _ = rand.Read(localCID[:])
	_, _ = rand.Read(initRemoteCID[:])

	cfgCopy := tlsCfg.Clone()
	if cfgCopy.ServerName == "" && !cfgCopy.InsecureSkipVerify {
		host, _, _ := net.SplitHostPort(addr)
		cfgCopy.ServerName = host
	}

	conn, err := newQUICConn(true, pc, true, raddr, localCID[:], initRemoteCID[:], initRemoteCID[:], cfgCopy)
	if err != nil {
		_ = pc.Close()
		return nil, err
	}

	conn.startClientReadLoop(pc)

	if err := conn.startTLS(ctx); err != nil {
		_ = conn.Close()
		return nil, err
	}

	select {
	case <-conn.HandshakeComplete():
		conn.mu.Lock()
		hsErr := conn.handshakeErr
		conn.mu.Unlock()
		if hsErr != nil {
			_ = conn.Close()
			return nil, hsErr
		}
		return conn, nil
	case <-ctx.Done():
		_ = conn.Close()
		return nil, ctx.Err()
	}
}
