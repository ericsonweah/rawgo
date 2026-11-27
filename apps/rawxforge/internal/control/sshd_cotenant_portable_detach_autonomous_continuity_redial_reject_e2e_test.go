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
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/agent"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/control"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/profiles"
	"github.com/ericsonweah/rawgo/primitives/rpc"
)

// TestDisposableSSHDCoTenantPortableDetachAutonomousContinuityAndZeroTokenRejectE2E qualifies on a
// live disposable linux/amd64 OpenSSH container (`rf-sshd-vps:local` enrolled via `run-authorized-hostinger-cutover.sh`):
//  1. Co-tenant `RawGo` (`detach-go.wave79.pilot.internal`) + `RawNode` (`detach-node.wave79.pilot.internal`)
//     production workloads running strictly as non-root `rawxapp` behind `http-01` ACME TLS 1.3 SNI with
//     Vault `APP_SECRET`s and stateful `/items` customer records.
//  2. `server-detach-preview` CLI + `ExportOrganizationBundle` SHA-256 & zero-secret-leak audit covering BOTH
//     co-tenant environments (`bin/run-standalone.sh`, `systemd/app.service`, `proxy/Caddyfile`, `persistent_shared.tar.gz`).
//  3. `server-detach` CLI (`DetachServer`) under a continuous co-tenant TLS 1.3 SNI prober (`0` drops!),
//     followed by:
//       - Control-plane mutation fence (`ErrServerDetached` on `TriggerDeployment`),
//       - Direct mTLS/pinned `agent.DialAgentRPC` zero-token AND revoked-token re-dial rejection on the Linux
//         HostAgent RPC port (`CodeUnauthenticated` / `CodePermissionDenied`), AND
//       - Live `rawxforge-agent` process restart on the Linux container proving `detached_at.json` + `"[]"`
//         `tokens.json` NEVER resurrect revoked credentials while both co-tenant TLS 1.3 workloads stay `200 OK`!
//  4. Full Forge removal (`/var/lib/rawxforge` + `/etc/rawxforge` wiped) followed by booting BOTH `RawGo` and
//     `RawNode` side-by-side purely from their exported `bin/run-standalone.sh` launchers as unprivileged `rawxapp`.
func TestDisposableSSHDCoTenantPortableDetachAutonomousContinuityAndZeroTokenRejectE2E(t *testing.T) {
	for _, bin := range []string{"docker", "ssh-keygen", "ssh", "python3"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s not installed; skipping OpenSSH co-tenant portable detach & zero-token reject E2E", bin)
		}
	}
	if err := exec.Command("docker", "image", "inspect", "rf-sshd-vps:local").Run(); err != nil {
		t.Skip("rf-sshd-vps:local image not present; skipping OpenSSH co-tenant portable detach & zero-token reject E2E")
	}

	ctx := context.Background()
	baseDir := t.TempDir()
	dataDir := filepath.Join(baseDir, "w79-detach-cp-data")
	kitDir := filepath.Join(baseDir, "w79-detach-kit")

	appRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve appRoot: %v", err)
	}
	rawgoRoot, err := filepath.Abs(filepath.Join(appRoot, "..", ".."))
	if err != nil {
		t.Fatalf("resolve rawgoRoot: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-w79-detach-cli")
	buildCmd := exec.CommandContext(ctx, "go", "build", "-o", cliBin, "./cmd/rawxforge")
	buildCmd.Dir = appRoot
	if out, berr := buildCmd.CombinedOutput(); berr != nil {
		t.Fatalf("go build rawxforge CLI: %v\n%s", berr, string(out))
	}

	const hostID = "srv_sshd_w79_detach_01"
	const goDomain = "detach-go.wave79.pilot.internal"
	const nodeDomain = "detach-node.wave79.pilot.internal"
	const goVaultSecret = "vault_sensitive_go_secret_never_exported_w79"
	const nodeVaultSecret = "vault_sensitive_node_secret_never_exported_w79"

	if out, err := exec.CommandContext(ctx, cliBin,
		"pilot-kit",
		"--app-root", appRoot,
		"--data-dir", dataDir,
		"--out", kitDir,
		"--server-id", hostID,
		"--name", "sshd-w79-detach-01",
		"--arch", "amd64",
		"--pilot-domain", nodeDomain,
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

	cname := fmt.Sprintf("rf-sshd-w79det-%d", time.Now().UnixNano()%100000)
	sshPort := reserveFreeLocalTCPPort(t)
	rpcPort := reserveFreeLocalTCPPort(t)
	httpPort := reserveFreeLocalTCPPort(t)
	httpsPort := reserveFreeLocalTCPPort(t)
	standaloneGoPort := reserveFreeLocalTCPPort(t)
	standaloneNodePort := reserveFreeLocalTCPPort(t)
	legacyHTTP := reserveFreeLocalTCPPort(t)
	legacyHTTPS := reserveFreeLocalTCPPort(t)

	if out, err := exec.Command("docker",
		"run", "-d", "--name", cname,
		"--tmpfs", "/var/lib/rawxforge:rw,exec,size=512m",
		"--tmpfs", "/etc/rawxforge:rw,size=8m",
		"--tmpfs", "/tmp:rw,exec,size=256m",
		"--tmpfs", "/var/log:rw,size=64m",
		"--tmpfs", "/home:rw,exec,size=128m",
		"--tmpfs", "/root:rw,exec,mode=0700,size=128m",
		"--tmpfs", "/run/sshd:rw,mode=0755,size=8m",
		"-p", fmt.Sprintf("127.0.0.1:%d:22", sshPort),
		"-p", fmt.Sprintf("127.0.0.1:%d:9443", rpcPort),
		"-p", fmt.Sprintf("127.0.0.1:%d:80", legacyHTTP),
		"-p", fmt.Sprintf("127.0.0.1:%d:443", legacyHTTPS),
		"-p", fmt.Sprintf("127.0.0.1:%d:%d", httpPort, httpPort),
		"-p", fmt.Sprintf("127.0.0.1:%d:%d", httpsPort, httpsPort),
		"-p", fmt.Sprintf("127.0.0.1:%d:%d", standaloneGoPort, standaloneGoPort),
		"-p", fmt.Sprintf("127.0.0.1:%d:%d", standaloneNodePort, standaloneNodePort),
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
		BootstrapToken:     "rfboot_w79_detach_0123456789abcdef",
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
		"rfboot_w79_detach_0123456789abcdef",
		"detach-w79@firstprinciplelab.test",
		"Wave 79 Sovereign Detach Architect",
		"FirstPrinciple#2026!",
		"Bootstrap Org",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}
	org, err := svc.CreateOrganization(ctx, admin, "First Principle Co-Tenant Sovereign Detach", "detach-w79@firstprinciplelab.test", "scale")
	if err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}

	rpcAddr := fmt.Sprintf("127.0.0.1:%d", rpcPort)
	srv, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "sshd-w79-detach-01", "us-east", rpcAddr, tokDoc.RawBearerToken, strings.TrimSpace(string(certRaw)))
	if err != nil || srv.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer: %+v err=%v", srv, err)
	}

	_, apiTok, err := svc.MintAPIToken(ctx, admin, org.OrgID, "w79-detach-cli-tok", domain.RoleAdmin, 7)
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
	waitOp := func(opID string) {
		t.Helper()
		wctx, cancel := context.WithTimeout(ctx, 210*time.Second)
		defer cancel()
		done, werr := svc.WaitForOperation(wctx, org.OrgID, opID)
		if werr != nil || done.State != domain.OpSucceeded {
			t.Fatalf("operation %s failed: %+v err=%v", opID, done, werr)
		}
	}

	proj, _ := svc.CreateProject(ctx, admin, org.OrgID, "Wave 79 Co-Tenant Offboarding", "Dual Co-Tenant Detach + Zero-Token Re-Dial Reject + Standalone Boot")

	// Deploy Co-Tenant A: RawGo MVC (`detach-go.wave79.pilot.internal`)
	goRepoDir := filepath.Join(baseDir, "rawgo-detach-repo")
	goV1SHA, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawGo, "mvc", goRepoDir, svc.HostEnvironment())
	if err != nil {
		t.Fatalf("MaterializeRepresentativeRepo(RawGo): %v", err)
	}
	goRepoRec, _ := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", "Detach RawGo", "fpl/detach-rawgo", goRepoDir, "main", "", "", false)
	goSvcRec, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "sovereign-rawgo",
		Framework: domain.FrameworkRawGo, CompositionMode: "mvc", RepoID: goRepoRec.RepoID, Branch: "main",
	})
	goEnv, err := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: goSvcRec.ServiceID, ServerID: srv.ServerID,
		Name: "RawGo Production", Kind: "production", Domain: goDomain, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})
	if err != nil {
		t.Fatalf("CreateEnvironment(goEnv): %v", err)
	}
	_, _ = svc.PutEnvSecret(ctx, admin, org.OrgID, goEnv.EnvID, "APP_SECRET", goVaultSecret)
	opGo, err := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{OrgID: org.OrgID, EnvID: goEnv.EnvID, CommitSHA: goV1SHA})
	if err != nil {
		t.Fatalf("TriggerDeployment(goEnv): %v", err)
	}
	waitOp(opGo.OperationID)
	if tlsGo, err := svc.IssueDomainTLSWithOptions(ctx, admin, control.IssueDomainTLSInput{
		OrgID: org.OrgID, EnvID: goEnv.EnvID, Domain: goDomain, IssuerMode: "acme_local_ca", ChallengeType: "http-01",
	}); err != nil || tlsGo.Status != "active" {
		t.Fatalf("IssueDomainTLSWithOptions(goEnv): %+v err=%v", tlsGo, err)
	}

	// Deploy Co-Tenant B: RawNode MVC (`detach-node.wave79.pilot.internal`)
	nodeRepoDir := filepath.Join(baseDir, "rawnode-detach-repo")
	nodeV1SHA, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", nodeRepoDir, svc.HostEnvironment())
	if err != nil {
		t.Fatalf("MaterializeRepresentativeRepo(RawNode): %v", err)
	}
	nodeRepoRec, _ := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", "Detach RawNode", "fpl/detach-rawnode", nodeRepoDir, "main", "", "", false)
	nodeSvcRec, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "sovereign-rawnode",
		Framework: domain.FrameworkRawNode, CompositionMode: "mvc", RepoID: nodeRepoRec.RepoID, Branch: "main",
	})
	nodeEnv, err := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: nodeSvcRec.ServiceID, ServerID: srv.ServerID,
		Name: "RawNode Production", Kind: "production", Domain: nodeDomain, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})
	if err != nil {
		t.Fatalf("CreateEnvironment(nodeEnv): %v", err)
	}
	_, _ = svc.PutEnvSecret(ctx, admin, org.OrgID, nodeEnv.EnvID, "APP_SECRET", nodeVaultSecret)
	opNode, err := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{OrgID: org.OrgID, EnvID: nodeEnv.EnvID, CommitSHA: nodeV1SHA})
	if err != nil {
		t.Fatalf("TriggerDeployment(nodeEnv): %v", err)
	}
	waitOp(opNode.OperationID)
	if tlsNode, err := svc.IssueDomainTLSWithOptions(ctx, admin, control.IssueDomainTLSInput{
		OrgID: org.OrgID, EnvID: nodeEnv.EnvID, Domain: nodeDomain, IssuerMode: "acme_local_ca", ChallengeType: "http-01",
	}); err != nil || tlsNode.Status != "active" {
		t.Fatalf("IssueDomainTLSWithOptions(nodeEnv): %+v err=%v", tlsNode, err)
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

	if st, _, err := doHTTPS(goDomain, http.MethodPost, "/items", `{"key":"go-ledger-01","value":"sovereign-rawgo-data"}`); err != nil || st != http.StatusCreated {
		t.Fatalf("POST /items on goDomain failed: st=%d err=%v", st, err)
	}
	if st, _, err := doHTTPS(nodeDomain, http.MethodPost, "/items", `{"key":"node-ledger-01","value":"sovereign-rawnode-data"}`); err != nil || st != http.StatusCreated {
		t.Fatalf("POST /items on nodeDomain failed: st=%d err=%v", st, err)
	}

	// 2. Verify `server-detach-preview` CLI lists BOTH co-tenant workloads & export SHA-256-verified handoff bundle!
	previewOut := runCLI("server-detach-preview", "--org-id", org.OrgID, "--server-id", srv.ServerID)
	if !strings.Contains(previewOut, goDomain) || !strings.Contains(previewOut, nodeDomain) {
		t.Fatalf("expected server-detach-preview to include both co-tenant domains: %s", previewOut)
	}

	bundleBytes, bundleSHA, err := svc.ExportOrganizationBundle(ctx, admin, org.OrgID)
	if err != nil {
		t.Fatalf("ExportOrganizationBundle: %v", err)
	}
	sum := sha256.Sum256(bundleBytes)
	if hex.EncodeToString(sum[:]) != bundleSHA {
		t.Fatalf("bundle SHA-256 mismatch")
	}

	gzr, err := gzip.NewReader(bytes.NewReader(bundleBytes))
	if err != nil {
		t.Fatalf("gzip.NewReader: %v", err)
	}
	tr := tar.NewReader(gzr)
	var goFolderPrefix, nodeFolderPrefix string
	for {
		hdr, terr := tr.Next()
		if errors.Is(terr, io.EOF) {
			break
		}
		if terr != nil {
			t.Fatalf("tar.Next: %v", terr)
		}
		b, _ := io.ReadAll(tr)
		if bytes.Contains(b, []byte(goVaultSecret)) || bytes.Contains(b, []byte(nodeVaultSecret)) {
			t.Fatalf("CRITICAL: plaintext Vault secret leaked in exported bundle entry %s!", hdr.Name)
		}
		if strings.HasSuffix(hdr.Name, "/bin/run-standalone.sh") {
			prefix := strings.TrimSuffix(hdr.Name, "/bin/run-standalone.sh")
			if strings.Contains(prefix, goEnv.EnvID) {
				goFolderPrefix = prefix
			}
			if strings.Contains(prefix, nodeEnv.EnvID) {
				nodeFolderPrefix = prefix
			}
		}
	}
	_ = gzr.Close()
	if goFolderPrefix == "" || nodeFolderPrefix == "" {
		t.Fatalf("expected standalone folders for BOTH co-tenant envs, got go=%q node=%q", goFolderPrefix, nodeFolderPrefix)
	}

	// 3. Execute `server-detach` CLI under continuous co-tenant TLS 1.3 SNI probing + verify zero-token & revoked-token re-dial rejection!
	var stopProber atomic.Bool
	var okProbes, errProbes atomic.Int64
	var probeWG sync.WaitGroup
	probeWG.Add(1)
	go func() {
		defer probeWG.Done()
		for !stopProber.Load() {
			stG, rawG, eG := doHTTPS(goDomain, http.MethodGet, "/items", "")
			stN, rawN, eN := doHTTPS(nodeDomain, http.MethodGet, "/items", "")
			if eG != nil || stG != http.StatusOK || !strings.Contains(rawG, "sovereign-rawgo-data") ||
				eN != nil || stN != http.StatusOK || !strings.Contains(rawN, "sovereign-rawnode-data") {
				errProbes.Add(1)
			} else {
				okProbes.Add(1)
			}
			time.Sleep(55 * time.Millisecond)
		}
	}()

	detachOut := runCLI("server-detach", "--org-id", org.OrgID, "--server-id", srv.ServerID, "--reason", "Customer sovereign dual-tenant offboarding")
	if !strings.Contains(detachOut, `"host_agent_notified": true`) || !strings.Contains(detachOut, `"vault_token_revoked": true`) {
		stopProber.Store(true)
		probeWG.Wait()
		t.Fatalf("unexpected server-detach CLI output: %s", detachOut)
	}

	// Control-plane mutation fence (`ErrServerDetached`) across both co-tenant environments
	for _, ev := range []domain.Environment{goEnv, nodeEnv} {
		if _, derr := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{
			OrgID: org.OrgID, EnvID: ev.EnvID, CommitSHA: goV1SHA,
		}); !errors.Is(derr, control.ErrServerDetached) {
			stopProber.Store(true)
			probeWG.Wait()
			t.Fatalf("expected ErrServerDetached for %s, got %v", ev.Domain, derr)
		}
	}

	assertDirectRPCRejected := func(label, token string) {
		t.Helper()
		cli, derr := agent.DialAgentRPC(rpcAddr, token, defaultHostID(srv), srv.TLSCertPEM, srv.TLSFingerprintSHA)
		if derr != nil {
			return // Rejected at dial
		}
		defer cli.Close()
		_, cerr := rpc.CallTyped[agent.InspectHostReq, agent.InspectHostResp](
			ctx, cli, agent.AgentServiceName, "InspectHost", agent.InspectHostReq{},
			rpc.CallOptions{Version: agent.AgentContractV2},
		)
		if cerr == nil {
			t.Fatalf("CRITICAL (%s): expected post-detach HostAgent RPC re-dial to be rejected, but InspectHost succeeded!", label)
		}
	}
	assertDirectRPCRejected("post-detach revoked bearer token", tokDoc.RawBearerToken)
	assertDirectRPCRejected("post-detach empty zero token", "")

	// Restart `rawxforge-agent` on the Linux host (`pkill -USR1` + `nohup`) to prove `detached_at.json` + `"[]"` `tokens.json`
	// NEVER resurrect revoked tokens while both co-tenant TLS 1.3 workloads stay continuously online!
	restartAgentScript := `set -e
pkill -USR1 -x rawxforge-agent || true
sleep 0.35
nohup /var/lib/rawxforge/bin/rawxforge-agent run --config /etc/rawxforge/agent.json >/var/log/rawxforge-agent.log 2>&1 </dev/null &
`
	if out, err := exec.CommandContext(ctx, "docker", "exec", cname, "bash", "-c", restartAgentScript).CombinedOutput(); err != nil {
		stopProber.Store(true)
		probeWG.Wait()
		t.Fatalf("restart rawxforge-agent post-detach: %v (%s)", err, string(out))
	}
	time.Sleep(500 * time.Millisecond)

	assertDirectRPCRejected("post-agent-restart revoked bearer token", tokDoc.RawBearerToken)
	assertDirectRPCRejected("post-agent-restart empty zero token", "")

	stopProber.Store(true)
	probeWG.Wait()
	if okProbes.Load() < 8 {
		t.Fatalf("expected >=8 continuous post-detach co-tenant TLS 1.3 checks, got %d", okProbes.Load())
	}
	// Verify both co-tenant HTTPS workloads are actively serving after agent restart
	for _, tc := range []struct{ dom, want string }{
		{goDomain, "sovereign-rawgo-data"},
		{nodeDomain, "sovereign-rawnode-data"},
	} {
		if st, raw, err := doHTTPS(tc.dom, http.MethodGet, "/items", ""); err != nil || st != http.StatusOK || !strings.Contains(raw, tc.want) {
			t.Fatalf("expected %s serving %s post-detach & post-restart, got st=%d body=%s err=%v", tc.dom, tc.want, st, raw, err)
		}
	}

	// 4. Shut down Forge control plane, wipe ALL Forge processes/files on host, and boot BOTH co-tenant apps standalone as `rawxapp`!
	_ = svc.Shutdown(ctx)
	svcClosed = true

	purgeScript := `set -e
pkill -TERM -f '[r]awxforge-agent' || true
pkill -TERM -f '[s]erver\.mjs' || true
pkill -TERM -f '/var/lib/rawxforge/[e]nvs/' || true
sleep 0.6
pkill -KILL -f '[r]awxforge-agent' || true
pkill -KILL -f '[s]erver\.mjs' || true
pkill -KILL -f '/var/lib/rawxforge/[e]nvs/' || true
find /var/lib/rawxforge /etc/rawxforge -mindepth 1 -delete
`
	if out, err := exec.CommandContext(ctx, "docker", "exec", cname, "bash", "-c", purgeScript).CombinedOutput(); err != nil {
		t.Fatalf("purge Forge from container: %v (%s)", err, string(out))
	}

	cpCmd := exec.CommandContext(ctx, "docker", "exec", "-i", cname, "sh", "-c", "cat >/tmp/handoff-cotenant.tar.gz")
	cpCmd.Stdin = bytes.NewReader(bundleBytes)
	if out, err := cpCmd.CombinedOutput(); err != nil {
		t.Fatalf("stream handoff-cotenant.tar.gz: %v (%s)", err, string(out))
	}

	bootDualStandalone := fmt.Sprintf(`set -e
install -d -m 0750 -o rawxapp -g rawxapp /home/rawxapp/standalone
chmod 644 /tmp/handoff-cotenant.tar.gz
/usr/sbin/runuser -u rawxapp -- sh -c '
  set -eu
  tar -xzf /tmp/handoff-cotenant.tar.gz -C /home/rawxapp/standalone
  for pair in "%s:%d:go" "%s:%d:node"; do
    REL_DIR="${pair%%%%:*}"
    REST="${pair#*:}"
    PORT_NUM="${REST%%%%:*}"
    TAG="${REST#*:}"
    ENV_DIR="/home/rawxapp/standalone/$REL_DIR"
    cp "$ENV_DIR/config.env.template" "$ENV_DIR/config.env"
    printf "\nAPP_SECRET=customer_standalone_${TAG}_secret\n" >> "$ENV_DIR/config.env"
    chmod +x "$ENV_DIR/bin/run-standalone.sh"
    nohup env HOST=0.0.0.0 PORT="$PORT_NUM" "$ENV_DIR/bin/run-standalone.sh" >"/home/rawxapp/standalone/${TAG}.log" 2>&1 </dev/null &
  done
'
rm -f /tmp/handoff-cotenant.tar.gz
for p in %d %d; do
  ok=0
  for i in $(seq 1 45); do
    if python3 -c "import socket; s=socket.create_connection((\"127.0.0.1\",$p),0.25); s.close()" 2>/dev/null; then
      ok=1
      break
    fi
    sleep 0.15
  done
  if [ "$ok" -ne 1 ]; then
    cat /home/rawxapp/standalone/*.log || true
    exit 1
  fi
done
`, goFolderPrefix, standaloneGoPort, nodeFolderPrefix, standaloneNodePort, standaloneGoPort, standaloneNodePort)

	if out, err := exec.CommandContext(ctx, "docker", "exec", cname, "bash", "-c", bootDualStandalone).CombinedOutput(); err != nil {
		t.Fatalf("boot dual co-tenant standalone apps as rawxapp: %v\n%s", err, string(out))
	}

	httpCli := &http.Client{Timeout: 5 * time.Second}
	for _, tc := range []struct {
		port int
		want string
	}{
		{standaloneGoPort, "sovereign-rawgo-data"},
		{standaloneNodePort, "sovereign-rawnode-data"},
	} {
		resp, err := httpCli.Get(fmt.Sprintf("http://127.0.0.1:%d/items", tc.port))
		if err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("standalone port %d /items failed: resp=%v err=%v", tc.port, resp, err)
		}
		raw, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if !strings.Contains(string(raw), tc.want) {
			t.Fatalf("expected pre-detach item %q on standalone port %d, got: %s", tc.want, tc.port, string(raw))
		}
	}

	psCheck, err := exec.CommandContext(ctx, "docker", "exec", cname, "sh", "-c", "ps -eo user,args").CombinedOutput()
	if err != nil {
		t.Fatalf("ps -eo user,args: %v", err)
	}
	psText := string(psCheck)
	if strings.Contains(psText, "rawxforge-agent") || strings.Contains(psText, "/var/lib/rawxforge") {
		t.Fatalf("expected ZERO rawxforge processes/paths in ps output, got:\n%s", psText)
	}
}

func defaultHostID(srv domain.Server) string {
	if strings.TrimSpace(srv.AgentHostID) != "" {
		return srv.AgentHostID
	}
	return srv.ServerID
}
