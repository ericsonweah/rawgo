package control_test

import (
	"bytes"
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

// TestDisposableSSHDMultiHostCanaryWeightOutlierEjectionAndZeroDropRollbackE2E exercises:
//  1. Two independent disposable linux/amd64 OpenSSH hosts (`Host Alpha` + `Host Beta`) enrolled via `run-authorized-hostinger-cutover.sh`.
//  2. Multi-host cluster pool (`UpdateEnvironmentClusterPool`, `rollingBatchSize = 1`) serving `RawNode` (`rawnode/v1`) as non-root `rawxapp` behind RFC 8555 ACME TLS 1.3 SNI `443`.
//  3. Progressive weighted canary advancement (`10% -> 50% -> 100%` via `EvaluateEnvironmentCanary`) under continuous TLS 1.3 SNI load with zero dropped requests.
//  4. Unhealthy canary telemetry SLO breach triggering automatic zero-drop `AbortCanaryRelease` rollback back to `100%` stable `v2.0.0` across both OpenSSH hosts.
//  5. Single-host degradation on `Host Beta` detected via `ProbeEnvironmentCluster` (`outlier_ejected`, `1/2 cluster hosts ejected as unhealthy outliers`) while `Host Alpha` stays `healthy` serving `200 OK` over TLS 1.3 SNI.
func TestDisposableSSHDMultiHostCanaryWeightOutlierEjectionAndZeroDropRollbackE2E(t *testing.T) {
	for _, bin := range []string{"docker", "ssh-keygen", "ssh"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s not installed; skipping multi-host OpenSSH canary + outlier ejection E2E", bin)
		}
	}
	if err := exec.Command("docker", "image", "inspect", "rf-sshd-vps:local").Run(); err != nil {
		t.Skip("rf-sshd-vps:local image not present; skipping multi-host OpenSSH canary + outlier ejection E2E")
	}

	ctx := context.Background()
	baseDir := t.TempDir()
	dataDir := filepath.Join(baseDir, "canary-control-data")
	kitAlpha := filepath.Join(baseDir, "canary-alpha-kit")
	kitBeta := filepath.Join(baseDir, "canary-beta-kit")

	appRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve appRoot: %v", err)
	}
	rawgoRoot, err := filepath.Abs(filepath.Join(appRoot, "..", ".."))
	if err != nil {
		t.Fatalf("resolve rawgoRoot: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-canary-cli")
	buildCmd := exec.CommandContext(ctx, "go", "build", "-o", cliBin, "./cmd/rawxforge")
	buildCmd.Dir = appRoot
	if out, berr := buildCmd.CombinedOutput(); berr != nil {
		t.Fatalf("go build rawxforge CLI: %v\n%s", berr, string(out))
	}

	const canaryDomain = "canary.fleet.pilot.internal"
	for _, k := range []struct {
		dir  string
		id   string
		name string
	}{
		{kitAlpha, "srv_sshd_canary_alpha_01", "sshd-canary-alpha-01"},
		{kitBeta, "srv_sshd_canary_beta_02", "sshd-canary-beta-02"},
	} {
		if out, err := exec.CommandContext(ctx, cliBin,
			"pilot-kit",
			"--app-root", appRoot,
			"--data-dir", dataDir,
			"--out", k.dir,
			"--server-id", k.id,
			"--name", k.name,
			"--arch", "amd64",
			"--pilot-domain", canaryDomain,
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
	bootSSHDHost := func(tag, kitDir string) sshdHost {
		t.Helper()
		h := sshdHost{
			cname:     fmt.Sprintf("rf-sshd-canary-%s-%d", tag, time.Now().UnixNano()%100000),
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
			"-p", fmt.Sprintf("127.0.0.1:%d:80", h.httpPort),
			"-p", fmt.Sprintf("127.0.0.1:%d:443", h.httpsPort),
			"rf-sshd-vps:local",
			"/usr/sbin/sshd", "-D", "-e",
			"-o", "PermitRootLogin=prohibit-password",
			"-o", "PubkeyAuthentication=yes",
			"-o", "PasswordAuthentication=no",
		).CombinedOutput(); err != nil {
			t.Fatalf("docker run %s: %v\n%s", h.cname, err, string(out))
		}
		t.Cleanup(func() {
			_ = exec.Command("docker", "rm", "-f", h.cname).Run()
		})

		authBootstrap := fmt.Sprintf(
			"mkdir -p /root/.ssh && chmod 700 /root/.ssh && printf '%%s\\n' %q >/root/.ssh/authorized_keys && chmod 600 /root/.ssh/authorized_keys",
			strings.TrimSpace(string(pubKeyBytes)),
		)
		if out, err := exec.CommandContext(ctx, "docker", "exec", h.cname, "sh", "-c", authBootstrap).CombinedOutput(); err != nil {
			t.Fatalf("authorize ssh key (%s): %v (%s)", h.cname, err, string(out))
		}
		waitDeadline := time.Now().Add(12 * time.Second)
		for time.Now().Before(waitDeadline) {
			if c, derr := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", h.sshPort), 300*time.Millisecond); derr == nil {
				_ = c.Close()
				break
			}
			time.Sleep(100 * time.Millisecond)
		}

		cutoverCmd := exec.CommandContext(ctx, "bash", filepath.Join(kitDir, "run-authorized-hostinger-cutover.sh"))
		cutoverCmd.Env = append(os.Environ(),
			"HOSTINGER_VPS_SSH=root@127.0.0.1",
			fmt.Sprintf("HOSTINGER_SSH_PORT=%d", h.sshPort),
			"HOSTINGER_SSH_KEY="+keyPath,
			"HOSTINGER_KNOWN_HOSTS="+knownHostsPath,
			"RAWXFORGE_AGENT_DST=/var/lib/rawxforge/bin/rawxforge-agent",
		)
		if out, err := cutoverCmd.CombinedOutput(); err != nil {
			t.Fatalf("cutover (%s) failed: %v\n%s", h.cname, err, string(out))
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

	hostA := bootSSHDHost("alpha", kitAlpha)
	hostB := bootSSHDHost("beta", kitBeta)

	svc, err := control.New(control.Options{
		AppRoot:            appRoot,
		RawGoRoot:          rawgoRoot,
		DataDir:            dataDir,
		HTTPAddr:           "127.0.0.1:0",
		BootstrapToken:     "rfboot_canary_sshd_0123456789abcdef",
		AllowLocalFixtures: true,
	})
	if err != nil {
		t.Fatalf("control.New: %v", err)
	}
	if err := svc.Start(ctx); err != nil {
		t.Fatalf("svc.Start: %v", err)
	}
	defer func() { _ = svc.Shutdown(context.Background()) }()

	admin, _, err := svc.BootstrapFirstAdmin(
		ctx,
		"rfboot_canary_sshd_0123456789abcdef",
		"canary-ops@firstprinciplelab.test",
		"Multi-Host Canary Architect",
		"FirstPrinciple#2026!",
		"Bootstrap Org",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}
	org, err := svc.CreateOrganization(ctx, admin, "First Principle Canary & Outlier Fleet", "canary-ops@firstprinciplelab.test", "scale")
	if err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}

	srvA, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "sshd-canary-alpha-01", "us-east", fmt.Sprintf("127.0.0.1:%d", hostA.rpcPort), hostA.rawToken, hostA.certPEM)
	if err != nil || srvA.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer(srvA): %+v err=%v", srvA, err)
	}
	srvB, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "sshd-canary-beta-02", "eu-central", fmt.Sprintf("127.0.0.1:%d", hostB.rpcPort), hostB.rawToken, hostB.certPEM)
	if err != nil || srvB.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer(srvB): %+v err=%v", srvB, err)
	}

	repoDir := filepath.Join(baseDir, "rawnode-canary-repo")
	v1SHA, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", repoDir, svc.HostEnvironment())
	if err != nil {
		t.Fatalf("MaterializeRepresentativeRepo: %v", err)
	}

	proj, _ := svc.CreateProject(ctx, admin, org.OrgID, "Multi-Host Canary Pool", "10->50->100 + Outlier Ejection")
	repoRec, _ := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", "Canary RawNode", "fpl/canary-rawnode", repoDir, "main", "", "", false)
	svcRec, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "canary-rawnode-api",
		Framework: domain.FrameworkRawNode, CompositionMode: "mvc", RepoID: repoRec.RepoID, Branch: "main",
	})

	envRec, err := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: svcRec.ServiceID, ServerID: srvA.ServerID,
		Name: "Canary Prod", Kind: "production", Domain: canaryDomain, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})
	if err != nil {
		t.Fatalf("CreateEnvironment: %v", err)
	}
	envRec, err = svc.UpdateEnvironmentClusterPool(ctx, admin, org.OrgID, envRec.EnvID, []string{srvB.ServerID}, 1)
	if err != nil || len(envRec.EffectiveServerIDs()) != 2 {
		t.Fatalf("UpdateEnvironmentClusterPool: %+v err=%v", envRec, err)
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

	// 1. Deploy stable v1.0.0 across both OpenSSH hosts + issue RFC 8555 ACME TLS 1.3 SNI `443`
	opV1, err := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{OrgID: org.OrgID, EnvID: envRec.EnvID, CommitSHA: v1SHA})
	if err != nil {
		t.Fatalf("TriggerDeployment(v1): %v", err)
	}
	doneV1 := waitOp(opV1.OperationID)
	if doneV1.State != domain.OpSucceeded {
		t.Fatalf("v1 deploy failed: %+v", doneV1)
	}

	autoRenew := true
	tlsRec, err := svc.IssueDomainTLSWithOptions(ctx, admin, control.IssueDomainTLSInput{
		OrgID: org.OrgID, EnvID: envRec.EnvID, Domain: canaryDomain, IssuerMode: "acme_local_ca", ChallengeType: "dns-01", AutoRenew: &autoRenew,
	})
	if err != nil || tlsRec.Status != "active" {
		t.Fatalf("IssueDomainTLSWithOptions: %+v err=%v", tlsRec, err)
	}

	getHTTPS := func(httpsPort int, path string) (int, string, error) {
		httpsCli := &http.Client{
			Timeout: 6 * time.Second,
			Transport: &http.Transport{
				DisableKeepAlives: true,
				TLSClientConfig: &tls.Config{
					MinVersion:         tls.VersionTLS13,
					ServerName:         canaryDomain,
					InsecureSkipVerify: true,
				},
			},
		}
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("https://127.0.0.1:%d%s", httpsPort, path), nil)
		req.Host = canaryDomain
		resp, herr := httpsCli.Do(req)
		if herr != nil {
			return 0, "", herr
		}
		raw, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		return resp.StatusCode, string(raw), nil
	}

	for _, p := range []int{hostA.httpsPort, hostB.httpsPort} {
		code, body, herr := getHTTPS(p, "/healthz")
		if herr != nil || code != http.StatusOK || !strings.Contains(body, `"v1.0.0"`) {
			t.Fatalf("expected 200 OK v1.0.0 on port %d, got code=%d err=%v body=%s", p, code, herr, body)
		}
	}

	// Write persistent record on Host A
	httpCli := &http.Client{Timeout: 6 * time.Second}
	postReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, fmt.Sprintf("http://127.0.0.1:%d/items", hostA.httpPort),
		bytes.NewBufferString(`{"key":"canary_pool","value":"Zero-Drop Multi-Host Weighted Canary"}`))
	postReq.Host = canaryDomain
	postReq.Header.Set("Content-Type", "application/json")
	if resp, herr := httpCli.Do(postReq); herr != nil || resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /items on Host A: resp=%v err=%v", resp, herr)
	} else {
		_ = resp.Body.Close()
	}

	// Configure progressive canary SLO policy (10% -> 50% -> 100%, auto-rollback=true)
	if _, err := svc.ConfigureEnvironmentCanaryPolicy(ctx, admin, control.ConfigureCanaryPolicyInput{
		OrgID:           org.OrgID,
		EnvID:           envRec.EnvID,
		Enabled:         true,
		Steps:           []int{10, 50, 100},
		MinSampleCount:  4,
		MaxErrorRate:    0.15,
		MaxP95LatencyMS: 800,
		AutoRollback:    true,
	}); err != nil {
		t.Fatalf("ConfigureEnvironmentCanaryPolicy: %v", err)
	}

	// Start continuous TLS 1.3 SNI traffic load across both Host Alpha and Host Beta during canary shifts + abort!
	stopLoad := make(chan struct{})
	var loadWG sync.WaitGroup
	var totalProbes atomic.Int64
	var droppedProbes atomic.Int64
	var sawV1DuringCanary atomic.Bool
	var sawV2DuringCanary atomic.Bool

	for _, p := range []int{hostA.httpsPort, hostB.httpsPort} {
		port := p
		loadWG.Add(1)
		go func() {
			defer loadWG.Done()
			for {
				select {
				case <-stopLoad:
					return
				default:
				}
				code, body, herr := getHTTPS(port, "/healthz")
				totalProbes.Add(1)
				if herr != nil || code != http.StatusOK {
					droppedProbes.Add(1)
				} else {
					if strings.Contains(body, `"v1.0.0"`) {
						sawV1DuringCanary.Store(true)
					}
					if strings.Contains(body, `"v2.0.0"`) {
						sawV2DuringCanary.Store(true)
					}
				}
				time.Sleep(45 * time.Millisecond)
			}
		}()
	}

	// 2. Stage v2.0.0 at 10% canary weight across both hosts!
	v2SHA, err := profiles.CommitRepoReleaseVariant(ctx, domain.FrameworkRawNode, repoDir, "v2.0.0", false, 1, 1)
	if err != nil {
		t.Fatalf("CommitRepoReleaseVariant(v2.0.0): %v", err)
	}
	opV2Canary, err := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{
		OrgID:           org.OrgID,
		EnvID:           envRec.EnvID,
		CommitSHA:       v2SHA,
		CanaryWeightPct: 10,
	})
	if err != nil {
		t.Fatalf("TriggerDeployment(v2 10%% canary): %v", err)
	}
	doneV2Canary := waitOp(opV2Canary.OperationID)
	if doneV2Canary.State != domain.OpSucceeded {
		t.Fatalf("v2 10%% canary deploy failed: %+v", doneV2Canary)
	}
	relV2ID := doneV2Canary.ReleaseID

	// Advance 10% -> 50% via live SLO evaluation across the pool!
	eval50, err := svc.EvaluateEnvironmentCanary(ctx, admin, control.EvaluateCanaryInput{
		OrgID:         org.OrgID,
		EnvID:         envRec.EnvID,
		TotalRequests: 12,
		ErrorCount:    0,
		P95LatencyMS:  25,
	})
	if err != nil || eval50.Environment.CanaryWeightPct != 50 {
		t.Fatalf("expected canary advance 10%% -> 50%%, got res=%+v err=%v", eval50, err)
	}

	// Sample 24 requests on each host at 50% split to confirm both v1.0.0 and v2.0.0 are actively serving!
	for i := 0; i < 24; i++ {
		for _, p := range []int{hostA.httpsPort, hostB.httpsPort} {
			if code, body, herr := getHTTPS(p, "/healthz"); herr == nil && code == http.StatusOK {
				if strings.Contains(body, `"v1.0.0"`) {
					sawV1DuringCanary.Store(true)
				}
				if strings.Contains(body, `"v2.0.0"`) {
					sawV2DuringCanary.Store(true)
				}
			}
		}
	}
	if !sawV1DuringCanary.Load() || !sawV2DuringCanary.Load() {
		t.Fatalf("expected weighted traffic split to serve both v1.0.0 (%v) and v2.0.0 (%v)", sawV1DuringCanary.Load(), sawV2DuringCanary.Load())
	}

	// Advance 50% -> 100% full promotion!
	eval100, err := svc.EvaluateEnvironmentCanary(ctx, admin, control.EvaluateCanaryInput{
		OrgID:         org.OrgID,
		EnvID:         envRec.EnvID,
		TotalRequests: 12,
		ErrorCount:    0,
		P95LatencyMS:  22,
	})
	if err != nil || eval100.Environment.ActiveReleaseID != relV2ID || eval100.Environment.CanaryReleaseID != "" {
		t.Fatalf("expected 100%% promotion to %s, got res=%+v err=%v", relV2ID, eval100, err)
	}

	for _, p := range []int{hostA.httpsPort, hostB.httpsPort} {
		code, body, herr := getHTTPS(p, "/healthz")
		if herr != nil || code != http.StatusOK || !strings.Contains(body, `"v2.0.0"`) {
			t.Fatalf("expected 100%% v2.0.0 on host port %d after promotion, got code=%d err=%v body=%s", p, code, herr, body)
		}
	}

	// 3. Stage v2.1.0-canary at 25% weight, then trigger SLO breach -> automatic zero-drop rollback to v2.0.0!
	v21SHA, err := profiles.CommitRepoReleaseVariant(ctx, domain.FrameworkRawNode, repoDir, "v2.1.0-canary", false, 1, 1)
	if err != nil {
		t.Fatalf("CommitRepoReleaseVariant(v2.1.0-canary): %v", err)
	}
	opV21, err := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{
		OrgID:           org.OrgID,
		EnvID:           envRec.EnvID,
		CommitSHA:       v21SHA,
		CanaryWeightPct: 25,
	})
	if err != nil {
		t.Fatalf("TriggerDeployment(v2.1.0-canary 25%%): %v", err)
	}
	if done := waitOp(opV21.OperationID); done.State != domain.OpSucceeded {
		t.Fatalf("v2.1.0-canary stage failed: %+v", done)
	}

	evalAbort, err := svc.EvaluateEnvironmentCanary(ctx, admin, control.EvaluateCanaryInput{
		OrgID:               org.OrgID,
		EnvID:               envRec.EnvID,
		TotalRequests:       10,
		ErrorCount:          6,
		P95LatencyMS:        1450,
		ConsecutiveFailures: 3,
	})
	if err != nil || evalAbort.Environment.CanaryReleaseID != "" || evalAbort.Environment.ActiveReleaseID != relV2ID {
		t.Fatalf("expected automatic canary abort back to %s, got res=%+v err=%v", relV2ID, evalAbort, err)
	}

	close(stopLoad)
	loadWG.Wait()
	if droppedProbes.Load() != 0 || totalProbes.Load() < 10 {
		t.Fatalf("expected 0 dropped TLS 1.3 requests during canary progression & rollback, got dropped=%d/%d", droppedProbes.Load(), totalProbes.Load())
	}

	for _, p := range []int{hostA.httpsPort, hostB.httpsPort} {
		code, body, herr := getHTTPS(p, "/healthz")
		if herr != nil || code != http.StatusOK || !strings.Contains(body, `"v2.0.0"`) {
			t.Fatalf("expected 100%% stable v2.0.0 restored on port %d after abort, got code=%d err=%v body=%s", p, code, herr, body)
		}
	}

	// Verify persistent /items survived on Host A
	_, itemsBody, herr := getHTTPS(hostA.httpsPort, "/items")
	if herr != nil || !strings.Contains(itemsBody, `"Zero-Drop Multi-Host Weighted Canary"`) {
		t.Fatalf("expected persistent /items preserved on Host A, got err=%v body=%s", herr, itemsBody)
	}

	// 4. Single-host outlier ejection: fault Host Beta's agent while Host Alpha stays healthy!
	_ = exec.Command("docker", "exec", hostB.cname, "sh", "-lc", "pkill -9 -f rawxforge-agent || true").Run()
	time.Sleep(400 * time.Millisecond)

	probedEnv, err := svc.ProbeEnvironmentCluster(ctx, admin, org.OrgID, envRec.EnvID)
	if err != nil {
		t.Fatalf("ProbeEnvironmentCluster: %v", err)
	}
	if probedEnv.ObservedState != "degraded" || !strings.Contains(probedEnv.DriftNotes, "1/2 cluster hosts ejected as unhealthy outliers") {
		t.Fatalf("expected 1/2 outlier ejection on degraded cluster, got state=%s notes=%q statuses=%+v",
			probedEnv.ObservedState, probedEnv.DriftNotes, probedEnv.HostStatuses)
	}
	if probedEnv.HostStatuses[srvA.ServerID].HealthState != "healthy" || probedEnv.HostStatuses[srvB.ServerID].HealthState != "outlier_ejected" {
		t.Fatalf("unexpected per-host outlier statuses: %+v", probedEnv.HostStatuses)
	}

	// Host Alpha continues serving 200 OK over TLS 1.3 SNI as non-root `rawxapp`!
	if code, body, herr := getHTTPS(hostA.httpsPort, "/healthz"); herr != nil || code != http.StatusOK || !strings.Contains(body, `"v2.0.0"`) {
		t.Fatalf("expected Host Alpha healthy on v2.0.0 during Host Beta outlier ejection, got code=%d err=%v body=%s", code, herr, body)
	}
	psOut, err := exec.Command("docker", "exec", hostA.cname, "sh", "-lc", "ps -eo user,uid,comm,args | grep -E 'node' | grep -v grep").CombinedOutput()
	if err != nil || !strings.Contains(string(psOut), "rawxapp") {
		t.Fatalf("expected non-root rawxapp node runtime on Host Alpha, got err=%v out=%s", err, string(psOut))
	}

	t.Logf("SSHD_MULTIHOST_CANARY_OUTLIER_PASS: %d continuous TLS 1.3 probes (0 drops), 10%%->50%%->100%% promoted, bad canary auto-aborted, Host Beta outlier-ejected cleanly",
		totalProbes.Load())
}
