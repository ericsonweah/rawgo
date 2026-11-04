package rawws

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
)

type memNetConn struct {
	r      *bytes.Reader
	closed bool
}

func (m *memNetConn) Read(b []byte) (int, error) {
	if m.closed {
		return 0, io.EOF
	}
	return m.r.Read(b)
}
func (m *memNetConn) Write(b []byte) (int, error)        { return len(b), nil }
func (m *memNetConn) Close() error                       { m.closed = true; return nil }
func (m *memNetConn) LocalAddr() net.Addr                { return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 8080} }
func (m *memNetConn) RemoteAddr() net.Addr               { return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 54321} }
func (m *memNetConn) SetDeadline(t time.Time) error      { return nil }
func (m *memNetConn) SetReadDeadline(t time.Time) error  { return nil }
func (m *memNetConn) SetWriteDeadline(t time.Time) error { return nil }

func FuzzReadFrame(f *testing.F) {
	f.Add([]byte{0x81, 0x85, 0x37, 0xfa, 0x21, 0x3d, 0x7f, 0x9f, 0x4d, 0x51, 0x58}, true)
	f.Add([]byte{0x81, 0x05, 'h', 'e', 'l', 'l', 'o'}, false)
	f.Add([]byte{0x88, 0x02, 0x03, 0xe8}, false)
	f.Add([]byte{0x89, 0x00}, false)
	f.Add([]byte{0x82, 0x7e, 0x00, 0x80}, false)

	f.Fuzz(func(t *testing.T, raw []byte, isServer bool) {
		mc := &memNetConn{r: bytes.NewReader(raw)}
		c := newConnFromReadWriter(
			mc,
			bufio.NewReaderSize(mc, 256),
			isServer,
			"",
			"127.0.0.1:54321",
			4096, // tight 4 KiB cap for fuzzing
			100*time.Millisecond,
			100*time.Millisecond,
			100*time.Millisecond,
			true,
			64,
		)
		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		defer cancel()
		_, _, _ = c.ReadMessage(ctx)
	})
}

func FuzzDecodeEnvelope(f *testing.F) {
	f.Add([]byte(`{"v":1,"kind":"request","id":"req-1","route":"rooms.join","payload":{"room":"general"}}`))
	f.Add([]byte(`{"v":1,"kind":"cancel","id":"req-9"}`))
	f.Add([]byte{0x01, 0x02, 'a', 'b', 'c'})

	codec := DefaultJSONCodec()
	binCodec := BinaryOpcodeCodec{}
	f.Fuzz(func(t *testing.T, data []byte) {
		env, err := codec.Decode(OpcodeText, data)
		if err == nil {
			_, _, _ = codec.Encode(env)
		}
		bEnv, bErr := binCodec.Decode(OpcodeBinary, data)
		if bErr == nil {
			_, _, _ = binCodec.Encode(bEnv)
		}
	})
}

func FuzzOriginPolicy(f *testing.F) {
	f.Add("https://app.example.com", "app.example.com")
	f.Add("null", "localhost:8080")
	f.Add("http://sub.tenant.example.com:8080", "api.example.com:8080")

	f.Fuzz(func(t *testing.T, origin, host string) {
		req := &http.Request{
			Method: http.MethodGet,
			Host:   host,
			Header: http.Header{"Origin": []string{origin}},
		}
		p1 := DefaultOriginPolicy()
		_ = p1.Validate(req)

		p2 := OriginPolicy{
			Mode:           OriginAllowList,
			AllowedOrigins: []string{"https://app.example.com", "*.tenant.example.com"},
		}
		_ = p2.Validate(req)
	})
}

func FuzzRouterMatch(f *testing.F) {
	f.Add("rooms.:roomId.messages", "rooms.general.messages")
	f.Add("users/{id}/profile/*", "users/42/profile/avatar")
	f.Add("logs.**", "logs.2026.11.04.error")

	f.Fuzz(func(t *testing.T, pattern, candidate string) {
		r := NewRouter()
		_ = r.RegisterRoute("static.health", func(ctx *Context) error { return nil })
		_ = r.RegisterRoute(pattern, func(ctx *Context) error { return nil })
		_, _, _ = r.Match(candidate)
	})
}

func FuzzPermessageDeflate(f *testing.F) {
	compressed, _ := compressDeflate([]byte(strings.Repeat("hello-deflate-", 20)), 6)
	f.Add(compressed)
	f.Add([]byte{0x00, 0x01, 0x02, 0xff, 0xff})

	f.Fuzz(func(t *testing.T, data []byte) {
		out, err := decompressDeflate(data, 4096)
		if err == nil && len(out) > 4096 {
			t.Fatalf("decompressDeflate exceeded 4096 cap: %d", len(out))
		}
	})
}

func BenchmarkSmallTextMessage(b *testing.B) {
	c1, c2 := net.Pipe()
	defer c1.Close()
	defer c2.Close()

	srvConn := newConnFromReadWriter(c1, bufio.NewReaderSize(c1, 8192), true, "", "pipe", 1<<20, 0, 0, 0, false, 256)
	cliConn := newConnFromReadWriter(c2, bufio.NewReaderSize(c2, 8192), false, "", "pipe", 1<<20, 0, 0, 0, false, 256)

	ctx := context.Background()
	msg := `{"v":1,"kind":"event","route":"telemetry.tick","payload":{"host":"node-01","cpu":42.5,"mem":71.2}}`

	go func() {
		for {
			_, data, err := srvConn.ReadMessage(ctx)
			if err != nil {
				return
			}
			if err := srvConn.WriteMessage(ctx, MessageText, data); err != nil {
				return
			}
		}
	}()

	b.ReportAllocs()
	b.SetBytes(int64(len(msg)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := cliConn.WriteText(ctx, msg); err != nil {
			b.Fatal(err)
		}
		if _, _, err := cliConn.ReadMessage(ctx); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkLargeBinary64KiB(b *testing.B) {
	c1, c2 := net.Pipe()
	defer c1.Close()
	defer c2.Close()

	srvConn := newConnFromReadWriter(c1, bufio.NewReaderSize(c1, 128*1024), true, "", "pipe", 2<<20, 0, 0, 0, false, 256)
	cliConn := newConnFromReadWriter(c2, bufio.NewReaderSize(c2, 128*1024), false, "", "pipe", 2<<20, 0, 0, 0, false, 256)

	ctx := context.Background()
	payload := bytes.Repeat([]byte("R"), 64*1024)

	go func() {
		for {
			_, data, err := srvConn.ReadMessage(ctx)
			if err != nil {
				return
			}
			if err := srvConn.WriteBinary(ctx, data); err != nil {
				return
			}
		}
	}()

	b.ReportAllocs()
	b.SetBytes(int64(len(payload)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := cliConn.WriteBinary(ctx, payload); err != nil {
			b.Fatal(err)
		}
		if _, _, err := cliConn.ReadMessage(ctx); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkBidirectionalRPC(b *testing.B) {
	router := NewRouter()
	router.On("bench.echo", func(ctx *Context) error {
		return ctx.Reply(200, ctx.Envelope().Payload)
	})
	cfg := DefaultServerConfig()
	cfg.RateLimitPerSec = 0 // disable rate limiter for throughput benchmark
	upCfg := DefaultUpgraderConfig()
	upCfg.EnableCompression = false
	cfg.Upgrader = *NewUpgrader(upCfg)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		b.Fatal(err)
	}
	srv := NewServer(cfg, router)
	srvCtx, srvCancel := context.WithCancel(context.Background())
	go func() { _ = srv.Serve(srvCtx, ln) }()
	defer func() {
		srvCancel()
		_ = srv.Shutdown(context.Background())
	}()

	cli, err := Dial(context.Background(), "ws://"+ln.Addr().String(), DefaultClientConfig())
	if err != nil {
		b.Fatal(err)
	}
	defer cli.Close(CloseNormalClosure, "done")

	ctx := context.Background()
	rawPayload := []byte(`{"seq":1,"status":"active"}`)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := cli.Call(ctx, "bench.echo", rawPayload); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkRoomBroadcastFanOut(b *testing.B) {
	hub := NewHub(128, 1000, nil)
	ctx := context.Background()
	const numSubscribers = 64
	sessions := make([]*Session, numSubscribers)

	for i := 0; i < numSubscribers; i++ {
		s := newSession(
			"sub-"+string(rune('A'+i)),
			nil,
			nil,
			hub,
			DefaultJSONCodec(),
			1024,
			16*1024*1024,
			SlowConsumerDropOldest,
			16,
			nil,
		)
		hub.registerSession(s)
		if err := hub.JoinRoom(ctx, s, "market.btcusd"); err != nil {
			b.Fatal(err)
		}
		sessions[i] = s
	}

	env, _ := NewEventEnvelope("market.tick", map[string]any{"price": 94250.5, "vol": 1.25})
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _, _ = hub.PublishToRoom(ctx, nil, "default", "market.btcusd", env, false)
	}
}

func BenchmarkPermessageDeflate(b *testing.B) {
	payload := []byte(strings.Repeat(`{"route":"telemetry.metrics","cpu":41.2,"mem":68.4,"region":"us-east-1"},`, 50))
	b.ReportAllocs()
	b.SetBytes(int64(len(payload)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		comp, err := compressDeflate(payload, 6)
		if err != nil {
			b.Fatal(err)
		}
		if _, err := decompressDeflate(comp, 1<<20); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkRouterStaticAndPatternMatch(b *testing.B) {
	r := NewRouter()
	r.On("system.health", func(ctx *Context) error { return nil })
	r.On("rooms.:roomId.messages.create", func(ctx *Context) error { return nil })
	r.On("telemetry.regions.*.nodes.**", func(ctx *Context) error { return nil })
	r.Freeze()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _, _ = r.Match("system.health")
		_, _, _ = r.Match("rooms.general.messages.create")
	}
}
