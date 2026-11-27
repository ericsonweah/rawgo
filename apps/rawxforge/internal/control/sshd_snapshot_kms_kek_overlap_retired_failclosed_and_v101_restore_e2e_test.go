package control_test

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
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

// TestDisposableSSHDSnapshotKMSWrappingKeyOverlapRetiredFailClosedAndSchemaV101RestoreE2E
// proves zero-downtime control-plane `.rfdr` snapshot KMS wrapping-key (KEK) overlap rotation,
// retired-KEK fail-closed enforcement, and clean-room SQLite Schema v101 disaster-recovery
// restoration driving live OpenSSH workload rollouts:
//  1. Enrolls a disposable linux/amd64 OpenSSH container (`rf-sshd-vps:local`), deploys live
//     co-tenant `NexosJs` + `RawNode` `v1.0.0` behind RFC 8555 `http-01` ACME TLS 1.3 SNI,
//     populates all 4 Wave 97 Schema v101 proof/scan/plan tables (`609..612`), and starts
//     continuous concurrent TLS 1.3 SNI probers (`0` drops across the entire test!).
//  2. Initializes KEK `kek-v1`, exports `.rfdr` snapshot `snapV1` (`SchemaVersion == 101`),
//     begins KEK overlap (`kek-v1` + `kek-v2`), re-wraps `snapV1 -> snapV2` (`InnerSHA256Preserved == true`,
//     `KeyGeneration == 2`), and proves BOTH `snapV1` and `snapV2` pass `POST /api/v1/platform/snapshot-kek/verify`.
//  3. Finalizes KEK rotation (`POST /api/v1/platform/snapshot-kek/rotate-finalize` retiring `kek-v1`),
//     proves retired `snapV1` fails closed (`401 Unauthorized`) AND 1-byte tampered `snapV2` fails closed
//     (`401 Unauthorized`), while untampered `snapV2` restores cleanly via `RestoreSnapshotWithKEKRing`.
//  4. Shuts down the primary control plane (while OpenSSH edge traffic stays 100% uninterrupted!),
//     boots a fresh `svcRestored` on the restored Schema v101 directory, verifies all Wave 97 records
//     survived intact, and rolls out live `NexosJs` `v2.0.0` + `RawNode` `v2.0.0` onto the OpenSSH host!
func TestDisposableSSHDSnapshotKMSWrappingKeyOverlapRetiredFailClosedAndSchemaV101RestoreE2E(t *testing.T) {
	for _, bin := range []string{"docker", "ssh-keygen", "ssh", "python3", "git"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s not installed; skipping Snapshot KMS KEK Overlap & Schema v101 Restore E2E", bin)
		}
	}
	if err := exec.Command("docker", "image", "inspect", "rf-sshd-vps:local").Run(); err != nil {
		t.Skip("rf-sshd-vps:local image not present; skipping Snapshot KMS KEK Overlap & Schema v101 Restore E2E")
	}

	ctx := context.Background()
	baseDir := t.TempDir()
	primaryDataDir := filepath.Join(baseDir, "w97-kek-primary-cp")
	restoredDataDir := filepath.Join(baseDir, "w97-kek-restored-cp")
	kitDir := filepath.Join(baseDir, "w97-kek-kit")

	appRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve appRoot: %v", err)
	}
	rawgoRoot, err := filepath.Abs(filepath.Join(appRoot, "..", ".."))
	if err != nil {
		t.Fatalf("resolve rawgoRoot: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-w97-kek-cli")
	buildCmd := exec.CommandContext(ctx, "go", "build", "-o", cliBin, "./cmd/rawxforge")
	buildCmd.Dir = appRoot
	if out, berr := buildCmd.CombinedOutput(); berr != nil {
		t.Fatalf("go build rawxforge CLI: %v\n%s", berr, string(out))
	}

	const (
		nexosDomain    = "kekdr-nexos.wave97.pilot.internal"
		nodeDomain     = "kekdr-node.wave97.pilot.internal"
		hostID         = "srv_sshd_w97_kek_01"
		agentBinOnHost = "/var/lib/rawxforge/bin/rawxforge-agent"
	)

	if out, err := exec.CommandContext(ctx, cliBin,
		"pilot-kit",
		"--app-root", appRoot,
		"--data-dir", primaryDataDir,
		"--out", kitDir,
		"--server-id", hostID,
		"--name", "sshd-w97-kek-01",
		"--arch", "amd64",
		"--pilot-domain", nexosDomain,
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

	sshPort := reserveFreeLocalTCPPort(t)
	rpcPort := reserveFreeLocalTCPPort(t)
	httpPort := reserveFreeLocalTCPPort(t)
	httpsPort := reserveFreeLocalTCPPort(t)
	cname := fmt.Sprintf("rf-sshd-w97-kek-%d", time.Now().UnixNano()%100000)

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
	for time.Now().Before(time.Now().Add(20 * time.Second)) {
		if c, derr := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", sshPort), 500*time.Millisecond); derr == nil {
			_ = c.SetReadDeadline(time.Now().Add(800 * time.Millisecond))
			var banner [16]byte
			n, _ := c.Read(banner[:])
			_ = c.Close()
			if n >= 4 && strings.HasPrefix(string(banner[:n]), "SSH-") {
				break
			}
		}
		time.Sleep(150 * time.Millisecond)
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
		DataDir:            primaryDataDir,
		HTTPAddr:           "127.0.0.1:0",
		BootstrapToken:     "rfboot_w97_kek_0123456789abcdef",
		AllowLocalFixtures: true,
	})
	if err != nil {
		t.Fatalf("control.New(primary): %v", err)
	}
	if err := svc.Start(ctx); err != nil {
		t.Fatalf("svc.Start(primary): %v", err)
	}
	primaryRunning := true
	defer func() {
		if primaryRunning {
			_ = svc.Shutdown(context.Background())
		}
	}()

	admin, _, err := svc.BootstrapFirstAdmin(ctx, "rfboot_w97_kek_0123456789abcdef", "w97-kek@firstprinciplelab.test", "Wave 97 KEK Architect", "FirstPrinciple#2026!", "Bootstrap Org")
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}
	org, err := svc.CreateOrganization(ctx, admin, "Wave 97 Snapshot KEK Overlap Lab", "w97-kek@firstprinciplelab.test", "scale")
	if err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}
	_, apiToken, err := svc.MintAPIToken(ctx, admin, org.OrgID, "w97-kek-api", domain.RoleAdmin, 7)
	if err != nil {
		t.Fatalf("MintAPIToken: %v", err)
	}

	srv, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "sshd-w97-kek-01", "us-east", fmt.Sprintf("127.0.0.1:%d", rpcPort), tokDoc.RawBearerToken, strings.TrimSpace(string(certRaw)))
	if err != nil || srv.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer: %+v err=%v", srv, err)
	}

	proj, _ := svc.CreateProject(ctx, admin, org.OrgID, "Wave 97 KEK DR Project", "KMS KEK Overlap & Clean-Room Schema v101 Restore")

	nexosRepoDir := filepath.Join(baseDir, "kek-nexos-repo")
	nexosV1, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkNexosJS, "enterprise", nexosRepoDir, svc.HostEnvironment())
	if err != nil {
		t.Fatalf("MaterializeRepresentativeRepo(NexosJS): %v", err)
	}
	nexosRepo, _ := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", "KEK Nexos Repo", "fpl/w97-kek-nexos", nexosRepoDir, "main", "", "", false)
	nexosSvc, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "kek-nexos-svc",
		Framework: domain.FrameworkNexosJS, CompositionMode: "enterprise", RepoID: nexosRepo.RepoID, Branch: "main",
	})

	nodeRepoDir := filepath.Join(baseDir, "kek-node-repo")
	nodeV1, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", nodeRepoDir, svc.HostEnvironment())
	if err != nil {
		t.Fatalf("MaterializeRepresentativeRepo(RawNode): %v", err)
	}
	nodeRepo, _ := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", "KEK RawNode Repo", "fpl/w97-kek-node", nodeRepoDir, "main", "", "", false)
	nodeSvc, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "kek-node-svc",
		Framework: domain.FrameworkRawNode, CompositionMode: "mvc", RepoID: nodeRepo.RepoID, Branch: "main",
	})

	nexosEnv, _ := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: nexosSvc.ServiceID, ServerID: srv.ServerID,
		Name: "KEK Nexos Prod", Kind: "production", Domain: nexosDomain, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})
	nodeEnv, _ := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: nodeSvc.ServiceID, ServerID: srv.ServerID,
		Name: "KEK RawNode Prod", Kind: "production", Domain: nodeDomain, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})

	_, _ = svc.PutEnvSecret(ctx, admin, org.OrgID, nexosEnv.EnvID, "APP_SECRET", "vault_w97_kek_nexos")
	_, _ = svc.PutEnvSecret(ctx, admin, org.OrgID, nodeEnv.EnvID, "APP_SECRET", "vault_w97_kek_node")

	for _, dep := range []struct {
		env domain.Environment
		sha string
	}{
		{nexosEnv, nexosV1},
		{nodeEnv, nodeV1},
	} {
		op, derr := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{
			OrgID: org.OrgID, EnvID: dep.env.EnvID, CommitSHA: dep.sha,
		})
		if derr != nil {
			t.Fatalf("TriggerDeployment(%s): %v", dep.env.Name, derr)
		}
		wctx, cancel := context.WithTimeout(ctx, 240*time.Second)
		done, werr := svc.WaitForOperation(wctx, org.OrgID, op.OperationID)
		cancel()
		if werr != nil || done.State != domain.OpSucceeded {
			t.Fatalf("deploy v1 failed (%s): %+v err=%v", dep.env.Name, done, werr)
		}
		auto := true
		if _, terr := svc.IssueDomainTLSWithOptions(ctx, admin, control.IssueDomainTLSInput{
			OrgID: org.OrgID, EnvID: dep.env.EnvID, Domain: dep.env.Domain,
			IssuerMode: "acme_local_ca", ChallengeType: "http-01", ContactEmail: "ops@firstprinciplelab.test", AutoRenew: &auto,
		}); terr != nil {
			t.Fatalf("IssueDomainTLS(%s): %v", dep.env.Name, terr)
		}
	}

	// Populate all 4 Wave 97 Schema v101 tables (609..612) prior to snapshot export!
	if byRec, err := svc.RunOrgBaezaYatesGonnetCertify(ctx, admin, control.RunBaezaYatesGonnetInput{
		OrgID: org.OrgID, ServerID: srv.ServerID, ScannerName: "kek-609-byg", Preset: "clean_baezayates_shiftor_bitap",
	}); err != nil || !byRec.HostAgentVerified {
		t.Fatalf("RunOrgBaezaYatesGonnetCertify: %+v err=%v", byRec, err)
	}
	if btRec, err := svc.RunOrgBarahonaTardosCertify(ctx, admin, control.RunBarahonaTardosInput{
		OrgID: org.OrgID, ServerID: srv.ServerID, TopologyName: "kek-610-bt", Preset: "clean_barahonatardos_optimal",
	}); err != nil || !btRec.HostAgentVerified {
		t.Fatalf("RunOrgBarahonaTardosCertify: %+v err=%v", btRec, err)
	}
	if mlRec, err := svc.RunOrgMainLorentzMaxScan(ctx, admin, control.RunMainLorentzMaxInput{
		OrgID: org.OrgID, ScannerName: "kek-611-mlm", Preset: "clean_mainlorentz_run_free",
	}); err != nil || !mlRec.GateMainLorentzMaxSafe {
		t.Fatalf("RunOrgMainLorentzMaxScan: %+v err=%v", mlRec, err)
	}
	if dlRec, err := svc.RunOrgDrummondLevinSolve(ctx, admin, control.RunDrummondLevinInput{
		OrgID: org.OrgID, PlannerName: "kek-612-drl", Preset: "drummond_levin_equilibrium",
	}); err != nil || !dlRec.SchemaV101Ready {
		t.Fatalf("RunOrgDrummondLevinSolve: %+v err=%v", dlRec, err)
	}

	rootPool := x509.NewCertPool()
	rootPool.AddCert(svc.ActiveACMERootCertificate())
	sniClient := func(sniDomain string) *http.Client {
		return &http.Client{
			Timeout: 10 * time.Second,
			Transport: &http.Transport{
				TLSClientConfig: &tls.Config{
					MinVersion: tls.VersionTLS13,
					MaxVersion: tls.VersionTLS13,
					ServerName: sniDomain,
					RootCAs:    rootPool,
				},
				DialContext: func(dctx context.Context, network, _ string) (net.Conn, error) {
					var d net.Dialer
					return d.DialContext(dctx, network, fmt.Sprintf("127.0.0.1:%d", httpsPort))
				},
			},
		}
	}

	var nexosReads, nodeReads, totalDrops atomic.Int64
	stopProbe := make(chan struct{})
	var probeWG sync.WaitGroup
	probeWG.Add(2)

	startProber := func(dom string, counter *atomic.Int64) {
		defer probeWG.Done()
		cli := sniClient(dom)
		defer cli.CloseIdleConnections()
		for {
			select {
			case <-stopProbe:
				return
			default:
			}
			resp, rErr := cli.Get("https://" + dom + "/healthz")
			if rErr != nil || resp.StatusCode != http.StatusOK {
				code := 0
				if resp != nil {
					code = resp.StatusCode
					_, _ = io.Copy(io.Discard, resp.Body)
					_ = resp.Body.Close()
				}
				t.Logf("TLS 1.3 SNI probe drop on %s: status=%d err=%v", dom, code, rErr)
				totalDrops.Add(1)
			} else {
				_, _ = io.Copy(io.Discard, resp.Body)
				_ = resp.Body.Close()
				counter.Add(1)
			}
			time.Sleep(25 * time.Millisecond)
		}
	}
	go startProber(nexosDomain, &nexosReads)
	go startProber(nodeDomain, &nodeReads)

	callJSON := func(path string, payload any, wantStatus int) []byte {
		t.Helper()
		var body io.Reader
		if payload != nil {
			b, _ := json.Marshal(payload)
			body = bytes.NewReader(b)
		}
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+svc.Addr()+path, body)
		req.Header.Set("Authorization", "Bearer "+apiToken)
		req.Header.Set("Content-Type", "application/json")
		resp, dErr := http.DefaultClient.Do(req)
		if dErr != nil {
			t.Fatalf("POST %s: %v", path, dErr)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != wantStatus {
			t.Fatalf("POST %s got status=%d want=%d body=%s", path, resp.StatusCode, wantStatus, string(raw))
		}
		return raw
	}

	// Step 1: Initialize KEK-v1 and export Schema v101 snapshot (`snapV1`)!
	const passKEKV1 = "Wave97#KMSWrappingKeyV1_612th!"
	const passKEKV2 = "Wave97#KMSWrappingKeyV2_612th!"

	callJSON("/api/v1/platform/snapshot-kek/init", map[string]any{
		"key_id":     "kek-v1",
		"passphrase": passKEKV1,
	}, http.StatusOK)

	snapV1, exportRep, err := svc.ExportControlPlaneSnapshotWithActiveKEK(ctx, admin)
	if err != nil || exportRep.SchemaVersion != 101 || exportRep.MatchedKeyID != "kek-v1" {
		t.Fatalf("ExportControlPlaneSnapshotWithActiveKEK: %+v err=%v", exportRep, err)
	}

	// Step 2: Begin KEK overlap (`kek-v2` active + `kek-v1` grace), re-wrap `snapV1 -> snapV2`, and verify BOTH!
	var overlapRep domain.SnapshotKEKRingStatusReport
	_ = json.Unmarshal(callJSON("/api/v1/platform/snapshot-kek/rotate-begin", map[string]any{
		"new_key_id":     "kek-v2",
		"new_passphrase": passKEKV2,
	}, http.StatusOK), &overlapRep)
	if !overlapRep.OverlapActive || overlapRep.ActiveKeyID != "kek-v2" || overlapRep.PreviousKeyID != "kek-v1" {
		t.Fatalf("unexpected KEK overlap state: %+v", overlapRep)
	}

	var rewrapDoc struct {
		Status         domain.SnapshotKEKRingStatusReport `json:"status"`
		SnapshotBase64 string                             `json:"snapshot_base64"`
	}
	_ = json.Unmarshal(callJSON("/api/v1/platform/snapshot-kek/rewrap", map[string]any{
		"snapshot_base64": base64.StdEncoding.EncodeToString(snapV1),
	}, http.StatusOK), &rewrapDoc)
	if !rewrapDoc.Status.InnerSHA256Preserved || rewrapDoc.Status.KeyGeneration != 2 || rewrapDoc.Status.SchemaVersion != 101 {
		t.Fatalf("unexpected KEK rewrap status: %+v", rewrapDoc.Status)
	}
	snapV2, _ := base64.StdEncoding.DecodeString(rewrapDoc.SnapshotBase64)

	// Both snapV1 (kek-v1) and snapV2 (kek-v2) MUST pass KEK-ring verification during overlap grace!
	var verV1, verV2 domain.SnapshotKEKRingStatusReport
	_ = json.Unmarshal(callJSON("/api/v1/platform/snapshot-kek/verify", map[string]any{
		"snapshot_base64": base64.StdEncoding.EncodeToString(snapV1),
	}, http.StatusOK), &verV1)
	_ = json.Unmarshal(callJSON("/api/v1/platform/snapshot-kek/verify", map[string]any{
		"snapshot_base64": base64.StdEncoding.EncodeToString(snapV2),
	}, http.StatusOK), &verV2)
	if verV1.MatchedKeyID != "kek-v1" || verV2.MatchedKeyID != "kek-v2" {
		t.Fatalf("expected kek-v1 and kek-v2 both accepted during overlap, got v1=%+v v2=%+v", verV1, verV2)
	}

	// Step 3: Finalize KEK rotation (retire `kek-v1`) -> prove `snapV1` AND tampered `snapV2` BOTH fail closed (401)!
	var finRep domain.SnapshotKEKRingStatusReport
	_ = json.Unmarshal(callJSON("/api/v1/platform/snapshot-kek/rotate-finalize", map[string]any{}, http.StatusOK), &finRep)
	if finRep.OverlapActive || finRep.Verdict != "SNAPSHOT_PREVIOUS_KEK_RETIRED" {
		t.Fatalf("unexpected KEK finalize report: %+v", finRep)
	}

	callJSON("/api/v1/platform/snapshot-kek/verify", map[string]any{
		"snapshot_base64": base64.StdEncoding.EncodeToString(snapV1),
	}, http.StatusUnauthorized)

	tamperedV2 := append([]byte(nil), snapV2...)
	tamperedV2[len(tamperedV2)-1] ^= 0xff
	callJSON("/api/v1/platform/snapshot-kek/verify", map[string]any{
		"snapshot_base64": base64.StdEncoding.EncodeToString(tamperedV2),
	}, http.StatusUnauthorized)

	// Step 4: Restore untampered `snapV2` via KEK ring into clean-room `restoredDataDir`!
	drRep, kekResRep, err := svc.RestoreSnapshotWithKEKRing(ctx, admin, restoredDataDir, snapV2)
	if err != nil || kekResRep.MatchedKeyID != "kek-v2" || kekResRep.SchemaVersion != 101 {
		t.Fatalf("RestoreSnapshotWithKEKRing: dr=%+v kek=%+v err=%v", drRep, kekResRep, err)
	}
	for _, tbl := range []string{
		domain.TableBaezaYatesGonnetProofs,
		domain.TableBarahonaTardosProofs,
		domain.TableMainLorentzMaxScans,
		domain.TableDrummondLevinPlans,
	} {
		if drRep.TableRowCounts[tbl] != 1 {
			t.Fatalf("expected 1 restored row in %s, got %+v", tbl, drRep.TableRowCounts)
		}
	}

	// Shut down primary control plane (OpenSSH edge workloads continue serving TLS 1.3 SNI uninterrupted!)
	if err := svc.Shutdown(ctx); err != nil {
		t.Fatalf("svc.Shutdown(primary): %v", err)
	}
	primaryRunning = false

	// Boot clean-room restored control plane from restoredDataDir & roll out NexosJs v2.0.0 + RawNode v2.0.0!
	svcRestored, err := control.New(control.Options{
		AppRoot:            appRoot,
		RawGoRoot:          rawgoRoot,
		DataDir:            restoredDataDir,
		HTTPAddr:           "127.0.0.1:0",
		AllowLocalFixtures: true,
	})
	if err != nil {
		t.Fatalf("control.New(restored): %v", err)
	}
	if err := svcRestored.Start(ctx); err != nil {
		t.Fatalf("svcRestored.Start: %v", err)
	}
	defer func() { _ = svcRestored.Shutdown(context.Background()) }()

	restoredAdmin, _, err := svcRestored.AuthenticatePassword(ctx, "w97-kek@firstprinciplelab.test", "FirstPrinciple#2026!")
	if err != nil {
		t.Fatalf("AuthenticatePassword(restored): %v", err)
	}

	if items, err := svcRestored.ListOrgDrummondLevinPlans(ctx, restoredAdmin, org.OrgID); err != nil || len(items) != 1 || !items[0].SchemaV101Ready {
		t.Fatalf("expected restored DrummondLevin Schema v101 plan, got %+v err=%v", items, err)
	}

	nexosV2, err := profiles.CommitRepoReleaseVariant(ctx, domain.FrameworkNexosJS, nexosRepoDir, "v2.0.0", false, 0, 0)
	if err != nil {
		t.Fatalf("CommitRepoReleaseVariant(NexosJS v2.0.0): %v", err)
	}
	nodeV2, err := profiles.CommitRepoReleaseVariant(ctx, domain.FrameworkRawNode, nodeRepoDir, "v2.0.0", false, 0, 0)
	if err != nil {
		t.Fatalf("CommitRepoReleaseVariant(RawNode v2.0.0): %v", err)
	}

	for _, up := range []struct {
		env domain.Environment
		sha string
	}{
		{nexosEnv, nexosV2},
		{nodeEnv, nodeV2},
	} {
		op, derr := svcRestored.TriggerDeployment(ctx, restoredAdmin, control.TriggerDeployInput{
			OrgID: org.OrgID, EnvID: up.env.EnvID, CommitSHA: up.sha,
		})
		if derr != nil {
			t.Fatalf("svcRestored.TriggerDeployment(%s v2): %v", up.env.Name, derr)
		}
		wctx, cancel := context.WithTimeout(ctx, 240*time.Second)
		done, werr := svcRestored.WaitForOperation(wctx, org.OrgID, op.OperationID)
		cancel()
		if werr != nil || done.State != domain.OpSucceeded {
			t.Fatalf("restored v2 deploy failed (%s): %+v err=%v", up.env.Name, done, werr)
		}
	}

	for _, dom := range []string{nexosDomain, nodeDomain} {
		vCli := sniClient(dom)
		resp, rErr := vCli.Get("https://" + dom + "/version")
		if rErr != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("GET https://%s/version failed: %v", dom, rErr)
		}
		raw, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		vCli.CloseIdleConnections()
		if !strings.Contains(string(raw), `"v2.0.0"`) {
			t.Fatalf("expected v2.0.0 on %s after clean-room Schema v101 restore rollout, got %s", dom, string(raw))
		}
	}

	close(stopProbe)
	probeWG.Wait()
	if drops := totalDrops.Load(); drops != 0 {
		t.Fatalf("expected 0 TLS 1.3 SNI /healthz drops across Snapshot KEK Overlap & Clean-Room Schema v101 Restore, got %d", drops)
	}
	t.Logf("PASS: Snapshot KMS KEK Overlap (kek-v1 + kek-v2) -> Retired Fail-Closed -> Clean-Room Schema v101 Restore + Live v2.0.0 Rollout (nexosReads=%d, nodeReads=%d, drops=0)",
		nexosReads.Load(), nodeReads.Load())
}
