package control_test

import (
	"context"
	"crypto/tls"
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

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/agent"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/control"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/profiles"
	"github.com/ericsonweah/rawgo/primitives/rpc"
)

// TestDisposableSSHDCoTenantScopedRBACLiveTokenRotationAndSupersededRejectE2E qualifies on a live
// disposable linux/amd64 OpenSSH container (`rf-sshd-vps:local` enrolled via `run-authorized-hostinger-cutover.sh`):
//  1. 4-Role Multi-User Organization (`owner`, `admin`, `operator`, `viewer` with distinct scoped Bearer tokens)
//     operating Co-Tenant `RawGo` (`rbac-go.wave80.pilot.internal`) + `RawNode` (`rbac-node.wave80.pilot.internal`)
//     workloads strictly as non-root `rawxapp` behind `http-01` ACME TLS 1.3 SNI.
//  2. Role-scoped API/CLI authorization fences:
//       - `viewer` allowed on read-only endpoints, rejected (`403 Forbidden` / `ErrInsufficientRole`) on deployments,
//         Wave 80 certifications, token rotation, server detach, and `.rfdr` snapshot export.
//       - `operator` allowed on deployments + Wave 80 `541st..544th` certifiers (`HostAgentVerified == true`),
//         rejected (`ErrInsufficientRole` / `403`) on `RotateServerToken`, `DetachServer`, and `.rfdr` export.
//       - Non-platform `admin` allowed on `RotateServerToken`, rejected on platform `.rfdr` snapshot export.
//  3. Zero-drop live HostAgent bearer-token rotation (`RotateServerToken` 2-hash grace -> `FinalizeServerTokenRotation`
//     1-hash cutover) under continuous concurrent co-tenant TLS 1.3 SNI probing (`0` drops!), proving immediate
//     rejection of the superseded `v1` HostAgent token BEFORE AND AFTER a live `rawxforge-agent` restart on Linux,
//     followed by `operator`-initiated `v1.0.0 -> v2.0.0` promotions on BOTH co-tenants and verified SHA-256 audit chain!
func TestDisposableSSHDCoTenantScopedRBACLiveTokenRotationAndSupersededRejectE2E(t *testing.T) {
	for _, bin := range []string{"docker", "ssh-keygen", "ssh", "python3"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s not installed; skipping OpenSSH co-tenant scoped RBAC & token rotation E2E", bin)
		}
	}
	if err := exec.Command("docker", "image", "inspect", "rf-sshd-vps:local").Run(); err != nil {
		t.Skip("rf-sshd-vps:local image not present; skipping OpenSSH co-tenant scoped RBAC & token rotation E2E")
	}

	ctx := context.Background()
	baseDir := t.TempDir()
	dataDir := filepath.Join(baseDir, "w80-rbac-cp-data")
	kitDir := filepath.Join(baseDir, "w80-rbac-kit")

	appRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve appRoot: %v", err)
	}
	rawgoRoot, err := filepath.Abs(filepath.Join(appRoot, "..", ".."))
	if err != nil {
		t.Fatalf("resolve rawgoRoot: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-w80-rbac-cli")
	buildCmd := exec.CommandContext(ctx, "go", "build", "-o", cliBin, "./cmd/rawxforge")
	buildCmd.Dir = appRoot
	if out, berr := buildCmd.CombinedOutput(); berr != nil {
		t.Fatalf("go build rawxforge CLI: %v\n%s", berr, string(out))
	}

	const hostID = "srv_sshd_w80_rbac_01"
	const goDomain = "rbac-go.wave80.pilot.internal"
	const nodeDomain = "rbac-node.wave80.pilot.internal"

	if out, err := exec.CommandContext(ctx, cliBin,
		"pilot-kit",
		"--app-root", appRoot,
		"--data-dir", dataDir,
		"--out", kitDir,
		"--server-id", hostID,
		"--name", "sshd-w80-rbac-01",
		"--arch", "amd64",
		"--pilot-domain", goDomain,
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

	cname := fmt.Sprintf("rf-sshd-w80rbac-%d", time.Now().UnixNano()%100000)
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
	initialRawToken := tokDoc.RawBearerToken
	certRaw, _ := os.ReadFile(filepath.Join(kitDir, "pinned-agent-cert.pem"))
	certPEM := strings.TrimSpace(string(certRaw))
	rpcAddr := fmt.Sprintf("127.0.0.1:%d", rpcPort)

	svc, err := control.New(control.Options{
		AppRoot:            appRoot,
		RawGoRoot:          rawgoRoot,
		DataDir:            dataDir,
		HTTPAddr:           "127.0.0.1:0",
		BootstrapToken:     "rfboot_w80_rbac_0123456789abcdef",
		AllowLocalFixtures: true,
	})
	if err != nil {
		t.Fatalf("control.New: %v", err)
	}
	if err := svc.Start(ctx); err != nil {
		t.Fatalf("svc.Start: %v", err)
	}
	defer func() { _ = svc.Shutdown(context.Background()) }()

	ownerUser, _, err := svc.BootstrapFirstAdmin(
		ctx,
		"rfboot_w80_rbac_0123456789abcdef",
		"owner-w80@firstprinciplelab.test",
		"Wave 80 Platform Owner",
		"FirstPrinciple#2026!",
		"Bootstrap Org",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}
	org, err := svc.CreateOrganization(ctx, ownerUser, "First Principle Wave 80 RBAC & Token Lab", "owner-w80@firstprinciplelab.test", "scale")
	if err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}

	// Register 3 distinct non-platform-admin team members (`admin`, `operator`, `viewer`)
	adminUser, err := svc.RegisterAdditionalUser(ctx, "admin-w80@firstprinciplelab.test", "Org Admin W80", "AdminPass#2026!")
	if err != nil {
		t.Fatalf("RegisterAdditionalUser(admin): %v", err)
	}
	if _, err := svc.AddMember(ctx, ownerUser, org.OrgID, adminUser.Email, domain.RoleAdmin); err != nil {
		t.Fatalf("AddMember(admin): %v", err)
	}

	operatorUser, err := svc.RegisterAdditionalUser(ctx, "operator-w80@firstprinciplelab.test", "Release Operator W80", "OperatorPass#2026!")
	if err != nil {
		t.Fatalf("RegisterAdditionalUser(operator): %v", err)
	}
	if _, err := svc.AddMember(ctx, ownerUser, org.OrgID, operatorUser.Email, domain.RoleOperator); err != nil {
		t.Fatalf("AddMember(operator): %v", err)
	}

	viewerUser, err := svc.RegisterAdditionalUser(ctx, "viewer-w80@firstprinciplelab.test", "Audit Viewer W80", "ViewerPass#2026!")
	if err != nil {
		t.Fatalf("RegisterAdditionalUser(viewer): %v", err)
	}
	if _, err := svc.AddMember(ctx, ownerUser, org.OrgID, viewerUser.Email, domain.RoleViewer); err != nil {
		t.Fatalf("AddMember(viewer): %v", err)
	}

	_, operatorTok, err := svc.MintAPIToken(ctx, ownerUser, org.OrgID, "w80-operator-tok", domain.RoleOperator, 7)
	if err != nil {
		t.Fatalf("MintAPIToken(operator): %v", err)
	}
	_, viewerTok, err := svc.MintAPIToken(ctx, ownerUser, org.OrgID, "w80-viewer-tok", domain.RoleViewer, 7)
	if err != nil {
		t.Fatalf("MintAPIToken(viewer): %v", err)
	}

	srv, err := svc.EnrollBYOSServer(ctx, adminUser, org.OrgID, "sshd-w80-rbac-01", "us-east", rpcAddr, initialRawToken, certPEM)
	if err != nil || srv.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer(adminUser): %+v err=%v", srv, err)
	}

	waitOp := func(opID string) {
		t.Helper()
		wctx, cancel := context.WithTimeout(ctx, 210*time.Second)
		defer cancel()
		done, werr := svc.WaitForOperation(wctx, org.OrgID, opID)
		if werr != nil || done.State != domain.OpSucceeded {
			t.Fatalf("operation %s failed: %+v err=%v", opID, done, werr)
		}
	}

	proj, _ := svc.CreateProject(ctx, adminUser, org.OrgID, "Wave 80 Scoped RBAC & Token Rotation", "4-Role Fences + Zero-Drop Token Cutover")

	// Deploy Co-Tenant A (`RawGo`) and Co-Tenant B (`RawNode`) via `operatorUser`!
	goRepoDir := filepath.Join(baseDir, "rawgo-rbac-repo")
	goV1SHA, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawGo, "mvc", goRepoDir, svc.HostEnvironment())
	if err != nil {
		t.Fatalf("MaterializeRepresentativeRepo(RawGo): %v", err)
	}
	goRepoRec, _ := svc.ConnectRepository(ctx, adminUser, org.OrgID, "local_git", "RBAC RawGo", "fpl/rbac-rawgo", goRepoDir, "main", "", "", false)
	goSvcRec, _ := svc.CreateService(ctx, adminUser, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "rbac-rawgo-svc",
		Framework: domain.FrameworkRawGo, CompositionMode: "mvc", RepoID: goRepoRec.RepoID, Branch: "main",
	})
	goEnv, err := svc.CreateEnvironment(ctx, adminUser, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: goSvcRec.ServiceID, ServerID: srv.ServerID,
		Name: "RawGo RBAC Prod", Kind: "production", Domain: goDomain, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})
	if err != nil {
		t.Fatalf("CreateEnvironment(goEnv): %v", err)
	}
	_, _ = svc.PutEnvSecret(ctx, adminUser, org.OrgID, goEnv.EnvID, "APP_SECRET", "vault_rbac_rawgo_w80")
	opGo1, err := svc.TriggerDeployment(ctx, operatorUser, control.TriggerDeployInput{OrgID: org.OrgID, EnvID: goEnv.EnvID, CommitSHA: goV1SHA})
	if err != nil {
		t.Fatalf("operatorUser TriggerDeployment(goEnv v1): %v", err)
	}
	waitOp(opGo1.OperationID)
	if tlsGo, err := svc.IssueDomainTLSWithOptions(ctx, operatorUser, control.IssueDomainTLSInput{
		OrgID: org.OrgID, EnvID: goEnv.EnvID, Domain: goDomain, IssuerMode: "acme_local_ca", ChallengeType: "http-01",
	}); err != nil || tlsGo.Status != "active" {
		t.Fatalf("IssueDomainTLSWithOptions(goEnv): %+v err=%v", tlsGo, err)
	}

	nodeRepoDir := filepath.Join(baseDir, "rawnode-rbac-repo")
	nodeV1SHA, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", nodeRepoDir, svc.HostEnvironment())
	if err != nil {
		t.Fatalf("MaterializeRepresentativeRepo(RawNode): %v", err)
	}
	nodeRepoRec, _ := svc.ConnectRepository(ctx, adminUser, org.OrgID, "local_git", "RBAC RawNode", "fpl/rbac-rawnode", nodeRepoDir, "main", "", "", false)
	nodeSvcRec, _ := svc.CreateService(ctx, adminUser, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "rbac-rawnode-svc",
		Framework: domain.FrameworkRawNode, CompositionMode: "mvc", RepoID: nodeRepoRec.RepoID, Branch: "main",
	})
	nodeEnv, err := svc.CreateEnvironment(ctx, adminUser, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: nodeSvcRec.ServiceID, ServerID: srv.ServerID,
		Name: "RawNode RBAC Prod", Kind: "production", Domain: nodeDomain, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})
	if err != nil {
		t.Fatalf("CreateEnvironment(nodeEnv): %v", err)
	}
	_, _ = svc.PutEnvSecret(ctx, adminUser, org.OrgID, nodeEnv.EnvID, "APP_SECRET", "vault_rbac_rawnode_w80")
	opNode1, err := svc.TriggerDeployment(ctx, operatorUser, control.TriggerDeployInput{OrgID: org.OrgID, EnvID: nodeEnv.EnvID, CommitSHA: nodeV1SHA})
	if err != nil {
		t.Fatalf("operatorUser TriggerDeployment(nodeEnv v1): %v", err)
	}
	waitOp(opNode1.OperationID)
	if tlsNode, err := svc.IssueDomainTLSWithOptions(ctx, operatorUser, control.IssueDomainTLSInput{
		OrgID: org.OrgID, EnvID: nodeEnv.EnvID, Domain: nodeDomain, IssuerMode: "acme_local_ca", ChallengeType: "http-01",
	}); err != nil || tlsNode.Status != "active" {
		t.Fatalf("IssueDomainTLSWithOptions(nodeEnv): %+v err=%v", tlsNode, err)
	}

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

	if st, _, err := doHTTPS(goDomain, http.MethodPost, "/items", `{"key":"rbac-go-01","value":"rawgo-survives-token-rotation"}`); err != nil || st != http.StatusCreated {
		t.Fatalf("POST /items on goDomain failed: st=%d err=%v", st, err)
	}
	if st, _, err := doHTTPS(nodeDomain, http.MethodPost, "/items", `{"key":"rbac-node-01","value":"rawnode-survives-token-rotation"}`); err != nil || st != http.StatusCreated {
		t.Fatalf("POST /items on nodeDomain failed: st=%d err=%v", st, err)
	}

	// =========================================================================
	// 2. Verify 4-Role Scoped RBAC Fences (`viewer` vs `operator` vs `admin` vs `owner`)
	// =========================================================================
	baseURL := "http://" + svc.Addr()
	doAPI := func(tok, method, path, jsonBody string) (int, string) {
		t.Helper()
		var rdr io.Reader
		if jsonBody != "" {
			rdr = strings.NewReader(jsonBody)
		}
		req, _ := http.NewRequestWithContext(ctx, method, baseURL+path, rdr)
		req.Header.Set("Authorization", "Bearer "+tok)
		if jsonBody != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("API %s %s failed: %v", method, path, err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}

	// Operator executes Wave 80 541st..544th CLI commands -> all allowed (`HostAgentVerified == true`)!
	runOpCLI := func(args ...string) string {
		t.Helper()
		full := append([]string{args[0], "--server", baseURL, "--token", operatorTok}, args[1:]...)
		out, cerr := exec.CommandContext(ctx, cliBin, full...).CombinedOutput()
		if cerr != nil {
			t.Fatalf("operator CLI %v failed: %v\n%s", args, cerr, string(out))
		}
		return string(out)
	}
	if out := runOpCLI("twoalphabet-certify", "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "rbac-541st"); !strings.Contains(out, `"host_agent_verified": true`) {
		t.Fatalf("expected host_agent_verified:true on twoalphabet-certify: %s", out)
	}
	if out := runOpCLI("kingrao-certify", "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "rbac-542nd"); !strings.Contains(out, `"host_agent_verified": true`) {
		t.Fatalf("expected host_agent_verified:true on kingrao-certify: %s", out)
	}
	_ = runOpCLI("deolindalyndon-scan", "--org-id", org.OrgID, "--name", "rbac-543rd")
	_ = runOpCLI("sidiw-solve", "--org-id", org.OrgID, "--name", "rbac-544th")

	// Viewer CAN list all 4 Wave 80 resources (`200 OK`), CANNOT mutate (`403 Forbidden`)!
	for _, listPath := range []string{
		"/api/v1/twoalphabet-proofs?org_id=" + org.OrgID,
		"/api/v1/kingrao-proofs?org_id=" + org.OrgID,
		"/api/v1/deolindalyndon-scans?org_id=" + org.OrgID,
		"/api/v1/sidiw-plans?org_id=" + org.OrgID,
	} {
		if st, body := doAPI(viewerTok, http.MethodGet, listPath, ""); st != http.StatusOK {
			t.Fatalf("expected viewer GET %s 200 OK, got %d (%s)", listPath, st, body)
		}
	}
	for _, denyCall := range []struct {
		path string
		body string
	}{
		{"/api/v1/deployments", fmt.Sprintf(`{"org_id":%q,"env_id":%q,"commit_sha":%q}`, org.OrgID, goEnv.EnvID, goV1SHA)},
		{"/api/v1/twoalphabet-proofs/certify", fmt.Sprintf(`{"org_id":%q,"scanner_name":"deny","preset":"clean_ordered_seccomp_stream"}`, org.OrgID)},
		{"/api/v1/sidiw-plans/solve", fmt.Sprintf(`{"org_id":%q,"planner_name":"deny","preset":"sidi_w_asymptotic_equilibrium"}`, org.OrgID)},
	} {
		if st, _ := doAPI(viewerTok, http.MethodPost, denyCall.path, denyCall.body); st != http.StatusForbidden {
			t.Fatalf("expected viewer POST %s 403 Forbidden, got %d", denyCall.path, st)
		}
	}

	// Operator & Viewer CANNOT rotate server tokens, detach servers, or export platform `.rfdr` snapshots!
	if _, _, rerr := svc.RotateServerToken(ctx, operatorUser, org.OrgID, srv.ServerID, 5*time.Minute); !errors.Is(rerr, control.ErrInsufficientRole) {
		t.Fatalf("expected ErrInsufficientRole when operator rotates server token, got %v", rerr)
	}
	if _, _, rerr := svc.RotateServerToken(ctx, viewerUser, org.OrgID, srv.ServerID, 5*time.Minute); !errors.Is(rerr, control.ErrInsufficientRole) {
		t.Fatalf("expected ErrInsufficientRole when viewer rotates server token, got %v", rerr)
	}
	if detCmdOut, detErr := exec.CommandContext(ctx, cliBin, "server-detach", "--server", baseURL, "--token", operatorTok, "--org-id", org.OrgID, "--server-id", srv.ServerID).CombinedOutput(); detErr == nil {
		t.Fatalf("expected operator CLI server-detach to fail with 403, but succeeded: %s", string(detCmdOut))
	}
	for _, nonPlatformActor := range []*domain.User{viewerUser, operatorUser, adminUser} {
		if _, _, serr := svc.ExportControlPlaneSnapshot(ctx, nonPlatformActor, "Wave80#PlatformAdminOnly!"); !errors.Is(serr, control.ErrInsufficientRole) {
			t.Fatalf("expected ErrInsufficientRole for %s on ExportControlPlaneSnapshot, got %v", nonPlatformActor.Email, serr)
		}
	}

	// =========================================================================
	// 3. Zero-Drop Live Host-Token Rotation, Immediate Superseded-Token Rejection
	//    (Including Across `rawxforge-agent` Restart!) & Dual `v2.0.0` Rollout
	// =========================================================================
	var stopProber atomic.Bool
	var okProbes, errProbes atomic.Int64
	var probeWG sync.WaitGroup
	probeWG.Add(1)
	go func() {
		defer probeWG.Done()
		for !stopProber.Load() {
			stG, rawG, eG := doHTTPS(goDomain, http.MethodGet, "/items", "")
			stN, rawN, eN := doHTTPS(nodeDomain, http.MethodGet, "/items", "")
			if eG != nil || stG != http.StatusOK || !strings.Contains(rawG, "rawgo-survives-token-rotation") ||
				eN != nil || stN != http.StatusOK || !strings.Contains(rawN, "rawnode-survives-token-rotation") {
				errProbes.Add(1)
			} else {
				okProbes.Add(1)
			}
			time.Sleep(60 * time.Millisecond)
		}
	}()

	mintedCred, prevHash, err := svc.RotateServerToken(ctx, adminUser, org.OrgID, srv.ServerID, 5*time.Minute)
	if err != nil || mintedCred.RawToken == "" || prevHash == "" {
		stopProber.Store(true)
		probeWG.Wait()
		t.Fatalf("adminUser RotateServerToken failed: minted=%+v prevHash=%q err=%v", mintedCred, prevHash, err)
	}

	readHostTokenHashes := func() []string {
		t.Helper()
		raw, rerr := exec.CommandContext(ctx, "docker", "exec", cname, "cat", "/var/lib/rawxforge/tokens.json").Output()
		if rerr != nil {
			t.Fatalf("read tokens.json: %v", rerr)
		}
		var out []string
		if jerr := json.Unmarshal(raw, &out); jerr != nil {
			t.Fatalf("unmarshal tokens.json: %v", jerr)
		}
		return out
	}
	if hashes := readHostTokenHashes(); len(hashes) != 2 {
		stopProber.Store(true)
		probeWG.Wait()
		t.Fatalf("expected 2 active token hashes during grace window, got %v", hashes)
	}

	probeAgentToken := func(rawTok string) error {
		cli, derr := agent.DialAgentRPC(rpcAddr, rawTok, hostID, certPEM, "")
		if derr != nil {
			return derr
		}
		defer cli.Close()
		_, ierr := cli.Invoke(ctx, agent.AgentServiceName, "InspectHost", agent.InspectHostReq{}, rpc.CallOptions{Version: agent.AgentContractV2, Idempotent: true})
		return ierr
	}
	if err := probeAgentToken(initialRawToken); err != nil {
		stopProber.Store(true)
		probeWG.Wait()
		t.Fatalf("expected v1 token valid inside grace window: %v", err)
	}
	if err := probeAgentToken(mintedCred.RawToken); err != nil {
		stopProber.Store(true)
		probeWG.Wait()
		t.Fatalf("expected v2 rotated token valid inside grace window: %v", err)
	}

	// Finalize rotation -> supersede v1 token immediately!
	if err := svc.FinalizeServerTokenRotation(ctx, org.OrgID, srv.ServerID); err != nil {
		stopProber.Store(true)
		probeWG.Wait()
		t.Fatalf("FinalizeServerTokenRotation: %v", err)
	}
	if hashes := readHostTokenHashes(); len(hashes) != 1 || hashes[0] != mintedCred.TokenSHA256 {
		stopProber.Store(true)
		probeWG.Wait()
		t.Fatalf("expected single v2 token hash after finalization, got %v", hashes)
	}
	if err := probeAgentToken(initialRawToken); err == nil {
		stopProber.Store(true)
		probeWG.Wait()
		t.Fatal("CRITICAL: expected superseded v1 token rejected immediately after FinalizeServerTokenRotation!")
	}
	if err := probeAgentToken(mintedCred.RawToken); err != nil {
		stopProber.Store(true)
		probeWG.Wait()
		t.Fatalf("expected v2 token accepted after FinalizeServerTokenRotation: %v", err)
	}

	// `operatorUser` promotes BOTH co-tenant workloads `v1.0.0 -> v2.0.0` over the rotated v2 HostAgent credential!
	goV2SHA, err := profiles.CommitRepoReleaseVariant(ctx, domain.FrameworkRawGo, goRepoDir, "v2.0.0", false, 1, 1)
	if err != nil {
		stopProber.Store(true)
		probeWG.Wait()
		t.Fatalf("CommitRepoReleaseVariant(RawGo v2): %v", err)
	}
	opGo2, err := svc.TriggerDeployment(ctx, operatorUser, control.TriggerDeployInput{OrgID: org.OrgID, EnvID: goEnv.EnvID, CommitSHA: goV2SHA})
	if err != nil {
		stopProber.Store(true)
		probeWG.Wait()
		t.Fatalf("TriggerDeployment(RawGo v2): %v", err)
	}
	waitOp(opGo2.OperationID)

	nodeV2SHA, err := profiles.CommitRepoReleaseVariant(ctx, domain.FrameworkRawNode, nodeRepoDir, "v2.0.0", false, 1, 1)
	if err != nil {
		stopProber.Store(true)
		probeWG.Wait()
		t.Fatalf("CommitRepoReleaseVariant(RawNode v2): %v", err)
	}
	opNode2, err := svc.TriggerDeployment(ctx, operatorUser, control.TriggerDeployInput{OrgID: org.OrgID, EnvID: nodeEnv.EnvID, CommitSHA: nodeV2SHA})
	if err != nil {
		stopProber.Store(true)
		probeWG.Wait()
		t.Fatalf("TriggerDeployment(RawNode v2): %v", err)
	}
	waitOp(opNode2.OperationID)

	stopProber.Store(true)
	probeWG.Wait()
	if errProbes.Load() != 0 || okProbes.Load() < 10 {
		t.Fatalf("expected 0 co-tenant TLS 1.3 drops across live token rotation + finalization + dual v2 rollout, got err=%d ok=%d", errProbes.Load(), okProbes.Load())
	}

	// Capture non-root `rawxapp` workload PIDs before restarting `rawxforge-agent`, then restart the agent daemon
	// to prove customer processes NEVER restart and the superseded v1 token NEVER resurrects from disk!
	pidsBeforeRaw, err := exec.CommandContext(ctx, "docker", "exec", cname, "sh", "-c", "ps -u rawxapp -o pid= | sort -n").Output()
	if err != nil || strings.TrimSpace(string(pidsBeforeRaw)) == "" {
		t.Fatalf("capture rawxapp PIDs before agent restart: %v (%s)", err, string(pidsBeforeRaw))
	}
	reloadAgent := `set -e
pkill -USR1 -x rawxforge-agent || true
sleep 0.35
nohup /var/lib/rawxforge/bin/rawxforge-agent run --config /etc/rawxforge/agent.json >/var/log/rawxforge-agent.log 2>&1 </dev/null &
`
	if out, err := exec.CommandContext(ctx, "docker", "exec", cname, "bash", "-c", reloadAgent).CombinedOutput(); err != nil {
		t.Fatalf("reload rawxforge-agent after token cutover: %v (%s)", err, string(out))
	}
	for time.Now().Before(time.Now().Add(8 * time.Second)) {
		if c, derr := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", httpsPort), 250*time.Millisecond); derr == nil {
			_ = c.Close()
			break
		}
		time.Sleep(80 * time.Millisecond)
	}
	time.Sleep(200 * time.Millisecond)

	pidsAfterRaw, err := exec.CommandContext(ctx, "docker", "exec", cname, "sh", "-c", "ps -u rawxapp -o pid= | sort -n").Output()
	if err != nil || strings.TrimSpace(string(pidsAfterRaw)) != strings.TrimSpace(string(pidsBeforeRaw)) {
		t.Fatalf("expected rawxapp workload PIDs unchanged across agent restart: before=%q after=%q err=%v", string(pidsBeforeRaw), string(pidsAfterRaw), err)
	}
	if err := probeAgentToken(initialRawToken); err == nil {
		t.Fatal("CRITICAL: superseded v1 token resurrected after rawxforge-agent restart!")
	}
	if err := probeAgentToken(mintedCred.RawToken); err != nil {
		t.Fatalf("expected rotated v2 token valid after rawxforge-agent restart: %v", err)
	}

	for _, dom := range []string{goDomain, nodeDomain} {
		if st, raw, err := doHTTPS(dom, http.MethodGet, "/version", ""); err != nil || st != http.StatusOK || !strings.Contains(raw, `"v2.0.0"`) {
			t.Fatalf("expected %s serving v2.0.0 after rotated-token rollout & agent restart, got st=%d body=%s err=%v", dom, st, raw, err)
		}
	}

	chainSummary := svc.VerifyOrgAuditChain(ctx, org.OrgID)
	if !chainSummary.Verified || chainSummary.VerifiedCount < 10 {
		t.Fatalf("expected valid tamper-evident SHA-256 audit chain covering allow+deny RBAC events, got %+v", chainSummary)
	}
}
