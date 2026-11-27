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
	"github.com/ericsonweah/rawgo/primitives/auth"
)

// TestDisposableSSHDDualControlQuorumAndMaintenanceBypassCutoverE2E exercises on disposable OpenSSH linux/amd64:
//  1. Turnkey OpenSSH host enrollment (`pilot-kit` + `pilot-preflight` + `run-authorized-hostinger-cutover.sh`), non-root `rawxapp` `RawNode` `v1.0.0` deployment, and RFC 8555 `http-01` ACME TLS 1.3 SNI `443` issuance.
//  2. Hardware-backed FIDO2 Passkey Sudo step-up (`EnrollUserHardwareSudoKey` + constrained `BeginUserSudoReauthOptions`) and M-of-N (`2-of-2`) Dual-Control Quorum (`CreateOrgDualControlRequest` + `ApproveOrgDualControlRequest`), proving initiator self-approval is rejected (`auth.ErrDualControlDistinctApproverRequired`) while distinct `peerAdmin` hardware signature seals an Ed25519 `PermitTokenHex` (`Status == "quorum_sealed"`).
//  3. Edge Maintenance Curtain (`SetEnvironmentMaintenanceMode` with `RetryAfterSec: 45` and `BypassCIDRs: ["127.0.0.1/32"]`) + Public Status Page synchronization (`OverallState == "maintenance"`):
//     - External non-bypass client over Docker bridge receives `503 Service Unavailable` with `Retry-After: 45` and `X-RawGo-Maintenance: active` (both HTML and JSON, and strictly immune to spoofed `X-Forwarded-For: 127.0.0.1`),
//     - Allowlisted internal operator probe originating from `127.0.0.1` inside the Linux host (`127.0.0.1/32`) bypasses the curtain and receives `200 OK` over TLS 1.3 SNI!
//  4. 4-Eyes Guardrail Quorum (`ConfigureEnvironmentGuardrailPolicy` `RequirePeerApproval: true`): unapproved `v2.0.0` deployment fails closed (`ErrPeerApprovalRequired`), self-approval is rejected, `peerAdmin` `DecideApprovalRequest` promotes `v2.0.0` cleanly behind the maintenance curtain (verified via `127.0.0.1/32` bypass while external clients remain gated on `503`), and disabling maintenance restores `200 OK` TLS 1.3 SNI traffic on `v2.0.0` with `/items` intact and public status back to `"operational"`!
func TestDisposableSSHDDualControlQuorumAndMaintenanceBypassCutoverE2E(t *testing.T) {
	for _, bin := range []string{"docker", "ssh-keygen", "ssh"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s not installed; skipping OpenSSH dual-control + maintenance bypass cutover E2E", bin)
		}
	}
	if err := exec.Command("docker", "image", "inspect", "rf-sshd-vps:local").Run(); err != nil {
		t.Skip("rf-sshd-vps:local image not present; skipping OpenSSH dual-control + maintenance bypass cutover E2E")
	}

	ctx := context.Background()
	baseDir := t.TempDir()
	dataDir := filepath.Join(baseDir, "w75-maint-control-data")
	kitDir := filepath.Join(baseDir, "w75-maint-kit")

	appRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve appRoot: %v", err)
	}
	rawgoRoot, err := filepath.Abs(filepath.Join(appRoot, "..", ".."))
	if err != nil {
		t.Fatalf("resolve rawgoRoot: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-w75-maint-cli")
	buildCmd := exec.CommandContext(ctx, "go", "build", "-o", cliBin, "./cmd/rawxforge")
	buildCmd.Dir = appRoot
	if out, berr := buildCmd.CombinedOutput(); berr != nil {
		t.Fatalf("go build rawxforge CLI: %v\n%s", berr, string(out))
	}

	const (
		hostID         = "srv_sshd_w75_maint_01"
		appDomain      = "maint-quorum.wave75.pilot.internal"
		agentBinOnHost = "/var/lib/rawxforge/bin/rawxforge-agent"
	)

	if out, err := exec.CommandContext(ctx, cliBin,
		"pilot-kit",
		"--app-root", appRoot,
		"--data-dir", dataDir,
		"--out", kitDir,
		"--server-id", hostID,
		"--name", "sshd-w75-maint-01",
		"--arch", "amd64",
		"--pilot-domain", appDomain,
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

	cname := fmt.Sprintf("rf-sshd-w75-maint-%d", time.Now().UnixNano()%100000)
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
		BootstrapToken:     "rfboot_w75_maint_0123456789abcdef",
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
		"rfboot_w75_maint_0123456789abcdef",
		"w75-owner@firstprinciplelab.test",
		"Primary Release Commander",
		"FirstPrinciple#2026!",
		"Bootstrap Org",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}
	org, err := svc.CreateOrganization(ctx, admin, "Wave 75 Quorum Maintenance Lab", "w75-owner@firstprinciplelab.test", "scale")
	if err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}

	peerAdmin, err := svc.RegisterAdditionalUser(ctx, "w75-peer@firstprinciplelab.test", "Peer Security Approver", "PeerApprover#2026!")
	if err != nil {
		t.Fatalf("RegisterAdditionalUser(peerAdmin): %v", err)
	}
	if _, err := svc.AddMember(ctx, admin, org.OrgID, peerAdmin.Email, domain.RoleAdmin); err != nil {
		t.Fatalf("AddMember(peerAdmin): %v", err)
	}

	srv, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "sshd-w75-maint-01", "us-east", rpcAddr, tokDoc.RawBearerToken, strings.TrimSpace(string(certRaw)))
	if err != nil || srv.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer: %+v err=%v", srv, err)
	}

	repoDir := filepath.Join(baseDir, "rawnode-maint-repo")
	v1SHA, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", repoDir, svc.HostEnvironment())
	if err != nil {
		t.Fatalf("MaterializeRepresentativeRepo: %v", err)
	}
	proj, _ := svc.CreateProject(ctx, admin, org.OrgID, "Quorum & Maintenance Cutover", "FIDO2 Dual-Control + Bypass CIDR")
	repoRec, _ := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", "Maint RawNode", "fpl/w75-maint-rawnode", repoDir, "main", "", "", false)
	svcRec, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "maint-rawnode-api",
		Framework: domain.FrameworkRawNode, CompositionMode: "mvc", RepoID: repoRec.RepoID, Branch: "main",
	})
	envRec, err := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: svcRec.ServiceID, ServerID: srv.ServerID,
		Name: "Maintenance Prod", Kind: "production", Domain: appDomain, AllowRootFixture: false, RuntimeUser: "rawxapp",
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

	opV1, err := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{OrgID: org.OrgID, EnvID: envRec.EnvID, CommitSHA: v1SHA})
	if err != nil {
		t.Fatalf("TriggerDeployment(v1): %v", err)
	}
	if done := waitOp(opV1.OperationID); done.State != domain.OpSucceeded {
		t.Fatalf("v1 deploy failed: %+v", done)
	}

	autoRenew := true
	tlsRec, err := svc.IssueDomainTLSWithOptions(ctx, admin, control.IssueDomainTLSInput{
		OrgID:         org.OrgID,
		EnvID:         envRec.EnvID,
		Domain:        appDomain,
		IssuerMode:    "acme_local_ca",
		ChallengeType: "http-01",
		AutoRenew:     &autoRenew,
	})
	if err != nil || tlsRec.Status != "active" {
		t.Fatalf("IssueDomainTLSWithOptions(http-01): %+v err=%v", tlsRec, err)
	}

	externalHTTPS := &http.Client{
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

	doExternalHTTPS := func(method, path, body string, headers map[string]string) (int, http.Header, string) {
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
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		resp, herr := externalHTTPS.Do(req)
		if herr != nil {
			t.Fatalf("external HTTPS %s %s failed: %v", method, path, herr)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, resp.Header.Clone(), string(b)
	}

	if code, _, b := doExternalHTTPS(http.MethodPost, "/items", `{"key":"cutover_window","value":"Protected By Dual-Control & Maintenance Curtain"}`, nil); code < 200 || code >= 300 {
		t.Fatalf("seed /items failed: status=%d body=%s", code, b)
	}

	// Configure public status page and verify initial "operational" summary
	if _, err := svc.ConfigureOrgStatusPage(ctx, admin, control.UpsertStatusPageConfigInput{
		OrgID:            org.OrgID,
		Enabled:          true,
		Title:            "Wave 75 Production Status",
		ShowProbeLatency: true,
	}); err != nil {
		t.Fatalf("ConfigureOrgStatusPage: %v", err)
	}
	pubInitial, err := svc.BuildPublicStatusSummary(ctx, org.Slug)
	if err != nil || pubInitial.OverallState != "operational" {
		t.Fatalf("expected initial public status operational, got %+v err=%v", pubInitial, err)
	}

	// =========================================================================
	// 1. Hardware-Backed FIDO2 Sudo Ceremony + 2-of-2 Dual-Control Quorum Seal
	// =========================================================================
	keyAdmin, err := svc.EnrollUserHardwareSudoKey(ctx, admin, control.EnrollSudoKeyInput{
		OrgID: org.OrgID, Label: "YubiKey 5 FIPS · Commander", RPID: "localhost", Origin: "http://localhost",
	})
	if err != nil || keyAdmin.CredentialID == "" {
		t.Fatalf("EnrollUserHardwareSudoKey(admin): %+v err=%v", keyAdmin, err)
	}
	keyPeer, err := svc.EnrollUserHardwareSudoKey(ctx, peerAdmin, control.EnrollSudoKeyInput{
		OrgID: org.OrgID, Label: "YubiKey 5 FIPS · Peer Approver", RPID: "localhost", Origin: "http://localhost",
	})
	if err != nil || keyPeer.CredentialID == "" {
		t.Fatalf("EnrollUserHardwareSudoKey(peerAdmin): %+v err=%v", keyPeer, err)
	}

	reauthOpts, err := svc.BeginUserSudoReauthOptions(ctx, admin, org.OrgID, "prod.maintenance.cutover", "localhost")
	if err != nil || len(reauthOpts.AllowCredentials) == 0 {
		t.Fatalf("expected constrained non-empty allowCredentials in BeginUserSudoReauthOptions, got %+v err=%v", reauthOpts, err)
	}

	dcOpen, err := svc.CreateOrgDualControlRequest(ctx, admin, control.CreateDualControlInput{
		OrgID:               org.OrgID,
		Action:              "prod.maintenance.cutover",
		TargetResource:      "env:" + envRec.EnvID,
		Reason:              "Planned Wave 75 zero-data-loss production upgrade",
		RequiredApprovals:   2,
		PerformHardwareSign: true,
		RPID:                "localhost",
		Origin:              "http://localhost",
	})
	if err != nil || dcOpen.CurrentApprovals != 1 || dcOpen.Status == "quorum_sealed" {
		t.Fatalf("CreateOrgDualControlRequest(2-of-2): %+v err=%v", dcOpen, err)
	}

	// Self-approval of 2nd hardware quorum slot by `admin` MUST fail closed!
	if _, selfErr := svc.ApproveOrgDualControlRequest(ctx, admin, control.ApproveDualControlInput{
		OrgID:               org.OrgID,
		RequestID:           dcOpen.RequestID,
		PerformHardwareSign: true,
		RPID:                "localhost",
		Origin:              "http://localhost",
	}); !errors.Is(selfErr, auth.ErrDualControlDistinctApproverRequired) {
		t.Fatalf("expected ErrDualControlDistinctApproverRequired on self-approval, got %v", selfErr)
	}

	dcSealed, err := svc.ApproveOrgDualControlRequest(ctx, peerAdmin, control.ApproveDualControlInput{
		OrgID:               org.OrgID,
		RequestID:           dcOpen.RequestID,
		PerformHardwareSign: true,
		RPID:                "localhost",
		Origin:              "http://localhost",
	})
	if err != nil || dcSealed.Status != "quorum_sealed" || dcSealed.CurrentApprovals != 2 || dcSealed.PermitTokenHex == "" || dcSealed.PermitEd25519Pub == "" {
		t.Fatalf("ApproveOrgDualControlRequest(peerAdmin): %+v err=%v", dcSealed, err)
	}

	// =========================================================================
	// 2. Enable Edge Maintenance Curtain (Retry-After: 45, BypassCIDRs: 127.0.0.1/32)
	// =========================================================================
	maintPol, err := svc.SetEnvironmentMaintenanceMode(ctx, admin, control.SetMaintenanceModeInput{
		OrgID:         org.OrgID,
		EnvID:         envRec.EnvID,
		Enabled:       true,
		Title:         "Wave 75 Planned Upgrade Window",
		Message:       "Applying dual-control verified release v2.0.0.",
		RetryAfterSec: 45,
		BypassCIDRs:   []string{"127.0.0.1/32"},
		StatusURL:     "https://status.wave75.pilot.internal/" + org.Slug,
	})
	if err != nil || !maintPol.MaintenanceMode {
		t.Fatalf("SetEnvironmentMaintenanceMode(enable): %+v err=%v", maintPol, err)
	}

	pubMaint, err := svc.BuildPublicStatusSummary(ctx, org.Slug)
	if err != nil || pubMaint.OverallState != "maintenance" {
		t.Fatalf("expected public status summary OverallState=maintenance, got %+v err=%v", pubMaint, err)
	}

	// External client over Docker bridge MUST receive 503 + Retry-After: 45 (both HTML & JSON, even with spoofed X-Forwarded-For: 127.0.0.1!)
	codeHTML, hdrHTML, bodyHTML := doExternalHTTPS(http.MethodGet, "/items", "", map[string]string{
		"Accept":          "text/html",
		"X-Forwarded-For": "127.0.0.1",
	})
	if codeHTML != http.StatusServiceUnavailable || hdrHTML.Get("Retry-After") != "45" || hdrHTML.Get("X-RawGo-Maintenance") != "active" || !strings.Contains(bodyHTML, "Wave 75 Planned Upgrade Window") {
		t.Fatalf("expected 503 HTML maintenance curtain (Retry-After=45), got code=%d hdr=%v body=%s", codeHTML, hdrHTML, bodyHTML)
	}

	codeJSON, hdrJSON, bodyJSON := doExternalHTTPS(http.MethodGet, "/items", "", map[string]string{
		"Accept":          "application/json",
		"X-Forwarded-For": "127.0.0.1",
	})
	if codeJSON != http.StatusServiceUnavailable || hdrJSON.Get("Retry-After") != "45" || !strings.Contains(bodyJSON, `"maintenance":true`) || !strings.Contains(bodyJSON, `"retry_after_sec":45`) {
		t.Fatalf("expected 503 JSON maintenance curtain, got code=%d hdr=%v body=%s", codeJSON, hdrJSON, bodyJSON)
	}

	// Allowlisted internal probe from 127.0.0.1 inside container (`127.0.0.1/32`) MUST bypass maintenance and receive 200 OK!
	probeLoopbackBypass := func(path string) (int, string) {
		t.Helper()
		py := fmt.Sprintf(`import ssl, socket
ctx = ssl.create_default_context()
ctx.check_hostname = False
ctx.verify_mode = ssl.CERT_NONE
raw = socket.create_connection(("127.0.0.1", %d), timeout=5)
tls_sock = ctx.wrap_socket(raw, server_hostname=%q)
tls_sock.sendall(f"GET %s HTTP/1.1\r\nHost: %s\r\nConnection: close\r\n\r\n".encode())
data = b""
while True:
    chunk = tls_sock.recv(4096)
    if not chunk:
        break
    data += chunk
tls_sock.close()
head, _, body = data.decode("utf-8", "replace").partition("\r\n\r\n")
status_code = int(head.splitlines()[0].split()[1])
print(f"STATUS:{status_code}")
print("BODY:" + body)`, httpsPort, appDomain, path, appDomain)
		out, perr := exec.CommandContext(ctx, "docker", "exec", cname, "python3", "-c", py).CombinedOutput()
		if perr != nil {
			t.Fatalf("probeLoopbackBypass(%s) failed: %v\n%s", path, perr, string(out))
		}
		txt := string(out)
		status := 0
		var body string
		for _, ln := range strings.Split(txt, "\n") {
			if strings.HasPrefix(ln, "STATUS:") {
				_, _ = fmt.Sscanf(strings.TrimPrefix(ln, "STATUS:"), "%d", &status)
			}
		}
		if idx := strings.Index(txt, "BODY:"); idx >= 0 {
			body = txt[idx+5:]
		}
		return status, body
	}

	if st, b := probeLoopbackBypass("/items"); st != http.StatusOK || !strings.Contains(b, `"Protected By Dual-Control & Maintenance Curtain"`) {
		t.Fatalf("expected 127.0.0.1/32 bypass probe to receive 200 OK /items, got status=%d body=%s", st, b)
	}

	// =========================================================================
	// 3. 4-Eyes Guardrail Quorum Promotion of v2.0.0 Behind Active Maintenance Curtain
	// =========================================================================
	if _, err := svc.ConfigureEnvironmentGuardrailPolicy(ctx, admin, control.ConfigureGuardrailPolicyInput{
		OrgID:               org.OrgID,
		EnvID:               envRec.EnvID,
		Enabled:             true,
		RequirePeerApproval: true,
		RequiredApprovals:   1,
		ApprovalTTLMinutes:  30,
	}); err != nil {
		t.Fatalf("ConfigureEnvironmentGuardrailPolicy(4-eyes): %v", err)
	}

	v2SHA, err := profiles.CommitRepoReleaseVariant(ctx, domain.FrameworkRawNode, repoDir, "v2.0.0", false, 1, 1)
	if err != nil {
		t.Fatalf("CommitRepoReleaseVariant(v2.0.0): %v", err)
	}

	if _, pErr := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{
		OrgID: org.OrgID, EnvID: envRec.EnvID, CommitSHA: v2SHA,
	}); !errors.Is(pErr, control.ErrPeerApprovalRequired) {
		t.Fatalf("expected ErrPeerApprovalRequired on unapproved v2.0.0 deploy, got %v", pErr)
	}

	pending := svc.ListOrgApprovalRequests(ctx, org.OrgID)
	if len(pending) == 0 || pending[0].Status != "pending" {
		t.Fatalf("expected pending approval request, got %+v", pending)
	}
	if _, sErr := svc.DecideApprovalRequest(ctx, admin, control.DecideApprovalRequestInput{
		OrgID: org.OrgID, ApprovalID: pending[0].ApprovalID, Decision: "approve", Reason: "attempting self-approval",
	}); !errors.Is(sErr, control.ErrInsufficientRole) {
		t.Fatalf("expected initiator self-approval denied with ErrInsufficientRole, got %v", sErr)
	}

	approved, err := svc.DecideApprovalRequest(ctx, peerAdmin, control.DecideApprovalRequestInput{
		OrgID:      org.OrgID,
		ApprovalID: pending[0].ApprovalID,
		Decision:   "approve",
		Reason:     "Dual-control permit " + dcSealed.RequestID + " verified; promoting v2.0.0 behind maintenance curtain",
	})
	if err != nil || approved.Status != "executed" || approved.ResultOperationID == "" {
		t.Fatalf("DecideApprovalRequest(peerAdmin) failed: %+v err=%v", approved, err)
	}
	if done := waitOp(approved.ResultOperationID); done.State != domain.OpSucceeded {
		t.Fatalf("v2.0.0 deploy behind maintenance curtain failed: %+v", done)
	}

	// Verify internal 127.0.0.1/32 operator probe already sees v2.0.0 while external public client is STILL gated on 503!
	if st, b := probeLoopbackBypass("/"); st != http.StatusOK || !strings.Contains(b, "v2.0.0") {
		t.Fatalf("expected internal bypass probe to see v2.0.0 behind curtain, got status=%d body=%s", st, b)
	}
	if codeStill503, _, _ := doExternalHTTPS(http.MethodGet, "/items", "", nil); codeStill503 != http.StatusServiceUnavailable {
		t.Fatalf("expected external client still gated by 503 before lifting maintenance curtain, got %d", codeStill503)
	}

	// =========================================================================
	// 4. Lift Maintenance Curtain -> Public TLS 1.3 SNI Traffic Resumes 200 OK on v2.0.0!
	// =========================================================================
	if _, err := svc.SetEnvironmentMaintenanceMode(ctx, admin, control.SetMaintenanceModeInput{
		OrgID:   org.OrgID,
		EnvID:   envRec.EnvID,
		Enabled: false,
	}); err != nil {
		t.Fatalf("SetEnvironmentMaintenanceMode(disable): %v", err)
	}

	pubResumed, err := svc.BuildPublicStatusSummary(ctx, org.Slug)
	if err != nil || pubResumed.OverallState != "operational" {
		t.Fatalf("expected public status restored to operational, got %+v err=%v", pubResumed, err)
	}

	codeLiveH, _, bodyLiveH := doExternalHTTPS(http.MethodGet, "/healthz", "", nil)
	if codeLiveH != http.StatusOK || !strings.Contains(bodyLiveH, `"v2.0.0"`) {
		t.Fatalf("expected external TLS 1.3 /healthz 200 OK on v2.0.0 after lifting curtain, got code=%d body=%s", codeLiveH, bodyLiveH)
	}
	codeLiveItems, _, bodyLiveItems := doExternalHTTPS(http.MethodGet, "/items", "", nil)
	if codeLiveItems != http.StatusOK || !strings.Contains(bodyLiveItems, `"Protected By Dual-Control & Maintenance Curtain"`) {
		t.Fatalf("expected external TLS 1.3 /items 200 OK preserved after lifting curtain, got code=%d body=%s", codeLiveItems, bodyLiveItems)
	}

	t.Logf("SSHD_DUAL_CONTROL_MAINTENANCE_BYPASS_CUTOVER_PASS: 2-of-2 FIDO2 permit=%s..%s, 503 Retry-After=45 enforced (XFF-spoof-proof), 127.0.0.1/32 bypass verified, 4-eyes v2.0.0 promoted & resumed 200 OK over http-01 TLS 1.3 SNI!",
		dcSealed.PermitTokenHex[:8], dcSealed.PermitTokenHex[len(dcSealed.PermitTokenHex)-8:])
}
