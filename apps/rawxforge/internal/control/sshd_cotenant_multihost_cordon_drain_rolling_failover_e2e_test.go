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
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/control"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/profiles"
)

// TestDisposableSSHDCoTenantMultiHostCordonInFlightDrainAndRollingFailoverE2E exercises on two
// independent disposable linux/amd64 OpenSSH containers (`Host Alpha` + `Host Beta`) enrolled via `run-authorized-hostinger-cutover.sh`:
//  1. Co-tenant `RawNode` (`pool-node.wave78.pilot.internal`) + `RawGo` (`pool-go.wave78.pilot.internal`)
//     2-host non-root `rawxapp` cluster pools serving RFC 8555 ACME TLS 1.3 SNI across both Linux hosts.
//  2. FOUR concurrent in-flight `/slow-work` (`700ms`) TLS 1.3 SNI requests held open on `Host Alpha` when
//     `server-drain` (`--wait-ms 5000`) cordons `Host Alpha` -> all 4 concurrent in-flight TLS 1.3 requests
//     finish `200 OK` (`drained_gracefully: true`), `Host Alpha` `/_rawxforge/healthz` switches to `503`
//     (`X-RawGo-Host-Drain: draining`), and BOTH co-tenant environments fail over `ObservedHTTPSAddr` to
//     `Host Beta` with `0` dropped continuous TLS 1.3 client probes!
//  3. Rolling `v2.0.0` deployment (`TriggerDeployment`) executed while `Host Alpha` is cordoned — verifying
//     the control plane skips cordoned `Host Alpha`, promotes `v2.0.0` cleanly on active `Host Beta`, and keeps
//     `ObservedHTTPSAddr` pinned to `Host Beta` (`0` traffic drops!).
//  4. `server-uncordon` on `Host Alpha` followed by `v3.0.0` 2-host rolling pool deployment + `ProbeEnvironmentCluster`
//     proving full `2/2` multi-host convergence on `v3.0.0`.
func TestDisposableSSHDCoTenantMultiHostCordonInFlightDrainAndRollingFailoverE2E(t *testing.T) {
	for _, bin := range []string{"docker", "ssh-keygen", "ssh", "python3"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s not installed; skipping multi-host co-tenant cordon/drain rolling E2E", bin)
		}
	}
	if err := exec.Command("docker", "image", "inspect", "rf-sshd-vps:local").Run(); err != nil {
		t.Skip("rf-sshd-vps:local image not present; skipping multi-host co-tenant cordon/drain rolling E2E")
	}

	ctx := context.Background()
	baseDir := t.TempDir()
	dataDir := filepath.Join(baseDir, "w78-drain-control-data")
	kitAlpha := filepath.Join(baseDir, "w78-alpha-kit")
	kitBeta := filepath.Join(baseDir, "w78-beta-kit")

	appRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve appRoot: %v", err)
	}
	rawgoRoot, err := filepath.Abs(filepath.Join(appRoot, "..", ".."))
	if err != nil {
		t.Fatalf("resolve rawgoRoot: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-w78-drain-cli")
	buildCmd := exec.CommandContext(ctx, "go", "build", "-o", cliBin, "./cmd/rawxforge")
	buildCmd.Dir = appRoot
	if out, berr := buildCmd.CombinedOutput(); berr != nil {
		t.Fatalf("go build rawxforge CLI: %v\n%s", berr, string(out))
	}

	const nodePoolDomain = "pool-node.wave78.pilot.internal"
	const goPoolDomain = "pool-go.wave78.pilot.internal"

	for _, k := range []struct {
		dir  string
		id   string
		name string
	}{
		{kitAlpha, "srv_sshd_w78_alpha_01", "sshd-w78-alpha-01"},
		{kitBeta, "srv_sshd_w78_beta_02", "sshd-w78-beta-02"},
	} {
		if out, err := exec.CommandContext(ctx, cliBin,
			"pilot-kit",
			"--app-root", appRoot,
			"--data-dir", dataDir,
			"--out", k.dir,
			"--server-id", k.id,
			"--name", k.name,
			"--arch", "amd64",
			"--pilot-domain", nodePoolDomain,
		).CombinedOutput(); err != nil {
			t.Fatalf("pilot-kit(%s) failed: %v\n%s", k.name, err, string(out))
		}
		if preflightOut, err := exec.CommandContext(ctx, cliBin, "pilot-preflight", "--kit", k.dir).CombinedOutput(); err != nil || !strings.Contains(string(preflightOut), `"ok": true`) {
			t.Fatalf("pilot-preflight(%s) failed: %v\n%s", k.name, err, string(preflightOut))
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

	type sshdPoolHost struct {
		cname     string
		sshPort   int
		rpcPort   int
		httpPort  int
		httpsPort int
		rawToken  string
		certPEM   string
	}
	bootPoolHost := func(tag, kitDir string) sshdPoolHost {
		t.Helper()
		h := sshdPoolHost{
			cname:     fmt.Sprintf("rf-sshd-w78pool-%s-%d", tag, time.Now().UnixNano()%100000),
			sshPort:   reserveFreeLocalTCPPort(t),
			rpcPort:   reserveFreeLocalTCPPort(t),
			httpPort:  reserveFreeLocalTCPPort(t),
			httpsPort: reserveFreeLocalTCPPort(t),
		}
		legacyHTTP := reserveFreeLocalTCPPort(t)
		legacyHTTPS := reserveFreeLocalTCPPort(t)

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
			"-p", fmt.Sprintf("127.0.0.1:%d:80", legacyHTTP),
			"-p", fmt.Sprintf("127.0.0.1:%d:443", legacyHTTPS),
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
		t.Cleanup(func() {
			_ = exec.Command("docker", "rm", "-f", h.cname).Run()
		})

		authBootstrap := fmt.Sprintf(
			"mkdir -p /root/.ssh && chmod 700 /root/.ssh && printf '%%s\\n' %q >/root/.ssh/authorized_keys && chmod 600 /root/.ssh/authorized_keys",
			strings.TrimSpace(string(pubKeyBytes)),
		)
		if out, err := exec.CommandContext(ctx, "docker", "exec", h.cname, "sh", "-c", authBootstrap).CombinedOutput(); err != nil {
			t.Fatalf("authorize ssh key (%s): %v (%s)", h.cname, err, string(out))
		}
		for time.Now().Before(time.Now().Add(12 * time.Second)) {
			if c, derr := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", h.sshPort), 300*time.Millisecond); derr == nil {
				_ = c.Close()
				break
			}
			time.Sleep(100 * time.Millisecond)
		}

		cutoverCmd := exec.CommandContext(ctx, "bash", filepath.Join(kitDir, "run-authorized-hostinger-cutover.sh"))
		cutoverCmd.Env = append(os.Environ(),
			"HOSTINGER_VPS_SSH=root@127.0.0.1",
			fmt.Sprintf("HOSTINGER_SSH_PORT=%d", h.sshPort),
			"HOSTINGER_SSH_KEY="+keyPath,
			"HOSTINGER_KNOWN_HOSTS="+knownHostsPath,
			"RAWXFORGE_AGENT_DST=/var/lib/rawxforge/bin/rawxforge-agent",
		)
		if out, err := cutoverCmd.CombinedOutput(); err != nil {
			t.Fatalf("cutover (%s) failed: %v\n%s", h.cname, err, string(out))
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
`, h.httpPort, h.httpsPort)
		if out, err := exec.CommandContext(ctx, "docker", "exec", h.cname, "bash", "-c", rebindScript).CombinedOutput(); err != nil {
			t.Fatalf("rebind edge ports (%s): %v (%s)", h.cname, err, string(out))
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

	hostA := bootPoolHost("alpha", kitAlpha)
	hostB := bootPoolHost("beta", kitBeta)

	svc, err := control.New(control.Options{
		AppRoot:            appRoot,
		RawGoRoot:          rawgoRoot,
		DataDir:            dataDir,
		HTTPAddr:           "127.0.0.1:0",
		BootstrapToken:     "rfboot_w78_pool_0123456789abcdef",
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
		"rfboot_w78_pool_0123456789abcdef",
		"pool-w78@firstprinciplelab.test",
		"Wave 78 Pool Drain Architect",
		"FirstPrinciple#2026!",
		"Bootstrap Org",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}
	org, err := svc.CreateOrganization(ctx, admin, "First Principle Multi-Host Co-Tenant Drain Lab", "pool-w78@firstprinciplelab.test", "scale")
	if err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}

	srvA, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "sshd-w78-alpha-01", "us-east", fmt.Sprintf("127.0.0.1:%d", hostA.rpcPort), hostA.rawToken, hostA.certPEM)
	if err != nil || srvA.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer(srvA): %+v err=%v", srvA, err)
	}
	srvB, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "sshd-w78-beta-02", "eu-central", fmt.Sprintf("127.0.0.1:%d", hostB.rpcPort), hostB.rawToken, hostB.certPEM)
	if err != nil || srvB.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer(srvB): %+v err=%v", srvB, err)
	}

	_, apiTok, err := svc.MintAPIToken(ctx, admin, org.OrgID, "w78-drain-cli-tok", domain.RoleOperator, 7)
	if err != nil {
		t.Fatalf("MintAPIToken: %v", err)
	}
	baseURL := "http://" + svc.Addr()
	runCLI := func(args ...string) string {
		t.Helper()
		full := append([]string{args[0], "--server", baseURL, "--token", apiTok}, args[1:]...)
		cmd := exec.CommandContext(ctx, cliBin, full...)
		out, cerr := cmd.CombinedOutput()
		if cerr != nil {
			t.Fatalf("CLI %v failed: %v\n%s", args, cerr, string(out))
		}
		return string(out)
	}
	waitOp := func(opID string) {
		t.Helper()
		wctx, cancel := context.WithTimeout(ctx, 240*time.Second)
		defer cancel()
		done, werr := svc.WaitForOperation(wctx, org.OrgID, opID)
		if werr != nil || done.State != domain.OpSucceeded {
			t.Fatalf("operation %s failed: %+v err=%v", opID, done, werr)
		}
	}

	proj, _ := svc.CreateProject(ctx, admin, org.OrgID, "Wave 78 Co-Tenant Cordon & Rolling Pool", "Concurrent Drain + Active-Pool Rolling Deploy + Uncordon Convergence")

	// 1A. Co-Tenant A: RawNode MVC 2-host pool with 700ms `/slow-work` endpoint
	nodeRepoDir := filepath.Join(baseDir, "rawnode-pool-repo")
	if _, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", nodeRepoDir, svc.HostEnvironment()); err != nil {
		t.Fatalf("MaterializeRepresentativeRepo(RawNode): %v", err)
	}
	serverMJSBytes, _ := os.ReadFile(filepath.Join(nodeRepoDir, "server.mjs"))
	slowRoute := `
app.get('/slow-work', async (_req, res) => {
  await new Promise((r) => setTimeout(r, 700));
  return res.status(200).json({ ok: true, release: meta.release, drained_gracefully: true });
});
`
	patchedMJS := strings.Replace(
		string(serverMJSBytes),
		"const nodeHandler = rawnodeHttpMod.createNodeHandler(app);",
		slowRoute+"\nconst nodeHandler = rawnodeHttpMod.createNodeHandler(app);",
		1,
	)
	nodeV1SHA := commitRepoFiles(t, ctx, nodeRepoDir, "feat: add 700ms /slow-work endpoint", map[string]string{
		"server.mjs": patchedMJS,
	})
	nodeRepoRec, _ := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", "Pool RawNode", "fpl/pool-rawnode", nodeRepoDir, "main", "", "", false)
	nodeSvcRec, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "pool-rawnode-api",
		Framework: domain.FrameworkRawNode, CompositionMode: "mvc", RepoID: nodeRepoRec.RepoID, Branch: "main",
	})
	nodeEnv, err := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: nodeSvcRec.ServiceID, ServerID: srvA.ServerID,
		Name: "RawNode Pool Prod", Kind: "production", Domain: nodePoolDomain, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})
	if err != nil {
		t.Fatalf("CreateEnvironment(nodeEnv): %v", err)
	}
	nodeEnv, err = svc.UpdateEnvironmentClusterPool(ctx, admin, org.OrgID, nodeEnv.EnvID, []string{srvB.ServerID}, 1)
	if err != nil || len(nodeEnv.EffectiveServerIDs()) != 2 {
		t.Fatalf("UpdateEnvironmentClusterPool(nodeEnv): %+v err=%v", nodeEnv, err)
	}
	opNodeV1, err := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{OrgID: org.OrgID, EnvID: nodeEnv.EnvID, CommitSHA: nodeV1SHA})
	if err != nil {
		t.Fatalf("TriggerDeployment(nodeEnv v1): %v", err)
	}
	waitOp(opNodeV1.OperationID)

	autoRenew := true
	if tlsNode, err := svc.IssueDomainTLSWithOptions(ctx, admin, control.IssueDomainTLSInput{
		OrgID: org.OrgID, EnvID: nodeEnv.EnvID, Domain: nodePoolDomain, IssuerMode: "acme_local_ca", ChallengeType: "dns-01", AutoRenew: &autoRenew,
	}); err != nil || tlsNode.Status != "active" {
		t.Fatalf("IssueDomainTLSWithOptions(nodeEnv): %+v err=%v", tlsNode, err)
	}

	// 1B. Co-Tenant B: RawGo MVC 2-host pool across the exact same two Linux servers (`srvA` + `srvB`)!
	goRepoDir := filepath.Join(baseDir, "rawgo-pool-repo")
	goV1SHA, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawGo, "mvc", goRepoDir, svc.HostEnvironment())
	if err != nil {
		t.Fatalf("MaterializeRepresentativeRepo(RawGo): %v", err)
	}
	goRepoRec, _ := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", "Pool RawGo", "fpl/pool-rawgo", goRepoDir, "main", "", "", false)
	goSvcRec, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "pool-rawgo-api",
		Framework: domain.FrameworkRawGo, CompositionMode: "mvc", RepoID: goRepoRec.RepoID, Branch: "main",
	})
	goEnv, err := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: goSvcRec.ServiceID, ServerID: srvA.ServerID,
		Name: "RawGo Pool Prod", Kind: "production", Domain: goPoolDomain, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})
	if err != nil {
		t.Fatalf("CreateEnvironment(goEnv): %v", err)
	}
	goEnv, err = svc.UpdateEnvironmentClusterPool(ctx, admin, org.OrgID, goEnv.EnvID, []string{srvB.ServerID}, 1)
	if err != nil || len(goEnv.EffectiveServerIDs()) != 2 {
		t.Fatalf("UpdateEnvironmentClusterPool(goEnv): %+v err=%v", goEnv, err)
	}
	opGoV1, err := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{OrgID: org.OrgID, EnvID: goEnv.EnvID, CommitSHA: goV1SHA})
	if err != nil {
		t.Fatalf("TriggerDeployment(goEnv v1): %v", err)
	}
	waitOp(opGoV1.OperationID)

	if tlsGo, err := svc.IssueDomainTLSWithOptions(ctx, admin, control.IssueDomainTLSInput{
		OrgID: org.OrgID, EnvID: goEnv.EnvID, Domain: goPoolDomain, IssuerMode: "acme_local_ca", ChallengeType: "dns-01", AutoRenew: &autoRenew,
	}); err != nil || tlsGo.Status != "active" {
		t.Fatalf("IssueDomainTLSWithOptions(goEnv): %+v err=%v", tlsGo, err)
	}

	doHTTPSAddr := func(addr, sniDomain, method, path, body string) (int, http.Header, string, error) {
		httpsCli := &http.Client{
			Timeout: 8 * time.Second,
			Transport: &http.Transport{
				DisableKeepAlives: true,
				TLSClientConfig: &tls.Config{
					MinVersion:         tls.VersionTLS13,
					ServerName:         sniDomain,
					InsecureSkipVerify: true,
				},
			},
		}
		var rdr io.Reader
		if body != "" {
			rdr = bytes.NewBufferString(body)
		}
		req, _ := http.NewRequestWithContext(ctx, method, "https://"+addr+path, rdr)
		req.Host = sniDomain
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, herr := httpsCli.Do(req)
		if herr != nil {
			return 0, nil, "", herr
		}
		raw, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		return resp.StatusCode, resp.Header, string(raw), nil
	}

	alphaHTTPS := fmt.Sprintf("127.0.0.1:%d", hostA.httpsPort)
	betaHTTPS := fmt.Sprintf("127.0.0.1:%d", hostB.httpsPort)

	for _, addr := range []string{alphaHTTPS, betaHTTPS} {
		for _, dom := range []string{nodePoolDomain, goPoolDomain} {
			code, _, body, herr := doHTTPSAddr(addr, dom, http.MethodGet, "/version", "")
			if herr != nil || code != http.StatusOK || !strings.Contains(body, `"v1.0.0"`) {
				t.Fatalf("expected initial 200 OK v1.0.0 on %s (%s), got code=%d err=%v body=%s", addr, dom, code, herr, body)
			}
		}
	}

	// Start continuous TLS 1.3 SNI client following `ObservedHTTPSAddr` across BOTH co-tenant domains!
	var currentPrimaryHTTPS atomic.Value
	currentPrimaryHTTPS.Store(alphaHTTPS)
	stopTraffic := make(chan struct{})
	var trafficWG sync.WaitGroup
	var totalTraffic, droppedTraffic atomic.Int64
	trafficWG.Add(1)
	go func() {
		defer trafficWG.Done()
		for {
			select {
			case <-stopTraffic:
				return
			default:
			}
			addr := currentPrimaryHTTPS.Load().(string)
			for _, dom := range []string{nodePoolDomain, goPoolDomain} {
				code, _, _, herr := doHTTPSAddr(addr, dom, http.MethodGet, "/healthz", "")
				totalTraffic.Add(1)
				if herr != nil || code != http.StatusOK {
					droppedTraffic.Add(1)
				}
			}
			time.Sleep(55 * time.Millisecond)
		}
	}()

	// 2. Open FOUR concurrent 700ms TLS 1.3 `/slow-work` requests on Host Alpha and invoke `server-drain`!
	const concurrentSlow = 4
	slowCodes := make([]int, concurrentSlow)
	slowBodies := make([]string, concurrentSlow)
	slowErrs := make([]error, concurrentSlow)
	var slowWG sync.WaitGroup
	for i := 0; i < concurrentSlow; i++ {
		idx := i
		slowWG.Add(1)
		go func() {
			defer slowWG.Done()
			slowCodes[idx], _, slowBodies[idx], slowErrs[idx] = doHTTPSAddr(alphaHTTPS, nodePoolDomain, http.MethodGet, "/slow-work", "")
		}()
	}
	time.Sleep(140 * time.Millisecond) // Guarantee all 4 `/slow-work` TLS 1.3 connections are actively in-flight on Host Alpha!

	drainStart := time.Now()
	drainOut := runCLI("server-drain", "--org-id", org.OrgID, "--server-id", srvA.ServerID, "--reason", "Kernel 6.12 eBPF security livepatch", "--wait-ms", "6000")
	drainDur := time.Since(drainStart)

	afterDrainNode, err := svc.ProbeEnvironmentCluster(ctx, admin, org.OrgID, nodeEnv.EnvID)
	if err != nil {
		t.Fatalf("ProbeEnvironmentCluster(nodeEnv) after drain: %v", err)
	}
	afterDrainGo, err := svc.ProbeEnvironmentCluster(ctx, admin, org.OrgID, goEnv.EnvID)
	if err != nil {
		t.Fatalf("ProbeEnvironmentCluster(goEnv) after drain: %v", err)
	}
	if afterDrainNode.ObservedHTTPSAddr != betaHTTPS || afterDrainGo.ObservedHTTPSAddr != betaHTTPS {
		t.Fatalf("expected BOTH co-tenant envs failed over to Host Beta (%s), got node=%q go=%q", betaHTTPS, afterDrainNode.ObservedHTTPSAddr, afterDrainGo.ObservedHTTPSAddr)
	}
	currentPrimaryHTTPS.Store(afterDrainNode.ObservedHTTPSAddr)

	slowWG.Wait()
	for i := 0; i < concurrentSlow; i++ {
		if slowErrs[i] != nil || slowCodes[i] != http.StatusOK || !strings.Contains(slowBodies[i], `"drained_gracefully":true`) {
			t.Fatalf("concurrent /slow-work #%d dropped during cordon: code=%d err=%v body=%s", i, slowCodes[i], slowErrs[i], slowBodies[i])
		}
	}
	if drainDur < 350*time.Millisecond || !strings.Contains(drainOut, `"drained": true`) || !strings.Contains(drainOut, `"RawNode Pool Prod"`) || !strings.Contains(drainOut, `"RawGo Pool Prod"`) {
		t.Fatalf("expected server-drain to wait for 4 active requests and fail over both co-tenant envs (dur=%v): %s", drainDur, drainOut)
	}

	// Verify cordoned Host Alpha `/_rawxforge/healthz` returns 503 with `X-RawGo-Host-Drain: draining`!
	hzCode, hzHdr, _, hzErr := doHTTPSAddr(alphaHTTPS, nodePoolDomain, http.MethodGet, "/_rawxforge/healthz", "")
	if hzErr != nil || hzCode != http.StatusServiceUnavailable || hzHdr.Get("X-RawGo-Host-Drain") != "draining" {
		t.Fatalf("expected 503 + X-RawGo-Host-Drain: draining on cordoned Host Alpha, got code=%d hdr=%v err=%v", hzCode, hzHdr, hzErr)
	}

	// 3. Execute rolling `v2.0.0` deployment WHILE Host Alpha is cordoned!
	// Control plane must skip cordoned Host Alpha, deploy v2.0.0 to active Host Beta, and keep ObservedHTTPSAddr on Host Beta!
	nodeV2SHA, err := profiles.CommitRepoReleaseVariant(ctx, domain.FrameworkRawNode, nodeRepoDir, "v2.0.0", false, 1, 1)
	if err != nil {
		t.Fatalf("CommitRepoReleaseVariant(v2): %v", err)
	}
	opNodeV2, err := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{OrgID: org.OrgID, EnvID: nodeEnv.EnvID, CommitSHA: nodeV2SHA})
	if err != nil {
		t.Fatalf("TriggerDeployment(nodeEnv v2 while cordoned): %v", err)
	}
	waitOp(opNodeV2.OperationID)

	probeAfterV2, err := svc.ProbeEnvironmentCluster(ctx, admin, org.OrgID, nodeEnv.EnvID)
	if err != nil || probeAfterV2.ObservedHTTPSAddr != betaHTTPS || probeAfterV2.HostStatuses[srvA.ServerID].HealthState != "draining" || probeAfterV2.HostStatuses[srvB.ServerID].HealthState != "healthy" {
		t.Fatalf("expected ObservedHTTPSAddr pinned to Host Beta with Alpha=draining & Beta=healthy after v2 deploy, got %+v err=%v", probeAfterV2, err)
	}
	if code, _, body, herr := doHTTPSAddr(betaHTTPS, nodePoolDomain, http.MethodGet, "/version", ""); herr != nil || code != http.StatusOK || !strings.Contains(body, `"v2.0.0"`) {
		t.Fatalf("expected Host Beta serving v2.0.0 over TLS 1.3, got code=%d body=%s err=%v", code, body, herr)
	}

	// 4. Uncordon Host Alpha (`server-uncordon`) + roll out `v3.0.0` across BOTH active hosts -> verify 2/2 convergence!
	uncordonOut := runCLI("server-uncordon", "--org-id", org.OrgID, "--server-id", srvA.ServerID)
	if !strings.Contains(uncordonOut, `"cordoned": false`) {
		t.Fatalf("unexpected server-uncordon output: %s", uncordonOut)
	}

	nodeV3SHA, err := profiles.CommitRepoReleaseVariant(ctx, domain.FrameworkRawNode, nodeRepoDir, "v3.0.0", false, 1, 1)
	if err != nil {
		t.Fatalf("CommitRepoReleaseVariant(v3): %v", err)
	}
	opNodeV3, err := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{OrgID: org.OrgID, EnvID: nodeEnv.EnvID, CommitSHA: nodeV3SHA})
	if err != nil {
		t.Fatalf("TriggerDeployment(nodeEnv v3 full pool): %v", err)
	}
	waitOp(opNodeV3.OperationID)

	finalProbe, err := svc.ProbeEnvironmentCluster(ctx, admin, org.OrgID, nodeEnv.EnvID)
	if err != nil || finalProbe.HostStatuses[srvA.ServerID].HealthState != "healthy" || finalProbe.HostStatuses[srvB.ServerID].HealthState != "healthy" {
		t.Fatalf("expected 2/2 healthy hosts after uncordon + v3 rollout, got %+v err=%v", finalProbe, err)
	}
	for _, addr := range []string{alphaHTTPS, betaHTTPS} {
		if code, _, body, herr := doHTTPSAddr(addr, nodePoolDomain, http.MethodGet, "/version", ""); herr != nil || code != http.StatusOK || !strings.Contains(body, `"v3.0.0"`) {
			t.Fatalf("expected %s serving v3.0.0 after uncordon convergence, got code=%d body=%s err=%v", addr, code, body, herr)
		}
	}

	close(stopTraffic)
	trafficWG.Wait()
	if totalTraffic.Load() < 30 || droppedTraffic.Load() != 0 {
		t.Fatalf("expected >=30 continuous co-tenant TLS 1.3 requests with 0 drops across cordon/drain/rolling-deploy/uncordon, got total=%d drops=%d", totalTraffic.Load(), droppedTraffic.Load())
	}
}
