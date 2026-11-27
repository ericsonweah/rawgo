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
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/control"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/profiles"
)

// TestDisposableSSHDZeroDowntimeWebhookHMACAndMetricsTokenDualKeyRotationReplayGuardE2E
// exercises on a real disposable linux/amd64 OpenSSH container (`rf-sshd-vps:local` provisioned via
// `run-authorized-hostinger-cutover.sh`):
//  1. Deploys Co-Tenant `NexosJs` (`whrot-nexos.wave92.pilot.internal`, AutoDeployOnPush=true with `whsec_v1`)
//     + `RawNode` (`whrot-node.wave92.pilot.internal`) `v1.0.0`, issues RFC 8555 `http-01` ACME TLS 1.3 SNI
//     certificates, mints initial Prometheus scrape token `rfm_v1`, and runs continuous zero-drop SNI probers.
//  2. Dual-Key Webhook HMAC-SHA256 Overlap Rotation + Timestamp Replay-Window Guard (`POST /api/v1/repos/:repo_id/webhook-secret/rotate-begin`):
//     - Rejects missing `X-RawX-Webhook-Timestamp` (`403 Forbidden`).
//     - Rejects stale replay `X-RawX-Webhook-Timestamp` outside the 120s window (`403 Forbidden`) even when signed with valid `whsec_v2`.
//     - Accepts webhook signed with `previous_secret` (`whsec_v1`) during overlap (`matched_key_slot == "previous_overlap"`).
//     - Finalizes rotation (`POST /api/v1/repos/:repo_id/webhook-secret/rotate-finalize`), proves retired `whsec_v1` now fails closed (`403 Forbidden`),
//       and delivers a live `v2.0.0` push webhook signed with promoted `whsec_v2` (`matched_key_slot == "active"`) that auto-deploys `v2.0.0` onto
//       the OpenSSH host with `0` TLS 1.3 SNI drops!
//  3. Scoped Prometheus `/metrics/openmetrics` Scrape Token Dual-Token Overlap & Retirement:
//     - Begins overlap rotation (`rfm_v1` + `rfm_v2`), proves both scrape `/metrics/openmetrics` (`200 OK`) while control-plane API calls
//       with `rfm_v2` fail closed (`401 Unauthorized` least-privilege scope), finalizes retirement, and proves `rfm_v1` fails closed (`401`)
//       while `rfm_v2` continues scraping (`200 OK`).
func TestDisposableSSHDZeroDowntimeWebhookHMACAndMetricsTokenDualKeyRotationReplayGuardE2E(t *testing.T) {
	for _, bin := range []string{"docker", "ssh-keygen", "ssh", "python3", "git"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s not installed; skipping OpenSSH Webhook & Metrics Token Dual-Key Rotation E2E", bin)
		}
	}
	if err := exec.Command("docker", "image", "inspect", "rf-sshd-vps:local").Run(); err != nil {
		t.Skip("rf-sshd-vps:local image not present; skipping OpenSSH Webhook & Metrics Token Dual-Key Rotation E2E")
	}

	ctx := context.Background()
	baseDir := t.TempDir()
	dataDir := filepath.Join(baseDir, "w92-whrot-cp")
	kitDir := filepath.Join(baseDir, "w92-whrot-kit")

	appRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve appRoot: %v", err)
	}
	rawgoRoot, err := filepath.Abs(filepath.Join(appRoot, "..", ".."))
	if err != nil {
		t.Fatalf("resolve rawgoRoot: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-w92-whrot-cli")
	buildCmd := exec.CommandContext(ctx, "go", "build", "-o", cliBin, "./cmd/rawxforge")
	buildCmd.Dir = appRoot
	if out, berr := buildCmd.CombinedOutput(); berr != nil {
		t.Fatalf("go build rawxforge CLI: %v\n%s", berr, string(out))
	}

	const (
		nexosDomain    = "whrot-nexos.wave92.pilot.internal"
		nodeDomain     = "whrot-node.wave92.pilot.internal"
		hostID         = "srv_sshd_w92_whrot_01"
		agentBinOnHost = "/var/lib/rawxforge/bin/rawxforge-agent"
		whSecretV1     = "whsec_wave92_v1_initial_key_012345"
		whSecretV2     = "whsec_wave92_v2_promoted_key_6789ab"
	)

	if out, err := exec.CommandContext(ctx, cliBin,
		"pilot-kit",
		"--app-root", appRoot,
		"--data-dir", dataDir,
		"--out", kitDir,
		"--server-id", hostID,
		"--name", "sshd-w92-whrot-01",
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

	cname := fmt.Sprintf("rf-sshd-w92-whrot-%d", time.Now().UnixNano()%100000)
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
		DataDir:            dataDir,
		HTTPAddr:           "127.0.0.1:0",
		BootstrapToken:     "rfboot_w92_whrot_0123456789abcdef",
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

	admin, _, err := svc.BootstrapFirstAdmin(ctx, "rfboot_w92_whrot_0123456789abcdef", "w92-whrot@firstprinciplelab.test", "Wave 92 Secret Rotation Architect", "FirstPrinciple#2026!", "Bootstrap Org")
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}
	org, err := svc.CreateOrganization(ctx, admin, "Wave 92 Dual-Key Webhook & Metrics Lab", "w92-whrot@firstprinciplelab.test", "scale")
	if err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}

	srv, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "sshd-w92-whrot-01", "us-east", fmt.Sprintf("127.0.0.1:%d", rpcPort), tokDoc.RawBearerToken, strings.TrimSpace(string(certRaw)))
	if err != nil || srv.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer: %+v err=%v", srv, err)
	}

	_, adminAPIToken, err := svc.MintAPIToken(ctx, admin, org.OrgID, "w92-admin-rot", domain.RoleAdmin, 7)
	if err != nil {
		t.Fatalf("MintAPIToken: %v", err)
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

	proj, _ := svc.CreateProject(ctx, admin, org.OrgID, "Wave 92 Dual-Key Project", "Webhook HMAC + Metrics Token Overlap")

	nexRepoDir := filepath.Join(baseDir, "whrot-nexos-repo")
	nexV1SHA, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkNexosJS, "enterprise", nexRepoDir, svc.HostEnvironment())
	if err != nil {
		t.Fatalf("MaterializeRepresentativeRepo(NexosJS): %v", err)
	}
	nexRepo, err := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", "Webhook Nexos Repo", "fpl/w92-whrot-nexos", nexRepoDir, "main", "", whSecretV1, true)
	if err != nil {
		t.Fatalf("ConnectRepository(NexosJS): %v", err)
	}
	nexSvc, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "whrot-nexos-svc",
		Framework: domain.FrameworkNexosJS, CompositionMode: "enterprise", RepoID: nexRepo.RepoID, Branch: "main",
	})
	nexEnv, _ := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: nexSvc.ServiceID, ServerID: srv.ServerID,
		Name: "Webhook Nexos Prod", Kind: "production", Domain: nexosDomain, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})

	nodeRepoDir := filepath.Join(baseDir, "whrot-node-repo")
	nodeV1SHA, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", nodeRepoDir, svc.HostEnvironment())
	if err != nil {
		t.Fatalf("MaterializeRepresentativeRepo(RawNode): %v", err)
	}
	nodeRepo, _ := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", "Steady Node Repo", "fpl/w92-whrot-node", nodeRepoDir, "main", "", "", false)
	nodeSvc, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "whrot-node-svc",
		Framework: domain.FrameworkRawNode, CompositionMode: "mvc", RepoID: nodeRepo.RepoID, Branch: "main",
	})
	nodeEnv, _ := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: nodeSvc.ServiceID, ServerID: srv.ServerID,
		Name: "Steady Node Prod", Kind: "production", Domain: nodeDomain, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})

	_, _ = svc.PutEnvSecret(ctx, admin, org.OrgID, nexEnv.EnvID, "APP_SECRET", "vault_w92_whrot_nexos_secret")
	_, _ = svc.PutEnvSecret(ctx, admin, org.OrgID, nodeEnv.EnvID, "APP_SECRET", "vault_w92_whrot_node_secret")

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

	httpCli := &http.Client{Timeout: 10 * time.Second}
	defer httpCli.CloseIdleConnections()

	doAdminJSON := func(method, path string, reqBody any, out any) int {
		t.Helper()
		var rdr io.Reader
		if reqBody != nil {
			b, _ := json.Marshal(reqBody)
			rdr = bytes.NewReader(b)
		}
		req, _ := http.NewRequestWithContext(ctx, method, cpBaseURL+path, rdr)
		req.Header.Set("Authorization", "Bearer "+adminAPIToken)
		req.Header.Set("Content-Type", "application/json")
		resp, rErr := httpCli.Do(req)
		if rErr != nil {
			t.Fatalf("%s %s failed: %v", method, path, rErr)
		}
		raw, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if out != nil && resp.StatusCode < 300 {
			if uErr := json.Unmarshal(raw, out); uErr != nil {
				t.Fatalf("unmarshal %s %s: %v (%s)", method, path, uErr, string(raw))
			}
		}
		return resp.StatusCode
	}

	// =========================================================================
	// Part A: Dual-Key Webhook HMAC-SHA256 Overlap Rotation + Replay-Window Guard
	// =========================================================================
	var beginWH domain.RepoWebhookSecretRotationReport
	if code := doAdminJSON(http.MethodPost, "/api/v1/repos/"+nexRepo.RepoID+"/webhook-secret/rotate-begin", control.BeginRepoWebhookSecretOverlapInput{
		OrgID:               org.OrgID,
		NextSecret:          whSecretV2,
		OverlapTTLSeconds:   1800,
		ReplayWindowSeconds: 120,
	}, &beginWH); code != http.StatusOK || !beginWH.OverlapActive || beginWH.ReplayWindowSeconds != 120 {
		t.Fatalf("rotate-begin webhook failed: code=%d rep=%+v", code, beginWH)
	}

	sendSignedWebhook := func(deliveryID, eventType string, payload []byte, secret string, unixTS int64, includeTS bool) (int, domain.WebhookDelivery) {
		t.Helper()
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, cpBaseURL+"/webhooks/github/"+nexRepo.RepoID, bytes.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-GitHub-Delivery", deliveryID)
		req.Header.Set("X-GitHub-Event", eventType)
		if includeTS {
			req.Header.Set("X-RawX-Webhook-Timestamp", strconv.FormatInt(unixTS, 10))
			req.Header.Set("X-RawX-Signature-256", control.SignTimestampedGitHubWebhook(payload, []byte(secret), unixTS))
		}
		resp, rErr := httpCli.Do(req)
		if rErr != nil {
			t.Fatalf("sendSignedWebhook(%s): %v", deliveryID, rErr)
		}
		raw, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		var del domain.WebhookDelivery
		_ = json.Unmarshal(raw, &del)
		return resp.StatusCode, del
	}

	makePushPayload := func(sha, branch string) []byte {
		b, _ := json.Marshal(map[string]any{
			"ref":     "refs/heads/" + branch,
			"after":   sha,
			"deleted": false,
			"head_commit": map[string]any{
				"id":        sha,
				"timestamp": time.Now().UTC().Format(time.RFC3339),
			},
		})
		return b
	}

	// 1. Missing X-RawX-Webhook-Timestamp -> must fail closed (403 Forbidden)!
	if code, _ := sendSignedWebhook("del-w92-missing-ts", "push", makePushPayload(nexV1SHA, "feature-noop"), whSecretV2, 0, false); code != http.StatusForbidden {
		t.Fatalf("expected 403 on missing X-RawX-Webhook-Timestamp, got %d", code)
	}

	// 2. Stale replay X-RawX-Webhook-Timestamp (now - 600s > 120s window) signed with valid whSecretV2 -> must fail closed (403)!
	staleTS := time.Now().UTC().Add(-10 * time.Minute).Unix()
	if code, _ := sendSignedWebhook("del-w92-stale-ts", "push", makePushPayload(nexV1SHA, "feature-noop"), whSecretV2, staleTS, true); code != http.StatusForbidden {
		t.Fatalf("expected 403 on stale replay timestamp outside 120s window, got %d", code)
	}

	// 3. Overlap delivery signed with previous_secret (whSecretV1) + fresh timestamp -> 200 OK (matched_key_slot == "previous_overlap")!
	nowTS := time.Now().UTC().Unix()
	codeOverlap, delOverlap := sendSignedWebhook("del-w92-prev-overlap", "push", makePushPayload(nexV1SHA, "feature-overlap"), whSecretV1, nowTS, true)
	if codeOverlap != http.StatusOK || delOverlap.MatchedKeySlot != "previous_overlap" || !delOverlap.ReplayTimestampVerified {
		t.Fatalf("expected previous_overlap webhook acceptance during overlap window, got code=%d del=%+v", codeOverlap, delOverlap)
	}

	// 4. Finalize webhook secret rotation -> retires whSecretV1!
	var finWH domain.RepoWebhookSecretRotationReport
	if code := doAdminJSON(http.MethodPost, "/api/v1/repos/"+nexRepo.RepoID+"/webhook-secret/rotate-finalize", map[string]string{
		"org_id": org.OrgID,
	}, &finWH); code != http.StatusOK || finWH.OverlapActive || !finWH.PreviousSecretRetired {
		t.Fatalf("rotate-finalize webhook failed: code=%d rep=%+v", code, finWH)
	}

	// 5. Delivery signed with retired whSecretV1 + fresh timestamp -> must now fail closed (403 Forbidden)!
	if code, _ := sendSignedWebhook("del-w92-retired-v1", "push", makePushPayload(nexV1SHA, "main"), whSecretV1, time.Now().UTC().Unix(), true); code != http.StatusForbidden {
		t.Fatalf("expected 403 on retired whSecretV1 after rotation finalize, got %d", code)
	}

	// 6. Commit v2.0.0 to NexosJs & deliver webhook signed with promoted whSecretV2 + fresh timestamp -> triggers live v2.0.0 deploy on OpenSSH host!
	nexV2SHA, err := profiles.CommitRepoReleaseVariant(ctx, domain.FrameworkNexosJS, nexRepoDir, "v2.0.0", false, 0, 0)
	if err != nil {
		t.Fatalf("CommitRepoReleaseVariant(Nexos v2): %v", err)
	}
	codeV2, delV2 := sendSignedWebhook("del-w92-active-v2-deploy", "push", makePushPayload(nexV2SHA, "main"), whSecretV2, time.Now().UTC().Unix(), true)
	if codeV2 != http.StatusOK || delV2.MatchedKeySlot != "active" || !delV2.ReplayTimestampVerified || delV2.Outcome != "deployment_queued" || delV2.OperationID == "" {
		t.Fatalf("expected promoted whSecretV2 push webhook to queue live deployment, got code=%d del=%+v", codeV2, delV2)
	}
	if done := waitOp(delV2.OperationID); done.State != domain.OpSucceeded {
		t.Fatalf("webhook-triggered v2.0.0 deployment failed: %+v", done)
	}
	nexSNI := sniClient(nexosDomain)
	verResp, err := nexSNI.Get("https://" + nexosDomain + "/version")
	if err != nil || verResp.StatusCode != http.StatusOK {
		t.Fatalf("Nexos /version after webhook v2.0.0 deploy failed: %+v err=%v", verResp, err)
	}
	verBody, _ := io.ReadAll(verResp.Body)
	_ = verResp.Body.Close()
	nexSNI.CloseIdleConnections()
	if !strings.Contains(string(verBody), `"v2.0.0"`) {
		t.Fatalf("expected Nexos TLS 1.3 SNI /version to serve v2.0.0, got %s", string(verBody))
	}

	// =========================================================================
	// Part B: Scoped Prometheus /metrics/openmetrics Dual-Token Overlap & Retirement
	// =========================================================================
	mtkV1, rawTokV1, err := svc.MintMetricsScrapeToken(ctx, admin, org.OrgID, "prom-scraper-v1")
	if err != nil {
		t.Fatalf("MintMetricsScrapeToken(v1): %v", err)
	}

	scrapeMetrics := func(rawTok string) int {
		t.Helper()
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, cpBaseURL+"/metrics/openmetrics", nil)
		req.Header.Set("Authorization", "Bearer "+rawTok)
		resp, rErr := httpCli.Do(req)
		if rErr != nil {
			t.Fatalf("GET /metrics/openmetrics: %v", rErr)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		return resp.StatusCode
	}

	if code := scrapeMetrics(rawTokV1); code != http.StatusOK {
		t.Fatalf("expected 200 OK for initial metrics token v1, got %d", code)
	}

	var beginMtk struct {
		Rotation domain.MetricsScrapeTokenRotationReport `json:"rotation"`
		RawToken string                                  `json:"raw_token"`
	}
	if code := doAdminJSON(http.MethodPost, "/api/v1/metrics-tokens/"+mtkV1.TokenID+"/rotate-begin", map[string]any{
		"org_id":            org.OrgID,
		"replacement_name":  "prom-scraper-v2",
		"grace_ttl_seconds": 1800,
	}, &beginMtk); code != http.StatusOK || !beginMtk.Rotation.OverlapActive || beginMtk.RawToken == "" {
		t.Fatalf("metrics-token rotate-begin failed: code=%d resp=%+v", code, beginMtk)
	}
	rawTokV2 := beginMtk.RawToken

	// During overlap: BOTH rawTokV1 and rawTokV2 must succeed on /metrics/openmetrics!
	if c1, c2 := scrapeMetrics(rawTokV1), scrapeMetrics(rawTokV2); c1 != http.StatusOK || c2 != http.StatusOK {
		t.Fatalf("expected both metrics tokens to return 200 during overlap, got c1=%d c2=%d", c1, c2)
	}

	// Least-privilege scope check: rawTokV2 MUST NOT authorize control-plane /api/v1/projects!
	scopeReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, cpBaseURL+"/api/v1/projects?org_id="+org.OrgID, nil)
	scopeReq.Header.Set("Authorization", "Bearer "+rawTokV2)
	scopeResp, err := httpCli.Do(scopeReq)
	if err != nil {
		t.Fatalf("least-privilege scope probe failed: %v", err)
	}
	_, _ = io.Copy(io.Discard, scopeResp.Body)
	_ = scopeResp.Body.Close()
	if scopeResp.StatusCode != http.StatusUnauthorized && scopeResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected scoped rfm_ metrics token to be rejected on /api/v1/projects, got %d", scopeResp.StatusCode)
	}

	// Finalize metrics token rotation -> revokes mtkV1!
	var finMtk domain.MetricsScrapeTokenRotationReport
	if code := doAdminJSON(http.MethodPost, "/api/v1/metrics-tokens/"+mtkV1.TokenID+"/rotate-finalize", map[string]string{
		"org_id":          org.OrgID,
		"active_token_id": beginMtk.Rotation.ActiveTokenID,
	}, &finMtk); code != http.StatusOK || finMtk.OverlapActive || !finMtk.PreviousTokenRevoked {
		t.Fatalf("metrics-token rotate-finalize failed: code=%d resp=%+v", code, finMtk)
	}

	// Retired rawTokV1 must now fail closed (401 Unauthorized) while promoted rawTokV2 continues returning 200 OK!
	if code := scrapeMetrics(rawTokV1); code != http.StatusUnauthorized {
		t.Fatalf("expected 401 Unauthorized for retired metrics token v1, got %d", code)
	}
	if code := scrapeMetrics(rawTokV2); code != http.StatusOK {
		t.Fatalf("expected 200 OK for promoted metrics token v2 after retirement, got %d", code)
	}

	// Co-verify Wave 92 HostAgent RPCs (ColussiHancart 589th & GoldbergTarjanRadix 590th Milestone!) on the OpenSSH host!
	chProof, err := svc.RunOrgColussiHancartCertify(ctx, admin, control.RunColussiHancartInput{
		OrgID: org.OrgID, ServerID: srv.ServerID, ScannerName: "sshd-whrot-589th", Preset: "clean_colussi_hancart_partition_lsm",
	})
	if err != nil || !chProof.HostAgentVerified || !chProof.GateColussiHancartSafe {
		t.Fatalf("ColussiHancart(589th) HostAgent RPC failed: %+v err=%v", chProof, err)
	}
	gtProof, err := svc.RunOrgGoldbergTarjanRadixCertify(ctx, admin, control.RunGoldbergTarjanRadixInput{
		OrgID: org.OrgID, ServerID: srv.ServerID, TopologyName: "sshd-whrot-590th", Preset: "goldberg_tarjan_radix_590th_optimal",
	})
	if err != nil || !gtProof.HostAgentVerified || !gtProof.Milestone590Reached || !gtProof.GateGoldbergTarjanRadixSafe {
		t.Fatalf("GoldbergTarjanRadix(590th Milestone!) HostAgent RPC failed: %+v err=%v", gtProof, err)
	}

	close(stopProbe)
	probeWG.Wait()
	if drops := totalDrops.Load(); drops != 0 {
		t.Fatalf("expected 0 TLS 1.3 SNI drops across Dual-Key Webhook & Metrics Token Rotation, got %d", drops)
	}
	t.Logf("PASS: Zero-Downtime Dual-Key Webhook HMAC + Replay Guard & Metrics Token Rotation E2E (nexReads=%d, nodeReads=%d, drops=0)",
		nexReads.Load(), nodeReads.Load())
}
