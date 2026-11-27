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

// TestDisposableSSHDMultiHostActivePassiveFailoverSplitBrainFencingAndZeroDropSNIRehomingE2E exercises
// on TWO independent disposable linux/amd64 OpenSSH hosts (`Host Alpha` + `Host Beta` enrolled via
// `run-authorized-hostinger-cutover.sh`):
//  1. Primary stateful `RawGo` (`ha-api.wave85.pilot.internal`) deployed as non-root `rawxapp` on `Host Alpha`
//     behind RFC 8555 `http-01` ACME TLS 1.3 SNI, plus Co-Tenant sibling `RawNode` (`sibling.wave85.pilot.internal`)
//     deployed as non-root `rawxapp` on `Host Beta` under continuous concurrent TLS 1.3 SNI probing (`0` drops).
//  2. Seeds stateful `/items` (`ha-checkpoint-v1`) on Primary `Host Alpha` and captures a disposable-restore-tested
//     `CreateVerifiedBackup` archive.
//  3. Registers `Host Beta` in `UpdateEnvironmentClusterPool` and executes `FailoverEnvironmentPrimaryHost`
//     promoting `Host Beta` while fencing `Host Alpha` (`OldPrimaryFenced == true`, `SNICertRehomed == true`):
//     - Proves `Host Alpha` rejects a stale-epoch split-brain `ActivateCutover` (`Epoch: 1 < FencedEpoch`) via
//       `HostAgent.EpochFence` AND serves zero split-brain `/items` (`503` / `404` on `Host Alpha` edge).
//     - Proves newly promoted Primary `Host Beta` serves `https://ha-api.wave85.pilot.internal/items` over
//       re-homed TLS 1.3 SNI with `ha-checkpoint-v1` intact AND accepts post-failover writes (`ha-post-failover-v2`).
//     - Co-verifies Wave 85 `BreslauerDuel` (`561st`) & `AhujaOrlinFlow` (`562nd`) on `Host Beta` with `0` sibling drops!
func TestDisposableSSHDMultiHostActivePassiveFailoverSplitBrainFencingAndZeroDropSNIRehomingE2E(t *testing.T) {
	for _, bin := range []string{"docker", "ssh-keygen", "ssh", "python3"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s not installed; skipping OpenSSH multi-host active-passive failover + split-brain fencing E2E", bin)
		}
	}
	if err := exec.Command("docker", "image", "inspect", "rf-sshd-vps:local").Run(); err != nil {
		t.Skip("rf-sshd-vps:local image not present; skipping OpenSSH multi-host active-passive failover + split-brain fencing E2E")
	}

	ctx := context.Background()
	baseDir := t.TempDir()
	dataDir := filepath.Join(baseDir, "w85-failover-cp-data")
	kitAlpha := filepath.Join(baseDir, "w85-alpha-kit")
	kitBeta := filepath.Join(baseDir, "w85-beta-kit")

	appRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve appRoot: %v", err)
	}
	rawgoRoot, err := filepath.Abs(filepath.Join(appRoot, "..", ".."))
	if err != nil {
		t.Fatalf("resolve rawgoRoot: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-w85-failover-cli")
	buildCmd := exec.CommandContext(ctx, "go", "build", "-o", cliBin, "./cmd/rawxforge")
	buildCmd.Dir = appRoot
	if out, berr := buildCmd.CombinedOutput(); berr != nil {
		t.Fatalf("go build rawxforge CLI: %v\n%s", berr, string(out))
	}

	const (
		haDomain       = "ha-api.wave85.pilot.internal"
		siblingDomain  = "sibling.wave85.pilot.internal"
		agentBinOnHost = "/var/lib/rawxforge/bin/rawxforge-agent"
	)

	for _, k := range []struct {
		dir  string
		id   string
		name string
	}{
		{kitAlpha, "srv_sshd_w85_alpha_01", "sshd-w85-alpha-01"},
		{kitBeta, "srv_sshd_w85_beta_02", "sshd-w85-beta-02"},
	} {
		if out, err := exec.CommandContext(ctx, cliBin,
			"pilot-kit",
			"--app-root", appRoot,
			"--data-dir", dataDir,
			"--out", k.dir,
			"--server-id", k.id,
			"--name", k.name,
			"--arch", "amd64",
			"--pilot-domain", haDomain,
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
			cname:     fmt.Sprintf("rf-sshd-w85-%s-%d", tag, time.Now().UnixNano()%100000),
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

	hostA := bootHost("alpha", "srv_sshd_w85_alpha_01", kitAlpha)
	hostB := bootHost("beta", "srv_sshd_w85_beta_02", kitBeta)

	svc, err := control.New(control.Options{
		AppRoot:            appRoot,
		RawGoRoot:          rawgoRoot,
		DataDir:            dataDir,
		HTTPAddr:           "127.0.0.1:0",
		BootstrapToken:     "rfboot_w85_failover_0123456789abcdef",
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
		"rfboot_w85_failover_0123456789abcdef",
		"w85-ha@firstprinciplelab.test",
		"Wave 85 HA Failover Architect",
		"FirstPrinciple#2026!",
		"Bootstrap Org",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}
	org, err := svc.CreateOrganization(ctx, admin, "Wave 85 Active-Passive HA & Split-Brain Fence Lab", "w85-ha@firstprinciplelab.test", "scale")
	if err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}

	srvA, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "sshd-w85-alpha-01", "us-east", fmt.Sprintf("127.0.0.1:%d", hostA.rpcPort), hostA.rawToken, hostA.certPEM)
	if err != nil || srvA.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer(srvA): %+v err=%v", srvA, err)
	}
	srvB, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "sshd-w85-beta-02", "eu-central", fmt.Sprintf("127.0.0.1:%d", hostB.rpcPort), hostB.rawToken, hostB.certPEM)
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

	proj, _ := svc.CreateProject(ctx, admin, org.OrgID, "Wave 85 Active-Passive HA Cluster", "Failover + Split-Brain Fence + Zero-Drop SNI Re-Homing")

	// 1. Deploy Stateful RawGo Primary on Host Alpha
	goRepoDir := filepath.Join(baseDir, "rawgo-ha-repo")
	goSHA, _ := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawGo, "mvc", goRepoDir, svc.HostEnvironment())
	goRepo, _ := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", "HA RawGo", "fpl/w85-ha-go", goRepoDir, "main", "", "", false)
	goSvc, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "ha-rawgo-svc",
		Framework: domain.FrameworkRawGo, CompositionMode: "mvc", RepoID: goRepo.RepoID, Branch: "main",
	})
	haEnv, _ := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: goSvc.ServiceID, ServerID: srvA.ServerID,
		Name: "HA RawGo Prod", Kind: "production", Domain: haDomain, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})

	// 2. Deploy Co-Tenant Sibling RawNode on Host Beta
	nodeRepoDir := filepath.Join(baseDir, "rawnode-sibling-repo")
	nodeSHA, _ := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", nodeRepoDir, svc.HostEnvironment())
	nodeRepo, _ := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", "Sibling RawNode", "fpl/w85-sibling-node", nodeRepoDir, "main", "", "", false)
	nodeSvc, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "sibling-rawnode-svc",
		Framework: domain.FrameworkRawNode, CompositionMode: "mvc", RepoID: nodeRepo.RepoID, Branch: "main",
	})
	siblingEnv, _ := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: nodeSvc.ServiceID, ServerID: srvB.ServerID,
		Name: "Sibling RawNode Prod", Kind: "production", Domain: siblingDomain, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})

	for _, d := range []struct {
		envID string
		sha   string
		dom   string
	}{
		{haEnv.EnvID, goSHA, haDomain},
		{siblingEnv.EnvID, nodeSHA, siblingDomain},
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

	// Seed stateful ledger on Primary Host Alpha + sibling on Host Beta
	if st, _, _, err := doSNIPort(hostA.httpsPort, haDomain, http.MethodPost, "/items", `{"key":"ha-tx-1","value":"ha-checkpoint-v1"}`); err != nil || st != http.StatusCreated {
		t.Fatalf("seed Host Alpha /items: st=%d err=%v", st, err)
	}
	if st, _, _, err := doSNIPort(hostB.httpsPort, siblingDomain, http.MethodPost, "/items", `{"key":"sib-1","value":"sibling-steady-v1"}`); err != nil || st != http.StatusCreated {
		t.Fatalf("seed Host Beta sibling /items: st=%d err=%v", st, err)
	}

	// Capture disposable-restore-verified backup of HA environment on Host Alpha
	bkRec, err := svc.CreateVerifiedBackup(ctx, admin, org.OrgID, haEnv.EnvID)
	if err != nil || !bkRec.IntegrityVerified || !bkRec.RestoreTested {
		t.Fatalf("CreateVerifiedBackup: %+v err=%v", bkRec, err)
	}

	// Register Host Beta in HA environment cluster pool
	if _, err := svc.UpdateEnvironmentClusterPool(ctx, admin, org.OrgID, haEnv.EnvID, []string{srvB.ServerID}, 1); err != nil {
		t.Fatalf("UpdateEnvironmentClusterPool: %v", err)
	}

	// Start continuous sibling TLS 1.3 SNI prober on Host Beta during active-passive failover + ACME SNI re-homing!
	var stopProber atomic.Bool
	var sibOK, sibErr atomic.Int64
	var probeWG sync.WaitGroup
	probeWG.Add(1)
	go func() {
		defer probeWG.Done()
		for !stopProber.Load() {
			st, _, b, e := doSNIPort(hostB.httpsPort, siblingDomain, http.MethodGet, "/items", "")
			if e != nil || st != http.StatusOK || !strings.Contains(b, `"sibling-steady-v1"`) {
				sibErr.Add(1)
			} else {
				sibOK.Add(1)
			}
			time.Sleep(40 * time.Millisecond)
		}
	}()

	// Execute Active-Passive Primary Failover from Host Alpha -> Host Beta!
	foRes, err := svc.FailoverEnvironmentPrimaryHost(ctx, admin, org.OrgID, haEnv.EnvID, srvB.ServerID, "primary host alpha degraded — promote standby beta")
	if err != nil {
		t.Fatalf("FailoverEnvironmentPrimaryHost: %v", err)
	}
	if !foRes.OldPrimaryFenced || !foRes.SNICertRehomed || foRes.PromotedPrimaryHostID != srvB.ServerID || foRes.BackupRestoredID != bkRec.BackupID {
		t.Fatalf("unexpected FailoverEnvironmentPrimaryHost result: %+v", foRes)
	}

	// 1. Prove Split-Brain Fencing on Host Alpha:
	//    (a) Stale-epoch RPC (`Epoch: 1 < foRes.FencedEpoch`) directly to Host Alpha's HostAgent MUST fail closed!
	alphaCli, err := agent.DialAgentRPC(fmt.Sprintf("127.0.0.1:%d", hostA.rpcPort), hostA.rawToken, hostA.hostID, hostA.certPEM, "")
	if err != nil {
		t.Fatalf("DialAgentRPC(Host Alpha): %v", err)
	}
	_, staleErr := alphaCli.Invoke(ctx, agent.AgentServiceName, "ActivateCutover", agent.ActivateCutoverReq{
		EnvID:     haEnv.EnvID,
		Domain:    haDomain,
		ReleaseID: foRes.ActiveReleaseID,
		Epoch:     1,
	}, rpc.CallOptions{Version: agent.AgentContractV2})
	_ = alphaCli.Close()
	if staleErr == nil || !strings.Contains(strings.ToLower(staleErr.Error()), "epoch") {
		t.Fatalf("expected stale-epoch split-brain rejection on Host Alpha, got: %v", staleErr)
	}

	//    (b) Direct HTTPS probe to fenced Host Alpha returns draining/404 and NEVER serves split-brain /items!
	stAlphaHealth, hdrAlpha, _, err := doSNIPort(hostA.httpsPort, haDomain, http.MethodGet, "/_rawxforge/healthz", "")
	if err != nil || stAlphaHealth != http.StatusServiceUnavailable || hdrAlpha.Get("X-RawGo-Host-Drain") != "draining" {
		t.Fatalf("expected 503 draining on fenced Host Alpha /_rawxforge/healthz, got st=%d hdr=%v err=%v", stAlphaHealth, hdrAlpha, err)
	}
	stAlphaItems, _, bodyAlphaItems, _ := doSNIPort(hostA.httpsPort, haDomain, http.MethodGet, "/items", "")
	if stAlphaItems == http.StatusOK && strings.Contains(bodyAlphaItems, `"ha-checkpoint-v1"`) {
		t.Fatalf("split-brain violation: fenced Host Alpha still served /items 200 OK!")
	}

	// 2. Prove Promoted Standby Host Beta serves https://ha-api.wave85.pilot.internal/items over re-homed TLS 1.3 SNI
	//    with pre-failover `ha-checkpoint-v1` restored AND accepts new post-failover writes!
	stBetaGet, _, bodyBetaGet, err := doSNIPort(hostB.httpsPort, haDomain, http.MethodGet, "/items", "")
	if err != nil || stBetaGet != http.StatusOK || !strings.Contains(bodyBetaGet, `"ha-checkpoint-v1"`) {
		t.Fatalf("expected pre-failover ha-checkpoint-v1 on promoted Host Beta, got st=%d body=%s err=%v", stBetaGet, bodyBetaGet, err)
	}
	if stPost, _, _, err := doSNIPort(hostB.httpsPort, haDomain, http.MethodPost, "/items", `{"key":"ha-tx-2","value":"ha-post-failover-v2"}`); err != nil || stPost != http.StatusCreated {
		t.Fatalf("post-failover write on Host Beta failed: st=%d err=%v", stPost, err)
	}
	stBetaAfter, _, bodyBetaAfter, err := doSNIPort(hostB.httpsPort, haDomain, http.MethodGet, "/items", "")
	if err != nil || stBetaAfter != http.StatusOK || !strings.Contains(bodyBetaAfter, `"ha-checkpoint-v1"`) || !strings.Contains(bodyBetaAfter, `"ha-post-failover-v2"`) {
		t.Fatalf("expected both pre- and post-failover items on Host Beta, got st=%d body=%s err=%v", stBetaAfter, bodyBetaAfter, err)
	}

	// 3. Co-verify Wave 85 561st & 562nd HostAgent RPCs on promoted Linux Host Beta!
	brdRec, err := svc.RunOrgBreslauerDuelCertify(ctx, admin, control.RunBreslauerDuelInput{
		OrgID: org.OrgID, ServerID: srvB.ServerID, ScannerName: "beta-561st-breslauerduel", Preset: "clean_breslauer_colussi_lsm",
	})
	if err != nil || !brdRec.HostAgentVerified || !brdRec.GateBreslauerDuelSafe {
		t.Fatalf("RunOrgBreslauerDuelCertify on Host Beta failed: %+v err=%v", brdRec, err)
	}
	aofRec, err := svc.RunOrgAhujaOrlinFlowCertify(ctx, admin, control.RunAhujaOrlinFlowInput{
		OrgID: org.OrgID, ServerID: srvB.ServerID, TopologyName: "beta-562nd-ahujaorlinflow", Preset: "ahuja_orlin_excess_scaling_optimal",
	})
	if err != nil || !aofRec.HostAgentVerified || !aofRec.GateAhujaOrlinFlowSafe {
		t.Fatalf("RunOrgAhujaOrlinFlowCertify on Host Beta failed: %+v err=%v", aofRec, err)
	}

	stopProber.Store(true)
	probeWG.Wait()
	if sibErr.Load() != 0 || sibOK.Load() < 10 {
		t.Fatalf("expected 0 sibling TLS 1.3 SNI drops during active-passive failover, got ok=%d err=%d", sibOK.Load(), sibErr.Load())
	}

	t.Logf("SSHD_MULTIHOST_ACTIVE_PASSIVE_FAILOVER_SPLIT_BRAIN_FENCE_PASS: Host Alpha fenced at epoch=%d (stale RPC rejected + 503 draining), Host Beta promoted with backup %s + re-homed TLS 1.3 SNI, %d sibling reads / 0 drops!",
		foRes.FencedEpoch, foRes.BackupRestoredID, sibOK.Load())
}
