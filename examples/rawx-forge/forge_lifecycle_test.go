package rawxforge_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/examples/rawx-forge/agent"
	"github.com/ericsonweah/rawgo/examples/rawx-forge/control"
	"github.com/ericsonweah/rawgo/primitives/deploy"
	"github.com/ericsonweah/rawgo/primitives/queue"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	rawtcp "github.com/ericsonweah/rawgo/primitives/tcp"
	rawudp "github.com/ericsonweah/rawgo/primitives/udp"
	rawws "github.com/ericsonweah/rawgo/primitives/ws"
)

func TestGate2_RawXForge_DeployPromoteOutageRollbackSchemaAndCrashFencedReconciliation(t *testing.T) {
	ctx := context.Background()
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatalf("Getwd: %v", err)
	}

	// Compile real multi-protocol customer workload binary once using local Go toolchain
	binPath := filepath.Join(t.TempDir(), "forge-workload")
	workloadBin, err := control.CompileWorkloadBinary(ctx, cwd, binPath)
	if err != nil {
		t.Fatalf("CompileWorkloadBinary: %v", err)
	}

	controlDir := filepath.Join(t.TempDir(), "forge-control")
	hostDir := filepath.Join(t.TempDir(), "disposable-host-1")
	customDomain := "app.acme.forge.local"

	// =========================================================================
	// Step 1: Enroll host, register project & environment, scoped credentials,
	//         credential rotation/revocation, and Ed25519 artifact verification
	// =========================================================================
	svc, err := control.Open(ctx, control.Options{
		DataDir:       controlDir,
		LeaseDuration: 15 * time.Second,
	})
	if err != nil {
		t.Fatalf("control.Open: %v", err)
	}

	if err := svc.BootstrapOperator(ctx, "tenant-acme", "alice-ops"); err != nil {
		t.Fatalf("BootstrapOperator: %v", err)
	}

	ha, err := agent.Start(ctx, agent.Options{
		HostID:               "host-prod-1",
		HostDir:              hostDir,
		TrustedBuilderPubKey: svc.TrustedBuilderPub,
		DomainNames:          []string{customDomain},
	})
	if err != nil {
		t.Fatalf("agent.Start: %v", err)
	}
	defer func() { _ = ha.Shutdown(context.Background()) }()

	hostRec, err := svc.EnrollHost(ctx, "tenant-acme", "alice-ops", "host-prod-1", ha.RPCAddr, ha.RootCAPool, ha.SetAuthorizedTokenHashes)
	if err != nil {
		t.Fatalf("EnrollHost: %v", err)
	}
	if hostRec.GOOS == "" || hostRec.TokenID == "" {
		t.Fatalf("unexpected enrolled host record: %+v", hostRec)
	}

	// Exercise live credential rotation + revocation of old token
	newHash, oldHash, _, err := svc.RotateHostCredential(ctx, "tenant-acme", "alice-ops", "host-prod-1", 5*time.Minute)
	if err != nil {
		t.Fatalf("RotateHostCredential: %v", err)
	}
	if err := ha.SetAuthorizedTokenHashes([]string{newHash, oldHash}); err != nil {
		t.Fatalf("SetAuthorizedTokenHashes grace: %v", err)
	}
	if err := svc.RevokeHostCredential(ctx, "tenant-acme", "alice-ops", "host-prod-1", hostRec.TokenID); err != nil {
		t.Fatalf("RevokeHostCredential: %v", err)
	}
	if err := ha.SetAuthorizedTokenHashes([]string{newHash}); err != nil {
		t.Fatalf("SetAuthorizedTokenHashes post-revoke: %v", err)
	}

	if _, err := svc.RegisterEnvironment(ctx, "tenant-acme", "alice-ops", "payments-api", "prod", "host-prod-1", customDomain, map[string]string{
		"WORKLOAD_SECRET_KEY": "sk_live_ultra_sensitive_778899",
	}); err != nil {
		t.Fatalf("RegisterEnvironment: %v", err)
	}

	// Reject artifact signed by an unauthorized/untrusted Ed25519 key!
	_, untrustedPriv, _ := ed25519.GenerateKey(rand.Reader)
	if _, badErr := svc.BuildAndAttestRelease(ctx, control.BuildReleaseRequest{
		TenantID:         "tenant-acme",
		ActorID:          "alice-ops",
		ProjectID:        "payments-api",
		ReleaseID:        "rel-untrusted",
		SourceRevision:   "deadbeef",
		WorkloadBinBytes: workloadBin,
		AppSchemaVersion: 1,
		MinSchemaVersion: 1,
		SigningPrivKey:   untrustedPriv,
	}); !errors.Is(badErr, deploy.ErrInvalidSignature) {
		t.Fatalf("expected ErrInvalidSignature for untrusted key, got %v", badErr)
	}

	// Build & attest healthy Release v1 (schema v1) and Release v2 (schema v1)
	relV1, err := svc.BuildAndAttestRelease(ctx, control.BuildReleaseRequest{
		TenantID:         "tenant-acme",
		ActorID:          "alice-ops",
		ProjectID:        "payments-api",
		ReleaseID:        "rel-v1",
		SourceRevision:   "commit-1111",
		WorkloadBinBytes: workloadBin,
		AppSchemaVersion: 1,
		MinSchemaVersion: 1,
	})
	if err != nil {
		t.Fatalf("BuildAndAttestRelease v1: %v", err)
	}
	relV2, err := svc.BuildAndAttestRelease(ctx, control.BuildReleaseRequest{
		TenantID:         "tenant-acme",
		ActorID:          "alice-ops",
		ProjectID:        "payments-api",
		ReleaseID:        "rel-v2",
		SourceRevision:   "commit-2222",
		WorkloadBinBytes: workloadBin,
		AppSchemaVersion: 1,
		MinSchemaVersion: 1,
	})
	if err != nil {
		t.Fatalf("BuildAndAttestRelease v2: %v", err)
	}

	// =========================================================================
	// Step 2: Deploy known-good rel-v1, write persistent data, promote rel-v2
	//         via signed Git webhook while measuring continuous availability,
	//         and verify workloads keep serving across management outage!
	// =========================================================================
	if _, err := svc.StartWorkers(ctx, 2); err != nil {
		t.Fatalf("StartWorkers: %v", err)
	}

	jobV1, err := svc.TriggerDeploy(ctx, control.DeployRequest{
		TenantID:       "tenant-acme",
		ActorID:        "alice-ops",
		EnvID:          "prod",
		ReleaseID:      relV1.ReleaseID,
		IdempotencyKey: "deploy-v1-req",
	})
	if err != nil {
		t.Fatalf("TriggerDeploy v1: %v", err)
	}
	waitForJobTerminal(t, svc.App.Queue, jobV1.ID, queue.StatusCompleted)

	// Replay identical deployment request -> returns existing job ID without duplicating stage/cutover!
	replayJobV1, err := svc.TriggerDeploy(ctx, control.DeployRequest{
		TenantID:       "tenant-acme",
		ActorID:        "alice-ops",
		EnvID:          "prod",
		ReleaseID:      relV1.ReleaseID,
		IdempotencyKey: "deploy-v1-req",
	})
	if err != nil || replayJobV1.ID != jobV1.ID {
		t.Fatalf("expected idempotent replay to return job %s, got %+v err=%v", jobV1.ID, replayJobV1, err)
	}

	// Verify HTTP, HTTPS (custom domain TLS), WebSocket, TCP, and UDP on rel-v1 + persist customer record
	assertServingVersionAllProtocols(t, ctx, ha, customDomain, "rel-v1")
	writeWorkloadState(t, ha.HTTPAddr, customDomain, "order-101", "paid-on-v1")

	// Start continuous availability probe across v1 -> v2 cutover AND Forge management-plane shutdown!
	var totalProbes atomic.Int64
	var okProbes atomic.Int64
	stopProber := make(chan struct{})
	proberDone := make(chan struct{})
	go func() {
		defer close(proberDone)
		cli := &http.Client{Timeout: 800 * time.Millisecond}
		for {
			select {
			case <-stopProber:
				return
			default:
			}
			req, _ := http.NewRequest(http.MethodGet, "http://"+ha.HTTPAddr+"/version", nil)
			req.Host = customDomain
			totalProbes.Add(1)
			if resp, err := cli.Do(req); err == nil {
				_, _ = io.ReadAll(resp.Body)
				_ = resp.Body.Close()
				if resp.StatusCode == http.StatusOK {
					okProbes.Add(1)
				}
			}
			time.Sleep(8 * time.Millisecond)
		}
	}()

	// Promote rel-v2 via HMAC-signed Git repository webhook (and verify tampered webhook is rejected 401!)
	whBody, _ := json.Marshal(map[string]string{
		"tenant_id":   "tenant-acme",
		"actor_id":    "alice-ops",
		"env_id":      "prod",
		"release_id":  relV2.ReleaseID,
		"delivery_id": "gh-deliv-2002",
	})
	badReq := httptest.NewRequest(http.MethodPost, "/webhooks/git", bytes.NewReader(whBody))
	badReq.Header.Set("X-RawX-Signature", "t=1700000000,v1=0000000000000000")
	badRec := httptest.NewRecorder()
	svc.HTTPHandler().ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for invalid webhook signature, got %d", badRec.Code)
	}

	sig := svc.WebhookSigner.SignPayloadWithID("gh-deliv-2002", time.Now().UTC(), whBody)
	goodReq := httptest.NewRequest(http.MethodPost, "/webhooks/git", bytes.NewReader(whBody))
	goodReq.Header.Set("X-RawX-Signature", sig)
	goodRec := httptest.NewRecorder()
	svc.HTTPHandler().ServeHTTP(goodRec, goodReq)
	if goodRec.Code != http.StatusAccepted {
		t.Fatalf("expected 202 for signed Git webhook, got %d: %s", goodRec.Code, goodRec.Body.String())
	}
	var whResp struct {
		JobID string `json:"job_id"`
	}
	_ = json.Unmarshal(goodRec.Body.Bytes(), &whResp)
	waitForJobTerminal(t, svc.App.Queue, whResp.JobID, queue.StatusCompleted)

	assertServingVersionAllProtocols(t, ctx, ha, customDomain, "rel-v2")
	// Persistent customer data written on v1 must still be intact on v2!
	if got := readWorkloadState(t, ha.HTTPAddr, customDomain, "order-101"); got != "paid-on-v1" {
		t.Fatalf("expected persistent state 'paid-on-v1' across cutover to rel-v2, got %q", got)
	}

	// Shut down the RawXForge Management Service completely and verify customer workloads keep serving 100%!
	if err := svc.Shutdown(ctx); err != nil {
		t.Fatalf("svc.Shutdown (simulated management service outage): %v", err)
	}
	for i := 0; i < 10; i++ {
		assertServingVersionAllProtocols(t, ctx, ha, customDomain, "rel-v2")
	}

	close(stopProber)
	<-proberDone
	tot := totalProbes.Load()
	succ := okProbes.Load()
	availPct := 100.0 * float64(succ) / float64(tot)
	t.Logf("Gate 2 Cutover + Control-Plane Outage Availability: %d/%d probes succeeded (%.2f%%)", succ, tot, availPct)
	if availPct < 99.0 {
		t.Fatalf("availability dropped below budget during cutover/outage: %.2f%% (%d/%d)", availPct, succ, tot)
	}

	// Reopen Forge control plane from durable state on disk
	svc2, err := control.Open(ctx, control.Options{
		DataDir:       controlDir,
		LeaseDuration: 15 * time.Second,
	})
	if err != nil {
		t.Fatalf("control.Open reopen: %v", err)
	}
	svc2.RegisterHostCA("host-prod-1", ha.RootCAPool)
	if _, err := svc2.StartWorkers(ctx, 2); err != nil {
		t.Fatalf("svc2.StartWorkers: %v", err)
	}

	// =========================================================================
	// Step 3: Attempt unhealthy rel-v3 -> confirm rel-v2 keeps serving ->
	//         rollback rel-v2 -> rel-v1 -> measure recovery time ->
	//         prove separate schema-compatibility guard + DB backup/restore!
	// =========================================================================
	relV3Bad, err := svc2.BuildAndAttestRelease(ctx, control.BuildReleaseRequest{
		TenantID:         "tenant-acme",
		ActorID:          "alice-ops",
		ProjectID:        "payments-api",
		ReleaseID:        "rel-v3-broken",
		SourceRevision:   "commit-3333-bad",
		WorkloadBinBytes: workloadBin,
		AppSchemaVersion: 1,
		MinSchemaVersion: 1,
		FailHealth:       true,
	})
	if err != nil {
		t.Fatalf("BuildAndAttestRelease v3-broken: %v", err)
	}
	jobV3, err := svc2.TriggerDeploy(ctx, control.DeployRequest{
		TenantID:  "tenant-acme",
		ActorID:   "alice-ops",
		EnvID:     "prod",
		ReleaseID: relV3Bad.ReleaseID,
	})
	if err != nil {
		t.Fatalf("TriggerDeploy v3-broken: %v", err)
	}
	waitForJobTerminal(t, svc2.App.Queue, jobV3.ID, queue.StatusFailed)

	// Confirm rel-v2 kept serving uninterrupted!
	assertServingVersionAllProtocols(t, ctx, ha, customDomain, "rel-v2")

	// Operator rollback from rel-v2 -> rel-v1
	rbStart := time.Now()
	rbJob, err := svc2.TriggerRollback(ctx, control.RollbackRequest{
		TenantID:        "tenant-acme",
		ActorID:         "alice-ops",
		EnvID:           "prod",
		TargetReleaseID: "rel-v1",
	})
	if err != nil {
		t.Fatalf("TriggerRollback v2->v1: %v", err)
	}
	waitForJobTerminal(t, svc2.App.Queue, rbJob.ID, queue.StatusCompleted)
	rbElapsed := time.Since(rbStart)
	t.Logf("Gate 2 Operator Rollback (rel-v2 -> rel-v1) elapsed recovery time: %s", rbElapsed)
	assertServingVersionAllProtocols(t, ctx, ha, customDomain, "rel-v1")

	// Capture verified online backup of v1 persistent DB BEFORE deploying schema-v2 release!
	v1BackupFile := filepath.Join(t.TempDir(), "prod-schema-v1.bak.json")
	if _, err := svc2.BackupEnvironmentData(ctx, "tenant-acme", "alice-ops", "prod", v1BackupFile); err != nil {
		t.Fatalf("BackupEnvironmentData v1: %v", err)
	}

	// Deploy rel-v4 with forward DB schema migration (schema v2, minSchema v2)
	relV4Schema2, err := svc2.BuildAndAttestRelease(ctx, control.BuildReleaseRequest{
		TenantID:         "tenant-acme",
		ActorID:          "alice-ops",
		ProjectID:        "payments-api",
		ReleaseID:        "rel-v4-schema2",
		SourceRevision:   "commit-4444-mig2",
		WorkloadBinBytes: workloadBin,
		AppSchemaVersion: 2,
		MinSchemaVersion: 2,
	})
	if err != nil {
		t.Fatalf("BuildAndAttestRelease v4-schema2: %v", err)
	}
	jobV4, err := svc2.TriggerDeploy(ctx, control.DeployRequest{
		TenantID:  "tenant-acme",
		ActorID:   "alice-ops",
		EnvID:     "prod",
		ReleaseID: relV4Schema2.ReleaseID,
	})
	if err != nil {
		t.Fatalf("TriggerDeploy v4-schema2: %v", err)
	}
	waitForJobTerminal(t, svc2.App.Queue, jobV4.ID, queue.StatusCompleted)
	assertServingVersionAllProtocols(t, ctx, ha, customDomain, "rel-v4-schema2")

	// Attempting naive code rollback from schema-v2 -> rel-v1 (schema-v1) MUST fail safely with schema incompatibility!
	blockedRB, err := svc2.TriggerRollback(ctx, control.RollbackRequest{
		TenantID:        "tenant-acme",
		ActorID:         "alice-ops",
		EnvID:           "prod",
		TargetReleaseID: "rel-v1",
	})
	if err != nil {
		t.Fatalf("TriggerRollback blockedRB: %v", err)
	}
	failedRB := waitForJobTerminal(t, svc2.App.Queue, blockedRB.ID, queue.StatusFailed)
	if !strings.Contains(failedRB.LastError, "schema") {
		t.Fatalf("expected schema incompatibility error on rollback, got %q", failedRB.LastError)
	}
	// Restore schema-v1 backup via separate persistent-data recovery workflow, THEN roll back cleanly!
	if err := svc2.RestoreEnvironmentData(ctx, "tenant-acme", "alice-ops", "prod", v1BackupFile, 1); err != nil {
		t.Fatalf("RestoreEnvironmentData: %v", err)
	}
	safeRB, err := svc2.TriggerRollback(ctx, control.RollbackRequest{
		TenantID:        "tenant-acme",
		ActorID:         "alice-ops",
		EnvID:           "prod",
		TargetReleaseID: "rel-v1",
	})
	if err != nil {
		t.Fatalf("TriggerRollback post-restore: %v", err)
	}
	waitForJobTerminal(t, svc2.App.Queue, safeRB.ID, queue.StatusCompleted)
	assertServingVersionAllProtocols(t, ctx, ha, customDomain, "rel-v1")

	if err := svc2.Shutdown(ctx); err != nil {
		t.Fatalf("svc2.Shutdown: %v", err)
	}

	// =========================================================================
	// Step 4: Race two operations against same env (ConflictReject), interrupt
	//         worker AFTER remote cutover side effect before result is recorded,
	//         recover operation without duplicate cutover, and exercise late
	//         reports from a stale worker (ErrLeaseLost + ErrStaleEpoch)!
	// =========================================================================
	svcCrash, err := control.Open(ctx, control.Options{
		DataDir:       controlDir,
		LeaseDuration: 15 * time.Second,
		FaultAfterActivate: func(_, _, _ string) error {
			return errors.New("worker crashed after HostAgent.ActivateCutover succeeded")
		},
	})
	if err != nil {
		t.Fatalf("control.Open svcCrash: %v", err)
	}
	svcCrash.RegisterHostCA("host-prod-1", ha.RootCAPool)

	// Race two deployments against "prod" before workers start: first succeeds, second rejected by ResourceKey conflict!
	raceJob1, err := svcCrash.TriggerDeploy(ctx, control.DeployRequest{
		TenantID:  "tenant-acme",
		ActorID:   "alice-ops",
		EnvID:     "prod",
		ReleaseID: "rel-v2",
	})
	if err != nil {
		t.Fatalf("raceJob1 TriggerDeploy: %v", err)
	}
	if _, raceErr := svcCrash.TriggerDeploy(ctx, control.DeployRequest{
		TenantID:  "tenant-acme",
		ActorID:   "alice-ops",
		EnvID:     "prod",
		ReleaseID: "rel-v1",
	}); !errors.Is(raceErr, queue.ErrConflictingJob) {
		t.Fatalf("expected ErrConflictingJob on concurrent deployment to same env, got %v", raceErr)
	}

	// Execute raceJob1: remote host switches to rel-v2, then worker crashes BEFORE CompleteExternalEffect!
	_, _ = svcCrash.App.Queue.ProcessNext(ctx)
	interruptedJob, ok := svcCrash.App.Queue.Get(raceJob1.ID)
	if !ok || interruptedJob.Status != queue.StatusUncertain {
		t.Fatalf("expected StatusUncertain after worker interruption post-cutover, got %+v ok=%v", interruptedJob, ok)
	}
	staleEpoch := interruptedJob.ResourceEpoch
	staleLeaseEpoch := interruptedJob.LeaseEpoch
	staleToken := "lease_expired_stale_worker"
	_ = svcCrash.Shutdown(ctx)

	// Reopen healthy Forge control plane and reconcile StatusUncertain against live HostAgent!
	svcRecovered, err := control.Open(ctx, control.Options{
		DataDir:       controlDir,
		LeaseDuration: 15 * time.Second,
	})
	if err != nil {
		t.Fatalf("control.Open svcRecovered: %v", err)
	}
	defer func() { _ = svcRecovered.Shutdown(ctx) }()
	svcRecovered.RegisterHostCA("host-prod-1", ha.RootCAPool)

	reconciledCnt, err := svcRecovered.ReconcileUncertain(ctx)
	if err != nil || reconciledCnt != 1 {
		t.Fatalf("expected 1 reconciled uncertain job, got %d err=%v", reconciledCnt, err)
	}
	stagesAfterRec, cutoversAfterRec := svcRecovered.CallCounters()
	if stagesAfterRec != 0 || cutoversAfterRec != 0 {
		t.Fatalf("IDEMPOTENCY FAILURE: reconciliation re-ran stage=%d cutover=%d instead of reconciling observed state!", stagesAfterRec, cutoversAfterRec)
	}
	reconciledJob, _ := svcRecovered.App.Queue.Get(raceJob1.ID)
	if reconciledJob.Status != queue.StatusCompleted {
		t.Fatalf("expected StatusCompleted after reconciliation, got %s", reconciledJob.Status)
	}

	// Advance resource epoch with one more clean operation (rollback rel-v2 -> rel-v1) so host epoch > staleEpoch,
	// then exercise late report from the stale worker against BOTH queue and remote HostAgent!
	if _, err := svcRecovered.StartWorkers(ctx, 1); err != nil {
		t.Fatalf("svcRecovered.StartWorkers: %v", err)
	}
	finalRB, err := svcRecovered.TriggerRollback(ctx, control.RollbackRequest{
		TenantID:        "tenant-acme",
		ActorID:         "alice-ops",
		EnvID:           "prod",
		TargetReleaseID: "rel-v1",
	})
	if err != nil {
		t.Fatalf("finalRB TriggerRollback: %v", err)
	}
	waitForJobTerminal(t, svcRecovered.App.Queue, finalRB.ID, queue.StatusCompleted)

	// Late report 1: stale worker attempts CompleteExternalEffectWithLease on Queue -> ErrLeaseLost!
	lateQueueErr := svcRecovered.App.Queue.CompleteExternalEffectWithLease(
		ctx, raceJob1.ID, staleLeaseEpoch, staleToken, "host.activate_cutover", "release:rel-v2", nil,
	)
	if !errors.Is(lateQueueErr, queue.ErrLeaseLost) {
		t.Fatalf("expected ErrLeaseLost on late report to queue, got %v", lateQueueErr)
	}

	// Late report 2: stale worker attempts direct ActivateCutover RPC to HostAgent with outdated epoch -> ErrStaleEpoch!
	lateRPCErr := svcRecovered.SimulateStaleWorkerCutoverRPC(ctx, "tenant-acme", "prod", "rel-v2", staleEpoch)
	if !errors.Is(lateRPCErr, rpc.ErrStaleEpoch) {
		t.Fatalf("expected rpc.ErrStaleEpoch from HostAgent epoch fence, got %v", lateRPCErr)
	}

	// Final verification: live serving release, host observed state, and journal audit history all agree on rel-v1!
	assertServingVersionAllProtocols(t, ctx, ha, customDomain, "rel-v1")
	obs, err := svcRecovered.InspectRemoteEnvironment(ctx, "tenant-acme", "prod")
	if err != nil || obs.ActiveReleaseID != "rel-v1" {
		t.Fatalf("expected observed host state rel-v1, got %+v err=%v", obs, err)
	}
	for _, logLine := range obs.RecentLogs {
		if strings.Contains(logLine, "sk_live_ultra_sensitive_778899") {
			t.Fatalf("SECURITY FAILURE: runtime secret leaked into surfaced logs: %q", logLine)
		}
	}
	audits, err := svcRecovered.AuditHistory(ctx, "prod")
	if err != nil || len(audits) < 6 {
		t.Fatalf("expected rich correlated audit history for env 'prod', got %d entries (err=%v)", len(audits), err)
	}
}

func waitForJobTerminal(t *testing.T, q *queue.Queue, jobID string, want queue.JobStatus) queue.Job {
	t.Helper()
	deadline := time.Now().Add(25 * time.Second)
	for time.Now().Before(deadline) {
		j, ok := q.Get(jobID)
		if ok && (j.Status == queue.StatusCompleted || j.Status == queue.StatusFailed || j.Status == queue.StatusCancelled) {
			if j.Status != want {
				t.Fatalf("job %s reached terminal status %s (want %s): lastError=%s", jobID, j.Status, want, j.LastError)
			}
			return j
		}
		time.Sleep(20 * time.Millisecond)
	}
	j, _ := q.Get(jobID)
	t.Fatalf("timed out waiting for job %s to reach %s (current=%s err=%s)", jobID, want, j.Status, j.LastError)
	return queue.Job{}
}

func assertServingVersionAllProtocols(t *testing.T, ctx context.Context, ha *agent.HostAgent, domain, wantVersion string) {
	t.Helper()

	// 1. HTTP edge check
	httpReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+ha.HTTPAddr+"/version", nil)
	httpReq.Host = domain
	httpResp, err := http.DefaultClient.Do(httpReq)
	if err != nil {
		t.Fatalf("HTTP GET /version failed: %v", err)
	}
	var vBody map[string]any
	_ = json.NewDecoder(httpResp.Body).Decode(&vBody)
	_ = httpResp.Body.Close()
	if got, _ := vBody["version"].(string); got != wantVersion {
		t.Fatalf("HTTP serving version=%q, want %q", got, wantVersion)
	}

	// 2. HTTPS TLS custom-domain SNI check
	tlsCli := &http.Client{
		Timeout: 2 * time.Second,
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{
				RootCAs:    ha.RootCAPool,
				ServerName: domain,
				MinVersion: tls.VersionTLS12,
			},
		},
	}
	httpsReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, "https://"+ha.HTTPSAddr+"/version", nil)
	httpsReq.Host = domain
	httpsResp, err := tlsCli.Do(httpsReq)
	if err != nil {
		t.Fatalf("HTTPS GET /version (SNI=%s) failed: %v", domain, err)
	}
	var tlsBody map[string]any
	_ = json.NewDecoder(httpsResp.Body).Decode(&tlsBody)
	_ = httpsResp.Body.Close()
	if got, _ := tlsBody["version"].(string); got != wantVersion {
		t.Fatalf("HTTPS TLS serving version=%q, want %q", got, wantVersion)
	}

	// 3. WebSocket upgrade through edge proxy
	wsCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	wsCfg := rawws.DefaultClientConfig()
	wsCfg.Headers = http.Header{"Host": []string{domain}}
	wsCli, err := rawws.Dial(wsCtx, "ws://"+ha.HTTPAddr+"/ws", wsCfg)
	if err != nil {
		t.Fatalf("WS Dial through edge proxy failed: %v", err)
	}
	wsEnv, err := wsCli.Call(wsCtx, "ping", map[string]string{"check": "edge"})
	_ = wsCli.Close(rawws.CloseNormalClosure, "done")
	if err != nil || !strings.Contains(string(wsEnv.Payload), wantVersion) {
		t.Fatalf("WS ping mismatch: payload=%s err=%v (want %s)", string(wsEnv.Payload), err, wantVersion)
	}

	// 4. L4 TCP edge port forwarder
	tcpCfg := rawtcp.DefaultClientConfig(ha.TCPEdgeAddr)
	tcpCfg.AllowInsecurePlaintext = true
	tcpCli, err := rawtcp.NewClient(tcpCfg)
	if err != nil {
		t.Fatalf("TCP client init: %v", err)
	}
	var tcpOut map[string]any
	_, err = tcpCli.CallJSON(wsCtx, "status", map[string]string{}, &tcpOut)
	_ = tcpCli.Close()
	if err != nil || tcpOut["version"] != wantVersion {
		t.Fatalf("TCP edge serving version=%v err=%v, want %q", tcpOut["version"], err, wantVersion)
	}

	// 5. L4 UDP edge datagram forwarder
	udpCfg := rawudp.DefaultClientConfig(ha.UDPEdgeAddr)
	udpCli, err := rawudp.NewClient(udpCfg)
	if err != nil {
		t.Fatalf("UDP client init: %v", err)
	}
	var udpOut map[string]any
	_, err = udpCli.CallJSON(wsCtx, "ping", map[string]string{}, &udpOut)
	_ = udpCli.Close()
	if err != nil || udpOut["version"] != wantVersion {
		t.Fatalf("UDP edge serving version=%v err=%v, want %q", udpOut["version"], err, wantVersion)
	}
}

func writeWorkloadState(t *testing.T, httpAddr, domain, key, value string) {
	t.Helper()
	raw, _ := json.Marshal(map[string]string{"key": key, "value": value})
	req, _ := http.NewRequest(http.MethodPost, "http://"+httpAddr+"/state", bytes.NewReader(raw))
	req.Host = domain
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST /state: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /state status=%d", resp.StatusCode)
	}
}

func readWorkloadState(t *testing.T, httpAddr, domain, key string) string {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, "http://"+httpAddr+"/state?key="+key, nil)
	req.Host = domain
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET /state: %v", err)
	}
	var body struct {
		Value string `json:"value"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&body)
	_ = resp.Body.Close()
	return body.Value
}
