package bridge

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/textproto"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// FastCGI v1 Wire Constants (FastCGI Specification v1.0).
const (
	FCGIVersion1 uint8 = 1

	FCGIBeginRequest uint8 = 1
	FCGIAbortRequest uint8 = 2
	FCGIEndRequest   uint8 = 3
	FCGIParams       uint8 = 4
	FCGIStdin        uint8 = 5
	FCGIStdout       uint8 = 6
	FCGIStderr       uint8 = 7
	FCGIData         uint8 = 8

	FCGIRoleResponder uint16 = 1
	FCGIKeepConn      uint8  = 1

	FCGIRequestComplete uint8 = 0
	fcgiHeaderLen             = 8
	fcgiMaxRecordChunk        = 65528 // 8-byte aligned <= 65535
)

type fcgiRecord struct {
	Version   uint8
	Type      uint8
	RequestID uint16
	Content   []byte
}

func writeFCGIRecord(w io.Writer, recType uint8, reqID uint16, content []byte) error {
	padLen := (8 - (len(content) % 8)) % 8
	var hdr [fcgiHeaderLen]byte
	hdr[0] = FCGIVersion1
	hdr[1] = recType
	binary.BigEndian.PutUint16(hdr[2:4], reqID)
	binary.BigEndian.PutUint16(hdr[4:6], uint16(len(content)))
	hdr[6] = uint8(padLen)
	hdr[7] = 0
	if _, err := w.Write(hdr[:]); err != nil {
		return err
	}
	if len(content) > 0 {
		if _, err := w.Write(content); err != nil {
			return err
		}
	}
	if padLen > 0 {
		var zeroPad [8]byte
		if _, err := w.Write(zeroPad[:padLen]); err != nil {
			return err
		}
	}
	return nil
}

func writeFCGIStream(w io.Writer, recType uint8, reqID uint16, data []byte) error {
	for len(data) > 0 {
		chunk := data
		if len(chunk) > fcgiMaxRecordChunk {
			chunk = data[:fcgiMaxRecordChunk]
		}
		if err := writeFCGIRecord(w, recType, reqID, chunk); err != nil {
			return err
		}
		data = data[len(chunk):]
	}
	// Terminate stream with an empty record.
	return writeFCGIRecord(w, recType, reqID, nil)
}

func readFCGIRecord(r io.Reader) (fcgiRecord, error) {
	var hdr [fcgiHeaderLen]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return fcgiRecord{}, err
	}
	if hdr[0] != FCGIVersion1 {
		return fcgiRecord{}, &BridgeError{
			Category: CategoryUpstreamProtocolError,
			Code:     "BAD_FCGI_VERSION",
			Stage:    StageDispatchedUncertain,
			Message:  fmt.Sprintf("unsupported FastCGI record version %d", hdr[0]),
			Cause:    ErrMalformedFrame,
		}
	}
	cLen := int(binary.BigEndian.Uint16(hdr[4:6]))
	padLen := int(hdr[6])
	var content []byte
	if cLen > 0 {
		content = make([]byte, cLen)
		if _, err := io.ReadFull(r, content); err != nil {
			return fcgiRecord{}, err
		}
	}
	if padLen > 0 {
		var pad [256]byte
		if _, err := io.ReadFull(r, pad[:padLen]); err != nil {
			return fcgiRecord{}, err
		}
	}
	return fcgiRecord{
		Version:   hdr[0],
		Type:      hdr[1],
		RequestID: binary.BigEndian.Uint16(hdr[2:4]),
		Content:   content,
	}, nil
}

func appendFCGILength(dst []byte, n int) []byte {
	if n <= 127 {
		return append(dst, byte(n))
	}
	var b [4]byte
	binary.BigEndian.PutUint32(b[:], uint32(n)|0x80000000)
	return append(dst, b[:]...)
}

// EncodeFastCGINameValues encodes CGI/FastCGI name-value pairs deterministically using 1-byte or 4-byte lengths.
func EncodeFastCGINameValues(params map[string]string) []byte {
	if len(params) == 0 {
		return nil
	}
	keys := make([]string, 0, len(params))
	for k := range params {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]byte, 0, len(params)*48)
	for _, k := range keys {
		v := params[k]
		out = appendFCGILength(out, len(k))
		out = appendFCGILength(out, len(v))
		out = append(out, k...)
		out = append(out, v...)
	}
	return out
}

// DecodeFastCGINameValues decodes FastCGI name-value pairs with strict bounds checking.
func DecodeFastCGINameValues(data []byte) (map[string]string, error) {
	out := make(map[string]string)
	pos := 0
	readLen := func() (int, error) {
		if pos >= len(data) {
			return 0, io.ErrUnexpectedEOF
		}
		if data[pos]&0x80 == 0 {
			l := int(data[pos])
			pos++
			return l, nil
		}
		if pos+4 > len(data) {
			return 0, io.ErrUnexpectedEOF
		}
		l := int(binary.BigEndian.Uint32(data[pos:pos+4]) & 0x7FFFFFFF)
		pos += 4
		return l, nil
	}
	for pos < len(data) {
		kLen, err := readLen()
		if err != nil {
			return nil, err
		}
		vLen, err := readLen()
		if err != nil {
			return nil, err
		}
		if kLen < 0 || vLen < 0 || pos+kLen > len(data) || pos+kLen+vLen > len(data) {
			return nil, io.ErrUnexpectedEOF
		}
		k := string(data[pos : pos+kLen])
		pos += kLen
		v := string(data[pos : pos+vLen])
		pos += vLen
		out[k] = v
	}
	return out, nil
}

// =============================================================================
// FastCGIRelay — Pooled HTTP-to-FastCGI (php-fpm / RawPress / RawPHP) Bridge
// =============================================================================

// FastCGIConfig configures a native zero-dependency FastCGI v1 HTTP bridge.
type FastCGIConfig struct {
	Target              TargetEndpoint
	Policy              DestinationPolicy
	HeaderPolicy        ForwardedHeaderPolicy
	DocumentRoot        string
	ScriptFilename      string // Optional fixed front controller (e.g. "/var/www/index.php")
	StripPathPrefix     string
	Env                 map[string]string
	KeepConn            bool
	MaxPoolSize         int
	MaxConcurrent       int
	MaxRequestBodyBytes int64
	MaxStderrBytes      int
	DialTimeout         time.Duration
	WriteTimeout        time.Duration
	ReadTimeout         time.Duration
	StderrCallback      func(req *http.Request, stderr string)
	EventHook           func(DiagnosticEvent)
}

// DefaultFastCGIConfig returns hardened defaults for talking to a local php-fpm / FastCGI pool.
func DefaultFastCGIConfig(target TargetEndpoint, docRoot, scriptFilename string) FastCGIConfig {
	return FastCGIConfig{
		Target:              target,
		Policy:              DefaultLocalWorkerPolicy(),
		HeaderPolicy:        DefaultForwardedHeaderPolicy(),
		DocumentRoot:        docRoot,
		ScriptFilename:      scriptFilename,
		KeepConn:            true,
		MaxPoolSize:         8,
		MaxConcurrent:       256,
		MaxRequestBodyBytes: 16 << 20,
		MaxStderrBytes:      64 << 10,
		DialTimeout:         3 * time.Second,
		WriteTimeout:        10 * time.Second,
		ReadTimeout:         30 * time.Second,
	}
}

// FastCGIRelay translates net/http requests into pooled FastCGI v1 streams (compatible with php-fpm)
// while enforcing DestinationPolicy, httpoxy stripping, path-traversal protection, W3C traceparent
// propagation, streaming responses, and strict StageDispatchedUncertain non-replay discipline.
type FastCGIRelay struct {
	cfg     FastCGIConfig
	docRoot string
	metrics BridgeMetrics
	sem     chan struct{}

	poolMu sync.Mutex
	idle   []net.Conn
	closed atomic.Bool
}

// NewFastCGIRelay validates cfg and returns a ready-to-use FastCGIRelay without opening sockets at init.
func NewFastCGIRelay(cfg FastCGIConfig) (*FastCGIRelay, error) {
	if err := cfg.Policy.ValidateTarget(context.Background(), cfg.Target); err != nil {
		return nil, err
	}
	cleanRoot := filepath.Clean(strings.TrimSpace(cfg.DocumentRoot))
	if cleanRoot == "" || cleanRoot == "." {
		cleanRoot = "/"
	}
	if cfg.MaxPoolSize <= 0 {
		cfg.MaxPoolSize = 8
	}
	if cfg.MaxConcurrent <= 0 {
		cfg.MaxConcurrent = 256
	}
	if cfg.MaxRequestBodyBytes <= 0 {
		cfg.MaxRequestBodyBytes = 16 << 20
	}
	if cfg.MaxStderrBytes <= 0 {
		cfg.MaxStderrBytes = 64 << 10
	}
	if cfg.DialTimeout <= 0 {
		cfg.DialTimeout = 3 * time.Second
	}
	if cfg.WriteTimeout <= 0 {
		cfg.WriteTimeout = 10 * time.Second
	}
	if cfg.ReadTimeout <= 0 {
		cfg.ReadTimeout = 30 * time.Second
	}
	return &FastCGIRelay{
		cfg:     cfg,
		docRoot: cleanRoot,
		sem:     make(chan struct{}, cfg.MaxConcurrent),
	}, nil
}

// Metrics returns the relay's atomic telemetry counters.
func (f *FastCGIRelay) Metrics() *BridgeMetrics { return &f.metrics }

// Close closes any idle pooled FastCGI connections.
func (f *FastCGIRelay) Close() error {
	f.closed.Store(true)
	f.poolMu.Lock()
	conns := f.idle
	f.idle = nil
	f.poolMu.Unlock()
	for _, c := range conns {
		_ = c.Close()
	}
	return nil
}

func (f *FastCGIRelay) popIdleConn() net.Conn {
	if !f.cfg.KeepConn {
		return nil
	}
	f.poolMu.Lock()
	defer f.poolMu.Unlock()
	n := len(f.idle)
	if n == 0 {
		return nil
	}
	c := f.idle[n-1]
	f.idle = f.idle[:n-1]
	return c
}

func (f *FastCGIRelay) pushIdleConn(c net.Conn) {
	if c == nil || !f.cfg.KeepConn || f.closed.Load() {
		if c != nil {
			_ = c.Close()
		}
		return
	}
	f.poolMu.Lock()
	if len(f.idle) >= f.cfg.MaxPoolSize {
		f.poolMu.Unlock()
		_ = c.Close()
		return
	}
	f.idle = append(f.idle, c)
	f.poolMu.Unlock()
}

func (f *FastCGIRelay) resolveScript(urlPath string) (scriptFile, scriptName string, err error) {
	relPath := urlPath
	if f.cfg.StripPathPrefix != "" && strings.HasPrefix(relPath, f.cfg.StripPathPrefix) {
		relPath = strings.TrimPrefix(relPath, f.cfg.StripPathPrefix)
		if !strings.HasPrefix(relPath, "/") {
			relPath = "/" + relPath
		}
	}
	if strings.Contains(relPath, "\x00") || strings.Contains(relPath, "..") {
		return "", "", &BridgeError{
			Category: CategoryPolicyRejected,
			Code:     "FCGI_PATH_TRAVERSAL",
			Stage:    StageBeforeWrite,
			Target:   f.cfg.Target.String(),
			Message:  "path traversal rejected before FastCGI dispatch",
			Cause:    ErrDestinationForbidden,
		}
	}
	cleanRel := path.Clean("/" + relPath)
	if strings.TrimSpace(f.cfg.ScriptFilename) != "" {
		return f.cfg.ScriptFilename, cleanRel, nil
	}
	joined := filepath.Join(f.docRoot, filepath.FromSlash(cleanRel))
	if f.docRoot != "/" && joined != f.docRoot && !strings.HasPrefix(joined, f.docRoot+string(filepath.Separator)) {
		return "", "", &BridgeError{
			Category: CategoryPolicyRejected,
			Code:     "FCGI_DOCROOT_ESCAPE",
			Stage:    StageBeforeWrite,
			Target:   f.cfg.Target.String(),
			Message:  "resolved script escaped DocumentRoot",
			Cause:    ErrDestinationForbidden,
		}
	}
	return joined, cleanRel, nil
}

// ServeHTTP satisfies net/http.Handler.
func (f *FastCGIRelay) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if f.closed.Load() {
		http.Error(w, "fastcgi bridge closed", http.StatusServiceUnavailable)
		return
	}

	select {
	case f.sem <- struct{}{}:
		defer func() { <-f.sem }()
	default:
		f.metrics.OverloadRejections.Add(1)
		http.Error(w, "fastcgi bridge overloaded", http.StatusServiceUnavailable)
		return
	}

	scriptFile, scriptName, pathErr := f.resolveScript(r.URL.Path)
	if pathErr != nil {
		f.metrics.recordError(pathErr)
		http.Error(w, "bad request path", http.StatusBadRequest)
		return
	}

	var reqBody []byte
	if r.Body != nil {
		limited := io.LimitReader(r.Body, f.cfg.MaxRequestBodyBytes+1)
		var bErr error
		reqBody, bErr = io.ReadAll(limited)
		if bErr != nil {
			http.Error(w, "failed reading request body", http.StatusBadRequest)
			return
		}
		if int64(len(reqBody)) > f.cfg.MaxRequestBodyBytes {
			http.Error(w, "request entity too large", http.StatusRequestEntityTooLarge)
			return
		}
	}

	params := f.buildCGIParams(r, scriptFile, scriptName, len(reqBody))
	encodedParams := EncodeFastCGINameValues(params)

	f.metrics.RequestsStarted.Add(1)
	f.metrics.FastCGIRequests.Add(1)
	f.metrics.ActiveInFlight.Add(1)
	defer f.metrics.ActiveInFlight.Add(-1)

	err := f.executeOnceOrReconnectIdle(r.Context(), encodedParams, reqBody, w, r)
	if err != nil {
		f.metrics.recordError(err)
	} else {
		f.metrics.RequestsCompleted.Add(1)
	}
}

func (f *FastCGIRelay) buildCGIParams(r *http.Request, scriptFile, scriptName string, contentLen int) map[string]string {
	sanitized := SanitizeForwardedHeaders(r.Header, r.RemoteAddr, r.Host, r.TLS != nil, false, f.cfg.HeaderPolicy)

	remoteHost, remotePort := r.RemoteAddr, "0"
	if h, p, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		remoteHost, remotePort = h, p
	}
	serverName, serverPort := r.Host, "80"
	if r.TLS != nil {
		serverPort = "443"
	}
	if h, p, err := net.SplitHostPort(r.Host); err == nil {
		serverName, serverPort = h, p
	}
	if serverName == "" {
		serverName = "localhost"
	}

	params := make(map[string]string, len(sanitized)+18+len(f.cfg.Env))
	for k, v := range f.cfg.Env {
		params[k] = v
	}
	reqURI := r.URL.RequestURI()
	if f.cfg.StripPathPrefix != "" && strings.HasPrefix(r.URL.Path, f.cfg.StripPathPrefix) {
		strippedPath := strings.TrimPrefix(r.URL.Path, f.cfg.StripPathPrefix)
		if strippedPath == "" || !strings.HasPrefix(strippedPath, "/") {
			strippedPath = "/" + strippedPath
		}
		reqURI = strippedPath
		if r.URL.RawQuery != "" {
			reqURI += "?" + r.URL.RawQuery
		}
		if _, exists := params["HTTP_X_FORWARDED_PREFIX"]; !exists {
			params["HTTP_X_FORWARDED_PREFIX"] = f.cfg.StripPathPrefix
		}
	}
	params["GATEWAY_INTERFACE"] = "CGI/1.1"
	params["SERVER_SOFTWARE"] = "RawGo-Unified-Bridge/" + Version
	params["SERVER_PROTOCOL"] = r.Proto
	params["REQUEST_METHOD"] = r.Method
	params["REQUEST_URI"] = reqURI
	params["DOCUMENT_ROOT"] = f.docRoot
	params["SCRIPT_FILENAME"] = scriptFile
	params["SCRIPT_NAME"] = scriptName
	params["QUERY_STRING"] = r.URL.RawQuery
	params["REMOTE_ADDR"] = remoteHost
	params["REMOTE_PORT"] = remotePort
	params["SERVER_NAME"] = serverName
	params["SERVER_PORT"] = serverPort
	params["REDIRECT_STATUS"] = "200"
	if r.TLS != nil {
		params["HTTPS"] = "on"
	}
	if ct := r.Header.Get("Content-Type"); ct != "" {
		params["CONTENT_TYPE"] = ct
	}
	if contentLen > 0 || r.ContentLength >= 0 {
		params["CONTENT_LENGTH"] = strconv.Itoa(contentLen)
	}

	for k, vals := range sanitized {
		// Defeat CVE-2016-5385 (httpoxy): NEVER populate HTTP_PROXY from untrusted Proxy request header!
		if strings.EqualFold(k, "Proxy") || strings.EqualFold(k, "Content-Type") || strings.EqualFold(k, "Content-Length") {
			continue
		}
		cgiKey := "HTTP_" + strings.ToUpper(strings.ReplaceAll(k, "-", "_"))
		sep := ", "
		if strings.EqualFold(k, "Cookie") {
			sep = "; "
		}
		params[cgiKey] = strings.Join(vals, sep)
	}
	if r.Host != "" {
		params["HTTP_HOST"] = r.Host
	}
	return params
}

func (f *FastCGIRelay) executeOnceOrReconnectIdle(
	ctx context.Context,
	encodedParams []byte,
	reqBody []byte,
	w http.ResponseWriter,
	r *http.Request,
) error {
	const reqID uint16 = 1

	conn := f.popIdleConn()
	fromIdlePool := conn != nil
	if conn == nil {
		var dErr error
		conn, dErr = DialValidatedStream(ctx, f.cfg.Target, f.cfg.Policy, f.cfg.DialTimeout)
		if dErr != nil {
			http.Error(w, "fastcgi upstream unavailable", http.StatusBadGateway)
			return dErr
		}
	}

	// Build initial FCGI_BEGIN_REQUEST + FCGI_PARAMS + FCGI_STDIN buffer so we know exact byte dispatch stage.
	var wireBuf bytes.Buffer
	var beginBody [8]byte
	binary.BigEndian.PutUint16(beginBody[0:2], FCGIRoleResponder)
	if f.cfg.KeepConn {
		beginBody[2] = FCGIKeepConn
	}
	_ = writeFCGIRecord(&wireBuf, FCGIBeginRequest, reqID, beginBody[:])
	_ = writeFCGIStream(&wireBuf, FCGIParams, reqID, encodedParams)
	_ = writeFCGIStream(&wireBuf, FCGIStdin, reqID, reqBody)

	_ = conn.SetWriteDeadline(time.Now().Add(f.cfg.WriteTimeout))
	written, wErr := conn.Write(wireBuf.Bytes())
	_ = conn.SetWriteDeadline(time.Time{})
	if written > 0 {
		f.metrics.BytesDownstreamToUp.Add(uint64(written))
	}
	if wErr != nil {
		_ = conn.Close()
		// ONLY if zero bytes entered an idle pooled connection may we dial a fresh socket once!
		if written == 0 && fromIdlePool && ctx.Err() == nil {
			freshConn, dErr := DialValidatedStream(ctx, f.cfg.Target, f.cfg.Policy, f.cfg.DialTimeout)
			if dErr != nil {
				http.Error(w, "fastcgi upstream unavailable", http.StatusBadGateway)
				return dErr
			}
			conn = freshConn
			_ = conn.SetWriteDeadline(time.Now().Add(f.cfg.WriteTimeout))
			written2, wErr2 := conn.Write(wireBuf.Bytes())
			_ = conn.SetWriteDeadline(time.Time{})
			if written2 > 0 {
				f.metrics.BytesDownstreamToUp.Add(uint64(written2))
			}
			if wErr2 != nil {
				_ = conn.Close()
				return f.failDispatchedOrBeforeWrite(w, written2 > 0, wErr2)
			}
		} else {
			return f.failDispatchedOrBeforeWrite(w, written > 0, wErr)
		}
	}

	// Watch caller context cancellation while reading upstream FastCGI response!
	doneRead := make(chan struct{})
	defer close(doneRead)
	go func(c net.Conn) {
		select {
		case <-ctx.Done():
			_ = c.SetDeadline(time.Now())
		case <-doneRead:
		}
	}(conn)

	br := bufio.NewReaderSize(conn, 32*1024)
	var (
		headerBuf     bytes.Buffer
		headersParsed bool
		stderrBuf     bytes.Buffer
		flusher, _    = w.(http.Flusher)
	)

	for {
		_ = conn.SetReadDeadline(time.Now().Add(f.cfg.ReadTimeout))
		rec, rErr := readFCGIRecord(br)
		_ = conn.SetReadDeadline(time.Time{})
		if rErr != nil {
			_ = conn.Close()
			if !headersParsed {
				w.Header().Set("X-RawGo-Bridge-Uncertain", "true")
				http.Error(w, "fastcgi upstream failed after request dispatch (uncertain outcome; not replayed)", http.StatusBadGateway)
			}
			cat := CategoryUncertainOutcome
			if ctx.Err() != nil {
				if errors.Is(ctx.Err(), context.DeadlineExceeded) {
					cat = CategoryTimeout
				} else {
					cat = CategoryDownstreamCancelled
				}
			}
			return &BridgeError{
				Category:  cat,
				Code:      "FCGI_READ_FAILED_IN_FLIGHT",
				Stage:     StageDispatchedUncertain,
				Uncertain: true,
				Target:    f.cfg.Target.String(),
				Message:   "FastCGI worker disconnected or timed out after dispatch; never replayed",
				Cause:     rErr,
			}
		}

		f.metrics.BytesUpstreamToDown.Add(uint64(fcgiHeaderLen + len(rec.Content)))

		switch rec.Type {
		case FCGIStdout:
			if len(rec.Content) == 0 {
				continue
			}
			if !headersParsed {
				headerBuf.Write(rec.Content)
				raw := headerBuf.Bytes()
				sepIdx, sepLen := findCGIHeaderEnd(raw)
				if sepIdx >= 0 {
					hdrBlock := raw[:sepIdx]
					bodyRemainder := raw[sepIdx+sepLen:]
					status, pErr := applyCGIHeaders(w, hdrBlock, f.cfg.HeaderPolicy.StripUpstreamResponseHeaders)
					if pErr != nil {
						_ = conn.Close()
						http.Error(w, "malformed FastCGI response headers", http.StatusBadGateway)
						return &BridgeError{
							Category: CategoryUpstreamProtocolError,
							Code:     "MALFORMED_CGI_HEADERS",
							Stage:    StageConfirmed,
							Target:   f.cfg.Target.String(),
							Message:  pErr.Error(),
							Cause:    pErr,
						}
					}
					w.WriteHeader(status)
					headersParsed = true
					if len(bodyRemainder) > 0 {
						_, _ = w.Write(bodyRemainder)
						if flusher != nil {
							flusher.Flush()
						}
					}
				} else if headerBuf.Len() > 128*1024 {
					_ = conn.Close()
					http.Error(w, "FastCGI response headers exceed 128 KiB limit", http.StatusBadGateway)
					return &BridgeError{
						Category: CategoryUpstreamProtocolError,
						Code:     "CGI_HEADERS_TOO_LARGE",
						Stage:    StageConfirmed,
						Target:   f.cfg.Target.String(),
						Message:  "FastCGI response headers exceeded 128 KiB",
					}
				}
			} else {
				_, _ = w.Write(rec.Content)
				if flusher != nil {
					flusher.Flush()
				}
			}

		case FCGIStderr:
			if len(rec.Content) > 0 && stderrBuf.Len() < f.cfg.MaxStderrBytes {
				rem := f.cfg.MaxStderrBytes - stderrBuf.Len()
				chunk := rec.Content
				if len(chunk) > rem {
					chunk = chunk[:rem]
				}
				stderrBuf.Write(chunk)
			}

		case FCGIEndRequest:
			if stderrBuf.Len() > 0 && f.cfg.StderrCallback != nil {
				f.cfg.StderrCallback(r, stderrBuf.String())
			}
			if !headersParsed {
				if headerBuf.Len() > 0 {
					w.WriteHeader(http.StatusOK)
					_, _ = w.Write(headerBuf.Bytes())
				} else {
					w.WriteHeader(http.StatusOK)
				}
			}
			if br.Buffered() == 0 {
				f.pushIdleConn(conn)
			} else {
				_ = conn.Close()
			}
			return nil
		}
	}
}

func (f *FastCGIRelay) failDispatchedOrBeforeWrite(w http.ResponseWriter, partialSent bool, cause error) error {
	if partialSent {
		w.Header().Set("X-RawGo-Bridge-Uncertain", "true")
		http.Error(w, "fastcgi write broke mid-dispatch (uncertain outcome)", http.StatusBadGateway)
		return &BridgeError{
			Category:  CategoryUncertainOutcome,
			Code:      "FCGI_PARTIAL_WRITE",
			Stage:     StageDispatchedUncertain,
			Uncertain: true,
			Target:    f.cfg.Target.String(),
			Message:   "FastCGI connection broke mid-write; never replayed",
			Cause:     cause,
		}
	}
	http.Error(w, "fastcgi write failed before dispatch", http.StatusBadGateway)
	return &BridgeError{
		Category: CategoryUpstreamUnavailable,
		Code:     "FCGI_WRITE_FAILED",
		Stage:    StageBeforeWrite,
		Target:   f.cfg.Target.String(),
		Message:  "FastCGI write failed before bytes entered socket",
		Cause:    cause,
	}
}

func findCGIHeaderEnd(b []byte) (int, int) {
	if i := bytes.Index(b, []byte("\r\n\r\n")); i >= 0 {
		return i, 4
	}
	if i := bytes.Index(b, []byte("\n\n")); i >= 0 {
		return i, 2
	}
	return -1, 0
}

func applyCGIHeaders(w http.ResponseWriter, hdrBlock []byte, stripExtra []string) (int, error) {
	normalized := bytes.ReplaceAll(hdrBlock, []byte("\r\n"), []byte("\n"))
	normalized = bytes.ReplaceAll(normalized, []byte("\n"), []byte("\r\n"))
	normalized = append(normalized, []byte("\r\n\r\n")...)

	tp := textproto.NewReader(bufio.NewReader(bytes.NewReader(normalized)))
	mimeHdr, err := tp.ReadMIMEHeader()
	if err != nil && !errors.Is(err, io.EOF) {
		return 0, err
	}

	status := http.StatusOK
	if rawStatus := strings.TrimSpace(mimeHdr.Get("Status")); rawStatus != "" {
		fields := strings.Fields(rawStatus)
		if len(fields) > 0 {
			if code, cErr := strconv.Atoi(fields[0]); cErr == nil && code >= 100 && code <= 599 {
				status = code
			}
		}
		mimeHdr.Del("Status")
	}
	if mimeHdr.Get("Location") != "" && status == http.StatusOK {
		status = http.StatusFound
	}
	SanitizeUpstreamResponseHeaders(w.Header(), http.Header(mimeHdr), false, stripExtra)
	return status, nil
}

// =============================================================================
// Pure-Go FastCGIServer (Standalone Test & Reference Responder)
// =============================================================================

// FastCGIResponderFunc processes one FastCGI responder request in pure Go.
type FastCGIResponderFunc func(ctx context.Context, params map[string]string, stdin []byte, stdout, stderr io.Writer) int

// FastCGIServer is a zero-dependency pure-Go FastCGI v1 responder supporting FCGI_KEEP_CONN.
type FastCGIServer struct {
	handler FastCGIResponderFunc
}

// NewFastCGIServer creates a FastCGIServer backed by handler.
func NewFastCGIServer(handler FastCGIResponderFunc) *FastCGIServer {
	return &FastCGIServer{handler: handler}
}

// Serve accepts connections on ln until ctx is cancelled or ln is closed.
func (s *FastCGIServer) Serve(ctx context.Context, ln net.Listener) error {
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		select {
		case <-ctx.Done():
			_ = ln.Close()
		case <-stop:
		}
	}()
	for {
		c, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return nil
			}
			return err
		}
		go func(conn net.Conn) { _ = s.HandleConn(ctx, conn) }(c)
	}
}

type fcgiRecordWriter struct {
	w       io.Writer
	recType uint8
	reqID   uint16
}

func (fw *fcgiRecordWriter) Write(p []byte) (int, error) {
	total := len(p)
	for len(p) > 0 {
		chunk := p
		if len(chunk) > fcgiMaxRecordChunk {
			chunk = p[:fcgiMaxRecordChunk]
		}
		if err := writeFCGIRecord(fw.w, fw.recType, fw.reqID, chunk); err != nil {
			return 0, err
		}
		p = p[len(chunk):]
	}
	return total, nil
}

// HandleConn serves one or more sequential/keep-alive FastCGI requests on conn.
func (s *FastCGIServer) HandleConn(ctx context.Context, conn net.Conn) error {
	defer func() { _ = conn.Close() }()
	br := bufio.NewReaderSize(conn, 32*1024)

	var (
		activeID    uint16
		keepConn    bool
		paramsRaw   bytes.Buffer
		stdinRaw    bytes.Buffer
		paramsEnded bool
	)

	for {
		rec, err := readFCGIRecord(br)
		if err != nil {
			return nil
		}
		switch rec.Type {
		case FCGIBeginRequest:
			if len(rec.Content) < 8 {
				return ErrMalformedFrame
			}
			activeID = rec.RequestID
			keepConn = (rec.Content[2] & FCGIKeepConn) != 0
			paramsRaw.Reset()
			stdinRaw.Reset()
			paramsEnded = false

		case FCGIParams:
			if rec.RequestID != activeID {
				continue
			}
			if len(rec.Content) == 0 {
				paramsEnded = true
			} else if !paramsEnded {
				paramsRaw.Write(rec.Content)
			}

		case FCGIStdin:
			if rec.RequestID != activeID {
				continue
			}
			if len(rec.Content) > 0 {
				stdinRaw.Write(rec.Content)
				continue
			}
			// Empty FCGI_STDIN signals request ready!
			params, pErr := DecodeFastCGINameValues(paramsRaw.Bytes())
			if pErr != nil {
				return pErr
			}
			outW := &fcgiRecordWriter{w: conn, recType: FCGIStdout, reqID: activeID}
			errW := &fcgiRecordWriter{w: conn, recType: FCGIStderr, reqID: activeID}
			appStatus := 0
			if s.handler != nil {
				appStatus = s.handler(ctx, params, stdinRaw.Bytes(), outW, errW)
			}
			_ = writeFCGIRecord(conn, FCGIStdout, activeID, nil)
			_ = writeFCGIRecord(conn, FCGIStderr, activeID, nil)
			var endBody [8]byte
			binary.BigEndian.PutUint32(endBody[0:4], uint32(appStatus))
			endBody[4] = FCGIRequestComplete
			if wErr := writeFCGIRecord(conn, FCGIEndRequest, activeID, endBody[:]); wErr != nil {
				return wErr
			}
			if !keepConn {
				return nil
			}
		}
	}
}
