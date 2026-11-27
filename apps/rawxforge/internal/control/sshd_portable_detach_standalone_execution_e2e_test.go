package control_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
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

// TestDisposableSSHDPortableCustomerDetachAndZeroForgeStandaloneExecutionE2E verifies on a live disposable
// linux/amd64 OpenSSH target (`rf-sshd-vps:local` enrolled via `run-authorized-hostinger-cutover.sh`):
//  1. Deploying non-root `rawxapp` `RawNode` `v1.0.0` behind RFC 8555 ACME `http-01` TLS 1.3 SNI,
//     configuring a Vault secret (`APP_SECRET`), writing stateful customer data (`POST /items`), and
//     capturing a verified backup (`CreateEnvironmentBackup`).
//  2. Exporting the portable customer offboarding archive (`ExportOrganizationBundle`), verifying its
//     SHA-256 digest, standalone launcher (`bin/run-standalone.sh`), `systemd/app.service`, `proxy/Caddyfile`,
//     `release_current.tar.gz`, `persistent_shared.tar.gz`, and zero plaintext Vault secret leakage.
//  3. Executing full infrastructure detach (`DetachServer`) — revoking host & Vault credentials,
//     proving subsequent control-plane deployments fail fast with `ErrServerDetached`, and then
//     stopping ALL RawXForge processes (`rawxforge-agent` + supervised workload + control plane)
//     so `ps -ef` inside the Linux container has ZERO `rawxforge` processes.
//  4. Unpacking ONLY the exported customer handoff bundle inside `/home/rawxapp/standalone` and booting
//     `bin/run-standalone.sh` strictly as non-root `rawxapp`, proving 100% standalone HTTP serving,
//     intact pre-detach `/items` customer data, and post-detach `/items` writes with zero Forge dependency!
func TestDisposableSSHDPortableCustomerDetachAndZeroForgeStandaloneExecutionE2E(t *testing.T) {
	for _, bin := range []string{"docker", "ssh-keygen", "ssh"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s not installed; skipping OpenSSH portable detach & standalone execution E2E", bin)
		}
	}
	if err := exec.Command("docker", "image", "inspect", "rf-sshd-vps:local").Run(); err != nil {
		t.Skip("rf-sshd-vps:local image not present; skipping OpenSSH portable detach & standalone execution E2E")
	}

	ctx := context.Background()
	baseDir := t.TempDir()
	dataDir := filepath.Join(baseDir, "portable-detach-control-data")
	kitDir := filepath.Join(baseDir, "portable-detach-kit")

	appRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve appRoot: %v", err)
	}
	rawgoRoot, err := filepath.Abs(filepath.Join(appRoot, "..", ".."))
	if err != nil {
		t.Fatalf("resolve rawgoRoot: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-detach-cli")
	buildCmd := exec.CommandContext(ctx, "go", "build", "-o", cliBin, "./cmd/rawxforge")
	buildCmd.Dir = appRoot
	if out, berr := buildCmd.CombinedOutput(); berr != nil {
		t.Fatalf("go build rawxforge CLI: %v\n%s", berr, string(out))
	}

	const hostID = "srv_sshd_portable_detach_01"
	const prodDomain = "app.standalonedetach.pilot.internal"
	const sensitiveSecret = "super_sensitive_vault_only_secret_wave73"

	if out, err := exec.CommandContext(ctx, cliBin,
		"pilot-kit",
		"--app-root", appRoot,
		"--data-dir", dataDir,
		"--out", kitDir,
		"--server-id", hostID,
		"--name", "sshd-portable-detach-01",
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

	cname := fmt.Sprintf("rf-sshd-stalone-%d", time.Now().UnixNano()%100000)
	sshPort := reserveFreeLocalTCPPort(t)
	rpcPort := reserveFreeLocalTCPPort(t)
	httpPort := reserveFreeLocalTCPPort(t)
	httpsPort := reserveFreeLocalTCPPort(t)
	standalonePort := reserveFreeLocalTCPPort(t)
	legacyHTTP := reserveFreeLocalTCPPort(t)
	legacyHTTPS := reserveFreeLocalTCPPort(t)

	if out, err := exec.Command("docker",
		"run", "-d", "--name", cname,
		"--tmpfs", "/var/lib/rawxforge:rw,exec,size=512m",
		"--tmpfs", "/etc/rawxforge:rw,size=8m",
		"--tmpfs", "/tmp:rw,exec,size=256m",
		"--tmpfs", "/var/log:rw,size=64m",
		"--tmpfs", "/home:rw,exec,size=256m",
		"--tmpfs", "/root:rw,exec,mode=0700,size=128m",
		"--tmpfs", "/run/sshd:rw,mode=0755,size=8m",
		"-p", fmt.Sprintf("127.0.0.1:%d:22", sshPort),
		"-p", fmt.Sprintf("127.0.0.1:%d:9443", rpcPort),
		"-p", fmt.Sprintf("127.0.0.1:%d:80", legacyHTTP),
		"-p", fmt.Sprintf("127.0.0.1:%d:443", legacyHTTPS),
		"-p", fmt.Sprintf("127.0.0.1:%d:%d", httpPort, httpPort),
		"-p", fmt.Sprintf("127.0.0.1:%d:%d", httpsPort, httpsPort),
		"-p", fmt.Sprintf("127.0.0.1:%d:%d", standalonePort, standalonePort),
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
		BootstrapToken:     "rfboot_portable_detach_0123456789abcdef",
		AllowLocalFixtures: true,
	})
	if err != nil {
		t.Fatalf("control.New: %v", err)
	}
	if err := svc.Start(ctx); err != nil {
		t.Fatalf("svc.Start: %v", err)
	}
	svcClosed := false
	defer func() {
		if !svcClosed {
			_ = svc.Shutdown(context.Background())
		}
	}()

	admin, _, err := svc.BootstrapFirstAdmin(
		ctx,
		"rfboot_portable_detach_0123456789abcdef",
		"portable-detach@firstprinciplelab.test",
		"Portable Detach Architect",
		"FirstPrinciple#2026!",
		"Bootstrap Org",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}
	org, err := svc.CreateOrganization(ctx, admin, "First Principle Sovereign Offboarding", "portable-detach@firstprinciplelab.test", "scale")
	if err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}

	srv, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "sshd-portable-detach-01", "us-east", fmt.Sprintf("127.0.0.1:%d", rpcPort), tokDoc.RawBearerToken, strings.TrimSpace(string(certRaw)))
	if err != nil || srv.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer: %+v err=%v", srv, err)
	}

	repoDir := filepath.Join(baseDir, "rawnode-detach-repo")
	v1SHA, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", repoDir, svc.HostEnvironment())
	if err != nil {
		t.Fatalf("MaterializeRepresentativeRepo: %v", err)
	}

	proj, _ := svc.CreateProject(ctx, admin, org.OrgID, "Sovereign Handoff Suite", "Zero-Lock-In Detach + Standalone POSIX Boot")
	repoRec, err := svc.ConnectRepository(ctx, admin, org.OrgID, "github", "Detach RawNode", "fpl/detach-rawnode", repoDir, "main", "", "whsec_detach_2026", true)
	if err != nil {
		t.Fatalf("ConnectRepository: %v", err)
	}
	svcRec, err := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "sovereign-web",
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
		EnvVars:          map[string]string{"CUSTOMER_BANNER": "sovereign-owned-v77"},
	})
	if err != nil {
		t.Fatalf("CreateEnvironment: %v", err)
	}
	if _, err := svc.PutEnvSecret(ctx, admin, org.OrgID, prodEnv.EnvID, "APP_SECRET", sensitiveSecret); err != nil {
		t.Fatalf("PutEnvSecret: %v", err)
	}

	opV1, err := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{OrgID: org.OrgID, EnvID: prodEnv.EnvID, CommitSHA: v1SHA})
	if err != nil {
		t.Fatalf("TriggerDeployment: %v", err)
	}
	wctx, cancel := context.WithTimeout(ctx, 180*time.Second)
	doneV1, err := svc.WaitForOperation(wctx, org.OrgID, opV1.OperationID)
	cancel()
	if err != nil || doneV1.State != domain.OpSucceeded {
		t.Fatalf("v1 deploy failed: %+v err=%v", doneV1, err)
	}

	tlsRec, err := svc.IssueDomainTLSWithOptions(ctx, admin, control.IssueDomainTLSInput{
		OrgID: org.OrgID, EnvID: prodEnv.EnvID, Domain: prodDomain, IssuerMode: "acme_local_ca", ChallengeType: "http-01",
	})
	if err != nil || tlsRec.Status != "active" {
		t.Fatalf("IssueDomainTLSWithOptions: %+v err=%v", tlsRec, err)
	}

	doHTTPS := func(method, path, body string) (int, string, error) {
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
		resp, err := httpsCli.Do(req)
		if err != nil {
			return 0, "", err
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(raw), nil
	}

	// Write stateful customer data (`customer-ledger-01`) over TLS 1.3 SNI before offboarding!
	if st, _, err := doHTTPS(http.MethodPost, "/items", `{"key":"customer-ledger-01","value":"survives-full-forge-removal"}`); err != nil || st != http.StatusCreated {
		t.Fatalf("POST /items pre-detach failed: st=%d err=%v", st, err)
	}
	if st, raw, err := doHTTPS(http.MethodGet, "/version", ""); err != nil || st != http.StatusOK || !strings.Contains(raw, `"secret_configured":true`) {
		t.Fatalf("expected secret_configured:true on /version, got st=%d body=%s err=%v", st, raw, err)
	}

	// =========================================================================
	// 1. Export Portable Customer Offboarding Bundle & Verify Zero Secret Leak
	// =========================================================================
	bundleBytes, bundleSHA, err := svc.ExportOrganizationBundle(ctx, admin, org.OrgID)
	if err != nil {
		t.Fatalf("ExportOrganizationBundle: %v", err)
	}
	sum := sha256.Sum256(bundleBytes)
	if hex.EncodeToString(sum[:]) != bundleSHA {
		t.Fatalf("bundle SHA-256 mismatch: got %x want %s", sum, bundleSHA)
	}

	gzr, err := gzip.NewReader(bytes.NewReader(bundleBytes))
	if err != nil {
		t.Fatalf("gzip.NewReader(bundle): %v", err)
	}
	tr := tar.NewReader(gzr)
	seenEntries := make(map[string][]byte)
	var envFolderPrefix string
	for {
		hdr, terr := tr.Next()
		if errors.Is(terr, io.EOF) {
			break
		}
		if terr != nil {
			t.Fatalf("tar.Next: %v", terr)
		}
		b, _ := io.ReadAll(tr)
		if bytes.Contains(b, []byte(sensitiveSecret)) {
			t.Fatalf("CRITICAL: plaintext Vault secret leaked in exported bundle entry %s!", hdr.Name)
		}
		seenEntries[hdr.Name] = b
		if strings.HasSuffix(hdr.Name, "/bin/run-standalone.sh") {
			envFolderPrefix = strings.TrimSuffix(hdr.Name, "/bin/run-standalone.sh")
		}
	}
	_ = gzr.Close()

	if envFolderPrefix == "" {
		t.Fatalf("expected environments/<slug>-<id>/bin/run-standalone.sh in export bundle")
	}
	for _, reqRel := range []string{
		"organization_manifest.json",
		"README_STANDALONE_OFFBOARDING.md",
		envFolderPrefix + "/config.env.template",
		envFolderPrefix + "/systemd/app.service",
		envFolderPrefix + "/proxy/Caddyfile",
		envFolderPrefix + "/bin/run-standalone.sh",
		envFolderPrefix + "/release_current.tar.gz",
		envFolderPrefix + "/persistent_shared.tar.gz",
	} {
		if len(seenEntries[reqRel]) == 0 {
			t.Fatalf("missing or empty required handoff file %q in ExportOrganizationBundle", reqRel)
		}
	}

	// =========================================================================
	// 2. Detach Server (`DetachServer`), Verify Mutation Fence & Remove ALL Forge Processes
	// =========================================================================
	detRes, err := svc.DetachServer(ctx, admin, org.OrgID, srv.ServerID, "customer full standalone cutover rehearsal")
	if err != nil || !detRes.HostAgentNotified || !detRes.VaultTokenRevoked || detRes.Server.State != domain.ServerDetached {
		t.Fatalf("DetachServer: %+v err=%v", detRes, err)
	}

	// Control plane MUST refuse any new deployment to a detached customer host!
	if _, derr := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{
		OrgID: org.OrgID, EnvID: prodEnv.EnvID, CommitSHA: v1SHA,
	}); !errors.Is(derr, control.ErrServerDetached) {
		t.Fatalf("expected ErrServerDetached on post-detach TriggerDeployment, got %v", derr)
	}

	// Customer workload stays alive immediately after DetachServer while customer prepares standalone cutover
	if st, raw, err := doHTTPS(http.MethodGet, "/items", ""); err != nil || st != http.StatusOK || !strings.Contains(raw, `"customer-ledger-01"`) {
		t.Fatalf("expected live workload untouched immediately after DetachServer, got st=%d body=%s err=%v", st, raw, err)
	}

	// Shut down the RawXForge control plane AND purge rawxforge-agent + Forge-supervised processes on the host!
	if err := svc.Shutdown(ctx); err != nil {
		t.Fatalf("svc.Shutdown: %v", err)
	}
	svcClosed = true

	purgeForgeScript := `set -e
pkill -TERM -f '[r]awxforge-agent' || true
pkill -TERM -f '[s]erver\.mjs' || true
sleep 0.6
pkill -KILL -f '[r]awxforge-agent' || true
pkill -KILL -f '[s]erver\.mjs' || true
find /var/lib/rawxforge /etc/rawxforge -mindepth 1 -delete
`
	if out, err := exec.CommandContext(ctx, "docker", "exec", cname, "bash", "-c", purgeForgeScript).CombinedOutput(); err != nil {
		t.Fatalf("purge Forge from container: %v (%s)", err, string(out))
	}

	// =========================================================================
	// 3. Boot Customer Application Purely from Handoff Bundle (`bin/run-standalone.sh`)
	//    Strictly as Unprivileged `rawxapp` with ZERO RawXForge Footprint!
	// =========================================================================
	cpCmd := exec.CommandContext(ctx, "docker", "exec", "-i", cname, "sh", "-c", "cat >/tmp/handoff-bundle.tar.gz")
	cpCmd.Stdin = bytes.NewReader(bundleBytes)
	if out, err := cpCmd.CombinedOutput(); err != nil {
		t.Fatalf("stream handoff-bundle.tar.gz into container /tmp: %v (%s)", err, string(out))
	}

	bootStandaloneScript := fmt.Sprintf(`set -e
install -d -m 0750 -o rawxapp -g rawxapp /home/rawxapp/standalone
chmod 644 /tmp/handoff-bundle.tar.gz
/usr/sbin/runuser -u rawxapp -- sh -c '
  set -eu
  tar -xzf /tmp/handoff-bundle.tar.gz -C /home/rawxapp/standalone
  ENV_DIR="/home/rawxapp/standalone/%s"
  cp "$ENV_DIR/config.env.template" "$ENV_DIR/config.env"
  printf "\nAPP_SECRET=customer_supplied_standalone_secret\n" >> "$ENV_DIR/config.env"
  chmod +x "$ENV_DIR/bin/run-standalone.sh"
  nohup env HOST=0.0.0.0 PORT=%d "$ENV_DIR/bin/run-standalone.sh" >/home/rawxapp/standalone/app.log 2>&1 </dev/null &
'
rm -f /tmp/handoff-bundle.tar.gz
for i in $(seq 1 40); do
  python3 -c 'import socket; s=socket.create_connection(("127.0.0.1",%d),0.25); s.close()' 2>/dev/null && exit 0
  sleep 0.15
done
cat /home/rawxapp/standalone/app.log || true
exit 1
`, envFolderPrefix, standalonePort, standalonePort)

	if out, err := exec.CommandContext(ctx, "docker", "exec", cname, "bash", "-c", bootStandaloneScript).CombinedOutput(); err != nil {
		t.Fatalf("boot standalone handoff launcher as rawxapp: %v\n%s", err, string(out))
	}

	httpCli := &http.Client{Timeout: 5 * time.Second}
	standaloneBase := fmt.Sprintf("http://127.0.0.1:%d", standalonePort)

	// Verify standalone /healthz & /version (with customer-supplied APP_SECRET active!)
	respH, err := httpCli.Get(standaloneBase + "/healthz")
	if err != nil || respH.StatusCode != http.StatusOK {
		t.Fatalf("standalone /healthz failed: resp=%v err=%v", respH, err)
	}
	rawH, _ := io.ReadAll(respH.Body)
	_ = respH.Body.Close()
	if !strings.Contains(string(rawH), `"ok":true`) || !strings.Contains(string(rawH), `"v1.0.0"`) {
		t.Fatalf("unexpected standalone /healthz body: %s", string(rawH))
	}

	respV, err := httpCli.Get(standaloneBase + "/version")
	if err != nil || respV.StatusCode != http.StatusOK {
		t.Fatalf("standalone /version failed: resp=%v err=%v", respV, err)
	}
	rawV, _ := io.ReadAll(respV.Body)
	_ = respV.Body.Close()
	if !strings.Contains(string(rawV), `"secret_configured":true`) {
		t.Fatalf("expected standalone config.env APP_SECRET loaded, got: %s", string(rawV))
	}

	// Verify pre-detach stateful `/items` (`customer-ledger-01`) survived full Forge removal via `persistent_shared.tar.gz`!
	respItems1, err := httpCli.Get(standaloneBase + "/items")
	if err != nil || respItems1.StatusCode != http.StatusOK {
		t.Fatalf("standalone GET /items failed: resp=%v err=%v", respItems1, err)
	}
	rawItems1, _ := io.ReadAll(respItems1.Body)
	_ = respItems1.Body.Close()
	if !strings.Contains(string(rawItems1), `"customer-ledger-01"`) || !strings.Contains(string(rawItems1), `"survives-full-forge-removal"`) {
		t.Fatalf("expected pre-detach customer data restored in standalone runtime, got: %s", string(rawItems1))
	}

	// Verify new post-detach writes persist cleanly in standalone mode!
	respPost, err := httpCli.Post(standaloneBase+"/items", "application/json", strings.NewReader(`{"key":"post-detach-02","value":"written-without-forge"}`))
	if err != nil || respPost.StatusCode != http.StatusCreated {
		t.Fatalf("standalone POST /items failed: resp=%v err=%v", respPost, err)
	}
	_ = respPost.Body.Close()

	respItems2, err := httpCli.Get(standaloneBase + "/items")
	if err != nil || respItems2.StatusCode != http.StatusOK {
		t.Fatalf("standalone GET /items #2 failed: resp=%v err=%v", respItems2, err)
	}
	rawItems2, _ := io.ReadAll(respItems2.Body)
	_ = respItems2.Body.Close()
	if !strings.Contains(string(rawItems2), `"customer-ledger-01"`) || !strings.Contains(string(rawItems2), `"post-detach-02"`) {
		t.Fatalf("expected both pre- and post-detach items in standalone runtime, got: %s", string(rawItems2))
	}

	// Prove ZERO `rawxforge` processes exist anywhere in the container and standalone `node` runs strictly as `rawxapp`!
	psCheck, err := exec.CommandContext(ctx, "docker", "exec", cname, "sh", "-c", "ps -eo user,args").CombinedOutput()
	if err != nil {
		t.Fatalf("ps -eo user,args: %v", err)
	}
	psText := string(psCheck)
	if strings.Contains(psText, "rawxforge-agent") || strings.Contains(psText, "/var/lib/rawxforge") {
		t.Fatalf("expected ZERO rawxforge processes/paths in ps output, got:\n%s", psText)
	}
	foundStandaloneRawxapp := false
	for _, line := range strings.Split(psText, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "rawxapp ") && strings.Contains(trimmed, "server.mjs") && !strings.Contains(trimmed, "runuser") {
			foundStandaloneRawxapp = true
			break
		}
	}
	if !foundStandaloneRawxapp {
		t.Fatalf("expected standalone server.mjs running as non-root rawxapp, ps:\n%s", psText)
	}
}
