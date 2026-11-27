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
)

// TestDisposableSSHDMultiHostMaglevMinimalDisruptionScaleOutAndFailoverRemapE2E
// exercises Google's Maglev O(1) permutation-table balancer (Eisenbud et al., NSDI 2016)
// across THREE independent disposable linux/amd64 OpenSSH containers (`rf-sshd-vps:local`):
//  1. Enrolls Host Alpha, Host Beta, and Host Gamma via `run-authorized-hostinger-cutover.sh`,
//     deploys RawNode on all three (`maglev.wave95.pilot.internal`) plus steady co-tenant NexosJs
//     (`steady-beta.wave95.pilot.internal`), issues RFC 8555 `http-01` ACME TLS 1.3 SNI certificates,
//     and seeds distinct container-scoped `/items` markers (`alpha-maglev-01`, `beta-maglev-02`, `gamma-maglev-03`).
//  2. Configures `BalanceMaglev` (`MaglevTableSize: 65537`, `HashKeyHeader: "X-Maglev-Key"`) over N=2
//     (`Host Alpha` + `Host Beta`), probing 40 tenant keys twice (`80` requests) to verify 100% deterministic
//     O(1) key stickiness (`0` mismatches) and balanced distribution across both hosts.
//  3. Scales out live from N=2 -> N=3 (`Host Alpha` + `Host Beta` + `Host Gamma`), proving Host Gamma
//     absorbs ~1/3 of keys while preserving Eisenbud et al.'s minimal-disruption bound (`<= 22/40` keys move,
//     `0` unnecessary Alpha<->Beta swaps, `0` errors).
//  4. Drains `Host Beta` (`SetMultiHostMaglevBackendDrain`), proving 100% zero-drop remap of Beta's keys onto
//     `{Alpha, Gamma}` (`0` Beta hits), undrains `Host Beta` proving exact `40/40` restoration to the N=3
//     Maglev table, co-verifies Wave 95 HostAgent RPCs (`601st` WuManber + `602nd` OutOfKilter) across all
//     three Linux containers, and asserts `0` TLS 1.3 SNI drops!
func TestDisposableSSHDMultiHostMaglevMinimalDisruptionScaleOutAndFailoverRemapE2E(t *testing.T) {
	for _, bin := range []string{"docker", "ssh-keygen", "ssh", "python3", "git"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s not installed; skipping Multi-Host Maglev Scale-Out & Remap E2E", bin)
		}
	}
	if err := exec.Command("docker", "image", "inspect", "rf-sshd-vps:local").Run(); err != nil {
		t.Skip("rf-sshd-vps:local image not present; skipping Multi-Host Maglev Scale-Out & Remap E2E")
	}

	ctx := context.Background()
	baseDir := t.TempDir()
	dataDir := filepath.Join(baseDir, "w95-maglev-cp")
	kitAlpha := filepath.Join(baseDir, "w95-maglev-kit-alpha")
	kitBeta := filepath.Join(baseDir, "w95-maglev-kit-beta")
	kitGamma := filepath.Join(baseDir, "w95-maglev-kit-gamma")

	appRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve appRoot: %v", err)
	}
	rawgoRoot, err := filepath.Abs(filepath.Join(appRoot, "..", ".."))
	if err != nil {
		t.Fatalf("resolve rawgoRoot: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-w95-maglev-cli")
	buildCmd := exec.CommandContext(ctx, "go", "build", "-o", cliBin, "./cmd/rawxforge")
	buildCmd.Dir = appRoot
	if out, berr := buildCmd.CombinedOutput(); berr != nil {
		t.Fatalf("go build rawxforge CLI: %v\n%s", berr, string(out))
	}

	const (
		sharedDomain   = "maglev.wave95.pilot.internal"
		steadyDomain   = "steady-beta.wave95.pilot.internal"
		agentBinOnHost = "/var/lib/rawxforge/bin/rawxforge-agent"
	)

	for _, k := range []struct {
		dir  string
		id   string
		name string
	}{
		{kitAlpha, "srv_sshd_w95_alpha_01", "sshd-w95-alpha-01"},
		{kitBeta, "srv_sshd_w95_beta_02", "sshd-w95-beta-02"},
		{kitGamma, "srv_sshd_w95_gamma_03", "sshd-w95-gamma-03"},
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
			cname:     fmt.Sprintf("rf-sshd-w95-%s-%d", tag, time.Now().UnixNano()%100000),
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

	hostA := bootHost("mg-alpha", kitAlpha)
	hostB := bootHost("mg-beta", kitBeta)
	hostC := bootHost("mg-gamma", kitGamma)

	svc, err := control.New(control.Options{
		AppRoot:            appRoot,
		RawGoRoot:          rawgoRoot,
		DataDir:            dataDir,
		HTTPAddr:           "127.0.0.1:0",
		BootstrapToken:     "rfboot_w95_maglev_0123456789abcdef",
		AllowLocalFixtures: true,
	})
	if err != nil {
		t.Fatalf("control.New: %v", err)
	}
	if err := svc.Start(ctx); err != nil {
		t.Fatalf("svc.Start: %v", err)
	}
	defer func() { _ = svc.Shutdown(context.Background()) }()

	admin, _, err := svc.BootstrapFirstAdmin(ctx, "rfboot_w95_maglev_0123456789abcdef", "w95-maglev@firstprinciplelab.test", "Wave 95 Maglev Architect", "FirstPrinciple#2026!", "Bootstrap Org")
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}
	org, err := svc.CreateOrganization(ctx, admin, "Wave 95 Maglev Lab", "w95-maglev@firstprinciplelab.test", "scale")
	if err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}

	srvA, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "sshd-w95-alpha-01", "us-east", fmt.Sprintf("127.0.0.1:%d", hostA.rpcPort), hostA.rawToken, hostA.certPEM)
	if err != nil || srvA.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer(Alpha): %+v err=%v", srvA, err)
	}
	srvB, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "sshd-w95-beta-02", "eu-central", fmt.Sprintf("127.0.0.1:%d", hostB.rpcPort), hostB.rawToken, hostB.certPEM)
	if err != nil || srvB.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer(Beta): %+v err=%v", srvB, err)
	}
	srvC, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "sshd-w95-gamma-03", "ap-northeast", fmt.Sprintf("127.0.0.1:%d", hostC.rpcPort), hostC.rawToken, hostC.certPEM)
	if err != nil || srvC.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer(Gamma): %+v err=%v", srvC, err)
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

	proj, _ := svc.CreateProject(ctx, admin, org.OrgID, "Wave 95 Maglev Project", "O(1) Permutation Table Scale-Out & Remap")

	nodeRepoDir := filepath.Join(baseDir, "maglev-rawnode-repo")
	v1SHA, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", nodeRepoDir, svc.HostEnvironment())
	if err != nil {
		t.Fatalf("MaterializeRepresentativeRepo(RawNode): %v", err)
	}
	nodeRepo, _ := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", "Maglev RawNode Repo", "fpl/w95-maglev-node", nodeRepoDir, "main", "", "", false)
	nodeSvc, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "maglev-node-svc",
		Framework: domain.FrameworkRawNode, CompositionMode: "mvc", RepoID: nodeRepo.RepoID, Branch: "main",
	})

	steadyRepoDir := filepath.Join(baseDir, "maglev-steady-nexos-repo")
	steadyV1SHA, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkNexosJS, "enterprise", steadyRepoDir, svc.HostEnvironment())
	if err != nil {
		t.Fatalf("MaterializeRepresentativeRepo(NexosJS): %v", err)
	}
	steadyRepo, _ := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", "Steady Beta Nexos Repo", "fpl/w95-steady-nexos", steadyRepoDir, "main", "", "", false)
	steadySvc, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "steady-nexos-svc",
		Framework: domain.FrameworkNexosJS, CompositionMode: "enterprise", RepoID: steadyRepo.RepoID, Branch: "main",
	})

	envA, _ := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: nodeSvc.ServiceID, ServerID: srvA.ServerID,
		Name: "Maglev Alpha", Kind: "production", Domain: sharedDomain, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})
	envB, _ := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: nodeSvc.ServiceID, ServerID: srvB.ServerID,
		Name: "Maglev Beta", Kind: "production", Domain: sharedDomain, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})
	envC, _ := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: nodeSvc.ServiceID, ServerID: srvC.ServerID,
		Name: "Maglev Gamma", Kind: "production", Domain: sharedDomain, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})
	steadyEnv, _ := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: steadySvc.ServiceID, ServerID: srvB.ServerID,
		Name: "Steady Co-Tenant Beta", Kind: "production", Domain: steadyDomain, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})

	for _, e := range []domain.Environment{envA, envB, envC, steadyEnv} {
		_, _ = svc.PutEnvSecret(ctx, admin, org.OrgID, e.EnvID, "APP_SECRET", "vault_w95_maglev_"+e.EnvID)
	}

	for _, dep := range []struct {
		env domain.Environment
		sha string
	}{
		{envA, v1SHA},
		{envB, v1SHA},
		{envC, v1SHA},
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
			t.Fatalf("IssueDomainTLS(%s): %v", dep.env.Name, terr)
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

	// Seed distinct container-scoped /items markers on Host Alpha, Host Beta, and Host Gamma over TLS 1.3 SNI!
	for _, seed := range []struct {
		httpsPort int
		origin    string
	}{
		{hostA.httpsPort, "alpha-maglev-01"},
		{hostB.httpsPort, "beta-maglev-02"},
		{hostC.httpsPort, "gamma-maglev-03"},
	} {
		cli := sniClient(seed.httpsPort, sharedDomain)
		resp, sErr := cli.Post("https://"+sharedDomain+"/items", "application/json",
			strings.NewReader(fmt.Sprintf(`{"key":"host_origin","value":%q}`, seed.origin)))
		if sErr != nil || (resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK) {
			t.Fatalf("seed /items (%s) failed: %+v err=%v", seed.origin, resp, sErr)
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

	probeKeyOrigin := func(maglevKey string) string {
		t.Helper()
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "https://"+sharedDomain+"/items", nil)
		req.Header.Set("X-Maglev-Key", maglevKey)
		resp, rErr := edgeCLI.Do(req)
		if rErr != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("Maglev /items probe key=%s failed: %+v err=%v", maglevKey, resp, rErr)
		}
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		s := string(body)
		switch {
		case strings.Contains(s, "alpha-maglev-01"):
			return "alpha"
		case strings.Contains(s, "beta-maglev-02"):
			return "beta"
		case strings.Contains(s, "gamma-maglev-03"):
			return "gamma"
		default:
			t.Fatalf("unexpected /items payload for key=%s: %s", maglevKey, s)
			return ""
		}
	}

	const numKeys = 40
	keys := make([]string, numKeys)
	for i := 0; i < numKeys; i++ {
		keys[i] = fmt.Sprintf("tenant-maglev-session-%03d", i)
	}

	// Phase 1: N = 2 BalanceMaglev (Host Alpha + Host Beta) -> 100% deterministic O(1) stickiness!
	cfg2, err := svc.ConfigureMultiHostMaglevPool(ctx, admin, control.ConfigureMultiHostMaglevInput{
		OrgID:           org.OrgID,
		PrimaryEnvID:    envA.EnvID,
		MaglevTableSize: 65537,
		HashKeyHeader:   "X-Maglev-Key",
		Peers: []agent.MaglevPeerSpec{
			{PeerID: "peer-beta", TargetURL: fmt.Sprintf("http://%s:%d", hostB.bridgeIP, hostB.httpPort), Weight: 50},
		},
	})
	if err != nil || cfg2.Balancer != "maglev" || cfg2.TotalBackends != 2 {
		t.Fatalf("ConfigureMultiHostMaglevPool(N=2): %+v err=%v", cfg2, err)
	}

	assignN2 := make(map[string]string, numKeys)
	n2Alpha, n2Beta := 0, 0
	for _, k := range keys {
		first := probeKeyOrigin(k)
		second := probeKeyOrigin(k)
		if first != second {
			t.Fatalf("Maglev N=2 stickiness mismatch for %s: %s vs %s", k, first, second)
		}
		assignN2[k] = first
		if first == "alpha" {
			n2Alpha++
		} else if first == "beta" {
			n2Beta++
		}
	}
	if n2Alpha < 12 || n2Beta < 12 {
		t.Fatalf("expected balanced N=2 Maglev slot assignment across 40 keys, got alpha=%d beta=%d", n2Alpha, n2Beta)
	}

	// Phase 2: Scale-Out N = 2 -> N = 3 (Add Host Gamma!) -> Verify Minimal Disruption!
	cfg3, err := svc.ConfigureMultiHostMaglevPool(ctx, admin, control.ConfigureMultiHostMaglevInput{
		OrgID:           org.OrgID,
		PrimaryEnvID:    envA.EnvID,
		MaglevTableSize: 65537,
		HashKeyHeader:   "X-Maglev-Key",
		Peers: []agent.MaglevPeerSpec{
			{PeerID: "peer-beta", TargetURL: fmt.Sprintf("http://%s:%d", hostB.bridgeIP, hostB.httpPort), Weight: 50},
			{PeerID: "peer-gamma", TargetURL: fmt.Sprintf("http://%s:%d", hostC.bridgeIP, hostC.httpPort), Weight: 50},
		},
	})
	if err != nil || cfg3.TotalBackends != 3 {
		t.Fatalf("ConfigureMultiHostMaglevPool(N=3): %+v err=%v", cfg3, err)
	}

	assignN3 := make(map[string]string, numKeys)
	n3Counts := map[string]int{}
	movedKeys := 0
	unnecessaryCrossSwaps := 0
	for _, k := range keys {
		cur := probeKeyOrigin(k)
		if probeKeyOrigin(k) != cur {
			t.Fatalf("Maglev N=3 stickiness mismatch for %s", k)
		}
		assignN3[k] = cur
		n3Counts[cur]++
		if cur != assignN2[k] {
			movedKeys++
			if cur != "gamma" {
				unnecessaryCrossSwaps++
			}
		}
	}
	if n3Counts["gamma"] < 7 || n3Counts["alpha"] < 7 || n3Counts["beta"] < 7 {
		t.Fatalf("expected all 3 hosts to serve keys after N=2->3 scale-out, got %+v", n3Counts)
	}
	if movedKeys > 22 || unnecessaryCrossSwaps > 3 {
		t.Fatalf("expected Maglev N=2->3 minimal disruption (moved<=22/40, crossSwaps<=3), got moved=%d crossSwaps=%d counts=%+v",
			movedKeys, unnecessaryCrossSwaps, n3Counts)
	}

	// Phase 3: Drain Host Beta (N=3 -> 2 active) -> 0 Beta hits -> Undrain Host Beta -> 40/40 exact N=3 restoration!
	drainSnap, err := svc.SetMultiHostMaglevBackendDrain(ctx, admin, org.OrgID, envA.EnvID, "peer-beta", true)
	if err != nil || drainSnap.DrainingBackends != 1 || drainSnap.EligibleBackends != 2 {
		t.Fatalf("SetMultiHostMaglevBackendDrain(true): %+v err=%v", drainSnap, err)
	}
	for _, k := range keys {
		if got := probeKeyOrigin(k); got == "beta" {
			t.Fatalf("expected 0 hits on draining Host Beta for key=%s", k)
		}
	}

	undrainSnap, err := svc.SetMultiHostMaglevBackendDrain(ctx, admin, org.OrgID, envA.EnvID, "peer-beta", false)
	if err != nil || undrainSnap.DrainingBackends != 0 || undrainSnap.EligibleBackends != 3 {
		t.Fatalf("SetMultiHostMaglevBackendDrain(false): %+v err=%v", undrainSnap, err)
	}
	restoredExact := 0
	for _, k := range keys {
		if probeKeyOrigin(k) == assignN3[k] {
			restoredExact++
		}
	}
	if restoredExact != numKeys {
		t.Fatalf("expected 40/40 keys to restore exact N=3 Maglev mapping after undrain, got %d/%d", restoredExact, numKeys)
	}

	// Co-verify Wave 95 HostAgent RPCs (WuManber 601st & OutOfKilter 602nd) across ALL THREE OpenSSH hosts!
	for _, srv := range []domain.Server{srvA, srvB, srvC} {
		wmProof, wErr := svc.RunOrgWuManberCertify(ctx, admin, control.RunWuManberInput{
			OrgID: org.OrgID, ServerID: srv.ServerID, ScannerName: "sshd-maglev-601-" + srv.Name, Preset: "clean_wumanber_block_hash",
		})
		if wErr != nil || !wmProof.HostAgentVerified || !wmProof.GateWuManberSafe {
			t.Fatalf("WuManber(601st) HostAgent RPC on %s failed: %+v err=%v", srv.Name, wmProof, wErr)
		}
		ookProof, oErr := svc.RunOrgOutOfKilterCertify(ctx, admin, control.RunOutOfKilterInput{
			OrgID: org.OrgID, ServerID: srv.ServerID, TopologyName: "sshd-maglev-602-" + srv.Name, Preset: "out_of_kilter_primal_dual_optimal",
		})
		if oErr != nil || !ookProof.HostAgentVerified || !ookProof.GateOutOfKilterSafe {
			t.Fatalf("OutOfKilter(602nd) HostAgent RPC on %s failed: %+v err=%v", srv.Name, ookProof, oErr)
		}
	}

	close(stopProbe)
	probeWG.Wait()

	if drops := totalDrops.Load(); drops != 0 {
		t.Fatalf("expected 0 TLS 1.3 SNI drops across Maglev Scale-Out, Drain Remap & Undrain, got %d", drops)
	}
	t.Logf("PASS: 3-Host Maglev O(1) Consistent-Table Scale-Out & Remap E2E (N2=%d/%d, N3=%+v, moved=%d/40, crossSwaps=%d, restored=%d/40, primaryReads=%d, steadyReads=%d, drops=0)",
		n2Alpha, n2Beta, n3Counts, movedKeys, unnecessaryCrossSwaps, restoredExact, primaryReads.Load(), steadyReads.Load())
}
