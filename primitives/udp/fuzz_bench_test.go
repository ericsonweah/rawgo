package rawudp

import (
	"bytes"
	"context"
	"net"
	"testing"
	"time"
)

func FuzzDecodeEnvelope(f *testing.F) {
	valid, _ := EncodeEnvelope(&Envelope{
		Version:    EnvelopeVersion1,
		Type:       MsgRequest,
		Flags:      FlagIdempotent,
		StatusCode: StatusOK,
		RequestID:  42,
		Route:      "SENSOR.REPORT",
		Metadata:   map[string]string{"env": "prod"},
		Payload:    []byte(`{"temp":21.5}`),
	})
	comp, _ := EncodeEnvelope(&Envelope{
		Version:   EnvelopeVersion1,
		Type:      MsgDatagram,
		Flags:     FlagCompressed,
		RequestID: 99,
		Route:     "LOG.BATCH",
		Payload:   bytes.Repeat([]byte("line\n"), 50),
	})
	f.Add(valid)
	f.Add(comp)
	f.Add([]byte("RU\x01\x02\x00\x00\x00\xc8"))

	f.Fuzz(func(t *testing.T, raw []byte) {
		env, err := DecodeEnvelope(raw, 4096)
		if err == nil && env != nil {
			if len(env.Payload) > 4096 {
				t.Fatalf("decompressed payload %d exceeded limit 4096", len(env.Payload))
			}
		}
	})
}

func FuzzFragmentAssembler(f *testing.F) {
	f.Add(uint16(0), uint16(2), uint32(20), uint32(0), []byte("0123456789"))
	f.Add(uint16(1), uint16(2), uint32(20), uint32(10), []byte("abcdefghij"))

	f.Fuzz(func(t *testing.T, idx, total uint16, totalBytes, offset uint32, chunk []byte) {
		fa := NewFragmentAssembler(FragmentAssemblerConfig{
			MaxActiveAssemblies:  8,
			MaxAssembliesPerPeer: 4,
			MaxMessageBytes:      1024,
			MaxFragmentsPerMsg:   16,
			AssemblyTTL:          time.Second,
		})
		payload := make([]byte, FragmentHeaderBytes+len(chunk))
		payload[0], payload[1] = byte(idx>>8), byte(idx)
		payload[2], payload[3] = byte(total>>8), byte(total)
		payload[4], payload[5], payload[6], payload[7] = byte(totalBytes>>24), byte(totalBytes>>16), byte(totalBytes>>8), byte(totalBytes)
		payload[8], payload[9], payload[10], payload[11] = byte(offset>>24), byte(offset>>16), byte(offset>>8), byte(offset)
		copy(payload[FragmentHeaderBytes:], chunk)

		_, _, _ = fa.ProcessFragment("127.0.0.1", &Envelope{
			Version:   EnvelopeVersion1,
			Type:      MsgFragment,
			RequestID: 1,
			Route:     "TEST",
			Payload:   payload,
		})
	})
}

func FuzzRouterMatch(f *testing.F) {
	f.Add("PING")
	f.Add("METRIC us-east cpu")
	f.Add("STREAM a/b/c")

	r := NewRouter()
	r.Route("PING", func(_ *Context) error { return nil })
	r.Route("METRIC :region :name", func(_ *Context) error { return nil })
	r.Route("STREAM *path", func(_ *Context) error { return nil })
	r.Freeze()

	f.Fuzz(func(t *testing.T, input string) {
		_, _, _ = r.Match(input)
	})
}

func BenchmarkRouterStaticMatch(b *testing.B) {
	r := NewRouter()
	r.Route("HEALTH.PING", func(_ *Context) error { return nil })
	r.Route("METRIC.INGEST", func(_ *Context) error { return nil })
	r.Freeze()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _, ok := r.Match("METRIC.INGEST")
		if !ok {
			b.Fatal("expected match")
		}
	}
}

func BenchmarkRouterParamMatch(b *testing.B) {
	r := NewRouter()
	r.Route("METRIC :region :service :name", func(_ *Context) error { return nil })
	r.Freeze()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _, ok := r.Match("METRIC us-east billing latency")
		if !ok {
			b.Fatal("expected match")
		}
	}
}

func BenchmarkEnvelopeEncodeDecodeSmall(b *testing.B) {
	env := &Envelope{
		Version:    EnvelopeVersion1,
		Type:       MsgRequest,
		Flags:      FlagIdempotent,
		StatusCode: StatusOK,
		RequestID:  1001,
		Route:      "METRIC.RECORD",
		Payload:    bytes.Repeat([]byte("x"), 64),
	}
	b.ReportAllocs()
	b.SetBytes(64)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		wire, err := EncodeEnvelope(env)
		if err != nil {
			b.Fatal(err)
		}
		if _, err := DecodeEnvelope(wire, 4096); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkPacketProtectorAESGCM(b *testing.B) {
	key := []byte("0123456789abcdef0123456789abcdef")
	pp, err := NewPacketProtector(SecurityModeAESGCM, "k1", key, time.Minute, 65536)
	if err != nil {
		b.Fatal(err)
	}
	payload := bytes.Repeat([]byte("a"), 64)
	b.ReportAllocs()
	b.SetBytes(64)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		env := &Envelope{
			Version:   EnvelopeVersion1,
			Type:      MsgRequest,
			RequestID: uint64(i + 1),
			Route:     "VAULT.OP",
			Payload:   payload,
		}
		if err := pp.Protect(env); err != nil {
			b.Fatal(err)
		}
		if err := pp.VerifyAndUnprotect(env); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkEndToEndCorrelatedRPC_SmallPayload(b *testing.B) {
	cfg := DefaultServerConfig()
	cfg.MaxInFlight = 1 // Synchronous fast-path reader loop
	srv, err := NewServer(cfg)
	if err != nil {
		b.Fatal(err)
	}
	srv.Router().Route("ECHO", func(c *Context) error {
		return c.ReplyBytes(StatusOK, c.Payload)
	})
	pc, err := srv.Listen()
	if err != nil {
		b.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = srv.ServePacketConn(ctx, pc, true) }()
	defer func() { _ = srv.Shutdown(context.Background()) }()

	cli, err := NewClient(DefaultClientConfig(srv.Addr().String()))
	if err != nil {
		b.Fatal(err)
	}
	defer func() { _ = cli.Close() }()

	payload := bytes.Repeat([]byte("m"), 64)
	req := Request{
		Route:      "ECHO",
		Payload:    payload,
		Idempotent: true,
	}

	b.ReportAllocs()
	b.SetBytes(64)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := cli.Call(ctx, req); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkEndToEndNativeUDPBaseline_SmallPayload(b *testing.B) {
	sAddr, err := net.ResolveUDPAddr("udp", "127.0.0.1:0")
	if err != nil {
		b.Fatal(err)
	}
	sConn, err := net.ListenUDP("udp", sAddr)
	if err != nil {
		b.Fatal(err)
	}
	defer func() { _ = sConn.Close() }()

	go func() {
		buf := make([]byte, 2048)
		for {
			n, raddr, rErr := sConn.ReadFromUDP(buf)
			if rErr != nil {
				return
			}
			_, _ = sConn.WriteToUDP(buf[:n], raddr)
		}
	}()

	cConn, err := net.DialUDP("udp", nil, sConn.LocalAddr().(*net.UDPAddr))
	if err != nil {
		b.Fatal(err)
	}
	defer func() { _ = cConn.Close() }()

	payload := bytes.Repeat([]byte("m"), 64)
	readBuf := make([]byte, 2048)

	b.ReportAllocs()
	b.SetBytes(64)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := cConn.Write(payload); err != nil {
			b.Fatal(err)
		}
		if _, err := cConn.Read(readBuf); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkEndToEndCorrelatedRPC_MTU1200(b *testing.B) {
	cfg := DefaultServerConfig()
	cfg.MaxInFlight = 1
	srv, err := NewServer(cfg)
	if err != nil {
		b.Fatal(err)
	}
	srv.Router().Route("BULK", func(c *Context) error {
		return c.ReplyBytes(StatusOK, c.Payload)
	})
	pc, err := srv.Listen()
	if err != nil {
		b.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = srv.ServePacketConn(ctx, pc, true) }()
	defer func() { _ = srv.Shutdown(context.Background()) }()

	cli, err := NewClient(DefaultClientConfig(srv.Addr().String()))
	if err != nil {
		b.Fatal(err)
	}
	defer func() { _ = cli.Close() }()

	payload := bytes.Repeat([]byte("b"), 1100)
	req := Request{
		Route:      "BULK",
		Payload:    payload,
		Idempotent: true,
	}

	b.ReportAllocs()
	b.SetBytes(1100)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := cli.Call(ctx, req); err != nil {
			b.Fatal(err)
		}
	}
}
