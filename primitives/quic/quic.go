package quic

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"
)

var (
	ErrTruncatedPacket   = errors.New("quic: truncated packet or frame")
	ErrAuthFailed        = errors.New("quic: packet authentication tag mismatch")
	ErrReplayDetected    = errors.New("quic: 0-RTT ticket or packet replay detected")
	ErrTicketExpired     = errors.New("quic: 0-RTT session ticket expired")
	ErrCongestionBlocked = errors.New("quic: congestion window full")
)

// PacketType identifies the QUIC header type.
type PacketType uint8

const (
	PacketTypeInitial   PacketType = 0x01
	PacketTypeZeroRTT   PacketType = 0x02
	PacketTypeHandshake PacketType = 0x03
	PacketTypeOneRTT    PacketType = 0x04
)

// FrameType identifies a QUIC payload frame.
type FrameType uint8

const (
	FrameTypePadding         FrameType = 0x00
	FrameTypePing            FrameType = 0x01
	FrameTypeAck             FrameType = 0x02
	FrameTypeStream          FrameType = 0x08
	FrameTypeMaxData         FrameType = 0x10
	FrameTypeConnectionClose FrameType = 0x1c
)

// EncodeVarInt encodes v using RFC 9000 Section 16 variable-length integer encoding.
func EncodeVarInt(buf []byte, v uint64) []byte {
	switch {
	case v <= 63:
		return append(buf, byte(v))
	case v <= 16383:
		return append(buf, byte((v>>8)|0x40), byte(v))
	case v <= 1073741823:
		return append(buf,
			byte((v>>24)|0x80),
			byte(v>>16),
			byte(v>>8),
			byte(v),
		)
	default:
		return append(buf,
			byte((v>>56)|0xC0),
			byte(v>>48),
			byte(v>>40),
			byte(v>>32),
			byte(v>>24),
			byte(v>>16),
			byte(v>>8),
			byte(v),
		)
	}
}

// DecodeVarInt decodes an RFC 9000 variable-length integer and returns (value, bytesRead, error).
func DecodeVarInt(data []byte) (uint64, int, error) {
	if len(data) == 0 {
		return 0, 0, ErrTruncatedPacket
	}
	prefix := data[0] >> 6
	length := 1 << prefix
	if len(data) < length {
		return 0, 0, ErrTruncatedPacket
	}
	v := uint64(data[0] & 0x3f)
	for i := 1; i < length; i++ {
		v = (v << 8) | uint64(data[i])
	}
	return v, length, nil
}

// StreamFrame carries ordered byte segments for a multiplexed stream ID.
type StreamFrame struct {
	StreamID uint64 `json:"stream_id"`
	Offset   uint64 `json:"offset"`
	Fin      bool   `json:"fin"`
	Data     []byte `json:"data"`
}

// AckRange represents an inclusive range of acknowledged packet numbers [Smallest, Largest].
type AckRange struct {
	Smallest uint64 `json:"smallest"`
	Largest  uint64 `json:"largest"`
}

// AckFrame acknowledges received packets and reports ack delay.
type AckFrame struct {
	LargestAcked uint64        `json:"largest_acked"`
	AckDelay     time.Duration `json:"ack_delay"`
	Ranges       []AckRange    `json:"ranges"`
}

// Frame wraps a union of supported QUIC frame types.
type Frame struct {
	Type   FrameType    `json:"type"`
	Stream *StreamFrame `json:"stream,omitempty"`
	Ack    *AckFrame    `json:"ack,omitempty"`
}

// PacketHeader represents a QUIC long/short packet header.
type PacketHeader struct {
	Type         PacketType `json:"type"`
	DestConnID   uint64     `json:"dest_conn_id"`
	SrcConnID    uint64     `json:"src_conn_id"`
	PacketNumber uint64     `json:"packet_number"`
	TicketID     string     `json:"ticket_id,omitempty"`
}

// Packet is a complete QUIC datagram unit containing a header and one or more frames.
type Packet struct {
	Header PacketHeader `json:"header"`
	Frames []Frame      `json:"frames"`
}

// EncodeFrame serializes a single Frame into dst.
func EncodeFrame(dst []byte, f Frame) []byte {
	dst = append(dst, byte(f.Type))
	switch f.Type {
	case FrameTypeStream:
		sf := f.Stream
		flags := byte(0)
		if sf.Fin {
			flags |= 0x01
		}
		dst = append(dst, flags)
		dst = EncodeVarInt(dst, sf.StreamID)
		dst = EncodeVarInt(dst, sf.Offset)
		dst = EncodeVarInt(dst, uint64(len(sf.Data)))
		dst = append(dst, sf.Data...)
	case FrameTypeAck:
		af := f.Ack
		dst = EncodeVarInt(dst, af.LargestAcked)
		dst = EncodeVarInt(dst, uint64(af.AckDelay.Microseconds()))
		dst = EncodeVarInt(dst, uint64(len(af.Ranges)))
		for _, r := range af.Ranges {
			dst = EncodeVarInt(dst, r.Smallest)
			dst = EncodeVarInt(dst, r.Largest)
		}
	}
	return dst
}

// DecodeFrames parses all frames from a decrypted payload slice.
func DecodeFrames(payload []byte) ([]Frame, error) {
	var frames []Frame
	off := 0
	for off < len(payload) {
		ft := FrameType(payload[off])
		off++
		switch ft {
		case FrameTypePadding, FrameTypePing:
			frames = append(frames, Frame{Type: ft})
		case FrameTypeStream:
			if off >= len(payload) {
				return nil, ErrTruncatedPacket
			}
			fin := (payload[off] & 0x01) != 0
			off++
			sid, n, err := DecodeVarInt(payload[off:])
			if err != nil {
				return nil, err
			}
			off += n
			soff, n, err := DecodeVarInt(payload[off:])
			if err != nil {
				return nil, err
			}
			off += n
			dlen, n, err := DecodeVarInt(payload[off:])
			if err != nil {
				return nil, err
			}
			off += n
			if off+int(dlen) > len(payload) {
				return nil, ErrTruncatedPacket
			}
			data := make([]byte, dlen)
			copy(data, payload[off:off+int(dlen)])
			off += int(dlen)
			frames = append(frames, Frame{
				Type: FrameTypeStream,
				Stream: &StreamFrame{
					StreamID: sid,
					Offset:   soff,
					Fin:      fin,
					Data:     data,
				},
			})
		case FrameTypeAck:
			largest, n, err := DecodeVarInt(payload[off:])
			if err != nil {
				return nil, err
			}
			off += n
			delayUs, n, err := DecodeVarInt(payload[off:])
			if err != nil {
				return nil, err
			}
			off += n
			rcount, n, err := DecodeVarInt(payload[off:])
			if err != nil {
				return nil, err
			}
			off += n
			ranges := make([]AckRange, 0, rcount)
			for i := uint64(0); i < rcount; i++ {
				sm, n, err := DecodeVarInt(payload[off:])
				if err != nil {
					return nil, err
				}
				off += n
				lg, n, err := DecodeVarInt(payload[off:])
				if err != nil {
					return nil, err
				}
				off += n
				ranges = append(ranges, AckRange{Smallest: sm, Largest: lg})
			}
			frames = append(frames, Frame{
				Type: FrameTypeAck,
				Ack: &AckFrame{
					LargestAcked: largest,
					AckDelay:     time.Duration(delayUs) * time.Microsecond,
					Ranges:       ranges,
				},
			})
		default:
			return nil, fmt.Errorf("quic: unknown frame type 0x%x", ft)
		}
	}
	return frames, nil
}

// SealPacket encodes and authenticates/encrypts a QUIC packet with secretKey, including header packet-number protection.
func SealPacket(pkt Packet, secretKey []byte) []byte {
	var hdr []byte
	hdr = append(hdr, byte(pkt.Header.Type))
	var cidBuf [24]byte
	binary.BigEndian.PutUint64(cidBuf[0:8], pkt.Header.DestConnID)
	binary.BigEndian.PutUint64(cidBuf[8:16], pkt.Header.SrcConnID)
	binary.BigEndian.PutUint64(cidBuf[16:24], pkt.Header.PacketNumber)
	hdr = append(hdr, cidBuf[:]...)
	hdr = EncodeVarInt(hdr, uint64(len(pkt.Header.TicketID)))
	hdr = append(hdr, []byte(pkt.Header.TicketID)...)

	var payload []byte
	for _, f := range pkt.Frames {
		payload = EncodeFrame(payload, f)
	}

	// Stream keystream using SHA-256 counter mode keyed by secretKey + PacketNumber + DestConnID.
	ciphertext := xorKeystream(payload, secretKey, pkt.Header.DestConnID, pkt.Header.PacketNumber)

	// Packet-number header protection mask derived from ciphertext sample.
	pnMask := packetNumberMask(secretKey, ciphertext)
	for i := 0; i < 8; i++ {
		hdr[17+i] ^= pnMask[i]
	}

	mac := hmac.New(sha256.New, secretKey)
	mac.Write(hdr[:17])
	mac.Write(cidBuf[16:24]) // unmasked packet number in AAD
	mac.Write(hdr[25:])
	mac.Write(ciphertext)
	tag := mac.Sum(nil)[:16]

	out := make([]byte, 0, len(hdr)+len(ciphertext)+16)
	out = append(out, hdr...)
	out = append(out, ciphertext...)
	out = append(out, tag...)
	return out
}

// OpenPacket removes header protection, verifies the AEAD tag, and decodes all frames.
func OpenPacket(raw []byte, secretKey []byte) (Packet, error) {
	if len(raw) < 1+24+1+16 {
		return Packet{}, ErrTruncatedPacket
	}
	hdr := make([]byte, len(raw)-16)
	copy(hdr, raw[:len(raw)-16])
	tag := raw[len(raw)-16:]

	tlen, n, err := DecodeVarInt(hdr[25:])
	if err != nil {
		return Packet{}, err
	}
	hdrEnd := 25 + n + int(tlen)
	if hdrEnd > len(hdr) {
		return Packet{}, ErrTruncatedPacket
	}
	ciphertext := hdr[hdrEnd:]

	pnMask := packetNumberMask(secretKey, ciphertext)
	unmaskedPNBytes := make([]byte, 8)
	for i := 0; i < 8; i++ {
		unmaskedPNBytes[i] = hdr[17+i] ^ pnMask[i]
	}

	mac := hmac.New(sha256.New, secretKey)
	mac.Write(hdr[:17])
	mac.Write(unmaskedPNBytes)
	mac.Write(hdr[25:hdrEnd])
	mac.Write(ciphertext)
	expectedTag := mac.Sum(nil)[:16]
	if !hmac.Equal(tag, expectedTag) {
		return Packet{}, ErrAuthFailed
	}

	destCID := binary.BigEndian.Uint64(hdr[1:9])
	srcCID := binary.BigEndian.Uint64(hdr[9:17])
	pn := binary.BigEndian.Uint64(unmaskedPNBytes)
	ticketID := string(hdr[25+n : hdrEnd])

	plaintext := xorKeystream(ciphertext, secretKey, destCID, pn)
	frames, err := DecodeFrames(plaintext)
	if err != nil {
		return Packet{}, err
	}
	return Packet{
		Header: PacketHeader{
			Type:         PacketType(hdr[0]),
			DestConnID:   destCID,
			SrcConnID:    srcCID,
			PacketNumber: pn,
			TicketID:     ticketID,
		},
		Frames: frames,
	}, nil
}

func packetNumberMask(secretKey, ciphertext []byte) [8]byte {
	h := hmac.New(sha256.New, secretKey)
	h.Write([]byte("rawgo-quic-hp"))
	if len(ciphertext) >= 16 {
		h.Write(ciphertext[:16])
	} else {
		h.Write(ciphertext)
	}
	sum := h.Sum(nil)
	var mask [8]byte
	copy(mask[:], sum[:8])
	return mask
}

func xorKeystream(in, secretKey []byte, cid, pn uint64) []byte {
	out := make([]byte, len(in))
	var blockBuf [24]byte
	binary.BigEndian.PutUint64(blockBuf[0:8], cid)
	binary.BigEndian.PutUint64(blockBuf[8:16], pn)
	for off := 0; off < len(in); off += 32 {
		binary.BigEndian.PutUint64(blockBuf[16:24], uint64(off/32))
		h := hmac.New(sha256.New, secretKey)
		h.Write(blockBuf[:])
		ks := h.Sum(nil)
		limit := len(in) - off
		if limit > 32 {
			limit = 32
		}
		for i := 0; i < limit; i++ {
			out[off+i] = in[off+i] ^ ks[i]
		}
	}
	return out
}

type streamChunk struct {
	offset uint64
	data   []byte
	fin    bool
}

// StreamBuffer reassembles out-of-order segments for a single QUIC stream without blocking other streams.
type StreamBuffer struct {
	StreamID   uint64
	nextOffset uint64
	finOffset  uint64
	hasFin     bool
	ready      bytes.Buffer
	pending    []streamChunk
}

// Push inserts an in-order or out-of-order StreamFrame and advances contiguous readable bytes.
func (sb *StreamBuffer) Push(sf StreamFrame) {
	if sf.Fin {
		sb.hasFin = true
		sb.finOffset = sf.Offset + uint64(len(sf.Data))
	}
	if len(sf.Data) == 0 {
		return
	}
	end := sf.Offset + uint64(len(sf.Data))
	if end <= sb.nextOffset {
		return
	}
	data := sf.Data
	offset := sf.Offset
	if offset < sb.nextOffset {
		trim := sb.nextOffset - offset
		data = data[trim:]
		offset = sb.nextOffset
	}
	cp := make([]byte, len(data))
	copy(cp, data)
	sb.pending = append(sb.pending, streamChunk{offset: offset, data: cp, fin: sf.Fin})
	sort.Slice(sb.pending, func(i, j int) bool { return sb.pending[i].offset < sb.pending[j].offset })

	for len(sb.pending) > 0 {
		first := sb.pending[0]
		if first.offset > sb.nextOffset {
			break
		}
		sb.pending = sb.pending[1:]
		chunkEnd := first.offset + uint64(len(first.data))
		if chunkEnd <= sb.nextOffset {
			continue
		}
		start := sb.nextOffset - first.offset
		sb.ready.Write(first.data[start:])
		sb.nextOffset = chunkEnd
	}
}

// ReadAvailable drains all contiguous reassembled bytes currently available on this stream.
func (sb *StreamBuffer) ReadAvailable() ([]byte, bool) {
	out := make([]byte, sb.ready.Len())
	_, _ = sb.ready.Read(out)
	complete := sb.hasFin && sb.nextOffset >= sb.finOffset && len(sb.pending) == 0 && sb.ready.Len() == 0
	return out, complete
}

// SentPacket tracks an in-flight packet for RTT estimation and congestion control.
type SentPacket struct {
	PacketNumber uint64
	Bytes        int
	SentAt       time.Time
	InFlight     bool
}

// CongestionStats snapshots the RFC 9002 RTT & congestion state.
type CongestionStats struct {
	SmoothedRTT   time.Duration `json:"smoothed_rtt"`
	RTTVar        time.Duration `json:"rtt_var"`
	MinRTT        time.Duration `json:"min_rtt"`
	Cwnd          int           `json:"cwnd"`
	Ssthresh      int           `json:"ssthresh"`
	BytesInFlight int           `json:"bytes_in_flight"`
	PacketsAcked  int           `json:"packets_acked"`
	PacketsLost   int           `json:"packets_lost"`
}

// CongestionController implements RFC 9002 RTT estimation and NewReno/Cubic-style congestion window management.
type CongestionController struct {
	mu            sync.Mutex
	maxDatagram   int
	smoothedRTT   time.Duration
	rttVar        time.Duration
	minRTT        time.Duration
	cwnd          int
	ssthresh      int
	bytesInFlight int
	packetsAcked  int
	packetsLost   int
	sent          map[uint64]SentPacket
}

// NewCongestionController creates an RFC 9002 congestion controller with initial window = 10 * maxDatagram.
func NewCongestionController(maxDatagram int) *CongestionController {
	if maxDatagram <= 0 {
		maxDatagram = 1200
	}
	return &CongestionController{
		maxDatagram: maxDatagram,
		cwnd:        10 * maxDatagram,
		ssthresh:    64 * maxDatagram,
		sent:        make(map[uint64]SentPacket),
	}
}

// CanSend reports whether n bytes fit within the current congestion window.
func (cc *CongestionController) CanSend(n int) bool {
	cc.mu.Lock()
	defer cc.mu.Unlock()
	return cc.bytesInFlight+n <= cc.cwnd
}

// OnPacketSent records a newly transmitted packet of size bytes.
func (cc *CongestionController) OnPacketSent(pn uint64, size int, now time.Time) {
	cc.mu.Lock()
	defer cc.mu.Unlock()
	cc.sent[pn] = SentPacket{
		PacketNumber: pn,
		Bytes:        size,
		SentAt:       now,
		InFlight:     true,
	}
	cc.bytesInFlight += size
}

// OnAckReceived processes an AckFrame, updates RFC 9002 SmoothedRTT/RTTVar, and grows Cwnd.
func (cc *CongestionController) OnAckReceived(ack AckFrame, now time.Time) {
	cc.mu.Lock()
	defer cc.mu.Unlock()

	if sp, ok := cc.sent[ack.LargestAcked]; ok {
		latestRTT := now.Sub(sp.SentAt)
		if latestRTT < 0 {
			latestRTT = time.Millisecond
		}
		if cc.minRTT == 0 || latestRTT < cc.minRTT {
			cc.minRTT = latestRTT
		}
		adjRTT := latestRTT
		if adjRTT-cc.minRTT >= ack.AckDelay {
			adjRTT -= ack.AckDelay
		}
		if cc.smoothedRTT == 0 {
			cc.smoothedRTT = adjRTT
			cc.rttVar = adjRTT / 2
		} else {
			diff := cc.smoothedRTT - adjRTT
			if diff < 0 {
				diff = -diff
			}
			cc.rttVar = (3*cc.rttVar + diff) / 4
			cc.smoothedRTT = (7*cc.smoothedRTT + adjRTT) / 8
		}
	}

	for _, r := range ack.Ranges {
		for pn := r.Smallest; pn <= r.Largest; pn++ {
			sp, ok := cc.sent[pn]
			if !ok || !sp.InFlight {
				continue
			}
			delete(cc.sent, pn)
			cc.bytesInFlight -= sp.Bytes
			if cc.bytesInFlight < 0 {
				cc.bytesInFlight = 0
			}
			cc.packetsAcked++
			if cc.cwnd < cc.ssthresh {
				// Slow start: exponential growth
				cc.cwnd += sp.Bytes
			} else {
				// Congestion avoidance: additive increase
				inc := (cc.maxDatagram * sp.Bytes) / cc.cwnd
				if inc < 1 {
					inc = 1
				}
				cc.cwnd += inc
			}
		}
	}
}

// OnPacketLost multiplicative-decreases Cwnd and Ssthresh per RFC 9002.
func (cc *CongestionController) OnPacketLost(pn uint64) {
	cc.mu.Lock()
	defer cc.mu.Unlock()
	if sp, ok := cc.sent[pn]; ok && sp.InFlight {
		delete(cc.sent, pn)
		cc.bytesInFlight -= sp.Bytes
		if cc.bytesInFlight < 0 {
			cc.bytesInFlight = 0
		}
	}
	cc.packetsLost++
	newCwnd := cc.cwnd / 2
	minCwnd := 2 * cc.maxDatagram
	if newCwnd < minCwnd {
		newCwnd = minCwnd
	}
	cc.ssthresh = newCwnd
	cc.cwnd = newCwnd
}

// Stats returns a snapshot of the congestion controller metrics.
func (cc *CongestionController) Stats() CongestionStats {
	cc.mu.Lock()
	defer cc.mu.Unlock()
	return CongestionStats{
		SmoothedRTT:   cc.smoothedRTT,
		RTTVar:        cc.rttVar,
		MinRTT:        cc.minRTT,
		Cwnd:          cc.cwnd,
		Ssthresh:      cc.ssthresh,
		BytesInFlight: cc.bytesInFlight,
		PacketsAcked:  cc.packetsAcked,
		PacketsLost:   cc.packetsLost,
	}
}

// SessionTicket represents an HMAC-authenticated 0-RTT resumption token.
type SessionTicket struct {
	TicketID  string    `json:"ticket_id"`
	ClientID  string    `json:"client_id"`
	ExpiresAt time.Time `json:"expires_at"`
	Signature []byte    `json:"signature"`
}

// SessionTicketStore issues and validates replay-protected 0-RTT session tickets.
type SessionTicketStore struct {
	mu      sync.Mutex
	secret  []byte
	usedIDs map[string]time.Time
}

// NewSessionTicketStore creates a 0-RTT ticket store with anti-replay tracking.
func NewSessionTicketStore(secret []byte) *SessionTicketStore {
	return &SessionTicketStore{
		secret:  append([]byte(nil), secret...),
		usedIDs: make(map[string]time.Time),
	}
}

// IssueTicket mints a signed 0-RTT ticket for clientID valid for ttl.
func (s *SessionTicketStore) IssueTicket(ticketID, clientID string, now time.Time, ttl time.Duration) SessionTicket {
	exp := now.Add(ttl).UTC()
	sig := s.sign(ticketID, clientID, exp)
	return SessionTicket{
		TicketID:  ticketID,
		ClientID:  clientID,
		ExpiresAt: exp,
		Signature: sig,
	}
}

// ValidateZeroRTT verifies the ticket signature, checks expiration, and enforces single-use anti-replay.
func (s *SessionTicketStore) ValidateZeroRTT(t SessionTicket, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if now.After(t.ExpiresAt) {
		return ErrTicketExpired
	}
	expected := s.sign(t.TicketID, t.ClientID, t.ExpiresAt)
	if !hmac.Equal(t.Signature, expected) {
		return ErrAuthFailed
	}
	if _, seen := s.usedIDs[t.TicketID]; seen {
		return ErrReplayDetected
	}
	s.usedIDs[t.TicketID] = now
	return nil
}

func (s *SessionTicketStore) sign(ticketID, clientID string, exp time.Time) []byte {
	mac := hmac.New(sha256.New, s.secret)
	mac.Write([]byte(ticketID))
	mac.Write([]byte{0})
	mac.Write([]byte(clientID))
	var ts [8]byte
	binary.BigEndian.PutUint64(ts[:], uint64(exp.UnixNano()))
	mac.Write(ts[:])
	return mac.Sum(nil)
}

// Multiplexer coordinates multiplexed QUIC streams, packet sealing/opening, 0-RTT validation, and congestion control.
type Multiplexer struct {
	mu      sync.Mutex
	secret  []byte
	streams map[uint64]*StreamBuffer
	cc      *CongestionController
	tickets *SessionTicketStore
	nextPN  uint64
}

// NewMultiplexer creates a QUIC stream multiplexer with secretKey and maxDatagram size.
func NewMultiplexer(secretKey []byte, maxDatagram int) *Multiplexer {
	return &Multiplexer{
		secret:  append([]byte(nil), secretKey...),
		streams: make(map[uint64]*StreamBuffer),
		cc:      NewCongestionController(maxDatagram),
		tickets: NewSessionTicketStore(secretKey),
	}
}

// Congestion returns the multiplexer's RFC 9002 congestion controller.
func (m *Multiplexer) Congestion() *CongestionController {
	return m.cc
}

// Tickets returns the multiplexer's 0-RTT SessionTicketStore.
func (m *Multiplexer) Tickets() *SessionTicketStore {
	return m.tickets
}

// IngestPacket decrypts a raw packet, processes any ACK or STREAM frames, and returns newly readable stream payloads.
func (m *Multiplexer) IngestPacket(raw []byte, now time.Time) (Packet, map[uint64][]byte, error) {
	pkt, err := OpenPacket(raw, m.secret)
	if err != nil {
		return Packet{}, nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	delivered := make(map[uint64][]byte)
	for _, f := range pkt.Frames {
		switch f.Type {
		case FrameTypeAck:
			if f.Ack != nil {
				m.cc.OnAckReceived(*f.Ack, now)
			}
		case FrameTypeStream:
			if f.Stream != nil {
				sb := m.streams[f.Stream.StreamID]
				if sb == nil {
					sb = &StreamBuffer{StreamID: f.Stream.StreamID}
					m.streams[f.Stream.StreamID] = sb
				}
				sb.Push(*f.Stream)
				if data, _ := sb.ReadAvailable(); len(data) > 0 {
					delivered[f.Stream.StreamID] = append(delivered[f.Stream.StreamID], data...)
				}
			}
		}
	}
	return pkt, delivered, nil
}
