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
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/control"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/profiles"
)

// TestDisposableSSHDDualControlJITFreezeAndSchemaMigrationGateE2E exercises on disposable OpenSSH linux/amd64:
//  1. Peer-approved HMAC-SHA256 Just-In-Time (JIT) privilege elevation (`RoleViewer -> RoleOperator`), self-approval denial, live Linux deployment under active JIT lease, and immediate revocation enforcement (`RevokeJITAccessGrant`).
//  2. Active production Change-Freeze guardrail (`ErrChangeFreezeActive`) + audited emergency Break-Glass override (`BreakGlassReason >= 12` chars).
//  3. Dual-control 4-eyes peer approval (`ErrPeerApprovalRequired`), strict initiator self-approval rejection (`admin` vs `peerAdmin`), and automatic queued rollout dispatch upon quorum satisfaction (`Status == "executed"`).
//  4. Pre-cutover SQL Schema Migration Gate (`RegisterOrRunSchemaMigration`): destructive `DROP TABLE` hazard rejection, unapplied migration pre-cutover block, fenced on-host `ExecuteSchemaMigration` (`FencingToken > 0`), `v2.0.0` (`AppSchemaVersion: 2`) cutover, and `HostAgent` forward-schema downgrade rollback fence!
func TestDisposableSSHDDualControlJITFreezeAndSchemaMigrationGateE2E(t *testing.T) {
	for _, bin := range []string{"docker", "ssh-keygen", "ssh"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s not installed; skipping OpenSSH dual-control JIT + freeze + migration gate E2E", bin)
		}
	}
	if err := exec.Command("docker", "image", "inspect", "rf-sshd-vps:local").Run(); err != nil {
		t.Skip("rf-sshd-vps:local image not present; skipping OpenSSH dual-control JIT + freeze + migration gate E2E")
	}

	ctx := context.Background()
	baseDir := t.TempDir()
	dataDir := filepath.Join(baseDir, "gov-control-data")
	kitDir := filepath.Join(baseDir, "gov-kit")

	appRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve appRoot: %v", err)
	}
	rawgoRoot, err := filepath.Abs(filepath.Join(appRoot, "..", ".."))
	if err != nil {
		t.Fatalf("resolve rawgoRoot: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-gov-cli")
	buildCmd := exec.CommandContext(ctx, "go", "build", "-o", cliBin, "./cmd/rawxforge")
	buildCmd.Dir = appRoot
	if out, berr := buildCmd.CombinedOutput(); berr != nil {
		t.Fatalf("go build rawxforge CLI: %v\n%s", berr, string(out))
	}

	const hostID = "srv_sshd_gov_gate_01"
	const appDomain = "governance.gate.pilot.internal"
	const agentBinOnHost = "/var/lib/rawxforge/bin/rawxforge-agent"

	if out, err := exec.CommandContext(ctx, cliBin,
		"pilot-kit",
		"--app-root", appRoot,
		"--data-dir", dataDir,
		"--out", kitDir,
		"--server-id", hostID,
		"--name", "sshd-gov-gate-01",
		"--arch", "amd64",
		"--pilot-domain", appDomain,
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

	cname := fmt.Sprintf("rf-sshd-gov-gate-%d", time.Now().UnixNano()%100000)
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
		"-p", fmt.Sprintf("127.0.0.1:%d:80", httpPort),
		"-p", fmt.Sprintf("127.0.0.1:%d:443", httpsPort),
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
		BootstrapToken:     "rfboot_gov_gate_0123456789abcdef",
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
		"rfboot_gov_gate_0123456789abcdef",
		"gov-owner@firstprinciplelab.test",
		"Primary Platform Owner",
		"FirstPrinciple#2026!",
		"Bootstrap Org",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}
	org, err := svc.CreateOrganization(ctx, admin, "First Principle Governance Lab", "gov-owner@firstprinciplelab.test", "scale")
	if err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}

	viewerUser, err := svc.RegisterAdditionalUser(ctx, "oncall-viewer@firstprinciplelab.test", "On-Call Viewer", "Viewer#FirstPrinciple2026!")
	if err != nil {
		t.Fatalf("RegisterAdditionalUser(viewer): %v", err)
	}
	operatorUser, err := svc.RegisterAdditionalUser(ctx, "release-operator@firstprinciplelab.test", "Release Operator", "Operator#FirstPrinciple2026!")
	if err != nil {
		t.Fatalf("RegisterAdditionalUser(operator): %v", err)
	}
	peerAdmin, err := svc.RegisterAdditionalUser(ctx, "peer-approver@firstprinciplelab.test", "Peer Security Admin", "PeerAdmin#FirstPrinciple2026!")
	if err != nil {
		t.Fatalf("RegisterAdditionalUser(peerAdmin): %v", err)
	}
	if _, err := svc.AddMember(ctx, admin, org.OrgID, viewerUser.Email, domain.RoleViewer); err != nil {
		t.Fatalf("AddMember(viewer): %v", err)
	}
	if _, err := svc.AddMember(ctx, admin, org.OrgID, operatorUser.Email, domain.RoleOperator); err != nil {
		t.Fatalf("AddMember(operator): %v", err)
	}
	if _, err := svc.AddMember(ctx, admin, org.OrgID, peerAdmin.Email, domain.RoleAdmin); err != nil {
		t.Fatalf("AddMember(peerAdmin): %v", err)
	}

	srv, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "sshd-gov-gate-01", "us-east", rpcAddr, tokDoc.RawBearerToken, strings.TrimSpace(string(certRaw)))
	if err != nil || srv.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer: %+v err=%v", srv, err)
	}

	repoDir := filepath.Join(baseDir, "rawnode-gov-repo")
	v1SHA, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", repoDir, svc.HostEnvironment())
	if err != nil {
		t.Fatalf("MaterializeRepresentativeRepo: %v", err)
	}
	proj, _ := svc.CreateProject(ctx, admin, org.OrgID, "Governance & Schema Gate", "JIT + Freeze + 4-Eyes + Migrations")
	repoRec, _ := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", "Gov RawNode", "fpl/gov-rawnode", repoDir, "main", "", "", false)
	svcRec, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "gov-rawnode-api",
		Framework: domain.FrameworkRawNode, CompositionMode: "mvc", RepoID: repoRec.RepoID, Branch: "main",
	})
	envRec, err := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: svcRec.ServiceID, ServerID: srv.ServerID,
		Name: "Governance Prod", Kind: "production", Domain: appDomain, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})
	if err != nil {
		t.Fatalf("CreateEnvironment: %v", err)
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

	// =========================================================================
	// 1. Peer-Approved JIT Privilege Lease (`RoleViewer -> RoleOperator`) & Immediate Revocation
	// =========================================================================
	if _, err := svc.TriggerDeployment(ctx, viewerUser, control.TriggerDeployInput{OrgID: org.OrgID, EnvID: envRec.EnvID, CommitSHA: v1SHA}); !errors.Is(err, control.ErrInsufficientRole) {
		t.Fatalf("expected RoleViewer denied TriggerDeployment before JIT lease, got %v", err)
	}
	jitReq, err := svc.RequestJITAccessGrant(ctx, viewerUser, control.RequestJITGrantInput{
		OrgID:         org.OrgID,
		EnvironmentID: envRec.EnvID,
		ElevatedRole:  domain.RoleOperator,
		TicketRef:     "INC-2026-6901",
		Justification: "Peer-reviewed JIT elevation for initial staging release",
		TTLMinutes:    15,
	})
	if err != nil || jitReq.Status != "pending_approval" {
		t.Fatalf("RequestJITAccessGrant: rec=%+v err=%v", jitReq, err)
	}
	if _, err := svc.ApproveJITAccessGrant(ctx, viewerUser, org.OrgID, jitReq.GrantID); err == nil {
		t.Fatalf("expected viewer self-approval of JIT grant to be rejected")
	}
	jitActive, err := svc.ApproveJITAccessGrant(ctx, peerAdmin, org.OrgID, jitReq.GrantID)
	if err != nil || jitActive.Status != "active" || jitActive.SignedToken == "" {
		t.Fatalf("ApproveJITAccessGrant by peerAdmin failed: rec=%+v err=%v", jitActive, err)
	}

	opV1, err := svc.TriggerDeployment(ctx, viewerUser, control.TriggerDeployInput{OrgID: org.OrgID, EnvID: envRec.EnvID, CommitSHA: v1SHA, AppSchemaVersion: 1, MinSchemaVersion: 1})
	if err != nil {
		t.Fatalf("TriggerDeployment under active JIT lease failed: %v", err)
	}
	doneV1 := waitOp(opV1.OperationID)
	if doneV1.State != domain.OpSucceeded || doneV1.ReleaseID == "" {
		t.Fatalf("v1.0.0 deploy under JIT lease failed: %+v", doneV1)
	}

	autoRenew := true
	if _, err := svc.IssueDomainTLSWithOptions(ctx, admin, control.IssueDomainTLSInput{
		OrgID: org.OrgID, EnvID: envRec.EnvID, Domain: appDomain, IssuerMode: "acme_local_ca", ChallengeType: "dns-01", AutoRenew: &autoRenew,
	}); err != nil {
		t.Fatalf("IssueDomainTLSWithOptions: %v", err)
	}

	httpsClient := &http.Client{
		Timeout: 8 * time.Second,
		Transport: &http.Transport{
			DisableKeepAlives: true,
			TLSClientConfig: &tls.Config{
				ServerName:         appDomain,
				MinVersion:         tls.VersionTLS13,
				InsecureSkipVerify: true,
			},
			DialContext: func(dctx context.Context, network, _ string) (net.Conn, error) {
				var d net.Dialer
				return d.DialContext(dctx, network, fmt.Sprintf("127.0.0.1:%d", httpsPort))
			},
		},
	}
	doHTTPS := func(method, path, body string) string {
		t.Helper()
		var rdr io.Reader
		if body != "" {
			rdr = strings.NewReader(body)
		}
		req, _ := http.NewRequestWithContext(ctx, method, "https://"+appDomain+path, rdr)
		req.Host = appDomain
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, herr := httpsClient.Do(req)
		if herr != nil {
			t.Fatalf("HTTPS %s %s failed: %v", method, path, herr)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			t.Fatalf("HTTPS %s %s status=%d body=%s", method, path, resp.StatusCode, string(b))
		}
		return string(b)
	}

	doHTTPS(http.MethodPost, "/items", `{"key":"governance_gate","value":"JIT + Freeze + 4Eyes + Migration Qualified"}`)
	if revRec, err := svc.RevokeJITAccessGrant(ctx, peerAdmin, org.OrgID, jitActive.GrantID); err != nil || revRec.Status != "revoked" {
		t.Fatalf("RevokeJITAccessGrant: %+v err=%v", revRec, err)
	}
	if _, err := svc.TriggerDeployment(ctx, viewerUser, control.TriggerDeployInput{OrgID: org.OrgID, EnvID: envRec.EnvID, CommitSHA: v1SHA}); !errors.Is(err, control.ErrInsufficientRole) {
		t.Fatalf("expected revoked JIT lease to immediately restore RoleViewer block, got %v", err)
	}

	// =========================================================================
	// 2. Active Change-Freeze Guardrail & Audited Break-Glass Override (`v1.1.0`)
	// =========================================================================
	if _, err := svc.ConfigureEnvironmentGuardrailPolicy(ctx, admin, control.ConfigureGuardrailPolicyInput{
		OrgID:           org.OrgID,
		EnvID:           envRec.EnvID,
		Enabled:         true,
		FreezeActive:    true,
		FreezeReason:    "Black-Friday Peak Traffic Freeze",
		AllowBreakGlass: true,
	}); err != nil {
		t.Fatalf("ConfigureEnvironmentGuardrailPolicy(freeze): %v", err)
	}
	v11SHA, _ := profiles.CommitRepoReleaseVariant(ctx, domain.FrameworkRawNode, repoDir, "v1.1.0", false, 1, 1)
	if _, err := svc.TriggerDeployment(ctx, operatorUser, control.TriggerDeployInput{OrgID: org.OrgID, EnvID: envRec.EnvID, CommitSHA: v11SHA}); !errors.Is(err, control.ErrChangeFreezeActive) {
		t.Fatalf("expected ErrChangeFreezeActive during freeze without break-glass, got %v", err)
	}
	if _, err := svc.TriggerDeployment(ctx, operatorUser, control.TriggerDeployInput{
		OrgID: org.OrgID, EnvID: envRec.EnvID, CommitSHA: v11SHA, BreakGlass: true, BreakGlassReason: "short",
	}); !errors.Is(err, control.ErrChangeFreezeActive) {
		t.Fatalf("expected short <12-char break-glass reason rejected during freeze, got %v", err)
	}
	opBG, err := svc.TriggerDeployment(ctx, operatorUser, control.TriggerDeployInput{
		OrgID: org.OrgID, EnvID: envRec.EnvID, CommitSHA: v11SHA, AppSchemaVersion: 1, MinSchemaVersion: 1,
		BreakGlass: true, BreakGlassReason: "SEV-1 incident mitigation approved by duty commander",
	})
	if err != nil {
		t.Fatalf("TriggerDeployment(break-glass): %v", err)
	}
	if done := waitOp(opBG.OperationID); done.State != domain.OpSucceeded {
		t.Fatalf("v1.1.0 break-glass deploy failed: %+v", done)
	}

	// =========================================================================
	// 3. Dual-Control 4-Eyes Peer Approval (`v1.2.0` — Self-Approval Blocked, Peer Dispatches)
	// =========================================================================
	if _, err := svc.ConfigureEnvironmentGuardrailPolicy(ctx, admin, control.ConfigureGuardrailPolicyInput{
		OrgID:               org.OrgID,
		EnvID:               envRec.EnvID,
		Enabled:             true,
		FreezeActive:        false,
		RequirePeerApproval: true,
		RequiredApprovals:   1,
		ApprovalTTLMinutes:  30,
	}); err != nil {
		t.Fatalf("ConfigureEnvironmentGuardrailPolicy(4-eyes): %v", err)
	}
	v12SHA, _ := profiles.CommitRepoReleaseVariant(ctx, domain.FrameworkRawNode, repoDir, "v1.2.0", false, 1, 1)
	_, peerErr := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{
		OrgID: org.OrgID, EnvID: envRec.EnvID, CommitSHA: v12SHA, AppSchemaVersion: 1, MinSchemaVersion: 1,
	})
	if !errors.Is(peerErr, control.ErrPeerApprovalRequired) {
		t.Fatalf("expected ErrPeerApprovalRequired under 4-eyes policy, got %v", peerErr)
	}
	approvals := svc.ListOrgApprovalRequests(ctx, org.OrgID)
	if len(approvals) == 0 || approvals[0].Status != "pending" {
		t.Fatalf("expected pending ApprovalRequestRecord, got %+v", approvals)
	}
	pendingApp := approvals[0]

	// Initiator (`admin`) MUST be blocked from approving their own request even as Owner!
	if _, selfErr := svc.DecideApprovalRequest(ctx, admin, control.DecideApprovalRequestInput{
		OrgID: org.OrgID, ApprovalID: pendingApp.ApprovalID, Decision: "approve", Reason: "trying self-approval",
	}); !errors.Is(selfErr, control.ErrInsufficientRole) {
		t.Fatalf("expected initiator self-approval rejected with ErrInsufficientRole, got %v", selfErr)
	}

	// Distinct `peerAdmin` approves -> automatically dispatches queued deployment!
	decided, err := svc.DecideApprovalRequest(ctx, peerAdmin, control.DecideApprovalRequestInput{
		OrgID: org.OrgID, ApprovalID: pendingApp.ApprovalID, Decision: "approve", Reason: "verified diff & canary metrics",
	})
	if err != nil || decided.Status != "executed" || decided.ResultOperationID == "" {
		t.Fatalf("DecideApprovalRequest by peerAdmin failed: rec=%+v err=%v", decided, err)
	}
	if done := waitOp(decided.ResultOperationID); done.State != domain.OpSucceeded {
		t.Fatalf("4-eyes approved v1.2.0 deploy failed: %+v", done)
	}

	// Disable 4-eyes so Step 4 tests the Pre-Cutover Schema Migration Gate directly!
	_, _ = svc.ConfigureEnvironmentGuardrailPolicy(ctx, admin, control.ConfigureGuardrailPolicyInput{
		OrgID: org.OrgID, EnvID: envRec.EnvID, Enabled: false,
	})

	// =========================================================================
	// 4. Pre-Cutover SQL Schema Migration Gate + Fenced Host Execution + Downgrade Rollback Fence
	// =========================================================================
	// 4a. Destructive DROP TABLE without AllowDestructive is rejected (`blocked_hazard`)!
	if _, gateBad, dErr := svc.RegisterOrRunSchemaMigration(ctx, operatorUser, control.RegisterSchemaMigrationInput{
		OrgID:   org.OrgID,
		EnvID:   envRec.EnvID,
		Version: "20261123_002",
		Name:    "unsafe_drop_legacy_orders",
		UpSQL:   "DROP TABLE customer_orders;",
	}); dErr == nil || gateBad.Ready {
		t.Fatalf("expected destructive DROP TABLE migration rejected, got gate=%+v err=%v", gateBad, dErr)
	}

	// 4b. Replace version 20261123_002 with safe expand-and-contract additive migration (`ExecuteNow: false`)
	migPending, gateOK, err := svc.RegisterOrRunSchemaMigration(ctx, operatorUser, control.RegisterSchemaMigrationInput{
		OrgID:      org.OrgID,
		EnvID:      envRec.EnvID,
		Version:    "20261123_002",
		Name:       "add_items_tenant_idx",
		UpSQL:      "CREATE INDEX IF NOT EXISTS idx_items_tenant ON items(id);",
		DownSQL:    "DROP INDEX IF EXISTS idx_items_tenant;",
		Command:    "/usr/bin/env",
		ExecuteNow: false,
	})
	if err != nil || !gateOK.Ready || migPending.State != "verified_pending" {
		t.Fatalf("expected verified_pending additive migration, got rec=%+v gate=%+v err=%v", migPending, gateOK, err)
	}

	// 4c. Deploying v2.0.0 (`AppSchemaVersion: 2`) while 20261123_002 is still unapplied MUST be blocked pre-cutover!
	v2SHA, _ := profiles.CommitRepoReleaseVariant(ctx, domain.FrameworkRawNode, repoDir, "v2.0.0", false, 2, 2)
	if _, mErr := svc.TriggerDeployment(ctx, operatorUser, control.TriggerDeployInput{
		OrgID: org.OrgID, EnvID: envRec.EnvID, CommitSHA: v2SHA, AppSchemaVersion: 2, MinSchemaVersion: 2,
	}); mErr == nil || !strings.Contains(mErr.Error(), "requires pending migration(s) to be applied") {
		t.Fatalf("expected unapplied schema migration to block TriggerDeployment pre-cutover, got %v", mErr)
	}

	// 4d. Execute fenced schema migration on the live OpenSSH Linux host!
	migApplied, err := svc.ExecuteSchemaMigration(ctx, operatorUser, org.OrgID, migPending.MigrationID)
	if err != nil || migApplied.State != "applied" || migApplied.FencingToken == 0 || !strings.Contains(migApplied.LastOutput, "RAWGO_MIGRATION_VERSION=20261123_002") {
		t.Fatalf("ExecuteSchemaMigration failed: rec=%+v err=%v", migApplied, err)
	}

	// 4e. Now v2.0.0 (`AppSchemaVersion: 2, MinSchemaVersion: 2`) cutover succeeds!
	opV2, err := svc.TriggerDeployment(ctx, operatorUser, control.TriggerDeployInput{
		OrgID: org.OrgID, EnvID: envRec.EnvID, CommitSHA: v2SHA, AppSchemaVersion: 2, MinSchemaVersion: 2,
	})
	if err != nil {
		t.Fatalf("TriggerDeployment(v2.0.0 after migration): %v", err)
	}
	doneV2 := waitOp(opV2.OperationID)
	if doneV2.State != domain.OpSucceeded {
		t.Fatalf("v2.0.0 deploy after schema migration failed: %+v", doneV2)
	}
	if hb := doHTTPS(http.MethodGet, "/healthz", ""); !strings.Contains(hb, `"rel-v4`) && !strings.Contains(hb, `"v2.0.0"`) && !strings.Contains(hb, `"ok"`) {
		t.Fatalf("expected healthy v2.0.0 response over TLS 1.3 SNI, got %s", hb)
	}

	// 4f. Incompatible schema downgrade rollback (`CurrentSchemaVer: 2 -> v1.0.0 AppSchemaVersion: 1`) MUST be fenced by HostAgent!
	opBadRB, err := svc.TriggerRollback(ctx, operatorUser, org.OrgID, envRec.EnvID, doneV1.ReleaseID)
	if err == nil {
		doneBadRB := waitOp(opBadRB.OperationID)
		if doneBadRB.State == domain.OpSucceeded {
			t.Fatalf("expected incompatible schema downgrade rollback (schema 2 -> 1) to be fenced, got %+v", doneBadRB)
		}
	}

	// Persistent customer `/items` & non-root `rawxapp` workload remain 200 OK over TLS 1.3 SNI!
	if ib := doHTTPS(http.MethodGet, "/items", ""); !strings.Contains(ib, `"JIT + Freeze + 4Eyes + Migration Qualified"`) {
		t.Fatalf("expected persistent /items intact after full governance + schema lifecycle, got %s", ib)
	}

	t.Logf("SSHD_DUAL_CONTROL_JIT_FREEZE_MIGRATION_PASS: JIT lease+revoke, freeze+break-glass, 4-eyes quorum, fenced Linux migration (fence=%d), and schema downgrade fence verified!", migApplied.FencingToken)
}
