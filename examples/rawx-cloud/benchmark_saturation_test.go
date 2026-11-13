package rawxcloud_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/examples/rawx-cloud/platform"
	"github.com/ericsonweah/rawgo/primitives/queue"
)

type latencySummary struct {
	Count int     `json:"count"`
	P50MS float64 `json:"p50_ms"`
	P95MS float64 `json:"p95_ms"`
	P99MS float64 `json:"p99_ms"`
	MaxMS float64 `json:"max_ms"`
}

func summarizeDurations(samples []time.Duration) latencySummary {
	if len(samples) == 0 {
		return latencySummary{}
	}
	cp := append([]time.Duration(nil), samples...)
	slices.Sort(cp)
	pct := func(q float64) float64 {
		idx := int(float64(len(cp)-1) * q)
		if idx < 0 {
			idx = 0
		}
		if idx >= len(cp) {
			idx = len(cp) - 1
		}
		return float64(cp[idx].Microseconds()) / 1000.0
	}
	return latencySummary{
		Count: len(cp),
		P50MS: pct(0.50),
		P95MS: pct(0.95),
		P99MS: pct(0.99),
		MaxMS: float64(cp[len(cp)-1].Microseconds()) / 1000.0,
	}
}

func countOpenFDs() int {
	for _, dir := range []string{"/dev/fd", "/proc/self/fd"} {
		if entries, err := os.ReadDir(dir); err == nil {
			return len(entries)
		}
	}
	return -1
}

func cpuMillisSelf() float64 {
	var ru syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_SELF, &ru); err != nil {
		return 0
	}
	userMS := float64(ru.Utime.Sec)*1000.0 + float64(ru.Utime.Usec)/1000.0
	sysMS := float64(ru.Stime.Sec)*1000.0 + float64(ru.Stime.Usec)/1000.0
	return userMS + sysMS
}

func TestBenchmark_RepresentativeConcurrency_Saturation_RolloutRecovery_AndLeakAudit(t *testing.T) {
	ctx := context.Background()
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatalf("Getwd: %v", err)
	}

	runtime.GC()
	time.Sleep(30 * time.Millisecond)
	baseGoroutines := runtime.NumGoroutine()
	baseFDs := countOpenFDs()
	var memBefore runtime.MemStats
	runtime.ReadMemStats(&memBefore)
	cpuBeforeMS := cpuMillisSelf()

	// -------------------------------------------------------------------------
	// 1. Durable Control-Plane Queue: Representative Concurrency vs Saturation
	// -------------------------------------------------------------------------
	repQueueDir := filepath.Join(t.TempDir(), "queue-rep")
	repQ, err := queue.New(queue.Options{
		StoragePath:            filepath.Join(repQueueDir, "jobs.json"),
		MaxPending:             256,
		MaxPendingPerTenant:    128,
		MaxInFlight:            8,
		MaxConcurrentPerTenant: 4,
		PollInterval:           5 * time.Millisecond,
		LeaseDuration:          5 * time.Second,
	})
	if err != nil {
		t.Fatalf("queue.New repQ: %v", err)
	}
	repQ.Register("op.reconcile_unit", func(ctx context.Context, job queue.Job) error {
		_ = repQ.UpdateProgress(ctx, job.ID, 50, "applying host configuration")
		time.Sleep(4 * time.Millisecond)
		_ = repQ.UpdateProgress(ctx, job.ID, 100, "completed")
		return nil
	})
	repQ.StartWorkers(ctx, 4)

	const repJobs = 80
	const repCallers = 16
	jobIDs := make([]string, repJobs)
	var jobMu sync.Mutex
	repStart := time.Now()
	var repWG sync.WaitGroup
	for c := 0; c < repCallers; c++ {
		repWG.Add(1)
		go func(caller int) {
			defer repWG.Done()
			tenant := "tenant-alpha"
			if caller%2 == 1 {
				tenant = "tenant-beta"
			}
			for j := 0; j < repJobs/repCallers; j++ {
				idx := caller*(repJobs/repCallers) + j
				jb, eerr := repQ.Enqueue(ctx, queue.Job{
					Type:      "op.reconcile_unit",
					TenantID:  tenant,
					CreatedBy: fmt.Sprintf("caller-%d", caller),
					Payload:   map[string]string{"seq": fmt.Sprintf("%d", idx)},
				})
				if eerr != nil {
					t.Errorf("unexpected enqueue failure at representative load: %v", eerr)
					return
				}
				jobMu.Lock()
				jobIDs[idx] = jb.ID
				jobMu.Unlock()
			}
		}(c)
	}
	repWG.Wait()

	var queueLags []time.Duration
	var opLatencies []time.Duration
	for _, id := range jobIDs {
		jb := waitCloudJob(t, repQ, id, queue.StatusCompleted)
		if len(jb.AttemptHistory) > 0 && !jb.AttemptHistory[0].StartedAt.IsZero() && !jb.CreatedAt.IsZero() {
			lag := jb.AttemptHistory[0].StartedAt.Sub(jb.CreatedAt)
			if lag < 0 {
				lag = 0
			}
			queueLags = append(queueLags, lag)
		}
		if !jb.CompletedAt.IsZero() && !jb.CreatedAt.IsZero() {
			lat := jb.CompletedAt.Sub(jb.CreatedAt)
			if lat < 0 {
				lat = 0
			}
			opLatencies = append(opLatencies, lat)
		}
	}
	repQueueElapsed := time.Since(repStart)
	repQueueThroughput := float64(repJobs) / repQueueElapsed.Seconds()
	_ = repQ.Shutdown(ctx)

	// Saturation queue test: 24 concurrent submissions against bounded MaxPending=6, MaxPendingPerTenant=4
	// while a single deploy worker executes realistic 500ms host operations
	satQueueDir := filepath.Join(t.TempDir(), "queue-sat")
	satQ, err := queue.New(queue.Options{
		StoragePath:            filepath.Join(satQueueDir, "jobs.json"),
		MaxPending:             6,
		MaxPendingPerTenant:    4,
		AdmissionPolicy:        queue.AdmissionReject,
		MaxInFlight:            1,
		MaxConcurrentPerTenant: 1,
		PollInterval:           5 * time.Millisecond,
		LeaseDuration:          5 * time.Second,
	})
	if err != nil {
		t.Fatalf("queue.New satQ: %v", err)
	}
	satQ.Register("op.saturated_unit", func(_ context.Context, _ queue.Job) error {
		time.Sleep(500 * time.Millisecond)
		return nil
	})
	satQ.StartWorkers(ctx, 1)

	var satAccepted, satQuotaRejected, satFullRejected atomic.Int64
	var satAcceptedIDs []string
	var satMu sync.Mutex
	var satWG sync.WaitGroup
	for i := 0; i < 24; i++ {
		satWG.Add(1)
		go func(i int) {
			defer satWG.Done()
			tenant := "tenant-alpha"
			if i%4 == 0 {
				tenant = "tenant-beta" // Alpha sends 3x noisy load; Beta sends 1x
			}
			jb, serr := satQ.Enqueue(ctx, queue.Job{
				Type:      "op.saturated_unit",
				TenantID:  tenant,
				CreatedBy: "sat-bench",
				Payload:   map[string]string{"i": fmt.Sprintf("%d", i)},
			})
			switch {
			case serr == nil:
				satAccepted.Add(1)
				satMu.Lock()
				satAcceptedIDs = append(satAcceptedIDs, jb.ID)
				satMu.Unlock()
			case errors.Is(serr, queue.ErrTenantQuotaExceeded):
				satQuotaRejected.Add(1)
			case errors.Is(serr, queue.ErrQueueCapacityExceeded):
				satFullRejected.Add(1)
			default:
				t.Errorf("unexpected saturation error: %v", serr)
			}
		}(i)
	}
	satWG.Wait()
	for _, id := range satAcceptedIDs {
		waitCloudJob(t, satQ, id, queue.StatusCompleted)
	}
	_ = satQ.Shutdown(ctx)

	if satQuotaRejected.Load()+satFullRejected.Load() == 0 {
		t.Fatalf("expected bounded queue admission rejections under 128-caller saturation")
	}

	// -------------------------------------------------------------------------
	// 2. Managed Cloud Data Plane + Rollout/Recovery Under Load & Saturation
	// -------------------------------------------------------------------------
	binPath := filepath.Join(t.TempDir(), "cloud-bench-workload")
	workloadBin, err := platform.CompileCloudWorkload(ctx, cwd, binPath)
	if err != nil {
		t.Fatalf("CompileCloudWorkload: %v", err)
	}

	cldDir := filepath.Join(t.TempDir(), "cloud-bench-state")
	cld, err := platform.Open(ctx, platform.Options{
		DataDir:         cldDir,
		RateLimitPerSec: 350,
		RateLimitBurst:  16,
	})
	if err != nil {
		t.Fatalf("platform.Open: %v", err)
	}
	defer func() { _ = cld.Shutdown(context.Background()) }()
	_ = cld.RegisterTenant(ctx, "tenant-alpha", "alice", "alpha.bench.local", platform.DefaultTenantQuotas())
	_ = cld.RegisterTenant(ctx, "tenant-beta", "bob", "beta.bench.local", platform.DefaultTenantQuotas())
	_, _ = cld.StartWorkers(ctx, 2)

	jA, err := cld.DeployWorkload(ctx, platform.ProvisionRequest{
		CallerTenantID: "tenant-alpha", CallerActorID: "alice", TargetTenantID: "tenant-alpha",
		AppID: "alpha-svc", ReleaseID: "v1", Domain: "alpha.bench.local",
		TrustTier: platform.TrustTierVerified, WorkloadBinBytes: workloadBin,
	})
	if err != nil {
		t.Fatalf("DeployWorkload alpha v1: %v", err)
	}
	jB, err := cld.DeployWorkload(ctx, platform.ProvisionRequest{
		CallerTenantID: "tenant-beta", CallerActorID: "bob", TargetTenantID: "tenant-beta",
		AppID: "beta-svc", ReleaseID: "v1", Domain: "beta.bench.local",
		TrustTier: platform.TrustTierVerified, WorkloadBinBytes: workloadBin,
	})
	if err != nil {
		t.Fatalf("DeployWorkload beta v1: %v", err)
	}
	waitCloudJob(t, cld.App.Queue, jA.ID, queue.StatusCompleted)
	waitCloudJob(t, cld.App.Queue, jB.ID, queue.StatusCompleted)

	httpTransport := &http.Transport{
		MaxIdleConns:        128,
		MaxIdleConnsPerHost: 128,
		IdleConnTimeout:     30 * time.Second,
	}
	httpCli := &http.Client{Transport: httpTransport, Timeout: 15 * time.Second}

	// Representative HTTP Concurrency: 16 concurrent callers, 96 total requests across both tenants
	const repHTTPReqs = 96
	const repHTTPCallers = 16
	var repHTTPLat []time.Duration
	var repHTTPMu sync.Mutex
	repHTTPStart := time.Now()
	var repHTTPWG sync.WaitGroup
	for c := 0; c < repHTTPCallers; c++ {
		repHTTPWG.Add(1)
		go func(caller int) {
			defer repHTTPWG.Done()
			host := "alpha.bench.local"
			if caller%2 == 1 {
				host = "beta.bench.local"
			}
			for r := 0; r < repHTTPReqs/repHTTPCallers; r++ {
				t0 := time.Now()
				req, _ := http.NewRequest(http.MethodGet, "http://"+cld.EdgeAddr+"/healthz", nil)
				req.Host = host
				resp, herr := httpCli.Do(req)
				if herr == nil {
					_, _ = io.Copy(io.Discard, resp.Body)
					_ = resp.Body.Close()
					if resp.StatusCode == http.StatusOK {
						repHTTPMu.Lock()
						repHTTPLat = append(repHTTPLat, time.Since(t0))
						repHTTPMu.Unlock()
					}
				}
				time.Sleep(4 * time.Millisecond) // Paced within rate-limit budget
			}
		}(c)
	}
	repHTTPWG.Wait()
	repHTTPElapsed := time.Since(repHTTPStart)
	repHTTPThroughput := float64(len(repHTTPLat)) / repHTTPElapsed.Seconds()

	// Allow per-tenant token buckets (350 rps, burst 16) to refill cleanly after warmup before saturation test
	time.Sleep(60 * time.Millisecond)

	// Saturation HTTP Load: 96 concurrent callers flooding tenant-alpha while tenant-beta runs normal traffic
	var satAlphaOK, satAlpha429, satBetaOK, satBeta429 atomic.Int64
	var satBetaLat []time.Duration
	var satBetaMu sync.Mutex
	satHTTPStart := time.Now()
	var satHTTPWG sync.WaitGroup
	for c := 0; c < 96; c++ {
		satHTTPWG.Add(1)
		go func(caller int) {
			defer satHTTPWG.Done()
			isBeta := caller%16 == 0 // 6 Beta callers vs 90 noisy Alpha callers!
			host := "alpha.bench.local"
			if isBeta {
				host = "beta.bench.local"
			}
			for r := 0; r < 6; r++ {
				t0 := time.Now()
				req, _ := http.NewRequest(http.MethodGet, "http://"+cld.EdgeAddr+"/healthz", nil)
				req.Host = host
				resp, herr := httpCli.Do(req)
				if herr == nil {
					_, _ = io.Copy(io.Discard, resp.Body)
					_ = resp.Body.Close()
					if isBeta {
						if resp.StatusCode == http.StatusOK {
							satBetaOK.Add(1)
							satBetaMu.Lock()
							satBetaLat = append(satBetaLat, time.Since(t0))
							satBetaMu.Unlock()
						} else if resp.StatusCode == http.StatusTooManyRequests {
							satBeta429.Add(1)
						}
						time.Sleep(22 * time.Millisecond) // 6 callers * ~45 rps = ~270 rps steady-state (< 350 rps quota)
					} else {
						if resp.StatusCode == http.StatusOK {
							satAlphaOK.Add(1)
						} else if resp.StatusCode == http.StatusTooManyRequests {
							satAlpha429.Add(1)
						}
					}
				}
			}
		}(c)
	}
	satHTTPWG.Wait()
	satHTTPElapsed := time.Since(satHTTPStart)

	if satAlpha429.Load() == 0 {
		t.Fatalf("expected noisy 90-caller flood on tenant-alpha to hit per-tenant 429 rate limits")
	}
	if satBeta429.Load() != 0 || satBetaOK.Load() == 0 {
		t.Fatalf("expected isolated tenant-beta to suffer zero 429s during alpha flood, got ok=%d 429=%d", satBetaOK.Load(), satBeta429.Load())
	}

	// Measure live v1 -> v2 rollout time + Backup/Restore recovery time
	postTenantKV(t, cld.EdgeAddr, "beta.bench.local", "bench-key", "persisted-v1")
	rolloutStart := time.Now()
	jB2, err := cld.DeployWorkload(ctx, platform.ProvisionRequest{
		CallerTenantID: "tenant-beta", CallerActorID: "bob", TargetTenantID: "tenant-beta",
		AppID: "beta-svc", ReleaseID: "v2", Domain: "beta.bench.local",
		TrustTier: platform.TrustTierVerified, WorkloadBinBytes: workloadBin,
	})
	if err != nil {
		t.Fatalf("DeployWorkload beta v2: %v", err)
	}
	waitCloudJob(t, cld.App.Queue, jB2.ID, queue.StatusCompleted)
	rolloutMS := float64(time.Since(rolloutStart).Microseconds()) / 1000.0

	bkpPath := filepath.Join(t.TempDir(), "beta-bench.bkp")
	if _, err := cld.BackupTenantDB(ctx, "tenant-beta", "bob", "tenant-beta", bkpPath); err != nil {
		t.Fatalf("BackupTenantDB: %v", err)
	}
	restoreDur, err := cld.RestoreTenantDB(ctx, "tenant-beta", "bob", "tenant-beta", bkpPath)
	if err != nil {
		t.Fatalf("RestoreTenantDB: %v", err)
	}
	restoreMS := float64(restoreDur.Microseconds()) / 1000.0

	httpTransport.CloseIdleConnections()
	if err := cld.Shutdown(ctx); err != nil {
		t.Fatalf("cld.Shutdown: %v", err)
	}

	// Settle runtime & verify zero leaks
	runtime.GC()
	time.Sleep(80 * time.Millisecond)
	runtime.GC()

	afterGoroutines := runtime.NumGoroutine()
	afterFDs := countOpenFDs()
	var memAfter runtime.MemStats
	runtime.ReadMemStats(&memAfter)
	cpuDeltaMS := cpuMillisSelf() - cpuBeforeMS

	goroutineDelta := afterGoroutines - baseGoroutines
	fdDelta := afterFDs - baseFDs
	if goroutineDelta > 4 {
		t.Fatalf("goroutine leak detected after shutdown: before=%d after=%d (delta=+%d)", baseGoroutines, afterGoroutines, goroutineDelta)
	}
	if baseFDs > 0 && afterFDs > 0 && fdDelta > 4 {
		t.Fatalf("file descriptor leak detected after shutdown: before=%d after=%d (delta=+%d)", baseFDs, afterFDs, fdDelta)
	}

	report := map[string]any{
		"environment": map[string]any{
			"go_version": runtime.Version(),
			"os":         runtime.GOOS,
			"arch":       runtime.GOARCH,
			"num_cpu":    runtime.NumCPU(),
		},
		"queue_representative": map[string]any{
			"jobs":             repJobs,
			"concurrency":      repCallers,
			"workers":          4,
			"throughput_ops_s": repQueueThroughput,
			"queue_lag":        summarizeDurations(queueLags),
			"operation_lat":    summarizeDurations(opLatencies),
		},
		"queue_saturation": map[string]any{
			"submitted":         24,
			"accepted":          satAccepted.Load(),
			"rejected_tenant":   satQuotaRejected.Load(),
			"rejected_capacity": satFullRejected.Load(),
		},
		"http_representative": map[string]any{
			"requests":         len(repHTTPLat),
			"concurrency":      repHTTPCallers,
			"throughput_req_s": repHTTPThroughput,
			"latency":          summarizeDurations(repHTTPLat),
		},
		"http_saturation": map[string]any{
			"elapsed_ms":         float64(satHTTPElapsed.Microseconds()) / 1000.0,
			"alpha_200_ok":       satAlphaOK.Load(),
			"alpha_429_rejected": satAlpha429.Load(),
			"beta_200_ok":        satBetaOK.Load(),
			"beta_429_rejected":  satBeta429.Load(),
			"beta_latency":       summarizeDurations(satBetaLat),
		},
		"lifecycle_timings_ms": map[string]any{
			"rollout_cutover_ms": rolloutMS,
			"db_restore_ms":      restoreMS,
		},
		"resources_and_leaks": map[string]any{
			"cpu_user_sys_ms":    cpuDeltaMS,
			"heap_alloc_before":  memBefore.HeapAlloc,
			"heap_alloc_after":   memAfter.HeapAlloc,
			"sys_bytes_after":    memAfter.Sys,
			"goroutines_before":  baseGoroutines,
			"goroutines_after":   afterGoroutines,
			"goroutine_delta":    goroutineDelta,
			"open_fds_before":    baseFDs,
			"open_fds_after":     afterFDs,
			"open_fd_delta":      fdDelta,
		},
	}
	rawJSON, _ := json.MarshalIndent(report, "", "  ")
	t.Logf("BENCHMARK_SATURATION_REPORT_JSON:\n%s", string(rawJSON))
}
