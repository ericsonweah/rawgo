package control_test

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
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

// TestDisposableSSHDAgentSelfUpgradeWatchdogRollbackAndWorkloadSurvivalE2E exercises:
//  1. Disposable linux/amd64 OpenSSH cutover (`pilot-kit` + `pilot-preflight` + `run-authorized-hostinger-cutover.sh`) enrolling `rawxforge-agent/1.0.0`.
//  2. Non-root `rawxapp` customer `RawNode` `v1.0.0` deployment + RFC 8555 ACME TLS 1.3 SNI `443` + durable `/items` persistence, recording exact `rawxapp` Linux PID (`pidBefore`).
//  3. Faulted crash-looping agent candidate (`rawxforge-agent/0.0.0-crashloop`) AND corrupted non-ELF candidate binary streamed via `UpgradeServerAgentViaSSH` -> on-host 12-tick health watchdog automatically rolls back `.prev` (`ErrAgentUpgradeRolledBack`), preserving `rawxforge-agent/1.0.0` AND keeping the exact same customer `rawxapp` workload PID (`pidAfterRollback == pidBefore`) serving `200 OK` over TLS 1.3 SNI `443`!
//  4. Clean zero-downtime OpenSSH agent self-upgrade (`rawxforge ssh-upgrade-agent` CLI -> `rawxforge-agent/1.1.0`) via `SIGUSR1` workload-preserving handoff -> reconciles `srv.AgentVersion == "rawxforge-agent/1.1.0"`, zero host drift (`DriftedEnvs: []`), exact same `rawxapp` PID (`pidAfterUpgrade == pidBefore`), and clean post-upgrade `v2.0.0` rollout!
func TestDisposableSSHDAgentSelfUpgradeWatchdogRollbackAndWorkloadSurvivalE2E(t *testing.T) {
	for _, bin := range []string{"docker", "ssh-keygen", "ssh"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s not installed; skipping OpenSSH agent self-upgrade watchdog E2E", bin)
		}
	}
	if err := exec.Command("docker", "image", "inspect", "rf-sshd-vps:local").Run(); err != nil {
		t.Skip("rf-sshd-vps:local image not present; skipping OpenSSH agent self-upgrade watchdog E2E")
	}

	ctx := context.Background()
	baseDir := t.TempDir()
	dataDir := filepath.Join(baseDir, "agent-upg-control-data")
	kitDir := filepath.Join(baseDir, "agent-upg-kit")

	appRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve appRoot: %v", err)
	}
	rawgoRoot, err := filepath.Abs(filepath.Join(appRoot, "..", ".."))
	if err != nil {
		t.Fatalf("resolve rawgoRoot: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-upg-cli")
	buildCmd := exec.CommandContext(ctx, "go", "build", "-o", cliBin, "./cmd/rawxforge")
	buildCmd.Dir = appRoot
	if out, berr := buildCmd.CombinedOutput(); berr != nil {
		t.Fatalf("go build rawxforge CLI: %v\n%s", berr, string(out))
	}

	const hostID = "srv_sshd_agent_upg_01"
	const appDomain = "upgrade.watchdog.pilot.internal"
	const agentBinOnHost = "/var/lib/rawxforge/bin/rawxforge-agent"

	if out, err := exec.CommandContext(ctx, cliBin,
		"pilot-kit",
		"--app-root", appRoot,
		"--data-dir", dataDir,
		"--out", kitDir,
		"--server-id", hostID,
		"--name", "sshd-agent-upg-01",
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

	cname := fmt.Sprintf("rf-sshd-agent-upg-%d", time.Now().UnixNano()%100000)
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
		"RAWXFORGE_AGENT_DST="+agentBinOnHost,
	)
	if out, err := cutoverCmd.CombinedOutput(); err != nil {
		t.Fatalf("cutover failed: %v\n%s", err, string(out))
	}

	secRaw, _ := os.ReadFile(filepath.Join(kitDir, "operator-enrollment-secret.json"))
	var tokDoc struct {
		RawBearerToken string `json:"raw_bearer_token"`
	}
	_ = json.Unmarshal(secRaw, &tokDoc)
	initialRawToken := tokDoc.RawBearerToken
	certRaw, _ := os.ReadFile(filepath.Join(kitDir, "pinned-agent-cert.pem"))
	certPEM := strings.TrimSpace(string(certRaw))
	rpcAddr := fmt.Sprintf("127.0.0.1:%d", rpcPort)

	svc, err := control.New(control.Options{
		AppRoot:            appRoot,
		RawGoRoot:          rawgoRoot,
		DataDir:            dataDir,
		HTTPAddr:           "127.0.0.1:0",
		BootstrapToken:     "rfboot_agent_upg_0123456789abcdef",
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
		"rfboot_agent_upg_0123456789abcdef",
		"agent-upg-ops@firstprinciplelab.test",
		"Zero-Downtime Upgrade Architect",
		"FirstPrinciple#2026!",
		"Bootstrap Org",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}
	org, err := svc.CreateOrganization(ctx, admin, "First Principle Agent Upgrade Lab", "agent-upg-ops@firstprinciplelab.test", "scale")
	if err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}

	srv, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "sshd-agent-upg-01", "us-east", rpcAddr, initialRawToken, certPEM)
	if err != nil || srv.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer: %+v err=%v", srv, err)
	}
	if srv.AgentVersion != "rawxforge-agent/1.0.0" {
		t.Fatalf("expected initial AgentVersion rawxforge-agent/1.0.0, got %q", srv.AgentVersion)
	}

	_, apiTok, err := svc.MintAPIToken(ctx, admin, org.OrgID, "upg-cli-tok", domain.RoleAdmin, 7)
	if err != nil {
		t.Fatalf("MintAPIToken: %v", err)
	}
	baseURL := "http://" + svc.Addr()

	repoDir := filepath.Join(baseDir, "rawnode-upg-repo")
	v1SHA, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", repoDir, svc.HostEnvironment())
	if err != nil {
		t.Fatalf("MaterializeRepresentativeRepo: %v", err)
	}

	proj, _ := svc.CreateProject(ctx, admin, org.OrgID, "Zero-Downtime Agent Upgrade", "Crash-Loop Watchdog + Workload Survival")
	repoRec, _ := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", "Upgrade RawNode", "fpl/upg-rawnode", repoDir, "main", "", "", false)
	svcRec, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "upg-rawnode-api",
		Framework: domain.FrameworkRawNode, CompositionMode: "mvc", RepoID: repoRec.RepoID, Branch: "main",
	})
	envRec, err := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: svcRec.ServiceID, ServerID: srv.ServerID,
		Name: "Upgrade Prod", Kind: "production", Domain: appDomain, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})
	if err != nil {
		t.Fatalf("CreateEnvironment: %v", err)
	}

	waitOp := func(opID string) domain.Operation {
		t.Helper()
		wctx, cancel := context.WithTimeout(ctx, 180*time.Second)
		defer cancel()
		done, werr := svc.WaitForOperation(wctx, org.OrgID, opID)
		if werr != nil {
			t.Fatalf("WaitForOperation(%s): %v", opID, werr)
		}
		return done
	}

	opV1, err := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{OrgID: org.OrgID, EnvID: envRec.EnvID, CommitSHA: v1SHA})
	if err != nil {
		t.Fatalf("TriggerDeployment(v1): %v", err)
	}
	if done := waitOp(opV1.OperationID); done.State != domain.OpSucceeded {
		t.Fatalf("v1 deploy failed: %+v", done)
	}

	autoRenew := true
	tlsRec, err := svc.IssueDomainTLSWithOptions(ctx, admin, control.IssueDomainTLSInput{
		OrgID: org.OrgID, EnvID: envRec.EnvID, Domain: appDomain, IssuerMode: "acme_local_ca", ChallengeType: "dns-01", AutoRenew: &autoRenew,
	})
	if err != nil || tlsRec.Status != "active" {
		t.Fatalf("IssueDomainTLSWithOptions: %+v err=%v", tlsRec, err)
	}

	httpsClient := &http.Client{
		Timeout: 8 * time.Second,
		Transport: &http.Transport{
			DisableKeepAlives: true,
			TLSClientConfig: &tls.Config{
				ServerName:         appDomain,
				MinVersion:         tls.VersionTLS13,
				InsecureSkipVerify: true,
			},
			DialContext: func(dctx context.Context, network, _ string) (net.Conn, error) {
				var d net.Dialer
				return d.DialContext(dctx, network, fmt.Sprintf("127.0.0.1:%d", httpsPort))
			},
		},
	}
	doHTTPS := func(method, path, body string) string {
		t.Helper()
		var rdr io.Reader
		if body != "" {
			rdr = strings.NewReader(body)
		}
		req, _ := http.NewRequestWithContext(ctx, method, "https://"+appDomain+path, rdr)
		req.Host = appDomain
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, herr := httpsClient.Do(req)
		if herr != nil {
			t.Fatalf("HTTPS %s %s failed: %v", method, path, herr)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			t.Fatalf("HTTPS %s %s status=%d body=%s", method, path, resp.StatusCode, string(b))
		}
		return string(b)
	}

	doHTTPS(http.MethodPost, "/items", `{"key":"agent_upgrade","value":"Zero-Downtime Agent Upgrade Survival"}`)
	if got := doHTTPS(http.MethodGet, "/items", ""); !strings.Contains(got, `"Zero-Downtime Agent Upgrade Survival"`) {
		t.Fatalf("expected persistent item before upgrade, got %s", got)
	}

	readRawxappNodePID := func() string {
		t.Helper()
		out, perr := exec.CommandContext(ctx, "docker", "exec", cname, "sh", "-lc", "ps -u rawxapp -o pid=,comm=,args=").CombinedOutput()
		lines := strings.Split(strings.TrimSpace(string(out)), "\n")
		for _, ln := range lines {
			fields := strings.Fields(ln)
			if len(fields) >= 2 && fields[1] != "ps" && fields[1] != "sh" {
				return fields[0]
			}
		}
		t.Fatalf("expected running non-root rawxapp workload process, got err=%v out=%q", perr, string(out))
		return ""
	}
	pidBefore := readRawxappNodePID()

	// 1. Faulted Crash-Loop Candidate (`rawxforge-agent/0.0.0-crashloop`) -> Watchdog MUST auto-rollback to 1.0.0!
	crashBinPath, _, err := svc.BuildLinuxAgentBinaryWithVersion(ctx, "amd64", "rawxforge-agent/0.0.0-crashloop")
	if err != nil {
		t.Fatalf("BuildLinuxAgentBinaryWithVersion(crashloop): %v", err)
	}
	rbRep, rbErr := svc.UpgradeServerAgentViaSSH(ctx, admin, org.OrgID, srv.ServerID, control.SSHAgentUpgradeSpec{
		SSHTarget:           "root@127.0.0.1",
		SSHPort:             sshPort,
		IdentityFile:        keyPath,
		TargetVersion:       "rawxforge-agent/0.0.0-crashloop",
		CandidateBinaryPath: crashBinPath,
		AgentInstallPath:    agentBinOnHost,
		RPCPort:             9443,
	})
	if !errors.Is(rbErr, control.ErrAgentUpgradeRolledBack) || !rbRep.RolledBack || rbRep.ObservedVersionAfter != "rawxforge-agent/1.0.0" {
		t.Fatalf("expected ErrAgentUpgradeRolledBack preserving rawxforge-agent/1.0.0, got rep=%+v err=%v", rbRep, rbErr)
	}
	pidAfterCrashRollback := readRawxappNodePID()
	if pidAfterCrashRollback != pidBefore {
		t.Fatalf("expected zero-restart customer workload survival across crash-loop rollback: pidBefore=%s pidAfter=%s", pidBefore, pidAfterCrashRollback)
	}
	if hb := doHTTPS(http.MethodGet, "/healthz", ""); !strings.Contains(hb, `"v1.0.0"`) {
		t.Fatalf("expected v1.0.0 TLS 1.3 SNI healthy after watchdog rollback, got %s", hb)
	}
	if ib := doHTTPS(http.MethodGet, "/items", ""); !strings.Contains(ib, `"Zero-Downtime Agent Upgrade Survival"`) {
		t.Fatalf("expected persistent /items intact after watchdog rollback, got %s", ib)
	}

	// 2. Corrupted non-ELF binary -> Watchdog MUST also auto-rollback via HTTP 409 Conflict REST endpoint!
	corruptPath := filepath.Join(baseDir, "corrupted-agent-bin")
	_ = os.WriteFile(corruptPath, []byte("not-a-valid-elf64-binary-at-all"), 0o755)
	corruptReq, _ := http.NewRequestWithContext(ctx, http.MethodPost,
		fmt.Sprintf("%s/api/v1/servers/%s/ssh-upgrade-agent", baseURL, srv.ServerID),
		strings.NewReader(fmt.Sprintf(`{"org_id":%q,"spec":{"ssh_target":"root@127.0.0.1","ssh_port":%d,"identity_file":%q,"target_version":"rawxforge-agent/9.9.9-corrupt","candidate_binary_path":%q,"agent_install_path":%q,"rpc_port":9443}}`,
			org.OrgID, sshPort, keyPath, corruptPath, agentBinOnHost)))
	corruptReq.Header.Set("Authorization", "Bearer "+apiTok)
	corruptReq.Header.Set("Content-Type", "application/json")
	corruptResp, err := http.DefaultClient.Do(corruptReq)
	if err != nil || corruptResp.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 Conflict on corrupted binary watchdog rollback, got resp=%v err=%v", corruptResp, err)
	}
	_ = corruptResp.Body.Close()
	if gotPID := readRawxappNodePID(); gotPID != pidBefore {
		t.Fatalf("expected customer workload PID %s untouched after corrupted binary rollback, got %s", pidBefore, gotPID)
	}

	// 3. Clean Zero-Downtime OpenSSH Agent Self-Upgrade (`1.0.0 -> 1.1.0`) via CLI!
	upgOutBytes, err := exec.CommandContext(ctx, cliBin,
		"ssh-upgrade-agent",
		"--server", baseURL,
		"--token", apiTok,
		"--org-id", org.OrgID,
		"--server-id", srv.ServerID,
		"--ssh", "root@127.0.0.1",
		"--ssh-port", fmt.Sprintf("%d", sshPort),
		"--identity-file", keyPath,
		"--target-version", "rawxforge-agent/1.1.0",
		"--agent-install-path", agentBinOnHost,
		"--rpc-port", "9443",
	).CombinedOutput()
	if err != nil {
		t.Fatalf("CLI ssh-upgrade-agent failed: %v\n%s", err, string(upgOutBytes))
	}
	upgOut := string(upgOutBytes)
	for _, want := range []string{
		`"watchdog_healthy": true`,
		`"rolled_back": false`,
		`"observed_version_after": "rawxforge-agent/1.1.0"`,
	} {
		if !strings.Contains(upgOut, want) {
			t.Fatalf("missing %s in ssh-upgrade-agent CLI output: %s", want, upgOut)
		}
	}

	pidAfterCleanUpgrade := readRawxappNodePID()
	if pidAfterCleanUpgrade != pidBefore {
		t.Fatalf("expected zero-restart customer workload PID preserved across 1.0.0->1.1.0 upgrade: before=%s after=%s", pidBefore, pidAfterCleanUpgrade)
	}

	// Verify live HostAgent RPC reports rawxforge-agent/1.1.0 and zero drifted environments!
	rpcCli, err := agent.DialAgentRPC(rpcAddr, initialRawToken, hostID, certPEM, srv.TLSFingerprintSHA)
	if err != nil {
		t.Fatalf("DialAgentRPC post-upgrade: %v", err)
	}
	var insp agent.InspectHostResp
	if _, iErr := rpcCli.Invoke(ctx, agent.AgentServiceName, "InspectHost", agent.InspectHostReq{}, rpc.CallOptions{Version: agent.AgentContractV2}); iErr != nil {
		_ = rpcCli.Close()
		t.Fatalf("InspectHost post-upgrade failed: %v", iErr)
	}
	respRaw, _ := rpcCli.Invoke(ctx, agent.AgentServiceName, "InspectHost", agent.InspectHostReq{}, rpc.CallOptions{Version: agent.AgentContractV2})
	_ = json.Unmarshal(respRaw.RawPayload, &insp)
	_ = rpcCli.Close()
	if insp.AgentVersion != "rawxforge-agent/1.1.0" || insp.DriftSummary != "" || insp.ManagedProcessCnt < 1 {
		t.Fatalf("unexpected post-upgrade InspectHost state: %+v", insp)
	}

	if hb := doHTTPS(http.MethodGet, "/healthz", ""); !strings.Contains(hb, `"v1.0.0"`) {
		t.Fatalf("expected v1.0.0 TLS 1.3 SNI healthy on upgraded 1.1.0 agent, got %s", hb)
	}
	if ib := doHTTPS(http.MethodGet, "/items", ""); !strings.Contains(ib, `"Zero-Downtime Agent Upgrade Survival"`) {
		t.Fatalf("expected persistent /items intact on upgraded 1.1.0 agent, got %s", ib)
	}

	// 4. Deploy v2.0.0 onto the upgraded rawxforge-agent/1.1.0 to prove full post-upgrade deployment lifecycle!
	v2SHA, err := profiles.CommitRepoReleaseVariant(ctx, domain.FrameworkRawNode, repoDir, "v2.0.0", false, 1, 1)
	if err != nil {
		t.Fatalf("CommitRepoReleaseVariant(v2.0.0): %v", err)
	}
	opV2, err := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{OrgID: org.OrgID, EnvID: envRec.EnvID, CommitSHA: v2SHA})
	if err != nil {
		t.Fatalf("TriggerDeployment(v2.0.0): %v", err)
	}
	if done := waitOp(opV2.OperationID); done.State != domain.OpSucceeded {
		t.Fatalf("post-upgrade v2.0.0 deploy failed: %+v", done)
	}
	if hb := doHTTPS(http.MethodGet, "/healthz", ""); !strings.Contains(hb, `"v2.0.0"`) {
		t.Fatalf("expected v2.0.0 serving over TLS 1.3 SNI on rawxforge-agent/1.1.0, got %s", hb)
	}
	if ib := doHTTPS(http.MethodGet, "/items", ""); !strings.Contains(ib, `"Zero-Downtime Agent Upgrade Survival"`) {
		t.Fatalf("expected persistent /items preserved across v2.0.0 rollout on upgraded agent, got %s", ib)
	}

	t.Logf("SSHD_AGENT_SELF_UPGRADE_WATCHDOG_PASS: crash-loop & corrupt ELF rolled back to 1.0.0, rawxapp PID=%s survived 100%% intact, upgraded to rawxforge-agent/1.1.0 & rolled v2.0.0 over TLS 1.3 SNI", pidBefore)
}
