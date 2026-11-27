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

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/control"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/profiles"
)

// TestDisposableSSHDMultiHostConsistentHashDrainSpilloverAndRingRebalanceE2E
// exercises on two independent disposable linux/amd64 OpenSSH containers (`rf-sshd-vps:local`):
//  1. Enrolls Host Alpha + Host Beta via `run-authorized-hostinger-cutover.sh`, deploys RawNode on both
//     (`chash-primary.wave93.pilot.internal` + `chash-peer.wave93.pilot.internal`) plus co-tenant NexosJs
//     (`steady-beta.wave93.pilot.internal`), issues RFC 8555 `http-01` ACME TLS 1.3 SNI certificates, and
//     seeds distinct container-scoped `/items` markers (`alpha-chash-01` vs `beta-chash-02`).
//  2. Configures `BalancerConsistentHash` (`AffinityHeader: "X-Session-ID"`) across Host Alpha + Host Beta,
//     proving 100% deterministic per-session stickiness (`SteadyStickinessMismatches == 0`) with sessions
//     pinned to both hosts.
//  3. Transitions Host Beta into `BackendDraining` (`DrainBackend`), proving 100% zero-drop spillover of all
//     sessions onto Host Alpha (`DrainSpilloverPeerHits == 0`, `DrainSpilloverErrors == 0`).
//  4. Restores Host Beta via `UndrainBackend`, proving exact deterministic ring rebalance back onto Host Beta
//     (`RebalanceStickinessOK == true`, `RebalancePeerRestored == PeerPinnedSessions`) and `0` TLS 1.3 SNI drops!
func TestDisposableSSHDMultiHostConsistentHashDrainSpilloverAndRingRebalanceE2E(t *testing.T) {
	for _, bin := range []string{"docker", "ssh-keygen", "ssh", "python3", "git"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s not installed; skipping Multi-Host ConsistentHash Drain & Rebalance E2E", bin)
		}
	}
	if err := exec.Command("docker", "image", "inspect", "rf-sshd-vps:local").Run(); err != nil {
		t.Skip("rf-sshd-vps:local image not present; skipping Multi-Host ConsistentHash Drain & Rebalance E2E")
	}

	ctx := context.Background()
	baseDir := t.TempDir()
	dataDir := filepath.Join(baseDir, "w93-chash-cp")
	kitAlpha := filepath.Join(baseDir, "w93-chash-kit-alpha")
	kitBeta := filepath.Join(baseDir, "w93-chash-kit-beta")

	appRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve appRoot: %v", err)
	}
	rawgoRoot, err := filepath.Abs(filepath.Join(appRoot, "..", ".."))
	if err != nil {
		t.Fatalf("resolve rawgoRoot: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-w93-chash-cli")
	buildCmd := exec.CommandContext(ctx, "go", "build", "-o", cliBin, "./cmd/rawxforge")
	buildCmd.Dir = appRoot
	if out, berr := buildCmd.CombinedOutput(); berr != nil {
		t.Fatalf("go build rawxforge CLI: %v\n%s", berr, string(out))
	}

	const (
		primaryDomain  = "chash-primary.wave93.pilot.internal"
		peerDomain     = "chash-peer.wave93.pilot.internal"
		steadyDomain   = "steady-beta.wave93.pilot.internal"
		agentBinOnHost = "/var/lib/rawxforge/bin/rawxforge-agent"
	)

	for _, k := range []struct {
		dir  string
		id   string
		name string
	}{
		{kitAlpha, "srv_sshd_w93_alpha_01", "sshd-w93-alpha-01"},
		{kitBeta, "srv_sshd_w93_beta_02", "sshd-w93-beta-02"},
	} {
		if out, err := exec.CommandContext(ctx, cliBin,
			"pilot-kit",
			"--app-root", appRoot,
			"--data-dir", dataDir,
			"--out", k.dir,
			"--server-id", k.id,
			"--name", k.name,
			"--arch", "amd64",
			"--pilot-domain", primaryDomain,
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
		cname     string
		bridgeIP  string
		sshPort   int
		rpcPort   int
		httpPort  int
		httpsPort int
		rawToken  string
		certPEM   string
	}

	bootHost := func(tag, kitDir string) sshdHost {
		t.Helper()
		h := sshdHost{
			cname:     fmt.Sprintf("rf-sshd-w93-%s-%d", tag, time.Now().UnixNano()%100000),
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

	hostA := bootHost("ch-alpha", kitAlpha)
	hostB := bootHost("ch-beta", kitBeta)

	svc, err := control.New(control.Options{
		AppRoot:            appRoot,
		RawGoRoot:          rawgoRoot,
		DataDir:            dataDir,
		HTTPAddr:           "127.0.0.1:0",
		BootstrapToken:     "rfboot_w93_chash_0123456789abcdef",
		AllowLocalFixtures: true,
	})
	if err != nil {
		t.Fatalf("control.New: %v", err)
	}
	if err := svc.Start(ctx); err != nil {
		t.Fatalf("svc.Start: %v", err)
	}
	defer func() { _ = svc.Shutdown(context.Background()) }()

	admin, _, err := svc.BootstrapFirstAdmin(ctx, "rfboot_w93_chash_0123456789abcdef", "w93-chash@firstprinciplelab.test", "Wave 93 ConsistentHash Architect", "FirstPrinciple#2026!", "Bootstrap Org")
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}
	org, err := svc.CreateOrganization(ctx, admin, "Wave 93 ConsistentHash Lab", "w93-chash@firstprinciplelab.test", "scale")
	if err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}

	srvA, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "sshd-w93-alpha-01", "us-east", fmt.Sprintf("127.0.0.1:%d", hostA.rpcPort), hostA.rawToken, hostA.certPEM)
	if err != nil || srvA.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer(Alpha): %+v err=%v", srvA, err)
	}
	srvB, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "sshd-w93-beta-02", "eu-central", fmt.Sprintf("127.0.0.1:%d", hostB.rpcPort), hostB.rawToken, hostB.certPEM)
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

	proj, _ := svc.CreateProject(ctx, admin, org.OrgID, "Wave 93 ConsistentHash Project", "Sticky Drain & Ring Rebalance")

	nodeRepoDir := filepath.Join(baseDir, "chash-rawnode-repo")
	v1SHA, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", nodeRepoDir, svc.HostEnvironment())
	if err != nil {
		t.Fatalf("MaterializeRepresentativeRepo(RawNode): %v", err)
	}
	nodeRepo, _ := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", "ConsistentHash RawNode Repo", "fpl/w93-chash-node", nodeRepoDir, "main", "", "", false)
	nodeSvc, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "chash-node-svc",
		Framework: domain.FrameworkRawNode, CompositionMode: "mvc", RepoID: nodeRepo.RepoID, Branch: "main",
	})

	steadyRepoDir := filepath.Join(baseDir, "chash-steady-nexos-repo")
	steadyV1SHA, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkNexosJS, "enterprise", steadyRepoDir, svc.HostEnvironment())
	if err != nil {
		t.Fatalf("MaterializeRepresentativeRepo(NexosJS): %v", err)
	}
	steadyRepo, _ := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", "Steady Beta Nexos Repo", "fpl/w93-steady-nexos", steadyRepoDir, "main", "", "", false)
	steadySvc, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "steady-nexos-svc",
		Framework: domain.FrameworkNexosJS, CompositionMode: "enterprise", RepoID: steadyRepo.RepoID, Branch: "main",
	})

	primEnv, _ := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: nodeSvc.ServiceID, ServerID: srvA.ServerID,
		Name: "ConsistentHash Primary Alpha", Kind: "production", Domain: primaryDomain, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})
	peerEnv, _ := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: nodeSvc.ServiceID, ServerID: srvB.ServerID,
		Name: "ConsistentHash Peer Beta", Kind: "production", Domain: peerDomain, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})
	steadyEnv, _ := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: steadySvc.ServiceID, ServerID: srvB.ServerID,
		Name: "Steady Co-Tenant Beta", Kind: "production", Domain: steadyDomain, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})

	_, _ = svc.PutEnvSecret(ctx, admin, org.OrgID, primEnv.EnvID, "APP_SECRET", "vault_w93_chash_primary_secret")
	_, _ = svc.PutEnvSecret(ctx, admin, org.OrgID, peerEnv.EnvID, "APP_SECRET", "vault_w93_chash_peer_secret")
	_, _ = svc.PutEnvSecret(ctx, admin, org.OrgID, steadyEnv.EnvID, "APP_SECRET", "vault_w93_steady_secret")

	for _, dep := range []struct {
		env domain.Environment
		sha string
	}{
		{primEnv, v1SHA},
		{peerEnv, v1SHA},
		{steadyEnv, steadyV1SHA},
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
		auto := true
		if _, terr := svc.IssueDomainTLSWithOptions(ctx, admin, control.IssueDomainTLSInput{
			OrgID: org.OrgID, EnvID: dep.env.EnvID, Domain: dep.env.Domain,
			IssuerMode: "acme_local_ca", ChallengeType: "http-01", ContactEmail: "ops@firstprinciplelab.test", AutoRenew: &auto,
		}); terr != nil {
			t.Fatalf("IssueDomainTLS(%s): %v", dep.env.Domain, terr)
		}
	}

	rootPool := x509.NewCertPool()
	rootPool.AddCert(svc.ActiveACMERootCertificate())
	sniClient := func(httpsPort int, sniDomain string) *http.Client {
		return &http.Client{
			Timeout: 4 * time.Second,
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

	// Seed distinct container-scoped /items markers on Host Alpha and Host Beta over TLS 1.3 SNI!
	for _, seed := range []struct {
		httpsPort int
		dom       string
		origin    string
	}{
		{hostA.httpsPort, primaryDomain, "alpha-chash-01"},
		{hostB.httpsPort, peerDomain, "beta-chash-02"},
	} {
		cli := sniClient(seed.httpsPort, seed.dom)
		resp, sErr := cli.Post("https://"+seed.dom+"/items", "application/json",
			strings.NewReader(fmt.Sprintf(`{"key":"host_origin","value":%q}`, seed.origin)))
		if sErr != nil || (resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK) {
			t.Fatalf("seed /items on %s failed: %+v err=%v", seed.dom, resp, sErr)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		cli.CloseIdleConnections()
	}

	var primaryReads, steadyReads, totalDrops atomic.Int64
	stopProbe := make(chan struct{})
	var probeWG sync.WaitGroup
	probeWG.Add(2)

	go func() {
		defer probeWG.Done()
		cli := sniClient(hostA.httpsPort, primaryDomain)
		defer cli.CloseIdleConnections()
		for {
			select {
			case <-stopProbe:
				return
			default:
			}
			resp, rErr := cli.Get("https://" + primaryDomain + "/healthz")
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

	rep, err := svc.RunMultiHostConsistentHashDrainAndStickyRebalance(ctx, admin, control.MultiHostConsistentHashDrainInput{
		OrgID:               org.OrgID,
		PrimaryEnvID:        primEnv.EnvID,
		PeerEnvID:           peerEnv.EnvID,
		PrimaryProbeBaseURL: fmt.Sprintf("https://127.0.0.1:%d", hostA.httpsPort),
		ProbePath:           "/items",
		PeerTargetURL:       fmt.Sprintf("http://%s:%d", hostB.bridgeIP, hostB.httpPort),
		PeerMarker:          "beta-chash-02",
		ProbesPerSession:    4,
	})
	if err != nil {
		t.Fatalf("RunMultiHostConsistentHashDrainAndStickyRebalance: %v", err)
	}
	if rep.Verdict != "CONSISTENT_HASH_PINNED_DRAIN_SPILLOVER_AND_REBALANCED" ||
		rep.SteadyStickinessMismatches != 0 ||
		rep.PrimaryPinnedSessions < 2 ||
		rep.PeerPinnedSessions < 2 ||
		!rep.PeerDrainingVerified ||
		rep.DrainSpilloverPeerHits != 0 ||
		rep.DrainSpilloverErrors != 0 ||
		rep.DrainSpilloverPrimaryHits != 48 ||
		!rep.RebalanceStickinessOK ||
		rep.RebalancePeerRestored != rep.PeerPinnedSessions {
		t.Fatalf("unexpected ConsistentHash Drain & Rebalance report: %+v", rep)
	}

	// Co-verify Wave 93 HostAgent RPCs (ReverseFactor 593rd & OrlinLinMinCost 594th) on both OpenSSH hosts!
	for _, srv := range []domain.Server{srvA, srvB} {
		rfProof, rErr := svc.RunOrgReverseFactorCertify(ctx, admin, control.RunReverseFactorInput{
			OrgID: org.OrgID, ServerID: srv.ServerID, ScannerName: "sshd-chash-593-" + srv.Name, Preset: "clean_reverse_factor_dawg_lsm",
		})
		if rErr != nil || !rfProof.HostAgentVerified || !rfProof.GateReverseFactorSafe {
			t.Fatalf("ReverseFactor(593rd) HostAgent RPC on %s failed: %+v err=%v", srv.Name, rfProof, rErr)
		}
		olProof, oErr := svc.RunOrgOrlinLinMinCostCertify(ctx, admin, control.RunOrlinLinMinCostInput{
			OrgID: org.OrgID, ServerID: srv.ServerID, TopologyName: "sshd-chash-594-" + srv.Name, Preset: "orlin_strongly_poly_optimal",
		})
		if oErr != nil || !olProof.HostAgentVerified || !olProof.GateOrlinLinMinCostSafe {
			t.Fatalf("OrlinLinMinCost(594th) HostAgent RPC on %s failed: %+v err=%v", srv.Name, olProof, oErr)
		}
	}

	close(stopProbe)
	probeWG.Wait()

	if drops := totalDrops.Load(); drops != 0 {
		t.Fatalf("expected 0 TLS 1.3 SNI drops across ConsistentHash Drain & Rebalance, got %d", drops)
	}
	t.Logf("PASS: ConsistentHash Session-Affinity Drain Spillover & Ring Rebalance E2E (pinned=%d/%d, drain=%d/%d, restored=%d/%d, primaryReads=%d, steadyReads=%d, drops=0)",
		rep.PrimaryPinnedSessions, rep.PeerPinnedSessions, rep.DrainSpilloverPrimaryHits, rep.DrainSpilloverPeerHits,
		rep.RebalancePeerRestored, rep.PeerPinnedSessions, primaryReads.Load(), steadyReads.Load())
}
