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

func TestWave56KMPTreapBoyerMooreAndRomberg(t *testing.T) {
	ctx := context.Background()
	svc, ha, cred, baseDir := newTestControlAndAgent(t)

	admin, org, err := svc.BootstrapFirstAdmin(
		ctx,
		"rfboot_test_setup_token_0123456789abcdef",
		"wave56-admin@firstprinciplelab.test",
		"KMP, Seidel-Aragon Treap, Boyer-Moore & Romberg Architect",
		"FirstPrinciple#2026!",
		"First Principle 447-Primitive Lab",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}

	srvRec, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "kmp-treap-node-01", "iad1", ha.RPCAddr, cred.RawToken, ha.ServerCertPEM)
	if err != nil {
		t.Fatalf("EnrollBYOSServer: %v", err)
	}

	_, port, _ := net.SplitHostPort(svc.Addr())
	baseURL := "http://127.0.0.1:" + port

	_, adminTokRaw, err := svc.MintAPIToken(ctx, admin, org.OrgID, "wave56-admin-cli", domain.RoleOwner, 30)
	if err != nil {
		t.Fatalf("MintAPIToken admin: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-wave56-cli")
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
	repoDir := filepath.Join(baseDir, "wave56-rawnode-repo")
	repReport := profiles.DiscoverHostEnvironment(ctx, svc.RawGoRoot)
	if _, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", repoDir, repReport); err != nil {
		t.Fatalf("MaterializeRepresentativeRepo: %v", err)
	}
	rcRepo, err := svc.ConnectRepository(ctx, admin, org.OrgID, "local", "fpl/wave56-kmp-treap-api", "fpl/wave56-kmp-treap-api", repoDir, "main", "", "", false)
	if err != nil {
		t.Fatalf("ConnectRepository: %v", err)
	}
	proj, err := svc.CreateProject(ctx, admin, org.OrgID, "Wave 56 KMP, Treap, BoyerMoore & Romberg", "447 Primitives: Prefix-Border KMP, Seidel-Aragon Treap, Boyer-Moore & Romberg Quadrature")
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	svcRec, err := svc.CreateService(ctx, admin, domain.Service{
		OrgID:           org.OrgID,
		ProjectID:       proj.ProjectID,
		RepoID:          rcRepo.RepoID,
		Name:            "kmp-treap-edge-service",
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
		Name:             "KMP Treap Prod",
		Kind:             "production",
		Domain:           "wave56.kmptreap.local",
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
	// PILLAR 1: Knuth-Morris-Pratt O(N+M) Border Certifier (/servers + HostAgent)
	// =========================================================================
	kmBrkOut := runCLI("kmp-desync-drill", "--org-id", org.OrgID, "--name", "desync-magic-kmp-v60")
	var kmBrk domain.KMPProofRecord
	if err := json.Unmarshal([]byte(kmBrkOut), &kmBrk); err != nil {
		t.Fatalf("unmarshal kmp-desync-drill: %v\n%s", err, kmBrkOut)
	}
	if kmBrk.Verdict != "VIOLATED_KMP_FRAME_DESYNC_OR_IOC_BREACH" || kmBrk.GateKMPSafe || !kmBrk.HostAgentVerified {
		t.Fatalf("expected VIOLATED_KMP_FRAME_DESYNC_OR_IOC_BREACH on HostAgent, got %+v", kmBrk)
	}

	kmWrnOut := runCLI("kmp-fallback-drill", "--org-id", org.OrgID, "--name", "overlap-flap-kmp-v60")
	var kmWrn domain.KMPProofRecord
	if err := json.Unmarshal([]byte(kmWrnOut), &kmWrn); err != nil {
		t.Fatalf("unmarshal kmp-fallback-drill: %v\n%s", err, kmWrnOut)
	}
	if kmWrn.Verdict != "WARN_KMP_BORDER_FALLBACK_NEAR_CAP" || !kmWrn.GateKMPSafe || !kmWrn.HostAgentVerified {
		t.Fatalf("expected WARN_KMP_BORDER_FALLBACK_NEAR_CAP on HostAgent, got %+v", kmWrn)
	}

	kmOKOut := runCLI("kmp-certify", "--org-id", org.OrgID, "--name", "prod-sync-kmp-v60")
	var kmOK domain.KMPProofRecord
	if err := json.Unmarshal([]byte(kmOKOut), &kmOK); err != nil {
		t.Fatalf("unmarshal kmp-certify: %v\n%s", err, kmOKOut)
	}
	if kmOK.Verdict != "CERTIFIED_KMP_BORDER_LINEAR_CLEAN" || !kmOK.GateKMPSafe || !kmOK.HostAgentVerified || !kmOK.LinearTwoNBoundVerified {
		t.Fatalf("expected CERTIFIED_KMP_BORDER_LINEAR_CLEAN on HostAgent, got %+v", kmOK)
	}
	kmListOut := runCLI("kmp-list", "--org-id", org.OrgID)
	if !strings.Contains(kmListOut, kmOK.ProofID) || !strings.Contains(kmListOut, kmBrk.ProofID) {
		t.Fatalf("expected kmp-list to include proofs:\n%s", kmListOut)
	}

	// =========================================================================
	// PILLAR 2: Seidel-Aragon Randomized Treap (/networking + HostAgent)
	// =========================================================================
	tpBrkOut := runCLI("treap-spine-drill", "--org-id", org.OrgID, "--name", "monotone-spine-trp-v60")
	var tpBrk domain.TreapProofRecord
	if err := json.Unmarshal([]byte(tpBrkOut), &tpBrk); err != nil {
		t.Fatalf("unmarshal treap-spine-drill: %v\n%s", err, tpBrkOut)
	}
	if tpBrk.Verdict != "VIOLATED_TREAP_DEPTH_BUDGET_BREACH" || tpBrk.GateTreapSafe || !tpBrk.HostAgentVerified || !tpBrk.OrderCanonicalVerified {
		t.Fatalf("expected VIOLATED_TREAP_DEPTH_BUDGET_BREACH on HostAgent, got %+v", tpBrk)
	}

	tpWrnOut := runCLI("treap-skew-drill", "--org-id", org.OrgID, "--name", "skew-h14-trp-v60")
	var tpWrn domain.TreapProofRecord
	if err := json.Unmarshal([]byte(tpWrnOut), &tpWrn); err != nil {
		t.Fatalf("unmarshal treap-skew-drill: %v\n%s", err, tpWrnOut)
	}
	if tpWrn.Verdict != "WARN_TREAP_PRIORITY_DEPTH_NEAR_CAP" || !tpWrn.GateTreapSafe || !tpWrn.HostAgentVerified {
		t.Fatalf("expected WARN_TREAP_PRIORITY_DEPTH_NEAR_CAP on HostAgent, got %+v", tpWrn)
	}

	tpOKOut := runCLI("treap-certify", "--org-id", org.OrgID, "--name", "prod-splitmix31-trp-v60")
	var tpOK domain.TreapProofRecord
	if err := json.Unmarshal([]byte(tpOKOut), &tpOK); err != nil {
		t.Fatalf("unmarshal treap-certify: %v\n%s", err, tpOKOut)
	}
	if tpOK.Verdict != "CERTIFIED_SEIDEL_ARAGON_TREAP_CANONICAL" || !tpOK.GateTreapSafe || !tpOK.HostAgentVerified || !tpOK.OrderCanonicalVerified {
		t.Fatalf("expected CERTIFIED_SEIDEL_ARAGON_TREAP_CANONICAL on HostAgent, got %+v", tpOK)
	}
	tpListOut := runCLI("treap-list", "--org-id", org.OrgID)
	if !strings.Contains(tpListOut, tpOK.ProofID) || !strings.Contains(tpListOut, tpBrk.ProofID) {
		t.Fatalf("expected treap-list to include proofs:\n%s", tpListOut)
	}

	// =========================================================================
	// PILLAR 3: Boyer-Moore Sublinear Anomaly Scanner (/observability)
	// =========================================================================
	bmBrkOut := runCLI("boyermoore-breach-drill", "--org-id", org.OrgID, "--name", "oom-panic-bmr-v60")
	var bmBrk domain.BoyerMooreScanRecord
	if err := json.Unmarshal([]byte(bmBrkOut), &bmBrk); err != nil {
		t.Fatalf("unmarshal boyermoore-breach-drill: %v\n%s", err, bmBrkOut)
	}
	if bmBrk.Verdict != "VIOLATED_BOYER_MOORE_ANOMALY_SIGNATURE_BREACH" || bmBrk.GateBoyerMooreSafe {
		t.Fatalf("expected VIOLATED_BOYER_MOORE_ANOMALY_SIGNATURE_BREACH, got %+v", bmBrk)
	}

	bmWrnOut := runCLI("boyermoore-periodic-drill", "--org-id", org.OrgID, "--name", "retrans-gc-bmr-v60")
	var bmWrn domain.BoyerMooreScanRecord
	if err := json.Unmarshal([]byte(bmWrnOut), &bmWrn); err != nil {
		t.Fatalf("unmarshal boyermoore-periodic-drill: %v\n%s", err, bmWrnOut)
	}
	if bmWrn.Verdict != "WARN_BOYER_MOORE_PERIODIC_NEAR_CAP" || !bmWrn.GateBoyerMooreSafe {
		t.Fatalf("expected WARN_BOYER_MOORE_PERIODIC_NEAR_CAP, got %+v", bmWrn)
	}

	bmOKOut := runCLI("boyermoore-scan", "--org-id", org.OrgID, "--name", "prod-sublinear-bmr-v60")
	var bmOK domain.BoyerMooreScanRecord
	if err := json.Unmarshal([]byte(bmOKOut), &bmOK); err != nil {
		t.Fatalf("unmarshal boyermoore-scan: %v\n%s", err, bmOKOut)
	}
	if bmOK.Verdict != "CERTIFIED_BOYER_MOORE_SUBLINEAR_CLEAN" || !bmOK.GateBoyerMooreSafe || !bmOK.SublinearSkipVerified {
		t.Fatalf("expected CERTIFIED_BOYER_MOORE_SUBLINEAR_CLEAN, got %+v", bmOK)
	}
	bmListOut := runCLI("boyermoore-list", "--org-id", org.OrgID)
	if !strings.Contains(bmListOut, bmOK.ScanID) || !strings.Contains(bmListOut, bmBrk.ScanID) {
		t.Fatalf("expected boyermoore-list to include scans:\n%s", bmListOut)
	}

	// =========================================================================
	// PILLAR 4: Romberg Neville-Richardson SLA Integrator (/billing)
	// =========================================================================
	rmBrkOut := runCLI("romberg-surge-drill", "--org-id", org.OrgID, "--name", "surge-737-rmb-v60")
	var rmBrk domain.RombergPlanRecord
	if err := json.Unmarshal([]byte(rmBrkOut), &rmBrk); err != nil {
		t.Fatalf("unmarshal romberg-surge-drill: %v\n%s", err, rmBrkOut)
	}
	if rmBrk.Verdict != "VIOLATED_ROMBERG_BUDGET_OR_TOLERANCE_BREACH" || rmBrk.GateRombergSafe {
		t.Fatalf("expected VIOLATED_ROMBERG_BUDGET_OR_TOLERANCE_BREACH, got %+v", rmBrk)
	}

	rmWrnOut := runCLI("romberg-oscillatory-drill", "--org-id", org.OrgID, "--name", "oscillatory-624-rmb-v60")
	var rmWrn domain.RombergPlanRecord
	if err := json.Unmarshal([]byte(rmWrnOut), &rmWrn); err != nil {
		t.Fatalf("unmarshal romberg-oscillatory-drill: %v\n%s", err, rmWrnOut)
	}
	if rmWrn.Verdict != "WARN_ROMBERG_OSCILLATORY_REFINEMENT_NEAR_CAP" || !rmWrn.GateRombergSafe {
		t.Fatalf("expected WARN_ROMBERG_OSCILLATORY_REFINEMENT_NEAR_CAP, got %+v", rmWrn)
	}

	rmOKOut := runCLI("romberg-solve", "--org-id", org.OrgID, "--name", "prod-4pool-rmb-v60")
	var rmOK domain.RombergPlanRecord
	if err := json.Unmarshal([]byte(rmOKOut), &rmOK); err != nil {
		t.Fatalf("unmarshal romberg-solve: %v\n%s", err, rmOKOut)
	}
	if rmOK.Verdict != "CERTIFIED_ROMBERG_RICHARDSON_TABLEAU_OPTIMAL" || !rmOK.GateRombergSafe || !rmOK.AnalyticExactAgreementOK || !rmOK.RichardsonGainVerified {
		t.Fatalf("expected CERTIFIED_ROMBERG_RICHARDSON_TABLEAU_OPTIMAL, got %+v", rmOK)
	}
	rmListOut := runCLI("romberg-list", "--org-id", org.OrgID)
	if !strings.Contains(rmListOut, rmOK.PlanID) || !strings.Contains(rmListOut, rmBrk.PlanID) {
		t.Fatalf("expected romberg-list to include plans:\n%s", rmListOut)
	}

	// =========================================================================
	// DISASTER RECOVERY (.rfdr) ROUND-TRIP FOR ALL 4 MIGRATION V60 TABLES
	// =========================================================================
	snapBytes, _, err := svc.ExportControlPlaneSnapshot(ctx, admin, "Wave56#KMPTreapBoyerMooreRomberg447!")
	if err != nil {
		t.Fatalf("ExportControlPlaneSnapshot: %v", err)
	}
	drRep, err := control.RestoreControlPlaneSnapshot(ctx, filepath.Join(baseDir, "wave56-dr-restored"), snapBytes, "Wave56#KMPTreapBoyerMooreRomberg447!")
	if err != nil {
		t.Fatalf("RestoreControlPlaneSnapshot: %v", err)
	}
	for _, tbl := range []string{
		domain.TableKMPProofs,
		domain.TableTreapProofs,
		domain.TableBoyerMooreScans,
		domain.TableRombergPlans,
	} {
		if drRep.TableRowCounts[tbl] < 3 {
			t.Fatalf("expected >=3 rows restored in Wave 56 Migration v60 table %s, got %v", tbl, drRep.TableRowCounts)
		}
	}

	// =========================================================================
	// REAL-CHROME VISUAL & MODERN-WEB-GUIDANCE VERIFICATION (1440x900 & 390x844)
	// =========================================================================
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
		document.getElementById('login-email').value = 'wave56-admin@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.getElementById('rf-signin-form').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	// 1. /servers: KMP + viewport-aware-dropdowns (popover button group without aria-haspopup or role="menu") + brand-consistent-forms
	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("kmp-border-section")
	kmUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('kmp-border-section');
		const trig = document.getElementById('kmp-actions-trig');
		const panel = document.getElementById('kmp-actions-panel');
		const form = sec?.querySelector('form.rf-w56-brand-form');
		const noAriaHasPopupAndNoMenuRole = Boolean(
			trig &&
			!trig.hasAttribute('aria-haspopup') &&
			panel &&
			!panel.hasAttribute('role') &&
			panel.querySelectorAll('[role="menuitem"]').length === 0
		);
		trig?.click();
		const popOpenOK = Boolean(panel?.matches(':popover-open'));
		const warnBtn = panel?.querySelector('button[data-kmp-preset="periodic_self_overlap_fallback_near_cap_warn"]');
		warnBtn?.click();
		const presetLoadedOK = document.getElementById('kmp-preset')?.value === 'periodic_self_overlap_fallback_near_cap_warn';
		const cleanBtn = panel?.querySelector('button[data-kmp-preset="certified_kmp_border_frame_sync_clean"]');
		cleanBtn?.click();
		const accentOK = Boolean(form && getComputedStyle(form).accentColor !== 'auto');
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_KMP_BORDER_LINEAR_CLEAN'),
			hasWarn: sec?.innerText.includes('WARN_KMP_BORDER_FALLBACK_NEAR_CAP'),
			hasBreach: sec?.innerText.includes('VIOLATED_KMP_FRAME_DESYNC_OR_IOC_BREACH'),
			hasHostRPC: sec?.innerText.includes('HOST AGENT RPC'),
			noAriaHasPopupAndNoMenuRole,
			popOpenOK,
			presetLoadedOK,
			accentOK,
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
		`"hasHostRPC":true`,
		`"noAriaHasPopupAndNoMenuRole":true`,
		`"popOpenOK":true`,
		`"presetLoadedOK":true`,
		`"accentOK":true`,
	} {
		if !strings.Contains(kmUI, want) {
			t.Fatalf("missing %s in KMP UI check on /servers: %s", want, kmUI)
		}
	}
	saveShot("after-wave56-servers-kmp-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /servers kmp")

	// 2. /networking: Treap + natural-interactions (swipeable scroll-snap-type: x mandatory region with tabindex="0")
	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("treap-seidel-section")
	tpUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('treap-seidel-section');
		const strip = sec?.querySelector('.rf-w56-snap-strip');
		const cs = strip ? getComputedStyle(strip) : null;
		const snapRegionOK = Boolean(
			strip &&
			strip.getAttribute('role') === 'region' &&
			strip.getAttribute('tabindex') === '0' &&
			cs?.scrollSnapType.includes('mandatory')
		);
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_SEIDEL_ARAGON_TREAP_CANONICAL'),
			hasWarn: sec?.innerText.includes('WARN_TREAP_PRIORITY_DEPTH_NEAR_CAP'),
			hasBreach: sec?.innerText.includes('VIOLATED_TREAP_DEPTH_BUDGET_BREACH'),
			hasHostRPC: sec?.innerText.includes('HOST AGENT RPC'),
			snapRegionOK,
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
		`"hasHostRPC":true`,
		`"snapRegionOK":true`,
	} {
		if !strings.Contains(tpUI, want) {
			t.Fatalf("missing %s in Treap UI check on /networking: %s", want, tpUI)
		}
	}
	saveShot("after-wave56-networking-treap-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /networking treap")

	// 3. /observability: Boyer-Moore + sortable table
	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("boyermoore-sublinear-section")
	bmUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('boyermoore-sublinear-section');
		const tbl = document.getElementById('bmr-table-0');
		const sortBtn = tbl?.querySelector('thead th[data-sort-label="Inspections"] button[command="--sort"]');
		sortBtn?.click();
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_BOYER_MOORE_SUBLINEAR_CLEAN'),
			hasWarn: sec?.innerText.includes('WARN_BOYER_MOORE_PERIODIC_NEAR_CAP'),
			hasBreach: sec?.innerText.includes('VIOLATED_BOYER_MOORE_ANOMALY_SIGNATURE_BREACH'),
			rowsCount: tbl ? tbl.querySelectorAll('tbody tr').length : 0,
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
		`"rowsCount":6`,
	} {
		if !strings.Contains(bmUI, want) {
			t.Fatalf("missing %s in BoyerMoore UI check on /observability: %s", want, bmUI)
		}
	}
	time.Sleep(500 * time.Millisecond)
	saveShot("after-wave56-observability-boyermoore-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /observability boyermoore")

	// 4. /billing: Romberg + animate-to-intrinsic-sizes (:root interpolate-size: allow-keywords + aria-expanded/hidden sync)
	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("romberg-richardson-section")
	rmUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('romberg-richardson-section');
		const rootInterpOK = getComputedStyle(document.documentElement).getPropertyValue('interpolate-size').trim() === 'allow-keywords';
		const trig = document.getElementById('rmb-tableau-trig-0');
		const box = document.getElementById('rmb-tableau-expand-0');
		const initHiddenOK = Boolean(box?.hidden && trig?.getAttribute('aria-expanded') === 'false');
		trig?.click();
		const expandedOK = Boolean(box && !box.hidden && box.classList.contains('is-expanded') && trig?.getAttribute('aria-expanded') === 'true');
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_ROMBERG_RICHARDSON_TABLEAU_OPTIMAL'),
			hasWarn: sec?.innerText.includes('WARN_ROMBERG_OSCILLATORY_REFINEMENT_NEAR_CAP'),
			hasBreach: sec?.innerText.includes('VIOLATED_ROMBERG_BUDGET_OR_TOLERANCE_BREACH'),
			rootInterpOK,
			initHiddenOK,
			expandedOK,
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
		`"rootInterpOK":true`,
		`"initHiddenOK":true`,
		`"expandedOK":true`,
	} {
		if !strings.Contains(rmUI, want) {
			t.Fatalf("missing %s in Romberg UI check on /billing: %s", want, rmUI)
		}
	}
	time.Sleep(360 * time.Millisecond)
	saveShot("after-wave56-billing-romberg-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /billing romberg")

	// Mobile 390x844 captures + coarse pointer 44px touch targets + @container stacked Boyer-Moore table
	cdp.setViewport(t, 390, 844, true)
	cdp.call(t, "Emulation.setTouchEmulationEnabled", map[string]any{"enabled": true})

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("kmp-border-section")
	coarseTargetOK := cdp.evalString(t, `(() => {
		const btn = document.getElementById('kmp-actions-trig');
		return String(Boolean(btn && btn.getBoundingClientRect().height >= 43.5));
	})()`)
	if coarseTargetOK != "true" {
		t.Fatalf("expected >=44px touch target under mobile coarse pointer on /servers kmp")
	}
	saveShot("after-wave56-servers-kmp-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /servers kmp")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("treap-seidel-section")
	saveShot("after-wave56-networking-treap-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /networking treap")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("boyermoore-sublinear-section")
	stackedMobile := cdp.evalString(t, `(() => {
		const tbl = document.querySelector('#boyermoore-sublinear-section table.rf-w56-table-bmr');
		const thead = tbl?.querySelector('thead');
		return String(Boolean(thead && getComputedStyle(thead).display === 'none'));
	})()`)
	if stackedMobile != "true" {
		t.Fatalf("expected Boyer-Moore table to enter @container stacked card layout on 390x844")
	}
	saveShot("after-wave56-observability-boyermoore-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /observability boyermoore")

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("romberg-richardson-section")
	saveShot("after-wave56-billing-romberg-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /billing romberg")

	cdp.assertZeroBrowserErrors(t)
}
