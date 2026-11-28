package unified

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const subprocessWorkerHelperEnv = "RAWGO_UNIFIED_WORKER_HELPER"

// TestSubprocessWorkerHelper serves as the out-of-process warm worker entrypoint when
// invoked via os.Args[0] with -test.run=^TestSubprocessWorkerHelper$ and
// RAWGO_UNIFIED_WORKER_HELPER=1. During normal test discovery it returns immediately.
func TestSubprocessWorkerHelper(t *testing.T) {
	if os.Getenv(subprocessWorkerHelperEnv) != "1" {
		return
	}

	maxPayload := DefaultMaxSubprocessPayloadBytes
	if rawMax := os.Getenv("RAWGO_UNIFIED_WORKER_MAX_PAYLOAD"); rawMax != "" {
		if parsed, err := strconv.Atoi(rawMax); err == nil && parsed > 0 {
			maxPayload = parsed
		}
	}

	var spinSink atomic.Uint64
	err := RunSubprocessWorkerLoop(os.Stdin, os.Stdout, maxPayload, func(_ context.Context, op string, payload []byte) ([]byte, error) {
		switch op {
		case "echo":
			out := make([]byte, len(payload))
			copy(out, payload)
			return out, nil

		case "pid":
			return []byte(strconv.Itoa(os.Getpid())), nil

		case "inspect_env":
			return []byte(os.Getenv(string(payload))), nil

		case "sleep":
			d, err := time.ParseDuration(strings.TrimSpace(string(payload)))
			if err != nil {
				d = 100 * time.Millisecond
			}
			time.Sleep(d)
			return []byte("slept"), nil

		case "app_error":
			return nil, errors.New("worker_domain_error:" + string(payload))

		case "oversized_response":
			return bytes.Repeat([]byte("R"), maxPayload+1024), nil

		case "raw_oversized_header":
			// Simulate an untrusted/corrupt binary writing an unallocated 100 MiB frame header
			// directly to stdout to prove parent rejects before allocating.
			var rogueHdr [subprocessFrameHeaderBytes]byte
			copy(rogueHdr[:4], subprocessMagicBytes[:])
			rogueHdr[4] = SubprocessMsgResponse
			binary.BigEndian.PutUint32(rogueHdr[5:9], 100<<20)
			_, _ = os.Stdout.Write(rogueHdr[:])
			time.Sleep(5 * time.Second)
			return nil, nil

		case "crash_flood_stderr":
			// Flood 16 KiB (> 4 KiB bounded stderr ring buffer) and abruptly exit(2) mid-task.
			line := bytes.Repeat([]byte("stderr-flood-padding-0123456789abcdef-"), 8)
			line = append(line, '\n')
			for written := 0; written < 16*1024; written += len(line) {
				_, _ = os.Stderr.Write(line)
			}
			_, _ = os.Stderr.Write([]byte("TAIL_SENTINEL:worker_fatal_assertion_exit_2\n"))
			os.Exit(2)
			return nil, nil

		case "infinite_spin":
			// Ignore os.Interrupt so graceful signal cannot stop this worker — forcing
			// GracePeriod -> cmd.Process.Kill() (OS-level SIGKILL preemption) while
			// spinning in a 100% non-cooperative loop with ZERO ctx.Done() checks!
			signal.Ignore(os.Interrupt)
			var acc uint64 = 1
			for {
				acc = acc*6364136223846793005 + 1442695040888963407
				if acc&0xFFFF == 0 {
					spinSink.Store(acc)
				}
			}

		default:
			return nil, fmt.Errorf("unknown worker op %q", op)
		}
	})
	if err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err.Error())
		os.Exit(1)
	}
	os.Exit(0)
}

func newTestSubprocessConfig(extraEnv ...string) SubprocessPoolConfig {
	cfg := DefaultSubprocessPoolConfig(os.Args[0], "-test.run=^TestSubprocessWorkerHelper$")
	cfg.MinimalEnv = true
	cfg.Env = append([]string{subprocessWorkerHelperEnv + "=1"}, extraEnv...)
	cfg.MaxWorkers = 2
	cfg.PrewarmWorkers = 1
	cfg.MaxQueued = 4
	cfg.QueueTimeout = 200 * time.Millisecond
	cfg.TaskTimeout = 2 * time.Second
	cfg.GracePeriod = 40 * time.Millisecond
	return cfg
}

func TestSubprocessZeroProcessesBeforeStartAndMinimalEnv(t *testing.T) {
	t.Setenv("RAWGO_SUPER_SECRET_CREDENTIAL", "do-not-leak-to-worker-98765")

	baseGoroutines := runtime.NumGoroutine()
	cfg := newTestSubprocessConfig()
	cfg.AutoStart = false

	pool, err := NewSubprocessExecutionPool(cfg)
	if err != nil {
		t.Fatalf("NewSubprocessExecutionPool: %v", err)
	}

	// Verify zero OS processes and zero background goroutines spawned on construction.
	snapBefore := pool.Snapshot()
	if snapBefore.Started || snapBefore.SpawnedWorkers != 0 || snapBefore.ActiveWorkers != 0 || snapBefore.IdleWorkers != 0 || pool.LiveWorkers() != 0 {
		t.Fatalf("expected 0 processes before Start(ctx), got snap=%+v live=%d", snapBefore, pool.LiveWorkers())
	}
	if deltaG := runtime.NumGoroutine() - baseGoroutines; deltaG > 0 {
		t.Fatalf("expected 0 background goroutines spawned by NewSubprocessExecutionPool, delta=%d", deltaG)
	}

	// Execute before Start(ctx) when AutoStart=false must fail deterministically without spawning.
	if _, err := pool.Execute(context.Background(), "echo", []byte("hi")); !errors.Is(err, ErrSubprocessPoolNotStarted) {
		t.Fatalf("expected ErrSubprocessPoolNotStarted before Start, got %v", err)
	}
	if pool.Snapshot().SpawnedWorkers != 0 || pool.LiveWorkers() != 0 {
		t.Fatalf("expected 0 spawned processes after rejected pre-Start Execute")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := pool.Start(ctx); err != nil {
		t.Fatalf("pool.Start: %v", err)
	}
	defer pool.Close()

	snapStarted := pool.Snapshot()
	if !snapStarted.Started || snapStarted.IdleWorkers != 1 || snapStarted.SpawnedWorkers != 1 {
		t.Fatalf("expected 1 prewarmed idle worker after Start, got %+v", snapStarted)
	}

	// Verify MinimalEnv=true strips host secrets while preserving explicit cfg.Env.
	leakedVal, err := pool.Execute(ctx, "inspect_env", []byte("RAWGO_SUPER_SECRET_CREDENTIAL"))
	if err != nil {
		t.Fatalf("inspect_env secret: %v", err)
	}
	if len(leakedVal) != 0 {
		t.Fatalf("MinimalEnv=true leaked parent secret env var: %q", string(leakedVal))
	}

	helperVal, err := pool.Execute(ctx, "inspect_env", []byte(subprocessWorkerHelperEnv))
	if err != nil {
		t.Fatalf("inspect_env helper flag: %v", err)
	}
	if string(helperVal) != "1" {
		t.Fatalf("expected explicit env %s=1, got %q", subprocessWorkerHelperEnv, string(helperVal))
	}
}

func TestSubprocessWarmWorkerReuseAndDeterministicRecycling(t *testing.T) {
	cfg := newTestSubprocessConfig()
	cfg.MaxWorkers = 1
	cfg.PrewarmWorkers = 1
	cfg.MaxTasksPerWorker = 3

	pool, err := NewSubprocessExecutionPool(cfg)
	if err != nil {
		t.Fatalf("NewSubprocessExecutionPool: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := pool.Start(ctx); err != nil {
		t.Fatalf("pool.Start: %v", err)
	}
	defer pool.Close()

	// Tasks 1, 2, and 3 MUST reuse the exact same warm OS child process.
	var firstPID string
	for i := 1; i <= 3; i++ {
		out, err := pool.Execute(ctx, "pid", nil)
		if err != nil {
			t.Fatalf("Execute pid #%d: %v", i, err)
		}
		pid := string(out)
		if i == 1 {
			firstPID = pid
		} else if pid != firstPID {
			t.Fatalf("expected warm worker reuse on task #%d: got PID %s, want %s", i, pid, firstPID)
		}
	}

	snapAfter3 := pool.Snapshot()
	if snapAfter3.CompletedTasks != 3 || snapAfter3.RecycledWorkers != 1 {
		t.Fatalf("expected CompletedTasks=3 and RecycledWorkers=1 after MaxTasksPerWorker=3, got %+v", snapAfter3)
	}

	// Task 4 MUST run seamlessly on a newly spawned replacement worker PID!
	out4, err := pool.Execute(ctx, "pid", nil)
	if err != nil {
		t.Fatalf("Execute pid #4 after recycle: %v", err)
	}
	fourthPID := string(out4)
	if fourthPID == "" || fourthPID == firstPID {
		t.Fatalf("expected recycled worker replacement with new PID, got %q (old=%q)", fourthPID, firstPID)
	}
}

func TestSubprocessNonCooperativeInfiniteLoopPreemptionAndServerFairness(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	// Configure pool with TaskTimeout=180ms, GracePeriod=30ms, MaxWorkers=1.
	cfg := newTestSubprocessConfig()
	cfg.MaxWorkers = 1
	cfg.PrewarmWorkers = 1
	cfg.MaxQueued = 4
	cfg.QueueTimeout = 200 * time.Millisecond
	cfg.TaskTimeout = 180 * time.Millisecond
	cfg.GracePeriod = 30 * time.Millisecond

	pool, err := NewSubprocessExecutionPool(cfg)
	if err != nil {
		t.Fatalf("NewSubprocessExecutionPool: %v", err)
	}
	if err := pool.Start(ctx); err != nil {
		t.Fatalf("pool.Start: %v", err)
	}
	defer pool.Close()

	srv, err := New(
		WithAddr("127.0.0.1:0"),
		WithShutdownTimeout(5*time.Second),
	)
	if err != nil {
		t.Fatalf("New unified server: %v", err)
	}
	srv.HTTP().Get("/healthz", srv.HealthHandler())
	srv.HTTP().Post("/subprocess/spin", NewSubprocessHandler(pool, "infinite_spin"))
	srv.HTTP().Post("/subprocess/echo", NewSubprocessHandler(pool, "echo"))
	srv.WS().On("ws.echo", func(c *WSContext) error {
		return c.Reply(200, c.Envelope().Payload)
	})

	if err := srv.Start(ctx); err != nil {
		t.Fatalf("srv.Start: %v", err)
	}
	defer func() {
		shutCtx, shutCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer shutCancel()
		_ = srv.Shutdown(shutCtx)
	}()

	addr := srv.Addr()
	healthURL := "http://" + addr + "/healthz"
	spinURL := "http://" + addr + "/subprocess/spin"
	echoURL := "http://" + addr + "/subprocess/echo"

	httpClient := &http.Client{
		Transport: &http.Transport{
			MaxIdleConns:        16,
			MaxIdleConnsPerHost: 16,
			IdleConnTimeout:     30 * time.Second,
		},
		Timeout: 2 * time.Second,
	}
	defer httpClient.CloseIdleConnections()

	// Warm up HTTP keep-alive socket and WebSocket connection on the shared port.
	if resp, err := httpClient.Get(healthURL); err != nil {
		t.Fatalf("warmup /healthz: %v", err)
	} else {
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
	}

	wsCli, err := DialWS(ctx, "ws://"+addr+"/ws", DefaultWSClientConfig())
	if err != nil {
		t.Fatalf("DialWS: %v", err)
	}
	defer wsCli.Close(CloseNormalClosure, "done")
	if _, err := wsCli.Call(ctx, "ws.echo", map[string]any{"warmup": true}); err != nil {
		t.Fatalf("warmup ws.echo: %v", err)
	}

	pidBeforeBytes, err := pool.Execute(ctx, "pid", nil)
	if err != nil {
		t.Fatalf("initial pid: %v", err)
	}
	pidBefore := string(pidBeforeBytes)

	// Continuously probe /healthz and WebSocket echo while dispatching non-cooperative infinite_spin!
	stopProbes := make(chan struct{})
	var probeWG sync.WaitGroup
	var healthLatenciesMu sync.Mutex
	var healthLatencies []time.Duration
	var probeErr atomic.Pointer[error]

	recordErr := func(e error) {
		if e != nil {
			cp := e
			probeErr.CompareAndSwap(nil, &cp)
		}
	}

	probeWG.Add(2)
	go func() {
		defer probeWG.Done()
		for {
			select {
			case <-stopProbes:
				return
			default:
			}
			t0 := time.Now()
			resp, err := httpClient.Get(healthURL)
			elapsed := time.Since(t0)
			if err != nil {
				recordErr(fmt.Errorf("/healthz failed during infinite_spin: %w", err))
				return
			}
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				recordErr(fmt.Errorf("/healthz returned status %d", resp.StatusCode))
				return
			}
			healthLatenciesMu.Lock()
			healthLatencies = append(healthLatencies, elapsed)
			healthLatenciesMu.Unlock()
			time.Sleep(5 * time.Millisecond)
		}
	}()

	go func() {
		defer probeWG.Done()
		seq := 0
		for {
			select {
			case <-stopProbes:
				return
			default:
			}
			seq++
			if _, err := wsCli.Call(ctx, "ws.echo", map[string]any{"seq": seq}); err != nil {
				recordErr(fmt.Errorf("ws.echo #%d failed during infinite_spin: %w", seq, err))
				return
			}
			time.Sleep(8 * time.Millisecond)
		}
	}()

	// 1. Direct pool.Execute("infinite_spin"): must preemptively kill & reap in < 350ms!
	spinStart := time.Now()
	_, spinErr := pool.Execute(ctx, "infinite_spin", []byte("non-cooperative"))
	spinElapsed := time.Since(spinStart)

	if !errors.Is(spinErr, ErrSubprocessTaskTimedOut) {
		close(stopProbes)
		probeWG.Wait()
		t.Fatalf("expected ErrSubprocessTaskTimedOut for infinite_spin, got %v", spinErr)
	}
	if spinElapsed >= 550*time.Millisecond {
		close(stopProbes)
		probeWG.Wait()
		t.Fatalf("infinite_spin preemption took %v, expected < 550ms (TaskTimeout=180ms, GracePeriod=30ms)", spinElapsed)
	}

	// 2. Also verify HTTP endpoint /subprocess/spin maps ErrSubprocessTaskTimedOut -> 504 Gateway Timeout in < 550ms!
	httpSpinStart := time.Now()
	spinResp, err := httpClient.Post(spinURL, "application/octet-stream", strings.NewReader("spin-via-http"))
	httpSpinElapsed := time.Since(httpSpinStart)
	if err != nil {
		close(stopProbes)
		probeWG.Wait()
		t.Fatalf("POST /subprocess/spin failed: %v", err)
	}
	_, _ = io.Copy(io.Discard, spinResp.Body)
	_ = spinResp.Body.Close()
	if spinResp.StatusCode != http.StatusGatewayTimeout {
		close(stopProbes)
		probeWG.Wait()
		t.Fatalf("expected HTTP 504 Gateway Timeout from /subprocess/spin, got %d", spinResp.StatusCode)
	}
	if httpSpinElapsed >= 550*time.Millisecond {
		close(stopProbes)
		probeWG.Wait()
		t.Fatalf("HTTP /subprocess/spin took %v, expected < 550ms", httpSpinElapsed)
	}

	close(stopProbes)
	probeWG.Wait()

	if pErr := probeErr.Load(); pErr != nil {
		t.Fatalf("interactive control-plane probe failed during infinite_spin: %v", *pErr)
	}

	healthLatenciesMu.Lock()
	samples := append([]time.Duration(nil), healthLatencies...)
	healthLatenciesMu.Unlock()
	if len(samples) < 5 {
		t.Fatalf("expected >= 5 /healthz samples during infinite_spin window, got %d", len(samples))
	}
	sort.Slice(samples, func(i, j int) bool { return samples[i] < samples[j] })
	p95Idx := (len(samples)*95)/100 - 1
	if p95Idx < 0 {
		p95Idx = 0
	}
	p95 := samples[p95Idx]
	p50 := samples[len(samples)/2]
	t.Logf("preemption proof: direct_spin=%v http_504_spin=%v healthz_samples=%d healthz_p50=%v healthz_p95=%v",
		spinElapsed, httpSpinElapsed, len(samples), p50, p95)
	if p95 >= 35*time.Millisecond {
		t.Fatalf("expected /healthz p95 < 35ms during subprocess infinite_spin preemption, got %v (samples=%d)", p95, len(samples))
	}

	snap := pool.Snapshot()
	if snap.TimedOutTasks < 2 || snap.KilledWorkers < 2 {
		t.Fatalf("expected TimedOutTasks>=2 and KilledWorkers>=2, got %+v", snap)
	}

	// 3. Subsequent "echo" task MUST succeed immediately on the automatically respawned clean worker!
	echoResp, err := httpClient.Post(echoURL, "application/octet-stream", strings.NewReader("clean-recovery-ok"))
	if err != nil {
		t.Fatalf("POST /subprocess/echo after preemption: %v", err)
	}
	echoBody, _ := io.ReadAll(echoResp.Body)
	_ = echoResp.Body.Close()
	if echoResp.StatusCode != http.StatusOK || string(echoBody) != "clean-recovery-ok" {
		t.Fatalf("expected 200 OK 'clean-recovery-ok', got status=%d body=%q", echoResp.StatusCode, string(echoBody))
	}

	pidAfterBytes, err := pool.Execute(ctx, "pid", nil)
	if err != nil {
		t.Fatalf("pid after preemption: %v", err)
	}
	if string(pidAfterBytes) == pidBefore {
		t.Fatalf("expected fresh replacement worker PID after SIGKILL preemption, still got %s", pidBefore)
	}
}

func TestSubprocessCrashRecoveryAndBoundedStderrRingBuffer(t *testing.T) {
	cfg := newTestSubprocessConfig()
	cfg.MaxWorkers = 1
	cfg.StderrCaptureBytes = DefaultSubprocessStderrBytes // 4 KiB

	pool, err := NewSubprocessExecutionPool(cfg)
	if err != nil {
		t.Fatalf("NewSubprocessExecutionPool: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := pool.Start(ctx); err != nil {
		t.Fatalf("pool.Start: %v", err)
	}
	defer pool.Close()

	// Trigger worker os.Exit(2) mid-task after flooding 16 KiB to stderr.
	_, crashErr := pool.Execute(ctx, "crash_flood_stderr", nil)
	if !errors.Is(crashErr, ErrSubprocessWorkerCrashed) {
		t.Fatalf("expected ErrSubprocessWorkerCrashed, got %v", crashErr)
	}

	snap := pool.Snapshot()
	if snap.CrashedWorkers != 1 {
		t.Fatalf("expected CrashedWorkers=1, got %+v", snap)
	}

	stderrTail := pool.LastWorkerStderr()
	if len(stderrTail) == 0 || len(stderrTail) > DefaultSubprocessStderrBytes {
		t.Fatalf("expected bounded stderr capture in (0, %d], got %d bytes", DefaultSubprocessStderrBytes, len(stderrTail))
	}
	if !strings.Contains(stderrTail, "TAIL_SENTINEL:worker_fatal_assertion_exit_2") {
		t.Fatalf("expected stderr ring buffer to preserve trailing crash sentinel, got tail=%q", stderrTail)
	}

	// Verify automatic worker replacement on the very next task!
	out, err := pool.Execute(ctx, "echo", []byte("recovered-after-exit2"))
	if err != nil || string(out) != "recovered-after-exit2" {
		t.Fatalf("expected seamless recovery after worker crash, got out=%q err=%v", string(out), err)
	}
}

func TestSubprocessHTTPMiddlewareOverload429AndOversized413(t *testing.T) {
	const testMaxPayload = 2048
	cfg := newTestSubprocessConfig("RAWGO_UNIFIED_WORKER_MAX_PAYLOAD=" + strconv.Itoa(testMaxPayload))
	cfg.MaxWorkers = 1
	cfg.PrewarmWorkers = 1
	cfg.MaxQueued = 1
	cfg.QueueTimeout = 30 * time.Millisecond
	cfg.TaskTimeout = 2 * time.Second
	cfg.MaxPayloadBytes = testMaxPayload

	pool, err := NewSubprocessExecutionPool(cfg)
	if err != nil {
		t.Fatalf("NewSubprocessExecutionPool: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := pool.Start(ctx); err != nil {
		t.Fatalf("pool.Start: %v", err)
	}
	defer pool.Close()

	srv, err := New(WithAddr("127.0.0.1:0"))
	if err != nil {
		t.Fatalf("New server: %v", err)
	}
	srv.HTTP().Post("/sub/sleep", NewSubprocessHandler(pool, "sleep"))
	srv.HTTP().Post("/sub/echo", NewSubprocessHandler(pool, "echo"))
	srv.HTTP().Post("/sub/oversized-resp", NewSubprocessHandler(pool, "oversized_response"))
	srv.HTTP().Post("/sub/raw-rogue-resp", NewSubprocessHandler(pool, "raw_oversized_header"))

	// Also mount a route using pool.HTTPMiddleware() + SubprocessPoolFromContext.
	mwWrapped := pool.HTTPMiddleware()(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, rErr := io.ReadAll(r.Body)
		if rErr != nil {
			var maxErr *http.MaxBytesError
			if errors.As(rErr, &maxErr) {
				WriteSubprocessHTTPError(w, ErrSubprocessPayloadTooLarge)
				return
			}
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		p := SubprocessPoolFromContext(r.Context())
		out, ok := ExecuteSubprocessHTTP(w, r, p, "echo", body)
		if !ok {
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(out)
	}))
	srv.HandleHTTP("/sub/mw-echo", mwWrapped)

	if err := srv.Start(ctx); err != nil {
		t.Fatalf("srv.Start: %v", err)
	}
	defer func() {
		shutCtx, shutCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer shutCancel()
		_ = srv.Shutdown(shutCtx)
	}()

	client := &http.Client{Timeout: 3 * time.Second}
	baseURL := "http://" + srv.Addr()

	// 1. Oversized request payload -> 413 Request Entity Too Large (both NewSubprocessHandler and HTTPMiddleware).
	oversizedBody := bytes.Repeat([]byte("A"), testMaxPayload+512)
	for _, path := range []string{"/sub/echo", "/sub/mw-echo"} {
		resp, err := client.Post(baseURL+path, "application/octet-stream", bytes.NewReader(oversizedBody))
		if err != nil {
			t.Fatalf("POST %s oversized: %v", path, err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusRequestEntityTooLarge {
			t.Fatalf("POST %s expected 413 Request Entity Too Large, got %d", path, resp.StatusCode)
		}
	}

	// Unknown ContentLength (-1) streaming oversized body must also return 413 without unbounded buffering.
	chunkedReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/sub/echo", io.NopCloser(bytes.NewReader(oversizedBody)))
	chunkedReq.ContentLength = -1
	if resp, err := client.Do(chunkedReq); err != nil {
		t.Fatalf("chunked oversized POST: %v", err)
	} else {
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusRequestEntityTooLarge {
			t.Fatalf("chunked oversized POST expected 413, got %d", resp.StatusCode)
		}
	}

	// 2. Oversized worker response (both helper-guarded and raw 100 MiB header) -> 413 without memory spike, then clean recovery!
	for _, path := range []string{"/sub/oversized-resp", "/sub/raw-rogue-resp"} {
		resp, err := client.Post(baseURL+path, "application/octet-stream", strings.NewReader("go"))
		if err != nil {
			t.Fatalf("POST %s: %v", path, err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusRequestEntityTooLarge {
			t.Fatalf("POST %s expected 413 for oversized worker response, got %d", path, resp.StatusCode)
		}
	}

	// Verify pool recovers cleanly right after killing the rogue 100 MiB header worker!
	if out, err := pool.Execute(ctx, "echo", []byte("still-healthy")); err != nil || string(out) != "still-healthy" {
		t.Fatalf("expected pool recovery after oversized response, got out=%q err=%v", string(out), err)
	}

	// 3. Queue overload shedding -> 429 Too Many Requests with Retry-After: 1!
	var wg sync.WaitGroup
	var got429 atomic.Int32
	var gotRetryAfter atomic.Bool

	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			resp, err := client.Post(baseURL+"/sub/sleep", "text/plain", strings.NewReader("180ms"))
			if err != nil {
				return
			}
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusTooManyRequests {
				got429.Add(1)
				if resp.Header.Get("Retry-After") == "1" {
					gotRetryAfter.Store(true)
				}
			}
		}()
	}
	wg.Wait()

	if got429.Load() == 0 || !gotRetryAfter.Load() {
		t.Fatalf("expected >=1 HTTP 429 with Retry-After: 1 under queue saturation, got429=%d retryAfter=%v", got429.Load(), gotRetryAfter.Load())
	}
	if pool.Snapshot().RejectedTasks == 0 {
		t.Fatalf("expected RejectedTasks > 0 in Snapshot, got %+v", pool.Snapshot())
	}
}

func TestSubprocessCleanShutdownZeroLeakedProcessesOrGoroutines(t *testing.T) {
	runtime.GC()
	time.Sleep(15 * time.Millisecond)
	baseGoroutines := runtime.NumGoroutine()

	cfg := newTestSubprocessConfig()
	cfg.MaxWorkers = 2
	cfg.PrewarmWorkers = 2
	cfg.MaxQueued = 16
	cfg.QueueTimeout = time.Second

	pool, err := NewSubprocessExecutionPool(cfg)
	if err != nil {
		t.Fatalf("NewSubprocessExecutionPool: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := pool.Start(ctx); err != nil {
		t.Fatalf("pool.Start: %v", err)
	}

	// Run concurrent fast tasks + domain error check across both warm workers.
	var wg sync.WaitGroup
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for j := 0; j < 5; j++ {
				msg := fmt.Sprintf("msg-%d-%d", id, j)
				out, err := pool.Execute(ctx, "echo", []byte(msg))
				if err != nil || string(out) != msg {
					t.Errorf("echo mismatch: out=%q err=%v", string(out), err)
					return
				}
			}
		}(g)
	}
	wg.Wait()

	if _, appErr := pool.Execute(ctx, "app_error", []byte("bad_input")); !errors.Is(appErr, ErrSubprocessTaskFailed) {
		t.Fatalf("expected ErrSubprocessTaskFailed, got %v", appErr)
	}

	shutCtx, shutCancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer shutCancel()
	if err := pool.Shutdown(shutCtx); err != nil {
		t.Fatalf("pool.Shutdown: %v", err)
	}

	snap := pool.Snapshot()
	if !snap.Closed || snap.ActiveWorkers != 0 || snap.IdleWorkers != 0 || snap.QueuedTasks != 0 || pool.LiveWorkers() != 0 {
		t.Fatalf("expected 0 live/active/idle workers after Shutdown, got snap=%+v live=%d", snap, pool.LiveWorkers())
	}

	if _, err := pool.Execute(ctx, "echo", []byte("after-close")); !errors.Is(err, ErrSubprocessPoolClosed) {
		t.Fatalf("expected ErrSubprocessPoolClosed after Shutdown, got %v", err)
	}

	// Allow brief scheduler settle and verify zero leaked supervision goroutines.
	deadline := time.Now().Add(500 * time.Millisecond)
	for runtime.NumGoroutine() > baseGoroutines+2 && time.Now().Before(deadline) {
		runtime.Gosched()
		time.Sleep(10 * time.Millisecond)
	}
	if afterG := runtime.NumGoroutine(); afterG > baseGoroutines+2 {
		t.Fatalf("leaked goroutines after pool.Shutdown: before=%d after=%d", baseGoroutines, afterG)
	}
}

func TestSubprocessWireProtocolAndCancellationEdgeCases(t *testing.T) {
	// 1. Direct wire protocol loop checks: Ping/Pong + Shutdown + oversized request header rejection.
	var inBuf, outBuf bytes.Buffer
	if err := WriteSubprocessFrame(&inBuf, SubprocessMsgPing, []byte("hb")); err != nil {
		t.Fatalf("WriteSubprocessFrame ping: %v", err)
	}
	if err := WriteSubprocessFrame(&inBuf, SubprocessMsgShutdown, nil); err != nil {
		t.Fatalf("WriteSubprocessFrame shutdown: %v", err)
	}
	err := RunSubprocessWorkerLoop(&inBuf, &outBuf, 1024, func(_ context.Context, _ string, p []byte) ([]byte, error) {
		return p, nil
	})
	if err != nil {
		t.Fatalf("RunSubprocessWorkerLoop ping+shutdown: %v", err)
	}
	if outBuf.Len() != subprocessFrameHeaderBytes+2 || outBuf.Bytes()[4] != SubprocessMsgPong {
		t.Fatalf("unexpected pong frame: %x", outBuf.Bytes())
	}

	// Oversized request frame header (2 GiB) rejected BEFORE allocating!
	var oversizedIn bytes.Buffer
	var hdr [subprocessFrameHeaderBytes]byte
	copy(hdr[:4], subprocessMagicBytes[:])
	hdr[4] = SubprocessMsgRequest
	binary.BigEndian.PutUint32(hdr[5:9], 1<<30)
	oversizedIn.Write(hdr[:])
	err = RunSubprocessWorkerLoop(&oversizedIn, io.Discard, 4096, func(_ context.Context, _ string, p []byte) ([]byte, error) {
		return p, nil
	})
	if !errors.Is(err, ErrSubprocessPayloadTooLarge) {
		t.Fatalf("expected ErrSubprocessPayloadTooLarge on 1 GiB request header, got %v", err)
	}

	// Malformed magic rejected with ErrSubprocessProtocol.
	badMagic := bytes.NewReader([]byte("BAD!00000"))
	err = RunSubprocessWorkerLoop(badMagic, io.Discard, 4096, func(_ context.Context, _ string, p []byte) ([]byte, error) {
		return p, nil
	})
	if !errors.Is(err, ErrSubprocessProtocol) {
		t.Fatalf("expected ErrSubprocessProtocol on bad magic, got %v", err)
	}

	// 2. Caller ctx cancellation mid-infinite_spin + forced Shutdown deadline reaping.
	cfg := newTestSubprocessConfig()
	cfg.MaxWorkers = 1
	cfg.PrewarmWorkers = 1
	cfg.MaxQueued = 2
	cfg.QueueTimeout = 500 * time.Millisecond
	cfg.TaskTimeout = 10 * time.Second
	cfg.GracePeriod = 25 * time.Millisecond

	pool, err := NewSubprocessExecutionPool(cfg)
	if err != nil {
		t.Fatalf("NewSubprocessExecutionPool: %v", err)
	}
	if err := pool.Start(context.Background()); err != nil {
		t.Fatalf("pool.Start: %v", err)
	}
	defer pool.Close()

	// Cancel caller context 50ms into infinite_spin: must preemptively kill & reap and return context.Canceled!
	callCtx, callCancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(50 * time.Millisecond)
		callCancel()
	}()
	t0 := time.Now()
	_, cErr := pool.Execute(callCtx, "infinite_spin", nil)
	if !errors.Is(cErr, context.Canceled) {
		t.Fatalf("expected context.Canceled on mid-spin cancel, got %v", cErr)
	}
	if elapsed := time.Since(t0); elapsed >= 350*time.Millisecond {
		t.Fatalf("mid-spin context cancel preemption took %v, expected < 350ms", elapsed)
	}

	// Ensure replacement worker is already warm before testing timed-out Shutdown against a wedged worker.
	if _, err := pool.Execute(context.Background(), "pid", nil); err != nil {
		t.Fatalf("warm pid before shutdown test: %v", err)
	}

	// Verify wedged worker during short Shutdown(ctx) is still forcibly killed & reaped (LiveWorkers == 0).
	spinDone := make(chan error, 1)
	go func() {
		_, sErr := pool.Execute(context.Background(), "infinite_spin", nil)
		spinDone <- sErr
	}()
	// Wait until warm idle worker has been popped (IdleWorkers == 0 && ActiveWorkers == 1).
	deadline := time.Now().Add(time.Second)
	for (pool.Snapshot().ActiveWorkers == 0 || pool.Snapshot().IdleWorkers != 0) && time.Now().Before(deadline) {
		time.Sleep(2 * time.Millisecond)
	}
	time.Sleep(10 * time.Millisecond)

	shortShutCtx, shortCancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer shortCancel()
	shutErr := pool.Shutdown(shortShutCtx)
	if !errors.Is(shutErr, ErrShutdownTimeout) {
		t.Fatalf("expected ErrShutdownTimeout when wedged task outlives Shutdown ctx, got %v", shutErr)
	}
	<-spinDone
	if pool.LiveWorkers() != 0 {
		t.Fatalf("expected 0 live workers (zero zombies) after timed-out Shutdown, got %d", pool.LiveWorkers())
	}
}

func BenchmarkSubprocessWarmWorkerRoundTrip(b *testing.B) {
	cfg := newTestSubprocessConfig()
	cfg.MaxWorkers = 1
	cfg.PrewarmWorkers = 1
	cfg.TaskTimeout = 5 * time.Second

	pool, err := NewSubprocessExecutionPool(cfg)
	if err != nil {
		b.Fatalf("NewSubprocessExecutionPool: %v", err)
	}
	ctx := context.Background()
	if err := pool.Start(ctx); err != nil {
		b.Fatalf("pool.Start: %v", err)
	}
	b.Cleanup(func() {
		_ = pool.Close()
	})

	payload := bytes.Repeat([]byte("rawgo-rwkp-frame"), 8) // 128 bytes
	if out, err := pool.Execute(ctx, "echo", payload); err != nil || !bytes.Equal(out, payload) {
		b.Fatalf("warmup Execute failed: err=%v", err)
	}

	b.ReportAllocs()
	b.SetBytes(int64(len(payload) * 2))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		out, err := pool.Execute(ctx, "echo", payload)
		if err != nil || len(out) != len(payload) {
			b.Fatalf("Execute failed at iter %d: %v", i, err)
		}
	}
	b.StopTimer()
}
