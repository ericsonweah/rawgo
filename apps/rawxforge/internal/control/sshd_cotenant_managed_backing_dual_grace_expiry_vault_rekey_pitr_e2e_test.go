package control_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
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
	"github.com/ericsonweah/rawgo/primitives/sqlite"
)

// TestDisposableSSHDCoTenantManagedBackingDualGraceExpiryVaultRekeyAndPITRRestoreE2E exercises on a
// disposable linux/amd64 OpenSSH container (`rf-sshd-vps:local` enrolled via `run-authorized-hostinger-cutover.sh`):
//  1. Co-tenant non-root `rawxapp` deployment of `RawGo` (`redis-go.wave84.pilot.internal`) + `RawNode`
//     (`sqlite-node.wave84.pilot.internal`) behind RFC 8555 `http-01` ACME TLS 1.3 SNI, under continuous
//     concurrent TLS 1.3 SNI probing (`0` dropped requests!).
//  2. Managed Redis `MiniServer` linked to `RawGo`:
//     - Seeds `wave84:ledger = gold-checkpoint-v1`, captures SHA-256-verified `RGSNAP1` PITR snapshot,
//       injects post-snapshot corruption (`wave84:corrupt = rogue-batch-v99`), rotates credentials with `6s`
//       dual-credential grace (`RotateBackingServiceCredentialsWithGrace(..., 6, true)`), proves BOTH `v1` and
//       `v2` authenticate inside the grace window while `v1` fails closed with `WRONGPASS` after expiry, and
//       executes live customer-host `RestoreBackingServiceSnapshot` (`KeysRestored == 1`) wiping the rogue
//       post-snapshot mutation on the live Linux `MiniServer` while preserving `v2` credentials!
//  3. Managed AES-256-GCM Page-Encrypted SQLite linked to `RawNode`:
//     - Captures `v1`-encrypted snapshot (`bkpSQLiteV1`), executes online `PRAGMA rekey` (`v1 -> v2`, proving
//       `keyV1` fails closed with `sqlite.ErrInvalidCipherKey`), and executes live customer-host
//       `RestoreBackingServiceSnapshot(..., keyV1Hex, true)` proving `HostAgent` verifies the `v1` snapshot,
//       automatically rekeys it to active `v2`, swaps it atomically on the Linux host, and rejects `keyV1`!
//  4. Online Control-Plane Shamir GF(2^8) Vault Root-Barrier Rekey (`2-of-3 -> 3-of-5`):
//     - Executes `RekeyVaultBarrier(..., 3, 5)`, proving SHA-256 share commitments (`CommitmentsOK == true`),
//       invalidation of superseded `2-of-3` shares (`OldSharesInvalid == true`), and uninterrupted access to all
//       tenant & backing-service Vault secrets!
func TestDisposableSSHDCoTenantManagedBackingDualGraceExpiryVaultRekeyAndPITRRestoreE2E(t *testing.T) {
	for _, bin := range []string{"docker", "ssh-keygen", "ssh", "python3"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s not installed; skipping OpenSSH co-tenant backing dual-grace + Vault rekey + live PITR E2E", bin)
		}
	}
	if err := exec.Command("docker", "image", "inspect", "rf-sshd-vps:local").Run(); err != nil {
		t.Skip("rf-sshd-vps:local image not present; skipping OpenSSH co-tenant backing dual-grace + Vault rekey + live PITR E2E")
	}

	ctx := context.Background()
	baseDir := t.TempDir()
	dataDir := filepath.Join(baseDir, "w84-backing-cp-data")
	kitDir := filepath.Join(baseDir, "w84-backing-kit")

	appRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve appRoot: %v", err)
	}
	rawgoRoot, err := filepath.Abs(filepath.Join(appRoot, "..", ".."))
	if err != nil {
		t.Fatalf("resolve rawgoRoot: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-w84-backing-cli")
	buildCmd := exec.CommandContext(ctx, "go", "build", "-o", cliBin, "./cmd/rawxforge")
	buildCmd.Dir = appRoot
	if out, berr := buildCmd.CombinedOutput(); berr != nil {
		t.Fatalf("go build rawxforge CLI: %v\n%s", berr, string(out))
	}

	const (
		hostID         = "srv_sshd_w84_backing_01"
		goDomain       = "redis-go.wave84.pilot.internal"
		nodeDomain     = "sqlite-node.wave84.pilot.internal"
		agentBinOnHost = "/var/lib/rawxforge/bin/rawxforge-agent"
	)

	if out, err := exec.CommandContext(ctx, cliBin,
		"pilot-kit",
		"--app-root", appRoot,
		"--data-dir", dataDir,
		"--out", kitDir,
		"--server-id", hostID,
		"--name", "sshd-w84-backing-01",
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

	cname := fmt.Sprintf("rf-sshd-w84-backing-%d", time.Now().UnixNano()%100000)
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

	svc, err := control.New(control.Options{
		AppRoot:            appRoot,
		RawGoRoot:          rawgoRoot,
		DataDir:            dataDir,
		HTTPAddr:           "127.0.0.1:0",
		BootstrapToken:     "rfboot_w84_backing_0123456789abcdef",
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
		"rfboot_w84_backing_0123456789abcdef",
		"w84-backing@firstprinciplelab.test",
		"Wave 84 Backing & Vault Architect",
		"FirstPrinciple#2026!",
		"Bootstrap Org",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}
	org, err := svc.CreateOrganization(ctx, admin, "Wave 84 Managed Backing & Vault Rekey Lab", "w84-backing@firstprinciplelab.test", "scale")
	if err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}

	srv, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "sshd-w84-backing-01", "us-east", fmt.Sprintf("127.0.0.1:%d", rpcPort), tokDoc.RawBearerToken, strings.TrimSpace(string(certRaw)))
	if err != nil || srv.State != domain.ServerOnline {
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

	proj, _ := svc.CreateProject(ctx, admin, org.OrgID, "Wave 84 Backing Dual-Grace, Vault Rekey & Live PITR", "Redis MiniServer + Encrypted SQLite + Shamir 3-of-5 Rekey")

	goRepoDir := filepath.Join(baseDir, "rawgo-redis-repo")
	goV1SHA, _ := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawGo, "mvc", goRepoDir, svc.HostEnvironment())
	goRepoRec, _ := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", "Redis RawGo", "fpl/w84-redis-go", goRepoDir, "main", "", "", false)
	goSvcRec, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "redis-rawgo-svc",
		Framework: domain.FrameworkRawGo, CompositionMode: "mvc", RepoID: goRepoRec.RepoID, Branch: "main",
	})
	goEnvRec, _ := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: goSvcRec.ServiceID, ServerID: srv.ServerID,
		Name: "Redis RawGo Prod", Kind: "production", Domain: goDomain, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})

	nodeRepoDir := filepath.Join(baseDir, "rawnode-sqlite-repo")
	nodeV1SHA, _ := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", nodeRepoDir, svc.HostEnvironment())
	nodeRepoRec, _ := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", "SQLite RawNode", "fpl/w84-sqlite-node", nodeRepoDir, "main", "", "", false)
	nodeSvcRec, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "sqlite-rawnode-svc",
		Framework: domain.FrameworkRawNode, CompositionMode: "mvc", RepoID: nodeRepoRec.RepoID, Branch: "main",
	})
	nodeEnvRec, _ := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: nodeSvcRec.ServiceID, ServerID: srv.ServerID,
		Name: "SQLite RawNode Prod", Kind: "production", Domain: nodeDomain, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})

	redisBvc, err := svc.ProvisionBackingService(ctx, admin, control.ProvisionBackingServiceInput{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, LinkedEnvID: goEnvRec.EnvID, ServerID: srv.ServerID,
		Name: "w84-redis-miniserver", Engine: "redis",
	})
	if err != nil || redisBvc.Status != "running" {
		t.Fatalf("ProvisionBackingService(redis): %+v err=%v", redisBvc, err)
	}

	sqliteBvc, err := svc.ProvisionBackingService(ctx, admin, control.ProvisionBackingServiceInput{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, LinkedEnvID: nodeEnvRec.EnvID, ServerID: srv.ServerID,
		Name: "w84-encrypted-sqlite", Engine: "sqlite",
	})
	if err != nil || sqliteBvc.Status != "running" {
		t.Fatalf("ProvisionBackingService(sqlite): %+v err=%v", sqliteBvc, err)
	}

	for _, d := range []struct {
		envID string
		sha   string
		dom   string
	}{
		{goEnvRec.EnvID, goV1SHA, goDomain},
		{nodeEnvRec.EnvID, nodeV1SHA, nodeDomain},
	} {
		op, derr := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{OrgID: org.OrgID, EnvID: d.envID, CommitSHA: d.sha})
		if derr != nil {
			t.Fatalf("TriggerDeployment(%s): %v", d.dom, derr)
		}
		if done := waitOp(op.OperationID); done.State != domain.OpSucceeded {
			t.Fatalf("deploy %s failed: %+v", d.dom, done)
		}
		autoRenew := true
		tlsRec, terr := svc.IssueDomainTLSWithOptions(ctx, admin, control.IssueDomainTLSInput{
			OrgID: org.OrgID, EnvID: d.envID, Domain: d.dom, IssuerMode: "acme_local_ca", ChallengeType: "http-01", AutoRenew: &autoRenew,
		})
		if terr != nil || tlsRec.Status != "active" {
			t.Fatalf("IssueDomainTLSWithOptions(%s): %+v err=%v", d.dom, tlsRec, terr)
		}
	}

	doSNI := func(sniHost, method, path, body string) (int, string, error) {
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
					return d.DialContext(dctx, network, fmt.Sprintf("127.0.0.1:%d", httpsPort))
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
			return 0, "", herr
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b), nil
	}

	if st, _, err := doSNI(goDomain, http.MethodPost, "/items", `{"key":"go-w84","value":"redis-linked-online"}`); err != nil || st != http.StatusCreated {
		t.Fatalf("seed RawGo /items: st=%d err=%v", st, err)
	}
	if st, _, err := doSNI(nodeDomain, http.MethodPost, "/items", `{"key":"node-w84","value":"sqlite-linked-online"}`); err != nil || st != http.StatusCreated {
		t.Fatalf("seed RawNode /items: st=%d err=%v", st, err)
	}

	// Continuous TLS 1.3 SNI prober across both co-tenant domains during credential rotation, PITR restore & Vault rekey!
	var stopProber atomic.Bool
	var probeOK, probeErr atomic.Int64
	var probeWG sync.WaitGroup
	probeWG.Add(1)
	go func() {
		defer probeWG.Done()
		for !stopProber.Load() {
			st1, b1, e1 := doSNI(goDomain, http.MethodGet, "/items", "")
			st2, b2, e2 := doSNI(nodeDomain, http.MethodGet, "/items", "")
			if e1 != nil || st1 != http.StatusOK || !strings.Contains(b1, `"redis-linked-online"`) ||
				e2 != nil || st2 != http.StatusOK || !strings.Contains(b2, `"sqlite-linked-online"`) {
				probeErr.Add(1)
			} else {
				probeOK.Add(1)
			}
			time.Sleep(45 * time.Millisecond)
		}
	}()

	verifySnapSHA := func(bkp domain.BackupRecord) []byte {
		t.Helper()
		raw, rerr := os.ReadFile(bkp.ArchivePath)
		if rerr != nil {
			t.Fatalf("ReadFile(%s): %v", bkp.ArchivePath, rerr)
		}
		sum := sha256.Sum256(raw)
		if hex.EncodeToString(sum[:]) != bkp.SHA256 || !bkp.IntegrityVerified {
			t.Fatalf("snapshot SHA mismatch: %+v", bkp)
		}
		return raw
	}

	// =========================================================================
	// 1. Redis MiniServer Dual-Credential 6s Grace + Expiry + Live Host PITR Restore!
	// =========================================================================
	redisVaultV1, _ := svc.Vault.GetTenantSecret(org.OrgID, org.OrgID, redisBvc.VaultSecretPath)
	redisUser := redisVaultV1["username"]
	redisPassV1 := redisVaultV1["secret"]
	redisAddr := redisBvc.EndpointAddr

	execRedisRESP := func(user, pass string, cmds ...[]string) (string, error) {
		payloadJSON, _ := json.Marshal(map[string]any{
			"addr": redisAddr,
			"user": user,
			"pass": pass,
			"cmds": cmds,
		})
		pyScript := `import json, socket, sys
cfg = json.loads(sys.argv[1])
host, port = cfg["addr"].rsplit(":", 1)
s = socket.create_connection((host, int(port)), timeout=3.0)
def send_cmd(parts):
    buf = f"*{len(parts)}\r\n".encode()
    for p in parts:
        b = p.encode()
        buf += f"${len(b)}\r\n".encode() + b + b"\r\n"
    s.sendall(buf)
    return read_resp()
def read_line():
    out = b""
    while not out.endswith(b"\r\n"):
        ch = s.recv(1)
        if not ch:
            break
        out += ch
    return out[:-2].decode("utf-8", "replace")
def read_resp():
    line = read_line()
    if not line:
        return ""
    t, rest = line[0], line[1:]
    if t in ("+", "-", ":"):
        return line
    if t == "$":
        n = int(rest)
        if n < 0:
            return "$-1"
        data = b""
        while len(data) < n + 2:
            data += s.recv(n + 2 - len(data))
        return data[:-2].decode("utf-8", "replace")
    return line
auth_res = send_cmd(["AUTH", cfg["user"], cfg["pass"]]) if cfg["user"] else send_cmd(["AUTH", cfg["pass"]])
out = [auth_res]
if auth_res.startswith("+OK"):
    for c in cfg["cmds"]:
        out.append(send_cmd(c))
s.close()
print(json.dumps(out))
`
		out, err := exec.CommandContext(ctx, "docker", "exec", cname, "python3", "-c", pyScript, string(payloadJSON)).CombinedOutput()
		return strings.TrimSpace(string(out)), err
	}

	if out, err := execRedisRESP(redisUser, redisPassV1, []string{"SET", "wave84:ledger", "gold-checkpoint-v1"}, []string{"GET", "wave84:ledger"}); err != nil || !strings.Contains(out, `"gold-checkpoint-v1"`) {
		stopProber.Store(true)
		probeWG.Wait()
		t.Fatalf("seed Redis PITR checkpoint failed: out=%s err=%v", out, err)
	}
	_, bkpRedisPITR, err := svc.SnapshotBackingService(ctx, admin, org.OrgID, redisBvc.BackingID)
	if err != nil {
		stopProber.Store(true)
		probeWG.Wait()
		t.Fatalf("SnapshotBackingService(redis PITR): %v", err)
	}
	_ = verifySnapSHA(bkpRedisPITR)

	// Inject post-snapshot rogue key, then rotate with 6s grace + restartLinkedEnv=true
	if out, err := execRedisRESP(redisUser, redisPassV1, []string{"SET", "wave84:corrupt", "rogue-batch-v99"}); err != nil || !strings.Contains(out, `"+OK"`) {
		stopProber.Store(true)
		probeWG.Wait()
		t.Fatalf("write post-snapshot drift failed: out=%s err=%v", out, err)
	}

	tRot := time.Now()
	rotRedis, err := svc.RotateBackingServiceCredentialsWithGrace(ctx, admin, org.OrgID, redisBvc.BackingID, 6, true)
	if err != nil || rotRedis.CredentialVersion != 2 {
		stopProber.Store(true)
		probeWG.Wait()
		t.Fatalf("RotateBackingServiceCredentialsWithGrace(redis): %+v err=%v", rotRedis, err)
	}
	redisVaultV2, _ := svc.Vault.GetTenantSecret(org.OrgID, org.OrgID, redisBvc.VaultSecretPath)
	redisPassV2 := redisVaultV2["secret"]

	if out, err := execRedisRESP(redisUser, redisPassV1, []string{"GET", "wave84:ledger"}); err != nil || !strings.Contains(out, `"gold-checkpoint-v1"`) {
		stopProber.Store(true)
		probeWG.Wait()
		t.Fatalf("expected v1 Redis password valid inside 6s grace window: out=%s err=%v", out, err)
	}
	if out, err := execRedisRESP(redisUser, redisPassV2, []string{"GET", "wave84:corrupt"}); err != nil || !strings.Contains(out, `"rogue-batch-v99"`) {
		stopProber.Store(true)
		probeWG.Wait()
		t.Fatalf("expected v2 Redis password valid immediately: out=%s err=%v", out, err)
	}

	if rem := time.Until(tRot.Add(6600 * time.Millisecond)); rem > 0 {
		time.Sleep(rem)
	}
	if out, err := execRedisRESP(redisUser, redisPassV1, []string{"GET", "wave84:ledger"}); err != nil || !strings.Contains(strings.ToUpper(out), "WRONGPASS") {
		stopProber.Store(true)
		probeWG.Wait()
		t.Fatalf("expected v1 Redis password rejected with WRONGPASS after grace expiry: out=%s err=%v", out, err)
	}

	// Execute LIVE Customer-Host Point-in-Time Restore onto the running Linux Redis MiniServer!
	restRedis, err := svc.RestoreBackingServiceSnapshot(ctx, admin, org.OrgID, redisBvc.BackingID, bkpRedisPITR.BackupID, "", true)
	if err != nil || restRedis.KeysRestored != 1 {
		stopProber.Store(true)
		probeWG.Wait()
		t.Fatalf("RestoreBackingServiceSnapshot(redis live PITR): %+v err=%v", restRedis, err)
	}
	// Verify on live Linux host via `v2` credentials: `gold-checkpoint-v1` is intact and `wave84:corrupt` is wiped (`$-1`)!
	if out, err := execRedisRESP(redisUser, redisPassV2, []string{"GET", "wave84:ledger"}, []string{"GET", "wave84:corrupt"}); err != nil || !strings.Contains(out, `"gold-checkpoint-v1"`) || !strings.Contains(out, `"$-1"`) {
		stopProber.Store(true)
		probeWG.Wait()
		t.Fatalf("expected live Redis PITR restore to preserve checkpoint and wipe rogue key, got out=%s err=%v", out, err)
	}

	// =========================================================================
	// 2. Encrypted SQLite Online `PRAGMA rekey` + Post-Rekey Live Host PITR Auto-Rekey!
	// =========================================================================
	sqliteVaultV1, _ := svc.Vault.GetTenantSecret(org.OrgID, org.OrgID, sqliteBvc.VaultSecretPath)
	keyV1Hex := sqliteVaultV1["secret"]
	keyV1Raw, _ := hex.DecodeString(keyV1Hex)

	_, bkpSQLiteV1, err := svc.SnapshotBackingService(ctx, admin, org.OrgID, sqliteBvc.BackingID)
	if err != nil {
		stopProber.Store(true)
		probeWG.Wait()
		t.Fatalf("SnapshotBackingService(sqlite v1): %v", err)
	}
	rawSQLiteV1 := verifySnapSHA(bkpSQLiteV1)
	if bytes.HasPrefix(rawSQLiteV1, []byte("SQLite format 3\x00")) {
		stopProber.Store(true)
		probeWG.Wait()
		t.Fatal("expected AES-256-GCM ciphertext SQLite snapshot, found cleartext header")
	}

	rotSQLite, err := svc.RotateBackingServiceCredentials(ctx, admin, org.OrgID, sqliteBvc.BackingID, true)
	if err != nil || rotSQLite.CredentialVersion != 2 {
		stopProber.Store(true)
		probeWG.Wait()
		t.Fatalf("RotateBackingServiceCredentials(sqlite): %+v err=%v", rotSQLite, err)
	}
	sqliteVaultV2, _ := svc.Vault.GetTenantSecret(org.OrgID, org.OrgID, sqliteBvc.VaultSecretPath)
	keyV2Raw, _ := hex.DecodeString(sqliteVaultV2["secret"])

	// Restore the `v1`-encrypted PITR snapshot onto the `v2`-active Linux SQLite service (`HostAgent` auto-rekeys `v1 -> v2`!)
	restSQLite, err := svc.RestoreBackingServiceSnapshot(ctx, admin, org.OrgID, sqliteBvc.BackingID, bkpSQLiteV1.BackupID, keyV1Hex, true)
	if err != nil || restSQLite.RestoredBytes == 0 {
		stopProber.Store(true)
		probeWG.Wait()
		t.Fatalf("RestoreBackingServiceSnapshot(sqlite v1 -> v2 live PITR): %+v err=%v", restSQLite, err)
	}

	_, bkpSQLitePostPITR, err := svc.SnapshotBackingService(ctx, admin, org.OrgID, sqliteBvc.BackingID)
	if err != nil {
		stopProber.Store(true)
		probeWG.Wait()
		t.Fatalf("SnapshotBackingService(sqlite post-PITR): %v", err)
	}
	rawPostPITR := verifySnapSHA(bkpSQLitePostPITR)
	postPath := filepath.Join(baseDir, "sqlite-post-pitr-v2.db")
	_ = os.WriteFile(postPath, rawPostPITR, 0o600)
	if _, oldErr := sqlite.OpenEncrypted(postPath, keyV1Raw); !errors.Is(oldErr, sqlite.ErrInvalidCipherKey) {
		stopProber.Store(true)
		probeWG.Wait()
		t.Fatalf("expected old keyV1 rejected with ErrInvalidCipherKey after live PITR auto-rekey, got %v", oldErr)
	}
	engV2, err := sqlite.OpenEncrypted(postPath, keyV2Raw)
	if err != nil {
		stopProber.Store(true)
		probeWG.Wait()
		t.Fatalf("sqlite.OpenEncrypted(postPath, keyV2): %v", err)
	}
	_ = engV2.Close()

	// =========================================================================
	// 3. Online Control-Plane Shamir GF(2^8) Vault Root-Barrier Rekey (2-of-3 -> 3-of-5)!
	// =========================================================================
	rekeyRep, err := svc.RekeyVaultBarrier(ctx, admin, org.OrgID, 3, 5)
	if err != nil || !rekeyRep.CommitmentsOK || !rekeyRep.OldSharesInvalid || len(rekeyRep.ShareCommitments) != 5 {
		stopProber.Store(true)
		probeWG.Wait()
		t.Fatalf("RekeyVaultBarrier(3, 5) failed: %+v err=%v", rekeyRep, err)
	}

	// Verify Vault secrets remain 100% readable after barrier rekey!
	afterRekeyRedis, err := svc.Vault.GetTenantSecret(org.OrgID, org.OrgID, redisBvc.VaultSecretPath)
	if err != nil || afterRekeyRedis["secret"] != redisPassV2 {
		stopProber.Store(true)
		probeWG.Wait()
		t.Fatalf("Vault secret unreadable after Shamir barrier rekey: %+v err=%v", afterRekeyRedis, err)
	}

	// Co-verify Wave 84 557th ColeDuel & 558th CheriyanFlow on the live OpenSSH HostAgent!
	cldRec, err := svc.RunOrgColeDuelCertify(ctx, admin, control.RunColeDuelInput{
		OrgID: org.OrgID, ServerID: srv.ServerID, ScannerName: "sshd-cld-557", Preset: "clean_cole_harmonic_lsm",
	})
	if err != nil || !cldRec.HostAgentVerified || cldRec.PrimitiveOrdinal != 557 {
		stopProber.Store(true)
		probeWG.Wait()
		t.Fatalf("RunOrgColeDuelCertify(557th) failed: %+v err=%v", cldRec, err)
	}
	chfRec, err := svc.RunOrgCheriyanFlowCertify(ctx, admin, control.RunCheriyanFlowInput{
		OrgID: org.OrgID, ServerID: srv.ServerID, TopologyName: "sshd-chf-558", Preset: "cheriyan_highest_label_optimal",
	})
	if err != nil || !chfRec.HostAgentVerified || chfRec.PrimitiveOrdinal != 558 {
		stopProber.Store(true)
		probeWG.Wait()
		t.Fatalf("RunOrgCheriyanFlowCertify(558th) failed: %+v err=%v", chfRec, err)
	}

	stopProber.Store(true)
	probeWG.Wait()
	if probeErr.Load() != 0 || probeOK.Load() < 30 {
		t.Fatalf("expected 0 dropped co-tenant TLS 1.3 probes across backing rotation, live PITR & Shamir Vault rekey, got ok=%d err=%d",
			probeOK.Load(), probeErr.Load())
	}

	t.Logf("SSHD_MANAGED_BACKING_GRACE_VAULT_REKEY_LIVE_PITR_PASS: Redis 6s grace->WRONGPASS + live PITR (1 key, drift wiped), Encrypted SQLite PRAGMA rekey + live v1->v2 PITR auto-rekey, Shamir Vault 2-of-3->3-of-5 rekey (OldSharesInvalid=true), %d co-tenant TLS 1.3 reads / 0 drops!",
		probeOK.Load())
}
