package control_test

import (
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

func TestWave10W3CTracesSandboxedWasmDriftSelfHealAndHybridPQC(t *testing.T) {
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
		"wave10-admin@firstprinciplelab.test",
		"Quantum & Autonomous Edge Lead",
		"FirstPrinciple#2026!",
		"First Principle Autonomous Cloud",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}

	srvRec, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "quantum-edge-01", "iad1", ha.RPCAddr, cred.RawToken, ha.ServerCertPEM)
	if err != nil {
		t.Fatalf("EnrollBYOSServer: %v", err)
	}

	baseURL := "http://" + svc.Addr()
	_, adminTokRaw, err := svc.MintAPIToken(ctx, admin, org.OrgID, "wave10-admin-cli", domain.RoleOwner, 30)
	if err != nil {
		t.Fatalf("MintAPIToken: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-wave10-cli")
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

	// Signed incident webhook sink for reconcile.drift_healed and pqc.release_attested
	const webhookSecret = "whsec_wave10_autonomous_pqc_2026"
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

	if _, err := svc.CreateAlertWebhook(ctx, admin, org.OrgID, "Drift & PQC Audit Sink", alertSrv.URL, webhookSecret,
		[]string{"reconcile.drift_healed", "pqc.release_attested"}); err != nil {
		t.Fatalf("CreateAlertWebhook: %v", err)
	}

	// Materialize RawNode MVC repository with /echo-trace, /slow-tail, and /fail-503 endpoints
	repoDir := filepath.Join(baseDir, "wave10-rawnode-repo")
	repReport := profiles.DiscoverHostEnvironment(ctx, svc.RawGoRoot)
	if _, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", repoDir, repReport); err != nil {
		t.Fatalf("MaterializeRepresentativeRepo: %v", err)
	}
	origMJSBytes, err := os.ReadFile(filepath.Join(repoDir, "server.mjs"))
	if err != nil {
		t.Fatalf("read server.mjs: %v", err)
	}
	wave10Routes := `
app.get('/echo-trace', (req, res) => {
  res.status(200).json({ ok: true, traceparent: req.headers['traceparent'] || '' });
});
app.get('/slow-tail', (_req, res) => {
  setTimeout(() => res.status(200).json({ ok: true, slow: true }), 90);
});
app.get('/fail-503', (_req, res) => res.status(503).json({ error: 'simulated upstream 503' }));
`
	v1MJS := strings.Replace(string(origMJSBytes), "const nodeHandler = rawnodeHttpMod.createNodeHandler(app);", wave10Routes+"\nconst nodeHandler = rawnodeHttpMod.createNodeHandler(app);", 1)
	commitV1 := commitRepoFiles(t, ctx, repoDir, "feat: wave10 trace echo & tail endpoints", map[string]string{"server.mjs": v1MJS})

	rcRepo, err := svc.ConnectRepository(ctx, admin, org.OrgID, "local", "fpl/wave10-quantum-api", "fpl/wave10-quantum-api", repoDir, "main", "", "", false)
	if err != nil {
		t.Fatalf("ConnectRepository: %v", err)
	}
	proj, err := svc.CreateProject(ctx, admin, org.OrgID, "Wave 10 Quantum & Autonomous Edge", "W3C Traces, Fuel-Metered Wasm, Drift Self-Heal & Hybrid PQC")
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	svcRec, err := svc.CreateService(ctx, admin, domain.Service{
		OrgID:           org.OrgID,
		ProjectID:       proj.ProjectID,
		RepoID:          rcRepo.RepoID,
		Name:            "quantum-edge-gateway",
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
		Domain:           "wave10.quantum.local",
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

	opInit, err := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{
		OrgID:     org.OrgID,
		EnvID:     prodEnv.EnvID,
		Branch:    "main",
		CommitSHA: commitV1,
	})
	if err != nil {
		t.Fatalf("TriggerDeployment v1: %v", err)
	}
	doneOp := waitOp(opInit.OperationID)
	activeReleaseID := doneOp.ReleaseID
	if activeReleaseID == "" {
		t.Fatal("expected non-empty ReleaseID from deployment operation")
	}

	sendEdge := func(path string, hdrs map[string]string) (*http.Response, string) {
		t.Helper()
		req, _ := http.NewRequest(http.MethodGet, "http://"+ha.HTTPAddr+path, nil)
		req.Host = "wave10.quantum.local"
		for k, v := range hdrs {
			req.Header.Set(k, v)
		}
		client := &http.Client{
			CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse },
		}
		resp, rErr := client.Do(req)
		if rErr != nil {
			t.Fatalf("GET %s: %v", path, rErr)
		}
		raw, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		return resp, string(raw)
	}

	// =========================================================================
	// PILLAR 1: W3C Distributed Trace Spans & Critical-Path Waterfall Inspector
	// =========================================================================
	runCLI("trace-policy",
		"--org-id", org.OrgID,
		"--env-id", prodEnv.EnvID,
		"--enabled=true",
		"--sample-pct", "100",
		"--slow-ms", "60",
		"--always-errors=true",
	)

	const callerTraceID = "4bf92f3577b34da6a3ce929d0e0e4736"
	const callerSpanID = "00f067aa0ba902b7"
	echoResp, echoBody := sendEdge("/echo-trace", map[string]string{
		"traceparent": "00-" + callerTraceID + "-" + callerSpanID + "-01",
	})
	if echoResp.StatusCode != http.StatusOK || echoResp.Header.Get("X-RawGo-Trace-Id") != callerTraceID {
		t.Fatalf("expected W3C trace ID %s echoed in X-RawGo-Trace-Id, got status=%d hdr=%s", callerTraceID, echoResp.StatusCode, echoResp.Header.Get("X-RawGo-Trace-Id"))
	}
	if !strings.Contains(echoResp.Header.Get("Server-Timing"), "edge;dur=") {
		t.Fatalf("expected Server-Timing edge;dur= header, got %q", echoResp.Header.Get("Server-Timing"))
	}
	var echoJSON struct {
		Traceparent string `json:"traceparent"`
	}
	if err := json.Unmarshal([]byte(echoBody), &echoJSON); err != nil || !strings.HasPrefix(echoJSON.Traceparent, "00-"+callerTraceID+"-") || strings.Contains(echoJSON.Traceparent, callerSpanID) {
		t.Fatalf("expected upstream child traceparent preserving trace_id %s with fresh child span, got %q (err=%v)", callerTraceID, echoJSON.Traceparent, err)
	}

	// Trigger slow_tail and error_5xx traces so both head-sampled and tail-sampled waterfalls are populated
	slowResp, _ := sendEdge("/slow-tail", nil)
	if slowResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 from /slow-tail, got %d", slowResp.StatusCode)
	}
	errResp, _ := sendEdge("/fail-503", nil)
	if errResp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 from /fail-503, got %d", errResp.StatusCode)
	}

	traceListOut := runCLI("trace-list", "--org-id", org.OrgID)
	if !strings.Contains(traceListOut, callerTraceID) ||
		!strings.Contains(traceListOut, "edge.waf_and_resilience") ||
		!strings.Contains(traceListOut, "upstream.origin") ||
		!strings.Contains(traceListOut, "error_5xx") {
		t.Fatalf("expected trace-list to contain propagated trace ID, critical-path stages, and error_5xx tail capture:\n%s", traceListOut)
	}

	// =========================================================================
	// PILLAR 2: Fuel-Metered WebAssembly (.wasm) Edge Header & Routing Plugins
	// =========================================================================
	// 1. Deterministic instruction-fuel trap (`infinite_loop` capped at 350 fuel)
	runCLI("wasm-plugin",
		"--org-id", org.OrgID,
		"--env-id", prodEnv.EnvID,
		"--enabled=true",
		"--name", "edge-fuel-trap-test",
		"--preset", "infinite_loop",
		"--max-fuel", "350",
		"--fail-open=false",
	)
	trapResp, _ := sendEdge("/", nil)
	if trapResp.StatusCode != http.StatusServiceUnavailable || trapResp.Header.Get("X-RawGo-Wasm-Verdict") != "trap_503" {
		t.Fatalf("expected deterministic 503 trap_503 on infinite_loop fuel exhaustion, got status=%d verdict=%q", trapResp.StatusCode, trapResp.Header.Get("X-RawGo-Wasm-Verdict"))
	}

	// 2. Deploy zero-trust gate + response header stamp (`require_gate_header`)
	runCLI("wasm-plugin",
		"--org-id", org.OrgID,
		"--env-id", prodEnv.EnvID,
		"--enabled=true",
		"--name", "edge-zero-trust-gate",
		"--preset", "require_gate_header",
		"--max-fuel", "50000",
		"--gate-header", "X-Canary-Pass",
		"--gate-value", "allow-2026",
		"--resp-header", "X-RawGo-Wasm-Edge=verified-v10",
	)
	denyWasmResp, _ := sendEdge("/", nil)
	if denyWasmResp.StatusCode != http.StatusForbidden || denyWasmResp.Header.Get("X-RawGo-Wasm-Verdict") != "deny" {
		t.Fatalf("expected Wasm gate 403 deny without header, got status=%d verdict=%q", denyWasmResp.StatusCode, denyWasmResp.Header.Get("X-RawGo-Wasm-Verdict"))
	}
	allowWasmResp, _ := sendEdge("/", map[string]string{"X-Canary-Pass": "allow-2026"})
	if allowWasmResp.StatusCode != http.StatusOK ||
		allowWasmResp.Header.Get("X-RawGo-Wasm-Verdict") != "allow" ||
		allowWasmResp.Header.Get("X-RawGo-Wasm-Edge") != "verified-v10" {
		t.Fatalf("expected Wasm gate 200 allow + X-RawGo-Wasm-Edge stamp, got status=%d hdrs=%v", allowWasmResp.StatusCode, allowWasmResp.Header)
	}

	// =========================================================================
	// PILLAR 3: Continuous Desired-State Drift Reconciliation & Self-Healing
	// =========================================================================
	runCLI("waf-policy",
		"--org-id", org.OrgID,
		"--env-id", prodEnv.EnvID,
		"--enabled=true",
		"--mode", "enforce",
		"--threshold", "40",
	)

	inSyncOut := runCLI("drift-scan", "--org-id", org.OrgID)
	if !strings.Contains(inSyncOut, `"status": "in_sync"`) && !strings.Contains(inSyncOut, `"status":"in_sync"`) {
		t.Fatalf("expected initial drift-scan to report in_sync:\n%s", inSyncOut)
	}

	// Inject out-of-band host drift on HostAgent by clearing both Wasm plugin and OWASP WAF policy on host!
	ha.WasmRegistry.ClearHostPlugin("wave10.quantum.local")
	ha.WAFRegistry.ClearPolicy("wave10.quantum.local")

	bypassResp, _ := sendEdge("/", nil)
	if bypassResp.StatusCode != http.StatusOK {
		t.Fatalf("expected drifted host without Wasm plugin to pass un-gated request before heal, got %d", bypassResp.StatusCode)
	}

	driftedOut := runCLI("drift-scan", "--org-id", org.OrgID)
	if (!strings.Contains(driftedOut, `"status": "drifted"`) && !strings.Contains(driftedOut, `"status":"drifted"`)) ||
		!strings.Contains(driftedOut, "wasm_plugin") ||
		!strings.Contains(driftedOut, "waf_policy") {
		t.Fatalf("expected drift-scan to detect drifted wasm_plugin and waf_policy:\n%s", driftedOut)
	}

	healedOut := runCLI("drift-heal", "--org-id", org.OrgID)
	if (!strings.Contains(healedOut, `"status": "healed"`) && !strings.Contains(healedOut, `"status":"healed"`)) ||
		(!strings.Contains(healedOut, `"healed_count": 2`) && !strings.Contains(healedOut, `"healed_count":2`)) {
		t.Fatalf("expected drift-heal to converge 2 drifted resources:\n%s", healedOut)
	}

	// Confirm Wasm gate is enforced again on HostAgent and follow-up drift-scan reports in_sync!
	reEnforcedResp, _ := sendEdge("/", nil)
	if reEnforcedResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected self-healed Wasm plugin to enforce 403 gate again, got %d", reEnforcedResp.StatusCode)
	}
	postHealScan := runCLI("drift-scan", "--org-id", org.OrgID)
	if !strings.Contains(postHealScan, `"status": "in_sync"`) && !strings.Contains(postHealScan, `"status":"in_sync"`) {
		t.Fatalf("expected post-heal drift-scan to report in_sync:\n%s", postHealScan)
	}

	// =========================================================================
	// PILLAR 4: Hybrid Post-Quantum (Ed25519 + NIST FIPS 204 ML-DSA-65) Attestation
	// =========================================================================
	pqcOut1 := runCLI("pqc-attest",
		"--org-id", org.OrgID,
		"--release-id", activeReleaseID,
	)
	if !strings.Contains(pqcOut1, `"level": "ML-DSA-65"`) && !strings.Contains(pqcOut1, `"level":"ML-DSA-65"`) {
		t.Fatalf("expected ML-DSA-65 hybrid attestation:\n%s", pqcOut1)
	}
	pqcOutRot := runCLI("pqc-attest",
		"--org-id", org.OrgID,
		"--release-id", activeReleaseID,
		"--rotate-key=true",
	)
	if !strings.Contains(pqcOutRot, `"host_verified_pqc": true`) && !strings.Contains(pqcOutRot, `"host_verified_pqc":true`) {
		t.Fatalf("expected host_verified_pqc=true after hybrid key rotation:\n%s", pqcOutRot)
	}

	receiptPath := filepath.Join(ha.HostDir, "pqc", prodEnv.EnvID, activeReleaseID+".pqc.json")
	if _, statErr := os.Stat(receiptPath); statErr != nil {
		t.Fatalf("expected verified hybrid PQC receipt at %s: %v", receiptPath, statErr)
	}

	pqcListOut := runCLI("pqc-list", "--org-id", org.OrgID)
	if !strings.Contains(pqcListOut, activeReleaseID) || !strings.Contains(pqcListOut, "ML-DSA-65") {
		t.Fatalf("expected pqc-list output to include %s and ML-DSA-65:\n%s", activeReleaseID, pqcListOut)
	}

	// Verify signed incident webhooks fired for reconcile.drift_healed and pqc.release_attested!
	alertMu.Lock()
	var gotDriftHeal, gotPQCAttest bool
	for _, ev := range alertEvents {
		switch ev {
		case "reconcile.drift_healed":
			gotDriftHeal = true
		case "pqc.release_attested":
			gotPQCAttest = true
		}
	}
	sigOK := alertSigOK
	alertMu.Unlock()
	if !sigOK || !gotDriftHeal || !gotPQCAttest {
		t.Fatalf("expected HMAC-verified reconcile.drift_healed and pqc.release_attested webhooks; sig=%v events=%v", sigOK, alertEvents)
	}

	// =========================================================================
	// DISASTER RECOVERY (.rfdr) ROUND-TRIP FOR ALL 4 MIGRATION V14 TABLES
	// =========================================================================
	snapBytes, _, err := svc.ExportControlPlaneSnapshot(ctx, admin, "Wave10#QuantumDisasterRecovery!")
	if err != nil {
		t.Fatalf("ExportControlPlaneSnapshot: %v", err)
	}
	drRep, err := control.RestoreControlPlaneSnapshot(ctx, filepath.Join(baseDir, "wave10-dr-restored"), snapBytes, "Wave10#QuantumDisasterRecovery!")
	if err != nil {
		t.Fatalf("RestoreControlPlaneSnapshot: %v", err)
	}
	for _, tbl := range []string{
		domain.TableTracePolicies,
		domain.TableWasmPlugins,
		domain.TableDriftReconciliations,
		domain.TablePQCAttestations,
	} {
		if drRep.TableRowCounts[tbl] < 1 {
			t.Fatalf("expected >=1 row restored in Wave 10 Migration v14 table %s, got %v", tbl, drRep.TableRowCounts)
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
		document.getElementById('login-email').value = 'wave10-admin@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.getElementById('rf-signin-form').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	// 1. /observability: W3C Trace Waterfalls + Accessible Tabs + hidden="until-found" beforematch + Custom Command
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

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("w3c-trace-waterfall-section", "start")
	saveShot("after-wave10-observability-traces-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /observability traces")

	tabBehavior := cdp.evalString(t, `(() => {
		const tabsRoot = document.querySelector('#w3c-trace-waterfall-section [data-rf-tabs]');
		if (!tabsRoot) return 'missing-tabs';
		const [tabAll, tabTail] = [...tabsRoot.querySelectorAll('[role="tab"]')];
		const [panelAll, panelTail] = [...tabsRoot.querySelectorAll('[role="tabpanel"]')];
		const initialHiddenHeight = panelTail.getBoundingClientRect().height;
		const initialUntilFound = panelTail.getAttribute('hidden');

		// Click second tab -> activates Slow & 5xx Tail
		tabTail.click();
		const afterClickSelected = tabTail.getAttribute('aria-selected');
		const afterClickAllHidden = panelAll.getAttribute('hidden');

		// Return to All Sampled, then simulate Find-in-Page beforematch inside hidden tail panel
		tabAll.click();
		const innerMatchTarget = panelTail.querySelector('.rf-tabpanel-inner') || panelTail;
		innerMatchTarget.dispatchEvent(new Event('beforematch', { bubbles: true }));
		const afterBeforematchSelected = tabTail.getAttribute('aria-selected');
		const afterBeforematchFocusStart = tabTail.hasAttribute('focusgroupstart');

		// Exercise custom-button-actions (--toggle-waterfalls)
		const toggleBtn = document.querySelector('button[command="--toggle-waterfalls"]');
		toggleBtn?.click();
		const collapsedExpanded = toggleBtn?.getAttribute('aria-expanded');
		toggleBtn?.click();
		const reExpanded = toggleBtn?.getAttribute('aria-expanded');

		return JSON.stringify({
			initialHiddenHeight,
			initialUntilFound,
			afterClickSelected,
			afterClickAllHidden,
			afterBeforematchSelected,
			afterBeforematchFocusStart,
			collapsedExpanded,
			reExpanded,
		});
	})()`)
	if !strings.Contains(tabBehavior, `"initialHiddenHeight":0`) ||
		!strings.Contains(tabBehavior, `"initialUntilFound":"until-found"`) ||
		!strings.Contains(tabBehavior, `"afterClickSelected":"true"`) ||
		!strings.Contains(tabBehavior, `"afterBeforematchSelected":"true"`) ||
		!strings.Contains(tabBehavior, `"afterBeforematchFocusStart":true`) ||
		!strings.Contains(tabBehavior, `"collapsedExpanded":"false"`) ||
		!strings.Contains(tabBehavior, `"reExpanded":"true"`) {
		t.Fatalf("unexpected accessible tabs / beforematch / custom command state: %s", tabBehavior)
	}

	// 2. /networking: Fuel-Metered Wasm Edge Plugin + Declarative Custom Command Presets
	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	cdp.evalString(t, `document.getElementById('wasm-edge-section')?.scrollIntoView({ behavior: 'instant', block: 'end' }) || ''`)
	wasmCmdState := cdp.evalString(t, `(() => {
		const gateBtn = document.querySelector('button[command="--wasm-preset-gate-header"]');
		const stampBtn = document.querySelector('button[command="--wasm-preset-header-stamp"]');
		gateBtn?.click();
		return JSON.stringify({
			gatePressed: gateBtn?.getAttribute('aria-pressed'),
			stampPressed: stampBtn?.getAttribute('aria-pressed'),
			presetValue: document.getElementById('wasm-preset')?.value,
			gateHeader: document.getElementById('wasm-gate-h')?.value,
		});
	})()`)
	if !strings.Contains(wasmCmdState, `"gatePressed":"true"`) ||
		!strings.Contains(wasmCmdState, `"stampPressed":"false"`) ||
		!strings.Contains(wasmCmdState, `"presetValue":"require_gate_header"`) ||
		!strings.Contains(wasmCmdState, `"gateHeader":"X-Canary-Pass"`) {
		t.Fatalf("unexpected custom-button-actions Wasm preset behavior: %s", wasmCmdState)
	}
	saveShot("after-wave10-networking-wasm-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /networking wasm")

	// 3. /servers: Desired-State Drift Reconciliation & Self-Healing Convergence Ledger
	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	cdp.evalString(t, `document.getElementById('drift-reconcile-section')?.scrollIntoView({ behavior: 'instant', block: 'end' }) || ''`)
	saveShot("after-wave10-servers-drift-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /servers drift")

	// 4. /deployments: Hybrid Post-Quantum (Ed25519 + NIST FIPS 204 ML-DSA-65) Attestation Ledger
	cdp.navigateAndWait(t, baseURL+"/deployments?org_id="+org.OrgID)
	scrollSection("pqc-attestation-section", "end")
	if pqcVisible := cdp.evalString(t, `String(Boolean(document.getElementById('pqc-ledger-heading')) && document.getElementById('pqc-attestation-section')?.innerText.includes('Host PQC Verified'))`); pqcVisible != "true" {
		t.Fatalf("expected #pqc-ledger-heading and Host PQC Verified badge on /deployments, got %s", pqcVisible)
	}
	saveShot("after-wave10-deployments-pqc-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /deployments pqc")

	// Mobile 390x844 captures & overflow verification across all 4 Wave 10 surfaces
	cdp.setViewport(t, 390, 844, true)
	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("w3c-trace-waterfall-section", "start")
	saveShot("after-wave10-observability-traces-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /observability traces")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("wasm-edge-section", "start")
	saveShot("after-wave10-networking-wasm-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /networking wasm")

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("drift-reconcile-section", "start")
	saveShot("after-wave10-servers-drift-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /servers drift")

	cdp.navigateAndWait(t, baseURL+"/deployments?org_id="+org.OrgID)
	scrollSection("pqc-ledger-heading", "start")
	saveShot("after-wave10-deployments-pqc-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /deployments pqc")
}
