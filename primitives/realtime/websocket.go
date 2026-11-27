package realtime

import (
	"bufio"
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
	"time"
)

const (
	wsGUID = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"

	// RFC 6455 frame opcodes
	OpContinuation byte = 0x0
	OpText         byte = 0x1
	OpBinary       byte = 0x2
	OpClose        byte = 0x8
	OpPing         byte = 0x9
	OpPong         byte = 0xA
)

var (
	// ErrBadWebSocketHandshake indicates the HTTP request is not a valid RFC 6455 upgrade.
	ErrBadWebSocketHandshake = errors.New("realtime: invalid websocket upgrade handshake")
	// ErrForbiddenOrigin indicates the request Origin header was rejected by CheckOrigin.
	ErrForbiddenOrigin = errors.New("realtime: forbidden websocket origin")
	// ErrFrameTooLarge indicates an incoming WebSocket frame or message exceeded MaxMessageBytes.
	ErrFrameTooLarge = errors.New("realtime: websocket message exceeds maximum size")
	// ErrUnmaskedClientFrame indicates a client-to-server frame did not set the MASK bit.
	ErrUnmaskedClientFrame = errors.New("realtime: client websocket frame must be masked")
	// ErrWebSocketClosed indicates the WebSocket connection has been closed.
	ErrWebSocketClosed = errors.New("realtime: websocket connection closed")
)

// WSUpgrader upgrades HTTP connections to RFC 6455 WebSocket connections using only the standard library.
type WSUpgrader struct {
	MaxMessageBytes int64
	HandshakeWait   time.Duration
	CheckOrigin     func(r *http.Request) bool
	RequireMask     bool
}

// Upgrade performs the RFC 6455 server handshake and hijacks the underlying TCP connection.
func (u *WSUpgrader) Upgrade(w http.ResponseWriter, r *http.Request) (*WSConn, error) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return nil, ErrBadWebSocketHandshake
	}
	if !headerContainsToken(r.Header, "Connection", "upgrade") || !headerContainsToken(r.Header, "Upgrade", "websocket") {
		http.Error(w, "Bad Request: expected websocket upgrade", http.StatusBadRequest)
		return nil, ErrBadWebSocketHandshake
	}
	if strings.TrimSpace(r.Header.Get("Sec-WebSocket-Version")) != "13" {
		w.Header().Set("Sec-WebSocket-Version", "13")
		http.Error(w, "Upgrade Required: Sec-WebSocket-Version 13", http.StatusUpgradeRequired)
		return nil, ErrBadWebSocketHandshake
	}
	wsKey := strings.TrimSpace(r.Header.Get("Sec-WebSocket-Key"))
	if wsKey == "" {
		http.Error(w, "Bad Request: missing Sec-WebSocket-Key", http.StatusBadRequest)
		return nil, ErrBadWebSocketHandshake
	}

	checkOrigin := u.CheckOrigin
	if checkOrigin == nil {
		checkOrigin = checkSameOrigin
	}
	if !checkOrigin(r) {
		http.Error(w, "Forbidden: origin not allowed", http.StatusForbidden)
		return nil, ErrForbiddenOrigin
	}

	conn, rw, err := http.NewResponseController(w).Hijack()
	if err != nil {
		if hj, ok := w.(http.Hijacker); ok {
			conn, rw, err = hj.Hijack()
		}
	}
	if err != nil {
		http.Error(w, "Internal Server Error: hijacking unsupported", http.StatusInternalServerError)
		return nil, err
	}

	accept := computeAcceptKey(wsKey)
	resp := "HTTP/1.1 101 Switching Protocols\r\n" +
		"Upgrade: websocket\r\n" +
		"Connection: Upgrade\r\n" +
		"Sec-WebSocket-Accept: " + accept + "\r\n\r\n"

	if _, err := rw.WriteString(resp); err != nil {
		_ = conn.Close()
		return nil, err
	}
	if err := rw.Flush(); err != nil {
		_ = conn.Close()
		return nil, err
	}

	// Clear any HTTP server read/write deadlines inherited from net/http before hijacking.
	_ = conn.SetDeadline(time.Time{})

	maxBytes := u.MaxMessageBytes
	if maxBytes <= 0 {
		maxBytes = 512 * 1024
	}
	return &WSConn{
		conn:            conn,
		rw:              rw,
		isServer:        true,
		requireMask:     u.RequireMask,
		maxMessageBytes: maxBytes,
	}, nil
}

// DialWebSocket opens a client-side RFC 6455 WebSocket connection to rawURL.
func DialWebSocket(ctx context.Context, rawURL string, headers http.Header) (*WSConn, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, err
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "ws" && scheme != "http" {
		return nil, fmt.Errorf("realtime: unsupported dial scheme %q", u.Scheme)
	}
	host := u.Host
	if !strings.Contains(host, ":") {
		host += ":80"
	}

	var d net.Dialer
	netConn, err := d.DialContext(ctx, "tcp", host)
	if err != nil {
		return nil, err
	}

	var keyBytes [16]byte
	_, _ = rand.Read(keyBytes[:])
	wsKey := base64.StdEncoding.EncodeToString(keyBytes[:])

	reqURI := u.RequestURI()
	if reqURI == "" {
		reqURI = "/"
	}
	var reqBuilder strings.Builder
	fmt.Fprintf(&reqBuilder, "GET %s HTTP/1.1\r\n", reqURI)
	fmt.Fprintf(&reqBuilder, "Host: %s\r\n", u.Host)
	reqBuilder.WriteString("Upgrade: websocket\r\n")
	reqBuilder.WriteString("Connection: Upgrade\r\n")
	fmt.Fprintf(&reqBuilder, "Sec-WebSocket-Key: %s\r\n", wsKey)
	reqBuilder.WriteString("Sec-WebSocket-Version: 13\r\n")
	for k, vals := range headers {
		for _, v := range vals {
			fmt.Fprintf(&reqBuilder, "%s: %s\r\n", k, v)
		}
	}
	reqBuilder.WriteString("\r\n")

	if _, err := netConn.Write([]byte(reqBuilder.String())); err != nil {
		_ = netConn.Close()
		return nil, err
	}

	br := bufio.NewReader(netConn)
	bw := bufio.NewWriter(netConn)
	resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodGet})
	if err != nil {
		_ = netConn.Close()
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusSwitchingProtocols {
		_ = netConn.Close()
		return nil, fmt.Errorf("realtime: unexpected websocket status %d", resp.StatusCode)
	}
	if strings.TrimSpace(resp.Header.Get("Sec-WebSocket-Accept")) != computeAcceptKey(wsKey) {
		_ = netConn.Close()
		return nil, ErrBadWebSocketHandshake
	}

	return &WSConn{
		conn:            netConn,
		rw:              bufio.NewReadWriter(br, bw),
		isServer:        false,
		requireMask:     false,
		maxMessageBytes: 512 * 1024,
	}, nil
}

func computeAcceptKey(wsKey string) string {
	h := sha1.New()
	_, _ = io.WriteString(h, wsKey)
	_, _ = io.WriteString(h, wsGUID)
	return base64.StdEncoding.EncodeToString(h.Sum(nil))
}

func headerContainsToken(h http.Header, key, token string) bool {
	for _, v := range h.Values(key) {
		for _, part := range strings.Split(v, ",") {
			if strings.EqualFold(strings.TrimSpace(part), token) {
				return true
			}
		}
	}
	return false
}

func checkSameOrigin(r *http.Request) bool {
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

// WSConn represents an active RFC 6455 WebSocket connection.
// ReadMessage is safe for a single reader goroutine; WriteMessage/WriteJSON/Close are safe
// for concurrent callers.
type WSConn struct {
	conn            net.Conn
	rw              *bufio.ReadWriter
	isServer        bool
	requireMask     bool
	maxMessageBytes int64

	readMu    sync.Mutex
	writeMu   sync.Mutex
	closeOnce sync.Once
	closed    bool
}

// SetReadDeadline sets the read deadline on the underlying network connection.
func (c *WSConn) SetReadDeadline(t time.Time) error {
	return c.conn.SetReadDeadline(t)
}

// SetWriteDeadline sets the write deadline on the underlying network connection.
func (c *WSConn) SetWriteDeadline(t time.Time) error {
	return c.conn.SetWriteDeadline(t)
}

// ReadMessage reads the next complete data message (text or binary), transparently
// handling control frames (ping/pong/close) and multi-frame continuations.
func (c *WSConn) ReadMessage() (opcode byte, payload []byte, err error) {
	c.readMu.Lock()
	defer c.readMu.Unlock()

	var msgOpcode byte
	var fragments []byte

	for {
		fin, op, framePayload, err := c.readFrame()
		if err != nil {
			return 0, nil, err
		}

		// Control frames (0x8..0xF) may be injected between fragmented data frames.
		switch op {
		case OpPing:
			_ = c.WriteMessage(OpPong, framePayload)
			continue
		case OpPong:
			continue
		case OpClose:
			_ = c.WriteClose(1000, "")
			_ = c.Close()
			return OpClose, nil, io.EOF
		case OpText, OpBinary:
			if msgOpcode != 0 {
				return 0, nil, errors.New("realtime: unexpected new data opcode before FIN")
			}
			msgOpcode = op
			fragments = append(fragments, framePayload...)
		case OpContinuation:
			if msgOpcode == 0 {
				return 0, nil, errors.New("realtime: unexpected continuation frame")
			}
			fragments = append(fragments, framePayload...)
		default:
			return 0, nil, fmt.Errorf("realtime: unsupported websocket opcode 0x%x", op)
		}

		if int64(len(fragments)) > c.maxMessageBytes {
			_ = c.WriteClose(1009, "message too big")
			_ = c.Close()
			return 0, nil, ErrFrameTooLarge
		}

		if fin {
			return msgOpcode, fragments, nil
		}
	}
}

func (c *WSConn) readFrame() (fin bool, opcode byte, payload []byte, err error) {
	var hdr [2]byte
	if _, err := io.ReadFull(c.rw, hdr[:]); err != nil {
		return false, 0, nil, err
	}
	fin = (hdr[0] & 0x80) != 0
	opcode = hdr[0] & 0x0F
	masked := (hdr[1] & 0x80) != 0
	length := int64(hdr[1] & 0x7F)

	if c.isServer && c.requireMask && !masked {
		_ = c.WriteClose(1002, "client frame must be masked")
		_ = c.Close()
		return false, 0, nil, ErrUnmaskedClientFrame
	}

	switch length {
	case 126:
		var ext [2]byte
		if _, err := io.ReadFull(c.rw, ext[:]); err != nil {
			return false, 0, nil, err
		}
		length = int64(binary.BigEndian.Uint16(ext[:]))
	case 127:
		var ext [8]byte
		if _, err := io.ReadFull(c.rw, ext[:]); err != nil {
			return false, 0, nil, err
		}
		u := binary.BigEndian.Uint64(ext[:])
		if u > uint64(c.maxMessageBytes) {
			_ = c.WriteClose(1009, "frame too large")
			_ = c.Close()
			return false, 0, nil, ErrFrameTooLarge
		}
		length = int64(u)
	}

	if length > c.maxMessageBytes {
		_ = c.WriteClose(1009, "frame too large")
		_ = c.Close()
		return false, 0, nil, ErrFrameTooLarge
	}

	var maskKey [4]byte
	if masked {
		if _, err := io.ReadFull(c.rw, maskKey[:]); err != nil {
			return false, 0, nil, err
		}
	}

	payload = make([]byte, length)
	if length > 0 {
		if _, err := io.ReadFull(c.rw, payload); err != nil {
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

// WriteMessage writes a single unfragmented WebSocket frame with opcode and payload.
// Client connections automatically mask outgoing frames per RFC 6455.
func (c *WSConn) WriteMessage(opcode byte, payload []byte) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()

	if c.closed {
		return ErrWebSocketClosed
	}

	var hdr [14]byte
	hdr[0] = 0x80 | (opcode & 0x0F) // FIN=1
	maskBit := byte(0)
	if !c.isServer {
		maskBit = 0x80
	}

	n := len(payload)
	hdrLen := 2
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
		_, _ = rand.Read(maskKey[:])
		copy(hdr[hdrLen:hdrLen+4], maskKey[:])
		hdrLen += 4
	}

	if _, err := c.rw.Write(hdr[:hdrLen]); err != nil {
		return err
	}
	if n > 0 {
		if !c.isServer {
			masked := make([]byte, n)
			for i := 0; i < n; i++ {
				masked[i] = payload[i] ^ maskKey[i&3]
			}
			if _, err := c.rw.Write(masked); err != nil {
				return err
			}
		} else {
			if _, err := c.rw.Write(payload); err != nil {
				return err
			}
		}
	}
	return c.rw.Flush()
}

// WriteText writes a UTF-8 text frame.
func (c *WSConn) WriteText(s string) error {
	return c.WriteMessage(OpText, []byte(s))
}

// WriteJSON marshals v to JSON and writes it as a text frame.
func (c *WSConn) WriteJSON(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return c.WriteMessage(OpText, b)
}

// ReadJSON reads the next message and unmarshals its JSON payload into v.
func (c *WSConn) ReadJSON(v any) error {
	_, b, err := c.ReadMessage()
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

// WriteClose sends an RFC 6455 close control frame with status code and optional reason.
func (c *WSConn) WriteClose(code uint16, reason string) error {
	if len(reason) > 123 {
		reason = reason[:123]
	}
	buf := make([]byte, 2+len(reason))
	binary.BigEndian.PutUint16(buf[:2], code)
	copy(buf[2:], reason)
	return c.WriteMessage(OpClose, buf)
}

// Close closes the underlying network connection idempotently.
func (c *WSConn) Close() error {
	var err error
	c.closeOnce.Do(func() {
		c.writeMu.Lock()
		c.closed = true
		c.writeMu.Unlock()
		err = c.conn.Close()
	})
	return err
}
