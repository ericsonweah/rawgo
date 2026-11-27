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
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/control"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/profiles"
)

// TestDisposableSSHDRemainingFourFrameworkRawPyRawPHPRawRustRawCPP completes full 8-of-8
// First Principle Lab framework profile execution on disposable linux/amd64 containers
// (pairing with Wave 66's NexosJs + RawNode + RawGo + RawPress suite) by qualifying
// RawPy (rawpy/v1), RawPHP (rawphp/v1), RawRust (rawrust/v1 ELF64), and RawCPP (rawcpp/v1 C++20 ELF64)
// concurrently as non-root `rawxapp` behind RFC 8555 ACME TLS 1.3 SNI.
func TestDisposableSSHDRemainingFourFrameworkRawPyRawPHPRawRustRawCPP(t *testing.T) {
	for _, bin := range []string{"docker", "ssh-keygen", "ssh"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s not installed; skipping remaining 4-framework polyglot E2E", bin)
		}
	}
	for _, img := range []string{"rf-sshd-vps:local", "rawpress-forge-linux-target:local", "rf-cross-arm64:local"} {
		if err := exec.Command("docker", "image", "inspect", img).Run(); err != nil {
			t.Skipf("%s image not present; skipping remaining 4-framework polyglot E2E", img)
		}
	}

	ctx := context.Background()
	baseDir := t.TempDir()
	dataDir := filepath.Join(baseDir, "control-data")
	kitSSHD := filepath.Join(baseDir, "polyglot8-sshd-kit")
	kitPHP := filepath.Join(baseDir, "polyglot8-php-kit")

	appRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve appRoot: %v", err)
	}
	rawgoRoot, err := filepath.Abs(filepath.Join(appRoot, "..", ".."))
	if err != nil {
		t.Fatalf("resolve rawgoRoot: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-polyglot8-cli")
	buildCmd := exec.CommandContext(ctx, "go", "build", "-o", cliBin, "./cmd/rawxforge")
	buildCmd.Dir = appRoot
	if out, berr := buildCmd.CombinedOutput(); berr != nil {
		t.Fatalf("go build rawxforge CLI: %v\n%s", berr, string(out))
	}

	for _, k := range []struct {
		dir  string
		id   string
		name string
	}{
		{kitSSHD, "srv_sshd_polyglot8_sys_01", "sshd-polyglot8-sys-01"},
		{kitPHP, "srv_linux_polyglot8_php_02", "linux-polyglot8-php-02"},
	} {
		if out, err := exec.CommandContext(ctx, cliBin,
			"pilot-kit",
			"--app-root", appRoot,
			"--data-dir", dataDir,
			"--out", k.dir,
			"--server-id", k.id,
			"--name", k.name,
			"--arch", "amd64",
			"--pilot-domain", "polyglot8.pilot.firstprinciplelab.internal",
			"--rpc-port", "9443",
			"--http-port", "80",
			"--https-port", "443",
		).CombinedOutput(); err != nil {
			t.Fatalf("pilot-kit(%s) failed: %v\n%s", k.name, err, string(out))
		}
		pfOut, err := exec.CommandContext(ctx, cliBin, "pilot-preflight", "--kit", k.dir).CombinedOutput()
		if err != nil || !strings.Contains(string(pfOut), `"ok": true`) {
			t.Fatalf("pilot-preflight(%s) failed: err=%v out=%s", k.name, err, string(pfOut))
		}
	}

	// 1. Host 1 (`rf-sshd-vps:local`): Real OpenSSH cutover for RawPy + RawRust (ELF64) + RawCPP (C++20 ELF64)
	sshDir := filepath.Join(baseDir, "ephemeral-ssh")
	_ = os.MkdirAll(sshDir, 0o700)
	keyPath := filepath.Join(sshDir, "id_ed25519")
	if out, err := exec.Command("ssh-keygen", "-t", "ed25519", "-N", "", "-f", keyPath, "-q").CombinedOutput(); err != nil {
		t.Fatalf("ssh-keygen: %v (%s)", err, string(out))
	}
	pubKeyBytes, _ := os.ReadFile(keyPath + ".pub")
	knownHostsPath := filepath.Join(sshDir, "known_hosts")

	cnameSSHD := fmt.Sprintf("rf-sshd-poly8-%d", time.Now().UnixNano()%100000)
	sshPort := reserveFreeLocalTCPPort(t)
	rpcPort1 := reserveFreeLocalTCPPort(t)
	httpPort1 := reserveFreeLocalTCPPort(t)
	httpsPort1 := reserveFreeLocalTCPPort(t)

	if out, err := exec.Command("docker",
		"run", "-d", "--name", cnameSSHD,
		"--tmpfs", "/var/lib/rawxforge:rw,exec,size=512m",
		"--tmpfs", "/etc/rawxforge:rw,size=8m",
		"--tmpfs", "/tmp:rw,exec,size=256m",
		"--tmpfs", "/var/log:rw,size=64m",
		"--tmpfs", "/home:rw,exec,size=64m",
		"--tmpfs", "/root:rw,exec,mode=0700,size=128m",
		"--tmpfs", "/run/sshd:rw,mode=0755,size=8m",
		"-p", fmt.Sprintf("127.0.0.1:%d:22", sshPort),
		"-p", fmt.Sprintf("127.0.0.1:%d:9443", rpcPort1),
		"-p", fmt.Sprintf("127.0.0.1:%d:80", httpPort1),
		"-p", fmt.Sprintf("127.0.0.1:%d:443", httpsPort1),
		"rf-sshd-vps:local",
		"/usr/sbin/sshd", "-D", "-e",
		"-o", "PermitRootLogin=prohibit-password",
		"-o", "PubkeyAuthentication=yes",
		"-o", "PasswordAuthentication=no",
	).CombinedOutput(); err != nil {
		t.Fatalf("docker run %s: %v (%s)", cnameSSHD, err, string(out))
	}
	t.Cleanup(func() { _ = exec.Command("docker", "rm", "-f", cnameSSHD).Run() })

	installKeyScript := fmt.Sprintf(
		"mkdir -p /root/.ssh && chmod 700 /root/.ssh && printf '%%s\\n' %q >/root/.ssh/authorized_keys && chmod 600 /root/.ssh/authorized_keys",
		strings.TrimSpace(string(pubKeyBytes)),
	)
	if out, err := exec.CommandContext(ctx, "docker", "exec", cnameSSHD, "sh", "-c", installKeyScript).CombinedOutput(); err != nil {
		t.Fatalf("install authorized_keys: %v (%s)", err, string(out))
	}
	dl := time.Now().Add(10 * time.Second)
	for time.Now().Before(dl) {
		if c, derr := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", sshPort), 300*time.Millisecond); derr == nil {
			_ = c.Close()
			break
		}
		time.Sleep(100 * time.Millisecond)
	}

	cutoverCmd := exec.CommandContext(ctx, "bash", filepath.Join(kitSSHD, "run-authorized-hostinger-cutover.sh"))
	cutoverCmd.Env = append(os.Environ(),
		"HOSTINGER_VPS_SSH=root@127.0.0.1",
		fmt.Sprintf("HOSTINGER_SSH_PORT=%d", sshPort),
		"HOSTINGER_SSH_KEY="+keyPath,
		"HOSTINGER_KNOWN_HOSTS="+knownHostsPath,
		"RAWXFORGE_AGENT_DST=/var/lib/rawxforge/bin/rawxforge-agent",
	)
	if out, err := cutoverCmd.CombinedOutput(); err != nil {
		t.Fatalf("run-authorized-hostinger-cutover.sh failed: %v\n%s", err, string(out))
	}

	// 2. Host 2 (`rawpress-forge-linux-target:local`): PHP 8.4 host for RawPHP (`RawPHP\Mvc\Application` + `HttpServer`)
	cnamePHP := fmt.Sprintf("rf-php-poly8-%d", time.Now().UnixNano()%100000)
	rpcPort2 := reserveFreeLocalTCPPort(t)
	httpPort2 := reserveFreeLocalTCPPort(t)
	httpsPort2 := reserveFreeLocalTCPPort(t)

	if out, err := exec.Command("docker",
		"run", "-d", "--name", cnamePHP,
		"--tmpfs", "/var/lib/rawxforge:rw,exec,size=512m",
		"--tmpfs", "/etc/rawxforge:rw,size=8m",
		"--tmpfs", "/tmp:rw,exec,size=256m",
		"--tmpfs", "/var/log:rw,size=64m",
		"--tmpfs", "/home:rw,exec,size=64m",
		"-p", fmt.Sprintf("127.0.0.1:%d:9443", rpcPort2),
		"-p", fmt.Sprintf("127.0.0.1:%d:80", httpPort2),
		"-p", fmt.Sprintf("127.0.0.1:%d:443", httpsPort2),
		"rawpress-forge-linux-target:local",
		"sleep", "3600",
	).CombinedOutput(); err != nil {
		t.Fatalf("docker run %s: %v (%s)", cnamePHP, err, string(out))
	}
	t.Cleanup(func() { _ = exec.Command("docker", "rm", "-f", cnamePHP).Run() })

	tarStream := exec.CommandContext(ctx, "tar", "-czf", "-", "-C", kitPHP, "rawxforge-agent-linux-amd64", "bootstrap.sh")
	tarBytes, err := tarStream.Output()
	if err != nil {
		t.Fatalf("tar kitPHP: %v", err)
	}
	bootPHP := exec.CommandContext(ctx, "docker", "exec", "-i", cnamePHP, "sh", "-c",
		"set -eu; id -u rawxapp >/dev/null 2>&1 || useradd -m -s /bin/sh rawxapp; mkdir -p /tmp/kit && tar -xzf - -C /tmp/kit && chmod 0755 /tmp/kit/rawxforge-agent-linux-amd64 /tmp/kit/bootstrap.sh && (cd /tmp/kit && RAWXFORGE_AGENT_DST=/var/lib/rawxforge/bin/rawxforge-agent bash ./bootstrap.sh >/dev/null) && cat /var/lib/rawxforge/agent_cert.pem")
	bootPHP.Stdin = bytes.NewReader(tarBytes)
	pinnedCertPHP, err := bootPHP.CombinedOutput()
	if err != nil {
		t.Fatalf("bootstrap Host 2 (RawPHP): %v\n%s", err, string(pinnedCertPHP))
	}

	readToken := func(dir string) string {
		raw, _ := os.ReadFile(filepath.Join(dir, "operator-enrollment-secret.json"))
		var s struct {
			RawBearerToken string `json:"raw_bearer_token"`
		}
		_ = json.Unmarshal(raw, &s)
		return s.RawBearerToken
	}
	pinnedCertSSHD, _ := os.ReadFile(filepath.Join(kitSSHD, "pinned-agent-cert.pem"))

	svc, err := control.New(control.Options{
		AppRoot:            appRoot,
		RawGoRoot:          rawgoRoot,
		DataDir:            dataDir,
		HTTPAddr:           "127.0.0.1:0",
		BootstrapToken:     "rfboot_polyglot8_sshd_0123456789abcdef",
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
		"rfboot_polyglot8_sshd_0123456789abcdef",
		"polyglot8-ops@firstprinciplelab.test",
		"Polyglot 8-of-8 Operator",
		"FirstPrinciple#2026!",
		"Bootstrap Org",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}
	org, err := svc.CreateOrganization(ctx, admin, "First Principle Lab Complete 8-Framework Qualification", "polyglot8-ops@firstprinciplelab.test", "scale")
	if err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}

	hostEnv := svc.HostEnvironment()
	for _, fw := range []string{domain.FrameworkRawPy, domain.FrameworkRawPHP, domain.FrameworkRawRust, domain.FrameworkRawCPP} {
		qualified := false
		for _, q := range hostEnv.Frameworks {
			if strings.EqualFold(q.Framework, fw) && q.QualifiedToExecute {
				qualified = true
				break
			}
		}
		if !qualified {
			t.Skipf("framework %s not qualified on builder host; skipping", fw)
		}
	}

	srvSSHD, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "sshd-polyglot8-sys-01", "us-east", fmt.Sprintf("127.0.0.1:%d", rpcPort1), readToken(kitSSHD), string(pinnedCertSSHD))
	if err != nil || srvSSHD.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer(srvSSHD): srv=%+v err=%v", srvSSHD, err)
	}
	srvPHP, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "linux-polyglot8-php-02", "eu-central", fmt.Sprintf("127.0.0.1:%d", rpcPort2), readToken(kitPHP), string(pinnedCertPHP))
	if err != nil || srvPHP.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer(srvPHP): srv=%+v err=%v", srvPHP, err)
	}

	proj, _ := svc.CreateProject(ctx, admin, org.OrgID, "Remaining 4-Framework Qualification", "RawPy + RawPHP + RawRust + RawCPP")

	type polyglotSpec struct {
		label     string
		fw        string
		mode      string
		domain    string
		serverID  string
		httpPort  int
		httpsPort int
		persistV  string
	}
	specs := []polyglotSpec{
		{label: "rawpy", fw: domain.FrameworkRawPy, mode: "mvc", domain: "rawpy.polyglot8.pilot.internal", serverID: srvSSHD.ServerID, httpPort: httpPort1, httpsPort: httpsPort1, persistV: "RawPy Asyncio SQLite Linux Record"},
		{label: "rawphp", fw: domain.FrameworkRawPHP, mode: "http-server-daemon", domain: "rawphp.polyglot8.pilot.internal", serverID: srvPHP.ServerID, httpPort: httpPort2, httpsPort: httpsPort2, persistV: "RawPHP Strict Validator Daemon Linux Record"},
		{label: "rawrust", fw: domain.FrameworkRawRust, mode: "mvc", domain: "rawrust.polyglot8.pilot.internal", serverID: srvSSHD.ServerID, httpPort: httpPort1, httpsPort: httpsPort1, persistV: "RawRust Compiled x86_64 ELF64 Linux Record"},
		{label: "rawcpp", fw: domain.FrameworkRawCPP, mode: "mvc", domain: "rawcpp.polyglot8.pilot.internal", serverID: srvSSHD.ServerID, httpPort: httpPort1, httpsPort: httpsPort1, persistV: "RawCPP Compiled C++20 ELF64 Linux Record"},
	}

	waitOp := func(opID string) domain.Operation {
		t.Helper()
		wctx, cancel := context.WithTimeout(ctx, 300*time.Second)
		defer cancel()
		done, werr := svc.WaitForOperation(wctx, org.OrgID, opID)
		if werr != nil {
			t.Fatalf("WaitForOperation(%s): %v", opID, werr)
		}
		return done
	}

	var rustRepoDir, rustV1RelID string
	var rustEnv domain.Environment

	for _, sp := range specs {
		repoDir := filepath.Join(baseDir, "repo-"+sp.label)
		sha, merr := profiles.MaterializeRepresentativeRepo(ctx, sp.fw, sp.mode, repoDir, hostEnv)
		if merr != nil {
			t.Fatalf("MaterializeRepresentativeRepo(%s): %v", sp.label, merr)
		}
		repoRec, _ := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", "Polyglot8 "+sp.label, "fpl/polyglot8-"+sp.label, repoDir, "main", "", "", false)
		svcRec, _ := svc.CreateService(ctx, admin, domain.Service{
			OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "polyglot8-" + sp.label,
			Framework: sp.fw, CompositionMode: sp.mode, RepoID: repoRec.RepoID, Branch: "main",
		})
		envRec, cerr := svc.CreateEnvironment(ctx, admin, domain.Environment{
			OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: svcRec.ServiceID, ServerID: sp.serverID,
			Name: "Polyglot8 " + sp.label, Kind: "staging", Domain: sp.domain,
			AllowRootFixture: false, RuntimeUser: "rawxapp",
		})
		if cerr != nil {
			t.Fatalf("CreateEnvironment(%s): %v", sp.label, cerr)
		}
		_, _ = svc.PutEnvSecret(ctx, admin, org.OrgID, envRec.EnvID, "APP_SECRET", "polyglot8-secret-"+sp.label)

		op, derr := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{
			OrgID:     org.OrgID,
			EnvID:     envRec.EnvID,
			CommitSHA: sha,
		})
		if derr != nil {
			t.Fatalf("TriggerDeployment(%s): %v", sp.label, derr)
		}
		done := waitOp(op.OperationID)
		if done.State != domain.OpSucceeded {
			t.Fatalf("deploy %s failed: %+v", sp.label, done)
		}
		if sp.fw == domain.FrameworkRawRust {
			rustRepoDir = repoDir
			rustV1RelID = done.ReleaseID
			rustEnv = envRec
		}

		autoRenew := true
		tlsRec, terr := svc.IssueDomainTLSWithOptions(ctx, admin, control.IssueDomainTLSInput{
			OrgID: org.OrgID, EnvID: envRec.EnvID, Domain: sp.domain, IssuerMode: "acme_local_ca", ChallengeType: "dns-01", AutoRenew: &autoRenew,
		})
		if terr != nil || tlsRec.Status != "active" {
			t.Fatalf("IssueDomainTLSWithOptions(%s): %+v err=%v", sp.domain, tlsRec, terr)
		}
	}

	getHTTPS := func(httpsPort int, sniDomain, path string) string {
		t.Helper()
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
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("https://127.0.0.1:%d%s", httpsPort, path), nil)
		req.Host = sniDomain
		resp, herr := httpsCli.Do(req)
		if herr != nil {
			t.Fatalf("HTTPS GET %s%s: %v", sniDomain, path, herr)
		}
		raw, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("HTTPS GET %s%s status=%d body=%s", sniDomain, path, resp.StatusCode, string(raw))
		}
		return string(raw)
	}

	httpCli := &http.Client{Timeout: 8 * time.Second}
	for _, sp := range specs {
		hb := getHTTPS(sp.httpsPort, sp.domain, "/healthz")
		if !strings.Contains(hb, `"ok":true`) && !strings.Contains(hb, `"ok": true`) {
			t.Fatalf("expected healthy TLS 1.3 /healthz for %s, got %s", sp.label, hb)
		}
		vb := getHTTPS(sp.httpsPort, sp.domain, "/version")
		if !strings.Contains(vb, `"secret_configured":true`) && !strings.Contains(vb, `"secret_configured": true`) {
			t.Fatalf("expected Vault APP_SECRET injected on %s /version, got %s", sp.label, vb)
		}

		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, fmt.Sprintf("http://127.0.0.1:%d/items", sp.httpPort),
			bytes.NewBufferString(fmt.Sprintf(`{"key":"poly8","value":%q}`, sp.persistV)))
		req.Host = sp.domain
		req.Header.Set("Content-Type", "application/json")
		resp, herr := httpCli.Do(req)
		if herr != nil || (resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK) {
			t.Fatalf("POST /items to %s: resp=%v err=%v", sp.domain, resp, herr)
		}
		_ = resp.Body.Close()
		if itemsBody := getHTTPS(sp.httpsPort, sp.domain, "/items"); !strings.Contains(itemsBody, sp.persistV) {
			t.Fatalf("expected HTTPS /items on %s to contain %q, got %s", sp.domain, sp.persistV, itemsBody)
		}
	}

	// Exercise v2.0.0 upgrade + unhealthy v3.0.0-bad candidate rejection + rollback on compiled RawRust ELF64!
	rustV2SHA, err := profiles.CommitRepoReleaseVariant(ctx, domain.FrameworkRawRust, rustRepoDir, "v2.0.0", false, 1, 1)
	if err != nil {
		t.Fatalf("CommitRepoReleaseVariant(rawrust v2): %v", err)
	}
	opV2, _ := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{OrgID: org.OrgID, EnvID: rustEnv.EnvID, CommitSHA: rustV2SHA})
	if done := waitOp(opV2.OperationID); done.State != domain.OpSucceeded {
		t.Fatalf("RawRust v2.0.0 deploy failed: %+v", done)
	}
	rustBadSHA, err := profiles.CommitRepoReleaseVariant(ctx, domain.FrameworkRawRust, rustRepoDir, "v3.0.0-bad", true, 1, 1)
	if err != nil {
		t.Fatalf("CommitRepoReleaseVariant(rawrust bad): %v", err)
	}
	opBad, _ := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{OrgID: org.OrgID, EnvID: rustEnv.EnvID, CommitSHA: rustBadSHA})
	if done := waitOp(opBad.OperationID); done.State != domain.OpFailed {
		t.Fatalf("expected broken RawRust v3 candidate rejected before cutover, got %+v", done)
	}
	if hb := getHTTPS(httpsPort1, "rawrust.polyglot8.pilot.internal", "/healthz"); !strings.Contains(hb, `"v2.0.0"`) {
		t.Fatalf("expected RawRust v2.0.0 still serving after broken candidate rejection, got %s", hb)
	}
	rbOp, err := svc.TriggerRollback(ctx, admin, org.OrgID, rustEnv.EnvID, rustV1RelID)
	if err != nil {
		t.Fatalf("TriggerRollback(rawrust): %v", err)
	}
	if done := waitOp(rbOp.OperationID); done.State != domain.OpSucceeded {
		t.Fatalf("RawRust rollback failed: %+v", done)
	}
	if got := getHTTPS(httpsPort1, "rawrust.polyglot8.pilot.internal", "/items"); !strings.Contains(got, "RawRust Compiled x86_64 ELF64 Linux Record") {
		t.Fatalf("RawRust persistent state lost across rollback: %s", got)
	}

	// Verify non-root `rawxapp` UID isolation across both containers
	psOut1, _ := exec.CommandContext(ctx, "docker", "exec", cnameSSHD, "sh", "-c", "ps -eo user,comm | grep -E 'python3|forge_rawrust|forge_rawcpp'").CombinedOutput()
	for _, line := range strings.Split(strings.TrimSpace(string(psOut1)), "\n") {
		if strings.TrimSpace(line) != "" && !strings.HasPrefix(strings.TrimSpace(line), "rawxapp ") {
			t.Fatalf("expected non-root rawxapp workload process on Host 1, got: %s", line)
		}
	}
	psOut2, _ := exec.CommandContext(ctx, "docker", "exec", cnamePHP, "sh", "-c", "ps -eo user,comm | grep -E 'php'").CombinedOutput()
	for _, line := range strings.Split(strings.TrimSpace(string(psOut2)), "\n") {
		if strings.TrimSpace(line) != "" && !strings.HasPrefix(strings.TrimSpace(line), "rawxapp ") {
			t.Fatalf("expected non-root rawxapp php process on Host 2, got: %s", line)
		}
	}

	t.Logf("SSHD_POLYGLOT_8_OF_8_COMPLETE_PASS: rawpy+rawphp+rawrust(ELF64)+rawcpp(C++20 ELF64) all serving TLS 1.3 SNI as non-root rawxapp")
}
