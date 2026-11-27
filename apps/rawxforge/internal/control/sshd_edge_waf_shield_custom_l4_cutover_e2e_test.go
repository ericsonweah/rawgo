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

func reserveFreeLocalUDPPort(t *testing.T) int {
	t.Helper()
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve free UDP port: %v", err)
	}
	port := pc.LocalAddr().(*net.UDPAddr).Port
	_ = pc.Close()
	return port
}

// TestDisposableSSHDEdgeWAFRateLimitShieldAndCustomL4ProxyCutoverE2E verifies on a live disposable
// linux/amd64 OpenSSH target (`rf-sshd-vps:local` enrolled via `run-authorized-hostinger-cutover.sh`):
//  1. Non-root `rawxapp` deployment of multi-protocol `RawGo` (HTTP + WS + TCP + UDP) behind an
//     RFC 8555 ACME `http-01` TLS 1.3 SNI certificate.
//  2. OWASP-core Edge WAF (`ConfigureEnvEdgeWAF` in `enforce` mode) blocking SQL injection, XSS,
//     and cloud metadata SSRF (`169.254.169.254`) with `403 Forbidden` while passing clean traffic.
//  3. Edge Rate-Limit & Payload Shield (`ConfigureEnvironmentEdgeShield`) throttling rapid bursts
//     with `429 Too Many Requests` and rejecting oversized payloads with `413 Request Entity Too Large`.
//  4. Live custom L4 TCP & UDP stream forwarding (`UpsertL4StreamRoute` with dynamic `TargetAddr: ""`)
//     serving `RawGo` TCP `status` and UDP `ping` frames and atomically repointing across a
//     `v1.0.0 -> v2.0.0` release cutover without dropping listening sockets!
func TestDisposableSSHDEdgeWAFRateLimitShieldAndCustomL4ProxyCutoverE2E(t *testing.T) {
	for _, bin := range []string{"docker", "ssh-keygen", "ssh"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s not installed; skipping OpenSSH WAF/Shield/L4 E2E", bin)
		}
	}
	if err := exec.Command("docker", "image", "inspect", "rf-sshd-vps:local").Run(); err != nil {
		t.Skip("rf-sshd-vps:local image not present; skipping OpenSSH WAF/Shield/L4 E2E")
	}

	ctx := context.Background()
	baseDir := t.TempDir()
	dataDir := filepath.Join(baseDir, "waf-l4-control-data")
	kitDir := filepath.Join(baseDir, "waf-l4-kit")

	appRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve appRoot: %v", err)
	}
	rawgoRoot, err := filepath.Abs(filepath.Join(appRoot, "..", ".."))
	if err != nil {
		t.Fatalf("resolve rawgoRoot: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-wafl4-cli")
	buildCmd := exec.CommandContext(ctx, "go", "build", "-o", cliBin, "./cmd/rawxforge")
	buildCmd.Dir = appRoot
	if out, berr := buildCmd.CombinedOutput(); berr != nil {
		t.Fatalf("go build rawxforge CLI: %v\n%s", berr, string(out))
	}

	const hostID = "srv_sshd_wafl4_01"
	const appDomain = "wafl4.edge.pilot.internal"

	if out, err := exec.CommandContext(ctx, cliBin,
		"pilot-kit",
		"--app-root", appRoot,
		"--data-dir", dataDir,
		"--out", kitDir,
		"--server-id", hostID,
		"--name", "sshd-wafl4-01",
		"--arch", "amd64",
		"--pilot-domain", appDomain,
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

	cname := fmt.Sprintf("rf-sshd-wafl4-%d", time.Now().UnixNano()%100000)
	sshPort := reserveFreeLocalTCPPort(t)
	rpcPort := reserveFreeLocalTCPPort(t)
	httpPort := reserveFreeLocalTCPPort(t)
	httpsPort := reserveFreeLocalTCPPort(t)
	l4TCPPort := reserveFreeLocalTCPPort(t)
	l4UDPPort := reserveFreeLocalUDPPort(t)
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
		BootstrapToken:     "rfboot_wafl4_0123456789abcdef",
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
		"rfboot_wafl4_0123456789abcdef",
		"wafl4-ops@firstprinciplelab.test",
		"Edge WAF & L4 Architect",
		"FirstPrinciple#2026!",
		"Bootstrap Org",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}
	org, err := svc.CreateOrganization(ctx, admin, "First Principle Edge WAF & L4 Lab", "wafl4-ops@firstprinciplelab.test", "scale")
	if err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}

	srv, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "sshd-wafl4-01", "us-east", fmt.Sprintf("127.0.0.1:%d", rpcPort), tokDoc.RawBearerToken, strings.TrimSpace(string(certRaw)))
	if err != nil || srv.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer: %+v err=%v", srv, err)
	}

	repoDir := filepath.Join(baseDir, "rawgo-wafl4-repo")
	v1SHA, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawGo, "mvc", repoDir, svc.HostEnvironment())
	if err != nil {
		t.Fatalf("MaterializeRepresentativeRepo(rawgo): %v", err)
	}

	proj, _ := svc.CreateProject(ctx, admin, org.OrgID, "Edge WAF + Shield + Custom L4", "OWASP WAF + Token-Bucket Shield + Custom L4 TCP/UDP Cutover")
	repoRec, _ := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", "WAF L4 RawGo", "fpl/wafl4-rawgo", repoDir, "main", "", "", false)
	svcRec, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "wafl4-rawgo-service",
		Framework: domain.FrameworkRawGo, CompositionMode: "mvc", RepoID: repoRec.RepoID, Branch: "main",
	})
	envRec, err := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID:            org.OrgID,
		ProjectID:        proj.ProjectID,
		ServiceID:        svcRec.ServiceID,
		ServerID:         srv.ServerID,
		Name:             "Production",
		Kind:             "production",
		Domain:           appDomain,
		TCPPortRequested: true,
		UDPPortRequested: true,
		AllowRootFixture: false,
		RuntimeUser:      "rawxapp",
	})
	if err != nil {
		t.Fatalf("CreateEnvironment: %v", err)
	}

	opV1, err := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{OrgID: org.OrgID, EnvID: envRec.EnvID, CommitSHA: v1SHA})
	if err != nil {
		t.Fatalf("TriggerDeployment(v1): %v", err)
	}
	wctx, cancel := context.WithTimeout(ctx, 180*time.Second)
	doneV1, err := svc.WaitForOperation(wctx, org.OrgID, opV1.OperationID)
	cancel()
	if err != nil || doneV1.State != domain.OpSucceeded {
		t.Fatalf("v1 deploy failed: %+v err=%v", doneV1, err)
	}

	tlsRec, err := svc.IssueDomainTLSWithOptions(ctx, admin, control.IssueDomainTLSInput{
		OrgID: org.OrgID, EnvID: envRec.EnvID, Domain: appDomain, IssuerMode: "acme_local_ca", ChallengeType: "http-01",
	})
	if err != nil || tlsRec.Status != "active" {
		t.Fatalf("IssueDomainTLSWithOptions(http-01): %+v err=%v", tlsRec, err)
	}

	httpsCli := &http.Client{
		Timeout: 6 * time.Second,
		Transport: &http.Transport{
			DisableKeepAlives: true,
			TLSClientConfig: &tls.Config{
				MinVersion:         tls.VersionTLS13,
				ServerName:         appDomain,
				InsecureSkipVerify: true,
			},
		},
	}
	doHTTPS := func(method, path, body string) (int, string) {
		t.Helper()
		var rdr io.Reader
		if body != "" {
			rdr = strings.NewReader(body)
		}
		req, _ := http.NewRequestWithContext(ctx, method, fmt.Sprintf("https://127.0.0.1:%d%s", httpsPort, path), rdr)
		req.Host = appDomain
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := httpsCli.Do(req)
		if err != nil {
			t.Fatalf("HTTPS %s %s failed: %v", method, path, err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(raw)
	}

	// =========================================================================
	// 1. Configure OWASP Edge WAF (`enforce`) -> block SQLi, XSS, and SSRF!
	// =========================================================================
	if _, err := svc.ConfigureEnvEdgeWAF(ctx, admin, control.ConfigureEdgeWAFInput{
		OrgID:                  org.OrgID,
		EnvID:                  envRec.EnvID,
		Enabled:                true,
		Mode:                   "enforce",
		ParanoiaScoreThreshold: 25,
		BlockCloudMetadataSSRF: true,
	}); err != nil {
		t.Fatalf("ConfigureEnvEdgeWAF: %v", err)
	}

	if st, raw := doHTTPS(http.MethodGet, "/version", ""); st != http.StatusOK || !strings.Contains(raw, `"v1.0.0"`) {
		t.Fatalf("expected clean HTTPS /version 200 v1.0.0, got st=%d body=%s", st, raw)
	}
	for _, attackPath := range []string{
		"/items?id=1%27%20UNION%20SELECT%20password%20FROM%20users--",
		"/items?q=%3Cscript%3Ealert(document.cookie)%3C/script%3E",
		"/items?webhook=http://169.254.169.254/latest/meta-data/iam/security-credentials/",
	} {
		if st, raw := doHTTPS(http.MethodGet, attackPath, ""); st != http.StatusForbidden {
			t.Fatalf("expected Edge WAF 403 Forbidden for %s, got st=%d body=%s", attackPath, st, raw)
		}
	}

	// =========================================================================
	// 2. Configure Edge Rate-Limit & Payload Shield -> 429 burst + 413 body cap!
	// =========================================================================
	if _, err := svc.ConfigureEnvironmentEdgeShield(ctx, admin, control.ConfigureEdgeShieldInput{
		OrgID:          org.OrgID,
		EnvID:          envRec.EnvID,
		Enabled:        true,
		RequestsPerSec: 1.0,
		Burst:          2,
		MaxBodyBytes:   1024,
	}); err != nil {
		t.Fatalf("ConfigureEnvironmentEdgeShield(tight): %v", err)
	}

	saw200 := 0
	saw429 := 0
	for i := 0; i < 10; i++ {
		st, _ := doHTTPS(http.MethodGet, "/healthz", "")
		if st == http.StatusOK {
			saw200++
		} else if st == http.StatusTooManyRequests {
			saw429++
		}
	}
	if saw200 < 1 || saw429 < 1 {
		t.Fatalf("expected Edge Shield burst rate-limiter to serve both 200 and 429, got 200=%d 429=%d", saw200, saw429)
	}

	// Raise RPS ceiling while keeping MaxBodyBytes=1024 enforced so rollout probes aren't throttled
	if _, err := svc.ConfigureEnvironmentEdgeShield(ctx, admin, control.ConfigureEdgeShieldInput{
		OrgID:          org.OrgID,
		EnvID:          envRec.EnvID,
		Enabled:        true,
		RequestsPerSec: 250.0,
		Burst:          500,
		MaxBodyBytes:   1024,
	}); err != nil {
		t.Fatalf("ConfigureEnvironmentEdgeShield(steady): %v", err)
	}
	bigPayload := `{"key":"oversized","value":"` + strings.Repeat("X", 2048) + `"}`
	if st, raw := doHTTPS(http.MethodPost, "/items", bigPayload); st != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected Edge Shield 413 Request Entity Too Large on >1024B body, got st=%d body=%s", st, raw)
	}

	// =========================================================================
	// 3. Bind Custom L4 TCP & UDP Routes (Dynamic TargetAddr: "") & Verify v1.0.0
	// =========================================================================
	tcpRoute, err := svc.UpsertL4StreamRoute(ctx, admin, control.UpsertL4StreamRouteInput{
		OrgID:      org.OrgID,
		EnvID:      envRec.EnvID,
		ServerID:   srv.ServerID,
		Name:       "custom-rawgo-tcp-stream",
		Protocol:   "tcp",
		ListenAddr: fmt.Sprintf("0.0.0.0:%d", l4TCPPort),
		TargetAddr: "",
	})
	if err != nil {
		t.Fatalf("UpsertL4StreamRoute(tcp): %v", err)
	}
	udpRoute, err := svc.UpsertL4StreamRoute(ctx, admin, control.UpsertL4StreamRouteInput{
		OrgID:      org.OrgID,
		EnvID:      envRec.EnvID,
		ServerID:   srv.ServerID,
		Name:       "custom-rawgo-udp-stream",
		Protocol:   "udp",
		ListenAddr: fmt.Sprintf("0.0.0.0:%d", l4UDPPort),
		TargetAddr: "",
	})
	if err != nil {
		t.Fatalf("UpsertL4StreamRoute(udp): %v", err)
	}
	if tcpRoute.RouteID == "" || udpRoute.RouteID == "" {
		t.Fatalf("expected non-empty L4 route IDs: tcp=%+v udp=%+v", tcpRoute, udpRoute)
	}

	assertCustomL4Release := func(wantRelease string) {
		t.Helper()
		tcpCfg := rawtcp.DefaultClientConfig(fmt.Sprintf("127.0.0.1:%d", l4TCPPort))
		tcpCfg.AllowInsecurePlaintext = true
		tcpCli, terr := rawtcp.NewClient(tcpCfg)
		if terr != nil {
			t.Fatalf("rawtcp.NewClient: %v", terr)
		}
		var tcpOut map[string]any
		tcpRes, terr := tcpCli.CallJSON(ctx, "status", map[string]string{}, &tcpOut)
		_ = tcpCli.Close()
		if terr != nil || tcpRes.Status != 200 || fmt.Sprint(tcpOut["release"]) != wantRelease {
			t.Fatalf("expected custom L4 TCP release=%s, got status=%v out=%+v err=%v", wantRelease, tcpRes, tcpOut, terr)
		}

		udpCli, uerr := rawudp.NewClient(rawudp.DefaultClientConfig(fmt.Sprintf("127.0.0.1:%d", l4UDPPort)))
		if uerr != nil {
			t.Fatalf("rawudp.NewClient: %v", uerr)
		}
		var udpOut map[string]any
		udpRes, uerr := udpCli.CallJSON(ctx, "ping", map[string]string{}, &udpOut)
		_ = udpCli.Close()
		if uerr != nil || udpRes.StatusCode != 200 || fmt.Sprint(udpOut["release"]) != wantRelease {
			t.Fatalf("expected custom L4 UDP release=%s, got res=%+v out=%+v err=%v", wantRelease, udpRes, udpOut, uerr)
		}
	}

	assertCustomL4Release("v1.0.0")

	// =========================================================================
	// 4. Cut over RawGo v1.0.0 -> v2.0.0 & verify WAF + Shield + Custom L4 TCP/UDP!
	// =========================================================================
	v2SHA, err := profiles.CommitRepoReleaseVariant(ctx, domain.FrameworkRawGo, repoDir, "v2.0.0", false, 1, 1)
	if err != nil {
		t.Fatalf("CommitRepoReleaseVariant(rawgo v2): %v", err)
	}
	opV2, err := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{OrgID: org.OrgID, EnvID: envRec.EnvID, CommitSHA: v2SHA})
	if err != nil {
		t.Fatalf("TriggerDeployment(v2): %v", err)
	}
	wctx2, cancel2 := context.WithTimeout(ctx, 180*time.Second)
	doneV2, err := svc.WaitForOperation(wctx2, org.OrgID, opV2.OperationID)
	cancel2()
	if err != nil || doneV2.State != domain.OpSucceeded {
		t.Fatalf("v2 deploy failed: %+v err=%v", doneV2, err)
	}

	if st, raw := doHTTPS(http.MethodGet, "/version", ""); st != http.StatusOK || !strings.Contains(raw, `"v2.0.0"`) {
		t.Fatalf("expected HTTPS /version v2.0.0 after cutover, got st=%d body=%s", st, raw)
	}
	// Custom L4 TCP & UDP listeners must atomically repoint to v2.0.0 without dropping or re-adding routes!
	assertCustomL4Release("v2.0.0")

	// WAF + Shield must remain active across the v2.0.0 cutover!
	if st, _ := doHTTPS(http.MethodGet, "/items?id=1%27%20OR%20%271%27=%271", ""); st != http.StatusForbidden {
		t.Fatalf("expected Edge WAF 403 Forbidden after v2.0.0 cutover, got %d", st)
	}
	if st, _ := doHTTPS(http.MethodPost, "/items", bigPayload); st != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected Edge Shield 413 after v2.0.0 cutover, got %d", st)
	}
}
