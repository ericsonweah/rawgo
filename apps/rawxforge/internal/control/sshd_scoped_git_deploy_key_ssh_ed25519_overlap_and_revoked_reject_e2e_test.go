package control_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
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

func w98CertSHA256Hex(t *testing.T, pemStr string) string {
	t.Helper()
	blk, _ := pem.Decode([]byte(pemStr))
	if blk == nil {
		t.Fatalf("failed to decode PEM certificate")
	}
	sum := sha256.Sum256(blk.Bytes)
	return hex.EncodeToString(sum[:])
}

// TestDisposableSSHDScopedGitDeployKeySSHEd25519OverlapRevokedRejectAndLiveRolloutE2E
// proves zero-downtime scoped Git deploy-key SSH Ed25519 overlap rotation, revoked-key
// OpenSSH fetch rejection, and live `v2.0.0` deployment rollout against a real disposable
// `linux/amd64` OpenSSH server (`rf-sshd-vps:local`):
//  1. Provisions an unprivileged `git` account + bare repository `/var/git/nexos-app.git` inside
//     `rf-sshd-vps:local`, connects `ssh://git@127.0.0.1:<sshPort>/var/git/nexos-app.git` in RawXForge,
//     mints `ssh-deploy-v1` (`POST /api/v1/repos/ssh-deploy-key/init`) with pinned `ssh-keyscan` host key,
//     installs `pubV1` in `/home/git/.ssh/authorized_keys`, and deploys live `NexosJs` `v1.0.0` + steady
//     `RawNode` `v1.0.0` behind RFC 8555 `http-01` ACME TLS 1.3 SNI.
//  2. Starts overlap rotation (`POST /api/v1/repos/ssh-deploy-key/rotate-begin`, `ssh-deploy-v2`),
//     proves `POST /api/v1/repos/ssh-deploy-key/probe-checkout` (`mode="active"`) succeeds via
//     `previous_ssh_private_key` (`ssh-deploy-v1`) BEFORE `pubV2` is added to `authorized_keys`,
//     then adds `pubV2` to `authorized_keys` so both keys coexist cleanly during grace.
//  3. Revokes `pubV1` from `/home/git/.ssh/authorized_keys` and finalizes rotation
//     (`POST /api/v1/repos/ssh-deploy-key/rotate-finalize`), proving `probe-checkout` (`mode="retired"`)
//     fails closed (`401 Unauthorized` / OpenSSH `Permission denied (publickey)`).
//  4. Commits & pushes `NexosJs` `v2.0.0` into `/var/git/nexos-app.git`, deploys `v2.0.0` live over
//     promoted `ssh-deploy-v2` (isolated from developer `~/.ssh`), verifies TLS 1.3 SNI `/version` = `"v2.0.0"`,
//     co-verifies Wave 98 `MyersBitVector` (613th) & `WeintraubCycle` (614th) HostAgent RPCs, and asserts `0` drops!
func TestDisposableSSHDScopedGitDeployKeySSHEd25519OverlapRevokedRejectAndLiveRolloutE2E(t *testing.T) {
	for _, bin := range []string{"docker", "ssh-keygen", "ssh-keyscan", "ssh", "python3", "git"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s not installed; skipping Scoped SSH Git Deploy-Key Overlap E2E", bin)
		}
	}
	if err := exec.Command("docker", "image", "inspect", "rf-sshd-vps:local").Run(); err != nil {
		t.Skip("rf-sshd-vps:local image not present; skipping Scoped SSH Git Deploy-Key Overlap E2E")
	}

	ctx := context.Background()
	baseDir := t.TempDir()
	dataDir := filepath.Join(baseDir, "w98-sshkey-cp")
	kitDir := filepath.Join(baseDir, "w98-sshkey-kit")

	appRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve appRoot: %v", err)
	}
	rawgoRoot, err := filepath.Abs(filepath.Join(appRoot, "..", ".."))
	if err != nil {
		t.Fatalf("resolve rawgoRoot: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-w98-sshkey-cli")
	buildCmd := exec.CommandContext(ctx, "go", "build", "-o", cliBin, "./cmd/rawxforge")
	buildCmd.Dir = appRoot
	if out, berr := buildCmd.CombinedOutput(); berr != nil {
		t.Fatalf("go build rawxforge CLI: %v\n%s", berr, string(out))
	}

	const (
		nexosDomain    = "sshgit-nexos.wave98.pilot.internal"
		nodeDomain     = "sshgit-node.wave98.pilot.internal"
		hostID         = "srv_sshd_w98_sshgit_01"
		agentBinOnHost = "/var/lib/rawxforge/bin/rawxforge-agent"
		bareRepoOnHost = "/var/git/nexos-app.git"
	)

	if out, err := exec.CommandContext(ctx, cliBin,
		"pilot-kit",
		"--app-root", appRoot,
		"--data-dir", dataDir,
		"--out", kitDir,
		"--server-id", hostID,
		"--name", "sshd-w98-sshgit-01",
		"--arch", "amd64",
		"--pilot-domain", nexosDomain,
	).CombinedOutput(); err != nil {
		t.Fatalf("pilot-kit failed: %v\n%s", err, string(out))
	}

	sshDir := filepath.Join(baseDir, "ephemeral-ssh")
	_ = os.MkdirAll(sshDir, 0o700)
	rootKeyPath := filepath.Join(sshDir, "id_root_ed25519")
	if out, err := exec.Command("ssh-keygen", "-t", "ed25519", "-N", "", "-f", rootKeyPath, "-q").CombinedOutput(); err != nil {
		t.Fatalf("ssh-keygen: %v (%s)", err, string(out))
	}
	rootPubBytes, _ := os.ReadFile(rootKeyPath + ".pub")
	knownHostsPath := filepath.Join(sshDir, "known_hosts")

	sshPort := reserveFreeLocalTCPPort(t)
	rpcPort := reserveFreeLocalTCPPort(t)
	httpPort := reserveFreeLocalTCPPort(t)
	httpsPort := reserveFreeLocalTCPPort(t)
	cname := fmt.Sprintf("rf-sshd-w98-sshgit-%d", time.Now().UnixNano()%100000)

	if out, err := exec.Command("docker",
		"run", "-d", "--name", cname,
		"--tmpfs", "/var/lib/rawxforge:rw,exec,size=512m",
		"--tmpfs", "/var/git:rw,exec,size=128m",
		"--tmpfs", "/etc/rawxforge:rw,size=8m",
		"--tmpfs", "/tmp:rw,exec,size=256m",
		"--tmpfs", "/var/log:rw,size=64m",
		"--tmpfs", "/home:rw,exec,size=64m",
		"--tmpfs", "/root:rw,exec,mode=0700,size=128m",
		"--tmpfs", "/run/sshd:rw,mode=0755,size=8m",
		"-p", fmt.Sprintf("127.0.0.1:%d:22", sshPort),
		"-p", fmt.Sprintf("127.0.0.1:%d:9443", rpcPort),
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
	t.Cleanup(func() { _ = exec.Command("docker", "rm", "-f", cname).Run() })

	setupGitUserScript := fmt.Sprintf(`set -e
mkdir -p /root/.ssh && chmod 700 /root/.ssh
printf '%%s\n' %q >/root/.ssh/authorized_keys
chmod 600 /root/.ssh/authorized_keys
id -u git >/dev/null 2>&1 || useradd -m -d /home/git -s /bin/sh git
passwd -u git >/dev/null 2>&1 || usermod -p '*' git || true
mkdir -p /home/git/.ssh %s
chmod 700 /home/git/.ssh
touch /home/git/.ssh/authorized_keys
chmod 600 /home/git/.ssh/authorized_keys
git init --bare --initial-branch=main %s
git config --system --add safe.directory %s
chown -R git:git /home/git /var/git
`, strings.TrimSpace(string(rootPubBytes)), bareRepoOnHost, bareRepoOnHost, bareRepoOnHost)
	if out, err := exec.CommandContext(ctx, "docker", "exec", cname, "bash", "-c", setupGitUserScript).CombinedOutput(); err != nil {
		t.Fatalf("setup git user & bare repo: %v (%s)", err, string(out))
	}

	for time.Now().Before(time.Now().Add(20 * time.Second)) {
		if c, derr := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", sshPort), 500*time.Millisecond); derr == nil {
			_ = c.SetReadDeadline(time.Now().Add(800 * time.Millisecond))
			var banner [16]byte
			n, _ := c.Read(banner[:])
			_ = c.Close()
			if n >= 4 && strings.HasPrefix(string(banner[:n]), "SSH-") {
				break
			}
		}
		time.Sleep(150 * time.Millisecond)
	}

	// Capture container's exact Ed25519 SSH host key line for strict pinned known_hosts verification!
	keyscanOut, err := exec.CommandContext(ctx, "ssh-keyscan", "-t", "ed25519", "-p", fmt.Sprintf("%d", sshPort), "127.0.0.1").Output()
	if err != nil || strings.TrimSpace(string(keyscanOut)) == "" {
		t.Fatalf("ssh-keyscan failed: %v (%s)", err, string(keyscanOut))
	}
	pinnedKnownHostLine := strings.TrimSpace(string(keyscanOut))

	cutCmd := exec.CommandContext(ctx, "bash", filepath.Join(kitDir, "run-authorized-hostinger-cutover.sh"))
	cutCmd.Env = append(os.Environ(),
		"HOSTINGER_VPS_SSH=root@127.0.0.1",
		fmt.Sprintf("HOSTINGER_SSH_PORT=%d", sshPort),
		"HOSTINGER_SSH_KEY="+rootKeyPath,
		"HOSTINGER_KNOWN_HOSTS="+knownHostsPath,
		"RAWXFORGE_AGENT_DST="+agentBinOnHost,
	)
	if out, err := cutCmd.CombinedOutput(); err != nil {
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
nohup %s run --config /etc/rawxforge/agent.json >/var/log/rawxforge-agent.log 2>&1 </dev/null &
`, httpPort, httpsPort, agentBinOnHost)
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

	svc, err := control.New(control.Options{
		AppRoot:            appRoot,
		RawGoRoot:          rawgoRoot,
		DataDir:            dataDir,
		HTTPAddr:           "127.0.0.1:0",
		BootstrapToken:     "rfboot_w98_sshgit_0123456789abcdef",
		AllowLocalFixtures: true,
	})
	if err != nil {
		t.Fatalf("control.New: %v", err)
	}
	if err := svc.Start(ctx); err != nil {
		t.Fatalf("svc.Start: %v", err)
	}
	defer func() { _ = svc.Shutdown(context.Background()) }()

	admin, _, err := svc.BootstrapFirstAdmin(ctx, "rfboot_w98_sshgit_0123456789abcdef", "w98-sshgit@firstprinciplelab.test", "Wave 98 SSH DeployKey Architect", "FirstPrinciple#2026!", "Bootstrap Org")
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}
	org, err := svc.CreateOrganization(ctx, admin, "Wave 98 Scoped SSH Deploy-Key Lab", "w98-sshgit@firstprinciplelab.test", "scale")
	if err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}
	_, apiToken, err := svc.MintAPIToken(ctx, admin, org.OrgID, "w98-sshgit-api", domain.RoleAdmin, 7)
	if err != nil {
		t.Fatalf("MintAPIToken: %v", err)
	}

	srv, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "sshd-w98-sshgit-01", "us-east", fmt.Sprintf("127.0.0.1:%d", rpcPort), tokDoc.RawBearerToken, strings.TrimSpace(string(certRaw)))
	if err != nil || srv.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer: %+v err=%v", srv, err)
	}

	// Materialize NexosJS v1.0.0 locally and push into container's bare /var/git/nexos-app.git!
	nexosAuthorDir := filepath.Join(baseDir, "nexos-author-worktree")
	nexosV1SHA, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkNexosJS, "enterprise", nexosAuthorDir, svc.HostEnvironment())
	if err != nil {
		t.Fatalf("MaterializeRepresentativeRepo(NexosJS): %v", err)
	}
	pushOverRootSSH := func(workDir string) {
		t.Helper()
		sshCmd := fmt.Sprintf("ssh -F /dev/null -o BatchMode=yes -o IdentitiesOnly=yes -o IdentityAgent=none -o StrictHostKeyChecking=no -p %d -i %s", sshPort, rootKeyPath)
		cmd := exec.CommandContext(ctx, "git", "push", "--force", fmt.Sprintf("ssh://root@127.0.0.1:%d%s", sshPort, bareRepoOnHost), "HEAD:refs/heads/main")
		cmd.Dir = workDir
		cmd.Env = append(os.Environ(), "GIT_SSH_COMMAND="+sshCmd)
		if out, pErr := cmd.CombinedOutput(); pErr != nil {
			t.Fatalf("git push to bare repo failed: %v\n%s", pErr, string(out))
		}
		_, _ = exec.CommandContext(ctx, "docker", "exec", cname, "chown", "-R", "git:git", "/var/git").CombinedOutput()
	}
	pushOverRootSSH(nexosAuthorDir)

	setGitAuthorizedKeys := func(pubLines ...string) {
		t.Helper()
		var buf strings.Builder
		for _, pl := range pubLines {
			if strings.TrimSpace(pl) != "" {
				buf.WriteString("no-port-forwarding,no-X11-forwarding,no-agent-forwarding,no-pty " + strings.TrimSpace(pl) + "\n")
			}
		}
		script := fmt.Sprintf("printf '%%s' %q >/home/git/.ssh/authorized_keys && chown git:git /home/git/.ssh/authorized_keys && chmod 600 /home/git/.ssh/authorized_keys", buf.String())
		if out, sErr := exec.CommandContext(ctx, "docker", "exec", cname, "sh", "-c", script).CombinedOutput(); sErr != nil {
			t.Fatalf("setGitAuthorizedKeys failed: %v (%s)", sErr, string(out))
		}
	}

	callAPI := func(path string, payload any, wantStatus int) []byte {
		t.Helper()
		b, _ := json.Marshal(payload)
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+svc.Addr()+path, bytes.NewReader(b))
		req.Header.Set("Authorization", "Bearer "+apiToken)
		req.Header.Set("Content-Type", "application/json")
		resp, dErr := (&http.Client{Timeout: 20 * time.Second}).Do(req)
		if dErr != nil {
			t.Fatalf("POST %s: %v", path, dErr)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != wantStatus {
			t.Fatalf("POST %s got status=%d want=%d body=%s", path, resp.StatusCode, wantStatus, string(raw))
		}
		return raw
	}

	proj, _ := svc.CreateProject(ctx, admin, org.OrgID, "Wave 98 Scoped SSH Git Project", "Scoped Ed25519 Deploy Key Overlap & Revoked-Key Reject")

	sshCloneURL := fmt.Sprintf("ssh://git@127.0.0.1:%d%s", sshPort, bareRepoOnHost)
	sshRepo, err := svc.ConnectRepository(ctx, admin, org.OrgID, "ssh_git", "Scoped SSH Nexos Repo", "fpl/w98-ssh-nexos", sshCloneURL, "main", "", "", false)
	if err != nil {
		t.Fatalf("ConnectRepository(ssh://): %v", err)
	}

	// Step 1: Mint Scoped SSH Ed25519 Deploy Key v1 (`ssh-deploy-v1`) + install pubV1 on OpenSSH Git server!
	var initRep domain.ScopedSSHDeployKeyRotationReport
	_ = json.Unmarshal(callAPI("/api/v1/repos/ssh-deploy-key/init", map[string]any{
		"org_id":              org.OrgID,
		"repo_id":             sshRepo.RepoID,
		"key_id":              "ssh-deploy-v1",
		"ssh_known_host_line": pinnedKnownHostLine,
	}, http.StatusOK), &initRep)
	if initRep.ActiveKeyID != "ssh-deploy-v1" || !strings.HasPrefix(initRep.ActivePublicKeyAuthorized, "ssh-ed25519 ") {
		t.Fatalf("unexpected ssh-deploy-key/init report: %+v", initRep)
	}
	pubV1 := initRep.ActivePublicKeyAuthorized
	setGitAuthorizedKeys(pubV1)

	nexosSvc, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "sshgit-nexos-svc",
		Framework: domain.FrameworkNexosJS, CompositionMode: "enterprise", RepoID: sshRepo.RepoID, Branch: "main",
	})
	nexosEnv, _ := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: nexosSvc.ServiceID, ServerID: srv.ServerID,
		Name: "SSHGit Nexos Prod", Kind: "production", Domain: nexosDomain, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})

	nodeRepoDir := filepath.Join(baseDir, "steady-node-repo")
	nodeV1SHA, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", nodeRepoDir, svc.HostEnvironment())
	if err != nil {
		t.Fatalf("MaterializeRepresentativeRepo(RawNode): %v", err)
	}
	nodeRepo, _ := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", "Steady RawNode Repo", "fpl/w98-steady-node", nodeRepoDir, "main", "", "", false)
	nodeSvc, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "sshgit-node-svc",
		Framework: domain.FrameworkRawNode, CompositionMode: "mvc", RepoID: nodeRepo.RepoID, Branch: "main",
	})
	nodeEnv, _ := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: nodeSvc.ServiceID, ServerID: srv.ServerID,
		Name: "SSHGit RawNode Prod", Kind: "production", Domain: nodeDomain, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})

	_, _ = svc.PutEnvSecret(ctx, admin, org.OrgID, nexosEnv.EnvID, "APP_SECRET", "vault_w98_sshgit_nexos")
	_, _ = svc.PutEnvSecret(ctx, admin, org.OrgID, nodeEnv.EnvID, "APP_SECRET", "vault_w98_sshgit_node")

	// Deploy NexosJs v1.0.0 over real OpenSSH `ssh://` using `ssh-deploy-v1` + steady RawNode v1.0.0!
	for _, dep := range []struct {
		env domain.Environment
		sha string
	}{
		{nexosEnv, nexosV1SHA},
		{nodeEnv, nodeV1SHA},
	} {
		op, dErr := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{
			OrgID: org.OrgID, EnvID: dep.env.EnvID, CommitSHA: dep.sha,
		})
		if dErr != nil {
			t.Fatalf("TriggerDeployment(%s v1): %v", dep.env.Name, dErr)
		}
		wctx, cancel := context.WithTimeout(ctx, 240*time.Second)
		done, wErr := svc.WaitForOperation(wctx, org.OrgID, op.OperationID)
		cancel()
		if wErr != nil || done.State != domain.OpSucceeded {
			t.Fatalf("deploy v1 failed (%s): %+v err=%v", dep.env.Name, done, wErr)
		}
		auto := true
		if _, tErr := svc.IssueDomainTLSWithOptions(ctx, admin, control.IssueDomainTLSInput{
			OrgID: org.OrgID, EnvID: dep.env.EnvID, Domain: dep.env.Domain,
			IssuerMode: "acme_local_ca", ChallengeType: "http-01", ContactEmail: "ops@firstprinciplelab.test", AutoRenew: &auto,
		}); tErr != nil {
			t.Fatalf("IssueDomainTLS(%s): %v", dep.env.Name, tErr)
		}
	}

	rootPool := x509.NewCertPool()
	rootPool.AddCert(svc.ActiveACMERootCertificate())
	sniClient := func(sniDomain string) *http.Client {
		return &http.Client{
			Timeout: 10 * time.Second,
			Transport: &http.Transport{
				TLSClientConfig: &tls.Config{
					MinVersion: tls.VersionTLS13,
					MaxVersion: tls.VersionTLS13,
					ServerName: sniDomain,
					RootCAs:    rootPool,
				},
				DialContext: func(dctx context.Context, network, _ string) (net.Conn, error) {
					var d net.Dialer
					return d.DialContext(dctx, network, fmt.Sprintf("127.0.0.1:%d", httpsPort))
				},
			},
		}
	}

	var nexosReads, nodeReads, totalDrops atomic.Int64
	stopProbe := make(chan struct{})
	var probeWG sync.WaitGroup
	probeWG.Add(2)

	startProber := func(dom string, ctr *atomic.Int64) {
		defer probeWG.Done()
		cli := sniClient(dom)
		defer cli.CloseIdleConnections()
		for {
			select {
			case <-stopProbe:
				return
			default:
			}
			resp, rErr := cli.Get("https://" + dom + "/healthz")
			if rErr != nil || resp.StatusCode != http.StatusOK {
				totalDrops.Add(1)
			} else {
				_, _ = io.Copy(io.Discard, resp.Body)
				_ = resp.Body.Close()
				ctr.Add(1)
			}
			time.Sleep(25 * time.Millisecond)
		}
	}
	go startProber(nexosDomain, &nexosReads)
	go startProber(nodeDomain, &nodeReads)

	// Step 2: Begin SSH Deploy-Key Overlap (`ssh-deploy-v2` minted in Vault, `ssh-deploy-v1` retained in overlap)!
	var overlapRep domain.ScopedSSHDeployKeyRotationReport
	_ = json.Unmarshal(callAPI("/api/v1/repos/ssh-deploy-key/rotate-begin", map[string]any{
		"org_id":          org.OrgID,
		"repo_id":         sshRepo.RepoID,
		"new_key_id":      "ssh-deploy-v2",
		"overlap_seconds": 600,
	}, http.StatusOK), &overlapRep)
	if !overlapRep.OverlapActive || overlapRep.ActiveKeyID != "ssh-deploy-v2" || overlapRep.PreviousKeyID != "ssh-deploy-v1" {
		t.Fatalf("unexpected ssh-deploy-key/rotate-begin report: %+v", overlapRep)
	}
	pubV2 := overlapRep.ActivePublicKeyAuthorized

	// BEFORE pubV2 is added to remote authorized_keys, checkout MUST still succeed via overlap fallback to ssh-deploy-v1!
	callAPI("/api/v1/repos/ssh-deploy-key/probe-checkout", map[string]any{
		"org_id":  org.OrgID,
		"repo_id": sshRepo.RepoID,
		"mode":    "active",
	}, http.StatusOK)

	// Install BOTH pubV1 and pubV2 on remote OpenSSH server during overlap grace, then verify active checkout!
	setGitAuthorizedKeys(pubV1, pubV2)
	callAPI("/api/v1/repos/ssh-deploy-key/probe-checkout", map[string]any{
		"org_id":  org.OrgID,
		"repo_id": sshRepo.RepoID,
		"mode":    "active",
	}, http.StatusOK)

	// Step 3: Remove pubV1 from remote OpenSSH authorized_keys AND finalize rotation in RawXForge!
	setGitAuthorizedKeys(pubV2)
	var finRep domain.ScopedSSHDeployKeyRotationReport
	_ = json.Unmarshal(callAPI("/api/v1/repos/ssh-deploy-key/rotate-finalize", map[string]any{
		"org_id":  org.OrgID,
		"repo_id": sshRepo.RepoID,
	}, http.StatusOK), &finRep)
	if finRep.OverlapActive || !finRep.PreviousKeyRetired || finRep.Verdict != "SCOPED_SSH_PREVIOUS_KEY_RETIRED" {
		t.Fatalf("unexpected ssh-deploy-key/rotate-finalize report: %+v", finRep)
	}

	// Revoked ssh-deploy-v1 MUST now fail closed (401 Unauthorized) against remote OpenSSH!
	callAPI("/api/v1/repos/ssh-deploy-key/probe-checkout", map[string]any{
		"org_id":  org.OrgID,
		"repo_id": sshRepo.RepoID,
		"mode":    "retired",
	}, http.StatusUnauthorized)

	// Step 4: Commit & push NexosJs v2.0.0 to `/var/git/nexos-app.git` and roll out live over promoted `ssh-deploy-v2`!
	nexosV2SHA, err := profiles.CommitRepoReleaseVariant(ctx, domain.FrameworkNexosJS, nexosAuthorDir, "v2.0.0", false, 0, 0)
	if err != nil {
		t.Fatalf("CommitRepoReleaseVariant(NexosJS v2.0.0): %v", err)
	}
	pushOverRootSSH(nexosAuthorDir)

	v2Op, err := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{
		OrgID: org.OrgID, EnvID: nexosEnv.EnvID, CommitSHA: nexosV2SHA,
	})
	if err != nil {
		t.Fatalf("TriggerDeployment(NexosJS v2.0.0 over ssh-deploy-v2): %v", err)
	}
	wctx, cancel := context.WithTimeout(ctx, 240*time.Second)
	doneV2, wErr := svc.WaitForOperation(wctx, org.OrgID, v2Op.OperationID)
	cancel()
	if wErr != nil || doneV2.State != domain.OpSucceeded {
		t.Fatalf("v2.0.0 deploy over ssh-deploy-v2 failed: %+v err=%v", doneV2, wErr)
	}

	vCli := sniClient(nexosDomain)
	resp, rErr := vCli.Get("https://" + nexosDomain + "/version")
	if rErr != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("GET https://%s/version failed: %v", nexosDomain, rErr)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	vCli.CloseIdleConnections()
	if !strings.Contains(string(body), `"v2.0.0"`) {
		t.Fatalf("expected v2.0.0 on %s after ssh-deploy-v2 rollout, got %s", nexosDomain, string(body))
	}

	// Co-verify Wave 98 HostAgent RPCs (MyersBitVector 613th & WeintraubCycle 614th)!
	if mbProof, err := svc.RunOrgMyersBitVectorCertify(ctx, admin, control.RunMyersBitVectorInput{
		OrgID: org.OrgID, ServerID: srv.ServerID, ScannerName: "sshd-sshgit-613", Preset: "clean_myers_levenshtein_bitvector",
	}); err != nil || !mbProof.HostAgentVerified || !mbProof.GateMyersSafe {
		t.Fatalf("MyersBitVector(613th) HostAgent RPC failed: %+v err=%v", mbProof, err)
	}
	if wcProof, err := svc.RunOrgWeintraubCycleCertify(ctx, admin, control.RunWeintraubCycleInput{
		OrgID: org.OrgID, ServerID: srv.ServerID, TopologyName: "sshd-sshgit-614", Preset: "clean_weintraub_assignment_optimal",
	}); err != nil || !wcProof.HostAgentVerified || !wcProof.GateWeintraubSafe {
		t.Fatalf("WeintraubCycle(614th) HostAgent RPC failed: %+v err=%v", wcProof, err)
	}

	close(stopProbe)
	probeWG.Wait()
	if drops := totalDrops.Load(); drops != 0 {
		t.Fatalf("expected 0 TLS 1.3 SNI /healthz drops across Scoped SSH Deploy-Key Overlap & v2.0.0 Rollout, got %d", drops)
	}
	t.Logf("PASS: Scoped SSH Ed25519 Git Deploy-Key Overlap -> Revoked-Key Reject -> Live v2.0.0 Rollout E2E (nexosReads=%d, nodeReads=%d, drops=0)",
		nexosReads.Load(), nodeReads.Load())
}
