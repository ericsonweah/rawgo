package control_test

import (
	"bytes"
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

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/control"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/profiles"
)

func TestAuthorizedHostingerCutoverRunnerOverDisposableSSHD(t *testing.T) {
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("docker not installed; skipping disposable OpenSSH cutover runner E2E")
	}
	if _, err := exec.LookPath("ssh-keygen"); err != nil {
		t.Skip("ssh-keygen not installed; skipping disposable OpenSSH cutover runner E2E")
	}
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("ssh client not installed; skipping disposable OpenSSH cutover runner E2E")
	}
	if err := exec.Command("docker", "image", "inspect", "rf-sshd-vps:local").Run(); err != nil {
		t.Skip("rf-sshd-vps:local image not present; skipping disposable OpenSSH cutover runner E2E")
	}

	ctx := context.Background()
	baseDir := t.TempDir()
	dataDir := filepath.Join(baseDir, "control-data")
	kitDir := filepath.Join(baseDir, "hostinger-pilot-kit")

	appRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve appRoot: %v", err)
	}
	rawgoRoot, err := filepath.Abs(filepath.Join(appRoot, "..", ".."))
	if err != nil {
		t.Fatalf("resolve rawgoRoot: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-sshd-cutover-cli")
	buildCmd := exec.CommandContext(ctx, "go", "build", "-o", cliBin, "./cmd/rawxforge")
	buildCmd.Dir = appRoot
	if out, berr := buildCmd.CombinedOutput(); berr != nil {
		t.Fatalf("go build rawxforge CLI: %v\n%s", berr, string(out))
	}

	// 1. Materialize unpublished Hostinger pilot kit sharing dataDir (matching builder Ed25519 keypair).
	kitCmd := exec.CommandContext(ctx, cliBin,
		"pilot-kit",
		"--app-root", appRoot,
		"--data-dir", dataDir,
		"--out", kitDir,
		"--server-id", "srv_hostinger_sshd_01",
		"--name", "hostinger-sshd-01",
		"--arch", "amd64",
		"--pilot-domain", "pilot.firstprinciplelab.internal",
		"--rpc-port", "9443",
		"--http-port", "80",
		"--https-port", "443",
	)
	if out, kerr := kitCmd.CombinedOutput(); kerr != nil {
		t.Fatalf("rawxforge pilot-kit failed: %v\n%s", kerr, string(out))
	}

	runnerPath := filepath.Join(kitDir, "run-authorized-hostinger-cutover.sh")

	// 2. Verify fail-closed safety gate when HOSTINGER_VPS_SSH is unset (exit code 2, zero side effects).
	blockedCmd := exec.CommandContext(ctx, "bash", runnerPath)
	blockedCmd.Env = []string{"PATH=/usr/local/bin:/usr/bin:/bin"}
	blockedOut, blockedErr := blockedCmd.CombinedOutput()
	var exitErr *exec.ExitError
	if !errors.As(blockedErr, &exitErr) || exitErr.ExitCode() != 2 || !strings.Contains(string(blockedOut), "BLOCKED: Set HOSTINGER_VPS_SSH") {
		t.Fatalf("expected fail-closed exit code 2 without HOSTINGER_VPS_SSH, err=%v out=%s", blockedErr, string(blockedOut))
	}
	if _, statErr := os.Stat(filepath.Join(kitDir, "pinned-agent-cert.pem")); !os.IsNotExist(statErr) {
		t.Fatalf("expected pinned-agent-cert.pem not created when blocked, got err=%v", statErr)
	}

	// 3. Boot disposable Linux container running real OpenSSH (sshd) with RAM tmpfs mounts.
	sshDir := filepath.Join(baseDir, "ephemeral-ssh")
	if err := os.MkdirAll(sshDir, 0o700); err != nil {
		t.Fatalf("MkdirAll(sshDir): %v", err)
	}
	keyPath := filepath.Join(sshDir, "id_ed25519")
	if out, err := exec.Command("ssh-keygen", "-t", "ed25519", "-N", "", "-f", keyPath, "-q").CombinedOutput(); err != nil {
		t.Fatalf("ssh-keygen: %v (%s)", err, string(out))
	}
	pubKeyBytes, err := os.ReadFile(keyPath + ".pub")
	if err != nil {
		t.Fatalf("ReadFile(pubKey): %v", err)
	}
	knownHostsPath := filepath.Join(sshDir, "known_hosts")

	cname := fmt.Sprintf("rf-sshd-cutover-%d", time.Now().UnixNano()%100000)
	sshPort := reserveFreeLocalTCPPort(t)
	rpcPort := reserveFreeLocalTCPPort(t)
	httpPort := reserveFreeLocalTCPPort(t)
	httpsPort := reserveFreeLocalTCPPort(t)

	runArgs := []string{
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
	}
	if out, err := exec.Command("docker", runArgs...).CombinedOutput(); err != nil {
		t.Fatalf("docker run %s: %v (%s)", cname, err, string(out))
	}
	t.Cleanup(func() {
		_ = exec.Command("docker", "rm", "-f", cname).Run()
	})

	installKeyScript := fmt.Sprintf(
		"mkdir -p /root/.ssh && chmod 700 /root/.ssh && printf '%%s\\n' %q >/root/.ssh/authorized_keys && chmod 600 /root/.ssh/authorized_keys",
		strings.TrimSpace(string(pubKeyBytes)),
	)
	if out, err := exec.CommandContext(ctx, "docker", "exec", cname, "sh", "-c", installKeyScript).CombinedOutput(); err != nil {
		t.Fatalf("install authorized_keys in %s: %v (%s)", cname, err, string(out))
	}

	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", sshPort), 300*time.Millisecond); err == nil {
			_ = c.Close()
			break
		}
		time.Sleep(100 * time.Millisecond)
	}

	// 4. Execute run-authorized-hostinger-cutover.sh over REAL OpenSSH against 127.0.0.1:<sshPort>.
	t0Cutover := time.Now()
	cutoverCmd := exec.CommandContext(ctx, "bash", runnerPath)
	cutoverCmd.Env = append(os.Environ(),
		"HOSTINGER_VPS_SSH=root@127.0.0.1",
		fmt.Sprintf("HOSTINGER_SSH_PORT=%d", sshPort),
		"HOSTINGER_SSH_KEY="+keyPath,
		"HOSTINGER_KNOWN_HOSTS="+knownHostsPath,
		"RAWXFORGE_AGENT_DST=/var/lib/rawxforge/bin/rawxforge-agent",
	)
	cutoverOut, err := cutoverCmd.CombinedOutput()
	if err != nil {
		agentLog, _ := exec.CommandContext(ctx, "docker", "exec", cname, "cat", "/var/log/rawxforge-agent.log").CombinedOutput()
		t.Fatalf("run-authorized-hostinger-cutover.sh over real OpenSSH failed: %v\nout=%s\nagentLog=%s", err, string(cutoverOut), string(agentLog))
	}
	cutoverSSHMS := time.Since(t0Cutover).Milliseconds()

	pinnedCertPath := filepath.Join(kitDir, "pinned-agent-cert.pem")
	pinnedStat, err := os.Stat(pinnedCertPath)
	if err != nil || pinnedStat.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 pinned-agent-cert.pem, stat=%v err=%v", pinnedStat, err)
	}
	pinnedCertBytes, err := os.ReadFile(pinnedCertPath)
	if err != nil || !strings.Contains(string(pinnedCertBytes), "BEGIN CERTIFICATE") {
		t.Fatalf("invalid pinned-agent-cert.pem: err=%v body=%s", err, string(pinnedCertBytes))
	}

	secretRaw, err := os.ReadFile(filepath.Join(kitDir, "operator-enrollment-secret.json"))
	if err != nil {
		t.Fatalf("read operator-enrollment-secret.json: %v", err)
	}
	var opSecret struct {
		ServerID       string `json:"server_id"`
		RawBearerToken string `json:"raw_bearer_token"`
	}
	if err := json.Unmarshal(secretRaw, &opSecret); err != nil {
		t.Fatalf("unmarshal operator-enrollment-secret.json: %v", err)
	}

	// 5. Boot control.Service over dataDir, enroll via pinned-agent-cert.pem + operator-enrollment-secret.json,
	// and deploy BOTH real NexosJs (nexosjs/v1) and RawNode Official Docs (rawnode/v1) concurrently under non-root rawxapp!
	svc, err := control.New(control.Options{
		AppRoot:            appRoot,
		RawGoRoot:          rawgoRoot,
		DataDir:            dataDir,
		HTTPAddr:           "127.0.0.1:0",
		BootstrapToken:     "rfboot_sshd_cutover_0123456789abcdef",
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
		"rfboot_sshd_cutover_0123456789abcdef",
		"sshd-cutover@firstprinciplelab.test",
		"SSHD Cutover Operator",
		"FirstPrinciple#2026!",
		"Bootstrap Org",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}
	org, err := svc.CreateOrganization(ctx, admin, "First Principle Lab SSHD Staging", "sshd-cutover@firstprinciplelab.test", "scale")
	if err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}

	srv, err := svc.EnrollBYOSServer(
		ctx, admin, org.OrgID,
		"hostinger-sshd-01", "eu-central",
		fmt.Sprintf("127.0.0.1:%d", rpcPort),
		opSecret.RawBearerToken,
		string(pinnedCertBytes),
	)
	if err != nil {
		t.Fatalf("EnrollBYOSServer(hostinger-sshd-01): %v", err)
	}
	if srv.State != domain.ServerOnline || srv.OSName != "linux" || srv.Arch != "amd64" {
		t.Fatalf("expected online linux/amd64 server after OpenSSH cutover, got %+v", srv)
	}

	hostEnv := svc.HostEnvironment()
	var nexosSourceRoot, rawnodeSourceRoot string
	for _, fq := range hostEnv.Frameworks {
		if fq.Framework == domain.FrameworkNexosJS {
			nexosSourceRoot = fq.SourceRoot
		}
		if fq.Framework == domain.FrameworkRawNode {
			rawnodeSourceRoot = fq.SourceRoot
		}
	}
	if nexosSourceRoot == "" || rawnodeSourceRoot == "" {
		t.Fatalf("expected local upstream NexosJs and RawNode checkouts discovered, got nexos=%q rawnode=%q", nexosSourceRoot, rawnodeSourceRoot)
	}

	gitCommitAll := func(repoDir, msg string) string {
		t.Helper()
		for _, args := range [][]string{{"add", "-A"}, {"commit", "-m", msg}} {
			cmd := exec.CommandContext(ctx, "git", args...)
			cmd.Dir = repoDir
			cmd.Env = []string{
				"PATH=/usr/local/bin:/usr/bin:/bin",
				"HOME=" + repoDir,
				"GIT_AUTHOR_NAME=First Principle Pilot",
				"GIT_AUTHOR_EMAIL=pilot@firstprinciplelab.test",
				"GIT_COMMITTER_NAME=First Principle Pilot",
				"GIT_COMMITTER_EMAIL=pilot@firstprinciplelab.test",
			}
			if out, cerr := cmd.CombinedOutput(); cerr != nil {
				t.Fatalf("git %v in %s: %v (%s)", args, repoDir, cerr, string(out))
			}
		}
		revCmd := exec.CommandContext(ctx, "git", "rev-parse", "HEAD")
		revCmd.Dir = repoDir
		out, cerr := revCmd.Output()
		if cerr != nil {
			t.Fatalf("git rev-parse HEAD: %v", cerr)
		}
		return strings.TrimSpace(string(out))
	}

	// Materialize real NexosJs R1 Islands + Reference Dashboard repo
	nexosRepoDir := filepath.Join(baseDir, "nexos-sshd-repo")
	if _, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkNexosJS, "enterprise", nexosRepoDir, hostEnv); err != nil {
		t.Fatalf("MaterializeRepresentativeRepo(nexosjs): %v", err)
	}
	r1RoutesDir := filepath.Join(nexosSourceRoot, "examples", "r1", "app", "routes")
	for _, fn := range []string{"page.js", "layout.js", "head.js", "counter.client.js", "main.css"} {
		raw, rerr := os.ReadFile(filepath.Join(r1RoutesDir, fn))
		if rerr != nil {
			t.Fatalf("read upstream NexosJs R1 %s: %v", fn, rerr)
		}
		if werr := os.WriteFile(filepath.Join(nexosRepoDir, "app", "routes", fn), raw, 0o640); werr != nil {
			t.Fatalf("write NexosJs R1 %s: %v", fn, werr)
		}
	}
	nexosSHA := gitCommitAll(nexosRepoDir, "Overlay real upstream NexosJs R1 islands")

	// Materialize real RawNode Official Documentation slice repo
	officialDocsRoot := filepath.Join(filepath.Dir(rawnodeSourceRoot), "official-documentation", "official-documentation")
	primaryMD, err := os.ReadFile(filepath.Join(officialDocsRoot, "primary.md"))
	if err != nil {
		t.Fatalf("read upstream RawNode primary.md: %v", err)
	}
	menusMD, err := os.ReadFile(filepath.Join(officialDocsRoot, "menus.md"))
	if err != nil {
		t.Fatalf("read upstream RawNode menus.md: %v", err)
	}
	rawnodeRepoDir := filepath.Join(baseDir, "rawnode-sshd-docs-repo")
	if _, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", rawnodeRepoDir, hostEnv); err != nil {
		t.Fatalf("MaterializeRepresentativeRepo(rawnode mvc): %v", err)
	}
	_ = os.MkdirAll(filepath.Join(rawnodeRepoDir, "docs"), 0o750)
	_ = os.WriteFile(filepath.Join(rawnodeRepoDir, "docs", "primary.md"), primaryMD, 0o640)
	_ = os.WriteFile(filepath.Join(rawnodeRepoDir, "docs", "menus.md"), menusMD, 0o640)
	_ = os.WriteFile(filepath.Join(rawnodeRepoDir, "public", "docs.css"), []byte(":root { --rn-emerald: #047857; }\n"), 0o640)
	srvMJSBytes, err := os.ReadFile(filepath.Join(rawnodeRepoDir, "server.mjs"))
	if err != nil {
		t.Fatalf("read rawnode server.mjs: %v", err)
	}
	docsRoutesSnippet := `
app.get('/public/docs.css', (_req, res) => {
  const css = fs.readFileSync(path.join(root, 'public/docs.css'), 'utf8');
  return res.status(200).type('text/css; charset=utf-8').send(css);
});
app.get('/docs/1.x/view', (_req, res) => {
  const pmd = fs.readFileSync(path.join(root, 'docs/primary.md'), 'utf8');
  const mmd = fs.readFileSync(path.join(root, 'docs/menus.md'), 'utf8');
  const escaped = (pmd + '\n' + mmd).replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;');
  return res.status(200).type('text/html; charset=utf-8').send(
    '<!doctype html><html lang="en"><head><meta charset="utf-8"><title>RawNode Official Documentation</title><link rel="stylesheet" href="/public/docs.css"></head>' +
    '<body data-framework="rawnode" data-mvc="' + mvcLoaded + '" data-release="' + meta.release + '"><h1>RawNode Official Documentation (' + meta.release + ')</h1><pre>' + escaped + '</pre></body></html>'
  );
});
`
	patchedSrvMJS := strings.Replace(string(srvMJSBytes), "const nodeHandler = rawnodeHttpMod.createNodeHandler(app);", docsRoutesSnippet+"\nconst nodeHandler = rawnodeHttpMod.createNodeHandler(app);", 1)
	_ = os.WriteFile(filepath.Join(rawnodeRepoDir, "server.mjs"), []byte(patchedSrvMJS), 0o640)
	rawnodeSHA := gitCommitAll(rawnodeRepoDir, "Embed real upstream RawNode official-documentation slice")

	proj, err := svc.CreateProject(ctx, admin, org.OrgID, "Hostinger SSHD Dual Staging Pilot", "Concurrent NexosJs + RawNode Official Docs under non-root rawxapp")
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	nexosRepoRec, err := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", "NexosJs Staging", "fpl/nexosjs-sshd", nexosRepoDir, "main", "", "", false)
	if err != nil {
		t.Fatalf("ConnectRepository(nexos): %v", err)
	}
	rnRepoRec, err := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", "RawNode Docs Staging", "fpl/rawnode-sshd", rawnodeRepoDir, "main", "", "", false)
	if err != nil {
		t.Fatalf("ConnectRepository(rawnode): %v", err)
	}

	nexosSvc, err := svc.CreateService(ctx, admin, domain.Service{
		OrgID:           org.OrgID,
		ProjectID:       proj.ProjectID,
		Name:            "nexosjs-staging-web",
		Framework:       domain.FrameworkNexosJS,
		CompositionMode: "enterprise",
		RepoID:          nexosRepoRec.RepoID,
		Branch:          "main",
	})
	if err != nil {
		t.Fatalf("CreateService(nexos): %v", err)
	}
	rnSvc, err := svc.CreateService(ctx, admin, domain.Service{
		OrgID:           org.OrgID,
		ProjectID:       proj.ProjectID,
		Name:            "rawnode-docs-staging-web",
		Framework:       domain.FrameworkRawNode,
		CompositionMode: "mvc",
		RepoID:          rnRepoRec.RepoID,
		Branch:          "main",
	})
	if err != nil {
		t.Fatalf("CreateService(rawnode): %v", err)
	}

	const (
		nexosDomain   = "nexos.staging.pilot.firstprinciplelab.internal"
		rawnodeDomain = "docs.staging.pilot.firstprinciplelab.internal"
	)
	nexosEnv, err := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID:            org.OrgID,
		ProjectID:        proj.ProjectID,
		ServiceID:        nexosSvc.ServiceID,
		ServerID:         srv.ServerID,
		Name:             "NexosJs Staging",
		Kind:             "staging",
		Domain:           nexosDomain,
		AllowRootFixture: false,
		RuntimeUser:      "rawxapp",
	})
	if err != nil {
		t.Fatalf("CreateEnvironment(nexos): %v", err)
	}
	rnEnv, err := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID:            org.OrgID,
		ProjectID:        proj.ProjectID,
		ServiceID:        rnSvc.ServiceID,
		ServerID:         srv.ServerID,
		Name:             "RawNode Docs Staging",
		Kind:             "staging",
		Domain:           rawnodeDomain,
		AllowRootFixture: false,
		RuntimeUser:      "rawxapp",
	})
	if err != nil {
		t.Fatalf("CreateEnvironment(rawnode): %v", err)
	}

	waitOp := func(opID string, timeout time.Duration) domain.Operation {
		t.Helper()
		wctx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		done, werr := svc.WaitForOperation(wctx, org.OrgID, opID)
		if werr != nil {
			t.Fatalf("WaitForOperation(%s): %v", opID, werr)
		}
		return done
	}

	t0Nexos := time.Now()
	opNexos, err := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{
		OrgID:          org.OrgID,
		EnvID:          nexosEnv.EnvID,
		CommitSHA:      nexosSHA,
		IdempotencyKey: "sshd-cutover-nexos-v1",
	})
	if err != nil {
		t.Fatalf("TriggerDeployment(nexos): %v", err)
	}
	if done := waitOp(opNexos.OperationID, 90*time.Second); done.State != domain.OpSucceeded {
		t.Fatalf("NexosJs deploy failed: state=%s code=%s msg=%s", done.State, done.ErrorCode, done.ErrorMessage)
	}
	nexosDeployMS := time.Since(t0Nexos).Milliseconds()

	t0RN := time.Now()
	opRN, err := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{
		OrgID:          org.OrgID,
		EnvID:          rnEnv.EnvID,
		CommitSHA:      rawnodeSHA,
		IdempotencyKey: "sshd-cutover-rawnode-v1",
	})
	if err != nil {
		t.Fatalf("TriggerDeployment(rawnode): %v", err)
	}
	if done := waitOp(opRN.OperationID, 90*time.Second); done.State != domain.OpSucceeded {
		t.Fatalf("RawNode Docs deploy failed: state=%s code=%s msg=%s", done.State, done.ErrorCode, done.ErrorMessage)
	}
	rawnodeDeployMS := time.Since(t0RN).Milliseconds()

	// Issue local RFC 8555 ACME TLS 1.3 certificates for BOTH staging domains!
	autoRenew := true
	for _, item := range []struct {
		envID  string
		domain string
	}{
		{nexosEnv.EnvID, nexosDomain},
		{rnEnv.EnvID, rawnodeDomain},
	} {
		tlsRec, terr := svc.IssueDomainTLSWithOptions(ctx, admin, control.IssueDomainTLSInput{
			OrgID:         org.OrgID,
			EnvID:         item.envID,
			Domain:        item.domain,
			IssuerMode:    "acme_local_ca",
			ChallengeType: "dns-01",
			ContactEmail:  "sshd-cutover@firstprinciplelab.test",
			AutoRenew:     &autoRenew,
		})
		if terr != nil || tlsRec.Status != "active" {
			t.Fatalf("IssueDomainTLSWithOptions(%s): rec=%+v err=%v", item.domain, tlsRec, terr)
		}
	}

	httpCli := &http.Client{Timeout: 8 * time.Second}
	assertHTTP := func(hostHeader, path, wantSub string) string {
		t.Helper()
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d%s", httpPort, path), nil)
		req.Host = hostHeader
		resp, herr := httpCli.Do(req)
		if herr != nil {
			t.Fatalf("HTTP GET %s%s: %v", hostHeader, path, herr)
		}
		raw, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), wantSub) {
			t.Fatalf("HTTP GET %s%s status=%d body=%s", hostHeader, path, resp.StatusCode, string(raw))
		}
		return string(raw)
	}
	assertHTTPS := func(sniDomain, path, wantSub string) {
		t.Helper()
		httpsCli := &http.Client{
			Timeout: 8 * time.Second,
			Transport: &http.Transport{
				TLSClientConfig: &tls.Config{
					MinVersion:         tls.VersionTLS13,
					ServerName:         sniDomain,
					InsecureSkipVerify: true,
				},
			},
		}
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("https://127.0.0.1:%d%s", httpsPort, path), nil)
		req.Host = sniDomain
		resp, herr := httpsCli.Do(req)
		if herr != nil {
			t.Fatalf("HTTPS GET %s%s: %v", sniDomain, path, herr)
		}
		raw, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), wantSub) {
			t.Fatalf("HTTPS GET %s%s status=%d body=%s", sniDomain, path, resp.StatusCode, string(raw))
		}
	}

	// Verify concurrent HTTP (80) and ACME TLS 1.3 SNI (443) serving for both NexosJs and RawNode Official Docs!
	_ = assertHTTP(nexosDomain, "/", "<h1>R1 home</h1>")
	_ = assertHTTP(rawnodeDomain, "/docs/1.x/view", "RawNode Official Documentation")
	assertHTTPS(nexosDomain, "/", "<h1>R1 home</h1>")
	assertHTTPS(rawnodeDomain, "/docs/1.x/view", "RawNode Official Documentation")

	// Verify persistent write under non-root rawxapp and verify non-root UID > 0 in process table!
	postReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, fmt.Sprintf("http://127.0.0.1:%d/items", httpPort),
		bytes.NewBufferString(`{"key":"sshd-cutover","value":"Dual NexosJs + RawNode Live Over OpenSSH"}`))
	postReq.Host = nexosDomain
	postReq.Header.Set("Content-Type", "application/json")
	postResp, err := httpCli.Do(postReq)
	if err != nil || postResp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /items to NexosJs: resp=%v err=%v", postResp, err)
	}
	_ = postResp.Body.Close()
	assertHTTPS(nexosDomain, "/items", "Dual NexosJs + RawNode Live Over OpenSSH")

	psOut, err := exec.CommandContext(ctx, "docker", "exec", cname, "ps", "-eo", "uid,user,comm,args").CombinedOutput()
	if err != nil {
		t.Fatalf("docker exec ps: %v (%s)", err, string(psOut))
	}
	rawxappProcs := 0
	for _, ln := range strings.Split(string(psOut), "\n") {
		fields := strings.Fields(ln)
		if len(fields) >= 4 && fields[2] != "runuser" && (fields[3] == "/usr/local/bin/node" || fields[3] == "node") {
			if fields[0] == "0" || fields[1] != "rawxapp" {
				t.Fatalf("expected every supervised node process to run as non-root rawxapp (uid > 0), got line: %s", ln)
			}
			rawxappProcs++
		}
	}
	if rawxappProcs < 2 {
		t.Fatalf("expected >=2 concurrent non-root rawxapp node processes (NexosJs + RawNode), got %d:\n%s", rawxappProcs, string(psOut))
	}

	t.Logf("SSHD_CUTOVER_RUNNER_PASS: cutover_ssh_ms=%d nexos_deploy_ms=%d rawnode_deploy_ms=%d rawxapp_procs=%d server_id=%s",
		cutoverSSHMS, nexosDeployMS, rawnodeDeployMS, rawxappProcs, srv.ServerID)
}
