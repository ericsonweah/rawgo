package control_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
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

func TestStandaloneOffboardingBundlePostDetachExportAndAgentlessReBootstrapE2E(t *testing.T) {
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("docker not installed; skipping standalone offboarding re-bootstrap E2E")
	}
	if _, err := exec.LookPath("ssh-keygen"); err != nil {
		t.Skip("ssh-keygen not installed; skipping standalone offboarding re-bootstrap E2E")
	}
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("ssh client not installed; skipping standalone offboarding re-bootstrap E2E")
	}
	if err := exec.Command("docker", "image", "inspect", "rf-sshd-vps:local").Run(); err != nil {
		t.Skip("rf-sshd-vps:local image not present; skipping standalone offboarding re-bootstrap E2E")
	}

	ctx := context.Background()
	baseDir := t.TempDir()
	dataDir := filepath.Join(baseDir, "control-data")
	kitDir := filepath.Join(baseDir, "offboard-pilot-kit")

	appRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve appRoot: %v", err)
	}
	rawgoRoot, err := filepath.Abs(filepath.Join(appRoot, "..", ".."))
	if err != nil {
		t.Fatalf("resolve rawgoRoot: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-offboard-cli")
	buildCmd := exec.CommandContext(ctx, "go", "build", "-o", cliBin, "./cmd/rawxforge")
	buildCmd.Dir = appRoot
	if out, berr := buildCmd.CombinedOutput(); berr != nil {
		t.Fatalf("go build rawxforge CLI: %v\n%s", berr, string(out))
	}

	if out, err := exec.CommandContext(ctx, cliBin,
		"pilot-kit",
		"--app-root", appRoot,
		"--data-dir", dataDir,
		"--out", kitDir,
		"--server-id", "srv_sshd_offboard_01",
		"--name", "sshd-offboard-01",
		"--arch", "amd64",
		"--pilot-domain", "offboard.pilot.firstprinciplelab.internal",
	).CombinedOutput(); err != nil {
		t.Fatalf("pilot-kit failed: %v\n%s", err, string(out))
	}

	sshDir := filepath.Join(baseDir, "ephemeral-ssh")
	_ = os.MkdirAll(sshDir, 0o700)
	keyPath := filepath.Join(sshDir, "id_ed25519")
	if out, err := exec.Command("ssh-keygen", "-t", "ed25519", "-N", "", "-f", keyPath, "-q").CombinedOutput(); err != nil {
		t.Fatalf("ssh-keygen: %v (%s)", err, string(out))
	}
	pubKeyBytes, _ := os.ReadFile(keyPath + ".pub")
	knownHostsPath := filepath.Join(sshDir, "known_hosts")

	cname := fmt.Sprintf("rf-sshd-offboard-src-%d", time.Now().UnixNano()%100000)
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
		t.Fatalf("install authorized_keys: %v (%s)", err, string(out))
	}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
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
		t.Fatalf("run-authorized-hostinger-cutover.sh failed: %v\n%s", err, string(out))
	}

	pinnedCertBytes, _ := os.ReadFile(filepath.Join(kitDir, "pinned-agent-cert.pem"))
	secretRaw, _ := os.ReadFile(filepath.Join(kitDir, "operator-enrollment-secret.json"))
	var opSecret struct {
		RawBearerToken string `json:"raw_bearer_token"`
	}
	_ = json.Unmarshal(secretRaw, &opSecret)

	svc, err := control.New(control.Options{
		AppRoot:            appRoot,
		RawGoRoot:          rawgoRoot,
		DataDir:            dataDir,
		HTTPAddr:           "127.0.0.1:0",
		BootstrapToken:     "rfboot_offboard_sshd_0123456789abcdef",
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
		"rfboot_offboard_sshd_0123456789abcdef",
		"offboard-ops@firstprinciplelab.test",
		"Offboarding Architect",
		"FirstPrinciple#2026!",
		"Bootstrap Org",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}
	org, err := svc.CreateOrganization(ctx, admin, "First Principle Zero-Lock-In Sovereignty", "offboard-ops@firstprinciplelab.test", "scale")
	if err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}

	srv, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "sshd-offboard-01", "us-east", fmt.Sprintf("127.0.0.1:%d", rpcPort), opSecret.RawBearerToken, string(pinnedCertBytes))
	if err != nil || srv.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer: srv=%+v err=%v", srv, err)
	}

	hostEnv := svc.HostEnvironment()
	proj, _ := svc.CreateProject(ctx, admin, org.OrgID, "Post-Detach Standalone Re-Bootstrap", "Compiled RawGo + NexosJs SSR")

	rgRepoDir := filepath.Join(baseDir, "rawgo-offboard-repo")
	rgSHA, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawGo, "mvc", rgRepoDir, hostEnv)
	if err != nil {
		t.Fatalf("MaterializeRepresentativeRepo(rawgo): %v", err)
	}
	nxRepoDir := filepath.Join(baseDir, "nexos-offboard-repo")
	nxSHA, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkNexosJS, "enterprise", nxRepoDir, hostEnv)
	if err != nil {
		t.Fatalf("MaterializeRepresentativeRepo(nexosjs): %v", err)
	}

	rgRepo, _ := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", "RawGo Offboard", "fpl/rawgo-offboard", rgRepoDir, "main", "", "", false)
	nxRepo, _ := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", "Nexos Offboard", "fpl/nexos-offboard", nxRepoDir, "main", "", "", false)

	rgSvc, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "rawgo-sovereign-api",
		Framework: domain.FrameworkRawGo, CompositionMode: "mvc", RepoID: rgRepo.RepoID, Branch: "main",
	})
	nxSvc, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "nexos-sovereign-web",
		Framework: domain.FrameworkNexosJS, CompositionMode: "enterprise", RepoID: nxRepo.RepoID, Branch: "main",
	})

	const (
		rgDomain         = "rawgo.offboard.pilot.internal"
		nxDomain         = "nexos.offboard.pilot.internal"
		vaultOnlySecret  = "VaultOnly#NeverExportPlaintextSecret2026!"
		rgPersistPayload = "RawGo Post-Detach Zero-Lock-In Customer Sovereign Record"
		nxPersistPayload = "NexosJs Post-Detach Zero-Lock-In Customer Sovereign Record"
	)

	rgEnv, _ := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: rgSvc.ServiceID, ServerID: srv.ServerID,
		Name: "RawGo Sovereign", Kind: "staging", Domain: rgDomain, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})
	nxEnv, _ := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: nxSvc.ServiceID, ServerID: srv.ServerID,
		Name: "Nexos Sovereign", Kind: "staging", Domain: nxDomain, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})

	_, _ = svc.PutEnvSecret(ctx, admin, org.OrgID, rgEnv.EnvID, "APP_SECRET", vaultOnlySecret)
	_, _ = svc.PutEnvSecret(ctx, admin, org.OrgID, nxEnv.EnvID, "APP_SECRET", vaultOnlySecret)

	waitOp := func(opID string) {
		t.Helper()
		wctx, cancel := context.WithTimeout(ctx, 180*time.Second)
		defer cancel()
		done, werr := svc.WaitForOperation(wctx, org.OrgID, opID)
		if werr != nil || done.State != domain.OpSucceeded {
			t.Fatalf("WaitForOperation(%s): op=%+v err=%v", opID, done, werr)
		}
	}

	opRG, _ := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{OrgID: org.OrgID, EnvID: rgEnv.EnvID, CommitSHA: rgSHA})
	waitOp(opRG.OperationID)
	opNX, _ := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{OrgID: org.OrgID, EnvID: nxEnv.EnvID, CommitSHA: nxSHA})
	waitOp(opNX.OperationID)

	httpCli := &http.Client{Timeout: 8 * time.Second}
	for _, item := range []struct {
		dom string
		val string
	}{
		{rgDomain, rgPersistPayload},
		{nxDomain, nxPersistPayload},
	} {
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, fmt.Sprintf("http://127.0.0.1:%d/items", httpPort),
			bytes.NewBufferString(fmt.Sprintf(`{"key":"sovereign","value":%q}`, item.val)))
		req.Host = item.dom
		req.Header.Set("Content-Type", "application/json")
		resp, herr := httpCli.Do(req)
		if herr != nil || (resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK) {
			t.Fatalf("POST /items to %s: resp=%v err=%v", item.dom, resp, herr)
		}
		_ = resp.Body.Close()
	}

	// Capture verified backups BEFORE detaching so control-plane offline export has verified persistent snapshots!
	bkRG, err := svc.CreateVerifiedBackup(ctx, admin, org.OrgID, rgEnv.EnvID)
	if err != nil || !bkRG.IntegrityVerified {
		t.Fatalf("CreateVerifiedBackup(rawgo): %+v err=%v", bkRG, err)
	}
	bkNX, err := svc.CreateVerifiedBackup(ctx, admin, org.OrgID, nxEnv.EnvID)
	if err != nil || !bkNX.IntegrityVerified {
		t.Fatalf("CreateVerifiedBackup(nexos): %+v err=%v", bkNX, err)
	}

	// 1. Detach host FIRST (`ServerDetached`), then export offboarding bundle via HTTP API (`GET /api/v1/export`)!
	detRes, err := svc.DetachServer(ctx, admin, org.OrgID, srv.ServerID, "customer full standalone offboarding rehearsal")
	if err != nil || detRes.Server.State != domain.ServerDetached {
		t.Fatalf("DetachServer: %+v err=%v", detRes, err)
	}

	_, apiPort, _ := net.SplitHostPort(svc.Addr())
	_, apiTok, err := svc.MintAPIToken(ctx, admin, org.OrgID, "offboard-export-tok", domain.RoleViewer, 7)
	if err != nil {
		t.Fatalf("MintAPIToken(viewer): %v", err)
	}

	expReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("http://127.0.0.1:%s/api/v1/export?org_id=%s", apiPort, org.OrgID), nil)
	expReq.Header.Set("Authorization", "Bearer "+apiTok)
	expResp, err := httpCli.Do(expReq)
	if err != nil || expResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/v1/export after detach: resp=%v err=%v", expResp, err)
	}
	bundleBytes, _ := io.ReadAll(expResp.Body)
	_ = expResp.Body.Close()

	gotSum := sha256.Sum256(bundleBytes)
	gotSHAHex := hex.EncodeToString(gotSum[:])
	if hdrSHA := strings.TrimSpace(expResp.Header.Get("X-Bundle-SHA256")); hdrSHA != "" && hdrSHA != gotSHAHex {
		t.Fatalf("X-Bundle-SHA256 mismatch: header=%s actual=%s", hdrSHA, gotSHAHex)
	}
	if bytes.Contains(bundleBytes, []byte(vaultOnlySecret)) {
		t.Fatalf("SECURITY VIOLATION: plaintext Vault secret leaked into post-detach offboarding archive!")
	}

	bundlePath := filepath.Join(baseDir, "post-detach-sovereign-bundle.tar.gz")
	if err := os.WriteFile(bundlePath, bundleBytes, 0o600); err != nil {
		t.Fatalf("write bundlePath: %v", err)
	}

	// 2. Boot a brand-new, clean, AGENTLESS Linux container (`handoff-clean`) with ZERO RawXForge binaries!
	handoffCname := fmt.Sprintf("rf-agentless-rebootstrap-%d", time.Now().UnixNano()%100000)
	rgHostPort := reserveFreeLocalTCPPort(t)
	nxHostPort := reserveFreeLocalTCPPort(t)

	if out, err := exec.Command("docker", "run", "-d", "--name", handoffCname,
		"--tmpfs", "/tmp:rw,exec,size=256m",
		"--tmpfs", "/opt:rw,exec,size=512m",
		"--tmpfs", "/home:rw,exec,size=64m",
		"-p", fmt.Sprintf("127.0.0.1:%d:18081", rgHostPort),
		"-p", fmt.Sprintf("127.0.0.1:%d:18082", nxHostPort),
		"rf-sshd-vps:local", "sleep", "3600",
	).CombinedOutput(); err != nil {
		t.Fatalf("docker run %s: %v (%s)", handoffCname, err, string(out))
	}
	t.Cleanup(func() {
		_ = exec.Command("docker", "rm", "-f", handoffCname).Run()
	})

	fBundle, _ := os.Open(bundlePath)
	cpCmd := exec.CommandContext(ctx, "docker", "exec", "-i", handoffCname, "sh", "-c", "cat > /tmp/sovereign-bundle.tar.gz && chmod 0600 /tmp/sovereign-bundle.tar.gz")
	cpCmd.Stdin = fBundle
	if out, cerr := cpCmd.CombinedOutput(); cerr != nil {
		_ = fBundle.Close()
		t.Fatalf("stream bundle to agentless container: %v (%s)", cerr, string(out))
	}
	_ = fBundle.Close()

	rgRel := fmt.Sprintf("environments/%s-%s", rgEnv.Slug, rgEnv.EnvID)
	nxRel := fmt.Sprintf("environments/%s-%s", nxEnv.Slug, nxEnv.EnvID)

	bootScript := fmt.Sprintf(`set -eu
if command -v rawxforge-agent >/dev/null 2>&1 || [ -f /var/lib/rawxforge/bin/rawxforge-agent ]; then
  echo "UNEXPECTED_AGENT_PRESENT" >&2
  exit 99
fi
id -u rawxapp >/dev/null 2>&1 || useradd -m -s /bin/sh rawxapp
mkdir -p /opt/customer-standalone
tar -xzf /tmp/sovereign-bundle.tar.gz -C /opt/customer-standalone
test -s /opt/customer-standalone/organization_manifest.json
test -s /opt/customer-standalone/README_STANDALONE_OFFBOARDING.md
for env_rel in %q %q; do
  test -s "/opt/customer-standalone/${env_rel}/systemd/app.service"
  test -s "/opt/customer-standalone/${env_rel}/proxy/Caddyfile"
  test -s "/opt/customer-standalone/${env_rel}/bin/run-standalone.sh"
  cp "/opt/customer-standalone/${env_rel}/config.env.template" "/opt/customer-standalone/${env_rel}/config.env"
  printf 'APP_SECRET=CustomerSelfManagedSecret_2026\n' >> "/opt/customer-standalone/${env_rel}/config.env"
done
chown -R rawxapp:rawxapp /opt/customer-standalone
runuser -u rawxapp -- sh -c 'HOST=0.0.0.0 PORT=18081 nohup sh /opt/customer-standalone/%s/bin/run-standalone.sh >/tmp/rg-standalone.log 2>&1 </dev/null &'
runuser -u rawxapp -- sh -c 'HOST=0.0.0.0 PORT=18082 nohup sh /opt/customer-standalone/%s/bin/run-standalone.sh >/tmp/nx-standalone.log 2>&1 </dev/null &'
`, rgRel, nxRel, rgRel, nxRel)

	if out, err := exec.CommandContext(ctx, "docker", "exec", handoffCname, "sh", "-c", bootScript).CombinedOutput(); err != nil {
		t.Fatalf("boot standalone exported services on clean agentless container: %v\n%s", err, string(out))
	}

	waitHTTP := func(port int, logFile string) {
		t.Helper()
		dl := time.Now().Add(30 * time.Second)
		for time.Now().Before(dl) {
			resp, herr := httpCli.Get(fmt.Sprintf("http://127.0.0.1:%d/healthz", port))
			if herr == nil {
				_ = resp.Body.Close()
				if resp.StatusCode == http.StatusOK {
					return
				}
			}
			time.Sleep(150 * time.Millisecond)
		}
		logBytes, _ := exec.Command("docker", "exec", handoffCname, "cat", logFile).CombinedOutput()
		t.Fatalf("standalone service on port %d did not become healthy:\n%s", port, string(logBytes))
	}

	waitHTTP(rgHostPort, "/tmp/rg-standalone.log")
	waitHTTP(nxHostPort, "/tmp/nx-standalone.log")

	for _, chk := range []struct {
		port int
		want string
	}{
		{rgHostPort, rgPersistPayload},
		{nxHostPort, nxPersistPayload},
	} {
		resp, err := httpCli.Get(fmt.Sprintf("http://127.0.0.1:%d/items", chk.port))
		if err != nil {
			t.Fatalf("GET standalone /items on %d: %v", chk.port, err)
		}
		raw, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), chk.want) {
			t.Fatalf("standalone /items on %d missing restored customer record %q: status=%d body=%s", chk.port, chk.want, resp.StatusCode, string(raw))
		}
	}

	t.Logf("OFFBOARDING_REBOOTSTRAP_PASS: post_detach_bundle_bytes=%d sha256=%s rawgo+nexosjs running agentless as rawxapp",
		len(bundleBytes), gotSHAHex[:16])
}
