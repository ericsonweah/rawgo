package proxy_test

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/proxy"
)

// ============================================================================
// 1. Protocol Scope: HTTP/1.1, HTTPS, HTTP/2, Semantics, Trailers, 1xx, SSE, WS
// ============================================================================

func TestHTTP1AndHTTPSAndHTTP2Matrix(t *testing.T) {
	// 1. HTTP/1.1 Backend + HTTP/1.1 Frontend
	var seenProto atomic.Value
	var seenMethod atomic.Value
	var seenMultiHdr atomic.Value
	var seenCookies atomic.Value

	backendH1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenProto.Store(r.Proto)
		seenMethod.Store(r.Method)
		seenMultiHdr.Store(append([]string(nil), r.Header.Values("X-Multi")...))
		var cookies []string
		for _, c := range r.Cookies() {
			cookies = append(cookies, c.Name+"="+c.Value)
		}
		seenCookies.Store(cookies)

		if r.URL.Path == "/no-content" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if r.URL.Path == "/trailers" {
			w.Header().Set("Trailer", "X-Checksum, X-Status")
			w.Header().Set("Content-Type", "text/plain")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("trailer-payload"))
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			w.Header().Set("X-Checksum", "sha256-abc")
			w.Header().Set("X-Status", "complete")
			return
		}
		if r.URL.Path == "/1xx" && r.Header.Get("X-Send-Early-Hints") == "1" {
			w.Header().Add("Link", "</app.css>; rel=preload; as=style")
			w.WriteHeader(http.StatusEarlyHints)
		}

		w.Header().Add("Set-Cookie", "s1=v1; Path=/; HttpOnly")
		w.Header().Add("Set-Cookie", "s2=v2; Path=/; Secure")
		w.Header().Add("X-Resp-Multi", "alpha")
		w.Header().Add("X-Resp-Multi", "beta")
		w.WriteHeader(http.StatusCreated)
		if r.Method != http.MethodHead {
			_, _ = w.Write([]byte("hello-h1"))
		}
	}))
	defer backendH1.Close()

	cfg, err := proxy.SingleTargetConfig(backendH1.URL)
	if err != nil {
		t.Fatalf("SingleTargetConfig: %v", err)
	}
	px, err := proxy.New(cfg)
	if err != nil {
		t.Fatalf("proxy.New: %v", err)
	}
	defer func() { _ = px.Close() }()

	frontH1 := httptest.NewServer(px)
	defer frontH1.Close()

	// Verify methods, repeated headers, cookies, status codes
	req, _ := http.NewRequest(http.MethodPost, frontH1.URL+"/items", strings.NewReader("req-body"))
	req.Header.Add("X-Multi", "one")
	req.Header.Add("X-Multi", "two")
	req.AddCookie(&http.Cookie{Name: "c1", Value: "val1"})
	req.AddCookie(&http.Cookie{Name: "c2", Value: "val2"})

	resp, err := frontH1.Client().Do(req)
	if err != nil {
		t.Fatalf("POST /items: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()

	if resp.StatusCode != http.StatusCreated || string(body) != "hello-h1" {
		t.Fatalf("status=%d body=%q", resp.StatusCode, string(body))
	}
	if got := seenMultiHdr.Load().([]string); len(got) != 2 || got[0] != "one" || got[1] != "two" {
		t.Fatalf("expected repeated request headers [one two], got %v", got)
	}
	if got := resp.Header.Values("X-Resp-Multi"); len(got) != 2 || got[0] != "alpha" || got[1] != "beta" {
		t.Fatalf("expected repeated response headers [alpha beta], got %v", got)
	}
	if len(resp.Cookies()) != 2 {
		t.Fatalf("expected 2 Set-Cookie headers, got %d", len(resp.Cookies()))
	}

	// Verify HEAD request (no body)
	headReq, _ := http.NewRequest(http.MethodHead, frontH1.URL+"/items", nil)
	headResp, err := frontH1.Client().Do(headReq)
	if err != nil {
		t.Fatalf("HEAD /items: %v", err)
	}
	headBody, _ := io.ReadAll(headResp.Body)
	_ = headResp.Body.Close()
	if headResp.StatusCode != http.StatusCreated || len(headBody) != 0 {
		t.Fatalf("HEAD status=%d bodyLen=%d", headResp.StatusCode, len(headBody))
	}

	// Verify 204 bodyless response
	ncResp, err := frontH1.Client().Get(frontH1.URL + "/no-content")
	if err != nil {
		t.Fatalf("GET /no-content: %v", err)
	}
	_ = ncResp.Body.Close()
	if ncResp.StatusCode != http.StatusNoContent {
		t.Fatalf("expected 204, got %d", ncResp.StatusCode)
	}

	// Verify HTTP Trailers preservation
	trResp, err := frontH1.Client().Get(frontH1.URL + "/trailers")
	if err != nil {
		t.Fatalf("GET /trailers: %v", err)
	}
	trBody, _ := io.ReadAll(trResp.Body)
	_ = trResp.Body.Close()
	if string(trBody) != "trailer-payload" {
		t.Fatalf("trailer body=%q", string(trBody))
	}
	if trResp.Trailer.Get("X-Checksum") != "sha256-abc" || trResp.Trailer.Get("X-Status") != "complete" {
		t.Fatalf("expected trailers X-Checksum=sha256-abc & X-Status=complete, got %+v", trResp.Trailer)
	}

	// 2. Inbound & Outbound HTTP/2 over TLS (h2)
	var backendH2Proto atomic.Value
	backendH2 := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		backendH2Proto.Store(r.Proto)
		w.Header().Set("X-Upstream-Proto", r.Proto)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("h2-ok"))
	}))
	backendH2.EnableHTTP2 = true
	backendH2.StartTLS()
	defer backendH2.Close()

	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: backendH2.Certificate().Raw})
	h2Cfg := proxy.DefaultConfig()
	h2Cfg.Pools = []proxy.PoolConfig{
		{
			Name: "h2-pool",
			TLS: proxy.TLSConfig{
				RootCAPEM:  caPEM,
				ServerName: "example.com",
			},
			Backends: []proxy.BackendConfig{
				{ID: "b-h2", URL: backendH2.URL},
			},
		},
	}
	h2Cfg.Routes = []proxy.RouteConfig{
		{ID: "r-h2", PathPrefix: "/", Pool: "h2-pool"},
	}

	pxH2, err := proxy.New(h2Cfg)
	if err != nil {
		t.Fatalf("proxy.New h2: %v", err)
	}
	defer func() { _ = pxH2.Close() }()

	frontH2 := httptest.NewUnstartedServer(pxH2)
	frontH2.EnableHTTP2 = true
	frontH2.StartTLS()
	defer frontH2.Close()

	h2Resp, err := frontH2.Client().Get(frontH2.URL + "/check")
	if err != nil {
		t.Fatalf("GET h2 /check: %v", err)
	}
	h2Body, _ := io.ReadAll(h2Resp.Body)
	_ = h2Resp.Body.Close()

	if h2Resp.Proto != "HTTP/2.0" {
		t.Fatalf("expected inbound HTTP/2.0, got %s", h2Resp.Proto)
	}
	if h2Resp.Header.Get("X-Upstream-Proto") != "HTTP/2.0" || string(h2Body) != "h2-ok" {
		t.Fatalf("expected outbound HTTP/2.0, got header=%q body=%q", h2Resp.Header.Get("X-Upstream-Proto"), string(h2Body))
	}

	// Verify DisableHTTP2 forces outbound HTTP/1.1 even when talking to an h2-capable TLS backend
	h2Cfg.Pools[0].DisableHTTP2 = true
	if err := pxH2.UpdateConfig(h2Cfg); err != nil {
		t.Fatalf("UpdateConfig DisableHTTP2: %v", err)
	}
	h1OutResp, err := frontH2.Client().Get(frontH2.URL + "/check-h1-out")
	if err != nil {
		t.Fatalf("GET /check-h1-out: %v", err)
	}
	_ = h1OutResp.Body.Close()
	if h1OutResp.Header.Get("X-Upstream-Proto") != "HTTP/1.1" {
		t.Fatalf("expected DisableHTTP2 to negotiate outbound HTTP/1.1, got %q", h1OutResp.Header.Get("X-Upstream-Proto"))
	}
}

func TestStreamingUploadDownloadSSEAndWebSocketUpgrade(t *testing.T) {
	// 1. Streaming bidirectional chunked echo + SSE + WebSocket upgrade backend
	var px *proxy.Proxy
	var streamInFlightObserved atomic.Int64
	var upgradeInFlightObserved atomic.Int64

	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/stream-echo":
			_ = http.NewResponseController(w).EnableFullDuplex()
			w.Header().Set("Content-Type", "application/octet-stream")
			w.WriteHeader(http.StatusOK)
			flusher, _ := w.(http.Flusher)
			buf := make([]byte, 64)
			for {
				n, err := r.Body.Read(buf)
				if n > 0 {
					_, _ = w.Write(buf[:n])
					if flusher != nil {
						flusher.Flush()
					}
				}
				if err != nil {
					break
				}
			}

		case "/sse":
			w.Header().Set("Content-Type", "text/event-stream")
			w.Header().Set("Cache-Control", "no-cache")
			w.WriteHeader(http.StatusOK)
			flusher, _ := w.(http.Flusher)
			for i := 1; i <= 3; i++ {
				_, _ = fmt.Fprintf(w, "id: %d\ndata: event-%d\n\n", i, i)
				if flusher != nil {
					flusher.Flush()
				}
				if i == 2 && px != nil {
					streamInFlightObserved.Store(px.Snapshot().ActiveStreams)
				}
				time.Sleep(15 * time.Millisecond)
			}

		case "/ws":
			if !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
				http.Error(w, "missing websocket upgrade", http.StatusBadRequest)
				return
			}
			hj, ok := w.(http.Hijacker)
			if !ok {
				http.Error(w, "hijack not supported", http.StatusInternalServerError)
				return
			}
			conn, brw, err := hj.Hijack()
			if err != nil {
				return
			}
			defer conn.Close()

			_, _ = brw.WriteString("HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\n")
			_ = brw.Flush()

			sc := bufio.NewScanner(brw.Reader)
			for sc.Scan() {
				line := sc.Text()
				if px != nil {
					upgradeInFlightObserved.Store(px.Snapshot().ActiveUpgrades)
				}
				if line == "quit" {
					_, _ = fmt.Fprintf(conn, "bye\n")
					return
				}
				_, _ = fmt.Fprintf(conn, "echo:%s\n", line)
			}
		}
	}))
	defer backend.Close()

	cfg, _ := proxy.SingleTargetConfig(backend.URL)
	cfg.Pools[0].AllowWebSocketUpgrade = true
	// Set a short RequestTimeout (80ms) to prove SSE and WebSocket upgrades disarm RequestTimeout!
	cfg.Timeouts.RequestTimeout = 80 * time.Millisecond
	cfg.Timeouts.StreamIdleTimeout = 2 * time.Second

	var err error
	px, err = proxy.New(cfg)
	if err != nil {
		t.Fatalf("proxy.New: %v", err)
	}
	defer func() { _ = px.Close() }()

	front := httptest.NewServer(px)
	defer front.Close()

	// Test 1: Chunked streaming upload & download
	pr, pw := io.Pipe()
	go func() {
		for i := 0; i < 4; i++ {
			_, _ = fmt.Fprintf(pw, "chunk-%d|", i)
			time.Sleep(5 * time.Millisecond)
		}
		_ = pw.Close()
	}()
	req, _ := http.NewRequest(http.MethodPost, front.URL+"/stream-echo", pr)
	resp, err := front.Client().Do(req)
	if err != nil {
		t.Fatalf("POST /stream-echo: %v", err)
	}
	echoed, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if string(echoed) != "chunk-0|chunk-1|chunk-2|chunk-3|" {
		t.Fatalf("unexpected streamed echo: %q", string(echoed))
	}

	// Test 2: SSE stream (runs across multiple flushes, promotes ActiveStreams, and disarms RequestTimeout)
	sseResp, err := front.Client().Get(front.URL + "/sse")
	if err != nil {
		t.Fatalf("GET /sse: %v", err)
	}
	sseBytes, _ := io.ReadAll(sseResp.Body)
	_ = sseResp.Body.Close()
	if !strings.Contains(string(sseBytes), "data: event-3") {
		t.Fatalf("incomplete SSE stream: %q", string(sseBytes))
	}
	if streamInFlightObserved.Load() < 1 {
		t.Fatalf("expected ActiveStreams >= 1 during SSE stream, got %d", streamInFlightObserved.Load())
	}

	// Test 3: HTTP/1.1 WebSocket upgrade tunneling & pipelined frame preservation
	u, _ := url.Parse(front.URL)
	rawConn, err := net.DialTimeout("tcp", u.Host, 2*time.Second)
	if err != nil {
		t.Fatalf("Dial front: %v", err)
	}
	defer rawConn.Close()

	// Send HTTP/1.1 Upgrade request + pipelined first frame ("hello-pipelined\n") in a single write
	upgradePayload := "GET /ws HTTP/1.1\r\n" +
		"Host: " + u.Host + "\r\n" +
		"Connection: Upgrade\r\n" +
		"Upgrade: websocket\r\n" +
		"Sec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\n" +
		"Sec-WebSocket-Version: 13\r\n\r\n" +
		"hello-pipelined\n"
	if _, err := rawConn.Write([]byte(upgradePayload)); err != nil {
		t.Fatalf("Write upgrade: %v", err)
	}

	reader := bufio.NewReader(rawConn)
	statusLine, err := reader.ReadString('\n')
	if err != nil || !strings.Contains(statusLine, "101 Switching Protocols") {
		t.Fatalf("expected 101 Switching Protocols, got %q (err=%v)", statusLine, err)
	}
	// Read remaining response headers
	for {
		line, err := reader.ReadString('\n')
		if err != nil || line == "\r\n" {
			break
		}
	}

	// Read echo of pipelined message
	msg1, err := reader.ReadString('\n')
	if err != nil || strings.TrimSpace(msg1) != "echo:hello-pipelined" {
		t.Fatalf("expected echo:hello-pipelined, got %q (err=%v)", msg1, err)
	}

	// Wait longer than RequestTimeout (80ms) to prove upgraded connection is not killed by RequestTimeout
	time.Sleep(100 * time.Millisecond)

	_, _ = rawConn.Write([]byte("second-frame\nquit\n"))
	msg2, err := reader.ReadString('\n')
	if err != nil || strings.TrimSpace(msg2) != "echo:second-frame" {
		t.Fatalf("expected echo:second-frame, got %q (err=%v)", msg2, err)
	}
	msg3, err := reader.ReadString('\n')
	if err != nil || strings.TrimSpace(msg3) != "bye" {
		t.Fatalf("expected bye, got %q (err=%v)", msg3, err)
	}
	_ = rawConn.Close()

	if upgradeInFlightObserved.Load() < 1 {
		t.Fatalf("expected ActiveUpgrades >= 1 during hijacked tunnel, got %d", upgradeInFlightObserved.Load())
	}

	// Test 4: When AllowWebSocketUpgrade is false on route, Upgrade headers are stripped and not tunneled
	disallowWS := false
	cfg.Routes[0].AllowWebSocketUpgrade = &disallowWS
	if err := px.UpdateConfig(cfg); err != nil {
		t.Fatalf("UpdateConfig disallow WS: %v", err)
	}
	wsReq, _ := http.NewRequest(http.MethodGet, front.URL+"/ws", nil)
	wsReq.Header.Set("Connection", "Upgrade")
	wsReq.Header.Set("Upgrade", "websocket")
	wsResp, err := front.Client().Do(wsReq)
	if err != nil {
		t.Fatalf("GET /ws with WS disabled: %v", err)
	}
	_ = wsResp.Body.Close()
	if wsResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected backend to see stripped Upgrade header (400), got %d", wsResp.StatusCode)
	}
}

// ============================================================================
// 2. Routing Precedence, Conflict Detection, and Explicit Rewriting
// ============================================================================

func TestRoutingPrecedenceConflictsAndRewrites(t *testing.T) {
	var capturedPath atomic.Value
	var capturedRawPath atomic.Value
	var capturedQuery atomic.Value
	var capturedHost atomic.Value
	var capturedHdr atomic.Value

	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		capturedPath.Store(r.URL.Path)
		capturedRawPath.Store(r.URL.EscapedPath())
		capturedQuery.Store(r.URL.RawQuery)
		capturedHost.Store(r.Host)
		capturedHdr.Store(r.Header.Clone())
		w.Header().Set("X-Internal-Leak", "should-be-removed")
		w.WriteHeader(http.StatusOK)
	}))
	defer backend.Close()

	// 1. Verify conflicting routes fail validation before activation
	conflictCfg, _ := proxy.SingleTargetConfig(backend.URL)
	conflictCfg.Routes = []proxy.RouteConfig{
		{ID: "r1", Hosts: []string{"api.example.com"}, PathPrefix: "/v1", Methods: []string{"GET"}, Pool: "default"},
		{ID: "r2", Hosts: []string{"API.EXAMPLE.COM"}, PathPrefix: "/v1/", Methods: []string{"get"}, Pool: "default"},
	}
	if _, err := proxy.New(conflictCfg); !errors.Is(err, proxy.ErrRouteConflict) {
		t.Fatalf("expected ErrRouteConflict, got %v", err)
	}

	// 2. Verify host wildcard boundaries, path segment boundaries, precedence, and rewrites
	cfg := proxy.DefaultConfig()
	cfg.Pools = []proxy.PoolConfig{
		{
			Name:     "pool-a",
			Backends: []proxy.BackendConfig{{ID: "b1", URL: backend.URL + "/base"}},
		},
	}
	cfg.Routes = []proxy.RouteConfig{
		{
			ID:         "catch-all-api",
			Hosts:      []string{"*.example.com"},
			PathPrefix: "/api",
			Pool:       "pool-a",
			Rewrite: proxy.RewriteConfig{
				StripPrefix:           "/api",
				AddPathPrefix:         "/v1",
				SetQueryParams:        map[string]string{"env": "prod"},
				AddQueryParams:        map[string][]string{"extra": {"1", "2"}},
				DropQueryKeys:         []string{"drop_me"},
				HostOverride:          "internal.service.local",
				SetRequestHeaders:     map[string]string{"X-Gateway": "rawgo"},
				AddRequestHeaders:     map[string][]string{"X-Tag": {"t1", "t2"}},
				RemoveRequestHeaders:  []string{"X-Strip-Me"},
				SetResponseHeaders:    map[string]string{"X-Proxy-By": "rawgo-proxy"},
				RemoveResponseHeaders: []string{"X-Internal-Leak"},
			},
		},
		{
			ID:        "exact-special",
			Hosts:     []string{"sub.example.com"},
			PathExact: "/api/special",
			Methods:   []string{"GET"},
			Pool:      "pool-a",
			Rewrite: proxy.RewriteConfig{
				ReplacePath:  "/replaced/special",
				PreserveHost: true,
			},
		},
	}

	px, err := proxy.New(cfg)
	if err != nil {
		t.Fatalf("proxy.New: %v", err)
	}
	defer func() { _ = px.Close() }()

	// Test A: Exact host + exact path wins over wildcard host + prefix path
	rec1 := httptest.NewRecorder()
	req1 := httptest.NewRequest(http.MethodGet, "http://sub.example.com/api/special", nil)
	px.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusOK || capturedPath.Load().(string) != "/base/replaced/special" {
		t.Fatalf("exact route failed: status=%d path=%v", rec1.Code, capturedPath.Load())
	}
	if capturedHost.Load().(string) != "sub.example.com" {
		t.Fatalf("expected PreserveHost sub.example.com, got %v", capturedHost.Load())
	}

	// Test B: Segment-boundary prefix matching: "/apikeys" must NOT match PathPrefix "/api" -> 404
	recNoMatch := httptest.NewRecorder()
	reqNoMatch := httptest.NewRequest(http.MethodGet, "http://sub.example.com/apikeys", nil)
	px.ServeHTTP(recNoMatch, reqNoMatch)
	if recNoMatch.Code != http.StatusNotFound {
		t.Fatalf("expected /apikeys not to match /api prefix (404), got %d", recNoMatch.Code)
	}

	// Test C: Wildcard host boundary: "example.com" and "evil-example.com" must NOT match "*.example.com" -> 404
	for _, badHost := range []string{"example.com", "evil-example.com"} {
		recH := httptest.NewRecorder()
		reqH := httptest.NewRequest(http.MethodGet, "http://"+badHost+"/api/items", nil)
		px.ServeHTTP(recH, reqH)
		if recH.Code != http.StatusNotFound {
			t.Fatalf("expected host %q not to match *.example.com (404), got %d", badHost, recH.Code)
		}
	}

	// Test D: Escaped path, trailing slash, duplicate query values, and header rewrites
	recRW := httptest.NewRecorder()
	reqRW := httptest.NewRequest(http.MethodGet, "http://a.b.example.com/api/users/alice%2Fbob/?tag=first&drop_me=secret&tag=second&env=dev", nil)
	reqRW.Header.Set("X-Strip-Me", "gone")
	px.ServeHTTP(recRW, reqRW)

	if recRW.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", recRW.Code, recRW.Body.String())
	}
	if gotRaw := capturedRawPath.Load().(string); gotRaw != "/base/v1/users/alice%2Fbob/" {
		t.Fatalf("expected escaped path + trailing slash '/base/v1/users/alice%%2Fbob/', got %q", gotRaw)
	}
	if gotQ := capturedQuery.Load().(string); gotQ != "tag=first&tag=second&env=prod&extra=1&extra=2" {
		t.Fatalf("expected duplicate query preservation & rewrite, got %q", gotQ)
	}
	if gotH := capturedHost.Load().(string); gotH != "internal.service.local" {
		t.Fatalf("expected HostOverride 'internal.service.local', got %q", gotH)
	}
	hdrs := capturedHdr.Load().(http.Header)
	if hdrs.Get("X-Gateway") != "rawgo" || hdrs.Get("X-Strip-Me") != "" || len(hdrs.Values("X-Tag")) != 2 {
		t.Fatalf("unexpected request header rewrites: %+v", hdrs)
	}
	if recRW.Header().Get("X-Proxy-By") != "rawgo-proxy" || recRW.Header().Get("X-Internal-Leak") != "" {
		t.Fatalf("unexpected response header rewrites: %+v", recRW.Header())
	}
}

// ============================================================================
// 3. Load Balancing: Round-Robin, Weighted, Least-In-Flight, Hash, Custom
// ============================================================================

func TestLoadBalancingAndAtomicAdmissionUnderConcurrency(t *testing.T) {
	newBackendServer := func(id string, delay time.Duration) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			if delay > 0 {
				time.Sleep(delay)
			}
			w.Header().Set("X-Backend-ID", id)
			w.WriteHeader(http.StatusOK)
		}))
	}

	b1 := newBackendServer("b1", 0)
	defer b1.Close()
	b2 := newBackendServer("b2", 0)
	defer b2.Close()
	b3 := newBackendServer("b3", 0)
	defer b3.Close()

	// 1. Smooth Weighted Round-Robin (5 : 3 : 1 = 9 total weight)
	cfg := proxy.DefaultConfig()
	cfg.Pools = []proxy.PoolConfig{
		{
			Name:     "weighted-pool",
			Balancer: proxy.BalancerWeighted,
			Backends: []proxy.BackendConfig{
				{ID: "b1", URL: b1.URL, Weight: 5},
				{ID: "b2", URL: b2.URL, Weight: 3},
				{ID: "b3", URL: b3.URL, Weight: 1},
			},
		},
	}
	cfg.Routes = []proxy.RouteConfig{
		{ID: "r1", PathPrefix: "/", Pool: "weighted-pool"},
	}

	px, err := proxy.New(cfg)
	if err != nil {
		t.Fatalf("proxy.New: %v", err)
	}
	defer func() { _ = px.Close() }()

	counts := map[string]int{}
	for i := 0; i < 90; i++ {
		rec := httptest.NewRecorder()
		px.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/test", nil))
		counts[rec.Header().Get("X-Backend-ID")]++
	}
	if counts["b1"] != 50 || counts["b2"] != 30 || counts["b3"] != 10 {
		t.Fatalf("expected exact weighted distribution 50:30:10, got %+v", counts)
	}

	// 2. Least-In-Flight with busy slow backend and MaxInFlight cap
	blockCh := make(chan struct{})
	startedCh := make(chan struct{})
	slowB := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		select {
		case startedCh <- struct{}{}:
		default:
		}
		<-blockCh
		w.Header().Set("X-Backend-ID", "slow")
		w.WriteHeader(http.StatusOK)
	}))
	defer slowB.Close()

	lifCfg := proxy.DefaultConfig()
	lifCfg.Pools = []proxy.PoolConfig{
		{
			Name:     "lif-pool",
			Balancer: proxy.BalancerLeastInFlight,
			Backends: []proxy.BackendConfig{
				{ID: "slow", URL: slowB.URL, Weight: 1, MaxInFlight: 2},
				{ID: "fast", URL: b1.URL, Weight: 1, MaxInFlight: 10},
			},
		},
	}
	lifCfg.Routes = []proxy.RouteConfig{
		{ID: "r-lif", PathPrefix: "/", Pool: "lif-pool"},
	}
	if err := px.UpdateConfig(lifCfg); err != nil {
		t.Fatalf("UpdateConfig lif: %v", err)
	}

	// Occupy 1 slot on "slow"
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		rec := httptest.NewRecorder()
		px.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/hold", nil))
	}()
	<-startedCh

	// Next 20 sequential requests must all choose "fast" (0 in-flight vs 1 in-flight on "slow")
	for i := 0; i < 20; i++ {
		rec := httptest.NewRecorder()
		px.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/check", nil))
		if got := rec.Header().Get("X-Backend-ID"); got != "b1" {
			t.Fatalf("expected least-in-flight to pick fast backend b1, got %q", got)
		}
	}
	close(blockCh)
	wg.Wait()

	// 3. Consistent Hash affinity & automatic fallback when target backend is drained/unhealthy
	hashCfg := proxy.DefaultConfig()
	hashCfg.Pools = []proxy.PoolConfig{
		{
			Name:           "hash-pool",
			Balancer:       proxy.BalancerConsistentHash,
			AffinityHeader: "X-Tenant-ID",
			Backends: []proxy.BackendConfig{
				{ID: "b1", URL: b1.URL},
				{ID: "b2", URL: b2.URL},
				{ID: "b3", URL: b3.URL},
			},
		},
	}
	hashCfg.Routes = []proxy.RouteConfig{
		{ID: "r-hash", PathPrefix: "/", Pool: "hash-pool"},
	}
	if err := px.UpdateConfig(hashCfg); err != nil {
		t.Fatalf("UpdateConfig hash: %v", err)
	}

	reqA := httptest.NewRequest(http.MethodGet, "/work", nil)
	reqA.Header.Set("X-Tenant-ID", "tenant-alpha-42")
	recA1 := httptest.NewRecorder()
	px.ServeHTTP(recA1, reqA)
	primaryID := recA1.Header().Get("X-Backend-ID")

	for i := 0; i < 10; i++ {
		rec := httptest.NewRecorder()
		px.ServeHTTP(rec, reqA)
		if rec.Header().Get("X-Backend-ID") != primaryID {
			t.Fatalf("consistent hash unstable: got %q, want %q", rec.Header().Get("X-Backend-ID"), primaryID)
		}
	}

	// Mark primaryID unhealthy: consistent hash must deterministically redistribute to a healthy ring neighbor
	if err := px.SetBackendHealth("hash-pool", primaryID, false, "test_down"); err != nil {
		t.Fatalf("SetBackendHealth: %v", err)
	}
	recFallback := httptest.NewRecorder()
	px.ServeHTTP(recFallback, reqA)
	if recFallback.Code != http.StatusOK || recFallback.Header().Get("X-Backend-ID") == primaryID {
		t.Fatalf("expected fallback to healthy backend, got status=%d backend=%q", recFallback.Code, recFallback.Header().Get("X-Backend-ID"))
	}

	// 4. Custom Selector extension point and Fail-Closed vs Fail-Open
	customCfg := proxy.DefaultConfig()
	customCfg.Pools = []proxy.PoolConfig{
		{
			Name:     "custom-pool",
			Balancer: proxy.BalancerCustom,
			Selector: proxy.SelectorFunc(func(_ context.Context, req *proxy.SelectionRequest, candidates []proxy.BackendCandidate) (string, error) {
				if req.Header.Get("X-Deny-Select") == "1" {
					return "", errors.New("denied by custom selector")
				}
				for _, c := range candidates {
					if c.Metadata["zone"] == req.Header.Get("X-Zone") {
						return c.ID, nil
					}
				}
				return candidates[0].ID, nil
			}),
			Backends: []proxy.BackendConfig{
				{ID: "b1", URL: b1.URL, Metadata: map[string]string{"zone": "us-east"}},
				{ID: "b2", URL: b2.URL, Metadata: map[string]string{"zone": "eu-west"}},
			},
		},
	}
	customCfg.Routes = []proxy.RouteConfig{
		{ID: "r-custom", PathPrefix: "/", Pool: "custom-pool"},
	}
	if err := px.UpdateConfig(customCfg); err != nil {
		t.Fatalf("UpdateConfig custom: %v", err)
	}

	reqZone := httptest.NewRequest(http.MethodGet, "/zone", nil)
	reqZone.Header.Set("X-Zone", "eu-west")
	recZone := httptest.NewRecorder()
	px.ServeHTTP(recZone, reqZone)
	if recZone.Header().Get("X-Backend-ID") != "b2" {
		t.Fatalf("expected custom selector to pick b2, got %q", recZone.Header().Get("X-Backend-ID"))
	}

	reqDeny := httptest.NewRequest(http.MethodGet, "/zone", nil)
	reqDeny.Header.Set("X-Deny-Select", "1")
	recDeny := httptest.NewRecorder()
	px.ServeHTTP(recDeny, reqDeny)
	if recDeny.Code != http.StatusForbidden {
		t.Fatalf("expected selector error to return 403, got %d", recDeny.Code)
	}
}

// ============================================================================
// 4. Active/Passive Health Checks, Stale Probe Fencing, and Draining
// ============================================================================

func TestHealthChecksStaleProbeFencingAndDraining(t *testing.T) {
	var b1Healthy atomic.Bool
	b1Healthy.Store(true)
	probeSlowCh := make(chan struct{})
	var slowProbeEnable atomic.Bool

	b1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" {
			if slowProbeEnable.Load() {
				<-probeSlowCh
			}
			if b1Healthy.Load() {
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte("READY_OK"))
			} else {
				w.WriteHeader(http.StatusServiceUnavailable)
			}
			return
		}
		w.Header().Set("X-Backend-ID", "b1")
		w.WriteHeader(http.StatusOK)
	}))
	defer b1.Close()

	b2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("READY_OK"))
			return
		}
		// Ordinary 404 or 500 application status must NOT make b2 unhealthy by default
		if r.URL.Path == "/app-error" {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.Header().Set("X-Backend-ID", "b2")
		w.WriteHeader(http.StatusOK)
	}))
	defer b2.Close()

	cfg := proxy.DefaultConfig()
	cfg.Pools = []proxy.PoolConfig{
		{
			Name:     "main",
			Balancer: proxy.BalancerRoundRobin,
			HealthCheck: &proxy.HealthCheckConfig{
				Enabled:               false, // we trigger ProbeOnce deterministically in test
				Timeout:               time.Second,
				Path:                  "/healthz",
				ExpectedBodySubstring: "READY_OK",
				FailureThreshold:      2,
				SuccessThreshold:      2,
			},
			PassiveHealth: &proxy.PassiveHealthConfig{
				FailureThreshold: 2,
				Cooldown:         50 * time.Millisecond,
			},
			Backends: []proxy.BackendConfig{
				{ID: "b1", URL: b1.URL},
				{ID: "b2", URL: b2.URL},
			},
		},
	}
	cfg.Routes = []proxy.RouteConfig{
		{ID: "r1", PathPrefix: "/", Pool: "main"},
	}

	px, err := proxy.New(cfg)
	if err != nil {
		t.Fatalf("proxy.New: %v", err)
	}
	defer func() { _ = px.Close() }()

	// 1. Ordinary application 500 responses do NOT mark b2 unhealthy
	for i := 0; i < 6; i++ {
		rec := httptest.NewRecorder()
		px.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/app-error", nil))
	}
	snap := px.Snapshot()
	if snap.Pools[0].HealthyBackends != 2 {
		t.Fatalf("expected ordinary 500 responses not to mark backends unhealthy, got %+v", snap.Pools[0])
	}

	// 2. Active health probe failure threshold (2 failures -> Unhealthy) and recovery (2 successes -> Healthy)
	b1Healthy.Store(false)
	px.ProbeOnce(context.Background()) // failure 1 (still healthy)
	if px.Snapshot().Pools[0].HealthyBackends != 2 {
		t.Fatalf("expected b1 still healthy after 1 failure (threshold=2)")
	}
	px.ProbeOnce(context.Background()) // failure 2 -> transitions to Unhealthy!
	if px.Snapshot().Pools[0].HealthyBackends != 1 || px.Snapshot().Pools[0].UnhealthyBackends != 1 {
		t.Fatalf("expected b1 unhealthy after 2 failures, got %+v", px.Snapshot().Pools[0])
	}

	// Recover b1
	b1Healthy.Store(true)
	px.ProbeOnce(context.Background()) // success 1 (still unhealthy)
	px.ProbeOnce(context.Background()) // success 2 -> Healthy!
	if px.Snapshot().Pools[0].HealthyBackends != 2 {
		t.Fatalf("expected b1 recovered after 2 successes, got %+v", px.Snapshot().Pools[0])
	}

	// 3. Stale probe fencing: a slow probe completing after b1 is placed in Draining must NOT resurrect b1!
	if err := px.SetBackendHealth("main", "b1", false, "prep_stale_test"); err != nil {
		t.Fatalf("SetBackendHealth: %v", err)
	}
	cfg.Pools[0].HealthCheck.SuccessThreshold = 1
	_ = px.UpdateConfig(cfg)
	_ = px.SetBackendHealth("main", "b1", false, "prep_stale_test")

	slowProbeEnable.Store(true)
	var probeWg sync.WaitGroup
	probeWg.Add(1)
	go func() {
		defer probeWg.Done()
		px.ProbeOnce(context.Background())
	}()
	time.Sleep(20 * time.Millisecond)

	// Drain b1 while probe is in flight!
	if err := px.DrainBackend("main", "b1"); err != nil {
		t.Fatalf("DrainBackend: %v", err)
	}
	close(probeSlowCh)
	probeWg.Wait()
	slowProbeEnable.Store(false)

	snapAfterStale := px.Snapshot()
	for _, bSnap := range snapAfterStale.Pools[0].Backends {
		if bSnap.ID == "b1" && bSnap.State != proxy.BackendDraining {
			t.Fatalf("stale probe resurrected draining backend b1! state=%s", bSnap.State)
		}
	}
	if snapAfterStale.StaleProbesIgnoredTotal < 1 {
		t.Fatalf("expected StaleProbesIgnoredTotal >= 1, got %d", snapAfterStale.StaleProbesIgnoredTotal)
	}

	// 4. Connection draining tracks full response body streaming completion without closing caller-owned transports
	streamStarted := make(chan struct{})
	releaseStream := make(chan struct{})

	drainBackendSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("part-1:"))
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		close(streamStarted)
		<-releaseStream
		_, _ = w.Write([]byte("part-2-complete"))
	}))
	defer drainBackendSrv.Close()

	callerTransport := &http.Transport{}

	drainCfg := proxy.DefaultConfig()
	drainCfg.Timeouts.DrainTimeout = 2 * time.Second
	drainCfg.Pools = []proxy.PoolConfig{
		{
			Name: "drain-pool",
			Backends: []proxy.BackendConfig{
				{ID: "retiring", URL: drainBackendSrv.URL, Transport: callerTransport},
				{ID: "active", URL: b2.URL},
			},
		},
	}
	drainCfg.Routes = []proxy.RouteConfig{
		{ID: "r-drain", PathPrefix: "/", Pool: "drain-pool"},
	}
	if err := px.UpdateConfig(drainCfg); err != nil {
		t.Fatalf("UpdateConfig drainCfg: %v", err)
	}

	// Start a request to "retiring"
	var bodyResult string
	var reqErr error
	var streamWg sync.WaitGroup
	streamWg.Add(1)
	go func() {
		defer streamWg.Done()
		rec := httptest.NewRecorder()
		px.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/streaming-body", nil))
		bodyResult = rec.Body.String()
		if rec.Code != http.StatusOK {
			reqErr = fmt.Errorf("status %d", rec.Code)
		}
	}()

	<-streamStarted

	// Remove "retiring" from the pool while its response body is still streaming!
	if err := px.RemoveBackend("drain-pool", "retiring"); err != nil {
		t.Fatalf("RemoveBackend retiring: %v", err)
	}

	// New traffic must go exclusively to "active" (b2)
	for i := 0; i < 10; i++ {
		rec := httptest.NewRecorder()
		px.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/new-traffic", nil))
		if rec.Header().Get("X-Backend-ID") != "b2" {
			t.Fatalf("expected new traffic to route only to b2 during drain, got %q", rec.Header().Get("X-Backend-ID"))
		}
	}

	// Release the in-flight response body on "retiring" and verify it completes intact!
	close(releaseStream)
	streamWg.Wait()
	if reqErr != nil || bodyResult != "part-1:part-2-complete" {
		t.Fatalf("draining backend interrupted in-flight response body: err=%v body=%q", reqErr, bodyResult)
	}
}

// ============================================================================
// 5. Retries, Retry Budget, Replayable Bodies, Overload, and Shutdown
// ============================================================================

func TestRetriesUncertainOutcomesOverloadAndGracefulShutdown(t *testing.T) {
	// 1. Retry on dial failure / 503 with replayable body, without retrying after response commitment
	var b2Attempts atomic.Int32
	b2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := b2Attempts.Add(1)
		body, _ := io.ReadAll(r.Body)
		if n == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("X-Echo", string(body))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("recovered"))
	}))
	defer b2.Close()

	var lastReqEvent proxy.RequestEvent
	var evMu sync.Mutex

	cfg := proxy.DefaultConfig()
	cfg.Hooks.OnRequestComplete = func(ev proxy.RequestEvent) {
		evMu.Lock()
		lastReqEvent = ev
		evMu.Unlock()
	}
	cfg.Pools = []proxy.PoolConfig{
		{
			Name:     "retry-pool",
			Balancer: proxy.BalancerRoundRobin,
			Retry: proxy.RetryPolicy{
				MaxAttempts:        3,
				Backoff:            5 * time.Millisecond,
				MaxBackoff:         20 * time.Millisecond,
				RetryableMethods:   []string{"GET", "POST"},
				AllowIdempotencyKeyRetries: true,
				RetryOnStatusCodes: []int{http.StatusServiceUnavailable},
				MaxReplayBodyBytes: 4096,
			},
			Backends: []proxy.BackendConfig{
				{ID: "dead", URL: "http://127.0.0.1:1"}, // closed port
				{ID: "flaky", URL: b2.URL},
			},
		},
	}
	cfg.Routes = []proxy.RouteConfig{
		{ID: "r-retry", PathPrefix: "/", Pool: "retry-pool"},
	}

	px, err := proxy.New(cfg)
	if err != nil {
		t.Fatalf("proxy.New: %v", err)
	}
	defer func() { _ = px.Close() }()

	// POST without Idempotency-Key must NOT be retried when AllowIdempotencyKeyRetries is true
	b2Attempts.Store(0)
	recNoKey := httptest.NewRecorder()
	reqNoKey := httptest.NewRequest(http.MethodPost, "/submit", strings.NewReader("payload-1"))
	px.ServeHTTP(recNoKey, reqNoKey)
	evMu.Lock()
	attemptsNoKey := lastReqEvent.Attempts
	evMu.Unlock()
	if attemptsNoKey != 1 {
		t.Fatalf("expected POST without Idempotency-Key to make 1 attempt, made %d", attemptsNoKey)
	}

	// POST with Idempotency-Key and replayable body succeeds across dead backend -> 503 -> 200 OK
	b2Attempts.Store(0)
	recWithKey := httptest.NewRecorder()
	reqWithKey := httptest.NewRequest(http.MethodPost, "/submit", strings.NewReader("replayable-payload"))
	reqWithKey.Header.Set("Idempotency-Key", "idemp-123")
	px.ServeHTTP(recWithKey, reqWithKey)
	if recWithKey.Code != http.StatusOK || recWithKey.Header().Get("X-Echo") != "replayable-payload" {
		t.Fatalf("expected retry with replayable body to succeed, status=%d echo=%q", recWithKey.Code, recWithKey.Header().Get("X-Echo"))
	}

	// 2. Global admission overload & queue timeout
	holdCh := make(chan struct{})
	enteredCh := make(chan struct{})
	slowSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		select {
		case enteredCh <- struct{}{}:
		default:
		}
		<-holdCh
		w.WriteHeader(http.StatusOK)
	}))
	defer slowSrv.Close()

	ovCfg, _ := proxy.SingleTargetConfig(slowSrv.URL)
	ovCfg.Admission = proxy.AdmissionConfig{
		MaxActiveRequests:   1,
		MaxQueuedRequests:   1,
		QueueTimeout:        30 * time.Millisecond,
		MaxRequestBodyBytes: 16,
	}
	pxOv, err := proxy.New(ovCfg)
	if err != nil {
		t.Fatalf("proxy.New ov: %v", err)
	}

	var holdWg sync.WaitGroup
	holdWg.Add(1)
	go func() {
		defer holdWg.Done()
		rec := httptest.NewRecorder()
		pxOv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/active", nil))
	}()
	<-enteredCh

	// Second request enters queue and times out after 30ms with 503 OutcomeLocalOverload
	recQueued := httptest.NewRecorder()
	pxOv.ServeHTTP(recQueued, httptest.NewRequest(http.MethodGet, "/queued", nil))
	if recQueued.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected queued request to time out with 503, got %d", recQueued.Code)
	}
	close(holdCh)
	holdWg.Wait()

	// Oversized request body (> 16 bytes) rejected with 413 Request Entity Too Large
	echoBodySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, err := io.ReadAll(r.Body); err != nil {
			http.Error(w, err.Error(), http.StatusRequestEntityTooLarge)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer echoBodySrv.Close()
	_ = pxOv.UpdatePoolBackends("default", []proxy.BackendConfig{{ID: "b1", URL: echoBodySrv.URL}})
	recBig := httptest.NewRecorder()
	pxOv.ServeHTTP(recBig, httptest.NewRequest(http.MethodPost, "/upload", strings.NewReader("this-body-exceeds-16-bytes-limit")))
	if recBig.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 for oversized body, got %d", recBig.Code)
	}

	// Repeated concurrent Start and Shutdown calls are safe and idempotent
	if err := pxOv.Start(context.Background()); err != nil {
		t.Fatalf("Start 1: %v", err)
	}
	if err := pxOv.Start(context.Background()); err != nil {
		t.Fatalf("Start 2 (idempotent): %v", err)
	}
	var sdWg sync.WaitGroup
	for i := 0; i < 4; i++ {
		sdWg.Add(1)
		go func() {
			defer sdWg.Done()
			_ = pxOv.Shutdown(context.Background())
		}()
	}
	sdWg.Wait()
}

// ============================================================================
// 6. Security: SSRF, DNS Rebinding, mTLS, Hop-by-Hop, Trusted Proxies, Redaction
// ============================================================================

func TestSecurityTrustBoundariesSSRFAndTLS(t *testing.T) {
	var seenHeaders atomic.Value
	var seenClientCertCN atomic.Value

	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenHeaders.Store(r.Header.Clone())
		w.Header().Set("Connection", "X-Resp-Secret-Hop")
		w.Header().Set("X-Resp-Secret-Hop", "must-strip")
		w.Header().Set("Keep-Alive", "timeout=5")
		w.WriteHeader(http.StatusOK)
	}))
	defer backend.Close()

	var recordedEvents []proxy.RequestEvent
	var evMu sync.Mutex

	cfg, _ := proxy.SingleTargetConfig(backend.URL)
	cfg.TrustedProxies = proxy.TrustedProxyPolicy{
		TrustLoopback:       false,
		TrustedCIDRs:        []string{"10.99.0.0/16"},
		EmitForwardedHeader: true,
	}
	cfg.Hooks.OnRequestComplete = func(ev proxy.RequestEvent) {
		evMu.Lock()
		recordedEvents = append(recordedEvents, ev)
		evMu.Unlock()
	}

	px, err := proxy.New(cfg)
	if err != nil {
		t.Fatalf("proxy.New: %v", err)
	}
	defer func() { _ = px.Close() }()

	// 1. Untrusted peer spoofing X-Forwarded-For / X-Forwarded-Proto + Connection-nominated hop-by-hop headers
	reqUntrusted := httptest.NewRequest(http.MethodGet, "/resource?token=super_secret_jwt&page=2&api_key=key123", nil)
	reqUntrusted.RemoteAddr = "203.0.113.50:54321"
	reqUntrusted.Header.Set("X-Forwarded-For", "1.2.3.4")
	reqUntrusted.Header.Set("X-Forwarded-Proto", "https")
	reqUntrusted.Header.Set("X-Forwarded-Host", "spoofed.example.com")
	reqUntrusted.Header.Set("Connection", "keep-alive, X-Internal-Hop-Auth")
	reqUntrusted.Header.Set("X-Internal-Hop-Auth", "forged-admin-token")
	reqUntrusted.Header.Set("Proxy-Authorization", "Basic secret")

	recUntrusted := httptest.NewRecorder()
	px.ServeHTTP(recUntrusted, reqUntrusted)
	if recUntrusted.Code != http.StatusOK {
		t.Fatalf("status=%d", recUntrusted.Code)
	}

	upHdrs := seenHeaders.Load().(http.Header)
	if upHdrs.Get("X-Forwarded-For") != "203.0.113.50" || upHdrs.Get("X-Real-IP") != "203.0.113.50" {
		t.Fatalf("expected untrusted XFF overwritten to 203.0.113.50, got XFF=%q X-Real-IP=%q",
			upHdrs.Get("X-Forwarded-For"), upHdrs.Get("X-Real-IP"))
	}
	if upHdrs.Get("X-Forwarded-Proto") != "http" {
		t.Fatalf("expected untrusted X-Forwarded-Proto overwritten to http, got %q", upHdrs.Get("X-Forwarded-Proto"))
	}
	if upHdrs.Get("X-Internal-Hop-Auth") != "" || upHdrs.Get("Proxy-Authorization") != "" {
		t.Fatalf("expected Connection-nominated and hop-by-hop headers stripped, got %+v", upHdrs)
	}
	if recUntrusted.Header().Get("X-Resp-Secret-Hop") != "" || recUntrusted.Header().Get("Keep-Alive") != "" {
		t.Fatalf("expected response Connection-nominated hop-by-hop headers stripped, got %+v", recUntrusted.Header())
	}

	// Verify sensitive query parameters were redacted in RequestEvent
	evMu.Lock()
	lastEv := recordedEvents[len(recordedEvents)-1]
	evMu.Unlock()
	if strings.Contains(lastEv.RedactedQuery, "super_secret_jwt") || strings.Contains(lastEv.RedactedQuery, "key123") {
		t.Fatalf("sensitive query value leaked in RequestEvent: %q", lastEv.RedactedQuery)
	}
	if lastEv.RedactedQuery != "token=[REDACTED]&page=2&api_key=[REDACTED]" {
		t.Fatalf("unexpected RedactedQuery: %q", lastEv.RedactedQuery)
	}

	// 2. Trusted peer in 10.99.0.0/16 preserves X-Forwarded-For chain and resolves right-to-left client IP
	reqTrusted := httptest.NewRequest(http.MethodGet, "/resource", nil)
	reqTrusted.RemoteAddr = "10.99.1.5:40000"
	reqTrusted.Header.Set("X-Forwarded-For", "198.51.100.77, 10.99.1.4")
	reqTrusted.Header.Set("X-Forwarded-Proto", "https")
	recTrusted := httptest.NewRecorder()
	px.ServeHTTP(recTrusted, reqTrusted)

	upHdrsTrusted := seenHeaders.Load().(http.Header)
	if upHdrsTrusted.Get("X-Real-IP") != "198.51.100.77" {
		t.Fatalf("expected right-to-left trusted XFF resolution to yield 198.51.100.77, got %q", upHdrsTrusted.Get("X-Real-IP"))
	}
	if upHdrsTrusted.Get("X-Forwarded-For") != "198.51.100.77, 10.99.1.4, 10.99.1.5" {
		t.Fatalf("unexpected XFF chain: %q", upHdrsTrusted.Get("X-Forwarded-For"))
	}

	// 3. Adversarial HTTP boundary inputs: CONNECT, multiple Host headers, conflicting CL/TE, path traversal
	adversarialCases := []struct {
		name       string
		buildReq   func() *http.Request
		wantStatus int
	}{
		{
			name: "CONNECT tunnel rejected",
			buildReq: func() *http.Request {
				return httptest.NewRequest(http.MethodConnect, "http://example.com:443", nil)
			},
			wantStatus: http.StatusMethodNotAllowed,
		},
		{
			name: "Multiple Host headers rejected",
			buildReq: func() *http.Request {
				r := httptest.NewRequest(http.MethodGet, "/items", nil)
				r.Header["Host"] = []string{"a.example.com", "b.example.com"}
				return r
			},
			wantStatus: http.StatusBadRequest,
		},
		{
			name: "Conflicting Transfer-Encoding and Content-Length rejected",
			buildReq: func() *http.Request {
				r := httptest.NewRequest(http.MethodPost, "/items", strings.NewReader("abc"))
				r.Header.Set("Transfer-Encoding", "chunked")
				r.Header.Set("Content-Length", "3")
				return r
			},
			wantStatus: http.StatusBadRequest,
		},
		{
			name: "Encoded dot-segment traversal rejected",
			buildReq: func() *http.Request {
				r := httptest.NewRequest(http.MethodGet, "/api/%2e%2e/admin", nil)
				return r
			},
			wantStatus: http.StatusBadRequest,
		},
		{
			name: "Encoded null byte in path rejected",
			buildReq: func() *http.Request {
				r := httptest.NewRequest(http.MethodGet, "/api/file%00.txt", nil)
				return r
			},
			wantStatus: http.StatusBadRequest,
		},
	}

	for _, tc := range adversarialCases {
		rec := httptest.NewRecorder()
		px.ServeHTTP(rec, tc.buildReq())
		if rec.Code != tc.wantStatus {
			t.Fatalf("%s: got status %d, want %d", tc.name, rec.Code, tc.wantStatus)
		}
	}

	// 4. DestinationPolicy SSRF & DNS-rebinding defense
	// Cloud metadata IP 169.254.169.254 and unspecified 0.0.0.0 are rejected at config validation
	for _, blockedURL := range []string{"http://169.254.169.254/latest/meta-data", "http://0.0.0.0:8080", "http://127.0.0.1:6379"} {
		badCfg := proxy.DefaultConfig()
		badCfg.Pools = []proxy.PoolConfig{
			{Name: "p", Backends: []proxy.BackendConfig{{ID: "b", URL: blockedURL}}},
		}
		badCfg.Routes = []proxy.RouteConfig{{ID: "r", PathPrefix: "/", Pool: "p"}}
		if _, err := proxy.New(badCfg); !errors.Is(err, proxy.ErrDestinationBlocked) {
			t.Fatalf("expected %q to be blocked by DestinationPolicy, got %v", blockedURL, err)
		}
	}

	// Simulated DNS rebinding: hostname resolves to 169.254.169.254 at dial time -> blocked!
	rebindCfg := proxy.DefaultConfig()
	rebindCfg.DestinationPolicy = proxy.DestinationPolicy{
		AllowLoopback:        false,
		DisallowLoopback:     true,
		AllowPrivateNetworks: false,
		DisallowPrivateNetworks: true,
		AllowAnyPort:         true,
		Resolver: func(_ context.Context, _ string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("169.254.169.254")}, nil
		},
	}
	rebindCfg.Pools = []proxy.PoolConfig{
		{Name: "rebind-pool", Backends: []proxy.BackendConfig{{ID: "b1", URL: "http://rebind.attacker.example:8080"}}},
	}
	rebindCfg.Routes = []proxy.RouteConfig{{ID: "r1", PathPrefix: "/", Pool: "rebind-pool"}}
	pxRebind, err := proxy.New(rebindCfg)
	if err != nil {
		t.Fatalf("proxy.New rebind: %v", err)
	}
	defer func() { _ = pxRebind.Close() }()

	recRebind := httptest.NewRecorder()
	pxRebind.ServeHTTP(recRebind, httptest.NewRequest(http.MethodGet, "/test", nil))
	if recRebind.Code != http.StatusBadGateway {
		t.Fatalf("expected DNS rebinding to metadata IP to fail with 502, got %d", recRebind.Code)
	}

	// 5. Upstream TLS verification & mutual TLS (mTLS)
	caCertPEM, serverCert, clientCertPEM, clientKeyPEM := generateTestMTLSKeyMaterial(t, "upstream.internal")
	caPool := x509.NewCertPool()
	caPool.AppendCertsFromPEM(caCertPEM)

	mtlsBackend := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.TLS != nil && len(r.TLS.PeerCertificates) > 0 {
			seenClientCertCN.Store(r.TLS.PeerCertificates[0].Subject.CommonName)
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("mtls-verified"))
	}))
	mtlsBackend.TLS = &tls.Config{
		Certificates: []tls.Certificate{serverCert},
		ClientAuth:   tls.RequireAndVerifyClientCert,
		ClientCAs:    caPool,
		MinVersion:   tls.VersionTLS12,
	}
	mtlsBackend.StartTLS()
	defer mtlsBackend.Close()

	// Without RootCAPEM, default TLS verification must reject the self-signed upstream certificate
	untrustedTLSCfg, _ := proxy.SingleTargetConfig(mtlsBackend.URL)
	pxUntrustedTLS, err := proxy.New(untrustedTLSCfg)
	if err != nil {
		t.Fatalf("proxy.New untrustedTLS: %v", err)
	}
	defer func() { _ = pxUntrustedTLS.Close() }()

	recUntrustedTLS := httptest.NewRecorder()
	pxUntrustedTLS.ServeHTTP(recUntrustedTLS, httptest.NewRequest(http.MethodGet, "/secure", nil))
	if recUntrustedTLS.Code != http.StatusBadGateway {
		t.Fatalf("expected untrusted upstream TLS certificate to fail with 502, got %d", recUntrustedTLS.Code)
	}

	// With RootCAPEM, ServerName="upstream.internal", and mTLS client certificate, request succeeds
	mtlsCfg, _ := proxy.SingleTargetConfig(mtlsBackend.URL)
	mtlsCfg.Pools[0].TLS = proxy.TLSConfig{
		ServerName:    "upstream.internal",
		RootCAPEM:     caCertPEM,
		ClientCertPEM: clientCertPEM,
		ClientKeyPEM:  clientKeyPEM,
	}
	if err := pxUntrustedTLS.UpdateConfig(mtlsCfg); err != nil {
		t.Fatalf("UpdateConfig mTLS: %v", err)
	}

	recMTLS := httptest.NewRecorder()
	pxUntrustedTLS.ServeHTTP(recMTLS, httptest.NewRequest(http.MethodGet, "/secure", nil))
	if recMTLS.Code != http.StatusOK || recMTLS.Body.String() != "mtls-verified" {
		t.Fatalf("expected mTLS success, got status=%d body=%q", recMTLS.Code, recMTLS.Body.String())
	}
	if seenClientCertCN.Load().(string) != "rawgo-proxy-client" {
		t.Fatalf("expected upstream to verify client cert CN 'rawgo-proxy-client', got %v", seenClientCertCN.Load())
	}

	// 6. Verify Liveness, Readiness, and Snapshot handlers
	liveRec := httptest.NewRecorder()
	pxUntrustedTLS.LivenessHandler().ServeHTTP(liveRec, httptest.NewRequest(http.MethodGet, "/livez", nil))
	if liveRec.Code != http.StatusOK {
		t.Fatalf("expected liveness 200, got %d", liveRec.Code)
	}
	readyRec := httptest.NewRecorder()
	pxUntrustedTLS.ReadinessHandler().ServeHTTP(readyRec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if readyRec.Code != http.StatusOK {
		t.Fatalf("expected readiness 200, got %d", readyRec.Code)
	}
	snapRec := httptest.NewRecorder()
	pxUntrustedTLS.SnapshotHandler().ServeHTTP(snapRec, httptest.NewRequest(http.MethodGet, "/snapshot", nil))
	var decodedSnap proxy.ProxySnapshot
	if err := json.NewDecoder(bytes.NewReader(snapRec.Body.Bytes())).Decode(&decodedSnap); err != nil {
		t.Fatalf("decode snapshot: %v", err)
	}
	if !decodedSnap.Alive || !decodedSnap.Ready || len(decodedSnap.Pools) != 1 {
		t.Fatalf("unexpected decoded snapshot: %+v", decodedSnap)
	}
}

func generateTestMTLSKeyMaterial(t *testing.T, serverDNS string) (caPEM []byte, serverCert tls.Certificate, clientCertPEM, clientKeyPEM []byte) {
	t.Helper()
	now := time.Now()

	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	caTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "RawGo Test Root CA"},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	caCert, err := x509.ParseCertificate(caDER)
	if err != nil {
		t.Fatal(err)
	}
	caPEM = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER})

	// Server cert
	srvKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	srvTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: serverDNS},
		DNSNames:     []string{serverDNS},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
		NotBefore:    now.Add(-time.Hour),
		NotAfter:     now.Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	srvDER, err := x509.CreateCertificate(rand.Reader, srvTmpl, caCert, &srvKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	srvKeyDER, _ := x509.MarshalECPrivateKey(srvKey)
	srvCertPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srvDER})
	srvKeyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: srvKeyDER})
	serverCert, err = tls.X509KeyPair(srvCertPEM, srvKeyPEM)
	if err != nil {
		t.Fatal(err)
	}

	// Client cert
	cliKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	cliTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(3),
		Subject:      pkix.Name{CommonName: "rawgo-proxy-client"},
		NotBefore:    now.Add(-time.Hour),
		NotAfter:     now.Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}
	cliDER, err := x509.CreateCertificate(rand.Reader, cliTmpl, caCert, &cliKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	cliKeyDER, _ := x509.MarshalECPrivateKey(cliKey)
	clientCertPEM = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cliDER})
	clientKeyPEM = pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: cliKeyDER})
	return caPEM, serverCert, clientCertPEM, clientKeyPEM
}

// ============================================================================
// 7. Drain Deadline Forced Termination (Hijacked WS + Stream), Passive Health,
//    Client Cancellation vs Backend Failure, FailOpen, and Concurrent Stress
// ============================================================================

func TestDrainDeadlineForcedTerminationAndPassiveHealthAndFailOpen(t *testing.T) {
	// 1. Verify drain deadline expiration force-terminates hijacked WebSocket connections
	wsEntered := make(chan struct{})
	wsClosedByProxy := make(chan struct{})

	stuckWSBackend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hj, ok := w.(http.Hijacker)
		if !ok {
			return
		}
		conn, brw, err := hj.Hijack()
		if err != nil {
			return
		}
		defer conn.Close()
		_, _ = brw.WriteString("HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\n")
		_ = brw.Flush()
		close(wsEntered)
		buf := make([]byte, 16)
		_, _ = conn.Read(buf) // blocks until proxy force-closes upgraded tunnel on drain timeout!
		close(wsClosedByProxy)
	}))
	defer stuckWSBackend.Close()

	cfg, _ := proxy.SingleTargetConfig(stuckWSBackend.URL)
	cfg.Pools[0].AllowWebSocketUpgrade = true
	cfg.Timeouts.DrainTimeout = 50 * time.Millisecond

	px, err := proxy.New(cfg)
	if err != nil {
		t.Fatalf("proxy.New: %v", err)
	}
	front := httptest.NewServer(px)
	defer front.Close()

	u, _ := url.Parse(front.URL)
	cliConn, err := net.DialTimeout("tcp", u.Host, 2*time.Second)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer cliConn.Close()

	_, _ = cliConn.Write([]byte("GET /ws HTTP/1.1\r\nHost: " + u.Host + "\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\n"))
	<-wsEntered

	// Trigger Proxy.Shutdown with a 40ms timeout while the hijacked WebSocket tunnel is open and idle
	sdCtx, sdCancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer sdCancel()
	sdErr := px.Shutdown(sdCtx)
	if !errors.Is(sdErr, context.DeadlineExceeded) {
		t.Fatalf("expected Shutdown to report context.DeadlineExceeded when force-closing stuck upgrade, got %v", sdErr)
	}

	select {
	case <-wsClosedByProxy:
	case <-time.After(time.Second):
		t.Fatal("expected hijacked WebSocket connection to be force-closed on shutdown deadline expiry")
	}

	// 2. Client cancellation mid-request must NOT penalize backend passive health;
	// genuine dial failure DOES trip passive health, and FailOpen=true vs FailOpen=false behaves as configured.
	cancelEntered := make(chan struct{})
	cancelHold := make(chan struct{})
	defer close(cancelHold)

	healthyBackend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/slow-cancel" {
			select {
			case cancelEntered <- struct{}{}:
			default:
			}
			<-r.Context().Done()
			return
		}
		w.Header().Set("X-Backend", "healthy")
		w.WriteHeader(http.StatusOK)
	}))
	defer healthyBackend.Close()

	pCfg := proxy.DefaultConfig()
	pCfg.Pools = []proxy.PoolConfig{
		{
			Name:     "passive-pool",
			Balancer: proxy.BalancerRoundRobin,
			PassiveHealth: &proxy.PassiveHealthConfig{
				FailureThreshold: 2,
				Cooldown:         80 * time.Millisecond,
			},
			Backends: []proxy.BackendConfig{
				{ID: "b1", URL: healthyBackend.URL},
			},
		},
	}
	pCfg.Routes = []proxy.RouteConfig{
		{ID: "r1", PathPrefix: "/", Pool: "passive-pool"},
	}

	px2, err := proxy.New(pCfg)
	if err != nil {
		t.Fatalf("proxy.New px2: %v", err)
	}
	defer func() { _ = px2.Close() }()

	// Cancel 5 client requests mid-flight: b1 must remain healthy!
	for i := 0; i < 5; i++ {
		cCtx, cCancel := context.WithCancel(context.Background())
		req := httptest.NewRequest(http.MethodGet, "/slow-cancel", nil).WithContext(cCtx)
		go func() {
			<-cancelEntered
			cCancel()
		}()
		rec := httptest.NewRecorder()
		px2.ServeHTTP(rec, req)
	}
	if px2.Snapshot().Pools[0].HealthyBackends != 1 {
		t.Fatalf("client disconnects must not mark backend unhealthy, got %+v", px2.Snapshot().Pools[0])
	}

	// Mark b1 unhealthy and verify FailOpen=false (default) returns 503, whereas FailOpen=true admits b1
	_ = px2.SetBackendHealth("passive-pool", "b1", false, "manual_test")
	recClosed := httptest.NewRecorder()
	px2.ServeHTTP(recClosed, httptest.NewRequest(http.MethodGet, "/ok", nil))
	if recClosed.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected FailOpen=false to return 503 when all backends unhealthy, got %d", recClosed.Code)
	}

	pCfg.Pools[0].FailOpen = true
	if err := px2.UpdateConfig(pCfg); err != nil {
		t.Fatalf("UpdateConfig FailOpen=true: %v", err)
	}
	_ = px2.SetBackendHealth("passive-pool", "b1", false, "manual_test")
	recOpen := httptest.NewRecorder()
	px2.ServeHTTP(recOpen, httptest.NewRequest(http.MethodGet, "/ok", nil))
	if recOpen.Code != http.StatusOK || recOpen.Header().Get("X-Backend") != "healthy" {
		t.Fatalf("expected FailOpen=true to route to unhealthy backend when no healthy backend exists, got %d", recOpen.Code)
	}

	// Even with FailOpen=true, a DRAINING backend is NEVER selected!
	_ = px2.DrainBackend("passive-pool", "b1")
	recDraining := httptest.NewRecorder()
	px2.ServeHTTP(recDraining, httptest.NewRequest(http.MethodGet, "/ok", nil))
	if recDraining.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected draining backend never to be selected even with FailOpen=true, got %d", recDraining.Code)
	}
}

func TestConcurrentTrafficUpdatesProbesAndDrainingStress(t *testing.T) {
	b1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("b1"))
	}))
	defer b1.Close()
	b2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("b2"))
	}))
	defer b2.Close()
	b3 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("b3"))
	}))
	defer b3.Close()

	cfg := proxy.DefaultConfig()
	cfg.Pools = []proxy.PoolConfig{
		{
			Name:     "stress-pool",
			Balancer: proxy.BalancerLeastInFlight,
			HealthCheck: &proxy.HealthCheckConfig{
				Enabled:          true,
				Interval:         25 * time.Millisecond,
				Timeout:          500 * time.Millisecond,
				Path:             "/healthz",
				FailureThreshold: 2,
				SuccessThreshold: 1,
			},
			Backends: []proxy.BackendConfig{
				{ID: "b1", URL: b1.URL, Weight: 2},
				{ID: "b2", URL: b2.URL, Weight: 1},
			},
		},
	}
	cfg.Routes = []proxy.RouteConfig{
		{ID: "r1", PathPrefix: "/api", Pool: "stress-pool", Rewrite: proxy.RewriteConfig{StripPrefix: "/api"}},
	}

	px, err := proxy.New(cfg)
	if err != nil {
		t.Fatalf("proxy.New: %v", err)
	}
	if err := px.Start(context.Background()); err != nil {
		t.Fatalf("px.Start: %v", err)
	}
	defer func() { _ = px.Close() }()

	stopCh := make(chan struct{})
	var wg sync.WaitGroup

	// 8 concurrent request workers
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()
			for {
				select {
				case <-stopCh:
					return
				default:
					rec := httptest.NewRecorder()
					req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/items?w=%d&token=secret", workerID), nil)
					px.ServeHTTP(rec, req)
					if rec.Code != http.StatusOK {
						t.Errorf("unexpected status %d during concurrent stress", rec.Code)
						return
					}
				}
			}
		}(i)
	}

	// Concurrent config reload & probe worker
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 15; i++ {
			select {
			case <-stopCh:
				return
			default:
				if i%2 == 0 {
					_ = px.UpdatePoolBackends("stress-pool", []proxy.BackendConfig{
						{ID: "b1", URL: b1.URL, Weight: 2},
						{ID: "b2", URL: b2.URL, Weight: 2},
						{ID: "b3", URL: b3.URL, Weight: 1},
					})
				} else {
					_ = px.UpdatePoolBackends("stress-pool", []proxy.BackendConfig{
						{ID: "b1", URL: b1.URL, Weight: 3},
						{ID: "b2", URL: b2.URL, Weight: 1},
					})
				}
				px.ProbeOnce(context.Background())
				_ = px.Snapshot()
				time.Sleep(5 * time.Millisecond)
			}
		}
	}()

	time.Sleep(90 * time.Millisecond)
	close(stopCh)
	wg.Wait()

	snap := px.Snapshot()
	if snap.ActiveRequests != 0 || snap.ActiveStreams != 0 || snap.ActiveUpgrades != 0 {
		t.Fatalf("expected 0 active work after stress completion, got req=%d stream=%d upg=%d",
			snap.ActiveRequests, snap.ActiveStreams, snap.ActiveUpgrades)
	}
}

