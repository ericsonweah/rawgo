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

func TestWave28PRISMMDPSTLRobustHawkesProcAndGaleShapley(t *testing.T) {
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
		"wave28-admin@firstprinciplelab.test",
		"PRISM, STL, Hawkes & Gale-Shapley Architect",
		"FirstPrinciple#2026!",
		"First Principle Probabilistic & Point-Process Lab",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}

	srvRec, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "prism-hawkes-node-01", "iad1", ha.RPCAddr, cred.RawToken, ha.ServerCertPEM)
	if err != nil {
		t.Fatalf("EnrollBYOSServer: %v", err)
	}

	_, port, _ := net.SplitHostPort(svc.Addr())
	baseURL := "http://127.0.0.1:" + port

	_, adminTokRaw, err := svc.MintAPIToken(ctx, admin, org.OrgID, "wave28-admin-cli", domain.RoleOwner, 30)
	if err != nil {
		t.Fatalf("MintAPIToken admin: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-wave28-cli")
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
	repoDir := filepath.Join(baseDir, "wave28-rawnode-repo")
	repReport := profiles.DiscoverHostEnvironment(ctx, svc.RawGoRoot)
	if _, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", repoDir, repReport); err != nil {
		t.Fatalf("MaterializeRepresentativeRepo: %v", err)
	}
	rcRepo, err := svc.ConnectRepository(ctx, admin, org.OrgID, "local", "fpl/wave28-pctl-hawkes-api", "fpl/wave28-pctl-hawkes-api", repoDir, "main", "", "", false)
	if err != nil {
		t.Fatalf("ConnectRepository: %v", err)
	}
	proj, err := svc.CreateProject(ctx, admin, org.OrgID, "Wave 28 PRISM, STL, Hawkes & Gale-Shapley", "PCTL MDPs, Quantitative STL, Hawkes Cascades & Stable Matching")
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	svcRec, err := svc.CreateService(ctx, admin, domain.Service{
		OrgID:           org.OrgID,
		ProjectID:       proj.ProjectID,
		RepoID:          rcRepo.RepoID,
		Name:            "prism-hawkes-edge-service",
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
		Name:             "PRISM Production",
		Kind:             "production",
		Domain:           "wave28.prismmdp.local",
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
	// PILLAR 1: PRISM-Style PCTL Markov Decision Process Verifier (/deployments + HostAgent)
	// =========================================================================
	mdpViolOut := runCLI("prismmdp-violate-drill", "--org-id", org.OrgID, "--name", "unhedged-timeout-cascade-v32")
	var mdpViol domain.PRISMMDPProofRecord
	if err := json.Unmarshal([]byte(mdpViolOut), &mdpViol); err != nil {
		t.Fatalf("unmarshal prismmdp-violate-drill: %v\n%s", err, mdpViolOut)
	}
	if mdpViol.Verdict != "VIOLATED_PCTL_WORST_CASE_REACHABILITY" || mdpViol.GateAllowed || !mdpViol.HostAgentVerified {
		t.Fatalf("expected VIOLATED_PCTL_WORST_CASE_REACHABILITY verified on HostAgent, got %+v", mdpViol)
	}

	mdpAdvOut := runCLI("prismmdp-adversary-drill", "--org-id", org.OrgID, "--name", "adversarial-gc-congestion-v32")
	var mdpAdv domain.PRISMMDPProofRecord
	if err := json.Unmarshal([]byte(mdpAdvOut), &mdpAdv); err != nil {
		t.Fatalf("unmarshal prismmdp-adversary-drill: %v\n%s", err, mdpAdvOut)
	}
	if mdpAdv.Verdict != "WARN_BOUNDARY_ADVERSARIAL_SCHEDULER" || !mdpAdv.GateAllowed || !mdpAdv.HostAgentVerified {
		t.Fatalf("expected WARN_BOUNDARY_ADVERSARIAL_SCHEDULER verified on HostAgent, got %+v", mdpAdv)
	}

	mdpOKOut := runCLI("prismmdp-verify", "--org-id", org.OrgID, "--name", "prod-hedged-multi-az-mdp-v32")
	var mdpOK domain.PRISMMDPProofRecord
	if err := json.Unmarshal([]byte(mdpOKOut), &mdpOK); err != nil {
		t.Fatalf("unmarshal prismmdp-verify: %v\n%s", err, mdpOKOut)
	}
	if mdpOK.Verdict != "CERTIFIED_PCTL_MDP_PROBABILITY_BOUND" || !mdpOK.GateAllowed || !mdpOK.HostAgentVerified {
		t.Fatalf("expected CERTIFIED_PCTL_MDP_PROBABILITY_BOUND on HostAgent, got %+v", mdpOK)
	}
	mdpListOut := runCLI("prismmdp-list", "--org-id", org.OrgID)
	if !strings.Contains(mdpListOut, mdpOK.ProofID) || !strings.Contains(mdpListOut, mdpViol.ProofID) {
		t.Fatalf("expected prismmdp-list to include proofs:\n%s", mdpListOut)
	}

	// =========================================================================
	// PILLAR 2: Quantitative Signal Temporal Logic (STL) Robustness (/observability)
	// =========================================================================
	stlViolOut := runCLI("stl-violate-drill", "--org-id", org.OrgID, "--label", "unrecovered-burst-until-v32")
	var stlViol domain.STLRobustScanRecord
	if err := json.Unmarshal([]byte(stlViolOut), &stlViol); err != nil {
		t.Fatalf("unmarshal stl-violate-drill: %v\n%s", err, stlViolOut)
	}
	if stlViol.Verdict != "VIOLATED_STL_NEGATIVE_SPACE_TIME_MARGIN" || stlViol.GateHealthy || stlViol.RootRobustnessRho >= 0 {
		t.Fatalf("expected VIOLATED_STL_NEGATIVE_SPACE_TIME_MARGIN, got %+v", stlViol)
	}

	stlGrazeOut := runCLI("stl-graze-drill", "--org-id", org.OrgID, "--label", "razor-thin-sla-graze-v32")
	var stlGraze domain.STLRobustScanRecord
	if err := json.Unmarshal([]byte(stlGrazeOut), &stlGraze); err != nil {
		t.Fatalf("unmarshal stl-graze-drill: %v\n%s", err, stlGrazeOut)
	}
	if stlGraze.Verdict != "WARN_RAZOR_THIN_ROBUSTNESS_HEADROOM" || !stlGraze.GateHealthy {
		t.Fatalf("expected WARN_RAZOR_THIN_ROBUSTNESS_HEADROOM, got %+v", stlGraze)
	}

	stlOKOut := runCLI("stl-verify", "--org-id", org.OrgID, "--label", "prod-wide-margin-sla-v32")
	var stlOK domain.STLRobustScanRecord
	if err := json.Unmarshal([]byte(stlOKOut), &stlOK); err != nil {
		t.Fatalf("unmarshal stl-verify: %v\n%s", err, stlOKOut)
	}
	if stlOK.Verdict != "CERTIFIED_STL_ROBUST_POSITIVE_MARGIN" || !stlOK.GateHealthy || !stlOK.SoundnessTheoremOK {
		t.Fatalf("expected CERTIFIED_STL_ROBUST_POSITIVE_MARGIN, got %+v", stlOK)
	}
	stlListOut := runCLI("stl-list", "--org-id", org.OrgID)
	if !strings.Contains(stlListOut, stlOK.ScanID) || !strings.Contains(stlListOut, stlViol.ScanID) {
		t.Fatalf("expected stl-list to include scans:\n%s", stlListOut)
	}

	// =========================================================================
	// PILLAR 3: Multivariate Hawkes Cascade Forecaster (/networking + HostAgent)
	// =========================================================================
	hkStormOut := runCLI("hawkes-storm-drill", "--org-id", org.OrgID, "--name", "unjittered-retry-storm-v32")
	var hkStorm domain.HawkesCascadeScanRecord
	if err := json.Unmarshal([]byte(hkStormOut), &hkStorm); err != nil {
		t.Fatalf("unmarshal hawkes-storm-drill: %v\n%s", err, hkStormOut)
	}
	if hkStorm.Verdict != "CRITICAL_SUPERCRITICAL_RETRY_EXPLOSION" || hkStorm.GateHealthy || !hkStorm.HostAgentVerified {
		t.Fatalf("expected CRITICAL_SUPERCRITICAL_RETRY_EXPLOSION verified on HostAgent, got %+v", hkStorm)
	}

	hkNearOut := runCLI("hawkes-near-drill", "--org-id", org.OrgID, "--name", "webhook-fanout-amplification-v32")
	var hkNear domain.HawkesCascadeScanRecord
	if err := json.Unmarshal([]byte(hkNearOut), &hkNear); err != nil {
		t.Fatalf("unmarshal hawkes-near-drill: %v\n%s", err, hkNearOut)
	}
	if hkNear.Verdict != "WARN_NEAR_CRITICAL_BRANCHING_AMPLIFICATION" || !hkNear.GateHealthy || !hkNear.HostAgentVerified {
		t.Fatalf("expected WARN_NEAR_CRITICAL_BRANCHING_AMPLIFICATION verified on HostAgent, got %+v", hkNear)
	}

	hkOKOut := runCLI("hawkes-analyze", "--org-id", org.OrgID, "--name", "prod-damped-backoff-mesh-v32")
	var hkOK domain.HawkesCascadeScanRecord
	if err := json.Unmarshal([]byte(hkOKOut), &hkOK); err != nil {
		t.Fatalf("unmarshal hawkes-analyze: %v\n%s", err, hkOKOut)
	}
	if hkOK.Verdict != "CERTIFIED_SUBCRITICAL_HAWKES_STATIONARY" || !hkOK.GateHealthy || !hkOK.HostAgentVerified {
		t.Fatalf("expected CERTIFIED_SUBCRITICAL_HAWKES_STATIONARY on HostAgent, got %+v", hkOK)
	}
	hkListOut := runCLI("hawkes-list", "--org-id", org.OrgID)
	if !strings.Contains(hkListOut, hkOK.ScanID) || !strings.Contains(hkListOut, hkStorm.ScanID) {
		t.Fatalf("expected hawkes-list to include scans:\n%s", hkListOut)
	}

	// =========================================================================
	// PILLAR 4: Deferred-Acceptance Capacitated Stable Matching (/servers)
	// =========================================================================
	gsBlkOut := runCLI("galeshapley-blocking-drill", "--org-id", org.OrgID, "--name", "greedy-fifo-blocking-v32")
	var gsBlk domain.GaleShapleyMatchRecord
	if err := json.Unmarshal([]byte(gsBlkOut), &gsBlk); err != nil {
		t.Fatalf("unmarshal galeshapley-blocking-drill: %v\n%s", err, gsBlkOut)
	}
	if gsBlk.Verdict != "BLOCKED_INSTABILITY_BLOCKING_PAIR_FOUND" || gsBlk.GateStable || gsBlk.BlockingPairsCount < 2 {
		t.Fatalf("expected BLOCKED_INSTABILITY_BLOCKING_PAIR_FOUND, got %+v", gsBlk)
	}

	gsShortOut := runCLI("galeshapley-shortfall-drill", "--org-id", org.OrgID, "--name", "maintenance-5slot-shortfall-v32")
	var gsShort domain.GaleShapleyMatchRecord
	if err := json.Unmarshal([]byte(gsShortOut), &gsShort); err != nil {
		t.Fatalf("unmarshal galeshapley-shortfall-drill: %v\n%s", err, gsShortOut)
	}
	if gsShort.Verdict != "WARN_UNASSIGNED_OVER_DEMAND_CAPACITY" || !gsShort.GateStable || gsShort.BlockingPairsCount != 0 {
		t.Fatalf("expected WARN_UNASSIGNED_OVER_DEMAND_CAPACITY, got %+v", gsShort)
	}

	gsOKOut := runCLI("galeshapley-match", "--org-id", org.OrgID, "--name", "prod-baremetal-da-market-v32")
	var gsOK domain.GaleShapleyMatchRecord
	if err := json.Unmarshal([]byte(gsOKOut), &gsOK); err != nil {
		t.Fatalf("unmarshal galeshapley-match: %v\n%s", err, gsOKOut)
	}
	if gsOK.Verdict != "CERTIFIED_CORE_STABLE_DEFERRED_ACCEPTANCE" || !gsOK.GateStable || !gsOK.StrategyProofVerified {
		t.Fatalf("expected CERTIFIED_CORE_STABLE_DEFERRED_ACCEPTANCE, got %+v", gsOK)
	}
	gsListOut := runCLI("galeshapley-list", "--org-id", org.OrgID)
	if !strings.Contains(gsListOut, gsOK.MatchID) || !strings.Contains(gsListOut, gsBlk.MatchID) {
		t.Fatalf("expected galeshapley-list to include matches:\n%s", gsListOut)
	}

	// =========================================================================
	// DISASTER RECOVERY (.rfdr) ROUND-TRIP FOR ALL 4 MIGRATION V32 TABLES
	// =========================================================================
	snapBytes, _, err := svc.ExportControlPlaneSnapshot(ctx, admin, "Wave28#PRISMSTLHawkesGS!")
	if err != nil {
		t.Fatalf("ExportControlPlaneSnapshot: %v", err)
	}
	drRep, err := control.RestoreControlPlaneSnapshot(ctx, filepath.Join(baseDir, "wave28-dr-restored"), snapBytes, "Wave28#PRISMSTLHawkesGS!")
	if err != nil {
		t.Fatalf("RestoreControlPlaneSnapshot: %v", err)
	}
	for _, tbl := range []string{
		domain.TablePRISMMDPProofs,
		domain.TableSTLRobustScans,
		domain.TableHawkesCascadeScans,
		domain.TableGaleShapleyMatches,
	} {
		if drRep.TableRowCounts[tbl] < 1 {
			t.Fatalf("expected >=1 row restored in Wave 28 Migration v32 table %s, got %v", tbl, drRep.TableRowCounts)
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
			const navH = (nav ? nav.getBoundingClientRect().height : 72) + 12;
			const top = el.getBoundingClientRect().top + window.scrollY - navH;
			window.scrollTo({ top: Math.max(0, top), behavior: 'instant' });
			return '';
		})()`)
		time.Sleep(120 * time.Millisecond)
		cdp.evalString(t, `(() => {
			const el = document.getElementById('`+id+`');
			if (!el) return '';
			const nav = document.querySelector('.rf-navbar, header');
			const navH = (nav ? nav.getBoundingClientRect().height : 72) + 12;
			const top = el.getBoundingClientRect().top + window.scrollY - navH;
			window.scrollTo({ top: Math.max(0, top), behavior: 'instant' });
			return '';
		})()`)
	}

	cdp.setViewport(t, 1440, 900, false)
	cdp.navigateAndWait(t, baseURL+"/login")
	cdp.drainLoadEvents()
	cdp.evalString(t, `(() => {
		document.getElementById('login-email').value = 'wave28-admin@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.getElementById('rf-signin-form').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	// 1. /deployments: PRISM PCTL MDP + conic progress-ring (<progress>, aria-valuetext, aria-hidden center)
	cdp.navigateAndWait(t, baseURL+"/deployments?org_id="+org.OrgID)
	scrollSection("prismmdp-pctl-section")
	mdpUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('prismmdp-pctl-section');
		const rings = sec ? [...sec.querySelectorAll('progress.rf-progress-ring')] : [];
		const ringsAccessible = rings.length === 3 && rings.every(r =>
			r.textContent.trim() === '' &&
			Boolean(r.getAttribute('aria-valuetext')) &&
			r.parentElement?.querySelector('.rf-progress-ring-content')?.getAttribute('aria-hidden') === 'true'
		);
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_PCTL_MDP_PROBABILITY_BOUND'),
			hasAdvWarn: sec?.innerText.includes('WARN_BOUNDARY_ADVERSARIAL_SCHEDULER'),
			hasViolated: sec?.innerText.includes('VIOLATED_PCTL_WORST_CASE_REACHABILITY'),
			hasHostRPC: sec?.innerText.includes('HOST AGENT RPC'),
			ringsAccessible,
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasAdvWarn":true`,
		`"hasViolated":true`,
		`"hasHostRPC":true`,
		`"ringsAccessible":true`,
	} {
		if !strings.Contains(mdpUI, want) {
			t.Fatalf("missing %s in PRISM MDP UI check on /deployments: %s", want, mdpUI)
		}
	}
	saveShot("after-wave28-deployments-prismmdp-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /deployments prismmdp")

	// 2. /observability: Quantitative STL Robustness + interest-triggered-tooltips (popover="hint", role="tooltip", toggle sync)
	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("stlrobust-margin-section")
	stlUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('stlrobust-margin-section');
		const trig = sec?.querySelector('button[interestfor="stl-tip-until"]');
		const tip = document.getElementById('stl-tip-until');
		const roleOK = tip?.getAttribute('role') === 'tooltip' && trig?.getAttribute('popovertargetaction') === 'show';
		trig?.click();
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_STL_ROBUST_POSITIVE_MARGIN'),
			hasGraze: sec?.innerText.includes('WARN_RAZOR_THIN_ROBUSTNESS_HEADROOM'),
			hasViolated: sec?.innerText.includes('VIOLATED_STL_NEGATIVE_SPACE_TIME_MARGIN'),
			roleOK,
		});
	})()`)
	time.Sleep(60 * time.Millisecond)
	tipExpanded := cdp.evalString(t, `(() => {
		const trig = document.querySelector('button[interestfor="stl-tip-until"]');
		const tip = document.getElementById('stl-tip-until');
		const exp = trig?.getAttribute('aria-expanded') === 'true';
		try { tip?.hidePopover?.(); } catch {}
		return String(exp);
	})()`)
	if tipExpanded != "true" {
		t.Fatalf("expected stl-tip-until toggletip aria-expanded=true on activation, got %s", tipExpanded)
	}
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasGraze":true`,
		`"hasViolated":true`,
		`"roleOK":true`,
	} {
		if !strings.Contains(stlUI, want) {
			t.Fatalf("missing %s in STL Robustness UI check on /observability: %s", want, stlUI)
		}
	}
	time.Sleep(120 * time.Millisecond)
	saveShot("after-wave28-observability-stlrobust-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /observability stlrobust")

	// 3. /networking: Multivariate Hawkes Cascade + popup menu (focusgroup="menu nomemory", command="toggle-popover")
	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("hawkesproc-cascade-section")
	hkUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('hawkesproc-cascade-section');
		const trig = document.getElementById('hawkes-menu-trig');
		const menu = document.getElementById('hawkes-preset-menu');
		const noPopoverTarget = !trig?.hasAttribute('popovertarget') && !trig?.hasAttribute('popovertargetaction') && !trig?.hasAttribute('aria-details');
		const nextSiblingOK = trig?.nextElementSibling === menu;
		trig?.click();
		const item = menu?.querySelector('button[data-hawkes-preset="near_critical_webhook_fanout_amplification"]');
		item?.click();
		const selectedPreset = document.getElementById('hk-preset')?.value || '';
		return JSON.stringify({
			hasSubcrit: sec?.innerText.includes('CERTIFIED_SUBCRITICAL_HAWKES_STATIONARY'),
			hasNearCrit: sec?.innerText.includes('WARN_NEAR_CRITICAL_BRANCHING_AMPLIFICATION'),
			hasStorm: sec?.innerText.includes('CRITICAL_SUPERCRITICAL_RETRY_EXPLOSION'),
			hasHostRPC: sec?.innerText.includes('HOST AGENT RPC'),
			noPopoverTarget,
			nextSiblingOK,
			menuApplied: selectedPreset === 'near_critical_webhook_fanout_amplification',
		});
	})()`)
	for _, want := range []string{
		`"hasSubcrit":true`,
		`"hasNearCrit":true`,
		`"hasStorm":true`,
		`"hasHostRPC":true`,
		`"noPopoverTarget":true`,
		`"nextSiblingOK":true`,
		`"menuApplied":true`,
	} {
		if !strings.Contains(hkUI, want) {
			t.Fatalf("missing %s in Hawkes UI check on /networking: %s", want, hkUI)
		}
	}
	time.Sleep(160 * time.Millisecond)
	saveShot("after-wave28-networking-hawkesproc-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /networking hawkesproc")

	// 4. /servers: Gale-Shapley Stable Matching + native <input type="checkbox" switch>
	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("galeshapley-matching-section")
	gsUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('galeshapley-matching-section');
		const sw = document.getElementById('gs-host-proposing');
		const hasLabel = Boolean(document.querySelector('label[for="gs-host-proposing"]'));
		const hasSwitchAttr = sw?.hasAttribute('switch') && (sw?.getAttribute('role') === 'switch' || ('switch' in HTMLInputElement.prototype));
		sw?.click();
		const toggledChecked = sw?.checked === true && (sw?.getAttribute('aria-checked') === 'true' || ('switch' in HTMLInputElement.prototype));
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_CORE_STABLE_DEFERRED_ACCEPTANCE'),
			hasShortfall: sec?.innerText.includes('WARN_UNASSIGNED_OVER_DEMAND_CAPACITY'),
			hasBlocking: sec?.innerText.includes('BLOCKED_INSTABILITY_BLOCKING_PAIR_FOUND'),
			hasLabel,
			hasSwitchAttr,
			toggledChecked,
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasShortfall":true`,
		`"hasBlocking":true`,
		`"hasLabel":true`,
		`"hasSwitchAttr":true`,
		`"toggledChecked":true`,
	} {
		if !strings.Contains(gsUI, want) {
			t.Fatalf("missing %s in Gale-Shapley UI check on /servers: %s", want, gsUI)
		}
	}
	time.Sleep(240 * time.Millisecond)
	saveShot("after-wave28-servers-galeshapley-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /servers galeshapley")

	// Mobile 390x844 captures + zero horizontal overflow
	cdp.setViewport(t, 390, 844, true)

	cdp.navigateAndWait(t, baseURL+"/deployments?org_id="+org.OrgID)
	scrollSection("prismmdp-pctl-section")
	saveShot("after-wave28-deployments-prismmdp-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /deployments prismmdp")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("stlrobust-margin-section")
	saveShot("after-wave28-observability-stlrobust-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /observability stlrobust")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("hawkesproc-cascade-section")
	saveShot("after-wave28-networking-hawkesproc-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /networking hawkesproc")

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("galeshapley-matching-section")
	saveShot("after-wave28-servers-galeshapley-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /servers galeshapley")

	cdp.assertZeroBrowserErrors(t)
}
