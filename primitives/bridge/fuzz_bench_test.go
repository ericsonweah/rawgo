package bridge

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"testing"
	"time"
)

// FuzzDecodeBridgeV1Frame fuzzes rawgo.bridge/v1 binary frame decoding and round-trip encoding
// under strict small memory caps so malformed/adversarial headers never panic or over-allocate.
func FuzzDecodeBridgeV1Frame(f *testing.F) {
	valid, _ := EncodeFrameBytes(&Frame{
		VersionMajor:  WireMajorVersion,
		VersionMinor:  WireMinorVersion,
		Type:          FrameCall,
		Flags:         FlagEndStream,
		CorrelationID: 42,
		Meta:          []byte(`{"operation":"echo"}`),
		Payload:       []byte("hello-bridge"),
	}, 4096, 8192)
	f.Add(valid)
	f.Add([]byte("RBG1\x01\x00\x03\x01\x00\x00\x00\x00\x00\x00\x00\x01\xff\xff\xff\xff\x00\x00\x00\x00"))
	f.Add([]byte("HTTP/1.1 200 OK\r\n\r\n"))
	f.Add([]byte{})

	f.Fuzz(func(t *testing.T, data []byte) {
		frame, err := DecodeFrameBytes(data, 1024, 2048)
		if err != nil {
			return
		}
		reencoded, encErr := EncodeFrameBytes(frame, 1024, 2048)
		if encErr != nil {
			t.Fatalf("EncodeFrameBytes failed on decoded valid frame: %v", encErr)
		}
		roundTrip, rtErr := DecodeFrameBytes(reencoded, 1024, 2048)
		if rtErr != nil {
			t.Fatalf("round-trip DecodeFrameBytes failed: %v", rtErr)
		}
		if roundTrip.Type != frame.Type || roundTrip.CorrelationID != frame.CorrelationID ||
			!bytes.Equal(roundTrip.Meta, frame.Meta) || !bytes.Equal(roundTrip.Payload, frame.Payload) {
			t.Fatalf("round-trip frame mismatch")
		}
	})
}

// FuzzDestinationPolicySSRF fuzzes outbound TargetEndpoint validation to ensure SSRF / link-local /
// path-traversal checks never panic on arbitrary network and address strings.
func FuzzDestinationPolicySSRF(f *testing.F) {
	f.Add("tcp", "127.0.0.1:8080")
	f.Add("tcp", "169.254.169.254:80")
	f.Add("tcp", "[::1]:9000")
	f.Add("unix", "/tmp/../etc/passwd")
	f.Add("udp", "0.0.0.0:53")

	policy := DestinationPolicy{
		AllowLoopback:             true,
		AllowPrivateNetworks:      false,
		AllowPublicNetworks:       false,
		AllowUnixSockets:          true,
		AllowedUnixSocketPrefixes: []string{"/tmp/rawgo-fuzz-allowed"},
	}

	f.Fuzz(func(_ *testing.T, netName, addr string) {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
		defer cancel()
		_ = policy.ValidateTarget(ctx, TargetEndpoint{Network: netName, Address: addr})
	})
}

// BenchmarkBridgeV1_EncodeDecodeFrame measures pure wire framing & parsing overhead.
func BenchmarkBridgeV1_EncodeDecodeFrame(b *testing.B) {
	meta := []byte(`{"operation":"compute.score","content_type":"application/json"}`)
	payload := bytes.Repeat([]byte("P"), 128)
	frame := &Frame{
		VersionMajor:  WireMajorVersion,
		VersionMinor:  WireMinorVersion,
		Type:          FrameCall,
		Flags:         FlagEndStream,
		CorrelationID: 99,
		Meta:          meta,
		Payload:       payload,
	}

	b.ReportAllocs()
	b.SetBytes(int64(WireHeaderSize + len(meta) + len(payload)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		raw, err := EncodeFrameBytes(frame, DefaultMaxMetaBytes, DefaultMaxPayloadBytes)
		if err != nil {
			b.Fatal(err)
		}
		if _, err := DecodeFrameBytes(raw, DefaultMaxMetaBytes, DefaultMaxPayloadBytes); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkBridgeV1_UnaryCall_Loopback measures end-to-end multiplexed rawgo.bridge/v1 RPC over TCP.
func BenchmarkBridgeV1_UnaryCall_Loopback(b *testing.B) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		b.Fatal(err)
	}
	defer func() { _ = ln.Close() }()

	srv := NewServer(DefaultServerConfig("bench"))
	srv.Handle("bench.echo", func(_ context.Context, call *CallContext) (*CallResponse, error) {
		return &CallResponse{Status: 200, Payload: call.Payload}, nil
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = srv.Serve(ctx, ln) }()

	pool, err := NewClientPool(DefaultClientConfig(TargetEndpoint{Network: "tcp", Address: ln.Addr().String()}))
	if err != nil {
		b.Fatal(err)
	}
	defer func() { _ = pool.Close() }()

	payload := bytes.Repeat([]byte("B"), 64)
	if _, err := pool.Call(ctx, CallRequest{Operation: "bench.echo", Payload: payload}); err != nil {
		b.Fatal(err)
	}

	b.ReportAllocs()
	b.SetBytes(int64(len(payload) * 2))
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			if _, err := pool.Call(ctx, CallRequest{Operation: "bench.echo", Payload: payload}); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.StopTimer()
}

// BenchmarkHTTPRelay_EndToEnd measures HTTP/1.1 relaying through HTTPRelay over loopback TCP.
func BenchmarkHTTPRelay_EndToEnd(b *testing.B) {
	reply := []byte(`{"status":"ok","engine":"bridge"}`)
	upMux := http.NewServeMux()
	upMux.HandleFunc("/bench", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(reply)
	})
	upLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		b.Fatal(err)
	}
	upSrv := &http.Server{Handler: upMux}
	go func() { _ = upSrv.Serve(upLn) }()
	defer func() { _ = upSrv.Close() }()

	relay, err := NewHTTPRelay(DefaultHTTPRelayConfig(TargetEndpoint{Network: "tcp", Address: upLn.Addr().String()}))
	if err != nil {
		b.Fatal(err)
	}
	defer func() { _ = relay.Shutdown(context.Background()) }()

	frontLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		b.Fatal(err)
	}
	frontSrv := &http.Server{Handler: relay}
	go func() { _ = frontSrv.Serve(frontLn) }()
	defer func() { _ = frontSrv.Close() }()

	cli := &http.Client{Transport: &http.Transport{MaxIdleConnsPerHost: 64}}
	targetURL := "http://" + frontLn.Addr().String() + "/bench"
	if resp, err := cli.Get(targetURL); err == nil {
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
	}

	b.ReportAllocs()
	b.SetBytes(int64(len(reply)))
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			resp, err := cli.Get(targetURL)
			if err != nil {
				b.Fatal(err)
			}
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
		}
	})
	b.StopTimer()
	cli.CloseIdleConnections()
}
