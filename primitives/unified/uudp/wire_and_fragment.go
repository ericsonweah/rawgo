// Package rawudp provides a production-grade, zero-third-party-dependency UDP server
// and client system with deterministic datagram routing, composable middleware,
// correlated request-response exchanges, application-level fragmentation and reassembly,
// stateless source-address cookie verification, anti-amplification protection,
// AEAD/HMAC packet authentication, and operational observability.
package uudp

import (
	"bytes"
	"compress/flate"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"sync"
	"time"
)

// MTU and datagram payload sizing constants.
const (
	// MaxSafeInternetUDPSize is the conservative internet-wide UDP payload ceiling
	// (inspired by QUIC RFC 9000) that avoids IPv4/IPv6 path MTU fragmentation.
	MaxSafeInternetUDPSize = 1200

	// MaxIPv6SafeUDPSize is the standard 1500-byte Ethernet MTU minus 40-byte IPv6 header and 8-byte UDP header.
	MaxIPv6SafeUDPSize = 1452

	// MaxIPv4SafeUDPSize is the standard 1500-byte Ethernet MTU minus 20-byte IPv4 header and 8-byte UDP header.
	MaxIPv4SafeUDPSize = 1472

	// DefaultMaxPacketBytes is the default maximum UDP datagram size accepted by Server and Client.
	DefaultMaxPacketBytes = 4096

	// MaxUDPPayloadSize is the theoretical IPv4 UDP datagram payload limit (65535 - 20 - 8).
	MaxUDPPayloadSize = 65507
)

// Wire protocol magic and version constants for structured Envelope v1 datagrams.
const (
	EnvelopeMagic0      byte   = 'R'
	EnvelopeMagic1      byte   = 'U'
	EnvelopeVersion1    byte   = 1
	EnvelopeHeaderBytes int    = 28
	MaxRouteKeyBytes    int    = 255
	MaxMetadataCount    int    = 64
	MaxMetadataKeyBytes int    = 128
	MaxMetadataValBytes int    = 2048
)

// Envelope bitflags.
const (
	FlagCompressed     uint16 = 1 << 0
	FlagAckRequired    uint16 = 1 << 1
	FlagAuthenticated  uint16 = 1 << 2
	FlagEncrypted      uint16 = 1 << 3
	FlagCookieVerified uint16 = 1 << 4
	FlagIdempotent     uint16 = 1 << 5
)

// MsgType identifies the semantic type of a structured UDP Envelope.
type MsgType uint8

const (
	MsgDatagram MsgType = 1  // Unacknowledged one-way datagram
	MsgRequest  MsgType = 2  // Correlated request expecting MsgResponse or MsgError
	MsgResponse MsgType = 3  // Correlated response to MsgRequest
	MsgError    MsgType = 4  // Correlated error response
	MsgAck      MsgType = 5  // Explicit receipt acknowledgement for FlagAckRequired
	MsgPing     MsgType = 6  // Liveness/RTT probe request
	MsgPong     MsgType = 7  // Liveness/RTT probe reply
	MsgFragment MsgType = 8  // Fragment of a multi-datagram Envelope
	MsgCancel   MsgType = 9  // Cooperative cancellation of an in-flight RequestID
)

// String returns the human-readable name of MsgType.
func (m MsgType) String() string {
	switch m {
	case MsgDatagram:
		return "DATAGRAM"
	case MsgRequest:
		return "REQUEST"
	case MsgResponse:
		return "RESPONSE"
	case MsgError:
		return "ERROR"
	case MsgAck:
		return "ACK"
	case MsgPing:
		return "PING"
	case MsgPong:
		return "PONG"
	case MsgFragment:
		return "FRAGMENT"
	case MsgCancel:
		return "CANCEL"
	default:
		return fmt.Sprintf("UNKNOWN(%d)", uint8(m))
	}
}

// Standard protocol status/error codes.
const (
	StatusOK                  uint16 = 200
	ErrCodeBadRequest         uint16 = 400
	ErrCodeUnauthorized       uint16 = 401
	ErrCodeCookieRequired     uint16 = 402
	ErrCodeForbidden          uint16 = 403
	ErrCodeNotFound           uint16 = 404
	ErrCodeTimeout            uint16 = 408
	ErrCodeConflict           uint16 = 409
	ErrCodePayloadTooLarge    uint16 = 413
	ErrCodeRateLimited        uint16 = 429
	ErrCodeInternal           uint16 = 500
	ErrCodeServerOverloaded   uint16 = 503
)

// Sentinel errors returned by rawgo-udp.
var (
	ErrPacketTooLarge         = errors.New("rawudp: datagram exceeds maximum packet size")
	ErrPacketTruncated        = errors.New("rawudp: incoming datagram was truncated by socket buffer")
	ErrEmptyPacket            = errors.New("rawudp: empty datagram rejected")
	ErrInvalidEnvelope        = errors.New("rawudp: malformed or unsupported binary envelope")
	ErrChecksumMismatch       = errors.New("rawudp: envelope CRC32C checksum mismatch")
	ErrDecompressionBomb      = errors.New("rawudp: decompressed payload exceeds limit")
	ErrRouteConflict          = errors.New("rawudp: conflicting route pattern registration")
	ErrRouteNotFound          = errors.New("rawudp: no matching route for datagram")
	ErrRouterFrozen           = errors.New("rawudp: cannot mutate router after server has started")
	ErrServerClosed           = errors.New("rawudp: server is closed or shutting down")
	ErrClientClosed           = errors.New("rawudp: client is closed")
	ErrTooManyInFlight        = errors.New("rawudp: server in-flight concurrency limit reached")
	ErrTooManyPendingRequests = errors.New("rawudp: client pending request limit reached")
	ErrAmplificationLimit     = errors.New("rawudp: response exceeds anti-amplification factor for unverified peer")
	ErrCookieRequired         = errors.New("rawudp: source address verification cookie required")
	ErrAuthFailed             = errors.New("rawudp: packet cryptographic authentication or decryption failed")
	ErrReplayDetected         = errors.New("rawudp: duplicate or replayed packet nonce/sequence rejected")
	ErrUncertainOutcome       = errors.New("rawudp: request timed out after transmission; outcome is uncertain for non-idempotent operation")
	ErrSpoofedResponsePeer    = errors.New("rawudp: response source address does not match target peer")
	ErrFragmentLimit          = errors.New("rawudp: fragment exceeds assembly capacity or count limits")
	ErrFragmentOverlap        = errors.New("rawudp: conflicting or overlapping fragment payload detected")
	ErrFragmentIncomplete     = errors.New("rawudp: fragment assembly incomplete")
)

var crc32cTable = crc32.MakeTable(crc32.Castagnoli)

// Envelope represents a structured v1 UDP wire message.
//
// Wire layout (28-byte fixed big-endian header):
//   Bytes 0..1   : Magic ('R', 'U')
//   Byte  2      : Version (1)
//   Byte  3      : MsgType
//   Bytes 4..5   : Flags (uint16)
//   Bytes 6..7   : StatusCode (uint16)
//   Bytes 8..15  : RequestID (uint64)
//   Bytes 16..19 : CRC32C checksum of header (with bytes 16..19 zeroed) + body
//   Byte  20     : RouteLen (uint8)
//   Byte  21     : MetaCount (uint8)
//   Bytes 22..23 : Reserved (uint16, 0)
//   Bytes 24..27 : BodyLen (uint32, length ofPayload bytes following Route + Metadata)
type Envelope struct {
	Version    uint8
	Type       MsgType
	Flags      uint16
	StatusCode uint16
	RequestID  uint64
	Route      string
	Metadata   map[string]string
	Payload    []byte
}

// Clone returns a deep copy of the Envelope safe for asynchronous retention.
func (e *Envelope) Clone() *Envelope {
	if e == nil {
		return nil
	}
	cp := *e
	if len(e.Metadata) > 0 {
		cp.Metadata = make(map[string]string, len(e.Metadata))
		for k, v := range e.Metadata {
			cp.Metadata[k] = v
		}
	}
	if len(e.Payload) > 0 {
		cp.Payload = append([]byte(nil), e.Payload...)
	}
	return &cp
}

// IsEnvelopePacket reports whether raw begins with the 3-byte RawGo UDP Envelope v1 magic and version prefix.
func IsEnvelopePacket(raw []byte) bool {
	return len(raw) >= EnvelopeHeaderBytes &&
		raw[0] == EnvelopeMagic0 &&
		raw[1] == EnvelopeMagic1 &&
		raw[2] == EnvelopeVersion1
}

// EncodeEnvelope serializes env into its wire binary representation.
func EncodeEnvelope(env *Envelope) ([]byte, error) {
	if env == nil {
		return nil, ErrInvalidEnvelope
	}
	routeBytes := []byte(env.Route)
	if len(routeBytes) > MaxRouteKeyBytes {
		return nil, fmt.Errorf("%w: route length %d exceeds %d", ErrInvalidEnvelope, len(routeBytes), MaxRouteKeyBytes)
	}
	if len(env.Metadata) > MaxMetadataCount {
		return nil, fmt.Errorf("%w: metadata count %d exceeds %d", ErrInvalidEnvelope, len(env.Metadata), MaxMetadataCount)
	}

	flags := env.Flags
	bodyBytes := env.Payload
	var compBuf *bytes.Buffer
	if flags&FlagCompressed != 0 && len(bodyBytes) > 0 {
		compBuf = getUDPFlateBuffer()
		defer putUDPFlateBuffer(compBuf)

		zw := getUDPFlateWriter(compBuf)
		if _, err := zw.Write(bodyBytes); err != nil {
			_ = zw.Close()
			putUDPFlateWriter(zw)
			return nil, err
		}
		if err := zw.Close(); err != nil {
			putUDPFlateWriter(zw)
			return nil, err
		}
		putUDPFlateWriter(zw)
		bodyBytes = compBuf.Bytes()
	}

	metaLen := 0
	for k, v := range env.Metadata {
		if len(k) > MaxMetadataKeyBytes || len(v) > MaxMetadataValBytes {
			return nil, fmt.Errorf("%w: metadata key/value exceeds bounds", ErrInvalidEnvelope)
		}
		metaLen += 1 + len(k) + 2 + len(v)
	}

	totalLen := EnvelopeHeaderBytes + len(routeBytes) + metaLen + len(bodyBytes)
	if totalLen > MaxUDPPayloadSize {
		return nil, fmt.Errorf("%w: encoded envelope %d bytes exceeds %d", ErrPacketTooLarge, totalLen, MaxUDPPayloadSize)
	}

	buf := make([]byte, totalLen)
	buf[0] = EnvelopeMagic0
	buf[1] = EnvelopeMagic1
	ver := env.Version
	if ver == 0 {
		ver = EnvelopeVersion1
	}
	buf[2] = ver
	buf[3] = byte(env.Type)
	binary.BigEndian.PutUint16(buf[4:6], flags)
	binary.BigEndian.PutUint16(buf[6:8], env.StatusCode)
	binary.BigEndian.PutUint64(buf[8:16], env.RequestID)
	// Bytes 16..19 reserved for CRC32C (initially 0)
	buf[20] = uint8(len(routeBytes))
	buf[21] = uint8(len(env.Metadata))
	binary.BigEndian.PutUint16(buf[22:24], 0)
	binary.BigEndian.PutUint32(buf[24:28], uint32(len(bodyBytes)))

	offset := EnvelopeHeaderBytes
	copy(buf[offset:], routeBytes)
	offset += len(routeBytes)

	for k, v := range env.Metadata {
		buf[offset] = uint8(len(k))
		offset++
		copy(buf[offset:], k)
		offset += len(k)
		binary.BigEndian.PutUint16(buf[offset:offset+2], uint16(len(v)))
		offset += 2
		copy(buf[offset:], v)
		offset += len(v)
	}

	copy(buf[offset:], bodyBytes)

	sum := crc32.Checksum(buf, crc32cTable)
	binary.BigEndian.PutUint32(buf[16:20], sum)
	return buf, nil
}

// DecodeEnvelope parses and validates a binary Envelope from raw, enforcing maxPayloadBytes
// both on the wire body and on any decompressed payload (preventing decompression bombs).
func DecodeEnvelope(raw []byte, maxPayloadBytes int) (*Envelope, error) {
	if len(raw) < EnvelopeHeaderBytes {
		return nil, fmt.Errorf("%w: packet shorter than %d-byte header", ErrInvalidEnvelope, EnvelopeHeaderBytes)
	}
	if raw[0] != EnvelopeMagic0 || raw[1] != EnvelopeMagic1 {
		return nil, fmt.Errorf("%w: bad magic bytes", ErrInvalidEnvelope)
	}
	if raw[2] != EnvelopeVersion1 {
		return nil, fmt.Errorf("%w: unsupported version %d", ErrInvalidEnvelope, raw[2])
	}
	if maxPayloadBytes <= 0 {
		maxPayloadBytes = MaxUDPPayloadSize
	}

	expectedCRC := binary.BigEndian.Uint32(raw[16:20])
	if computeEnvelopeCRC32C(raw) != expectedCRC {
		return nil, ErrChecksumMismatch
	}

	msgType := MsgType(raw[3])
	if msgType < MsgDatagram || msgType > MsgCancel {
		return nil, fmt.Errorf("%w: unknown MsgType %d", ErrInvalidEnvelope, raw[3])
	}
	flags := binary.BigEndian.Uint16(raw[4:6])
	status := binary.BigEndian.Uint16(raw[6:8])
	reqID := binary.BigEndian.Uint64(raw[8:16])
	routeLen := int(raw[20])
	metaCount := int(raw[21])
	bodyLen := int(binary.BigEndian.Uint32(raw[24:28]))

	if bodyLen > maxPayloadBytes {
		return nil, fmt.Errorf("%w: bodyLen %d exceeds maxPayloadBytes %d", ErrPacketTooLarge, bodyLen, maxPayloadBytes)
	}

	offset := EnvelopeHeaderBytes
	if offset+routeLen > len(raw) {
		return nil, fmt.Errorf("%w: truncated route field", ErrInvalidEnvelope)
	}
	route := string(raw[offset : offset+routeLen])
	offset += routeLen

	var meta map[string]string
	if metaCount > 0 {
		if metaCount > MaxMetadataCount {
			return nil, fmt.Errorf("%w: metadata count %d exceeds limit", ErrInvalidEnvelope, metaCount)
		}
		meta = make(map[string]string, metaCount)
		for i := 0; i < metaCount; i++ {
			if offset >= len(raw) {
				return nil, fmt.Errorf("%w: truncated metadata key length", ErrInvalidEnvelope)
			}
			kLen := int(raw[offset])
			offset++
			if kLen == 0 || kLen > MaxMetadataKeyBytes || offset+kLen > len(raw) {
				return nil, fmt.Errorf("%w: invalid metadata key length %d", ErrInvalidEnvelope, kLen)
			}
			key := string(raw[offset : offset+kLen])
			offset += kLen

			if offset+2 > len(raw) {
				return nil, fmt.Errorf("%w: truncated metadata value length", ErrInvalidEnvelope)
			}
			vLen := int(binary.BigEndian.Uint16(raw[offset : offset+2]))
			offset += 2
			if vLen > MaxMetadataValBytes || offset+vLen > len(raw) {
				return nil, fmt.Errorf("%w: invalid metadata value length %d", ErrInvalidEnvelope, vLen)
			}
			val := string(raw[offset : offset+vLen])
			offset += vLen
			meta[key] = val
		}
	}

	if offset+bodyLen != len(raw) {
		return nil, fmt.Errorf("%w: body length mismatch (header=%d, remaining=%d)", ErrInvalidEnvelope, bodyLen, len(raw)-offset)
	}

	body := raw[offset : offset+bodyLen]
	var payload []byte
	if flags&FlagCompressed != 0 && len(body) > 0 {
		fr := getUDPFlateReader(body)
		defer putUDPFlateReader(fr)

		decompBuf := getUDPFlateBuffer()
		defer putUDPFlateBuffer(decompBuf)

		limited := io.LimitReader(fr, int64(maxPayloadBytes)+1)
		if _, err := decompBuf.ReadFrom(limited); err != nil {
			return nil, fmt.Errorf("%w: flate decompression failed: %v", ErrInvalidEnvelope, err)
		}
		if decompBuf.Len() > maxPayloadBytes {
			return nil, ErrDecompressionBomb
		}
		payload = make([]byte, decompBuf.Len())
		copy(payload, decompBuf.Bytes())
	} else if len(body) > 0 {
		payload = make([]byte, len(body))
		copy(payload, body)
	}

	return &Envelope{
		Version:    EnvelopeVersion1,
		Type:       msgType,
		Flags:      flags,
		StatusCode: status,
		RequestID:  reqID,
		Route:      route,
		Metadata:   meta,
		Payload:    payload,
	}, nil
}

const maxPooledUDPBufferCap = 256 * 1024

var udpFlateWriterPool = sync.Pool{
	New: func() any {
		zw, _ := flate.NewWriter(io.Discard, flate.DefaultCompression)
		return zw
	},
}

var udpFlateReaderPool sync.Pool

var udpFlateBufferPool = sync.Pool{
	New: func() any {
		return bytes.NewBuffer(make([]byte, 0, 2048))
	},
}

func getUDPFlateBuffer() *bytes.Buffer {
	buf := udpFlateBufferPool.Get().(*bytes.Buffer)
	buf.Reset()
	return buf
}

func putUDPFlateBuffer(buf *bytes.Buffer) {
	if buf == nil || buf.Cap() > maxPooledUDPBufferCap {
		return
	}
	buf.Reset()
	udpFlateBufferPool.Put(buf)
}

func getUDPFlateWriter(dst io.Writer) *flate.Writer {
	if v := udpFlateWriterPool.Get(); v != nil {
		zw := v.(*flate.Writer)
		zw.Reset(dst)
		return zw
	}
	zw, _ := flate.NewWriter(dst, flate.DefaultCompression)
	return zw
}

func putUDPFlateWriter(zw *flate.Writer) {
	if zw == nil {
		return
	}
	zw.Reset(io.Discard)
	udpFlateWriterPool.Put(zw)
}

func getUDPFlateReader(raw []byte) io.ReadCloser {
	r := bytes.NewReader(raw)
	if v := udpFlateReaderPool.Get(); v != nil {
		fr := v.(io.ReadCloser)
		if resetter, ok := fr.(flate.Resetter); ok {
			if err := resetter.Reset(r, nil); err == nil {
				return fr
			}
		}
	}
	return flate.NewReader(r)
}

func putUDPFlateReader(fr io.ReadCloser) {
	if fr == nil {
		return
	}
	_ = fr.Close()
	udpFlateReaderPool.Put(fr)
}

func computeEnvelopeCRC32C(raw []byte) uint32 {
	var zeroCRC [4]byte
	crc := crc32.Update(0, crc32cTable, raw[:16])
	crc = crc32.Update(crc, crc32cTable, zeroCRC[:])
	return crc32.Update(crc, crc32cTable, raw[20:])
}

// InspectEnvelopeHeaderAndCookie validates an Envelope v1 wire header, CRC32C checksum,
// route, and metadata layout, extracting "_cookie" (if present) WITHOUT allocating a metadata
// map or decompressing the body payload. This enables zero-decompression pre-slot flood filtering.
func InspectEnvelopeHeaderAndCookie(raw []byte, maxPayloadBytes int) (msgType MsgType, flags uint16, reqID uint64, route string, cookie string, err error) {
	if len(raw) < EnvelopeHeaderBytes {
		return 0, 0, 0, "", "", fmt.Errorf("%w: packet shorter than %d-byte header", ErrInvalidEnvelope, EnvelopeHeaderBytes)
	}
	if raw[0] != EnvelopeMagic0 || raw[1] != EnvelopeMagic1 {
		return 0, 0, 0, "", "", fmt.Errorf("%w: bad magic bytes", ErrInvalidEnvelope)
	}
	if raw[2] != EnvelopeVersion1 {
		return 0, 0, 0, "", "", fmt.Errorf("%w: unsupported version %d", ErrInvalidEnvelope, raw[2])
	}
	if maxPayloadBytes <= 0 {
		maxPayloadBytes = MaxUDPPayloadSize
	}

	expectedCRC := binary.BigEndian.Uint32(raw[16:20])
	if computeEnvelopeCRC32C(raw) != expectedCRC {
		return 0, 0, 0, "", "", ErrChecksumMismatch
	}

	msgType = MsgType(raw[3])
	if msgType < MsgDatagram || msgType > MsgCancel {
		return 0, 0, 0, "", "", fmt.Errorf("%w: unknown MsgType %d", ErrInvalidEnvelope, raw[3])
	}
	flags = binary.BigEndian.Uint16(raw[4:6])
	reqID = binary.BigEndian.Uint64(raw[8:16])
	routeLen := int(raw[20])
	metaCount := int(raw[21])
	bodyLen := int(binary.BigEndian.Uint32(raw[24:28]))
	if bodyLen > maxPayloadBytes {
		return 0, 0, 0, "", "", fmt.Errorf("%w: bodyLen %d exceeds maxPayloadBytes %d", ErrPacketTooLarge, bodyLen, maxPayloadBytes)
	}

	offset := EnvelopeHeaderBytes
	if offset+routeLen > len(raw) {
		return 0, 0, 0, "", "", fmt.Errorf("%w: truncated route field", ErrInvalidEnvelope)
	}
	if routeLen > 0 {
		route = string(raw[offset : offset+routeLen])
	}
	offset += routeLen

	if metaCount > 0 {
		if metaCount > MaxMetadataCount {
			return 0, 0, 0, "", "", fmt.Errorf("%w: metadata count %d exceeds limit", ErrInvalidEnvelope, metaCount)
		}
		for i := 0; i < metaCount; i++ {
			if offset >= len(raw) {
				return 0, 0, 0, "", "", fmt.Errorf("%w: truncated metadata key length", ErrInvalidEnvelope)
			}
			kLen := int(raw[offset])
			offset++
			if kLen == 0 || kLen > MaxMetadataKeyBytes || offset+kLen > len(raw) {
				return 0, 0, 0, "", "", fmt.Errorf("%w: invalid metadata key length %d", ErrInvalidEnvelope, kLen)
			}
			kBytes := raw[offset : offset+kLen]
			offset += kLen

			if offset+2 > len(raw) {
				return 0, 0, 0, "", "", fmt.Errorf("%w: truncated metadata value length", ErrInvalidEnvelope)
			}
			vLen := int(binary.BigEndian.Uint16(raw[offset : offset+2]))
			offset += 2
			if vLen > MaxMetadataValBytes || offset+vLen > len(raw) {
				return 0, 0, 0, "", "", fmt.Errorf("%w: invalid metadata value length %d", ErrInvalidEnvelope, vLen)
			}
			if string(kBytes) == "_cookie" {
				cookie = string(raw[offset : offset+vLen])
			}
			offset += vLen
		}
	}

	if offset+bodyLen != len(raw) {
		return 0, 0, 0, "", "", fmt.Errorf("%w: body length mismatch (header=%d, remaining=%d)", ErrInvalidEnvelope, bodyLen, len(raw)-offset)
	}
	return msgType, flags, reqID, route, cookie, nil
}

// SecurityMode specifies how PacketProtector protects envelope payloads and metadata.
type SecurityMode uint8

const (
	// SecurityModeHMAC authenticates the envelope using HMAC-SHA256 with a 12-byte nonce and 8-byte timestamp.
	SecurityModeHMAC SecurityMode = 1
	// SecurityModeAESGCM encrypts and authenticates the envelope payload using AES-256-GCM with AAD binding.
	SecurityModeAESGCM SecurityMode = 2
)

// PacketProtector provides zero-dependency cryptographic authentication (HMAC-SHA256)
// or authenticated encryption (AES-256-GCM) with key rotation and anti-replay protection.
type PacketProtector struct {
	mu          sync.RWMutex
	mode        SecurityMode
	activeKeyID string
	keys        map[string][]byte
	maxClockSkew time.Duration
	replay      *ReplayProtector
}

// NewPacketProtector creates a PacketProtector with an initial 32-byte key.
func NewPacketProtector(mode SecurityMode, keyID string, key []byte, maxClockSkew time.Duration, maxReplayEntries int) (*PacketProtector, error) {
	if len(key) != 32 {
		return nil, errors.New("rawudp: PacketProtector key must be 32 bytes")
	}
	if keyID == "" {
		keyID = "default"
	}
	if mode != SecurityModeHMAC && mode != SecurityModeAESGCM {
		mode = SecurityModeAESGCM
	}
	if maxClockSkew <= 0 {
		maxClockSkew = 2 * time.Minute
	}
	if maxReplayEntries <= 0 {
		maxReplayEntries = 16384
	}
	kCopy := append([]byte(nil), key...)
	return &PacketProtector{
		mode:         mode,
		activeKeyID:  keyID,
		keys:         map[string][]byte{keyID: kCopy},
		maxClockSkew: maxClockSkew,
		replay:       NewReplayProtector(maxReplayEntries, maxClockSkew*2),
	}, nil
}

// AddKey registers an additional 32-byte key in the key ring and optionally promotes it to active.
func (pp *PacketProtector) AddKey(keyID string, key []byte, makeActive bool) error {
	if len(key) != 32 || keyID == "" {
		return errors.New("rawudp: AddKey requires non-empty keyID and 32-byte key")
	}
	pp.mu.Lock()
	defer pp.mu.Unlock()
	pp.keys[keyID] = append([]byte(nil), key...)
	if makeActive {
		pp.activeKeyID = keyID
	}
	return nil
}

// Protect applies HMAC-SHA256 authentication or AES-256-GCM authenticated encryption to env in-place.
func (pp *PacketProtector) Protect(env *Envelope) error {
	if env == nil {
		return ErrInvalidEnvelope
	}
	pp.mu.RLock()
	kid := pp.activeKeyID
	key := pp.keys[kid]
	mode := pp.mode
	pp.mu.RUnlock()

	if len(key) != 32 {
		return ErrAuthFailed
	}
	if env.Metadata == nil {
		env.Metadata = make(map[string]string, 4)
	}

	nonce := make([]byte, 12)
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return err
	}
	tsBuf := make([]byte, 8)
	binary.BigEndian.PutUint64(tsBuf, uint64(time.Now().UnixNano()))

	env.Metadata["_kid"] = kid
	env.Metadata["_nonce"] = hexEncode(nonce)
	env.Metadata["_ts"] = hexEncode(tsBuf)

	aad := buildEnvelopeAAD(env, kid, nonce, tsBuf)

	if mode == SecurityModeAESGCM {
		block, err := aes.NewCipher(key)
		if err != nil {
			return err
		}
		gcm, err := cipher.NewGCM(block)
		if err != nil {
			return err
		}
		env.Payload = gcm.Seal(nil, nonce, env.Payload, aad)
		env.Flags |= FlagAuthenticated | FlagEncrypted
	} else {
		mac := hmac.New(sha256.New, key)
		_, _ = mac.Write(aad)
		_, _ = mac.Write(env.Payload)
		env.Metadata["_sig"] = hexEncode(mac.Sum(nil))
		env.Flags |= FlagAuthenticated
	}
	return nil
}

// VerifyAndUnprotect validates the timestamp, anti-replay nonce, and cryptographic MAC/AEAD tag of env.
func (pp *PacketProtector) VerifyAndUnprotect(env *Envelope) error {
	if env == nil || env.Metadata == nil {
		return ErrAuthFailed
	}
	kid := env.Metadata["_kid"]
	nonceHex := env.Metadata["_nonce"]
	tsHex := env.Metadata["_ts"]
	if kid == "" || nonceHex == "" || tsHex == "" {
		return ErrAuthFailed
	}

	nonce, err := hexDecode(nonceHex)
	if err != nil || len(nonce) != 12 {
		return ErrAuthFailed
	}
	tsBytes, err := hexDecode(tsHex)
	if err != nil || len(tsBytes) != 8 {
		return ErrAuthFailed
	}
	tsNano := int64(binary.BigEndian.Uint64(tsBytes))
	pktTime := time.Unix(0, tsNano)
	skew := time.Since(pktTime)
	if skew < 0 {
		skew = -skew
	}

	pp.mu.RLock()
	key, ok := pp.keys[kid]
	mode := pp.mode
	maxSkew := pp.maxClockSkew
	pp.mu.RUnlock()

	if !ok || len(key) != 32 || skew > maxSkew {
		return ErrAuthFailed
	}

	aad := buildEnvelopeAAD(env, kid, nonce, tsBytes)

	if mode == SecurityModeAESGCM || env.Flags&FlagEncrypted != 0 {
		if env.Flags&FlagEncrypted == 0 {
			return ErrAuthFailed
		}
		block, err := aes.NewCipher(key)
		if err != nil {
			return ErrAuthFailed
		}
		gcm, err := cipher.NewGCM(block)
		if err != nil {
			return ErrAuthFailed
		}
		plain, err := gcm.Open(nil, nonce, env.Payload, aad)
		if err != nil {
			return ErrAuthFailed
		}
		// Only record replay token AFTER cryptographic verification succeeds so attackers cannot pollute the replay table!
		if !pp.replay.Accept(kid + ":" + nonceHex) {
			return ErrReplayDetected
		}
		env.Payload = plain
		env.Flags &^= FlagEncrypted
	} else {
		sigHex := env.Metadata["_sig"]
		sig, err := hexDecode(sigHex)
		if err != nil || len(sig) != sha256.Size {
			return ErrAuthFailed
		}
		mac := hmac.New(sha256.New, key)
		_, _ = mac.Write(aad)
		_, _ = mac.Write(env.Payload)
		if !hmac.Equal(sig, mac.Sum(nil)) {
			return ErrAuthFailed
		}
		if !pp.replay.Accept(kid + ":" + nonceHex) {
			return ErrReplayDetected
		}
	}
	return nil
}

func buildEnvelopeAAD(env *Envelope, kid string, nonce, tsBytes []byte) []byte {
	var b bytes.Buffer
	b.WriteByte(env.Version)
	b.WriteByte(byte(env.Type))
	var tmp [10]byte
	binary.BigEndian.PutUint16(tmp[0:2], env.StatusCode)
	binary.BigEndian.PutUint64(tmp[2:10], env.RequestID)
	b.Write(tmp[:])
	b.WriteString(env.Route)
	b.WriteString(kid)
	b.Write(nonce)
	b.Write(tsBytes)
	return b.Bytes()
}

// ReplayProtector is a bounded, concurrency-safe anti-replay cache with TTL expiration.
type ReplayProtector struct {
	mu         sync.Mutex
	maxEntries int
	ttl        time.Duration
	seen       map[string]time.Time
	order      []string
}

// NewReplayProtector creates a bounded replay detector.
func NewReplayProtector(maxEntries int, ttl time.Duration) *ReplayProtector {
	if maxEntries <= 0 {
		maxEntries = 16384
	}
	if ttl <= 0 {
		ttl = 4 * time.Minute
	}
	return &ReplayProtector{
		maxEntries: maxEntries,
		ttl:        ttl,
		seen:       make(map[string]time.Time, 256),
	}
}

// Accept returns true if token has not been seen within the TTL window, or false if it is a replay.
func (rp *ReplayProtector) Accept(token string) bool {
	now := time.Now()
	rp.mu.Lock()
	defer rp.mu.Unlock()

	if exp, exists := rp.seen[token]; exists {
		if now.Before(exp) {
			return false
		}
	}
	if len(rp.seen) >= rp.maxEntries {
		// Evict expired or oldest entries
		evicted := 0
		for len(rp.order) > 0 && (len(rp.seen) >= rp.maxEntries || evicted < 8) {
			oldest := rp.order[0]
			rp.order = rp.order[1:]
			delete(rp.seen, oldest)
			evicted++
		}
	}
	rp.seen[token] = now.Add(rp.ttl)
	rp.order = append(rp.order, token)
	return true
}

const hexTable = "0123456789abcdef"

func hexEncode(src []byte) string {
	dst := make([]byte, len(src)*2)
	for i, v := range src {
		dst[i*2] = hexTable[v>>4]
		dst[i*2+1] = hexTable[v&0x0f]
	}
	return string(dst)
}

func hexDecode(s string) ([]byte, error) {
	if len(s)%2 != 0 {
		return nil, errors.New("odd hex length")
	}
	dst := make([]byte, len(s)/2)
	for i := 0; i < len(s); i += 2 {
		hi, ok1 := fromHexChar(s[i])
		lo, ok2 := fromHexChar(s[i+1])
		if !ok1 || !ok2 {
			return nil, errors.New("invalid hex byte")
		}
		dst[i/2] = (hi << 4) | lo
	}
	return dst, nil
}

func fromHexChar(c byte) (byte, bool) {
	switch {
	case '0' <= c && c <= '9':
		return c - '0', true
	case 'a' <= c && c <= 'f':
		return c - 'a' + 10, true
	case 'A' <= c && c <= 'F':
		return c - 'A' + 10, true
	default:
		return 0, false
	}
}

// FragmentHeaderBytes is the 12-byte header prepended inside MsgFragment payloads:
//   Bytes 0..1 : FragmentIndex (uint16, 0-based)
//   Bytes 2..3 : TotalFragments (uint16, >= 1)
//   Bytes 4..7 : TotalMessageBytes (uint32)
//   Bytes 8..11: FragmentOffsetBytes (uint32)
const FragmentHeaderBytes = 12

// FragmentEnvelope splits a serialized or large Envelope into a slice of MsgFragment Envelopes
// where each fragment's payload is at most maxFragmentPayloadBytes.
func FragmentEnvelope(env *Envelope, maxFragmentPayloadBytes int) ([]*Envelope, error) {
	if maxFragmentPayloadBytes <= FragmentHeaderBytes+64 {
		maxFragmentPayloadBytes = MaxSafeInternetUDPSize - EnvelopeHeaderBytes - 64
	}
	fullWire, err := EncodeEnvelope(env)
	if err != nil {
		return nil, err
	}
	chunkCap := maxFragmentPayloadBytes - FragmentHeaderBytes
	if chunkCap <= 0 {
		return nil, ErrFragmentLimit
	}
	totalFrags := (len(fullWire) + chunkCap - 1) / chunkCap
	if totalFrags == 0 {
		totalFrags = 1
	}
	if totalFrags > 1024 {
		return nil, fmt.Errorf("%w: total fragments %d exceeds 1024", ErrFragmentLimit, totalFrags)
	}

	frags := make([]*Envelope, 0, totalFrags)
	for idx := 0; idx < totalFrags; idx++ {
		start := idx * chunkCap
		end := start + chunkCap
		if end > len(fullWire) {
			end = len(fullWire)
		}
		chunk := fullWire[start:end]
		fPayload := make([]byte, FragmentHeaderBytes+len(chunk))
		binary.BigEndian.PutUint16(fPayload[0:2], uint16(idx))
		binary.BigEndian.PutUint16(fPayload[2:4], uint16(totalFrags))
		binary.BigEndian.PutUint32(fPayload[4:8], uint32(len(fullWire)))
		binary.BigEndian.PutUint32(fPayload[8:12], uint32(start))
		copy(fPayload[FragmentHeaderBytes:], chunk)

		frags = append(frags, &Envelope{
			Version:   EnvelopeVersion1,
			Type:      MsgFragment,
			Flags:     env.Flags & FlagIdempotent,
			RequestID: env.RequestID,
			Route:     env.Route,
			Payload:   fPayload,
		})
	}
	return frags, nil
}

type fragmentSlot struct {
	data   []byte
	offset int
}

type fragmentAssembly struct {
	peerKey        string
	requestID      uint64
	totalFragments int
	totalBytes     int
	receivedCount  int
	receivedBytes  int
	slots          []fragmentSlot
	createdAt      time.Time
}

// FragmentAssemblerConfig configures bounded multi-datagram reassembly.
type FragmentAssemblerConfig struct {
	MaxActiveAssemblies int
	MaxAssembliesPerPeer int
	MaxMessageBytes     int
	MaxFragmentsPerMsg  int
	AssemblyTTL         time.Duration
}

// DefaultFragmentAssemblerConfig returns safe default bounds for UDP fragment reassembly.
func DefaultFragmentAssemblerConfig() FragmentAssemblerConfig {
	return FragmentAssemblerConfig{
		MaxActiveAssemblies:  256,
		MaxAssembliesPerPeer: 16,
		MaxMessageBytes:      64 * 1024,
		MaxFragmentsPerMsg:   64,
		AssemblyTTL:          5 * time.Second,
	}
}

// FragmentAssembler safely reassembles MsgFragment datagrams into complete Envelopes
// with strict memory, fragment-count, per-peer, overlap, and TTL bounds.
type FragmentAssembler struct {
	mu          sync.Mutex
	cfg         FragmentAssemblerConfig
	assemblies  map[string]*fragmentAssembly
	peerCounts  map[string]int
	reassembled uint64
	evicted     uint64
}

// NewFragmentAssembler creates a bounded FragmentAssembler.
func NewFragmentAssembler(cfg FragmentAssemblerConfig) *FragmentAssembler {
	def := DefaultFragmentAssemblerConfig()
	if cfg.MaxActiveAssemblies <= 0 {
		cfg.MaxActiveAssemblies = def.MaxActiveAssemblies
	}
	if cfg.MaxAssembliesPerPeer <= 0 {
		cfg.MaxAssembliesPerPeer = def.MaxAssembliesPerPeer
	}
	if cfg.MaxMessageBytes <= 0 {
		cfg.MaxMessageBytes = def.MaxMessageBytes
	}
	if cfg.MaxFragmentsPerMsg <= 0 {
		cfg.MaxFragmentsPerMsg = def.MaxFragmentsPerMsg
	}
	if cfg.AssemblyTTL <= 0 {
		cfg.AssemblyTTL = def.AssemblyTTL
	}
	return &FragmentAssembler{
		cfg:        cfg,
		assemblies: make(map[string]*fragmentAssembly),
		peerCounts: make(map[string]int),
	}
}

// ProcessFragment ingests a MsgFragment Envelope from peerAddr.
// When all fragments of the message have arrived and been verified non-overlapping,
// it decodes and returns the reassembled (*Envelope, true, nil).
// If more fragments are still needed, it returns (nil, false, nil).
func (fa *FragmentAssembler) ProcessFragment(peerAddr string, frag *Envelope) (*Envelope, bool, error) {
	if frag == nil || frag.Type != MsgFragment || len(frag.Payload) < FragmentHeaderBytes {
		return nil, false, ErrInvalidEnvelope
	}
	idx := int(binary.BigEndian.Uint16(frag.Payload[0:2]))
	totalFrags := int(binary.BigEndian.Uint16(frag.Payload[2:4]))
	totalBytes := int(binary.BigEndian.Uint32(frag.Payload[4:8]))
	offsetBytes := int(binary.BigEndian.Uint32(frag.Payload[8:12]))
	chunk := frag.Payload[FragmentHeaderBytes:]

	if totalFrags <= 0 || totalFrags > fa.cfg.MaxFragmentsPerMsg || idx >= totalFrags {
		return nil, false, ErrFragmentLimit
	}
	if totalBytes <= 0 || totalBytes > fa.cfg.MaxMessageBytes {
		return nil, false, ErrFragmentLimit
	}
	if offsetBytes+len(chunk) > totalBytes {
		return nil, false, ErrFragmentOverlap
	}

	now := time.Now()
	key := fmt.Sprintf("%s#%d", peerAddr, frag.RequestID)

	fa.mu.Lock()
	defer fa.mu.Unlock()

	fa.sweepExpiredLocked(now)

	asm, exists := fa.assemblies[key]
	if !exists {
		if len(fa.assemblies) >= fa.cfg.MaxActiveAssemblies {
			return nil, false, ErrFragmentLimit
		}
		if fa.peerCounts[peerAddr] >= fa.cfg.MaxAssembliesPerPeer {
			return nil, false, ErrFragmentLimit
		}
		asm = &fragmentAssembly{
			peerKey:        peerAddr,
			requestID:      frag.RequestID,
			totalFragments: totalFrags,
			totalBytes:     totalBytes,
			slots:          make([]fragmentSlot, totalFrags),
			createdAt:      now,
		}
		fa.assemblies[key] = asm
		fa.peerCounts[peerAddr]++
	} else {
		if asm.totalFragments != totalFrags || asm.totalBytes != totalBytes {
			fa.removeAssemblyLocked(key, asm)
			return nil, false, ErrFragmentOverlap
		}
	}

	// Check duplicate or conflicting fragment at idx
	if existing := asm.slots[idx]; existing.data != nil {
		if existing.offset != offsetBytes || !bytes.Equal(existing.data, chunk) {
			fa.removeAssemblyLocked(key, asm)
			return nil, false, ErrFragmentOverlap
		}
		// Identical duplicate fragment: ignore harmlessly
		return nil, false, nil
	}

	asm.slots[idx] = fragmentSlot{
		data:   append([]byte(nil), chunk...),
		offset: offsetBytes,
	}
	asm.receivedCount++
	asm.receivedBytes += len(chunk)

	if asm.receivedCount < asm.totalFragments {
		return nil, false, nil
	}

	// All fragments received; verify contiguous non-overlapping layout.
	defer fa.removeAssemblyLocked(key, asm)
	if asm.receivedBytes != asm.totalBytes {
		return nil, false, ErrFragmentOverlap
	}

	fullWire := make([]byte, asm.totalBytes)
	expectedOffset := 0
	for i := 0; i < asm.totalFragments; i++ {
		slot := asm.slots[i]
		if slot.offset != expectedOffset || expectedOffset+len(slot.data) > asm.totalBytes {
			return nil, false, ErrFragmentOverlap
		}
		copy(fullWire[expectedOffset:], slot.data)
		expectedOffset += len(slot.data)
	}
	if expectedOffset != asm.totalBytes {
		return nil, false, ErrFragmentOverlap
	}

	env, err := DecodeEnvelope(fullWire, fa.cfg.MaxMessageBytes)
	if err != nil {
		return nil, false, err
	}
	fa.reassembled++
	return env, true, nil
}

func (fa *FragmentAssembler) removeAssemblyLocked(key string, asm *fragmentAssembly) {
	delete(fa.assemblies, key)
	if c := fa.peerCounts[asm.peerKey]; c <= 1 {
		delete(fa.peerCounts, asm.peerKey)
	} else {
		fa.peerCounts[asm.peerKey] = c - 1
	}
}

func (fa *FragmentAssembler) sweepExpiredLocked(now time.Time) {
	for k, asm := range fa.assemblies {
		if now.Sub(asm.createdAt) > fa.cfg.AssemblyTTL {
			fa.removeAssemblyLocked(k, asm)
			fa.evicted++
		}
	}
}

// Stats returns the current active assemblies, total reassembled count, and TTL-evicted count.
func (fa *FragmentAssembler) Stats() (active int, reassembled uint64, evicted uint64) {
	fa.mu.Lock()
	defer fa.mu.Unlock()
	fa.sweepExpiredLocked(time.Now())
	return len(fa.assemblies), fa.reassembled, fa.evicted
}
