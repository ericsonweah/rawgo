package monitor

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func FuzzTraceparentAndRouteNormalization(f *testing.F) {
	seeds := []struct {
		header string
		path   string
	}{
		{"00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01", "/api/v1/users/12345/orders"},
		{"00-00000000000000000000000000000000-00f067aa0ba902b7-01", "/items/550e8400-e29b-41d4-a716-446655440000"},
		{"invalid-traceparent", "/tokens/0123456789abcdef0123456789abcdef"},
		{"", "/"},
	}
	for _, s := range seeds {
		f.Add(s.header, s.path)
	}

	f.Fuzz(func(t *testing.T, header string, path string) {
		tc, ok := ParseTraceparent(header)
		if ok {
			formatted := tc.Traceparent()
			if len(formatted) != 55 {
				t.Fatalf("unexpected formatted traceparent length %d: %q", len(formatted), formatted)
			}
		}
		norm := NormalizeRoutePath(path)
		if norm == "" {
			t.Fatalf("NormalizeRoutePath returned empty string for %q", path)
		}
	})
}

func BenchmarkUninstrumentedHTTPBaseline(b *testing.B) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	req := httptest.NewRequest(http.MethodGet, "/api/v1/orders/42", nil)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
	}
}

func BenchmarkMonitoredHTTPMinimal(b *testing.B) {
	mon := New(Config{
		ServiceName: "bench-svc",
		Sampler:     NeverSample(),
	})
	handler := mon.HTTPMiddleware()(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	req := httptest.NewRequest(http.MethodGet, "/api/v1/orders/42", nil)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
	}
}

func BenchmarkMonitoredHTTPFullTracing(b *testing.B) {
	mon := New(Config{
		ServiceName: "bench-svc",
		Sampler:     AlwaysSample(),
	})
	mon.SLOs.Register(SLODefinition{Name: "api_slo", TargetRatio: 0.999})
	handler := mon.HTTPMiddleware(HTTPMiddlewareOptions{SLOName: "api_slo"})(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	req := httptest.NewRequest(http.MethodGet, "/api/v1/orders/42", nil)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
	}
}

func BenchmarkCounterHotPathParallel(b *testing.B) {
	reg := NewMetricsRegistry()
	counter := reg.Counter("requests_total", Labels{"method": "GET", "route": "/items"})
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			counter.Inc()
		}
	})
}

func BenchmarkHistogramObserve(b *testing.B) {
	reg := NewMetricsRegistry()
	hist := reg.Histogram("request_duration_ms", Labels{"route": "/items"})
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		hist.Observe(12.5)
	}
}

func BenchmarkSpanProbabilitySampled10Pct(b *testing.B) {
	tracer := NewTracer(TracerConfig{
		Sampler: ProbabilitySampler(0.10),
	})
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, span := tracer.StartSpan(ctx, "db.query", SpanKindClient)
		span.SetAttribute("db.system", "postgresql")
		span.End()
	}
}

func BenchmarkExporterBackpressure(b *testing.B) {
	mon := New(Config{
		ServiceName:     "bench-svc",
		Exporter:        NewMemoryExporter(16),
		ExportQueueSize: 8,
	})
	batch := TelemetryBatch{Service: "bench-svc"}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = mon.EnqueueExport(batch)
	}
}
