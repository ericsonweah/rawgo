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
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/vcs"
)

// TestDisposableSSHDCoTenantMultiPRPreviewAutoTLSBackingAndZeroResidueTeardownE2E qualifies on a
// live disposable linux/amd64 OpenSSH container (`rf-sshd-vps:local` enrolled via `run-authorized-hostinger-cutover.sh`):
//  1. Co-tenant `RawGo` (`prod-go.wave78.pilot.internal`) and `RawNode` (`prod-node.wave78.pilot.internal`)
//     production workloads running strictly as non-root `rawxapp` under a continuous background TLS 1.3 SNI prober (0 drops).
//  2. Forged GitHub webhook HMAC rejection (`403 Forbidden`) + duplicate `X-GitHub-Delivery` idempotency guard.
//  3. Concurrent co-existing ephemeral PR previews (`PR #78` + `PR #79`) with automatic RFC 8555 `http-01` ACME TLS 1.3 SNI,
//     inherited base env vars, and isolated PR-linked backing stores (`sqlite` on PR #78, `redis` MiniServer on PR #79).
//  4. `synchronize` (`v1.0.0 -> v2.0.0`) on PR #78 preserving stateful `/items` while PR #79 and both prod tenants stay untouched.
//  5. Selective `closed` teardown of PR #78 proving zero host residue while PR #79 + prod continue serving TLS 1.3 `200 OK`,
//     followed by PR #79 zero-residue teardown + live OpenSSH Wave 78 `533rd` & `534th` HostAgent RPC co-verification.
func TestDisposableSSHDCoTenantMultiPRPreviewAutoTLSBackingAndZeroResidueTeardownE2E(t *testing.T) {
	for _, bin := range []string{"docker", "ssh-keygen", "ssh", "python3"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s not installed; skipping OpenSSH co-tenant multi-PR preview E2E", bin)
		}
	}
	if err := exec.Command("docker", "image", "inspect", "rf-sshd-vps:local").Run(); err != nil {
		t.Skip("rf-sshd-vps:local image not present; skipping OpenSSH co-tenant multi-PR preview E2E")
	}

	ctx := context.Background()
	baseDir := t.TempDir()
	dataDir := filepath.Join(baseDir, "w78-multipr-control-data")
	kitDir := filepath.Join(baseDir, "w78-multipr-kit")

	appRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve appRoot: %v", err)
	}
	rawgoRoot, err := filepath.Abs(filepath.Join(appRoot, "..", ".."))
	if err != nil {
		t.Fatalf("resolve rawgoRoot: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-w78-multipr-cli")
	buildCmd := exec.CommandContext(ctx, "go", "build", "-o", cliBin, "./cmd/rawxforge")
	buildCmd.Dir = appRoot
	if out, berr := buildCmd.CombinedOutput(); berr != nil {
		t.Fatalf("go build rawxforge CLI: %v\n%s", berr, string(out))
	}

	const hostID = "srv_sshd_w78_multipr_01"
	const prodGoDomain = "prod-go.wave78.pilot.internal"
	const prodNodeDomain = "prod-node.wave78.pilot.internal"
	const pr78Domain = "pr-78." + prodNodeDomain
	const pr79Domain = "pr-79." + prodNodeDomain
	const whSecret = "whsec_wave78_cotenant_multipr_hmac_secret"

	if out, err := exec.CommandContext(ctx, cliBin,
		"pilot-kit",
		"--app-root", appRoot,
		"--data-dir", dataDir,
		"--out", kitDir,
		"--server-id", hostID,
		"--name", "sshd-w78-multipr-01",
		"--arch", "amd64",
		"--pilot-domain", prodNodeDomain,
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

	cname := fmt.Sprintf("rf-sshd-w78mpr-%d", time.Now().UnixNano()%100000)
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
		BootstrapToken:     "rfboot_w78_multipr_0123456789abcdef",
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
		"rfboot_w78_multipr_0123456789abcdef",
		"multipr-w78@firstprinciplelab.test",
		"Multi-PR Co-Tenant Architect",
		"FirstPrinciple#2026!",
		"Bootstrap Org",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}
	org, err := svc.CreateOrganization(ctx, admin, "First Principle Multi-PR Co-Tenant Lab", "multipr-w78@firstprinciplelab.test", "scale")
	if err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}

	srv, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "sshd-w78-multipr-01", "us-east", fmt.Sprintf("127.0.0.1:%d", rpcPort), tokDoc.RawBearerToken, strings.TrimSpace(string(certRaw)))
	if err != nil || srv.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer: %+v err=%v", srv, err)
	}

	waitOp := func(opID string) domain.Operation {
		t.Helper()
		wctx, cancel := context.WithTimeout(ctx, 210*time.Second)
		defer cancel()
		done, werr := svc.WaitForOperation(wctx, org.OrgID, opID)
		if werr != nil || done.State != domain.OpSucceeded {
			t.Fatalf("operation %s failed: %+v err=%v", opID, done, werr)
		}
		return done
	}

	proj, _ := svc.CreateProject(ctx, admin, org.OrgID, "Wave 78 Co-Tenant Multi-PR", "RawGo Prod + RawNode Prod + Concurrent PR #78 & #79 Previews")

	// 1A. Co-Tenant A: RawGo MVC Production (`prod-go.wave78.pilot.internal`)
	goRepoDir := filepath.Join(baseDir, "rawgo-prod-repo")
	goV1SHA, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawGo, "mvc", goRepoDir, svc.HostEnvironment())
	if err != nil {
		t.Fatalf("MaterializeRepresentativeRepo(RawGo): %v", err)
	}
	goRepoRec, _ := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", "RawGo CoTenant", "fpl/rawgo-cotenant", goRepoDir, "main", "", "", false)
	goSvcRec, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "cotenant-rawgo-prod",
		Framework: domain.FrameworkRawGo, CompositionMode: "mvc", RepoID: goRepoRec.RepoID, Branch: "main",
	})
	prodGoEnv, err := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: goSvcRec.ServiceID, ServerID: srv.ServerID,
		Name: "RawGo Production", Kind: "production", Domain: prodGoDomain, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})
	if err != nil {
		t.Fatalf("CreateEnvironment(prodGo): %v", err)
	}
	opGo, err := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{OrgID: org.OrgID, EnvID: prodGoEnv.EnvID, CommitSHA: goV1SHA})
	if err != nil {
		t.Fatalf("TriggerDeployment(prodGo): %v", err)
	}
	waitOp(opGo.OperationID)

	if tlsGo, err := svc.IssueDomainTLSWithOptions(ctx, admin, control.IssueDomainTLSInput{
		OrgID: org.OrgID, EnvID: prodGoEnv.EnvID, Domain: prodGoDomain, IssuerMode: "acme_local_ca", ChallengeType: "http-01",
	}); err != nil || tlsGo.Status != "active" {
		t.Fatalf("IssueDomainTLSWithOptions(prodGo): %+v err=%v", tlsGo, err)
	}

	// 1B. Co-Tenant B: RawNode MVC Production (`prod-node.wave78.pilot.internal`) with PR Preview AutoTLS Policy
	nodeRepoDir := filepath.Join(baseDir, "rawnode-pr-repo")
	nodeV1SHA, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", nodeRepoDir, svc.HostEnvironment())
	if err != nil {
		t.Fatalf("MaterializeRepresentativeRepo(RawNode): %v", err)
	}
	nodeRepoRec, err := svc.ConnectRepository(ctx, admin, org.OrgID, "github", "RawNode Multi-PR", "fpl/rawnode-multipr", nodeRepoDir, "main", "", whSecret, true)
	if err != nil {
		t.Fatalf("ConnectRepository(RawNode): %v", err)
	}
	nodeSvcRec, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "cotenant-rawnode-web",
		Framework: domain.FrameworkRawNode, CompositionMode: "mvc", RepoID: nodeRepoRec.RepoID, Branch: "main",
	})
	if _, err := svc.ConfigureServicePRPreviewPolicy(ctx, admin, org.OrgID, nodeSvcRec.ServiceID, true, "pr-{number}.{base_domain}", true, true); err != nil {
		t.Fatalf("ConfigureServicePRPreviewPolicy: %v", err)
	}
	prodNodeEnv, err := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: nodeSvcRec.ServiceID, ServerID: srv.ServerID,
		Name: "RawNode Production", Kind: "production", Domain: prodNodeDomain, AllowRootFixture: false, RuntimeUser: "rawxapp",
		EnvVars: map[string]string{"BASE_TENANT_POLICY": "wave78-strict"},
	})
	if err != nil {
		t.Fatalf("CreateEnvironment(prodNode): %v", err)
	}
	opNode, err := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{OrgID: org.OrgID, EnvID: prodNodeEnv.EnvID, CommitSHA: nodeV1SHA})
	if err != nil {
		t.Fatalf("TriggerDeployment(prodNode): %v", err)
	}
	waitOp(opNode.OperationID)

	if tlsNode, err := svc.IssueDomainTLSWithOptions(ctx, admin, control.IssueDomainTLSInput{
		OrgID: org.OrgID, EnvID: prodNodeEnv.EnvID, Domain: prodNodeDomain, IssuerMode: "acme_local_ca", ChallengeType: "http-01",
	}); err != nil || tlsNode.Status != "active" {
		t.Fatalf("IssueDomainTLSWithOptions(prodNode): %+v err=%v", tlsNode, err)
	}

	doHTTPS := func(sniHost, method, path, body string) (int, string, error) {
		httpsCli := &http.Client{
			Timeout: 6 * time.Second,
			Transport: &http.Transport{
				DisableKeepAlives: true,
				TLSClientConfig: &tls.Config{
					MinVersion:         tls.VersionTLS13,
					ServerName:         sniHost,
					InsecureSkipVerify: true,
				},
			},
		}
		var rdr io.Reader
		if body != "" {
			rdr = strings.NewReader(body)
		}
		req, _ := http.NewRequestWithContext(ctx, method, fmt.Sprintf("https://127.0.0.1:%d%s", httpsPort, path), rdr)
		req.Host = sniHost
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

	for _, dom := range []string{prodGoDomain, prodNodeDomain} {
		if st, raw, err := doHTTPS(dom, http.MethodGet, "/version", ""); err != nil || st != http.StatusOK || !strings.Contains(raw, `"v1.0.0"`) {
			t.Fatalf("expected %s TLS 1.3 v1.0.0, got st=%d body=%s err=%v", dom, st, raw, err)
		}
	}

	// Start continuous background TLS 1.3 SNI prober across BOTH production tenants!
	stopProbe := make(chan struct{})
	var probeWG sync.WaitGroup
	var prodChecks, prodDrops atomic.Int64
	probeWG.Add(1)
	go func() {
		defer probeWG.Done()
		for {
			select {
			case <-stopProbe:
				return
			default:
			}
			for _, dom := range []string{prodGoDomain, prodNodeDomain} {
				st, _, herr := doHTTPS(dom, http.MethodGet, "/healthz", "")
				prodChecks.Add(1)
				if herr != nil || st != http.StatusOK {
					prodDrops.Add(1)
				}
			}
			time.Sleep(55 * time.Millisecond)
		}
	}()

	baseURL := "http://" + svc.Addr()

	// 2. Security guard: forged GitHub HMAC signature MUST be rejected (`403 Forbidden`)!
	forgedPayload := []byte(`{"action":"opened","number":999,"pull_request":{"number":999,"title":"forged","merged":false,"head":{"ref":"main","sha":"` + nodeV1SHA + `"},"base":{"ref":"main"}},"repository":{"full_name":"fpl/rawnode-multipr"}}`)
	forgedReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/webhooks/github/"+nodeRepoRec.RepoID, strings.NewReader(string(forgedPayload)))
	forgedReq.Header.Set("X-GitHub-Delivery", "del-forged-999")
	forgedReq.Header.Set("X-GitHub-Event", "pull_request")
	forgedReq.Header.Set("X-Hub-Signature-256", "sha256=0000000000000000000000000000000000000000000000000000000000000000")
	forgedResp, err := http.DefaultClient.Do(forgedReq)
	if err != nil || forgedResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden for forged webhook HMAC, got resp=%v err=%v", forgedResp, err)
	}
	_ = forgedResp.Body.Close()

	sendPRWebhook := func(prNum int, deliveryID, action, sha string, merged bool) (int, domain.WebhookDelivery) {
		t.Helper()
		payload := []byte(fmt.Sprintf(`{
			"action": %q,
			"number": %d,
			"pull_request": {
				"number": %d,
				"title": "Wave 78 multi-PR preview #%d",
				"merged": %v,
				"head": { "ref": "main", "sha": %q },
				"base": { "ref": "main" }
			},
			"repository": { "full_name": "fpl/rawnode-multipr" }
		}`, action, prNum, prNum, prNum, merged, sha))
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/webhooks/github/"+nodeRepoRec.RepoID, strings.NewReader(string(payload)))
		req.Header.Set("X-GitHub-Delivery", deliveryID)
		req.Header.Set("X-GitHub-Event", "pull_request")
		req.Header.Set("X-Hub-Signature-256", vcs.SignGitHubWebhook(payload, []byte(whSecret)))
		resp, werr := http.DefaultClient.Do(req)
		if werr != nil {
			t.Fatalf("PR #%d webhook (%s) transport error: %v", prNum, action, werr)
		}
		var del domain.WebhookDelivery
		_ = json.NewDecoder(resp.Body).Decode(&del)
		_ = resp.Body.Close()
		return resp.StatusCode, del
	}

	// 3. Open PR #78 + verify duplicate delivery replay idempotency, then open PR #79!
	st78, del78Open := sendPRWebhook(78, "del-pr78-open", "opened", nodeV1SHA, false)
	if st78 != http.StatusOK || del78Open.Outcome != "preview_deployment_queued" || del78Open.OperationID == "" {
		t.Fatalf("expected preview_deployment_queued for PR #78, got st=%d del=%+v", st78, del78Open)
	}
	// Replay identical X-GitHub-Delivery -> must NOT spawn a second preview environment or second operation!
	_, del78Dup := sendPRWebhook(78, "del-pr78-open", "opened", nodeV1SHA, false)
	if del78Dup.OperationID != "" && del78Dup.OperationID != del78Open.OperationID {
		t.Fatalf("expected duplicate webhook delivery to be deduplicated, got %+v vs %+v", del78Dup, del78Open)
	}
	waitOp(del78Open.OperationID)

	st79, del79Open := sendPRWebhook(79, "del-pr79-open", "opened", nodeV1SHA, false)
	if st79 != http.StatusOK || del79Open.Outcome != "preview_deployment_queued" || del79Open.OperationID == "" {
		t.Fatalf("expected preview_deployment_queued for PR #79, got st=%d del=%+v", st79, del79Open)
	}
	waitOp(del79Open.OperationID)

	var envPR78, envPR79 domain.Environment
	for _, ev := range svc.ListOrgEnvironments(ctx, org.OrgID) {
		if ev.Kind == "preview" && ev.PullRequestNumber == 78 {
			envPR78 = ev
		}
		if ev.Kind == "preview" && ev.PullRequestNumber == 79 {
			envPR79 = ev
		}
	}
	if envPR78.EnvID == "" || envPR79.EnvID == "" || envPR78.EnvID == envPR79.EnvID {
		t.Fatalf("expected distinct preview environments for PR #78 and PR #79, got 78=%+v 79=%+v", envPR78, envPR79)
	}
	for _, pev := range []domain.Environment{envPR78, envPR79} {
		if pev.RuntimeUser != "rawxapp" || pev.AllowRootFixture || pev.EnvVars["BASE_TENANT_POLICY"] != "wave78-strict" {
			t.Fatalf("expected non-root rawxapp + inherited env vars on %s, got %+v", pev.Domain, pev)
		}
		if st, raw, err := doHTTPS(pev.Domain, http.MethodGet, "/version", ""); err != nil || st != http.StatusOK || !strings.Contains(raw, `"v1.0.0"`) {
			t.Fatalf("expected %s TLS 1.3 v1.0.0, got st=%d body=%s err=%v", pev.Domain, st, raw, err)
		}
	}

	// Provision isolated PR-linked backing stores (`sqlite` on PR #78, `redis` MiniServer on PR #79)
	bvc78, err := svc.ProvisionBackingService(ctx, admin, control.ProvisionBackingServiceInput{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, LinkedEnvID: envPR78.EnvID, ServerID: srv.ServerID, Name: "pr78-sqlite", Engine: "sqlite",
	})
	if err != nil || bvc78.Status != "running" {
		t.Fatalf("ProvisionBackingService(pr78 sqlite): %+v err=%v", bvc78, err)
	}
	bvc79, err := svc.ProvisionBackingService(ctx, admin, control.ProvisionBackingServiceInput{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, LinkedEnvID: envPR79.EnvID, ServerID: srv.ServerID, Name: "pr79-redis", Engine: "redis",
	})
	if err != nil || bvc79.Status != "running" {
		t.Fatalf("ProvisionBackingService(pr79 redis): %+v err=%v", bvc79, err)
	}

	if st, raw, err := doHTTPS(pr78Domain, http.MethodPost, "/items", `{"key":"pr78","value":"isolated-alpha-v1"}`); err != nil || st != http.StatusCreated {
		t.Fatalf("POST /items on PR #78 failed: st=%d body=%s err=%v", st, raw, err)
	}
	if st, raw, err := doHTTPS(pr79Domain, http.MethodPost, "/items", `{"key":"pr79","value":"isolated-beta-v1"}`); err != nil || st != http.StatusCreated {
		t.Fatalf("POST /items on PR #79 failed: st=%d body=%s err=%v", st, raw, err)
	}

	// 4. Synchronize ONLY PR #78 (`v1.0.0 -> v2.0.0`) and verify tenant/PR state isolation!
	nodeV2SHA, err := profiles.CommitRepoReleaseVariant(ctx, domain.FrameworkRawNode, nodeRepoDir, "v2.0.0", false, 1, 1)
	if err != nil {
		t.Fatalf("CommitRepoReleaseVariant(v2): %v", err)
	}
	stSync, del78Sync := sendPRWebhook(78, "del-pr78-sync", "synchronize", nodeV2SHA, false)
	if stSync != http.StatusOK || del78Sync.Outcome != "preview_deployment_queued" {
		t.Fatalf("expected PR #78 synchronize queued, got st=%d del=%+v", stSync, del78Sync)
	}
	waitOp(del78Sync.OperationID)

	if st, raw, err := doHTTPS(pr78Domain, http.MethodGet, "/version", ""); err != nil || st != http.StatusOK || !strings.Contains(raw, `"v2.0.0"`) {
		t.Fatalf("expected PR #78 upgraded to v2.0.0, got st=%d body=%s err=%v", st, raw, err)
	}
	if st, raw, err := doHTTPS(pr78Domain, http.MethodGet, "/items", ""); err != nil || st != http.StatusOK || !strings.Contains(raw, "isolated-alpha-v1") || strings.Contains(raw, "isolated-beta-v1") {
		t.Fatalf("expected PR #78 isolated /items state preserved, got st=%d body=%s err=%v", st, raw, err)
	}
	if st, raw, err := doHTTPS(pr79Domain, http.MethodGet, "/version", ""); err != nil || st != http.StatusOK || !strings.Contains(raw, `"v1.0.0"`) {
		t.Fatalf("expected PR #79 untouched at v1.0.0, got st=%d body=%s err=%v", st, raw, err)
	}
	if st, raw, err := doHTTPS(pr79Domain, http.MethodGet, "/items", ""); err != nil || st != http.StatusOK || !strings.Contains(raw, "isolated-beta-v1") {
		t.Fatalf("expected PR #79 /items untouched, got st=%d body=%s err=%v", st, raw, err)
	}

	// 5. Close ONLY PR #78 -> verify ZERO host residue for PR #78 while PR #79 + both prod tenants stay 200 OK!
	stClose78, del78Close := sendPRWebhook(78, "del-pr78-close", "closed", nodeV2SHA, true)
	if stClose78 != http.StatusOK || del78Close.Outcome != "preview_torn_down" {
		t.Fatalf("expected preview_torn_down for PR #78, got st=%d del=%+v", stClose78, del78Close)
	}

	check78Cmd := fmt.Sprintf(`set -e
test ! -e /var/lib/rawxforge/envs/%s
test ! -e /var/lib/rawxforge/backing/%s
! (ps -eo args | grep -F %q | grep -v grep)
! grep -Fq %q /var/lib/rawxforge/sni_certs.json
test -d /var/lib/rawxforge/envs/%s
test -d /var/lib/rawxforge/backing/%s
grep -Fq %q /var/lib/rawxforge/sni_certs.json
echo PR78_ZERO_RESIDUE_PR79_INTACT_OK
`, envPR78.EnvID, bvc78.BackingID, envPR78.EnvID, pr78Domain, envPR79.EnvID, bvc79.BackingID, pr79Domain)
	if resOut, err := exec.CommandContext(ctx, "docker", "exec", cname, "bash", "-c", check78Cmd).CombinedOutput(); err != nil || !strings.Contains(string(resOut), "PR78_ZERO_RESIDUE_PR79_INTACT_OK") {
		t.Fatalf("selective PR #78 teardown check failed: err=%v out=%s", err, string(resOut))
	}

	if st, raw, err := doHTTPS(pr79Domain, http.MethodGet, "/items", ""); err != nil || st != http.StatusOK || !strings.Contains(raw, "isolated-beta-v1") {
		t.Fatalf("expected PR #79 TLS 1.3 /items still serving after PR #78 teardown, got st=%d body=%s err=%v", st, raw, err)
	}

	// Close PR #79 as well -> verify zero residue for PR #79!
	stClose79, del79Close := sendPRWebhook(79, "del-pr79-close", "closed", nodeV1SHA, false)
	if stClose79 != http.StatusOK || del79Close.Outcome != "preview_torn_down" {
		t.Fatalf("expected preview_torn_down for PR #79, got st=%d del=%+v", stClose79, del79Close)
	}
	check79Cmd := fmt.Sprintf(`set -e
test ! -e /var/lib/rawxforge/envs/%s
test ! -e /var/lib/rawxforge/backing/%s
! (ps -eo args | grep -F %q | grep -v grep)
! grep -Fq %q /var/lib/rawxforge/sni_certs.json
echo PR79_ZERO_RESIDUE_OK
`, envPR79.EnvID, bvc79.BackingID, envPR79.EnvID, pr79Domain)
	if resOut, err := exec.CommandContext(ctx, "docker", "exec", cname, "bash", "-c", check79Cmd).CombinedOutput(); err != nil || !strings.Contains(string(resOut), "PR79_ZERO_RESIDUE_OK") {
		t.Fatalf("PR #79 teardown check failed: err=%v out=%s", err, string(resOut))
	}

	// 6. Live OpenSSH co-verification of Wave 78 533rd & 534th HostAgent RPCs on the enrolled Linux container!
	cglRec, err := svc.RunOrgColussiGalilCertify(ctx, admin, control.RunColussiGalilInput{
		OrgID: org.OrgID, ServerID: srv.ServerID, ScannerName: "sshd-colussigalil-533", Preset: "clean_seccomp_bpf_audit",
	})
	if err != nil || !cglRec.HostAgentVerified || cglRec.Verdict != "PASS" {
		t.Fatalf("expected live HostAgent ColussiGalil PASS, got %+v err=%v", cglRec, err)
	}
	chgRec, err := svc.RunOrgCherkasskyGoldbergCertify(ctx, admin, control.RunCherkasskyGoldbergInput{
		OrgID: org.OrgID, ServerID: srv.ServerID, TopologyName: "sshd-cherkassky-534", Preset: "resilient_anycast_mesh",
	})
	if err != nil || !chgRec.HostAgentVerified || chgRec.Verdict != "PASS" {
		t.Fatalf("expected live HostAgent CherkasskyGoldberg PASS, got %+v err=%v", chgRec, err)
	}

	close(stopProbe)
	probeWG.Wait()
	if prodChecks.Load() < 20 || prodDrops.Load() != 0 {
		t.Fatalf("expected >=20 continuous co-tenant production TLS 1.3 checks with 0 drops, got checks=%d drops=%d", prodChecks.Load(), prodDrops.Load())
	}
}
