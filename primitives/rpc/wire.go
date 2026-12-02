package rpc

import (
	"bufio"
	"cmp"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"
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

type metaKV struct {
	norm string
	raw  string
	val  string
}

var (
	wireBufioReaderPool sync.Pool
	wireFrameBufPool    sync.Pool
	wireHdrScratchPool  = sync.Pool{
		New: func() any {
			var b [4096]byte
			return &b
		},
	}
	wireHdr36Pool = sync.Pool{
		New: func() any {
			var b [RPCHeaderSize]byte
			return &b
		},
	}
)

func acquireWireBufioReader(r io.Reader) *bufio.Reader {
	if v := wireBufioReaderPool.Get(); v != nil {
		br := v.(*bufio.Reader)
		br.Reset(r)
		return br
	}
	return bufio.NewReaderSize(r, 32*1024)
}

func releaseWireBufioReader(br *bufio.Reader) {
	if br == nil {
		return
	}
	br.Reset(nil)
	wireBufioReaderPool.Put(br)
}

func releaseWireFrameBuf(bp *[]byte) {
	if bp == nil || cap(*bp) > 64*1024 {
		return
	}
	*bp = (*bp)[:0]
	wireFrameBufPool.Put(bp)
}

func fillAndValidateHeaderPairs(service, method, version string, md Metadata, lim Limits, dst []metaKV) (int, int, error) {
	if len(service) > 255 || len(method) > 255 || len(version) > 255 {
		return 0, 0, &RPCError{
			Code:    CodeInvalidArgument,
			Message: "service, method, or version exceeds 255 bytes",
			Cause:   ErrInvalidRegistration,
		}
	}
	if len(md) > lim.MaxMetadataEntries {
		return 0, 0, &RPCError{
			Code:    CodeMessageTooLarge,
			Message: fmt.Sprintf("metadata entry count %d exceeds limit %d", len(md), lim.MaxMetadataEntries),
			Cause:   ErrMessageTooLarge,
		}
	}
	if len(service) == 0 && len(method) == 0 && len(version) == 0 && len(md) == 0 {
		return 0, 0, nil
	}

	metaBytes := 0
	n := 0
	for rawKey, val := range md {
		trimmedKey := trimASCIIWhitespace(rawKey)
		if !IsValidMetadataKey(trimmedKey) {
			return 0, 0, &RPCError{
				Code:    CodeInvalidArgument,
				Message: fmt.Sprintf("invalid metadata key %q", rawKey),
				Cause:   ErrInvalidMetadata,
			}
		}
		normKey := lowerASCIIIfNeeded(trimmedKey)
		if len(normKey) > lim.MaxMetadataKeyBytes {
			return 0, 0, &RPCError{
				Code:    CodeMessageTooLarge,
				Message: fmt.Sprintf("metadata key %q length %d exceeds limit %d", normKey, len(normKey), lim.MaxMetadataKeyBytes),
				Cause:   ErrMessageTooLarge,
			}
		}
		if len(val) > lim.MaxMetadataValueBytes {
			return 0, 0, &RPCError{
				Code:    CodeMessageTooLarge,
				Message: fmt.Sprintf("metadata value for %q length %d exceeds limit %d", normKey, len(val), lim.MaxMetadataValueBytes),
				Cause:   ErrMessageTooLarge,
			}
		}
		if !IsValidMetadataValue(val) {
			return 0, 0, &RPCError{
				Code:    CodeInvalidArgument,
				Message: fmt.Sprintf("invalid UTF-8 or control characters in metadata value for %q", normKey),
				Cause:   ErrInvalidMetadata,
			}
		}
		metaBytes += 4 + len(normKey) + len(val)
		if metaBytes > lim.MaxHeaderBytes {
			return 0, 0, &RPCError{
				Code:    CodeMessageTooLarge,
				Message: fmt.Sprintf("total metadata size %d exceeds MaxHeaderBytes %d", metaBytes, lim.MaxHeaderBytes),
				Cause:   ErrMessageTooLarge,
			}
		}
		dst[n] = metaKV{norm: normKey, raw: rawKey, val: val}
		n++
	}

	pairs := dst[:n]
	if n > 1 {
		if n <= 8 {
			for i := 1; i < n; i++ {
				cur := pairs[i]
				j := i - 1
				for j >= 0 && pairs[j].norm > cur.norm {
					pairs[j+1] = pairs[j]
					j--
				}
				pairs[j+1] = cur
			}
		} else {
			slices.SortFunc(pairs, func(a, b metaKV) int {
				return cmp.Compare(a.norm, b.norm)
			})
		}
		for i := 1; i < n; i++ {
			if pairs[i].norm == pairs[i-1].norm && pairs[i].raw != pairs[i-1].raw {
				return 0, 0, &RPCError{
					Code:    CodeProtocolError,
					Message: fmt.Sprintf("duplicate case-insensitive metadata key %q and %q", pairs[i-1].raw, pairs[i].raw),
					Cause:   ErrDuplicateMetadataKey,
				}
			}
		}
	}

	totalLen := 1 + len(service) + 1 + len(method) + 1 + len(version) + 2 + metaBytes
	if totalLen > lim.MaxHeaderBytes {
		return 0, 0, &RPCError{
			Code:    CodeMessageTooLarge,
			Message: fmt.Sprintf("encoded header block (%d bytes) exceeds MaxHeaderBytes (%d)", totalLen, lim.MaxHeaderBytes),
			Cause:   ErrMessageTooLarge,
		}
	}
	return totalLen, n, nil
}

func writeHeaderBlockInto(dst []byte, service, method, version string, pairs []metaKV) {
	off := 0
	dst[off] = uint8(len(service))
	off++
	copy(dst[off:], service)
	off += len(service)

	dst[off] = uint8(len(method))
	off++
	copy(dst[off:], method)
	off += len(method)

	dst[off] = uint8(len(version))
	off++
	copy(dst[off:], version)
	off += len(version)

	binary.BigEndian.PutUint16(dst[off:off+2], uint16(len(pairs)))
	off += 2

	for i := range pairs {
		k := pairs[i].norm
		v := pairs[i].val
		binary.BigEndian.PutUint16(dst[off:off+2], uint16(len(k)))
		off += 2
		copy(dst[off:], k)
		off += len(k)
		binary.BigEndian.PutUint16(dst[off:off+2], uint16(len(v)))
		off += 2
		copy(dst[off:], v)
		off += len(v)
	}
}

func isValidMetadataKeyBytes(b []byte) (valid bool, hasUpper bool) {
	if len(b) == 0 {
		return false, false
	}
	for i := 0; i < len(b); i++ {
		ch := b[i]
		if ch >= 'a' && ch <= 'z' {
			continue
		}
		if ch >= 'A' && ch <= 'Z' {
			hasUpper = true
			continue
		}
		if (ch >= '0' && ch <= '9') || ch == '-' || ch == '_' || ch == '.' {
			continue
		}
		return false, false
	}
	return true, hasUpper
}

func isValidMetadataValueBytes(b []byte) bool {
	if !utf8.Valid(b) {
		return false
	}
	for i := 0; i < len(b); i++ {
		ch := b[i]
		if (ch < 0x20 && ch != '\t') || ch == 0x7f {
			return false
		}
	}
	return true
}

func internCanonicalMetaKey(b []byte) (string, bool) {
	switch len(b) {
	case 11:
		if string(b) == MetaKeyTraceParent {
			return MetaKeyTraceParent, true
		}
	case 13:
		if string(b) == MetaKeyAuthToken {
			return MetaKeyAuthToken, true
		}
	case 14:
		if string(b) == MetaKeyCorrelationID {
			return MetaKeyCorrelationID, true
		}
		if string(b) == MetaKeyCallerService {
			return MetaKeyCallerService, true
		}
		if string(b) == MetaKeyDeprecated {
			return MetaKeyDeprecated, true
		}
	case 15:
		if string(b) == MetaKeyIdempotencyKey {
			return MetaKeyIdempotencyKey, true
		}
	case 22:
		if string(b) == MetaKeyNegotiatedVersion {
			return MetaKeyNegotiatedVersion, true
		}
	case 23:
		if string(b) == MetaKeyIdempotentReplay {
			return MetaKeyIdempotentReplay, true
		}
	}
	return "", false
}

func sliceHeaderStr(block []byte, blockStr string, useBacking bool, start, end int) string {
	if start == end {
		return ""
	}
	if end-start == 2 && block[start] == 'v' && block[start+1] == '1' {
		return "v1"
	}
	if useBacking {
		return blockStr[start:end]
	}
	return string(block[start:end])
}

// EncodeHeaderBlock serializes Service, Method, Version, and sorted Metadata into the
// deterministic variable-length HeaderBlock format.
func EncodeHeaderBlock(service, method, version string, md Metadata, lim Limits) ([]byte, error) {
	lim = lim.normalized()
	var stackPairs [8]metaKV
	var dst []metaKV
	if len(md) <= len(stackPairs) {
		dst = stackPairs[:]
	} else if len(md) <= lim.MaxMetadataEntries {
		dst = make([]metaKV, len(md))
	}
	hdrLen, pairCount, err := fillAndValidateHeaderPairs(service, method, version, md, lim, dst)
	if err != nil || hdrLen == 0 {
		return nil, err
	}
	buf := make([]byte, hdrLen)
	writeHeaderBlockInto(buf, service, method, version, dst[:pairCount])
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

	// Single string backing for all non-interned strings when header block fits in 1 KiB.
	var blockStr string
	useBacking := len(block) <= 1024
	if useBacking {
		blockStr = string(block)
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
	service = sliceHeaderStr(block, blockStr, useBacking, off, off+sLen)
	off += sLen

	if off+1 > len(block) {
		return "", "", "", nil, &RPCError{Code: CodeProtocolError, Message: "truncated method length in header block", Cause: ErrProtocolError}
	}
	mLen := int(block[off])
	off++
	if off+mLen > len(block) {
		return "", "", "", nil, &RPCError{Code: CodeProtocolError, Message: "truncated method string in header block", Cause: ErrProtocolError}
	}
	method = sliceHeaderStr(block, blockStr, useBacking, off, off+mLen)
	off += mLen

	if off+1 > len(block) {
		return "", "", "", nil, &RPCError{Code: CodeProtocolError, Message: "truncated version length in header block", Cause: ErrProtocolError}
	}
	vLen := int(block[off])
	off++
	if off+vLen > len(block) {
		return "", "", "", nil, &RPCError{Code: CodeProtocolError, Message: "truncated version string in header block", Cause: ErrProtocolError}
	}
	version = sliceHeaderStr(block, blockStr, useBacking, off, off+vLen)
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
		keyBytes := block[off : off+kLen]
		kStart, kEnd := off, off+kLen
		off += kLen

		validKey, hasUpper := isValidMetadataKeyBytes(keyBytes)
		if !validKey {
			return "", "", "", nil, &RPCError{
				Code:    CodeProtocolError,
				Message: fmt.Sprintf("invalid metadata key %q", string(keyBytes)),
				Cause:   ErrInvalidMetadata,
			}
		}
		var normKey string
		if !hasUpper {
			if interned, ok := internCanonicalMetaKey(keyBytes); ok {
				normKey = interned
			} else {
				normKey = sliceHeaderStr(block, blockStr, useBacking, kStart, kEnd)
			}
		} else {
			normKey = strings.ToLower(sliceHeaderStr(block, blockStr, useBacking, kStart, kEnd))
		}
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
		valBytes := block[off : off+valLen]
		vStart, vEnd := off, off+valLen
		off += valLen
		if !isValidMetadataValueBytes(valBytes) {
			return "", "", "", nil, &RPCError{
				Code:    CodeProtocolError,
				Message: fmt.Sprintf("invalid metadata value for key %q", normKey),
				Cause:   ErrInvalidMetadata,
			}
		}
		var val string
		if valLen == 4 && string(valBytes) == "true" {
			val = "true"
		} else if valLen == 5 && string(valBytes) == "false" {
			val = "false"
		} else {
			val = sliceHeaderStr(block, blockStr, useBacking, vStart, vEnd)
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

func encodeWireFrameInternal(f WireFrame, lim Limits, maxPayloadBytes int, usePool bool) ([]byte, *[]byte, error) {
	lim = lim.normalized()
	if maxPayloadBytes <= 0 {
		maxPayloadBytes = lim.MaxRequestBytes
	}
	ver := f.WireVersion
	if ver == 0 {
		ver = WireVersion1
	}
	if ver != WireVersion1 {
		return nil, nil, &RPCError{
			Code:    CodeUnsupportedVersion,
			Message: fmt.Sprintf("unsupported wire version %d", ver),
			Cause:   ErrUnsupportedVersion,
		}
	}
	if !isValidFrameType(f.FrameType) {
		return nil, nil, &RPCError{
			Code:    CodeProtocolError,
			Message: fmt.Sprintf("invalid frame type %d", f.FrameType),
			Cause:   ErrProtocolError,
		}
	}
	if f.Flags&^MaxValidFlagBit != 0 {
		return nil, nil, &RPCError{
			Code:    CodeProtocolError,
			Message: fmt.Sprintf("unsupported wire flags 0x%02x", f.Flags),
			Cause:   ErrProtocolError,
		}
	}
	if len(f.Payload) > maxPayloadBytes {
		return nil, nil, &RPCError{
			Code:    CodeMessageTooLarge,
			Message: fmt.Sprintf("payload size %d exceeds maximum %d bytes", len(f.Payload), maxPayloadBytes),
			Cause:   ErrMessageTooLarge,
		}
	}

	var stackPairs [8]metaKV
	var pairBuf []metaKV
	if len(f.Metadata) <= len(stackPairs) {
		pairBuf = stackPairs[:]
	} else if len(f.Metadata) <= lim.MaxMetadataEntries {
		pairBuf = make([]metaKV, len(f.Metadata))
	}
	hdrBlockLen, pairCount, err := fillAndValidateHeaderPairs(f.Service, f.Method, f.Version, f.Metadata, lim, pairBuf)
	if err != nil {
		return nil, nil, err
	}
	pairs := pairBuf[:pairCount]

	totalLen := RPCHeaderSize + hdrBlockLen + len(f.Payload)
	var out []byte
	var pooledPtr *[]byte
	if usePool && totalLen <= 64*1024 {
		if v := wireFrameBufPool.Get(); v != nil {
			bp := v.(*[]byte)
			if cap(*bp) >= totalLen {
				out = (*bp)[:totalLen]
				pooledPtr = bp
			} else {
				wireFrameBufPool.Put(bp)
			}
		}
		if out == nil {
			allocCap := max(totalLen, 512)
			s := make([]byte, totalLen, allocCap)
			out = s
			pooledPtr = &s
		}
	} else {
		out = make([]byte, totalLen)
	}

	out[0] = WireMagic0
	out[1] = WireMagic1
	out[2] = ver
	out[3] = uint8(f.FrameType)
	out[4] = f.Flags
	out[5] = f.CodecID
	binary.BigEndian.PutUint16(out[6:8], uint16(f.StatusCode))
	binary.BigEndian.PutUint64(out[8:16], f.CallID)
	binary.BigEndian.PutUint64(out[16:24], f.TimeoutMicros)
	binary.BigEndian.PutUint16(out[24:26], uint16(hdrBlockLen))
	binary.BigEndian.PutUint16(out[26:28], 0) // Reserved = 0
	binary.BigEndian.PutUint32(out[28:32], uint32(len(f.Payload)))

	if hdrBlockLen > 0 {
		writeHeaderBlockInto(out[RPCHeaderSize:RPCHeaderSize+hdrBlockLen], f.Service, f.Method, f.Version, pairs)
	}
	copy(out[RPCHeaderSize+hdrBlockLen:], f.Payload)

	// Compute CRC32C over header bytes 0..31 + HeaderBlock + Payload.
	crc := crc32.Update(0, castagnoliTable, out[0:32])
	if totalLen > RPCHeaderSize {
		crc = crc32.Update(crc, castagnoliTable, out[RPCHeaderSize:])
	}
	binary.BigEndian.PutUint32(out[32:36], crc)
	return out, pooledPtr, nil
}

// EncodeWireFrame encodes f into its complete binary wire representation (36-byte header + HeaderBlock + Payload).
func EncodeWireFrame(f WireFrame, lim Limits, maxPayloadBytes int) ([]byte, error) {
	out, _, err := encodeWireFrameInternal(f, lim, maxPayloadBytes, false)
	return out, err
}

func encodeWireFramePooled(f WireFrame, lim Limits, maxPayloadBytes int) ([]byte, *[]byte, error) {
	return encodeWireFrameInternal(f, lim, maxPayloadBytes, true)
}

// ReadWireFrame reads, validates, and decodes a single WireFrame from r, validating all
// lengths against lim and maxPayloadBytes BEFORE allocating HeaderBlock or Payload buffers.
func ReadWireFrame(r io.Reader, lim Limits, maxPayloadBytes int) (WireFrame, error) {
	lim = lim.normalized()
	if maxPayloadBytes <= 0 {
		maxPayloadBytes = lim.MaxRequestBytes
	}

	hdrPtr := wireHdr36Pool.Get().(*[RPCHeaderSize]byte)
	defer wireHdr36Pool.Put(hdrPtr)
	n, err := io.ReadFull(r, hdrPtr[:])
	hdr := *hdrPtr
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

	var (
		pooledHdrPtr *[4096]byte
		hdrBlock     []byte
	)
	if hdrBlockLen > 0 {
		if hdrBlockLen <= 4096 {
			pooledHdrPtr = wireHdrScratchPool.Get().(*[4096]byte)
			hdrBlock = pooledHdrPtr[:hdrBlockLen]
			defer wireHdrScratchPool.Put(pooledHdrPtr)
		} else {
			hdrBlock = make([]byte, hdrBlockLen)
		}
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
