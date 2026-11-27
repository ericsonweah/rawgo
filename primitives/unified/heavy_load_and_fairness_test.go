package unified

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestCPUExecutionBudgetOverloadAndCancellation(t *testing.T) {
	budget := NewCPUExecutionBudget(CPUExecutionConfig{
		MaxConcurrent: 1,
		MaxQueued:     1,
		QueueTimeout:  40 * time.Millisecond,
		TaskTimeout:   500 * time.Millisecond,
	})

	started := make(chan struct{})
	release := make(chan struct{})

	// Occupy the single active CPU slot.
	doneActive := make(chan error, 1)
	go func() {
		doneActive <- budget.Execute(context.Background(), func(ctx context.Context) error {
			close(started)
			select {
			case <-release:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		})
	}()
	<-started

	// Occupy the single queue slot with a caller that times out waiting.
	queuedEntered := make(chan struct{})
	doneQueued := make(chan error, 1)
	go func() {
		close(queuedEntered)
		doneQueued <- budget.Execute(context.Background(), func(_ context.Context) error {
			return nil
		})
	}()
	<-queuedEntered
	// Wait briefly until queued counter reaches 1.
	deadline := time.Now().Add(100 * time.Millisecond)
	for budget.Snapshot().QueuedCPU == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}

	// Third caller must be immediately rejected because both active (1) and queue (1) are full.
	errImmediate := budget.Execute(context.Background(), func(_ context.Context) error {
		return nil
	})
	if !errors.Is(errImmediate, ErrCPUExecutionOverloaded) || !errors.Is(errImmediate, ErrOverloaded) {
		t.Fatalf("expected ErrCPUExecutionOverloaded / ErrOverloaded, got %v", errImmediate)
	}

	// Wait for the queued caller to hit QueueTimeout -> ErrCPUExecutionOverloaded.
	errQueued := <-doneQueued
	if !errors.Is(errQueued, ErrCPUExecutionOverloaded) {
		t.Fatalf("expected queued caller to timeout with ErrCPUExecutionOverloaded, got %v", errQueued)
	}

	// Pre-cancelled context while slot is still busy must record cancellation without executing fn.
	cancelCtx, cancel := context.WithCancel(context.Background())
	cancel()
	ranCancelled := false
	errCancelled := budget.Execute(cancelCtx, func(_ context.Context) error {
		ranCancelled = true
		return nil
	})
	if !errors.Is(errCancelled, context.Canceled) || ranCancelled {
		t.Fatalf("expected context.Canceled without running fn, got err=%v ran=%v", errCancelled, ranCancelled)
	}

	// Release active worker.
	close(release)
	if err := <-doneActive; err != nil {
		t.Fatalf("active worker failed: %v", err)
	}

	snap := budget.Snapshot()
	if snap.ActiveCPU != 0 || snap.QueuedCPU != 0 {
		t.Fatalf("expected 0 active/queued after drain, got %+v", snap)
	}
	if snap.CompletedCPU != 1 || snap.RejectedCPU < 2 || snap.CancelledCPU < 1 {
		t.Fatalf("unexpected CPUExecutionSnapshot counters: %+v", snap)
	}
}

func TestUnifiedMixedProtocolFairnessUnderHeavyCPUAndHijackSlots(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	// Configure HTTP concurrency = 2 while opening 4 long-lived WebSocket connections!
	// Without hijack slot release in uhttp, the 4 upgraded WebSockets would permanently starve HTTP!
	srv, err := New(
		WithAddr("127.0.0.1:0"),
		WithHTTPConcurrency(2, 8, 500*time.Millisecond),
		WithCPUExecutionConfig(CPUExecutionConfig{
			MaxConcurrent: 1,
			MaxQueued:     2,
			QueueTimeout:  25 * time.Millisecond,
		}),
		WithShutdownTimeout(5*time.Second),
	)
	if err != nil {
		t.Fatalf("New unified server: %v", err)
	}

	srv.HTTP().Get("/health", func(w http.ResponseWriter, _ *http.Request) {
		_ = JSON(w, http.StatusOK, map[string]any{"ok": true, "port": srv.Port()})
	})

	largeBlob := bytes.Repeat([]byte("rawgo-unified-stream-block-0123456789abcdef\n"), 6000) // ~264 KiB
	srv.HTTP().Get("/heavy-data", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(largeBlob)
	})

	srv.HTTP().Post("/cpu-work", func(w http.ResponseWriter, r *http.Request) {
		var digest string
		err := srv.ExecuteCPU(r.Context(), func(runCtx context.Context) error {
			sum := sha256.Sum256([]byte("seed"))
			for iter := 0; iter < 12000; iter++ {
				if iter&255 == 0 {
					if err := runCtx.Err(); err != nil {
						return err
					}
				}
				sum = sha256.Sum256(sum[:])
			}
			digest = hex.EncodeToString(sum[:8])
			return nil
		})
		if err != nil {
			if errors.Is(err, ErrCPUExecutionOverloaded) {
				_ = JSON(w, http.StatusServiceUnavailable, map[string]any{"error": "cpu_overloaded"})
				return
			}
			_ = JSON(w, http.StatusRequestTimeout, map[string]any{"error": err.Error()})
			return
		}
		_ = JSON(w, http.StatusOK, map[string]any{"digest": digest})
	})

	srv.WS().On("echo.fast", func(c *WSContext) error {
		return c.Reply(200, map[string]any{"ack": true, "port": srv.Port()})
	})

	srv.TCP().Route("FAST.PING", func(c *TCPContext) error {
		return c.ReplyJSON(200, map[string]any{"pong": "tcp-ok", "port": srv.Port()})
	})

	if err := srv.RegisterUDPService(UDPService{
		Name:   "fast-udp",
		Prefix: []byte("UPING:"),
		Handler: func(_ context.Context, pc net.PacketConn, raddr net.Addr, pkt []byte) error {
			_, err := pc.WriteTo(append([]byte("UPONG:"), pkt[6:]...), raddr)
			return err
		},
	}); err != nil {
		t.Fatalf("RegisterUDPService: %v", err)
	}

	if err := srv.Start(ctx); err != nil {
		t.Fatalf("srv.Start: %v", err)
	}
	defer func() {
		shutCtx, shutCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer shutCancel()
		_ = srv.Shutdown(shutCtx)
	}()

	addr := srv.Addr()
	wsURL := "ws://" + addr + "/ws"

	// Open 4 concurrent long-lived WebSockets (> MaxConcurrentRequests=2 on HTTP!).
	wsClients := make([]*WSClient, 0, 4)
	for i := 0; i < 4; i++ {
		cli, err := DialWS(ctx, wsURL, DefaultWSClientConfig())
		if err != nil {
			t.Fatalf("DialWS #%d failed: %v", i, err)
		}
		if err := cli.Subscribe(ctx, "bench-room"); err != nil {
			t.Fatalf("Subscribe #%d failed: %v", i, err)
		}
		wsClients = append(wsClients, cli)
	}
	defer func() {
		for _, cli := range wsClients {
			_ = cli.Close(CloseNormalClosure, "done")
		}
	}()

	tcpCli, err := NewTCPClient(DefaultTCPClientConfig(addr))
	if err != nil {
		t.Fatalf("NewTCPClient: %v", err)
	}
	defer tcpCli.Close()

	httpClient := &http.Client{Timeout: 3 * time.Second}

	// Launch saturated background CPU-heavy + heavy-data load while measuring interactive latency!
	stopHeavy := make(chan struct{})
	var heavyWG sync.WaitGroup
	var cpuOK, cpuShed atomic.Int32

	for w := 0; w < 6; w++ {
		heavyWG.Add(1)
		go func(worker int) {
			defer heavyWG.Done()
			for {
				select {
				case <-stopHeavy:
					return
				default:
				}
				if worker == 0 {
					req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+"/heavy-data", nil)
					req.Header.Set("Accept-Encoding", "gzip")
					resp, err := httpClient.Do(req)
					if err == nil {
						_, _ = io.Copy(io.Discard, resp.Body)
						_ = resp.Body.Close()
					}
				} else {
					resp, err := httpClient.Post("http://"+addr+"/cpu-work", "application/json", strings.NewReader(`{}`))
					if err == nil {
						_, _ = io.Copy(io.Discard, resp.Body)
						_ = resp.Body.Close()
						switch resp.StatusCode {
						case http.StatusOK:
							cpuOK.Add(1)
						case http.StatusServiceUnavailable:
							cpuShed.Add(1)
						}
					}
				}
			}
		}(w)
	}

	// Run 20 interactive probes across HTTP, WebSocket, TCP, and UDP on the exact same port!
	const probes = 20
	httpLatencies := make([]time.Duration, 0, probes)
	for i := 0; i < probes; i++ {
		t0 := time.Now()
		resp, err := httpClient.Get("http://" + addr + "/health")
		if err != nil {
			t.Fatalf("interactive HTTP /health #%d failed under heavy CPU load: %v", i, err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("interactive HTTP /health #%d status = %d", i, resp.StatusCode)
		}
		httpLatencies = append(httpLatencies, time.Since(t0))

		// Interactive WS RPC over already-upgraded socket
		if _, err := wsClients[i%len(wsClients)].Call(ctx, "echo.fast", map[string]any{"i": i}); err != nil {
			t.Fatalf("interactive WS echo.fast #%d failed: %v", i, err)
		}

		// Room broadcast (single-encode fanout to 4 subscribers)
		if env, err := NewWSEventEnvelope("tick", map[string]any{"tick": i}); err == nil {
			srv.WSHub().Broadcast("bench-room", env)
		}

		// Interactive TCP RPC
		var tcpOut map[string]any
		if _, err := tcpCli.CallJSON(ctx, "FAST.PING", nil, &tcpOut); err != nil {
			t.Fatalf("interactive TCP FAST.PING #%d failed: %v", i, err)
		}

		// Interactive UDP datagram
		uConn, err := net.DialTimeout("udp", addr, time.Second)
		if err != nil {
			t.Fatalf("UDP dial #%d: %v", i, err)
		}
		_ = uConn.SetDeadline(time.Now().Add(time.Second))
		msg := fmt.Sprintf("UPING:%d", i)
		if _, err := uConn.Write([]byte(msg)); err != nil {
			_ = uConn.Close()
			t.Fatalf("UDP write #%d: %v", i, err)
		}
		buf := make([]byte, 64)
		n, err := uConn.Read(buf)
		_ = uConn.Close()
		if err != nil || !bytes.HasPrefix(buf[:n], []byte("UPONG:")) {
			t.Fatalf("UDP read #%d failed: n=%d buf=%q err=%v", i, n, string(buf[:n]), err)
		}
	}

	close(stopHeavy)
	heavyWG.Wait()

	sort.Slice(httpLatencies, func(i, j int) bool { return httpLatencies[i] < httpLatencies[j] })
	p95 := httpLatencies[(len(httpLatencies)*95)/100-1]
	if p95 > 500*time.Millisecond {
		t.Fatalf("interactive HTTP /health p95 latency too high under CPU load: %v", p95)
	}
	if cpuOK.Load() == 0 {
		t.Fatalf("expected at least 1 CPU task to complete, got cpuOK=0 cpuShed=%d", cpuShed.Load())
	}
	snap := srv.CPUBudget().Snapshot()
	if snap.ActiveCPU != 0 || snap.QueuedCPU != 0 {
		t.Fatalf("expected drained CPUExecutionBudget, got %+v", snap)
	}
}

func BenchmarkCPUExecutionBudgetAdmission(b *testing.B) {
	budget := NewCPUExecutionBudget(CPUExecutionConfig{
		MaxConcurrent: 8,
		MaxQueued:     32,
		QueueTimeout:  50 * time.Millisecond,
	})
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			_ = budget.Execute(ctx, func(_ context.Context) error {
				return nil
			})
		}
	})
}
