package control_test

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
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

// TestDisposableSSHDZeroDowntimeAgentTokenAndPinnedTLSLeafDualOverlapRotationE2E
// exercises on a real disposable linux/amd64 OpenSSH container (`rf-sshd-vps:local`):
//  1. Enrolls the OpenSSH host via `run-authorized-hostinger-cutover.sh`, deploys Co-Tenant
//     `NexosJs` `v1.0.0` + `RawNode` `v1.0.0` behind RFC 8555 `http-01` ACME TLS 1.3 SNI,
//     and starts continuous TLS 1.3 SNI `/healthz` probers.
//  2. Executes atomic coupled dual-overlap credential rotation (`POST /api/v1/servers/coupled-credentials/rotate-begin`:
//     `tokenV1 -> tokenV2` + `certV1 -> certV2` with dual-hash + dual-pin grace):
//       - Verifies `/var/lib/rawxforge/tokens.json` holds `2` active SHA-256 hashes on disk.
//       - Proves `(tokenV1, certV2)` AND `(tokenV2, certV2)` both succeed on `InspectHost`.
//       - Proves `(tokenV2, stale certV1 pin)` fails closed on the TLS handshake!
//  3. Executes coordinated dual retirement (`POST /api/v1/servers/coupled-credentials/rotate-finalize`):
//       - Verifies `/var/lib/rawxforge/tokens.json` is pruned to `1` hash (`tokenV2`).
//       - Proves retired `(tokenV1, certV2)` fails closed (`Unauthenticated`) AND `(tokenV2, stale certV1)` fails closed,
//         while `(tokenV2, certV2)` succeeds!
//  4. Rolls out live `NexosJs` `v2.0.0` AND `RawNode` `v2.0.0` over the promoted `(tokenV2, certV2)` channel,
//     co-verifies Wave 96 `CommentzWalter` (`605th`) + `KleinCycleCanceling` (`606th`) HostAgent RPCs,
//     and asserts `0` TLS 1.3 SNI drops!
func TestDisposableSSHDZeroDowntimeAgentTokenAndPinnedTLSLeafDualOverlapRotationE2E(t *testing.T) {
	for _, bin := range []string{"docker", "ssh-keygen", "ssh", "python3", "git"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s not installed; skipping Coupled Agent Token + TLS Pin Overlap Rotation E2E", bin)
		}
	}
	if err := exec.Command("docker", "image", "inspect", "rf-sshd-vps:local").Run(); err != nil {
		t.Skip("rf-sshd-vps:local image not present; skipping Coupled Agent Token + TLS Pin Overlap Rotation E2E")
	}

	ctx := context.Background()
	baseDir := t.TempDir()
	dataDir := filepath.Join(baseDir, "w96-dualcred-cp")
	kitDir := filepath.Join(baseDir, "w96-dualcred-kit")

	appRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve appRoot: %v", err)
	}
	rawgoRoot, err := filepath.Abs(filepath.Join(appRoot, "..", ".."))
	if err != nil {
		t.Fatalf("resolve rawgoRoot: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-w96-dualcred-cli")
	buildCmd := exec.CommandContext(ctx, "go", "build", "-o", cliBin, "./cmd/rawxforge")
	buildCmd.Dir = appRoot
	if out, berr := buildCmd.CombinedOutput(); berr != nil {
		t.Fatalf("go build rawxforge CLI: %v\n%s", berr, string(out))
	}

	const (
		nexosDomain    = "dualcred-nexos.wave96.pilot.internal"
		nodeDomain     = "dualcred-node.wave96.pilot.internal"
		hostID         = "srv_sshd_w96_dualcred_01"
		agentBinOnHost = "/var/lib/rawxforge/bin/rawxforge-agent"
	)

	if out, err := exec.CommandContext(ctx, cliBin,
		"pilot-kit",
		"--app-root", appRoot,
		"--data-dir", dataDir,
		"--out", kitDir,
		"--server-id", hostID,
		"--name", "sshd-w96-dualcred-01",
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

	cname := fmt.Sprintf("rf-sshd-w96-dualcred-%d", time.Now().UnixNano()%100000)
	sshPort := reserveFreeLocalTCPPort(t)
	rpcPort := reserveFreeLocalTCPPort(t)
	httpPort := reserveFreeLocalTCPPort(t)
	httpsPort := reserveFreeLocalTCPPort(t)
	rpcAddr := fmt.Sprintf("127.0.0.1:%d", rpcPort)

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
	tokenV1 := tokDoc.RawBearerToken
	certV1PEM := strings.TrimSpace(string(certRaw))

	svc, err := control.New(control.Options{
		AppRoot:            appRoot,
		RawGoRoot:          rawgoRoot,
		DataDir:            dataDir,
		HTTPAddr:           "127.0.0.1:0",
		BootstrapToken:     "rfboot_w96_dualcred_0123456789abcdef",
		AllowLocalFixtures: true,
	})
	if err != nil {
		t.Fatalf("control.New: %v", err)
	}
	if err := svc.Start(ctx); err != nil {
		t.Fatalf("svc.Start: %v", err)
	}
	defer func() { _ = svc.Shutdown(context.Background()) }()
	cpBaseURL := "http://" + svc.Addr()

	admin, _, err := svc.BootstrapFirstAdmin(ctx, "rfboot_w96_dualcred_0123456789abcdef", "w96-dualcred@firstprinciplelab.test", "Wave 96 DualCred Architect", "FirstPrinciple#2026!", "Bootstrap Org")
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}
	org, err := svc.CreateOrganization(ctx, admin, "Wave 96 Coupled Credential Lab", "w96-dualcred@firstprinciplelab.test", "scale")
	if err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}

	srv, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "sshd-w96-dualcred-01", "us-east", rpcAddr, tokenV1, certV1PEM)
	if err != nil || srv.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer: %+v err=%v", srv, err)
	}
	certV1FP := srv.TLSFingerprintSHA

	waitOp := func(opID string) domain.Operation {
		t.Helper()
		wctx, cancel := context.WithTimeout(ctx, 240*time.Second)
		defer cancel()
		done, werr := svc.WaitForOperation(wctx, org.OrgID, opID)
		if werr != nil {
			t.Fatalf("WaitForOperation(%s): %v", opID, werr)
		}
		return done
	}

	proj, _ := svc.CreateProject(ctx, admin, org.OrgID, "Wave 96 Coupled Credential Project", "Atomic Token + TLS Pin Overlap & Retirement")

	nexRepoDir := filepath.Join(baseDir, "dualcred-nexos-repo")
	nexV1SHA, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkNexosJS, "enterprise", nexRepoDir, svc.HostEnvironment())
	if err != nil {
		t.Fatalf("MaterializeRepresentativeRepo(NexosJS): %v", err)
	}
	nexRepo, _ := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", "DualCred Nexos Repo", "fpl/w96-dualcred-nexos", nexRepoDir, "main", "", "", false)
	nexSvc, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "dualcred-nexos-svc",
		Framework: domain.FrameworkNexosJS, CompositionMode: "enterprise", RepoID: nexRepo.RepoID, Branch: "main",
	})
	nexEnv, _ := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: nexSvc.ServiceID, ServerID: srv.ServerID,
		Name: "DualCred Nexos Prod", Kind: "production", Domain: nexosDomain, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})

	nodeRepoDir := filepath.Join(baseDir, "dualcred-node-repo")
	nodeV1SHA, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", nodeRepoDir, svc.HostEnvironment())
	if err != nil {
		t.Fatalf("MaterializeRepresentativeRepo(RawNode): %v", err)
	}
	nodeRepo, _ := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", "DualCred Node Repo", "fpl/w96-dualcred-node", nodeRepoDir, "main", "", "", false)
	nodeSvc, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "dualcred-node-svc",
		Framework: domain.FrameworkRawNode, CompositionMode: "mvc", RepoID: nodeRepo.RepoID, Branch: "main",
	})
	nodeEnv, _ := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: nodeSvc.ServiceID, ServerID: srv.ServerID,
		Name: "DualCred Node Prod", Kind: "production", Domain: nodeDomain, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})

	_, _ = svc.PutEnvSecret(ctx, admin, org.OrgID, nexEnv.EnvID, "APP_SECRET", "vault_w96_dualcred_nexos")
	_, _ = svc.PutEnvSecret(ctx, admin, org.OrgID, nodeEnv.EnvID, "APP_SECRET", "vault_w96_dualcred_node")

	for _, dep := range []struct {
		env domain.Environment
		sha string
	}{
		{nexEnv, nexV1SHA},
		{nodeEnv, nodeV1SHA},
	} {
		op, derr := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{
			OrgID: org.OrgID, EnvID: dep.env.EnvID, CommitSHA: dep.sha,
		})
		if derr != nil {
			t.Fatalf("TriggerDeployment(%s v1): %v", dep.env.Name, derr)
		}
		if done := waitOp(op.OperationID); done.State != domain.OpSucceeded {
			t.Fatalf("v1 deploy failed for %s: %+v", dep.env.Name, done)
		}
		auto := true
		if _, terr := svc.IssueDomainTLSWithOptions(ctx, admin, control.IssueDomainTLSInput{
			OrgID: org.OrgID, EnvID: dep.env.EnvID, Domain: dep.env.Domain,
			IssuerMode: "acme_local_ca", ChallengeType: "http-01", ContactEmail: "sec@firstprinciplelab.test", AutoRenew: &auto,
		}); terr != nil {
			t.Fatalf("IssueDomainTLS(%s): %v", dep.env.Domain, terr)
		}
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

	var nexReads, nodeReads, totalDrops atomic.Int64
	stopProbe := make(chan struct{})
	var probeWG sync.WaitGroup
	probeWG.Add(2)
	for _, pr := range []struct {
		dom     string
		counter *atomic.Int64
	}{
		{nexosDomain, &nexReads},
		{nodeDomain, &nodeReads},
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

	_, adminTok, _ := svc.MintAPIToken(ctx, admin, org.OrgID, "w96-dualcred-admin", domain.RoleAdmin, 7)
	postJSON := func(path string, reqPayload any, out any) {
		t.Helper()
		raw, _ := json.Marshal(reqPayload)
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, cpBaseURL+path, bytes.NewReader(raw))
		req.Header.Set("Authorization", "Bearer "+adminTok)
		req.Header.Set("Content-Type", "application/json")
		resp, dErr := (&http.Client{Timeout: 20 * time.Second}).Do(req)
		if dErr != nil || resp.StatusCode != http.StatusOK {
			var errBody []byte
			if resp != nil {
				errBody, _ = io.ReadAll(resp.Body)
				_ = resp.Body.Close()
			}
			t.Fatalf("POST %s failed: resp=%+v body=%s err=%v", path, resp, string(errBody), dErr)
		}
		_ = json.NewDecoder(resp.Body).Decode(out)
		_ = resp.Body.Close()
	}

	readHostTokenHashes := func() []string {
		t.Helper()
		raw, rErr := exec.CommandContext(ctx, "docker", "exec", cname, "cat", "/var/lib/rawxforge/tokens.json").Output()
		if rErr != nil {
			t.Fatalf("read tokens.json: %v", rErr)
		}
		var hashes []string
		if uErr := json.Unmarshal(raw, &hashes); uErr != nil {
			t.Fatalf("unmarshal tokens.json: %v", uErr)
		}
		return hashes
	}

	probeAgentPair := func(rawTok, certPEM, fpHex string) error {
		cli, dErr := agent.DialAgentRPC(rpcAddr, rawTok, hostID, certPEM, fpHex)
		if dErr != nil {
			return dErr
		}
		defer func() { _ = cli.Close() }()
		_, iErr := cli.Invoke(ctx, agent.AgentServiceName, "InspectHost", agent.InspectHostReq{}, rpc.CallOptions{Version: agent.AgentContractV2, Idempotent: true})
		return iErr
	}

	// Phase 1: Begin Coupled Server Credential Overlap (tokenV1 -> tokenV2 + certV1 -> certV2)!
	var beginRep domain.CoupledServerCredentialRotationReport
	postJSON("/api/v1/servers/coupled-credentials/rotate-begin", control.CoupledServerCredentialInput{
		OrgID:    org.OrgID,
		ServerID: srv.ServerID,
	}, &beginRep)

	if !beginRep.TokenOverlapActive || !beginRep.CertPinOverlapActive || !beginRep.PostRotationProbeOK ||
		beginRep.MintedRawToken == "" || beginRep.ActiveCertFingerprintSHA == certV1FP {
		t.Fatalf("unexpected rotate-begin report: %+v", beginRep)
	}
	tokenV2 := beginRep.MintedRawToken
	certV2PEM := beginRep.ActiveCertPEM
	certV2FP := beginRep.ActiveCertFingerprintSHA

	if hashes := readHostTokenHashes(); len(hashes) != 2 {
		t.Fatalf("expected 2 token hashes on Linux host during overlap grace, got %v", hashes)
	}

	// Verify 4-quadrant behavior during overlap:
	//  - (tokenV1, certV2) -> ALLOW
	//  - (tokenV2, certV2) -> ALLOW
	//  - (tokenV2, stale certV1) -> FAIL CLOSED (TLS pin mismatch!)
	if err := probeAgentPair(tokenV1, certV2PEM, certV2FP); err != nil {
		t.Fatalf("expected (tokenV1, certV2) allowed during overlap grace, got %v", err)
	}
	if err := probeAgentPair(tokenV2, certV2PEM, certV2FP); err != nil {
		t.Fatalf("expected (tokenV2, certV2) allowed during overlap grace, got %v", err)
	}
	if err := probeAgentPair(tokenV2, certV1PEM, certV1FP); err == nil {
		t.Fatalf("expected stale certV1 pin to fail closed on TLS handshake against activated certV2")
	}

	// Phase 2: Finalize Coupled Server Credential Rotation (retire tokenV1 + retire certV1 pin)!
	var finRep domain.CoupledServerCredentialRotationReport
	postJSON("/api/v1/servers/coupled-credentials/rotate-finalize", map[string]string{
		"org_id":    org.OrgID,
		"server_id": srv.ServerID,
	}, &finRep)
	if finRep.TokenOverlapActive || finRep.CertPinOverlapActive || !finRep.PreviousCredentialsRetired || !finRep.PostRotationProbeOK {
		t.Fatalf("unexpected rotate-finalize report: %+v", finRep)
	}
	if hashes := readHostTokenHashes(); len(hashes) != 1 || hashes[0] != beginRep.ActiveTokenSHA256 {
		t.Fatalf("expected single promoted tokenV2 hash on Linux host after finalize, got %v", hashes)
	}
	if err := probeAgentPair(tokenV1, certV2PEM, certV2FP); err == nil {
		t.Fatalf("expected retired tokenV1 to fail closed immediately after rotate-finalize")
	}
	if err := probeAgentPair(tokenV2, certV1PEM, certV1FP); err == nil {
		t.Fatalf("expected stale certV1 pin to remain rejected fail-closed")
	}
	if err := probeAgentPair(tokenV2, certV2PEM, certV2FP); err != nil {
		t.Fatalf("expected promoted (tokenV2, certV2) to succeed after rotate-finalize: %v", err)
	}

	// Phase 3: Roll out BOTH NexosJs v2.0.0 AND RawNode v2.0.0 over promoted (tokenV2, certV2) with 0 drops!
	nexV2SHA, err := profiles.CommitRepoReleaseVariant(ctx, domain.FrameworkNexosJS, nexRepoDir, "v2.0.0", false, 0, 0)
	if err != nil {
		t.Fatalf("CommitRepoReleaseVariant(Nexos v2.0.0): %v", err)
	}
	nodeV2SHA, err := profiles.CommitRepoReleaseVariant(ctx, domain.FrameworkRawNode, nodeRepoDir, "v2.0.0", false, 0, 0)
	if err != nil {
		t.Fatalf("CommitRepoReleaseVariant(Node v2.0.0): %v", err)
	}
	for _, up := range []struct {
		env domain.Environment
		sha string
	}{
		{nexEnv, nexV2SHA},
		{nodeEnv, nodeV2SHA},
	} {
		op, dErr := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{
			OrgID: org.OrgID, EnvID: up.env.EnvID, CommitSHA: up.sha,
		})
		if dErr != nil {
			t.Fatalf("TriggerDeployment(%s v2.0.0): %v", up.env.Name, dErr)
		}
		if done := waitOp(op.OperationID); done.State != domain.OpSucceeded {
			t.Fatalf("v2.0.0 deploy failed for %s: %+v", up.env.Name, done)
		}
		cli := sniClient(up.env.Domain)
		resp, vErr := cli.Get("https://" + up.env.Domain + "/version")
		if vErr != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("/version check failed for %s: %+v err=%v", up.env.Domain, resp, vErr)
		}
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		cli.CloseIdleConnections()
		if !strings.Contains(string(body), `"v2.0.0"`) {
			t.Fatalf("expected %s /version to serve v2.0.0, got %s", up.env.Domain, string(body))
		}
	}

	// Co-verify Wave 96 HostAgent RPCs (CommentzWalter 605th & KleinCycleCanceling 606th) over (tokenV2, certV2)!
	cwProof, err := svc.RunOrgCommentzWalterCertify(ctx, admin, control.RunCommentzWalterInput{
		OrgID: org.OrgID, ServerID: srv.ServerID, ScannerName: "sshd-dualcred-605th", Preset: "clean_commentzwalter_reversed_trie",
	})
	if err != nil || !cwProof.HostAgentVerified || !cwProof.GateCommentzWalterSafe {
		t.Fatalf("CommentzWalter(605th) HostAgent RPC failed: %+v err=%v", cwProof, err)
	}
	kcProof, err := svc.RunOrgKleinCycleCancelingCertify(ctx, admin, control.RunKleinCycleCancelingInput{
		OrgID: org.OrgID, ServerID: srv.ServerID, TopologyName: "sshd-dualcred-606th", Preset: "clean_klein_primal_optimal",
	})
	if err != nil || !kcProof.HostAgentVerified || !kcProof.GateKleinCycleSafe {
		t.Fatalf("KleinCycleCanceling(606th) HostAgent RPC failed: %+v err=%v", kcProof, err)
	}

	close(stopProbe)
	probeWG.Wait()
	if drops := totalDrops.Load(); drops != 0 {
		t.Fatalf("expected 0 TLS 1.3 SNI drops across Coupled Token + TLS Pin Overlap Rotation & Multi-Framework v2.0.0 Rollout, got %d", drops)
	}
	t.Logf("PASS: Coupled Agent Token + TLS Pin Dual-Overlap Rotation & Multi-Framework v2.0.0 Rollout E2E (nexReads=%d, nodeReads=%d, drops=0)",
		nexReads.Load(), nodeReads.Load())
}
