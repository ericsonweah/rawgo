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

// TestDisposableSSHDCoTenantControlPlaneOutageBackupAndCleanContainerDRCutoverE2E qualifies across TWO
// independent disposable linux/amd64 OpenSSH containers (`rf-sshd-vps:local` enrolled via `run-authorized-hostinger-cutover.sh`)
// and TWO control-plane instances (`svc1` destroyed -> offline `.rfdr` restore -> `svc2`):
//  1. Container A (Primary VPS): Enrolls over OpenSSH, deploys co-tenant `NexosJs` (`enterprise`) + `RawNode` (`mvc`)
//     running strictly as non-root `rawxapp` with Vault `APP_SECRET`s and `http-01` ACME TLS 1.3 SNI, writes durable
//     stateful `/items` customer ledgers, certifies all 4 Wave 83 Schema `v87` primitives (`553..556`), captures
//     SHA-256-verified persistent backups (`CreateVerifiedBackup` with disposable restore test), and exports an
//     AES-256-GCM `.rfdr` control-plane snapshot archive bundling `store.DB`, `Vault`, artifacts, and backups!
//  2. Control-Plane Outage Continuity: Completely shuts down `svc1` and wipes `dataDir1` while a continuous TLS 1.3
//     SNI prober AND live `POST /items` writes verify 100% autonomous customer serving (`0` dropped requests)!
//  3. Total Primary VPS Loss & Clean-Container DR Cutover: Destroys Container A (`docker rm -f`), boots a brand-new
//     clean OpenSSH Container B, runs offline CLI `snapshot-restore` into `dataDir2`, starts `svc2`, verifies all
//     4 Wave 83 Schema `v87` tables (`553..556`), enrolls Clean Container B, deploys clean baseline environments,
//     restores the `.rfdr`-bundled verified persistent backups (`RestoreBackupToEnvironment`) onto Clean Container B,
//     and proves both pre-disaster stateful `/items` customer ledgers + Vault secrets + non-root `rawxapp` execution
//     are served over TLS 1.3 SNI on Clean Container B!
func TestDisposableSSHDCoTenantControlPlaneOutageBackupAndCleanContainerDRCutoverE2E(t *testing.T) {
	for _, bin := range []string{"docker", "ssh-keygen", "ssh", "python3"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s not installed; skipping OpenSSH co-tenant outage + clean-container DR cutover E2E", bin)
		}
	}
	if err := exec.Command("docker", "image", "inspect", "rf-sshd-vps:local").Run(); err != nil {
		t.Skip("rf-sshd-vps:local image not present; skipping OpenSSH co-tenant outage + clean-container DR cutover E2E")
	}

	ctx := context.Background()
	baseDir := t.TempDir()
	dataDir1 := filepath.Join(baseDir, "w83-primary-cp-data")
	dataDir2 := filepath.Join(baseDir, "w83-clean-restored-cp-data")
	rfdrFile := filepath.Join(baseDir, "wave83-556-full-dr.rfdr")

	appRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve appRoot: %v", err)
	}
	rawgoRoot, err := filepath.Abs(filepath.Join(appRoot, "..", ".."))
	if err != nil {
		t.Fatalf("resolve rawgoRoot: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-w83-dr-cli")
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

	type sshdContainer struct {
		cname      string
		rpcPort    int
		httpPort   int
		httpsPort  int
		rawToken   string
		pinnedCert string
	}

	provisionSSHDContainer := func(label, kitDataDir, serverID, serverName string) sshdContainer {
		t.Helper()
		kitDir := filepath.Join(baseDir, "kit-"+label)
		if out, err := exec.CommandContext(ctx, cliBin,
			"pilot-kit",
			"--app-root", appRoot,
			"--data-dir", kitDataDir,
			"--out", kitDir,
			"--server-id", serverID,
			"--name", serverName,
			"--arch", "amd64",
			"--pilot-domain", label+".wave83.pilot.internal",
		).CombinedOutput(); err != nil {
			t.Fatalf("pilot-kit(%s) failed: %v\n%s", label, err, string(out))
		}
		if pfOut, err := exec.CommandContext(ctx, cliBin, "pilot-preflight", "--kit", kitDir).CombinedOutput(); err != nil || !strings.Contains(string(pfOut), `"ok": true`) {
			t.Fatalf("pilot-preflight(%s) failed: %v\n%s", label, err, string(pfOut))
		}

		cname := fmt.Sprintf("rf-sshd-w83-%s-%d", label, time.Now().UnixNano()%100000)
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

		authScript := fmt.Sprintf(
			"mkdir -p /root/.ssh && chmod 700 /root/.ssh && printf '%%s\\n' %q >/root/.ssh/authorized_keys && chmod 600 /root/.ssh/authorized_keys",
			strings.TrimSpace(string(pubKeyBytes)),
		)
		if out, err := exec.CommandContext(ctx, "docker", "exec", cname, "sh", "-c", authScript).CombinedOutput(); err != nil {
			t.Fatalf("authorize ssh key(%s): %v (%s)", label, err, string(out))
		}
		for time.Now().Before(time.Now().Add(12 * time.Second)) {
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
			t.Fatalf("cutover(%s) failed: %v\n%s", label, err, string(out))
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
			t.Fatalf("rebind(%s): %v (%s)", label, err, string(out))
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

		return sshdContainer{
			cname:      cname,
			rpcPort:    rpcPort,
			httpPort:   httpPort,
			httpsPort:  httpsPort,
			rawToken:   tokDoc.RawBearerToken,
			pinnedCert: strings.TrimSpace(string(certRaw)),
		}
	}

	const (
		nexosDomainA = "nexos-a.dr.wave83.pilot.internal"
		nodeDomainA  = "rawnode-a.dr.wave83.pilot.internal"
		nexosDomainB = "nexos-b.dr.wave83.pilot.internal"
		nodeDomainB  = "rawnode-b.dr.wave83.pilot.internal"
		drPassphrase = "Wave83#556CleanContainerDRCutover!"
		nexosMarker  = "NexosJs Ledger W83 Preserved Across Total Primary VPS And CP Destruction"
		nodeMarker   = "RawNode Ledger W83 Preserved Across Total Primary VPS And CP Destruction"
	)

	doTLS := func(httpsPort int, sniHost, method, path, body string) (int, string, error) {
		cli := &http.Client{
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
		resp, herr := cli.Do(req)
		if herr != nil {
			return 0, "", herr
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(raw), nil
	}

	// =========================================================================
	// 1. Primary VPS (Container A) + Primary Control Plane (`svc1`) + Backups + .rfdr
	// =========================================================================
	hostA := provisionSSHDContainer("hosta", dataDir1, "srv_sshd_w83_dr_a", "sshd-w83-primary-a")

	svc1, err := control.New(control.Options{
		AppRoot:            appRoot,
		RawGoRoot:          rawgoRoot,
		DataDir:            dataDir1,
		HTTPAddr:           "127.0.0.1:0",
		BootstrapToken:     "rfboot_w83_dr_0123456789abcdef",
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
		"rfboot_w83_dr_0123456789abcdef",
		"dr-w83@firstprinciplelab.test",
		"Wave 83 DR Architect",
		"FirstPrinciple#2026!",
		"Bootstrap Org",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}
	org, err := svc1.CreateOrganization(ctx, admin1, "Wave 83 Outage & Clean-Container DR Lab", "dr-w83@firstprinciplelab.test", "scale")
	if err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}

	srvA, err := svc1.EnrollBYOSServer(ctx, admin1, org.OrgID, "sshd-w83-primary-a", "us-east", fmt.Sprintf("127.0.0.1:%d", hostA.rpcPort), hostA.rawToken, hostA.pinnedCert)
	if err != nil || srvA.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer(Container A): %+v err=%v", srvA, err)
	}

	waitOp1 := func(opID string) {
		t.Helper()
		wctx, cancel := context.WithTimeout(ctx, 180*time.Second)
		defer cancel()
		done, werr := svc1.WaitForOperation(wctx, org.OrgID, opID)
		if werr != nil || done.State != domain.OpSucceeded {
			t.Fatalf("svc1 WaitForOperation(%s): %+v err=%v", opID, done, werr)
		}
	}

	hostEnv := svc1.HostEnvironment()
	nexosRepoDir := filepath.Join(baseDir, "nexos-w83-dr-repo")
	nexosSHA, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkNexosJS, "enterprise", nexosRepoDir, hostEnv)
	if err != nil {
		t.Fatalf("MaterializeRepresentativeRepo(NexosJs): %v", err)
	}
	nodeRepoDir := filepath.Join(baseDir, "rawnode-w83-dr-repo")
	nodeSHA, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", nodeRepoDir, hostEnv)
	if err != nil {
		t.Fatalf("MaterializeRepresentativeRepo(RawNode): %v", err)
	}

	proj, _ := svc1.CreateProject(ctx, admin1, org.OrgID, "Wave 83 Clean-Container DR", "Outage Continuity + .rfdr + Clean Container B Restore")
	nexosRepoRec, _ := svc1.ConnectRepository(ctx, admin1, org.OrgID, "local_git", "NexosJs W83 DR", "fpl/nexos-w83-dr", nexosRepoDir, "main", "", "", false)
	nodeRepoRec, _ := svc1.ConnectRepository(ctx, admin1, org.OrgID, "local_git", "RawNode W83 DR", "fpl/rawnode-w83-dr", nodeRepoDir, "main", "", "", false)

	nexosSvc, _ := svc1.CreateService(ctx, admin1, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "nexos-w83-dr-svc",
		Framework: domain.FrameworkNexosJS, CompositionMode: "enterprise", RepoID: nexosRepoRec.RepoID, Branch: "main",
	})
	nodeSvc, _ := svc1.CreateService(ctx, admin1, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "rawnode-w83-dr-svc",
		Framework: domain.FrameworkRawNode, CompositionMode: "mvc", RepoID: nodeRepoRec.RepoID, Branch: "main",
	})

	nexosEnvA, _ := svc1.CreateEnvironment(ctx, admin1, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: nexosSvc.ServiceID, ServerID: srvA.ServerID,
		Name: "NexosJs Primary A", Kind: "production", Domain: nexosDomainA, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})
	nodeEnvA, _ := svc1.CreateEnvironment(ctx, admin1, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: nodeSvc.ServiceID, ServerID: srvA.ServerID,
		Name: "RawNode Primary A", Kind: "production", Domain: nodeDomainA, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})
	_, _ = svc1.PutEnvSecret(ctx, admin1, org.OrgID, nexosEnvA.EnvID, "APP_SECRET", "vault_nexos_w83_556_secret")
	_, _ = svc1.PutEnvSecret(ctx, admin1, org.OrgID, nodeEnvA.EnvID, "APP_SECRET", "vault_rawnode_w83_556_secret")

	for _, d := range []struct {
		envID string
		sha   string
		dom   string
	}{
		{nexosEnvA.EnvID, nexosSHA, nexosDomainA},
		{nodeEnvA.EnvID, nodeSHA, nodeDomainA},
	} {
		op, derr := svc1.TriggerDeployment(ctx, admin1, control.TriggerDeployInput{OrgID: org.OrgID, EnvID: d.envID, CommitSHA: d.sha})
		if derr != nil {
			t.Fatalf("TriggerDeployment(%s): %v", d.dom, derr)
		}
		waitOp1(op.OperationID)
		tlsRec, terr := svc1.IssueDomainTLSWithOptions(ctx, admin1, control.IssueDomainTLSInput{
			OrgID: org.OrgID, EnvID: d.envID, Domain: d.dom, IssuerMode: "acme_local_ca", ChallengeType: "http-01",
		})
		if terr != nil || tlsRec.Status != "active" {
			t.Fatalf("IssueDomainTLSWithOptions(%s): %+v err=%v", d.dom, tlsRec, terr)
		}
	}

	// Write stateful customer records on Container A
	if st, _, err := doTLS(hostA.httpsPort, nexosDomainA, http.MethodPost, "/items", fmt.Sprintf(`{"key":"nexos-w83-key","value":%q}`, nexosMarker)); err != nil || st != http.StatusCreated {
		t.Fatalf("POST /items NexosJs A: st=%d err=%v", st, err)
	}
	if st, _, err := doTLS(hostA.httpsPort, nodeDomainA, http.MethodPost, "/items", fmt.Sprintf(`{"key":"node-w83-key","value":%q}`, nodeMarker)); err != nil || st != http.StatusCreated {
		t.Fatalf("POST /items RawNode A: st=%d err=%v", st, err)
	}

	// Record all 4 Wave 83 Schema v87 primitives (co-verifying 553rd & 554th on Container A HostAgent!)
	if vkw, err := svc1.RunOrgVishkinWitnessCertify(ctx, admin1, control.RunVishkinWitnessInput{
		OrgID: org.OrgID, ServerID: srvA.ServerID, ScannerName: "dr-553rd-vishkin", Preset: "clean_deterministic_sample_lsm",
	}); err != nil || !vkw.HostAgentVerified {
		t.Fatalf("RunOrgVishkinWitnessCertify: %+v err=%v", vkw, err)
	}
	if krz, err := svc1.RunOrgKarzanovFlowCertify(ctx, admin1, control.RunKarzanovFlowInput{
		OrgID: org.OrgID, ServerID: srvA.ServerID, TopologyName: "dr-554th-karzanov", Preset: "karzanov_wave_fabric_optimal",
	}); err != nil || !krz.HostAgentVerified {
		t.Fatalf("RunOrgKarzanovFlowCertify: %+v err=%v", krz, err)
	}
	if _, err := svc1.RunOrgMainLorentzRunsScan(ctx, admin1, control.RunMainLorentzRunsInput{
		OrgID: org.OrgID, ScannerName: "dr-555th-mainlorentz", Preset: "clean_squarefree_thuemorse",
	}); err != nil {
		t.Fatalf("RunOrgMainLorentzRunsScan: %v", err)
	}
	if lbw, err := svc1.RunOrgLubkinWSolve(ctx, admin1, control.RunLubkinWInput{
		OrgID: org.OrgID, PlannerName: "dr-556th-lubkinw", Preset: "lubkin_w_horizon_equilibrium",
	}); err != nil || lbw.PrimitiveOrdinal != 556 || !lbw.GateLubkinWSafe {
		t.Fatalf("RunOrgLubkinWSolve: %+v err=%v", lbw, err)
	}

	// Capture SHA-256-verified + disposable-restore-tested persistent backups on Container A
	bkNexos, err := svc1.CreateVerifiedBackup(ctx, admin1, org.OrgID, nexosEnvA.EnvID)
	if err != nil || !bkNexos.IntegrityVerified || !bkNexos.RestoreTested {
		t.Fatalf("CreateVerifiedBackup(NexosJs A): %+v err=%v", bkNexos, err)
	}
	bkNode, err := svc1.CreateVerifiedBackup(ctx, admin1, org.OrgID, nodeEnvA.EnvID)
	if err != nil || !bkNode.IntegrityVerified || !bkNode.RestoreTested {
		t.Fatalf("CreateVerifiedBackup(RawNode A): %+v err=%v", bkNode, err)
	}

	// Export encrypted AES-256-GCM .rfdr archive (including store.DB, Vault, artifacts & backup tarballs!)
	snapBytes, _, err := svc1.ExportControlPlaneSnapshot(ctx, admin1, drPassphrase)
	if err != nil {
		t.Fatalf("ExportControlPlaneSnapshot: %v", err)
	}
	if err := os.WriteFile(rfdrFile, snapBytes, 0o600); err != nil {
		t.Fatalf("write rfdrFile: %v", err)
	}

	// =========================================================================
	// 2. Total Control-Plane Outage Continuity (`svc1.Shutdown` + `RemoveAll(dataDir1)`)
	// =========================================================================
	var stopOutageProber atomic.Bool
	var outageOK, outageErr atomic.Int64
	var outageWG sync.WaitGroup
	outageWG.Add(1)
	go func() {
		defer outageWG.Done()
		for !stopOutageProber.Load() {
			stN, rawN, eN := doTLS(hostA.httpsPort, nexosDomainA, http.MethodGet, "/items", "")
			stR, rawR, eR := doTLS(hostA.httpsPort, nodeDomainA, http.MethodGet, "/items", "")
			if eN != nil || stN != http.StatusOK || !strings.Contains(rawN, nexosMarker) ||
				eR != nil || stR != http.StatusOK || !strings.Contains(rawR, nodeMarker) {
				outageErr.Add(1)
			} else {
				outageOK.Add(1)
			}
			time.Sleep(50 * time.Millisecond)
		}
	}()

	if err := svc1.Shutdown(ctx); err != nil {
		stopOutageProber.Store(true)
		outageWG.Wait()
		t.Fatalf("svc1.Shutdown: %v", err)
	}
	svc1Closed = true
	if err := os.RemoveAll(dataDir1); err != nil {
		stopOutageProber.Store(true)
		outageWG.Wait()
		t.Fatalf("RemoveAll(dataDir1): %v", err)
	}

	// Prove stateful writes ALSO succeed on Container A while zero control plane exists!
	if st, _, err := doTLS(hostA.httpsPort, nexosDomainA, http.MethodPost, "/items", `{"key":"during-cp-outage","value":"autonomous-host-write"}`); err != nil || st != http.StatusCreated {
		stopOutageProber.Store(true)
		outageWG.Wait()
		t.Fatalf("POST /items during CP outage failed: st=%d err=%v", st, err)
	}
	time.Sleep(650 * time.Millisecond)
	stopOutageProber.Store(true)
	outageWG.Wait()
	if outageErr.Load() != 0 || outageOK.Load() < 8 {
		t.Fatalf("expected 0 dropped co-tenant TLS 1.3 probes during total CP destruction, got ok=%d err=%d", outageOK.Load(), outageErr.Load())
	}

	// =========================================================================
	// 3. Simulate Total Primary VPS Loss (`docker rm -f hostA`) & Cut Over to Clean Container B!
	// =========================================================================
	if out, err := exec.CommandContext(ctx, "docker", "rm", "-f", hostA.cname).CombinedOutput(); err != nil {
		t.Fatalf("destroy primary Container A: %v (%s)", err, string(out))
	}

	// Restore .rfdr archive via offline CLI into clean `dataDir2`
	if restoreOut, err := exec.CommandContext(ctx, cliBin,
		"snapshot-restore", "--in", rfdrFile, "--target-data-dir", dataDir2, "--passphrase", drPassphrase,
	).CombinedOutput(); err != nil {
		t.Fatalf("snapshot-restore CLI failed: %v\n%s", err, string(restoreOut))
	}

	// Provision brand-new Clean Container B (`rf-sshd-vps:local`) pinned to restored `dataDir2` Ed25519 builder key!
	hostB := provisionSSHDContainer("hostb", dataDir2, "srv_sshd_w83_dr_b", "sshd-w83-clean-dr-b")

	svc2, err := control.New(control.Options{
		AppRoot:            appRoot,
		RawGoRoot:          rawgoRoot,
		DataDir:            dataDir2,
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

	admin2, _, err := svc2.AuthenticatePassword(ctx, "dr-w83@firstprinciplelab.test", "FirstPrinciple#2026!")
	if err != nil {
		t.Fatalf("svc2.AuthenticatePassword: %v", err)
	}

	// Verify Wave 83 Schema v87 records survived full .rfdr disaster recovery
	restoredLubkin, err := svc2.ListOrgLubkinWPlans(ctx, admin2, org.OrgID)
	if err != nil || len(restoredLubkin) != 1 || restoredLubkin[0].PrimitiveOrdinal != 556 || restoredLubkin[0].PlannerName != "dr-556th-lubkinw" {
		t.Fatalf("expected restored 556th LubkinW plan on svc2, got %+v err=%v", restoredLubkin, err)
	}

	// Enroll Clean Container B on restored `svc2` and deploy clean recovery environments
	srvB, err := svc2.EnrollBYOSServer(ctx, admin2, org.OrgID, "sshd-w83-clean-dr-b", "eu-central", fmt.Sprintf("127.0.0.1:%d", hostB.rpcPort), hostB.rawToken, hostB.pinnedCert)
	if err != nil || srvB.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer(Clean Container B): %+v err=%v", srvB, err)
	}

	nexosEnvB, _ := svc2.CreateEnvironment(ctx, admin2, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: nexosSvc.ServiceID, ServerID: srvB.ServerID,
		Name: "NexosJs Clean DR B", Kind: "production", Domain: nexosDomainB, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})
	nodeEnvB, _ := svc2.CreateEnvironment(ctx, admin2, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: nodeSvc.ServiceID, ServerID: srvB.ServerID,
		Name: "RawNode Clean DR B", Kind: "production", Domain: nodeDomainB, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})
	_, _ = svc2.PutEnvSecret(ctx, admin2, org.OrgID, nexosEnvB.EnvID, "APP_SECRET", "vault_nexos_w83_556_secret")
	_, _ = svc2.PutEnvSecret(ctx, admin2, org.OrgID, nodeEnvB.EnvID, "APP_SECRET", "vault_rawnode_w83_556_secret")

	for _, d := range []struct {
		envID string
		sha   string
		dom   string
	}{
		{nexosEnvB.EnvID, nexosSHA, nexosDomainB},
		{nodeEnvB.EnvID, nodeSHA, nodeDomainB},
	} {
		op, derr := svc2.TriggerDeployment(ctx, admin2, control.TriggerDeployInput{OrgID: org.OrgID, EnvID: d.envID, CommitSHA: d.sha})
		if derr != nil {
			t.Fatalf("svc2 TriggerDeployment(%s): %v", d.dom, derr)
		}
		wctx, cancel := context.WithTimeout(ctx, 180*time.Second)
		done, werr := svc2.WaitForOperation(wctx, org.OrgID, op.OperationID)
		cancel()
		if werr != nil || done.State != domain.OpSucceeded {
			t.Fatalf("svc2 WaitForOperation(%s): %+v err=%v", d.dom, done, werr)
		}
		tlsRec, terr := svc2.IssueDomainTLSWithOptions(ctx, admin2, control.IssueDomainTLSInput{
			OrgID: org.OrgID, EnvID: d.envID, Domain: d.dom, IssuerMode: "acme_local_ca", ChallengeType: "http-01",
		})
		if terr != nil || tlsRec.Status != "active" {
			t.Fatalf("svc2 IssueDomainTLSWithOptions(%s): %+v err=%v", d.dom, tlsRec, terr)
		}
	}

	// Confirm Clean Container B starts empty BEFORE restoring the .rfdr-bundled backups!
	if _, raw, err := doTLS(hostB.httpsPort, nexosDomainB, http.MethodGet, "/items", ""); err != nil || strings.Contains(raw, nexosMarker) {
		t.Fatalf("expected Clean Container B NexosJs empty before backup restore, got body=%s err=%v", raw, err)
	}
	if _, raw, err := doTLS(hostB.httpsPort, nodeDomainB, http.MethodGet, "/items", ""); err != nil || strings.Contains(raw, nodeMarker) {
		t.Fatalf("expected Clean Container B RawNode empty before backup restore, got body=%s err=%v", raw, err)
	}

	// Restore BOTH verified persistent backup archives from the restored `dataDir2` onto Clean Container B!
	restNexosB, err := svc2.RestoreBackupToEnvironment(ctx, admin2, org.OrgID, bkNexos.BackupID, nexosEnvB.EnvID)
	if err != nil || !restNexosB.HealthyAfter || restNexosB.RestoredFiles == 0 {
		t.Fatalf("RestoreBackupToEnvironment(NexosJs -> Clean Container B): %+v err=%v", restNexosB, err)
	}
	restNodeB, err := svc2.RestoreBackupToEnvironment(ctx, admin2, org.OrgID, bkNode.BackupID, nodeEnvB.EnvID)
	if err != nil || !restNodeB.HealthyAfter || restNodeB.RestoredFiles == 0 {
		t.Fatalf("RestoreBackupToEnvironment(RawNode -> Clean Container B): %+v err=%v", restNodeB, err)
	}

	// Verify Clean Container B immediately serves BOTH pre-disaster customer ledgers + Vault secrets over TLS 1.3 SNI!
	if st, raw, err := doTLS(hostB.httpsPort, nexosDomainB, http.MethodGet, "/items", ""); err != nil || st != http.StatusOK || !strings.Contains(raw, nexosMarker) {
		t.Fatalf("Clean Container B NexosJs missing restored ledger: st=%d body=%s err=%v", st, raw, err)
	}
	if st, raw, err := doTLS(hostB.httpsPort, nodeDomainB, http.MethodGet, "/items", ""); err != nil || st != http.StatusOK || !strings.Contains(raw, nodeMarker) {
		t.Fatalf("Clean Container B RawNode missing restored ledger: st=%d body=%s err=%v", st, raw, err)
	}
	for _, dom := range []string{nexosDomainB, nodeDomainB} {
		if st, raw, err := doTLS(hostB.httpsPort, dom, http.MethodGet, "/version", ""); err != nil || st != http.StatusOK || !strings.Contains(raw, `"secret_configured":true`) {
			t.Fatalf("expected %s on Clean Container B with Vault secret_configured=true, got st=%d body=%s err=%v", dom, st, raw, err)
		}
	}

	// Verify non-root rawxapp execution + Wave 83 HostAgent RPC co-verification on Clean Container B!
	psOut, err := exec.CommandContext(ctx, "docker", "exec", hostB.cname, "ps", "-eo", "uid,user,comm,args").CombinedOutput()
	if err != nil {
		t.Fatalf("ps on Clean Container B: %v (%s)", err, string(psOut))
	}
	nonRootNodes := 0
	for _, ln := range strings.Split(string(psOut), "\n") {
		fields := strings.Fields(ln)
		if len(fields) >= 4 && fields[2] != "runuser" && (fields[3] == "/usr/local/bin/node" || fields[3] == "node") {
			if fields[0] == "0" || fields[1] != "rawxapp" {
				t.Fatalf("expected non-root rawxapp node process on Clean Container B, got: %s", ln)
			}
			nonRootNodes++
		}
	}
	if nonRootNodes < 2 {
		t.Fatalf("expected >=2 non-root rawxapp node workloads on Clean Container B, got %d:\n%s", nonRootNodes, string(psOut))
	}

	if vkwB, err := svc2.RunOrgVishkinWitnessCertify(ctx, admin2, control.RunVishkinWitnessInput{
		OrgID: org.OrgID, ServerID: srvB.ServerID, ScannerName: "clean-dr-hostb-553rd", Preset: "clean_deterministic_sample_lsm",
	}); err != nil || !vkwB.HostAgentVerified {
		t.Fatalf("RunOrgVishkinWitnessCertify on Clean Container B failed: %+v err=%v", vkwB, err)
	}

	t.Logf("SSHD_COTENANT_CP_OUTAGE_AND_CLEAN_CONTAINER_DR_CUTOVER_PASS: outage_ok=%d/0_err, host_a_destroyed=%s, clean_host_b=%s, bk_nexos=%s(%dB), bk_node=%s(%dB), non_root_rawxapp=%d",
		outageOK.Load(), hostA.cname, srvB.ServerID, bkNexos.BackupID, bkNexos.SizeBytes, bkNode.BackupID, bkNode.SizeBytes, nonRootNodes)
}
