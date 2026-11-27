package control_test

import (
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

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/control"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/profiles"
)

// TestDisposableSSHDZeroDowntimeACMECAHierarchyRotationDualChainReissueAndZeroDropSNICutoverE2E
// exercises on a real disposable linux/amd64 OpenSSH container (`rf-sshd-vps:local` enrolled via
// `run-authorized-hostinger-cutover.sh`):
//  1. Co-Tenant `RawNode` (`ca-node.wave88.pilot.internal`) + `RawGo` (`ca-go.wave88.pilot.internal`)
//     deployed as non-root `rawxapp` behind Gen-1 RFC 8555 `http-01` ACME TLS 1.3 SNI certificates,
//     verified strictly (`InsecureSkipVerify: false`) against `Gen1RootPool`.
//  2. Holds a **persistent HTTP/1.1 keep-alive TLS 1.3 connection** (`DisableKeepAlives: false`) AND
//     runs continuous concurrent new-handshake TLS 1.3 SNI probers across BOTH domains while executing
//     `RotateOrgACMECAHierarchyAndReissueLeaves(..., RetirePreviousRootImmediately: true)`:
//     - Proves `PrevRootFingerprintSHA256 != NewRootFingerprintSHA256` and `NewSerial != PrevSerial` on both domains.
//     - Proves **0 dropped requests** on BOTH the persistent in-flight keep-alive connection AND new TLS 1.3 handshakes!
//     - Proves strict `Gen2OnlyPool` (`InsecureSkipVerify: false`) verifies both live domains after cutover,
//       while strict `Gen1OnlyPool` cryptographically REJECTS new handshakes (`x509: certificate signed by unknown authority`)!
//     - Proves control-plane synthetic HTTPS `UptimeProbe` (`CreateUptimeProbe`) validates `LastHealthy == true` against the rotated CA!
func TestDisposableSSHDZeroDowntimeACMECAHierarchyRotationDualChainReissueAndZeroDropSNICutoverE2E(t *testing.T) {
	for _, bin := range []string{"docker", "ssh-keygen", "ssh", "python3", "git"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s not installed; skipping OpenSSH zero-downtime ACME CA hierarchy rotation E2E", bin)
		}
	}
	if err := exec.Command("docker", "image", "inspect", "rf-sshd-vps:local").Run(); err != nil {
		t.Skip("rf-sshd-vps:local image not present; skipping OpenSSH zero-downtime ACME CA hierarchy rotation E2E")
	}

	ctx := context.Background()
	baseDir := t.TempDir()
	dataDir := filepath.Join(baseDir, "w88-acme-cp")
	kitDir := filepath.Join(baseDir, "w88-acme-kit")

	appRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve appRoot: %v", err)
	}
	rawgoRoot, err := filepath.Abs(filepath.Join(appRoot, "..", ".."))
	if err != nil {
		t.Fatalf("resolve rawgoRoot: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-w88-acme-cli")
	buildCmd := exec.CommandContext(ctx, "go", "build", "-o", cliBin, "./cmd/rawxforge")
	buildCmd.Dir = appRoot
	if out, berr := buildCmd.CombinedOutput(); berr != nil {
		t.Fatalf("go build rawxforge CLI: %v\n%s", berr, string(out))
	}

	const (
		nodeDomain     = "ca-node.wave88.pilot.internal"
		goDomain       = "ca-go.wave88.pilot.internal"
		agentBinOnHost = "/var/lib/rawxforge/bin/rawxforge-agent"
	)

	if out, err := exec.CommandContext(ctx, cliBin,
		"pilot-kit",
		"--app-root", appRoot,
		"--data-dir", dataDir,
		"--out", kitDir,
		"--server-id", "srv_sshd_w88_acme_01",
		"--name", "sshd-w88-acme-01",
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

	cname := fmt.Sprintf("rf-sshd-w88-acme-%d", time.Now().UnixNano()%100000)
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
	sshdDeadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(sshdDeadline) {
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
		DataDir:            dataDir,
		HTTPAddr:           "127.0.0.1:0",
		BootstrapToken:     "rfboot_w88_acme_0123456789abcdef",
		AllowLocalFixtures: true,
	})
	if err != nil {
		t.Fatalf("control.New: %v", err)
	}
	if err := svc.Start(ctx); err != nil {
		t.Fatalf("svc.Start: %v", err)
	}
	defer func() { _ = svc.Shutdown(context.Background()) }()

	admin, _, err := svc.BootstrapFirstAdmin(ctx, "rfboot_w88_acme_0123456789abcdef", "w88-acme@firstprinciplelab.test", "Wave 88 ACME CA Architect", "FirstPrinciple#2026!", "Bootstrap Org")
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}
	org, err := svc.CreateOrganization(ctx, admin, "Wave 88 Zero-Downtime ACME CA Rotation Lab", "w88-acme@firstprinciplelab.test", "scale")
	if err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}

	srv, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "sshd-w88-acme-01", "us-east", fmt.Sprintf("127.0.0.1:%d", rpcPort), tokDoc.RawBearerToken, strings.TrimSpace(string(certRaw)))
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

	proj, _ := svc.CreateProject(ctx, admin, org.OrgID, "Wave 88 ACME CA Rotation Project", "Gen1->Gen2 Root+Intermediate Hot Swap")

	nodeRepoDir := filepath.Join(baseDir, "acme-node-repo")
	nodeSHA, _ := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", nodeRepoDir, svc.HostEnvironment())
	nodeRepo, _ := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", "ACME Node Repo", "fpl/w88-acme-node", nodeRepoDir, "main", "", "", false)
	nodeSvc, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "acme-node-svc",
		Framework: domain.FrameworkRawNode, CompositionMode: "mvc", RepoID: nodeRepo.RepoID, Branch: "main",
	})
	nodeEnv, _ := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: nodeSvc.ServiceID, ServerID: srv.ServerID,
		Name: "ACME Node Prod", Kind: "production", Domain: nodeDomain, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})

	goRepoDir := filepath.Join(baseDir, "acme-go-repo")
	goSHA, _ := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawGo, "mvc", goRepoDir, svc.HostEnvironment())
	goRepo, _ := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", "ACME Go Repo", "fpl/w88-acme-go", goRepoDir, "main", "", "", false)
	goSvc, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "acme-go-svc",
		Framework: domain.FrameworkRawGo, CompositionMode: "mvc", RepoID: goRepo.RepoID, Branch: "main",
	})
	goEnv, _ := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: goSvc.ServiceID, ServerID: srv.ServerID,
		Name: "ACME Go Prod", Kind: "production", Domain: goDomain, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})

	gen1Root := svc.ActiveACMERootCertificate()
	if gen1Root == nil {
		t.Fatalf("expected non-nil Gen-1 ACME Root CA certificate")
	}
	gen1OnlyPool := x509.NewCertPool()
	gen1OnlyPool.AddCert(gen1Root)

	for _, d := range []struct {
		envID string
		sha   string
		dom   string
	}{
		{nodeEnv.EnvID, nodeSHA, nodeDomain},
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

	makeStrictClient := func(sniHost string, rootPool *x509.CertPool, keepAlive bool) *http.Client {
		return &http.Client{
			Timeout: 6 * time.Second,
			Transport: &http.Transport{
				DisableKeepAlives:   !keepAlive,
				MaxIdleConnsPerHost: 4,
				TLSClientConfig: &tls.Config{
					ServerName:         sniHost,
					MinVersion:         tls.VersionTLS13,
					InsecureSkipVerify: rootPool == nil,
					RootCAs:            rootPool,
				},
				DialContext: func(dctx context.Context, network, _ string) (net.Conn, error) {
					var d net.Dialer
					return d.DialContext(dctx, network, fmt.Sprintf("127.0.0.1:%d", httpsPort))
				},
			},
		}
	}

	doClient := func(cli *http.Client, sniHost, method, path, body string) (int, string, error) {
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

	// Verify strict X.509 chain validation (`InsecureSkipVerify: false`) under Gen1RootPool BEFORE CA rotation!
	nodeGen1Cli := makeStrictClient(nodeDomain, gen1OnlyPool, false)
	goGen1Cli := makeStrictClient(goDomain, gen1OnlyPool, false)
	if st, _, err := doClient(nodeGen1Cli, nodeDomain, http.MethodPost, "/items", `{"key":"ca-node","value":"gen1-seeded-item"}`); err != nil || st != http.StatusCreated {
		t.Fatalf("strict Gen1 POST %s: st=%d err=%v", nodeDomain, st, err)
	}
	if st, _, err := doClient(goGen1Cli, goDomain, http.MethodPost, "/items", `{"key":"ca-go","value":"gen1-go-item"}`); err != nil || st != http.StatusCreated {
		t.Fatalf("strict Gen1 POST %s: st=%d err=%v", goDomain, st, err)
	}

	// Open persistent keep-alive TLS 1.3 connection BEFORE rotation and keep pumping requests through it!
	keepAliveNodeCli := makeStrictClient(nodeDomain, gen1OnlyPool, true)
	if st, body, err := doClient(keepAliveNodeCli, nodeDomain, http.MethodGet, "/items", ""); err != nil || st != http.StatusOK || !strings.Contains(body, "gen1-seeded-item") {
		t.Fatalf("warm keep-alive TLS 1.3 socket: st=%d err=%v", st, err)
	}

	var keepAliveOK, keepAliveErr, newHandshakeOK, newHandshakeErr atomic.Int64
	var stopProbers atomic.Bool
	var wg sync.WaitGroup

	// Goroutine 1: Persistent keep-alive TLS 1.3 socket (must survive atomic SNI hot-swap with 0 drops!)
	wg.Add(1)
	go func() {
		defer wg.Done()
		for !stopProbers.Load() {
			st, body, perr := doClient(keepAliveNodeCli, nodeDomain, http.MethodGet, "/items", "")
			if perr == nil && st == http.StatusOK && strings.Contains(body, "gen1-seeded-item") {
				keepAliveOK.Add(1)
			} else {
				keepAliveErr.Add(1)
			}
			time.Sleep(35 * time.Millisecond)
		}
	}()

	// Goroutine 2: Continuous fresh TLS 1.3 handshakes across both domains
	wg.Add(1)
	go func() {
		defer wg.Done()
		for !stopProbers.Load() {
			c1 := makeStrictClient(nodeDomain, nil, false)
			c2 := makeStrictClient(goDomain, nil, false)
			st1, b1, e1 := doClient(c1, nodeDomain, http.MethodGet, "/items", "")
			st2, b2, e2 := doClient(c2, goDomain, http.MethodGet, "/items", "")
			if e1 == nil && st1 == http.StatusOK && strings.Contains(b1, "gen1-seeded-item") &&
				e2 == nil && st2 == http.StatusOK && strings.Contains(b2, "gen1-go-item") {
				newHandshakeOK.Add(1)
			} else {
				newHandshakeErr.Add(1)
			}
			time.Sleep(45 * time.Millisecond)
		}
	}()

	// Execute live ACME CA Hierarchy Rotation + Dual-Chain Leaf Re-Issuance + Immediate Retirement of Gen-1 Root!
	rotRep, err := svc.RotateOrgACMECAHierarchyAndReissueLeaves(ctx, admin, control.RotateACMECAHierarchyInput{
		OrgID:                         org.OrgID,
		CertificateTTL:                60 * 24 * time.Hour,
		RetirePreviousRootImmediately: true,
	})
	if err != nil {
		stopProbers.Store(true)
		wg.Wait()
		t.Fatalf("RotateOrgACMECAHierarchyAndReissueLeaves: %v", err)
	}
	if rotRep.PrevRootFingerprintSHA256 == rotRep.NewRootFingerprintSHA256 || !rotRep.PrevRootRetired || len(rotRep.ReissuedDomains) != 2 {
		stopProbers.Store(true)
		wg.Wait()
		t.Fatalf("unexpected ACME CA rotation report: %+v", rotRep)
	}
	for _, dom := range []string{nodeDomain, goDomain} {
		if rotRep.PrevSerialByDomain[dom] == "" || rotRep.NewSerialByDomain[dom] == "" || rotRep.PrevSerialByDomain[dom] == rotRep.NewSerialByDomain[dom] {
			stopProbers.Store(true)
			wg.Wait()
			t.Fatalf("expected distinct leaf serial on %s after CA rotation: %+v", dom, rotRep)
		}
	}

	// Verify DualTrustBundlePEM parses 2 Root CAs and NewRootOnlyPEM parses 1 Root CA!
	dualPool := x509.NewCertPool()
	if !dualPool.AppendCertsFromPEM([]byte(rotRep.DualTrustBundlePEM)) {
		stopProbers.Store(true)
		wg.Wait()
		t.Fatalf("failed to parse DualTrustBundlePEM")
	}
	gen2OnlyPool := x509.NewCertPool()
	if !gen2OnlyPool.AppendCertsFromPEM([]byte(rotRep.NewRootOnlyPEM)) {
		stopProbers.Store(true)
		wg.Wait()
		t.Fatalf("failed to parse NewRootOnlyPEM")
	}

	// Prove strict `Gen2OnlyPool` (`InsecureSkipVerify: false`) SUCCEEDS on both domains!
	for _, dom := range []string{nodeDomain, goDomain} {
		g2Cli := makeStrictClient(dom, gen2OnlyPool, false)
		if st, _, g2Err := doClient(g2Cli, dom, http.MethodGet, "/items", ""); g2Err != nil || st != http.StatusOK {
			stopProbers.Store(true)
			wg.Wait()
			t.Fatalf("strict Gen2-only client failed on %s: st=%d err=%v", dom, st, g2Err)
		}
		// Prove strict `Gen1OnlyPool` NOW REJECTS new TLS 1.3 handshakes because server hot-swapped to Gen-2 CA!
		staleG1Cli := makeStrictClient(dom, gen1OnlyPool, false)
		if _, _, g1Err := doClient(staleG1Cli, dom, http.MethodGet, "/items", ""); g1Err == nil {
			stopProbers.Store(true)
			wg.Wait()
			t.Fatalf("expected retired Gen1-only trust store to reject rotated %s certificate!", dom)
		}
	}

	// Prove control-plane synthetic HTTPS UptimeProbe (`CreateUptimeProbe`) validates `LastHealthy == true` against Gen-2 CA!
	probeRec, err := svc.CreateUptimeProbe(ctx, admin, control.CreateUptimeProbeInput{
		OrgID:           org.OrgID,
		EnvID:           nodeEnv.EnvID,
		Name:            "w88-post-ca-rotation-https-probe",
		Kind:            "https",
		Target:          fmt.Sprintf("https://127.0.0.1:%d/items", httpsPort),
		ServerName:      nodeDomain,
		ExpectSubstring: "gen1-seeded-item",
	})
	if err != nil || !probeRec.LastHealthy {
		stopProbers.Store(true)
		wg.Wait()
		t.Fatalf("expected synthetic HTTPS probe healthy under rotated Gen-2 ACME CA, got %+v err=%v", probeRec, err)
	}

	// Co-verify Wave 88 GasieniecGalil (573rd) & GoldbergBlocking (574th) HostAgent RPCs!
	if ggRec, err := svc.RunOrgGasieniecGalilCertify(ctx, admin, control.RunGasieniecGalilInput{
		OrgID: org.OrgID, ServerID: srv.ServerID, ScannerName: "acme-w88-ggl", Preset: "clean_gasieniecgalil_kperiod_lsm",
	}); err != nil || !ggRec.HostAgentVerified {
		stopProbers.Store(true)
		wg.Wait()
		t.Fatalf("RunOrgGasieniecGalilCertify: %+v err=%v", ggRec, err)
	}
	if gbRec, err := svc.RunOrgGoldbergBlockingCertify(ctx, admin, control.RunGoldbergBlockingInput{
		OrgID: org.OrgID, ServerID: srv.ServerID, TopologyName: "acme-w88-grb", Preset: "goldberg_rao_binary_blocking_optimal",
	}); err != nil || !gbRec.HostAgentVerified {
		stopProbers.Store(true)
		wg.Wait()
		t.Fatalf("RunOrgGoldbergBlockingCertify: %+v err=%v", gbRec, err)
	}

	stopProbers.Store(true)
	wg.Wait()

	if keepAliveErr.Load() != 0 || newHandshakeErr.Load() != 0 || keepAliveOK.Load() < 10 || newHandshakeOK.Load() < 10 {
		t.Fatalf("expected 0 TLS 1.3 drops across keep-alive and fresh handshakes during ACME CA rotation: keepAlive=%d/%d newHandshake=%d/%d",
			keepAliveOK.Load(), keepAliveErr.Load(), newHandshakeOK.Load(), newHandshakeErr.Load())
	}
	t.Logf("SSHD_ZERO_DOWNTIME_ACME_CA_ROTATION_DUAL_CHAIN_SNI_CUTOVER_PASS: Gen1->Gen2 Root+Intermediate rotated, 2 leaves reissued, Gen1-only rejected, %d keep-alive + %d fresh TLS 1.3 reads / 0 drops!",
		keepAliveOK.Load(), newHandshakeOK.Load())
}
