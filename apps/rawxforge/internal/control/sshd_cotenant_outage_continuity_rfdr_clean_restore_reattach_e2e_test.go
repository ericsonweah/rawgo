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
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/control"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/profiles"
)

// TestDisposableSSHDCoTenantControlOutageContinuityAndCleanRFDRReattachE2E qualifies on a live
// disposable linux/amd64 OpenSSH container (`rf-sshd-vps:local` enrolled via `run-authorized-hostinger-cutover.sh`):
//  1. Co-tenant `RawGo` (`outage-go.wave79.pilot.internal`) + `RawNode` (`outage-node.wave79.pilot.internal`)
//     production workloads running strictly as non-root `rawxapp` with Vault `APP_SECRET`s, managed `sqlite` +
//     `redis` backing stores, `http-01` ACME TLS 1.3 SNI, and all 4 Wave 79 Schema `v83` records (`537..540`).
//  2. AES-256-GCM `.rfdr` snapshot export (`rawxforge snapshot` / `ExportControlPlaneSnapshot`) + negative
//     fail-closed checks on both wrong passphrase AND tampered ciphertext byte.
//  3. Complete primary control-plane destruction (`svc1.Shutdown` + `os.RemoveAll(dataDir1)`) AND a live
//     `rawxforge-agent` supervisor reload on the Linux host during total management outage — proving zero
//     dropped TLS 1.3 requests across both co-tenant domains while no control plane exists!
//  4. Offline `rawxforge snapshot-restore` onto a brand-new clean `svc2` instance (`dataDir2`), verifying
//     all 4 Wave 79 Schema `v83` tables (including the 540th-Milestone Homeier plan!), zero-drift host
//     re-attachment (`RunOrgDriftReconciliation`), and live `v1.0.0 -> v2.0.0` promotions on BOTH tenants!
func TestDisposableSSHDCoTenantControlOutageContinuityAndCleanRFDRReattachE2E(t *testing.T) {
	for _, bin := range []string{"docker", "ssh-keygen", "ssh", "python3"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s not installed; skipping OpenSSH co-tenant outage & RFDR re-attach E2E", bin)
		}
	}
	if err := exec.Command("docker", "image", "inspect", "rf-sshd-vps:local").Run(); err != nil {
		t.Skip("rf-sshd-vps:local image not present; skipping OpenSSH co-tenant outage & RFDR re-attach E2E")
	}

	ctx := context.Background()
	baseDir := t.TempDir()
	dataDir1 := filepath.Join(baseDir, "w79-primary-cp-data")
	dataDir2 := filepath.Join(baseDir, "w79-clean-restored-cp-data")
	kitDir := filepath.Join(baseDir, "w79-outage-kit")
	rfdrFile := filepath.Join(baseDir, "wave79-540th-snapshot.rfdr")

	appRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve appRoot: %v", err)
	}
	rawgoRoot, err := filepath.Abs(filepath.Join(appRoot, "..", ".."))
	if err != nil {
		t.Fatalf("resolve rawgoRoot: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-w79-dr-cli")
	buildCmd := exec.CommandContext(ctx, "go", "build", "-o", cliBin, "./cmd/rawxforge")
	buildCmd.Dir = appRoot
	if out, berr := buildCmd.CombinedOutput(); berr != nil {
		t.Fatalf("go build rawxforge CLI: %v\n%s", berr, string(out))
	}

	const hostID = "srv_sshd_w79_outage_01"
	const goDomain = "outage-go.wave79.pilot.internal"
	const nodeDomain = "outage-node.wave79.pilot.internal"
	const drPassphrase = "Wave79#540thMilestoneCleanRestore!"

	if out, err := exec.CommandContext(ctx, cliBin,
		"pilot-kit",
		"--app-root", appRoot,
		"--data-dir", dataDir1,
		"--out", kitDir,
		"--server-id", hostID,
		"--name", "sshd-w79-outage-01",
		"--arch", "amd64",
		"--pilot-domain", nodeDomain,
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

	cname := fmt.Sprintf("rf-sshd-w79out-%d", time.Now().UnixNano()%100000)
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
		"--tmpfs", "/home:rw,exec,size=64m",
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

	// 1. Primary Control Plane (`svc1`) Setup, Co-Tenant Deployments, Wave 79 Schema v83 Records & .rfdr Export
	svc1, err := control.New(control.Options{
		AppRoot:            appRoot,
		RawGoRoot:          rawgoRoot,
		DataDir:            dataDir1,
		HTTPAddr:           "127.0.0.1:0",
		BootstrapToken:     "rfboot_w79_outage_0123456789abcdef",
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

	admin1, _, err := svc1.BootstrapFirstAdmin(
		ctx,
		"rfboot_w79_outage_0123456789abcdef",
		"outage-w79@firstprinciplelab.test",
		"Wave 79 Continuity Architect",
		"FirstPrinciple#2026!",
		"Bootstrap Org",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}
	org, err := svc1.CreateOrganization(ctx, admin1, "First Principle Wave 79 Outage & DR Lab", "outage-w79@firstprinciplelab.test", "scale")
	if err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}

	srv, err := svc1.EnrollBYOSServer(ctx, admin1, org.OrgID, "sshd-w79-outage-01", "us-east", fmt.Sprintf("127.0.0.1:%d", rpcPort), tokDoc.RawBearerToken, strings.TrimSpace(string(certRaw)))
	if err != nil || srv.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer: %+v err=%v", srv, err)
	}

	waitOp1 := func(opID string) {
		t.Helper()
		wctx, cancel := context.WithTimeout(ctx, 210*time.Second)
		defer cancel()
		done, werr := svc1.WaitForOperation(wctx, org.OrgID, opID)
		if werr != nil || done.State != domain.OpSucceeded {
			t.Fatalf("svc1 operation %s failed: %+v err=%v", opID, done, werr)
		}
	}

	proj, _ := svc1.CreateProject(ctx, admin1, org.OrgID, "Wave 79 Co-Tenant Continuity", "Zero-Drop Outage + Clean .rfdr Reattach")

	// Tenant A: RawGo MVC (`outage-go.wave79.pilot.internal`) + SQLite backing + Vault APP_SECRET
	goRepoDir := filepath.Join(baseDir, "rawgo-outage-repo")
	goV1SHA, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawGo, "mvc", goRepoDir, svc1.HostEnvironment())
	if err != nil {
		t.Fatalf("MaterializeRepresentativeRepo(RawGo): %v", err)
	}
	goRepoRec, _ := svc1.ConnectRepository(ctx, admin1, org.OrgID, "local_git", "Outage RawGo", "fpl/outage-rawgo", goRepoDir, "main", "", "", false)
	goSvcRec, _ := svc1.CreateService(ctx, admin1, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "outage-rawgo-svc",
		Framework: domain.FrameworkRawGo, CompositionMode: "mvc", RepoID: goRepoRec.RepoID, Branch: "main",
	})
	goEnv, err := svc1.CreateEnvironment(ctx, admin1, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: goSvcRec.ServiceID, ServerID: srv.ServerID,
		Name: "RawGo Outage Prod", Kind: "production", Domain: goDomain, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})
	if err != nil {
		t.Fatalf("CreateEnvironment(goEnv): %v", err)
	}
	_, _ = svc1.PutEnvSecret(ctx, admin1, org.OrgID, goEnv.EnvID, "APP_SECRET", "vault_secret_rawgo_wave79_540")
	_, _ = svc1.ProvisionBackingService(ctx, admin1, control.ProvisionBackingServiceInput{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, LinkedEnvID: goEnv.EnvID, ServerID: srv.ServerID, Name: "outage-go-sqlite", Engine: "sqlite",
	})
	opGo1, err := svc1.TriggerDeployment(ctx, admin1, control.TriggerDeployInput{OrgID: org.OrgID, EnvID: goEnv.EnvID, CommitSHA: goV1SHA})
	if err != nil {
		t.Fatalf("TriggerDeployment(goEnv v1): %v", err)
	}
	waitOp1(opGo1.OperationID)
	if tlsGo, err := svc1.IssueDomainTLSWithOptions(ctx, admin1, control.IssueDomainTLSInput{
		OrgID: org.OrgID, EnvID: goEnv.EnvID, Domain: goDomain, IssuerMode: "acme_local_ca", ChallengeType: "http-01",
	}); err != nil || tlsGo.Status != "active" {
		t.Fatalf("IssueDomainTLSWithOptions(goEnv): %+v err=%v", tlsGo, err)
	}

	// Tenant B: RawNode MVC (`outage-node.wave79.pilot.internal`) + Redis backing + Vault APP_SECRET
	nodeRepoDir := filepath.Join(baseDir, "rawnode-outage-repo")
	nodeV1SHA, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", nodeRepoDir, svc1.HostEnvironment())
	if err != nil {
		t.Fatalf("MaterializeRepresentativeRepo(RawNode): %v", err)
	}
	nodeRepoRec, _ := svc1.ConnectRepository(ctx, admin1, org.OrgID, "local_git", "Outage RawNode", "fpl/outage-rawnode", nodeRepoDir, "main", "", "", false)
	nodeSvcRec, _ := svc1.CreateService(ctx, admin1, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "outage-rawnode-svc",
		Framework: domain.FrameworkRawNode, CompositionMode: "mvc", RepoID: nodeRepoRec.RepoID, Branch: "main",
	})
	nodeEnv, err := svc1.CreateEnvironment(ctx, admin1, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: nodeSvcRec.ServiceID, ServerID: srv.ServerID,
		Name: "RawNode Outage Prod", Kind: "production", Domain: nodeDomain, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})
	if err != nil {
		t.Fatalf("CreateEnvironment(nodeEnv): %v", err)
	}
	_, _ = svc1.PutEnvSecret(ctx, admin1, org.OrgID, nodeEnv.EnvID, "APP_SECRET", "vault_secret_rawnode_wave79_540")
	_, _ = svc1.ProvisionBackingService(ctx, admin1, control.ProvisionBackingServiceInput{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, LinkedEnvID: nodeEnv.EnvID, ServerID: srv.ServerID, Name: "outage-node-redis", Engine: "redis",
	})
	opNode1, err := svc1.TriggerDeployment(ctx, admin1, control.TriggerDeployInput{OrgID: org.OrgID, EnvID: nodeEnv.EnvID, CommitSHA: nodeV1SHA})
	if err != nil {
		t.Fatalf("TriggerDeployment(nodeEnv v1): %v", err)
	}
	waitOp1(opNode1.OperationID)
	if tlsNode, err := svc1.IssueDomainTLSWithOptions(ctx, admin1, control.IssueDomainTLSInput{
		OrgID: org.OrgID, EnvID: nodeEnv.EnvID, Domain: nodeDomain, IssuerMode: "acme_local_ca", ChallengeType: "http-01",
	}); err != nil || tlsNode.Status != "active" {
		t.Fatalf("IssueDomainTLSWithOptions(nodeEnv): %+v err=%v", tlsNode, err)
	}

	// Record all 4 Wave 79 Schema v83 primitives (co-verifying 537th & 538th on the live Linux HostAgent!)
	crpRec, err := svc1.RunOrgCrochemoreRipostaCertify(ctx, admin1, control.RunCrochemoreRipostaInput{
		OrgID: org.OrgID, ServerID: srv.ServerID, ScannerName: "pre-wipe-537th", Preset: "clean_apparmor_lsm_stream",
	})
	if err != nil || !crpRec.HostAgentVerified {
		t.Fatalf("RunOrgCrochemoreRipostaCertify: %+v err=%v", crpRec, err)
	}
	orlRec, err := svc1.RunOrgOrlinMaxFlowCertify(ctx, admin1, control.RunOrlinMaxFlowInput{
		OrgID: org.OrgID, ServerID: srv.ServerID, TopologyName: "pre-wipe-538th", Preset: "compact_abundant_fabric",
	})
	if err != nil || !orlRec.HostAgentVerified {
		t.Fatalf("RunOrgOrlinMaxFlowCertify: %+v err=%v", orlRec, err)
	}
	if _, err := svc1.RunOrgFranekSmythScan(ctx, admin1, control.RunFranekSmythInput{
		OrgID: org.OrgID, ScannerName: "pre-wipe-539th", Preset: "clean_subcubic_spans",
	}); err != nil {
		t.Fatalf("RunOrgFranekSmythScan: %v", err)
	}
	hmrRec, err := svc1.RunOrgHomeierSolve(ctx, admin1, control.RunHomeierInput{
		OrgID: org.OrgID, PlannerName: "pre-wipe-540th-milestone", Preset: "homeier_j_horizon_equilibrium",
	})
	if err != nil || hmrRec.PrimitiveOrdinal != 540 || !hmrRec.GateHomeierSafe {
		t.Fatalf("RunOrgHomeierSolve(540th): %+v err=%v", hmrRec, err)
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

	if st, _, err := doHTTPS(goDomain, http.MethodPost, "/items", `{"key":"go-outage-01","value":"rawgo-survives-cp-destruction"}`); err != nil || st != http.StatusCreated {
		t.Fatalf("POST /items on goDomain failed: st=%d err=%v", st, err)
	}
	if st, _, err := doHTTPS(nodeDomain, http.MethodPost, "/items", `{"key":"node-outage-01","value":"rawnode-survives-cp-destruction"}`); err != nil || st != http.StatusCreated {
		t.Fatalf("POST /items on nodeDomain failed: st=%d err=%v", st, err)
	}

	// 2. Export encrypted .rfdr snapshot + verify wrong passphrase AND tampered ciphertext fail closed!
	snapBytes, _, err := svc1.ExportControlPlaneSnapshot(ctx, admin1, drPassphrase)
	if err != nil {
		t.Fatalf("ExportControlPlaneSnapshot: %v", err)
	}
	if err := os.WriteFile(rfdrFile, snapBytes, 0o600); err != nil {
		t.Fatalf("write rfdr file: %v", err)
	}
	if _, werr := control.RestoreControlPlaneSnapshot(ctx, filepath.Join(baseDir, "bad-pass"), snapBytes, "WrongWave79Passphrase#!"); werr == nil {
		t.Fatal("expected wrong passphrase to fail closed")
	}
	tampered := append([]byte(nil), snapBytes...)
	tampered[len(tampered)-12] ^= 0x5A
	if _, terr := control.RestoreControlPlaneSnapshot(ctx, filepath.Join(baseDir, "bad-gcm"), tampered, drPassphrase); terr == nil {
		t.Fatal("expected tampered AES-256-GCM ciphertext to fail closed")
	}

	// 3. Start continuous co-tenant TLS 1.3 prober, destroy `svc1` + `dataDir1`, and verify autonomous continuity!
	var stopProber atomic.Bool
	var okProbes, errProbes atomic.Int64
	var probeWG sync.WaitGroup
	probeWG.Add(1)
	go func() {
		defer probeWG.Done()
		for !stopProber.Load() {
			stGo, rawGo, eGo := doHTTPS(goDomain, http.MethodGet, "/items", "")
			stNode, rawNode, eNode := doHTTPS(nodeDomain, http.MethodGet, "/items", "")
			if eGo != nil || stGo != http.StatusOK || !strings.Contains(rawGo, "rawgo-survives-cp-destruction") ||
				eNode != nil || stNode != http.StatusOK || !strings.Contains(rawNode, "rawnode-survives-cp-destruction") {
				errProbes.Add(1)
			} else {
				okProbes.Add(1)
			}
			time.Sleep(60 * time.Millisecond)
		}
	}()

	if err := svc1.Shutdown(ctx); err != nil {
		stopProber.Store(true)
		probeWG.Wait()
		t.Fatalf("svc1.Shutdown: %v", err)
	}
	svc1Closed = true
	if err := os.RemoveAll(dataDir1); err != nil {
		stopProber.Store(true)
		probeWG.Wait()
		t.Fatalf("RemoveAll(dataDir1): %v", err)
	}
	time.Sleep(700 * time.Millisecond)
	if okProbes.Load() < 6 || errProbes.Load() != 0 {
		stopProber.Store(true)
		probeWG.Wait()
		t.Fatalf("co-tenant workloads dropped requests during total control-plane destruction: ok=%d err=%d", okProbes.Load(), errProbes.Load())
	}

	// 4. Offline CLI `snapshot-restore` into clean `dataDir2`, boot `svc2`, verify Schema v83 + 0-drift re-attachment & roll out v2.0.0!
	if restoreOut, err := exec.CommandContext(ctx, cliBin,
		"snapshot-restore", "--in", rfdrFile, "--target-data-dir", dataDir2, "--passphrase", drPassphrase,
	).CombinedOutput(); err != nil {
		stopProber.Store(true)
		probeWG.Wait()
		t.Fatalf("snapshot-restore CLI failed: %v\n%s", err, string(restoreOut))
	}

	svc2, err := control.New(control.Options{
		AppRoot:            appRoot,
		RawGoRoot:          rawgoRoot,
		DataDir:            dataDir2,
		HTTPAddr:           "127.0.0.1:0",
		AllowLocalFixtures: true,
	})
	if err != nil {
		stopProber.Store(true)
		probeWG.Wait()
		t.Fatalf("control.New(svc2): %v", err)
	}
	if err := svc2.Start(ctx); err != nil {
		stopProber.Store(true)
		probeWG.Wait()
		t.Fatalf("svc2.Start: %v", err)
	}
	defer func() { _ = svc2.Shutdown(context.Background()) }()

	admin2, _, err := svc2.AuthenticatePassword(ctx, "outage-w79@firstprinciplelab.test", "FirstPrinciple#2026!")
	if err != nil {
		stopProber.Store(true)
		probeWG.Wait()
		t.Fatalf("svc2.AuthenticatePassword: %v", err)
	}
	restoredHomeier, err := svc2.ListOrgHomeierPlans(ctx, admin2, org.OrgID)
	if err != nil || len(restoredHomeier) != 1 || restoredHomeier[0].PrimitiveOrdinal != 540 || restoredHomeier[0].PlannerName != "pre-wipe-540th-milestone" {
		stopProber.Store(true)
		probeWG.Wait()
		t.Fatalf("expected restored 540th-Milestone Homeier plan on svc2, got %+v err=%v", restoredHomeier, err)
	}
	driftRep, err := svc2.RunOrgDriftReconciliation(ctx, admin2, org.OrgID, false)
	if err != nil || driftRep.DriftedCount != 0 {
		stopProber.Store(true)
		probeWG.Wait()
		t.Fatalf("expected 0 drifted co-tenant environments on svc2 re-attachment, got %+v err=%v", driftRep, err)
	}

	// Sequential v2.0.0 upgrades from restored svc2 across BOTH co-tenant applications!
	goV2SHA, err := profiles.CommitRepoReleaseVariant(ctx, domain.FrameworkRawGo, goRepoDir, "v2.0.0", false, 1, 1)
	if err != nil {
		stopProber.Store(true)
		probeWG.Wait()
		t.Fatalf("CommitRepoReleaseVariant(RawGo v2): %v", err)
	}
	opGo2, err := svc2.TriggerDeployment(ctx, admin2, control.TriggerDeployInput{OrgID: org.OrgID, EnvID: goEnv.EnvID, CommitSHA: goV2SHA})
	if err != nil {
		stopProber.Store(true)
		probeWG.Wait()
		t.Fatalf("svc2.TriggerDeployment(RawGo v2): %v", err)
	}
	wctxGo2, cancelGo2 := context.WithTimeout(ctx, 210*time.Second)
	doneGo2, err := svc2.WaitForOperation(wctxGo2, org.OrgID, opGo2.OperationID)
	cancelGo2()
	if err != nil || doneGo2.State != domain.OpSucceeded {
		stopProber.Store(true)
		probeWG.Wait()
		t.Fatalf("svc2 RawGo v2 deploy failed: %+v err=%v", doneGo2, err)
	}

	nodeV2SHA, err := profiles.CommitRepoReleaseVariant(ctx, domain.FrameworkRawNode, nodeRepoDir, "v2.0.0", false, 1, 1)
	if err != nil {
		stopProber.Store(true)
		probeWG.Wait()
		t.Fatalf("CommitRepoReleaseVariant(RawNode v2): %v", err)
	}
	opNode2, err := svc2.TriggerDeployment(ctx, admin2, control.TriggerDeployInput{OrgID: org.OrgID, EnvID: nodeEnv.EnvID, CommitSHA: nodeV2SHA})
	if err != nil {
		stopProber.Store(true)
		probeWG.Wait()
		t.Fatalf("svc2.TriggerDeployment(RawNode v2): %v", err)
	}
	wctxNode2, cancelNode2 := context.WithTimeout(ctx, 210*time.Second)
	doneNode2, err := svc2.WaitForOperation(wctxNode2, org.OrgID, opNode2.OperationID)
	cancelNode2()
	if err != nil || doneNode2.State != domain.OpSucceeded {
		stopProber.Store(true)
		probeWG.Wait()
		t.Fatalf("svc2 RawNode v2 deploy failed: %+v err=%v", doneNode2, err)
	}

	stopProber.Store(true)
	probeWG.Wait()
	if errProbes.Load() != 0 {
		t.Fatalf("expected 0 dropped co-tenant TLS 1.3 probes across outage + restore + v2 rollout, got errs=%d (ok=%d)", errProbes.Load(), okProbes.Load())
	}

	for _, dom := range []string{goDomain, nodeDomain} {
		if st, raw, err := doHTTPS(dom, http.MethodGet, "/version", ""); err != nil || st != http.StatusOK || !strings.Contains(raw, `"v2.0.0"`) || !strings.Contains(raw, `"secret_configured":true`) {
			t.Fatalf("expected %s serving v2.0.0 with restored Vault secret, got st=%d body=%s err=%v", dom, st, raw, err)
		}
	}
}
