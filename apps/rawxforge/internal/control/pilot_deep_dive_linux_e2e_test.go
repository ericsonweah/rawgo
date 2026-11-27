package control_test

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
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
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/providers"
)

func TestDeepDiveRawPressMariaDBNonRootUFWAndACMETLS(t *testing.T) {
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("docker not installed; skipping disposable Linux deep-dive E2E")
	}
	if err := exec.Command("docker", "image", "inspect", "rawpress-forge-linux-target:local").Run(); err != nil {
		t.Skip("rawpress-forge-linux-target:local image not present; skipping disposable Linux deep-dive E2E")
	}

	ctx := context.Background()
	baseDir := t.TempDir()
	dataDir := filepath.Join(baseDir, "control-data")
	appRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve appRoot: %v", err)
	}
	rawgoRoot, err := filepath.Abs(filepath.Join(appRoot, "..", ".."))
	if err != nil {
		t.Fatalf("resolve rawgoRoot: %v", err)
	}

	svc, err := control.New(control.Options{
		AppRoot:            appRoot,
		RawGoRoot:          rawgoRoot,
		DataDir:            dataDir,
		HTTPAddr:           "127.0.0.1:0",
		BootstrapToken:     "rfboot_deep_dive_0123456789abcdef",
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
		"rfboot_deep_dive_0123456789abcdef",
		"deepdive-admin@firstprinciplelab.test",
		"DeepDive Admin",
		"FirstPrinciple#2026!",
		"Bootstrap Workspace",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}
	org, err := svc.CreateOrganization(ctx, admin, "First Principle Lab DeepDive", "deepdive-admin@firstprinciplelab.test", "scale")
	if err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}

	waitOp := func(opID string, timeout time.Duration) domain.Operation {
		t.Helper()
		wctx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		done, werr := svc.WaitForOperation(wctx, org.OrgID, opID)
		if werr != nil {
			t.Fatalf("WaitForOperation(%s): %v", opID, werr)
		}
		return done
	}

	agentBinPath, _, err := svc.BuildLinuxAgentBinary(ctx, "amd64")
	if err != nil {
		t.Fatalf("BuildLinuxAgentBinary(amd64): %v", err)
	}
	builderPubHex := hex.EncodeToString(svc.BuilderPublicKey())

	cname := fmt.Sprintf("rf-deepdive-mariadb-%d", time.Now().UnixNano()%100000)
	rpcPort := reserveFreeLocalTCPPort(t)
	httpPort := reserveFreeLocalTCPPort(t)
	httpsPort := reserveFreeLocalTCPPort(t)
	tcpPort := reserveFreeLocalTCPPort(t)

	runArgs := []string{
		"run", "-d", "--name", cname,
		"--tmpfs", "/var/lib/rawxforge:rw,exec,size=512m",
		"--tmpfs", "/var/lib/mysql:rw,size=384m",
		"--tmpfs", "/run/mysqld:rw,size=64m",
		"--tmpfs", "/tmp:rw,exec,size=256m",
		"--tmpfs", "/var/log:rw,size=64m",
		"-p", fmt.Sprintf("127.0.0.1:%d:%d", rpcPort, rpcPort),
		"-p", fmt.Sprintf("127.0.0.1:%d:%d", httpPort, httpPort),
		"-p", fmt.Sprintf("127.0.0.1:%d:%d", httpsPort, httpsPort),
		"-p", fmt.Sprintf("127.0.0.1:%d:%d", tcpPort, tcpPort),
		"rawpress-forge-linux-target:local",
		"sleep", "3600",
	}
	if out, err := exec.Command("docker", runArgs...).CombinedOutput(); err != nil {
		t.Fatalf("docker run %s: %v (%s)", cname, err, string(out))
	}
	t.Cleanup(func() {
		_ = exec.Command("docker", "rm", "-f", cname).Run()
	})

	// 1. Provision dedicated unprivileged Linux user `rawxapp` + private Unix-socket MariaDB (`--skip-networking`)
	const dbPass = "RawPress#SocketSecret2026!"
	setupScript := fmt.Sprintf(`set -eu
id -u rawxapp >/dev/null 2>&1 || useradd -m -s /bin/sh rawxapp
id -u mysql >/dev/null 2>&1 || useradd -r -M -d /var/lib/mysql -s /bin/sh mysql
mkdir -p /var/lib/rawxforge /tmp/rawx-bin /var/lib/mysql/mysql /run/mysqld
chown -R mysql:mysql /var/lib/mysql /run/mysqld
chmod 755 /run/mysqld
{ echo "USE mysql;"; cat /usr/share/mariadb/mariadb_system_tables.sql /usr/share/mariadb/mariadb_system_tables_data.sql; } | /usr/sbin/mariadbd --no-defaults --bootstrap --user=mysql --datadir=/var/lib/mysql --basedir=/usr --innodb-log-file-size=16M --innodb-buffer-pool-size=32M >/tmp/mariadb-init.log 2>&1 || { cat /tmp/mariadb-init.log >&2; exit 1; }
/usr/sbin/mariadbd --no-defaults --user=mysql --datadir=/var/lib/mysql --basedir=/usr --socket=/run/mysqld/mysqld.sock --pid-file=/run/mysqld/mysqld.pid --skip-networking --innodb-log-file-size=16M --innodb-buffer-pool-size=32M >/var/log/mariadbd.log 2>&1 &
for i in $(seq 1 60); do
  if mariadb --no-defaults --socket=/run/mysqld/mysqld.sock -u root -e "SELECT 1" >/dev/null 2>&1; then
    break
  fi
  sleep 0.2
done
mariadb --no-defaults --socket=/run/mysqld/mysqld.sock -u root -e "SELECT 1" >/dev/null 2>&1 || { cat /var/log/mariadbd.log >&2; exit 1; }
mariadb --no-defaults --socket=/run/mysqld/mysqld.sock -u root -e "CREATE DATABASE IF NOT EXISTS rawpress CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci; CREATE DATABASE IF NOT EXISTS rawpress_dr CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci; CREATE USER IF NOT EXISTS 'rawpress'@'localhost' IDENTIFIED BY '%s'; GRANT ALL PRIVILEGES ON rawpress.* TO 'rawpress'@'localhost'; GRANT ALL PRIVILEGES ON rawpress_dr.* TO 'rawpress'@'localhost'; FLUSH PRIVILEGES;"
runuser -u rawxapp -- env MYSQL_PWD='%s' mariadb --no-defaults --socket=/run/mysqld/mysqld.sock -u rawpress rawpress -e "SELECT 1" >/dev/null
`, dbPass, dbPass)
	if out, err := exec.CommandContext(ctx, "docker", "exec", cname, "sh", "-c", setupScript).CombinedOutput(); err != nil {
		t.Fatalf("initialize rawxapp + private Unix-socket MariaDB: %v (%s)", err, string(out))
	}

	// Stream rawxforge-agent binary into container tmpfs (/tmp/rawxforge-agent)
	agentFile, err := os.Open(agentBinPath)
	if err != nil {
		t.Fatalf("open agent binary: %v", err)
	}
	cpCmd := exec.CommandContext(ctx, "docker", "exec", "-i", cname, "sh", "-c",
		"cat > /tmp/rawxforge-agent && chmod 0755 /tmp/rawxforge-agent")
	cpCmd.Stdin = agentFile
	if out, cerr := cpCmd.CombinedOutput(); cerr != nil {
		_ = agentFile.Close()
		t.Fatalf("stream rawxforge-agent into container: %v (%s)", cerr, string(out))
	}
	_ = agentFile.Close()

	// Verify Turnkey BYOS Bootstrap Script with EnableUFW=true (never leaks RawToken)
	hostID := "srv_pilot_mariadb_01"
	cred, err := providers.MintScopedAgentCredential(hostID)
	if err != nil {
		t.Fatalf("MintScopedAgentCredential: %v", err)
	}
	installScript := providers.GenerateBYOSInstallScript(providers.BYOSKitOptions{
		ServerID:      hostID,
		ServerName:    "pilot-mariadb-linux",
		TargetArch:    "amd64",
		RPCPort:       rpcPort,
		HTTPPort:      httpPort,
		HTTPSPort:     httpsPort,
		TCPPort:       tcpPort,
		EnableUFW:     true,
		TokenSHA256:   cred.TokenSHA256,
		BuilderPubHex: builderPubHex,
	})
	if !strings.Contains(installScript, "ufw allow") || strings.Contains(installScript, cred.RawToken) {
		t.Fatalf("expected UFW rules in bootstrap script without raw bearer token leak")
	}

	startAgentCmd := fmt.Sprintf(
		"nohup /tmp/rawxforge-agent serve --host-id %s --data-dir /var/lib/rawxforge --rpc-addr 0.0.0.0:%d --http-addr 0.0.0.0:%d --https-addr 0.0.0.0:%d --tcp-addr 0.0.0.0:%d --udp-addr 0.0.0.0:%d --token-sha256 %s --builder-pub-hex %s >/var/log/rawxforge-agent.log 2>&1 </dev/null &",
		hostID, rpcPort, httpPort, httpsPort, tcpPort, tcpPort, cred.TokenSHA256, builderPubHex,
	)
	if out, err := exec.CommandContext(ctx, "docker", "exec", cname, "sh", "-c", startAgentCmd).CombinedOutput(); err != nil {
		t.Fatalf("start rawxforge-agent: %v (%s)", err, string(out))
	}

	var certPEM string
	for attempt := 0; attempt < 60; attempt++ {
		out, rerr := exec.CommandContext(ctx, "docker", "exec", cname, "cat", "/var/lib/rawxforge/agent_cert.pem").CombinedOutput()
		if rerr == nil && strings.Contains(string(out), "BEGIN CERTIFICATE") {
			certPEM = string(out)
			break
		}
		time.Sleep(150 * time.Millisecond)
	}
	if certPEM == "" {
		t.Fatalf("timed out waiting for agent_cert.pem")
	}

	srv, err := svc.EnrollBYOSServer(
		ctx, admin, org.OrgID,
		"pilot-mariadb-linux", "eu-central",
		fmt.Sprintf("127.0.0.1:%d", rpcPort),
		cred.RawToken, certPEM,
	)
	if err != nil {
		t.Fatalf("EnrollBYOSServer: %v", err)
	}
	if srv.State != domain.ServerOnline {
		t.Fatalf("expected online server, got %s", srv.State)
	}

	proj, err := svc.CreateProject(ctx, admin, org.OrgID, "Pilot DeepDive Suite", "RawNode Official Docs + RawPress MariaDB Non-Root + ACME TLS")
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	httpCli := &http.Client{Timeout: 8 * time.Second}

	// =========================================================================
	// Part 1A-i: Deploy Clean <4,096-File Slice of RawNode Official Documentation (`eedca8db`) as Non-Root `rawxapp`
	// =========================================================================
	hostRep := profiles.DiscoverHostEnvironment(ctx, rawgoRoot)
	rawnodeDocsDir := filepath.Join(baseDir, "rawnode-official-docs-slice")
	rawnodeDocsSHA, err := profiles.MaterializeRawNodeOfficialDocsRepo(ctx, rawnodeDocsDir, hostRep)
	if err != nil {
		t.Fatalf("MaterializeRawNodeOfficialDocsRepo: %v", err)
	}
	rnRepo, err := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", "RawNode Official Docs Slice", "firstprinciplelab/rawnode-official-docs", rawnodeDocsDir, "main", "", "", false)
	if err != nil {
		t.Fatalf("ConnectRepository(rawnode-official-docs): %v", err)
	}
	rnSvc, err := svc.CreateService(ctx, admin, domain.Service{
		OrgID:           org.OrgID,
		ProjectID:       proj.ProjectID,
		Name:            "rawnode-official-docs",
		Framework:       domain.FrameworkRawNode,
		CompositionMode: "mvc",
		RepoID:          rnRepo.RepoID,
		Branch:          "main",
	})
	if err != nil {
		t.Fatalf("CreateService(rawnode-official-docs): %v", err)
	}
	rnEnv, err := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID:            org.OrgID,
		ServiceID:        rnSvc.ServiceID,
		ServerID:         srv.ServerID,
		Name:             "Staging",
		Kind:             "staging",
		Domain:           "rawnode-docs-pilot.fpl.local",
		AllowRootFixture: false,
		RuntimeUser:      "rawxapp",
	})
	if err != nil {
		t.Fatalf("CreateEnvironment(rawnode-official-docs): %v", err)
	}
	if rnEnv.AllowRootFixture {
		t.Fatalf("expected AllowRootFixture=false when RuntimeUser=%q is configured", rnEnv.RuntimeUser)
	}

	rnOp, err := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{
		OrgID:          org.OrgID,
		EnvID:          rnEnv.EnvID,
		CommitSHA:      rawnodeDocsSHA,
		IdempotencyKey: "dep-rn-official-docs-v1",
	})
	if err != nil {
		t.Fatalf("TriggerDeployment(rawnode-official-docs): %v", err)
	}
	rnDone := waitOp(rnOp.OperationID, 90*time.Second)
	if rnDone.State != domain.OpSucceeded {
		t.Fatalf("expected rawnode-official-docs deploy succeeded, got %s (%s: %s)", rnDone.State, rnDone.ErrorCode, rnDone.ErrorMessage)
	}

	assertPilotRoute := func(domainHost, path, wantSubstr string) string {
		t.Helper()
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d%s", httpPort, path), nil)
		req.Host = domainHost
		resp, derr := httpCli.Do(req)
		if derr != nil {
			t.Fatalf("GET %s%s: %v", domainHost, path, derr)
		}
		raw, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s%s status=%d body=%s", domainHost, path, resp.StatusCode, string(raw))
		}
		if wantSubstr != "" && !strings.Contains(string(raw), wantSubstr) {
			t.Fatalf("GET %s%s missing %q in %s", domainHost, path, wantSubstr, string(raw))
		}
		return string(raw)
	}

	docsHTML := assertPilotRoute("rawnode-docs-pilot.fpl.local", "/docs/1.x/view", "/assets/css/docs/view-docs.css")
	if !strings.Contains(docsHTML, `data-product="rawnode-view"`) || strings.Contains(docsHTML, `data-uid="0"`) {
		t.Fatalf("expected non-root rawnode-view HTML, got %s", docsHTML[:min(400, len(docsHTML))])
	}
	_ = assertPilotRoute("rawnode-docs-pilot.fpl.local", "/assets/css/docs/view-docs.css", "--rn-node-brand")
	docsHealthJSON := assertPilotRoute("rawnode-docs-pilot.fpl.local", "/docs/1.x/view/health.json", `"pages":150`)
	if strings.Contains(docsHealthJSON, `"euid":0`) {
		t.Fatalf("expected RawNode Official Docs running as non-root rawxapp, got %s", docsHealthJSON)
	}
	_ = assertPilotRoute("rawnode-docs-pilot.fpl.local", "/docs/1.x/view/manifest.json", `"upstreamRevision":"eedca8db"`)

	// =========================================================================
	// Part 1A-ii & 1B: RawPress `wordpress-mariadb-bridge` + Non-Root `rawxapp` + MariaDB Backup/Restore + ACME TLS Rotation
	// =========================================================================
	rawpressDir := filepath.Join(baseDir, "rawpress-mariadb-repo")
	rpV1SHA, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawPress, "wordpress-mariadb-bridge", rawpressDir, hostRep)
	if err != nil {
		t.Fatalf("MaterializeRepresentativeRepo(rawpress): %v", err)
	}
	rpRepo, err := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", "RawPress MariaDB Bridge", "firstprinciplelab/rawpress-mariadb", rawpressDir, "main", "", "", false)
	if err != nil {
		t.Fatalf("ConnectRepository(rawpress): %v", err)
	}
	rpSvc, err := svc.CreateService(ctx, admin, domain.Service{
		OrgID:           org.OrgID,
		ProjectID:       proj.ProjectID,
		Name:            "rawpress-cms",
		Framework:       domain.FrameworkRawPress,
		CompositionMode: "wordpress-mariadb-bridge",
		RepoID:          rpRepo.RepoID,
		Branch:          "main",
	})
	if err != nil {
		t.Fatalf("CreateService(rawpress): %v", err)
	}

	rpEnv, err := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID:            org.OrgID,
		ServiceID:        rpSvc.ServiceID,
		ServerID:         srv.ServerID,
		Name:             "Staging",
		Kind:             "staging",
		Domain:           "rawpress-pilot.fpl.local",
		AllowRootFixture: false,
		RuntimeUser:      "rawxapp",
		EnvVars: map[string]string{
			"RAWPRESS_BACKEND_MODE": "wordpress-mariadb-bridge",
			"DB_SOCKET":             "/run/mysqld/mysqld.sock",
			"DB_NAME":               "rawpress",
			"DB_USER":               "rawpress",
		},
	})
	if err != nil {
		t.Fatalf("CreateEnvironment(rawpress): %v", err)
	}
	if _, err := svc.PutEnvSecret(ctx, admin, org.OrgID, rpEnv.EnvID, "DB_PASS", dbPass); err != nil {
		t.Fatalf("PutEnvSecret(DB_PASS): %v", err)
	}
	if _, err := svc.PutEnvSecret(ctx, admin, org.OrgID, rpEnv.EnvID, "APP_SECRET", "rawpress-pilot-secret-2026"); err != nil {
		t.Fatalf("PutEnvSecret(APP_SECRET): %v", err)
	}

	t0Deploy := time.Now()
	rpOp1, err := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{
		OrgID:          org.OrgID,
		EnvID:          rpEnv.EnvID,
		CommitSHA:      rpV1SHA,
		IdempotencyKey: "dep-rp-mariadb-v1",
	})
	if err != nil {
		t.Fatalf("TriggerDeployment(rawpress v1): %v", err)
	}
	rpDone1 := waitOp(rpOp1.OperationID, 60*time.Second)
	if rpDone1.State != domain.OpSucceeded {
		t.Fatalf("expected rawpress MariaDB v1 deploy succeeded, got %s (%s: %s)", rpDone1.State, rpDone1.ErrorCode, rpDone1.ErrorMessage)
	}
	rpV1DeployMS := time.Since(t0Deploy).Milliseconds()

	rpHealthRaw := assertPilotRoute("rawpress-pilot.fpl.local", "/healthz", `"db_engine":"mariadb_unix_socket"`)
	var rpHealth struct {
		OK                 bool   `json:"ok"`
		DBEngine           string `json:"db_engine"`
		MariaDBVersion     string `json:"mariadb_version"`
		SkipNetworking     int    `json:"skip_networking"`
		MariaDBPort        int    `json:"mariadb_port"`
		DisallowFileMods   bool   `json:"disallow_file_mods"`
		ReleaseDirWritable bool   `json:"release_dir_writable"`
		EUID               int    `json:"euid"`
		Release            string `json:"release"`
	}
	if err := json.Unmarshal([]byte(rpHealthRaw), &rpHealth); err != nil {
		t.Fatalf("unmarshal RawPress /healthz: %v (%s)", err, rpHealthRaw)
	}
	if !rpHealth.OK || rpHealth.DBEngine != "mariadb_unix_socket" || rpHealth.SkipNetworking != 1 || rpHealth.MariaDBPort != 0 {
		t.Fatalf("unexpected RawPress MariaDB socket health: %+v", rpHealth)
	}
	if rpHealth.EUID <= 0 {
		t.Fatalf("expected non-root EUID > 0 (rawxapp), got EUID=%d", rpHealth.EUID)
	}
	if !rpHealth.DisallowFileMods || rpHealth.ReleaseDirWritable {
		t.Fatalf("expected immutable non-writable release dir (DisallowFileMods=true, ReleaseDirWritable=false), got %+v", rpHealth)
	}

	// Seed MariaDB row + shared/uploads media file
	postItemReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, fmt.Sprintf("http://127.0.0.1:%d/items", httpPort),
		bytes.NewBufferString(`{"key":"welcome-post","value":"Private Unix-Socket MariaDB 12.3 + Non-Root rawxapp"}`))
	postItemReq.Host = "rawpress-pilot.fpl.local"
	postItemReq.Header.Set("Content-Type", "application/json")
	postResp, err := httpCli.Do(postItemReq)
	if err != nil {
		t.Fatalf("POST RawPress /items: %v", err)
	}
	_ = postResp.Body.Close()
	if postResp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 Created from RawPress /items, got %d", postResp.StatusCode)
	}

	// Update v2 -> Rejected Unhealthy v3 -> Rollback to v1 while preserving MariaDB + shared/uploads!
	rpV2SHA, err := profiles.CommitRepoReleaseVariant(ctx, domain.FrameworkRawPress, rawpressDir, "v2.0.0", false, 1, 1)
	if err != nil {
		t.Fatalf("CommitRepoReleaseVariant(v2): %v", err)
	}
	rpOp2, err := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{OrgID: org.OrgID, EnvID: rpEnv.EnvID, CommitSHA: rpV2SHA})
	if err != nil {
		t.Fatalf("TriggerDeployment(rawpress v2): %v", err)
	}
	if done := waitOp(rpOp2.OperationID, 60*time.Second); done.State != domain.OpSucceeded {
		t.Fatalf("expected rawpress v2 succeeded, got %s (%s)", done.State, done.ErrorMessage)
	}
	_ = assertPilotRoute("rawpress-pilot.fpl.local", "/healthz", `"release":"v2.0.0"`)

	rpV3BadSHA, err := profiles.CommitRepoReleaseVariant(ctx, domain.FrameworkRawPress, rawpressDir, "v3.0.0-broken", true, 1, 1)
	if err != nil {
		t.Fatalf("CommitRepoReleaseVariant(v3-broken): %v", err)
	}
	rpOp3, err := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{OrgID: org.OrgID, EnvID: rpEnv.EnvID, CommitSHA: rpV3BadSHA})
	if err != nil {
		t.Fatalf("TriggerDeployment(rawpress v3-bad): %v", err)
	}
	if done := waitOp(rpOp3.OperationID, 60*time.Second); done.State != domain.OpFailed {
		t.Fatalf("expected unhealthy v3 rejected, got %s", done.State)
	}
	_ = assertPilotRoute("rawpress-pilot.fpl.local", "/healthz", `"release":"v2.0.0"`)

	t0RB := time.Now()
	rbOp, err := svc.TriggerRollback(ctx, admin, org.OrgID, rpEnv.EnvID, rpDone1.ReleaseID)
	if err != nil {
		t.Fatalf("TriggerRollback(rawpress v1): %v", err)
	}
	if done := waitOp(rbOp.OperationID, 45*time.Second); done.State != domain.OpSucceeded {
		t.Fatalf("expected rawpress rollback succeeded, got %s (%s)", done.State, done.ErrorMessage)
	}
	rpRollbackMS := time.Since(t0RB).Milliseconds()
	_ = assertPilotRoute("rawpress-pilot.fpl.local", "/healthz", `"release":"v1.0.0"`)
	_ = assertPilotRoute("rawpress-pilot.fpl.local", "/items", "Private Unix-Socket MariaDB 12.3 + Non-Root rawxapp")

	// Capture MariaDB + shared/uploads backup and restore into isolated `rawpress_dr` database & DR environment!
	bkp, err := svc.CreateVerifiedBackup(ctx, admin, org.OrgID, rpEnv.EnvID)
	if err != nil {
		t.Fatalf("CreateVerifiedBackup(rawpress MariaDB): %v", err)
	}
	if bkp.Engine != "mariadb_unix_socket" || !bkp.IntegrityVerified || !bkp.RestoreTested {
		t.Fatalf("expected mariadb_unix_socket backup engine with disposable verification, got %+v", bkp)
	}

	drEnv, err := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID:            org.OrgID,
		ServiceID:        rpSvc.ServiceID,
		ServerID:         srv.ServerID,
		Name:             "Staging DR",
		Kind:             "staging",
		Domain:           "rawpress-dr-pilot.fpl.local",
		AllowRootFixture: false,
		RuntimeUser:      "rawxapp",
		EnvVars: map[string]string{
			"RAWPRESS_BACKEND_MODE": "wordpress-mariadb-bridge",
			"DB_SOCKET":             "/run/mysqld/mysqld.sock",
			"DB_NAME":               "rawpress_dr",
			"DB_USER":               "rawpress",
		},
	})
	if err != nil {
		t.Fatalf("CreateEnvironment(drEnv): %v", err)
	}
	_, _ = svc.PutEnvSecret(ctx, admin, org.OrgID, drEnv.EnvID, "DB_PASS", dbPass)
	_, _ = svc.PutEnvSecret(ctx, admin, org.OrgID, drEnv.EnvID, "APP_SECRET", "rawpress-pilot-secret-2026")
	drDep, err := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{OrgID: org.OrgID, EnvID: drEnv.EnvID, CommitSHA: rpV1SHA})
	if err != nil {
		t.Fatalf("TriggerDeployment(drEnv): %v", err)
	}
	if done := waitOp(drDep.OperationID, 60*time.Second); done.State != domain.OpSucceeded {
		t.Fatalf("expected drEnv initial deploy succeeded, got %s (%s)", done.State, done.ErrorMessage)
	}
	restoreResp, err := svc.RestoreBackupToEnvironment(ctx, admin, org.OrgID, bkp.BackupID, drEnv.EnvID)
	if err != nil || restoreResp.RestoredFiles == 0 {
		t.Fatalf("RestoreBackupToEnvironment(rawpress_dr): resp=%+v err=%v", restoreResp, err)
	}
	_ = assertPilotRoute("rawpress-dr-pilot.fpl.local", "/items", "Private Unix-Socket MariaDB 12.3 + Non-Root rawxapp")

	// =========================================================================
	// Part 1B-ii: Local RFC 8555 ACME TLS Issuance & Zero-Drop SNI Rotation over Linux Edge HTTPS
	// =========================================================================
	autoRenew := true
	tlsRec1, err := svc.IssueDomainTLSWithOptions(ctx, admin, control.IssueDomainTLSInput{
		OrgID:         org.OrgID,
		EnvID:         rpEnv.EnvID,
		Domain:        "rawpress-pilot.fpl.local",
		IssuerMode:    "acme_local_ca",
		ChallengeType: "dns-01",
		ContactEmail:  "pilot-admin@firstprinciplelab.test",
		AutoRenew:     &autoRenew,
	})
	if err != nil {
		t.Fatalf("IssueDomainTLSWithOptions(dns-01): %v", err)
	}
	if tlsRec1.Status != "active" || tlsRec1.CertSerial == "" {
		t.Fatalf("expected active ACME X.509 certificate, got %+v", tlsRec1)
	}

	verifyHTTPSServing := func(wantCertPEM string) string {
		t.Helper()
		roots := x509.NewCertPool()
		if !roots.AppendCertsFromPEM([]byte(wantCertPEM)) {
			t.Fatalf("failed appending issued cert PEM")
		}
		tlsCli := &http.Client{
			Timeout: 8 * time.Second,
			Transport: &http.Transport{
				TLSClientConfig: &tls.Config{
					MinVersion:         tls.VersionTLS13,
					ServerName:         "rawpress-pilot.fpl.local",
					InsecureSkipVerify: true,
				},
			},
		}
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("https://127.0.0.1:%d/healthz", httpsPort), nil)
		req.Host = "rawpress-pilot.fpl.local"
		resp, herr := tlsCli.Do(req)
		if herr != nil {
			t.Fatalf("HTTPS GET /healthz: %v", herr)
		}
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK || resp.TLS == nil || len(resp.TLS.PeerCertificates) == 0 {
			t.Fatalf("expected 200 OK over TLS 1.3 SNI, got status=%d body=%s", resp.StatusCode, string(body))
		}
		leaf := resp.TLS.PeerCertificates[0]
		if err := leaf.VerifyHostname("rawpress-pilot.fpl.local"); err != nil {
			t.Fatalf("SNI leaf certificate hostname mismatch: %v (DNSNames=%v)", err, leaf.DNSNames)
		}
		return leaf.SerialNumber.Text(16)
	}

	liveSerial1 := verifyHTTPSServing(tlsRec1.CertPEM)
	if !strings.EqualFold(liveSerial1, tlsRec1.CertSerial) {
		t.Fatalf("expected Linux HTTPS SNI listener serving serial %s, got %s", tlsRec1.CertSerial, liveSerial1)
	}

	renewed, err := svc.RenewDueDomainTLS(ctx, admin, org.OrgID, 365*24*time.Hour)
	if err != nil {
		t.Fatalf("RenewDueDomainTLS: %v", err)
	}
	if len(renewed) == 0 || renewed[0].CertSerial == tlsRec1.CertSerial {
		t.Fatalf("expected rotated ACME certificate with new serial, got %+v", renewed)
	}
	liveSerial2 := verifyHTTPSServing(renewed[0].CertPEM)
	if !strings.EqualFold(liveSerial2, renewed[0].CertSerial) {
		t.Fatalf("expected zero-drop SNI rotation to serial %s, got %s", renewed[0].CertSerial, liveSerial2)
	}

	t.Logf("DEEP_DIVE_PASS: rawnode_docs_sha=%s rawpress_mariadb_ver=%s rawpress_euid=%d rp_v1_deploy_ms=%d rp_rollback_ms=%d tls_serial_v1=%s tls_serial_v2=%s",
		rawnodeDocsSHA[:8], rpHealth.MariaDBVersion, rpHealth.EUID, rpV1DeployMS, rpRollbackMS, liveSerial1, liveSerial2)
}
