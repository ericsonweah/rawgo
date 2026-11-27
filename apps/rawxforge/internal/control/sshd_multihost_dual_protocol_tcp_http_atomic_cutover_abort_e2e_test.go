package control_test

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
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

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/agent"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/control"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/profiles"
	"github.com/ericsonweah/rawgo/primitives/rpc"
)

// TestDisposableSSHDMultiHostDualProtocolTCPAndHTTPAtomicCutoverAndUnhealthyPortAbortE2E
// exercises live zero-downtime L4 TCP + HTTP/TLS 1.3 SNI dual-protocol coordinated cutover
// and unhealthy-port atomic abort across TWO independent linux/amd64 OpenSSH containers (`rf-sshd-vps:local`):
//  1. Enrolls Host Alpha (`RawNode` v1.0.0 + L4 TCP origin `ORIGIN=alpha-v1.0.0`) and Host Beta
//     (`RawNode` v2.0.0 + L4 TCP origin `ORIGIN=beta-v2.0.0` + steady co-tenant `NexosJs` v1.0.0)
//     behind RFC 8555 `http-01` ACME TLS 1.3 SNI and HostAgent's L4 `tcp_listen` edge forwarder.
//  2. Establishes dual-protocol baseline on Host Alpha (`20/20` TLS 1.3 SNI `/version` = `v1.0.0`
//     AND `20/20` L4 TCP edge probes = `ORIGIN=alpha-v1.0.0`).
//  3. Attempts dual-protocol cutover with an unhealthy/closed candidate TCP port while HTTP v2.0.0 is healthy ->
//     proves `DUAL_PROTOCOL_ABORTED_UNHEALTHY_PORT` (`CandidateHTTPReady=true`, `CandidateTCPReady=false`,
//     `Committed=false`) with ZERO split-brain (`20/20` HTTP AND `20/20` TCP remain on Host Alpha v1.0.0!).
//  4. Attempts dual-protocol cutover with HTTP `/healthz` returning `503` (Chaos GameDay fault) while candidate
//     TCP is healthy -> proves `DUAL_PROTOCOL_ABORTED_UNHEALTHY_PORT` (`CandidateHTTPReady=false`,
//     `CandidateTCPReady=true`, `Committed=false`) with ZERO split-brain!
//  5. Clears the fault and executes clean atomic cutover (`DUAL_PROTOCOL_CUTOVER_COMMITTED`), proving
//     `20/20` TLS 1.3 SNI `/version` = `v2.0.0` AND `20/20` L4 TCP = `ORIGIN=beta-v2.0.0` simultaneously,
//     co-verifies Wave 98 `MyersBitVector` (613th) & `WeintraubCycle` (614th) HostAgent RPCs on BOTH hosts,
//     and records `0` TLS 1.3 SNI or L4 TCP drops across the entire run!
func TestDisposableSSHDMultiHostDualProtocolTCPAndHTTPAtomicCutoverAndUnhealthyPortAbortE2E(t *testing.T) {
	for _, bin := range []string{"docker", "ssh-keygen", "ssh", "python3", "git"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s not installed; skipping Multi-Host Dual-Protocol TCP+HTTP Cutover E2E", bin)
		}
	}
	if err := exec.Command("docker", "image", "inspect", "rf-sshd-vps:local").Run(); err != nil {
		t.Skip("rf-sshd-vps:local image not present; skipping Multi-Host Dual-Protocol TCP+HTTP Cutover E2E")
	}

	ctx := context.Background()
	baseDir := t.TempDir()
	dataDir := filepath.Join(baseDir, "w98-dual-cp")
	kitAlpha := filepath.Join(baseDir, "w98-dual-kit-alpha")
	kitBeta := filepath.Join(baseDir, "w98-dual-kit-beta")

	appRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve appRoot: %v", err)
	}
	rawgoRoot, err := filepath.Abs(filepath.Join(appRoot, "..", ".."))
	if err != nil {
		t.Fatalf("resolve rawgoRoot: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-w98-dual-cli")
	buildCmd := exec.CommandContext(ctx, "go", "build", "-o", cliBin, "./cmd/rawxforge")
	buildCmd.Dir = appRoot
	if out, berr := buildCmd.CombinedOutput(); berr != nil {
		t.Fatalf("go build rawxforge CLI: %v\n%s", berr, string(out))
	}

	const (
		sharedDomain   = "dualproto.wave98.pilot.internal"
		steadyDomain   = "steady-beta.wave98.pilot.internal"
		agentBinOnHost = "/var/lib/rawxforge/bin/rawxforge-agent"
		tcpBackendPort = 19410
		closedTCPPort  = 19499
	)

	for _, k := range []struct {
		dir, id, name string
	}{
		{kitAlpha, "srv_sshd_w98_alpha_01", "sshd-w98-alpha-01"},
		{kitBeta, "srv_sshd_w98_beta_02", "sshd-w98-beta-02"},
	} {
		if out, err := exec.CommandContext(ctx, cliBin,
			"pilot-kit",
			"--app-root", appRoot,
			"--data-dir", dataDir,
			"--out", k.dir,
			"--server-id", k.id,
			"--name", k.name,
			"--arch", "amd64",
			"--pilot-domain", sharedDomain,
		).CombinedOutput(); err != nil {
			t.Fatalf("pilot-kit(%s) failed: %v\n%s", k.name, err, string(out))
		}
	}

	sshDir := filepath.Join(baseDir, "ephemeral-ssh")
	_ = os.MkdirAll(sshDir, 0o700)
	keyPath := filepath.Join(sshDir, "id_ed25519")
	if out, err := exec.Command("ssh-keygen", "-t", "ed25519", "-N", "", "-f", keyPath, "-q").CombinedOutput(); err != nil {
		t.Fatalf("ssh-keygen: %v (%s)", err, string(out))
	}
	pubKeyBytes, _ := os.ReadFile(keyPath + ".pub")
	knownHostsPath := filepath.Join(sshDir, "known_hosts")

	type sshdHost struct {
		cname, bridgeIP, hostID, rawToken, certPEM          string
		sshPort, rpcPort, httpPort, httpsPort, tcpEdgePort int
	}

	bootHost := func(tag, hostID, kitDir, tcpBanner string) sshdHost {
		t.Helper()
		h := sshdHost{
			cname:       fmt.Sprintf("rf-sshd-w98-%s-%d", tag, time.Now().UnixNano()%100000),
			hostID:      hostID,
			sshPort:     reserveFreeLocalTCPPort(t),
			rpcPort:     reserveFreeLocalTCPPort(t),
			httpPort:    reserveFreeLocalTCPPort(t),
			httpsPort:   reserveFreeLocalTCPPort(t),
			tcpEdgePort: reserveFreeLocalTCPPort(t),
		}
		if out, err := exec.Command("docker",
			"run", "-d", "--name", h.cname,
			"--tmpfs", "/var/lib/rawxforge:rw,exec,size=512m",
			"--tmpfs", "/etc/rawxforge:rw,size=8m",
			"--tmpfs", "/tmp:rw,exec,size=256m",
			"--tmpfs", "/var/log:rw,size=64m",
			"--tmpfs", "/home:rw,exec,size=64m",
			"--tmpfs", "/root:rw,exec,mode=0700,size=128m",
			"--tmpfs", "/run/sshd:rw,mode=0755,size=8m",
			"-p", fmt.Sprintf("127.0.0.1:%d:22", h.sshPort),
			"-p", fmt.Sprintf("127.0.0.1:%d:9443", h.rpcPort),
			"-p", fmt.Sprintf("127.0.0.1:%d:%d", h.httpPort, h.httpPort),
			"-p", fmt.Sprintf("127.0.0.1:%d:%d", h.httpsPort, h.httpsPort),
			"-p", fmt.Sprintf("127.0.0.1:%d:%d", h.tcpEdgePort, h.tcpEdgePort),
			"rf-sshd-vps:local",
			"/usr/sbin/sshd", "-D", "-e",
			"-o", "PermitRootLogin=prohibit-password",
			"-o", "PubkeyAuthentication=yes",
			"-o", "PasswordAuthentication=no",
		).CombinedOutput(); err != nil {
			t.Fatalf("docker run %s: %v\n%s", h.cname, err, string(out))
		}
		t.Cleanup(func() { _ = exec.Command("docker", "rm", "-f", h.cname).Run() })

		ipOut, err := exec.Command("docker", "inspect", "-f", "{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}", h.cname).CombinedOutput()
		if err != nil || strings.TrimSpace(string(ipOut)) == "" {
			t.Fatalf("docker inspect bridge IP (%s): %v (%s)", h.cname, err, string(ipOut))
		}
		h.bridgeIP = strings.TrimSpace(string(ipOut))

		authBootstrap := fmt.Sprintf(
			"mkdir -p /root/.ssh && chmod 700 /root/.ssh && printf '%%s\\n' %q >/root/.ssh/authorized_keys && chmod 600 /root/.ssh/authorized_keys",
			strings.TrimSpace(string(pubKeyBytes)),
		)
		if out, err := exec.CommandContext(ctx, "docker", "exec", h.cname, "sh", "-c", authBootstrap).CombinedOutput(); err != nil {
			t.Fatalf("authorize ssh key on %s: %v (%s)", h.cname, err, string(out))
		}
		for time.Now().Before(time.Now().Add(20 * time.Second)) {
			if c, derr := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", h.sshPort), 500*time.Millisecond); derr == nil {
				_ = c.SetReadDeadline(time.Now().Add(800 * time.Millisecond))
				var banner [16]byte
				n, _ := c.Read(banner[:])
				_ = c.Close()
				if n >= 4 && strings.HasPrefix(string(banner[:n]), "SSH-") {
					break
				}
			}
			time.Sleep(150 * time.Millisecond)
		}

		cutCmd := exec.CommandContext(ctx, "bash", filepath.Join(kitDir, "run-authorized-hostinger-cutover.sh"))
		cutCmd.Env = append(os.Environ(),
			"HOSTINGER_VPS_SSH=root@127.0.0.1",
			fmt.Sprintf("HOSTINGER_SSH_PORT=%d", h.sshPort),
			"HOSTINGER_SSH_KEY="+keyPath,
			"HOSTINGER_KNOWN_HOSTS="+knownHostsPath,
			"RAWXFORGE_AGENT_DST="+agentBinOnHost,
		)
		if out, err := cutCmd.CombinedOutput(); err != nil {
			t.Fatalf("cutover(%s) failed: %v\n%s", h.cname, err, string(out))
		}

		// Rebind HTTP, HTTPS, and L4 TCP edge ports + start unprivileged L4 TCP origin responder on tcpBackendPort!
		rebindScript := fmt.Sprintf(`set -e
python3 -c '
import json
p = "/etc/rawxforge/agent.json"
d = json.load(open(p))
d["http_listen"] = "0.0.0.0:%d"
d["https_listen"] = "0.0.0.0:%d"
d["tcp_listen"] = "0.0.0.0:%d"
json.dump(d, open(p, "w"), indent=2)
'
cat >/tmp/tcp_origin.py <<'PY'
import socket, threading
srv = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
srv.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
srv.bind(("0.0.0.0", %d))
srv.listen(128)
def handle(c):
    try:
        c.sendall(b"%s\n")
    except Exception:
        pass
    finally:
        c.close()
while True:
    c, _ = srv.accept()
    threading.Thread(target=handle, args=(c,), daemon=True).start()
PY
nohup su -s /bin/sh rawxapp -c "python3 /tmp/tcp_origin.py" >/var/log/tcp_origin.log 2>&1 </dev/null &
pkill -USR1 -x rawxforge-agent || true
sleep 0.4
nohup %s run --config /etc/rawxforge/agent.json >/var/log/rawxforge-agent.log 2>&1 </dev/null &
`, h.httpPort, h.httpsPort, h.tcpEdgePort, tcpBackendPort, tcpBanner, agentBinOnHost)
		if out, err := exec.CommandContext(ctx, "docker", "exec", h.cname, "bash", "-c", rebindScript).CombinedOutput(); err != nil {
			t.Fatalf("rebind edge+tcp ports on %s: %v (%s)", h.cname, err, string(out))
		}
		for time.Now().Before(time.Now().Add(10 * time.Second)) {
			if c, derr := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", h.httpPort), 250*time.Millisecond); derr == nil {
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
		h.rawToken = tokDoc.RawBearerToken
		h.certPEM = strings.TrimSpace(string(certRaw))
		return h
	}

	hostAlpha := bootHost("dual-alpha", "srv_sshd_w98_alpha_01", kitAlpha, "ORIGIN=alpha-v1.0.0")
	hostBeta := bootHost("dual-beta", "srv_sshd_w98_beta_02", kitBeta, "ORIGIN=beta-v2.0.0")

	svc, err := control.New(control.Options{
		AppRoot:            appRoot,
		RawGoRoot:          rawgoRoot,
		DataDir:            dataDir,
		HTTPAddr:           "127.0.0.1:0",
		BootstrapToken:     "rfboot_w98_dual_0123456789abcdef",
		AllowLocalFixtures: true,
	})
	if err != nil {
		t.Fatalf("control.New: %v", err)
	}
	if err := svc.Start(ctx); err != nil {
		t.Fatalf("svc.Start: %v", err)
	}
	defer func() { _ = svc.Shutdown(context.Background()) }()

	admin, _, err := svc.BootstrapFirstAdmin(ctx, "rfboot_w98_dual_0123456789abcdef", "w98-dual@firstprinciplelab.test", "Wave 98 DualProto Architect", "FirstPrinciple#2026!", "Bootstrap Org")
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}
	org, err := svc.CreateOrganization(ctx, admin, "Wave 98 Dual-Protocol Cutover Lab", "w98-dual@firstprinciplelab.test", "scale")
	if err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}
	_, apiToken, err := svc.MintAPIToken(ctx, admin, org.OrgID, "w98-dual-api", domain.RoleAdmin, 7)
	if err != nil {
		t.Fatalf("MintAPIToken: %v", err)
	}

	srvAlpha, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "sshd-w98-alpha-01", "us-east", fmt.Sprintf("127.0.0.1:%d", hostAlpha.rpcPort), hostAlpha.rawToken, hostAlpha.certPEM)
	if err != nil || srvAlpha.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer(Alpha): %+v err=%v", srvAlpha, err)
	}
	srvBeta, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "sshd-w98-beta-02", "eu-central", fmt.Sprintf("127.0.0.1:%d", hostBeta.rpcPort), hostBeta.rawToken, hostBeta.certPEM)
	if err != nil || srvBeta.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer(Beta): %+v err=%v", srvBeta, err)
	}

	waitOp := func(opID string) domain.Operation {
		t.Helper()
		wctx, cancel := context.WithTimeout(ctx, 240*time.Second)
		defer cancel()
		done, werr := svc.WaitForOperation(wctx, org.OrgID, opID)
		if werr != nil {
			t.Fatalf("WaitForOperation(%s): %v", opID, werr)
		}
		return done
	}

	proj, _ := svc.CreateProject(ctx, admin, org.OrgID, "Wave 98 Dual-Protocol Project", "Coordinated L4 TCP + HTTP Cutover & Unhealthy-Port Abort")

	nodeRepoDir := filepath.Join(baseDir, "dual-rawnode-repo")
	v1SHA, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", nodeRepoDir, svc.HostEnvironment())
	if err != nil {
		t.Fatalf("MaterializeRepresentativeRepo(RawNode): %v", err)
	}
	v2SHA, err := profiles.CommitRepoReleaseVariant(ctx, domain.FrameworkRawNode, nodeRepoDir, "v2.0.0", false, 0, 0)
	if err != nil {
		t.Fatalf("CommitRepoReleaseVariant(RawNode v2.0.0): %v", err)
	}
	nodeRepo, _ := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", "DualProto RawNode Repo", "fpl/w98-dual-node", nodeRepoDir, "main", "", "", false)
	nodeSvc, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "dual-node-svc",
		Framework: domain.FrameworkRawNode, CompositionMode: "mvc", RepoID: nodeRepo.RepoID, Branch: "main",
	})

	steadyRepoDir := filepath.Join(baseDir, "dual-steady-nexos-repo")
	steadyV1SHA, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkNexosJS, "enterprise", steadyRepoDir, svc.HostEnvironment())
	if err != nil {
		t.Fatalf("MaterializeRepresentativeRepo(NexosJS): %v", err)
	}
	steadyRepo, _ := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", "Steady Beta Nexos Repo", "fpl/w98-steady-nexos", steadyRepoDir, "main", "", "", false)
	steadySvc, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "steady-beta-nexos",
		Framework: domain.FrameworkNexosJS, CompositionMode: "enterprise", RepoID: steadyRepo.RepoID, Branch: "main",
	})

	envAlpha, _ := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: nodeSvc.ServiceID, ServerID: srvAlpha.ServerID,
		Name: "Primary Alpha DualProto", Kind: "production", Domain: sharedDomain, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})
	envBeta, _ := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: nodeSvc.ServiceID, ServerID: srvBeta.ServerID,
		Name: "Candidate Beta DualProto", Kind: "staging", Domain: sharedDomain, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})
	steadyEnv, _ := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: steadySvc.ServiceID, ServerID: srvBeta.ServerID,
		Name: "Steady Co-Tenant Beta", Kind: "production", Domain: steadyDomain, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})

	for _, e := range []domain.Environment{envAlpha, envBeta, steadyEnv} {
		_, _ = svc.PutEnvSecret(ctx, admin, org.OrgID, e.EnvID, "APP_SECRET", "vault_w98_dual_"+e.EnvID)
	}

	// Deploy v1.0.0 on Alpha, v1.0.0 -> v2.0.0 (VersionNumber == 2!) on Beta, and steady v1.0.0 on Beta!
	for _, dep := range []struct {
		env      domain.Environment
		sha      string
		issueTLS bool
	}{
		{envAlpha, v1SHA, true},
		{envBeta, v1SHA, false},
		{envBeta, v2SHA, true},
		{steadyEnv, steadyV1SHA, true},
	} {
		op, derr := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{
			OrgID: org.OrgID, EnvID: dep.env.EnvID, CommitSHA: dep.sha,
		})
		if derr != nil {
			t.Fatalf("TriggerDeployment(%s): %v", dep.env.Name, derr)
		}
		if done := waitOp(op.OperationID); done.State != domain.OpSucceeded {
			t.Fatalf("deploy failed for %s: %+v", dep.env.Name, done)
		}
		if dep.issueTLS {
			auto := true
			if _, terr := svc.IssueDomainTLSWithOptions(ctx, admin, control.IssueDomainTLSInput{
				OrgID: org.OrgID, EnvID: dep.env.EnvID, Domain: dep.env.Domain,
				IssuerMode: "acme_local_ca", ChallengeType: "http-01", ContactEmail: "ops@firstprinciplelab.test", AutoRenew: &auto,
			}); terr != nil {
				t.Fatalf("IssueDomainTLS(%s): %v", dep.env.Name, terr)
			}
		}
	}

	postCutover := func(httpURL, tcpAddr string) domain.DualProtocolCoordinatedCutoverReport {
		t.Helper()
		b, _ := json.Marshal(map[string]any{
			"org_id":           org.OrgID,
			"primary_env_id":   envAlpha.EnvID,
			"candidate_env_id": envBeta.EnvID,
			"http_target_url":  httpURL,
			"http_ready_path":  "/version",
			"tcp_target_addr":  tcpAddr,
		})
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+svc.Addr()+"/api/v1/environments/dual-protocol-cutover/execute", bytes.NewReader(b))
		req.Header.Set("Authorization", "Bearer "+apiToken)
		req.Header.Set("Content-Type", "application/json")
		resp, dErr := (&http.Client{Timeout: 15 * time.Second}).Do(req)
		if dErr != nil {
			t.Fatalf("POST dual-protocol-cutover: %v", dErr)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("POST dual-protocol-cutover status=%d body=%s", resp.StatusCode, string(raw))
		}
		var out domain.DualProtocolCoordinatedCutoverReport
		if uErr := json.Unmarshal(raw, &out); uErr != nil {
			t.Fatalf("unmarshal DualProtocolCoordinatedCutoverReport: %v (%s)", uErr, string(raw))
		}
		return out
	}

	alphaTCP := fmt.Sprintf("127.0.0.1:%d", tcpBackendPort)
	betaHTTP := fmt.Sprintf("http://%s:%d", hostBeta.bridgeIP, hostBeta.httpPort)
	betaTCP := fmt.Sprintf("%s:%d", hostBeta.bridgeIP, tcpBackendPort)
	betaClosedTCP := fmt.Sprintf("%s:%d", hostBeta.bridgeIP, closedTCPPort)

	// Phase 1: Establish Dual-Protocol Baseline on Host Alpha (local HTTP v1.0.0 + L4 TCP ORIGIN=alpha-v1.0.0)
	baseRep := postCutover("local", alphaTCP)
	if !baseRep.Committed || baseRep.Verdict != "DUAL_PROTOCOL_CUTOVER_COMMITTED" {
		t.Fatalf("expected baseline dual-protocol cutover to commit, got %+v", baseRep)
	}

	rootPool := x509.NewCertPool()
	rootPool.AddCert(svc.ActiveACMERootCertificate())
	sniClient := func(httpsPort int, sniDomain string) *http.Client {
		return &http.Client{
			Timeout: 10 * time.Second,
			Transport: &http.Transport{
				TLSClientConfig: &tls.Config{
					MinVersion: tls.VersionTLS13,
					MaxVersion: tls.VersionTLS13,
					ServerName: sniDomain,
					RootCAs:    rootPool,
				},
				DialContext: func(dctx context.Context, network, _ string) (net.Conn, error) {
					var d net.Dialer
					return d.DialContext(dctx, network, fmt.Sprintf("127.0.0.1:%d", httpsPort))
				},
			},
		}
	}

	readTCPLine := func() (string, error) {
		c, dErr := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", hostAlpha.tcpEdgePort), 3*time.Second)
		if dErr != nil {
			return "", dErr
		}
		defer func() { _ = c.Close() }()
		_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
		line, rErr := bufio.NewReader(c).ReadString('\n')
		return strings.TrimSpace(line), rErr
	}

	var httpReads, tcpReads, steadyReads, totalDrops atomic.Int64
	stopProbe := make(chan struct{})
	var probeWG sync.WaitGroup
	probeWG.Add(3)

	go func() {
		defer probeWG.Done()
		cli := sniClient(hostAlpha.httpsPort, sharedDomain)
		defer cli.CloseIdleConnections()
		for {
			select {
			case <-stopProbe:
				return
			default:
			}
			resp, rErr := cli.Get("https://" + sharedDomain + "/healthz")
			if rErr != nil || resp.StatusCode != http.StatusOK {
				totalDrops.Add(1)
			} else {
				_, _ = io.Copy(io.Discard, resp.Body)
				_ = resp.Body.Close()
				httpReads.Add(1)
			}
			time.Sleep(25 * time.Millisecond)
		}
	}()

	go func() {
		defer probeWG.Done()
		for {
			select {
			case <-stopProbe:
				return
			default:
			}
			line, rErr := readTCPLine()
			if rErr != nil || !strings.HasPrefix(line, "ORIGIN=") {
				totalDrops.Add(1)
			} else {
				tcpReads.Add(1)
			}
			time.Sleep(25 * time.Millisecond)
		}
	}()

	go func() {
		defer probeWG.Done()
		cli := sniClient(hostBeta.httpsPort, steadyDomain)
		defer cli.CloseIdleConnections()
		for {
			select {
			case <-stopProbe:
				return
			default:
			}
			resp, rErr := cli.Get("https://" + steadyDomain + "/healthz")
			if rErr != nil || resp.StatusCode != http.StatusOK {
				totalDrops.Add(1)
			} else {
				_, _ = io.Copy(io.Discard, resp.Body)
				_ = resp.Body.Close()
				steadyReads.Add(1)
			}
			time.Sleep(25 * time.Millisecond)
		}
	}()

	edgeCLI := sniClient(hostAlpha.httpsPort, sharedDomain)
	defer edgeCLI.CloseIdleConnections()

	sampleDualProtocol := func(n int) (httpV1, httpV2, tcpAlpha, tcpBeta, errs int) {
		t.Helper()
		for i := 0; i < n; i++ {
			resp, rErr := edgeCLI.Get("https://" + sharedDomain + "/version")
			if rErr != nil || resp.StatusCode != http.StatusOK {
				if resp != nil {
					_, _ = io.Copy(io.Discard, resp.Body)
					_ = resp.Body.Close()
				}
				errs++
			} else {
				b, _ := io.ReadAll(resp.Body)
				_ = resp.Body.Close()
				s := string(b)
				if strings.Contains(s, `"v2.0.0"`) {
					httpV2++
				} else if strings.Contains(s, `"v1.0.0"`) {
					httpV1++
				} else {
					errs++
				}
			}
			tLine, tErr := readTCPLine()
			if tErr != nil {
				errs++
			} else if tLine == "ORIGIN=alpha-v1.0.0" {
				tcpAlpha++
			} else if tLine == "ORIGIN=beta-v2.0.0" {
				tcpBeta++
			} else {
				errs++
			}
		}
		return
	}

	if hv1, hv2, ta, tb, e := sampleDualProtocol(20); e != 0 || hv1 != 20 || hv2 != 0 || ta != 20 || tb != 0 {
		t.Fatalf("unexpected baseline dual-protocol state: hv1=%d hv2=%d ta=%d tb=%d err=%d", hv1, hv2, ta, tb, e)
	}

	// Phase 2: Candidate HTTP v2.0.0 is HEALTHY, but Candidate L4 TCP port is CLOSED -> MUST ATOMICALLY ABORT BOTH!
	abortTCPRep := postCutover(betaHTTP, betaClosedTCP)
	if abortTCPRep.Committed || !abortTCPRep.CandidateHTTPReady || abortTCPRep.CandidateTCPReady || abortTCPRep.Verdict != "DUAL_PROTOCOL_ABORTED_UNHEALTHY_PORT" {
		t.Fatalf("expected unhealthy TCP port to abort cutover, got %+v", abortTCPRep)
	}
	if hv1, hv2, ta, tb, e := sampleDualProtocol(20); e != 0 || hv1 != 20 || hv2 != 0 || ta != 20 || tb != 0 {
		t.Fatalf("split-brain detected after unhealthy TCP abort: hv1=%d hv2=%d ta=%d tb=%d err=%d", hv1, hv2, ta, tb, e)
	}

	// Phase 3: Inject HTTP 503 Chaos fault on Host Beta `/version` while Candidate L4 TCP IS healthy -> MUST ATOMICALLY ABORT BOTH!
	betaFP := w98CertSHA256Hex(t, hostBeta.certPEM)
	betaAgentCli, err := agent.DialAgentRPC(fmt.Sprintf("127.0.0.1:%d", hostBeta.rpcPort), hostBeta.rawToken, hostBeta.hostID, hostBeta.certPEM, betaFP)
	if err != nil {
		t.Fatalf("DialAgentRPC(Beta): %v", err)
	}
	defer func() { _ = betaAgentCli.Close() }()

	if _, cErr := betaAgentCli.Invoke(ctx, agent.AgentServiceName, "ConfigureChaosGameDay", agent.ConfigureChaosGameDayReq{
		EnvID:             envBeta.EnvID,
		Domains:           []string{sharedDomain},
		GameDayID:         "gd-w98-dual-503",
		Name:              "dualproto-candidate-503",
		Enabled:           true,
		Seed:              98,
		FaultType:         "http_status",
		RoutePattern:      "/version",
		Probability:       1.0,
		HTTPStatus:        http.StatusServiceUnavailable,
		DurationSeconds:   120,
		MaxInjectedFaults: 1000,
	}, rpc.CallOptions{Version: agent.AgentContractV2, Idempotent: true}); cErr != nil {
		t.Fatalf("ConfigureChaosGameDay(503 on Beta): %v", cErr)
	}

	abortHTTPRep := postCutover(betaHTTP, betaTCP)
	if abortHTTPRep.Committed || abortHTTPRep.CandidateHTTPReady || !abortHTTPRep.CandidateTCPReady || abortHTTPRep.Verdict != "DUAL_PROTOCOL_ABORTED_UNHEALTHY_PORT" {
		t.Fatalf("expected unhealthy HTTP /version to abort cutover, got %+v", abortHTTPRep)
	}
	if hv1, hv2, ta, tb, e := sampleDualProtocol(20); e != 0 || hv1 != 20 || hv2 != 0 || ta != 20 || tb != 0 {
		t.Fatalf("split-brain detected after unhealthy HTTP abort: hv1=%d hv2=%d ta=%d tb=%d err=%d", hv1, hv2, ta, tb, e)
	}

	// Clear Chaos fault on Host Beta
	if _, cErr := betaAgentCli.Invoke(ctx, agent.AgentServiceName, "ConfigureChaosGameDay", agent.ConfigureChaosGameDayReq{
		EnvID:     envBeta.EnvID,
		Domains:   []string{sharedDomain},
		GameDayID: "gd-w98-dual-503",
		Name:      "dualproto-candidate-503",
		Enabled:   false,
	}, rpc.CallOptions{Version: agent.AgentContractV2, Idempotent: true}); cErr != nil {
		t.Fatalf("clear ConfigureChaosGameDay(Beta): %v", cErr)
	}

	// Phase 4: Clean Coordinated Dual-Protocol Cutover to Host Beta (`v2.0.0` + `ORIGIN=beta-v2.0.0`)!
	commitRep := postCutover(betaHTTP, betaTCP)
	if !commitRep.Committed || !commitRep.CandidateHTTPReady || !commitRep.CandidateTCPReady || commitRep.Verdict != "DUAL_PROTOCOL_CUTOVER_COMMITTED" {
		t.Fatalf("expected clean dual-protocol cutover to commit, got %+v", commitRep)
	}
	if hv1, hv2, ta, tb, e := sampleDualProtocol(20); e != 0 || hv1 != 0 || hv2 != 20 || ta != 0 || tb != 20 {
		t.Fatalf("expected 20/20 HTTP v2.0.0 AND 20/20 TCP ORIGIN=beta-v2.0.0 after cutover, got hv1=%d hv2=%d ta=%d tb=%d err=%d", hv1, hv2, ta, tb, e)
	}

	// Co-verify Wave 98 HostAgent RPCs (MyersBitVector 613th & WeintraubCycle 614th) on BOTH OpenSSH hosts!
	for _, srv := range []domain.Server{srvAlpha, srvBeta} {
		mbProof, mErr := svc.RunOrgMyersBitVectorCertify(ctx, admin, control.RunMyersBitVectorInput{
			OrgID: org.OrgID, ServerID: srv.ServerID, ScannerName: "sshd-dual-613-" + srv.Name, Preset: "clean_myers_levenshtein_bitvector",
		})
		if mErr != nil || !mbProof.HostAgentVerified || !mbProof.GateMyersSafe {
			t.Fatalf("MyersBitVector(613th) HostAgent RPC on %s failed: %+v err=%v", srv.Name, mbProof, mErr)
		}
		wcProof, wErr := svc.RunOrgWeintraubCycleCertify(ctx, admin, control.RunWeintraubCycleInput{
			OrgID: org.OrgID, ServerID: srv.ServerID, TopologyName: "sshd-dual-614-" + srv.Name, Preset: "clean_weintraub_assignment_optimal",
		})
		if wErr != nil || !wcProof.HostAgentVerified || !wcProof.GateWeintraubSafe {
			t.Fatalf("WeintraubCycle(614th) HostAgent RPC on %s failed: %+v err=%v", srv.Name, wcProof, wErr)
		}
	}

	close(stopProbe)
	probeWG.Wait()
	if drops := totalDrops.Load(); drops != 0 {
		t.Fatalf("expected 0 TLS 1.3 SNI or L4 TCP drops across Dual-Protocol Atomic Cutover & Abort drills, got %d", drops)
	}
	t.Logf("PASS: Multi-Host Dual-Protocol L4 TCP + HTTP Atomic Cutover & Unhealthy-Port Abort E2E (httpReads=%d, tcpReads=%d, steadyReads=%d, drops=0)",
		httpReads.Load(), tcpReads.Load(), steadyReads.Load())
}
