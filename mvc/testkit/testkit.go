// Package testkit provides MVC's backward-compatible HTTP, cookie, CSRF, form,
// and multipart test client composed directly from the standalone rawgo-test
// primitive (github.com/ericsonweah/rawgo/primitives/test).
package testkit

import (
	"net/http"
	"net/url"
	"testing"

	"github.com/ericsonweah/rawgo/mvc/internal/requesttest"
	"github.com/ericsonweah/rawgo/primitives/security"
	"github.com/ericsonweah/rawgo/primitives/test"
)

// AddCSRF prepares a manually constructed test request with a real signed CSRF
// cookie and submission token. The request still traverses the app's middleware.
func AddCSRF(t testing.TB, protector *security.CSRFProtector, request *http.Request) {
	t.Helper()
	requesttest.AddCSRF(t, protector, request)
}

// Client is a stateful test HTTP client that tracks cookies and extracts CSRF tokens
// across requests against an in-process http.Handler or loopback server, backed by
// github.com/ericsonweah/rawgo/primitives/test.HTTPClient.
type Client struct {
	inner *test.HTTPClient
}

// NewClient creates an in-process test Client bound to handler via rawgo-test.
func NewClient(t testing.TB, handler http.Handler, opts ...test.HTTPClientOption) *Client {
	t.Helper()
	return &Client{
		inner: test.NewHandlerClient(t, handler, opts...),
	}
}

// NewLoopbackClient creates a real TCP loopback test Client bound to handler via rawgo-test.
func NewLoopbackClient(t testing.TB, handler http.Handler, opts ...test.HTTPClientOption) *Client {
	t.Helper()
	return &Client{
		inner: test.NewLoopbackServerClient(t, handler, opts...),
	}
}

// Underlying returns the underlying *test.HTTPClient from github.com/ericsonweah/rawgo/primitives/test.
func (c *Client) Underlying() *test.HTTPClient {
	return c.inner
}

// Response wraps a recorded HTTP response for backward compatibility with existing MVC tests,
// while also embedding the rich *test.HTTPResponse.
type Response struct {
	Code    int
	Headers http.Header
	Body    string
	Raw     *test.HTTPResponse
}

func wrapResponse(res *test.HTTPResponse) Response {
	if res == nil {
		return Response{}
	}
	return Response{
		Code:    res.Code,
		Headers: res.Headers,
		Body:    res.Body,
		Raw:     res,
	}
}

// Do executes req against the handler, applying stored cookies and capturing new Set-Cookie headers.
func (c *Client) Do(req *http.Request) Response {
	return wrapResponse(c.inner.Do(req))
}

// LastCSRFToken returns the most recently observed CSRF token.
func (c *Client) LastCSRFToken() string {
	return c.inner.LastCSRFToken()
}

// ClearCookies clears all stored client cookies and the cached CSRF token.
func (c *Client) ClearCookies() {
	c.inner.ClearCookies()
}

// Get performs a GET request expecting HTML.
func (c *Client) Get(path string) Response {
	return wrapResponse(c.inner.Get(path))
}

// GetJSON performs a GET request expecting JSON.
func (c *Client) GetJSON(path string) Response {
	return wrapResponse(c.inner.GetJSON(path))
}

// PostJSON submits a JSON POST request.
func (c *Client) PostJSON(path string, payload any, includeCSRF bool) Response {
	return wrapResponse(c.inner.PostJSON(path, payload, includeCSRF))
}

// PostForm submits an application/x-www-form-urlencoded POST request. If includeCSRF
// is true and "_csrf" is not already set in form, the client's LastCSRFToken is included.
func (c *Client) PostForm(path string, form url.Values, includeCSRF bool) Response {
	return wrapResponse(c.inner.PostForm(path, form, includeCSRF))
}

// UploadMultipart submits a multipart/form-data POST request with a file field and form values.
func (c *Client) UploadMultipart(path, fieldName, fileName, contentType string, content []byte, fields map[string]string, includeCSRF bool) Response {
	return wrapResponse(c.inner.UploadMultipart(path, fieldName, fileName, contentType, content, fields, includeCSRF))
}
