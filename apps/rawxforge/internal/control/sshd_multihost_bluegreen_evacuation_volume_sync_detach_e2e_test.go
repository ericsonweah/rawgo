package control_test

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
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

// TestDisposableSSHDMultiHostBlueGreenHostEvacuationLiveVolumeSyncAndDecommissionHandoffE2E
// exercises on TWO independent disposable linux/amd64 OpenSSH containers (`Host Alpha` + `Host Beta`
// enrolled via `run-authorized-hostinger-cutover.sh`):
//  1. Deploys stateful Co-Tenant `RawNode` (`evac-node.wave89.pilot.internal`) + `RawGo` (`evac-go.wave89.pilot.internal`)
//     onto `Host Alpha` (Blue) with Vault `APP_SECRET`s, RFC 8555 `http-01` ACME TLS 1.3 SNI, and durable `/items`
//     customer state, plus a steady co-tenant `RawGo` (`steady-beta.wave89.pilot.internal`) on `Host Beta` (Green).
//  2. Executes `EvacuateHostWorkloadsWithVolumeSyncAndDetach` (`Host Alpha -> Host Beta`, `PerformFinalDeltaSync: true`,
//     `ExportOffboardingBundle: true`, `DetachSourceServer: true`) while continuous TLS 1.3 SNI traffic runs on `Host Beta`:
//     - Pre-hydrates + delta-syncs persistent volumes onto `Host Beta`, promotes both releases as non-root `rawxapp`,
//       and re-issues RFC 8555 `http-01` ACME TLS 1.3 SNI certificates onto `Host Beta`.
//     - Exports a SHA-256-verified standalone offboarding `.tar.gz` bundle without leaking plaintext Vault secrets.
//     - Executes scoped infrastructure detach on `Host Alpha`, wiping `tokens.json`, revoking `Host Alpha`'s Vault token,
//       and proving new control-plane mutations against `Host Alpha` fail closed with `control.ErrServerDetached`.
//     - Proves `Host Beta` serves 100% of pre-evacuation `/items` + accepts post-evacuation `POST /items` (`201 Created`)
//       over strict TLS 1.3 SNI (`InsecureSkipVerify: false`), co-verifies Wave 89 `KarpPratt` (577th) &
//       `CherkasskyBlocking` (578th) HostAgent RPCs on `Host Beta`, and records **0 TLS 1.3 SNI drops**!
func TestDisposableSSHDMultiHostBlueGreenHostEvacuationLiveVolumeSyncAndDecommissionHandoffE2E(t *testing.T) {
	for _, bin := range []string{"docker", "ssh-keygen", "ssh", "python3", "git"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s not installed; skipping OpenSSH Blue/Green host evacuation E2E", bin)
		}
	}
	if err := exec.Command("docker", "image", "inspect", "rf-sshd-vps:local").Run(); err != nil {
		t.Skip("rf-sshd-vps:local image not present; skipping OpenSSH Blue/Green host evacuation E2E")
	}

	ctx := context.Background()
	baseDir := t.TempDir()
	dataDir := filepath.Join(baseDir, "w89-evac-cp")
	kitAlpha := filepath.Join(baseDir, "w89-alpha-kit")
	kitBeta := filepath.Join(baseDir, "w89-beta-kit")

	appRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve appRoot: %v", err)
	}
	rawgoRoot, err := filepath.Abs(filepath.Join(appRoot, "..", ".."))
	if err != nil {
		t.Fatalf("resolve rawgoRoot: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-w89-evac-cli")
	buildCmd := exec.CommandContext(ctx, "go", "build", "-o", cliBin, "./cmd/rawxforge")
	buildCmd.Dir = appRoot
	if out, berr := buildCmd.CombinedOutput(); berr != nil {
		t.Fatalf("go build rawxforge CLI: %v\n%s", berr, string(out))
	}

	const (
		nodeDomain     = "evac-node.wave89.pilot.internal"
		goDomain       = "evac-go.wave89.pilot.internal"
		steadyDomain   = "steady-beta.wave89.pilot.internal"
		agentBinOnHost = "/var/lib/rawxforge/bin/rawxforge-agent"
	)

	for _, k := range []struct {
		dir  string
		id   string
		name string
	}{
		{kitAlpha, "srv_sshd_w89_alpha_01", "sshd-w89-alpha-01"},
		{kitBeta, "srv_sshd_w89_beta_02", "sshd-w89-beta-02"},
	} {
		if out, err := exec.CommandContext(ctx, cliBin,
			"pilot-kit",
			"--app-root", appRoot,
			"--data-dir", dataDir,
			"--out", k.dir,
			"--server-id", k.id,
			"--name", k.name,
			"--arch", "amd64",
			"--pilot-domain", nodeDomain,
		).CombinedOutput(); err != nil {
			t.Fatalf("pilot-kit(%s) failed: %v\n%s", k.name, err, string(out))
		}
	}

	sshDir := filepath.Join(baseDir, "ephemeral-ssh")
	_ = os.MkdirAll(sshDir, 0o700)
	keyPath := filepath.Join(sshDir, "id_ed25519")
	if out, err := exec.Command("ssh-keygen", "-t", "ed25519", "-N", "", "-f", keyPath, "-q").CombinedOutput(); err != nil {
		t.Fatalf("ssh-keygen: %v (%s)", err, string(out))
	}
	pubKeyBytes, _ := os.ReadFile(keyPath + ".pub")
	knownHostsPath := filepath.Join(sshDir, "known_hosts")

	type sshdHost struct {
		cname     string
		sshPort   int
		rpcPort   int
		httpPort  int
		httpsPort int
		rawToken  string
		certPEM   string
	}

	bootHost := func(tag, kitDir string) sshdHost {
		t.Helper()
		h := sshdHost{
			cname:     fmt.Sprintf("rf-sshd-w89-%s-%d", tag, time.Now().UnixNano()%100000),
			sshPort:   reserveFreeLocalTCPPort(t),
			rpcPort:   reserveFreeLocalTCPPort(t),
			httpPort:  reserveFreeLocalTCPPort(t),
			httpsPort: reserveFreeLocalTCPPort(t),
		}
		if out, err := exec.Command("docker",
			"run", "-d", "--name", h.cname,
			"--tmpfs", "/var/lib/rawxforge:rw,exec,size=512m",
			"--tmpfs", "/etc/rawxforge:rw,size=8m",
			"--tmpfs", "/tmp:rw,exec,size=256m",
			"--tmpfs", "/var/log:rw,size=64m",
			"--tmpfs", "/home:rw,exec,size=64m",
			"--tmpfs", "/root:rw,exec,mode=0700,size=128m",
			"--tmpfs", "/run/sshd:rw,mode=0755,size=8m",
			"-p", fmt.Sprintf("127.0.0.1:%d:22", h.sshPort),
			"-p", fmt.Sprintf("127.0.0.1:%d:9443", h.rpcPort),
			"-p", fmt.Sprintf("127.0.0.1:%d:%d", h.httpPort, h.httpPort),
			"-p", fmt.Sprintf("127.0.0.1:%d:%d", h.httpsPort, h.httpsPort),
			"rf-sshd-vps:local",
			"/usr/sbin/sshd", "-D", "-e",
			"-o", "PermitRootLogin=prohibit-password",
			"-o", "PubkeyAuthentication=yes",
			"-o", "PasswordAuthentication=no",
		).CombinedOutput(); err != nil {
			t.Fatalf("docker run %s: %v\n%s", h.cname, err, string(out))
		}
		t.Cleanup(func() { _ = exec.Command("docker", "rm", "-f", h.cname).Run() })

		authBootstrap := fmt.Sprintf(
			"mkdir -p /root/.ssh && chmod 700 /root/.ssh && printf '%%s\\n' %q >/root/.ssh/authorized_keys && chmod 600 /root/.ssh/authorized_keys",
			strings.TrimSpace(string(pubKeyBytes)),
		)
		if out, err := exec.CommandContext(ctx, "docker", "exec", h.cname, "sh", "-c", authBootstrap).CombinedOutput(); err != nil {
			t.Fatalf("authorize ssh key on %s: %v (%s)", h.cname, err, string(out))
		}
		sshdDeadline := time.Now().Add(20 * time.Second)
		for time.Now().Before(sshdDeadline) {
			if c, derr := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", h.sshPort), 500*time.Millisecond); derr == nil {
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
			fmt.Sprintf("HOSTINGER_SSH_PORT=%d", h.sshPort),
			"HOSTINGER_SSH_KEY="+keyPath,
			"HOSTINGER_KNOWN_HOSTS="+knownHostsPath,
			"RAWXFORGE_AGENT_DST="+agentBinOnHost,
		)
		if out, err := cutCmd.CombinedOutput(); err != nil {
			t.Fatalf("cutover(%s) failed: %v\n%s", h.cname, err, string(out))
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
`, h.httpPort, h.httpsPort, agentBinOnHost)
		if out, err := exec.CommandContext(ctx, "docker", "exec", h.cname, "bash", "-c", rebindScript).CombinedOutput(); err != nil {
			t.Fatalf("rebind edge ports on %s: %v (%s)", h.cname, err, string(out))
		}
		for time.Now().Before(time.Now().Add(10 * time.Second)) {
			if c, derr := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", h.httpPort), 250*time.Millisecond); derr == nil {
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
		h.rawToken = tokDoc.RawBearerToken
		h.certPEM = strings.TrimSpace(string(certRaw))
		return h
	}

	hostA := bootHost("evac-alpha", kitAlpha)
	hostB := bootHost("evac-beta", kitBeta)

	svc, err := control.New(control.Options{
		AppRoot:            appRoot,
		RawGoRoot:          rawgoRoot,
		DataDir:            dataDir,
		HTTPAddr:           "127.0.0.1:0",
		BootstrapToken:     "rfboot_w89_evac_0123456789abcdef",
		AllowLocalFixtures: true,
	})
	if err != nil {
		t.Fatalf("control.New: %v", err)
	}
	if err := svc.Start(ctx); err != nil {
		t.Fatalf("svc.Start: %v", err)
	}
	defer func() { _ = svc.Shutdown(context.Background()) }()

	admin, _, err := svc.BootstrapFirstAdmin(ctx, "rfboot_w89_evac_0123456789abcdef", "w89-evac@firstprinciplelab.test", "Wave 89 Evacuation Architect", "FirstPrinciple#2026!", "Bootstrap Org")
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}
	org, err := svc.CreateOrganization(ctx, admin, "Wave 89 Blue/Green Host Evacuation Lab", "w89-evac@firstprinciplelab.test", "scale")
	if err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}

	srvA, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "sshd-w89-alpha-01", "us-east", fmt.Sprintf("127.0.0.1:%d", hostA.rpcPort), hostA.rawToken, hostA.certPEM)
	if err != nil || srvA.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer(Alpha): %+v err=%v", srvA, err)
	}
	srvB, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "sshd-w89-beta-02", "eu-central", fmt.Sprintf("127.0.0.1:%d", hostB.rpcPort), hostB.rawToken, hostB.certPEM)
	if err != nil || srvB.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer(Beta): %+v err=%v", srvB, err)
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

	proj, _ := svc.CreateProject(ctx, admin, org.OrgID, "Wave 89 Evacuation Project", "Blue/Green Volume Sync & Detach")

	// 1. Deploy RawNode + RawGo onto Host Alpha (Blue) + Steady RawGo onto Host Beta (Green)
	nodeRepoDir := filepath.Join(baseDir, "evac-node-repo")
	nodeSHA, _ := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", nodeRepoDir, svc.HostEnvironment())
	nodeRepo, _ := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", "Evac Node Repo", "fpl/w89-evac-node", nodeRepoDir, "main", "", "", false)
	nodeSvc, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "evac-node-svc",
		Framework: domain.FrameworkRawNode, CompositionMode: "mvc", RepoID: nodeRepo.RepoID, Branch: "main",
	})
	nodeEnv, _ := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: nodeSvc.ServiceID, ServerID: srvA.ServerID,
		Name: "Evac Node Prod", Kind: "production", Domain: nodeDomain, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})

	goRepoDir := filepath.Join(baseDir, "evac-go-repo")
	goSHA, _ := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawGo, "mvc", goRepoDir, svc.HostEnvironment())
	goRepo, _ := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", "Evac Go Repo", "fpl/w89-evac-go", goRepoDir, "main", "", "", false)
	goSvc, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "evac-go-svc",
		Framework: domain.FrameworkRawGo, CompositionMode: "mvc", RepoID: goRepo.RepoID, Branch: "main",
	})
	goEnv, _ := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: goSvc.ServiceID, ServerID: srvA.ServerID,
		Name: "Evac Go Prod", Kind: "production", Domain: goDomain, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})

	steadyEnv, _ := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: goSvc.ServiceID, ServerID: srvB.ServerID,
		Name: "Steady Beta Prod", Kind: "production", Domain: steadyDomain, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})

	secretNodeVal := "vault_evac_rawnode_w89_secret"
	secretGoVal := "vault_evac_rawgo_w89_secret"
	_, _ = svc.PutEnvSecret(ctx, admin, org.OrgID, nodeEnv.EnvID, "APP_SECRET", secretNodeVal)
	_, _ = svc.PutEnvSecret(ctx, admin, org.OrgID, goEnv.EnvID, "APP_SECRET", secretGoVal)
	_, _ = svc.PutEnvSecret(ctx, admin, org.OrgID, steadyEnv.EnvID, "APP_SECRET", "vault_steady_beta_w89_secret")

	for _, d := range []struct {
		env domain.Environment
		sha string
	}{
		{nodeEnv, nodeSHA},
		{goEnv, goSHA},
		{steadyEnv, goSHA},
	} {
		op, derr := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{
			OrgID: org.OrgID, EnvID: d.env.EnvID, CommitSHA: d.sha,
		})
		if derr != nil {
			t.Fatalf("TriggerDeployment(%s): %v", d.env.Name, derr)
		}
		if done := waitOp(op.OperationID); done.State != domain.OpSucceeded {
			t.Fatalf("initial deploy failed for %s: %+v", d.env.Name, done)
		}
		auto := true
		if _, terr := svc.IssueDomainTLSWithOptions(ctx, admin, control.IssueDomainTLSInput{
			OrgID: org.OrgID, EnvID: d.env.EnvID, Domain: d.env.Domain,
			IssuerMode: "acme_local_ca", ChallengeType: "http-01", ContactEmail: "ops@firstprinciplelab.test", AutoRenew: &auto,
		}); terr != nil {
			t.Fatalf("IssueDomainTLSWithOptions(%s): %v", d.env.Domain, terr)
		}
	}

	rootPool := x509.NewCertPool()
	rootPool.AddCert(svc.ActiveACMERootCertificate())

	sniClient := func(httpsPort int, sniDomain string) *http.Client {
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

	// Seed durable customer state on Host Alpha (Blue) before evacuation
	for _, seed := range []struct {
		dom  string
		key  string
		item string
	}{
		{nodeDomain, "k1", "alpha-rawnode-ledger-01"},
		{nodeDomain, "k2", "alpha-rawnode-ledger-02"},
		{goDomain, "k1", "alpha-rawgo-ledger-01"},
		{goDomain, "k2", "alpha-rawgo-ledger-02"},
	} {
		cli := sniClient(hostA.httpsPort, seed.dom)
		body, _ := json.Marshal(map[string]string{"key": seed.key, "value": seed.item})
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, "https://"+seed.dom+"/items", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		resp, rErr := cli.Do(req)
		if rErr != nil || resp.StatusCode != http.StatusCreated {
			t.Fatalf("seed POST /items on Host Alpha (%s) failed: resp=%+v err=%v", seed.dom, resp, rErr)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		cli.CloseIdleConnections()
	}

	// Start continuous TLS 1.3 SNI zero-drop prober on Host Beta's steady workload + active Blue->Green pointer!
	var activeEvacPort atomic.Int64
	activeEvacPort.Store(int64(hostA.httpsPort))

	var steadyReads, evacReads, totalDrops atomic.Int64
	stopProbe := make(chan struct{})
	var probeWG sync.WaitGroup
	probeWG.Add(2)

	go func() {
		defer probeWG.Done()
		cli := sniClient(hostB.httpsPort, steadyDomain)
		defer cli.CloseIdleConnections()
		for {
			select {
			case <-stopProbe:
				return
			default:
			}
			resp, rErr := cli.Get("https://" + steadyDomain + "/healthz")
			if rErr != nil || resp.StatusCode != http.StatusOK {
				totalDrops.Add(1)
			} else {
				_, _ = io.Copy(io.Discard, resp.Body)
				_ = resp.Body.Close()
				steadyReads.Add(1)
			}
			time.Sleep(25 * time.Millisecond)
		}
	}()

	go func() {
		defer probeWG.Done()
		for {
			select {
			case <-stopProbe:
				return
			default:
			}
			port := int(activeEvacPort.Load())
			cli := sniClient(port, nodeDomain)
			resp, rErr := cli.Get("https://" + nodeDomain + "/items")
			if rErr != nil || resp.StatusCode != http.StatusOK {
				totalDrops.Add(1)
			} else {
				raw, _ := io.ReadAll(resp.Body)
				_ = resp.Body.Close()
				if !bytes.Contains(raw, []byte("alpha-rawnode-ledger-01")) {
					totalDrops.Add(1)
				} else {
					evacReads.Add(1)
				}
			}
			cli.CloseIdleConnections()
			time.Sleep(30 * time.Millisecond)
		}
	}()

	// Execute Blue/Green Host Evacuation from Host Alpha -> Host Beta + Volume Sync + Offboarding Export + Detach!
	evacRep, err := svc.EvacuateHostWorkloadsWithVolumeSyncAndDetach(ctx, admin, control.EvacuateHostWorkloadsInput{
		OrgID:                   org.OrgID,
		SourceServerID:          srvA.ServerID,
		TargetServerID:          srvB.ServerID,
		PerformFinalDeltaSync:   true,
		ExportOffboardingBundle: true,
		DetachSourceServer:      true,
		DetachReason:            "Wave 89 zero-downtime Blue/Green evacuation to Host Beta",
	})
	if err != nil {
		t.Fatalf("EvacuateHostWorkloadsWithVolumeSyncAndDetach failed: %v", err)
	}
	// Cut traffic pointer immediately to Host Beta (Green)!
	activeEvacPort.Store(int64(hostB.httpsPort))
	time.Sleep(600 * time.Millisecond)
	close(stopProbe)
	probeWG.Wait()

	if len(evacRep.EvacuatedEnvironments) != 2 || !evacRep.SourceServerDetached || !evacRep.SourceHostAgentNotified || !evacRep.SourceVaultTokenRevoked || evacRep.OffboardingBundleSHA256 == "" {
		t.Fatalf("unexpected evacuation report: %+v", evacRep)
	}

	// Verify exported offboarding bundle never leaks raw Vault secrets!
	exportBytes, _, exErr := svc.ExportOrganizationBundle(ctx, admin, org.OrgID)
	if exErr != nil {
		t.Fatalf("ExportOrganizationBundle: %v", exErr)
	}
	if bytes.Contains(exportBytes, []byte(secretNodeVal)) || bytes.Contains(exportBytes, []byte(secretGoVal)) {
		t.Fatal("SECURITY BREACH: offboarding bundle leaked plaintext Vault secret!")
	}

	// Verify Host Beta serves BOTH evacuated workloads over strict TLS 1.3 SNI with all pre-evacuation items + new post-evacuation writes!
	for _, check := range []struct {
		dom      string
		wantItem string
		newItem  string
	}{
		{nodeDomain, "alpha-rawnode-ledger-02", "beta-green-rawnode-03"},
		{goDomain, "alpha-rawgo-ledger-02", "beta-green-rawgo-03"},
	} {
		cli := sniClient(hostB.httpsPort, check.dom)
		body, _ := json.Marshal(map[string]string{"key": "k3", "value": check.newItem})
		postReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, "https://"+check.dom+"/items", bytes.NewReader(body))
		postReq.Header.Set("Content-Type", "application/json")
		postResp, pErr := cli.Do(postReq)
		if pErr != nil || postResp.StatusCode != http.StatusCreated {
			t.Fatalf("post-evacuation POST /items on Host Beta (%s) failed: resp=%+v err=%v", check.dom, postResp, pErr)
		}
		_, _ = io.Copy(io.Discard, postResp.Body)
		_ = postResp.Body.Close()

		getResp, gErr := cli.Get("https://" + check.dom + "/items")
		if gErr != nil || getResp.StatusCode != http.StatusOK {
			t.Fatalf("post-evacuation GET /items on Host Beta (%s) failed: resp=%+v err=%v", check.dom, getResp, gErr)
		}
		rawItems, _ := io.ReadAll(getResp.Body)
		_ = getResp.Body.Close()
		cli.CloseIdleConnections()
		if !bytes.Contains(rawItems, []byte(check.wantItem)) || !bytes.Contains(rawItems, []byte(check.newItem)) {
			t.Fatalf("Host Beta (%s) missing pre- or post-evacuation items: %s", check.dom, string(rawItems))
		}
	}

	// Verify new control-plane deployments targeting detached Host Alpha fail closed with ErrServerDetached!
	ghostEnv, _ := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: goSvc.ServiceID, ServerID: srvA.ServerID,
		Name: "Detached Alpha Test", Kind: "staging", Domain: "detached.wave89.pilot.internal",
	})
	if _, detDeployErr := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{
		OrgID: org.OrgID, EnvID: ghostEnv.EnvID, CommitSHA: goSHA,
	}); !errors.Is(detDeployErr, control.ErrServerDetached) {
		t.Fatalf("expected ErrServerDetached on detached Host Alpha, got %v", detDeployErr)
	}

	// Co-verify Wave 89 KarpPratt (577th) & CherkasskyBlocking (578th) HostAgent RPCs on Host Beta!
	kpRec, err := svc.RunOrgKarpPrattCertify(ctx, admin, control.RunKarpPrattInput{
		OrgID: org.OrgID, ServerID: srvB.ServerID, ScannerName: "beta-karppratt-577", Preset: "clean_karp_pratt_realtime_lsm",
	})
	if err != nil || !kpRec.HostAgentVerified || kpRec.Verdict != "OPTIMAL" {
		t.Fatalf("Wave 89 KarpPratt HostAgent co-verification failed on Host Beta: %+v err=%v", kpRec, err)
	}
	ckRec, err := svc.RunOrgCherkasskyBlockingCertify(ctx, admin, control.RunCherkasskyBlockingInput{
		OrgID: org.OrgID, ServerID: srvB.ServerID, TopologyName: "beta-cherkassky-578", Preset: "cherkassky_goldberg_push_relabel_optimal",
	})
	if err != nil || !ckRec.HostAgentVerified || ckRec.Verdict != "OPTIMAL" {
		t.Fatalf("Wave 89 CherkasskyBlocking HostAgent co-verification failed on Host Beta: %+v err=%v", ckRec, err)
	}

	if drops := totalDrops.Load(); drops != 0 {
		t.Fatalf("expected 0 TLS 1.3 SNI drops during Blue/Green evacuation, got %d", drops)
	}
	t.Logf("SSHD_MULTIHOST_BLUEGREEN_EVACUATION_VOLUME_SYNC_DETACH_PASS: 2 envs evacuated Alpha->Beta, Alpha detached, %d steady + %d evac TLS 1.3 SNI reads / 0 drops!",
		steadyReads.Load(), evacReads.Load())
}
