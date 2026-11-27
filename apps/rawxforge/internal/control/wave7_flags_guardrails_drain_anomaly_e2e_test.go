package control_test

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/agent"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/control"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/profiles"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/providers"
	"github.com/ericsonweah/rawgo/primitives/feature"
	"github.com/ericsonweah/rawgo/primitives/rpc"
)

func TestWave7FeatureFlagsGuardrailsHostDrainAndTelemetryAnomalies(t *testing.T) {
	ctx := context.Background()
	svc, haAlpha, credAlpha, baseDir := newTestControlAndAgent(t)

	// Start a second real HostAgent (haBeta) for multi-host pool drain & zero-drop failover verification
	credBeta, err := providers.MintScopedAgentCredential("srv_test2")
	if err != nil {
		t.Fatalf("MintScopedAgentCredential beta: %v", err)
	}
	haBeta, err := agent.Start(ctx, agent.Options{
		HostID:               "srv_test2",
		HostDir:              filepath.Join(baseDir, "host-beta"),
		TrustedBuilderPubKey: svc.BuilderPublicKey(),
		InitialTokenSHA256:   []string{credBeta.TokenSHA256},
	})
	if err != nil {
		t.Fatalf("agent.Start beta: %v", err)
	}
	t.Cleanup(func() {
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = haBeta.Shutdown(shutCtx)
	})

	cdp, closeChrome := startRealChromeCDP(t)
	defer closeChrome()

	shotDir := strings.TrimSpace(os.Getenv("RAWXFORGE_SCREENSHOT_DIR"))
	saveShot := func(name string) {
		if shotDir == "" {
			return
		}
		_ = os.MkdirAll(shotDir, 0o755)
		res := cdp.call(t, "Page.captureScreenshot", map[string]any{"format": "png", "captureBeyondViewport": false})
		var parsed struct {
			Data string `json:"data"`
		}
		if json.Unmarshal(res, &parsed) == nil && parsed.Data != "" {
			if raw, err := base64.StdEncoding.DecodeString(parsed.Data); err == nil {
				_ = os.WriteFile(filepath.Join(shotDir, name), raw, 0o644)
			}
		}
	}

	admin, org, err := svc.BootstrapFirstAdmin(
		ctx,
		"rfboot_test_setup_token_0123456789abcdef",
		"wave7-admin@firstprinciplelab.test",
		"Primary Platform Owner",
		"FirstPrinciple#2026!",
		"First Principle Governance Cloud",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}

	// Register a second distinct administrator for 4-eyes peer approval verification
	peerAdmin, err := svc.RegisterAdditionalUser(ctx, "wave7-peer@firstprinciplelab.test", "Peer Security Approver", "PeerApprover#2026!")
	if err != nil {
		t.Fatalf("RegisterAdditionalUser: %v", err)
	}
	if _, err := svc.AddMember(ctx, admin, org.OrgID, peerAdmin.Email, domain.RoleAdmin); err != nil {
		t.Fatalf("AddMember peerAdmin: %v", err)
	}

	srvAlpha, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "pool-host-alpha", "iad1", haAlpha.RPCAddr, credAlpha.RawToken, haAlpha.ServerCertPEM)
	if err != nil {
		t.Fatalf("EnrollBYOSServer alpha: %v", err)
	}
	srvBeta, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "pool-host-beta", "iad2", haBeta.RPCAddr, credBeta.RawToken, haBeta.ServerCertPEM)
	if err != nil {
		t.Fatalf("EnrollBYOSServer beta: %v", err)
	}

	baseURL := "http://" + svc.Addr()
	_, adminTokRaw, err := svc.MintAPIToken(ctx, admin, org.OrgID, "wave7-admin-cli", domain.RoleOwner, 30)
	if err != nil {
		t.Fatalf("MintAPIToken admin: %v", err)
	}
	_, peerTokRaw, err := svc.MintAPIToken(ctx, peerAdmin, org.OrgID, "wave7-peer-cli", domain.RoleAdmin, 30)
	if err != nil {
		t.Fatalf("MintAPIToken peer: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-wave7-cli")
	buildCmd := exec.CommandContext(ctx, "go", "build", "-o", cliBin, "./cmd/rawxforge")
	buildCmd.Dir = svc.AppRoot
	if out, berr := buildCmd.CombinedOutput(); berr != nil {
		t.Fatalf("go build rawxforge CLI failed: %v\n%s", berr, string(out))
	}

	runCLIAs := func(tok string, args ...string) string {
		t.Helper()
		full := append([]string{args[0], "--server", baseURL, "--token", tok}, args[1:]...)
		cmd := exec.CommandContext(ctx, cliBin, full...)
		out, cerr := cmd.CombinedOutput()
		if cerr != nil {
			t.Fatalf("CLI %v failed: %v\n%s", args, cerr, string(out))
		}
		return string(out)
	}
	runCLI := func(args ...string) string {
		return runCLIAs(adminTokRaw, args...)
	}

	// Signed incident webhook sink for guardrail.break_glass and telemetry.anomaly
	const webhookSecret = "whsec_wave7_governance_alert_2026"
	var (
		alertMu     sync.Mutex
		alertEvents []string
		alertSigOK  = true
	)
	alertSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		mac := hmac.New(sha256.New, []byte(webhookSecret))
		mac.Write(raw)
		wantSig := "sha256=" + hex.EncodeToString(mac.Sum(nil))
		alertMu.Lock()
		if !hmac.Equal([]byte(r.Header.Get("X-RawXForge-Signature-256")), []byte(wantSig)) {
			alertSigOK = false
		}
		alertEvents = append(alertEvents, r.Header.Get("X-RawXForge-Event"))
		alertMu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer alertSrv.Close()

	if _, err := svc.CreateAlertWebhook(ctx, admin, org.OrgID, "Governance & Anomaly Sink", alertSrv.URL, webhookSecret,
		[]string{"guardrail.break_glass", "telemetry.anomaly"}); err != nil {
		t.Fatalf("CreateAlertWebhook: %v", err)
	}

	// Materialize RawNode MVC repo with /slow-work endpoint for active connection drain verification
	repoDir := filepath.Join(baseDir, "wave7-rawnode-repo")
	repReport := profiles.DiscoverHostEnvironment(ctx, svc.RawGoRoot)
	if _, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", repoDir, repReport); err != nil {
		t.Fatalf("MaterializeRepresentativeRepo: %v", err)
	}
	serverMJSBytes, err := os.ReadFile(filepath.Join(repoDir, "server.mjs"))
	if err != nil {
		t.Fatalf("read server.mjs: %v", err)
	}
	slowRoute := `
app.get('/slow-work', async (_req, res) => {
  await new Promise((r) => setTimeout(r, 250));
  return res.status(200).json({ ok: true, release: meta.release, drained_gracefully: true });
});
`
	patchedMJS := strings.Replace(
		string(serverMJSBytes),
		"const nodeHandler = rawnodeHttpMod.createNodeHandler(app);",
		slowRoute+"\nconst nodeHandler = rawnodeHttpMod.createNodeHandler(app);",
		1,
	)
	commitV1 := commitRepoFiles(t, ctx, repoDir, "feat: add /slow-work drain endpoint v1.0.0", map[string]string{
		"server.mjs": patchedMJS,
	})

	rcRepo, err := svc.ConnectRepository(ctx, admin, org.OrgID, "local", "fpl/wave7-mesh-api", "fpl/wave7-mesh-api", repoDir, "main", "", "", true)
	if err != nil {
		t.Fatalf("ConnectRepository: %v", err)
	}
	proj, err := svc.CreateProject(ctx, admin, org.OrgID, "Wave 7 Autonomous Governance", "Flags, 4-Eyes Guardrails, Drain & Anomalies")
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	svcRec, err := svc.CreateService(ctx, admin, domain.Service{
		OrgID:           org.OrgID,
		ProjectID:       proj.ProjectID,
		RepoID:          rcRepo.RepoID,
		Name:            "mesh-checkout-api",
		Framework:       domain.FrameworkRawNode,
		CompositionMode: "mvc",
		Branch:          "main",
	})
	if err != nil {
		t.Fatalf("CreateService: %v", err)
	}
	prodEnv, err := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID:            org.OrgID,
		ProjectID:        proj.ProjectID,
		ServiceID:        svcRec.ServiceID,
		ServerID:         srvAlpha.ServerID,
		ClusterServerIDs: []string{srvBeta.ServerID},
		RollingBatchSize: 1,
		Name:             "Production",
		Kind:             "production",
		Domain:           "wave7.mesh.local",
		AllowRootFixture: true,
	})
	if err != nil {
		t.Fatalf("CreateEnvironment: %v", err)
	}

	waitOp := func(opID string) domain.Operation {
		t.Helper()
		wctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
		done, wErr := svc.WaitForOperation(wctx, org.OrgID, opID)
		if wErr != nil || done.State != domain.OpSucceeded {
			t.Fatalf("operation %s failed: err=%v op=%+v", opID, wErr, done)
		}
		return done
	}

	// Initial 2-host cluster deployment (alpha + beta)
	opInit, err := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{
		OrgID:     org.OrgID,
		EnvID:     prodEnv.EnvID,
		Branch:    "main",
		CommitSHA: commitV1,
	})
	if err != nil {
		t.Fatalf("initial TriggerDeployment: %v", err)
	}
	waitOp(opInit.OperationID)

	// =========================================================================
	// PILLAR 1: Deterministic Feature Flags, Rollouts & Instant Kill-Switches
	// =========================================================================
	runCLI(
		"flag-set",
		"--org-id", org.OrgID,
		"--env-id", prodEnv.EnvID,
		"--key", "checkout_instant_pay",
		"--desc", "One-click enterprise checkout flow",
		"--enabled=true",
		"--kill-switch=false",
		"--rollout", "50",
		"--attr", "tier",
		"--values", "enterprise,vip",
		"--variant", "instant-v2",
		"--default-variant", "control",
	)

	evalOut := runCLI("flag-eval", "--org-id", org.OrgID, "--env-id", prodEnv.EnvID, "--subject", "usr_lovelace", "--attrs", "tier=enterprise")
	if !strings.Contains(evalOut, `"enabled": true`) || !strings.Contains(evalOut, `"variant": "instant-v2"`) || !strings.Contains(evalOut, `"reason": "RULE_MATCH"`) {
		t.Fatalf("unexpected CLI flag-eval output:\n%s", evalOut)
	}

	// Verify HostAgent evaluates the Ed25519-signed flag bundle directly on /_rawxforge/flags/evaluate with zero Control Plane call!
	edgeEvalReq, _ := http.NewRequestWithContext(ctx, http.MethodGet,
		"http://"+haAlpha.HTTPAddr+"/_rawxforge/flags/evaluate?subject=usr_lovelace&tier=enterprise", nil)
	edgeEvalReq.Host = "wave7.mesh.local"
	edgeEvalResp, err := http.DefaultClient.Do(edgeEvalReq)
	if err != nil {
		t.Fatalf("HostAgent /_rawxforge/flags/evaluate failed: %v", err)
	}
	edgeEvalBody, _ := io.ReadAll(edgeEvalResp.Body)
	edgeEvalResp.Body.Close()
	if !strings.Contains(string(edgeEvalBody), `"variant":"instant-v2"`) || !strings.Contains(string(edgeEvalBody), `"reason":"RULE_MATCH"`) {
		t.Fatalf("expected HostAgent signed flag bundle evaluation match, got: %s", string(edgeEvalBody))
	}

	// Verify HostAgent rejects an unsigned/forged SyncFeatureFlagBundle RPC!
	rpcCliAlpha, err := agent.DialAgentRPC(haAlpha.RPCAddr, credAlpha.RawToken, haAlpha.HostID, haAlpha.ServerCertPEM, haAlpha.TLSFingerprintSHA)
	if err != nil {
		t.Fatalf("DialAgentRPC alpha: %v", err)
	}
	_, forgedErr := rpcCliAlpha.Invoke(ctx, agent.AgentServiceName, "SyncFeatureFlagBundle", agent.SyncFeatureFlagBundleReq{
		EnvID: prodEnv.EnvID,
		Bundle: feature.FlagBundle{
			SchemaVersion: "rawgo.feature.bundle.v1",
			ScopeID:       prodEnv.EnvID,
			Revision:      999,
			Flags:         []feature.Flag{{Key: "checkout_instant_pay", Enabled: true, RolloutBasisPoints: 10000}},
			PayloadSHA256: strings.Repeat("a", 64),
			SignatureHex:  strings.Repeat("b", 128),
		},
	}, rpc.CallOptions{Version: agent.AgentContractV2})
	_ = rpcCliAlpha.Close()
	if forgedErr == nil {
		t.Fatalf("expected HostAgent to reject forged feature flag bundle signature!")
	}

	// Trip instant zero-redeploy kill-switch -> both Control Plane AND HostAgent immediately return KILL_SWITCH!
	runCLI("flag-set", "--org-id", org.OrgID, "--env-id", prodEnv.EnvID, "--key", "checkout_instant_pay", "--enabled=true", "--kill-switch=true", "--rollout", "50")
	edgeKillReq, _ := http.NewRequestWithContext(ctx, http.MethodGet,
		"http://"+haBeta.HTTPAddr+"/_rawxforge/flags/evaluate?subject=usr_lovelace&tier=enterprise", nil)
	edgeKillReq.Host = "wave7.mesh.local"
	edgeKillResp, err := http.DefaultClient.Do(edgeKillReq)
	if err != nil {
		t.Fatalf("HostAgent beta flag eval: %v", err)
	}
	edgeKillBytes, _ := io.ReadAll(edgeKillResp.Body)
	edgeKillResp.Body.Close()
	if !strings.Contains(string(edgeKillBytes), `"enabled":false`) || !strings.Contains(string(edgeKillBytes), `"reason":"KILL_SWITCH"`) {
		t.Fatalf("expected instant KILL_SWITCH on HostAgent beta, got: %s", string(edgeKillBytes))
	}

	// Add a second active flag so /projects UI displays both an active rollout badge and a KILL-SWITCH badge!
	runCLI("flag-set", "--org-id", org.OrgID, "--env-id", prodEnv.EnvID, "--key", "ai_anomaly_copilot", "--enabled=true", "--kill-switch=false", "--rollout", "25", "--attr", "tier", "--values", "enterprise")

	// =========================================================================
	// PILLAR 2: Change-Freeze Windows, Break-Glass & Two-Person (4-Eyes) Gates
	// =========================================================================
	runCLI(
		"guardrail-policy",
		"--org-id", org.OrgID,
		"--env-id", prodEnv.EnvID,
		"--enabled=true",
		"--freeze=true",
		"--freeze-reason", "Peak Black Friday Traffic Freeze",
		"--allow-break-glass=true",
		"--require-approval=true",
		"--approvals", "1",
	)

	// 1. Ordinary deployment during active freeze MUST be blocked with ErrChangeFreezeActive!
	if _, freezeErr := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{
		OrgID:  org.OrgID,
		EnvID:  prodEnv.EnvID,
		Branch: "main",
	}); !errors.Is(freezeErr, control.ErrChangeFreezeActive) {
		t.Fatalf("expected ErrChangeFreezeActive during change freeze, got: %v", freezeErr)
	}

	// 2. Audited Break-Glass CLI deployment overrides freeze and dispatches guardrail.break_glass alert!
	metaV2 := `{"framework":"rawnode","composition_mode":"mvc","release":"v1.1.0-hotfix","unhealthy":false,"schema_version":1,"min_schema_version":1}` + "\n"
	commitV2 := commitRepoFiles(t, ctx, repoDir, "fix: emergency hotfix v1.1.0", map[string]string{
		"release_meta.json": metaV2,
	})
	bgOut := runCLI(
		"deploy",
		"--org-id", org.OrgID,
		"--env-id", prodEnv.EnvID,
		"--commit", commitV2,
		"--break-glass=true",
		"--break-glass-reason", "SEV-1 hotfix for production checkout regression",
		"--wait=true",
	)
	if !strings.Contains(bgOut, `"state": "succeeded"`) {
		t.Fatalf("expected break-glass deploy to succeed, got:\n%s", bgOut)
	}

	// 3. Clear manual freeze while keeping 4-eyes peer approval active!
	runCLI("guardrail-policy", "--org-id", org.OrgID, "--env-id", prodEnv.EnvID, "--enabled=true", "--freeze=false", "--allow-break-glass=true", "--require-approval=true", "--approvals", "1")

	metaV3 := `{"framework":"rawnode","composition_mode":"mvc","release":"v1.2.0","unhealthy":false,"schema_version":1,"min_schema_version":1}` + "\n"
	commitV3 := commitRepoFiles(t, ctx, repoDir, "feat: v1.2.0 peer-reviewed release", map[string]string{
		"release_meta.json": metaV3,
	})
	_, pendingErr := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{
		OrgID:     org.OrgID,
		EnvID:     prodEnv.EnvID,
		Branch:    "main",
		CommitSHA: commitV3,
	})
	if !errors.Is(pendingErr, control.ErrPeerApprovalRequired) {
		t.Fatalf("expected ErrPeerApprovalRequired when 4-eyes policy is active, got: %v", pendingErr)
	}

	approvals := svc.ListOrgApprovalRequests(ctx, org.OrgID)
	if len(approvals) != 1 || approvals[0].Status != "pending" {
		t.Fatalf("expected 1 pending 4-eyes approval request, got %+v", approvals)
	}
	approvalID := approvals[0].ApprovalID

	// Self-approval by initiator MUST fail!
	if _, selfErr := svc.DecideApprovalRequest(ctx, admin, control.DecideApprovalRequestInput{
		OrgID:      org.OrgID,
		ApprovalID: approvalID,
		Decision:   "approve",
	}); selfErr == nil || !strings.Contains(selfErr.Error(), "self-approval") {
		t.Fatalf("expected 4-eyes self-approval rejection, got: %v", selfErr)
	}

	// Peer admin approves via CLI -> quorum satisfied -> deployment automatically dispatches & succeeds!
	peerDecideOut := runCLIAs(peerTokRaw, "approval-decide", "--org-id", org.OrgID, "--approval-id", approvalID, "--decision", "approve", "--reason", "Reviewed diff and SBOM")
	var decidedRec domain.ApprovalRequestRecord
	if err := json.Unmarshal([]byte(peerDecideOut), &decidedRec); err != nil {
		t.Fatalf("decode approval-decide: %v\n%s", err, peerDecideOut)
	}
	if decidedRec.Status != "executed" || decidedRec.ResultOperationID == "" {
		t.Fatalf("expected approved request to transition to executed with operation ID, got %+v", decidedRec)
	}
	waitOp(decidedRec.ResultOperationID)

	// =========================================================================
	// PILLAR 3: Zero-Drop Host Cordoning, Drain Evacuation & Pool Failover
	// =========================================================================
	var slowStatus int
	var slowDrainHdr string
	var slowErr error
	var slowWG sync.WaitGroup
	slowWG.Add(1)
	go func() {
		defer slowWG.Done()
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+haAlpha.HTTPAddr+"/slow-work", nil)
		req.Host = "wave7.mesh.local"
		resp, gErr := http.DefaultClient.Do(req)
		if gErr != nil {
			slowErr = gErr
			return
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		slowStatus = resp.StatusCode
		slowDrainHdr = resp.Header.Get("X-RawGo-Host-Drain")
	}()
	time.Sleep(40 * time.Millisecond) // ensure /slow-work is actively in-flight on haAlpha

	drainOut := runCLI("server-drain", "--org-id", org.OrgID, "--server-id", srvAlpha.ServerID, "--reason", "Linux kernel 6.12 security reboot", "--wait-ms", "2000")
	slowWG.Wait()
	if slowErr != nil || slowStatus != http.StatusOK {
		t.Fatalf("expected active in-flight request to complete with zero drop (200 OK), err=%v status=%d hdr=%q", slowErr, slowStatus, slowDrainHdr)
	}
	if !strings.Contains(drainOut, `"drained": true`) || !strings.Contains(drainOut, `"Production"`) {
		t.Fatalf("expected drained=true and failover_switched_envs=[Production], got:\n%s", drainOut)
	}

	// Verify haAlpha /_rawxforge/healthz returns 503 while cordoned, and cluster probe keeps Production healthy via srvBeta!
	hzResp, err := http.Get("http://" + haAlpha.HTTPAddr + "/_rawxforge/healthz")
	if err != nil {
		t.Fatalf("GET haAlpha /_rawxforge/healthz: %v", err)
	}
	hzResp.Body.Close()
	if hzResp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 on cordoned haAlpha /_rawxforge/healthz, got %d", hzResp.StatusCode)
	}

	probedEnv, err := svc.ProbeEnvironmentCluster(ctx, admin, org.OrgID, prodEnv.EnvID)
	if err != nil {
		t.Fatalf("ProbeEnvironmentCluster: %v", err)
	}
	if probedEnv.ObservedState != "healthy" || probedEnv.HostStatuses[srvAlpha.ServerID].HealthState != "draining" || probedEnv.HostStatuses[srvBeta.ServerID].HealthState != "healthy" {
		t.Fatalf("expected healthy pool with alpha=draining & beta=healthy, got state=%s statuses=%+v", probedEnv.ObservedState, probedEnv.HostStatuses)
	}

	// Uncordon alpha, then cordon beta so /servers UI shows 1 Active Pool Eligible host and 1 Cordoned · Drained host!
	runCLI("server-uncordon", "--org-id", org.OrgID, "--server-id", srvAlpha.ServerID)
	hzRestored, err := http.Get("http://" + haAlpha.HTTPAddr + "/_rawxforge/healthz")
	if err != nil {
		t.Fatalf("GET uncordoned haAlpha /_rawxforge/healthz: %v", err)
	}
	hzRestored.Body.Close()
	if hzRestored.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK after server-uncordon, got %d", hzRestored.StatusCode)
	}
	runCLI("server-drain", "--org-id", org.OrgID, "--server-id", srvBeta.ServerID, "--reason", "Scheduled NVMe firmware upgrade", "--wait-ms", "500")
	swappedEnv, err := svc.ProbeEnvironmentCluster(ctx, admin, org.OrgID, prodEnv.EnvID)
	if err != nil {
		t.Fatalf("ProbeEnvironmentCluster after uncordon+drain swap: %v", err)
	}
	if swappedEnv.HostStatuses[srvAlpha.ServerID].HealthState != "healthy" ||
		swappedEnv.HostStatuses[srvBeta.ServerID].HealthState != "draining" {
		t.Fatalf("expected alpha=healthy and beta=draining after uncordon+drain swap, got %+v", swappedEnv.HostStatuses)
	}

	// =========================================================================
	// PILLAR 4: Gorilla TSDB Rollups & Streaming EWMA/MAD Anomaly Detection
	// =========================================================================
	baseT := time.Now().UTC().Add(-10 * time.Minute)
	for i, v := range []float64{14.2, 15.0, 14.6, 14.9, 15.1, 14.7, 390.0} {
		if err := svc.RecordTelemetrySample(ctx, admin, control.RecordTelemetrySampleInput{
			OrgID:       org.OrgID,
			ScopeType:   "probe",
			ScopeID:     "prb_checkout_edge",
			ScopeName:   "Production Checkout Edge Probe",
			Metric:      "probe_latency_ms",
			Value:       v,
			TimestampMS: baseT.Add(time.Duration(i) * time.Minute).UnixMilli(),
		}); err != nil {
			t.Fatalf("RecordTelemetrySample[%d]: %v", i, err)
		}
	}

	scanOut := runCLI("anomaly-scan", "--org-id", org.OrgID, "--z-warn", "3.0", "--z-crit", "4.5")
	var scanRep control.TelemetryAnomalyScanReport
	if err := json.Unmarshal([]byte(scanOut), &scanRep); err != nil {
		t.Fatalf("decode anomaly-scan: %v\n%s", err, scanOut)
	}
	if len(scanRep.DetectedAlerts) == 0 || scanRep.DetectedAlerts[0].Severity != "critical" {
		t.Fatalf("expected critical probe_latency_ms anomaly alert, got %+v", scanRep)
	}

	alertMu.Lock()
	gotBGAlert := false
	gotAnomAlert := false
	for _, ev := range alertEvents {
		if ev == "guardrail.break_glass" {
			gotBGAlert = true
		}
		if ev == "telemetry.anomaly" {
			gotAnomAlert = true
		}
	}
	sigVerified := alertSigOK
	alertMu.Unlock()
	if !sigVerified || !gotBGAlert || !gotAnomAlert {
		t.Fatalf("expected HMAC-verified guardrail.break_glass and telemetry.anomaly webhooks, sig=%v events=%v", sigVerified, alertEvents)
	}

	// =========================================================================
	// DISASTER RECOVERY (.rfdr) ROUND-TRIP FOR ALL 4 MIGRATION V11 TABLES
	// =========================================================================
	snapBytes, _, err := svc.ExportControlPlaneSnapshot(ctx, admin, "Wave7#DisasterRecoveryPassphrase!")
	if err != nil {
		t.Fatalf("ExportControlPlaneSnapshot: %v", err)
	}
	restoreDir := filepath.Join(baseDir, "wave7-dr-restored")
	drRep, err := control.RestoreControlPlaneSnapshot(ctx, restoreDir, snapBytes, "Wave7#DisasterRecoveryPassphrase!")
	if err != nil {
		t.Fatalf("RestoreControlPlaneSnapshot: %v", err)
	}
	for _, tbl := range []string{
		domain.TableFeatureFlags,
		domain.TableGuardrailPolicies,
		domain.TableApprovalRequests,
		domain.TableTelemetryAnomalies,
	} {
		if drRep.TableRowCounts[tbl] < 1 {
			t.Fatalf("expected >=1 row restored in Wave 7 Migration v11 table %s, got %v", tbl, drRep.TableRowCounts)
		}
	}

	// =========================================================================
	// REAL-CHROME VISUAL & ACCESSIBILITY VERIFICATION (1440x900 & 390x844)
	// =========================================================================
	assertNoOverflowAndNoBackticks := func(label string) {
		t.Helper()
		ok := cdp.evalString(t, `String(document.documentElement.scrollWidth <= window.innerWidth + 1 && !document.body.innerText.includes('`+"`"+`'))`)
		if ok != "true" {
			t.Fatalf("horizontal overflow or raw backtick detected on %s", label)
		}
	}

	cdp.setViewport(t, 1440, 900, false)
	cdp.navigateAndWait(t, baseURL+"/login")
	cdp.drainLoadEvents()
	cdp.evalString(t, `(() => {
		document.getElementById('login-email').value = 'wave7-admin@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.getElementById('rf-signin-form').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	// 1. /servers: Zero-Drop Host Cordoning & Drain Evacuation + Declarative Invoker Modal
	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	cdp.evalString(t, `document.getElementById('host-drain-pool-heading')?.scrollIntoView({ behavior: 'instant', block: 'center' }) || ''`)
	saveShot("after-wave7-servers-drain-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /servers")
	if srvCheck := cdp.evalString(t, `(() => {
		const wrap = document.querySelector('.rf-cqi-table-wrap');
		const txt = document.body.innerText;
		return JSON.stringify({
			cqi: wrap ? getComputedStyle(wrap).containerType : '',
			hasActive: txt.includes('Active Pool Eligible'),
			hasCordoned: txt.includes('Cordoned · Drained'),
		});
	})()`); !strings.Contains(srvCheck, `"cqi":"inline-size"`) || !strings.Contains(srvCheck, `"hasActive":true`) || !strings.Contains(srvCheck, `"hasCordoned":true`) {
		t.Fatalf("unexpected /servers drain table state: %s", srvCheck)
	}

	// 2. /projects: Deterministic Feature Flags & Native <input type="checkbox" switch>
	cdp.navigateAndWait(t, baseURL+"/projects?org_id="+org.OrgID)
	cdp.evalString(t, `document.getElementById('feature-flags-form-heading')?.scrollIntoView({ behavior: 'instant', block: 'center' }) || ''`)
	saveShot("after-wave7-projects-feature-flags-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /projects")
	if ffCheck := cdp.evalString(t, `(() => {
		const sw = document.getElementById('ff-enabled');
		const txt = document.body.innerText;
		return JSON.stringify({
			hasSwitchAttr: sw?.hasAttribute('switch'),
			hasKillBadge: txt.includes('KILL-SWITCH ACTIVE'),
			hasRolloutBadge: txt.includes('25% Rollout'),
		});
	})()`); !strings.Contains(ffCheck, `"hasSwitchAttr":true`) || !strings.Contains(ffCheck, `"hasKillBadge":true`) || !strings.Contains(ffCheck, `"hasRolloutBadge":true`) {
		t.Fatalf("unexpected /projects feature flags state: %s", ffCheck)
	}

	// 3. /deployments: Change-Freeze, 4-Eyes Queue & Declarative command="show-modal" Break-Glass Dialog
	cdp.navigateAndWait(t, baseURL+"/deployments?org_id="+org.OrgID)
	cdp.evalString(t, `document.getElementById('guardrail-policy-heading')?.scrollIntoView({ behavior: 'instant', block: 'center' }) || ''`)
	saveShot("after-wave7-deployments-guardrails-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /deployments")
	if dlgCheck := cdp.evalString(t, `(() => {
		const btn = document.querySelector('button[commandfor="break-glass-dlg"][command="show-modal"]');
		const dlg = document.getElementById('break-glass-dlg');
		if (!btn || !dlg) return 'missing';
		btn.click();
		const openAfterClick = dlg.open;
		const overscroll = getComputedStyle(dlg).overscrollBehavior;
		const hasRedundantAria = dlg.hasAttribute('role') || dlg.hasAttribute('aria-modal');
		const closeBtn = dlg.querySelector('button[command="close"][commandfor="break-glass-dlg"]');
		closeBtn?.click();
		return JSON.stringify({ openAfterClick, closedAfterCancel: !dlg.open, overscroll, hasRedundantAria });
	})()`); !strings.Contains(dlgCheck, `"openAfterClick":true`) || !strings.Contains(dlgCheck, `"closedAfterCancel":true`) || !strings.Contains(dlgCheck, `"overscroll":"contain"`) || !strings.Contains(dlgCheck, `"hasRedundantAria":false`) {
		t.Fatalf("unexpected declarative modal dialog behavior on /deployments: %s", dlgCheck)
	}

	// 4. /observability: Gorilla TSDB Rollup Stats & EWMA/MAD Critical Anomaly Ledger
	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	cdp.evalString(t, `document.getElementById('tsdb-anomaly-heading')?.scrollIntoView({ behavior: 'instant', block: 'center' }) || ''`)
	saveShot("after-wave7-observability-anomalies-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /observability")
	if !strings.Contains(cdp.evalString(t, `document.body.innerText`), "CRITICAL · z=") {
		t.Fatalf("expected CRITICAL EWMA/MAD anomaly badge on /observability")
	}

	// Mobile 390x844 captures & overflow verification across all 4 Wave 7 surfaces
	cdp.setViewport(t, 390, 844, true)
	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	cdp.evalString(t, `document.getElementById('host-drain-pool-heading')?.scrollIntoView({ behavior: 'instant', block: 'start' }) || ''`)
	saveShot("after-wave7-servers-drain-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /servers")

	cdp.navigateAndWait(t, baseURL+"/projects?org_id="+org.OrgID)
	cdp.evalString(t, `document.getElementById('feature-flags-form-heading')?.scrollIntoView({ behavior: 'instant', block: 'start' }) || ''`)
	saveShot("after-wave7-projects-feature-flags-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /projects")

	cdp.navigateAndWait(t, baseURL+"/deployments?org_id="+org.OrgID)
	cdp.evalString(t, `document.getElementById('guardrail-policy-heading')?.scrollIntoView({ behavior: 'instant', block: 'start' }) || ''`)
	saveShot("after-wave7-deployments-guardrails-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /deployments")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	cdp.evalString(t, `document.getElementById('tsdb-anomaly-heading')?.scrollIntoView({ behavior: 'instant', block: 'start' }) || ''`)
	saveShot("after-wave7-observability-anomalies-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /observability")
}
