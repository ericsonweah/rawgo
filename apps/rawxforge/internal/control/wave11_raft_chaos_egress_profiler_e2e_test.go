package control_test

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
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

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/control"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/profiles"
)

func TestWave11RaftQuorumChaosGameDaysZeroTrustEgressAndLiveFlamegraphs(t *testing.T) {
	ctx := context.Background()
	svc, ha, cred, baseDir := newTestControlAndAgent(t)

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
		"wave11-admin@firstprinciplelab.test",
		"Consensus & Resilience Architect",
		"FirstPrinciple#2026!",
		"First Principle Sovereign Cloud",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}

	srvRec, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "sovereign-edge-01", "iad1", ha.RPCAddr, cred.RawToken, ha.ServerCertPEM)
	if err != nil {
		t.Fatalf("EnrollBYOSServer: %v", err)
	}

	baseURL := "http://" + svc.Addr()
	_, adminTokRaw, err := svc.MintAPIToken(ctx, admin, org.OrgID, "wave11-admin-cli", domain.RoleOwner, 30)
	if err != nil {
		t.Fatalf("MintAPIToken: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-wave11-cli")
	buildCmd := exec.CommandContext(ctx, "go", "build", "-o", cliBin, "./cmd/rawxforge")
	buildCmd.Dir = svc.AppRoot
	if out, berr := buildCmd.CombinedOutput(); berr != nil {
		t.Fatalf("go build rawxforge CLI failed: %v\n%s", berr, string(out))
	}

	runCLI := func(args ...string) string {
		t.Helper()
		full := append([]string{args[0], "--server", baseURL, "--token", adminTokRaw}, args[1:]...)
		cmd := exec.CommandContext(ctx, cliBin, full...)
		out, cerr := cmd.CombinedOutput()
		if cerr != nil {
			t.Fatalf("CLI %v failed: %v\n%s", args, cerr, string(out))
		}
		return string(out)
	}

	// Signed incident webhook sink for Wave 11 events
	const webhookSecret = "whsec_wave11_raft_chaos_egress_2026"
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

	if _, err := svc.CreateAlertWebhook(ctx, admin, org.OrgID, "Wave 11 Consensus, Chaos & Egress Sink", alertSrv.URL, webhookSecret,
		[]string{"raft.leader_elected", "chaos.gameday_started", "chaos.gameday_aborted", "security.egress_blocked"}); err != nil {
		t.Fatalf("CreateAlertWebhook: %v", err)
	}

	// Materialize and deploy a live RawNode MVC service onto HostAgent
	repoDir := filepath.Join(baseDir, "wave11-rawnode-repo")
	repReport := profiles.DiscoverHostEnvironment(ctx, svc.RawGoRoot)
	if _, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", repoDir, repReport); err != nil {
		t.Fatalf("MaterializeRepresentativeRepo: %v", err)
	}
	rcRepo, err := svc.ConnectRepository(ctx, admin, org.OrgID, "local", "fpl/wave11-sovereign-api", "fpl/wave11-sovereign-api", repoDir, "main", "", "", false)
	if err != nil {
		t.Fatalf("ConnectRepository: %v", err)
	}
	proj, err := svc.CreateProject(ctx, admin, org.OrgID, "Wave 11 Sovereign HA & Resilience", "Raft HA Quorum, Deterministic Chaos, Zero-Trust Egress & Live Flamegraphs")
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	svcRec, err := svc.CreateService(ctx, admin, domain.Service{
		OrgID:           org.OrgID,
		ProjectID:       proj.ProjectID,
		RepoID:          rcRepo.RepoID,
		Name:            "sovereign-core-api",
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
		ServerID:         srvRec.ServerID,
		Name:             "Production",
		Kind:             "production",
		Domain:           "wave11.sovereign.local",
		AllowRootFixture: true,
	})
	if err != nil {
		t.Fatalf("CreateEnvironment: %v", err)
	}

	opInit, err := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{
		OrgID:  org.OrgID,
		EnvID:  prodEnv.EnvID,
		Branch: "main",
	})
	if err != nil {
		t.Fatalf("TriggerDeployment: %v", err)
	}
	wctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	doneOp, wErr := svc.WaitForOperation(wctx, org.OrgID, opInit.OperationID)
	cancel()
	if wErr != nil || doneOp.State != domain.OpSucceeded {
		t.Fatalf("deployment failed: err=%v op=%+v", wErr, doneOp)
	}

	sendEdge := func(path string) (*http.Response, time.Duration) {
		t.Helper()
		start := time.Now()
		req, _ := http.NewRequest(http.MethodGet, "http://"+ha.HTTPAddr+path, nil)
		req.Host = "wave11.sovereign.local"
		resp, rErr := (&http.Client{Timeout: 10 * time.Second}).Do(req)
		if rErr != nil {
			t.Fatalf("GET %s: %v", path, rErr)
		}
		_, _ = io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		return resp, time.Since(start)
	}

	// =========================================================================
	// PILLAR 1: Raft Consensus Multi-Node Control-Plane HA & Leader Election
	// =========================================================================
	raftInitOut := runCLI("raft-init",
		"--org-id", org.OrgID,
		"--name", "Sovereign Global HA Quorum",
		"--voters", "cp-iad-1=us-east,cp-ewr-2=us-northeast,cp-sfo-3=us-west",
	)
	var initCluster domain.RaftQuorumClusterRecord
	if err := json.Unmarshal([]byte(raftInitOut), &initCluster); err != nil || !initCluster.QuorumHealthy || initCluster.LeaderID == "" {
		t.Fatalf("expected healthy 3-voter Raft cluster with active leader, got err=%v out=%s", err, raftInitOut)
	}

	fenceOut := runCLI("raft-action",
		"--org-id", org.OrgID,
		"--action", "propose_fenced_op",
		"--resource", "environment:"+prodEnv.EnvID,
		"--summary", "fenced production cutover lease",
	)
	if !strings.Contains(fenceOut, `"fencing_token":`) {
		t.Fatalf("expected monotonic fencing_token from propose_fenced_op:\n%s", fenceOut)
	}

	// Isolate the active leader -> verify automatic PreVote majority failover elects a new leader!
	oldLeader := initCluster.LeaderID
	failoverOut := runCLI("raft-action",
		"--org-id", org.OrgID,
		"--action", "isolate_peer",
		"--target", oldLeader,
	)
	var failoverRes struct {
		Cluster domain.RaftQuorumClusterRecord `json:"cluster"`
	}
	if err := json.Unmarshal([]byte(failoverOut), &failoverRes); err != nil || !failoverRes.Cluster.QuorumHealthy || failoverRes.Cluster.LeaderID == "" || failoverRes.Cluster.LeaderID == oldLeader {
		t.Fatalf("expected automatic majority failover away from %s, got err=%v out=%s", oldLeader, err, failoverOut)
	}

	// Isolate a second voter -> minority partition (1/3 healthy) MUST reject fenced writes with HTTP 409 Conflict!
	secondLeader := failoverRes.Cluster.LeaderID
	_, _, _ = svc.ExecuteRaftClusterAction(ctx, admin, org.OrgID, control.RaftClusterActionInput{
		Action:       "isolate_peer",
		TargetNodeID: secondLeader,
	})
	minorityBody, _ := json.Marshal(map[string]any{
		"org_id":   org.OrgID,
		"action":   "propose_fenced_op",
		"resource": "split_brain:test",
		"summary":  "must reject in minority partition",
	})
	minReq, _ := http.NewRequest(http.MethodPost, baseURL+"/api/v1/raft-clusters/action", bytes.NewReader(minorityBody))
	minReq.Header.Set("Authorization", "Bearer "+adminTokRaw)
	minReq.Header.Set("Content-Type", "application/json")
	minResp, err := http.DefaultClient.Do(minReq)
	if err != nil {
		t.Fatalf("minority partition POST failed: %v", err)
	}
	_ = minResp.Body.Close()
	if minResp.StatusCode != http.StatusConflict {
		t.Fatalf("expected HTTP 409 Conflict when proposing fenced commit during minority partition, got %d", minResp.StatusCode)
	}

	// Reconnect isolated peers (leaving cp-sfo-3 isolated briefly or healing all, let's heal both and compact snapshot!)
	runCLI("raft-action", "--org-id", org.OrgID, "--action", "reconnect_peer", "--target", oldLeader)
	runCLI("raft-action", "--org-id", org.OrgID, "--action", "reconnect_peer", "--target", secondLeader)
	runCLI("raft-action", "--org-id", org.OrgID, "--action", "elect_leader", "--target", "cp-iad-1")
	snapOut := runCLI("raft-action", "--org-id", org.OrgID, "--action", "compact_snapshot")
	if !strings.Contains(snapOut, `"quorum_healthy": true`) && !strings.Contains(snapOut, `"quorum_healthy":true`) {
		t.Fatalf("expected healthy quorum after reconnect + snapshot compaction:\n%s", snapOut)
	}
	raftStatusOut := runCLI("raft-status", "--org-id", org.OrgID)
	if !strings.Contains(raftStatusOut, "cp-iad-1") || !strings.Contains(raftStatusOut, "Sovereign Global HA Quorum") {
		t.Fatalf("expected raft-status to include cluster & voters:\n%s", raftStatusOut)
	}

	// =========================================================================
	// PILLAR 2: Deterministic Chaos Fault-Injection & Latency GameDays
	// =========================================================================
	// Drill 1: HTTP 503 fault injection with MaxInjectedFaults=2 safety circuit breaker
	gd1Out := runCLI("chaos-start",
		"--org-id", org.OrgID,
		"--env-id", prodEnv.EnvID,
		"--name", "HTTP 503 Safety-Cap Drill",
		"--fault", "http_status",
		"--http-status", "503",
		"--prob", "1.0",
		"--seed", "20261119",
		"--duration-sec", "300",
		"--max-faults", "2",
	)
	var gd1 domain.ChaosGameDayRecord
	if err := json.Unmarshal([]byte(gd1Out), &gd1); err != nil || gd1.GameDayID == "" {
		t.Fatalf("expected ChaosGameDayRecord from chaos-start, got err=%v out=%s", err, gd1Out)
	}

	r1, _ := sendEdge("/")
	r2, _ := sendEdge("/")
	r3, _ := sendEdge("/") // 3rd request hits safety cap (MaxInjectedFaults=2) -> must pass 200 OK!
	if r1.StatusCode != http.StatusServiceUnavailable || r2.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("expected first 2 requests to inject deterministic 503 faults, got %d and %d", r1.StatusCode, r2.StatusCode)
	}
	if r1.Header.Get("X-RawGo-Chaos-GameDay") != gd1.GameDayID {
		t.Fatalf("expected X-RawGo-Chaos-GameDay=%s, got %q", gd1.GameDayID, r1.Header.Get("X-RawGo-Chaos-GameDay"))
	}
	if r3.StatusCode != http.StatusOK {
		t.Fatalf("expected 3rd request after MaxInjectedFaults=2 safety stop to pass 200 OK, got %d", r3.StatusCode)
	}

	// Refresh list so gd1 records its safety_stopped telemetry before starting Drill 2
	chaosListAfterGD1 := runCLI("chaos-list", "--org-id", org.OrgID)
	if !strings.Contains(chaosListAfterGD1, "safety_stopped") {
		t.Fatalf("expected gd1 to transition to safety_stopped in chaos-list:\n%s", chaosListAfterGD1)
	}

	// Drill 2: Latency injection + immediate kill-switch abort
	gd2Out := runCLI("chaos-start",
		"--org-id", org.OrgID,
		"--env-id", prodEnv.EnvID,
		"--name", "Edge Latency Kill-Switch Drill",
		"--fault", "latency",
		"--latency-ms", "55",
		"--jitter-ms", "0",
		"--prob", "1.0",
		"--seed", "99",
		"--max-faults", "20",
	)
	var gd2 domain.ChaosGameDayRecord
	_ = json.Unmarshal([]byte(gd2Out), &gd2)
	latResp, latDur := sendEdge("/")
	if latResp.StatusCode != http.StatusOK || latResp.Header.Get("X-RawGo-Chaos-Fault") != "latency" || latDur < 45*time.Millisecond {
		t.Fatalf("expected injected latency >=45ms with X-RawGo-Chaos-Fault=latency, got status=%d hdr=%q dur=%v",
			latResp.StatusCode, latResp.Header.Get("X-RawGo-Chaos-Fault"), latDur)
	}
	abortOut := runCLI("chaos-abort", "--org-id", org.OrgID, "--gameday-id", gd2.GameDayID)
	if !strings.Contains(abortOut, `"status": "aborted"`) && !strings.Contains(abortOut, `"status":"aborted"`) {
		t.Fatalf("expected chaos-abort to mark GameDay aborted:\n%s", abortOut)
	}
	postAbortResp, _ := sendEdge("/")
	if postAbortResp.Header.Get("X-RawGo-Chaos-Fault") != "" {
		t.Fatalf("expected zero chaos headers after kill-switch abort, got %q", postAbortResp.Header.Get("X-RawGo-Chaos-Fault"))
	}

	// Start a gentle active latency GameDay (prob=0.5, 20ms) so UI shows Active + Kill-Switch button alongside Aborted & Safety-Stopped!
	runCLI("chaos-start",
		"--org-id", org.OrgID,
		"--env-id", prodEnv.EnvID,
		"--name", "Canary Tail-Latency GameDay",
		"--fault", "latency",
		"--latency-ms", "25",
		"--prob", "1.0",
		"--seed", "777",
		"--max-faults", "50",
	)
	_, _ = sendEdge("/")

	// =========================================================================
	// PILLAR 3: Zero-Trust Outbound Egress Firewall & DNS Allowlisting
	// =========================================================================
	runCLI("egress-policy",
		"--org-id", org.OrgID,
		"--env-id", prodEnv.EnvID,
		"--enabled=true",
		"--mode", "enforce",
		"--domains", "api.stripe.com,*.github.com",
		"--ports", "80,443",
		"--block-metadata=true",
	)

	allowStripe := runCLI("egress-verify",
		"--org-id", org.OrgID,
		"--env-id", prodEnv.EnvID,
		"--target", "https://api.stripe.com/v1/charges",
	)
	if !strings.Contains(allowStripe, `"allowed": true`) && !strings.Contains(allowStripe, `"allowed":true`) {
		t.Fatalf("expected allowlisted api.stripe.com:443 to be allowed:\n%s", allowStripe)
	}

	allowWildcard := runCLI("egress-verify",
		"--org-id", org.OrgID,
		"--env-id", prodEnv.EnvID,
		"--target", "https://codeload.github.com/fpl/rawgo",
	)
	if (!strings.Contains(allowWildcard, `"allowed": true`) && !strings.Contains(allowWildcard, `"allowed":true`)) ||
		!strings.Contains(allowWildcard, `"dns_allowlist_match"`) {
		t.Fatalf("expected wildcard *.github.com dns_allowlist_match:\n%s", allowWildcard)
	}

	blockSSRF := runCLI("egress-verify",
		"--org-id", org.OrgID,
		"--env-id", prodEnv.EnvID,
		"--target", "http://169.254.169.254/latest/meta-data/iam/security-credentials",
	)
	if (!strings.Contains(blockSSRF, `"allowed": false`) && !strings.Contains(blockSSRF, `"allowed":false`)) ||
		!strings.Contains(blockSSRF, "cloud_metadata_ssrf") {
		t.Fatalf("expected cloud metadata 169.254.169.254 SSRF target to be blocked:\n%s", blockSSRF)
	}

	blockMappedV6 := runCLI("egress-verify",
		"--org-id", org.OrgID,
		"--env-id", prodEnv.EnvID,
		"--target", "http://[::ffff:127.0.0.1]:80/internal-admin",
	)
	if !strings.Contains(blockMappedV6, "private_rfc1918_loopback") {
		t.Fatalf("expected IPv4-mapped IPv6 loopback [::ffff:127.0.0.1] SSRF bypass to be blocked:\n%s", blockMappedV6)
	}

	// Also verify HostAgent local forward-check HTTP endpoint directly
	fwdCheckResp, err := http.Get("http://" + ha.HTTPAddr + "/_rawxforge/egress/check?env_id=" + prodEnv.EnvID + "&target=https://exfil.evil.example/leak")
	if err != nil {
		t.Fatalf("HostAgent forward-check GET failed: %v", err)
	}
	_ = fwdCheckResp.Body.Close()
	if fwdCheckResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected HostAgent /_rawxforge/egress/check to return 403 Forbidden for unallowlisted domain, got %d", fwdCheckResp.StatusCode)
	}

	// =========================================================================
	// PILLAR 4: Live Continuous CPU/Heap Flamegraph & Goroutine Inspector
	// =========================================================================
	profGoroutine := runCLI("profile-capture",
		"--org-id", org.OrgID,
		"--server-id", srvRec.ServerID,
		"--focus", "goroutine",
		"--max-depth", "10",
	)
	if !strings.Contains(profGoroutine, `"focus": "goroutine"`) && !strings.Contains(profGoroutine, `"focus":"goroutine"`) {
		t.Fatalf("expected goroutine runtime profile snapshot:\n%s", profGoroutine)
	}
	profHeap := runCLI("profile-capture",
		"--org-id", org.OrgID,
		"--server-id", srvRec.ServerID,
		"--focus", "heap",
		"--max-depth", "10",
	)
	if !strings.Contains(profHeap, `"frames":`) {
		t.Fatalf("expected folded frames in heap profile snapshot:\n%s", profHeap)
	}
	profList := runCLI("profile-list", "--org-id", org.OrgID)
	if !strings.Contains(profList, "sovereign-edge-01") {
		t.Fatalf("expected profile-list to return captured snapshots for sovereign-edge-01:\n%s", profList)
	}

	// Verify HMAC-SHA256 signed incident webhooks fired for all 4 Wave 11 event types!
	alertMu.Lock()
	var gotRaft, gotChaosStart, gotChaosAbort, gotEgressBlock bool
	for _, ev := range alertEvents {
		switch ev {
		case "raft.leader_elected":
			gotRaft = true
		case "chaos.gameday_started":
			gotChaosStart = true
		case "chaos.gameday_aborted":
			gotChaosAbort = true
		case "security.egress_blocked":
			gotEgressBlock = true
		}
	}
	sigOK := alertSigOK
	alertMu.Unlock()
	if !sigOK || !gotRaft || !gotChaosStart || !gotChaosAbort || !gotEgressBlock {
		t.Fatalf("expected HMAC-verified Wave 11 webhooks (raft, chaos start/abort, egress blocked); sig=%v events=%v", sigOK, alertEvents)
	}

	// =========================================================================
	// DISASTER RECOVERY (.rfdr) ROUND-TRIP FOR ALL 4 MIGRATION V15 TABLES
	// =========================================================================
	snapBytes, _, err := svc.ExportControlPlaneSnapshot(ctx, admin, "Wave11#SovereignQuorumDR!")
	if err != nil {
		t.Fatalf("ExportControlPlaneSnapshot: %v", err)
	}
	drRep, err := control.RestoreControlPlaneSnapshot(ctx, filepath.Join(baseDir, "wave11-dr-restored"), snapBytes, "Wave11#SovereignQuorumDR!")
	if err != nil {
		t.Fatalf("RestoreControlPlaneSnapshot: %v", err)
	}
	for _, tbl := range []string{
		domain.TableRaftClusters,
		domain.TableChaosGameDays,
		domain.TableEgressPolicies,
		domain.TableProfileSnapshots,
	} {
		if drRep.TableRowCounts[tbl] < 1 {
			t.Fatalf("expected >=1 row restored in Wave 11 Migration v15 table %s, got %v", tbl, drRep.TableRowCounts)
		}
	}

	// =========================================================================
	// REAL-CHROME VISUAL & MODERN-WEB-GUIDANCE VERIFICATION (1440x900 & 390x844)
	// =========================================================================
	assertNoOverflowAndNoBackticks := func(label string) {
		t.Helper()
		ok := cdp.evalString(t, `String(document.documentElement.scrollWidth <= window.innerWidth + 1 && !document.body.innerText.includes('`+"`"+`'))`)
		if ok != "true" {
			t.Fatalf("horizontal overflow or raw backtick detected on %s", label)
		}
	}

	scrollSection := func(id, block string) {
		t.Helper()
		cdp.evalString(t, `(() => {
			const el = document.getElementById('`+id+`');
			if (!el) return '';
			el.scrollIntoView({ behavior: 'instant', block: '`+block+`' });
			void document.body.offsetHeight;
			el.scrollIntoView({ behavior: 'instant', block: '`+block+`' });
			return '';
		})()`)
		time.Sleep(80 * time.Millisecond)
		cdp.evalString(t, `document.getElementById('`+id+`')?.scrollIntoView({ behavior: 'instant', block: '`+block+`' }) || ''`)
	}

	cdp.setViewport(t, 1440, 900, false)
	cdp.navigateAndWait(t, baseURL+"/login")
	cdp.drainLoadEvents()
	cdp.evalString(t, `(() => {
		document.getElementById('login-email').value = 'wave11-admin@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.getElementById('rf-signin-form').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	// 1. /servers: Raft Consensus Multi-Node HA Quorum + Size-Aware @container Peer Cards
	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("raft-quorum-section", "end")
	raftDesktopLayout := cdp.evalString(t, `(() => {
		const spotlight = document.querySelector('[data-raft-spotlight="leader"] .rf-raft-peer-card');
		const details = spotlight?.querySelector('.rf-raft-peer-details');
		if (!spotlight || !details) {
			return JSON.stringify({
				missing: true,
				href: location.href,
				secText: document.getElementById('raft-quorum-section')?.innerText?.slice(0, 400) || document.body.innerText.slice(0, 250),
			});
		}
		return JSON.stringify({
			dir: getComputedStyle(spotlight).flexDirection,
			detailsDisplay: getComputedStyle(details).display,
		});
	})()`)
	if !strings.Contains(raftDesktopLayout, `"dir":"row"`) || !strings.Contains(raftDesktopLayout, `"detailsDisplay":"block"`) {
		t.Fatalf("expected wide @container (>=600px) Raft leader spotlight to use row layout and display details, got %s", raftDesktopLayout)
	}
	saveShot("after-wave11-servers-raft-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /servers raft")

	// 2. /deployments: Deterministic Chaos GameDays + Accordion --toggle-all aria-expanded sync
	cdp.navigateAndWait(t, baseURL+"/deployments?org_id="+org.OrgID)
	scrollSection("chaos-gamedays-section", "end")
	chaosAccState := cdp.evalString(t, `(() => {
		const btn = document.querySelector('#chaos-gamedays-section button[command="--toggle-all"]');
		const items = [...document.querySelectorAll('#chaos-gameday-accordion details')];
		if (!btn || items.length < 2) return 'missing';
		const initialExpanded = btn.getAttribute('aria-expanded');

		// Collapse all via --toggle-all command button
		btn.click();
		const afterCollapseBtn = btn.getAttribute('aria-expanded');
		const anyOpenAfterCollapse = items.some((d) => d.open);

		// Expand all via --toggle-all command button
		btn.click();
		const afterExpandBtn = btn.getAttribute('aria-expanded');

		// Manually close a single <details> and dispatch toggle -> button aria-expanded must sync to "false"!
		items[1].open = false;
		items[1].dispatchEvent(new Event('toggle'));
		const afterManualSingleClose = btn.getAttribute('aria-expanded');

		// Re-open all for clean screenshot
		items[1].open = true;
		items[1].dispatchEvent(new Event('toggle'));

		return JSON.stringify({
			initialExpanded,
			afterCollapseBtn,
			anyOpenAfterCollapse,
			afterExpandBtn,
			afterManualSingleClose,
		});
	})()`)
	if !strings.Contains(chaosAccState, `"initialExpanded":"true"`) ||
		!strings.Contains(chaosAccState, `"afterCollapseBtn":"false"`) ||
		!strings.Contains(chaosAccState, `"anyOpenAfterCollapse":false`) ||
		!strings.Contains(chaosAccState, `"afterExpandBtn":"true"`) ||
		!strings.Contains(chaosAccState, `"afterManualSingleClose":"false"`) {
		t.Fatalf("unexpected --toggle-all accordion sync behavior: %s", chaosAccState)
	}
	saveShot("after-wave11-deployments-chaos-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /deployments chaos")

	// 3. /networking: Zero-Trust Outbound Egress Firewall + Exclusive <details name="..."> Accordion
	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("egress-firewall-section", "end")
	egressExclusiveState := cdp.evalString(t, `(() => {
		const items = [...document.querySelectorAll('#egress-firewall-section details[name^="egress-audit-"]')];
		if (items.length < 2) return 'missing';
		const initialOpenCount = items.filter((d) => d.open).length;
		// Open second forensic item -> first must automatically close!
		items[1].open = true;
		items[1].dispatchEvent(new Event('toggle'));
		const openAfterSwitch = items.filter((d) => d.open).length;
		return JSON.stringify({ initialOpenCount, openAfterSwitch, secondOpen: items[1].open });
	})()`)
	if !strings.Contains(egressExclusiveState, `"initialOpenCount":1`) ||
		!strings.Contains(egressExclusiveState, `"openAfterSwitch":1`) ||
		!strings.Contains(egressExclusiveState, `"secondOpen":true`) {
		t.Fatalf("expected mutually exclusive <details name=...> egress forensic items, got %s", egressExclusiveState)
	}
	saveShot("after-wave11-networking-egress-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /networking egress")

	// 4. /observability: Live Flamegraph + interestfor / popover="hint" Tooltip Inspection
	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("live-flamegraph-section", "start")
	flameBefore := cdp.evalString(t, `(() => {
		const trigger = document.querySelector('#live-flamegraph-section button.rf-flame-bar.is-hot[interestfor][popovertarget]')
			|| document.querySelector('#live-flamegraph-section button.rf-flame-bar[interestfor][popovertarget]');
		if (!trigger) return 'missing-trigger';
		trigger.dataset.rfSelectedFlame = '1';
		const tipId = trigger.getAttribute('interestfor');
		const tip = document.getElementById(tipId);
		if (!tip) return 'missing-tip';
		const roleBefore = tip.getAttribute('role');
		const expandedBefore = trigger.getAttribute('aria-expanded');
		trigger.click();
		return JSON.stringify({ roleBefore, expandedBefore });
	})()`)
	// Allow HTML Popover queued toggle task + 150ms entry transition to complete
	time.Sleep(180 * time.Millisecond)
	flameAfter := cdp.evalString(t, `(() => {
		const trigger = document.querySelector('#live-flamegraph-section button[data-rf-selected-flame="1"]');
		const tip = trigger ? document.getElementById(trigger.getAttribute('interestfor')) : null;
		if (!trigger || !tip) return 'missing';
		return JSON.stringify({
			isOpen: tip.matches(':popover-open'),
			expandedAfter: trigger.getAttribute('aria-expanded'),
		});
	})()`)
	if !strings.Contains(flameBefore, `"roleBefore":"tooltip"`) ||
		!strings.Contains(flameBefore, `"expandedBefore":"false"`) ||
		!strings.Contains(flameAfter, `"isOpen":true`) ||
		!strings.Contains(flameAfter, `"expandedAfter":"true"`) {
		t.Fatalf("unexpected interestfor / popover=hint tooltip behavior: before=%s after=%s", flameBefore, flameAfter)
	}
	saveShot("after-wave11-observability-flamegraph-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /observability flamegraph")

	// Mobile 390x844 captures & container-query / overflow verification across all 4 Wave 11 surfaces
	cdp.setViewport(t, 390, 844, true)

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("raft-quorum-section", "start")
	raftMobileLayout := cdp.evalString(t, `(() => {
		const card = document.querySelector('#raft-quorum-section .rf-raft-peer-card');
		const details = card?.querySelector('.rf-raft-peer-details');
		if (!card || !details) return 'missing';
		return JSON.stringify({
			dir: getComputedStyle(card).flexDirection,
			detailsDisplay: getComputedStyle(details).display,
		});
	})()`)
	if !strings.Contains(raftMobileLayout, `"dir":"column"`) || !strings.Contains(raftMobileLayout, `"detailsDisplay":"none"`) {
		t.Fatalf("expected narrow @container (<440px) on 390x844 mobile to stack column and hide extra peer details, got %s", raftMobileLayout)
	}
	saveShot("after-wave11-servers-raft-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /servers raft")

	cdp.navigateAndWait(t, baseURL+"/deployments?org_id="+org.OrgID)
	scrollSection("chaos-ledger-heading", "start")
	saveShot("after-wave11-deployments-chaos-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /deployments chaos")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("egress-firewall-section", "start")
	saveShot("after-wave11-networking-egress-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /networking egress")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	cdp.evalString(t, `(() => {
		const fg = document.querySelector('#live-flamegraph-section .rf-flamegraph');
		fg?.scrollIntoView({ behavior: 'instant', block: 'center' });
		const btn = fg?.querySelector('button.rf-flame-bar.is-hot[interestfor]') || fg?.querySelector('button.rf-flame-bar[interestfor]');
		btn?.click();
		return '';
	})()`)
	time.Sleep(180 * time.Millisecond)
	saveShot("after-wave11-observability-flamegraph-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /observability flamegraph")
}
