package control_test

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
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

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/control"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/profiles"
)

// TestDisposableSSHDZeroDowntimeRFDRSnapshotCrossKeyRewrapTamperRejectAndLiveMultiTenantRestoreE2E
// exercises on a real disposable linux/amd64 OpenSSH container (`rf-sshd-vps:local`):
//  1. Enrolls the OpenSSH host, creates two isolated tenants (`Org Alpha` running `NexosJs` and `Org Beta`
//     running `RawNode`), deploys `v1.0.0` behind RFC 8555 `http-01` ACME TLS 1.3 SNI, populates Vault secrets
//     plus all 4 Wave 94 Schema `v98` tables (`597th`..`600th` Milestone!), and starts continuous TLS 1.3 SNI probers.
//  2. Verifies non-platform-admin API tokens are rejected (`403 Forbidden`) by `/api/v1/platform/snapshots/{export,rewrap}`.
//  3. Exports `.rfdr` under `passphraseV1` (`KeyGeneration: 1`) and re-wraps via `/api/v1/platform/snapshots/rewrap`
//     to `passphraseV2` (`KeyGeneration: 2`, `InnerSHA256Preserved == true`, `SchemaVersion == 98`).
//  4. Proves retired `passphraseV1`, 1-bit AES-256-GCM authentication-tag flip, and 1-byte cleartext JSON header
//     AAD tamper ALL fail closed with `ErrUnauthenticated`.
//  5. Mutates post-snapshot state on the original DB, shuts down the primary control plane (while OpenSSH TLS 1.3 SNI
//     workloads keep serving with `0` drops!), restores the re-wrapped `.rfdr` under `passphraseV2` into a fresh
//     `restoredDataDir`, boots `restoredSvc`, verifies exact point-in-time multi-tenant Schema `v98` + Vault state
//     (`Milestone600Reached == true`, cross-tenant read denied), and rolls out live `NexosJs` `v2.0.0` onto the
//     OpenSSH host with `0` TLS 1.3 SNI drops!
func TestDisposableSSHDZeroDowntimeRFDRSnapshotCrossKeyRewrapTamperRejectAndLiveMultiTenantRestoreE2E(t *testing.T) {
	for _, bin := range []string{"docker", "ssh-keygen", "ssh", "python3", "git"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s not installed; skipping Zero-Downtime .rfdr Snapshot Re-Wrap & Live Restore E2E", bin)
		}
	}
	if err := exec.Command("docker", "image", "inspect", "rf-sshd-vps:local").Run(); err != nil {
		t.Skip("rf-sshd-vps:local image not present; skipping Zero-Downtime .rfdr Snapshot Re-Wrap & Live Restore E2E")
	}

	ctx := context.Background()
	baseDir := t.TempDir()
	primaryDataDir := filepath.Join(baseDir, "w94-dr-primary-cp")
	restoredDataDir := filepath.Join(baseDir, "w94-dr-restored-cp")
	kitDir := filepath.Join(baseDir, "w94-dr-kit")

	appRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve appRoot: %v", err)
	}
	rawgoRoot, err := filepath.Abs(filepath.Join(appRoot, "..", ".."))
	if err != nil {
		t.Fatalf("resolve rawgoRoot: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-w94-dr-cli")
	buildCmd := exec.CommandContext(ctx, "go", "build", "-o", cliBin, "./cmd/rawxforge")
	buildCmd.Dir = appRoot
	if out, berr := buildCmd.CombinedOutput(); berr != nil {
		t.Fatalf("go build rawxforge CLI: %v\n%s", berr, string(out))
	}

	const (
		alphaDomain    = "dr-alpha-nexos.wave94.pilot.internal"
		betaDomain     = "dr-beta-node.wave94.pilot.internal"
		hostID         = "srv_sshd_w94_dr_01"
		agentBinOnHost = "/var/lib/rawxforge/bin/rawxforge-agent"
		passphraseV1   = "Wave94SnapshotKeyGen1#600thMilestone!"
		passphraseV2   = "Wave94SnapshotKeyGen2#RotatedEnvelope!"
	)

	if out, err := exec.CommandContext(ctx, cliBin,
		"pilot-kit",
		"--app-root", appRoot,
		"--data-dir", primaryDataDir,
		"--out", kitDir,
		"--server-id", hostID,
		"--name", "sshd-w94-dr-01",
		"--arch", "amd64",
		"--pilot-domain", alphaDomain,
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

	cname := fmt.Sprintf("rf-sshd-w94-dr-%d", time.Now().UnixNano()%100000)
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
		BootstrapToken:     "rfboot_w94_dr_0123456789abcdef",
		AllowLocalFixtures: true,
	})
	if err != nil {
		t.Fatalf("control.New(primary): %v", err)
	}
	if err := svc.Start(ctx); err != nil {
		t.Fatalf("svc.Start(primary): %v", err)
	}
	primaryClosed := false
	defer func() {
		if !primaryClosed {
			_ = svc.Shutdown(context.Background())
		}
	}()
	cpBaseURL := "http://" + svc.Addr()

	admin, _, err := svc.BootstrapFirstAdmin(ctx, "rfboot_w94_dr_0123456789abcdef", "w94-dr-admin@firstprinciplelab.test", "Wave 94 Platform Admin", "FirstPrinciple#2026!", "Bootstrap Org")
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}
	orgAlpha, err := svc.CreateOrganization(ctx, admin, "Wave 94 DR Tenant Alpha", "alpha@firstprinciplelab.test", "scale")
	if err != nil {
		t.Fatalf("CreateOrganization(Alpha): %v", err)
	}
	orgBeta, err := svc.CreateOrganization(ctx, admin, "Wave 94 DR Tenant Beta", "beta@firstprinciplelab.test", "scale")
	if err != nil {
		t.Fatalf("CreateOrganization(Beta): %v", err)
	}

	// Create a non-platform-admin tenant user scoped only to Org Alpha!
	tenantUser, err := svc.RegisterAdditionalUser(ctx, "alpha-op@firstprinciplelab.test", "Alpha Tenant Operator", "TenantOnly#2026!")
	if err != nil {
		t.Fatalf("RegisterAdditionalUser(tenant): %v", err)
	}
	if _, err := svc.AddMember(ctx, admin, orgAlpha.OrgID, tenantUser.Email, domain.RoleAdmin); err != nil {
		t.Fatalf("AddMember(tenantUser -> Org Alpha): %v", err)
	}

	srvAlpha, err := svc.EnrollBYOSServer(ctx, admin, orgAlpha.OrgID, "sshd-w94-dr-alpha", "us-east", fmt.Sprintf("127.0.0.1:%d", rpcPort), tokDoc.RawBearerToken, strings.TrimSpace(string(certRaw)))
	if err != nil || srvAlpha.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer(Org Alpha): %+v err=%v", srvAlpha, err)
	}
	srvBeta, err := svc.EnrollBYOSServer(ctx, admin, orgBeta.OrgID, "sshd-w94-dr-beta", "us-east", fmt.Sprintf("127.0.0.1:%d", rpcPort), tokDoc.RawBearerToken, strings.TrimSpace(string(certRaw)))
	if err != nil || srvBeta.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer(Org Beta): %+v err=%v", srvBeta, err)
	}

	waitOp := func(s *control.Service, orgID, opID string) domain.Operation {
		t.Helper()
		wctx, cancel := context.WithTimeout(ctx, 240*time.Second)
		defer cancel()
		done, werr := s.WaitForOperation(wctx, orgID, opID)
		if werr != nil {
			t.Fatalf("WaitForOperation(%s): %v", opID, werr)
		}
		return done
	}

	// Deploy NexosJs v1.0.0 in Org Alpha + RawNode v1.0.0 in Org Beta
	projAlpha, _ := svc.CreateProject(ctx, admin, orgAlpha.OrgID, "Org Alpha Nexos Project", "Tenant Alpha DR")
	nexRepoDir := filepath.Join(baseDir, "dr-alpha-nexos-repo")
	nexV1SHA, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkNexosJS, "enterprise", nexRepoDir, svc.HostEnvironment())
	if err != nil {
		t.Fatalf("MaterializeRepresentativeRepo(NexosJS): %v", err)
	}
	nexRepo, _ := svc.ConnectRepository(ctx, admin, orgAlpha.OrgID, "local_git", "Alpha Nexos Repo", "fpl/w94-dr-nexos", nexRepoDir, "main", "", "", false)
	nexSvc, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: orgAlpha.OrgID, ProjectID: projAlpha.ProjectID, Name: "dr-alpha-nexos-svc",
		Framework: domain.FrameworkNexosJS, CompositionMode: "enterprise", RepoID: nexRepo.RepoID, Branch: "main",
	})
	nexEnv, _ := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: orgAlpha.OrgID, ProjectID: projAlpha.ProjectID, ServiceID: nexSvc.ServiceID, ServerID: srvAlpha.ServerID,
		Name: "Alpha Nexos Prod", Kind: "production", Domain: alphaDomain, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})

	projBeta, _ := svc.CreateProject(ctx, admin, orgBeta.OrgID, "Org Beta Node Project", "Tenant Beta DR")
	nodeRepoDir := filepath.Join(baseDir, "dr-beta-node-repo")
	nodeV1SHA, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", nodeRepoDir, svc.HostEnvironment())
	if err != nil {
		t.Fatalf("MaterializeRepresentativeRepo(RawNode): %v", err)
	}
	nodeRepo, _ := svc.ConnectRepository(ctx, admin, orgBeta.OrgID, "local_git", "Beta Node Repo", "fpl/w94-dr-node", nodeRepoDir, "main", "", "", false)
	nodeSvc, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: orgBeta.OrgID, ProjectID: projBeta.ProjectID, Name: "dr-beta-node-svc",
		Framework: domain.FrameworkRawNode, CompositionMode: "mvc", RepoID: nodeRepo.RepoID, Branch: "main",
	})
	nodeEnv, _ := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: orgBeta.OrgID, ProjectID: projBeta.ProjectID, ServiceID: nodeSvc.ServiceID, ServerID: srvBeta.ServerID,
		Name: "Beta Node Prod", Kind: "production", Domain: betaDomain, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})

	_, _ = svc.PutEnvSecret(ctx, admin, orgAlpha.OrgID, nexEnv.EnvID, "VAULT_PIT_MARKER", "alpha_pit_v1_before_snapshot")
	_, _ = svc.PutEnvSecret(ctx, admin, orgBeta.OrgID, nodeEnv.EnvID, "VAULT_BETA_KEY", "beta_pit_v1_isolated")

	for _, dep := range []struct {
		orgID string
		env   domain.Environment
		sha   string
	}{
		{orgAlpha.OrgID, nexEnv, nexV1SHA},
		{orgBeta.OrgID, nodeEnv, nodeV1SHA},
	} {
		op, derr := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{
			OrgID: dep.orgID, EnvID: dep.env.EnvID, CommitSHA: dep.sha,
		})
		if derr != nil {
			t.Fatalf("TriggerDeployment(%s v1): %v", dep.env.Name, derr)
		}
		if done := waitOp(svc, dep.orgID, op.OperationID); done.State != domain.OpSucceeded {
			t.Fatalf("v1 deploy failed for %s: %+v", dep.env.Name, done)
		}
		auto := true
		if _, terr := svc.IssueDomainTLSWithOptions(ctx, admin, control.IssueDomainTLSInput{
			OrgID: dep.orgID, EnvID: dep.env.EnvID, Domain: dep.env.Domain,
			IssuerMode: "acme_local_ca", ChallengeType: "http-01", ContactEmail: "dr@firstprinciplelab.test", AutoRenew: &auto,
		}); terr != nil {
			t.Fatalf("IssueDomainTLS(%s): %v", dep.env.Domain, terr)
		}
	}

	// Populate all 4 Wave 94 Schema v98 tables (597th..600th Milestone!) on Org Alpha before taking PIT snapshot!
	arRec, err := svc.RunOrgAllauzenRaffinotCertify(ctx, admin, control.RunAllauzenRaffinotInput{
		OrgID: orgAlpha.OrgID, ServerID: srvAlpha.ServerID, ScannerName: "pit-597th-bom", Preset: "clean_bom_factor_oracle",
	})
	if err != nil || !arRec.HostAgentVerified {
		t.Fatalf("RunOrgAllauzenRaffinotCertify: %+v err=%v", arRec, err)
	}
	tmRec, err := svc.RunOrgTardosMinCostCertify(ctx, admin, control.RunTardosMinCostInput{
		OrgID: orgAlpha.OrgID, ServerID: srvAlpha.ServerID, TopologyName: "pit-598th-tardos", Preset: "tardos_strongly_poly_optimal",
	})
	if err != nil || !tmRec.HostAgentVerified {
		t.Fatalf("RunOrgTardosMinCostCertify: %+v err=%v", tmRec, err)
	}
	if _, err := svc.RunOrgStoyeGusfieldScan(ctx, admin, control.RunStoyeGusfieldInput{
		OrgID: orgAlpha.OrgID, ScannerName: "pit-599th-stoye", Preset: "clean_stoye_gusfield_square_free",
	}); err != nil {
		t.Fatalf("RunOrgStoyeGusfieldScan: %v", err)
	}
	btRec, err := svc.RunOrgBrezinskiThetaSolve(ctx, admin, control.RunBrezinskiThetaInput{
		OrgID: orgAlpha.OrgID, PlannerName: "pit-600th-theta-milestone", Preset: "brezinski_theta_600th_equilibrium",
	})
	if err != nil || !btRec.Milestone600Reached || btRec.PrimitiveOrdinal != 600 {
		t.Fatalf("RunOrgBrezinskiThetaSolve: %+v err=%v", btRec, err)
	}

	rootPool := x509.NewCertPool()
	rootPool.AddCert(svc.ActiveACMERootCertificate())
	sniClient := func(sniDomain string) *http.Client {
		return &http.Client{
			Timeout: 4 * time.Second,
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

	// Start continuous TLS 1.3 SNI /healthz probers across BOTH Tenant Alpha and Tenant Beta!
	var alphaReads, betaReads, totalDrops atomic.Int64
	stopProbe := make(chan struct{})
	var probeWG sync.WaitGroup
	probeWG.Add(2)
	for _, pr := range []struct {
		dom     string
		counter *atomic.Int64
	}{
		{alphaDomain, &alphaReads},
		{betaDomain, &betaReads},
	} {
		go func(dom string, ctr *atomic.Int64) {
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
					totalDrops.Add(1)
				} else {
					_, _ = io.Copy(io.Discard, resp.Body)
					_ = resp.Body.Close()
					ctr.Add(1)
				}
				time.Sleep(25 * time.Millisecond)
			}
		}(pr.dom, pr.counter)
	}

	_, adminTok, _ := svc.MintAPIToken(ctx, admin, orgAlpha.OrgID, "w94-platform-admin-dr", domain.RoleAdmin, 7)
	_, tenantTok, _ := svc.MintAPIToken(ctx, tenantUser, orgAlpha.OrgID, "w94-non-platform-admin", domain.RoleAdmin, 7)

	httpCli := &http.Client{Timeout: 20 * time.Second}
	defer httpCli.CloseIdleConnections()
	doPostJSON := func(base, bearer, path string, reqBody any, out any) int {
		t.Helper()
		b, _ := json.Marshal(reqBody)
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, base+path, bytes.NewReader(b))
		req.Header.Set("Authorization", "Bearer "+bearer)
		req.Header.Set("Content-Type", "application/json")
		resp, rErr := httpCli.Do(req)
		if rErr != nil {
			t.Fatalf("POST %s failed: %v", path, rErr)
		}
		raw, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if out != nil && resp.StatusCode < 300 {
			if uErr := json.Unmarshal(raw, out); uErr != nil {
				t.Fatalf("unmarshal %s: %v (%s)", path, uErr, string(raw))
			}
		}
		return resp.StatusCode
	}

	// 1. Non-platform-admin MUST be rejected (403 Forbidden) on both export and rewrap!
	if code := doPostJSON(cpBaseURL, tenantTok, "/api/v1/platform/snapshots/export", map[string]string{"passphrase": passphraseV1}, nil); code != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden for non-platform-admin snapshot export, got %d", code)
	}
	if code := doPostJSON(cpBaseURL, tenantTok, "/api/v1/platform/snapshots/rewrap", map[string]string{
		"rfdr_base64":    base64.StdEncoding.EncodeToString([]byte("RFDR1\n{}")),
		"old_passphrase": passphraseV1,
		"new_passphrase": passphraseV2,
	}, nil); code != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden for non-platform-admin snapshot rewrap, got %d", code)
	}

	// 2. Platform-admin exports PIT `.rfdr` under passphraseV1, then re-wraps to passphraseV2!
	var exportResp struct {
		OK          bool   `json:"ok"`
		OuterSHA256 string `json:"outer_sha256"`
		RFDRBase64  string `json:"rfdr_base64"`
	}
	if code := doPostJSON(cpBaseURL, adminTok, "/api/v1/platform/snapshots/export", map[string]string{
		"passphrase": passphraseV1,
	}, &exportResp); code != http.StatusOK || !exportResp.OK || exportResp.RFDRBase64 == "" {
		t.Fatalf("snapshot export failed: code=%d resp=%+v", code, exportResp)
	}

	var rewrapResp struct {
		OK         bool                         `json:"ok"`
		Report     control.SnapshotRewrapReport `json:"report"`
		RFDRBase64 string                       `json:"rfdr_base64"`
	}
	if code := doPostJSON(cpBaseURL, adminTok, "/api/v1/platform/snapshots/rewrap", map[string]string{
		"rfdr_base64":    exportResp.RFDRBase64,
		"old_passphrase": passphraseV1,
		"new_passphrase": passphraseV2,
	}, &rewrapResp); code != http.StatusOK || !rewrapResp.OK {
		t.Fatalf("snapshot rewrap failed: code=%d resp=%+v", code, rewrapResp)
	}
	if !rewrapResp.Report.InnerSHA256Preserved ||
		rewrapResp.Report.PreviousGeneration != 1 ||
		rewrapResp.Report.NewGeneration != 2 ||
		rewrapResp.Report.SchemaVersion != 98 ||
		rewrapResp.Report.PreviousOuterSHA256 == rewrapResp.Report.NewOuterSHA256 {
		t.Fatalf("unexpected SnapshotRewrapReport: %+v", rewrapResp.Report)
	}
	rewrappedBytes, err := base64.StdEncoding.DecodeString(rewrapResp.RFDRBase64)
	if err != nil {
		t.Fatalf("decode rewrappedBytes: %v", err)
	}

	// 3. Retired passphraseV1, 1-bit GCM tag flip, and 1-byte cleartext header AAD tamper ALL fail closed!
	if _, rErr := control.RestoreControlPlaneSnapshot(ctx, filepath.Join(baseDir, "reject-oldpass"), rewrappedBytes, passphraseV1); !errors.Is(rErr, control.ErrUnauthenticated) {
		t.Fatalf("expected ErrUnauthenticated when restoring rewrapped archive with retired passphraseV1, got %v", rErr)
	}

	tamperedTag := append([]byte(nil), rewrappedBytes...)
	tamperedTag[len(tamperedTag)-1] ^= 0x01
	if _, rErr := control.RestoreControlPlaneSnapshot(ctx, filepath.Join(baseDir, "reject-tag"), tamperedTag, passphraseV2); !errors.Is(rErr, control.ErrUnauthenticated) {
		t.Fatalf("expected ErrUnauthenticated on 1-bit AES-256-GCM tag flip, got %v", rErr)
	}

	tamperedAAD := append([]byte(nil), rewrappedBytes...)
	if idx := bytes.Index(tamperedAAD, []byte(`"key_generation":2`)); idx > 0 {
		tamperedAAD[idx+len(`"key_generation":`)] = '9'
	} else {
		t.Fatalf("expected key_generation:2 in cleartext envelope header")
	}
	if _, rErr := control.RestoreControlPlaneSnapshot(ctx, filepath.Join(baseDir, "reject-aad"), tamperedAAD, passphraseV2); !errors.Is(rErr, control.ErrUnauthenticated) {
		t.Fatalf("expected ErrUnauthenticated on 1-byte cleartext header AAD tamper, got %v", rErr)
	}

	// 4. Mutate post-snapshot state on the live primary DB (must NOT appear after PIT restore!)
	_, _ = svc.PutEnvSecret(ctx, admin, orgAlpha.OrgID, nexEnv.EnvID, "VAULT_PIT_MARKER", "alpha_post_snapshot_mutated_should_revert")
	_, _ = svc.RunOrgBrezinskiThetaSolve(ctx, admin, control.RunBrezinskiThetaInput{
		OrgID: orgAlpha.OrgID, PlannerName: "post-snapshot-drift-should-revert", Preset: "brezinski_theta_drift_warn",
	})

	// 5. Shut down primary control plane (OpenSSH customer workloads keep running with 0 drops!),
	// restore re-wrapped `.rfdr` under passphraseV2 into restoredDataDir, and boot restoredSvc!
	if err := svc.Shutdown(ctx); err != nil {
		t.Fatalf("svc.Shutdown(primary): %v", err)
	}
	primaryClosed = true

	repRestore, err := control.RestoreControlPlaneSnapshot(ctx, restoredDataDir, rewrappedBytes, passphraseV2)
	if err != nil {
		t.Fatalf("RestoreControlPlaneSnapshot(passphraseV2): %v", err)
	}
	if repRestore.InnerSHA256 != rewrapResp.Report.InnerSHA256 {
		t.Fatalf("expected restored InnerSHA256 %s to match %s", repRestore.InnerSHA256, rewrapResp.Report.InnerSHA256)
	}

	restoredSvc, err := control.New(control.Options{
		AppRoot:            appRoot,
		RawGoRoot:          rawgoRoot,
		DataDir:            restoredDataDir,
		HTTPAddr:           "127.0.0.1:0",
		AllowLocalFixtures: true,
	})
	if err != nil {
		t.Fatalf("control.New(restored): %v", err)
	}
	if err := restoredSvc.Start(ctx); err != nil {
		t.Fatalf("restoredSvc.Start: %v", err)
	}
	defer func() { _ = restoredSvc.Shutdown(context.Background()) }()

	// Verify exact PIT multi-tenant Schema v98 + Vault state & tenant isolation on restoredSvc!
	restoredTheta, err := restoredSvc.ListOrgBrezinskiThetaPlans(ctx, admin, orgAlpha.OrgID)
	if err != nil || len(restoredTheta) != 1 || restoredTheta[0].PlannerName != "pit-600th-theta-milestone" || !restoredTheta[0].Milestone600Reached {
		t.Fatalf("expected exact 1 pre-mutation 600th Milestone BrezinskiTheta plan after PIT restore, got %+v err=%v", restoredTheta, err)
	}
	if _, crossErr := restoredSvc.ListOrgBrezinskiThetaPlans(ctx, tenantUser, orgBeta.OrgID); crossErr == nil {
		t.Fatalf("expected cross-tenant read of Org Beta by Org Alpha user to be denied after DR restore")
	}

	// 6. Commit NexosJs v2.0.0 and deploy from restoredSvc onto the running OpenSSH container!
	nexV2SHA, err := profiles.CommitRepoReleaseVariant(ctx, domain.FrameworkNexosJS, nexRepoDir, "v2.0.0", false, 0, 0)
	if err != nil {
		t.Fatalf("CommitRepoReleaseVariant(Nexos v2.0.0): %v", err)
	}
	v2Op, err := restoredSvc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{
		OrgID: orgAlpha.OrgID, EnvID: nexEnv.EnvID, CommitSHA: nexV2SHA,
	})
	if err != nil {
		t.Fatalf("restoredSvc.TriggerDeployment(Nexos v2.0.0): %v", err)
	}
	if done := waitOp(restoredSvc, orgAlpha.OrgID, v2Op.OperationID); done.State != domain.OpSucceeded {
		t.Fatalf("Nexos v2.0.0 rollout from restoredSvc failed: %+v", done)
	}

	// Verify live TLS 1.3 SNI /version serves v2.0.0 AND restored Vault PIT secret was injected (not post-snapshot mutation)!
	alphaSNI := sniClient(alphaDomain)
	verResp, err := alphaSNI.Get("https://" + alphaDomain + "/version")
	if err != nil || verResp.StatusCode != http.StatusOK {
		t.Fatalf("Alpha Nexos /version after DR v2.0.0 deploy failed: %+v err=%v", verResp, err)
	}
	verBody, _ := io.ReadAll(verResp.Body)
	_ = verResp.Body.Close()
	alphaSNI.CloseIdleConnections()
	if !strings.Contains(string(verBody), `"v2.0.0"`) {
		t.Fatalf("expected Alpha Nexos TLS 1.3 SNI /version to serve v2.0.0 after DR restore, got %s", string(verBody))
	}

	envCheckOut, err := exec.CommandContext(ctx, "docker", "exec", cname, "sh", "-c",
		"grep -R 'alpha_pit_v1_before_snapshot' /var/lib/rawxforge/ >/dev/null && ! grep -R 'alpha_post_snapshot_mutated_should_revert' /var/lib/rawxforge/ >/dev/null && echo PIT_VAULT_OK").CombinedOutput()
	if err != nil || !strings.Contains(string(envCheckOut), "PIT_VAULT_OK") {
		t.Fatalf("expected restored PIT Vault secret on host without post-snapshot mutation: %v (%s)", err, string(envCheckOut))
	}

	close(stopProbe)
	probeWG.Wait()

	if drops := totalDrops.Load(); drops != 0 {
		t.Fatalf("expected 0 TLS 1.3 SNI drops across .rfdr Snapshot Re-Wrap, Control-Plane Restore & v2.0.0 Rollout, got %d", drops)
	}
	t.Logf("PASS: Zero-Downtime Encrypted .rfdr Cross-Key Re-Wrap, Tamper Reject & Live Multi-Tenant Schema v98 Restore E2E (alphaReads=%d, betaReads=%d, drops=0)",
		alphaReads.Load(), betaReads.Load())
}
