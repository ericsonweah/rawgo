package microservice_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/microservice"
)

func FuzzParseTraceParentAndHMACAuth(f *testing.F) {
	f.Add("00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01", "order-svc", `{"sku":"A","quantity":1}`)
	f.Add("00-00000000000000000000000000000000-0000000000000000-00", "", "")
	f.Add("invalid-traceparent", "svc\r\ninject", "{bad json")

	auth, _ := microservice.NewServiceAuthenticator(microservice.ServiceAuthConfig{
		ServiceID:     "fuzz-svc",
		PrimarySecret: []byte("fuzz-secret-key-at-least-16-bytes"),
	})

	f.Fuzz(func(t *testing.T, tp, callerID, body string) {
		tc, err := microservice.ParseTraceParent(tp)
		if err == nil {
			child := tc.ChildSpan()
			if len(child.TraceID) != 32 || len(child.SpanID) != 16 {
				t.Fatalf("invalid ChildSpan from %+v", tc)
			}
		}

		req := httptest.NewRequest(http.MethodPost, "http://localhost/rpc/test", strings.NewReader(body))
		if callerID != "" {
			req.Header.Set(microservice.HeaderCallerService, callerID)
		}
		// Unsigned request must never pass VerifyRequest
		if _, verr := auth.VerifyRequest(req, []byte(body)); verr == nil {
			t.Fatalf("expected unsigned request to fail VerifyRequest")
		}
	})
}

func FuzzContractDecodeAndVersionRouting(f *testing.F) {
	f.Add("v1", `{"sku":"PRO","quantity":2}`)
	f.Add("v99", `{"sku":"","quantity":-1}`)
	f.Add("", `not-json`)

	svc, _ := microservice.NewService(microservice.ServiceConfig{
		Name:    "fuzz-pricing",
		Version: "v1",
	})
	_ = microservice.RegisterTypedEndpoint(svc, microservice.EndpointSpec{
		Name:    "quote",
		Method:  http.MethodPost,
		Path:    "/quotes",
		Version: "v1",
	}, func(ctx context.Context, req OrderQuoteReq, meta microservice.CallMetadata) (OrderQuoteResp, error) {
		return OrderQuoteResp{SKU: req.SKU, Quantity: req.Quantity, TotalCents: req.Quantity * 100}, nil
	})

	f.Fuzz(func(t *testing.T, version, payload string) {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/quotes", strings.NewReader(payload))
		if version != "" {
			req.Header.Set(microservice.HeaderContractVersion, version)
		}
		svc.ServeHTTP(rec, req)
		if rec.Code < 200 || rec.Code >= 600 {
			t.Fatalf("unexpected HTTP status code %d", rec.Code)
		}
	})
}

func BenchmarkCallLocalTyped(b *testing.B) {
	ctx := context.Background()
	svc, _ := microservice.NewService(microservice.ServiceConfig{
		Name:    "bench-local",
		Version: "v1",
	})
	_ = microservice.RegisterTypedEndpoint(svc, microservice.EndpointSpec{
		Name:    "quote.calculate",
		Method:  http.MethodPost,
		Path:    "/quotes",
		Version: "v1",
	}, func(ctx context.Context, req OrderQuoteReq, meta microservice.CallMetadata) (OrderQuoteResp, error) {
		return OrderQuoteResp{SKU: req.SKU, Quantity: req.Quantity, TotalCents: req.Quantity * 100}, nil
	})

	in := OrderQuoteReq{SKU: "BENCH-SKU", Quantity: 4}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, err := microservice.CallLocalTyped[OrderQuoteReq, OrderQuoteResp](ctx, svc, "quote.calculate", "v1", in)
		if err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkPooledClientCallHTTP(b *testing.B) {
	ctx := context.Background()
	svc, _ := microservice.NewService(microservice.ServiceConfig{
		Name:    "bench-http",
		Version: "v1",
	})
	_ = microservice.RegisterTypedEndpoint(svc, microservice.EndpointSpec{
		Name:    "quote.calculate",
		Method:  http.MethodPost,
		Path:    "/quotes",
		Version: "v1",
	}, func(ctx context.Context, req OrderQuoteReq, meta microservice.CallMetadata) (OrderQuoteResp, error) {
		return OrderQuoteResp{SKU: req.SKU, Quantity: req.Quantity, TotalCents: req.Quantity * 100}, nil
	})
	if err := svc.Start(ctx); err != nil {
		b.Fatal(err)
	}
	defer svc.Shutdown(ctx)

	client, _ := microservice.NewClient(microservice.ClientConfig{
		CallerService: "bench-caller",
		Resolver:      microservice.NewStaticResolver(map[string][]string{"bench-http": {svc.Addr()}}),
	})
	defer client.CloseIdleConnections()

	in := OrderQuoteReq{SKU: "BENCH-SKU", Quantity: 4}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, err := microservice.CallTyped[OrderQuoteReq, OrderQuoteResp](ctx, client, "bench-http", http.MethodPost, "/quotes", in, microservice.CallOptions{Version: "v1"})
		if err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkLoadBalancers(b *testing.B) {
	candidates := make([]*microservice.EndpointInstance, 8)
	for i := 0; i < 8; i++ {
		candidates[i] = &microservice.EndpointInstance{
			ID:          fmt.Sprintf("inst-%d", i+1),
			ServiceName: "svc",
			Addr:        fmt.Sprintf("http://127.0.0.1:900%d", i+1),
			Weight:      (i % 3) + 1,
			Healthy:     true,
			Zone:        "us-east-1a",
		}
	}

	b.Run("RoundRobin", func(b *testing.B) {
		lb := microservice.NewRoundRobinBalancer()
		b.ReportAllocs()
		b.RunParallel(func(pb *testing.PB) {
			for pb.Next() {
				_, _ = lb.Select("svc", candidates)
			}
		})
	})

	b.Run("LeastLoaded", func(b *testing.B) {
		lb := microservice.NewLeastLoadedBalancer()
		b.ReportAllocs()
		b.RunParallel(func(pb *testing.PB) {
			for pb.Next() {
				_, _ = lb.Select("svc", candidates)
			}
		})
	})

	b.Run("Random", func(b *testing.B) {
		lb := microservice.NewRandomBalancer(2026)
		b.ReportAllocs()
		b.RunParallel(func(pb *testing.PB) {
			for pb.Next() {
				_, _ = lb.Select("svc", candidates)
			}
		})
	})
}

func BenchmarkEventBrokerPublishConsume(b *testing.B) {
	ctx := context.Background()
	broker, _ := microservice.NewEventBroker(microservice.EventBrokerConfig{})
	_ = broker.Subscribe("bench.topic", microservice.ConsumerOptions{
		Concurrency: 4,
		BufferSize:  4096,
	}, func(ctx context.Context, d *microservice.DeliveryContext) error {
		d.Ack()
		return nil
	})
	broker.Start(ctx)
	defer broker.Shutdown(ctx)

	env := microservice.EventEnvelope{
		Topic:         "bench.topic",
		SourceService: "bench-svc",
		Payload:       []byte(`{"event":"order.completed"}`),
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, err := broker.Publish(ctx, env)
		if err != nil {
			b.Fatal(err)
		}
	}
}
