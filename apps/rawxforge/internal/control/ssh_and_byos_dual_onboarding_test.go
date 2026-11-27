package control_test

import (
	"context"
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

func reserveFreeLocalTCPPort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("net.Listen: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port
}

func TestOptionABYOSKitAndOptionBSSHProvisionValidationAndLiveContainers(t *testing.T) {
	ctx := context.Background()

	// 1. Canonical zero-Docker security & input validation checks
	strictSvc, err := control.New(control.Options{
		AppRoot:            filepath.Join("..", ".."),
		RawGoRoot:          filepath.Join("..", "..", "..", ".."),
		DataDir:            filepath.Join(t.TempDir(), "strict-control"),
		HTTPAddr:           "127.0.0.1:0",
		BootstrapToken:     "rfboot_strict_ssh_0123456789abcdef",
		AllowLocalFixtures: false,
	})
	if err != nil {
		t.Fatalf("control.New(strict): %v", err)
	}
	if err := strictSvc.Start(ctx); err != nil {
		t.Fatalf("strictSvc.Start: %v", err)
	}
	defer func() { _ = strictSvc.Shutdown(context.Background()) }()

	strictAdmin, strictOrg, err := strictSvc.BootstrapFirstAdmin(
		ctx,
		"rfboot_strict_ssh_0123456789abcdef",
		"strict-ssh@firstprinciplelab.test",
		"Strict Admin",
		"FirstPrinciple#2026!",
		"Strict SSH Org",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin(strict): %v", err)
	}

	// Reject malformed / option-injection SSH targets & key paths
	for _, badTarget := range []string{"", "justhostname", "-oProxyCommand=id@example.com", "root@-badhost"} {
		if _, err := strictSvc.ProvisionBYOSServerViaSSH(ctx, strictAdmin, strictOrg.OrgID, control.SSHProvisionSpec{
			Name:      "bad-target",
			SSHTarget: badTarget,
		}); err == nil {
			t.Fatalf("expected invalid SSHTarget %q to be rejected", badTarget)
		}
	}
	if _, err := strictSvc.ProvisionBYOSServerViaSSH(ctx, strictAdmin, strictOrg.OrgID, control.SSHProvisionSpec{
		Name:         "bad-key",
		SSHTarget:    "root@203.0.113.10",
		IdentityFile: "-oProxyCommand=evil",
	}); err == nil {
		t.Fatalf("expected option-like IdentityFile to be rejected")
	}
	// Reject loopback SSH target when AllowLocalFixtures == false
	if _, err := strictSvc.ProvisionBYOSServerViaSSH(ctx, strictAdmin, strictOrg.OrgID, control.SSHProvisionSpec{
		Name:      "loopback-blocked",
		SSHTarget: "root@127.0.0.1",
	}); err == nil || !strings.Contains(err.Error(), "allow-local-fixtures") {
		t.Fatalf("expected loopback SSH target to be blocked when AllowLocalFixtures=false, got %v", err)
	}

	// 2. End-to-end Option A (BYOS Kit) + Option B (1-Click SSH Auto-Provision) in Real Chrome against disposable Linux VPS containers
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("docker not installed; skipping live Linux sshd container portion")
	}
	if _, err := exec.LookPath("ssh-keygen"); err != nil {
		t.Skip("ssh-keygen not installed; skipping live Linux sshd container portion")
	}
	if err := exec.Command("docker", "image", "inspect", "rf-sshd-vps:local").Run(); err != nil {
		t.Skip("rf-sshd-vps:local image not present; skipping live Linux sshd container portion")
	}

	baseDir := t.TempDir()
	svc, err := control.New(control.Options{
		AppRoot:            filepath.Join("..", ".."),
		RawGoRoot:          filepath.Join("..", "..", "..", ".."),
		DataDir:            filepath.Join(baseDir, "control"),
		HTTPAddr:           "127.0.0.1:0",
		BootstrapToken:     "rfboot_dual_vps_0123456789abcdef",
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
		"rfboot_dual_vps_0123456789abcdef",
		"ops-dual@firstprinciplelab.test",
		"Dual Flow Operator",
		"FirstPrinciple#2026!",
		"Starter Org",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}
	org, err := svc.CreateOrganization(ctx, admin, "First Principle Lab Staging", "ops-dual@firstprinciplelab.test", "scale")
	if err != nil {
		t.Fatalf("CreateOrganization(scale): %v", err)
	}

	// Mint ephemeral Ed25519 SSH keypair inside baseDir (never touching ~/.ssh!)
	sshDir := filepath.Join(baseDir, "ephemeral-ssh")
	if err := os.MkdirAll(sshDir, 0o700); err != nil {
		t.Fatalf("MkdirAll(sshDir): %v", err)
	}
	keyPath := filepath.Join(sshDir, "id_ed25519")
	if out, err := exec.Command("ssh-keygen", "-t", "ed25519", "-N", "", "-f", keyPath, "-q").CombinedOutput(); err != nil {
		t.Fatalf("ssh-keygen: %v (%s)", err, string(out))
	}
	pubKeyBytes, err := os.ReadFile(keyPath + ".pub")
	if err != nil {
		t.Fatalf("ReadFile(pubKey): %v", err)
	}

	startLinuxVPSContainer := func(suffix string) (cname string, sshPort, rpcPort, httpPort int) {
		cname = fmt.Sprintf("rf-test-vps-%s-%d", suffix, time.Now().UnixNano()%100000)
		sshPort = reserveFreeLocalTCPPort(t)
		rpcPort = reserveFreeLocalTCPPort(t)
		httpPort = reserveFreeLocalTCPPort(t)

		runArgs := []string{
			"run", "-d", "--name", cname,
			"-p", fmt.Sprintf("127.0.0.1:%d:22", sshPort),
			"-p", fmt.Sprintf("127.0.0.1:%d:%d", rpcPort, rpcPort),
			"-p", fmt.Sprintf("127.0.0.1:%d:%d", httpPort, httpPort),
			"rf-sshd-vps:local",
			"/usr/sbin/sshd", "-D", "-e",
			"-o", "PermitRootLogin=prohibit-password",
			"-o", "PubkeyAuthentication=yes",
			"-o", "PasswordAuthentication=no",
		}
		if out, err := exec.Command("docker", runArgs...).CombinedOutput(); err != nil {
			t.Fatalf("docker run %s: %v (%s)", cname, err, string(out))
		}
		t.Cleanup(func() {
			_ = exec.Command("docker", "rm", "-f", cname).Run()
		})

		installKeyScript := fmt.Sprintf("mkdir -p /root/.ssh && chmod 700 /root/.ssh && printf '%%s\\n' %q >/root/.ssh/authorized_keys && chmod 600 /root/.ssh/authorized_keys", strings.TrimSpace(string(pubKeyBytes)))
		if out, err := exec.Command("docker", "exec", cname, "sh", "-c", installKeyScript).CombinedOutput(); err != nil {
			t.Fatalf("install authorized_keys in %s: %v (%s)", cname, err, string(out))
		}
		// Wait until sshd accepts TCP connections
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			if c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", sshPort), 300*time.Millisecond); err == nil {
				_ = c.Close()
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
		return cname, sshPort, rpcPort, httpPort
	}

	cdp, closeChrome := startRealChromeCDP(t)
	defer closeChrome()

	vpsAContainer, _, vpsARPCPort, vpsAHTTPPort := startLinuxVPSContainer("opt-a")
	_, vpsBSSHPort, vpsBRPCPort, vpsBHTTPPort := startLinuxVPSContainer("opt-b")
	baseURL := "http://" + svc.Addr()
	cdp.setViewport(t, 1440, 900, false)

	// Sign in via Real Chrome
	cdp.navigateAndWait(t, baseURL+"/login")
	cdp.drainLoadEvents()
	cdp.evalString(t, `(() => {
		document.getElementById('login-email').value = 'ops-dual@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.querySelector('form[action="/login"]').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	// Navigate to /servers for the Scale org
	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)

	// =========================================================================
	// FLOW A: Generate Turnkey BYOS Kit in Chrome -> Download Binary & Script -> Run on VPS A -> Verify
	// =========================================================================
	cdp.drainLoadEvents()
	cdp.evalString(t, fmt.Sprintf(`(() => {
		const optA = document.querySelector('form[action^="/servers/bootstrap-kit"]');
		optA.closest('details').open = true;
		document.getElementById('kit-name').value = 'vps-opt-a-manual';
		document.getElementById('kit-arch-amd64').checked = true;
		document.getElementById('kit-rpc').value = '%d';
		document.getElementById('kit-http').value = '%d';
		document.getElementById('kit-https').value = '8443';
		optA.requestSubmit();
		return '';
	})()`, vpsARPCPort, vpsAHTTPPort))
	cdp.waitForLoad(t)

	kitInfo := cdp.evalString(t, `(() => {
		const card = document.getElementById('byos-kit-ready');
		if (!card) return 'missing';
		const srvId = card.getAttribute('data-rf-byos-kit') || '';
		const binHref = card.querySelector('a[href*="/agent-binary"]')?.getAttribute('href') || '';
		const shHref = card.querySelector('a[href*="/bootstrap.sh"]')?.getAttribute('href') || '';
		return [srvId, binHref, shHref].join('|');
	})()`)
	parts := strings.Split(kitInfo, "|")
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" || parts[2] == "" {
		t.Fatalf("expected #byos-kit-ready with download links after Option A submit, got %q", kitInfo)
	}
	srvAID := parts[0]

	// Download static Linux binary & bootstrap.sh using the authenticated session cookie from Chrome, or via service helpers
	scriptText, _, err := svc.RenderBYOSBootstrapScript(ctx, admin, org.OrgID, srvAID)
	if err != nil {
		t.Fatalf("RenderBYOSBootstrapScript: %v", err)
	}
	agentBinPath, _, err := svc.BuildLinuxAgentBinary(ctx, "amd64")
	if err != nil {
		t.Fatalf("BuildLinuxAgentBinary: %v", err)
	}
	kitTmp := filepath.Join(baseDir, "kit-a")
	_ = os.MkdirAll(kitTmp, 0o700)
	scriptFile := filepath.Join(kitTmp, "bootstrap.sh")
	_ = os.WriteFile(scriptFile, []byte(scriptText), 0o755)

	if out, err := exec.Command("docker", "cp", agentBinPath, vpsAContainer+":/root/rawxforge-agent-linux-amd64").CombinedOutput(); err != nil {
		t.Fatalf("docker cp agent binary to VPS A: %v (%s)", err, string(out))
	}
	if out, err := exec.Command("docker", "cp", scriptFile, vpsAContainer+":/root/bootstrap.sh").CombinedOutput(); err != nil {
		t.Fatalf("docker cp bootstrap.sh to VPS A: %v (%s)", err, string(out))
	}
	if out, err := exec.Command("docker", "exec", "-w", "/root", vpsAContainer, "bash", "/root/bootstrap.sh").CombinedOutput(); err != nil {
		t.Fatalf("run bootstrap.sh on VPS A: %v (%s)", err, string(out))
	}
	certABytes, err := exec.Command("docker", "exec", vpsAContainer, "cat", "/var/lib/rawxforge/agent_cert.pem").Output()
	if err != nil || !strings.Contains(string(certABytes), "BEGIN CERTIFICATE") {
		t.Fatalf("read agent_cert.pem from VPS A: %v (%s)", err, string(certABytes))
	}

	// Complete Option A verification in Chrome modal (leaving raw_token empty — already sealed in Vault!)
	cdp.drainLoadEvents()
	cdp.evalString(t, fmt.Sprintf(`(() => {
		const btn = document.querySelector('[data-rf-open-dialog="verify-dlg-%s"]');
		btn.click();
		const dlg = document.getElementById('verify-dlg-%s');
		dlg.querySelector('input[name="rpc_addr"]').value = '127.0.0.1:%d';
		dlg.querySelector('textarea[name="cert_pem"]').value = %q;
		dlg.querySelector('form').requestSubmit();
		return '';
	})()`, srvAID, srvAID, vpsARPCPort, strings.TrimSpace(string(certABytes))))
	cdp.waitForLoad(t)

	// =========================================================================
	// FLOW B: 1-Click Direct SSH Auto-Provision & Enroll in Chrome (including :user-invalid UX check)
	// =========================================================================
	invalidState := cdp.evalString(t, `(() => {
		const det = document.getElementById('ssh-provision-disclosure');
		det.open = true;
		const targetInput = document.getElementById('ssh-prov-target');
		targetInput.focus();
		targetInput.value = 'not-a-valid-ssh-target';
		targetInput.dispatchEvent(new Event('input', { bubbles: true }));
		targetInput.blur();
		targetInput.dispatchEvent(new Event('blur', { bubbles: true }));
		const section = targetInput.closest('.rf-form-section');
		const borderColor = getComputedStyle(section).borderInlineStartColor;
		return [targetInput.getAttribute('aria-invalid'), String(!document.getElementById('ssh-prov-target-err').hidden), borderColor !== ''].join('|');
	})()`)
	if invalidState != "true|true|true" {
		t.Fatalf("expected :user-invalid + aria-invalid + error message on bad SSH target blur, got %q", invalidState)
	}

	cdp.drainLoadEvents()
	cdp.evalString(t, fmt.Sprintf(`(() => {
		document.getElementById('ssh-prov-name').value = 'vps-opt-b-ssh';
		const t = document.getElementById('ssh-prov-target');
		t.value = 'root@127.0.0.1';
		t.dispatchEvent(new Event('input', { bubbles: true }));
		document.getElementById('ssh-prov-port').value = '%d';
		document.getElementById('ssh-prov-key').value = %q;
		document.getElementById('ssh-arch-auto').checked = true;
		document.getElementById('ssh-prov-rpc').value = '%d';
		document.getElementById('ssh-prov-http').value = '%d';
		document.getElementById('ssh-prov-https').value = '8443';
		document.querySelector('form[action^="/servers/ssh-provision"]').requestSubmit();
		return '';
	})()`, vpsBSSHPort, keyPath, vpsBRPCPort, vpsBHTTPPort))
	cdp.waitForLoad(t)

	bothOnline := cdp.evalString(t, `(() => {
		const txt = document.body.innerText;
		return [
			txt.includes('Provisioned and verified vps-opt-b-ssh (linux/amd64) over SSH'),
			txt.includes('vps-opt-a-manual'),
			txt.includes('vps-opt-b-ssh')
		].join('|');
	})()`)
	if bothOnline != "true|true|true" {
		flashDebug := cdp.evalString(t, `window.location.search`)
		t.Fatalf("expected both Option A and Option B Linux VPS hosts to be online on /servers, got %q (query=%s)", bothOnline, flashDebug)
	}

	servers, err := svc.ListServers(ctx, admin, org.OrgID)
	if err != nil {
		t.Fatalf("ListServers: %v", err)
	}
	var srvA, srvB domain.Server
	for _, s := range servers {
		if s.Name == "vps-opt-a-manual" {
			srvA = s
		} else if s.Name == "vps-opt-b-ssh" {
			srvB = s
		}
	}
	if srvA.State != domain.ServerOnline || srvB.State != domain.ServerOnline {
		t.Fatalf("expected both servers online: srvA=%+v srvB=%+v", srvA, srvB)
	}

	// Deploy NexosJs to VPS A (Option A) and RawNode to VPS B (Option B) and verify live HTTP traffic!
	nexosRepo := filepath.Join(baseDir, "nexos-repo")
	if _, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkNexosJS, "enterprise", nexosRepo, svc.HostEnvironment()); err != nil {
		t.Fatalf("MaterializeRepresentativeRepo(nexosjs): %v", err)
	}
	rawnodeRepo := filepath.Join(baseDir, "rawnode-repo")
	if _, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", rawnodeRepo, svc.HostEnvironment()); err != nil {
		t.Fatalf("MaterializeRepresentativeRepo(rawnode): %v", err)
	}

	rcNexos, err := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", "fpl/nexosjs-docs", "fpl/nexosjs-docs", nexosRepo, "main", "", "", false)
	if err != nil {
		t.Fatalf("ConnectRepository(nexos): %v", err)
	}
	rcRawNode, err := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", "fpl/rawnode-docs", "fpl/rawnode-docs", rawnodeRepo, "main", "", "", false)
	if err != nil {
		t.Fatalf("ConnectRepository(rawnode): %v", err)
	}

	proj, err := svc.CreateProject(ctx, admin, org.OrgID, "Docs Fleet", "NexosJs + RawNode across Option A & Option B VPSs")
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	svcNexos, err := svc.CreateService(ctx, admin, domain.Service{
		OrgID:           org.OrgID,
		ProjectID:       proj.ProjectID,
		RepoID:          rcNexos.RepoID,
		Name:            "nexosjs-docs",
		Framework:       domain.FrameworkNexosJS,
		CompositionMode: "enterprise",
		Branch:          "main",
	})
	if err != nil {
		t.Fatalf("CreateService(nexos): %v", err)
	}
	svcRawNode, err := svc.CreateService(ctx, admin, domain.Service{
		OrgID:           org.OrgID,
		ProjectID:       proj.ProjectID,
		RepoID:          rcRawNode.RepoID,
		Name:            "rawnode-docs",
		Framework:       domain.FrameworkRawNode,
		CompositionMode: "mvc",
		Branch:          "main",
	})
	if err != nil {
		t.Fatalf("CreateService(rawnode): %v", err)
	}

	envA, err := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID:            org.OrgID,
		ProjectID:        proj.ProjectID,
		ServiceID:        svcNexos.ServiceID,
		ServerID:         srvA.ServerID,
		Name:             "Staging VPS-A",
		Kind:             "staging",
		Domain:           "nexos.staging.fpl.local",
		AllowRootFixture: true,
	})
	if err != nil {
		t.Fatalf("CreateEnvironment(envA): %v", err)
	}
	envB, err := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID:            org.OrgID,
		ProjectID:        proj.ProjectID,
		ServiceID:        svcRawNode.ServiceID,
		ServerID:         srvB.ServerID,
		Name:             "Staging VPS-B",
		Kind:             "staging",
		Domain:           "rawnode.staging.fpl.local",
		AllowRootFixture: true,
	})
	if err != nil {
		t.Fatalf("CreateEnvironment(envB): %v", err)
	}

	opA, err := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{OrgID: org.OrgID, EnvID: envA.EnvID, Branch: "main"})
	if err != nil {
		t.Fatalf("TriggerDeployment(envA): %v", err)
	}
	opB, err := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{OrgID: org.OrgID, EnvID: envB.EnvID, Branch: "main"})
	if err != nil {
		t.Fatalf("TriggerDeployment(envB): %v", err)
	}

	wctx, cancel := context.WithTimeout(ctx, 120*time.Second)
	defer cancel()
	doneA, err := svc.WaitForOperation(wctx, org.OrgID, opA.OperationID)
	if err != nil || doneA.State != domain.OpSucceeded {
		t.Fatalf("NexosJs deploy to Option A VPS failed: %v (%s)", err, doneA.ErrorMessage)
	}
	doneB, err := svc.WaitForOperation(wctx, org.OrgID, opB.OperationID)
	if err != nil || doneB.State != domain.OpSucceeded {
		t.Fatalf("RawNode deploy to Option B VPS failed: %v (%s)", err, doneB.ErrorMessage)
	}

	probe := func(port int, host string) string {
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d/version", port), nil)
		req.Host = host
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("GET %s /version on port %d: %v", host, port, err)
		}
		b, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 OK from %s, got %d (%s)", host, resp.StatusCode, string(b))
		}
		return string(b)
	}

	verA := probe(vpsAHTTPPort, "nexos.staging.fpl.local")
	verB := probe(vpsBHTTPPort, "rawnode.staging.fpl.local")
	if !strings.Contains(verA, "nexosjs") || !strings.Contains(verB, "rawnode") {
		t.Fatalf("unexpected live /version responses: A=%s B=%s", verA, verB)
	}

	cdp.assertZeroBrowserErrors(t)
}
