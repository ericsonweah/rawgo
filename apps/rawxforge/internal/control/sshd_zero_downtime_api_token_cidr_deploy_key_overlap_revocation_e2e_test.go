package control_test

import (
	"bytes"
	"context"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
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

// TestDisposableSSHDZeroDowntimeScopedAPITokenCIDRAndDeployKeyOverlapRotationRevocationE2E
// exercises on a real disposable linux/amd64 OpenSSH container (`rf-sshd-vps:local`) and a real
// authenticated `git-http-backend` smart-HTTP Git server:
//  1. Scoped API Token (`rft_*`) IP/CIDR Binding, Dual-Token Overlap Rotation & Instant Revocation:
//     - Mints `rft_bad_cidr` bound to `198.51.100.0/24`, proving requests from loopback `127.0.0.1`
//       fail closed at the socket boundary (`403 Forbidden`).
//     - Mints `rft_v1` bound to `127.0.0.1/32, ::1/128` (`200 OK`), starts dual-token overlap rotation
//       (`rft_v1` + `rft_v2`), proves both authorize `/api/v1/projects` during grace, finalizes retirement,
//       and proves `rft_v1` fails closed (`401 Unauthorized`) while `rft_v2` remains active (`200 OK`).
//  2. Repository Deploy-Key Dual-Credential Overlap Rotation over Real `git-http-backend`:
//     - Connects `NexosJs` over authenticated smart-HTTP (`gitKeyV1`) + steady co-tenant `RawNode`, deploys `v1.0.0`,
//       and issues RFC 8555 `http-01` ACME TLS 1.3 SNI certificates.
//     - Begins deploy-key overlap (`gitKeyV2` active + `gitKeyV1` `previous_token` in Vault) WHILE upstream Git
//       still only accepts `gitKeyV1` (provider propagation skew), proving live redeploy succeeds via `previous_token`!
//     - Switches upstream Git to `gitKeyV2`, finalizes Vault retirement of `gitKeyV1`, commits `v2.0.0`, and deploys
//       `NexosJs` `v2.0.0` using promoted `rft_v2` + `gitKeyV2` with `0` TLS 1.3 SNI drops!
func TestDisposableSSHDZeroDowntimeScopedAPITokenCIDRAndDeployKeyOverlapRotationRevocationE2E(t *testing.T) {
	for _, bin := range []string{"docker", "ssh-keygen", "ssh", "python3", "git"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s not installed; skipping Scoped API Token CIDR & Deploy-Key Overlap E2E", bin)
		}
	}
	if err := exec.Command("docker", "image", "inspect", "rf-sshd-vps:local").Run(); err != nil {
		t.Skip("rf-sshd-vps:local image not present; skipping Scoped API Token CIDR & Deploy-Key Overlap E2E")
	}

	execPathOut, err := exec.Command("git", "--exec-path").Output()
	if err != nil {
		t.Fatalf("git --exec-path: %v", err)
	}
	gitHTTPBackend := filepath.Join(strings.TrimSpace(string(execPathOut)), "git-http-backend")
	if _, err := os.Stat(gitHTTPBackend); err != nil {
		t.Skipf("git-http-backend not found at %s; skipping", gitHTTPBackend)
	}

	ctx := context.Background()
	baseDir := t.TempDir()
	dataDir := filepath.Join(baseDir, "w93-cred-cp")
	kitDir := filepath.Join(baseDir, "w93-cred-kit")

	appRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve appRoot: %v", err)
	}
	rawgoRoot, err := filepath.Abs(filepath.Join(appRoot, "..", ".."))
	if err != nil {
		t.Fatalf("resolve rawgoRoot: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-w93-cred-cli")
	buildCmd := exec.CommandContext(ctx, "go", "build", "-o", cliBin, "./cmd/rawxforge")
	buildCmd.Dir = appRoot
	if out, berr := buildCmd.CombinedOutput(); berr != nil {
		t.Fatalf("go build rawxforge CLI: %v\n%s", berr, string(out))
	}

	const (
		nexosDomain    = "credrot-nexos.wave93.pilot.internal"
		nodeDomain     = "credrot-node.wave93.pilot.internal"
		hostID         = "srv_sshd_w93_credrot_01"
		agentBinOnHost = "/var/lib/rawxforge/bin/rawxforge-agent"
		gitKeyV1       = "ghp_wave93_deploy_key_v1_0123456789"
		gitKeyV2       = "ghp_wave93_deploy_key_v2_abcdef0123"
		gitKeyRevoked  = "ghp_wave93_deploy_key_v3_unregistered"
	)

	if out, err := exec.CommandContext(ctx, cliBin,
		"pilot-kit",
		"--app-root", appRoot,
		"--data-dir", dataDir,
		"--out", kitDir,
		"--server-id", hostID,
		"--name", "sshd-w93-credrot-01",
		"--arch", "amd64",
		"--pilot-domain", nexosDomain,
	).CombinedOutput(); err != nil {
		t.Fatalf("pilot-kit failed: %v\n%s", err, string(out))
	}

	sshDir := filepath.Join(baseDir, "ephemeral-ssh")
	_ = os.MkdirAll(sshDir, 0o700)
	keyPath := filepath.Join(sshDir, "id_ed25519")
	if out, err := exec.Command("ssh-keygen", "-t", "ed25519", "-N", "", "-f", keyPath, "-q").CombinedOutput(); err != nil {
		t.Fatalf("ssh-keygen: %v (%s)", err, string(out))
	}
	pubKeyBytes, _ := os.ReadFile(keyPath + ".pub")
	knownHostsPath := filepath.Join(sshDir, "known_hosts")

	cname := fmt.Sprintf("rf-sshd-w93-cred-%d", time.Now().UnixNano()%100000)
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
	for time.Now().Before(time.Now().Add(20 * time.Second)) {
		if c, derr := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", sshPort), 500*time.Millisecond); derr == nil {
			_ = c.SetReadDeadline(time.Now().Add(800 * time.Millisecond))
			var banner [16]byte
			n, _ := c.Read(banner[:])
			_ = c.Close()
			if n >= 4 && strings.HasPrefix(string(banner[:n]), "SSH-") {
				break
			}
		}
		time.Sleep(150 * time.Millisecond)
	}

	cutCmd := exec.CommandContext(ctx, "bash", filepath.Join(kitDir, "run-authorized-hostinger-cutover.sh"))
	cutCmd.Env = append(os.Environ(),
		"HOSTINGER_VPS_SSH=root@127.0.0.1",
		fmt.Sprintf("HOSTINGER_SSH_PORT=%d", sshPort),
		"HOSTINGER_SSH_KEY="+keyPath,
		"HOSTINGER_KNOWN_HOSTS="+knownHostsPath,
		"RAWXFORGE_AGENT_DST="+agentBinOnHost,
	)
	if out, err := cutCmd.CombinedOutput(); err != nil {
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
		BootstrapToken:     "rfboot_w93_credrot_0123456789abcdef",
		AllowLocalFixtures: true,
	})
	if err != nil {
		t.Fatalf("control.New: %v", err)
	}
	if err := svc.Start(ctx); err != nil {
		t.Fatalf("svc.Start: %v", err)
	}
	defer func() { _ = svc.Shutdown(context.Background()) }()
	cpBaseURL := "http://" + svc.Addr()

	admin, _, err := svc.BootstrapFirstAdmin(ctx, "rfboot_w93_credrot_0123456789abcdef", "w93-credrot@firstprinciplelab.test", "Wave 93 Credential Architect", "FirstPrinciple#2026!", "Bootstrap Org")
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}
	org, err := svc.CreateOrganization(ctx, admin, "Wave 93 API Token CIDR & Deploy-Key Lab", "w93-credrot@firstprinciplelab.test", "scale")
	if err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}

	srv, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "sshd-w93-credrot-01", "us-east", fmt.Sprintf("127.0.0.1:%d", rpcPort), tokDoc.RawBearerToken, strings.TrimSpace(string(certRaw)))
	if err != nil || srv.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer: %+v err=%v", srv, err)
	}

	_, bootstrapAdminTok, err := svc.MintAPIToken(ctx, admin, org.OrgID, "w93-bootstrap-admin", domain.RoleAdmin, 7)
	if err != nil {
		t.Fatalf("MintAPIToken(bootstrap): %v", err)
	}

	httpCli := &http.Client{Timeout: 10 * time.Second}
	defer httpCli.CloseIdleConnections()

	doTokenJSON := func(bearer, method, path string, reqBody any, out any) int {
		t.Helper()
		var rdr io.Reader
		if reqBody != nil {
			b, _ := json.Marshal(reqBody)
			rdr = bytes.NewReader(b)
		}
		req, _ := http.NewRequestWithContext(ctx, method, cpBaseURL+path, rdr)
		req.Header.Set("Authorization", "Bearer "+bearer)
		req.Header.Set("Content-Type", "application/json")
		resp, rErr := httpCli.Do(req)
		if rErr != nil {
			t.Fatalf("%s %s failed: %v", method, path, rErr)
		}
		raw, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if out != nil && resp.StatusCode < 300 {
			if uErr := json.Unmarshal(raw, out); uErr != nil {
				t.Fatalf("unmarshal %s %s: %v (%s)", method, path, uErr, string(raw))
			}
		}
		return resp.StatusCode
	}

	// =========================================================================
	// Part A: Scoped API Token ("rft_*") Socket CIDR Binding, Overlap & Revocation
	// =========================================================================
	var wrongCIDRMint struct {
		Token    domain.APITokenRecord `json:"token"`
		RawToken string                `json:"raw_token"`
	}
	if code := doTokenJSON(bootstrapAdminTok, http.MethodPost, "/api/v1/api-tokens/mint-scoped", control.MintScopedAPITokenInput{
		OrgID:        org.OrgID,
		Name:         "w93-wrong-cidr-tok",
		ScopedRole:   domain.RoleAdmin,
		TTLDays:      7,
		AllowedCIDRs: []string{"198.51.100.0/24"},
	}, &wrongCIDRMint); code != http.StatusCreated {
		t.Fatalf("mint-scoped(wrong CIDR) failed: code=%d", code)
	}
	// Presenting wrongCIDRMint.RawToken from loopback 127.0.0.1 MUST fail closed with 403 Forbidden!
	if code := doTokenJSON(wrongCIDRMint.RawToken, http.MethodGet, "/api/v1/projects?org_id="+org.OrgID, nil, nil); code != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden when API token is presented outside AllowedCIDRs, got %d", code)
	}

	var loopbackMintV1 struct {
		Token    domain.APITokenRecord `json:"token"`
		RawToken string                `json:"raw_token"`
	}
	if code := doTokenJSON(bootstrapAdminTok, http.MethodPost, "/api/v1/api-tokens/mint-scoped", control.MintScopedAPITokenInput{
		OrgID:        org.OrgID,
		Name:         "w93-loopback-admin-v1",
		ScopedRole:   domain.RoleAdmin,
		TTLDays:      7,
		AllowedCIDRs: []string{"127.0.0.1/32", "::1/128"},
	}, &loopbackMintV1); code != http.StatusCreated {
		t.Fatalf("mint-scoped(loopback v1) failed: code=%d", code)
	}
	apiTokV1 := loopbackMintV1.RawToken
	if code := doTokenJSON(apiTokV1, http.MethodGet, "/api/v1/projects?org_id="+org.OrgID, nil, nil); code != http.StatusOK {
		t.Fatalf("expected 200 OK for loopback CIDR-bound API token v1, got %d", code)
	}

	var rotBegin struct {
		Rotation domain.APITokenOverlapRotationReport `json:"rotation"`
		RawToken string                               `json:"raw_token"`
	}
	if code := doTokenJSON(apiTokV1, http.MethodPost, "/api/v1/api-tokens/"+loopbackMintV1.Token.TokenID+"/rotate-begin", control.BeginAPITokenOverlapInput{
		OrgID:           org.OrgID,
		ReplacementName: "w93-loopback-admin-v2",
		GraceTTLSeconds: 1800,
	}, &rotBegin); code != http.StatusOK || !rotBegin.Rotation.OverlapActive || rotBegin.RawToken == "" {
		t.Fatalf("api-token rotate-begin failed: code=%d resp=%+v", code, rotBegin)
	}
	apiTokV2 := rotBegin.RawToken

	// During overlap: BOTH apiTokV1 and apiTokV2 must authorize control-plane API calls!
	if c1, c2 := doTokenJSON(apiTokV1, http.MethodGet, "/api/v1/projects?org_id="+org.OrgID, nil, nil),
		doTokenJSON(apiTokV2, http.MethodGet, "/api/v1/projects?org_id="+org.OrgID, nil, nil); c1 != http.StatusOK || c2 != http.StatusOK {
		t.Fatalf("expected both API tokens to return 200 during overlap, got c1=%d c2=%d", c1, c2)
	}

	// Finalize API token rotation -> revokes apiTokV1 immediately!
	var rotFin domain.APITokenOverlapRotationReport
	if code := doTokenJSON(apiTokV2, http.MethodPost, "/api/v1/api-tokens/"+loopbackMintV1.Token.TokenID+"/rotate-finalize", map[string]string{
		"org_id":          org.OrgID,
		"active_token_id": rotBegin.Rotation.ActiveTokenID,
	}, &rotFin); code != http.StatusOK || rotFin.OverlapActive || !rotFin.PreviousTokenRevoked {
		t.Fatalf("api-token rotate-finalize failed: code=%d resp=%+v", code, rotFin)
	}
	if code := doTokenJSON(apiTokV1, http.MethodGet, "/api/v1/projects?org_id="+org.OrgID, nil, nil); code != http.StatusUnauthorized {
		t.Fatalf("expected 401 Unauthorized for revoked apiTokV1, got %d", code)
	}
	if code := doTokenJSON(apiTokV2, http.MethodGet, "/api/v1/projects?org_id="+org.OrgID, nil, nil); code != http.StatusOK {
		t.Fatalf("expected 200 OK for promoted apiTokV2 after finalize, got %d", code)
	}

	// =========================================================================
	// Part B: Real Authenticated `git-http-backend` Deploy-Key Dual-Credential Overlap
	// =========================================================================
	gitRoot := filepath.Join(baseDir, "git-smart-root")
	_ = os.MkdirAll(gitRoot, 0o755)
	nexRepoDir := filepath.Join(gitRoot, "credrot-nexos.git")
	nexV1SHA, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkNexosJS, "enterprise", nexRepoDir, svc.HostEnvironment())
	if err != nil {
		t.Fatalf("MaterializeRepresentativeRepo(NexosJS): %v", err)
	}
	_ = exec.Command("git", "-C", nexRepoDir, "config", "http.uploadpack", "true").Run()

	var acceptedGitKeys atomic.Value
	acceptedGitKeys.Store([]string{gitKeyV1})

	gitSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authHdr := strings.TrimSpace(r.Header.Get("Authorization"))
		allowed := acceptedGitKeys.Load().([]string)
		authorized := false
		for _, k := range allowed {
			want := "Basic " + base64.StdEncoding.EncodeToString([]byte("x-access-token:"+k))
			if len(authHdr) == len(want) && subtle.ConstantTimeCompare([]byte(authHdr), []byte(want)) == 1 {
				authorized = true
				break
			}
		}
		if !authorized {
			w.Header().Set("WWW-Authenticate", `Basic realm="RawXForge Git Smart HTTP"`)
			http.Error(w, "unauthorized deploy credential", http.StatusUnauthorized)
			return
		}
		h := &cgi.Handler{
			Path: gitHTTPBackend,
			Env: []string{
				"GIT_PROJECT_ROOT=" + gitRoot,
				"GIT_HTTP_EXPORT_ALL=1",
			},
		}
		h.ServeHTTP(w, r)
	}))
	defer gitSrv.Close()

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

	proj, _ := svc.CreateProject(ctx, admin, org.OrgID, "Wave 93 Credential Rotation Project", "API Token CIDR + Deploy-Key Overlap")
	nexRepo, err := svc.ConnectRepository(ctx, admin, org.OrgID, "github", "Smart-HTTP Nexos Repo", "fpl/w93-credrot-nexos",
		gitSrv.URL+"/credrot-nexos.git", "main", gitKeyV1, "", false)
	if err != nil {
		t.Fatalf("ConnectRepository(Nexos smart-HTTP): %v", err)
	}
	nexSvc, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "credrot-nexos-svc",
		Framework: domain.FrameworkNexosJS, CompositionMode: "enterprise", RepoID: nexRepo.RepoID, Branch: "main",
	})
	nexEnv, _ := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: nexSvc.ServiceID, ServerID: srv.ServerID,
		Name: "Credential Nexos Prod", Kind: "production", Domain: nexosDomain, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})

	nodeRepoDir := filepath.Join(baseDir, "credrot-node-repo")
	nodeV1SHA, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", nodeRepoDir, svc.HostEnvironment())
	if err != nil {
		t.Fatalf("MaterializeRepresentativeRepo(RawNode): %v", err)
	}
	nodeRepo, _ := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", "Steady Node Repo", "fpl/w93-credrot-node", nodeRepoDir, "main", "", "", false)
	nodeSvc, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "credrot-node-svc",
		Framework: domain.FrameworkRawNode, CompositionMode: "mvc", RepoID: nodeRepo.RepoID, Branch: "main",
	})
	nodeEnv, _ := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: nodeSvc.ServiceID, ServerID: srv.ServerID,
		Name: "Steady Node Prod", Kind: "production", Domain: nodeDomain, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})

	_, _ = svc.PutEnvSecret(ctx, admin, org.OrgID, nexEnv.EnvID, "APP_SECRET", "vault_w93_credrot_nexos_secret")
	_, _ = svc.PutEnvSecret(ctx, admin, org.OrgID, nodeEnv.EnvID, "APP_SECRET", "vault_w93_credrot_node_secret")

	for _, dep := range []struct {
		env domain.Environment
		sha string
	}{
		{nexEnv, nexV1SHA},
		{nodeEnv, nodeV1SHA},
	} {
		op, derr := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{
			OrgID: org.OrgID, EnvID: dep.env.EnvID, CommitSHA: dep.sha,
		})
		if derr != nil {
			t.Fatalf("TriggerDeployment(%s v1): %v", dep.env.Name, derr)
		}
		if done := waitOp(op.OperationID); done.State != domain.OpSucceeded {
			t.Fatalf("v1 deploy failed for %s: %+v", dep.env.Name, done)
		}
		auto := true
		if _, terr := svc.IssueDomainTLSWithOptions(ctx, admin, control.IssueDomainTLSInput{
			OrgID: org.OrgID, EnvID: dep.env.EnvID, Domain: dep.env.Domain,
			IssuerMode: "acme_local_ca", ChallengeType: "http-01", ContactEmail: "sec@firstprinciplelab.test", AutoRenew: &auto,
		}); terr != nil {
			t.Fatalf("IssueDomainTLS(%s): %v", dep.env.Domain, terr)
		}
	}

	rootPool := x509.NewCertPool()
	rootPool.AddCert(svc.ActiveACMERootCertificate())
	sniClient := func(sniDomain string) *http.Client {
		return &http.Client{
			Timeout: 4 * time.Second,
			Transport: &http.Transport{
				TLSClientConfig: &tls.Config{
					MinVersion: tls.VersionTLS13,
					MaxVersion: tls.VersionTLS13,
					ServerName: sniDomain,
					RootCAs:    rootPool,
				},
				DialContext: func(dctx context.Context, network, _ string) (net.Conn, error) {
					var d net.Dialer
					return d.DialContext(dctx, network, fmt.Sprintf("127.0.0.1:%d", httpsPort))
				},
			},
		}
	}

	var nexReads, nodeReads, totalDrops atomic.Int64
	stopProbe := make(chan struct{})
	var probeWG sync.WaitGroup
	probeWG.Add(2)
	for _, pr := range []struct {
		dom     string
		counter *atomic.Int64
	}{
		{nexosDomain, &nexReads},
		{nodeDomain, &nodeReads},
	} {
		go func(dom string, ctr *atomic.Int64) {
			defer probeWG.Done()
			cli := sniClient(dom)
			defer cli.CloseIdleConnections()
			for {
				select {
				case <-stopProbe:
					return
				default:
				}
				resp, rErr := cli.Get("https://" + dom + "/healthz")
				if rErr != nil || resp.StatusCode != http.StatusOK {
					totalDrops.Add(1)
				} else {
					_, _ = io.Copy(io.Discard, resp.Body)
					_ = resp.Body.Close()
					ctr.Add(1)
				}
				time.Sleep(25 * time.Millisecond)
			}
		}(pr.dom, pr.counter)
	}

	// 1. Begin deploy-key overlap rotation (Vault stores active=gitKeyV2 + previous_token=gitKeyV1)
	// WHILE upstream Git server still ONLY accepts gitKeyV1 (provider propagation skew)!
	var dkBegin domain.RepoDeployKeyRotationReport
	if code := doTokenJSON(apiTokV2, http.MethodPost, "/api/v1/repos/"+nexRepo.RepoID+"/deploy-key/rotate-begin", control.BeginRepoDeployKeyOverlapInput{
		OrgID:             org.OrgID,
		NextAccessToken:   gitKeyV2,
		OverlapTTLSeconds: 1800,
	}, &dkBegin); code != http.StatusOK || !dkBegin.OverlapActive {
		t.Fatalf("deploy-key rotate-begin failed: code=%d resp=%+v", code, dkBegin)
	}

	skewOp, err := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{
		OrgID: org.OrgID, EnvID: nexEnv.EnvID, CommitSHA: nexV1SHA,
	})
	if err != nil {
		t.Fatalf("TriggerDeployment(skew overlap): %v", err)
	}
	if done := waitOp(skewOp.OperationID); done.State != domain.OpSucceeded {
		t.Fatalf("expected overlap fallback to previous_token (gitKeyV1) to succeed during provider skew, got %+v", done)
	}

	// 2. Upstream Git switches to gitKeyV2 (retiring gitKeyV1) & RawXForge finalizes deploy-key rotation!
	acceptedGitKeys.Store([]string{gitKeyV2})
	var dkFin domain.RepoDeployKeyRotationReport
	if code := doTokenJSON(apiTokV2, http.MethodPost, "/api/v1/repos/"+nexRepo.RepoID+"/deploy-key/rotate-finalize", map[string]string{
		"org_id": org.OrgID,
	}, &dkFin); code != http.StatusOK || dkFin.OverlapActive || !dkFin.PreviousCredentialRetired {
		t.Fatalf("deploy-key rotate-finalize failed: code=%d resp=%+v", code, dkFin)
	}

	// 3. Commit v3.0.0 (3rd release after v1.0.0 initial + v2.0.0 skew-overlap) & trigger live deployment via promoted CIDR-bound apiTokV2 + promoted gitKeyV2!
	nexV3SHA, err := profiles.CommitRepoReleaseVariant(ctx, domain.FrameworkNexosJS, nexRepoDir, "v3.0.0", false, 0, 0)
	if err != nil {
		t.Fatalf("CommitRepoReleaseVariant(Nexos v3): %v", err)
	}
	var deployResp domain.Operation
	if code := doTokenJSON(apiTokV2, http.MethodPost, "/api/v1/deployments", map[string]string{
		"org_id":     org.OrgID,
		"env_id":     nexEnv.EnvID,
		"commit_sha": nexV3SHA,
	}, &deployResp); code != http.StatusAccepted && code != http.StatusOK {
		t.Fatalf("POST /api/v1/deployments via promoted apiTokV2 failed: code=%d", code)
	}
	if done := waitOp(deployResp.OperationID); done.State != domain.OpSucceeded {
		t.Fatalf("v3.0.0 deployment via promoted gitKeyV2 failed: %+v", done)
	}

	nexSNI := sniClient(nexosDomain)
	verResp, err := nexSNI.Get("https://" + nexosDomain + "/version")
	if err != nil || verResp.StatusCode != http.StatusOK {
		t.Fatalf("Nexos /version after v3.0.0 deploy failed: %+v err=%v", verResp, err)
	}
	verBody, _ := io.ReadAll(verResp.Body)
	_ = verResp.Body.Close()
	nexSNI.CloseIdleConnections()
	if !strings.Contains(string(verBody), `"v3.0.0"`) {
		t.Fatalf("expected Nexos TLS 1.3 SNI /version to serve v3.0.0, got %s", string(verBody))
	}

	// 4. Revoke gitKeyV2 on upstream Git server -> prove checkout fails closed while running v3.0.0 stays 100% live!
	acceptedGitKeys.Store([]string{gitKeyRevoked})
	revOp, err := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{
		OrgID: org.OrgID, EnvID: nexEnv.EnvID, CommitSHA: nexV3SHA,
	})
	if err != nil {
		t.Fatalf("TriggerDeployment(revoked gitKey): %v", err)
	}
	if done := waitOp(revOp.OperationID); done.State != domain.OpFailed {
		t.Fatalf("expected deployment with revoked upstream deploy key to fail closed, got %+v", done)
	}

	// Co-verify Wave 93 HostAgent RPCs (ReverseFactor 593rd & OrlinLinMinCost 594th) on the OpenSSH host!
	rfProof, err := svc.RunOrgReverseFactorCertify(ctx, admin, control.RunReverseFactorInput{
		OrgID: org.OrgID, ServerID: srv.ServerID, ScannerName: "sshd-credrot-593rd", Preset: "clean_reverse_factor_dawg_lsm",
	})
	if err != nil || !rfProof.HostAgentVerified || !rfProof.GateReverseFactorSafe {
		t.Fatalf("ReverseFactor(593rd) HostAgent RPC failed: %+v err=%v", rfProof, err)
	}
	olProof, err := svc.RunOrgOrlinLinMinCostCertify(ctx, admin, control.RunOrlinLinMinCostInput{
		OrgID: org.OrgID, ServerID: srv.ServerID, TopologyName: "sshd-credrot-594th", Preset: "orlin_strongly_poly_optimal",
	})
	if err != nil || !olProof.HostAgentVerified || !olProof.GateOrlinLinMinCostSafe {
		t.Fatalf("OrlinLinMinCost(594th) HostAgent RPC failed: %+v err=%v", olProof, err)
	}

	close(stopProbe)
	probeWG.Wait()
	if drops := totalDrops.Load(); drops != 0 {
		t.Fatalf("expected 0 TLS 1.3 SNI drops across Scoped API Token CIDR & Deploy-Key Overlap Rotation, got %d", drops)
	}
	t.Logf("PASS: Zero-Downtime Scoped API Token CIDR + Deploy-Key Overlap Rotation & Revocation E2E (nexReads=%d, nodeReads=%d, drops=0)",
		nexReads.Load(), nodeReads.Load())
}
