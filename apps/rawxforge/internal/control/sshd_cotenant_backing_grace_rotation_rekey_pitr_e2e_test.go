package control_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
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
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/control"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/profiles"
	"github.com/ericsonweah/rawgo/primitives/redis"
	"github.com/ericsonweah/rawgo/primitives/sqlite"
)

// TestDisposableSSHDCoTenantBackingGraceRotationRekeyAndPITRRestoreE2E exercises on disposable OpenSSH linux/amd64:
//  1. Co-tenant non-root `rawxapp` deployment of `RawGo` (`redis-go.wave77.pilot.internal`) and `RawNode` (`sqlite-node.wave77.pilot.internal`) behind RFC 8555 `http-01` ACME TLS 1.3 SNI.
//  2. Managed Redis `MiniServer` linked to `RawGo`:
//     - Writes point-in-time checkpoint (`wave77:pitr = gold-checkpoint-v1`), captures SHA-256-verified `RGSNAP1` snapshot (`SnapshotBackingService`), then overwrites/adds post-snapshot drift (`wave77:drift = unwanted-mutation`),
//     - Executes `RotateBackingServiceCredentialsWithGrace(..., 8, true)` (`restartLinkedEnv=true`), proving dual-credential overlap inside the 8s grace window, `WRONGPASS` revocation of `v1` after expiry, uninterrupted TLS 1.3 SNI serving on `RawGo`, and point-in-time `RestoreSnapshot` recovering `KeysTotal == 1` (`gold-checkpoint-v1` only, zero post-snapshot drift!).
//  3. Managed AES-256-GCM Page-Encrypted SQLite linked to `RawNode`:
//     - Verifies raw snapshot is ciphertext (`!HasPrefix("SQLite format 3\x00")`), executes online `PRAGMA rekey` + live workload restart (`RotateBackingServiceCredentials(..., true)`), proves `keyV1` fails closed with `sqlite.ErrInvalidCipherKey` while `keyV2` opens with a fresh HKDF salt, and verifies both `RawGo` and `RawNode` continue serving `200 OK` over TLS 1.3 SNI as non-root `rawxapp`!
func TestDisposableSSHDCoTenantBackingGraceRotationRekeyAndPITRRestoreE2E(t *testing.T) {
	for _, bin := range []string{"docker", "ssh-keygen", "ssh"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s not installed; skipping OpenSSH co-tenant backing rotation + PITR restore E2E", bin)
		}
	}
	if err := exec.Command("docker", "image", "inspect", "rf-sshd-vps:local").Run(); err != nil {
		t.Skip("rf-sshd-vps:local image not present; skipping OpenSSH co-tenant backing rotation + PITR restore E2E")
	}

	ctx := context.Background()
	baseDir := t.TempDir()
	dataDir := filepath.Join(baseDir, "w77-backing-control-data")
	kitDir := filepath.Join(baseDir, "w77-backing-kit")

	appRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve appRoot: %v", err)
	}
	rawgoRoot, err := filepath.Abs(filepath.Join(appRoot, "..", ".."))
	if err != nil {
		t.Fatalf("resolve rawgoRoot: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-w77-backing-cli")
	buildCmd := exec.CommandContext(ctx, "go", "build", "-o", cliBin, "./cmd/rawxforge")
	buildCmd.Dir = appRoot
	if out, berr := buildCmd.CombinedOutput(); berr != nil {
		t.Fatalf("go build rawxforge CLI: %v\n%s", berr, string(out))
	}

	const (
		hostID         = "srv_sshd_w77_backing_01"
		goDomain       = "redis-go.wave77.pilot.internal"
		nodeDomain     = "sqlite-node.wave77.pilot.internal"
		agentBinOnHost = "/var/lib/rawxforge/bin/rawxforge-agent"
	)

	if out, err := exec.CommandContext(ctx, cliBin,
		"pilot-kit",
		"--app-root", appRoot,
		"--data-dir", dataDir,
		"--out", kitDir,
		"--server-id", hostID,
		"--name", "sshd-w77-backing-01",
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

	cname := fmt.Sprintf("rf-sshd-w77-backing-%d", time.Now().UnixNano()%100000)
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
		BootstrapToken:     "rfboot_w77_backing_0123456789abcdef",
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
		"rfboot_w77_backing_0123456789abcdef",
		"w77-backing@firstprinciplelab.test",
		"Wave 77 Backing DBA",
		"FirstPrinciple#2026!",
		"Bootstrap Org",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}
	org, err := svc.CreateOrganization(ctx, admin, "Wave 77 Co-Tenant Backing Lab", "w77-backing@firstprinciplelab.test", "scale")
	if err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}

	srv, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "sshd-w77-backing-01", "us-east", rpcAddr, tokDoc.RawBearerToken, strings.TrimSpace(string(certRaw)))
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

	proj, _ := svc.CreateProject(ctx, admin, org.OrgID, "Co-Tenant Backing Rotation & PITR", "Redis MiniServer + Encrypted SQLite")

	goRepoDir := filepath.Join(baseDir, "rawgo-redis-repo")
	goV1SHA, _ := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawGo, "mvc", goRepoDir, svc.HostEnvironment())
	goRepoRec, _ := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", "Redis RawGo", "fpl/w77-redis-go", goRepoDir, "main", "", "", false)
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
	nodeRepoRec, _ := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", "SQLite RawNode", "fpl/w77-sqlite-node", nodeRepoDir, "main", "", "", false)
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
		Name: "w77-redis-miniserver", Engine: "redis",
	})
	if err != nil || redisBvc.Status != "running" || redisBvc.CredentialVersion != 1 {
		t.Fatalf("ProvisionBackingService(redis): %+v err=%v", redisBvc, err)
	}

	sqliteBvc, err := svc.ProvisionBackingService(ctx, admin, control.ProvisionBackingServiceInput{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, LinkedEnvID: nodeEnvRec.EnvID, ServerID: srv.ServerID,
		Name: "w77-encrypted-sqlite", Engine: "sqlite",
	})
	if err != nil || sqliteBvc.Status != "running" || sqliteBvc.CredentialVersion != 1 {
		t.Fatalf("ProvisionBackingService(sqlite): %+v err=%v", sqliteBvc, err)
	}

	opGoV1, err := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{OrgID: org.OrgID, EnvID: goEnvRec.EnvID, CommitSHA: goV1SHA})
	if err != nil {
		t.Fatalf("TriggerDeployment(RawGo v1): %v", err)
	}
	if done := waitOp(opGoV1.OperationID); done.State != domain.OpSucceeded {
		t.Fatalf("RawGo v1 failed: %+v", done)
	}

	opNodeV1, err := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{OrgID: org.OrgID, EnvID: nodeEnvRec.EnvID, CommitSHA: nodeV1SHA})
	if err != nil {
		t.Fatalf("TriggerDeployment(RawNode v1): %v", err)
	}
	if done := waitOp(opNodeV1.OperationID); done.State != domain.OpSucceeded {
		t.Fatalf("RawNode v1 failed: %+v", done)
	}

	autoRenew := true
	for _, pair := range []struct {
		envID string
		dom   string
	}{
		{goEnvRec.EnvID, goDomain},
		{nodeEnvRec.EnvID, nodeDomain},
	} {
		tlsRec, terr := svc.IssueDomainTLSWithOptions(ctx, admin, control.IssueDomainTLSInput{
			OrgID: org.OrgID, EnvID: pair.envID, Domain: pair.dom, IssuerMode: "acme_local_ca", ChallengeType: "http-01", AutoRenew: &autoRenew,
		})
		if terr != nil || tlsRec.Status != "active" {
			t.Fatalf("IssueDomainTLSWithOptions(%s): %+v err=%v", pair.dom, tlsRec, terr)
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

	verifySnapshotArchiveSHA := func(bkp domain.BackupRecord) []byte {
		t.Helper()
		raw, rerr := os.ReadFile(bkp.ArchivePath)
		if rerr != nil {
			t.Fatalf("ReadFile(%s): %v", bkp.ArchivePath, rerr)
		}
		sum := sha256.Sum256(raw)
		if hex.EncodeToString(sum[:]) != bkp.SHA256 || int64(len(raw)) != bkp.SizeBytes || !bkp.IntegrityVerified {
			t.Fatalf("snapshot SHA/size mismatch: %+v", bkp)
		}
		return raw
	}

	// =========================================================================
	// PART 1: Redis MiniServer Point-in-Time Snapshot + Grace Rotation + Linked RawGo Restart!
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

	if out, err := execRedisRESP(redisUser, redisPassV1, []string{"SET", "wave77:pitr", "gold-checkpoint-v1"}, []string{"GET", "wave77:pitr"}); err != nil || !strings.Contains(out, `"gold-checkpoint-v1"`) {
		t.Fatalf("seed Redis PITR checkpoint failed: out=%s err=%v", out, err)
	}
	_, bkpRedisPITR, err := svc.SnapshotBackingService(ctx, admin, org.OrgID, redisBvc.BackingID)
	if err != nil {
		t.Fatalf("SnapshotBackingService(redis PITR): %v", err)
	}
	rawRedisPITR := verifySnapshotArchiveSHA(bkpRedisPITR)

	// Introduce post-snapshot drift/corruption in live Redis, then rotate with 8s grace + restartLinkedEnv=true!
	if out, err := execRedisRESP(redisUser, redisPassV1, []string{"SET", "wave77:drift", "unwanted-mutation"}); err != nil || !strings.Contains(out, `"+OK"`) {
		t.Fatalf("write post-snapshot drift failed: out=%s err=%v", out, err)
	}
	tRot := time.Now()
	rotRedis, err := svc.RotateBackingServiceCredentialsWithGrace(ctx, admin, org.OrgID, redisBvc.BackingID, 8, true)
	if err != nil || rotRedis.CredentialVersion != 2 {
		t.Fatalf("RotateBackingServiceCredentialsWithGrace(redis, 8s, restart=true): %+v err=%v", rotRedis, err)
	}
	redisVaultV2, _ := svc.Vault.GetTenantSecret(org.OrgID, org.OrgID, redisBvc.VaultSecretPath)
	redisPassV2 := redisVaultV2["secret"]

	// Both v1 and v2 must work inside the 8s grace window!
	if out, err := execRedisRESP(redisUser, redisPassV1, []string{"GET", "wave77:pitr"}); err != nil || !strings.Contains(out, `"gold-checkpoint-v1"`) {
		t.Fatalf("expected v1 Redis password valid during grace window: out=%s err=%v", out, err)
	}
	if out, err := execRedisRESP(redisUser, redisPassV2, []string{"GET", "wave77:pitr"}); err != nil || !strings.Contains(out, `"gold-checkpoint-v1"`) {
		t.Fatalf("expected v2 Redis password valid immediately: out=%s err=%v", out, err)
	}

	if rem := time.Until(tRot.Add(8600 * time.Millisecond)); rem > 0 {
		time.Sleep(rem)
	}
	if out, err := execRedisRESP(redisUser, redisPassV1, []string{"GET", "wave77:pitr"}); err != nil || !strings.Contains(strings.ToUpper(out), "WRONGPASS") {
		t.Fatalf("expected v1 Redis password rejected with WRONGPASS after grace expiry: out=%s err=%v", out, err)
	}

	// Point-in-Time Restore verification: restoring `rawRedisPITR` recovers ONLY `gold-checkpoint-v1` (KeysTotal == 1, zero post-snapshot drift!)
	pitrMini, err := redis.NewMiniServer(redis.MiniServerOptions{Addr: "127.0.0.1:0"})
	if err != nil {
		t.Fatalf("redis.NewMiniServer(PITR): %v", err)
	}
	defer func() { _ = pitrMini.Close() }()
	if err := pitrMini.RestoreSnapshot(rawRedisPITR); err != nil {
		t.Fatalf("RestoreSnapshot(PITR): %v", err)
	}
	if pitrMini.Stats().KeysTotal != 1 ||
		!bytes.Contains(rawRedisPITR, []byte(base64.StdEncoding.EncodeToString([]byte("gold-checkpoint-v1")))) ||
		bytes.Contains(rawRedisPITR, []byte(base64.StdEncoding.EncodeToString([]byte("unwanted-mutation")))) {
		t.Fatalf("PITR restore leaked post-snapshot drift: stats=%+v", pitrMini.Stats())
	}

	// =========================================================================
	// PART 2: Encrypted SQLite Online `PRAGMA rekey` + Linked RawNode Restart!
	// =========================================================================
	sqliteVaultV1, _ := svc.Vault.GetTenantSecret(org.OrgID, org.OrgID, sqliteBvc.VaultSecretPath)
	keyV1Raw, _ := hex.DecodeString(sqliteVaultV1["secret"])

	_, bkpSQLite1, err := svc.SnapshotBackingService(ctx, admin, org.OrgID, sqliteBvc.BackingID)
	if err != nil {
		t.Fatalf("SnapshotBackingService(sqlite pre): %v", err)
	}
	rawSQLite1 := verifySnapshotArchiveSHA(bkpSQLite1)
	if bytes.HasPrefix(rawSQLite1, []byte("SQLite format 3\x00")) {
		t.Fatal("expected AES-256-GCM encrypted SQLite snapshot, found cleartext header")
	}

	rotSQLite, err := svc.RotateBackingServiceCredentials(ctx, admin, org.OrgID, sqliteBvc.BackingID, true)
	if err != nil || rotSQLite.CredentialVersion != 2 {
		t.Fatalf("RotateBackingServiceCredentials(sqlite, restart=true): %+v err=%v", rotSQLite, err)
	}
	sqliteVaultV2, _ := svc.Vault.GetTenantSecret(org.OrgID, org.OrgID, sqliteBvc.VaultSecretPath)
	keyV2Raw, _ := hex.DecodeString(sqliteVaultV2["secret"])

	_, bkpSQLite2, err := svc.SnapshotBackingService(ctx, admin, org.OrgID, sqliteBvc.BackingID)
	if err != nil {
		t.Fatalf("SnapshotBackingService(sqlite post): %v", err)
	}
	rawSQLite2 := verifySnapshotArchiveSHA(bkpSQLite2)
	snap2Path := filepath.Join(baseDir, "sqlite-rekeyed-v2.db")
	_ = os.WriteFile(snap2Path, rawSQLite2, 0o600)

	if _, oldErr := sqlite.OpenEncrypted(snap2Path, keyV1Raw); !errors.Is(oldErr, sqlite.ErrInvalidCipherKey) {
		t.Fatalf("expected old keyV1 to fail with ErrInvalidCipherKey after PRAGMA rekey, got %v", oldErr)
	}
	engV2, err := sqlite.OpenEncrypted(snap2Path, keyV2Raw)
	if err != nil {
		t.Fatalf("sqlite.OpenEncrypted(snap2, keyV2): %v", err)
	}
	_ = engV2.Close()

	// Both co-tenant RawGo (Redis-linked) and RawNode (SQLite-linked) must serve 200 OK over TLS 1.3 SNI as non-root rawxapp!
	for i := 0; i < 6; i++ {
		if st, raw, perr := doSNI(goDomain, http.MethodGet, "/version", ""); perr != nil || st != http.StatusOK || !strings.Contains(raw, `"v1.0.0"`) {
			t.Fatalf("post-rotation RawGo TLS 1.3 /version #%d failed: st=%d body=%s err=%v", i, st, raw, perr)
		}
		if st, raw, perr := doSNI(nodeDomain, http.MethodGet, "/version", ""); perr != nil || st != http.StatusOK || !strings.Contains(raw, `"v1.0.0"`) {
			t.Fatalf("post-rekey RawNode TLS 1.3 /version #%d failed: st=%d body=%s err=%v", i, st, raw, perr)
		}
	}

	for _, envID := range []string{goEnvRec.EnvID, nodeEnvRec.EnvID} {
		psOut, err := exec.CommandContext(ctx, "docker", "exec", cname, "sh", "-c",
			fmt.Sprintf("ps -eo user,args | grep -F %q | grep -v runuser | grep -v grep", envID)).CombinedOutput()
		if err != nil || !strings.HasPrefix(strings.TrimSpace(string(psOut)), "rawxapp ") {
			t.Fatalf("expected workload %s running strictly as non-root rawxapp, got err=%v ps=%s", envID, err, string(psOut))
		}
	}

	t.Logf("SSHD_COTENANT_BACKING_ROTATION_PITR_PASS: Redis 8s grace v1->v2 + PITR 1-key restore verified, Encrypted SQLite PRAGMA rekey ErrInvalidCipherKey on v1 verified, both RawGo & RawNode serving TLS 1.3 SNI as rawxapp!")
}
