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
	"sync/atomic"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/control"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/profiles"
)

// TestDisposableSSHDFullStackRFDRRestoreLiveWorkloadReconciliationAndRolloutE2E verifies on a
// disposable linux/amd64 OpenSSH target (`rf-sshd-vps:local` enrolled via `pilot-kit` +
// `run-authorized-hostinger-cutover.sh`):
//  1. Deploying stateful non-root `rawxapp` `RawNode` `v1.0.0` behind RFC 8555 `http-01` ACME TLS 1.3 SNI,
//     sealing `APP_SECRET` in Vault, provisioning an AES-256-GCM encrypted SQLite backing service,
//     recording a Wave 74 Schema `v78` `BulirschStoer` (520th) plan, and writing `/items` state.
//  2. Exporting an AES-256-GCM encrypted `.rfdr` snapshot, verifying wrong-passphrase tampering fails
//     closed, then shutting down `svc1` and completely wiping `dataDir1` while continuous TLS 1.3 SNI
//     probes prove the Linux workload serves uninterrupted (`0` errors) during total control-plane loss.
//  3. Restoring `.rfdr` via `rawxforge snapshot-restore` into a clean `dataDir2`, booting a fresh
//     `svc2`, authenticating admin, verifying Schema `v78` records + zero-drift host reconciliation
//     (`RunOrgDriftReconciliation`), and executing a live `v1.0.0 -> v2.0.0` rollout with restored
//     Vault secrets, preserved `/items` data, and `0` dropped TLS 1.3 requests!
func TestDisposableSSHDFullStackRFDRRestoreLiveWorkloadReconciliationAndRolloutE2E(t *testing.T) {
	for _, bin := range []string{"docker", "ssh-keygen", "ssh"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s not installed; skipping OpenSSH full-stack .rfdr restore & rollout E2E", bin)
		}
	}
	if err := exec.Command("docker", "image", "inspect", "rf-sshd-vps:local").Run(); err != nil {
		t.Skip("rf-sshd-vps:local image not present; skipping OpenSSH full-stack .rfdr restore & rollout E2E")
	}

	ctx := context.Background()
	baseDir := t.TempDir()
	dataDir1 := filepath.Join(baseDir, "rfdr-primary-control-data")
	dataDir2 := filepath.Join(baseDir, "rfdr-restored-control-data")
	kitDir := filepath.Join(baseDir, "rfdr-pilot-kit")
	rfdrFile := filepath.Join(baseDir, "control-plane-v78.rfdr")

	appRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve appRoot: %v", err)
	}
	rawgoRoot, err := filepath.Abs(filepath.Join(appRoot, "..", ".."))
	if err != nil {
		t.Fatalf("resolve rawgoRoot: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-rfdr-cli")
	buildCmd := exec.CommandContext(ctx, "go", "build", "-o", cliBin, "./cmd/rawxforge")
	buildCmd.Dir = appRoot
	if out, berr := buildCmd.CombinedOutput(); berr != nil {
		t.Fatalf("go build rawxforge CLI: %v\n%s", berr, string(out))
	}

	const hostID = "srv_sshd_rfdr_restore_01"
	const prodDomain = "app.rfdrrestore.pilot.internal"
	const vaultSecret = "rfdr_vault_master_survives_wipe_wave74"
	const drPassphrase = "Wave74#FullStackRFDRPassphrase2026!"

	if out, err := exec.CommandContext(ctx, cliBin,
		"pilot-kit",
		"--app-root", appRoot,
		"--data-dir", dataDir1,
		"--out", kitDir,
		"--server-id", hostID,
		"--name", "sshd-rfdr-restore-01",
		"--arch", "amd64",
		"--pilot-domain", prodDomain,
	).CombinedOutput(); err != nil {
		t.Fatalf("pilot-kit failed: %v\n%s", err, string(out))
	}
	if preflightOut, err := exec.CommandContext(ctx, cliBin, "pilot-preflight", "--kit", kitDir).CombinedOutput(); err != nil || !strings.Contains(string(preflightOut), `"ok": true`) {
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

	cname := fmt.Sprintf("rf-sshd-rfdr-%d", time.Now().UnixNano()%100000)
	sshPort := reserveFreeLocalTCPPort(t)
	rpcPort := reserveFreeLocalTCPPort(t)
	httpPort := reserveFreeLocalTCPPort(t)
	httpsPort := reserveFreeLocalTCPPort(t)
	legacyHTTP := reserveFreeLocalTCPPort(t)
	legacyHTTPS := reserveFreeLocalTCPPort(t)

	if out, err := exec.Command("docker",
		"run", "-d", "--name", cname,
		"--tmpfs", "/var/lib/rawxforge:rw,exec,size=512m",
		"--tmpfs", "/etc/rawxforge:rw,size=8m",
		"--tmpfs", "/tmp:rw,exec,size=256m",
		"--tmpfs", "/var/log:rw,size=64m",
		"--tmpfs", "/home:rw,exec,size=256m",
		"--tmpfs", "/root:rw,exec,mode=0700,size=128m",
		"--tmpfs", "/run/sshd:rw,mode=0755,size=8m",
		"-p", fmt.Sprintf("127.0.0.1:%d:22", sshPort),
		"-p", fmt.Sprintf("127.0.0.1:%d:9443", rpcPort),
		"-p", fmt.Sprintf("127.0.0.1:%d:80", legacyHTTP),
		"-p", fmt.Sprintf("127.0.0.1:%d:443", legacyHTTPS),
		"-p", fmt.Sprintf("127.0.0.1:%d:%d", httpPort, httpPort),
		"-p", fmt.Sprintf("127.0.0.1:%d:%d", httpsPort, httpsPort),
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

	rebindScript := fmt.Sprintf(`set -e
python3 -c '
import json
p = "/etc/rawxforge/agent.json"
d = json.load(open(p))
d["http_listen"] = "0.0.0.0:%d"
d["https_listen"] = "0.0.0.0:%d"
json.dump(d, open(p, "w"), indent=2)
'
pkill -USR1 -x rawxforge-agent || true
sleep 0.4
nohup /var/lib/rawxforge/bin/rawxforge-agent run --config /etc/rawxforge/agent.json >/var/log/rawxforge-agent.log 2>&1 </dev/null &
`, httpPort, httpsPort)
	if out, err := exec.CommandContext(ctx, "docker", "exec", cname, "bash", "-c", rebindScript).CombinedOutput(); err != nil {
		t.Fatalf("rebind edge ports: %v (%s)", err, string(out))
	}
	for time.Now().Before(time.Now().Add(10 * time.Second)) {
		if c, derr := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", httpPort), 250*time.Millisecond); derr == nil {
			_ = c.Close()
			break
		}
		time.Sleep(100 * time.Millisecond)
	}

	secRaw, _ := os.ReadFile(filepath.Join(kitDir, "operator-enrollment-secret.json"))
	var tokDoc struct {
		RawBearerToken string `json:"raw_bearer_token"`
	}
	_ = json.Unmarshal(secRaw, &tokDoc)
	certRaw, _ := os.ReadFile(filepath.Join(kitDir, "pinned-agent-cert.pem"))

	// =========================================================================
	// 1. Primary Control Plane (`svc1`) Setup, Deployment & Encrypted .rfdr Export
	// =========================================================================
	svc1, err := control.New(control.Options{
		AppRoot:            appRoot,
		RawGoRoot:          rawgoRoot,
		DataDir:            dataDir1,
		HTTPAddr:           "127.0.0.1:0",
		BootstrapToken:     "rfboot_rfdr_primary_0123456789abcdef",
		AllowLocalFixtures: true,
	})
	if err != nil {
		t.Fatalf("control.New(svc1): %v", err)
	}
	if err := svc1.Start(ctx); err != nil {
		t.Fatalf("svc1.Start: %v", err)
	}
	svc1Closed := false
	defer func() {
		if !svc1Closed {
			_ = svc1.Shutdown(context.Background())
		}
	}()

	admin1, _, err := svc1.BootstrapFirstAdmin(
		ctx,
		"rfboot_rfdr_primary_0123456789abcdef",
		"rfdr-admin@firstprinciplelab.test",
		"RFDR Continuity Architect",
		"FirstPrinciple#2026!",
		"Bootstrap Org",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}
	org, err := svc1.CreateOrganization(ctx, admin1, "First Principle Disaster Recovery Lab", "rfdr-admin@firstprinciplelab.test", "scale")
	if err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}

	srv, err := svc1.EnrollBYOSServer(ctx, admin1, org.OrgID, "sshd-rfdr-restore-01", "us-east", fmt.Sprintf("127.0.0.1:%d", rpcPort), tokDoc.RawBearerToken, strings.TrimSpace(string(certRaw)))
	if err != nil || srv.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer: %+v err=%v", srv, err)
	}

	repoDir := filepath.Join(baseDir, "rawnode-rfdr-repo")
	v1SHA, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", repoDir, svc1.HostEnvironment())
	if err != nil {
		t.Fatalf("MaterializeRepresentativeRepo: %v", err)
	}

	proj, _ := svc1.CreateProject(ctx, admin1, org.OrgID, "RFDR Full-Stack Recovery", "Encrypted .rfdr Restore + Zero-Drop Rollout")
	repoRec, err := svc1.ConnectRepository(ctx, admin1, org.OrgID, "github", "RFDR RawNode", "fpl/rfdr-rawnode", repoDir, "main", "", "whsec_rfdr_2026", true)
	if err != nil {
		t.Fatalf("ConnectRepository: %v", err)
	}
	svcRec, err := svc1.CreateService(ctx, admin1, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "rfdr-web",
		Framework: domain.FrameworkRawNode, CompositionMode: "mvc", RepoID: repoRec.RepoID, Branch: "main",
	})
	if err != nil {
		t.Fatalf("CreateService: %v", err)
	}
	prodEnv, err := svc1.CreateEnvironment(ctx, admin1, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: svcRec.ServiceID, ServerID: srv.ServerID,
		Name: "Production", Kind: "production", Domain: prodDomain,
		AllowRootFixture: false, RuntimeUser: "rawxapp",
	})
	if err != nil {
		t.Fatalf("CreateEnvironment: %v", err)
	}
	if _, err := svc1.PutEnvSecret(ctx, admin1, org.OrgID, prodEnv.EnvID, "APP_SECRET", vaultSecret); err != nil {
		t.Fatalf("PutEnvSecret: %v", err)
	}

	// Provision managed encrypted SQLite backing service + record Schema v78 520th primitive plan!
	backingRec, err := svc1.ProvisionBackingService(ctx, admin1, control.ProvisionBackingServiceInput{
		OrgID:       org.OrgID,
		ProjectID:   proj.ProjectID,
		LinkedEnvID: prodEnv.EnvID,
		ServerID:    srv.ServerID,
		Name:        "rfdr-encrypted-sqlite",
		Engine:      "sqlite",
	})
	if err != nil || backingRec.Status != "running" {
		t.Fatalf("ProvisionBackingService: %+v err=%v", backingRec, err)
	}
	bsPlan, err := svc1.RunOrgBulirschStoerSolve(ctx, admin1, control.RunBulirschStoerInput{
		OrgID: org.OrgID, PlannerName: "pre-wipe-520th-plan", Preset: "certified_bulirsch_optimal",
	})
	if err != nil || !bsPlan.GateBulirschStoerSafe {
		t.Fatalf("RunOrgBulirschStoerSolve: %+v err=%v", bsPlan, err)
	}

	opV1, err := svc1.TriggerDeployment(ctx, admin1, control.TriggerDeployInput{
		OrgID: org.OrgID, EnvID: prodEnv.EnvID, CommitSHA: v1SHA,
	})
	if err != nil {
		t.Fatalf("TriggerDeployment(v1): %v", err)
	}
	wctx1, cancel1 := context.WithTimeout(ctx, 180*time.Second)
	doneV1, err := svc1.WaitForOperation(wctx1, org.OrgID, opV1.OperationID)
	cancel1()
	if err != nil || doneV1.State != domain.OpSucceeded {
		t.Fatalf("v1 deploy failed: %+v err=%v", doneV1, err)
	}

	tlsRec, err := svc1.IssueDomainTLSWithOptions(ctx, admin1, control.IssueDomainTLSInput{
		OrgID: org.OrgID, EnvID: prodEnv.EnvID, Domain: prodDomain, IssuerMode: "acme_local_ca", ChallengeType: "http-01",
	})
	if err != nil || tlsRec.Status != "active" {
		t.Fatalf("IssueDomainTLSWithOptions: %+v err=%v", tlsRec, err)
	}

	doHTTPS := func(method, path, body string) (int, string, error) {
		httpsCli := &http.Client{
			Timeout: 6 * time.Second,
			Transport: &http.Transport{
				DisableKeepAlives: true,
				TLSClientConfig: &tls.Config{
					MinVersion:         tls.VersionTLS13,
					ServerName:         prodDomain,
					InsecureSkipVerify: true,
				},
			},
		}
		var rdr io.Reader
		if body != "" {
			rdr = strings.NewReader(body)
		}
		req, _ := http.NewRequestWithContext(ctx, method, fmt.Sprintf("https://127.0.0.1:%d%s", httpsPort, path), rdr)
		req.Host = prodDomain
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, herr := httpsCli.Do(req)
		if herr != nil {
			return 0, "", herr
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(raw), nil
	}

	if st, _, err := doHTTPS(http.MethodPost, "/items", `{"key":"pre-rfdr-item-01","value":"survives-control-plane-wipe-and-v2-rollout"}`); err != nil || st != http.StatusCreated {
		t.Fatalf("POST /items pre-wipe failed: st=%d err=%v", st, err)
	}
	if st, raw, err := doHTTPS(http.MethodGet, "/version", ""); err != nil || st != http.StatusOK || !strings.Contains(raw, `"secret_configured":true`) {
		t.Fatalf("expected secret_configured:true on v1.0.0, got st=%d body=%s err=%v", st, raw, err)
	}

	// Capture AES-256-GCM encrypted .rfdr snapshot
	snapBytes, _, err := svc1.ExportControlPlaneSnapshot(ctx, admin1, drPassphrase)
	if err != nil {
		t.Fatalf("ExportControlPlaneSnapshot: %v", err)
	}
	if err := os.WriteFile(rfdrFile, snapBytes, 0o600); err != nil {
		t.Fatalf("write rfdr file: %v", err)
	}

	// Verify wrong passphrase fails closed!
	if _, werr := control.RestoreControlPlaneSnapshot(ctx, filepath.Join(baseDir, "wrong-pw-dir"), snapBytes, "WrongPassphrase#12345!"); werr == nil {
		t.Fatal("expected RestoreControlPlaneSnapshot with wrong passphrase to fail closed")
	}

	// =========================================================================
	// 2. Start Continuous TLS 1.3 SNI Prober, Destroy Primary Control Plane (`svc1` + `dataDir1`),
	//    Restore via `rawxforge snapshot-restore` CLI into `dataDir2`, and Boot `svc2`!
	// =========================================================================
	var stopProber atomic.Bool
	var outageAndRolloutProbes, probeErrors atomic.Int64
	var probeWG sync.WaitGroup
	probeWG.Add(1)
	go func() {
		defer probeWG.Done()
		for !stopProber.Load() {
			st, raw, perr := doHTTPS(http.MethodGet, "/items", "")
			if perr != nil || st != http.StatusOK || !strings.Contains(raw, "survives-control-plane-wipe-and-v2-rollout") {
				probeErrors.Add(1)
			} else {
				outageAndRolloutProbes.Add(1)
			}
			time.Sleep(65 * time.Millisecond)
		}
	}()

	// Shut down svc1 and completely destroy dataDir1!
	if err := svc1.Shutdown(ctx); err != nil {
		stopProber.Store(true)
		probeWG.Wait()
		t.Fatalf("svc1.Shutdown: %v", err)
	}
	svc1Closed = true
	if err := os.RemoveAll(dataDir1); err != nil {
		stopProber.Store(true)
		probeWG.Wait()
		t.Fatalf("RemoveAll(dataDir1): %v", err)
	}
	if _, serr := os.Stat(dataDir1); !os.IsNotExist(serr) {
		stopProber.Store(true)
		probeWG.Wait()
		t.Fatalf("expected dataDir1 completely deleted, stat err=%v", serr)
	}

	// Let workload serve completely autonomously with zero control plane for ~600ms
	time.Sleep(600 * time.Millisecond)
	if outageAndRolloutProbes.Load() < 5 || probeErrors.Load() != 0 {
		stopProber.Store(true)
		probeWG.Wait()
		t.Fatalf("workload failed autonomous serving during total control-plane destruction: probes=%d errs=%d",
			outageAndRolloutProbes.Load(), probeErrors.Load())
	}

	// Restore via `rawxforge snapshot-restore` CLI into brand-new dataDir2!
	restoreOut, err := exec.CommandContext(ctx, cliBin,
		"snapshot-restore",
		"--in", rfdrFile,
		"--target-data-dir", dataDir2,
		"--passphrase", drPassphrase,
	).CombinedOutput()
	if err != nil {
		stopProber.Store(true)
		probeWG.Wait()
		t.Fatalf("CLI snapshot-restore failed: %v\n%s", err, string(restoreOut))
	}

	svc2, err := control.New(control.Options{
		AppRoot:            appRoot,
		RawGoRoot:          rawgoRoot,
		DataDir:            dataDir2,
		HTTPAddr:           "127.0.0.1:0",
		AllowLocalFixtures: true,
	})
	if err != nil {
		stopProber.Store(true)
		probeWG.Wait()
		t.Fatalf("control.New(svc2): %v", err)
	}
	if err := svc2.Start(ctx); err != nil {
		stopProber.Store(true)
		probeWG.Wait()
		t.Fatalf("svc2.Start: %v", err)
	}
	defer func() { _ = svc2.Shutdown(context.Background()) }()

	// Authenticate admin on restored svc2, verify Wave 74 Schema v78 table, and verify zero-drift live host reconciliation!
	admin2, _, err := svc2.AuthenticatePassword(ctx, "rfdr-admin@firstprinciplelab.test", "FirstPrinciple#2026!")
	if err != nil {
		stopProber.Store(true)
		probeWG.Wait()
		t.Fatalf("svc2.AuthenticatePassword: %v", err)
	}
	restoredPlans, err := svc2.ListOrgBulirschStoerPlans(ctx, admin2, org.OrgID)
	if err != nil || len(restoredPlans) != 1 || restoredPlans[0].PlannerName != "pre-wipe-520th-plan" {
		stopProber.Store(true)
		probeWG.Wait()
		t.Fatalf("expected restored Schema v78 BulirschStoer plan, got %+v err=%v", restoredPlans, err)
	}
	driftRep, err := svc2.RunOrgDriftReconciliation(ctx, admin2, org.OrgID, false)
	if err != nil || driftRep.DriftedCount != 0 {
		stopProber.Store(true)
		probeWG.Wait()
		t.Fatalf("expected 0 drifted environments after .rfdr restore against live host, got %+v err=%v", driftRep, err)
	}

	// =========================================================================
	// 3. Execute Live `v1.0.0 -> v2.0.0` Rollout from Restored `svc2` Using Restored Vault!
	// =========================================================================
	v2SHA, err := profiles.CommitRepoReleaseVariant(ctx, domain.FrameworkRawNode, repoDir, "v2.0.0", false, 1, 1)
	if err != nil {
		stopProber.Store(true)
		probeWG.Wait()
		t.Fatalf("CommitRepoReleaseVariant(v2.0.0): %v", err)
	}
	opV2, err := svc2.TriggerDeployment(ctx, admin2, control.TriggerDeployInput{
		OrgID: org.OrgID, EnvID: prodEnv.EnvID, CommitSHA: v2SHA,
	})
	if err != nil {
		stopProber.Store(true)
		probeWG.Wait()
		t.Fatalf("svc2.TriggerDeployment(v2.0.0): %v", err)
	}
	wctx2, cancel2 := context.WithTimeout(ctx, 180*time.Second)
	doneV2, err := svc2.WaitForOperation(wctx2, org.OrgID, opV2.OperationID)
	cancel2()
	if err != nil || doneV2.State != domain.OpSucceeded {
		stopProber.Store(true)
		probeWG.Wait()
		t.Fatalf("svc2 v2.0.0 rollout failed: %+v err=%v", doneV2, err)
	}

	stopProber.Store(true)
	probeWG.Wait()

	if st, raw, err := doHTTPS(http.MethodGet, "/version", ""); err != nil || st != http.StatusOK || !strings.Contains(raw, `"v2.0.0"`) || !strings.Contains(raw, `"secret_configured":true`) {
		t.Fatalf("expected v2.0.0 with restored Vault APP_SECRET over TLS 1.3, got st=%d body=%s err=%v", st, raw, err)
	}
	if st, raw, err := doHTTPS(http.MethodGet, "/items", ""); err != nil || st != http.StatusOK || !strings.Contains(raw, "survives-control-plane-wipe-and-v2-rollout") {
		t.Fatalf("expected pre-wipe /items preserved after v2.0.0 rollout, got st=%d body=%s err=%v", st, raw, err)
	}
	if probeErrors.Load() != 0 || outageAndRolloutProbes.Load() < 12 {
		t.Fatalf("expected 0 dropped TLS 1.3 requests across wipe + .rfdr restore + v2 rollout; got errs=%d probes=%d",
			probeErrors.Load(), outageAndRolloutProbes.Load())
	}
}
