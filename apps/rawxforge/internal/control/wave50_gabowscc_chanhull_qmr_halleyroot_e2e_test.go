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

func TestWave50GabowSCCChanHullQMRAndHalleyRoot(t *testing.T) {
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
		"wave50-admin@firstprinciplelab.test",
		"Gabow Two-Stack, Timothy Chan, Freund-Nachtigal QMR & Halley Architect",
		"FirstPrinciple#2026!",
		"First Principle 423-Primitive Lab",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}

	srvRec, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "gabow-chan-node-01", "iad1", ha.RPCAddr, cred.RawToken, ha.ServerCertPEM)
	if err != nil {
		t.Fatalf("EnrollBYOSServer: %v", err)
	}

	_, port, _ := net.SplitHostPort(svc.Addr())
	baseURL := "http://127.0.0.1:" + port

	_, adminTokRaw, err := svc.MintAPIToken(ctx, admin, org.OrgID, "wave50-admin-cli", domain.RoleOwner, 30)
	if err != nil {
		t.Fatalf("MintAPIToken admin: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-wave50-cli")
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
	repoDir := filepath.Join(baseDir, "wave50-rawnode-repo")
	repReport := profiles.DiscoverHostEnvironment(ctx, svc.RawGoRoot)
	if _, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", repoDir, repReport); err != nil {
		t.Fatalf("MaterializeRepresentativeRepo: %v", err)
	}
	rcRepo, err := svc.ConnectRepository(ctx, admin, org.OrgID, "local", "fpl/wave50-gabow-chan-api", "fpl/wave50-gabow-chan-api", repoDir, "main", "", "", false)
	if err != nil {
		t.Fatalf("ConnectRepository: %v", err)
	}
	proj, err := svc.CreateProject(ctx, admin, org.OrgID, "Wave 50 Gabow Two-Stack, Chan O(n log h), QMR & Halley", "420+ Milestone: Path-Stack SCC, Shattered Subhull, Dual Bi-Lanczos & Cubic Root")
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	svcRec, err := svc.CreateService(ctx, admin, domain.Service{
		OrgID:           org.OrgID,
		ProjectID:       proj.ProjectID,
		RepoID:          rcRepo.RepoID,
		Name:            "gabow-chan-edge-service",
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
		Name:             "Gabow Chan Production",
		Kind:             "production",
		Domain:           "wave50.gabow.local",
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
	// PILLAR 1: Gabow Path-Based Two-Stack SCC (/servers + HostAgent)
	// =========================================================================
	gwBrkOut := runCLI("gabowscc-livelock-drill", "--org-id", org.OrgID, "--name", "livelock-4daemon-gbw-v54")
	var gwBrk domain.GabowSCCProofRecord
	if err := json.Unmarshal([]byte(gwBrkOut), &gwBrk); err != nil {
		t.Fatalf("unmarshal gabowscc-livelock-drill: %v\n%s", err, gwBrkOut)
	}
	if gwBrk.Verdict != "VIOLATED_GABOW_LIVELOCK_SCC_BREACH" || gwBrk.GateGabowSCCSafe || !gwBrk.HostAgentVerified {
		t.Fatalf("expected VIOLATED_GABOW_LIVELOCK_SCC_BREACH on HostAgent, got %+v", gwBrk)
	}

	gwWrnOut := runCLI("gabowscc-spine-drill", "--org-id", org.OrgID, "--name", "cofence-7stage-gbw-v54")
	var gwWrn domain.GabowSCCProofRecord
	if err := json.Unmarshal([]byte(gwWrnOut), &gwWrn); err != nil {
		t.Fatalf("unmarshal gabowscc-spine-drill: %v\n%s", err, gwWrnOut)
	}
	if gwWrn.Verdict != "WARN_BOUNDARY_STACK_CYCLE_OR_DEEP_STAGE" || !gwWrn.GateGabowSCCSafe || !gwWrn.HostAgentVerified {
		t.Fatalf("expected WARN_BOUNDARY_STACK_CYCLE_OR_DEEP_STAGE on HostAgent, got %+v", gwWrn)
	}

	gwOKOut := runCLI("gabowscc-certify", "--org-id", org.OrgID, "--name", "prod-8unit-twostack-gbw-v54")
	var gwOK domain.GabowSCCProofRecord
	if err := json.Unmarshal([]byte(gwOKOut), &gwOK); err != nil {
		t.Fatalf("unmarshal gabowscc-certify: %v\n%s", err, gwOKOut)
	}
	if gwOK.Verdict != "CERTIFIED_GABOW_PATH_STACK_CONDENSATION_SAFE" || !gwOK.GateGabowSCCSafe || !gwOK.HostAgentVerified || !gwOK.MutualReachabilityVerified {
		t.Fatalf("expected CERTIFIED_GABOW_PATH_STACK_CONDENSATION_SAFE on HostAgent, got %+v", gwOK)
	}
	gwListOut := runCLI("gabowscc-list", "--org-id", org.OrgID)
	if !strings.Contains(gwListOut, gwOK.ProofID) || !strings.Contains(gwListOut, gwBrk.ProofID) {
		t.Fatalf("expected gabowscc-list to include proofs:\n%s", gwListOut)
	}

	// =========================================================================
	// PILLAR 2: Timothy Chan O(n log h) Shattered Hull (/networking + HostAgent)
	// =========================================================================
	chBrkOut := runCLI("chanhull-burst-drill", "--org-id", org.OrgID, "--name", "burst-53ms-chn-v54")
	var chBrk domain.ChanHullProofRecord
	if err := json.Unmarshal([]byte(chBrkOut), &chBrk); err != nil {
		t.Fatalf("unmarshal chanhull-burst-drill: %v\n%s", err, chBrkOut)
	}
	if chBrk.Verdict != "VIOLATED_CHAN_ENVELOPE_SLA_BREACH" || chBrk.GateChanHullSafe || !chBrk.HostAgentVerified {
		t.Fatalf("expected VIOLATED_CHAN_ENVELOPE_SLA_BREACH on HostAgent, got %+v", chBrk)
	}

	chWrnOut := runCLI("chanhull-flare-drill", "--org-id", org.OrgID, "--name", "flare-38ms-chn-v54")
	var chWrn domain.ChanHullProofRecord
	if err := json.Unmarshal([]byte(chWrnOut), &chWrn); err != nil {
		t.Fatalf("unmarshal chanhull-flare-drill: %v\n%s", err, chWrnOut)
	}
	if chWrn.Verdict != "WARN_CHAN_SUBHULL_FLARE_NEAR_SLA_CAP" || !chWrn.GateChanHullSafe || !chWrn.HostAgentVerified {
		t.Fatalf("expected WARN_CHAN_SUBHULL_FLARE_NEAR_SLA_CAP on HostAgent, got %+v", chWrn)
	}

	chOKOut := runCLI("chanhull-certify", "--org-id", org.OrgID, "--name", "prod-20sample-m16-chn-v54")
	var chOK domain.ChanHullProofRecord
	if err := json.Unmarshal([]byte(chOKOut), &chOK); err != nil {
		t.Fatalf("unmarshal chanhull-certify: %v\n%s", err, chOKOut)
	}
	if chOK.Verdict != "CERTIFIED_CHAN_SHATTERED_HULL_OPTIMAL" || !chOK.GateChanHullSafe || !chOK.HostAgentVerified || chOK.SquaringTrialsRun != 2 {
		t.Fatalf("expected CERTIFIED_CHAN_SHATTERED_HULL_OPTIMAL with 2 squaring trials on HostAgent, got %+v", chOK)
	}
	chListOut := runCLI("chanhull-list", "--org-id", org.OrgID)
	if !strings.Contains(chListOut, chOK.ProofID) || !strings.Contains(chListOut, chBrk.ProofID) {
		t.Fatalf("expected chanhull-list to include proofs:\n%s", chListOut)
	}

	// =========================================================================
	// PILLAR 3: Freund-Nachtigal Two-Sided Bi-Lanczos QMR (/observability)
	// =========================================================================
	qmBrkOut := runCLI("qmr-breakdown-drill", "--org-id", org.OrgID, "--name", "singular-breakdown-qmr-v54")
	var qmBrk domain.QMRScanRecord
	if err := json.Unmarshal([]byte(qmBrkOut), &qmBrk); err != nil {
		t.Fatalf("unmarshal qmr-breakdown-drill: %v\n%s", err, qmBrkOut)
	}
	if qmBrk.Verdict != "VIOLATED_QMR_SERIOUS_BREAKDOWN_OR_STAGNATION" || qmBrk.GateQMRSafe {
		t.Fatalf("expected VIOLATED_QMR_SERIOUS_BREAKDOWN_OR_STAGNATION, got %+v", qmBrk)
	}

	qmWrnOut := runCLI("qmr-skew-drill", "--org-id", org.OrgID, "--name", "skew73-bilanczos-qmr-v54")
	var qmWrn domain.QMRScanRecord
	if err := json.Unmarshal([]byte(qmWrnOut), &qmWrn); err != nil {
		t.Fatalf("unmarshal qmr-skew-drill: %v\n%s", err, qmWrnOut)
	}
	if qmWrn.Verdict != "WARN_NEAR_BREAKDOWN_DELTA_OR_HIGH_SKEW" || !qmWrn.GateQMRSafe {
		t.Fatalf("expected WARN_NEAR_BREAKDOWN_DELTA_OR_HIGH_SKEW, got %+v", qmWrn)
	}

	qmOKOut := runCLI("qmr-scan", "--org-id", org.OrgID, "--name", "prod-6node-biortho-qmr-v54")
	var qmOK domain.QMRScanRecord
	if err := json.Unmarshal([]byte(qmOKOut), &qmOK); err != nil {
		t.Fatalf("unmarshal qmr-scan: %v\n%s", err, qmOKOut)
	}
	if qmOK.Verdict != "CERTIFIED_QMR_BILANCZOS_QUASIMINIMAL_CONVERGED" || !qmOK.GateQMRSafe || !qmOK.BiOrthogonalityVerified {
		t.Fatalf("expected CERTIFIED_QMR_BILANCZOS_QUASIMINIMAL_CONVERGED, got %+v", qmOK)
	}
	qmListOut := runCLI("qmr-list", "--org-id", org.OrgID)
	if !strings.Contains(qmListOut, qmOK.ScanID) || !strings.Contains(qmListOut, qmBrk.ScanID) {
		t.Fatalf("expected qmr-list to include scans:\n%s", qmListOut)
	}

	// =========================================================================
	// PILLAR 4: Halley's Cubic-Order (p = 3) Tariff Optimizer (/billing)
	// =========================================================================
	hlBrkOut := runCLI("halleyroot-surge-drill", "--org-id", org.OrgID, "--name", "surge-696-breach-hly-v54")
	var hlBrk domain.HalleyRootPlanRecord
	if err := json.Unmarshal([]byte(hlBrkOut), &hlBrk); err != nil {
		t.Fatalf("unmarshal halleyroot-surge-drill: %v\n%s", err, hlBrkOut)
	}
	if hlBrk.Verdict != "VIOLATED_HALLEY_BUDGET_OR_CURVATURE_BREACH" || hlBrk.GateHalleySafe {
		t.Fatalf("expected VIOLATED_HALLEY_BUDGET_OR_CURVATURE_BREACH, got %+v", hlBrk)
	}

	hlWrnOut := runCLI("halleyroot-jerk-drill", "--org-id", org.OrgID, "--name", "jerk-528-ceiling-hly-v54")
	var hlWrn domain.HalleyRootPlanRecord
	if err := json.Unmarshal([]byte(hlWrnOut), &hlWrn); err != nil {
		t.Fatalf("unmarshal halleyroot-jerk-drill: %v\n%s", err, hlWrnOut)
	}
	if hlWrn.Verdict != "WARN_HIGH_THIRD_DERIV_JERK_NEAR_BUDGET_CAP" || !hlWrn.GateHalleySafe {
		t.Fatalf("expected WARN_HIGH_THIRD_DERIV_JERK_NEAR_BUDGET_CAP, got %+v", hlWrn)
	}

	hlOKOut := runCLI("halleyroot-solve", "--org-id", org.OrgID, "--name", "prod-4pool-cubic-hly-v54")
	var hlOK domain.HalleyRootPlanRecord
	if err := json.Unmarshal([]byte(hlOKOut), &hlOK); err != nil {
		t.Fatalf("unmarshal halleyroot-solve: %v\n%s", err, hlOKOut)
	}
	if hlOK.Verdict != "CERTIFIED_HALLEY_CUBIC_RATIONAL_OPTIMAL" || !hlOK.GateHalleySafe || !hlOK.CubicAdvantageVerified {
		t.Fatalf("expected CERTIFIED_HALLEY_CUBIC_RATIONAL_OPTIMAL, got %+v", hlOK)
	}
	hlListOut := runCLI("halleyroot-list", "--org-id", org.OrgID)
	if !strings.Contains(hlListOut, hlOK.PlanID) || !strings.Contains(hlListOut, hlBrk.PlanID) {
		t.Fatalf("expected halleyroot-list to include plans:\n%s", hlListOut)
	}

	// =========================================================================
	// DISASTER RECOVERY (.rfdr) ROUND-TRIP FOR ALL 4 MIGRATION V54 TABLES
	// =========================================================================
	snapBytes, _, err := svc.ExportControlPlaneSnapshot(ctx, admin, "Wave50#GabowChanQMRHalley423!")
	if err != nil {
		t.Fatalf("ExportControlPlaneSnapshot: %v", err)
	}
	drRep, err := control.RestoreControlPlaneSnapshot(ctx, filepath.Join(baseDir, "wave50-dr-restored"), snapBytes, "Wave50#GabowChanQMRHalley423!")
	if err != nil {
		t.Fatalf("RestoreControlPlaneSnapshot: %v", err)
	}
	for _, tbl := range []string{
		domain.TableGabowSCCProofs,
		domain.TableChanHullProofs,
		domain.TableQMRScans,
		domain.TableHalleyRootPlans,
	} {
		if drRep.TableRowCounts[tbl] < 1 {
			t.Fatalf("expected >=1 row restored in Wave 50 Migration v54 table %s, got %v", tbl, drRep.TableRowCounts)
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
		document.getElementById('login-email').value = 'wave50-admin@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.getElementById('rf-signin-form').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	// 1. /servers: GabowSCC + visually-stable-font-fallbacks + state-aware-sticky-headers + badge bounds
	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("gabowscc-twostack-section")
	gwUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('gabowscc-twostack-section');
		const kicker = sec?.querySelector('.rf-w50-cap-kicker');
		const mono = sec?.querySelector('.rf-w50-mono-stable');
		const fontFallbackOK = Boolean(
			kicker && (!CSS.supports('font-size-adjust', 'cap-height from-font') || getComputedStyle(kicker).fontSizeAdjust !== 'none') &&
			mono && (!CSS.supports('font-size-adjust', 'ch-width from-font') || getComputedStyle(mono).fontSizeAdjust !== 'none')
		);
		const stickyParent = sec?.querySelector('.rf-w50-sticky-parent');
		const stickyCont = sec?.querySelector('.rf-w50-sticky-container');
		const stickyOK = Boolean(
			stickyParent && getComputedStyle(stickyParent).overflowAnchor === 'none' &&
			getComputedStyle(document.body).overflowAnchor !== 'none' &&
			stickyCont && getComputedStyle(stickyCont).position === 'sticky'
		);
		const shells = sec ? [...sec.querySelectorAll('.rf-w49-assurance-shell')] : [];
		const badgesInsideOK = shells.length === 3 && shells.every((s) => {
			const b = s.querySelector(':scope > .rf-w47-proof-head > .rf-badge');
			return Boolean(b && b.getBoundingClientRect().right <= s.getBoundingClientRect().right + 0.5);
		});
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_GABOW_PATH_STACK_CONDENSATION_SAFE'),
			hasWarn: sec?.innerText.includes('WARN_BOUNDARY_STACK_CYCLE_OR_DEEP_STAGE'),
			hasBreach: sec?.innerText.includes('VIOLATED_GABOW_LIVELOCK_SCC_BREACH'),
			hasHostRPC: sec?.innerText.includes('HOST AGENT RPC'),
			fontFallbackOK,
			stickyOK,
			badgesInsideOK,
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
		`"hasHostRPC":true`,
		`"fontFallbackOK":true`,
		`"stickyOK":true`,
		`"badgesInsideOK":true`,
	} {
		if !strings.Contains(gwUI, want) {
			t.Fatalf("missing %s in GabowSCC UI check on /servers: %s", want, gwUI)
		}
	}
	saveShot("after-wave50-servers-gabowscc-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /servers gabowscc")

	// 2. /networking: ChanHull + slider + anchor tablist + HostAgent RPC
	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("chanhull-subhull-section")
	chUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('chanhull-subhull-section');
		const slider = document.getElementById('chn-lat-slider');
		if (slider) {
			slider.value = '58';
			slider.dispatchEvent(new Event('input', { bubbles: true }));
		}
		const sliderOK = document.querySelector('output[data-slider-for="chn-lat-slider"]')?.textContent === '58ms';
		const tab0 = document.getElementById('chn-tab-hull-0');
		const tab1 = document.getElementById('chn-tab-sq-0');
		tab1?.click();
		const switchedOK = tab1?.getAttribute('aria-selected') === 'true';
		tab0?.click();
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_CHAN_SHATTERED_HULL_OPTIMAL'),
			hasWarn: sec?.innerText.includes('WARN_CHAN_SUBHULL_FLARE_NEAR_SLA_CAP'),
			hasBreach: sec?.innerText.includes('VIOLATED_CHAN_ENVELOPE_SLA_BREACH'),
			hasHostRPC: sec?.innerText.includes('HOST AGENT RPC'),
			sliderOK,
			switchedOK,
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
		`"hasHostRPC":true`,
		`"sliderOK":true`,
		`"switchedOK":true`,
	} {
		if !strings.Contains(chUI, want) {
			t.Fatalf("missing %s in ChanHull UI check on /networking: %s", want, chUI)
		}
	}
	saveShot("after-wave50-networking-chanhull-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /networking chanhull")

	// 3. /observability: QMR + position-aware-tooltips + toolbar + sortable-table
	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("qmr-bilanczos-section")
	qmUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('qmr-bilanczos-section');
		const pop = document.getElementById('qmr-tip');
		const tipBody = pop?.querySelector('.rf-w50-anchored-tip-body');
		const tipBtn = sec?.querySelector('button[popovertarget="qmr-tip"]');
		tipBtn?.click();
		const popOpenedOK = Boolean(pop && pop.matches(':popover-open') && tipBody);
		if (pop && pop.matches(':popover-open')) pop.hidePopover();
		const bar = sec?.querySelector('[role="toolbar"][focusgroup="toolbar wrap"]');
		const warnBtn = bar?.querySelector('button[data-preset-value="near_serious_breakdown_skew_bilanczos_warn"]');
		warnBtn?.click();
		const presetSynced = document.getElementById('qmr-preset')?.value === 'near_serious_breakdown_skew_bilanczos_warn' && warnBtn?.getAttribute('aria-pressed') === 'true';
		const resetBtn = bar?.querySelector('button[data-reset-form="qmr-form"]');
		resetBtn?.click();
		const tbl = document.getElementById('qmr-table-0');
		const skewBtn = tbl?.querySelector('thead th[data-sort-label="Row Skew Norm"] button[command="--sort"]');
		skewBtn?.click();
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_QMR_BILANCZOS_QUASIMINIMAL_CONVERGED'),
			hasWarn: sec?.innerText.includes('WARN_NEAR_BREAKDOWN_DELTA_OR_HIGH_SKEW'),
			hasBreach: sec?.innerText.includes('VIOLATED_QMR_SERIOUS_BREAKDOWN_OR_STAGNATION'),
			popOpenedOK,
			presetSynced,
			rowsCount: tbl ? tbl.querySelectorAll('tbody tr').length : 0,
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
		`"popOpenedOK":true`,
		`"presetSynced":true`,
		`"rowsCount":6`,
	} {
		if !strings.Contains(qmUI, want) {
			t.Fatalf("missing %s in QMR UI check on /observability: %s", want, qmUI)
		}
	}
	time.Sleep(500 * time.Millisecond)
	saveShot("after-wave50-observability-qmr-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /observability qmr")

	// 4. /billing: HalleyRoot + progress-ring + progress bars + closed details
	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("halleyroot-cubic-section")
	hlUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('halleyroot-cubic-section');
		const rings = sec ? [...sec.querySelectorAll('progress.rf-w33-ring')] : [];
		const ringsOK = rings.length === 3 && rings.every((r) => r.textContent === '' && r.hasAttribute('aria-valuetext'));
		const bars = sec ? [...sec.querySelectorAll('progress.rf-w31-progress')] : [];
		const barsOK = bars.length === 12 && bars.every((p) => p.labels?.length === 1 && p.textContent === '');
		const det = sec?.querySelector('details.rf-w32-details');
		const closedByDefault = det ? !det.open : false;
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_HALLEY_CUBIC_RATIONAL_OPTIMAL'),
			hasWarn: sec?.innerText.includes('WARN_HIGH_THIRD_DERIV_JERK_NEAR_BUDGET_CAP'),
			hasBreach: sec?.innerText.includes('VIOLATED_HALLEY_BUDGET_OR_CURVATURE_BREACH'),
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
		if !strings.Contains(hlUI, want) {
			t.Fatalf("missing %s in HalleyRoot UI check on /billing: %s", want, hlUI)
		}
	}
	saveShot("after-wave50-billing-halleyroot-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /billing halleyroot")

	// Mobile 390x844 captures + @container stacked proof header & table checks + zero horizontal overflow
	cdp.setViewport(t, 390, 844, true)

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("gabowscc-twostack-section")
	stackedHeadMobile := cdp.evalString(t, `(() => {
		const head = document.querySelector('#gabowscc-twostack-section .rf-w47-proof-head');
		return String(Boolean(head && getComputedStyle(head).flexDirection === 'column'));
	})()`)
	if stackedHeadMobile != "true" {
		t.Fatalf("expected .rf-w47-proof-head to stack in column below @container (min-width: 440px) on 390x844")
	}
	saveShot("after-wave50-servers-gabowscc-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /servers gabowscc")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("chanhull-subhull-section")
	saveShot("after-wave50-networking-chanhull-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /networking chanhull")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("qmr-bilanczos-section")
	stackedMobile := cdp.evalString(t, `(() => {
		const tbl = document.querySelector('#qmr-bilanczos-section table.rf-w50-table-qmr');
		const thead = tbl?.querySelector('thead');
		return String(Boolean(thead && getComputedStyle(thead).display === 'none'));
	})()`)
	if stackedMobile != "true" {
		t.Fatalf("expected Freund-Nachtigal QMR table to enter @container stacked card layout on 390x844")
	}
	saveShot("after-wave50-observability-qmr-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /observability qmr")

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("halleyroot-cubic-section")
	saveShot("after-wave50-billing-halleyroot-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /billing halleyroot")

	cdp.assertZeroBrowserErrors(t)
}
