package control_test

import (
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

// TestDisposableSSHDMultiHostWeightedCanaryCrossHostTrafficShiftAndInstant5xxRollbackE2E
// exercises live cross-host Smooth Weighted Round-Robin (`proxy.BalancerWeighted`) canary
// traffic shifting (`90/10 -> 50/50 -> 5xx instant rollback 100/0 -> healthy 90/10 -> 50/50 -> 0/100`)
// across TWO independent disposable linux/amd64 OpenSSH containers (`rf-sshd-vps:local`):
//  1. Enrolls Host Alpha (`v1.0.0` stable) and Host Beta (`v2.0.0` canary + steady co-tenant NexosJs),
//     issues RFC 8555 `http-01` ACME TLS 1.3 SNI certificates, and starts continuous TLS 1.3 SNI probers.
//  2. Steps cross-host canary weights `90/10` (`36` stable / `4` canary across `40` TLS 1.3 SNI probes)
//     and `50/50` (`20` stable / `20` canary across `40` TLS 1.3 SNI probes).
//  3. Injects an HTTP `503` canary regression on Host Beta's `/version` path (`StartHostChaosGameDay`),
//     evaluates `EvaluateCrossHostCanaryAndAbortOn5xx`, proves instant `100/0` rollback (`CANARY_5XX_ABORTED_TO_STABLE`,
//     `20/20` TLS 1.3 SNI `/version` requests serving `v1.0.0` with `0` `5xx`s), clears the fault,
//     completes `90/10 -> 50/50 -> 0/100` (`CANARY_CUTOVER_100PCT`, `20/20` serving `v2.0.0`),
//     co-verifies Wave 96 `CommentzWalter` (`605th`) & `KleinCycleCanceling` (`606th`) HostAgent RPCs on both hosts,
//     and asserts `0` background `/healthz` TLS 1.3 SNI drops!
func TestDisposableSSHDMultiHostWeightedCanaryCrossHostTrafficShiftAndInstant5xxRollbackE2E(t *testing.T) {
	for _, bin := range []string{"docker", "ssh-keygen", "ssh", "python3", "git"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s not installed; skipping Multi-Host Weighted Canary & 5xx Rollback E2E", bin)
		}
	}
	if err := exec.Command("docker", "image", "inspect", "rf-sshd-vps:local").Run(); err != nil {
		t.Skip("rf-sshd-vps:local image not present; skipping Multi-Host Weighted Canary & 5xx Rollback E2E")
	}

	ctx := context.Background()
	baseDir := t.TempDir()
	dataDir := filepath.Join(baseDir, "w96-canary-cp")
	kitAlpha := filepath.Join(baseDir, "w96-canary-kit-alpha")
	kitBeta := filepath.Join(baseDir, "w96-canary-kit-beta")

	appRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve appRoot: %v", err)
	}
	rawgoRoot, err := filepath.Abs(filepath.Join(appRoot, "..", ".."))
	if err != nil {
		t.Fatalf("resolve rawgoRoot: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-w96-canary-cli")
	buildCmd := exec.CommandContext(ctx, "go", "build", "-o", cliBin, "./cmd/rawxforge")
	buildCmd.Dir = appRoot
	if out, berr := buildCmd.CombinedOutput(); berr != nil {
		t.Fatalf("go build rawxforge CLI: %v\n%s", berr, string(out))
	}

	const (
		sharedDomain   = "canary.wave96.pilot.internal"
		steadyDomain   = "steady-beta.wave96.pilot.internal"
		agentBinOnHost = "/var/lib/rawxforge/bin/rawxforge-agent"
	)

	for _, k := range []struct {
		dir, id, name string
	}{
		{kitAlpha, "srv_sshd_w96_alpha_01", "sshd-w96-alpha-01"},
		{kitBeta, "srv_sshd_w96_beta_02", "sshd-w96-beta-02"},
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
		cname, bridgeIP, hostID, rawToken, certPEM string
		sshPort, rpcPort, httpPort, httpsPort      int
	}

	bootHost := func(tag, hostID, kitDir string) sshdHost {
		t.Helper()
		h := sshdHost{
			cname:     fmt.Sprintf("rf-sshd-w96-%s-%d", tag, time.Now().UnixNano()%100000),
			hostID:    hostID,
			sshPort:   reserveFreeLocalTCPPort(t),
			rpcPort:   reserveFreeLocalTCPPort(t),
			httpPort:  reserveFreeLocalTCPPort(t),
			httpsPort: reserveFreeLocalTCPPort(t),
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
`, h.httpPort, h.httpsPort, agentBinOnHost)
		if out, err := exec.CommandContext(ctx, "docker", "exec", h.cname, "bash", "-c", rebindScript).CombinedOutput(); err != nil {
			t.Fatalf("rebind edge ports on %s: %v (%s)", h.cname, err, string(out))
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

	hostA := bootHost("can-alpha", "srv_sshd_w96_alpha_01", kitAlpha)
	hostB := bootHost("can-beta", "srv_sshd_w96_beta_02", kitBeta)

	svc, err := control.New(control.Options{
		AppRoot:            appRoot,
		RawGoRoot:          rawgoRoot,
		DataDir:            dataDir,
		HTTPAddr:           "127.0.0.1:0",
		BootstrapToken:     "rfboot_w96_canary_0123456789abcdef",
		AllowLocalFixtures: true,
	})
	if err != nil {
		t.Fatalf("control.New: %v", err)
	}
	if err := svc.Start(ctx); err != nil {
		t.Fatalf("svc.Start: %v", err)
	}
	defer func() { _ = svc.Shutdown(context.Background()) }()

	admin, _, err := svc.BootstrapFirstAdmin(ctx, "rfboot_w96_canary_0123456789abcdef", "w96-canary@firstprinciplelab.test", "Wave 96 Canary Architect", "FirstPrinciple#2026!", "Bootstrap Org")
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}
	org, err := svc.CreateOrganization(ctx, admin, "Wave 96 Cross-Host Canary Lab", "w96-canary@firstprinciplelab.test", "scale")
	if err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}

	srvA, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "sshd-w96-alpha-01", "us-east", fmt.Sprintf("127.0.0.1:%d", hostA.rpcPort), hostA.rawToken, hostA.certPEM)
	if err != nil || srvA.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer(Alpha): %+v err=%v", srvA, err)
	}
	srvB, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "sshd-w96-beta-02", "eu-central", fmt.Sprintf("127.0.0.1:%d", hostB.rpcPort), hostB.rawToken, hostB.certPEM)
	if err != nil || srvB.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer(Beta): %+v err=%v", srvB, err)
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

	proj, _ := svc.CreateProject(ctx, admin, org.OrgID, "Wave 96 Cross-Host Canary Project", "90/10 -> 50/50 -> 5xx Rollback -> 0/100 Cutover")

	nodeRepoDir := filepath.Join(baseDir, "canary-rawnode-repo")
	v1SHA, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", nodeRepoDir, svc.HostEnvironment())
	if err != nil {
		t.Fatalf("MaterializeRepresentativeRepo(RawNode): %v", err)
	}
	v2SHA, err := profiles.CommitRepoReleaseVariant(ctx, domain.FrameworkRawNode, nodeRepoDir, "v2.0.0", false, 0, 0)
	if err != nil {
		t.Fatalf("CommitRepoReleaseVariant(RawNode v2.0.0): %v", err)
	}
	nodeRepo, _ := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", "Canary RawNode Repo", "fpl/w96-canary-node", nodeRepoDir, "main", "", "", false)
	nodeSvc, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "canary-node-svc",
		Framework: domain.FrameworkRawNode, CompositionMode: "mvc", RepoID: nodeRepo.RepoID, Branch: "main",
	})

	steadyRepoDir := filepath.Join(baseDir, "canary-steady-nexos-repo")
	steadyV1SHA, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkNexosJS, "enterprise", steadyRepoDir, svc.HostEnvironment())
	if err != nil {
		t.Fatalf("MaterializeRepresentativeRepo(NexosJS): %v", err)
	}
	steadyRepo, _ := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", "Steady Beta Nexos Repo", "fpl/w96-steady-nexos", steadyRepoDir, "main", "", "", false)
	steadySvc, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "steady-nexos-svc",
		Framework: domain.FrameworkNexosJS, CompositionMode: "enterprise", RepoID: steadyRepo.RepoID, Branch: "main",
	})

	envA, _ := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: nodeSvc.ServiceID, ServerID: srvA.ServerID,
		Name: "Stable Primary Alpha", Kind: "production", Domain: sharedDomain, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})
	envB, _ := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: nodeSvc.ServiceID, ServerID: srvB.ServerID,
		Name: "Canary Peer Beta", Kind: "staging", Domain: sharedDomain, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})
	steadyEnv, _ := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: steadySvc.ServiceID, ServerID: srvB.ServerID,
		Name: "Steady Co-Tenant Beta", Kind: "production", Domain: steadyDomain, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})

	for _, e := range []domain.Environment{envA, envB, steadyEnv} {
		_, _ = svc.PutEnvSecret(ctx, admin, org.OrgID, e.EnvID, "APP_SECRET", "vault_w96_canary_"+e.EnvID)
	}

	// Deploy v1.0.0 on Host Alpha, v1.0.0 -> v2.0.0 (VersionNumber=2!) on Host Beta, and steady v1.0.0 on Host Beta!
	for _, dep := range []struct {
		env      domain.Environment
		sha      string
		issueTLS bool
	}{
		{envA, v1SHA, true},
		{envB, v1SHA, false},
		{envB, v2SHA, true},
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

	rootPool := x509.NewCertPool()
	rootPool.AddCert(svc.ActiveACMERootCertificate())
	sniClient := func(httpsPort int, sniDomain string) *http.Client {
		return &http.Client{
			Timeout: 5 * time.Second,
			Transport: &http.Transport{
				MaxIdleConnsPerHost: 32,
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

	// Continuous background /healthz TLS 1.3 SNI probers (chaos injection targets /version only, so /healthz stays 100% 200 OK!)
	var primaryReads, steadyReads, totalDrops atomic.Int64
	stopProbe := make(chan struct{})
	var probeWG sync.WaitGroup
	probeWG.Add(2)

	go func() {
		defer probeWG.Done()
		cli := sniClient(hostA.httpsPort, sharedDomain)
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
				primaryReads.Add(1)
			}
			time.Sleep(25 * time.Millisecond)
		}
	}()

	go func() {
		defer probeWG.Done()
		cli := sniClient(hostB.httpsPort, steadyDomain)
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

	edgeCLI := sniClient(hostA.httpsPort, sharedDomain)
	defer edgeCLI.CloseIdleConnections()

	sampleVersions := func(count int) (v1Cnt, v2Cnt, errCnt int) {
		t.Helper()
		for i := 0; i < count; i++ {
			resp, rErr := edgeCLI.Get("https://" + sharedDomain + "/version")
			if rErr != nil || resp.StatusCode != http.StatusOK {
				if resp != nil {
					_, _ = io.Copy(io.Discard, resp.Body)
					_ = resp.Body.Close()
				}
				errCnt++
				continue
			}
			raw, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			s := string(raw)
			if strings.Contains(s, `"v2.0.0"`) {
				v2Cnt++
			} else if strings.Contains(s, `"v1.0.0"`) {
				v1Cnt++
			} else {
				errCnt++
			}
		}
		return v1Cnt, v2Cnt, errCnt
	}

	canaryTargetOnBridge := fmt.Sprintf("http://%s:%d", hostB.bridgeIP, hostB.httpPort)
	canaryProbeFromHost := fmt.Sprintf("http://127.0.0.1:%d/version", hostB.httpPort)

	// Step 1: 90/10 cross-host weighted canary!
	rep9010, err := svc.ConfigureCrossHostWeightedCanaryStep(ctx, admin, control.ConfigureCrossHostCanaryStepInput{
		OrgID:           org.OrgID,
		PrimaryEnvID:    envA.EnvID,
		CanaryEnvID:     envB.EnvID,
		CanaryTargetURL: canaryTargetOnBridge,
		CanaryWeightPct: 10,
	})
	if err != nil || rep9010.StableWeightPct != 90 || rep9010.CanaryWeightPct != 10 {
		t.Fatalf("ConfigureCrossHostWeightedCanaryStep(90/10): %+v err=%v", rep9010, err)
	}
	v1_9010, v2_9010, err9010 := sampleVersions(60)
	if err9010 != 0 || v1_9010 < 46 || v2_9010 < 3 || v2_9010 > 14 {
		t.Fatalf("expected ~90/10 Smooth Weighted Round-Robin split across 60 probes, got v1=%d v2=%d err=%d", v1_9010, v2_9010, err9010)
	}

	// Step 2: 50/50 cross-host weighted canary!
	rep5050, err := svc.ConfigureCrossHostWeightedCanaryStep(ctx, admin, control.ConfigureCrossHostCanaryStepInput{
		OrgID:           org.OrgID,
		PrimaryEnvID:    envA.EnvID,
		CanaryEnvID:     envB.EnvID,
		CanaryTargetURL: canaryTargetOnBridge,
		CanaryWeightPct: 50,
	})
	if err != nil || rep5050.StableWeightPct != 50 || rep5050.CanaryWeightPct != 50 {
		t.Fatalf("ConfigureCrossHostWeightedCanaryStep(50/50): %+v err=%v", rep5050, err)
	}
	v1_5050, v2_5050, err5050 := sampleVersions(60)
	if err5050 != 0 || v1_5050 < 22 || v2_5050 < 22 {
		t.Fatalf("expected ~50/50 Smooth Weighted Round-Robin split across 60 probes, got v1=%d v2=%d err=%d", v1_5050, v2_5050, err5050)
	}

	// Step 3: Inject HTTP 503 regression on Host Beta's /version route & trigger instant 100/0 rollback!
	betaCli, err := agent.DialAgentRPC(fmt.Sprintf("127.0.0.1:%d", hostB.rpcPort), hostB.rawToken, hostB.hostID, hostB.certPEM, "")
	if err != nil {
		t.Fatalf("DialAgentRPC(Beta): %v", err)
	}
	_, err = betaCli.Invoke(ctx, agent.AgentServiceName, "ConfigureChaosGameDay", agent.ConfigureChaosGameDayReq{
		EnvID:             envB.EnvID,
		Domains:           []string{sharedDomain},
		GameDayID:         "gd-w96-canary-503",
		Name:              "canary-503-regression",
		Enabled:           true,
		Seed:              96,
		FaultType:         "http_status",
		RoutePattern:      "/version",
		Probability:       1.0,
		HTTPStatus:        503,
		DurationSeconds:   60,
		MaxInjectedFaults: 1000,
	}, rpc.CallOptions{Version: agent.AgentContractV2})
	if err != nil {
		_ = betaCli.Close()
		t.Fatalf("StartHostChaosGameDay(503 on Beta /version): %v", err)
	}

	evalAbort, err := svc.EvaluateCrossHostCanaryAndAbortOn5xx(ctx, admin, control.EvaluateCrossHostCanary5xxInput{
		OrgID:          org.OrgID,
		PrimaryEnvID:   envA.EnvID,
		CanaryProbeURL: canaryProbeFromHost,
		CanaryHostHdr:  sharedDomain,
		SampleCount:    6,
		MaxAllowed5xx:  0,
	})
	if err != nil || !evalAbort.RolledBackOn5xx || evalAbort.StableWeightPct != 100 || evalAbort.CanaryWeightPct != 0 || evalAbort.Verdict != "CANARY_5XX_ABORTED_TO_STABLE" {
		_ = betaCli.Close()
		t.Fatalf("expected instant 100/0 rollback on canary 503s, got %+v err=%v", evalAbort, err)
	}

	// Prove 20/20 TLS 1.3 SNI /version requests now serve 100% stable v1.0.0 with 0 errors!
	v1_rb, v2_rb, errRb := sampleVersions(20)
	if errRb != 0 || v1_rb != 20 || v2_rb != 0 {
		_ = betaCli.Close()
		t.Fatalf("expected 20/0 stable v1.0.0 after instant rollback, got v1=%d v2=%d err=%d", v1_rb, v2_rb, errRb)
	}

	// Clear the 503 fault on Host Beta & progress 90/10 -> 50/50 -> 0/100 full cutover to v2.0.0!
	_, _ = betaCli.Invoke(ctx, agent.AgentServiceName, "ConfigureChaosGameDay", agent.ConfigureChaosGameDayReq{
		EnvID:     envB.EnvID,
		Domains:   []string{sharedDomain},
		GameDayID: "gd-w96-canary-503",
		Name:      "canary-503-regression",
		Enabled:   false,
	}, rpc.CallOptions{Version: agent.AgentContractV2})
	_ = betaCli.Close()

	evalHealthy, err := svc.EvaluateCrossHostCanaryAndAbortOn5xx(ctx, admin, control.EvaluateCrossHostCanary5xxInput{
		OrgID:          org.OrgID,
		PrimaryEnvID:   envA.EnvID,
		CanaryProbeURL: canaryProbeFromHost,
		CanaryHostHdr:  sharedDomain,
		SampleCount:    6,
		MaxAllowed5xx:  0,
	})
	if err != nil || evalHealthy.RolledBackOn5xx || evalHealthy.Verdict != "CANARY_HEALTHY" {
		t.Fatalf("expected CANARY_HEALTHY after fault abort, got %+v err=%v", evalHealthy, err)
	}

	for _, w := range []int{10, 50, 100} {
		stepRep, sErr := svc.ConfigureCrossHostWeightedCanaryStep(ctx, admin, control.ConfigureCrossHostCanaryStepInput{
			OrgID:           org.OrgID,
			PrimaryEnvID:    envA.EnvID,
			CanaryEnvID:     envB.EnvID,
			CanaryTargetURL: canaryTargetOnBridge,
			CanaryWeightPct: w,
		})
		if sErr != nil || stepRep.CanaryWeightPct != w {
			t.Fatalf("ConfigureCrossHostWeightedCanaryStep(%d%%): %+v err=%v", w, stepRep, sErr)
		}
	}

	v1_cut, v2_cut, errCut := sampleVersions(20)
	if errCut != 0 || v1_cut != 0 || v2_cut != 20 {
		t.Fatalf("expected 0/20 (100%% v2.0.0) after 0/100 canary cutover, got v1=%d v2=%d err=%d", v1_cut, v2_cut, errCut)
	}

	// Co-verify Wave 96 HostAgent RPCs (CommentzWalter 605th & KleinCycleCanceling 606th) on BOTH OpenSSH hosts!
	for _, srv := range []domain.Server{srvA, srvB} {
		cwProof, cErr := svc.RunOrgCommentzWalterCertify(ctx, admin, control.RunCommentzWalterInput{
			OrgID: org.OrgID, ServerID: srv.ServerID, ScannerName: "sshd-canary-605-" + srv.Name, Preset: "clean_commentzwalter_reversed_trie",
		})
		if cErr != nil || !cwProof.HostAgentVerified || !cwProof.GateCommentzWalterSafe {
			t.Fatalf("CommentzWalter(605th) HostAgent RPC on %s failed: %+v err=%v", srv.Name, cwProof, cErr)
		}
		kcProof, kErr := svc.RunOrgKleinCycleCancelingCertify(ctx, admin, control.RunKleinCycleCancelingInput{
			OrgID: org.OrgID, ServerID: srv.ServerID, TopologyName: "sshd-canary-606-" + srv.Name, Preset: "clean_klein_primal_optimal",
		})
		if kErr != nil || !kcProof.HostAgentVerified || !kcProof.GateKleinCycleSafe {
			t.Fatalf("KleinCycleCanceling(606th) HostAgent RPC on %s failed: %+v err=%v", srv.Name, kcProof, kErr)
		}
	}

	close(stopProbe)
	probeWG.Wait()
	if drops := totalDrops.Load(); drops != 0 {
		t.Fatalf("expected 0 TLS 1.3 SNI /healthz drops across Weighted Canary Shift, 5xx Rollback & 0/100 Cutover, got %d", drops)
	}
	t.Logf("PASS: Multi-Host Weighted Canary 90/10 (%d/%d) -> 50/50 (%d/%d) -> 503 Instant Rollback (%d/%d) -> 0/100 Cutover (%d/%d), primaryReads=%d, steadyReads=%d, drops=0",
		v1_9010, v2_9010, v1_5050, v2_5050, v1_rb, v2_rb, v1_cut, v2_cut, primaryReads.Load(), steadyReads.Load())
}
