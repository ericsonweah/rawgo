package control_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/control"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
)

func TestWave83VishkinWitnessKarzanovFlowMainLorentzRunsAndLubkinW(t *testing.T) {
	ctx := context.Background()
	svc, ha, cred, baseDir := newTestControlAndAgent(t)

	admin, org, err := svc.BootstrapFirstAdmin(
		ctx,
		"rfboot_test_setup_token_0123456789abcdef",
		"wave83@firstprinciplelab.test",
		"Wave 83 Systems Architect",
		"FirstPrinciple#2026!",
		"First Principle Wave 83 Lab",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}

	srv, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "wave83-host-556", "us-east", ha.RPCAddr, cred.RawToken, ha.ServerCertPEM)
	if err != nil || srv.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer: srv=%+v err=%v", srv, err)
	}

	proj, _ := svc.CreateProject(ctx, admin, org.OrgID, "Wave 83 556 Primitives", "VishkinWitness (553rd) + KarzanovFlow (554th) + MainLorentzRuns (555th) + LubkinW (556th)")
	appSvc, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "wave83-service", Framework: domain.FrameworkRawGo, CompositionMode: "mvc",
	})
	_, _ = svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: appSvc.ServiceID, ServerID: srv.ServerID,
		Name: "Wave 83 Prod", Kind: "production", Domain: "era556.wave83.internal",
	})

	_, apiTok, err := svc.MintAPIToken(ctx, admin, org.OrgID, "wave83-cli-tok", domain.RoleOperator, 7)
	if err != nil {
		t.Fatalf("MintAPIToken: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-w83-cli")
	buildCmd := exec.CommandContext(ctx, "go", "build", "-o", cliBin, "./cmd/rawxforge")
	buildCmd.Dir = svc.AppRoot
	if out, berr := buildCmd.CombinedOutput(); berr != nil {
		t.Fatalf("go build rawxforge CLI: %v\n%s", berr, string(out))
	}

	baseURL := "http://" + svc.Addr()
	runCLI := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(ctx, cliBin, args...)
		out, cerr := cmd.CombinedOutput()
		if cerr != nil {
			t.Fatalf("CLI %v failed: %v\n%s", args, cerr, string(out))
		}
		return string(out)
	}

	// 1. 553rd Primitive CLI: Vishkin (1985/1991) Deterministic Sampling & Witness-Decision-Tree Scanner (/servers + HostAgent RPC)
	outVkwClean := runCLI("vishkinwitness-certify", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "prod-553rd-vishkinwitness-v87")
	if !strings.Contains(outVkwClean, `"verdict": "PASS"`) || !strings.Contains(outVkwClean, `"host_agent_verified": true`) || !strings.Contains(outVkwClean, `"primitive_ordinal": 553`) || !strings.Contains(outVkwClean, `"sample_tree_soundness_ok": true`) {
		t.Fatalf("unexpected vishkinwitness-certify output: %s", outVkwClean)
	}
	outVkwWarn := runCLI("vishkinwitness-warn-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "warn-553rd-vishkinwitness")
	if !strings.Contains(outVkwWarn, `"WARN_VISHKINWITNESS_BPF_DRIFT"`) {
		t.Fatalf("unexpected vishkinwitness-warn-drill output: %s", outVkwWarn)
	}
	outVkwBreach := runCLI("vishkinwitness-breach-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "breach-553rd-vishkinwitness")
	if !strings.Contains(outVkwBreach, `"BLOCK_VISHKINWITNESS_PTRACE_ESCAPE"`) {
		t.Fatalf("unexpected vishkinwitness-breach-drill output: %s", outVkwBreach)
	}
	outVkwList := runCLI("vishkinwitness-list", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID)
	if !strings.Contains(outVkwList, `"prod-553rd-vishkinwitness-v87"`) {
		t.Fatalf("unexpected vishkinwitness-list output: %s", outVkwList)
	}

	// 2. 554th Primitive CLI: Karzanov (1974) O(V^3) Layered Wave-Preflow Push-and-Balance Max-Flow (/networking + HostAgent RPC)
	outKrzOpt := runCLI("karzanovflow-certify", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "prod-554th-karzanovflow-v87")
	if !strings.Contains(outKrzOpt, `"verdict": "PASS"`) || !strings.Contains(outKrzOpt, `"host_agent_verified": true`) || !strings.Contains(outKrzOpt, `"primitive_ordinal": 554`) || !strings.Contains(outKrzOpt, `"cubic_wave_bound_ok": true`) {
		t.Fatalf("unexpected karzanovflow-certify output: %s", outKrzOpt)
	}
	outKrzWarn := runCLI("karzanovflow-margin-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "warn-554th-karzanovflow")
	if !strings.Contains(outKrzWarn, `"WARN_KARZANOVFLOW_CUT_MARGIN"`) {
		t.Fatalf("unexpected karzanovflow-margin-drill output: %s", outKrzWarn)
	}
	outKrzChoke := runCLI("karzanovflow-choke-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "choke-554th-karzanovflow")
	if !strings.Contains(outKrzChoke, `"BLOCK_KARZANOVFLOW_CHOKE_CUT"`) {
		t.Fatalf("unexpected karzanovflow-choke-drill output: %s", outKrzChoke)
	}
	outKrzList := runCLI("karzanovflow-list", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID)
	if !strings.Contains(outKrzList, `"prod-554th-karzanovflow-v87"`) {
		t.Fatalf("unexpected karzanovflow-list output: %s", outKrzList)
	}

	// 3. 555th Primitive CLI: Main & Lorentz (1984) O(N log N) Divide-and-Conquer Z-Array Squares (/observability)
	outMlrClean := runCLI("mainlorentzruns-scan", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "prod-555th-mainlorentzruns-v87")
	if !strings.Contains(outMlrClean, `"verdict": "PASS"`) || !strings.Contains(outMlrClean, `"primitive_ordinal": 555`) || !strings.Contains(outMlrClean, `"divide_conquer_oracle_exact": true`) {
		t.Fatalf("unexpected mainlorentzruns-scan output: %s", outMlrClean)
	}
	outMlrWarn := runCLI("mainlorentzruns-drift-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "warn-555th-mainlorentzruns")
	if !strings.Contains(outMlrWarn, `"WARN_MAINLORENTZ_TANDEM_SQUARE"`) {
		t.Fatalf("unexpected mainlorentzruns-drift-drill output: %s", outMlrWarn)
	}
	outMlrStorm := runCLI("mainlorentzruns-storm-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "storm-555th-mainlorentzruns")
	if !strings.Contains(outMlrStorm, `"BLOCK_MAINLORENTZ_TANDEM_STORM"`) {
		t.Fatalf("unexpected mainlorentzruns-storm-drill output: %s", outMlrStorm)
	}
	outMlrList := runCLI("mainlorentzruns-list", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID)
	if !strings.Contains(outMlrList, `"prod-555th-mainlorentzruns-v87"`) {
		t.Fatalf("unexpected mainlorentzruns-list output: %s", outMlrList)
	}

	// 4. 556th Primitive CLI: Lubkin (1952) Nonlinear W-Transformation FinOps Accelerator (/billing)
	outLbwOpt := runCLI("lubkinw-solve", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "prod-556th-lubkinw-v87")
	if !strings.Contains(outLbwOpt, `"verdict": "PASS"`) || !strings.Contains(outLbwOpt, `"primitive_ordinal": 556`) || !strings.Contains(outLbwOpt, `"lubkin_outperforms_aitken_ok": true`) {
		t.Fatalf("unexpected lubkinw-solve output: %s", outLbwOpt)
	}
	outLbwWarn := runCLI("lubkinw-margin-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "warn-556th-lubkinw")
	if !strings.Contains(outLbwWarn, `"WARN_LUBKINW_BUDGET_MARGIN"`) {
		t.Fatalf("unexpected lubkinw-margin-drill output: %s", outLbwWarn)
	}
	outLbwOver := runCLI("lubkinw-overcap-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "overcap-556th-lubkinw")
	if !strings.Contains(outLbwOver, `"BLOCK_LUBKINW_CAP_BREACH"`) {
		t.Fatalf("unexpected lubkinw-overcap-drill output: %s", outLbwOver)
	}
	outLbwList := runCLI("lubkinw-list", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID)
	if !strings.Contains(outLbwList, `"prod-556th-lubkinw-v87"`) {
		t.Fatalf("unexpected lubkinw-list output: %s", outLbwList)
	}

	// Verify Schema v87 .rfdr Disaster Recovery Snapshot & Restore round-trip across all 4 tables!
	snapBytes, _, err := svc.ExportControlPlaneSnapshot(ctx, admin, "Wave83#556PrimitivesDRPassphrase!")
	if err != nil {
		t.Fatalf("ExportControlPlaneSnapshot: %v", err)
	}
	restoredDir := filepath.Join(baseDir, "restored-v87-data")
	repDR, err := control.RestoreControlPlaneSnapshot(ctx, restoredDir, snapBytes, "Wave83#556PrimitivesDRPassphrase!")
	if err != nil {
		t.Fatalf("RestoreControlPlaneSnapshot: %v", err)
	}
	for _, tbl := range []string{
		domain.TableVishkinWitnessProofs,
		domain.TableKarzanovFlowProofs,
		domain.TableMainLorentzRunsScans,
		domain.TableLubkinWPlans,
	} {
		if repDR.TableRowCounts[tbl] != 3 {
			t.Fatalf("expected 3 restored rows in %s, got %d", tbl, repDR.TableRowCounts[tbl])
		}
	}

	// Viewer RBAC check on mutating API
	_, viewerTok, _ := svc.MintAPIToken(ctx, admin, org.OrgID, "wave83-viewer", domain.RoleViewer, 1)
	reqDeny, _ := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/api/v1/lubkinw-plans/solve", strings.NewReader(`{"org_id":"`+org.OrgID+`","planner_name":"deny","preset":"lubkin_w_horizon_equilibrium"}`))
	reqDeny.Header.Set("Authorization", "Bearer "+viewerTok)
	reqDeny.Header.Set("Content-Type", "application/json")
	respDeny, err := http.DefaultClient.Do(reqDeny)
	if err != nil || respDeny.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden for viewer mutation, got %v err=%v", respDeny, err)
	}
	_ = respDeny.Body.Close()

	// =========================================================================
	// REAL-CHROME VISUAL & MODERN-WEB-GUIDANCE VERIFICATION (1440x900 & 390x844)
	// Verifying `fluid-scaling` + `progress` +
	// `calculate-with-intrinsic-sizes` + `individual-transform-properties`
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

	verifyWave83Section := func(secID, wantVerdict string, isDesktop bool) {
		t.Helper()
		res := cdp.evalString(t, `(() => {
			const sec = document.getElementById('`+secID+`');
			if (!sec) return JSON.stringify({ err: 'missing_section' });
			const fluidScope = sec.querySelector('.rf-w83-fluid-scope');
			const fluidTitle = sec.querySelector('.rf-w83-fluid-title');
			const cards = [...sec.querySelectorAll('article.rf-w83-card')];
			const prog = sec.querySelector('progress.rf-w83-progress');
			const tag = sec.querySelector('.rf-w83-intrinsic-tag');
			if (!fluidScope || !fluidTitle || cards.length < 3 || !prog || !tag) {
				return JSON.stringify({ err: 'missing_w83_nodes', cards: cards.length });
			}

			const secRect = sec.getBoundingClientRect();
			const cardRect = cards[0].getBoundingClientRect();
			const noCardInternalClip = cardRect.right <= secRect.right + 1 &&
				[...cards[0].querySelectorAll('code')].every(c => c.getBoundingClientRect().right <= cardRect.right + 1);

			// 1. fluid-scaling: container-type: inline-size on .rf-w83-fluid-scope + clamp() cqi title (max <= 2.5 * min) + vw fallback
			const scopeCS = getComputedStyle(fluidScope);
			const titleCS = getComputedStyle(fluidTitle);
			const titlePx = parseFloat(titleCS.fontSize);
			const fluidContainerOK = scopeCS.containerType === 'inline-size' && titlePx >= 14.0 && titlePx <= 19.0;

			// 2. progress: native <progress> with appearance: none, overflow: clip, container-type: inline-size, aria-label, empty inner text, and ungrouped WebKit/Moz rules
			const progCS = getComputedStyle(prog);
			const progressSetupOK = progCS.appearance === 'none' &&
				progCS.overflowX === 'clip' &&
				progCS.containerType === 'inline-size' &&
				Boolean(prog.getAttribute('aria-label')) &&
				prog.textContent.trim() === '' &&
				prog.getAttribute('tabindex') === null;

			// 3. calculate-with-intrinsic-sizes: fit-content fallback + calc-size(fit-content, min(size + 0.35rem, 100%))
			const tagRect = tag.getBoundingClientRect();
			const calcSizeOK = CSS.supports('inline-size', 'calc-size(fit-content, min(size + 0.35rem, 100%))') &&
				tagRect.width > 36 &&
				tagRect.right <= secRect.right + 1;

			// 4. individual-transform-properties: base identity translate: 0px and scale: 1 on article.rf-w83-card
			const cardCS = getComputedStyle(cards[0]);
			const baseIdentityTransformOK = cardCS.translate === '0px' && cardCS.scale === '1';

			let hasFluidSupportsRule = false;
			let hasWebkitProgressRule = false;
			let hasReducedMotionProgressRule = false;
			let hasCalcSizeRule = false;
			let hasTransformFallbackRule = false;
			for (const sheet of document.styleSheets) {
				try {
					for (const rule of sheet.cssRules) {
						const txt = rule.cssText || '';
						if (txt.includes('font-size: 1cqi') && txt.includes('.rf-w83-fluid-title')) hasFluidSupportsRule = true;
						if (txt.includes('progress.rf-w83-progress::-webkit-progress-value') && !txt.includes('-moz-')) hasWebkitProgressRule = true;
						if (txt.includes('prefers-reduced-motion: reduce') && txt.includes('--w83-progress-indeterminate-duration: 10s')) hasReducedMotionProgressRule = true;
						if (txt.includes('.rf-w83-intrinsic-tag') && txt.includes('calc-size(')) hasCalcSizeRule = true;
						if (txt.includes('not (translate: 0px)') && txt.includes('article.rf-w83-card')) hasTransformFallbackRule = true;
					}
				} catch {}
			}

			return JSON.stringify({
				hasVerdict: sec.innerText.includes('`+wantVerdict+`'),
				noCardInternalClip,
				fluidContainerOK,
				progressSetupOK,
				calcSizeOK,
				baseIdentityTransformOK,
				hasFluidSupportsRule,
				hasWebkitProgressRule,
				hasReducedMotionProgressRule,
				hasCalcSizeRule,
				hasTransformFallbackRule,
			});
		})()`)

		for _, want := range []string{
			`"hasVerdict":true`,
			`"noCardInternalClip":true`,
			`"fluidContainerOK":true`,
			`"progressSetupOK":true`,
			`"calcSizeOK":true`,
			`"baseIdentityTransformOK":true`,
			`"hasFluidSupportsRule":true`,
			`"hasWebkitProgressRule":true`,
			`"hasReducedMotionProgressRule":true`,
			`"hasCalcSizeRule":true`,
			`"hasTransformFallbackRule":true`,
		} {
			if !strings.Contains(res, want) {
				t.Fatalf("section %s failed Wave 83 modern-web-guidance check (%s): %s", secID, want, res)
			}
		}

		if !isDesktop {
			cdp.evalString(t, `(() => {
				const sc = document.querySelector('#`+secID+` .rf-w82-scroller');
				if (!sc) return '';
				const nav = document.querySelector('.rf-navbar, header');
				const navH = (nav ? nav.getBoundingClientRect().height : 72) + 44;
				const top = sc.getBoundingClientRect().top + window.scrollY - navH;
				window.scrollTo({ top: Math.max(0, top), behavior: 'instant' });
				return '';
			})()`)
			time.Sleep(80 * time.Millisecond)
		}
	}

	cdp.setViewport(t, 1440, 900, false)
	cdp.navigateAndWait(t, baseURL+"/login")
	cdp.drainLoadEvents()
	cdp.evalString(t, `(() => {
		document.getElementById('login-email').value = 'wave83@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.getElementById('rf-signin-form').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("vishkinwitness-lsm-section")
	verifyWave83Section("vishkinwitness-lsm-section", "BLOCK_VISHKINWITNESS_PTRACE_ESCAPE", true)
	saveShot("after-wave83-servers-vishkinwitness-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /servers vishkinwitness")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("karzanovflow-wave-section")
	verifyWave83Section("karzanovflow-wave-section", "BLOCK_KARZANOVFLOW_CHOKE_CUT", true)
	saveShot("after-wave83-networking-karzanovflow-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /networking karzanovflow")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("mainlorentzruns-tandem-section")
	verifyWave83Section("mainlorentzruns-tandem-section", "BLOCK_MAINLORENTZ_TANDEM_STORM", true)
	saveShot("after-wave83-observability-mainlorentzruns-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /observability mainlorentzruns")

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("lubkinw-horizon-section")
	verifyWave83Section("lubkinw-horizon-section", "BLOCK_LUBKINW_CAP_BREACH", true)
	saveShot("after-wave83-billing-lubkinw-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /billing lubkinw")

	cdp.setViewport(t, 390, 844, true)

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("vishkinwitness-lsm-section")
	verifyWave83Section("vishkinwitness-lsm-section", "BLOCK_VISHKINWITNESS_PTRACE_ESCAPE", false)
	saveShot("after-wave83-servers-vishkinwitness-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /servers vishkinwitness")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("karzanovflow-wave-section")
	verifyWave83Section("karzanovflow-wave-section", "BLOCK_KARZANOVFLOW_CHOKE_CUT", false)
	saveShot("after-wave83-networking-karzanovflow-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /networking karzanovflow")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("mainlorentzruns-tandem-section")
	verifyWave83Section("mainlorentzruns-tandem-section", "BLOCK_MAINLORENTZ_TANDEM_STORM", false)
	saveShot("after-wave83-observability-mainlorentzruns-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /observability mainlorentzruns")

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("lubkinw-horizon-section")
	verifyWave83Section("lubkinw-horizon-section", "BLOCK_LUBKINW_CAP_BREACH", false)
	saveShot("after-wave83-billing-lubkinw-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /billing lubkinw")
}
