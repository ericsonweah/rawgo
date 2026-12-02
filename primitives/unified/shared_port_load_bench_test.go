package unified

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"io"
	"math"
	"net"
	"net/http"
	"runtime"
	"sort"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

var (
	u13FramedReqMagic  = [4]byte{'U', '1', '3', 'F'}
	u13FramedRespMagic = [4]byte{'U', '1', '3', 'R'}
	u13CustomUDPMagic  = [4]byte{'U', '1', '3', 'U'}
	u13HTTPJSONBody    = []byte(`{"service":"rawgo-unified","plane":"shared-port","protocol":"http1","status":"ok","payload":"0123456789abcdef0123456789abcdef"}`)
	u13BinaryPayload   = bytes.Repeat([]byte("rawgo-u13-shared"), 8) // 128 bytes
)

// startU13SharedPortServer starts a single-port unified.Server hosting HTTP, WebSocket,
// a custom binary length-framed TCP service (RegisterTCPService), RawGo TCP Envelope v1,
// RawGo UDP Envelope v1, and a custom selectable UDP datagram service simultaneously.
func startU13SharedPortServer(tb testing.TB, cpuCfg *CPUExecutionConfig) (*Server, *atomic.Uint64) {
	tb.Helper()

	uCfg := DefaultServerConfig()
	uCfg.Addr = "127.0.0.1:0"
	uCfg.WSConfig.RateLimitPerSec = 0
	uCfg.TCPConfig.MaxInFlightPerConn = 64
	if cpuCfg != nil {
		WithCPUExecutionConfig(*cpuCfg)(&uCfg)
	}

	srv, err := NewServer(uCfg)
	if err != nil {
		tb.Fatalf("NewServer: %v", err)
	}

	var rejected429 atomic.Uint64

	// 1. HTTP endpoints (data plane + /healthz control plane + CPU-budgeted endpoint)
	srv.HTTP().Get("/u13/echo", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(u13HTTPJSONBody)
	})

	healthBody := []byte(`{"status":"healthy","plane":"control"}`)
	srv.HTTP().Get("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(healthBody)
	})

	// /cpu-saturate holds a CPUExecutionBudget slot running continuous dense 16x16 matrix
	// multiplications + chained SHA-256 digests until the request context is cancelled.
	srv.HTTP().Post("/cpu-saturate", func(w http.ResponseWriter, r *http.Request) {
		var sink [32]byte
		err := srv.ExecuteCPU(r.Context(), func(runCtx context.Context) error {
			// Signal the caller via chunked response header flush as soon as the CPU slot is acquired.
			w.Header().Set("X-CPU-Slot", "acquired")
			w.WriteHeader(http.StatusOK)
			if flusher, ok := w.(http.Flusher); ok {
				flusher.Flush()
			}
			sink = runMatrixAndHashBatch(runCtx, true)
			return runCtx.Err()
		})
		if err != nil && errors.Is(err, ErrCPUExecutionOverloaded) {
			rejected429.Add(1)
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":"cpu_budget_overloaded"}`))
			return
		}
		_, _ = w.Write(sink[:8])
	})

	// /cpu-job executes one bounded dense matrix + SHA-256 compute unit under CPUExecutionBudget
	// and sheds excess concurrency with HTTP 429 Too Many Requests.
	srv.HTTP().Post("/cpu-job", func(w http.ResponseWriter, r *http.Request) {
		var digest [32]byte
		err := srv.ExecuteCPU(r.Context(), func(runCtx context.Context) error {
			digest = runMatrixAndHashBatch(runCtx, false)
			return runCtx.Err()
		})
		if err != nil {
			if errors.Is(err, ErrCPUExecutionOverloaded) {
				rejected429.Add(1)
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write([]byte(`{"error":"cpu_budget_overloaded"}`))
				return
			}
			w.WriteHeader(http.StatusRequestTimeout)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(digest[:8])
	})

	// 2. WebSocket route on the shared port
	srv.WS().On("u13.ws.echo", func(c *WSContext) error {
		return c.Reply(200, c.Envelope().Payload)
	})

	// 3. Custom binary length-framed TCP service on the shared port:
	//    Request:  [4B "U13F"][4B uint32 big-endian len][payload]
	//    Response: [4B "U13R"][4B uint32 big-endian len][payload]
	if err := srv.RegisterTCPService(TCPService{
		Name:        "u13-framed-tcp",
		Prefix:      u13FramedReqMagic[:],
		IdleTimeout: 10 * time.Second,
		ConnHandler: func(ctx context.Context, conn net.Conn) error {
			var hdr [8]byte
			buf := make([]byte, 8+4096)
			for {
				if err := ctx.Err(); err != nil {
					return nil
				}
				if _, err := io.ReadFull(conn, hdr[:]); err != nil {
					if errors.Is(err, io.EOF) || errors.Is(err, net.ErrClosed) {
						return nil
					}
					return nil
				}
				if !bytes.Equal(hdr[:4], u13FramedReqMagic[:]) {
					return errors.New("u13-framed-tcp: invalid frame magic")
				}
				n := int(binary.BigEndian.Uint32(hdr[4:8]))
				if n < 0 || n > 65536 {
					return errors.New("u13-framed-tcp: invalid frame size")
				}
				if cap(buf) < 8+n {
					buf = make([]byte, 8+n)
				}
				frame := buf[:8+n]
				copy(frame[:4], u13FramedRespMagic[:])
				binary.BigEndian.PutUint32(frame[4:8], uint32(n))
				if _, err := io.ReadFull(conn, frame[8:8+n]); err != nil {
					return err
				}
				if _, err := conn.Write(frame); err != nil {
					return err
				}
			}
		},
	}); err != nil {
		tb.Fatalf("RegisterTCPService: %v", err)
	}

	// Built-in RawGo TCP Envelope v1 route also active on the shared port
	srv.TCP().Route("U13.TCP.ECHO", func(c *TCPContext) error {
		return c.Reply(200, c.Envelope.Payload)
	})

	// 4. Shared-port UDP routes (both correlated Envelope v1 and custom selectable datagram service)
	srv.UDP().Route("U13.UDP.ECHO", func(c *UDPContext) error {
		return c.ReplyBytes(UDPStatusOK, c.Payload)
	})

	if err := srv.RegisterUDPService(UDPService{
		Name:   "u13-custom-udp",
		Prefix: u13CustomUDPMagic[:],
		Handler: func(_ context.Context, pc net.PacketConn, remoteAddr net.Addr, packet []byte) error {
			_, wErr := pc.WriteTo(packet, remoteAddr)
			return wErr
		},
	}); err != nil {
		tb.Fatalf("RegisterUDPService: %v", err)
	}

	if err := srv.Start(context.Background()); err != nil {
		tb.Fatalf("srv.Start: %v", err)
	}
	tb.Cleanup(func() {
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
	})

	return srv, &rejected429
}

// runMatrixAndHashBatch executes CPU-intensive 16x16 dense float64 matrix multiplications
// coupled with SHA-256 rounds, checking ctx.Err() cooperatively between micro-batches.
func runMatrixAndHashBatch(ctx context.Context, untilCancelled bool) [32]byte {
	const dim = 16
	var a, bMat, c [dim][dim]float64
	for i := 0; i < dim; i++ {
		for j := 0; j < dim; j++ {
			a[i][j] = float64((i*7+j*3)%19+1) * 0.125
			bMat[i][j] = float64((i*5+j*11)%23+1) * 0.0625
		}
	}
	digest := sha256.Sum256([]byte("rawgo-upgrade13-cpu-budget-seed"))

	for step := 0; ; step++ {
		if ctx.Err() != nil {
			return digest
		}
		// 4 dense 16x16 matrix multiplications (16,384 FMAs) + 48 SHA-256 rounds per micro-batch
		for rep := 0; rep < 4; rep++ {
			for i := 0; i < dim; i++ {
				for k := 0; k < dim; k++ {
					aik := a[i][k]
					for j := 0; j < dim; j++ {
						c[i][j] += aik * bMat[k][j]
					}
				}
			}
			a[rep&(dim-1)][(rep+3)&(dim-1)] = math.Mod(c[rep&(dim-1)][0], 4.0) + 0.25
		}
		var scratch [40]byte
		copy(scratch[:32], digest[:])
		binary.LittleEndian.PutUint64(scratch[32:], math.Float64bits(c[step&(dim-1)][(step*3)&(dim-1)]))
		digest = sha256.Sum256(scratch[:])
		for h := 0; h < 47; h++ {
			digest = sha256.Sum256(digest[:])
		}

		if !untilCancelled && step >= 3 {
			return digest
		}
		// Cooperative scheduler yield so single/dual-core hosts still schedule netpoll promptly.
		if step&3 == 3 {
			runtime.Gosched()
		}
	}
}

func newPooledBenchHTTPClient() *http.Client {
	return &http.Client{
		Transport: &http.Transport{
			MaxIdleConns:        64,
			MaxIdleConnsPerHost: 64,
			IdleConnTimeout:     30 * time.Second,
		},
		Timeout: 5 * time.Second,
	}
}

// BenchmarkUpgrade13DirectHTTPServer measures direct stdlib net/http.Server keep-alive
// loopback latency and allocations under an identical payload and client transport.
func BenchmarkUpgrade13DirectHTTPServer(b *testing.B) {
	mux := http.NewServeMux()
	mux.HandleFunc("/u13/echo", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(u13HTTPJSONBody)
	})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		b.Fatalf("net.Listen: %v", err)
	}
	httpSrv := &http.Server{Handler: mux}
	go func() { _ = httpSrv.Serve(ln) }()
	b.Cleanup(func() {
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = httpSrv.Shutdown(shutCtx)
	})

	client := newPooledBenchHTTPClient()
	defer client.CloseIdleConnections()

	targetURL := "http://" + ln.Addr().String() + "/u13/echo"
	if resp, err := client.Get(targetURL); err != nil {
		b.Fatalf("warmup GET: %v", err)
	} else {
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
	}

	b.ReportAllocs()
	b.SetBytes(int64(len(u13HTTPJSONBody)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		resp, err := client.Get(targetURL)
		if err != nil {
			b.Fatalf("GET /u13/echo: %v", err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
	}
	b.StopTimer()
}

// BenchmarkUpgrade13UnifiedSharedPortHTTP measures unified.Server HTTP/1.1 keep-alive
// loopback latency and allocations on a shared port with WS, custom TCP, and UDP active.
func BenchmarkUpgrade13UnifiedSharedPortHTTP(b *testing.B) {
	srv, _ := startU13SharedPortServer(b, nil)
	client := newPooledBenchHTTPClient()
	defer client.CloseIdleConnections()

	targetURL := "http://" + srv.Addr() + "/u13/echo"
	if resp, err := client.Get(targetURL); err != nil {
		b.Fatalf("warmup GET: %v", err)
	} else {
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
	}

	b.ReportAllocs()
	b.SetBytes(int64(len(u13HTTPJSONBody)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		resp, err := client.Get(targetURL)
		if err != nil {
			b.Fatalf("GET /u13/echo: %v", err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
	}
	b.StopTimer()
}

// BenchmarkUpgrade13UnifiedSharedPortWebSocket measures WebSocket RPC round-trip
// throughput and allocations on the shared unified port.
func BenchmarkUpgrade13UnifiedSharedPortWebSocket(b *testing.B) {
	srv, _ := startU13SharedPortServer(b, nil)
	ctx := context.Background()

	wsCli, err := DialWS(ctx, "ws://"+srv.Addr()+"/ws", DefaultWSClientConfig())
	if err != nil {
		b.Fatalf("DialWS: %v", err)
	}
	defer wsCli.Close(CloseNormalClosure, "bench-complete")

	if _, err := wsCli.Call(ctx, "u13.ws.echo", u13HTTPJSONBody); err != nil {
		b.Fatalf("warmup WS Call: %v", err)
	}

	b.ReportAllocs()
	b.SetBytes(int64(len(u13HTTPJSONBody) * 2))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := wsCli.Call(ctx, "u13.ws.echo", u13HTTPJSONBody); err != nil {
			b.Fatalf("WS Call: %v", err)
		}
	}
	b.StopTimer()
}

// BenchmarkUpgrade13UnifiedSharedPortCustomFramedTCP measures custom binary length-framed
// TCP round-trip throughput and allocations routed through unified TCP prefix classification.
func BenchmarkUpgrade13UnifiedSharedPortCustomFramedTCP(b *testing.B) {
	srv, _ := startU13SharedPortServer(b, nil)

	conn, err := net.DialTimeout("tcp", srv.Addr(), 3*time.Second)
	if err != nil {
		b.Fatalf("net.Dial tcp: %v", err)
	}
	defer conn.Close()

	reqFrame := make([]byte, 8+len(u13BinaryPayload))
	copy(reqFrame[:4], u13FramedReqMagic[:])
	binary.BigEndian.PutUint32(reqFrame[4:8], uint32(len(u13BinaryPayload)))
	copy(reqFrame[8:], u13BinaryPayload)

	respFrame := make([]byte, len(reqFrame))

	// Warmup frame classifies the connection through PrebufferedConn -> u13-framed-tcp ConnHandler.
	if _, err := conn.Write(reqFrame); err != nil {
		b.Fatalf("warmup Write: %v", err)
	}
	if _, err := io.ReadFull(conn, respFrame); err != nil {
		b.Fatalf("warmup ReadFull: %v", err)
	}
	if !bytes.Equal(respFrame[:4], u13FramedRespMagic[:]) {
		b.Fatalf("unexpected framed TCP response magic: %q", respFrame[:4])
	}

	b.ReportAllocs()
	b.SetBytes(int64(len(u13BinaryPayload) * 2))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := conn.Write(reqFrame); err != nil {
			b.Fatalf("framed TCP Write: %v", err)
		}
		if _, err := io.ReadFull(conn, respFrame); err != nil {
			b.Fatalf("framed TCP ReadFull: %v", err)
		}
	}
	b.StopTimer()
}

// BenchmarkUpgrade13UnifiedSharedPortUDP measures UDP round-trip throughput and
// allocations over the shared unified UDP port.
func BenchmarkUpgrade13UnifiedSharedPortUDP(b *testing.B) {
	srv, _ := startU13SharedPortServer(b, nil)
	ctx := context.Background()

	udpCli, err := NewUDPClient(DefaultUDPClientConfig(srv.Addr()))
	if err != nil {
		b.Fatalf("NewUDPClient: %v", err)
	}
	defer udpCli.Close()

	req := UDPRequest{
		Route:      "U13.UDP.ECHO",
		Payload:    u13BinaryPayload,
		Idempotent: true,
	}
	if _, err := udpCli.Call(ctx, req); err != nil {
		b.Fatalf("warmup UDP Call: %v", err)
	}

	b.ReportAllocs()
	b.SetBytes(int64(len(u13BinaryPayload) * 2))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := udpCli.Call(ctx, req); err != nil {
			b.Fatalf("UDP Call: %v", err)
		}
	}
	b.StopTimer()
}

func percentileFloat64(sorted []float64, q float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	if len(sorted) == 1 {
		return sorted[0]
	}
	pos := q * float64(len(sorted)-1)
	lo := int(math.Floor(pos))
	hi := int(math.Ceil(pos))
	if lo == hi {
		return sorted[lo]
	}
	frac := pos - float64(lo)
	return sorted[lo]*(1.0-frac) + sorted[hi]*frac
}

// BenchmarkUnifiedCPUBudgetFairness saturates 100% of CPUExecutionBudget worker slots with
// continuous matrix-multiply + SHA-256 jobs while bombarding /cpu-job with overflow traffic
// (shed with HTTP 429) and measuring control-plane /healthz latency (p50_us, p95_us, p99_us),
// rejected_429 count, and heap allocation delta.
func BenchmarkUnifiedCPUBudgetFairness(b *testing.B) {
	cpuWorkers := 2
	if runtime.GOMAXPROCS(0) <= 2 {
		cpuWorkers = 1
	}

	srv, server429 := startU13SharedPortServer(b, &CPUExecutionConfig{
		MaxConcurrent: cpuWorkers,
		MaxQueued:     -1, // immediate fail-fast admission shedding once workers are 100% saturated
	})

	addr := srv.Addr()
	healthURL := "http://" + addr + "/healthz"
	saturateURL := "http://" + addr + "/cpu-saturate"
	cpuJobURL := "http://" + addr + "/cpu-job"

	saturateClient := &http.Client{
		Transport: &http.Transport{
			MaxIdleConns:        cpuWorkers + 4,
			MaxIdleConnsPerHost: cpuWorkers + 4,
		},
	}
	overflowClient := newPooledBenchHTTPClient()
	healthClient := newPooledBenchHTTPClient()
	defer func() {
		saturateClient.CloseIdleConnections()
		overflowClient.CloseIdleConnections()
		healthClient.CloseIdleConnections()
	}()

	// Warm up control-plane keep-alive connection prior to saturation.
	if resp, err := healthClient.Get(healthURL); err != nil {
		b.Fatalf("warmup /healthz: %v", err)
	} else {
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
	}

	loadCtx, loadCancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup

	// 1. Deterministically pin 100% of CPUExecutionBudget worker slots before b.ResetTimer().
	slotAcquired := make(chan struct{}, cpuWorkers)
	for w := 0; w < cpuWorkers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			req, err := http.NewRequestWithContext(loadCtx, http.MethodPost, saturateURL, nil)
			if err != nil {
				return
			}
			resp, err := saturateClient.Do(req)
			if err != nil {
				return
			}
			if resp.StatusCode == http.StatusOK {
				slotAcquired <- struct{}{}
			}
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
		}()
	}

	for w := 0; w < cpuWorkers; w++ {
		select {
		case <-slotAcquired:
		case <-time.After(3 * time.Second):
			loadCancel()
			wg.Wait()
			b.Fatalf("timed out waiting for CPUExecutionBudget worker %d/%d to saturate", w+1, cpuWorkers)
		}
	}

	if snap := srv.CPUBudget().Snapshot(); snap.ActiveCPU != int64(cpuWorkers) {
		loadCancel()
		wg.Wait()
		b.Fatalf("expected ActiveCPU=%d (100%% saturated), got %+v", cpuWorkers, snap)
	}

	// 2. Reset 429 counter, verify deterministic immediate 429 shedding while saturated,
	//    and keep continuous background overflow /cpu-job pressure running throughout b.N.
	server429.Store(0)
	if resp, err := overflowClient.Post(cpuJobURL, "application/octet-stream", nil); err != nil {
		loadCancel()
		wg.Wait()
		b.Fatalf("saturated overflow /cpu-job probe failed: %v", err)
	} else {
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusTooManyRequests {
			loadCancel()
			wg.Wait()
			b.Fatalf("expected HTTP 429 under 100%% CPU saturation, got %d", resp.StatusCode)
		}
	}

	for g := 0; g < 2; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for loadCtx.Err() == nil {
				req, err := http.NewRequestWithContext(loadCtx, http.MethodPost, cpuJobURL, nil)
				if err != nil {
					return
				}
				resp, err := overflowClient.Do(req)
				if err != nil {
					return
				}
				_, _ = io.Copy(io.Discard, resp.Body)
				_ = resp.Body.Close()
				// Brief yield keeps loopback socket churn realistic while sustaining 429 pressure.
				runtime.Gosched()
			}
		}()
	}

	latenciesUs := make([]float64, b.N)
	runtime.GC()
	var memBefore, memAfter runtime.MemStats
	runtime.ReadMemStats(&memBefore)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		t0 := time.Now()
		resp, err := healthClient.Get(healthURL)
		if err != nil {
			loadCancel()
			wg.Wait()
			b.Fatalf("GET /healthz at iter %d: %v", i, err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		latenciesUs[i] = float64(time.Since(t0).Nanoseconds()) / 1000.0
		if resp.StatusCode != http.StatusOK {
			loadCancel()
			wg.Wait()
			b.Fatalf("unexpected /healthz status %d", resp.StatusCode)
		}
	}
	b.StopTimer()

	runtime.ReadMemStats(&memAfter)
	loadCancel()
	wg.Wait()

	sort.Float64s(latenciesUs)
	p50 := percentileFloat64(latenciesUs, 0.50)
	p95 := percentileFloat64(latenciesUs, 0.95)
	p99 := percentileFloat64(latenciesUs, 0.99)
	rej429 := server429.Load()
	heapDeltaBytes := int64(memAfter.HeapAlloc) - int64(memBefore.HeapAlloc)
	totalAllocDeltaKB := float64(memAfter.TotalAlloc-memBefore.TotalAlloc) / 1024.0

	b.ReportMetric(p50, "p50_us")
	b.ReportMetric(p95, "p95_us")
	b.ReportMetric(p99, "p99_us")
	b.ReportMetric(float64(rej429), "rejected_429")
	b.ReportMetric(float64(heapDeltaBytes), "heap_delta_B")
	b.ReportMetric(totalAllocDeltaKB, "total_alloc_KB")
}
