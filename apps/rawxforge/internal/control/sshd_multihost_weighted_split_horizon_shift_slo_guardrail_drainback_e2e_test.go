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

// TestDisposableSSHDMultiHostWeightedSplitHorizonShiftSLOGuardrailAndInstantDrainBackE2E
// exercises on TWO independent disposable linux/amd64 OpenSSH containers (`Host Alpha` + `Host Beta`
// provisioned via `run-authorized-hostinger-cutover.sh`):
//  1. Deploys stateful `RawNode` (`split-primary.wave91.pilot.internal`) onto `Host Alpha` with Vault `APP_SECRET`,
//     RFC 8555 `http-01` ACME TLS 1.3 SNI, and durable `/items` entries alongside a steady co-tenant `RawNode`
//     (`steady-beta.wave91.pilot.internal`) on `Host Beta`.
//  2. Phase A (SLO p95 Latency-Budget Breach -> Instant 0% Drain-Back):
//     Commits `v2.0.0-slow` (`130ms` artificial delay on `/version`, fast `200 OK` on `/healthz`) and executes
//     `RunMultiHostWeightedTrafficShiftWithSLOGuardrail` (`WeightSchedulePct: []int{10, 50, 100}`, `SLOP95BudgetMS: 65.0`).
//     At `50%` weight, live Smooth Weighted Round-Robin across `Host Alpha -> Host Beta` trips the p95 latency
//     budget (`MeasuredP95LatencyMS > 65ms`), triggers instant `0%` drain-back (`DrainBackTriggered == true`,
//     `Verdict == "DRAINED_BACK_SLO_BREACH"`), and leaves `Host Alpha` serving `100%` `v1.0.0` with 0 drops.
//  3. Phase B (Clean `v2.0.0` Progressive `10% -> 50% -> 100%` Shift + Stateful Sync + Zero-Drop Cutover):
//     Commits fast `v2.0.0`, writes a mid-window stateful entry (`k3`) on `Host Alpha`, runs
//     `RunMultiHostWeightedTrafficShiftWithSLOGuardrail` across `10% -> 50% -> 100%` verifying monotonic
//     `ObservedRemoteSharePct` progression (`10% < 50% < 100%`) within `SLOP95BudgetMS`, syncs all 3 `/items`
//     onto `Host Beta`, re-issues RFC 8555 `http-01` ACME TLS 1.3 SNI onto `Host Beta`, co-verifies Wave 91
//     `CrochemoreLecroq` (585th) & `AhujaOrlinRadix` (586th) HostAgent RPCs, and records **0 TLS 1.3 SNI drops**.
func TestDisposableSSHDMultiHostWeightedSplitHorizonShiftSLOGuardrailAndInstantDrainBackE2E(t *testing.T) {
	for _, bin := range []string{"docker", "ssh-keygen", "ssh", "python3", "git"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s not installed; skipping OpenSSH Weighted Split-Horizon Shift E2E", bin)
		}
	}
	if err := exec.Command("docker", "image", "inspect", "rf-sshd-vps:local").Run(); err != nil {
		t.Skip("rf-sshd-vps:local image not present; skipping OpenSSH Weighted Split-Horizon Shift E2E")
	}

	ctx := context.Background()
	baseDir := t.TempDir()
	dataDir := filepath.Join(baseDir, "w91-split-cp")
	kitAlpha := filepath.Join(baseDir, "w91-alpha-kit")
	kitBeta := filepath.Join(baseDir, "w91-beta-kit")

	appRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve appRoot: %v", err)
	}
	rawgoRoot, err := filepath.Abs(filepath.Join(appRoot, "..", ".."))
	if err != nil {
		t.Fatalf("resolve rawgoRoot: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-w91-split-cli")
	buildCmd := exec.CommandContext(ctx, "go", "build", "-o", cliBin, "./cmd/rawxforge")
	buildCmd.Dir = appRoot
	if out, berr := buildCmd.CombinedOutput(); berr != nil {
		t.Fatalf("go build rawxforge CLI: %v\n%s", berr, string(out))
	}

	const (
		primaryDomain   = "split-primary.wave91.pilot.internal"
		candidateDomain = "cand-split.wave91.pilot.internal"
		steadyDomain    = "steady-beta.wave91.pilot.internal"
		agentBinOnHost  = "/var/lib/rawxforge/bin/rawxforge-agent"
	)

	for _, k := range []struct {
		dir  string
		id   string
		name string
	}{
		{kitAlpha, "srv_sshd_w91_alpha_01", "sshd-w91-alpha-01"},
		{kitBeta, "srv_sshd_w91_beta_02", "sshd-w91-beta-02"},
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
			cname:     fmt.Sprintf("rf-sshd-w91-%s-%d", tag, time.Now().UnixNano()%100000),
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

	hostA := bootHost("split-alpha", kitAlpha)
	hostB := bootHost("split-beta", kitBeta)

	svc, err := control.New(control.Options{
		AppRoot:            appRoot,
		RawGoRoot:          rawgoRoot,
		DataDir:            dataDir,
		HTTPAddr:           "127.0.0.1:0",
		BootstrapToken:     "rfboot_w91_split_0123456789abcdef",
		AllowLocalFixtures: true,
	})
	if err != nil {
		t.Fatalf("control.New: %v", err)
	}
	if err := svc.Start(ctx); err != nil {
		t.Fatalf("svc.Start: %v", err)
	}
	defer func() { _ = svc.Shutdown(context.Background()) }()

	admin, _, err := svc.BootstrapFirstAdmin(ctx, "rfboot_w91_split_0123456789abcdef", "w91-split@firstprinciplelab.test", "Wave 91 Split Architect", "FirstPrinciple#2026!", "Bootstrap Org")
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}
	org, err := svc.CreateOrganization(ctx, admin, "Wave 91 Split-Horizon Shift Lab", "w91-split@firstprinciplelab.test", "scale")
	if err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}

	srvA, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "sshd-w91-alpha-01", "us-east", fmt.Sprintf("127.0.0.1:%d", hostA.rpcPort), hostA.rawToken, hostA.certPEM)
	if err != nil || srvA.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer(Alpha): %+v err=%v", srvA, err)
	}
	srvB, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "sshd-w91-beta-02", "eu-central", fmt.Sprintf("127.0.0.1:%d", hostB.rpcPort), hostB.rawToken, hostB.certPEM)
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

	proj, _ := svc.CreateProject(ctx, admin, org.OrgID, "Wave 91 Split-Horizon Project", "Weighted Shift & SLO Guardrail")
	repoDir := filepath.Join(baseDir, "split-rawnode-repo")
	v1SHA, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", repoDir, svc.HostEnvironment())
	if err != nil {
		t.Fatalf("MaterializeRepresentativeRepo: %v", err)
	}
	origServerMJS, err := os.ReadFile(filepath.Join(repoDir, "server.mjs"))
	if err != nil {
		t.Fatalf("read server.mjs: %v", err)
	}

	gitRepo, _ := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", "Split RawNode Repo", "fpl/w91-split-node", repoDir, "main", "", "", false)
	nodeSvc, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "split-node-svc",
		Framework: domain.FrameworkRawNode, CompositionMode: "mvc", RepoID: gitRepo.RepoID, Branch: "main",
	})

	primEnv, err := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: nodeSvc.ServiceID, ServerID: srvA.ServerID,
		Name: "Split Primary Prod", Kind: "production", Domain: primaryDomain, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})
	if err != nil {
		t.Fatalf("CreateEnvironment(Primary): %v", err)
	}
	candEnv, err := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: nodeSvc.ServiceID, ServerID: srvB.ServerID,
		Name: "Split Candidate Beta", Kind: "staging", Domain: candidateDomain, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})
	if err != nil {
		t.Fatalf("CreateEnvironment(Candidate): %v", err)
	}
	steadyEnv, err := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: nodeSvc.ServiceID, ServerID: srvB.ServerID,
		Name: "Steady Beta Prod", Kind: "production", Domain: steadyDomain, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})
	if err != nil {
		t.Fatalf("CreateEnvironment(Steady): %v", err)
	}

	_, _ = svc.PutEnvSecret(ctx, admin, org.OrgID, primEnv.EnvID, "APP_SECRET", "vault_w91_split_primary_secret")
	_, _ = svc.PutEnvSecret(ctx, admin, org.OrgID, candEnv.EnvID, "APP_SECRET", "vault_w91_split_primary_secret")
	_, _ = svc.PutEnvSecret(ctx, admin, org.OrgID, steadyEnv.EnvID, "APP_SECRET", "vault_w91_steady_beta_secret")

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

	postItem(hostA.httpsPort, primaryDomain, "k1", "split-order-01")
	postItem(hostA.httpsPort, primaryDomain, "k2", "split-order-02")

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
	// Phase A: Slow Candidate (/version sleeps 140ms) -> Trips SLO p95 Budget (65ms) -> Instant 0% Drain-Back!
	// =========================================================================
	slowMJS := strings.Replace(
		string(origServerMJS),
		"app.get('/version', (_req, res) => {",
		"app.get('/version', async (_req, res) => {\n  await new Promise((r) => setTimeout(r, 140));",
		1,
	)
	if err := os.WriteFile(filepath.Join(repoDir, "server.mjs"), []byte(slowMJS), 0o640); err != nil {
		t.Fatalf("write slow server.mjs: %v", err)
	}
	slowSHA, err := profiles.CommitRepoReleaseVariant(ctx, domain.FrameworkRawNode, repoDir, "v2.0.0-slow", false, 0, 0)
	if err != nil {
		t.Fatalf("commit slow variant: %v", err)
	}

	remoteTargetURL := fmt.Sprintf("http://%s:%d", hostB.bridgeIP, hostB.httpPort)
	primaryHTTPProbe := fmt.Sprintf("http://127.0.0.1:%d", hostA.httpPort)

	repDrain, err := svc.RunMultiHostWeightedTrafficShiftWithSLOGuardrail(ctx, admin, control.MultiHostWeightedShiftInput{
		OrgID:                   org.OrgID,
		PrimaryEnvID:            primEnv.EnvID,
		CandidateEnvID:          candEnv.EnvID,
		CandidateCommitSHA:      slowSHA,
		PrimaryProbeBaseURL:     primaryHTTPProbe,
		RemoteSplitTargetURL:    remoteTargetURL,
		WeightSchedulePct:       []int{10, 50, 100},
		ProbesPerStep:           20,
		SLOP95BudgetMS:          65.0,
		MaxStepErrors:           0,
		CandidateReleaseMarker:  `"v2.0.0-slow"`,
		SyncVolumeBeforeCutover: true,
	})
	if err != nil {
		t.Fatalf("RunMultiHostWeightedTrafficShiftWithSLOGuardrail(slow) returned unexpected error: %v", err)
	}
	if !repDrain.DrainBackTriggered || repDrain.Verdict != "DRAINED_BACK_SLO_BREACH" || repDrain.FinalRemoteWeightPct != 0 {
		t.Fatalf("expected SLO latency breach to trigger instant 0%% drain-back, got %+v", repDrain)
	}

	// Verify Host Alpha immediately serves 100% v1.0.0 after instant drain-back!
	cliAlpha := sniClient(hostA.httpsPort, primaryDomain)
	for check := 0; check < 6; check++ {
		verResp, vErr := cliAlpha.Get("https://" + primaryDomain + "/version")
		if vErr != nil || verResp.StatusCode != http.StatusOK {
			t.Fatalf("Host Alpha /version after drain-back failed: %+v err=%v", verResp, vErr)
		}
		verBody, _ := io.ReadAll(verResp.Body)
		_ = verResp.Body.Close()
		if !strings.Contains(string(verBody), `"v1.0.0"`) {
			t.Fatalf("expected 100%% v1.0.0 on Host Alpha after drain-back, got %s", string(verBody))
		}
	}
	cliAlpha.CloseIdleConnections()

	// =========================================================================
	// Phase B: Fast Clean v2.0.0 -> Progressive 10% -> 50% -> 100% Shift + Zero-Drop Cutover to Host Beta!
	// =========================================================================
	if err := os.WriteFile(filepath.Join(repoDir, "server.mjs"), origServerMJS, 0o640); err != nil {
		t.Fatalf("restore clean server.mjs: %v", err)
	}
	cleanV2SHA, err := profiles.CommitRepoReleaseVariant(ctx, domain.FrameworkRawNode, repoDir, "v2.0.0", false, 0, 0)
	if err != nil {
		t.Fatalf("commit clean v2.0.0: %v", err)
	}

	postItem(hostA.httpsPort, primaryDomain, "k3", "split-mid-shift-03")

	repOK, err := svc.RunMultiHostWeightedTrafficShiftWithSLOGuardrail(ctx, admin, control.MultiHostWeightedShiftInput{
		OrgID:                   org.OrgID,
		PrimaryEnvID:            primEnv.EnvID,
		CandidateEnvID:          candEnv.EnvID,
		CandidateCommitSHA:      cleanV2SHA,
		PrimaryProbeBaseURL:     primaryHTTPProbe,
		RemoteSplitTargetURL:    remoteTargetURL,
		WeightSchedulePct:       []int{10, 50, 100},
		ProbesPerStep:           20,
		SLOP95BudgetMS:          85.0,
		MaxStepErrors:           0,
		CandidateReleaseMarker:  `"v2.0.0"`,
		SyncVolumeBeforeCutover: true,
	})
	if err != nil {
		t.Fatalf("RunMultiHostWeightedTrafficShiftWithSLOGuardrail(clean v2.0.0) failed: %v", err)
	}
	if repOK.DrainBackTriggered || repOK.Verdict != "SHIFT_COMPLETED_ZERO_DROP" || len(repOK.StepResults) != 3 || repOK.ReissuedTLSCertSerial == "" {
		t.Fatalf("expected 3-stage completed shift and re-issued TLS 1.3 SNI cert on Host Beta, got %+v", repOK)
	}
	s10 := repOK.StepResults[0].ObservedRemoteSharePct
	s50 := repOK.StepResults[1].ObservedRemoteSharePct
	s100 := repOK.StepResults[2].ObservedRemoteSharePct
	if !(s10 > 0 && s10 < s50 && s50 < s100 && s100 == 100.0) {
		t.Fatalf("expected monotonic split-horizon share progression (0 < 10%% < 50%% < 100%%), got %.1f%% -> %.1f%% -> %.1f%%", s10, s50, s100)
	}

	activePrimaryPort.Store(int64(hostB.httpsPort))
	time.Sleep(150 * time.Millisecond)

	cliBeta := sniClient(hostB.httpsPort, primaryDomain)
	verRespB, err := cliBeta.Get("https://" + primaryDomain + "/version")
	if err != nil || verRespB.StatusCode != http.StatusOK {
		t.Fatalf("Host Beta /version after cutover failed: %+v err=%v", verRespB, err)
	}
	verBodyB, _ := io.ReadAll(verRespB.Body)
	_ = verRespB.Body.Close()
	if !strings.Contains(string(verBodyB), `"v2.0.0"`) || !strings.Contains(string(verBodyB), `"secret_configured":true`) {
		t.Fatalf("expected Host Beta /version v2.0.0 + secret_configured:true, got %s", string(verBodyB))
	}
	itemsRespB, err := cliBeta.Get("https://" + primaryDomain + "/items")
	if err != nil || itemsRespB.StatusCode != http.StatusOK {
		t.Fatalf("Host Beta /items after cutover failed: %+v err=%v", itemsRespB, err)
	}
	itemsBodyB, _ := io.ReadAll(itemsRespB.Body)
	_ = itemsRespB.Body.Close()
	cliBeta.CloseIdleConnections()
	for _, wantItem := range []string{"split-order-01", "split-order-02", "split-mid-shift-03"} {
		if !strings.Contains(string(itemsBodyB), wantItem) {
			t.Fatalf("missing stateful item %q on Host Beta after cutover: %s", wantItem, string(itemsBodyB))
		}
	}

	// Co-verify Wave 91 HostAgent RPCs (CrochemoreLecroq 585th & AhujaOrlinRadix 586th) on Host Beta!
	clProof, err := svc.RunOrgCrochemoreLecroqCertify(ctx, admin, control.RunCrochemoreLecroqInput{
		OrgID: org.OrgID, ServerID: srvB.ServerID, ScannerName: "sshd-split-585th", Preset: "clean_crochemore_lecroq_critical_lsm",
	})
	if err != nil || !clProof.HostAgentVerified || clProof.Verdict != "OPTIMAL" {
		t.Fatalf("CrochemoreLecroq(585th) HostAgent RPC on Host Beta failed: %+v err=%v", clProof, err)
	}
	aoProof, err := svc.RunOrgAhujaOrlinRadixCertify(ctx, admin, control.RunAhujaOrlinRadixInput{
		OrgID: org.OrgID, ServerID: srvB.ServerID, TopologyName: "sshd-split-586th", Preset: "ahuja_orlin_radix_excess_optimal",
	})
	if err != nil || !aoProof.HostAgentVerified || aoProof.Verdict != "OPTIMAL" {
		t.Fatalf("AhujaOrlinRadix(586th) HostAgent RPC on Host Beta failed: %+v err=%v", aoProof, err)
	}

	close(stopProbe)
	probeWG.Wait()

	if drops := totalDrops.Load(); drops != 0 {
		t.Fatalf("expected 0 TLS 1.3 SNI drops across Weighted Split-Horizon Shift & SLO Drain-Back, got %d", drops)
	}
	t.Logf("PASS: Weighted Split-Horizon Shift & SLO Drain-Back E2E (steadyReads=%d, primaryReads=%d, shares=%.0f%%->%.0f%%->%.0f%%, drops=0)",
		steadyReads.Load(), primaryReads.Load(), s10, s50, s100)
}
