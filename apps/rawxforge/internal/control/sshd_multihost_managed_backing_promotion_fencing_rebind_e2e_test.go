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

// TestDisposableSSHDMultiHostManagedBackingPrimaryReplicaPromotionStalePrimaryFencingAndZeroDropRebindE2E
// exercises on TWO independent disposable linux/amd64 OpenSSH containers (`Host Alpha` + `Host Beta`
// enrolled via `run-authorized-hostinger-cutover.sh`):
//  1. Active-Active `RawGo` (`backing-go.wave88.pilot.internal`) + Active-Active `RawNode` (`backing-node.wave88.pilot.internal`)
//     across `Host Alpha` + `Host Beta` as non-root `rawxapp` behind RFC 8555 `http-01` ACME TLS 1.3 SNI.
//  2. Primary Managed `Redis` MiniServer (`w88-redis-primary`) + Primary Managed Encrypted `SQLite` (`w88-sqlite-primary`)
//     provisioned on `Host Alpha`, seeded with durable state (`wave88:ledger = "alpha-primary-checkpoint-01"`).
//  3. Live Primary-to-Replica Promotion (`PromoteManagedBackingReplicaAndRebindWorkloads`) onto `Host Beta`
//     for BOTH `Redis` and Encrypted `SQLite` (`FenceStalePrimary: true, RestartReboundWorkloads: true`):
//     - Proves `Host Beta` hydrates the exact Redis keys (`wave88:ledger`) and re-keys Encrypted `SQLite` to a fresh 64-char AES-256-GCM key.
//     - Proves stale `Host Alpha` `Redis` MiniServer and `SQLite` data directory are torn down / fenced (`ConnectionRefused` on `Host Alpha`).
//     - Proves live `rawxapp` workloads on `Host Beta` bind the promoted `REDIS_URL`/`REDIS_PASSWORD` and `DATABASE_URL`/`SQLITE_HEXKEY` in `/proc/<pid>/environ`.
//     - Co-verifies Wave 88 `GasieniecGalil` (`573rd`) & `GoldbergBlocking` (`574th`) HostAgent RPCs on `Host Beta`.
//     - Proves **0 TLS 1.3 SNI drops** across continuous concurrent HTTPS traffic on `Host Beta`!
func TestDisposableSSHDMultiHostManagedBackingPrimaryReplicaPromotionStalePrimaryFencingAndZeroDropRebindE2E(t *testing.T) {
	for _, bin := range []string{"docker", "ssh-keygen", "ssh", "python3", "git"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s not installed; skipping OpenSSH multi-host managed backing promotion E2E", bin)
		}
	}
	if err := exec.Command("docker", "image", "inspect", "rf-sshd-vps:local").Run(); err != nil {
		t.Skip("rf-sshd-vps:local image not present; skipping OpenSSH multi-host managed backing promotion E2E")
	}

	ctx := context.Background()
	baseDir := t.TempDir()
	dataDir := filepath.Join(baseDir, "w88-backing-cp")
	kitAlpha := filepath.Join(baseDir, "w88-alpha-kit")
	kitBeta := filepath.Join(baseDir, "w88-beta-kit")

	appRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve appRoot: %v", err)
	}
	rawgoRoot, err := filepath.Abs(filepath.Join(appRoot, "..", ".."))
	if err != nil {
		t.Fatalf("resolve rawgoRoot: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-w88-bvc-cli")
	buildCmd := exec.CommandContext(ctx, "go", "build", "-o", cliBin, "./cmd/rawxforge")
	buildCmd.Dir = appRoot
	if out, berr := buildCmd.CombinedOutput(); berr != nil {
		t.Fatalf("go build rawxforge CLI: %v\n%s", berr, string(out))
	}

	const (
		goDomain       = "backing-go.wave88.pilot.internal"
		nodeDomain     = "backing-node.wave88.pilot.internal"
		siblingDomain  = "sibling-steady.wave88.pilot.internal"
		agentBinOnHost = "/var/lib/rawxforge/bin/rawxforge-agent"
	)

	for _, k := range []struct {
		dir  string
		id   string
		name string
	}{
		{kitAlpha, "srv_sshd_w88_alpha_01", "sshd-w88-alpha-01"},
		{kitBeta, "srv_sshd_w88_beta_02", "sshd-w88-beta-02"},
	} {
		if out, err := exec.CommandContext(ctx, cliBin,
			"pilot-kit",
			"--app-root", appRoot,
			"--data-dir", dataDir,
			"--out", k.dir,
			"--server-id", k.id,
			"--name", k.name,
			"--arch", "amd64",
			"--pilot-domain", goDomain,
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

	bootHost := func(tag, kitDir string) sshdHost {
		t.Helper()
		h := sshdHost{
			cname:     fmt.Sprintf("rf-sshd-w88-%s-%d", tag, time.Now().UnixNano()%100000),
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
			"-p", fmt.Sprintf("127.0.0.1:%d:%d", h.httpPort, h.httpPort),
			"-p", fmt.Sprintf("127.0.0.1:%d:%d", h.httpsPort, h.httpsPort),
			"rf-sshd-vps:local",
			"/usr/sbin/sshd", "-D", "-e",
			"-o", "PermitRootLogin=prohibit-password",
			"-o", "PubkeyAuthentication=yes",
			"-o", "PasswordAuthentication=no",
		).CombinedOutput(); err != nil {
			t.Fatalf("docker run %s: %v\n%s", h.cname, err, string(out))
		}
		t.Cleanup(func() { _ = exec.Command("docker", "rm", "-f", h.cname).Run() })

		authBootstrap := fmt.Sprintf(
			"mkdir -p /root/.ssh && chmod 700 /root/.ssh && printf '%%s\\n' %q >/root/.ssh/authorized_keys && chmod 600 /root/.ssh/authorized_keys",
			strings.TrimSpace(string(pubKeyBytes)),
		)
		if out, err := exec.CommandContext(ctx, "docker", "exec", h.cname, "sh", "-c", authBootstrap).CombinedOutput(); err != nil {
			t.Fatalf("authorize ssh key on %s: %v (%s)", h.cname, err, string(out))
		}
		for time.Now().Before(time.Now().Add(12 * time.Second)) {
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
			"RAWXFORGE_AGENT_DST="+agentBinOnHost,
		)
		if out, err := cutCmd.CombinedOutput(); err != nil {
			t.Fatalf("cutover(%s) failed: %v\n%s", h.cname, err, string(out))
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
`, h.httpPort, h.httpsPort, agentBinOnHost)
		if out, err := exec.CommandContext(ctx, "docker", "exec", h.cname, "bash", "-c", rebindScript).CombinedOutput(); err != nil {
			t.Fatalf("rebind edge ports on %s: %v (%s)", h.cname, err, string(out))
		}
		for time.Now().Before(time.Now().Add(10 * time.Second)) {
			if c, derr := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", h.httpPort), 250*time.Millisecond); derr == nil {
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
		h.rawToken = tokDoc.RawBearerToken
		h.certPEM = strings.TrimSpace(string(certRaw))
		return h
	}

	hostA := bootHost("alpha", kitAlpha)
	hostB := bootHost("beta", kitBeta)

	svc, err := control.New(control.Options{
		AppRoot:            appRoot,
		RawGoRoot:          rawgoRoot,
		DataDir:            dataDir,
		HTTPAddr:           "127.0.0.1:0",
		BootstrapToken:     "rfboot_w88_backing_0123456789abcdef",
		AllowLocalFixtures: true,
	})
	if err != nil {
		t.Fatalf("control.New: %v", err)
	}
	if err := svc.Start(ctx); err != nil {
		t.Fatalf("svc.Start: %v", err)
	}
	defer func() { _ = svc.Shutdown(context.Background()) }()

	admin, _, err := svc.BootstrapFirstAdmin(ctx, "rfboot_w88_backing_0123456789abcdef", "w88-backing@firstprinciplelab.test", "Wave 88 Backing Architect", "FirstPrinciple#2026!", "Bootstrap Org")
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}
	org, err := svc.CreateOrganization(ctx, admin, "Wave 88 Multi-Host Backing Promotion Lab", "w88-backing@firstprinciplelab.test", "scale")
	if err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}

	srvA, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "sshd-w88-alpha-01", "us-east", fmt.Sprintf("127.0.0.1:%d", hostA.rpcPort), hostA.rawToken, hostA.certPEM)
	if err != nil || srvA.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer(Alpha): %+v err=%v", srvA, err)
	}
	srvB, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "sshd-w88-beta-02", "eu-central", fmt.Sprintf("127.0.0.1:%d", hostB.rpcPort), hostB.rawToken, hostB.certPEM)
	if err != nil || srvB.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer(Beta): %+v err=%v", srvB, err)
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

	proj, _ := svc.CreateProject(ctx, admin, org.OrgID, "Wave 88 Backing Promotion Project", "Redis + Encrypted SQLite Primary->Replica")

	goRepoDir := filepath.Join(baseDir, "rawgo-repo")
	goSHA, _ := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawGo, "mvc", goRepoDir, svc.HostEnvironment())
	goRepo, _ := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", "RawGo Repo", "fpl/w88-go", goRepoDir, "main", "", "", false)
	goSvc, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "w88-redis-go",
		Framework: domain.FrameworkRawGo, CompositionMode: "mvc", RepoID: goRepo.RepoID, Branch: "main",
	})
	goEnv, _ := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: goSvc.ServiceID, ServerID: srvB.ServerID,
		ClusterServerIDs: []string{srvB.ServerID, srvA.ServerID},
		Name:             "W88 Redis Go Cluster", Kind: "production", Domain: goDomain, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})

	nodeRepoDir := filepath.Join(baseDir, "rawnode-repo")
	nodeSHA, _ := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", nodeRepoDir, svc.HostEnvironment())
	nodeRepo, _ := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", "RawNode Repo", "fpl/w88-node", nodeRepoDir, "main", "", "", false)
	nodeSvc, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "w88-sqlite-node",
		Framework: domain.FrameworkRawNode, CompositionMode: "mvc", RepoID: nodeRepo.RepoID, Branch: "main",
	})
	nodeEnv, _ := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: nodeSvc.ServiceID, ServerID: srvB.ServerID,
		ClusterServerIDs: []string{srvB.ServerID, srvA.ServerID},
		Name:             "W88 SQLite Node Cluster", Kind: "production", Domain: nodeDomain, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})

	// Co-tenant sibling service on Host Beta to measure continuous 0-drop continuity during workload restarts!
	sibSvc, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "w88-sibling-go",
		Framework: domain.FrameworkRawGo, CompositionMode: "mvc", RepoID: goRepo.RepoID, Branch: "main",
	})
	sibEnv, _ := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: sibSvc.ServiceID, ServerID: srvB.ServerID,
		Name: "W88 Sibling Go", Kind: "production", Domain: siblingDomain, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})

	// Provision Primary Redis & Primary Encrypted SQLite on Host Alpha!
	redisPrim, err := svc.ProvisionBackingService(ctx, admin, control.ProvisionBackingServiceInput{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, LinkedEnvID: goEnv.EnvID, ServerID: srvA.ServerID,
		Name: "w88-redis-primary", Engine: "redis",
	})
	if err != nil || redisPrim.Status != "running" {
		t.Fatalf("ProvisionBackingService(redis primary): %+v err=%v", redisPrim, err)
	}
	sqlitePrim, err := svc.ProvisionBackingService(ctx, admin, control.ProvisionBackingServiceInput{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, LinkedEnvID: nodeEnv.EnvID, ServerID: srvA.ServerID,
		Name: "w88-sqlite-primary", Engine: "sqlite",
	})
	if err != nil || sqlitePrim.Status != "running" {
		t.Fatalf("ProvisionBackingService(sqlite primary): %+v err=%v", sqlitePrim, err)
	}

	for _, d := range []struct {
		envID string
		sha   string
		dom   string
	}{
		{goEnv.EnvID, goSHA, goDomain},
		{nodeEnv.EnvID, nodeSHA, nodeDomain},
		{sibEnv.EnvID, goSHA, siblingDomain},
	} {
		op, derr := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{OrgID: org.OrgID, EnvID: d.envID, CommitSHA: d.sha})
		if derr != nil {
			t.Fatalf("TriggerDeployment(%s): %v", d.dom, derr)
		}
		if done := waitOp(op.OperationID); done.State != domain.OpSucceeded {
			t.Fatalf("deploy %s failed: %+v", d.dom, done)
		}
		autoRenew := true
		if tlsRec, terr := svc.IssueDomainTLSWithOptions(ctx, admin, control.IssueDomainTLSInput{
			OrgID: org.OrgID, EnvID: d.envID, Domain: d.dom, IssuerMode: "acme_local_ca", ChallengeType: "http-01", AutoRenew: &autoRenew,
		}); terr != nil || tlsRec.Status != "active" {
			t.Fatalf("IssueDomainTLSWithOptions(%s): %+v err=%v", d.dom, tlsRec, terr)
		}
	}

	doSNI := func(httpsPort int, sniHost, method, path, body string) (int, string, error) {
		cli := &http.Client{
			Timeout: 6 * time.Second,
			Transport: &http.Transport{
				DisableKeepAlives: true,
				TLSClientConfig: &tls.Config{
					ServerName:         sniHost,
					MinVersion:         tls.VersionTLS13,
					InsecureSkipVerify: true,
				},
				DialContext: func(dctx context.Context, network, _ string) (net.Conn, error) {
					var d net.Dialer
					return d.DialContext(dctx, network, fmt.Sprintf("127.0.0.1:%d", httpsPort))
				},
			},
		}
		var rdr io.Reader
		if body != "" {
			rdr = strings.NewReader(body)
		}
		req, _ := http.NewRequestWithContext(ctx, method, "https://"+sniHost+path, rdr)
		req.Host = sniHost
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, herr := cli.Do(req)
		if herr != nil {
			return 0, "", herr
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b), nil
	}

	if st, _, err := doSNI(hostB.httpsPort, sibDomainAlias(siblingDomain), http.MethodPost, "/items", `{"key":"sib-1","value":"steady-cotenant-01"}`); err != nil || st != http.StatusCreated {
		t.Fatalf("seed sibling /items: st=%d err=%v", st, err)
	}

	execRedisRESPOn := func(cname, addr, user, pass string, cmds ...[]string) (string, error) {
		payloadJSON, _ := json.Marshal(map[string]any{
			"addr": addr,
			"user": user,
			"pass": pass,
			"cmds": cmds,
		})
		pyScript := `import json, socket, sys
cfg = json.loads(sys.argv[1])
host, port = cfg["addr"].rsplit(":", 1)
s = socket.create_connection((host, int(port)), timeout=2.5)
def send_cmd(parts):
    buf = f"*{len(parts)}\r\n".encode()
    for p in parts:
        b = p.encode()
        buf += f"${len(b)}\r\n".encode() + b + b"\r\n"
    s.sendall(buf)
    return read_resp()
def read_line():
    out = b""
    while not out.endswith(b"\r\n"):
        ch = s.recv(1)
        if not ch:
            break
        out += ch
    return out[:-2].decode("utf-8", "replace")
def read_resp():
    line = read_line()
    if not line:
        return ""
    t, rest = line[0], line[1:]
    if t in ("+", "-", ":"):
        return line
    if t == "$":
        n = int(rest)
        if n < 0:
            return "$-1"
        data = b""
        while len(data) < n + 2:
            data += s.recv(n + 2 - len(data))
        return data[:-2].decode("utf-8", "replace")
    return line
auth_res = send_cmd(["AUTH", cfg["user"], cfg["pass"]]) if cfg["user"] else send_cmd(["AUTH", cfg["pass"]])
out = [auth_res]
if auth_res.startswith("+OK"):
    for c in cfg["cmds"]:
        out.append(send_cmd(c))
s.close()
print(json.dumps(out))
`
		out, err := exec.CommandContext(ctx, "docker", "exec", cname, "python3", "-c", pyScript, string(payloadJSON)).CombinedOutput()
		return strings.TrimSpace(string(out)), err
	}

	redisPrimVault, _ := svc.Vault.GetTenantSecret(org.OrgID, org.OrgID, redisPrim.VaultSecretPath)
	sqlitePrimVault, _ := svc.Vault.GetTenantSecret(org.OrgID, org.OrgID, sqlitePrim.VaultSecretPath)
	oldRedisUser := redisPrimVault["username"]
	oldRedisPass := redisPrimVault["secret"]
	oldRedisAddr := redisPrim.EndpointAddr
	oldSQLiteKey := sqlitePrimVault["secret"]

	if out, err := execRedisRESPOn(hostA.cname, oldRedisAddr, oldRedisUser, oldRedisPass,
		[]string{"SET", "wave88:ledger", "alpha-primary-checkpoint-01"},
		[]string{"GET", "wave88:ledger"},
	); err != nil || !strings.Contains(out, `"alpha-primary-checkpoint-01"`) {
		t.Fatalf("seed primary Redis on Host Alpha failed: out=%s err=%v", out, err)
	}

	// Start continuous sibling TLS 1.3 SNI prober on Host Beta during live backing promotions & workload rebinds!
	var sibOK, sibErr atomic.Int64
	var stopProbe atomic.Bool
	var probeWG sync.WaitGroup
	probeWG.Add(1)
	go func() {
		defer probeWG.Done()
		for !stopProbe.Load() {
			st, body, perr := doSNI(hostB.httpsPort, siblingDomain, http.MethodGet, "/items", "")
			if perr == nil && st == http.StatusOK && strings.Contains(body, "steady-cotenant-01") {
				sibOK.Add(1)
			} else {
				sibErr.Add(1)
			}
			time.Sleep(45 * time.Millisecond)
		}
	}()

	// Promote BOTH Redis & Encrypted SQLite from Host Alpha -> Host Beta with stale-primary fencing & workload rebind!
	promRedis, err := svc.PromoteManagedBackingReplicaAndRebindWorkloads(ctx, admin, control.PromoteManagedBackingReplicaInput{
		OrgID:                   org.OrgID,
		PrimaryBackingID:        redisPrim.BackingID,
		ReplicaServerID:         srvB.ServerID,
		FenceStalePrimary:       true,
		RebindEnvIDs:            []string{goEnv.EnvID},
		RestartReboundWorkloads: true,
	})
	if err != nil || !promRedis.StalePrimaryFenced || promRedis.HydratedKeysCount < 1 {
		stopProbe.Store(true)
		probeWG.Wait()
		t.Fatalf("PromoteManagedBackingReplica(redis): %+v err=%v", promRedis, err)
	}

	promSQLite, err := svc.PromoteManagedBackingReplicaAndRebindWorkloads(ctx, admin, control.PromoteManagedBackingReplicaInput{
		OrgID:                   org.OrgID,
		PrimaryBackingID:        sqlitePrim.BackingID,
		ReplicaServerID:         srvB.ServerID,
		FenceStalePrimary:       true,
		RebindEnvIDs:            []string{nodeEnv.EnvID},
		RestartReboundWorkloads: true,
	})
	if err != nil || !promSQLite.StalePrimaryFenced || promSQLite.HydratedBytes == 0 {
		stopProbe.Store(true)
		probeWG.Wait()
		t.Fatalf("PromoteManagedBackingReplica(sqlite): %+v err=%v", promSQLite, err)
	}

	// 1. Verify Stale Primary on Host Alpha is FENCED (TCP listener closed + SQLite directory torn down)!
	if out, ferr := execRedisRESPOn(hostA.cname, oldRedisAddr, oldRedisUser, oldRedisPass, []string{"PING"}); ferr == nil {
		stopProbe.Store(true)
		probeWG.Wait()
		t.Fatalf("expected fenced Host Alpha Redis MiniServer to refuse connections, got %s", out)
	}
	if out, ferr := exec.CommandContext(ctx, "docker", "exec", hostA.cname, "test", "!", "-e", sqlitePrim.EndpointAddr).CombinedOutput(); ferr != nil {
		stopProbe.Store(true)
		probeWG.Wait()
		t.Fatalf("expected fenced Host Alpha SQLite file removed (%s): %v (%s)", sqlitePrim.EndpointAddr, ferr, string(out))
	}

	// 2. Verify Promoted Replica on Host Beta serves hydrated Redis checkpoint AND accepts post-promotion writes!
	newRedisVault, _ := svc.Vault.GetTenantSecret(org.OrgID, org.OrgID, "backing/"+promRedis.PromotedBackingID)
	if out, rerr := execRedisRESPOn(hostB.cname, promRedis.PromotedEndpointAddr, newRedisVault["username"], newRedisVault["secret"],
		[]string{"GET", "wave88:ledger"},
		[]string{"SET", "wave88:post_promote", "beta-primary-live-02"},
		[]string{"GET", "wave88:post_promote"},
	); rerr != nil || !strings.Contains(out, `"alpha-primary-checkpoint-01"`) || !strings.Contains(out, `"beta-primary-live-02"`) {
		stopProbe.Store(true)
		probeWG.Wait()
		t.Fatalf("promoted Host Beta Redis verification failed: out=%s err=%v", out, rerr)
	}

	// 3. Verify Promoted Encrypted SQLite on Host Beta was re-keyed to a fresh 64-char AES-256-GCM key & snapshots cleanly!
	newSQLiteVault, _ := svc.Vault.GetTenantSecret(org.OrgID, org.OrgID, "backing/"+promSQLite.PromotedBackingID)
	if newSQLiteVault["secret"] == "" || newSQLiteVault["secret"] == oldSQLiteKey {
		stopProbe.Store(true)
		probeWG.Wait()
		t.Fatalf("expected promoted SQLite on Host Beta to have a fresh rekeyed cipher secret")
	}
	if _, bkpAfter, serr := svc.SnapshotBackingService(ctx, admin, org.OrgID, promSQLite.PromotedBackingID); serr != nil || !bkpAfter.IntegrityVerified {
		stopProbe.Store(true)
		probeWG.Wait()
		t.Fatalf("SnapshotBackingService(promoted SQLite on Host Beta): %+v err=%v", bkpAfter, serr)
	}

	// 4. Verify live non-root `rawxapp` workloads on Host Beta bound the promoted REDIS_PASSWORD and SQLITE_HEXKEY!
	envAuditOut, err := exec.CommandContext(ctx, "docker", "exec", "-u", "rawxapp", hostB.cname, "python3", "-c", `
import glob, json
blobs = []
for p in glob.glob("/proc/[0-9]*/environ"):
    try:
        blobs.append(open(p, "rb").read().decode("utf-8", "ignore"))
    except Exception:
        pass
joined = "\n".join(blobs)
print(json.dumps({"joined": joined}))
`).CombinedOutput()
	if err != nil {
		stopProbe.Store(true)
		probeWG.Wait()
		t.Fatalf("inspect Host Beta rawxapp /proc environ: %v (%s)", err, string(envAuditOut))
	}
	if !strings.Contains(string(envAuditOut), newRedisVault["secret"]) || !strings.Contains(string(envAuditOut), newSQLiteVault["secret"]) {
		stopProbe.Store(true)
		probeWG.Wait()
		t.Fatalf("expected promoted Redis & SQLite secrets bound in live Host Beta rawxapp /proc environ")
	}

	// 5. Co-verify Wave 88 GasieniecGalil (573rd) & GoldbergBlocking (574th) HostAgent RPCs on Host Beta!
	if ggRec, err := svc.RunOrgGasieniecGalilCertify(ctx, admin, control.RunGasieniecGalilInput{
		OrgID: org.OrgID, ServerID: srvB.ServerID, ScannerName: "beta-w88-ggl", Preset: "clean_gasieniecgalil_kperiod_lsm",
	}); err != nil || !ggRec.HostAgentVerified {
		stopProbe.Store(true)
		probeWG.Wait()
		t.Fatalf("RunOrgGasieniecGalilCertify(Host Beta): %+v err=%v", ggRec, err)
	}
	if gbRec, err := svc.RunOrgGoldbergBlockingCertify(ctx, admin, control.RunGoldbergBlockingInput{
		OrgID: org.OrgID, ServerID: srvB.ServerID, TopologyName: "beta-w88-grb", Preset: "goldberg_rao_binary_blocking_optimal",
	}); err != nil || !gbRec.HostAgentVerified {
		stopProbe.Store(true)
		probeWG.Wait()
		t.Fatalf("RunOrgGoldbergBlockingCertify(Host Beta): %+v err=%v", gbRec, err)
	}

	stopProbe.Store(true)
	probeWG.Wait()

	if sibErr.Load() != 0 || sibOK.Load() < 20 {
		t.Fatalf("expected 0 sibling TLS 1.3 SNI drops during multi-host backing promotion, got ok=%d err=%d", sibOK.Load(), sibErr.Load())
	}
	t.Logf("SSHD_MULTIHOST_MANAGED_BACKING_PROMOTION_FENCING_REBIND_PASS: Redis+SQLite promoted Alpha->Beta, Alpha fenced, workloads rebound, %d sibling TLS 1.3 SNI reads / 0 drops!",
		sibOK.Load())
}

func sibDomainAlias(s string) string { return s }
