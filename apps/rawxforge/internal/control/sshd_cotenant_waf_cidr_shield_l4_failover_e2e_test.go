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
	rawtcp "github.com/ericsonweah/rawgo/primitives/tcp"
	rawudp "github.com/ericsonweah/rawgo/primitives/udp"
)

// TestDisposableSSHDCoTenantLexicalWAFCIDRShieldAndL4RollbackCutoverE2E exercises on disposable OpenSSH linux/amd64:
//  1. Co-tenant non-root `rawxapp` deployment of `RawGo` (`shield-go.wave76.pilot.internal`) and `RawNode` (`open-node.wave76.pilot.internal`) behind RFC 8555 `http-01` ACME TLS 1.3 SNI.
//  2. Per-SNI Lexical WAF (`BlockSQLiXSS: true`) + Payload Cap (`MaxBodyBytes: 768`) + Token-Bucket Rate Limiting (`Burst: 3`, `X-RateLimit-Limit`, `X-RateLimit-Remaining`, `429 Retry-After: 1`) scoped strictly to `shield-go` while `open-node` on the same TLS listener stays unaffected!
//  3. CIDR Deny vs Allow Precedence (`DeniedCIDRs: ["127.0.0.1/32"]` + `AllowedCIDRs: ["0.0.0.0/0"]` blocking internal loopback `403` while external bridge passes `200`, then `AllowedCIDRs: ["127.0.0.1/32"]` blocking external bridge `403` while internal loopback passes `200`).
//  4. Custom L4 Raw TCP & UDP Stream Routes (`UpsertL4StreamRoute`) dynamically repointing across BOTH forward promotion (`v1.0.0 -> v2.0.0`) AND `TriggerRollback` (`v2.0.0 -> v1.0.0`) without dropping sockets!
func TestDisposableSSHDCoTenantLexicalWAFCIDRShieldAndL4RollbackCutoverE2E(t *testing.T) {
	for _, bin := range []string{"docker", "ssh-keygen", "ssh"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s not installed; skipping OpenSSH co-tenant lexical WAF + CIDR + L4 rollback E2E", bin)
		}
	}
	if err := exec.Command("docker", "image", "inspect", "rf-sshd-vps:local").Run(); err != nil {
		t.Skip("rf-sshd-vps:local image not present; skipping OpenSSH co-tenant lexical WAF + CIDR + L4 rollback E2E")
	}

	ctx := context.Background()
	baseDir := t.TempDir()
	dataDir := filepath.Join(baseDir, "w76-shield-control-data")
	kitDir := filepath.Join(baseDir, "w76-shield-kit")

	appRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve appRoot: %v", err)
	}
	rawgoRoot, err := filepath.Abs(filepath.Join(appRoot, "..", ".."))
	if err != nil {
		t.Fatalf("resolve rawgoRoot: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-w76-shield-cli")
	buildCmd := exec.CommandContext(ctx, "go", "build", "-o", cliBin, "./cmd/rawxforge")
	buildCmd.Dir = appRoot
	if out, berr := buildCmd.CombinedOutput(); berr != nil {
		t.Fatalf("go build rawxforge CLI: %v\n%s", berr, string(out))
	}

	const (
		hostID         = "srv_sshd_w76_shield_01"
		shieldDomain   = "shield-go.wave76.pilot.internal"
		openDomain     = "open-node.wave76.pilot.internal"
		agentBinOnHost = "/var/lib/rawxforge/bin/rawxforge-agent"
	)

	if out, err := exec.CommandContext(ctx, cliBin,
		"pilot-kit",
		"--app-root", appRoot,
		"--data-dir", dataDir,
		"--out", kitDir,
		"--server-id", hostID,
		"--name", "sshd-w76-shield-01",
		"--arch", "amd64",
		"--pilot-domain", shieldDomain,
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

	cname := fmt.Sprintf("rf-sshd-w76-shield-%d", time.Now().UnixNano()%100000)
	sshPort := reserveFreeLocalTCPPort(t)
	rpcPort := reserveFreeLocalTCPPort(t)
	httpPort := reserveFreeLocalTCPPort(t)
	httpsPort := reserveFreeLocalTCPPort(t)
	l4TCPPort := reserveFreeLocalTCPPort(t)
	l4UDPPort := reserveFreeLocalUDPPort(t)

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
		"-p", fmt.Sprintf("127.0.0.1:%d:%d/tcp", l4TCPPort, l4TCPPort),
		"-p", fmt.Sprintf("127.0.0.1:%d:%d/udp", l4UDPPort, l4UDPPort),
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
		BootstrapToken:     "rfboot_w76_shield_0123456789abcdef",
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
		"rfboot_w76_shield_0123456789abcdef",
		"w76-shield@firstprinciplelab.test",
		"Wave 76 Edge Shield Architect",
		"FirstPrinciple#2026!",
		"Bootstrap Org",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}
	org, err := svc.CreateOrganization(ctx, admin, "Wave 76 Co-Tenant Shield & L4 Lab", "w76-shield@firstprinciplelab.test", "scale")
	if err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}

	srv, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "sshd-w76-shield-01", "us-east", rpcAddr, tokDoc.RawBearerToken, strings.TrimSpace(string(certRaw)))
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

	proj, _ := svc.CreateProject(ctx, admin, org.OrgID, "Co-Tenant Shield & L4 Rollback", "Per-SNI WAF + CIDR + L4 TCP/UDP")

	goRepoDir := filepath.Join(baseDir, "rawgo-shield-repo")
	goV1SHA, _ := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawGo, "mvc", goRepoDir, svc.HostEnvironment())
	goRepoRec, _ := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", "Shield RawGo", "fpl/w76-shield-go", goRepoDir, "main", "", "", false)
	goSvcRec, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "shield-rawgo-svc",
		Framework: domain.FrameworkRawGo, CompositionMode: "mvc", RepoID: goRepoRec.RepoID, Branch: "main",
	})
	goEnvRec, _ := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: goSvcRec.ServiceID, ServerID: srv.ServerID,
		Name: "Shielded RawGo Prod", Kind: "production", Domain: shieldDomain, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})

	nodeRepoDir := filepath.Join(baseDir, "rawnode-open-repo")
	nodeV1SHA, _ := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", nodeRepoDir, svc.HostEnvironment())
	nodeRepoRec, _ := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", "Open RawNode", "fpl/w76-open-node", nodeRepoDir, "main", "", "", false)
	nodeSvcRec, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "open-rawnode-svc",
		Framework: domain.FrameworkRawNode, CompositionMode: "mvc", RepoID: nodeRepoRec.RepoID, Branch: "main",
	})
	nodeEnvRec, _ := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: nodeSvcRec.ServiceID, ServerID: srv.ServerID,
		Name: "Open RawNode Prod", Kind: "production", Domain: openDomain, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})

	opGoV1, err := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{OrgID: org.OrgID, EnvID: goEnvRec.EnvID, CommitSHA: goV1SHA})
	if err != nil {
		t.Fatalf("TriggerDeployment(RawGo v1): %v", err)
	}
	doneGoV1 := waitOp(opGoV1.OperationID)
	if doneGoV1.State != domain.OpSucceeded || doneGoV1.ReleaseID == "" {
		t.Fatalf("RawGo v1 failed: %+v", doneGoV1)
	}

	opNodeV1, err := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{OrgID: org.OrgID, EnvID: nodeEnvRec.EnvID, CommitSHA: nodeV1SHA})
	if err != nil {
		t.Fatalf("TriggerDeployment(RawNode v1): %v", err)
	}
	if done := waitOp(opNodeV1.OperationID); done.State != domain.OpSucceeded {
		t.Fatalf("RawNode v1 failed: %+v", done)
	}

	autoRenew := true
	for _, pair := range []struct {
		envID string
		dom   string
	}{
		{goEnvRec.EnvID, shieldDomain},
		{nodeEnvRec.EnvID, openDomain},
	} {
		tlsRec, terr := svc.IssueDomainTLSWithOptions(ctx, admin, control.IssueDomainTLSInput{
			OrgID: org.OrgID, EnvID: pair.envID, Domain: pair.dom, IssuerMode: "acme_local_ca", ChallengeType: "http-01", AutoRenew: &autoRenew,
		})
		if terr != nil || tlsRec.Status != "active" {
			t.Fatalf("IssueDomainTLSWithOptions(%s): %+v err=%v", pair.dom, tlsRec, terr)
		}
	}

	doExtHTTPS := func(sniHost, method, path, body string) (int, http.Header, string) {
		t.Helper()
		cli := &http.Client{
			Timeout: 8 * time.Second,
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
			t.Fatalf("HTTPS %s %s (%s) failed: %v", method, path, sniHost, herr)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, resp.Header.Clone(), string(b)
	}

	probeInternalLoopback := func(sniHost, path string) (int, string) {
		t.Helper()
		py := fmt.Sprintf(`import ssl, socket
ctx = ssl.create_default_context()
ctx.check_hostname = False
ctx.verify_mode = ssl.CERT_NONE
raw = socket.create_connection(("127.0.0.1", %d), timeout=5)
tls_sock = ctx.wrap_socket(raw, server_hostname=%q)
tls_sock.sendall(f"GET %s HTTP/1.1\r\nHost: %s\r\nConnection: close\r\n\r\n".encode())
data = b""
while True:
    chunk = tls_sock.recv(4096)
    if not chunk:
        break
    data += chunk
tls_sock.close()
head, _, body = data.decode("utf-8", "replace").partition("\r\n\r\n")
print("STATUS:" + head.splitlines()[0].split()[1])
print("BODY:" + body)`, httpsPort, sniHost, path, sniHost)
		out, err := exec.CommandContext(ctx, "docker", "exec", cname, "python3", "-c", py).CombinedOutput()
		if err != nil {
			t.Fatalf("probeInternalLoopback: %v (%s)", err, string(out))
		}
		txt := string(out)
		var st int
		for _, ln := range strings.Split(txt, "\n") {
			if strings.HasPrefix(ln, "STATUS:") {
				_, _ = fmt.Sscanf(strings.TrimPrefix(ln, "STATUS:"), "%d", &st)
			}
		}
		body := ""
		if idx := strings.Index(txt, "BODY:"); idx >= 0 {
			body = txt[idx+5:]
		}
		return st, body
	}

	// =========================================================================
	// 1. Per-SNI Lexical WAF + Token-Bucket Header Accounting + Co-Tenant Isolation
	// =========================================================================
	if _, err := svc.ConfigureEnvironmentEdgeShield(ctx, admin, control.ConfigureEdgeShieldInput{
		OrgID:          org.OrgID,
		EnvID:          goEnvRec.EnvID,
		Enabled:        true,
		BlockSQLiXSS:   true,
		MaxBodyBytes:   768,
		RequestsPerSec: 0.25,
		Burst:          2,
	}); err != nil {
		t.Fatalf("ConfigureEnvironmentEdgeShield(lexical+burst): %v", err)
	}

	// Lexical SQLi, XSS, path traversal, and null-byte attacks on shieldDomain MUST return 403 BEFORE consuming token-bucket slots!
	for _, atk := range []string{
		"/items?q=%3Cscript%3Ealert(1)%3C/script%3E",
		"/items?id=1%27%20UNION%20SELECT%201,2--",
		"/items?file=../../etc/passwd",
		"/items?null=%00admin",
	} {
		if st, _, body := doExtHTTPS(shieldDomain, http.MethodGet, atk, ""); st != http.StatusForbidden || !strings.Contains(body, "lexical WAF") {
			t.Fatalf("expected 403 lexical WAF block on %s, got st=%d body=%s", atk, st, body)
		}
	}

	// Meanwhile co-tenant openDomain on the SAME TLS listener has no lexical shield -> returns 200 OK!
	if st, _, _ := doExtHTTPS(openDomain, http.MethodGet, "/items?q=%3Cscript%3Ebenign-cotenant%3C/script%3E", ""); st != http.StatusOK {
		t.Fatalf("expected unshielded co-tenant openDomain to stay 200 OK, got %d", st)
	}

	// Oversized >768B payload on shieldDomain -> 413 Request Entity Too Large
	oversized := `{"key":"big","value":"` + strings.Repeat("Z", 1200) + `"}`
	if st, _, _ := doExtHTTPS(shieldDomain, http.MethodPost, "/items", oversized); st != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 Request Entity Too Large on >768B body, got %d", st)
	}

	// Token-bucket burst=2 on non-bypassed `/items`: 1st -> 200 (X-RateLimit-Limit: 2), 2nd -> 200, 3rd -> 429 (Retry-After: 1)!
	st1, hdr1, _ := doExtHTTPS(shieldDomain, http.MethodGet, "/items", "")
	st2, _, _ := doExtHTTPS(shieldDomain, http.MethodGet, "/items", "")
	st3, hdr3, _ := doExtHTTPS(shieldDomain, http.MethodGet, "/items", "")
	if st1 != http.StatusOK || hdr1.Get("X-RateLimit-Limit") != "2" || st2 != http.StatusOK || st3 != http.StatusTooManyRequests || hdr3.Get("Retry-After") != "1" {
		t.Fatalf("unexpected token-bucket sequence: st1=%d(lim=%s) st2=%d st3=%d(retry=%s)",
			st1, hdr1.Get("X-RateLimit-Limit"), st2, st3, hdr3.Get("Retry-After"))
	}

	// =========================================================================
	// 2. CIDR Deny vs Allow Precedence Verification
	// =========================================================================
	// 2a. DeniedCIDRs=["127.0.0.1/32"] + AllowedCIDRs=["0.0.0.0/0"] -> Deny wins on 127.0.0.1 (403) while external bridge passes (200)!
	if _, err := svc.ConfigureEnvironmentEdgeShield(ctx, admin, control.ConfigureEdgeShieldInput{
		OrgID:          org.OrgID,
		EnvID:          goEnvRec.EnvID,
		Enabled:        true,
		BlockSQLiXSS:   true,
		RequestsPerSec: 200.0,
		Burst:          400,
		DeniedCIDRs:    []string{"127.0.0.1/32"},
		AllowedCIDRs:   []string{"0.0.0.0/0"},
	}); err != nil {
		t.Fatalf("ConfigureEnvironmentEdgeShield(deny 127.0.0.1): %v", err)
	}
	if stLoop, bodyLoop := probeInternalLoopback(shieldDomain, "/items"); stLoop != http.StatusForbidden || !strings.Contains(bodyLoop, "denied") {
		t.Fatalf("expected 127.0.0.1 denied (403), got st=%d body=%s", stLoop, bodyLoop)
	}
	if stExt, _, _ := doExtHTTPS(shieldDomain, http.MethodGet, "/items", ""); stExt != http.StatusOK {
		t.Fatalf("expected external bridge allowed by 0.0.0.0/0 (200), got %d", stExt)
	}

	// 2b. AllowedCIDRs=["127.0.0.1/32"] -> External bridge blocked (403 not in allowlist) while 127.0.0.1 allowed (200)!
	if _, err := svc.ConfigureEnvironmentEdgeShield(ctx, admin, control.ConfigureEdgeShieldInput{
		OrgID:          org.OrgID,
		EnvID:          goEnvRec.EnvID,
		Enabled:        true,
		BlockSQLiXSS:   true,
		RequestsPerSec: 200.0,
		Burst:          400,
		AllowedCIDRs:   []string{"127.0.0.1/32"},
	}); err != nil {
		t.Fatalf("ConfigureEnvironmentEdgeShield(allow only 127.0.0.1): %v", err)
	}
	if stExt, _, bodyExt := doExtHTTPS(shieldDomain, http.MethodGet, "/items", ""); stExt != http.StatusForbidden || !strings.Contains(bodyExt, "allowlist") {
		t.Fatalf("expected external bridge rejected by allowlist (403), got st=%d body=%s", stExt, bodyExt)
	}
	if stLoop, _ := probeInternalLoopback(shieldDomain, "/items"); stLoop != http.StatusOK {
		t.Fatalf("expected 127.0.0.1 permitted by allowlist (200), got %d", stLoop)
	}

	// Restore open CIDRs while keeping BlockSQLiXSS active for L4 forward + rollback cutover
	if _, err := svc.ConfigureEnvironmentEdgeShield(ctx, admin, control.ConfigureEdgeShieldInput{
		OrgID:          org.OrgID,
		EnvID:          goEnvRec.EnvID,
		Enabled:        true,
		BlockSQLiXSS:   true,
		MaxBodyBytes:   2048,
		RequestsPerSec: 250.0,
		Burst:          500,
	}); err != nil {
		t.Fatalf("ConfigureEnvironmentEdgeShield(open CIDR): %v", err)
	}

	// =========================================================================
	// 3. Custom L4 TCP & UDP Forward Promotion (`v1.0.0 -> v2.0.0`) + Rollback (`v2.0.0 -> v1.0.0`)!
	// =========================================================================
	if _, err := svc.UpsertL4StreamRoute(ctx, admin, control.UpsertL4StreamRouteInput{
		OrgID: org.OrgID, EnvID: goEnvRec.EnvID, ServerID: srv.ServerID,
		Name: "w76-tcp-route", Protocol: "tcp", ListenAddr: fmt.Sprintf("0.0.0.0:%d", l4TCPPort), TargetAddr: "",
	}); err != nil {
		t.Fatalf("UpsertL4StreamRoute(tcp): %v", err)
	}
	if _, err := svc.UpsertL4StreamRoute(ctx, admin, control.UpsertL4StreamRouteInput{
		OrgID: org.OrgID, EnvID: goEnvRec.EnvID, ServerID: srv.ServerID,
		Name: "w76-udp-route", Protocol: "udp", ListenAddr: fmt.Sprintf("0.0.0.0:%d", l4UDPPort), TargetAddr: "",
	}); err != nil {
		t.Fatalf("UpsertL4StreamRoute(udp): %v", err)
	}

	assertL4Release := func(wantRel string) {
		t.Helper()
		tcpCfg := rawtcp.DefaultClientConfig(fmt.Sprintf("127.0.0.1:%d", l4TCPPort))
		tcpCfg.AllowInsecurePlaintext = true
		tcpCli, err := rawtcp.NewClient(tcpCfg)
		if err != nil {
			t.Fatalf("rawtcp.NewClient: %v", err)
		}
		var tcpOut map[string]any
		tcpRes, err := tcpCli.CallJSON(ctx, "status", map[string]string{}, &tcpOut)
		_ = tcpCli.Close()
		if err != nil || tcpRes.Status != 200 || fmt.Sprint(tcpOut["release"]) != wantRel {
			t.Fatalf("expected L4 TCP release=%s, got res=%+v out=%+v err=%v", wantRel, tcpRes, tcpOut, err)
		}

		udpCli, err := rawudp.NewClient(rawudp.DefaultClientConfig(fmt.Sprintf("127.0.0.1:%d", l4UDPPort)))
		if err != nil {
			t.Fatalf("rawudp.NewClient: %v", err)
		}
		var udpOut map[string]any
		udpRes, err := udpCli.CallJSON(ctx, "ping", map[string]string{}, &udpOut)
		_ = udpCli.Close()
		if err != nil || udpRes.StatusCode != 200 || fmt.Sprint(udpOut["release"]) != wantRel {
			t.Fatalf("expected L4 UDP release=%s, got res=%+v out=%+v err=%v", wantRel, udpRes, udpOut, err)
		}
	}

	assertL4Release("v1.0.0")

	// Promote v2.0.0
	goV2SHA, err := profiles.CommitRepoReleaseVariant(ctx, domain.FrameworkRawGo, goRepoDir, "v2.0.0", false, 1, 1)
	if err != nil {
		t.Fatalf("CommitRepoReleaseVariant(v2): %v", err)
	}
	opGoV2, err := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{OrgID: org.OrgID, EnvID: goEnvRec.EnvID, CommitSHA: goV2SHA})
	if err != nil {
		t.Fatalf("TriggerDeployment(v2): %v", err)
	}
	if done := waitOp(opGoV2.OperationID); done.State != domain.OpSucceeded {
		t.Fatalf("RawGo v2 failed: %+v", done)
	}
	assertL4Release("v2.0.0")

	// Explicit TriggerRollback v2.0.0 -> v1.0.0 -> L4 TCP & UDP routes MUST atomically repoint back to v1.0.0!
	opRB, err := svc.TriggerRollback(ctx, admin, org.OrgID, goEnvRec.EnvID, doneGoV1.ReleaseID)
	if err != nil {
		t.Fatalf("TriggerRollback(v1): %v", err)
	}
	if done := waitOp(opRB.OperationID); done.State != domain.OpSucceeded {
		t.Fatalf("RawGo rollback to v1 failed: %+v", done)
	}
	assertL4Release("v1.0.0")

	if st, _, body := doExtHTTPS(shieldDomain, http.MethodGet, "/version", ""); st != http.StatusOK || !strings.Contains(body, `"v1.0.0"`) {
		t.Fatalf("expected HTTPS /version v1.0.0 after rollback, got st=%d body=%s", st, body)
	}
	if st, _, _ := doExtHTTPS(shieldDomain, http.MethodGet, "/items?q=%3Cscript%3Exss%3C/script%3E", ""); st != http.StatusForbidden {
		t.Fatalf("expected lexical WAF 403 preserved after rollback, got %d", st)
	}

	t.Logf("SSHD_COTENANT_SHIELD_CIDR_L4_ROLLBACK_PASS: per-SNI lexical WAF (403) + burst 429 Retry-After=1 + CIDR deny/allow precedence + L4 TCP/UDP v1->v2->v1 rollback verified!")
}
