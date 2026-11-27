package control_test

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/agent"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/control"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/profiles"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/providers"
	"github.com/ericsonweah/rawgo/primitives/payment"
	"github.com/ericsonweah/rawgo/primitives/redis"
	"github.com/ericsonweah/rawgo/primitives/sqlite"
)

type localSTARTTLSRelay struct {
	addr     string
	ln       net.Listener
	tlsCfg   *tls.Config
	wantUser string
	wantPass string
	mu       sync.Mutex
	messages []string
}

func startLocalSTARTTLSRelay(t *testing.T, wantUser, wantPass string) *localSTARTTLSRelay {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("ecdsa.GenerateKey: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "127.0.0.1"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
		DNSNames:     []string{"localhost"},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		t.Fatalf("x509.CreateCertificate: %v", err)
	}
	cert := tls.Certificate{
		Certificate: [][]byte{der},
		PrivateKey:  priv,
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("net.Listen(smtp): %v", err)
	}
	r := &localSTARTTLSRelay{
		addr:     ln.Addr().String(),
		ln:       ln,
		tlsCfg:   &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12},
		wantUser: wantUser,
		wantPass: wantPass,
	}
	t.Cleanup(func() { _ = ln.Close() })
	go r.acceptLoop()
	return r
}

func (r *localSTARTTLSRelay) acceptLoop() {
	for {
		conn, err := r.ln.Accept()
		if err != nil {
			return
		}
		go r.handleConn(conn)
	}
}

func (r *localSTARTTLSRelay) handleConn(rawConn net.Conn) {
	defer func() { _ = rawConn.Close() }()
	_ = rawConn.SetDeadline(time.Now().Add(10 * time.Second))

	conn := rawConn
	rd := bufio.NewReader(conn)
	tlsUpgraded := false
	authed := false

	writeLine := func(s string) error {
		_, err := io.WriteString(conn, s+"\r\n")
		return err
	}
	if err := writeLine("220 127.0.0.1 ESMTP RawGoTestRelay"); err != nil {
		return
	}

	for {
		line, err := rd.ReadString('\n')
		if err != nil {
			return
		}
		trimmed := strings.TrimRight(line, "\r\n")
		up := strings.ToUpper(trimmed)

		switch {
		case strings.HasPrefix(up, "EHLO ") || strings.HasPrefix(up, "HELO "):
			if !tlsUpgraded {
				_ = writeLine("250-127.0.0.1")
				_ = writeLine("250-STARTTLS")
				_ = writeLine("250 8BITMIME")
			} else {
				_ = writeLine("250-127.0.0.1")
				_ = writeLine("250-AUTH PLAIN")
				_ = writeLine("250 8BITMIME")
			}
		case up == "STARTTLS":
			if err := writeLine("220 2.0.0 Ready to start TLS"); err != nil {
				return
			}
			tlsConn := tls.Server(conn, r.tlsCfg)
			if err := tlsConn.Handshake(); err != nil {
				return
			}
			conn = tlsConn
			rd = bufio.NewReader(conn)
			tlsUpgraded = true
		case strings.HasPrefix(up, "AUTH PLAIN"):
			if !tlsUpgraded {
				_ = writeLine("538 5.7.11 Encryption required for requested authentication mechanism")
				continue
			}
			parts := strings.Fields(trimmed)
			var b64 string
			if len(parts) >= 3 {
				b64 = parts[2]
			} else {
				_ = writeLine("334 ")
				next, rerr := rd.ReadString('\n')
				if rerr != nil {
					return
				}
				b64 = strings.TrimSpace(next)
			}
			dec, derr := base64.StdEncoding.DecodeString(b64)
			expected := "\x00" + r.wantUser + "\x00" + r.wantPass
			if derr != nil || string(dec) != expected {
				_ = writeLine("535 5.7.8 Authentication credentials invalid")
				continue
			}
			authed = true
			_ = writeLine("235 2.7.0 Authentication successful")
		case strings.HasPrefix(up, "MAIL FROM:"):
			if !tlsUpgraded || !authed {
				_ = writeLine("530 5.7.0 Must issue STARTTLS and AUTH first")
				continue
			}
			_ = writeLine("250 2.1.0 Sender OK")
		case strings.HasPrefix(up, "RCPT TO:"):
			_ = writeLine("250 2.1.5 Recipient OK")
		case up == "DATA":
			_ = writeLine("354 End data with <CR><LF>.<CR><LF>")
			var buf strings.Builder
			for {
				dline, derr := rd.ReadString('\n')
				if derr != nil {
					return
				}
				if dline == ".\r\n" || dline == ".\n" {
					break
				}
				buf.WriteString(dline)
			}
			r.mu.Lock()
			r.messages = append(r.messages, buf.String())
			r.mu.Unlock()
			_ = writeLine("250 2.0.0 OK queued over STARTTLS")
		case up == "RSET" || up == "NOOP":
			_ = writeLine("250 2.0.0 OK")
		case up == "QUIT":
			_ = writeLine("221 2.0.0 Bye")
			return
		default:
			_ = writeLine("500 5.5.1 Unrecognized command")
		}
	}
}

func (r *localSTARTTLSRelay) receivedMessages() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]string, len(r.messages))
	copy(out, r.messages)
	return out
}

func TestAllFourPillarsBackingServicesMultiHostClustersSMTPAndBillingWebhooks(t *testing.T) {
	ctx := context.Background()
	svc, haAlpha, credAlpha, baseDir := newTestControlAndAgent(t)

	// Start a second independent Customer-Host Agent (haBeta) for Multi-Host Cluster Pool verification!
	credBeta, err := providers.MintScopedAgentCredential("srv_test2")
	if err != nil {
		t.Fatalf("MintScopedAgentCredential(beta): %v", err)
	}
	haBeta, err := agent.Start(ctx, agent.Options{
		HostID:               "srv_test2",
		HostDir:              filepath.Join(baseDir, "host-beta"),
		TrustedBuilderPubKey: svc.BuilderPublicKey(),
		InitialTokenSHA256:   []string{credBeta.TokenSHA256},
	})
	if err != nil {
		t.Fatalf("agent.Start(beta): %v", err)
	}
	t.Cleanup(func() { _ = haBeta.Shutdown(context.Background()) })

	cdp, closeChrome := startRealChromeCDP(t)
	defer closeChrome()

	shotDir := strings.TrimSpace(os.Getenv("RAWXFORGE_SCREENSHOT_DIR"))
	saveShot := func(name string) {
		if shotDir == "" {
			return
		}
		_ = os.MkdirAll(shotDir, 0o755)
		res := cdp.call(t, "Page.captureScreenshot", map[string]any{"format": "png", "captureBeyondViewport": true})
		var parsed struct {
			Data string `json:"data"`
		}
		if json.Unmarshal(res, &parsed) == nil && parsed.Data != "" {
			if raw, err := base64.StdEncoding.DecodeString(parsed.Data); err == nil {
				_ = os.WriteFile(filepath.Join(shotDir, name), raw, 0o644)
			}
		}
	}

	admin, org, err := svc.BootstrapFirstAdmin(
		ctx,
		"rfboot_test_setup_token_0123456789abcdef",
		"wave2-admin@firstprinciplelab.test",
		"Platform Architect",
		"FirstPrinciple#2026!",
		"First Principle Mesh",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}

	srvAlpha, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "mesh-host-alpha", "nyc3", haAlpha.RPCAddr, credAlpha.RawToken, haAlpha.ServerCertPEM)
	if err != nil {
		t.Fatalf("EnrollBYOSServer(alpha): %v", err)
	}
	srvBeta, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "mesh-host-beta", "sfo3", haBeta.RPCAddr, credBeta.RawToken, haBeta.ServerCertPEM)
	if err != nil {
		t.Fatalf("EnrollBYOSServer(beta): %v", err)
	}

	repoDir := filepath.Join(baseDir, "wave2-rawnode-repo")
	repReport := profiles.DiscoverHostEnvironment(ctx, svc.RawGoRoot)
	if _, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", repoDir, repReport); err != nil {
		t.Fatalf("MaterializeRepresentativeRepo: %v", err)
	}
	rc, err := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", "fpl/mesh-api", "fpl/mesh-api", repoDir, "main", "", "", false)
	if err != nil {
		t.Fatalf("ConnectRepository: %v", err)
	}
	proj, err := svc.CreateProject(ctx, admin, org.OrgID, "Mesh Core", "All 4 pillars E2E")
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	svcRec, err := svc.CreateService(ctx, admin, domain.Service{
		OrgID:           org.OrgID,
		ProjectID:       proj.ProjectID,
		RepoID:          rc.RepoID,
		Name:            "mesh-edge",
		Framework:       domain.FrameworkRawNode,
		CompositionMode: "mvc",
		Branch:          "main",
	})
	if err != nil {
		t.Fatalf("CreateService: %v", err)
	}
	prodEnv, err := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID:            org.OrgID,
		ProjectID:        proj.ProjectID,
		ServiceID:        svcRec.ServiceID,
		ServerID:         srvAlpha.ServerID,
		Name:             "Production",
		Kind:             "production",
		Domain:           "mesh.rawnode.local",
		AllowRootFixture: true,
	})
	if err != nil {
		t.Fatalf("CreateEnvironment: %v", err)
	}

	baseURL := "http://" + svc.Addr()
	_, cliTokRaw, err := svc.MintAPIToken(ctx, admin, org.OrgID, "wave2-cli-token", domain.RoleOwner, 30)
	if err != nil {
		t.Fatalf("MintAPIToken: %v", err)
	}
	cliBin := filepath.Join(baseDir, "rawxforge-wave2-cli")
	buildCmd := exec.CommandContext(ctx, "go", "build", "-o", cliBin, "./cmd/rawxforge")
	buildCmd.Dir = svc.AppRoot
	if out, berr := buildCmd.CombinedOutput(); berr != nil {
		t.Fatalf("go build rawxforge CLI failed: %v\n%s", berr, string(out))
	}

	runCLI := func(args ...string) string {
		t.Helper()
		full := append([]string{args[0], "--server", baseURL, "--token", cliTokRaw}, args[1:]...)
		cmd := exec.CommandContext(ctx, cliBin, full...)
		out, cerr := cmd.CombinedOutput()
		if cerr != nil {
			t.Fatalf("CLI %v failed: %v\n%s", args, cerr, string(out))
		}
		return string(out)
	}

	// =========================================================================
	// PILLAR 1: Managed Customer-Host Backing Services (Redis RESP3 + Encrypted SQLite)
	// =========================================================================
	redisCreateJSON := runCLI("backing-create", "--org-id", org.OrgID, "--server-id", srvAlpha.ServerID, "--env-id", prodEnv.EnvID, "--name", "prod-kv-cache", "--engine", "redis")
	var redisBacking domain.BackingServiceRecord
	if err := json.Unmarshal([]byte(redisCreateJSON), &redisBacking); err != nil || redisBacking.BackingID == "" {
		t.Fatalf("unexpected backing-create redis response: %v\n%s", err, redisCreateJSON)
	}

	// Fetch Vault-injected REDIS_URL for prodEnv and verify live RESP2/RESP3 reads/writes!
	redisVault, err := svc.Vault.GetTenantSecret(org.OrgID, org.OrgID, redisBacking.VaultSecretPath)
	if err != nil || redisVault["connection_url"] == "" {
		t.Fatalf("expected Vault connection_url for redis backing: %v", err)
	}
	initialRedisPass := redisVault["secret"]
	initialRedisUser := redisVault["username"]

	rCli, err := redis.NewClientFromURL(redisVault["connection_url"])
	if err != nil {
		t.Fatalf("NewClientFromURL: %v", err)
	}
	if err := rCli.Set(ctx, "mesh:session:42", "verified-live", 60*time.Second); err != nil {
		t.Fatalf("rCli.Set: %v", err)
	}
	_ = rCli.Close()

	// Snapshot Redis backing service via CLI -> verify SHA-256 and BackupRecord creation!
	snapRedisOut := runCLI("backing-snapshot", "--org-id", org.OrgID, "--backing-id", redisBacking.BackingID)
	if !strings.Contains(snapRedisOut, `"sha256":`) {
		t.Fatalf("expected sha256 in backing-snapshot output: %s", snapRedisOut)
	}

	// Rotate Redis credentials -> verify BOTH previous password (5m grace) and new password work, and key survives!
	rotRedisOut := runCLI("backing-rotate", "--org-id", org.OrgID, "--backing-id", redisBacking.BackingID)
	var rotatedRedis domain.BackingServiceRecord
	_ = json.Unmarshal([]byte(rotRedisOut), &rotatedRedis)
	if rotatedRedis.CredentialVersion != 2 {
		t.Fatalf("expected CredentialVersion=2 after rotation, got %+v", rotatedRedis)
	}
	redisVaultAfter, _ := svc.Vault.GetTenantSecret(org.OrgID, org.OrgID, redisBacking.VaultSecretPath)
	if redisVaultAfter["secret"] == initialRedisPass {
		t.Fatal("expected rotated Redis secret in Vault to differ from initial secret")
	}

	graceCli := redis.NewClient(redis.Options{
		Addr:     redisBacking.EndpointAddr,
		Username: initialRedisUser,
		Password: initialRedisPass,
	})
	if got, ok, gerr := graceCli.GetFound(ctx, "mesh:session:42"); gerr != nil || !ok || got != "verified-live" {
		t.Fatalf("expected grace-window client to read surviving key: got=%q ok=%v err=%v", got, ok, gerr)
	}
	_ = graceCli.Close()

	newRedisCli, err := redis.NewClientFromURL(redisVaultAfter["connection_url"])
	if err != nil {
		t.Fatalf("NewClientFromURL(rotated): %v", err)
	}
	if got, ok, nerr := newRedisCli.GetFound(ctx, "mesh:session:42"); nerr != nil || !ok || got != "verified-live" {
		t.Fatalf("expected new-credential client to read surviving key: got=%q ok=%v err=%v", got, ok, nerr)
	}
	_ = newRedisCli.Close()

	// Provision Encrypted SQLite Backing Service + write table rows + snapshot + online PRAGMA rekey rotation!
	sqliteCreateJSON := runCLI("backing-create", "--org-id", org.OrgID, "--server-id", srvAlpha.ServerID, "--env-id", prodEnv.EnvID, "--name", "prod-ledger-db", "--engine", "sqlite")
	var sqliteBacking domain.BackingServiceRecord
	if err := json.Unmarshal([]byte(sqliteCreateJSON), &sqliteBacking); err != nil || sqliteBacking.BackingID == "" {
		t.Fatalf("unexpected backing-create sqlite response: %v\n%s", err, sqliteCreateJSON)
	}
	sqliteVault1, err := svc.Vault.GetTenantSecret(org.OrgID, org.OrgID, sqliteBacking.VaultSecretPath)
	if err != nil {
		t.Fatalf("GetTenantSecret(sqlite): %v", err)
	}
	key1Bytes, _ := hex.DecodeString(sqliteVault1["secret"])
	sqEng1, err := sqlite.OpenEncrypted(sqliteBacking.EndpointAddr, key1Bytes)
	if err != nil {
		t.Fatalf("OpenEncrypted(key1): %v", err)
	}
	if _, err := sqEng1.Exec(ctx, `CREATE TABLE ledger (id INTEGER PRIMARY KEY, item TEXT NOT NULL); INSERT INTO ledger (id, item) VALUES (1, 'zero-lock-in');`); err != nil {
		t.Fatalf("sqEng1.Exec: %v", err)
	}
	_ = sqEng1.Close()

	runCLI("backing-snapshot", "--org-id", org.OrgID, "--backing-id", sqliteBacking.BackingID)
	runCLI("backing-rotate", "--org-id", org.OrgID, "--backing-id", sqliteBacking.BackingID)

	// Old key1 must now be rejected after online PRAGMA rekey!
	if badEng, berr := sqlite.OpenEncrypted(sqliteBacking.EndpointAddr, key1Bytes); berr == nil {
		_ = badEng.Close()
		t.Fatal("expected old SQLite cipher key to be rejected after online PRAGMA rekey rotation")
	}
	sqliteVault2, _ := svc.Vault.GetTenantSecret(org.OrgID, org.OrgID, sqliteBacking.VaultSecretPath)
	key2Bytes, _ := hex.DecodeString(sqliteVault2["secret"])
	sqEng2, err := sqlite.OpenEncrypted(sqliteBacking.EndpointAddr, key2Bytes)
	if err != nil {
		t.Fatalf("OpenEncrypted(key2): %v", err)
	}
	qr, err := sqEng2.Query(ctx, `SELECT item FROM ledger WHERE id = 1;`)
	_ = sqEng2.Close()
	if err != nil || len(qr.Rows) != 1 || qr.Rows[0][0].Text() != "zero-lock-in" {
		t.Fatalf("expected ledger row intact after online PRAGMA rekey, got rows=%v err=%v", qr.Rows, err)
	}

	// =========================================================================
	// PILLAR 2: Multi-Host Service Pools & Health-Fenced Rolling Clusters
	// =========================================================================
	runCLI("cluster-pool", "--org-id", org.OrgID, "--env-id", prodEnv.EnvID, "--servers", srvBeta.ServerID, "--batch-size", "1")

	fetchHostVersion := func(httpEdgeAddr string) string {
		t.Helper()
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+httpEdgeAddr+"/version", nil)
		req.Host = prodEnv.Domain
		resp, herr := (&http.Client{Timeout: 3 * time.Second}).Do(req)
		if herr != nil {
			t.Fatalf("GET http://%s/version: %v", httpEdgeAddr, herr)
		}
		defer func() { _ = resp.Body.Close() }()
		body, _ := io.ReadAll(resp.Body)
		var doc struct {
			Release string `json:"release"`
		}
		_ = json.Unmarshal(body, &doc)
		return doc.Release
	}

	// Deploy v1.0.0 across the 2-host cluster pool (batch size 1)!
	runCLI("deploy", "--org-id", org.OrgID, "--env-id", prodEnv.EnvID, "--branch", "main", "--wait")
	if vA, vB := fetchHostVersion(haAlpha.HTTPAddr), fetchHostVersion(haBeta.HTTPAddr); vA != "v1.0.0" || vB != "v1.0.0" {
		t.Fatalf("expected both cluster hosts serving v1.0.0, got alpha=%q beta=%q", vA, vB)
	}

	// Commit v2.0.0 and roll out across both hosts!
	if _, err := profiles.CommitRepoReleaseVariant(ctx, domain.FrameworkRawNode, repoDir, "v2.0.0", false, 1, 1); err != nil {
		t.Fatalf("CommitRepoReleaseVariant(v2.0.0): %v", err)
	}
	runCLI("deploy", "--org-id", org.OrgID, "--env-id", prodEnv.EnvID, "--branch", "main", "--wait")
	if vA, vB := fetchHostVersion(haAlpha.HTTPAddr), fetchHostVersion(haBeta.HTTPAddr); vA != "v2.0.0" || vB != "v2.0.0" {
		t.Fatalf("expected both cluster hosts serving v2.0.0, got alpha=%q beta=%q", vA, vB)
	}

	// Inject failure on hostBeta BEFORE deploying v3.0.0:
	// Batch 1 (hostAlpha) cuts over to v3.0.0, Batch 2 (hostBeta) fails auth ->
	// Control plane MUST automatically roll hostAlpha back to v2.0.0 (zero split-brain)!
	_ = haBeta.SetAuthorizedTokenHashes([]string{"0000000000000000000000000000000000000000000000000000000000000000"})
	if _, err := profiles.CommitRepoReleaseVariant(ctx, domain.FrameworkRawNode, repoDir, "v3.0.0", false, 1, 1); err != nil {
		t.Fatalf("CommitRepoReleaseVariant(v3.0.0): %v", err)
	}
	opV3, err := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{
		OrgID:  org.OrgID,
		EnvID:  prodEnv.EnvID,
		Branch: "main",
	})
	if err != nil {
		t.Fatalf("TriggerDeployment(v3): %v", err)
	}
	wctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	doneV3, _ := svc.WaitForOperation(wctx, org.OrgID, opV3.OperationID)
	if doneV3.State != domain.OpFailed {
		t.Fatalf("expected v3 cluster deploy to fail when hostBeta is unreachable, got state=%s", doneV3.State)
	}
	if vA := fetchHostVersion(haAlpha.HTTPAddr); vA != "v2.0.0" {
		t.Fatalf("expected automatic fenced cluster rollback to restore hostAlpha to v2.0.0, got %q", vA)
	}

	// Probe cluster while hostBeta is unreachable -> verify outlier ejection!
	probeDegradedJSON := runCLI("cluster-probe", "--org-id", org.OrgID, "--env-id", prodEnv.EnvID)
	var degradedEnv domain.Environment
	_ = json.Unmarshal([]byte(probeDegradedJSON), &degradedEnv)
	if degradedEnv.ObservedState != "degraded" || degradedEnv.HostStatuses[srvBeta.ServerID].HealthState != "outlier_ejected" || degradedEnv.HostStatuses[srvAlpha.ServerID].HealthState != "healthy" {
		t.Fatalf("expected hostBeta outlier_ejected and hostAlpha healthy, got state=%s statuses=%+v", degradedEnv.ObservedState, degradedEnv.HostStatuses)
	}

	// Restore hostBeta token hash and re-probe -> cluster returns to 100% healthy!
	_ = haBeta.SetAuthorizedTokenHashes([]string{credBeta.TokenSHA256})
	probeHealthyJSON := runCLI("cluster-probe", "--org-id", org.OrgID, "--env-id", prodEnv.EnvID)
	var healthyEnv domain.Environment
	_ = json.Unmarshal([]byte(probeHealthyJSON), &healthyEnv)
	if healthyEnv.ObservedState != "healthy" || healthyEnv.HostStatuses[srvBeta.ServerID].HealthState != "healthy" {
		t.Fatalf("expected cluster healthy after restoring hostBeta, got state=%s statuses=%+v", healthyEnv.ObservedState, healthyEnv.HostStatuses)
	}

	// =========================================================================
	// PILLAR 3A: Outbound STARTTLS ESMTP Delivery & Transactional Notifications
	// =========================================================================
	smtpRelay := startLocalSTARTTLSRelay(t, "forge-mailer", "Smtp#SuperSecret2026!")
	_, smtpPortStr, _ := net.SplitHostPort(smtpRelay.addr)

	runCLI(
		"smtp-config",
		"--org-id", org.OrgID,
		"--mode", "smtp",
		"--host", "127.0.0.1",
		"--port", smtpPortStr,
		"--tls", "starttls_required",
		"--username", "forge-mailer",
		"--password", "Smtp#SuperSecret2026!",
		"--from", "ops@firstprinciplelab.test",
		"--insecure-test-tls",
	)
	runCLI("smtp-test", "--org-id", org.OrgID, "--to", "ops-verify@firstprinciplelab.test")

	// Register and add a team member -> triggers live STARTTLS invitation email!
	memberUser, err := svc.RegisterAdditionalUser(ctx, "mesh-dev@firstprinciplelab.test", "Mesh Developer", "MeshDev#2026!")
	if err != nil {
		t.Fatalf("RegisterAdditionalUser: %v", err)
	}
	if _, err := svc.AddMember(ctx, admin, org.OrgID, memberUser.Email, domain.RoleOperator); err != nil {
		t.Fatalf("AddMember: %v", err)
	}

	msgs := smtpRelay.receivedMessages()
	if len(msgs) < 2 {
		t.Fatalf("expected at least 2 messages delivered over STARTTLS ESMTP relay, got %d", len(msgs))
	}
	joinedMIME := strings.Join(msgs, "\n---\n")
	if !strings.Contains(joinedMIME, "Outbound SMTP Verification") || !strings.Contains(joinedMIME, "mesh-dev@firstprinciplelab.test") {
		t.Fatalf("unexpected STARTTLS MIME payloads:\n%s", joinedMIME)
	}

	// =========================================================================
	// PILLAR 3B: Signed Stripe & LemonSqueezy Subscription Webhooks + Mode Gate
	// =========================================================================
	lsSecret := "ls_whsec_sandbox_mesh_secret_2026"
	runCLI("billing-gateway", "--org-id", org.OrgID, "--provider", "lemonsqueezy", "--mode", "sandbox", "--secret", lsSecret)

	postWebhook := func(rawBody []byte, hdr map[string]string) (int, string) {
		t.Helper()
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/webhooks/billing?org_id="+org.OrgID, bytes.NewReader(rawBody))
		req.Header.Set("Content-Type", "application/json")
		for k, v := range hdr {
			req.Header.Set(k, v)
		}
		resp, werr := (&http.Client{Timeout: 5 * time.Second}).Do(req)
		if werr != nil {
			t.Fatalf("POST /webhooks/billing: %v", werr)
		}
		defer func() { _ = resp.Body.Close() }()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}

	// Live LemonSqueezy event (test_mode: false) MUST be rejected while gateway is in sandbox mode!
	lsLiveBody := []byte(fmt.Sprintf(`{
		"meta": {"event_name": "subscription_created", "webhook_id": "wh_ls_live_blocked", "test_mode": false, "custom_data": {"org_id": %q, "plan_code": "growth"}},
		"data": {"id": "901", "type": "subscriptions", "attributes": {"status": "active", "total": 4900, "currency": "USD"}}
	}`, org.OrgID))
	if code, body := postWebhook(lsLiveBody, map[string]string{
		"X-Signature": payment.ComputeHexHMACSignature([]byte(lsSecret), lsLiveBody),
	}); code != http.StatusBadRequest {
		t.Fatalf("expected HTTP 400 rejecting live LemonSqueezy webhook in sandbox mode, got %d (%s)", code, body)
	}

	// Valid sandbox LemonSqueezy event (test_mode: true) upgrades org to Growth!
	lsSandboxBody := []byte(fmt.Sprintf(`{
		"meta": {"event_name": "subscription_created", "webhook_id": "wh_ls_sandbox_ok", "test_mode": true, "custom_data": {"org_id": %q, "plan_code": "growth"}},
		"data": {"id": "902", "type": "subscriptions", "attributes": {"status": "active", "total": 4900, "currency": "USD"}}
	}`, org.OrgID))
	if code, body := postWebhook(lsSandboxBody, map[string]string{
		"X-Signature": payment.ComputeHexHMACSignature([]byte(lsSecret), lsSandboxBody),
	}); code != http.StatusOK || !strings.Contains(body, `"entitlement_active"`) {
		t.Fatalf("expected HTTP 200 on valid LemonSqueezy sandbox webhook, got %d (%s)", code, body)
	}

	// Switch to Stripe in LIVE mode (as platform admin) and verify mode gate + live Scale upgrade!
	stripeLiveSecret := "whsec_live_stripe_mesh_secret_2026"
	runCLI("billing-gateway", "--org-id", org.OrgID, "--provider", "stripe", "--mode", "live", "--secret", stripeLiveSecret)

	now := time.Now().UTC()
	stripeTestBody := []byte(fmt.Sprintf(`{
		"id": "evt_test_blocked_01",
		"type": "customer.subscription.updated",
		"livemode": false,
		"created": %d,
		"data": {"object": {"id": "sub_test_1", "status": "active", "amount": 14900, "currency": "usd", "metadata": {"org_id": %q, "plan_code": "scale"}}}
	}`, now.Unix(), org.OrgID))
	if code, body := postWebhook(stripeTestBody, map[string]string{
		"Stripe-Signature": payment.ComputeHMACWebhookHeader([]byte(stripeLiveSecret), now, stripeTestBody),
	}); code != http.StatusBadRequest {
		t.Fatalf("expected HTTP 400 rejecting test Stripe webhook in live mode, got %d (%s)", code, body)
	}

	stripeLiveBody := []byte(fmt.Sprintf(`{
		"id": "evt_live_scale_01",
		"type": "customer.subscription.updated",
		"livemode": true,
		"created": %d,
		"data": {"object": {"id": "sub_live_scale_99", "status": "active", "amount": 14900, "currency": "usd", "metadata": {"org_id": %q, "plan_code": "scale"}}}
	}`, now.Unix(), org.OrgID))
	sigLive := payment.ComputeHMACWebhookHeader([]byte(stripeLiveSecret), now, stripeLiveBody)
	if code, body := postWebhook(stripeLiveBody, map[string]string{"Stripe-Signature": sigLive}); code != http.StatusOK || !strings.Contains(body, `"entitlement_live_active"`) {
		t.Fatalf("expected HTTP 200 entitlement_live_active on live Stripe webhook, got %d (%s)", code, body)
	}
	// Duplicate replay must be idempotent!
	if code, body := postWebhook(stripeLiveBody, map[string]string{"Stripe-Signature": sigLive}); code != http.StatusOK || !strings.Contains(body, `"duplicate":true`) {
		t.Fatalf("expected duplicate:true on replayed Stripe webhook, got %d (%s)", code, body)
	}

	// =========================================================================
	// REAL-CHROME VISUAL & ACCESSIBILITY VERIFICATION (1440x900 & 390x844)
	// =========================================================================
	cdp.setViewport(t, 1440, 900, false)
	cdp.navigateAndWait(t, baseURL+"/login")
	cdp.drainLoadEvents()
	cdp.evalString(t, `(() => {
		document.getElementById('login-email').value = 'wave2-admin@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.querySelector('form[action="/login"]').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	assertNoOverflow := func(label string) {
		t.Helper()
		ok := cdp.evalString(t, `String(document.documentElement.scrollWidth <= window.innerWidth + 1)`)
		if ok != "true" {
			t.Fatalf("horizontal overflow detected on %s", label)
		}
	}

	// 1. /networking: Managed Backing Services (Redis + SQLite)
	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	saveShot("after-wave2-networking-backing-1440x900.png")
	assertNoOverflow("desktop /networking")
	if hasBacking := cdp.evalString(t, `String(Boolean(document.getElementById('managed-backing-services')) && document.body.innerText.includes('prod-kv-cache') && document.body.innerText.includes('prod-ledger-db'))`); hasBacking != "true" {
		t.Fatalf("expected managed backing services rendered on /networking: %s", hasBacking)
	}

	// 2. /deployments: Multi-Host Rolling Cluster strip
	cdp.navigateAndWait(t, baseURL+"/deployments?org_id="+org.OrgID)
	saveShot("after-wave2-deployments-cluster-1440x900.png")
	assertNoOverflow("desktop /deployments")
	if hasCluster := cdp.evalString(t, `String(Boolean(document.querySelector('[data-rf-cluster-strip]')) && document.body.innerText.includes('mesh-host-alpha') && document.body.innerText.includes('mesh-host-beta'))`); hasCluster != "true" {
		t.Fatalf("expected multi-host cluster strip rendered on /deployments: %s", hasCluster)
	}

	// 3. /organizations: Outbound SMTP & Transactional Mail card + switch attribute
	cdp.navigateAndWait(t, baseURL+"/organizations?org_id="+org.OrgID)
	saveShot("after-wave2-organizations-smtp-1440x900.png")
	assertNoOverflow("desktop /organizations")
	if hasSMTP := cdp.evalString(t, `String(Boolean(document.getElementById('outbound-smtp-card')) && Boolean(document.querySelector('#smtp-enabled[switch]')))`); hasSMTP != "true" {
		t.Fatalf("expected outbound SMTP card with switch control on /organizations: %s", hasSMTP)
	}

	// 4. /billing: Live Billing Webhook Adapter (Stripe · live)
	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	saveShot("after-wave2-billing-gateway-1440x900.png")
	assertNoOverflow("desktop /billing")
	if hasGW := cdp.evalString(t, `String(Boolean(document.getElementById('billing-gateway-card')) && document.body.innerText.includes('stripe · live'))`); hasGW != "true" {
		t.Fatalf("expected billing gateway card showing stripe · live on /billing: %s", hasGW)
	}

	// Mobile 390x844 checks & captures
	cdp.setViewport(t, 390, 844, true)
	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	saveShot("after-wave2-networking-backing-390x844.png")
	assertNoOverflow("mobile /networking")

	cdp.navigateAndWait(t, baseURL+"/deployments?org_id="+org.OrgID)
	saveShot("after-wave2-deployments-cluster-390x844.png")
	assertNoOverflow("mobile /deployments")

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	saveShot("after-wave2-billing-gateway-390x844.png")
	assertNoOverflow("mobile /billing")
}
