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

// TestDisposableSSHDHostCordonInFlightDrainAndMultiHostFailoverE2E exercises on two independent
// disposable linux/amd64 OpenSSH hosts (`Host Alpha` + `Host Beta`) enrolled via `run-authorized-hostinger-cutover.sh`:
//  1. Two-host non-root `rawxapp` `RawNode` cluster pool serving RFC 8555 ACME TLS 1.3 SNI with distinct host-mapped edge ports.
//  2. Active slow in-flight TLS 1.3 SNI request (`/slow-work`, 650ms) held open on `Host Alpha` while `server-drain` (`SetServerDrainMode`)
//     cordons `Host Alpha` and evacuates active connections (`wait_ms=4000`) -> `/slow-work` completes `200 OK` with zero connection resets
//     and `server-drain` returns `drained=true, active_in_flight=0, failover_switched_envs=["Drain Pool Prod"]`.
//  3. Cordoned `Host Alpha` `/_rawxforge/healthz` over TLS 1.3 SNI returns `503 Service Unavailable` (`X-RawGo-Host-Drain: draining`),
//     `ObservedHTTPSAddr` automatically fails over from `Host Alpha` to `Host Beta`, and continuous TLS 1.3 client traffic experiences 0 drops.
//  4. Uncordoning `Host Alpha` via `server-uncordon` restores `200 OK` on `Host Alpha` `/_rawxforge/healthz` and returns both cluster hosts to `healthy`.
func TestDisposableSSHDHostCordonInFlightDrainAndMultiHostFailoverE2E(t *testing.T) {
	for _, bin := range []string{"docker", "ssh-keygen", "ssh", "python3"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s not installed; skipping multi-host OpenSSH cordon/drain failover E2E", bin)
		}
	}
	if err := exec.Command("docker", "image", "inspect", "rf-sshd-vps:local").Run(); err != nil {
		t.Skip("rf-sshd-vps:local image not present; skipping multi-host OpenSSH cordon/drain failover E2E")
	}

	ctx := context.Background()
	baseDir := t.TempDir()
	dataDir := filepath.Join(baseDir, "drain-control-data")
	kitAlpha := filepath.Join(baseDir, "drain-alpha-kit")
	kitBeta := filepath.Join(baseDir, "drain-beta-kit")

	appRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve appRoot: %v", err)
	}
	rawgoRoot, err := filepath.Abs(filepath.Join(appRoot, "..", ".."))
	if err != nil {
		t.Fatalf("resolve rawgoRoot: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-drain-cli")
	buildCmd := exec.CommandContext(ctx, "go", "build", "-o", cliBin, "./cmd/rawxforge")
	buildCmd.Dir = appRoot
	if out, berr := buildCmd.CombinedOutput(); berr != nil {
		t.Fatalf("go build rawxforge CLI: %v\n%s", berr, string(out))
	}

	const drainDomain = "drain.fleet.pilot.internal"
	for _, k := range []struct {
		dir  string
		id   string
		name string
	}{
		{kitAlpha, "srv_sshd_drain_alpha_01", "sshd-drain-alpha-01"},
		{kitBeta, "srv_sshd_drain_beta_02", "sshd-drain-beta-02"},
	} {
		if out, err := exec.CommandContext(ctx, cliBin,
			"pilot-kit",
			"--app-root", appRoot,
			"--data-dir", dataDir,
			"--out", k.dir,
			"--server-id", k.id,
			"--name", k.name,
			"--arch", "amd64",
			"--pilot-domain", drainDomain,
		).CombinedOutput(); err != nil {
			t.Fatalf("pilot-kit(%s) failed: %v\n%s", k.name, err, string(out))
		}
		preflightOut, err := exec.CommandContext(ctx, cliBin, "pilot-preflight", "--kit", k.dir).CombinedOutput()
		if err != nil || !strings.Contains(string(preflightOut), `"ok": true`) {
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

	type sshdDrainHost struct {
		cname     string
		sshPort   int
		rpcPort   int
		httpPort  int
		httpsPort int
		rawToken  string
		certPEM   string
	}
	bootSSHDHost := func(tag, kitDir string) sshdDrainHost {
		t.Helper()
		h := sshdDrainHost{
			cname:     fmt.Sprintf("rf-sshd-drain-%s-%d", tag, time.Now().UnixNano()%100000),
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

		// Rebind agent's http_listen/https_listen to its distinct host-mapped ports so both hosts have unique 127.0.0.1:<port> edge addresses!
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

	hostA := bootSSHDHost("alpha", kitAlpha)
	hostB := bootSSHDHost("beta", kitBeta)

	svc, err := control.New(control.Options{
		AppRoot:            appRoot,
		RawGoRoot:          rawgoRoot,
		DataDir:            dataDir,
		HTTPAddr:           "127.0.0.1:0",
		BootstrapToken:     "rfboot_drain_sshd_0123456789abcdef",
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
		"rfboot_drain_sshd_0123456789abcdef",
		"drain-ops@firstprinciplelab.test",
		"Zero-Drop Drain Architect",
		"FirstPrinciple#2026!",
		"Bootstrap Org",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}
	org, err := svc.CreateOrganization(ctx, admin, "First Principle Cordon & Drain Fleet", "drain-ops@firstprinciplelab.test", "scale")
	if err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}

	srvA, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "sshd-drain-alpha-01", "us-east", fmt.Sprintf("127.0.0.1:%d", hostA.rpcPort), hostA.rawToken, hostA.certPEM)
	if err != nil || srvA.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer(srvA): %+v err=%v", srvA, err)
	}
	srvB, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "sshd-drain-beta-02", "eu-central", fmt.Sprintf("127.0.0.1:%d", hostB.rpcPort), hostB.rawToken, hostB.certPEM)
	if err != nil || srvB.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer(srvB): %+v err=%v", srvB, err)
	}

	_, apiTok, err := svc.MintAPIToken(ctx, admin, org.OrgID, "drain-cli-tok", domain.RoleOperator, 7)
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

	// Materialize RawNode MVC repo with /slow-work endpoint (650ms) to hold an active TLS 1.3 SNI connection open across cordoning!
	repoDir := filepath.Join(baseDir, "rawnode-drain-repo")
	if _, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", repoDir, svc.HostEnvironment()); err != nil {
		t.Fatalf("MaterializeRepresentativeRepo: %v", err)
	}
	serverMJSBytes, err := os.ReadFile(filepath.Join(repoDir, "server.mjs"))
	if err != nil {
		t.Fatalf("read server.mjs: %v", err)
	}
	slowRoute := `
app.get('/slow-work', async (_req, res) => {
  await new Promise((r) => setTimeout(r, 650));
  return res.status(200).json({ ok: true, release: meta.release, drained_gracefully: true });
});
`
	patchedMJS := strings.Replace(
		string(serverMJSBytes),
		"const nodeHandler = rawnodeHttpMod.createNodeHandler(app);",
		slowRoute+"\nconst nodeHandler = rawnodeHttpMod.createNodeHandler(app);",
		1,
	)
	v1SHA := commitRepoFiles(t, ctx, repoDir, "feat: add 650ms /slow-work TLS drain endpoint", map[string]string{
		"server.mjs": patchedMJS,
	})

	proj, _ := svc.CreateProject(ctx, admin, org.OrgID, "Zero-Drop Drain Pool", "Cordon + In-Flight Evacuation + Failover")
	repoRec, _ := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", "Drain RawNode", "fpl/drain-rawnode", repoDir, "main", "", "", false)
	svcRec, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "drain-rawnode-api",
		Framework: domain.FrameworkRawNode, CompositionMode: "mvc", RepoID: repoRec.RepoID, Branch: "main",
	})
	envRec, err := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: svcRec.ServiceID, ServerID: srvA.ServerID,
		Name: "Drain Pool Prod", Kind: "production", Domain: drainDomain, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})
	if err != nil {
		t.Fatalf("CreateEnvironment: %v", err)
	}
	envRec, err = svc.UpdateEnvironmentClusterPool(ctx, admin, org.OrgID, envRec.EnvID, []string{srvB.ServerID}, 1)
	if err != nil || len(envRec.EffectiveServerIDs()) != 2 {
		t.Fatalf("UpdateEnvironmentClusterPool: %+v err=%v", envRec, err)
	}

	opV1, err := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{OrgID: org.OrgID, EnvID: envRec.EnvID, CommitSHA: v1SHA})
	if err != nil {
		t.Fatalf("TriggerDeployment(v1): %v", err)
	}
	wctx, cancel := context.WithTimeout(ctx, 240*time.Second)
	doneV1, err := svc.WaitForOperation(wctx, org.OrgID, opV1.OperationID)
	cancel()
	if err != nil || doneV1.State != domain.OpSucceeded {
		t.Fatalf("v1 deploy failed: %+v err=%v", doneV1, err)
	}

	autoRenew := true
	tlsRec, err := svc.IssueDomainTLSWithOptions(ctx, admin, control.IssueDomainTLSInput{
		OrgID: org.OrgID, EnvID: envRec.EnvID, Domain: drainDomain, IssuerMode: "acme_local_ca", ChallengeType: "dns-01", AutoRenew: &autoRenew,
	})
	if err != nil || tlsRec.Status != "active" {
		t.Fatalf("IssueDomainTLSWithOptions: %+v err=%v", tlsRec, err)
	}

	doHTTPSAddr := func(addr, method, path, body string) (int, http.Header, string, error) {
		httpsCli := &http.Client{
			Timeout: 8 * time.Second,
			Transport: &http.Transport{
				DisableKeepAlives: true,
				TLSClientConfig: &tls.Config{
					MinVersion:         tls.VersionTLS13,
					ServerName:         drainDomain,
					InsecureSkipVerify: true,
				},
			},
		}
		var rdr io.Reader
		if body != "" {
			rdr = bytes.NewBufferString(body)
		}
		req, _ := http.NewRequestWithContext(ctx, method, "https://"+addr+path, rdr)
		req.Host = drainDomain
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
		code, _, body, herr := doHTTPSAddr(addr, http.MethodGet, "/healthz", "")
		if herr != nil || code != http.StatusOK || !strings.Contains(body, `"v1.0.0"`) {
			t.Fatalf("expected initial 200 OK v1.0.0 on %s, got code=%d err=%v body=%s", addr, code, herr, body)
		}
	}

	initProbe, err := svc.ProbeEnvironmentCluster(ctx, admin, org.OrgID, envRec.EnvID)
	if err != nil || initProbe.ObservedHTTPSAddr != alphaHTTPS {
		t.Fatalf("expected initial ObservedHTTPSAddr=%s, got env=%+v err=%v", alphaHTTPS, initProbe, err)
	}

	// Start continuous TLS 1.3 SNI client following live `ObservedHTTPSAddr` across cordon failover & uncordon!
	var currentPrimaryHTTPS atomic.Value
	currentPrimaryHTTPS.Store(alphaHTTPS)
	stopTraffic := make(chan struct{})
	var trafficWG sync.WaitGroup
	var totalTraffic atomic.Int64
	var droppedTraffic atomic.Int64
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
			code, _, _, herr := doHTTPSAddr(addr, http.MethodGet, "/healthz", "")
			totalTraffic.Add(1)
			if herr != nil || code != http.StatusOK {
				droppedTraffic.Add(1)
			}
			time.Sleep(45 * time.Millisecond)
		}
	}()

	// Hold an active 650ms TLS 1.3 SNI `/slow-work` request open on Host Alpha while invoking `server-drain`!
	var (
		slowCode int
		slowBody string
		slowErr  error
		slowWG   sync.WaitGroup
	)
	slowWG.Add(1)
	go func() {
		defer slowWG.Done()
		slowCode, _, slowBody, slowErr = doHTTPSAddr(alphaHTTPS, http.MethodGet, "/slow-work", "")
	}()
	time.Sleep(120 * time.Millisecond) // Guarantee /slow-work is actively in-flight on Host Alpha!

	drainStart := time.Now()
	drainOut := runCLI("server-drain", "--org-id", org.OrgID, "--server-id", srvA.ServerID, "--reason", "Linux kernel 6.12 livepatch reboot", "--wait-ms", "5000")
	drainDur := time.Since(drainStart)

	// Immediately update dynamic client target from failed-over environment state
	afterDrainProbe, err := svc.ProbeEnvironmentCluster(ctx, admin, org.OrgID, envRec.EnvID)
	if err != nil {
		t.Fatalf("ProbeEnvironmentCluster after drain: %v", err)
	}
	currentPrimaryHTTPS.Store(afterDrainProbe.ObservedHTTPSAddr)

	slowWG.Wait()
	if slowErr != nil || slowCode != http.StatusOK || !strings.Contains(slowBody, `"drained_gracefully":true`) {
		t.Fatalf("expected active in-flight TLS 1.3 /slow-work to complete 200 OK without reset, got err=%v code=%d body=%s", slowErr, slowCode, slowBody)
	}
	if drainDur < 350*time.Millisecond {
		t.Fatalf("expected server-drain RPC to wait for active in-flight request to finish (~530ms), returned too early in %s", drainDur)
	}
	for _, want := range []string{`"drained": true`, `"active_in_flight": 0`, `"Drain Pool Prod"`} {
		if !strings.Contains(drainOut, want) {
			t.Fatalf("missing %s in server-drain output:\n%s", want, drainOut)
		}
	}

	// Verify cordoned Host Alpha `/_rawxforge/healthz` over TLS 1.3 SNI returns 503 Service Unavailable + X-RawGo-Host-Drain: draining!
	hzCodeA, hzHdrA, hzBodyA, err := doHTTPSAddr(alphaHTTPS, http.MethodGet, "/_rawxforge/healthz", "")
	if err != nil || hzCodeA != http.StatusServiceUnavailable || hzHdrA.Get("X-RawGo-Host-Drain") != "draining" || !strings.Contains(hzBodyA, `"cordoned":true`) {
		t.Fatalf("expected 503 draining on cordoned Host Alpha /_rawxforge/healthz, got code=%d hdr=%v body=%s err=%v", hzCodeA, hzHdrA, hzBodyA, err)
	}

	// Verify Host Beta is serving 200 OK and `ObservedHTTPSAddr` failed over to `betaHTTPS`!
	if afterDrainProbe.ObservedState != "healthy" ||
		afterDrainProbe.ObservedHTTPSAddr != betaHTTPS ||
		afterDrainProbe.HostStatuses[srvA.ServerID].HealthState != "draining" ||
		afterDrainProbe.HostStatuses[srvB.ServerID].HealthState != "healthy" {
		t.Fatalf("expected automatic failover to Host Beta (%s), got state=%s addr=%s statuses=%+v",
			betaHTTPS, afterDrainProbe.ObservedState, afterDrainProbe.ObservedHTTPSAddr, afterDrainProbe.HostStatuses)
	}
	hzCodeB, _, hzBodyB, err := doHTTPSAddr(betaHTTPS, http.MethodGet, "/_rawxforge/healthz", "")
	if err != nil || hzCodeB != http.StatusOK || !strings.Contains(hzBodyB, `"cordoned":false`) {
		t.Fatalf("expected 200 OK uncordoned on Host Beta, got code=%d body=%s err=%v", hzCodeB, hzBodyB, err)
	}

	// Uncordon Host Alpha and verify clean pool recovery!
	uncordonOut := runCLI("server-uncordon", "--org-id", org.OrgID, "--server-id", srvA.ServerID)
	if !strings.Contains(uncordonOut, `"cordoned": false`) {
		t.Fatalf("unexpected server-uncordon output:\n%s", uncordonOut)
	}
	hzRestoredA, _, _, err := doHTTPSAddr(alphaHTTPS, http.MethodGet, "/_rawxforge/healthz", "")
	if err != nil || hzRestoredA != http.StatusOK {
		t.Fatalf("expected 200 OK on Host Alpha after server-uncordon, got code=%d err=%v", hzRestoredA, err)
	}

	restoredProbe, err := svc.ProbeEnvironmentCluster(ctx, admin, org.OrgID, envRec.EnvID)
	if err != nil ||
		restoredProbe.ObservedState != "healthy" ||
		restoredProbe.ObservedHTTPSAddr != alphaHTTPS ||
		restoredProbe.HostStatuses[srvA.ServerID].HealthState != "healthy" ||
		restoredProbe.HostStatuses[srvB.ServerID].HealthState != "healthy" {
		t.Fatalf("expected both hosts healthy after uncordon, got env=%+v err=%v", restoredProbe, err)
	}
	currentPrimaryHTTPS.Store(restoredProbe.ObservedHTTPSAddr)

	close(stopTraffic)
	trafficWG.Wait()
	if droppedTraffic.Load() != 0 || totalTraffic.Load() < 8 {
		t.Fatalf("expected 0 dropped TLS 1.3 client requests across cordon evacuation & failover, got dropped=%d/%d", droppedTraffic.Load(), totalTraffic.Load())
	}

	t.Logf("SSHD_HOST_CORDON_DRAIN_FAILOVER_PASS: in-flight 650ms TLS 1.3 request evacuated cleanly (%s), ObservedHTTPSAddr failed over %s -> %s -> %s with 0/%d drops",
		drainDur.Round(time.Millisecond), alphaHTTPS, betaHTTPS, restoredProbe.ObservedHTTPSAddr, totalTraffic.Load())
}
