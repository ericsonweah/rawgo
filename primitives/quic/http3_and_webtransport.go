package quic

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// NextProtoH3 is the IANA TLS ALPN token for RFC 9114 HTTP/3.
	NextProtoH3 = "h3"

	h3FrameData     uint64 = 0x00
	h3FrameHeaders  uint64 = 0x01
	h3FrameSettings uint64 = 0x04

	h3StreamControl uint64 = 0x00

	h3SettingQPACKMaxTableCapacity uint64 = 0x01
	h3SettingMaxFieldSectionSize   uint64 = 0x06
	h3SettingEnableConnectProtocol uint64 = 0x08
	h3SettingH3Datagram            uint64 = 0x33
	h3SettingEnableWebTransport    uint64 = 0x2b603742

	wtBidiStreamSignal uint64 = 0x41
	wtUniStreamType    uint64 = 0x54
)

// HeaderField is a decoded HTTP/3 pseudo-header or regular header field.
type HeaderField struct {
	Name  string
	Value string
}

// Selected RFC 9204 Appendix A QPACK Static Table entries.
var qpackStaticByIndex = map[uint64]HeaderField{
	0:  {Name: ":authority", Value: ""},
	1:  {Name: ":path", Value: "/"},
	15: {Name: ":method", Value: "CONNECT"},
	16: {Name: ":method", Value: "DELETE"},
	17: {Name: ":method", Value: "GET"},
	18: {Name: ":method", Value: "HEAD"},
	19: {Name: ":method", Value: "OPTIONS"},
	20: {Name: ":method", Value: "POST"},
	21: {Name: ":method", Value: "PUT"},
	22: {Name: ":scheme", Value: "http"},
	23: {Name: ":scheme", Value: "https"},
	24: {Name: ":status", Value: "103"},
	25: {Name: ":status", Value: "200"},
	26: {Name: ":status", Value: "304"},
	27: {Name: ":status", Value: "404"},
	28: {Name: ":status", Value: "503"},
	29: {Name: "accept", Value: "*/*"},
	44: {Name: "content-type", Value: "application/dns-message"},
	46: {Name: "content-type", Value: "application/json"},
	52: {Name: "content-type", Value: "text/html; charset=utf-8"},
	53: {Name: "content-type", Value: "text/plain"},
	54: {Name: "content-type", Value: "text/plain;charset=utf-8"},
	63: {Name: ":status", Value: "100"},
	64: {Name: ":status", Value: "204"},
	65: {Name: ":status", Value: "206"},
	67: {Name: ":status", Value: "400"},
	68: {Name: ":status", Value: "403"},
	71: {Name: ":status", Value: "500"},
}

var qpackStaticExact map[HeaderField]uint64
var qpackStaticName map[string]uint64

func init() {
	qpackStaticExact = make(map[HeaderField]uint64, len(qpackStaticByIndex))
	qpackStaticName = make(map[string]uint64, len(qpackStaticByIndex))
	for idx, hf := range qpackStaticByIndex {
		if hf.Value != "" {
			qpackStaticExact[hf] = idx
		}
		if _, exists := qpackStaticName[hf.Name]; !exists {
			qpackStaticName[hf.Name] = idx
		}
	}
}

func appendPrefixInt(dst []byte, prefixBits uint8, firstMask byte, val uint64) []byte {
	maxFirst := uint64((1 << prefixBits) - 1)
	if val < maxFirst {
		return append(dst, firstMask|byte(val))
	}
	dst = append(dst, firstMask|byte(maxFirst))
	val -= maxFirst
	for val >= 128 {
		dst = append(dst, byte((val&0x7f)|0x80))
		val >>= 7
	}
	return append(dst, byte(val))
}

func decodePrefixInt(src []byte, prefixBits uint8) (uint64, int, error) {
	if len(src) == 0 {
		return 0, 0, ErrTruncatedPacket
	}
	maxFirst := uint64((1 << prefixBits) - 1)
	val := uint64(src[0]) & maxFirst
	if val < maxFirst {
		return val, 1, nil
	}
	off := 1
	var shift uint
	for {
		if off >= len(src) {
			return 0, 0, ErrTruncatedPacket
		}
		b := src[off]
		off++
		val += uint64(b&0x7f) << shift
		if (b & 0x80) == 0 {
			return val, off, nil
		}
		shift += 7
		if shift > 56 {
			return 0, 0, errors.New("quic/qpack: prefix integer overflow")
		}
	}
}

func appendQPACKString(dst []byte, prefixBits uint8, firstMask byte, s string) []byte {
	// H=0 (uncompressed literal string)
	dst = appendPrefixInt(dst, prefixBits, firstMask, uint64(len(s)))
	return append(dst, s...)
}

func decodeQPACKString(src []byte, prefixBits uint8) (string, int, error) {
	if len(src) == 0 {
		return "", 0, ErrTruncatedPacket
	}
	huffBit := byte(1 << prefixBits)
	isHuff := (src[0] & huffBit) != 0
	if isHuff {
		return "", 0, errors.New("quic/qpack: unexpected Huffman literal in static-only profile")
	}
	sLen, n, err := decodePrefixInt(src, prefixBits)
	if err != nil {
		return "", 0, err
	}
	if uint64(len(src)-n) < sLen {
		return "", 0, ErrTruncatedPacket
	}
	return string(src[n : n+int(sLen)]), n + int(sLen), nil
}

// EncodeQPACKFieldSection encodes HTTP/3 header fields using RFC 9204 QPACK (Required Insert Count = 0, Static Table + Literals).
func EncodeQPACKFieldSection(fields []HeaderField) []byte {
	dst := []byte{0x00, 0x00} // Required Insert Count = 0, S=0 Delta Base = 0
	for _, f := range fields {
		lf := HeaderField{Name: strings.ToLower(f.Name), Value: f.Value}
		if idx, ok := qpackStaticExact[lf]; ok {
			// Indexed Field Line (1 T=1 index, 6-bit prefix -> 0xC0)
			dst = appendPrefixInt(dst, 6, 0xC0, idx)
			continue
		}
		if nameIdx, ok := qpackStaticName[lf.Name]; ok {
			// Literal Field Line With Static Name Reference (01 N=0 T=1 index, 4-bit prefix -> 0x50)
			dst = appendPrefixInt(dst, 4, 0x50, nameIdx)
			dst = appendQPACKString(dst, 7, 0x00, lf.Value)
			continue
		}
		// Literal Field Line With Literal Name (001 N=0 H=0 nameLen, 3-bit prefix -> 0x20)
		dst = appendQPACKString(dst, 3, 0x20, lf.Name)
		dst = appendQPACKString(dst, 7, 0x00, lf.Value)
	}
	return dst
}

// DecodeQPACKFieldSection decodes an RFC 9204 QPACK field section into ordered HeaderFields.
func DecodeQPACKFieldSection(raw []byte) ([]HeaderField, error) {
	if len(raw) < 2 {
		return nil, ErrTruncatedPacket
	}
	_, n1, err := decodePrefixInt(raw, 8)
	if err != nil {
		return nil, err
	}
	_, n2, err := decodePrefixInt(raw[n1:], 7)
	if err != nil {
		return nil, err
	}
	off := n1 + n2
	var out []HeaderField
	for off < len(raw) {
		b := raw[off]
		switch {
		case (b & 0x80) != 0:
			if (b & 0x40) == 0 {
				return nil, errors.New("quic/qpack: dynamic table disabled (SETTINGS_QPACK_MAX_TABLE_CAPACITY=0)")
			}
			idx, n, err := decodePrefixInt(raw[off:], 6)
			if err != nil {
				return nil, err
			}
			off += n
			hf, ok := qpackStaticByIndex[idx]
			if !ok {
				return nil, fmt.Errorf("quic/qpack: unknown static index %d", idx)
			}
			out = append(out, hf)

		case (b & 0xC0) == 0x40:
			if (b & 0x10) == 0 {
				return nil, errors.New("quic/qpack: dynamic name reference disabled")
			}
			idx, n, err := decodePrefixInt(raw[off:], 4)
			if err != nil {
				return nil, err
			}
			off += n
			hf, ok := qpackStaticByIndex[idx]
			if !ok {
				return nil, fmt.Errorf("quic/qpack: unknown static name index %d", idx)
			}
			val, vn, err := decodeQPACKString(raw[off:], 7)
			if err != nil {
				return nil, err
			}
			off += vn
			out = append(out, HeaderField{Name: hf.Name, Value: val})

		case (b & 0xE0) == 0x20:
			name, nn, err := decodeQPACKString(raw[off:], 3)
			if err != nil {
				return nil, err
			}
			off += nn
			val, vn, err := decodeQPACKString(raw[off:], 7)
			if err != nil {
				return nil, err
			}
			off += vn
			out = append(out, HeaderField{Name: strings.ToLower(name), Value: val})

		default:
			return nil, fmt.Errorf("quic/qpack: unsupported instruction byte 0x%02x", b)
		}
	}
	return out, nil
}

func writeH3Frame(w io.Writer, frameType uint64, payload []byte) error {
	var hdr []byte
	hdr = EncodeVarInt(hdr, frameType)
	hdr = EncodeVarInt(hdr, uint64(len(payload)))
	if _, err := w.Write(hdr); err != nil {
		return err
	}
	if len(payload) > 0 {
		_, err := w.Write(payload)
		return err
	}
	return nil
}

func readVarIntFromReader(r io.Reader) (uint64, error) {
	var first [1]byte
	if _, err := io.ReadFull(r, first[:]); err != nil {
		return 0, err
	}
	length := 1 << (first[0] >> 6)
	buf := make([]byte, length)
	buf[0] = first[0]
	if length > 1 {
		if _, err := io.ReadFull(r, buf[1:]); err != nil {
			return 0, err
		}
	}
	v, _, err := DecodeVarInt(buf)
	return v, err
}

func readH3Frame(r io.Reader) (uint64, []byte, error) {
	ft, err := readVarIntFromReader(r)
	if err != nil {
		return 0, nil, err
	}
	fLen, err := readVarIntFromReader(r)
	if err != nil {
		return 0, nil, err
	}
	if fLen > 16<<20 {
		return 0, nil, errors.New("quic/h3: frame exceeds 16 MiB cap")
	}
	payload := make([]byte, int(fLen))
	if fLen > 0 {
		if _, err := io.ReadFull(r, payload); err != nil {
			return 0, nil, err
		}
	}
	return ft, payload, nil
}

func sendControlSettings(conn *Conn) error {
	uni, err := conn.OpenUniStream()
	if err != nil {
		return err
	}
	var prefix []byte
	prefix = EncodeVarInt(prefix, h3StreamControl)
	if _, err := uni.Write(prefix); err != nil {
		return err
	}
	var settings []byte
	for _, pair := range [][2]uint64{
		{h3SettingQPACKMaxTableCapacity, 0},
		{h3SettingMaxFieldSectionSize, 65536},
		{h3SettingEnableConnectProtocol, 1},
		{h3SettingH3Datagram, 1},
		{h3SettingEnableWebTransport, 1},
	} {
		settings = EncodeVarInt(settings, pair[0])
		settings = EncodeVarInt(settings, pair[1])
	}
	return writeH3Frame(uni, h3FrameSettings, settings)
}

type h3BodyReader struct {
	r      io.Reader
	rem    int
	closed bool
}

func (b *h3BodyReader) Read(p []byte) (int, error) {
	if b.closed {
		return 0, io.EOF
	}
	for b.rem == 0 {
		ft, payload, err := readH3Frame(b.r)
		if err != nil {
			b.closed = true
			if errors.Is(err, io.EOF) {
				return 0, io.EOF
			}
			return 0, err
		}
		if ft == h3FrameData {
			b.r = io.MultiReader(bytes.NewReader(payload), b.r)
			b.rem = len(payload)
		}
	}
	if len(p) > b.rem {
		p = p[:b.rem]
	}
	n, err := b.r.Read(p)
	b.rem -= n
	return n, err
}

func (b *h3BodyReader) Close() error {
	b.closed = true
	return nil
}

type h3ResponseWriter struct {
	conn        *Conn
	stream      *Stream
	header      http.Header
	wroteHeader bool
	status      int
	hijackedWT  bool
}

func (w *h3ResponseWriter) Header() http.Header { return w.header }

func (w *h3ResponseWriter) WriteHeader(statusCode int) {
	if w.wroteHeader {
		return
	}
	w.wroteHeader = true
	w.status = statusCode

	fields := make([]HeaderField, 0, 1+len(w.header))
	fields = append(fields, HeaderField{Name: ":status", Value: strconv.Itoa(statusCode)})
	for k, vals := range w.header {
		lk := strings.ToLower(k)
		for _, v := range vals {
			fields = append(fields, HeaderField{Name: lk, Value: v})
		}
	}
	_ = writeH3Frame(w.stream, h3FrameHeaders, EncodeQPACKFieldSection(fields))
}

func (w *h3ResponseWriter) Write(p []byte) (int, error) {
	if !w.wroteHeader {
		if w.header.Get("Content-Type") == "" {
			w.header.Set("Content-Type", http.DetectContentType(p))
		}
		w.WriteHeader(http.StatusOK)
	}
	if len(p) == 0 {
		return 0, nil
	}
	if err := writeH3Frame(w.stream, h3FrameData, p); err != nil {
		return 0, err
	}
	return len(p), nil
}

func (w *h3ResponseWriter) Flush() {
	if !w.wroteHeader {
		w.WriteHeader(http.StatusOK)
	}
}

func (w *h3ResponseWriter) SetReadDeadline(deadline time.Time) error {
	if w.stream == nil {
		return nil
	}
	return w.stream.SetReadDeadline(deadline)
}

func (w *h3ResponseWriter) SetWriteDeadline(deadline time.Time) error {
	if w.stream == nil {
		return nil
	}
	return w.stream.SetWriteDeadline(deadline)
}

func (w *h3ResponseWriter) EnableFullDuplex() error {
	return nil
}

// HTTP3Server serves standard Go net/http.Handlers and RFC 9297 WebTransport sessions over RFC 9000/9001 TLS 1.3 QUIC.
type HTTP3Server struct {
	Handler        http.Handler
	TLSConfig      *tls.Config
	AllowedOrigins []string

	mu          sync.Mutex
	listener    *Listener
	activeConns map[*Conn]struct{}
	inFlight    sync.WaitGroup
	closed      bool
}

// NewHTTP3Server constructs an RFC 9114 HTTP/3 + RFC 9297 WebTransport server.
func NewHTTP3Server(handler http.Handler, tlsCfg *tls.Config) *HTTP3Server {
	if handler == nil {
		handler = http.DefaultServeMux
	}
	var cloned *tls.Config
	if tlsCfg != nil {
		cloned = tlsCfg.Clone()
		hasH3 := false
		for _, p := range cloned.NextProtos {
			if p == NextProtoH3 {
				hasH3 = true
				break
			}
		}
		if !hasH3 {
			cloned.NextProtos = append([]string{NextProtoH3}, cloned.NextProtos...)
		}
	}
	return &HTTP3Server{
		Handler:   handler,
		TLSConfig: cloned,
	}
}

// AltSvcMiddleware wraps an HTTP/1.1 or HTTP/2 handler to advertise HTTP/3 availability via RFC 7838 Alt-Svc.
func AltSvcMiddleware(udpPort int, next http.Handler) http.Handler {
	headerVal := fmt.Sprintf(`h3=":%d"; ma=86400`, udpPort)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Alt-Svc", headerVal)
		next.ServeHTTP(w, r)
	})
}

// StartPacketConn starts serving HTTP/3 over an existing UDP net.PacketConn without blocking.
func (s *HTTP3Server) StartPacketConn(pc net.PacketConn, ownsPC bool) error {
	ln, err := ListenPacket(pc, s.TLSConfig, ownsPC)
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.listener = ln
	s.mu.Unlock()
	go s.acceptLoop(ln)
	return nil
}

// NewDetachedListener creates an HTTP/3 Listener whose incoming UDP datagrams are fed externally
// via HandleDatagram (for example from rawgo-unified's shared-UDP-port QUIC demultiplexer).
func (s *HTTP3Server) AttachSharedPacketConn(pc net.PacketConn) (*Listener, error) {
	if pc == nil || s.TLSConfig == nil {
		return nil, errors.New("quic/h3: PacketConn and TLSConfig are required")
	}
	ln := &Listener{
		pc:       pc,
		ownsPC:   false,
		tlsCfg:   s.TLSConfig.Clone(),
		conns:    make(map[string]*Conn),
		origMap:  make(map[string]*Conn),
		acceptCh: make(chan *Conn, 128),
		closedCh: make(chan struct{}),
	}
	s.mu.Lock()
	s.listener = ln
	s.mu.Unlock()
	go s.acceptLoop(ln)
	return ln, nil
}

// ListenAndServe binds a UDP socket at addr and serves HTTP/3 until Close() is called.
func (s *HTTP3Server) ListenAndServe(addr string) error {
	ln, err := ListenAddr(addr, s.TLSConfig)
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.listener = ln
	s.mu.Unlock()
	s.acceptLoop(ln)
	return nil
}

// Addr returns the bound UDP address when running.
func (s *HTTP3Server) Addr() net.Addr {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.listener == nil {
		return nil
	}
	return s.listener.Addr()
}

// Close stops accepting new HTTP/3 connections and closes active QUIC sessions immediately.
func (s *HTTP3Server) Close() error {
	s.mu.Lock()
	s.closed = true
	ln := s.listener
	conns := make([]*Conn, 0, len(s.activeConns))
	for c := range s.activeConns {
		conns = append(conns, c)
	}
	s.activeConns = nil
	s.mu.Unlock()
	for _, c := range conns {
		_ = c.Close()
	}
	if ln != nil {
		return ln.Close()
	}
	return nil
}

// Shutdown stops accepting new HTTP/3 connections, waits for in-flight HTTP/3 request handlers
// to complete until ctx expires, and then closes active QUIC sessions and the underlying listener.
func (s *HTTP3Server) Shutdown(ctx context.Context) error {
	s.mu.Lock()
	s.closed = true
	ln := s.listener
	s.mu.Unlock()

	done := make(chan struct{})
	go func() {
		s.inFlight.Wait()
		close(done)
	}()

	var waitErr error
	select {
	case <-done:
	case <-ctx.Done():
		waitErr = ctx.Err()
	}

	s.mu.Lock()
	conns := make([]*Conn, 0, len(s.activeConns))
	for c := range s.activeConns {
		conns = append(conns, c)
	}
	s.activeConns = nil
	s.mu.Unlock()
	for _, c := range conns {
		_ = c.CloseWithError(0, "h3 graceful shutdown")
	}
	if ln != nil {
		if err := ln.Close(); err != nil && waitErr == nil {
			waitErr = err
		}
	}
	return waitErr
}

func (s *HTTP3Server) acceptLoop(ln *Listener) {
	ctx := context.Background()
	for {
		conn, err := ln.Accept(ctx)
		if err != nil {
			return
		}
		s.mu.Lock()
		if s.closed {
			s.mu.Unlock()
			_ = conn.Close()
			return
		}
		if s.activeConns == nil {
			s.activeConns = make(map[*Conn]struct{})
		}
		s.activeConns[conn] = struct{}{}
		s.mu.Unlock()
		go s.serveConn(conn)
	}
}

type wtContextKey struct{}

func (s *HTTP3Server) serveConn(conn *Conn) {
	defer func() {
		s.mu.Lock()
		delete(s.activeConns, conn)
		s.mu.Unlock()
	}()
	_ = sendControlSettings(conn)
	wtSessions := newWTSessionRouter(conn)

	ctx := context.Background()
	for {
		st, err := conn.AcceptStream(ctx)
		if err != nil {
			return
		}
		s.mu.Lock()
		shuttingDown := s.closed
		if !shuttingDown {
			s.inFlight.Add(1)
		}
		s.mu.Unlock()
		if shuttingDown {
			_ = st.Close()
			return
		}
		go func(stream *Stream) {
			defer s.inFlight.Done()
			s.handleBidiStream(conn, stream, wtSessions)
		}(st)
	}
}

func (s *HTTP3Server) handleBidiStream(conn *Conn, st *Stream, wtRouter *wtSessionRouter) {
	// Peek first VarInt: if 0x41 (wtBidiStreamSignal), route to the owning WebTransportSession!
	ft, err := readVarIntFromReader(st)
	if err != nil {
		return
	}
	if ft == wtBidiStreamSignal {
		sessID, err := readVarIntFromReader(st)
		if err != nil {
			return
		}
		wtRouter.deliverBidi(sessID, st)
		return
	}
	// Otherwise ft is the first HTTP/3 frame type (must be h3FrameHeaders = 0x01)
	fLen, err := readVarIntFromReader(st)
	if err != nil || ft != h3FrameHeaders || fLen > 1<<20 {
		_ = st.Close()
		return
	}
	hdrPayload := make([]byte, int(fLen))
	if _, err := io.ReadFull(st, hdrPayload); err != nil {
		_ = st.Close()
		return
	}
	fields, err := DecodeQPACKFieldSection(hdrPayload)
	if err != nil {
		_ = st.Close()
		return
	}

	var method, scheme, authority, pathVal, protocol string
	hdr := make(http.Header)
	for _, f := range fields {
		switch f.Name {
		case ":method":
			method = f.Value
		case ":scheme":
			scheme = f.Value
		case ":authority":
			authority = f.Value
		case ":path":
			pathVal = f.Value
		case ":protocol":
			protocol = f.Value
		default:
			hdr.Add(http.CanonicalHeaderKey(f.Name), f.Value)
		}
	}
	if scheme == "" {
		scheme = "https"
	}
	if pathVal == "" {
		pathVal = "/"
	}
	u, err := url.ParseRequestURI(pathVal)
	if err != nil {
		u = &url.URL{Path: pathVal}
	}
	u.Scheme = scheme
	u.Host = authority

	tlsState := conn.ConnectionState()
	ctx := context.WithValue(context.Background(), wtContextKey{}, &wtUpgradeContext{
		conn:           conn,
		stream:         st,
		protocol:       protocol,
		router:         wtRouter,
		allowedOrigins: s.AllowedOrigins,
	})

	req := &http.Request{
		Method:     method,
		URL:        u,
		RequestURI: pathVal,
		Proto:      "HTTP/3.0",
		ProtoMajor: 3,
		ProtoMinor: 0,
		Header:     hdr,
		Body:       &h3BodyReader{r: st},
		Host:       authority,
		RemoteAddr: conn.RemoteAddr().String(),
		TLS:        &tlsState,
	}
	req = req.WithContext(ctx)

	rw := &h3ResponseWriter{
		conn:   conn,
		stream: st,
		header: make(http.Header),
	}
	s.Handler.ServeHTTP(rw, req)
	if !rw.hijackedWT {
		if !rw.wroteHeader {
			rw.WriteHeader(http.StatusOK)
		}
		_ = st.CloseWrite()
	}
}

// HTTP3Transport implements standard net/http.RoundTripper over RFC 9000/9001 TLS 1.3 QUIC.
type HTTP3Transport struct {
	TLSClientConfig *tls.Config

	mu    sync.Mutex
	conns map[string]*Conn
}

// NewHTTP3Transport creates a pooled HTTP/3 RoundTripper.
func NewHTTP3Transport(tlsCfg *tls.Config) *HTTP3Transport {
	var cloned *tls.Config
	if tlsCfg != nil {
		cloned = tlsCfg.Clone()
	} else {
		cloned = &tls.Config{}
	}
	hasH3 := false
	for _, p := range cloned.NextProtos {
		if p == NextProtoH3 {
			hasH3 = true
			break
		}
	}
	if !hasH3 {
		cloned.NextProtos = append([]string{NextProtoH3}, cloned.NextProtos...)
	}
	return &HTTP3Transport{
		TLSClientConfig: cloned,
		conns:           make(map[string]*Conn),
	}
}

func (t *HTTP3Transport) getOrDialConn(ctx context.Context, addr string) (*Conn, error) {
	t.mu.Lock()
	if existing, ok := t.conns[addr]; ok && !existing.closed.Load() {
		t.mu.Unlock()
		return existing, nil
	}
	t.mu.Unlock()

	conn, err := DialAddr(ctx, addr, t.TLSClientConfig)
	if err != nil {
		return nil, err
	}
	_ = sendControlSettings(conn)

	t.mu.Lock()
	t.conns[addr] = conn
	t.mu.Unlock()
	return conn, nil
}

// RoundTrip executes a single HTTP/3 request over a multiplexed TLS 1.3 QUIC bidirectional stream.
func (t *HTTP3Transport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req == nil || req.URL == nil {
		return nil, errors.New("quic/h3: nil request or URL")
	}
	addr := req.URL.Host
	if !strings.Contains(addr, ":") {
		addr += ":443"
	}
	conn, err := t.getOrDialConn(req.Context(), addr)
	if err != nil {
		return nil, err
	}
	st, err := conn.OpenStream()
	if err != nil {
		return nil, err
	}

	pathAndQuery := req.URL.RequestURI()
	if pathAndQuery == "" {
		pathAndQuery = "/"
	}
	scheme := req.URL.Scheme
	if scheme == "" {
		scheme = "https"
	}
	authority := req.Host
	if authority == "" {
		authority = req.URL.Host
	}

	fields := []HeaderField{
		{Name: ":method", Value: req.Method},
		{Name: ":scheme", Value: scheme},
		{Name: ":authority", Value: authority},
		{Name: ":path", Value: pathAndQuery},
	}
	for k, vals := range req.Header {
		lk := strings.ToLower(k)
		for _, v := range vals {
			fields = append(fields, HeaderField{Name: lk, Value: v})
		}
	}
	if err := writeH3Frame(st, h3FrameHeaders, EncodeQPACKFieldSection(fields)); err != nil {
		return nil, err
	}
	if req.Body != nil {
		buf := make([]byte, 16384)
		for {
			n, rErr := req.Body.Read(buf)
			if n > 0 {
				if wErr := writeH3Frame(st, h3FrameData, buf[:n]); wErr != nil {
					_ = req.Body.Close()
					return nil, wErr
				}
			}
			if errors.Is(rErr, io.EOF) {
				break
			}
			if rErr != nil {
				_ = req.Body.Close()
				return nil, rErr
			}
		}
		_ = req.Body.Close()
	}
	if err := st.CloseWrite(); err != nil {
		return nil, err
	}

	var respFields []HeaderField
	for {
		ft, payload, fErr := readH3Frame(st)
		if fErr != nil {
			return nil, fErr
		}
		if ft == h3FrameHeaders {
			respFields, err = DecodeQPACKFieldSection(payload)
			if err != nil {
				return nil, err
			}
			break
		}
	}

	statusCode := 200
	respHdr := make(http.Header)
	for _, f := range respFields {
		if f.Name == ":status" {
			if parsed, pErr := strconv.Atoi(f.Value); pErr == nil {
				statusCode = parsed
			}
		} else if !strings.HasPrefix(f.Name, ":") {
			respHdr.Add(http.CanonicalHeaderKey(f.Name), f.Value)
		}
	}

	tlsState := conn.ConnectionState()
	return &http.Response{
		Status:        fmt.Sprintf("%d %s", statusCode, http.StatusText(statusCode)),
		StatusCode:    statusCode,
		Proto:         "HTTP/3.0",
		ProtoMajor:    3,
		ProtoMinor:    0,
		Header:        respHdr,
		Body:          &h3BodyReader{r: st},
		ContentLength: -1,
		Request:       req,
		TLS:           &tlsState,
	}, nil
}

// Close closes all pooled QUIC connections held by the HTTP3Transport.
func (t *HTTP3Transport) Close() error {
	t.mu.Lock()
	conns := make([]*Conn, 0, len(t.conns))
	for _, c := range t.conns {
		conns = append(conns, c)
	}
	t.conns = make(map[string]*Conn)
	t.mu.Unlock()
	for _, c := range conns {
		_ = c.Close()
	}
	return nil
}

// --- RFC 9297 WebTransport over HTTP/3 ---

type wtUpgradeContext struct {
	conn           *Conn
	stream         *Stream
	protocol       string
	router         *wtSessionRouter
	allowedOrigins []string
}

type wtSessionRouter struct {
	conn     *Conn
	mu       sync.Mutex
	sessions map[uint64]*WebTransportSession
}

func newWTSessionRouter(conn *Conn) *wtSessionRouter {
	r := &wtSessionRouter{
		conn:     conn,
		sessions: make(map[uint64]*WebTransportSession),
	}
	go r.dispatchDatagrams()
	return r
}

func (r *wtSessionRouter) register(sess *WebTransportSession) {
	r.mu.Lock()
	r.sessions[sess.SessionID] = sess
	r.mu.Unlock()
}

func (r *wtSessionRouter) unregister(sessID uint64) {
	r.mu.Lock()
	delete(r.sessions, sessID)
	r.mu.Unlock()
}

func (r *wtSessionRouter) deliverBidi(sessID uint64, st *Stream) {
	r.mu.Lock()
	sess := r.sessions[sessID]
	r.mu.Unlock()
	if sess == nil {
		_ = st.Close()
		return
	}
	select {
	case sess.bidiCh <- st:
	case <-sess.closedCh:
	}
}

func (r *wtSessionRouter) dispatchDatagrams() {
	ctx := context.Background()
	for {
		dg, err := r.conn.ReceiveDatagram(ctx)
		if err != nil {
			return
		}
		qsid, n, err := DecodeVarInt(dg)
		if err != nil {
			continue
		}
		sessID := qsid * 4 // RFC 9297 Quarter Stream ID -> Session Stream ID
		r.mu.Lock()
		sess := r.sessions[sessID]
		r.mu.Unlock()
		if sess != nil {
			select {
			case sess.dgramCh <- append([]byte(nil), dg[n:]...):
			default:
			}
		}
	}
}

// WebTransportSession represents an active RFC 9297 WebTransport session over HTTP/3,
// supporting multiplexed bidirectional streams and low-latency unreliable datagrams.
type WebTransportSession struct {
	SessionID     uint64
	conn          *Conn
	connectStream *Stream
	router        *wtSessionRouter
	bidiCh        chan *Stream
	dgramCh       chan []byte
	closedCh      chan struct{}
	closeOnce     sync.Once
}

func checkWebTransportOrigin(origin string, allowed []string) bool {
	if len(allowed) == 0 {
		return true
	}
	origin = strings.TrimSpace(origin)
	if origin == "" {
		return false
	}
	for _, a := range allowed {
		if a == "*" || strings.EqualFold(strings.TrimSpace(a), origin) {
			return true
		}
	}
	return false
}

// UpgradeWebTransport upgrades an extended HTTP/3 CONNECT (:protocol = "webtransport") request
// into a live WebTransportSession, enforcing HTTP3Server.AllowedOrigins when configured.
func UpgradeWebTransport(w http.ResponseWriter, r *http.Request) (*WebTransportSession, error) {
	return UpgradeWebTransportWithOrigins(w, r, nil)
}

// UpgradeWebTransportWithOrigins upgrades an extended HTTP/3 CONNECT request into a live WebTransportSession,
// enforcing explicit browser Origin allowlist validation when allowedOrigins (or HTTP3Server.AllowedOrigins) is non-empty.
func UpgradeWebTransportWithOrigins(w http.ResponseWriter, r *http.Request, allowedOrigins []string) (*WebTransportSession, error) {
	uCtx, ok := r.Context().Value(wtContextKey{}).(*wtUpgradeContext)
	if !ok || uCtx == nil {
		return nil, errors.New("quic/webtransport: request is not running over HTTP/3")
	}
	if r.Method != http.MethodConnect || uCtx.protocol != "webtransport" {
		http.Error(w, "expected CONNECT :protocol=webtransport", http.StatusBadRequest)
		return nil, errors.New("quic/webtransport: invalid extended CONNECT parameters")
	}
	origins := allowedOrigins
	if len(origins) == 0 {
		origins = uCtx.allowedOrigins
	}
	if !checkWebTransportOrigin(r.Header.Get("Origin"), origins) {
		http.Error(w, "forbidden WebTransport origin", http.StatusForbidden)
		return nil, errors.New("quic/webtransport: origin rejected by policy")
	}
	var rw *h3ResponseWriter
	for cur := w; cur != nil; {
		if target, ok := cur.(*h3ResponseWriter); ok {
			rw = target
			break
		}
		if u, ok := cur.(interface{ Unwrap() http.ResponseWriter }); ok {
			cur = u.Unwrap()
			continue
		}
		break
	}
	if rw == nil {
		return nil, errors.New("quic/webtransport: unexpected ResponseWriter")
	}
	rw.hijackedWT = true
	w.Header().Set("Sec-Webtransport-Http3-Draft", "draft02")
	w.WriteHeader(http.StatusOK)

	sess := &WebTransportSession{
		SessionID:     uCtx.stream.StreamID(),
		conn:          uCtx.conn,
		connectStream: uCtx.stream,
		router:        uCtx.router,
		bidiCh:        make(chan *Stream, 64),
		dgramCh:       make(chan []byte, 128),
		closedCh:      make(chan struct{}),
	}
	uCtx.router.register(sess)
	return sess, nil
}

// DialWebTransport establishes an outbound RFC 9297 WebTransport session over HTTP/3 to urlStr.
func DialWebTransport(ctx context.Context, urlStr string, tlsCfg *tls.Config) (*WebTransportSession, error) {
	u, err := url.Parse(urlStr)
	if err != nil {
		return nil, err
	}
	addr := u.Host
	if !strings.Contains(addr, ":") {
		addr += ":443"
	}
	var cloned *tls.Config
	if tlsCfg != nil {
		cloned = tlsCfg.Clone()
	} else {
		cloned = &tls.Config{}
	}
	cloned.NextProtos = []string{NextProtoH3}

	conn, err := DialAddr(ctx, addr, cloned)
	if err != nil {
		return nil, err
	}
	_ = sendControlSettings(conn)
	sess, err := DialWebTransportOnConn(ctx, conn, urlStr)
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	return sess, nil
}

// DialWebTransportOnConn opens a multiplexed RFC 9297 WebTransport session on an existing HTTP/3 QUIC connection,
// enabling multiple Quarter-Stream-ID WebTransport sessions to share one underlying QUIC UDP connection.
func DialWebTransportOnConn(ctx context.Context, conn *Conn, urlStr string) (*WebTransportSession, error) {
	if conn == nil {
		return nil, errors.New("quic/webtransport: nil QUIC connection")
	}
	u, err := url.Parse(urlStr)
	if err != nil {
		return nil, err
	}
	router := conn.ensureWTClientRouter()

	// Open Session CONNECT bidirectional stream and pre-register the session before sending
	// CONNECT headers so immediate server-pushed streams/datagrams cannot race ahead of registration.
	connectSt, err := conn.OpenStream()
	if err != nil {
		return nil, err
	}
	sess := &WebTransportSession{
		SessionID:     connectSt.StreamID(),
		conn:          conn,
		connectStream: connectSt,
		router:        router,
		bidiCh:        make(chan *Stream, 64),
		dgramCh:       make(chan []byte, 128),
		closedCh:      make(chan struct{}),
	}
	router.register(sess)

	pathVal := u.RequestURI()
	if pathVal == "" {
		pathVal = "/"
	}
	fields := []HeaderField{
		{Name: ":method", Value: http.MethodConnect},
		{Name: ":protocol", Value: "webtransport"},
		{Name: ":scheme", Value: "https"},
		{Name: ":authority", Value: u.Host},
		{Name: ":path", Value: pathVal},
	}
	if err := writeH3Frame(connectSt, h3FrameHeaders, EncodeQPACKFieldSection(fields)); err != nil {
		router.unregister(sess.SessionID)
		_ = connectSt.Close()
		return nil, err
	}

	ft, payload, err := readH3Frame(connectSt)
	if err != nil || ft != h3FrameHeaders {
		router.unregister(sess.SessionID)
		_ = connectSt.Close()
		return nil, fmt.Errorf("quic/webtransport: CONNECT handshake failed: %w", err)
	}
	respFields, err := DecodeQPACKFieldSection(payload)
	if err != nil {
		router.unregister(sess.SessionID)
		_ = connectSt.Close()
		return nil, err
	}
	status := 0
	for _, f := range respFields {
		if f.Name == ":status" {
			status, _ = strconv.Atoi(f.Value)
		}
	}
	if status != http.StatusOK {
		router.unregister(sess.SessionID)
		_ = connectSt.Close()
		return nil, fmt.Errorf("quic/webtransport: server rejected WebTransport with status %d", status)
	}
	return sess, nil
}

// OpenStream opens a new bidirectional WebTransport stream associated with this session.
func (ws *WebTransportSession) OpenStream() (*Stream, error) {
	st, err := ws.conn.OpenStream()
	if err != nil {
		return nil, err
	}
	var hdr []byte
	hdr = EncodeVarInt(hdr, wtBidiStreamSignal)
	hdr = EncodeVarInt(hdr, ws.SessionID)
	if _, err := st.Write(hdr); err != nil {
		_ = st.Close()
		return nil, err
	}
	return st, nil
}

// AcceptStream waits for the next peer-initiated bidirectional WebTransport stream on this session.
func (ws *WebTransportSession) AcceptStream(ctx context.Context) (*Stream, error) {
	select {
	case st := <-ws.bidiCh:
		return st, nil
	case <-ws.closedCh:
		return nil, ErrConnectionClosed
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// SendDatagram sends an RFC 9297 HTTP/3 datagram prefixed with QuarterStreamID = SessionID / 4.
func (ws *WebTransportSession) SendDatagram(payload []byte) error {
	var buf []byte
	buf = EncodeVarInt(buf, ws.SessionID/4)
	buf = append(buf, payload...)
	return ws.conn.SendDatagram(buf)
}

// ReceiveDatagram waits for the next RFC 9297 HTTP/3 datagram belonging to this WebTransport session.
func (ws *WebTransportSession) ReceiveDatagram(ctx context.Context) ([]byte, error) {
	select {
	case dg := <-ws.dgramCh:
		return dg, nil
	case <-ws.closedCh:
		return nil, ErrConnectionClosed
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// Close terminates the WebTransport session and unregisters it from the connection session router.
func (ws *WebTransportSession) Close() error {
	ws.closeOnce.Do(func() {
		if ws.router != nil {
			ws.router.unregister(ws.SessionID)
		}
		close(ws.closedCh)
		_ = ws.connectStream.CloseWrite()
	})
	return nil
}
