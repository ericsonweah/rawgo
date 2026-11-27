package router_test

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/router"
)

type noopBenchWriter struct {
	hdr  http.Header
	code int
}

func (w *noopBenchWriter) Header() http.Header {
	if w.hdr == nil {
		w.hdr = make(http.Header, 2)
	}
	return w.hdr
}

func (w *noopBenchWriter) WriteHeader(code int) { w.code = code }
func (w *noopBenchWriter) Write(b []byte) (int, error) {
	if w.code == 0 {
		w.code = http.StatusOK
	}
	return len(b), nil
}

func newBenchHTTPRequest(method, host, path string) *http.Request {
	return &http.Request{
		Method:     method,
		Host:       host,
		RequestURI: path,
		URL:        &url.URL{Path: path},
		Header:     make(http.Header),
		Body:       http.NoBody,
	}
}

func buildRawGoBenchRouter(extraRoutes int) *router.Router {
	rt := router.New(router.Options{
		DisableBodyLimit: true,
	})
	noop := func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}
	paramHandler := func(w http.ResponseWriter, r *http.Request) {
		_ = router.Param(r, "orgID")
		_ = router.Param(r, "projectID")
		w.WriteHeader(http.StatusOK)
	}

	rt.Get("/health", noop)
	rt.Post("/health", noop)
	rt.Get("/api/v1/orgs/{orgID}/projects/{projectID}", paramHandler)
	rt.Get("/api/v1/invoices/{invoiceID:[0-9]+}", noop)
	rt.Get("/assets/*filepath", noop)
	rt.Domain("tenant.example.com").Get("/dashboard", noop)
	rt.Get("/dashboard", noop)

	for i := 0; i < extraRoutes; i++ {
		rt.Get(fmt.Sprintf("/catalog/category-%d/items/{itemID}", i), noop)
	}
	rt.MustCompile()
	return rt
}

func buildStdServeMuxBench(extraRoutes int) *http.ServeMux {
	mux := http.NewServeMux()
	noop := func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}
	paramHandler := func(w http.ResponseWriter, r *http.Request) {
		_ = r.PathValue("orgID")
		_ = r.PathValue("projectID")
		w.WriteHeader(http.StatusOK)
	}

	mux.HandleFunc("GET /health", noop)
	mux.HandleFunc("POST /health", noop)
	mux.HandleFunc("GET /api/v1/orgs/{orgID}/projects/{projectID}", paramHandler)
	mux.HandleFunc("GET /assets/{filepath...}", noop)
	mux.HandleFunc("GET tenant.example.com/dashboard", noop)
	mux.HandleFunc("GET /dashboard", noop)

	for i := 0; i < extraRoutes; i++ {
		mux.HandleFunc(fmt.Sprintf("GET /catalog/category-%d/items/{itemID}", i), noop)
	}
	return mux
}

// --- 1. Pure Matching Benchmarks (Separated from Middleware / ResponseWriter / Handler Execution) ---

func BenchmarkPureMatch_StaticHit(b *testing.B) {
	rt := buildRawGoBenchRouter(50)
	req := newBenchHTTPRequest(http.MethodGet, "example.com", "/health")
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, ok := rt.MatchRouteOnly(req)
		if !ok {
			b.Fatal("expected match")
		}
	}
}

func BenchmarkPureMatch_TwoParams(b *testing.B) {
	rt := buildRawGoBenchRouter(50)
	req := newBenchHTTPRequest(http.MethodGet, "example.com", "/api/v1/orgs/acme/projects/alpha")
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, ok := rt.MatchRouteOnly(req)
		if !ok {
			b.Fatal("expected match")
		}
	}
}

func BenchmarkPureMatch_RegexConstraintHit(b *testing.B) {
	rt := buildRawGoBenchRouter(50)
	req := newBenchHTTPRequest(http.MethodGet, "example.com", "/api/v1/invoices/987654")
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, ok := rt.MatchRouteOnly(req)
		if !ok {
			b.Fatal("expected match")
		}
	}
}

func BenchmarkPureMatch_HostDiscrimination(b *testing.B) {
	rt := buildRawGoBenchRouter(50)
	req := newBenchHTTPRequest(http.MethodGet, "TENANT.EXAMPLE.COM:443", "/dashboard")
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, ok := rt.MatchRouteOnly(req)
		if !ok {
			b.Fatal("expected match")
		}
	}
}

func BenchmarkPureMatch_Miss404(b *testing.B) {
	rt := buildRawGoBenchRouter(50)
	req := newBenchHTTPRequest(http.MethodGet, "example.com", "/api/v1/nonexistent/resource/42")
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, ok := rt.MatchRouteOnly(req)
		if ok {
			b.Fatal("unexpected match")
		}
	}
}

// --- 2. End-to-End ServeHTTP: Apples-to-Apples vs Standard Library net/http.ServeMux ---

func BenchmarkServeHTTP_StaticHit_RawGo(b *testing.B) {
	rt := buildRawGoBenchRouter(50)
	req := newBenchHTTPRequest(http.MethodGet, "example.com", "/health")
	rw := &noopBenchWriter{}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rw.code = 0
		rt.ServeHTTP(rw, req)
	}
}

func BenchmarkServeHTTP_StaticHit_StdServeMux(b *testing.B) {
	mux := buildStdServeMuxBench(50)
	req := newBenchHTTPRequest(http.MethodGet, "example.com", "/health")
	rw := &noopBenchWriter{}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rw.code = 0
		mux.ServeHTTP(rw, req)
	}
}

func BenchmarkServeHTTP_TwoParams_RawGo(b *testing.B) {
	rt := buildRawGoBenchRouter(50)
	req := newBenchHTTPRequest(http.MethodGet, "example.com", "/api/v1/orgs/acme/projects/alpha")
	rw := &noopBenchWriter{}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rw.code = 0
		rt.ServeHTTP(rw, req)
	}
}

func BenchmarkServeHTTP_TwoParams_RawGoPathValueOnly(b *testing.B) {
	rt := router.New(router.Options{
		DisableBodyLimit:     true,
		DisableContextParams: true,
	})
	rt.Get("/api/v1/orgs/{orgID}/projects/{projectID}", func(w http.ResponseWriter, r *http.Request) {
		_ = r.PathValue("orgID")
		_ = r.PathValue("projectID")
		w.WriteHeader(http.StatusOK)
	})
	rt.MustCompile()
	req := newBenchHTTPRequest(http.MethodGet, "example.com", "/api/v1/orgs/acme/projects/alpha")
	rw := &noopBenchWriter{}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rw.code = 0
		rt.ServeHTTP(rw, req)
	}
}

func BenchmarkServeHTTP_TwoParams_StdServeMux(b *testing.B) {
	mux := buildStdServeMuxBench(50)
	req := newBenchHTTPRequest(http.MethodGet, "example.com", "/api/v1/orgs/acme/projects/alpha")
	rw := &noopBenchWriter{}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rw.code = 0
		mux.ServeHTTP(rw, req)
	}
}

func BenchmarkServeHTTP_Miss404_RawGo(b *testing.B) {
	rt := buildRawGoBenchRouter(50)
	req := newBenchHTTPRequest(http.MethodGet, "example.com", "/api/v1/unknown/deep/route")
	rw := &noopBenchWriter{}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rw.code = 0
		rt.ServeHTTP(rw, req)
	}
}

func BenchmarkServeHTTP_Miss404_StdServeMux(b *testing.B) {
	mux := buildStdServeMuxBench(50)
	req := newBenchHTTPRequest(http.MethodGet, "example.com", "/api/v1/unknown/deep/route")
	rw := &noopBenchWriter{}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rw.code = 0
		mux.ServeHTTP(rw, req)
	}
}

func BenchmarkServeHTTP_MethodMismatch405_RawGo(b *testing.B) {
	rt := buildRawGoBenchRouter(50)
	req := newBenchHTTPRequest(http.MethodDelete, "example.com", "/health")
	rw := &noopBenchWriter{}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		for k := range rw.hdr {
			delete(rw.hdr, k)
		}
		rw.code = 0
		rt.ServeHTTP(rw, req)
	}
}

func BenchmarkServeHTTP_MethodMismatch405_StdServeMux(b *testing.B) {
	mux := buildStdServeMuxBench(50)
	req := newBenchHTTPRequest(http.MethodDelete, "example.com", "/health")
	rw := &noopBenchWriter{}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		for k := range rw.hdr {
			delete(rw.hdr, k)
		}
		rw.code = 0
		mux.ServeHTTP(rw, req)
	}
}

// --- 3. Route Table Scaling (10, 100, 500, 1000 Routes) & Parallel Contention ---

func BenchmarkRouteScale_RawGo(b *testing.B) {
	for _, total := range []int{10, 100, 500, 1000} {
		b.Run(fmt.Sprintf("routes_%d", total), func(b *testing.B) {
			rt := buildRawGoBenchRouter(total)
			target := fmt.Sprintf("/catalog/category-%d/items/sku-99", total-1)
			req := newBenchHTTPRequest(http.MethodGet, "example.com", target)
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				_, ok := rt.MatchRouteOnly(req)
				if !ok {
					b.Fatal("expected match")
				}
			}
		})
	}
}

func BenchmarkRouteScale_StdServeMux_500(b *testing.B) {
	mux := buildStdServeMuxBench(500)
	req := newBenchHTTPRequest(http.MethodGet, "example.com", "/catalog/category-499/items/sku-99")
	rw := &noopBenchWriter{}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rw.code = 0
		mux.ServeHTTP(rw, req)
	}
}

func BenchmarkParallelContention_ServeHTTP(b *testing.B) {
	rt := buildRawGoBenchRouter(200)
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		rw := &noopBenchWriter{}
		reqStatic := newBenchHTTPRequest(http.MethodGet, "example.com", "/health")
		reqDyn := newBenchHTTPRequest(http.MethodGet, "example.com", "/api/v1/orgs/acme/projects/core")
		n := 0
		for pb.Next() {
			rw.code = 0
			if n&1 == 0 {
				rt.ServeHTTP(rw, reqStatic)
			} else {
				rt.ServeHTTP(rw, reqDyn)
			}
			n++
		}
	})
}

// --- 4. Adversarial Input Benchmarks ---

func BenchmarkAdversarial_DotTraversalReject(b *testing.B) {
	rt := buildRawGoBenchRouter(50)
	req := &http.Request{
		Method: http.MethodGet,
		Host:   "example.com",
		URL:    &url.URL{Path: "/assets/../../etc/passwd", RawPath: "/assets/%2e%2e/%2e%2e/etc/passwd"},
		Header: make(http.Header),
		Body:   http.NoBody,
	}
	rw := &noopBenchWriter{}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rw.code = 0
		rt.ServeHTTP(rw, req)
	}
}

func BenchmarkAdversarial_MalformedPercentEscape(b *testing.B) {
	rt := buildRawGoBenchRouter(50)
	req := &http.Request{
		Method: http.MethodGet,
		Host:   "example.com",
		URL:    &url.URL{Path: "/api/v1/orgs/%ZZ/projects/1", RawPath: "/api/v1/orgs/%ZZ/projects/1"},
		Header: make(http.Header),
		Body:   http.NoBody,
	}
	rw := &noopBenchWriter{}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rw.code = 0
		rt.ServeHTTP(rw, req)
	}
}

// --- 5. Transport-Agnostic Message Dispatcher[M] Benchmarks ---

func BenchmarkDispatcher_StaticHit(b *testing.B) {
	d := router.NewDispatcher[int]()
	d.Handle("orders.payment.settled", func(_ context.Context, _ int) error { return nil })
	d.MustCompile()
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := d.Dispatch(ctx, "orders.payment.settled", i); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkDispatcher_DynamicTopicHit(b *testing.B) {
	d := router.NewDispatcher[int]()
	d.Handle("rooms.:roomID.messages.:action", func(ctx context.Context, _ int) error {
		_ = router.DispatchParam(ctx, "roomID")
		return nil
	})
	d.MustCompile()
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := d.Dispatch(ctx, "rooms.general.messages.pin", i); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkDispatcher_CommandWildcardHit(b *testing.B) {
	d := router.NewDispatcher[int](router.DispatchOptions[int]{
		KeyMode: router.KeyModeCommand,
	})
	d.Handle("METRIC :cluster/:name *payload", func(ctx context.Context, _ int) error {
		_ = router.DispatchParam(ctx, "cluster")
		_ = router.DispatchParam(ctx, "payload")
		return nil
	})
	d.MustCompile()
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := d.Dispatch(ctx, "METRIC us-west/cpu_pct 71.2 host=edge04", i); err != nil {
			b.Fatal(err)
		}
	}
}
