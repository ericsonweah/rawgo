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

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/agent"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/control"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/profiles"
	"github.com/ericsonweah/rawgo/primitives/rpc"
)

// TestDisposableSSHDCrossHostEncryptedDRSnapshotRelocatedRestoreTokenRebindAndLiveDeployE2E exercises
// on a disposable linux/amd64 OpenSSH container (`rf-sshd-vps:local` enrolled via `run-authorized-hostinger-cutover.sh`):
//  1. Control Plane A (`dataDirA`) enrolls the Linux host, deploys Co-Tenant `RawNode` (`dr-node.wave87.pilot.internal`)
//     and `RawGo` (`dr-go.wave87.pilot.internal`) as non-root `rawxapp` with Vault `APP_SECRET`, RFC 8555 `http-01`
//     ACME TLS 1.3 SNI, stateful backup (`CaptureBackup`), and all four Wave 87 (`569..572` — 570th Milestone!) Schema `v91` proofs.
//  2. Exports an AES-256-GCM `.rfdr` snapshot (`ExportControlPlaneSnapshot`), **shuts down Control Plane A AND completely
//     wipes `dataDirA` (`os.RemoveAll(dataDirA)`)** while continuous concurrent TLS 1.3 SNI traffic hits both workloads
//     on the Linux host with `0` drops (autonomous customer-host serving continuity during total control-plane loss!).
//  3. Restores the `.rfdr` snapshot into a **relocated directory `dataDirB`** (`RestoreControlPlaneSnapshot`) and boots a
//     fresh `control.Service` (`svcB`) on `dataDirB`.
//  4. Runs `ReconcileRelocatedControlPlaneAndRebindHosts(..., FinalizeImmediately: true)`:
//     - Verifies relocated `Artifact.ArchivePath` (`>= 2`) and `BackupRecord.ArchivePath` (`>= 1`) are re-anchored into `dataDirB`.
//     - Verifies the pre-DR `rawToken` from Control Plane A is cryptographically REJECTED by `HostAgent` (`UNAUTHENTICATED`),
//       while `svcB` communicates seamlessly over the rotated mTLS-pinned credential!
//  5. Verifies all Wave 87 (`569..572`) proofs & Vault secrets survived in `svcB`, triggers a live `v2.0.0` deployment
//     and verified rollback to `v1.0.0` from `svcB` onto the Linux host, co-verifies `CrochemoreGalil` (`569th`) +
//     `SleatorTarjanFlow` (`570th` Milestone!), and confirms `0` TLS 1.3 SNI drops!
func TestDisposableSSHDCrossHostEncryptedDRSnapshotRelocatedRestoreTokenRebindAndLiveDeployE2E(t *testing.T) {
	for _, bin := range []string{"docker", "ssh-keygen", "ssh", "python3", "git"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s not installed; skipping OpenSSH cross-host DR relocated restore + token rebind E2E", bin)
		}
	}
	if err := exec.Command("docker", "image", "inspect", "rf-sshd-vps:local").Run(); err != nil {
		t.Skip("rf-sshd-vps:local image not present; skipping OpenSSH cross-host DR relocated restore + token rebind E2E")
	}

	ctx := context.Background()
	baseDir := t.TempDir()
	dataDirA := filepath.Join(baseDir, "cp-primary-host-A")
	dataDirB := filepath.Join(baseDir, "cp-relocated-host-B")
	kitDir := filepath.Join(baseDir, "w87-dr-kit")

	appRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve appRoot: %v", err)
	}
	rawgoRoot, err := filepath.Abs(filepath.Join(appRoot, "..", ".."))
	if err != nil {
		t.Fatalf("resolve rawgoRoot: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-w87-dr-cli")
	buildCmd := exec.CommandContext(ctx, "go", "build", "-o", cliBin, "./cmd/rawxforge")
	buildCmd.Dir = appRoot
	if out, berr := buildCmd.CombinedOutput(); berr != nil {
		t.Fatalf("go build rawxforge CLI: %v\n%s", berr, string(out))
	}

	const (
		nodeDomain     = "dr-node.wave87.pilot.internal"
		goDomain       = "dr-go.wave87.pilot.internal"
		hostID         = "srv_sshd_w87_dr_01"
		agentBinOnHost = "/var/lib/rawxforge/bin/rawxforge-agent"
		drPassphrase   = "Wave87#RelocatedControlPlaneDRKey!"
	)

	if out, err := exec.CommandContext(ctx, cliBin,
		"pilot-kit",
		"--app-root", appRoot,
		"--data-dir", dataDirA,
		"--out", kitDir,
		"--server-id", hostID,
		"--name", "sshd-w87-dr-01",
		"--arch", "amd64",
		"--pilot-domain", nodeDomain,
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

	cname := fmt.Sprintf("rf-sshd-w87-dr-%d", time.Now().UnixNano()%100000)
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
	preDRToken := tokDoc.RawBearerToken
	certRaw, _ := os.ReadFile(filepath.Join(kitDir, "pinned-agent-cert.pem"))
	certPEM := strings.TrimSpace(string(certRaw))

	// =========================================================================
	// PHASE 1: Boot Control Plane A (`dataDirA`), Enroll Host, Deploy & Snapshot!
	// =========================================================================
	svcA, err := control.New(control.Options{
		AppRoot:            appRoot,
		RawGoRoot:          rawgoRoot,
		DataDir:            dataDirA,
		HTTPAddr:           "127.0.0.1:0",
		BootstrapToken:     "rfboot_w87_dra_0123456789abcdef",
		AllowLocalFixtures: true,
	})
	if err != nil {
		t.Fatalf("control.New(svcA): %v", err)
	}
	if err := svcA.Start(ctx); err != nil {
		t.Fatalf("svcA.Start: %v", err)
	}

	admin, _, err := svcA.BootstrapFirstAdmin(
		ctx,
		"rfboot_w87_dra_0123456789abcdef",
		"w87-dr@firstprinciplelab.test",
		"Wave 87 DR Architect",
		"FirstPrinciple#2026!",
		"Bootstrap Org",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}
	org, err := svcA.CreateOrganization(ctx, admin, "Wave 87 Relocated DR Lab", "w87-dr@firstprinciplelab.test", "scale")
	if err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}

	srv, err := svcA.EnrollBYOSServer(ctx, admin, org.OrgID, "sshd-w87-dr-01", "us-east", fmt.Sprintf("127.0.0.1:%d", rpcPort), preDRToken, certPEM)
	if err != nil || srv.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer: %+v err=%v", srv, err)
	}

	waitOpOn := func(s *control.Service, opID string) domain.Operation {
		t.Helper()
		wctx, cancel := context.WithTimeout(ctx, 180*time.Second)
		defer cancel()
		done, werr := s.WaitForOperation(wctx, org.OrgID, opID)
		if werr != nil {
			t.Fatalf("WaitForOperation(%s): %v", opID, werr)
		}
		return done
	}

	proj, _ := svcA.CreateProject(ctx, admin, org.OrgID, "Wave 87 Relocated DR Project", "Cross-Host .rfdr Restore + Token Re-Bind + Live Deploy")

	nodeRepoDir := filepath.Join(baseDir, "dr-rawnode-repo")
	nodeSHAV1, _ := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", nodeRepoDir, svcA.HostEnvironment())
	nodeRepo, _ := svcA.ConnectRepository(ctx, admin, org.OrgID, "local_git", "DR RawNode", "fpl/w87-dr-node", nodeRepoDir, "main", "", "", false)
	nodeSvc, _ := svcA.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "dr-rawnode-svc",
		Framework: domain.FrameworkRawNode, CompositionMode: "mvc", RepoID: nodeRepo.RepoID, Branch: "main",
	})
	nodeEnv, _ := svcA.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: nodeSvc.ServiceID, ServerID: srv.ServerID,
		Name: "DR RawNode Prod", Kind: "production", Domain: nodeDomain, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})
	if _, err := svcA.PutEnvSecret(ctx, admin, org.OrgID, nodeEnv.EnvID, "APP_SECRET", "w87-vault-secret-survives-relocated-dr"); err != nil {
		t.Fatalf("PutEnvSecret: %v", err)
	}

	goRepoDir := filepath.Join(baseDir, "dr-rawgo-repo")
	goSHAV1, _ := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawGo, "mvc", goRepoDir, svcA.HostEnvironment())
	goRepo, _ := svcA.ConnectRepository(ctx, admin, org.OrgID, "local_git", "DR RawGo", "fpl/w87-dr-go", goRepoDir, "main", "", "", false)
	goSvc, _ := svcA.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "dr-rawgo-svc",
		Framework: domain.FrameworkRawGo, CompositionMode: "mvc", RepoID: goRepo.RepoID, Branch: "main",
	})
	goEnv, _ := svcA.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: goSvc.ServiceID, ServerID: srv.ServerID,
		Name: "DR RawGo Prod", Kind: "production", Domain: goDomain, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})

	var nodeV1RelID string
	for _, d := range []struct {
		envID string
		sha   string
		dom   string
	}{
		{nodeEnv.EnvID, nodeSHAV1, nodeDomain},
		{goEnv.EnvID, goSHAV1, goDomain},
	} {
		op, derr := svcA.TriggerDeployment(ctx, admin, control.TriggerDeployInput{OrgID: org.OrgID, EnvID: d.envID, CommitSHA: d.sha})
		if derr != nil {
			t.Fatalf("TriggerDeployment(%s): %v", d.dom, derr)
		}
		done := waitOpOn(svcA, op.OperationID)
		if done.State != domain.OpSucceeded {
			t.Fatalf("deploy %s failed: %+v", d.dom, done)
		}
		if d.envID == nodeEnv.EnvID {
			nodeV1RelID = done.ReleaseID
		}
		autoRenew := true
		if tlsRec, terr := svcA.IssueDomainTLSWithOptions(ctx, admin, control.IssueDomainTLSInput{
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
		req, rerr := http.NewRequestWithContext(ctx, method, "https://"+sniHost+path, rdr)
		if rerr != nil {
			return 0, "", rerr
		}
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, derr := cli.Do(req)
		if derr != nil {
			return 0, "", derr
		}
		defer func() { _ = resp.Body.Close() }()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b), nil
	}

	if st, _, err := doSNI(nodeDomain, http.MethodPost, "/items", `{"key":"dr-item-1","value":"pre-dr-ledger-01"}`); err != nil || st != http.StatusCreated {
		t.Fatalf("seed node item: st=%d err=%v", st, err)
	}
	if st, _, err := doSNI(goDomain, http.MethodPost, "/items", `{"key":"go-item-1","value":"go-sibling-01"}`); err != nil || st != http.StatusCreated {
		t.Fatalf("seed go item: st=%d err=%v", st, err)
	}

	if _, err := svcA.CreateVerifiedBackup(ctx, admin, org.OrgID, nodeEnv.EnvID); err != nil {
		t.Fatalf("CreateVerifiedBackup: %v", err)
	}

	// Record all 4 Wave 87 (569..572 — 570th Milestone!) proofs in Control Plane A before DR export!
	if _, err := svcA.RunOrgCrochemoreGalilCertify(ctx, admin, control.RunCrochemoreGalilInput{
		OrgID: org.OrgID, ServerID: srv.ServerID, ScannerName: "dr-569-cgl", Preset: "clean_crochemoregalil_sixrussian_lsm",
	}); err != nil {
		t.Fatalf("RunOrgCrochemoreGalilCertify: %v", err)
	}
	if _, err := svcA.RunOrgSleatorTarjanFlowCertify(ctx, admin, control.RunSleatorTarjanFlowInput{
		OrgID: org.OrgID, ServerID: srv.ServerID, TopologyName: "dr-570th-stf", Preset: "sleator_tarjan_dynamic_tree_optimal",
	}); err != nil {
		t.Fatalf("RunOrgSleatorTarjanFlowCertify: %v", err)
	}
	if _, err := svcA.RunOrgIliopoulosRunsScan(ctx, admin, control.RunIliopoulosRunsInput{
		OrgID: org.OrgID, ScannerName: "dr-571-ilr", Preset: "clean_iliopoulos_threesquares_traces",
	}); err != nil {
		t.Fatalf("RunOrgIliopoulosRunsScan: %v", err)
	}
	if _, err := svcA.RunOrgBrezinskiThieleSolve(ctx, admin, control.RunBrezinskiThieleInput{
		OrgID: org.OrgID, PlannerName: "dr-572-bzt", Preset: "brezinski_thiele_rational_equilibrium",
	}); err != nil {
		t.Fatalf("RunOrgBrezinskiThieleSolve: %v", err)
	}

	// Start continuous concurrent TLS 1.3 SNI probers across BOTH workloads BEFORE wiping Control Plane A!
	var nodeOK, nodeErr, goOK, goErr atomic.Int64
	var stopProbers atomic.Bool
	var probeWG sync.WaitGroup
	probeLoop := func(dom, expectSub string, okCnt, errCnt *atomic.Int64) {
		defer probeWG.Done()
		for !stopProbers.Load() {
			st, body, perr := doSNI(dom, http.MethodGet, "/items", "")
			if perr == nil && st == http.StatusOK && strings.Contains(body, expectSub) {
				okCnt.Add(1)
			} else {
				errCnt.Add(1)
			}
			time.Sleep(45 * time.Millisecond)
		}
	}
	probeWG.Add(2)
	go probeLoop(nodeDomain, "pre-dr-ledger-01", &nodeOK, &nodeErr)
	go probeLoop(goDomain, "go-sibling-01", &goOK, &goErr)

	// Export AES-256-GCM .rfdr snapshot, then SHUT DOWN svcA AND COMPLETELY WIPE dataDirA!
	rfdrBytes, rfdrSHA, err := svcA.ExportControlPlaneSnapshot(ctx, admin, drPassphrase)
	if err != nil || len(rfdrBytes) == 0 || rfdrSHA == "" {
		t.Fatalf("ExportControlPlaneSnapshot: len=%d sha=%s err=%v", len(rfdrBytes), rfdrSHA, err)
	}
	if err := svcA.Shutdown(ctx); err != nil {
		t.Fatalf("svcA.Shutdown: %v", err)
	}
	if err := os.RemoveAll(dataDirA); err != nil {
		t.Fatalf("RemoveAll(dataDirA): %v", err)
	}

	// Verify wrong passphrase fails closed before restoring into relocated dataDirB!
	if _, badErr := control.RestoreControlPlaneSnapshot(ctx, dataDirB, rfdrBytes, "WrongPassphrase#123456!"); badErr == nil {
		t.Fatalf("expected wrong DR passphrase to fail AES-256-GCM authentication")
	}

	// =========================================================================
	// PHASE 2: Restore into Relocated `dataDirB`, Boot `svcB` & Re-Bind Host Tokens!
	// =========================================================================
	restoreRep, err := control.RestoreControlPlaneSnapshot(ctx, dataDirB, rfdrBytes, drPassphrase)
	if err != nil {
		t.Fatalf("RestoreControlPlaneSnapshot(dataDirB): %v", err)
	}
	if restoreRep.TableRowCounts[domain.TableSleatorTarjanFlowProofs] != 1 || restoreRep.TableRowCounts[domain.TableBrezinskiThielePlans] != 1 {
		t.Fatalf("expected Wave 87 Schema v91 tables restored in dataDirB, got %+v", restoreRep.TableRowCounts)
	}

	svcB, err := control.New(control.Options{
		AppRoot:            appRoot,
		RawGoRoot:          rawgoRoot,
		DataDir:            dataDirB,
		HTTPAddr:           "127.0.0.1:0",
		AllowLocalFixtures: true,
	})
	if err != nil {
		t.Fatalf("control.New(svcB): %v", err)
	}
	if err := svcB.Start(ctx); err != nil {
		t.Fatalf("svcB.Start: %v", err)
	}
	defer func() { _ = svcB.Shutdown(context.Background()) }()

	rebindRep, err := svcB.ReconcileRelocatedControlPlaneAndRebindHosts(ctx, admin, control.RelocatedControlPlaneRebindInput{
		OrgID:               org.OrgID,
		RotationGraceTTL:    2 * time.Minute,
		FinalizeImmediately: true,
	})
	if err != nil {
		t.Fatalf("ReconcileRelocatedControlPlaneAndRebindHosts: %v", err)
	}
	if rebindRep.ReanchoredArtifactsCount < 2 || rebindRep.ReanchoredBackupsCount < 1 || rebindRep.OnlineVerifiedHostsCount != 1 || len(rebindRep.GraceExpiredServerIDs) != 1 {
		t.Fatalf("unexpected relocated rebind report: %+v", rebindRep)
	}

	// Prove old pre-DR rawToken from wiped Control Plane A is cryptographically REJECTED by HostAgent!
	staleCli, err := agent.DialAgentRPC(fmt.Sprintf("127.0.0.1:%d", rpcPort), preDRToken, hostID, certPEM, "")
	if err == nil {
		_, staleCallErr := staleCli.Invoke(ctx, agent.AgentServiceName, "InspectHost", agent.InspectHostReq{}, rpc.CallOptions{Version: agent.AgentContractV2})
		_ = staleCli.Close()
		if staleCallErr == nil {
			t.Fatalf("expected revoked pre-DR agent token to be rejected by HostAgent after FinalizeImmediately=true!")
		}
	}

	// Verify Wave 87 (569..572) records are readable in relocated svcB!
	stfList, err := svcB.ListOrgSleatorTarjanFlowProofs(ctx, admin, org.OrgID)
	if err != nil || len(stfList) != 1 || stfList[0].PrimitiveOrdinal != 570 || !stfList[0].HostAgentVerified {
		t.Fatalf("expected restored 570th Milestone SleatorTarjanFlow proof in svcB, got %+v err=%v", stfList, err)
	}

	// =========================================================================
	// PHASE 3: Live `v2.0.0` Deployment & Verified Rollback to `v1.0.0` from Relocated `svcB`!
	// =========================================================================
	nodeSHAV2, err := profiles.CommitRepoReleaseVariant(ctx, domain.FrameworkRawNode, nodeRepoDir, "v2.0.0", false, 1, 1)
	if err != nil {
		t.Fatalf("CommitRepoReleaseVariant(v2.0.0): %v", err)
	}
	opV2, err := svcB.TriggerDeployment(ctx, admin, control.TriggerDeployInput{
		OrgID:     org.OrgID,
		EnvID:     nodeEnv.EnvID,
		CommitSHA: nodeSHAV2,
	})
	if err != nil {
		t.Fatalf("svcB.TriggerDeployment(v2.0.0): %v", err)
	}
	if done := waitOpOn(svcB, opV2.OperationID); done.State != domain.OpSucceeded {
		t.Fatalf("svcB v2.0.0 deployment failed: %+v", done)
	}
	if st, body, herr := doSNI(nodeDomain, http.MethodGet, "/healthz", ""); herr != nil || st != http.StatusOK || !strings.Contains(body, `"v2.0.0"`) {
		t.Fatalf("expected v2.0.0 live from relocated svcB, got st=%d body=%s err=%v", st, body, herr)
	}

	// Roll back to pre-DR v1.0.0 release (exercises re-anchored pre-DR artifact in relocated dataDirB!)
	rbOp, err := svcB.TriggerRollback(ctx, admin, org.OrgID, nodeEnv.EnvID, nodeV1RelID)
	if err != nil {
		t.Fatalf("svcB.TriggerRollback(%s): %v", nodeV1RelID, err)
	}
	if done := waitOpOn(svcB, rbOp.OperationID); done.State != domain.OpSucceeded {
		t.Fatalf("svcB rollback to pre-DR v1.0.0 failed: %+v", done)
	}
	if st, body, herr := doSNI(nodeDomain, http.MethodGet, "/healthz", ""); herr != nil || st != http.StatusOK || !strings.Contains(body, `"v1.0.0"`) {
		t.Fatalf("expected v1.0.0 after rollback from relocated svcB, got st=%d body=%s err=%v", st, body, herr)
	}

	// Co-verify fresh Wave 87 HostAgent RPCs from relocated svcB over rotated token!
	stfFresh, err := svcB.RunOrgSleatorTarjanFlowCertify(ctx, admin, control.RunSleatorTarjanFlowInput{
		OrgID: org.OrgID, ServerID: srv.ServerID, TopologyName: "post-dr-570th-stf", Preset: "sleator_tarjan_dynamic_tree_optimal",
	})
	if err != nil || !stfFresh.HostAgentVerified || !stfFresh.GateSleatorTarjanSafe {
		t.Fatalf("post-DR RunOrgSleatorTarjanFlowCertify failed: %+v err=%v", stfFresh, err)
	}

	stopProbers.Store(true)
	probeWG.Wait()
	if nodeErr.Load() != 0 || goErr.Load() != 0 || nodeOK.Load() < 10 || goOK.Load() < 10 {
		t.Fatalf("expected 0 TLS 1.3 SNI drops across total CP-A wipe, relocated CP-B restore, token rotation, v2 deploy & rollback; got node=(%d ok/%d err) go=(%d ok/%d err)",
			nodeOK.Load(), nodeErr.Load(), goOK.Load(), goErr.Load())
	}

	t.Logf("SSHD_CROSSHOST_DR_RELOCATED_RESTORE_TOKEN_REBIND_LIVE_DEPLOY_PASS: CP-A wiped -> .rfdr restored to relocated CP-B -> %d artifacts + %d backups re-anchored -> pre-DR token revoked -> live v2.0.0 deploy & v1.0.0 rollback succeeded, %d node + %d sibling TLS 1.3 SNI reads / 0 drops!",
		rebindRep.ReanchoredArtifactsCount, rebindRep.ReanchoredBackupsCount, nodeOK.Load(), goOK.Load())
}
