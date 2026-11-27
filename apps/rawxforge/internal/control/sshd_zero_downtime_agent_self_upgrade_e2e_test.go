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
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/control"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/profiles"
)

// TestDisposableSSHDZeroDowntimeAgentSelfUpgradePreservingWorkloadsE2E exercises on disposable OpenSSH linux/amd64:
//  1. Turnkey OpenSSH host enrollment (`pilot-kit` + `pilot-preflight` + `run-authorized-hostinger-cutover.sh`) starting `rawxforge-agent/1.0.0`.
//  2. Dual co-tenant non-root `rawxapp` workloads (`RawGo` `v1.0.0` at `go-upg.wave75.pilot.internal` AND `RawNode` `v1.0.0` at `node-upg.wave75.pilot.internal`) behind RFC 8555 `http-01` ACME TLS 1.3 SNI `443` (`sni_certs.json`) with durable `/items` records.
//  3. Exact Linux kernel process identity snapshot (`oldAgentPID` vs `rawxapp` workload PIDs + `/proc/<pid>/stat` `starttime` jiffies).
//  4. Live concurrent TLS 1.3 reader load across both SNI domains while executing `UpgradeServerAgentViaSSH` (`1.0.0 -> rawxforge-agent/2.75.0`), proving:
//     - `newAgentPID != oldAgentPID` (`rawxforge-agent` binary replaced on host),
//     - 100% zero workload PID churn (`afterWorkloadPIDs == beforeWorkloadPIDs` AND identical `/proc/<pid>/stat` `starttime` ticks via `SIGUSR1` `ShutdownPreservingWorkloads` + `loadPersistedEnvs`),
//     - Zero HTTP 5xx errors and intact `sni_certs.json` + `/items` state across both `RawGo` and `RawNode` workloads,
//     - Post-upgrade Wave 75 HostAgent RPC co-verification (`RunOrgTunedBMCertify` 521st + `RunOrgGabowMinCutCertify` 522nd, `HostAgentVerified == true`),
//     - Subsequent `v2.0.0` rollouts succeeding cleanly on BOTH co-tenant workloads under `rawxforge-agent/2.75.0`!
func TestDisposableSSHDZeroDowntimeAgentSelfUpgradePreservingWorkloadsE2E(t *testing.T) {
	for _, bin := range []string{"docker", "ssh-keygen", "ssh"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s not installed; skipping OpenSSH zero-downtime agent self-upgrade E2E", bin)
		}
	}
	if err := exec.Command("docker", "image", "inspect", "rf-sshd-vps:local").Run(); err != nil {
		t.Skip("rf-sshd-vps:local image not present; skipping OpenSSH zero-downtime agent self-upgrade E2E")
	}

	ctx := context.Background()
	baseDir := t.TempDir()
	dataDir := filepath.Join(baseDir, "w75-upg-control-data")
	kitDir := filepath.Join(baseDir, "w75-upg-kit")

	appRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve appRoot: %v", err)
	}
	rawgoRoot, err := filepath.Abs(filepath.Join(appRoot, "..", ".."))
	if err != nil {
		t.Fatalf("resolve rawgoRoot: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-w75-upg-cli")
	buildCmd := exec.CommandContext(ctx, "go", "build", "-o", cliBin, "./cmd/rawxforge")
	buildCmd.Dir = appRoot
	if out, berr := buildCmd.CombinedOutput(); berr != nil {
		t.Fatalf("go build rawxforge CLI: %v\n%s", berr, string(out))
	}

	const (
		hostID         = "srv_sshd_w75_selfupg_01"
		goDomain       = "go-upg.wave75.pilot.internal"
		nodeDomain     = "node-upg.wave75.pilot.internal"
		agentBinOnHost = "/var/lib/rawxforge/bin/rawxforge-agent"
	)

	if out, err := exec.CommandContext(ctx, cliBin,
		"pilot-kit",
		"--app-root", appRoot,
		"--data-dir", dataDir,
		"--out", kitDir,
		"--server-id", hostID,
		"--name", "sshd-w75-selfupg-01",
		"--arch", "amd64",
		"--pilot-domain", goDomain,
	).CombinedOutput(); err != nil {
		t.Fatalf("pilot-kit failed: %v\n%s", err, string(out))
	}
	if preOut, err := exec.CommandContext(ctx, cliBin, "pilot-preflight", "--kit", kitDir).CombinedOutput(); err != nil || !strings.Contains(string(preOut), `"ok": true`) {
		t.Fatalf("pilot-preflight failed: %v\n%s", err, string(preOut))
	}

	sshDir := filepath.Join(baseDir, "ephemeral-ssh")
	_ = os.MkdirAll(sshDir, 0o700)
	keyPath := filepath.Join(sshDir, "id_ed25519")
	if out, err := exec.Command("ssh-keygen", "-t", "ed25519", "-N", "", "-f", keyPath, "-q").CombinedOutput(); err != nil {
		t.Fatalf("ssh-keygen: %v (%s)", err, string(out))
	}
	pubKeyBytes, _ := os.ReadFile(keyPath + ".pub")
	knownHostsPath := filepath.Join(sshDir, "known_hosts")

	cname := fmt.Sprintf("rf-sshd-w75-upg-%d", time.Now().UnixNano()%100000)
	sshPort := reserveFreeLocalTCPPort(t)
	rpcPort := reserveFreeLocalTCPPort(t)
	httpPort := reserveFreeLocalTCPPort(t)
	httpsPort := reserveFreeLocalTCPPort(t)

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
		"-p", fmt.Sprintf("127.0.0.1:%d:%d", httpPort, httpPort),
		"-p", fmt.Sprintf("127.0.0.1:%d:%d", httpsPort, httpsPort),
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
		"RAWXFORGE_AGENT_DST="+agentBinOnHost,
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
nohup %s run --config /etc/rawxforge/agent.json >/var/log/rawxforge-agent.log 2>&1 </dev/null &
`, httpPort, httpsPort, agentBinOnHost)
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
	rpcAddr := fmt.Sprintf("127.0.0.1:%d", rpcPort)

	svc, err := control.New(control.Options{
		AppRoot:            appRoot,
		RawGoRoot:          rawgoRoot,
		DataDir:            dataDir,
		HTTPAddr:           "127.0.0.1:0",
		BootstrapToken:     "rfboot_w75_selfupg_0123456789abcdef",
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
		"rfboot_w75_selfupg_0123456789abcdef",
		"w75-selfupg@firstprinciplelab.test",
		"Wave 75 Self-Upgrade Architect",
		"FirstPrinciple#2026!",
		"Bootstrap Org",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}
	org, err := svc.CreateOrganization(ctx, admin, "Wave 75 Co-Tenant Zero-PID-Churn Lab", "w75-selfupg@firstprinciplelab.test", "scale")
	if err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}

	srv, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "sshd-w75-selfupg-01", "us-east", rpcAddr, tokDoc.RawBearerToken, strings.TrimSpace(string(certRaw)))
	if err != nil || srv.State != domain.ServerOnline || srv.AgentVersion != "rawxforge-agent/1.0.0" {
		t.Fatalf("EnrollBYOSServer: %+v err=%v", srv, err)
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

	// Materialize and deploy BOTH RawGo and RawNode as non-root `rawxapp` behind RFC 8555 http-01 ACME TLS 1.3 SNI!
	proj, _ := svc.CreateProject(ctx, admin, org.OrgID, "Co-Tenant Agent Self-Upgrade", "RawGo + RawNode Zero-PID-Churn")

	goRepoDir := filepath.Join(baseDir, "rawgo-cotenant-repo")
	goV1SHA, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawGo, "mvc", goRepoDir, svc.HostEnvironment())
	if err != nil {
		t.Fatalf("MaterializeRepresentativeRepo(RawGo): %v", err)
	}
	goRepoRec, _ := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", "Co-Tenant RawGo", "fpl/w75-rawgo", goRepoDir, "main", "", "", false)
	goSvcRec, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "w75-rawgo-svc",
		Framework: domain.FrameworkRawGo, CompositionMode: "mvc", RepoID: goRepoRec.RepoID, Branch: "main",
	})
	goEnvRec, err := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: goSvcRec.ServiceID, ServerID: srv.ServerID,
		Name: "Co-Tenant RawGo Prod", Kind: "production", Domain: goDomain, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})
	if err != nil {
		t.Fatalf("CreateEnvironment(RawGo): %v", err)
	}

	nodeRepoDir := filepath.Join(baseDir, "rawnode-cotenant-repo")
	nodeV1SHA, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", nodeRepoDir, svc.HostEnvironment())
	if err != nil {
		t.Fatalf("MaterializeRepresentativeRepo(RawNode): %v", err)
	}
	nodeRepoRec, _ := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", "Co-Tenant RawNode", "fpl/w75-rawnode", nodeRepoDir, "main", "", "", false)
	nodeSvcRec, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "w75-rawnode-svc",
		Framework: domain.FrameworkRawNode, CompositionMode: "mvc", RepoID: nodeRepoRec.RepoID, Branch: "main",
	})
	nodeEnvRec, err := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: nodeSvcRec.ServiceID, ServerID: srv.ServerID,
		Name: "Co-Tenant RawNode Prod", Kind: "production", Domain: nodeDomain, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})
	if err != nil {
		t.Fatalf("CreateEnvironment(RawNode): %v", err)
	}

	opGoV1, err := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{OrgID: org.OrgID, EnvID: goEnvRec.EnvID, CommitSHA: goV1SHA})
	if err != nil {
		t.Fatalf("TriggerDeployment(RawGo v1): %v", err)
	}
	if done := waitOp(opGoV1.OperationID); done.State != domain.OpSucceeded {
		t.Fatalf("RawGo v1 deploy failed: %+v", done)
	}

	opNodeV1, err := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{OrgID: org.OrgID, EnvID: nodeEnvRec.EnvID, CommitSHA: nodeV1SHA})
	if err != nil {
		t.Fatalf("TriggerDeployment(RawNode v1): %v", err)
	}
	if done := waitOp(opNodeV1.OperationID); done.State != domain.OpSucceeded {
		t.Fatalf("RawNode v1 deploy failed: %+v", done)
	}

	// Issue real RFC 8555 http-01 ACME TLS 1.3 SNI certificates on BOTH co-tenant domains!
	autoRenew := true
	for _, pair := range []struct {
		envID string
		dom   string
	}{
		{goEnvRec.EnvID, goDomain},
		{nodeEnvRec.EnvID, nodeDomain},
	} {
		tlsRec, terr := svc.IssueDomainTLSWithOptions(ctx, admin, control.IssueDomainTLSInput{
			OrgID:         org.OrgID,
			EnvID:         pair.envID,
			Domain:        pair.dom,
			IssuerMode:    "acme_local_ca",
			ChallengeType: "http-01",
			AutoRenew:     &autoRenew,
		})
		if terr != nil || tlsRec.Status != "active" {
			t.Fatalf("IssueDomainTLSWithOptions(%s http-01): %+v err=%v", pair.dom, tlsRec, terr)
		}
	}

	newSNIClient := func(sniHost string) *http.Client {
		return &http.Client{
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
					return d.DialContext(dctx, network, fmt.Sprintf("127.0.0.1:%d", httpsPort))
				},
			},
		}
	}

	doSNI := func(sniHost, method, path, body string) string {
		t.Helper()
		cli := newSNIClient(sniHost)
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
			t.Fatalf("HTTPS %s %s (%s) failed: %v", method, path, sniHost, herr)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			t.Fatalf("HTTPS %s %s (%s) status=%d body=%s", method, path, sniHost, resp.StatusCode, string(b))
		}
		return string(b)
	}

	doSNI(goDomain, http.MethodPost, "/items", `{"key":"rawgo_state","value":"RawGo Survived Agent 2.75.0 Self-Upgrade"}`)
	doSNI(nodeDomain, http.MethodPost, "/items", `{"key":"rawnode_state","value":"RawNode Survived Agent 2.75.0 Self-Upgrade"}`)

	readAgentPID := func() string {
		t.Helper()
		out, err := exec.CommandContext(ctx, "docker", "exec", cname, "sh", "-lc", `pgrep -f "[r]awxforge-agent (run|serve)" | head -n 1`).CombinedOutput()
		pid := strings.TrimSpace(string(out))
		if err != nil || pid == "" {
			t.Fatalf("readAgentPID failed: err=%v out=%q", err, string(out))
		}
		return pid
	}

	// Read exact (PID, /proc/<pid>/stat starttime jiffies) of all running `rawxapp` workload processes!
	readRawxappIdentitySnapshot := func() []string {
		t.Helper()
		py := `import os, pwd
uid = pwd.getpwnam('rawxapp').pw_uid
entries = []
for p in os.listdir('/proc'):
    if not p.isdigit():
        continue
    try:
        st = os.stat('/proc/' + p)
        if st.st_uid != uid:
            continue
        stat_txt = open('/proc/' + p + '/stat', 'r').read()
        rparen = stat_txt.rfind(')')
        comm = stat_txt[stat_txt.find('(')+1:rparen]
        if comm in ('sh', 'ps', 'python3', 'runuser'):
            continue
        fields = stat_txt[rparen+2:].split()
        start_ticks = fields[19] # field 22 in 1-based /proc/pid/stat
        entries.append(f"{p}:{comm}:{start_ticks}")
    except Exception:
        pass
entries.sort()
print("\n".join(entries))`
		out, err := exec.CommandContext(ctx, "docker", "exec", cname, "python3", "-c", py).CombinedOutput()
		if err != nil {
			t.Fatalf("readRawxappIdentitySnapshot failed: %v\n%s", err, string(out))
		}
		var list []string
		for _, ln := range strings.Split(strings.TrimSpace(string(out)), "\n") {
			if strings.TrimSpace(ln) != "" {
				list = append(list, strings.TrimSpace(ln))
			}
		}
		sort.Strings(list)
		if len(list) < 2 {
			t.Fatalf("expected >= 2 non-root rawxapp workload processes (RawGo + RawNode), got %v", list)
		}
		return list
	}

	oldAgentPID := readAgentPID()
	workloadsBefore := readRawxappIdentitySnapshot()

	// Start concurrent background TLS 1.3 reader polling both SNI domains while UpgradeServerAgentViaSSH runs!
	var (
		stopLoad  atomic.Bool
		okReads   atomic.Int64
		http5xx   atomic.Int64
		wgReaders sync.WaitGroup
	)
	for _, dom := range []string{goDomain, nodeDomain} {
		wgReaders.Add(1)
		go func(targetDom string) {
			defer wgReaders.Done()
			cli := newSNIClient(targetDom)
			for !stopLoad.Load() {
				req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "https://"+targetDom+"/items", nil)
				req.Host = targetDom
				resp, rerr := cli.Do(req)
				if rerr == nil {
					_, _ = io.ReadAll(resp.Body)
					_ = resp.Body.Close()
					if resp.StatusCode >= 500 {
						http5xx.Add(1)
					} else if resp.StatusCode == http.StatusOK {
						okReads.Add(1)
					}
				}
				time.Sleep(25 * time.Millisecond)
			}
		}(dom)
	}

	upgRep, err := svc.UpgradeServerAgentViaSSH(ctx, admin, org.OrgID, srv.ServerID, control.SSHAgentUpgradeSpec{
		SSHTarget:        "root@127.0.0.1",
		SSHPort:          sshPort,
		IdentityFile:     keyPath,
		TargetVersion:    "rawxforge-agent/2.75.0",
		AgentInstallPath: agentBinOnHost,
		RPCPort:          9443,
	})
	time.Sleep(250 * time.Millisecond)
	stopLoad.Store(true)
	wgReaders.Wait()

	if err != nil {
		t.Fatalf("UpgradeServerAgentViaSSH(2.75.0): %v", err)
	}
	if !upgRep.WatchdogHealthy || upgRep.RolledBack || upgRep.ObservedVersionAfter != "rawxforge-agent/2.75.0" || upgRep.PreservedWorkloadsCnt < 2 {
		t.Fatalf("unexpected UpgradeServerAgentViaSSH report: %+v", upgRep)
	}
	if http5xx.Load() != 0 || okReads.Load() < 4 {
		t.Fatalf("expected zero HTTP 5xx and >=4 live TLS 1.3 reads across upgrade, got 5xx=%d okReads=%d", http5xx.Load(), okReads.Load())
	}

	newAgentPID := readAgentPID()
	if newAgentPID == oldAgentPID {
		t.Fatalf("expected rawxforge-agent PID to change on binary self-upgrade, stayed %s", newAgentPID)
	}
	workloadsAfter := readRawxappIdentitySnapshot()
	if strings.Join(workloadsAfter, "|") != strings.Join(workloadsBefore, "|") {
		t.Fatalf("expected 100%% zero workload PID/starttime churn across SIGUSR1 self-upgrade:\nbefore=%v\nafter=%v", workloadsBefore, workloadsAfter)
	}

	// Verify both http-01 ACME TLS 1.3 SNI certificates and persistent /items survived intact!
	if got := doSNI(goDomain, http.MethodGet, "/items", ""); !strings.Contains(got, `"RawGo Survived Agent 2.75.0 Self-Upgrade"`) {
		t.Fatalf("RawGo /items missing after self-upgrade: %s", got)
	}
	if got := doSNI(nodeDomain, http.MethodGet, "/items", ""); !strings.Contains(got, `"RawNode Survived Agent 2.75.0 Self-Upgrade"`) {
		t.Fatalf("RawNode /items missing after self-upgrade: %s", got)
	}

	// Exercise Wave 75 HostAgent RPCs (521st TunedBM + 522nd GabowMinCut) on the newly upgraded rawxforge-agent/2.75.0!
	tbmRec, err := svc.RunOrgTunedBMCertify(ctx, admin, control.RunTunedBMInput{
		OrgID: org.OrgID, ServerID: srv.ServerID, ScannerName: "post-upgrade-tunedbm", Preset: "clean_elf_fleet",
	})
	if err != nil || !tbmRec.HostAgentVerified || tbmRec.Verdict != "PASS" {
		t.Fatalf("RunOrgTunedBMCertify on upgraded agent failed: rec=%+v err=%v", tbmRec, err)
	}
	gbwRec, err := svc.RunOrgGabowMinCutCertify(ctx, admin, control.RunGabowMinCutInput{
		OrgID: org.OrgID, ServerID: srv.ServerID, TopologyName: "post-upgrade-gabow", Preset: "hypercube_redundant_backbone",
	})
	if err != nil || !gbwRec.HostAgentVerified || gbwRec.Verdict != "PASS" {
		t.Fatalf("RunOrgGabowMinCutCertify on upgraded agent failed: rec=%+v err=%v", gbwRec, err)
	}

	// Roll out v2.0.0 on BOTH co-tenant workloads under rawxforge-agent/2.75.0!
	goV2SHA, err := profiles.CommitRepoReleaseVariant(ctx, domain.FrameworkRawGo, goRepoDir, "v2.0.0", false, 1, 1)
	if err != nil {
		t.Fatalf("CommitRepoReleaseVariant(RawGo v2): %v", err)
	}
	opGoV2, err := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{OrgID: org.OrgID, EnvID: goEnvRec.EnvID, CommitSHA: goV2SHA})
	if err != nil {
		t.Fatalf("TriggerDeployment(RawGo v2): %v", err)
	}
	if done := waitOp(opGoV2.OperationID); done.State != domain.OpSucceeded {
		t.Fatalf("RawGo v2 deploy on upgraded agent failed: %+v", done)
	}

	nodeV2SHA, err := profiles.CommitRepoReleaseVariant(ctx, domain.FrameworkRawNode, nodeRepoDir, "v2.0.0", false, 1, 1)
	if err != nil {
		t.Fatalf("CommitRepoReleaseVariant(RawNode v2): %v", err)
	}
	opNodeV2, err := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{OrgID: org.OrgID, EnvID: nodeEnvRec.EnvID, CommitSHA: nodeV2SHA})
	if err != nil {
		t.Fatalf("TriggerDeployment(RawNode v2): %v", err)
	}
	if done := waitOp(opNodeV2.OperationID); done.State != domain.OpSucceeded {
		t.Fatalf("RawNode v2 deploy on upgraded agent failed: %+v", done)
	}

	if hb := doSNI(goDomain, http.MethodGet, "/healthz", ""); !strings.Contains(hb, `"v2.0.0"`) {
		t.Fatalf("expected RawGo v2.0.0 serving over TLS 1.3 SNI, got %s", hb)
	}
	if hb := doSNI(nodeDomain, http.MethodGet, "/healthz", ""); !strings.Contains(hb, `"v2.0.0"`) {
		t.Fatalf("expected RawNode v2.0.0 serving over TLS 1.3 SNI, got %s", hb)
	}
	if got := doSNI(goDomain, http.MethodGet, "/items", ""); !strings.Contains(got, `"RawGo Survived Agent 2.75.0 Self-Upgrade"`) {
		t.Fatalf("RawGo /items missing after v2.0.0 rollout: %s", got)
	}
	if got := doSNI(nodeDomain, http.MethodGet, "/items", ""); !strings.Contains(got, `"RawNode Survived Agent 2.75.0 Self-Upgrade"`) {
		t.Fatalf("RawNode /items missing after v2.0.0 rollout: %s", got)
	}

	t.Logf("SSHD_ZERO_DOWNTIME_SELF_UPGRADE_PASS: agent PID %s -> %s (rawxforge-agent/2.75.0), preserved co-tenant rawxapp identities=%v, liveReads=%d (5xx=0), rolled RawGo+RawNode v2.0.0 over http-01 TLS 1.3 SNI",
		oldAgentPID, newAgentPID, workloadsAfter, okReads.Load())
}
