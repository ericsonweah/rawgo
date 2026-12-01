package rawhttp

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"fmt"
	"html/template"
	"io"
	"math/big"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"
)

func TestServerConfigValidationAndProtocols(t *testing.T) {
	cfg := DefaultServerConfig()
	if err := cfg.Validate(); err != nil {
		t.Fatalf("expected valid default config, got %v", err)
	}

	bad := DefaultServerConfig()
	bad.ReadTimeout = -1 * time.Second
	if err := bad.Validate(); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("expected ErrInvalidConfig for negative ReadTimeout, got %v", err)
	}

	badProto := DefaultServerConfig()
	badProto.Protocols = ProtocolConfig{}
	if err := badProto.Validate(); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("expected ErrInvalidConfig when all protocols disabled, got %v", err)
	}

	badQueue := DefaultServerConfig()
	badQueue.MaxConcurrentRequests = 0
	badQueue.MaxQueuedRequests = 5
	if err := badQueue.Validate(); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("expected ErrInvalidConfig when MaxQueuedRequests > 0 and MaxConcurrentRequests == 0, got %v", err)
	}

	matrix := ProtocolSupportMatrix()
	if len(matrix) < 5 {
		t.Fatalf("expected comprehensive protocol support matrix, got %d entries", len(matrix))
	}
	foundH3 := false
	for _, m := range matrix {
		if strings.Contains(m.Protocol, "HTTP/3") {
			foundH3 = true
			if m.Supported {
				t.Fatalf("HTTP/3 must not be claimed as supported without stdlib implementation")
			}
		}
	}
	if !foundH3 {
		t.Fatalf("expected explicit HTTP/3 entry in protocol support matrix")
	}
}

func TestServerLifecycleGracefulDrainAndTimeout(t *testing.T) {
	srv, err := New(
		WithAddr("127.0.0.1:0"),
		WithTimeouts(2*time.Second, 5*time.Second, 5*time.Second, 10*time.Second, 200*time.Millisecond),
	)
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}

	srv.Router().Get("/fast", func(w http.ResponseWriter, _ *http.Request) {
		_ = JSON(w, http.StatusOK, map[string]string{"ok": "true"})
	})

	startedSlow := make(chan struct{})
	releaseSlow := make(chan struct{})
	srv.Router().Get("/slow", func(w http.ResponseWriter, _ *http.Request) {
		close(startedSlow)
		<-releaseSlow
		_ = Text(w, http.StatusOK, "done")
	})

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen failed: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	serveErrCh := make(chan error, 1)
	go func() {
		serveErrCh <- srv.Serve(ctx, ln)
	}()

	baseURL := "http://" + ln.Addr().String()
	resp, err := http.Get(baseURL + "/fast")
	if err != nil {
		t.Fatalf("GET /fast failed: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d", resp.StatusCode)
	}

	// Trigger a request that exceeds ShutdownTimeout to verify ErrShutdownTimeout behavior.
	go func() {
		_, _ = http.Get(baseURL + "/slow")
	}()
	<-startedSlow

	shutCtx, shutCancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
	defer shutCancel()
	err = srv.Shutdown(shutCtx)
	close(releaseSlow)
	if !errors.Is(err, ErrShutdownTimeout) {
		t.Fatalf("expected ErrShutdownTimeout when slow handler blocks past deadline, got %v", err)
	}
}

func generateTestCert(t *testing.T, commonName string) ([]byte, []byte) {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(time.Now().UnixNano()),
		Subject:               pkix.Name{CommonName: commonName},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
		IPAddresses:           []net.IP{net.ParseIP("127.0.0.1")},
		DNSNames:              []string{"localhost", commonName},
		IsCA:                  true,
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		t.Fatalf("CreateCertificate: %v", err)
	}
	certPEM := pemEncode("CERTIFICATE", der)
	keyDER, err := x509.MarshalECPrivateKey(priv)
	if err != nil {
		t.Fatalf("MarshalECPrivateKey: %v", err)
	}
	keyPEM := pemEncode("EC PRIVATE KEY", keyDER)
	return certPEM, keyPEM
}

func pemEncode(typ string, der []byte) []byte {
	var b bytes.Buffer
	b.WriteString("-----BEGIN " + typ + "-----\n")
	b64 := make([]byte, (len(der)+2)/3*4)
	// Standard base64 encoding via stdlib:
	const std = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/"
	di, si := 0, 0
	n := (len(der) / 3) * 3
	for si < n {
		val := uint(der[si+0])<<16 | uint(der[si+1])<<8 | uint(der[si+2])
		b64[di+0] = std[val>>18&0x3F]
		b64[di+1] = std[val>>12&0x3F]
		b64[di+2] = std[val>>6&0x3F]
		b64[di+3] = std[val&0x3F]
		si += 3
		di += 4
	}
	rem := len(der) - si
	if rem == 1 {
		val := uint(der[si+0]) << 16
		b64[di+0] = std[val>>18&0x3F]
		b64[di+1] = std[val>>12&0x3F]
		b64[di+2] = '='
		b64[di+3] = '='
	} else if rem == 2 {
		val := uint(der[si+0])<<16 | uint(der[si+1])<<8
		b64[di+0] = std[val>>18&0x3F]
		b64[di+1] = std[val>>12&0x3F]
		b64[di+2] = std[val>>6&0x3F]
		b64[di+3] = '='
	}
	for i := 0; i < len(b64); i += 64 {
		end := i + 64
		if end > len(b64) {
			end = len(b64)
		}
		b.Write(b64[i:end])
		b.WriteByte('\n')
	}
	b.WriteString("-----END " + typ + "-----\n")
	return b.Bytes()
}

func TestTLSAndDynamicCertReloaderAndHTTP2(t *testing.T) {
	tmpDir := t.TempDir()
	certFile := filepath.Join(tmpDir, "server.crt")
	keyFile := filepath.Join(tmpDir, "server.key")

	cert1, key1 := generateTestCert(t, "v1.local")
	if err := os.WriteFile(certFile, cert1, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyFile, key1, 0o600); err != nil {
		t.Fatal(err)
	}

	reloader, err := NewDynamicCertReloader(certFile, keyFile)
	if err != nil {
		t.Fatalf("NewDynamicCertReloader: %v", err)
	}
	if reloader.ReloadCount() != 1 {
		t.Fatalf("expected initial reload count 1, got %d", reloader.ReloadCount())
	}

	srv, err := New(WithTLS(TLSConfig{
		GetCertificate: reloader.GetCertificate,
	}))
	if err != nil {
		t.Fatalf("New TLS server: %v", err)
	}
	srv.Router().Get("/proto", func(w http.ResponseWriter, r *http.Request) {
		_ = JSON(w, http.StatusOK, map[string]string{"proto": r.Proto})
	})

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		_ = srv.ServeTLS(ctx, ln, "", "")
	}()

	client := &http.Client{
		Transport: &http.Transport{
			ForceAttemptHTTP2: true,
			TLSClientConfig: &tls.Config{
				InsecureSkipVerify: true,
				NextProtos:         []string{"h2", "http/1.1"},
			},
		},
	}
	resp, err := client.Get("https://" + ln.Addr().String() + "/proto")
	if err != nil {
		t.Fatalf("HTTPS GET failed: %v", err)
	}
	defer resp.Body.Close()
	if resp.ProtoMajor != 2 {
		t.Fatalf("expected HTTP/2 over TLS, got %s", resp.Proto)
	}

	// Update certificate on disk with an advanced timestamp and verify hot reload.
	cert2, key2 := generateTestCert(t, "v2.local")
	future := time.Now().Add(2 * time.Minute)
	_ = os.WriteFile(certFile, cert2, 0o600)
	_ = os.WriteFile(keyFile, key2, 0o600)
	_ = os.Chtimes(certFile, future, future)
	_ = os.Chtimes(keyFile, future, future)

	if _, err := reloader.GetCertificate(nil); err != nil {
		t.Fatalf("GetCertificate after update: %v", err)
	}
	if reloader.ReloadCount() != 2 {
		t.Fatalf("expected reload count 2 after file change, got %d", reloader.ReloadCount())
	}
}

func TestRoutingPrecedenceBacktrackingHostAndURLGeneration(t *testing.T) {
	rt := NewRouter(RouterOptions{SlashPolicy: SlashRedirect})

	rt.Get("/items/special", func(w http.ResponseWriter, _ *http.Request) {
		_ = Text(w, http.StatusOK, "static-special")
	}).Name("items.special")

	rt.Get("/items/{id:[0-9]+}/detail", func(w http.ResponseWriter, r *http.Request) {
		id, _ := ParamInt(r, "id")
		_ = Text(w, http.StatusOK, fmt.Sprintf("numeric-detail-%d", id))
	}).Name("items.numeric.detail")

	// Backtracking test: "/items/42/summary" matches {id:[0-9]+} on segment 1, fails on "detail",
	// and must backtrack to unconstrained ":slug/summary"!
	rt.Get("/items/:slug/summary", func(w http.ResponseWriter, r *http.Request) {
		_ = Text(w, http.StatusOK, "slug-summary-"+Param(r, "slug"))
	}).Name("items.summary")

	rt.Get("/files/*filepath", func(w http.ResponseWriter, r *http.Request) {
		_ = Text(w, http.StatusOK, "file:"+Param(r, "filepath"))
	}).Name("files.catchall")

	tenantGroup := rt.Host("{tenant}.api.example.com").Group("/v1").NamePrefix("tenant.")
	tenantGroup.Get("/profile", func(w http.ResponseWriter, r *http.Request) {
		_ = Text(w, http.StatusOK, "tenant:"+Param(r, "tenant"))
	}).Name("profile")

	if err := rt.Validate(); err != nil {
		t.Fatalf("Validate failed: %v", err)
	}

	// Verify backtracking
	req := httptest.NewRequest(http.MethodGet, "/items/42/summary", nil)
	rec := httptest.NewRecorder()
	rt.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Body.String() != "slug-summary-42" {
		t.Fatalf("backtracking failed: status=%d body=%q", rec.Code, rec.Body.String())
	}

	// Verify subdomain extraction
	reqHost := httptest.NewRequest(http.MethodGet, "http://acme.api.example.com/v1/profile", nil)
	recHost := httptest.NewRecorder()
	rt.ServeHTTP(recHost, reqHost)
	if recHost.Code != http.StatusOK || recHost.Body.String() != "tenant:acme" {
		t.Fatalf("host routing failed: status=%d body=%q", recHost.Code, recHost.Body.String())
	}

	// Verify trailing slash redirect (SlashRedirect)
	reqSlash := httptest.NewRequest(http.MethodGet, "/items/special/?a=1", nil)
	recSlash := httptest.NewRecorder()
	rt.ServeHTTP(recSlash, reqSlash)
	if recSlash.Code != http.StatusMovedPermanently || recSlash.Header().Get("Location") != "/items/special?a=1" {
		t.Fatalf("expected 301 redirect to /items/special?a=1, got %d %q", recSlash.Code, recSlash.Header().Get("Location"))
	}

	// Verify 405 Method Not Allowed with Allow header (including HEAD and OPTIONS)
	req405 := httptest.NewRequest(http.MethodDelete, "/items/special", nil)
	rec405 := httptest.NewRecorder()
	rt.ServeHTTP(rec405, req405)
	if rec405.Code != http.StatusMethodNotAllowed || rec405.Header().Get("Allow") != "GET, HEAD, OPTIONS" {
		t.Fatalf("expected 405 with Allow: GET, HEAD, OPTIONS; got %d Allow=%q", rec405.Code, rec405.Header().Get("Allow"))
	}

	// Verify automatic HEAD fallback to GET
	reqHead := httptest.NewRequest(http.MethodHead, "/items/special", nil)
	recHead := httptest.NewRecorder()
	rt.ServeHTTP(recHead, reqHead)
	if recHead.Code != http.StatusOK {
		t.Fatalf("expected 200 on HEAD fallback, got %d", recHead.Code)
	}

	// Verify URL generation & constraint enforcement
	u, err := rt.URL("items.numeric.detail", "id", "99")
	if err != nil || u != "/items/99/detail" {
		t.Fatalf("unexpected URL result: %q, err=%v", u, err)
	}
	if _, err := rt.URL("items.numeric.detail", "id", "not-a-number"); !errors.Is(err, ErrParamType) {
		t.Fatalf("expected ErrParamType for invalid constraint in URL generation, got %v", err)
	}

	// Verify encoded slash (%2F) isolation and null byte (%00) rejection
	reqNull := httptest.NewRequest(http.MethodGet, "/items/%00bad/summary", nil)
	recNull := httptest.NewRecorder()
	rt.ServeHTTP(recNull, reqNull)
	if recNull.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for %%00 null byte, got %d", recNull.Code)
	}

	reqEncSlash := httptest.NewRequest(http.MethodGet, "/items/a%2Fb/summary", nil)
	recEncSlash := httptest.NewRecorder()
	rt.ServeHTTP(recEncSlash, reqEncSlash)
	if recEncSlash.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for encoded slash in path segment, got %d", recEncSlash.Code)
	}

	// Verify route conflict detection
	rtConflict := NewRouter()
	rtConflict.Get("/users/:id", func(http.ResponseWriter, *http.Request) {})
	rtConflict.Get("/users/{userID}", func(http.ResponseWriter, *http.Request) {})
	if err := rtConflict.Validate(); !errors.Is(err, ErrRouteConflict) {
		t.Fatalf("expected ErrRouteConflict for duplicate unconstrained param routes, got %v", err)
	}
}

type sampleCreateUserPayload struct {
	Email string `json:"email"`
	Age   int    `json:"age"`
}

func (p *sampleCreateUserPayload) Normalize() {
	p.Email = strings.ToLower(strings.TrimSpace(p.Email))
}

func (p *sampleCreateUserPayload) Validate() error {
	if !strings.Contains(p.Email, "@") {
		return errors.New("email must contain @")
	}
	if p.Age < 18 {
		return errors.New("age must be at least 18")
	}
	return nil
}

func TestRequestDecodingPrecedenceAndDecompression(t *testing.T) {
	// 1. Strict JSON decoding: normalize + validate success
	reqOK := httptest.NewRequest(http.MethodPost, "/users", strings.NewReader(`{"email":"  ALICE@Example.com ","age":25}`))
	reqOK.Header.Set("Content-Type", "application/json")
	recOK := httptest.NewRecorder()
	payload, err := DecodeJSON[sampleCreateUserPayload](recOK, reqOK, WithRequireContentType(true))
	if err != nil {
		t.Fatalf("DecodeJSON failed: %v", err)
	}
	if payload.Email != "alice@example.com" || payload.Age != 25 {
		t.Fatalf("unexpected decoded payload: %+v", payload)
	}

	// 2. Reject unknown fields
	reqUnknown := httptest.NewRequest(http.MethodPost, "/users", strings.NewReader(`{"email":"a@b.com","age":25,"is_admin":true}`))
	recUnknown := httptest.NewRecorder()
	_, err = DecodeJSON[sampleCreateUserPayload](recUnknown, reqUnknown)
	var jErr *JSONError
	if !errors.As(err, &jErr) || jErr.Kind != JSONErrUnknownField || jErr.Field != "is_admin" {
		t.Fatalf("expected unknown_field error on is_admin, got %v", err)
	}

	// 3. Reject trailing JSON values
	reqTrailing := httptest.NewRequest(http.MethodPost, "/users", strings.NewReader(`{"email":"a@b.com","age":25}{"extra":1}`))
	recTrailing := httptest.NewRecorder()
	_, err = DecodeJSON[sampleCreateUserPayload](recTrailing, reqTrailing)
	if !errors.As(err, &jErr) || jErr.Kind != JSONErrTrailingData {
		t.Fatalf("expected trailing_data error, got %v", err)
	}

	// 4. Reject oversized JSON before buffering
	reqLarge := httptest.NewRequest(http.MethodPost, "/users", strings.NewReader(`{"email":"`+strings.Repeat("a", 256)+`@b.com","age":25}`))
	recLarge := httptest.NewRecorder()
	_, err = DecodeJSON[sampleCreateUserPayload](recLarge, reqLarge, WithMaxJSONBytes(64))
	if !errors.As(err, &jErr) || jErr.Kind != JSONErrTooLarge || jErr.Status != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 body_too_large error, got %v", err)
	}

	// 5. Explicit input precedence LookupInput
	rt := NewRouter()
	rt.Get("/orgs/:id", func(w http.ResponseWriter, r *http.Request) {
		val, src, ok := LookupInput(r, "id", SourcePath, SourceQuery)
		if !ok || src != SourcePath || val != "path-org" {
			t.Fatalf("expected SourcePath precedence, got val=%q src=%v", val, src)
		}
		w.WriteHeader(http.StatusOK)
	})
	rt.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/orgs/path-org?id=query-org", nil))

	// 6. Zip-bomb protection in DecompressRequestMiddleware
	var gzBuf bytes.Buffer
	gzW := gzip.NewWriter(&gzBuf)
	_, _ = gzW.Write(bytes.Repeat([]byte("A"), 4096))
	_ = gzW.Close()

	mw := DecompressRequestMiddleware(1024, 512) // allow 1024 compressed bytes, max 512 decompressed bytes
	h := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, err := ReadText(w, r, 8192)
		if !errors.Is(err, ErrBodyTooLarge) {
			t.Errorf("expected ErrBodyTooLarge on zip bomb, got %v", err)
		}
		_ = WriteError(w, r, err)
	}))
	reqZip := httptest.NewRequest(http.MethodPost, "/ingest", bytes.NewReader(gzBuf.Bytes()))
	reqZip.Header.Set("Content-Encoding", "gzip")
	recZip := httptest.NewRecorder()
	h.ServeHTTP(recZip, reqZip)
	if recZip.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 on decompressed limit breach, got %d", recZip.Code)
	}
}

func TestResponseCommitmentPreBufferTemplatesAndSafeRedirect(t *testing.T) {
	// 1. Pre-buffered JSON failure does NOT commit 200 OK
	rec := httptest.NewRecorder()
	wrapped := WrapResponseWriter(rec)
	err := JSON(wrapped, http.StatusOK, map[string]any{"bad": make(chan int)})
	if err == nil {
		t.Fatalf("expected JSON encoding of channel to fail")
	}
	if wrapped.Committed() {
		t.Fatalf("expected ResponseRecorder NOT to be committed when JSON marshaling fails")
	}
	// Now we can cleanly write a 500 error!
	_ = WriteError(wrapped, nil, err)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("expected clean 500 response after pre-commit JSON error, got %d", rec.Code)
	}

	// 2. Late error after commitment returns ErrResponseCommitted
	if err := Text(wrapped, http.StatusOK, "too late"); !errors.Is(err, ErrResponseCommitted) {
		t.Fatalf("expected ErrResponseCommitted on already-committed writer, got %v", err)
	}

	// 3. SafeRedirect blocks open redirects, CRLF, and javascript: URIs
	for _, unsafeLoc := range []string{
		"//evil.example.com/phish",
		"https://evil.example.com/login",
		"javascript:alert(1)",
		"/valid\r\nSet-Cookie: hacked=1",
	} {
		rRec := WrapResponseWriter(httptest.NewRecorder())
		err := SafeRedirect(rRec, httptest.NewRequest(http.MethodGet, "/", nil), unsafeLoc, http.StatusSeeOther, "trusted.example.com")
		if !errors.Is(err, ErrUnsafeRedirect) {
			t.Fatalf("expected ErrUnsafeRedirect for %q, got %v", unsafeLoc, err)
		}
	}

	// 4. SafeRedirect allows relative paths and explicitly trusted hosts
	okRec := httptest.NewRecorder()
	if err := SafeRedirect(okRec, httptest.NewRequest(http.MethodGet, "/", nil), "https://trusted.example.com/welcome", http.StatusSeeOther, "trusted.example.com"); err != nil {
		t.Fatalf("expected trusted host redirect to succeed, got %v", err)
	}
	if okRec.Code != http.StatusSeeOther {
		t.Fatalf("expected 303 See Other, got %d", okRec.Code)
	}

	// 5. RenderTemplate escapes HTML and buffers before committing
	tmpl := template.Must(template.New("page").Parse(`<h1>Hello {{.Name}}</h1>`))
	tRec := httptest.NewRecorder()
	if err := RenderTemplate(tRec, http.StatusOK, tmpl, map[string]string{"Name": `<script>alert(1)</script>`}); err != nil {
		t.Fatalf("RenderTemplate failed: %v", err)
	}
	if !strings.Contains(tRec.Body.String(), "&lt;script&gt;") {
		t.Fatalf("expected escaped HTML output, got %q", tRec.Body.String())
	}
}

func TestMiddlewareRecoveryTrustedProxyRateLimitAndCSRF(t *testing.T) {
	// 1. Committed vs Uncommitted Panic Recovery
	var committedFlag atomic.Bool
	mw := RecoveryMiddleware(RecoveryConfig{
		OnPanic: func(_ *http.Request, _ any, _ []byte, committed bool) {
			committedFlag.Store(committed)
		},
	})

	uncommittedH := mw(http.HandlerFunc(func(_ http.ResponseWriter, _ *http.Request) {
		panic("boom before write")
	}))
	rec1 := httptest.NewRecorder()
	uncommittedH.ServeHTTP(rec1, httptest.NewRequest(http.MethodGet, "/panic1", nil))
	if rec1.Code != http.StatusInternalServerError || committedFlag.Load() {
		t.Fatalf("expected 500 and committed=false, got code=%d committed=%v", rec1.Code, committedFlag.Load())
	}
	if strings.Contains(rec1.Body.String(), "boom before write") {
		t.Fatalf("panic message or stack trace must not leak to client response")
	}

	committedH := mw(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("partial-stream:"))
		panic("boom mid-stream")
	}))
	rec2 := httptest.NewRecorder()
	committedH.ServeHTTP(rec2, httptest.NewRequest(http.MethodGet, "/panic2", nil))
	if !committedFlag.Load() || rec2.Body.String() != "partial-stream:" {
		t.Fatalf("expected mid-stream panic not to append second error body, got %q", rec2.Body.String())
	}

	// 2. TrustedProxyConfig: spoofed X-Forwarded-For from untrusted peer is ignored
	tp, err := ParseTrustedCIDRs("10.0.0.0/8")
	if err != nil {
		t.Fatal(err)
	}
	untrustedReq := httptest.NewRequest(http.MethodGet, "/", nil)
	untrustedReq.RemoteAddr = "198.51.100.50:12345"
	untrustedReq.Header.Set("X-Forwarded-For", "1.2.3.4")
	id1 := ResolveClientIdentity(untrustedReq, tp)
	if id1.ClientIP != "198.51.100.50" || id1.ProxyTrusted {
		t.Fatalf("untrusted peer must not spoof ClientIP: %+v", id1)
	}

	// Trusted peer: walks right-to-left stopping at first untrusted hop
	trustedReq := httptest.NewRequest(http.MethodGet, "/", nil)
	trustedReq.RemoteAddr = "10.1.2.3:54321"
	trustedReq.Header.Set("X-Forwarded-For", "spoofed.by.client, 203.0.113.99, 10.9.8.7")
	trustedReq.Header.Set("X-Forwarded-Proto", "https")
	id2 := ResolveClientIdentity(trustedReq, tp)
	if id2.ClientIP != "203.0.113.99" || id2.Scheme != "https" || !id2.ProxyTrusted {
		t.Fatalf("expected ClientIP=203.0.113.99 and Scheme=https, got %+v", id2)
	}

	// 3. Bounded RateLimiter key eviction
	rl := NewRateLimiter(RateLimitConfig{
		RequestsPerWindow: 2,
		Window:            time.Minute,
		MaxTrackedKeys:    3,
	})
	for i := 0; i < 10; i++ {
		rl.Allow(fmt.Sprintf("client-%d", i))
	}
	if rl.TrackedKeys() > 3 {
		t.Fatalf("expected RateLimiter keys bounded at 3, got %d", rl.TrackedKeys())
	}

	// 4. CSRF protection workflow
	csrf, err := NewCSRFProtector(CSRFConfig{
		Secret:         []byte("0123456789abcdef0123456789abcdef"),
		TrustedOrigins: []string{"https://app.example.com"},
	})
	if err != nil {
		t.Fatal(err)
	}
	csrfHandler := csrf.Middleware()(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = Text(w, http.StatusOK, CSRFToken(r))
	}))

	getRec := httptest.NewRecorder()
	csrfHandler.ServeHTTP(getRec, httptest.NewRequest(http.MethodGet, "/form", nil))
	token := getRec.Body.String()
	cookies := getRec.Result().Cookies()
	if token == "" || len(cookies) == 0 {
		t.Fatalf("expected CSRF token and cookie on GET")
	}

	// POST without token -> 403 Forbidden
	badPost := httptest.NewRequest(http.MethodPost, "/form", nil)
	badPost.AddCookie(cookies[0])
	badRec := httptest.NewRecorder()
	csrfHandler.ServeHTTP(badRec, badPost)
	if badRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 when CSRF token missing, got %d", badRec.Code)
	}

	// POST with valid token and matching Origin -> 200 OK
	goodPost := httptest.NewRequest(http.MethodPost, "/form", nil)
	goodPost.AddCookie(cookies[0])
	goodPost.Header.Set("X-CSRF-Token", token)
	goodPost.Header.Set("Origin", "https://app.example.com")
	goodPost.Header.Set("Sec-Fetch-Site", "same-origin")
	goodRec := httptest.NewRecorder()
	csrfHandler.ServeHTTP(goodRec, goodPost)
	if goodRec.Code != http.StatusOK {
		t.Fatalf("expected 200 with valid CSRF token, got %d", goodRec.Code)
	}
}

func TestCORSPolicyComplete(t *testing.T) {
	// 1. Wildcard origin + AllowCredentials=true must be rejected
	_, err := NewCORSPolicy(CORSConfig{
		AllowedOrigins:   []string{"*"},
		AllowCredentials: true,
	})
	if !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("expected ErrInvalidConfig for wildcard origin with credentials, got %v", err)
	}

	// 2. Valid credentialed policy
	policy, err := NewCORSPolicy(CORSConfig{
		AllowedOrigins:   []string{"https://spa.example.com"},
		AllowedMethods:   []string{"GET", "POST", "DELETE"},
		AllowedHeaders:   []string{"Authorization", "X-Custom-Header"},
		ExposedHeaders:   []string{"X-Request-ID"},
		AllowCredentials: true,
		MaxAge:           10 * time.Minute,
	})
	if err != nil {
		t.Fatalf("NewCORSPolicy failed: %v", err)
	}

	rt := NewRouter()
	rt.Use(policy.Middleware())
	rt.Post("/api/items", func(w http.ResponseWriter, _ *http.Request) {
		_ = JSON(w, http.StatusCreated, map[string]bool{"created": true})
	})

	// 3. Permitted Preflight OPTIONS (without requiring credentials)
	preReq := httptest.NewRequest(http.MethodOptions, "/api/items", nil)
	preReq.Header.Set("Origin", "https://spa.example.com")
	preReq.Header.Set("Access-Control-Request-Method", "POST")
	preReq.Header.Set("Access-Control-Request-Headers", "authorization, x-custom-header")
	preRec := httptest.NewRecorder()
	rt.ServeHTTP(preRec, preReq)
	if preRec.Code != http.StatusNoContent {
		t.Fatalf("expected 204 preflight success, got %d", preRec.Code)
	}
	if preRec.Header().Get("Access-Control-Allow-Origin") != "https://spa.example.com" ||
		preRec.Header().Get("Access-Control-Allow-Credentials") != "true" ||
		preRec.Header().Get("Access-Control-Max-Age") != "600" {
		t.Fatalf("unexpected preflight headers: %+v", preRec.Header())
	}

	// 4. Denied preflight for disallowed header -> 403 Forbidden
	badHdrPre := httptest.NewRequest(http.MethodOptions, "/api/items", nil)
	badHdrPre.Header.Set("Origin", "https://spa.example.com")
	badHdrPre.Header.Set("Access-Control-Request-Method", "POST")
	badHdrPre.Header.Set("Access-Control-Request-Headers", "X-Forbidden-Header")
	badHdrRec := httptest.NewRecorder()
	rt.ServeHTTP(badHdrRec, badHdrPre)
	if badHdrRec.Code != http.StatusForbidden || badHdrRec.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("expected 403 without ACAO on disallowed preflight header, got %d", badHdrRec.Code)
	}

	// 5. "null" origin and disallowed origin rejected
	for _, deniedOrigin := range []string{"null", "https://evil.example.com", "https://spa.example.com/path"} {
		req := httptest.NewRequest(http.MethodPost, "/api/items", nil)
		req.Header.Set("Origin", deniedOrigin)
		rec := httptest.NewRecorder()
		rt.ServeHTTP(rec, req)
		if rec.Header().Get("Access-Control-Allow-Origin") != "" {
			t.Fatalf("expected no ACAO header for origin %q, got %q", deniedOrigin, rec.Header().Get("Access-Control-Allow-Origin"))
		}
	}

	// 6. Unmatched 404 route still includes CORS headers for allowed origin
	req404 := httptest.NewRequest(http.MethodGet, "/api/does-not-exist", nil)
	req404.Header.Set("Origin", "https://spa.example.com")
	rec404 := httptest.NewRecorder()
	rt.ServeHTTP(rec404, req404)
	if rec404.Code != http.StatusNotFound || rec404.Header().Get("Access-Control-Allow-Origin") != "https://spa.example.com" {
		t.Fatalf("expected 404 with ACAO header for allowed origin, got code=%d ACAO=%q", rec404.Code, rec404.Header().Get("Access-Control-Allow-Origin"))
	}
}

func TestStaticFilesSymlinkBoundaryRangesAndMultipartUploads(t *testing.T) {
	// 1. OS Static Server symlink boundary & hidden file protection
	rootDir := t.TempDir()
	outsideDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(rootDir, "hello.txt"), []byte("0123456789"), 0o600)
	_ = os.WriteFile(filepath.Join(rootDir, ".env"), []byte("SECRET=123"), 0o600)
	_ = os.WriteFile(filepath.Join(outsideDir, "secret.txt"), []byte("OUTSIDE"), 0o600)
	_ = os.Symlink(filepath.Join(outsideDir, "secret.txt"), filepath.Join(rootDir, "escape.txt"))

	staticH, err := NewOSStaticServer(rootDir)
	if err != nil {
		t.Fatalf("NewOSStaticServer: %v", err)
	}

	// Hidden .env blocked
	recEnv := httptest.NewRecorder()
	staticH.ServeHTTP(recEnv, httptest.NewRequest(http.MethodGet, "/.env", nil))
	if recEnv.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for hidden .env file, got %d", recEnv.Code)
	}

	// Symlink escaping rootDir blocked
	recSym := httptest.NewRecorder()
	staticH.ServeHTTP(recSym, httptest.NewRequest(http.MethodGet, "/escape.txt", nil))
	if recSym.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for outside symlink escape.txt, got %d", recSym.Code)
	}

	// Range request on hello.txt -> 206 Partial Content
	reqRange := httptest.NewRequest(http.MethodGet, "/hello.txt", nil)
	reqRange.Header.Set("Range", "bytes=0-3")
	recRange := httptest.NewRecorder()
	staticH.ServeHTTP(recRange, reqRange)
	if recRange.Code != http.StatusPartialContent || recRange.Body.String() != "0123" {
		t.Fatalf("expected 206 Partial Content '0123', got %d %q", recRange.Code, recRange.Body.String())
	}

	// Conditional If-None-Match -> 304 Not Modified
	etag := recRange.Header().Get("ETag")
	req304 := httptest.NewRequest(http.MethodGet, "/hello.txt", nil)
	req304.Header.Set("If-None-Match", etag)
	rec304 := httptest.NewRecorder()
	staticH.ServeHTTP(rec304, req304)
	if rec304.Code != http.StatusNotModified {
		t.Fatalf("expected 304 Not Modified, got %d", rec304.Code)
	}

	// 2. Embedded fs.FS static server
	memFS := fstest.MapFS{
		"index.html": &fstest.MapFile{Data: []byte("<html>ok</html>"), ModTime: time.Now()},
	}
	embH := NewStaticServer(memFS)
	recIdx := httptest.NewRecorder()
	embH.ServeHTTP(recIdx, httptest.NewRequest(http.MethodGet, "/", nil))
	if recIdx.Code != http.StatusOK || !strings.Contains(recIdx.Body.String(), "<html>ok</html>") {
		t.Fatalf("expected index.html from embedded FS, got %d %q", recIdx.Code, recIdx.Body.String())
	}

	// 3. Multipart upload validation, MIME sniffing, filename sanitization, and cleanup
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	_ = mw.WriteField("title", "Quarterly Report")

	partHdr := make(textproto.MIMEHeader)
	partHdr.Set("Content-Disposition", `form-data; name="doc"; filename="../../etc/passwd\x00.txt"`)
	partHdr.Set("Content-Type", "text/plain")
	part, err := mw.CreatePart(partHdr)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = part.Write([]byte("plain text document contents"))
	_ = mw.Close()

	upReq := httptest.NewRequest(http.MethodPost, "/upload", &body)
	upReq.Header.Set("Content-Type", mw.FormDataContentType())
	upRec := httptest.NewRecorder()

	upload, err := ParseMultipartUpload(upRec, upReq, UploadConfig{
		MaxTotalBytes:    1 << 20,
		MaxMemoryBytes:   1024,
		MaxFileBytes:     4096,
		MaxFiles:         2,
		MaxFields:        5,
		AllowedMIMETypes: []string{"text/plain"},
	})
	if err != nil {
		t.Fatalf("ParseMultipartUpload failed: %v", err)
	}
	defer upload.Cleanup()

	files := upload.Files["doc"]
	if len(files) != 1 {
		t.Fatalf("expected 1 uploaded file, got %d", len(files))
	}
	if strings.Contains(files[0].SafeFilename, "..") || strings.Contains(files[0].SafeFilename, "/") {
		t.Fatalf("expected sanitized filename, got %q", files[0].SafeFilename)
	}
	saveDir := t.TempDir()
	savedPath, err := files[0].SaveTo(saveDir, "")
	if err != nil {
		t.Fatalf("SaveTo failed: %v", err)
	}
	savedBytes, err := os.ReadFile(savedPath)
	if err != nil || string(savedBytes) != "plain text document contents" {
		t.Fatalf("unexpected saved file contents: %q (%v)", string(savedBytes), err)
	}
}

func TestSSEShutdownCompressionUpgradesProxyAndObservability(t *testing.T) {
	srv, err := New(WithAddr("127.0.0.1:0"))
	if err != nil {
		t.Fatal(err)
	}

	var logEntries []AccessLogEntry
	var logMu sync.Mutex
	srv.Router().Use(
		RequestIDMiddleware(),
		AccessLogMiddleware(AccessLogConfig{
			IncludeHeaders: true,
			OnLog: func(e AccessLogEntry) {
				logMu.Lock()
				logEntries = append(logEntries, e)
				logMu.Unlock()
			},
		}),
		CompressionMiddleware(),
	)

	srv.Router().Get("/compressed", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("ETag", `"strong-tag"`)
		_ = JSON(w, http.StatusOK, map[string]string{"message": strings.Repeat("compressible-payload-", 30)})
	})

	srv.Router().Get("/events", func(w http.ResponseWriter, r *http.Request) {
		_ = ServeSSE(w, r, func(stream *SSEStream) error {
			if err := stream.SendJSON("1", "ready", map[string]bool{"ok": true}); err != nil {
				return err
			}
			<-stream.Context().Done()
			return nil
		})
	})

	srv.Router().Get("/upgrade", func(w http.ResponseWriter, r *http.Request) {
		_ = UpgradeConnection(w, r, "rawgo-echo", nil, func(conn net.Conn, rw *bufio.ReadWriter) error {
			line, err := rw.ReadString('\n')
			if err != nil {
				return err
			}
			_, _ = rw.WriteString("ECHO:" + line)
			return rw.Flush()
		})
	})

	srv.Router().Get("/healthz", HealthHandler())
	srv.Router().Get("/readyz", ReadinessHandler(srv))
	srv.Router().Get("/debug/http", DiagnosticsHandler(srv, DiagnosticsConfig{
		AuthToken: "secret-diag-token-123",
	}))

	// 1. Test gzip compression + weak ETag conversion + AccessLog redaction
	reqComp := httptest.NewRequest(http.MethodGet, "/compressed?token=my-secret-token&page=2", nil)
	reqComp.Header.Set("Accept-Encoding", "gzip")
	reqComp.Header.Set("Authorization", "Bearer super-secret-jwt")
	recComp := httptest.NewRecorder()
	srv.ServeHTTP(recComp, reqComp)

	if recComp.Header().Get("Content-Encoding") != "gzip" || recComp.Header().Get("ETag") != `W/"strong-tag"` {
		t.Fatalf("expected gzip Content-Encoding and weak ETag, got CE=%q ETag=%q",
			recComp.Header().Get("Content-Encoding"), recComp.Header().Get("ETag"))
	}
	gzR, err := gzip.NewReader(recComp.Body)
	if err != nil {
		t.Fatalf("gzip.NewReader: %v", err)
	}
	decomp, _ := io.ReadAll(gzR)
	_ = gzR.Close()
	if !strings.Contains(string(decomp), "compressible-payload-") {
		t.Fatalf("unexpected decompressed body: %q", string(decomp))
	}

	logMu.Lock()
	if len(logEntries) != 1 ||
		logEntries[0].Headers["Authorization"] != "[REDACTED]" ||
		!strings.Contains(logEntries[0].RedactedQuery, "token=REDACTED") {
		t.Fatalf("expected sensitive header and query redaction in AccessLogEntry: %+v", logEntries)
	}
	logMu.Unlock()

	// 2. Test DiagnosticsHandler access control
	recDiagDenied := httptest.NewRecorder()
	srv.ServeHTTP(recDiagDenied, httptest.NewRequest(http.MethodGet, "/debug/http", nil))
	if recDiagDenied.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for unauthenticated diagnostics request, got %d", recDiagDenied.Code)
	}

	reqDiagOK := httptest.NewRequest(http.MethodGet, "/debug/http", nil)
	reqDiagOK.Header.Set("Authorization", "Bearer secret-diag-token-123")
	recDiagOK := httptest.NewRecorder()
	srv.ServeHTTP(recDiagOK, reqDiagOK)
	if recDiagOK.Code != http.StatusOK {
		t.Fatalf("expected 200 for authenticated diagnostics request, got %d", recDiagOK.Code)
	}

	// 3. Test real network SSE + Upgrade + Graceful Shutdown
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		_ = srv.Serve(ctx, ln)
	}()

	baseURL := "http://" + ln.Addr().String()

	// Protocol upgrade test
	rawConn, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	_, _ = fmt.Fprintf(rawConn, "GET /upgrade HTTP/1.1\r\nHost: localhost\r\nConnection: Upgrade\r\nUpgrade: rawgo-echo\r\n\r\nhello-upgrade\n")
	br := bufio.NewReader(rawConn)
	statusLine, err := br.ReadString('\n')
	if err != nil || !strings.Contains(statusLine, "101 Switching Protocols") {
		t.Fatalf("expected 101 Switching Protocols, got %q (%v)", statusLine, err)
	}
	for {
		line, err := br.ReadString('\n')
		if err != nil || line == "\r\n" {
			break
		}
	}
	echoReply, err := br.ReadString('\n')
	_ = rawConn.Close()
	if err != nil || echoReply != "ECHO:hello-upgrade\n" {
		t.Fatalf("expected ECHO:hello-upgrade, got %q (%v)", echoReply, err)
	}

	// SSE stream + cooperative shutdown termination
	sseResp, err := http.Get(baseURL + "/events")
	if err != nil {
		t.Fatalf("GET /events failed: %v", err)
	}
	defer sseResp.Body.Close()
	sseReader := bufio.NewReader(sseResp.Body)
	firstLine, err := sseReader.ReadString('\n')
	if err != nil || !strings.HasPrefix(firstLine, "id: 1") {
		t.Fatalf("expected SSE id: 1 frame, got %q (%v)", firstLine, err)
	}

	// Now initiate graceful Shutdown and verify the SSE stream closes promptly!
	shutCtx, shutCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer shutCancel()
	if err := srv.Shutdown(shutCtx); err != nil {
		t.Fatalf("expected clean Shutdown with active SSE stream, got %v", err)
	}

	// 4. ReverseProxy test
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = JSON(w, http.StatusOK, map[string]string{
			"proxied_path": r.URL.Path,
			"xff":          r.Header.Get("X-Forwarded-For"),
		})
	}))
	defer upstream.Close()

	uURL, _ := url.Parse(upstream.URL)
	proxyH, err := NewReverseProxy(ReverseProxyConfig{Target: uURL})
	if err != nil {
		t.Fatalf("NewReverseProxy: %v", err)
	}
	proxyRec := httptest.NewRecorder()
	proxyReq := httptest.NewRequest(http.MethodGet, "/v1/backends", nil)
	proxyReq.RemoteAddr = "192.0.2.10:4444"
	proxyH.ServeHTTP(proxyRec, proxyReq)
	if proxyRec.Code != http.StatusOK || !strings.Contains(proxyRec.Body.String(), "/v1/backends") {
		t.Fatalf("unexpected reverse proxy response: %d %q", proxyRec.Code, proxyRec.Body.String())
	}
}

func TestHTTPSharedHeaderSliceIsolationAndCleanupOrder(t *testing.T) {
	srv, err := New(WithMaxBodyBytes(32))
	if err != nil {
		t.Fatal(err)
	}
	srv.Router().Use(SecurityHeadersMiddleware())
	srv.Router().Post("/echo", func(w http.ResponseWriter, r *http.Request) {
		RegisterRequestCleanup(r, func() error {
			_, _ = io.Copy(io.Discard, r.Body)
			return nil
		})
		_ = JSON(w, http.StatusOK, map[string]bool{"ok": true})
		// Mutate slice element [0] in place after helper/middleware wrote headers
		w.Header()["X-Frame-Options"][0] = "MUTATED"
		w.Header()["Content-Type"][0] = "text/custom"
	})

	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 80; i++ {
				req := httptest.NewRequest(http.MethodPost, "/echo", strings.NewReader(strings.Repeat("x", 128)))
				rec := httptest.NewRecorder()
				srv.ServeHTTP(rec, req)
			}
		}()
	}
	wg.Wait()

	// Verify subsequent clean JSON + SecurityHeadersMiddleware responses were NOT poisoned!
	srvClean, err := New()
	if err != nil {
		t.Fatal(err)
	}
	srvClean.Router().Use(SecurityHeadersMiddleware())
	srvClean.Router().Get("/clean", func(w http.ResponseWriter, _ *http.Request) {
		_ = JSON(w, http.StatusOK, map[string]bool{"ok": true})
	})
	cleanRec := httptest.NewRecorder()
	srvClean.ServeHTTP(cleanRec, httptest.NewRequest(http.MethodGet, "/clean", nil))
	if got := cleanRec.Header().Get("Content-Type"); got != "application/json; charset=utf-8" {
		t.Fatalf("JSON Content-Type global slice was poisoned: got %q", got)
	}
	if got := cleanRec.Header().Get("X-Frame-Options"); got != "DENY" {
		t.Fatalf("SecurityHeadersMiddleware X-Frame-Options slice was poisoned: got %q", got)
	}
}
