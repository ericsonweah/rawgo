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
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/control"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/profiles"
)

func TestWave12GeoDNSEnclaveCDCStreamAndPIDAutoscaler(t *testing.T) {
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
		"wave12-admin@firstprinciplelab.test",
		"Global Anycast & Confidential Cloud Lead",
		"FirstPrinciple#2026!",
		"First Principle Global Mesh",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}

	srvRec, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "confidential-enclave-01", "iad1", ha.RPCAddr, cred.RawToken, ha.ServerCertPEM)
	if err != nil {
		t.Fatalf("EnrollBYOSServer: %v", err)
	}

	baseURL := "http://" + svc.Addr()
	_, adminTokRaw, err := svc.MintAPIToken(ctx, admin, org.OrgID, "wave12-admin-cli", domain.RoleOwner, 30)
	if err != nil {
		t.Fatalf("MintAPIToken: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-wave12-cli")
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

	// Signed incident webhook sink for Wave 12 events
	const webhookSecret = "whsec_wave12_geodns_enclave_cdc_autoscaler"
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

	if _, err := svc.CreateAlertWebhook(ctx, admin, org.OrgID, "Wave 12 Global Mesh & Enclave Sink", alertSrv.URL, webhookSecret, []string{
		"geodns.region_evacuated",
		"geodns.failover_triggered",
		"enclave.host_attested",
		"enclave.attestation_blocked",
		"cdc.mutation_emitted",
		"autoscaler.scaled",
	}); err != nil {
		t.Fatalf("CreateAlertWebhook: %v", err)
	}

	// Materialize and deploy a live RawNode MVC service onto HostAgent
	repoDir := filepath.Join(baseDir, "wave12-rawnode-repo")
	repReport := profiles.DiscoverHostEnvironment(ctx, svc.RawGoRoot)
	if _, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", repoDir, repReport); err != nil {
		t.Fatalf("MaterializeRepresentativeRepo: %v", err)
	}
	rcRepo, err := svc.ConnectRepository(ctx, admin, org.OrgID, "local", "fpl/wave12-global-api", "fpl/wave12-global-api", repoDir, "main", "", "", false)
	if err != nil {
		t.Fatalf("ConnectRepository: %v", err)
	}
	proj, err := svc.CreateProject(ctx, admin, org.OrgID, "Wave 12 Global Mesh & Enclave", "Geo-DNS Anycast, Confidential PCR Sealing, CDC Replay & PID Autoscaler")
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	svcRec, err := svc.CreateService(ctx, admin, domain.Service{
		OrgID:           org.OrgID,
		ProjectID:       proj.ProjectID,
		RepoID:          rcRepo.RepoID,
		Name:            "global-anycast-api",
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
		Name:             "Global Production",
		Kind:             "production",
		Domain:           "wave12.anycast.local",
		AllowRootFixture: true,
	})
	if err != nil {
		t.Fatalf("CreateEnvironment: %v", err)
	}
	runCLI("env-set",
		"--org-id", org.OrgID,
		"--env-id", prodEnv.EnvID,
		"--key", "STRIPE_ENCLAVE_KEY",
		"--value", "sk_live_confidential_sealed_secret_2026",
	)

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

	sendEdge := func(path string) *http.Response {
		t.Helper()
		req, _ := http.NewRequest(http.MethodGet, "http://"+ha.HTTPAddr+path, nil)
		req.Host = "wave12.anycast.local"
		resp, rErr := (&http.Client{Timeout: 10 * time.Second}).Do(req)
		if rErr != nil {
			t.Fatalf("GET %s: %v", path, rErr)
		}
		_, _ = io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		return resp
	}

	// =========================================================================
	// PILLAR 1: Multi-Region Geo-DNS & Latency-Weighted Anycast Failover
	// =========================================================================
	runCLI("geodns-policy",
		"--org-id", org.OrgID,
		"--env-id", prodEnv.EnvID,
		"--enabled=true",
		"--latency-bias", "85",
		"--endpoints", "us-east=iad.wave12.anycast.local=100=11,eu-central=fra.wave12.anycast.local=100=14,ap-northeast=nrt.wave12.anycast.local=100=18",
	)
	simPrimary := runCLI("geodns-simulate",
		"--org-id", org.OrgID,
		"--env-id", prodEnv.EnvID,
		"--client-region", "eu-central",
	)
	if !strings.Contains(simPrimary, `"selected_region": "eu-central"`) && !strings.Contains(simPrimary, `"selected_region":"eu-central"`) {
		t.Fatalf("expected eu-central primary Geo-DNS resolution:\n%s", simPrimary)
	}

	evacOut := runCLI("geodns-evacuate",
		"--org-id", org.OrgID,
		"--env-id", prodEnv.EnvID,
		"--region", "eu-central",
		"--evacuated=true",
		"--reason", "Frankfurt subsea fiber cut",
	)
	if !strings.Contains(evacOut, `"pool_health_pct": 67`) && !strings.Contains(evacOut, `"pool_health_pct":67`) {
		t.Fatalf("expected pool_health_pct=67 after evacuating 1 of 3 regions:\n%s", evacOut)
	}

	simFailover := runCLI("geodns-simulate",
		"--org-id", org.OrgID,
		"--env-id", prodEnv.EnvID,
		"--client-region", "eu-central",
	)
	if (!strings.Contains(simFailover, `"failover_triggered": true`) && !strings.Contains(simFailover, `"failover_triggered":true`)) ||
		(!strings.Contains(simFailover, `"selected_region": "us-east"`) && !strings.Contains(simFailover, `"selected_region":"us-east"`)) {
		t.Fatalf("expected automatic Anycast failover from eu-central to us-east:\n%s", simFailover)
	}

	// =========================================================================
	// PILLAR 2: Confidential Computing & TPM/Enclave Host Attestation
	// =========================================================================
	attestOK := runCLI("enclave-attest",
		"--org-id", org.OrgID,
		"--server-id", srvRec.ServerID,
		"--profile", "tpm2-quote",
		"--pin-baseline=true",
	)
	if (!strings.Contains(attestOK, `"status": "verified"`) && !strings.Contains(attestOK, `"status":"verified"`)) ||
		(!strings.Contains(attestOK, `"last_unseal_verified": true`) && !strings.Contains(attestOK, `"last_unseal_verified":true`)) {
		t.Fatalf("expected verified TPM/Enclave PCR quote and unsealed Vault bundle:\n%s", attestOK)
	}
	unsealReceiptPath := filepath.Join(ha.HostDir, "enclave", "srv_"+srvRec.ServerID+".unseal.json")
	if _, sErr := os.Stat(unsealReceiptPath); sErr != nil {
		t.Fatalf("expected confidential PCR unseal receipt on HostAgent at %s: %v", unsealReceiptPath, sErr)
	}

	// Simulate 1-bit binary tamper on HostAgent -> secret unwrap MUST fail closed with HTTP 409 Conflict!
	ha.SetSimulateBinaryTamper(true)
	tamperBody, _ := json.Marshal(map[string]any{
		"org_id":           org.OrgID,
		"server_id":        srvRec.ServerID,
		"enclave_profile":  "tpm2-quote",
		"pin_new_baseline": false,
	})
	tamperReq, _ := http.NewRequest(http.MethodPost, baseURL+"/api/v1/enclave-attestations", bytes.NewReader(tamperBody))
	tamperReq.Header.Set("Authorization", "Bearer "+adminTokRaw)
	tamperReq.Header.Set("Content-Type", "application/json")
	tamperResp, err := http.DefaultClient.Do(tamperReq)
	if err != nil {
		t.Fatalf("tampered enclave POST failed: %v", err)
	}
	_ = tamperResp.Body.Close()
	if tamperResp.StatusCode != http.StatusConflict {
		t.Fatalf("expected HTTP 409 Conflict when HostAgent PCR4 binary measurement drifts, got %d", tamperResp.StatusCode)
	}

	// Restore untampered binary measurement and re-verify so host returns to verified green state
	ha.SetSimulateBinaryTamper(false)
	reVerified := runCLI("enclave-attest",
		"--org-id", org.OrgID,
		"--server-id", srvRec.ServerID,
		"--profile", "tpm2-quote",
	)
	if !strings.Contains(reVerified, `"status": "verified"`) && !strings.Contains(reVerified, `"status":"verified"`) {
		t.Fatalf("expected verified status after clearing binary tamper:\n%s", reVerified)
	}

	// =========================================================================
	// PILLAR 3: Immutable Change-Data-Capture (CDC) Event Streaming & Replay
	// =========================================================================
	runCLI("cdc-config",
		"--org-id", org.OrgID,
		"--enabled=true",
		"--webhook-fanout=true",
	)

	emit1 := runCLI("cdc-emit",
		"--org-id", org.OrgID,
		"--entity-type", "deployment_slot",
		"--entity-id", "slot_blue",
		"--op", "INSERT",
		"--summary", "provisioned blue slot",
	)
	emit2 := runCLI("cdc-emit",
		"--org-id", org.OrgID,
		"--entity-type", "deployment_slot",
		"--entity-id", "slot_green",
		"--op", "INSERT",
		"--summary", "provisioned green slot",
	)
	var emit2Parsed struct {
		Event domain.CDCStreamEventItem `json:"event"`
	}
	if err := json.Unmarshal([]byte(emit2), &emit2Parsed); err != nil || emit2Parsed.Event.Seq == 0 {
		t.Fatalf("failed to parse emit2 seq (%s): %v\n%s", emit1, err, emit2)
	}
	seqBeforeDelete := emit2Parsed.Event.Seq

	runCLI("cdc-emit",
		"--org-id", org.OrgID,
		"--entity-type", "deployment_slot",
		"--entity-id", "slot_blue",
		"--op", "DELETE",
		"--summary", "retired blue slot",
	)

	cpOut := runCLI("cdc-checkpoint",
		"--org-id", org.OrgID,
		"--consumer", "warehouse-replica-sink",
		"--ack-seq", strconv.FormatUint(seqBeforeDelete, 10),
	)
	if !strings.Contains(cpOut, `"lag_events": 1`) && !strings.Contains(cpOut, `"lag_events":1`) {
		t.Fatalf("expected lag_events=1 after checkpointing at seqBeforeDelete:\n%s", cpOut)
	}

	// Point-in-time replay at seqBeforeDelete -> MUST reconstruct 2 active deployment_slot entities!
	replayPast := runCLI("cdc-replay",
		"--org-id", org.OrgID,
		"--entity-type", "deployment_slot",
		"--up-to-seq", strconv.FormatUint(seqBeforeDelete, 10),
	)
	if (!strings.Contains(replayPast, `"active_entity_count": 2`) && !strings.Contains(replayPast, `"active_entity_count":2`)) ||
		(!strings.Contains(replayPast, `"chain_verified": true`) && !strings.Contains(replayPast, `"chain_verified":true`)) {
		t.Fatalf("expected 2 active deployment_slot entities at point-in-time seq %d:\n%s", seqBeforeDelete, replayPast)
	}

	// Replay at head (0) -> MUST reflect deletion of slot_blue (1 active deployment_slot)!
	replayHead := runCLI("cdc-replay",
		"--org-id", org.OrgID,
		"--entity-type", "deployment_slot",
		"--up-to-seq", "0",
	)
	if !strings.Contains(replayHead, `"active_entity_count": 1`) && !strings.Contains(replayHead, `"active_entity_count":1`) {
		t.Fatalf("expected 1 active deployment_slot entity at stream head:\n%s", replayHead)
	}

	// =========================================================================
	// PILLAR 4: Adaptive Autoscaling & Queue-Lag Horizontal Replica Autopilot
	// =========================================================================
	runCLI("autoscaler-policy",
		"--org-id", org.OrgID,
		"--env-id", prodEnv.EnvID,
		"--enabled=true",
		"--min", "2",
		"--max", "8",
		"--target-p95", "100",
		"--target-inflight", "12",
		"--target-lag", "20",
		"--up-cooldown", "10",
		"--down-cooldown", "60",
	)

	initEdgeResp := sendEdge("/")
	if initEdgeResp.Header.Get("X-RawGo-Replica-Count") != "2" {
		t.Fatalf("expected initial X-RawGo-Replica-Count=2 on HostAgent edge, got %q", initEdgeResp.Header.Get("X-RawGo-Replica-Count"))
	}

	scaleOutJSON := runCLI("autoscaler-eval",
		"--org-id", org.OrgID,
		"--env-id", prodEnv.EnvID,
		"--p95-ms", "265",
		"--inflight", "44",
		"--queue-lag", "96",
	)
	var scaledRec domain.AutoscalerPolicyRecord
	if err := json.Unmarshal([]byte(scaleOutJSON), &scaledRec); err != nil || scaledRec.LastAction != "scale_out" || scaledRec.CurrentReplicas <= 2 {
		t.Fatalf("expected PID scale_out above 2 replicas, got err=%v out=%s", err, scaleOutJSON)
	}

	scaledEdgeResp := sendEdge("/")
	if scaledEdgeResp.Header.Get("X-RawGo-Replica-Count") != strconv.Itoa(scaledRec.CurrentReplicas) {
		t.Fatalf("expected live HostAgent X-RawGo-Replica-Count=%d after PID scale_out, got %q",
			scaledRec.CurrentReplicas, scaledEdgeResp.Header.Get("X-RawGo-Replica-Count"))
	}

	cooldownJSON := runCLI("autoscaler-eval",
		"--org-id", org.OrgID,
		"--env-id", prodEnv.EnvID,
		"--p95-ms", "280",
		"--inflight", "50",
		"--queue-lag", "110",
	)
	if !strings.Contains(cooldownJSON, `"last_action": "hold_cooldown"`) && !strings.Contains(cooldownJSON, `"last_action":"hold_cooldown"`) {
		t.Fatalf("expected hold_cooldown stabilization on back-to-back spike:\n%s", cooldownJSON)
	}

	// Verify HMAC-SHA256 signed incident webhooks fired for all 6 Wave 12 event types!
	alertMu.Lock()
	seen := make(map[string]bool)
	for _, ev := range alertEvents {
		seen[ev] = true
	}
	sigOK := alertSigOK
	alertMu.Unlock()
	for _, wantEv := range []string{
		"geodns.region_evacuated",
		"geodns.failover_triggered",
		"enclave.host_attested",
		"enclave.attestation_blocked",
		"cdc.mutation_emitted",
		"autoscaler.scaled",
	} {
		if !sigOK || !seen[wantEv] {
			t.Fatalf("expected HMAC-verified webhook %q; sig=%v seen=%v", wantEv, sigOK, alertEvents)
		}
	}

	// =========================================================================
	// DISASTER RECOVERY (.rfdr) ROUND-TRIP FOR ALL 4 MIGRATION V16 TABLES
	// =========================================================================
	snapBytes, _, err := svc.ExportControlPlaneSnapshot(ctx, admin, "Wave12#GlobalMeshEnclaveDR!")
	if err != nil {
		t.Fatalf("ExportControlPlaneSnapshot: %v", err)
	}
	drRep, err := control.RestoreControlPlaneSnapshot(ctx, filepath.Join(baseDir, "wave12-dr-restored"), snapBytes, "Wave12#GlobalMeshEnclaveDR!")
	if err != nil {
		t.Fatalf("RestoreControlPlaneSnapshot: %v", err)
	}
	for _, tbl := range []string{
		domain.TableGeoDNSPolicies,
		domain.TableEnclaveAttestations,
		domain.TableCDCStreams,
		domain.TableAutoscalerPolicies,
	} {
		if drRep.TableRowCounts[tbl] < 1 {
			t.Fatalf("expected >=1 row restored in Wave 12 Migration v16 table %s, got %v", tbl, drRep.TableRowCounts)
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
		document.getElementById('login-email').value = 'wave12-admin@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.getElementById('rf-signin-form').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	// 1. /networking: Geo-DNS Anycast Pool + progress-ring + range slider + composite role="toolbar"
	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("geodns-anycast-section", "end")
	geoUIState := cdp.evalString(t, `(() => {
		const ring = document.querySelector('#geodns-anycast-section progress.rf-progress-ring');
		const ringCenter = document.querySelector('#geodns-anycast-section .rf-progress-ring-content');
		const slider = document.getElementById('geodns-latency-bias');
		const out = document.querySelector('output[data-slider-for="geodns-latency-bias"]');
		const toolbar = document.querySelector('#geodns-anycast-section [role="toolbar"]');
		const tokyoBtn = toolbar?.querySelector('button[data-preset-value="ap-northeast"]');
		const euBtn = toolbar?.querySelector('button[data-preset-value="eu-central"]');
		if (!ring || !ringCenter || !slider || !out || !toolbar || !tokyoBtn || !euBtn) return 'missing';

		// Move range slider -> verify --control-value, aria-valuetext, and <output> sync
		slider.value = '95';
		slider.dispatchEvent(new Event('input', { bubbles: true }));

		// Click toolbar preset button -> verify mutually exclusive aria-pressed + input value + live status
		tokyoBtn.click();
		return JSON.stringify({
			ringVal: ring.getAttribute('value'),
			ringCenterHidden: ringCenter.getAttribute('aria-hidden'),
			sliderCtrlVar: slider.style.getPropertyValue('--control-value'),
			sliderAriaText: slider.getAttribute('aria-valuetext'),
			outputText: out.textContent,
			tokyoPressed: tokyoBtn.getAttribute('aria-pressed'),
			euPressed: euBtn.getAttribute('aria-pressed'),
			clientInput: document.getElementById('geodns-client-region')?.value,
			statusText: document.getElementById('geodns-toolbar-status')?.textContent,
		});
	})()`)
	if !strings.Contains(geoUIState, `"ringVal":"67"`) ||
		!strings.Contains(geoUIState, `"ringCenterHidden":"true"`) ||
		!strings.Contains(geoUIState, `"sliderCtrlVar":"95"`) ||
		!strings.Contains(geoUIState, `"sliderAriaText":"95%"`) ||
		!strings.Contains(geoUIState, `"outputText":"95%"`) ||
		!strings.Contains(geoUIState, `"tokyoPressed":"true"`) ||
		!strings.Contains(geoUIState, `"euPressed":"false"`) ||
		!strings.Contains(geoUIState, `"clientInput":"ap-northeast"`) {
		t.Fatalf("unexpected Geo-DNS progress-ring / slider / toolbar behavior: %s", geoUIState)
	}
	saveShot("after-wave12-networking-geodns-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /networking geodns")

	// 2. /servers: Confidential Computing & TPM/Enclave Host PCR Attestation
	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("enclave-attestation-section", "end")
	enclaveVisible := cdp.evalString(t, `String(Boolean(document.getElementById('enclave-attestation-section')?.innerText.includes('PCR Quote Verified')))`)
	if enclaveVisible != "true" {
		t.Fatalf("expected PCR Quote Verified badge on /servers, got %s", enclaveVisible)
	}
	saveShot("after-wave12-servers-enclave-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /servers enclave")

	// 3. /observability: Immutable Hash-Chained CDC Event Stream & Replay
	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("cdc-stream-section", "start")
	cdcState := cdp.evalString(t, `(() => {
		const bar = document.querySelector('#cdc-stream-section [role="toolbar"]');
		const slotsBtn = bar?.querySelector('button[data-preset-value="deployment_slot"]');
		slotsBtn?.click();
		return JSON.stringify({
			verified: document.getElementById('cdc-stream-section')?.innerText.includes('SHA-256 Verified'),
			slotsPressed: slotsBtn?.getAttribute('aria-pressed'),
			entityVal: document.getElementById('cdc-replay-entity')?.value,
		});
	})()`)
	if !strings.Contains(cdcState, `"verified":true`) ||
		!strings.Contains(cdcState, `"slotsPressed":"true"`) ||
		!strings.Contains(cdcState, `"entityVal":"deployment_slot"`) {
		t.Fatalf("unexpected CDC stream UI / toolbar behavior: %s", cdcState)
	}
	saveShot("after-wave12-observability-cdc-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /observability cdc")

	// 4. /deployments: Adaptive PID & Queue-Lag Horizontal Replica Autopilot
	cdp.navigateAndWait(t, baseURL+"/deployments?org_id="+org.OrgID)
	scrollSection("autoscaler-autopilot-section", "end")
	autoUIState := cdp.evalString(t, `(() => {
		const ring = document.querySelector('#autoscaler-autopilot-section progress.rf-progress-ring');
		const slider = document.getElementById('autoscaler-target-p95');
		slider.value = '140';
		slider.dispatchEvent(new Event('input', { bubbles: true }));
		return JSON.stringify({
			hasRing: Boolean(ring),
			ariaValueText: ring?.getAttribute('aria-valuetext') || '',
			sliderAria: slider.getAttribute('aria-valuetext'),
		});
	})()`)
	if !strings.Contains(autoUIState, `"hasRing":true`) || !strings.Contains(autoUIState, `"sliderAria":"140ms"`) {
		t.Fatalf("unexpected Autoscaler progress-ring / slider state: %s", autoUIState)
	}
	saveShot("after-wave12-deployments-autoscaler-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /deployments autoscaler")

	// Mobile 390x844 captures & overflow verification across all 4 Wave 12 surfaces
	cdp.setViewport(t, 390, 844, true)

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("geodns-anycast-section", "start")
	saveShot("after-wave12-networking-geodns-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /networking geodns")

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("enclave-attestation-section", "start")
	saveShot("after-wave12-servers-enclave-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /servers enclave")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("cdc-stream-section", "start")
	saveShot("after-wave12-observability-cdc-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /observability cdc")

	cdp.navigateAndWait(t, baseURL+"/deployments?org_id="+org.OrgID)
	scrollSection("autoscaler-autopilot-section", "start")
	saveShot("after-wave12-deployments-autoscaler-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /deployments autoscaler")
}
