package control_test

import (
	"bytes"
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
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/control"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/profiles"
)

func TestDisposableSSHDPolyglotFourFrameworkNexosRawNodeRawGoRawPressMariaDB(t *testing.T) {
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("docker not installed; skipping disposable OpenSSH 4-framework polyglot E2E")
	}
	if _, err := exec.LookPath("ssh-keygen"); err != nil {
		t.Skip("ssh-keygen not installed; skipping disposable OpenSSH 4-framework polyglot E2E")
	}
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("ssh client not installed; skipping disposable OpenSSH 4-framework polyglot E2E")
	}
	if err := exec.Command("docker", "image", "inspect", "rf-sshd-vps:local").Run(); err != nil {
		t.Skip("rf-sshd-vps:local image not present; skipping disposable OpenSSH 4-framework polyglot E2E")
	}
	if err := exec.Command("docker", "image", "inspect", "rawpress-forge-linux-target:local").Run(); err != nil {
		t.Skip("rawpress-forge-linux-target:local image not present; skipping disposable OpenSSH 4-framework polyglot E2E")
	}

	ctx := context.Background()
	baseDir := t.TempDir()
	dataDir := filepath.Join(baseDir, "control-data")
	kitSSHD := filepath.Join(baseDir, "polyglot-sshd-kit")
	kitMaria := filepath.Join(baseDir, "polyglot-mariadb-kit")

	appRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve appRoot: %v", err)
	}
	rawgoRoot, err := filepath.Abs(filepath.Join(appRoot, "..", ".."))
	if err != nil {
		t.Fatalf("resolve rawgoRoot: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-polyglot-cli")
	buildCmd := exec.CommandContext(ctx, "go", "build", "-o", cliBin, "./cmd/rawxforge")
	buildCmd.Dir = appRoot
	if out, berr := buildCmd.CombinedOutput(); berr != nil {
		t.Fatalf("go build rawxforge CLI: %v\n%s", berr, string(out))
	}

	// Generate pilot-kits sharing control-plane DataDir so both Linux hosts trust the same Ed25519 builder key!
	for _, k := range []struct {
		dir  string
		id   string
		name string
	}{
		{kitSSHD, "srv_sshd_polyglot_app_01", "sshd-polyglot-app-01"},
		{kitMaria, "srv_linux_polyglot_db_02", "linux-polyglot-mariadb-02"},
	} {
		if out, err := exec.CommandContext(ctx, cliBin,
			"pilot-kit",
			"--app-root", appRoot,
			"--data-dir", dataDir,
			"--out", k.dir,
			"--server-id", k.id,
			"--name", k.name,
			"--arch", "amd64",
			"--pilot-domain", "polyglot.pilot.firstprinciplelab.internal",
			"--rpc-port", "9443",
			"--http-port", "80",
			"--https-port", "443",
		).CombinedOutput(); err != nil {
			t.Fatalf("pilot-kit(%s) failed: %v\n%s", k.name, err, string(out))
		}
		pfOut, err := exec.CommandContext(ctx, cliBin, "pilot-preflight", "--kit", k.dir).CombinedOutput()
		if err != nil || !strings.Contains(string(pfOut), `"ok": true`) {
			t.Fatalf("pilot-preflight(%s) failed: err=%v out=%s", k.name, err, string(pfOut))
		}
	}

	// 1. Host 1 (`rf-sshd-vps:local`): Real OpenSSH (`/usr/sbin/sshd`) cutover for NexosJs + RawNode + RawGo!
	sshDir := filepath.Join(baseDir, "ephemeral-ssh")
	_ = os.MkdirAll(sshDir, 0o700)
	keyPath := filepath.Join(sshDir, "id_ed25519")
	if out, err := exec.Command("ssh-keygen", "-t", "ed25519", "-N", "", "-f", keyPath, "-q").CombinedOutput(); err != nil {
		t.Fatalf("ssh-keygen: %v (%s)", err, string(out))
	}
	pubKeyBytes, _ := os.ReadFile(keyPath + ".pub")
	knownHostsPath := filepath.Join(sshDir, "known_hosts")

	cnameSSHD := fmt.Sprintf("rf-sshd-polyglot-%d", time.Now().UnixNano()%100000)
	sshPort := reserveFreeLocalTCPPort(t)
	rpcPort1 := reserveFreeLocalTCPPort(t)
	httpPort1 := reserveFreeLocalTCPPort(t)
	httpsPort1 := reserveFreeLocalTCPPort(t)

	if out, err := exec.Command("docker",
		"run", "-d", "--name", cnameSSHD,
		"--tmpfs", "/var/lib/rawxforge:rw,exec,size=512m",
		"--tmpfs", "/etc/rawxforge:rw,size=8m",
		"--tmpfs", "/tmp:rw,exec,size=256m",
		"--tmpfs", "/var/log:rw,size=64m",
		"--tmpfs", "/home:rw,exec,size=64m",
		"--tmpfs", "/root:rw,exec,mode=0700,size=128m",
		"--tmpfs", "/run/sshd:rw,mode=0755,size=8m",
		"-p", fmt.Sprintf("127.0.0.1:%d:22", sshPort),
		"-p", fmt.Sprintf("127.0.0.1:%d:9443", rpcPort1),
		"-p", fmt.Sprintf("127.0.0.1:%d:80", httpPort1),
		"-p", fmt.Sprintf("127.0.0.1:%d:443", httpsPort1),
		"rf-sshd-vps:local",
		"/usr/sbin/sshd", "-D", "-e",
		"-o", "PermitRootLogin=prohibit-password",
		"-o", "PubkeyAuthentication=yes",
		"-o", "PasswordAuthentication=no",
	).CombinedOutput(); err != nil {
		t.Fatalf("docker run %s: %v (%s)", cnameSSHD, err, string(out))
	}
	t.Cleanup(func() { _ = exec.Command("docker", "rm", "-f", cnameSSHD).Run() })

	installKeyScript := fmt.Sprintf(
		"mkdir -p /root/.ssh && chmod 700 /root/.ssh && printf '%%s\\n' %q >/root/.ssh/authorized_keys && chmod 600 /root/.ssh/authorized_keys",
		strings.TrimSpace(string(pubKeyBytes)),
	)
	if out, err := exec.CommandContext(ctx, "docker", "exec", cnameSSHD, "sh", "-c", installKeyScript).CombinedOutput(); err != nil {
		t.Fatalf("install authorized_keys: %v (%s)", err, string(out))
	}
	dl := time.Now().Add(10 * time.Second)
	for time.Now().Before(dl) {
		if c, derr := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", sshPort), 300*time.Millisecond); derr == nil {
			_ = c.Close()
			break
		}
		time.Sleep(100 * time.Millisecond)
	}

	cutoverCmd := exec.CommandContext(ctx, "bash", filepath.Join(kitSSHD, "run-authorized-hostinger-cutover.sh"))
	cutoverCmd.Env = append(os.Environ(),
		"HOSTINGER_VPS_SSH=root@127.0.0.1",
		fmt.Sprintf("HOSTINGER_SSH_PORT=%d", sshPort),
		"HOSTINGER_SSH_KEY="+keyPath,
		"HOSTINGER_KNOWN_HOSTS="+knownHostsPath,
		"RAWXFORGE_AGENT_DST=/var/lib/rawxforge/bin/rawxforge-agent",
	)
	if out, err := cutoverCmd.CombinedOutput(); err != nil {
		t.Fatalf("run-authorized-hostinger-cutover.sh failed: %v\n%s", err, string(out))
	}

	// 2. Host 2 (`rawpress-forge-linux-target:local`): Private `--skip-networking` Unix-socket MariaDB + PHP 8.4 + `bootstrap.sh`!
	cnameMaria := fmt.Sprintf("rf-mariadb-polyglot-%d", time.Now().UnixNano()%100000)
	rpcPort2 := reserveFreeLocalTCPPort(t)
	httpPort2 := reserveFreeLocalTCPPort(t)
	httpsPort2 := reserveFreeLocalTCPPort(t)

	if out, err := exec.Command("docker",
		"run", "-d", "--name", cnameMaria,
		"--tmpfs", "/var/lib/rawxforge:rw,exec,size=512m",
		"--tmpfs", "/etc/rawxforge:rw,size=8m",
		"--tmpfs", "/var/lib/mysql:rw,size=256m",
		"--tmpfs", "/run/mysqld:rw,mode=0755,size=32m",
		"--tmpfs", "/tmp:rw,exec,size=256m",
		"--tmpfs", "/var/log:rw,size=64m",
		"--tmpfs", "/home:rw,exec,size=64m",
		"-p", fmt.Sprintf("127.0.0.1:%d:9443", rpcPort2),
		"-p", fmt.Sprintf("127.0.0.1:%d:80", httpPort2),
		"-p", fmt.Sprintf("127.0.0.1:%d:443", httpsPort2),
		"rawpress-forge-linux-target:local",
		"sleep", "3600",
	).CombinedOutput(); err != nil {
		t.Fatalf("docker run %s: %v (%s)", cnameMaria, err, string(out))
	}
	t.Cleanup(func() { _ = exec.Command("docker", "rm", "-f", cnameMaria).Run() })

	const dbPass = "RawPress#PolyglotSocket2026!"
	setupMaria := fmt.Sprintf(`set -eu
id -u rawxapp >/dev/null 2>&1 || useradd -m -s /bin/sh rawxapp
id -u mysql >/dev/null 2>&1 || useradd -r -M -d /var/lib/mysql -s /bin/sh mysql
mkdir -p /var/lib/mysql/mysql /run/mysqld /tmp/kit
chown -R mysql:mysql /var/lib/mysql /run/mysqld
chmod 755 /run/mysqld
{ echo "USE mysql;"; cat /usr/share/mariadb/mariadb_system_tables.sql /usr/share/mariadb/mariadb_system_tables_data.sql; } | /usr/sbin/mariadbd --no-defaults --bootstrap --user=mysql --datadir=/var/lib/mysql --basedir=/usr --innodb-log-file-size=16M --innodb-buffer-pool-size=32M >/tmp/mariadb-init.log 2>&1 || { cat /tmp/mariadb-init.log >&2; exit 1; }
nohup /usr/sbin/mariadbd --no-defaults --user=mysql --datadir=/var/lib/mysql --basedir=/usr --socket=/run/mysqld/mysqld.sock --pid-file=/run/mysqld/mysqld.pid --skip-networking --innodb-log-file-size=16M --innodb-buffer-pool-size=32M </dev/null >/var/log/mariadbd.log 2>&1 &
for i in $(seq 1 60); do
  if mariadb --no-defaults --socket=/run/mysqld/mysqld.sock -u root -e "SELECT 1" >/dev/null 2>&1; then
    break
  fi
  sleep 0.2
done
mariadb --no-defaults --socket=/run/mysqld/mysqld.sock -u root -e "SELECT 1" >/dev/null 2>&1
mariadb --no-defaults --socket=/run/mysqld/mysqld.sock -u root -e "CREATE DATABASE IF NOT EXISTS rawpress CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci; CREATE USER IF NOT EXISTS 'rawpress'@'localhost' IDENTIFIED BY '%s'; GRANT ALL PRIVILEGES ON rawpress.* TO 'rawpress'@'localhost'; FLUSH PRIVILEGES;"
runuser -u rawxapp -- env MYSQL_PWD='%s' mariadb --no-defaults --socket=/run/mysqld/mysqld.sock -u rawpress rawpress -e "SELECT 1" >/dev/null
`, dbPass, dbPass)
	if out, err := exec.CommandContext(ctx, "docker", "exec", cnameMaria, "sh", "-c", setupMaria).CombinedOutput(); err != nil {
		t.Fatalf("initialize private Unix-socket MariaDB on Host 2: %v\n%s", err, string(out))
	}

	// Stream kitMaria into cnameMaria and run bootstrap.sh!
	tarStream := exec.CommandContext(ctx, "tar", "-czf", "-", "-C", kitMaria, "rawxforge-agent-linux-amd64", "bootstrap.sh")
	tarBytes, err := tarStream.Output()
	if err != nil {
		t.Fatalf("tar kitMaria: %v", err)
	}
	bootMaria := exec.CommandContext(ctx, "docker", "exec", "-i", cnameMaria, "sh", "-c",
		"tar -xzf - -C /tmp/kit && chmod 0755 /tmp/kit/rawxforge-agent-linux-amd64 /tmp/kit/bootstrap.sh && (cd /tmp/kit && RAWXFORGE_AGENT_DST=/var/lib/rawxforge/bin/rawxforge-agent bash ./bootstrap.sh >/dev/null) && cat /var/lib/rawxforge/agent_cert.pem")
	bootMaria.Stdin = bytes.NewReader(tarBytes)
	pinnedCertMaria, err := bootMaria.CombinedOutput()
	if err != nil {
		t.Fatalf("bootstrap Host 2: %v\n%s", err, string(pinnedCertMaria))
	}

	readToken := func(dir string) string {
		raw, _ := os.ReadFile(filepath.Join(dir, "operator-enrollment-secret.json"))
		var s struct {
			RawBearerToken string `json:"raw_bearer_token"`
		}
		_ = json.Unmarshal(raw, &s)
		return s.RawBearerToken
	}
	pinnedCertSSHD, _ := os.ReadFile(filepath.Join(kitSSHD, "pinned-agent-cert.pem"))

	svc, err := control.New(control.Options{
		AppRoot:            appRoot,
		RawGoRoot:          rawgoRoot,
		DataDir:            dataDir,
		HTTPAddr:           "127.0.0.1:0",
		BootstrapToken:     "rfboot_polyglot_sshd_0123456789abcdef",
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
		"rfboot_polyglot_sshd_0123456789abcdef",
		"polyglot-ops@firstprinciplelab.test",
		"Polyglot Operator",
		"FirstPrinciple#2026!",
		"Bootstrap Org",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}
	org, err := svc.CreateOrganization(ctx, admin, "First Principle Lab Polyglot 4-Framework", "polyglot-ops@firstprinciplelab.test", "scale")
	if err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}

	srvSSHD, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "sshd-polyglot-app-01", "us-east", fmt.Sprintf("127.0.0.1:%d", rpcPort1), readToken(kitSSHD), string(pinnedCertSSHD))
	if err != nil || srvSSHD.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer(srvSSHD): srv=%+v err=%v", srvSSHD, err)
	}
	srvMaria, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "linux-polyglot-mariadb-02", "eu-central", fmt.Sprintf("127.0.0.1:%d", rpcPort2), readToken(kitMaria), string(pinnedCertMaria))
	if err != nil || srvMaria.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer(srvMaria): srv=%+v err=%v", srvMaria, err)
	}

	hostEnv := svc.HostEnvironment()
	proj, _ := svc.CreateProject(ctx, admin, org.OrgID, "Polyglot 4-Framework Qualification", "NexosJs + RawNode + RawGo + RawPress MariaDB")

	type polyglotSpec struct {
		label     string
		fw        string
		mode      string
		domain    string
		serverID  string
		httpPort  int
		httpsPort int
		envVars   map[string]string
	}
	specs := []polyglotSpec{
		{label: "nexos", fw: domain.FrameworkNexosJS, mode: "enterprise", domain: "nexos.polyglot.pilot.internal", serverID: srvSSHD.ServerID, httpPort: httpPort1, httpsPort: httpsPort1},
		{label: "rawnode", fw: domain.FrameworkRawNode, mode: "mvc", domain: "rawnode.polyglot.pilot.internal", serverID: srvSSHD.ServerID, httpPort: httpPort1, httpsPort: httpsPort1},
		{label: "rawgo", fw: domain.FrameworkRawGo, mode: "mvc", domain: "rawgo.polyglot.pilot.internal", serverID: srvSSHD.ServerID, httpPort: httpPort1, httpsPort: httpsPort1},
		{
			label:     "rawpress",
			fw:        domain.FrameworkRawPress,
			mode:      "wordpress-mariadb-bridge",
			domain:    "rawpress.polyglot.pilot.internal",
			serverID:  srvMaria.ServerID,
			httpPort:  httpPort2,
			httpsPort: httpsPort2,
			envVars: map[string]string{
				"RAWPRESS_BACKEND_MODE": "wordpress-mariadb-bridge",
				"DB_SOCKET":             "/run/mysqld/mysqld.sock",
				"DB_NAME":               "rawpress",
				"DB_USER":               "rawpress",
			},
		},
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

	var rawgoRepoDir, rawgoV1RelID string
	var rawgoEnv, rawpressEnv domain.Environment

	for _, sp := range specs {
		repoDir := filepath.Join(baseDir, "repo-"+sp.label)
		sha, merr := profiles.MaterializeRepresentativeRepo(ctx, sp.fw, sp.mode, repoDir, hostEnv)
		if merr != nil {
			t.Fatalf("MaterializeRepresentativeRepo(%s): %v", sp.label, merr)
		}
		repoRec, _ := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", "Polyglot "+sp.label, "fpl/polyglot-"+sp.label, repoDir, "main", "", "", false)
		svcRec, _ := svc.CreateService(ctx, admin, domain.Service{
			OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "polyglot-" + sp.label,
			Framework: sp.fw, CompositionMode: sp.mode, RepoID: repoRec.RepoID, Branch: "main",
		})
		envRec, cerr := svc.CreateEnvironment(ctx, admin, domain.Environment{
			OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: svcRec.ServiceID, ServerID: sp.serverID,
			Name: "Polyglot " + sp.label, Kind: "staging", Domain: sp.domain,
			AllowRootFixture: false, RuntimeUser: "rawxapp", EnvVars: sp.envVars,
		})
		if cerr != nil {
			t.Fatalf("CreateEnvironment(%s): %v", sp.label, cerr)
		}
		if sp.fw == domain.FrameworkRawPress {
			_, _ = svc.PutEnvSecret(ctx, admin, org.OrgID, envRec.EnvID, "DB_PASS", dbPass)
			_, _ = svc.PutEnvSecret(ctx, admin, org.OrgID, envRec.EnvID, "APP_SECRET", "rawpress-polyglot-secret-2026")
			rawpressEnv = envRec
		}

		op, derr := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{
			OrgID:     org.OrgID,
			EnvID:     envRec.EnvID,
			CommitSHA: sha,
		})
		if derr != nil {
			t.Fatalf("TriggerDeployment(%s): %v", sp.label, derr)
		}
		done := waitOp(op.OperationID)
		if done.State != domain.OpSucceeded {
			t.Fatalf("deploy %s failed: %+v", sp.label, done)
		}
		if sp.fw == domain.FrameworkRawGo {
			rawgoRepoDir = repoDir
			rawgoV1RelID = done.ReleaseID
			rawgoEnv = envRec
		}

		autoRenew := true
		tlsRec, terr := svc.IssueDomainTLSWithOptions(ctx, admin, control.IssueDomainTLSInput{
			OrgID: org.OrgID, EnvID: envRec.EnvID, Domain: sp.domain, IssuerMode: "acme_local_ca", ChallengeType: "dns-01", AutoRenew: &autoRenew,
		})
		if terr != nil || tlsRec.Status != "active" {
			t.Fatalf("IssueDomainTLSWithOptions(%s): %+v err=%v", sp.domain, tlsRec, terr)
		}
	}

	getHTTPS := func(httpsPort int, sniDomain, path string) string {
		t.Helper()
		httpsCli := &http.Client{
			Timeout: 8 * time.Second,
			Transport: &http.Transport{
				DisableKeepAlives: true,
				TLSClientConfig: &tls.Config{
					MinVersion:         tls.VersionTLS13,
					ServerName:         sniDomain,
					InsecureSkipVerify: true,
				},
			},
		}
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("https://127.0.0.1:%d%s", httpsPort, path), nil)
		req.Host = sniDomain
		resp, herr := httpsCli.Do(req)
		if herr != nil {
			t.Fatalf("HTTPS GET %s%s: %v", sniDomain, path, herr)
		}
		raw, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("HTTPS GET %s%s status=%d body=%s", sniDomain, path, resp.StatusCode, string(raw))
		}
		return string(raw)
	}

	// Verify all 4 polyglot workloads serve TLS 1.3 SNI concurrently and RawPress uses private Unix-socket MariaDB!
	for _, sp := range specs {
		body := getHTTPS(sp.httpsPort, sp.domain, "/healthz")
		if !strings.Contains(body, `"ok":true`) {
			t.Fatalf("expected healthy TLS 1.3 /healthz for %s, got %s", sp.label, body)
		}
		if sp.fw == domain.FrameworkRawPress {
			if !strings.Contains(body, `"db_engine":"mariadb_unix_socket"`) || !strings.Contains(body, `"skip_networking":1`) || !strings.Contains(body, `"mariadb_port":0`) {
				t.Fatalf("expected RawPress private Unix-socket MariaDB health proof, got %s", body)
			}
		}
	}

	httpCli := &http.Client{Timeout: 8 * time.Second}
	for _, item := range []struct {
		httpP  int
		httpsP int
		dom    string
		val    string
	}{
		{httpPort1, httpsPort1, "rawgo.polyglot.pilot.internal", "RawGo Native ELF64 Linux Polyglot State"},
		{httpPort2, httpsPort2, "rawpress.polyglot.pilot.internal", "RawPress Private MariaDB Socket Polyglot State"},
	} {
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, fmt.Sprintf("http://127.0.0.1:%d/items", item.httpP),
			bytes.NewBufferString(fmt.Sprintf(`{"key":"polyglot","value":%q}`, item.val)))
		req.Host = item.dom
		req.Header.Set("Content-Type", "application/json")
		resp, herr := httpCli.Do(req)
		if herr != nil || (resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK) {
			t.Fatalf("POST /items to %s: resp=%v err=%v", item.dom, resp, herr)
		}
		_ = resp.Body.Close()
		if got := getHTTPS(item.httpsP, item.dom, "/items"); !strings.Contains(got, item.val) {
			t.Fatalf("expected HTTPS /items on %s to contain %q, got %s", item.dom, item.val, got)
		}
	}

	rawgoV2SHA, err := profiles.CommitRepoReleaseVariant(ctx, domain.FrameworkRawGo, rawgoRepoDir, "v2.0.0", false, 1, 1)
	if err != nil {
		t.Fatalf("CommitRepoReleaseVariant(rawgo v2): %v", err)
	}
	opV2, _ := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{OrgID: org.OrgID, EnvID: rawgoEnv.EnvID, CommitSHA: rawgoV2SHA})
	if done := waitOp(opV2.OperationID); done.State != domain.OpSucceeded {
		t.Fatalf("RawGo v2.0.0 deploy failed: %+v", done)
	}

	rawgoBrkSHA, err := profiles.CommitRepoReleaseVariant(ctx, domain.FrameworkRawGo, rawgoRepoDir, "v3.0.0-broken", true, 1, 1)
	if err != nil {
		t.Fatalf("CommitRepoReleaseVariant(rawgo broken): %v", err)
	}
	opBrk, _ := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{OrgID: org.OrgID, EnvID: rawgoEnv.EnvID, CommitSHA: rawgoBrkSHA})
	if done := waitOp(opBrk.OperationID); done.State != domain.OpFailed {
		t.Fatalf("expected broken RawGo v3 candidate rejected before cutover, got %+v", done)
	}
	if hb := getHTTPS(httpsPort1, "rawgo.polyglot.pilot.internal", "/healthz"); !strings.Contains(hb, `"v2.0.0"`) {
		t.Fatalf("expected RawGo v2.0.0 still live after broken candidate rejection, got %s", hb)
	}

	rbOp, err := svc.TriggerRollback(ctx, admin, org.OrgID, rawgoEnv.EnvID, rawgoV1RelID)
	if err != nil {
		t.Fatalf("TriggerRollback(rawgo): %v", err)
	}
	if done := waitOp(rbOp.OperationID); done.State != domain.OpSucceeded {
		t.Fatalf("RawGo rollback failed: %+v", done)
	}
	if got := getHTTPS(httpsPort1, "rawgo.polyglot.pilot.internal", "/items"); !strings.Contains(got, "RawGo Native ELF64 Linux Polyglot State") {
		t.Fatalf("RawGo persistent state lost across rollback: %s", got)
	}

	// Capture verified Unix-socket MariaDB backup on RawPress!
	bkRP, err := svc.CreateVerifiedBackup(ctx, admin, org.OrgID, rawpressEnv.EnvID)
	if err != nil || bkRP.Engine != "mariadb_unix_socket" || !bkRP.IntegrityVerified {
		t.Fatalf("expected verified mariadb_unix_socket backup on RawPress, got %+v err=%v", bkRP, err)
	}

	t.Logf("SSHD_POLYGLOT_4_FRAMEWORK_PASS: nexos+rawnode+rawgo(OpenSSH)+rawpress(mariadb_unix_socket=%s, %dB) all serving TLS 1.3 SNI as rawxapp",
		bkRP.BackupID, bkRP.SizeBytes)
}
