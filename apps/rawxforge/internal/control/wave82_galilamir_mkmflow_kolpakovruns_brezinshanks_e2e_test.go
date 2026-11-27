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

func TestWave82GalilAmirMKMFlow550thKolpakovRunsAndBrezinShanks(t *testing.T) {
	ctx := context.Background()
	svc, ha, cred, baseDir := newTestControlAndAgent(t)

	admin, org, err := svc.BootstrapFirstAdmin(
		ctx,
		"rfboot_test_setup_token_0123456789abcdef",
		"wave82@firstprinciplelab.test",
		"Wave 82 Milestone Architect",
		"FirstPrinciple#2026!",
		"First Principle Wave 82 Lab",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}

	srv, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "wave82-host-552", "us-east", ha.RPCAddr, cred.RawToken, ha.ServerCertPEM)
	if err != nil || srv.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer: srv=%+v err=%v", srv, err)
	}

	proj, _ := svc.CreateProject(ctx, admin, org.OrgID, "Wave 82 550th Milestone", "GalilAmir (549th) + MKMFlow (550th Milestone!) + KolpakovRuns (551st) + BrezinShanks (552nd)")
	appSvc, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "wave82-service", Framework: domain.FrameworkRawGo, CompositionMode: "mvc",
	})
	_, _ = svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: appSvc.ServiceID, ServerID: srv.ServerID,
		Name: "Wave 82 Prod", Kind: "production", Domain: "era552.wave82.internal",
	})

	_, apiTok, err := svc.MintAPIToken(ctx, admin, org.OrgID, "wave82-cli-tok", domain.RoleOperator, 7)
	if err != nil {
		t.Fatalf("MintAPIToken: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-w82-cli")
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

	// 1. 549th Primitive CLI: Galil-Amir Alphabet-Independent Witness-Duel Scanner (/servers + HostAgent RPC)
	outGamClean := runCLI("galilamir-certify", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "prod-549th-galilamir-v86")
	if !strings.Contains(outGamClean, `"verdict": "PASS"`) || !strings.Contains(outGamClean, `"host_agent_verified": true`) || !strings.Contains(outGamClean, `"primitive_ordinal": 549`) || !strings.Contains(outGamClean, `"witness_duel_soundness_ok": true`) {
		t.Fatalf("unexpected galilamir-certify output: %s", outGamClean)
	}
	outGamWarn := runCLI("galilamir-warn-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "warn-549th-galilamir")
	if !strings.Contains(outGamWarn, `"WARN_GALILAMIR_SECCOMP_DRIFT"`) {
		t.Fatalf("unexpected galilamir-warn-drill output: %s", outGamWarn)
	}
	outGamBreach := runCLI("galilamir-breach-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "breach-549th-galilamir")
	if !strings.Contains(outGamBreach, `"BLOCK_GALILAMIR_MODULE_ESCAPE"`) {
		t.Fatalf("unexpected galilamir-breach-drill output: %s", outGamBreach)
	}
	outGamList := runCLI("galilamir-list", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID)
	if !strings.Contains(outGamList, `"prod-549th-galilamir-v86"`) {
		t.Fatalf("unexpected galilamir-list output: %s", outGamList)
	}

	// 2. 550th MILESTONE Primitive CLI: Malhotra-Kumar-Maheshwari O(V^3) Reference-Potential Max-Flow (/networking + HostAgent RPC)
	outMkmOpt := runCLI("mkmflow-certify", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "prod-550th-mkmflow-v86")
	if !strings.Contains(outMkmOpt, `"verdict": "PASS"`) || !strings.Contains(outMkmOpt, `"host_agent_verified": true`) || !strings.Contains(outMkmOpt, `"primitive_ordinal": 550`) || !strings.Contains(outMkmOpt, `"is_milestone_550": true`) {
		t.Fatalf("unexpected mkmflow-certify output: %s", outMkmOpt)
	}
	outMkmWarn := runCLI("mkmflow-margin-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "warn-550th-mkmflow")
	if !strings.Contains(outMkmWarn, `"WARN_MKMFLOW_CUT_MARGIN"`) {
		t.Fatalf("unexpected mkmflow-margin-drill output: %s", outMkmWarn)
	}
	outMkmChoke := runCLI("mkmflow-choke-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "choke-550th-mkmflow")
	if !strings.Contains(outMkmChoke, `"BLOCK_MKMFLOW_CHOKE_CUT"`) {
		t.Fatalf("unexpected mkmflow-choke-drill output: %s", outMkmChoke)
	}
	outMkmList := runCLI("mkmflow-list", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID)
	if !strings.Contains(outMkmList, `"prod-550th-mkmflow-v86"`) {
		t.Fatalf("unexpected mkmflow-list output: %s", outMkmList)
	}

	// 3. 551st Primitive CLI: Kolpakov-Kucherov Maximal Runs & Gapped Repeats (/observability)
	outKlrClean := runCLI("kolpakovruns-scan", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "prod-551st-kolpakovruns-v86")
	if !strings.Contains(outKlrClean, `"verdict": "PASS"`) || !strings.Contains(outKlrClean, `"primitive_ordinal": 551`) || !strings.Contains(outKlrClean, `"runs_theorem_less_than_n_ok": true`) {
		t.Fatalf("unexpected kolpakovruns-scan output: %s", outKlrClean)
	}
	outKlrWarn := runCLI("kolpakovruns-drift-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "warn-551st-kolpakovruns")
	if !strings.Contains(outKlrWarn, `"WARN_KOLPAKOVRUNS_GAPPED_ECHO"`) {
		t.Fatalf("unexpected kolpakovruns-drift-drill output: %s", outKlrWarn)
	}
	outKlrStorm := runCLI("kolpakovruns-storm-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "storm-551st-kolpakovruns")
	if !strings.Contains(outKlrStorm, `"BLOCK_KOLPAKOVRUNS_PERIODIC_STORM"`) {
		t.Fatalf("unexpected kolpakovruns-storm-drill output: %s", outKlrStorm)
	}
	outKlrList := runCLI("kolpakovruns-list", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID)
	if !strings.Contains(outKlrList, `"prod-551st-kolpakovruns-v86"`) {
		t.Fatalf("unexpected kolpakovruns-list output: %s", outKlrList)
	}

	// 4. 552nd Primitive CLI: Brezinski Nonlinear Theta-Algorithm FinOps Accelerator (/billing)
	outBzsOpt := runCLI("brezinshanks-solve", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "prod-552nd-brezinshanks-v86")
	if !strings.Contains(outBzsOpt, `"verdict": "PASS"`) || !strings.Contains(outBzsOpt, `"primitive_ordinal": 552`) || !strings.Contains(outBzsOpt, `"theta_outperforms_shanks_ok": true`) {
		t.Fatalf("unexpected brezinshanks-solve output: %s", outBzsOpt)
	}
	outBzsWarn := runCLI("brezinshanks-margin-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "warn-552nd-brezinshanks")
	if !strings.Contains(outBzsWarn, `"WARN_BREZINSHANKS_BUDGET_MARGIN"`) {
		t.Fatalf("unexpected brezinshanks-margin-drill output: %s", outBzsWarn)
	}
	outBzsOver := runCLI("brezinshanks-overcap-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "overcap-552nd-brezinshanks")
	if !strings.Contains(outBzsOver, `"BLOCK_BREZINSHANKS_CAP_BREACH"`) {
		t.Fatalf("unexpected brezinshanks-overcap-drill output: %s", outBzsOver)
	}
	outBzsList := runCLI("brezinshanks-list", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID)
	if !strings.Contains(outBzsList, `"prod-552nd-brezinshanks-v86"`) {
		t.Fatalf("unexpected brezinshanks-list output: %s", outBzsList)
	}

	// Verify Schema v86 .rfdr Disaster Recovery Snapshot & Restore round-trip across all 4 tables!
	snapBytes, _, err := svc.ExportControlPlaneSnapshot(ctx, admin, "Wave82#552PrimitivesDRPassphrase!")
	if err != nil {
		t.Fatalf("ExportControlPlaneSnapshot: %v", err)
	}
	restoredDir := filepath.Join(baseDir, "restored-v86-data")
	repDR, err := control.RestoreControlPlaneSnapshot(ctx, restoredDir, snapBytes, "Wave82#552PrimitivesDRPassphrase!")
	if err != nil {
		t.Fatalf("RestoreControlPlaneSnapshot: %v", err)
	}
	for _, tbl := range []string{
		domain.TableGalilAmirProofs,
		domain.TableMKMFlowProofs,
		domain.TableKolpakovRunsScans,
		domain.TableBrezinShanksPlans,
	} {
		if repDR.TableRowCounts[tbl] != 3 {
			t.Fatalf("expected 3 restored rows in %s, got %d", tbl, repDR.TableRowCounts[tbl])
		}
	}

	// Viewer RBAC check on mutating API
	_, viewerTok, _ := svc.MintAPIToken(ctx, admin, org.OrgID, "wave82-viewer", domain.RoleViewer, 1)
	reqDeny, _ := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/api/v1/brezinshanks-plans/solve", strings.NewReader(`{"org_id":"`+org.OrgID+`","planner_name":"deny","preset":"theta_lozenge_equilibrium"}`))
	reqDeny.Header.Set("Authorization", "Bearer "+viewerTok)
	reqDeny.Header.Set("Content-Type", "application/json")
	respDeny, err := http.DefaultClient.Do(reqDeny)
	if err != nil || respDeny.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden for viewer mutation, got %v err=%v", respDeny, err)
	}
	_ = respDeny.Body.Close()

	// =========================================================================
	// REAL-CHROME VISUAL & MODERN-WEB-GUIDANCE VERIFICATION (1440x900 & 390x844)
	// Verifying `customize-scrollbar-color-and-thickness` +
	// `adapt-scrollbar-to-contrast-preferences` +
	// `precise-text-alignment` +
	// `visually-stable-mixed-fonts`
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

	verifyWave82Section := func(secID, wantVerdict string, isDesktop bool) {
		t.Helper()
		res := cdp.evalString(t, `(() => {
			const sec = document.getElementById('`+secID+`');
			if (!sec) return JSON.stringify({ err: 'missing_section' });
			const scroller = sec.querySelector('.rf-w82-scroller');
			const cards = [...sec.querySelectorAll('article.rf-w82-card')];
			const pillText = sec.querySelector('.rf-w82-pill-text');
			const btnText = sec.querySelector('.rf-w82-btn-text');
			const mixedCopy = sec.querySelector('.rf-w82-mixed-copy');
			const mixedCode = mixedCopy ? mixedCopy.querySelector('code') : null;
			if (!scroller || cards.length < 3 || !pillText || !btnText || !mixedCopy || !mixedCode) {
				return JSON.stringify({ err: 'missing_w82_nodes', cards: cards.length });
			}

			const cardRect = cards[0].getBoundingClientRect();
			const noCardInternalClip = cardRect.right <= sec.getBoundingClientRect().right + 1 &&
				[...cards[0].querySelectorAll('code')].every(c => c.getBoundingClientRect().right <= cardRect.right + 1);

			// 1. customize-scrollbar-color-and-thickness: CSS vars + scrollbar-color + scrollbar-width: thin
			const scrollerCS = getComputedStyle(scroller);
			const thumbVarOK = scrollerCS.getPropertyValue('--w82-scrollbar-thumb').trim() === '#334155';
			const trackVarOK = scrollerCS.getPropertyValue('--w82-scrollbar-track').trim() === '#e2e8f0';
			const scrollbarWidthThinOK = scrollerCS.scrollbarWidth === 'thin';
			const scrollbarColorSetOK = scrollerCS.scrollbarColor.includes('rgb(51, 65, 85)');

			// 2. adapt-scrollbar-to-contrast-preferences: zero transition on scrollbar-color (WebKit bug 311752) + prefers-contrast: more rule present in stylesheet
			const noScrollbarTransitionOK = !scrollerCS.transitionProperty.includes('scrollbar-color');
			let hasHighContrastRule = false;
			let hasWebkitFallbackRule = false;
			let hasFontSizeAdjustFallbackRule = false;
			for (const sheet of document.styleSheets) {
				try {
					for (const rule of sheet.cssRules) {
						const txt = rule.cssText || '';
						if (txt.includes('prefers-contrast: more') && txt.includes('--w82-scrollbar-thumb')) hasHighContrastRule = true;
						if (txt.includes('not (scrollbar-color: auto)') && txt.includes('scrollbar-width: auto')) hasWebkitFallbackRule = true;
						if (txt.includes('not (font-size-adjust: from-font)') && txt.includes('.rf-w82-mixed-copy')) hasFontSizeAdjustFallbackRule = true;
					}
				} catch {}
			}

			// 3. precise-text-alignment: text-box: trim-both cap alphabetic directly on .rf-w82-pill-text and .rf-w82-btn-text, NOT on document.body
			const pillTrimOK = getComputedStyle(pillText).getPropertyValue('text-box-trim').trim() === 'trim-both' &&
				getComputedStyle(pillText).getPropertyValue('text-box-edge').includes('cap');
			const btnTrimOK = getComputedStyle(btnText).getPropertyValue('text-box-trim').trim() === 'trim-both';
			const bodyNotTrimmedOK = getComputedStyle(document.body).getPropertyValue('text-box-trim').trim() === 'none';

			// 4. visually-stable-mixed-fonts: font-size-adjust: from-font resolves at computed-style time
			// to the positive numeric x-height ratio of the primary font and inherits onto nested <code>!
			const resolvedFSA = getComputedStyle(mixedCopy).fontSizeAdjust.trim();
			const codeFSA = getComputedStyle(mixedCode).fontSizeAdjust.trim();
			const numericMatch = resolvedFSA.match(/[0-9]*\.?[0-9]+/);
			const fontSizeAdjustOK = resolvedFSA !== 'none' && Boolean(numericMatch && parseFloat(numericMatch[0]) > 0.3) && codeFSA === resolvedFSA;

			return JSON.stringify({
				hasVerdict: sec.innerText.includes('`+wantVerdict+`'),
				noCardInternalClip,
				thumbVarOK,
				trackVarOK,
				scrollbarWidthThinOK,
				scrollbarColorSetOK,
				noScrollbarTransitionOK,
				hasHighContrastRule,
				hasWebkitFallbackRule,
				hasFontSizeAdjustFallbackRule,
				pillTrimOK,
				btnTrimOK,
				bodyNotTrimmedOK,
				fontSizeAdjustOK,
			});
		})()`)

		for _, want := range []string{
			`"hasVerdict":true`,
			`"noCardInternalClip":true`,
			`"thumbVarOK":true`,
			`"trackVarOK":true`,
			`"scrollbarWidthThinOK":true`,
			`"scrollbarColorSetOK":true`,
			`"noScrollbarTransitionOK":true`,
			`"hasHighContrastRule":true`,
			`"hasWebkitFallbackRule":true`,
			`"hasFontSizeAdjustFallbackRule":true`,
			`"pillTrimOK":true`,
			`"btnTrimOK":true`,
			`"bodyNotTrimmedOK":true`,
			`"fontSizeAdjustOK":true`,
		} {
			if !strings.Contains(res, want) {
				t.Fatalf("section %s failed Wave 82 modern-web-guidance check (%s): %s", secID, want, res)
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
		document.getElementById('login-email').value = 'wave82@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.getElementById('rf-signin-form').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("galilamir-lsm-section")
	verifyWave82Section("galilamir-lsm-section", "BLOCK_GALILAMIR_MODULE_ESCAPE", true)
	saveShot("after-wave82-servers-galilamir-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /servers galilamir")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("mkmflow-milestone-section")
	verifyWave82Section("mkmflow-milestone-section", "BLOCK_MKMFLOW_CHOKE_CUT", true)
	saveShot("after-wave82-networking-mkmflow-550th-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /networking mkmflow 550th")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("kolpakovruns-gapped-section")
	verifyWave82Section("kolpakovruns-gapped-section", "BLOCK_KOLPAKOVRUNS_PERIODIC_STORM", true)
	saveShot("after-wave82-observability-kolpakovruns-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /observability kolpakovruns")

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("brezinshanks-horizon-section")
	verifyWave82Section("brezinshanks-horizon-section", "BLOCK_BREZINSHANKS_CAP_BREACH", true)
	saveShot("after-wave82-billing-brezinshanks-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /billing brezinshanks")

	cdp.setViewport(t, 390, 844, true)

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("galilamir-lsm-section")
	verifyWave82Section("galilamir-lsm-section", "BLOCK_GALILAMIR_MODULE_ESCAPE", false)
	saveShot("after-wave82-servers-galilamir-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /servers galilamir")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("mkmflow-milestone-section")
	verifyWave82Section("mkmflow-milestone-section", "BLOCK_MKMFLOW_CHOKE_CUT", false)
	saveShot("after-wave82-networking-mkmflow-550th-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /networking mkmflow 550th")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("kolpakovruns-gapped-section")
	verifyWave82Section("kolpakovruns-gapped-section", "BLOCK_KOLPAKOVRUNS_PERIODIC_STORM", false)
	saveShot("after-wave82-observability-kolpakovruns-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /observability kolpakovruns")

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("brezinshanks-horizon-section")
	verifyWave82Section("brezinshanks-horizon-section", "BLOCK_BREZINSHANKS_CAP_BREACH", false)
	saveShot("after-wave82-billing-brezinshanks-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /billing brezinshanks")
}
