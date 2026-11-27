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

func TestDisposableSSHDCoTenantWeightedCanaryGuardrailAutoRollbackAndPromotionE2E(t *testing.T) {
	for _, bin := range []string{"docker", "ssh-keygen", "ssh"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s not installed; skipping OpenSSH co-tenant weighted canary auto-rollback + promotion E2E", bin)
		}
	}
	if err := exec.Command("docker", "image", "inspect", "rf-sshd-vps:local").Run(); err != nil {
		t.Skip("rf-sshd-vps:local image not present; skipping OpenSSH co-tenant weighted canary auto-rollback + promotion E2E")
	}

	ctx := context.Background()
	baseDir := t.TempDir()
	dataDir := filepath.Join(baseDir, "w77-canary-control-data")
	kitDir := filepath.Join(baseDir, "w77-canary-kit")

	appRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve appRoot: %v", err)
	}
	rawgoRoot, err := filepath.Abs(filepath.Join(appRoot, "..", ".."))
	if err != nil {
		t.Fatalf("resolve rawgoRoot: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-w77-canary-cli")
	buildCmd := exec.CommandContext(ctx, "go", "build", "-o", cliBin, "./cmd/rawxforge")
	buildCmd.Dir = appRoot
	if out, berr := buildCmd.CombinedOutput(); berr != nil {
		t.Fatalf("go build rawxforge CLI: %v\n%s", berr, string(out))
	}

	const (
		hostID         = "srv_sshd_w77_canary_01"
		goDomain       = "stable-go.wave77.pilot.internal"
		nodeDomain     = "canary-node.wave77.pilot.internal"
		agentBinOnHost = "/var/lib/rawxforge/bin/rawxforge-agent"
		webhookSecret  = "whsec_wave77_canary_hmac_secret_0123456789"
	)

	if out, err := exec.CommandContext(ctx, cliBin,
		"pilot-kit",
		"--app-root", appRoot,
		"--data-dir", dataDir,
		"--out", kitDir,
		"--server-id", hostID,
		"--name", "sshd-w77-canary-01",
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

	cname := fmt.Sprintf("rf-sshd-w77-canary-%d", time.Now().UnixNano()%100000)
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
	rpcAddr := fmt.Sprintf("127.0.0.1:%d", rpcPort)

	svc, err := control.New(control.Options{
		AppRoot:            appRoot,
		RawGoRoot:          rawgoRoot,
		DataDir:            dataDir,
		HTTPAddr:           "127.0.0.1:0",
		BootstrapToken:     "rfboot_w77_canary_0123456789abcdef",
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
		"rfboot_w77_canary_0123456789abcdef",
		"w77-canary@firstprinciplelab.test",
		"Wave 77 Canary SRE",
		"FirstPrinciple#2026!",
		"Bootstrap Org",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}
	org, err := svc.CreateOrganization(ctx, admin, "Wave 77 Co-Tenant Canary Lab", "w77-canary@firstprinciplelab.test", "scale")
	if err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}

	srv, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "sshd-w77-canary-01", "us-east", rpcAddr, tokDoc.RawBearerToken, strings.TrimSpace(string(certRaw)))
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

	proj, _ := svc.CreateProject(ctx, admin, org.OrgID, "Co-Tenant Progressive Canary", "50% Split -> Guardrail Rollback -> 100% Promote")

	goRepoDir := filepath.Join(baseDir, "rawgo-stable-repo")
	goV1SHA, _ := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawGo, "mvc", goRepoDir, svc.HostEnvironment())
	goRepoRec, _ := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", "Stable RawGo", "fpl/w77-stable-go", goRepoDir, "main", "", "", false)
	goSvcRec, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "stable-rawgo-svc",
		Framework: domain.FrameworkRawGo, CompositionMode: "mvc", RepoID: goRepoRec.RepoID, Branch: "main",
	})
	goEnvRec, _ := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: goSvcRec.ServiceID, ServerID: srv.ServerID,
		Name: "Stable RawGo Prod", Kind: "production", Domain: goDomain, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})

	nodeRepoDir := filepath.Join(baseDir, "rawnode-canary-repo")
	nodeV1SHA, _ := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", nodeRepoDir, svc.HostEnvironment())
	nodeRepoRec, _ := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", "Canary RawNode", "fpl/w77-canary-node", nodeRepoDir, "main", "", "", false)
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

	if st, _, err := doSNI(goDomain, http.MethodPost, "/items", `{"key":"go-tenant","value":"untouched-v1"}`); err != nil || st != http.StatusCreated {
		t.Fatalf("seed RawGo /items: st=%d err=%v", st, err)
	}
	if st, _, err := doSNI(nodeDomain, http.MethodPost, "/items", `{"key":"node-tenant","value":"canary-seed-v1"}`); err != nil || st != http.StatusCreated {
		t.Fatalf("seed RawNode /items: st=%d err=%v", st, err)
	}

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
			if perr != nil || st != http.StatusOK || !strings.Contains(raw, `"untouched-v1"`) {
				goErrCount.Add(1)
			} else {
				goOKCount.Add(1)
			}
			time.Sleep(45 * time.Millisecond)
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

	if _, err := svc.CreateAlertWebhook(ctx, admin, org.OrgID, "Wave77 Canary Webhook", alertSrv.URL, webhookSecret, []string{"canary.auto_rollback"}); err != nil {
		t.Fatalf("CreateAlertWebhook: %v", err)
	}

	if _, err := svc.ConfigureEnvironmentCanaryPolicy(ctx, admin, control.ConfigureCanaryPolicyInput{
		OrgID:           org.OrgID,
		EnvID:           nodeEnvRec.EnvID,
		Enabled:         true,
		Steps:           []int{50, 100},
		MinSampleCount:  6,
		MaxErrorRate:    0.05,
		MaxP95LatencyMS: 400,
		AutoRollback:    true,
	}); err != nil {
		t.Fatalf("ConfigureEnvironmentCanaryPolicy: %v", err)
	}

	serverMJSPath := filepath.Join(nodeRepoDir, "server.mjs")
	origMJS, err := os.ReadFile(serverMJSPath)
	if err != nil {
		t.Fatalf("read server.mjs: %v", err)
	}
	badMJS := strings.Replace(
		string(origMJS),
		"app.get('/items', (_req, res) => {",
		"app.get('/items', (_req, res) => {\n  if (meta.release === 'v2.0.0-bad-canary') { return res.status(503).json({ ok: false, error: 'canary_spike' }); }",
		1,
	)
	_ = os.WriteFile(serverMJSPath, []byte(badMJS), 0o640)
	v2BadSHA, err := profiles.CommitRepoReleaseVariant(ctx, domain.FrameworkRawNode, nodeRepoDir, "v2.0.0-bad-canary", false, 1, 1)
	if err != nil {
		t.Fatalf("CommitRepoReleaseVariant(v2.0.0-bad-canary): %v", err)
	}

	opBadCanary, err := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{
		OrgID: org.OrgID, EnvID: nodeEnvRec.EnvID, CommitSHA: v2BadSHA, CanaryWeightPct: 50,
	})
	if err != nil {
		t.Fatalf("TriggerDeployment(bad canary 50%%): %v", err)
	}
	doneBadCanary := waitOp(opBadCanary.OperationID)
	if doneBadCanary.State != domain.OpSucceeded {
		t.Fatalf("bad canary 50%% stage failed: %+v", doneBadCanary)
	}

	sawV1, sawBadV2 := false, false
	for i := 0; i < 28 && (!sawV1 || !sawBadV2); i++ {
		if st, raw, perr := doSNI(nodeDomain, http.MethodGet, "/healthz", ""); perr == nil && st == http.StatusOK {
			if strings.Contains(raw, `"v1.0.0"`) {
				sawV1 = true
			}
			if strings.Contains(raw, `"v2.0.0-bad-canary"`) {
				sawBadV2 = true
			}
		}
	}
	if !sawV1 || !sawBadV2 {
		t.Fatalf("expected active 50/50 canary split serving v1.0.0 and v2.0.0-bad-canary, sawV1=%v sawBadV2=%v", sawV1, sawBadV2)
	}

	evalBad, err := svc.EvaluateEnvironmentCanary(ctx, admin, control.EvaluateCanaryInput{
		OrgID: org.OrgID, EnvID: nodeEnvRec.EnvID, SampleProbesCount: 20, ProbePath: "/items",
	})
	if err != nil || evalBad.ExecutedAction != "rollback" || evalBad.Environment.ActiveReleaseID != doneNodeV1.ReleaseID || evalBad.Environment.CanaryWeightPct != 0 {
		t.Fatalf("expected guardrail auto-rollback to %s, got %+v err=%v", doneNodeV1.ReleaseID, evalBad, err)
	}

	whMu.Lock()
	mac := hmac.New(sha256.New, []byte(webhookSecret))
	mac.Write(whBody)
	wantHmac := "sha256=" + hex.EncodeToString(mac.Sum(nil))
	gotEvent, gotSig := whEvent, whSig
	whMu.Unlock()
	if gotEvent != "canary.auto_rollback" || gotSig != wantHmac {
		t.Fatalf("webhook verification failed: event=%q sig=%q want=%q", gotEvent, gotSig, wantHmac)
	}

	_ = os.WriteFile(serverMJSPath, origMJS, 0o640)
	v3CleanSHA, err := profiles.CommitRepoReleaseVariant(ctx, domain.FrameworkRawNode, nodeRepoDir, "v3.0.0", false, 1, 1)
	if err != nil {
		t.Fatalf("CommitRepoReleaseVariant(v3.0.0): %v", err)
	}
	opCleanCanary, err := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{
		OrgID: org.OrgID, EnvID: nodeEnvRec.EnvID, CommitSHA: v3CleanSHA, CanaryWeightPct: 50,
	})
	if err != nil {
		t.Fatalf("TriggerDeployment(clean canary 50%%): %v", err)
	}
	doneCleanCanary := waitOp(opCleanCanary.OperationID)
	if doneCleanCanary.State != domain.OpSucceeded {
		t.Fatalf("clean canary 50%% deploy failed: %+v", doneCleanCanary)
	}

	sawV1Again, sawCleanV3 := false, false
	for i := 0; i < 28 && (!sawV1Again || !sawCleanV3); i++ {
		if st, raw, perr := doSNI(nodeDomain, http.MethodGet, "/healthz", ""); perr == nil && st == http.StatusOK {
			if strings.Contains(raw, `"v1.0.0"`) {
				sawV1Again = true
			}
			if strings.Contains(raw, `"v3.0.0"`) {
				sawCleanV3 = true
			}
		}
	}
	if !sawV1Again || !sawCleanV3 {
		t.Fatalf("expected active 50/50 split between v1.0.0 and v3.0.0, sawV1=%v sawV3=%v", sawV1Again, sawCleanV3)
	}

	evalGood, err := svc.EvaluateEnvironmentCanary(ctx, admin, control.EvaluateCanaryInput{
		OrgID: org.OrgID, EnvID: nodeEnvRec.EnvID, SampleProbesCount: 16, ProbePath: "/items",
	})
	if err != nil || !strings.Contains(evalGood.ExecutedAction, "promote") || evalGood.Environment.CanaryWeightPct != 0 || evalGood.Environment.ActiveReleaseID != doneCleanCanary.ReleaseID {
		t.Fatalf("expected healthy canary promotion to 100%% (%s), got %+v err=%v", doneCleanCanary.ReleaseID, evalGood, err)
	}

	for i := 0; i < 12; i++ {
		st, raw, perr := doSNI(nodeDomain, http.MethodGet, "/healthz", "")
		if perr != nil || st != http.StatusOK || !strings.Contains(raw, `"v3.0.0"`) {
			t.Fatalf("expected 100%% promoted v3.0.0 on probe #%d, got st=%d body=%s err=%v", i, st, raw, perr)
		}
	}
	if st, raw, perr := doSNI(nodeDomain, http.MethodGet, "/items", ""); perr != nil || st != http.StatusOK || !strings.Contains(raw, `"canary-seed-v1"`) {
		t.Fatalf("expected preserved /items on promoted v3.0.0, got st=%d body=%s err=%v", st, raw, perr)
	}

	bcmRec, err := svc.RunOrgBCMCertify(ctx, admin, control.RunBCMInput{
		OrgID: org.OrgID, ServerID: srv.ServerID, ScannerName: "sshd-bcm-529", Preset: "clean_constant_space_elf",
	})
	if err != nil || !bcmRec.HostAgentVerified || bcmRec.Verdict != "PASS" {
		t.Fatalf("RunOrgBCMCertify on OpenSSH host failed: %+v err=%v", bcmRec, err)
	}
	gbrRec, err := svc.RunOrgGoldbergRaoCertify(ctx, admin, control.RunGoldbergRaoInput{
		OrgID: org.OrgID, ServerID: srv.ServerID, TopologyName: "sshd-gbr-530", Preset: "resilient_binary_blocking_trunk",
	})
	if err != nil || !gbrRec.HostAgentVerified || gbrRec.Verdict != "PASS" || gbrRec.PrimitiveOrdinal != 530 {
		t.Fatalf("RunOrgGoldbergRaoCertify (530th) on OpenSSH host failed: %+v err=%v", gbrRec, err)
	}

	stopProber()
	probeWG.Wait()
	if goErrCount.Load() != 0 || goOKCount.Load() < 20 {
		t.Fatalf("expected 0 errors on co-tenant RawGo TLS 1.3 prober during canary rollback + promotion, got ok=%d err=%d",
			goOKCount.Load(), goErrCount.Load())
	}

	t.Logf("SSHD_COTENANT_CANARY_GUARDRAIL_PROMOTE_PASS: bad v2.0.0-bad-canary auto-rolled back (HMAC webhook verified), clean v3.0.0 promoted 50%%->100%%, co-tenant RawGo %d OK / 0 errors!",
		goOKCount.Load())
}
