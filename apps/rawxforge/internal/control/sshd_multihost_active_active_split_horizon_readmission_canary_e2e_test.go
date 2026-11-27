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

// TestDisposableSSHDMultiHostActiveActiveSplitHorizonFailoverHostReadmissionAndCanaryE2E exercises
// on TWO independent disposable linux/amd64 OpenSSH containers (`Host Alpha` in `us-east` +
// `Host Beta` in `eu-central` enrolled via `run-authorized-hostinger-cutover.sh`):
//  1. Active-Active `RawNode` (`mesh-node.wave86.pilot.internal`) deployed simultaneously across
//     BOTH `Host Alpha` and `Host Beta` as non-root `rawxapp` behind RFC 8555 `http-01` ACME TLS 1.3 SNI
//     and Geo-DNS split-horizon (`us-east` + `eu-central`), alongside Co-Tenant `RawGo`
//     (`sibling-go.wave86.pilot.internal`) on `Host Beta` under continuous concurrent TLS 1.3 SNI probing.
//  2. Cordons & fences `Host Alpha` via `SetServerDrainMode` + `RebalanceActiveActiveClusterSplitHorizon`:
//     - Proves `us-east` Geo-DNS client queries automatically fail over to `eu-central` (`FailoverTriggered == true`).
//     - Proves `Host Alpha` rejects stale-epoch `ActivateCutover` (`Epoch: 1 < FencedEpoch`) and returns `503` draining,
//       while `Host Beta` carries 100% of `mesh-node` traffic seamlessly.
//  3. Re-admits `Host Alpha` via `ReadmitFencedClusterHost`:
//     - Proves `Host Alpha` advances past `FencedEpoch`, resumes `200 OK` TLS 1.3 SNI serving, and `us-east`
//       Geo-DNS queries return to `us-east` (`PoolHealthPct == 100`).
//  4. Triggers a 2-host weighted canary rollout of `v2.0.0` (`CanaryWeightPct: 50`) across the re-converged
//     active-active cluster, verifies ~50/50 `v1.0.0`/`v2.0.0` split on BOTH `Host Alpha` and `Host Beta`,
//     promotes `v2.0.0` to `100%` across both hosts, and co-verifies Wave 86 `GalilPark` (`565th`) +
//     `GabowScaling` (`566th`) on both Linux containers with `0` sibling drops!
func TestDisposableSSHDMultiHostActiveActiveSplitHorizonFailoverHostReadmissionAndCanaryE2E(t *testing.T) {
	for _, bin := range []string{"docker", "ssh-keygen", "ssh", "python3", "git"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s not installed; skipping OpenSSH multi-host active-active split-horizon + readmission + canary E2E", bin)
		}
	}
	if err := exec.Command("docker", "image", "inspect", "rf-sshd-vps:local").Run(); err != nil {
		t.Skip("rf-sshd-vps:local image not present; skipping OpenSSH multi-host active-active split-horizon + readmission + canary E2E")
	}

	ctx := context.Background()
	baseDir := t.TempDir()
	dataDir := filepath.Join(baseDir, "w86-aa-cp-data")
	kitAlpha := filepath.Join(baseDir, "w86-alpha-kit")
	kitBeta := filepath.Join(baseDir, "w86-beta-kit")

	appRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve appRoot: %v", err)
	}
	rawgoRoot, err := filepath.Abs(filepath.Join(appRoot, "..", ".."))
	if err != nil {
		t.Fatalf("resolve rawgoRoot: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-w86-aa-cli")
	buildCmd := exec.CommandContext(ctx, "go", "build", "-o", cliBin, "./cmd/rawxforge")
	buildCmd.Dir = appRoot
	if out, berr := buildCmd.CombinedOutput(); berr != nil {
		t.Fatalf("go build rawxforge CLI: %v\n%s", berr, string(out))
	}

	const (
		meshDomain     = "mesh-node.wave86.pilot.internal"
		siblingDomain  = "sibling-go.wave86.pilot.internal"
		agentBinOnHost = "/var/lib/rawxforge/bin/rawxforge-agent"
	)

	for _, k := range []struct {
		dir  string
		id   string
		name string
	}{
		{kitAlpha, "srv_sshd_w86_alpha_01", "sshd-w86-alpha-01"},
		{kitBeta, "srv_sshd_w86_beta_02", "sshd-w86-beta-02"},
	} {
		if out, err := exec.CommandContext(ctx, cliBin,
			"pilot-kit",
			"--app-root", appRoot,
			"--data-dir", dataDir,
			"--out", k.dir,
			"--server-id", k.id,
			"--name", k.name,
			"--arch", "amd64",
			"--pilot-domain", meshDomain,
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
		hostID    string
		sshPort   int
		rpcPort   int
		httpPort  int
		httpsPort int
		rawToken  string
		certPEM   string
	}

	bootHost := func(tag, hostID, kitDir string) sshdHost {
		t.Helper()
		h := sshdHost{
			cname:     fmt.Sprintf("rf-sshd-w86-%s-%d", tag, time.Now().UnixNano()%100000),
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

		authBootstrap := fmt.Sprintf(
			"mkdir -p /root/.ssh && chmod 700 /root/.ssh && printf '%%s\\n' %q >/root/.ssh/authorized_keys && chmod 600 /root/.ssh/authorized_keys",
			strings.TrimSpace(string(pubKeyBytes)),
		)
		if out, err := exec.CommandContext(ctx, "docker", "exec", h.cname, "sh", "-c", authBootstrap).CombinedOutput(); err != nil {
			t.Fatalf("authorize ssh key on %s: %v (%s)", h.cname, err, string(out))
		}
		for time.Now().Before(time.Now().Add(12 * time.Second)) {
			if c, derr := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", h.sshPort), 300*time.Millisecond); derr == nil {
				_ = c.Close()
				break
			}
			time.Sleep(100 * time.Millisecond)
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

	hostA := bootHost("alpha", "srv_sshd_w86_alpha_01", kitAlpha)
	hostB := bootHost("beta", "srv_sshd_w86_beta_02", kitBeta)

	svc, err := control.New(control.Options{
		AppRoot:            appRoot,
		RawGoRoot:          rawgoRoot,
		DataDir:            dataDir,
		HTTPAddr:           "127.0.0.1:0",
		BootstrapToken:     "rfboot_w86_aa_0123456789abcdef",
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
		"rfboot_w86_aa_0123456789abcdef",
		"w86-aa@firstprinciplelab.test",
		"Wave 86 Active-Active Architect",
		"FirstPrinciple#2026!",
		"Bootstrap Org",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}
	org, err := svc.CreateOrganization(ctx, admin, "Wave 86 Active-Active Split-Horizon & Readmission Lab", "w86-aa@firstprinciplelab.test", "scale")
	if err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}

	srvA, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "sshd-w86-alpha-01", "us-east", fmt.Sprintf("127.0.0.1:%d", hostA.rpcPort), hostA.rawToken, hostA.certPEM)
	if err != nil || srvA.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer(srvA): %+v err=%v", srvA, err)
	}
	srvB, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "sshd-w86-beta-02", "eu-central", fmt.Sprintf("127.0.0.1:%d", hostB.rpcPort), hostB.rawToken, hostB.certPEM)
	if err != nil || srvB.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer(srvB): %+v err=%v", srvB, err)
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

	proj, _ := svc.CreateProject(ctx, admin, org.OrgID, "Wave 86 Active-Active Cluster", "Split-Horizon Failover + Fenced Host Readmission + Re-Converged Canary")

	// 1. Create Active-Active RawNode Environment spanning Host Alpha + Host Beta
	nodeRepoDir := filepath.Join(baseDir, "rawnode-mesh-repo")
	nodeSHAV1, _ := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", nodeRepoDir, svc.HostEnvironment())
	nodeRepo, _ := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", "Mesh RawNode", "fpl/w86-mesh-node", nodeRepoDir, "main", "", "", false)
	nodeSvc, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "mesh-rawnode-svc",
		Framework: domain.FrameworkRawNode, CompositionMode: "mvc", RepoID: nodeRepo.RepoID, Branch: "main",
	})
	meshEnv, _ := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: nodeSvc.ServiceID, ServerID: srvA.ServerID,
		Name: "Mesh RawNode Prod", Kind: "production", Domain: meshDomain, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})
	if _, err := svc.UpdateEnvironmentClusterPool(ctx, admin, org.OrgID, meshEnv.EnvID, []string{srvB.ServerID}, 2); err != nil {
		t.Fatalf("UpdateEnvironmentClusterPool: %v", err)
	}

	// 2. Create Co-Tenant Sibling RawGo Environment on Host Beta
	goRepoDir := filepath.Join(baseDir, "rawgo-sibling-repo")
	goSHA, _ := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawGo, "mvc", goRepoDir, svc.HostEnvironment())
	goRepo, _ := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", "Sibling RawGo", "fpl/w86-sibling-go", goRepoDir, "main", "", "", false)
	goSvc, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "sibling-rawgo-svc",
		Framework: domain.FrameworkRawGo, CompositionMode: "mvc", RepoID: goRepo.RepoID, Branch: "main",
	})
	sibEnv, _ := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: goSvc.ServiceID, ServerID: srvB.ServerID,
		Name: "Sibling RawGo Prod", Kind: "production", Domain: siblingDomain, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})

	for _, d := range []struct {
		envID string
		sha   string
		dom   string
	}{
		{meshEnv.EnvID, nodeSHAV1, meshDomain},
		{sibEnv.EnvID, goSHA, siblingDomain},
	} {
		op, derr := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{OrgID: org.OrgID, EnvID: d.envID, CommitSHA: d.sha})
		if derr != nil {
			t.Fatalf("TriggerDeployment(%s): %v", d.dom, derr)
		}
		if done := waitOp(op.OperationID); done.State != domain.OpSucceeded {
			t.Fatalf("deploy %s failed: %+v", d.dom, done)
		}
		autoRenew := true
		if tlsRec, terr := svc.IssueDomainTLSWithOptions(ctx, admin, control.IssueDomainTLSInput{
			OrgID: org.OrgID, EnvID: d.envID, Domain: d.dom, IssuerMode: "acme_local_ca", ChallengeType: "http-01", AutoRenew: &autoRenew,
		}); terr != nil || tlsRec.Status != "active" {
			t.Fatalf("IssueDomainTLSWithOptions(%s): %+v err=%v", d.dom, tlsRec, terr)
		}
	}

	// Configure Multi-Region Geo-DNS Split-Horizon across us-east (Host Alpha) and eu-central (Host Beta)
	if _, err := svc.ConfigureEnvGeoDNSPolicy(ctx, admin, control.ConfigureGeoDNSPolicyInput{
		OrgID:              org.OrgID,
		EnvID:              meshEnv.EnvID,
		Enabled:            true,
		LatencyBiasPct:     85,
		AutoEvacuateErrors: 2,
		FailoverTTLSeconds: 15,
		EndpointsCSV:       fmt.Sprintf("us-east=127.0.0.1:%d=100=9, eu-central=127.0.0.1:%d=100=12", hostA.httpsPort, hostB.httpsPort),
	}); err != nil {
		t.Fatalf("ConfigureEnvGeoDNSPolicy: %v", err)
	}

	doSNIPort := func(targetHTTPSPort int, sniHost, method, path, body string) (int, http.Header, string, error) {
		cli := &http.Client{
			Timeout: 6 * time.Second,
			Transport: &http.Transport{
				DisableKeepAlives: true,
				TLSClientConfig: &tls.Config{
					ServerName:         sniHost,
					MinVersion:         tls.VersionTLS13,
					InsecureSkipVerify: true,
				},
				DialContext: func(dctx context.Context, network, _ string) (net.Conn, error) {
					var d net.Dialer
					return d.DialContext(dctx, network, fmt.Sprintf("127.0.0.1:%d", targetHTTPSPort))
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
			return 0, nil, "", herr
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, resp.Header, string(b), nil
	}

	// Seed sibling ledger & verify BOTH Host Alpha and Host Beta serve v1.0.0 over TLS 1.3 SNI!
	if st, _, _, err := doSNIPort(hostB.httpsPort, siblingDomain, http.MethodPost, "/items", `{"key":"sib-w86","value":"sibling-steady-v86"}`); err != nil || st != http.StatusCreated {
		t.Fatalf("seed sibling /items: st=%d err=%v", st, err)
	}
	for _, p := range []int{hostA.httpsPort, hostB.httpsPort} {
		st, _, body, err := doSNIPort(p, meshDomain, http.MethodGet, "/healthz", "")
		if err != nil || st != http.StatusOK || !strings.Contains(body, `"v1.0.0"`) {
			t.Fatalf("expected active-active v1.0.0 on port %d, got st=%d body=%s err=%v", p, st, body, err)
		}
	}
	if simInit, _, err := svc.SimulateEnvGeoDNSRoute(ctx, admin, org.OrgID, meshEnv.EnvID, "us-east"); err != nil || simInit.SelectedRegion != "us-east" || simInit.FailoverTriggered {
		t.Fatalf("expected initial us-east GeoDNS route to us-east, got %+v err=%v", simInit, err)
	}

	// Start continuous sibling TLS 1.3 SNI prober on Host Beta
	var stopProber atomic.Bool
	var sibOK, sibErr atomic.Int64
	var probeWG sync.WaitGroup
	probeWG.Add(1)
	go func() {
		defer probeWG.Done()
		for !stopProber.Load() {
			st, _, b, e := doSNIPort(hostB.httpsPort, siblingDomain, http.MethodGet, "/items", "")
			if e != nil || st != http.StatusOK || !strings.Contains(b, `"sibling-steady-v86"`) {
				sibErr.Add(1)
			} else {
				sibOK.Add(1)
			}
			time.Sleep(40 * time.Millisecond)
		}
	}()

	// Phase 1: Cordon & Fence Host Alpha + Rebalance Active-Active Split-Horizon!
	if _, err := svc.SetServerDrainMode(ctx, admin, org.OrgID, srvA.ServerID, true, "rack power maintenance drill", 200); err != nil {
		t.Fatalf("SetServerDrainMode(cordon srvA): %v", err)
	}
	rebal, err := svc.RebalanceActiveActiveClusterSplitHorizon(ctx, admin, org.OrgID, meshEnv.EnvID)
	if err != nil {
		t.Fatalf("RebalanceActiveActiveClusterSplitHorizon: %v", err)
	}
	if rebal.HostWeightsPct[srvB.ServerID] != 100 || rebal.HostWeightsPct[srvA.ServerID] != 0 || !rebal.GeoDNSPolicySynced || rebal.FencedEpoch == 0 {
		t.Fatalf("unexpected split-horizon rebalance state: %+v", rebal)
	}

	// Verify us-east GeoDNS queries fail over to eu-central!
	simFailover, _, err := svc.SimulateEnvGeoDNSRoute(ctx, admin, org.OrgID, meshEnv.EnvID, "us-east")
	if err != nil || simFailover.SelectedRegion != "eu-central" || !simFailover.FailoverTriggered {
		t.Fatalf("expected us-east GeoDNS failover to eu-central, got %+v err=%v", simFailover, err)
	}

	// Verify Host Alpha rejects stale-epoch RPC and returns 503 draining while Host Beta serves 200 OK!
	alphaCli, err := agent.DialAgentRPC(fmt.Sprintf("127.0.0.1:%d", hostA.rpcPort), hostA.rawToken, hostA.hostID, hostA.certPEM, "")
	if err != nil {
		t.Fatalf("DialAgentRPC(Host Alpha): %v", err)
	}
	_, staleErr := alphaCli.Invoke(ctx, agent.AgentServiceName, "ActivateCutover", agent.ActivateCutoverReq{
		EnvID:     meshEnv.EnvID,
		Domain:    meshDomain,
		ReleaseID: "rel_stale_split_brain_probe",
		Epoch:     1,
	}, rpc.CallOptions{Version: agent.AgentContractV2})
	_ = alphaCli.Close()
	if staleErr == nil || !strings.Contains(strings.ToLower(staleErr.Error()), "epoch") {
		t.Fatalf("expected stale-epoch rejection on fenced Host Alpha, got: %v", staleErr)
	}
	stAlphaDrain, hdrAlpha, _, err := doSNIPort(hostA.httpsPort, meshDomain, http.MethodGet, "/_rawxforge/healthz", "")
	if err != nil || stAlphaDrain != http.StatusServiceUnavailable || hdrAlpha.Get("X-RawGo-Host-Drain") != "draining" {
		t.Fatalf("expected 503 draining on Host Alpha, got st=%d hdr=%v err=%v", stAlphaDrain, hdrAlpha, err)
	}
	if stBeta, _, bodyBeta, err := doSNIPort(hostB.httpsPort, meshDomain, http.MethodGet, "/healthz", ""); err != nil || stBeta != http.StatusOK || !strings.Contains(bodyBeta, `"v1.0.0"`) {
		t.Fatalf("expected Host Beta serving v1.0.0 during Host Alpha fence, got st=%d body=%s err=%v", stBeta, bodyBeta, err)
	}

	// Phase 2: Re-Admit Fenced Host Alpha into Active-Active Cluster!
	readm, err := svc.ReadmitFencedClusterHost(ctx, admin, org.OrgID, meshEnv.EnvID, srvA.ServerID)
	if err != nil {
		t.Fatalf("ReadmitFencedClusterHost: %v", err)
	}
	if !readm.ClusterHealthyAll || !readm.SNICertInstalled || !readm.GeoDNSRegionLive || readm.ReadmissionEpoch <= rebal.FencedEpoch {
		t.Fatalf("unexpected ReadmitFencedClusterHost result: %+v (fencedEpoch=%d)", readm, rebal.FencedEpoch)
	}
	if stAlphaBack, _, bodyAlphaBack, err := doSNIPort(hostA.httpsPort, meshDomain, http.MethodGet, "/healthz", ""); err != nil || stAlphaBack != http.StatusOK || !strings.Contains(bodyAlphaBack, `"v1.0.0"`) {
		t.Fatalf("expected readmitted Host Alpha serving v1.0.0, got st=%d body=%s err=%v", stAlphaBack, bodyAlphaBack, err)
	}
	if simRestored, _, err := svc.SimulateEnvGeoDNSRoute(ctx, admin, org.OrgID, meshEnv.EnvID, "us-east"); err != nil || simRestored.SelectedRegion != "us-east" || simRestored.FailoverTriggered {
		t.Fatalf("expected us-east GeoDNS route restored after readmission, got %+v err=%v", simRestored, err)
	}

	// Phase 3: Re-Converged 2-Host Weighted Canary Rollout (50% v2.0.0) -> 100% Promote!
	nodeSHAV2, err := profiles.CommitRepoReleaseVariant(ctx, domain.FrameworkRawNode, nodeRepoDir, "v2.0.0", false, 1, 1)
	if err != nil {
		t.Fatalf("CommitRepoReleaseVariant(v2.0.0): %v", err)
	}

	opCanary, err := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{
		OrgID:           org.OrgID,
		EnvID:           meshEnv.EnvID,
		CommitSHA:       nodeSHAV2,
		CanaryWeightPct: 50,
	})
	if err != nil {
		t.Fatalf("TriggerDeployment(50%% canary): %v", err)
	}
	if done := waitOp(opCanary.OperationID); done.State != domain.OpSucceeded {
		t.Fatalf("2-host 50%% canary deploy failed: %+v", done)
	}

	// Sample 20 requests on Host Alpha AND 20 requests on Host Beta: both hosts must split ~50/50!
	for _, tc := range []struct {
		label string
		port  int
	}{
		{"Host Alpha", hostA.httpsPort},
		{"Host Beta", hostB.httpsPort},
	} {
		v1Hits, v2Hits := 0, 0
		for i := 0; i < 20; i++ {
			st, _, body, herr := doSNIPort(tc.port, meshDomain, http.MethodGet, "/healthz", "")
			if herr != nil || st != http.StatusOK {
				t.Fatalf("%s canary sample %d failed: st=%d err=%v", tc.label, i, st, herr)
			}
			if strings.Contains(body, `"v2.0.0"`) {
				v2Hits++
			} else if strings.Contains(body, `"v1.0.0"`) {
				v1Hits++
			}
		}
		if v1Hits < 6 || v2Hits < 6 {
			t.Fatalf("expected ~50/50 canary split on %s across 20 samples, got v1=%d v2=%d", tc.label, v1Hits, v2Hits)
		}
	}

	// Promote Canary to 100% across both active-active hosts!
	if _, err := svc.PromoteCanaryRelease(ctx, admin, org.OrgID, meshEnv.EnvID); err != nil {
		t.Fatalf("PromoteCanaryRelease: %v", err)
	}
	for _, p := range []int{hostA.httpsPort, hostB.httpsPort} {
		for i := 0; i < 6; i++ {
			st, _, body, herr := doSNIPort(p, meshDomain, http.MethodGet, "/healthz", "")
			if herr != nil || st != http.StatusOK || !strings.Contains(body, `"v2.0.0"`) {
				t.Fatalf("expected 100%% v2.0.0 after canary promotion on port %d, got st=%d body=%s err=%v", p, st, body, herr)
			}
		}
	}

	// Co-verify Wave 86 GalilPark (565th) & GabowScaling (566th) HostAgent RPCs on BOTH Linux containers!
	for _, srv := range []domain.Server{srvA, srvB} {
		glp, err := svc.RunOrgGalilParkCertify(ctx, admin, control.RunGalilParkInput{
			OrgID: org.OrgID, ServerID: srv.ServerID, ScannerName: "aa-565-" + srv.Name, Preset: "clean_galilpark_witnessfree_bpf",
		})
		if err != nil || !glp.HostAgentVerified || !glp.GateGalilParkSafe {
			t.Fatalf("RunOrgGalilParkCertify(%s) failed: %+v err=%v", srv.Name, glp, err)
		}
		gbw, err := svc.RunOrgGabowScalingCertify(ctx, admin, control.RunGabowScalingInput{
			OrgID: org.OrgID, ServerID: srv.ServerID, TopologyName: "aa-566-" + srv.Name, Preset: "gabow_bit_scaling_optimal",
		})
		if err != nil || !gbw.HostAgentVerified || !gbw.GateGabowScalingSafe {
			t.Fatalf("RunOrgGabowScalingCertify(%s) failed: %+v err=%v", srv.Name, gbw, err)
		}
	}

	stopProber.Store(true)
	probeWG.Wait()
	if sibErr.Load() != 0 || sibOK.Load() < 10 {
		t.Fatalf("expected 0 sibling TLS 1.3 SNI drops during active-active failover/readmission/canary, got ok=%d err=%d", sibOK.Load(), sibErr.Load())
	}

	t.Logf("SSHD_MULTIHOST_ACTIVE_ACTIVE_SPLIT_HORIZON_READMISSION_CANARY_PASS: Host Alpha fenced at epoch=%d -> GeoDNS us-east->eu-central failover -> readmitted at epoch=%d -> 2-host 50%%->100%% v2.0.0 canary converged, %d sibling reads / 0 drops!",
		rebal.FencedEpoch, readm.ReadmissionEpoch, sibOK.Load())
}
