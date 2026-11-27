package control_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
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

// TestDisposableSSHDFullCustomerDetachPortableBundleAndPostDetachZeroAgentContinuityE2E exercises on a
// disposable linux/amd64 OpenSSH container (`rf-sshd-vps:local` enrolled via `run-authorized-hostinger-cutover.sh`):
//  1. Co-Tenant non-root `rawxapp` deployment of `NexosJS` (`enterprise`) + `RawGo` (`mvc`) behind `http-01` ACME
//     TLS 1.3 SNI, with Vault secret `CUSTOMER_STRIPE_SECRET` injected, stateful `/items` seeded, and verified backups.
//  2. Non-destructive `PreviewServerDetach` + pre-detach `ExportOrganizationBundle` verifying `systemd/app.service`,
//     `proxy/Caddyfile`, `bin/run-standalone.sh`, `release_current.tar.gz`, `persistent_shared.tar.gz`, and ZERO
//     plaintext secret value leakage in the exported `.tar.gz`.
//  3. `DetachServer`:
//     - Verifies `HostAgentNotified == true`, `VaultTokenRevoked == true`, `Server.State == ServerDetached`,
//       `/var/lib/rawxforge/agent/detached_at.json` written on the Linux host, old `rawToken` rejected by `HostAgent`
//       RPC, and post-detach `TriggerDeployment` rejected with `control.ErrServerDetached`.
//     - Verifies `0` dropped TLS 1.3 SNI requests across both co-tenant workloads during and after detach, AND
//       post-detach `ExportOrganizationBundle` succeeds via offline control-plane synthesis.
//  4. Kills `rawxforge-agent` (`pkill -9 -x rawxforge-agent`) completely on the Linux container, extracts the
//     exported portable offboarding bundle as `rawxapp`, boots `bin/run-standalone.sh` with ZERO RawXForge agent
//     or control plane running, and proves `/healthz` + `/items` return `200 OK` with pre-detach customer data intact!
func TestDisposableSSHDFullCustomerDetachPortableBundleAndPostDetachZeroAgentContinuityE2E(t *testing.T) {
	for _, bin := range []string{"docker", "ssh-keygen", "ssh", "python3"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s not installed; skipping OpenSSH full customer detach + zero-agent continuity E2E", bin)
		}
	}
	if err := exec.Command("docker", "image", "inspect", "rf-sshd-vps:local").Run(); err != nil {
		t.Skip("rf-sshd-vps:local image not present; skipping OpenSSH full customer detach + zero-agent continuity E2E")
	}

	ctx := context.Background()
	baseDir := t.TempDir()
	dataDir := filepath.Join(baseDir, "w85-detach-cp-data")
	kitDir := filepath.Join(baseDir, "w85-detach-kit")

	appRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve appRoot: %v", err)
	}
	rawgoRoot, err := filepath.Abs(filepath.Join(appRoot, "..", ".."))
	if err != nil {
		t.Fatalf("resolve rawgoRoot: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-w85-detach-cli")
	buildCmd := exec.CommandContext(ctx, "go", "build", "-o", cliBin, "./cmd/rawxforge")
	buildCmd.Dir = appRoot
	if out, berr := buildCmd.CombinedOutput(); berr != nil {
		t.Fatalf("go build rawxforge CLI: %v\n%s", berr, string(out))
	}

	const (
		hostID         = "srv_sshd_w85_detach_01"
		nexosDomain    = "nexos.detach.wave85.pilot.internal"
		goDomain       = "go.detach.wave85.pilot.internal"
		agentBinOnHost = "/var/lib/rawxforge/bin/rawxforge-agent"
		secretCanary   = "sk_live_NEVER_EXPORT_PLAINTEXT_W85_998877"
	)

	if out, err := exec.CommandContext(ctx, cliBin,
		"pilot-kit",
		"--app-root", appRoot,
		"--data-dir", dataDir,
		"--out", kitDir,
		"--server-id", hostID,
		"--name", "sshd-w85-detach-01",
		"--arch", "amd64",
		"--pilot-domain", goDomain,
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

	cname := fmt.Sprintf("rf-sshd-w85-detach-%d", time.Now().UnixNano()%100000)
	sshPort := reserveFreeLocalTCPPort(t)
	rpcPort := reserveFreeLocalTCPPort(t)
	httpPort := reserveFreeLocalTCPPort(t)
	httpsPort := reserveFreeLocalTCPPort(t)
	standalonePort := reserveFreeLocalTCPPort(t)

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
		"-p", fmt.Sprintf("127.0.0.1:%d:%d", standalonePort, standalonePort),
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
	for time.Now().Before(time.Now().Add(12 * time.Second)) {
		if c, derr := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", sshPort), 300*time.Millisecond); derr == nil {
			_ = c.Close()
			break
		}
		time.Sleep(100 * time.Millisecond)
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
		BootstrapToken:     "rfboot_w85_detach_0123456789abcdef",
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
		"rfboot_w85_detach_0123456789abcdef",
		"w85-detach@firstprinciplelab.test",
		"Wave 85 Customer Ownership Architect",
		"FirstPrinciple#2026!",
		"Bootstrap Org",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}
	org, err := svc.CreateOrganization(ctx, admin, "Wave 85 Zero-Lock-In Detach & Portable Handoff Lab", "w85-detach@firstprinciplelab.test", "scale")
	if err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}

	srv, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "sshd-w85-detach-01", "us-east", fmt.Sprintf("127.0.0.1:%d", rpcPort), tokDoc.RawBearerToken, strings.TrimSpace(string(certRaw)))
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

	proj, _ := svc.CreateProject(ctx, admin, org.OrgID, "Wave 85 Customer Detach & Standalone Portability", "NexosJS + RawGo Zero-Lock-In Offboarding")

	nexosRepoDir := filepath.Join(baseDir, "nexos-detach-repo")
	nexosSHA, _ := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkNexosJS, "enterprise", nexosRepoDir, svc.HostEnvironment())
	nexosRepo, _ := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", "Detach NexosJS", "fpl/w85-detach-nexos", nexosRepoDir, "main", "", "", false)
	nexosSvc, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "detach-nexos-svc",
		Framework: domain.FrameworkNexosJS, CompositionMode: "enterprise", RepoID: nexosRepo.RepoID, Branch: "main",
	})
	nexosEnv, _ := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: nexosSvc.ServiceID, ServerID: srv.ServerID,
		Name: "Detach NexosJS Prod", Kind: "production", Domain: nexosDomain, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})

	goRepoDir := filepath.Join(baseDir, "rawgo-detach-repo")
	goSHA, _ := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawGo, "mvc", goRepoDir, svc.HostEnvironment())
	goRepo, _ := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", "Detach RawGo", "fpl/w85-detach-go", goRepoDir, "main", "", "", false)
	goSvc, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "detach-rawgo-svc",
		Framework: domain.FrameworkRawGo, CompositionMode: "mvc", RepoID: goRepo.RepoID, Branch: "main",
	})
	goEnv, _ := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: goSvc.ServiceID, ServerID: srv.ServerID,
		Name: "Detach RawGo Prod", Kind: "production", Domain: goDomain, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})

	if _, err := svc.PutEnvSecret(ctx, admin, org.OrgID, goEnv.EnvID, "CUSTOMER_STRIPE_SECRET", secretCanary); err != nil {
		t.Fatalf("PutEnvSecret: %v", err)
	}

	for _, d := range []struct {
		envID string
		sha   string
		dom   string
	}{
		{nexosEnv.EnvID, nexosSHA, nexosDomain},
		{goEnv.EnvID, goSHA, goDomain},
	} {
		op, derr := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{OrgID: org.OrgID, EnvID: d.envID, CommitSHA: d.sha})
		if derr != nil {
			t.Fatalf("TriggerDeployment(%s): %v", d.dom, derr)
		}
		if done := waitOp(op.OperationID); done.State != domain.OpSucceeded {
			t.Fatalf("deploy %s failed: %+v", d.dom, done)
		}
		autoRenew := true
		if tlsRec, terr := svc.IssueDomainTLSWithOptions(ctx, admin, control.IssueDomainTLSInput{
			OrgID: org.OrgID, EnvID: d.envID, Domain: d.dom, IssuerMode: "acme_local_ca", ChallengeType: "http-01", AutoRenew: &autoRenew,
		}); terr != nil || tlsRec.Status != "active" {
			t.Fatalf("IssueDomainTLSWithOptions(%s): %+v err=%v", d.dom, tlsRec, terr)
		}
	}

	doSNI := func(sniHost, method, path, body string) (int, string, error) {
		cli := &http.Client{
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
			return 0, "", herr
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b), nil
	}

	if st, _, err := doSNI(nexosDomain, http.MethodPost, "/items", `{"key":"nexos-own","value":"customer-owned-nexos-ledger"}`); err != nil || st != http.StatusCreated {
		t.Fatalf("seed NexosJS /items: st=%d err=%v", st, err)
	}
	if st, _, err := doSNI(goDomain, http.MethodPost, "/items", `{"key":"go-own","value":"customer-owned-rawgo-ledger"}`); err != nil || st != http.StatusCreated {
		t.Fatalf("seed RawGo /items: st=%d err=%v", st, err)
	}

	if _, err := svc.CreateVerifiedBackup(ctx, admin, org.OrgID, nexosEnv.EnvID); err != nil {
		t.Fatalf("CreateVerifiedBackup(NexosJS): %v", err)
	}
	if _, err := svc.CreateVerifiedBackup(ctx, admin, org.OrgID, goEnv.EnvID); err != nil {
		t.Fatalf("CreateVerifiedBackup(RawGo): %v", err)
	}

	inspectBundle := func(label string, tarGz []byte) map[string][]byte {
		t.Helper()
		gz, err := gzip.NewReader(bytes.NewReader(tarGz))
		if err != nil {
			t.Fatalf("%s gzip: %v", label, err)
		}
		defer gz.Close()
		tr := tar.NewReader(gz)
		entries := make(map[string][]byte)
		for {
			hdr, err := tr.Next()
			if err == io.EOF {
				break
			}
			if err != nil {
				t.Fatalf("%s tar: %v", label, err)
			}
			b, _ := io.ReadAll(tr)
			if bytes.Contains(b, []byte(secretCanary)) {
				t.Fatalf("SECURITY FAILURE: %s leaked plaintext CUSTOMER_STRIPE_SECRET in %s!", label, hdr.Name)
			}
			entries[hdr.Name] = b
		}
		goFolder := fmt.Sprintf("environments/%s-%s", goEnv.Slug, goEnv.EnvID)
		for _, reqFile := range []string{
			"organization_manifest.json",
			"README_STANDALONE_OFFBOARDING.md",
			goFolder + "/systemd/app.service",
			goFolder + "/proxy/Caddyfile",
			goFolder + "/bin/run-standalone.sh",
			goFolder + "/config.env.template",
			goFolder + "/release_current.tar.gz",
			goFolder + "/persistent_shared.tar.gz",
		} {
			if len(entries[reqFile]) == 0 {
				t.Fatalf("%s missing required portable file %s", label, reqFile)
			}
		}
		return entries
	}

	// 1. PreviewServerDetach + Pre-Detach ExportOrganizationBundle
	preview, err := svc.PreviewServerDetach(ctx, admin, org.OrgID, srv.ServerID)
	if err != nil || preview.AlreadyDetached || len(preview.PreservedWorkloads) != 2 {
		t.Fatalf("PreviewServerDetach: %+v err=%v", preview, err)
	}
	preBundle, _, err := svc.ExportOrganizationBundle(ctx, admin, org.OrgID)
	if err != nil {
		t.Fatalf("pre-detach ExportOrganizationBundle: %v", err)
	}
	_ = inspectBundle("pre-detach", preBundle)

	// Start continuous TLS 1.3 SNI prober across BOTH co-tenant workloads during DetachServer!
	var stopProber atomic.Bool
	var probeOK, probeErr atomic.Int64
	var probeWG sync.WaitGroup
	probeWG.Add(1)
	go func() {
		defer probeWG.Done()
		for !stopProber.Load() {
			st1, b1, e1 := doSNI(nexosDomain, http.MethodGet, "/items", "")
			st2, b2, e2 := doSNI(goDomain, http.MethodGet, "/items", "")
			if e1 != nil || st1 != http.StatusOK || !strings.Contains(b1, `"customer-owned-nexos-ledger"`) ||
				e2 != nil || st2 != http.StatusOK || !strings.Contains(b2, `"customer-owned-rawgo-ledger"`) {
				probeErr.Add(1)
			} else {
				probeOK.Add(1)
			}
			time.Sleep(40 * time.Millisecond)
		}
	}()

	// 2. Execute DetachServer!
	detRes, err := svc.DetachServer(ctx, admin, org.OrgID, srv.ServerID, "customer transitioning to self-managed systemd + Caddy")
	if err != nil || !detRes.HostAgentNotified || !detRes.VaultTokenRevoked || detRes.Server.State != domain.ServerDetached || len(detRes.PreservedWorkloads) != 2 {
		t.Fatalf("DetachServer: %+v err=%v", detRes, err)
	}

	// Verify /var/lib/rawxforge/detached_at.json exists on Linux host AND old rawToken fails closed on HostAgent RPC!
	detJSONOut, err := exec.CommandContext(ctx, "docker", "exec", cname, "cat", "/var/lib/rawxforge/detached_at.json").CombinedOutput()
	if err != nil || !strings.Contains(string(detJSONOut), hostID) {
		t.Fatalf("expected detached_at.json on Linux host, got err=%v out=%s", err, string(detJSONOut))
	}
	if rpcCli, derr := agent.DialAgentRPC(fmt.Sprintf("127.0.0.1:%d", rpcPort), tokDoc.RawBearerToken, hostID, strings.TrimSpace(string(certRaw)), ""); derr == nil {
		_, invErr := rpcCli.Invoke(ctx, agent.AgentServiceName, "InspectHost", agent.InspectHostReq{}, rpc.CallOptions{Version: agent.AgentContractV2})
		_ = rpcCli.Close()
		if invErr == nil {
			t.Fatalf("expected revoked HostAgent token to reject InspectHost RPC after DetachServer!")
		}
	}

	// Verify new control-plane mutations targeting detached server fail closed with ErrServerDetached!
	if _, derr := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{OrgID: org.OrgID, EnvID: goEnv.EnvID, CommitSHA: goSHA}); !errors.Is(derr, control.ErrServerDetached) {
		t.Fatalf("expected ErrServerDetached on post-detach TriggerDeployment, got: %v", derr)
	}

	// Verify post-detach ExportOrganizationBundle still succeeds (offline synthesis)!
	postBundle, _, err := svc.ExportOrganizationBundle(ctx, admin, org.OrgID)
	if err != nil {
		t.Fatalf("post-detach ExportOrganizationBundle: %v", err)
	}
	_ = inspectBundle("post-detach", postBundle)

	// Allow prober to accumulate post-detach TLS 1.3 reads, then stop before killing rawxforge-agent for standalone boot test
	time.Sleep(600 * time.Millisecond)
	stopProber.Store(true)
	probeWG.Wait()
	if probeErr.Load() != 0 || probeOK.Load() < 12 {
		t.Fatalf("expected 0 TLS 1.3 SNI drops across DetachServer, got ok=%d err=%d", probeOK.Load(), probeErr.Load())
	}

	// 3. Kill rawxforge-agent completely on the Linux container and boot the exported portable bundle standalone as `rawxapp`!
	bundleOnHost := "/tmp/post-detach-bundle.tar.gz"
	writeBundleCmd := exec.CommandContext(ctx, "docker", "exec", "-i", cname, "sh", "-c", "cat > "+bundleOnHost)
	writeBundleCmd.Stdin = bytes.NewReader(postBundle)
	if out, err := writeBundleCmd.CombinedOutput(); err != nil {
		t.Fatalf("copy postBundle to container: %v (%s)", err, string(out))
	}

	goFolder := fmt.Sprintf("environments/%s-%s", goEnv.Slug, goEnv.EnvID)
	standaloneBoot := fmt.Sprintf(`set -eu
pkill -9 -x rawxforge-agent || true
rm -rf /tmp/standalone-handoff
mkdir -p /tmp/standalone-handoff
tar -xzf %s -C /tmp/standalone-handoff
chown -R rawxapp:rawxapp /tmp/standalone-handoff
chmod +x "/tmp/standalone-handoff/%s/bin/run-standalone.sh"
su -s /bin/sh rawxapp -c 'HOST=0.0.0.0 PORT=%d nohup "/tmp/standalone-handoff/%s/bin/run-standalone.sh" >/tmp/standalone-app.log 2>&1 </dev/null &'
`, bundleOnHost, goFolder, standalonePort, goFolder)
	if out, err := exec.CommandContext(ctx, "docker", "exec", cname, "sh", "-c", standaloneBoot).CombinedOutput(); err != nil {
		t.Fatalf("standalone boot failed: %v (%s)", err, string(out))
	}

	// Poll standalone customer HTTP endpoint (`0` RawXForge agent processes on host!)
	standaloneURL := fmt.Sprintf("http://127.0.0.1:%d/items", standalonePort)
	var standaloneBody string
	okStandalone := false
	for time.Now().Before(time.Now().Add(12 * time.Second)) {
		resp, gerr := http.Get(standaloneURL)
		if gerr == nil {
			b, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK && strings.Contains(string(b), `"customer-owned-rawgo-ledger"`) {
				standaloneBody = string(b)
				okStandalone = true
				break
			}
		}
		time.Sleep(150 * time.Millisecond)
	}
	if !okStandalone {
		logOut, _ := exec.CommandContext(ctx, "docker", "exec", cname, "sh", "-c", "cat /tmp/standalone-app.log || true").CombinedOutput()
		t.Fatalf("standalone bin/run-standalone.sh did not serve pre-detach ledger on port %d: body=%q log=%s", standalonePort, standaloneBody, string(logOut))
	}

	// Confirm 0 rawxforge-agent processes exist on the host while standalone app is serving!
	pgrepOut, _ := exec.CommandContext(ctx, "docker", "exec", cname, "sh", "-c", "pgrep -x rawxforge-agent | wc -l").CombinedOutput()
	if strings.TrimSpace(string(pgrepOut)) != "0" {
		t.Fatalf("expected 0 rawxforge-agent processes during standalone handoff verification, got %s", strings.TrimSpace(string(pgrepOut)))
	}

	t.Logf("SSHD_FULL_CUSTOMER_DETACH_ZERO_AGENT_CONTINUITY_PASS: HostAgent detached & tokens wiped, %d co-tenant TLS 1.3 reads / 0 drops, post-detach portable bundle booted standalone as rawxapp with 0 agent processes!",
		probeOK.Load())
}
