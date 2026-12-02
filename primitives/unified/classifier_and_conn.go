package unified

import (
	"bytes"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// MatchResult represents the outcome of evaluating a ProtocolMatcher against buffered initial bytes.
type MatchResult uint8

const (
	// MatchImpossible indicates the buffered bytes cannot belong to this protocol.
	MatchImpossible MatchResult = iota
	// MatchNeedMore indicates the buffered bytes are a valid prefix, so more bytes are needed.
	MatchNeedMore
	// MatchDefinite indicates the buffered bytes uniquely identify this protocol.
	MatchDefinite
)

func (m MatchResult) String() string {
	switch m {
	case MatchImpossible:
		return "IMPOSSIBLE"
	case MatchNeedMore:
		return "NEED_MORE"
	case MatchDefinite:
		return "DEFINITE"
	default:
		return "UNKNOWN"
	}
}

// ProtocolMatcher evaluates initial bytes on a TCP connection to select a target protocol.
type ProtocolMatcher interface {
	// Name returns the unique identifier of the target protocol or service.
	Name() string
	// DeclaredPrefixes returns the fixed initial byte signatures recognized by this matcher
	// for startup conflict and prefix-overlap detection.
	DeclaredPrefixes() [][]byte
	// Match inspects the initial bytes read so far and returns MatchImpossible, MatchNeedMore, or MatchDefinite.
	Match(data []byte) MatchResult
}

var http1Methods = [][]byte{
	[]byte("GET "),
	[]byte("POST "),
	[]byte("PUT "),
	[]byte("DELETE "),
	[]byte("HEAD "),
	[]byte("OPTIONS "),
	[]byte("PATCH "),
	[]byte("CONNECT "),
	[]byte("TRACE "),
}

var http2ClientPreface = []byte("PRI * HTTP/2.0\r\n\r\nSM\r\n\r\n")

var tcpEnvelopeV1Magic = []byte{'R', 'T', 0x01}

// HTTP1Matcher deterministically matches standard HTTP/1.x request method prefixes.
type HTTP1Matcher struct{}

func (HTTP1Matcher) Name() string               { return "http/1.1" }
func (HTTP1Matcher) DeclaredPrefixes() [][]byte { return http1Methods }

func matchSinglePrefix(data, m []byte) MatchResult {
	if len(data) >= len(m) {
		if bytes.Equal(data[:len(m)], m) {
			return MatchDefinite
		}
		return MatchImpossible
	}
	if bytes.Equal(data, m[:len(data)]) {
		return MatchNeedMore
	}
	return MatchImpossible
}

func (HTTP1Matcher) Match(data []byte) MatchResult {
	if len(data) == 0 {
		return MatchNeedMore
	}
	switch data[0] {
	case 'G':
		return matchSinglePrefix(data, http1Methods[0]) // "GET "
	case 'P':
		// "POST ", "PUT ", "PATCH "
		if len(data) == 1 {
			return MatchNeedMore
		}
		switch data[1] {
		case 'O':
			return matchSinglePrefix(data, http1Methods[1])
		case 'U':
			return matchSinglePrefix(data, http1Methods[2])
		case 'A':
			return matchSinglePrefix(data, http1Methods[6])
		default:
			return MatchImpossible
		}
	case 'D':
		return matchSinglePrefix(data, http1Methods[3]) // "DELETE "
	case 'H':
		return matchSinglePrefix(data, http1Methods[4]) // "HEAD "
	case 'O':
		return matchSinglePrefix(data, http1Methods[5]) // "OPTIONS "
	case 'C':
		return matchSinglePrefix(data, http1Methods[7]) // "CONNECT "
	case 'T':
		return matchSinglePrefix(data, http1Methods[8]) // "TRACE "
	default:
		return MatchImpossible
	}
}

// HTTP2PrefaceMatcher deterministically matches the 24-byte RFC 9113 HTTP/2 client connection preface.
type HTTP2PrefaceMatcher struct{}

func (HTTP2PrefaceMatcher) Name() string               { return "h2c" }
func (HTTP2PrefaceMatcher) DeclaredPrefixes() [][]byte { return [][]byte{http2ClientPreface} }

func (HTTP2PrefaceMatcher) Match(data []byte) MatchResult {
	if len(data) == 0 {
		return MatchNeedMore
	}
	if len(data) >= len(http2ClientPreface) {
		if bytes.Equal(data[:len(http2ClientPreface)], http2ClientPreface) {
			return MatchDefinite
		}
		return MatchImpossible
	}
	if bytes.Equal(data, http2ClientPreface[:len(data)]) {
		return MatchNeedMore
	}
	return MatchImpossible
}

// TCPEnvelopeV1Matcher deterministically matches RawGo TCP Envelope v1 ('R', 'T', 0x01).
type TCPEnvelopeV1Matcher struct{}

func (TCPEnvelopeV1Matcher) Name() string               { return "rawgo-tcp-v1" }
func (TCPEnvelopeV1Matcher) DeclaredPrefixes() [][]byte { return [][]byte{tcpEnvelopeV1Magic} }

func (TCPEnvelopeV1Matcher) Match(data []byte) MatchResult {
	if len(data) == 0 {
		return MatchNeedMore
	}
	if len(data) >= len(tcpEnvelopeV1Magic) {
		if bytes.Equal(data[:len(tcpEnvelopeV1Magic)], tcpEnvelopeV1Magic) {
			return MatchDefinite
		}
		return MatchImpossible
	}
	if bytes.Equal(data, tcpEnvelopeV1Magic[:len(data)]) {
		return MatchNeedMore
	}
	return MatchImpossible
}

// ExactPrefixMatcher matches one or more fixed non-empty byte prefixes for a custom TCP service.
type ExactPrefixMatcher struct {
	ServiceName string
	Prefixes    [][]byte
}

// NewPrefixMatcher creates an ExactPrefixMatcher for serviceName with one or more byte prefixes.
func NewPrefixMatcher(serviceName string, prefixes ...[]byte) *ExactPrefixMatcher {
	cp := make([][]byte, 0, len(prefixes))
	for _, p := range prefixes {
		if len(p) > 0 {
			cp = append(cp, append([]byte(nil), p...))
		}
	}
	return &ExactPrefixMatcher{ServiceName: serviceName, Prefixes: cp}
}

func (m *ExactPrefixMatcher) Name() string               { return m.ServiceName }
func (m *ExactPrefixMatcher) DeclaredPrefixes() [][]byte { return m.Prefixes }

func (m *ExactPrefixMatcher) Match(data []byte) MatchResult {
	if len(m.Prefixes) == 0 {
		return MatchImpossible
	}
	if len(data) == 0 {
		return MatchNeedMore
	}
	needMore := false
	for _, p := range m.Prefixes {
		if len(p) == 0 {
			continue
		}
		if len(data) >= len(p) {
			if bytes.Equal(data[:len(p)], p) {
				return MatchDefinite
			}
		} else {
			if bytes.Equal(data, p[:len(data)]) {
				needMore = true
			}
		}
	}
	if needMore {
		return MatchNeedMore
	}
	return MatchImpossible
}

// CustomMatcher wraps a custom matching function with declared prefixes for startup conflict verification.
type CustomMatcher struct {
	ServiceName string
	Prefixes    [][]byte
	MatchFunc   func(data []byte) MatchResult
}

func (m *CustomMatcher) Name() string               { return m.ServiceName }
func (m *CustomMatcher) DeclaredPrefixes() [][]byte { return m.Prefixes }
func (m *CustomMatcher) Match(data []byte) MatchResult {
	if m == nil || m.MatchFunc == nil {
		return MatchImpossible
	}
	return m.MatchFunc(data)
}

// inspectTLSClientHello checks whether data begins with a valid TLS Handshake record header
// (ContentType 0x16, Version 0x03 0x00..0x04, Length 1..16384).
func inspectTLSClientHello(data []byte) MatchResult {
	if len(data) == 0 {
		return MatchNeedMore
	}
	if data[0] != 0x16 {
		return MatchImpossible
	}
	if len(data) == 1 {
		return MatchNeedMore
	}
	if data[1] != 0x03 {
		return MatchImpossible
	}
	if len(data) == 2 {
		return MatchNeedMore
	}
	if data[2] > 0x04 {
		return MatchImpossible
	}
	if len(data) < 5 {
		return MatchNeedMore
	}
	recLen := binary.BigEndian.Uint16(data[3:5])
	if recLen == 0 || recLen > 16384 {
		return MatchImpossible
	}
	return MatchDefinite
}

// validatePrefixDisjointness ensures no two matchers declare identical or prefix-overlapping signatures,
// and no matcher collides with the TLS handshake record header (0x16 0x03).
func validateProtocolMatchers(matchers []ProtocolMatcher, maxClassifyBytes int) error {
	type entry struct {
		owner  string
		prefix []byte
	}
	var all []entry

	for _, m := range matchers {
		if m == nil {
			continue
		}
		name := strings.TrimSpace(m.Name())
		if name == "" {
			return &UnifiedError{
				Code:    ErrCodeConflictingProtocolSelector,
				Message: "protocol matcher Name() must not be empty",
			}
		}
		prefixes := m.DeclaredPrefixes()
		if len(prefixes) == 0 {
			return &UnifiedError{
				Code:    ErrCodeConflictingProtocolSelector,
				Message: fmt.Sprintf("protocol matcher %q must declare at least one non-empty prefix", name),
			}
		}
		for _, p := range prefixes {
			if len(p) == 0 {
				return &UnifiedError{
					Code:    ErrCodeConflictingProtocolSelector,
					Message: fmt.Sprintf("protocol matcher %q contains an empty byte prefix", name),
				}
			}
			if maxClassifyBytes > 0 && len(p) > maxClassifyBytes {
				return &UnifiedError{
					Code:    ErrCodeConflictingProtocolSelector,
					Message: fmt.Sprintf("protocol matcher %q prefix length (%d) exceeds MaxClassificationBytes (%d)", name, len(p), maxClassifyBytes),
				}
			}
			if p[0] == 0x16 && (len(p) == 1 || p[1] == 0x03) {
				return &UnifiedError{
					Code:    ErrCodeConflictingProtocolSelector,
					Message: fmt.Sprintf("protocol matcher %q prefix %x collides with TLS record header (0x16 0x03)", name, p),
				}
			}
			for _, prev := range all {
				if bytes.HasPrefix(p, prev.prefix) || bytes.HasPrefix(prev.prefix, p) {
					return &UnifiedError{
						Code: ErrCodeConflictingProtocolSelector,
						Message: fmt.Sprintf(
							"ambiguous prefix overlap between %q (%q / 0x%x) and %q (%q / 0x%x)",
							prev.owner, sanitizePrintable(prev.prefix), prev.prefix,
							name, sanitizePrintable(p), p,
						),
					}
				}
			}
			all = append(all, entry{owner: name, prefix: p})
		}
	}
	return nil
}

func sanitizePrintable(b []byte) string {
	var sb strings.Builder
	for _, c := range b {
		if c >= 32 && c <= 126 {
			sb.WriteByte(c)
		} else {
			sb.WriteString(fmt.Sprintf("\\x%02x", c))
		}
	}
	return sb.String()
}

// =============================================================================
// PrebufferedConn — Zero-Loss Byte Preservation Wrapper
// =============================================================================

// PrebufferedConn wraps a net.Conn and replays bytes consumed during TLS detection
// or protocol classification before reading from the underlying connection.
// Once the prebuffered slice is fully consumed, its backing array is released.
type PrebufferedConn struct {
	net.Conn
	drained   atomic.Bool
	mu        sync.Mutex
	buf       []byte
	inlineBuf [32]byte
	offset    int
	tlsState  *tls.ConnectionState
	proto     string
}

// NewPrebufferedConn wraps conn with initial prefix bytes that will be returned first by Read.
func NewPrebufferedConn(conn net.Conn, initial []byte, tlsState *tls.ConnectionState, selectedProto string) *PrebufferedConn {
	pc := &PrebufferedConn{
		Conn:     conn,
		tlsState: tlsState,
		proto:    selectedProto,
	}
	if len(initial) == 0 {
		pc.drained.Store(true)
		return pc
	}
	if len(initial) <= len(pc.inlineBuf) {
		copy(pc.inlineBuf[:len(initial)], initial)
		pc.buf = pc.inlineBuf[:len(initial)]
	} else {
		copied := make([]byte, len(initial))
		copy(copied, initial)
		pc.buf = copied
	}
	return pc
}

// Read drains any remaining prebuffered classification bytes before reading from the underlying net.Conn.
func (c *PrebufferedConn) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if c.drained.Load() {
		return c.Conn.Read(p)
	}
	c.mu.Lock()
	if c.offset < len(c.buf) {
		n := copy(p, c.buf[c.offset:])
		c.offset += n
		if c.offset >= len(c.buf) {
			c.buf = nil
			c.offset = 0
			c.drained.Store(true)
		}
		c.mu.Unlock()
		return n, nil
	}
	c.drained.Store(true)
	c.mu.Unlock()
	return c.Conn.Read(p)
}

// WriteTo flushes any remaining prebuffered classification bytes to w and then
// delegates to io.Copy(w, c.Conn), preserving kernel splice/sendfile fast paths.
func (c *PrebufferedConn) WriteTo(w io.Writer) (int64, error) {
	if c == nil || c.Conn == nil {
		return 0, net.ErrClosed
	}
	var total int64
	if !c.drained.Load() {
		c.mu.Lock()
		for c.offset < len(c.buf) {
			nw, err := w.Write(c.buf[c.offset:])
			if nw > 0 {
				c.offset += nw
				total += int64(nw)
			}
			if err != nil {
				if c.offset >= len(c.buf) {
					c.buf = nil
					c.offset = 0
					c.drained.Store(true)
				}
				c.mu.Unlock()
				return total, err
			}
			if nw == 0 {
				c.mu.Unlock()
				return total, io.ErrShortWrite
			}
		}
		c.buf = nil
		c.offset = 0
		c.drained.Store(true)
		c.mu.Unlock()
	}
	n, err := io.Copy(w, c.Conn)
	return total + n, err
}

// ReadFrom delegates directly to io.Copy(c.Conn, r), preserving kernel sendfile/splice fast paths.
func (c *PrebufferedConn) ReadFrom(r io.Reader) (int64, error) {
	if c == nil || c.Conn == nil {
		return 0, net.ErrClosed
	}
	return io.Copy(c.Conn, r)
}

// PrebufferedBytesRemaining returns the number of classification bytes not yet consumed by Read.
func (c *PrebufferedConn) PrebufferedBytesRemaining() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.offset >= len(c.buf) {
		return 0
	}
	return len(c.buf) - c.offset
}

// SelectedProtocol returns the protocol identifier assigned during classification or ALPN.
func (c *PrebufferedConn) SelectedProtocol() string {
	return c.proto
}

// Unwrap returns the underlying net.Conn for native capability inspection.
func (c *PrebufferedConn) Unwrap() net.Conn {
	if c == nil {
		return nil
	}
	return c.Conn
}

// TLSConnectionState returns the TLS connection state if this connection was established over TLS.
func (c *PrebufferedConn) TLSConnectionState() (tls.ConnectionState, bool) {
	if c == nil {
		return tls.ConnectionState{}, false
	}
	if c.tlsState != nil {
		return *c.tlsState, true
	}
	cur := c.Conn
	for cur != nil {
		if tc, ok := cur.(*tls.Conn); ok {
			st := tc.ConnectionState()
			if st.HandshakeComplete {
				return st, true
			}
		}
		if tp, ok := cur.(interface {
			TLSConnectionState() (tls.ConnectionState, bool)
		}); ok {
			return tp.TLSConnectionState()
		}
		if uw, ok := cur.(interface{ Unwrap() net.Conn }); ok {
			cur = uw.Unwrap()
			continue
		}
		break
	}
	return tls.ConnectionState{}, false
}

// CloseWrite forwards TCP/TLS half-close write shutdown to the underlying connection if supported.
func (c *PrebufferedConn) CloseWrite() error {
	if c == nil || c.Conn == nil {
		return net.ErrClosed
	}
	cur := c.Conn
	for cur != nil {
		if cw, ok := cur.(interface{ CloseWrite() error }); ok {
			return cw.CloseWrite()
		}
		if uw, ok := cur.(interface{ Unwrap() net.Conn }); ok {
			cur = uw.Unwrap()
			continue
		}
		break
	}
	return errors.New("unified: underlying connection does not support CloseWrite")
}

// CloseRead forwards TCP half-close read shutdown to the underlying connection if supported.
func (c *PrebufferedConn) CloseRead() error {
	if c == nil || c.Conn == nil {
		return net.ErrClosed
	}
	cur := c.Conn
	for cur != nil {
		if cr, ok := cur.(interface{ CloseRead() error }); ok {
			return cr.CloseRead()
		}
		if uw, ok := cur.(interface{ Unwrap() net.Conn }); ok {
			cur = uw.Unwrap()
			continue
		}
		break
	}
	return errors.New("unified: underlying connection does not support CloseRead")
}

func evalProtocolMatcherIsolated(m ProtocolMatcher, buf []byte, scratch *[256]byte) MatchResult {
	switch tm := m.(type) {
	case HTTP1Matcher:
		return tm.Match(buf)
	case *HTTP1Matcher:
		if tm == nil {
			return MatchImpossible
		}
		return tm.Match(buf)
	case HTTP2PrefaceMatcher:
		return tm.Match(buf)
	case *HTTP2PrefaceMatcher:
		if tm == nil {
			return MatchImpossible
		}
		return tm.Match(buf)
	case TCPEnvelopeV1Matcher:
		return tm.Match(buf)
	case *TCPEnvelopeV1Matcher:
		if tm == nil {
			return MatchImpossible
		}
		return tm.Match(buf)
	case *ExactPrefixMatcher:
		if tm == nil {
			return MatchImpossible
		}
		return tm.Match(buf)
	default:
		if len(buf) <= len(scratch) {
			cp := scratch[:len(buf)]
			copy(cp, buf)
			return m.Match(cp)
		}
		cp := make([]byte, len(buf))
		copy(cp, buf)
		return m.Match(cp)
	}
}

// classifyTCPStream inspects up to maxBytes within timeout across matchers and returns
// the selected protocol name, a *PrebufferedConn preserving every read byte, or a typed error.
func classifyTCPStream(
	conn net.Conn,
	matchers []ProtocolMatcher,
	timeout time.Duration,
	maxBytes int,
	rejectUnexpectedTLS bool,
	serverFirstService string,
	serverFirstWait time.Duration,
	tlsState *tls.ConnectionState,
) (string, *PrebufferedConn, error) {
	if maxBytes <= 0 {
		maxBytes = 64
	}
	if timeout <= 0 {
		timeout = 3 * time.Second
	}

	effectiveTimeout := timeout
	if serverFirstService != "" && serverFirstWait > 0 && serverFirstWait < effectiveTimeout {
		effectiveTimeout = serverFirstWait
	}

	deadline := time.Now().Add(effectiveTimeout)
	_ = conn.SetReadDeadline(deadline)

	var (
		stackRaw [256]byte
		scratch  [256]byte
		rawBuf   []byte
	)
	if maxBytes <= len(stackRaw) {
		rawBuf = stackRaw[:maxBytes]
	} else {
		rawBuf = make([]byte, maxBytes)
	}

	bufLen := 0
	for bufLen < maxBytes {
		readCap := maxBytes - bufLen
		if readCap > 32 {
			readCap = 32
		}
		n, err := conn.Read(rawBuf[bufLen : bufLen+readCap])
		if n > 0 {
			bufLen += n
			buf := rawBuf[:bufLen]

			// If plaintext-only mode is active, check for unexpected TLS ClientHello first.
			if rejectUnexpectedTLS {
				tlsRes := inspectTLSClientHello(buf)
				if tlsRes == MatchDefinite {
					_ = conn.SetReadDeadline(time.Time{})
					return "", nil, ErrUnexpectedTLSOnPlaintextPort
				}
			}

			var (
				definiteName  string
				definiteCount int
				needMoreCount int
			)
			for _, m := range matchers {
				res := evalProtocolMatcherIsolated(m, buf, &scratch)
				switch res {
				case MatchDefinite:
					definiteName = m.Name()
					definiteCount++
				case MatchNeedMore:
					needMoreCount++
				}
			}

			if definiteCount == 1 && needMoreCount == 0 {
				_ = conn.SetReadDeadline(time.Time{})
				return definiteName, NewPrebufferedConn(conn, buf, tlsState, definiteName), nil
			}
			if definiteCount > 1 {
				_ = conn.SetReadDeadline(time.Time{})
				return "", nil, ErrAmbiguousProtocol
			}
			if definiteCount == 0 && needMoreCount == 0 {
				// If it might still be an unexpected TLS record (1-4 bytes read so far), keep reading up to 5 bytes to report the accurate error.
				if rejectUnexpectedTLS && inspectTLSClientHello(buf) == MatchNeedMore && err == nil {
					continue
				}
				_ = conn.SetReadDeadline(time.Time{})
				return "", nil, ErrUnknownProtocol
			}
		}

		if err != nil {
			_ = conn.SetReadDeadline(time.Time{})
			if bufLen == 0 {
				var ne net.Error
				if errors.As(err, &ne) && ne.Timeout() {
					if serverFirstService != "" {
						return serverFirstService, NewPrebufferedConn(conn, nil, tlsState, serverFirstService), nil
					}
					return "", nil, ErrSilentClient
				}
				if errors.Is(err, io.EOF) || errors.Is(err, net.ErrClosed) {
					return "", nil, ErrTruncatedHandshake
				}
				return "", nil, &UnifiedError{
					Code:      ErrCodeTruncatedHandshake,
					Transport: "tcp",
					Message:   "connection error before initial protocol bytes arrived",
					Cause:     err,
				}
			}
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				return "", nil, ErrClassificationTimeout
			}
			return "", nil, ErrTruncatedHandshake
		}
	}

	_ = conn.SetReadDeadline(time.Time{})
	buf := rawBuf[:bufLen]

	// Reached maxBytes without an unambiguous MatchDefinite with needMoreCount == 0.
	var (
		definiteName  string
		definiteCount int
		needMoreCount int
	)
	for _, m := range matchers {
		switch evalProtocolMatcherIsolated(m, buf, &scratch) {
		case MatchDefinite:
			definiteName = m.Name()
			definiteCount++
		case MatchNeedMore:
			needMoreCount++
		}
	}
	if definiteCount == 1 && needMoreCount == 0 {
		return definiteName, NewPrebufferedConn(conn, buf, tlsState, definiteName), nil
	}
	if definiteCount+needMoreCount > 1 {
		return "", nil, ErrAmbiguousProtocol
	}
	return "", nil, ErrUnknownProtocol
}
