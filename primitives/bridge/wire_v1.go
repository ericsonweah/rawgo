package bridge

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
)

const (
	// ContractName is the canonical versioned cross-runtime bridge contract identifier.
	ContractName = "rawgo.bridge/v1"

	// WireHeaderSize is the fixed 24-byte big-endian binary header preceding Meta and Payload.
	WireHeaderSize = 24

	// WireMajorVersion and WireMinorVersion identify the binary framing revision.
	WireMajorVersion uint8 = 1
	WireMinorVersion uint8 = 2

	// DefaultMaxMetaBytes bounds JSON control metadata per frame (64 KiB).
	DefaultMaxMetaBytes uint32 = 64 * 1024
	// DefaultMaxPayloadBytes bounds binary/application payload per frame (4 MiB).
	DefaultMaxPayloadBytes uint32 = 4 * 1024 * 1024
)

// WireMagicBytes is the 4-byte ASCII signature ("RBG1") at the start of every rawgo.bridge/v1 frame.
// It is intentionally disjoint from HTTP methods, HTTP/2 prefaces, TLS 0x16 records, and RawGo TCP/UDP envelopes.
var WireMagicBytes = [4]byte{'R', 'B', 'G', '1'}

// FrameType identifies the control or data message carried by a rawgo.bridge/v1 frame.
type FrameType uint8

const (
	FrameHello       FrameType = 0x01
	FrameHelloAck    FrameType = 0x02
	FrameCall        FrameType = 0x03
	FrameResponse    FrameType = 0x04
	FrameStreamChunk FrameType = 0x05
	FrameStreamEnd   FrameType = 0x06
	FrameCancel      FrameType = 0x07
	FramePing        FrameType = 0x08
	FramePong        FrameType = 0x09
	FrameError       FrameType = 0x0A
	FrameGoAway      FrameType = 0x0B
	FrameEvent       FrameType = 0x0C
)

func (ft FrameType) String() string {
	switch ft {
	case FrameHello:
		return "HELLO"
	case FrameHelloAck:
		return "HELLO_ACK"
	case FrameCall:
		return "CALL"
	case FrameResponse:
		return "RESPONSE"
	case FrameStreamChunk:
		return "STREAM_CHUNK"
	case FrameStreamEnd:
		return "STREAM_END"
	case FrameCancel:
		return "CANCEL"
	case FramePing:
		return "PING"
	case FramePong:
		return "PONG"
	case FrameError:
		return "ERROR"
	case FrameGoAway:
		return "GOAWAY"
	case FrameEvent:
		return "EVENT"
	default:
		return fmt.Sprintf("UNKNOWN(0x%02x)", uint8(ft))
	}
}

func (ft FrameType) valid() bool {
	return ft >= FrameHello && ft <= FrameEvent
}

// FrameFlags bitmask values carried in header byte 7.
const (
	FlagEndStream  uint8 = 0x01
	FlagIdempotent uint8 = 0x02
	FlagStreaming  uint8 = 0x04
)

// Standard capability tokens negotiated during HELLO / HELLO_ACK.
const (
	CapUnary         = "unary"
	CapStreaming     = "streaming"
	CapCancel        = "cancel"
	CapGoAway        = "goaway"
	CapBidirectional = "bidirectional"
	CapEventPush     = "event_push"
)

// HelloMeta is the JSON metadata sent in FrameHello.
type HelloMeta struct {
	Contract        string   `json:"contract"`
	Runtime         string   `json:"runtime"`
	Service         string   `json:"service,omitempty"`
	Capabilities    []string `json:"capabilities"`
	MaxMetaBytes    uint32   `json:"max_meta_bytes"`
	MaxPayloadBytes uint32   `json:"max_payload_bytes"`
}

// HelloAckMeta is the JSON metadata returned in FrameHelloAck.
type HelloAckMeta struct {
	Accepted        bool     `json:"accepted"`
	Contract        string   `json:"contract"`
	Runtime         string   `json:"runtime"`
	Service         string   `json:"service,omitempty"`
	Capabilities    []string `json:"capabilities,omitempty"`
	MaxMetaBytes    uint32   `json:"max_meta_bytes,omitempty"`
	MaxPayloadBytes uint32   `json:"max_payload_bytes,omitempty"`
	RejectCode      string   `json:"reject_code,omitempty"`
	RejectReason    string   `json:"reject_reason,omitempty"`
}

// CallMeta is the JSON metadata carried in FrameCall.
type CallMeta struct {
	Operation   string            `json:"operation"`
	DeadlineMs  int64             `json:"deadline_ms,omitempty"`
	TraceID     string            `json:"trace_id,omitempty"`
	ContentType string            `json:"content_type,omitempty"`
	Headers     map[string]string `json:"headers,omitempty"`
}

// ResponseMeta is the JSON metadata carried in FrameResponse or FrameStreamEnd.
type ResponseMeta struct {
	Status      int               `json:"status"`
	ContentType string            `json:"content_type,omitempty"`
	Headers     map[string]string `json:"headers,omitempty"`
}

// StreamMeta is the optional JSON metadata carried in FrameStreamChunk.
type StreamMeta struct {
	Sequence    uint64 `json:"seq"`
	ContentType string `json:"content_type,omitempty"`
}

// ErrorMeta is the structured error descriptor carried in FrameError.
type ErrorMeta struct {
	Category  ErrorCategory `json:"category"`
	Code      string        `json:"code"`
	Message   string        `json:"message"`
	Retryable bool          `json:"retryable"`
}

// GoAwayMeta notifies peers that the sender is draining and will accept no new calls.
type GoAwayMeta struct {
	LastCorrelationID uint64 `json:"last_correlation_id"`
	Reason            string `json:"reason"`
}

// EventMeta is the JSON metadata carried in FrameEvent (asynchronous pub/sub event push).
type EventMeta struct {
	EventID     string            `json:"event_id,omitempty"`
	Topic       string            `json:"topic"`
	Source      string            `json:"source,omitempty"`
	TraceID     string            `json:"trace_id,omitempty"`
	TimestampMs int64             `json:"timestamp_ms,omitempty"`
	ContentType string            `json:"content_type,omitempty"`
	Headers     map[string]string `json:"headers,omitempty"`
}

// Frame represents a complete rawgo.bridge/v1 wire frame.
//
// Wire layout (big-endian):
//   [0..3]   Magic: "RBG1" (4 bytes)
//   [4]      VersionMajor (uint8 = 1)
//   [5]      VersionMinor (uint8 = 0)
//   [6]      FrameType (uint8)
//   [7]      Flags (uint8)
//   [8..15]  CorrelationID (uint64)
//   [16..19] MetaLen (uint32)
//   [20..23] PayloadLen (uint32)
//   [24..24+MetaLen]                 UTF-8 JSON metadata
//   [24+MetaLen..24+MetaLen+Payload] Raw payload bytes
type Frame struct {
	VersionMajor  uint8
	VersionMinor  uint8
	Type          FrameType
	Flags         uint8
	CorrelationID uint64
	Meta          []byte
	Payload       []byte
}

// EncodeFrame validates bounds and writes f atomically to w.
func EncodeFrame(w io.Writer, f *Frame, maxMeta, maxPayload uint32) error {
	raw, err := EncodeFrameBytes(f, maxMeta, maxPayload)
	if err != nil {
		return err
	}
	_, err = w.Write(raw)
	return err
}

// EncodeFrameBytes serializes f into a contiguous wire byte slice after checking size bounds.
func EncodeFrameBytes(f *Frame, maxMeta, maxPayload uint32) ([]byte, error) {
	if f == nil {
		return nil, &BridgeError{
			Category: CategoryUpstreamProtocolError,
			Code:     "NIL_FRAME",
			Stage:    StageBeforeWrite,
			Message:  "cannot encode nil Frame",
			Cause:    ErrMalformedFrame,
		}
	}
	if !f.Type.valid() {
		return nil, &BridgeError{
			Category: CategoryUpstreamProtocolError,
			Code:     "INVALID_FRAME_TYPE",
			Stage:    StageBeforeWrite,
			Message:  fmt.Sprintf("invalid frame type 0x%02x", uint8(f.Type)),
			Cause:    ErrMalformedFrame,
		}
	}
	if maxMeta == 0 {
		maxMeta = DefaultMaxMetaBytes
	}
	if maxPayload == 0 {
		maxPayload = DefaultMaxPayloadBytes
	}
	if uint64(len(f.Meta)) > uint64(maxMeta) {
		return nil, &BridgeError{
			Category: CategoryPolicyRejected,
			Code:     "META_TOO_LARGE",
			Stage:    StageBeforeWrite,
			Message:  fmt.Sprintf("frame metadata (%d bytes) exceeds maxMeta (%d bytes)", len(f.Meta), maxMeta),
			Cause:    ErrFrameTooLarge,
		}
	}
	if uint64(len(f.Payload)) > uint64(maxPayload) {
		return nil, &BridgeError{
			Category: CategoryPolicyRejected,
			Code:     "PAYLOAD_TOO_LARGE",
			Stage:    StageBeforeWrite,
			Message:  fmt.Sprintf("frame payload (%d bytes) exceeds maxPayload (%d bytes)", len(f.Payload), maxPayload),
			Cause:    ErrFrameTooLarge,
		}
	}

	maj := f.VersionMajor
	if maj == 0 {
		maj = WireMajorVersion
	}
	total := WireHeaderSize + len(f.Meta) + len(f.Payload)
	out := make([]byte, total)
	copy(out[0:4], WireMagicBytes[:])
	out[4] = maj
	out[5] = f.VersionMinor
	out[6] = uint8(f.Type)
	out[7] = f.Flags
	binary.BigEndian.PutUint64(out[8:16], f.CorrelationID)
	binary.BigEndian.PutUint32(out[16:20], uint32(len(f.Meta)))
	binary.BigEndian.PutUint32(out[20:24], uint32(len(f.Payload)))
	copy(out[WireHeaderSize:WireHeaderSize+len(f.Meta)], f.Meta)
	copy(out[WireHeaderSize+len(f.Meta):], f.Payload)
	return out, nil
}

// DecodeFrame reads and validates a single rawgo.bridge/v1 frame from r, enforcing header
// magic, major version compatibility, and strict metadata/payload length bounds BEFORE allocating.
func DecodeFrame(r io.Reader, maxMeta, maxPayload uint32) (*Frame, error) {
	if maxMeta == 0 {
		maxMeta = DefaultMaxMetaBytes
	}
	if maxPayload == 0 {
		maxPayload = DefaultMaxPayloadBytes
	}

	var hdr [WireHeaderSize]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return nil, err
	}
	if !bytes.Equal(hdr[0:4], WireMagicBytes[:]) {
		return nil, &BridgeError{
			Category: CategoryIncompatibleContract,
			Code:     "BAD_WIRE_MAGIC",
			Stage:    StageBeforeWrite,
			Message:  fmt.Sprintf("invalid wire magic %q (expected %q)", hdr[0:4], WireMagicBytes[:]),
			Cause:    ErrIncompatiblePeer,
		}
	}

	verMaj := hdr[4]
	verMin := hdr[5]
	if verMaj != WireMajorVersion {
		return nil, &BridgeError{
			Category: CategoryIncompatibleContract,
			Code:     "UNSUPPORTED_WIRE_VERSION",
			Stage:    StageBeforeWrite,
			Message:  fmt.Sprintf("unsupported rawgo.bridge wire major version %d.%d (supported %d.x)", verMaj, verMin, WireMajorVersion),
			Cause:    ErrIncompatiblePeer,
		}
	}

	ft := FrameType(hdr[6])
	if !ft.valid() {
		return nil, &BridgeError{
			Category: CategoryUpstreamProtocolError,
			Code:     "UNKNOWN_FRAME_TYPE",
			Stage:    StageBeforeWrite,
			Message:  fmt.Sprintf("unknown frame type 0x%02x", hdr[6]),
			Cause:    ErrMalformedFrame,
		}
	}

	flags := hdr[7]
	corrID := binary.BigEndian.Uint64(hdr[8:16])
	metaLen := binary.BigEndian.Uint32(hdr[16:20])
	payloadLen := binary.BigEndian.Uint32(hdr[20:24])

	if metaLen > maxMeta {
		return nil, &BridgeError{
			Category:      CategoryUpstreamProtocolError,
			Code:          "REMOTE_META_TOO_LARGE",
			Stage:         StageBeforeWrite,
			CorrelationID: corrID,
			Message:       fmt.Sprintf("peer frame metadata length %d exceeds limit %d", metaLen, maxMeta),
			Cause:         ErrFrameTooLarge,
		}
	}
	if payloadLen > maxPayload {
		return nil, &BridgeError{
			Category:      CategoryUpstreamProtocolError,
			Code:          "REMOTE_PAYLOAD_TOO_LARGE",
			Stage:         StageBeforeWrite,
			CorrelationID: corrID,
			Message:       fmt.Sprintf("peer frame payload length %d exceeds limit %d", payloadLen, maxPayload),
			Cause:         ErrFrameTooLarge,
		}
	}

	var meta []byte
	if metaLen > 0 {
		meta = make([]byte, metaLen)
		if _, err := io.ReadFull(r, meta); err != nil {
			return nil, &BridgeError{
				Category:      CategoryUpstreamProtocolError,
				Code:          "TRUNCATED_META",
				Stage:         StageBeforeWrite,
				CorrelationID: corrID,
				Message:       "unexpected EOF reading frame metadata",
				Cause:         err,
			}
		}
	}

	var payload []byte
	if payloadLen > 0 {
		payload = make([]byte, payloadLen)
		if _, err := io.ReadFull(r, payload); err != nil {
			return nil, &BridgeError{
				Category:      CategoryUpstreamProtocolError,
				Code:          "TRUNCATED_PAYLOAD",
				Stage:         StageBeforeWrite,
				CorrelationID: corrID,
				Message:       "unexpected EOF reading frame payload",
				Cause:         err,
			}
		}
	}

	return &Frame{
		VersionMajor:  verMaj,
		VersionMinor:  verMin,
		Type:          ft,
		Flags:         flags,
		CorrelationID: corrID,
		Meta:          meta,
		Payload:       payload,
	}, nil
}

// DecodeFrameBytes decodes a single Frame from an in-memory byte slice, verifying exact framing.
func DecodeFrameBytes(raw []byte, maxMeta, maxPayload uint32) (*Frame, error) {
	r := bytes.NewReader(raw)
	f, err := DecodeFrame(r, maxMeta, maxPayload)
	if err != nil {
		return nil, err
	}
	if r.Len() != 0 {
		return nil, &BridgeError{
			Category: CategoryUpstreamProtocolError,
			Code:     "TRAILING_FRAME_BYTES",
			Stage:    StageBeforeWrite,
			Message:  fmt.Sprintf("%d unexpected trailing bytes after frame", r.Len()),
			Cause:    ErrMalformedFrame,
		}
	}
	return f, nil
}

func marshalMeta(v any) ([]byte, error) {
	if v == nil {
		return nil, nil
	}
	return json.Marshal(v)
}
