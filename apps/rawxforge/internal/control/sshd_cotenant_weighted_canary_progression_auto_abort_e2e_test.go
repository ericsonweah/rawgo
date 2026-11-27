package control_test

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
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

// TestDisposableSSHDCoTenantWeightedCanaryProgressionAutoAbortAndZeroDropE2E qualifies on a live
// disposable linux/amd64 OpenSSH container (`rf-sshd-vps:local` enrolled via `run-authorized-hostinger-cutover.sh`):
//  1. Co-tenant `RawGo` (`sibling-go.wave83.pilot.internal`) + `RawNode` (`canary-node.wave83.pilot.internal`)
//     running strictly as non-root `rawxapp` behind `http-01` ACME TLS 1.3 SNI.
//  2. Full 3-step Smooth Weighted Round-Robin canary progression (`10% -> 50% -> 100%`) of healthy `v2.0.0`,
//     observing live `90/10`, `50/50`, and `100%` TLS 1.3 SNI traffic splits across each step!
//  3. Faulty candidate (`v3.0.0-bad-5xx` staged at `10%` weight) returning live HTTP `500` on `/canary-probe`
//     caught immediately at the `10%` tier (`2/20 = 10%` > `5%` `MaxErrorRate`), triggering automatic fenced
//     abort back to `100%` `v2.0.0` + HMAC-SHA256 `canary.auto_rollback` incident webhook!
//  4. Zero dropped TLS 1.3 SNI requests on the co-tenant `RawGo` sibling throughout every stage, weight shift,
//     promotion, and auto-abort, plus live HostAgent RPC co-verification of Wave 83 `553rd` Vishkin & `554th` Karzanov!
func TestDisposableSSHDCoTenantWeightedCanaryProgressionAutoAbortAndZeroDropE2E(t *testing.T) {
	for _, bin := range []string{"docker", "ssh-keygen", "ssh", "python3"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s not installed; skipping OpenSSH co-tenant weighted canary 10->50->100 & auto-abort E2E", bin)
		}
	}
	if err := exec.Command("docker", "image", "inspect", "rf-sshd-vps:local").Run(); err != nil {
		t.Skip("rf-sshd-vps:local image not present; skipping OpenSSH co-tenant weighted canary 10->50->100 & auto-abort E2E")
	}

	ctx := context.Background()
	baseDir := t.TempDir()
	dataDir := filepath.Join(baseDir, "w83-canary-control-data")
	kitDir := filepath.Join(baseDir, "w83-canary-kit")

	appRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve appRoot: %v", err)
	}
	rawgoRoot, err := filepath.Abs(filepath.Join(appRoot, "..", ".."))
	if err != nil {
		t.Fatalf("resolve rawgoRoot: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-w83-canary-cli")
	buildCmd := exec.CommandContext(ctx, "go", "build", "-o", cliBin, "./cmd/rawxforge")
	buildCmd.Dir = appRoot
	if out, berr := buildCmd.CombinedOutput(); berr != nil {
		t.Fatalf("go build rawxforge CLI: %v\n%s", berr, string(out))
	}

	const (
		hostID         = "srv_sshd_w83_canary_01"
		goDomain       = "sibling-go.wave83.pilot.internal"
		nodeDomain     = "canary-node.wave83.pilot.internal"
		agentBinOnHost = "/var/lib/rawxforge/bin/rawxforge-agent"
		webhookSecret  = "whsec_wave83_canary_hmac_secret_0123456789"
	)

	if out, err := exec.CommandContext(ctx, cliBin,
		"pilot-kit",
		"--app-root", appRoot,
		"--data-dir", dataDir,
		"--out", kitDir,
		"--server-id", hostID,
		"--name", "sshd-w83-canary-01",
		"--arch", "amd64",
		"--pilot-domain", nodeDomain,
	).CombinedOutput(); err != nil {
		t.Fatalf("pilot-kit failed: %v\n%s", err, string(out))
	}
	if preOut, err := exec.CommandContext(ctx, cliBin, "pilot-preflight", "--kit", kitDir).CombinedOutput(); err != nil || !strings.Contains(string(preOut), `"ok": true`) {
		t.Fatalf("pilot-preflight failed: %v\n%s", err, string(preOut))
	}

	sshDir := filepath.Join(baseDir, "ephemeral-ssh")
	_ = os.MkdirAll(sshDir, 0o700)
	keyPath := filepath.Join(sshDir, "id_ed25519")
	if out, err := exec.Command("ssh-keygen", "-t", "ed25519", "-N", "", "-f", keyPath, "-q").CombinedOutput(); err != nil {
		t.Fatalf("ssh-keygen: %v (%s)", err, string(out))
	}
	pubKeyBytes, _ := os.ReadFile(keyPath + ".pub")
	knownHostsPath := filepath.Join(sshDir, "known_hosts")

	cname := fmt.Sprintf("rf-sshd-w83-canary-%d", time.Now().UnixNano()%100000)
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
		"RAWXFORGE_AGENT_DST="+agentBinOnHost,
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
		BootstrapToken:     "rfboot_w83_canary_0123456789abcdef",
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
		"rfboot_w83_canary_0123456789abcdef",
		"w83-canary@firstprinciplelab.test",
		"Wave 83 Canary SRE",
		"FirstPrinciple#2026!",
		"Bootstrap Org",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}
	org, err := svc.CreateOrganization(ctx, admin, "Wave 83 Co-Tenant Weighted Canary Lab", "w83-canary@firstprinciplelab.test", "scale")
	if err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}

	srv, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "sshd-w83-canary-01", "us-east", fmt.Sprintf("127.0.0.1:%d", rpcPort), tokDoc.RawBearerToken, strings.TrimSpace(string(certRaw)))
	if err != nil || srv.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer: %+v err=%v", srv, err)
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

	proj, _ := svc.CreateProject(ctx, admin, org.OrgID, "Wave 83 3-Step Weighted Canary", "10% -> 50% -> 100% + 5xx Auto-Abort + Zero-Drop Sibling")

	// Sibling Tenant A: RawGo MVC (`sibling-go.wave83.pilot.internal`)
	goRepoDir := filepath.Join(baseDir, "rawgo-sibling-repo")
	goV1SHA, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawGo, "mvc", goRepoDir, svc.HostEnvironment())
	if err != nil {
		t.Fatalf("MaterializeRepresentativeRepo(RawGo): %v", err)
	}
	goRepoRec, _ := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", "Sibling RawGo", "fpl/w83-sibling-go", goRepoDir, "main", "", "", false)
	goSvcRec, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "sibling-rawgo-svc",
		Framework: domain.FrameworkRawGo, CompositionMode: "mvc", RepoID: goRepoRec.RepoID, Branch: "main",
	})
	goEnvRec, _ := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: goSvcRec.ServiceID, ServerID: srv.ServerID,
		Name: "Sibling RawGo Prod", Kind: "production", Domain: goDomain, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})

	// Canary Tenant B: RawNode MVC (`canary-node.wave83.pilot.internal`) with /canary-probe endpoint
	nodeRepoDir := filepath.Join(baseDir, "rawnode-canary-repo")
	if _, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", nodeRepoDir, svc.HostEnvironment()); err != nil {
		t.Fatalf("MaterializeRepresentativeRepo(RawNode): %v", err)
	}
	serverMJSPath := filepath.Join(nodeRepoDir, "server.mjs")
	origMJS, err := os.ReadFile(serverMJSPath)
	if err != nil {
		t.Fatalf("read server.mjs: %v", err)
	}
	canaryRoute := `
app.get('/canary-probe', (_req, res) => {
  if (meta.release === 'v3.0.0-bad-5xx') {
    return res.status(500).json({ ok: false, release: meta.release, error: 'canary_5xx_regression' });
  }
  return res.status(200).json({ ok: true, release: meta.release });
});
`
	patchedMJS := strings.Replace(
		string(origMJS),
		"const nodeHandler = rawnodeHttpMod.createNodeHandler(app);",
		canaryRoute+"\nconst nodeHandler = rawnodeHttpMod.createNodeHandler(app);",
		1,
	)
	nodeV1SHA := commitRepoFiles(t, ctx, nodeRepoDir, "feat: add /canary-probe route for v1.0.0", map[string]string{
		"server.mjs": patchedMJS,
	})

	nodeRepoRec, _ := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", "Canary RawNode", "fpl/w83-canary-node", nodeRepoDir, "main", "", "", false)
	nodeSvcRec, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "canary-rawnode-svc",
		Framework: domain.FrameworkRawNode, CompositionMode: "mvc", RepoID: nodeRepoRec.RepoID, Branch: "main",
	})
	nodeEnvRec, _ := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: nodeSvcRec.ServiceID, ServerID: srv.ServerID,
		Name: "Canary RawNode Prod", Kind: "production", Domain: nodeDomain, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})

	opGoV1, err := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{OrgID: org.OrgID, EnvID: goEnvRec.EnvID, CommitSHA: goV1SHA})
	if err != nil {
		t.Fatalf("TriggerDeployment(RawGo v1): %v", err)
	}
	if done := waitOp(opGoV1.OperationID); done.State != domain.OpSucceeded {
		t.Fatalf("RawGo v1 failed: %+v", done)
	}

	opNodeV1, err := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{OrgID: org.OrgID, EnvID: nodeEnvRec.EnvID, CommitSHA: nodeV1SHA})
	if err != nil {
		t.Fatalf("TriggerDeployment(RawNode v1): %v", err)
	}
	doneNodeV1 := waitOp(opNodeV1.OperationID)
	if doneNodeV1.State != domain.OpSucceeded || doneNodeV1.ReleaseID == "" {
		t.Fatalf("RawNode v1 failed: %+v", doneNodeV1)
	}

	autoRenew := true
	for _, pair := range []struct {
		envID string
		dom   string
	}{
		{goEnvRec.EnvID, goDomain},
		{nodeEnvRec.EnvID, nodeDomain},
	} {
		tlsRec, terr := svc.IssueDomainTLSWithOptions(ctx, admin, control.IssueDomainTLSInput{
			OrgID: org.OrgID, EnvID: pair.envID, Domain: pair.dom, IssuerMode: "acme_local_ca", ChallengeType: "http-01", AutoRenew: &autoRenew,
		})
		if terr != nil || tlsRec.Status != "active" {
			t.Fatalf("IssueDomainTLSWithOptions(%s): %+v err=%v", pair.dom, tlsRec, terr)
		}
	}

	doSNI := func(sniHost, method, path, body string) (int, string, error) {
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

	if st, _, err := doSNI(goDomain, http.MethodPost, "/items", `{"key":"go-sibling-w83","value":"zero-drop-invariant"}`); err != nil || st != http.StatusCreated {
		t.Fatalf("seed RawGo /items: st=%d err=%v", st, err)
	}
	if st, _, err := doSNI(nodeDomain, http.MethodPost, "/items", `{"key":"node-ledger-w83","value":"persisted-across-10-50-100-and-abort"}`); err != nil || st != http.StatusCreated {
		t.Fatalf("seed RawNode /items: st=%d err=%v", st, err)
	}

	// Start continuous TLS 1.3 SNI prober on co-tenant RawGo sibling throughout 10% -> 50% -> 100% + auto-abort!
	probeCtx, stopProber := context.WithCancel(ctx)
	var goOKCount, goErrCount atomic.Int64
	var probeWG sync.WaitGroup
	probeWG.Add(1)
	go func() {
		defer probeWG.Done()
		for {
			select {
			case <-probeCtx.Done():
				return
			default:
			}
			st, raw, perr := doSNI(goDomain, http.MethodGet, "/items", "")
			if perr != nil || st != http.StatusOK || !strings.Contains(raw, `"zero-drop-invariant"`) {
				goErrCount.Add(1)
			} else {
				goOKCount.Add(1)
			}
			time.Sleep(40 * time.Millisecond)
		}
	}()

	var whMu sync.Mutex
	var whEvent, whSig string
	var whBody []byte
	alertSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		whMu.Lock()
		whEvent = r.Header.Get("X-RawXForge-Event")
		whSig = r.Header.Get("X-RawXForge-Signature-256")
		whBody = b
		whMu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer alertSrv.Close()

	if _, err := svc.CreateAlertWebhook(ctx, admin, org.OrgID, "Wave83 Canary Auto-Abort Sink", alertSrv.URL, webhookSecret, []string{"canary.auto_rollback"}); err != nil {
		t.Fatalf("CreateAlertWebhook: %v", err)
	}

	// Configure 3-step progressive canary policy: 10% -> 50% -> 100%
	if _, err := svc.ConfigureEnvironmentCanaryPolicy(ctx, admin, control.ConfigureCanaryPolicyInput{
		OrgID:           org.OrgID,
		EnvID:           nodeEnvRec.EnvID,
		Enabled:         true,
		Steps:           []int{10, 50, 100},
		MinSampleCount:  6,
		MaxErrorRate:    0.05,
		MaxP95LatencyMS: 2000,
		AutoRollback:    true,
	}); err != nil {
		t.Fatalf("ConfigureEnvironmentCanaryPolicy: %v", err)
	}

	// =========================================================================
	// PHASE 1: Healthy 3-Step Progression (10% -> 50% -> 100%) of v2.0.0
	// =========================================================================
	v2CleanSHA, err := profiles.CommitRepoReleaseVariant(ctx, domain.FrameworkRawNode, nodeRepoDir, "v2.0.0", false, 1, 1)
	if err != nil {
		t.Fatalf("CommitRepoReleaseVariant(v2.0.0): %v", err)
	}
	opV2Canary, err := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{
		OrgID: org.OrgID, EnvID: nodeEnvRec.EnvID, CommitSHA: v2CleanSHA, CanaryWeightPct: 10,
	})
	if err != nil {
		t.Fatalf("TriggerDeployment(v2.0.0 at 10%%): %v", err)
	}
	doneV2 := waitOp(opV2Canary.OperationID)
	if doneV2.State != domain.OpSucceeded || doneV2.ReleaseID == "" {
		t.Fatalf("v2.0.0 10%% stage failed: %+v", doneV2)
	}

	// Verify live 90/10 Smooth Weighted Round-Robin split over TLS 1.3 SNI (20 probes -> ~18 v1.0.0, ~2 v2.0.0)
	v1At10, v2At10 := 0, 0
	for i := 0; i < 20; i++ {
		st, raw, perr := doSNI(nodeDomain, http.MethodGet, "/canary-probe", "")
		if perr != nil || st != http.StatusOK {
			t.Fatalf("probe at 10%% step #%d failed: st=%d err=%v body=%s", i, st, perr, raw)
		}
		if strings.Contains(raw, `"v1.0.0"`) {
			v1At10++
		} else if strings.Contains(raw, `"v2.0.0"`) {
			v2At10++
		}
	}
	if v1At10 == 0 || v2At10 == 0 || v1At10 <= v2At10 {
		t.Fatalf("expected 90/10 split at 10%% canary step (v1 majority, v2 minority > 0), got v1=%d v2=%d", v1At10, v2At10)
	}

	// Step 1 Gate Evaluation: 10% -> 50% advance
	evalStep1, err := svc.EvaluateEnvironmentCanary(ctx, admin, control.EvaluateCanaryInput{
		OrgID: org.OrgID, EnvID: nodeEnvRec.EnvID, SampleProbesCount: 10, ProbePath: "/canary-probe",
	})
	if err != nil || evalStep1.ExecutedAction != "advance" || evalStep1.Environment.CanaryWeightPct != 50 {
		t.Fatalf("expected Step 1 advance 10%% -> 50%%, got %+v err=%v", evalStep1, err)
	}

	// Verify live 50/50 split over TLS 1.3 SNI
	v1At50, v2At50 := 0, 0
	for i := 0; i < 20; i++ {
		st, raw, perr := doSNI(nodeDomain, http.MethodGet, "/canary-probe", "")
		if perr != nil || st != http.StatusOK {
			t.Fatalf("probe at 50%% step #%d failed: st=%d err=%v body=%s", i, st, perr, raw)
		}
		if strings.Contains(raw, `"v1.0.0"`) {
			v1At50++
		} else if strings.Contains(raw, `"v2.0.0"`) {
			v2At50++
		}
	}
	if v1At50 < 6 || v2At50 < 6 {
		t.Fatalf("expected balanced 50/50 split at 50%% canary step, got v1=%d v2=%d", v1At50, v2At50)
	}

	// Step 2 Gate Evaluation: 50% -> 100% promote_complete
	evalStep2, err := svc.EvaluateEnvironmentCanary(ctx, admin, control.EvaluateCanaryInput{
		OrgID: org.OrgID, EnvID: nodeEnvRec.EnvID, SampleProbesCount: 10, ProbePath: "/canary-probe",
	})
	if err != nil || evalStep2.ExecutedAction != "promote_complete" || evalStep2.Environment.CanaryWeightPct != 0 || evalStep2.Environment.ActiveReleaseID != doneV2.ReleaseID {
		t.Fatalf("expected Step 2 promote_complete 50%% -> 100%% (%s), got %+v err=%v", doneV2.ReleaseID, evalStep2, err)
	}

	for i := 0; i < 12; i++ {
		st, raw, perr := doSNI(nodeDomain, http.MethodGet, "/canary-probe", "")
		if perr != nil || st != http.StatusOK || !strings.Contains(raw, `"v2.0.0"`) {
			t.Fatalf("expected 100%% promoted v2.0.0 on probe #%d, got st=%d body=%s err=%v", i, st, raw, perr)
		}
	}

	// =========================================================================
	// PHASE 2: Faulty Candidate (v3.0.0-bad-5xx at 10%) Live HTTP 5xx Auto-Abort
	// =========================================================================
	v3BadSHA, err := profiles.CommitRepoReleaseVariant(ctx, domain.FrameworkRawNode, nodeRepoDir, "v3.0.0-bad-5xx", false, 1, 1)
	if err != nil {
		t.Fatalf("CommitRepoReleaseVariant(v3.0.0-bad-5xx): %v", err)
	}
	opBadCanary, err := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{
		OrgID: org.OrgID, EnvID: nodeEnvRec.EnvID, CommitSHA: v3BadSHA, CanaryWeightPct: 10,
	})
	if err != nil {
		t.Fatalf("TriggerDeployment(v3.0.0-bad-5xx at 10%%): %v", err)
	}
	if doneBad := waitOp(opBadCanary.OperationID); doneBad.State != domain.OpSucceeded {
		t.Fatalf("v3.0.0-bad-5xx 10%% stage failed: %+v", doneBad)
	}

	// Out of 20 Smooth Weighted Round-Robin probes at 10% weight, 2 hit v3.0.0-bad-5xx (HTTP 500 -> 10.0% > 5.0% MaxErrorRate)!
	evalAbort, err := svc.EvaluateEnvironmentCanary(ctx, admin, control.EvaluateCanaryInput{
		OrgID: org.OrgID, EnvID: nodeEnvRec.EnvID, SampleProbesCount: 20, ProbePath: "/canary-probe",
	})
	if err != nil || evalAbort.ExecutedAction != "rollback" || !evalAbort.Decision.SLOBreached || evalAbort.Environment.CanaryReleaseID != "" || evalAbort.Environment.ActiveReleaseID != doneV2.ReleaseID {
		t.Fatalf("expected immediate 10%%-tier auto-abort back to v2.0.0 (%s), got %+v err=%v", doneV2.ReleaseID, evalAbort, err)
	}

	whMu.Lock()
	mac := hmac.New(sha256.New, []byte(webhookSecret))
	mac.Write(whBody)
	wantHmac := "sha256=" + hex.EncodeToString(mac.Sum(nil))
	gotEvent, gotSig := whEvent, whSig
	whMu.Unlock()
	if gotEvent != "canary.auto_rollback" || gotSig != wantHmac {
		t.Fatalf("HMAC canary.auto_rollback webhook verification failed: event=%q sig=%q want=%q", gotEvent, gotSig, wantHmac)
	}

	// Verify 100% traffic restored to v2.0.0 with zero 5xx and durable /items intact!
	for i := 0; i < 12; i++ {
		st, raw, perr := doSNI(nodeDomain, http.MethodGet, "/canary-probe", "")
		if perr != nil || st != http.StatusOK || !strings.Contains(raw, `"v2.0.0"`) {
			t.Fatalf("expected 100%% restored v2.0.0 after auto-abort on probe #%d, got st=%d body=%s err=%v", i, st, raw, perr)
		}
	}
	if st, raw, perr := doSNI(nodeDomain, http.MethodGet, "/items", ""); perr != nil || st != http.StatusOK || !strings.Contains(raw, `"persisted-across-10-50-100-and-abort"`) {
		t.Fatalf("expected preserved RawNode /items after auto-abort, got st=%d body=%s err=%v", st, raw, perr)
	}

	// Co-verify Wave 83 553rd Vishkin & 554th Karzanov on the live Linux OpenSSH HostAgent!
	vkwRec, err := svc.RunOrgVishkinWitnessCertify(ctx, admin, control.RunVishkinWitnessInput{
		OrgID: org.OrgID, ServerID: srv.ServerID, ScannerName: "sshd-vkw-553", Preset: "clean_deterministic_sample_lsm",
	})
	if err != nil || !vkwRec.HostAgentVerified || vkwRec.Verdict != "PASS" || vkwRec.PrimitiveOrdinal != 553 {
		t.Fatalf("RunOrgVishkinWitnessCertify (553rd) on OpenSSH host failed: %+v err=%v", vkwRec, err)
	}
	krzRec, err := svc.RunOrgKarzanovFlowCertify(ctx, admin, control.RunKarzanovFlowInput{
		OrgID: org.OrgID, ServerID: srv.ServerID, TopologyName: "sshd-krz-554", Preset: "karzanov_wave_fabric_optimal",
	})
	if err != nil || !krzRec.HostAgentVerified || krzRec.Verdict != "PASS" || krzRec.PrimitiveOrdinal != 554 {
		t.Fatalf("RunOrgKarzanovFlowCertify (554th) on OpenSSH host failed: %+v err=%v", krzRec, err)
	}

	stopProber()
	probeWG.Wait()
	if goErrCount.Load() != 0 || goOKCount.Load() < 25 {
		t.Fatalf("expected 0 errors on co-tenant RawGo TLS 1.3 sibling prober, got ok=%d err=%d",
			goOKCount.Load(), goErrCount.Load())
	}

	t.Logf("SSHD_COTENANT_WEIGHTED_CANARY_10_50_100_AUTO_ABORT_PASS: v2.0.0 10%%(%d/%d)->50%%(%d/%d)->100%% promoted, v3.0.0-bad-5xx auto-aborted at 10%% (err_rate=%.2f, HMAC webhook verified), co-tenant RawGo %d OK / 0 drops!",
		v2At10, v1At10+v2At10, v2At50, v1At50+v2At50, evalAbort.Decision.ObservedErrorRate, goOKCount.Load())
}
