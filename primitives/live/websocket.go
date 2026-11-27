package live

// Origin Note (per AGENTS.md):
// Native RFC 6455 WebSocket framing, upgrade handshake, and client dialer
// incorporated and extended from github.com/ericsonweah/rawgo/primitives/realtime/websocket.go
// as independently owned first-party code with read/write deadlines and
// zero sibling module dependencies.

import (
	"bufio"
	"crypto/rand"
	"crypto/sha1"
	"crypto/tls"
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
	"time"
)

const wsGUID = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"

// WebSocket opcodes (RFC 6455 Section 5.2).
const (
	WSOpContinuation = 0x0
	WSOpText         = 0x1
	WSOpBinary       = 0x2
	WSOpClose        = 0x8
	WSOpPing         = 0x9
	WSOpPong         = 0xA
)

var (
	ErrWSUpgradeFailed  = errors.New("live/ws: upgrade handshake failed")
	ErrWSOriginRejected = errors.New("live/ws: origin not allowed")
	ErrWSClosed         = errors.New("live/ws: connection closed")
	ErrWSFrameTooLarge  = errors.New("live/ws: frame exceeds max message size")
	ErrWSProtocolError  = errors.New("live/ws: protocol violation")
)

// WSUpgrader upgrades standard HTTP/1.1 requests to RFC 6455 WebSocket connections.
type WSUpgrader struct {
	MaxMessageSize int64
	ReadTimeout    time.Duration
	WriteTimeout   time.Duration
	CheckOrigin    func(r *http.Request) bool
}

// Upgrade performs the RFC 6455 server handshake and hijacks the underlying TCP connection.
func (u *WSUpgrader) Upgrade(w http.ResponseWriter, r *http.Request) (*WSConn, error) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return nil, ErrWSUpgradeFailed
	}
	if !headerContainsToken(r.Header, "Connection", "upgrade") || !headerContainsToken(r.Header, "Upgrade", "websocket") {
		http.Error(w, "upgrade required", http.StatusUpgradeRequired)
		return nil, ErrWSUpgradeFailed
	}
	if strings.TrimSpace(r.Header.Get("Sec-WebSocket-Version")) != "13" {
		w.Header().Set("Sec-WebSocket-Version", "13")
		http.Error(w, "unsupported websocket version", http.StatusBadRequest)
		return nil, ErrWSUpgradeFailed
	}

	checkOrigin := u.CheckOrigin
	if checkOrigin == nil {
		checkOrigin = defaultSameOriginCheck
	}
	if !checkOrigin(r) {
		http.Error(w, "forbidden origin", http.StatusForbidden)
		return nil, ErrWSOriginRejected
	}

	key := strings.TrimSpace(r.Header.Get("Sec-WebSocket-Key"))
	if key == "" {
		http.Error(w, "missing Sec-WebSocket-Key", http.StatusBadRequest)
		return nil, ErrWSUpgradeFailed
	}

	var netConn net.Conn
	var brw *bufio.ReadWriter
	var err error
	if hj, ok := w.(http.Hijacker); ok {
		netConn, brw, err = hj.Hijack()
	} else {
		netConn, brw, err = http.NewResponseController(w).Hijack()
	}
	if err != nil || netConn == nil || brw == nil {
		if err == nil {
			err = ErrWSUpgradeFailed
		}
		http.Error(w, "websocket hijack unsupported", http.StatusInternalServerError)
		return nil, err
	}

	accept := computeWSAccept(key)
	resp := "HTTP/1.1 101 Switching Protocols\r\n" +
		"Upgrade: websocket\r\n" +
		"Connection: Upgrade\r\n" +
		"Sec-WebSocket-Accept: " + accept + "\r\n\r\n"

	if u.WriteTimeout > 0 {
		_ = netConn.SetWriteDeadline(time.Now().Add(u.WriteTimeout))
	}
	if _, err := brw.WriteString(resp); err != nil {
		_ = netConn.Close()
		return nil, err
	}
	if err := brw.Flush(); err != nil {
		_ = netConn.Close()
		return nil, err
	}
	if u.WriteTimeout > 0 {
		_ = netConn.SetWriteDeadline(time.Time{})
	}

	maxSize := u.MaxMessageSize
	if maxSize <= 0 {
		maxSize = 1 << 20 // 1 MiB default
	}

	return &WSConn{
		conn:         netConn,
		r:            brw.Reader,
		w:            brw.Writer,
		isServer:     true,
		maxMsgBytes:  maxSize,
		readTimeout:  u.ReadTimeout,
		writeTimeout: u.WriteTimeout,
	}, nil
}

// WSConn represents a thread-safe RFC 6455 WebSocket connection.
type WSConn struct {
	conn         net.Conn
	r            *bufio.Reader
	w            *bufio.Writer
	isServer     bool
	maxMsgBytes  int64
	readTimeout  time.Duration
	writeTimeout time.Duration

	readMu  sync.Mutex
	writeMu sync.Mutex
	closeMu sync.Mutex
	closed  bool
	onPong  func([]byte)
}

// DialWebSocketOptions customizes client WebSocket handshakes.
type DialWebSocketOptions struct {
	Headers        http.Header
	MaxMessageSize int64
	ReadTimeout    time.Duration
	WriteTimeout   time.Duration
	DialTimeout    time.Duration
	TLSConfig      *tls.Config
}

// DialWebSocket connects to a ws:// or wss:// URL as an RFC 6455 client.
func DialWebSocket(rawURL string) (*WSConn, error) {
	return DialWebSocketWithOptions(rawURL, DialWebSocketOptions{})
}

// DialWebSocketWithOptions connects to a ws:// or wss:// URL with custom headers and timeouts.
func DialWebSocketWithOptions(rawURL string, opts DialWebSocketOptions) (*WSConn, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, err
	}
	if u.Scheme != "ws" && u.Scheme != "wss" {
		return nil, fmt.Errorf("live/ws: unsupported scheme %q (expected ws or wss)", u.Scheme)
	}
	host := u.Host
	if !strings.Contains(host, ":") {
		if u.Scheme == "wss" {
			host += ":443"
		} else {
			host += ":80"
		}
	}

	dialTimeout := opts.DialTimeout
	if dialTimeout <= 0 {
		dialTimeout = 5 * time.Second
	}
	var conn net.Conn
	if u.Scheme == "wss" {
		tlsCfg := opts.TLSConfig
		if tlsCfg == nil {
			tlsCfg = &tls.Config{MinVersion: tls.VersionTLS12}
		} else {
			tlsCfg = tlsCfg.Clone()
		}
		if tlsCfg.ServerName == "" && u.Hostname() != "" {
			tlsCfg.ServerName = u.Hostname()
		}
		conn, err = tls.DialWithDialer(&net.Dialer{Timeout: dialTimeout}, "tcp", host, tlsCfg)
	} else {
		conn, err = net.DialTimeout("tcp", host, dialTimeout)
	}
	if err != nil {
		return nil, err
	}

	var keyBytes [16]byte
	if _, err := rand.Read(keyBytes[:]); err != nil {
		_ = conn.Close()
		return nil, err
	}
	secKey := base64.StdEncoding.EncodeToString(keyBytes[:])

	path := u.RequestURI()
	if path == "" {
		path = "/"
	}

	originHost := u.Host
	originScheme := "http"
	if u.Scheme == "wss" {
		originScheme = "https"
	}
	var reqBuilder strings.Builder
	fmt.Fprintf(&reqBuilder, "GET %s HTTP/1.1\r\n", path)
	fmt.Fprintf(&reqBuilder, "Host: %s\r\n", u.Host)
	reqBuilder.WriteString("Upgrade: websocket\r\n")
	reqBuilder.WriteString("Connection: Upgrade\r\n")
	fmt.Fprintf(&reqBuilder, "Sec-WebSocket-Key: %s\r\n", secKey)
	reqBuilder.WriteString("Sec-WebSocket-Version: 13\r\n")
	if opts.Headers == nil || opts.Headers.Get("Origin") == "" {
		fmt.Fprintf(&reqBuilder, "Origin: %s://%s\r\n", originScheme, originHost)
	}
	for k, vals := range opts.Headers {
		for _, v := range vals {
			fmt.Fprintf(&reqBuilder, "%s: %s\r\n", k, v)
		}
	}
	reqBuilder.WriteString("\r\n")

	if _, err := conn.Write([]byte(reqBuilder.String())); err != nil {
		_ = conn.Close()
		return nil, err
	}

	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodGet})
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		_ = conn.Close()
		return nil, fmt.Errorf("%w: status %d", ErrWSUpgradeFailed, resp.StatusCode)
	}
	if resp.Header.Get("Sec-WebSocket-Accept") != computeWSAccept(secKey) {
		_ = conn.Close()
		return nil, fmt.Errorf("%w: invalid Sec-WebSocket-Accept", ErrWSUpgradeFailed)
	}

	maxBytes := opts.MaxMessageSize
	if maxBytes <= 0 {
		maxBytes = 1 << 20
	}

	return &WSConn{
		conn:         conn,
		r:            br,
		w:            bufio.NewWriter(conn),
		isServer:     false,
		maxMsgBytes:  maxBytes,
		readTimeout:  opts.ReadTimeout,
		writeTimeout: opts.WriteTimeout,
	}, nil
}

// SetPongHandler registers an optional callback invoked when a Pong control frame arrives.
func (c *WSConn) SetPongHandler(fn func([]byte)) {
	c.closeMu.Lock()
	c.onPong = fn
	c.closeMu.Unlock()
}

// SetTimeouts updates per-frame read and write timeouts on the connection.
func (c *WSConn) SetTimeouts(readTimeout, writeTimeout time.Duration) {
	c.closeMu.Lock()
	c.readTimeout = readTimeout
	c.writeTimeout = writeTimeout
	c.closeMu.Unlock()
}

// ReadMessage reads a complete (potentially fragmented) text or binary message.
func (c *WSConn) ReadMessage() (opcode byte, payload []byte, err error) {
	c.readMu.Lock()
	defer c.readMu.Unlock()

	var msgBuf []byte
	var msgOp byte
	fragmented := false

	for {
		c.closeMu.Lock()
		closed := c.closed
		rTimeout := c.readTimeout
		onPong := c.onPong
		c.closeMu.Unlock()
		if closed {
			return 0, nil, ErrWSClosed
		}

		if rTimeout > 0 {
			_ = c.conn.SetReadDeadline(time.Now().Add(rTimeout))
		}

		fin, op, frameData, err := c.readFrame()
		if err != nil {
			return 0, nil, err
		}

		switch op {
		case WSOpPing:
			_ = c.WriteFrame(WSOpPong, frameData)
			continue
		case WSOpPong:
			if onPong != nil {
				onPong(frameData)
			}
			continue
		case WSOpClose:
			_ = c.WriteFrame(WSOpClose, frameData)
			_ = c.Close()
			return WSOpClose, frameData, ErrWSClosed
		case WSOpText, WSOpBinary:
			if fragmented {
				return 0, nil, ErrWSProtocolError
			}
			msgOp = op
			msgBuf = append(msgBuf[:0], frameData...)
			if fin {
				return msgOp, msgBuf, nil
			}
			fragmented = true
		case WSOpContinuation:
			if !fragmented {
				return 0, nil, ErrWSProtocolError
			}
			if int64(len(msgBuf)+len(frameData)) > c.maxMsgBytes {
				return 0, nil, ErrWSFrameTooLarge
			}
			msgBuf = append(msgBuf, frameData...)
			if fin {
				return msgOp, msgBuf, nil
			}
		default:
			return 0, nil, ErrWSProtocolError
		}
	}
}

func (c *WSConn) readFrame() (fin bool, opcode byte, payload []byte, err error) {
	var hdr [2]byte
	if _, err := io.ReadFull(c.r, hdr[:]); err != nil {
		return false, 0, nil, err
	}

	fin = (hdr[0] & 0x80) != 0
	if (hdr[0] & 0x70) != 0 {
		// RSV1..RSV3 must be 0 when no extensions are negotiated.
		return false, 0, nil, ErrWSProtocolError
	}
	opcode = hdr[0] & 0x0F
	masked := (hdr[1] & 0x80) != 0
	length := int64(hdr[1] & 0x7F)

	// RFC 6455: Client-to-server frames MUST be masked; control frames MUST NOT be fragmented or >125 bytes.
	if c.isServer && !masked {
		return false, 0, nil, ErrWSProtocolError
	}
	if opcode >= 0x8 && (!fin || length > 125) {
		return false, 0, nil, ErrWSProtocolError
	}

	switch length {
	case 126:
		var ext [2]byte
		if _, err := io.ReadFull(c.r, ext[:]); err != nil {
			return false, 0, nil, err
		}
		length = int64(binary.BigEndian.Uint16(ext[:]))
	case 127:
		var ext [8]byte
		if _, err := io.ReadFull(c.r, ext[:]); err != nil {
			return false, 0, nil, err
		}
		u := binary.BigEndian.Uint64(ext[:])
		if u > uint64(c.maxMsgBytes) {
			return false, 0, nil, ErrWSFrameTooLarge
		}
		length = int64(u)
	}

	if length > c.maxMsgBytes {
		return false, 0, nil, ErrWSFrameTooLarge
	}

	var maskKey [4]byte
	if masked {
		if _, err := io.ReadFull(c.r, maskKey[:]); err != nil {
			return false, 0, nil, err
		}
	}

	payload = make([]byte, length)
	if length > 0 {
		if _, err := io.ReadFull(c.r, payload); err != nil {
			return false, 0, nil, err
		}
		if masked {
			for i := range payload {
				payload[i] ^= maskKey[i&3]
			}
		}
	}
	return fin, opcode, payload, nil
}

// WriteText sends a UTF-8 text message frame.
func (c *WSConn) WriteText(msg string) error {
	return c.WriteFrame(WSOpText, []byte(msg))
}

// WriteBinary sends a binary message frame.
func (c *WSConn) WriteBinary(data []byte) error {
	return c.WriteFrame(WSOpBinary, data)
}

// WritePing sends a Ping control frame.
func (c *WSConn) WritePing(payload []byte) error {
	if len(payload) > 125 {
		payload = payload[:125]
	}
	return c.WriteFrame(WSOpPing, payload)
}

// WriteJSON serializes v to JSON and writes it as a text frame.
func (c *WSConn) WriteJSON(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return c.WriteFrame(WSOpText, b)
}

// ReadJSON reads the next message and decodes its JSON payload into v.
func (c *WSConn) ReadJSON(v any) error {
	_, b, err := c.ReadMessage()
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

// WriteFrame writes a single FIN=1 RFC 6455 frame (masked if client, unmasked if server).
func (c *WSConn) WriteFrame(opcode byte, payload []byte) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()

	c.closeMu.Lock()
	if c.closed {
		c.closeMu.Unlock()
		return ErrWSClosed
	}
	wTimeout := c.writeTimeout
	c.closeMu.Unlock()

	if wTimeout > 0 {
		_ = c.conn.SetWriteDeadline(time.Now().Add(wTimeout))
	}

	var hdr [14]byte
	hdr[0] = 0x80 | (opcode & 0x0F)
	hdrLen := 2

	maskBit := byte(0)
	if !c.isServer {
		maskBit = 0x80
	}

	n := len(payload)
	switch {
	case n < 126:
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

	if _, err := c.w.Write(hdr[:hdrLen]); err != nil {
		return err
	}

	if n > 0 {
		if !c.isServer {
			masked := make([]byte, n)
			for i := 0; i < n; i++ {
				masked[i] = payload[i] ^ maskKey[i&3]
			}
			if _, err := c.w.Write(masked); err != nil {
				return err
			}
		} else {
			if _, err := c.w.Write(payload); err != nil {
				return err
			}
		}
	}
	return c.w.Flush()
}

// WriteClose sends an RFC 6455 close frame with status code and reason before closing.
func (c *WSConn) WriteClose(code uint16, reason string) error {
	if len(reason) > 123 {
		reason = reason[:123]
	}
	buf := make([]byte, 2+len(reason))
	binary.BigEndian.PutUint16(buf[:2], code)
	copy(buf[2:], reason)
	_ = c.WriteFrame(WSOpClose, buf)
	return c.Close()
}

// Close closes the underlying network connection idempotently.
func (c *WSConn) Close() error {
	c.closeMu.Lock()
	if c.closed {
		c.closeMu.Unlock()
		return nil
	}
	c.closed = true
	c.closeMu.Unlock()
	return c.conn.Close()
}

func computeWSAccept(secKey string) string {
	sum := sha1.Sum([]byte(secKey + wsGUID))
	return base64.StdEncoding.EncodeToString(sum[:])
}

func headerContainsToken(h http.Header, name, token string) bool {
	for _, v := range h.Values(name) {
		for _, part := range strings.Split(v, ",") {
			if strings.EqualFold(strings.TrimSpace(part), token) {
				return true
			}
		}
	}
	return false
}

func defaultSameOriginCheck(r *http.Request) bool {
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	return strings.EqualFold(u.Host, r.Host)
}
