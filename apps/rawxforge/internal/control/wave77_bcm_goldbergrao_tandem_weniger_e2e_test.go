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

func TestWave77BCMGoldbergRao530thGusfieldTandemAndWeniger(t *testing.T) {
	ctx := context.Background()
	svc, ha, cred, baseDir := newTestControlAndAgent(t)

	admin, org, err := svc.BootstrapFirstAdmin(
		ctx,
		"rfboot_test_setup_token_0123456789abcdef",
		"wave77-532@firstprinciplelab.test",
		"Wave 77 532-Primitive Architect",
		"FirstPrinciple#2026!",
		"First Principle Wave 77 530+ Lab",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}

	srv, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "wave77-host-532", "us-east", ha.RPCAddr, cred.RawToken, ha.ServerCertPEM)
	if err != nil || srv.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer: srv=%+v err=%v", srv, err)
	}

	proj, _ := svc.CreateProject(ctx, admin, org.OrgID, "Wave 77 530+ Primitives", "BCM (529th) + GoldbergRao (530th Milestone) + GusfieldTandem (531st) + Weniger (532nd)")
	appSvc, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "wave77-532-service", Framework: domain.FrameworkRawGo, CompositionMode: "mvc",
	})
	_, _ = svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: appSvc.ServiceID, ServerID: srv.ServerID,
		Name: "Wave 77 Prod", Kind: "production", Domain: "era532.wave77.internal",
	})

	_, apiTok, err := svc.MintAPIToken(ctx, admin, org.OrgID, "wave77-cli-tok", domain.RoleOperator, 7)
	if err != nil {
		t.Fatalf("MintAPIToken: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-w77-cli")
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

	// 1. 529th Primitive CLI: Breslauer-Colussi-Mignosi (1998) Constant-Space Scanner (/servers + HostAgent RPC)
	outBcmClean := runCLI("breslauercolussimignosi-certify", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "prod-529th-bcm-v81")
	if !strings.Contains(outBcmClean, `"verdict": "PASS"`) || !strings.Contains(outBcmClean, `"host_agent_verified": true`) || !strings.Contains(outBcmClean, `"primitive_ordinal": 529`) || !strings.Contains(outBcmClean, `"constant_extra_space_verified_ok": true`) {
		t.Fatalf("unexpected breslauercolussimignosi-certify output: %s", outBcmClean)
	}
	outBcmWarn := runCLI("breslauercolussimignosi-warn-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "warn-529th-bcm")
	if !strings.Contains(outBcmWarn, `"WARN_BCM_RWX_DRIFT"`) {
		t.Fatalf("unexpected breslauercolussimignosi-warn-drill output: %s", outBcmWarn)
	}
	outBcmBreach := runCLI("breslauercolussimignosi-breach-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "breach-529th-bcm")
	if !strings.Contains(outBcmBreach, `"BLOCK_BCM_COMPROMISED_ELF"`) {
		t.Fatalf("unexpected breslauercolussimignosi-breach-drill output: %s", outBcmBreach)
	}
	outBcmList := runCLI("breslauercolussimignosi-list", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID)
	if !strings.Contains(outBcmList, `"prod-529th-bcm-v81"`) {
		t.Fatalf("unexpected breslauercolussimignosi-list output: %s", outBcmList)
	}

	// 2. 530th Milestone Primitive CLI: Goldberg-Rao (1998) Binary-Length Max-Flow/Min-Cut (/networking + HostAgent RPC)
	outGbrOpt := runCLI("goldbergrao-certify", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "prod-530th-goldbergrao-v81")
	if !strings.Contains(outGbrOpt, `"verdict": "PASS"`) || !strings.Contains(outGbrOpt, `"host_agent_verified": true`) || !strings.Contains(outGbrOpt, `"primitive_ordinal": 530`) || !strings.Contains(outGbrOpt, `"edmonds_karp_exact_match_ok": true`) {
		t.Fatalf("unexpected goldbergrao-certify output: %s", outGbrOpt)
	}
	outGbrWarn := runCLI("goldbergrao-margin-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "warn-530th-goldbergrao")
	if !strings.Contains(outGbrWarn, `"WARN_GOLDBERGRAO_TRUNK_MARGIN"`) {
		t.Fatalf("unexpected goldbergrao-margin-drill output: %s", outGbrWarn)
	}
	outGbrChoke := runCLI("goldbergrao-choke-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "choke-530th-goldbergrao")
	if !strings.Contains(outGbrChoke, `"BLOCK_GOLDBERGRAO_TRUNK_CHOKE"`) {
		t.Fatalf("unexpected goldbergrao-choke-drill output: %s", outGbrChoke)
	}
	outGbrList := runCLI("goldbergrao-list", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID)
	if !strings.Contains(outGbrList, `"prod-530th-goldbergrao-v81"`) {
		t.Fatalf("unexpected goldbergrao-list output: %s", outGbrList)
	}

	// 3. 531st Primitive CLI: Gusfield-Stoye (2004) LZ Tandem-Repeat Vocabulary (/observability)
	outGtdClean := runCLI("gusfieldtandem-scan", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "prod-531st-gusfield-v81")
	if !strings.Contains(outGtdClean, `"verdict": "PASS"`) || !strings.Contains(outGtdClean, `"primitive_ordinal": 531`) || !strings.Contains(outGtdClean, `"linear_vocab_bound_proven_ok": true`) {
		t.Fatalf("unexpected gusfieldtandem-scan output: %s", outGtdClean)
	}
	outGtdWarn := runCLI("gusfieldtandem-drift-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "warn-531st-gusfield")
	if !strings.Contains(outGtdWarn, `"WARN_GUSFIELD_TANDEM_ECHO"`) {
		t.Fatalf("unexpected gusfieldtandem-drift-drill output: %s", outGtdWarn)
	}
	outGtdStorm := runCLI("gusfieldtandem-storm-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "storm-531st-gusfield")
	if !strings.Contains(outGtdStorm, `"BLOCK_GUSFIELD_TANDEM_STORM"`) {
		t.Fatalf("unexpected gusfieldtandem-storm-drill output: %s", outGtdStorm)
	}
	outGtdList := runCLI("gusfieldtandem-list", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID)
	if !strings.Contains(outGtdList, `"prod-531st-gusfield-v81"`) {
		t.Fatalf("unexpected gusfieldtandem-list output: %s", outGtdList)
	}

	// 4. 532nd Primitive CLI: Weniger (1989) Pochhammer Delta-Transformation (/billing)
	outWenOpt := runCLI("weniger-solve", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "prod-532nd-weniger-v81")
	if !strings.Contains(outWenOpt, `"verdict": "PASS"`) || !strings.Contains(outWenOpt, `"primitive_ordinal": 532`) || !strings.Contains(outWenOpt, `"weniger_outperforms_aitken_ok": true`) {
		t.Fatalf("unexpected weniger-solve output: %s", outWenOpt)
	}
	outWenWarn := runCLI("weniger-margin-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "warn-532nd-weniger")
	if !strings.Contains(outWenWarn, `"WARN_WENIGER_BUDGET_MARGIN"`) {
		t.Fatalf("unexpected weniger-margin-drill output: %s", outWenWarn)
	}
	outWenOver := runCLI("weniger-overcap-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "overcap-532nd-weniger")
	if !strings.Contains(outWenOver, `"BLOCK_WENIGER_CAP_BREACH"`) {
		t.Fatalf("unexpected weniger-overcap-drill output: %s", outWenOver)
	}
	outWenList := runCLI("weniger-list", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID)
	if !strings.Contains(outWenList, `"prod-532nd-weniger-v81"`) {
		t.Fatalf("unexpected weniger-list output: %s", outWenList)
	}

	// Verify Schema v81 .rfdr Disaster Recovery Snapshot & Restore round-trip across all 4 tables!
	snapBytes, _, err := svc.ExportControlPlaneSnapshot(ctx, admin, "Wave77#532PrimitivesDRPassphrase!")
	if err != nil {
		t.Fatalf("ExportControlPlaneSnapshot: %v", err)
	}
	restoredDir := filepath.Join(baseDir, "restored-v81-data")
	repDR, err := control.RestoreControlPlaneSnapshot(ctx, restoredDir, snapBytes, "Wave77#532PrimitivesDRPassphrase!")
	if err != nil {
		t.Fatalf("RestoreControlPlaneSnapshot: %v", err)
	}
	for _, tbl := range []string{
		domain.TableBCMProofs,
		domain.TableGoldbergRaoProofs,
		domain.TableGusfieldTandemScans,
		domain.TableWenigerPlans,
	} {
		if repDR.TableRowCounts[tbl] != 3 {
			t.Fatalf("expected 3 restored rows in %s, got %d", tbl, repDR.TableRowCounts[tbl])
		}
	}

	// Viewer RBAC check on mutating API
	_, viewerTok, _ := svc.MintAPIToken(ctx, admin, org.OrgID, "wave77-viewer", domain.RoleViewer, 1)
	reqDeny, _ := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/api/v1/weniger-plans/solve", strings.NewReader(`{"org_id":"`+org.OrgID+`","planner_name":"deny","preset":"resummed_euler_burst_sla"}`))
	reqDeny.Header.Set("Authorization", "Bearer "+viewerTok)
	reqDeny.Header.Set("Content-Type", "application/json")
	respDeny, err := http.DefaultClient.Do(reqDeny)
	if err != nil || respDeny.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden for viewer mutation, got %v err=%v", respDeny, err)
	}
	_ = respDeny.Body.Close()

	// =========================================================================
	// REAL-CHROME VISUAL & MODERN-WEB-GUIDANCE VERIFICATION (1440x900 & 390x844)
	// Verifying `card` + `interest-triggered-tooltips` + `usage-aware-component-variations` + `contrast-color`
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

	verifyWave77Section := func(secID, wantVerdict string, isDesktop bool) {
		t.Helper()
		res := cdp.evalString(t, `(() => {
			const sec = document.getElementById('`+secID+`');
			if (!sec) return JSON.stringify({ err: 'missing_section' });
			const deck = sec.querySelector('.rf-w77-deck');
			const cards = [...sec.querySelectorAll('article.rf-w77-card')];
			const tipBtn = sec.querySelector('button.rf-w77-toggletip-btn[interestfor][popovertarget]');
			const tipEl = tipBtn ? document.getElementById(tipBtn.getAttribute('interestfor')) : null;
			const badges = [...sec.querySelectorAll('.rf-w77-verdict-badge')];
			const flag = sec.querySelector('.rf-w77-context-flag');

			if (!deck || cards.length < 3 || !tipBtn || !tipEl || badges.length < 3 || !flag) {
				return JSON.stringify({ err: 'missing_w77_nodes', cards: cards.length, badges: badges.length });
			}

			const c0 = cards[0];
			const cardContainerInline = getComputedStyle(c0).containerType.includes('inline-size');
			const directRegionsOK =
				c0.children.length === 3 &&
				c0.children[0].tagName === 'HEADER' &&
				c0.children[1].tagName === 'DIV' &&
				c0.children[2].tagName === 'FOOTER';
			const ftrBtn = c0.querySelector('footer button.rf-w77-action-btn');
			const noCardInternalClip =
				Boolean(ftrBtn) &&
				c0.getBoundingClientRect().right <= sec.getBoundingClientRect().right + 1 &&
				ftrBtn.getBoundingClientRect().right <= c0.getBoundingClientRect().right + 1;

			const deckNoContainerType = getComputedStyle(deck).containerType === 'normal';
			const contextFlagVisible = getComputedStyle(flag).display !== 'none';

			const blockFg = getComputedStyle(badges[0]).color;
			const warnFg = getComputedStyle(badges[1]).color;
			const dynamicContrastOK = blockFg !== warnFg;

			const roleTooltipOK = tipEl.getAttribute('role') === 'tooltip' && tipBtn.getAttribute('popovertargetaction') === 'show';
			tipBtn.click();
			const openedExpandedOK = tipBtn.getAttribute('aria-expanded') === 'true';
			try { tipEl.hidePopover(); } catch {}
			const closedExpandedOK = tipBtn.getAttribute('aria-expanded') === 'false';

			return JSON.stringify({
				hasVerdict: sec.innerText.includes('`+wantVerdict+`'),
				cardContainerInline,
				directRegionsOK,
				noCardInternalClip,
				deckNoContainerType,
				contextFlagVisible,
				dynamicContrastOK,
				roleTooltipOK,
				openedExpandedOK,
				closedExpandedOK,
			});
		})()`)

		for _, want := range []string{
			`"hasVerdict":true`,
			`"cardContainerInline":true`,
			`"directRegionsOK":true`,
			`"noCardInternalClip":true`,
			`"deckNoContainerType":true`,
			`"contextFlagVisible":true`,
			`"dynamicContrastOK":true`,
			`"roleTooltipOK":true`,
			`"openedExpandedOK":true`,
			`"closedExpandedOK":true`,
		} {
			if !strings.Contains(res, want) {
				t.Fatalf("section %s failed Wave 77 modern-web-guidance check (%s): %s", secID, want, res)
			}
		}

		if !isDesktop {
			cdp.evalString(t, `(() => {
				const deckEl = document.querySelector('#`+secID+` .rf-w77-deck');
				if (!deckEl) return '';
				const nav = document.querySelector('.rf-navbar, header');
				const navH = (nav ? nav.getBoundingClientRect().height : 72) + 56;
				const top = deckEl.getBoundingClientRect().top + window.scrollY - navH;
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
		document.getElementById('login-email').value = 'wave77-532@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.getElementById('rf-signin-form').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("bcm-constantspace-section")
	verifyWave77Section("bcm-constantspace-section", "BLOCK_BCM_COMPROMISED_ELF", true)
	saveShot("after-wave77-servers-bcm-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /servers bcm")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("goldbergrao-connectivity-section")
	verifyWave77Section("goldbergrao-connectivity-section", "BLOCK_GOLDBERGRAO_TRUNK_CHOKE", true)
	saveShot("after-wave77-networking-goldbergrao-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /networking goldbergrao")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("gusfieldtandem-motif-section")
	verifyWave77Section("gusfieldtandem-motif-section", "BLOCK_GUSFIELD_TANDEM_STORM", true)
	saveShot("after-wave77-observability-gusfieldtandem-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /observability gusfieldtandem")

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("weniger-tariff-section")
	verifyWave77Section("weniger-tariff-section", "BLOCK_WENIGER_CAP_BREACH", true)
	saveShot("after-wave77-billing-weniger-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /billing weniger")

	cdp.setViewport(t, 390, 844, true)

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("bcm-constantspace-section")
	verifyWave77Section("bcm-constantspace-section", "WARN_BCM_RWX_DRIFT", false)
	saveShot("after-wave77-servers-bcm-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /servers bcm")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("goldbergrao-connectivity-section")
	verifyWave77Section("goldbergrao-connectivity-section", "WARN_GOLDBERGRAO_TRUNK_MARGIN", false)
	saveShot("after-wave77-networking-goldbergrao-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /networking goldbergrao")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("gusfieldtandem-motif-section")
	verifyWave77Section("gusfieldtandem-motif-section", "WARN_GUSFIELD_TANDEM_ECHO", false)
	saveShot("after-wave77-observability-gusfieldtandem-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /observability gusfieldtandem")

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("weniger-tariff-section")
	verifyWave77Section("weniger-tariff-section", "WARN_WENIGER_BUDGET_MARGIN", false)
	saveShot("after-wave77-billing-weniger-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /billing weniger")
}
