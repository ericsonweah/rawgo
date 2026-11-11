package unified

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// stubReadConn simulates fragmented reads from an in-memory byte slice for deterministic
// fuzzing and microbenchmarking of classifyTCPStream + PrebufferedConn.
type stubReadConn struct {
	net.Conn
	data      []byte
	pos       int
	chunkSize int
}

func (s *stubReadConn) Read(p []byte) (int, error) {
	if s.pos >= len(s.data) {
		return 0, io.EOF
	}
	rem := len(s.data) - s.pos
	limit := len(p)
	if s.chunkSize > 0 && s.chunkSize < limit {
		limit = s.chunkSize
	}
	if rem < limit {
		limit = rem
	}
	n := copy(p, s.data[s.pos:s.pos+limit])
	s.pos += n
	return n, nil
}

func (s *stubReadConn) SetReadDeadline(_ time.Time) error  { return nil }
func (s *stubReadConn) SetWriteDeadline(_ time.Time) error { return nil }
func (s *stubReadConn) SetDeadline(_ time.Time) error      { return nil }
func (s *stubReadConn) Close() error                       { return nil }
func (s *stubReadConn) LocalAddr() net.Addr                { return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 8080} }
func (s *stubReadConn) RemoteAddr() net.Addr               { return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 54321} }

// FuzzClassifyTCPStreamAndBytePreservation fuzzes the TCP protocol classifier across arbitrary
// inputs and fragmentation boundaries, verifying zero panics and 100% byte preservation whenever
// a protocol is selected.
func FuzzClassifyTCPStreamAndBytePreservation(f *testing.F) {
	f.Add([]byte("GET /index.html HTTP/1.1\r\nHost: localhost\r\n\r\n"), uint8(1))
	f.Add([]byte("POST /api/v1/items HTTP/1.1\r\nContent-Length: 2\r\n\r\n{}"), uint8(3))
	f.Add([]byte("PRI * HTTP/2.0\r\n\r\nSM\r\n\r\n\x00\x00\x00\x04\x00\x00\x00\x00\x00"), uint8(5))
	f.Add([]byte{'R', 'T', 0x01, 0x00, 0x01, 0x00, 0x00, 0xc8, 'p', 'a', 'y', 'l', 'o', 'a', 'd'}, uint8(2))
	f.Add([]byte("LINE SET user:1 alice\n"), uint8(1))
	f.Add([]byte{0x16, 0x03, 0x03, 0x00, 0x40, 0x01, 0x00}, uint8(2))
	f.Add([]byte("UNKNOWN_GARBAGE_BYTES"), uint8(4))
	f.Add([]byte{}, uint8(1))

	matchers := []ProtocolMatcher{
		HTTP1Matcher{},
		HTTP2PrefaceMatcher{},
		TCPEnvelopeV1Matcher{},
		NewPrefixMatcher("kv-line", []byte("LINE ")),
	}

	f.Fuzz(func(t *testing.T, input []byte, rawChunk uint8) {
		chunkSize := int(rawChunk%16) + 1
		conn := &stubReadConn{
			data:      input,
			chunkSize: chunkSize,
		}
		proto, preConn, err := classifyTCPStream(
			conn,
			matchers,
			50*time.Millisecond,
			64,
			true,
			"",
			0,
			nil,
		)
		if err != nil {
			return
		}
		if proto == "" || preConn == nil {
			t.Fatalf("classifyTCPStream returned nil err with empty proto or nil preConn")
		}
		// Read all remaining bytes through preConn and verify 100% byte-for-byte preservation!
		reconstructed, readErr := io.ReadAll(preConn)
		if readErr != nil {
			t.Fatalf("ReadAll(preConn) failed: %v", readErr)
		}
		if !bytes.Equal(reconstructed, input) {
			t.Fatalf("byte preservation mismatch for proto %q:\ngot:  %x\nwant: %x", proto, reconstructed, input)
		}
		if preConn.PrebufferedBytesRemaining() != 0 {
			t.Fatalf("expected 0 prebuffered bytes remaining after ReadAll, got %d", preConn.PrebufferedBytesRemaining())
		}
	})
}

// FuzzTLSClientHelloInspector fuzzes inspectTLSClientHello.
func FuzzTLSClientHelloInspector(f *testing.F) {
	f.Add([]byte{0x16, 0x03, 0x01, 0x00, 0xc8})
	f.Add([]byte{0x16, 0x03, 0x05, 0x00, 0x10})
	f.Add([]byte("GET / HTTP/1.1"))
	f.Fuzz(func(t *testing.T, data []byte) {
		res := inspectTLSClientHello(data)
		if res != MatchImpossible && res != MatchNeedMore && res != MatchDefinite {
			t.Fatalf("unexpected MatchResult: %v", res)
		}
	})
}

// =============================================================================
// Comparative Microbenchmarks & End-to-End Unified vs Standalone Benchmarks
// =============================================================================

// BenchmarkClassifierOverhead_HTTP1 isolates the pure TCP protocol classification and
// PrebufferedConn handoff cost for HTTP/1.1 requests.
func BenchmarkClassifierOverhead_HTTP1(b *testing.B) {
	payload := []byte("GET /api/v1/health HTTP/1.1\r\nHost: localhost\r\n\r\n")
	matchers := []ProtocolMatcher{
		HTTP1Matcher{},
		HTTP2PrefaceMatcher{},
		TCPEnvelopeV1Matcher{},
		NewPrefixMatcher("kv-line", []byte("LINE ")),
	}
	sc := &stubReadConn{data: payload, chunkSize: 64}
	readBuf := make([]byte, 64)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		sc.pos = 0
		_, preConn, err := classifyTCPStream(sc, matchers, time.Second, 64, true, "", 0, nil)
		if err != nil {
			b.Fatal(err)
		}
		_, _ = preConn.Read(readBuf)
	}
}

// BenchmarkClassifierOverhead_TCPEnvelopeV1 isolates the pure TCP protocol classification
// and PrebufferedConn handoff cost for RawGo TCP Envelope v1 ("RT\x01") connections.
func BenchmarkClassifierOverhead_TCPEnvelopeV1(b *testing.B) {
	payload := []byte{'R', 'T', 0x01, 0x00, 0x01, 0x00, 0x00, 0xc8}
	matchers := []ProtocolMatcher{
		HTTP1Matcher{},
		HTTP2PrefaceMatcher{},
		TCPEnvelopeV1Matcher{},
		NewPrefixMatcher("kv-line", []byte("LINE ")),
	}
	sc := &stubReadConn{data: payload, chunkSize: 64}
	readBuf := make([]byte, 64)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		sc.pos = 0
		_, preConn, err := classifyTCPStream(sc, matchers, time.Second, 64, true, "", 0, nil)
		if err != nil {
			b.Fatal(err)
		}
		_, _ = preConn.Read(readBuf)
	}
}

// BenchmarkUnified_HTTP_EndToEnd measures end-to-end HTTP/1.1 throughput and latency
// through the unified multiprotocol server over loopback TCP.
func BenchmarkUnified_HTTP_EndToEnd(b *testing.B) {
	srv, err := New(WithAddr("127.0.0.1:0"))
	if err != nil {
		b.Fatal(err)
	}
	replyBytes := []byte(`{"status":"ok","engine":"unified"}`)
	srv.HTTP().Get("/bench", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(replyBytes)
	})
	ctx := context.Background()
	if err := srv.Start(ctx); err != nil {
		b.Fatal(err)
	}
	defer func() { _ = srv.Shutdown(ctx) }()

	client := &http.Client{
		Transport: &http.Transport{
			MaxIdleConns:        64,
			MaxIdleConnsPerHost: 64,
		},
	}
	targetURL := "http://" + srv.Addr() + "/bench"
	if resp, err := client.Get(targetURL); err == nil {
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
	}

	b.ReportAllocs()
	b.SetBytes(int64(len(replyBytes)))
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			resp, err := client.Get(targetURL)
			if err != nil {
				b.Fatal(err)
			}
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
		}
	})
	b.StopTimer()
	client.CloseIdleConnections()
}

// BenchmarkDirectStdlib_HTTP_EndToEnd measures direct net/http.Server under identical
// payload and transport settings for baseline comparison.
func BenchmarkDirectStdlib_HTTP_EndToEnd(b *testing.B) {
	replyBytes := []byte(`{"status":"ok","engine":"unified"}`)
	mux := http.NewServeMux()
	mux.HandleFunc("/bench", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(replyBytes)
	})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		b.Fatal(err)
	}
	httpSrv := &http.Server{Handler: mux}
	go func() { _ = httpSrv.Serve(ln) }()
	defer func() { _ = httpSrv.Shutdown(context.Background()) }()

	client := &http.Client{
		Transport: &http.Transport{
			MaxIdleConns:        64,
			MaxIdleConnsPerHost: 64,
		},
	}
	targetURL := "http://" + ln.Addr().String() + "/bench"
	if resp, err := client.Get(targetURL); err == nil {
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
	}

	b.ReportAllocs()
	b.SetBytes(int64(len(replyBytes)))
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			resp, err := client.Get(targetURL)
			if err != nil {
				b.Fatal(err)
			}
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
		}
	})
	b.StopTimer()
	client.CloseIdleConnections()
}

// BenchmarkUnified_TCP_MultiplexedRPC measures RawGo TCP Envelope v1 multiplexed RPC
// over the unified multiprotocol server.
func BenchmarkUnified_TCP_MultiplexedRPC(b *testing.B) {
	uCfg := DefaultServerConfig()
	uCfg.Addr = "127.0.0.1:0"
	uCfg.TCPConfig.MaxInFlightPerConn = 64
	srv, err := NewServer(uCfg)
	if err != nil {
		b.Fatal(err)
	}
	payload := bytes.Repeat([]byte("T"), 64)
	srv.TCP().Route("BENCH.ECHO", func(c *TCPContext) error {
		return c.Reply(200, c.Envelope.Payload)
	})
	ctx := context.Background()
	if err := srv.Start(ctx); err != nil {
		b.Fatal(err)
	}
	defer func() { _ = srv.Shutdown(ctx) }()

	cCfg := DefaultTCPClientConfig(srv.Addr())
	cCfg.PoolMaxActive = 4
	cCfg.MaxInFlightPerConn = 64
	cli, err := NewTCPClient(cCfg)
	if err != nil {
		b.Fatal(err)
	}
	defer cli.Close()

	// Warm up pool before timing.
	if _, err := cli.Call(ctx, TCPRequest{Route: "BENCH.ECHO", Payload: payload}); err != nil {
		b.Fatal(err)
	}

	b.ReportAllocs()
	b.SetBytes(int64(len(payload) * 2))
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			if _, err := cli.Call(ctx, TCPRequest{Route: "BENCH.ECHO", Payload: payload}); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.StopTimer()
}

// BenchmarkUnified_WS_RPC measures WebSocket Envelope v1 RPC round-trip over the unified server.
func BenchmarkUnified_WS_RPC(b *testing.B) {
	uCfg := DefaultServerConfig()
	uCfg.Addr = "127.0.0.1:0"
	uCfg.WSConfig.RateLimitPerSec = 0 // disable token-bucket rate limiter for throughput benchmark
	srv, err := NewServer(uCfg)
	if err != nil {
		b.Fatal(err)
	}
	rawPayload := []byte(`{"seq":1,"status":"active"}`)
	srv.WS().On("bench.echo", func(c *WSContext) error {
		return c.Reply(200, c.Envelope().Payload)
	})
	ctx := context.Background()
	if err := srv.Start(ctx); err != nil {
		b.Fatal(err)
	}
	defer func() { _ = srv.Shutdown(ctx) }()

	wsCli, err := DialWS(ctx, "ws://"+srv.Addr()+"/ws", DefaultWSClientConfig())
	if err != nil {
		b.Fatal(err)
	}
	defer wsCli.Close(CloseNormalClosure, "done")

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := wsCli.Call(ctx, "bench.echo", rawPayload); err != nil {
			b.Fatal(err)
		}
	}
	b.StopTimer()
}

// BenchmarkUnified_UDP_CorrelatedRPC measures RawGo UDP Envelope v1 correlated RPC over the unified server.
func BenchmarkUnified_UDP_CorrelatedRPC(b *testing.B) {
	uCfg := DefaultServerConfig()
	uCfg.Addr = "127.0.0.1:0"
	srv, err := NewServer(uCfg)
	if err != nil {
		b.Fatal(err)
	}
	payload := bytes.Repeat([]byte("U"), 64)
	srv.UDP().Route("BENCH.UDP", func(c *UDPContext) error {
		return c.ReplyBytes(UDPStatusOK, c.Payload)
	})
	ctx := context.Background()
	if err := srv.Start(ctx); err != nil {
		b.Fatal(err)
	}
	defer func() { _ = srv.Shutdown(ctx) }()

	udpCli, err := NewUDPClient(DefaultUDPClientConfig(srv.Addr()))
	if err != nil {
		b.Fatal(err)
	}
	defer udpCli.Close()

	b.ReportAllocs()
	b.SetBytes(int64(len(payload) * 2))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := udpCli.Call(ctx, UDPRequest{Route: "BENCH.UDP", Payload: payload, Idempotent: true}); err != nil {
			b.Fatal(err)
		}
	}
	b.StopTimer()
}

// BenchmarkUnified_MixedFourProtocolFairness exercises HTTP, WebSocket, TCP, and UDP
// concurrently on the same unified IP and port under parallel load.
func BenchmarkUnified_MixedFourProtocolFairness(b *testing.B) {
	uCfg := DefaultServerConfig()
	uCfg.Addr = "127.0.0.1:0"
	uCfg.WSConfig.RateLimitPerSec = 0
	uCfg.TCPConfig.MaxInFlightPerConn = 64
	srv, err := NewServer(uCfg)
	if err != nil {
		b.Fatal(err)
	}
	srv.HTTP().Get("/mix", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})
	srv.WS().On("mix.ws", func(c *WSContext) error {
		return c.Reply(200, "ok")
	})
	srv.TCP().Route("MIX.TCP", func(c *TCPContext) error {
		return c.ReplyString(200, "ok")
	})
	srv.UDP().Route("MIX.UDP", func(c *UDPContext) error {
		return c.ReplyBytes(UDPStatusOK, []byte("ok"))
	})

	ctx := context.Background()
	if err := srv.Start(ctx); err != nil {
		b.Fatal(err)
	}
	defer func() { _ = srv.Shutdown(ctx) }()

	addr := srv.Addr()
	httpClient := &http.Client{Transport: &http.Transport{MaxIdleConnsPerHost: 32}}
	wsCli, err := DialWS(ctx, "ws://"+addr+"/ws", DefaultWSClientConfig())
	if err != nil {
		b.Fatal(err)
	}
	defer wsCli.Close(CloseNormalClosure, "done")
	cCfg := DefaultTCPClientConfig(addr)
	cCfg.PoolMaxActive = 4
	cCfg.MaxInFlightPerConn = 64
	tcpCli, err := NewTCPClient(cCfg)
	if err != nil {
		b.Fatal(err)
	}
	defer tcpCli.Close()
	if _, err := tcpCli.Call(ctx, TCPRequest{Route: "MIX.TCP", Payload: []byte("ping")}); err != nil {
		b.Fatal(err)
	}
	udpCli, err := NewUDPClient(DefaultUDPClientConfig(addr))
	if err != nil {
		b.Fatal(err)
	}
	defer udpCli.Close()

	var seq atomic.Uint64
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			switch seq.Add(1) & 3 {
			case 0:
				resp, err := httpClient.Get("http://" + addr + "/mix")
				if err != nil {
					b.Fatal(err)
				}
				_, _ = io.Copy(io.Discard, resp.Body)
				_ = resp.Body.Close()
			case 1:
				if _, err := wsCli.Call(ctx, "mix.ws", strings.Repeat("a", 8)); err != nil {
					b.Fatal(err)
				}
			case 2:
				if _, err := tcpCli.Call(ctx, TCPRequest{Route: "MIX.TCP", Payload: []byte("ping")}); err != nil {
					b.Fatal(err)
				}
			case 3:
				if _, err := udpCli.Call(ctx, UDPRequest{Route: "MIX.UDP", Payload: []byte("ping"), Idempotent: true}); err != nil {
					b.Fatal(err)
				}
			}
		}
	})
	b.StopTimer()
	httpClient.CloseIdleConnections()
}
