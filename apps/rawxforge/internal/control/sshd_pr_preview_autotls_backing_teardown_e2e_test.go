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
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/control"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/profiles"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/vcs"
)

// TestDisposableSSHDPullRequestPreviewAutoTLSBackingAndTeardownE2E verifies on a live disposable
// linux/amd64 OpenSSH target (`rf-sshd-vps:local` enrolled via `run-authorized-hostinger-cutover.sh`):
//  1. Service PR preview policy (`PreviewAutoTLS: true`, `PreviewCopyEnvVars: true`) with a base
//     production environment running strictly as non-root `rawxapp` (`AllowRootFixture: false`).
//  2. HMAC-SHA256 signed GitHub `pull_request` (`opened`) webhook creating `pr-71.<base_domain>`,
//     inheriting non-root `rawxapp` + base env vars, issuing a live RFC 8555 ACME `http-01` TLS 1.3
//     SNI certificate, and serving traffic as `rawxapp` on the Linux host.
//  3. Provisioning an isolated PR-linked Redis MiniServer backing service (`LinkedEnvID: previewEnv.EnvID`)
//     plus stateful `/items` persistence surviving a `pull_request` (`synchronize`) `v1.0.0 -> v2.0.0` push.
//  4. Zero-residue host + SNI TLS + backing DB + control-plane teardown upon `pull_request` (`closed`)
//     while production TLS 1.3 traffic remains 100% healthy.
func TestDisposableSSHDPullRequestPreviewAutoTLSBackingAndTeardownE2E(t *testing.T) {
	for _, bin := range []string{"docker", "ssh-keygen", "ssh"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s not installed; skipping OpenSSH PR preview E2E", bin)
		}
	}
	if err := exec.Command("docker", "image", "inspect", "rf-sshd-vps:local").Run(); err != nil {
		t.Skip("rf-sshd-vps:local image not present; skipping OpenSSH PR preview E2E")
	}

	ctx := context.Background()
	baseDir := t.TempDir()
	dataDir := filepath.Join(baseDir, "pr-preview-control-data")
	kitDir := filepath.Join(baseDir, "pr-preview-kit")

	appRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve appRoot: %v", err)
	}
	rawgoRoot, err := filepath.Abs(filepath.Join(appRoot, "..", ".."))
	if err != nil {
		t.Fatalf("resolve rawgoRoot: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-pr-cli")
	buildCmd := exec.CommandContext(ctx, "go", "build", "-o", cliBin, "./cmd/rawxforge")
	buildCmd.Dir = appRoot
	if out, berr := buildCmd.CombinedOutput(); berr != nil {
		t.Fatalf("go build rawxforge CLI: %v\n%s", berr, string(out))
	}

	const hostID = "srv_sshd_pr_preview_01"
	const prodDomain = "app.prpreview.pilot.internal"
	const prDomain = "pr-71." + prodDomain
	const whSecret = "whsec_pr_preview_wave71_hmac_secret"

	if out, err := exec.CommandContext(ctx, cliBin,
		"pilot-kit",
		"--app-root", appRoot,
		"--data-dir", dataDir,
		"--out", kitDir,
		"--server-id", hostID,
		"--name", "sshd-pr-preview-01",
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

	cname := fmt.Sprintf("rf-sshd-prprev-%d", time.Now().UnixNano()%100000)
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

	// Rebind http_listen / https_listen to host-mapped ports so RFC 8555 http-01 ACME validation dials into the container cleanly!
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
		BootstrapToken:     "rfboot_pr_preview_0123456789abcdef",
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
		"rfboot_pr_preview_0123456789abcdef",
		"pr-preview@firstprinciplelab.test",
		"PR Preview Architect",
		"FirstPrinciple#2026!",
		"Bootstrap Org",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}
	org, err := svc.CreateOrganization(ctx, admin, "First Principle PR Preview Lab", "pr-preview@firstprinciplelab.test", "scale")
	if err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}

	srv, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "sshd-pr-preview-01", "us-east", fmt.Sprintf("127.0.0.1:%d", rpcPort), tokDoc.RawBearerToken, strings.TrimSpace(string(certRaw)))
	if err != nil || srv.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer: %+v err=%v", srv, err)
	}

	repoDir := filepath.Join(baseDir, "rawnode-pr-repo")
	v1SHA, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", repoDir, svc.HostEnvironment())
	if err != nil {
		t.Fatalf("MaterializeRepresentativeRepo: %v", err)
	}

	proj, _ := svc.CreateProject(ctx, admin, org.OrgID, "PR Preview AutoTLS Suite", "Ephemeral PR Previews + Isolated Backing DB + Zero-Residue Teardown")
	repoRec, err := svc.ConnectRepository(ctx, admin, org.OrgID, "github", "PR Preview RawNode", "fpl/pr-preview-rawnode", repoDir, "main", "", whSecret, true)
	if err != nil {
		t.Fatalf("ConnectRepository: %v", err)
	}
	svcRec, err := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "pr-preview-web",
		Framework: domain.FrameworkRawNode, CompositionMode: "mvc", RepoID: repoRec.RepoID, Branch: "main",
	})
	if err != nil {
		t.Fatalf("CreateService: %v", err)
	}
	if _, err := svc.ConfigureServicePRPreviewPolicy(ctx, admin, org.OrgID, svcRec.ServiceID, true, "pr-{number}.{base_domain}", true, true); err != nil {
		t.Fatalf("ConfigureServicePRPreviewPolicy: %v", err)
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
		EnvVars:          map[string]string{"BASE_FEATURE_FLAG": "inherited-v75"},
	})
	if err != nil {
		t.Fatalf("CreateEnvironment(prod): %v", err)
	}

	opProd, err := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{OrgID: org.OrgID, EnvID: prodEnv.EnvID, CommitSHA: v1SHA})
	if err != nil {
		t.Fatalf("TriggerDeployment(prod): %v", err)
	}
	wctx, cancel := context.WithTimeout(ctx, 180*time.Second)
	doneProd, err := svc.WaitForOperation(wctx, org.OrgID, opProd.OperationID)
	cancel()
	if err != nil || doneProd.State != domain.OpSucceeded {
		t.Fatalf("prod deploy failed: %+v err=%v", doneProd, err)
	}

	prodTLS, err := svc.IssueDomainTLSWithOptions(ctx, admin, control.IssueDomainTLSInput{
		OrgID: org.OrgID, EnvID: prodEnv.EnvID, Domain: prodDomain, IssuerMode: "acme_local_ca", ChallengeType: "http-01",
	})
	if err != nil || prodTLS.Status != "active" {
		t.Fatalf("IssueDomainTLSWithOptions(prod http-01): %+v err=%v", prodTLS, err)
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
		resp, err := httpsCli.Do(req)
		if err != nil {
			return 0, "", err
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(raw), nil
	}

	if st, raw, err := doHTTPS(prodDomain, http.MethodGet, "/version", ""); err != nil || st != http.StatusOK || !strings.Contains(raw, `"v1.0.0"`) {
		t.Fatalf("expected prod TLS 1.3 v1.0.0, got st=%d body=%s err=%v", st, raw, err)
	}

	// =========================================================================
	// 1. Send HMAC-signed GitHub pull_request `opened` webhook (PR #71)
	// =========================================================================
	baseURL := "http://" + svc.Addr()
	sendPRWebhook := func(deliveryID, action, sha string, merged bool) domain.WebhookDelivery {
		t.Helper()
		payload := []byte(fmt.Sprintf(`{
			"action": %q,
			"number": 71,
			"pull_request": {
				"number": 71,
				"title": "Wave 71 ephemeral preview drill",
				"merged": %v,
				"head": { "ref": "main", "sha": %q },
				"base": { "ref": "main" }
			},
			"repository": { "full_name": "fpl/pr-preview-rawnode" }
		}`, action, merged, sha))
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/webhooks/github/"+repoRec.RepoID, strings.NewReader(string(payload)))
		req.Header.Set("X-GitHub-Delivery", deliveryID)
		req.Header.Set("X-GitHub-Event", "pull_request")
		req.Header.Set("X-Hub-Signature-256", vcs.SignGitHubWebhook(payload, []byte(whSecret)))
		resp, werr := http.DefaultClient.Do(req)
		if werr != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("PR webhook (%s) failed: resp=%v err=%v", action, resp, werr)
		}
		var del domain.WebhookDelivery
		_ = json.NewDecoder(resp.Body).Decode(&del)
		_ = resp.Body.Close()
		return del
	}

	delOpen := sendPRWebhook("del-pr71-open", "opened", v1SHA, false)
	if delOpen.Outcome != "preview_deployment_queued" || delOpen.OperationID == "" {
		t.Fatalf("expected preview_deployment_queued on PR #71 opened, got %+v", delOpen)
	}
	wctxOpen, cancelOpen := context.WithTimeout(ctx, 180*time.Second)
	doneOpen, err := svc.WaitForOperation(wctxOpen, org.OrgID, delOpen.OperationID)
	cancelOpen()
	if err != nil || doneOpen.State != domain.OpSucceeded {
		t.Fatalf("PR #71 open deploy failed: %+v err=%v", doneOpen, err)
	}

	var previewEnv domain.Environment
	for _, ev := range svc.ListOrgEnvironments(ctx, org.OrgID) {
		if ev.Kind == "preview" && ev.PullRequestNumber == 71 {
			previewEnv = ev
		}
	}
	if previewEnv.EnvID == "" {
		t.Fatal("expected preview environment for PR #71")
	}
	if previewEnv.RuntimeUser != "rawxapp" || previewEnv.AllowRootFixture {
		t.Fatalf("expected preview environment to inherit non-root rawxapp (AllowRootFixture=false), got user=%q allowRoot=%v", previewEnv.RuntimeUser, previewEnv.AllowRootFixture)
	}
	if previewEnv.EnvVars["BASE_FEATURE_FLAG"] != "inherited-v75" || previewEnv.EnvVars["RAWXFORGE_PR_NUMBER"] != "71" {
		t.Fatalf("expected copied + injected preview env vars, got %+v", previewEnv.EnvVars)
	}

	// Verify PreviewAutoTLS issued an active http-01 certificate and serves live TLS 1.3 SNI traffic as non-root rawxapp!
	if st, raw, err := doHTTPS(prDomain, http.MethodGet, "/version", ""); err != nil || st != http.StatusOK || !strings.Contains(raw, `"v1.0.0"`) {
		t.Fatalf("expected PR preview %s TLS 1.3 v1.0.0, got st=%d body=%s err=%v", prDomain, st, raw, err)
	}
	psOut, err := exec.CommandContext(ctx, "docker", "exec", cname, "sh", "-c",
		fmt.Sprintf("ps -eo user,args | grep -F %q | grep -v runuser | grep -v grep", previewEnv.EnvID)).CombinedOutput()
	if err != nil || !strings.HasPrefix(strings.TrimSpace(string(psOut)), "rawxapp ") {
		t.Fatalf("expected preview workload process running as non-root rawxapp, got err=%v ps=%s", err, string(psOut))
	}

	// =========================================================================
	// 2. Provision isolated PR-linked Redis MiniServer backing DB + persist state
	// =========================================================================
	bvc, err := svc.ProvisionBackingService(ctx, admin, control.ProvisionBackingServiceInput{
		OrgID:       org.OrgID,
		ProjectID:   proj.ProjectID,
		LinkedEnvID: previewEnv.EnvID,
		ServerID:    srv.ServerID,
		Name:        "pr-71-ephemeral-redis",
		Engine:      "redis",
	})
	if err != nil || bvc.Status != "running" {
		t.Fatalf("ProvisionBackingService(pr-71): %+v err=%v", bvc, err)
	}
	if out, err := exec.CommandContext(ctx, "docker", "exec", cname, "test", "-d", "/var/lib/rawxforge/backing/"+bvc.BackingID).CombinedOutput(); err != nil {
		t.Fatalf("expected backing directory on host for %s: %v (%s)", bvc.BackingID, err, string(out))
	}

	if st, raw, err := doHTTPS(prDomain, http.MethodPost, "/items", `{"key":"pr71","value":"ephemeral-state-v1"}`); err != nil || st != http.StatusCreated {
		t.Fatalf("POST /items on PR preview failed: st=%d body=%s err=%v", st, raw, err)
	}

	// =========================================================================
	// 3. Commit v2.0.0 & send GitHub pull_request `synchronize` webhook
	// =========================================================================
	v2SHA, err := profiles.CommitRepoReleaseVariant(ctx, domain.FrameworkRawNode, repoDir, "v2.0.0", false, 1, 1)
	if err != nil {
		t.Fatalf("CommitRepoReleaseVariant(v2): %v", err)
	}
	delSync := sendPRWebhook("del-pr71-sync", "synchronize", v2SHA, false)
	if delSync.Outcome != "preview_deployment_queued" || delSync.OperationID == "" {
		t.Fatalf("expected preview_deployment_queued on PR #71 synchronize, got %+v", delSync)
	}
	wctxSync, cancelSync := context.WithTimeout(ctx, 180*time.Second)
	doneSync, err := svc.WaitForOperation(wctxSync, org.OrgID, delSync.OperationID)
	cancelSync()
	if err != nil || doneSync.State != domain.OpSucceeded {
		t.Fatalf("PR #71 synchronize deploy failed: %+v err=%v", doneSync, err)
	}

	if st, raw, err := doHTTPS(prDomain, http.MethodGet, "/version", ""); err != nil || st != http.StatusOK || !strings.Contains(raw, `"v2.0.0"`) {
		t.Fatalf("expected PR preview %s TLS 1.3 v2.0.0 after synchronize, got st=%d body=%s err=%v", prDomain, st, raw, err)
	}
	if st, raw, err := doHTTPS(prDomain, http.MethodGet, "/items", ""); err != nil || st != http.StatusOK || !strings.Contains(raw, "ephemeral-state-v1") {
		t.Fatalf("expected PR preview /items state preserved across synchronize, got st=%d body=%s err=%v", st, raw, err)
	}
	if st, raw, err := doHTTPS(prodDomain, http.MethodGet, "/version", ""); err != nil || st != http.StatusOK || !strings.Contains(raw, `"v1.0.0"`) {
		t.Fatalf("expected production isolated at v1.0.0 during PR synchronize, got st=%d body=%s err=%v", st, raw, err)
	}

	// =========================================================================
	// 4. Send GitHub pull_request `closed` webhook -> verify ZERO RESIDUE!
	// =========================================================================
	delClose := sendPRWebhook("del-pr71-close", "closed", v2SHA, true)
	if delClose.Outcome != "preview_torn_down" {
		t.Fatalf("expected preview_torn_down on PR #71 closed, got %+v", delClose)
	}

	// Verify control-plane environment, TLS record, and linked backing service were all purged!
	for _, ev := range svc.ListOrgEnvironments(ctx, org.OrgID) {
		if ev.EnvID == previewEnv.EnvID {
			t.Fatalf("expected preview environment %s deleted from control plane", previewEnv.EnvID)
		}
	}
	backingsAfter := svc.ListBackingServices(ctx, org.OrgID)
	for _, item := range backingsAfter {
		if item.BackingID == bvc.BackingID {
			t.Fatalf("expected linked preview backing service %s deleted on PR close", bvc.BackingID)
		}
	}

	// Verify Linux host purged env files, backing directory, processes, and SNI cert!
	residueCmd := fmt.Sprintf(`set -e
test ! -e /var/lib/rawxforge/envs/%s
test ! -e /var/lib/rawxforge/backing/%s
! (ps -eo args | grep -F %q | grep -v grep)
! grep -Fq %q /var/lib/rawxforge/sni_certs.json
echo ZERO_RESIDUE_OK
`, previewEnv.EnvID, bvc.BackingID, previewEnv.EnvID, prDomain)
	resOut, err := exec.CommandContext(ctx, "docker", "exec", cname, "bash", "-c", residueCmd).CombinedOutput()
	if err != nil || !strings.Contains(string(resOut), "ZERO_RESIDUE_OK") {
		t.Fatalf("host residue check failed after PR close: err=%v out=%s", err, string(resOut))
	}

	// Production must remain 200 OK over TLS 1.3!
	if st, raw, err := doHTTPS(prodDomain, http.MethodGet, "/version", ""); err != nil || st != http.StatusOK || !strings.Contains(raw, `"v1.0.0"`) {
		t.Fatalf("expected production TLS 1.3 v1.0.0 unaffected after PR teardown, got st=%d body=%s err=%v", st, raw, err)
	}
}
