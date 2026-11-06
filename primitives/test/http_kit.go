package test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	// DefaultMaxResponseBodyBytes bounds captured HTTP response bodies (4 MiB).
	DefaultMaxResponseBodyBytes = 4 * 1024 * 1024
)

var csrfHiddenInputRegexp = regexp.MustCompile(`name="_csrf"\s+value="([^"]+)"`)

// HTTPClientOption configures an HTTPClient.
type HTTPClientOption func(*HTTPClient)

// WithMaxResponseBodyBytes sets the maximum bytes read from a single HTTP response body.
func WithMaxResponseBodyBytes(maxBytes int64) HTTPClientOption {
	return func(c *HTTPClient) {
		if maxBytes > 0 {
			c.maxBodyBytes = maxBytes
		}
	}
}

// WithCSRFHeader sets the header name populated when CSRF tokens are sent on JSON/API requests.
func WithCSRFHeader(headerName string) HTTPClientOption {
	return func(c *HTTPClient) {
		if strings.TrimSpace(headerName) != "" {
			c.csrfHeader = headerName
		}
	}
}

// HTTPClient provides a concurrency-safe HTTP test client supporting both in-process
// http.Handler invocation (httptest.ResponseRecorder) and real loopback server execution
// (httptest.Server), with automatic cookie jar and CSRF token tracking.
type HTTPClient struct {
	tb           testing.TB
	handler      http.Handler
	server       *httptest.Server
	httpClient   *http.Client
	maxBodyBytes int64
	csrfHeader   string

	mu       sync.RWMutex
	cookies  map[string]*http.Cookie
	lastCSRF string
}

// NewHandlerClient creates an in-process HTTPClient that invokes handler directly via httptest.NewRecorder.
func NewHandlerClient(tb testing.TB, handler http.Handler, opts ...HTTPClientOption) *HTTPClient {
	tb.Helper()
	c := &HTTPClient{
		tb:           tb,
		handler:      handler,
		maxBodyBytes: DefaultMaxResponseBodyBytes,
		csrfHeader:   "X-CSRF-Token",
		cookies:      make(map[string]*http.Cookie),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(c)
		}
	}
	return c
}

// NewLoopbackServerClient starts a real loopback httptest.Server on 127.0.0.1:0,
// registers tb.Cleanup to close both server and client idle connections, and returns an HTTPClient.
func NewLoopbackServerClient(tb testing.TB, handler http.Handler, opts ...HTTPClientOption) *HTTPClient {
	tb.Helper()
	srv := httptest.NewServer(handler)
	tr := &http.Transport{
		Proxy:               nil,
		MaxIdleConnsPerHost: 4,
	}
	hc := &http.Client{
		Transport: tr,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			// Do not auto-follow redirects so tests can inspect 302/303 responses and Set-Cookie headers.
			return http.ErrUseLastResponse
		},
	}
	tb.Cleanup(func() {
		tr.CloseIdleConnections()
		srv.Close()
	})
	c := &HTTPClient{
		tb:           tb,
		handler:      handler,
		server:       srv,
		httpClient:   hc,
		maxBodyBytes: DefaultMaxResponseBodyBytes,
		csrfHeader:   "X-CSRF-Token",
		cookies:      make(map[string]*http.Cookie),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(c)
		}
	}
	return c
}

// IsLoopback returns true when the client executes requests over a real TCP loopback socket.
func (c *HTTPClient) IsLoopback() bool {
	return c.server != nil
}

// BaseURL returns the server base URL in loopback mode or "http://example.com" in in-process mode.
func (c *HTTPClient) BaseURL() string {
	if c.server != nil {
		return c.server.URL
	}
	return "http://example.com"
}

// LastCSRFToken returns the most recently extracted CSRF token.
func (c *HTTPClient) LastCSRFToken() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.lastCSRF
}

// ClearCookies resets all stored cookies and the cached CSRF token.
func (c *HTTPClient) ClearCookies() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cookies = make(map[string]*http.Cookie)
	c.lastCSRF = ""
}

// Cookies returns a snapshot of currently stored client cookies.
func (c *HTTPClient) Cookies() []*http.Cookie {
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := make([]*http.Cookie, 0, len(c.cookies))
	for _, ck := range c.cookies {
		cp := *ck
		out = append(out, &cp)
	}
	return out
}

// Do executes req against the configured in-process handler or loopback server,
// attaching stored cookies, reading up to MaxResponseBodyBytes, and updating cookies/CSRF state.
func (c *HTTPClient) Do(req *http.Request) *HTTPResponse {
	c.tb.Helper()
	c.mu.RLock()
	for _, ck := range c.cookies {
		req.AddCookie(ck)
	}
	c.mu.RUnlock()

	var (
		res    *http.Response
		err    error
		header http.Header
		code   int
	)

	if c.server != nil {
		targetURL := req.URL.String()
		if !strings.HasPrefix(targetURL, "http://") && !strings.HasPrefix(targetURL, "https://") {
			if !strings.HasPrefix(targetURL, "/") {
				targetURL = "/" + targetURL
			}
			targetURL = c.server.URL + targetURL
		} else if strings.HasPrefix(targetURL, "http://example.com") {
			targetURL = c.server.URL + strings.TrimPrefix(targetURL, "http://example.com")
		}
		outReq, reqErr := http.NewRequestWithContext(req.Context(), req.Method, targetURL, req.Body)
		if reqErr != nil {
			c.tb.Fatalf("HTTPClient.Do build loopback request: %v", reqErr)
		}
		outReq.Header = req.Header.Clone()
		res, err = c.httpClient.Do(outReq)
		if err != nil {
			return &HTTPResponse{
				tb:  c.tb,
				Err: err,
			}
		}
		defer res.Body.Close()
		code = res.StatusCode
		header = res.Header.Clone()
	} else {
		rec := httptest.NewRecorder()
		c.handler.ServeHTTP(rec, req)
		res = rec.Result()
		defer res.Body.Close()
		code = rec.Code
		header = rec.Header().Clone()
	}

	limitReader := io.LimitReader(res.Body, c.maxBodyBytes+1)
	bodyBytes, readErr := io.ReadAll(limitReader)
	truncated := false
	if int64(len(bodyBytes)) > c.maxBodyBytes {
		bodyBytes = bodyBytes[:c.maxBodyBytes]
		truncated = true
	}
	bodyStr := string(bodyBytes)

	c.mu.Lock()
	for _, ck := range res.Cookies() {
		if ck.MaxAge < 0 || ck.Value == "" {
			delete(c.cookies, ck.Name)
		} else {
			c.cookies[ck.Name] = ck
		}
	}
	if m := csrfHiddenInputRegexp.FindStringSubmatch(bodyStr); len(m) == 2 {
		c.lastCSRF = m[1]
	} else if ck, ok := c.cookies["rawgo_csrf"]; ok {
		c.lastCSRF = ck.Value
	} else if hdrTok := header.Get("X-CSRF-Token"); hdrTok != "" {
		c.lastCSRF = hdrTok
	}
	c.mu.Unlock()

	return &HTTPResponse{
		tb:        c.tb,
		Code:      code,
		Headers:   header,
		Cookies:   res.Cookies(),
		BodyBytes: bodyBytes,
		Body:      bodyStr,
		Truncated: truncated,
		Err:       readErr,
	}
}

// Get performs a GET request with tb.Context() and HTML Accept headers.
func (c *HTTPClient) Get(path string) *HTTPResponse {
	c.tb.Helper()
	return c.Request(http.MethodGet, path).
		WithHeader("Accept", "text/html,application/xhtml+xml,application/json;q=0.9").
		Send()
}

// GetJSON performs a GET request with Accept: application/json.
func (c *HTTPClient) GetJSON(path string) *HTTPResponse {
	c.tb.Helper()
	return c.Request(http.MethodGet, path).
		WithHeader("Accept", "application/json").
		Send()
}

// PostJSON encodes payload as JSON and sends a POST request, optionally attaching the last CSRF token.
func (c *HTTPClient) PostJSON(path string, payload any, includeCSRF bool) *HTTPResponse {
	c.tb.Helper()
	req := c.Request(http.MethodPost, path).WithJSON(payload)
	if includeCSRF {
		req.WithCSRF()
	}
	return req.Send()
}

// PostForm submits an application/x-www-form-urlencoded POST request.
func (c *HTTPClient) PostForm(path string, form url.Values, includeCSRF bool) *HTTPResponse {
	c.tb.Helper()
	return c.Request(http.MethodPost, path).WithForm(form, includeCSRF).Send()
}

// UploadMultipart submits a multipart/form-data POST request with a single file and fields.
func (c *HTTPClient) UploadMultipart(path, fieldName, fileName, contentType string, content []byte, fields map[string]string, includeCSRF bool) *HTTPResponse {
	c.tb.Helper()
	return c.Request(http.MethodPost, path).
		WithMultipartFile(fieldName, fileName, contentType, content, fields, includeCSRF).
		Send()
}

// RequestBuilder constructs an HTTP request bound to HTTPClient.
type RequestBuilder struct {
	client  *HTTPClient
	ctx     context.Context
	method  string
	path    string
	query   url.Values
	headers http.Header
	cookies []*http.Cookie
	body    []byte
	err     error
}

// Request starts building a request for method and path, defaulting to tb.Context().
func (c *HTTPClient) Request(method, path string) *RequestBuilder {
	return &RequestBuilder{
		client:  c,
		ctx:     c.tb.Context(),
		method:  method,
		path:    path,
		query:   make(url.Values),
		headers: make(http.Header),
	}
}

// WithContext overrides the request context.
func (rb *RequestBuilder) WithContext(ctx context.Context) *RequestBuilder {
	if ctx != nil {
		rb.ctx = ctx
	}
	return rb
}

// WithHeader sets a request header.
func (rb *RequestBuilder) WithHeader(key, value string) *RequestBuilder {
	rb.headers.Set(key, value)
	return rb
}

// WithQuery adds a URL query parameter.
func (rb *RequestBuilder) WithQuery(key, value string) *RequestBuilder {
	rb.query.Add(key, value)
	return rb
}

// WithCookie attaches an explicit cookie to this request.
func (rb *RequestBuilder) WithCookie(ck *http.Cookie) *RequestBuilder {
	if ck != nil {
		rb.cookies = append(rb.cookies, ck)
	}
	return rb
}

// WithCSRF attaches the client's LastCSRFToken in the configured CSRF header and Sec-Fetch-Site: same-origin.
func (rb *RequestBuilder) WithCSRF() *RequestBuilder {
	if tok := rb.client.LastCSRFToken(); tok != "" {
		rb.headers.Set(rb.client.csrfHeader, tok)
	}
	rb.headers.Set("Sec-Fetch-Site", "same-origin")
	return rb
}

// WithBody sets the raw request body bytes.
func (rb *RequestBuilder) WithBody(body []byte, contentType string) *RequestBuilder {
	rb.body = body
	if contentType != "" {
		rb.headers.Set("Content-Type", contentType)
	}
	return rb
}

// WithJSON marshals v as JSON and sets Content-Type and Accept to application/json.
func (rb *RequestBuilder) WithJSON(v any) *RequestBuilder {
	raw, err := json.Marshal(v)
	if err != nil {
		rb.err = err
		return rb
	}
	rb.body = raw
	rb.headers.Set("Content-Type", "application/json; charset=utf-8")
	if rb.headers.Get("Accept") == "" {
		rb.headers.Set("Accept", "application/json")
	}
	return rb
}

// WithForm encodes form as application/x-www-form-urlencoded.
func (rb *RequestBuilder) WithForm(form url.Values, includeCSRF bool) *RequestBuilder {
	cloned := make(url.Values, len(form)+1)
	for k, vals := range form {
		cloned[k] = append([]string(nil), vals...)
	}
	if includeCSRF && cloned.Get("_csrf") == "" {
		if tok := rb.client.LastCSRFToken(); tok != "" {
			cloned.Set("_csrf", tok)
		}
	}
	rb.body = []byte(cloned.Encode())
	rb.headers.Set("Content-Type", "application/x-www-form-urlencoded")
	rb.headers.Set("Sec-Fetch-Site", "same-origin")
	return rb
}

// WithMultipartFile encodes a multipart/form-data body.
func (rb *RequestBuilder) WithMultipartFile(fieldName, fileName, contentType string, content []byte, fields map[string]string, includeCSRF bool) *RequestBuilder {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	if includeCSRF {
		if tok := rb.client.LastCSRFToken(); tok != "" {
			_ = mw.WriteField("_csrf", tok)
		}
	}
	for k, v := range fields {
		_ = mw.WriteField(k, v)
	}
	h := make(textproto.MIMEHeader)
	h.Set("Content-Disposition", `form-data; name="`+fieldName+`"; filename="`+fileName+`"`)
	if contentType != "" {
		h.Set("Content-Type", contentType)
	}
	part, err := mw.CreatePart(h)
	if err != nil {
		rb.err = err
		return rb
	}
	_, _ = part.Write(content)
	_ = mw.Close()
	rb.body = buf.Bytes()
	rb.headers.Set("Content-Type", mw.FormDataContentType())
	rb.headers.Set("Sec-Fetch-Site", "same-origin")
	return rb
}

// Send executes the built request and returns the captured HTTPResponse.
func (rb *RequestBuilder) Send() *HTTPResponse {
	rb.client.tb.Helper()
	if rb.err != nil {
		reportFailure(rb.client.tb, false, fmt.Sprintf("[HTTPRequest] build error: %v", rb.err))
		return &HTTPResponse{tb: rb.client.tb, Err: rb.err}
	}
	target := rb.path
	if !strings.HasPrefix(target, "/") && !strings.HasPrefix(target, "http://") && !strings.HasPrefix(target, "https://") {
		target = "/" + target
	}
	if len(rb.query) > 0 {
		sep := "?"
		if strings.Contains(target, "?") {
			sep = "&"
		}
		target += sep + rb.query.Encode()
	}
	var bodyReader io.Reader
	if rb.body != nil {
		bodyReader = bytes.NewReader(rb.body)
	}
	req := httptest.NewRequest(rb.method, target, bodyReader)
	if rb.ctx != nil {
		req = req.WithContext(rb.ctx)
	}
	for k, vals := range rb.headers {
		for _, v := range vals {
			req.Header.Add(k, v)
		}
	}
	for _, ck := range rb.cookies {
		req.AddCookie(ck)
	}
	return rb.client.Do(req)
}

// HTTPResponse represents a captured HTTP response with fluent assertion methods.
type HTTPResponse struct {
	tb        testing.TB
	Code      int
	Headers   http.Header
	Cookies   []*http.Cookie
	BodyBytes []byte
	Body      string
	Truncated bool
	Err       error
}

// AssertStatus checks that r.Err == nil and r.Code == wantCode.
func (r *HTTPResponse) AssertStatus(wantCode int) bool {
	r.tb.Helper()
	if r.Err != nil {
		reportFailure(r.tb, false, fmt.Sprintf("[AssertStatus] request failed with error: %v", r.Err))
		return false
	}
	if r.Code == wantCode {
		return true
	}
	reportFailure(r.tb, false, fmt.Sprintf("[AssertStatus] expected HTTP %d, got %d (body: %s)", wantCode, r.Code, truncateString(r.Body, 512)))
	return false
}

// RequireStatus checks HTTP status code and stops the current test on mismatch.
func (r *HTTPResponse) RequireStatus(wantCode int) *HTTPResponse {
	r.tb.Helper()
	if !r.AssertStatus(wantCode) {
		failNowSafe(r.tb)
	}
	return r
}

// AssertHeader checks that response header key equals wantVal.
func (r *HTTPResponse) AssertHeader(key, wantVal string) bool {
	r.tb.Helper()
	got := r.Headers.Get(key)
	if got == wantVal {
		return true
	}
	reportFailure(r.tb, false, fmt.Sprintf("[AssertHeader] header %q: got %q, want %q", key, got, wantVal))
	return false
}

// AssertHeaderContains checks that response header key contains substr.
func (r *HTTPResponse) AssertHeaderContains(key, substr string) bool {
	r.tb.Helper()
	got := r.Headers.Get(key)
	if strings.Contains(got, substr) {
		return true
	}
	reportFailure(r.tb, false, fmt.Sprintf("[AssertHeaderContains] header %q (%q) does not contain %q", key, got, substr))
	return false
}

// AssertCookie checks that the response Set-Cookie list includes a cookie with name and wantValue.
func (r *HTTPResponse) AssertCookie(name, wantValue string) bool {
	r.tb.Helper()
	for _, ck := range r.Cookies {
		if ck.Name == name && ck.Value == wantValue {
			return true
		}
	}
	reportFailure(r.tb, false, fmt.Sprintf("[AssertCookie] expected cookie %s=%q in response Set-Cookie", name, wantValue))
	return false
}

// AssertBodyContains checks that r.Body contains substr.
func (r *HTTPResponse) AssertBodyContains(substr string) bool {
	r.tb.Helper()
	return ContainsSubstring(r.tb, r.Body, substr)
}

// DecodeJSON unmarshals the response JSON body into target.
func (r *HTTPResponse) DecodeJSON(target any) error {
	if r.Err != nil {
		return r.Err
	}
	return json.Unmarshal(r.BodyBytes, target)
}

// AssertJSONPath inspects a dot-separated path (e.g. "data.items.0.name") in the JSON body.
func (r *HTTPResponse) AssertJSONPath(dotPath string, want any) bool {
	r.tb.Helper()
	var root any
	if err := json.Unmarshal(r.BodyBytes, &root); err != nil {
		reportFailure(r.tb, false, fmt.Sprintf("[AssertJSONPath] invalid JSON body: %v", err))
		return false
	}
	got, ok := lookupJSONDotPath(root, dotPath)
	if !ok {
		reportFailure(r.tb, false, fmt.Sprintf("[AssertJSONPath] path %q not found in JSON %s", dotPath, truncateString(r.Body, 512)))
		return false
	}
	// Normalize want through JSON round-trip so int vs float64 comparisons work naturally.
	wantBytes, _ := json.Marshal(want)
	var normWant any
	_ = json.Unmarshal(wantBytes, &normWant)
	return DeepEqual(r.tb, got, normWant)
}

func lookupJSONDotPath(cur any, dotPath string) (any, bool) {
	if dotPath == "" || dotPath == "$" {
		return cur, true
	}
	parts := strings.Split(strings.TrimPrefix(dotPath, "$."), ".")
	for _, part := range parts {
		switch node := cur.(type) {
		case map[string]any:
			next, exists := node[part]
			if !exists {
				return nil, false
			}
			cur = next
		case []any:
			idx, err := strconv.Atoi(part)
			if err != nil || idx < 0 || idx >= len(node) {
				return nil, false
			}
			cur = node[idx]
		default:
			return nil, false
		}
	}
	return cur, true
}

// ExternalServiceSpec defines an explicit opt-in gate for integration tests requiring an external service.
type ExternalServiceSpec struct {
	Name        string
	EnvVar      string
	TCPAddr     string
	DialTimeout time.Duration
}

// RequireExternalService checks whether an external operational dependency is configured and reachable.
// By default, if EnvVar is unset or TCPAddr is unreachable, the test is skipped cleanly with a
// diagnostic message unless RAWGO_REQUIRE_EXTERNAL_SERVICES=1 is set, in which case it fails.
func RequireExternalService(tb testing.TB, spec ExternalServiceSpec) string {
	tb.Helper()
	strict := os.Getenv("RAWGO_REQUIRE_EXTERNAL_SERVICES") == "1"
	val := ""
	if spec.EnvVar != "" {
		val = strings.TrimSpace(os.Getenv(spec.EnvVar))
		if val == "" {
			if strict {
				tb.Fatalf("external service %q required (%s is unset and RAWGO_REQUIRE_EXTERNAL_SERVICES=1)", spec.Name, spec.EnvVar)
			}
			tb.Skipf("skipping %s integration test: set %s to enable", spec.Name, spec.EnvVar)
		}
	}
	addr := spec.TCPAddr
	if addr == "" && strings.Contains(val, ":") && !strings.Contains(val, "://") {
		addr = val
	}
	if addr != "" {
		timeout := spec.DialTimeout
		if timeout <= 0 {
			timeout = 500 * time.Millisecond
		}
		conn, err := net.DialTimeout("tcp", addr, timeout)
		if err != nil {
			if strict {
				tb.Fatalf("external service %q unreachable at %s: %v", spec.Name, addr, err)
			}
			tb.Skipf("skipping %s integration test: %s unreachable (%v)", spec.Name, addr, err)
		}
		_ = conn.Close()
	}
	return val
}
