package control_test

import (
	"bytes"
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

func TestDisposableSSHDDualWorkloadBackupCleanHostRestoreAndZeroDowntimeDetach(t *testing.T) {
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("docker not installed; skipping disposable OpenSSH backup + clean-host restore + detach E2E")
	}
	if _, err := exec.LookPath("ssh-keygen"); err != nil {
		t.Skip("ssh-keygen not installed; skipping disposable OpenSSH backup + clean-host restore + detach E2E")
	}
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("ssh client not installed; skipping disposable OpenSSH backup + clean-host restore + detach E2E")
	}
	if err := exec.Command("docker", "image", "inspect", "rf-sshd-vps:local").Run(); err != nil {
		t.Skip("rf-sshd-vps:local image not present; skipping disposable OpenSSH backup + clean-host restore + detach E2E")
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

	cliBin := filepath.Join(baseDir, "rawxforge-dr-sshd-cli")
	buildCmd := exec.CommandContext(ctx, "go", "build", "-o", cliBin, "./cmd/rawxforge")
	buildCmd.Dir = appRoot
	if out, berr := buildCmd.CombinedOutput(); berr != nil {
		t.Fatalf("go build rawxforge CLI: %v\n%s", berr, string(out))
	}

	sshDir := filepath.Join(baseDir, "ephemeral-ssh")
	_ = os.MkdirAll(sshDir, 0o700)
	keyPath := filepath.Join(sshDir, "id_ed25519")
	if out, err := exec.Command("ssh-keygen", "-t", "ed25519", "-N", "", "-f", keyPath, "-q").CombinedOutput(); err != nil {
		t.Fatalf("ssh-keygen: %v (%s)", err, string(out))
	}
	pubKeyBytes, _ := os.ReadFile(keyPath + ".pub")

	type disposableSSHDHost struct {
		cname      string
		rpcPort    int
		httpPort   int
		httpsPort  int
		rawToken   string
		pinnedCert string
	}

	provisionSSHDHost := func(label, serverID, serverName string) disposableSSHDHost {
		t.Helper()
		kitDir := filepath.Join(baseDir, "kit-"+label)
		if out, err := exec.CommandContext(ctx, cliBin,
			"pilot-kit",
			"--app-root", appRoot,
			"--data-dir", dataDir,
			"--out", kitDir,
			"--server-id", serverID,
			"--name", serverName,
			"--arch", "amd64",
			"--pilot-domain", label+".pilot.firstprinciplelab.internal",
			"--rpc-port", "9443",
			"--http-port", "80",
			"--https-port", "443",
		).CombinedOutput(); err != nil {
			t.Fatalf("pilot-kit(%s) failed: %v\n%s", label, err, string(out))
		}
		pfOut, err := exec.CommandContext(ctx, cliBin, "pilot-preflight", "--kit", kitDir).CombinedOutput()
		if err != nil || !strings.Contains(string(pfOut), `"ok": true`) {
			t.Fatalf("pilot-preflight(%s) failed: err=%v out=%s", label, err, string(pfOut))
		}

		cname := fmt.Sprintf("rf-sshd-%s-%d", label, time.Now().UnixNano()%100000)
		sshPort := reserveFreeLocalTCPPort(t)
		rpcPort := reserveFreeLocalTCPPort(t)
		httpPort := reserveFreeLocalTCPPort(t)
		httpsPort := reserveFreeLocalTCPPort(t)

		runArgs := []string{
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
		}
		if out, err := exec.Command("docker", runArgs...).CombinedOutput(); err != nil {
			t.Fatalf("docker run %s: %v (%s)", cname, err, string(out))
		}
		t.Cleanup(func() {
			_ = exec.Command("docker", "rm", "-f", cname).Run()
		})

		installKeyScript := fmt.Sprintf(
			"mkdir -p /root/.ssh && chmod 700 /root/.ssh && printf '%%s\\n' %q >/root/.ssh/authorized_keys && chmod 600 /root/.ssh/authorized_keys",
			strings.TrimSpace(string(pubKeyBytes)),
		)
		if out, err := exec.CommandContext(ctx, "docker", "exec", cname, "sh", "-c", installKeyScript).CombinedOutput(); err != nil {
			t.Fatalf("install authorized_keys(%s): %v (%s)", label, err, string(out))
		}
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			if c, derr := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", sshPort), 300*time.Millisecond); derr == nil {
				_ = c.Close()
				break
			}
			time.Sleep(100 * time.Millisecond)
		}

		knownHostsPath := filepath.Join(sshDir, "known_hosts_"+label)
		cutoverCmd := exec.CommandContext(ctx, "bash", filepath.Join(kitDir, "run-authorized-hostinger-cutover.sh"))
		cutoverCmd.Env = append(os.Environ(),
			"HOSTINGER_VPS_SSH=root@127.0.0.1",
			fmt.Sprintf("HOSTINGER_SSH_PORT=%d", sshPort),
			"HOSTINGER_SSH_KEY="+keyPath,
			"HOSTINGER_KNOWN_HOSTS="+knownHostsPath,
			"RAWXFORGE_AGENT_DST=/var/lib/rawxforge/bin/rawxforge-agent",
		)
		if out, err := cutoverCmd.CombinedOutput(); err != nil {
			t.Fatalf("run-authorized-hostinger-cutover.sh(%s) failed: %v\n%s", label, err, string(out))
		}

		pinnedCertBytes, err := os.ReadFile(filepath.Join(kitDir, "pinned-agent-cert.pem"))
		if err != nil {
			t.Fatalf("read pinned-agent-cert.pem(%s): %v", label, err)
		}
		secretRaw, err := os.ReadFile(filepath.Join(kitDir, "operator-enrollment-secret.json"))
		if err != nil {
			t.Fatalf("read operator-enrollment-secret.json(%s): %v", label, err)
		}
		var opSecret struct {
			RawBearerToken string `json:"raw_bearer_token"`
		}
		_ = json.Unmarshal(secretRaw, &opSecret)

		return disposableSSHDHost{
			cname:      cname,
			rpcPort:    rpcPort,
			httpPort:   httpPort,
			httpsPort:  httpsPort,
			rawToken:   opSecret.RawBearerToken,
			pinnedCert: string(pinnedCertBytes),
		}
	}

	// 1. Provision TWO independent disposable Linux OpenSSH hosts: Host A (Primary) and Host B (Clean DR Target).
	hostA := provisionSSHDHost("hosta", "srv_sshd_dr_host_a", "sshd-primary-host-a")
	hostB := provisionSSHDHost("hostb", "srv_sshd_dr_host_b", "sshd-clean-dr-host-b")

	svc, err := control.New(control.Options{
		AppRoot:            appRoot,
		RawGoRoot:          rawgoRoot,
		DataDir:            dataDir,
		HTTPAddr:           "127.0.0.1:0",
		BootstrapToken:     "rfboot_dr_detach_sshd_0123456789abcdef",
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
		"rfboot_dr_detach_sshd_0123456789abcdef",
		"dr-detach@firstprinciplelab.test",
		"DR & Detach Operator",
		"FirstPrinciple#2026!",
		"Bootstrap Org",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}
	org, err := svc.CreateOrganization(ctx, admin, "First Principle Lab Cross-Host DR & Detach", "dr-detach@firstprinciplelab.test", "scale")
	if err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}

	srvA, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "sshd-primary-host-a", "us-east", fmt.Sprintf("127.0.0.1:%d", hostA.rpcPort), hostA.rawToken, hostA.pinnedCert)
	if err != nil || srvA.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer(Host A): srv=%+v err=%v", srvA, err)
	}
	srvB, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "sshd-clean-dr-host-b", "eu-central", fmt.Sprintf("127.0.0.1:%d", hostB.rpcPort), hostB.rawToken, hostB.pinnedCert)
	if err != nil || srvB.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer(Host B): srv=%+v err=%v", srvB, err)
	}

	hostEnv := svc.HostEnvironment()
	nexosRepoDir := filepath.Join(baseDir, "nexos-dr-repo")
	nexosSHA, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkNexosJS, "enterprise", nexosRepoDir, hostEnv)
	if err != nil {
		t.Fatalf("MaterializeRepresentativeRepo(nexosjs): %v", err)
	}
	rnRepoDir := filepath.Join(baseDir, "rawnode-dr-repo")
	rnSHA, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", rnRepoDir, hostEnv)
	if err != nil {
		t.Fatalf("MaterializeRepresentativeRepo(rawnode): %v", err)
	}

	proj, _ := svc.CreateProject(ctx, admin, org.OrgID, "Cross-Host Backup Restore & Detach", "Dual NexosJs + RawNode over OpenSSH")
	nexosRepoRec, _ := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", "NexosJs DR", "fpl/nexos-dr", nexosRepoDir, "main", "", "", false)
	rnRepoRec, _ := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", "RawNode DR", "fpl/rawnode-dr", rnRepoDir, "main", "", "", false)

	nexosSvc, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "nexos-dr-web",
		Framework: domain.FrameworkNexosJS, CompositionMode: "enterprise", RepoID: nexosRepoRec.RepoID, Branch: "main",
	})
	rnSvc, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "rawnode-dr-web",
		Framework: domain.FrameworkRawNode, CompositionMode: "mvc", RepoID: rnRepoRec.RepoID, Branch: "main",
	})

	const (
		nexosDomainA = "nexos-a.dr.pilot.internal"
		rnDomainA    = "rawnode-a.dr.pilot.internal"
		nexosDomainB = "nexos-b.dr.pilot.internal"
		rnDomainB    = "rawnode-b.dr.pilot.internal"
	)

	nexosEnvA, _ := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: nexosSvc.ServiceID, ServerID: srvA.ServerID,
		Name: "Nexos Primary Host A", Kind: "staging", Domain: nexosDomainA, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})
	rnEnvA, _ := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: rnSvc.ServiceID, ServerID: srvA.ServerID,
		Name: "RawNode Primary Host A", Kind: "staging", Domain: rnDomainA, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})
	nexosEnvB, _ := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: nexosSvc.ServiceID, ServerID: srvB.ServerID,
		Name: "Nexos Clean DR Host B", Kind: "staging", Domain: nexosDomainB, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})
	rnEnvB, _ := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: rnSvc.ServiceID, ServerID: srvB.ServerID,
		Name: "RawNode Clean DR Host B", Kind: "staging", Domain: rnDomainB, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})

	waitOp := func(opID string) {
		t.Helper()
		wctx, cancel := context.WithTimeout(ctx, 180*time.Second)
		defer cancel()
		done, werr := svc.WaitForOperation(wctx, org.OrgID, opID)
		if werr != nil || done.State != domain.OpSucceeded {
			t.Fatalf("WaitForOperation(%s): op=%+v err=%v", opID, done, werr)
		}
	}

	// 2. Deploy BOTH workloads on Host A and clean baseline environments on Host B, plus ACME TLS 1.3 SNI on all 4 domains.
	for _, d := range []struct {
		envID string
		sha   string
		dom   string
	}{
		{nexosEnvA.EnvID, nexosSHA, nexosDomainA},
		{rnEnvA.EnvID, rnSHA, rnDomainA},
		{nexosEnvB.EnvID, nexosSHA, nexosDomainB},
		{rnEnvB.EnvID, rnSHA, rnDomainB},
	} {
		op, derr := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{
			OrgID:     org.OrgID,
			EnvID:     d.envID,
			CommitSHA: d.sha,
		})
		if derr != nil {
			t.Fatalf("TriggerDeployment(%s): %v", d.dom, derr)
		}
		waitOp(op.OperationID)

		autoRenew := true
		tlsRec, terr := svc.IssueDomainTLSWithOptions(ctx, admin, control.IssueDomainTLSInput{
			OrgID: org.OrgID, EnvID: d.envID, Domain: d.dom, IssuerMode: "acme_local_ca", ChallengeType: "dns-01", AutoRenew: &autoRenew,
		})
		if terr != nil || tlsRec.Status != "active" {
			t.Fatalf("IssueDomainTLSWithOptions(%s): %+v err=%v", d.dom, tlsRec, terr)
		}
	}

	httpCli := &http.Client{Timeout: 8 * time.Second}
	postItemHTTP := func(httpPort int, hostHdr, key, val string) {
		t.Helper()
		payload := fmt.Sprintf(`{"key":%q,"value":%q}`, key, val)
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, fmt.Sprintf("http://127.0.0.1:%d/items", httpPort), bytes.NewBufferString(payload))
		req.Host = hostHdr
		req.Header.Set("Content-Type", "application/json")
		resp, herr := httpCli.Do(req)
		if herr != nil {
			t.Fatalf("POST /items %s: %v", hostHdr, herr)
		}
		raw, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("POST /items %s status=%d body=%s", hostHdr, resp.StatusCode, string(raw))
		}
	}

	getHTTPS := func(httpsPort int, sniDomain, path string) string {
		t.Helper()
		httpsCli := &http.Client{
			Timeout: 8 * time.Second,
			Transport: &http.Transport{
				DisableKeepAlives: true,
				TLSClientConfig: &tls.Config{
					MinVersion:         tls.VersionTLS13,
					ServerName:         sniDomain,
					InsecureSkipVerify: true,
				},
			},
		}
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("https://127.0.0.1:%d%s", httpsPort, path), nil)
		req.Host = sniDomain
		resp, herr := httpsCli.Do(req)
		if herr != nil {
			t.Fatalf("HTTPS GET %s%s: %v", sniDomain, path, herr)
		}
		raw, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("HTTPS GET %s%s status=%d body=%s", sniDomain, path, resp.StatusCode, string(raw))
		}
		return string(raw)
	}

	// 3. Write durable customer data on Host A for BOTH NexosJs and RawNode, and verify Host B is initially clean!
	const (
		nexosMarker = "Nexos Durable Ledger Entry Restored From Host A To Clean Host B"
		rnMarker    = "RawNode Durable Docs Note Restored From Host A To Clean Host B"
	)
	postItemHTTP(hostA.httpPort, nexosDomainA, "nexos-dr-key", nexosMarker)
	postItemHTTP(hostA.httpPort, rnDomainA, "rawnode-dr-key", rnMarker)

	if body := getHTTPS(hostA.httpsPort, nexosDomainA, "/items"); !strings.Contains(body, nexosMarker) {
		t.Fatalf("expected Host A NexosJs /items to contain marker, got %s", body)
	}
	if body := getHTTPS(hostA.httpsPort, rnDomainA, "/items"); !strings.Contains(body, rnMarker) {
		t.Fatalf("expected Host A RawNode /items to contain marker, got %s", body)
	}
	if body := getHTTPS(hostB.httpsPort, nexosDomainB, "/items"); strings.Contains(body, nexosMarker) {
		t.Fatalf("expected clean Host B NexosJs not to contain Host A marker before restore, got %s", body)
	}
	if body := getHTTPS(hostB.httpsPort, rnDomainB, "/items"); strings.Contains(body, rnMarker) {
		t.Fatalf("expected clean Host B RawNode not to contain Host A marker before restore, got %s", body)
	}

	// 4. Create SHA-256-verified backups on Host A and restore them onto Clean Host B!
	bkNexos, err := svc.CreateVerifiedBackup(ctx, admin, org.OrgID, nexosEnvA.EnvID)
	if err != nil || !bkNexos.IntegrityVerified || !bkNexos.RestoreTested {
		t.Fatalf("CreateVerifiedBackup(nexos Host A): %+v err=%v", bkNexos, err)
	}
	bkRN, err := svc.CreateVerifiedBackup(ctx, admin, org.OrgID, rnEnvA.EnvID)
	if err != nil || !bkRN.IntegrityVerified || !bkRN.RestoreTested {
		t.Fatalf("CreateVerifiedBackup(rawnode Host A): %+v err=%v", bkRN, err)
	}

	restNexosB, err := svc.RestoreBackupToEnvironment(ctx, admin, org.OrgID, bkNexos.BackupID, nexosEnvB.EnvID)
	if err != nil || !restNexosB.HealthyAfter || restNexosB.RestoredFiles == 0 {
		t.Fatalf("RestoreBackupToEnvironment(Nexos -> Host B): %+v err=%v", restNexosB, err)
	}
	restRNB, err := svc.RestoreBackupToEnvironment(ctx, admin, org.OrgID, bkRN.BackupID, rnEnvB.EnvID)
	if err != nil || !restRNB.HealthyAfter || restRNB.RestoredFiles == 0 {
		t.Fatalf("RestoreBackupToEnvironment(RawNode -> Host B): %+v err=%v", restRNB, err)
	}

	// Verify Clean Host B immediately serves the restored persistent records over TLS 1.3 SNI!
	if body := getHTTPS(hostB.httpsPort, nexosDomainB, "/items"); !strings.Contains(body, nexosMarker) {
		t.Fatalf("expected Clean Host B NexosJs /items to serve restored Host A record, got %s", body)
	}
	if body := getHTTPS(hostB.httpsPort, rnDomainB, "/items"); !strings.Contains(body, rnMarker) {
		t.Fatalf("expected Clean Host B RawNode /items to serve restored Host A record, got %s", body)
	}

	// 5. Preview & Execute Supported Zero-Downtime Detach on Host A, verify tokens.json wiped & management blocked,
	// while BOTH detached Host A and restored Host B keep serving customer HTTPS traffic under non-root rawxapp!
	preview, err := svc.PreviewServerDetach(ctx, admin, org.OrgID, srvA.ServerID)
	if err != nil || len(preview.PreservedWorkloads) != 2 {
		t.Fatalf("PreviewServerDetach(Host A): %+v err=%v", preview, err)
	}

	detRes, err := svc.DetachServer(ctx, admin, org.OrgID, srvA.ServerID, "planned customer offboarding handoff on Host A")
	if err != nil || detRes.Server.State != domain.ServerDetached || !detRes.HostAgentNotified || !detRes.VaultTokenRevoked {
		t.Fatalf("DetachServer(Host A): %+v err=%v", detRes, err)
	}

	tokBytesA, err := exec.CommandContext(ctx, "docker", "exec", hostA.cname, "cat", "/var/lib/rawxforge/tokens.json").CombinedOutput()
	if err != nil {
		t.Fatalf("read Host A tokens.json after detach: %v (%s)", err, string(tokBytesA))
	}
	if strings.TrimSpace(string(tokBytesA)) != "[]" {
		t.Fatalf("expected Host A /var/lib/rawxforge/tokens.json wiped to [], got %s", string(tokBytesA))
	}

	// Future control-plane deployments to detached Host A must fail closed with ErrServerDetached!
	if _, derr := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{
		OrgID:     org.OrgID,
		EnvID:     nexosEnvA.EnvID,
		CommitSHA: nexosSHA,
	}); !errors.Is(derr, control.ErrServerDetached) {
		t.Fatalf("expected ErrServerDetached on post-detach deploy to Host A, got %v", derr)
	}

	// Both detached Host A AND restored Clean Host B continue serving TLS 1.3 SNI with persistent records intact!
	if body := getHTTPS(hostA.httpsPort, nexosDomainA, "/items"); !strings.Contains(body, nexosMarker) {
		t.Fatalf("detached Host A NexosJs lost persistent state: %s", body)
	}
	if body := getHTTPS(hostA.httpsPort, rnDomainA, "/items"); !strings.Contains(body, rnMarker) {
		t.Fatalf("detached Host A RawNode lost persistent state: %s", body)
	}
	if body := getHTTPS(hostB.httpsPort, nexosDomainB, "/items"); !strings.Contains(body, nexosMarker) {
		t.Fatalf("restored Host B NexosJs lost persistent state: %s", body)
	}
	if body := getHTTPS(hostB.httpsPort, rnDomainB, "/items"); !strings.Contains(body, rnMarker) {
		t.Fatalf("restored Host B RawNode lost persistent state: %s", body)
	}

	// Verify non-root rawxapp execution on BOTH Host A and Host B!
	for _, h := range []disposableSSHDHost{hostA, hostB} {
		psOut, perr := exec.CommandContext(ctx, "docker", "exec", h.cname, "ps", "-eo", "uid,user,comm,args").CombinedOutput()
		if perr != nil {
			t.Fatalf("docker exec ps on %s: %v (%s)", h.cname, perr, string(psOut))
		}
		nonRootProcs := 0
		for _, ln := range strings.Split(string(psOut), "\n") {
			fields := strings.Fields(ln)
			if len(fields) >= 4 && fields[2] != "runuser" && (fields[3] == "/usr/local/bin/node" || fields[3] == "node") {
				if fields[0] == "0" || fields[1] != "rawxapp" {
					t.Fatalf("expected non-root rawxapp node process on %s, got: %s", h.cname, ln)
				}
				nonRootProcs++
			}
		}
		if nonRootProcs < 2 {
			t.Fatalf("expected >=2 non-root rawxapp node processes on %s, got %d:\n%s", h.cname, nonRootProcs, string(psOut))
		}
	}

	t.Logf("SSHD_CROSS_HOST_DR_AND_DETACH_PASS: bk_nexos=%s(%dB) bk_rawnode=%s(%dB) host_a=%s(detached) host_b=%s(restored)",
		bkNexos.BackupID, bkNexos.SizeBytes, bkRN.BackupID, bkRN.SizeBytes, srvA.ServerID, srvB.ServerID)
}
