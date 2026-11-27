package unified

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type trackedReadCloser struct {
	r      io.Reader
	closed *atomic.Int64
	once   sync.Once
}

func (t *trackedReadCloser) Read(p []byte) (int, error) {
	return t.r.Read(p)
}

func (t *trackedReadCloser) Close() error {
	t.once.Do(func() {
		t.closed.Add(1)
	})
	return nil
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestZeroIdleGoroutinesOnConstruction(t *testing.T) {
	runtime.GC()
	time.Sleep(10 * time.Millisecond)
	before := runtime.NumGoroutine()

	_ = NewHedgeBudgetBucket(0.10, 10, 2)
	_ = NewRollingLatencyTracker(256)
	_ = NewHedgedExecutor[int](DefaultHedgeConfig(), nil)
	_ = NewAdaptiveCircuitBreaker(DefaultCircuitBreakerConfig())
	_, _ = NewResilientOutboundTransport(
		roundTripFunc(func(*http.Request) (*http.Response, error) { return nil, nil }),
		DefaultHedgeConfig(),
		DefaultCircuitBreakerConfig(),
		NewDeadlineBudgetController(DefaultDeadlineBudgetPolicy()),
	)

	after := runtime.NumGoroutine()
	if after > before {
		t.Fatalf("expected zero background goroutines spawned at idle construction: before=%d after=%d", before, after)
	}
}

func TestHedgedRoundTripperTailWinLoserCancelBodyCleanupAndIdempotency(t *testing.T) {
	var (
		createdBodies  atomic.Int64
		closedBodies   atomic.Int64
		primaryCancel  atomic.Int64
		unkeyedPosts   atomic.Int64
		keyedPostCalls atomic.Int64
	)

	base := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		attempt := req.Header.Get(HeaderHedgeAttempt)
		switch req.URL.Path {
		case "/slow-primary":
			if attempt == "1" {
				select {
				case <-req.Context().Done():
					primaryCancel.Add(1)
					return nil, req.Context().Err()
				case <-time.After(250 * time.Millisecond):
				}
			}
			createdBodies.Add(1)
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"X-Winner-Attempt": []string{attempt}},
				Body: &trackedReadCloser{
					r:      strings.NewReader("hedged-ok"),
					closed: &closedBodies,
				},
				Request: req,
			}, nil

		case "/race-both-return-bodies":
			// Primary ignores cancel briefly and returns a real *http.Response right after hedge wins,
			// exercising hedgeCoord's deterministic loser body drain & close!
			if attempt == "1" {
				<-req.Context().Done()
				primaryCancel.Add(1)
				createdBodies.Add(1)
				return &http.Response{
					StatusCode: http.StatusOK,
					Body: &trackedReadCloser{
						r:      strings.NewReader("late-primary-body-must-be-closed"),
						closed: &closedBodies,
					},
					Request: req,
				}, nil
			}
			createdBodies.Add(1)
			return &http.Response{
				StatusCode: http.StatusOK,
				Body: &trackedReadCloser{
					r:      strings.NewReader("fast-hedge-winner"),
					closed: &closedBodies,
				},
				Request: req,
			}, nil

		case "/post":
			bodyBytes, err := io.ReadAll(req.Body)
			if err != nil {
				return nil, err
			}
			_ = req.Body.Close()
			if req.Header.Get(HeaderIdempotencyKey) == "" && req.Header.Get(HeaderXIdempotencyKey) == "" {
				unkeyedPosts.Add(1)
				time.Sleep(25 * time.Millisecond)
				createdBodies.Add(1)
				return &http.Response{
					StatusCode: http.StatusCreated,
					Body:       &trackedReadCloser{r: bytes.NewReader(bodyBytes), closed: &closedBodies},
					Request:    req,
				}, nil
			}
			n := keyedPostCalls.Add(1)
			if attempt == "1" && n == 1 {
				select {
				case <-req.Context().Done():
					return nil, req.Context().Err()
				case <-time.After(200 * time.Millisecond):
				}
			}
			createdBodies.Add(1)
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"X-Winner-Attempt": []string{attempt}},
				Body:       &trackedReadCloser{r: bytes.NewReader(bodyBytes), closed: &closedBodies},
				Request:    req,
			}, nil
		default:
			return nil, errors.New("unexpected path")
		}
	})

	hrt := NewHedgedRoundTripper(base, HedgeConfig{
		HedgeDelay:         8 * time.Millisecond,
		DynamicP95Delay:    false,
		MaxHedgeRatio:      0.50,
		MaxBurstHedges:     20,
		InitialHedgeTokens: 20,
	})

	baselineGoroutines := runtime.NumGoroutine()

	// 1. Slow primary GET -> hedged attempt 2 wins, primary context cancelled immediately!
	for i := 0; i < 10; i++ {
		req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "http://example.internal/slow-primary", nil)
		if err != nil {
			t.Fatalf("NewRequest: %v", err)
		}
		resp, err := hrt.RoundTrip(req)
		if err != nil {
			t.Fatalf("RoundTrip(%d) failed: %v", i, err)
		}
		if got := resp.Header.Get("X-Winner-Attempt"); got != "2" {
			t.Fatalf("expected X-Winner-Attempt=2, got %q", got)
		}
		DrainAndCloseHTTPResponse(resp)
	}
	cancelWaitDeadline := time.Now().Add(100 * time.Millisecond)
	for primaryCancel.Load() < 10 && time.Now().Before(cancelWaitDeadline) {
		time.Sleep(time.Millisecond)
	}
	if primaryCancel.Load() < 10 {
		t.Fatalf("expected all 10 slow primaries cancelled immediately, got %d", primaryCancel.Load())
	}

	// 2. Late-returning primary *http.Response body must be automatically drained & closed!
	for i := 0; i < 5; i++ {
		req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "http://example.internal/race-both-return-bodies", nil)
		resp, err := hrt.RoundTrip(req)
		if err != nil {
			t.Fatalf("race RoundTrip failed: %v", err)
		}
		DrainAndCloseHTTPResponse(resp)
	}

	// 3. Unkeyed POST MUST NEVER hedge even when slower than HedgeDelay!
	unkeyedReq, _ := http.NewRequestWithContext(
		context.Background(),
		http.MethodPost,
		"http://example.internal/post",
		bytes.NewReader([]byte(`{"charge":100}`)),
	)
	unkeyedResp, err := hrt.RoundTrip(unkeyedReq)
	if err != nil {
		t.Fatalf("unkeyed POST failed: %v", err)
	}
	DrainAndCloseHTTPResponse(unkeyedResp)
	if unkeyedPosts.Load() != 1 {
		t.Fatalf("unkeyed POST must execute exactly once without hedging, got %d", unkeyedPosts.Load())
	}

	// 4. Keyed POST carrying Idempotency-Key + replayable GetBody DOES hedge safely!
	keyedReq, _ := http.NewRequestWithContext(
		context.Background(),
		http.MethodPost,
		"http://example.internal/post",
		bytes.NewReader([]byte(`{"charge":100,"idem":true}`)),
	)
	keyedReq.Header.Set(HeaderIdempotencyKey, "idem-key-12345")
	keyedResp, err := hrt.RoundTrip(keyedReq)
	if err != nil {
		t.Fatalf("keyed POST failed: %v", err)
	}
	payload, _ := io.ReadAll(keyedResp.Body)
	DrainAndCloseHTTPResponse(keyedResp)
	if keyedResp.Header.Get("X-Winner-Attempt") != "2" || string(payload) != `{"charge":100,"idem":true}` {
		t.Fatalf("expected keyed POST hedge win with intact body, attempt=%q body=%q",
			keyedResp.Header.Get("X-Winner-Attempt"), string(payload))
	}

	// Wait briefly for cancelled loser goroutines to exit and verify ZERO body or goroutine leaks!
	deadline := time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(deadline) {
		if closedBodies.Load() == createdBodies.Load() && runtime.NumGoroutine() <= baselineGoroutines+1 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if closedBodies.Load() != createdBodies.Load() {
		t.Fatalf("response body leak: closed=%d != created=%d", closedBodies.Load(), createdBodies.Load())
	}
	if curG := runtime.NumGoroutine(); curG > baselineGoroutines+2 {
		t.Fatalf("goroutine leak after hedged RoundTrips: baseline=%d current=%d", baselineGoroutines, curG)
	}

	stats := hrt.Stats()
	if stats.HedgeWins < 15 || stats.NonIdempotentBypassed != 1 || stats.TailP99Ns <= 0 {
		t.Fatalf("unexpected HedgedStats: %+v", stats)
	}
}

func TestHedgeBudgetBucketPreventsBrownoutRetryStorm(t *testing.T) {
	// Default 10% hedge ratio with initial 2 tokens and max burst 3:
	// Across 100 slow requests in a total brownout, at most 2 + 100*0.10 = 12 hedges can fire!
	exec := NewHedgedExecutor[string](HedgeConfig{
		HedgeDelay:         2 * time.Millisecond,
		DynamicP95Delay:    false,
		MaxHedgeRatio:      0.10,
		MaxBurstHedges:     3,
		InitialHedgeTokens: 2,
	}, nil)

	var totalUpstreamCalls atomic.Int64
	for i := 0; i < 100; i++ {
		val, err := exec.ExecuteIdempotent(context.Background(), func(ctx context.Context, attempt int) (string, error) {
			totalUpstreamCalls.Add(1)
			select {
			case <-ctx.Done():
				return "", ctx.Err()
			case <-time.After(10 * time.Millisecond):
				return "ok", nil
			}
		})
		if err != nil || val != "ok" {
			t.Fatalf("brownout request %d failed: %v", i, err)
		}
	}

	stats := exec.Stats()
	if stats.HedgesLaunched > 12 {
		t.Fatalf("retry storm! HedgesLaunched=%d exceeded 10%% budget cap (max 12)", stats.HedgesLaunched)
	}
	if stats.BudgetSuppressed < 85 {
		t.Fatalf("expected BudgetSuppressed >= 85 under sustained brownout, got %d (stats=%+v)",
			stats.BudgetSuppressed, stats)
	}
	if totalUpstreamCalls.Load() > 112 {
		t.Fatalf("upstream amplification exceeded 1.12x: got %d calls for 100 requests", totalUpstreamCalls.Load())
	}
}

func TestRollingP95DynamicHedgeDelay(t *testing.T) {
	exec := NewHedgedExecutor[int](HedgeConfig{
		HedgeDelay:         100 * time.Millisecond, // warm-up fallback before 16 samples
		DynamicP95Delay:    true,
		MinHedgeDelay:      2 * time.Millisecond,
		MaxHedgeDelay:      500 * time.Millisecond,
		MinQuantileSamples: 16,
		LatencyWindowSize:  64,
	}, nil)

	if got := exec.EffectiveHedgeDelay(); got != 100*time.Millisecond {
		t.Fatalf("before MinQuantileSamples expected warm-up 100ms, got %v", got)
	}
	for i := 0; i < 19; i++ {
		exec.latency.Record(int64(4 * time.Millisecond))
	}
	exec.latency.Record(int64(25 * time.Millisecond)) // 1 out of 20 -> P95 index 18 (4ms), P99 index 19 (25ms)

	eff := exec.EffectiveHedgeDelay()
	if eff < 3*time.Millisecond || eff > 6*time.Millisecond {
		t.Fatalf("expected rolling P95 hedge delay ~4ms, got %v", eff)
	}
	st := exec.Stats()
	if st.TailP99Ns != int64(25*time.Millisecond) {
		t.Fatalf("expected TailP99Ns=25ms, got %d", st.TailP99Ns)
	}
}

func TestAdaptiveCircuitBreakerStateMachineAndSingleFlightHalfOpen(t *testing.T) {
	var nowMu sync.Mutex
	now := time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time {
		nowMu.Lock()
		defer nowMu.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		nowMu.Lock()
		now = now.Add(d)
		nowMu.Unlock()
	}

	cb := NewAdaptiveCircuitBreaker(CircuitBreakerConfig{
		WindowSize:               10,
		MinSamples:               6,
		FailureRatioThreshold:    0.50,
		OpenCooldown:             5 * time.Second,
		HalfOpenMaxProbes:        1, // strict single-flight Half-Open gating!
		HalfOpenSuccessThreshold: 2,
		Clock:                    clock,
	})

	// 1. Fewer than MinSamples (3 failures out of 3) must NOT trip Open yet.
	boom := errors.New("upstream connection reset")
	for i := 0; i < 3; i++ {
		_ = cb.Execute(context.Background(), func(context.Context) error { return boom })
	}
	if st := cb.State(); st != CircuitClosed {
		t.Fatalf("breaker tripped before MinSamples: state=%s", st)
	}

	// 2. Record 3 successes -> 3 failures / 6 samples == 0.50 >= 0.50 -> trips CLOSED -> OPEN!
	for i := 0; i < 3; i++ {
		if err := cb.Execute(context.Background(), func(context.Context) error { return nil }); err != nil {
			t.Fatalf("unexpected error while closed: %v", err)
		}
	}
	if st := cb.State(); st != CircuitOpen {
		t.Fatalf("expected CircuitOpen at 50%% failure ratio over 6 samples, got %s", st)
	}

	// 3. While OPEN, calls fast-fail BEFORE invoking fn, matching both ErrCircuitOpen & ErrOverloaded!
	calledWhileOpen := false
	err := cb.Execute(context.Background(), func(context.Context) error {
		calledWhileOpen = true
		return nil
	})
	if calledWhileOpen || !errors.Is(err, ErrCircuitOpen) || !errors.Is(err, ErrOverloaded) {
		t.Fatalf("expected fast-fail ErrCircuitOpen/ErrOverloaded without calling fn, called=%v err=%v", calledWhileOpen, err)
	}

	// Verify WrapHTTP emits 503 Service Unavailable with X-RawGo-Circuit-State: OPEN.
	srvHandler := cb.WrapHTTP(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	rec := httptest.NewRecorder()
	srvHandler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/health", nil))
	if rec.Code != http.StatusServiceUnavailable || rec.Header().Get(HeaderCircuitState) != string(CircuitOpen) {
		t.Fatalf("expected 503 with X-RawGo-Circuit-State=OPEN, got code=%d hdr=%q",
			rec.Code, rec.Header().Get(HeaderCircuitState))
	}

	// 4. Advance past OpenCooldown -> HALF_OPEN single-flight probe gating!
	advance(6 * time.Second)
	if st := cb.State(); st != CircuitHalfOpen {
		t.Fatalf("expected CircuitHalfOpen after cooldown, got %s", st)
	}

	probeRelease, err := cb.Allow()
	if err != nil {
		t.Fatalf("first Half-Open probe must be admitted, got %v", err)
	}
	// Concurrent callers while single-flight probe is in flight MUST fast-fail with ErrCircuitOpen!
	for i := 0; i < 8; i++ {
		if _, err2 := cb.Allow(); !errors.Is(err2, ErrCircuitOpen) {
			t.Fatalf("concurrent Half-Open caller %d should have been gated with ErrCircuitOpen, got %v", i, err2)
		}
	}

	// 5. Failed Half-Open probe immediately trips back to OPEN!
	probeRelease(CircuitOutcomeFailure)
	if st := cb.State(); st != CircuitOpen {
		t.Fatalf("failed Half-Open probe must re-open circuit, got %s", st)
	}

	// 6. Advance cooldown again and succeed HalfOpenSuccessThreshold (2) consecutive probes -> CLOSED!
	advance(6 * time.Second)
	for i := 0; i < 2; i++ {
		if err := cb.Execute(context.Background(), func(context.Context) error { return nil }); err != nil {
			t.Fatalf("Half-Open recovery probe %d failed: %v", i, err)
		}
	}
	snap := cb.Snapshot()
	if snap.State != CircuitClosed || snap.WindowFailures != 0 || snap.TransitionsToClosed != 1 {
		t.Fatalf("expected clean reset to CircuitClosed, got %+v", snap)
	}
}

func TestComposedHedgedCircuitBreakerAndDeadlineBudgetController(t *testing.T) {
	dbc := NewDeadlineBudgetController(DeadlineBudgetPolicy{
		DefaultTimeout:         2 * time.Second,
		MaxTimeout:             5 * time.Second,
		MinRemainingBudget:     15 * time.Millisecond,
		NetworkOverheadReserve: 2 * time.Millisecond,
	})

	var upstreamAttempts atomic.Int64
	var sawDeadlineHeader atomic.Bool

	upstream := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		n := upstreamAttempts.Add(1)
		if req.Header.Get(HeaderTimeoutMs) != "" && req.Header.Get(HeaderGrpcTimeout) != "" {
			sawDeadlineHeader.Store(true)
		}
		// Make odd primary attempts slow so hedged secondary wins and cancels primary:
		// verifies cancelled primary NEVER trips AdaptiveCircuitBreaker!
		if req.Header.Get(HeaderHedgeAttempt) == "1" && n%2 == 1 {
			select {
			case <-req.Context().Done():
				return nil, req.Context().Err()
			case <-time.After(120 * time.Millisecond):
			}
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader("ok")),
			Request:    req,
		}, nil
	})

	rt, breaker := NewResilientOutboundTransport(
		upstream,
		HedgeConfig{
			HedgeDelay:         5 * time.Millisecond,
			DynamicP95Delay:    false,
			MaxHedgeRatio:      0.50,
			MaxBurstHedges:     20,
			InitialHedgeTokens: 20,
		},
		CircuitBreakerConfig{
			WindowSize:            10,
			MinSamples:            4,
			FailureRatioThreshold: 0.50,
			OpenCooldown:          time.Second,
		},
		dbc,
	)

	// 1. Run 12 hedged requests carrying a healthy 500ms deadline:
	//    Hedge cancellations occur on slow primaries, yet breaker MUST remain CLOSED with 0 failures!
	for i := 0; i < 12; i++ {
		ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://mesh.internal/items", nil)
		resp, err := rt.RoundTrip(req)
		cancel()
		if err != nil {
			t.Fatalf("composed RoundTrip(%d) failed: %v", i, err)
		}
		DrainAndCloseHTTPResponse(resp)
	}
	if !sawDeadlineHeader.Load() {
		t.Fatalf("expected DeadlineBudgetController outbound headers propagated")
	}
	if snap := breaker.Snapshot(); snap.State != CircuitClosed || snap.TotalFailures != 0 {
		t.Fatalf("cancelled hedges must not count as breaker failures: %+v", snap)
	}

	// 2. Request with only 5ms remaining (< 15ms MinRemainingBudget + 2ms reserve) sheds immediately
	//    with ErrDeadlineBudgetExceeded BEFORE network I/O and without recording breaker failure!
	callsBefore := upstreamAttempts.Load()
	tightCtx, cancelTight := context.WithTimeout(context.Background(), 5*time.Millisecond)
	defer cancelTight()
	tightReq, _ := http.NewRequestWithContext(tightCtx, http.MethodGet, "http://mesh.internal/items", nil)
	_, err := rt.RoundTrip(tightReq)
	if !errors.Is(err, ErrDeadlineBudgetExceeded) {
		t.Fatalf("expected ErrDeadlineBudgetExceeded on tight budget, got %v", err)
	}
	if upstreamAttempts.Load() != callsBefore {
		t.Fatalf("insufficient deadline request must shed before upstream RoundTrip")
	}
	if breaker.Snapshot().TotalFailures != 0 {
		t.Fatalf("deadline budget pre-shed must not increment upstream breaker failures")
	}
}

func BenchmarkHedgedExecutorFastPrimary(b *testing.B) {
	exec := NewHedgedExecutor[int](HedgeConfig{
		HedgeDelay:         25 * time.Millisecond,
		DynamicP95Delay:    false,
		MaxHedgeRatio:      0.10,
		MaxBurstHedges:     10,
		InitialHedgeTokens: 10,
	}, nil)
	ctx := context.Background()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		v, err := exec.ExecuteIdempotent(ctx, func(_ context.Context, _ int) (int, error) {
			return 42, nil
		})
		if err != nil || v != 42 {
			b.Fatalf("unexpected: %v %d", err, v)
		}
	}
}

func BenchmarkHedgedRoundTripperFastPrimary(b *testing.B) {
	staticResp := &http.Response{
		StatusCode: http.StatusOK,
		Body:       http.NoBody,
	}
	base := roundTripFunc(func(_ *http.Request) (*http.Response, error) {
		return staticResp, nil
	})
	hrt := NewHedgedRoundTripper(base, HedgeConfig{
		HedgeDelay:         25 * time.Millisecond,
		DynamicP95Delay:    false,
		MaxHedgeRatio:      0.10,
		MaxBurstHedges:     10,
		InitialHedgeTokens: 10,
	})
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "http://mesh.internal/ping", nil)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		resp, err := hrt.RoundTrip(req)
		if err != nil || resp.StatusCode != http.StatusOK {
			b.Fatalf("unexpected: %v", err)
		}
	}
}

func TestHedgedRoundTripperLargeStreamingBodyNoPrematureCancel(t *testing.T) {
	largePayload := bytes.Repeat([]byte("RAWGO-FRTB-STREAM-CHUNK-"), 8192) // 196,608 bytes (>4 KiB transport read buffer)
	var attemptNum atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := attemptNum.Add(1)
		// On request #2 (1st request of second call), stall primary so hedge attempt wins and streams 192 KiB!
		if n == 2 {
			select {
			case <-time.After(120 * time.Millisecond):
			case <-r.Context().Done():
				return
			}
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		flusher, _ := w.(http.Flusher)
		for off := 0; off < len(largePayload); off += 8192 {
			_, _ = w.Write(largePayload[off : off+8192])
			if flusher != nil {
				flusher.Flush()
			}
		}
	}))
	defer srv.Close()

	client := &http.Client{
		Transport: NewHedgedRoundTripper(http.DefaultTransport, HedgeConfig{
			HedgeDelay:         15 * time.Millisecond,
			DynamicP95Delay:    false,
			MaxHedgeRatio:      0.50,
			MaxBurstHedges:     5,
			InitialHedgeTokens: 5,
		}),
	}

	// Call 1: Primary wins and streams full 192 KiB body without premature attemptCtx cancellation.
	// Call 2: Secondary hedge wins (canceling slow primary immediately) and streams full 192 KiB body.
	for callIdx := 1; callIdx <= 2; callIdx++ {
		resp, err := client.Get(srv.URL + "/large")
		if err != nil {
			t.Fatalf("call %d Get failed: %v", callIdx, err)
		}
		got, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if err != nil {
			t.Fatalf("call %d io.ReadAll failed (premature attemptCtx cancel?): %v", callIdx, err)
		}
		if !bytes.Equal(got, largePayload) {
			t.Fatalf("call %d payload length=%d want=%d", callIdx, len(got), len(largePayload))
		}
	}
}

func BenchmarkAdaptiveCircuitBreakerAllow(b *testing.B) {
	cb := NewAdaptiveCircuitBreaker(DefaultCircuitBreakerConfig())
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			rel, err := cb.Allow()
			if err != nil {
				b.Fatalf("Allow failed: %v", err)
			}
			rel(CircuitOutcomeSuccess)
		}
	})
}
