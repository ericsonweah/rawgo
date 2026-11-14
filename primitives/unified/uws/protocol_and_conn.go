package uws

import (
	"bufio"
	"bytes"
	"compress/flate"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

const wsGUID = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"

// RFC 6455 Frame Opcodes.
const (
	OpContinuation byte = 0x0
	OpText         byte = 0x1
	OpBinary       byte = 0x2
	OpClose        byte = 0x8
	OpPing         byte = 0x9
	OpPong         byte = 0xA
)

// MessageType / Opcode identifies an application data message type or RFC 6455 opcode.
type Opcode uint8
type MessageType = Opcode

const (
	OpcodeContinuation Opcode = 0x0
	OpcodeText         Opcode = 0x1
	OpcodeBinary       Opcode = 0x2
	OpcodeClose        Opcode = 0x8
	OpcodePing         Opcode = 0x9
	OpcodePong         Opcode = 0xA

	MessageText   MessageType = OpcodeText
	MessageBinary MessageType = OpcodeBinary
)

func (m Opcode) String() string {
	switch m {
	case OpcodeText:
		return "TEXT"
	case OpcodeBinary:
		return "BINARY"
	case OpcodeClose:
		return "CLOSE"
	case OpcodePing:
		return "PING"
	case OpcodePong:
		return "PONG"
	default:
		return fmt.Sprintf("OPCODE(%d)", uint8(m))
	}
}

// RFC 6455 Section 7.4 Close Status Codes.
const (
	CloseNormalClosure           uint16 = 1000
	CloseGoingAway               uint16 = 1001
	CloseProtocolError           uint16 = 1002
	CloseUnsupportedData         uint16 = 1003
	CloseNoStatusReceived        uint16 = 1005 // Reserved; MUST NOT be set in a Close frame
	CloseAbnormalClosure         uint16 = 1006 // Reserved; MUST NOT be set in a Close frame
	CloseInvalidFramePayloadData uint16 = 1007
	ClosePolicyViolation         uint16 = 1008
	CloseMessageTooBig           uint16 = 1009
	CloseMandatoryExtension      uint16 = 1010
	CloseInternalServerErr       uint16 = 1011
	CloseServiceRestart          uint16 = 1012
	CloseTryAgainLater           uint16 = 1013
	CloseBadGateway              uint16 = 1014
	CloseTLSHandshake            uint16 = 1015 // Reserved; MUST NOT be set in a Close frame
)

// IsValidWireCloseCode reports whether code is valid to send or receive on the wire
// in an RFC 6455 Close frame (RFC 6455 Section 7.4.1 & 7.4.2).
// Codes 1004, 1005, 1006, 1015, <1000, 1016..2999, and >=5000 are invalid on the wire.
func IsValidWireCloseCode(code uint16) bool {
	switch {
	case code >= 1000 && code <= 1003:
		return true
	case code >= 1007 && code <= 1014:
		return true
	case code >= 3000 && code <= 4999:
		return true
	default:
		return false
	}
}

// =============================================================================
// Structured Errors and Error Classification
// =============================================================================

// ErrorCode classifies WebSocket handshake, framing, security, routing, and lifecycle errors.
type ErrorCode string

const (
	ErrCodeOK                  ErrorCode = ""
	ErrCodeHandshakeFailed     ErrorCode = "HANDSHAKE_FAILED"
	ErrCodeOriginRejected      ErrorCode = "ORIGIN_REJECTED"
	ErrCodeProtocolError       ErrorCode = "PROTOCOL_ERROR"
	ErrCodeMessageTooLarge     ErrorCode = "MESSAGE_TOO_LARGE"
	ErrCodeInvalidUTF8         ErrorCode = "INVALID_UTF8"
	ErrCodeInvalidCloseCode    ErrorCode = "INVALID_CLOSE_CODE"
	ErrCodeUnmaskedClientFrame ErrorCode = "UNMASKED_CLIENT_FRAME"
	ErrCodeMaskedServerFrame   ErrorCode = "MASKED_SERVER_FRAME"
	ErrCodeCompressionError    ErrorCode = "COMPRESSION_ERROR"
	ErrCodeClosed              ErrorCode = "CLOSED"
	ErrCodeTimeout             ErrorCode = "TIMEOUT"
	ErrCodeCancelled           ErrorCode = "CANCELLED"
	ErrCodeQueueFull           ErrorCode = "QUEUE_FULL"
	ErrCodeSlowConsumer        ErrorCode = "SLOW_CONSUMER"
	ErrCodeOverloaded          ErrorCode = "OVERLOADED"
	ErrCodeRateLimited         ErrorCode = "RATE_LIMITED"
	ErrCodeUnauthorized        ErrorCode = "UNAUTHORIZED"
	ErrCodeForbidden           ErrorCode = "FORBIDDEN"
	ErrCodeBadRequest          ErrorCode = "BAD_REQUEST"
	ErrCodeInvalidEnvelope     ErrorCode = "INVALID_ENVELOPE"
	ErrCodeRouteNotFound       ErrorCode = "UNKNOWN_ROUTE"
	ErrCodeRouteConflict       ErrorCode = "ROUTE_CONFLICT"
	ErrCodeSubscriptionCap     ErrorCode = "SUBSCRIPTION_LIMIT"
	ErrCodeDestinationBlocked  ErrorCode = "DESTINATION_BLOCKED"
	ErrCodeUncertainOutcome    ErrorCode = "UNCERTAIN_OUTCOME"
	ErrCodeInternal            ErrorCode = "INTERNAL_ERROR"

	CodeHandshakeFailed    ErrorCode = ErrCodeHandshakeFailed
	CodeOriginRejected     ErrorCode = ErrCodeOriginRejected
	CodeProtocolError      ErrorCode = ErrCodeProtocolError
	CodeMessageTooLarge    ErrorCode = ErrCodeMessageTooLarge
	CodeInvalidUTF8        ErrorCode = ErrCodeInvalidUTF8
	CodeInvalidCloseCode   ErrorCode = ErrCodeInvalidCloseCode
	CodeCompressionError   ErrorCode = ErrCodeCompressionError
	CodeClosed             ErrorCode = ErrCodeClosed
	CodeTimeout            ErrorCode = ErrCodeTimeout
	CodeCanceled           ErrorCode = ErrCodeCancelled
	CodeQueueFull          ErrorCode = ErrCodeQueueFull
	CodeOverloaded         ErrorCode = ErrCodeOverloaded
	CodeSlowConsumer       ErrorCode = ErrCodeSlowConsumer
	CodeRateLimited        ErrorCode = ErrCodeRateLimited
	CodeUnauthorized       ErrorCode = ErrCodeUnauthorized
	CodeForbidden          ErrorCode = ErrCodeForbidden
	CodeInvalidEnvelope    ErrorCode = ErrCodeInvalidEnvelope
	CodeUnknownRoute       ErrorCode = ErrCodeRouteNotFound
	CodeRouteConflict      ErrorCode = ErrCodeRouteConflict
	CodeSubscriptionCap    ErrorCode = ErrCodeSubscriptionCap
	CodeDestinationBlocked ErrorCode = ErrCodeDestinationBlocked
	CodeInternal           ErrorCode = ErrCodeInternal
)

// Standard sentinel errors for errors.Is inspection.
var (
	ErrHandshakeFailed     = &WSError{Code: ErrCodeHandshakeFailed, Message: "rawws: websocket handshake failed"}
	ErrOriginRejected      = &WSError{Code: ErrCodeOriginRejected, Message: "rawws: origin rejected by policy"}
	ErrOriginNotAllowed    = ErrOriginRejected
	ErrProtocolError       = &WSError{Code: ErrCodeProtocolError, Message: "rawws: RFC 6455 protocol violation"}
	ErrMessageTooLarge     = &WSError{Code: ErrCodeMessageTooLarge, Message: "rawws: frame or message exceeds MaxMessageBytes"}
	ErrInvalidUTF8         = &WSError{Code: ErrCodeInvalidUTF8, Message: "rawws: invalid UTF-8 in text frame or close reason"}
	ErrInvalidCloseCode    = &WSError{Code: ErrCodeInvalidCloseCode, Message: "rawws: invalid or reserved RFC 6455 close code"}
	ErrUnmaskedClientFrame = &WSError{Code: ErrCodeUnmaskedClientFrame, Message: "rawws: client-to-server frame must be masked"}
	ErrMaskedServerFrame   = &WSError{Code: ErrCodeMaskedServerFrame, Message: "rawws: server-to-client frame must not be masked"}
	ErrCompressionError    = &WSError{Code: ErrCodeCompressionError, Message: "rawws: permessage-deflate compression/decompression error"}
	ErrClosed              = &WSError{Code: ErrCodeClosed, Message: "rawws: connection or server closed"}
	ErrTimeout             = &WSError{Code: ErrCodeTimeout, Message: "rawws: operation timed out", RetryableFlag: true}
	ErrCancelled           = &WSError{Code: ErrCodeCancelled, Message: "rawws: operation cancelled"}
	ErrQueueFull           = &WSError{Code: ErrCodeQueueFull, Message: "rawws: outbound or pending queue is full", RetryableFlag: true}
	ErrSlowConsumer        = &WSError{Code: ErrCodeSlowConsumer, Message: "rawws: slow consumer exceeded outbound queue limits"}
	ErrOverloaded          = &WSError{Code: ErrCodeOverloaded, Message: "rawws: maximum concurrent connections or requests reached", RetryableFlag: true}
	ErrRateLimited         = &WSError{Code: ErrCodeRateLimited, Message: "rawws: message rate limit exceeded", RetryableFlag: true}
	ErrUnauthorized        = &WSError{Code: ErrCodeUnauthorized, Message: "rawws: authentication required or invalid"}
	ErrForbidden           = &WSError{Code: ErrCodeForbidden, Message: "rawws: operation or room subscription forbidden"}
	ErrBadRequest          = &WSError{Code: ErrCodeBadRequest, Message: "rawws: malformed request or payload"}
	ErrRouteNotFound       = &WSError{Code: ErrCodeRouteNotFound, Message: "rawws: no matching route for message"}
	ErrUnknownRoute        = ErrRouteNotFound
	ErrRouteConflict       = &WSError{Code: ErrCodeRouteConflict, Message: "rawws: conflicting route pattern registration"}
	ErrSubscriptionLimit   = &WSError{Code: ErrCodeSubscriptionCap, Message: "rawws: room or connection subscription limit reached"}
	ErrDestinationBlocked  = &WSError{Code: ErrCodeDestinationBlocked, Message: "rawws: client destination blocked by policy"}
	ErrUncertainOutcome    = &WSError{Code: ErrCodeUncertainOutcome, Message: "rawws: connection closed after request write; remote outcome is uncertain"}
)

// WSError is a typed, inspectable error returned by rawws operations.
type WSError struct {
	Code          ErrorCode
	Message       string
	HTTPStatus    int
	CloseCode     uint16
	Cause         error
	RetryableFlag bool
}

func (e *WSError) Error() string {
	if e == nil {
		return "<nil>"
	}
	if e.Cause != nil {
		return fmt.Sprintf("%s [%s]: %v", e.Message, e.Code, e.Cause)
	}
	if e.Code != "" {
		return fmt.Sprintf("%s [%s]", e.Message, e.Code)
	}
	return e.Message
}

func (e *WSError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

func (e *WSError) Is(target error) bool {
	if e == nil || target == nil {
		return e == target
	}
	if t, ok := target.(*WSError); ok && t.Code != "" {
		return e.Code == t.Code
	}
	return false
}

// NewWSError constructs a *WSError.
func NewWSError(code ErrorCode, msg string, cause error) *WSError {
	return &WSError{
		Code:          code,
		Message:       msg,
		Cause:         cause,
		RetryableFlag: code == ErrCodeTimeout || code == ErrCodeOverloaded || code == ErrCodeQueueFull || code == ErrCodeRateLimited,
	}
}

// CloseError represents an RFC 6455 Close control frame received from or sent to a peer.
type CloseError struct {
	Code   uint16
	Reason string
}

func (e *CloseError) Error() string {
	if e.Reason != "" {
		return fmt.Sprintf("rawws: websocket closed (code=%d, reason=%q)", e.Code, e.Reason)
	}
	return fmt.Sprintf("rawws: websocket closed (code=%d)", e.Code)
}

func (e *CloseError) Is(target error) bool {
	if target == ErrClosed || target == io.EOF {
		return true
	}
	if t, ok := target.(*CloseError); ok {
		return t.Code == 0 || e.Code == t.Code
	}
	return false
}

// =============================================================================
// RFC 7692 permessage-deflate Compression (Stateless no_context_takeover)
// =============================================================================

const maxPooledWSBufferCap = 256 * 1024

var flateTail = []byte{0x00, 0x00, 0xff, 0xff, 0x01, 0x00, 0x00, 0xff, 0xff}

var wsFlateWriterPool = sync.Pool{
	New: func() any {
		fw, _ := flate.NewWriter(io.Discard, flate.DefaultCompression)
		return fw
	},
}

var wsFlateReaderPool sync.Pool

var wsFlateBufferPool = sync.Pool{
	New: func() any {
		return bytes.NewBuffer(make([]byte, 0, 2048))
	},
}

var wsFrameScratchPool = sync.Pool{
	New: func() any {
		b := make([]byte, 4096)
		return &b
	},
}

func getWSFlateBuffer() *bytes.Buffer {
	buf := wsFlateBufferPool.Get().(*bytes.Buffer)
	buf.Reset()
	return buf
}

func putWSFlateBuffer(buf *bytes.Buffer) {
	if buf == nil || buf.Cap() > maxPooledWSBufferCap {
		return
	}
	buf.Reset()
	wsFlateBufferPool.Put(buf)
}

// compressDeflate compresses payload using RFC 7692 raw DEFLATE (no_context_takeover)
// and strips the trailing 4-byte 0x00 0x00 0xff 0xff sync flush marker.
func compressDeflate(payload []byte, level int) ([]byte, error) {
	if level == 0 {
		level = flate.DefaultCompression
	}
	buf := getWSFlateBuffer()
	defer putWSFlateBuffer(buf)

	var (
		fw     *flate.Writer
		err    error
		pooled bool
	)
	if level == flate.DefaultCompression {
		if v := wsFlateWriterPool.Get(); v != nil {
			fw = v.(*flate.Writer)
			fw.Reset(buf)
			pooled = true
		}
	}
	if fw == nil {
		fw, err = flate.NewWriter(buf, level)
		if err != nil {
			return nil, NewWSError(ErrCodeCompressionError, "rawws: flate.NewWriter failed", err)
		}
	}
	defer func() {
		if pooled && fw != nil {
			fw.Reset(io.Discard)
			wsFlateWriterPool.Put(fw)
		}
	}()

	if _, err := fw.Write(payload); err != nil {
		_ = fw.Close()
		return nil, NewWSError(ErrCodeCompressionError, "rawws: flate write failed", err)
	}
	if err := fw.Flush(); err != nil {
		_ = fw.Close()
		return nil, NewWSError(ErrCodeCompressionError, "rawws: flate flush failed", err)
	}
	_ = fw.Close()
	out := buf.Bytes()
	// Strip the 4-byte sync marker (0x00 0x00 0xff 0xff) if present at the end of the flush block,
	// or search for the trailing 0x00 0x00 0xff 0xff before final close bits.
	if idx := bytes.LastIndex(out, []byte{0x00, 0x00, 0xff, 0xff}); idx >= 0 {
		out = out[:idx]
	}
	cp := make([]byte, len(out))
	copy(cp, out)
	return cp, nil
}

// decompressDeflate decompresses an RFC 7692 raw DEFLATE payload while strictly enforcing
// maxDecompressedBytes before memory exhaustion (zip-bomb protection).
func decompressDeflate(compressed []byte, maxDecompressedBytes int64) ([]byte, error) {
	if maxDecompressedBytes <= 0 {
		maxDecompressedBytes = 1 << 20
	}
	r := io.MultiReader(bytes.NewReader(compressed), bytes.NewReader(flateTail))

	var fr io.ReadCloser
	if v := wsFlateReaderPool.Get(); v != nil {
		fr = v.(io.ReadCloser)
		if resetter, ok := fr.(flate.Resetter); ok {
			if err := resetter.Reset(r, nil); err != nil {
				fr = flate.NewReader(r)
			}
		} else {
			fr = flate.NewReader(r)
		}
	} else {
		fr = flate.NewReader(r)
	}
	defer func() {
		_ = fr.Close()
		wsFlateReaderPool.Put(fr)
	}()

	buf := getWSFlateBuffer()
	defer putWSFlateBuffer(buf)

	limited := io.LimitReader(fr, maxDecompressedBytes+1)
	_, err := buf.ReadFrom(limited)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) {
		return nil, NewWSError(ErrCodeCompressionError, "rawws: permessage-deflate decompression failed", err)
	}
	if int64(buf.Len()) > maxDecompressedBytes {
		return nil, NewWSError(ErrCodeMessageTooLarge, "rawws: decompressed message exceeds MaxMessageBytes (zip-bomb defense)", ErrMessageTooLarge)
	}
	out := make([]byte, buf.Len())
	copy(out, buf.Bytes())
	return out, nil
}

func negotiatePermessageDeflate(extHeaders []string) (enabled bool, respHeader string) {
	for _, line := range extHeaders {
		for _, offer := range strings.Split(line, ",") {
			parts := strings.Split(strings.TrimSpace(offer), ";")
			if !strings.EqualFold(strings.TrimSpace(parts[0]), "permessage-deflate") {
				continue
			}
			validParams := true
			for _, p := range parts[1:] {
				kv := strings.SplitN(strings.TrimSpace(p), "=", 2)
				paramName := strings.ToLower(strings.TrimSpace(kv[0]))
				switch paramName {
				case "server_no_context_takeover", "client_no_context_takeover",
					"server_max_window_bits", "client_max_window_bits":
				default:
					validParams = false
				}
			}
			if validParams {
				return true, "permessage-deflate; server_no_context_takeover; client_no_context_takeover"
			}
		}
	}
	return false, ""
}

// =============================================================================
// Browser Origin Validation Policy & Server Upgrader
// =============================================================================

// OriginMode defines how the server validates the browser Origin header during upgrade.
type OriginMode uint8

const (
	// OriginSameHost requires the Origin header's host (and port, when present) to match
	// the HTTP request's Host header. Missing Origin is permitted only if AllowMissingOrigin=true.
	OriginSameHost OriginMode = iota
	// OriginAllowList permits only origins matching AllowedOrigins (exact case-insensitive
	// scheme://host[:port] match or wildcard subdomain "*.example.com").
	OriginAllowList
	// OriginAllowAny permits any origin (only for non-cookie public endpoints).
	OriginAllowAny
)

// OriginPolicy configures explicit browser Origin validation to prevent Cross-Site
// WebSocket Hijacking (CSWSH).
type OriginPolicy struct {
	Mode               OriginMode
	AllowedOrigins     []string
	AllowMissingOrigin bool // True by default for non-browser CLI/service clients; set false to require Origin
	AllowNullOrigin    bool // False by default: rejects "Origin: null" (sandboxed iframes / file://)
	CustomCheck        func(r *http.Request, origin string) bool
}

// DefaultOriginPolicy returns a secure default policy: same-host-and-port matching,
// rejecting "Origin: null", and allowing non-browser clients that omit Origin.
func DefaultOriginPolicy() OriginPolicy {
	return OriginPolicy{
		Mode:               OriginSameHost,
		AllowMissingOrigin: true,
		AllowNullOrigin:    false,
	}
}

// Validate checks whether r's Origin header satisfies the policy.
func (p OriginPolicy) Validate(r *http.Request) bool {
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if p.CustomCheck != nil {
		return p.CustomCheck(r, origin)
	}
	if origin == "" {
		return p.AllowMissingOrigin
	}
	if strings.EqualFold(origin, "null") {
		return p.AllowNullOrigin
	}
	if p.Mode == OriginAllowAny {
		return true
	}

	parsed, err := url.Parse(origin)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return false
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" && scheme != "ws" && scheme != "wss" {
		return false
	}

	if p.Mode == OriginAllowList {
		for _, allowed := range p.AllowedOrigins {
			a := strings.TrimSpace(allowed)
			if a == "*" || strings.EqualFold(a, origin) {
				return true
			}
			if strings.HasPrefix(a, "*.") {
				suffix := strings.ToLower(a[1:]) // ".example.com"
				h := strings.ToLower(stripPort(parsed.Host))
				if strings.HasSuffix(h, suffix) && len(h) > len(suffix) {
					return true
				}
			}
		}
		return false
	}

	// OriginSameHost: verify exact host:port equivalence (accounting for default ports 80/443).
	return sameHostAndPort(parsed, r)
}

func sameHostAndPort(originURL *url.URL, r *http.Request) bool {
	oHost, oPort := splitHostAndEffectivePort(originURL.Host, originURL.Scheme)
	reqScheme := "http"
	if r.TLS != nil {
		reqScheme = "https"
	}
	rHost, rPort := splitHostAndEffectivePort(r.Host, reqScheme)
	return strings.EqualFold(oHost, rHost) && oPort == rPort
}

func splitHostAndEffectivePort(hostport, scheme string) (string, string) {
	h, p, err := net.SplitHostPort(hostport)
	if err != nil {
		h = hostport
		switch strings.ToLower(scheme) {
		case "https", "wss":
			p = "443"
		default:
			p = "80"
		}
	}
	return h, p
}

func stripPort(hostport string) string {
	h, _, err := net.SplitHostPort(hostport)
	if err != nil {
		return hostport
	}
	return h
}

// TransportSupportMatrix reports the HTTP transport protocols supported by rawws.
func TransportSupportMatrix() map[string]string {
	return map[string]string{
		"HTTP/1.1 Upgrade (ws:// & wss://)": "Supported & Verified (RFC 6455 baseline)",
		"RFC 7692 permessage-deflate":       "Supported & Verified (server_no_context_takeover; client_no_context_takeover)",
		"HTTP/2 Extended CONNECT (RFC 8441)": "Not enabled by default (requires HTTP/1.1 Upgrade hijackable net.Conn)",
	}
}

// UpgraderConfig configures an RFC 6455 HTTP-to-WebSocket server upgrader.
type UpgraderConfig struct {
	HandshakeTimeout        time.Duration
	MaxMessageBytes         int64
	MessageAssemblyTimeout  time.Duration
	ReadTimeout             time.Duration
	WriteTimeout            time.Duration
	EnableCompression       bool
	CompressionMinBytes     int
	Subprotocols            []string
	RequireSubprotocol      bool
	OriginPolicy            OriginPolicy
	ResponseHeaders         http.Header
	TrustedProxies          []string
}

// DefaultUpgraderConfig returns a secure baseline UpgraderConfig.
func DefaultUpgraderConfig() UpgraderConfig {
	return UpgraderConfig{
		HandshakeTimeout:       5 * time.Second,
		MaxMessageBytes:        1 << 20, // 1 MiB
		MessageAssemblyTimeout: 15 * time.Second,
		ReadTimeout:            60 * time.Second,
		WriteTimeout:           10 * time.Second,
		EnableCompression:      true,
		CompressionMinBytes:    256,
		OriginPolicy:           DefaultOriginPolicy(),
	}
}

// Upgrader performs RFC 6455 opening handshakes on HTTP/1.1 requests.
type Upgrader struct {
	cfg UpgraderConfig
}

// DefaultUpgrader returns an Upgrader initialized with DefaultUpgraderConfig().
func DefaultUpgrader() Upgrader {
	return Upgrader{cfg: DefaultUpgraderConfig()}
}

// Config returns a copy of the Upgrader's configuration.
func (u *Upgrader) Config() UpgraderConfig {
	return u.cfg
}

// SetConfig updates the Upgrader's configuration.
func (u *Upgrader) SetConfig(cfg UpgraderConfig) {
	u.cfg = cfg
}

// NewUpgrader constructs an *Upgrader from cfg.
func NewUpgrader(cfg ...UpgraderConfig) *Upgrader {
	c := DefaultUpgraderConfig()
	if len(cfg) > 0 {
		c = cfg[0]
		if c.MaxMessageBytes <= 0 {
			c.MaxMessageBytes = 1 << 20
		}
		if c.WriteTimeout <= 0 {
			c.WriteTimeout = 10 * time.Second
		}
		if c.CompressionMinBytes <= 0 {
			c.CompressionMinBytes = 256
		}
	}
	return &Upgrader{cfg: c}
}

// Upgrade validates the RFC 6455 opening handshake, enforces OriginPolicy, negotiates
// subprotocol and optional RFC 7692 permessage-deflate, hijacks the underlying connection
// while preserving buffered reader bytes, clears inherited HTTP deadlines, and returns *Conn.
func (u *Upgrader) Upgrade(w http.ResponseWriter, r *http.Request, extraHeaders ...http.Header) (*Conn, error) {
	if u.cfg.MaxMessageBytes <= 0 {
		u.cfg = DefaultUpgraderConfig()
	}
	if r.Method != http.MethodGet {
		http.Error(w, "405 Method Not Allowed: WebSocket upgrade requires GET", http.StatusMethodNotAllowed)
		return nil, &WSError{Code: ErrCodeHandshakeFailed, HTTPStatus: http.StatusMethodNotAllowed, Message: "rawws: method must be GET"}
	}
	if r.ProtoMajor < 1 || (r.ProtoMajor == 1 && r.ProtoMinor < 1) {
		http.Error(w, "400 Bad Request: WebSocket requires HTTP/1.1", http.StatusBadRequest)
		return nil, &WSError{Code: ErrCodeHandshakeFailed, HTTPStatus: http.StatusBadRequest, Message: "rawws: HTTP/1.1 or higher required"}
	}
	if !headerHasToken(r.Header, "Connection", "upgrade") || !headerHasToken(r.Header, "Upgrade", "websocket") {
		http.Error(w, "400 Bad Request: missing Connection/Upgrade websocket headers", http.StatusBadRequest)
		return nil, &WSError{Code: ErrCodeHandshakeFailed, HTTPStatus: http.StatusBadRequest, Message: "rawws: missing Upgrade/Connection headers"}
	}
	if strings.TrimSpace(r.Header.Get("Sec-WebSocket-Version")) != "13" {
		w.Header().Set("Sec-WebSocket-Version", "13")
		http.Error(w, "426 Upgrade Required: Sec-WebSocket-Version 13", http.StatusUpgradeRequired)
		return nil, &WSError{Code: ErrCodeHandshakeFailed, HTTPStatus: http.StatusUpgradeRequired, Message: "rawws: unsupported Sec-WebSocket-Version"}
	}

	wsKey := strings.TrimSpace(r.Header.Get("Sec-WebSocket-Key"))
	rawKey, err := base64.StdEncoding.DecodeString(wsKey)
	if wsKey == "" || err != nil || len(rawKey) != 16 {
		http.Error(w, "400 Bad Request: invalid 16-byte Sec-WebSocket-Key", http.StatusBadRequest)
		return nil, &WSError{Code: ErrCodeHandshakeFailed, HTTPStatus: http.StatusBadRequest, Message: "rawws: invalid Sec-WebSocket-Key"}
	}

	if !u.cfg.OriginPolicy.Validate(r) {
		http.Error(w, "403 Forbidden: Origin rejected", http.StatusForbidden)
		return nil, &WSError{Code: ErrCodeOriginRejected, HTTPStatus: http.StatusForbidden, Message: "rawws: origin rejected by OriginPolicy"}
	}

	clientSubprotos := r.Header.Values("Sec-WebSocket-Protocol")
	selectedSubproto := negotiateSubprotocol(clientSubprotos, u.cfg.Subprotocols)
	if len(u.cfg.Subprotocols) > 0 && selectedSubproto == "" && (u.cfg.RequireSubprotocol || hasNonEmptySubprotocolOffer(clientSubprotos)) {
		http.Error(w, "400 Bad Request: unsupported Sec-WebSocket-Protocol", http.StatusBadRequest)
		return nil, &WSError{Code: ErrCodeHandshakeFailed, HTTPStatus: http.StatusBadRequest, Message: "rawws: unsupported Sec-WebSocket-Protocol requested"}
	}
	compressionAccepted := false
	compressionHeader := ""
	if u.cfg.EnableCompression {
		compressionAccepted, compressionHeader = negotiatePermessageDeflate(r.Header.Values("Sec-WebSocket-Extensions"))
	}

	netConn, brw, err := hijackWriter(w)
	if err != nil {
		http.Error(w, "500 Internal Server Error: connection hijack unsupported", http.StatusInternalServerError)
		return nil, NewWSError(ErrCodeHandshakeFailed, "rawws: ResponseWriter does not support Hijack", err)
	}

	if u.cfg.HandshakeTimeout > 0 {
		_ = netConn.SetWriteDeadline(time.Now().Add(u.cfg.HandshakeTimeout))
	}

	acceptKey := computeAccept(wsKey)
	var resp strings.Builder
	resp.WriteString("HTTP/1.1 101 Switching Protocols\r\n")
	resp.WriteString("Upgrade: websocket\r\n")
	resp.WriteString("Connection: Upgrade\r\n")
	resp.WriteString("Sec-WebSocket-Accept: ")
	resp.WriteString(acceptKey)
	resp.WriteString("\r\n")
	if selectedSubproto != "" {
		resp.WriteString("Sec-WebSocket-Protocol: ")
		resp.WriteString(cleanHeaderValue(selectedSubproto))
		resp.WriteString("\r\n")
	}
	if compressionAccepted && compressionHeader != "" {
		resp.WriteString("Sec-WebSocket-Extensions: ")
		resp.WriteString(compressionHeader)
		resp.WriteString("\r\n")
	}
	for k, vals := range u.cfg.ResponseHeaders {
		for _, v := range vals {
			resp.WriteString(cleanHeaderValue(k))
			resp.WriteString(": ")
			resp.WriteString(cleanHeaderValue(v))
			resp.WriteString("\r\n")
		}
	}
	for _, hdrMap := range extraHeaders {
		for k, vals := range hdrMap {
			for _, v := range vals {
				resp.WriteString(cleanHeaderValue(k))
				resp.WriteString(": ")
				resp.WriteString(cleanHeaderValue(v))
				resp.WriteString("\r\n")
			}
		}
	}
	resp.WriteString("\r\n")

	if _, err := brw.WriteString(resp.String()); err != nil {
		_ = netConn.Close()
		return nil, NewWSError(ErrCodeHandshakeFailed, "rawws: failed writing 101 response", err)
	}
	if err := brw.Flush(); err != nil {
		_ = netConn.Close()
		return nil, NewWSError(ErrCodeHandshakeFailed, "rawws: failed flushing 101 response", err)
	}

	// Clear any inherited net/http server read/write deadlines after upgrade completes.
	_ = netConn.SetDeadline(time.Time{})

	return newConnFromReadWriter(
		netConn,
		brw.Reader,
		true, // isServer
		selectedSubproto,
		resolveRemoteClientAddr(r, u.cfg.TrustedProxies),
		u.cfg.MaxMessageBytes,
		u.cfg.MessageAssemblyTimeout,
		u.cfg.ReadTimeout,
		u.cfg.WriteTimeout,
		compressionAccepted,
		u.cfg.CompressionMinBytes,
	), nil
}

func negotiateSubprotocol(clientHeaders []string, serverSupported []string) string {
	if len(serverSupported) == 0 {
		return ""
	}
	var offered []string
	for _, line := range clientHeaders {
		for _, tok := range strings.Split(line, ",") {
			if clean := strings.TrimSpace(tok); clean != "" {
				offered = append(offered, clean)
			}
		}
	}
	for _, s := range serverSupported {
		for _, c := range offered {
			if s == c {
				return s
			}
		}
	}
	return ""
}

func hasNonEmptySubprotocolOffer(clientHeaders []string) bool {
	for _, line := range clientHeaders {
		for _, tok := range strings.Split(line, ",") {
			if strings.TrimSpace(tok) != "" {
				return true
			}
		}
	}
	return false
}

func resolveRemoteClientAddr(r *http.Request, trustedProxies []string) string {
	remoteHost := stripPort(r.RemoteAddr)
	if len(trustedProxies) > 0 {
		trusted := false
		for _, tp := range trustedProxies {
			if tp == "*" || tp == remoteHost {
				trusted = true
				break
			}
		}
		if trusted {
			if xff := strings.TrimSpace(r.Header.Get("X-Forwarded-For")); xff != "" {
				parts := strings.Split(xff, ",")
				if first := strings.TrimSpace(parts[0]); first != "" {
					return first
				}
			}
		}
	}
	return r.RemoteAddr
}

func hijackWriter(w http.ResponseWriter) (net.Conn, *bufio.ReadWriter, error) {
	rc := http.NewResponseController(w)
	c, rw, err := rc.Hijack()
	if err == nil {
		return c, rw, nil
	}
	if hj, ok := w.(http.Hijacker); ok {
		return hj.Hijack()
	}
	return nil, nil, err
}

// ComputeAcceptKey computes the RFC 6455 Sec-WebSocket-Accept digest for wsKey.
func ComputeAcceptKey(wsKey string) string {
	return computeAccept(wsKey)
}

func computeAccept(wsKey string) string {
	sum := sha1.Sum([]byte(wsKey + wsGUID))
	return base64.StdEncoding.EncodeToString(sum[:])
}

func headerContainsToken(h http.Header, key, tokenLower string) bool {
	return headerHasToken(h, key, tokenLower)
}

func isValidUTF8(b []byte) bool {
	return utf8.Valid(b)
}

func headerHasToken(h http.Header, key, tokenLower string) bool {
	for _, line := range h.Values(key) {
		for _, part := range strings.Split(line, ",") {
			if strings.EqualFold(strings.TrimSpace(part), tokenLower) {
				return true
			}
		}
	}
	return false
}

func cleanHeaderValue(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '\r' || r == '\n' || r == 0 {
			return -1
		}
		return r
	}, s)
}

// =============================================================================
// RFC 6455 Connection Implementation (Server & Client)
// =============================================================================

type connConfig struct {
	isServer               bool
	subprotocol            string
	compression            bool
	compressionMinBytes    int
	maxFrameBytes          int64
	maxMessageBytes        int64
	messageAssemblyTimeout time.Duration
	readTimeout            time.Duration
	writeTimeout           time.Duration
}

func newConn(netConn net.Conn, br *bufio.Reader, _ *bufio.Writer, cfg connConfig) *Conn {
	remote := ""
	if netConn != nil && netConn.RemoteAddr() != nil {
		remote = netConn.RemoteAddr().String()
	}
	maxMsg := cfg.maxMessageBytes
	if maxMsg <= 0 {
		maxMsg = cfg.maxFrameBytes
	}
	return newConnFromReadWriter(
		netConn,
		br,
		cfg.isServer,
		cfg.subprotocol,
		remote,
		maxMsg,
		cfg.messageAssemblyTimeout,
		cfg.readTimeout,
		cfg.writeTimeout,
		cfg.compression,
		cfg.compressionMinBytes,
	)
}

// Conn represents a full-duplex RFC 6455 WebSocket connection.
// ReadMessage must be called by a single reader goroutine; WriteMessage, WriteText,
// WriteBinary, WriteJSON, WritePing, WritePong, and Close are safe for concurrent callers.
type Conn struct {
	netConn                net.Conn
	br                     *bufio.Reader
	isServer               bool
	subprotocol            string
	remoteAddr             string
	maxMessageBytes        int64
	messageAssemblyTimeout time.Duration
	readTimeout            time.Duration
	writeTimeout           time.Duration
	compressionEnabled     bool
	compressionMinBytes    int

	readMu        sync.Mutex
	writeMu       sync.Mutex
	closeSent     atomic.Bool
	closeReceived atomic.Bool
	closed        atomic.Bool
	lastPongNano  atomic.Int64

	pongHandler func(appData []byte)
	pingHandler func(appData []byte)
}

func newConnFromReadWriter(
	netConn net.Conn,
	existingReader *bufio.Reader,
	isServer bool,
	subprotocol string,
	remoteAddr string,
	maxMessageBytes int64,
	assemblyTimeout time.Duration,
	readTimeout time.Duration,
	writeTimeout time.Duration,
	compressionEnabled bool,
	compressionMinBytes int,
) *Conn {
	if maxMessageBytes <= 0 {
		maxMessageBytes = 1 << 20
	}
	if writeTimeout <= 0 {
		writeTimeout = 10 * time.Second
	}
	if compressionMinBytes <= 0 {
		compressionMinBytes = 256
	}
	br := existingReader
	if br == nil {
		br = bufio.NewReaderSize(netConn, 8192)
	}
	return &Conn{
		netConn:                netConn,
		br:                     br,
		isServer:               isServer,
		subprotocol:            subprotocol,
		remoteAddr:             remoteAddr,
		maxMessageBytes:        maxMessageBytes,
		messageAssemblyTimeout: assemblyTimeout,
		readTimeout:            readTimeout,
		writeTimeout:           writeTimeout,
		compressionEnabled:     compressionEnabled,
		compressionMinBytes:    compressionMinBytes,
	}
}

// NetConn returns the underlying net.Conn.
func (c *Conn) NetConn() net.Conn { return c.netConn }

// Subprotocol returns the negotiated WebSocket subprotocol, if any.
func (c *Conn) Subprotocol() string { return c.subprotocol }

// RemoteAddr returns the remote peer address.
func (c *Conn) RemoteAddr() string { return c.remoteAddr }

// CompressionEnabled reports whether RFC 7692 permessage-deflate was negotiated.
func (c *Conn) CompressionEnabled() bool { return c.compressionEnabled }

// SetPongHandler registers an optional callback invoked when a Pong control frame arrives.
func (c *Conn) SetPongHandler(fn func(appData []byte)) {
	c.readMu.Lock()
	c.pongHandler = fn
	c.readMu.Unlock()
}

// SetPingHandler registers an optional callback invoked when a Ping control frame arrives.
func (c *Conn) SetPingHandler(fn func(appData []byte)) {
	c.readMu.Lock()
	c.pingHandler = fn
	c.readMu.Unlock()
}

// ReadMessage reads the next complete data message (Text or Binary), transparently
// handling interleaved Ping, Pong, and Close control frames, multi-frame continuation
// reassembly, RFC 7692 decompression, and RFC 6455 UTF-8 validation.
func (c *Conn) ReadMessage(ctx context.Context) (MessageType, []byte, error) {
	c.readMu.Lock()
	defer c.readMu.Unlock()

	var assembled []byte
	var messageOpcode byte
	var messageCompressed bool
	inFragment := false
	var assemblyDeadline time.Time

	for {
		if err := ctx.Err(); err != nil {
			return 0, nil, NewWSError(ErrCodeCancelled, "rawws: ReadMessage cancelled", err)
		}
		if c.closed.Load() {
			return 0, nil, ErrClosed
		}

		// Set read deadline: if we are mid-fragmentation and MessageAssemblyTimeout > 0,
		// enforce the non-resetting whole-message assembly deadline so slow peers cannot
		// trickle 1-byte continuation frames forever!
		if inFragment && !assemblyDeadline.IsZero() {
			_ = c.netConn.SetReadDeadline(assemblyDeadline)
		} else if dl, ok := ctx.Deadline(); ok {
			_ = c.netConn.SetReadDeadline(dl)
		} else if c.readTimeout > 0 {
			_ = c.netConn.SetReadDeadline(time.Now().Add(c.readTimeout))
		} else {
			_ = c.netConn.SetReadDeadline(time.Time{})
		}

		var hdr [2]byte
		if _, err := io.ReadFull(c.br, hdr[:]); err != nil {
			if errors.Is(err, io.EOF) {
				return 0, nil, &CloseError{Code: CloseAbnormalClosure, Reason: "unexpected EOF"}
			}
			return 0, nil, err
		}

		fin := (hdr[0] & 0x80) != 0
		rsv1 := (hdr[0] & 0x40) != 0
		rsv2 := (hdr[0] & 0x20) != 0
		rsv3 := (hdr[0] & 0x10) != 0
		opcode := hdr[0] & 0x0F
		masked := (hdr[1] & 0x80) != 0
		lenCode := hdr[1] & 0x7F

		// RFC 6455 Section 5.2: RSV2 and RSV3 MUST be 0; RSV1 MUST be 0 unless
		// permessage-deflate is enabled AND this is the initial data frame (opcode 1 or 2).
		if rsv2 || rsv3 || (rsv1 && (!c.compressionEnabled || (opcode != OpText && opcode != OpBinary))) {
			_ = c.Close(CloseProtocolError, "invalid RSV bits")
			return 0, nil, NewWSError(ErrCodeProtocolError, "rawws: nonzero unsupported RSV bits", ErrProtocolError)
		}

		// RFC 6455 Section 5.1: Client->Server MUST be masked; Server->Client MUST NOT be masked.
		if c.isServer && !masked {
			_ = c.Close(CloseProtocolError, "client frame must be masked")
			return 0, nil, ErrUnmaskedClientFrame
		}
		if !c.isServer && masked {
			_ = c.Close(CloseProtocolError, "server frame must not be masked")
			return 0, nil, ErrMaskedServerFrame
		}

		isControl := (opcode & 0x08) != 0
		if isControl {
			// RFC 6455 Section 5.5: Control frames MUST NOT be fragmented (FIN=1)
			// and MUST have payload length <= 125 bytes.
			if !fin || lenCode > 125 {
				_ = c.Close(CloseProtocolError, "invalid control frame")
				return 0, nil, NewWSError(ErrCodeProtocolError, "rawws: fragmented or oversized control frame", ErrProtocolError)
			}
		}

		payloadLen := int64(lenCode)
		switch lenCode {
		case 126:
			var ext [2]byte
			if _, err := io.ReadFull(c.br, ext[:]); err != nil {
				return 0, nil, NewWSError(ErrCodeProtocolError, "rawws: truncated 16-bit extended length", io.ErrUnexpectedEOF)
			}
			u16 := binary.BigEndian.Uint16(ext[:])
			// RFC 6455 Section 5.2: minimal length encoding required (must be >= 126).
			if u16 < 126 {
				_ = c.Close(CloseProtocolError, "non-minimal 16-bit payload length")
				return 0, nil, NewWSError(ErrCodeProtocolError, "rawws: non-minimal 16-bit payload length", ErrProtocolError)
			}
			payloadLen = int64(u16)

		case 127:
			var ext [8]byte
			if _, err := io.ReadFull(c.br, ext[:]); err != nil {
				return 0, nil, NewWSError(ErrCodeProtocolError, "rawws: truncated 64-bit extended length", io.ErrUnexpectedEOF)
			}
			u64 := binary.BigEndian.Uint64(ext[:])
			// RFC 6455 Section 5.2: MSB must be 0, and minimal length encoding requires >= 65536.
			if (u64&(1<<63)) != 0 || u64 < 65536 {
				_ = c.Close(CloseProtocolError, "invalid or non-minimal 64-bit payload length")
				return 0, nil, NewWSError(ErrCodeProtocolError, "rawws: invalid or non-minimal 64-bit payload length", ErrProtocolError)
			}
			if u64 > uint64(c.maxMessageBytes) {
				_ = c.Close(CloseMessageTooBig, "message exceeds MaxMessageBytes")
				return 0, nil, ErrMessageTooLarge
			}
			payloadLen = int64(u64)
		}

		if !isControl && payloadLen+int64(len(assembled)) > c.maxMessageBytes {
			_ = c.Close(CloseMessageTooBig, "message exceeds MaxMessageBytes")
			return 0, nil, ErrMessageTooLarge
		}

		var maskKey [4]byte
		if masked {
			if _, err := io.ReadFull(c.br, maskKey[:]); err != nil {
				return 0, nil, NewWSError(ErrCodeProtocolError, "rawws: truncated masking key", io.ErrUnexpectedEOF)
			}
		}

		frameBuf := make([]byte, payloadLen)
		if payloadLen > 0 {
			if _, err := io.ReadFull(c.br, frameBuf); err != nil {
				return 0, nil, NewWSError(ErrCodeProtocolError, "rawws: truncated frame payload", io.ErrUnexpectedEOF)
			}
			if masked {
				unmaskBytes(frameBuf, maskKey)
			}
		}

		switch opcode {
		case OpClose:
			c.closeReceived.Store(true)
			if len(frameBuf) == 1 {
				// RFC 6455 Section 5.5.1: Close body of 1 byte is illegal.
				_ = c.Close(CloseProtocolError, "invalid 1-byte close payload")
				return 0, nil, NewWSError(ErrCodeProtocolError, "rawws: invalid 1-byte close frame", ErrProtocolError)
			}
			code := CloseNormalClosure
			var reason string
			if len(frameBuf) >= 2 {
				code = binary.BigEndian.Uint16(frameBuf[:2])
				if !IsValidWireCloseCode(code) {
					_ = c.Close(CloseProtocolError, "invalid close code")
					return 0, nil, ErrInvalidCloseCode
				}
				reasonBytes := frameBuf[2:]
				if !utf8.Valid(reasonBytes) {
					_ = c.Close(CloseInvalidFramePayloadData, "invalid UTF-8 close reason")
					return 0, nil, ErrInvalidUTF8
				}
				reason = string(reasonBytes)
			}
			_ = c.Close(code, reason)
			return 0, nil, &CloseError{Code: code, Reason: reason}

		case OpPing:
			if c.pingHandler != nil {
				c.pingHandler(frameBuf)
			}
			_ = c.WritePong(ctx, frameBuf)
			continue

		case OpPong:
			c.lastPongNano.Store(time.Now().UnixNano())
			if c.pongHandler != nil {
				c.pongHandler(frameBuf)
			}
			continue

		case OpText, OpBinary:
			if inFragment {
				_ = c.Close(CloseProtocolError, "new data frame before FIN")
				return 0, nil, NewWSError(ErrCodeProtocolError, "rawws: unexpected new data opcode during fragmentation", ErrProtocolError)
			}
			if fin {
				finalPayload, err := c.finalizeMessagePayload(opcode, rsv1, frameBuf)
				if err != nil {
					return 0, nil, err
				}
				if opcode == OpText {
					return MessageText, finalPayload, nil
				}
				return MessageBinary, finalPayload, nil
			}
			inFragment = true
			messageOpcode = opcode
			messageCompressed = rsv1
			if c.messageAssemblyTimeout > 0 {
				assemblyDeadline = time.Now().Add(c.messageAssemblyTimeout)
			}
			assembled = append(assembled[:0], frameBuf...)

		case OpContinuation:
			if !inFragment {
				_ = c.Close(CloseProtocolError, "unexpected continuation frame")
				return 0, nil, NewWSError(ErrCodeProtocolError, "rawws: continuation frame without initial data frame", ErrProtocolError)
			}
			assembled = append(assembled, frameBuf...)
			if fin {
				rawComplete := assembled
				assembled = nil
				inFragment = false
				assemblyDeadline = time.Time{}

				finalPayload, err := c.finalizeMessagePayload(messageOpcode, messageCompressed, rawComplete)
				if err != nil {
					return 0, nil, err
				}
				if messageOpcode == OpText {
					return MessageText, finalPayload, nil
				}
				return MessageBinary, finalPayload, nil
			}

		default:
			_ = c.Close(CloseProtocolError, "unsupported opcode")
			return 0, nil, NewWSError(ErrCodeProtocolError, fmt.Sprintf("rawws: unknown opcode 0x%x", opcode), ErrProtocolError)
		}
	}
}

func (c *Conn) finalizeMessagePayload(opcode byte, compressed bool, data []byte) ([]byte, error) {
	out := data
	if compressed {
		var err error
		out, err = decompressDeflate(data, c.maxMessageBytes)
		if err != nil {
			if errors.Is(err, ErrMessageTooLarge) {
				_ = c.Close(CloseMessageTooBig, "decompressed message too big")
			} else {
				_ = c.Close(CloseProtocolError, "invalid deflate stream")
			}
			return nil, err
		}
	}
	// RFC 6455 Section 5.6 & 8.1: Text messages MUST be valid UTF-8.
	if opcode == OpText && !utf8.Valid(out) {
		_ = c.Close(CloseInvalidFramePayloadData, "invalid UTF-8 text payload")
		return nil, ErrInvalidUTF8
	}
	return out, nil
}

func unmaskBytes(b []byte, key [4]byte) {
	for i := range b {
		b[i] ^= key[i&3]
	}
}

// WriteMessage writes a complete Text or Binary message over the WebSocket connection.
func (c *Conn) WriteMessage(ctx context.Context, msgType MessageType, payload []byte) error {
	return c.writePreparedMessage(ctx, msgType, payload, nil, false, false)
}

func (c *Conn) writePreparedMessage(ctx context.Context, msgType MessageType, payload, preCompressed []byte, compressionAttempted, preValidatedUTF8 bool) error {
	if c.closed.Load() || c.closeSent.Load() {
		return ErrClosed
	}
	opcode := OpText
	if msgType == MessageBinary {
		opcode = OpBinary
	}
	if opcode == OpText && !preValidatedUTF8 && !utf8.Valid(payload) {
		return ErrInvalidUTF8
	}

	var rsv1 bool
	out := payload
	if c.compressionEnabled && len(payload) >= c.compressionMinBytes {
		if compressionAttempted {
			if len(preCompressed) > 0 && len(preCompressed) < len(payload) {
				out = preCompressed
				rsv1 = true
			}
		} else if comp, err := compressDeflate(payload, flate.DefaultCompression); err == nil && len(comp) < len(payload) {
			out = comp
			rsv1 = true
		}
	}
	return c.writeRawFrame(ctx, true, rsv1, opcode, out)
}

// WriteText writes a UTF-8 text message.
func (c *Conn) WriteText(ctx context.Context, text string) error {
	return c.WriteMessage(ctx, MessageText, []byte(text))
}

// WriteBinary writes a binary message.
func (c *Conn) WriteBinary(ctx context.Context, data []byte) error {
	return c.WriteMessage(ctx, MessageBinary, data)
}

// WriteJSON marshals v to JSON and writes it as a UTF-8 text message.
func (c *Conn) WriteJSON(ctx context.Context, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return c.WriteMessage(ctx, MessageText, data)
}

// ReadJSON reads the next message and unmarshals its JSON payload into dst.
func (c *Conn) ReadJSON(ctx context.Context, dst any) error {
	_, data, err := c.ReadMessage(ctx)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, dst)
}

// LastPong returns the timestamp of the most recently received Pong control frame, or zero time.
func (c *Conn) LastPong() time.Time {
	ns := c.lastPongNano.Load()
	if ns <= 0 {
		return time.Time{}
	}
	return time.Unix(0, ns)
}

// Ping sends an RFC 6455 Ping control frame (alias for WritePing).
func (c *Conn) Ping(ctx context.Context, appData []byte) error {
	return c.WritePing(ctx, appData)
}

// WriteFragmented writes a message split across multiple RFC 6455 fragments of at most chunkSize bytes.
func (c *Conn) WriteFragmented(ctx context.Context, msgType MessageType, payload []byte, chunkSize int) error {
	if c.closed.Load() || c.closeSent.Load() {
		return ErrClosed
	}
	if chunkSize <= 0 {
		chunkSize = 1024
	}
	firstOp := OpText
	if msgType == MessageBinary {
		firstOp = OpBinary
	}
	if firstOp == OpText && !utf8.Valid(payload) {
		return ErrInvalidUTF8
	}
	if len(payload) == 0 {
		return c.writeRawFrame(ctx, true, false, firstOp, nil)
	}
	for offset := 0; offset < len(payload); offset += chunkSize {
		end := offset + chunkSize
		fin := false
		if end >= len(payload) {
			end = len(payload)
			fin = true
		}
		op := OpContinuation
		if offset == 0 {
			op = firstOp
		}
		if err := c.writeRawFrame(ctx, fin, false, op, payload[offset:end]); err != nil {
			return err
		}
	}
	return nil
}

// WritePing sends an RFC 6455 Ping control frame (payload <= 125 bytes).
func (c *Conn) WritePing(ctx context.Context, appData []byte) error {
	if len(appData) > 125 {
		return NewWSError(ErrCodeProtocolError, "rawws: ping payload exceeds 125 bytes", ErrProtocolError)
	}
	return c.writeRawFrame(ctx, true, false, OpPing, appData)
}

// WritePong sends an RFC 6455 Pong control frame (payload <= 125 bytes).
func (c *Conn) WritePong(ctx context.Context, appData []byte) error {
	if len(appData) > 125 {
		appData = appData[:125]
	}
	return c.writeRawFrame(ctx, true, false, OpPong, appData)
}

func (c *Conn) writeRawFrame(ctx context.Context, fin bool, rsv1 bool, opcode byte, payload []byte) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()

	if c.closed.Load() {
		return ErrClosed
	}

	if ctx != nil {
		if dl, ok := ctx.Deadline(); ok {
			_ = c.netConn.SetWriteDeadline(dl)
		} else if c.writeTimeout > 0 {
			_ = c.netConn.SetWriteDeadline(time.Now().Add(c.writeTimeout))
		}
	} else if c.writeTimeout > 0 {
		_ = c.netConn.SetWriteDeadline(time.Now().Add(c.writeTimeout))
	}

	var hdr [14]byte
	if fin {
		hdr[0] |= 0x80
	}
	if rsv1 {
		hdr[0] |= 0x40
	}
	hdr[0] |= opcode & 0x0F

	maskBit := byte(0)
	if !c.isServer {
		maskBit = 0x80
	}

	n := len(payload)
	hdrLen := 2
	switch {
	case n <= 125:
		hdr[1] = maskBit | byte(n)
	case n <= 65535:
		hdr[1] = maskBit | 126
		binary.BigEndian.PutUint16(hdr[2:4], uint16(n))
		hdrLen = 4
	default:
		hdr[1] = maskBit | 127
		binary.BigEndian.PutUint64(hdr[2:10], uint64(n))
		hdrLen = 10
	}

	var maskKey [4]byte
	if !c.isServer {
		if _, err := rand.Read(maskKey[:]); err != nil {
			return err
		}
		copy(hdr[hdrLen:hdrLen+4], maskKey[:])
		hdrLen += 4
	}

	frameTotal := hdrLen + n
	var (
		bufPtr *[]byte
		buf    []byte
	)
	if frameTotal <= maxPooledWSBufferCap {
		bufPtr = wsFrameScratchPool.Get().(*[]byte)
		if cap(*bufPtr) < frameTotal {
			nb := make([]byte, frameTotal)
			bufPtr = &nb
		}
		buf = (*bufPtr)[:frameTotal]
		defer func() {
			if cap(*bufPtr) <= maxPooledWSBufferCap {
				wsFrameScratchPool.Put(bufPtr)
			}
		}()
	} else {
		buf = make([]byte, frameTotal)
	}
	copy(buf[:hdrLen], hdr[:hdrLen])
	if n > 0 {
		copy(buf[hdrLen:], payload)
		if !c.isServer {
			unmaskBytes(buf[hdrLen:], maskKey)
		}
	}

	written := 0
	for written < len(buf) {
		nw, err := c.netConn.Write(buf[written:])
		if nw > 0 {
			written += nw
		}
		if err != nil {
			c.closed.Store(true)
			_ = c.netConn.Close()
			return err
		}
	}
	return nil
}

// Close sends an RFC 6455 Close control frame (if not already sent) and closes the underlying connection.
// Repeated calls are safe and idempotent.
func (c *Conn) Close(code uint16, reason string) error {
	if c == nil || c.netConn == nil {
		return nil
	}
	if c.closeSent.CompareAndSwap(false, true) && !c.closed.Load() {
		if !IsValidWireCloseCode(code) {
			code = CloseNormalClosure
		}
		reasonBytes := []byte(reason)
		if len(reasonBytes) > 123 {
			reasonBytes = reasonBytes[:123]
			for len(reasonBytes) > 0 && !utf8.Valid(reasonBytes) {
				reasonBytes = reasonBytes[:len(reasonBytes)-1]
			}
		}
		payload := make([]byte, 2+len(reasonBytes))
		binary.BigEndian.PutUint16(payload[:2], code)
		copy(payload[2:], reasonBytes)
		closeCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = c.writeRawFrame(closeCtx, true, false, OpClose, payload)
		cancel()
	}
	if c.closed.CompareAndSwap(false, true) {
		return c.netConn.Close()
	}
	return nil
}
