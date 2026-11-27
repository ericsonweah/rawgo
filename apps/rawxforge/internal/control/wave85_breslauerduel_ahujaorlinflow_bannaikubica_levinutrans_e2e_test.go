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

func TestWave85BreslauerDuelAhujaOrlinFlowBannaiKubicaAndLevinUTrans(t *testing.T) {
	ctx := context.Background()
	svc, ha, cred, baseDir := newTestControlAndAgent(t)

	admin, org, err := svc.BootstrapFirstAdmin(
		ctx,
		"rfboot_test_setup_token_0123456789abcdef",
		"wave85@firstprinciplelab.test",
		"Wave 85 Horizon Architect",
		"FirstPrinciple#2026!",
		"First Principle Wave 85 Lab",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}

	srv, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "wave85-host-564", "us-east", ha.RPCAddr, cred.RawToken, ha.ServerCertPEM)
	if err != nil || srv.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer: srv=%+v err=%v", srv, err)
	}

	proj, _ := svc.CreateProject(ctx, admin, org.OrgID, "Wave 85 Horizons", "BreslauerDuel (561st) + AhujaOrlinFlow (562nd) + BannaiKubica (563rd) + LevinUTrans (564th)")
	appSvc, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "wave85-service", Framework: domain.FrameworkRawGo, CompositionMode: "mvc",
	})
	_, _ = svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: appSvc.ServiceID, ServerID: srv.ServerID,
		Name: "Wave 85 Prod", Kind: "production", Domain: "era564.wave85.internal",
	})

	_, apiTok, err := svc.MintAPIToken(ctx, admin, org.OrgID, "wave85-cli-tok", domain.RoleOperator, 7)
	if err != nil {
		t.Fatalf("MintAPIToken: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-w85-cli")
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

	// 1. 561st Primitive CLI: Breslauer-Galil & Colussi (1990/1991) <=1.5N & Tournament Duel (/servers + HostAgent RPC)
	outBrdClean := runCLI("breslauerduel-certify", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "prod-561st-breslauerduel-v89")
	if !strings.Contains(outBrdClean, `"verdict": "PASS"`) || !strings.Contains(outBrdClean, `"host_agent_verified": true`) || !strings.Contains(outBrdClean, `"primitive_ordinal": 561`) || !strings.Contains(outBrdClean, `"colussi_three_half_n_all_ok": true`) {
		t.Fatalf("unexpected breslauerduel-certify output: %s", outBrdClean)
	}
	outBrdWarn := runCLI("breslauerduel-warn-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "warn-561st-breslauerduel")
	if !strings.Contains(outBrdWarn, `"WARN_BRESLAUERDUEL_SQPOLL_DRIFT"`) {
		t.Fatalf("unexpected breslauerduel-warn-drill output: %s", outBrdWarn)
	}
	outBrdBreach := runCLI("breslauerduel-breach-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "breach-561st-breslauerduel")
	if !strings.Contains(outBrdBreach, `"BLOCK_BRESLAUERDUEL_CRED_ESCAPE"`) {
		t.Fatalf("unexpected breslauerduel-breach-drill output: %s", outBrdBreach)
	}
	outBrdList := runCLI("breslauerduel-list", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID)
	if !strings.Contains(outBrdList, `"prod-561st-breslauerduel-v89"`) {
		t.Fatalf("unexpected breslauerduel-list output: %s", outBrdList)
	}

	// 2. 562nd Primitive CLI: Ahuja & Orlin (1989) O(VE + V^2 log U) Excess-Scaling Flow (/networking + HostAgent RPC)
	outAofOpt := runCLI("ahujaorlinflow-certify", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "prod-562nd-ahujaorlinflow-v89")
	if !strings.Contains(outAofOpt, `"verdict": "PASS"`) || !strings.Contains(outAofOpt, `"host_agent_verified": true`) || !strings.Contains(outAofOpt, `"primitive_ordinal": 562`) || !strings.Contains(outAofOpt, `"excess_scaling_bound_ok": true`) {
		t.Fatalf("unexpected ahujaorlinflow-certify output: %s", outAofOpt)
	}
	outAofWarn := runCLI("ahujaorlinflow-margin-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "warn-562nd-ahujaorlinflow")
	if !strings.Contains(outAofWarn, `"WARN_AHUJAORLINFLOW_SCALING_MARGIN"`) {
		t.Fatalf("unexpected ahujaorlinflow-margin-drill output: %s", outAofWarn)
	}
	outAofChoke := runCLI("ahujaorlinflow-choke-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "choke-562nd-ahujaorlinflow")
	if !strings.Contains(outAofChoke, `"BLOCK_AHUJAORLINFLOW_CHOKE_CUT"`) {
		t.Fatalf("unexpected ahujaorlinflow-choke-drill output: %s", outAofChoke)
	}
	outAofList := runCLI("ahujaorlinflow-list", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID)
	if !strings.Contains(outAofList, `"prod-562nd-ahujaorlinflow-v89"`) {
		t.Fatalf("unexpected ahujaorlinflow-list output: %s", outAofList)
	}

	// 3. 563rd Primitive CLI: Bannai et al. (2017) Lyndon-Tree Exact Runs Theorem (/observability)
	outBnkClean := runCLI("bannaikubica-scan", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "prod-563rd-bannaikubica-v89")
	if !strings.Contains(outBnkClean, `"verdict": "PASS"`) || !strings.Contains(outBnkClean, `"primitive_ordinal": 563`) || !strings.Contains(outBnkClean, `"runs_theorem_less_than_n_all_ok": true`) {
		t.Fatalf("unexpected bannaikubica-scan output: %s", outBnkClean)
	}
	outBnkWarn := runCLI("bannaikubica-drift-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "warn-563rd-bannaikubica")
	if !strings.Contains(outBnkWarn, `"WARN_BANNAIKUBICA_LYNDON_DRIFT"`) {
		t.Fatalf("unexpected bannaikubica-drift-drill output: %s", outBnkWarn)
	}
	outBnkStorm := runCLI("bannaikubica-storm-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "storm-563rd-bannaikubica")
	if !strings.Contains(outBnkStorm, `"BLOCK_BANNAIKUBICA_LYNDON_STORM"`) {
		t.Fatalf("unexpected bannaikubica-storm-drill output: %s", outBnkStorm)
	}
	outBnkList := runCLI("bannaikubica-list", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID)
	if !strings.Contains(outBnkList, `"prod-563rd-bannaikubica-v89"`) {
		t.Fatalf("unexpected bannaikubica-list output: %s", outBnkList)
	}

	// 4. 564th Primitive CLI: Levin (1973) Nonlinear Rational Remainder t/u/v Transforms (/billing)
	outLvtOpt := runCLI("levinutrans-solve", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "prod-564th-levinutrans-v89")
	if !strings.Contains(outLvtOpt, `"verdict": "PASS"`) || !strings.Contains(outLvtOpt, `"primitive_ordinal": 564`) || !strings.Contains(outLvtOpt, `"levin_outperforms_aitken_ok": true`) {
		t.Fatalf("unexpected levinutrans-solve output: %s", outLvtOpt)
	}
	outLvtWarn := runCLI("levinutrans-margin-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "warn-564th-levinutrans")
	if !strings.Contains(outLvtWarn, `"WARN_LEVINUTRANS_BUDGET_MARGIN"`) {
		t.Fatalf("unexpected levinutrans-margin-drill output: %s", outLvtWarn)
	}
	outLvtOver := runCLI("levinutrans-overcap-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "overcap-564th-levinutrans")
	if !strings.Contains(outLvtOver, `"BLOCK_LEVINUTRANS_CAP_BREACH"`) {
		t.Fatalf("unexpected levinutrans-overcap-drill output: %s", outLvtOver)
	}
	outLvtList := runCLI("levinutrans-list", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID)
	if !strings.Contains(outLvtList, `"prod-564th-levinutrans-v89"`) {
		t.Fatalf("unexpected levinutrans-list output: %s", outLvtList)
	}

	// Verify Schema v89 .rfdr Disaster Recovery Snapshot & Restore round-trip across all 4 tables!
	snapBytes, _, err := svc.ExportControlPlaneSnapshot(ctx, admin, "Wave85#564thHorizonDRPassphrase!")
	if err != nil {
		t.Fatalf("ExportControlPlaneSnapshot: %v", err)
	}
	restoredDir := filepath.Join(baseDir, "restored-v89-data")
	repDR, err := control.RestoreControlPlaneSnapshot(ctx, restoredDir, snapBytes, "Wave85#564thHorizonDRPassphrase!")
	if err != nil {
		t.Fatalf("RestoreControlPlaneSnapshot: %v", err)
	}
	for _, tbl := range []string{
		domain.TableBreslauerDuelProofs,
		domain.TableAhujaOrlinFlowProofs,
		domain.TableBannaiKubicaScans,
		domain.TableLevinUTransPlans,
	} {
		if repDR.TableRowCounts[tbl] != 3 {
			t.Fatalf("expected 3 restored rows in %s, got %d", tbl, repDR.TableRowCounts[tbl])
		}
	}

	// Viewer RBAC check on mutating API
	_, viewerTok, _ := svc.MintAPIToken(ctx, admin, org.OrgID, "wave85-viewer", domain.RoleViewer, 1)
	reqDeny, _ := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/api/v1/levinutrans-plans/solve", strings.NewReader(`{"org_id":"`+org.OrgID+`","planner_name":"deny","preset":"levin_tuv_horizon_equilibrium"}`))
	reqDeny.Header.Set("Authorization", "Bearer "+viewerTok)
	reqDeny.Header.Set("Content-Type", "application/json")
	respDeny, err := http.DefaultClient.Do(reqDeny)
	if err != nil || respDeny.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden for viewer mutation, got %v err=%v", respDeny, err)
	}
	_ = respDeny.Body.Close()

	// =========================================================================
	// REAL-CHROME VISUAL & MODERN-WEB-GUIDANCE VERIFICATION (1440x900 & 390x844)
	// Verifying `content-based-styling` + `style-parent-with-has` +
	// `form-fields-automatically-fit-contents` + `size-aware-styling`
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

	verifyWave85Section := func(secID, wantVerdict string, expectHostSeal, isDesktop bool) {
		t.Helper()
		wantSealStr := "false"
		if expectHostSeal {
			wantSealStr = "true"
		}
		wantDesktopStr := "false"
		if isDesktop {
			wantDesktopStr = "true"
		}
		res := cdp.evalString(t, `(() => {
			const sec = document.getElementById('`+secID+`');
			if (!sec) return JSON.stringify({ err: 'missing_section' });
			const cards = [...sec.querySelectorAll('article.rf-w85-card')];
			const passCard = sec.querySelector('article.rf-w85-card[data-w85-verdict="pass"]');
			const formSec = sec.querySelector('.rf-w85-form-section');
			const autoInput = sec.querySelector('input.rf-w85-autosize-input');
			const sizeCont = sec.querySelector('.rf-w85-size-container');
			const metricStrip = sec.querySelector('.rf-w85-metric-strip');
			if (cards.length < 3 || !passCard || !formSec || !autoInput || !sizeCont || !metricStrip) {
				return JSON.stringify({ err: 'missing_w85_nodes', cards: cards.length });
			}

			const secRect = sec.getBoundingClientRect();
			const cardRect = cards[0].getBoundingClientRect();
			const noCardInternalClip = cardRect.right <= secRect.right + 1 &&
				[...cards[0].querySelectorAll('code')].every(c => c.getBoundingClientRect().right <= cardRect.right + 1);

			// 1. content-based-styling: :has(.rf-w85-host-seal) sets indigo border rgb(79, 70, 229) vs :not(:has(...)) sky border rgb(14, 165, 233)
			const wantSeal = `+wantSealStr+`;
			const hasSealNode = !!passCard.querySelector('.rf-w85-host-seal');
			const passBorderColor = getComputedStyle(passCard).borderInlineStartColor;
			const contentBasedOK = hasSealNode === wantSeal &&
				(wantSeal ? passBorderColor === 'rgb(79, 70, 229)' : passBorderColor === 'rgb(14, 165, 233)');

			// 2. style-parent-with-has: aria-invalid="false" on untouched input, aria-describedby excludes hidden error id, and .has-error-fallback / :has(:user-invalid) rule exists
			const errId = autoInput.dataset.error || '';
			const describedBy = autoInput.getAttribute('aria-describedby') || '';
			const parentHasValidInit = autoInput.getAttribute('aria-invalid') === 'false' &&
				errId !== '' && !describedBy.split(/\s+/).includes(errId);
			formSec.classList.add('has-error-fallback');
			const errBorderColor = getComputedStyle(formSec).borderLeftColor;
			formSec.classList.remove('has-error-fallback');
			const parentHasErrorStyleOK = parentHasValidInit && errBorderColor === 'rgb(217, 48, 37)';

			// 3. form-fields-automatically-fit-contents: field-sizing: content + width: auto grows when value lengthens and shrinks back!
			const origVal = autoInput.value;
			autoInput.value = 'abc';
			const shortW = autoInput.getBoundingClientRect().width;
			autoInput.value = 'breslauer-ahuja-bannai-levin-autosize-check-564';
			const longW = autoInput.getBoundingClientRect().width;
			autoInput.value = origVal;
			const fieldSizingOK = getComputedStyle(autoInput).fieldSizing === 'content' && longW > shortW + 40;

			// 4. size-aware-styling: container-type: inline-size on .rf-w85-size-container switches .rf-w85-metric-strip row (>=400px) vs column (<400px)
			const isDesk = `+wantDesktopStr+`;
			const contW = sizeCont.clientWidth;
			const stripDir = getComputedStyle(metricStrip).flexDirection;
			const sizeAwareOK = getComputedStyle(sizeCont).containerType === 'inline-size' &&
				(contW >= 400 ? stripDir === 'row' : stripDir === 'column') &&
				(isDesk ? contW >= 400 : contW < 400);

			let hasSupportsNotHasRule = false;
			let hasUserInvalidParentRule = false;
			let hasContainerMinWidthRule = false;
			for (const sheet of document.styleSheets) {
				try {
					for (const rule of sheet.cssRules) {
						const txt = rule.cssText || '';
						if (txt.includes('not selector(:has(*))') && txt.includes('.rf-w85-has-seal')) hasSupportsNotHasRule = true;
						if (txt.includes('.rf-w85-form-section:has(:user-invalid)')) hasUserInvalidParentRule = true;
						if (txt.includes('@container (min-width: 400px)') && txt.includes('.rf-w85-metric-strip')) hasContainerMinWidthRule = true;
					}
				} catch {}
			}

			return JSON.stringify({
				hasVerdict: sec.innerText.includes('`+wantVerdict+`'),
				noCardInternalClip,
				contentBasedOK,
				parentHasErrorStyleOK,
				fieldSizingOK,
				sizeAwareOK,
				hasSupportsNotHasRule,
				hasUserInvalidParentRule,
				hasContainerMinWidthRule,
			});
		})()`)

		for _, want := range []string{
			`"hasVerdict":true`,
			`"noCardInternalClip":true`,
			`"contentBasedOK":true`,
			`"parentHasErrorStyleOK":true`,
			`"fieldSizingOK":true`,
			`"sizeAwareOK":true`,
			`"hasSupportsNotHasRule":true`,
			`"hasUserInvalidParentRule":true`,
			`"hasContainerMinWidthRule":true`,
		} {
			if !strings.Contains(res, want) {
				t.Fatalf("section %s failed Wave 85 modern-web-guidance check (%s): %s", secID, want, res)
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
		document.getElementById('login-email').value = 'wave85@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.getElementById('rf-signin-form').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("breslauerduel-lsm-section")
	verifyWave85Section("breslauerduel-lsm-section", "BLOCK_BRESLAUERDUEL_CRED_ESCAPE", true, true)
	saveShot("after-wave85-servers-breslauerduel-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /servers breslauerduel")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("ahujaorlinflow-scaling-section")
	verifyWave85Section("ahujaorlinflow-scaling-section", "BLOCK_AHUJAORLINFLOW_CHOKE_CUT", true, true)
	saveShot("after-wave85-networking-ahujaorlinflow-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /networking ahujaorlinflow")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("bannaikubica-lyndon-section")
	verifyWave85Section("bannaikubica-lyndon-section", "BLOCK_BANNAIKUBICA_LYNDON_STORM", false, true)
	saveShot("after-wave85-observability-bannaikubica-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /observability bannaikubica")

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("levinutrans-horizon-section")
	verifyWave85Section("levinutrans-horizon-section", "BLOCK_LEVINUTRANS_CAP_BREACH", false, true)
	saveShot("after-wave85-billing-levinutrans-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /billing levinutrans")

	cdp.setViewport(t, 390, 844, true)

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("breslauerduel-lsm-section")
	verifyWave85Section("breslauerduel-lsm-section", "BLOCK_BRESLAUERDUEL_CRED_ESCAPE", true, false)
	saveShot("after-wave85-servers-breslauerduel-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /servers breslauerduel")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("ahujaorlinflow-scaling-section")
	verifyWave85Section("ahujaorlinflow-scaling-section", "BLOCK_AHUJAORLINFLOW_CHOKE_CUT", true, false)
	saveShot("after-wave85-networking-ahujaorlinflow-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /networking ahujaorlinflow")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("bannaikubica-lyndon-section")
	verifyWave85Section("bannaikubica-lyndon-section", "BLOCK_BANNAIKUBICA_LYNDON_STORM", false, false)
	saveShot("after-wave85-observability-bannaikubica-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /observability bannaikubica")

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("levinutrans-horizon-section")
	verifyWave85Section("levinutrans-horizon-section", "BLOCK_LEVINUTRANS_CAP_BREACH", false, false)
	saveShot("after-wave85-billing-levinutrans-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /billing levinutrans")
}
