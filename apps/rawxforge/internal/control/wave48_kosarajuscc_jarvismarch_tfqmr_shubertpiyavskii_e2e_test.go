package control_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net"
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

func TestWave48KosarajuSCCJarvisMarchTFQMRAndShubertPiyavskii(t *testing.T) {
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
		"wave48-admin@firstprinciplelab.test",
		"Kosaraju-Sharir, Jarvis March, Freund TFQMR & Shubert-Piyavskii Architect",
		"FirstPrinciple#2026!",
		"First Principle 415-Primitive Lab",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}

	srvRec, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "kosaraju-jarvis-node-01", "iad1", ha.RPCAddr, cred.RawToken, ha.ServerCertPEM)
	if err != nil {
		t.Fatalf("EnrollBYOSServer: %v", err)
	}

	_, port, _ := net.SplitHostPort(svc.Addr())
	baseURL := "http://127.0.0.1:" + port

	_, adminTokRaw, err := svc.MintAPIToken(ctx, admin, org.OrgID, "wave48-admin-cli", domain.RoleOwner, 30)
	if err != nil {
		t.Fatalf("MintAPIToken admin: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-wave48-cli")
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

	// Materialize and deploy a live RawNode MVC service onto HostAgent
	repoDir := filepath.Join(baseDir, "wave48-rawnode-repo")
	repReport := profiles.DiscoverHostEnvironment(ctx, svc.RawGoRoot)
	if _, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", repoDir, repReport); err != nil {
		t.Fatalf("MaterializeRepresentativeRepo: %v", err)
	}
	rcRepo, err := svc.ConnectRepository(ctx, admin, org.OrgID, "local", "fpl/wave48-kosaraju-jarvis-api", "fpl/wave48-kosaraju-jarvis-api", repoDir, "main", "", "", false)
	if err != nil {
		t.Fatalf("ConnectRepository: %v", err)
	}
	proj, err := svc.CreateProject(ctx, admin, org.OrgID, "Wave 48 Kosaraju-Sharir, Jarvis March, TFQMR & Shubert-Piyavskii", "Two-Pass Transpose SCC, Gift-Wrapping Hull, Freund TFQMR & Sawtooth Minorants")
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	svcRec, err := svc.CreateService(ctx, admin, domain.Service{
		OrgID:           org.OrgID,
		ProjectID:       proj.ProjectID,
		RepoID:          rcRepo.RepoID,
		Name:            "kosaraju-jarvis-edge-service",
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
		Name:             "Kosaraju Jarvis Production",
		Kind:             "production",
		Domain:           "wave48.kosaraju.local",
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

	// =========================================================================
	// PILLAR 1: Kosaraju-Sharir Two-Pass Transpose-DFS SCC (/servers + HostAgent)
	// =========================================================================
	ksBrkOut := runCLI("kosarajuscc-deadlock-drill", "--org-id", org.OrgID, "--name", "deadlock-4unit-cycle-ksj-v52")
	var ksBrk domain.KosarajuSCCProofRecord
	if err := json.Unmarshal([]byte(ksBrkOut), &ksBrk); err != nil {
		t.Fatalf("unmarshal kosarajuscc-deadlock-drill: %v\n%s", err, ksBrkOut)
	}
	if ksBrk.Verdict != "VIOLATED_DEADLOCK_SCC_CYCLE_BREACH" || ksBrk.GateKosarajuSafe || !ksBrk.HostAgentVerified {
		t.Fatalf("expected VIOLATED_DEADLOCK_SCC_CYCLE_BREACH on HostAgent, got %+v", ksBrk)
	}

	ksWrnOut := runCLI("kosarajuscc-twin-drill", "--org-id", org.OrgID, "--name", "twin-reload-7stage-ksj-v52")
	var ksWrn domain.KosarajuSCCProofRecord
	if err := json.Unmarshal([]byte(ksWrnOut), &ksWrn); err != nil {
		t.Fatalf("unmarshal kosarajuscc-twin-drill: %v\n%s", err, ksWrnOut)
	}
	if ksWrn.Verdict != "WARN_COUPLED_SCC_OR_DEEP_BOOT_CHAIN" || !ksWrn.GateKosarajuSafe || !ksWrn.HostAgentVerified {
		t.Fatalf("expected WARN_COUPLED_SCC_OR_DEEP_BOOT_CHAIN on HostAgent, got %+v", ksWrn)
	}

	ksOKOut := runCLI("kosarajuscc-certify", "--org-id", org.OrgID, "--name", "prod-8unit-bootdag-ksj-v52")
	var ksOK domain.KosarajuSCCProofRecord
	if err := json.Unmarshal([]byte(ksOKOut), &ksOK); err != nil {
		t.Fatalf("unmarshal kosarajuscc-certify: %v\n%s", err, ksOKOut)
	}
	if ksOK.Verdict != "CERTIFIED_KOSARAJU_ACYCLIC_CONDENSATION_DAG" || !ksOK.GateKosarajuSafe || !ksOK.HostAgentVerified || !ksOK.MutualReachabilityVerified {
		t.Fatalf("expected CERTIFIED_KOSARAJU_ACYCLIC_CONDENSATION_DAG on HostAgent, got %+v", ksOK)
	}
	ksListOut := runCLI("kosarajuscc-list", "--org-id", org.OrgID)
	if !strings.Contains(ksListOut, ksOK.ProofID) || !strings.Contains(ksListOut, ksBrk.ProofID) {
		t.Fatalf("expected kosarajuscc-list to include proofs:\n%s", ksListOut)
	}

	// =========================================================================
	// PILLAR 2: Jarvis March O(nh) Gift-Wrapping Hull (/networking + HostAgent)
	// =========================================================================
	jmBrkOut := runCLI("jarvismarch-spike-drill", "--org-id", org.OrgID, "--name", "flap-spike-52ms-jvm-v52")
	var jmBrk domain.JarvisMarchProofRecord
	if err := json.Unmarshal([]byte(jmBrkOut), &jmBrk); err != nil {
		t.Fatalf("unmarshal jarvismarch-spike-drill: %v\n%s", err, jmBrkOut)
	}
	if jmBrk.Verdict != "VIOLATED_GIFTWRAP_OUTLIER_SLA_BREACH" || jmBrk.GateJarvisSafe || !jmBrk.HostAgentVerified {
		t.Fatalf("expected VIOLATED_GIFTWRAP_OUTLIER_SLA_BREACH on HostAgent, got %+v", jmBrk)
	}

	jmWrnOut := runCLI("jarvismarch-flare-drill", "--org-id", org.OrgID, "--name", "east-flare-37ms-jvm-v52")
	var jmWrn domain.JarvisMarchProofRecord
	if err := json.Unmarshal([]byte(jmWrnOut), &jmWrn); err != nil {
		t.Fatalf("unmarshal jarvismarch-flare-drill: %v\n%s", err, jmWrnOut)
	}
	if jmWrn.Verdict != "WARN_HULL_FLARE_NEAR_SLA_BOUNDARY" || !jmWrn.GateJarvisSafe || !jmWrn.HostAgentVerified {
		t.Fatalf("expected WARN_HULL_FLARE_NEAR_SLA_BOUNDARY on HostAgent, got %+v", jmWrn)
	}

	jmOKOut := runCLI("jarvismarch-certify", "--org-id", org.OrgID, "--name", "prod-16sample-h5-jvm-v52")
	var jmOK domain.JarvisMarchProofRecord
	if err := json.Unmarshal([]byte(jmOKOut), &jmOK); err != nil {
		t.Fatalf("unmarshal jarvismarch-certify: %v\n%s", err, jmOKOut)
	}
	if jmOK.Verdict != "CERTIFIED_JARVIS_GIFTWRAP_ENVELOPE_SAFE" || !jmOK.GateJarvisSafe || !jmOK.HostAgentVerified || !jmOK.SupportHyperplaneVerified {
		t.Fatalf("expected CERTIFIED_JARVIS_GIFTWRAP_ENVELOPE_SAFE on HostAgent, got %+v", jmOK)
	}
	jmListOut := runCLI("jarvismarch-list", "--org-id", org.OrgID)
	if !strings.Contains(jmListOut, jmOK.ProofID) || !strings.Contains(jmListOut, jmBrk.ProofID) {
		t.Fatalf("expected jarvismarch-list to include proofs:\n%s", jmListOut)
	}

	// =========================================================================
	// PILLAR 3: Freund TFQMR Transpose-Free Bi-Lanczos Solver (/observability)
	// =========================================================================
	tqBrkOut := runCLI("tfqmr-singular-drill", "--org-id", org.OrgID, "--name", "singular-drift-tfq-v52")
	var tqBrk domain.TFQMRScanRecord
	if err := json.Unmarshal([]byte(tqBrkOut), &tqBrk); err != nil {
		t.Fatalf("unmarshal tfqmr-singular-drill: %v\n%s", err, tqBrkOut)
	}
	if tqBrk.Verdict != "VIOLATED_SINGULAR_DRIFT_OR_TFQMR_BREAKDOWN" || tqBrk.GateTFQMRSafe {
		t.Fatalf("expected VIOLATED_SINGULAR_DRIFT_OR_TFQMR_BREAKDOWN, got %+v", tqBrk)
	}

	tqWrnOut := runCLI("tfqmr-peclet-drill", "--org-id", org.OrgID, "--name", "peclet-skew72-tfq-v52")
	var tqWrn domain.TFQMRScanRecord
	if err := json.Unmarshal([]byte(tqWrnOut), &tqWrn); err != nil {
		t.Fatalf("unmarshal tfqmr-peclet-drill: %v\n%s", err, tqWrnOut)
	}
	if tqWrn.Verdict != "WARN_HIGH_PECLET_NON_NORMAL_DRIFT" || !tqWrn.GateTFQMRSafe {
		t.Fatalf("expected WARN_HIGH_PECLET_NON_NORMAL_DRIFT, got %+v", tqWrn)
	}

	tqOKOut := runCLI("tfqmr-scan", "--org-id", org.OrgID, "--name", "prod-6cell-0at-tfq-v52")
	var tqOK domain.TFQMRScanRecord
	if err := json.Unmarshal([]byte(tqOKOut), &tqOK); err != nil {
		t.Fatalf("unmarshal tfqmr-scan: %v\n%s", err, tqOKOut)
	}
	if tqOK.Verdict != "CERTIFIED_TFQMR_QUASI_MINIMAL_CONVERGED" || !tqOK.GateTFQMRSafe || !tqOK.FreundBoundHoldsVerified || tqOK.TransposeCallsCount != 0 {
		t.Fatalf("expected CERTIFIED_TFQMR_QUASI_MINIMAL_CONVERGED, got %+v", tqOK)
	}
	tqListOut := runCLI("tfqmr-list", "--org-id", org.OrgID)
	if !strings.Contains(tqListOut, tqOK.ScanID) || !strings.Contains(tqListOut, tqBrk.ScanID) {
		t.Fatalf("expected tfqmr-list to include scans:\n%s", tqListOut)
	}

	// =========================================================================
	// PILLAR 4: Shubert-Piyavskii Global Lipschitz Sawtooth Optimizer (/billing)
	// =========================================================================
	spBrkOut := runCLI("shubertpiyavskii-surge-drill", "--org-id", org.OrgID, "--name", "surge-670-breach-shp-v52")
	var spBrk domain.ShubertPiyavskiiPlanRecord
	if err := json.Unmarshal([]byte(spBrkOut), &spBrk); err != nil {
		t.Fatalf("unmarshal shubertpiyavskii-surge-drill: %v\n%s", err, spBrkOut)
	}
	if spBrk.Verdict != "VIOLATED_SHUBERT_BUDGET_OR_LIPSCHITZ_BREACH" || spBrk.GateShubertSafe {
		t.Fatalf("expected VIOLATED_SHUBERT_BUDGET_OR_LIPSCHITZ_BREACH, got %+v", spBrk)
	}

	spWrnOut := runCLI("shubertpiyavskii-oscillation-drill", "--org-id", org.OrgID, "--name", "oscil-512-ceiling-shp-v52")
	var spWrn domain.ShubertPiyavskiiPlanRecord
	if err := json.Unmarshal([]byte(spWrnOut), &spWrn); err != nil {
		t.Fatalf("unmarshal shubertpiyavskii-oscillation-drill: %v\n%s", err, spWrnOut)
	}
	if spWrn.Verdict != "WARN_HIGH_LIPSCHITZ_TEETH_OR_CAP_TIGHT" || !spWrn.GateShubertSafe {
		t.Fatalf("expected WARN_HIGH_LIPSCHITZ_TEETH_OR_CAP_TIGHT, got %+v", spWrn)
	}

	spOKOut := runCLI("shubertpiyavskii-solve", "--org-id", org.OrgID, "--name", "prod-4wave-sawtooth-shp-v52")
	var spOK domain.ShubertPiyavskiiPlanRecord
	if err := json.Unmarshal([]byte(spOKOut), &spOK); err != nil {
		t.Fatalf("unmarshal shubertpiyavskii-solve: %v\n%s", err, spOKOut)
	}
	if spOK.Verdict != "CERTIFIED_SHUBERT_PIYAVSKII_GLOBAL_OPTIMAL" || !spOK.GateShubertSafe || !spOK.NonConvexTrapEscapedOK {
		t.Fatalf("expected CERTIFIED_SHUBERT_PIYAVSKII_GLOBAL_OPTIMAL, got %+v", spOK)
	}
	spListOut := runCLI("shubertpiyavskii-list", "--org-id", org.OrgID)
	if !strings.Contains(spListOut, spOK.PlanID) || !strings.Contains(spListOut, spBrk.PlanID) {
		t.Fatalf("expected shubertpiyavskii-list to include plans:\n%s", spListOut)
	}

	// =========================================================================
	// DISASTER RECOVERY (.rfdr) ROUND-TRIP FOR ALL 4 MIGRATION V52 TABLES
	// =========================================================================
	snapBytes, _, err := svc.ExportControlPlaneSnapshot(ctx, admin, "Wave48#KosarajuJarvisTFQMRShubert!")
	if err != nil {
		t.Fatalf("ExportControlPlaneSnapshot: %v", err)
	}
	drRep, err := control.RestoreControlPlaneSnapshot(ctx, filepath.Join(baseDir, "wave48-dr-restored"), snapBytes, "Wave48#KosarajuJarvisTFQMRShubert!")
	if err != nil {
		t.Fatalf("RestoreControlPlaneSnapshot: %v", err)
	}
	for _, tbl := range []string{
		domain.TableKosarajuSCCProofs,
		domain.TableJarvisMarchProofs,
		domain.TableTFQMRScans,
		domain.TableShubertPiyavskiiPlans,
	} {
		if drRep.TableRowCounts[tbl] < 1 {
			t.Fatalf("expected >=1 row restored in Wave 48 Migration v52 table %s, got %v", tbl, drRep.TableRowCounts)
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

	scrollSection := func(id string) {
		t.Helper()
		cdp.evalString(t, `(() => {
			window.scrollTo({ top: document.documentElement.scrollHeight, behavior: 'instant' });
			void document.body.offsetHeight;
			const el = document.getElementById('`+id+`');
			if (!el) return '';
			const nav = document.querySelector('.rf-navbar, header');
			const navH = (nav ? nav.getBoundingClientRect().height : 72) + 20;
			const top = el.getBoundingClientRect().top + window.scrollY - navH;
			window.scrollTo({ top: Math.max(0, top), behavior: 'instant' });
			return '';
		})()`)
		time.Sleep(120 * time.Millisecond)
		cdp.evalString(t, `(() => {
			const el = document.getElementById('`+id+`');
			if (!el) return '';
			const nav = document.querySelector('.rf-navbar, header');
			const navH = (nav ? nav.getBoundingClientRect().height : 72) + 20;
			const top = el.getBoundingClientRect().top + window.scrollY - navH;
			window.scrollTo({ top: Math.max(0, top), behavior: 'instant' });
			return '';
		})()`)
	}

	cdp.setViewport(t, 1440, 900, false)
	cdp.navigateAndWait(t, baseURL+"/login")
	cdp.drainLoadEvents()
	cdp.evalString(t, `(() => {
		document.getElementById('login-email').value = 'wave48-admin@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.getElementById('rf-signin-form').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	// 1. /servers: KosarajuSCC + respect-os-text-scale + fluid-scaling + precise-text-alignment
	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("kosarajuscc-condenser-section")
	ksUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('kosarajuscc-condenser-section');
		const metaScaleOK = Boolean(document.querySelector('head meta[name="text-scale"][content="scale"]'));
		const card = sec?.querySelector('.rf-w48-scalable-card');
		const heading = sec?.querySelector('.rf-w48-fluid-heading');
		const fluidOK = Boolean(card && getComputedStyle(card).containerType === 'inline-size' && heading && parseFloat(getComputedStyle(heading).fontSize) >= 14);
		const trimEl = sec?.querySelector('.rf-w48-trim-cap');
		const bodyP = sec?.querySelector('p.rf-w48-scalable-copy');
		const trimOK = Boolean(trimEl && (!CSS.supports('text-box-trim', 'trim-both') || getComputedStyle(trimEl).textBoxTrim === 'trim-both') && bodyP && (!CSS.supports('text-box-trim', 'trim-both') || getComputedStyle(bodyP).textBoxTrim === 'none'));
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_KOSARAJU_ACYCLIC_CONDENSATION_DAG'),
			hasWarn: sec?.innerText.includes('WARN_COUPLED_SCC_OR_DEEP_BOOT_CHAIN'),
			hasBreach: sec?.innerText.includes('VIOLATED_DEADLOCK_SCC_CYCLE_BREACH'),
			hasHostRPC: sec?.innerText.includes('HOST AGENT RPC'),
			metaScaleOK,
			fluidOK,
			trimOK,
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
		`"hasHostRPC":true`,
		`"metaScaleOK":true`,
		`"fluidOK":true`,
		`"trimOK":true`,
	} {
		if !strings.Contains(ksUI, want) {
			t.Fatalf("missing %s in KosarajuSCC UI check on /servers: %s", want, ksUI)
		}
	}
	saveShot("after-wave48-servers-kosarajuscc-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /servers kosarajuscc")

	// 2. /networking: JarvisMarch + browser-ui-theming (range slider excluded from :user-valid border) + anchor tablist
	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("jarvismarch-giftwrap-section")
	jmUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('jarvismarch-giftwrap-section');
		const form = sec?.querySelector('form.rf-w48-themed-form');
		const slider = document.getElementById('jvm-lat-slider');
		if (slider) {
			slider.value = '55';
			slider.dispatchEvent(new Event('input', { bubbles: true }));
		}
		const themedOK = Boolean(form && getComputedStyle(form).colorScheme === 'light' && document.querySelector('output[data-slider-for="jvm-lat-slider"]')?.textContent === '55ms');
		const tab0 = document.getElementById('jvm-tab-hull-0');
		const tab1 = document.getElementById('jvm-tab-sup-0');
		tab1?.click();
		const switchedOK = tab1?.getAttribute('aria-selected') === 'true';
		tab0?.click();
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_JARVIS_GIFTWRAP_ENVELOPE_SAFE'),
			hasWarn: sec?.innerText.includes('WARN_HULL_FLARE_NEAR_SLA_BOUNDARY'),
			hasBreach: sec?.innerText.includes('VIOLATED_GIFTWRAP_OUTLIER_SLA_BREACH'),
			hasHostRPC: sec?.innerText.includes('HOST AGENT RPC'),
			themedOK,
			switchedOK,
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
		`"hasHostRPC":true`,
		`"themedOK":true`,
		`"switchedOK":true`,
	} {
		if !strings.Contains(jmUI, want) {
			t.Fatalf("missing %s in JarvisMarch UI check on /networking: %s", want, jmUI)
		}
	}
	saveShot("after-wave48-networking-jarvismarch-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /networking jarvismarch")

	// 3. /observability: TFQMR + toolbar + toggletip + scrollbar-width: auto + sortable-table
	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("tfqmr-bilanczos-section")
	tqUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('tfqmr-bilanczos-section');
		const scroller = sec?.querySelector('.rf-w48-scroll-region');
		const scrollWidthAutoOK = Boolean(scroller && getComputedStyle(scroller).scrollbarWidth === 'auto');
		const bar = sec?.querySelector('[role="toolbar"][focusgroup="toolbar wrap"]');
		const warnBtn = bar?.querySelector('button[data-preset-value="strong_peclet_skew_drift_high_steps_warn"]');
		warnBtn?.click();
		const presetSynced = document.getElementById('tfq-preset')?.value === 'strong_peclet_skew_drift_high_steps_warn' && warnBtn?.getAttribute('aria-pressed') === 'true';
		const resetBtn = bar?.querySelector('button[data-reset-form="tfq-form"]');
		resetBtn?.click();
		const tbl = document.getElementById('tfq-table-0');
		const skewBtn = tbl?.querySelector('thead th[data-sort-label="Row Skew Norm"] button[command="--sort"]');
		skewBtn?.click();
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_TFQMR_QUASI_MINIMAL_CONVERGED'),
			hasWarn: sec?.innerText.includes('WARN_HIGH_PECLET_NON_NORMAL_DRIFT'),
			hasBreach: sec?.innerText.includes('VIOLATED_SINGULAR_DRIFT_OR_TFQMR_BREAKDOWN'),
			scrollWidthAutoOK,
			presetSynced,
			rowsCount: tbl ? tbl.querySelectorAll('tbody tr').length : 0,
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
		`"scrollWidthAutoOK":true`,
		`"presetSynced":true`,
		`"rowsCount":6`,
	} {
		if !strings.Contains(tqUI, want) {
			t.Fatalf("missing %s in TFQMR UI check on /observability: %s", want, tqUI)
		}
	}
	saveShot("after-wave48-observability-tfqmr-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /observability tfqmr")

	// 4. /billing: ShubertPiyavskii + progress-ring + progress bars + closed details
	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("shubertpiyavskii-sawtooth-section")
	spUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('shubertpiyavskii-sawtooth-section');
		const rings = sec ? [...sec.querySelectorAll('progress.rf-w33-ring')] : [];
		const ringsOK = rings.length === 3 && rings.every((r) => r.textContent === '' && r.hasAttribute('aria-valuetext'));
		const bars = sec ? [...sec.querySelectorAll('progress.rf-w31-progress')] : [];
		const barsOK = bars.length === 12 && bars.every((p) => p.labels?.length === 1 && p.textContent === '');
		const det = sec?.querySelector('details.rf-w32-details');
		const closedByDefault = det ? !det.open : false;
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_SHUBERT_PIYAVSKII_GLOBAL_OPTIMAL'),
			hasWarn: sec?.innerText.includes('WARN_HIGH_LIPSCHITZ_TEETH_OR_CAP_TIGHT'),
			hasBreach: sec?.innerText.includes('VIOLATED_SHUBERT_BUDGET_OR_LIPSCHITZ_BREACH'),
			ringsOK,
			barsOK,
			closedByDefault,
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
		`"ringsOK":true`,
		`"barsOK":true`,
		`"closedByDefault":true`,
	} {
		if !strings.Contains(spUI, want) {
			t.Fatalf("missing %s in ShubertPiyavskii UI check on /billing: %s", want, spUI)
		}
	}
	saveShot("after-wave48-billing-shubertpiyavskii-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /billing shubertpiyavskii")

	// Mobile 390x844 captures + @container stacked proof header & table checks + zero horizontal overflow
	cdp.setViewport(t, 390, 844, true)

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("kosarajuscc-condenser-section")
	stackedHeadMobile := cdp.evalString(t, `(() => {
		const head = document.querySelector('#kosarajuscc-condenser-section .rf-w47-proof-head');
		return String(Boolean(head && getComputedStyle(head).flexDirection === 'column'));
	})()`)
	if stackedHeadMobile != "true" {
		t.Fatalf("expected .rf-w47-proof-head to stack in column below @container (min-width: 440px) on 390x844")
	}
	saveShot("after-wave48-servers-kosarajuscc-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /servers kosarajuscc")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("jarvismarch-giftwrap-section")
	saveShot("after-wave48-networking-jarvismarch-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /networking jarvismarch")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("tfqmr-bilanczos-section")
	stackedMobile := cdp.evalString(t, `(() => {
		const tbl = document.querySelector('#tfqmr-bilanczos-section table.rf-w48-table-tfq');
		const thead = tbl?.querySelector('thead');
		return String(Boolean(thead && getComputedStyle(thead).display === 'none'));
	})()`)
	if stackedMobile != "true" {
		t.Fatalf("expected TFQMR table to enter @container stacked card layout on 390x844")
	}
	saveShot("after-wave48-observability-tfqmr-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /observability tfqmr")

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("shubertpiyavskii-sawtooth-section")
	saveShot("after-wave48-billing-shubertpiyavskii-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /billing shubertpiyavskii")

	cdp.assertZeroBrowserErrors(t)
}
