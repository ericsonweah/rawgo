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

// TestDisposableSSHDMultiHostLeastInFlightSlowBackendAbsorptionAndMaxInFlightSpilloverE2E
// exercises on two independent disposable linux/amd64 OpenSSH containers (`rf-sshd-vps:local`):
//  1. Enrolls Host Alpha + Host Beta via `run-authorized-hostinger-cutover.sh`, deploys RawNode on both
//     (`lif-primary.wave94.pilot.internal` + `lif-peer.wave94.pilot.internal`) plus steady co-tenant NexosJs
//     (`steady-beta.wave94.pilot.internal`), issues RFC 8555 `http-01` ACME TLS 1.3 SNI certificates, and
//     seeds distinct container-scoped `/items` markers (`alpha-lif-01` vs `beta-lif-02`).
//  2. Configures `BalancerLeastInFlight` across Host Alpha + Host Beta (`PrimaryMaxInFlight: 64`,
//     `PeerMaxInFlight: 2`), verifying balanced 50/50 sequential tie-break routing when both hosts are fast.
//  3. Injects a 380ms Chaos GameDay latency fault on Host Beta (`/items`), then drives 48 concurrent TLS 1.3
//     SNI requests (`12` workers x `4`), proving `MaxInFlight: 2` + `BalancerLeastInFlight` dynamically absorb
//     >= 75% of the burst onto fast Host Alpha with `0` user-visible timeouts or `5xx`s!
//  4. Aborts the Chaos GameDay latency fault, proving automatic rebalance back across both hosts, co-verifies
//     Wave 94 HostAgent RPCs (`597th` AllauzenRaffinot + `598th` TardosMinCost) on both OpenSSH hosts, and
//     asserts `0` TLS 1.3 SNI drops across continuous `/healthz` probers!
func TestDisposableSSHDMultiHostLeastInFlightSlowBackendAbsorptionAndMaxInFlightSpilloverE2E(t *testing.T) {
	for _, bin := range []string{"docker", "ssh-keygen", "ssh", "python3", "git"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s not installed; skipping Multi-Host LeastInFlight Slow-Backend Spillover E2E", bin)
		}
	}
	if err := exec.Command("docker", "image", "inspect", "rf-sshd-vps:local").Run(); err != nil {
		t.Skip("rf-sshd-vps:local image not present; skipping Multi-Host LeastInFlight Slow-Backend Spillover E2E")
	}

	ctx := context.Background()
	baseDir := t.TempDir()
	dataDir := filepath.Join(baseDir, "w94-lif-cp")
	kitAlpha := filepath.Join(baseDir, "w94-lif-kit-alpha")
	kitBeta := filepath.Join(baseDir, "w94-lif-kit-beta")

	appRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve appRoot: %v", err)
	}
	rawgoRoot, err := filepath.Abs(filepath.Join(appRoot, "..", ".."))
	if err != nil {
		t.Fatalf("resolve rawgoRoot: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-w94-lif-cli")
	buildCmd := exec.CommandContext(ctx, "go", "build", "-o", cliBin, "./cmd/rawxforge")
	buildCmd.Dir = appRoot
	if out, berr := buildCmd.CombinedOutput(); berr != nil {
		t.Fatalf("go build rawxforge CLI: %v\n%s", berr, string(out))
	}

	const (
		primaryDomain  = "lif-primary.wave94.pilot.internal"
		peerDomain     = "lif-peer.wave94.pilot.internal"
		steadyDomain   = "steady-beta.wave94.pilot.internal"
		agentBinOnHost = "/var/lib/rawxforge/bin/rawxforge-agent"
	)

	for _, k := range []struct {
		dir  string
		id   string
		name string
	}{
		{kitAlpha, "srv_sshd_w94_alpha_01", "sshd-w94-alpha-01"},
		{kitBeta, "srv_sshd_w94_beta_02", "sshd-w94-beta-02"},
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
			cname:     fmt.Sprintf("rf-sshd-w94-%s-%d", tag, time.Now().UnixNano()%100000),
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

	hostA := bootHost("lif-alpha", kitAlpha)
	hostB := bootHost("lif-beta", kitBeta)

	svc, err := control.New(control.Options{
		AppRoot:            appRoot,
		RawGoRoot:          rawgoRoot,
		DataDir:            dataDir,
		HTTPAddr:           "127.0.0.1:0",
		BootstrapToken:     "rfboot_w94_lif_0123456789abcdef",
		AllowLocalFixtures: true,
	})
	if err != nil {
		t.Fatalf("control.New: %v", err)
	}
	if err := svc.Start(ctx); err != nil {
		t.Fatalf("svc.Start: %v", err)
	}
	defer func() { _ = svc.Shutdown(context.Background()) }()

	admin, _, err := svc.BootstrapFirstAdmin(ctx, "rfboot_w94_lif_0123456789abcdef", "w94-lif@firstprinciplelab.test", "Wave 94 LeastInFlight Architect", "FirstPrinciple#2026!", "Bootstrap Org")
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}
	org, err := svc.CreateOrganization(ctx, admin, "Wave 94 LeastInFlight Lab", "w94-lif@firstprinciplelab.test", "scale")
	if err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}

	srvA, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "sshd-w94-alpha-01", "us-east", fmt.Sprintf("127.0.0.1:%d", hostA.rpcPort), hostA.rawToken, hostA.certPEM)
	if err != nil || srvA.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer(Alpha): %+v err=%v", srvA, err)
	}
	srvB, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "sshd-w94-beta-02", "eu-central", fmt.Sprintf("127.0.0.1:%d", hostB.rpcPort), hostB.rawToken, hostB.certPEM)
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

	proj, _ := svc.CreateProject(ctx, admin, org.OrgID, "Wave 94 LeastInFlight Project", "Slow-Backend Absorption & MaxInFlight Spillover")

	nodeRepoDir := filepath.Join(baseDir, "lif-rawnode-repo")
	v1SHA, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", nodeRepoDir, svc.HostEnvironment())
	if err != nil {
		t.Fatalf("MaterializeRepresentativeRepo(RawNode): %v", err)
	}
	nodeRepo, _ := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", "LeastInFlight RawNode Repo", "fpl/w94-lif-node", nodeRepoDir, "main", "", "", false)
	nodeSvc, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "lif-node-svc",
		Framework: domain.FrameworkRawNode, CompositionMode: "mvc", RepoID: nodeRepo.RepoID, Branch: "main",
	})

	steadyRepoDir := filepath.Join(baseDir, "lif-steady-nexos-repo")
	steadyV1SHA, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkNexosJS, "enterprise", steadyRepoDir, svc.HostEnvironment())
	if err != nil {
		t.Fatalf("MaterializeRepresentativeRepo(NexosJS): %v", err)
	}
	steadyRepo, _ := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", "Steady Beta Nexos Repo", "fpl/w94-steady-nexos", steadyRepoDir, "main", "", "", false)
	steadySvc, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "steady-nexos-svc",
		Framework: domain.FrameworkNexosJS, CompositionMode: "enterprise", RepoID: steadyRepo.RepoID, Branch: "main",
	})

	primEnv, _ := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: nodeSvc.ServiceID, ServerID: srvA.ServerID,
		Name: "LeastInFlight Primary Alpha", Kind: "production", Domain: primaryDomain, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})
	peerEnv, _ := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: nodeSvc.ServiceID, ServerID: srvB.ServerID,
		Name: "LeastInFlight Peer Beta", Kind: "production", Domain: peerDomain, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})
	steadyEnv, _ := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: steadySvc.ServiceID, ServerID: srvB.ServerID,
		Name: "Steady Co-Tenant Beta", Kind: "production", Domain: steadyDomain, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})

	_, _ = svc.PutEnvSecret(ctx, admin, org.OrgID, primEnv.EnvID, "APP_SECRET", "vault_w94_lif_primary_secret")
	_, _ = svc.PutEnvSecret(ctx, admin, org.OrgID, peerEnv.EnvID, "APP_SECRET", "vault_w94_lif_peer_secret")
	_, _ = svc.PutEnvSecret(ctx, admin, org.OrgID, steadyEnv.EnvID, "APP_SECRET", "vault_w94_steady_secret")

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

	// Seed distinct container-scoped /items markers on Host Alpha and Host Beta over TLS 1.3 SNI!
	for _, seed := range []struct {
		httpsPort int
		dom       string
		origin    string
	}{
		{hostA.httpsPort, primaryDomain, "alpha-lif-01"},
		{hostB.httpsPort, peerDomain, "beta-lif-02"},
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

	// Configure BalancerLeastInFlight across Host Alpha + Host Beta with PeerMaxInFlight=2!
	cfgResp, err := svc.ConfigureMultiHostLeastInFlightPool(ctx, admin, control.ConfigureMultiHostLeastInFlightInput{
		OrgID:              org.OrgID,
		PrimaryEnvID:       primEnv.EnvID,
		PrimaryMaxInFlight: 64,
		PeerEnabled:        true,
		PeerTargetURL:      fmt.Sprintf("http://%s:%d", hostB.bridgeIP, hostB.httpPort),
		PeerHostHeader:     peerDomain,
		PeerMaxInFlight:    2,
	})
	if err != nil || cfgResp.Balancer != "least_in_flight" || cfgResp.TotalBackends != 2 {
		t.Fatalf("ConfigureMultiHostLeastInFlightPool failed: %+v err=%v", cfgResp, err)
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

	probeItemsCLI := sniClient(hostA.httpsPort, primaryDomain)
	defer probeItemsCLI.CloseIdleConnections()

	// Phase 1: Steady balanced routing when both Host Alpha and Host Beta are low-latency!
	steadyAlpha, steadyBeta := 0, 0
	for i := 0; i < 20; i++ {
		resp, pErr := probeItemsCLI.Get("https://" + primaryDomain + "/items")
		if pErr != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("steady /items probe %d failed: %+v err=%v", i, resp, pErr)
		}
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		s := string(body)
		if strings.Contains(s, "alpha-lif-01") {
			steadyAlpha++
		} else if strings.Contains(s, "beta-lif-02") {
			steadyBeta++
		}
	}
	if steadyAlpha < 6 || steadyBeta < 6 {
		t.Fatalf("expected balanced steady LeastInFlight tie-breaking across both hosts, got alpha=%d beta=%d", steadyAlpha, steadyBeta)
	}

	// Phase 2: Inject 380ms Chaos GameDay latency fault on Host Beta (/items) and fire 48 concurrent requests!
	gd, err := svc.StartEnvChaosGameDay(ctx, admin, control.StartChaosGameDayInput{
		OrgID:             org.OrgID,
		EnvID:             peerEnv.EnvID,
		Name:              "wave94-beta-slow-backend-380ms",
		Seed:              94600,
		FaultType:         "latency",
		RoutePattern:      "/items",
		Probability:       1.0,
		LatencyMS:         380,
		DurationSeconds:   180,
		MaxInjectedFaults: 5000,
	})
	if err != nil {
		t.Fatalf("StartEnvChaosGameDay(Host Beta 380ms): %v", err)
	}

	var burstAlpha, burstBeta, burstErrors atomic.Int64
	var burstWG sync.WaitGroup
	const workers = 12
	const reqsPerWorker = 4
	burstWG.Add(workers)
	for w := 0; w < workers; w++ {
		go func() {
			defer burstWG.Done()
			for r := 0; r < reqsPerWorker; r++ {
				resp, rErr := probeItemsCLI.Get("https://" + primaryDomain + "/items")
				if rErr != nil || resp.StatusCode != http.StatusOK {
					burstErrors.Add(1)
					if resp != nil && resp.Body != nil {
						_ = resp.Body.Close()
					}
					continue
				}
				body, _ := io.ReadAll(resp.Body)
				_ = resp.Body.Close()
				s := string(body)
				if strings.Contains(s, "alpha-lif-01") {
					burstAlpha.Add(1)
				} else if strings.Contains(s, "beta-lif-02") {
					burstBeta.Add(1)
				} else {
					burstErrors.Add(1)
				}
			}
		}()
	}
	burstWG.Wait()

	if errs := burstErrors.Load(); errs != 0 {
		t.Fatalf("expected 0 user-visible errors during slow-backend burst absorption, got %d", errs)
	}
	if burstAlpha.Load() < 36 {
		t.Fatalf("expected >= 75%% (36/48) of concurrent burst to spill onto fast Host Alpha under LeastInFlight + PeerMaxInFlight=2, got alpha=%d beta=%d",
			burstAlpha.Load(), burstBeta.Load())
	}

	snapResp, err := svc.InspectMultiHostLeastInFlightPool(ctx, admin, org.OrgID, primEnv.EnvID)
	if err != nil || snapResp.Balancer != "least_in_flight" || snapResp.EligibleBackends != 2 || len(snapResp.Backends) != 2 {
		t.Fatalf("InspectMultiHostLeastInFlightPool failed: %+v err=%v", snapResp, err)
	}
	foundPeerCap := false
	for _, b := range snapResp.Backends {
		if strings.HasPrefix(b.BackendID, "peer-lif-") && b.MaxInFlight == 2 {
			foundPeerCap = true
		}
	}
	if !foundPeerCap {
		t.Fatalf("expected peer backend MaxInFlight==2 in live pool snapshot: %+v", snapResp)
	}

	// Phase 3: Abort Chaos GameDay latency fault on Host Beta -> verify balanced routing resumes automatically!
	if _, err := svc.AbortEnvChaosGameDay(ctx, admin, org.OrgID, gd.GameDayID); err != nil {
		t.Fatalf("AbortEnvChaosGameDay: %v", err)
	}
	recovAlpha, recovBeta := 0, 0
	for i := 0; i < 20; i++ {
		resp, pErr := probeItemsCLI.Get("https://" + primaryDomain + "/items")
		if pErr != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("recovery /items probe %d failed: %+v err=%v", i, resp, pErr)
		}
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		s := string(body)
		if strings.Contains(s, "alpha-lif-01") {
			recovAlpha++
		} else if strings.Contains(s, "beta-lif-02") {
			recovBeta++
		}
	}
	if recovAlpha < 6 || recovBeta < 6 {
		t.Fatalf("expected balanced routing to resume after latency fault clearance, got alpha=%d beta=%d", recovAlpha, recovBeta)
	}

	// Co-verify Wave 94 HostAgent RPCs (AllauzenRaffinot 597th & TardosMinCost 598th) on both OpenSSH hosts!
	for _, srv := range []domain.Server{srvA, srvB} {
		arProof, aErr := svc.RunOrgAllauzenRaffinotCertify(ctx, admin, control.RunAllauzenRaffinotInput{
			OrgID: org.OrgID, ServerID: srv.ServerID, ScannerName: "sshd-lif-597-" + srv.Name, Preset: "clean_bom_factor_oracle",
		})
		if aErr != nil || !arProof.HostAgentVerified || !arProof.GateAllauzenRaffinotSafe {
			t.Fatalf("AllauzenRaffinot(597th) HostAgent RPC on %s failed: %+v err=%v", srv.Name, arProof, aErr)
		}
		tmProof, tErr := svc.RunOrgTardosMinCostCertify(ctx, admin, control.RunTardosMinCostInput{
			OrgID: org.OrgID, ServerID: srv.ServerID, TopologyName: "sshd-lif-598-" + srv.Name, Preset: "tardos_strongly_poly_optimal",
		})
		if tErr != nil || !tmProof.HostAgentVerified || !tmProof.GateTardosMinCostSafe {
			t.Fatalf("TardosMinCost(598th) HostAgent RPC on %s failed: %+v err=%v", srv.Name, tmProof, tErr)
		}
	}

	close(stopProbe)
	probeWG.Wait()

	if drops := totalDrops.Load(); drops != 0 {
		t.Fatalf("expected 0 TLS 1.3 SNI drops across LeastInFlight Slow-Backend Spillover & Recovery, got %d", drops)
	}
	t.Logf("PASS: Multi-Host LeastInFlight Slow-Backend Absorption & MaxInFlight Spillover E2E (steady=%d/%d, burst=%d/%d, recovery=%d/%d, primaryReads=%d, steadyReads=%d, drops=0)",
		steadyAlpha, steadyBeta, burstAlpha.Load(), burstBeta.Load(), recovAlpha, recovBeta, primaryReads.Load(), steadyReads.Load())
}
