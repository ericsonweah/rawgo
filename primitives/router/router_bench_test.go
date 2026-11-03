package router_test

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"sort"
	"testing"
	"time"

	"rawgo.local/primitives/router"
)

// BenchmarkRouterServeHTTP preserves the exact pre-upgrade benchmark signature for apples-to-apples comparison.
func BenchmarkRouterServeHTTP(b *testing.B) {
	rt := router.New()
	rt.Get("/projects/:projectID/incidents/:incidentID", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	rt.MustCompile()

	req := httptest.NewRequest(http.MethodGet, "/projects/p-10/incidents/inc-20", nil)
	var w discardResponseWriter
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rt.ServeHTTP(w, req)
	}
}

func BenchmarkHTTPStaticVsStdServeMux(b *testing.B) {
	rt := router.New()
	rt.Get("/api/v1/health/readiness", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	rt.MustCompile()

	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/health/readiness", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	req := httptest.NewRequest(http.MethodGet, "/api/v1/health/readiness", nil)
	var w discardResponseWriter

	b.Run("RawGo_Static", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			rt.ServeHTTP(w, req)
		}
	})

	b.Run("StdServeMux_Static", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			mux.ServeHTTP(w, req)
		}
	})
}

func BenchmarkHTTPDynamicVsStdServeMux(b *testing.B) {
	rtCompat := router.New()
	rtCompat.Get("/projects/:projectID/incidents/:incidentID", func(w http.ResponseWriter, r *http.Request) {
		_ = router.Param(r, "incidentID")
		w.WriteHeader(http.StatusOK)
	})
	rtCompat.MustCompile()

	rtPathVal := router.New(router.Options{DisableContextParams: true})
	rtPathVal.Get("/projects/{projectID}/incidents/{incidentID}", func(w http.ResponseWriter, r *http.Request) {
		_ = r.PathValue("incidentID")
		w.WriteHeader(http.StatusOK)
	})
	rtPathVal.MustCompile()

	mux := http.NewServeMux()
	mux.HandleFunc("GET /projects/{projectID}/incidents/{incidentID}", func(w http.ResponseWriter, r *http.Request) {
		_ = r.PathValue("incidentID")
		w.WriteHeader(http.StatusOK)
	})

	req := httptest.NewRequest(http.MethodGet, "/projects/p-10/incidents/inc-20", nil)
	var w discardResponseWriter

	b.Run("RawGo_FullContextAndPathValue", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			rtCompat.ServeHTTP(w, req)
		}
	})

	b.Run("RawGo_PathValueZeroCtx", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			rtPathVal.ServeHTTP(w, req)
		}
	})

	b.Run("StdServeMux_Dynamic", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			mux.ServeHTTP(w, req)
		}
	})
}

func BenchmarkHTTPConstrainedAndMiddleware(b *testing.B) {
	rt := router.New(router.Options{DisableContextParams: true})
	nopMW := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r)
		})
	}
	rt.Use(nopMW, nopMW)
	grp := rt.Group("/v1", nopMW, nopMW)
	grp.Get("/users/{id:[0-9]+}/orders/:uuid", func(w http.ResponseWriter, r *http.Request) {
		_ = r.PathValue("id")
		_ = r.PathValue("uuid")
		w.WriteHeader(http.StatusOK)
	}, nopMW).WhereUUID("uuid")
	rt.MustCompile()

	req := httptest.NewRequest(http.MethodGet, "/v1/users/98765/orders/550e8400-e29b-41d4-a716-446655440000", nil)
	var w discardResponseWriter

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rt.ServeHTTP(w, req)
	}
}

func BenchmarkHTTPRouteTableScaling(b *testing.B) {
	for _, count := range []int{10, 100, 500, 1000} {
		b.Run(fmt.Sprintf("routes=%d", count), func(b *testing.B) {
			rt := router.New(router.Options{DisableContextParams: true})
			for i := 0; i < count; i++ {
				rt.Get(fmt.Sprintf("/svc-%d/resources/:id/items/:itemID", i), func(w http.ResponseWriter, _ *http.Request) {
					w.WriteHeader(http.StatusOK)
				})
			}
			rt.MustCompile()

			// Hit the final registered route (worst case for linear routers, O(depth) for radix).
			target := fmt.Sprintf("/svc-%d/resources/42/items/99", count-1)
			req := httptest.NewRequest(http.MethodGet, target, nil)
			var w discardResponseWriter

			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				rt.ServeHTTP(w, req)
			}
		})
	}
}

func BenchmarkHTTPParallelContention(b *testing.B) {
	rt := router.New(router.Options{DisableContextParams: true})
	rt.Get("/api/v1/clusters/active", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	rt.MustCompile()

	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/clusters/active", nil)
		var w discardResponseWriter
		for pb.Next() {
			rt.ServeHTTP(w, req)
		}
	})
}

func BenchmarkMultiProtocolPureDispatch(b *testing.B) {
	ctx := context.Background()

	// WebSocket pure message routing
	ws := router.NewWSRouter()
	ws.On("room.:roomID.message", func(c *router.WSContext) error {
		_ = c.Param("roomID")
		return nil
	})
	ws.OnBinaryOpcode(0x0102, func(*router.WSContext) error { return nil })
	wsSess := &router.WSSession{ID: "bench"}
	wsJSON := []byte(`{"type":"room.general.message","payload":{"ok":true}}`)
	wsBin := []byte{0x01, 0x02, 0xAA, 0xBB, 0xCC, 0xDD}

	b.Run("WS_JSONTopicParam", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			ws.DispatchMessage(ctx, wsSess, router.WSText, wsJSON)
		}
	})
	b.Run("WS_BinaryOpcode", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			ws.DispatchMessage(ctx, wsSess, router.WSBinary, wsBin)
		}
	})

	// TCP pure framed routing
	trCmd := router.NewTCPRouter()
	trCmd.Route("PING", func(*router.TCPContext) error { return nil })
	trCmd.Route("KV GET :ns/:key", func(c *router.TCPContext) error {
		_ = c.Param("key")
		return nil
	})
	trBin := router.NewTCPRouter(router.TCPOptions{Classifier: router.OpcodeTCPClassifier{Width: 2}})
	trBin.OpcodeRoute(0x0042, func(*router.TCPContext) error { return nil })

	tcpStaticFrame := []byte("PING")
	tcpParamFrame := []byte("KV GET prod/user-42")
	tcpBinFrame := []byte{0x00, 0x42, 1, 2, 3, 4}

	b.Run("TCP_StaticCommand", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			trCmd.DispatchFrame(ctx, nil, tcpStaticFrame)
		}
	})
	b.Run("TCP_ParamCommand", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			trCmd.DispatchFrame(ctx, nil, tcpParamFrame)
		}
	})
	b.Run("TCP_BinaryOpcode", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			trBin.DispatchFrame(ctx, nil, tcpBinFrame)
		}
	})

	// UDP pure datagram routing
	urCmd := router.NewUDPRouter()
	urCmd.Route("HB", func(*router.UDPContext) error { return nil })
	urCmd.Route("METRIC :metric *val", func(c *router.UDPContext) error {
		_ = c.Param("metric")
		return nil
	})
	urBin := router.NewUDPRouter(router.UDPOptions{Classifier: router.OpcodeUDPClassifier{Width: 2}})
	urBin.OpcodeRoute(0x00A1, func(*router.UDPContext) error { return nil })

	udpAddr := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 9000}
	udpStaticPkt := []byte("HB")
	udpParamPkt := []byte("METRIC cpu.load 0.72")
	udpBinPkt := []byte{0x00, 0xA1, 9, 8, 7, 6}

	b.Run("UDP_StaticDatagram", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			urCmd.DispatchPacket(ctx, nil, udpStaticPkt, udpAddr)
		}
	})
	b.Run("UDP_ParamDatagram", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			urCmd.DispatchPacket(ctx, nil, udpParamPkt, udpAddr)
		}
	})
	b.Run("UDP_BinaryOpcode", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			urBin.DispatchPacket(ctx, nil, udpBinPkt, udpAddr)
		}
	})
}

// TestProtocolLatencyPercentiles measures p50, p95, p99 latencies and throughput across
// both pure in-memory routing and real loopback sockets when RAWGO_BENCH_LATENCY=1.
func TestProtocolLatencyPercentiles(t *testing.T) {
	if os.Getenv("RAWGO_BENCH_LATENCY") != "1" {
		t.Skip("set RAWGO_BENCH_LATENCY=1 to collect p50/p95/p99 latency & loopback throughput report")
	}

	const N = 5000

	measure := func(label string, warmup int, fn func()) {
		for i := 0; i < warmup; i++ {
			fn()
		}
		samples := make([]time.Duration, N)
		totalStart := time.Now()
		for i := 0; i < N; i++ {
			t0 := time.Now()
			fn()
			samples[i] = time.Since(t0)
		}
		elapsed := time.Since(totalStart)
		sort.Slice(samples, func(i, j int) bool { return samples[i] < samples[j] })
		p50 := samples[int(float64(N)*0.50)]
		p95 := samples[int(float64(N)*0.95)]
		p99 := samples[int(float64(N)*0.99)]
		opsSec := float64(N) / elapsed.Seconds()
		t.Logf("%-36s | p50=%9v | p95=%9v | p99=%9v | rate=%10.0f ops/sec", label, p50, p95, p99, opsSec)
	}

	// 1. Pure HTTP Dynamic Dispatch
	rt := router.New()
	rt.Get("/projects/:projectID/incidents/:incidentID", func(w http.ResponseWriter, r *http.Request) {
		_ = router.Param(r, "incidentID")
		w.WriteHeader(http.StatusOK)
	})
	rt.MustCompile()
	req := httptest.NewRequest(http.MethodGet, "/projects/p-10/incidents/inc-20", nil)
	var dw discardResponseWriter
	measure("HTTP Dynamic (In-Memory)", 500, func() {
		rt.ServeHTTP(dw, req)
	})

	// 2. Real Loopback WebSocket Event Round-Trip
	ws := router.NewWSRouter()
	ws.On("room.:room.echo", func(c *router.WSContext) error {
		return c.ReplyJSON("room.ack", map[string]string{"room": c.Param("room")})
	})
	wsHTTP := router.New()
	wsHTTP.Get("/ws", ws.ServeHTTP)
	wsSrv := httptest.NewServer(wsHTTP)
	defer wsSrv.Close()
	wsHost := wsSrv.Listener.Addr().String()
	wsConn, _, err := dialTestWS(wsHost, "/ws", "http://"+wsHost, "")
	if err != nil {
		t.Fatal(err)
	}
	defer wsConn.Close()
	wsPayload := []byte(`{"type":"room.ops.echo","id":"1"}`)
	measure("WebSocket Event Loopback RTT", 200, func() {
		_ = writeMaskedWSFrame(wsConn, true, 0x1, wsPayload)
		_, _, _ = readServerWSFrame(wsConn)
	})
	_ = ws.Shutdown(context.Background())

	// 2. Real Loopback TCP Round-Trip (PING -> PONG)
	tr := router.NewTCPRouter()
	tr.Route("PING", func(c *router.TCPContext) error { return c.Session.SendString("PONG") })
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = tr.Serve(ctx, ln) }()
	tcpConn, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer tcpConn.Close()
	tcpBR := bufio.NewReader(tcpConn)
	measure("TCP Framed Loopback RTT", 200, func() {
		_, _ = tcpConn.Write([]byte("PING\n"))
		_, _ = tcpBR.ReadSlice('\n')
	})
	_ = tr.Shutdown(context.Background())

	// 3. Real Loopback UDP Round-Trip (PING -> PONG)
	ur := router.NewUDPRouter()
	ur.Route("PING", func(c *router.UDPContext) error {
		_, err := c.Reply([]byte("PONG"))
		return err
	})
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = ur.ServePacketConn(ctx, pc) }()
	udpConn, err := net.Dial("udp", pc.LocalAddr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer udpConn.Close()
	var ubuf [16]byte
	measure("UDP Datagram Loopback RTT", 200, func() {
		_, _ = udpConn.Write([]byte("PING"))
		_, _ = udpConn.Read(ubuf[:])
	})
	_ = ur.Shutdown(context.Background())
}
