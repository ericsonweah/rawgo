package control_test

import (
	"bytes"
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
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/agent"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/control"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/profiles"
	"github.com/ericsonweah/rawgo/primitives/rpc"
)

// TestDisposableSSHDMultiHostRollingFleetEpochFenceAndDRRestoreE2E exercises:
//  1. Two independent disposable linux/amd64 OpenSSH hosts (`Host Alpha` + `Host Beta`) enrolled via `run-authorized-hostinger-cutover.sh`.
//  2. Multi-host cluster pool (`UpdateEnvironmentClusterPool`, `rollingBatchSize = 1`) serving compiled RawGo (`rawgo/v1`) as `rawxapp` behind TLS 1.3 SNI on both hosts.
//  3. Batch-by-batch rolling upgrade (`v1.0.0 -> v2.0.0`) + unhealthy candidate (`v3.0.0-bad`) automatic fleet rollback protection.
//  4. Split-brain stale-epoch fencing rejection (`Epoch: 1` rejected by `HostAgent.EpochFence` while `v2.0.0` remains live).
//  5. Full AES-256-GCM `.rfdr` Schema `v71` Control-Plane Disaster-Recovery Snapshot & Restore onto a clean `DataDir` followed by live cluster probing and a post-DR `v2.1.0` rolling fleet upgrade.
func TestDisposableSSHDMultiHostRollingFleetEpochFenceAndDRRestoreE2E(t *testing.T) {
	for _, bin := range []string{"docker", "ssh-keygen", "ssh"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s not installed; skipping multi-host OpenSSH fleet + epoch fence + DR E2E", bin)
		}
	}
	if err := exec.Command("docker", "image", "inspect", "rf-sshd-vps:local").Run(); err != nil {
		t.Skip("rf-sshd-vps:local image not present; skipping multi-host OpenSSH fleet + epoch fence + DR E2E")
	}

	ctx := context.Background()
	baseDir := t.TempDir()
	dataDir := filepath.Join(baseDir, "primary-control-data")
	kitAlpha := filepath.Join(baseDir, "fleet-alpha-kit")
	kitBeta := filepath.Join(baseDir, "fleet-beta-kit")

	appRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve appRoot: %v", err)
	}
	rawgoRoot, err := filepath.Abs(filepath.Join(appRoot, "..", ".."))
	if err != nil {
		t.Fatalf("resolve rawgoRoot: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-fleet-cli")
	buildCmd := exec.CommandContext(ctx, "go", "build", "-o", cliBin, "./cmd/rawxforge")
	buildCmd.Dir = appRoot
	if out, berr := buildCmd.CombinedOutput(); berr != nil {
		t.Fatalf("go build rawxforge CLI: %v\n%s", berr, string(out))
	}

	for _, k := range []struct {
		dir  string
		id   string
		name string
	}{
		{kitAlpha, "srv_sshd_fleet_alpha_01", "sshd-fleet-alpha-01"},
		{kitBeta, "srv_sshd_fleet_beta_02", "sshd-fleet-beta-02"},
	} {
		if out, err := exec.CommandContext(ctx, cliBin,
			"pilot-kit",
			"--app-root", appRoot,
			"--data-dir", dataDir,
			"--out", k.dir,
			"--server-id", k.id,
			"--name", k.name,
			"--arch", "amd64",
			"--pilot-domain", "fleet.pilot.firstprinciplelab.internal",
		).CombinedOutput(); err != nil {
			t.Fatalf("pilot-kit(%s) failed: %v\n%s", k.name, err, string(out))
		}
	}

	sshDir := filepath.Join(baseDir, "ephemeral-ssh")
	_ = os.MkdirAll(sshDir, 0o700)
	keyPath := filepath.Join(sshDir, "id_ed25519")
	if out, err := exec.Command("ssh-keygen", "-t", "ed25519", "-N", "", "-f", keyPath, "-q").CombinedOutput(); err != nil {
		t.Fatalf("ssh-keygen: %v (%s)", err, string(out))
	}
	pubKeyBytes, _ := os.ReadFile(keyPath + ".pub")
	knownHostsPath := filepath.Join(sshDir, "known_hosts")

	type sshdHost struct {
		cname     string
		sshPort   int
		rpcPort   int
		httpPort  int
		httpsPort int
		rawToken  string
		certPEM   string
	}
	bootSSHDHost := func(tag, kitDir string) sshdHost {
		t.Helper()
		h := sshdHost{
			cname:     fmt.Sprintf("rf-sshd-fleet-%s-%d", tag, time.Now().UnixNano()%100000),
			sshPort:   reserveFreeLocalTCPPort(t),
			rpcPort:   reserveFreeLocalTCPPort(t),
			httpPort:  reserveFreeLocalTCPPort(t),
			httpsPort: reserveFreeLocalTCPPort(t),
		}
		if out, err := exec.Command("docker",
			"run", "-d", "--name", h.cname,
			"--tmpfs", "/var/lib/rawxforge:rw,exec,size=512m",
			"--tmpfs", "/etc/rawxforge:rw,size=8m",
			"--tmpfs", "/tmp:rw,exec,size=256m",
			"--tmpfs", "/var/log:rw,size=64m",
			"--tmpfs", "/home:rw,exec,size=64m",
			"--tmpfs", "/root:rw,exec,mode=0700,size=128m",
			"--tmpfs", "/run/sshd:rw,mode=0755,size=8m",
			"-p", fmt.Sprintf("127.0.0.1:%d:22", h.sshPort),
			"-p", fmt.Sprintf("127.0.0.1:%d:9443", h.rpcPort),
			"-p", fmt.Sprintf("127.0.0.1:%d:80", h.httpPort),
			"-p", fmt.Sprintf("127.0.0.1:%d:443", h.httpsPort),
			"rf-sshd-vps:local",
			"/usr/sbin/sshd", "-D", "-e",
			"-o", "PermitRootLogin=prohibit-password",
			"-o", "PubkeyAuthentication=yes",
			"-o", "PasswordAuthentication=no",
		).CombinedOutput(); err != nil {
			t.Fatalf("docker run %s: %v (%s)", h.cname, err, string(out))
		}
		t.Cleanup(func() { _ = exec.Command("docker", "rm", "-f", h.cname).Run() })

		installKey := fmt.Sprintf(
			"mkdir -p /root/.ssh && chmod 700 /root/.ssh && printf '%%s\\n' %q >/root/.ssh/authorized_keys && chmod 600 /root/.ssh/authorized_keys",
			strings.TrimSpace(string(pubKeyBytes)),
		)
		if out, err := exec.CommandContext(ctx, "docker", "exec", h.cname, "sh", "-c", installKey).CombinedOutput(); err != nil {
			t.Fatalf("install authorized_keys on %s: %v (%s)", h.cname, err, string(out))
		}
		dl := time.Now().Add(10 * time.Second)
		for time.Now().Before(dl) {
			if c, derr := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", h.sshPort), 300*time.Millisecond); derr == nil {
				_ = c.Close()
				break
			}
			time.Sleep(100 * time.Millisecond)
		}

		cutCmd := exec.CommandContext(ctx, "bash", filepath.Join(kitDir, "run-authorized-hostinger-cutover.sh"))
		cutCmd.Env = append(os.Environ(),
			"HOSTINGER_VPS_SSH=root@127.0.0.1",
			fmt.Sprintf("HOSTINGER_SSH_PORT=%d", h.sshPort),
			"HOSTINGER_SSH_KEY="+keyPath,
			"HOSTINGER_KNOWN_HOSTS="+knownHostsPath,
			"RAWXFORGE_AGENT_DST=/var/lib/rawxforge/bin/rawxforge-agent",
		)
		if out, err := cutCmd.CombinedOutput(); err != nil {
			t.Fatalf("cutover(%s) failed: %v\n%s", h.cname, err, string(out))
		}

		secRaw, _ := os.ReadFile(filepath.Join(kitDir, "operator-enrollment-secret.json"))
		var doc struct {
			RawBearerToken string `json:"raw_bearer_token"`
		}
		_ = json.Unmarshal(secRaw, &doc)
		certRaw, _ := os.ReadFile(filepath.Join(kitDir, "pinned-agent-cert.pem"))
		h.rawToken = doc.RawBearerToken
		h.certPEM = string(certRaw)
		return h
	}

	hostA := bootSSHDHost("alpha", kitAlpha)
	hostB := bootSSHDHost("beta", kitBeta)

	svc, err := control.New(control.Options{
		AppRoot:            appRoot,
		RawGoRoot:          rawgoRoot,
		DataDir:            dataDir,
		HTTPAddr:           "127.0.0.1:0",
		BootstrapToken:     "rfboot_fleet_sshd_0123456789abcdef",
		AllowLocalFixtures: true,
	})
	if err != nil {
		t.Fatalf("control.New: %v", err)
	}
	if err := svc.Start(ctx); err != nil {
		t.Fatalf("svc.Start: %v", err)
	}
	primaryRunning := true
	defer func() {
		if primaryRunning {
			_ = svc.Shutdown(context.Background())
		}
	}()

	admin, _, err := svc.BootstrapFirstAdmin(
		ctx,
		"rfboot_fleet_sshd_0123456789abcdef",
		"fleet-dr-ops@firstprinciplelab.test",
		"Fleet DR Architect",
		"FirstPrinciple#2026!",
		"Bootstrap Org",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}
	org, err := svc.CreateOrganization(ctx, admin, "First Principle Multi-Host Fleet & DR", "fleet-dr-ops@firstprinciplelab.test", "scale")
	if err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}

	srvA, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "sshd-fleet-alpha-01", "us-east", fmt.Sprintf("127.0.0.1:%d", hostA.rpcPort), hostA.rawToken, hostA.certPEM)
	if err != nil || srvA.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer(srvA): %+v err=%v", srvA, err)
	}
	srvB, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "sshd-fleet-beta-02", "eu-central", fmt.Sprintf("127.0.0.1:%d", hostB.rpcPort), hostB.rawToken, hostB.certPEM)
	if err != nil || srvB.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer(srvB): %+v err=%v", srvB, err)
	}

	// Record a Wave 67 490th-Milestone SA-IS scan so Schema v71 table state is included in the .rfdr live DR rehearsal!
	isaRec, err := svc.RunOrgInducedSAScan(ctx, admin, control.RunInducedSAInput{
		OrgID: org.OrgID, ScannerName: "fleet-490-sais-dr", Preset: "certified_induced_sa_lms_490_clean",
	})
	if err != nil || !isaRec.GateInducedSASafe {
		t.Fatalf("RunOrgInducedSAScan: %+v err=%v", isaRec, err)
	}

	repoDir := filepath.Join(baseDir, "rawgo-fleet-repo")
	v1SHA, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawGo, "mvc", repoDir, svc.HostEnvironment())
	if err != nil {
		t.Fatalf("MaterializeRepresentativeRepo: %v", err)
	}

	proj, _ := svc.CreateProject(ctx, admin, org.OrgID, "Multi-Host Fleet Rollout", "2-Host Rolling + Epoch Fence + DR")
	repoRec, _ := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", "Fleet RawGo", "fpl/fleet-rawgo", repoDir, "main", "", "", false)
	svcRec, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "fleet-rawgo-api",
		Framework: domain.FrameworkRawGo, CompositionMode: "mvc", RepoID: repoRec.RepoID, Branch: "main",
	})

	const fleetDomain = "api.fleet.pilot.internal"
	envRec, err := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: svcRec.ServiceID, ServerID: srvA.ServerID,
		Name: "Fleet Prod", Kind: "production", Domain: fleetDomain, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})
	if err != nil {
		t.Fatalf("CreateEnvironment: %v", err)
	}

	// Attach Host Beta into a 2-host rolling pool (batch size = 1)!
	envRec, err = svc.UpdateEnvironmentClusterPool(ctx, admin, org.OrgID, envRec.EnvID, []string{srvB.ServerID}, 1)
	if err != nil || len(envRec.EffectiveServerIDs()) != 2 {
		t.Fatalf("UpdateEnvironmentClusterPool: %+v err=%v", envRec, err)
	}

	waitOpOn := func(targetSvc *control.Service, opID string) domain.Operation {
		t.Helper()
		wctx, cancel := context.WithTimeout(ctx, 240*time.Second)
		defer cancel()
		done, werr := targetSvc.WaitForOperation(wctx, org.OrgID, opID)
		if werr != nil {
			t.Fatalf("WaitForOperation(%s): %v", opID, werr)
		}
		return done
	}

	// 1. Rolling deploy v1.0.0 across Host A & Host B + issue ACME TLS 1.3 SNI across the cluster!
	opV1, err := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{OrgID: org.OrgID, EnvID: envRec.EnvID, CommitSHA: v1SHA})
	if err != nil {
		t.Fatalf("TriggerDeployment(v1): %v", err)
	}
	doneV1 := waitOpOn(svc, opV1.OperationID)
	if doneV1.State != domain.OpSucceeded {
		t.Fatalf("rolling v1 deploy failed: %+v", doneV1)
	}
	relV1ID := doneV1.ReleaseID

	autoRenew := true
	tlsRec, err := svc.IssueDomainTLSWithOptions(ctx, admin, control.IssueDomainTLSInput{
		OrgID: org.OrgID, EnvID: envRec.EnvID, Domain: fleetDomain, IssuerMode: "acme_local_ca", ChallengeType: "dns-01", AutoRenew: &autoRenew,
	})
	if err != nil || tlsRec.Status != "active" {
		t.Fatalf("IssueDomainTLSWithOptions: %+v err=%v", tlsRec, err)
	}

	getHTTPS := func(httpsPort int, path string) string {
		t.Helper()
		httpsCli := &http.Client{
			Timeout: 8 * time.Second,
			Transport: &http.Transport{
				DisableKeepAlives: true,
				TLSClientConfig: &tls.Config{
					MinVersion:         tls.VersionTLS13,
					ServerName:         fleetDomain,
					InsecureSkipVerify: true,
				},
			},
		}
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("https://127.0.0.1:%d%s", httpsPort, path), nil)
		req.Host = fleetDomain
		resp, herr := httpsCli.Do(req)
		if herr != nil {
			t.Fatalf("HTTPS GET :%d%s: %v", httpsPort, path, herr)
		}
		raw, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("HTTPS GET :%d%s status=%d body=%s", httpsPort, path, resp.StatusCode, string(raw))
		}
		return string(raw)
	}

	for _, p := range []int{hostA.httpsPort, hostB.httpsPort} {
		if hb := getHTTPS(p, "/healthz"); !strings.Contains(hb, `"v1.0.0"`) {
			t.Fatalf("expected v1.0.0 on host port %d, got %s", p, hb)
		}
	}

	// Write persistent customer items on Host A so we verify zero data loss across upgrades & DR
	httpCli := &http.Client{Timeout: 8 * time.Second}
	postReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, fmt.Sprintf("http://127.0.0.1:%d/items", hostA.httpPort),
		bytes.NewBufferString(`{"key":"fleet","value":"Multi-Host Epoch-Fenced Sovereign State"}`))
	postReq.Host = fleetDomain
	postReq.Header.Set("Content-Type", "application/json")
	if resp, herr := httpCli.Do(postReq); herr != nil || resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /items on Host A: resp=%v err=%v", resp, herr)
	} else {
		_ = resp.Body.Close()
	}

	// 2. Rolling upgrade to v2.0.0 + unhealthy v3.0.0-bad rejection
	v2SHA, _ := profiles.CommitRepoReleaseVariant(ctx, domain.FrameworkRawGo, repoDir, "v2.0.0", false, 1, 1)
	opV2, _ := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{OrgID: org.OrgID, EnvID: envRec.EnvID, CommitSHA: v2SHA})
	if done := waitOpOn(svc, opV2.OperationID); done.State != domain.OpSucceeded {
		t.Fatalf("rolling v2.0.0 deploy failed: %+v", done)
	}
	for _, p := range []int{hostA.httpsPort, hostB.httpsPort} {
		if hb := getHTTPS(p, "/healthz"); !strings.Contains(hb, `"v2.0.0"`) {
			t.Fatalf("expected v2.0.0 on host port %d, got %s", p, hb)
		}
	}

	v3BadSHA, _ := profiles.CommitRepoReleaseVariant(ctx, domain.FrameworkRawGo, repoDir, "v3.0.0-bad", true, 1, 1)
	opV3Bad, _ := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{OrgID: org.OrgID, EnvID: envRec.EnvID, CommitSHA: v3BadSHA})
	if done := waitOpOn(svc, opV3Bad.OperationID); done.State != domain.OpFailed {
		t.Fatalf("expected broken v3.0.0-bad rolling deploy rejected, got %+v", done)
	}
	for _, p := range []int{hostA.httpsPort, hostB.httpsPort} {
		if hb := getHTTPS(p, "/healthz"); !strings.Contains(hb, `"v2.0.0"`) {
			t.Fatalf("expected v2.0.0 preserved on host port %d after bad candidate rejection, got %s", p, hb)
		}
	}

	// 3. Split-Brain Stale-Epoch Fencing Drill: partitioned stale controller sends Epoch=1 RollbackCutover to Host A!
	rpcCli, err := agent.DialAgentRPC(fmt.Sprintf("127.0.0.1:%d", hostA.rpcPort), hostA.rawToken, "srv_sshd_fleet_alpha_01", hostA.certPEM, "")
	if err != nil {
		t.Fatalf("DialAgentRPC(Host A): %v", err)
	}
	_, staleErr := rpcCli.Invoke(ctx, agent.AgentServiceName, "RollbackCutover", agent.RollbackCutoverReq{
		EnvID:           envRec.EnvID,
		Domain:          fleetDomain,
		TargetReleaseID: relV1ID,
		Epoch:           1,
	}, rpc.CallOptions{Version: agent.AgentContractV2})
	_ = rpcCli.Close()
	if staleErr == nil || !strings.Contains(strings.ToLower(staleErr.Error()), "epoch") {
		t.Fatalf("expected HostAgent EpochFence to reject stale Epoch=1 split-brain rollback, got err=%v", staleErr)
	}
	if hb := getHTTPS(hostA.httpsPort, "/healthz"); !strings.Contains(hb, `"v2.0.0"`) {
		t.Fatalf("stale-epoch split-brain RPC mutated Host A! got %s", hb)
	}

	// 4. Full .rfdr Schema v71 Control-Plane Disaster-Recovery Snapshot -> Primary Outage -> Clean Restore -> Post-DR Fleet Upgrade!
	const drPass = "FleetDR#Wave67SchemaV71Passphrase!"
	snapBytes, snapSHA, err := svc.ExportControlPlaneSnapshot(ctx, admin, drPass)
	if err != nil || len(snapBytes) == 0 {
		t.Fatalf("ExportControlPlaneSnapshot: err=%v len=%d", err, len(snapBytes))
	}

	// Shut down primary control plane completely while customer HTTPS SNI on Host A & Host B stays live!
	primaryRunning = false
	if err := svc.Shutdown(ctx); err != nil {
		t.Fatalf("svc.Shutdown(primary): %v", err)
	}
	for _, p := range []int{hostA.httpsPort, hostB.httpsPort} {
		if hb := getHTTPS(p, "/healthz"); !strings.Contains(hb, `"v2.0.0"`) {
			t.Fatalf("customer HTTPS SNI dropped during control-plane outage on port %d: %s", p, hb)
		}
	}

	restoredDataDir := filepath.Join(baseDir, "dr-restored-control-data")
	repDR, err := control.RestoreControlPlaneSnapshot(ctx, restoredDataDir, snapBytes, drPass)
	if err != nil {
		t.Fatalf("RestoreControlPlaneSnapshot: %v", err)
	}
	if repDR.TableRowCounts[domain.TableInducedSAScans] != 1 {
		t.Fatalf("expected Wave 67 v71 rf_inducedsa_scans restored in .rfdr, got %+v", repDR.TableRowCounts)
	}

	svcDR, err := control.New(control.Options{
		AppRoot:            appRoot,
		RawGoRoot:          rawgoRoot,
		DataDir:            restoredDataDir,
		HTTPAddr:           "127.0.0.1:0",
		AllowLocalFixtures: true,
	})
	if err != nil {
		t.Fatalf("control.New(svcDR): %v", err)
	}
	if err := svcDR.Start(ctx); err != nil {
		t.Fatalf("svcDR.Start: %v", err)
	}
	defer func() { _ = svcDR.Shutdown(context.Background()) }()

	adminDR, _, err := svcDR.AuthenticatePassword(ctx, "fleet-dr-ops@firstprinciplelab.test", "FirstPrinciple#2026!")
	if err != nil {
		t.Fatalf("AuthenticatePassword on restored control plane: %v", err)
	}

	probedEnv, err := svcDR.ProbeEnvironmentCluster(ctx, adminDR, org.OrgID, envRec.EnvID)
	if err != nil || probedEnv.ObservedState != "healthy" || len(probedEnv.HostStatuses) != 2 {
		t.Fatalf("ProbeEnvironmentCluster on DR-restored control plane: %+v err=%v", probedEnv, err)
	}

	// Execute post-DR v2.1.0 rolling upgrade across both OpenSSH hosts from the restored control plane!
	v21SHA, _ := profiles.CommitRepoReleaseVariant(ctx, domain.FrameworkRawGo, repoDir, "v2.1.0", false, 1, 1)
	opV21, err := svcDR.TriggerDeployment(ctx, adminDR, control.TriggerDeployInput{OrgID: org.OrgID, EnvID: envRec.EnvID, CommitSHA: v21SHA})
	if err != nil {
		t.Fatalf("svcDR.TriggerDeployment(v2.1.0): %v", err)
	}
	if done := waitOpOn(svcDR, opV21.OperationID); done.State != domain.OpSucceeded {
		t.Fatalf("post-DR rolling v2.1.0 deploy failed: %+v", done)
	}
	for _, p := range []int{hostA.httpsPort, hostB.httpsPort} {
		if hb := getHTTPS(p, "/healthz"); !strings.Contains(hb, `"v2.1.0"`) {
			t.Fatalf("expected post-DR v2.1.0 serving on host port %d, got %s", p, hb)
		}
	}
	if got := getHTTPS(hostA.httpsPort, "/items"); !strings.Contains(got, "Multi-Host Epoch-Fenced Sovereign State") {
		t.Fatalf("Host A persistent customer state lost across rolling upgrades + DR restore: %s", got)
	}

	t.Logf("SSHD_MULTIHOST_FLEET_EPOCH_DR_PASS: 2 OpenSSH hosts rolled v1->v2->v2.1, stale Epoch=1 fenced, .rfdr sha256=%s (%d tables) restored live",
		snapSHA[:16], repDR.RestoredTables)
}
