package control_test

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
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

// TestDisposableSSHDCoTenantZeroDowntimeAgentSelfUpgradeWatchdogRollbackAndPIDContinuityE2E qualifies on a live
// disposable linux/amd64 OpenSSH container (`rf-sshd-vps:local` enrolled via `run-authorized-hostinger-cutover.sh`):
//  1. 3-Framework Co-Tenant `RawGo` (`upg-go.wave81.pilot.internal`) + `RawNode` (`upg-node.wave81.pilot.internal`) +
//     `RawPy` (`upg-py.wave81.pilot.internal`) running strictly as non-root `rawxapp` behind `http-01` ACME TLS 1.3 SNI.
//  2. Faulted crash-loop ELF64 candidate (`rawxforge-agent/0.0.0-crashloop`) -> on-host watchdog automatically rolls
//     back to `rawxforge-agent/1.0.0` (`ErrAgentUpgradeRolledBack`) with 100% identical `/proc/<pid>/stat`
//     `(pid:comm:starttime_ticks)` across all 3 supervised `rawxapp` customer processes!
//  3. Corrupted non-ELF binary streamed via `POST /api/v1/servers/<id>/ssh-upgrade-agent` -> `409 Conflict` after
//     watchdog rollback with 100% identical `/proc/<pid>/stat` across all 3 `rawxapp` processes!
//  4. Clean zero-downtime `rawxforge ssh-upgrade-agent` CLI cutover (`rawxforge-agent/1.0.0 -> rawxforge-agent/1.81.0`)
//     under concurrent 3-domain TLS 1.3 SNI traffic (`0` HTTP `5xx`), proving `agent` PID replacement with ZERO
//     `/proc/<pid>/stat` PID/starttime churn across all 3 customer workloads, Wave 81 `545th`/`546th` HostAgent RPCs,
//     and post-upgrade `v2.0.0` deployments across all 3 co-tenant frameworks!
func TestDisposableSSHDCoTenantZeroDowntimeAgentSelfUpgradeWatchdogRollbackAndPIDContinuityE2E(t *testing.T) {
	for _, bin := range []string{"docker", "ssh-keygen", "ssh", "python3"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s not installed; skipping OpenSSH co-tenant agent self-upgrade watchdog & PID continuity E2E", bin)
		}
	}
	if err := exec.Command("docker", "image", "inspect", "rf-sshd-vps:local").Run(); err != nil {
		t.Skip("rf-sshd-vps:local image not present; skipping OpenSSH co-tenant agent self-upgrade watchdog & PID continuity E2E")
	}

	ctx := context.Background()
	baseDir := t.TempDir()
	dataDir := filepath.Join(baseDir, "w81-upg-cp-data")
	kitDir := filepath.Join(baseDir, "w81-upg-kit")

	appRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve appRoot: %v", err)
	}
	rawgoRoot, err := filepath.Abs(filepath.Join(appRoot, "..", ".."))
	if err != nil {
		t.Fatalf("resolve rawgoRoot: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-w81-upg-cli")
	buildCmd := exec.CommandContext(ctx, "go", "build", "-o", cliBin, "./cmd/rawxforge")
	buildCmd.Dir = appRoot
	if out, berr := buildCmd.CombinedOutput(); berr != nil {
		t.Fatalf("go build rawxforge CLI: %v\n%s", berr, string(out))
	}

	const hostID = "srv_sshd_w81_selfupg_01"
	const agentBinOnHost = "/var/lib/rawxforge/bin/rawxforge-agent"
	const goDomain = "upg-go.wave81.pilot.internal"
	const nodeDomain = "upg-node.wave81.pilot.internal"
	const pyDomain = "upg-py.wave81.pilot.internal"

	if out, err := exec.CommandContext(ctx, cliBin,
		"pilot-kit",
		"--app-root", appRoot,
		"--data-dir", dataDir,
		"--out", kitDir,
		"--server-id", hostID,
		"--name", "sshd-w81-selfupg-01",
		"--arch", "amd64",
		"--pilot-domain", goDomain,
	).CombinedOutput(); err != nil {
		t.Fatalf("pilot-kit failed: %v\n%s", err, string(out))
	}
	if preflightOut, err := exec.CommandContext(ctx, cliBin, "pilot-preflight", "--kit", kitDir).CombinedOutput(); err != nil || !strings.Contains(string(preflightOut), `"ok": true`) {
		t.Fatalf("pilot-preflight failed: %v\n%s", err, string(preflightOut))
	}

	sshDir := filepath.Join(baseDir, "ephemeral-ssh")
	_ = os.MkdirAll(sshDir, 0o700)
	keyPath := filepath.Join(sshDir, "id_ed25519")
	if out, err := exec.Command("ssh-keygen", "-t", "ed25519", "-N", "", "-f", keyPath, "-q").CombinedOutput(); err != nil {
		t.Fatalf("ssh-keygen: %v (%s)", err, string(out))
	}
	pubKeyBytes, _ := os.ReadFile(keyPath + ".pub")
	knownHostsPath := filepath.Join(sshDir, "known_hosts")

	cname := fmt.Sprintf("rf-sshd-w81upg-%d", time.Now().UnixNano()%100000)
	sshPort := reserveFreeLocalTCPPort(t)
	rpcPort := reserveFreeLocalTCPPort(t)
	httpPort := reserveFreeLocalTCPPort(t)
	httpsPort := reserveFreeLocalTCPPort(t)
	legacyHTTP := reserveFreeLocalTCPPort(t)
	legacyHTTPS := reserveFreeLocalTCPPort(t)

	if out, err := exec.Command("docker",
		"run", "-d", "--name", cname,
		"--tmpfs", "/var/lib/rawxforge:rw,exec,size=512m",
		"--tmpfs", "/etc/rawxforge:rw,size=8m",
		"--tmpfs", "/tmp:rw,exec,size=256m",
		"--tmpfs", "/var/log:rw,size=64m",
		"--tmpfs", "/home:rw,exec,size=128m",
		"--tmpfs", "/root:rw,exec,mode=0700,size=128m",
		"--tmpfs", "/run/sshd:rw,mode=0755,size=8m",
		"-p", fmt.Sprintf("127.0.0.1:%d:22", sshPort),
		"-p", fmt.Sprintf("127.0.0.1:%d:9443", rpcPort),
		"-p", fmt.Sprintf("127.0.0.1:%d:80", legacyHTTP),
		"-p", fmt.Sprintf("127.0.0.1:%d:443", legacyHTTPS),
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
nohup /var/lib/rawxforge/bin/rawxforge-agent run --config /etc/rawxforge/agent.json >/var/log/rawxforge-agent.log 2>&1 </dev/null &
`, httpPort, httpsPort)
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
	initialRawToken := tokDoc.RawBearerToken
	certRaw, _ := os.ReadFile(filepath.Join(kitDir, "pinned-agent-cert.pem"))
	certPEM := strings.TrimSpace(string(certRaw))
	rpcAddr := fmt.Sprintf("127.0.0.1:%d", rpcPort)

	svc, err := control.New(control.Options{
		AppRoot:            appRoot,
		RawGoRoot:          rawgoRoot,
		DataDir:            dataDir,
		HTTPAddr:           "127.0.0.1:0",
		BootstrapToken:     "rfboot_w81_upg_0123456789abcdef",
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
		"rfboot_w81_upg_0123456789abcdef",
		"upg-architect-w81@firstprinciplelab.test",
		"Wave 81 Upgrade Architect",
		"FirstPrinciple#2026!",
		"Bootstrap Org",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}
	org, err := svc.CreateOrganization(ctx, admin, "Wave 81 Co-Tenant Agent Upgrade Lab", "upg-architect-w81@firstprinciplelab.test", "scale")
	if err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}

	srv, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "sshd-w81-selfupg-01", "us-east", rpcAddr, initialRawToken, certPEM)
	if err != nil || srv.State != domain.ServerOnline || srv.AgentVersion != "rawxforge-agent/1.0.0" {
		t.Fatalf("EnrollBYOSServer: %+v err=%v", srv, err)
	}

	_, apiTok, err := svc.MintAPIToken(ctx, admin, org.OrgID, "w81-upg-cli-tok", domain.RoleAdmin, 7)
	if err != nil {
		t.Fatalf("MintAPIToken: %v", err)
	}
	baseURL := "http://" + svc.Addr()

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

	proj, _ := svc.CreateProject(ctx, admin, org.OrgID, "Wave 81 3-Framework Agent Self-Upgrade", "RawGo + RawNode + RawPy Watchdog & PID Continuity")

	type tenantSpec struct {
		label   string
		fw      string
		domain  string
		repoDir string
		envID   string
		itemVal string
	}
	tenants := []*tenantSpec{
		{label: "rawgo", fw: domain.FrameworkRawGo, domain: goDomain, itemVal: "RawGo Survived Crash-Loop + Corrupt-ELF + 1.81.0 Self-Upgrade"},
		{label: "rawnode", fw: domain.FrameworkRawNode, domain: nodeDomain, itemVal: "RawNode Survived Crash-Loop + Corrupt-ELF + 1.81.0 Self-Upgrade"},
		{label: "rawpy", fw: domain.FrameworkRawPy, domain: pyDomain, itemVal: "RawPy Survived Crash-Loop + Corrupt-ELF + 1.81.0 Self-Upgrade"},
	}

	autoRenew := true
	for _, ts := range tenants {
		ts.repoDir = filepath.Join(baseDir, ts.label+"-cotenant-repo")
		v1SHA, merr := profiles.MaterializeRepresentativeRepo(ctx, ts.fw, "mvc", ts.repoDir, svc.HostEnvironment())
		if merr != nil {
			t.Fatalf("MaterializeRepresentativeRepo(%s): %v", ts.label, merr)
		}
		repoRec, _ := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", "Upg "+ts.label, "fpl/w81-upg-"+ts.label, ts.repoDir, "main", "", "", false)
		svcRec, _ := svc.CreateService(ctx, admin, domain.Service{
			OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "w81-upg-" + ts.label,
			Framework: ts.fw, CompositionMode: "mvc", RepoID: repoRec.RepoID, Branch: "main",
		})
		envRec, eerr := svc.CreateEnvironment(ctx, admin, domain.Environment{
			OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: svcRec.ServiceID, ServerID: srv.ServerID,
			Name: "Upg " + ts.label + " Prod", Kind: "production", Domain: ts.domain, AllowRootFixture: false, RuntimeUser: "rawxapp",
		})
		if eerr != nil {
			t.Fatalf("CreateEnvironment(%s): %v", ts.label, eerr)
		}
		ts.envID = envRec.EnvID
		opV1, derr := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{OrgID: org.OrgID, EnvID: ts.envID, CommitSHA: v1SHA})
		if derr != nil {
			t.Fatalf("TriggerDeployment(%s v1): %v", ts.label, derr)
		}
		if done := waitOp(opV1.OperationID); done.State != domain.OpSucceeded {
			t.Fatalf("%s v1 deploy failed: %+v", ts.label, done)
		}
		tlsRec, terr := svc.IssueDomainTLSWithOptions(ctx, admin, control.IssueDomainTLSInput{
			OrgID: org.OrgID, EnvID: ts.envID, Domain: ts.domain,
			IssuerMode: "acme_local_ca", ChallengeType: "http-01", AutoRenew: &autoRenew,
		})
		if terr != nil || tlsRec.Status != "active" {
			t.Fatalf("IssueDomainTLSWithOptions(%s http-01): %+v err=%v", ts.domain, tlsRec, terr)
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

	for _, ts := range tenants {
		doSNI(ts.domain, http.MethodPost, "/items", fmt.Sprintf(`{"key":"%s_state","value":%q}`, ts.label, ts.itemVal))
	}

	readAgentPID := func() string {
		t.Helper()
		out, perr := exec.CommandContext(ctx, "docker", "exec", cname, "sh", "-lc", `pgrep -f "[r]awxforge-agent (run|serve)" | head -n 1`).CombinedOutput()
		pid := strings.TrimSpace(string(out))
		if perr != nil || pid == "" {
			t.Fatalf("readAgentPID failed: err=%v out=%q", perr, string(out))
		}
		return pid
	}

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
        if comm in ('sh', 'ps', 'runuser'):
            continue
        fields = stat_txt[rparen+2:].split()
        start_ticks = fields[19]
        entries.append(f"{p}:{comm}:{start_ticks}")
    except Exception:
        pass
entries.sort()
print("\n".join(entries))`
		out, perr := exec.CommandContext(ctx, "docker", "exec", cname, "python3", "-c", py).CombinedOutput()
		if perr != nil {
			t.Fatalf("readRawxappIdentitySnapshot failed: %v\n%s", perr, string(out))
		}
		var list []string
		for _, ln := range strings.Split(strings.TrimSpace(string(out)), "\n") {
			if strings.TrimSpace(ln) != "" {
				list = append(list, strings.TrimSpace(ln))
			}
		}
		sort.Strings(list)
		if len(list) < 3 {
			t.Fatalf("expected >= 3 non-root rawxapp workload processes (RawGo + RawNode + RawPy), got %v", list)
		}
		return list
	}

	agentPIDInitial := readAgentPID()
	workloadsBefore := readRawxappIdentitySnapshot()

	// =========================================================================
	// 1. Faulted Crash-Loop Candidate (`0.0.0-crashloop`) -> Watchdog Auto-Rollback + Zero PID Churn
	// =========================================================================
	crashBinPath, _, err := svc.BuildLinuxAgentBinaryWithVersion(ctx, "amd64", "rawxforge-agent/0.0.0-crashloop")
	if err != nil {
		t.Fatalf("BuildLinuxAgentBinaryWithVersion(crashloop): %v", err)
	}
	rbRep, rbErr := svc.UpgradeServerAgentViaSSH(ctx, admin, org.OrgID, srv.ServerID, control.SSHAgentUpgradeSpec{
		SSHTarget:           "root@127.0.0.1",
		SSHPort:             sshPort,
		IdentityFile:        keyPath,
		TargetVersion:       "rawxforge-agent/0.0.0-crashloop",
		CandidateBinaryPath: crashBinPath,
		AgentInstallPath:    agentBinOnHost,
		RPCPort:             9443,
	})
	if !errors.Is(rbErr, control.ErrAgentUpgradeRolledBack) || !rbRep.RolledBack || rbRep.ObservedVersionAfter != "rawxforge-agent/1.0.0" {
		t.Fatalf("expected ErrAgentUpgradeRolledBack preserving rawxforge-agent/1.0.0, got rep=%+v err=%v", rbRep, rbErr)
	}
	if got := readRawxappIdentitySnapshot(); !slices.Equal(got, workloadsBefore) {
		t.Fatalf("expected 0 PID/starttime churn across crash-loop rollback: before=%v after=%v", workloadsBefore, got)
	}
	for _, ts := range tenants {
		if ib := doSNI(ts.domain, http.MethodGet, "/items", ""); !strings.Contains(ib, ts.itemVal) {
			t.Fatalf("expected %s /items intact after crash-loop watchdog rollback, got %s", ts.label, ib)
		}
	}

	// =========================================================================
	// 2. Corrupted Non-ELF Candidate (`POST /api/v1/servers/<id>/ssh-upgrade-agent` -> 409 Conflict)
	// =========================================================================
	corruptPath := filepath.Join(baseDir, "corrupted-w81-agent-bin")
	_ = os.WriteFile(corruptPath, []byte("not-a-valid-linux-elf64-binary"), 0o755)
	corruptReq, _ := http.NewRequestWithContext(ctx, http.MethodPost,
		fmt.Sprintf("%s/api/v1/servers/%s/ssh-upgrade-agent", baseURL, srv.ServerID),
		strings.NewReader(fmt.Sprintf(`{"org_id":%q,"spec":{"ssh_target":"root@127.0.0.1","ssh_port":%d,"identity_file":%q,"target_version":"rawxforge-agent/9.9.9-corrupt","candidate_binary_path":%q,"agent_install_path":%q,"rpc_port":9443}}`,
			org.OrgID, sshPort, keyPath, corruptPath, agentBinOnHost)))
	corruptReq.Header.Set("Authorization", "Bearer "+apiTok)
	corruptReq.Header.Set("Content-Type", "application/json")
	corruptResp, err := http.DefaultClient.Do(corruptReq)
	if err != nil || corruptResp.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 Conflict on corrupted binary watchdog rollback, got resp=%v err=%v", corruptResp, err)
	}
	_ = corruptResp.Body.Close()
	if got := readRawxappIdentitySnapshot(); !slices.Equal(got, workloadsBefore) {
		t.Fatalf("expected 0 PID/starttime churn across corrupt-ELF rollback: before=%v after=%v", workloadsBefore, got)
	}

	// =========================================================================
	// 3. Clean Zero-Downtime CLI Self-Upgrade (`1.0.0 -> 1.81.0`) Under Concurrent 3-Domain TLS 1.3 Load
	// =========================================================================
	agentPIDPreCleanUpgrade := readAgentPID()
	var (
		stopLoad  atomic.Bool
		okReads   atomic.Int64
		http5xx   atomic.Int64
		wgReaders sync.WaitGroup
	)
	for _, ts := range tenants {
		wgReaders.Add(1)
		go func(dom string) {
			defer wgReaders.Done()
			cli := newSNIClient(dom)
			for !stopLoad.Load() {
				req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "https://"+dom+"/items", nil)
				req.Host = dom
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
		}(ts.domain)
	}

	upgOutBytes, err := exec.CommandContext(ctx, cliBin,
		"ssh-upgrade-agent",
		"--server", baseURL,
		"--token", apiTok,
		"--org-id", org.OrgID,
		"--server-id", srv.ServerID,
		"--ssh", "root@127.0.0.1",
		"--ssh-port", fmt.Sprintf("%d", sshPort),
		"--identity-file", keyPath,
		"--target-version", "rawxforge-agent/1.81.0",
		"--agent-install-path", agentBinOnHost,
		"--rpc-port", "9443",
	).CombinedOutput()
	time.Sleep(250 * time.Millisecond)
	stopLoad.Store(true)
	wgReaders.Wait()

	if err != nil {
		t.Fatalf("CLI ssh-upgrade-agent failed: %v\n%s", err, string(upgOutBytes))
	}
	upgOut := string(upgOutBytes)
	for _, want := range []string{
		`"watchdog_healthy": true`,
		`"rolled_back": false`,
		`"observed_version_after": "rawxforge-agent/1.81.0"`,
	} {
		if !strings.Contains(upgOut, want) {
			t.Fatalf("missing %s in ssh-upgrade-agent CLI output: %s", want, upgOut)
		}
	}
	if http5xx.Load() != 0 || okReads.Load() < 6 {
		t.Fatalf("expected 0 HTTP 5xx and >=6 live TLS 1.3 reads across 3-domain upgrade, got 5xx=%d okReads=%d", http5xx.Load(), okReads.Load())
	}

	agentPIDPostUpgrade := readAgentPID()
	if agentPIDPostUpgrade == agentPIDPreCleanUpgrade {
		t.Fatalf("expected rawxforge-agent PID to change on clean 1.81.0 cutover, stayed %s (initial=%s)", agentPIDPostUpgrade, agentPIDInitial)
	}
	if got := readRawxappIdentitySnapshot(); !slices.Equal(got, workloadsBefore) {
		t.Fatalf("expected 100%% identical /proc/<pid>/stat across crash-loop + corrupt-ELF + 1.81.0 cutover: before=%v after=%v", workloadsBefore, got)
	}

	// Verify live HostAgent RPC reports rawxforge-agent/1.81.0, zero drift, and executes Wave 81 545th/546th RPCs!
	rpcCli, err := agent.DialAgentRPC(rpcAddr, initialRawToken, hostID, certPEM, srv.TLSFingerprintSHA)
	if err != nil {
		t.Fatalf("DialAgentRPC post-upgrade: %v", err)
	}
	respRaw, iErr := rpcCli.Invoke(ctx, agent.AgentServiceName, "InspectHost", agent.InspectHostReq{}, rpc.CallOptions{Version: agent.AgentContractV2})
	_ = rpcCli.Close()
	if iErr != nil {
		t.Fatalf("InspectHost post-upgrade failed: %v", iErr)
	}
	var insp agent.InspectHostResp
	_ = json.Unmarshal(respRaw.RawPayload, &insp)
	if insp.AgentVersion != "rawxforge-agent/1.81.0" || insp.DriftSummary != "" || insp.ManagedProcessCnt < 3 {
		t.Fatalf("unexpected post-upgrade InspectHost state: %+v", insp)
	}

	cryRec, err := svc.RunOrgCrochemoreRytterCertify(ctx, admin, control.RunCrochemoreRytterInput{
		OrgID: org.OrgID, ServerID: srv.ServerID, ScannerName: "sshd-w81-upg-cry", Preset: "clean_prefix_cube_lsm",
	})
	if err != nil || !cryRec.HostAgentVerified || cryRec.Verdict != "PASS" {
		t.Fatalf("RunOrgCrochemoreRytterCertify on 1.81.0 agent failed: rec=%+v err=%v", cryRec, err)
	}
	pfpRec, err := svc.RunOrgPreflowPushCertify(ctx, admin, control.RunPreflowPushInput{
		OrgID: org.OrgID, ServerID: srv.ServerID, TopologyName: "sshd-w81-upg-pfp", Preset: "excess_scaling_fabric_optimal",
	})
	if err != nil || !pfpRec.HostAgentVerified || pfpRec.Verdict != "PASS" {
		t.Fatalf("RunOrgPreflowPushCertify on 1.81.0 agent failed: rec=%+v err=%v", pfpRec, err)
	}

	// =========================================================================
	// 4. Post-Upgrade Co-Tenant `v2.0.0` Rollouts Across All 3 Frameworks (`RawGo`, `RawNode`, `RawPy`)
	// =========================================================================
	for _, ts := range tenants {
		v2SHA, cerr := profiles.CommitRepoReleaseVariant(ctx, ts.fw, ts.repoDir, "v2.0.0", false, 1, 1)
		if cerr != nil {
			t.Fatalf("CommitRepoReleaseVariant(%s v2.0.0): %v", ts.label, cerr)
		}
		opV2, derr := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{OrgID: org.OrgID, EnvID: ts.envID, CommitSHA: v2SHA})
		if derr != nil {
			t.Fatalf("TriggerDeployment(%s v2.0.0): %v", ts.label, derr)
		}
		if done := waitOp(opV2.OperationID); done.State != domain.OpSucceeded {
			t.Fatalf("post-upgrade %s v2.0.0 deploy failed: %+v", ts.label, done)
		}
		if hb := doSNI(ts.domain, http.MethodGet, "/healthz", ""); !strings.Contains(hb, `"v2.0.0"`) {
			t.Fatalf("expected v2.0.0 serving on %s after upgrade, got %s", ts.label, hb)
		}
		if ib := doSNI(ts.domain, http.MethodGet, "/items", ""); !strings.Contains(ib, ts.itemVal) {
			t.Fatalf("expected persistent %s /items preserved across v2.0.0 rollout on 1.81.0 agent, got %s", ts.label, ib)
		}
	}

	t.Logf("SSHD_COTENANT_AGENT_SELF_UPGRADE_WATCHDOG_PID_CONTINUITY_PASS: crash-loop & corrupt-ELF rolled back, 3 co-tenant rawxapp processes %v preserved 100%% identical across rollbacks + 1.81.0 upgrade (0 5xx across %d TLS 1.3 reads), and v2.0.0 promoted on RawGo + RawNode + RawPy!",
		workloadsBefore, okReads.Load())
}
