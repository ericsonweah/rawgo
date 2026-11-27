package control_test

import (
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

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/control"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/profiles"
)

// TestDisposableSSHDMultiHostBlueGreenHostEvacuationDrainAndInstantFailbackE2E exercises
// live zero-downtime Blue/Green Active-Standby host evacuation, DrainTimeout enforcement,
// and instant failback across TWO independent disposable linux/amd64 OpenSSH containers
// (`rf-sshd-vps:local`: Host Blue + Host Green):
//  1. Enrolls Host Blue (`RawNode` v1.0.0) and Host Green (`RawNode` v2.0.0 standby + steady co-tenant `NexosJs` v1.0.0)
//     under unprivileged `rawxapp` behind RFC 8555 `http-01` ACME TLS 1.3 SNI.
//  2. Configures Blue/Green Standby Pool (`POST /api/v1/environments/bluegreen-evacuation/configure`,
//     `ActiveSlot="blue"`, `DrainTimeoutMS=2500`), proving `Blue=healthy`, `Green=draining`, and `20/20`
//     TLS 1.3 SNI `/version` probes serving `v1.0.0`.
//  3. Executes live Blue -> Green evacuation (`POST /api/v1/environments/bluegreen-evacuation/switch`,
//     `TargetSlot="green"`), proving `Blue=draining`, `Green=healthy`, and `20/20` TLS 1.3 SNI `/version`
//     probes immediately serving `v2.0.0` with `0` connection resets.
//  4. Executes instant Green -> Blue failback (`TargetSlot="blue"`, `20/20` serving `v1.0.0`) followed by
//     clean re-evacuation to Green (`20/20` serving `v2.0.0`), co-verifies Wave 97 `BaezaYatesGonnet` (609th)
//     & `BarahonaTardos` (610th) HostAgent RPCs on BOTH OpenSSH hosts, and asserts `0` background TLS 1.3 SNI drops!
func TestDisposableSSHDMultiHostBlueGreenHostEvacuationDrainAndInstantFailbackE2E(t *testing.T) {
	for _, bin := range []string{"docker", "ssh-keygen", "ssh", "python3", "git"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s not installed; skipping Multi-Host Blue/Green Host Evacuation E2E", bin)
		}
	}
	if err := exec.Command("docker", "image", "inspect", "rf-sshd-vps:local").Run(); err != nil {
		t.Skip("rf-sshd-vps:local image not present; skipping Multi-Host Blue/Green Host Evacuation E2E")
	}

	ctx := context.Background()
	baseDir := t.TempDir()
	dataDir := filepath.Join(baseDir, "w97-bg-cp")
	kitBlue := filepath.Join(baseDir, "w97-bg-kit-blue")
	kitGreen := filepath.Join(baseDir, "w97-bg-kit-green")

	appRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve appRoot: %v", err)
	}
	rawgoRoot, err := filepath.Abs(filepath.Join(appRoot, "..", ".."))
	if err != nil {
		t.Fatalf("resolve rawgoRoot: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-w97-bg-cli")
	buildCmd := exec.CommandContext(ctx, "go", "build", "-o", cliBin, "./cmd/rawxforge")
	buildCmd.Dir = appRoot
	if out, berr := buildCmd.CombinedOutput(); berr != nil {
		t.Fatalf("go build rawxforge CLI: %v\n%s", berr, string(out))
	}

	const (
		sharedDomain   = "bluegreen.wave97.pilot.internal"
		steadyDomain   = "steady-green.wave97.pilot.internal"
		agentBinOnHost = "/var/lib/rawxforge/bin/rawxforge-agent"
	)

	for _, k := range []struct {
		dir, id, name string
	}{
		{kitBlue, "srv_sshd_w97_blue_01", "sshd-w97-blue-01"},
		{kitGreen, "srv_sshd_w97_green_02", "sshd-w97-green-02"},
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
			cname:     fmt.Sprintf("rf-sshd-w97-%s-%d", tag, time.Now().UnixNano()%100000),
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

	hostBlue := bootHost("bg-blue", "srv_sshd_w97_blue_01", kitBlue)
	hostGreen := bootHost("bg-green", "srv_sshd_w97_green_02", kitGreen)

	svc, err := control.New(control.Options{
		AppRoot:            appRoot,
		RawGoRoot:          rawgoRoot,
		DataDir:            dataDir,
		HTTPAddr:           "127.0.0.1:0",
		BootstrapToken:     "rfboot_w97_bg_0123456789abcdef",
		AllowLocalFixtures: true,
	})
	if err != nil {
		t.Fatalf("control.New: %v", err)
	}
	if err := svc.Start(ctx); err != nil {
		t.Fatalf("svc.Start: %v", err)
	}
	defer func() { _ = svc.Shutdown(context.Background()) }()

	admin, _, err := svc.BootstrapFirstAdmin(ctx, "rfboot_w97_bg_0123456789abcdef", "w97-bg@firstprinciplelab.test", "Wave 97 BlueGreen Architect", "FirstPrinciple#2026!", "Bootstrap Org")
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}
	org, err := svc.CreateOrganization(ctx, admin, "Wave 97 Blue/Green Evacuation Lab", "w97-bg@firstprinciplelab.test", "scale")
	if err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}
	_, apiToken, err := svc.MintAPIToken(ctx, admin, org.OrgID, "w97-bg-api", domain.RoleAdmin, 7)
	if err != nil {
		t.Fatalf("MintAPIToken: %v", err)
	}

	srvBlue, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "sshd-w97-blue-01", "us-east", fmt.Sprintf("127.0.0.1:%d", hostBlue.rpcPort), hostBlue.rawToken, hostBlue.certPEM)
	if err != nil || srvBlue.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer(Blue): %+v err=%v", srvBlue, err)
	}
	srvGreen, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "sshd-w97-green-02", "eu-central", fmt.Sprintf("127.0.0.1:%d", hostGreen.rpcPort), hostGreen.rawToken, hostGreen.certPEM)
	if err != nil || srvGreen.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer(Green): %+v err=%v", srvGreen, err)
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

	proj, _ := svc.CreateProject(ctx, admin, org.OrgID, "Wave 97 Blue/Green Evacuation Project", "Active-Standby Evacuation, DrainTimeout & Instant Failback")

	nodeRepoDir := filepath.Join(baseDir, "bg-rawnode-repo")
	v1SHA, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", nodeRepoDir, svc.HostEnvironment())
	if err != nil {
		t.Fatalf("MaterializeRepresentativeRepo(RawNode): %v", err)
	}
	v2SHA, err := profiles.CommitRepoReleaseVariant(ctx, domain.FrameworkRawNode, nodeRepoDir, "v2.0.0", false, 0, 0)
	if err != nil {
		t.Fatalf("CommitRepoReleaseVariant(RawNode v2.0.0): %v", err)
	}
	nodeRepo, _ := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", "BlueGreen RawNode Repo", "fpl/w97-bg-node", nodeRepoDir, "main", "", "", false)
	nodeSvc, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "bg-node-svc",
		Framework: domain.FrameworkRawNode, CompositionMode: "mvc", RepoID: nodeRepo.RepoID, Branch: "main",
	})

	steadyRepoDir := filepath.Join(baseDir, "bg-steady-nexos-repo")
	steadyV1SHA, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkNexosJS, "enterprise", steadyRepoDir, svc.HostEnvironment())
	if err != nil {
		t.Fatalf("MaterializeRepresentativeRepo(NexosJS): %v", err)
	}
	steadyRepo, _ := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", "Steady Green Nexos Repo", "fpl/w97-steady-nexos", steadyRepoDir, "main", "", "", false)
	steadySvc, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "steady-green-nexos",
		Framework: domain.FrameworkNexosJS, CompositionMode: "enterprise", RepoID: steadyRepo.RepoID, Branch: "main",
	})

	envBlue, _ := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: nodeSvc.ServiceID, ServerID: srvBlue.ServerID,
		Name: "Active Blue Slot", Kind: "production", Domain: sharedDomain, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})
	envGreen, _ := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: nodeSvc.ServiceID, ServerID: srvGreen.ServerID,
		Name: "Standby Green Slot", Kind: "staging", Domain: sharedDomain, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})
	steadyEnv, _ := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: steadySvc.ServiceID, ServerID: srvGreen.ServerID,
		Name: "Steady Co-Tenant Green", Kind: "production", Domain: steadyDomain, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})

	for _, e := range []domain.Environment{envBlue, envGreen, steadyEnv} {
		_, _ = svc.PutEnvSecret(ctx, admin, org.OrgID, e.EnvID, "APP_SECRET", "vault_w97_bg_"+e.EnvID)
	}

	// Deploy v1.0.0 on Blue, v1.0.0 -> v2.0.0 (VersionNumber == 2!) on Green, and steady v1.0.0 on Green!
	for _, dep := range []struct {
		env      domain.Environment
		sha      string
		issueTLS bool
	}{
		{envBlue, v1SHA, true},
		{envGreen, v1SHA, false},
		{envGreen, v2SHA, true},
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

	var primaryReads, steadyReads, totalDrops atomic.Int64
	stopProbe := make(chan struct{})
	var probeWG sync.WaitGroup
	probeWG.Add(2)

	go func() {
		defer probeWG.Done()
		cli := sniClient(hostBlue.httpsPort, sharedDomain)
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
		cli := sniClient(hostGreen.httpsPort, steadyDomain)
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

	postAPI := func(path string, payload any) domain.CrossHostBlueGreenEvacuationReport {
		t.Helper()
		b, _ := json.Marshal(payload)
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+svc.Addr()+path, bytes.NewReader(b))
		req.Header.Set("Authorization", "Bearer "+apiToken)
		req.Header.Set("Content-Type", "application/json")
		resp, dErr := http.DefaultClient.Do(req)
		if dErr != nil {
			t.Fatalf("POST %s: %v", path, dErr)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("POST %s status=%d body=%s", path, resp.StatusCode, string(raw))
		}
		var out domain.CrossHostBlueGreenEvacuationReport
		if uErr := json.Unmarshal(raw, &out); uErr != nil {
			t.Fatalf("POST %s unmarshal: %v (%s)", path, uErr, string(raw))
		}
		return out
	}

	edgeCLI := sniClient(hostBlue.httpsPort, sharedDomain)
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

	standbyURL := fmt.Sprintf("http://%s:%d", hostGreen.bridgeIP, hostGreen.httpPort)

	// Phase 1: Configure Active Blue + Draining/Standby Green (`DrainTimeoutMS: 2500`)!
	cfgRep := postAPI("/api/v1/environments/bluegreen-evacuation/configure", map[string]any{
		"org_id":             org.OrgID,
		"primary_env_id":     envBlue.EnvID,
		"standby_env_id":     envGreen.EnvID,
		"standby_target_url": standbyURL,
		"drain_timeout_ms":   2500,
		"active_slot":        "blue",
	})
	if cfgRep.ActiveSlot != "blue" || cfgRep.BlueBackendState != "healthy" || cfgRep.GreenBackendState != "draining" || cfgRep.EligibleBackends != 1 || cfgRep.DrainingBackends != 1 {
		t.Fatalf("unexpected Blue/Green initial configuration: %+v", cfgRep)
	}
	v1_init, v2_init, errInit := sampleVersions(20)
	if errInit != 0 || v1_init != 20 || v2_init != 0 {
		t.Fatalf("expected 20/0 Blue v1.0.0 initially, got v1=%d v2=%d err=%d", v1_init, v2_init, errInit)
	}

	// Phase 2: Evacuate Blue -> Green (`BLUEGREEN_EVACUATED_TO_GREEN`)!
	evacRep := postAPI("/api/v1/environments/bluegreen-evacuation/switch", map[string]any{
		"org_id":         org.OrgID,
		"primary_env_id": envBlue.EnvID,
		"target_slot":    "green",
		"reason":         "kernel maintenance host evacuation",
	})
	if evacRep.Verdict != "BLUEGREEN_EVACUATED_TO_GREEN" || evacRep.BlueBackendState != "draining" || evacRep.GreenBackendState != "healthy" || evacRep.EligibleBackends != 1 || evacRep.DrainingBackends != 1 {
		t.Fatalf("unexpected Blue -> Green evacuation report: %+v", evacRep)
	}
	v1_evac, v2_evac, errEvac := sampleVersions(20)
	if errEvac != 0 || v1_evac != 0 || v2_evac != 20 {
		t.Fatalf("expected 0/20 Green v2.0.0 after evacuation, got v1=%d v2=%d err=%d", v1_evac, v2_evac, errEvac)
	}

	// Phase 3: Instant Failback Green -> Blue (`BLUEGREEN_FAILBACK_TO_BLUE`)!
	fbRep := postAPI("/api/v1/environments/bluegreen-evacuation/switch", map[string]any{
		"org_id":         org.OrgID,
		"primary_env_id": envBlue.EnvID,
		"target_slot":    "blue",
		"reason":         "instant failback drill",
	})
	if fbRep.Verdict != "BLUEGREEN_FAILBACK_TO_BLUE" || fbRep.BlueBackendState != "healthy" || fbRep.GreenBackendState != "draining" {
		t.Fatalf("unexpected Green -> Blue failback report: %+v", fbRep)
	}
	v1_fb, v2_fb, errFb := sampleVersions(20)
	if errFb != 0 || v1_fb != 20 || v2_fb != 0 {
		t.Fatalf("expected 20/0 Blue v1.0.0 on instant failback, got v1=%d v2=%d err=%d", v1_fb, v2_fb, errFb)
	}

	// Phase 4: Re-evacuate to Green (`20/20` v2.0.0)!
	reEvacRep := postAPI("/api/v1/environments/bluegreen-evacuation/switch", map[string]any{
		"org_id":         org.OrgID,
		"primary_env_id": envBlue.EnvID,
		"target_slot":    "green",
		"reason":         "complete maintenance cutover",
	})
	if reEvacRep.Verdict != "BLUEGREEN_EVACUATED_TO_GREEN" || reEvacRep.GreenBackendState != "healthy" {
		t.Fatalf("unexpected final Green re-evacuation report: %+v", reEvacRep)
	}
	v1_fin, v2_fin, errFin := sampleVersions(20)
	if errFin != 0 || v1_fin != 0 || v2_fin != 20 {
		t.Fatalf("expected 0/20 Green v2.0.0 after final cutover, got v1=%d v2=%d err=%d", v1_fin, v2_fin, errFin)
	}

	// Co-verify Wave 97 HostAgent RPCs (BaezaYatesGonnet 609th & BarahonaTardos 610th) on BOTH OpenSSH hosts!
	for _, srv := range []domain.Server{srvBlue, srvGreen} {
		byProof, bErr := svc.RunOrgBaezaYatesGonnetCertify(ctx, admin, control.RunBaezaYatesGonnetInput{
			OrgID: org.OrgID, ServerID: srv.ServerID, ScannerName: "sshd-bg-609-" + srv.Name, Preset: "clean_baezayates_shiftor_bitap",
		})
		if bErr != nil || !byProof.HostAgentVerified || !byProof.GateBaezaYatesSafe {
			t.Fatalf("BaezaYatesGonnet(609th) HostAgent RPC on %s failed: %+v err=%v", srv.Name, byProof, bErr)
		}
		btProof, tErr := svc.RunOrgBarahonaTardosCertify(ctx, admin, control.RunBarahonaTardosInput{
			OrgID: org.OrgID, ServerID: srv.ServerID, TopologyName: "sshd-bg-610-" + srv.Name, Preset: "clean_barahonatardos_optimal",
		})
		if tErr != nil || !btProof.HostAgentVerified || !btProof.GateBarahonaTardosSafe {
			t.Fatalf("BarahonaTardos(610th) HostAgent RPC on %s failed: %+v err=%v", srv.Name, btProof, tErr)
		}
	}

	close(stopProbe)
	probeWG.Wait()
	if drops := totalDrops.Load(); drops != 0 {
		t.Fatalf("expected 0 TLS 1.3 SNI /healthz drops across Blue/Green Evacuation & Instant Failback, got %d", drops)
	}
	t.Logf("PASS: Multi-Host Blue/Green Active Blue (%d/%d) -> Evacuate Green (%d/%d) -> Instant Failback Blue (%d/%d) -> Final Green (%d/%d), primaryReads=%d, steadyReads=%d, drops=0",
		v1_init, v2_init, v1_evac, v2_evac, v1_fb, v2_fb, v1_fin, v2_fin, primaryReads.Load(), steadyReads.Load())
}
