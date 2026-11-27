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

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/control"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/profiles"
)

// TestDisposableSSHDMultiHostStatefulCanaryShadowReplayDivergentGateAndZeroDropCutoverE2E
// exercises on TWO independent disposable linux/amd64 OpenSSH containers (`Host Alpha` + `Host Beta`
// enrolled via `run-authorized-hostinger-cutover.sh`):
//  1. Deploys stateful `RawNode` (`shadow-primary.wave90.pilot.internal`) onto `Host Alpha` with Vault `APP_SECRET`,
//     RFC 8555 `http-01` ACME TLS 1.3 SNI, and durable `/items` state, plus a steady co-tenant `RawNode`
//     (`steady-beta.wave90.pilot.internal`) on `Host Beta`.
//  2. Phase A (Divergent Canary Gate Abort): Commits a regressed `v2.0.0-divergent` candidate where `/healthz`
//     passes (`200 OK`) so `CandidateEnv` stages on `Host Beta`, while `/version` returns `500 Internal Server Error`.
//     `RunCrossHostShadowReplayAndCutover` mirrors live traffic from `Host Alpha -> Host Beta`, detects
//     `StatusMismatchTotal > 0` with zero client-facing errors on `Host Alpha`, aborts cutover
//     (`Verdict == "ABORTED_SHADOW_DIVERGENCE"`), and leaves `PrimaryEnv` serving `v1.0.0` on `Host Alpha`.
//  3. Phase B (Clean `v2.0.0` Shadow Parity + Mid-Window Stateful Write + Instant Zero-Drop Cutover):
//     Restores clean `v2.0.0`, writes an additional stateful item (`k3`) on `Host Alpha`, and executes
//     `RunCrossHostShadowReplayAndCutover` (`VerifyStatefulItemsParity: true`, `PerformFinalDeltaSync: true`),
//     verifying `StatusMismatchTotal == 0`, `ShadowErrorTotal == 0`, delta volume sync of all 3 `/items` onto
//     `Host Beta`, RFC 8555 ACME TLS 1.3 SNI re-issuance onto `Host Beta`, Wave 90 `SimonAutomaton` (581st) &
//     `OrlinScaling` (582nd) HostAgent RPC co-verification on `Host Beta`, and **0 TLS 1.3 SNI drops**!
func TestDisposableSSHDMultiHostStatefulCanaryShadowReplayDivergentGateAndZeroDropCutoverE2E(t *testing.T) {
	for _, bin := range []string{"docker", "ssh-keygen", "ssh", "python3", "git"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s not installed; skipping OpenSSH Cross-Host Shadow Replay & Cutover E2E", bin)
		}
	}
	if err := exec.Command("docker", "image", "inspect", "rf-sshd-vps:local").Run(); err != nil {
		t.Skip("rf-sshd-vps:local image not present; skipping OpenSSH Cross-Host Shadow Replay & Cutover E2E")
	}

	ctx := context.Background()
	baseDir := t.TempDir()
	dataDir := filepath.Join(baseDir, "w90-shadow-cp")
	kitAlpha := filepath.Join(baseDir, "w90-alpha-kit")
	kitBeta := filepath.Join(baseDir, "w90-beta-kit")

	appRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve appRoot: %v", err)
	}
	rawgoRoot, err := filepath.Abs(filepath.Join(appRoot, "..", ".."))
	if err != nil {
		t.Fatalf("resolve rawgoRoot: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-w90-shadow-cli")
	buildCmd := exec.CommandContext(ctx, "go", "build", "-o", cliBin, "./cmd/rawxforge")
	buildCmd.Dir = appRoot
	if out, berr := buildCmd.CombinedOutput(); berr != nil {
		t.Fatalf("go build rawxforge CLI: %v\n%s", berr, string(out))
	}

	const (
		primaryDomain   = "shadow-primary.wave90.pilot.internal"
		candidateDomain = "cand-shadow.wave90.pilot.internal"
		steadyDomain    = "steady-beta.wave90.pilot.internal"
		agentBinOnHost  = "/var/lib/rawxforge/bin/rawxforge-agent"
	)

	for _, k := range []struct {
		dir  string
		id   string
		name string
	}{
		{kitAlpha, "srv_sshd_w90_alpha_01", "sshd-w90-alpha-01"},
		{kitBeta, "srv_sshd_w90_beta_02", "sshd-w90-beta-02"},
	} {
		if out, err := exec.CommandContext(ctx, cliBin,
			"pilot-kit",
			"--app-root", appRoot,
			"--data-dir", dataDir,
			"--out", k.dir,
			"--server-id", k.id,
			"--name", k.name,
			"--arch", "amd64",
			"--pilot-domain", primaryDomain,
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
		bridgeIP  string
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
			cname:     fmt.Sprintf("rf-sshd-w90-%s-%d", tag, time.Now().UnixNano()%100000),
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

		ipOut, err := exec.Command("docker", "inspect", "-f", "{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}", h.cname).CombinedOutput()
		if err != nil || strings.TrimSpace(string(ipOut)) == "" {
			t.Fatalf("docker inspect bridge IP (%s): %v (%s)", h.cname, err, string(ipOut))
		}
		h.bridgeIP = strings.TrimSpace(string(ipOut))

		authBootstrap := fmt.Sprintf(
			"mkdir -p /root/.ssh && chmod 700 /root/.ssh && printf '%%s\\n' %q >/root/.ssh/authorized_keys && chmod 600 /root/.ssh/authorized_keys",
			strings.TrimSpace(string(pubKeyBytes)),
		)
		if out, err := exec.CommandContext(ctx, "docker", "exec", h.cname, "sh", "-c", authBootstrap).CombinedOutput(); err != nil {
			t.Fatalf("authorize ssh key on %s: %v (%s)", h.cname, err, string(out))
		}
		for time.Now().Before(time.Now().Add(20 * time.Second)) {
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

	hostA := bootHost("shadow-alpha", kitAlpha)
	hostB := bootHost("shadow-beta", kitBeta)

	// Map candidateDomain -> Host Beta's bridge IP inside Host Alpha so Host Alpha's ShadowRegistry
	// mirrors directly across the Docker bridge with the exact candidate Host header!
	hostsEntryCmd := fmt.Sprintf("printf '%s %s\\n' >> /etc/hosts", hostB.bridgeIP, candidateDomain)
	if out, err := exec.CommandContext(ctx, "docker", "exec", hostA.cname, "sh", "-c", hostsEntryCmd).CombinedOutput(); err != nil {
		t.Fatalf("append /etc/hosts on %s: %v (%s)", hostA.cname, err, string(out))
	}

	svc, err := control.New(control.Options{
		AppRoot:            appRoot,
		RawGoRoot:          rawgoRoot,
		DataDir:            dataDir,
		HTTPAddr:           "127.0.0.1:0",
		BootstrapToken:     "rfboot_w90_shadow_0123456789abcdef",
		AllowLocalFixtures: true,
	})
	if err != nil {
		t.Fatalf("control.New: %v", err)
	}
	if err := svc.Start(ctx); err != nil {
		t.Fatalf("svc.Start: %v", err)
	}
	defer func() { _ = svc.Shutdown(context.Background()) }()

	admin, _, err := svc.BootstrapFirstAdmin(ctx, "rfboot_w90_shadow_0123456789abcdef", "w90-shadow@firstprinciplelab.test", "Wave 90 Shadow Architect", "FirstPrinciple#2026!", "Bootstrap Org")
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}
	org, err := svc.CreateOrganization(ctx, admin, "Wave 90 Cross-Host Shadow Replay Lab", "w90-shadow@firstprinciplelab.test", "scale")
	if err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}

	srvA, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "sshd-w90-alpha-01", "us-east", fmt.Sprintf("127.0.0.1:%d", hostA.rpcPort), hostA.rawToken, hostA.certPEM)
	if err != nil || srvA.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer(Alpha): %+v err=%v", srvA, err)
	}
	srvB, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "sshd-w90-beta-02", "eu-central", fmt.Sprintf("127.0.0.1:%d", hostB.rpcPort), hostB.rawToken, hostB.certPEM)
	if err != nil || srvB.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer(Beta): %+v err=%v", srvB, err)
	}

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

	proj, _ := svc.CreateProject(ctx, admin, org.OrgID, "Wave 90 Shadow Replay Project", "Cross-Host Shadow & Zero-Drop Cutover")

	repoDir := filepath.Join(baseDir, "shadow-rawnode-repo")
	v1SHA, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", repoDir, svc.HostEnvironment())
	if err != nil {
		t.Fatalf("MaterializeRepresentativeRepo: %v", err)
	}
	origServerMJS, err := os.ReadFile(filepath.Join(repoDir, "server.mjs"))
	if err != nil {
		t.Fatalf("read original server.mjs: %v", err)
	}

	gitRepo, _ := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", "Shadow RawNode Repo", "fpl/w90-shadow-node", repoDir, "main", "", "", false)
	nodeSvc, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "shadow-node-svc",
		Framework: domain.FrameworkRawNode, CompositionMode: "mvc", RepoID: gitRepo.RepoID, Branch: "main",
	})

	primEnv, _ := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: nodeSvc.ServiceID, ServerID: srvA.ServerID,
		Name: "Shadow Primary Prod", Kind: "production", Domain: primaryDomain, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})
	candEnv, _ := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: nodeSvc.ServiceID, ServerID: srvB.ServerID,
		Name: "Shadow Canary Beta", Kind: "staging", Domain: candidateDomain, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})
	steadyEnv, _ := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: nodeSvc.ServiceID, ServerID: srvB.ServerID,
		Name: "Steady Beta Prod", Kind: "production", Domain: steadyDomain, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})

	_, _ = svc.PutEnvSecret(ctx, admin, org.OrgID, primEnv.EnvID, "APP_SECRET", "vault_w90_shadow_primary_secret")
	_, _ = svc.PutEnvSecret(ctx, admin, org.OrgID, candEnv.EnvID, "APP_SECRET", "vault_w90_shadow_primary_secret")
	_, _ = svc.PutEnvSecret(ctx, admin, org.OrgID, steadyEnv.EnvID, "APP_SECRET", "vault_w90_steady_beta_secret")

	for _, dep := range []domain.Environment{primEnv, steadyEnv} {
		op, derr := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{
			OrgID: org.OrgID, EnvID: dep.EnvID, CommitSHA: v1SHA,
		})
		if derr != nil {
			t.Fatalf("TriggerDeployment(%s): %v", dep.Name, derr)
		}
		if done := waitOp(op.OperationID); done.State != domain.OpSucceeded {
			t.Fatalf("initial deploy failed for %s: %+v", dep.Name, done)
		}
		auto := true
		if _, terr := svc.IssueDomainTLSWithOptions(ctx, admin, control.IssueDomainTLSInput{
			OrgID: org.OrgID, EnvID: dep.EnvID, Domain: dep.Domain,
			IssuerMode: "acme_local_ca", ChallengeType: "http-01", ContactEmail: "ops@firstprinciplelab.test", AutoRenew: &auto,
		}); terr != nil {
			t.Fatalf("IssueDomainTLS(%s): %v", dep.Domain, terr)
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

	postItem := func(httpsPort int, dom, k, v string) {
		t.Helper()
		cli := sniClient(httpsPort, dom)
		defer cli.CloseIdleConnections()
		body, _ := json.Marshal(map[string]string{"key": k, "value": v})
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, "https://"+dom+"/items", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		resp, rErr := cli.Do(req)
		if rErr != nil || resp.StatusCode != http.StatusCreated {
			t.Fatalf("POST /items (%s=%s) failed: resp=%+v err=%v", k, v, resp, rErr)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
	}

	postItem(hostA.httpsPort, primaryDomain, "k1", "alpha-order-01")
	postItem(hostA.httpsPort, primaryDomain, "k2", "alpha-order-02")

	// Start continuous TLS 1.3 SNI zero-drop probers on SteadyEnv + active PrimaryEnv upstream!
	var activePrimaryPort atomic.Int64
	activePrimaryPort.Store(int64(hostA.httpsPort))

	var steadyReads, primaryReads, totalDrops atomic.Int64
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
			port := int(activePrimaryPort.Load())
			cli := sniClient(port, primaryDomain)
			resp, rErr := cli.Get("https://" + primaryDomain + "/healthz")
			if rErr != nil || resp.StatusCode != http.StatusOK {
				totalDrops.Add(1)
			} else {
				_, _ = io.Copy(io.Discard, resp.Body)
				_ = resp.Body.Close()
				primaryReads.Add(1)
			}
			cli.CloseIdleConnections()
			time.Sleep(30 * time.Millisecond)
		}
	}()

	// =========================================================================
	// Phase A: Divergent Canary Candidate (/healthz 200 OK, /version 500) -> Gate ABORTS Cutover!
	// =========================================================================
	regressedMJS := strings.Replace(
		string(origServerMJS),
		"app.get('/version', (_req, res) => {",
		"app.get('/version', (_req, res) => {\n  return res.status(500).json({ ok: false, error: 'shadow_canary_regression' });",
		1,
	)
	if err := os.WriteFile(filepath.Join(repoDir, "server.mjs"), []byte(regressedMJS), 0o640); err != nil {
		t.Fatalf("write regressed server.mjs: %v", err)
	}
	divergentSHA, err := profiles.CommitRepoReleaseVariant(ctx, domain.FrameworkRawNode, repoDir, "v2.0.0-divergent", false, 0, 0)
	if err != nil {
		t.Fatalf("commit divergent variant: %v", err)
	}

	shadowURL := fmt.Sprintf("http://%s:%d", candidateDomain, hostB.httpPort)
	primaryHTTPProbe := fmt.Sprintf("http://127.0.0.1:%d", hostA.httpPort)
	candDirectHTTPProbe := fmt.Sprintf("http://127.0.0.1:%d", hostB.httpPort)

	repAbort, err := svc.RunCrossHostShadowReplayAndCutover(ctx, admin, control.CrossHostShadowCutoverInput{
		OrgID:                     org.OrgID,
		PrimaryEnvID:              primEnv.EnvID,
		CandidateEnvID:            candEnv.EnvID,
		CandidateCommitSHA:        divergentSHA,
		PrimaryProbeBaseURL:       primaryHTTPProbe,
		CandidateDirectProbeURL:   candDirectHTTPProbe,
		ShadowTargetURL:           shadowURL,
		ReplayPaths:               []string{"/healthz", "/version", "/items"},
		ReplayIterations:          6,
		VerifyStatefulItemsParity: true,
		PerformFinalDeltaSync:     true,
	})
	if err != nil {
		t.Fatalf("RunCrossHostShadowReplayAndCutover(divergent) returned unexpected error: %v", err)
	}
	if !repAbort.CutoverAborted || repAbort.Verdict != "ABORTED_SHADOW_DIVERGENCE" || repAbort.StatusMismatchTotal < 6 {
		t.Fatalf("expected divergent shadow candidate to abort cutover with >=6 status mismatches, got %+v", repAbort)
	}

	// Verify Host Alpha is STILL serving v1.0.0 cleanly over TLS 1.3 SNI!
	cliAlpha := sniClient(hostA.httpsPort, primaryDomain)
	verRespA, err := cliAlpha.Get("https://" + primaryDomain + "/version")
	if err != nil || verRespA.StatusCode != http.StatusOK {
		t.Fatalf("Host Alpha /version after aborted cutover failed: resp=%+v err=%v", verRespA, err)
	}
	verBodyA, _ := io.ReadAll(verRespA.Body)
	_ = verRespA.Body.Close()
	cliAlpha.CloseIdleConnections()
	if !strings.Contains(string(verBodyA), `"v1.0.0"`) {
		t.Fatalf("expected Host Alpha to still serve v1.0.0 after aborted cutover, got %s", string(verBodyA))
	}

	// =========================================================================
	// Phase B: Clean v2.0.0 Candidate + Mid-Window Stateful Write + Zero-Drop Cutover to Host Beta!
	// =========================================================================
	if err := os.WriteFile(filepath.Join(repoDir, "server.mjs"), origServerMJS, 0o640); err != nil {
		t.Fatalf("restore clean server.mjs: %v", err)
	}
	cleanV2SHA, err := profiles.CommitRepoReleaseVariant(ctx, domain.FrameworkRawNode, repoDir, "v2.0.0", false, 0, 0)
	if err != nil {
		t.Fatalf("commit clean v2.0.0: %v", err)
	}

	// Write a third stateful item on Host Alpha before clean shadow replay & delta sync!
	postItem(hostA.httpsPort, primaryDomain, "k3", "alpha-mid-shadow-03")

	repOK, err := svc.RunCrossHostShadowReplayAndCutover(ctx, admin, control.CrossHostShadowCutoverInput{
		OrgID:                     org.OrgID,
		PrimaryEnvID:              primEnv.EnvID,
		CandidateEnvID:            candEnv.EnvID,
		CandidateCommitSHA:        cleanV2SHA,
		PrimaryProbeBaseURL:       primaryHTTPProbe,
		CandidateDirectProbeURL:   candDirectHTTPProbe,
		ShadowTargetURL:           shadowURL,
		ReplayPaths:               []string{"/healthz", "/version", "/items"},
		ReplayIterations:          6,
		VerifyStatefulItemsParity: true,
		PerformFinalDeltaSync:     true,
	})
	if err != nil {
		t.Fatalf("RunCrossHostShadowReplayAndCutover(clean v2.0.0) failed: %v", err)
	}
	if repOK.CutoverAborted || repOK.Verdict != "PROMOTED_ZERO_DROP_CUTOVER" || repOK.StatusMismatchTotal != 0 || repOK.ShadowErrorTotal != 0 {
		t.Fatalf("expected clean shadow cutover with 0 status/shadow errors, got %+v", repOK)
	}
	if !repOK.StatefulItemsMatched || repOK.StatefulItemsCount != 3 || repOK.ReissuedTLSCertSerial == "" {
		t.Fatalf("expected 3 matched stateful items and re-issued TLS 1.3 SNI serial on Host Beta, got %+v", repOK)
	}

	// Switch client DNS/upstream pointer atomically to Host Beta's HTTPS port!
	activePrimaryPort.Store(int64(hostB.httpsPort))
	time.Sleep(150 * time.Millisecond)

	// Verify Host Beta serves v2.0.0 + APP_SECRET + all 3 stateful items over strict TLS 1.3 SNI!
	cliBeta := sniClient(hostB.httpsPort, primaryDomain)
	verRespB, err := cliBeta.Get("https://" + primaryDomain + "/version")
	if err != nil || verRespB.StatusCode != http.StatusOK {
		t.Fatalf("Host Beta /version after cutover failed: resp=%+v err=%v", verRespB, err)
	}
	verBodyB, _ := io.ReadAll(verRespB.Body)
	_ = verRespB.Body.Close()
	if !strings.Contains(string(verBodyB), `"v2.0.0"`) || !strings.Contains(string(verBodyB), `"secret_configured":true`) {
		t.Fatalf("expected Host Beta /version to report v2.0.0 and secret_configured:true, got %s", string(verBodyB))
	}

	itemsRespB, err := cliBeta.Get("https://" + primaryDomain + "/items")
	if err != nil || itemsRespB.StatusCode != http.StatusOK {
		t.Fatalf("Host Beta /items after cutover failed: resp=%+v err=%v", itemsRespB, err)
	}
	itemsBodyB, _ := io.ReadAll(itemsRespB.Body)
	_ = itemsRespB.Body.Close()
	cliBeta.CloseIdleConnections()
	for _, wantItem := range []string{"alpha-order-01", "alpha-order-02", "alpha-mid-shadow-03"} {
		if !strings.Contains(string(itemsBodyB), wantItem) {
			t.Fatalf("missing stateful item %q on Host Beta after cutover: %s", wantItem, string(itemsBodyB))
		}
	}

	// Co-verify Wave 90 HostAgent RPCs (SimonAutomaton 581st & OrlinScaling 582nd) on Host Beta!
	smProof, err := svc.RunOrgSimonAutomatonCertify(ctx, admin, control.RunSimonAutomatonInput{
		OrgID: org.OrgID, ServerID: srvB.ServerID, ScannerName: "sshd-shadow-581st", Preset: "clean_simon_hancart_sparse_lsm",
	})
	if err != nil || !smProof.HostAgentVerified || smProof.Verdict != "OPTIMAL" {
		t.Fatalf("SimonAutomaton(581st) HostAgent RPC on Host Beta failed: %+v err=%v", smProof, err)
	}
	osProof, err := svc.RunOrgOrlinScalingCertify(ctx, admin, control.RunOrlinScalingInput{
		OrgID: org.OrgID, ServerID: srvB.ServerID, TopologyName: "sshd-shadow-582nd", Preset: "orlin_abundant_arc_scaling_optimal",
	})
	if err != nil || !osProof.HostAgentVerified || osProof.Verdict != "OPTIMAL" {
		t.Fatalf("OrlinScaling(582nd) HostAgent RPC on Host Beta failed: %+v err=%v", osProof, err)
	}

	close(stopProbe)
	probeWG.Wait()

	if drops := totalDrops.Load(); drops != 0 {
		t.Fatalf("expected 0 TLS 1.3 SNI drops across Cross-Host Shadow Replay & Cutover, got %d", drops)
	}
	t.Logf("PASS: Cross-Host Shadow Replay & Zero-Drop Cutover E2E (steadyReads=%d, primaryReads=%d, mirrored=%d, drops=0)",
		steadyReads.Load(), primaryReads.Load(), repOK.MirroredTotal)
}
