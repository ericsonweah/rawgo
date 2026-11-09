package webrtc

import (
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"net"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	ErrInvalidSTUNPacket = errors.New("webrtc: invalid RFC 5389 STUN packet")
	ErrInvalidSDP        = errors.New("webrtc: invalid SDP session description")
	ErrInvalidFrame      = errors.New("webrtc: invalid DataChannel binary frame")
	ErrRelayNotFound     = errors.New("webrtc: TURN relay allocation not found")
)

// ============================================================================
// 1. RFC 5389 STUN Binary Codec (XOR-MAPPED-ADDRESS & CRC32 FINGERPRINT)
// ============================================================================

const (
	STUNMagicCookie uint32 = 0x2112A442

	STUNBindingRequest uint16 = 0x0001
	STUNBindingSuccess uint16 = 0x0101

	attrXORMappedAddress uint16 = 0x0020
	attrFingerprint      uint16 = 0x8028
	stunFingerprintXOR   uint32 = 0x5354554e
)

// STUNMessage represents a parsed RFC 5389 STUN Binding Request or Response.
type STUNMessage struct {
	Type          uint16   `json:"type"`
	TransactionID [12]byte `json:"transaction_id"`
	MappedIP      string   `json:"mapped_ip,omitempty"`
	MappedPort    uint16   `json:"mapped_port,omitempty"`
	FingerprintOK bool     `json:"fingerprint_ok"`
}

// EncodeSTUNBindingRequest encodes an RFC 5389 STUN Binding Request with a CRC32 FINGERPRINT attribute.
func EncodeSTUNBindingRequest(txID [12]byte) []byte {
	// 20-byte header + 8-byte FINGERPRINT attribute
	buf := make([]byte, 28)
	binary.BigEndian.PutUint16(buf[0:2], STUNBindingRequest)
	binary.BigEndian.PutUint16(buf[2:4], 8) // message length Including FINGERPRINT
	binary.BigEndian.PutUint32(buf[4:8], STUNMagicCookie)
	copy(buf[8:20], txID[:])

	binary.BigEndian.PutUint16(buf[20:22], attrFingerprint)
	binary.BigEndian.PutUint16(buf[22:24], 4)
	fp := crc32.ChecksumIEEE(buf[:20]) ^ stunFingerprintXOR
	binary.BigEndian.PutUint32(buf[24:28], fp)
	return buf
}

// EncodeSTUNBindingSuccess encodes an RFC 5389 STUN Binding Success Response containing
// an IPv4 XOR-MAPPED-ADDRESS attribute and a CRC32 FINGERPRINT attribute.
func EncodeSTUNBindingSuccess(txID [12]byte, clientIP string, clientPort uint16) ([]byte, error) {
	ip := net.ParseIP(strings.TrimSpace(clientIP)).To4()
	if ip == nil {
		return nil, fmt.Errorf("%w: invalid IPv4 address %q", ErrInvalidSTUNPacket, clientIP)
	}
	// 20-byte header + 12-byte XOR-MAPPED-ADDRESS + 8-byte FINGERPRINT = 40 bytes
	buf := make([]byte, 40)
	binary.BigEndian.PutUint16(buf[0:2], STUNBindingSuccess)
	binary.BigEndian.PutUint16(buf[2:4], 20) // 12 + 8 bytes of attributes
	binary.BigEndian.PutUint32(buf[4:8], STUNMagicCookie)
	copy(buf[8:20], txID[:])

	// Attribute 1: XOR-MAPPED-ADDRESS (type 0x0020, len 8)
	binary.BigEndian.PutUint16(buf[20:22], attrXORMappedAddress)
	binary.BigEndian.PutUint16(buf[22:24], 8)
	buf[24] = 0x00
	buf[25] = 0x01 // IPv4 family
	xPort := clientPort ^ uint16(STUNMagicCookie>>16)
	binary.BigEndian.PutUint16(buf[26:28], xPort)
	rawIP := binary.BigEndian.Uint32(ip)
	xIP := rawIP ^ STUNMagicCookie
	binary.BigEndian.PutUint32(buf[28:32], xIP)

	// Attribute 2: FINGERPRINT (type 0x8028, len 4)
	binary.BigEndian.PutUint16(buf[32:34], attrFingerprint)
	binary.BigEndian.PutUint16(buf[34:36], 4)
	fp := crc32.ChecksumIEEE(buf[:32]) ^ stunFingerprintXOR
	binary.BigEndian.PutUint32(buf[36:40], fp)
	return buf, nil
}

// DecodeSTUNMessage decodes and validates an RFC 5389 STUN packet.
func DecodeSTUNMessage(pkt []byte) (STUNMessage, error) {
	if len(pkt) < 20 {
		return STUNMessage{}, ErrInvalidSTUNPacket
	}
	msgType := binary.BigEndian.Uint16(pkt[0:2])
	msgLen := int(binary.BigEndian.Uint16(pkt[2:4]))
	cookie := binary.BigEndian.Uint32(pkt[4:8])
	if cookie != STUNMagicCookie || 20+msgLen > len(pkt) {
		return STUNMessage{}, ErrInvalidSTUNPacket
	}
	var msg STUNMessage
	msg.Type = msgType
	copy(msg.TransactionID[:], pkt[8:20])

	offset := 20
	end := 20 + msgLen
	for offset+4 <= end {
		aType := binary.BigEndian.Uint16(pkt[offset : offset+2])
		aLen := int(binary.BigEndian.Uint16(pkt[offset+2 : offset+4]))
		valStart := offset + 4
		valEnd := valStart + aLen
		if valEnd > end {
			return STUNMessage{}, ErrInvalidSTUNPacket
		}
		val := pkt[valStart:valEnd]
		switch aType {
		case attrXORMappedAddress:
			if len(val) >= 8 && val[1] == 0x01 {
				xPort := binary.BigEndian.Uint16(val[2:4])
				msg.MappedPort = xPort ^ uint16(STUNMagicCookie>>16)
				xIP := binary.BigEndian.Uint32(val[4:8])
				rawIP := xIP ^ STUNMagicCookie
				ipBytes := make([]byte, 4)
				binary.BigEndian.PutUint32(ipBytes, rawIP)
				msg.MappedIP = net.IP(ipBytes).String()
			}
		case attrFingerprint:
			if len(val) == 4 {
				gotFP := binary.BigEndian.Uint32(val)
				wantFP := crc32.ChecksumIEEE(pkt[:offset]) ^ stunFingerprintXOR
				msg.FingerprintOK = (gotFP == wantFP)
			}
		}
		// Pad to 4-byte boundary
		padded := (aLen + 3) & ^3
		offset = valStart + padded
	}
	return msg, nil
}

// ============================================================================
// 2. RFC 8445 ICE Candidate Gathering & Checklist Pair Prioritization
// ============================================================================

// CandidateType identifies the ICE candidate class.
type CandidateType string

const (
	CandidateHost  CandidateType = "host"
	CandidateSrflx CandidateType = "srflx"
	CandidateRelay CandidateType = "relay"
)

// Candidate represents an RFC 8445 ICE transport candidate.
type Candidate struct {
	Foundation string        `json:"foundation"`
	Component  int           `json:"component"`
	Protocol   string        `json:"protocol"`
	Priority   uint32        `json:"priority"`
	Address    string        `json:"address"`
	Port       int           `json:"port"`
	Type       CandidateType `json:"type"`
}

// ComputeCandidatePriority calculates the RFC 8445 §5.1.2.1 candidate priority.
func ComputeCandidatePriority(candType CandidateType, localPref uint16, componentID uint8) uint32 {
	var typePref uint32
	switch candType {
	case CandidateHost:
		typePref = 126
	case CandidateSrflx:
		typePref = 100
	case CandidateRelay:
		typePref = 0
	default:
		typePref = 60
	}
	if componentID == 0 {
		componentID = 1
	}
	return (typePref << 24) | (uint32(localPref) << 8) | uint32(255-(componentID-1))
}

// CandidatePair represents a local-remote ICE connectivity check pair.
type CandidatePair struct {
	Local        Candidate `json:"local"`
	Remote       Candidate `json:"remote"`
	PairPriority uint64    `json:"pair_priority"`
	Nominated    bool      `json:"nominated"`
}

// ComputePairPriority computes the 64-bit RFC 8445 §6.1.2.3 candidate pair priority:
// pair_priority = 2^32 * MIN(G, D) + 2 * MAX(G, D) + (G > D ? 1 : 0).
func ComputePairPriority(controllingPriority, controlledPriority uint32) uint64 {
	g := uint64(controllingPriority)
	d := uint64(controlledPriority)
	minGD := g
	maxGD := d
	if d < g {
		minGD = d
		maxGD = g
	}
	var tie uint64
	if g > d {
		tie = 1
	}
	return (uint64(1)<<32)*minGD + 2*maxGD + tie
}

// FormCandidatePairs pairs local and remote candidates of matching protocol and sorts them by PairPriority descending.
func FormCandidatePairs(local, remote []Candidate, isControlling bool) []CandidatePair {
	var pairs []CandidatePair
	for _, l := range local {
		for _, r := range remote {
			if !strings.EqualFold(l.Protocol, r.Protocol) {
				continue
			}
			var prio uint64
			if isControlling {
				prio = ComputePairPriority(l.Priority, r.Priority)
			} else {
				prio = ComputePairPriority(r.Priority, l.Priority)
			}
			pairs = append(pairs, CandidatePair{
				Local:        l,
				Remote:       r,
				PairPriority: prio,
			})
		}
	}
	sort.SliceStable(pairs, func(i, j int) bool {
		return pairs[i].PairPriority > pairs[j].PairPriority
	})
	if len(pairs) > 0 {
		pairs[0].Nominated = true
	}
	return pairs
}

// ============================================================================
// 3. SDP Offer/Answer Parser & Formatter (`webrtc-datachannel`)
// ============================================================================

// SessionDescription represents a WebRTC SDP Offer or Answer.
type SessionDescription struct {
	Type        string      `json:"type"` // "offer" or "answer"
	SessionID   string      `json:"session_id"`
	ICEUfrag    string      `json:"ice_ufrag"`
	ICEPwd      string      `json:"ice_pwd"`
	Fingerprint string      `json:"fingerprint"` // e.g. "sha-256 AA:BB:..."
	Setup       string      `json:"setup"`       // "actpass", "active", "passive"
	SCTPPort    int         `json:"sctp_port"`
	Candidates  []Candidate `json:"candidates"`
}

// FormatSDP serializes a SessionDescription into RFC 8866 SDP lines.
func FormatSDP(desc SessionDescription) string {
	if desc.SessionID == "" {
		desc.SessionID = "1000001"
	}
	if desc.Setup == "" {
		if desc.Type == "answer" {
			desc.Setup = "active"
		} else {
			desc.Setup = "actpass"
		}
	}
	if desc.SCTPPort <= 0 {
		desc.SCTPPort = 5000
	}
	var b strings.Builder
	b.WriteString("v=0\r\n")
	b.WriteString(fmt.Sprintf("o=- %s 2 IN IP4 127.0.0.1\r\n", desc.SessionID))
	b.WriteString("s=-\r\n")
	b.WriteString("t=0 0\r\n")
	b.WriteString("m=application 9 UDP/DTLS/SCTP webrtc-datachannel\r\n")
	b.WriteString("c=IN IP4 0.0.0.0\r\n")
	if desc.ICEUfrag != "" {
		b.WriteString(fmt.Sprintf("a=ice-ufrag:%s\r\n", desc.ICEUfrag))
	}
	if desc.ICEPwd != "" {
		b.WriteString(fmt.Sprintf("a=ice-pwd:%s\r\n", desc.ICEPwd))
	}
	if desc.Fingerprint != "" {
		b.WriteString(fmt.Sprintf("a=fingerprint:%s\r\n", desc.Fingerprint))
	}
	b.WriteString(fmt.Sprintf("a=setup:%s\r\n", desc.Setup))
	b.WriteString(fmt.Sprintf("a=sctp-port:%d\r\n", desc.SCTPPort))
	for _, c := range desc.Candidates {
		proto := c.Protocol
		if proto == "" {
			proto = "udp"
		}
		comp := c.Component
		if comp <= 0 {
			comp = 1
		}
		fnd := c.Foundation
		if fnd == "" {
			fnd = "1"
		}
		b.WriteString(fmt.Sprintf("a=candidate:%s %d %s %d %s %d typ %s\r\n",
			fnd, comp, proto, c.Priority, c.Address, c.Port, string(c.Type)))
	}
	return b.String()
}

// ParseSDP parses an RFC 8866 SDP text into a SessionDescription.
func ParseSDP(sdpType, rawSDP string) (SessionDescription, error) {
	lines := strings.Split(strings.ReplaceAll(rawSDP, "\r\n", "\n"), "\n")
	desc := SessionDescription{
		Type:     sdpType,
		SCTPPort: 5000,
	}
	hasVersion := false
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if line == "v=0" {
			hasVersion = true
			continue
		}
		if strings.HasPrefix(line, "o=") {
			parts := strings.Fields(strings.TrimPrefix(line, "o="))
			if len(parts) >= 2 {
				desc.SessionID = parts[1]
			}
			continue
		}
		if !strings.HasPrefix(line, "a=") {
			continue
		}
		attr := strings.TrimPrefix(line, "a=")
		switch {
		case strings.HasPrefix(attr, "ice-ufrag:"):
			desc.ICEUfrag = strings.TrimPrefix(attr, "ice-ufrag:")
		case strings.HasPrefix(attr, "ice-pwd:"):
			desc.ICEPwd = strings.TrimPrefix(attr, "ice-pwd:")
		case strings.HasPrefix(attr, "fingerprint:"):
			desc.Fingerprint = strings.TrimPrefix(attr, "fingerprint:")
		case strings.HasPrefix(attr, "setup:"):
			desc.Setup = strings.TrimPrefix(attr, "setup:")
		case strings.HasPrefix(attr, "sctp-port:"):
			desc.SCTPPort, _ = strconv.Atoi(strings.TrimPrefix(attr, "sctp-port:"))
		case strings.HasPrefix(attr, "candidate:"):
			fields := strings.Fields(strings.TrimPrefix(attr, "candidate:"))
			if len(fields) >= 8 && fields[6] == "typ" {
				comp, _ := strconv.Atoi(fields[1])
				prio, _ := strconv.ParseUint(fields[3], 10, 32)
				port, _ := strconv.Atoi(fields[5])
				desc.Candidates = append(desc.Candidates, Candidate{
					Foundation: fields[0],
					Component:  comp,
					Protocol:   fields[2],
					Priority:   uint32(prio),
					Address:    fields[4],
					Port:       port,
					Type:       CandidateType(fields[7]),
				})
			}
		}
	}
	if !hasVersion || desc.ICEUfrag == "" || desc.ICEPwd == "" {
		return SessionDescription{}, ErrInvalidSDP
	}
	return desc, nil
}

// ============================================================================
// 4. TURN-Style P2P Relay Server & WebRTC DataChannel Frame Encapsulation
// ============================================================================

// DataChannelFrame represents a binary-framed WebRTC DataChannel message (`RGDC` magic).
type DataChannelFrame struct {
	StreamID  uint16 `json:"stream_id"`
	IsBinary  bool   `json:"is_binary"`
	Sequence  uint32 `json:"sequence"`
	Payload   []byte `json:"payload"`
}

// EncodeDataChannelFrame serializes a DataChannelFrame into a CRC32-protected binary packet.
func EncodeDataChannelFrame(f DataChannelFrame) []byte {
	// 4B magic "RGDC" + 2B streamID + 1B flags + 4B seq + 4B payloadLen + payload + 4B CRC32
	buf := make([]byte, 15+len(f.Payload)+4)
	copy(buf[0:4], "RGDC")
	binary.BigEndian.PutUint16(buf[4:6], f.StreamID)
	if f.IsBinary {
		buf[6] = 1
	}
	binary.BigEndian.PutUint32(buf[7:11], f.Sequence)
	binary.BigEndian.PutUint32(buf[11:15], uint32(len(f.Payload)))
	copy(buf[15:15+len(f.Payload)], f.Payload)
	crc := crc32.ChecksumIEEE(buf[:15+len(f.Payload)])
	binary.BigEndian.PutUint32(buf[15+len(f.Payload):], crc)
	return buf
}

// DecodeDataChannelFrame parses and verifies a CRC32-protected DataChannelFrame.
func DecodeDataChannelFrame(raw []byte) (DataChannelFrame, error) {
	if len(raw) < 19 || string(raw[0:4]) != "RGDC" {
		return DataChannelFrame{}, ErrInvalidFrame
	}
	pLen := int(binary.BigEndian.Uint32(raw[11:15]))
	if 15+pLen+4 != len(raw) {
		return DataChannelFrame{}, ErrInvalidFrame
	}
	gotCRC := binary.BigEndian.Uint32(raw[15+pLen:])
	wantCRC := crc32.ChecksumIEEE(raw[:15+pLen])
	if gotCRC != wantCRC {
		return DataChannelFrame{}, ErrInvalidFrame
	}
	payload := make([]byte, pLen)
	copy(payload, raw[15:15+pLen])
	return DataChannelFrame{
		StreamID: binary.BigEndian.Uint16(raw[4:6]),
		IsBinary: raw[6] == 1,
		Sequence: binary.BigEndian.Uint32(raw[7:11]),
		Payload:  payload,
	}, nil
}

// RelayAllocation represents a TURN-style relay address allocation for NAT-symmetric peers.
type RelayAllocation struct {
	AllocationID string    `json:"allocation_id"`
	PeerID       string    `json:"peer_id"`
	RelayAddress string    `json:"relay_address"`
	RelayPort    int       `json:"relay_port"`
	ExpiresAt    time.Time `json:"expires_at"`
}

// RelayServer manages TURN-style relay allocations and buffers relayed DataChannel frames between peers.
type RelayServer struct {
	mu          sync.RWMutex
	nextPort    int
	allocations map[string]RelayAllocation
	inbox       map[string][]DataChannelFrame // allocationID -> queued frames
}

// NewRelayServer creates a new TURN-style RelayServer starting at basePort.
func NewRelayServer(basePort int) *RelayServer {
	if basePort <= 0 {
		basePort = 34780
	}
	return &RelayServer{
		nextPort:    basePort,
		allocations: make(map[string]RelayAllocation),
		inbox:       make(map[string][]DataChannelFrame),
	}
}

// Allocate creates a new TURN-style RelayAllocation for peerID with the given TTL.
func (rs *RelayServer) Allocate(peerID string, ttl time.Duration) RelayAllocation {
	if ttl <= 0 {
		ttl = 10 * time.Minute
	}
	rs.mu.Lock()
	defer rs.mu.Unlock()
	rs.nextPort++
	allocID := fmt.Sprintf("turn-%s-%d", strings.TrimSpace(peerID), rs.nextPort)
	alloc := RelayAllocation{
		AllocationID: allocID,
		PeerID:       strings.TrimSpace(peerID),
		RelayAddress: "198.51.100.1",
		RelayPort:    rs.nextPort,
		ExpiresAt:    time.Now().UTC().Add(ttl),
	}
	rs.allocations[allocID] = alloc
	return alloc
}

// SendFrame relays a DataChannelFrame to targetAllocationID.
func (rs *RelayServer) SendFrame(targetAllocationID string, frame DataChannelFrame) error {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	if _, ok := rs.allocations[targetAllocationID]; !ok {
		return ErrRelayNotFound
	}
	rs.inbox[targetAllocationID] = append(rs.inbox[targetAllocationID], frame)
	return nil
}

// DrainFrames pops and returns all queued DataChannelFrames for allocationID.
func (rs *RelayServer) DrainFrames(allocationID string) ([]DataChannelFrame, error) {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	if _, ok := rs.allocations[allocationID]; !ok {
		return nil, ErrRelayNotFound
	}
	frames := rs.inbox[allocationID]
	delete(rs.inbox, allocationID)
	return frames, nil
}
