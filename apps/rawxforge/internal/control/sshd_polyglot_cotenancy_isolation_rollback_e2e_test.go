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

// TestDisposableSSHDPolyglotMultiFrameworkCoTenancyIsolationAndIndependentRollbackE2E verifies on
// a single disposable linux/amd64 OpenSSH target (`rf-sshd-vps:local` enrolled via `pilot-kit` +
// `run-authorized-hostinger-cutover.sh`):
//  1. Concurrent deployment of `RawGo`, `RawNode`, and `RawPy` onto the SAME Linux host strictly
//     as non-root `rawxapp`, each behind its own RFC 8555 `http-01` ACME TLS 1.3 SNI certificate
//     (`go.cotenant.pilot.internal`, `node.cotenant.pilot.internal`, `py.cotenant.pilot.internal`).
//  2. Strict tenant isolation: distinct loopback ports, distinct stateful `/items` persistence,
//     non-root `rawxapp` process execution, and zero cross-tenant Vault `APP_SECRET` leakage in
//     `/proc/<pid>/environ`.
//  3. Zero-drop sibling continuity: while continuous TLS 1.3 SNI probers hammer `RawGo` and `RawPy`,
//     `RawNode` undergoes an unhealthy `v2.0.0-broken` deploy (blocked by staging readiness while
//     `v1.0.0` remains live), a healthy `v2.0.0` upgrade, and an explicit `TriggerRollback` back to
//     `v1.0.0` — proving `0` dropped TLS 1.3 requests on `RawGo` and `RawPy` throughout!
func TestDisposableSSHDPolyglotMultiFrameworkCoTenancyIsolationAndIndependentRollbackE2E(t *testing.T) {
	for _, bin := range []string{"docker", "ssh-keygen", "ssh"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s not installed; skipping OpenSSH polyglot co-tenancy & rollback E2E", bin)
		}
	}
	if err := exec.Command("docker", "image", "inspect", "rf-sshd-vps:local").Run(); err != nil {
		t.Skip("rf-sshd-vps:local image not present; skipping OpenSSH polyglot co-tenancy & rollback E2E")
	}

	ctx := context.Background()
	baseDir := t.TempDir()
	dataDir := filepath.Join(baseDir, "cotenant-control-data")
	kitDir := filepath.Join(baseDir, "cotenant-kit")

	appRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve appRoot: %v", err)
	}
	rawgoRoot, err := filepath.Abs(filepath.Join(appRoot, "..", ".."))
	if err != nil {
		t.Fatalf("resolve rawgoRoot: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-cotenant-cli")
	buildCmd := exec.CommandContext(ctx, "go", "build", "-o", cliBin, "./cmd/rawxforge")
	buildCmd.Dir = appRoot
	if out, berr := buildCmd.CombinedOutput(); berr != nil {
		t.Fatalf("go build rawxforge CLI: %v\n%s", berr, string(out))
	}

	const hostID = "srv_sshd_polyglot_cotenant_01"
	const domGo = "go.cotenant.pilot.internal"
	const domNode = "node.cotenant.pilot.internal"
	const domPy = "py.cotenant.pilot.internal"

	if out, err := exec.CommandContext(ctx, cliBin,
		"pilot-kit",
		"--app-root", appRoot,
		"--data-dir", dataDir,
		"--out", kitDir,
		"--server-id", hostID,
		"--name", "sshd-polyglot-cotenant-01",
		"--arch", "amd64",
		"--pilot-domain", domGo,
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

	cname := fmt.Sprintf("rf-sshd-coten-%d", time.Now().UnixNano()%100000)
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
		"--tmpfs", "/home:rw,exec,size=256m",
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
		BootstrapToken:     "rfboot_cotenant_polyglot_0123456789abcdef",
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
		"rfboot_cotenant_polyglot_0123456789abcdef",
		"cotenant-ops@firstprinciplelab.test",
		"Polyglot Co-Tenant Architect",
		"FirstPrinciple#2026!",
		"Bootstrap Org",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}
	org, err := svc.CreateOrganization(ctx, admin, "First Principle Polyglot Co-Tenancy", "cotenant-ops@firstprinciplelab.test", "scale")
	if err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}

	srv, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "sshd-polyglot-cotenant-01", "us-east", fmt.Sprintf("127.0.0.1:%d", rpcPort), tokDoc.RawBearerToken, strings.TrimSpace(string(certRaw)))
	if err != nil || srv.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer: %+v err=%v", srv, err)
	}

	hostEnv := svc.HostEnvironment()
	for _, fw := range []string{domain.FrameworkRawGo, domain.FrameworkRawNode, domain.FrameworkRawPy} {
		qualified := false
		for _, q := range hostEnv.Frameworks {
			if strings.EqualFold(q.Framework, fw) && q.QualifiedToExecute {
				qualified = true
				break
			}
		}
		if !qualified {
			t.Skipf("framework %s not qualified on builder host; skipping", fw)
		}
	}

	proj, _ := svc.CreateProject(ctx, admin, org.OrgID, "Polyglot Co-Tenancy Suite", "RawGo + RawNode + RawPy Co-Tenant Isolation & Independent Rollback")

	type tenantSpec struct {
		label   string
		fw      string
		domain  string
		secret  string
		itemKey string
		itemVal string
		repoDir string
		env     domain.Environment
		v1RelID string
	}
	tenants := []*tenantSpec{
		{label: "rawgo", fw: domain.FrameworkRawGo, domain: domGo, secret: "vault_only_secret_alpha_rawgo_74", itemKey: "go-item-01", itemVal: "go-isolated-ledger"},
		{label: "rawnode", fw: domain.FrameworkRawNode, domain: domNode, secret: "vault_only_secret_beta_rawnode_74", itemKey: "node-item-02", itemVal: "node-isolated-ledger"},
		{label: "rawpy", fw: domain.FrameworkRawPy, domain: domPy, secret: "vault_only_secret_gamma_rawpy_74", itemKey: "py-item-03", itemVal: "py-isolated-ledger"},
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
		sha, merr := profiles.MaterializeRepresentativeRepo(ctx, ts.fw, "mvc", ts.repoDir, hostEnv)
		if merr != nil {
			t.Fatalf("MaterializeRepresentativeRepo(%s): %v", ts.label, merr)
		}
		repoRec, cerr := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", "CoTenant "+ts.label, "fpl/cotenant-"+ts.label, ts.repoDir, "main", "", "", false)
		if cerr != nil {
			t.Fatalf("ConnectRepository(%s): %v", ts.label, cerr)
		}
		svcRec, serr := svc.CreateService(ctx, admin, domain.Service{
			OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "cotenant-" + ts.label,
			Framework: ts.fw, CompositionMode: "mvc", RepoID: repoRec.RepoID, Branch: "main",
		})
		if serr != nil {
			t.Fatalf("CreateService(%s): %v", ts.label, serr)
		}
		envRec, eerr := svc.CreateEnvironment(ctx, admin, domain.Environment{
			OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: svcRec.ServiceID, ServerID: srv.ServerID,
			Name: "CoTenant " + ts.label, Kind: "production", Domain: ts.domain,
			AllowRootFixture: false, RuntimeUser: "rawxapp",
		})
		if eerr != nil {
			t.Fatalf("CreateEnvironment(%s): %v", ts.label, eerr)
		}
		if _, err := svc.PutEnvSecret(ctx, admin, org.OrgID, envRec.EnvID, "APP_SECRET", ts.secret); err != nil {
			t.Fatalf("PutEnvSecret(%s): %v", ts.label, err)
		}

		op, derr := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{
			OrgID: org.OrgID, EnvID: envRec.EnvID, CommitSHA: sha,
		})
		if derr != nil {
			t.Fatalf("TriggerDeployment(%s): %v", ts.label, derr)
		}
		done := waitOp(op.OperationID)
		if done.State != domain.OpSucceeded {
			t.Fatalf("v1 deploy(%s) failed: %+v", ts.label, done)
		}
		ts.env = envRec
		ts.v1RelID = done.ReleaseID

		tlsRec, terr := svc.IssueDomainTLSWithOptions(ctx, admin, control.IssueDomainTLSInput{
			OrgID: org.OrgID, EnvID: envRec.EnvID, Domain: ts.domain, IssuerMode: "acme_local_ca", ChallengeType: "http-01",
		})
		if terr != nil || tlsRec.Status != "active" {
			t.Fatalf("IssueDomainTLSWithOptions(%s): %+v err=%v", ts.domain, tlsRec, terr)
		}
	}

	doHTTPS := func(sniDomain, method, path, body string) (int, string, string, error) {
		httpsCli := &http.Client{
			Timeout: 6 * time.Second,
			Transport: &http.Transport{
				DisableKeepAlives: true,
				TLSClientConfig: &tls.Config{
					MinVersion:         tls.VersionTLS13,
					ServerName:         sniDomain,
					InsecureSkipVerify: true,
				},
			},
		}
		var rdr io.Reader
		if body != "" {
			rdr = strings.NewReader(body)
		}
		req, _ := http.NewRequestWithContext(ctx, method, fmt.Sprintf("https://127.0.0.1:%d%s", httpsPort, path), rdr)
		req.Host = sniDomain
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

	// 1. Seed isolated stateful data per tenant & verify TLS 1.3 SNI CN + zero cross-tenant leakage
	for _, ts := range tenants {
		payload := fmt.Sprintf(`{"key":%q,"value":%q}`, ts.itemKey, ts.itemVal)
		st, _, cn, err := doHTTPS(ts.domain, http.MethodPost, "/items", payload)
		if err != nil || (st != http.StatusCreated && st != http.StatusOK) {
			t.Fatalf("POST /items on %s failed: st=%d err=%v", ts.domain, st, err)
		}
		if cn != ts.domain {
			t.Fatalf("TLS 1.3 SNI certificate CN mismatch for %s: got %q", ts.domain, cn)
		}
	}

	for _, ts := range tenants {
		st, raw, _, err := doHTTPS(ts.domain, http.MethodGet, "/items", "")
		if err != nil || st != http.StatusOK || !strings.Contains(raw, ts.itemVal) {
			t.Fatalf("GET /items on %s missing own item: st=%d raw=%s err=%v", ts.domain, st, raw, err)
		}
		for _, other := range tenants {
			if other.label != ts.label && strings.Contains(raw, other.itemVal) {
				t.Fatalf("CRITICAL CROSS-TENANT DATA LEAK: %s returned %s's item: %s", ts.domain, other.domain, raw)
			}
		}
	}

	// Verify inside Linux container:
	//  1. `/var/lib/rawxforge/envs_runtime.json` maps all 3 domains onto 3 distinct loopback `active_http_addr` ports.
	//  2. Running as `rawxapp`, inspect `/proc/[0-9]*/environ` of all `rawxapp` processes to verify all 3 `APP_SECRET`s
	//     are present exclusively in `rawxapp` (non-root) processes on 3 distinct `PORT`s with ZERO cross-tenant secret overlap!
	isoScript := `set -e
RUNTIME_JSON=$(find /var/lib/rawxforge -maxdepth 3 -name 'envs_runtime.json' -print -quit)
python3 - "$RUNTIME_JSON" <<'PYROOT'
import json, pwd, subprocess, sys

rt = json.load(open(sys.argv[1]))
addrs = {v.get("domain"): v.get("active_http_addr") for v in rt.values() if v.get("active_http_addr")}

# Query /proc/<pid>/environ as rawxapp itself (respecting Linux dumpable/UID ptrace rules inside unprivileged containers)
sub = subprocess.check_output(["runuser", "-u", "rawxapp", "--", "python3", "-c", """
import glob, json, os
uid = os.getuid()
targets = {
    "vault_only_secret_alpha_rawgo_74",
    "vault_only_secret_beta_rawnode_74",
    "vault_only_secret_gamma_rawpy_74",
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
    "rawxapp_uid": uid,
    "secrets_found": len(ports),
    "distinct_proc_ports": len(set(ports.values())),
    "cross_leak": any(sum(1 for s in targets if s in e) > 1 for e in envs),
}))
"""]).decode("utf-8").strip()
sub_doc = json.loads(sub)
sub_doc["runtime_domains"] = len(addrs)
sub_doc["distinct_runtime_addrs"] = len(set(addrs.values()))
print(json.dumps(sub_doc))
PYROOT
`
	isoOut, err := exec.CommandContext(ctx, "docker", "exec", cname, "bash", "-c", isoScript).CombinedOutput()
	if err != nil {
		t.Fatalf("container isolation check failed: %v\n%s", err, string(isoOut))
	}
	for _, want := range []string{
		`"runtime_domains": 3`,
		`"distinct_runtime_addrs": 3`,
		`"secrets_found": 3`,
		`"distinct_proc_ports": 3`,
		`"cross_leak": false`,
	} {
		if !strings.Contains(string(isoOut), want) {
			t.Fatalf("unexpected container isolation telemetry (missing %s): %s", want, string(isoOut))
		}
	}

	// 2. Launch continuous concurrent TLS 1.3 SNI probers on RawGo & RawPy while RawNode fails v2-bad, upgrades to v2, and rolls back to v1!
	var stopProbers atomic.Bool
	var goProbes, pyProbes, siblingErrors atomic.Int64
	var probeWG sync.WaitGroup

	startSiblingProber := func(sniDom string, wantItem string, counter *atomic.Int64) {
		probeWG.Add(1)
		go func() {
			defer probeWG.Done()
			for !stopProbers.Load() {
				st, raw, cn, perr := doHTTPS(sniDom, http.MethodGet, "/items", "")
				if perr != nil || st != http.StatusOK || cn != sniDom || !strings.Contains(raw, wantItem) {
					siblingErrors.Add(1)
				} else {
					counter.Add(1)
				}
				time.Sleep(70 * time.Millisecond)
			}
		}()
	}
	startSiblingProber(domGo, tenants[0].itemVal, &goProbes)
	startSiblingProber(domPy, tenants[2].itemVal, &pyProbes)

	nodeTenant := tenants[1]

	// 2a. Unhealthy v2.0.0-broken candidate on RawNode -> blocked by readiness gate; v1.0.0 stays live!
	badSHA, err := profiles.CommitRepoReleaseVariant(ctx, domain.FrameworkRawNode, nodeTenant.repoDir, "v2.0.0-broken", true, 1, 1)
	if err != nil {
		stopProbers.Store(true)
		probeWG.Wait()
		t.Fatalf("CommitRepoReleaseVariant(broken): %v", err)
	}
	opBad, err := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{
		OrgID: org.OrgID, EnvID: nodeTenant.env.EnvID, CommitSHA: badSHA,
	})
	if err != nil {
		stopProbers.Store(true)
		probeWG.Wait()
		t.Fatalf("TriggerDeployment(broken): %v", err)
	}
	doneBad := waitOp(opBad.OperationID)
	if doneBad.State != domain.OpFailed {
		stopProbers.Store(true)
		probeWG.Wait()
		t.Fatalf("expected unhealthy RawNode candidate to fail readiness gate, got %+v", doneBad)
	}
	if st, raw, _, err := doHTTPS(domNode, http.MethodGet, "/version", ""); err != nil || st != http.StatusOK || !strings.Contains(raw, `"v1.0.0"`) {
		stopProbers.Store(true)
		probeWG.Wait()
		t.Fatalf("expected RawNode v1.0.0 to remain live after failed candidate, got st=%d body=%s err=%v", st, raw, err)
	}

	// 2b. Healthy v2.0.0 upgrade on RawNode
	v2SHA, err := profiles.CommitRepoReleaseVariant(ctx, domain.FrameworkRawNode, nodeTenant.repoDir, "v2.0.0", false, 1, 1)
	if err != nil {
		stopProbers.Store(true)
		probeWG.Wait()
		t.Fatalf("CommitRepoReleaseVariant(v2.0.0): %v", err)
	}
	opV2, err := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{
		OrgID: org.OrgID, EnvID: nodeTenant.env.EnvID, CommitSHA: v2SHA,
	})
	if err != nil {
		stopProbers.Store(true)
		probeWG.Wait()
		t.Fatalf("TriggerDeployment(v2.0.0): %v", err)
	}
	doneV2 := waitOp(opV2.OperationID)
	if doneV2.State != domain.OpSucceeded {
		stopProbers.Store(true)
		probeWG.Wait()
		t.Fatalf("RawNode v2.0.0 deploy failed: %+v", doneV2)
	}
	if doneV2.ReleaseID == nodeTenant.v1RelID {
		stopProbers.Store(true)
		probeWG.Wait()
		t.Fatalf("expected distinct upgraded release ID, got %s", doneV2.ReleaseID)
	}
	if st, raw, _, err := doHTTPS(domNode, http.MethodGet, "/version", ""); err != nil || st != http.StatusOK || !strings.Contains(raw, `"v3.0.0"`) {
		stopProbers.Store(true)
		probeWG.Wait()
		t.Fatalf("expected RawNode v3.0.0 (%s) serving over TLS 1.3, got st=%d body=%s err=%v", doneV2.ReleaseID, st, raw, err)
	}

	// 2c. Explicit rollback of RawNode back to v1.0.0!
	opRB, err := svc.TriggerRollback(ctx, admin, org.OrgID, nodeTenant.env.EnvID, nodeTenant.v1RelID)
	if err != nil {
		stopProbers.Store(true)
		probeWG.Wait()
		t.Fatalf("TriggerRollback: %v", err)
	}
	doneRB := waitOp(opRB.OperationID)
	if doneRB.State != domain.OpSucceeded {
		stopProbers.Store(true)
		probeWG.Wait()
		t.Fatalf("RawNode rollback failed: %+v", doneRB)
	}

	stopProbers.Store(true)
	probeWG.Wait()

	if st, raw, _, err := doHTTPS(domNode, http.MethodGet, "/version", ""); err != nil || st != http.StatusOK || !strings.Contains(raw, `"v1.0.0"`) {
		t.Fatalf("expected RawNode rolled back to v1.0.0, got st=%d body=%s err=%v", st, raw, err)
	}
	if st, raw, _, err := doHTTPS(domNode, http.MethodGet, "/items", ""); err != nil || st != http.StatusOK || !strings.Contains(raw, nodeTenant.itemVal) {
		t.Fatalf("expected RawNode stateful item preserved across upgrade + rollback, got st=%d body=%s err=%v", st, raw, err)
	}
	if siblingErrors.Load() != 0 || goProbes.Load() < 5 || pyProbes.Load() < 5 {
		t.Fatalf("expected 0 sibling TLS 1.3 errors during RawNode churn; got siblingErrors=%d goProbes=%d pyProbes=%d",
			siblingErrors.Load(), goProbes.Load(), pyProbes.Load())
	}
}
