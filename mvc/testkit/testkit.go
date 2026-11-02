// Package testkit provides a zero-dependency native HTTP, cookie, CSRF, form,
// and SSE test client for verifying RawGo applications.
package testkit

import (
	"bytes"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"net/url"
	"regexp"
	"strings"
	"testing"
)

// Client is a stateful test HTTP client that tracks cookies and extracts CSRF tokens
// across requests against an in-process http.Handler.
type Client struct {
	t       testing.TB
	handler http.Handler
	cookies map[string]*http.Cookie
	lastCSRF string
}

// NewClient creates a test Client bound to handler.
func NewClient(t testing.TB, handler http.Handler) *Client {
	return &Client{
		t:       t,
		handler: handler,
		cookies: make(map[string]*http.Cookie),
	}
}

// Response wraps an recorded HTTP response with convenience assertion helpers.
type Response struct {
	Code    int
	Headers http.Header
	Body    string
}

var csrfInputRegex = regexp.MustCompile(`name="_csrf"\s+value="([^"]+)"`)

// Do executes req against the handler, applying stored cookies and capturing new Set-Cookie headers.
func (c *Client) Do(req *http.Request) Response {
	c.t.Helper()
	for _, ck := range c.cookies {
		req.AddCookie(ck)
	}
	rec := httptest.NewRecorder()
	c.handler.ServeHTTP(rec, req)
	res := rec.Result()
	defer res.Body.Close()

	for _, ck := range res.Cookies() {
		if ck.MaxAge < 0 || ck.Value == "" {
			delete(c.cookies, ck.Name)
		} else {
			c.cookies[ck.Name] = ck
		}
	}
	bodyBytes, _ := io.ReadAll(res.Body)
	bodyStr := string(bodyBytes)
	if m := csrfInputRegex.FindStringSubmatch(bodyStr); len(m) == 2 {
		c.lastCSRF = m[1]
	} else if ck, ok := c.cookies["rawgo_csrf"]; ok {
		c.lastCSRF = ck.Value
	}

	return Response{
		Code:    rec.Code,
		Headers: rec.Header(),
		Body:    bodyStr,
	}
}

// LastCSRFToken returns the most recently observed CSRF token.
func (c *Client) LastCSRFToken() string {
	return c.lastCSRF
}

// ClearCookies clears all stored client cookies.
func (c *Client) ClearCookies() {
	c.cookies = make(map[string]*http.Cookie)
	c.lastCSRF = ""
}

// Get performs a GET request expecting HTML.
func (c *Client) Get(path string) Response {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Header.Set("Accept", "text/html,application/xhtml+xml")
	return c.Do(req)
}

// PostForm submits an application/x-www-form-urlencoded POST request. If includeCSRF
// is true and "_csrf" is not already set in form, the client's LastCSRFToken is included.
func (c *Client) PostForm(path string, form url.Values, includeCSRF bool) Response {
	if form == nil {
		form = make(url.Values)
	}
	if includeCSRF && form.Get("_csrf") == "" && c.lastCSRF != "" {
		form.Set("_csrf", c.lastCSRF)
	}
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	return c.Do(req)
}

// UploadMultipart submits a multipart/form-data POST request with a file field and form values.
func (c *Client) UploadMultipart(path, fieldName, fileName, contentType string, content []byte, fields map[string]string, includeCSRF bool) Response {
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)

	if includeCSRF && c.lastCSRF != "" {
		_ = mw.WriteField("_csrf", c.lastCSRF)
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
		c.t.Fatalf("CreatePart: %v", err)
	}
	_, _ = part.Write(content)
	_ = mw.Close()

	req := httptest.NewRequest(http.MethodPost, path, &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	return c.Do(req)
}
