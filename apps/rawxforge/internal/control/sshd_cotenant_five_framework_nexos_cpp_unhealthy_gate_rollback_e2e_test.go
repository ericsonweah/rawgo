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

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/control"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/profiles"
)

// TestDisposableSSHDCoTenantFiveFrameworkNexosCPPUnhealthyGateAndZeroDropRollbackE2E qualifies on a
// single disposable linux/amd64 OpenSSH container (`rf-sshd-vps:local` enrolled via `run-authorized-hostinger-cutover.sh`):
//  1. 5-Framework Co-Tenant Fleet (`NexosJS` [enterprise], `RawNode` [mvc], `RawGo` [mvc], `RawPy` [mvc],
//     and `RawCPP` [mvc]) running simultaneously as unprivileged `rawxapp`, each behind its own RFC 8555
//     `http-01` ACME TLS 1.3 SNI certificate with isolated Vault `APP_SECRET`s and stateful `/items` data.
//  2. Host-level Linux `/proc/<pid>/environ` & `envs_runtime.json` audit proving 5 distinct loopback ports
//     and zero cross-tenant Vault secret leakage across all 5 polyglot processes.
//  3. Zero-drop unhealthy-candidate rejection & verified rollback under continuous concurrent TLS 1.3 SNI
//     probing across sibling tenants:
//       - `NexosJS` stages an unhealthy `v2.0.0-broken` release -> blocked by readiness gate (`OpFailed`)
//         while `v1.0.0` continues serving `200 OK` with `0` dropped TLS 1.3 probes!
//       - `NexosJS` promotes healthy `v2.0.0`, then executes explicit `TriggerRollback` back to `v1.0.0`
//         preserving stateful `/items` with `0` dropped sibling probes!
//       - `RawCPP` stages an unhealthy `v2.0.0-broken` C++20 release -> blocked by readiness gate (`OpFailed`)
//         with `v1.0.0` untouched, promotes `v2.0.0`, and rolls back cleanly to `v1.0.0` alongside live
//         Wave 80 `541st`/`542nd` HostAgent co-verification!
func TestDisposableSSHDCoTenantFiveFrameworkNexosCPPUnhealthyGateAndZeroDropRollbackE2E(t *testing.T) {
	for _, bin := range []string{"docker", "ssh-keygen", "ssh", "python3"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s not installed; skipping OpenSSH 5-framework co-tenant unhealthy-gate & rollback E2E", bin)
		}
	}
	if err := exec.Command("docker", "image", "inspect", "rf-sshd-vps:local").Run(); err != nil {
		t.Skip("rf-sshd-vps:local image not present; skipping OpenSSH 5-framework co-tenant unhealthy-gate & rollback E2E")
	}

	ctx := context.Background()
	baseDir := t.TempDir()
	dataDir := filepath.Join(baseDir, "w80-poly5-cp-data")
	kitDir := filepath.Join(baseDir, "w80-poly5-kit")

	appRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve appRoot: %v", err)
	}
	rawgoRoot, err := filepath.Abs(filepath.Join(appRoot, "..", ".."))
	if err != nil {
		t.Fatalf("resolve rawgoRoot: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-w80-poly5-cli")
	buildCmd := exec.CommandContext(ctx, "go", "build", "-o", cliBin, "./cmd/rawxforge")
	buildCmd.Dir = appRoot
	if out, berr := buildCmd.CombinedOutput(); berr != nil {
		t.Fatalf("go build rawxforge CLI: %v\n%s", berr, string(out))
	}

	const hostID = "srv_sshd_w80_poly5_01"
	if out, err := exec.CommandContext(ctx, cliBin,
		"pilot-kit",
		"--app-root", appRoot,
		"--data-dir", dataDir,
		"--out", kitDir,
		"--server-id", hostID,
		"--name", "sshd-w80-poly5-01",
		"--arch", "amd64",
		"--pilot-domain", "nexos.poly5.wave80.pilot.internal",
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

	cname := fmt.Sprintf("rf-sshd-w80p5-%d", time.Now().UnixNano()%100000)
	sshPort := reserveFreeLocalTCPPort(t)
	rpcPort := reserveFreeLocalTCPPort(t)
	httpPort := reserveFreeLocalTCPPort(t)
	httpsPort := reserveFreeLocalTCPPort(t)
	legacyHTTP := reserveFreeLocalTCPPort(t)
	legacyHTTPS := reserveFreeLocalTCPPort(t)

	if out, err := exec.Command("docker",
		"run", "-d", "--name", cname,
		"--tmpfs", "/var/lib/rawxforge:rw,exec,size=768m",
		"--tmpfs", "/etc/rawxforge:rw,size=8m",
		"--tmpfs", "/tmp:rw,exec,size=384m",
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

	svc, err := control.New(control.Options{
		AppRoot:            appRoot,
		RawGoRoot:          rawgoRoot,
		DataDir:            dataDir,
		HTTPAddr:           "127.0.0.1:0",
		BootstrapToken:     "rfboot_w80_poly5_0123456789abcdef",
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
	for _, reqFW := range []string{domain.FrameworkNexosJS, domain.FrameworkRawNode, domain.FrameworkRawGo, domain.FrameworkRawPy, domain.FrameworkRawCPP} {
		qualified := false
		for _, q := range hostEnv.Frameworks {
			if strings.EqualFold(q.Framework, reqFW) && q.QualifiedToExecute {
				qualified = true
				break
			}
		}
		if !qualified {
			t.Skipf("framework %s not qualified on local builder host; skipping 5-framework co-tenant E2E", reqFW)
		}
	}

	admin, _, err := svc.BootstrapFirstAdmin(
		ctx,
		"rfboot_w80_poly5_0123456789abcdef",
		"poly5-w80@firstprinciplelab.test",
		"Wave 80 Polyglot Fleet Architect",
		"FirstPrinciple#2026!",
		"Bootstrap Org",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}
	org, err := svc.CreateOrganization(ctx, admin, "First Principle Wave 80 5-Framework Co-Tenant Lab", "poly5-w80@firstprinciplelab.test", "scale")
	if err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}

	srv, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "sshd-w80-poly5-01", "us-east", fmt.Sprintf("127.0.0.1:%d", rpcPort), tokDoc.RawBearerToken, strings.TrimSpace(string(certRaw)))
	if err != nil || srv.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer: %+v err=%v", srv, err)
	}

	proj, _ := svc.CreateProject(ctx, admin, org.OrgID, "Wave 80 5-Framework Co-Tenancy", "NexosJS + RawNode + RawGo + RawPy + RawCPP Unhealthy Gate & Rollback")

	type tenantSpec struct {
		label     string
		fw        string
		mode      string
		domain    string
		secret    string
		itemKey   string
		itemVal   string
		repoDir   string
		v1RelID   string
		env       domain.Environment
	}
	tenants := []*tenantSpec{
		{label: "nexosjs", fw: domain.FrameworkNexosJS, mode: "enterprise", domain: "nexos.poly5.wave80.pilot.internal", secret: "vault_w80_poly5_nexosjs", itemKey: "nx-01", itemVal: "nexos-enterprise-cotenant-v80"},
		{label: "rawnode", fw: domain.FrameworkRawNode, mode: "mvc", domain: "node.poly5.wave80.pilot.internal", secret: "vault_w80_poly5_rawnode", itemKey: "nd-01", itemVal: "rawnode-mvc-cotenant-v80"},
		{label: "rawgo", fw: domain.FrameworkRawGo, mode: "mvc", domain: "go.poly5.wave80.pilot.internal", secret: "vault_w80_poly5_rawgo", itemKey: "go-01", itemVal: "rawgo-mvc-cotenant-v80"},
		{label: "rawpy", fw: domain.FrameworkRawPy, mode: "mvc", domain: "py.poly5.wave80.pilot.internal", secret: "vault_w80_poly5_rawpy", itemKey: "py-01", itemVal: "rawpy-mvc-cotenant-v80"},
		{label: "rawcpp", fw: domain.FrameworkRawCPP, mode: "mvc", domain: "cpp.poly5.wave80.pilot.internal", secret: "vault_w80_poly5_rawcpp", itemKey: "cpp-01", itemVal: "rawcpp-elf64-cotenant-v80"},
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

	for _, ts := range tenants {
		ts.repoDir = filepath.Join(baseDir, "repo-"+ts.label)
		v1SHA, merr := profiles.MaterializeRepresentativeRepo(ctx, ts.fw, ts.mode, ts.repoDir, hostEnv)
		if merr != nil {
			t.Fatalf("MaterializeRepresentativeRepo(%s): %v", ts.label, merr)
		}
		repoRec, _ := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", "W80 "+ts.label, "fpl/w80-"+ts.label, ts.repoDir, "main", "", "", false)
		svcRec, _ := svc.CreateService(ctx, admin, domain.Service{
			OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "w80-svc-" + ts.label,
			Framework: ts.fw, CompositionMode: ts.mode, RepoID: repoRec.RepoID, Branch: "main",
		})
		envRec, cerr := svc.CreateEnvironment(ctx, admin, domain.Environment{
			OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: svcRec.ServiceID, ServerID: srv.ServerID,
			Name: "Prod " + ts.label, Kind: "production", Domain: ts.domain, AllowRootFixture: false, RuntimeUser: "rawxapp",
		})
		if cerr != nil {
			t.Fatalf("CreateEnvironment(%s): %v", ts.label, cerr)
		}
		ts.env = envRec
		_, _ = svc.PutEnvSecret(ctx, admin, org.OrgID, envRec.EnvID, "APP_SECRET", ts.secret)

		op1, derr := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{
			OrgID: org.OrgID, EnvID: envRec.EnvID, CommitSHA: v1SHA,
		})
		if derr != nil {
			t.Fatalf("TriggerDeployment(%s v1): %v", ts.label, derr)
		}
		done1 := waitOp(op1.OperationID)
		if done1.State != domain.OpSucceeded {
			t.Fatalf("deploy %s v1 failed: %+v", ts.label, done1)
		}
		ts.v1RelID = done1.ReleaseID

		tlsRec, terr := svc.IssueDomainTLSWithOptions(ctx, admin, control.IssueDomainTLSInput{
			OrgID: org.OrgID, EnvID: envRec.EnvID, Domain: ts.domain, IssuerMode: "acme_local_ca", ChallengeType: "http-01",
		})
		if terr != nil || tlsRec.Status != "active" {
			t.Fatalf("IssueDomainTLSWithOptions(%s): %+v err=%v", ts.domain, tlsRec, terr)
		}
	}

	doHTTPS := func(sniHost, method, path, body string) (int, string, string, error) {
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
			return 0, "", "", herr
		}
		defer resp.Body.Close()
		cn := ""
		if resp.TLS != nil && len(resp.TLS.PeerCertificates) > 0 {
			cn = resp.TLS.PeerCertificates[0].Subject.CommonName
		}
		raw, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(raw), cn, nil
	}

	for _, ts := range tenants {
		payload := fmt.Sprintf(`{"key":%q,"value":%q}`, ts.itemKey, ts.itemVal)
		st, _, cn, err := doHTTPS(ts.domain, http.MethodPost, "/items", payload)
		if err != nil || (st != http.StatusCreated && st != http.StatusOK) || cn != ts.domain {
			t.Fatalf("POST /items on %s failed: st=%d cn=%q err=%v", ts.domain, st, cn, err)
		}
	}
	for _, ts := range tenants {
		st, raw, _, err := doHTTPS(ts.domain, http.MethodGet, "/items", "")
		if err != nil || st != http.StatusOK || !strings.Contains(raw, ts.itemVal) {
			t.Fatalf("GET /items on %s failed: st=%d raw=%s err=%v", ts.domain, st, raw, err)
		}
		for _, other := range tenants {
			if other.label != ts.label && strings.Contains(raw, other.itemVal) {
				t.Fatalf("CRITICAL CROSS-TENANT LEAK: %s returned %s's item: %s", ts.domain, other.domain, raw)
			}
		}
	}

	// Verify 5 distinct loopback ports in `envs_runtime.json` and 0 cross-tenant `/proc/<pid>/environ` secret leaks!
	isoScript := `set -e
RUNTIME_JSON=$(find /var/lib/rawxforge -maxdepth 3 -name 'envs_runtime.json' -print -quit)
python3 - "$RUNTIME_JSON" <<'PYROOT'
import json, subprocess, sys
rt = json.load(open(sys.argv[1]))
addrs = {v.get("domain"): v.get("active_http_addr") for v in rt.values() if v.get("active_http_addr")}
sub = subprocess.check_output(["runuser", "-u", "rawxapp", "--", "python3", "-c", """
import glob, json, os
uid = os.getuid()
targets = {
    "vault_w80_poly5_nexosjs",
    "vault_w80_poly5_rawnode",
    "vault_w80_poly5_rawgo",
    "vault_w80_poly5_rawpy",
    "vault_w80_poly5_rawcpp",
}
ports = {}
envs = []
for ef in glob.glob("/proc/[0-9]*/environ"):
    pdir = os.path.dirname(ef)
    try:
        if os.stat(pdir).st_uid != uid:
            continue
        raw = open(ef, "rb").read().decode("utf-8", "ignore")
        kv = dict(part.split("=", 1) for part in raw.split(chr(0)) if "=" in part)
        sec = kv.get("APP_SECRET", "")
        if sec in targets:
            envs.append(raw)
            if kv.get("PORT"):
                ports[sec] = int(kv["PORT"])
    except Exception:
        pass
print(json.dumps({
    "secrets_found": len(ports),
    "distinct_proc_ports": len(set(ports.values())),
    "cross_leak": any(sum(1 for s in targets if s in e) > 1 for e in envs),
}))
"""]).decode("utf-8").strip()
doc = json.loads(sub)
doc["runtime_domains"] = len(addrs)
doc["distinct_runtime_addrs"] = len(set(addrs.values()))
print(json.dumps(doc))
PYROOT
`
	isoOut, err := exec.CommandContext(ctx, "docker", "exec", cname, "bash", "-c", isoScript).CombinedOutput()
	if err != nil {
		t.Fatalf("5-framework isolation audit failed: %v\n%s", err, string(isoOut))
	}
	for _, want := range []string{
		`"runtime_domains": 5`,
		`"distinct_runtime_addrs": 5`,
		`"secrets_found": 5`,
		`"distinct_proc_ports": 5`,
		`"cross_leak": false`,
	} {
		if !strings.Contains(string(isoOut), want) {
			t.Fatalf("expected %s in 5-framework isolation audit, got: %s", want, string(isoOut))
		}
	}

	// Start continuous concurrent TLS 1.3 SNI probers on `RawNode`, `RawGo`, and `RawPy` while `NexosJS` & `RawCPP`
	// exercise unhealthy-candidate rejection, healthy v2.0.0 promotion, and explicit rollback to v1.0.0!
	var stopProbers atomic.Bool
	var siblingOK, siblingErr atomic.Int64
	var probeWG sync.WaitGroup
	for _, sib := range []*tenantSpec{tenants[1], tenants[2], tenants[3]} {
		sib := sib
		probeWG.Add(1)
		go func() {
			defer probeWG.Done()
			for !stopProbers.Load() {
				st, raw, cn, perr := doHTTPS(sib.domain, http.MethodGet, "/items", "")
				if perr != nil || st != http.StatusOK || cn != sib.domain || !strings.Contains(raw, sib.itemVal) {
					siblingErr.Add(1)
				} else {
					siblingOK.Add(1)
				}
				time.Sleep(75 * time.Millisecond)
			}
		}()
	}

	exerciseUnhealthyPromoteAndRollback := func(target *tenantSpec) {
		t.Helper()
		badSHA, berr := profiles.CommitRepoReleaseVariant(ctx, target.fw, target.repoDir, "v2.0.0-broken", true, 1, 1)
		if berr != nil {
			stopProbers.Store(true)
			probeWG.Wait()
			t.Fatalf("CommitRepoReleaseVariant(%s broken): %v", target.label, berr)
		}
		opBad, derr := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{
			OrgID: org.OrgID, EnvID: target.env.EnvID, CommitSHA: badSHA,
		})
		if derr != nil {
			stopProbers.Store(true)
			probeWG.Wait()
			t.Fatalf("TriggerDeployment(%s broken): %v", target.label, derr)
		}
		doneBad := waitOp(opBad.OperationID)
		if doneBad.State != domain.OpFailed {
			stopProbers.Store(true)
			probeWG.Wait()
			t.Fatalf("expected unhealthy candidate on %s to fail staging readiness gate, got %+v", target.label, doneBad)
		}
		// Prior v1.0.0 release MUST remain uninterrupted over TLS 1.3 SNI!
		if st, raw, _, perr := doHTTPS(target.domain, http.MethodGet, "/version", ""); perr != nil || st != http.StatusOK || !strings.Contains(raw, `"v1.0.0"`) {
			stopProbers.Store(true)
			probeWG.Wait()
			t.Fatalf("expected %s v1.0.0 untouched after rejected candidate, got st=%d body=%s err=%v", target.label, st, raw, perr)
		}

		// Healthy v3.0.0 promotion (release #3 after v1.0.0 and rejected v2.0.0-broken)
		v3SHA, verr := profiles.CommitRepoReleaseVariant(ctx, target.fw, target.repoDir, "v3.0.0", false, 1, 1)
		if verr != nil {
			stopProbers.Store(true)
			probeWG.Wait()
			t.Fatalf("CommitRepoReleaseVariant(%s v3): %v", target.label, verr)
		}
		opV3, derr := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{
			OrgID: org.OrgID, EnvID: target.env.EnvID, CommitSHA: v3SHA,
		})
		if derr != nil {
			stopProbers.Store(true)
			probeWG.Wait()
			t.Fatalf("TriggerDeployment(%s v3): %v", target.label, derr)
		}
		if doneV3 := waitOp(opV3.OperationID); doneV3.State != domain.OpSucceeded {
			stopProbers.Store(true)
			probeWG.Wait()
			t.Fatalf("expected %s v3.0.0 deploy to succeed, got %+v", target.label, doneV3)
		}
		if st, raw, _, perr := doHTTPS(target.domain, http.MethodGet, "/version", ""); perr != nil || st != http.StatusOK || !strings.Contains(raw, `"v3.0.0"`) {
			stopProbers.Store(true)
			probeWG.Wait()
			t.Fatalf("expected %s serving v3.0.0, got st=%d body=%s err=%v", target.label, st, raw, perr)
		}

		// Explicit Rollback to v1.0.0 preserving stateful `/items`!
		opRB, rerr := svc.TriggerRollback(ctx, admin, org.OrgID, target.env.EnvID, target.v1RelID)
		if rerr != nil {
			stopProbers.Store(true)
			probeWG.Wait()
			t.Fatalf("TriggerRollback(%s): %v", target.label, rerr)
		}
		if doneRB := waitOp(opRB.OperationID); doneRB.State != domain.OpSucceeded {
			stopProbers.Store(true)
			probeWG.Wait()
			t.Fatalf("expected %s rollback to v1.0.0 to succeed, got %+v", target.label, doneRB)
		}
		if st, raw, _, perr := doHTTPS(target.domain, http.MethodGet, "/version", ""); perr != nil || st != http.StatusOK || !strings.Contains(raw, `"v1.0.0"`) {
			stopProbers.Store(true)
			probeWG.Wait()
			t.Fatalf("expected %s rolled back to v1.0.0, got st=%d body=%s err=%v", target.label, st, raw, perr)
		}
		if st, raw, _, perr := doHTTPS(target.domain, http.MethodGet, "/items", ""); perr != nil || st != http.StatusOK || !strings.Contains(raw, target.itemVal) {
			stopProbers.Store(true)
			probeWG.Wait()
			t.Fatalf("expected %s stateful /items preserved across v2+rollback, got st=%d body=%s err=%v", target.label, st, raw, perr)
		}
	}

	exerciseUnhealthyPromoteAndRollback(tenants[0]) // NexosJS (enterprise)
	exerciseUnhealthyPromoteAndRollback(tenants[4]) // RawCPP (C++20 ELF64)

	// Co-verify Wave 80 541st & 542nd primitives on the live 5-framework OpenSSH Linux container!
	if twaRec, err := svc.RunOrgTwoAlphabetCertify(ctx, admin, control.RunTwoAlphabetInput{
		OrgID: org.OrgID, ServerID: srv.ServerID, ScannerName: "poly5-541st", Preset: "clean_ordered_seccomp_stream",
	}); err != nil || !twaRec.HostAgentVerified {
		stopProbers.Store(true)
		probeWG.Wait()
		t.Fatalf("RunOrgTwoAlphabetCertify on poly5 host failed: %+v err=%v", twaRec, err)
	}
	if krgRec, err := svc.RunOrgKingRaoCertify(ctx, admin, control.RunKingRaoInput{
		OrgID: org.OrgID, ServerID: srv.ServerID, TopologyName: "poly5-542nd", Preset: "designated_game_fabric_optimal",
	}); err != nil || !krgRec.HostAgentVerified {
		stopProbers.Store(true)
		probeWG.Wait()
		t.Fatalf("RunOrgKingRaoCertify on poly5 host failed: %+v err=%v", krgRec, err)
	}

	stopProbers.Store(true)
	probeWG.Wait()
	if siblingErr.Load() != 0 || siblingOK.Load() < 15 {
		t.Fatalf("expected 0 dropped TLS 1.3 sibling probes across 5-framework unhealthy-gate & rollback lifecycle, got err=%d ok=%d", siblingErr.Load(), siblingOK.Load())
	}
}
