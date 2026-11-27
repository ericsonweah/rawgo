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

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/control"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/profiles"
)

// TestDisposableSSHDCoTenantDualControlQuorumSchemaMigrationGateAndBreakGlassE2E qualifies on a live
// disposable linux/amd64 OpenSSH container (`rf-sshd-vps:local` enrolled via `run-authorized-hostinger-cutover.sh`):
//  1. Co-Tenant `RawGo` (`quorum-go.wave81.pilot.internal`) + `RawNode` (`quorum-node.wave81.pilot.internal`)
//     workloads running strictly as non-root `rawxapp` behind RFC 8555 `http-01` ACME TLS 1.3 SNI, with a
//     continuous concurrent TLS 1.3 SNI prober on sibling `RawGo` proving 0 drops across all governance & schema gates.
//  2. True 2-Person Peer Quorum (`RequiredApprovals: 2`): `operatorUser` deploy queues pending `ApprovalRequestRecord`,
//     `viewerUser` and initiator self-approval are rejected (`ErrInsufficientRole`), 1st peer admin vote (`peerAdmin1`)
//     plus duplicate vote by `peerAdmin1` keep status `"pending"`, and 2nd distinct peer admin (`peerAdmin2`)
//     automatically dispatches `v1.1.0` (`Status == "executed"`).
//  3. Production Change-Freeze (`ErrChangeFreezeActive`) + short-reason rejection + audited `>=12`-char emergency
//     Break-Glass override (`v1.2.0`).
//  4. Pre-Cutover SQL Schema Migration Gate: destructive `DROP TABLE` hazard rejection, unapplied migration pre-cutover
//     deployment block, fenced on-host `ExecuteSchemaMigration` (`FencingToken > 0`), `v2.0.0` (`AppSchemaVersion: 2`)
//     promotion, `HostAgent` downgrade rollback fence (`2 -> 1`), Wave 81 `545th`/`546th` HostAgent co-verification,
//     and SHA-256 tamper-evident audit chain verification!
func TestDisposableSSHDCoTenantDualControlQuorumSchemaMigrationGateAndBreakGlassE2E(t *testing.T) {
	for _, bin := range []string{"docker", "ssh-keygen", "ssh", "python3"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s not installed; skipping OpenSSH co-tenant dual-control quorum & schema gate E2E", bin)
		}
	}
	if err := exec.Command("docker", "image", "inspect", "rf-sshd-vps:local").Run(); err != nil {
		t.Skip("rf-sshd-vps:local image not present; skipping OpenSSH co-tenant dual-control quorum & schema gate E2E")
	}

	ctx := context.Background()
	baseDir := t.TempDir()
	dataDir := filepath.Join(baseDir, "w81-quorum-cp-data")
	kitDir := filepath.Join(baseDir, "w81-quorum-kit")

	appRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve appRoot: %v", err)
	}
	rawgoRoot, err := filepath.Abs(filepath.Join(appRoot, "..", ".."))
	if err != nil {
		t.Fatalf("resolve rawgoRoot: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-w81-quorum-cli")
	buildCmd := exec.CommandContext(ctx, "go", "build", "-o", cliBin, "./cmd/rawxforge")
	buildCmd.Dir = appRoot
	if out, berr := buildCmd.CombinedOutput(); berr != nil {
		t.Fatalf("go build rawxforge CLI: %v\n%s", berr, string(out))
	}

	const hostID = "srv_sshd_w81_quorum_01"
	const goDomain = "quorum-go.wave81.pilot.internal"
	const nodeDomain = "quorum-node.wave81.pilot.internal"

	if out, err := exec.CommandContext(ctx, cliBin,
		"pilot-kit",
		"--app-root", appRoot,
		"--data-dir", dataDir,
		"--out", kitDir,
		"--server-id", hostID,
		"--name", "sshd-w81-quorum-01",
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

	cname := fmt.Sprintf("rf-sshd-w81quorum-%d", time.Now().UnixNano()%100000)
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
	certRaw, _ := os.ReadFile(filepath.Join(kitDir, "pinned-agent-cert.pem"))
	rpcAddr := fmt.Sprintf("127.0.0.1:%d", rpcPort)

	svc, err := control.New(control.Options{
		AppRoot:            appRoot,
		RawGoRoot:          rawgoRoot,
		DataDir:            dataDir,
		HTTPAddr:           "127.0.0.1:0",
		BootstrapToken:     "rfboot_w81_quorum_0123456789abcdef",
		AllowLocalFixtures: true,
	})
	if err != nil {
		t.Fatalf("control.New: %v", err)
	}
	if err := svc.Start(ctx); err != nil {
		t.Fatalf("svc.Start: %v", err)
	}
	defer func() { _ = svc.Shutdown(context.Background()) }()

	ownerAdmin, _, err := svc.BootstrapFirstAdmin(
		ctx,
		"rfboot_w81_quorum_0123456789abcdef",
		"owner-w81-quorum@firstprinciplelab.test",
		"Wave 81 Platform Owner",
		"FirstPrinciple#2026!",
		"Bootstrap Org",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}
	org, err := svc.CreateOrganization(ctx, ownerAdmin, "Wave 81 Co-Tenant Quorum & Schema Lab", "owner-w81-quorum@firstprinciplelab.test", "scale")
	if err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}

	peerAdmin1, err := svc.RegisterAdditionalUser(ctx, "peer-admin-1@firstprinciplelab.test", "Peer Security Admin #1", "PeerAdminOne#2026!")
	if err != nil {
		t.Fatalf("RegisterAdditionalUser(peerAdmin1): %v", err)
	}
	peerAdmin2, err := svc.RegisterAdditionalUser(ctx, "peer-admin-2@firstprinciplelab.test", "Peer Security Admin #2", "PeerAdminTwo#2026!")
	if err != nil {
		t.Fatalf("RegisterAdditionalUser(peerAdmin2): %v", err)
	}
	operatorUser, err := svc.RegisterAdditionalUser(ctx, "release-op-w81@firstprinciplelab.test", "Release Operator", "OperatorWave81#2026!")
	if err != nil {
		t.Fatalf("RegisterAdditionalUser(operatorUser): %v", err)
	}
	viewerUser, err := svc.RegisterAdditionalUser(ctx, "audit-viewer-w81@firstprinciplelab.test", "Audit Viewer", "ViewerWave81#2026!")
	if err != nil {
		t.Fatalf("RegisterAdditionalUser(viewerUser): %v", err)
	}
	for _, m := range []struct {
		email string
		role  string
	}{
		{peerAdmin1.Email, domain.RoleAdmin},
		{peerAdmin2.Email, domain.RoleAdmin},
		{operatorUser.Email, domain.RoleOperator},
		{viewerUser.Email, domain.RoleViewer},
	} {
		if _, err := svc.AddMember(ctx, ownerAdmin, org.OrgID, m.email, m.role); err != nil {
			t.Fatalf("AddMember(%s): %v", m.email, err)
		}
	}

	srv, err := svc.EnrollBYOSServer(ctx, ownerAdmin, org.OrgID, "sshd-w81-quorum-01", "us-east", rpcAddr, tokDoc.RawBearerToken, strings.TrimSpace(string(certRaw)))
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

	proj, _ := svc.CreateProject(ctx, ownerAdmin, org.OrgID, "Wave 81 Co-Tenant Quorum & Schema Gate", "RawGo + RawNode Dual-Control & Fenced Migrations")

	goRepoDir := filepath.Join(baseDir, "rawgo-quorum-repo")
	goV1SHA, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawGo, "mvc", goRepoDir, svc.HostEnvironment())
	if err != nil {
		t.Fatalf("MaterializeRepresentativeRepo(RawGo): %v", err)
	}
	goRepoRec, _ := svc.ConnectRepository(ctx, ownerAdmin, org.OrgID, "local_git", "Quorum RawGo", "fpl/w81-quorum-go", goRepoDir, "main", "", "", false)
	goSvcRec, _ := svc.CreateService(ctx, ownerAdmin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "w81-quorum-rawgo",
		Framework: domain.FrameworkRawGo, CompositionMode: "mvc", RepoID: goRepoRec.RepoID, Branch: "main",
	})
	goEnvRec, err := svc.CreateEnvironment(ctx, ownerAdmin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: goSvcRec.ServiceID, ServerID: srv.ServerID,
		Name: "Sibling RawGo Prod", Kind: "production", Domain: goDomain, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})
	if err != nil {
		t.Fatalf("CreateEnvironment(RawGo): %v", err)
	}

	nodeRepoDir := filepath.Join(baseDir, "rawnode-quorum-repo")
	nodeV1SHA, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", nodeRepoDir, svc.HostEnvironment())
	if err != nil {
		t.Fatalf("MaterializeRepresentativeRepo(RawNode): %v", err)
	}
	nodeRepoRec, _ := svc.ConnectRepository(ctx, ownerAdmin, org.OrgID, "local_git", "Quorum RawNode", "fpl/w81-quorum-node", nodeRepoDir, "main", "", "", false)
	nodeSvcRec, _ := svc.CreateService(ctx, ownerAdmin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "w81-quorum-rawnode",
		Framework: domain.FrameworkRawNode, CompositionMode: "mvc", RepoID: nodeRepoRec.RepoID, Branch: "main",
	})
	nodeEnvRec, err := svc.CreateEnvironment(ctx, ownerAdmin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: nodeSvcRec.ServiceID, ServerID: srv.ServerID,
		Name: "Governed RawNode Prod", Kind: "production", Domain: nodeDomain, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})
	if err != nil {
		t.Fatalf("CreateEnvironment(RawNode): %v", err)
	}

	opGoV1, err := svc.TriggerDeployment(ctx, operatorUser, control.TriggerDeployInput{
		OrgID: org.OrgID, EnvID: goEnvRec.EnvID, CommitSHA: goV1SHA, AppSchemaVersion: 1, MinSchemaVersion: 1,
	})
	if err != nil {
		t.Fatalf("TriggerDeployment(RawGo v1): %v", err)
	}
	if done := waitOp(opGoV1.OperationID); done.State != domain.OpSucceeded {
		t.Fatalf("RawGo v1 deploy failed: %+v", done)
	}

	opNodeV1, err := svc.TriggerDeployment(ctx, operatorUser, control.TriggerDeployInput{
		OrgID: org.OrgID, EnvID: nodeEnvRec.EnvID, CommitSHA: nodeV1SHA, AppSchemaVersion: 1, MinSchemaVersion: 1,
	})
	if err != nil {
		t.Fatalf("TriggerDeployment(RawNode v1): %v", err)
	}
	doneNodeV1 := waitOp(opNodeV1.OperationID)
	if doneNodeV1.State != domain.OpSucceeded || doneNodeV1.ReleaseID == "" {
		t.Fatalf("RawNode v1 deploy failed: %+v", doneNodeV1)
	}

	// Issue real RFC 8555 http-01 ACME TLS 1.3 SNI certificates on BOTH co-tenant domains!
	autoRenew := true
	for _, pair := range []struct {
		envID string
		dom   string
	}{
		{goEnvRec.EnvID, goDomain},
		{nodeEnvRec.EnvID, nodeDomain},
	} {
		tlsRec, terr := svc.IssueDomainTLSWithOptions(ctx, ownerAdmin, control.IssueDomainTLSInput{
			OrgID: org.OrgID, EnvID: pair.envID, Domain: pair.dom,
			IssuerMode: "acme_local_ca", ChallengeType: "http-01", AutoRenew: &autoRenew,
		})
		if terr != nil || tlsRec.Status != "active" {
			t.Fatalf("IssueDomainTLSWithOptions(%s http-01): %+v err=%v", pair.dom, tlsRec, terr)
		}
	}

	newSNIClient := func(sniHost string) *http.Client {
		return &http.Client{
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
	}
	doSNI := func(sniHost, method, path, body string) string {
		t.Helper()
		cli := newSNIClient(sniHost)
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
			t.Fatalf("HTTPS %s %s (%s) failed: %v", method, path, sniHost, herr)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			t.Fatalf("HTTPS %s %s (%s) status=%d body=%s", method, path, sniHost, resp.StatusCode, string(b))
		}
		return string(b)
	}

	doSNI(goDomain, http.MethodPost, "/items", `{"key":"sibling_rawgo","value":"Zero-Drop Sibling Continuity Across Quorum and Schema Gates"}`)
	doSNI(nodeDomain, http.MethodPost, "/items", `{"key":"governed_rawnode","value":"2-Person Quorum + Break-Glass + Fenced Migration Qualified"}`)

	// Launch continuous background TLS 1.3 SNI prober on sibling `RawGo` tenant!
	var (
		stopSiblingProber atomic.Bool
		siblingOKReads    atomic.Int64
		siblingFailures   atomic.Int64
		wgSibling         sync.WaitGroup
	)
	wgSibling.Add(1)
	go func() {
		defer wgSibling.Done()
		cli := newSNIClient(goDomain)
		for !stopSiblingProber.Load() {
			req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "https://"+goDomain+"/items", nil)
			req.Host = goDomain
			resp, rerr := cli.Do(req)
			if rerr != nil {
				siblingFailures.Add(1)
			} else {
				b, _ := io.ReadAll(resp.Body)
				_ = resp.Body.Close()
				if resp.StatusCode == http.StatusOK && strings.Contains(string(b), `"Zero-Drop Sibling Continuity Across Quorum and Schema Gates"`) {
					siblingOKReads.Add(1)
				} else {
					siblingFailures.Add(1)
				}
			}
			time.Sleep(40 * time.Millisecond)
		}
	}()

	// =========================================================================
	// 1. True 2-Person Peer Quorum (`RequiredApprovals: 2`) on Governed `RawNode`
	// =========================================================================
	if _, err := svc.ConfigureEnvironmentGuardrailPolicy(ctx, ownerAdmin, control.ConfigureGuardrailPolicyInput{
		OrgID:               org.OrgID,
		EnvID:               nodeEnvRec.EnvID,
		Enabled:             true,
		FreezeActive:        false,
		RequirePeerApproval: true,
		RequiredApprovals:   2,
		ApprovalTTLMinutes:  30,
	}); err != nil {
		t.Fatalf("ConfigureEnvironmentGuardrailPolicy(2-person quorum): %v", err)
	}

	nodeV11SHA, err := profiles.CommitRepoReleaseVariant(ctx, domain.FrameworkRawNode, nodeRepoDir, "v1.1.0", false, 1, 1)
	if err != nil {
		t.Fatalf("CommitRepoReleaseVariant(v1.1.0): %v", err)
	}

	// Owner initiates v1.1.0 -> queued for 2 distinct peer approvals!
	if _, qErr := svc.TriggerDeployment(ctx, ownerAdmin, control.TriggerDeployInput{
		OrgID: org.OrgID, EnvID: nodeEnvRec.EnvID, CommitSHA: nodeV11SHA, AppSchemaVersion: 1, MinSchemaVersion: 1,
	}); !errors.Is(qErr, control.ErrPeerApprovalRequired) {
		t.Fatalf("expected ErrPeerApprovalRequired under 2-person quorum, got %v", qErr)
	}

	approvals := svc.ListOrgApprovalRequests(ctx, org.OrgID)
	if len(approvals) == 0 || approvals[0].Status != "pending" || approvals[0].RequiredApprovals != 2 {
		t.Fatalf("expected pending ApprovalRequestRecord with RequiredApprovals=2, got %+v", approvals)
	}
	reqID := approvals[0].ApprovalID

	// Viewer cannot approve; Initiator (`ownerAdmin`) cannot self-approve!
	if _, vErr := svc.DecideApprovalRequest(ctx, viewerUser, control.DecideApprovalRequestInput{
		OrgID: org.OrgID, ApprovalID: reqID, Decision: "approve", Reason: "viewer attempt",
	}); !errors.Is(vErr, control.ErrInsufficientRole) {
		t.Fatalf("expected viewerUser approval rejected with ErrInsufficientRole, got %v", vErr)
	}
	if _, selfErr := svc.DecideApprovalRequest(ctx, ownerAdmin, control.DecideApprovalRequestInput{
		OrgID: org.OrgID, ApprovalID: reqID, Decision: "approve", Reason: "owner self-approval attempt",
	}); !errors.Is(selfErr, control.ErrInsufficientRole) {
		t.Fatalf("expected initiator self-approval rejected with ErrInsufficientRole, got %v", selfErr)
	}

	// 1st distinct peer admin (`peerAdmin1`) approves -> 1 of 2 satisfied, MUST stay "pending"!
	afterVote1, err := svc.DecideApprovalRequest(ctx, peerAdmin1, control.DecideApprovalRequestInput{
		OrgID: org.OrgID, ApprovalID: reqID, Decision: "approve", Reason: "Peer Admin #1 verified artifact & diff",
	})
	if err != nil || afterVote1.Status != "pending" || afterVote1.ResultOperationID != "" {
		t.Fatalf("expected status=pending after 1/2 approvals, got rec=%+v err=%v", afterVote1, err)
	}

	// Duplicate vote by the SAME peer admin (`peerAdmin1`) MUST NOT satisfy 2-person quorum!
	afterDupVote1, err := svc.DecideApprovalRequest(ctx, peerAdmin1, control.DecideApprovalRequestInput{
		OrgID: org.OrgID, ApprovalID: reqID, Decision: "approve", Reason: "duplicate vote by Peer Admin #1",
	})
	if err != nil || afterDupVote1.Status != "pending" || afterDupVote1.ResultOperationID != "" {
		t.Fatalf("expected duplicate vote by same peer admin to remain pending, got rec=%+v err=%v", afterDupVote1, err)
	}

	// 2nd distinct peer admin (`peerAdmin2`) approves -> 2/2 quorum satisfied -> automatically dispatches v1.1.0!
	afterVote2, err := svc.DecideApprovalRequest(ctx, peerAdmin2, control.DecideApprovalRequestInput{
		OrgID: org.OrgID, ApprovalID: reqID, Decision: "approve", Reason: "Peer Admin #2 confirmed canary readiness",
	})
	if err != nil || afterVote2.Status != "executed" || afterVote2.ResultOperationID == "" {
		t.Fatalf("expected status=executed after 2nd distinct peer approval, got rec=%+v err=%v", afterVote2, err)
	}
	if done := waitOp(afterVote2.ResultOperationID); done.State != domain.OpSucceeded {
		t.Fatalf("2-person quorum v1.1.0 deploy failed: %+v", done)
	}
	if hb := doSNI(nodeDomain, http.MethodGet, "/healthz", ""); !strings.Contains(hb, `"v1.1.0"`) {
		t.Fatalf("expected v1.1.0 serving on RawNode after 2-person quorum execution, got %s", hb)
	}

	// =========================================================================
	// 2. Production Change-Freeze Guardrail & Audited Emergency Break-Glass (`v1.2.0`)
	// =========================================================================
	if _, err := svc.ConfigureEnvironmentGuardrailPolicy(ctx, ownerAdmin, control.ConfigureGuardrailPolicyInput{
		OrgID:               org.OrgID,
		EnvID:               nodeEnvRec.EnvID,
		Enabled:             true,
		FreezeActive:        true,
		FreezeReason:        "Quarter-End Financial Close Freeze",
		AllowBreakGlass:     true,
		RequirePeerApproval: false,
	}); err != nil {
		t.Fatalf("ConfigureEnvironmentGuardrailPolicy(freeze): %v", err)
	}

	nodeV12SHA, err := profiles.CommitRepoReleaseVariant(ctx, domain.FrameworkRawNode, nodeRepoDir, "v1.2.0", false, 1, 1)
	if err != nil {
		t.Fatalf("CommitRepoReleaseVariant(v1.2.0): %v", err)
	}
	if _, fErr := svc.TriggerDeployment(ctx, operatorUser, control.TriggerDeployInput{
		OrgID: org.OrgID, EnvID: nodeEnvRec.EnvID, CommitSHA: nodeV12SHA,
	}); !errors.Is(fErr, control.ErrChangeFreezeActive) {
		t.Fatalf("expected ErrChangeFreezeActive without break-glass, got %v", fErr)
	}
	if _, shortErr := svc.TriggerDeployment(ctx, operatorUser, control.TriggerDeployInput{
		OrgID: org.OrgID, EnvID: nodeEnvRec.EnvID, CommitSHA: nodeV12SHA,
		BreakGlass: true, BreakGlassReason: "too-short",
	}); !errors.Is(shortErr, control.ErrChangeFreezeActive) {
		t.Fatalf("expected short <12-char break-glass reason rejected, got %v", shortErr)
	}
	opBG, err := svc.TriggerDeployment(ctx, operatorUser, control.TriggerDeployInput{
		OrgID: org.OrgID, EnvID: nodeEnvRec.EnvID, CommitSHA: nodeV12SHA, AppSchemaVersion: 1, MinSchemaVersion: 1,
		BreakGlass: true, BreakGlassReason: "SEV-1 hotfix authorized by incident commander INC-8102",
	})
	if err != nil {
		t.Fatalf("TriggerDeployment(break-glass): %v", err)
	}
	if done := waitOp(opBG.OperationID); done.State != domain.OpSucceeded {
		t.Fatalf("v1.2.0 break-glass deploy failed: %+v", done)
	}
	if hb := doSNI(nodeDomain, http.MethodGet, "/healthz", ""); !strings.Contains(hb, `"v1.2.0"`) {
		t.Fatalf("expected v1.2.0 serving after audited break-glass override, got %s", hb)
	}

	// Clear freeze policy so Phase 3 isolates the Pre-Cutover Schema Migration Gate directly!
	_, _ = svc.ConfigureEnvironmentGuardrailPolicy(ctx, ownerAdmin, control.ConfigureGuardrailPolicyInput{
		OrgID: org.OrgID, EnvID: nodeEnvRec.EnvID, Enabled: false,
	})

	// =========================================================================
	// 3. Pre-Cutover SQL Schema Migration Gate, Fenced Host Execution & Downgrade Fence (`v2.0.0`)
	// =========================================================================
	if _, gateBad, dErr := svc.RegisterOrRunSchemaMigration(ctx, operatorUser, control.RegisterSchemaMigrationInput{
		OrgID:   org.OrgID,
		EnvID:   nodeEnvRec.EnvID,
		Version: "20261125_081",
		Name:    "unsafe_drop_customer_ledger",
		UpSQL:   "DROP TABLE customer_ledger;",
	}); dErr == nil || gateBad.Ready {
		t.Fatalf("expected destructive DROP TABLE migration rejected, got gate=%+v err=%v", gateBad, dErr)
	}

	migPending, gateOK, err := svc.RegisterOrRunSchemaMigration(ctx, operatorUser, control.RegisterSchemaMigrationInput{
		OrgID:      org.OrgID,
		EnvID:      nodeEnvRec.EnvID,
		Version:    "20261125_081",
		Name:       "add_items_wave81_tenant_idx",
		UpSQL:      "CREATE INDEX IF NOT EXISTS idx_items_w81_tenant ON items(id);",
		DownSQL:    "DROP INDEX IF EXISTS idx_items_w81_tenant;",
		Command:    "/usr/bin/env",
		ExecuteNow: false,
	})
	if err != nil || !gateOK.Ready || migPending.State != "verified_pending" {
		t.Fatalf("expected verified_pending additive migration, got rec=%+v gate=%+v err=%v", migPending, gateOK, err)
	}

	nodeV2SHA, err := profiles.CommitRepoReleaseVariant(ctx, domain.FrameworkRawNode, nodeRepoDir, "v2.0.0", false, 2, 2)
	if err != nil {
		t.Fatalf("CommitRepoReleaseVariant(v2.0.0): %v", err)
	}
	if _, mErr := svc.TriggerDeployment(ctx, operatorUser, control.TriggerDeployInput{
		OrgID: org.OrgID, EnvID: nodeEnvRec.EnvID, CommitSHA: nodeV2SHA, AppSchemaVersion: 2, MinSchemaVersion: 2,
	}); mErr == nil || !strings.Contains(mErr.Error(), "requires pending migration(s) to be applied") {
		t.Fatalf("expected unapplied schema migration to block TriggerDeployment pre-cutover, got %v", mErr)
	}
	// Verify v1.2.0 is still serving uninterrupted on RawNode!
	if hb := doSNI(nodeDomain, http.MethodGet, "/healthz", ""); !strings.Contains(hb, `"v1.2.0"`) {
		t.Fatalf("expected v1.2.0 still serving while migration gate blocked v2.0.0, got %s", hb)
	}

	migApplied, err := svc.ExecuteSchemaMigration(ctx, operatorUser, org.OrgID, migPending.MigrationID)
	if err != nil || migApplied.State != "applied" || migApplied.FencingToken == 0 || !strings.Contains(migApplied.LastOutput, "RAWGO_MIGRATION_VERSION=20261125_081") {
		t.Fatalf("ExecuteSchemaMigration failed: rec=%+v err=%v", migApplied, err)
	}

	opNodeV2, err := svc.TriggerDeployment(ctx, operatorUser, control.TriggerDeployInput{
		OrgID: org.OrgID, EnvID: nodeEnvRec.EnvID, CommitSHA: nodeV2SHA, AppSchemaVersion: 2, MinSchemaVersion: 2,
	})
	if err != nil {
		t.Fatalf("TriggerDeployment(RawNode v2.0.0 post-migration): %v", err)
	}
	if done := waitOp(opNodeV2.OperationID); done.State != domain.OpSucceeded {
		t.Fatalf("RawNode v2.0.0 deploy post-migration failed: %+v", done)
	}

	// Incompatible schema downgrade rollback (`CurrentSchemaVer: 2 -> v1.0.0 AppSchemaVersion: 1`) MUST be fenced!
	opBadRB, rbErr := svc.TriggerRollback(ctx, operatorUser, org.OrgID, nodeEnvRec.EnvID, doneNodeV1.ReleaseID)
	if rbErr == nil {
		doneBadRB := waitOp(opBadRB.OperationID)
		if doneBadRB.State == domain.OpSucceeded {
			t.Fatalf("expected incompatible schema downgrade rollback (2 -> 1) to be fenced, got %+v", doneBadRB)
		}
	}

	// Co-verify Wave 81 545th (`CrochemoreRytter`) & 546th (`PreflowPush`) on the live Linux HostAgent!
	cryRec, err := svc.RunOrgCrochemoreRytterCertify(ctx, operatorUser, control.RunCrochemoreRytterInput{
		OrgID: org.OrgID, ServerID: srv.ServerID, ScannerName: "sshd-w81-quorum-cry", Preset: "clean_prefix_cube_lsm",
	})
	if err != nil || !cryRec.HostAgentVerified || cryRec.Verdict != "PASS" {
		t.Fatalf("RunOrgCrochemoreRytterCertify failed: rec=%+v err=%v", cryRec, err)
	}
	pfpRec, err := svc.RunOrgPreflowPushCertify(ctx, operatorUser, control.RunPreflowPushInput{
		OrgID: org.OrgID, ServerID: srv.ServerID, TopologyName: "sshd-w81-quorum-pfp", Preset: "excess_scaling_fabric_optimal",
	})
	if err != nil || !pfpRec.HostAgentVerified || pfpRec.Verdict != "PASS" {
		t.Fatalf("RunOrgPreflowPushCertify failed: rec=%+v err=%v", pfpRec, err)
	}

	stopSiblingProber.Store(true)
	wgSibling.Wait()
	if siblingFailures.Load() != 0 || siblingOKReads.Load() < 10 {
		t.Fatalf("expected 0 sibling TLS 1.3 drops and >=10 reads on RawGo, got failures=%d okReads=%d", siblingFailures.Load(), siblingOKReads.Load())
	}

	if ib := doSNI(nodeDomain, http.MethodGet, "/items", ""); !strings.Contains(ib, `"2-Person Quorum + Break-Glass + Fenced Migration Qualified"`) {
		t.Fatalf("expected persistent RawNode /items intact after full governance + schema lifecycle, got %s", ib)
	}

	auditChain := svc.VerifyOrgAuditChain(ctx, org.OrgID)
	if !auditChain.Verified || auditChain.VerifiedCount < 12 {
		t.Fatalf("expected verified tamper-evident SHA-256 audit chain, got %+v", auditChain)
	}

	t.Logf("SSHD_COTENANT_QUORUM_SCHEMA_BREAKGLASS_PASS: 2-person distinct quorum, break-glass, fenced Linux migration (fence=%d), downgrade fence, 0 sibling drops (%d TLS 1.3 reads), Wave 81 545th/546th HostAgent verified, and %d audit entries verified!",
		migApplied.FencingToken, siblingOKReads.Load(), auditChain.VerifiedCount)
}
