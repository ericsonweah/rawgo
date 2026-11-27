package control_test

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/control"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/profiles"
)

// TestDisposableSSHDCronAndReleaseTaskFencedNonRootSecretScrubTimeoutE2E exercises on a live
// disposable linux/amd64 OpenSSH target (`rf-sshd-vps:local` enrolled via `run-authorized-hostinger-cutover.sh`):
//  1. Non-root `rawxapp` (`uid > 0`, `AllowRootFixture: false`) privilege drop inside `rpcRunReleaseTask`
//     for both `RunOneOffReleaseTask` and `TriggerWorkloadCronJob` even when `rawxforge-agent` runs as `root`.
//  2. In-memory Vault secret injection (`APP_SECRET`) with 100% plaintext secret scrubbing (`[REDACTED]`)
//     across `ReleaseTaskRecord.Output`, `WorkloadCronJobRecord.LastOutput`, `RecentRuns`, and audit logs.
//  3. Monotonic single-runner `CronDispatcher` lease fencing (`ClaimSlot` rejects duplicate concurrent
//     executions on the same `scheduledSlot`, and advances `LastFencingToken` monotonically on subsequent slots).
//  4. Process-group timeout `SIGKILL` (`TimeoutSec: 2` on `/bin/sleep 30`) terminating hung one-off tasks
//     and hung cron runs cleanly (`TimedOut: true`) with zero orphaned `sleep 30` child processes on Linux
//     and 100% survival of the serving `rawxapp` TLS 1.3 SNI workload!
func TestDisposableSSHDCronAndReleaseTaskFencedNonRootSecretScrubTimeoutE2E(t *testing.T) {
	for _, bin := range []string{"docker", "ssh-keygen", "ssh"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s not installed; skipping OpenSSH cron & release task E2E", bin)
		}
	}
	if err := exec.Command("docker", "image", "inspect", "rf-sshd-vps:local").Run(); err != nil {
		t.Skip("rf-sshd-vps:local image not present; skipping OpenSSH cron & release task E2E")
	}

	ctx := context.Background()
	baseDir := t.TempDir()
	dataDir := filepath.Join(baseDir, "cron-task-control-data")
	kitDir := filepath.Join(baseDir, "cron-task-kit")

	appRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve appRoot: %v", err)
	}
	rawgoRoot, err := filepath.Abs(filepath.Join(appRoot, "..", ".."))
	if err != nil {
		t.Fatalf("resolve rawgoRoot: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-cron-cli")
	buildCmd := exec.CommandContext(ctx, "go", "build", "-o", cliBin, "./cmd/rawxforge")
	buildCmd.Dir = appRoot
	if out, berr := buildCmd.CombinedOutput(); berr != nil {
		t.Fatalf("go build rawxforge CLI: %v\n%s", berr, string(out))
	}

	const hostID = "srv_sshd_cron_task_01"
	const appDomain = "crontask.fenced.pilot.internal"
	const vaultSecretVal = "sk_live_TopSecretVaultMaterial_99887766"

	if out, err := exec.CommandContext(ctx, cliBin,
		"pilot-kit",
		"--app-root", appRoot,
		"--data-dir", dataDir,
		"--out", kitDir,
		"--server-id", hostID,
		"--name", "sshd-cron-task-01",
		"--arch", "amd64",
		"--pilot-domain", appDomain,
	).CombinedOutput(); err != nil {
		t.Fatalf("pilot-kit failed: %v\n%s", err, string(out))
	}

	preflightOut, err := exec.CommandContext(ctx, cliBin, "pilot-preflight", "--kit", kitDir).CombinedOutput()
	if err != nil || !strings.Contains(string(preflightOut), `"ok": true`) {
		t.Fatalf("pilot-preflight failed: %v\n%s", err, string(preflightOut))
	}

	sshDir := filepath.Join(baseDir, "ephemeral-ssh")
	_ = os.MkdirAll(sshDir, 0o700)
	keyPath := filepath.Join(sshDir, "id_ed25519")
	if out, err := exec.Command("ssh-keygen", "-t", "ed25519", "-N", "", "-f", keyPath, "-q").CombinedOutput(); err != nil {
		t.Fatalf("ssh-keygen: %v (%s)", err, string(out))
	}
	pubKeyBytes, _ := os.ReadFile(keyPath + ".pub")
	knownHostsPath := filepath.Join(sshDir, "known_hosts")

	cname := fmt.Sprintf("rf-sshd-crontask-%d", time.Now().UnixNano()%100000)
	sshPort := reserveFreeLocalTCPPort(t)
	rpcPort := reserveFreeLocalTCPPort(t)
	httpPort := reserveFreeLocalTCPPort(t)
	httpsPort := reserveFreeLocalTCPPort(t)

	if out, err := exec.Command("docker",
		"run", "-d", "--name", cname,
		"--tmpfs", "/var/lib/rawxforge:rw,exec,size=512m",
		"--tmpfs", "/etc/rawxforge:rw,size=8m",
		"--tmpfs", "/tmp:rw,exec,size=256m",
		"--tmpfs", "/var/log:rw,size=64m",
		"--tmpfs", "/home:rw,exec,size=64m",
		"--tmpfs", "/root:rw,exec,mode=0700,size=128m",
		"--tmpfs", "/run/sshd:rw,mode=0755,size=8m",
		"-p", fmt.Sprintf("127.0.0.1:%d:22", sshPort),
		"-p", fmt.Sprintf("127.0.0.1:%d:9443", rpcPort),
		"-p", fmt.Sprintf("127.0.0.1:%d:80", httpPort),
		"-p", fmt.Sprintf("127.0.0.1:%d:443", httpsPort),
		"rf-sshd-vps:local",
		"/usr/sbin/sshd", "-D", "-e",
		"-o", "PermitRootLogin=prohibit-password",
		"-o", "PubkeyAuthentication=yes",
		"-o", "PasswordAuthentication=no",
	).CombinedOutput(); err != nil {
		t.Fatalf("docker run %s: %v\n%s", cname, err, string(out))
	}
	t.Cleanup(func() {
		_ = exec.Command("docker", "rm", "-f", cname).Run()
	})

	authBootstrap := fmt.Sprintf(
		"mkdir -p /root/.ssh && chmod 700 /root/.ssh && printf '%%s\\n' %q >/root/.ssh/authorized_keys && chmod 600 /root/.ssh/authorized_keys",
		strings.TrimSpace(string(pubKeyBytes)),
	)
	if out, err := exec.CommandContext(ctx, "docker", "exec", cname, "sh", "-c", authBootstrap).CombinedOutput(); err != nil {
		t.Fatalf("authorize ssh key: %v (%s)", err, string(out))
	}
	for time.Now().Before(time.Now().Add(12 * time.Second)) {
		if c, derr := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", sshPort), 300*time.Millisecond); derr == nil {
			_ = c.Close()
			break
		}
		time.Sleep(100 * time.Millisecond)
	}

	cutoverCmd := exec.CommandContext(ctx, "bash", filepath.Join(kitDir, "run-authorized-hostinger-cutover.sh"))
	cutoverCmd.Env = append(os.Environ(),
		"HOSTINGER_VPS_SSH=root@127.0.0.1",
		fmt.Sprintf("HOSTINGER_SSH_PORT=%d", sshPort),
		"HOSTINGER_SSH_KEY="+keyPath,
		"HOSTINGER_KNOWN_HOSTS="+knownHostsPath,
		"RAWXFORGE_AGENT_DST=/var/lib/rawxforge/bin/rawxforge-agent",
	)
	if out, err := cutoverCmd.CombinedOutput(); err != nil {
		t.Fatalf("cutover failed: %v\n%s", err, string(out))
	}

	secRaw, _ := os.ReadFile(filepath.Join(kitDir, "operator-enrollment-secret.json"))
	var tokDoc struct {
		RawBearerToken string `json:"raw_bearer_token"`
	}
	_ = json.Unmarshal(secRaw, &tokDoc)
	certRaw, _ := os.ReadFile(filepath.Join(kitDir, "pinned-agent-cert.pem"))
	certPEM := strings.TrimSpace(string(certRaw))

	svc, err := control.New(control.Options{
		AppRoot:            appRoot,
		RawGoRoot:          rawgoRoot,
		DataDir:            dataDir,
		HTTPAddr:           "127.0.0.1:0",
		BootstrapToken:     "rfboot_cron_task_0123456789abcdef",
		AllowLocalFixtures: true,
	})
	if err != nil {
		t.Fatalf("control.New: %v", err)
	}
	if err := svc.Start(ctx); err != nil {
		t.Fatalf("svc.Start: %v", err)
	}
	defer func() { _ = svc.Shutdown(context.Background()) }()

	admin, _, err := svc.BootstrapFirstAdmin(
		ctx,
		"rfboot_cron_task_0123456789abcdef",
		"cron-ops@firstprinciplelab.test",
		"Fenced Cron & Task Architect",
		"FirstPrinciple#2026!",
		"Bootstrap Org",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}
	org, err := svc.CreateOrganization(ctx, admin, "First Principle Fenced Cron & Task Lab", "cron-ops@firstprinciplelab.test", "scale")
	if err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}

	srv, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "sshd-cron-task-01", "us-east", fmt.Sprintf("127.0.0.1:%d", rpcPort), tokDoc.RawBearerToken, certPEM)
	if err != nil || srv.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer: %+v err=%v", srv, err)
	}

	repoDir := filepath.Join(baseDir, "rawnode-crontask-repo")
	v1SHA, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", repoDir, svc.HostEnvironment())
	if err != nil {
		t.Fatalf("MaterializeRepresentativeRepo: %v", err)
	}

	proj, _ := svc.CreateProject(ctx, admin, org.OrgID, "Fenced Cron & Release Tasks", "Non-root + Vault Scrub + Timeout Kill")
	repoRec, _ := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", "CronTask RawNode", "fpl/crontask-rawnode", repoDir, "main", "", "", false)
	svcRec, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "crontask-rawnode-api",
		Framework: domain.FrameworkRawNode, CompositionMode: "mvc", RepoID: repoRec.RepoID, Branch: "main",
	})
	envRec, err := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: svcRec.ServiceID, ServerID: srv.ServerID,
		Name: "CronTask Prod", Kind: "production", Domain: appDomain, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})
	if err != nil {
		t.Fatalf("CreateEnvironment: %v", err)
	}

	// Store sensitive Vault secret scoped to the environment
	if _, err := svc.PutEnvSecret(ctx, admin, org.OrgID, envRec.EnvID, "APP_SECRET", vaultSecretVal); err != nil {
		t.Fatalf("PutEnvSecret: %v", err)
	}

	opV1, err := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{OrgID: org.OrgID, EnvID: envRec.EnvID, CommitSHA: v1SHA})
	if err != nil {
		t.Fatalf("TriggerDeployment: %v", err)
	}
	wctx, cancel := context.WithTimeout(ctx, 180*time.Second)
	doneV1, err := svc.WaitForOperation(wctx, org.OrgID, opV1.OperationID)
	cancel()
	if err != nil || doneV1.State != domain.OpSucceeded {
		t.Fatalf("v1 deploy failed: %+v err=%v", doneV1, err)
	}

	autoRenew := true
	tlsRec, err := svc.IssueDomainTLSWithOptions(ctx, admin, control.IssueDomainTLSInput{
		OrgID: org.OrgID, EnvID: envRec.EnvID, Domain: appDomain, IssuerMode: "acme_local_ca", ChallengeType: "dns-01", AutoRenew: &autoRenew,
	})
	if err != nil || tlsRec.Status != "active" {
		t.Fatalf("IssueDomainTLSWithOptions: %+v err=%v", tlsRec, err)
	}

	checkHTTPSHealthy := func() {
		t.Helper()
		httpsCli := &http.Client{
			Timeout: 6 * time.Second,
			Transport: &http.Transport{
				DisableKeepAlives: true,
				TLSClientConfig: &tls.Config{
					MinVersion:         tls.VersionTLS13,
					ServerName:         appDomain,
					InsecureSkipVerify: true,
				},
			},
		}
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("https://127.0.0.1:%d/healthz", httpsPort), nil)
		req.Host = appDomain
		resp, herr := httpsCli.Do(req)
		if herr != nil {
			t.Fatalf("HTTPS /healthz failed: %v", herr)
		}
		b, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK || !strings.Contains(string(b), `"v1.0.0"`) {
			t.Fatalf("expected 200 OK v1.0.0 over TLS 1.3 SNI, got %d %s", resp.StatusCode, string(b))
		}
	}
	checkHTTPSHealthy()

	// 1. One-Off Release Task: Verify non-root `rawxapp` privilege drop (`uid > 0`, never root!)
	idTask, err := svc.RunOneOffReleaseTask(ctx, admin, control.RunReleaseTaskInput{
		OrgID:      org.OrgID,
		EnvID:      envRec.EnvID,
		Command:    "/usr/bin/id",
		TimeoutSec: 10,
	})
	if err != nil || idTask.Status != "succeeded" || idTask.ExitCode != 0 {
		t.Fatalf("RunOneOffReleaseTask(/usr/bin/id) failed: %+v err=%v", idTask, err)
	}
	if !strings.Contains(idTask.Output, "(rawxapp)") || strings.Contains(idTask.Output, "uid=0") {
		t.Fatalf("expected non-root rawxapp execution in release task, got output=%q", idTask.Output)
	}

	// 2. One-Off Release Task: Verify in-memory Vault secret injection + 100% plaintext scrubbing!
	envTask, err := svc.RunOneOffReleaseTask(ctx, admin, control.RunReleaseTaskInput{
		OrgID:      org.OrgID,
		EnvID:      envRec.EnvID,
		Command:    "/usr/bin/env",
		TimeoutSec: 10,
	})
	if err != nil || envTask.Status != "succeeded" {
		t.Fatalf("RunOneOffReleaseTask(/usr/bin/env) failed: %+v err=%v", envTask, err)
	}
	if !strings.Contains(envTask.Output, "APP_SECRET=[REDACTED]") || strings.Contains(envTask.Output, vaultSecretVal) {
		t.Fatalf("expected APP_SECRET=[REDACTED] with zero plaintext leak, got output:\n%s", envTask.Output)
	}

	// 3. Scheduled Workload Cron: Verify monotonic single-runner slot fencing + non-root + secret scrubbing!
	cronJob, err := svc.UpsertWorkloadCronJob(ctx, admin, control.UpsertWorkloadCronJobInput{
		OrgID:      org.OrgID,
		EnvID:      envRec.EnvID,
		Name:       "nightly-ledger-reconcile",
		Expression: "*/5 * * * *",
		TimeZone:   "UTC",
		Command:    "/usr/bin/env",
		TimeoutSec: 10,
		Enabled:    true,
	})
	if err != nil {
		t.Fatalf("UpsertWorkloadCronJob: %v", err)
	}

	slot1 := time.Date(2026, 11, 24, 2, 0, 0, 0, time.UTC)
	var wg sync.WaitGroup
	wg.Add(2)
	var r1, r2 domain.WorkloadCronJobRecord
	var e1, e2 error
	go func() {
		defer wg.Done()
		r1, e1 = svc.TriggerWorkloadCronJob(ctx, admin, org.OrgID, cronJob.CronJobID, slot1)
	}()
	go func() {
		defer wg.Done()
		r2, e2 = svc.TriggerWorkloadCronJob(ctx, admin, org.OrgID, cronJob.CronJobID, slot1)
	}()
	wg.Wait()
	if e1 != nil || e2 != nil {
		t.Fatalf("concurrent TriggerWorkloadCronJob(slot1) errors: e1=%v e2=%v", e1, e2)
	}

	jobsAfterSlot1 := svc.ListOrgWorkloadCronJobs(ctx, org.OrgID)
	if len(jobsAfterSlot1) != 1 {
		t.Fatalf("expected 1 cron job record, got %d", len(jobsAfterSlot1))
	}
	gotCron1 := jobsAfterSlot1[0]
	if len(gotCron1.RecentRuns) != 1 || gotCron1.LastFencingToken != 1 || gotCron1.LastStatus != "succeeded" {
		t.Fatalf("expected single-runner fencing (exactly 1 run & token=1) on concurrent slot1, got %+v (r1=%+v r2=%+v)", gotCron1, r1, r2)
	}
	if !strings.Contains(gotCron1.LastOutput, "RAWGO_CRON_FENCING_TOKEN=1") ||
		!strings.Contains(gotCron1.LastOutput, "USER=rawxapp") ||
		!strings.Contains(gotCron1.LastOutput, "APP_SECRET=[REDACTED]") ||
		strings.Contains(gotCron1.LastOutput, vaultSecretVal) {
		t.Fatalf("unexpected cron slot1 output (non-root / fence / redaction): %q", gotCron1.LastOutput)
	}

	// Trigger next slot -> FencingToken MUST advance monotonically to 2!
	slot2 := slot1.Add(5 * time.Minute)
	gotCron2, err := svc.TriggerWorkloadCronJob(ctx, admin, org.OrgID, cronJob.CronJobID, slot2)
	if err != nil || gotCron2.LastFencingToken != 2 || len(gotCron2.RecentRuns) != 2 || !strings.Contains(gotCron2.LastOutput, "RAWGO_CRON_FENCING_TOKEN=2") {
		t.Fatalf("expected monotonic FencingToken=2 on slot2, got %+v err=%v", gotCron2, err)
	}

	// 4. Process-group timeout `SIGKILL` (`TimeoutSec: 2` on `/bin/sleep 30`) -> TimedOut=true & zero orphans!
	startHang := time.Now()
	hungTask, err := svc.RunOneOffReleaseTask(ctx, admin, control.RunReleaseTaskInput{
		OrgID:      org.OrgID,
		EnvID:      envRec.EnvID,
		Command:    "/bin/sleep",
		Args:       []string{"30"},
		TimeoutSec: 2,
	})
	elapsedHang := time.Since(startHang)
	if err != nil {
		t.Fatalf("RunOneOffReleaseTask(sleep 30, timeout=2s) returned unexpected RPC error: %v", err)
	}
	if !hungTask.TimedOut || hungTask.Status != "timed_out" || elapsedHang > 10*time.Second {
		t.Fatalf("expected TimedOut=true status=timed_out within ~2.4s, got elapsed=%s rec=%+v", elapsedHang, hungTask)
	}

	hungCronDef, err := svc.UpsertWorkloadCronJob(ctx, admin, control.UpsertWorkloadCronJobInput{
		OrgID:      org.OrgID,
		EnvID:      envRec.EnvID,
		Name:       "hung-cron-watchdog-drill",
		Expression: "*/15 * * * *",
		TimeZone:   "UTC",
		Command:    "/bin/sleep",
		Args:       []string{"30"},
		TimeoutSec: 2,
		Enabled:    true,
	})
	if err != nil {
		t.Fatalf("UpsertWorkloadCronJob(hung): %v", err)
	}
	hungCronRes, err := svc.TriggerWorkloadCronJob(ctx, admin, org.OrgID, hungCronDef.CronJobID, slot2.Add(15*time.Minute))
	if err != nil || !hungCronRes.LastTimedOut || hungCronRes.LastStatus != "failed" {
		t.Fatalf("expected hung cron job to record LastTimedOut=true LastStatus=failed, got %+v err=%v", hungCronRes, err)
	}

	// Verify ZERO orphaned `sleep 30` processes remain inside the Linux OpenSSH container!
	time.Sleep(150 * time.Millisecond)
	orphanOut, _ := exec.CommandContext(ctx, "docker", "exec", cname, "sh", "-lc", "ps -eo pid=,user=,args= | grep '[s]leep 30' || true").CombinedOutput()
	if strings.TrimSpace(string(orphanOut)) != "" {
		t.Fatalf("expected zero orphaned 'sleep 30' processes after process-group SIGKILL, found:\n%s", string(orphanOut))
	}

	// Verify audit ledger has 0 occurrences of vaultSecretVal!
	snap, _, err := svc.ExportControlPlaneSnapshot(ctx, admin, "CronTaskScrubCheckPassphrase!")
	if err != nil {
		t.Fatalf("ExportControlPlaneSnapshot: %v", err)
	}
	if strings.Contains(string(snap), vaultSecretVal) {
		t.Fatalf("plaintext Vault secret leaked into snapshot bytes!")
	}

	// Verify live RawNode TLS 1.3 SNI workload survived 100% intact!
	checkHTTPSHealthy()

	t.Logf("SSHD_CRON_RELEASE_TASK_FENCED_PASS: rawxapp non-root uid verified, Vault secret 100%% scrubbed, concurrent slot fenced (tokens 1->2), 2s timeout killed sleep 30 with 0 orphans")
}
