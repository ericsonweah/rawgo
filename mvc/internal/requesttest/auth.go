package requesttest

import (
	"context"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/security"
)

// SignBearer signs a genuine HMAC-SHA256 bearer token using the application's TokenSigner.
func SignBearer(t testing.TB, signer *security.TokenSigner, subject string) string {
	t.Helper()
	if signer == nil {
		t.Fatal("requesttest.SignBearer: nil TokenSigner")
	}
	if strings.TrimSpace(subject) == "" {
		subject = "mvc-test-operator"
	}
	tok, err := signer.Sign(subject, time.Hour, nil)
	if err != nil {
		t.Fatalf("TokenSigner.Sign(%q): %v", subject, err)
	}
	return tok
}

func hasNonCSRFCookie(r *http.Request) bool {
	if r == nil {
		return false
	}
	for _, c := range r.Cookies() {
		if c.Name != "" && c.Name != "rawgo_csrf" {
			return true
		}
	}
	return false
}

// AddBearer attaches a signed Authorization: Bearer token when the request does not
// already carry an Authorization header or ambient non-CSRF session cookie.
func AddBearer(t testing.TB, signer *security.TokenSigner, request *http.Request) {
	t.Helper()
	if request == nil || signer == nil {
		return
	}
	if request.Header.Get("Authorization") != "" || hasNonCSRFCookie(request) {
		return
	}
	request.Header.Set("Authorization", "Bearer "+SignBearer(t, signer, "mvc-test-operator"))
}

// ServeBearer attaches a signed Authorization: Bearer token (when absent) and dispatches to handler.
func ServeBearer(t testing.TB, signer *security.TokenSigner, handler http.Handler, w http.ResponseWriter, request *http.Request) {
	t.Helper()
	AddBearer(t, signer, request)
	handler.ServeHTTP(w, request)
}

// BearerHandler wraps handler so unauthenticated test requests carry a signed Bearer token.
func BearerHandler(t testing.TB, signer *security.TokenSigner, handler http.Handler) http.Handler {
	t.Helper()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ServeBearer(t, signer, handler, w, r)
	})
}

// GrantOperatorAdmin configures setResolver so "mvc-test-operator" resolves as a system
// administrator while leaving all other user IDs untouched.
func GrantOperatorAdmin[F ~func(context.Context, string) (*security.Principal, error)](setResolver func(F)) {
	if setResolver == nil {
		return
	}
	setResolver(func(_ context.Context, userID string) (*security.Principal, error) {
		if userID == "mvc-test-operator" {
			return &security.Principal{ID: userID, Roles: []string{"admin"}}, nil
		}
		return nil, nil
	})
}

type loopbackBearerTransport struct {
	base   http.RoundTripper
	defTok string
	byHost map[string]string
}

func (tr *loopbackBearerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	base := tr.base
	if base == nil {
		base = http.DefaultTransport
	}
	if req == nil || req.URL == nil || req.Header.Get("Authorization") != "" || hasNonCSRFCookie(req) {
		return base.RoundTrip(req)
	}
	host := req.URL.Hostname()
	if host != "127.0.0.1" && host != "localhost" && host != "::1" {
		return base.RoundTrip(req)
	}
	tok := tr.defTok
	if tr.byHost != nil {
		if hTok, ok := tr.byHost[req.URL.Host]; ok && hTok != "" {
			tok = hTok
		} else if h, p, err := net.SplitHostPort(req.URL.Host); err == nil {
			if hTok, ok := tr.byHost[net.JoinHostPort(h, p)]; ok && hTok != "" {
				tok = hTok
			}
		}
	}
	if tok == "" {
		return base.RoundTrip(req)
	}
	clone := req.Clone(req.Context())
	clone.Header.Set("Authorization", "Bearer "+tok)
	return base.RoundTrip(clone)
}

// InstallLoopbackBearer configures http.DefaultTransport for the duration of t to attach
// a genuine signed Bearer token to unauthenticated loopback HTTP client calls.
func InstallLoopbackBearer(t testing.TB, signer *security.TokenSigner) {
	t.Helper()
	tok := SignBearer(t, signer, "mvc-test-operator")
	prev := http.DefaultTransport
	http.DefaultTransport = &loopbackBearerTransport{
		base:   prev,
		defTok: tok,
	}
	t.Cleanup(func() {
		http.DefaultTransport = prev
	})
}

// InstallHostBearers configures http.DefaultTransport for the duration of t to attach
// host-specific genuine signed Bearer tokens to unauthenticated loopback HTTP client calls.
func InstallHostBearers(t testing.TB, hostSigners map[string]*security.TokenSigner) {
	t.Helper()
	byHost := make(map[string]string, len(hostSigners))
	var fallback string
	for host, signer := range hostSigners {
		if signer == nil {
			continue
		}
		tok := SignBearer(t, signer, "mvc-test-operator")
		byHost[host] = tok
		if fallback == "" {
			fallback = tok
		}
	}
	prev := http.DefaultTransport
	http.DefaultTransport = &loopbackBearerTransport{
		base:   prev,
		defTok: fallback,
		byHost: byHost,
	}
	t.Cleanup(func() {
		http.DefaultTransport = prev
	})
}

// WrapClient wraps an existing *http.Client (such as httptest.Server.Client()) so unauthenticated
// loopback requests carry a signed Authorization: Bearer token.
func WrapClient(t testing.TB, signer *security.TokenSigner, client *http.Client) *http.Client {
	t.Helper()
	if client == nil {
		client = &http.Client{}
	}
	tok := SignBearer(t, signer, "mvc-test-operator")
	clone := *client
	clone.Transport = &loopbackBearerTransport{
		base:   client.Transport,
		defTok: tok,
	}
	return &clone
}
