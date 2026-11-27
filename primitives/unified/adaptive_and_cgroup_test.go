package unified

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestAdaptiveConcurrencyZeroGoroutinesAndIdempotentRelease(t *testing.T) {
	runtime.GC()
	time.Sleep(10 * time.Millisecond)
	beforeG := runtime.NumGoroutine()

	lim := NewAdaptiveConcurrencyLimiter(AdaptiveConcurrencyConfig{
		Algorithm:    AlgorithmVegas,
		InitialLimit: 8,
		MinLimit:     2,
		MaxLimit:     32,
	})
	afterG := runtime.NumGoroutine()
	if afterG > beforeG {
		t.Fatalf("NewAdaptiveConcurrencyLimiter spawned background goroutines: before=%d after=%d", beforeG, afterG)
	}

	ctx := context.Background()
	rel, err := lim.Acquire(ctx)
	if err != nil {
		t.Fatalf("Acquire failed: %v", err)
	}
	if got := lim.Snapshot().InFlight; got != 1 {
		t.Fatalf("expected InFlight=1 after Acquire, got %d", got)
	}

	// Idempotent release: calling rel multiple times (even concurrently) must decrement InFlight exactly once.
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rel(2*time.Millisecond, false)
		}()
	}
	wg.Wait()

	snap := lim.Snapshot()
	if snap.InFlight != 0 {
		t.Fatalf("expected InFlight=0 after concurrent idempotent release, got %d", snap.InFlight)
	}
	if snap.Admitted != 1 {
		t.Fatalf("expected Admitted=1, got %d", snap.Admitted)
	}
}

func TestAdaptiveConcurrencyVegasGrowthContractionAndRecovery(t *testing.T) {
	lim := NewAdaptiveConcurrencyLimiter(AdaptiveConcurrencyConfig{
		Algorithm:       AlgorithmVegas,
		InitialLimit:    16,
		MinLimit:        4,
		MaxLimit:        128,
		Smoothing:       0.2,
		VegasAlpha:      3,
		VegasBeta:       6,
		RTTResetSamples: 500,
	})

	ctx := context.Background()

	// Phase 1: Low stable 1ms RTT under high utilization (>= 50% of CurrentLimit in flight).
	for round := 0; round < 32; round++ {
		target := lim.Snapshot().CurrentLimit
		if target < 2 {
			target = 2
		}
		batch := target/2 + 1
		releases := make([]func(time.Duration, bool), 0, batch)
		for i := 0; i < batch; i++ {
			rel, err := lim.Acquire(ctx)
			if err != nil {
				break
			}
			releases = append(releases, rel)
		}
		for _, rel := range releases {
			rel(1*time.Millisecond, false)
		}
	}

	grown := lim.Snapshot()
	if grown.CurrentLimit <= 32 {
		t.Fatalf("expected Vegas CurrentLimit to grow significantly above initial 16 under stable 1ms RTT, got %d", grown.CurrentLimit)
	}
	t.Logf("Vegas Phase 1 (1ms healthy): limit=%d minRTT=%dns", grown.CurrentLimit, grown.MinRTTNanos)

	// Phase 2A: Downstream RTT spikes to 25ms -> queueSize > beta -> CurrentLimit contracts automatically.
	for i := 0; i < 40; i++ {
		lim.RecordSample(25*time.Millisecond, false)
	}
	afterSpike := lim.Snapshot()
	if afterSpike.CurrentLimit >= grown.CurrentLimit-20 {
		t.Fatalf("expected Vegas CurrentLimit to contract under 25ms RTT spike (from %d), got %d",
			grown.CurrentLimit, afterSpike.CurrentLimit)
	}
	t.Logf("Vegas Phase 2A (25ms spike): limit=%d (down from %d)", afterSpike.CurrentLimit, grown.CurrentLimit)

	// Phase 2B: Downstream overload/error events trigger multiplicative 0.85x backoff down toward MinLimit.
	beforeErrLimit := afterSpike.CurrentLimit
	for i := 0; i < 12; i++ {
		lim.RecordSample(25*time.Millisecond, true)
	}
	afterErr := lim.Snapshot()
	if afterErr.CurrentLimit >= beforeErrLimit || afterErr.DroppedOverloadEvents != 12 {
		t.Fatalf("expected multiplicative backoff on errors: before=%d after=%d droppedEvents=%d",
			beforeErrLimit, afterErr.CurrentLimit, afterErr.DroppedOverloadEvents)
	}
	if afterErr.CurrentLimit < 4 {
		t.Fatalf("CurrentLimit violated MinLimit=4: got %d", afterErr.CurrentLimit)
	}
	t.Logf("Vegas Phase 2B (overload errors): limit=%d droppedOverloadEvents=%d",
		afterErr.CurrentLimit, afterErr.DroppedOverloadEvents)

	// Phase 3: RTT returns to 1ms under utilization -> CurrentLimit recovers cleanly.
	for i := 0; i < 40; i++ {
		lim.RecordSample(1*time.Millisecond, false)
	}
	recovered := lim.Snapshot()
	if recovered.CurrentLimit <= afterErr.CurrentLimit+20 {
		t.Fatalf("expected Vegas CurrentLimit to recover when RTT returns to 1ms: low=%d recovered=%d",
			afterErr.CurrentLimit, recovered.CurrentLimit)
	}
	t.Logf("Vegas Phase 3 (1ms recovery): limit=%d", recovered.CurrentLimit)
}

func TestAdaptiveConcurrencyVegasMinRTTRecalibration(t *testing.T) {
	lim := NewAdaptiveConcurrencyLimiter(AdaptiveConcurrencyConfig{
		Algorithm:       AlgorithmVegas,
		InitialLimit:    8,
		MinLimit:        4,
		MaxLimit:        64,
		RTTResetSamples: 20,
	})

	// Seed an unrepresentative fluke 50µs sample, followed by steady 2ms normal RTT.
	lim.RecordSample(50*time.Microsecond, false)
	if got := lim.Snapshot().MinRTTNanos; got != int64(50*time.Microsecond) {
		t.Fatalf("expected initial MinRTTNanos=50000, got %d", got)
	}

	for i := 0; i < 60; i++ {
		lim.RecordSample(2*time.Millisecond, false)
	}
	snap := lim.Snapshot()
	if snap.MinRTTNanos < int64(1500*time.Microsecond) {
		t.Fatalf("expected MinRTTNanos to recalibrate away from 50µs fluke toward 2ms, got %dns", snap.MinRTTNanos)
	}
	if snap.CurrentLimit <= 8 {
		t.Fatalf("expected CurrentLimit to resume growing after minRTT recalibration, got %d", snap.CurrentLimit)
	}
}

func TestAdaptiveConcurrencyGradient2BaselineDriftAndSpikeShedding(t *testing.T) {
	lim := NewAdaptiveConcurrencyLimiter(AdaptiveConcurrencyConfig{
		Algorithm:    AlgorithmGradient2,
		InitialLimit: 32,
		MinLimit:     4,
		MaxLimit:     256,
		Smoothing:    0.2,
	})

	// Phase 1: Warm up at 1ms baseline.
	for i := 0; i < 30; i++ {
		lim.RecordSample(1*time.Millisecond, false)
	}
	warmSnap := lim.Snapshot()
	if warmSnap.CurrentLimit <= 48 {
		t.Fatalf("expected Gradient2 CurrentLimit to grow at 1ms baseline, got %d", warmSnap.CurrentLimit)
	}

	// Phase 2: Long-term steady baseline RTT shift (1ms -> 5ms) must NOT collapse to MinLimit (4),
	// and must track the new 5ms baseline cleanly.
	minObservedDuringShift := warmSnap.CurrentLimit
	for step := 1; step <= 40; step++ {
		// Gradual drift 1ms -> 5ms over 40 samples
		rtt := time.Millisecond + time.Duration(step)*100*time.Microsecond
		lim.RecordSample(rtt, false)
		if cur := lim.Snapshot().CurrentLimit; cur < minObservedDuringShift {
			minObservedDuringShift = cur
		}
	}
	for i := 0; i < 50; i++ {
		lim.RecordSample(5*time.Millisecond, false)
		if cur := lim.Snapshot().CurrentLimit; cur < minObservedDuringShift {
			minObservedDuringShift = cur
		}
	}
	steady5ms := lim.Snapshot()
	if minObservedDuringShift <= lim.Config().MinLimit {
		t.Fatalf("Gradient2 collapsed to MinLimit (%d) during 1ms->5ms baseline drift (minObserved=%d)",
			lim.Config().MinLimit, minObservedDuringShift)
	}
	if steady5ms.CurrentLimit < 48 {
		t.Fatalf("expected Gradient2 to thrive at new 5ms steady baseline, got limit=%d", steady5ms.CurrentLimit)
	}
	t.Logf("Gradient2 after 1ms->5ms drift: minObserved=%d steadyLimit=%d shortRTT=%dns longRTT=%dns gradient=%.3f",
		minObservedDuringShift, steady5ms.CurrentLimit, steady5ms.ShortRTTNanos, steady5ms.LongRTTNanos, steady5ms.Gradient)

	// Also verify even an abrupt step shift (5ms -> 15ms) does not pin Gradient2 at MinLimit.
	for i := 0; i < 60; i++ {
		lim.RecordSample(15*time.Millisecond, false)
		if cur := lim.Snapshot().CurrentLimit; cur <= lim.Config().MinLimit {
			t.Fatalf("Gradient2 hit MinLimit (%d) at sample %d of steady step shift", cur, i)
		}
	}

	// Phase 3: Sudden severe congestion spike (15ms -> 150ms, 10x jump; and 1ms -> 50ms on fresh limiter) sheds rapidly!
	spikeLim := NewAdaptiveConcurrencyLimiter(AdaptiveConcurrencyConfig{
		Algorithm:    AlgorithmGradient2,
		InitialLimit: 64,
		MinLimit:     4,
		MaxLimit:     256,
		Smoothing:    0.2,
	})
	for i := 0; i < 20; i++ {
		spikeLim.RecordSample(1*time.Millisecond, false)
	}
	preSpike := spikeLim.Snapshot().CurrentLimit
	for i := 0; i < 12; i++ {
		spikeLim.RecordSample(50*time.Millisecond, false)
	}
	postSpike := spikeLim.Snapshot()
	if postSpike.CurrentLimit > preSpike/4 || postSpike.CurrentLimit > 16 {
		t.Fatalf("expected rapid shedding on sudden 50ms spike: preSpike=%d postSpike=%d",
			preSpike, postSpike.CurrentLimit)
	}
	t.Logf("Gradient2 sudden 50ms spike: preSpike=%d -> postSpike=%d (gradient=%.2f)",
		preSpike, postSpike.CurrentLimit, postSpike.Gradient)
}

func TestAdaptiveConcurrencyBoundedWaitQueueAndConcurrencyRace(t *testing.T) {
	lim := NewAdaptiveConcurrencyLimiter(AdaptiveConcurrencyConfig{
		Algorithm:    AlgorithmVegas,
		InitialLimit: 4,
		MinLimit:     2,
		MaxLimit:     16,
		MaxWaitQueue: 4,
		QueueTimeout: 40 * time.Millisecond,
	})

	ctx := context.Background()
	held := make([]func(time.Duration, bool), 0, 4)
	for i := 0; i < 4; i++ {
		rel, err := lim.Acquire(ctx)
		if err != nil {
			t.Fatalf("Acquire #%d failed: %v", i, err)
		}
		held = append(held, rel)
	}

	// Release one slot after 10ms so a queued caller succeeds within QueueTimeout=40ms.
	go func() {
		time.Sleep(10 * time.Millisecond)
		held[0](1*time.Millisecond, false)
	}()
	queuedRel, err := lim.Acquire(ctx)
	if err != nil {
		t.Fatalf("expected queued Acquire to succeed when slot freed within QueueTimeout, got %v", err)
	}
	defer queuedRel(1*time.Millisecond, false)
	defer func() {
		for _, r := range held[1:] {
			r(1*time.Millisecond, false)
		}
	}()

	// Stress race detector with 32 concurrent workers hammering Acquire/release.
	raceLim := NewAdaptiveConcurrencyLimiter(AdaptiveConcurrencyConfig{
		Algorithm:    AlgorithmGradient2,
		InitialLimit: 8,
		MinLimit:     2,
		MaxLimit:     24,
		MaxWaitQueue: 8,
		QueueTimeout: 15 * time.Millisecond,
	})
	var wg sync.WaitGroup
	for g := 0; g < 32; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for j := 0; j < 40; j++ {
				rel, acqErr := raceLim.Acquire(ctx)
				if acqErr != nil {
					if !errors.Is(acqErr, ErrAdaptiveConcurrencyOverloaded) {
						t.Errorf("unexpected Acquire error: %v", acqErr)
					}
					continue
				}
				time.Sleep(100 * time.Microsecond)
				rel(time.Duration(1+j%5)*time.Millisecond, (id+j)%17 == 0)
			}
		}(g)
	}
	wg.Wait()

	finalSnap := raceLim.Snapshot()
	if finalSnap.InFlight != 0 || finalSnap.Queued != 0 {
		t.Fatalf("expected InFlight=0 and Queued=0 after concurrent stress, got %+v", finalSnap)
	}
}

func TestAdaptiveConcurrencyWrapHTTPOverloadAnd4xxFastRejectImmunity(t *testing.T) {
	lim := NewAdaptiveConcurrencyLimiter(AdaptiveConcurrencyConfig{
		Algorithm:    AlgorithmVegas,
		InitialLimit: 2,
		MinLimit:     2,
		MaxLimit:     16,
		MaxWaitQueue: 0, // immediate fail-fast 429 shedding
	})

	blockCh := make(chan struct{})
	var entered atomic.Int32

	mux := http.NewServeMux()
	mux.HandleFunc("/ok", func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(5 * time.Millisecond)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})
	mux.HandleFunc("/bad", func(w http.ResponseWriter, _ *http.Request) {
		// Fast 400 Bad Request (~microseconds): must NOT corrupt MinRTTNanos!
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte("bad_request"))
	})
	mux.HandleFunc("/err503", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	})
	mux.HandleFunc("/hold", func(w http.ResponseWriter, _ *http.Request) {
		entered.Add(1)
		<-blockCh
		w.WriteHeader(http.StatusOK)
	})

	wrapped := lim.WrapHTTP(mux)

	// 1. Seed valid 200 OK baseline (~5ms+).
	for i := 0; i < 3; i++ {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/ok", nil)
		wrapped.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200 OK, got %d", rec.Code)
		}
	}
	baselineMinRTT := lim.Snapshot().MinRTTNanos
	if baselineMinRTT < int64(3*time.Millisecond) {
		t.Fatalf("expected baseline MinRTTNanos >= 3ms, got %dns", baselineMinRTT)
	}

	// 2. Fire 50 fast-reject 400 Bad Request calls (~microseconds each) and verify MinRTTNanos
	// is NOT corrupted downward and all slots are cleanly released!
	for i := 0; i < 50; i++ {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/bad", nil)
		wrapped.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 Bad Request, got %d", rec.Code)
		}
	}
	after400Snap := lim.Snapshot()
	if after400Snap.MinRTTNanos != baselineMinRTT {
		t.Fatalf("fast 400 Bad Request responses corrupted MinRTTNanos: before=%dns after=%dns",
			baselineMinRTT, after400Snap.MinRTTNanos)
	}
	if after400Snap.InFlight != 0 {
		t.Fatalf("expected InFlight=0 after 400 responses, got %d", after400Snap.InFlight)
	}

	// 3. Verify 503 downstream error increments DroppedOverloadEvents.
	{
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/err503", nil)
		wrapped.ServeHTTP(rec, req)
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("expected 503, got %d", rec.Code)
		}
		if lim.Snapshot().DroppedOverloadEvents == 0 {
			t.Fatalf("expected 503 response to increment DroppedOverloadEvents")
		}
	}

	// 4. Saturate CurrentLimit and verify WrapHTTP sheds excess requests with 429 + Retry-After: 1.
	curLim := lim.Snapshot().CurrentLimit
	var holdWG sync.WaitGroup
	for i := 0; i < curLim; i++ {
		holdWG.Add(1)
		go func() {
			defer holdWG.Done()
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, "/hold", nil)
			wrapped.ServeHTTP(rec, req)
		}()
	}
	deadline := time.Now().Add(2 * time.Second)
	for int(entered.Load()) < curLim && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if int(entered.Load()) != curLim {
		close(blockCh)
		holdWG.Wait()
		t.Fatalf("expected %d in-flight /hold requests, got %d", curLim, entered.Load())
	}

	shedRec := httptest.NewRecorder()
	shedReq := httptest.NewRequest(http.MethodGet, "/ok", nil)
	wrapped.ServeHTTP(shedRec, shedReq)
	close(blockCh)
	holdWG.Wait()

	if shedRec.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 Too Many Requests when overloaded, got %d", shedRec.Code)
	}
	if gotRetry := shedRec.Header().Get("Retry-After"); gotRetry != "1" {
		t.Fatalf("expected Retry-After: 1 header on 429 response, got %q", gotRetry)
	}
	if lim.Snapshot().Rejected == 0 {
		t.Fatalf("expected Rejected > 0 after 429 load shedding")
	}
}

func TestSubprocessCgroupV2SyntheticHierarchyLifecycle(t *testing.T) {
	mountRoot := t.TempDir()
	if err := os.WriteFile(filepath.Join(mountRoot, "cgroup.controllers"), []byte("cpu memory pids\n"), 0o644); err != nil {
		t.Fatalf("WriteFile(cgroup.controllers): %v", err)
	}

	const (
		expectedMemMax  int64 = 64 << 20 // 64 MiB
		expectedQuota   int64 = 50000
		expectedPeriod  int64 = 100000
		expectedPidsMax int64 = 64
		simulatedPeak   int64 = 18874368 // 18 MiB
	)

	cfg := newIsolatedSubprocessTestConfig(SubprocessResourceProfile{
		IsolateProcessGroup: true,
		IsolateTempDir:      true,
		TempBaseDir:         t.TempDir(),
		CgroupV2: &SubprocessCgroupV2Config{
			MountRoot:         mountRoot,
			SlicePath:         "rawgo.slice/workers",
			MemoryMaxBytes:    expectedMemMax,
			MemorySwapMaxZero: true,
			CPUQuotaMicros:    expectedQuota,
			CPUPeriodMicros:   expectedPeriod,
			PidsMax:           expectedPidsMax,
			StrictEnforce:     true,
		},
	})
	cfg.MaxWorkers = 1
	cfg.PrewarmWorkers = 1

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

	pidRaw, err := pool.Execute(ctx, "pid", nil)
	if err != nil {
		t.Fatalf("Execute(pid): %v", err)
	}
	workerPID := strings.TrimSpace(string(pidRaw))
	if pidNum, pErr := strconv.Atoi(workerPID); pErr != nil || pidNum <= 1 {
		t.Fatalf("invalid worker PID %q: %v", workerPID, pErr)
	}

	snap := pool.Snapshot()
	if !snap.ResourceTelemetry.CgroupApplied {
		t.Fatalf("expected CgroupApplied=true with synthetic cgroup.controllers, got %+v", snap.ResourceTelemetry)
	}
	leafDir := snap.ResourceTelemetry.CgroupLeafDir
	expectedPrefix := filepath.Join(mountRoot, "rawgo.slice", "workers", "worker-1-")
	if !strings.HasPrefix(leafDir, expectedPrefix) || !strings.HasSuffix(leafDir, "-"+workerPID) {
		t.Fatalf("unexpected CgroupLeafDir=%q (expected prefix %q and suffix -%s)", leafDir, expectedPrefix, workerPID)
	}

	workerStats := pool.WorkerResourceStats()
	if len(workerStats) != 1 || !workerStats[0].CgroupApplied || workerStats[0].CgroupLeafDir != leafDir {
		t.Fatalf("expected live WorkerResourceStats to report CgroupApplied=true and leafDir=%q, got %+v", leafDir, workerStats)
	}

	assertControlFile := func(name, want string) {
		t.Helper()
		b, rErr := os.ReadFile(filepath.Join(leafDir, name))
		if rErr != nil {
			t.Fatalf("ReadFile(%s): %v", name, rErr)
		}
		if got := strings.TrimSpace(string(b)); got != want {
			t.Fatalf("cgroup %s mismatch: got %q, want %q", name, got, want)
		}
	}
	assertControlFile("memory.max", strconv.FormatInt(expectedMemMax, 10))
	assertControlFile("memory.swap.max", "0")
	assertControlFile("cpu.max", "50000 100000")
	assertControlFile("pids.max", strconv.FormatInt(expectedPidsMax, 10))
	assertControlFile("cgroup.procs", workerPID)

	// Populate synthetic memory.peak prior to Close() to verify peak telemetry extraction before removal.
	if err := os.WriteFile(filepath.Join(leafDir, "memory.peak"), []byte(strconv.FormatInt(simulatedPeak, 10)+"\n"), 0o644); err != nil {
		t.Fatalf("WriteFile(memory.peak): %v", err)
	}

	if err := pool.Close(); err != nil {
		t.Fatalf("pool.Close: %v", err)
	}

	if _, sErr := os.Stat(leafDir); !errors.Is(sErr, os.ErrNotExist) {
		t.Fatalf("expected cgroup leaf directory %q to be removed on Close(), stat err=%v", leafDir, sErr)
	}

	postCloseSnap := pool.Snapshot()
	if postCloseSnap.ResourceTelemetry.CgroupMemoryPeakBytes != simulatedPeak {
		t.Fatalf("expected CgroupMemoryPeakBytes=%d, got %d",
			simulatedPeak, postCloseSnap.ResourceTelemetry.CgroupMemoryPeakBytes)
	}
	reaped, ok := pool.LastReapedWorkerStats()
	if !ok || !reaped.CgroupApplied || reaped.CgroupMemoryPeakBytes != simulatedPeak {
		t.Fatalf("expected LastReapedWorkerStats with peak=%d, got ok=%v stats=%+v", simulatedPeak, ok, reaped)
	}
}

func TestSubprocessCgroupV2StrictEnforceUnavailable(t *testing.T) {
	missingRoot := filepath.Join(t.TempDir(), "no-cgroup2-here")

	cfg := newIsolatedSubprocessTestConfig(SubprocessResourceProfile{
		CgroupV2: &SubprocessCgroupV2Config{
			MountRoot:      missingRoot,
			SlicePath:      "rawgo.slice/workers",
			MemoryMaxBytes: 32 << 20,
			StrictEnforce:  true,
		},
	})
	pool, err := NewSubprocessExecutionPool(cfg)
	if err != nil {
		t.Fatalf("NewSubprocessExecutionPool: %v", err)
	}
	defer pool.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	startErr := pool.Start(ctx)
	if !errors.Is(startErr, ErrCgroupV2Unavailable) {
		t.Fatalf("expected Start() with StrictEnforce=true and missing cgroup.controllers to fail with ErrCgroupV2Unavailable, got %v", startErr)
	}
	if pool.LiveWorkers() != 0 {
		t.Fatalf("expected 0 live workers after fail-closed Start, got %d", pool.LiveWorkers())
	}
}

func TestSubprocessCgroupV2GracefulDegradationWithPortableIsolation(t *testing.T) {
	missingRoot := filepath.Join(t.TempDir(), "missing-cgroup2-mount")
	tempBase := filepath.Join(t.TempDir(), "portable-scratch")

	cfg := newIsolatedSubprocessTestConfig(SubprocessResourceProfile{
		IsolateProcessGroup: true,
		IsolateTempDir:      true,
		TempBaseDir:         tempBase,
		MaxCPUTimeSeconds:   30,
		MaxFileSizeBytes:    8192,
		MaxOpenFiles:        128,
		CgroupV2: &SubprocessCgroupV2Config{
			MountRoot:         missingRoot,
			SlicePath:         "rawgo.slice/workers",
			MemoryMaxBytes:    64 << 20,
			MemorySwapMaxZero: true,
			CPUQuotaMicros:    50000,
			PidsMax:           32,
			StrictEnforce:     false,
		},
	})
	cfg.MaxWorkers = 1
	cfg.PrewarmWorkers = 1

	pool, err := NewSubprocessExecutionPool(cfg)
	if err != nil {
		t.Fatalf("NewSubprocessExecutionPool: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if err := pool.Start(ctx); err != nil {
		t.Fatalf("expected graceful degradation on Start() when StrictEnforce=false, got %v", err)
	}
	defer pool.Close()

	snap := pool.Snapshot()
	if snap.ResourceTelemetry.CgroupApplied {
		t.Fatalf("expected CgroupApplied=false when cgroup.controllers is missing, got true")
	}

	// Verify portable TMPDIR isolation is active.
	tmpOut, err := pool.Execute(ctx, "use_tempdir", nil)
	if err != nil {
		t.Fatalf("Execute(use_tempdir): %v", err)
	}
	if !strings.HasPrefix(string(tmpOut), tempBase) {
		t.Fatalf("expected isolated worker TMPDIR under %q, got %q", tempBase, string(tmpOut))
	}

	// Verify portable OS RLimits are active on Unix.
	if subprocessRLimitSupported() {
		rawRep, rErr := pool.Execute(ctx, "rlimit_report", nil)
		if rErr != nil {
			t.Fatalf("Execute(rlimit_report): %v", rErr)
		}
		var rep SubprocessRLimitReport
		if err := json.Unmarshal(rawRep, &rep); err != nil {
			t.Fatalf("Unmarshal(SubprocessRLimitReport): %v", err)
		}
		if len(rep.AppliedRLimits) == 0 {
			t.Fatalf("expected portable RLimits to still apply when CgroupApplied=false, got %+v", rep)
		}
	}

	if err := pool.Close(); err != nil {
		t.Fatalf("pool.Close: %v", err)
	}
	if pool.Snapshot().ResourceTelemetry.CleanedTempDirsTotal == 0 {
		t.Fatalf("expected CleanedTempDirsTotal > 0 after Close()")
	}
}

func TestSubprocessCgroupV2EventsThrottleProbeAndCgroupKill(t *testing.T) {
	mountRoot := t.TempDir()
	if err := os.WriteFile(filepath.Join(mountRoot, "cgroup.controllers"), []byte("cpu memory pids\n"), 0o644); err != nil {
		t.Fatalf("WriteFile(cgroup.controllers): %v", err)
	}
	if err := os.WriteFile(filepath.Join(mountRoot, "cgroup.subtree_control"), []byte(""), 0o644); err != nil {
		t.Fatalf("WriteFile(cgroup.subtree_control): %v", err)
	}
	if err := os.WriteFile(filepath.Join(mountRoot, "cgroup.kill"), []byte("0"), 0o644); err != nil {
		t.Fatalf("WriteFile(cgroup.kill): %v", err)
	}
	if err := os.WriteFile(filepath.Join(mountRoot, "cgroup.procs"), []byte(""), 0o644); err != nil {
		t.Fatalf("WriteFile(cgroup.procs): %v", err)
	}

	probe := ProbeLinuxCgroupV2Hierarchy(mountRoot)
	if !probe.Available || !probe.DelegatedWritable || !probe.CgroupKillSupported || len(probe.Controllers) != 3 {
		t.Fatalf("unexpected ProbeLinuxCgroupV2Hierarchy result: %+v", probe)
	}

	// Pre-create slice subtree_control so top-down delegation writes +memory +cpu +pids before leaf creation.
	sliceDir := filepath.Join(mountRoot, "rawgo.slice")
	if err := os.MkdirAll(sliceDir, 0o755); err != nil {
		t.Fatalf("MkdirAll(sliceDir): %v", err)
	}
	if err := os.WriteFile(filepath.Join(sliceDir, "cgroup.subtree_control"), []byte(""), 0o644); err != nil {
		t.Fatalf("WriteFile(slice subtree_control): %v", err)
	}

	cfg := newIsolatedSubprocessTestConfig(SubprocessResourceProfile{
		IsolateProcessGroup: true,
		IsolateTempDir:      true,
		CgroupV2: &SubprocessCgroupV2Config{
			MountRoot:         mountRoot,
			SlicePath:         "rawgo.slice/workers",
			MemoryHighBytes:   48 << 20,
			MemoryMaxBytes:    64 << 20,
			MemorySwapMaxZero: true,
			CPUQuotaMicros:    40000,
			CPUPeriodMicros:   100000,
			PidsMax:           24,
			StrictEnforce:     true,
		},
	})
	cfg.MaxWorkers = 1
	cfg.PrewarmWorkers = 1
	cfg.TaskTimeout = 80 * time.Millisecond
	cfg.GracePeriod = 20 * time.Millisecond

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

	// Verify parent slice received "+memory +cpu +pids" delegation.
	gotSubtree, err := os.ReadFile(filepath.Join(sliceDir, "cgroup.subtree_control"))
	if err != nil || string(gotSubtree) != "+memory +cpu +pids" {
		t.Fatalf("expected parent slice cgroup.subtree_control='+memory +cpu +pids', got %q (err=%v)", string(gotSubtree), err)
	}

	leafDir := pool.Snapshot().ResourceTelemetry.CgroupLeafDir
	gotMemHigh, err := os.ReadFile(filepath.Join(leafDir, "memory.high"))
	if err != nil || strings.TrimSpace(string(gotMemHigh)) != strconv.FormatInt(48<<20, 10) {
		t.Fatalf("expected memory.high=%d, got %q (err=%v)", 48<<20, string(gotMemHigh), err)
	}

	// Seed synthetic kernel pressure/OOM/CPU throttle files and cgroup.kill in the live worker leaf.
	_ = os.WriteFile(filepath.Join(leafDir, "memory.peak"), []byte("50331648\n"), 0o644)
	_ = os.WriteFile(filepath.Join(leafDir, "memory.events"), []byte("low 0\nhigh 5\nmax 2\noom 1\noom_kill 1\n"), 0o644)
	_ = os.WriteFile(filepath.Join(leafDir, "cpu.stat"), []byte("usage_usec 184200\nuser_usec 120000\nsystem_usec 64200\nnr_periods 40\nnr_throttled 7\nthrottled_usec 95000\n"), 0o644)
	_ = os.WriteFile(filepath.Join(leafDir, "pids.events"), []byte("max 3\n"), 0o644)
	_ = os.WriteFile(filepath.Join(leafDir, "cgroup.kill"), []byte("0"), 0o644)

	liveStats := pool.WorkerResourceStats()
	if len(liveStats) != 1 || liveStats[0].CgroupOOMKillEvents != 1 || liveStats[0].CgroupCPUThrottledPeriods != 7 || liveStats[0].CgroupPidsMaxEvents != 3 {
		t.Fatalf("unexpected live WorkerResourceStats: %+v", liveStats)
	}

	// Trigger a non-cooperative worker spin timeout so killAndReapProcessGroupWorker invokes cgroup.kill + SIGKILL.
	tCtx, tCancel := context.WithTimeout(ctx, 60*time.Millisecond)
	_, execErr := pool.Execute(tCtx, "tempdir_and_spin", nil)
	tCancel()
	if execErr == nil {
		t.Fatalf("expected timeout error from tempdir_and_spin")
	}

	postSnap := pool.Snapshot()
	rt := postSnap.ResourceTelemetry
	if rt.CgroupOOMKillsTotal != 1 || rt.CgroupMemoryHighEventsTotal != 5 || rt.CgroupMemoryMaxEventsTotal != 2 ||
		rt.CgroupCPUUsageMicrosTotal != 184200 || rt.CgroupCPUThrottledPeriodsTotal != 7 ||
		rt.CgroupCPUThrottledMicrosTotal != 95000 || rt.CgroupPidsMaxEventsTotal != 3 || rt.CgroupKillsTotal != 1 {
		t.Fatalf("unexpected cumulative cgroup v2 ResourceTelemetry: %+v", rt)
	}
	reaped, ok := pool.LastReapedWorkerStats()
	if !ok || !reaped.CgroupKillUsed || reaped.CgroupOOMKillEvents != 1 || reaped.CgroupCPUThrottledMicros != 95000 {
		t.Fatalf("unexpected LastReapedWorkerStats: ok=%v stats=%+v", ok, reaped)
	}
}

func BenchmarkProbeAndParseCgroupV2Telemetry(b *testing.B) {
	leafDir := b.TempDir()
	_ = os.WriteFile(filepath.Join(leafDir, "memory.peak"), []byte("33554432\n"), 0o644)
	_ = os.WriteFile(filepath.Join(leafDir, "memory.events"), []byte("low 0\nhigh 4\nmax 1\noom 0\noom_kill 0\n"), 0o644)
	_ = os.WriteFile(filepath.Join(leafDir, "cpu.stat"), []byte("usage_usec 94000\nnr_throttled 2\nthrottled_usec 12000\n"), 0o644)
	_ = os.WriteFile(filepath.Join(leafDir, "pids.events"), []byte("max 0\n"), 0o644)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		m := readCgroupLeafMetrics(leafDir)
		if m.MemoryPeakBytes != 33554432 || m.CPUThrottledPeriods != 2 {
			b.Fatalf("unexpected metrics: %+v", m)
		}
	}
}

func BenchmarkAdaptiveConcurrencyVegasAcquireRelease(b *testing.B) {
	lim := NewAdaptiveConcurrencyLimiter(AdaptiveConcurrencyConfig{
		Algorithm:    AlgorithmVegas,
		InitialLimit: 256,
		MinLimit:     16,
		MaxLimit:     1024,
	})
	ctx := context.Background()

	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			rel, err := lim.Acquire(ctx)
			if err == nil {
				rel(1*time.Millisecond, false)
			}
		}
	})
}

func BenchmarkAdaptiveConcurrencyGradient2AcquireRelease(b *testing.B) {
	lim := NewAdaptiveConcurrencyLimiter(AdaptiveConcurrencyConfig{
		Algorithm:    AlgorithmGradient2,
		InitialLimit: 256,
		MinLimit:     16,
		MaxLimit:     1024,
	})
	ctx := context.Background()

	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			rel, err := lim.Acquire(ctx)
			if err == nil {
				rel(1*time.Millisecond, false)
			}
		}
	})
}
