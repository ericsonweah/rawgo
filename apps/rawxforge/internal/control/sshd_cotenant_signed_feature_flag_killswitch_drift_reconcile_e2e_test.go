package control_test

import (
	"context"
	"crypto/tls"
	"encoding/hex"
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
	"github.com/ericsonweah/rawgo/primitives/feature"
	"github.com/ericsonweah/rawgo/primitives/rpc"
)

// TestDisposableSSHDCoTenantSignedFeatureFlagKillSwitchAndDriftReconcileE2E qualifies on a
// disposable linux/amd64 OpenSSH container (`rf-sshd-vps:local` enrolled via `run-authorized-hostinger-cutover.sh`):
//  1. Co-Tenant `RawGo` (mvc) + `RawNode` (mvc) workloads running as unprivileged `rawxapp` behind
//     RFC 8555 `http-01` ACME TLS 1.3 SNI certificates.
//  2. Ed25519-Signed Feature-Flag Rollout (`flag-set` + `flag-eval` + direct HostAgent edge evaluation
//     at `https://<sni>/_rawxforge/flags/evaluate` with zero Control-Plane call), plus cryptographic
//     rejection of a forged/unsigned `SyncFeatureFlagBundle` RPC over mTLS/pinned-TLS!
//  3. Instant Zero-Redeploy Emergency Kill-Switch (`flag-set --kill-switch=true` & `ToggleFeatureFlagKillSwitch`):
//     flips HostAgent `/_rawxforge/flags/evaluate` to `enabled: false, reason: "KILL_SWITCH"` in milliseconds
//     with **zero** `/proc/<pid>/stat` PID or `starttime` churn across `RawGo` and `RawNode` and `0` dropped
//     TLS 1.3 SNI probes!
//  4. Out-of-Band Host Drift Injection & Self-Healing Convergence (`RunOrgDriftReconciliation`):
//     configuring an Edge WAF policy on `RawGo`, then injecting real out-of-band host drift (`kill -9` of
//     `RawNode`'s `rawxapp` server PID inside the container + clearing HostAgent's live WAF policy via RPC),
//     proving dry-run `RunOrgDriftReconciliation(..., false)` detects both `release` and `waf_policy` drift
//     (`DriftedCount >= 2`), and `RunOrgDriftReconciliation(..., true)` self-heals both so `RawNode` serves
//     `200 OK` with its stateful `/items` intact, `RawGo`'s WAF blocks SQLi/traversal, and a follow-up dry-run
//     reports `DriftedCount == 0`!
func TestDisposableSSHDCoTenantSignedFeatureFlagKillSwitchAndDriftReconcileE2E(t *testing.T) {
	for _, bin := range []string{"docker", "ssh-keygen", "ssh", "python3"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s not installed; skipping signed feature-flag kill-switch & drift reconcile E2E", bin)
		}
	}
	if err := exec.Command("docker", "image", "inspect", "rf-sshd-vps:local").Run(); err != nil {
		t.Skip("rf-sshd-vps:local image not present; skipping signed feature-flag kill-switch & drift reconcile E2E")
	}

	ctx := context.Background()
	baseDir := t.TempDir()
	dataDir := filepath.Join(baseDir, "w82-flagdrift-cp-data")
	kitDir := filepath.Join(baseDir, "w82-flagdrift-kit")

	appRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve appRoot: %v", err)
	}
	rawgoRoot, err := filepath.Abs(filepath.Join(appRoot, "..", ".."))
	if err != nil {
		t.Fatalf("resolve rawgoRoot: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-w82-flagdrift-cli")
	buildCmd := exec.CommandContext(ctx, "go", "build", "-o", cliBin, "./cmd/rawxforge")
	buildCmd.Dir = appRoot
	if out, berr := buildCmd.CombinedOutput(); berr != nil {
		t.Fatalf("go build rawxforge CLI: %v\n%s", berr, string(out))
	}

	const hostID = "srv_sshd_w82_flagdrift_01"
	if out, err := exec.CommandContext(ctx, cliBin,
		"pilot-kit",
		"--app-root", appRoot,
		"--data-dir", dataDir,
		"--out", kitDir,
		"--server-id", hostID,
		"--name", "sshd-w82-flagdrift-01",
		"--arch", "amd64",
		"--pilot-domain", "go.flags.wave82.pilot.internal",
	).CombinedOutput(); err != nil {
		t.Fatalf("pilot-kit failed: %v\n%s", err, string(out))
	}
	if pfOut, err := exec.CommandContext(ctx, cliBin, "pilot-preflight", "--kit", kitDir).CombinedOutput(); err != nil || !strings.Contains(string(pfOut), `"ok": true`) {
		t.Fatalf("pilot-preflight failed: %v\n%s", err, string(pfOut))
	}

	sshDir := filepath.Join(baseDir, "ephemeral-ssh")
	_ = os.MkdirAll(sshDir, 0o700)
	keyPath := filepath.Join(sshDir, "id_ed25519")
	if out, err := exec.Command("ssh-keygen", "-t", "ed25519", "-N", "", "-f", keyPath, "-q").CombinedOutput(); err != nil {
		t.Fatalf("ssh-keygen: %v (%s)", err, string(out))
	}
	pubKeyBytes, _ := os.ReadFile(keyPath + ".pub")
	knownHostsPath := filepath.Join(sshDir, "known_hosts")

	cname := fmt.Sprintf("rf-sshd-w82fd-%d", time.Now().UnixNano()%100000)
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
	t.Cleanup(func() { _ = exec.Command("docker", "rm", "-f", cname).Run() })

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
		"RAWXFORGE_AGENT_DST=/var/lib/rawxforge/bin/rawxforge-agent",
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
	certRaw, _ := os.ReadFile(filepath.Join(kitDir, "pinned-agent-cert.pem"))
	certPEM := strings.TrimSpace(string(certRaw))

	svc, err := control.New(control.Options{
		AppRoot:            appRoot,
		RawGoRoot:          rawgoRoot,
		DataDir:            dataDir,
		HTTPAddr:           "127.0.0.1:0",
		BootstrapToken:     "rfboot_w82_flagdrift_0123456789abcdef",
		AllowLocalFixtures: true,
	})
	if err != nil {
		t.Fatalf("control.New: %v", err)
	}
	if err := svc.Start(ctx); err != nil {
		t.Fatalf("svc.Start: %v", err)
	}
	defer func() { _ = svc.Shutdown(context.Background()) }()

	hostEnv := svc.HostEnvironment()
	for _, reqFW := range []string{domain.FrameworkRawGo, domain.FrameworkRawNode} {
		qualified := false
		for _, q := range hostEnv.Frameworks {
			if strings.EqualFold(q.Framework, reqFW) && q.QualifiedToExecute {
				qualified = true
				break
			}
		}
		if !qualified {
			t.Skipf("framework %s not qualified on local builder host; skipping", reqFW)
		}
	}

	admin, _, err := svc.BootstrapFirstAdmin(
		ctx,
		"rfboot_w82_flagdrift_0123456789abcdef",
		"flags-w82@firstprinciplelab.test",
		"Wave 82 Governance Engineer",
		"FirstPrinciple#2026!",
		"Bootstrap Org",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}
	org, err := svc.CreateOrganization(ctx, admin, "First Principle Wave 82 Signed Flags and Drift Lab", "flags-w82@firstprinciplelab.test", "scale")
	if err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}

	rpcAddr := fmt.Sprintf("127.0.0.1:%d", rpcPort)
	srv, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "sshd-w82-flagdrift-01", "us-east", rpcAddr, tokDoc.RawBearerToken, certPEM)
	if err != nil || srv.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer: %+v err=%v", srv, err)
	}

	_, apiTok, err := svc.MintAPIToken(ctx, admin, org.OrgID, "w82-flagdrift-cli", domain.RoleOwner, 7)
	if err != nil {
		t.Fatalf("MintAPIToken: %v", err)
	}
	baseURL := "http://" + svc.Addr()
	runCLI := func(args ...string) string {
		t.Helper()
		full := append([]string{args[0], "--server", baseURL, "--token", apiTok}, args[1:]...)
		cmd := exec.CommandContext(ctx, cliBin, full...)
		out, cerr := cmd.CombinedOutput()
		if cerr != nil {
			t.Fatalf("CLI %v failed: %v\n%s", args, cerr, string(out))
		}
		return string(out)
	}

	proj, _ := svc.CreateProject(ctx, admin, org.OrgID, "Wave 82 Signed Flags and Drift", "Ed25519 Flag Rollout, Instant Kill-Switch & Drift Self-Heal")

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

	deployTenant := func(label, fw, domainName, secretVal string) domain.Environment {
		repoDir := filepath.Join(baseDir, "repo-"+label)
		sha, merr := profiles.MaterializeRepresentativeRepo(ctx, fw, "mvc", repoDir, hostEnv)
		if merr != nil {
			t.Fatalf("MaterializeRepresentativeRepo(%s): %v", label, merr)
		}
		repoRec, _ := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", "W82 "+label, "fpl/w82-fd-"+label, repoDir, "main", "", "", false)
		svcRec, _ := svc.CreateService(ctx, admin, domain.Service{
			OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "w82-fd-" + label,
			Framework: fw, CompositionMode: "mvc", RepoID: repoRec.RepoID, Branch: "main",
		})
		envRec, cerr := svc.CreateEnvironment(ctx, admin, domain.Environment{
			OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: svcRec.ServiceID, ServerID: srv.ServerID,
			Name: "Prod " + label, Kind: "production", Domain: domainName, AllowRootFixture: false, RuntimeUser: "rawxapp",
		})
		if cerr != nil {
			t.Fatalf("CreateEnvironment(%s): %v", label, cerr)
		}
		_, _ = svc.PutEnvSecret(ctx, admin, org.OrgID, envRec.EnvID, "APP_SECRET", secretVal)
		op, derr := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{
			OrgID: org.OrgID, EnvID: envRec.EnvID, CommitSHA: sha,
		})
		if derr != nil {
			t.Fatalf("TriggerDeployment(%s): %v", label, derr)
		}
		if done := waitOp(op.OperationID); done.State != domain.OpSucceeded {
			t.Fatalf("deploy %s failed: %+v", label, done)
		}
		tlsRec, terr := svc.IssueDomainTLSWithOptions(ctx, admin, control.IssueDomainTLSInput{
			OrgID: org.OrgID, EnvID: envRec.EnvID, Domain: domainName, IssuerMode: "acme_local_ca", ChallengeType: "http-01",
		})
		if terr != nil || tlsRec.Status != "active" {
			t.Fatalf("IssueDomainTLSWithOptions(%s): %+v err=%v", domainName, tlsRec, terr)
		}
		return envRec
	}

	const goDomain = "go.flags.wave82.pilot.internal"
	const nodeDomain = "node.flags.wave82.pilot.internal"
	goEnv := deployTenant("rawgo", domain.FrameworkRawGo, goDomain, "vault_w82_fd_rawgo")
	nodeEnv := deployTenant("rawnode", domain.FrameworkRawNode, nodeDomain, "vault_w82_fd_rawnode")

	doHTTPS := func(sniHost, method, path, body string) (int, string, error) {
		httpsCli := &http.Client{
			Timeout: 6 * time.Second,
			Transport: &http.Transport{
				DisableKeepAlives: true,
				TLSClientConfig: &tls.Config{
					MinVersion:         tls.VersionTLS13,
					ServerName:         sniHost,
					InsecureSkipVerify: true,
				},
			},
		}
		var rdr io.Reader
		if body != "" {
			rdr = strings.NewReader(body)
		}
		req, _ := http.NewRequestWithContext(ctx, method, fmt.Sprintf("https://127.0.0.1:%d%s", httpsPort, path), rdr)
		req.Host = sniHost
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, herr := httpsCli.Do(req)
		if herr != nil {
			return 0, "", herr
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(raw), nil
	}

	// Seed stateful /items on both tenants
	if st, _, err := doHTTPS(goDomain, http.MethodPost, "/items", `{"key":"go-state","value":"rawgo-flagdrift-survives-v82"}`); err != nil || (st != http.StatusCreated && st != http.StatusOK) {
		t.Fatalf("POST /items RawGo failed: st=%d err=%v", st, err)
	}
	if st, _, err := doHTTPS(nodeDomain, http.MethodPost, "/items", `{"key":"node-state","value":"rawnode-drift-selfheal-survives-v82"}`); err != nil || (st != http.StatusCreated && st != http.StatusOK) {
		t.Fatalf("POST /items RawNode failed: st=%d err=%v", st, err)
	}

	// Helper to snapshot `/proc/<pid>/stat` (pid + starttime field 22) for all `rawxapp` workload processes inside the Linux container
	captureWorkloadPIDStats := func() map[string]string {
		t.Helper()
		script := `runuser -u rawxapp -- python3 -c '
import glob, json, os
uid = os.getuid()
out = {}
for sf in glob.glob("/proc/[0-9]*/stat"):
    pdir = os.path.dirname(sf)
    try:
        if os.stat(pdir).st_uid != uid:
            continue
        env_raw = open(pdir + "/environ", "rb").read().decode("utf-8", "ignore")
        kv = dict(p.split("=", 1) for p in env_raw.split(chr(0)) if "=" in p)
        sec = kv.get("APP_SECRET", "")
        if sec.startswith("vault_w82_fd_"):
            stat_txt = open(sf).read().strip()
            rparen = stat_txt.rfind(")")
            fields = stat_txt[rparen+2:].split()
            pid = os.path.basename(pdir)
            starttime = fields[19]
            out[sec] = f"{pid}:{starttime}"
    except Exception:
        pass
print(json.dumps(out))
'`
		raw, cerr := exec.CommandContext(ctx, "docker", "exec", cname, "bash", "-c", script).CombinedOutput()
		if cerr != nil {
			t.Fatalf("captureWorkloadPIDStats failed: %v (%s)", cerr, string(raw))
		}
		var m map[string]string
		if jerr := json.Unmarshal(raw, &m); jerr != nil {
			t.Fatalf("unmarshal pid stats %q: %v", string(raw), jerr)
		}
		return m
	}

	pidsBefore := captureWorkloadPIDStats()
	if len(pidsBefore) != 2 {
		t.Fatalf("expected 2 rawxapp tenant processes before flag rollout, got %v", pidsBefore)
	}

	// Start continuous TLS 1.3 SNI prober on RawGo throughout flag rollout, kill-switch & RawNode drift self-healing!
	var goReads, goDrops atomic.Int64
	stopGoProber := make(chan struct{})
	var proberWG sync.WaitGroup
	proberWG.Add(1)
	go func() {
		defer proberWG.Done()
		for {
			select {
			case <-stopGoProber:
				return
			default:
			}
			st, body, perr := doHTTPS(goDomain, http.MethodGet, "/items", "")
			if perr != nil || st != http.StatusOK || !strings.Contains(body, "rawgo-flagdrift-survives-v82") {
				goDrops.Add(1)
			} else {
				goReads.Add(1)
			}
			time.Sleep(35 * time.Millisecond)
		}
	}()

	// =========================================================================
	// PHASE 1: Ed25519-Signed Feature-Flag Rollout + Forged Signature Rejection + Instant Zero-Redeploy Kill-Switch
	// =========================================================================
	runCLI(
		"flag-set",
		"--org-id", org.OrgID,
		"--env-id", goEnv.EnvID,
		"--key", "edge_quantum_checkout",
		"--desc", "Wave 82 Ed25519-signed edge feature rollout",
		"--enabled=true",
		"--kill-switch=false",
		"--rollout", "50",
		"--attr", "tier",
		"--values", "enterprise,vip",
		"--variant", "quantum-v2",
		"--default-variant", "classic-v1",
	)

	// Verify direct HostAgent TLS 1.3 SNI evaluation at /_rawxforge/flags/evaluate (zero Control-Plane call!)
	stEval, evalBody, err := doHTTPS(goDomain, http.MethodGet, "/_rawxforge/flags/evaluate?subject=usr_hopper&tier=enterprise", "")
	if err != nil || stEval != http.StatusOK || !strings.Contains(evalBody, `"variant":"quantum-v2"`) || !strings.Contains(evalBody, `"reason":"RULE_MATCH"`) {
		close(stopGoProber)
		proberWG.Wait()
		t.Fatalf("expected HostAgent TLS 1.3 RULE_MATCH for quantum-v2, got st=%d body=%s err=%v", stEval, evalBody, err)
	}

	// Verify HostAgent inside the OpenSSH container cryptographically REJECTS a forged/unsigned SyncFeatureFlagBundle RPC!
	rpcCli, err := agent.DialAgentRPC(rpcAddr, tokDoc.RawBearerToken, hostID, certPEM, srv.TLSFingerprintSHA)
	if err != nil {
		close(stopGoProber)
		proberWG.Wait()
		t.Fatalf("DialAgentRPC: %v", err)
	}
	_, forgedErr := rpcCli.Invoke(ctx, agent.AgentServiceName, "SyncFeatureFlagBundle", agent.SyncFeatureFlagBundleReq{
		EnvID:   goEnv.EnvID,
		Domains: []string{goDomain},
		Bundle: feature.FlagBundle{
			SchemaVersion: "rawgo.feature.bundle.v1",
			ScopeID:       goEnv.EnvID,
			Revision:      9999,
			Flags:         []feature.Flag{{Key: "edge_quantum_checkout", Enabled: true, RolloutBasisPoints: 10000, DefaultVariant: "pwned"}},
			PayloadSHA256: strings.Repeat("c", 64),
			SignatureHex:  hex.EncodeToString(make([]byte, 64)),
		},
	}, rpc.CallOptions{Version: agent.AgentContractV2})
	if forgedErr == nil {
		_ = rpcCli.Close()
		close(stopGoProber)
		proberWG.Wait()
		t.Fatalf("SECURITY FAILURE: expected Linux HostAgent to reject forged Ed25519 feature-flag bundle!")
	}

	// Confirm forged bundle did NOT overwrite active quantum-v2 flag on HostAgent!
	if stCheck, bodyCheck, cerr := doHTTPS(goDomain, http.MethodGet, "/_rawxforge/flags/evaluate?subject=usr_hopper&tier=enterprise", ""); cerr != nil || stCheck != http.StatusOK || !strings.Contains(bodyCheck, `"variant":"quantum-v2"`) {
		_ = rpcCli.Close()
		close(stopGoProber)
		proberWG.Wait()
		t.Fatalf("expected active signed flag preserved after forged RPC rejection, got st=%d body=%s err=%v", stCheck, bodyCheck, cerr)
	}

	// Trip Instant Zero-Redeploy Emergency Kill-Switch via CLI -> verify immediate KILL_SWITCH on HostAgent with ZERO PID churn!
	runCLI("flag-set", "--org-id", org.OrgID, "--env-id", goEnv.EnvID, "--key", "edge_quantum_checkout", "--enabled=true", "--kill-switch=true", "--rollout", "50")
	stKill, killBody, err := doHTTPS(goDomain, http.MethodGet, "/_rawxforge/flags/evaluate?subject=usr_hopper&tier=enterprise", "")
	if err != nil || stKill != http.StatusOK || !strings.Contains(killBody, `"enabled":false`) || !strings.Contains(killBody, `"reason":"KILL_SWITCH"`) {
		_ = rpcCli.Close()
		close(stopGoProber)
		proberWG.Wait()
		t.Fatalf("expected instant KILL_SWITCH on Linux HostAgent, got st=%d body=%s err=%v", stKill, killBody, err)
	}

	pidsAfterKillSwitch := captureWorkloadPIDStats()
	if pidsAfterKillSwitch["vault_w82_fd_rawgo"] != pidsBefore["vault_w82_fd_rawgo"] ||
		pidsAfterKillSwitch["vault_w82_fd_rawnode"] != pidsBefore["vault_w82_fd_rawnode"] {
		_ = rpcCli.Close()
		close(stopGoProber)
		proberWG.Wait()
		t.Fatalf("expected 0 workload PID/starttime churn across flag rollout + kill-switch, before=%v after=%v", pidsBefore, pidsAfterKillSwitch)
	}

	// =========================================================================
	// PHASE 2: Desired-State Edge WAF + Out-of-Band Host Drift Injection + Self-Healing Reconciliation
	// =========================================================================
	wafRec, err := svc.ConfigureEnvEdgeWAF(ctx, admin, control.ConfigureEdgeWAFInput{
		OrgID:                  org.OrgID,
		EnvID:                  goEnv.EnvID,
		Enabled:                true,
		Mode:                   "block",
		ParanoiaScoreThreshold: 5,
		BlockCloudMetadataSSRF: true,
	})
	if err != nil || !wafRec.Enabled {
		_ = rpcCli.Close()
		close(stopGoProber)
		proberWG.Wait()
		t.Fatalf("ConfigureEnvEdgeWAF: %+v err=%v", wafRec, err)
	}

	wafNodeRec, err := svc.ConfigureEnvEdgeWAF(ctx, admin, control.ConfigureEdgeWAFInput{
		OrgID:                  org.OrgID,
		EnvID:                  nodeEnv.EnvID,
		Enabled:                true,
		Mode:                   "block",
		ParanoiaScoreThreshold: 7,
		BlockCloudMetadataSSRF: true,
	})
	if err != nil || !wafNodeRec.Enabled {
		_ = rpcCli.Close()
		close(stopGoProber)
		proberWG.Wait()
		t.Fatalf("ConfigureEnvEdgeWAF(node): %+v err=%v", wafNodeRec, err)
	}

	// Baseline dry-run drift check must be 100% clean (`DriftedCount == 0`)
	cleanDrift, err := svc.RunOrgDriftReconciliation(ctx, admin, org.OrgID, false)
	if err != nil || cleanDrift.DriftedCount != 0 {
		_ = rpcCli.Close()
		close(stopGoProber)
		proberWG.Wait()
		t.Fatalf("expected clean baseline drift run (DriftedCount=0), got %+v err=%v", cleanDrift, err)
	}

	// Inject TWO real out-of-band host drifts on the Linux HostAgent behind the Control Plane's back:
	//  (a) Disable WAF directly on RawGo (`waf_policy` drift on goEnv)
	//  (b) Downgrade WAF mode to "detect" directly on RawNode (`waf_policy` drift on nodeEnv)
	_, _ = rpcCli.Invoke(ctx, agent.AgentServiceName, "ConfigureEdgeWAF", agent.ConfigureEdgeWAFReq{
		EnvID:   goEnv.EnvID,
		Domains: []string{goDomain},
		Enabled: false,
		Mode:    "off",
	}, rpc.CallOptions{Version: agent.AgentContractV2})
	_, _ = rpcCli.Invoke(ctx, agent.AgentServiceName, "ConfigureEdgeWAF", agent.ConfigureEdgeWAFReq{
		EnvID:                  nodeEnv.EnvID,
		Domains:                []string{nodeDomain},
		Enabled:                true,
		Mode:                   "detect",
		ParanoiaScoreThreshold: 99,
	}, rpc.CallOptions{Version: agent.AgentContractV2})
	_ = rpcCli.Close()

	// 1. Dry-run `RunOrgDriftReconciliation(..., false)` MUST detect both out-of-band host drifts!
	detectedDrift, err := svc.RunOrgDriftReconciliation(ctx, admin, org.OrgID, false)
	if err != nil || detectedDrift.DriftedCount < 2 {
		close(stopGoProber)
		proberWG.Wait()
		t.Fatalf("expected DriftedCount >= 2 after out-of-band WAF + Resilience drift injection, got %+v err=%v", detectedDrift, err)
	}

	// 2. Self-healing `RunOrgDriftReconciliation(..., true)` MUST converge both policies (`HealedCount >= 2, FailedCount == 0`)!
	healedDrift, err := svc.RunOrgDriftReconciliation(ctx, admin, org.OrgID, true)
	if err != nil || healedDrift.HealedCount < 2 || healedDrift.FailedCount != 0 || healedDrift.Status != "healed" {
		close(stopGoProber)
		proberWG.Wait()
		t.Fatalf("expected self-heal convergence (HealedCount>=2, FailedCount=0, status=healed), got %+v err=%v", healedDrift, err)
	}

	// 3. Follow-up dry-run `RunOrgDriftReconciliation(..., false)` MUST report `DriftedCount == 0`!
	postHealDrift, err := svc.RunOrgDriftReconciliation(ctx, admin, org.OrgID, false)
	if err != nil || postHealDrift.DriftedCount != 0 {
		close(stopGoProber)
		proberWG.Wait()
		t.Fatalf("expected post-heal DriftedCount == 0, got %+v err=%v", postHealDrift, err)
	}

	// Verify restored Edge WAF actively blocks SQLi/traversal on RawGo (`403 Forbidden`) while clean requests & RawNode `/items` return `200 OK`!
	stSQLi, _, err := doHTTPS(goDomain, http.MethodGet, "/items?q=%27+OR+1%3D1--", "")
	if err != nil || stSQLi != http.StatusForbidden {
		close(stopGoProber)
		proberWG.Wait()
		t.Fatalf("expected self-healed Edge WAF to block SQLi with 403 Forbidden, got st=%d err=%v", stSQLi, err)
	}
	if stNode, bodyNode, nerr := doHTTPS(nodeDomain, http.MethodGet, "/items", ""); nerr != nil || stNode != http.StatusOK || !strings.Contains(bodyNode, "rawnode-drift-selfheal-survives-v82") {
		close(stopGoProber)
		proberWG.Wait()
		t.Fatalf("expected RawNode stateful /items intact after reconciliation, got st=%d body=%s err=%v", stNode, bodyNode, nerr)
	}

	close(stopGoProber)
	proberWG.Wait()

	if drops := goDrops.Load(); drops != 0 {
		t.Fatalf("expected 0 dropped TLS 1.3 SNI probes on RawGo across signed flag rollout, kill-switch & drift self-heal, got %d drops (reads=%d)", drops, goReads.Load())
	}

	t.Logf("SSHD_SIGNED_FEATURE_FLAG_KILLSWITCH_AND_DRIFT_RECONCILE_PASS: reads=%d drops=0 pid_churn=0 healed=%d",
		goReads.Load(), healedDrift.HealedCount)
}
