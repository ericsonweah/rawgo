package proxy_test

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/proxy"
)

// ============================================================================
// Fuzz Campaigns
// ============================================================================

func FuzzRouteMatchAndRewrite(f *testing.F) {
	f.Add("GET", "api.example.com", "/api/v1/users/123", "tag=a&tag=b&token=sec123", "val1")
	f.Add("POST", "sub.example.com:8080", "/api/v1/items%2F42/", "a=1&drop=x", "header-val")
	f.Add("GET", "evil.com", "/api/../admin", "secret=abc", "bad\r\nInjected: 1")
	f.Add("CONNECT", "127.0.0.1", "/%00null", "password=p", "v")

	var outPath, outHost string
	dummyTransport := roundTripperFunc(func(r *http.Request) (*http.Response, error) {
		outPath = r.URL.Path
		outHost = r.URL.Host
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader("ok")),
			Request:    r,
		}, nil
	})

	cfg := proxy.DefaultConfig()
	cfg.Pools = []proxy.PoolConfig{
		{
			Name: "p1",
			Backends: []proxy.BackendConfig{
				{ID: "b1", URL: "http://127.0.0.1:18080/base", Transport: dummyTransport},
			},
		},
	}
	cfg.Routes = []proxy.RouteConfig{
		{
			ID:         "r1",
			Hosts:      []string{"*.example.com", "api.example.com"},
			PathPrefix: "/api",
			Pool:       "p1",
			Rewrite: proxy.RewriteConfig{
				StripPrefix:   "/api",
				AddPathPrefix: "/v2",
				DropQueryKeys: []string{"drop"},
			},
		},
	}
	px, err := proxy.New(cfg)
	if err != nil {
		f.Fatalf("proxy.New: %v", err)
	}
	defer func() { _ = px.Close() }()

	f.Fuzz(func(t *testing.T, method, host, pathStr, rawQuery, hdrVal string) {
		if method == "" {
			method = "GET"
		}
		if !strings.HasPrefix(pathStr, "/") {
			pathStr = "/" + pathStr
		}
		req := &http.Request{
			Method:     method,
			Host:       host,
			Proto:      "HTTP/1.1",
			ProtoMajor: 1,
			ProtoMinor: 1,
			Header:     make(http.Header),
			URL: &url.URL{
				Path:     pathStr,
				RawQuery: rawQuery,
			},
			RemoteAddr: "198.51.100.10:12345",
		}
		req.Header.Set("X-Custom", hdrVal)

		rec := httptest.NewRecorder()
		px.ServeHTTP(rec, req)

		if rec.Code == http.StatusOK {
			if outHost != "127.0.0.1:18080" {
				t.Fatalf("backend destination authority escaped: %q", outHost)
			}
			if strings.Contains(outPath, "..") || strings.HasPrefix(outPath, "//") {
				t.Fatalf("unsafe rewritten path: %q", outPath)
			}
		}
	})
}

func FuzzTrustedProxyAndRedaction(f *testing.F) {
	f.Add("10.0.0.5:1234", "203.0.113.9, 10.0.0.2", "https", "secret_token=my_secret_value&ok=1")
	f.Add("198.51.100.8:9999", "1.1.1.1", "http", "password=super_secret&api_key=xyz")

	dummyTransport := roundTripperFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader("ok")),
			Request:    r,
		}, nil
	})

	var lastEv proxy.RequestEvent
	cfg := proxy.DefaultConfig()
	cfg.TrustedProxies = proxy.TrustedProxyPolicy{
		TrustedCIDRs:        []string{"10.0.0.0/8"},
		EmitForwardedHeader: true,
	}
	cfg.Hooks.OnRequestComplete = func(ev proxy.RequestEvent) {
		lastEv = ev
	}
	cfg.Pools = []proxy.PoolConfig{
		{
			Name:     "p1",
			Backends: []proxy.BackendConfig{{ID: "b1", URL: "http://127.0.0.1:18080", Transport: dummyTransport}},
		},
	}
	cfg.Routes = []proxy.RouteConfig{{ID: "r1", PathPrefix: "/", Pool: "p1"}}

	px, err := proxy.New(cfg)
	if err != nil {
		f.Fatalf("proxy.New: %v", err)
	}
	defer func() { _ = px.Close() }()

	f.Fuzz(func(t *testing.T, remoteAddr, xff, xfp, rawQuery string) {
		req := httptest.NewRequest(http.MethodGet, "/test", nil)
		req.URL.RawQuery = rawQuery
		req.RemoteAddr = remoteAddr
		req.Header.Set("X-Forwarded-For", xff)
		req.Header.Set("X-Forwarded-Proto", xfp)

		rec := httptest.NewRecorder()
		px.ServeHTTP(rec, req)

		if strings.Contains(rawQuery, "password=super_secret") && strings.Contains(lastEv.RedactedQuery, "super_secret") {
			t.Fatalf("unredacted password in RequestEvent: %q", lastEv.RedactedQuery)
		}
	})
}

func FuzzValidateConfig(f *testing.F) {
	f.Add("pool-1", "b-1", "http://127.0.0.1:8080", "*.example.com", "/api", "/api")
	f.Add("pool-1", "b-1", "http://169.254.169.254:80", "api.example.com", "/v1", "/v1")
	f.Add("pool-1", "b-1", "ftp://example.com", "bad host", "../escape", "//evil")

	f.Fuzz(func(_ *testing.T, poolName, backendID, backendURL, hostPat, pathPrefix, stripPrefix string) {
		cfg := proxy.DefaultConfig()
		cfg.Pools = []proxy.PoolConfig{
			{
				Name: poolName,
				Backends: []proxy.BackendConfig{
					{ID: backendID, URL: backendURL, Weight: 1},
				},
			},
		}
		cfg.Routes = []proxy.RouteConfig{
			{
				ID:         "r1",
				Hosts:      []string{hostPat},
				PathPrefix: pathPrefix,
				Pool:       poolName,
				Rewrite: proxy.RewriteConfig{
					StripPrefix: stripPrefix,
				},
			},
		}
		_ = proxy.ValidateConfig(cfg)
	})
}

type roundTripperFunc func(*http.Request) (*http.Response, error)

func (f roundTripperFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

// ============================================================================
// Comparative Benchmarks vs net/http/httputil.ReverseProxy
// ============================================================================

func newInMemoryTransport(payload []byte) http.RoundTripper {
	return roundTripperFunc(func(r *http.Request) (*http.Response, error) {
		if r.Body != nil {
			_, _ = io.Copy(io.Discard, r.Body)
			_ = r.Body.Close()
		}
		hdr := make(http.Header, 2)
		hdr.Set("Content-Type", "application/json")
		return &http.Response{
			StatusCode:    http.StatusOK,
			Proto:         "HTTP/1.1",
			ProtoMajor:    1,
			ProtoMinor:    1,
			Header:        hdr,
			Body:          io.NopCloser(bytes.NewReader(payload)),
			ContentLength: int64(len(payload)),
			Request:       r,
		}, nil
	})
}

func BenchmarkRawGoProxy_SmallRequest(b *testing.B) {
	payload := []byte(`{"status":"ok","service":"catalog"}`)
	tr := newInMemoryTransport(payload)

	cfg := proxy.DefaultConfig()
	cfg.Pools = []proxy.PoolConfig{
		{
			Name:     "default",
			Balancer: proxy.BalancerRoundRobin,
			Backends: []proxy.BackendConfig{
				{ID: "b1", URL: "http://127.0.0.1:8080", Transport: tr},
			},
		},
	}
	cfg.Routes = []proxy.RouteConfig{
		{ID: "r1", PathPrefix: "/api", Pool: "default", Rewrite: proxy.RewriteConfig{StripPrefix: "/api"}},
	}
	px, err := proxy.New(cfg)
	if err != nil {
		b.Fatal(err)
	}
	defer func() { _ = px.Close() }()

	req := httptest.NewRequest(http.MethodGet, "http://api.example.com/api/v1/items", nil)
	b.ReportAllocs()
	b.SetBytes(int64(len(payload)))
	b.ResetTimer()

	for i := 0; i < b.N; i++ {
		rec := httptest.NewRecorder()
		px.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			b.Fatalf("status=%d", rec.Code)
		}
	}
}

func BenchmarkStdlibReverseProxy_SmallRequest(b *testing.B) {
	payload := []byte(`{"status":"ok","service":"catalog"}`)
	tr := newInMemoryTransport(payload)
	target, _ := url.Parse("http://127.0.0.1:8080")

	rp := &httputil.ReverseProxy{
		Transport: tr,
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(target)
			pr.SetXForwarded()
			pr.Out.URL.Path = strings.TrimPrefix(pr.In.URL.Path, "/api")
		},
	}

	req := httptest.NewRequest(http.MethodGet, "http://api.example.com/api/v1/items", nil)
	b.ReportAllocs()
	b.SetBytes(int64(len(payload)))
	b.ResetTimer()

	for i := 0; i < b.N; i++ {
		rec := httptest.NewRecorder()
		rp.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			b.Fatalf("status=%d", rec.Code)
		}
	}
}

func BenchmarkRawGoProxy_ConcurrentPoolWeighted(b *testing.B) {
	payload := []byte(`{"status":"ok"}`)
	tr := newInMemoryTransport(payload)

	cfg := proxy.DefaultConfig()
	cfg.Pools = []proxy.PoolConfig{
		{
			Name:     "weighted",
			Balancer: proxy.BalancerWeighted,
			Backends: []proxy.BackendConfig{
				{ID: "b1", URL: "http://127.0.0.1:8081", Weight: 5, Transport: tr},
				{ID: "b2", URL: "http://127.0.0.1:8082", Weight: 3, Transport: tr},
				{ID: "b3", URL: "http://127.0.0.1:8083", Weight: 2, Transport: tr},
			},
		},
	}
	cfg.Routes = []proxy.RouteConfig{
		{ID: "r1", PathPrefix: "/api", Pool: "weighted"},
	}
	px, err := proxy.New(cfg)
	if err != nil {
		b.Fatal(err)
	}
	defer func() { _ = px.Close() }()

	b.ReportAllocs()
	b.SetBytes(int64(len(payload)))
	b.ResetTimer()

	b.RunParallel(func(pb *testing.PB) {
		req := httptest.NewRequest(http.MethodGet, "http://api.example.com/api/items", nil)
		for pb.Next() {
			rec := httptest.NewRecorder()
			px.ServeHTTP(rec, req)
		}
	})
}

func BenchmarkStdlibReverseProxy_Concurrent(b *testing.B) {
	payload := []byte(`{"status":"ok"}`)
	tr := newInMemoryTransport(payload)
	target, _ := url.Parse("http://127.0.0.1:8081")

	rp := &httputil.ReverseProxy{
		Transport: tr,
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(target)
			pr.SetXForwarded()
		},
	}

	b.ReportAllocs()
	b.SetBytes(int64(len(payload)))
	b.ResetTimer()

	b.RunParallel(func(pb *testing.PB) {
		req := httptest.NewRequest(http.MethodGet, "http://api.example.com/api/items", nil)
		for pb.Next() {
			rec := httptest.NewRecorder()
			rp.ServeHTTP(rec, req)
		}
	})
}

func BenchmarkRawGoProxy_Streaming64KB(b *testing.B) {
	payload := bytes.Repeat([]byte("A"), 64*1024)
	tr := newInMemoryTransport(payload)

	cfg := proxy.DefaultConfig()
	cfg.Pools = []proxy.PoolConfig{
		{
			Name:     "stream",
			Backends: []proxy.BackendConfig{{ID: "b1", URL: "http://127.0.0.1:8080", Transport: tr}},
		},
	}
	cfg.Routes = []proxy.RouteConfig{{ID: "r1", PathPrefix: "/", Pool: "stream"}}
	px, err := proxy.New(cfg)
	if err != nil {
		b.Fatal(err)
	}
	defer func() { _ = px.Close() }()

	req := httptest.NewRequest(http.MethodGet, "http://api.example.com/download", nil)
	b.ReportAllocs()
	b.SetBytes(int64(len(payload)))
	b.ResetTimer()

	for i := 0; i < b.N; i++ {
		rec := httptest.NewRecorder()
		px.ServeHTTP(rec, req)
	}
}

func BenchmarkStdlibReverseProxy_Streaming64KB(b *testing.B) {
	payload := bytes.Repeat([]byte("A"), 64*1024)
	tr := newInMemoryTransport(payload)
	target, _ := url.Parse("http://127.0.0.1:8080")

	rp := &httputil.ReverseProxy{
		Transport: tr,
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(target)
			pr.SetXForwarded()
		},
	}

	req := httptest.NewRequest(http.MethodGet, "http://api.example.com/download", nil)
	b.ReportAllocs()
	b.SetBytes(int64(len(payload)))
	b.ResetTimer()

	for i := 0; i < b.N; i++ {
		rec := httptest.NewRecorder()
		rp.ServeHTTP(rec, req)
	}
}

func BenchmarkRawGoProxy_TLS(b *testing.B) {
	tlsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("tls-ok"))
	}))
	defer tlsSrv.Close()

	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: tlsSrv.Certificate().Raw})
	cfg, _ := proxy.SingleTargetConfig(tlsSrv.URL)
	cfg.Pools[0].TLS = proxy.TLSConfig{
		RootCAPEM:  caPEM,
		ServerName: "example.com",
	}
	px, err := proxy.New(cfg)
	if err != nil {
		b.Fatal(err)
	}
	defer func() { _ = px.Close() }()

	req := httptest.NewRequest(http.MethodGet, "/tls", nil)
	b.ReportAllocs()
	b.SetBytes(6)
	b.ResetTimer()

	for i := 0; i < b.N; i++ {
		rec := httptest.NewRecorder()
		px.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			b.Fatalf("status=%d", rec.Code)
		}
	}
}

func BenchmarkStdlibReverseProxy_TLS(b *testing.B) {
	tlsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("tls-ok"))
	}))
	defer tlsSrv.Close()

	caPool := x509.NewCertPool()
	caPool.AddCert(tlsSrv.Certificate())
	target, _ := url.Parse(tlsSrv.URL)
	tr := &http.Transport{
		TLSClientConfig: &tls.Config{
			RootCAs:    caPool,
			ServerName: "example.com",
		},
		ForceAttemptHTTP2: true,
	}
	defer tr.CloseIdleConnections()

	rp := &httputil.ReverseProxy{
		Transport: tr,
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(target)
			pr.SetXForwarded()
		},
	}

	req := httptest.NewRequest(http.MethodGet, "/tls", nil)
	b.ReportAllocs()
	b.SetBytes(6)
	b.ResetTimer()

	for i := 0; i < b.N; i++ {
		rec := httptest.NewRecorder()
		rp.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			b.Fatalf("status=%d", rec.Code)
		}
	}
}

func BenchmarkRawGoProxy_OverloadRejection(b *testing.B) {
	cfg, _ := proxy.SingleTargetConfig("http://127.0.0.1:8080")
	px, err := proxy.New(cfg)
	if err != nil {
		b.Fatal(err)
	}
	_ = px.Shutdown(context.Background())

	req := httptest.NewRequest(http.MethodGet, "/overload", nil)
	b.ReportAllocs()
	b.ResetTimer()

	for i := 0; i < b.N; i++ {
		rec := httptest.NewRecorder()
		px.ServeHTTP(rec, req)
		if rec.Code != http.StatusServiceUnavailable {
			b.Fatalf("status=%d", rec.Code)
		}
	}
	_ = fmt.Sprint(recStatus)
}

var recStatus int
