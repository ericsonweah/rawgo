package rpc_test

import (
	"bytes"
	"context"
	"net"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/rpc"
)

func FuzzReadWireFrame(f *testing.F) {
	lim := rpc.DefaultLimits()
	lim.MaxRequestBytes = 64 * 1024
	lim.MaxHeaderBytes = 4096

	validFrame, _ := rpc.EncodeWireFrame(rpc.WireFrame{
		WireVersion:   rpc.WireVersion1,
		FrameType:     rpc.FrameRequest,
		Flags:         rpc.FlagDeadlineSet | rpc.FlagIdempotent,
		CodecID:       rpc.CodecIDJSON,
		StatusCode:    rpc.CodeOK,
		CallID:        42,
		TimeoutMicros: 500_000,
		Service:       "orders.OrderService",
		Method:        "CreateOrder",
		Version:       "v1",
		Metadata:      rpc.Metadata{"correlation-id": "corr-123", "traceparent": "00-1234-5678-01"},
		Payload:       []byte(`{"customer_id":"c1","sku":"s1","quantity":2}`),
	}, lim, 64*1024)

	f.Add(validFrame)
	f.Add([]byte("RR\x01\x01\x00\x01\x00\x00"))
	f.Add([]byte("XX\x99\x00\xff\xff\xff\xff\xff\xff\xff\xff"))

	f.Fuzz(func(t *testing.T, data []byte) {
		parsed, err := rpc.ReadWireFrame(bytes.NewReader(data), lim, 64*1024)
		if err != nil {
			return
		}
		// If ReadWireFrame succeeded, re-encoding and reading must round-trip identically!
		reEncoded, err := rpc.EncodeWireFrame(parsed, lim, 64*1024)
		if err != nil {
			t.Fatalf("EncodeWireFrame failed on parsed frame: %v", err)
		}
		roundTrip, err := rpc.ReadWireFrame(bytes.NewReader(reEncoded), lim, 64*1024)
		if err != nil {
			t.Fatalf("ReadWireFrame failed on re-encoded frame: %v", err)
		}
		if roundTrip.CallID != parsed.CallID || roundTrip.FrameType != parsed.FrameType ||
			roundTrip.Service != parsed.Service || roundTrip.Method != parsed.Method ||
			!bytes.Equal(roundTrip.Payload, parsed.Payload) {
			t.Fatalf("round-trip mismatch: got %+v, want %+v", roundTrip, parsed)
		}
	})
}

func FuzzDecodeHeaderBlock(f *testing.F) {
	lim := rpc.DefaultLimits()
	lim.MaxHeaderBytes = 4096

	seed, _ := rpc.EncodeHeaderBlock("billing.InvoiceService", "IssueInvoice", "v1.2", rpc.Metadata{
		"correlation-id": "abc-123",
		"tenant-id":      "acme",
	}, lim)
	f.Add(seed)
	f.Add([]byte{0x04, 't', 'e', 's', 't', 0x02, 'f', 'n', 0x02, 'v', '1', 0x00, 0x00})

	f.Fuzz(func(t *testing.T, data []byte) {
		svc, mth, ver, md, err := rpc.DecodeHeaderBlock(data, lim)
		if err != nil {
			return
		}
		reEncoded, err := rpc.EncodeHeaderBlock(svc, mth, ver, md, lim)
		if err != nil {
			t.Fatalf("EncodeHeaderBlock failed on decoded block: %v", err)
		}
		svc2, mth2, ver2, _, err := rpc.DecodeHeaderBlock(reEncoded, lim)
		if err != nil {
			t.Fatalf("DecodeHeaderBlock failed on re-encoded block: %v", err)
		}
		if svc2 != svc || mth2 != mth || ver2 != ver {
			t.Fatalf("header block round-trip mismatch: (%q,%q,%q) vs (%q,%q,%q)", svc2, mth2, ver2, svc, mth, ver)
		}
	})
}

func FuzzJSONCodecUnmarshal(f *testing.F) {
	f.Add([]byte(`{"customer_id":"c1","sku":"pro","quantity":3}`))
	f.Add([]byte(`{"customer_id":"c1"}{"extra":1}`))
	f.Add([]byte(`{"unknown_field":true,"customer_id":"c1","sku":"s","quantity":1}`))

	codec := rpc.NewJSONCodec()
	strictCodec := rpc.NewStrictJSONCodec()
	f.Fuzz(func(t *testing.T, data []byte) {
		var dst CreateOrderReq
		_ = codec.Unmarshal(data, &dst)
		var dstStrict CreateOrderReq
		_ = strictCodec.Unmarshal(data, &dstStrict)
	})
}

// ----------------------------------------------------------------------------
// Benchmarks
// ----------------------------------------------------------------------------

type BenchPayload struct {
	ID      string `json:"id"`
	Message string `json:"message"`
	Count   int    `json:"count"`
}

func BenchmarkEncodeDecodeWireFrame_64B(b *testing.B) {
	lim := rpc.DefaultLimits()
	frame := rpc.WireFrame{
		WireVersion:   rpc.WireVersion1,
		FrameType:     rpc.FrameRequest,
		Flags:         rpc.FlagDeadlineSet,
		CodecID:       rpc.CodecIDJSON,
		CallID:        1001,
		TimeoutMicros: 5_000_000,
		Service:       "bench.Service",
		Method:        "Echo",
		Version:       "v1",
		Metadata:      rpc.Metadata{"correlation-id": "bench-corr-001"},
		Payload:       []byte(`{"id":"item-42","message":"hello-rawgo-rpc-benchmark","count":7}`),
	}
	b.ReportAllocs()
	b.SetBytes(int64(len(frame.Payload)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		raw, err := rpc.EncodeWireFrame(frame, lim, lim.MaxRequestBytes)
		if err != nil {
			b.Fatal(err)
		}
		if _, err := rpc.ReadWireFrame(bytes.NewReader(raw), lim, lim.MaxRequestBytes); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkRPC_InProcess_64B(b *testing.B) {
	ctx := context.Background()
	srv, _ := rpc.NewServer(rpc.DefaultServerConfig())
	_ = rpc.RegisterServerMethod(srv, rpc.MethodSpec{
		Service: "bench.Service",
		Method:  "Echo",
	}, func(ctx context.Context, req BenchPayload) (BenchPayload, error) {
		return req, nil
	})
	cli, _ := rpc.NewInProcessClient(srv)
	defer cli.Close()

	payload := BenchPayload{ID: "item-42", Message: "hello-rawgo-rpc-benchmark", Count: 7}
	b.ReportAllocs()
	b.SetBytes(64)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := rpc.CallTyped[BenchPayload, BenchPayload](ctx, cli, "bench.Service", "Echo", payload); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkRPC_BinaryFrame_TCP_64B_Serial(b *testing.B) {
	ctx := context.Background()
	srv, _ := rpc.NewServer(rpc.DefaultServerConfig())
	_ = rpc.RegisterServerMethod(srv, rpc.MethodSpec{
		Service: "bench.Service",
		Method:  "Echo",
	}, func(ctx context.Context, req BenchPayload) (BenchPayload, error) {
		return req, nil
	})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		b.Fatal(err)
	}
	go func() { _ = srv.Serve(ctx, ln) }()
	defer func() { _ = srv.Close() }()

	cli, _ := rpc.NewClient(rpc.DefaultClientConfig(ln.Addr().String()))
	defer cli.Close()

	payload := BenchPayload{ID: "item-42", Message: "hello-rawgo-rpc-benchmark", Count: 7}
	_, _ = rpc.CallTyped[BenchPayload, BenchPayload](ctx, cli, "bench.Service", "Echo", payload)

	b.ReportAllocs()
	b.SetBytes(64)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := rpc.CallTyped[BenchPayload, BenchPayload](ctx, cli, "bench.Service", "Echo", payload); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkRPC_BinaryFrame_TCP_64B_Parallel(b *testing.B) {
	ctx := context.Background()
	srv, _ := rpc.NewServer(rpc.DefaultServerConfig())
	_ = rpc.RegisterServerMethod(srv, rpc.MethodSpec{
		Service: "bench.Service",
		Method:  "Echo",
	}, func(ctx context.Context, req BenchPayload) (BenchPayload, error) {
		return req, nil
	})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		b.Fatal(err)
	}
	go func() { _ = srv.Serve(ctx, ln) }()
	defer func() { _ = srv.Close() }()

	cli, _ := rpc.NewClient(rpc.DefaultClientConfig(ln.Addr().String()))
	defer cli.Close()

	payload := BenchPayload{ID: "item-42", Message: "hello-rawgo-rpc-benchmark", Count: 7}
	_, _ = rpc.CallTyped[BenchPayload, BenchPayload](ctx, cli, "bench.Service", "Echo", payload)

	b.ReportAllocs()
	b.SetBytes(64)
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			if _, err := rpc.CallTyped[BenchPayload, BenchPayload](ctx, cli, "bench.Service", "Echo", payload); err != nil {
				b.Fatal(err)
			}
		}
	})
}

func BenchmarkRPC_BinaryFrame_TCP_32KiB_Parallel(b *testing.B) {
	ctx := context.Background()
	srv, _ := rpc.NewServer(rpc.DefaultServerConfig())
	_ = rpc.RegisterServerMethod(srv, rpc.MethodSpec{
		Service: "bench.Service",
		Method:  "Echo",
	}, func(ctx context.Context, req BenchPayload) (BenchPayload, error) {
		return req, nil
	})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		b.Fatal(err)
	}
	go func() { _ = srv.Serve(ctx, ln) }()
	defer func() { _ = srv.Close() }()

	cli, _ := rpc.NewClient(rpc.DefaultClientConfig(ln.Addr().String()))
	defer cli.Close()

	payload := BenchPayload{ID: "item-32k", Message: strings.Repeat("X", 32*1024), Count: 1}
	_, _ = rpc.CallTyped[BenchPayload, BenchPayload](ctx, cli, "bench.Service", "Echo", payload)

	b.ReportAllocs()
	b.SetBytes(32 * 1024)
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			if _, err := rpc.CallTyped[BenchPayload, BenchPayload](ctx, cli, "bench.Service", "Echo", payload); err != nil {
				b.Fatal(err)
			}
		}
	})
}

func BenchmarkRPC_BinaryFrame_TLS_64B_Parallel(b *testing.B) {
	ctx := context.Background()
	cert, pool, _, err := rpc.GenerateSelfSignedCert("localhost", []string{"localhost"}, []net.IP{net.ParseIP("127.0.0.1")}, time.Hour)
	if err != nil {
		b.Fatal(err)
	}
	srvCfg := rpc.DefaultServerConfig()
	srvCfg.TLSConfig = rpc.BuildServerTLSConfig(cert, nil, false)
	srv, _ := rpc.NewServer(srvCfg)
	_ = rpc.RegisterServerMethod(srv, rpc.MethodSpec{
		Service: "bench.Service",
		Method:  "Echo",
	}, func(ctx context.Context, req BenchPayload) (BenchPayload, error) {
		return req, nil
	})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		b.Fatal(err)
	}
	go func() { _ = srv.Serve(ctx, ln) }()
	defer func() { _ = srv.Close() }()

	cliCfg := rpc.DefaultClientConfig(ln.Addr().String())
	cliCfg.TLSConfig = rpc.BuildClientTLSConfig(pool, nil, "localhost")
	cli, _ := rpc.NewClient(cliCfg)
	defer cli.Close()

	payload := BenchPayload{ID: "item-42", Message: "hello-rawgo-rpc-benchmark", Count: 7}
	_, _ = rpc.CallTyped[BenchPayload, BenchPayload](ctx, cli, "bench.Service", "Echo", payload)

	b.ReportAllocs()
	b.SetBytes(64)
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			if _, err := rpc.CallTyped[BenchPayload, BenchPayload](ctx, cli, "bench.Service", "Echo", payload); err != nil {
				b.Fatal(err)
			}
		}
	})
}

func BenchmarkRPC_HTTP_64B_Parallel(b *testing.B) {
	ctx := context.Background()
	srv, _ := rpc.NewServer(rpc.DefaultServerConfig())
	_ = rpc.RegisterServerMethod(srv, rpc.MethodSpec{
		Service: "bench.Service",
		Method:  "Echo",
	}, func(ctx context.Context, req BenchPayload) (BenchPayload, error) {
		return req, nil
	})
	httpSrv := httptest.NewServer(srv)
	defer httpSrv.Close()

	cli, _ := rpc.NewClient(rpc.DefaultClientConfig(httpSrv.URL))
	defer cli.Close()

	payload := BenchPayload{ID: "item-42", Message: "hello-rawgo-rpc-benchmark", Count: 7}
	_, _ = rpc.CallTyped[BenchPayload, BenchPayload](ctx, cli, "bench.Service", "Echo", payload)

	b.ReportAllocs()
	b.SetBytes(64)
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			if _, err := rpc.CallTyped[BenchPayload, BenchPayload](ctx, cli, "bench.Service", "Echo", payload); err != nil {
				b.Fatal(err)
			}
		}
	})
}

func TestLatencyDistributionAndSaturationProfile(t *testing.T) {
	ctx := context.Background()
	srvCfg := rpc.DefaultServerConfig()
	srvCfg.Limits.MaxConcurrentCalls = 64
	srvCfg.Limits.MaxAdmissionQueue = 64
	srv, addr := startTestFrameServer(t, srvCfg, func(s *rpc.Server) {
		_ = rpc.RegisterServerMethod(s, rpc.MethodSpec{
			Service: "bench.Service",
			Method:  "Echo",
		}, func(ctx context.Context, req BenchPayload) (BenchPayload, error) {
			return req, nil
		})
	})
	_ = srv

	cli, err := rpc.NewClient(rpc.DefaultClientConfig(addr))
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()

	payload := BenchPayload{ID: "item-42", Message: "hello-rawgo-rpc-benchmark", Count: 7}
	_, _ = rpc.CallTyped[BenchPayload, BenchPayload](ctx, cli, "bench.Service", "Echo", payload)

	for _, conc := range []int{1, 8, 32} {
		const totalCalls = 240
		callsPerG := totalCalls / conc
		samples := make([]time.Duration, totalCalls)
		var wg sync.WaitGroup
		startWall := time.Now()
		for g := 0; g < conc; g++ {
			wg.Add(1)
			go func(gid int) {
				defer wg.Done()
				base := gid * callsPerG
				for i := 0; i < callsPerG; i++ {
					t0 := time.Now()
					_, cerr := rpc.CallTyped[BenchPayload, BenchPayload](ctx, cli, "bench.Service", "Echo", payload)
					if cerr != nil {
						t.Errorf("call error at conc=%d: %v", conc, cerr)
						return
					}
					samples[base+i] = time.Since(t0)
				}
			}(g)
		}
		wg.Wait()
		wall := time.Since(startWall)
		sort.Slice(samples, func(i, j int) bool { return samples[i] < samples[j] })
		p50 := samples[len(samples)*50/100]
		p95 := samples[len(samples)*95/100]
		p99 := samples[len(samples)*99/100]
		rps := float64(totalCalls) / wall.Seconds()
		t.Logf("[Concurrency=%2d] calls=%d wall=%v throughput=%.0f req/s | p50=%v p95=%v p99=%v",
			conc, totalCalls, wall.Round(time.Microsecond), rps, p50, p95, p99)
	}
}
