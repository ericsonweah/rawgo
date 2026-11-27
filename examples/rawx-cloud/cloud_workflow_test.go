package rawxcloud_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/examples/rawx-cloud/metering"
	"github.com/ericsonweah/rawgo/examples/rawx-cloud/platform"
	"github.com/ericsonweah/rawgo/primitives/deploy"
	"github.com/ericsonweah/rawgo/primitives/pm"
	"github.com/ericsonweah/rawgo/primitives/queue"
)

func TestGate3_RawXCloud_TwoTenantIsolation_Quotas_MeteringReconciliation_BackupRestore_AndTeardown(t *testing.T) {
	ctx := context.Background()
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatalf("Getwd: %v", err)
	}

	// Compile real multi-tenant managed customer workload once using local Go toolchain
	binPath := filepath.Join(t.TempDir(), "cloud-workload")
	workloadBin, err := platform.CompileCloudWorkload(ctx, cwd, binPath)
	if err != nil {
		t.Fatalf("CompileCloudWorkload: %v", err)
	}

	cloudDir := filepath.Join(t.TempDir(), "cloud-state")
	cld, err := platform.Open(ctx, platform.Options{
		DataDir:         cloudDir,
		RateLimitPerSec: 25,
		RateLimitBurst:  8,
	})
	if err != nil {
		t.Fatalf("platform.Open: %v", err)
	}
	defer func() { _ = cld.Shutdown(context.Background()) }()

	// =========================================================================
	// Part 1: Threat Model Gate, Two-Tenant Provisioning, and Cross-Tenant Denial
	//         Across BOTH Management APIs AND Executing Workload Code!
	// =========================================================================
	tm := cld.ThreatModel()
	if tm.AllowUntrustedWorkloads {
		t.Fatalf("expected untrusted workloads gated off without verified kernel/VM sandbox, got %+v", tm)
	}

	alphaQuotas := platform.DefaultTenantQuotas()
	alphaQuotas.MaxPendingJobs = 2
	alphaQuotas.MaxStorageBytes = 64 * 1024 // 64 KiB object quota to test storage limit!
	alphaQuotas.MaxRequestBodyBytes = 4096  // 4 KiB HTTP body limit!

	betaQuotas := platform.DefaultTenantQuotas()

	if err := cld.RegisterTenant(ctx, "tenant-alpha", "alice-alpha", "alpha.rawxcloud.local", alphaQuotas); err != nil {
		t.Fatalf("RegisterTenant alpha: %v", err)
	}
	if err := cld.RegisterTenant(ctx, "tenant-beta", "bob-beta", "beta.rawxcloud.local", betaQuotas); err != nil {
		t.Fatalf("RegisterTenant beta: %v", err)
	}

	// Store distinct encrypted tenant secrets in Vault
	if err := cld.PutTenantSecret(ctx, "tenant-alpha", "alice-alpha", "tenant-alpha", "TENANT_API_SECRET", "sec_alpha_only_1111"); err != nil {
		t.Fatalf("PutTenantSecret alpha: %v", err)
	}
	if err := cld.PutTenantSecret(ctx, "tenant-beta", "bob-beta", "tenant-beta", "TENANT_API_SECRET", "sec_beta_only_2222"); err != nil {
		t.Fatalf("PutTenantSecret beta: %v", err)
	}

	// Gate untrusted workload admission honestly before any execution occurs!
	if _, untrustedErr := cld.DeployWorkload(ctx, platform.ProvisionRequest{
		CallerTenantID:   "tenant-alpha",
		CallerActorID:    "alice-alpha",
		TargetTenantID:   "tenant-alpha",
		AppID:            "untrusted-miner",
		ReleaseID:        "v1",
		Domain:           "alpha.rawxcloud.local",
		TrustTier:        platform.TrustTierUntrusted,
		WorkloadBinBytes: workloadBin,
	}); !errors.Is(untrustedErr, platform.ErrUntrustedWorkloadBlocked) {
		t.Fatalf("expected ErrUntrustedWorkloadBlocked, got %v", untrustedErr)
	}

	if _, err := cld.StartWorkers(ctx, 2); err != nil {
		t.Fatalf("StartWorkers: %v", err)
	}

	jobAlpha, err := cld.DeployWorkload(ctx, platform.ProvisionRequest{
		CallerTenantID:   "tenant-alpha",
		CallerActorID:    "alice-alpha",
		TargetTenantID:   "tenant-alpha",
		AppID:            "alpha-web",
		ReleaseID:        "v1",
		Domain:           "alpha.rawxcloud.local",
		TrustTier:        platform.TrustTierVerified,
		WorkloadBinBytes: workloadBin,
	})
	if err != nil {
		t.Fatalf("DeployWorkload alpha: %v", err)
	}
	jobBeta, err := cld.DeployWorkload(ctx, platform.ProvisionRequest{
		CallerTenantID:   "tenant-beta",
		CallerActorID:    "bob-beta",
		TargetTenantID:   "tenant-beta",
		AppID:            "beta-web",
		ReleaseID:        "v1",
		Domain:           "beta.rawxcloud.local",
		TrustTier:        platform.TrustTierVerified,
		WorkloadBinBytes: workloadBin,
		RestartOnCrash:   true,
	})
	if err != nil {
		t.Fatalf("DeployWorkload beta: %v", err)
	}
	waitCloudJob(t, cld.App.Queue, jobAlpha.ID, queue.StatusCompleted)
	waitCloudJob(t, cld.App.Queue, jobBeta.ID, queue.StatusCompleted)

	// Verify Host-header multi-tenant traffic routing + isolated persistent tenant databases
	postTenantKV(t, cld.EdgeAddr, "alpha.rawxcloud.local", "customer", "alpha-corp-record")
	postTenantKV(t, cld.EdgeAddr, "beta.rawxcloud.local", "customer", "beta-llc-record")

	if got := getTenantKV(t, cld.EdgeAddr, "alpha.rawxcloud.local", "customer"); got != "alpha-corp-record" {
		t.Fatalf("alpha KV mismatch: %q", got)
	}
	if got := getTenantKV(t, cld.EdgeAddr, "beta.rawxcloud.local", "customer"); got != "beta-llc-record" {
		t.Fatalf("beta KV mismatch: %q", got)
	}

	// Verify Management API cross-tenant denials (Secrets, Storage/Artifacts, Jobs, Logs, Deployments, Backups)
	if _, err := cld.GetTenantSecret(ctx, "tenant-alpha", "alice-alpha", "tenant-beta", "TENANT_API_SECRET"); !errors.Is(err, platform.ErrCrossTenantAccessDenied) {
		t.Fatalf("expected cross-tenant secret read denial, got %v", err)
	}
	_ = cld.PutTenantObject(ctx, "tenant-beta", "bob-beta", "tenant-beta", "artifacts/build.tar", []byte("beta-private-artifact"))
	if _, err := cld.GetTenantObject(ctx, "tenant-alpha", "alice-alpha", "tenant-beta", "artifacts/build.tar"); !errors.Is(err, platform.ErrCrossTenantAccessDenied) {
		t.Fatalf("expected cross-tenant storage read denial, got %v", err)
	}
	// Path traversal escape attempt inside tenant-alpha's PrefixDisk must also fail!
	if _, err := cld.GetTenantObject(ctx, "tenant-alpha", "alice-alpha", "tenant-alpha", "../tenant-beta/artifacts/build.tar"); err == nil {
		t.Fatalf("SECURITY FAILURE: path traversal escaped PrefixDisk!")
	}
	if _, err := cld.GetJobForTenant(ctx, "tenant-alpha", "alice-alpha", "tenant-beta", jobBeta.ID); !errors.Is(err, platform.ErrCrossTenantAccessDenied) {
		t.Fatalf("expected cross-tenant job read denial, got %v", err)
	}
	if _, err := cld.ReadTenantLogs(ctx, "tenant-alpha", "alice-alpha", "tenant-beta"); !errors.Is(err, platform.ErrCrossTenantAccessDenied) {
		t.Fatalf("expected cross-tenant log read denial, got %v", err)
	}

	// Verify EXECUTION-PATH Isolation from INSIDE tenant-alpha's running process!
	// 1. Platform master secret APP_SECRET must be stripped by SandboxSpec.FilterEnvironment
	envProbe := callExecProbe(t, cld.EdgeAddr, "alpha.rawxcloud.local", map[string]any{
		"action":  "read_env",
		"env_key": "APP_SECRET",
	})
	if envProbe["present"] == true {
		t.Fatalf("SECURITY FAILURE: platform APP_SECRET leaked into tenant workload env!")
	}
	// 2. Tenant-alpha workload attempting outbound HTTP request to Tenant-beta's internal port MUST be blocked 403!
	betaInternal := cld.TenantInternalAddr("tenant-beta")
	egressCrossTenant := callExecProbe(t, cld.EdgeAddr, "alpha.rawxcloud.local", map[string]any{
		"action":     "egress_fetch",
		"target_url": "http://" + betaInternal + "/kv?key=customer",
	})
	if egressCrossTenant["allowed"] != false {
		t.Fatalf("SECURITY FAILURE: tenant-alpha workload reached tenant-beta internal port: %+v", egressCrossTenant)
	}
	// 3. Tenant-alpha workload attempting cloud metadata SSRF (169.254.169.254) MUST be blocked!
	egressSSRF := callExecProbe(t, cld.EdgeAddr, "alpha.rawxcloud.local", map[string]any{
		"action":     "egress_fetch",
		"target_url": "http://169.254.169.254/latest/meta-data/",
	})
	if egressSSRF["allowed"] != false {
		t.Fatalf("SECURITY FAILURE: SSRF metadata request was not blocked: %+v", egressSSRF)
	}

	// =========================================================================
	// Part 2: Quotas & Capacity Admission (Storage, Network Rate/Body, Queue,
	//         Noisy-Neighbor CPU/Memory/Process/WorkDir Limits, Crash & Interrupted Provision)
	// =========================================================================
	// 2a. Storage quota enforcement (QuotaDisk + OCI LayerStore quota)
	bigObj := bytes.Repeat([]byte("X"), 96*1024) // 96 KiB > 64 KiB quota
	if err := cld.PutTenantObject(ctx, "tenant-alpha", "alice-alpha", "tenant-alpha", "oversized.bin", bigObj); err == nil {
		t.Fatalf("expected QuotaDisk to reject 96KiB write exceeding 64KiB tenant storage quota")
	}
	tinyLS, _ := deploy.NewLayerStore(filepath.Join(t.TempDir(), "tiny-ls"))
	tinyLS.SetMaxStoreBytes(256)
	incompressible := make([]byte, 1024)
	_, _ = rand.Read(incompressible)
	if _, lsErr := tinyLS.BuildLayerFromFiles(map[string][]byte{"big.bin": incompressible}, nil); !errors.Is(lsErr, deploy.ErrStorageQuotaExceeded) {
		t.Fatalf("expected ErrStorageQuotaExceeded on OCI LayerStore, got %v", lsErr)
	}

	// 2b. Network request body limit (413) & per-tenant HTTP rate limit (429) while Tenant B stays 100% 200 OK!
	oversizedReq, _ := http.NewRequest(http.MethodPost, "http://"+cld.EdgeAddr+"/kv", bytes.NewReader(bytes.Repeat([]byte("B"), 8192)))
	oversizedReq.Host = "alpha.rawxcloud.local"
	oversizedResp, err := http.DefaultClient.Do(oversizedReq)
	if err != nil {
		t.Fatalf("oversized request: %v", err)
	}
	_ = oversizedResp.Body.Close()
	if oversizedResp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 RequestEntityTooLarge for tenant-alpha, got %d", oversizedResp.StatusCode)
	}

	var rateLimitedCount atomic.Int64
	var burstWG sync.WaitGroup
	for i := 0; i < 32; i++ {
		burstWG.Add(1)
		go func() {
			defer burstWG.Done()
			req, _ := http.NewRequest(http.MethodGet, "http://"+cld.EdgeAddr+"/healthz", nil)
			req.Host = "alpha.rawxcloud.local"
			resp, err := http.DefaultClient.Do(req)
			if err == nil {
				_ = resp.Body.Close()
				if resp.StatusCode == http.StatusTooManyRequests {
					rateLimitedCount.Add(1)
				}
			}
		}()
	}
	burstWG.Wait()
	if rateLimitedCount.Load() == 0 {
		t.Fatalf("expected noisy HTTP burst from tenant-alpha to hit 429 rate limit")
	}
	// Meanwhile, Tenant Beta continues serving cleanly with low latency!
	tBetaStart := time.Now()
	if got := getTenantKV(t, cld.EdgeAddr, "beta.rawxcloud.local", "customer"); got != "beta-llc-record" {
		t.Fatalf("tenant-beta disrupted during tenant-alpha HTTP flood!")
	}
	t.Logf("Tenant-Beta latency during Tenant-Alpha flood: %s", time.Since(tBetaStart))

	// 2c. Noisy workload exceeding live process/memory quota in tenant-alpha is terminated by pm.ResourceLimits,
	//     while Tenant-Beta continues serving uninterrupted!
	noisyJob, err := cld.DeployWorkload(ctx, platform.ProvisionRequest{
		CallerTenantID:   "tenant-alpha",
		CallerActorID:    "alice-alpha",
		TargetTenantID:   "tenant-alpha",
		AppID:            "alpha-web",
		ReleaseID:        "v2-noisy",
		Domain:           "alpha.rawxcloud.local",
		TrustTier:        platform.TrustTierVerified,
		WorkloadBinBytes: workloadBin,
		CustomLimits: &pm.ResourceLimits{
			MaxChildProcesses:         2,
			MaxWorkDirBytes:           2 * 1024 * 1024,
			SampleInterval:            35 * time.Millisecond,
			DisableRestartOnViolation: true,
		},
	})
	if err != nil {
		t.Fatalf("DeployWorkload v2-noisy: %v", err)
	}
	waitCloudJob(t, cld.App.Queue, noisyJob.ID, queue.StatusCompleted)

	// Wait briefly for alpha rate limiter bucket to replenish 1 token, then trigger workdir disk quota violation (6MB > 2MB limit)
	time.Sleep(120 * time.Millisecond)
	_ = callExecProbe(t, cld.EdgeAddr, "alpha.rawxcloud.local", map[string]any{
		"action":  "burn_workdir",
		"size_mb": 6,
	})
	deadline := time.Now().Add(4 * time.Second)
	violated := false
	for time.Now().Before(deadline) {
		st, serr := cld.TenantProcessStatus("tenant-alpha")
		if serr == nil && (st.State == pm.StateFailed || st.State == pm.StateStopped) && strings.Contains(st.LastError, "quota") {
			violated = true
			break
		}
		time.Sleep(35 * time.Millisecond)
	}
	if !violated {
		st, _ := cld.TenantProcessStatus("tenant-alpha")
		t.Fatalf("expected noisy tenant-alpha process terminated for resource quota violation, got %+v", st)
	}
	// Tenant-Beta STILL serves without interruption!
	if got := getTenantKV(t, cld.EdgeAddr, "beta.rawxcloud.local", "customer"); got != "beta-llc-record" {
		t.Fatalf("tenant-beta disrupted during tenant-alpha resource violation!")
	}

	// 2d. Tenant-Beta process crash ("crash_now") automatically restarts and recovers via RestartOnFailure!
	stBeforeCrash, _ := cld.TenantProcessStatus("tenant-beta")
	_ = callExecProbe(t, cld.EdgeAddr, "beta.rawxcloud.local", map[string]any{"action": "crash_now"})
	deadline = time.Now().Add(5 * time.Second)
	recoveredAfterCrash := false
	for time.Now().Before(deadline) {
		stAfter, serr := cld.TenantProcessStatus("tenant-beta")
		if serr == nil && stAfter.PID > 0 && stAfter.PID != stBeforeCrash.PID {
			if getTenantKVTry(cld.EdgeAddr, "beta.rawxcloud.local", "customer") == "beta-llc-record" {
				recoveredAfterCrash = true
				break
			}
		}
		time.Sleep(40 * time.Millisecond)
	}
	if !recoveredAfterCrash {
		t.Fatalf("expected tenant-beta service to auto-recover after process crash")
	}

	// 2e. Interrupted provisioning operation in separate isolated cloud instance -> safe cleanup of orphan process!
	intDir := filepath.Join(t.TempDir(), "interrupted-cloud")
	var spawnedOrphanProc string
	cldInt, err := platform.Open(ctx, platform.Options{
		DataDir: intDir,
		FaultMidProvision: func(_, _, procName string) error {
			spawnedOrphanProc = procName
			return errors.New("provisioning worker interrupted before route wiring")
		},
	})
	if err != nil {
		t.Fatalf("Open cldInt: %v", err)
	}
	_ = cldInt.RegisterTenant(ctx, "tenant-int", "ops", "int.rawxcloud.local", platform.DefaultTenantQuotas())
	intJob, _ := cldInt.DeployWorkload(ctx, platform.ProvisionRequest{
		CallerTenantID:   "tenant-int",
		CallerActorID:    "ops",
		TargetTenantID:   "tenant-int",
		AppID:            "app",
		ReleaseID:        "v1",
		Domain:           "int.rawxcloud.local",
		TrustTier:        platform.TrustTierVerified,
		WorkloadBinBytes: workloadBin,
	})
	_, _ = cldInt.App.Queue.ProcessNext(ctx)
	gotInt, _ := cldInt.App.Queue.Get(intJob.ID)
	if gotInt.Status != queue.StatusUncertain {
		t.Fatalf("expected StatusUncertain on interrupted provisioning, got %s", gotInt.Status)
	}
	recCnt, err := cldInt.ReconcileProvisioning(ctx)
	if err != nil || recCnt != 1 {
		t.Fatalf("ReconcileProvisioning: %d err=%v", recCnt, err)
	}
	orphanSt, _ := cldInt.App.ProcessManager.Status(spawnedOrphanProc)
	if orphanSt.State == pm.StateRunning || orphanSt.State == pm.StateReady {
		t.Fatalf("LEAK FAILURE: orphan provisioning process %s still running!", spawnedOrphanProc)
	}
	_ = cldInt.Shutdown(ctx)

	// =========================================================================
	// Part 3: Usage Metering — Explicit Units, Duplicate Replay, Delayed Event
	//         Window Attribution, and Reconciliation Against Underlying Resources
	// =========================================================================
	delayedWindowEventTime := time.Now().UTC().Add(-3 * time.Minute)
	if err := cld.SyncStorageAndComputeMetering(ctx, "tenant-beta", "sample-1", delayedWindowEventTime); err != nil {
		t.Fatalf("SyncStorageAndComputeMetering: %v", err)
	}
	// Replay duplicate usage events (must return accepted=false, nil without double counting!)
	dupAccepted, err := cld.Metering.Record(ctx, metering.UsageEvent{
		EventID:   "cpu-tenant-beta-sample-1",
		TenantID:  "tenant-beta",
		AppID:     "beta-web",
		Unit:      metering.UnitCPUMillis,
		Quantity:  999999,
		EventTime: delayedWindowEventTime,
	})
	if err != nil || dupAccepted {
		t.Fatalf("expected duplicate event_id replay to be ignored cleanly, got accepted=%v err=%v", dupAccepted, err)
	}

	windows, _, err := cld.Metering.QueryTenantTotals(ctx, "tenant-beta", time.Time{}, time.Time{})
	if err != nil || len(windows) < 2 {
		t.Fatalf("expected delayed event attributed to separate historical tumbling window (>=2 windows), got %d err=%v", len(windows), err)
	}

	truthBeta, err := cld.AuthoritativeUsage(ctx, "tenant-beta")
	if err != nil {
		t.Fatalf("AuthoritativeUsage beta: %v", err)
	}
	recReport, err := cld.Metering.Reconcile(ctx, "tenant-beta", truthBeta)
	if err != nil || !recReport.Matched {
		t.Fatalf("metering reconciliation mismatch for tenant-beta: %+v err=%v", recReport, err)
	}
	t.Logf("Gate 3 Tenant-Beta Reconciled Usage Totals: %+v", recReport.MeteredTotals)

	// =========================================================================
	// Part 4: Persistent Resource Backup & Restore + Full Teardown & Metering Cessation
	// =========================================================================
	betaBackupPath := filepath.Join(t.TempDir(), "tenant-beta-db.bak.json")
	backupAt := time.Now()
	if _, err := cld.BackupTenantDB(ctx, "tenant-beta", "bob-beta", "tenant-beta", betaBackupPath); err != nil {
		t.Fatalf("BackupTenantDB: %v", err)
	}

	// Write a post-backup mutation (inside the RPO data-loss window after backupAt), then restore from backup!
	postTenantKV(t, cld.EdgeAddr, "beta.rawxcloud.local", "ephemeral-after-backup", "will-roll-back-to-backup-point")
	dataLossWindow := time.Since(backupAt)

	restoreElapsed, err := cld.RestoreTenantDB(ctx, "tenant-beta", "bob-beta", "tenant-beta", betaBackupPath)
	if err != nil {
		t.Fatalf("RestoreTenantDB: %v", err)
	}
	t.Logf("Gate 3 Tenant-Beta Persistent DB Restore elapsed=%s (RPO window=%s)", restoreElapsed, dataLossWindow)

	// Pre-backup record is 100% intact; post-backup unbacked mutation is absent as expected from RPO snapshot!
	if got := getTenantKV(t, cld.EdgeAddr, "beta.rawxcloud.local", "customer"); got != "beta-llc-record" {
		t.Fatalf("expected restored 'beta-llc-record', got %q", got)
	}
	if got := getTenantKVTry(cld.EdgeAddr, "beta.rawxcloud.local", "ephemeral-after-backup"); got != "" {
		t.Fatalf("expected post-backup key absent after point-in-time backup restore, got %q", got)
	}

	// Full Teardown of tenant-alpha: verify route 404, secrets purged, disk purged, and hard metering cessation!
	if err := cld.TeardownTenant(ctx, "tenant-alpha", "alice-alpha", "tenant-alpha"); err != nil {
		t.Fatalf("TeardownTenant alpha: %v", err)
	}
	tdReq, _ := http.NewRequest(http.MethodGet, "http://"+cld.EdgeAddr+"/healthz", nil)
	tdReq.Host = "alpha.rawxcloud.local"
	tdResp, err := http.DefaultClient.Do(tdReq)
	if err != nil {
		t.Fatalf("GET after teardown: %v", err)
	}
	_ = tdResp.Body.Close()
	if tdResp.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 NotFound for torn-down tenant-alpha, got %d", tdResp.StatusCode)
	}
	if _, ceaseErr := cld.Metering.Record(ctx, metering.UsageEvent{
		EventID:   "post-teardown-stray-1",
		TenantID:  "tenant-alpha",
		AppID:     "alpha-web",
		Unit:      metering.UnitRequests,
		Quantity:  1,
		EventTime: time.Now().UTC(),
	}); !errors.Is(ceaseErr, metering.ErrTenantMeteringCeased) {
		t.Fatalf("expected ErrTenantMeteringCeased after tenant teardown, got %v", ceaseErr)
	}
}

func waitCloudJob(t *testing.T, q *queue.Queue, jobID string, want queue.JobStatus) queue.Job {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		j, ok := q.Get(jobID)
		if ok && (j.Status == queue.StatusCompleted || j.Status == queue.StatusFailed || j.Status == queue.StatusCancelled) {
			if j.Status != want {
				t.Fatalf("cloud job %s terminal=%s (want %s): %s", jobID, j.Status, want, j.LastError)
			}
			return j
		}
		time.Sleep(20 * time.Millisecond)
	}
	j, _ := q.Get(jobID)
	t.Fatalf("timeout waiting for cloud job %s (status=%s err=%s)", jobID, j.Status, j.LastError)
	return queue.Job{}
}

func postTenantKV(t *testing.T, edgeAddr, host, key, val string) {
	t.Helper()
	raw, _ := json.Marshal(map[string]string{"key": key, "value": val})
	req, _ := http.NewRequest(http.MethodPost, "http://"+edgeAddr+"/kv", bytes.NewReader(raw))
	req.Host = host
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST /kv (%s): %v", host, err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /kv (%s) status=%d body=%s", host, resp.StatusCode, strings.TrimSpace(string(body)))
	}
}

func getTenantKV(t *testing.T, edgeAddr, host, key string) string {
	t.Helper()
	val := getTenantKVTry(edgeAddr, host, key)
	if val == "" {
		t.Fatalf("GET /kv (%s key=%s) returned empty", host, key)
	}
	return val
}

func getTenantKVTry(edgeAddr, host, key string) string {
	req, _ := http.NewRequest(http.MethodGet, "http://"+edgeAddr+"/kv?key="+key, nil)
	req.Host = host
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return ""
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return ""
	}
	var out struct {
		Value string `json:"value"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return out.Value
}

func callExecProbe(t *testing.T, edgeAddr, host string, payload map[string]any) map[string]any {
	t.Helper()
	raw, _ := json.Marshal(payload)
	req, _ := http.NewRequest(http.MethodPost, "http://"+edgeAddr+"/exec-probe", bytes.NewReader(raw))
	req.Host = host
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST /exec-probe (%s): %v", host, err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	var parsed map[string]any
	_ = json.Unmarshal(body, &parsed)
	return parsed
}
