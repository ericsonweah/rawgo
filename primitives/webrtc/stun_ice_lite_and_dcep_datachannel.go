package webrtc

import (
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Version identifies the primitives/webrtc release version.
const Version = "0.2.0"

var (
	// ErrSTUNIntegrityMismatch indicates HMAC-SHA1 MESSAGE-INTEGRITY verification failed.
	ErrSTUNIntegrityMismatch = errors.New("webrtc: RFC 8489 STUN MESSAGE-INTEGRITY HMAC-SHA1 mismatch")
	// ErrSTUNFingerprintMismatch indicates CRC-32 FINGERPRINT verification failed.
	ErrSTUNFingerprintMismatch = errors.New("webrtc: RFC 8489 STUN FINGERPRINT CRC-32 mismatch")
	// ErrInvalidDCEPPacket indicates a malformed RFC 8832 DCEP control message.
	ErrInvalidDCEPPacket = errors.New("webrtc: invalid RFC 8832 DCEP message")
	// ErrConsentExpired indicates RFC 7675 peer consent is missing, expired, or revoked.
	ErrConsentExpired = errors.New("webrtc: RFC 7675 ICE consent expired or not established")
)

// ============================================================================
// 1. RFC 8489 STUN Codec (XOR-MAPPED-ADDRESS IPv4/IPv6, MESSAGE-INTEGRITY, FINGERPRINT)
// ============================================================================

const (
	STUNBindingIndication uint16 = 0x0011
	STUNBindingError      uint16 = 0x0111

	STUNAttrUsername         uint16 = 0x0006
	STUNAttrMessageIntegrity uint16 = 0x0008
	STUNAttrXORMappedAddr    uint16 = 0x0020
	STUNAttrPriority         uint16 = 0x0024
	STUNAttrUseCandidate     uint16 = 0x0025
	STUNAttrFingerprint      uint16 = 0x8028
	STUNAttrICEControlled    uint16 = 0x8029
	STUNAttrICEControlling   uint16 = 0x802A
)

// CandidatePrflx identifies a peer-reflexive candidate discovered during STUN connectivity checks.
const CandidatePrflx CandidateType = "prflx"

// STUNBindingParams configures an RFC 8489 / RFC 8445 STUN Binding message.
type STUNBindingParams struct {
	MessageType        uint16
	TransactionID      [12]byte
	Username           string
	MappedIP           string
	MappedPort         uint16
	Priority           uint32
	UseCandidate       bool
	ICEControlling     uint64
	HasICEControlling  bool
	ICEControlled      uint64
	HasICEControlled   bool
	IntegrityKey       []byte
	OmitFingerprint    bool
}

// ParsedSTUNMessage holds all decoded and verified RFC 8489 / RFC 8445 STUN attributes.
type ParsedSTUNMessage struct {
	Type               uint16   `json:"type"`
	TransactionID      [12]byte `json:"transaction_id"`
	Username           string   `json:"username,omitempty"`
	MappedIP           string   `json:"mapped_ip,omitempty"`
	MappedPort         uint16   `json:"mapped_port,omitempty"`
	Priority           uint32   `json:"priority,omitempty"`
	UseCandidate       bool     `json:"use_candidate"`
	ICEControlling     uint64   `json:"ice_controlling,omitempty"`
	HasICEControlling  bool     `json:"has_ice_controlling"`
	ICEControlled      uint64   `json:"ice_controlled,omitempty"`
	HasICEControlled   bool     `json:"has_ice_controlled"`
	IntegrityPresent   bool     `json:"integrity_present"`
	IntegrityOK        bool     `json:"integrity_ok"`
	FingerprintPresent bool     `json:"fingerprint_present"`
	FingerprintOK      bool     `json:"fingerprint_ok"`
}

func appendSTUNAttr(buf []byte, attrType uint16, value []byte) []byte {
	paddedLen := (len(value) + 3) & ^3
	off := len(buf)
	buf = append(buf, make([]byte, 4+paddedLen)...)
	binary.BigEndian.PutUint16(buf[off:off+2], attrType)
	binary.BigEndian.PutUint16(buf[off+2:off+4], uint16(len(value)))
	copy(buf[off+4:off+4+len(value)], value)
	return buf
}

func encodeXORMappedAddressValue(ipStr string, port uint16, txID [12]byte) ([]byte, error) {
	parsed := net.ParseIP(strings.TrimSpace(ipStr))
	if parsed == nil {
		return nil, fmt.Errorf("%w: invalid mapped IP %q", ErrInvalidSTUNPacket, ipStr)
	}
	xPort := port ^ uint16(STUNMagicCookie>>16)
	if ip4 := parsed.To4(); ip4 != nil {
		val := make([]byte, 8)
		val[0] = 0x00
		val[1] = 0x01 // IPv4
		binary.BigEndian.PutUint16(val[2:4], xPort)
		rawIP := binary.BigEndian.Uint32(ip4)
		binary.BigEndian.PutUint32(val[4:8], rawIP^STUNMagicCookie)
		return val, nil
	}
	ip16 := parsed.To16()
	if ip16 == nil {
		return nil, fmt.Errorf("%w: invalid IPv6 address %q", ErrInvalidSTUNPacket, ipStr)
	}
	val := make([]byte, 20)
	val[0] = 0x00
	val[1] = 0x02 // IPv6
	binary.BigEndian.PutUint16(val[2:4], xPort)
	var mask [16]byte
	binary.BigEndian.PutUint32(mask[0:4], STUNMagicCookie)
	copy(mask[4:16], txID[:])
	for i := 0; i < 16; i++ {
		val[4+i] = ip16[i] ^ mask[i]
	}
	return val, nil
}

// EncodeSTUNBinding serializes an RFC 8489 STUN Binding message with magic cookie 0x2112A442,
// optional ICE attributes, RFC 8489 §14.5 length-adjusted HMAC-SHA1 MESSAGE-INTEGRITY,
// and RFC 8489 §14.7 CRC-32 ^ 0x5354554e FINGERPRINT.
func EncodeSTUNBinding(params STUNBindingParams) ([]byte, error) {
	msgType := params.MessageType
	if msgType == 0 {
		msgType = STUNBindingRequest
	}
	buf := make([]byte, 20, 128)
	binary.BigEndian.PutUint16(buf[0:2], msgType)
	binary.BigEndian.PutUint16(buf[2:4], 0)
	binary.BigEndian.PutUint32(buf[4:8], STUNMagicCookie)
	copy(buf[8:20], params.TransactionID[:])

	if params.Username != "" {
		buf = appendSTUNAttr(buf, STUNAttrUsername, []byte(params.Username))
	}
	if params.MappedIP != "" {
		xma, err := encodeXORMappedAddressValue(params.MappedIP, params.MappedPort, params.TransactionID)
		if err != nil {
			return nil, err
		}
		buf = appendSTUNAttr(buf, STUNAttrXORMappedAddr, xma)
	}
	if params.Priority != 0 {
		var tmp [4]byte
		binary.BigEndian.PutUint32(tmp[:], params.Priority)
		buf = appendSTUNAttr(buf, STUNAttrPriority, tmp[:])
	}
	if params.UseCandidate {
		buf = appendSTUNAttr(buf, STUNAttrUseCandidate, nil)
	}
	if params.HasICEControlling {
		var tmp [8]byte
		binary.BigEndian.PutUint64(tmp[:], params.ICEControlling)
		buf = appendSTUNAttr(buf, STUNAttrICEControlling, tmp[:])
	}
	if params.HasICEControlled {
		var tmp [8]byte
		binary.BigEndian.PutUint64(tmp[:], params.ICEControlled)
		buf = appendSTUNAttr(buf, STUNAttrICEControlled, tmp[:])
	}

	// RFC 8489 §14.5 MESSAGE-INTEGRITY (24 bytes TLV: 4B header + 20B HMAC-SHA1):
	// Header length MUST temporarily reflect the message length including MESSAGE-INTEGRITY
	// and excluding any trailing FINGERPRINT attribute.
	if len(params.IntegrityKey) > 0 {
		miOffset := len(buf)
		adjustedLen := (miOffset - 20) + 24
		binary.BigEndian.PutUint16(buf[2:4], uint16(adjustedLen))
		mac := hmac.New(sha1.New, params.IntegrityKey)
		_, _ = mac.Write(buf[:miOffset])
		sum := mac.Sum(nil) // 20 bytes
		buf = appendSTUNAttr(buf, STUNAttrMessageIntegrity, sum)
	}

	// RFC 8489 §14.7 FINGERPRINT (8 bytes TLV: 4B header + 4B CRC-32 ^ 0x5354554e):
	if !params.OmitFingerprint {
		fpOffset := len(buf)
		finalAttrLen := (fpOffset - 20) + 8
		binary.BigEndian.PutUint16(buf[2:4], uint16(finalAttrLen))
		fp := crc32.ChecksumIEEE(buf[:fpOffset]) ^ stunFingerprintXOR
		var fpBytes [4]byte
		binary.BigEndian.PutUint32(fpBytes[:], fp)
		buf = appendSTUNAttr(buf, STUNAttrFingerprint, fpBytes[:])
	} else {
		binary.BigEndian.PutUint16(buf[2:4], uint16(len(buf)-20))
	}

	return buf, nil
}

// ParseSTUNMessage decodes and validates an RFC 8489 STUN packet, verifying magic cookie 0x2112A442,
// XOR-MAPPED-ADDRESS (IPv4 & IPv6), HMAC-SHA1 MESSAGE-INTEGRITY (when integrityKey is non-empty),
// and CRC-32 ^ 0x5354554e FINGERPRINT.
func ParseSTUNMessage(pkt []byte, integrityKey []byte) (ParsedSTUNMessage, error) {
	if len(pkt) < 20 {
		return ParsedSTUNMessage{}, ErrInvalidSTUNPacket
	}
	// Top two bits of first byte MUST be 00 per RFC 8489 §5.
	if pkt[0]&0xC0 != 0 {
		return ParsedSTUNMessage{}, ErrInvalidSTUNPacket
	}
	msgType := binary.BigEndian.Uint16(pkt[0:2])
	msgLen := int(binary.BigEndian.Uint16(pkt[2:4]))
	cookie := binary.BigEndian.Uint32(pkt[4:8])
	if cookie != STUNMagicCookie || msgLen%4 != 0 || 20+msgLen > len(pkt) {
		return ParsedSTUNMessage{}, ErrInvalidSTUNPacket
	}

	var out ParsedSTUNMessage
	out.Type = msgType
	copy(out.TransactionID[:], pkt[8:20])

	offset := 20
	end := 20 + msgLen
	for offset+4 <= end {
		aType := binary.BigEndian.Uint16(pkt[offset : offset+2])
		aLen := int(binary.BigEndian.Uint16(pkt[offset+2 : offset+4]))
		valStart := offset + 4
		valEnd := valStart + aLen
		if valEnd > end {
			return ParsedSTUNMessage{}, ErrInvalidSTUNPacket
		}
		val := pkt[valStart:valEnd]

		switch aType {
		case STUNAttrUsername:
			out.Username = string(val)
		case STUNAttrXORMappedAddr:
			if len(val) >= 8 && val[1] == 0x01 {
				xPort := binary.BigEndian.Uint16(val[2:4])
				out.MappedPort = xPort ^ uint16(STUNMagicCookie>>16)
				xIP := binary.BigEndian.Uint32(val[4:8])
				var ip4 [4]byte
				binary.BigEndian.PutUint32(ip4[:], xIP^STUNMagicCookie)
				out.MappedIP = net.IP(ip4[:]).String()
			} else if len(val) >= 20 && val[1] == 0x02 {
				xPort := binary.BigEndian.Uint16(val[2:4])
				out.MappedPort = xPort ^ uint16(STUNMagicCookie>>16)
				var mask [16]byte
				binary.BigEndian.PutUint32(mask[0:4], STUNMagicCookie)
				copy(mask[4:16], out.TransactionID[:])
				ip16 := make([]byte, 16)
				for i := 0; i < 16; i++ {
					ip16[i] = val[4+i] ^ mask[i]
				}
				out.MappedIP = net.IP(ip16).String()
			} else {
				return ParsedSTUNMessage{}, ErrInvalidSTUNPacket
			}
		case STUNAttrPriority:
			if len(val) == 4 {
				out.Priority = binary.BigEndian.Uint32(val)
			}
		case STUNAttrUseCandidate:
			out.UseCandidate = true
		case STUNAttrICEControlling:
			if len(val) == 8 {
				out.ICEControlling = binary.BigEndian.Uint64(val)
				out.HasICEControlling = true
			}
		case STUNAttrICEControlled:
			if len(val) == 8 {
				out.ICEControlled = binary.BigEndian.Uint64(val)
				out.HasICEControlled = true
			}
		case STUNAttrMessageIntegrity:
			if len(val) != 20 {
				return ParsedSTUNMessage{}, ErrInvalidSTUNPacket
			}
			out.IntegrityPresent = true
			if len(integrityKey) > 0 {
				prefix := make([]byte, offset)
				copy(prefix, pkt[:offset])
				binary.BigEndian.PutUint16(prefix[2:4], uint16((offset-20)+24))
				mac := hmac.New(sha1.New, integrityKey)
				_, _ = mac.Write(prefix)
				expectedMAC := mac.Sum(nil)
				out.IntegrityOK = hmac.Equal(val, expectedMAC)
				if !out.IntegrityOK {
					return out, ErrSTUNIntegrityMismatch
				}
			}
		case STUNAttrFingerprint:
			if len(val) != 4 {
				return ParsedSTUNMessage{}, ErrInvalidSTUNPacket
			}
			out.FingerprintPresent = true
			gotFP := binary.BigEndian.Uint32(val)
			wantFP := crc32.ChecksumIEEE(pkt[:offset]) ^ stunFingerprintXOR
			out.FingerprintOK = (gotFP == wantFP)
			if !out.FingerprintOK {
				return out, ErrSTUNFingerprintMismatch
			}
		}

		padded := (aLen + 3) & ^3
		offset = valStart + padded
	}

	if len(integrityKey) > 0 && !out.IntegrityPresent {
		return out, ErrSTUNIntegrityMismatch
	}
	return out, nil
}

// ============================================================================
// 2. RFC 8445 ICE-Lite Candidate Pair Checklist & RFC 7675 Consent Freshness
// ============================================================================

// ChecklistPairState represents an RFC 8445 §6.1.2.6 candidate pair connectivity state.
type ChecklistPairState string

const (
	PairFrozen     ChecklistPairState = "Frozen"
	PairWaiting    ChecklistPairState = "Waiting"
	PairInProgress ChecklistPairState = "In-Progress"
	PairSucceeded  ChecklistPairState = "Succeeded"
	PairFailed     ChecklistPairState = "Failed"
)

// ChecklistPair extends CandidatePair with RFC 8445 checklist execution state.
type ChecklistPair struct {
	Local        Candidate          `json:"local"`
	Remote       Candidate          `json:"remote"`
	PairPriority uint64             `json:"pair_priority"`
	State        ChecklistPairState `json:"state"`
	Nominated    bool               `json:"nominated"`
	LastCheckAt  time.Time          `json:"last_check_at"`
}

// ConsentFreshnessTracker enforces RFC 7675 WebRTC STUN consent freshness (~5s +/-20% probes, 30s expiry).
type ConsentFreshnessTracker struct {
	mu              sync.Mutex
	baseInterval    time.Duration
	maxConsentAge   time.Duration
	lastConsentTime time.Time
	pendingProbes   map[[12]byte]time.Time
	revoked         bool
}

// NewConsentFreshnessTracker constructs an RFC 7675 consent tracker (defaults: 5s interval, 30s timeout).
func NewConsentFreshnessTracker(baseInterval, maxConsentAge time.Duration) *ConsentFreshnessTracker {
	if baseInterval <= 0 {
		baseInterval = 5 * time.Second
	}
	if maxConsentAge <= 0 {
		maxConsentAge = 30 * time.Second
	}
	return &ConsentFreshnessTracker{
		baseInterval:  baseInterval,
		maxConsentAge: maxConsentAge,
		pendingProbes: make(map[[12]byte]time.Time),
	}
}

// NextProbeDelay maps unitSample in [0.0, 1.0] into [0.8*baseInterval, 1.2*baseInterval] per RFC 7675 §4.1.
func (c *ConsentFreshnessTracker) NextProbeDelay(unitSample float64) time.Duration {
	if unitSample < 0 {
		unitSample = 0
	} else if unitSample > 1 {
		unitSample = 1
	}
	factor := 0.8 + 0.4*unitSample
	return time.Duration(float64(c.baseInterval) * factor)
}

// RecordProbeSent registers an outbound STUN Binding Request transaction ID for consent verification.
func (c *ConsentFreshnessTracker) RecordProbeSent(txID [12]byte, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.pendingProbes[txID] = now
}

// RecordAuthenticatedCheck refreshes peer consent at now (upon valid outbound response or inbound ICE-Lite check).
func (c *ConsentFreshnessTracker) RecordAuthenticatedCheck(txID [12]byte, isResponse bool, now time.Time) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.revoked {
		return false
	}
	if isResponse {
		if _, ok := c.pendingProbes[txID]; !ok {
			return false
		}
		delete(c.pendingProbes, txID)
	}
	c.lastConsentTime = now
	return true
}

// Revoke immediately revokes consent (e.g., on TCP RST, ICMP unreachable, or DTLS close_alert per RFC 7675 §5.2).
func (c *ConsentFreshnessTracker) Revoke() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.revoked = true
}

// HasConsent reports whether fresh authenticated consent is active at now.
func (c *ConsentFreshnessTracker) HasConsent(now time.Time) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.revoked || c.lastConsentTime.IsZero() {
		return false
	}
	return now.Sub(c.lastConsentTime) <= c.maxConsentAge
}

// ICELiteAgent implements an RFC 8445 ICE-Lite controlled endpoint with candidate-pair checklist
// tracking and RFC 7675 consent freshness enforcement.
type ICELiteAgent struct {
	mu          sync.Mutex
	localUfrag  string
	localPwd    string
	tieBreaker  uint64
	localCands  []Candidate
	pairs       []ChecklistPair
	consent     *ConsentFreshnessTracker
}

// NewICELiteAgent constructs an RFC 8445 ICE-Lite agent (always CONTROLLED role).
func NewICELiteAgent(localUfrag, localPwd string, localCandidates []Candidate, consent *ConsentFreshnessTracker) *ICELiteAgent {
	if consent == nil {
		consent = NewConsentFreshnessTracker(5*time.Second, 30*time.Second)
	}
	return &ICELiteAgent{
		localUfrag: localUfrag,
		localPwd:   localPwd,
		tieBreaker: 0x0102030405060708,
		localCands: append([]Candidate(nil), localCandidates...),
		consent:    consent,
	}
}

// PopulateChecklist pairs local candidates with remote candidates in Waiting state ordered by RFC 8445 pair priority.
func (a *ICELiteAgent) PopulateChecklist(remoteCandidates []Candidate) []ChecklistPair {
	a.mu.Lock()
	defer a.mu.Unlock()

	// ICE-Lite is always Controlled, so remote is Controlling!
	base := FormCandidatePairs(a.localCands, remoteCandidates, false)
	a.pairs = make([]ChecklistPair, len(base))
	for i, bp := range base {
		a.pairs[i] = ChecklistPair{
			Local:        bp.Local,
			Remote:       bp.Remote,
			PairPriority: bp.PairPriority,
			State:        PairWaiting,
		}
	}
	return append([]ChecklistPair(nil), a.pairs...)
}

// HandleConnectivityCheck validates an incoming RFC 8489 STUN Binding Request, updates the ICE-Lite
// checklist (synthesizing a prflx pair if the source IP:port was previously unseen), refreshes RFC 7675
// consent, and returns a signed STUN Binding Success Response with XOR-MAPPED-ADDRESS.
func (a *ICELiteAgent) HandleConnectivityCheck(rawPkt []byte, remoteIP string, remotePort uint16, now time.Time) ([]byte, ChecklistPair, error) {
	parsed, err := ParseSTUNMessage(rawPkt, []byte(a.localPwd))
	if err != nil {
		return nil, ChecklistPair{}, err
	}
	if parsed.Type != STUNBindingRequest {
		return nil, ChecklistPair{}, ErrInvalidSTUNPacket
	}
	// RFC 8445 §7.3: USERNAME MUST begin with localUfrag + ":"
	if !strings.HasPrefix(parsed.Username, a.localUfrag+":") {
		return nil, ChecklistPair{}, ErrSTUNIntegrityMismatch
	}

	a.consent.RecordAuthenticatedCheck(parsed.TransactionID, false, now)

	a.mu.Lock()
	matchIdx := -1
	for i := range a.pairs {
		if a.pairs[i].Remote.Address == remoteIP && a.pairs[i].Remote.Port == int(remotePort) {
			matchIdx = i
			break
		}
	}
	if matchIdx == -1 {
		// Synthesize Peer-Reflexive (prflx) candidate pair per RFC 8445 §7.3.1.3!
		var localCand Candidate
		if len(a.localCands) > 0 {
			localCand = a.localCands[0]
		} else {
			localCand = Candidate{
				Foundation: "lite-host",
				Component:  1,
				Protocol:   "udp",
				Priority:   ComputeCandidatePriority(CandidateHost, 65535, 1),
				Address:    "127.0.0.1",
				Port:       0,
				Type:       CandidateHost,
			}
		}
		remPrio := parsed.Priority
		if remPrio == 0 {
			remPrio = (110 << 24) | (65535 << 8) | 255
		}
		prflx := Candidate{
			Foundation: "prflx-1",
			Component:  1,
			Protocol:   "udp",
			Priority:   remPrio,
			Address:    remoteIP,
			Port:       int(remotePort),
			Type:       CandidatePrflx,
		}
		a.pairs = append(a.pairs, ChecklistPair{
			Local:        localCand,
			Remote:       prflx,
			PairPriority: ComputePairPriority(prflx.Priority, localCand.Priority),
			State:        PairInProgress,
		})
		matchIdx = len(a.pairs) - 1
	}

	a.pairs[matchIdx].State = PairSucceeded
	a.pairs[matchIdx].LastCheckAt = now
	if parsed.UseCandidate {
		for i := range a.pairs {
			a.pairs[i].Nominated = (i == matchIdx)
		}
	}
	updatedPair := a.pairs[matchIdx]
	a.mu.Unlock()

	resp, err := EncodeSTUNBinding(STUNBindingParams{
		MessageType:    STUNBindingSuccess,
		TransactionID:  parsed.TransactionID,
		MappedIP:       remoteIP,
		MappedPort:     remotePort,
		IntegrityKey:   []byte(a.localPwd),
	})
	if err != nil {
		return nil, ChecklistPair{}, err
	}
	return resp, updatedPair, nil
}

// NominatedPair returns the active nominated Succeeded pair, if one has been selected.
func (a *ICELiteAgent) NominatedPair() (ChecklistPair, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, p := range a.pairs {
		if p.Nominated && p.State == PairSucceeded {
			return p, true
		}
	}
	return ChecklistPair{}, false
}

// HasConsent reports whether the ICE-Lite agent currently holds valid RFC 7675 consent.
func (a *ICELiteAgent) HasConsent(now time.Time) bool {
	return a.consent.HasConsent(now)
}

// ============================================================================
// 3. RFC 8832 DCEP Codec & Live Loopback UDP Ordered/Partial-Reliable DataChannel
// ============================================================================

const (
	// DCEPMessageAck is RFC 8832 §5.2 DATA_CHANNEL_ACK (0x02).
	DCEPMessageAck byte = 0x02
	// DCEPMessageOpen is RFC 8832 §5.1 DATA_CHANNEL_OPEN (0x03).
	DCEPMessageOpen byte = 0x03

	// RFC 8832 §5.1 Channel Types:
	DCEPChannelReliable                       byte = 0x00
	DCEPChannelReliableUnordered              byte = 0x80
	DCEPChannelPartialReliableRexmit          byte = 0x01
	DCEPChannelPartialReliableRexmitUnordered byte = 0x81
	DCEPChannelPartialReliableTimed           byte = 0x02
	DCEPChannelPartialReliableTimedUnordered  byte = 0x82

	// WebRTC DataChannel SCTP Payload Protocol Identifiers (RFC 8831 / RFC 8832):
	PPIDDCEP        uint32 = 50
	PPIDString      uint32 = 51
	PPIDBinary      uint32 = 53
	PPIDStringEmpty uint32 = 56
	PPIDBinaryEmpty uint32 = 57
)

// DCEPOpenMessage represents an RFC 8832 §5.1 DATA_CHANNEL_OPEN message.
type DCEPOpenMessage struct {
	ChannelType          byte   `json:"channel_type"`
	Priority             uint16 `json:"priority"`
	ReliabilityParameter uint32 `json:"reliability_parameter"`
	Label                string `json:"label"`
	Protocol             string `json:"protocol"`
}

// IsOrdered reports whether ChannelType enforces in-order stream delivery (bit 0x80 clear).
func (m DCEPOpenMessage) IsOrdered() bool {
	return m.ChannelType&0x80 == 0
}

// EncodeDCEPOpen encodes an RFC 8832 §5.1 DATA_CHANNEL_OPEN message.
func EncodeDCEPOpen(msg DCEPOpenMessage) ([]byte, error) {
	if len(msg.Label) > 65535 || len(msg.Protocol) > 65535 {
		return nil, ErrInvalidDCEPPacket
	}
	prio := msg.Priority
	if prio == 0 {
		prio = 256
	}
	buf := make([]byte, 12+len(msg.Label)+len(msg.Protocol))
	buf[0] = DCEPMessageOpen
	buf[1] = msg.ChannelType
	binary.BigEndian.PutUint16(buf[2:4], prio)
	binary.BigEndian.PutUint32(buf[4:8], msg.ReliabilityParameter)
	binary.BigEndian.PutUint16(buf[8:10], uint16(len(msg.Label)))
	binary.BigEndian.PutUint16(buf[10:12], uint16(len(msg.Protocol)))
	copy(buf[12:12+len(msg.Label)], msg.Label)
	copy(buf[12+len(msg.Label):], msg.Protocol)
	return buf, nil
}

// EncodeDCEPAck encodes an RFC 8832 §5.2 1-byte DATA_CHANNEL_ACK (0x02) message.
func EncodeDCEPAck() []byte {
	return []byte{DCEPMessageAck}
}

// DecodeDCEPMessage parses an RFC 8832 DATA_CHANNEL_OPEN (0x03) or DATA_CHANNEL_ACK (0x02) message.
func DecodeDCEPMessage(raw []byte) (msgType byte, open DCEPOpenMessage, err error) {
	if len(raw) == 0 {
		return 0, DCEPOpenMessage{}, ErrInvalidDCEPPacket
	}
	switch raw[0] {
	case DCEPMessageAck:
		return DCEPMessageAck, DCEPOpenMessage{}, nil
	case DCEPMessageOpen:
		if len(raw) < 12 {
			return 0, DCEPOpenMessage{}, ErrInvalidDCEPPacket
		}
		labelLen := int(binary.BigEndian.Uint16(raw[8:10]))
		protoLen := int(binary.BigEndian.Uint16(raw[10:12]))
		if 12+labelLen+protoLen > len(raw) {
			return 0, DCEPOpenMessage{}, ErrInvalidDCEPPacket
		}
		return DCEPMessageOpen, DCEPOpenMessage{
			ChannelType:          raw[1],
			Priority:             binary.BigEndian.Uint16(raw[2:4]),
			ReliabilityParameter: binary.BigEndian.Uint32(raw[4:8]),
			Label:                string(raw[12 : 12+labelLen]),
			Protocol:             string(raw[12+labelLen : 12+labelLen+protoLen]),
		}, nil
	default:
		return 0, DCEPOpenMessage{}, ErrInvalidDCEPPacket
	}
}

// Transport chunk wire types multiplexed alongside STUN over UDP ("RGD2" magic, first byte 'R' = 0x52 != 0x00..0x03):
const (
	dcChunkData       byte = 0x01
	dcChunkSACK       byte = 0x02
	dcChunkForwardSSN byte = 0x03
)

type dcWireChunk struct {
	chunkType byte
	flags     byte // bit 0 = unordered
	streamID  uint16
	ssn       uint16
	tsn       uint32
	ppid      uint32
	payload   []byte
}

func encodeDCWireChunk(c dcWireChunk) []byte {
	// 4B "RGD2" + 1B type + 1B flags + 2B streamID + 2B ssn + 4B tsn + 4B ppid + 4B payloadLen + payload + 4B CRC32
	buf := make([]byte, 22+len(c.payload)+4)
	copy(buf[0:4], "RGD2")
	buf[4] = c.chunkType
	buf[5] = c.flags
	binary.BigEndian.PutUint16(buf[6:8], c.streamID)
	binary.BigEndian.PutUint16(buf[8:10], c.ssn)
	binary.BigEndian.PutUint32(buf[10:14], c.tsn)
	binary.BigEndian.PutUint32(buf[14:18], c.ppid)
	binary.BigEndian.PutUint32(buf[18:22], uint32(len(c.payload)))
	copy(buf[22:22+len(c.payload)], c.payload)
	crc := crc32.ChecksumIEEE(buf[:22+len(c.payload)])
	binary.BigEndian.PutUint32(buf[22+len(c.payload):], crc)
	return buf
}

func decodeDCWireChunk(raw []byte) (dcWireChunk, error) {
	if len(raw) < 26 || string(raw[0:4]) != "RGD2" {
		return dcWireChunk{}, ErrInvalidFrame
	}
	pLen := int(binary.BigEndian.Uint32(raw[18:22]))
	if 22+pLen+4 != len(raw) {
		return dcWireChunk{}, ErrInvalidFrame
	}
	gotCRC := binary.BigEndian.Uint32(raw[22+pLen:])
	if crc32.ChecksumIEEE(raw[:22+pLen]) != gotCRC {
		return dcWireChunk{}, ErrInvalidFrame
	}
	payload := make([]byte, pLen)
	copy(payload, raw[22:22+pLen])
	return dcWireChunk{
		chunkType: raw[4],
		flags:     raw[5],
		streamID:  binary.BigEndian.Uint16(raw[6:8]),
		ssn:       binary.BigEndian.Uint16(raw[8:10]),
		tsn:       binary.BigEndian.Uint32(raw[10:14]),
		ppid:      binary.BigEndian.Uint32(raw[14:18]),
		payload:   payload,
	}, nil
}

// DataChannelMessage represents a delivered user message on an established WebRTC DataChannel.
type DataChannelMessage struct {
	StreamID uint16 `json:"stream_id"`
	SSN      uint16 `json:"ssn"`
	PPID     uint32 `json:"ppid"`
	IsString bool   `json:"is_string"`
	Data     []byte `json:"data"`
}

type streamState struct {
	cfg           DCEPOpenMessage
	opened        bool
	ackCh         chan struct{}
	nextSendSSN   uint16
	nextRecvSSN   uint16
	reorderBuffer map[uint16]dcWireChunk
	seenTSNs      map[uint32]bool
}

// UDPDataChannelEndpoint multiplexes RFC 8489 STUN / ICE-Lite + RFC 7675 Consent Freshness +
// RFC 8832 DCEP + Ordered/Partial-Reliable DataChannel framing over a live UDP socket (e.g. 127.0.0.1:0).
type UDPDataChannelEndpoint struct {
	conn       *net.UDPConn
	iceLite    *ICELiteAgent
	consent    *ConsentFreshnessTracker
	rto        time.Duration

	mu          sync.Mutex
	remoteAddr  *net.UDPAddr
	nextTSN     uint32
	streams     map[uint16]*streamState
	sackWaiters map[uint32]chan struct{}
	stunWaiters map[[12]byte]chan ParsedSTUNMessage
	stunRemotePwd map[[12]byte]string
	dropFilter  func(tsn uint32, attempt int) bool

	recvCh chan DataChannelMessage
	closed atomic.Bool
	wg     sync.WaitGroup
}

// NewUDPDataChannelEndpoint binds a live UDP socket on bindAddr (e.g. "127.0.0.1:0") and starts
// background RFC 7983 STUN + DataChannel demultiplexing.
func NewUDPDataChannelEndpoint(bindAddr string, localUfrag, localPwd string, rto time.Duration) (*UDPDataChannelEndpoint, error) {
	if bindAddr == "" {
		bindAddr = "127.0.0.1:0"
	}
	if rto <= 0 {
		rto = 12 * time.Millisecond
	}
	udpAddr, err := net.ResolveUDPAddr("udp4", bindAddr)
	if err != nil {
		return nil, err
	}
	conn, err := net.ListenUDP("udp4", udpAddr)
	if err != nil {
		return nil, err
	}
	localUDP := conn.LocalAddr().(*net.UDPAddr)
	hostCand := Candidate{
		Foundation: "host-1",
		Component:  1,
		Protocol:   "udp",
		Priority:   ComputeCandidatePriority(CandidateHost, 65535, 1),
		Address:    localUDP.IP.String(),
		Port:       localUDP.Port,
		Type:       CandidateHost,
	}
	consent := NewConsentFreshnessTracker(5*time.Second, 30*time.Second)
	ice := NewICELiteAgent(localUfrag, localPwd, []Candidate{hostCand}, consent)

	ep := &UDPDataChannelEndpoint{
		conn:          conn,
		iceLite:       ice,
		consent:       consent,
		rto:           rto,
		streams:       make(map[uint16]*streamState),
		sackWaiters:   make(map[uint32]chan struct{}),
		stunWaiters:   make(map[[12]byte]chan ParsedSTUNMessage),
		stunRemotePwd: make(map[[12]byte]string),
		recvCh:        make(chan DataChannelMessage, 256),
	}
	ep.wg.Add(1)
	go ep.readLoop()
	return ep, nil
}

// LocalAddr returns the bound UDP socket address (with OS-assigned port when bound to :0).
func (e *UDPDataChannelEndpoint) LocalAddr() *net.UDPAddr {
	return e.conn.LocalAddr().(*net.UDPAddr)
}

// ICELite returns the endpoint's underlying RFC 8445 ICE-Lite agent.
func (e *UDPDataChannelEndpoint) ICELite() *ICELiteAgent {
	return e.iceLite
}

// ConsentTracker returns the endpoint's RFC 7675 consent freshness tracker.
func (e *UDPDataChannelEndpoint) ConsentTracker() *ConsentFreshnessTracker {
	return e.consent
}

// Messages returns the receive channel of ordered/partial-reliable DataChannel user messages.
func (e *UDPDataChannelEndpoint) Messages() <-chan DataChannelMessage {
	return e.recvCh
}

// SetOutboundDropFilter installs an optional deterministic loss-injection predicate for testing
// reliable retransmission vs. partial-reliable maxRetransmits / maxPacketLifeTime abandonment.
func (e *UDPDataChannelEndpoint) SetOutboundDropFilter(fn func(tsn uint32, attempt int) bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.dropFilter = fn
}

// ConnectICE performs an authenticated RFC 8489 STUN Binding connectivity check & USE-CANDIDATE
// nomination over live UDP against remoteAddr, refreshing RFC 7675 consent on both peers.
func (e *UDPDataChannelEndpoint) ConnectICE(ctx context.Context, remoteAddr *net.UDPAddr, remoteUfrag, remotePwd string) (ParsedSTUNMessage, error) {
	var txID [12]byte
	e.mu.Lock()
	e.nextTSN++
	seq := e.nextTSN
	e.remoteAddr = remoteAddr
	waitCh := make(chan ParsedSTUNMessage, 1)
	binary.BigEndian.PutUint32(txID[0:4], 0xA55A0001)
	binary.BigEndian.PutUint64(txID[4:12], uint64(time.Now().UnixNano())^uint64(seq))
	e.stunWaiters[txID] = waitCh
	e.stunRemotePwd[txID] = remotePwd
	localUfrag := e.iceLite.localUfrag
	e.mu.Unlock()

	defer func() {
		e.mu.Lock()
		delete(e.stunWaiters, txID)
		delete(e.stunRemotePwd, txID)
		e.mu.Unlock()
	}()

	reqBytes, err := EncodeSTUNBinding(STUNBindingParams{
		MessageType:       STUNBindingRequest,
		TransactionID:     txID,
		Username:          remoteUfrag + ":" + localUfrag,
		Priority:          ComputeCandidatePriority(CandidateHost, 65535, 1),
		UseCandidate:      true,
		HasICEControlling: true,
		ICEControlling:    0x9988776655443322,
		IntegrityKey:      []byte(remotePwd),
	})
	if err != nil {
		return ParsedSTUNMessage{}, err
	}

	e.consent.RecordProbeSent(txID, time.Now())
	if _, err := e.conn.WriteToUDP(reqBytes, remoteAddr); err != nil {
		return ParsedSTUNMessage{}, err
	}

	select {
	case resp := <-waitCh:
		return resp, nil
	case <-ctx.Done():
		return ParsedSTUNMessage{}, ctx.Err()
	}
}

func (e *UDPDataChannelEndpoint) getOrCreateStreamLocked(streamID uint16) *streamState {
	st, ok := e.streams[streamID]
	if !ok {
		st = &streamState{
			cfg:           DCEPOpenMessage{ChannelType: DCEPChannelReliable, Priority: 256},
			ackCh:         make(chan struct{}, 1),
			reorderBuffer: make(map[uint16]dcWireChunk),
			seenTSNs:      make(map[uint32]bool),
		}
		e.streams[streamID] = st
	}
	return st
}

// OpenChannel negotiates an RFC 8832 DataChannel on streamID by sending DATA_CHANNEL_OPEN (0x03)
// and awaiting DATA_CHANNEL_ACK (0x02) over live UDP.
func (e *UDPDataChannelEndpoint) OpenChannel(ctx context.Context, streamID uint16, cfg DCEPOpenMessage) error {
	openPayload, err := EncodeDCEPOpen(cfg)
	if err != nil {
		return err
	}
	e.mu.Lock()
	st := e.getOrCreateStreamLocked(streamID)
	st.cfg = cfg
	ackCh := st.ackCh
	e.mu.Unlock()

	if err := e.sendChunkWithPolicy(ctx, streamID, PPIDDCEP, true, DCEPChannelReliable, 0, openPayload); err != nil {
		return err
	}
	select {
	case <-ackCh:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Send transmits a string or binary user message on streamID obeying RFC 7675 consent and the
// stream's RFC 8832 ordered / unordered and reliable / partial-reliable (maxRetransmits / maxPacketLifeTime) policy.
func (e *UDPDataChannelEndpoint) Send(ctx context.Context, streamID uint16, isString bool, payload []byte) (delivered bool, err error) {
	if !e.consent.HasConsent(time.Now()) {
		return false, ErrConsentExpired
	}
	e.mu.Lock()
	st := e.getOrCreateStreamLocked(streamID)
	cfg := st.cfg
	e.mu.Unlock()

	var ppid uint32
	switch {
	case isString && len(payload) == 0:
		ppid = PPIDStringEmpty
	case isString:
		ppid = PPIDString
	case len(payload) == 0:
		ppid = PPIDBinaryEmpty
	default:
		ppid = PPIDBinary
	}

	err = e.sendChunkWithPolicy(ctx, streamID, ppid, cfg.IsOrdered(), cfg.ChannelType, cfg.ReliabilityParameter, payload)
	if errors.Is(err, errAbandonedPartialReliable) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

var errAbandonedPartialReliable = errors.New("webrtc: partial-reliable packet abandoned")

func (e *UDPDataChannelEndpoint) sendChunkWithPolicy(
	ctx context.Context,
	streamID uint16,
	ppid uint32,
	ordered bool,
	chanType byte,
	relParam uint32,
	payload []byte,
) error {
	e.mu.Lock()
	if e.remoteAddr == nil {
		e.mu.Unlock()
		return errors.New("webrtc: remote UDP address not connected")
	}
	remAddr := e.remoteAddr
	st := e.getOrCreateStreamLocked(streamID)
	var ssn uint16
	var flags byte
	if ordered && ppid != PPIDDCEP {
		ssn = st.nextSendSSN
		st.nextSendSSN++
	} else {
		flags = 0x01 // unordered delivery
	}
	e.nextTSN++
	tsn := e.nextTSN
	sackCh := make(chan struct{}, 1)
	e.sackWaiters[tsn] = sackCh
	dropFn := e.dropFilter
	e.mu.Unlock()

	defer func() {
		e.mu.Lock()
		delete(e.sackWaiters, tsn)
		e.mu.Unlock()
	}()

	wire := encodeDCWireChunk(dcWireChunk{
		chunkType: dcChunkData,
		flags:     flags,
		streamID:  streamID,
		ssn:       ssn,
		tsn:       tsn,
		ppid:      ppid,
		payload:   payload,
	})

	baseType := chanType & 0x7F
	enqueuedAt := time.Now()

	for attempt := 0; ; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		// Partial-Reliable Timed (0x02 / 0x82): check maxPacketLifeTime (ms) before retransmission!
		if attempt > 0 && baseType == DCEPChannelPartialReliableTimed {
			if time.Since(enqueuedAt) >= time.Duration(relParam)*time.Millisecond {
				e.sendForwardSSN(remAddr, streamID, ssn, ordered)
				return errAbandonedPartialReliable
			}
		}
		// Partial-Reliable Rexmit (0x01 / 0x81): check maxRetransmits budget!
		if attempt > 0 && baseType == DCEPChannelPartialReliableRexmit {
			if uint32(attempt) > relParam {
				e.sendForwardSSN(remAddr, streamID, ssn, ordered)
				return errAbandonedPartialReliable
			}
		}

		dropped := dropFn != nil && dropFn(tsn, attempt)
		if !dropped {
			if _, err := e.conn.WriteToUDP(wire, remAddr); err != nil {
				return err
			}
		}

		timer := time.NewTimer(e.rto)
		select {
		case <-sackCh:
			timer.Stop()
			return nil
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

func (e *UDPDataChannelEndpoint) sendForwardSSN(remAddr *net.UDPAddr, streamID, abandonedSSN uint16, ordered bool) {
	if !ordered {
		return
	}
	fwd := encodeDCWireChunk(dcWireChunk{
		chunkType: dcChunkForwardSSN,
		streamID:  streamID,
		ssn:       abandonedSSN + 1, // advance receiver's expected nextRecvSSN to abandonedSSN + 1
	})
	_, _ = e.conn.WriteToUDP(fwd, remAddr)
}

func (e *UDPDataChannelEndpoint) readLoop() {
	defer e.wg.Done()
	buf := make([]byte, 65535)
	for {
		n, srcAddr, err := e.conn.ReadFromUDP(buf)
		if err != nil {
			if e.closed.Load() {
				return
			}
			continue
		}
		if n == 0 {
			continue
		}
		pkt := make([]byte, n)
		copy(pkt, buf[:n])

		// RFC 7983 demultiplexing: STUN packets have leading byte in 0..3.
		if pkt[0] <= 3 {
			e.handleIncomingSTUN(pkt, srcAddr)
			continue
		}
		e.handleIncomingChunk(pkt, srcAddr)
	}
}

func (e *UDPDataChannelEndpoint) handleIncomingSTUN(pkt []byte, srcAddr *net.UDPAddr) {
	if len(pkt) < 20 {
		return
	}
	msgType := binary.BigEndian.Uint16(pkt[0:2])
	now := time.Now()
	if msgType == STUNBindingRequest {
		respBytes, _, err := e.iceLite.HandleConnectivityCheck(pkt, srcAddr.IP.String(), uint16(srcAddr.Port), now)
		if err == nil {
			e.mu.Lock()
			if e.remoteAddr == nil {
				e.remoteAddr = srcAddr
			}
			e.mu.Unlock()
			_, _ = e.conn.WriteToUDP(respBytes, srcAddr)
		}
		return
	}
	if msgType == STUNBindingSuccess {
		var txID [12]byte
		copy(txID[:], pkt[8:20])
		e.mu.Lock()
		waitCh := e.stunWaiters[txID]
		pwd := e.stunRemotePwd[txID]
		e.mu.Unlock()
		if waitCh != nil {
			parsed, err := ParseSTUNMessage(pkt, []byte(pwd))
			if err == nil {
				e.consent.RecordAuthenticatedCheck(txID, true, now)
				select {
				case waitCh <- parsed:
				default:
				}
			}
		}
	}
}

func (e *UDPDataChannelEndpoint) handleIncomingChunk(pkt []byte, srcAddr *net.UDPAddr) {
	chunk, err := decodeDCWireChunk(pkt)
	if err != nil {
		return
	}

	switch chunk.chunkType {
	case dcChunkSACK:
		e.mu.Lock()
		ch := e.sackWaiters[chunk.tsn]
		e.mu.Unlock()
		if ch != nil {
			select {
			case ch <- struct{}{}:
			default:
			}
		}

	case dcChunkForwardSSN:
		e.mu.Lock()
		st := e.getOrCreateStreamLocked(chunk.streamID)
		if chunk.ssn > st.nextRecvSSN {
			// Purge any stale buffered entries < chunk.ssn and advance expected SSN!
			for s := st.nextRecvSSN; s < chunk.ssn; s++ {
				delete(st.reorderBuffer, s)
			}
			st.nextRecvSSN = chunk.ssn
		}
		ready := drainOrderedLocked(st)
		e.mu.Unlock()
		for _, msg := range ready {
			e.recvCh <- msg
		}

	case dcChunkData:
		// Acknowledge receipt immediately via SACK(tsn)
		sack := encodeDCWireChunk(dcWireChunk{
			chunkType: dcChunkSACK,
			streamID:  chunk.streamID,
			tsn:       chunk.tsn,
		})
		_, _ = e.conn.WriteToUDP(sack, srcAddr)

		// Handle RFC 8832 DCEP control messages (PPID = 50)
		if chunk.ppid == PPIDDCEP {
			mType, openMsg, err := DecodeDCEPMessage(chunk.payload)
			if err != nil {
				return
			}
			e.mu.Lock()
			st := e.getOrCreateStreamLocked(chunk.streamID)
			alreadySeen := st.seenTSNs[chunk.tsn]
			st.seenTSNs[chunk.tsn] = true
			if e.remoteAddr == nil {
				e.remoteAddr = srcAddr
			}
			if mType == DCEPMessageOpen {
				st.cfg = openMsg
				st.opened = true
				e.mu.Unlock()
				if !alreadySeen && !e.closed.Load() {
					e.wg.Add(1)
					go func(sid uint16) {
						defer e.wg.Done()
						ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
						defer cancel()
						_ = e.sendChunkWithPolicy(ctx, sid, PPIDDCEP, true, DCEPChannelReliable, 0, EncodeDCEPAck())
					}(chunk.streamID)
				}
				return
			}
			if mType == DCEPMessageAck {
				st.opened = true
				ackCh := st.ackCh
				e.mu.Unlock()
				select {
				case ackCh <- struct{}{}:
				default:
				}
				return
			}
			e.mu.Unlock()
			return
		}

		// User message delivery (deduplicated by TSN; ordered by SSN unless unordered flag set)
		e.mu.Lock()
		st := e.getOrCreateStreamLocked(chunk.streamID)
		if st.seenTSNs[chunk.tsn] {
			e.mu.Unlock()
			return
		}
		st.seenTSNs[chunk.tsn] = true

		var ready []DataChannelMessage
		if chunk.flags&0x01 != 0 {
			// Unordered immediate delivery
			ready = append(ready, chunkToUserMsg(chunk))
		} else {
			if chunk.ssn >= st.nextRecvSSN {
				st.reorderBuffer[chunk.ssn] = chunk
				ready = drainOrderedLocked(st)
			}
		}
		e.mu.Unlock()

		for _, msg := range ready {
			e.recvCh <- msg
		}
	}
}

func chunkToUserMsg(c dcWireChunk) DataChannelMessage {
	data := c.payload
	if c.ppid == PPIDStringEmpty || c.ppid == PPIDBinaryEmpty {
		data = []byte{}
	}
	return DataChannelMessage{
		StreamID: c.streamID,
		SSN:      c.ssn,
		PPID:     c.ppid,
		IsString: c.ppid == PPIDString || c.ppid == PPIDStringEmpty,
		Data:     data,
	}
}

func drainOrderedLocked(st *streamState) []DataChannelMessage {
	var out []DataChannelMessage
	for {
		c, ok := st.reorderBuffer[st.nextRecvSSN]
		if !ok {
			break
		}
		delete(st.reorderBuffer, st.nextRecvSSN)
		st.nextRecvSSN++
		out = append(out, chunkToUserMsg(c))
	}
	return out
}

// Close shuts down the UDP socket and waits for the demux reader goroutine to exit cleanly.
func (e *UDPDataChannelEndpoint) Close() error {
	if !e.closed.CompareAndSwap(false, true) {
		return nil
	}
	err := e.conn.Close()
	e.wg.Wait()
	return err
}
