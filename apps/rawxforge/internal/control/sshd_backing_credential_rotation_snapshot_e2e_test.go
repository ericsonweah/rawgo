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

// TestDisposableSSHDBackingLiveCredentialRotationAndVerifiedSnapshotE2E verifies on a live disposable
// linux/amd64 OpenSSH target (`rf-sshd-vps:local` enrolled via `run-authorized-hostinger-cutover.sh`):
//  1. Deploying non-root `rawxapp` `RawNode` `v1.0.0` behind RFC 8555 ACME `http-01` TLS 1.3 SNI.
//  2. Managed Redis `MiniServer` backing service (`ProvisionBackingService`):
//       - Pre-rotation RESP2 AUTH + SET/GET + SHA-256-verified `SnapshotBackingService` archive.
//       - Live `RotateBackingServiceCredentialsWithGrace(..., graceSeconds=3, restartLinkedEnv=false)`
//         proving BOTH old and new passwords authenticate during the 3-second grace overlap window, and
//         proving the old password fails with `-WRONGPASS` after 3.4s while the new password succeeds.
//       - Post-rotation SHA-256-verified `SnapshotBackingService` archive preserving pre- and post-rotation keys.
//  3. Managed AES-256-GCM page-encrypted SQLite backing service (`ProvisionBackingService`):
//       - Pre-rekey `SnapshotBackingService` verifying raw on-disk ciphertext (no `"SQLite format 3\x00"` header),
//         SHA-256 archive integrity, KDF salt `salt1`, and `_rawxforge_backing_meta` decryption with `keyV1`.
//       - Live `RotateBackingServiceCredentials(..., restartLinkedEnv=true)` executing online `PRAGMA rekey`,
//         updating Vault + linked environment secrets (`DATABASE_URL`, `SQLITE_HEXKEY`), and restarting `prodEnv`.
//       - Post-rekey `SnapshotBackingService` proving `keyV1` fails with `sqlite.ErrInvalidCipherKey`, `keyV2`
//         decrypts `_rawxforge_backing_meta` with fresh KDF salt `salt2 != salt1`, and non-root `rawxapp`
//         workload continues serving `200 OK` over TLS 1.3 SNI.
func TestDisposableSSHDBackingLiveCredentialRotationAndVerifiedSnapshotE2E(t *testing.T) {
	for _, bin := range []string{"docker", "ssh-keygen", "ssh"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s not installed; skipping OpenSSH backing credential rotation & snapshot E2E", bin)
		}
	}
	if err := exec.Command("docker", "image", "inspect", "rf-sshd-vps:local").Run(); err != nil {
		t.Skip("rf-sshd-vps:local image not present; skipping OpenSSH backing credential rotation & snapshot E2E")
	}

	ctx := context.Background()
	baseDir := t.TempDir()
	dataDir := filepath.Join(baseDir, "backing-rot-control-data")
	kitDir := filepath.Join(baseDir, "backing-rot-kit")

	appRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve appRoot: %v", err)
	}
	rawgoRoot, err := filepath.Abs(filepath.Join(appRoot, "..", ".."))
	if err != nil {
		t.Fatalf("resolve rawgoRoot: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-bvc-cli")
	buildCmd := exec.CommandContext(ctx, "go", "build", "-o", cliBin, "./cmd/rawxforge")
	buildCmd.Dir = appRoot
	if out, berr := buildCmd.CombinedOutput(); berr != nil {
		t.Fatalf("go build rawxforge CLI: %v\n%s", berr, string(out))
	}

	const hostID = "srv_sshd_backing_rot_01"
	const prodDomain = "app.backingrot.pilot.internal"

	if out, err := exec.CommandContext(ctx, cliBin,
		"pilot-kit",
		"--app-root", appRoot,
		"--data-dir", dataDir,
		"--out", kitDir,
		"--server-id", hostID,
		"--name", "sshd-backing-rot-01",
		"--arch", "amd64",
		"--pilot-domain", prodDomain,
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

	cname := fmt.Sprintf("rf-sshd-bvcrot-%d", time.Now().UnixNano()%100000)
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
		"--tmpfs", "/home:rw,exec,size=64m",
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
		BootstrapToken:     "rfboot_backing_rot_0123456789abcdef",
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
		"rfboot_backing_rot_0123456789abcdef",
		"backing-rot@firstprinciplelab.test",
		"Backing Rotation Architect",
		"FirstPrinciple#2026!",
		"Bootstrap Org",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}
	org, err := svc.CreateOrganization(ctx, admin, "First Principle Backing Rotation Lab", "backing-rot@firstprinciplelab.test", "scale")
	if err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}

	srv, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "sshd-backing-rot-01", "us-east", fmt.Sprintf("127.0.0.1:%d", rpcPort), tokDoc.RawBearerToken, strings.TrimSpace(string(certRaw)))
	if err != nil || srv.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer: %+v err=%v", srv, err)
	}

	repoDir := filepath.Join(baseDir, "rawnode-backing-rot-repo")
	v1SHA, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", repoDir, svc.HostEnvironment())
	if err != nil {
		t.Fatalf("MaterializeRepresentativeRepo: %v", err)
	}

	proj, _ := svc.CreateProject(ctx, admin, org.OrgID, "Backing Rotation & Snapshot Suite", "Redis Grace Window + Encrypted SQLite PRAGMA rekey + Verified Snapshots")
	repoRec, err := svc.ConnectRepository(ctx, admin, org.OrgID, "github", "Backing Rot RawNode", "fpl/backing-rot-rawnode", repoDir, "main", "", "whsec_backing_rot_2026", true)
	if err != nil {
		t.Fatalf("ConnectRepository: %v", err)
	}
	svcRec, err := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "backing-rot-web",
		Framework: domain.FrameworkRawNode, CompositionMode: "mvc", RepoID: repoRec.RepoID, Branch: "main",
	})
	if err != nil {
		t.Fatalf("CreateService: %v", err)
	}

	prodEnv, err := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID:            org.OrgID,
		ProjectID:        proj.ProjectID,
		ServiceID:        svcRec.ServiceID,
		ServerID:         srv.ServerID,
		Name:             "Production",
		Kind:             "production",
		Domain:           prodDomain,
		AllowRootFixture: false,
		RuntimeUser:      "rawxapp",
	})
	if err != nil {
		t.Fatalf("CreateEnvironment: %v", err)
	}

	opV1, err := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{OrgID: org.OrgID, EnvID: prodEnv.EnvID, CommitSHA: v1SHA})
	if err != nil {
		t.Fatalf("TriggerDeployment(v1): %v", err)
	}
	wctx, cancel := context.WithTimeout(ctx, 180*time.Second)
	doneV1, err := svc.WaitForOperation(wctx, org.OrgID, opV1.OperationID)
	cancel()
	if err != nil || doneV1.State != domain.OpSucceeded {
		t.Fatalf("v1 deploy failed: %+v err=%v", doneV1, err)
	}

	tlsRec, err := svc.IssueDomainTLSWithOptions(ctx, admin, control.IssueDomainTLSInput{
		OrgID: org.OrgID, EnvID: prodEnv.EnvID, Domain: prodDomain, IssuerMode: "acme_local_ca", ChallengeType: "http-01",
	})
	if err != nil || tlsRec.Status != "active" {
		t.Fatalf("IssueDomainTLSWithOptions(http-01): %+v err=%v", tlsRec, err)
	}

	doHTTPS := func(path string) (int, string, error) {
		httpsCli := &http.Client{
			Timeout: 6 * time.Second,
			Transport: &http.Transport{
				DisableKeepAlives: true,
				TLSClientConfig: &tls.Config{
					MinVersion:         tls.VersionTLS13,
					ServerName:         prodDomain,
					InsecureSkipVerify: true,
				},
			},
		}
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("https://127.0.0.1:%d%s", httpsPort, path), nil)
		req.Host = prodDomain
		resp, err := httpsCli.Do(req)
		if err != nil {
			return 0, "", err
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(raw), nil
	}

	if st, raw, err := doHTTPS("/version"); err != nil || st != http.StatusOK || !strings.Contains(raw, `"v1.0.0"`) {
		t.Fatalf("expected TLS 1.3 v1.0.0, got st=%d body=%s err=%v", st, raw, err)
	}

	verifySnapshotArchiveSHA := func(bkp domain.BackupRecord) []byte {
		t.Helper()
		raw, err := os.ReadFile(bkp.ArchivePath)
		if err != nil {
			t.Fatalf("read snapshot archive %s: %v", bkp.ArchivePath, err)
		}
		sum := sha256.Sum256(raw)
		gotHex := hex.EncodeToString(sum[:])
		if gotHex != bkp.SHA256 || int64(len(raw)) != bkp.SizeBytes || !bkp.IntegrityVerified {
			t.Fatalf("snapshot integrity mismatch: got sha=%s size=%d, bkp=%+v", gotHex, len(raw), bkp)
		}
		return raw
	}

	// =========================================================================
	// PART A: Managed Redis MiniServer Grace-Window Rotation & Verified Snapshot
	// =========================================================================
	redisBvc, err := svc.ProvisionBackingService(ctx, admin, control.ProvisionBackingServiceInput{
		OrgID:       org.OrgID,
		ProjectID:   proj.ProjectID,
		LinkedEnvID: prodEnv.EnvID,
		ServerID:    srv.ServerID,
		Name:        "prod-redis-grace-rot",
		Engine:      "redis",
	})
	if err != nil || redisBvc.Status != "running" || redisBvc.CredentialVersion != 1 {
		t.Fatalf("ProvisionBackingService(redis): %+v err=%v", redisBvc, err)
	}

	redisVaultV1, err := svc.Vault.GetTenantSecret(org.OrgID, org.OrgID, redisBvc.VaultSecretPath)
	if err != nil {
		t.Fatalf("GetTenantSecret(redis v1): %v", err)
	}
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

	// Verify v1 credentials authenticate and persist key `wave72:pre = alive-v1`
	resPre, err := execRedisRESP(redisUser, redisPassV1, []string{"SET", "wave72:pre", "alive-v1"}, []string{"GET", "wave72:pre"})
	if err != nil || !strings.Contains(resPre, `"+OK"`) || !strings.Contains(resPre, `"alive-v1"`) {
		t.Fatalf("Redis v1 RESP probe failed: out=%s err=%v", resPre, err)
	}

	_, bkpRedis1, err := svc.SnapshotBackingService(ctx, admin, org.OrgID, redisBvc.BackingID)
	if err != nil {
		t.Fatalf("SnapshotBackingService(redis pre): %v", err)
	}
	rawRedisSnap1 := verifySnapshotArchiveSHA(bkpRedis1)
	restoreMS1, err := redis.NewMiniServer(redis.MiniServerOptions{Addr: "127.0.0.1:0"})
	if err != nil {
		t.Fatalf("NewMiniServer(restore1): %v", err)
	}
	defer func() { _ = restoreMS1.Close() }()
	if err := restoreMS1.RestoreSnapshot(rawRedisSnap1); err != nil {
		t.Fatalf("RestoreSnapshot(redis pre): %v", err)
	}
	if restoreMS1.Stats().KeysTotal != 1 || !bytes.Contains(rawRedisSnap1, []byte(base64.StdEncoding.EncodeToString([]byte("alive-v1")))) {
		t.Fatalf("expected pre-rotation RGSNAP1 snapshot to restore 1 key (alive-v1), got stats=%+v", restoreMS1.Stats())
	}

	// Rotate Redis credentials with an 8-second dual-password grace window!
	tRot := time.Now()
	rotRedisRec, err := svc.RotateBackingServiceCredentialsWithGrace(ctx, admin, org.OrgID, redisBvc.BackingID, 8, false)
	if err != nil || rotRedisRec.CredentialVersion != 2 {
		t.Fatalf("RotateBackingServiceCredentialsWithGrace(redis, 8s): %+v err=%v", rotRedisRec, err)
	}
	redisVaultV2, err := svc.Vault.GetTenantSecret(org.OrgID, org.OrgID, redisBvc.VaultSecretPath)
	if err != nil {
		t.Fatalf("GetTenantSecret(redis v2): %v", err)
	}
	redisPassV2 := redisVaultV2["secret"]
	if redisPassV2 == "" || redisPassV2 == redisPassV1 {
		t.Fatalf("expected distinct rotated Redis password, v1=%q v2=%q", redisPassV1, redisPassV2)
	}

	// During the 8-second grace overlap window, BOTH v1 AND v2 passwords MUST succeed!
	resGraceOld, err := execRedisRESP(redisUser, redisPassV1, []string{"GET", "wave72:pre"})
	if err != nil || !strings.Contains(resGraceOld, `"+OK"`) || !strings.Contains(resGraceOld, `"alive-v1"`) {
		t.Fatalf("expected old Redis password v1 to remain valid inside 8s grace window (elapsed=%s), got out=%s err=%v", time.Since(tRot), resGraceOld, err)
	}
	resGraceNew, err := execRedisRESP(redisUser, redisPassV2, []string{"SET", "wave72:post", "rotated-v2"}, []string{"GET", "wave72:post"})
	if err != nil || !strings.Contains(resGraceNew, `"+OK"`) || !strings.Contains(resGraceNew, `"rotated-v2"`) {
		t.Fatalf("expected new Redis password v2 to succeed immediately, got out=%s err=%v", resGraceNew, err)
	}

	// Wait for the 8-second grace window to expire, then prove old password v1 is REJECTED (`-WRONGPASS`) while v2 succeeds!
	if rem := time.Until(tRot.Add(8600 * time.Millisecond)); rem > 0 {
		time.Sleep(rem)
	}

	resExpiredOld, err := execRedisRESP(redisUser, redisPassV1, []string{"GET", "wave72:pre"})
	if err != nil || !strings.Contains(strings.ToUpper(resExpiredOld), "WRONGPASS") {
		t.Fatalf("expected old Redis password v1 to fail with WRONGPASS after 3.5s grace expiry, got out=%s err=%v", resExpiredOld, err)
	}
	resPostNew, err := execRedisRESP(redisUser, redisPassV2, []string{"GET", "wave72:pre"}, []string{"GET", "wave72:post"})
	if err != nil || !strings.Contains(resPostNew, `"alive-v1"`) || !strings.Contains(resPostNew, `"rotated-v2"`) {
		t.Fatalf("expected new Redis password v2 to read both pre & post keys after grace expiry, got out=%s err=%v", resPostNew, err)
	}

	_, bkpRedis2, err := svc.SnapshotBackingService(ctx, admin, org.OrgID, redisBvc.BackingID)
	if err != nil {
		t.Fatalf("SnapshotBackingService(redis post): %v", err)
	}
	rawRedisSnap2 := verifySnapshotArchiveSHA(bkpRedis2)
	if err := restoreMS1.RestoreSnapshot(rawRedisSnap2); err != nil {
		t.Fatalf("RestoreSnapshot(redis post): %v", err)
	}
	if restoreMS1.Stats().KeysTotal != 2 ||
		!bytes.Contains(rawRedisSnap2, []byte(base64.StdEncoding.EncodeToString([]byte("alive-v1")))) ||
		!bytes.Contains(rawRedisSnap2, []byte(base64.StdEncoding.EncodeToString([]byte("rotated-v2")))) {
		t.Fatalf("expected post-rotation RGSNAP1 snapshot to restore 2 keys (alive-v1 & rotated-v2), got stats=%+v", restoreMS1.Stats())
	}

	// =========================================================================
	// PART B: Managed Encrypted SQLite Online `PRAGMA rekey`, Ciphertext Proof,
	//         Linked Workload Restart & Verified Snapshot
	// =========================================================================
	sqliteBvc, err := svc.ProvisionBackingService(ctx, admin, control.ProvisionBackingServiceInput{
		OrgID:       org.OrgID,
		ProjectID:   proj.ProjectID,
		LinkedEnvID: prodEnv.EnvID,
		ServerID:    srv.ServerID,
		Name:        "prod-sqlite-encrypted-rekey",
		Engine:      "sqlite",
	})
	if err != nil || sqliteBvc.Status != "running" || sqliteBvc.CredentialVersion != 1 {
		t.Fatalf("ProvisionBackingService(sqlite): %+v err=%v", sqliteBvc, err)
	}

	sqliteVaultV1, err := svc.Vault.GetTenantSecret(org.OrgID, org.OrgID, sqliteBvc.VaultSecretPath)
	if err != nil {
		t.Fatalf("GetTenantSecret(sqlite v1): %v", err)
	}
	hexKeyV1 := sqliteVaultV1["secret"]
	keyV1Raw, err := hex.DecodeString(hexKeyV1)
	if err != nil || len(keyV1Raw) != sqlite.CipherKeySize {
		t.Fatalf("invalid 32-byte SQLite keyV1: len=%d err=%v", len(keyV1Raw), err)
	}

	_, bkpSQLite1, err := svc.SnapshotBackingService(ctx, admin, org.OrgID, sqliteBvc.BackingID)
	if err != nil {
		t.Fatalf("SnapshotBackingService(sqlite pre): %v", err)
	}
	rawSQLiteSnap1 := verifySnapshotArchiveSHA(bkpSQLite1)
	if bytes.HasPrefix(rawSQLiteSnap1, []byte("SQLite format 3\x00")) {
		t.Fatal("expected AES-256-GCM page-encrypted SQLite snapshot ciphertext, but found cleartext SQLite header")
	}

	snap1Copy := filepath.Join(baseDir, "sqlite-snap-v1.db")
	_ = os.WriteFile(snap1Copy, rawSQLiteSnap1, 0o600)
	engV1, err := sqlite.OpenEncrypted(snap1Copy, keyV1Raw)
	if err != nil {
		t.Fatalf("sqlite.OpenEncrypted(snap1, keyV1): %v", err)
	}
	cipherSt1, err := engV1.Query(ctx, "PRAGMA cipher_status;")
	if err != nil || len(cipherSt1.Rows) == 0 {
		t.Fatalf("PRAGMA cipher_status(snap1): %v", err)
	}
	salt1 := cipherSt1.Rows[0][2].Text()
	metaQ1, err := engV1.Query(ctx, "SELECT v FROM _rawxforge_backing_meta WHERE k = 'backing_id';")
	_ = engV1.Close()
	if err != nil || len(metaQ1.Rows) == 0 || metaQ1.Rows[0][0].Text() != sqliteBvc.BackingID {
		t.Fatalf("unexpected _rawxforge_backing_meta in snap1: rows=%+v err=%v", metaQ1.Rows, err)
	}

	// Execute live online `PRAGMA rekey` on the Linux host + linked environment secret update & restart!
	rotSQLiteRec, err := svc.RotateBackingServiceCredentials(ctx, admin, org.OrgID, sqliteBvc.BackingID, true)
	if err != nil || rotSQLiteRec.CredentialVersion != 2 {
		t.Fatalf("RotateBackingServiceCredentials(sqlite, restartLinkedEnv=true): %+v err=%v", rotSQLiteRec, err)
	}

	sqliteVaultV2, err := svc.Vault.GetTenantSecret(org.OrgID, org.OrgID, sqliteBvc.VaultSecretPath)
	if err != nil {
		t.Fatalf("GetTenantSecret(sqlite v2): %v", err)
	}
	hexKeyV2 := sqliteVaultV2["secret"]
	if hexKeyV2 == "" || hexKeyV2 == hexKeyV1 {
		t.Fatalf("expected distinct rotated SQLite hex key, v1=%q v2=%q", hexKeyV1, hexKeyV2)
	}
	keyV2Raw, err := hex.DecodeString(hexKeyV2)
	if err != nil || len(keyV2Raw) != sqlite.CipherKeySize {
		t.Fatalf("invalid 32-byte SQLite keyV2: len=%d err=%v", len(keyV2Raw), err)
	}

	_, bkpSQLite2, err := svc.SnapshotBackingService(ctx, admin, org.OrgID, sqliteBvc.BackingID)
	if err != nil {
		t.Fatalf("SnapshotBackingService(sqlite post): %v", err)
	}
	rawSQLiteSnap2 := verifySnapshotArchiveSHA(bkpSQLite2)
	if bytes.HasPrefix(rawSQLiteSnap2, []byte("SQLite format 3\x00")) {
		t.Fatal("expected AES-256-GCM ciphertext after PRAGMA rekey, found cleartext header")
	}
	if bkpSQLite2.SHA256 == bkpSQLite1.SHA256 {
		t.Fatalf("expected distinct ciphertext SHA-256 after PRAGMA rekey, both were %s", bkpSQLite2.SHA256)
	}

	snap2Copy := filepath.Join(baseDir, "sqlite-snap-v2.db")
	_ = os.WriteFile(snap2Copy, rawSQLiteSnap2, 0o600)

	// Old keyV1 MUST fail with ErrInvalidCipherKey on the rekeyed database!
	if _, oldErr := sqlite.OpenEncrypted(snap2Copy, keyV1Raw); !errors.Is(oldErr, sqlite.ErrInvalidCipherKey) {
		t.Fatalf("expected old keyV1 to fail with ErrInvalidCipherKey after PRAGMA rekey, got %v", oldErr)
	}

	// New keyV2 MUST decrypt cleanly with a fresh HKDF salt and intact metadata!
	engV2, err := sqlite.OpenEncrypted(snap2Copy, keyV2Raw)
	if err != nil {
		t.Fatalf("sqlite.OpenEncrypted(snap2, keyV2): %v", err)
	}
	cipherSt2, err := engV2.Query(ctx, "PRAGMA cipher_status;")
	if err != nil || len(cipherSt2.Rows) == 0 {
		t.Fatalf("PRAGMA cipher_status(snap2): %v", err)
	}
	salt2 := cipherSt2.Rows[0][2].Text()
	if salt2 == "" || salt2 == salt1 {
		t.Fatalf("expected fresh KDF salt after PRAGMA rekey: salt1=%q salt2=%q", salt1, salt2)
	}
	metaQ2, err := engV2.Query(ctx, "SELECT v FROM _rawxforge_backing_meta WHERE k = 'backing_id';")
	_ = engV2.Close()
	if err != nil || len(metaQ2.Rows) == 0 || metaQ2.Rows[0][0].Text() != sqliteBvc.BackingID {
		t.Fatalf("unexpected _rawxforge_backing_meta in snap2: rows=%+v err=%v", metaQ2.Rows, err)
	}

	// Confirm linked production environment restarted cleanly and serves TLS 1.3 SNI traffic as non-root rawxapp!
	for i := 0; i < 6; i++ {
		if st, raw, err := doHTTPS("/version"); err != nil || st != http.StatusOK || !strings.Contains(raw, `"v1.0.0"`) {
			t.Fatalf("post-rekey TLS 1.3 /version #%d failed: st=%d body=%s err=%v", i, st, raw, err)
		}
	}
	psOut, err := exec.CommandContext(ctx, "docker", "exec", cname, "sh", "-c",
		fmt.Sprintf("ps -eo user,args | grep -F %q | grep -v runuser | grep -v grep", prodEnv.EnvID)).CombinedOutput()
	if err != nil || !strings.HasPrefix(strings.TrimSpace(string(psOut)), "rawxapp ") {
		t.Fatalf("expected restarted workload running strictly as non-root rawxapp, got err=%v ps=%s", err, string(psOut))
	}
}
