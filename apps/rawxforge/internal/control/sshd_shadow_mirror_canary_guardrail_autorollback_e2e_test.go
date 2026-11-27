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
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/control"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/profiles"
)

// TestDisposableSSHDShadowMirrorAndCanaryGuardrailAutoRollbackE2E verifies on a live disposable
// linux/amd64 OpenSSH target (`rf-sshd-vps:local` enrolled via `run-authorized-hostinger-cutover.sh`):
//  1. Deploying non-root `rawxapp` `RawNode` `v1.0.0` behind RFC 8555 ACME `http-01` TLS 1.3 SNI.
//  2. Asynchronous dark/shadow HTTP mirroring (`ConfigureEnvShadowMirror`, `SamplePct: 100`,
//     `SafeMethodsOnly: true`, `RedactCredentials: true`) against a container-local shadow observer,
//     proving:
//       - `Authorization` and `Cookie` credentials sent over primary TLS 1.3 SNI are stripped before
//         hitting the shadow target.
//       - `POST /items` is never mirrored (`SafeMethodsOnly: true`), whereas `GET /healthz` (200 parity)
//         and `GET /version` (shadow `502` divergence) are mirrored asynchronously with zero impact on
//         primary `200 OK` responses, and `ListOrgShadowMirrors` records the divergence via `GetShadowMirrorMetrics`.
//  3. Weighted canary deployment (`v2.0.0-bad-canary` at `CanaryWeightPct: 60`) whose `/healthz` passes
//     staging readiness while `/items` regresses with HTTP `503`, evaluated live by
//     `EvaluateEnvironmentCanary` (`AutoRollback: true`, `MaxErrorRate: 0.05`, `ProbePath: "/items"`),
//     triggering automatic fenced `AbortCanaryRelease` back to 100% `v1.0.0` plus an HMAC-SHA256 signed
//     `canary.auto_rollback` alert webhook delivery.
func TestDisposableSSHDShadowMirrorAndCanaryGuardrailAutoRollbackE2E(t *testing.T) {
	for _, bin := range []string{"docker", "ssh-keygen", "ssh"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s not installed; skipping OpenSSH shadow mirror & canary auto-rollback E2E", bin)
		}
	}
	if err := exec.Command("docker", "image", "inspect", "rf-sshd-vps:local").Run(); err != nil {
		t.Skip("rf-sshd-vps:local image not present; skipping OpenSSH shadow mirror & canary auto-rollback E2E")
	}

	ctx := context.Background()
	baseDir := t.TempDir()
	dataDir := filepath.Join(baseDir, "shadow-canary-control-data")
	kitDir := filepath.Join(baseDir, "shadow-canary-kit")

	appRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve appRoot: %v", err)
	}
	rawgoRoot, err := filepath.Abs(filepath.Join(appRoot, "..", ".."))
	if err != nil {
		t.Fatalf("resolve rawgoRoot: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-shadow-cli")
	buildCmd := exec.CommandContext(ctx, "go", "build", "-o", cliBin, "./cmd/rawxforge")
	buildCmd.Dir = appRoot
	if out, berr := buildCmd.CombinedOutput(); berr != nil {
		t.Fatalf("go build rawxforge CLI: %v\n%s", berr, string(out))
	}

	const hostID = "srv_sshd_shadow_canary_01"
	const prodDomain = "app.shadowcanary.pilot.internal"
	const alertSecret = "whsec_wave72_canary_autorollback_hmac_2026"

	if out, err := exec.CommandContext(ctx, cliBin,
		"pilot-kit",
		"--app-root", appRoot,
		"--data-dir", dataDir,
		"--out", kitDir,
		"--server-id", hostID,
		"--name", "sshd-shadow-canary-01",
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

	cname := fmt.Sprintf("rf-sshd-shcan-%d", time.Now().UnixNano()%100000)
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
		"--tmpfs", "/home:rw,exec,size=64m",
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

	svc, err := control.New(control.Options{
		AppRoot:            appRoot,
		RawGoRoot:          rawgoRoot,
		DataDir:            dataDir,
		HTTPAddr:           "127.0.0.1:0",
		BootstrapToken:     "rfboot_shadow_canary_0123456789abcdef",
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
		"rfboot_shadow_canary_0123456789abcdef",
		"shadow-canary@firstprinciplelab.test",
		"Shadow Canary Architect",
		"FirstPrinciple#2026!",
		"Bootstrap Org",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}
	org, err := svc.CreateOrganization(ctx, admin, "First Principle Shadow & Canary Lab", "shadow-canary@firstprinciplelab.test", "scale")
	if err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}

	srv, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "sshd-shadow-canary-01", "us-east", fmt.Sprintf("127.0.0.1:%d", rpcPort), tokDoc.RawBearerToken, strings.TrimSpace(string(certRaw)))
	if err != nil || srv.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer: %+v err=%v", srv, err)
	}

	repoDir := filepath.Join(baseDir, "rawnode-shadow-canary-repo")
	v1SHA, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", repoDir, svc.HostEnvironment())
	if err != nil {
		t.Fatalf("MaterializeRepresentativeRepo: %v", err)
	}

	proj, _ := svc.CreateProject(ctx, admin, org.OrgID, "Shadow & Canary Suite", "Dark Mirroring + Automated SLO Guardrail Rollback")
	repoRec, err := svc.ConnectRepository(ctx, admin, org.OrgID, "github", "Shadow Canary RawNode", "fpl/shadow-canary-rawnode", repoDir, "main", "", "whsec_shadow_canary_repo_2026", true)
	if err != nil {
		t.Fatalf("ConnectRepository: %v", err)
	}
	svcRec, err := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "shadow-canary-web",
		Framework: domain.FrameworkRawNode, CompositionMode: "mvc", RepoID: repoRec.RepoID, Branch: "main",
	})
	if err != nil {
		t.Fatalf("CreateService: %v", err)
	}

	prodEnv, err := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID:            org.OrgID,
		ProjectID:        proj.ProjectID,
		ServiceID:        svcRec.ServiceID,
		ServerID:         srv.ServerID,
		Name:             "Production",
		Kind:             "production",
		Domain:           prodDomain,
		AllowRootFixture: false,
		RuntimeUser:      "rawxapp",
	})
	if err != nil {
		t.Fatalf("CreateEnvironment: %v", err)
	}

	opV1, err := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{OrgID: org.OrgID, EnvID: prodEnv.EnvID, CommitSHA: v1SHA})
	if err != nil {
		t.Fatalf("TriggerDeployment(v1): %v", err)
	}
	wctx, cancel := context.WithTimeout(ctx, 180*time.Second)
	doneV1, err := svc.WaitForOperation(wctx, org.OrgID, opV1.OperationID)
	cancel()
	if err != nil || doneV1.State != domain.OpSucceeded {
		t.Fatalf("v1 deploy failed: %+v err=%v", doneV1, err)
	}
	v1RelID := doneV1.ReleaseID

	tlsRec, err := svc.IssueDomainTLSWithOptions(ctx, admin, control.IssueDomainTLSInput{
		OrgID: org.OrgID, EnvID: prodEnv.EnvID, Domain: prodDomain, IssuerMode: "acme_local_ca", ChallengeType: "http-01",
	})
	if err != nil || tlsRec.Status != "active" {
		t.Fatalf("IssueDomainTLSWithOptions(http-01): %+v err=%v", tlsRec, err)
	}

	doHTTPS := func(method, path, body string, extraHeaders map[string]string) (int, string, error) {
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
		for k, v := range extraHeaders {
			req.Header.Set(k, v)
		}
		resp, err := httpsCli.Do(req)
		if err != nil {
			return 0, "", err
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(raw), nil
	}

	if st, raw, err := doHTTPS(http.MethodGet, "/version", "", nil); err != nil || st != http.StatusOK || !strings.Contains(raw, `"v1.0.0"`) {
		t.Fatalf("expected TLS 1.3 v1.0.0, got st=%d body=%s err=%v", st, raw, err)
	}

	// =========================================================================
	// PART 1: Dark/Shadow Traffic Mirroring (`SamplePct: 100`, `SafeMethodsOnly: true`,
	//         `RedactCredentials: true`) & Divergence Capture
	// =========================================================================
	startShadowPy := `set -e
cat >/tmp/shadow_observer.py <<'PY'
import http.server, json

LOG = "/tmp/shadow_requests.jsonl"

class H(http.server.BaseHTTPRequestHandler):
    def log_message(self, *args):
        pass
    def _record(self):
        entry = {
            "method": self.command,
            "path": self.path,
            "authorization": self.headers.get("Authorization", ""),
            "cookie": self.headers.get("Cookie", ""),
            "x_api_key": self.headers.get("X-Api-Key", ""),
        }
        with open(LOG, "a", encoding="utf-8") as f:
            f.write(json.dumps(entry) + "\n")
    def do_GET(self):
        self._record()
        if self.path.startswith("/version"):
            body = b'{"ok":false,"shadow_divergence":true}'
            self.send_response(502)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)
            return
        body = b'{"ok":true,"framework":"rawnode","mode":"mvc","mvc_loaded":true,"release":"v1.0.0","schema_version":1}'
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)
    def do_POST(self):
        self._record()
        self.send_response(201)
        self.end_headers()

http.server.ThreadingHTTPServer(("127.0.0.1", 19988), H).serve_forever()
PY
rm -f /tmp/shadow_requests.jsonl
nohup python3 /tmp/shadow_observer.py >/tmp/shadow_observer.log 2>&1 </dev/null &
for i in $(seq 1 30); do
  python3 -c 'import socket; s=socket.create_connection(("127.0.0.1",19988),0.2); s.close()' 2>/dev/null && exit 0
  sleep 0.1
done
exit 1
`
	if out, err := exec.CommandContext(ctx, "docker", "exec", cname, "bash", "-c", startShadowPy).CombinedOutput(); err != nil {
		t.Fatalf("start container shadow observer: %v\n%s", err, string(out))
	}

	shadowPol, err := svc.ConfigureEnvShadowMirror(ctx, admin, control.ConfigureShadowMirrorInput{
		OrgID:              org.OrgID,
		EnvID:              prodEnv.EnvID,
		Enabled:            true,
		TargetURL:          "http://127.0.0.1:19988",
		SamplePct:          100,
		SafeMethodsOnly:    true,
		RedactCredentials:  true,
		LatencyDeltaWarnMS: 120,
	})
	if err != nil || !shadowPol.Enabled || shadowPol.TargetURL != "http://127.0.0.1:19988" {
		t.Fatalf("ConfigureEnvShadowMirror: %+v err=%v", shadowPol, err)
	}

	credHeaders := map[string]string{
		"Authorization": "Bearer super-secret-prod-token-wave72",
		"Cookie":        "rf_session=super-secret-cookie-wave72",
	}

	// 1) Safe GET /healthz -> mirrored (200 == 200 status match)
	if st, _, err := doHTTPS(http.MethodGet, "/healthz", "", credHeaders); err != nil || st != http.StatusOK {
		t.Fatalf("shadowed GET /healthz failed: st=%d err=%v", st, err)
	}
	// 2) Safe GET /version -> shadow returns 502, primary STILL returns 200 OK ("v1.0.0") with zero customer error!
	if st, raw, err := doHTTPS(http.MethodGet, "/version", "", credHeaders); err != nil || st != http.StatusOK || !strings.Contains(raw, `"v1.0.0"`) {
		t.Fatalf("shadowed GET /version failed or leaked shadow 502: st=%d body=%s err=%v", st, raw, err)
	}
	// 3) Unsafe POST /items -> primary 201 Created, MUST NOT be mirrored (`SafeMethodsOnly: true`)!
	if st, _, err := doHTTPS(http.MethodPost, "/items", `{"key":"shadow-guard","value":"v1-only"}`, credHeaders); err != nil || st != http.StatusCreated {
		t.Fatalf("POST /items failed: st=%d err=%v", st, err)
	}

	// ListOrgShadowMirrors invokes GetShadowMirrorMetrics (which calls ShadowRegistry.WaitPending)
	mirrors := svc.ListOrgShadowMirrors(ctx, org.OrgID)
	if len(mirrors) != 1 {
		t.Fatalf("expected 1 shadow mirror record, got %d", len(mirrors))
	}
	sm := mirrors[0]
	if sm.MirroredTotal != 2 || sm.StatusMatchTotal < 1 || sm.StatusMismatchTotal < 1 || len(sm.RecentDivergences) < 1 {
		t.Fatalf("unexpected shadow mirror metrics (expected MirroredTotal=2, StatusMatch>=1, StatusMismatch>=1, RecentDivergences>=1): %+v", sm)
	}

	shadowLogRaw, err := exec.CommandContext(ctx, "docker", "exec", cname, "cat", "/tmp/shadow_requests.jsonl").CombinedOutput()
	if err != nil {
		t.Fatalf("read /tmp/shadow_requests.jsonl: %v (%s)", err, string(shadowLogRaw))
	}
	shadowLog := string(shadowLogRaw)
	if strings.Contains(shadowLog, `"POST"`) || strings.Contains(shadowLog, `"/items"`) {
		t.Fatalf("SafeMethodsOnly=true leaked POST /items to shadow observer: %s", shadowLog)
	}
	if strings.Contains(shadowLog, "super-secret-prod-token-wave72") || strings.Contains(shadowLog, "super-secret-cookie-wave72") {
		t.Fatalf("RedactCredentials=true leaked live Authorization/Cookie secrets to shadow observer: %s", shadowLog)
	}
	if !strings.Contains(shadowLog, `"/healthz"`) || !strings.Contains(shadowLog, `"/version"`) {
		t.Fatalf("expected /healthz and /version in shadow observer log, got: %s", shadowLog)
	}

	// Disable shadow mirror cleanly before Canary SLO guardrail evaluation
	if _, err := svc.ConfigureEnvShadowMirror(ctx, admin, control.ConfigureShadowMirrorInput{
		OrgID: org.OrgID, EnvID: prodEnv.EnvID, Enabled: false,
	}); err != nil {
		t.Fatalf("disable shadow mirror: %v", err)
	}

	// =========================================================================
	// PART 2: Weighted Canary Deployment + Automated Guardrail Auto-Rollback
	//         + Signed `canary.auto_rollback` Incident Webhook
	// =========================================================================
	var whMu sync.Mutex
	var receivedEvent, receivedSig string
	var receivedBody []byte
	alertSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		whMu.Lock()
		receivedEvent = r.Header.Get("X-RawXForge-Event")
		receivedSig = r.Header.Get("X-RawXForge-Signature-256")
		receivedBody = b
		whMu.Unlock()
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer alertSrv.Close()

	if _, err := svc.CreateAlertWebhook(ctx, admin, org.OrgID, "Canary Auto-Rollback Sink", alertSrv.URL, alertSecret, []string{"canary.auto_rollback"}); err != nil {
		t.Fatalf("CreateAlertWebhook: %v", err)
	}

	if _, err := svc.ConfigureEnvironmentCanaryPolicy(ctx, admin, control.ConfigureCanaryPolicyInput{
		OrgID:           org.OrgID,
		EnvID:           prodEnv.EnvID,
		Enabled:         true,
		Steps:           []int{60, 100},
		MinSampleCount:  6,
		MaxErrorRate:    0.05,
		MaxP95LatencyMS: 300,
		AutoRollback:    true,
	}); err != nil {
		t.Fatalf("ConfigureEnvironmentCanaryPolicy: %v", err)
	}

	// Inject a runtime 503 regression on GET /items in v2.0.0-bad-canary while keeping /healthz 200 OK
	// so staging health passes and traffic enters the 60% canary split!
	serverMJSPath := filepath.Join(repoDir, "server.mjs")
	rawServerMJS, err := os.ReadFile(serverMJSPath)
	if err != nil {
		t.Fatalf("read server.mjs: %v", err)
	}
	patchedServerMJS := strings.Replace(
		string(rawServerMJS),
		"app.get('/items', (_req, res) => {",
		"app.get('/items', (_req, res) => {\n  if (meta.release === 'v2.0.0-bad-canary') { return res.status(503).json({ ok: false, error: 'canary_503_regression', release: meta.release }); }",
		1,
	)
	if patchedServerMJS == string(rawServerMJS) {
		t.Fatal("failed to patch GET /items in server.mjs for canary regression")
	}
	if err := os.WriteFile(serverMJSPath, []byte(patchedServerMJS), 0o640); err != nil {
		t.Fatalf("write patched server.mjs: %v", err)
	}
	v2BadSHA, err := profiles.CommitRepoReleaseVariant(ctx, domain.FrameworkRawNode, repoDir, "v2.0.0-bad-canary", false, 1, 1)
	if err != nil {
		t.Fatalf("CommitRepoReleaseVariant(v2.0.0-bad-canary): %v", err)
	}

	opCanary, err := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{
		OrgID:           org.OrgID,
		EnvID:           prodEnv.EnvID,
		CommitSHA:       v2BadSHA,
		CanaryWeightPct: 60,
	})
	if err != nil {
		t.Fatalf("TriggerDeployment(canary 60%%): %v", err)
	}
	wctxCan, cancelCan := context.WithTimeout(ctx, 180*time.Second)
	doneCanary, err := svc.WaitForOperation(wctxCan, org.OrgID, opCanary.OperationID)
	cancelCan()
	if err != nil || doneCanary.State != domain.OpSucceeded {
		t.Fatalf("canary deploy failed: %+v err=%v", doneCanary, err)
	}

	// Confirm weighted split is active on the Linux edge before SLO gate evaluation (`/healthz` reports `meta.release`)
	sawV1, sawBadV2 := false, false
	for i := 0; i < 24 && (!sawV1 || !sawBadV2); i++ {
		st, raw, err := doHTTPS(http.MethodGet, "/healthz", "", nil)
		if err == nil && st == http.StatusOK {
			if strings.Contains(raw, `"v1.0.0"`) {
				sawV1 = true
			}
			if strings.Contains(raw, `"v2.0.0-bad-canary"`) {
				sawBadV2 = true
			}
		}
	}
	if !sawV1 || !sawBadV2 {
		t.Fatalf("expected active 40/60 canary split serving both v1.0.0 and v2.0.0-bad-canary, sawV1=%v sawBadV2=%v", sawV1, sawBadV2)
	}

	// Trigger live edge telemetry sampling on `/items` (`TotalRequests: 0` -> `sampleLiveEnvironmentTelemetry`)!
	evalRes, err := svc.EvaluateEnvironmentCanary(ctx, admin, control.EvaluateCanaryInput{
		OrgID:             org.OrgID,
		EnvID:             prodEnv.EnvID,
		SampleProbesCount: 20,
		ProbePath:         "/items",
	})
	if err != nil {
		t.Fatalf("EvaluateEnvironmentCanary: %v", err)
	}
	if evalRes.ExecutedAction != "rollback" {
		t.Fatalf("expected ExecutedAction=rollback, got %+v", evalRes)
	}
	if evalRes.Decision.ObservedErrorRate <= 0.05 {
		t.Fatalf("expected ObservedErrorRate > 0.05, got %.3f", evalRes.Decision.ObservedErrorRate)
	}
	if evalRes.Environment.CanaryReleaseID != "" || evalRes.Environment.CanaryWeightPct != 0 || evalRes.Environment.ActiveReleaseID != v1RelID {
		t.Fatalf("expected canary aborted and ActiveReleaseID restored to %s, got %+v", v1RelID, evalRes.Environment)
	}

	// Verify signed `canary.auto_rollback` webhook delivery!
	whMu.Lock()
	gotEvent := receivedEvent
	gotSig := receivedSig
	gotBody := append([]byte(nil), receivedBody...)
	whMu.Unlock()
	if gotEvent != "canary.auto_rollback" {
		t.Fatalf("expected X-RawXForge-Event=canary.auto_rollback, got %q", gotEvent)
	}
	mac := hmac.New(sha256.New, []byte(alertSecret))
	mac.Write(gotBody)
	wantSig := "sha256=" + hex.EncodeToString(mac.Sum(nil))
	if gotSig != wantSig {
		t.Fatalf("webhook HMAC-SHA256 mismatch: got %q want %q", gotSig, wantSig)
	}
	if !strings.Contains(string(gotBody), doneCanary.ReleaseID) || !strings.Contains(string(gotBody), v1RelID) {
		t.Fatalf("expected aborted canary %s and restored release %s in webhook payload: %s", doneCanary.ReleaseID, v1RelID, string(gotBody))
	}

	// Verify 12/12 post-rollback TLS 1.3 SNI requests to both `/healthz` and `/items` return 200 OK from v1.0.0 as non-root rawxapp!
	for i := 0; i < 12; i++ {
		if st, raw, err := doHTTPS(http.MethodGet, "/healthz", "", nil); err != nil || st != http.StatusOK || !strings.Contains(raw, `"v1.0.0"`) {
			t.Fatalf("post-rollback /healthz #%d failed: st=%d body=%s err=%v", i, st, raw, err)
		}
		if st, raw, err := doHTTPS(http.MethodGet, "/items", "", nil); err != nil || st != http.StatusOK || !strings.Contains(raw, `"shadow-guard"`) {
			t.Fatalf("post-rollback /items #%d failed: st=%d body=%s err=%v", i, st, raw, err)
		}
	}

	psOut, err := exec.CommandContext(ctx, "docker", "exec", cname, "sh", "-c",
		fmt.Sprintf("ps -eo user,args | grep -F %q | grep -v runuser | grep -v grep", prodEnv.EnvID)).CombinedOutput()
	if err != nil || !strings.HasPrefix(strings.TrimSpace(string(psOut)), "rawxapp ") {
		t.Fatalf("expected restored workload running strictly as non-root rawxapp, got err=%v ps=%s", err, string(psOut))
	}
}
