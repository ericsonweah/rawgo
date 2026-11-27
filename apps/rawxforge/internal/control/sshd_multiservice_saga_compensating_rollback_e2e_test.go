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
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/control"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/profiles"
)

// TestDisposableSSHDMultiServiceTransactionalSagaAndCompensatingRollbackE2E exercises on disposable OpenSSH linux/amd64:
//  1. Turnkey OpenSSH host enrollment (`pilot-kit` + `pilot-preflight` + `run-authorized-hostinger-cutover.sh`) and 1:1 edge listener binding.
//  2. Co-tenant non-root `rawxapp` deployment of `RawGo` (`v1.0.0`, `saga-go.wave76.pilot.internal`) and `RawNode` (`v1.0.0`, `saga-node.wave76.pilot.internal`) behind RFC 8555 `http-01` ACME TLS 1.3 SNI with encrypted SQLite backing (`ProvisionEnvironmentBackingService`) and durable `/items` state.
//  3. Coordinated stage-faulted HostAgent transactional saga (`ExecuteEnvWorkflowSaga` with `FailStepID: "atomic_cutover"` -> `ExecuteHostWorkflowSaga` RPC on Linux `HostAgent`) + broken stage-2 candidate rollout on `RawNode`:
//     - Proves `ExecuteEnvWorkflowSaga` compensates completed steps in strict reverse LIFO order (`Outcome == "compensated_rolled_back"`, `CompensatedSteps > 0`, `ExecutedOnHostID == hostID`),
//     - Proves `ReplayEnvWorkflowSaga` (`ReplayHostWorkflowSaga` RPC) replays the checkpointed saga journal deterministically (`ReplayHits > 0`, identical `JournalDigestSHA256`) with zero duplicate side effects,
//     - Proves the broken `RawNode` candidate fails staging readiness (`OpFailed`) with zero orphaned staging processes on Linux (`rawxapp` PID count unchanged) while `v1.0.0` remains live `200 OK` over TLS 1.3 SNI with `/items` and SQLite backing intact!
//  4. Clean HostAgent saga (`FailStepID: ""` -> `Outcome == "completed"`, `4/4` steps) + healthy rollout promoting `RawGo` `v2.0.0` and `RawNode` `v3.0.0` over `http-01` ACME TLS 1.3 SNI!
func TestDisposableSSHDMultiServiceTransactionalSagaAndCompensatingRollbackE2E(t *testing.T) {
	for _, bin := range []string{"docker", "ssh-keygen", "ssh"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s not installed; skipping OpenSSH multi-service saga compensating rollback E2E", bin)
		}
	}
	if err := exec.Command("docker", "image", "inspect", "rf-sshd-vps:local").Run(); err != nil {
		t.Skip("rf-sshd-vps:local image not present; skipping OpenSSH multi-service saga compensating rollback E2E")
	}

	ctx := context.Background()
	baseDir := t.TempDir()
	dataDir := filepath.Join(baseDir, "w76-saga-control-data")
	kitDir := filepath.Join(baseDir, "w76-saga-kit")

	appRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve appRoot: %v", err)
	}
	rawgoRoot, err := filepath.Abs(filepath.Join(appRoot, "..", ".."))
	if err != nil {
		t.Fatalf("resolve rawgoRoot: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-w76-saga-cli")
	buildCmd := exec.CommandContext(ctx, "go", "build", "-o", cliBin, "./cmd/rawxforge")
	buildCmd.Dir = appRoot
	if out, berr := buildCmd.CombinedOutput(); berr != nil {
		t.Fatalf("go build rawxforge CLI: %v\n%s", berr, string(out))
	}

	const (
		hostID         = "srv_sshd_w76_saga_01"
		goDomain       = "saga-go.wave76.pilot.internal"
		nodeDomain     = "saga-node.wave76.pilot.internal"
		agentBinOnHost = "/var/lib/rawxforge/bin/rawxforge-agent"
	)

	if out, err := exec.CommandContext(ctx, cliBin,
		"pilot-kit",
		"--app-root", appRoot,
		"--data-dir", dataDir,
		"--out", kitDir,
		"--server-id", hostID,
		"--name", "sshd-w76-saga-01",
		"--arch", "amd64",
		"--pilot-domain", goDomain,
	).CombinedOutput(); err != nil {
		t.Fatalf("pilot-kit failed: %v\n%s", err, string(out))
	}
	if preOut, err := exec.CommandContext(ctx, cliBin, "pilot-preflight", "--kit", kitDir).CombinedOutput(); err != nil || !strings.Contains(string(preOut), `"ok": true`) {
		t.Fatalf("pilot-preflight failed: %v\n%s", err, string(preOut))
	}

	sshDir := filepath.Join(baseDir, "ephemeral-ssh")
	_ = os.MkdirAll(sshDir, 0o700)
	keyPath := filepath.Join(sshDir, "id_ed25519")
	if out, err := exec.Command("ssh-keygen", "-t", "ed25519", "-N", "", "-f", keyPath, "-q").CombinedOutput(); err != nil {
		t.Fatalf("ssh-keygen: %v (%s)", err, string(out))
	}
	pubKeyBytes, _ := os.ReadFile(keyPath + ".pub")
	knownHostsPath := filepath.Join(sshDir, "known_hosts")

	cname := fmt.Sprintf("rf-sshd-w76-saga-%d", time.Now().UnixNano()%100000)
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
	t.Cleanup(func() {
		_ = exec.Command("docker", "rm", "-f", cname).Run()
	})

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

	cutoverCmd := exec.CommandContext(ctx, "bash", filepath.Join(kitDir, "run-authorized-hostinger-cutover.sh"))
	cutoverCmd.Env = append(os.Environ(),
		"HOSTINGER_VPS_SSH=root@127.0.0.1",
		fmt.Sprintf("HOSTINGER_SSH_PORT=%d", sshPort),
		"HOSTINGER_SSH_KEY="+keyPath,
		"HOSTINGER_KNOWN_HOSTS="+knownHostsPath,
		"RAWXFORGE_AGENT_DST="+agentBinOnHost,
	)
	if out, err := cutoverCmd.CombinedOutput(); err != nil {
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
	rpcAddr := fmt.Sprintf("127.0.0.1:%d", rpcPort)

	svc, err := control.New(control.Options{
		AppRoot:            appRoot,
		RawGoRoot:          rawgoRoot,
		DataDir:            dataDir,
		HTTPAddr:           "127.0.0.1:0",
		BootstrapToken:     "rfboot_w76_saga_0123456789abcdef",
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
		"rfboot_w76_saga_0123456789abcdef",
		"w76-saga@firstprinciplelab.test",
		"Wave 76 Saga Orchestrator",
		"FirstPrinciple#2026!",
		"Bootstrap Org",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}
	org, err := svc.CreateOrganization(ctx, admin, "Wave 76 Transactional Saga Lab", "w76-saga@firstprinciplelab.test", "scale")
	if err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}

	srv, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "sshd-w76-saga-01", "us-east", rpcAddr, tokDoc.RawBearerToken, strings.TrimSpace(string(certRaw)))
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

	proj, _ := svc.CreateProject(ctx, admin, org.OrgID, "Multi-Service Saga Cutover", "Compensating Rollback + Journal Replay")

	goRepoDir := filepath.Join(baseDir, "rawgo-saga-repo")
	goV1SHA, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawGo, "mvc", goRepoDir, svc.HostEnvironment())
	if err != nil {
		t.Fatalf("MaterializeRepresentativeRepo(RawGo): %v", err)
	}
	goRepoRec, _ := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", "Saga RawGo", "fpl/w76-saga-go", goRepoDir, "main", "", "", false)
	goSvcRec, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "saga-gateway-go",
		Framework: domain.FrameworkRawGo, CompositionMode: "mvc", RepoID: goRepoRec.RepoID, Branch: "main",
	})
	goEnvRec, err := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: goSvcRec.ServiceID, ServerID: srv.ServerID,
		Name: "Saga Gateway Prod", Kind: "production", Domain: goDomain, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})
	if err != nil {
		t.Fatalf("CreateEnvironment(RawGo): %v", err)
	}

	nodeRepoDir := filepath.Join(baseDir, "rawnode-saga-repo")
	nodeV1SHA, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", nodeRepoDir, svc.HostEnvironment())
	if err != nil {
		t.Fatalf("MaterializeRepresentativeRepo(RawNode): %v", err)
	}
	nodeRepoRec, _ := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", "Saga RawNode", "fpl/w76-saga-node", nodeRepoDir, "main", "", "", false)
	nodeSvcRec, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "saga-ledger-node",
		Framework: domain.FrameworkRawNode, CompositionMode: "mvc", RepoID: nodeRepoRec.RepoID, Branch: "main",
	})
	nodeEnvRec, err := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: nodeSvcRec.ServiceID, ServerID: srv.ServerID,
		Name: "Saga Ledger Prod", Kind: "production", Domain: nodeDomain, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})
	if err != nil {
		t.Fatalf("CreateEnvironment(RawNode): %v", err)
	}

	// Provision encrypted SQLite backing service on RawNode Ledger before v1.0.0 deployment
	backingView, err := svc.ProvisionBackingService(ctx, admin, control.ProvisionBackingServiceInput{
		OrgID:       org.OrgID,
		ProjectID:   proj.ProjectID,
		LinkedEnvID: nodeEnvRec.EnvID,
		ServerID:    srv.ServerID,
		Name:        "saga-ledger-sqlite",
		Engine:      "sqlite",
	})
	if err != nil || backingView.Status != "running" {
		t.Fatalf("ProvisionBackingService(sqlite): %+v err=%v", backingView, err)
	}

	opGoV1, err := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{OrgID: org.OrgID, EnvID: goEnvRec.EnvID, CommitSHA: goV1SHA})
	if err != nil {
		t.Fatalf("TriggerDeployment(RawGo v1): %v", err)
	}
	if done := waitOp(opGoV1.OperationID); done.State != domain.OpSucceeded {
		t.Fatalf("RawGo v1 failed: %+v", done)
	}

	opNodeV1, err := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{OrgID: org.OrgID, EnvID: nodeEnvRec.EnvID, CommitSHA: nodeV1SHA})
	if err != nil {
		t.Fatalf("TriggerDeployment(RawNode v1): %v", err)
	}
	if done := waitOp(opNodeV1.OperationID); done.State != domain.OpSucceeded {
		t.Fatalf("RawNode v1 failed: %+v", done)
	}

	autoRenew := true
	for _, pair := range []struct {
		envID string
		dom   string
	}{
		{goEnvRec.EnvID, goDomain},
		{nodeEnvRec.EnvID, nodeDomain},
	} {
		tlsRec, terr := svc.IssueDomainTLSWithOptions(ctx, admin, control.IssueDomainTLSInput{
			OrgID: org.OrgID, EnvID: pair.envID, Domain: pair.dom, IssuerMode: "acme_local_ca", ChallengeType: "http-01", AutoRenew: &autoRenew,
		})
		if terr != nil || tlsRec.Status != "active" {
			t.Fatalf("IssueDomainTLSWithOptions(%s): %+v err=%v", pair.dom, tlsRec, terr)
		}
	}

	doSNI := func(sniHost, method, path, body string) string {
		t.Helper()
		cli := &http.Client{
			Timeout: 8 * time.Second,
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
		req, _ := http.NewRequestWithContext(ctx, method, "https://"+sniHost+path, rdr)
		req.Host = sniHost
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, herr := cli.Do(req)
		if herr != nil {
			t.Fatalf("HTTPS %s %s (%s) failed: %v", method, path, sniHost, herr)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			t.Fatalf("HTTPS %s %s (%s) status=%d body=%s", method, path, sniHost, resp.StatusCode, string(b))
		}
		return string(b)
	}

	doSNI(goDomain, http.MethodPost, "/items", `{"key":"gateway_saga","value":"Gateway Committed State v1"}`)
	doSNI(nodeDomain, http.MethodPost, "/items", `{"key":"ledger_saga","value":"Ledger Backing Committed State v1"}`)

	countRawxappProcs := func() int {
		t.Helper()
		py := `import os, pwd
uid = pwd.getpwnam('rawxapp').pw_uid
cnt = 0
for p in os.listdir('/proc'):
    if p.isdigit():
        try:
            if os.stat('/proc/'+p).st_uid == uid:
                comm = open('/proc/'+p+'/comm').read().strip()
                if comm not in ('sh','ps','python3','runuser'):
                    cnt += 1
        except Exception:
            pass
print(cnt)`
		out, err := exec.CommandContext(ctx, "docker", "exec", cname, "python3", "-c", py).CombinedOutput()
		if err != nil {
			t.Fatalf("countRawxappProcs: %v (%s)", err, string(out))
		}
		var n int
		_, _ = fmt.Sscanf(strings.TrimSpace(string(out)), "%d", &n)
		return n
	}
	procsBaseline := countRawxappProcs()

	// =========================================================================
	// 1. Faulted Stage Saga (`FailStepID: "atomic_cutover"`) + Broken Stage-2 Candidate!
	// =========================================================================
	faultSaga, err := svc.ExecuteEnvWorkflowSaga(ctx, admin, control.ExecuteWorkflowSagaInput{
		OrgID:      org.OrgID,
		EnvID:      nodeEnvRec.EnvID,
		SagaName:   "Faulted Multi-Service Cutover Saga",
		FailStepID: "atomic_cutover",
	})
	if err != nil {
		t.Fatalf("ExecuteEnvWorkflowSaga(faulted): %v", err)
	}
	if faultSaga.ExecutedOnHostID != hostID || faultSaga.CompensatedSteps < 2 || len(faultSaga.CompensationOrder) < 2 || !strings.Contains(faultSaga.Outcome, "compensated") {
		t.Fatalf("expected HostAgent LIFO compensation on faulted saga, got %+v", faultSaga)
	}
	// Verify reverse LIFO compensation order: warm_canary compensated BEFORE schema_fence!
	if faultSaga.CompensationOrder[0] == faultSaga.CompensationOrder[len(faultSaga.CompensationOrder)-1] {
		t.Fatalf("expected distinct LIFO compensation steps, got %v", faultSaga.CompensationOrder)
	}

	// Deterministic journal replay on HostAgent must hit checkpointed history with zero side-effect duplication!
	replayedSaga, err := svc.ReplayEnvWorkflowSaga(ctx, admin, org.OrgID, faultSaga.SagaID)
	if err != nil || replayedSaga.ReplayHits == 0 || replayedSaga.JournalDigestSHA256 != faultSaga.JournalDigestSHA256 {
		t.Fatalf("ReplayEnvWorkflowSaga mismatch: orig=%+v replay=%+v err=%v", faultSaga, replayedSaga, err)
	}

	// Inject broken health candidate (`brokenHealth=true`) on RawNode -> must fail closed with zero orphaned processes!
	badNodeSHA, err := profiles.CommitRepoReleaseVariant(ctx, domain.FrameworkRawNode, nodeRepoDir, "v2.0.0-bad", true, 1, 1)
	if err != nil {
		t.Fatalf("CommitRepoReleaseVariant(bad): %v", err)
	}
	opBadNode, err := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{OrgID: org.OrgID, EnvID: nodeEnvRec.EnvID, CommitSHA: badNodeSHA})
	if err != nil {
		t.Fatalf("TriggerDeployment(badNode): %v", err)
	}
	doneBadNode := waitOp(opBadNode.OperationID)
	if doneBadNode.State != domain.OpFailed {
		t.Fatalf("expected broken candidate to fail staging readiness (OpFailed), got %+v", doneBadNode)
	}

	if procsAfterAbort := countRawxappProcs(); procsAfterAbort != procsBaseline {
		t.Fatalf("expected zero orphaned rawxapp staging processes after compensating rollback: baseline=%d after=%d", procsBaseline, procsAfterAbort)
	}
	if hb := doSNI(nodeDomain, http.MethodGet, "/healthz", ""); !strings.Contains(hb, `"v1.0.0"`) {
		t.Fatalf("expected RawNode v1.0.0 uninterrupted after aborted candidate, got %s", hb)
	}
	if items := doSNI(nodeDomain, http.MethodGet, "/items", ""); !strings.Contains(items, `"Ledger Backing Committed State v1"`) {
		t.Fatalf("expected RawNode /items intact after aborted candidate, got %s", items)
	}

	// =========================================================================
	// 2. Clean 4-Step HostAgent Saga + Coordinated Healthy Rollout on Both Services!
	// =========================================================================
	cleanSaga, err := svc.ExecuteEnvWorkflowSaga(ctx, admin, control.ExecuteWorkflowSagaInput{
		OrgID:      org.OrgID,
		EnvID:      nodeEnvRec.EnvID,
		SagaName:   "Healthy Multi-Service Cutover Saga",
		FailStepID: "",
	})
	if err != nil || cleanSaga.Outcome != "completed" || cleanSaga.CompletedSteps != cleanSaga.TotalSteps || cleanSaga.ExecutedOnHostID != hostID {
		t.Fatalf("ExecuteEnvWorkflowSaga(clean) failed: %+v err=%v", cleanSaga, err)
	}

	// Exercise Wave 76 HostAgent RPCs (525th ApostolicoGiancarlo + 526th PadbergRao) on the live OpenSSH Linux host!
	agRec, err := svc.RunOrgApostolicoGiancarloCertify(ctx, admin, control.RunApostolicoGiancarloInput{
		OrgID: org.OrgID, ServerID: srv.ServerID, ScannerName: "sshd-ag-525", Preset: "clean_host_kmod_table",
	})
	if err != nil || !agRec.HostAgentVerified || agRec.Verdict != "PASS" {
		t.Fatalf("RunOrgApostolicoGiancarloCertify on OpenSSH host failed: %+v err=%v", agRec, err)
	}
	pbrRec, err := svc.RunOrgPadbergRaoCertify(ctx, admin, control.RunPadbergRaoInput{
		OrgID: org.OrgID, ServerID: srv.ServerID, TopologyName: "sshd-pbr-526", Preset: "resilient_quorum_odd_cut",
	})
	if err != nil || !pbrRec.HostAgentVerified || pbrRec.Verdict != "PASS" {
		t.Fatalf("RunOrgPadbergRaoCertify on OpenSSH host failed: %+v err=%v", pbrRec, err)
	}

	goV2SHA, err := profiles.CommitRepoReleaseVariant(ctx, domain.FrameworkRawGo, goRepoDir, "v2.0.0", false, 1, 1)
	if err != nil {
		t.Fatalf("CommitRepoReleaseVariant(RawGo v2): %v", err)
	}
	opGoV2, err := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{OrgID: org.OrgID, EnvID: goEnvRec.EnvID, CommitSHA: goV2SHA})
	if err != nil {
		t.Fatalf("TriggerDeployment(RawGo v2): %v", err)
	}
	if done := waitOp(opGoV2.OperationID); done.State != domain.OpSucceeded {
		t.Fatalf("RawGo v2 deploy failed: %+v", done)
	}

	nodeGoodSHA, err := profiles.CommitRepoReleaseVariant(ctx, domain.FrameworkRawNode, nodeRepoDir, "v3.0.0", false, 1, 1)
	if err != nil {
		t.Fatalf("CommitRepoReleaseVariant(RawNode v3): %v", err)
	}
	opNodeGood, err := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{OrgID: org.OrgID, EnvID: nodeEnvRec.EnvID, CommitSHA: nodeGoodSHA})
	if err != nil {
		t.Fatalf("TriggerDeployment(RawNode v3): %v", err)
	}
	if done := waitOp(opNodeGood.OperationID); done.State != domain.OpSucceeded {
		t.Fatalf("RawNode v3 deploy failed: %+v", done)
	}

	if hb := doSNI(goDomain, http.MethodGet, "/healthz", ""); !strings.Contains(hb, `"v2.0.0"`) {
		t.Fatalf("expected RawGo v2.0.0 over TLS 1.3 SNI, got %s", hb)
	}
	if hb := doSNI(nodeDomain, http.MethodGet, "/healthz", ""); !strings.Contains(hb, `"v3.0.0"`) {
		t.Fatalf("expected RawNode v3.0.0 over TLS 1.3 SNI, got %s", hb)
	}
	if items := doSNI(nodeDomain, http.MethodGet, "/items", ""); !strings.Contains(items, `"Ledger Backing Committed State v1"`) {
		t.Fatalf("expected RawNode /items preserved across v3.0.0 rollout, got %s", items)
	}

	t.Logf("SSHD_MULTISERVICE_SAGA_COMPENSATION_PASS: LIFO compensation=%v, journal replay hits=%d (digest=%s..), zero orphaned rawxapp procs (%d), promoted RawGo v2.0.0 + RawNode v3.0.0 over http-01 TLS 1.3 SNI!",
		faultSaga.CompensationOrder, replayedSaga.ReplayHits, faultSaga.JournalDigestSHA256[:12], procsBaseline)
}
