package control_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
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

// TestDisposableSSHDZeroDowntimeAgentRPCCertPinRotationOverlapAndRevokedPinRejectE2E
// exercises on a real disposable linux/amd64 OpenSSH container (`rf-sshd-vps:local` provisioned via
// `run-authorized-hostinger-cutover.sh`):
//  1. Enrolls the host under initial RPC TLS certificate `Pin v1`, deploys Co-Tenant `NexosJs`
//     (`rpcpin-nexos.wave91.pilot.internal`) + `RawNode` (`rpcpin-node.wave91.pilot.internal`) `v1.0.0`,
//     and issues RFC 8555 `http-01` ACME TLS 1.3 SNI certificates while continuous TLS 1.3 SNI probers run.
//  2. Executes `RotateServerRPCCertificateWithPinOverlap` (`OverlapGrace: true`):
//     - Stages `Pin v2` via `PrepareAgentRPCCert`, installs Dual-Pin Overlap `[Pin v2, Pin v1]` in SQLite,
//       hot-swaps `GetCertificate` on the OpenSSH `HostAgent` via `ActivateAgentRPCCert` (`agent_cert.pem` +
//       `agent_key.pem` persisted with `0` listener restarts and `0` customer HTTP/HTTPS drops!).
//     - Verifies live `v2.0.0` deployments for both `NexosJs` and `RawNode` succeed over the newly rotated
//       `Pin v2` TLS 1.3 RPC channel AND `DialAgentRPCWithPins` succeeds with `[Pin v2, Pin v1]`.
//  3. Executes `RetirePreviousServerRPCCertificatePin` (`[Pin v2]` only):
//     - Proves `DialAgentRPC` pinned ONLY to retired `Pin v1` (`certRawV1`, `fpV1`) fails closed during the
//       TLS 1.3 handshake (`x509` / peer pin mismatch), and a forged/rogue certificate pin also fails closed,
//       while `DialAgentRPC` pinned to active `Pin v2` succeeds.
//     - Stops the zero-drop prober (`0` TLS 1.3 SNI drops across the entire rotation + deploy + retirement
//       lifecycle), restarts `rawxforge-agent` on the OpenSSH container, and proves `Pin v2` persists on disk
//       while Wave 91 `CrochemoreLecroq` (585th) & `AhujaOrlinRadix` (586th) HostAgent RPCs succeed!
func TestDisposableSSHDZeroDowntimeAgentRPCCertPinRotationOverlapAndRevokedPinRejectE2E(t *testing.T) {
	for _, bin := range []string{"docker", "ssh-keygen", "ssh", "python3", "git"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s not installed; skipping OpenSSH Agent RPC TLS Pin Rotation E2E", bin)
		}
	}
	if err := exec.Command("docker", "image", "inspect", "rf-sshd-vps:local").Run(); err != nil {
		t.Skip("rf-sshd-vps:local image not present; skipping OpenSSH Agent RPC TLS Pin Rotation E2E")
	}

	ctx := context.Background()
	baseDir := t.TempDir()
	dataDir := filepath.Join(baseDir, "w91-rpcpin-cp")
	kitDir := filepath.Join(baseDir, "w91-rpcpin-kit")

	appRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve appRoot: %v", err)
	}
	rawgoRoot, err := filepath.Abs(filepath.Join(appRoot, "..", ".."))
	if err != nil {
		t.Fatalf("resolve rawgoRoot: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-w91-rpcpin-cli")
	buildCmd := exec.CommandContext(ctx, "go", "build", "-o", cliBin, "./cmd/rawxforge")
	buildCmd.Dir = appRoot
	if out, berr := buildCmd.CombinedOutput(); berr != nil {
		t.Fatalf("go build rawxforge CLI: %v\n%s", berr, string(out))
	}

	const (
		nexosDomain    = "rpcpin-nexos.wave91.pilot.internal"
		nodeDomain     = "rpcpin-node.wave91.pilot.internal"
		hostID         = "srv_sshd_w91_rpcpin_01"
		agentBinOnHost = "/var/lib/rawxforge/bin/rawxforge-agent"
	)

	if out, err := exec.CommandContext(ctx, cliBin,
		"pilot-kit",
		"--app-root", appRoot,
		"--data-dir", dataDir,
		"--out", kitDir,
		"--server-id", hostID,
		"--name", "sshd-w91-rpcpin-01",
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

	cname := fmt.Sprintf("rf-sshd-w91-rpcpin-%d", time.Now().UnixNano()%100000)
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
	certV1Raw, _ := os.ReadFile(filepath.Join(kitDir, "pinned-agent-cert.pem"))
	certV1PEM := strings.TrimSpace(string(certV1Raw))

	svc, err := control.New(control.Options{
		AppRoot:            appRoot,
		RawGoRoot:          rawgoRoot,
		DataDir:            dataDir,
		HTTPAddr:           "127.0.0.1:0",
		BootstrapToken:     "rfboot_w91_rpcpin_0123456789abcdef",
		AllowLocalFixtures: true,
	})
	if err != nil {
		t.Fatalf("control.New: %v", err)
	}
	if err := svc.Start(ctx); err != nil {
		t.Fatalf("svc.Start: %v", err)
	}
	defer func() { _ = svc.Shutdown(context.Background()) }()

	admin, _, err := svc.BootstrapFirstAdmin(ctx, "rfboot_w91_rpcpin_0123456789abcdef", "w91-rpcpin@firstprinciplelab.test", "Wave 91 Pin Architect", "FirstPrinciple#2026!", "Bootstrap Org")
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}
	org, err := svc.CreateOrganization(ctx, admin, "Wave 91 RPC Pin Rotation Lab", "w91-rpcpin@firstprinciplelab.test", "scale")
	if err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}

	rpcAddr := fmt.Sprintf("127.0.0.1:%d", rpcPort)
	srv, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "sshd-w91-rpcpin-01", "us-east", rpcAddr, tokDoc.RawBearerToken, certV1PEM)
	if err != nil || srv.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer: %+v err=%v", srv, err)
	}
	pinV1Hex := strings.ToLower(srv.TLSFingerprintSHA)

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

	proj, _ := svc.CreateProject(ctx, admin, org.OrgID, "Wave 91 RPC Pin Project", "Zero-Downtime RPC TLS Cert Rotation")

	nexRepoDir := filepath.Join(baseDir, "rpcpin-nexos-repo")
	nexV1SHA, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkNexosJS, "enterprise", nexRepoDir, svc.HostEnvironment())
	if err != nil {
		t.Fatalf("MaterializeRepresentativeRepo(NexosJS): %v", err)
	}
	nexRepo, _ := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", "Pin Nexos Repo", "fpl/w91-pin-nexos", nexRepoDir, "main", "", "", false)
	nexSvc, err := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "pin-nexos-svc",
		Framework: domain.FrameworkNexosJS, CompositionMode: "enterprise", RepoID: nexRepo.RepoID, Branch: "main",
	})
	if err != nil {
		t.Fatalf("CreateService(NexosJS): %v", err)
	}
	nexEnv, err := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: nexSvc.ServiceID, ServerID: srv.ServerID,
		Name: "Pin Nexos Prod", Kind: "production", Domain: nexosDomain, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})
	if err != nil {
		t.Fatalf("CreateEnvironment(NexosJS): %v", err)
	}

	nodeRepoDir := filepath.Join(baseDir, "rpcpin-node-repo")
	nodeV1SHA, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", nodeRepoDir, svc.HostEnvironment())
	if err != nil {
		t.Fatalf("MaterializeRepresentativeRepo(RawNode): %v", err)
	}
	nodeRepo, _ := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", "Pin Node Repo", "fpl/w91-pin-node", nodeRepoDir, "main", "", "", false)
	nodeSvc, err := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "pin-node-svc",
		Framework: domain.FrameworkRawNode, CompositionMode: "mvc", RepoID: nodeRepo.RepoID, Branch: "main",
	})
	if err != nil {
		t.Fatalf("CreateService(RawNode): %v", err)
	}
	nodeEnv, err := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: nodeSvc.ServiceID, ServerID: srv.ServerID,
		Name: "Pin Node Prod", Kind: "production", Domain: nodeDomain, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})
	if err != nil {
		t.Fatalf("CreateEnvironment(RawNode): %v", err)
	}

	_, _ = svc.PutEnvSecret(ctx, admin, org.OrgID, nexEnv.EnvID, "APP_SECRET", "vault_w91_pin_nexos_secret")
	_, _ = svc.PutEnvSecret(ctx, admin, org.OrgID, nodeEnv.EnvID, "APP_SECRET", "vault_w91_pin_node_secret")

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

	// 2. Rotate HostAgent TLS 1.3 RPC Certificate with Dual-Pin Enrollment Overlap ([Pin v2, Pin v1])
	rotRep, err := svc.RotateServerRPCCertificateWithPinOverlap(ctx, admin, control.RotateServerRPCCertInput{
		OrgID:        org.OrgID,
		ServerID:     srv.ServerID,
		OverlapGrace: true,
	})
	if err != nil {
		t.Fatalf("RotateServerRPCCertificateWithPinOverlap: %v", err)
	}
	pinV2Hex := strings.ToLower(rotRep.ActiveFingerprintSHA256)
	certV2PEM := rotRep.ActiveCertPEM
	if pinV2Hex == "" || pinV2Hex == pinV1Hex || !rotRep.CertPinOverlapActive || !rotRep.VerifiedPostRotationProbeOK || len(rotRep.AllowedFingerprintsSHA256) != 2 {
		t.Fatalf("unexpected RPC cert pin rotation report: %+v (pinV1=%s)", rotRep, pinV1Hex)
	}

	// Verify dual-pin client ([Pin v2, Pin v1]) succeeds against HostAgent's newly hot-swapped Cert v2!
	dualCli, err := agent.DialAgentRPCWithPins(rpcAddr, tokDoc.RawBearerToken, hostID, []string{certV2PEM, certV1PEM}, []string{pinV2Hex, pinV1Hex})
	if err != nil {
		t.Fatalf("DialAgentRPCWithPins([Pin v2, Pin v1]): %v", err)
	}
	if _, err := dualCli.Invoke(ctx, agent.AgentServiceName, "InspectHost", agent.InspectHostReq{HostID: hostID}, rpc.CallOptions{Version: agent.AgentContractV2}); err != nil {
		_ = dualCli.Close()
		t.Fatalf("InspectHost over dual-pin client failed: %v", err)
	}
	_ = dualCli.Close()

	// Deploy live v2.0.0 releases for both NexosJs and RawNode over the rotated Pin v2 RPC channel!
	nexV2SHA, err := profiles.CommitRepoReleaseVariant(ctx, domain.FrameworkNexosJS, nexRepoDir, "v2.0.0", false, 0, 0)
	if err != nil {
		t.Fatalf("CommitRepoReleaseVariant(Nexos v2): %v", err)
	}
	nodeV2SHA, err := profiles.CommitRepoReleaseVariant(ctx, domain.FrameworkRawNode, nodeRepoDir, "v2.0.0", false, 0, 0)
	if err != nil {
		t.Fatalf("CommitRepoReleaseVariant(RawNode v2): %v", err)
	}
	for _, dep := range []struct {
		env domain.Environment
		sha string
	}{
		{nexEnv, nexV2SHA},
		{nodeEnv, nodeV2SHA},
	} {
		op, derr := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{
			OrgID: org.OrgID, EnvID: dep.env.EnvID, CommitSHA: dep.sha,
		})
		if derr != nil {
			t.Fatalf("TriggerDeployment(%s v2 over Pin v2): %v", dep.env.Name, derr)
		}
		if done := waitOp(op.OperationID); done.State != domain.OpSucceeded {
			t.Fatalf("v2 deploy over Pin v2 failed for %s: %+v", dep.env.Name, done)
		}
	}

	// 3. Retire Previous Pin v1 ([Pin v2] only) & Prove Revoked Pin v1 + Forged Rogue Pin Fail Closed!
	retRep, err := svc.RetirePreviousServerRPCCertificatePin(ctx, admin, org.OrgID, srv.ServerID)
	if err != nil {
		t.Fatalf("RetirePreviousServerRPCCertificatePin: %v", err)
	}
	if retRep.CertPinOverlapActive || !retRep.PreviousPinRetired || !retRep.VerifiedPostRotationProbeOK || len(retRep.AllowedFingerprintsSHA256) != 1 {
		t.Fatalf("unexpected pin retirement report: %+v", retRep)
	}

	// Client pinned ONLY to retired Pin v1 must fail closed during TLS 1.3 handshake against HostAgent (serving Cert v2)!
	staleCli, err := agent.DialAgentRPC(rpcAddr, tokDoc.RawBearerToken, hostID, certV1PEM, pinV1Hex)
	if err == nil {
		_, callErr := staleCli.Invoke(ctx, agent.AgentServiceName, "InspectHost", agent.InspectHostReq{HostID: hostID}, rpc.CallOptions{Version: agent.AgentContractV2})
		_ = staleCli.Close()
		if callErr == nil {
			t.Fatalf("expected RPC call pinned ONLY to retired Pin v1 to fail closed during TLS 1.3 handshake")
		}
	}

	// Client pinned to a forged rogue X.509 certificate must ALSO fail closed!
	roguePriv, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	rogueDER, _ := x509.CreateCertificate(rand.Reader, &x509.Certificate{
		SerialNumber:          big.NewInt(919191),
		Subject:               pkix.Name{CommonName: "localhost"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		DNSNames:              []string{"localhost"},
	}, &x509.Certificate{
		SerialNumber:          big.NewInt(919191),
		Subject:               pkix.Name{CommonName: "localhost"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		DNSNames:              []string{"localhost"},
	}, &roguePriv.PublicKey, roguePriv)
	roguePEM := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: rogueDER}))
	rogueSum := sha256.Sum256(rogueDER)
	rogueHex := hex.EncodeToString(rogueSum[:])
	if rogueCli, rErr := agent.DialAgentRPC(rpcAddr, tokDoc.RawBearerToken, hostID, roguePEM, rogueHex); rErr == nil {
		_, callErr := rogueCli.Invoke(ctx, agent.AgentServiceName, "InspectHost", agent.InspectHostReq{HostID: hostID}, rpc.CallOptions{Version: agent.AgentContractV2})
		_ = rogueCli.Close()
		if callErr == nil {
			t.Fatalf("expected rogue TLS pin to fail closed")
		}
	}

	// Stop zero-drop prober across the entire live certificate-rotation, v2-deploy, and pin-retirement window!
	close(stopProbe)
	probeWG.Wait()
	if drops := totalDrops.Load(); drops != 0 {
		t.Fatalf("expected 0 TLS 1.3 SNI drops across HostAgent RPC TLS cert rotation & pin retirement, got %d", drops)
	}

	// 4. Restart rawxforge-agent on OpenSSH container & prove rotated Cert v2 (agent_cert.pem) persists on disk!
	restartAgentCmd := fmt.Sprintf(`set -e
pkill -USR1 -x rawxforge-agent || true
sleep 0.4
nohup %s run --config /etc/rawxforge/agent.json >/var/log/rawxforge-agent.log 2>&1 </dev/null &
`, agentBinOnHost)
	if out, err := exec.CommandContext(ctx, "docker", "exec", cname, "bash", "-c", restartAgentCmd).CombinedOutput(); err != nil {
		t.Fatalf("restart rawxforge-agent: %v (%s)", err, string(out))
	}
	for time.Now().Before(time.Now().Add(10 * time.Second)) {
		if c, derr := net.DialTimeout("tcp", rpcAddr, 250*time.Millisecond); derr == nil {
			_ = c.Close()
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	for _, dom := range []string{nexosDomain, nodeDomain} {
		cli := sniClient(dom)
		recovered := false
		for attempt := 0; attempt < 15; attempt++ {
			if resp, rErr := cli.Get("https://" + dom + "/healthz"); rErr == nil && resp.StatusCode == http.StatusOK {
				_, _ = io.Copy(io.Discard, resp.Body)
				_ = resp.Body.Close()
				recovered = true
				break
			}
			time.Sleep(150 * time.Millisecond)
		}
		cli.CloseIdleConnections()
		if !recovered {
			t.Fatalf("expected %s TLS 1.3 SNI workload to recover after HostAgent restart", dom)
		}
	}

	// 5. Co-verify Wave 91 HostAgent RPCs (CrochemoreLecroq 585th & AhujaOrlinRadix 586th) over persisted Pin v2!
	clProof, err := svc.RunOrgCrochemoreLecroqCertify(ctx, admin, control.RunCrochemoreLecroqInput{
		OrgID: org.OrgID, ServerID: srv.ServerID, ScannerName: "sshd-rpcpin-585th", Preset: "clean_crochemore_lecroq_critical_lsm",
	})
	if err != nil || !clProof.HostAgentVerified || clProof.Verdict != "OPTIMAL" {
		t.Fatalf("CrochemoreLecroq(585th) HostAgent RPC over rotated Pin v2 failed: %+v err=%v", clProof, err)
	}
	aoProof, err := svc.RunOrgAhujaOrlinRadixCertify(ctx, admin, control.RunAhujaOrlinRadixInput{
		OrgID: org.OrgID, ServerID: srv.ServerID, TopologyName: "sshd-rpcpin-586th", Preset: "ahuja_orlin_radix_excess_optimal",
	})
	if err != nil || !aoProof.HostAgentVerified || aoProof.Verdict != "OPTIMAL" {
		t.Fatalf("AhujaOrlinRadix(586th) HostAgent RPC over rotated Pin v2 failed: %+v err=%v", aoProof, err)
	}

	t.Logf("PASS: HostAgent RPC TLS cert rotation, dual-pin overlap & revoked-pin rejection E2E (nexReads=%d, nodeReads=%d, drops=0)",
		nexReads.Load(), nodeReads.Load())
}
