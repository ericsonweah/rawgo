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

// TestDisposableSSHDMultiHostActiveActiveOutlierEjectionCooldownAndAutoReadmissionE2E
// exercises on TWO independent disposable linux/amd64 OpenSSH containers (`Host Alpha` + `Host Beta`
// provisioned via `run-authorized-hostinger-cutover.sh`):
//  1. Deploys `RawNode` `v1.0.0` (`aa-primary.wave92.pilot.internal`) on `Host Alpha`, `RawNode` `v2.0.0`
//     (`aa-peer.wave92.pilot.internal`) on `Host Beta`, and a steady co-tenant `NexosJs`
//     (`steady-beta.wave92.pilot.internal`) on `Host Beta` with RFC 8555 `http-01` ACME TLS 1.3 SNI.
//  2. Runs `RunMultiHostActiveActiveOutlierEjectionAndReadmission`:
//     - Phase 1 (Steady Active-Active): Proves balanced round-robin serving across `Host Alpha` + `Host Beta`.
//     - Phase 2 (Transient 503 Fault Burst & Zero-Drop Outlier Ejection): Injects 100% HTTP 503 on `Host Beta`,
//       proves proxy retry failover onto `Host Alpha` keeps user-visible 5xx at **0** while ejecting `Host Beta`
//       after `Consecutive5xxThreshold=3` (`PeerEjectedVerified == true`, `MaxEjectionPercent=50` panic protection).
//     - Phase 3 (Circuit-Breaker Cooldown Hold): Clears the 503 fault on `Host Beta` inside the active cooldown
//       window and proves `Host Beta` receives **0** hits (`100%` `Host Alpha`) until cooldown expires.
//     - Phase 4 (Automatic Re-Admission): Once cooldown elapses, proves `Host Beta` automatically re-enters
//       healthy active-active rotation (`PeerReadmittedVerified == true`, `HealthTransitionsTotal >= 2`).
//  3. Co-verifies Wave 92 `ColussiHancart` (589th) & `GoldbergTarjanRadix` (590th — 590th Milestone!)
//     HostAgent RPCs across both OpenSSH hosts with **0 TLS 1.3 SNI drops** throughout!
func TestDisposableSSHDMultiHostActiveActiveOutlierEjectionCooldownAndAutoReadmissionE2E(t *testing.T) {
	for _, bin := range []string{"docker", "ssh-keygen", "ssh", "python3", "git"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s not installed; skipping OpenSSH Active-Active Outlier Ejection E2E", bin)
		}
	}
	if err := exec.Command("docker", "image", "inspect", "rf-sshd-vps:local").Run(); err != nil {
		t.Skip("rf-sshd-vps:local image not present; skipping OpenSSH Active-Active Outlier Ejection E2E")
	}

	ctx := context.Background()
	baseDir := t.TempDir()
	dataDir := filepath.Join(baseDir, "w92-outlier-cp")
	kitAlpha := filepath.Join(baseDir, "w92-alpha-kit")
	kitBeta := filepath.Join(baseDir, "w92-beta-kit")

	appRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve appRoot: %v", err)
	}
	rawgoRoot, err := filepath.Abs(filepath.Join(appRoot, "..", ".."))
	if err != nil {
		t.Fatalf("resolve rawgoRoot: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-w92-outlier-cli")
	buildCmd := exec.CommandContext(ctx, "go", "build", "-o", cliBin, "./cmd/rawxforge")
	buildCmd.Dir = appRoot
	if out, berr := buildCmd.CombinedOutput(); berr != nil {
		t.Fatalf("go build rawxforge CLI: %v\n%s", berr, string(out))
	}

	const (
		primaryDomain  = "aa-primary.wave92.pilot.internal"
		peerDomain     = "aa-peer.wave92.pilot.internal"
		steadyDomain   = "steady-beta.wave92.pilot.internal"
		agentBinOnHost = "/var/lib/rawxforge/bin/rawxforge-agent"
	)

	for _, k := range []struct {
		dir  string
		id   string
		name string
	}{
		{kitAlpha, "srv_sshd_w92_alpha_01", "sshd-w92-alpha-01"},
		{kitBeta, "srv_sshd_w92_beta_02", "sshd-w92-beta-02"},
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
			cname:     fmt.Sprintf("rf-sshd-w92-%s-%d", tag, time.Now().UnixNano()%100000),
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

	hostA := bootHost("aa-alpha", kitAlpha)
	hostB := bootHost("aa-beta", kitBeta)

	svc, err := control.New(control.Options{
		AppRoot:            appRoot,
		RawGoRoot:          rawgoRoot,
		DataDir:            dataDir,
		HTTPAddr:           "127.0.0.1:0",
		BootstrapToken:     "rfboot_w92_outlier_0123456789abcdef",
		AllowLocalFixtures: true,
	})
	if err != nil {
		t.Fatalf("control.New: %v", err)
	}
	if err := svc.Start(ctx); err != nil {
		t.Fatalf("svc.Start: %v", err)
	}
	defer func() { _ = svc.Shutdown(context.Background()) }()

	admin, _, err := svc.BootstrapFirstAdmin(ctx, "rfboot_w92_outlier_0123456789abcdef", "w92-outlier@firstprinciplelab.test", "Wave 92 Outlier Architect", "FirstPrinciple#2026!", "Bootstrap Org")
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}
	org, err := svc.CreateOrganization(ctx, admin, "Wave 92 Active-Active Outlier Lab", "w92-outlier@firstprinciplelab.test", "scale")
	if err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}

	srvA, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "sshd-w92-alpha-01", "us-east", fmt.Sprintf("127.0.0.1:%d", hostA.rpcPort), hostA.rawToken, hostA.certPEM)
	if err != nil || srvA.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer(Alpha): %+v err=%v", srvA, err)
	}
	srvB, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "sshd-w92-beta-02", "eu-central", fmt.Sprintf("127.0.0.1:%d", hostB.rpcPort), hostB.rawToken, hostB.certPEM)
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

	proj, _ := svc.CreateProject(ctx, admin, org.OrgID, "Wave 92 Active-Active Project", "Outlier Ejection, Cooldown & Auto Re-Admission")

	nodeRepoDir := filepath.Join(baseDir, "aa-rawnode-repo")
	v1SHA, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", nodeRepoDir, svc.HostEnvironment())
	if err != nil {
		t.Fatalf("MaterializeRepresentativeRepo(RawNode): %v", err)
	}
	v2SHA, err := profiles.CommitRepoReleaseVariant(ctx, domain.FrameworkRawNode, nodeRepoDir, "v2.0.0", false, 0, 0)
	if err != nil {
		t.Fatalf("CommitRepoReleaseVariant(RawNode v2): %v", err)
	}
	nodeRepo, _ := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", "Active-Active RawNode Repo", "fpl/w92-aa-node", nodeRepoDir, "main", "", "", false)
	nodeSvc, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "aa-node-svc",
		Framework: domain.FrameworkRawNode, CompositionMode: "mvc", RepoID: nodeRepo.RepoID, Branch: "main",
	})

	steadyRepoDir := filepath.Join(baseDir, "aa-steady-nexos-repo")
	steadyV1SHA, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkNexosJS, "enterprise", steadyRepoDir, svc.HostEnvironment())
	if err != nil {
		t.Fatalf("MaterializeRepresentativeRepo(NexosJS): %v", err)
	}
	steadyRepo, _ := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", "Steady Beta Nexos Repo", "fpl/w92-steady-nexos", steadyRepoDir, "main", "", "", false)
	steadySvc, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "steady-nexos-svc",
		Framework: domain.FrameworkNexosJS, CompositionMode: "enterprise", RepoID: steadyRepo.RepoID, Branch: "main",
	})

	primEnv, err := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: nodeSvc.ServiceID, ServerID: srvA.ServerID,
		Name: "Active-Active Primary Alpha", Kind: "production", Domain: primaryDomain, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})
	if err != nil {
		t.Fatalf("CreateEnvironment(Primary): %v", err)
	}
	peerEnv, err := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: nodeSvc.ServiceID, ServerID: srvB.ServerID,
		Name: "Active-Active Peer Beta", Kind: "production", Domain: peerDomain, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})
	if err != nil {
		t.Fatalf("CreateEnvironment(Peer): %v", err)
	}
	steadyEnv, err := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: steadySvc.ServiceID, ServerID: srvB.ServerID,
		Name: "Steady Co-Tenant Beta", Kind: "production", Domain: steadyDomain, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})
	if err != nil {
		t.Fatalf("CreateEnvironment(Steady): %v", err)
	}

	_, _ = svc.PutEnvSecret(ctx, admin, org.OrgID, primEnv.EnvID, "APP_SECRET", "vault_w92_aa_primary_secret")
	_, _ = svc.PutEnvSecret(ctx, admin, org.OrgID, peerEnv.EnvID, "APP_SECRET", "vault_w92_aa_peer_secret")
	_, _ = svc.PutEnvSecret(ctx, admin, org.OrgID, steadyEnv.EnvID, "APP_SECRET", "vault_w92_steady_secret")

	for _, dep := range []struct {
		env domain.Environment
		sha string
	}{
		{primEnv, v1SHA},
		{peerEnv, v2SHA},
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

	// Seed distinct durable /items markers on Host Alpha and Host Beta over TLS 1.3 SNI before pooling!
	for _, seed := range []struct {
		httpsPort int
		dom       string
		origin    string
	}{
		{hostA.httpsPort, primaryDomain, "alpha-primary-01"},
		{hostB.httpsPort, peerDomain, "beta-peer-02"},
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

	// Execute full Multi-Host Active-Active Outlier Ejection, Cooldown Hold & Auto Re-Admission Drill over TLS 1.3!
	rep, err := svc.RunMultiHostActiveActiveOutlierEjectionAndReadmission(ctx, admin, control.MultiHostActiveActiveOutlierInput{
		OrgID:                   org.OrgID,
		PrimaryEnvID:            primEnv.EnvID,
		PeerEnvID:               peerEnv.EnvID,
		PrimaryProbeBaseURL:     fmt.Sprintf("https://127.0.0.1:%d", hostA.httpsPort),
		ProbePath:               "/items",
		PeerTargetURL:           fmt.Sprintf("http://%s:%d", hostB.bridgeIP, hostB.httpPort),
		PeerMarker:              "beta-peer-02",
		Consecutive5xxThreshold: 3,
		CooldownMS:              2800,
		SteadyProbeCount:        20,
		FaultBurstCount:         12,
		CooldownProbeCount:      12,
		ReadmissionProbeCount:   20,
	})
	if err != nil {
		t.Fatalf("RunMultiHostActiveActiveOutlierEjectionAndReadmission: %v", err)
	}
	if rep.Verdict != "ACTIVE_ACTIVE_OUTLIER_EJECTED_HELD_AND_READMITTED" ||
		!rep.PeerEjectedVerified ||
		!rep.PeerReadmittedVerified ||
		rep.FaultBurst5xxCount != 0 ||
		rep.FaultBurst200Count != 12 ||
		rep.CooldownPeerHits != 0 ||
		rep.CooldownPrimaryHits != 12 ||
		rep.SteadyPrimaryHits < 6 ||
		rep.SteadyPeerHits < 6 ||
		rep.ReadmissionPrimaryHits < 6 ||
		rep.ReadmissionPeerHits < 6 ||
		rep.RetryAttemptsRecorded < 3 ||
		rep.HealthTransitionsTotal < 2 {
		t.Fatalf("unexpected Active-Active Outlier Ejection report: %+v", rep)
	}

	// Co-verify Wave 92 HostAgent RPCs (ColussiHancart 589th & GoldbergTarjanRadix 590th Milestone!) on both hosts!
	for _, srv := range []domain.Server{srvA, srvB} {
		chProof, cErr := svc.RunOrgColussiHancartCertify(ctx, admin, control.RunColussiHancartInput{
			OrgID: org.OrgID, ServerID: srv.ServerID, ScannerName: "sshd-aa-589-" + srv.Name, Preset: "clean_colussi_hancart_partition_lsm",
		})
		if cErr != nil || !chProof.HostAgentVerified || !chProof.GateColussiHancartSafe {
			t.Fatalf("ColussiHancart(589th) HostAgent RPC on %s failed: %+v err=%v", srv.Name, chProof, cErr)
		}
		gtProof, gErr := svc.RunOrgGoldbergTarjanRadixCertify(ctx, admin, control.RunGoldbergTarjanRadixInput{
			OrgID: org.OrgID, ServerID: srv.ServerID, TopologyName: "sshd-aa-590-" + srv.Name, Preset: "goldberg_tarjan_radix_590th_optimal",
		})
		if gErr != nil || !gtProof.HostAgentVerified || !gtProof.Milestone590Reached || !gtProof.GateGoldbergTarjanRadixSafe {
			t.Fatalf("GoldbergTarjanRadix(590th Milestone!) HostAgent RPC on %s failed: %+v err=%v", srv.Name, gtProof, gErr)
		}
	}

	close(stopProbe)
	probeWG.Wait()

	if drops := totalDrops.Load(); drops != 0 {
		t.Fatalf("expected 0 TLS 1.3 SNI drops across Active-Active Outlier Ejection, Cooldown & Auto Re-Admission, got %d", drops)
	}
	t.Logf("PASS: Active-Active Outlier Ejection, Cooldown Hold & Auto Re-Admission E2E (steady=%d/%d, fault200=%d/0, cooldown=%d/%d, readmit=%d/%d, primaryReads=%d, steadyReads=%d, drops=0)",
		rep.SteadyPrimaryHits, rep.SteadyPeerHits, rep.FaultBurst200Count, rep.CooldownPrimaryHits, rep.CooldownPeerHits,
		rep.ReadmissionPrimaryHits, rep.ReadmissionPeerHits, primaryReads.Load(), steadyReads.Load())
}
