package utcp

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"
)

// ErrorCode classifies TCP transport, framing, protocol, routing, security, and lifecycle failures.
type ErrorCode string

const (
	ErrCodeOK                 ErrorCode = ""
	ErrCodeFrameTooLarge      ErrorCode = "FRAME_TOO_LARGE"
	ErrCodeTruncatedFrame     ErrorCode = "TRUNCATED_FRAME"
	ErrCodeMalformedFrame     ErrorCode = "MALFORMED_FRAME"
	ErrCodeInvalidLength      ErrorCode = "INVALID_LENGTH"
	ErrCodeUnsupportedVersion ErrorCode = "UNSUPPORTED_VERSION"
	ErrCodeUnsupportedFlags   ErrorCode = "UNSUPPORTED_FLAGS"
	ErrCodeShortWrite         ErrorCode = "SHORT_WRITE"
	ErrCodeCorruptedConn      ErrorCode = "CORRUPTED_CONN"
	ErrCodeRouteConflict      ErrorCode = "ROUTE_CONFLICT"
	ErrCodeRouteNotFound      ErrorCode = "ROUTE_NOT_FOUND"
	ErrCodeBadRequest         ErrorCode = "BAD_REQUEST"
	ErrCodeUnauthorized       ErrorCode = "UNAUTHORIZED"
	ErrCodeForbidden          ErrorCode = "FORBIDDEN"
	ErrCodeRateLimited        ErrorCode = "RATE_LIMITED"
	ErrCodeOverloaded         ErrorCode = "OVERLOADED"
	ErrCodeQueueFull          ErrorCode = "QUEUE_FULL"
	ErrCodeTimeout            ErrorCode = "TIMEOUT"
	ErrCodeCancelled          ErrorCode = "CANCELLED"
	ErrCodeClosed             ErrorCode = "CLOSED"
	ErrCodeUncertainOutcome   ErrorCode = "UNCERTAIN_OUTCOME"
	ErrCodeHandshakeFailed    ErrorCode = "HANDSHAKE_FAILED"
	ErrCodeInternal           ErrorCode = "INTERNAL_ERROR"
)

// Standard sentinel errors for errors.Is classification.
var (
	ErrFrameTooLarge      = &TCPError{Code: ErrCodeFrameTooLarge, Message: "rawtcp: frame exceeds maximum allowed bytes"}
	ErrTruncatedFrame     = &TCPError{Code: ErrCodeTruncatedFrame, Message: "rawtcp: truncated frame before completion", Cause: io.ErrUnexpectedEOF}
	ErrMalformedFrame     = &TCPError{Code: ErrCodeMalformedFrame, Message: "rawtcp: malformed frame header or structure"}
	ErrInvalidLength      = &TCPError{Code: ErrCodeInvalidLength, Message: "rawtcp: invalid or overflowing frame length"}
	ErrUnsupportedVersion = &TCPError{Code: ErrCodeUnsupportedVersion, Message: "rawtcp: unsupported wire protocol version"}
	ErrUnsupportedFlags   = &TCPError{Code: ErrCodeUnsupportedFlags, Message: "rawtcp: unsupported wire protocol flags"}
	ErrShortWrite         = &TCPError{Code: ErrCodeShortWrite, Message: "rawtcp: partial frame write corrupted stream", Cause: io.ErrShortWrite}
	ErrCorruptedConn      = &TCPError{Code: ErrCodeCorruptedConn, Message: "rawtcp: connection protocol state is tainted/corrupted"}
	ErrRouteConflict      = &TCPError{Code: ErrCodeRouteConflict, Message: "rawtcp: conflicting route pattern registration"}
	ErrRouteNotFound      = &TCPError{Code: ErrCodeRouteNotFound, Message: "rawtcp: no matching route for message"}
	ErrBadRequest         = &TCPError{Code: ErrCodeBadRequest, Message: "rawtcp: invalid message payload or parameters"}
	ErrUnauthorized       = &TCPError{Code: ErrCodeUnauthorized, Message: "rawtcp: authentication required or failed"}
	ErrForbidden          = &TCPError{Code: ErrCodeForbidden, Message: "rawtcp: peer not authorized for this route"}
	ErrRateLimited        = &TCPError{Code: ErrCodeRateLimited, Message: "rawtcp: rate limit exceeded", TemporaryFlag: true}
	ErrOverloaded         = &TCPError{Code: ErrCodeOverloaded, Message: "rawtcp: server or connection capacity exceeded", TemporaryFlag: true}
	ErrQueueFull          = &TCPError{Code: ErrCodeQueueFull, Message: "rawtcp: outbound or in-flight queue capacity reached", TemporaryFlag: true}
	ErrTimeout            = &TCPError{Code: ErrCodeTimeout, Message: "rawtcp: operation timed out", TemporaryFlag: true, TimeoutFlag: true}
	ErrCancelled          = &TCPError{Code: ErrCodeCancelled, Message: "rawtcp: operation cancelled"}
	ErrClosed             = &TCPError{Code: ErrCodeClosed, Message: "rawtcp: server, client, or connection is closed"}
	ErrUncertainOutcome   = &TCPError{Code: ErrCodeUncertainOutcome, Message: "rawtcp: transport failed after bytes were sent; remote execution outcome is uncertain", Stage: StageWriteCommitted}
	ErrHandshakeFailed    = &TCPError{Code: ErrCodeHandshakeFailed, Message: "rawtcp: TLS or protocol handshake failed"}
)

// DeliveryStage records how far an outbound operation progressed before completion or failure.
// Separating StageNotSent from StageWriteInProgress / StageWriteCommitted prevents silent replay
// of non-idempotent operations whose outcome on the remote peer is unknown.
type DeliveryStage uint8

const (
	// StageNotSent indicates failure occurred before any request bytes were written to the socket
	// (e.g., dial failure, pool acquisition timeout, or pre-send validation error).
	StageNotSent DeliveryStage = iota
	// StageWriteInProgress indicates a failure occurred while writing frame bytes to the socket.
	// The connection is now tainted and must be closed; remote execution is unknown.
	StageWriteInProgress
	// StageWriteCommitted indicates all frame bytes were written to the local socket buffer,
	// and failure occurred while waiting for remote acknowledgement or response.
	StageWriteCommitted
	// StageRemoteAcknowledged indicates the remote peer acknowledged receipt at the protocol layer.
	StageRemoteAcknowledged
	// StageApplicationProcessed indicates the remote application handler finished processing
	// and produced a response frame.
	StageApplicationProcessed
)

func (s DeliveryStage) String() string {
	switch s {
	case StageNotSent:
		return "NOT_SENT"
	case StageWriteInProgress:
		return "WRITE_IN_PROGRESS"
	case StageWriteCommitted:
		return "WRITE_COMMITTED"
	case StageRemoteAcknowledged:
		return "REMOTE_ACKNOWLEDGED"
	case StageApplicationProcessed:
		return "APPLICATION_PROCESSED"
	default:
		return "UNKNOWN"
	}
}

// TCPError is a structured, inspectable error returned by rawtcp operations.
type TCPError struct {
	Code          ErrorCode
	Message       string
	Stage         DeliveryStage
	Cause         error
	TemporaryFlag bool
	TimeoutFlag   bool
}

func (e *TCPError) Error() string {
	if e == nil {
		return "<nil>"
	}
	if e.Cause != nil {
		return fmt.Sprintf("%s [%s, stage=%s]: %v", e.Message, e.Code, e.Stage, e.Cause)
	}
	if e.Code != "" {
		return fmt.Sprintf("%s [%s, stage=%s]", e.Message, e.Code, e.Stage)
	}
	return e.Message
}

func (e *TCPError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

func (e *TCPError) Timeout() bool {
	if e == nil {
		return false
	}
	return e.TimeoutFlag || e.Code == ErrCodeTimeout
}

func (e *TCPError) Temporary() bool {
	if e == nil {
		return false
	}
	return e.TemporaryFlag
}

// Is allows errors.Is comparison against sentinel TCPErrors by matching ErrorCode.
func (e *TCPError) Is(target error) bool {
	if e == nil || target == nil {
		return e == target
	}
	if t, ok := target.(*TCPError); ok {
		if t.Code != "" && e.Code == t.Code {
			return true
		}
	}
	return false
}

// CanRetry reports whether an operation that failed with e is eligible for automatic replay.
// Crucial safety rule: once bytes have entered StageWriteInProgress or StageWriteCommitted,
// non-idempotent operations MUST NOT be replayed automatically because the remote side may
// have already executed or partially executed the request.
func (e *TCPError) CanRetry(idempotentOp bool) bool {
	if e == nil {
		return false
	}
	switch e.Code {
	case ErrCodeBadRequest, ErrCodeUnauthorized, ErrCodeForbidden,
		ErrCodeRouteNotFound, ErrCodeRouteConflict, ErrCodeUnsupportedVersion,
		ErrCodeUnsupportedFlags, ErrCodeFrameTooLarge, ErrCodeCancelled:
		return false
	}
	if e.Stage == StageNotSent {
		return true
	}
	if idempotentOp && (e.Code == ErrCodeUncertainOutcome || e.Code == ErrCodeTimeout || e.Code == ErrCodeShortWrite || e.Code == ErrCodeClosed || e.TemporaryFlag) {
		return true
	}
	return false
}

// NewTCPError constructs a structured *TCPError.
func NewTCPError(code ErrorCode, stage DeliveryStage, msg string, cause error) *TCPError {
	return &TCPError{
		Code:          code,
		Message:       msg,
		Stage:         stage,
		Cause:         cause,
		TemporaryFlag: code == ErrCodeRateLimited || code == ErrCodeOverloaded || code == ErrCodeQueueFull || code == ErrCodeTimeout,
		TimeoutFlag:   code == ErrCodeTimeout,
	}
}

// HasErrorCode inspects err (and its unwrap chain) for a specific ErrorCode.
func HasErrorCode(err error, code ErrorCode) bool {
	var te *TCPError
	if errors.As(err, &te) {
		return te.Code == code
	}
	return false
}

// ErrorCodeToStatus maps an ErrorCode to a 16-bit wire status code for Envelope headers.
func ErrorCodeToStatus(code ErrorCode) uint16 {
	switch code {
	case ErrCodeOK:
		return 0
	case ErrCodeBadRequest, ErrCodeMalformedFrame, ErrCodeInvalidLength, ErrCodeTruncatedFrame:
		return 400
	case ErrCodeUnauthorized, ErrCodeHandshakeFailed:
		return 401
	case ErrCodeForbidden:
		return 403
	case ErrCodeRouteNotFound:
		return 404
	case ErrCodeTimeout:
		return 408
	case ErrCodeRouteConflict:
		return 409
	case ErrCodeFrameTooLarge:
		return 413
	case ErrCodeRateLimited:
		return 429
	case ErrCodeInternal, ErrCodeShortWrite, ErrCodeCorruptedConn, ErrCodeUncertainOutcome:
		return 500
	case ErrCodeUnsupportedVersion, ErrCodeUnsupportedFlags:
		return 501
	case ErrCodeOverloaded, ErrCodeQueueFull, ErrCodeClosed:
		return 503
	default:
		return 500
	}
}

// StatusToErrorCode maps a 16-bit wire status code back to a canonical ErrorCode.
func StatusToErrorCode(status uint16) ErrorCode {
	switch status {
	case 0, 200:
		return ErrCodeOK
	case 400:
		return ErrCodeBadRequest
	case 401:
		return ErrCodeUnauthorized
	case 403:
		return ErrCodeForbidden
	case 404:
		return ErrCodeRouteNotFound
	case 408:
		return ErrCodeTimeout
	case 409:
		return ErrCodeRouteConflict
	case 413:
		return ErrCodeFrameTooLarge
	case 429:
		return ErrCodeRateLimited
	case 501:
		return ErrCodeUnsupportedVersion
	case 503:
		return ErrCodeOverloaded
	default:
		return ErrCodeInternal
	}
}

// BufferPool provides tiered byte-slice pooling (4 KiB, 64 KiB, 1 MiB) while refusing
// to retain oversized spike buffers (> 1 MiB) on the heap.
type BufferPool struct {
	small  sync.Pool // 4 KiB
	medium sync.Pool // 64 KiB
	large  sync.Pool // 1 MiB
}

const (
	poolSmallSize  = 4 << 10  // 4 KiB
	poolMediumSize = 64 << 10 // 64 KiB
	poolLargeSize  = 1 << 20  // 1 MiB
)

// DefaultBufferPool is the package-level tiered buffer pool used for temporary frame serialization.
var DefaultBufferPool = NewBufferPool()

// NewBufferPool creates a tiered BufferPool.
func NewBufferPool() *BufferPool {
	return &BufferPool{
		small: sync.Pool{New: func() any {
			b := make([]byte, poolSmallSize)
			return &b
		}},
		medium: sync.Pool{New: func() any {
			b := make([]byte, poolMediumSize)
			return &b
		}},
		large: sync.Pool{New: func() any {
			b := make([]byte, poolLargeSize)
			return &b
		}},
	}
}

// Get returns a byte slice of length size, backed by a pooled capacity where size <= 1 MiB.
func (p *BufferPool) Get(size int) []byte {
	if size <= 0 {
		return nil
	}
	switch {
	case size <= poolSmallSize:
		bp := p.small.Get().(*[]byte)
		return (*bp)[:size]
	case size <= poolMediumSize:
		bp := p.medium.Get().(*[]byte)
		return (*bp)[:size]
	case size <= poolLargeSize:
		bp := p.large.Get().(*[]byte)
		return (*bp)[:size]
	default:
		return make([]byte, size)
	}
}

// Put returns a slice obtained from Get back to the appropriate tier.
// Slices larger than 1 MiB are intentionally discarded to avoid heap pinning.
func (p *BufferPool) Put(b []byte) {
	c := cap(b)
	switch c {
	case poolSmallSize:
		full := b[:poolSmallSize]
		p.small.Put(&full)
	case poolMediumSize:
		full := b[:poolMediumSize]
		p.medium.Put(&full)
	case poolLargeSize:
		full := b[:poolLargeSize]
		p.large.Put(&full)
	}
}

// writeAll writes all bytes of buf to w, handling partial writes from the underlying writer.
// If an error or short write occurs after >0 bytes were written, it returns a TCPError
// with ErrCodeShortWrite and StageWriteInProgress so the caller can taint and close the socket.
func writeAll(w io.Writer, buf []byte) (int, error) {
	total := 0
	for total < len(buf) {
		n, err := w.Write(buf[total:])
		if n > 0 {
			total += n
		}
		if err != nil {
			if total > 0 && total < len(buf) {
				return total, NewTCPError(ErrCodeShortWrite, StageWriteInProgress, "rawtcp: partial write before error", err)
			}
			stage := StageNotSent
			if total > 0 {
				stage = StageWriteInProgress
			}
			return total, NewTCPError(ErrCodeShortWrite, stage, "rawtcp: write failed", err)
		}
		if n == 0 {
			return total, NewTCPError(ErrCodeShortWrite, StageWriteInProgress, "rawtcp: writer returned 0 bytes without error", io.ErrShortWrite)
		}
	}
	return total, nil
}

// Framer defines explicit message framing over a TCP byte stream.
// Implementations MUST validate frame sizes against maxFrameBytes before allocating
// payload buffers and MUST reject truncated frames at EOF with ErrTruncatedFrame.
type Framer interface {
	ReadFrame(r *bufio.Reader, maxFrameBytes int) ([]byte, error)
	WriteFrame(w io.Writer, payload []byte) error
}

// LengthPrefixedFramer frames binary or structured payloads using a 1-byte (uint8),
// 2-byte (uint16), or 4-byte (uint32) big-endian length header.
type LengthPrefixedFramer struct {
	PrefixBytes   int // 1, 2, or 4 (default 4)
	MaxWriteBytes int // optional outbound cap (0 uses protocol max)
}

// NewLengthPrefixedFramer returns a big-endian length-prefixed Framer (1, 2, or 4 byte header).
func NewLengthPrefixedFramer(prefixBytes int) *LengthPrefixedFramer {
	if prefixBytes != 1 && prefixBytes != 2 && prefixBytes != 4 {
		prefixBytes = 4
	}
	return &LengthPrefixedFramer{PrefixBytes: prefixBytes}
}

// ReadFrame reads the big-endian length prefix, validates it against maxFrameBytes BEFORE
// allocating the payload slice, and reads the complete frame.
// Clean EOF before the first header byte returns io.EOF; EOF mid-header or mid-payload
// returns ErrTruncatedFrame.
func (f *LengthPrefixedFramer) ReadFrame(r *bufio.Reader, maxFrameBytes int) ([]byte, error) {
	width := f.PrefixBytes
	if width == 0 {
		width = 4
	}
	if width != 1 && width != 2 && width != 4 {
		return nil, NewTCPError(ErrCodeMalformedFrame, StageNotSent, "rawtcp: LengthPrefixedFramer PrefixBytes must be 1, 2, or 4", nil)
	}
	if maxFrameBytes <= 0 {
		maxFrameBytes = 1 << 20 // 1 MiB default
	}

	var hdr [4]byte
	firstByte, err := r.ReadByte()
	if err != nil {
		// Clean EOF at frame boundary is normal stream termination.
		return nil, err
	}
	hdr[0] = firstByte

	if width > 1 {
		if _, err := io.ReadFull(r, hdr[1:width]); err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				return nil, NewTCPError(ErrCodeTruncatedFrame, StageNotSent, "rawtcp: truncated length-prefix header", io.ErrUnexpectedEOF)
			}
			return nil, err
		}
	}

	var frameLen uint64
	switch width {
	case 1:
		frameLen = uint64(hdr[0])
	case 2:
		frameLen = uint64(binary.BigEndian.Uint16(hdr[:2]))
	default:
		frameLen = uint64(binary.BigEndian.Uint32(hdr[:4]))
	}

	if frameLen > uint64(maxFrameBytes) {
		return nil, NewTCPError(ErrCodeFrameTooLarge, StageNotSent,
			fmt.Sprintf("rawtcp: frame length %d exceeds max %d", frameLen, maxFrameBytes), ErrFrameTooLarge)
	}

	payload := make([]byte, int(frameLen))
	if frameLen > 0 {
		if _, err := io.ReadFull(r, payload); err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				return nil, NewTCPError(ErrCodeTruncatedFrame, StageNotSent,
					fmt.Sprintf("rawtcp: truncated frame payload (expected %d bytes)", frameLen), io.ErrUnexpectedEOF)
			}
			return nil, err
		}
	}
	return payload, nil
}

// WriteFrame writes a 1-, 2-, or 4-byte big-endian length header followed by payload.
// It uses a pooled contiguous buffer for frames <= 64 KiB to minimize syscalls and
// verifies full write completion via writeAll.
func (f *LengthPrefixedFramer) WriteFrame(w io.Writer, payload []byte) error {
	width := f.PrefixBytes
	if width == 0 {
		width = 4
	}
	if width != 1 && width != 2 && width != 4 {
		return NewTCPError(ErrCodeMalformedFrame, StageNotSent, "rawtcp: LengthPrefixedFramer PrefixBytes must be 1, 2, or 4", nil)
	}
	if f.MaxWriteBytes > 0 && len(payload) > f.MaxWriteBytes {
		return NewTCPError(ErrCodeFrameTooLarge, StageNotSent, "rawtcp: outbound frame exceeds MaxWriteBytes", ErrFrameTooLarge)
	}
	if width == 1 && len(payload) > 0xFF {
		return NewTCPError(ErrCodeFrameTooLarge, StageNotSent, "rawtcp: payload exceeds uint8 max (255)", ErrFrameTooLarge)
	}
	if width == 2 && len(payload) > 0xFFFF {
		return NewTCPError(ErrCodeFrameTooLarge, StageNotSent, "rawtcp: payload exceeds uint16 max (65535)", ErrFrameTooLarge)
	}
	if uint64(len(payload)) > 0xFFFFFFFF {
		return NewTCPError(ErrCodeFrameTooLarge, StageNotSent, "rawtcp: payload exceeds uint32 max", ErrFrameTooLarge)
	}

	totalLen := width + len(payload)
	if totalLen <= poolMediumSize {
		buf := DefaultBufferPool.Get(totalLen)
		defer DefaultBufferPool.Put(buf)
		switch width {
		case 1:
			buf[0] = byte(len(payload))
		case 2:
			binary.BigEndian.PutUint16(buf[:2], uint16(len(payload)))
		default:
			binary.BigEndian.PutUint32(buf[:4], uint32(len(payload)))
		}
		copy(buf[width:], payload)
		_, err := writeAll(w, buf)
		return err
	}

	var hdr [4]byte
	switch width {
	case 1:
		hdr[0] = byte(len(payload))
	case 2:
		binary.BigEndian.PutUint16(hdr[:2], uint16(len(payload)))
	default:
		binary.BigEndian.PutUint32(hdr[:4], uint32(len(payload)))
	}
	if _, err := writeAll(w, hdr[:width]); err != nil {
		return err
	}
	if len(payload) > 0 {
		if _, err := writeAll(w, payload); err != nil {
			return NewTCPError(ErrCodeShortWrite, StageWriteInProgress, "rawtcp: failed writing payload after length header", err)
		}
	}
	return nil
}

// FixedLengthFramer frames fixed-size binary records (e.g., 64-byte or 128-byte telemetry packets).
// Clean EOF before the first byte of a record returns io.EOF; EOF mid-record returns ErrTruncatedFrame.
type FixedLengthFramer struct {
	FrameBytes int
}

// NewFixedLengthFramer constructs a FixedLengthFramer with the given record byte size.
func NewFixedLengthFramer(frameBytes int) *FixedLengthFramer {
	if frameBytes <= 0 {
		frameBytes = 64
	}
	return &FixedLengthFramer{FrameBytes: frameBytes}
}

// ReadFrame reads a fixed-length record of f.FrameBytes bytes, validating against maxFrameBytes
// before allocating.
func (f *FixedLengthFramer) ReadFrame(r *bufio.Reader, maxFrameBytes int) ([]byte, error) {
	size := f.FrameBytes
	if size <= 0 {
		return nil, NewTCPError(ErrCodeInvalidLength, StageNotSent, "rawtcp: FixedLengthFramer FrameBytes must be > 0", ErrInvalidLength)
	}
	if maxFrameBytes > 0 && size > maxFrameBytes {
		return nil, NewTCPError(ErrCodeFrameTooLarge, StageNotSent,
			fmt.Sprintf("rawtcp: fixed frame size %d exceeds max %d", size, maxFrameBytes), ErrFrameTooLarge)
	}
	firstByte, err := r.ReadByte()
	if err != nil {
		return nil, err
	}
	out := make([]byte, size)
	out[0] = firstByte
	if size > 1 {
		if _, err := io.ReadFull(r, out[1:]); err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				return nil, NewTCPError(ErrCodeTruncatedFrame, StageNotSent,
					fmt.Sprintf("rawtcp: truncated fixed-length frame (expected %d bytes)", size), io.ErrUnexpectedEOF)
			}
			return nil, err
		}
	}
	return out, nil
}

// WriteFrame writes a fixed-length record of f.FrameBytes bytes, returning ErrInvalidLength
// if len(payload) != f.FrameBytes.
func (f *FixedLengthFramer) WriteFrame(w io.Writer, payload []byte) error {
	if f.FrameBytes <= 0 {
		return NewTCPError(ErrCodeInvalidLength, StageNotSent, "rawtcp: FixedLengthFramer FrameBytes must be > 0", ErrInvalidLength)
	}
	if len(payload) != f.FrameBytes {
		return NewTCPError(ErrCodeInvalidLength, StageNotSent,
			fmt.Sprintf("rawtcp: fixed-length frame requires %d bytes, got %d", f.FrameBytes, len(payload)), ErrInvalidLength)
	}
	_, err := writeAll(w, payload)
	return err
}

// LineFramer frames delimiter-terminated text or JSON-Lines messages (default '\n').
// Unlike naive line readers, LineFramer:
//  1. Enforces maxFrameBytes before growing accumulation buffers.
//  2. Rejects unterminated trailing bytes at EOF with ErrTruncatedFrame (unless AllowUnterminatedEOF is true).
//  3. Rejects payloads containing the unescaped delimiter byte on WriteFrame to prevent frame injection.
type LineFramer struct {
	Delim                byte
	UseCRLF              bool
	AllowUnterminatedEOF bool
}

// NewLineFramer constructs a delimiter-based Framer (default '\n' if delim == 0).
func NewLineFramer(delim byte) *LineFramer {
	if delim == 0 {
		delim = '\n'
	}
	return &LineFramer{Delim: delim}
}

// ReadFrame reads up to Delim while strictly enforcing maxFrameBytes.
func (f *LineFramer) ReadFrame(r *bufio.Reader, maxFrameBytes int) ([]byte, error) {
	delim := f.Delim
	if delim == 0 {
		delim = '\n'
	}
	if maxFrameBytes <= 0 {
		maxFrameBytes = 1 << 20
	}

	var accum []byte
	for {
		frag, err := r.ReadSlice(delim)
		if err == nil {
			// frag ends with delim.
			bodyFrag := frag[:len(frag)-1]
			if len(accum)+len(bodyFrag) > maxFrameBytes {
				return nil, NewTCPError(ErrCodeFrameTooLarge, StageNotSent, "rawtcp: line frame exceeds maxFrameBytes", ErrFrameTooLarge)
			}
			var out []byte
			if len(accum) == 0 {
				out = make([]byte, len(bodyFrag))
				copy(out, bodyFrag)
			} else {
				accum = append(accum, bodyFrag...)
				out = accum
			}
			if delim == '\n' && len(out) > 0 && out[len(out)-1] == '\r' {
				out = out[:len(out)-1]
			}
			return out, nil
		}

		if errors.Is(err, bufio.ErrBufferFull) {
			if len(accum)+len(frag) > maxFrameBytes {
				return nil, NewTCPError(ErrCodeFrameTooLarge, StageNotSent, "rawtcp: line frame exceeds maxFrameBytes", ErrFrameTooLarge)
			}
			accum = append(accum, frag...)
			continue
		}

		if errors.Is(err, io.EOF) {
			if len(accum) == 0 && len(frag) == 0 {
				return nil, io.EOF
			}
			if !f.AllowUnterminatedEOF {
				return nil, NewTCPError(ErrCodeTruncatedFrame, StageNotSent, "rawtcp: EOF before line delimiter", io.ErrUnexpectedEOF)
			}
			if len(accum)+len(frag) > maxFrameBytes {
				return nil, NewTCPError(ErrCodeFrameTooLarge, StageNotSent, "rawtcp: line frame exceeds maxFrameBytes", ErrFrameTooLarge)
			}
			accum = append(accum, frag...)
			if delim == '\n' && len(accum) > 0 && accum[len(accum)-1] == '\r' {
				accum = accum[:len(accum)-1]
			}
			return accum, nil
		}

		return nil, err
	}
}

// WriteFrame writes payload followed by '\r\n' (when UseCRLF is true) or Delim.
// If payload contains Delim, WriteFrame returns ErrMalformedFrame to prevent frame-splitting injection.
func (f *LineFramer) WriteFrame(w io.Writer, payload []byte) error {
	delim := f.Delim
	if delim == 0 {
		delim = '\n'
	}
	if bytes.IndexByte(payload, delim) >= 0 {
		return NewTCPError(ErrCodeMalformedFrame, StageNotSent, "rawtcp: line payload contains unescaped frame delimiter", ErrMalformedFrame)
	}
	suffix := []byte{delim}
	if f.UseCRLF && delim == '\n' {
		suffix = []byte{'\r', '\n'}
	}
	totalLen := len(payload) + len(suffix)
	if totalLen <= poolMediumSize {
		buf := DefaultBufferPool.Get(totalLen)
		defer DefaultBufferPool.Put(buf)
		copy(buf, payload)
		copy(buf[len(payload):], suffix)
		_, err := writeAll(w, buf)
		return err
	}
	buf := make([]byte, totalLen)
	copy(buf, payload)
	copy(buf[len(payload):], suffix)
	_, err := writeAll(w, buf)
	return err
}

// =============================================================================
// RawGo Binary Envelope Wire Protocol (v1)
// =============================================================================
//
// Fixed 28-byte big-endian header:
//   [0..1]   Magic:         0x52, 0x54 ("RT")
//   [2]      Version:       0x01 (EnvelopeVersion1)
//   [3]      Flags:         bitmask (FlagCompressed, FlagIdempotent, FlagAckRequired, FlagError, FlagEndStream)
//   [4]      MsgType:       MsgRequest..MsgGoAway
//   [5]      Reserved:      0x00 (must be zero)
//   [6..7]   Status:        uint16 (0 = OK, or HTTP-like status / error classification)
//   [8..15]  CorrelationID: uint64 (request-response correlation or 0 for uncorrellated)
//   [16..19] StreamID:      uint32 (0 for single-frame messages, >0 for chunked streams)
//   [20..21] RouteLen:      uint16 (UTF-8 route string byte length)
//   [22..23] MetaLen:       uint16 (total byte length of encoded key/value metadata block)
//   [24..27] PayloadLen:    uint32 (payload byte length)
//
// Variable body immediately following the 28-byte header:
//   [28 .. 28+RouteLen]                         Route string
//   [28+RouteLen .. 28+RouteLen+MetaLen]        Metadata entries: repeated [kLen uint16][key][vLen uint16][val]
//   [28+RouteLen+MetaLen .. +PayloadLen]        Payload bytes (raw or gzip-compressed when FlagCompressed is set)

const (
	EnvelopeMagic0     byte  = 'R'
	EnvelopeMagic1     byte  = 'T'
	EnvelopeVersion1   uint8 = 1
	EnvelopeHeaderSize int   = 28
	MaxMetaEntries     int   = 64
)

// EnvelopeFlags defines wire-level bit flags in header byte [3].
type EnvelopeFlags uint8

const (
	FlagNone        EnvelopeFlags = 0
	FlagCompressed  EnvelopeFlags = 1 << 0 // Payload is gzip-compressed
	FlagIdempotent  EnvelopeFlags = 1 << 1 // Operation is safe to replay on uncertain transport failure
	FlagAckRequired EnvelopeFlags = 1 << 2 // Sender requests explicit acknowledgement
	FlagError       EnvelopeFlags = 1 << 3 // Payload/Status represents an application or protocol error
	FlagEndStream   EnvelopeFlags = 1 << 4 // Final frame in a multi-chunk stream

	knownFlagsMask EnvelopeFlags = FlagCompressed | FlagIdempotent | FlagAckRequired | FlagError | FlagEndStream
)

// MsgType identifies the semantic role of an Envelope frame.
type MsgType uint8

const (
	MsgRequest     MsgType = 1
	MsgResponse    MsgType = 2
	MsgOneWay      MsgType = 3
	MsgServerPush  MsgType = 4
	MsgPing        MsgType = 5
	MsgPong        MsgType = 6
	MsgStreamChunk MsgType = 7
	MsgStreamEnd   MsgType = 8
	MsgAuth        MsgType = 9
	MsgAuthAck     MsgType = 10
	MsgGoAway      MsgType = 11
	MsgCancel      MsgType = 12
	MsgAck         MsgType = 13
)

func (m MsgType) String() string {
	switch m {
	case MsgRequest:
		return "REQUEST"
	case MsgResponse:
		return "RESPONSE"
	case MsgOneWay:
		return "ONE_WAY"
	case MsgServerPush:
		return "SERVER_PUSH"
	case MsgPing:
		return "PING"
	case MsgPong:
		return "PONG"
	case MsgStreamChunk:
		return "STREAM_CHUNK"
	case MsgStreamEnd:
		return "STREAM_END"
	case MsgAuth:
		return "AUTH"
	case MsgAuthAck:
		return "AUTH_ACK"
	case MsgGoAway:
		return "GO_AWAY"
	case MsgCancel:
		return "CANCEL"
	case MsgAck:
		return "ACK"
	default:
		return fmt.Sprintf("UNKNOWN(%d)", uint8(m))
	}
}

func isValidMsgType(m MsgType) bool {
	return m >= MsgRequest && m <= MsgAck
}

// Envelope represents a decoded first-class RawGo TCP wire message.
type Envelope struct {
	Version       uint8
	Flags         EnvelopeFlags
	Type          MsgType
	Status        uint16
	CorrelationID uint64
	StreamID      uint32
	Route         string
	Meta          map[string]string
	Payload       []byte
}

// Clone returns a deep copy of the Envelope so callers may retain it beyond buffer reuse lifecycles.
func (e *Envelope) Clone() *Envelope {
	if e == nil {
		return nil
	}
	cp := *e
	if len(e.Meta) > 0 {
		cp.Meta = make(map[string]string, len(e.Meta))
		for k, v := range e.Meta {
			cp.Meta[k] = v
		}
	}
	if len(e.Payload) > 0 {
		cp.Payload = make([]byte, len(e.Payload))
		copy(cp.Payload, e.Payload)
	}
	return &cp
}

// EncodeEnvelope serializes env into a wire frame (including the 28-byte header).
// It validates route, metadata, and payload lengths against maxFrameBytes before allocating.
func EncodeEnvelope(env *Envelope, maxFrameBytes int) ([]byte, error) {
	if env == nil {
		return nil, NewTCPError(ErrCodeMalformedFrame, StageNotSent, "rawtcp: nil envelope", nil)
	}
	ver := env.Version
	if ver == 0 {
		ver = EnvelopeVersion1
	}
	if ver != EnvelopeVersion1 {
		return nil, NewTCPError(ErrCodeUnsupportedVersion, StageNotSent,
			fmt.Sprintf("rawtcp: unsupported envelope version %d", ver), ErrUnsupportedVersion)
	}
	if env.Flags&^knownFlagsMask != 0 {
		return nil, NewTCPError(ErrCodeUnsupportedFlags, StageNotSent,
			fmt.Sprintf("rawtcp: unknown envelope flags 0x%02x", uint8(env.Flags)), ErrUnsupportedFlags)
	}
	msgType := env.Type
	if msgType == 0 {
		msgType = MsgRequest
	}
	if !isValidMsgType(msgType) {
		return nil, NewTCPError(ErrCodeMalformedFrame, StageNotSent,
			fmt.Sprintf("rawtcp: invalid envelope MsgType %d", msgType), ErrMalformedFrame)
	}
	if len(env.Route) > 0xFFFF {
		return nil, NewTCPError(ErrCodeInvalidLength, StageNotSent, "rawtcp: route exceeds 65535 bytes", ErrInvalidLength)
	}
	if len(env.Meta) > MaxMetaEntries {
		return nil, NewTCPError(ErrCodeInvalidLength, StageNotSent,
			fmt.Sprintf("rawtcp: metadata entry count %d exceeds max %d", len(env.Meta), MaxMetaEntries), ErrInvalidLength)
	}

	var metaByteLen uint64
	for k, v := range env.Meta {
		if len(k) > 0xFFFF || len(v) > 0xFFFF {
			return nil, NewTCPError(ErrCodeInvalidLength, StageNotSent, "rawtcp: metadata key or value exceeds 65535 bytes", ErrInvalidLength)
		}
		metaByteLen += 4 + uint64(len(k)) + uint64(len(v))
		if metaByteLen > 0xFFFF {
			return nil, NewTCPError(ErrCodeInvalidLength, StageNotSent, "rawtcp: encoded metadata block exceeds 65535 bytes", ErrInvalidLength)
		}
	}

	payload := env.Payload
	flags := env.Flags
	var compressedBuf *bytes.Buffer
	if flags&FlagCompressed != 0 && len(payload) > 0 {
		compressedBuf = getTCPGzipBuffer()
		defer putTCPGzipBuffer(compressedBuf)

		gw := tcpGzipWriterPool.Get().(*gzip.Writer)
		gw.Reset(compressedBuf)
		if _, err := gw.Write(payload); err != nil {
			_ = gw.Close()
			gw.Reset(io.Discard)
			tcpGzipWriterPool.Put(gw)
			return nil, NewTCPError(ErrCodeInternal, StageNotSent, "rawtcp: gzip compression failed", err)
		}
		if err := gw.Close(); err != nil {
			gw.Reset(io.Discard)
			tcpGzipWriterPool.Put(gw)
			return nil, NewTCPError(ErrCodeInternal, StageNotSent, "rawtcp: gzip close failed", err)
		}
		gw.Reset(io.Discard)
		tcpGzipWriterPool.Put(gw)
		payload = compressedBuf.Bytes()
	}

	bodyLen := uint64(len(env.Route)) + metaByteLen + uint64(len(payload))
	totalLen := uint64(EnvelopeHeaderSize) + bodyLen
	if maxFrameBytes > 0 && totalLen > uint64(maxFrameBytes) {
		return nil, NewTCPError(ErrCodeFrameTooLarge, StageNotSent,
			fmt.Sprintf("rawtcp: encoded envelope (%d bytes) exceeds max (%d bytes)", totalLen, maxFrameBytes), ErrFrameTooLarge)
	}
	if uint64(len(payload)) > 0xFFFFFFFF {
		return nil, NewTCPError(ErrCodeFrameTooLarge, StageNotSent, "rawtcp: payload exceeds uint32 max", ErrFrameTooLarge)
	}

	out := make([]byte, int(totalLen))
	out[0] = EnvelopeMagic0
	out[1] = EnvelopeMagic1
	out[2] = ver
	out[3] = uint8(flags)
	out[4] = uint8(msgType)
	out[5] = 0 // Reserved
	binary.BigEndian.PutUint16(out[6:8], env.Status)
	binary.BigEndian.PutUint64(out[8:16], env.CorrelationID)
	binary.BigEndian.PutUint32(out[16:20], env.StreamID)
	binary.BigEndian.PutUint16(out[20:22], uint16(len(env.Route)))
	binary.BigEndian.PutUint16(out[22:24], uint16(metaByteLen))
	binary.BigEndian.PutUint32(out[24:28], uint32(len(payload)))

	offset := EnvelopeHeaderSize
	copy(out[offset:offset+len(env.Route)], env.Route)
	offset += len(env.Route)

	for k, v := range env.Meta {
		binary.BigEndian.PutUint16(out[offset:offset+2], uint16(len(k)))
		offset += 2
		copy(out[offset:offset+len(k)], k)
		offset += len(k)
		binary.BigEndian.PutUint16(out[offset:offset+2], uint16(len(v)))
		offset += 2
		copy(out[offset:offset+len(v)], v)
		offset += len(v)
	}

	copy(out[offset:], payload)
	return out, nil
}

// DecodeEnvelope parses a raw wire frame produced by EncodeEnvelope / EnvelopeFramer.
// It validates magic bytes, version, flags, reserved byte, and exact field bounds before
// allocating metadata maps or decompressing payloads.
func DecodeEnvelope(frame []byte, maxDecompressedBytes int) (*Envelope, error) {
	if len(frame) < EnvelopeHeaderSize {
		return nil, NewTCPError(ErrCodeMalformedFrame, StageNotSent,
			fmt.Sprintf("rawtcp: frame shorter than %d-byte envelope header (%d bytes)", EnvelopeHeaderSize, len(frame)), ErrMalformedFrame)
	}
	if frame[0] != EnvelopeMagic0 || frame[1] != EnvelopeMagic1 {
		return nil, NewTCPError(ErrCodeMalformedFrame, StageNotSent, "rawtcp: invalid envelope magic bytes", ErrMalformedFrame)
	}
	ver := frame[2]
	if ver != EnvelopeVersion1 {
		return nil, NewTCPError(ErrCodeUnsupportedVersion, StageNotSent,
			fmt.Sprintf("rawtcp: unsupported envelope version %d", ver), ErrUnsupportedVersion)
	}
	flags := EnvelopeFlags(frame[3])
	if flags&^knownFlagsMask != 0 {
		return nil, NewTCPError(ErrCodeUnsupportedFlags, StageNotSent,
			fmt.Sprintf("rawtcp: unsupported envelope flags 0x%02x", uint8(flags)), ErrUnsupportedFlags)
	}
	msgType := MsgType(frame[4])
	if !isValidMsgType(msgType) {
		return nil, NewTCPError(ErrCodeMalformedFrame, StageNotSent,
			fmt.Sprintf("rawtcp: unknown MsgType %d", uint8(msgType)), ErrMalformedFrame)
	}
	if frame[5] != 0 {
		return nil, NewTCPError(ErrCodeUnsupportedFlags, StageNotSent, "rawtcp: non-zero reserved header byte", ErrUnsupportedFlags)
	}

	status := binary.BigEndian.Uint16(frame[6:8])
	corrID := binary.BigEndian.Uint64(frame[8:16])
	streamID := binary.BigEndian.Uint32(frame[16:20])
	routeLen := uint64(binary.BigEndian.Uint16(frame[20:22]))
	metaLen := uint64(binary.BigEndian.Uint16(frame[22:24]))
	payloadLen := uint64(binary.BigEndian.Uint32(frame[24:28]))

	expectedTotal := uint64(EnvelopeHeaderSize) + routeLen + metaLen + payloadLen
	if uint64(len(frame)) != expectedTotal {
		return nil, NewTCPError(ErrCodeInvalidLength, StageNotSent,
			fmt.Sprintf("rawtcp: envelope length mismatch (frame=%d, header expects=%d)", len(frame), expectedTotal), ErrInvalidLength)
	}

	offset := uint64(EnvelopeHeaderSize)
	route := string(frame[offset : offset+routeLen])
	offset += routeLen

	var meta map[string]string
	if metaLen > 0 {
		metaEnd := offset + metaLen
		meta = make(map[string]string, 4)
		entries := 0
		for offset < metaEnd {
			entries++
			if entries > MaxMetaEntries {
				return nil, NewTCPError(ErrCodeMalformedFrame, StageNotSent, "rawtcp: metadata entry count exceeds MaxMetaEntries", ErrMalformedFrame)
			}
			if offset+2 > metaEnd {
				return nil, NewTCPError(ErrCodeMalformedFrame, StageNotSent, "rawtcp: truncated metadata key length", ErrMalformedFrame)
			}
			kLen := uint64(binary.BigEndian.Uint16(frame[offset : offset+2]))
			offset += 2
			if offset+kLen+2 > metaEnd {
				return nil, NewTCPError(ErrCodeMalformedFrame, StageNotSent, "rawtcp: truncated metadata key or value length", ErrMalformedFrame)
			}
			k := string(frame[offset : offset+kLen])
			offset += kLen
			vLen := uint64(binary.BigEndian.Uint16(frame[offset : offset+2]))
			offset += 2
			if offset+vLen > metaEnd {
				return nil, NewTCPError(ErrCodeMalformedFrame, StageNotSent, "rawtcp: truncated metadata value", ErrMalformedFrame)
			}
			v := string(frame[offset : offset+vLen])
			offset += vLen
			meta[k] = v
		}
	}

	rawPayload := frame[offset : offset+payloadLen]
	var payload []byte
	if flags&FlagCompressed != 0 && len(rawPayload) > 0 {
		if maxDecompressedBytes <= 0 {
			maxDecompressedBytes = 1 << 20
		}
		gr, err := getTCPGzipReader(rawPayload)
		if err != nil {
			return nil, NewTCPError(ErrCodeMalformedFrame, StageNotSent, "rawtcp: invalid gzip payload", err)
		}
		defer putTCPGzipReader(gr)

		decompBuf := getTCPGzipBuffer()
		defer putTCPGzipBuffer(decompBuf)

		limited := io.LimitReader(gr, int64(maxDecompressedBytes)+1)
		if _, err := decompBuf.ReadFrom(limited); err != nil {
			return nil, NewTCPError(ErrCodeMalformedFrame, StageNotSent, "rawtcp: failed decompressing gzip payload", err)
		}
		if decompBuf.Len() > maxDecompressedBytes {
			return nil, NewTCPError(ErrCodeFrameTooLarge, StageNotSent, "rawtcp: decompressed payload exceeds maxFrameBytes (zip-bomb protection)", ErrFrameTooLarge)
		}
		payload = make([]byte, decompBuf.Len())
		copy(payload, decompBuf.Bytes())
	} else if len(rawPayload) > 0 {
		payload = make([]byte, len(rawPayload))
		copy(payload, rawPayload)
	}

	return &Envelope{
		Version:       ver,
		Flags:         flags,
		Type:          msgType,
		Status:        status,
		CorrelationID: corrID,
		StreamID:      streamID,
		Route:         route,
		Meta:          meta,
		Payload:       payload,
	}, nil
}

const maxPooledTCPBufferCap = 256 * 1024

var tcpGzipWriterPool = sync.Pool{
	New: func() any {
		return gzip.NewWriter(io.Discard)
	},
}

var tcpGzipReaderPool sync.Pool

var tcpGzipBufferPool = sync.Pool{
	New: func() any {
		return bytes.NewBuffer(make([]byte, 0, 2048))
	},
}

func getTCPGzipBuffer() *bytes.Buffer {
	buf := tcpGzipBufferPool.Get().(*bytes.Buffer)
	buf.Reset()
	return buf
}

func putTCPGzipBuffer(buf *bytes.Buffer) {
	if buf == nil || buf.Cap() > maxPooledTCPBufferCap {
		return
	}
	buf.Reset()
	tcpGzipBufferPool.Put(buf)
}

func getTCPGzipReader(raw []byte) (*gzip.Reader, error) {
	r := bytes.NewReader(raw)
	if v := tcpGzipReaderPool.Get(); v != nil {
		gr := v.(*gzip.Reader)
		if err := gr.Reset(r); err != nil {
			return nil, err
		}
		return gr, nil
	}
	return gzip.NewReader(r)
}

func putTCPGzipReader(gr *gzip.Reader) {
	if gr == nil {
		return
	}
	_ = gr.Close()
	tcpGzipReaderPool.Put(gr)
}

// EnvelopeFramer implements Framer for the 28-byte header RawGo Envelope v1 wire protocol.
// It validates magic, version, flags, and total body length before allocating the body buffer.
type EnvelopeFramer struct{}

// NewEnvelopeFramer returns a Framer for the RawGo Envelope v1 binary protocol.
func NewEnvelopeFramer() *EnvelopeFramer {
	return &EnvelopeFramer{}
}

// ReadFrame reads the 28-byte Envelope header, validates protocol fields and total frame size
// against maxFrameBytes BEFORE allocating, and reads the remainder of the frame.
func (f *EnvelopeFramer) ReadFrame(r *bufio.Reader, maxFrameBytes int) ([]byte, error) {
	if maxFrameBytes <= 0 {
		maxFrameBytes = 1 << 20 // 1 MiB default
	}
	if maxFrameBytes < EnvelopeHeaderSize {
		maxFrameBytes = EnvelopeHeaderSize
	}

	var hdr [EnvelopeHeaderSize]byte
	firstByte, err := r.ReadByte()
	if err != nil {
		return nil, err
	}
	hdr[0] = firstByte

	if _, err := io.ReadFull(r, hdr[1:EnvelopeHeaderSize]); err != nil {
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return nil, NewTCPError(ErrCodeTruncatedFrame, StageNotSent, "rawtcp: truncated envelope header", io.ErrUnexpectedEOF)
		}
		return nil, err
	}

	if hdr[0] != EnvelopeMagic0 || hdr[1] != EnvelopeMagic1 {
		return nil, NewTCPError(ErrCodeMalformedFrame, StageNotSent, "rawtcp: invalid envelope magic bytes", ErrMalformedFrame)
	}
	if hdr[2] != EnvelopeVersion1 {
		return nil, NewTCPError(ErrCodeUnsupportedVersion, StageNotSent,
			fmt.Sprintf("rawtcp: unsupported envelope version %d", hdr[2]), ErrUnsupportedVersion)
	}
	flags := EnvelopeFlags(hdr[3])
	if flags&^knownFlagsMask != 0 {
		return nil, NewTCPError(ErrCodeUnsupportedFlags, StageNotSent,
			fmt.Sprintf("rawtcp: unsupported envelope flags 0x%02x", hdr[3]), ErrUnsupportedFlags)
	}
	if !isValidMsgType(MsgType(hdr[4])) {
		return nil, NewTCPError(ErrCodeMalformedFrame, StageNotSent,
			fmt.Sprintf("rawtcp: invalid envelope MsgType %d", hdr[4]), ErrMalformedFrame)
	}
	if hdr[5] != 0 {
		return nil, NewTCPError(ErrCodeUnsupportedFlags, StageNotSent, "rawtcp: non-zero reserved byte in envelope header", ErrUnsupportedFlags)
	}

	routeLen := uint64(binary.BigEndian.Uint16(hdr[20:22]))
	metaLen := uint64(binary.BigEndian.Uint16(hdr[22:24]))
	payloadLen := uint64(binary.BigEndian.Uint32(hdr[24:28]))

	bodyLen := routeLen + metaLen + payloadLen
	totalLen := uint64(EnvelopeHeaderSize) + bodyLen
	if totalLen > uint64(maxFrameBytes) {
		return nil, NewTCPError(ErrCodeFrameTooLarge, StageNotSent,
			fmt.Sprintf("rawtcp: envelope frame size %d exceeds max %d", totalLen, maxFrameBytes), ErrFrameTooLarge)
	}

	frame := make([]byte, int(totalLen))
	copy(frame[:EnvelopeHeaderSize], hdr[:])
	if bodyLen > 0 {
		if _, err := io.ReadFull(r, frame[EnvelopeHeaderSize:]); err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				return nil, NewTCPError(ErrCodeTruncatedFrame, StageNotSent,
					fmt.Sprintf("rawtcp: truncated envelope body (expected %d bytes)", bodyLen), io.ErrUnexpectedEOF)
			}
			return nil, err
		}
	}
	return frame, nil
}

// WriteFrame writes an already-encoded Envelope frame (or wraps a raw payload in a default
// MsgOneWay Envelope if payload does not start with the Envelope magic header) to w.
func (f *EnvelopeFramer) WriteFrame(w io.Writer, payload []byte) error {
	if len(payload) >= EnvelopeHeaderSize && payload[0] == EnvelopeMagic0 && payload[1] == EnvelopeMagic1 {
		_, err := writeAll(w, payload)
		return err
	}
	encoded, err := EncodeEnvelope(&Envelope{
		Version: EnvelopeVersion1,
		Type:    MsgOneWay,
		Payload: payload,
	}, 0)
	if err != nil {
		return err
	}
	_, err = writeAll(w, encoded)
	return err
}

// =============================================================================
// Pluggable Payload Codecs
// =============================================================================

// Codec encodes and decodes structured application values into frame payload bytes.
type Codec interface {
	Name() string
	Marshal(v any) ([]byte, error)
	Unmarshal(data []byte, v any) error
}

// JSONCodec serializes structured payloads as UTF-8 JSON with strict decoding options.
type JSONCodec struct {
	DisallowUnknownFields bool
}

func (c JSONCodec) Name() string { return "json" }

func (c JSONCodec) Marshal(v any) ([]byte, error) {
	if b, ok := v.([]byte); ok {
		return b, nil
	}
	return json.Marshal(v)
}

func (c JSONCodec) Unmarshal(data []byte, v any) error {
	if bp, ok := v.(*[]byte); ok {
		*bp = append((*bp)[:0], data...)
		return nil
	}
	if !c.DisallowUnknownFields {
		return json.Unmarshal(data, v)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if dec.More() {
		return NewTCPError(ErrCodeBadRequest, StageNotSent, "rawtcp: unexpected trailing JSON data", ErrBadRequest)
	}
	return nil
}

// RawBytesCodec passes `[]byte` payloads without transformation.
type RawBytesCodec struct{}

func (RawBytesCodec) Name() string { return "bytes" }

func (RawBytesCodec) Marshal(v any) ([]byte, error) {
	switch val := v.(type) {
	case []byte:
		return val, nil
	case string:
		return []byte(val), nil
	default:
		return nil, NewTCPError(ErrCodeBadRequest, StageNotSent, "rawtcp: RawBytesCodec requires []byte or string", nil)
	}
}

func (RawBytesCodec) Unmarshal(data []byte, v any) error {
	switch dst := v.(type) {
	case *[]byte:
		*dst = append((*dst)[:0], data...)
		return nil
	case *string:
		*dst = string(data)
		return nil
	default:
		return NewTCPError(ErrCodeBadRequest, StageNotSent, "rawtcp: RawBytesCodec target must be *[]byte or *string", nil)
	}
}

// =============================================================================
// Bounded Large-Payload Chunked Streaming
// =============================================================================

// WriteStreamChunks reads from src in bounded chunks of chunkSize bytes and invokes sendChunk
// for each chunk with MsgStreamChunk, finishing with a final MsgStreamEnd frame.
// This allows transmitting arbitrarily large streams without unbounded in-memory buffering.
func WriteStreamChunks(streamID uint32, route string, src io.Reader, chunkSize int, sendChunk func(env *Envelope) error) (int64, error) {
	if chunkSize <= 0 {
		chunkSize = 32 << 10 // 32 KiB default chunk size
	}
	buf := DefaultBufferPool.Get(chunkSize)
	defer DefaultBufferPool.Put(buf)

	var totalBytes int64
	var seq uint64
	for {
		n, err := src.Read(buf)
		if n > 0 {
			seq++
			chunkCopy := make([]byte, n)
			copy(chunkCopy, buf[:n])
			env := &Envelope{
				Version:       EnvelopeVersion1,
				Type:          MsgStreamChunk,
				CorrelationID: seq,
				StreamID:      streamID,
				Route:         route,
				Payload:       chunkCopy,
			}
			if sendErr := sendChunk(env); sendErr != nil {
				return totalBytes, sendErr
			}
			totalBytes += int64(n)
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return totalBytes, err
		}
	}

	seq++
	endEnv := &Envelope{
		Version:       EnvelopeVersion1,
		Flags:         FlagEndStream,
		Type:          MsgStreamEnd,
		CorrelationID: seq,
		StreamID:      streamID,
		Route:         route,
	}
	if err := sendChunk(endEnv); err != nil {
		return totalBytes, err
	}
	return totalBytes, nil
}

// streamKey uniquely identifies an active multi-chunk stream by connection ID and stream ID.
type streamKey struct {
	connID   uint64
	streamID uint32
}

type activeStreamState struct {
	route     string
	meta      map[string]string
	lastSeq   uint64
	buf       bytes.Buffer
	updatedAt time.Time
}

// StreamAssembler reassembles multi-chunk streams (MsgStreamChunk + MsgStreamEnd) with strict
// per-stream byte caps (maxStreamBytes), maximum concurrent active stream caps (maxActiveStreams),
// monotonic chunk sequence verification, and idle stream TTL eviction.
type StreamAssembler struct {
	mu               sync.Mutex
	maxActiveStreams int
	maxStreamBytes   int64
	streamTTL        time.Duration
	streams          map[streamKey]*activeStreamState
}

// NewStreamAssembler constructs a bounded StreamAssembler.
func NewStreamAssembler(maxActiveStreams int, maxStreamBytes int64, streamTTL time.Duration) *StreamAssembler {
	if maxActiveStreams <= 0 {
		maxActiveStreams = 256
	}
	if maxStreamBytes <= 0 {
		maxStreamBytes = 16 << 20 // 16 MiB default max reassembled stream size
	}
	if streamTTL <= 0 {
		streamTTL = 2 * time.Minute
	}
	return &StreamAssembler{
		maxActiveStreams: maxActiveStreams,
		maxStreamBytes:   maxStreamBytes,
		streamTTL:        streamTTL,
		streams:          make(map[streamKey]*activeStreamState),
	}
}

// ProcessChunk ingests a MsgStreamChunk or MsgStreamEnd envelope for connID.
// When the final frame (MsgStreamEnd or FlagEndStream) arrives, it returns the complete
// reassembled *Envelope and done=true. Intermediate chunks return (nil, false, nil).
func (sa *StreamAssembler) ProcessChunk(connID uint64, env *Envelope) (assembled *Envelope, done bool, err error) {
	if sa == nil || env == nil {
		return nil, false, ErrBadRequest
	}
	if env.StreamID == 0 {
		return env, true, nil
	}

	now := time.Now()
	key := streamKey{connID: connID, streamID: env.StreamID}

	sa.mu.Lock()
	defer sa.mu.Unlock()

	// Opportunistically evict expired streams before checking capacity.
	for k, st := range sa.streams {
		if now.Sub(st.updatedAt) > sa.streamTTL {
			delete(sa.streams, k)
		}
	}

	st, exists := sa.streams[key]
	if !exists {
		if len(sa.streams) >= sa.maxActiveStreams {
			return nil, false, NewTCPError(ErrCodeOverloaded, StageNotSent,
				"rawtcp: maximum concurrent active streams exceeded", ErrOverloaded)
		}
		st = &activeStreamState{
			route:     env.Route,
			meta:      env.Meta,
			updatedAt: now,
		}
		sa.streams[key] = st
	}

	// Verify monotonic chunk sequence when CorrelationID is used as sequence number.
	if env.CorrelationID != 0 {
		if st.lastSeq != 0 && env.CorrelationID != st.lastSeq+1 {
			delete(sa.streams, key)
			return nil, false, NewTCPError(ErrCodeMalformedFrame, StageNotSent,
				fmt.Sprintf("rawtcp: out-of-order stream chunk sequence (got %d, want %d)", env.CorrelationID, st.lastSeq+1),
				ErrMalformedFrame)
		}
		st.lastSeq = env.CorrelationID
	}

	if int64(st.buf.Len())+int64(len(env.Payload)) > sa.maxStreamBytes {
		delete(sa.streams, key)
		return nil, false, NewTCPError(ErrCodeFrameTooLarge, StageNotSent,
			fmt.Sprintf("rawtcp: reassembled stream exceeds maxStreamBytes (%d)", sa.maxStreamBytes),
			ErrFrameTooLarge)
	}
	if len(env.Payload) > 0 {
		_, _ = st.buf.Write(env.Payload)
	}
	st.updatedAt = now
	if len(st.meta) == 0 && len(env.Meta) > 0 {
		st.meta = env.Meta
	}

	if env.Type == MsgStreamEnd || env.Flags&FlagEndStream != 0 {
		delete(sa.streams, key)
		completePayload := make([]byte, st.buf.Len())
		copy(completePayload, st.buf.Bytes())
		return &Envelope{
			Version:       EnvelopeVersion1,
			Flags:         FlagEndStream,
			Type:          MsgStreamEnd,
			CorrelationID: env.CorrelationID,
			StreamID:      env.StreamID,
			Route:         st.route,
			Meta:          st.meta,
			Payload:       completePayload,
		}, true, nil
	}
	return nil, false, nil
}

// ActiveStreams returns the count of currently open multi-chunk streams.
func (sa *StreamAssembler) ActiveStreams() int {
	if sa == nil {
		return 0
	}
	sa.mu.Lock()
	defer sa.mu.Unlock()
	return len(sa.streams)
}

