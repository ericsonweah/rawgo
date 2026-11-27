package control_test

import (
	"context"
	"crypto/tls"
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

func TestDisposableSSHDMultiWorkloadCanaryCrashRecoveryAndTLSRenewal(t *testing.T) {
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("docker not installed; skipping disposable OpenSSH canary + crash-recovery E2E")
	}
	if _, err := exec.LookPath("ssh-keygen"); err != nil {
		t.Skip("ssh-keygen not installed; skipping disposable OpenSSH canary + crash-recovery E2E")
	}
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("ssh client not installed; skipping disposable OpenSSH canary + crash-recovery E2E")
	}
	if err := exec.Command("docker", "image", "inspect", "rf-sshd-vps:local").Run(); err != nil {
		t.Skip("rf-sshd-vps:local image not present; skipping disposable OpenSSH canary + crash-recovery E2E")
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

	cliBin := filepath.Join(baseDir, "rawxforge-canary-sshd-cli")
	buildCmd := exec.CommandContext(ctx, "go", "build", "-o", cliBin, "./cmd/rawxforge")
	buildCmd.Dir = appRoot
	if out, berr := buildCmd.CombinedOutput(); berr != nil {
		t.Fatalf("go build rawxforge CLI: %v\n%s", berr, string(out))
	}

	// 1. Generate pilot-kit & verify with `rawxforge pilot-preflight`, then enroll via real OpenSSH (sshd).
	if out, err := exec.CommandContext(ctx, cliBin,
		"pilot-kit",
		"--app-root", appRoot,
		"--data-dir", dataDir,
		"--out", kitDir,
		"--server-id", "srv_hostinger_canary_01",
		"--name", "hostinger-canary-01",
		"--arch", "amd64",
		"--pilot-domain", "pilot.firstprinciplelab.internal",
		"--rpc-port", "9443",
		"--http-port", "80",
		"--https-port", "443",
	).CombinedOutput(); err != nil {
		t.Fatalf("pilot-kit failed: %v\n%s", err, string(out))
	}

	pfOut, err := exec.CommandContext(ctx, cliBin, "pilot-preflight", "--kit", kitDir).CombinedOutput()
	if err != nil || !strings.Contains(string(pfOut), `"ok": true`) {
		t.Fatalf("pilot-preflight failed: err=%v out=%s", err, string(pfOut))
	}

	sshDir := filepath.Join(baseDir, "ephemeral-ssh")
	_ = os.MkdirAll(sshDir, 0o700)
	keyPath := filepath.Join(sshDir, "id_ed25519")
	if out, err := exec.Command("ssh-keygen", "-t", "ed25519", "-N", "", "-f", keyPath, "-q").CombinedOutput(); err != nil {
		t.Fatalf("ssh-keygen: %v (%s)", err, string(out))
	}
	pubKeyBytes, _ := os.ReadFile(keyPath + ".pub")
	knownHostsPath := filepath.Join(sshDir, "known_hosts")

	cname := fmt.Sprintf("rf-sshd-canary-%d", time.Now().UnixNano()%100000)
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
		t.Fatalf("install authorized_keys: %v (%s)", err, string(out))
	}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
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
		t.Fatalf("run-authorized-hostinger-cutover.sh failed: %v\n%s", err, string(out))
	}

	pinnedCertBytes, err := os.ReadFile(filepath.Join(kitDir, "pinned-agent-cert.pem"))
	if err != nil {
		t.Fatalf("read pinned-agent-cert.pem: %v", err)
	}
	secretRaw, err := os.ReadFile(filepath.Join(kitDir, "operator-enrollment-secret.json"))
	if err != nil {
		t.Fatalf("read operator-enrollment-secret.json: %v", err)
	}
	var opSecret struct {
		RawBearerToken string `json:"raw_bearer_token"`
	}
	_ = json.Unmarshal(secretRaw, &opSecret)

	// 2. Start control.Service #1, enroll SSHD host, and deploy BOTH NexosJs & RawNode v1.0.0 under rawxapp.
	svc1, err := control.New(control.Options{
		AppRoot:            appRoot,
		RawGoRoot:          rawgoRoot,
		DataDir:            dataDir,
		HTTPAddr:           "127.0.0.1:0",
		BootstrapToken:     "rfboot_canary_sshd_0123456789abcdef",
		AllowLocalFixtures: true,
	})
	if err != nil {
		t.Fatalf("control.New(svc1): %v", err)
	}
	if err := svc1.Start(ctx); err != nil {
		t.Fatalf("svc1.Start: %v", err)
	}
	svc1Closed := false
	defer func() {
		if !svc1Closed {
			_ = svc1.Shutdown(context.Background())
		}
	}()

	admin, _, err := svc1.BootstrapFirstAdmin(
		ctx,
		"rfboot_canary_sshd_0123456789abcdef",
		"canary-ops@firstprinciplelab.test",
		"Canary Operator",
		"FirstPrinciple#2026!",
		"Bootstrap Org",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}
	org, err := svc1.CreateOrganization(ctx, admin, "First Principle Lab Canary Drill", "canary-ops@firstprinciplelab.test", "scale")
	if err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}

	srv, err := svc1.EnrollBYOSServer(
		ctx, admin, org.OrgID,
		"hostinger-canary-01", "eu-central",
		fmt.Sprintf("127.0.0.1:%d", rpcPort),
		opSecret.RawBearerToken,
		string(pinnedCertBytes),
	)
	if err != nil || srv.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer: srv=%+v err=%v", srv, err)
	}

	hostEnv := svc1.HostEnvironment()
	nexosRepoDir := filepath.Join(baseDir, "nexos-canary-repo")
	nexosV1SHA, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkNexosJS, "enterprise", nexosRepoDir, hostEnv)
	if err != nil {
		t.Fatalf("MaterializeRepresentativeRepo(nexosjs): %v", err)
	}
	rnRepoDir := filepath.Join(baseDir, "rawnode-canary-repo")
	rnV1SHA, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", rnRepoDir, hostEnv)
	if err != nil {
		t.Fatalf("MaterializeRepresentativeRepo(rawnode): %v", err)
	}

	proj, err := svc1.CreateProject(ctx, admin, org.OrgID, "Canary + Crash Recovery + SNI Rotation", "Dual non-root workloads over OpenSSH")
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	nexosRepoRec, _ := svc1.ConnectRepository(ctx, admin, org.OrgID, "local_git", "NexosJs Canary", "fpl/nexos-canary", nexosRepoDir, "main", "", "", false)
	rnRepoRec, _ := svc1.ConnectRepository(ctx, admin, org.OrgID, "local_git", "RawNode Canary", "fpl/rawnode-canary", rnRepoDir, "main", "", "", false)

	nexosSvc, _ := svc1.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "nexos-canary-web",
		Framework: domain.FrameworkNexosJS, CompositionMode: "enterprise", RepoID: nexosRepoRec.RepoID, Branch: "main",
	})
	rnSvc, _ := svc1.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "rawnode-canary-web",
		Framework: domain.FrameworkRawNode, CompositionMode: "mvc", RepoID: rnRepoRec.RepoID, Branch: "main",
	})

	const (
		nexosDomain   = "nexos.canary.pilot.firstprinciplelab.internal"
		rawnodeDomain = "docs.canary.pilot.firstprinciplelab.internal"
	)
	nexosEnv, err := svc1.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: nexosSvc.ServiceID, ServerID: srv.ServerID,
		Name: "Nexos Canary Staging", Kind: "staging", Domain: nexosDomain, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})
	if err != nil {
		t.Fatalf("CreateEnvironment(nexos): %v", err)
	}
	rnEnv, err := svc1.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: rnSvc.ServiceID, ServerID: srv.ServerID,
		Name: "RawNode Canary Staging", Kind: "staging", Domain: rawnodeDomain, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})
	if err != nil {
		t.Fatalf("CreateEnvironment(rawnode): %v", err)
	}

	waitOp := func(s *control.Service, opID string, timeout time.Duration) domain.Operation {
		t.Helper()
		wctx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		done, werr := s.WaitForOperation(wctx, org.OrgID, opID)
		if werr != nil {
			t.Fatalf("WaitForOperation(%s): %v", opID, werr)
		}
		return done
	}

	opN1, _ := svc1.TriggerDeployment(ctx, admin, control.TriggerDeployInput{OrgID: org.OrgID, EnvID: nexosEnv.EnvID, CommitSHA: nexosV1SHA})
	if done := waitOp(svc1, opN1.OperationID, 90*time.Second); done.State != domain.OpSucceeded {
		t.Fatalf("Nexos v1 deploy failed: %+v", done)
	}
	opR1, _ := svc1.TriggerDeployment(ctx, admin, control.TriggerDeployInput{OrgID: org.OrgID, EnvID: rnEnv.EnvID, CommitSHA: rnV1SHA})
	if done := waitOp(svc1, opR1.OperationID, 90*time.Second); done.State != domain.OpSucceeded {
		t.Fatalf("RawNode v1 deploy failed: %+v", done)
	}

	// Issue initial ACME TLS 1.3 SNI certificates for both domains
	autoRenew := true
	tlsInitNexos, err := svc1.IssueDomainTLSWithOptions(ctx, admin, control.IssueDomainTLSInput{
		OrgID: org.OrgID, EnvID: nexosEnv.EnvID, Domain: nexosDomain, IssuerMode: "acme_local_ca", ChallengeType: "dns-01", AutoRenew: &autoRenew,
	})
	if err != nil || tlsInitNexos.Status != "active" {
		t.Fatalf("IssueDomainTLSWithOptions(nexos): %+v err=%v", tlsInitNexos, err)
	}
	tlsInitRN, err := svc1.IssueDomainTLSWithOptions(ctx, admin, control.IssueDomainTLSInput{
		OrgID: org.OrgID, EnvID: rnEnv.EnvID, Domain: rawnodeDomain, IssuerMode: "acme_local_ca", ChallengeType: "dns-01", AutoRenew: &autoRenew,
	})
	if err != nil || tlsInitRN.Status != "active" {
		t.Fatalf("IssueDomainTLSWithOptions(rawnode): %+v err=%v", tlsInitRN, err)
	}

	httpCli := &http.Client{Timeout: 8 * time.Second}
	probeHTTP := func(domainHdr, path string) string {
		t.Helper()
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d%s", httpPort, path), nil)
		req.Host = domainHdr
		resp, herr := httpCli.Do(req)
		if herr != nil {
			t.Fatalf("HTTP GET %s%s: %v", domainHdr, path, herr)
		}
		raw, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("HTTP GET %s%s status=%d body=%s", domainHdr, path, resp.StatusCode, string(raw))
		}
		return string(raw)
	}

	probeHTTPSAndSerial := func(sniDomain, path string) (body, serialHex string) {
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
		if resp.StatusCode != http.StatusOK || resp.TLS == nil || len(resp.TLS.PeerCertificates) == 0 {
			t.Fatalf("HTTPS GET %s%s invalid response: status=%d tls=%v", sniDomain, path, resp.StatusCode, resp.TLS)
		}
		return string(raw), fmt.Sprintf("%x", resp.TLS.PeerCertificates[0].SerialNumber)
	}

	_, initSerialNexos := probeHTTPSAndSerial(nexosDomain, "/healthz")
	_, initSerialRN := probeHTTPSAndSerial(rawnodeDomain, "/healthz")

	// 3. Weighted Rolling Canary Drill on NexosJs (50% split -> 75% weight update -> Promote 100%)
	// and Canary Abort Drill on RawNode (50% split -> Abort back to 100% v1.0.0)!
	nexosV2SHA, err := profiles.CommitRepoReleaseVariant(ctx, domain.FrameworkNexosJS, nexosRepoDir, "v2.0.0", false, 1, 1)
	if err != nil {
		t.Fatalf("CommitRepoReleaseVariant(nexos v2): %v", err)
	}
	opNexosCanary, err := svc1.TriggerDeployment(ctx, admin, control.TriggerDeployInput{
		OrgID:           org.OrgID,
		EnvID:           nexosEnv.EnvID,
		CommitSHA:       nexosV2SHA,
		CanaryWeightPct: 50,
	})
	if err != nil {
		t.Fatalf("TriggerDeployment(nexos 50%% canary): %v", err)
	}
	if done := waitOp(svc1, opNexosCanary.OperationID, 90*time.Second); done.State != domain.OpSucceeded {
		t.Fatalf("Nexos 50%% canary deploy failed: %+v", done)
	}

	seenV1, seenV2 := 0, 0
	for i := 0; i < 16; i++ {
		b := probeHTTP(nexosDomain, "/healthz")
		if strings.Contains(b, `"v1.0.0"`) {
			seenV1++
		}
		if strings.Contains(b, `"v2.0.0"`) {
			seenV2++
		}
	}
	if seenV1 == 0 || seenV2 == 0 {
		t.Fatalf("expected live 50/50 canary traffic split to hit both v1.0.0 and v2.0.0, got v1=%d v2=%d", seenV1, seenV2)
	}

	updEnv, err := svc1.UpdateCanaryWeight(ctx, admin, org.OrgID, nexosEnv.EnvID, 75)
	if err != nil || updEnv.CanaryWeightPct != 75 {
		t.Fatalf("UpdateCanaryWeight(75): env=%+v err=%v", updEnv, err)
	}

	// RawNode 50% Canary -> AbortCanaryRelease back to 100% v1.0.0
	rnV2SHA, err := profiles.CommitRepoReleaseVariant(ctx, domain.FrameworkRawNode, rnRepoDir, "v2.0.0", false, 1, 1)
	if err != nil {
		t.Fatalf("CommitRepoReleaseVariant(rawnode v2): %v", err)
	}
	opRNCanary, err := svc1.TriggerDeployment(ctx, admin, control.TriggerDeployInput{
		OrgID:           org.OrgID,
		EnvID:           rnEnv.EnvID,
		CommitSHA:       rnV2SHA,
		CanaryWeightPct: 50,
	})
	if err != nil {
		t.Fatalf("TriggerDeployment(rawnode 50%% canary): %v", err)
	}
	if done := waitOp(svc1, opRNCanary.OperationID, 90*time.Second); done.State != domain.OpSucceeded {
		t.Fatalf("RawNode 50%% canary deploy failed: %+v", done)
	}

	// 4. Control-Plane Outage & Crash-Recovery Drill WHILE NexosJs (75% canary) and RawNode (50% canary) are active!
	if err := svc1.Shutdown(ctx); err != nil {
		t.Fatalf("svc1.Shutdown: %v", err)
	}
	svc1Closed = true

	// Both customer domains MUST continue serving HTTP (80) and TLS 1.3 (443) autonomously during control-plane outage!
	_ = probeHTTP(nexosDomain, "/healthz")
	_ = probeHTTP(rawnodeDomain, "/healthz")
	_, _ = probeHTTPSAndSerial(nexosDomain, "/healthz")
	_, _ = probeHTTPSAndSerial(rawnodeDomain, "/healthz")

	// Boot Control Plane #2 over the same durable DataDir, reconcile, promote NexosJs to 100% v2.0.0, and abort RawNode back to 100% v1.0.0!
	svc2, err := control.New(control.Options{
		AppRoot:            appRoot,
		RawGoRoot:          rawgoRoot,
		DataDir:            dataDir,
		HTTPAddr:           "127.0.0.1:0",
		AllowLocalFixtures: true,
	})
	if err != nil {
		t.Fatalf("control.New(svc2): %v", err)
	}
	if err := svc2.Start(ctx); err != nil {
		t.Fatalf("svc2.Start: %v", err)
	}
	defer func() { _ = svc2.Shutdown(context.Background()) }()

	if _, err := svc2.ReconcileUncertainOperations(ctx); err != nil {
		t.Fatalf("ReconcileUncertainOperations: %v", err)
	}

	promEnv, err := svc2.PromoteCanaryRelease(ctx, admin, org.OrgID, nexosEnv.EnvID)
	if err != nil || promEnv.CanaryReleaseID != "" {
		t.Fatalf("PromoteCanaryRelease(nexos): env=%+v err=%v", promEnv, err)
	}
	abortEnv, err := svc2.AbortCanaryRelease(ctx, admin, org.OrgID, rnEnv.EnvID)
	if err != nil || abortEnv.CanaryReleaseID != "" {
		t.Fatalf("AbortCanaryRelease(rawnode): env=%+v err=%v", abortEnv, err)
	}

	for i := 0; i < 6; i++ {
		if nb := probeHTTP(nexosDomain, "/healthz"); !strings.Contains(nb, `"v2.0.0"`) {
			t.Fatalf("expected 100%% v2.0.0 on promoted NexosJs, got %s", nb)
		}
		if rb := probeHTTP(rawnodeDomain, "/healthz"); !strings.Contains(rb, `"v1.0.0"`) {
			t.Fatalf("expected 100%% v1.0.0 on aborted RawNode, got %s", rb)
		}
	}

	// 5. Zero-Drop ACME TLS 1.3 SNI Certificate Renewal across BOTH domains!
	renewed, err := svc2.RenewDueDomainTLS(ctx, admin, org.OrgID, 365*24*time.Hour)
	if err != nil || len(renewed) < 2 {
		t.Fatalf("RenewDueDomainTLS: count=%d err=%v", len(renewed), err)
	}

	nBodyAfter, rotSerialNexos := probeHTTPSAndSerial(nexosDomain, "/healthz")
	rBodyAfter, rotSerialRN := probeHTTPSAndSerial(rawnodeDomain, "/healthz")
	if rotSerialNexos == initSerialNexos || rotSerialRN == initSerialRN {
		t.Fatalf("expected rotated X.509 serials on both domains: nexos(%s -> %s) rawnode(%s -> %s)",
			initSerialNexos, rotSerialNexos, initSerialRN, rotSerialRN)
	}
	if !strings.Contains(nBodyAfter, `"v2.0.0"`) || !strings.Contains(rBodyAfter, `"v1.0.0"`) {
		t.Fatalf("unexpected post-renewal HTTPS payloads: nexos=%s rawnode=%s", nBodyAfter, rBodyAfter)
	}

	t.Logf("SSHD_CANARY_CRASH_TLS_PASS: split_v1=%d split_v2=%d nexos_serial=%s->%s rawnode_serial=%s->%s",
		seenV1, seenV2, initSerialNexos, rotSerialNexos, initSerialRN, rotSerialRN)
}
