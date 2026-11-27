package rawtcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"net"
	"testing"
	"time"
)

// =============================================================================
// Native Go Fuzz Tests for Wire Protocol, Framers, and Router
// =============================================================================

func FuzzDecodeEnvelope(f *testing.F) {
	validEnv, _ := EncodeEnvelope(&Envelope{
		Version:       EnvelopeVersion1,
		Flags:         FlagIdempotent,
		Type:          MsgRequest,
		CorrelationID: 42,
		Route:         "KV GET users/42",
		Meta:          map[string]string{"tenant": "acme"},
		Payload:       []byte(`{"hello":"world"}`),
	}, 4096)
	f.Add(validEnv)
	f.Add([]byte("RT\x01\x00\x01\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x01\x00\x00\x00\x00\x00\x04\x00\x00\x00\x00\x00\x00PING"))
	f.Add([]byte("INVALID_MAGIC_BYTES_0123456789"))

	f.Fuzz(func(t *testing.T, data []byte) {
		env, err := DecodeEnvelope(data, 64<<10)
		if err != nil {
			return
		}
		// Any successfully decoded envelope must round-trip cleanly.
		reEncoded, err := EncodeEnvelope(env, 128<<10)
		if err != nil {
			t.Fatalf("EncodeEnvelope failed on decoded envelope: %v", err)
		}
		dec2, err := DecodeEnvelope(reEncoded, 128<<10)
		if err != nil {
			t.Fatalf("DecodeEnvelope round-trip failed: %v", err)
		}
		if dec2.Route != env.Route || dec2.CorrelationID != env.CorrelationID || !bytes.Equal(dec2.Payload, env.Payload) {
			t.Fatalf("round-trip mismatch: %+v vs %+v", dec2, env)
		}
	})
}

func FuzzLengthPrefixedFramer(f *testing.F) {
	f.Add([]byte{0x00, 0x00, 0x00, 0x04, 'P', 'I', 'N', 'G'})
	f.Add([]byte{0xFF, 0xFF, 0xFF, 0xFF, 'A'})
	f.Add([]byte{0x00, 0x01})

	framer := NewLengthPrefixedFramer(4)
	f.Fuzz(func(t *testing.T, data []byte) {
		br := bufio.NewReader(bytes.NewReader(data))
		frame, err := framer.ReadFrame(br, 4096)
		if err == nil && len(frame) > 4096 {
			t.Fatalf("ReadFrame exceeded maxFrameBytes: %d", len(frame))
		}
	})
}

func FuzzLineFramer(f *testing.F) {
	f.Add([]byte("KV GET users/42\r\n"))
	f.Add([]byte("UNTERMINATED_LINE"))
	f.Add(bytes.Repeat([]byte("X"), 512))

	framer := NewLineFramer('\n')
	f.Fuzz(func(t *testing.T, data []byte) {
		br := bufio.NewReaderSize(bytes.NewReader(data), 32)
		frame, err := framer.ReadFrame(br, 256)
		if err == nil && len(frame) > 256 {
			t.Fatalf("LineFramer exceeded maxFrameBytes: %d", len(frame))
		}
	})
}

func FuzzFixedLengthFramer(f *testing.F) {
	f.Add([]byte("0123456789ABCDEF"))
	f.Add([]byte("SHORT"))
	f.Add([]byte{})

	framer := NewFixedLengthFramer(16)
	f.Fuzz(func(t *testing.T, data []byte) {
		br := bufio.NewReaderSize(bytes.NewReader(data), 16)
		frame, err := framer.ReadFrame(br, 64)
		if err == nil && len(frame) != 16 {
			t.Fatalf("FixedLengthFramer returned wrong length: %d", len(frame))
		}
	})
}

func FuzzRouterMatch(f *testing.F) {
	f.Add("PING")
	f.Add("KV GET users/42")
	f.Add("PUB alerts.critical high cpu usage")
	f.Add("UNKNOWN ROUTE WITH MANY TOKENS 1 2 3 4 5")

	rt := NewRouter()
	rt.Route("PING", func(ctx *Context) error { return nil })
	rt.Route("KV GET :ns/:key", func(ctx *Context) error { return nil })
	rt.Route("PUB :topic *rest", func(ctx *Context) error { return nil })
	rt.Freeze()

	f.Fuzz(func(t *testing.T, input string) {
		_, _, _, _, _, _ = rt.Match(input)
	})
}

// =============================================================================
// Reproducible Performance Benchmarks (rawtcp vs Native net.Conn Baseline)
// =============================================================================

func BenchmarkRouterStaticMatch(b *testing.B) {
	rt := NewRouter()
	rt.Route("PING", func(ctx *Context) error { return nil })
	rt.Route("KV GET :ns/:key", func(ctx *Context) error { return nil })
	rt.Freeze()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _, _, _, _, _ = rt.Match("PING")
	}
}

func BenchmarkRouterParamMatch(b *testing.B) {
	rt := NewRouter()
	rt.Route("PING", func(ctx *Context) error { return nil })
	rt.Route("KV GET :ns/:key", func(ctx *Context) error { return nil })
	rt.Freeze()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _, _, _, _, _ = rt.Match("KV GET tenants/acme-42")
	}
}

func BenchmarkEnvelopeEncodeDecodeSmall(b *testing.B) {
	env := &Envelope{
		Version:       EnvelopeVersion1,
		Type:          MsgRequest,
		CorrelationID: 1001,
		Route:         "KV.GET",
		Payload:       []byte("users:42"),
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		wire, err := EncodeEnvelope(env, 4096)
		if err != nil {
			b.Fatal(err)
		}
		if _, err := DecodeEnvelope(wire, 4096); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkEndToEndMultiplexedRPC_SmallPayload(b *testing.B) {
	sCfg := DefaultServerConfig()
	sCfg.MaxInFlightPerConn = 64
	srv, err := NewServer(sCfg)
	if err != nil {
		b.Fatal(err)
	}
	srv.Router().Route("ECHO", func(ctx *Context) error {
		return ctx.Reply(200, ctx.Envelope.Payload)
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		b.Fatal(err)
	}
	go func() { _ = srv.Serve(ctx, ln) }()
	defer func() {
		shCtx, shCancel := context.WithTimeout(context.Background(), time.Second)
		defer shCancel()
		_ = srv.Shutdown(shCtx)
	}()

	cCfg := DefaultClientConfig(ln.Addr().String())
	cCfg.PoolMaxActive = 4
	cCfg.MaxInFlightPerConn = 64
	client, err := NewClient(cCfg)
	if err != nil {
		b.Fatal(err)
	}
	defer client.Close()

	payload := []byte("hello-rawgo-tcp-benchmark-64bytes-------------------------------")
	if _, err := client.Call(ctx, Request{Route: "ECHO", Payload: payload}); err != nil {
		b.Fatal(err)
	}

	b.ReportAllocs()
	b.SetBytes(int64(len(payload)))
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			if _, err := client.Call(ctx, Request{Route: "ECHO", Payload: payload}); err != nil {
				b.Fatal(err)
			}
		}
	})
}

func BenchmarkEndToEndMultiplexedRPC_Large64KiB(b *testing.B) {
	sCfg := DefaultServerConfig()
	sCfg.MaxInFlightPerConn = 64
	srv, err := NewServer(sCfg)
	if err != nil {
		b.Fatal(err)
	}
	srv.Router().Route("ECHO", func(ctx *Context) error {
		return ctx.Reply(200, ctx.Envelope.Payload)
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		b.Fatal(err)
	}
	go func() { _ = srv.Serve(ctx, ln) }()
	defer func() {
		shCtx, shCancel := context.WithTimeout(context.Background(), time.Second)
		defer shCancel()
		_ = srv.Shutdown(shCtx)
	}()

	cCfg := DefaultClientConfig(ln.Addr().String())
	cCfg.PoolMaxActive = 4
	cCfg.MaxInFlightPerConn = 64
	client, err := NewClient(cCfg)
	if err != nil {
		b.Fatal(err)
	}
	defer client.Close()

	payload := bytes.Repeat([]byte("L"), 64<<10)
	if _, err := client.Call(ctx, Request{Route: "ECHO", Payload: payload}); err != nil {
		b.Fatal(err)
	}

	b.ReportAllocs()
	b.SetBytes(int64(len(payload)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := client.Call(ctx, Request{Route: "ECHO", Payload: payload}); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkEndToEndNativeNetBaseline_SmallPayload(b *testing.B) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		b.Fatal(err)
	}
	defer ln.Close()

	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				var hdr [4]byte
				for {
					if _, err := io.ReadFull(conn, hdr[:]); err != nil {
						return
					}
					n := binary.BigEndian.Uint32(hdr[:])
					buf := make([]byte, 4+n)
					copy(buf[:4], hdr[:])
					if _, err := io.ReadFull(conn, buf[4:]); err != nil {
						return
					}
					if _, err := conn.Write(buf); err != nil {
						return
					}
				}
			}(c)
		}
	}()

	conn, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		b.Fatal(err)
	}
	defer conn.Close()

	payload := []byte("hello-rawgo-tcp-benchmark-64bytes-------------------------------")
	frame := make([]byte, 4+len(payload))
	binary.BigEndian.PutUint32(frame[:4], uint32(len(payload)))
	copy(frame[4:], payload)
	reply := make([]byte, len(frame))

	b.ReportAllocs()
	b.SetBytes(int64(len(payload)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := conn.Write(frame); err != nil {
			b.Fatal(err)
		}
		if _, err := io.ReadFull(conn, reply); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkEndToEndNativeNetBaseline_Large64KiB(b *testing.B) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		b.Fatal(err)
	}
	defer ln.Close()

	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				var hdr [4]byte
				for {
					if _, err := io.ReadFull(conn, hdr[:]); err != nil {
						return
					}
					n := binary.BigEndian.Uint32(hdr[:])
					buf := make([]byte, 4+n)
					copy(buf[:4], hdr[:])
					if _, err := io.ReadFull(conn, buf[4:]); err != nil {
						return
					}
					if _, err := conn.Write(buf); err != nil {
						return
					}
				}
			}(c)
		}
	}()

	conn, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		b.Fatal(err)
	}
	defer conn.Close()

	payload := bytes.Repeat([]byte("L"), 64<<10)
	frame := make([]byte, 4+len(payload))
	binary.BigEndian.PutUint32(frame[:4], uint32(len(payload)))
	copy(frame[4:], payload)
	reply := make([]byte, len(frame))

	b.ReportAllocs()
	b.SetBytes(int64(len(payload)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := conn.Write(frame); err != nil {
			b.Fatal(err)
		}
		if _, err := io.ReadFull(conn, reply); err != nil {
			b.Fatal(err)
		}
	}
}
