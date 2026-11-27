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

func TestWave81CrochemoreRytterPreflowPushBannaiStirlingAndLevinUTransform(t *testing.T) {
	ctx := context.Background()
	svc, ha, cred, baseDir := newTestControlAndAgent(t)

	admin, org, err := svc.BootstrapFirstAdmin(
		ctx,
		"rfboot_test_setup_token_0123456789abcdef",
		"wave81@firstprinciplelab.test",
		"Wave 81 Systems Architect",
		"FirstPrinciple#2026!",
		"First Principle Wave 81 Lab",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}

	srv, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "wave81-host-548", "us-east", ha.RPCAddr, cred.RawToken, ha.ServerCertPEM)
	if err != nil || srv.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer: srv=%+v err=%v", srv, err)
	}

	proj, _ := svc.CreateProject(ctx, admin, org.OrgID, "Wave 81 Horizons", "CrochemoreRytter (545th) + PreflowPush (546th) + BannaiStirling (547th) + LevinUTransform (548th)")
	appSvc, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "wave81-service", Framework: domain.FrameworkRawGo, CompositionMode: "mvc",
	})
	_, _ = svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: appSvc.ServiceID, ServerID: srv.ServerID,
		Name: "Wave 81 Prod", Kind: "production", Domain: "era548.wave81.internal",
	})

	_, apiTok, err := svc.MintAPIToken(ctx, admin, org.OrgID, "wave81-cli-tok", domain.RoleOperator, 7)
	if err != nil {
		t.Fatalf("MintAPIToken: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-w81-cli")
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

	// 1. 545th Primitive CLI: Crochemore-Rytter Prefix-Cube String-Matching Scanner (/servers + HostAgent RPC)
	outCryClean := runCLI("crochemorerytter-certify", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "prod-545th-crochemorerytter-v85")
	if !strings.Contains(outCryClean, `"verdict": "PASS"`) || !strings.Contains(outCryClean, `"host_agent_verified": true`) || !strings.Contains(outCryClean, `"primitive_ordinal": 545`) || !strings.Contains(outCryClean, `"log_phi_cube_lemma_proven_ok": true`) {
		t.Fatalf("unexpected crochemorerytter-certify output: %s", outCryClean)
	}
	outCryWarn := runCLI("crochemorerytter-warn-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "warn-545th-crochemorerytter")
	if !strings.Contains(outCryWarn, `"WARN_CROCHEMORERYTTER_USERNS_DRIFT"`) {
		t.Fatalf("unexpected crochemorerytter-warn-drill output: %s", outCryWarn)
	}
	outCryBreach := runCLI("crochemorerytter-breach-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "breach-545th-crochemorerytter")
	if !strings.Contains(outCryBreach, `"BLOCK_CROCHEMORERYTTER_KEXEC_ESCAPE"`) {
		t.Fatalf("unexpected crochemorerytter-breach-drill output: %s", outCryBreach)
	}
	outCryList := runCLI("crochemorerytter-list", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID)
	if !strings.Contains(outCryList, `"prod-545th-crochemorerytter-v85"`) {
		t.Fatalf("unexpected crochemorerytter-list output: %s", outCryList)
	}

	// 2. 546th Primitive CLI: Ahuja-Orlin Excess-Scaling Push-Relabel Max-Flow/Min-Cut (/networking + HostAgent RPC)
	outPfpOpt := runCLI("preflowpush-certify", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "prod-546th-preflowpush-v85")
	if !strings.Contains(outPfpOpt, `"verdict": "PASS"`) || !strings.Contains(outPfpOpt, `"host_agent_verified": true`) || !strings.Contains(outPfpOpt, `"primitive_ordinal": 546`) || !strings.Contains(outPfpOpt, `"excess_scaling_bound_ok": true`) {
		t.Fatalf("unexpected preflowpush-certify output: %s", outPfpOpt)
	}
	outPfpWarn := runCLI("preflowpush-margin-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "warn-546th-preflowpush")
	if !strings.Contains(outPfpWarn, `"WARN_PREFLOWPUSH_CUT_MARGIN"`) {
		t.Fatalf("unexpected preflowpush-margin-drill output: %s", outPfpWarn)
	}
	outPfpChoke := runCLI("preflowpush-choke-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "choke-546th-preflowpush")
	if !strings.Contains(outPfpChoke, `"BLOCK_PREFLOWPUSH_CHOKE_CUT"`) {
		t.Fatalf("unexpected preflowpush-choke-drill output: %s", outPfpChoke)
	}
	outPfpList := runCLI("preflowpush-list", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID)
	if !strings.Contains(outPfpList, `"prod-546th-preflowpush-v85"`) {
		t.Fatalf("unexpected preflowpush-list output: %s", outPfpList)
	}

	// 3. 547th Primitive CLI: Kempa-Prezza / Bannai Minimum String-Attractor & LZ77 (/observability)
	outBstClean := runCLI("bannaistirling-scan", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "prod-547th-bannaistirling-v85")
	if !strings.Contains(outBstClean, `"verdict": "PASS"`) || !strings.Contains(outBstClean, `"primitive_ordinal": 547`) || !strings.Contains(outBstClean, `"kempa_prezza_theorem_ok": true`) {
		t.Fatalf("unexpected bannaistirling-scan output: %s", outBstClean)
	}
	outBstWarn := runCLI("bannaistirling-drift-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "warn-547th-bannaistirling")
	if !strings.Contains(outBstWarn, `"WARN_BANNAISTIRLING_ATTRACTOR_COLLAPSE"`) {
		t.Fatalf("unexpected bannaistirling-drift-drill output: %s", outBstWarn)
	}
	outBstStorm := runCLI("bannaistirling-storm-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "storm-547th-bannaistirling")
	if !strings.Contains(outBstStorm, `"BLOCK_BANNAISTIRLING_LZ_STORM"`) {
		t.Fatalf("unexpected bannaistirling-storm-drill output: %s", outBstStorm)
	}
	outBstList := runCLI("bannaistirling-list", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID)
	if !strings.Contains(outBstList, `"prod-547th-bannaistirling-v85"`) {
		t.Fatalf("unexpected bannaistirling-list output: %s", outBstList)
	}

	// 4. 548th Primitive CLI: Levin-Sidi d^(m)-Transformation FinOps Accelerator (/billing)
	outLvuOpt := runCLI("levinutransform-solve", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "prod-548th-levinutransform-v85")
	if !strings.Contains(outLvuOpt, `"verdict": "PASS"`) || !strings.Contains(outLvuOpt, `"primitive_ordinal": 548`) || !strings.Contains(outLvuOpt, `"levin_dm_outperforms_aitken_ok": true`) {
		t.Fatalf("unexpected levinutransform-solve output: %s", outLvuOpt)
	}
	outLvuWarn := runCLI("levinutransform-margin-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "warn-548th-levinutransform")
	if !strings.Contains(outLvuWarn, `"WARN_LEVINUTRANSFORM_BUDGET_MARGIN"`) {
		t.Fatalf("unexpected levinutransform-margin-drill output: %s", outLvuWarn)
	}
	outLvuOver := runCLI("levinutransform-overcap-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "overcap-548th-levinutransform")
	if !strings.Contains(outLvuOver, `"BLOCK_LEVINUTRANSFORM_CAP_BREACH"`) {
		t.Fatalf("unexpected levinutransform-overcap-drill output: %s", outLvuOver)
	}
	outLvuList := runCLI("levinutransform-list", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID)
	if !strings.Contains(outLvuList, `"prod-548th-levinutransform-v85"`) {
		t.Fatalf("unexpected levinutransform-list output: %s", outLvuList)
	}

	// Verify Schema v85 .rfdr Disaster Recovery Snapshot & Restore round-trip across all 4 tables!
	snapBytes, _, err := svc.ExportControlPlaneSnapshot(ctx, admin, "Wave81#548PrimitivesDRPassphrase!")
	if err != nil {
		t.Fatalf("ExportControlPlaneSnapshot: %v", err)
	}
	restoredDir := filepath.Join(baseDir, "restored-v85-data")
	repDR, err := control.RestoreControlPlaneSnapshot(ctx, restoredDir, snapBytes, "Wave81#548PrimitivesDRPassphrase!")
	if err != nil {
		t.Fatalf("RestoreControlPlaneSnapshot: %v", err)
	}
	for _, tbl := range []string{
		domain.TableCrochemoreRytterProofs,
		domain.TablePreflowPushProofs,
		domain.TableBannaiStirlingScans,
		domain.TableLevinUTransformPlans,
	} {
		if repDR.TableRowCounts[tbl] != 3 {
			t.Fatalf("expected 3 restored rows in %s, got %d", tbl, repDR.TableRowCounts[tbl])
		}
	}

	// Viewer RBAC check on mutating API
	_, viewerTok, _ := svc.MintAPIToken(ctx, admin, org.OrgID, "wave81-viewer", domain.RoleViewer, 1)
	reqDeny, _ := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/api/v1/levinutransform-plans/solve", strings.NewReader(`{"org_id":"`+org.OrgID+`","planner_name":"deny","preset":"levin_dm_horizon_equilibrium"}`))
	reqDeny.Header.Set("Authorization", "Bearer "+viewerTok)
	reqDeny.Header.Set("Content-Type", "application/json")
	respDeny, err := http.DefaultClient.Do(reqDeny)
	if err != nil || respDeny.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden for viewer mutation, got %v err=%v", respDeny, err)
	}
	_ = respDeny.Body.Close()

	// =========================================================================
	// REAL-CHROME VISUAL & MODERN-WEB-GUIDANCE VERIFICATION (1440x900 & 390x844)
	// Verifying `interactions-in-complex-layouts` + `component-specific-light-dark-theme` +
	// `selector-atrule-combinations` + `scrollability-affordance-hints` + `improve-text-layout-and-legibility`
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

	verifyWave81Section := func(secID, wantVerdict string, isDesktop bool) {
		t.Helper()
		res := cdp.evalString(t, `(() => {
			const sec = document.getElementById('`+secID+`');
			if (!sec) return JSON.stringify({ err: 'missing_section' });
			const region = sec.querySelector('.rf-w81-contained-region');
			const scroller = sec.querySelector('.rf-w81-scroller');
			const scopes = [...sec.querySelectorAll('.rf-w81-tone-scope')];
			const cards = [...sec.querySelectorAll('article.rf-w81-card')];
			if (!region || !scroller || scopes.length < 3 || cards.length < 3) {
				return JSON.stringify({ err: 'missing_w81_nodes', scopes: scopes.length, cards: cards.length });
			}

			const c0 = cards[0];
			const term = c0.querySelector('.rf-w81-dark-terminal');
			const heading = sec.querySelector('.rf-w81-heading');
			const copy = sec.querySelector('.rf-w81-copy');
			if (!term || !heading || !copy) {
				return JSON.stringify({ err: 'missing_terminal_or_typography' });
			}

			const noCardInternalClip = c0.getBoundingClientRect().right <= sec.getBoundingClientRect().right + 1;

			// 1. interactions-in-complex-layouts: content-visibility: auto + contain-intrinsic-size
			const contentVisibilityAutoOK = getComputedStyle(region).contentVisibility === 'auto';
			const intrinsicSizeOK = getComputedStyle(region).containIntrinsicSize.includes('320px');

			// 2. component-specific-light-dark-theme: color-scheme: only dark + opaque dark bg + re-resolved light ink
			const termCS = getComputedStyle(term);
			const onlyDarkSchemeOK = termCS.colorScheme.includes('dark');
			const darkBgAndLightInkOK = termCS.backgroundColor === 'rgb(15, 23, 42)' && termCS.color === 'rgb(248, 250, 252)';

			// 3. selector-atrule-combinations: --rf-w81-tone set on ancestor .rf-w81-tone-scope, @container style(--rf-w81-tone: block) applied on newest breach card
			const ancestorTonePropOK = getComputedStyle(scopes[0]).getPropertyValue('--rf-w81-tone').trim() === 'block';
			const styleQueryMatchedOK = getComputedStyle(c0).backgroundColor === 'rgb(254, 242, 242)';

			// 4. scrollability-affordance-hints: container-type: scroll-state + sticky ::before/::after pseudo-elements, zero extra indicator DOM children
			const scrollerCS = getComputedStyle(scroller);
			const scrollStateContainerOK = scrollerCS.containerType.includes('scroll-state');
			const beforeStickyOK = getComputedStyle(scroller, '::before').position === 'sticky' && getComputedStyle(scroller, '::after').position === 'sticky';
			const zeroExtraElementsOK = [...scroller.children].every(ch => ch.classList.contains('rf-w81-tone-scope'));

			// 5. improve-text-layout-and-legibility: targeted text-wrap: balance on heading, text-wrap: pretty on paragraph, NOT on body
			const balanceAndPrettyOK = getComputedStyle(heading).textWrapMode === 'wrap' &&
				getComputedStyle(heading).getPropertyValue('text-wrap').includes('balance') &&
				getComputedStyle(copy).getPropertyValue('text-wrap').includes('pretty') &&
				!getComputedStyle(document.body).getPropertyValue('text-wrap').includes('balance');

			return JSON.stringify({
				hasVerdict: sec.innerText.includes('`+wantVerdict+`'),
				noCardInternalClip,
				contentVisibilityAutoOK,
				intrinsicSizeOK,
				onlyDarkSchemeOK,
				darkBgAndLightInkOK,
				ancestorTonePropOK,
				styleQueryMatchedOK,
				scrollStateContainerOK,
				beforeStickyOK,
				zeroExtraElementsOK,
				balanceAndPrettyOK,
			});
		})()`)

		for _, want := range []string{
			`"hasVerdict":true`,
			`"noCardInternalClip":true`,
			`"contentVisibilityAutoOK":true`,
			`"intrinsicSizeOK":true`,
			`"onlyDarkSchemeOK":true`,
			`"darkBgAndLightInkOK":true`,
			`"ancestorTonePropOK":true`,
			`"styleQueryMatchedOK":true`,
			`"scrollStateContainerOK":true`,
			`"beforeStickyOK":true`,
			`"zeroExtraElementsOK":true`,
			`"balanceAndPrettyOK":true`,
		} {
			if !strings.Contains(res, want) {
				t.Fatalf("section %s failed Wave 81 modern-web-guidance check (%s): %s", secID, want, res)
			}
		}

		if !isDesktop {
			cdp.evalString(t, `(() => {
				const sc = document.querySelector('#`+secID+` .rf-w81-scroller');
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
		document.getElementById('login-email').value = 'wave81@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.getElementById('rf-signin-form').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("crochemorerytter-lsm-section")
	verifyWave81Section("crochemorerytter-lsm-section", "BLOCK_CROCHEMORERYTTER_KEXEC_ESCAPE", true)
	saveShot("after-wave81-servers-crochemorerytter-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /servers crochemorerytter")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("preflowpush-fabric-section")
	verifyWave81Section("preflowpush-fabric-section", "BLOCK_PREFLOWPUSH_CHOKE_CUT", true)
	saveShot("after-wave81-networking-preflowpush-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /networking preflowpush")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("bannaistirling-attractor-section")
	verifyWave81Section("bannaistirling-attractor-section", "BLOCK_BANNAISTIRLING_LZ_STORM", true)
	saveShot("after-wave81-observability-bannaistirling-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /observability bannaistirling")

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("levinutransform-horizon-section")
	verifyWave81Section("levinutransform-horizon-section", "BLOCK_LEVINUTRANSFORM_CAP_BREACH", true)
	saveShot("after-wave81-billing-levinutransform-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /billing levinutransform")

	cdp.setViewport(t, 390, 844, true)

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("crochemorerytter-lsm-section")
	verifyWave81Section("crochemorerytter-lsm-section", "BLOCK_CROCHEMORERYTTER_KEXEC_ESCAPE", false)
	saveShot("after-wave81-servers-crochemorerytter-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /servers crochemorerytter")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("preflowpush-fabric-section")
	verifyWave81Section("preflowpush-fabric-section", "BLOCK_PREFLOWPUSH_CHOKE_CUT", false)
	saveShot("after-wave81-networking-preflowpush-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /networking preflowpush")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("bannaistirling-attractor-section")
	verifyWave81Section("bannaistirling-attractor-section", "BLOCK_BANNAISTIRLING_LZ_STORM", false)
	saveShot("after-wave81-observability-bannaistirling-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /observability bannaistirling")

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("levinutransform-horizon-section")
	verifyWave81Section("levinutransform-horizon-section", "BLOCK_LEVINUTRANSFORM_CAP_BREACH", false)
	saveShot("after-wave81-billing-levinutransform-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /billing levinutransform")
}
