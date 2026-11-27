package control_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/agent"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/control"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/profiles"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/providers"
	"github.com/ericsonweah/rawgo/primitives/rpc"
)

func TestPilotReadinessLinuxRealAppsDetachAndPortableHandoff(t *testing.T) {
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("docker not installed; skipping disposable Linux container pilot readiness E2E")
	}
	if err := exec.Command("docker", "image", "inspect", "rf-sshd-vps:local").Run(); err != nil {
		t.Skip("rf-sshd-vps:local image not present; skipping disposable Linux container pilot readiness E2E")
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
		BootstrapToken:     "rfboot_pilot_linux_0123456789abcdef",
		AllowLocalFixtures: true,
	})
	if err != nil {
		t.Fatalf("control.New: %v", err)
	}
	if err := svc.Start(ctx); err != nil {
		t.Fatalf("svc.Start: %v", err)
	}
	svcClosed := false
	defer func() {
		if !svcClosed {
			_ = svc.Shutdown(context.Background())
		}
	}()

	admin, _, err := svc.BootstrapFirstAdmin(
		ctx,
		"rfboot_pilot_linux_0123456789abcdef",
		"pilot-admin@firstprinciplelab.test",
		"Pilot Admin",
		"FirstPrinciple#2026!",
		"Bootstrap Workspace",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}
	org, err := svc.CreateOrganization(ctx, admin, "First Principle Lab Pilot", "pilot-admin@firstprinciplelab.test", "scale")
	if err != nil {
		t.Fatalf("CreateOrganization(scale): %v", err)
	}

	viewerUser, err := svc.RegisterAdditionalUser(ctx, "pilot-viewer@firstprinciplelab.test", "Pilot Viewer", "ViewerStrong#2026!")
	if err != nil {
		t.Fatalf("RegisterAdditionalUser(viewer): %v", err)
	}
	if _, err := svc.AddMember(ctx, admin, org.OrgID, viewerUser.Email, domain.RoleViewer); err != nil {
		t.Fatalf("AddMember(viewer): %v", err)
	}
	_, adminTok, err := svc.MintAPIToken(ctx, admin, org.OrgID, "pilot-admin-cli", domain.RoleAdmin, 7)
	if err != nil {
		t.Fatalf("MintAPIToken(admin): %v", err)
	}
	_, viewerTok, err := svc.MintAPIToken(ctx, viewerUser, org.OrgID, "pilot-viewer-ro", domain.RoleViewer, 7)
	if err != nil {
		t.Fatalf("MintAPIToken(viewer): %v", err)
	}

	// Build rawxforge CLI binary once for CLI parity verification (`server-detach-preview` & `server-detach`)
	cliBin := filepath.Join(baseDir, "rawxforge-cli")
	buildCLICmd := exec.CommandContext(ctx, "go", "build", "-o", cliBin, "./cmd/rawxforge")
	buildCLICmd.Dir = appRoot
	buildCLICmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOWORK=off", "GOPROXY=off", "GOSUMDB=off")
	if out, err := buildCLICmd.CombinedOutput(); err != nil {
		t.Fatalf("build rawxforge CLI: %v (%s)", err, string(out))
	}

	agentBinPath, _, err := svc.BuildLinuxAgentBinary(ctx, "amd64")
	if err != nil {
		t.Fatalf("BuildLinuxAgentBinary(amd64): %v", err)
	}
	builderPubHex := hex.EncodeToString(svc.BuilderPublicKey())

	const (
		customerSentinelPath = "/etc/customer-unrelated.conf"
		customerSentinelBody = "CUSTOMER_OWNED_SETTING=keep_intact_v1\nSSH_PORT=22\n"
		customerAuthKeysPath = "/root/.ssh/authorized_keys"
		customerAuthKeysBody = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAICustomerOwnedKeyDoNotTouch customer@pilot\n"
	)

	type linuxHostFixture struct {
		containerName string
		hostID        string
		rpcPort       int
		httpPort      int
		httpsPort     int
		cred          providers.IssuedHostCredential
		certPEM       string
		server        domain.Server
	}

	copyFileIntoContainer := func(cname, srcHostPath, dstContainerPath, permOctal string) {
		f, oerr := os.Open(srcHostPath)
		if oerr != nil {
			t.Fatalf("open %s: %v", srcHostPath, oerr)
		}
		defer func() { _ = f.Close() }()
		cpCmd := exec.CommandContext(ctx, "docker", "exec", "-i", cname, "sh", "-c",
			fmt.Sprintf("cat > %s && chmod %s %s", dstContainerPath, permOctal, dstContainerPath))
		cpCmd.Stdin = f
		if out, cerr := cpCmd.CombinedOutput(); cerr != nil {
			t.Fatalf("stream %s -> %s:%s: %v (%s)", srcHostPath, cname, dstContainerPath, cerr, string(out))
		}
	}

	bootLinuxAgent := func(name, hostID string) linuxHostFixture {
		cname := fmt.Sprintf("rf-pilot-%s-%d", name, time.Now().UnixNano()%100000)
		rpcPort := reserveFreeLocalTCPPort(t)
		httpPort := reserveFreeLocalTCPPort(t)
		httpsPort := reserveFreeLocalTCPPort(t)
		tcpPort := reserveFreeLocalTCPPort(t)

		runArgs := []string{
			"run", "-d", "--name", cname,
			"--tmpfs", "/var/lib/rawxforge:rw,exec,size=512m",
			"--tmpfs", "/tmp:rw,exec,size=256m",
			"--tmpfs", "/var/log:rw,size=64m",
			"-p", fmt.Sprintf("127.0.0.1:%d:%d", rpcPort, rpcPort),
			"-p", fmt.Sprintf("127.0.0.1:%d:%d", httpPort, httpPort),
			"-p", fmt.Sprintf("127.0.0.1:%d:%d", httpsPort, httpsPort),
			"-p", fmt.Sprintf("127.0.0.1:%d:%d", tcpPort, tcpPort),
			"rf-sshd-vps:local",
			"sleep", "3600",
		}
		if out, err := exec.Command("docker", runArgs...).CombinedOutput(); err != nil {
			t.Fatalf("docker run %s: %v (%s)", cname, err, string(out))
		}
		t.Cleanup(func() {
			_ = exec.Command("docker", "rm", "-f", cname).Run()
		})

		seedCmd := "mkdir -p /root/.ssh /var/lib/rawxforge /usr/local/rawx-bin && chmod 700 /root/.ssh /var/lib/rawxforge"
		if out, err := exec.Command("docker", "exec", cname, "sh", "-c", seedCmd).CombinedOutput(); err != nil {
			t.Fatalf("seed customer dirs in %s: %v (%s)", cname, err, string(out))
		}
		writeCustomerFile := func(dstPath, content, permOctal string) {
			wCmd := exec.CommandContext(ctx, "docker", "exec", "-i", cname, "sh", "-c",
				fmt.Sprintf("cat > %s && chmod %s %s", dstPath, permOctal, dstPath))
			wCmd.Stdin = strings.NewReader(content)
			if out, werr := wCmd.CombinedOutput(); werr != nil {
				t.Fatalf("seed %s in %s: %v (%s)", dstPath, cname, werr, string(out))
			}
		}
		writeCustomerFile(customerSentinelPath, customerSentinelBody, "644")
		writeCustomerFile(customerAuthKeysPath, customerAuthKeysBody, "600")
		// Stream agent binary directly into container tmpfs (/tmp/rawxforge-agent) inside its mount namespace
		copyFileIntoContainer(cname, agentBinPath, "/tmp/rawxforge-agent", "755")

		cred, err := providers.MintScopedAgentCredential(hostID)
		if err != nil {
			t.Fatalf("MintScopedAgentCredential(%s): %v", hostID, err)
		}
		startCmd := fmt.Sprintf(
			"nohup /tmp/rawxforge-agent serve --host-id %s --data-dir /var/lib/rawxforge --rpc-addr 0.0.0.0:%d --http-addr 0.0.0.0:%d --https-addr 0.0.0.0:%d --tcp-addr 0.0.0.0:%d --udp-addr 0.0.0.0:%d --token-sha256 %s --builder-pub-hex %s >/var/log/rawxforge-agent.log 2>&1 </dev/null &",
			hostID, rpcPort, httpPort, httpsPort, tcpPort, tcpPort, cred.TokenSHA256, builderPubHex,
		)
		if out, err := exec.Command("docker", "exec", cname, "sh", "-c", startCmd).CombinedOutput(); err != nil {
			t.Fatalf("start rawxforge-agent in %s: %v (%s)", cname, err, string(out))
		}

		var certPEM string
		deadline := time.Now().Add(12 * time.Second)
		for time.Now().Before(deadline) {
			if raw, err := exec.Command("docker", "exec", cname, "cat", "/var/lib/rawxforge/agent_cert.pem").Output(); err == nil && strings.Contains(string(raw), "BEGIN CERTIFICATE") {
				if c, derr := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", rpcPort), 250*time.Millisecond); derr == nil {
					_ = c.Close()
					certPEM = string(raw)
					break
				}
			}
			time.Sleep(100 * time.Millisecond)
		}
		if certPEM == "" {
			logBytes, _ := exec.Command("docker", "exec", cname, "cat", "/var/log/rawxforge-agent.log").CombinedOutput()
			t.Fatalf("agent_cert.pem / RPC listener did not become ready in %s: %s", cname, string(logBytes))
		}

		srv, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "hostinger-"+name, "eu-central-vps", fmt.Sprintf("127.0.0.1:%d", rpcPort), cred.RawToken, certPEM)
		if err != nil {
			t.Fatalf("EnrollBYOSServer(%s): %v", name, err)
		}
		if srv.OSName != "linux" || srv.Arch != "amd64" || srv.State != domain.ServerOnline {
			t.Fatalf("expected enrolled Linux amd64 online server, got %+v", srv)
		}
		return linuxHostFixture{
			containerName: cname,
			hostID:        hostID,
			rpcPort:       rpcPort,
			httpPort:      httpPort,
			httpsPort:     httpsPort,
			cred:          cred,
			certPEM:       certPEM,
			server:        srv,
		}
	}

	vpsPrimary := bootLinuxAgent("primary", "srv_pilot_linux_primary")
	vpsRevoke := bootLinuxAgent("revoke", "srv_pilot_linux_revoke")

	// =========================================================================
	// 1. Live Host Token Rotation (Grace Window + Expiry) & Host-Enforced Revocation (F2, F3)
	// =========================================================================
	rotCred, _, err := svc.RotateServerToken(ctx, admin, org.OrgID, vpsPrimary.server.ServerID, 450*time.Millisecond)
	if err != nil {
		t.Fatalf("RotateServerToken(primary): %v", err)
	}
	// Both previous and rotated tokens MUST work directly against the Linux container HostAgent during grace window
	for _, tok := range []string{vpsPrimary.cred.RawToken, rotCred.RawToken} {
		cli, derr := agent.DialAgentRPC(fmt.Sprintf("127.0.0.1:%d", vpsPrimary.rpcPort), tok, vpsPrimary.hostID, vpsPrimary.certPEM, vpsPrimary.server.TLSFingerprintSHA)
		if derr != nil {
			t.Fatalf("DialAgentRPC during grace window: %v", derr)
		}
		_, ierr := cli.Invoke(ctx, agent.AgentServiceName, "InspectHost", agent.InspectHostReq{}, rpc.CallOptions{Version: agent.AgentContractV2})
		_ = cli.Close()
		if ierr != nil {
			t.Fatalf("expected token to succeed on Linux HostAgent during grace window: %v", ierr)
		}
	}
	// Wait for grace window to expire -> old token MUST be rejected by the Linux HostAgent while rotCred still works
	time.Sleep(650 * time.Millisecond)
	{
		oldCli, _ := agent.DialAgentRPC(fmt.Sprintf("127.0.0.1:%d", vpsPrimary.rpcPort), vpsPrimary.cred.RawToken, vpsPrimary.hostID, vpsPrimary.certPEM, vpsPrimary.server.TLSFingerprintSHA)
		_, oldErr := oldCli.Invoke(ctx, agent.AgentServiceName, "InspectHost", agent.InspectHostReq{}, rpc.CallOptions{Version: agent.AgentContractV2})
		_ = oldCli.Close()
		if oldErr == nil {
			t.Fatalf("expected expired pre-rotation token to be rejected by Linux HostAgent")
		}
		newCli, _ := agent.DialAgentRPC(fmt.Sprintf("127.0.0.1:%d", vpsPrimary.rpcPort), rotCred.RawToken, vpsPrimary.hostID, vpsPrimary.certPEM, vpsPrimary.server.TLSFingerprintSHA)
		_, newErr := newCli.Invoke(ctx, agent.AgentServiceName, "InspectHost", agent.InspectHostReq{}, rpc.CallOptions{Version: agent.AgentContractV2})
		_ = newCli.Close()
		if newErr != nil {
			t.Fatalf("expected rotated token to remain active on Linux HostAgent: %v", newErr)
		}
	}

	// Revoke token on vpsRevoke via REST API -> verify Linux HostAgent rejects raw token immediately AND across agent restart
	{
		revReq, _ := http.NewRequestWithContext(ctx, http.MethodPost,
			fmt.Sprintf("http://%s/api/v1/servers/%s/revoke-token", svc.Addr(), vpsRevoke.server.ServerID),
			strings.NewReader(fmt.Sprintf(`{"org_id":%q}`, org.OrgID)))
		revReq.Header.Set("Authorization", "Bearer "+adminTok)
		revReq.Header.Set("Content-Type", "application/json")
		revResp, err := http.DefaultClient.Do(revReq)
		if err != nil || revResp.StatusCode != http.StatusOK {
			t.Fatalf("POST /api/v1/servers/:id/revoke-token failed: resp=%v err=%v", revResp, err)
		}
		_ = revResp.Body.Close()

		rCli, _ := agent.DialAgentRPC(fmt.Sprintf("127.0.0.1:%d", vpsRevoke.rpcPort), vpsRevoke.cred.RawToken, vpsRevoke.hostID, vpsRevoke.certPEM, vpsRevoke.server.TLSFingerprintSHA)
		_, rErr := rCli.Invoke(ctx, agent.AgentServiceName, "InspectHost", agent.InspectHostReq{}, rpc.CallOptions{Version: agent.AgentContractV2})
		_ = rCli.Close()
		if rErr == nil {
			t.Fatalf("expected revoked token to be rejected immediately by Linux HostAgent")
		}

		// Restart rawxforge-agent inside vpsRevoke passing --token-sha256 again -> tokens.json ("[]") must keep it locked!
		restartCmd := fmt.Sprintf(
			"pkill -f rawxforge-agent || true; sleep 0.3; nohup /tmp/rawxforge-agent serve --host-id %s --data-dir /var/lib/rawxforge --rpc-addr 0.0.0.0:%d --http-addr 0.0.0.0:%d --https-addr 0.0.0.0:%d --token-sha256 %s --builder-pub-hex %s >/var/log/rawxforge-agent.log 2>&1 &",
			vpsRevoke.hostID, vpsRevoke.rpcPort, vpsRevoke.httpPort, vpsRevoke.httpsPort, vpsRevoke.cred.TokenSHA256, builderPubHex,
		)
		_, _ = exec.Command("docker", "exec", vpsRevoke.containerName, "sh", "-c", restartCmd).CombinedOutput()
		time.Sleep(600 * time.Millisecond)

		rCli2, _ := agent.DialAgentRPC(fmt.Sprintf("127.0.0.1:%d", vpsRevoke.rpcPort), vpsRevoke.cred.RawToken, vpsRevoke.hostID, vpsRevoke.certPEM, vpsRevoke.server.TLSFingerprintSHA)
		_, rErr2 := rCli2.Invoke(ctx, agent.AgentServiceName, "InspectHost", agent.InspectHostReq{}, rpc.CallOptions{Version: agent.AgentContractV2})
		_ = rCli2.Close()
		if rErr2 == nil {
			t.Fatalf("expected revoked token to remain rejected after Linux HostAgent restart")
		}
	}

	// =========================================================================
	// 2. Real Upstream NexosJs R1 Hydration Islands + Reference App on Linux (F5, F6, F7, F10)
	// =========================================================================
	hostEnv := svc.HostEnvironment()
	var nexosSourceRoot, rawnodeSourceRoot string
	for _, fq := range hostEnv.Frameworks {
		if fq.Framework == domain.FrameworkNexosJS {
			nexosSourceRoot = fq.SourceRoot
		}
		if fq.Framework == domain.FrameworkRawNode {
			rawnodeSourceRoot = fq.SourceRoot
		}
	}
	if nexosSourceRoot == "" || rawnodeSourceRoot == "" {
		t.Fatalf("expected local upstream NexosJs and RawNode checkouts discovered, got nexos=%q rawnode=%q", nexosSourceRoot, rawnodeSourceRoot)
	}

	nexosRepoDir := filepath.Join(baseDir, "nexos-real-r1-repo")
	if _, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkNexosJS, "enterprise", nexosRepoDir, hostEnv); err != nil {
		t.Fatalf("MaterializeRepresentativeRepo(nexosjs): %v", err)
	}
	// Overlay real upstream www.nexosjs.com/source/examples/r1 (SSR + 3 islands + CSS) & reference-application files
	r1RoutesDir := filepath.Join(nexosSourceRoot, "examples", "r1", "app", "routes")
	for _, fn := range []string{"page.js", "layout.js", "head.js", "counter.client.js", "main.css"} {
		raw, rerr := os.ReadFile(filepath.Join(r1RoutesDir, fn))
		if rerr != nil {
			t.Fatalf("read upstream NexosJs R1 %s: %v", fn, rerr)
		}
		if werr := os.WriteFile(filepath.Join(nexosRepoDir, "app", "routes", fn), raw, 0o640); werr != nil {
			t.Fatalf("write NexosJs R1 %s: %v", fn, werr)
		}
	}
	refDash, err := os.ReadFile(filepath.Join(nexosSourceRoot, "examples", "reference-application", "app", "routes", "dashboard", "page.js"))
	if err != nil {
		t.Fatalf("read upstream NexosJs reference dashboard/page.js: %v", err)
	}
	_ = os.WriteFile(filepath.Join(nexosRepoDir, "app", "routes", "dashboard", "page.js"), refDash, 0o640)

	gitCommitAll := func(repoDir, msg string) string {
		for _, args := range [][]string{
			{"add", "-A"},
			{"commit", "-m", msg},
		} {
			cmd := exec.CommandContext(ctx, "git", args...)
			cmd.Dir = repoDir
			cmd.Env = []string{
				"PATH=/usr/local/bin:/usr/bin:/bin",
				"HOME=" + repoDir,
				"GIT_AUTHOR_NAME=First Principle Pilot",
				"GIT_AUTHOR_EMAIL=pilot@firstprinciplelab.test",
				"GIT_COMMITTER_NAME=First Principle Pilot",
				"GIT_COMMITTER_EMAIL=pilot@firstprinciplelab.test",
			}
			if out, cerr := cmd.CombinedOutput(); cerr != nil {
				t.Fatalf("git %v in %s: %v (%s)", args, repoDir, cerr, string(out))
			}
		}
		revCmd := exec.CommandContext(ctx, "git", "rev-parse", "HEAD")
		revCmd.Dir = repoDir
		out, cerr := revCmd.Output()
		if cerr != nil {
			t.Fatalf("git rev-parse HEAD: %v", cerr)
		}
		return strings.TrimSpace(string(out))
	}

	nexosV1SHA := gitCommitAll(nexosRepoDir, "Overlay real upstream NexosJs R1 islands + reference dashboard")

	proj, err := svc.CreateProject(ctx, admin, org.OrgID, "Pilot Reference Suite", "Real NexosJs + RawNode Linux verification")
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	nexosRepoConn, err := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", "NexosJs R1 Reference", "firstprinciple/nexosjs-r1-ref", nexosRepoDir, "main", "", "", false)
	if err != nil {
		t.Fatalf("ConnectRepository(nexos): %v", err)
	}
	nexosSvc, err := svc.CreateService(ctx, admin, domain.Service{
		OrgID:           org.OrgID,
		ProjectID:       proj.ProjectID,
		Name:            "nexosjs-r1-web",
		Framework:       domain.FrameworkNexosJS,
		CompositionMode: "enterprise",
		RepoID:          nexosRepoConn.RepoID,
		Branch:          "main",
	})
	if err != nil {
		t.Fatalf("CreateService(nexos): %v", err)
	}
	nexosEnv, err := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID:     org.OrgID,
		ServiceID: nexosSvc.ServiceID,
		ServerID:  vpsPrimary.server.ServerID,
		Name:      "Staging",
		Kind:      "staging",
		Domain:    "nexos-pilot.fpl.local",
	})
	if err != nil {
		t.Fatalf("CreateEnvironment(nexos): %v", err)
	}
	const nexosSecretVal = "SuperSecretNexosPilotKey_998877!"
	if _, err := svc.PutEnvSecret(ctx, admin, org.OrgID, nexosEnv.EnvID, "APP_SECRET", nexosSecretVal); err != nil {
		t.Fatalf("PutEnvSecret(nexos): %v", err)
	}

	tDeployStart := time.Now()
	opNexosV1, err := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{
		OrgID:          org.OrgID,
		EnvID:          nexosEnv.EnvID,
		CommitSHA:      nexosV1SHA,
		IdempotencyKey: "pilot-nexos-v1",
	})
	if err != nil {
		t.Fatalf("TriggerDeployment(nexos v1): %v", err)
	}
	// Duplicate idempotency key MUST return the exact same Operation without double-deploying
	opNexosDup, err := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{
		OrgID:          org.OrgID,
		EnvID:          nexosEnv.EnvID,
		CommitSHA:      nexosV1SHA,
		IdempotencyKey: "pilot-nexos-v1",
	})
	if err != nil || opNexosDup.OperationID != opNexosV1.OperationID {
		t.Fatalf("expected duplicate idempotency key to return op %s, got %+v (err=%v)", opNexosV1.OperationID, opNexosDup, err)
	}
	waitCtx, cancelWait := context.WithTimeout(ctx, 90*time.Second)
	resNexosV1, err := svc.WaitForOperation(waitCtx, org.OrgID, opNexosV1.OperationID)
	cancelWait()
	nexosV1DeployMS := time.Since(tDeployStart).Milliseconds()
	if err != nil || resNexosV1.State != domain.OpSucceeded {
		t.Fatalf("NexosJs v1 Linux deploy failed: state=%s err=%v msg=%s", resNexosV1.State, err, resNexosV1.ErrorMessage)
	}

	httpCli := &http.Client{Timeout: 8 * time.Second}
	probeContainerHTTP := func(port int, hostHeader, method, path, jsonBody string) (int, string) {
		var bodyReader io.Reader
		if jsonBody != "" {
			bodyReader = strings.NewReader(jsonBody)
		}
		req, rerr := http.NewRequestWithContext(ctx, method, fmt.Sprintf("http://127.0.0.1:%d%s", port, path), bodyReader)
		if rerr != nil {
			t.Fatalf("NewRequest %s %s: %v", method, path, rerr)
		}
		req.Host = hostHeader
		if jsonBody != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, derr := httpCli.Do(req)
		if derr != nil {
			t.Fatalf("HTTP %s %s (Host=%s) failed: %v", method, path, hostHeader, derr)
		}
		defer func() { _ = resp.Body.Close() }()
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
		return resp.StatusCode, string(b)
	}

	// Verify real upstream NexosJs R1 SSR page, hydration islands, built client assets, reference /dashboard, and /healthz on Linux!
	code, homeHTML := probeContainerHTTP(vpsPrimary.httpPort, nexosEnv.Domain, http.MethodGet, "/", "")
	if code != http.StatusOK || !strings.Contains(homeHTML, "<h1>R1 home</h1>") || !strings.Contains(homeHTML, `data-nexos-island="immediate"`) {
		t.Fatalf("unexpected NexosJs R1 home response (%d): %s", code, homeHTML)
	}
	assetRe := regexp.MustCompile(`(?:href|src)="(\/__nexos\/[^"]+|\/_nexos\/[^"]+|\/\.nexos\/[^"]+)"`)
	assetMatches := assetRe.FindAllStringSubmatch(homeHTML, -1)
	if len(assetMatches) == 0 {
		t.Fatalf("expected built NexosJs asset/island URLs in rendered R1 HTML, got: %s", homeHTML)
	}
	for _, m := range assetMatches {
		acode, abody := probeContainerHTTP(vpsPrimary.httpPort, nexosEnv.Domain, http.MethodGet, m[1], "")
		if acode != http.StatusOK || len(abody) == 0 {
			t.Fatalf("expected built NexosJs asset %s to return 200 OK on Linux, got %d", m[1], acode)
		}
	}
	if dcode, dbody := probeContainerHTTP(vpsPrimary.httpPort, nexosEnv.Domain, http.MethodGet, "/dashboard", ""); dcode != http.StatusOK || !strings.Contains(dbody, "<main") {
		t.Fatalf("expected NexosJs reference /dashboard 200 OK rendered <main>, got %d: %s", dcode, dbody)
	}
	if hcode, hbody := probeContainerHTTP(vpsPrimary.httpPort, nexosEnv.Domain, http.MethodGet, "/healthz", ""); hcode != http.StatusOK || !strings.Contains(hbody, `"ok":true`) {
		t.Fatalf("expected NexosJs /healthz 200 OK, got %d: %s", hcode, hbody)
	}
	// Write persistent customer data into shared/data/items.json
	if pcode, _ := probeContainerHTTP(vpsPrimary.httpPort, nexosEnv.Domain, http.MethodPost, "/items", `{"key":"pilot-record","value":"persisted-across-releases-and-handoff"}`); pcode != http.StatusCreated {
		t.Fatalf("expected POST /items 201 Created, got %d", pcode)
	}

	// Healthy v2 update on Linux (preserving R1 islands while advancing release version to v2.0.0)
	_ = os.WriteFile(filepath.Join(nexosRepoDir, "release_meta.json"), []byte(`{"framework":"nexosjs","composition_mode":"enterprise","release":"v2.0.0","unhealthy":false,"schema_version":1,"min_schema_version":1}`+"\n"), 0o640)
	nexosV2SHA := gitCommitAll(nexosRepoDir, "Release v2.0.0 healthy update")
	opNexosV2, err := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{
		OrgID:     org.OrgID,
		EnvID:     nexosEnv.EnvID,
		CommitSHA: nexosV2SHA,
	})
	if err != nil {
		t.Fatalf("TriggerDeployment(nexos v2): %v", err)
	}
	waitCtx2, cancel2 := context.WithTimeout(ctx, 90*time.Second)
	resNexosV2, err := svc.WaitForOperation(waitCtx2, org.OrgID, opNexosV2.OperationID)
	cancel2()
	if err != nil || resNexosV2.State != domain.OpSucceeded {
		t.Fatalf("NexosJs v2 deploy failed: state=%s err=%v msg=%s", resNexosV2.State, err, resNexosV2.ErrorMessage)
	}
	if vcode, vbody := probeContainerHTTP(vpsPrimary.httpPort, nexosEnv.Domain, http.MethodGet, "/version", ""); vcode != http.StatusOK || !strings.Contains(vbody, `"v2.0.0"`) {
		t.Fatalf("expected /version v2.0.0 after update, got %d: %s", vcode, vbody)
	}

	// Unhealthy v3 candidate -> MUST be rejected pre-cutover while v2.0.0 remains live!
	_ = os.WriteFile(filepath.Join(nexosRepoDir, "release_meta.json"), []byte(`{"framework":"nexosjs","composition_mode":"enterprise","release":"v3.0.0-broken","unhealthy":true,"schema_version":1,"min_schema_version":1}`+"\n"), 0o640)
	nexosV3BadSHA := gitCommitAll(nexosRepoDir, "Release v3.0.0 broken candidate")
	opNexosV3, err := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{
		OrgID:     org.OrgID,
		EnvID:     nexosEnv.EnvID,
		CommitSHA: nexosV3BadSHA,
	})
	if err != nil {
		t.Fatalf("TriggerDeployment(nexos v3 unhealthy): %v", err)
	}
	waitCtx3, cancel3 := context.WithTimeout(ctx, 90*time.Second)
	resNexosV3, _ := svc.WaitForOperation(waitCtx3, org.OrgID, opNexosV3.OperationID)
	cancel3()
	if resNexosV3.State != domain.OpFailed || resNexosV3.ErrorCode != "health_rejected" {
		t.Fatalf("expected unhealthy v3 candidate to fail with health_rejected, got state=%s code=%s", resNexosV3.State, resNexosV3.ErrorCode)
	}
	if vcode, vbody := probeContainerHTTP(vpsPrimary.httpPort, nexosEnv.Domain, http.MethodGet, "/version", ""); vcode != http.StatusOK || !strings.Contains(vbody, `"v2.0.0"`) {
		t.Fatalf("expected v2.0.0 to continue serving untouched after unhealthy v3 rejection, got %d: %s", vcode, vbody)
	}

	// Rollback to v1 -> MUST restore v1.0.0 while keeping persistent /items intact!
	tRollbackStart := time.Now()
	opNexosRB, err := svc.TriggerRollback(ctx, admin, org.OrgID, nexosEnv.EnvID, resNexosV1.ReleaseID)
	if err != nil {
		t.Fatalf("TriggerRollback(nexos -> v1): %v", err)
	}
	waitCtxRB, cancelRB := context.WithTimeout(ctx, 60*time.Second)
	resNexosRB, err := svc.WaitForOperation(waitCtxRB, org.OrgID, opNexosRB.OperationID)
	cancelRB()
	nexosRollbackMS := time.Since(tRollbackStart).Milliseconds()
	if err != nil || resNexosRB.State != domain.OpSucceeded {
		t.Fatalf("NexosJs rollback failed: state=%s err=%v msg=%s", resNexosRB.State, err, resNexosRB.ErrorMessage)
	}
	if vcode, vbody := probeContainerHTTP(vpsPrimary.httpPort, nexosEnv.Domain, http.MethodGet, "/version", ""); vcode != http.StatusOK || !strings.Contains(vbody, `"v1.0.0"`) {
		t.Fatalf("expected /version v1.0.0 after rollback, got %d: %s", vcode, vbody)
	}
	if icode, ibody := probeContainerHTTP(vpsPrimary.httpPort, nexosEnv.Domain, http.MethodGet, "/items", ""); icode != http.StatusOK || !strings.Contains(ibody, "persisted-across-releases-and-handoff") {
		t.Fatalf("expected persistent /items preserved across rollback, got %d: %s", icode, ibody)
	}

	// =========================================================================
	// 3. Real Upstream RawNode Official Documentation Slice + rawnode-mvc on Linux (F5, F6, F10)
	// =========================================================================
	officialDocsRoot := filepath.Join(filepath.Dir(rawnodeSourceRoot), "official-documentation", "official-documentation")
	primaryMD, err := os.ReadFile(filepath.Join(officialDocsRoot, "primary.md"))
	if err != nil {
		t.Fatalf("read upstream RawNode official-documentation/primary.md: %v", err)
	}
	menusMD, err := os.ReadFile(filepath.Join(officialDocsRoot, "menus.md"))
	if err != nil {
		t.Fatalf("read upstream RawNode official-documentation/menus.md: %v", err)
	}

	rawnodeRepoDir := filepath.Join(baseDir, "rawnode-official-docs-repo")
	if _, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", rawnodeRepoDir, hostEnv); err != nil {
		t.Fatalf("MaterializeRepresentativeRepo(rawnode mvc): %v", err)
	}
	_ = os.MkdirAll(filepath.Join(rawnodeRepoDir, "docs"), 0o750)
	_ = os.WriteFile(filepath.Join(rawnodeRepoDir, "docs", "primary.md"), primaryMD, 0o640)
	_ = os.WriteFile(filepath.Join(rawnodeRepoDir, "docs", "menus.md"), menusMD, 0o640)
	_ = os.WriteFile(filepath.Join(rawnodeRepoDir, "public", "docs.css"), []byte(":root { --rn-emerald: #047857; } body { font-family: system-ui, sans-serif; }\n"), 0o640)

	// Enhance server.mjs to serve /docs/1.x/view from real upstream primary.md + menus.md and /public/docs.css
	srvMJSBytes, err := os.ReadFile(filepath.Join(rawnodeRepoDir, "server.mjs"))
	if err != nil {
		t.Fatalf("read rawnode server.mjs: %v", err)
	}
	docsRoutesSnippet := `
app.get('/public/docs.css', (_req, res) => {
  const css = fs.readFileSync(path.join(root, 'public/docs.css'), 'utf8');
  return res.status(200).type('text/css; charset=utf-8').send(css);
});
app.get('/docs/1.x/view', (_req, res) => {
  const pmd = fs.readFileSync(path.join(root, 'docs/primary.md'), 'utf8');
  const mmd = fs.readFileSync(path.join(root, 'docs/menus.md'), 'utf8');
  const escaped = (pmd + '\n' + mmd).replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;');
  return res.status(200).type('text/html; charset=utf-8').send(
    '<!doctype html><html lang="en"><head><meta charset="utf-8"><title>RawNode Official Documentation</title><link rel="stylesheet" href="/public/docs.css"></head>' +
    '<body data-framework="rawnode" data-mvc="' + mvcLoaded + '" data-release="' + meta.release + '"><h1>RawNode Official Documentation (' + meta.release + ')</h1><pre>' + escaped + '</pre></body></html>'
  );
});
`
	patchedSrvMJS := strings.Replace(string(srvMJSBytes), "const nodeHandler = rawnodeHttpMod.createNodeHandler(app);", docsRoutesSnippet+"\nconst nodeHandler = rawnodeHttpMod.createNodeHandler(app);", 1)
	_ = os.WriteFile(filepath.Join(rawnodeRepoDir, "server.mjs"), []byte(patchedSrvMJS), 0o640)
	rawnodeV1SHA := gitCommitAll(rawnodeRepoDir, "Embed real upstream RawNode official-documentation chapters + docs.css")

	rnRepoConn, err := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", "RawNode Official Docs", "firstprinciple/rawnode-official-docs", rawnodeRepoDir, "main", "", "", false)
	if err != nil {
		t.Fatalf("ConnectRepository(rawnode): %v", err)
	}
	rnSvc, err := svc.CreateService(ctx, admin, domain.Service{
		OrgID:           org.OrgID,
		ProjectID:       proj.ProjectID,
		Name:            "rawnode-docs-web",
		Framework:       domain.FrameworkRawNode,
		CompositionMode: "mvc",
		RepoID:          rnRepoConn.RepoID,
		Branch:          "main",
	})
	if err != nil {
		t.Fatalf("CreateService(rawnode): %v", err)
	}
	rnEnv, err := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID:     org.OrgID,
		ServiceID: rnSvc.ServiceID,
		ServerID:  vpsPrimary.server.ServerID,
		Name:      "Production",
		Kind:      "production",
		Domain:    "rawnode-docs.fpl.local",
	})
	if err != nil {
		t.Fatalf("CreateEnvironment(rawnode): %v", err)
	}

	opRNV1, err := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{
		OrgID:     org.OrgID,
		EnvID:     rnEnv.EnvID,
		CommitSHA: rawnodeV1SHA,
	})
	if err != nil {
		t.Fatalf("TriggerDeployment(rawnode v1): %v", err)
	}
	waitRN1, cancelRN1 := context.WithTimeout(ctx, 60*time.Second)
	resRNV1, err := svc.WaitForOperation(waitRN1, org.OrgID, opRNV1.OperationID)
	cancelRN1()
	if err != nil || resRNV1.State != domain.OpSucceeded {
		t.Fatalf("RawNode docs v1 Linux deploy failed: state=%s err=%v msg=%s", resRNV1.State, err, resRNV1.ErrorMessage)
	}
	if rcode, rbody := probeContainerHTTP(vpsPrimary.httpPort, rnEnv.Domain, http.MethodGet, "/docs/1.x/view", ""); rcode != http.StatusOK || !strings.Contains(rbody, `data-mvc="true"`) || !strings.Contains(rbody, "RawNode Official Documentation") {
		t.Fatalf("expected RawNode /docs/1.x/view 200 OK with mvc=true, got %d: %s", rcode, rbody)
	}
	if ccode, cbody := probeContainerHTTP(vpsPrimary.httpPort, rnEnv.Domain, http.MethodGet, "/public/docs.css", ""); ccode != http.StatusOK || !strings.Contains(cbody, "--rn-emerald") {
		t.Fatalf("expected RawNode /public/docs.css 200 OK, got %d: %s", ccode, cbody)
	}

	// Healthy v2 -> Unhealthy v3 rejected -> Rollback to v1 on RawNode Linux!
	rnV2SHA, err := profiles.CommitRepoReleaseVariant(ctx, domain.FrameworkRawNode, rawnodeRepoDir, "v2.0.0", false, 1, 1)
	if err != nil {
		t.Fatalf("CommitRepoReleaseVariant(rawnode v2): %v", err)
	}
	opRNV2, _ := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{OrgID: org.OrgID, EnvID: rnEnv.EnvID, CommitSHA: rnV2SHA})
	waitRN2, cancelRN2 := context.WithTimeout(ctx, 60*time.Second)
	resRNV2, err := svc.WaitForOperation(waitRN2, org.OrgID, opRNV2.OperationID)
	cancelRN2()
	if err != nil || resRNV2.State != domain.OpSucceeded {
		t.Fatalf("RawNode v2 deploy failed: state=%s err=%v", resRNV2.State, err)
	}

	rnV3BadSHA, _ := profiles.CommitRepoReleaseVariant(ctx, domain.FrameworkRawNode, rawnodeRepoDir, "v3.0.0-bad", true, 1, 1)
	opRNV3, _ := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{OrgID: org.OrgID, EnvID: rnEnv.EnvID, CommitSHA: rnV3BadSHA})
	waitRN3, cancelRN3 := context.WithTimeout(ctx, 60*time.Second)
	resRNV3, _ := svc.WaitForOperation(waitRN3, org.OrgID, opRNV3.OperationID)
	cancelRN3()
	if resRNV3.State != domain.OpFailed {
		t.Fatalf("expected unhealthy RawNode v3 to be rejected, got %s", resRNV3.State)
	}
	if rcode, rbody := probeContainerHTTP(vpsPrimary.httpPort, rnEnv.Domain, http.MethodGet, "/docs/1.x/view", ""); rcode != http.StatusOK || !strings.Contains(rbody, "v2.0.0") {
		t.Fatalf("expected RawNode v2.0.0 still live after failed v3, got %d: %s", rcode, rbody)
	}

	opRNRB, _ := svc.TriggerRollback(ctx, admin, org.OrgID, rnEnv.EnvID, resRNV1.ReleaseID)
	waitRNRB, cancelRNRB := context.WithTimeout(ctx, 60*time.Second)
	resRNRB, err := svc.WaitForOperation(waitRNRB, org.OrgID, opRNRB.OperationID)
	cancelRNRB()
	if err != nil || resRNRB.State != domain.OpSucceeded {
		t.Fatalf("RawNode rollback failed: state=%s err=%v", resRNRB.State, err)
	}

	// =========================================================================
	// 4. Verified Backup + Isolated Restore + Management-Plane Outage Survival (F8, F9)
	// =========================================================================
	bkRec, err := svc.CreateVerifiedBackup(ctx, admin, org.OrgID, nexosEnv.EnvID)
	if err != nil || !bkRec.IntegrityVerified || !bkRec.RestoreTested {
		t.Fatalf("CreateVerifiedBackup failed: %+v err=%v", bkRec, err)
	}
	restoreEnv, err := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID:     org.OrgID,
		ServiceID: nexosSvc.ServiceID,
		ServerID:  vpsPrimary.server.ServerID,
		Name:      "DR-Restore-Target",
		Kind:      "staging",
		Domain:    "nexos-dr-restore.fpl.local",
	})
	if err != nil {
		t.Fatalf("CreateEnvironment(DR restore): %v", err)
	}
	opDR, _ := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{OrgID: org.OrgID, EnvID: restoreEnv.EnvID, CommitSHA: nexosV1SHA})
	waitDR, cancelDR := context.WithTimeout(ctx, 90*time.Second)
	resDR, err := svc.WaitForOperation(waitDR, org.OrgID, opDR.OperationID)
	cancelDR()
	if err != nil || resDR.State != domain.OpSucceeded {
		t.Fatalf("DR target initial deploy failed: %v (%s)", err, resDR.ErrorMessage)
	}
	tRestoreStart := time.Now()
	restoreResp, err := svc.RestoreBackupToEnvironment(ctx, admin, org.OrgID, bkRec.BackupID, restoreEnv.EnvID)
	restoreMS := time.Since(tRestoreStart).Milliseconds()
	if err != nil || restoreResp.RestoredFiles == 0 {
		t.Fatalf("RestoreBackupToEnvironment failed: %+v err=%v", restoreResp, err)
	}
	if icode, ibody := probeContainerHTTP(vpsPrimary.httpPort, restoreEnv.Domain, http.MethodGet, "/items", ""); icode != http.StatusOK || !strings.Contains(ibody, "persisted-across-releases-and-handoff") {
		t.Fatalf("expected restored DR target to serve backed-up /items, got %d: %s", icode, ibody)
	}

	// Shut down RawXForge Control Plane completely -> Customer Linux workloads MUST continue serving 200 OK!
	if err := svc.Shutdown(ctx); err != nil {
		t.Fatalf("svc.Shutdown (outage drill): %v", err)
	}
	svcClosed = true

	if code, body := probeContainerHTTP(vpsPrimary.httpPort, nexosEnv.Domain, http.MethodGet, "/", ""); code != http.StatusOK || !strings.Contains(body, "<h1>R1 home</h1>") {
		t.Fatalf("NexosJs failed during control-plane outage: %d %s", code, body)
	}
	if code, body := probeContainerHTTP(vpsPrimary.httpPort, rnEnv.Domain, http.MethodGet, "/docs/1.x/view", ""); code != http.StatusOK || !strings.Contains(body, "RawNode Official Documentation") {
		t.Fatalf("RawNode docs failed during control-plane outage: %d %s", code, body)
	}

	// Restart Control Plane on the same durable DataDir -> state & Vault recover cleanly
	svc2, err := control.New(control.Options{
		AppRoot:            appRoot,
		RawGoRoot:          rawgoRoot,
		DataDir:            dataDir,
		HTTPAddr:           "127.0.0.1:0",
		AllowLocalFixtures: true,
	})
	if err != nil {
		t.Fatalf("control.New(recovery): %v", err)
	}
	if err := svc2.Start(ctx); err != nil {
		t.Fatalf("svc2.Start(recovery): %v", err)
	}
	defer func() { _ = svc2.Shutdown(context.Background()) }()

	// =========================================================================
	// 5. Supported Detach Preview, RBAC, Real Chrome Modal UX, Idempotent CLI Detach & Agentless Handoff (F11, F12)
	// =========================================================================
	baseURL := "http://" + svc2.Addr()

	// Viewer CAN preview detach impact (200 OK)
	{
		prevReq, _ := http.NewRequestWithContext(ctx, http.MethodGet,
			fmt.Sprintf("%s/api/v1/servers/%s/detach-preview?org_id=%s", baseURL, vpsPrimary.server.ServerID, org.OrgID), nil)
		prevReq.Header.Set("Authorization", "Bearer "+viewerTok)
		prevResp, err := http.DefaultClient.Do(prevReq)
		if err != nil || prevResp.StatusCode != http.StatusOK {
			t.Fatalf("expected viewer GET detach-preview 200 OK, got resp=%v err=%v", prevResp, err)
		}
		var prevDoc domain.ServerDetachPreview
		_ = json.NewDecoder(prevResp.Body).Decode(&prevDoc)
		_ = prevResp.Body.Close()
		if len(prevDoc.PreservedWorkloads) != 3 {
			t.Fatalf("expected 3 preserved Linux workloads in detach preview, got %+v", prevDoc.PreservedWorkloads)
		}
	}
	// Viewer CANNOT execute detach (403 Forbidden)
	{
		forbidReq, _ := http.NewRequestWithContext(ctx, http.MethodPost,
			fmt.Sprintf("%s/api/v1/servers/%s/detach", baseURL, vpsPrimary.server.ServerID),
			strings.NewReader(fmt.Sprintf(`{"org_id":%q,"reason":"unauthorized viewer attempt"}`, org.OrgID)))
		forbidReq.Header.Set("Authorization", "Bearer "+viewerTok)
		forbidReq.Header.Set("Content-Type", "application/json")
		forbidResp, err := http.DefaultClient.Do(forbidReq)
		if err != nil || forbidResp.StatusCode != http.StatusForbidden {
			t.Fatalf("expected viewer POST detach 403 Forbidden, got resp=%v err=%v", forbidResp, err)
		}
		_ = forbidResp.Body.Close()
	}
	// CLI `server-detach-preview` parity check
	{
		cliOut, err := exec.CommandContext(ctx, cliBin, "server-detach-preview",
			"--server", baseURL,
			"--token", adminTok,
			"--org-id", org.OrgID,
			"--server-id", vpsPrimary.server.ServerID,
		).CombinedOutput()
		if err != nil {
			t.Fatalf("CLI server-detach-preview failed: %v (%s)", err, string(cliOut))
		}
		var cliPrev domain.ServerDetachPreview
		if err := json.Unmarshal(cliOut, &cliPrev); err != nil || cliPrev.ServerID != vpsPrimary.server.ServerID || len(cliPrev.PreservedWorkloads) != 3 {
			t.Fatalf("unexpected CLI server-detach-preview output: %v (%s)", err, string(cliOut))
		}
	}

	// Real Chrome UI verification of Detach Host modal (1440x900 desktop + 390x844 mobile) and confirmation!
	cdp, closeChrome := startRealChromeCDP(t)
	defer closeChrome()

	shotDir := strings.TrimSpace(os.Getenv("RAWXFORGE_SCREENSHOT_DIR"))
	saveShot := func(name string) {
		if shotDir == "" {
			return
		}
		_ = os.MkdirAll(shotDir, 0o755)
		res := cdp.call(t, "Page.captureScreenshot", map[string]any{"format": "png", "captureBeyondViewport": false})
		var parsed struct {
			Data string `json:"data"`
		}
		if json.Unmarshal(res, &parsed) == nil && parsed.Data != "" {
			if raw, err := base64.StdEncoding.DecodeString(parsed.Data); err == nil {
				_ = os.WriteFile(filepath.Join(shotDir, name), raw, 0o644)
			}
		}
	}

	cdp.setViewport(t, 1440, 900, false)
	cdp.navigateAndWait(t, baseURL+"/login")
	cdp.drainLoadEvents()
	cdp.evalString(t, `(() => {
		document.getElementById('login-email').value = 'pilot-admin@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.querySelector('form[action="/login"]').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	dlgState := cdp.evalString(t, fmt.Sprintf(`(() => {
		const btn = document.querySelector('button[command="show-modal"][commandfor="detach-dlg-%s"]');
		if (!btn) return 'missing-btn';
		btn.click();
		const dlg = document.getElementById('detach-dlg-%s');
		if (!dlg || !dlg.open) return 'not-open';
		const activeTxt = (document.activeElement?.textContent || '').trim();
		const hasRoleAttr = dlg.hasAttribute('role') || dlg.hasAttribute('aria-modal');
		const overflow = document.documentElement.scrollWidth > window.innerWidth;
		return [dlg.open, activeTxt, hasRoleAttr, overflow].join('|');
	})()`, vpsPrimary.server.ServerID, vpsPrimary.server.ServerID))
	if dlgState != "true|Keep Connected|false|false" {
		t.Fatalf("expected declarative <dialog> modal open with safe autofocus='Keep Connected', zero redundant role/aria-modal, and zero overflow; got %q", dlgState)
	}
	saveShot("after-pilot-detach-modal-1440x900.png")

	// Mobile 390x844 layout check while Detach modal is open
	cdp.setViewport(t, 390, 844, true)
	time.Sleep(120 * time.Millisecond)
	if mobOverflow := cdp.evalString(t, "String(document.documentElement.scrollWidth > window.innerWidth)"); mobOverflow != "false" {
		t.Fatalf("horizontal overflow detected on 390x844 mobile viewport in Detach modal")
	}
	saveShot("after-pilot-detach-modal-390x844.png")

	// Submit Detach confirmation in Real Chrome
	cdp.setViewport(t, 1440, 900, false)
	cdp.drainLoadEvents()
	cdp.evalString(t, fmt.Sprintf(`(() => {
		const dlg = document.getElementById('detach-dlg-%s');
		dlg.querySelector('input[name="reason"]').value = 'Pilot readiness verified customer detach';
		dlg.querySelector('form').requestSubmit();
		return '';
	})()`, vpsPrimary.server.ServerID))
	cdp.waitForLoad(t)

	postDetachDOM := cdp.evalString(t, fmt.Sprintf(`(() => {
		const row = document.getElementById('server-%s');
		if (!row) return 'missing-row';
		return row.innerText.includes('detached · customer-managed') + '|' + row.innerText.includes('Offboarding Bundle');
	})()`, vpsPrimary.server.ServerID))
	if postDetachDOM != "true|true" {
		t.Fatalf("expected server row to show 'detached · customer-managed' and 'Offboarding Bundle', got %q", postDetachDOM)
	}
	saveShot("after-pilot-detached-servers-1440x900.png")
	cdp.assertZeroBrowserErrors(t)

	// Verify Post-Detach Guarantees on vpsPrimary:
	// (a) Customer NexosJs + RawNode workloads & persistent data STILL serve 200 OK!
	if code, body := probeContainerHTTP(vpsPrimary.httpPort, nexosEnv.Domain, http.MethodGet, "/items", ""); code != http.StatusOK || !strings.Contains(body, "persisted-across-releases-and-handoff") {
		t.Fatalf("expected NexosJs workload & persistent data untouched after host detach, got %d: %s", code, body)
	}
	if code, body := probeContainerHTTP(vpsPrimary.httpPort, rnEnv.Domain, http.MethodGet, "/docs/1.x/view", ""); code != http.StatusOK || !strings.Contains(body, "RawNode Official Documentation") {
		t.Fatalf("expected RawNode workload untouched after host detach, got %d: %s", code, body)
	}
	// (b) Customer-owned OS & SSH files outside Forge's scope remain byte-for-byte identical!
	gotSentinel, _ := exec.Command("docker", "exec", vpsPrimary.containerName, "cat", customerSentinelPath).Output()
	gotAuthKeys, _ := exec.Command("docker", "exec", vpsPrimary.containerName, "cat", customerAuthKeysPath).Output()
	if string(gotSentinel) != customerSentinelBody || string(gotAuthKeys) != customerAuthKeysBody {
		t.Fatalf("customer-owned files outside Forge scope were altered! sentinel=%q authKeys=%q", string(gotSentinel), string(gotAuthKeys))
	}
	// (c) Direct HostAgent RPC with rotated token is now REJECTED on vpsPrimary, and detached_at.json exists!
	{
		detCli, _ := agent.DialAgentRPC(fmt.Sprintf("127.0.0.1:%d", vpsPrimary.rpcPort), rotCred.RawToken, vpsPrimary.hostID, vpsPrimary.certPEM, vpsPrimary.server.TLSFingerprintSHA)
		_, detErr := detCli.Invoke(ctx, agent.AgentServiceName, "InspectHost", agent.InspectHostReq{}, rpc.CallOptions{Version: agent.AgentContractV2})
		_ = detCli.Close()
		if detErr == nil {
			t.Fatalf("expected detached HostAgent to reject previous RawXForge bearer token")
		}
		detMeta, err := exec.Command("docker", "exec", vpsPrimary.containerName, "cat", "/var/lib/rawxforge/detached_at.json").Output()
		if err != nil || !strings.Contains(string(detMeta), vpsPrimary.hostID) {
			t.Fatalf("expected /var/lib/rawxforge/detached_at.json inside detached container, got err=%v body=%s", err, string(detMeta))
		}
	}
	// (d) Repeat detach via CLI `rawxforge server-detach` is 100% idempotent (`already_detached: true`)!
	{
		cliDetOut, err := exec.CommandContext(ctx, cliBin, "server-detach",
			"--server", baseURL,
			"--token", adminTok,
			"--org-id", org.OrgID,
			"--server-id", vpsPrimary.server.ServerID,
			"--reason", "idempotent repeat CLI check",
		).CombinedOutput()
		if err != nil {
			t.Fatalf("idempotent CLI server-detach failed: %v (%s)", err, string(cliDetOut))
		}
		var detRes domain.ServerDetachResult
		if err := json.Unmarshal(cliDetOut, &detRes); err != nil || !detRes.AlreadyDetached || detRes.Server.State != domain.ServerDetached {
			t.Fatalf("expected AlreadyDetached=true from repeat CLI detach, got %v (%s)", err, string(cliDetOut))
		}
	}
	// (e) New control-plane deployments targeting the detached server fail fast with 409 Conflict (ErrServerDetached)!
	{
		_, derr := svc2.TriggerDeployment(ctx, admin, control.TriggerDeployInput{
			OrgID:     org.OrgID,
			EnvID:     nexosEnv.EnvID,
			CommitSHA: nexosV2SHA,
		})
		if !errors.Is(derr, control.ErrServerDetached) {
			t.Fatalf("expected ErrServerDetached when deploying to detached host, got %v", derr)
		}
		depReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/api/v1/deployments",
			strings.NewReader(fmt.Sprintf(`{"org_id":%q,"env_id":%q,"commit_sha":%q}`, org.OrgID, nexosEnv.EnvID, nexosV2SHA)))
		depReq.Header.Set("Authorization", "Bearer "+adminTok)
		depReq.Header.Set("Content-Type", "application/json")
		depResp, err := http.DefaultClient.Do(depReq)
		if err != nil || depResp.StatusCode != http.StatusConflict {
			t.Fatalf("expected HTTP 409 Conflict when POSTing deployment to detached host, got resp=%v err=%v", depResp, err)
		}
		_ = depResp.Body.Close()
	}

	// =========================================================================
	// 6. Export Portable Offboarding Bundle AFTER Detach & Boot on Clean Agentless Linux Container! (F11)
	// =========================================================================
	expReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("%s/api/v1/export?org_id=%s", baseURL, org.OrgID), nil)
	expReq.Header.Set("Authorization", "Bearer "+viewerTok)
	expResp, err := http.DefaultClient.Do(expReq)
	if err != nil || expResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/v1/export after detach failed: resp=%v err=%v", expResp, err)
	}
	bundleBytes, err := io.ReadAll(expResp.Body)
	_ = expResp.Body.Close()
	if err != nil || len(bundleBytes) == 0 {
		t.Fatalf("read exported bundle failed: len=%d err=%v", len(bundleBytes), err)
	}
	if bytes.Contains(bundleBytes, []byte(nexosSecretVal)) {
		t.Fatalf("SECURITY VIOLATION: plaintext Vault secret leaked into exported offboarding archive!")
	}
	bundlePath := filepath.Join(baseDir, "customer-handoff.tar.gz")
	if err := os.WriteFile(bundlePath, bundleBytes, 0o600); err != nil {
		t.Fatalf("write bundlePath: %v", err)
	}

	// Boot a brand-new, clean, AGENTLESS Linux container (`vps-handoff`) with zero RawXForge binaries!
	handoffContainer := fmt.Sprintf("rf-pilot-handoff-%d", time.Now().UnixNano()%100000)
	handoffHostPort := reserveFreeLocalTCPPort(t)
	if out, err := exec.Command("docker", "run", "-d", "--name", handoffContainer,
		"--tmpfs", "/tmp:rw,exec,size=256m",
		"--tmpfs", "/opt:rw,exec,size=256m",
		"-p", fmt.Sprintf("127.0.0.1:%d:18080", handoffHostPort),
		"rf-sshd-vps:local", "sleep", "3600").CombinedOutput(); err != nil {
		t.Fatalf("docker run %s: %v (%s)", handoffContainer, err, string(out))
	}
	t.Cleanup(func() {
		_ = exec.Command("docker", "rm", "-f", handoffContainer).Run()
	})
	copyFileIntoContainer(handoffContainer, bundlePath, "/tmp/customer-handoff.tar.gz", "600")

	nexosBundleRel := fmt.Sprintf("environments/%s-%s", nexosEnv.Slug, nexosEnv.EnvID)
	bootStandaloneCmd := fmt.Sprintf(
		"if command -v rawxforge-agent >/dev/null 2>&1; then exit 99; fi && "+
			"mkdir -p /opt/customer-standalone && tar -xzf /tmp/customer-handoff.tar.gz -C /opt/customer-standalone && "+
			"cp /opt/customer-standalone/%s/config.env.template /opt/customer-standalone/%s/config.env && "+
			"printf 'APP_SECRET=CustomerStandaloneSecret_1\\n' >> /opt/customer-standalone/%s/config.env && "+
			"HOST=0.0.0.0 PORT=18080 nohup sh /opt/customer-standalone/%s/bin/run-standalone.sh >/tmp/standalone.log 2>&1 </dev/null &",
		nexosBundleRel, nexosBundleRel, nexosBundleRel, nexosBundleRel,
	)
	if out, err := exec.Command("docker", "exec", handoffContainer, "sh", "-c", bootStandaloneCmd).CombinedOutput(); err != nil {
		t.Fatalf("boot standalone handoff bundle on clean Linux container: %v (%s)", err, string(out))
	}

	// Poll http://127.0.0.1:<handoffHostPort>/, /healthz, and /items on the independent agentless Linux container!
	handoffReady := false
	handoffDeadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(handoffDeadline) {
		resp, herr := httpCli.Get(fmt.Sprintf("http://127.0.0.1:%d/healthz", handoffHostPort))
		if herr == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				handoffReady = true
				break
			}
		}
		time.Sleep(150 * time.Millisecond)
	}
	if !handoffReady {
		logOut, _ := exec.Command("docker", "exec", handoffContainer, "cat", "/tmp/standalone.log").CombinedOutput()
		t.Fatalf("standalone exported app did not become healthy on clean agentless Linux container: %s", string(logOut))
	}
	if hcode, hbody := probeContainerHTTP(handoffHostPort, "standalone.customer.local", http.MethodGet, "/", ""); hcode != http.StatusOK || !strings.Contains(hbody, "<h1>R1 home</h1>") {
		t.Fatalf("expected standalone handoff container to serve R1 home 200 OK, got %d: %s", hcode, hbody)
	}
	if icode, ibody := probeContainerHTTP(handoffHostPort, "standalone.customer.local", http.MethodGet, "/items", ""); icode != http.StatusOK || !strings.Contains(ibody, "persisted-across-releases-and-handoff") {
		t.Fatalf("expected standalone handoff container to restore and serve persistent /items, got %d: %s", icode, ibody)
	}

	t.Logf("PILOT_METRICS nexos_v1_deploy_ms=%d nexos_rollback_ms=%d backup_restore_ms=%d exported_bundle_bytes=%d",
		nexosV1DeployMS, nexosRollbackMS, restoreMS, len(bundleBytes))
}
