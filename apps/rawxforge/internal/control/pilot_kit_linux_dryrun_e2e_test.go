package control_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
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

func TestPilotKitDisposableLinuxBootstrapAndPreflightDryRun(t *testing.T) {
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("docker not installed; skipping disposable Linux pilot-kit dry run")
	}
	targetImage := "rf-sshd-vps:local"
	if err := exec.Command("docker", "image", "inspect", targetImage).Run(); err != nil {
		targetImage = "rawpress-forge-linux-target:local"
		if err2 := exec.Command("docker", "image", "inspect", targetImage).Run(); err2 != nil {
			t.Skip("neither rf-sshd-vps:local nor rawpress-forge-linux-target:local present; skipping pilot-kit dry run")
		}
	}

	ctx := context.Background()
	baseDir := t.TempDir()
	dataDir := filepath.Join(baseDir, "control-data")
	kitDir := filepath.Join(baseDir, "hostinger-pilot-kit")

	appRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve appRoot: %v", err)
	}
	rawgoRoot, err := filepath.Abs(filepath.Join(appRoot, "..", ".."))
	if err != nil {
		t.Fatalf("resolve rawgoRoot: %v", err)
	}

	// Build rawxforge CLI binary and materialize the complete unpublished pilot kit first
	// (sharing dataDir so the builder Ed25519 keypair in agent.json matches control.Service).
	cliBin := filepath.Join(baseDir, "rawxforge-pilot-cli")
	buildCmd := exec.CommandContext(ctx, "go", "build", "-o", cliBin, "./cmd/rawxforge")
	buildCmd.Dir = appRoot
	if out, berr := buildCmd.CombinedOutput(); berr != nil {
		t.Fatalf("go build rawxforge CLI: %v\n%s", berr, string(out))
	}

	t0Kit := time.Now()
	kitCmd := exec.CommandContext(ctx, cliBin,
		"pilot-kit",
		"--app-root", appRoot,
		"--data-dir", dataDir,
		"--out", kitDir,
		"--server-id", "srv_hostinger_pilot_01",
		"--name", "hostinger-pilot-01",
		"--arch", "amd64",
		"--pilot-domain", "pilot.firstprinciplelab.internal",
		"--rpc-port", "9443",
		"--http-port", "80",
		"--https-port", "443",
	)
	kitOut, err := kitCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("rawxforge pilot-kit failed: %v\n%s", err, string(kitOut))
	}
	kitBuildMS := time.Since(t0Kit).Milliseconds()

	// Verify all 5 kit artifacts, file modes, SHA-256 manifest integrity, and zero raw-token leaks.
	secretRawBytes, err := os.ReadFile(filepath.Join(kitDir, "operator-enrollment-secret.json"))
	if err != nil {
		t.Fatalf("read operator-enrollment-secret.json: %v", err)
	}
	secretStat, err := os.Stat(filepath.Join(kitDir, "operator-enrollment-secret.json"))
	if err != nil || secretStat.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 permissions on operator-enrollment-secret.json, got %v (err=%v)", secretStat.Mode().Perm(), err)
	}
	var opSecret struct {
		ServerID          string `json:"server_id"`
		ServerName        string `json:"server_name"`
		RawBearerToken    string `json:"raw_bearer_token"`
		TokenSHA256       string `json:"token_sha256"`
		BuilderEd25519Pub string `json:"builder_ed25519_pub"`
	}
	if err := json.Unmarshal(secretRawBytes, &opSecret); err != nil {
		t.Fatalf("unmarshal operator-enrollment-secret.json: %v", err)
	}
	if opSecret.ServerID != "srv_hostinger_pilot_01" || opSecret.RawBearerToken == "" || opSecret.TokenSHA256 == "" {
		t.Fatalf("unexpected operator enrollment secret payload: %+v", opSecret)
	}

	manifestBytes, err := os.ReadFile(filepath.Join(kitDir, "pilot-kit-manifest.json"))
	if err != nil {
		t.Fatalf("read pilot-kit-manifest.json: %v", err)
	}
	var kitManifest struct {
		Schema           string            `json:"schema"`
		UnpublishedLocal bool              `json:"unpublished_local"`
		ServerID         string            `json:"server_id"`
		NonRootUser      string            `json:"non_root_user"`
		Files            map[string]string `json:"files"`
	}
	if err := json.Unmarshal(manifestBytes, &kitManifest); err != nil {
		t.Fatalf("unmarshal pilot-kit-manifest.json: %v", err)
	}
	if kitManifest.Schema != "rawx.pilot-kit/v1" || !kitManifest.UnpublishedLocal || kitManifest.NonRootUser != "rawxapp" {
		t.Fatalf("unexpected pilot-kit-manifest.json: %+v", kitManifest)
	}

	for relName, wantSHA := range kitManifest.Files {
		raw, rerr := os.ReadFile(filepath.Join(kitDir, relName))
		if rerr != nil {
			t.Fatalf("missing kit file %s: %v", relName, rerr)
		}
		sum := sha256.Sum256(raw)
		gotSHA := hex.EncodeToString(sum[:])
		if gotSHA != wantSHA {
			t.Fatalf("kit SHA-256 mismatch for %s: got %s want %s", relName, gotSHA, wantSHA)
		}
		if relName != "rawxforge-agent-linux-amd64" && strings.Contains(string(raw), opSecret.RawBearerToken) {
			t.Fatalf("raw bearer token leaked into %s!", relName)
		}
	}
	if strings.Contains(string(manifestBytes), opSecret.RawBearerToken) {
		t.Fatalf("raw bearer token leaked into pilot-kit-manifest.json!")
	}

	// Start control plane over the same dataDir (preserving the builder Ed25519 keypair).
	svc, err := control.New(control.Options{
		AppRoot:            appRoot,
		RawGoRoot:          rawgoRoot,
		DataDir:            dataDir,
		HTTPAddr:           "127.0.0.1:0",
		BootstrapToken:     "rfboot_pilot_dryrun_0123456789abcdef",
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
		"rfboot_pilot_dryrun_0123456789abcdef",
		"pilot-operator@firstprinciplelab.test",
		"Pilot Operator",
		"FirstPrinciple#2026!",
		"Bootstrap Workspace",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}
	org, err := svc.CreateOrganization(ctx, admin, "First Principle Lab Pilot DryRun", "pilot-operator@firstprinciplelab.test", "scale")
	if err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}
	_, adminTokRaw, err := svc.MintAPIToken(ctx, admin, org.OrgID, "pilot-dryrun-cli", domain.RoleOwner, 30)
	if err != nil {
		t.Fatalf("MintAPIToken: %v", err)
	}
	_, ctrlPort, _ := net.SplitHostPort(svc.Addr())
	ctrlBaseURL := "http://127.0.0.1:" + ctrlPort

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

	// =========================================================================
	// Checklist Section 1: Disposable Linux Host Preparation & bootstrap.sh Execution
	// =========================================================================
	cname := fmt.Sprintf("rf-pilot-kit-dryrun-%d", time.Now().UnixNano()%100000)
	rpcPort := reserveFreeLocalTCPPort(t)
	httpPort := reserveFreeLocalTCPPort(t)
	httpsPort := reserveFreeLocalTCPPort(t)
	tcpPort := reserveFreeLocalTCPPort(t)

	runArgs := []string{
		"run", "-d", "--name", cname,
		"--tmpfs", "/var/lib/rawxforge:rw,exec,size=512m",
		"--tmpfs", "/etc/rawxforge:rw,size=8m",
		"--tmpfs", "/tmp:rw,exec,size=256m",
		"--tmpfs", "/var/log:rw,size=64m",
		"--tmpfs", "/root:rw,exec,size=128m",
		"--tmpfs", "/home:rw,exec,size=64m",
		"-p", fmt.Sprintf("127.0.0.1:%d:9443", rpcPort),
		"-p", fmt.Sprintf("127.0.0.1:%d:80", httpPort),
		"-p", fmt.Sprintf("127.0.0.1:%d:443", httpsPort),
		"-p", fmt.Sprintf("127.0.0.1:%d:9100", tcpPort),
		targetImage,
		"sleep", "3600",
	}
	if out, err := exec.Command("docker", runArgs...).CombinedOutput(); err != nil {
		t.Fatalf("docker run %s: %v (%s)", cname, err, string(out))
	}
	t.Cleanup(func() {
		_ = exec.Command("docker", "rm", "-f", cname).Run()
	})

	if out, err := exec.CommandContext(ctx, "docker", "exec", cname, "sh", "-c",
		"id -u rawxapp >/dev/null 2>&1 || useradd -m -s /bin/sh rawxapp").CombinedOutput(); err != nil {
		t.Fatalf("create unprivileged rawxapp user: %v (%s)", err, string(out))
	}

	streamKitFile := func(localName, remotePath string, mode string) {
		t.Helper()
		f, oerr := os.Open(filepath.Join(kitDir, localName))
		if oerr != nil {
			t.Fatalf("open %s: %v", localName, oerr)
		}
		defer func() { _ = f.Close() }()
		cmd := exec.CommandContext(ctx, "docker", "exec", "-i", cname, "sh", "-c",
			fmt.Sprintf("cat > %s && chmod %s %s", remotePath, mode, remotePath))
		cmd.Stdin = f
		if out, cerr := cmd.CombinedOutput(); cerr != nil {
			t.Fatalf("stream %s -> %s: %v (%s)", localName, remotePath, cerr, string(out))
		}
	}
	streamKitFile("rawxforge-agent-linux-amd64", "/root/rawxforge-agent-linux-amd64", "0755")
	streamKitFile("bootstrap.sh", "/root/bootstrap.sh", "0750")

	t0Boot := time.Now()
	bootOutRaw, err := exec.CommandContext(ctx, "docker", "exec", cname, "bash", "-c",
		"cd /root && RAWXFORGE_AGENT_DST=/var/lib/rawxforge/bin/rawxforge-agent bash ./bootstrap.sh").CombinedOutput()
	if err != nil {
		t.Fatalf("execute bootstrap.sh in disposable Linux container: %v\n%s", err, string(bootOutRaw))
	}
	bootMS := time.Since(t0Boot).Milliseconds()
	bootOut := string(bootOutRaw)
	if !strings.Contains(bootOut, "RawXForge Agent Ready") || !strings.Contains(bootOut, "BEGIN CERTIFICATE") {
		t.Fatalf("expected bootstrap.sh readiness banner and TLS PEM, got:\n%s", bootOut)
	}

	certBytes, err := exec.CommandContext(ctx, "docker", "exec", cname, "cat", "/var/lib/rawxforge/agent_cert.pem").CombinedOutput()
	if err != nil || !strings.Contains(string(certBytes), "BEGIN CERTIFICATE") {
		t.Fatalf("read /var/lib/rawxforge/agent_cert.pem: err=%v out=%s", err, string(certBytes))
	}
	permOut, err := exec.CommandContext(ctx, "docker", "exec", cname, "stat", "-c", "%a", "/etc/rawxforge/agent.json").CombinedOutput()
	if err != nil || strings.TrimSpace(string(permOut)) != "600" {
		t.Fatalf("expected 600 mode on /etc/rawxforge/agent.json, got %q (err=%v)", string(permOut), err)
	}

	// =========================================================================
	// Checklist Section 2: Enrollment & Mandatory Staging Pre-Flight Drills
	// =========================================================================
	srv, err := svc.EnrollBYOSServer(
		ctx, admin, org.OrgID,
		"hostinger-pilot-01", "eu-central",
		fmt.Sprintf("127.0.0.1:%d", rpcPort),
		opSecret.RawBearerToken,
		string(certBytes),
	)
	if err != nil {
		t.Fatalf("EnrollBYOSServer(hostinger-pilot-01): %v", err)
	}
	if srv.State != domain.ServerOnline {
		t.Fatalf("expected ServerOnline after bootstrap.sh enrollment, got %s", srv.State)
	}

	hostRep := profiles.DiscoverHostEnvironment(ctx, rawgoRoot)
	repoDir := filepath.Join(baseDir, "rawnode-pilot-staging-repo")
	v1SHA, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", repoDir, hostRep)
	if err != nil {
		t.Fatalf("MaterializeRepresentativeRepo(rawnode): %v", err)
	}
	repoRec, err := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", "Pilot Staging RawNode", "firstprinciplelab/pilot-rawnode", repoDir, "main", "", "", false)
	if err != nil {
		t.Fatalf("ConnectRepository: %v", err)
	}
	proj, err := svc.CreateProject(ctx, admin, org.OrgID, "Hostinger Pilot Staging Qualification", "Rehearses staging-preflight-checklist.md end-to-end")
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	rnSvc, err := svc.CreateService(ctx, admin, domain.Service{
		OrgID:           org.OrgID,
		ProjectID:       proj.ProjectID,
		Name:            "rawnode-pilot-web",
		Framework:       domain.FrameworkRawNode,
		CompositionMode: "mvc",
		RepoID:          repoRec.RepoID,
		Branch:          "main",
	})
	if err != nil {
		t.Fatalf("CreateService: %v", err)
	}

	const stagingDomain = "staging.pilot.firstprinciplelab.internal"
	stgEnv, err := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID:            org.OrgID,
		ProjectID:        proj.ProjectID,
		ServiceID:        rnSvc.ServiceID,
		ServerID:         srv.ServerID,
		Name:             "Staging",
		Kind:             "staging",
		Domain:           stagingDomain,
		AllowRootFixture: false,
		RuntimeUser:      "rawxapp",
	})
	if err != nil {
		t.Fatalf("CreateEnvironment(Staging): %v", err)
	}
	if stgEnv.AllowRootFixture {
		t.Fatalf("expected AllowRootFixture=false on non-root staging environment")
	}

	httpCli := &http.Client{Timeout: 8 * time.Second}
	assertEdgeHTTP := func(hostHeader, path, wantSub string) string {
		t.Helper()
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d%s", httpPort, path), nil)
		req.Host = hostHeader
		resp, herr := httpCli.Do(req)
		if herr != nil {
			t.Fatalf("HTTP GET %s%s: %v", hostHeader, path, herr)
		}
		raw, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("HTTP GET %s%s status=%d body=%s", hostHeader, path, resp.StatusCode, string(raw))
		}
		if wantSub != "" && !strings.Contains(string(raw), wantSub) {
			t.Fatalf("HTTP GET %s%s missing %q in %s", hostHeader, path, wantSub, string(raw))
		}
		return string(raw)
	}

	// 2a. Pin-commit v1 deploy + non-root verification + persistent write
	t0Dep := time.Now()
	op1, err := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{
		OrgID:          org.OrgID,
		EnvID:          stgEnv.EnvID,
		CommitSHA:      v1SHA,
		IdempotencyKey: "pilot-dryrun-v1",
	})
	if err != nil {
		t.Fatalf("TriggerDeployment(v1): %v", err)
	}
	done1 := waitOp(op1.OperationID, 60*time.Second)
	if done1.State != domain.OpSucceeded {
		t.Fatalf("expected v1 deploy succeeded, got %s (%s: %s)", done1.State, done1.ErrorCode, done1.ErrorMessage)
	}
	v1DeployMS := time.Since(t0Dep).Milliseconds()

	h1 := assertEdgeHTTP(stagingDomain, "/healthz", `"release":"v1.0.0"`)
	psOut, _ := exec.CommandContext(ctx, "docker", "exec", cname, "ps", "-eo", "user,args").CombinedOutput()
	if !strings.Contains(string(psOut), "rawxapp") {
		t.Fatalf("expected supervised workload running under non-root rawxapp user, ps output:\n%s\nhealth=%s", string(psOut), h1)
	}

	postReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, fmt.Sprintf("http://127.0.0.1:%d/items", httpPort),
		bytes.NewBufferString(`{"key":"pilot-preflight","value":"Hostinger Staging Kit Rehearsal OK"}`))
	postReq.Host = stagingDomain
	postReq.Header.Set("Content-Type", "application/json")
	postResp, err := httpCli.Do(postReq)
	if err != nil {
		t.Fatalf("POST /items: %v", err)
	}
	_ = postResp.Body.Close()
	if postResp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 Created from /items, got %d", postResp.StatusCode)
	}

	// Issue local ACME TLS certificate for stagingDomain and verify HTTPS 443 serving
	autoRenew := true
	tlsRec, err := svc.IssueDomainTLSWithOptions(ctx, admin, control.IssueDomainTLSInput{
		OrgID:         org.OrgID,
		EnvID:         stgEnv.EnvID,
		Domain:        stagingDomain,
		IssuerMode:    "acme_local_ca",
		ChallengeType: "dns-01",
		ContactEmail:  "pilot-operator@firstprinciplelab.test",
		AutoRenew:     &autoRenew,
	})
	if err != nil || tlsRec.Status != "active" {
		t.Fatalf("IssueDomainTLSWithOptions: rec=%+v err=%v", tlsRec, err)
	}

	httpsCli := &http.Client{
		Timeout: 8 * time.Second,
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{
				MinVersion:         tls.VersionTLS13,
				ServerName:         stagingDomain,
				InsecureSkipVerify: true,
			},
		},
	}
	assertEdgeHTTPS := func(wantSub string) {
		t.Helper()
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("https://127.0.0.1:%d/healthz", httpsPort), nil)
		req.Host = stagingDomain
		resp, herr := httpsCli.Do(req)
		if herr != nil {
			t.Fatalf("HTTPS GET /healthz: %v", herr)
		}
		raw, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), wantSub) {
			t.Fatalf("HTTPS GET /healthz status=%d body=%s", resp.StatusCode, string(raw))
		}
	}
	assertEdgeHTTPS(`"release":"v1.0.0"`)

	// 2b. Healthy v2 update -> Unhealthy v3 candidate rejection drill -> Verified rollback to v1
	v2SHA, err := profiles.CommitRepoReleaseVariant(ctx, domain.FrameworkRawNode, repoDir, "v2.0.0", false, 1, 1)
	if err != nil {
		t.Fatalf("CommitRepoReleaseVariant(v2): %v", err)
	}
	op2, err := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{OrgID: org.OrgID, EnvID: stgEnv.EnvID, CommitSHA: v2SHA})
	if err != nil {
		t.Fatalf("TriggerDeployment(v2): %v", err)
	}
	if done2 := waitOp(op2.OperationID, 60*time.Second); done2.State != domain.OpSucceeded {
		t.Fatalf("expected v2 deploy succeeded, got %s (%s)", done2.State, done2.ErrorMessage)
	}
	_ = assertEdgeHTTP(stagingDomain, "/healthz", `"release":"v2.0.0"`)

	v3BrokenSHA, err := profiles.CommitRepoReleaseVariant(ctx, domain.FrameworkRawNode, repoDir, "v3.0.0-broken", true, 1, 1)
	if err != nil {
		t.Fatalf("CommitRepoReleaseVariant(v3-broken): %v", err)
	}
	op3, err := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{OrgID: org.OrgID, EnvID: stgEnv.EnvID, CommitSHA: v3BrokenSHA})
	if err != nil {
		t.Fatalf("TriggerDeployment(v3-broken): %v", err)
	}
	done3 := waitOp(op3.OperationID, 60*time.Second)
	if done3.State != domain.OpFailed {
		t.Fatalf("expected unhealthy v3 candidate OpFailed, got %s", done3.State)
	}
	_ = assertEdgeHTTP(stagingDomain, "/healthz", `"release":"v2.0.0"`)

	t0RB := time.Now()
	rbOp, err := svc.TriggerRollback(ctx, admin, org.OrgID, stgEnv.EnvID, done1.ReleaseID)
	if err != nil {
		t.Fatalf("TriggerRollback(v1): %v", err)
	}
	if rbDone := waitOp(rbOp.OperationID, 45*time.Second); rbDone.State != domain.OpSucceeded {
		t.Fatalf("expected rollback to v1 succeeded, got %s (%s)", rbDone.State, rbDone.ErrorMessage)
	}
	rbMS := time.Since(t0RB).Milliseconds()
	_ = assertEdgeHTTP(stagingDomain, "/healthz", `"release":"v1.0.0"`)
	_ = assertEdgeHTTP(stagingDomain, "/items", "Hostinger Staging Kit Rehearsal OK")

	// 2c. Verified backup & isolated DR environment restore drill
	bkp, err := svc.CreateVerifiedBackup(ctx, admin, org.OrgID, stgEnv.EnvID)
	if err != nil || !bkp.IntegrityVerified || !bkp.RestoreTested {
		t.Fatalf("CreateVerifiedBackup: bkp=%+v err=%v", bkp, err)
	}
	drEnv, err := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID:            org.OrgID,
		ProjectID:        proj.ProjectID,
		ServiceID:        rnSvc.ServiceID,
		ServerID:         srv.ServerID,
		Name:             "Staging DR",
		Kind:             "staging",
		Domain:           "dr-staging.pilot.firstprinciplelab.internal",
		AllowRootFixture: false,
		RuntimeUser:      "rawxapp",
	})
	if err != nil {
		t.Fatalf("CreateEnvironment(Staging DR): %v", err)
	}
	drDep, err := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{OrgID: org.OrgID, EnvID: drEnv.EnvID, CommitSHA: v1SHA})
	if err != nil {
		t.Fatalf("TriggerDeployment(Staging DR): %v", err)
	}
	if drDone := waitOp(drDep.OperationID, 60*time.Second); drDone.State != domain.OpSucceeded {
		t.Fatalf("expected Staging DR deploy succeeded, got %s (%s)", drDone.State, drDone.ErrorMessage)
	}
	if _, err := svc.RestoreBackupToEnvironment(ctx, admin, org.OrgID, bkp.BackupID, drEnv.EnvID); err != nil {
		t.Fatalf("RestoreBackupToEnvironment: %v", err)
	}
	_ = assertEdgeHTTP("dr-staging.pilot.firstprinciplelab.internal", "/items", "Hostinger Staging Kit Rehearsal OK")

	// =========================================================================
	// Checklist Section 3: Portable Offboarding Export & Supported Detach via CLI
	// =========================================================================
	expReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("%s/api/v1/export?org_id=%s", ctrlBaseURL, org.OrgID), nil)
	expReq.Header.Set("Authorization", "Bearer "+adminTokRaw)
	expResp, err := httpCli.Do(expReq)
	if err != nil {
		t.Fatalf("GET /api/v1/export: %v", err)
	}
	expBytes, _ := io.ReadAll(expResp.Body)
	_ = expResp.Body.Close()
	if expResp.StatusCode != http.StatusOK || len(expBytes) < 512 {
		t.Fatalf("expected non-empty tar.gz offboarding bundle, status=%d bytes=%d", expResp.StatusCode, len(expBytes))
	}
	expSum := sha256.Sum256(expBytes)
	if gotHdr := expResp.Header.Get("X-Archive-SHA256"); gotHdr != hex.EncodeToString(expSum[:]) {
		t.Fatalf("X-Archive-SHA256 mismatch: header=%s actual=%x", gotHdr, expSum)
	}

	prevOut, err := exec.CommandContext(ctx, cliBin,
		"server-detach-preview",
		"--server", ctrlBaseURL,
		"--token", adminTokRaw,
		"--org-id", org.OrgID,
		"--server-id", srv.ServerID,
	).CombinedOutput()
	if err != nil || !strings.Contains(string(prevOut), srv.ServerID) {
		t.Fatalf("server-detach-preview failed: err=%v out=%s", err, string(prevOut))
	}

	detOut, err := exec.CommandContext(ctx, cliBin,
		"server-detach",
		"--server", ctrlBaseURL,
		"--token", adminTokRaw,
		"--org-id", org.OrgID,
		"--server-id", srv.ServerID,
		"--reason", "pilot-kit staging preflight rehearsal complete",
	).CombinedOutput()
	if err != nil {
		t.Fatalf("server-detach CLI failed: %v\n%s", err, string(detOut))
	}

	tokensAfter, err := exec.CommandContext(ctx, "docker", "exec", cname, "cat", "/var/lib/rawxforge/tokens.json").CombinedOutput()
	if err != nil || strings.TrimSpace(string(tokensAfter)) != "[]" {
		t.Fatalf("expected /var/lib/rawxforge/tokens.json wiped to [] after detach, got %q (err=%v)", string(tokensAfter), err)
	}
	if _, err := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{OrgID: org.OrgID, EnvID: stgEnv.EnvID, CommitSHA: v2SHA}); err == nil {
		t.Fatalf("expected post-detach management deployment to be rejected")
	}

	// Verify customer HTTP (80) and HTTPS (443) serving remain 100% live and uninterrupted after detach!
	_ = assertEdgeHTTP(stagingDomain, "/healthz", `"release":"v1.0.0"`)
	_ = assertEdgeHTTP(stagingDomain, "/items", "Hostinger Staging Kit Rehearsal OK")
	assertEdgeHTTPS(`"release":"v1.0.0"`)

	t.Logf("PILOT_KIT_DRYRUN_PASS: image=%s kit_build_ms=%d bootstrap_ms=%d v1_deploy_ms=%d rollback_ms=%d export_bytes=%d server_id=%s",
		targetImage, kitBuildMS, bootMS, v1DeployMS, rbMS, len(expBytes), srv.ServerID)
}
