package rpc

import (
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"sort"
)

// Wire protocol constants for RawGo-RPC Wire Protocol v1.
const (
	WireMagic0      byte  = 0x52 // 'R'
	WireMagic1      byte  = 0x52 // 'R'
	WireVersion1    uint8 = 0x01
	RPCHeaderSize   int   = 36
	MaxValidFlagBit uint8 = 0x1F
)

// FrameType identifies the message type in the 36-byte RawGo-RPC binary header.
type FrameType uint8

const (
	FrameRequest  FrameType = 1
	FrameResponse FrameType = 2
	FrameCancel   FrameType = 3
	FramePing     FrameType = 4
	FramePong     FrameType = 5
	FrameGoAway   FrameType = 6
	FrameAck      FrameType = 7
)

func (ft FrameType) String() string {
	switch ft {
	case FrameRequest:
		return "REQUEST"
	case FrameResponse:
		return "RESPONSE"
	case FrameCancel:
		return "CANCEL"
	case FramePing:
		return "PING"
	case FramePong:
		return "PONG"
	case FrameGoAway:
		return "GOAWAY"
	case FrameAck:
		return "ACK"
	default:
		return fmt.Sprintf("UNKNOWN_FRAME_%d", uint8(ft))
	}
}

// FrameFlags bitmask constants in byte offset 4 of the binary header.
const (
	FlagCompressedGzip uint8 = 1 << 0 // 0x01: Payload is gzip-compressed
	FlagError          uint8 = 1 << 1 // 0x02: Response payload is WireErrorEnvelope
	FlagIdempotent     uint8 = 1 << 2 // 0x04: Request is marked idempotent by caller
	FlagAckRequested   uint8 = 1 << 3 // 0x08: Caller requests immediate FrameAck upon admission
	FlagDeadlineSet    uint8 = 1 << 4 // 0x10: TimeoutMicros carries an active positive deadline budget
)

// Standard HTTP transport header names for RawGo-RPC HTTP mapping.
const (
	HeaderWireVersion       = "X-Rawgo-Rpc-Wire-Version"
	HeaderContractVersion   = "X-Rawgo-Rpc-Contract-Version"
	HeaderNegotiatedVersion = "X-Rawgo-Rpc-Negotiated-Version"
	HeaderCallID            = "X-Rawgo-Rpc-Call-Id"
	HeaderTimeoutMicros     = "X-Rawgo-Rpc-Timeout-Us"
	HeaderDeadlineUnixMs    = "X-Rawgo-Rpc-Deadline-Unix-Ms"
	HeaderIdempotencyKey    = "X-Rawgo-Rpc-Idempotency-Key"
	HeaderIdempotent        = "X-Rawgo-Rpc-Idempotent"
	HeaderCorrelationID     = "X-Rawgo-Rpc-Correlation-Id"
	HeaderErrorCode         = "X-Rawgo-Rpc-Error-Code"
	HeaderMetaPrefix        = "X-Rawgo-Rpc-Meta-"
)

var castagnoliTable = crc32.MakeTable(crc32.Castagnoli)

// WireFrame represents a complete RawGo-RPC v1 binary frame.
type WireFrame struct {
	WireVersion   uint8
	FrameType     FrameType
	Flags         uint8
	CodecID       uint8
	StatusCode    ErrorCode
	CallID        uint64
	TimeoutMicros uint64
	Service       string
	Method        string
	Version       string
	Metadata      Metadata
	Payload       []byte
}

func isValidFrameType(ft FrameType) bool {
	return ft >= FrameRequest && ft <= FrameAck
}

// EncodeHeaderBlock serializes Service, Method, Version, and sorted Metadata into the
// deterministic variable-length HeaderBlock format.
func EncodeHeaderBlock(service, method, version string, md Metadata, lim Limits) ([]byte, error) {
	lim = lim.normalized()
	if len(service) > 255 || len(method) > 255 || len(version) > 255 {
		return nil, &RPCError{
			Code:    CodeInvalidArgument,
			Message: "service, method, or version exceeds 255 bytes",
			Cause:   ErrInvalidRegistration,
		}
	}
	if err := ValidateMetadata(md, lim); err != nil {
		return nil, err
	}
	if len(service) == 0 && len(method) == 0 && len(version) == 0 && len(md) == 0 {
		return nil, nil
	}

	keys := make([]string, 0, len(md))
	normMap := make(map[string]string, len(md))
	metaBytes := 0
	for k, v := range md {
		nk := NormalizeMetadataKey(k)
		keys = append(keys, nk)
		normMap[nk] = v
		metaBytes += 4 + len(nk) + len(v)
	}
	sort.Strings(keys)

	totalLen := 1 + len(service) + 1 + len(method) + 1 + len(version) + 2 + metaBytes
	if totalLen > lim.MaxHeaderBytes {
		return nil, &RPCError{
			Code:    CodeMessageTooLarge,
			Message: fmt.Sprintf("encoded header block (%d bytes) exceeds MaxHeaderBytes (%d)", totalLen, lim.MaxHeaderBytes),
			Cause:   ErrMessageTooLarge,
		}
	}

	buf := make([]byte, totalLen)
	off := 0
	buf[off] = uint8(len(service))
	off++
	copy(buf[off:], service)
	off += len(service)

	buf[off] = uint8(len(method))
	off++
	copy(buf[off:], method)
	off += len(method)

	buf[off] = uint8(len(version))
	off++
	copy(buf[off:], version)
	off += len(version)

	binary.BigEndian.PutUint16(buf[off:off+2], uint16(len(keys)))
	off += 2

	for _, k := range keys {
		v := normMap[k]
		binary.BigEndian.PutUint16(buf[off:off+2], uint16(len(k)))
		off += 2
		copy(buf[off:], k)
		off += len(k)
		binary.BigEndian.PutUint16(buf[off:off+2], uint16(len(v)))
		off += 2
		copy(buf[off:], v)
		off += len(v)
	}
	return buf, nil
}

// DecodeHeaderBlock parses and validates a variable-length HeaderBlock.
func DecodeHeaderBlock(block []byte, lim Limits) (service, method, version string, md Metadata, err error) {
	lim = lim.normalized()
	if len(block) == 0 {
		return "", "", "", nil, nil
	}
	if len(block) > lim.MaxHeaderBytes {
		return "", "", "", nil, &RPCError{
			Code:    CodeMessageTooLarge,
			Message: fmt.Sprintf("header block length %d exceeds limit %d", len(block), lim.MaxHeaderBytes),
			Cause:   ErrMessageTooLarge,
		}
	}
	off := 0
	if off+1 > len(block) {
		return "", "", "", nil, &RPCError{Code: CodeProtocolError, Message: "truncated service length in header block", Cause: ErrProtocolError}
	}
	sLen := int(block[off])
	off++
	if off+sLen > len(block) {
		return "", "", "", nil, &RPCError{Code: CodeProtocolError, Message: "truncated service string in header block", Cause: ErrProtocolError}
	}
	service = string(block[off : off+sLen])
	off += sLen

	if off+1 > len(block) {
		return "", "", "", nil, &RPCError{Code: CodeProtocolError, Message: "truncated method length in header block", Cause: ErrProtocolError}
	}
	mLen := int(block[off])
	off++
	if off+mLen > len(block) {
		return "", "", "", nil, &RPCError{Code: CodeProtocolError, Message: "truncated method string in header block", Cause: ErrProtocolError}
	}
	method = string(block[off : off+mLen])
	off += mLen

	if off+1 > len(block) {
		return "", "", "", nil, &RPCError{Code: CodeProtocolError, Message: "truncated version length in header block", Cause: ErrProtocolError}
	}
	vLen := int(block[off])
	off++
	if off+vLen > len(block) {
		return "", "", "", nil, &RPCError{Code: CodeProtocolError, Message: "truncated version string in header block", Cause: ErrProtocolError}
	}
	version = string(block[off : off+vLen])
	off += vLen

	if off+2 > len(block) {
		return "", "", "", nil, &RPCError{Code: CodeProtocolError, Message: "truncated metadata count in header block", Cause: ErrProtocolError}
	}
	metaCount := int(binary.BigEndian.Uint16(block[off : off+2]))
	off += 2

	if metaCount > lim.MaxMetadataEntries {
		return "", "", "", nil, &RPCError{
			Code:    CodeMessageTooLarge,
			Message: fmt.Sprintf("metadata entry count %d exceeds limit %d", metaCount, lim.MaxMetadataEntries),
			Cause:   ErrMessageTooLarge,
		}
	}
	if metaCount > 0 {
		md = make(Metadata, metaCount)
	}
	for i := 0; i < metaCount; i++ {
		if off+2 > len(block) {
			return "", "", "", nil, &RPCError{Code: CodeProtocolError, Message: "truncated metadata key length", Cause: ErrProtocolError}
		}
		kLen := int(binary.BigEndian.Uint16(block[off : off+2]))
		off += 2
		if kLen == 0 || kLen > lim.MaxMetadataKeyBytes {
			return "", "", "", nil, &RPCError{
				Code:    CodeMessageTooLarge,
				Message: fmt.Sprintf("invalid metadata key length %d", kLen),
				Cause:   ErrMessageTooLarge,
			}
		}
		if off+kLen > len(block) {
			return "", "", "", nil, &RPCError{Code: CodeProtocolError, Message: "truncated metadata key bytes", Cause: ErrProtocolError}
		}
		rawKey := string(block[off : off+kLen])
		off += kLen
		if !IsValidMetadataKey(rawKey) {
			return "", "", "", nil, &RPCError{
				Code:    CodeProtocolError,
				Message: fmt.Sprintf("invalid metadata key %q", rawKey),
				Cause:   ErrInvalidMetadata,
			}
		}
		normKey := NormalizeMetadataKey(rawKey)
		if _, exists := md[normKey]; exists {
			return "", "", "", nil, &RPCError{
				Code:    CodeProtocolError,
				Message: fmt.Sprintf("duplicate metadata key %q in wire header", normKey),
				Cause:   ErrDuplicateMetadataKey,
			}
		}

		if off+2 > len(block) {
			return "", "", "", nil, &RPCError{Code: CodeProtocolError, Message: "truncated metadata value length", Cause: ErrProtocolError}
		}
		valLen := int(binary.BigEndian.Uint16(block[off : off+2]))
		off += 2
		if valLen > lim.MaxMetadataValueBytes {
			return "", "", "", nil, &RPCError{
				Code:    CodeMessageTooLarge,
				Message: fmt.Sprintf("metadata value length %d exceeds limit %d", valLen, lim.MaxMetadataValueBytes),
				Cause:   ErrMessageTooLarge,
			}
		}
		if off+valLen > len(block) {
			return "", "", "", nil, &RPCError{Code: CodeProtocolError, Message: "truncated metadata value bytes", Cause: ErrProtocolError}
		}
		val := string(block[off : off+valLen])
		off += valLen
		if !IsValidMetadataValue(val) {
			return "", "", "", nil, &RPCError{
				Code:    CodeProtocolError,
				Message: fmt.Sprintf("invalid metadata value for key %q", normKey),
				Cause:   ErrInvalidMetadata,
			}
		}
		md[normKey] = val
	}

	if off != len(block) {
		return "", "", "", nil, &RPCError{
			Code:    CodeProtocolError,
			Message: fmt.Sprintf("trailing bytes in header block (%d extra bytes)", len(block)-off),
			Cause:   ErrProtocolError,
		}
	}
	return service, method, version, md, nil
}

// EncodeWireFrame encodes f into its complete binary wire representation (36-byte header + HeaderBlock + Payload).
func EncodeWireFrame(f WireFrame, lim Limits, maxPayloadBytes int) ([]byte, error) {
	lim = lim.normalized()
	if maxPayloadBytes <= 0 {
		maxPayloadBytes = lim.MaxRequestBytes
	}
	ver := f.WireVersion
	if ver == 0 {
		ver = WireVersion1
	}
	if ver != WireVersion1 {
		return nil, &RPCError{
			Code:    CodeUnsupportedVersion,
			Message: fmt.Sprintf("unsupported wire version %d", ver),
			Cause:   ErrUnsupportedVersion,
		}
	}
	if !isValidFrameType(f.FrameType) {
		return nil, &RPCError{
			Code:    CodeProtocolError,
			Message: fmt.Sprintf("invalid frame type %d", f.FrameType),
			Cause:   ErrProtocolError,
		}
	}
	if f.Flags&^MaxValidFlagBit != 0 {
		return nil, &RPCError{
			Code:    CodeProtocolError,
			Message: fmt.Sprintf("unsupported wire flags 0x%02x", f.Flags),
			Cause:   ErrProtocolError,
		}
	}
	if len(f.Payload) > maxPayloadBytes {
		return nil, &RPCError{
			Code:    CodeMessageTooLarge,
			Message: fmt.Sprintf("payload size %d exceeds maximum %d bytes", len(f.Payload), maxPayloadBytes),
			Cause:   ErrMessageTooLarge,
		}
	}

	hdrBlock, err := EncodeHeaderBlock(f.Service, f.Method, f.Version, f.Metadata, lim)
	if err != nil {
		return nil, err
	}

	totalLen := RPCHeaderSize + len(hdrBlock) + len(f.Payload)
	out := make([]byte, totalLen)
	out[0] = WireMagic0
	out[1] = WireMagic1
	out[2] = ver
	out[3] = uint8(f.FrameType)
	out[4] = f.Flags
	out[5] = f.CodecID
	binary.BigEndian.PutUint16(out[6:8], uint16(f.StatusCode))
	binary.BigEndian.PutUint64(out[8:16], f.CallID)
	binary.BigEndian.PutUint64(out[16:24], f.TimeoutMicros)
	binary.BigEndian.PutUint16(out[24:26], uint16(len(hdrBlock)))
	binary.BigEndian.PutUint16(out[26:28], 0) // Reserved = 0
	binary.BigEndian.PutUint32(out[28:32], uint32(len(f.Payload)))

	copy(out[RPCHeaderSize:RPCHeaderSize+len(hdrBlock)], hdrBlock)
	copy(out[RPCHeaderSize+len(hdrBlock):], f.Payload)

	// Compute CRC32C over header bytes 0..31 + HeaderBlock + Payload.
	crc := crc32.Update(0, castagnoliTable, out[0:32])
	if len(hdrBlock) > 0 {
		crc = crc32.Update(crc, castagnoliTable, hdrBlock)
	}
	if len(f.Payload) > 0 {
		crc = crc32.Update(crc, castagnoliTable, f.Payload)
	}
	binary.BigEndian.PutUint32(out[32:36], crc)
	return out, nil
}

// ReadWireFrame reads, validates, and decodes a single WireFrame from r, validating all
// lengths against lim and maxPayloadBytes BEFORE allocating HeaderBlock or Payload buffers.
func ReadWireFrame(r io.Reader, lim Limits, maxPayloadBytes int) (WireFrame, error) {
	lim = lim.normalized()
	if maxPayloadBytes <= 0 {
		maxPayloadBytes = lim.MaxRequestBytes
	}

	var hdr [RPCHeaderSize]byte
	n, err := io.ReadFull(r, hdr[:])
	if err != nil {
		if errors.Is(err, io.EOF) && n == 0 {
			return WireFrame{}, io.EOF
		}
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return WireFrame{}, &RPCError{
				Code:    CodeProtocolError,
				Message: fmt.Sprintf("truncated frame header (read %d of %d bytes)", n, RPCHeaderSize),
				Cause:   ErrTruncatedFrame,
			}
		}
		return WireFrame{}, err
	}

	if hdr[0] != WireMagic0 || hdr[1] != WireMagic1 {
		return WireFrame{}, &RPCError{
			Code:    CodeProtocolError,
			Message: fmt.Sprintf("invalid wire magic [0x%02x, 0x%02x] (expected \"RR\")", hdr[0], hdr[1]),
			Cause:   ErrProtocolError,
		}
	}

	wireVer := hdr[2]
	frameType := FrameType(hdr[3])
	flags := hdr[4]
	codecID := hdr[5]
	statusCode := ErrorCode(binary.BigEndian.Uint16(hdr[6:8]))
	callID := binary.BigEndian.Uint64(hdr[8:16])
	timeoutMicros := binary.BigEndian.Uint64(hdr[16:24])
	hdrBlockLen := int(binary.BigEndian.Uint16(hdr[24:26]))
	reserved := binary.BigEndian.Uint16(hdr[26:28])
	payloadLen := int(binary.BigEndian.Uint32(hdr[28:32]))
	expectedCRC := binary.BigEndian.Uint32(hdr[32:36])

	if wireVer != WireVersion1 {
		return WireFrame{WireVersion: wireVer, CallID: callID}, &RPCError{
			Code:    CodeUnsupportedVersion,
			Message: fmt.Sprintf("unsupported wire protocol version %d (supported: %d)", wireVer, WireVersion1),
			CallID:  callID,
			Cause:   ErrUnsupportedVersion,
		}
	}
	if !isValidFrameType(frameType) {
		return WireFrame{CallID: callID}, &RPCError{
			Code:    CodeProtocolError,
			Message: fmt.Sprintf("invalid frame type %d", frameType),
			CallID:  callID,
			Cause:   ErrProtocolError,
		}
	}
	if flags&^MaxValidFlagBit != 0 {
		return WireFrame{CallID: callID}, &RPCError{
			Code:    CodeProtocolError,
			Message: fmt.Sprintf("unsupported wire flags 0x%02x", flags),
			CallID:  callID,
			Cause:   ErrProtocolError,
		}
	}
	if reserved != 0 {
		return WireFrame{CallID: callID}, &RPCError{
			Code:    CodeProtocolError,
			Message: fmt.Sprintf("non-zero reserved header field 0x%04x", reserved),
			CallID:  callID,
			Cause:   ErrProtocolError,
		}
	}
	if (frameType == FrameRequest || frameType == FrameResponse || frameType == FrameCancel || frameType == FrameAck) && callID == 0 {
		return WireFrame{}, &RPCError{
			Code:    CodeProtocolError,
			Message: fmt.Sprintf("frame type %s requires non-zero CallID", frameType.String()),
			Cause:   ErrProtocolError,
		}
	}
	if hdrBlockLen > lim.MaxHeaderBytes {
		return WireFrame{CallID: callID}, &RPCError{
			Code:    CodeMessageTooLarge,
			Message: fmt.Sprintf("header block length %d exceeds MaxHeaderBytes %d", hdrBlockLen, lim.MaxHeaderBytes),
			CallID:  callID,
			Cause:   ErrMessageTooLarge,
		}
	}
	if payloadLen > maxPayloadBytes {
		return WireFrame{CallID: callID}, &RPCError{
			Code:    CodeMessageTooLarge,
			Message: fmt.Sprintf("payload length %d exceeds maximum %d bytes", payloadLen, maxPayloadBytes),
			CallID:  callID,
			Cause:   ErrMessageTooLarge,
		}
	}

	var hdrBlock []byte
	if hdrBlockLen > 0 {
		hdrBlock = make([]byte, hdrBlockLen)
		if _, err := io.ReadFull(r, hdrBlock); err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				return WireFrame{CallID: callID}, &RPCError{
					Code:    CodeProtocolError,
					Message: "truncated frame header block",
					CallID:  callID,
					Cause:   ErrTruncatedFrame,
				}
			}
			return WireFrame{CallID: callID}, err
		}
	}

	var payload []byte
	if payloadLen > 0 {
		payload = make([]byte, payloadLen)
		if _, err := io.ReadFull(r, payload); err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				return WireFrame{CallID: callID}, &RPCError{
					Code:    CodeProtocolError,
					Message: "truncated frame payload",
					CallID:  callID,
					Cause:   ErrTruncatedFrame,
				}
			}
			return WireFrame{CallID: callID}, err
		}
	}

	crc := crc32.Update(0, castagnoliTable, hdr[0:32])
	if len(hdrBlock) > 0 {
		crc = crc32.Update(crc, castagnoliTable, hdrBlock)
	}
	if len(payload) > 0 {
		crc = crc32.Update(crc, castagnoliTable, payload)
	}
	if crc != expectedCRC {
		return WireFrame{CallID: callID}, &RPCError{
			Code:    CodeProtocolError,
			Message: fmt.Sprintf("frame CRC32C mismatch (got 0x%08x, expected 0x%08x)", crc, expectedCRC),
			CallID:  callID,
			Cause:   ErrCRCMismatch,
		}
	}

	svc, mth, ver, md, err := DecodeHeaderBlock(hdrBlock, lim)
	if err != nil {
		if re, ok := err.(*RPCError); ok {
			re.CallID = callID
		}
		return WireFrame{CallID: callID}, err
	}

	return WireFrame{
		WireVersion:   wireVer,
		FrameType:     frameType,
		Flags:         flags,
		CodecID:       codecID,
		StatusCode:    statusCode,
		CallID:        callID,
		TimeoutMicros: timeoutMicros,
		Service:       svc,
		Method:        mth,
		Version:       ver,
		Metadata:      md,
		Payload:       payload,
	}, nil
}
