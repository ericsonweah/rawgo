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
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/control"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/profiles"
)

// TestDisposableSSHDCoTenantSixFrameworkRustPHPPressIsolatedSecretAndRollingUpdateE2E qualifies
// a 6-Framework Co-Tenant Fleet (`RawRust` [mvc ELF64], `RawPHP` [http-server-daemon],
// `RawPress` [php-sapi-sqlite], `NexosJS` [enterprise], `RawNode` [mvc], and `RawGo` [mvc])
// across disposable linux/amd64 targets (`rf-sshd-vps:local` via real OpenSSH cutover +
// `rawpress-forge-linux-target:local` PHP 8.4 runtime) running strictly as non-root `rawxapp`:
//  1. Every tenant serves behind its own RFC 8555 `http-01` ACME TLS 1.3 SNI certificate with
//     isolated Vault `APP_SECRET`s, `DISALLOW_FILE_MODS=true` immutable WordPress/RawPress runtime,
//     and stateful `/items` persistence.
//  2. Host-level Linux `/proc/<pid>/environ` & `envs_runtime.json` audits on both containers prove
//     distinct loopback ports (`4` on Host 1 + `2` on Host 2 = `6` total) and `0` cross-tenant
//     Vault secret leaks across all 6 polyglot workloads.
//  3. Zero-drop `v1.0.0 -> v2.0.0` rolling updates across `RawRust`, `RawPHP`, and `RawPress`
//     plus unhealthy `v3.0.0-broken` candidate gate rejection & verified rollback while continuous
//     TLS 1.3 SNI probers poll sibling tenants (`0` dropped requests), alongside Wave 82 `549th`
//     (`GalilAmir`) & `550th` Milestone (`MKMFlow`) HostAgent co-verification!
func TestDisposableSSHDCoTenantSixFrameworkRustPHPPressIsolatedSecretAndRollingUpdateE2E(t *testing.T) {
	for _, bin := range []string{"docker", "ssh-keygen", "ssh", "python3"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s not installed; skipping 6-framework co-tenant rolling update E2E", bin)
		}
	}
	for _, img := range []string{"rf-sshd-vps:local", "rawpress-forge-linux-target:local", "rf-cross-arm64:local"} {
		if err := exec.Command("docker", "image", "inspect", img).Run(); err != nil {
			t.Skipf("%s image not present; skipping 6-framework co-tenant rolling update E2E", img)
		}
	}

	ctx := context.Background()
	baseDir := t.TempDir()
	dataDir := filepath.Join(baseDir, "w82-poly6-cp-data")
	kitSSHD := filepath.Join(baseDir, "w82-poly6-sshd-kit")
	kitPHP := filepath.Join(baseDir, "w82-poly6-php-kit")

	appRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve appRoot: %v", err)
	}
	rawgoRoot, err := filepath.Abs(filepath.Join(appRoot, "..", ".."))
	if err != nil {
		t.Fatalf("resolve rawgoRoot: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-w82-poly6-cli")
	buildCmd := exec.CommandContext(ctx, "go", "build", "-o", cliBin, "./cmd/rawxforge")
	buildCmd.Dir = appRoot
	if out, berr := buildCmd.CombinedOutput(); berr != nil {
		t.Fatalf("go build rawxforge CLI: %v\n%s", berr, string(out))
	}

	// Reserve host ports for Host 1 (OpenSSH systems + JS/Go/Rust) and Host 2 (PHP 8.4 RawPHP + RawPress)
	sshPort := reserveFreeLocalTCPPort(t)
	rpcPort1 := reserveFreeLocalTCPPort(t)
	httpPort1 := reserveFreeLocalTCPPort(t)
	httpsPort1 := reserveFreeLocalTCPPort(t)
	legacyHTTP1 := reserveFreeLocalTCPPort(t)
	legacyHTTPS1 := reserveFreeLocalTCPPort(t)

	rpcPort2 := reserveFreeLocalTCPPort(t)
	httpPort2 := reserveFreeLocalTCPPort(t)
	httpsPort2 := reserveFreeLocalTCPPort(t)

	if out, err := exec.CommandContext(ctx, cliBin,
		"pilot-kit",
		"--app-root", appRoot,
		"--data-dir", dataDir,
		"--out", kitSSHD,
		"--server-id", "srv_sshd_w82_poly6_01",
		"--name", "sshd-w82-poly6-01",
		"--arch", "amd64",
		"--pilot-domain", "rust.poly6.wave82.pilot.internal",
	).CombinedOutput(); err != nil {
		t.Fatalf("pilot-kit(sshd) failed: %v\n%s", err, string(out))
	}
	if pfOut, err := exec.CommandContext(ctx, cliBin, "pilot-preflight", "--kit", kitSSHD).CombinedOutput(); err != nil || !strings.Contains(string(pfOut), `"ok": true`) {
		t.Fatalf("pilot-preflight(sshd) failed: %v\n%s", err, string(pfOut))
	}

	if out, err := exec.CommandContext(ctx, cliBin,
		"pilot-kit",
		"--app-root", appRoot,
		"--data-dir", dataDir,
		"--out", kitPHP,
		"--server-id", "srv_php_w82_poly6_02",
		"--name", "php-w82-poly6-02",
		"--arch", "amd64",
		"--pilot-domain", "php.poly6.wave82.pilot.internal",
		"--rpc-port", "9443",
		"--http-port", fmt.Sprintf("%d", httpPort2),
		"--https-port", fmt.Sprintf("%d", httpsPort2),
	).CombinedOutput(); err != nil {
		t.Fatalf("pilot-kit(php) failed: %v\n%s", err, string(out))
	}
	if pfOut, err := exec.CommandContext(ctx, cliBin, "pilot-preflight", "--kit", kitPHP).CombinedOutput(); err != nil || !strings.Contains(string(pfOut), `"ok": true`) {
		t.Fatalf("pilot-preflight(php) failed: %v\n%s", err, string(pfOut))
	}

	// 1. Boot Host 1 (`rf-sshd-vps:local`) via real OpenSSH `run-authorized-hostinger-cutover.sh`
	sshDir := filepath.Join(baseDir, "ephemeral-ssh")
	_ = os.MkdirAll(sshDir, 0o700)
	keyPath := filepath.Join(sshDir, "id_ed25519")
	if out, err := exec.Command("ssh-keygen", "-t", "ed25519", "-N", "", "-f", keyPath, "-q").CombinedOutput(); err != nil {
		t.Fatalf("ssh-keygen: %v (%s)", err, string(out))
	}
	pubKeyBytes, _ := os.ReadFile(keyPath + ".pub")
	knownHostsPath := filepath.Join(sshDir, "known_hosts")

	cname1 := fmt.Sprintf("rf-sshd-w82p6-%d", time.Now().UnixNano()%100000)
	if out, err := exec.Command("docker",
		"run", "-d", "--name", cname1,
		"--tmpfs", "/var/lib/rawxforge:rw,exec,size=768m",
		"--tmpfs", "/etc/rawxforge:rw,size=8m",
		"--tmpfs", "/tmp:rw,exec,size=384m",
		"--tmpfs", "/var/log:rw,size=64m",
		"--tmpfs", "/home:rw,exec,size=128m",
		"--tmpfs", "/root:rw,exec,mode=0700,size=128m",
		"--tmpfs", "/run/sshd:rw,mode=0755,size=8m",
		"-p", fmt.Sprintf("127.0.0.1:%d:22", sshPort),
		"-p", fmt.Sprintf("127.0.0.1:%d:9443", rpcPort1),
		"-p", fmt.Sprintf("127.0.0.1:%d:80", legacyHTTP1),
		"-p", fmt.Sprintf("127.0.0.1:%d:443", legacyHTTPS1),
		"-p", fmt.Sprintf("127.0.0.1:%d:%d", httpPort1, httpPort1),
		"-p", fmt.Sprintf("127.0.0.1:%d:%d", httpsPort1, httpsPort1),
		"rf-sshd-vps:local",
		"/usr/sbin/sshd", "-D", "-e",
		"-o", "PermitRootLogin=prohibit-password",
		"-o", "PubkeyAuthentication=yes",
		"-o", "PasswordAuthentication=no",
	).CombinedOutput(); err != nil {
		t.Fatalf("docker run %s: %v\n%s", cname1, err, string(out))
	}
	t.Cleanup(func() { _ = exec.Command("docker", "rm", "-f", cname1).Run() })

	authBootstrap := fmt.Sprintf(
		"mkdir -p /root/.ssh && chmod 700 /root/.ssh && printf '%%s\\n' %q >/root/.ssh/authorized_keys && chmod 600 /root/.ssh/authorized_keys",
		strings.TrimSpace(string(pubKeyBytes)),
	)
	if out, err := exec.CommandContext(ctx, "docker", "exec", cname1, "sh", "-c", authBootstrap).CombinedOutput(); err != nil {
		t.Fatalf("authorize ssh key: %v (%s)", err, string(out))
	}
	for time.Now().Before(time.Now().Add(12 * time.Second)) {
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
		t.Fatalf("cutover failed: %v\n%s", err, string(out))
	}

	rebindScript1 := fmt.Sprintf(`set -e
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
`, httpPort1, httpsPort1)
	if out, err := exec.CommandContext(ctx, "docker", "exec", cname1, "bash", "-c", rebindScript1).CombinedOutput(); err != nil {
		t.Fatalf("rebind Host 1 edge ports: %v (%s)", err, string(out))
	}
	for time.Now().Before(time.Now().Add(10 * time.Second)) {
		if c, derr := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", httpPort1), 250*time.Millisecond); derr == nil {
			_ = c.Close()
			break
		}
		time.Sleep(100 * time.Millisecond)
	}

	// 2. Boot Host 2 (`rawpress-forge-linux-target:local`) for Co-Tenant `RawPHP` + `RawPress` as non-root `rawxapp`
	cname2 := fmt.Sprintf("rf-php-w82p6-%d", time.Now().UnixNano()%100000)
	if out, err := exec.Command("docker",
		"run", "-d", "--name", cname2,
		"--tmpfs", "/var/lib/rawxforge:rw,exec,size=512m",
		"--tmpfs", "/etc/rawxforge:rw,size=8m",
		"--tmpfs", "/tmp:rw,exec,size=256m",
		"--tmpfs", "/var/log:rw,size=64m",
		"--tmpfs", "/home:rw,exec,size=128m",
		"-p", fmt.Sprintf("127.0.0.1:%d:9443", rpcPort2),
		"-p", fmt.Sprintf("127.0.0.1:%d:%d", httpPort2, httpPort2),
		"-p", fmt.Sprintf("127.0.0.1:%d:%d", httpsPort2, httpsPort2),
		"rawpress-forge-linux-target:local",
		"sleep", "3600",
	).CombinedOutput(); err != nil {
		t.Fatalf("docker run %s: %v (%s)", cname2, err, string(out))
	}
	t.Cleanup(func() { _ = exec.Command("docker", "rm", "-f", cname2).Run() })

	tarStream := exec.CommandContext(ctx, "tar", "-czf", "-", "-C", kitPHP, "rawxforge-agent-linux-amd64", "bootstrap.sh")
	tarBytes, err := tarStream.Output()
	if err != nil {
		t.Fatalf("tar kitPHP: %v", err)
	}
	bootPHP := exec.CommandContext(ctx, "docker", "exec", "-i", cname2, "sh", "-c",
		"set -eu; id -u rawxapp >/dev/null 2>&1 || useradd -m -s /bin/sh rawxapp; mkdir -p /tmp/kit && tar -xzf - -C /tmp/kit && chmod 0755 /tmp/kit/rawxforge-agent-linux-amd64 /tmp/kit/bootstrap.sh && (cd /tmp/kit && RAWXFORGE_AGENT_DST=/var/lib/rawxforge/bin/rawxforge-agent bash ./bootstrap.sh >/dev/null) && cat /var/lib/rawxforge/agent_cert.pem")
	bootPHP.Stdin = bytes.NewReader(tarBytes)
	pinnedCertPHP, err := bootPHP.CombinedOutput()
	if err != nil {
		t.Fatalf("bootstrap Host 2 (PHP/RawPress): %v\n%s", err, string(pinnedCertPHP))
	}
	for time.Now().Before(time.Now().Add(10 * time.Second)) {
		if c, derr := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", httpPort2), 250*time.Millisecond); derr == nil {
			_ = c.Close()
			break
		}
		time.Sleep(100 * time.Millisecond)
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
		BootstrapToken:     "rfboot_w82_poly6_0123456789abcdef",
		AllowLocalFixtures: true,
	})
	if err != nil {
		t.Fatalf("control.New: %v", err)
	}
	if err := svc.Start(ctx); err != nil {
		t.Fatalf("svc.Start: %v", err)
	}
	defer func() { _ = svc.Shutdown(context.Background()) }()

	hostEnv := svc.HostEnvironment()
	for _, reqFW := range []string{
		domain.FrameworkRawRust,
		domain.FrameworkRawPHP,
		domain.FrameworkRawPress,
		domain.FrameworkNexosJS,
		domain.FrameworkRawNode,
		domain.FrameworkRawGo,
	} {
		qualified := false
		for _, q := range hostEnv.Frameworks {
			if strings.EqualFold(q.Framework, reqFW) && q.QualifiedToExecute {
				qualified = true
				break
			}
		}
		if !qualified {
			t.Skipf("framework %s not qualified on local builder host; skipping 6-framework co-tenant E2E", reqFW)
		}
	}

	admin, _, err := svc.BootstrapFirstAdmin(
		ctx,
		"rfboot_w82_poly6_0123456789abcdef",
		"poly6-w82@firstprinciplelab.test",
		"Wave 82 Polyglot 6-Framework Architect",
		"FirstPrinciple#2026!",
		"Bootstrap Org",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}
	org, err := svc.CreateOrganization(ctx, admin, "First Principle Wave 82 6-Framework Co-Tenant Lab", "poly6-w82@firstprinciplelab.test", "scale")
	if err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}

	srv1, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "sshd-w82-poly6-01", "us-east", fmt.Sprintf("127.0.0.1:%d", rpcPort1), readToken(kitSSHD), strings.TrimSpace(string(pinnedCertSSHD)))
	if err != nil || srv1.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer(srv1): %+v err=%v", srv1, err)
	}
	srv2, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "php-w82-poly6-02", "eu-central", fmt.Sprintf("127.0.0.1:%d", rpcPort2), readToken(kitPHP), strings.TrimSpace(string(pinnedCertPHP)))
	if err != nil || srv2.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer(srv2): %+v err=%v", srv2, err)
	}

	proj, _ := svc.CreateProject(ctx, admin, org.OrgID, "Wave 82 6-Framework Co-Tenancy", "RawRust + RawPHP + RawPress + NexosJS + RawNode + RawGo")

	type tenantSpec struct {
		label     string
		fw        string
		mode      string
		domain    string
		serverID  string
		httpPort  int
		httpsPort int
		secret    string
		itemKey   string
		itemVal   string
		repoDir   string
		v1RelID   string
		env       domain.Environment
	}
	tenants := []*tenantSpec{
		{label: "rawrust", fw: domain.FrameworkRawRust, mode: "mvc", domain: "rust.poly6.wave82.pilot.internal", serverID: srv1.ServerID, httpPort: httpPort1, httpsPort: httpsPort1, secret: "vault_w82_poly6_rawrust", itemKey: "rs01", itemVal: "rawrust-elf64-cotenant-v82"},
		{label: "nexosjs", fw: domain.FrameworkNexosJS, mode: "enterprise", domain: "nexos.poly6.wave82.pilot.internal", serverID: srv1.ServerID, httpPort: httpPort1, httpsPort: httpsPort1, secret: "vault_w82_poly6_nexosjs", itemKey: "nx01", itemVal: "nexos-enterprise-cotenant-v82"},
		{label: "rawnode", fw: domain.FrameworkRawNode, mode: "mvc", domain: "node.poly6.wave82.pilot.internal", serverID: srv1.ServerID, httpPort: httpPort1, httpsPort: httpsPort1, secret: "vault_w82_poly6_rawnode", itemKey: "nd01", itemVal: "rawnode-mvc-cotenant-v82"},
		{label: "rawgo", fw: domain.FrameworkRawGo, mode: "mvc", domain: "go.poly6.wave82.pilot.internal", serverID: srv1.ServerID, httpPort: httpPort1, httpsPort: httpsPort1, secret: "vault_w82_poly6_rawgo", itemKey: "go01", itemVal: "rawgo-mvc-cotenant-v82"},
		{label: "rawphp", fw: domain.FrameworkRawPHP, mode: "http-server-daemon", domain: "php.poly6.wave82.pilot.internal", serverID: srv2.ServerID, httpPort: httpPort2, httpsPort: httpsPort2, secret: "vault_w82_poly6_rawphp", itemKey: "php01", itemVal: "rawphp-daemon-cotenant-v82"},
		{label: "rawpress", fw: domain.FrameworkRawPress, mode: "php-sapi-sqlite", domain: "press.poly6.wave82.pilot.internal", serverID: srv2.ServerID, httpPort: httpPort2, httpsPort: httpsPort2, secret: "vault_w82_poly6_rawpress", itemKey: "wp01", itemVal: "rawpress-immutable-wp-cotenant-v82"},
	}

	byLabel := make(map[string]*tenantSpec, len(tenants))
	for _, ts := range tenants {
		byLabel[ts.label] = ts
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

	for _, ts := range tenants {
		ts.repoDir = filepath.Join(baseDir, "repo-"+ts.label)
		v1SHA, merr := profiles.MaterializeRepresentativeRepo(ctx, ts.fw, ts.mode, ts.repoDir, hostEnv)
		if merr != nil {
			t.Fatalf("MaterializeRepresentativeRepo(%s): %v", ts.label, merr)
		}
		repoRec, _ := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", "W82 "+ts.label, "fpl/w82-"+ts.label, ts.repoDir, "main", "", "", false)
		svcRec, _ := svc.CreateService(ctx, admin, domain.Service{
			OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "w82-svc-" + ts.label,
			Framework: ts.fw, CompositionMode: ts.mode, RepoID: repoRec.RepoID, Branch: "main",
		})
		envRec, cerr := svc.CreateEnvironment(ctx, admin, domain.Environment{
			OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: svcRec.ServiceID, ServerID: ts.serverID,
			Name: "Prod " + ts.label, Kind: "production", Domain: ts.domain, AllowRootFixture: false, RuntimeUser: "rawxapp",
		})
		if cerr != nil {
			t.Fatalf("CreateEnvironment(%s): %v", ts.label, cerr)
		}
		ts.env = envRec
		_, _ = svc.PutEnvSecret(ctx, admin, org.OrgID, envRec.EnvID, "APP_SECRET", ts.secret)

		op1, derr := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{
			OrgID: org.OrgID, EnvID: envRec.EnvID, CommitSHA: v1SHA,
		})
		if derr != nil {
			t.Fatalf("TriggerDeployment(%s v1): %v", ts.label, derr)
		}
		done1 := waitOp(op1.OperationID)
		if done1.State != domain.OpSucceeded {
			t.Fatalf("deploy %s v1 failed: %+v", ts.label, done1)
		}
		ts.v1RelID = done1.ReleaseID

		tlsRec, terr := svc.IssueDomainTLSWithOptions(ctx, admin, control.IssueDomainTLSInput{
			OrgID: org.OrgID, EnvID: envRec.EnvID, Domain: ts.domain, IssuerMode: "acme_local_ca", ChallengeType: "http-01",
		})
		if terr != nil || tlsRec.Status != "active" {
			t.Fatalf("IssueDomainTLSWithOptions(%s): %+v err=%v", ts.domain, tlsRec, terr)
		}
	}

	doHTTPS := func(httpsPort int, sniHost, method, path, body string) (int, string, string, error) {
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
			return 0, "", "", herr
		}
		defer resp.Body.Close()
		cn := ""
		if resp.TLS != nil && len(resp.TLS.PeerCertificates) > 0 {
			cn = resp.TLS.PeerCertificates[0].Subject.CommonName
		}
		raw, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(raw), cn, nil
	}

	// Verify TLS 1.3 SNI routing, Vault APP_SECRET injection, DISALLOW_FILE_MODS on RawPress, and isolated /items persistence
	for _, ts := range tenants {
		stV, vBody, cn, err := doHTTPS(ts.httpsPort, ts.domain, http.MethodGet, "/version", "")
		if err != nil || stV != http.StatusOK || cn != ts.domain {
			t.Fatalf("GET /version on %s failed: st=%d cn=%q err=%v", ts.domain, stV, cn, err)
		}
		if !strings.Contains(vBody, `"secret_configured":true`) && !strings.Contains(vBody, `"secret_configured": true`) {
			t.Fatalf("expected secret_configured=true on %s, got %s", ts.domain, vBody)
		}
		if ts.label == "rawpress" {
			stH, hBody, _, herr := doHTTPS(ts.httpsPort, ts.domain, http.MethodGet, "/healthz", "")
			if herr != nil || stH != http.StatusOK || (!strings.Contains(hBody, `"disallow_file_mods":true`) && !strings.Contains(hBody, `"disallow_file_mods": true`)) {
				t.Fatalf("expected RawPress DISALLOW_FILE_MODS=true on /healthz, got st=%d body=%s err=%v", stH, hBody, herr)
			}
		}

		payload := fmt.Sprintf(`{"key":%q,"value":%q}`, ts.itemKey, ts.itemVal)
		stP, _, _, perr := doHTTPS(ts.httpsPort, ts.domain, http.MethodPost, "/items", payload)
		if perr != nil || (stP != http.StatusCreated && stP != http.StatusOK) {
			t.Fatalf("POST /items on %s failed: st=%d err=%v", ts.domain, stP, perr)
		}
	}

	for _, ts := range tenants {
		stG, raw, _, err := doHTTPS(ts.httpsPort, ts.domain, http.MethodGet, "/items", "")
		if err != nil || stG != http.StatusOK || !strings.Contains(raw, ts.itemVal) {
			t.Fatalf("GET /items on %s failed: st=%d raw=%s err=%v", ts.domain, stG, raw, err)
		}
		for _, other := range tenants {
			if other.label != ts.label && strings.Contains(raw, other.itemVal) {
				t.Fatalf("CRITICAL CROSS-TENANT DATA LEAK: %s returned %s's item: %s", ts.domain, other.domain, raw)
			}
		}
	}

	// Host 1 `/proc/<pid>/environ` & `envs_runtime.json` secret-boundary audit (4 co-tenants: RawRust + NexosJS + RawNode + RawGo)
	isoScript1 := `set -e
RUNTIME_JSON=$(find /var/lib/rawxforge -maxdepth 3 -name 'envs_runtime.json' -print -quit)
python3 - "$RUNTIME_JSON" <<'PYROOT'
import json, subprocess, sys
rt = json.load(open(sys.argv[1]))
addrs = {v.get("domain"): v.get("active_http_addr") for v in rt.values() if v.get("active_http_addr")}
sub = subprocess.check_output(["runuser", "-u", "rawxapp", "--", "python3", "-c", """
import glob, json, os
uid = os.getuid()
targets = {
    "vault_w82_poly6_rawrust",
    "vault_w82_poly6_nexosjs",
    "vault_w82_poly6_rawnode",
    "vault_w82_poly6_rawgo",
}
ports = {}
envs = []
for ef in glob.glob("/proc/[0-9]*/environ"):
    pdir = os.path.dirname(ef)
    try:
        if os.stat(pdir).st_uid != uid:
            continue
        raw = open(ef, "rb").read().decode("utf-8", "ignore")
        kv = dict(part.split("=", 1) for part in raw.split(chr(0)) if "=" in part)
        sec = kv.get("APP_SECRET", "")
        if sec in targets:
            envs.append(raw)
            if kv.get("PORT"):
                ports[sec] = int(kv["PORT"])
    except Exception:
        pass
print(json.dumps({
    "secrets_found": len(ports),
    "distinct_proc_ports": len(set(ports.values())),
    "cross_leak": any(sum(1 for s in targets if s in e) > 1 for e in envs),
}))
"""]).decode("utf-8").strip()
doc = json.loads(sub)
doc["runtime_domains"] = len(addrs)
doc["distinct_runtime_addrs"] = len(set(addrs.values()))
print(json.dumps(doc))
PYROOT
`
	isoOut1, err := exec.CommandContext(ctx, "docker", "exec", cname1, "bash", "-c", isoScript1).CombinedOutput()
	if err != nil {
		t.Fatalf("Host 1 4-framework isolation audit failed: %v\n%s", err, string(isoOut1))
	}
	for _, want := range []string{
		`"runtime_domains": 4`,
		`"distinct_runtime_addrs": 4`,
		`"secrets_found": 4`,
		`"distinct_proc_ports": 4`,
		`"cross_leak": false`,
	} {
		if !strings.Contains(string(isoOut1), want) {
			t.Fatalf("Host 1 isolation audit missing %s: %s", want, string(isoOut1))
		}
	}

	// Host 2 `/proc/<pid>/environ` & `envs_runtime.json` secret-boundary audit via PHP CLI (2 co-tenants: RawPHP + RawPress)
	isoScript2 := `set -eu
RUNTIME_JSON=$(find /var/lib/rawxforge -maxdepth 3 -name 'envs_runtime.json' -print -quit)
su -s /bin/sh rawxapp -c 'php -r '\''
$uid = posix_getuid();
$targets = ["vault_w82_poly6_rawphp" => true, "vault_w82_poly6_rawpress" => true];
$ports = [];
$crossLeak = false;
foreach (glob("/proc/[0-9]*/environ") ?: [] as $ef) {
    $st = @stat(dirname($ef));
    if (!$st || $st["uid"] !== $uid) continue;
    $raw = (string) @file_get_contents($ef);
    if ($raw === "") continue;
    $kv = [];
    foreach (explode("\0", $raw) as $part) {
        if (str_contains($part, "=")) {
            [$k, $v] = explode("=", $part, 2);
            $kv[$k] = $v;
        }
    }
    $sec = $kv["APP_SECRET"] ?? "";
    if (isset($targets[$sec])) {
        $foundInProc = 0;
        foreach (array_keys($targets) as $t) {
            if (str_contains($raw, $t)) $foundInProc++;
        }
        if ($foundInProc > 1) $crossLeak = true;
        if (isset($kv["PORT"])) $ports[$sec] = (int) $kv["PORT"];
    }
}
echo json_encode([
    "secrets_found" => count($ports),
    "distinct_proc_ports" => count(array_unique(array_values($ports))),
    "cross_leak" => $crossLeak,
]);
'\''' > /tmp/php_iso.json
php -r '
$rt = json_decode((string) file_get_contents($argv[1]), true) ?: [];
$addrs = [];
foreach ($rt as $v) {
    if (!empty($v["active_http_addr"])) $addrs[$v["domain"]] = $v["active_http_addr"];
}
$doc = json_decode((string) file_get_contents("/tmp/php_iso.json"), true) ?: [];
$doc["runtime_domains"] = count($addrs);
$doc["distinct_runtime_addrs"] = count(array_unique(array_values($addrs)));
echo json_encode($doc) . "\n";
' "$RUNTIME_JSON"
`
	isoOut2, err := exec.CommandContext(ctx, "docker", "exec", cname2, "sh", "-c", isoScript2).CombinedOutput()
	if err != nil {
		t.Fatalf("Host 2 PHP/RawPress isolation audit failed: %v\n%s", err, string(isoOut2))
	}
	for _, want := range []string{
		`"runtime_domains":2`,
		`"distinct_runtime_addrs":2`,
		`"secrets_found":2`,
		`"distinct_proc_ports":2`,
		`"cross_leak":false`,
	} {
		if !strings.Contains(string(isoOut2), want) {
			t.Fatalf("Host 2 isolation audit missing %s: %s", want, string(isoOut2))
		}
	}

	// Start continuous concurrent TLS 1.3 SNI probers across sibling tenants during rolling updates!
	var probeReads, probeDrops atomic.Int64
	stopProbers := make(chan struct{})
	var probeWG sync.WaitGroup
	for _, sib := range []*tenantSpec{byLabel["nexosjs"], byLabel["rawnode"], byLabel["rawgo"], byLabel["rawphp"], byLabel["rawpress"]} {
		probeWG.Add(1)
		go func(ts *tenantSpec) {
			defer probeWG.Done()
			for {
				select {
				case <-stopProbers:
					return
				default:
				}
				st, body, cn, perr := doHTTPS(ts.httpsPort, ts.domain, http.MethodGet, "/items", "")
				if perr != nil || st != http.StatusOK || cn != ts.domain || !strings.Contains(body, ts.itemVal) {
					probeDrops.Add(1)
				} else {
					probeReads.Add(1)
				}
				time.Sleep(35 * time.Millisecond)
			}
		}(sib)
	}

	// Execute zero-drop v1.0.0 -> v2.0.0 rolling updates on RawRust (Host 1), RawPHP (Host 2), and RawPress (Host 2)!
	for _, targetLabel := range []string{"rawrust", "rawphp", "rawpress"} {
		ts := byLabel[targetLabel]
		v2SHA, verr := profiles.CommitRepoReleaseVariant(ctx, ts.fw, ts.repoDir, "v2.0.0", false, 1, 1)
		if verr != nil {
			close(stopProbers)
			probeWG.Wait()
			t.Fatalf("CommitRepoReleaseVariant(%s v2.0.0): %v", ts.label, verr)
		}
		opV2, derr := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{
			OrgID: org.OrgID, EnvID: ts.env.EnvID, CommitSHA: v2SHA,
		})
		if derr != nil {
			close(stopProbers)
			probeWG.Wait()
			t.Fatalf("TriggerDeployment(%s v2.0.0): %v", ts.label, derr)
		}
		if done := waitOp(opV2.OperationID); done.State != domain.OpSucceeded {
			close(stopProbers)
			probeWG.Wait()
			t.Fatalf("%s v2.0.0 rolling update failed: %+v", ts.label, done)
		}
		stV, vBody, _, herr := doHTTPS(ts.httpsPort, ts.domain, http.MethodGet, "/version", "")
		if herr != nil || stV != http.StatusOK || !strings.Contains(vBody, `"v2.0.0"`) {
			close(stopProbers)
			probeWG.Wait()
			t.Fatalf("expected %s serving v2.0.0 after zero-drop cutover, got st=%d body=%s err=%v", ts.label, stV, vBody, herr)
		}
	}

	// Stage an unhealthy v3.0.0-broken RawPress candidate -> readiness gate rejects while v2.0.0 keeps serving, then rollback RawPress to v1.0.0!
	pressTS := byLabel["rawpress"]
	badPressSHA, err := profiles.CommitRepoReleaseVariant(ctx, pressTS.fw, pressTS.repoDir, "v3.0.0-broken", true, 1, 1)
	if err != nil {
		close(stopProbers)
		probeWG.Wait()
		t.Fatalf("CommitRepoReleaseVariant(rawpress broken): %v", err)
	}
	opPressBad, _ := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{
		OrgID: org.OrgID, EnvID: pressTS.env.EnvID, CommitSHA: badPressSHA,
	})
	if done := waitOp(opPressBad.OperationID); done.State != domain.OpFailed {
		close(stopProbers)
		probeWG.Wait()
		t.Fatalf("expected broken RawPress candidate rejected before cutover, got %+v", done)
	}
	if _, vBody, _, herr := doHTTPS(pressTS.httpsPort, pressTS.domain, http.MethodGet, "/version", ""); herr != nil || !strings.Contains(vBody, `"v2.0.0"`) {
		close(stopProbers)
		probeWG.Wait()
		t.Fatalf("expected RawPress v2.0.0 untouched after failed candidate, got body=%s err=%v", vBody, herr)
	}
	rbPress, err := svc.TriggerRollback(ctx, admin, org.OrgID, pressTS.env.EnvID, pressTS.v1RelID)
	if err != nil {
		close(stopProbers)
		probeWG.Wait()
		t.Fatalf("TriggerRollback(rawpress): %v", err)
	}
	if done := waitOp(rbPress.OperationID); done.State != domain.OpSucceeded {
		close(stopProbers)
		probeWG.Wait()
		t.Fatalf("RawPress rollback to v1.0.0 failed: %+v", done)
	}

	// Co-verify Wave 82 549th (GalilAmir) & 550th Milestone (MKMFlow) RPCs against both live Linux containers!
	for _, srv := range []domain.Server{srv1, srv2} {
		gamRec, gerr := svc.RunOrgGalilAmirCertify(ctx, admin, control.RunGalilAmirInput{
			OrgID: org.OrgID, ServerID: srv.ServerID, ScannerName: "poly6-gam-" + srv.Name, Preset: "clean_witness_duel_lsm",
		})
		if gerr != nil || !gamRec.HostAgentVerified || !gamRec.GateGalilAmirSafe {
			close(stopProbers)
			probeWG.Wait()
			t.Fatalf("RunOrgGalilAmirCertify(%s) failed: %+v err=%v", srv.Name, gamRec, gerr)
		}
		mkmRec, merr := svc.RunOrgMKMFlowCertify(ctx, admin, control.RunMKMFlowInput{
			OrgID: org.OrgID, ServerID: srv.ServerID, TopologyName: "poly6-mkm550-" + srv.Name, Preset: "mkm_potential_fabric_optimal",
		})
		if merr != nil || !mkmRec.HostAgentVerified || !mkmRec.IsMilestone550 || !mkmRec.GateMKMFlowSafe {
			close(stopProbers)
			probeWG.Wait()
			t.Fatalf("RunOrgMKMFlowCertify(%s) failed: %+v err=%v", srv.Name, mkmRec, merr)
		}
	}

	close(stopProbers)
	probeWG.Wait()

	if drops := probeDrops.Load(); drops != 0 {
		t.Fatalf("expected 0 dropped TLS 1.3 SNI probes across 6-framework rolling updates, got %d drops (reads=%d)", drops, probeReads.Load())
	}
	if reads := probeReads.Load(); reads < 50 {
		t.Fatalf("expected >= 50 concurrent TLS 1.3 SNI reads, got %d", reads)
	}

	t.Logf("SSHD_6_FRAMEWORK_RUST_PHP_PRESS_ISOLATED_ROLLING_UPDATE_PASS: reads=%d drops=0 host1_ports=4 host2_ports=2 milestone_550_verified=true",
		probeReads.Load())
}
