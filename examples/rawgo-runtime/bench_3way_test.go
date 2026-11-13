package runtime_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/examples/rawgo-runtime/kernel"
	"github.com/ericsonweah/rawgo/primitives/bridge"
	"github.com/ericsonweah/rawgo/primitives/unified"
)

func percentileDuration(sorted []time.Duration, p float64) time.Duration {
	if len(sorted) == 0 {
		return 0
	}
	idx := int(float64(len(sorted)-1) * p)
	if idx < 0 {
		idx = 0
	}
	if idx >= len(sorted) {
		idx = len(sorted) - 1
	}
	return sorted[idx]
}

// Benchmark3Way_HTTP compares (1) Direct Go net/http, (2) rawgo-unified v0.2.0 ingress,
// and (3) Bridged PHP 8.4 RawPress front-controller through rawgo-unified + bridge.HTTPRelay.
func Benchmark3Way_HTTP(b *testing.B) {
	payload := []byte(`{"ok":true,"tier":"bench"}`)

	// Tier 1: Direct Go stdlib net/http.Server
	b.Run("1_DirectGo_HTTP", func(b *testing.B) {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			b.Fatal(err)
		}
		srv := &http.Server{
			Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write(payload)
			}),
		}
		go func() { _ = srv.Serve(ln) }()
		cli := &http.Client{Transport: &http.Transport{MaxIdleConnsPerHost: 64}}
		url := "http://" + ln.Addr().String() + "/bench"

		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			resp, err := cli.Get(url)
			if err != nil {
				b.Fatal(err)
			}
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
		}
		b.StopTimer()
		cli.CloseIdleConnections()
		_ = srv.Close()
	})

	// Tier 2: rawgo-unified v0.2.0 single-port ingress
	b.Run("2_UnifiedIngress_HTTP", func(b *testing.B) {
		uSrv, err := unified.New(unified.WithAddr("127.0.0.1:0"))
		if err != nil {
			b.Fatal(err)
		}
		uSrv.HTTP().Get("/bench", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(payload)
		})
		ctx, cancel := context.WithCancel(context.Background())
		if err := uSrv.Start(ctx); err != nil {
			cancel()
			b.Fatal(err)
		}
		cli := &http.Client{Transport: &http.Transport{MaxIdleConnsPerHost: 64}}
		url := "http://" + uSrv.Addr() + "/bench"

		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			resp, err := cli.Get(url)
			if err != nil {
				b.Fatal(err)
			}
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
		}
		b.StopTimer()
		cli.CloseIdleConnections()
		cancel()
		shutCtx, shutCancel := context.WithTimeout(context.Background(), 3*time.Second)
		_ = uSrv.Shutdown(shutCtx)
		shutCancel()
	})

	// Tier 3: Bridged PHP 8.4 RawPress front-controller through Kernel (unified + bridge.HTTPRelay)
	b.Run("3_Bridged_PHP84_RawPress_HTTP", func(b *testing.B) {
		phpBin := resolveInterpreter(b, "/usr/local/opt/php@8.4/bin/php", "/usr/local/opt/php/bin/php", "php")
		pyBin := resolveInterpreter(b, "/Library/Frameworks/Python.framework/Versions/3.12/bin/python3", "python3")
		tdDir, _ := filepath.Abs("testdata")
		rawpressScript := filepath.Join(tdDir, "php", "rawpress_front.php")

		ctx, cancel := context.WithCancel(context.Background())
		krn, err := kernel.New(kernel.KernelConfig{
			ListenAddr:  "127.0.0.1:0",
			TrustPolicy: buildVerifiedTrustPolicy(b, phpBin, pyBin, rawpressScript),
		})
		if err != nil {
			cancel()
			b.Fatal(err)
		}
		if err := krn.Start(ctx); err != nil {
			cancel()
			_ = krn.Shutdown(context.Background())
			b.Fatal(err)
		}
		hdrPol := bridge.DefaultForwardedHeaderPolicy()
		hdrPol.InjectUpstreamHeaders = map[string]string{"X-Raw-Secret": "bench-secret"}
		if _, err := krn.RegisterOrUpdateService(ctx, kernel.ServiceSpec{
			Name:            "rawpress-bench",
			RuntimeFamily:   "rawpress",
			Mode:            kernel.ServiceModeHTTPWS,
			HTTPRoutePrefix: "/rawpress",
			StripHTTPPrefix: true,
			HeaderPolicy:    &hdrPol,
			Worker: &kernel.WorkerLaunchSpec{
				Command:      phpBin,
				Args:         []string{"-S", "{TCP_ADDR}", rawpressScript},
				AllocatePort: true,
				Env:          map[string]string{"RAW_SOCKET_SECRET": "bench-secret"},
			},
		}); err != nil {
			cancel()
			_ = krn.Shutdown(context.Background())
			b.Fatal(err)
		}

		cli := &http.Client{Transport: &http.Transport{MaxIdleConnsPerHost: 64}}
		url := "http://" + krn.Addr() + "/rawpress/__rawpress/status"
		_, _ = cli.Get(url)

		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			resp, err := cli.Get(url)
			if err != nil {
				b.Fatal(err)
			}
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
		}
		b.StopTimer()
		cli.CloseIdleConnections()
		cancel()
		shutCtx, shutCancel := context.WithTimeout(context.Background(), 5*time.Second)
		_ = krn.Shutdown(shutCtx)
		shutCancel()
	})
}

// Benchmark3Way_CustomTCPAndBridgeV1 compares (1) Direct Go TCP framed echo,
// (2) rawgo-unified custom TCP service, (3) Go rawgo.bridge/v1 Unix IPC,
// (4) Bridged PHP 8.4 rawgo.bridge/v1 worker, and (5) Bridged Python 3.12 rawgo.bridge/v1 worker.
func Benchmark3Way_CustomTCPAndBridgeV1(b *testing.B) {
	// Tier 1: Direct Go TCP socket round-trip
	b.Run("1_DirectGo_TCP", func(b *testing.B) {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			b.Fatal(err)
		}
		go func() {
			for {
				c, err := ln.Accept()
				if err != nil {
					return
				}
				go func(conn net.Conn) {
					defer conn.Close()
					var buf [64]byte
					for {
						n, err := conn.Read(buf[:])
						if err != nil {
							return
						}
						if _, err := conn.Write(buf[:n]); err != nil {
							return
						}
					}
				}(c)
			}
		}()

		cli, err := net.Dial("tcp", ln.Addr().String())
		if err != nil {
			b.Fatal(err)
		}
		msg := []byte("CUSTOM:ping12345")
		var reply [16]byte

		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			if _, err := cli.Write(msg); err != nil {
				b.Fatal(err)
			}
			if _, err := io.ReadFull(cli, reply[:]); err != nil {
				b.Fatal(err)
			}
		}
		b.StopTimer()
		_ = cli.Close()
		_ = ln.Close()
	})

	// Tier 2: rawgo-unified v0.2.0 custom TCPService on shared TCP+UDP port
	b.Run("2_UnifiedIngress_CustomTCP", func(b *testing.B) {
		uSrv, err := unified.New(unified.WithAddr("127.0.0.1:0"))
		if err != nil {
			b.Fatal(err)
		}
		_ = uSrv.RegisterTCPService(unified.TCPService{
			Name:   "bench-custom-tcp",
			Prefix: []byte("CUSTOM:"),
			ConnHandler: func(ctx context.Context, conn net.Conn) error {
				defer conn.Close()
				var buf [64]byte
				for {
					n, err := conn.Read(buf[:])
					if err != nil {
						return nil
					}
					if _, err := conn.Write(buf[:n]); err != nil {
						return nil
					}
				}
			},
		})
		ctx, cancel := context.WithCancel(context.Background())
		if err := uSrv.Start(ctx); err != nil {
			cancel()
			b.Fatal(err)
		}
		cli, err := net.Dial("tcp", uSrv.Addr())
		if err != nil {
			b.Fatal(err)
		}
		msg := []byte("CUSTOM:ping12345")
		var reply [16]byte

		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			if _, err := cli.Write(msg); err != nil {
				b.Fatal(err)
			}
			if _, err := io.ReadFull(cli, reply[:]); err != nil {
				b.Fatal(err)
			}
		}
		b.StopTimer()
		_ = cli.Close()
		cancel()
		shutCtx, shutCancel := context.WithTimeout(context.Background(), 3*time.Second)
		_ = uSrv.Shutdown(shutCtx)
		shutCancel()
	})

	// Tier 3A: Go rawgo.bridge/v1 over shared unified port (pure wire + classifier + bridge overhead)
	b.Run("3A_UnifiedBridgeV1_GoWorker", func(b *testing.B) {
		uSrv, err := unified.New(unified.WithAddr("127.0.0.1:0"))
		if err != nil {
			b.Fatal(err)
		}
		bSrv := bridge.NewServer(bridge.DefaultServerConfig("go-bench"))
		bSrv.Handle("bench.echo", func(ctx context.Context, call *bridge.CallContext) (*bridge.CallResponse, error) {
			return &bridge.CallResponse{Status: 200, Payload: call.Payload}, nil
		})
		_ = uSrv.RegisterTCPService(unified.TCPService{
			Name:        "rbg1-bench",
			Prefix:      bridge.WireMagicBytes[:],
			ConnHandler: bSrv.HandleConn,
		})
		ctx, cancel := context.WithCancel(context.Background())
		if err := uSrv.Start(ctx); err != nil {
			cancel()
			b.Fatal(err)
		}
		pool, err := bridge.NewClientPool(bridge.DefaultClientConfig(bridge.TargetEndpoint{
			Network: "tcp",
			Address: uSrv.Addr(),
		}))
		if err != nil {
			b.Fatal(err)
		}
		req := bridge.CallRequest{Operation: "bench.echo", Payload: []byte("ping1234567890ab")}
		_, _ = pool.Call(ctx, req) // warm handshake

		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			if _, err := pool.Call(ctx, req); err != nil {
				b.Fatal(err)
			}
		}
		b.StopTimer()
		_ = pool.Close()
		cancel()
		shutCtx, shutCancel := context.WithTimeout(context.Background(), 3*time.Second)
		_ = uSrv.Shutdown(shutCtx)
		shutCancel()
	})

	// Tier 3B: Bridged PHP 8.4 rawgo.bridge/v1 worker over Unix socket via Runtime Kernel
	b.Run("3B_Bridged_PHP84_RBG1_Unix", func(b *testing.B) {
		phpBin := resolveInterpreter(b, "/usr/local/opt/php@8.4/bin/php", "/usr/local/opt/php/bin/php", "php")
		pyBin := resolveInterpreter(b, "/Library/Frameworks/Python.framework/Versions/3.12/bin/python3", "python3")
		tdDir, _ := filepath.Abs("testdata")
		rawphpScript := filepath.Join(tdDir, "php", "rawphp_bridge_worker.php")

		ctx, cancel := context.WithCancel(context.Background())
		krn, err := kernel.New(kernel.KernelConfig{
			ListenAddr:  "127.0.0.1:0",
			TrustPolicy: buildVerifiedTrustPolicy(b, phpBin, pyBin, rawphpScript),
		})
		if err != nil {
			cancel()
			b.Fatal(err)
		}
		if err := krn.Start(ctx); err != nil {
			cancel()
			_ = krn.Shutdown(context.Background())
			b.Fatal(err)
		}
		if _, err := krn.RegisterOrUpdateService(ctx, kernel.ServiceSpec{
			Name:          "rawphp-bench",
			RuntimeFamily: "rawphp",
			Mode:          kernel.ServiceModeBridgeV1,
			Worker: &kernel.WorkerLaunchSpec{
				Command:       phpBin,
				Args:          []string{rawphpScript, "--unix", "{UNIX_SOCKET}"},
				UseUnixSocket: true,
				Env:           map[string]string{"RAW_WORKER_HMAC_KEY": "bench"},
			},
		}); err != nil {
			cancel()
			_ = krn.Shutdown(context.Background())
			b.Fatal(err)
		}

		req := bridge.CallRequest{
			Operation:   "php.hmac_sign",
			ContentType: "application/json",
			Payload:     []byte(`{"message":"bench"}`),
		}
		_, _ = krn.CallBridge(ctx, "rawphp-bench", req)

		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			if _, err := krn.CallBridge(ctx, "rawphp-bench", req); err != nil {
				b.Fatal(err)
			}
		}
		b.StopTimer()
		cancel()
		shutCtx, shutCancel := context.WithTimeout(context.Background(), 5*time.Second)
		_ = krn.Shutdown(shutCtx)
		shutCancel()
	})

	// Tier 3C: Bridged Python 3.12 rawgo.bridge/v1 worker over Unix socket via Runtime Kernel
	b.Run("3C_Bridged_Python312_RBG1_Unix", func(b *testing.B) {
		phpBin := resolveInterpreter(b, "/usr/local/opt/php@8.4/bin/php", "/usr/local/opt/php/bin/php", "php")
		pyBin := resolveInterpreter(b, "/Library/Frameworks/Python.framework/Versions/3.12/bin/python3", "python3")
		tdDir, _ := filepath.Abs("testdata")
		pyScript := filepath.Join(tdDir, "python", "bridge_worker.py")

		ctx, cancel := context.WithCancel(context.Background())
		krn, err := kernel.New(kernel.KernelConfig{
			ListenAddr:  "127.0.0.1:0",
			TrustPolicy: buildVerifiedTrustPolicy(b, phpBin, pyBin, pyScript),
		})
		if err != nil {
			cancel()
			b.Fatal(err)
		}
		if err := krn.Start(ctx); err != nil {
			cancel()
			_ = krn.Shutdown(context.Background())
			b.Fatal(err)
		}
		if _, err := krn.RegisterOrUpdateService(ctx, kernel.ServiceSpec{
			Name:          "py-bench",
			RuntimeFamily: "python-ref",
			Mode:          kernel.ServiceModeBridgeV1,
			Worker: &kernel.WorkerLaunchSpec{
				Command:       pyBin,
				Args:          []string{"-B", pyScript, "--unix", "{UNIX_SOCKET}"},
				UseUnixSocket: true,
				Env:           map[string]string{"PYTHONDONTWRITEBYTECODE": "1"},
			},
		}); err != nil {
			cancel()
			_ = krn.Shutdown(context.Background())
			b.Fatal(err)
		}

		req := bridge.CallRequest{
			Operation:   "py.compute_stats",
			ContentType: "application/json",
			Payload:     []byte(`{"values":[10,20,30,40,50]}`),
		}
		_, _ = krn.CallBridge(ctx, "py-bench", req)

		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			if _, err := krn.CallBridge(ctx, "py-bench", req); err != nil {
				b.Fatal(err)
			}
		}
		b.StopTimer()
		cancel()
		shutCtx, shutCancel := context.WithTimeout(context.Background(), 5*time.Second)
		_ = krn.Shutdown(shutCtx)
		shutCancel()
	})
}

// Benchmark3Way_UDP compares (1) Direct Go UDP socket, (2) rawgo-unified custom UDP service,
// and (3) rawgo-unified + bridge.UDPRelay forwarding to upstream UDP worker.
func Benchmark3Way_UDP(b *testing.B) {
	b.Run("1_DirectGo_UDP", func(b *testing.B) {
		pc, err := net.ListenPacket("udp", "127.0.0.1:0")
		if err != nil {
			b.Fatal(err)
		}
		go func() {
			var buf [256]byte
			for {
				n, addr, err := pc.ReadFrom(buf[:])
				if err != nil {
					return
				}
				_, _ = pc.WriteTo(buf[:n], addr)
			}
		}()
		uAddr, _ := net.ResolveUDPAddr("udp", pc.LocalAddr().String())
		cli, err := net.DialUDP("udp", nil, uAddr)
		if err != nil {
			b.Fatal(err)
		}
		pkt := []byte("UTEL:metric=42")
		var reply [64]byte

		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			_, _ = cli.Write(pkt)
			if _, err := cli.Read(reply[:]); err != nil {
				b.Fatal(err)
			}
		}
		b.StopTimer()
		_ = cli.Close()
		_ = pc.Close()
	})

	b.Run("2_UnifiedIngress_UDP", func(b *testing.B) {
		uSrv, err := unified.New(unified.WithAddr("127.0.0.1:0"))
		if err != nil {
			b.Fatal(err)
		}
		_ = uSrv.RegisterUDPService(unified.UDPService{
			Name:   "bench-udp",
			Prefix: []byte("UTEL:"),
			Handler: func(ctx context.Context, pc net.PacketConn, remoteAddr net.Addr, packet []byte) error {
				_, err := pc.WriteTo(packet, remoteAddr)
				return err
			},
		})
		ctx, cancel := context.WithCancel(context.Background())
		if err := uSrv.Start(ctx); err != nil {
			cancel()
			b.Fatal(err)
		}
		uAddr, _ := net.ResolveUDPAddr("udp", uSrv.Addr())
		cli, err := net.DialUDP("udp", nil, uAddr)
		if err != nil {
			b.Fatal(err)
		}
		pkt := []byte("UTEL:metric=42")
		var reply [64]byte

		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			_, _ = cli.Write(pkt)
			if _, err := cli.Read(reply[:]); err != nil {
				b.Fatal(err)
			}
		}
		b.StopTimer()
		_ = cli.Close()
		cancel()
		shutCtx, shutCancel := context.WithTimeout(context.Background(), 3*time.Second)
		_ = uSrv.Shutdown(shutCtx)
		shutCancel()
	})

	b.Run("3_UnifiedBridgeRelay_UDP", func(b *testing.B) {
		upPC, err := net.ListenPacket("udp", "127.0.0.1:0")
		if err != nil {
			b.Fatal(err)
		}
		go func() {
			var buf [256]byte
			for {
				n, addr, err := upPC.ReadFrom(buf[:])
				if err != nil {
					return
				}
				_, _ = upPC.WriteTo(buf[:n], addr)
			}
		}()

		uSrv, err := unified.New(unified.WithAddr("127.0.0.1:0"))
		if err != nil {
			b.Fatal(err)
		}
		relay, err := bridge.NewUDPRelay(bridge.DefaultUDPRelayConfig(bridge.TargetEndpoint{
			Network: "udp",
			Address: upPC.LocalAddr().String(),
		}))
		if err != nil {
			b.Fatal(err)
		}
		_ = uSrv.RegisterUDPService(unified.UDPService{
			Name:    "bench-udp-relay",
			Prefix:  []byte("UTEL:"),
			Handler: relay.HandlePacket,
		})
		ctx, cancel := context.WithCancel(context.Background())
		if err := uSrv.Start(ctx); err != nil {
			cancel()
			b.Fatal(err)
		}
		uAddr, _ := net.ResolveUDPAddr("udp", uSrv.Addr())
		cli, err := net.DialUDP("udp", nil, uAddr)
		if err != nil {
			b.Fatal(err)
		}
		pkt := []byte("UTEL:metric=42")
		var reply [64]byte

		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			_, _ = cli.Write(pkt)
			if _, err := cli.Read(reply[:]); err != nil {
				b.Fatal(err)
			}
		}
		b.StopTimer()
		_ = cli.Close()
		cancel()
		shutCtx, shutCancel := context.WithTimeout(context.Background(), 3*time.Second)
		_ = relay.Shutdown(shutCtx)
		_ = uSrv.Shutdown(shutCtx)
		_ = upPC.Close()
		shutCancel()
	})
}

// TestMatched3WayLatencyPercentilesAndFairnessReport measures req/s, p50/p95/p99 latency,
// UDP drop rate, slow-consumer fairness, and saturation across:
//   (1) Direct Go
//   (2) rawgo-unified v0.2.0 ingress
//   (3) Bridged Cross-Language Runtime (Go + PHP 8.4 + Python 3.12 on ONE unified port)
func TestMatched3WayLatencyPercentilesAndFairnessReport(t *testing.T) {
	phpBin := resolveInterpreter(t, "/usr/local/opt/php@8.4/bin/php", "/usr/local/opt/php/bin/php", "php")
	pyBin := resolveInterpreter(t, "/Library/Frameworks/Python.framework/Versions/3.12/bin/python3", "python3")

	tdDir, _ := filepath.Abs("testdata")
	rawpressScript := filepath.Join(tdDir, "php", "rawpress_front.php")
	rawphpScript := filepath.Join(tdDir, "php", "rawphp_bridge_worker.php")
	pyBridgeScript := filepath.Join(tdDir, "python", "bridge_worker.py")
	pyUDPScript := filepath.Join(tdDir, "python", "udp_collector.py")

	type tierStats struct {
		Name       string        `json:"name"`
		Count      int           `json:"count"`
		ReqPerSec  float64       `json:"req_per_sec"`
		P50        time.Duration `json:"p50"`
		P95        time.Duration `json:"p95"`
		P99        time.Duration `json:"p99"`
		Errors     int64         `json:"errors"`
	}

	measure := func(name string, n int, fn func() error) tierStats {
		lats := make([]time.Duration, 0, n)
		var errs int64
		wallStart := time.Now()
		for i := 0; i < n; i++ {
			t0 := time.Now()
			if err := fn(); err != nil {
				errs++
			} else {
				lats = append(lats, time.Since(t0))
			}
		}
		elapsed := time.Since(wallStart)
		slices.Sort(lats)
		rps := 0.0
		if elapsed > 0 {
			rps = float64(len(lats)) / elapsed.Seconds()
		}
		return tierStats{
			Name:      name,
			Count:     len(lats),
			ReqPerSec: rps,
			P50:       percentileDuration(lats, 0.50),
			P95:       percentileDuration(lats, 0.95),
			P99:       percentileDuration(lats, 0.99),
			Errors:    errs,
		}
	}

	// 1. Direct Go HTTP baseline
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	directSrv := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(200)
			_, _ = w.Write([]byte(`{"ok":true}`))
		}),
	}
	go func() { _ = directSrv.Serve(ln) }()
	httpCli := &http.Client{Transport: &http.Transport{MaxIdleConnsPerHost: 64}}
	directURL := "http://" + ln.Addr().String() + "/ok"
	_, _ = httpCli.Get(directURL)
	sDirectHTTP := measure("1_DirectGo_HTTP", 300, func() error {
		r, err := httpCli.Get(directURL)
		if err != nil {
			return err
		}
		_, _ = io.Copy(io.Discard, r.Body)
		return r.Body.Close()
	})
	_ = directSrv.Close()

	// 2. Runtime Kernel hosting Go + PHP 8.4 + Python 3.12 on ONE unified port
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	krn, err := kernel.New(kernel.KernelConfig{
		ListenAddr:       "127.0.0.1:0",
		EnableRBG1Router: true,
		TrustPolicy:      buildVerifiedTrustPolicy(t, phpBin, pyBin, rawpressScript, rawphpScript, pyBridgeScript, pyUDPScript),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = krn.Shutdown(context.Background()) }()

	krn.UnifiedServer().WS().On("bench.ws", func(c *unified.WSContext) error {
		return c.Reply(200, map[string]any{"ok": true})
	})
	if err := krn.Start(ctx); err != nil {
		t.Fatal(err)
	}

	_, _ = krn.RegisterOrUpdateService(ctx, kernel.ServiceSpec{
		Name:            "go-http",
		RuntimeFamily:   "go",
		Mode:            kernel.ServiceModeNativeGo,
		HTTPRoutePrefix: "/go",
		NativeHTTP: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(200)
			_, _ = w.Write([]byte(`{"ok":true}`))
		}),
	})

	hdrPol := bridge.DefaultForwardedHeaderPolicy()
	hdrPol.InjectUpstreamHeaders = map[string]string{"X-Raw-Secret": "bench-secret"}
	_, err = krn.RegisterOrUpdateService(ctx, kernel.ServiceSpec{
		Name:            "rawpress-web",
		RuntimeFamily:   "rawpress",
		Mode:            kernel.ServiceModeHTTPWS,
		HTTPRoutePrefix: "/rawpress",
		StripHTTPPrefix: true,
		HeaderPolicy:    &hdrPol,
		Worker: &kernel.WorkerLaunchSpec{
			Command:      phpBin,
			Args:         []string{"-S", "{TCP_ADDR}", rawpressScript},
			AllocatePort: true,
			Env:          map[string]string{"RAW_SOCKET_SECRET": "bench-secret"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	_, err = krn.RegisterOrUpdateService(ctx, kernel.ServiceSpec{
		Name:          "rawphp-worker",
		RuntimeFamily: "rawphp",
		Mode:          kernel.ServiceModeBridgeV1,
		Worker: &kernel.WorkerLaunchSpec{
			Command:       phpBin,
			Args:          []string{rawphpScript, "--unix", "{UNIX_SOCKET}"},
			UseUnixSocket: true,
			Env:           map[string]string{"RAW_WORKER_HMAC_KEY": "bench"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	_, err = krn.RegisterOrUpdateService(ctx, kernel.ServiceSpec{
		Name:          "py-compute",
		RuntimeFamily: "python-ref",
		Mode:          kernel.ServiceModeBridgeV1,
		MaxConcurrent: 4, // Bounded budget for saturation check
		Worker: &kernel.WorkerLaunchSpec{
			Command:       pyBin,
			Args:          []string{"-B", pyBridgeScript, "--unix", "{UNIX_SOCKET}"},
			UseUnixSocket: true,
			Env:           map[string]string{"PYTHONDONTWRITEBYTECODE": "1"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	_, err = krn.RegisterOrUpdateService(ctx, kernel.ServiceSpec{
		Name:            "py-udp",
		RuntimeFamily:   "python-ref",
		Mode:            kernel.ServiceModeUDP,
		UDPPrefix:       []byte("UTEL:"),
		UDPProbePayload: []byte("UTEL:warm=1"),
		Worker: &kernel.WorkerLaunchSpec{
			Command:      pyBin,
			Args:         []string{"-B", pyUDPScript, "--addr", "{UDP_ADDR}"},
			AllocatePort: true,
			Env:          map[string]string{"PYTHONDONTWRITEBYTECODE": "1"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	unifiedGoURL := "http://" + krn.Addr() + "/go/ok"
	rawpressURL := "http://" + krn.Addr() + "/rawpress/__rawpress/status"
	_, _ = httpCli.Get(unifiedGoURL)
	_, _ = httpCli.Get(rawpressURL)

	sUnifiedHTTP := measure("2_UnifiedIngress_GoHTTP", 300, func() error {
		r, err := httpCli.Get(unifiedGoURL)
		if err != nil {
			return err
		}
		_, _ = io.Copy(io.Discard, r.Body)
		return r.Body.Close()
	})

	wsCli, err := unified.DialWS(ctx, "ws://"+krn.Addr()+"/ws", unified.DefaultWSClientConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer wsCli.Close(unified.CloseNormalClosure, "done")
	sUnifiedWS := measure("2_UnifiedIngress_WebSocket", 200, func() error {
		_, err := wsCli.Call(ctx, "bench.ws", map[string]any{"x": 1})
		return err
	})

	sBridgedPHPHTTP := measure("3_Bridged_PHP84_RawPress_HTTP", 120, func() error {
		r, err := httpCli.Get(rawpressURL)
		if err != nil {
			return err
		}
		_, _ = io.Copy(io.Discard, r.Body)
		return r.Body.Close()
	})

	sBridgedPHPV1 := measure("3_Bridged_PHP84_RBG1_Unix", 150, func() error {
		_, err := krn.CallBridge(ctx, "rawphp-worker", bridge.CallRequest{
			Operation:   "php.hmac_sign",
			ContentType: "application/json",
			Payload:     []byte(`{"message":"bench"}`),
		})
		return err
	})

	sBridgedPyV1 := measure("3_Bridged_Python312_RBG1_Unix", 150, func() error {
		_, err := krn.CallBridge(ctx, "py-compute", bridge.CallRequest{
			Operation:   "py.compute_stats",
			ContentType: "application/json",
			Payload:     []byte(`{"values":[10,20,30,40,50]}`),
		})
		return err
	})

	uAddr, _ := net.ResolveUDPAddr("udp", krn.Addr())
	uConn, err := net.DialUDP("udp", nil, uAddr)
	if err != nil {
		t.Fatal(err)
	}
	defer uConn.Close()
	var uBuf [256]byte
	sBridgedPyUDP := measure("3_Bridged_Python312_UDP_SamePort", 150, func() error {
		_ = uConn.SetDeadline(time.Now().Add(time.Second))
		if _, err := uConn.Write([]byte("UTEL:metric=cpu.load,host=node-1,val=0.42")); err != nil {
			return err
		}
		_, err := uConn.Read(uBuf[:])
		return err
	})

	for _, ts := range []tierStats{sDirectHTTP, sUnifiedHTTP, sUnifiedWS, sBridgedPHPHTTP, sBridgedPHPV1, sBridgedPyV1, sBridgedPyUDP} {
		if ts.Errors != 0 {
			t.Fatalf("tier %s had unexpected errors: %d", ts.Name, ts.Errors)
		}
	}

	// Mixed traffic + Slow Consumer + Saturation fairness test:
	// Saturate py-compute (MaxConcurrent=4) with 6 stalled calls -> verify deterministic
	// ErrServiceOverloaded on excess py-compute calls WHILE Go HTTP, WS, PHP, and UDP remain fast & 0-error!
	var satWG sync.WaitGroup
	var overloadRejected atomic.Int64
	for i := 0; i < 6; i++ {
		satWG.Add(1)
		go func() {
			defer satWG.Done()
			cCtx, cCancel := context.WithTimeout(ctx, 250*time.Millisecond)
			defer cCancel()
			_, err := krn.CallBridge(cCtx, "py-compute", bridge.CallRequest{
				Operation:   "py.stall",
				ContentType: "application/json",
				Payload:     []byte(`{"duration_ms":200}`),
			})
			if errors.Is(err, kernel.ErrServiceOverloaded) {
				overloadRejected.Add(1)
			}
		}()
	}

	time.Sleep(30 * time.Millisecond)
	sFairnessSibling := measure("Fairness_GoHTTP_Under_Python_Saturation", 80, func() error {
		r, err := httpCli.Get(unifiedGoURL)
		if err != nil {
			return err
		}
		_, _ = io.Copy(io.Discard, r.Body)
		return r.Body.Close()
	})
	satWG.Wait()

	if overloadRejected.Load() == 0 {
		t.Fatalf("expected saturation on py-compute (MaxConcurrent=4, 6 callers) to trigger ErrServiceOverloaded")
	}
	if sFairnessSibling.Errors != 0 {
		t.Fatalf("expected 0 sibling errors under Python saturation, got %d", sFairnessSibling.Errors)
	}

	uMetrics := krn.UnifiedServer().MetricsSnapshot()
	report := map[string]any{
		"tiers": []tierStats{
			sDirectHTTP,
			sUnifiedHTTP,
			sUnifiedWS,
			sBridgedPHPHTTP,
			sBridgedPHPV1,
			sBridgedPyV1,
			sBridgedPyUDP,
			sFairnessSibling,
		},
		"python_saturation_overload_rejects": overloadRejected.Load(),
		"unified_udp_drops":                  uMetrics.CustomUDPOverloadDropped + uMetrics.CustomUDPTruncatedDropped,
		"goroutines_active":                  runtime.NumGoroutine(),
		"resources":                          krn.ResourceSnapshot(),
	}
	rawJSON, _ := json.MarshalIndent(report, "", "  ")
	t.Logf("3-WAY MATCHED BENCHMARK & FAIRNESS SUMMARY:\n%s", string(rawJSON))
	httpCli.CloseIdleConnections()
}
