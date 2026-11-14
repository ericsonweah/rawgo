package uhttp

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"html/template"
	"io"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// MaxPooledResponseBufferCap is the maximum capacity (256 KiB) of a *bytes.Buffer
// retained in responseBufferPool. Larger buffers are discarded after use so transient
// multi-megabyte responses do not pin heap memory across GC cycles.
const MaxPooledResponseBufferCap = 256 * 1024

var responseBufferPool = sync.Pool{
	New: func() any {
		return bytes.NewBuffer(make([]byte, 0, 1024))
	},
}

func getResponseBuffer() *bytes.Buffer {
	buf := responseBufferPool.Get().(*bytes.Buffer)
	buf.Reset()
	return buf
}

func putResponseBuffer(buf *bytes.Buffer) {
	if buf == nil || buf.Cap() > MaxPooledResponseBufferCap {
		return
	}
	buf.Reset()
	responseBufferPool.Put(buf)
}

// ViewRenderer is a focused interface for integrating template engines (such as rawgo-view
// or custom html/template sets) into rawhttp without coupling primitives.
type ViewRenderer interface {
	Render(w io.Writer, name string, data any) error
}

// ResponseRecorder wraps an http.ResponseWriter to track response commitment,
// status code, and bytes written while preserving native ResponseController,
// Flusher, Hijacker, Pusher, ReaderFrom, and trailer capabilities.
type ResponseRecorder struct {
	w             http.ResponseWriter
	status        int
	committed     bool
	written       int64
	onSlotRelease func() bool
}

// WrapResponseWriter wraps w in a *ResponseRecorder if it is not already one.
func WrapResponseWriter(w http.ResponseWriter) *ResponseRecorder {
	if rec, ok := w.(*ResponseRecorder); ok && rec != nil {
		return rec
	}
	return &ResponseRecorder{
		w:      w,
		status: http.StatusOK,
	}
}

func (r *ResponseRecorder) setSlotReleaser(fn func() bool) {
	if r != nil && r.onSlotRelease == nil {
		r.onSlotRelease = fn
	}
}

func (r *ResponseRecorder) releaseSlot() bool {
	if r != nil && r.onSlotRelease != nil {
		return r.onSlotRelease()
	}
	return false
}

// ReleaseUnarySlot releases the Server's unary request concurrency slot (if still held)
// for a hijacked or explicitly opted-out long-lived streaming response. It is safe and
// idempotent to call multiple times.
func ReleaseUnarySlot(w http.ResponseWriter) bool {
	for w != nil {
		if rec, ok := w.(*ResponseRecorder); ok {
			return rec.releaseSlot()
		}
		u, ok := w.(interface{ Unwrap() http.ResponseWriter })
		if !ok {
			break
		}
		w = u.Unwrap()
	}
	return false
}

// IsCommitted reports whether w (if wrapped by ResponseRecorder) has already sent
// HTTP response headers or body bytes.
func IsCommitted(w http.ResponseWriter) bool {
	for w != nil {
		if rec, ok := w.(*ResponseRecorder); ok {
			return rec.Committed()
		}
		u, ok := w.(interface{ Unwrap() http.ResponseWriter })
		if !ok {
			break
		}
		w = u.Unwrap()
	}
	return false
}

// Unwrap returns the underlying http.ResponseWriter for net/http.ResponseController.
func (r *ResponseRecorder) Unwrap() http.ResponseWriter {
	return r.w
}

// Header returns the response header map.
func (r *ResponseRecorder) Header() http.Header {
	return r.w.Header()
}

// WriteHeader commits the HTTP status code if not already committed.
func (r *ResponseRecorder) WriteHeader(code int) {
	if r.committed {
		return
	}
	r.status = code
	r.committed = true
	r.w.WriteHeader(code)
}

// Write writes body bytes to the underlying ResponseWriter, committing 200 OK if WriteHeader was not called.
func (r *ResponseRecorder) Write(p []byte) (int, error) {
	if !r.committed {
		r.WriteHeader(http.StatusOK)
	}
	n, err := r.w.Write(p)
	r.written += int64(n)
	return n, err
}

// ReadFrom optimizes io.Copy / sendfile transfers when the underlying writer supports io.ReaderFrom.
func (r *ResponseRecorder) ReadFrom(src io.Reader) (int64, error) {
	if !r.committed {
		r.WriteHeader(http.StatusOK)
	}
	if rf, ok := r.w.(io.ReaderFrom); ok {
		n, err := rf.ReadFrom(src)
		r.written += n
		return n, err
	}
	n, err := io.Copy(r.w, src)
	r.written += n
	return n, err
}

// Flush flushes buffered data to the client if supported by the underlying writer.
func (r *ResponseRecorder) Flush() {
	if !r.committed {
		r.WriteHeader(http.StatusOK)
	}
	if fl, ok := r.w.(http.Flusher); ok {
		fl.Flush()
	} else {
		_ = http.NewResponseController(r.w).Flush()
	}
}

// FlushError flushes buffered data using http.ResponseController and returns any error.
func (r *ResponseRecorder) FlushError() error {
	if !r.committed {
		r.WriteHeader(http.StatusOK)
	}
	return http.NewResponseController(r.w).Flush()
}

// Hijack takes over the underlying network connection for HTTP/1.1 protocol upgrades,
// immediately releasing the Server's unary HTTP admission slot so upgraded protocols
// (such as WebSockets) account against their own connection budgets without starving HTTP.
func (r *ResponseRecorder) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	conn, rw, err := http.NewResponseController(r.w).Hijack()
	if err == nil {
		r.committed = true
		r.releaseSlot()
	}
	return conn, rw, err
}

// Push initiates an HTTP/2 server push if supported by the underlying ResponseWriter.
func (r *ResponseRecorder) Push(target string, opts *http.PushOptions) error {
	if p, ok := r.w.(http.Pusher); ok {
		return p.Push(target, opts)
	}
	return http.ErrNotSupported
}

// SetWriteDeadline sets the deadline for writing the response on the underlying connection.
func (r *ResponseRecorder) SetWriteDeadline(deadline time.Time) error {
	return http.NewResponseController(r.w).SetWriteDeadline(deadline)
}

// SetReadDeadline sets the deadline for reading the request on the underlying connection.
func (r *ResponseRecorder) SetReadDeadline(deadline time.Time) error {
	return http.NewResponseController(r.w).SetReadDeadline(deadline)
}

// EnableFullDuplex enables concurrent reading from the request body while writing the response.
func (r *ResponseRecorder) EnableFullDuplex() error {
	return http.NewResponseController(r.w).EnableFullDuplex()
}

// Committed reports whether headers or body bytes have been sent.
func (r *ResponseRecorder) Committed() bool {
	return r.committed
}

// Status returns the committed HTTP status code (or 200 if uncommitted).
func (r *ResponseRecorder) Status() int {
	return r.status
}

// BytesWritten returns the total number of response body bytes written.
func (r *ResponseRecorder) BytesWritten() int64 {
	return r.written
}

// AnnounceTrailers declares trailer keys in the Trailer header before headers are committed.
func AnnounceTrailers(w http.ResponseWriter, keys ...string) error {
	if IsCommitted(w) {
		return ErrResponseCommitted
	}
	for _, k := range keys {
		if trimmed := strings.TrimSpace(k); trimmed != "" {
			w.Header().Add("Trailer", http.CanonicalHeaderKey(trimmed))
		}
	}
	return nil
}

// SetTrailer sets a response trailer value after body bytes have been written.
func SetTrailer(w http.ResponseWriter, key, value string) {
	w.Header().Set(http.TrailerPrefix+http.CanonicalHeaderKey(key), SanitizeHeaderValue(value))
}

// SanitizeHeaderValue strips CR and LF characters to prevent HTTP response splitting / header injection.
func SanitizeHeaderValue(v string) string {
	if strings.IndexByte(v, '\r') < 0 && strings.IndexByte(v, '\n') < 0 {
		return v
	}
	var b strings.Builder
	b.Grow(len(v))
	for i := 0; i < len(v); i++ {
		if v[i] != '\r' && v[i] != '\n' {
			b.WriteByte(v[i])
		}
	}
	return b.String()
}

// AddVary appends one or more header names to the response Vary header without duplicating existing entries.
func AddVary(h http.Header, headers ...string) {
	existing := h.Values("Vary")
	for _, v := range existing {
		if strings.TrimSpace(v) == "*" {
			return
		}
	}
	seen := make(map[string]bool)
	var list []string
	for _, line := range existing {
		for _, part := range strings.Split(line, ",") {
			canon := http.CanonicalHeaderKey(strings.TrimSpace(part))
			if canon != "" && !seen[strings.ToLower(canon)] {
				seen[strings.ToLower(canon)] = true
				list = append(list, canon)
			}
		}
	}
	changed := false
	for _, hdr := range headers {
		canon := http.CanonicalHeaderKey(strings.TrimSpace(hdr))
		if canon != "" && !seen[strings.ToLower(canon)] {
			seen[strings.ToLower(canon)] = true
			list = append(list, canon)
			changed = true
		}
	}
	if changed {
		h.Set("Vary", strings.Join(list, ", "))
	}
}

// JSON serializes v into a pooled buffer BEFORE committing the HTTP status code.
// If json.Marshal fails, no headers or status code are written and the error is returned
// so the caller can send a clean 500 error response.
func JSON(w http.ResponseWriter, status int, v any) error {
	if IsCommitted(w) {
		return ErrResponseCommitted
	}
	buf := getResponseBuffer()
	defer putResponseBuffer(buf)

	enc := json.NewEncoder(buf)
	enc.SetEscapeHTML(true)
	if err := enc.Encode(v); err != nil {
		return err
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_, err := w.Write(buf.Bytes())
	return err
}

// JSONPretty serializes v with indentation before committing the HTTP status code.
func JSONPretty(w http.ResponseWriter, status int, v any, indent string) error {
	if IsCommitted(w) {
		return ErrResponseCommitted
	}
	if indent == "" {
		indent = "  "
	}
	data, err := json.MarshalIndent(v, "", indent)
	if err != nil {
		return err
	}
	data = append(data, '\n')
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_, err = w.Write(data)
	return err
}

// Text writes a UTF-8 plain-text response.
func Text(w http.ResponseWriter, status int, body string) error {
	if IsCommitted(w) {
		return ErrResponseCommitted
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(status)
	_, err := io.WriteString(w, body)
	return err
}

// HTML writes a pre-rendered HTML string with Content-Type text/html; charset=utf-8.
func HTML(w http.ResponseWriter, status int, htmlContent string) error {
	if IsCommitted(w) {
		return ErrResponseCommitted
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, err := io.WriteString(w, htmlContent)
	return err
}

// RenderTemplate executes a standard *html/template.Template into a pooled buffer first,
// committing the status code and Content-Type only if template execution succeeds without error.
func RenderTemplate(w http.ResponseWriter, status int, tmpl *template.Template, data any) error {
	if IsCommitted(w) {
		return ErrResponseCommitted
	}
	if tmpl == nil {
		return errors.New("rawhttp: template cannot be nil")
	}
	buf := getResponseBuffer()
	defer putResponseBuffer(buf)

	if err := tmpl.Execute(buf, data); err != nil {
		return err
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, err := w.Write(buf.Bytes())
	return err
}

// RenderView executes a named template through an application-supplied ViewRenderer into a buffer first,
// committing status and Content-Type only if rendering succeeds.
func RenderView(w http.ResponseWriter, status int, renderer ViewRenderer, name string, data any) error {
	if IsCommitted(w) {
		return ErrResponseCommitted
	}
	if renderer == nil {
		return errors.New("rawhttp: ViewRenderer cannot be nil")
	}
	buf := getResponseBuffer()
	defer putResponseBuffer(buf)

	if err := renderer.Render(buf, name, data); err != nil {
		return err
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, err := w.Write(buf.Bytes())
	return err
}

// Bytes writes a raw byte slice with the specified Content-Type.
func Bytes(w http.ResponseWriter, status int, contentType string, data []byte) error {
	if IsCommitted(w) {
		return ErrResponseCommitted
	}
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	w.Header().Set("Content-Type", SanitizeHeaderValue(contentType))
	w.WriteHeader(status)
	_, err := w.Write(data)
	return err
}

// NoContent writes a 204 No Content response.
func NoContent(w http.ResponseWriter) error {
	if IsCommitted(w) {
		return ErrResponseCommitted
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// Stream copies data from src to w in bounded chunks, flushing after each chunk, extending
// per-chunk write deadlines via http.ResponseController (so large downloads do not hit fixed
// whole-request write timeouts while stalled readers still time out), and checking r.Context()
// for cooperative cancellation.
func Stream(w http.ResponseWriter, r *http.Request, status int, contentType string, src io.Reader) (int64, error) {
	if IsCommitted(w) {
		return 0, ErrResponseCommitted
	}
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	w.Header().Set("Content-Type", SanitizeHeaderValue(contentType))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)

	var chunkWriteTimeout time.Duration
	if r != nil {
		if srv, ok := ServerFromContext(r.Context()); ok {
			if srv.cfg.ReleaseSlotOnStream {
				ReleaseUnarySlot(w)
			}
			chunkWriteTimeout = srv.cfg.StreamChunkWriteTimeout
			if chunkWriteTimeout <= 0 {
				chunkWriteTimeout = srv.cfg.WriteTimeout
			}
		}
	}

	rc := http.NewResponseController(w)
	buf := make([]byte, 32*1024)
	var total int64
	for {
		if r != nil {
			if err := r.Context().Err(); err != nil {
				return total, err
			}
		}
		n, rErr := src.Read(buf)
		if n > 0 {
			if chunkWriteTimeout > 0 {
				_ = rc.SetWriteDeadline(time.Now().Add(chunkWriteTimeout))
			}
			wn, wErr := w.Write(buf[:n])
			total += int64(wn)
			if wErr != nil {
				return total, wErr
			}
			_ = rc.Flush()
		}
		if rErr != nil {
			if errors.Is(rErr, io.EOF) {
				return total, nil
			}
			return total, rErr
		}
	}
}

// SafeRedirect validates location against open-redirect, CRLF injection, scheme-relative ("//evil.com"),
// and dangerous URI scheme ("javascript:", "data:", "vbscript:") attacks before redirecting.
// Relative paths ("/dashboard") are always permitted; absolute URLs are permitted only if their
// host matches one of allowedHosts (case-insensitive).
func SafeRedirect(w http.ResponseWriter, r *http.Request, location string, status int, allowedHosts ...string) error {
	if IsCommitted(w) {
		return ErrResponseCommitted
	}
	loc := strings.TrimSpace(location)
	if loc == "" || strings.ContainsAny(loc, "\r\n\x00\\") {
		return ErrUnsafeRedirect
	}
	if strings.HasPrefix(loc, "//") {
		return ErrUnsafeRedirect
	}
	parsed, err := url.Parse(loc)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrUnsafeRedirect, err)
	}
	if parsed.Scheme != "" || parsed.Host != "" {
		scheme := strings.ToLower(parsed.Scheme)
		if scheme != "http" && scheme != "https" {
			return ErrUnsafeRedirect
		}
		host := strings.ToLower(stripHostPort(parsed.Host))
		allowed := false
		for _, ah := range allowedHosts {
			if strings.EqualFold(stripHostPort(strings.TrimSpace(ah)), host) {
				allowed = true
				break
			}
		}
		if !allowed {
			return ErrUnsafeRedirect
		}
	} else if !strings.HasPrefix(loc, "/") {
		return ErrUnsafeRedirect
	}

	if status < 300 || status > 399 {
		status = http.StatusSeeOther
	}
	http.Redirect(w, r, loc, status)
	return nil
}

// CookiePolicy enforces secure defaults when setting HTTP cookies.
type CookiePolicy struct {
	RequireSecure      bool
	DefaultSameSite    http.SameSite
	EnforcePrefixRules bool
}

// SetCookieSafe validates and sets an HTTP cookie with secure defaults:
//   - Defaults Path to "/" if empty
//   - Defaults SameSite to SameSiteLaxMode if unset
//   - Automatically sets Secure=true when r is over TLS, when a trusted proxy indicates HTTPS,
//     when SameSite=SameSiteNoneMode, or when the cookie name uses __Host- or __Secure-
//   - Validates __Host- prefix rules (Secure=true, Path="/", Domain="")
func SetCookieSafe(w http.ResponseWriter, r *http.Request, ck *http.Cookie) error {
	if ck == nil || strings.TrimSpace(ck.Name) == "" {
		return errors.New("rawhttp: cookie name cannot be empty")
	}
	if strings.ContainsAny(ck.Name, "\r\n\x00 ;,=") || strings.ContainsAny(ck.Value, "\r\n\x00") {
		return errors.New("rawhttp: invalid characters in cookie name or value")
	}

	cp := *ck
	if cp.Path == "" {
		cp.Path = "/"
	}
	if cp.SameSite == http.SameSiteDefaultMode {
		cp.SameSite = http.SameSiteLaxMode
	}
	if isRequestSecure(r) || cp.SameSite == http.SameSiteNoneMode {
		cp.Secure = true
	}

	if strings.HasPrefix(cp.Name, "__Host-") {
		cp.Secure = true
		if cp.Path != "/" || cp.Domain != "" {
			return errors.New("rawhttp: __Host- cookie must have Path=\"/\" and empty Domain")
		}
	} else if strings.HasPrefix(cp.Name, "__Secure-") {
		cp.Secure = true
	}

	http.SetCookie(w, &cp)
	return nil
}

// ClearCookie expires and removes a named cookie on the client.
func ClearCookie(w http.ResponseWriter, r *http.Request, name, path string) error {
	if path == "" {
		path = "/"
	}
	return SetCookieSafe(w, r, &http.Cookie{
		Name:     name,
		Value:    "",
		Path:     path,
		MaxAge:   -1,
		Expires:  time.Unix(0, 0).UTC(),
		HttpOnly: true,
	})
}

func isRequestSecure(r *http.Request) bool {
	if r == nil {
		return false
	}
	if r.TLS != nil {
		return true
	}
	if id, ok := ClientIdentityFromContext(r.Context()); ok && id.Scheme == "https" {
		return true
	}
	return false
}

type acceptClause struct {
	mediaType string
	typ       string
	subtyp    string
	q         float64
	order     int
}

// NegotiateContentType selects the best matching media type from offered based on
// the request's RFC 9110 Accept header (respecting q= quality weights and wildcard specificity).
// Returns ("", false) if none of the offered types are acceptable.
func NegotiateContentType(r *http.Request, offered ...string) (string, bool) {
	if len(offered) == 0 {
		return "", false
	}
	if r == nil {
		return offered[0], true
	}
	acceptHdr := strings.TrimSpace(r.Header.Get("Accept"))
	if acceptHdr == "" || acceptHdr == "*/*" {
		return offered[0], true
	}

	clauses := parseAcceptHeader(acceptHdr)
	if len(clauses) == 0 {
		return "", false
	}

	bestType := ""
	bestQ := -1.0
	bestSpec := -1

	for _, off := range offered {
		offClean := strings.ToLower(strings.TrimSpace(strings.Split(off, ";")[0]))
		offType, offSub, ok := splitMediaType(offClean)
		if !ok {
			continue
		}
		matchedQ := -1.0
		matchedSpec := -1
		for _, c := range clauses {
			spec := matchMediaSpecificity(c.typ, c.subtyp, offType, offSub)
			if spec < 0 {
				continue
			}
			if spec > matchedSpec || (spec == matchedSpec && c.q > matchedQ) {
				matchedSpec = spec
				matchedQ = c.q
			}
		}
		if matchedQ > 0 {
			if matchedQ > bestQ || (matchedQ == bestQ && matchedSpec > bestSpec) {
				bestQ = matchedQ
				bestSpec = matchedSpec
				bestType = off
			}
		}
	}

	if bestType == "" {
		return "", false
	}
	return bestType, true
}

func parseAcceptHeader(hdr string) []acceptClause {
	parts := strings.Split(hdr, ",")
	clauses := make([]acceptClause, 0, len(parts))
	for i, part := range parts {
		segments := strings.Split(strings.TrimSpace(part), ";")
		mt := strings.ToLower(strings.TrimSpace(segments[0]))
		t, sub, ok := splitMediaType(mt)
		if !ok {
			continue
		}
		q := 1.0
		for _, param := range segments[1:] {
			kv := strings.SplitN(strings.TrimSpace(param), "=", 2)
			if len(kv) == 2 && strings.EqualFold(strings.TrimSpace(kv[0]), "q") {
				val, err := strconv.ParseFloat(strings.TrimSpace(kv[1]), 64)
				if err != nil || val < 0 || val > 1 {
					q = -1
				} else {
					q = val
				}
			}
		}
		if q >= 0 {
			clauses = append(clauses, acceptClause{
				mediaType: mt,
				typ:       t,
				subtyp:    sub,
				q:         q,
				order:     i,
			})
		}
	}
	sort.SliceStable(clauses, func(i, j int) bool {
		return clauses[i].q > clauses[j].q
	})
	return clauses
}

func splitMediaType(mt string) (string, string, bool) {
	slash := strings.IndexByte(mt, '/')
	if slash <= 0 || slash == len(mt)-1 {
		return "", "", false
	}
	return mt[:slash], mt[slash+1:], true
}

func matchMediaSpecificity(acceptType, acceptSub, offType, offSub string) int {
	if acceptType == "*" && acceptSub == "*" {
		return 1
	}
	if acceptType == offType && acceptSub == "*" {
		return 2
	}
	if acceptType == offType && acceptSub == offSub {
		return 3
	}
	return -1
}

// ComputeETag calculates a strong or weak quoted SHA-256 ETag for data.
func ComputeETag(data []byte, weak bool) string {
	sum := sha256.Sum256(data)
	tag := `"` + hex.EncodeToString(sum[:16]) + `"`
	if weak {
		return "W/" + tag
	}
	return tag
}

// SetCacheControl sets the Cache-Control header from one or more directives.
func SetCacheControl(w http.ResponseWriter, directives ...string) {
	var clean []string
	for _, d := range directives {
		if t := strings.TrimSpace(d); t != "" {
			clean = append(clean, SanitizeHeaderValue(t))
		}
	}
	if len(clean) > 0 {
		w.Header().Set("Cache-Control", strings.Join(clean, ", "))
	}
}

// SetNoStore sets strict non-caching headers suitable for sensitive or authenticated responses.
func SetNoStore(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate, private")
	w.Header().Set("Pragma", "no-cache")
}

// CheckConditional evaluates RFC 9110 conditional request headers (If-Match, If-Unmodified-Since,
// If-None-Match, If-Modified-Since) against etag and lastModified.
// If the condition terminates the request (304 Not Modified or 412 Precondition Failed),
// CheckConditional writes the status code and returns true.
func CheckConditional(w http.ResponseWriter, r *http.Request, etag string, lastModified time.Time) bool {
	if etag != "" {
		w.Header().Set("ETag", etag)
	}
	if !lastModified.IsZero() {
		w.Header().Set("Last-Modified", lastModified.UTC().Format(http.TimeFormat))
	}
	if r == nil {
		return false
	}

	// 1. If-Match
	if im := strings.TrimSpace(r.Header.Get("If-Match")); im != "" {
		if !etagStrongMatchList(im, etag) {
			w.WriteHeader(http.StatusPreconditionFailed)
			return true
		}
	} else if ius := strings.TrimSpace(r.Header.Get("If-Unmodified-Since")); ius != "" && !lastModified.IsZero() {
		if t, err := http.ParseTime(ius); err == nil {
			if lastModified.Truncate(time.Second).After(t.Truncate(time.Second)) {
				w.WriteHeader(http.StatusPreconditionFailed)
				return true
			}
		}
	}

	// 2. If-None-Match
	if inm := strings.TrimSpace(r.Header.Get("If-None-Match")); inm != "" {
		if etagWeakMatchList(inm, etag) {
			if r.Method == http.MethodGet || r.Method == http.MethodHead {
				w.WriteHeader(http.StatusNotModified)
				return true
			}
			w.WriteHeader(http.StatusPreconditionFailed)
			return true
		}
		return false
	}

	// 3. If-Modified-Since (only for GET/HEAD when If-None-Match is absent)
	if (r.Method == http.MethodGet || r.Method == http.MethodHead) && !lastModified.IsZero() {
		if ims := strings.TrimSpace(r.Header.Get("If-Modified-Since")); ims != "" {
			if t, err := http.ParseTime(ims); err == nil {
				if !lastModified.Truncate(time.Second).After(t.Truncate(time.Second)) {
					w.WriteHeader(http.StatusNotModified)
					return true
				}
			}
		}
	}
	return false
}

func etagWeakMatchList(headerList, currentETag string) bool {
	if currentETag == "" {
		return false
	}
	if strings.TrimSpace(headerList) == "*" {
		return true
	}
	normCurr := strings.TrimPrefix(strings.TrimSpace(currentETag), "W/")
	for _, item := range strings.Split(headerList, ",") {
		normCandidate := strings.TrimPrefix(strings.TrimSpace(item), "W/")
		if normCandidate != "" && normCandidate == normCurr {
			return true
		}
	}
	return false
}

func etagStrongMatchList(headerList, currentETag string) bool {
	if currentETag == "" || strings.HasPrefix(currentETag, "W/") {
		return false
	}
	if strings.TrimSpace(headerList) == "*" {
		return true
	}
	for _, item := range strings.Split(headerList, ",") {
		cand := strings.TrimSpace(item)
		if !strings.HasPrefix(cand, "W/") && cand == currentETag {
			return true
		}
	}
	return false
}

// ProblemDetails implements RFC 9457 Problem Details for HTTP APIs.
type ProblemDetails struct {
	Type      string              `json:"type"`
	Title     string              `json:"title"`
	Status    int                 `json:"status"`
	Detail    string              `json:"detail,omitempty"`
	Instance  string              `json:"instance,omitempty"`
	RequestID string              `json:"request_id,omitempty"`
	Code      string              `json:"code,omitempty"`
	Errors    map[string][]string `json:"errors,omitempty"`
}

func (p ProblemDetails) Error() string {
	if p.Detail != "" {
		return fmt.Sprintf("HTTP %d %s: %s", p.Status, p.Title, p.Detail)
	}
	return fmt.Sprintf("HTTP %d %s", p.Status, p.Title)
}

// WriteProblem writes an error response negotiated according to the request's Accept header
// (defaulting to RFC 9457 application/problem+json, or safe escaped HTML / plain text if requested).
// If the response has already been committed, WriteProblem returns ErrResponseCommitted without writing.
func WriteProblem(w http.ResponseWriter, r *http.Request, p ProblemDetails) error {
	if IsCommitted(w) {
		return ErrResponseCommitted
	}
	if p.Status == 0 {
		p.Status = http.StatusBadRequest
	}
	if p.Type == "" {
		p.Type = "about:blank"
	}
	if p.Title == "" {
		p.Title = http.StatusText(p.Status)
	}
	if r != nil {
		if p.Instance == "" && r.URL != nil {
			p.Instance = r.URL.Path
		}
		if p.RequestID == "" {
			p.RequestID = RequestIDFromContext(r.Context())
		}
	}

	if r != nil && strings.TrimSpace(r.Header.Get("Accept")) != "" {
		best, ok := NegotiateContentType(r, "application/problem+json", "application/json", "text/html", "text/plain")
		if ok {
			switch best {
			case "text/html":
				safeTitle := html.EscapeString(p.Title)
				safeDetail := html.EscapeString(p.Detail)
				body := fmt.Sprintf("<!doctype html><html lang=\"en\"><head><meta charset=\"utf-8\"><title>%d %s</title></head><body><h1>%d %s</h1><p>%s</p></body></html>",
					p.Status, safeTitle, p.Status, safeTitle, safeDetail)
				return HTML(w, p.Status, body)
			case "text/plain":
				msg := fmt.Sprintf("%d %s", p.Status, p.Title)
				if p.Detail != "" {
					msg += ": " + p.Detail
				}
				return Text(w, p.Status, msg+"\n")
			}
		}
	}

	buf := getResponseBuffer()
	defer putResponseBuffer(buf)

	enc := json.NewEncoder(buf)
	enc.SetEscapeHTML(true)
	if err := enc.Encode(p); err != nil {
		return err
	}
	w.Header().Set("Content-Type", "application/problem+json; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(p.Status)
	_, err := w.Write(buf.Bytes())
	return err
}

// WriteError maps structured errors (such as *JSONError, ProblemDetails, ErrBodyTooLarge,
// ErrUnauthenticated, ErrForbidden, ErrCSRFInvalid) into consistent ProblemDetails responses.
func WriteError(w http.ResponseWriter, r *http.Request, err error) error {
	if err == nil {
		return nil
	}
	var prob ProblemDetails
	if errors.As(err, &prob) {
		return WriteProblem(w, r, prob)
	}
	var jsonErr *JSONError
	if errors.As(err, &jsonErr) {
		var fieldErrs map[string][]string
		if jsonErr.Field != "" {
			fieldErrs = map[string][]string{jsonErr.Field: {jsonErr.Detail}}
		}
		return WriteProblem(w, r, ProblemDetails{
			Status: jsonErr.Status,
			Title:  http.StatusText(jsonErr.Status),
			Code:   string(jsonErr.Kind),
			Detail: jsonErr.Detail,
			Errors: fieldErrs,
		})
	}
	switch {
	case errors.Is(err, ErrBodyTooLarge):
		return WriteProblem(w, r, ProblemDetails{
			Status: http.StatusRequestEntityTooLarge,
			Title:  "Payload Too Large",
			Code:   "body_too_large",
			Detail: "The request payload exceeds the configured size limit.",
		})
	case errors.Is(err, ErrUnauthenticated):
		return WriteProblem(w, r, ProblemDetails{
			Status: http.StatusUnauthorized,
			Title:  "Unauthorized",
			Code:   "unauthenticated",
			Detail: "Authentication is required to access this resource.",
		})
	case errors.Is(err, ErrForbidden), errors.Is(err, ErrCSRFInvalid):
		return WriteProblem(w, r, ProblemDetails{
			Status: http.StatusForbidden,
			Title:  "Forbidden",
			Code:   "forbidden",
			Detail: "You do not have permission to perform this action.",
		})
	default:
		return WriteProblem(w, r, ProblemDetails{
			Status: http.StatusInternalServerError,
			Title:  "Internal Server Error",
			Code:   "internal_error",
			Detail: "An unexpected internal error occurred.",
		})
	}
}
